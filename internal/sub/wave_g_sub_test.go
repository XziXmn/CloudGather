package sub

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWaveGSubEngineHardening(t *testing.T) {
	// 1. reEpUpdateTo ignores Chinese technical/duration units.
	for _, sample := range []string{"某片.全60帧.4K.mkv", "记录片.全120分钟.HDR.mp4", "合集.全4K.1080P.mp4", "某剧.全8bit.mkv", "系列.全10年典藏.mp4"} {
		if eps := ExtractEpisodes(sample); len(eps) != 0 {
			t.Fatalf("expected no episodes from %q, got %v", sample, eps)
		}
	}
	if eps := ExtractEpisodes("测试剧.更新至12集.1080P"); len(eps) != 12 {
		t.Fatalf("expected 1..12 from 更新至12集, got %v", eps)
	}

	// 2. Movie episode extraction requires title match (never turns "2001" into episode 2001).
	mv := store.Subscription{Title: "沙丘", MediaType: "movie"}
	if eps := extractEntryEpisodes(mv, "无关电影.2001.4K.mkv"); len(eps) != 0 {
		t.Fatalf("expected movie mismatch to return no eps, got %v", eps)
	}
	if eps := extractEntryEpisodes(mv, "沙丘.2021.2160p.mkv"); len(eps) != 1 || eps[0] != 1 {
		t.Fatalf("expected matched movie to return [1], got %v", eps)
	}

	// 3. ProviderRegistry.Reserve / Acquire serializes concurrent callers without dropping.
	reg := NewProviderRegistry()
	reg.Register(ProviderDescriptor{ID: "p1", Name: "P1", MinIntervalS: 1}, NewTGSearchProvider(nil))
	now := time.Now().UTC()
	ok1, wait1, cd1 := reg.budget.Reserve("p1", 50*time.Millisecond, now)
	ok2, wait2, cd2 := reg.budget.Reserve("p1", 50*time.Millisecond, now)
	if !ok1 || wait1 != 0 || cd1 != "" || !ok2 || wait2 < 40*time.Millisecond || cd2 != "" {
		t.Fatalf("unexpected Reserve slots: (%v,%v,%q) (%v,%v,%q)", ok1, wait1, cd1, ok2, wait2, cd2)
	}

	// 4. ReleaseSubLock does not split an actively held mutex and refcount cleans up on release.
	db, err := store.Open(filepath.Join(t.TempDir(), "sub_wave_g.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	eng := NewEngine(db, nil, nil)
	defer eng.Stop()
	unlock1 := eng.acquireSubLock("s1")
	eng.lockMu.Lock()
	ent1 := eng.subLocks["s1"]
	eng.lockMu.Unlock()
	eng.ReleaseSubLock("s1")
	eng.lockMu.Lock()
	ent2 := eng.subLocks["s1"]
	eng.lockMu.Unlock()
	if ent1 == nil || ent1 != ent2 {
		t.Fatal("ReleaseSubLock split a held mutex")
	}
	unlock1()
	eng.lockMu.Lock()
	_, stillPresent := eng.subLocks["s1"]
	eng.lockMu.Unlock()
	if stillPresent {
		t.Fatal("expected refcount reaching 0 to delete mutex entry")
	}

	// 5. EnqueueUpgradeDeletionItem resets blocked -> ready on duplicate enqueue.
	subObj, err := db.SaveSubscription(store.Subscription{Title: "测试剧", MediaType: "tv", PrimaryStorageID: "st1", PrimaryDstPath: "/tv", Status: "airing"})
	if err != nil {
		t.Fatal(err)
	}
	_ = db.EnqueueUpgradeDeletionItem(subObj.ID, subObj.Title, "st1", "/tv/old.mkv", "st1", "/tv/new1.mkv", "r1", 10, 72)
	q, _ := db.ListCleanupQueue()
	_ = db.UpdateCleanupStatus(q[0].ID, "blocked", "temp")
	_ = db.EnqueueUpgradeDeletionItem(subObj.ID, subObj.Title, "st1", "/tv/old.mkv", "st1", "/tv/new2.mkv", "r2", 20, 72)
	q2, _ := db.ListCleanupQueue()
	if len(q2) != 1 || q2[0].Status != "ready" {
		t.Fatalf("expected duplicate enqueue to reset status to ready, got %+v", q2)
	}

	// 6. cappedBuffer enforces max size without blocking writer.
	cb := &cappedBuffer{max: 8}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		if n, werr := cb.Write([]byte("0123456789ABCDEF")); werr != nil || n != 16 {
			t.Errorf("expected full write report, got n=%d err=%v", n, werr)
		}
	}()
	wg.Wait()
	if string(cb.Bytes()) != "01234567" {
		t.Fatalf("expected truncated buffer '01234567', got %q", string(cb.Bytes()))
	}

	// 7. HgemeProvider trips circuit on single-object anti_bot JSON response.
	hp := NewHgemeProvider(db, nil)
	hp.minGap = 0
	hp.cmdRunner = func(_ context.Context, _ string, _ ...string) ([]byte, []byte, int, error) {
		return []byte(`{"state":"anti_bot","title":"blocked"}`), nil, 0, nil
	}
	if err := db.SaveSystemSettings(store.SystemSettings{HgemeScriptPath: filepath.Join(t.TempDir(), "hgeme_search.py")}); err != nil {
		t.Fatal(err)
	}
	if _, err := hp.Search(context.Background(), SearchQuery{Keyword: "测试"}); err == nil || !strings.Contains(err.Error(), "熔断") {
		t.Fatalf("expected single-object anti_bot to trip circuit, got %v", err)
	}
}
