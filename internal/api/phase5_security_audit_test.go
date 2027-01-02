package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/bus"
	"github.com/XziXmn/CloudGather/v2/internal/engine"
	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
	"github.com/XziXmn/CloudGather/v2/internal/sub"
)

func newP5TestServer(t *testing.T) (*Server, *store.DB, string) {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	srv := NewServer(db, dir, nil)
	return srv, db, dir
}

func TestPhase5AdminPasswordSpacesRoundTrip(t *testing.T) {
	srv, _, _ := newP5TestServer(t)
	h := srv.Handler()

	pw := "  my secret pw  "
	body, _ := json.Marshal(map[string]any{"authEnabled": true, "adminPassword": pw})
	req := httptest.NewRequest(http.MethodPost, "/api/v2/settings", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("save settings failed: %d %s", rec.Code, rec.Body.String())
	}

	// Trimmed password MUST fail login; exact spaced password MUST succeed.
	badBody, _ := json.Marshal(map[string]string{"password": strings.TrimSpace(pw)})
	breq := httptest.NewRequest(http.MethodPost, "/api/v2/auth/login", bytes.NewReader(badBody))
	brec := httptest.NewRecorder()
	h.ServeHTTP(brec, breq)
	if brec.Code == 200 {
		t.Fatal("trimmed password must not match spaced password")
	}

	okBody, _ := json.Marshal(map[string]string{"password": pw})
	oreq := httptest.NewRequest(http.MethodPost, "/api/v2/auth/login", bytes.NewReader(okBody))
	orec := httptest.NewRecorder()
	h.ServeHTTP(orec, oreq)
	if orec.Code != 200 {
		t.Fatalf("exact spaced password login failed: %d %s", orec.Code, orec.Body.String())
	}
}

func TestPhase5PausedTaskBlocksAllWebhookPrefixes(t *testing.T) {
	_, db, _ := newP5TestServer(t)
	pl, err := db.SavePipeline(store.Pipeline{Name: "paused_wh", Steps: []string{"backup"}, Enabled: false, SrcStorage: "local-default", SrcPath: "/", DstStorage: "local-default", DstPath: "/out"})
	if err != nil {
		t.Fatal(err)
	}
	r := engine.NewRunner(db, nil)
	for _, trig := range []string{"webhook", "webhook:a_task", "webhook:cd2", "webhook:moviepilot", "webhook:web_save", "webhook:qas_strm"} {
		if _, rerr := r.RunWithOverrides(context.Background(), pl.ID, trig, "", false, false, nil); rerr == nil {
			t.Fatalf("expected paused pipeline to reject trigger %q", trig)
		}
	}
}

type p5AuditTreeDrv struct {
	storage.Driver
	tree map[string][]storage.Entry
}

func (d *p5AuditTreeDrv) Type() string { return "p5audit" }
func (d *p5AuditTreeDrv) List(_ context.Context, p string) ([]storage.Entry, error) {
	if p == "/bad" {
		return nil, os.ErrPermission
	}
	return d.tree[p], nil
}

