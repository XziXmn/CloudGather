package sub

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

type rapidMockDriver struct {
	mockCloudDriver
	mu          sync.Mutex
	hitMD5s     map[string]bool
	rapidCalls  int
	uploadCalls int
}

func (m *rapidMockDriver) CheckRapidUpload(_ context.Context, probe storage.RapidUploadProbe) (storage.RapidUploadResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rapidCalls++
	if m.hitMD5s[strings.ToLower(probe.MD5)] {
		return storage.RapidUploadResult{Matched: true, FileID: "rf_" + probe.MD5[:6]}, nil
	}
	return storage.RapidUploadResult{Matched: false}, nil
}

func TestPhase2UpgradeStateMachineAndRapidChannel(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "p2.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	_, _ = db.SaveStorage(store.Storage{ID: "p123_main", Name: "123主", DriverType: "pan123", Enabled: true})

	hitMD5 := "5d41402abc4b2a76b9719d911017c592"
	missMD5 := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	drv := &rapidMockDriver{
		mockCloudDriver: mockCloudDriver{
			driverType: "pan123",
			caps:       storage.Capabilities{CanWrite: true, CanShare: true, CanOffline: true, CanRapidUpload: true},
			diskItems: []storage.Entry{
				{Name: "洗版剧 S01E01 1080p 中字.mkv", Path: "/tv/S01E01_1080p.mkv", FileID: "f_old", SizeByte: 1000},
				{Name: "洗版剧 S01E01 4K WEB-DL 中字.mkv", Path: "/tv/S01E01_4k.mkv", FileID: "f_4k", SizeByte: 5000},
			},
		},
		hitMD5s: map[string]bool{hitMD5: true},
	}

	eng := NewEngine(db, nil, func(st store.Storage) (storage.Driver, error) {
		return drv, nil
	})

	// 1. Rapid hit executes zero-traffic rapid upload & records priority=100 for top rule tier.
	s, err := db.SaveSubscription(store.Subscription{
		ID:               "sub_upg",
		Title:            "洗版剧",
		MediaType:        "tv",
		SeasonNum:        1,
		PrimaryStorageID: "p123_main",
		PrimaryDstPath:   "/tv",
		AutoMode:         "auto",
		ZhOnly:           true,
		MinQuality:       "720p",
		AllowUpgrade:     true,
		FilterGroupIDs:   []string{"rg_4k_zh"},
		StartEpisode:         1,
		TotalEpisode:         1,
		Status:               "airing",
		ScheduleOverrideJSON: `{"show_ended":true}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = db.MarkEpisodeVerifiedWithPriority(s.ID, 1, 1, "p123_main", "/tv/S01E01_1080p.mkv", "f_old", 1000, 1, true, 40, "tg")

	// Rapid miss MUST fail cleanly without real upload.
	if err := eng.executeCandidate(context.Background(), s, Candidate{
		Kind: "rapid", Title: "洗版剧 S01E01 4K WEB-DL 中字",
		URL: "123://Test.S01E01.4K.mkv|1024|" + missMD5, Episodes: []int{1},
	}, map[int]store.SubscriptionEpisode{}); err == nil {
		t.Fatalf("expected rapid miss error")
	}
	if drv.uploadCalls != 0 {
		t.Fatalf("rapid miss must never trigger real upload")
	}

	// Rapid hit upgrades episode priority to 100 and queues old file into deletion_queue!
	prevEps := map[int]store.SubscriptionEpisode{
		1: {EpisodeNum: 1, Status: "verified", TargetStorageID: "p123_main", LandedPath: "/tv/S01E01_1080p.mkv", QualityRank: 1, HasZhSub: true, Priority: 40},
	}
	if err := eng.executeCandidate(context.Background(), s, Candidate{
		Kind: "rapid", Title: "洗版剧 S01E01 4K WEB-DL 中字",
		URL: "123://Test.S01E01.4K.mkv|5000|" + hitMD5, Episodes: []int{1}, QualityRank: 0, HasChineseSub: true, RulePriority: 100,
	}, prevEps); err != nil {
		t.Fatalf("rapid hit failed: %v", err)
	}
	eps, _ := db.ListSubscriptionEpisodes(s.ID)
	if len(eps) != 1 || eps[0].Priority != 100 {
		t.Fatalf("expected episode priority upgraded to 100, got %+v", eps)
	}
	var delCnt int
	if err := db.SQL().QueryRow(`SELECT COUNT(1) FROM deletion_queue WHERE pipeline_id=?`, s.ID).Scan(&delCnt); err != nil || delCnt == 0 {
		t.Fatalf("expected replaced old episode enqueued into deletion_queue (cnt=%d err=%v)", delCnt, err)
	}

	// CheckOne sees curPriority=100 & lack=0 -> marks completed and archives to subscription_history.
	sum, err := eng.CheckOne(context.Background(), s.ID, "manual")
	if err != nil {
		t.Fatalf("CheckOne completion failed: %v", err)
	}
	if sum.WindowState != "COMPLETED" {
		t.Fatalf("expected COMPLETED after upgrade hits 100, got %+v", sum)
	}
	hist, _ := db.ListSubscriptionHistory("tv", "洗版剧", 10, 0)
	if len(hist) != 1 {
		t.Fatalf("expected 1 archived history entry, got %+v", hist)
	}

	// 2. Fixed searchIntervalHours advances nextCheckAt strictly by configured hours.
	fixedSub := store.Subscription{SearchIntervalHours: 6, AllowUpgrade: false}
	baseNow := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	_, _, nt, _ := ComputeNextCheck(fixedSub, nil, baseNow, false)
	if !nt.Equal(baseNow.Add(6 * time.Hour)) {
		t.Fatalf("expected fixed +6h interval, got %v", nt)
	}

	// 3. Pluggable ProviderRegistry & AllowProvider whitelist.
	eng.RegisterProvider(ProviderDescriptor{ID: "custom_site", Name: "自定义站"}, &staticSearchProvider{name: "custom_site"})
	if AllowProvider([]string{"custom_site"}, "tg") {
		t.Fatalf("expected tg excluded when sourceSites=[custom_site]")
	}
	if !AllowProvider([]string{"custom_site"}, "custom_site") {
		t.Fatalf("expected custom_site allowed")
	}
	if len(eng.ListProviders(context.Background())) == 0 {
		t.Fatalf("expected registered providers listed")
	}
}
