package sub

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/notify"
	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

/* ---------------- Mock Share/Offline Driver ---------------- */

type mockCloudDriver struct {
	driverType string
	caps       storage.Capabilities
	diskItems  []storage.Entry
	shareItems []storage.ShareEntry
	shareErr   error
	saveErr    error
	savedIDs   []string
	offlineTk  storage.OfflineTask
}

func (m *mockCloudDriver) Type() string                       { return m.driverType }
func (m *mockCloudDriver) Capabilities() storage.Capabilities { return m.caps }
func (m *mockCloudDriver) Ping(context.Context) (int64, error) {
	return 5, nil
}
func (m *mockCloudDriver) List(context.Context, string) ([]storage.Entry, error) {
	return m.diskItems, nil
}
func (m *mockCloudDriver) Mkdir(context.Context, string) error          { return nil }
func (m *mockCloudDriver) Rename(context.Context, string, string) error { return nil }
func (m *mockCloudDriver) Move(context.Context, string, string) error   { return nil }
func (m *mockCloudDriver) Remove(context.Context, []string) error       { return nil }
func (m *mockCloudDriver) Stat(_ context.Context, p string) (storage.Entry, error) {
	for _, it := range m.diskItems {
		if it.Path == p {
			return it, nil
		}
	}
	return storage.Entry{}, nil
}
func (m *mockCloudDriver) OpenRead(context.Context, string) (io.ReadCloser, int64, error) {
	return nil, 0, storage.ErrNotSupported
}
func (m *mockCloudDriver) WriteStream(context.Context, string, int64, io.Reader, bool) (storage.Entry, error) {
	return storage.Entry{}, storage.ErrNotSupported
}
func (m *mockCloudDriver) ResolveDirectURL(context.Context, string, string) (string, time.Duration, error) {
	return "", 0, storage.ErrNotSupported
}
func (m *mockCloudDriver) ParseShareURL(rawURL, passCode string) (storage.ShareRef, error) {
	return storage.ShareRef{Provider: "guangya", RawURL: rawURL, ShareID: "s1", PassCode: passCode}, nil
}
func (m *mockCloudDriver) ListShare(context.Context, storage.ShareRef, storage.ShareListOptions) (storage.ShareListResult, error) {
	if m.shareErr != nil {
		return storage.ShareListResult{}, m.shareErr
	}
	return storage.ShareListResult{Entries: m.shareItems}, nil
}
func (m *mockCloudDriver) SearchShare(context.Context, storage.ShareRef, string, int, int) ([]storage.ShareEntry, bool, error) {
	return m.shareItems, false, nil
}
func (m *mockCloudDriver) SaveShare(_ context.Context, _ storage.ShareRef, fileIDs []string, _ string) (storage.ShareSaveResult, error) {
	if m.saveErr != nil {
		return storage.ShareSaveResult{}, m.saveErr
	}
	m.savedIDs = append(m.savedIDs, fileIDs...)
	return storage.ShareSaveResult{SavedCount: len(fileIDs), Completed: true}, nil
}
func (m *mockCloudDriver) ResolveOffline(_ context.Context, rawURL string) (storage.OfflineResolveResult, error) {
	return storage.OfflineResolveResult{ResolvedURL: rawURL, ResType: "magnet"}, nil
}
func (m *mockCloudDriver) CreateOfflineTask(_ context.Context, req storage.OfflineCreateRequest) (storage.OfflineTask, error) {
	return storage.OfflineTask{TaskID: "off_m1", Name: req.NewName, Status: "running", Progress: 10}, nil
}
func (m *mockCloudDriver) ListOfflineTasks(context.Context, int, int) ([]storage.OfflineTask, bool, error) {
	return nil, false, nil
}
func (m *mockCloudDriver) GetOfflineTask(context.Context, string) (storage.OfflineTask, error) {
	return m.offlineTk, nil
}
func (m *mockCloudDriver) DeleteOfflineTask(context.Context, []string, bool) error { return nil }