func TestPhase5AuditCloudContinuesBFSAndLinuxRootSafe(t *testing.T) {
	srv, db, _ := newP5TestServer(t)
	st, _ := db.SaveStorage(store.Storage{Name: "cloud", DriverType: "p5audit", Enabled: true})
	drv := &p5AuditTreeDrv{
		tree: map[string][]storage.Entry{
			"/": {
				{Name: "bad", Path: "/bad", IsDir: true},
				{Name: "Movies", Path: "/Movies", IsDir: true},
				{Name: "d1", Path: "/d1", IsDir: true},
			},
			"/Movies": {{Name: "Dune (2021).mkv", Path: "/Movies/Dune (2021).mkv", SizeByte: 100}},
			"/d1":     {{Name: "d2", Path: "/d1/d2", IsDir: true}},
			"/d1/d2":  {{Name: "d3", Path: "/d1/d2/d3", IsDir: true}},
			"/d1/d2/d3": {{Name: "d4", Path: "/d1/d2/d3/d4", IsDir: true}},
			"/d1/d2/d3/d4": {{Name: "d5", Path: "/d1/d2/d3/d4/d5", IsDir: true}},
			"/d1/d2/d3/d4/d5": {{Name: "d6", Path: "/d1/d2/d3/d4/d5/d6", IsDir: true}},
			"/d1/d2/d3/d4/d5/d6": {{Name: "d7", Path: "/d1/d2/d3/d4/d5/d6/d7", IsDir: true}},
		},
	}
	out, err := engine.AuditStorageLibraryWithDriver(context.Background(), db, st, "/", false, drv)
	if err != nil {
		t.Fatal(err)
	}
	if !out.ScanIncomplete || len(out.FailedDirs) != 1 || out.IncompleteReason == "" {
		t.Fatalf("expected incomplete with reason and failedDirs, got %+v", out)
	}
	foundDune := false
	for _, a := range out.Assets {
		if strings.Contains(a.LocalPath, "Dune (2021).mkv") {
			foundDune = true
		}
	}
	if !foundDune {
		t.Fatalf("BFS must continue to sibling /Movies after /bad failure, assets=%+v", out.Assets)
	}

	// Linux root "/" ReplaceMediaAssetsUnderPrefix MUST preserve cloud "st_id:" records.
	if err := db.ReplaceMediaAssetsUnderPrefix(st.ID+":/", []store.MediaAsset{{Title: "CloudItem", LocalPath: st.ID + ":/Movies/a.mkv", State: "OK"}}); err != nil {
		t.Fatal(err)
	}
	if err := db.ReplaceMediaAssetsUnderPrefix("/", []store.MediaAsset{{Title: "LocalItem", LocalPath: "/media/b.mkv", State: "OK"}}); err != nil {
		t.Fatal(err)
	}
	all, _ := db.ListMediaAssets("", "")
	hasCloud := false
	for _, a := range all {
		if strings.HasPrefix(a.LocalPath, st.ID+":") {
			hasCloud = true
		}
	}
	if !hasCloud {
		t.Fatalf("local '/' replace wiped cloud records: %+v", all)
	}

	// GET /api/v2/library/assets?storageId=... filters properly
	req := httptest.NewRequest(http.MethodGet, "/api/v2/library/assets?storageId="+st.ID, nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "CloudItem") || strings.Contains(rec.Body.String(), "LocalItem") {
		t.Fatalf("library assets storageId filter failed: code=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestPhase5MaintenanceBlocksBootstrapAndAIQuota(t *testing.T) {
	srv, db, dir := newP5TestServer(t)

	// Maintenance mode blocks GET /api/v2/bootstrap (write side-effect endpoint)
	srv.restoring.Store(true)
	req := httptest.NewRequest(http.MethodGet, "/api/v2/bootstrap", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	srv.restoring.Store(false)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 for GET /api/v2/bootstrap during restore, got %d", rec.Code)
	}

	// AI backups use ai- prefix and rotate at max 3 without evicting admin bk_ snapshots
	bkDir := filepath.Join(dir, "backups")
	adminSnap, err := engine.CreateBackup(db, bkDir, "v0.1.0", "admin")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		_, err := engine.CreateBackupWithPrefix(db, bkDir, "v0.1.0", "ai", "ai-")
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	db.PruneOldRecords()
	list, _ := db.ListBackups()
	aiCount, hasAdmin := 0, false
	for _, b := range list {
		if b.ID == adminSnap.ID {
			hasAdmin = true
		}
		if strings.HasPrefix(b.ID, "ai-") {
			aiCount++
		}
	}
	if !hasAdmin || aiCount > 3 {
		t.Fatalf("AI backup rotation broke quota: hasAdmin=%v aiCount=%d list=%+v", hasAdmin, aiCount, list)
	}

	// NewSafeDialContext DNS fail-closed & private block
	dial := store.NewSafeDialContext(false)
	if _, derr := dial(context.Background(), "tcp", "127.0.0.1:80"); derr == nil {
		t.Fatal("NewSafeDialContext(false) must block loopback")
	}
	if _, derr := dial(context.Background(), "tcp", "10.0.0.1:80"); derr == nil {
		t.Fatal("NewSafeDialContext(false) must block private IP")
	}
	if _, derr := dial(context.Background(), "tcp", "169.254.169.254:80"); derr == nil {
		t.Fatal("NewSafeDialContext(false) must block metadata IP")
	}
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, derr := dial(cancelCtx, "tcp", "example.com:80"); derr == nil || !strings.Contains(derr.Error(), "域名解析失败") {
		t.Fatalf("NewSafeDialContext must fail-closed on DNS error, got %v", derr)
	}

	// SyncExtZhAIFallback error propagated (not silently swallowed) when ext_zh JSON is corrupted
	resExec, execErr := db.SQL().Exec(`UPDATE plugins SET config_json='{corrupt', updated_at=? WHERE id='ext_zh'`, time.Now().UTC().Format(time.RFC3339))
	if execErr != nil {
		t.Fatalf("corrupt ext_zh sql failed: %v", execErr)
	}
	if aff, _ := resExec.RowsAffected(); aff != 1 {
		t.Fatalf("expected 1 ext_zh row updated, got %d", aff)
	}
	_, berr := srv.Bus.Call(context.Background(), bus.Principal{Name: "admin", Kind: "human", Perms: []string{bus.PermConfig}}, "settings.update", json.RawMessage(`{"metaAiTranslateEnabled":true}`))
	if berr == nil {
		t.Fatal("expected settings.update to propagate corrupt ext_zh error")
	}

	// Concurrent provider/notifier mutation race check
	eng := sub.NewEngine(db, nil, nil)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			eng.SetProviders()
			eng.SetNotifier(nil)
		}()
		go func() {
			defer wg.Done()
			_ = eng.ListProviders(context.Background())
		}()
	}
	wg.Wait()
}
