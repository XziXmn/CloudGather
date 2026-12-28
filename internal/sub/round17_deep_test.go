package sub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

type r17MockDriver struct {
	mockCloudDriver
	mu           sync.Mutex
	completed    bool
	offlineCalls int
	saveCalls    int
	saveDsts     []string
}

func (m *r17MockDriver) SaveShare(_ context.Context, _ storage.ShareRef, fileIDs []string, dstDir string) (storage.ShareSaveResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.saveErr != nil {
		return storage.ShareSaveResult{}, m.saveErr
	}
	m.saveCalls++
	m.saveDsts = append(m.saveDsts, dstDir)
	m.savedIDs = append(m.savedIDs, fileIDs...)
	return storage.ShareSaveResult{SavedCount: len(fileIDs), Completed: m.completed}, nil
}

func (m *r17MockDriver) CreateOfflineTask(_ context.Context, req storage.OfflineCreateRequest) (storage.OfflineTask, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.offlineCalls++
	return storage.OfflineTask{TaskID: "off_r17", Name: req.NewName, Status: "running", Progress: 5}, nil
}

func openR17DB(t *testing.T) *store.DB {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "r17.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestRound17ParsersAndConfidence(t *testing.T) {
	// DetectChineseSub must ignore file-size tokens like 2.4GB / 10 GB.
	if DetectChineseSub("Dune.2024.1080p.2.4GB.mkv") {
		t.Fatalf("2.4GB must not false-match GB Chinese subtitle marker")
	}
	if DetectChineseSub("Show.S01E01.10 GB.WEB-DL.mkv") {
		t.Fatalf("10 GB must not false-match GB Chinese subtitle marker")
	}
	if !DetectChineseSub("Show.S01E01.[GB].1080p.mkv") || !DetectChineseSub("Show.S01E01.CHS.mkv") || !DetectChineseSub("某剧.中字.mkv") {
		t.Fatalf("legitimate Chinese subtitle markers should match")
	}

	// DetectQualityRank must respect 4K boundaries.
	if got := DetectQualityRank("Show.S01E01.4K.HDR.mkv"); got != 0 {
		t.Fatalf("expected 4K rank 0, got %d", got)
	}
	if got := DetectQualityRank("Show.S04K.1080p.mkv"); got == 0 {
		t.Fatalf("S04K must not false-match 4K, got %d", got)
	}

	// ExtractEpisodes must ignore DTS5.1 / DDP5.1 and 全4K / 全1080P.
	if eps := ExtractEpisodes("Movie.2024.2160p.DTS5.1.DDP5.1.mkv"); len(eps) != 0 {
		t.Fatalf("audio channels must not parse as episodes: %v", eps)
	}
	if eps := ExtractEpisodes("某剧.全4K.HDR.合集"); len(eps) != 0 {
		t.Fatalf("全4K must not parse as episodes: %v", eps)
	}
	if eps := ExtractEpisodes("某剧.全1080P.HDR.合集"); len(eps) != 0 {
		t.Fatalf("全1080P must not parse as episodes: %v", eps)
	}
	if eps := ExtractEpisodes("某剧.S01E03.1080p.mkv"); len(eps) != 1 || eps[0] != 3 {
		t.Fatalf("expected [3], got %v", eps)
	}

	// Single-char alias must not falsely short-circuit ComputeConfidence title matching.
	subItem := store.Subscription{Title: "繁花", Aliases: []string{"花"}, SeasonNum: 1}
	conf := ComputeConfidence(subItem, []int{1}, Candidate{Title: "完全无关的花园 S01E01 1080p", Episodes: []int{1}, QualityRank: 1})
	if conf >= 0.75 {
		t.Fatalf("single-char alias should not yield high confidence, got %.2f", conf)
	}
}

