package sub

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/engine"
	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

type stubSearchProvider struct {
	name   string
	calls  atomic.Int32
	onCall func(ctx context.Context, q SearchQuery) ([]Candidate, error)
}

func (p *stubSearchProvider) Name() string                      { return p.name }
func (p *stubSearchProvider) Health(context.Context) ProviderHealth { return ProviderHealth{Name: p.name, Healthy: true} }
func (p *stubSearchProvider) Search(ctx context.Context, q SearchQuery) ([]Candidate, error) {
	p.calls.Add(1)
	if p.onCall != nil {
		return p.onCall(ctx, q)
	}
	return nil, nil
}

type fakeListDriver struct {
	storage.Driver
	items map[string][]storage.Entry
}

func (f *fakeListDriver) List(_ context.Context, relPath string) ([]storage.Entry, error) {
	return f.items[relPath], nil
}

func TestWaveL1BudgetAcquireNoStarvationAndRecheckCooldown(t *testing.T) {
	b := NewProviderBudget()
	// Prime lastCall with now.
	ok, _ := b.Acquire(context.Background(), "slow", 1*time.Second)
	if !ok {
		t.Fatal("initial Acquire should succeed")
	}

	// Fire 10 canceled callers while cooling down the 1s interval.
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
			defer cancel()
			_, _ = b.Acquire(cctx, "slow", 1*time.Second)
		}()
	}
	wg.Wait()

	// Subsequent normal caller must wait <= ~1.5s, NOT 10s+.
	start := time.Now()
	ok, until := b.Acquire(context.Background(), "slow", 1*time.Second)
	elapsed := time.Since(start)
	if !ok || until != "" {
		t.Fatalf("expected Acquire to succeed after canceled burst, got ok=%v until=%q", ok, until)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("canceled callers starved budget! elapsed=%v", elapsed)
	}

	// Cooldown triggered during wait must be noticed on wake.
	go func() {
		time.Sleep(80 * time.Millisecond)
		now := time.Now().UTC()
		b.RecordFailure("slow", now)
		b.RecordFailure("slow", now)
		b.RecordFailure("slow", now)
	}()
	ok, until = b.Acquire(context.Background(), "slow", 500*time.Millisecond)
	if ok || until == "" {
		t.Fatalf("expected Acquire to reject when cooldown tripped while waiting, got ok=%v until=%q", ok, until)
	}
}

func TestWaveL1SearchAllSourcesRunsProvidersConcurrently(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	e := NewEngine(db, engine.NewRunner(db, nil), nil)

	var fastFinished atomic.Int64
	var slowStarted atomic.Int64
	pSlow := &stubSearchProvider{name: "slow", onCall: func(context.Context, SearchQuery) ([]Candidate, error) {
		slowStarted.Store(time.Now().UnixNano())
		return nil, nil
	}}
	pFast := &stubSearchProvider{name: "fast", onCall: func(context.Context, SearchQuery) ([]Candidate, error) {
		fastFinished.Store(time.Now().UnixNano())
		return nil, nil
	}}
	e.registry = NewProviderRegistry()
	e.registry.Register(ProviderDescriptor{ID: "slow", Name: "slow", MinIntervalS: 1}, pSlow)
	e.registry.Register(ProviderDescriptor{ID: "fast", Name: "fast", MinIntervalS: 0}, pFast)
	e.providers = []SearchProvider{pSlow, pFast}

	// Put 'slow' on a 1s rate-limit wait.
	_, _ = e.registry.Acquire(context.Background(), "slow")
	start := time.Now()
	e.SearchAllSources(context.Background(), SearchQuery{Keyword: "test"})
	if fastFinished.Load() == 0 || slowStarted.Load() == 0 {
		t.Fatal("expected both providers to run")
	}
	if time.Unix(0, fastFinished.Load()).Sub(start) > 400*time.Millisecond {
		t.Fatalf("fast provider was blocked behind slow provider! fastElapsed=%v", time.Unix(0, fastFinished.Load()).Sub(start))
	}
}

func TestWaveL1SeedCoversMissingSkipsProvidersAndSubLockCleanup(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	st := store.Storage{
		ID:         "local_sub",
		Name:       "local",
		DriverType: "local",
		Enabled:    true,
		Config:     store.StorageConfig{RootPath: dir},
	}
	_, _ = db.SaveStorage(st)
	subItem := store.Subscription{
		ID:               "sub_seed_1",
		Title:            "测试剧集",
		MediaType:        "tv",
		SeasonNum:        1,
		TotalEpisode:     1,
		StartEpisode:     1,
		MinQuality:       "1080p",
		ZhOnly:           false,
		Status:           "airing",
		AutoMode:         "manual",
		PrimaryStorageID: "local_sub",
		PrimaryDstPath:   "/",
	}
	if _, err := db.SaveSubscription(subItem); err != nil {
		t.Fatal(err)
	}
	_ = db.UpsertSubscriptionEpisode(store.SubscriptionEpisode{SubscriptionID: "sub_seed_1", SeasonNum: 1, EpisodeNum: 1, AirDate: "2020-01-01", Status: "missing"})

	e := NewEngine(db, engine.NewRunner(db, nil), nil)
	prov := &stubSearchProvider{name: "ext"}
	e.SetProviders(prov)

	seed := Candidate{
		SubscriptionID: "sub_seed_1",
		Fingerprint:    "fp_seed_1",
		Origin:         "tg",
		Kind:           "share_123",
		Title:          "测试剧集 S01E01 2160p 中字",
		URL:            "https://www.123pan.com/s/abc-123",
		Episodes:       []int{1},
		QualityRank:    0,
		HasChineseSub:  true,
	}
	sum, err := e.checkOneWithSeeds(context.Background(), "sub_seed_1", "tg_push", []Candidate{seed})
	if err != nil {
		t.Fatalf("checkOneWithSeeds failed: %v", err)
	}
	if len(sum.MissingEps) != 1 || sum.MissingEps[0] != 1 {
		t.Fatalf("expected missingEps=[1] so Step 3b is exercised, got %v", sum.MissingEps)
	}
	if prov.calls.Load() != 0 {
		t.Fatalf("expected 0 external provider searches when seed covers all missing episodes, got %d", prov.calls.Load())
	}

	// Concurrent CheckOne + ReleaseSubLock must not split lock or leak subLocks entries.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, _ = e.CheckOne(context.Background(), "sub_seed_1", "race")
		}()
		go func() {
			defer wg.Done()
			e.ReleaseSubLock("sub_seed_1")
		}()
	}
	wg.Wait()
	e.lockMu.Lock()
	left := len(e.subLocks)
	e.lockMu.Unlock()
	if left != 0 {
		t.Fatalf("expected 0 leaked subLocks entries, got %d", left)
	}
}