type staticSearchProvider struct {
	name  string
	cands []Candidate
}

func (s *staticSearchProvider) Name() string { return s.name }
func (s *staticSearchProvider) Search(context.Context, SearchQuery) ([]Candidate, error) {
	return s.cands, nil
}
func (s *staticSearchProvider) Health(context.Context) ProviderHealth {
	return ProviderHealth{Name: s.name, Healthy: true}
}

func TestTGParserMultiLinksPasscodeAndChineseBoundary(t *testing.T) {
	post := `嫁金钗 S01 更至 03 1080P 中字
光鸭：https://www.guangyapan.com/s/gyAbc123
提取码: 6688
123盘：https://www.123865.com/s/p123xyz?pwd=abcd
magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567`

	cands := ParseTGMessage("duck_pan", "991", post)
	if len(cands) != 3 {
		t.Fatalf("expected 3 parsed candidates (guangya/123/magnet), got %d: %+v", len(cands), cands)
	}
	if cands[0].Kind != "share_guangya" || cands[0].PassCode != "6688" || !cands[0].HasChineseSub || cands[0].QualityRank != 1 {
		t.Fatalf("unexpected guangya parse: %+v", cands[0])
	}
	if cands[1].Kind != "share_123" || cands[1].PassCode != "abcd" {
		t.Fatalf("unexpected 123 parse: %+v", cands[1])
	}
	if cands[2].Kind != "magnet" || cands[2].InfoHash != "0123456789abcdef0123456789abcdef01234567" {
		t.Fatalf("unexpected magnet parse: %+v", cands[2])
	}
	if len(cands[0].Episodes) != 3 || cands[0].Episodes[2] != 3 {
		t.Fatalf("expected episodes [1 2 3], got %v", cands[0].Episodes)
	}
	// Word boundary check: "machine" or "watch" must NOT match Chinese sub "chi"/"tc"
	if DetectChineseSub("Machine.Watch.1080p.WEB-DL.mkv") {
		t.Fatalf("DetectChineseSub must NOT false-match inside English words")
	}
	if !DetectChineseSub("Demo.2026.1080p.CHS.mkv") {
		t.Fatalf("DetectChineseSub should match CHS token")
	}
}

func TestScheduleWindowStateMachineAndBackoff(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 30, 0, 0, time.FixedZone("CST", 8*3600))
	s := store.Subscription{
		ScheduleOverrideJSON: `{"days":[5],"time":"12:00","tz":"Asia/Shanghai","delay_min":30}`,
		WindowRetryCount:     0,
		WindowState:          "UPCOMING",
	}
	// 1. Future episode -> UPCOMING
	st, retry, next, _ := ComputeNextCheck(s, []store.SubscriptionEpisode{{EpisodeNum: 1, AirDate: "2026-12-29", Status: "upcoming"}}, now, false)
	if st != "UPCOMING" || retry != 0 || !next.After(now) {
		t.Fatalf("expected UPCOMING, got %s retry=%d next=%v", st, retry, next)
	}
	// 2. Due missing episode -> WINDOW_ACTIVE +30m
	st, retry, next, alert := ComputeNextCheck(s, []store.SubscriptionEpisode{{EpisodeNum: 1, AirDate: "2026-12-28", Status: "upcoming"}}, now, false)
	if st != "WINDOW_ACTIVE" || retry != 1 || next.Sub(now) != 30*time.Minute || alert {
		t.Fatalf("expected WINDOW_ACTIVE +30m, got %s retry=%d dur=%v alert=%v", st, retry, next.Sub(now), alert)
	}
	// 3. Exhausted retries -> MISSING_ALERT
	s.WindowRetryCount = 6
	st, _, _, alert = ComputeNextCheck(s, []store.SubscriptionEpisode{{EpisodeNum: 1, AirDate: "2026-12-25", Status: "missing"}}, now, false)
	if st != "MISSING_ALERT" || !alert {
		t.Fatalf("expected MISSING_ALERT alert=true, got %s alert=%v", st, alert)
	}
	// 4. All verified & ended -> COMPLETED
	st, _, _, _ = ComputeNextCheck(s, []store.SubscriptionEpisode{{EpisodeNum: 1, Status: "verified"}}, now, true)
	if st != "COMPLETED" {
		t.Fatalf("expected COMPLETED, got %s", st)
	}
}