func TestRound17ScheduleEndedAndOverride(t *testing.T) {
	if !IsShowEndedStatus("Ended") || !IsShowEndedStatus("canceled") || !IsShowEndedStatus("completed") {
		t.Fatalf("expected ended statuses to return true")
	}
	if IsShowEndedStatus("Returning Series") || IsShowEndedStatus("airing") {
		t.Fatalf("expected airing statuses to return false")
	}

	db := openR17DB(t)
	s, err := db.SaveSubscription(store.Subscription{
		ID:                   "sub_ov",
		Title:                "测试剧集",
		SeasonNum:            1,
		PrimaryStorageID:     "st1",
		PrimaryDstPath:       "/剧集/测试",
		ScheduleOverrideJSON: `{"days":[1,2,3,4,5,6,7],"time":"00:00","tz":"UTC","delay_min":0,"max_episode":3}`,
		CreatedAt:            time.Now().UTC().Add(-48 * time.Hour).Format(time.RFC3339),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := SyncSubscriptionSchedule(context.Background(), db, s); err != nil {
		t.Fatalf("SyncSubscriptionSchedule override failed: %v", err)
	}
	eps, err := db.ListSubscriptionEpisodes(s.ID)
	if err != nil || len(eps) != 3 {
		t.Fatalf("expected 3 override episodes, got %d (err=%v)", len(eps), err)
	}
	hasMissing := false
	for _, ep := range eps {
		if ep.Status == "missing" {
			hasMissing = true
		}
	}
	if !hasMissing {
		t.Fatalf("expected at least one episode marked missing from override schedule, got %+v", eps)
	}
}

func TestRound17HgemeHealthNonBlockingAndTGRewind(t *testing.T) {
	// TGSearchProvider must rewind AfterISO by 10 minutes.
	var gotAfter string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAfter = r.URL.Query().Get("after")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode([]any{})
	}))
	defer srv.Close()

	db := openR17DB(t)
	_ = db.SaveSystemSettings(store.SystemSettings{TgBridgeURL: srv.URL, TgBridgeToken: "tok", HgemeScriptPath: filepath.Join(t.TempDir(), "nonexistent.py")})
	_, _ = db.UpsertTGSourceChannel(store.TGSourceChannel{ChatRef: "@ch1", Title: "ch1", Enabled: true})

	base := time.Date(2026, 5, 1, 12, 30, 0, 0, time.UTC)
	provider := NewTGSearchProvider(db)
	_, _ = provider.Search(context.Background(), SearchQuery{
		Keyword:  "测试",
		AfterISO: base.Format(time.RFC3339),
		Limit:    5,
	})
	want := base.Add(-10 * time.Minute).Format(time.RFC3339)
	if gotAfter != want {
		t.Fatalf("expected rewound after=%s, got %s", want, gotAfter)
	}

	// Verify HgemeProvider Health() does not block on execMu when held.
	p := NewHgemeProvider(db, nil)
	p.execMu.Lock()
	done := make(chan ProviderHealth, 1)
	go func() { done <- p.Health(context.Background()) }()
	select {
	case <-done:
	case <-time.After(300 * time.Millisecond):
		p.execMu.Unlock()
		t.Fatalf("Health() blocked while execMu was held")
	}
	p.execMu.Unlock()
}

func TestRound17UpgradePartialOrderAndComplementaryEpisodes(t *testing.T) {
	if !isStrictUpgrade(0, true, 1, true) {
		t.Fatalf("4K+zh should upgrade 1080p+zh")
	}
	if !isStrictUpgrade(1, true, 1, false) {
		t.Fatalf("1080p+zh should upgrade 1080p no-zh")
	}
	if isStrictUpgrade(2, true, 0, false) {
		t.Fatalf("720p+zh must NOT downgrade 4K no-zh")
	}
	if isStrictUpgrade(1, false, 1, true) {
		t.Fatalf("1080p no-zh must NOT downgrade 1080p+zh")
	}
	if episodesOverlap([]int{1, 2}, []int{3, 4}) {
		t.Fatalf("disjoint episodes must not overlap")
	}
	if !episodesOverlap([]int{1, 2}, []int{2, 3}) {
		t.Fatalf("overlapping episodes must return true")
	}
}

