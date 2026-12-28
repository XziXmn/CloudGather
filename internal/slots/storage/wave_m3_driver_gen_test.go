package storage

import (
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWaveM3_SharedDriverGenerationAndHookNoPCCollision(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// 1. Register a slow mock factory to verify InvalidateSharedDriver prevents stale write-back.
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var builds atomic.Int32
	RegisterDriverFactory("mock_m3_gen", 999, DriverDescriptor{ID: "mock_m3_gen"}, func(cfg DriverConfig) (Driver, error) {
		n := builds.Add(1)
		if n == 1 {
			select {
			case entered <- struct{}{}:
			default:
			}
			<-release
		}
		return &LocalDriver{root: cfg.RootPath}, nil
	}, nil)
	t.Cleanup(func() {
		regMu.Lock()
		delete(regByID, "mock_m3_gen")
		regMu.Unlock()
	})
	st := store.Storage{ID: "st_m3_gen", Name: "M3", DriverType: "mock_m3_gen", Enabled: true, Config: store.StorageConfig{RootPath: t.TempDir()}}

	var staleDrv Driver
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		staleDrv, _ = OpenDriverWithDB(db, st)
	}()
	<-entered
	// Bump generation while first open is in flight.
	InvalidateSharedDriver(st.ID)
	close(release)
	wg.Wait()
	if staleDrv == nil {
		t.Fatal("expected first call to return driver")
	}

	// Next call must NOT get the stale driver written back into cache.
	freshDrv, err := OpenDriverWithDB(db, st)
	if err != nil {
		t.Fatal(err)
	}
	if freshDrv == staleDrv {
		t.Fatal("stale in-flight driver polluted shared cache after invalidation")
	}

	// 2. Two distinct closures sharing the same PC must BOTH fire (no PC dedup collision).
	var c1, c2 atomic.Int32
	makeHook := func(counter *atomic.Int32) func(string) {
		return func(string) { counter.Add(1) }
	}
	h := &sharedAfterHooks{}
	h.add(makeHook(&c1), makeHook(&c2))
	h.fire(st.ID)
	if c1.Load() != 1 || c2.Load() != 1 {
		t.Fatalf("expected both distinct closures to fire, got c1=%d c2=%d", c1.Load(), c2.Load())
	}

	// 3. DB persist hook fires cleanly and is cleared on DB close.
	var dbHookHits atomic.Int32
	RegisterDBPersistHook(db, "test_hook", func(string) { dbHookHits.Add(1) })
	fireDBPersistHooks(db, st.ID)
	if dbHookHits.Load() != 1 {
		t.Fatalf("expected db persist hook hit=1, got %d", dbHookHits.Load())
	}
	InvalidateSharedDriversForDB(db)
	fireDBPersistHooks(db, st.ID)
	if dbHookHits.Load() != 1 {
		t.Fatalf("expected db persist hook cleared after InvalidateSharedDriversForDB, got %d", dbHookHits.Load())
	}

	// 4. Fingerprint excludes volatile web_auth_token refreshes but distinguishes empty vs non-empty.
	stNoWeb := store.Storage{ID: "s_fp", DriverType: "pan123", Config: store.StorageConfig{Extra: map[string]any{}}}
	stWeb1 := store.Storage{ID: "s_fp", DriverType: "pan123", Config: store.StorageConfig{Extra: map[string]any{"web_auth_token": "tok_v1"}}}
	stWeb2 := store.Storage{ID: "s_fp", DriverType: "pan123", Config: store.StorageConfig{Extra: map[string]any{"web_auth_token": "tok_v2"}}}
	if stableConfigFingerprint(stNoWeb) == stableConfigFingerprint(stWeb1) {
		t.Fatal("fingerprint must distinguish missing vs present web_auth_token")
	}
	if stableConfigFingerprint(stWeb1) != stableConfigFingerprint(stWeb2) {
		t.Fatal("fingerprint must ignore web_auth_token refresh value change")
	}
	_ = time.Second
}