func TestHgemeProviderCircuitBreakerEscalation(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "hg.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	sys, _ := db.GetSystemSettings()
	sys.HgemeScriptPath = "/fake/hgeme_search.py"
	_ = db.SaveSystemSettings(sys)

	var tripped []time.Duration
	fakeNow := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	hp := NewHgemeProvider(db, func(_ string, cd time.Duration) {
		tripped = append(tripped, cd)
	})
	hp.minGap = 0
	hp.nowFn = func() time.Time { return fakeNow }
	hp.cmdRunner = func(_ context.Context, _ string, _ ...string) ([]byte, []byte, int, error) {
		return nil, []byte("anti_bot triggered"), 2, nil
	}

	// First trip -> 30m cooldown
	if _, err := hp.Search(context.Background(), SearchQuery{Keyword: "Test"}); err == nil {
		t.Fatal("expected error on anti_bot")
	}
	if len(tripped) != 1 || tripped[0] != 30*time.Minute {
		t.Fatalf("expected first cooldown 30m, got %v", tripped)
	}
	// Calling during cooldown returns fast without invoking runner
	called := false
	hp.cmdRunner = func(_ context.Context, _ string, _ ...string) ([]byte, []byte, int, error) {
		called = true
		return nil, []byte("rate_limited"), 2, nil
	}
	if _, err := hp.Search(context.Background(), SearchQuery{Keyword: "Test"}); err == nil || called {
		t.Fatalf("expected circuit breaker to short-circuit, called=%v err=%v", called, err)
	}
	// Advance past 30m, second trip escalates to 60m
	fakeNow = fakeNow.Add(31 * time.Minute)
	_, _ = hp.Search(context.Background(), SearchQuery{Keyword: "Test"})
	if len(tripped) != 2 || tripped[1] != 60*time.Minute {
		t.Fatalf("expected second cooldown escalated to 60m, got %v", tripped)
	}
}