func TestRound17MirrorBothAsyncSavedAndOfflineHeal(t *testing.T) {
	db := openR17DB(t)
	_, _ = db.SaveStorage(store.Storage{ID: "gy_main", Name: "光鸭主", DriverType: "guangya", Enabled: true})
	_, _ = db.SaveStorage(store.Storage{ID: "gy_bak", Name: "光鸭备", DriverType: "guangya", Enabled: true})
	_, _ = db.SaveStorage(store.Storage{ID: "gy_ro", Name: "光鸭只读", DriverType: "guangya", Enabled: true})

	primaryDrv := &r17MockDriver{
		mockCloudDriver: mockCloudDriver{
			driverType: "guangya",
			caps:       storage.Capabilities{CanWrite: true, CanShare: true, CanOffline: true},
			shareItems: []storage.ShareEntry{{FileID: "f1", Name: "测试剧 S01E01 1080p 中字.mkv", SizeByte: 1000}},
		},
		completed: false,
	}
	backupDrv := &r17MockDriver{
		mockCloudDriver: mockCloudDriver{
			driverType: "guangya",
			caps:       storage.Capabilities{CanWrite: true, CanShare: true, CanOffline: true},
			shareItems: []storage.ShareEntry{{FileID: "f1", Name: "测试剧 S01E01 1080p 中字.mkv", SizeByte: 1000}},
		},
		completed: false,
	}
	roDrv := &r17MockDriver{
		mockCloudDriver: mockCloudDriver{
			driverType: "guangya",
			caps:       storage.Capabilities{CanWrite: false, CanShare: false, CanOffline: false},
		},
	}

	eng := NewEngine(db, nil, func(st store.Storage) (storage.Driver, error) {
		switch st.ID {
		case "gy_main":
			return primaryDrv, nil
		case "gy_bak":
			return backupDrv, nil
		default:
			return roDrv, nil
		}
	})

	// 1. match_source_drive must reject CanShare=false storage and empty dst path.
	roSub := store.Subscription{ID: "sub_ro", Title: "RO", PrimaryStorageID: "gy_ro", PrimaryDstPath: "/a", RoutingPolicy: "match_source_drive"}
	if _, _, _, err := eng.resolveTargetStorage(roSub, "share_guangya"); err == nil {
		t.Fatalf("expected error for CanShare=false storage")
	}
	emptyDstSub := store.Subscription{ID: "sub_ed", Title: "ED", PrimaryStorageID: "gy_main", PrimaryDstPath: "", RoutingPolicy: "match_source_drive"}
	if _, _, _, err := eng.resolveTargetStorage(emptyDstSub, "share_guangya"); err == nil {
		t.Fatalf("expected error for empty dst path")
	}

	// 2. mirror_both + async save (Completed=false) must mirror to backup AND mark episode 'saved' (not 'verified').
	subMirror, err := db.SaveSubscription(store.Subscription{
		ID:                 "sub_mir",
		Title:              "测试剧",
		SeasonNum:          1,
		PrimaryStorageID:   "gy_main",
		PrimaryDstPath:     "/主/测试剧",
		SecondaryStorageID: "gy_bak",
		SecondaryDstPath:   "/备/测试剧",
		RoutingPolicy:      "mirror_both",
		AutoMode:           "auto",
		MinQuality:         "1080p",
		Status:             "airing",
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = db.UpsertSubscriptionEpisode(store.SubscriptionEpisode{SubscriptionID: subMirror.ID, SeasonNum: 1, EpisodeNum: 1, Status: "missing"})
	err = eng.executeCandidate(context.Background(), subMirror, Candidate{
		ID: "c1", SubscriptionID: subMirror.ID, Origin: "tg", Kind: "share_guangya",
		Title: "测试剧 S01E01 1080p 中字", URL: "https://pan.example/s/abc",
		Episodes: []int{1}, ShareFileIDs: []string{"f1"}, QualityRank: 1, HasChineseSub: true,
	}, map[int]store.SubscriptionEpisode{})
	if err != nil {
		t.Fatalf("executeCandidate mirror_both failed: %v", err)
	}
	if primaryDrv.saveCalls != 1 || backupDrv.saveCalls != 1 {
		t.Fatalf("expected saveCalls primary=1 backup=1, got %d / %d", primaryDrv.saveCalls, backupDrv.saveCalls)
	}
	eps, _ := db.ListSubscriptionEpisodes(subMirror.ID)
	if len(eps) != 1 || eps[0].Status != "saved" {
		t.Fatalf("expected async incomplete share save to mark episode 'saved', got %+v", eps)
	}

	// 3. ApproveCandidate must be idempotent when already approved/executed.
	_ = db.UpsertSubscriptionEpisode(store.SubscriptionEpisode{SubscriptionID: subMirror.ID, SeasonNum: 1, EpisodeNum: 2, Status: "missing"})
	cand, _, err := eng.persistCandidate(Candidate{
		SubscriptionID: subMirror.ID, Fingerprint: "fp_idem", Origin: "tg", Kind: "share_guangya",
		Title: "测试剧 S01E02 1080p 中字", URL: "https://pan.example/s/e2",
		Episodes: []int{2}, ShareFileIDs: []string{"f1"}, QualityRank: 1, HasChineseSub: true,
	}, "pending_approval", "待审")
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.ApproveCandidate(context.Background(), cand.ID, "ok"); err != nil {
		t.Fatalf("first ApproveCandidate failed: %v", err)
	}
	// Second call must fail gracefully or skip without saving again.
	beforeCalls := primaryDrv.saveCalls
	_ = eng.ApproveCandidate(context.Background(), cand.ID, "dup")
	if primaryDrv.saveCalls != beforeCalls {
		t.Fatalf("duplicate ApproveCandidate must not re-execute SaveShare")
	}

	// 4. Stale (>48h) running offline job must auto-heal to failed and reset episode back to missing.
	_ = db.UpsertSubscriptionEpisode(store.SubscriptionEpisode{SubscriptionID: subMirror.ID, SeasonNum: 1, EpisodeNum: 3, Status: "offline_pending"})
	job, err := db.CreateOfflineJob(store.SubscriptionOfflineJob{
		SubscriptionID: subMirror.ID, CandidateID: "c_stale", StorageID: "gy_main", Provider: "guangya",
		RemoteTaskID: "rt_stale", MagnetURL: "magnet:?xt=urn:btih:1234567890abcdef1234567890abcdef12345678",
		TargetDir: "/主/测试剧", Episodes: []int{3}, Status: "running", Progress: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	oldTS := time.Now().UTC().Add(-50 * time.Hour).Format(time.RFC3339)
	if _, err := db.SQL().Exec(`UPDATE subscription_offline_jobs SET created_at=?, updated_at=? WHERE id=?`, oldTS, oldTS, job.ID); err != nil {
		t.Fatal(err)
	}
	eng.PollOfflineJobs(context.Background())
	jobs, _ := db.ListOfflineJobsBySubscription(subMirror.ID, 10)
	if len(jobs) == 0 || jobs[0].Status != "failed" {
		t.Fatalf("expected stale offline job healed to failed, got %+v", jobs)
	}

	// 5. Show with 0 missing episodes and ShowEnded=true transitions status to completed.
	subEnd, _ := db.SaveSubscription(store.Subscription{
		ID:                   "sub_end",
		Title:                "完结测试",
		SeasonNum:            1,
		PrimaryStorageID:     "gy_main",
		PrimaryDstPath:       "/完结",
		Status:               "airing",
		ScheduleOverrideJSON: `{"show_ended":true}`,
	})
	_ = db.MarkEpisodeVerified(subEnd.ID, 1, 1, "gy_main", "/完结/S01E01.mkv", "f1", 100, 1, true, "test")
	if _, err := eng.CheckOne(context.Background(), subEnd.ID, "manual"); err != nil {
		t.Fatalf("CheckOne ended failed: %v", err)
	}
	reloaded, _ := db.GetSubscription(subEnd.ID)
	if reloaded.Status != "completed" {
		t.Fatalf("expected completed status, got %s", reloaded.Status)
	}

	// 6. IngestTGMessage injects matching candidate directly into queue.
	eng.SetProviders(&staticSearchProvider{name: "noop"})
	matched, err := eng.IngestTGMessage(context.Background(), "@ch1", "m1", "测试剧 S01E04 1080p 中字 https://www.123pan.com/s/test-e4")
	if err != nil {
		t.Fatalf("IngestTGMessage error: %v", err)
	}
	if len(matched) == 0 || !strings.Contains(strings.Join(matched, ","), subMirror.ID) {
		t.Fatalf("expected IngestTGMessage to match %s, got %v", subMirror.ID, matched)
	}
	// Let the background CheckOne goroutine finish before db.Close().
	time.Sleep(120 * time.Millisecond)
}
