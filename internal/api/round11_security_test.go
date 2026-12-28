package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/bus"
	"github.com/XziXmn/CloudGather/v2/internal/engine"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestRound11SecurityAndIsolation(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "r11.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	srv := NewServer(db, dir, nil)
	h := srv.Handler()

	// Seed secrets across system settings, MediaWarp, pipeline, plugin.
	sys := store.DefaultSystemSettings()
	sys.ProxyURL = "http://user:p@ss@proxy.local:7890"
	sys.NotifyWebhookURL = "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=wx_secret_token"
	sys.NotifyMuseURL = "https://hooks.example.com/secret/muse_tok_999"
	sys.TmdbAPIKey = "tmdb_tok_r11"
	sys.TgBridgeURL = "http://u:bp@bridge.local:19090"
	if err := db.SaveSystemSettings(sys); err != nil {
		t.Fatal(err)
	}

	mw := store.DefaultMediaWarpSettings()
	mw.ProxyUpstream = "http://emby:emby_pw@emby.local:8096"
	mw.ProxyPort = 8097
	mw.ProxyInstances = []store.ProxyInstance{
		{ID: "i1", Name: "Emby1", Enabled: false, Bind: "127.0.0.1", Port: 18097, Upstream: "http://emby2:emby2_pw@emby2.local:8096"},
	}
	if err := db.SaveMediaWarpSettings(mw); err != nil {
		t.Fatal(err)
	}

	pl, err := db.SavePipeline(store.Pipeline{
		Name:       "R11Pipe",
		Enabled:    true,
		SrcStorage: "local-default",
		DstStorage: "local-default",
		PluginOverrides: map[string]map[string]any{
			"meta_scrape": {"tmdb_api_key": "pipe_tmdb_secret"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. ExportDiagnostics must redact all sensitive URLs, tokens, and pipeline secrets.
	diagBytes, err := engine.ExportDiagnostics(db, AppVersion, dir)
	if err != nil {
		t.Fatal(err)
	}
	diagStr := string(diagBytes)
	for _, leak := range []string{"wx_secret_token", "muse_tok_999", "tmdb_tok_r11", "emby_pw", "emby2_pw", "pipe_tmdb_secret", "p@ss", "bp@bridge"} {
		if strings.Contains(diagStr, leak) {
			t.Fatalf("ExportDiagnostics leaked secret %q", leak)
		}
	}

	// 2. settings.get sanitizes notify webhook/muse URLs including path tokens.
	aiRead := bus.Principal{Name: "ai", Kind: "ai", Perms: []string{bus.PermRead}}
	gotSysAny, err := srv.Bus.Call(context.Background(), aiRead, "settings.get", json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	gotSys := gotSysAny.(store.SystemSettings)
	if strings.Contains(gotSys.NotifyWebhookURL, "wx_secret_token") || strings.Contains(gotSys.NotifyMuseURL, "muse_tok_999") {
		t.Fatalf("settings.get leaked endpoint token: webhook=%s muse=%s", gotSys.NotifyWebhookURL, gotSys.NotifyMuseURL)
	}

	// 3. settings.update blocks AI from modifying proxyUrl; human sending <redacted> keeps original.
	aiCfg := bus.Principal{Name: "ai", Kind: "ai", Perms: []string{bus.PermConfig}}
	if _, err := srv.Bus.Call(context.Background(), aiCfg, "settings.update", json.RawMessage(`{"proxyUrl":"http://evil:1234"}`)); err == nil || !strings.Contains(err.Error(), "安全保护") {
		t.Fatalf("expected AI proxyUrl update blocked with explicit error, got err=%v", err)
	}
	afterAI, _ := db.GetSystemSettings()
	if afterAI.ProxyURL != sys.ProxyURL {
		t.Fatalf("AI mutated proxyUrl: got %q want %q", afterAI.ProxyURL, sys.ProxyURL)
	}
	humanCfg := bus.Principal{Name: "me", Kind: "human", Perms: []string{bus.PermConfig}}
	if _, err := srv.Bus.Call(context.Background(), humanCfg, "settings.update", json.RawMessage(`{"proxyUrl":"http://<redacted>@proxy.local:7890"}`)); err != nil {
		t.Fatal(err)
	}
	afterHuman, _ := db.GetSystemSettings()
	if afterHuman.ProxyURL != sys.ProxyURL {
		t.Fatalf("human redacted proxyUrl overwrote real value: got %q", afterHuman.ProxyURL)
	}

	// 4. mediawarp.get redacts upstream passwords.
	mwGetAny, err := srv.Bus.Call(context.Background(), aiRead, "mediawarp.get", json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	mwGetBytes, _ := json.Marshal(mwGetAny)
	if strings.Contains(string(mwGetBytes), "emby_pw") || strings.Contains(string(mwGetBytes), "emby2_pw") {
		t.Fatalf("mediawarp.get leaked upstream secret: %s", string(mwGetBytes))
	}

	// 5. mediawarp.update blocks privileged fields for AI (including case variants) with explicit error; safe field alone succeeds.
	aiMwPatch := `{"proxyBind":"0.0.0.0","PROXYPORT":19999,"proxyUpstream":"http://evil:9999","signEnabled":false,"lanBypass":true,"baseUrl":"http://evil.local","cacheDir":"/tmp/evil","ttl":"2h"}`
	if _, err := srv.Bus.Call(context.Background(), aiCfg, "mediawarp.update", json.RawMessage(aiMwPatch)); err == nil || !strings.Contains(err.Error(), "安全保护") {
		t.Fatalf("expected AI privileged mediawarp.update rejected explicitly, got err=%v", err)
	}
	if _, err := srv.Bus.Call(context.Background(), aiCfg, "mediawarp.update", json.RawMessage(`{"prewarm":true}`)); err != nil {
		t.Fatalf("expected safe mediawarp.update(prewarm) allowed for AI, got err=%v", err)
	}
	mwAfter, _ := db.GetMediaWarpSettings()
	if mwAfter.ProxyPort != 8097 || mwAfter.ProxyUpstream != mw.ProxyUpstream || mwAfter.TTL != mw.TTL || !mwAfter.Prewarm {
		t.Fatalf("mediawarp.update privilege enforcement mismatch: %+v", mwAfter)
	}

	// 6. storage.save blocks AI from creating local storage & defaults enabled=true for new non-local storage.
	if _, err := srv.Bus.Call(context.Background(), aiCfg, "storage.save", json.RawMessage(`{"type":"local","name":"Hack","config":{"root_path":"/"}}`)); err == nil {
		t.Fatal("expected AI creating local storage to be blocked")
	}
	savedAny, err := srv.Bus.Call(context.Background(), humanCfg, "storage.save", json.RawMessage(`{"type":"webdav","name":"WD","config":{"host":"https://dav.local","root_path":"/"}}`))
	if err != nil {
		t.Fatal(err)
	}
	savedSt := savedAny.(store.Storage)
	if !savedSt.Enabled {
		t.Fatalf("expected newly created storage to default enabled=true")
	}

	// 7. pipeline.toggle masks secrets in returned pipeline.
	togAny, err := srv.Bus.Call(context.Background(), bus.Principal{Name: "me", Kind: "human", Perms: []string{bus.PermConfig}}, "pipeline.toggle", json.RawMessage(`{"id":"`+pl.ID+`","enabled":false}`))
	if err != nil {
		t.Fatal(err)
	}
	togBytes, _ := json.Marshal(togAny)
	if strings.Contains(string(togBytes), "pipe_tmdb_secret") {
		t.Fatalf("pipeline.toggle leaked secret: %s", string(togBytes))
	}

	// 8. audit.undo rejects read-only principal before DB lookup.
	if _, err := srv.Bus.Call(context.Background(), aiRead, "audit.undo", json.RawMessage(`{"id":"nonexistent"}`)); err == nil || !strings.Contains(err.Error(), "权限") {
		t.Fatalf("expected audit.undo to reject read-only principal, got err=%v", err)
	}

	// 9. Oversized (>4MB) JSON bodies return HTTP 413 on /api/v2/ and /api/v2/auth/login.
	oversized := bytes.Repeat([]byte("a"), (4<<20)+1024)
	req1 := httptest.NewRequest(http.MethodPost, "/api/v2/auth/login", bytes.NewReader(oversized))
	req1.RemoteAddr = "127.0.0.1:12345"
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("login >4MB got status %d want 413", rec1.Code)
	}
	req2 := httptest.NewRequest(http.MethodPut, "/api/v2/settings", bytes.NewReader(oversized))
	req2.RemoteAddr = "127.0.0.1:12345"
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("settings >4MB got status %d want 413", rec2.Code)
	}

	// 10. Reopening DB does NOT clobber active running run; only RecoverStaleRuns does.
	runRec := store.RunRecord{ID: "r11_run", TaskID: pl.ID, TaskName: pl.Name, TriggerSource: "manual", Status: "running"}
	if err := db.CreateRun(runRec); err != nil {
		t.Fatal(err)
	}

	db2, err := store.Open(filepath.Join(dir, "r11.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	runsAfterOpen, _ := db2.ListRuns(10)
	foundRunning := false
	for _, r := range runsAfterOpen {
		if r.ID == runRec.ID && r.Status == "running" {
			foundRunning = true
		}
	}
	if !foundRunning {
		t.Fatal("store.Open unexpectedly clobbered active running row")
	}
	if err := db2.RecoverStaleRuns(); err != nil {
		t.Fatal(err)
	}
	runsAfterRecover, _ := db2.ListRuns(10)
	for _, r := range runsAfterRecover {
		if r.ID == runRec.ID && r.Status != "error" {
			t.Fatalf("RecoverStaleRuns did not interrupt stale run: status=%s", r.Status)
		}
	}

	// 11. loginFails window decay (>15m) clears old failures.
	authSys, _ := db.GetSystemSettings()
	authSys.AuthEnabled = true
	authSys.AdminPassword = store.HashPassword("correct-password-123")
	_ = db.SaveSystemSettings(authSys)
	srv.loginMu.Lock()
	srv.loginFails["10.0.0.99"] = loginFailState{count: 4, lastFailAt: time.Now().Add(-20 * time.Minute)}
	srv.loginMu.Unlock()
	badLogin := httptest.NewRequest(http.MethodPost, "/api/v2/auth/login", strings.NewReader(`{"password":"wrong"}`))
	badLogin.RemoteAddr = "10.0.0.99:5555"
	badRec := httptest.NewRecorder()
	h.ServeHTTP(badRec, badLogin)
	srv.loginMu.Lock()
	st := srv.loginFails["10.0.0.99"]
	srv.loginMu.Unlock()
	if st.count != 1 {
		t.Fatalf("expected decayed failure count=1, got %d", st.count)
	}
}
