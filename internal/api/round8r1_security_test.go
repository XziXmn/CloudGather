package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/bus"
	"github.com/XziXmn/CloudGather/v2/internal/engine"
	"github.com/XziXmn/CloudGather/v2/internal/mediawarp"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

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
