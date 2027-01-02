package sub

import (
	"context"
	"path/filepath"
	"sync"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

type failoverMockShareDriver struct {
	*mockCloudDriver
	mu        sync.Mutex
	savedURLs []string
}

func (m *failoverMockShareDriver) Capabilities() storage.Capabilities {
	return storage.Capabilities{CanWrite: true, CanShare: true, CanOffline: true}
}

func (m *failoverMockShareDriver) ListShare(_ context.Context, ref storage.ShareRef, _ storage.ShareListOptions) (storage.ShareListResult, error) {
	return storage.ShareListResult{
		Entries: []storage.ShareEntry{
			{FileID: "f1", Name: "Show.S01E01.2160p.WEB-DL.mkv", RelPath: "/Show.S01E01.2160p.WEB-DL.mkv", SizeByte: 4096},
		},
	}, nil
}

func (m *failoverMockShareDriver) SaveShare(_ context.Context, ref storage.ShareRef, _ []string, _ string) (storage.ShareSaveResult, error) {
	m.mu.Lock()
	m.savedURLs = append(m.savedURLs, ref.RawURL)
	m.mu.Unlock()
	if ref.ShareID == "dead_share" {
		return storage.ShareSaveResult{}, storage.ErrShareExpired
	}
	return storage.ShareSaveResult{SavedCount: 1, Completed: true}, nil
}

func (m *failoverMockShareDriver) ParseShareURL(rawURL, passCode string) (storage.ShareRef, error) {
	id := "good_share"
	if rawURL == "https://www.123pan.com/s/dead_share" {
		id = "dead_share"
	}
	return storage.ShareRef{Provider: "pan123", RawURL: rawURL, ShareID: id, PassCode: passCode}, nil
}

func TestCheckOne_SameCycleFailoverOnExpiredShare(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "failover.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	st, err := db.SaveStorage(store.Storage{ID: "st_fo", Name: "123测试盘", DriverType: "pan123", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	drv := &failoverMockShareDriver{mockCloudDriver: &mockCloudDriver{}}
	eng := NewEngine(db, nil, func(store.Storage) (storage.Driver, error) {
		return drv, nil
	})
	eng.SetProviders() // No external search; feed seeds directly.

	subRow, err := db.SaveSubscription(store.Subscription{
		ID:               "sub_fo",
		Title:            "Show",
		MediaType:        "tv",
		SeasonNum:        1,
		TotalEpisode:     1,
		ManualTotalEpisode: true,
		PrimaryStorageID: st.ID,
		PrimaryDstPath:   "/nas/电视剧/Show",
		AutoMode:         "auto",
	})
	if err != nil {
		t.Fatal(err)
	}
	oldSrc, err := db.UpsertSubscriptionSource(store.SubscriptionSource{
		SubscriptionID: subRow.ID,
		SourceType:     "share_123",
		SourceURL:      "https://www.123pan.com/s/dead_share",
		Label:          "旧失效源",
		Status:         "active",
	})
	if err != nil {
		t.Fatal(err)
	}

	seeds := []Candidate{
		{
			SubscriptionID: subRow.ID,
			Origin:         "old_share",
			OriginRef:      oldSrc.ID,
			Kind:           "share_123",
			Title:          "Show S01E01 2160p WEB-DL 简中字幕",
			URL:            "https://www.123pan.com/s/dead_share",
			Episodes:       []int{1},
			QualityRank:    1,
			HasChineseSub:  true,
			Confidence:     0.95,
			Score:          96,
		},
		{
			SubscriptionID: subRow.ID,
			Origin:         "tg",
			Kind:           "share_123",
			Title:          "Show S01E01 2160p WEB-DL 简中字幕 备用",
			URL:            "https://www.123pan.com/s/good_share",
			Episodes:       []int{1},
			QualityRank:    1,
			HasChineseSub:  true,
			Confidence:     0.92,
			Score:          88,
		},
	}

	sum, err := eng.checkOneWithSeeds(context.Background(), subRow.ID, "test", seeds)
	if err != nil {
		t.Fatalf("checkOneWithSeeds failed: %v", err)
	}
	if sum.AutoExecuted != 1 {
		cands, _ := db.ListSubscriptionCandidates(subRow.ID, "")
		srcs, _ := db.ListSubscriptionSources(subRow.ID)
		t.Fatalf("expected same-cycle failover AutoExecuted=1, got %+v (cands=%+v srcs=%+v)", sum, cands, srcs)
	}
	drv.mu.Lock()
	saved := append([]string(nil), drv.savedURLs...)
	drv.mu.Unlock()
	if len(saved) != 2 || saved[0] != "https://www.123pan.com/s/dead_share" || saved[1] != "https://www.123pan.com/s/good_share" {
		t.Fatalf("expected dead_share attempted first then failover to good_share, got %v", saved)
	}
	sources, err := db.ListSubscriptionSources(subRow.ID)
	if err != nil {
		t.Fatal(err)
	}
	var oldExpired, newActive bool
	for _, src := range sources {
		if src.SourceURL == "https://www.123pan.com/s/dead_share" && src.Status == "expired" {
			oldExpired = true
		}
		if src.SourceURL == "https://www.123pan.com/s/good_share" && src.Status == "active" {
			newActive = true
		}
	}
	if !oldExpired || !newActive {
		t.Fatalf("expected dead source marked expired and good source bound active, got %+v", sources)
	}
}