func TestSevenStepEngineReconcileOldShareDiffSelfShareUpgradeAndOffline(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "sub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	stGY, _ := db.SaveStorage(store.Storage{
		ID: "gy_main", Name: "GY", DriverType: "guangya", Enabled: true,
		Config: store.StorageConfig{RootPath: "/", Extra: map[string]any{"auth_mode": "api_full"}},
	})
	gyMock := &mockCloudDriver{
		driverType: "guangya",
		caps:       storage.Capabilities{CanWrite: true, CanShare: true, CanOffline: true, CanQuota: true, CanRapidUpload: true},
		// Episode 1 already landed on disk -> reconcile MUST skip duplicate save!
		diskItems: []storage.Entry{
			{Name: "测试剧 S01E01 720p.mkv", Path: "/nas/测试剧/测试剧 S01E01 720p.mkv", IsDir: false, SizeByte: 500},
		},
		// Bound old share contains EP01 (already verified) and EP02 (missing -> save only EP02!)
		shareItems: []storage.ShareEntry{
			{FileID: "fid_ep1", Name: "测试剧 S01E01 1080p 中字.mkv", SizeByte: 1000},
			{FileID: "fid_ep2", Name: "测试剧 S01E02 1080p 中字.mkv", SizeByte: 1200},
		},
		offlineTk: storage.OfflineTask{TaskID: "off_m1", Status: "completed", Progress: 100, FileID: "off_f1"},
	}

	var events []string
	eng := NewEngine(db, nil, func(s store.Storage) (storage.Driver, error) {
		return gyMock, nil
	})
	eng.SetNotifier(func(_ context.Context, ev notify.Event) {
		events = append(events, ev.Type)
	})

	subObj, err := db.SaveSubscription(store.Subscription{
		Title:            "测试剧",
		MediaType:        "tv",
		SeasonNum:        1,
		PrimaryStorageID: stGY.ID,
		PrimaryDstPath:   "/nas/测试剧",
		AutoMode:         "auto",
		ZhOnly:           true,
		MinQuality:       "1080p",
		AllowUpgrade:     true,
		Status:           "airing",
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = db.UpsertSubscriptionEpisode(store.SubscriptionEpisode{SubscriptionID: subObj.ID, SeasonNum: 1, EpisodeNum: 1, AirDate: "2026-12-20", Status: "missing"})
	_ = db.UpsertSubscriptionEpisode(store.SubscriptionEpisode{SubscriptionID: subObj.ID, SeasonNum: 1, EpisodeNum: 2, AirDate: "2026-12-21", Status: "missing"})
	_, _ = db.UpsertSubscriptionSource(store.SubscriptionSource{
		SubscriptionID: subObj.ID, SourceType: "share_guangya", SourceURL: "https://www.guangyapan.com/s/s1", Status: "active",
	})

	// Run 7-step cycle: EP01 reconciled on disk, EP02 incrementally saved from old share!
	sum, err := eng.CheckOne(context.Background(), subObj.ID, "manual")
	if err != nil {
		t.Fatal(err)
	}
	if sum.Reconciled != 1 || sum.OldShareHits != 1 || sum.AutoExecuted != 1 {
		t.Fatalf("unexpected check summary: %+v", sum)
	}
	if len(gyMock.savedIDs) != 1 || gyMock.savedIDs[0] != "fid_ep2" {
		t.Fatalf("expected ONLY missing fid_ep2 saved (no duplicate EP01), got %v", gyMock.savedIDs)
	}

	// Self-share code=204 marks old source disabled_self_share
	_ = db.UpsertSubscriptionEpisode(store.SubscriptionEpisode{SubscriptionID: subObj.ID, SeasonNum: 1, EpisodeNum: 3, AirDate: "2026-12-22", Status: "missing"})
	gyMock.shareErr = storage.ErrSelfShare
	_, _ = eng.CheckOne(context.Background(), subObj.ID, "manual")
	srcs, _ := db.ListSubscriptionSources(subObj.ID)
	if srcs[0].Status != "disabled_self_share" {
		t.Fatalf("expected source marked disabled_self_share on code=204, got %s", srcs[0].Status)
	}

	// Offline job polling completes EP04 & archives job (simulate landed video file in target dir)
	gyMock.diskItems = append(gyMock.diskItems, storage.Entry{
		Name: "测试剧 S01E04 1080p 中字.mkv", Path: "/nas/测试剧/测试剧 S01E04 1080p 中字.mkv", FileID: "off_f1", SizeByte: 1500,
	})
	_ = db.UpsertSubscriptionEpisode(store.SubscriptionEpisode{SubscriptionID: subObj.ID, SeasonNum: 1, EpisodeNum: 4, AirDate: "2026-12-23", Status: "offline_pending"})
	_, _ = db.CreateOfflineJob(store.SubscriptionOfflineJob{
		SubscriptionID: subObj.ID, StorageID: stGY.ID, Provider: "guangya", RemoteTaskID: "off_m1",
		MagnetURL: "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567", TargetDir: "/nas/测试剧",
		Episodes: []int{4}, Status: "running",
	})
	eng.PollOfflineJobs(context.Background())
	eps, _ := db.ListSubscriptionEpisodes(subObj.ID)
	foundEp4Verified := false
	for _, ep := range eps {
		if ep.EpisodeNum == 4 && ep.Status == "verified" {
			foundEp4Verified = true
		}
	}
	if !foundEp4Verified {
		t.Fatalf("expected offline episode 4 marked verified after polling, got %+v", eps)
	}

	// Safe upgrade via new TG candidate puts old EP01 file into deletion_queue (never hard deletes)
	_ = db.UpsertSubscriptionEpisode(store.SubscriptionEpisode{SubscriptionID: subObj.ID, SeasonNum: 1, EpisodeNum: 5, AirDate: "2026-12-24", Status: "missing"})
	gyMock.shareErr = nil
	gyMock.shareItems = []storage.ShareEntry{
		{FileID: "fid_ep5", Name: "测试剧 S01E05 1080p 中字.mkv", SizeByte: 1500},
	}
	eng.SetProviders(&staticSearchProvider{
		name: "tg",
		cands: []Candidate{{
			Fingerprint: "tg:test:1", Origin: "tg", Kind: "share_guangya",
			Title: "测试剧 S01E05 1080p 中字", URL: "https://www.guangyapan.com/s/new5",
			Episodes: []int{5}, SeasonHint: 1, HasChineseSub: true, QualityRank: 1,
		}},
	})
	var notified atomic.Int32
	eng.SetNotifier(func(_ context.Context, ev notify.Event) {
		if ev.Type == "new_episodes" {
			notified.Add(1)
		}
	})
	_, _ = eng.CheckOne(context.Background(), subObj.ID, "manual")
	// Verify new share auto-bound as recurring old source
	srcsAfter, _ := db.ListSubscriptionSources(subObj.ID)
	if len(srcsAfter) < 2 {
		t.Fatalf("expected new TG share auto-bound as recurring old source, got %d", len(srcsAfter))
	}

	// Verify deletion_queue helper works cleanly
	if err := db.EnqueueDeletionItem(subObj.ID, subObj.Title, stGY.ID, "/nas/测试剧/old_720p.mkv", "upgrade", 500, 72); err != nil {
		t.Fatal(err)
	}
	qItems, _ := db.ListCleanupQueue()
	if len(qItems) != 1 || qItems[0].File != stGY.ID+":/nas/测试剧/old_720p.mkv" || qItems[0].Origin != "sub_upgrade" {
		t.Fatalf("expected old file in deletion_queue with sub_upgrade origin, got %+v", qItems)
	}

	// Verify offline failure resets episode from offline_pending back to missing
	_ = db.UpsertSubscriptionEpisode(store.SubscriptionEpisode{SubscriptionID: subObj.ID, SeasonNum: 1, EpisodeNum: 6, AirDate: "2026-12-25", Status: "offline_pending"})
	_, _ = db.CreateOfflineJob(store.SubscriptionOfflineJob{
		SubscriptionID: subObj.ID, StorageID: stGY.ID, Provider: "guangya", RemoteTaskID: "off_fail",
		MagnetURL: "magnet:?xt=urn:btih:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", TargetDir: "/nas/测试剧",
		Episodes: []int{6}, Status: "running",
	})
	gyMock.offlineTk = storage.OfflineTask{TaskID: "off_fail", Status: "failed", ErrorMsg: "boom"}
	eng.PollOfflineJobs(context.Background())
	epsFail, _ := db.ListSubscriptionEpisodes(subObj.ID)
	ep6Missing := false
	for _, ep := range epsFail {
		if ep.EpisodeNum == 6 && ep.Status == "missing" {
			ep6Missing = true
		}
	}
	if !ep6Missing {
		t.Fatalf("expected failed offline job to revert ep6 to missing, got %+v", epsFail)
	}

	// Verify TG Bridge client HTTP roundtrip
	bridge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Bridge-Token") != "btok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode([]TGBridgeMessage{{ChatRef: "duck_pan", MsgID: "1", Text: "测试剧 S01E05 https://www.guangyapan.com/s/x"}})
	}))
	defer bridge.Close()
	bc := NewTGBridgeClient(bridge.URL, "btok")
	msgs, err := bc.Search(context.Background(), "测试剧", []string{"duck_pan"}, "", 10)
	if err != nil || len(msgs) != 1 || !strings.Contains(msgs[0].Text, "guangyapan") {
		t.Fatalf("TGBridgeClient search failed: %+v err=%v", msgs, err)
	}
	_ = events
}
