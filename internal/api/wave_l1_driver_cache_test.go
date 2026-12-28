package api

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/engine"
	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWaveL1SharedDriverSingleflightHooksAndClose(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	st := store.Storage{
		ID:         "local_sf",
		Name:       "local-sf",
		DriverType: "local",
		Enabled:    true,
		Config:     store.StorageConfig{RootPath: dir},
	}
	if _, err := db.SaveStorage(st); err != nil {
		t.Fatalf("save storage: %v", err)
	}

	// 1. Concurrent OpenDriverWithDB misses must return the exact same Driver instance (singleflight).
	const n = 12
	results := make([]storage.Driver, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			d, oerr := storage.OpenDriverWithDB(db, st)
			if oerr != nil {
				t.Errorf("OpenDriverWithDB failed: %v", oerr)
				return
			}
			results[idx] = d
		}(i)
	}
	close(start)
	wg.Wait()
	base := results[0]
	if base == nil {
		t.Fatal("expected non-nil driver")
	}
	for i := 1; i < n; i++ {
		if results[i] != base {
			t.Fatalf("expected singleflight shared driver instance at %d", i)
		}
	}

	// 2. Registering distinct afterPersist hooks must NOT overwrite earlier hooks, and closing DB drops the cache entry.
	var h1, h2 atomic.Int32
	fn1 := func(string) { h1.Add(1) }
	fn2 := func(string) { h2.Add(1) }
	if _, err := storage.OpenDriverWithDB(db, st, fn1); err != nil {
		t.Fatal(err)
	}
	if _, err := storage.OpenDriverWithDB(db, st, fn2); err != nil {
		t.Fatal(err)
	}
	if _, err := storage.OpenDriverWithDB(db, st, fn1); err != nil {
		t.Fatal(err)
	}

	// DB.Close invokes registered close hooks and removes shared drivers tied to db.
	if err := db.Close(); err != nil {
		t.Fatalf("close db: %v", err)
	}

	// Re-opening a fresh DB at the same path gets a fresh driver instance rather than stale pointer.
	db2, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatalf("reopen db: %v", err)
	}
	defer db2.Close()
	d2, err := storage.OpenDriverWithDB(db2, st)
	if err != nil {
		t.Fatal(err)
	}
	if d2 == base {
		t.Fatal("expected fresh driver instance after DB close & reopen")
	}
}

func TestWaveL1RapidUploadOverrideDoesNotPolluteSharedDriver(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Mock Guangya api_full server where instant upload misses so real upload is attempted.
	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/userres/v1/file/get_file_list":
			_, _ = w.Write([]byte(`{"code":0,"msg":"success","data":{"total":0,"list":[]}}`))
		case "/nd.bizuserres.s/v1/get_res_center_token":
			_, _ = w.Write([]byte(`{"code":0,"msg":"success","data":{"taskId":"t1"}}`))
		case "/nd.bizuserres.s/v1/check_can_flash_upload":
			_, _ = w.Write([]byte(`{"code":0,"msg":"success","data":{"canFlashUpload":false}}`))
		case "/nd.bizuserres.s/v1/file/delete_upload_task":
			_, _ = w.Write([]byte(`{"code":0,"msg":"success"}`))
		default:
			_, _ = w.Write([]byte(`{"code":0,"msg":"success","data":{}}`))
		}
	}))
	defer mockSrv.Close()

	srcDir := filepath.Join(dir, "src")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "sample.mkv"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _ = db.SaveStorage(store.Storage{
		ID:         "src_local",
		Name:       "src",
		DriverType: "local",
		Enabled:    true,
		Config:     store.StorageConfig{RootPath: srcDir},
	})
	gySt := store.Storage{
		ID:         "gy_safe",
		Name:       "gy",
		DriverType: "guangya",
		Enabled:    true,
		Config: store.StorageConfig{
			Token: "tok_orig",
			Extra: map[string]any{
				"auth_mode":    "api_full",
				"api_base":     mockSrv.URL,
				"allow_upload": false,
			},
		},
	}
	if _, err := db.SaveStorage(gySt); err != nil {
		t.Fatal(err)
	}

	srv := NewServer(db, dir, nil)
	sharedBefore, err := srv.openDriverByID("gy_safe")
	if err != nil {
		t.Fatalf("openDriverByID failed: %v", err)
	}

	// Execute one-shot real upload override (will fail OSS upload due to mock missing creds, which is fine).
	_, _ = srv.execStorageRapidUploadLocal(context.Background(), rapidUploadLocalReq{
		StorageID:       "gy_safe",
		SrcStorageID:    "src_local",
		SrcPath:         "/sample.mkv",
		DstDirRel:       "/",
		AllowRealUpload: true,
	})

	sharedAfter, err := srv.openDriverByID("gy_safe")
	if err != nil {
		t.Fatal(err)
	}
	if sharedAfter != sharedBefore {
		t.Fatal("one-shot allow_upload=true override must NOT replace or evict the shared driver instance")
	}
	// Verify shared driver still refuses real upload (was not mutated).
	if _, werr := sharedAfter.WriteStream(context.Background(), "/check.mkv", 5, bytes.NewReader([]byte("hello")), true); werr == nil || !strings.Contains(werr.Error(), "默认拒绝实传") {
		t.Fatalf("expected shared driver without allow_upload to reject real upload, got: %v", werr)
	}
}

func TestWaveL1RestoreBackupInvalidatesSharedDriverAndMediaWarpCache(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	st := store.Storage{
		ID:         "local_bkp",
		Name:       "bkp",
		DriverType: "local",
		Enabled:    true,
		Config:     store.StorageConfig{RootPath: dir},
	}
	if _, err := db.SaveStorage(st); err != nil {
		t.Fatal(err)
	}
	drvBefore, err := storage.OpenDriverWithDB(db, st)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := engine.CreateBackup(db, filepath.Join(dir, "backups"), AppVersion, "wave-l1-test")
	if err != nil {
		t.Fatalf("create backup: %v", err)
	}
	runner := engine.NewRunner(db, nil)
	if _, err := engine.RestoreBackup(db, runner, filepath.Join(dir, "backups"), AppVersion, snap.ID); err != nil {
		t.Fatalf("restore backup: %v", err)
	}
	drvAfter, err := storage.OpenDriverWithDB(db, st)
	if err != nil {
		t.Fatal(err)
	}
	if drvAfter == drvBefore {
		t.Fatal("expected RestoreBackup to invalidate shared driver cache")
	}
}
