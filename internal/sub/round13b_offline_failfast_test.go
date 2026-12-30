package sub

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

type round13BFailFastOfflineDriver struct {
	resolveErr  error
	createCalls atomic.Int32
}

func (d *round13BFailFastOfflineDriver) Type() string { return "pan123" }
func (d *round13BFailFastOfflineDriver) Capabilities() storage.Capabilities {
	return storage.Capabilities{CanOffline: true}
}
func (d *round13BFailFastOfflineDriver) Ping(context.Context) (int64, error)         { return 5, nil }
func (d *round13BFailFastOfflineDriver) List(context.Context, string) ([]storage.Entry, error) {
	return nil, nil
}
func (d *round13BFailFastOfflineDriver) Mkdir(context.Context, string) error          { return nil }
func (d *round13BFailFastOfflineDriver) Rename(context.Context, string, string) error { return nil }
func (d *round13BFailFastOfflineDriver) Move(context.Context, string, string) error   { return nil }
func (d *round13BFailFastOfflineDriver) Remove(context.Context, []string) error       { return nil }
func (d *round13BFailFastOfflineDriver) Stat(context.Context, string) (storage.Entry, error) {
	return storage.Entry{}, nil
}
func (d *round13BFailFastOfflineDriver) OpenRead(context.Context, string) (io.ReadCloser, int64, error) {
	return nil, 0, storage.ErrNotSupported
}
func (d *round13BFailFastOfflineDriver) WriteStream(context.Context, string, int64, io.Reader, bool) (storage.Entry, error) {
	return storage.Entry{}, storage.ErrNotSupported
}
func (d *round13BFailFastOfflineDriver) ResolveDirectURL(context.Context, string, string) (string, time.Duration, error) {
	return "", 0, storage.ErrNotSupported
}
func (d *round13BFailFastOfflineDriver) ResolveOffline(context.Context, string) (storage.OfflineResolveResult, error) {
	return storage.OfflineResolveResult{}, d.resolveErr
}
func (d *round13BFailFastOfflineDriver) CreateOfflineTask(context.Context, storage.OfflineCreateRequest) (storage.OfflineTask, error) {
	d.createCalls.Add(1)
	return storage.OfflineTask{TaskID: "tk_1", Status: "pending"}, nil
}
func (d *round13BFailFastOfflineDriver) ListOfflineTasks(context.Context, int, int) ([]storage.OfflineTask, bool, error) {
	return nil, false, nil
}
func (d *round13BFailFastOfflineDriver) GetOfflineTask(context.Context, string) (storage.OfflineTask, error) {
	return storage.OfflineTask{}, nil
}
func (d *round13BFailFastOfflineDriver) DeleteOfflineTask(context.Context, []string, bool) error {
	return nil
}

func TestRound13BOfflineResolveFailFast(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "r13b_sub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	st, err := db.SaveStorage(store.Storage{Name: "P123", DriverType: "pan123", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	subObj, err := db.SaveSubscription(store.Subscription{
		Title: "TestShow", MediaType: "tv", PrimaryStorageID: st.ID, PrimaryDstPath: "/tv",
	})
	if err != nil {
		t.Fatal(err)
	}

	drv := &round13BFailFastOfflineDriver{resolveErr: errors.New("upstream resolve timeout")}
	eng := NewEngine(db, nil, nil)
	eng.driverOpener = func(store.Storage) (storage.Driver, error) {
		return drv, nil
	}

	// 1. executeCandidate fails fast on non-ErrNotSupported error.
	cand := Candidate{
		ID: "c1", Kind: "magnet", Title: "TestShow S01E01",
		URL: "magnet:?xt=urn:btih:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Episodes: []int{1},
	}
	if err := eng.executeCandidate(context.Background(), subObj, cand, map[int]store.SubscriptionEpisode{}); err == nil {
		t.Fatal("expected executeCandidate to return ResolveOffline error")
	}
	if drv.createCalls.Load() != 0 {
		t.Fatalf("expected CreateOfflineTask NOT called after ResolveOffline error, got %d", drv.createCalls.Load())
	}

	// 2. RetryOfflineJob fails fast on non-ErrNotSupported error.
	job, jerr := db.CreateOfflineJob(store.SubscriptionOfflineJob{
		SubscriptionID: subObj.ID, StorageID: st.ID, Provider: "pan123",
		MagnetURL: cand.URL, TargetDir: "/tv", Episodes: []int{1}, Status: "failed",
	})
	if jerr != nil {
		t.Fatal(jerr)
	}
	if _, err := eng.RetryOfflineJob(context.Background(), job.ID); err == nil {
		t.Fatal("expected RetryOfflineJob to return ResolveOffline error")
	}
	if drv.createCalls.Load() != 0 {
		t.Fatalf("expected CreateOfflineTask NOT called in RetryOfflineJob after ResolveOffline error, got %d", drv.createCalls.Load())
	}

	// 3. ErrNotSupported still allows CreateOfflineTask fallback.
	drv.resolveErr = storage.ErrNotSupported
	if _, err := eng.RetryOfflineJob(context.Background(), job.ID); err != nil {
		t.Fatalf("expected ErrNotSupported to proceed to CreateOfflineTask, got %v", err)
	}
	if drv.createCalls.Load() != 1 {
		t.Fatalf("expected CreateOfflineTask called once on ErrNotSupported, got %d", drv.createCalls.Load())
	}
}
