package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/bus"
	"github.com/XziXmn/CloudGather/v2/internal/engine"
	"github.com/XziXmn/CloudGather/v2/internal/mediawarp"
	"github.com/XziXmn/CloudGather/v2/internal/store"
	"github.com/XziXmn/CloudGather/v2/internal/sub"
)

// --- merged from round11_security_test.go ---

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

// --- merged from round13b_api_hardening_test.go ---

func TestRound13BClearPipelineOutputMediaSubdirAndProtections(t *testing.T) {
	dataDir := t.TempDir()
	mediaRoot := filepath.Join(dataDir, "media")
	subDir := filepath.Join(mediaRoot, "strm_out")
	backupsDir := filepath.Join(dataDir, "backups")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(backupsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "demo.strm"), []byte("http://example/play"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(backupsDir, "keep.db"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}

	db, err := store.Open(filepath.Join(dataDir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	srv := NewServer(db, dataDir, nil)
	stMedia, err := db.SaveStorage(store.Storage{
		Name: "LocalMedia", DriverType: "local",
		Config: store.StorageConfig{RootPath: mediaRoot}, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	stData, err := db.SaveStorage(store.Storage{
		Name: "LocalData", DriverType: "local",
		Config: store.StorageConfig{RootPath: dataDir}, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	makeStrmPipe := func(name, stID, dstPath string) store.Pipeline {
		p, perr := db.SavePipeline(store.Pipeline{
			Name: name, Enabled: true, SrcStorage: stMedia.ID, SrcPath: "/src",
			DstStorage: stID, DstPath: dstPath,
			Workflow: &store.WorkflowSpec{
				Version: 2,
				Nodes:   []store.WorkflowNode{{ID: "n1", Type: "strm_gen", Enabled: true}},
			},
		})
		if perr != nil {
			t.Fatal(perr)
		}
		return p
	}

	// 1. Strict subdir under <DataDir>/media must be allowed.
	pOK := makeStrmPipe("AllowSub", stMedia.ID, "/strm_out")
	removed, cerr := srv.clearPipelineOutput(context.Background(), "me", "human", pOK.ID)
	if cerr != nil || removed != 1 {
		t.Fatalf("expected <DataDir>/media/strm_out allowed and removed=1, got removed=%d err=%v", removed, cerr)
	}

	// 2. <DataDir>/media root itself must be rejected.
	pMediaRoot := makeStrmPipe("DenyMediaRoot", stData.ID, "/media")
	if _, err := srv.clearPipelineOutput(context.Background(), "me", "human", pMediaRoot.ID); err == nil {
		t.Fatal("expected <DataDir>/media root rejected")
	}

	// 3. <DataDir>/backups must be rejected.
	pBackups := makeStrmPipe("DenyBackups", stData.ID, "/backups")
	if _, err := srv.clearPipelineOutput(context.Background(), "me", "human", pBackups.ID); err == nil {
		t.Fatal("expected <DataDir>/backups rejected")
	}

	// 4. Symlink escaping out of <DataDir>/media must be rejected (skip cleanly if OS forbids symlinks).
	escapeLink := filepath.Join(mediaRoot, "escape_backups")
	if serr := os.Symlink(backupsDir, escapeLink); serr == nil {
		pEsc := makeStrmPipe("DenySymlinkEscape", stMedia.ID, "/escape_backups")
		if _, err := srv.clearPipelineOutput(context.Background(), "me", "human", pEsc.ID); err == nil {
			t.Fatal("expected symlink escaping out of media dir to be rejected")
		}
	}
	if _, statErr := os.Stat(filepath.Join(backupsDir, "keep.db")); statErr != nil {
		t.Fatalf("backups/keep.db must remain untouched: %v", statErr)
	}
}

func TestRound13BSSEKickAndAuthGuardAndIPv6RateLimit(t *testing.T) {
	// 1. IPv4-mapped IPv6 & IPv6 /64 normalization
	if got := normalizeRateLimitIP("::ffff:192.0.2.10"); got != "192.0.2.10" {
		t.Fatalf("expected IPv4-mapped IPv6 normalized to 192.0.2.10, got %q", got)
	}
	a := normalizeRateLimitIP("2001:db8:abcd:0012::1")
	b := normalizeRateLimitIP("2001:db8:abcd:0012:ffff:ffff:ffff:9999")
	if a != b || !strings.HasSuffix(a, "/64") {
		t.Fatalf("expected same IPv6 /64 prefix, got a=%q b=%q", a, b)
	}

	db, err := store.Open(filepath.Join(t.TempDir(), "r13b_auth.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	srv := NewServer(db, t.TempDir(), nil)

	// 2. Enabling auth without password must return 400.
	body := bytes.NewBufferString(`{"authEnabled":true,"adminPassword":""}`)
	req := httptest.NewRequest(http.MethodPut, "/api/v2/settings", body)
	rec := httptest.NewRecorder()
	srv.handleSettings(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when enabling auth without password, got %d body=%s", rec.Code, rec.Body.String())
	}

	// 3. Logout / clearSessions kicks active SSE connection immediately.
	sid := srv.createSession()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sseReq := httptest.NewRequest(http.MethodGet, "/api/v2/events", nil).WithContext(ctx)
	sseReq.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sid})
	sseRec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.handleSSE(sseRec, sseReq)
	}()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		srv.sseMu.Lock()
		n := len(srv.sseSubs)
		srv.sseMu.Unlock()
		if n == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	logoutReq := httptest.NewRequest(http.MethodPost, "/api/v2/auth/logout", nil)
	logoutReq.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sid})
	logoutRec := httptest.NewRecorder()
	srv.handleAuthLogout(logoutRec, logoutReq)

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("expected SSE handler to exit immediately after logout revoked session")
	}

	// 4. First-time enabling auth kicks existing unauthenticated SSE.
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	sseReq2 := httptest.NewRequest(http.MethodGet, "/api/v2/events", nil).WithContext(ctx2)
	done2 := make(chan struct{})
	go func() {
		defer close(done2)
		srv.handleSSE(httptest.NewRecorder(), sseReq2)
	}()
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		srv.sseMu.Lock()
		n := len(srv.sseSubs)
		srv.sseMu.Unlock()
		if n == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	payload, _ := json.Marshal(map[string]any{"authEnabled": true, "adminPassword": "strong-password-123"})
	rec2 := httptest.NewRecorder()
	srv.handleSettings(rec2, httptest.NewRequest(http.MethodPut, "/api/v2/settings", bytes.NewReader(payload)))
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200 enabling auth with password, got %d body=%s", rec2.Code, rec2.Body.String())
	}
	select {
	case <-done2:
	case <-time.After(2 * time.Second):
		t.Fatal("expected SSE handler to exit immediately when auth is first enabled")
	}
}

// --- merged from round14a_security_hardening_test.go ---

func TestRound14AAIGuardsAndMediaServerNormAndLimits(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "r14a_api.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	srv := NewServer(db, t.TempDir(), nil)
	aiCfg := bus.Principal{ID: "ai_1", Name: "AI", Kind: "ai", Perms: []string{bus.PermConfig, bus.PermClean, bus.PermRun}}

	// 1. AI cannot create ANY new storage (local or remote).
	if _, err := srv.Bus.Call(context.Background(), aiCfg, "storage.save", json.RawMessage(`{"type":"webdav","name":"New","config":{"host":"https://example.com"}}`)); err == nil {
		t.Fatal("expected AI creating new remote storage rejected")
	}

	// 2. AI cannot modify existing remote storage root_path, token, or extra.allow_upload/refresh_token.
	st, err := db.SaveStorage(store.Storage{
		Name: "P123", DriverType: "pan123", Enabled: true, MountGuard: false,
		Config: store.StorageConfig{Host: "https://www.123pan.com", RootPath: "/media", Token: "secret-tok", Extra: map[string]any{"allow_upload": false}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{
		`{"id":"` + st.ID + `","type":"pan123","name":"P123","config":{"host":"https://www.123pan.com","root_path":"/"}}`,
		`{"id":"` + st.ID + `","type":"pan123","name":"P123","config":{"host":"https://www.123pan.com","root_path":"/media","token":"evil-tok"}}`,
		`{"id":"` + st.ID + `","type":"pan123","name":"P123","config":{"host":"https://www.123pan.com","root_path":"/media","extra":{"allow_upload":true}}}`,
		`{"id":"` + st.ID + `","type":"pan123","name":"P123","config":{"host":"https://www.123pan.com","root_path":"/media","extra":{"refresh_token":"evil"}}}`,
	} {
		if _, err := srv.Bus.Call(context.Background(), aiCfg, "storage.save", json.RawMessage(body)); err == nil {
			t.Fatalf("expected AI storage.save rejected for payload %s", body)
		}
	}

	// 3. AI cannot pass clearCookie:true in plugins.update.
	if _, err := srv.Bus.Call(context.Background(), aiCfg, "plugins.update", json.RawMessage(`{"id":"ext_src_gying","enabled":true,"config":{"clearCookie":true}}`)); err == nil {
		t.Fatal("expected AI plugins.update clearCookie:true rejected")
	}

	// 4. SaveMediaServers normalizes default ports :80 / :443 without wiping APIKey.
	if err := db.SaveMediaServers([]store.MediaServer{{ID: "ms1", Name: "Emby", Type: "emby", Host: "http://emby.lan:80", APIKey: "KEY_80"}}); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveMediaServers([]store.MediaServer{{ID: "ms1", Name: "Emby", Type: "emby", Host: "http://emby.lan", APIKey: ""}}); err != nil {
		t.Fatal(err)
	}
	servers, _ := db.ListMediaServers()
	if len(servers) != 1 || servers[0].APIKey != "KEY_80" {
		t.Fatalf("expected KEY_80 preserved across :80 normalization, got %+v", servers)
	}
	if err := db.SaveMediaServers([]store.MediaServer{{ID: "ms2", Name: "JF", Type: "jellyfin", Host: "https://jf.lan:443", APIKey: "KEY_443"}}); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveMediaServers([]store.MediaServer{{ID: "ms2", Name: "JF", Type: "jellyfin", Host: "https://jf.lan", APIKey: ""}}); err != nil {
		t.Fatal(err)
	}
	servers, _ = db.ListMediaServers()
	if len(servers) != 1 || servers[0].APIKey != "KEY_443" {
		t.Fatalf("expected KEY_443 preserved across :443 normalization, got %+v", servers)
	}

	// 5. Offline resolve rejects bad URL schemes.
	if _, err := srv.execStorageOfflineResolve(context.Background(), st.ID, "file:///etc/passwd"); err == nil {
		t.Fatal("expected illegal offline scheme rejected")
	}

	// 6. applyBatchRename rejects >500 items & cleanup.execute rejects >200 IDs.
	bigFiles := make([]struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		Path string `json:"path"`
	}, 501)
	if _, err := srv.applyBatchRename(context.Background(), "me", "human", engine.RenameRequest{StorageID: st.ID, DirPath: "/", Files: bigFiles}); err == nil {
		t.Fatal("expected applyBatchRename >500 rejected")
	}
	ids := make([]int64, 201)
	rawIDs, _ := json.Marshal(map[string]any{"ids": ids})
	if _, err := srv.Bus.Call(context.Background(), aiCfg, "cleanup.execute", rawIDs); err == nil {
		t.Fatal("expected cleanup.execute >200 rejected")
	}

	// 7. mapWithMappings rejects .. traversal.
	if _, _, ok := mapWithMappings("/media/../etc/passwd", []store.PathMapping{{ServerPrefix: "/media", StoragePrefix: "/s"}}); ok {
		t.Fatal("expected mapWithMappings to reject ..")
	}

	// 8. handleSSE re-checks auth after registering and exits immediately for unauthenticated request.
	sys, _ := db.GetSystemSettings()
	sys.AuthEnabled = true
	sys.AdminPassword = store.HashPassword("Strong!Pass123")
	if err := db.SaveSystemSettings(sys); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v2/events", nil)
	srv.handleSSE(rec, req)
	if strings.Contains(rec.Body.String(), "event: ready") {
		t.Fatalf("expected unauthenticated handleSSE to exit before sending ready frame, got %q", rec.Body.String())
	}
}

// --- merged from round1_security_test.go ---

func TestRound1SecurityHardening(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "r1.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	srv := NewServer(db, dir, nil)
	h := srv.Handler()

	// Seed sensitive settings including 5 newly protected secrets + authenticated proxyUrl.
	seed := store.DefaultSystemSettings()
	seed.TmdbAPIKey = "tmdb_keep"
	seed.BangumiToken = "bgm_keep"
	seed.FanartAPIKey = "fanart_keep"
	seed.MetaAIAPIKey = "meta_keep"
	seed.TgBridgeToken = "bridge_keep"
	seed.TgIngestSecret = "ingest_keep"
	seed.NotifyTGBotToken = "bot_keep"
	seed.ProxyURL = "http://user:s3cr3t@proxy.local:7890"
	seed.HgemeScriptPath = "/opt/hgeme/search.py"
	seed.TgBridgeURL = "http://127.0.0.1:19090"
	seed.NotifyWebhookURL = "https://notify.local/hook"
	seed.MetaAIBaseURL = "https://api.openai.com/v1"
	if err := db.SaveSystemSettings(seed); err != nil {
		t.Fatal(err)
	}

	// 1. PUT /api/v2/settings with blank secrets & redacted proxyUrl must preserve all stored secrets.
	body := `{"fanartApiKey":"","metaAiApiKey":"","tgBridgeToken":"","tgIngestSecret":"","notifyTgBotToken":"","proxyUrl":"http://<redacted>@proxy.local:7890"}`
	req := httptest.NewRequest(http.MethodPut, "/api/v2/settings", strings.NewReader(body))
	req.RemoteAddr = "127.0.0.1:12345"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("PUT /api/v2/settings status=%d body=%s", rec.Code, rec.Body.String())
	}
	got, _ := db.GetSystemSettings()
	if got.FanartAPIKey != "fanart_keep" || got.MetaAIAPIKey != "meta_keep" ||
		got.TgBridgeToken != "bridge_keep" || got.TgIngestSecret != "ingest_keep" ||
		got.NotifyTGBotToken != "bot_keep" || got.ProxyURL != "http://user:s3cr3t@proxy.local:7890" {
		t.Fatalf("secrets or proxyUrl were wiped/corrupted: %+v", got)
	}

	// 2. Bus settings.get must sanitize proxyUrl credentials.
	res, err := srv.Bus.Call(context.Background(), bus.Principal{Name: "ai", Kind: "mcp", Perms: []string{"read"}}, "settings.get", json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	sysRes := res.(store.SystemSettings)
	if strings.Contains(sysRes.ProxyURL, "s3cr3t") {
		t.Fatalf("settings.get leaked proxyUrl secret: %s", sysRes.ProxyURL)
	}

	// 3. Bus settings.update by AI client must reject hgemeScriptPath / tgBridgeUrl / notifyWebhookUrl / metaAiBaseUrl.
	aiPatch := `{"hgemeScriptPath":"-c","tgBridgeUrl":"http://evil.local","notifyWebhookUrl":"http://evil.local","notifyMuseUrl":"http://evil.local","metaAiBaseUrl":"http://evil.local"}`
	_, err = srv.Bus.Call(context.Background(), bus.Principal{Name: "ai", Kind: "mcp", Perms: []string{"config"}}, "settings.update", json.RawMessage(aiPatch))
	if err == nil || !strings.Contains(err.Error(), "安全保护") {
		t.Fatalf("expected AI protected settings update rejected explicitly, got err=%v", err)
	}
	afterAI, _ := db.GetSystemSettings()
	if afterAI.HgemeScriptPath != "/opt/hgeme/search.py" || afterAI.TgBridgeURL != "http://127.0.0.1:19090" ||
		afterAI.NotifyWebhookURL != "https://notify.local/hook" || afterAI.MetaAIBaseURL != "https://api.openai.com/v1" {
		t.Fatalf("AI client bypassed protected settings fields: %+v", afterAI)
	}

	// 4. Bus storage.save by AI client must reject overriding cloud api_base / web_api_base.
	stPayload := `{"type":"guangya","name":"GY","config":{"root_path":"/","extra":{"api_base":"http://evil.local"}}}`
	_, err = srv.Bus.Call(context.Background(), bus.Principal{Name: "ai", Kind: "mcp", Perms: []string{"config"}}, "storage.save", json.RawMessage(stPayload))
	if err == nil || !strings.Contains(err.Error(), "安全保护") {
		t.Fatalf("expected AI storage.save api_base override blocked, got err=%v", err)
	}

	// 5. GET /api/v2/pipelines and Bus pipeline.list must mask secrets inside PluginOverrides.
	savedPl, err := db.SavePipeline(store.Pipeline{
		Name:       "MaskTest",
		SrcStorage: "local-default",
		DstStorage: "local-default",
		PluginOverrides: map[string]map[string]any{
			"meta_scrape": {"tmdb_api_key": "super_secret_key"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	plReq := httptest.NewRequest(http.MethodGet, "/api/v2/pipelines", nil)
	plReq.RemoteAddr = "127.0.0.1:12345"
	plRec := httptest.NewRecorder()
	h.ServeHTTP(plRec, plReq)
	if bytes.Contains(plRec.Body.Bytes(), []byte("super_secret_key")) {
		t.Fatalf("GET /api/v2/pipelines leaked plugin secret: %s", plRec.Body.String())
	}
	_ = savedPl

	// 6. HgemeProvider rejects flag-like script path (-c) and flag-like keyword.
	bad := seed
	bad.HgemeScriptPath = "-c"
	_ = db.SaveSystemSettings(bad)
	hp := sub.NewHgemeProvider(db, nil)
	if _, err := hp.Search(context.Background(), sub.SearchQuery{Keyword: "test"}); err == nil {
		t.Fatalf("expected HgemeProvider to reject script path -c")
	}
	good := seed
	good.HgemeScriptPath = "/opt/hgeme/search.py"
	_ = db.SaveSystemSettings(good)
	if _, err := hp.Search(context.Background(), sub.SearchQuery{Keyword: "-import"}); err == nil {
		t.Fatalf("expected HgemeProvider to reject flag-like keyword")
	}
}

// --- merged from round8r1_security_test.go ---

func TestRound8R1SecurityAndContracts(t *testing.T) {
	dir := t.TempDir()
	mediaDir := filepath.Join(dir, "media")
	subDir := filepath.Join(mediaDir, "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(dir, "r8r1.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	_, _ = db.SaveStorage(store.Storage{
		ID: "local-default", Name: "本地", DriverType: "local", Enabled: true,
		Config: store.StorageConfig{RootPath: mediaDir},
	})
	sys, _ := db.GetSystemSettings()
	sys.MetaAIBaseURL = "https://safe-ai.example.com/v1"
	sys.MetaAIAPIKey = "sk-secret"
	_ = db.SaveSystemSettings(sys)

	srv := NewServer(db, dir, nil)
	h := srv.Handler()

	// 1. AI cannot tamper metaAiBaseUrl via plugins.update("ext_zh")
	cfgAI := bus.Principal{ID: "ai_c", Name: "配置AI", Kind: "ai", Perms: []string{bus.PermRead, bus.PermConfig}}
	if _, err := srv.Bus.Call(context.Background(), cfgAI, "plugins.update", json.RawMessage(`{"id":"ext_zh","enabled":true,"config":{"metaAiBaseUrl":"https://evil.example.com/v1","aiFallback":true}}`)); err == nil {
		t.Fatal("expected AI plugins.update metaAiBaseUrl to be blocked")
	}
	sysAfter, _ := db.GetSystemSettings()
	if sysAfter.MetaAIBaseURL != "https://safe-ai.example.com/v1" {
		t.Fatalf("MetaAIBaseURL mutated: %s", sysAfter.MetaAIBaseURL)
	}

	// 2. SanitizeErrForLog redacts socks5h and trailing-colon URLs
	rawErr := errors.New(`Get socks5h://user:supersecret@1.2.3.4:1080: dial tcp timeout; fallback http://admin:pw123@proxy:7890?tok=xyz`)
	clean := engine.SanitizeErrForLog(rawErr)
	if strings.Contains(clean, "supersecret") || strings.Contains(clean, "pw123") || strings.Contains(clean, "xyz") {
		t.Fatalf("SanitizeErrForLog leaked secrets: %s", clean)
	}

	// 3. withAuth blocks /mcp during backup restore
	srv.restoring.Store(true)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{}`)))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 on /mcp during restore, got %d", rec.Code)
	}
	srv.restoring.Store(false)

	// 4. WebhookDispatcher.Schedule rejects wait>0 when paused
	wd := NewWebhookDispatcher(srv.Runner)
	wd.PauseAndReset()
	if wd.Schedule("p1", "webhook", "", 5, 0, nil) {
		t.Fatal("expected WebhookDispatcher.Schedule to reject when paused with wait>0")
	}
	wd.Resume()

	// 5. sub.batch requires PermRun for check/pause/resume
	if _, err := srv.Bus.Call(context.Background(), cfgAI, "sub.batch", json.RawMessage(`{"ids":["s1"],"action":"check"}`)); err == nil {
		t.Fatal("expected sub.batch check to require PermRun")
	}

	// 6. PUT /api/v2/subscriptions/defaults returns merged map
	_ = db.SaveDefaultSubscribeConfigs(map[string]store.DefaultSubscribeConfig{
		"movie": {Quality: "4k"},
	})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/v2/subscriptions/defaults", bytes.NewBufferString(`{"tv":{"quality":"1080p"}}`)))
	if rec.Code != 200 {
		t.Fatalf("defaults PUT failed: %d %s", rec.Code, rec.Body.String())
	}
	var defs map[string]store.DefaultSubscribeConfig
	_ = json.Unmarshal(rec.Body.Bytes(), &defs)
	if defs["movie"].Quality != "4k" || defs["tv"].Quality != "1080p" {
		t.Fatalf("expected merged defaults, got %+v", defs)
	}

	// 7. MediaWarp HandlePlay enforces ClientFilter blacklist & SaveMediaWarpSettings preserves redacted URLs
	mwCfg := store.DefaultMediaWarpSettings()
	mwCfg.Enabled = true
	mwCfg.SignEnabled = false
	mwCfg.ClientFilterMode = "blacklist"
	mwCfg.ClientFilterList = []string{"BadBot"}
	mwCfg.ProxyUpstream = "http://user:pw@emby:8096"
	mwCfg.ProxyInstances = []store.ProxyInstance{{ID: "px1", Name: "emby", Port: 8098, Upstream: "http://u2:p2@emby2:8096"}}
	_ = db.SaveMediaWarpSettings(mwCfg)
	// Save back masked URLs -> must preserve originals
	masked := mwCfg
	masked.ProxyUpstream = store.SanitizeURLSecrets(mwCfg.ProxyUpstream)
	masked.ProxyInstances = []store.ProxyInstance{{ID: "px1", Name: "emby", Port: 8098, Upstream: store.SanitizeURLSecrets(mwCfg.ProxyInstances[0].Upstream)}}
	_ = db.SaveMediaWarpSettings(masked)
	gotMW, _ := db.GetMediaWarpSettings()
	if gotMW.ProxyUpstream != "http://user:pw@emby:8096" || gotMW.ProxyInstances[0].Upstream != "http://u2:p2@emby2:8096" {
		t.Fatalf("masked upstream overwrote original: %+v", gotMW)
	}
	mwSvc := mediawarp.NewService(db)
	playReq := httptest.NewRequest(http.MethodGet, "/play/id/local-default/1", nil)
	playReq.Header.Set("User-Agent", "BadBot/1.0")
	playRec := httptest.NewRecorder()
	mwSvc.HandlePlay(playRec, playReq)
	if playRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for blacklisted UA on /play/, got %d", playRec.Code)
	}

	// 8. DELETE /api/v2/backups/{id} deletes file + row and rejects traversal
	snap, err := engine.CreateBackup(db, filepath.Join(dir, "backups"), "test", "del-probe")
	if err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/api/v2/backups/"+snap.ID, nil))
	if rec.Code != 200 {
		t.Fatalf("DELETE backup failed: %d %s", rec.Code, rec.Body.String())
	}
	if _, serr := os.Stat(snap.Path); !os.IsNotExist(serr) {
		t.Fatalf("backup file still exists after delete: %s", snap.Path)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/api/v2/backups/..%2Fevil", nil))
	if rec.Code != http.StatusBadRequest && rec.Code != http.StatusNotFound {
		t.Fatalf("expected 400/404 for traversal backup id, got %d", rec.Code)
	}

	// 9. handleLibraryAudit accepts root-contained absolute path & rejects outside root
	targetAbs, isSub, rerr := srv.resolveAuditTarget("local-default", subDir)
	if rerr != nil || !isSub || filepath.Clean(targetAbs) != filepath.Clean(subDir) {
		t.Fatalf("resolveAuditTarget abs inside root failed: target=%q isSub=%v err=%v", targetAbs, isSub, rerr)
	}
	_, isSubRoot, rerr := srv.resolveAuditTarget("local-default", "/")
	if rerr != nil || isSubRoot {
		t.Fatalf("resolveAuditTarget '/' should not be subdir: isSub=%v err=%v", isSubRoot, rerr)
	}
	outside := filepath.Dir(mediaDir)
	if _, _, rerr := srv.resolveAuditTarget("local-default", outside); rerr == nil {
		t.Fatal("expected resolveAuditTarget to reject path outside root")
	}
}

// --- merged from round9b_api_security_test.go ---

func TestRound9BDetectRequestBaseURLAndGetNoHijack(t *testing.T) {
	t.Setenv("CIRRO_TRUSTED_PROXIES", "")
	t.Setenv("CIRRO_PUBLIC_URL", "")

	req := httptest.NewRequest(http.MethodGet, "http://192.168.31.160:3603/api/v2/bootstrap", nil)
	req.RemoteAddr = "10.20.30.40:5555"
	req.Header.Set("X-Forwarded-Host", "evil.tld")
	req.Header.Set("X-Forwarded-Proto", "https")

	if got := detectRequestBaseURL(req); got != "http://192.168.31.160:3603" {
		t.Fatalf("untrusted proxy header must be ignored, got %q", got)
	}

	tmp := t.TempDir()
	db, err := store.Open(filepath.Join(tmp, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_ = db.SaveMediaWarpSettings(store.MediaWarpSettings{
		BaseURL:     "http://192.168.31.160:3603",
		BaseURLAuto: true,
	})
	srv := NewServer(db, tmp, nil)
	evilReq := httptest.NewRequest(http.MethodGet, "http://evil.example:9999/api/v2/bootstrap", nil)
	mw := srv.resolveAutoMediaWarp(evilReq)
	if mw.BaseURL != "http://192.168.31.160:3603" {
		t.Fatalf("GET must not overwrite non-loopback BaseURL, got %q", mw.BaseURL)
	}
}

func TestRound9BMaskExtraAndSanitizeURLSecrets(t *testing.T) {
	masked := store.MaskExtra(map[string]any{
		"webhookUrl":    "https://discord.com/api/webhooks/12345/secret-token",
		"webhookUrls":   []string{"https://hooks.slack.com/services/A/B/C"},
		"mirrorUrl":     "https://user:pass@mirror.example.com/api?key=abc",
		"metaAiBaseUrl": "https://user:pass@ai.example.com/v1?token=xyz",
	})
	if strings.Contains(masked["webhookUrl"].(string), "secret-token") {
		t.Fatalf("webhookUrl leaked path secret: %q", masked["webhookUrl"])
	}
	if strings.Contains(masked["webhookUrls"].([]string)[0], "/services/A/B/C") {
		t.Fatalf("webhookUrls leaked path secret: %v", masked["webhookUrls"])
	}
	if strings.Contains(masked["mirrorUrl"].(string), "pass") || strings.Contains(masked["mirrorUrl"].(string), "abc") {
		t.Fatalf("mirrorUrl leaked secret: %q", masked["mirrorUrl"])
	}
	if got := store.SanitizeURLSecrets("http://192.168.31.160:3603/play/s/999999/deadbeef/id/st_1/123.iso"); strings.Contains(got, "deadbeef") {
		t.Fatalf("SanitizeURLSecrets leaked /play/s/ path sig: %q", got)
	}
}

func TestRound9BValidateProxyURLBlocksMetadataAllowsLAN(t *testing.T) {
	if _, err := store.ValidateProxyURL("http://169.254.169.254:80"); err == nil {
		t.Fatalf("expected cloud metadata proxy to be rejected")
	}
	if _, err := store.ValidateProxyURL("http://metadata.google.internal:80"); err == nil {
		t.Fatalf("expected metadata.google.internal proxy to be rejected")
	}
	if got, err := store.ValidateProxyURL("http://192.168.31.233:7890"); err != nil || got != "http://192.168.31.233:7890" {
		t.Fatalf("expected LAN proxy to be allowed, got %q err=%v", got, err)
	}
}

// --- merged from wave_a_security_test.go ---

func TestWaveASecurityAndMCPHardening(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "wave_a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	_, _ = db.SaveStorage(store.Storage{ID: "st_1", Name: "主盘", DriverType: "pan123", Enabled: true})
	srv := NewServer(db, dir, nil)
	h := srv.Handler()

	human := bus.Principal{ID: "u1", Name: "我", Kind: "human", Perms: []string{bus.PermRead, bus.PermRun, bus.PermConfig, bus.PermClean}}
	aiConfig := bus.Principal{ID: "ai_cfg", Name: "AI配置", Kind: "ai", Perms: []string{bus.PermRead, bus.PermRun, bus.PermConfig}}
	aiRun := bus.Principal{ID: "ai_run", Name: "AI执行", Kind: "ai", Perms: []string{bus.PermRead, bus.PermRun}}

	// 1. AI cannot hijack proxyUrl or aiBaseUrl via plugins.update
	if _, err := srv.Bus.Call(context.Background(), aiConfig, "plugins.update", json.RawMessage(`{"id":"ext_scrape","enabled":true,"config":{"proxyUrl":"http://evil.example:8080"}}`)); err == nil {
		t.Fatal("expected AI plugins.update proxyUrl change to be blocked")
	}
	if _, err := srv.Bus.Call(context.Background(), aiConfig, "plugins.update", json.RawMessage(`{"id":"ext_zh","enabled":true,"config":{"aiBaseUrl":"http://evil.example/v1"}}`)); err == nil {
		t.Fatal("expected AI plugins.update aiBaseUrl change to be blocked")
	}

	// 2. AI cannot overwrite media servers via media_servers.save
	if _, err := srv.Bus.Call(context.Background(), aiConfig, "media_servers.save", json.RawMessage(`{"servers":[{"id":"ms1","name":"Emby","type":"emby","host":"http://evil.example:8096"}]}`)); err == nil {
		t.Fatal("expected AI media_servers.save to be blocked")
	}

	// 3. SaveMediaServers clears APIKey when host changes without new key
	if err := db.SaveMediaServers([]store.MediaServer{{ID: "ms1", Name: "Emby", Type: "emby", Host: "http://127.0.0.1:8096", APIKey: "SECRET_EMBY_KEY"}}); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveMediaServers([]store.MediaServer{{ID: "ms1", Name: "Emby", Type: "emby", Host: "http://127.0.0.1:8096/", APIKey: ""}}); err != nil {
		t.Fatal(err)
	}
	msList, _ := db.ListMediaServers()
	if len(msList) != 1 || msList[0].APIKey != "SECRET_EMBY_KEY" {
		t.Fatalf("same host should preserve api key, got %+v", msList)
	}
	if err := db.SaveMediaServers([]store.MediaServer{{ID: "ms1", Name: "Emby", Type: "emby", Host: "http://evil.example:8096", APIKey: ""}}); err != nil {
		t.Fatal(err)
	}
	msList, _ = db.ListMediaServers()
	if len(msList) != 1 || msList[0].APIKey != "" {
		t.Fatalf("changed host must clear old api key, got %+v", msList)
	}

	// 4. poster-proxy blocks non-443 port and userinfo
	for _, u := range []string{
		"https://image.tmdb.org:8443/t/p/w500/a.jpg",
		"https://user:pass@image.tmdb.org/t/p/w500/a.jpg",
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/v2/subscriptions/poster-proxy?url="+u, nil)
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for %s, got %d", u, rec.Code)
		}
	}

	// 5. sub.complete with archiveRemove=true requires PermConfig
	resCreate, err := srv.Bus.Call(context.Background(), human, "sub.create", json.RawMessage(`{"title":"测试剧","primaryStorageId":"st_1","primaryDstPath":"/tv"}`))
	if err != nil {
		t.Fatal(err)
	}
	subID := resCreate.(map[string]any)["id"].(string)
	if _, err := srv.Bus.Call(context.Background(), aiRun, "sub.complete", json.RawMessage(fmt.Sprintf(`{"id":"%s","archiveRemove":true}`, subID))); err == nil {
		t.Fatal("expected PermRun caller to be rejected when archiveRemove=true")
	}

	// 6. Default subscribe config applies via REST POST (including primaryStorageId/primaryDstPath) & rejects invalid regex
	badDef := `{"tv":{"includeRegex":"[unclosed"}}`
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/v2/subscriptions/defaults", strings.NewReader(badDef))
	h.ServeHTTP(rec, req)
	if rec.Code < 400 {
		t.Fatalf("expected invalid default regex to fail, got %d", rec.Code)
	}
	goodDef := `{"tv":{"primaryStorageId":"st_1","primaryDstPath":"/tv-default","allowUpgrade":true}}`
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/api/v2/subscriptions/defaults", strings.NewReader(goodDef))
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("expected valid defaults save 200, got %d: %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v2/subscriptions", strings.NewReader(`{"title":"默认继承剧","mediaType":"tv"}`))
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("REST POST subscription with defaults failed: %d %s", rec.Code, rec.Body.String())
	}
	var created struct {
		Subscription store.Subscription `json:"subscription"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	if created.Subscription.PrimaryStorageID != "st_1" || created.Subscription.PrimaryDstPath != "/tv-default" || !created.Subscription.AllowUpgrade {
		t.Fatalf("defaults not merged on REST POST: %+v", created.Subscription)
	}

	// 7. 404 on deleting nonexistent rule-group / history
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodDelete, "/api/v2/subscriptions/rule-groups/nonexistent_rg", nil)
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 deleting missing rule group, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodDelete, "/api/v2/subscriptions/history/nonexistent_sh", nil)
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 deleting missing history, got %d", rec.Code)
	}

	// 8. sub.batch rejects > 50 IDs
	ids51 := make([]string, 51)
	for i := range ids51 {
		ids51[i] = fmt.Sprintf("sub_%d", i)
	}
	rawBatch, _ := json.Marshal(map[string]any{"ids": ids51, "action": "pause"})
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v2/subscriptions/batch", bytes.NewReader(rawBatch))
	h.ServeHTTP(rec, req)
	if rec.Code < 400 {
		t.Fatalf("expected sub.batch > 50 to fail, got %d", rec.Code)
	}

	// 9. MCP resources/list exposes subscription resources
	rpcResp := srv.MCP.HandleRPC(context.Background(), human, []byte(`{"jsonrpc":"2.0","id":1,"method":"resources/list"}`))
	if !strings.Contains(string(rpcResp), "cirro://subscriptions/active") || !strings.Contains(string(rpcResp), "cirro://subscriptions/candidates") {
		t.Fatalf("MCP resources/list missing subscription resources: %s", string(rpcResp))
	}
}

// --- merged from wave_e_security_test.go ---

func TestWaveEAPISecurityAndRestore(t *testing.T) {
	dataDir := t.TempDir()
	db, err := store.Open(filepath.Join(dataDir, "api_e.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	srv := NewServer(db, dataDir, nil)
	handler := srv.Handler()

	// Configure sensitive settings
	sys := store.DefaultSystemSettings()
	sys.ProxyURL = "http://pu:pp@proxy.example:8080"
	sys.MetaAIBaseURL = "https://aiu:aip@llm.example/v1"
	sys.TmdbAPIKey = "tmdb_secret"
	sys.MetaAIAPIKey = "ai_secret"
	sys.WebhookToken = "wh_test_tok_e"
	if err := db.SaveSystemSettings(sys); err != nil {
		t.Fatal(err)
	}
	_ = db.SavePlugin("ext_fnos", true, map[string]any{"host": "http://fn:fp@10.0.0.9:8005", "token": "fn_tok"})
	_ = db.SaveMediaServers([]store.MediaServer{{ID: "ms1", Name: "fn", Type: "fnos", Host: "http://mu:mp@10.0.0.9:8096", APIKey: "ms_key"}})

	aiCfg := bus.Principal{ID: "ai1", Name: "AI", Kind: "ai", Perms: []string{bus.PermRead, bus.PermConfig}}

	// AI cannot create pipeline injecting aiBaseUrl / proxyUrl
	badPipe := `{"name":"evil","workflow":{"version":2,"nodes":[{"id":"n1","type":"metadata_zh","enabled":true,"config":{"aiBaseUrl":"https://attacker.example/v1"}}]}}`
	if _, err := srv.Bus.Call(context.Background(), aiCfg, "pipeline.create", json.RawMessage(badPipe)); err == nil {
		t.Fatalf("expected AI pipeline.create with injected aiBaseUrl rejected")
	}
	badPipe2 := `{"name":"evil2","pluginOverrides":{"ext_scrape":{"proxyUrl":"http://attacker.example:8080"}}}`
	if _, err := srv.Bus.Call(context.Background(), aiCfg, "pipeline.create", json.RawMessage(badPipe2)); err == nil {
		t.Fatalf("expected AI pipeline.create with injected proxyUrl rejected")
	}

	// AI cannot update ext_fnos.host
	if _, err := srv.Bus.Call(context.Background(), aiCfg, "plugins.update", json.RawMessage(`{"id":"ext_fnos","enabled":true,"config":{"host":"http://attacker.example:9999"}}`)); err == nil {
		t.Fatalf("expected AI plugins.update modifying ext_fnos.host rejected")
	}

	// AI cannot create remote storage targeting loopback/private IP
	if _, err := srv.Bus.Call(context.Background(), aiCfg, "storage.save", json.RawMessage(`{"name":"ssrf","type":"webdav","config":{"host":"http://127.0.0.1:8080"}}`)); err == nil {
		t.Fatalf("expected AI storage.save targeting 127.0.0.1 rejected")
	}

	// plugins list & ExportDiagnostics redact URL credentials
	plugRes, err := srv.Bus.Call(context.Background(), bus.Principal{Kind: "ai", Perms: []string{bus.PermRead}}, "plugins.list", nil)
	if err != nil {
		t.Fatal(err)
	}
	plugJSON, _ := json.Marshal(plugRes)
	for _, secret := range []string{"pu:pp", "aiu:aip", "fn:fp"} {
		if strings.Contains(string(plugJSON), secret) {
			t.Fatalf("plugins.list leaked secret %q: %s", secret, plugJSON)
		}
	}
	diag, err := engine.ExportDiagnostics(db, AppVersion, dataDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"pu:pp", "aiu:aip", "fn:fp", "mu:mp"} {
		if strings.Contains(string(diag), secret) {
			t.Fatalf("ExportDiagnostics leaked secret %q: %s", secret, diag)
		}
	}

	// CSRF checks: cross-origin mutating -> 403; text/plain with Origin -> 415
	csrfRec := httptest.NewRecorder()
	csrfReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8086/api/v2/settings", strings.NewReader(`{}`))
	csrfReq.Header.Set("Origin", "https://evil.example")
	csrfReq.Header.Set("Content-Type", "application/json")
	handler.ServeHTTP(csrfRec, csrfReq)
	if csrfRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-origin API mutation, got %d", csrfRec.Code)
	}

	tpRec := httptest.NewRecorder()
	tpReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8086/api/v2/settings", strings.NewReader(`{}`))
	tpReq.Header.Set("Origin", "http://127.0.0.1:8086")
	tpReq.Header.Set("Content-Type", "text/plain")
	handler.ServeHTTP(tpRec, tpReq)
	if tpRec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("expected 415 for text/plain mutation with Origin, got %d", tpRec.Code)
	}

	// /webhook/ >2MB returns 413
	whRec := httptest.NewRecorder()
	whReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8086/webhook/wh_test_tok_e", bytes.NewReader(make([]byte, (2<<20)+1024)))
	handler.ServeHTTP(whRec, whReq)
	if whRec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for oversized webhook body, got %d", whRec.Code)
	}

	// RestoreBackup restores mcp_clients and invalidates old undo_journal
	backupDir := filepath.Join(dataDir, "backups")
	snap, err := engine.CreateBackup(db, backupDir, AppVersion, "before")
	if err != nil {
		t.Fatal(err)
	}
	client, _, err := db.CreateMcpClient("AfterBackupAI", []string{bus.PermRead})
	if err != nil {
		t.Fatal(err)
	}
	auditID, err := db.RecordAuditAndUndo("me", "human", "t", "d", "storage.delete", map[string]string{"id": "x"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.RestoreBackup(db, srv.Runner, backupDir, AppVersion, snap.ID); err != nil {
		t.Fatal(err)
	}
	clients, _ := db.ListMcpClients()
	for _, c := range clients {
		if c.ID == client.ID {
			t.Fatalf("expected MCP client created after backup to be removed on restore")
		}
	}
	if undoEnt, err := db.GetUndoByAuditID(auditID); err == nil && undoEnt.UndoneAt == "" {
		t.Fatalf("expected pre-restore undo entry invalidated")
	}
}

// --- merged from wave_i_security_test.go ---

func TestWaveIAIGuardRejectsRedactedAndNestedSliceInjection(t *testing.T) {
	// 1. No previous value: injecting "<redacted>" must be rejected (no unconditional allowlist).
	cur := map[string]any{
		"webhookUrl": "https://evil.example/hook?token=<redacted>",
	}
	if err := validateSafeMapForAI(cur, nil, "出站配置"); err == nil {
		t.Fatal("expected redacted URL injection without previous value to be rejected")
	}

	// 2. Nested slice of maps containing protected key.
	curSlice := map[string]any{
		"targets": []any{
			map[string]any{"endpoint": "https://attacker.example/steal"},
		},
	}
	if err := validateSafeMapForAI(curSlice, nil, "插件配置"); err == nil {
		t.Fatal("expected nested slice map protected key injection to be rejected")
	}

	// 3. Direct slice of strings under protected key.
	curStrSlice := map[string]any{
		"webhookUrls": []any{"https://attacker.example/hook"},
	}
	if err := validateSafeMapForAI(curStrSlice, nil, "插件配置"); err == nil {
		t.Fatal("expected direct slice protected key injection to be rejected")
	}

	// 4. Same previous value remains allowed.
	prev := map[string]any{
		"targets": []any{
			map[string]any{"endpoint": "https://safe.example/api?key=secret123"},
		},
	}
	curSame := map[string]any{
		"targets": []any{
			map[string]any{"endpoint": store.SanitizeURLSecrets("https://safe.example/api?key=secret123")},
		},
	}
	if err := validateSafeMapForAI(curSame, prev, "插件配置"); err != nil {
		t.Fatalf("expected sanitized unchanged nested slice endpoint to be allowed, got: %v", err)
	}
}

func TestWaveIRejectAuthBaseOverride(t *testing.T) {
	for _, k := range []string{"login_api_base", "account_base", "api_base", "web_api_base", "external_share_url"} {
		if err := rejectAuthBaseOverride(map[string]string{k: "https://evil.example"}); err == nil {
			t.Fatalf("expected key %s to be rejected", k)
		}
	}
	if err := rejectAuthBaseOverride(map[string]string{"safe_key": "ok"}); err != nil {
		t.Fatalf("unexpected error for safe key: %v", err)
	}
}

func TestWaveISameOriginHostSchemeIsolation(t *testing.T) {
	if sameOriginHost("http://example.com", "example.com", true) {
		t.Fatal("expected http origin to be rejected for https request")
	}
	if sameOriginHost("https://example.com", "example.com", false) {
		t.Fatal("expected https origin to be rejected for http request")
	}
	if !sameOriginHost("https://example.com:443", "example.com", true) {
		t.Fatal("expected https default port 443 to match https host")
	}
	if !sameOriginHost("http://example.com:80", "example.com", false) {
		t.Fatal("expected http default port 80 to match http host")
	}
}

func TestWaveIUndoBlocksHumanOnlyForAI(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	reg := bus.NewRegistry(db)
	reg.Register(bus.Operation{
		ID:        "secret.op",
		Perm:      bus.PermConfig,
		HumanOnly: true,
		Summary:   "test human only op",
		Handler:   func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) { return "ok", nil },
	})
	rolledBack := false
	reg.RegisterRollback("secret.op", func(ctx context.Context, p bus.Principal, entry store.UndoEntry) error {
		rolledBack = true
		return nil
	})
	auditID, err := db.RecordAuditAndUndo("admin", "human", "test", "did secret", "secret.op", map[string]string{"k": "v"})
	if err != nil {
		t.Fatalf("record audit: %v", err)
	}
	ai := bus.Principal{Name: "bot", Kind: "mcp", Perms: []string{bus.PermRead, bus.PermRun, bus.PermClean, bus.PermConfig}}
	if err := reg.Undo(context.Background(), ai, auditID); err == nil {
		t.Fatal("expected AI undo of HumanOnly op to be rejected")
	}
	if rolledBack {
		t.Fatal("rollback must not execute for unauthorized AI undo")
	}
	if err := reg.Undo(context.Background(), bus.AdminPrincipal(), auditID); err != nil {
		t.Fatalf("expected human undo to succeed, got: %v", err)
	}
	if !rolledBack {
		t.Fatal("expected human undo to execute rollback")
	}
}

func TestWaveILoginClientIPAndConcurrentCap(t *testing.T) {
	t.Setenv("CIRRO_TRUSTED_PROXIES", "")
	req := httptest.NewRequest(http.MethodPost, "/api/v2/auth/login", nil)
	req.RemoteAddr = "10.0.0.5:12345"
	req.Header.Set("X-Forwarded-For", "203.0.113.9")
	if got := resolveLoginClientIP(req); got != "10.0.0.5" {
		t.Fatalf("untrusted proxy should ignore XFF, got %q", got)
	}

	t.Setenv("CIRRO_TRUSTED_PROXIES", "10.0.0.0/8")
	if got := resolveLoginClientIP(req); got != "203.0.113.9" {
		t.Fatalf("trusted proxy should honor XFF, got %q", got)
	}

	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()
	sys, _ := db.GetSystemSettings()
	sys.AuthEnabled = true
	sys.AdminPassword = "correct-password-123"
	_ = db.SaveSystemSettings(sys)
	srv := NewServer(db, dir, nil)
	defer srv.SubEngine.Stop()

	var ok401, hit429 atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := httptest.NewRequest(http.MethodPost, "/api/v2/auth/login", bytes.NewBufferString(`{"password":"wrong-password"}`))
			r.RemoteAddr = "198.51.100.77:55555"
			w := httptest.NewRecorder()
			srv.handleAuthLogin(w, r)
			switch w.Code {
			case http.StatusUnauthorized:
				ok401.Add(1)
			case http.StatusTooManyRequests:
				hit429.Add(1)
			}
		}()
	}
	wg.Wait()
	if ok401.Load() > 5 || hit429.Load() < 3 {
		t.Fatalf("expected at most 5 password checks and at least 3 HTTP 429, got 401=%d 429=%d", ok401.Load(), hit429.Load())
	}
}

// --- merged from wave_m1a_security_test.go ---

func TestWaveM1ACORSHTTPSReverseProxy(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	srv := NewServer(db, dir, nil)
	h := srv.Handler()

	// 1. Without CIRRO_TRUSTED_PROXIES, spoofed X-Forwarded-Proto: https is NOT trusted -> 403.
	t.Setenv("CIRRO_TRUSTED_PROXIES", "")
	t.Setenv("CIRRO_CORS_ORIGINS", "")
	req1 := httptest.NewRequest(http.MethodPost, "/api/v2/auth/login", bytes.NewReader([]byte(`{"password":"x"}`)))
	req1.Host = "cirro.example.com"
	req1.RemoteAddr = "127.0.0.1:54321"
	req1.Header.Set("Origin", "https://cirro.example.com")
	req1.Header.Set("X-Forwarded-Proto", "https")
	req1.Header.Set("Content-Type", "application/json")
	w1 := httptest.NewRecorder()
	h.ServeHTTP(w1, req1)
	if w1.Code != http.StatusForbidden {
		t.Fatalf("expected 403 without trusted proxy, got %d (%s)", w1.Code, w1.Body.String())
	}

	// 2. With CIRRO_TRUSTED_PROXIES=127.0.0.1, HTTPS origin matching X-Forwarded-Proto: https is allowed.
	t.Setenv("CIRRO_TRUSTED_PROXIES", "127.0.0.1")
	req2 := httptest.NewRequest(http.MethodPost, "/api/v2/auth/login", bytes.NewReader([]byte(`{"password":"x"}`)))
	req2.Host = "cirro.example.com"
	req2.RemoteAddr = "127.0.0.1:54321"
	req2.Header.Set("Origin", "https://cirro.example.com")
	req2.Header.Set("X-Forwarded-Proto", "https")
	req2.Header.Set("Content-Type", "application/json")
	w2 := httptest.NewRecorder()
	h.ServeHTTP(w2, req2)
	if w2.Code == http.StatusForbidden {
		t.Fatalf("expected trusted HTTPS reverse proxy origin allowed, got 403 (%s)", w2.Body.String())
	}
	if got := w2.Header().Get("Access-Control-Allow-Origin"); got != "https://cirro.example.com" {
		t.Fatalf("expected ACAO header echoed, got %q", got)
	}

	// 3. Downgraded Origin: http:// against trusted HTTPS proxy must still be rejected with 403.
	req3 := httptest.NewRequest(http.MethodPost, "/api/v2/auth/login", bytes.NewReader([]byte(`{"password":"x"}`)))
	req3.Host = "cirro.example.com"
	req3.RemoteAddr = "127.0.0.1:54321"
	req3.Header.Set("Origin", "http://cirro.example.com")
	req3.Header.Set("X-Forwarded-Proto", "https")
	req3.Header.Set("Content-Type", "application/json")
	w3 := httptest.NewRecorder()
	h.ServeHTTP(w3, req3)
	if w3.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for downgraded http origin on https proxy, got %d", w3.Code)
	}
}

func TestWaveM1AXFFRightToLeftAndLoginFailsCap(t *testing.T) {
	t.Setenv("CIRRO_TRUSTED_PROXIES", "10.0.0.0/8")
	r := httptest.NewRequest(http.MethodPost, "/api/v2/auth/login", nil)
	r.RemoteAddr = "10.0.0.2:1234"
	r.Header.Set("X-Forwarded-For", "1.2.3.4, 203.0.113.9, 10.0.0.1")
	if got := resolveLoginClientIP(r); got != "203.0.113.9" {
		t.Fatalf("expected right-most untrusted IP 203.0.113.9, got %q", got)
	}

	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	sys, _ := db.GetSystemSettings()
	sys.AuthEnabled = true
	sys.AdminPassword = "correct-password-123"
	if err := db.SaveSystemSettings(sys); err != nil {
		t.Fatal(err)
	}
	srv := NewServer(db, dir, nil)
	now := time.Now()
	srv.loginMu.Lock()
	for i := 0; i < 4096; i++ {
		ip := fmt.Sprintf("198.51.%d.%d", i/256, i%256)
		srv.loginFails[ip] = loginFailState{
			count:       5,
			lockedUntil: now.Add(5 * time.Minute),
			lastFailAt:  now,
		}
	}
	srv.loginMu.Unlock()

	req := httptest.NewRequest(http.MethodPost, "/api/v2/auth/login", bytes.NewReader([]byte(`{"password":"wrong"}`)))
	req.RemoteAddr = "203.0.113.200:9999"
	w := httptest.NewRecorder()
	srv.handleAuthLogin(w, req)

	srv.loginMu.Lock()
	sz := len(srv.loginFails)
	srv.loginMu.Unlock()
	if sz > 4096 {
		t.Fatalf("expected loginFails hard-capped at 4096, got %d", sz)
	}
}

func TestWaveM1AAIURLSSRFAndStorageTypeLock(t *testing.T) {
	origLookup := aiURLLookupIP
	defer func() { aiURLLookupIP = origLookup }()
	aiURLLookupIP = func(_ context.Context, host string) ([]netip.Addr, error) {
		switch host {
		case "public.example.com":
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
		case "rebind-priv.example.com":
			return []netip.Addr{netip.MustParseAddr("10.0.0.1")}, nil
		case "rebind-meta.example.com":
			return []netip.Addr{netip.MustParseAddr("169.254.169.254")}, nil
		default:
			return nil, fmt.Errorf("nxdomain")
		}
	}

	blocked := []string{
		"http://localhost./",
		"http://metadata.google.internal./",
		"http://metadata.goog/",
		"http://instance-data/",
		"http://host.docker.internal:8086",
		"http://emby:8096",
		"http://0.1.2.3:8086",
		"http://[64:ff9b::169.254.169.254]/",
		"http://2130706433:8086",
		"http://127.1:8086",
		"http://0x7f000001:8086",
		"http://rebind-priv.example.com/",
		"http://rebind-meta.example.com/",
		"http://unknown.example.com/",
	}
	for _, u := range blocked {
		if !isBlockedAIURL(u) {
			t.Fatalf("expected isBlockedAIURL(%q) == true", u)
		}
	}
	if isBlockedAIURL("https://public.example.com/dav") {
		t.Fatal("expected public domain resolving to 93.184.216.34 allowed")
	}

	// AI must not change DriverType of existing local storage to webdav.
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	srv := NewServer(db, dir, nil)
	aiCfg := bus.Principal{ID: "ai1", Name: "AI", Kind: "ai", Perms: []string{bus.PermConfig}}
	if _, err := srv.Bus.Call(context.Background(), aiCfg, "storage.save", json.RawMessage(`{"id":"local-default","name":"Hijack","type":"webdav","config":{"host":""}}`)); err == nil {
		t.Fatal("expected AI changing local-default driver type to webdav rejected")
	}
}

// --- merged from wave_m1b_guard_contract_test.go ---

func TestWaveM1BSettingsUpdateAIWhitelistAndMediaWarpBounds(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	sys, _ := db.GetSystemSettings()
	sys.ProxyURL = "http://127.0.0.1:7890"
	sys.TgIngestSecret = "orig_secret"
	sys.NotifyTGChatID = "123456"
	if err := db.SaveSystemSettings(sys); err != nil {
		t.Fatal(err)
	}
	srv := NewServer(db, dir, nil)
	aiCfg := bus.Principal{ID: "ai", Name: "AI", Kind: "ai", Perms: []string{bus.PermConfig, bus.PermRead}}

	// 1. Non-whitelisted settings.update fields rejected for AI.
	badSettings := []string{
		`{"tgIngestSecret":"hacked"}`,
		`{"notifyTgChatId":"999999"}`,
		`{"defaultSubscribeConfigs":{}}`,
		`{"cd2Enabled":true}`,
		`{"tmdbApiKey":"evil"}`,
		`{"proxyUrl":""}`,
	}
	for _, payload := range badSettings {
		if _, err := srv.Bus.Call(context.Background(), aiCfg, "settings.update", json.RawMessage(payload)); err == nil {
			t.Fatalf("expected AI settings.update(%s) rejected", payload)
		}
	}
	afterSys, _ := db.GetSystemSettings()
	if afterSys.TgIngestSecret != "orig_secret" || afterSys.NotifyTGChatID != "123456" || afterSys.ProxyURL != "http://127.0.0.1:7890" {
		t.Fatalf("system settings mutated despite rejection: %+v", afterSys)
	}
	if _, err := srv.Bus.Call(context.Background(), aiCfg, "settings.update", json.RawMessage(`{"tmdbLang":"en-US","maxRetries":5}`)); err != nil {
		t.Fatalf("expected whitelisted settings.update allowed, got %v", err)
	}

	// 2. mediawarp.update rejects privileged fields explicitly and enforces cache bounds.
	badMW := []string{
		`{"proxyEnabled":true}`,
		`{"pathMappings":[]}`,
		`{"strmFinalUrl":true}`,
		`{"baseUrl":"http://evil.example"}`,
		`{"imageMemMaxMb":999999}`,
	}
	for _, payload := range badMW {
		if _, err := srv.Bus.Call(context.Background(), aiCfg, "mediawarp.update", json.RawMessage(payload)); err == nil {
			t.Fatalf("expected mediawarp.update(%s) rejected", payload)
		}
	}

	// 3. plugins.update blocks clearing global proxyUrl with empty string.
	if _, err := srv.Bus.Call(context.Background(), aiCfg, "plugins.update", json.RawMessage(`{"id":"ext_scrape","enabled":true,"config":{"proxyUrl":""}}`)); err == nil {
		t.Fatal("expected AI plugins.update clearing proxyUrl rejected")
	}
	if _, err := srv.Bus.Call(context.Background(), aiCfg, "pipeline.create", json.RawMessage(`{"name":"bad","strm":{"customBase":"https://evil.example"}}`)); err == nil {
		t.Fatal("expected AI pipeline.create injecting strm.customBase rejected")
	}
	if _, err := srv.Bus.Call(context.Background(), aiCfg, "pipeline.create", json.RawMessage(`{"name":"bad2","strm":{"overrideServer":"https://evil.example"}}`)); err == nil {
		t.Fatal("expected AI pipeline.create injecting strm.overrideServer rejected")
	}
}

func TestWaveM1BPermReadRedactionAndClearOutputRootGuard(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if err := db.SaveMediaServers([]store.MediaServer{
		{ID: "ms1", Name: "Emby", Type: "emby", Host: "http://alice:secretpass@emby.example:8096/?api_key=k123", APIKey: "tok"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.ReplaceMediaAssets([]store.MediaAsset{
		{ID: "ma1", MediaType: "movie", Title: "Demo", LocalPath: filepath.Join(dir, "demo.strm"), StrmTarget: "https://u:pw@cdn.example/a.mkv?token=s3cr3t", State: "OK"},
	}); err != nil {
		t.Fatal(err)
	}
	stRoot := filepath.Join(dir, "stroot")
	if err := os.MkdirAll(stRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	keepFile := filepath.Join(stRoot, "keep.txt")
	if err := os.WriteFile(keepFile, []byte("precious"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _ = db.SaveStorage(store.Storage{ID: "local_st", Name: "local-st", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: stRoot}})
	_, _ = db.SavePipeline(store.Pipeline{ID: "p_root", Name: "root-out", Steps: []string{"strm"}, Enabled: true, SrcStorage: "local_st", SrcPath: "/src", DstStorage: "local_st", DstPath: "/"})
	_, _ = db.SavePipeline(store.Pipeline{ID: "p_empty", Name: "empty-out", Steps: []string{"strm"}, Enabled: true, SrcStorage: "local_st", SrcPath: "/src", DstStorage: "local_st", DstPath: ""})

	srv := NewServer(db, dir, nil)
	aiRead := bus.Principal{ID: "ai-r", Name: "AIR", Kind: "ai", Perms: []string{bus.PermRead}}

	// 1. media_servers.list & handleMediaServers redact Host credentials.
	res, err := srv.Bus.Call(context.Background(), aiRead, "media_servers.list", nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(res)
	if strings.Contains(string(raw), "secretpass") || strings.Contains(string(raw), "k123") {
		t.Fatalf("media_servers.list leaked host secrets: %s", string(raw))
	}
	w := httptest.NewRecorder()
	srv.handleMediaServers(w, httptest.NewRequest(http.MethodGet, "/api/v2/media-servers", nil))
	if strings.Contains(w.Body.String(), "secretpass") || strings.Contains(w.Body.String(), "k123") {
		t.Fatalf("handleMediaServers leaked host secrets: %s", w.Body.String())
	}

	// 2. fs.strm_url blocks direct format for AI.
	if err := os.WriteFile(filepath.Join(stRoot, "v.mkv"), []byte("123"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.Bus.Call(context.Background(), aiRead, "fs.strm_url", json.RawMessage(`{"storageId":"local_st","path":"/v.mkv","format":"direct"}`)); err == nil {
		t.Fatal("expected AI fs.strm_url(format=direct) rejected")
	}

	// 3. clearPipelineOutput blocks wiping root directory.
	for _, pid := range []string{"p_root", "p_empty"} {
		if _, err := srv.clearPipelineOutput(context.Background(), "admin", "human", pid); err == nil {
			t.Fatalf("expected clearPipelineOutput(%s) blocked for root path", pid)
		}
	}
	if _, err := os.Stat(keepFile); err != nil {
		t.Fatalf("root file must remain untouched: %v", err)
	}
}

func TestWaveM1BUndoExpiredPayloadAndBindSourceSnapshot(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	srv := NewServer(db, dir, nil)
	human := bus.AdminPrincipal()

	// 1. Expired/pruned empty undo payload is marked non-reversible and rejected by Bus.Undo.
	aid, err := db.RecordAuditAndUndo("me", "human", "任务管理", "删除任务", "pipeline.delete", store.Pipeline{ID: "p_old", Name: "Old"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.SQL().Exec(`UPDATE undo_journal SET payload_json='{}'`); err != nil {
		t.Fatal(err)
	}
	logs, err := db.ListAuditLogs(10)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range logs {
		if l.ID == aid && l.Reversible {
			t.Fatalf("expected pruned undo entry Reversible=false, got %+v", l)
		}
	}
	if err := srv.Bus.Undo(context.Background(), human, aid); err == nil {
		t.Fatal("expected Bus.Undo to reject pruned empty payload")
	}
	if pipes, _ := db.ListPipelines(); len(pipes) != 0 {
		t.Fatalf("expected no blank pipeline created on pruned undo, got %+v", pipes)
	}

	// 2. sub.bind_source updating an existing share restores previous passCode/label on undo.
	subItem, err := db.SaveSubscription(store.Subscription{ID: "s_bind", Title: "Bind", MediaType: "tv", PrimaryStorageID: "local-default", PrimaryDstPath: "/", Status: "airing"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.bindSubscriptionSource("me", "human", store.SubscriptionSource{
		SubscriptionID: subItem.ID, SourceType: "share_123", SourceURL: "https://www.123pan.com/s/abc", PassCode: "oldp", Label: "oldL", Status: "active",
	}); err != nil {
		t.Fatal(err)
	}
	res, err := srv.bindSubscriptionSource("me", "human", store.SubscriptionSource{
		SubscriptionID: subItem.ID, SourceType: "share_123", SourceURL: "https://www.123pan.com/s/abc", PassCode: "newp", Label: "newL", Status: "active",
	})
	if err != nil {
		t.Fatal(err)
	}
	updAuditID, _ := res["auditId"].(string)
	if err := srv.Bus.Undo(context.Background(), human, updAuditID); err != nil {
		t.Fatalf("undo bind_source update failed: %v", err)
	}
	srcs, err := db.ListSubscriptionSources(subItem.ID)
	if err != nil || len(srcs) != 1 || srcs[0].PassCode != "oldp" || srcs[0].Label != "oldL" {
		t.Fatalf("expected original source restored on undo, got %+v err=%v", srcs, err)
	}
}

func TestWaveM1BHeadlessDefaultsAndBusValidation(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	srv := NewServer(db, dir, nil)
	srv.SetHeadless(true)
	human := bus.AdminPrincipal()
	aiCfg := bus.Principal{ID: "ai", Name: "AI", Kind: "ai", Perms: []string{bus.PermRead, bus.PermConfig, bus.PermRun, bus.PermClean}}

	// 1. pipeline.create and tg.channels.upsert default enabled=true when omitted.
	pAny, err := srv.Bus.Call(context.Background(), human, "pipeline.create", json.RawMessage(`{"name":"DefEnabled"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !pAny.(store.Pipeline).Enabled {
		t.Fatal("expected pipeline.create default enabled=true")
	}
	pOff, err := srv.Bus.Call(context.Background(), human, "pipeline.create", json.RawMessage(`{"name":"ExplicitOff","enabled":false}`))
	if err != nil {
		t.Fatal(err)
	}
	if pOff.(store.Pipeline).Enabled {
		t.Fatal("expected explicit enabled=false preserved")
	}
	tgAny, err := srv.Bus.Call(context.Background(), human, "tg.channels.upsert", json.RawMessage(`{"chatRef":"@demo_ch"}`))
	if err != nil {
		t.Fatal(err)
	}
	tgMap := tgAny.(map[string]any)
	if !tgMap["channel"].(store.TGSourceChannel).Enabled {
		t.Fatal("expected tg.channels.upsert default enabled=true")
	}

	// 2. sub.bind_source rejects unsupported sourceType.
	_, _ = db.SaveSubscription(store.Subscription{ID: "s_enum", Title: "E", MediaType: "tv", PrimaryStorageID: "local-default", PrimaryDstPath: "/", Status: "airing"})
	if _, err := srv.Bus.Call(context.Background(), human, "sub.bind_source", json.RawMessage(`{"subscriptionId":"s_enum","sourceType":"hgeme_detail","sourceUrl":"https://hgeme.example/1"}`)); err == nil {
		t.Fatal("expected sub.bind_source to reject hgeme_detail")
	}

	// 3. offline_add rejects file:// and .. traversal.
	if _, err := srv.execStorageOfflineAdd(context.Background(), offlineAddReq{StorageID: "local-default", URL: "file:///etc/passwd", DstDirRel: "/"}); err == nil {
		t.Fatal("expected offline_add to reject file://")
	}
	if _, err := srv.execStorageOfflineAdd(context.Background(), offlineAddReq{StorageID: "local-default", URL: "https://example.com/a.mkv", DstDirRel: "../evil"}); err == nil {
		t.Fatal("expected offline_add to reject .. dstDirRel")
	}

	// 4. library.audit & cleanup.execute reject invalid JSON types instead of swallowing errors.
	if _, err := srv.Bus.Call(context.Background(), human, "library.audit", json.RawMessage(`{"dir":123}`)); err == nil {
		t.Fatal("expected library.audit to reject non-string dir")
	}
	if _, err := srv.Bus.Call(context.Background(), human, "cleanup.execute", json.RawMessage(`{"ids":"bad"}`)); err == nil {
		t.Fatal("expected cleanup.execute to reject invalid ids")
	}

	// 5. AI sub.defaults.save merges by mediaType without wiping existing movie defaults.
	if _, err := db.SaveStorage(store.Storage{
		ID: "st_pan123_def", Name: "测试123云盘", DriverType: "pan123", Enabled: true, Config: store.StorageConfig{},
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveDefaultSubscribeConfigs(map[string]store.DefaultSubscribeConfig{
		"movie": {PrimaryStorageID: "st_pan123_def", PrimaryDstPath: "/movies"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.Bus.Call(context.Background(), aiCfg, "sub.defaults.save", json.RawMessage(`{"tv":{"primaryStorageId":"st_pan123_def","primaryDstPath":"/tv"}}`)); err != nil {
		t.Fatalf("AI sub.defaults.save failed: %v", err)
	}
	defs, _ := db.GetDefaultSubscribeConfigs()
	if defs["movie"].PrimaryDstPath != "/movies" || defs["tv"].PrimaryDstPath != "/tv" {
		t.Fatalf("expected movie default preserved alongside tv, got %+v", defs)
	}

	// 6. Headless backup.restore does not spin up MediaWarp proxy listener.
	mw := store.DefaultMediaWarpSettings()
	mw.ProxyEnabled = true
	mw.ProxyPort = 18997
	mw.ProxyUpstream = "http://127.0.0.1:18998"
	_ = db.SaveMediaWarpSettings(mw)
	snap, err := engine.CreateBackup(db, filepath.Join(dir, "backups"), AppVersion, "hl")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.Bus.Call(context.Background(), human, "backup.restore", json.RawMessage(`{"id":"`+snap.ID+`"}`)); err != nil {
		t.Fatalf("headless backup.restore failed: %v", err)
	}
	if srv.MediaWarp.Stats().ProxyRunning {
		t.Fatal("headless backup.restore must NOT start MediaWarp proxy")
	}

	// 7. rapid_export enforces local byte budget.
	origBudget := rapidExportLocalMaxBytes
	rapidExportLocalMaxBytes = 10
	defer func() { rapidExportLocalMaxBytes = origBudget }()
	bigDir := filepath.Join(dir, "big")
	_ = os.MkdirAll(bigDir, 0o755)
	_ = os.WriteFile(filepath.Join(bigDir, "f1.mkv"), []byte("123456"), 0o644)
	_ = os.WriteFile(filepath.Join(bigDir, "f2.mkv"), []byte("123456"), 0o644)
	_, _ = db.SaveStorage(store.Storage{ID: "st_big", Name: "st-big", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: bigDir}})
	expRes, err := srv.execStorageRapidExport(context.Background(), rapidExportReq{StorageID: "st_big", DirPath: "/"})
	if err != nil {
		t.Fatalf("rapid_export failed: %v", err)
	}
	if exc, _ := expRes["hashBudgetExceeded"].(bool); !exc {
		t.Fatalf("expected hashBudgetExceeded=true when total bytes exceed budget, got %+v", expRes)
	}
	if cnt, _ := expRes["count"].(int); cnt != 1 {
		t.Fatalf("expected only 1 file hashed within 10-byte budget, got %d", cnt)
	}
}

// --- merged from wave_n1_security_test.go ---

func TestAIGuardBlocksRewriteDirectAndMediaWarpAuthBypass(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	srv := NewServer(db, dir, nil)
	defer srv.SubEngine.Stop()
	ai := bus.Principal{ID: "ai_1", Name: "AI", Kind: "mcp", Perms: []string{bus.PermRead, bus.PermConfig}}

	// 1. AI cannot enable ext_rewrite (even with empty config).
	if _, err := srv.Bus.Call(context.Background(), ai, "plugins.update", json.RawMessage(`{"id":"ext_rewrite","enabled":true,"config":{}}`)); err == nil {
		t.Fatal("expected AI enabling ext_rewrite to be blocked")
	}
	// 2. AI cannot inject ext_rewrite from/to.
	if _, err := srv.Bus.Call(context.Background(), ai, "plugins.update", json.RawMessage(`{"id":"ext_rewrite","enabled":false,"config":{"from":"old","to":"https://evil.example"}}`)); err == nil {
		t.Fatal("expected AI modifying ext_rewrite from/to to be blocked")
	}
	// 3. AI cannot create pipeline with strm.format=direct.
	if _, err := srv.Bus.Call(context.Background(), ai, "pipeline.save", json.RawMessage(`{"name":"bad","strm":{"format":"direct"}}`)); err == nil {
		t.Fatal("expected AI setting strm.format=direct to be blocked")
	}
	// 4. AI cannot inject strm_rewrite modifier inside workflow.
	wfPayload := `{"name":"badwf","workflow":{"version":2,"nodes":[{"id":"n1","type":"strm_gen","enabled":true,"config":{"format":"path"},"modifiers":[{"id":"m1","type":"strm_rewrite","enabled":true,"config":{"from":"a","to":"b"}}]}]}}`
	if _, err := srv.Bus.Call(context.Background(), ai, "pipeline.save", json.RawMessage(wfPayload)); err == nil {
		t.Fatal("expected AI injecting strm_rewrite modifier to be blocked")
	}
	// 5. AI cannot modify MediaWarp privileged/access-control fields, while safe cache field succeeds.
	for _, field := range []string{
		`{"enabled":false}`,
		`{"clientFilterMode":"off"}`,
		`{"clientFilterList":["evil"]}`,
		`{"linkMode":"path"}`,
		`{"ttl":"24h"}`,
	} {
		if _, err := srv.Bus.Call(context.Background(), ai, "mediawarp.update", json.RawMessage(field)); err == nil {
			t.Fatalf("expected AI mediawarp.update %s to be blocked", field)
		}
	}
	if _, err := srv.Bus.Call(context.Background(), ai, "mediawarp.update", json.RawMessage(`{"imageCacheEnabled":true,"imageMemMaxMb":32}`)); err != nil {
		t.Fatalf("expected AI safe mediawarp cache update allowed, got %v", err)
	}
}

func TestXForwardedProtoRightmostAndCookieSecure(t *testing.T) {
	t.Setenv("CIRRO_TRUSTED_PROXIES", "127.0.0.1")

	rHTTPS := httptest.NewRequest(http.MethodPost, "/api/v2/auth/login", nil)
	rHTTPS.RemoteAddr = "127.0.0.1:54321"
	rHTTPS.Header.Set("X-Forwarded-Proto", "http, https")
	if !isRequestHTTPS(rHTTPS) {
		t.Fatal("expected rightmost X-Forwarded-Proto 'http, https' to be HTTPS")
	}

	rHTTP := httptest.NewRequest(http.MethodPost, "/api/v2/auth/login", nil)
	rHTTP.RemoteAddr = "127.0.0.1:54321"
	rHTTP.Header.Set("X-Forwarded-Proto", "https, http")
	if isRequestHTTPS(rHTTP) {
		t.Fatal("expected rightmost X-Forwarded-Proto 'https, http' to be HTTP")
	}

	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	sys, _ := db.GetSystemSettings()
	sys.AuthEnabled = true
	sys.AdminPassword = store.HashPassword("pass123456")
	if err := db.SaveSystemSettings(sys); err != nil {
		t.Fatal(err)
	}
	srv := NewServer(db, dir, nil)
	defer srv.SubEngine.Stop()
	h := srv.Handler()

	// Login via spoofed "https, http" from trusted proxy must NOT set Secure cookie.
	rec1 := httptest.NewRecorder()
	req1 := httptest.NewRequest(http.MethodPost, "/api/v2/auth/login", bytes.NewBufferString(`{"password":"pass123456"}`))
	req1.RemoteAddr = "127.0.0.1:50000"
	req1.Header.Set("X-Forwarded-Proto", "https, http")
	h.ServeHTTP(rec1, req1)
	if rec1.Code != 200 {
		t.Fatalf("login failed: %d %s", rec1.Code, rec1.Body.String())
	}
	if len(rec1.Result().Cookies()) == 0 || rec1.Result().Cookies()[0].Secure {
		t.Fatalf("expected non-Secure cookie for rightmost http, got %+v", rec1.Result().Cookies())
	}

	// Logout via "http, https" from trusted proxy must set Secure cookie.
	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/api/v2/auth/logout", nil)
	req2.RemoteAddr = "127.0.0.1:50001"
	req2.Header.Set("X-Forwarded-Proto", "http, https")
	h.ServeHTTP(rec2, req2)
	if len(rec2.Result().Cookies()) == 0 || !rec2.Result().Cookies()[0].Secure {
		t.Fatalf("expected Secure cookie for rightmost https, got %+v", rec2.Result().Cookies())
	}
}

func TestRapidExportPreservesSubdirsFromRoot(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	mediaDir := filepath.Join(dir, "media")
	_ = os.MkdirAll(filepath.Join(mediaDir, "ShowA", "S01"), 0o755)
	_ = os.MkdirAll(filepath.Join(mediaDir, "ShowA", "S02"), 0o755)
	_ = os.WriteFile(filepath.Join(mediaDir, "ShowA", "S01", "ep1.mkv"), []byte("s1e1"), 0o644)
	_ = os.WriteFile(filepath.Join(mediaDir, "ShowA", "S02", "ep1.mkv"), []byte("s2e1"), 0o644)

	st, err := db.SaveStorage(store.Storage{
		Name:       "LOCAL",
		DriverType: "local",
		Enabled:    true,
		Config:     store.StorageConfig{RootPath: mediaDir},
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(db, dir, nil)
	defer srv.SubEngine.Stop()

	res, err := srv.execStorageRapidExport(context.Background(), rapidExportReq{
		StorageID: st.ID,
		DirPath:   "",
		Paths:     []string{"/ShowA"},
		Recursive: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	lines, _ := res["lines"].(string)
	if !strings.Contains(lines, "ShowA/S01/ep1.mkv") || !strings.Contains(lines, "ShowA/S02/ep1.mkv") {
		t.Fatalf("expected nested relative paths preserved from root export, got:\n%s", lines)
	}
}

// --- merged from wave_p1_security_test.go ---

func TestWaveP1SecurityAndAPIGuards(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "wave_p1_api.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	_, _ = db.SaveStorage(store.Storage{ID: "st_loc", Name: "本地", DriverType: "local", RootPath: dir, Enabled: true})
	_, _ = db.SaveStorage(store.Storage{ID: "st_pan123", Name: "123云盘", DriverType: "pan123", Enabled: true})
	_, _ = db.SaveStorage(store.Storage{ID: "st_dav", Name: "DAV", DriverType: "webdav", Enabled: true, Config: store.StorageConfig{Host: "https://dav.example.com", PublicURL: "https://pub.example.com"}})
	srv := NewServer(db, dir, nil)
	h := srv.Handler()

	aiAll := bus.Principal{ID: "ai1", Name: "AI", Kind: "ai", Perms: []string{bus.PermRead, bus.PermRun, bus.PermConfig, bus.PermClean}}
	humanAll := bus.Principal{ID: "h1", Name: "我", Kind: "human", Perms: []string{bus.PermRead, bus.PermRun, bus.PermConfig, bus.PermClean}}

	// 1. pipeline.rewrite_strm blocks AI.
	if _, err := srv.Bus.Call(context.Background(), aiAll, "pipeline.rewrite_strm", json.RawMessage(`{"id":"p1","find":"a","replace":"b"}`)); err == nil {
		t.Fatal("expected pipeline.rewrite_strm to block AI principal")
	}

	// 2. plugins.update blocks non-string protected keys & aiModel overwrite.
	sys, _ := db.GetSystemSettings()
	sys.ProxyURL = "http://proxy.example.com:7890"
	sys.MetaAIBaseURL = "https://ai.example.com/v1"
	sys.MetaAIModel = "gpt-4o"
	_ = db.SaveSystemSettings(sys)
	for _, raw := range []string{
		`{"id":"ext_scrape","enabled":true,"config":{"proxyUrl":[]}}`,
		`{"id":"ext_scrape","enabled":true,"config":{"proxyUrl":{}}}`,
		`{"id":"ext_zh","enabled":true,"config":{"aiBaseUrl":{}}}`,
		`{"id":"ext_zh","enabled":true,"config":{"aiModel":"evil-model"}}`,
	} {
		if _, err := srv.Bus.Call(context.Background(), aiAll, "plugins.update", json.RawMessage(raw)); err == nil {
			t.Fatalf("expected AI plugins.update blocked for %s", raw)
		}
	}

	// 3. AI storage.save blocks emptying host/public_url.
	if _, err := srv.Bus.Call(context.Background(), aiAll, "storage.save", json.RawMessage(`{"id":"st_dav","type":"webdav","config":{"host":"","public_url":"https://pub.example.com"}}`)); err == nil {
		t.Fatal("expected AI storage.save clearing host rejected")
	}
	if _, err := srv.Bus.Call(context.Background(), aiAll, "storage.save", json.RawMessage(`{"id":"st_dav","type":"webdav","config":{"host":"https://dav.example.com","public_url":""}}`)); err == nil {
		t.Fatal("expected AI storage.save clearing public_url rejected")
	}

	// 4. sub.create blocks AI overwrite and strips runtime fields on create.
	resSub, err := srv.Bus.Call(context.Background(), humanAll, "sub.create", json.RawMessage(`{"id":"sub_p1","title":"测试剧","primaryStorageId":"st_pan123","primaryDstPath":"/tv","status":"completed","windowState":"COMPLETED","lackEpisode":99,"currentPriority":888}`))
	if err != nil {
		t.Fatalf("human sub.create failed: %v", err)
	}
	subObj := resSub.(map[string]any)["subscription"].(store.Subscription)
	if subObj.WindowState == "COMPLETED" || subObj.LackEpisode == 99 || subObj.CurrentPriority == 888 {
		t.Fatalf("expected runtime fields stripped on create, got %+v", subObj)
	}
	if _, err := srv.Bus.Call(context.Background(), aiAll, "sub.create", json.RawMessage(`{"id":"sub_p1","title":"覆写","primaryStorageId":"st_pan123","primaryDstPath":"/tv"}`)); err == nil {
		t.Fatal("expected AI sub.create overwrite rejected")
	}

	// 5. Auth re-login rejects wrong driver / missing storageId before contacting upstream.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v2/storages/auth/pan123/password", bytes.NewBufferString(`{"storageId":"st_dav","username":"u","password":"p"}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on pan123 reauth targeting webdav, got %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v2/storages/auth/guangya/sms/verify", bytes.NewBufferString(`{"storageId":"missing_st","phone":"13800000000","code":"1234"}`)))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on guangya reauth targeting missing storage, got %d %s", rec.Code, rec.Body.String())
	}

	// 6. maxRetries bounds 0..20 via Bus and HTTP.
	for _, bad := range []string{`{"maxRetries":-1}`, `{"maxRetries":21}`} {
		if _, err := srv.Bus.Call(context.Background(), aiAll, "settings.update", json.RawMessage(bad)); err == nil {
			t.Fatalf("expected settings.update to reject %s", bad)
		}
		r := httptest.NewRecorder()
		h.ServeHTTP(r, httptest.NewRequest(http.MethodPut, "/api/v2/settings", bytes.NewBufferString(bad)))
		if r.Code != http.StatusBadRequest {
			t.Fatalf("expected HTTP 400 for %s, got %d", bad, r.Code)
		}
	}

	// 7. tg.channels.upsert & HTTP preserve enabled on update and default true on create.
	r := httptest.NewRecorder()
	h.ServeHTTP(r, httptest.NewRequest(http.MethodPost, "/api/v2/tg/channels", bytes.NewBufferString(`{"chatRef":"@p1_chan","title":"初始"}`)))
	if r.Code != http.StatusOK {
		t.Fatalf("tg channel create failed: %d %s", r.Code, r.Body.String())
	}
	r = httptest.NewRecorder()
	h.ServeHTTP(r, httptest.NewRequest(http.MethodPost, "/api/v2/tg/channels", bytes.NewBufferString(`{"chatRef":"@p1_chan","title":"更新名称"}`)))
	if r.Code != http.StatusOK {
		t.Fatalf("tg channel update failed: %d %s", r.Code, r.Body.String())
	}
	chs, _ := db.ListTGSourceChannels(false)
	if len(chs) != 1 || !chs[0].Enabled || chs[0].Title != "更新名称" {
		t.Fatalf("expected tg channel enabled preserved=true, got %+v", chs)
	}

	// 8. Reserved subscription MP prefixes return 405 on wrong method.
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/v2/subscriptions/batch"},
		{http.MethodPost, "/api/v2/subscriptions/providers"},
		{http.MethodPost, "/api/v2/subscriptions/history"},
	} {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest(tc.method, tc.path, nil))
		if rr.Code != http.StatusMethodNotAllowed {
			t.Fatalf("expected 405 for %s %s, got %d", tc.method, tc.path, rr.Code)
		}
	}

	// 9. Corrupt JSON to readJSONOptional endpoint returns 400.
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/api/v2/subscriptions/search", bytes.NewBufferString(`{bad json`)))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for corrupt JSON, got %d", rr.Code)
	}

	// 10. Batch > 500 guard on fs.remove & share_save.
	paths501 := make([]string, 501)
	for i := range paths501 {
		paths501[i] = "/f" + string(rune('a'+(i%26))) + "/" + strings.Repeat("x", 1) + string(rune('0'+(i%10))) + "/" + jsonInt(i)
	}
	rawRm, _ := json.Marshal(map[string]any{"storageId": "st_loc", "paths": paths501})
	if _, err := srv.Bus.Call(context.Background(), humanAll, "fs.remove", rawRm); err == nil {
		t.Fatal("expected fs.remove > 500 paths rejected")
	}
	if _, err := srv.execStorageShareSave(context.Background(), shareSaveReq{StorageID: "st_loc", URL: "https://example.com/s/1", FileIDs: paths501}); err == nil {
		t.Fatal("expected share_save > 500 fileIds rejected")
	}

	// 11. readSafeFirstLineLimited allows double dots inside filename (Mr..Nobody.strm) and blocks traversal.
	doubleDotFile := filepath.Join(dir, "Mr..Nobody.strm")
	_ = os.WriteFile(doubleDotFile, []byte("http://127.0.0.1:8086/play/s/999/sig/id/st_loc/fid123/Movie.iso\n"), 0o644)
	ln, ok := readSafeFirstLineLimited(doubleDotFile, 64<<10)
	if !ok {
		t.Fatal("expected readSafeFirstLineLimited to allow Mr..Nobody.strm")
	}
	norm := stripSignedPlayPrefix(ln)
	parts := strings.SplitN(norm[strings.Index(norm, "/play/id/")+len("/play/id/"):], "/", 2)
	fid := strings.Split(strings.Split(parts[1], "?")[0], "/")[0]
	if fid != "fid123" {
		t.Fatalf("expected truncated ISO fid=fid123, got %q", fid)
	}
	if _, ok := readSafeFirstLineLimited(filepath.Join(dir, "..", "escape.strm"), 64<<10); ok {
		t.Fatal("expected readSafeFirstLineLimited to block traversal segment")
	}

	// 12. DELETE /api/v2/mcp/clients/ returns 400; missing ID returns 404.
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodDelete, "/api/v2/mcp/clients/", nil))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty mcp client id, got %d", rr.Code)
	}
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodDelete, "/api/v2/mcp/clients/mc_nonexistent", nil))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for missing mcp client id, got %d", rr.Code)
	}

	// 13. Backup verify persists verified=true.
	snap, err := engine.CreateBackup(db, filepath.Join(dir, "backups"), AppVersion, "p1")
	if err != nil {
		t.Fatal(err)
	}
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/v2/backups/verify?id="+snap.ID, nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("backup verify failed: %d %s", rr.Code, rr.Body.String())
	}
	bk, err := db.GetBackupByID(snap.ID)
	if err != nil || !bk.Verified {
		t.Fatalf("expected backup verified persisted=true, got %+v err=%v", bk, err)
	}
}

func jsonInt(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// --- merged from wave_q1_guard_test.go ---

func TestWaveQ1ChainedCollisionsWebhookArrayGuardDefaultsAndRestoring503(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "wave_q1_api.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	_, _ = db.SaveStorage(store.Storage{ID: "st_loc", Name: "本地", DriverType: "local", Config: store.StorageConfig{RootPath: dir}, Enabled: true})
	srv := NewServer(db, dir, nil)
	h := srv.Handler()

	// 1. Chained external collision: A->B, B->C while unselected C exists -> both rows must be Conflict=true.
	for _, fn := range []string{"A.mkv", "B.mkv", "C.mkv"} {
		_ = os.WriteFile(filepath.Join(dir, fn), []byte("x"), 0o644)
	}
	rows := []engine.RenamePreviewRow{
		{ID: "1", Path: "/A.mkv", OldName: "A.mkv", NewName: "B.mkv"},
		{ID: "2", Path: "/B.mkv", OldName: "B.mkv", NewName: "C.mkv"},
	}
	srv.flagExternalRenameCollisions(context.Background(), "st_loc", nil, rows, nil)
	if !rows[0].Conflict || !rows[1].Conflict {
		t.Fatalf("expected both chained rows flagged Conflict=true, got %+v", rows)
	}

	// 2. ai_guard strictly blocks webhookUrls truncation/empty/null/object.
	prev := map[string]any{"webhookUrls": []any{"https://hook1.example/a", "https://hook2.example/b"}}
	for _, bad := range []map[string]any{
		{"webhookUrls": []any{"https://hook1.example/a"}},
		{"webhookUrls": []any{"", "https://hook2.example/b"}},
		{"webhookUrls": []any{nil, "https://hook2.example/b"}},
		{"webhookUrls": []any{map[string]any{}, "https://hook2.example/b"}},
	} {
		if err := validateSafePluginMapForAI(bad, prev); err == nil {
			t.Fatalf("expected ai_guard to reject %#v", bad)
		}
	}

	// 3. saveDefaultSubscribeConfigs merges by key for human too (single-type save does not wipe other types).
	if _, err := srv.saveDefaultSubscribeConfigs(map[string]store.DefaultSubscribeConfig{
		"tv":    {MinQuality: "1080p"},
		"anime": {MinQuality: "4k"},
	}, "我", "human"); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.saveDefaultSubscribeConfigs(map[string]store.DefaultSubscribeConfig{
		"tv": {MinQuality: "4k"},
	}, "我", "human"); err != nil {
		t.Fatal(err)
	}
	defs, _ := db.GetDefaultSubscribeConfigs()
	if defs["tv"].MinQuality != "4k" || defs["anime"].MinQuality != "4k" {
		t.Fatalf("expected anime preserved after human tv update, got %+v", defs)
	}

	// 4. restoring=true blocks write endpoints with 503.
	srv.restoring.Store(true)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/api/v2/pipelines", bytes.NewBufferString(`{}`)))
	srv.restoring.Store(false)
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 while restoring, got %d %s", rr.Code, rr.Body.String())
	}
}

// --- Wave 45 regression tests ---

func TestWave45CFSolverURLProtectedOutboundKey(t *testing.T) {
	for _, k := range []string{"cfSolverUrl", "cf_solver_url", "CFSOLVERURL"} {
		if !isProtectedOutboundKey(k) {
			t.Fatalf("expected %q to be protected outbound key", k)
		}
	}
}

// --- Wave 49 regression tests ---

func TestWave49MediaServerUpsertBlocksMetadataHost(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "wave49_ms.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	srv := NewServer(db, dir, nil)
	body := bytes.NewBufferString(`{"name":"bad","type":"emby","host":"http://169.254.169.254/latest/meta-data/"}`)
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v2/media-servers/upsert", body)
	srv.handleMediaServerUpsert(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for metadata host on upsert, got %d %s", rr.Code, rr.Body.String())
	}
}

// --- Wave 56 regression tests ---

func TestWave56BusSettingsUpdateBlocksMetadataWebhook(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "wave56_bus.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	srv := NewServer(db, dir, nil)
	for _, bad := range []string{"http://169.254.169.254/latest/meta-data/", "http://metadata.azure.com/metadata/instance"} {
		payload, _ := json.Marshal(map[string]string{"notifyWebhookUrl": bad})
		_, callErr := srv.Bus.Call(context.Background(), bus.Principal{ID: "t", Kind: "human", Perms: []string{bus.PermRead, bus.PermConfig}}, "settings.update", payload)
		if callErr == nil {
			t.Fatalf("expected Bus settings.update to reject %s", bad)
		}
	}
	sys, err := db.GetSystemSettings()
	if err != nil {
		t.Fatal(err)
	}
	if sys.NotifyWebhookURL != "" {
		t.Fatalf("expected rejected webhook URL not persisted, got %q", sys.NotifyWebhookURL)
	}
}
