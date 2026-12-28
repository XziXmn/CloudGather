package storage

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWaveGSharedDriverCacheAndBounds(t *testing.T) {
	InvalidateSharedDriver("")
	defer InvalidateSharedDriver("")

	db, err := store.Open(filepath.Join(t.TempDir(), "shared_drv.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	st := store.Storage{
		ID:         "st_local_g",
		Name:       "原始名称",
		DriverType: "local",
		Enabled:    true,
		Config:     store.StorageConfig{RootPath: t.TempDir()},
	}
	if _, err := db.SaveStorage(st); err != nil {
		t.Fatal(err)
	}

	// 1. Same db + storageID + stable config returns same cached instance.
	d1, err := OpenDriverWithDB(db, st)
	if err != nil {
		t.Fatal(err)
	}
	d2, err := OpenDriverWithDB(db, st)
	if err != nil {
		t.Fatal(err)
	}
	if d1 != d2 {
		t.Fatal("expected OpenDriverWithDB to reuse cached driver instance")
	}

	// 2. Refreshing volatile extra keys (token_expires_at / refresh_token) keeps the same instance.
	stVol := st
	stVol.Config.Extra = map[string]any{"refresh_token": "rt2", "token_expires_at": "2099-01-01T00:00:00Z"}
	d3, err := OpenDriverWithDB(db, stVol)
	if err != nil {
		t.Fatal(err)
	}
	if d1 != d3 {
		t.Fatal("expected volatile token metadata change to reuse cached driver")
	}

	// 3. Explicit InvalidateSharedDriver forces rebuild.
	InvalidateSharedDriver(st.ID)
	d4, err := OpenDriverWithDB(db, st)
	if err != nil {
		t.Fatal(err)
	}
	if d1 == d4 {
		t.Fatal("expected InvalidateSharedDriver to force new driver instance")
	}

	// 4. Bounded cache never exceeds maxSharedDrivers.
	root := t.TempDir()
	for i := 0; i < maxSharedDrivers+20; i++ {
		s := store.Storage{
			ID:         fmt.Sprintf("st_bound_%d", i),
			Name:       fmt.Sprintf("S%d", i),
			DriverType: "local",
			Enabled:    true,
			Config:     store.StorageConfig{RootPath: root},
		}
		if _, err := OpenDriverWithDB(db, s); err != nil {
			t.Fatal(err)
		}
	}
	sharedDriverMu.Lock()
	n := len(sharedDrivers)
	sharedDriverMu.Unlock()
	if n > maxSharedDrivers {
		t.Fatalf("sharedDrivers exceeded maxSharedDrivers: got %d > %d", n, maxSharedDrivers)
	}
}