func TestWaveL1IngestTGMessageBuffersSecondSeedWhileBusy(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	st := store.Storage{
		ID:         "local_tg",
		Name:       "local",
		DriverType: "local",
		Enabled:    true,
		Config:     store.StorageConfig{RootPath: dir},
	}
	_, _ = db.SaveStorage(st)
	subItem := store.Subscription{
		ID:               "sub_tg_1",
		Title:            "仙逆",
		MediaType:        "tv",
		SeasonNum:        1,
		TotalEpisode:     2,
		StartEpisode:     1,
		MinQuality:       "all",
		ZhOnly:           false,
		Status:           "airing",
		AutoMode:         "manual",
		PrimaryStorageID: "local_tg",
		PrimaryDstPath:   "/",
	}
	if _, err := db.SaveSubscription(subItem); err != nil {
		t.Fatal(err)
	}
	_ = db.UpsertSubscriptionEpisode(store.SubscriptionEpisode{SubscriptionID: "sub_tg_1", SeasonNum: 1, EpisodeNum: 1, AirDate: "2020-01-01", Status: "missing"})
	_ = db.UpsertSubscriptionEpisode(store.SubscriptionEpisode{SubscriptionID: "sub_tg_1", SeasonNum: 1, EpisodeNum: 2, AirDate: "2020-01-02", Status: "missing"})

	e := NewEngine(db, engine.NewRunner(db, nil), nil)
	e.SetProviders(&stubSearchProvider{name: "tg"})

	// Hold subscription lock briefly so the second IngestTGMessage arrives while worker #1 is busy.
	unlock := e.acquireSubLock("sub_tg_1")
	msg1 := "仙逆 S01E01 1080p 中字 https://www.123pan.com/s/test-111"
	msg2 := "仙逆 S01E02 2160p 中字 https://www.123pan.com/s/test-222"
	if _, err := e.IngestTGMessage(context.Background(), "@ch", "1", msg1); err != nil {
		t.Fatal(err)
	}
	if _, err := e.IngestTGMessage(context.Background(), "@ch", "2", msg2); err != nil {
		t.Fatal(err)
	}
	// Verify at least the second seed is buffered (1 if worker already popped msg1, 2 if worker hasn't started yet).
	e.ingestMu.Lock()
	bufLen := len(e.ingestSeeds["sub_tg_1"])
	e.ingestMu.Unlock()
	if bufLen < 1 {
		unlock()
		t.Fatalf("expected second seed buffered while worker busy, got bufLen=%d", bufLen)
	}
	unlock()

	// Wait for the ingest worker to drain naturally before stopping.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		e.ingestMu.Lock()
		active := e.ingestActive["sub_tg_1"]
		e.ingestMu.Unlock()
		if active == 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	e.StopWithContext(stopCtx)
	if stopCtx.Err() != nil {
		t.Fatal("StopWithContext timed out waiting for TG ingest buffer to drain")
	}
	cands, err := db.ListSubscriptionCandidates("sub_tg_1", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) < 2 {
		t.Fatalf("expected both pushed TG seeds persisted, got %d (%+v)", len(cands), cands)
	}
}

func TestWaveL1DirSnapshotTruncationConsistency(t *testing.T) {
	items := make([]storage.Entry, 0, maxDirSnapshotEntries+50)
	for i := 0; i < maxDirSnapshotEntries+50; i++ {
		items = append(items, storage.Entry{
			Name: fmt.Sprintf("f_%04d.mkv", i),
			Path: fmt.Sprintf("/f_%04d.mkv", i),
		})
	}
	drv := &fakeListDriver{items: map[string][]storage.Entry{"/": items}}
	e := &Engine{}
	snap, trunc := e.snapshotDirEntries(context.Background(), drv, "/", 2)
	if !trunc {
		t.Fatalf("expected snapshotDirEntries truncated=true for %d items (len=%d)", len(items), len(snap))
	}
	added, trunc2 := e.listNewDirEntries(context.Background(), drv, "/", 2, snap)
	if !trunc2 {
		t.Fatalf("expected listNewDirEntries truncated=true for %d items (added=%d)", len(items), len(added))
	}
}
