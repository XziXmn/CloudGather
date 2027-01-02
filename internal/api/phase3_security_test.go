package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/bus"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestPhase3PausedPipelineCancelsDelayedWebhook(t *testing.T) {
	srv := newWave74TestServer(t)

	src := t.TempDir()
	dst := t.TempDir()
	_ = os.WriteFile(filepath.Join(src, "movie.mkv"), []byte("video"), 0o644)
	srcSt, _ := srv.DB.SaveStorage(store.Storage{Name: "src", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: src}})
	dstSt, _ := srv.DB.SaveStorage(store.Storage{Name: "dst", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: dst}})
	pl, err := srv.DB.SavePipeline(store.Pipeline{
		Name: "delay-hook", Enabled: true,
		SrcStorage: srcSt.ID, SrcPath: "/", DstStorage: dstSt.ID, DstPath: "/",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !srv.WebhookDisp.Schedule(pl.ID, "webhook", "", 1, 0, nil) {
		t.Fatal("failed to submit delayed webhook")
	}
	// Pause via REST toggle BEFORE the 1s timer fires.
	req := httptest.NewRequest(http.MethodPost, "/api/v2/pipelines/"+pl.ID+"/toggle", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("toggle failed: %d %s", rec.Code, rec.Body.String())
	}
	time.Sleep(1300 * time.Millisecond)
	if _, serr := os.Stat(filepath.Join(dst, "movie.mkv")); serr == nil {
		t.Fatalf("GPT-14: paused pipeline still executed delayed webhook and created file")
	}
}

func TestPhase3AuditEndpointsValidation(t *testing.T) {
	srv := newWave74TestServer(t)

	root := t.TempDir()
	dotDotDot := filepath.Join(root, "Wait...What")
	_ = os.MkdirAll(dotDotDot, 0o755)
	_ = os.WriteFile(filepath.Join(dotDotDot, "Wait.2024.mkv"), []byte("v"), 0o644)

	st, _ := srv.DB.SaveStorage(store.Storage{ID: "cl_dis", Name: "Disabled", DriverType: "pan123", Enabled: false})
	if _, _, err := srv.runUnifiedLibraryAudit(context.Background(), st.ID, "/"); err == nil {
		t.Fatalf("GPT-17: disabled storage must be rejected by runUnifiedLibraryAudit")
	}

	// Dir containing "..." must NOT be rejected by naive strings.Contains("..").
	if !hasDotDotSegment("../a") || hasDotDotSegment("Wait...What") || hasDotDotSegment("foo..bar") {
		t.Fatalf("ADD-09: hasDotDotSegment misclassified path segments")
	}

	// Explicit dir=/ must NOT fall back to global auditDir.
	_ = srv.DB.SavePlugin("ext_audit", true, map[string]any{"auditDir": "Movies"})
	locSt, _ := srv.DB.SaveStorage(store.Storage{ID: "local-audit-test", Name: "Local", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: root}})
	req := httptest.NewRequest(http.MethodPost, "/api/v2/library/audit?storageId="+locSt.ID+"&dir=/", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("explicit dir=/ audit failed: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "Wait...What") {
		t.Fatalf("GPT-17: explicit dir=/ was overridden by global auditDir: %s", rec.Body.String())
	}
}

func TestPhase3SecurityBoundariesAndSQLiteGuard(t *testing.T) {
	srv := newWave74TestServer(t)

	// 1. SyncExtZhAIFallback MUST NOT overwrite corrupted JSON (ADD-13).
	_, _ = srv.DB.SQL().Exec(`UPDATE plugins SET config_json='{broken' WHERE id='ext_zh'`)
	if err := srv.DB.SyncExtZhAIFallback(true); err == nil {
		t.Fatalf("ADD-13: SyncExtZhAIFallback silently swallowed corrupted JSON")
	}
	var raw string
	_ = srv.DB.SQL().QueryRow(`SELECT config_json FROM plugins WHERE id='ext_zh'`).Scan(&raw)
	if raw != "{broken" {
		t.Fatalf("ADD-13: corrupted ext_zh config was overwritten: %q", raw)
	}

	// 2. Non-human without PermClean calling storage.rapid_import(overwrite) MUST be rejected (ADD-07).
	aiRunOnly := bus.Principal{ID: "ai_1", Name: "AI", Kind: "ai", Perms: []string{bus.PermRead, bus.PermRun}}
	payload, _ := json.Marshal(map[string]any{
		"storageId": "st_none", "dstDirRel": "/x", "manifest": "a|1|0123456789abcdef0123456789abcdef", "conflictPolicy": "overwrite",
	})
	if _, err := srv.Bus.Call(context.Background(), aiRunOnly, "storage.rapid_import", payload); err == nil || !strings.Contains(err.Error(), "clean") {
		t.Fatalf("ADD-07: rapid_import overwrite bypassed PermClean check: err=%v", err)
	}

	// 3. Recovery maintenance blocks write-side-effect GET endpoints (ADD-08).
	srv.restoring.Store(true)
	req := httptest.NewRequest(http.MethodGet, "/api/v2/backups/verify?id=bk_1", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	srv.restoring.Store(false)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("ADD-08: expected 503 for GET /api/v2/backups/verify during restore, got %d", rec.Code)
	}

	// 4. Non-human webhook.test delete event MUST be rejected (ADD-07).
	if _, err := srv.Bus.Call(context.Background(), aiRunOnly, "webhook.test", json.RawMessage(`{"event":"library.deleted","path":"/a.strm"}`)); err == nil {
		t.Fatalf("ADD-07: non-human webhook.test delete event must be blocked")
	}

	// 5. Non-human backup.create rate limiting (ADD-07).
	aiCfg := bus.Principal{ID: "ai_cfg", Name: "AI", Kind: "ai", Perms: []string{bus.PermRead, bus.PermConfig}}
	if _, err := srv.Bus.Call(context.Background(), aiCfg, "backup.create", json.RawMessage(`{"note":"first"}`)); err != nil {
		t.Fatalf("first backup.create failed: %v", err)
	}
	if _, err := srv.Bus.Call(context.Background(), aiCfg, "backup.create", json.RawMessage(`{"note":"burst"}`)); err == nil {
		t.Fatalf("ADD-07: rapid consecutive non-human backup.create should be rate-limited")
	}
}
