package sub

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

type waveBRapidMock struct {
	*mockCloudDriver
	rapidHit bool
}

func (r *waveBRapidMock) CheckRapidUpload(_ context.Context, probe storage.RapidUploadProbe) (storage.RapidUploadResult, error) {
	if r.rapidHit {
		return storage.RapidUploadResult{Matched: true, FileID: "rf_" + probe.Name}, nil
	}
	return storage.RapidUploadResult{Matched: false}, nil
}

func TestWaveBUpgradeReconcileCrossSeasonOldSourceAndRapidPartial(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "wave_b_eng2.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	st, _ := db.SaveStorage(store.Storage{ID: "st_gy", Name: "光鸭", DriverType: "guangya", RootPath: "/", Enabled: true})
	mock := &mockCloudDriver{
		driverType: "guangya",
		caps:       storage.Capabilities{CanWrite: true, CanShare: true, CanOffline: true, CanRapidUpload: true},
		diskItems: []storage.Entry{
			{Name: "某剧 S01E01 1080p 中字.mkv", Path: "/tv/Season 1/某剧 S01E01 1080p 中字.mkv", SizeByte: 1000},
		},
		shareItems: []storage.ShareEntry{
			{FileID: "f_s1_e1", Name: "某剧 S01E01 720p.mkv", SizeByte: 500},
		},
	}
	rmock := &waveBRapidMock{mockCloudDriver: mock}
	eng := NewEngine(db, nil, func(store.Storage) (storage.Driver, error) { return rmock, nil })
	eng.cascadeDebounce = 0

	// 1. Cross-season isolation: S02 subscription MUST NOT reconcile S01E01.mkv
	s2, _ := db.SaveSubscription(store.Subscription{
		Title: "某剧", MediaType: "tv", SeasonNum: 2,
		PrimaryStorageID: st.ID, PrimaryDstPath: "/tv", AllowUpgrade: true,
	})
	rec, epMap, _ := eng.reconcileDisk(context.Background(), s2)
	if rec != 0 || len(epMap) != 0 {
		t.Fatalf("S02 subscription falsely reconciled S01 file: rec=%d epMap=%+v", rec, epMap)
	}

	// 2. Same-resolution rule upgrade (4K HDR -> 4K REMUX) updates LandedPath & keeps priority accurate
	rg, _ := db.SaveFilterRuleGroup(store.FilterRuleGroup{
		Name: "Remux优先", RuleString: "4K & REMUX & CNSUB > 4K & HDR & CNSUB",
	})
	sUpg, _ := db.SaveSubscription(store.Subscription{
		Title: "画质剧", MediaType: "tv", SeasonNum: 1,
		PrimaryStorageID: st.ID, PrimaryDstPath: "/upg",
		AllowUpgrade: true, FilterGroupIDs: []string{rg.ID}, AutoMode: "auto", MinQuality: "all",
	})
	mock.diskItems = []storage.Entry{
		{Name: "画质剧 S01E01 2160p HDR 中字.mkv", Path: "/upg/ep1_hdr.mkv", SizeByte: 2000},
	}
	_, m1, _ := eng.reconcileDisk(context.Background(), sUpg)
	if m1[1].Priority != 10 {
		t.Fatalf("expected 4K HDR tier 2/2 priority=10, got %d", m1[1].Priority)
	}
	mock.diskItems = append(mock.diskItems, storage.Entry{
		Name: "画质剧 S01E01 2160p REMUX 中字.mkv", Path: "/upg/ep1_remux.mkv", SizeByte: 5000,
	})
	_, m2, _ := eng.reconcileDisk(context.Background(), sUpg)
	if m2[1].LandedPath != "/upg/ep1_remux.mkv" || m2[1].Priority != 100 {
		t.Fatalf("expected same-res REMUX upgrade to update path & prio=100, got %+v", m2[1])
	}

	// 3. Old source with low-quality 720p must NOT block TG 4K discovery in upgrade round
	sOld, _ := db.SaveSubscription(store.Subscription{
		Title: "老源剧", MediaType: "tv", SeasonNum: 1,
		PrimaryStorageID: st.ID, PrimaryDstPath: "/old",
		AllowUpgrade: true, FilterGroupIDs: []string{rg.ID}, AutoMode: "auto", MinQuality: "all", ZhOnly: true,
	})
	_ = db.MarkEpisodeVerifiedWithPriority(sOld.ID, 1, 1, st.ID, "/old/ep1_hdr.mkv", "old_f", 1000, 0, true, 10, "reconcile")
	_, _ = db.UpsertSubscriptionSource(store.SubscriptionSource{
		SubscriptionID: sOld.ID, SourceType: "share_guangya", SourceURL: "https://www.guangyapan.com/s/lowold", Status: "active",
	})
	mock.diskItems = []storage.Entry{
		{Name: "老源剧 S01E01 2160p HDR 中字.mkv", Path: "/old/ep1_hdr.mkv", SizeByte: 1000},
	}
	mock.shareItems = []storage.ShareEntry{
		{FileID: "low_1", Name: "老源剧 S01E01 720p.mkv", SizeByte: 300},
	}
	tgProv := &staticSearchProvider{
		name: "tg",
		cands: []Candidate{{
			Fingerprint: "tg:upg:remux1", Origin: "tg", Kind: "share_guangya",
			Title: "老源剧 S01E01 2160p REMUX 中字", URL: "https://www.guangyapan.com/s/remux1",
			Episodes: []int{1}, SeasonHint: 1, HasChineseSub: true, QualityRank: 0,
		}},
	}
	eng.SetProviders(tgProv)
	sum, err := eng.CheckOne(context.Background(), sOld.ID, "manual")
	if err != nil {
		t.Fatal(err)
	}
	if sum.NewCandidates == 0 {
		t.Fatalf("low-quality old source deadlocked TG upgrade discovery: sum=%+v", sum)
	}
	// Completed subscription does not create duplicate history rows on repeated CheckOne
	_, _ = db.ArchiveSubscription(sOld.ID, "completed", false)
	hBefore, _ := db.ListSubscriptionHistory("all", "老源剧", 20, 0)
	_, _ = eng.CheckOne(context.Background(), sOld.ID, "manual")
	hAfter, _ := db.ListSubscriptionHistory("all", "老源剧", 20, 0)
	if len(hAfter) != len(hBefore) {
		t.Fatalf("expected no duplicate archive on completed subscription, before=%d after=%d", len(hBefore), len(hAfter))
	}

	// 4. Share missing target episode MUST fail rather than fall back to allVideoIDs
	sShare, _ := db.SaveSubscription(store.Subscription{
		Title: "严格转存剧", MediaType: "tv", SeasonNum: 1,
		PrimaryStorageID: st.ID, PrimaryDstPath: "/strict",
	})
	mock.shareItems = []storage.ShareEntry{{FileID: "wrong_ep", Name: "严格转存剧 S01E09 1080p.mkv", SizeByte: 900}}
	err = eng.executeCandidate(context.Background(), sShare, Candidate{
		Kind: "share_guangya", Title: "严格转存剧 S01E02 1080p",
		URL: "https://www.guangyapan.com/s/wrong", Episodes: []int{2},
	}, map[int]store.SubscriptionEpisode{})
	if err == nil {
		t.Fatal("expected share missing target ep 2 to return error instead of saving ep 9")
	}

	// 5. Partial rapid hit marks ONLY matched episode verified
	sRap, _ := db.SaveSubscription(store.Subscription{
		Title: "秒传剧", MediaType: "tv", SeasonNum: 1,
		PrimaryStorageID: st.ID, PrimaryDstPath: "/rap",
	})
	_ = db.UpsertSubscriptionEpisode(store.SubscriptionEpisode{SubscriptionID: sRap.ID, SeasonNum: 1, EpisodeNum: 1, Status: "missing"})
	_ = db.UpsertSubscriptionEpisode(store.SubscriptionEpisode{SubscriptionID: sRap.ID, SeasonNum: 1, EpisodeNum: 2, Status: "missing"})
	rmock.rapidHit = true
	rapErr := eng.executeCandidate(context.Background(), sRap, Candidate{
		Kind: "rapid", Title: "秒传剧 S01E01 1080p",
		URL: "0123456789abcdef0123456789abcdef#1000#秒传剧S01E01.mkv",
		Episodes: []int{1, 2}, QualityRank: 1, HasChineseSub: false,
	}, map[int]store.SubscriptionEpisode{})
	if rapErr != nil {
		t.Fatalf("unexpected rapid err: %v", rapErr)
	}
	rapEps, _ := db.ListSubscriptionEpisodes(sRap.ID)
	for _, ep := range rapEps {
		if ep.EpisodeNum == 1 && ep.Status != "verified" {
			t.Fatalf("expected rapid-matched ep 1 verified, got %s", ep.Status)
		}
		if ep.EpisodeNum == 2 && ep.Status == "verified" {
			t.Fatalf("unmatched ep 2 MUST NOT be marked verified")
		}
	}
}
