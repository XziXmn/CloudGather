package sub

import (
	"context"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

type n2MockDriver struct {
	mockCloudDriver
	itemsByDir map[string][]storage.Entry
	onSave     func()
}

func (m *n2MockDriver) SaveShare(ctx context.Context, ref storage.ShareRef, fileIDs []string, dstDir string) (storage.ShareSaveResult, error) {
	res, err := m.mockCloudDriver.SaveShare(ctx, ref, fileIDs, dstDir)
	if err == nil && m.onSave != nil {
		m.onSave()
	}
	return res, err
}

func (m *n2MockDriver) List(_ context.Context, p string) ([]storage.Entry, error) {
	if m.itemsByDir != nil {
		return m.itemsByDir[p], nil
	}
	return m.diskItems, nil
}

func (m *n2MockDriver) CreateOfflineTask(_ context.Context, req storage.OfflineCreateRequest) (storage.OfflineTask, error) {
	return storage.OfflineTask{TaskID: "retry_" + ShortHash8(req.URL), Status: "running", Progress: 1}, nil
}

func TestMultiEpisodePackUpgradeDoesNotDeleteSharedFile(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "n2.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	st, _ := db.SaveStorage(store.Storage{ID: "gy1", Name: "GY", DriverType: "guangya", Enabled: true, Config: store.StorageConfig{RootPath: "/"}})
	drv := &n2MockDriver{
		mockCloudDriver: mockCloudDriver{
			driverType: "guangya",
			caps:       storage.Capabilities{CanWrite: true, CanShare: true, CanOffline: true},
			diskItems: []storage.Entry{
				{Name: "Show.S01E01E02.1080p.mkv", Path: "/tv/Show.S01E01E02.1080p.mkv", FileID: "f_pack", SizeByte: 1000},
				{Name: "Show.S01E01.2160p.mkv", Path: "/tv/Show.S01E01.2160p.mkv", FileID: "f_ep1_4k", SizeByte: 3000},
			},
			shareItems: []storage.ShareEntry{
				{FileID: "sf1", Name: "Show.S01E01.2160p.mkv", SizeByte: 3000},
			},
		},
	}
	eng := NewEngine(db, nil, func(store.Storage) (storage.Driver, error) { return drv, nil })
	subObj, _ := db.SaveSubscription(store.Subscription{
		Title: "Show", MediaType: "tv", SeasonNum: 1,
		PrimaryStorageID: st.ID, PrimaryDstPath: "/tv", AllowUpgrade: true,
	})
	_ = db.MarkEpisodeVerifiedWithPriority(subObj.ID, 1, 1, st.ID, "/tv/Show.S01E01E02.1080p.mkv", "f_pack", 1000, 1, false, 30, "reconcile")
	_ = db.MarkEpisodeVerifiedWithPriority(subObj.ID, 1, 2, st.ID, "/tv/Show.S01E01E02.1080p.mkv", "f_pack", 1000, 1, false, 30, "reconcile")
	prevEps := map[int]store.SubscriptionEpisode{
		1: {EpisodeNum: 1, Status: "verified", TargetStorageID: st.ID, LandedPath: "/tv/Show.S01E01E02.1080p.mkv", QualityRank: 1, Priority: 30},
		2: {EpisodeNum: 2, Status: "verified", TargetStorageID: st.ID, LandedPath: "/tv/Show.S01E01E02.1080p.mkv", QualityRank: 1, Priority: 30},
	}

	if err := eng.executeCandidate(context.Background(), subObj, Candidate{
		Kind: "share_guangya", Title: "Show.S01E01.2160p.mkv",
		URL: "https://www.guangyapan.com/s/packupg", Episodes: []int{1}, QualityRank: 0,
	}, prevEps); err != nil {
		t.Fatal(err)
	}
	q, _ := db.ListCleanupQueue()
	if len(q) != 0 {
		t.Fatalf("shared multi-episode old file must NOT enter deletion_queue when only EP01 upgraded, got %+v", q)
	}
}

func TestCrossStorageUpgradeQueuesOldSamePath(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "n2_cross.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	st1, _ := db.SaveStorage(store.Storage{ID: "gy_old", Name: "GY1", DriverType: "guangya", Enabled: true, Config: store.StorageConfig{RootPath: "/"}})
	st2, _ := db.SaveStorage(store.Storage{ID: "gy_new", Name: "GY2", DriverType: "guangya", Enabled: true, Config: store.StorageConfig{RootPath: "/"}})
	drv1 := &n2MockDriver{
		mockCloudDriver: mockCloudDriver{
			driverType: "guangya",
			caps:       storage.Capabilities{CanWrite: true, CanShare: true},
			diskItems:  []storage.Entry{{Name: "Show.S01E01.mkv", Path: "/tv/Show.S01E01.mkv", FileID: "old_1", SizeByte: 100}},
		},
	}
	drv2 := &n2MockDriver{
		mockCloudDriver: mockCloudDriver{
			driverType: "guangya",
			caps:       storage.Capabilities{CanWrite: true, CanShare: true},
			shareItems: []storage.ShareEntry{{FileID: "sf_new", Name: "Show.S01E01.mkv", SizeByte: 5000}},
		},
	}
	drv2.onSave = func() {
		drv2.diskItems = []storage.Entry{{Name: "Show.S01E01.mkv", Path: "/tv/Show.S01E01.mkv", FileID: "new_2", SizeByte: 5000}}
	}
	eng := NewEngine(db, nil, func(st store.Storage) (storage.Driver, error) {
		if st.ID == st1.ID {
			return drv1, nil
		}
		return drv2, nil
	})
	subObj, _ := db.SaveSubscription(store.Subscription{
		Title: "Show", MediaType: "tv", SeasonNum: 1,
		PrimaryStorageID: st2.ID, PrimaryDstPath: "/tv", AllowUpgrade: true,
	})
	_ = db.MarkEpisodeVerifiedWithPriority(subObj.ID, 1, 1, st1.ID, "/tv/Show.S01E01.mkv", "old_1", 100, 2, false, 20, "reconcile")
	prevEps := map[int]store.SubscriptionEpisode{
		1: {EpisodeNum: 1, Status: "verified", TargetStorageID: st1.ID, LandedPath: "/tv/Show.S01E01.mkv", QualityRank: 2, Priority: 20},
	}
	if err := eng.executeCandidate(context.Background(), subObj, Candidate{
		Kind: "share_guangya", Title: "Show S01E01 2160p 中字",
		URL: "https://www.guangyapan.com/s/cross", Episodes: []int{1}, QualityRank: 0, HasChineseSub: true,
	}, prevEps); err != nil {
		t.Fatal(err)
	}
	q, _ := db.ListCleanupQueue()
	if len(q) != 1 || !strings.HasPrefix(q[0].File, st1.ID+":") || !strings.HasPrefix(q[0].TargetRef, st2.ID+":") {
		t.Fatalf("expected cross-storage same-path old file queued from %s -> %s, got %+v", st1.ID, st2.ID, q)
	}
}

func TestOfflineCompletedWithoutLandedFileGraceAndTimeout(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "n2_off.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	st, _ := db.SaveStorage(store.Storage{ID: "gy1", Name: "GY", DriverType: "guangya", Enabled: true, Config: store.StorageConfig{RootPath: "/"}})
	drv := &n2MockDriver{
		mockCloudDriver: mockCloudDriver{
			driverType: "guangya",
			caps:       storage.Capabilities{CanWrite: true, CanOffline: true},
			diskItems:  nil, // no video landed yet
			offlineTk:  storage.OfflineTask{TaskID: "off_empty", Status: "completed", Progress: 100},
		},
	}
	eng := NewEngine(db, nil, func(store.Storage) (storage.Driver, error) { return drv, nil })
	subObj, _ := db.SaveSubscription(store.Subscription{Title: "EmptyOff", MediaType: "tv", SeasonNum: 1, PrimaryStorageID: st.ID, PrimaryDstPath: "/tv"})
	_ = db.UpsertSubscriptionEpisode(store.SubscriptionEpisode{SubscriptionID: subObj.ID, SeasonNum: 1, EpisodeNum: 1, Status: "offline_pending"})
	job, _ := db.CreateOfflineJob(store.SubscriptionOfflineJob{
		SubscriptionID: subObj.ID, StorageID: st.ID, Provider: "guangya", RemoteTaskID: "off_empty",
		MagnetURL: "magnet:?xt=urn:btih:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", TargetDir: "/tv", Episodes: []int{1}, Status: "running",
	})

	// 1st poll: enters grace period, stays running, episode NOT verified.
	eng.PollOfflineJobs(context.Background())
	got1, _ := db.GetOfflineJob(job.ID)
	if got1.Status != "running" || !strings.HasPrefix(got1.LastError, "等待目录对账|") {
		t.Fatalf("expected running grace marker, got %+v", got1)
	}
	eps1, _ := db.ListSubscriptionEpisodes(subObj.ID)
	if len(eps1) == 0 || eps1[0].Status == "verified" {
		t.Fatalf("must NOT mark unlanded episode verified: %+v", eps1)
	}

	// Simulate >10m elapsed grace period -> marks failed and reverts episode to missing.
	oldTS := time.Now().UTC().Add(-15 * time.Minute).Format(time.RFC3339)
	_ = db.UpdateOfflineJob(job.ID, "running", 99, "等待目录对账|"+oldTS)
	eng.PollOfflineJobs(context.Background())
	got2, _ := db.GetOfflineJob(job.ID)
	if got2.Status != "failed" {
		t.Fatalf("expected job failed after 10m grace timeout, got %+v", got2)
	}
	eps2, _ := db.ListSubscriptionEpisodes(subObj.ID)
	if eps2[0].Status != "missing" {
		t.Fatalf("expected episode reverted to missing, got %+v", eps2)
	}
}

func TestBestVersionFullAndMissingRowsDoNotPrematurelyComplete(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "n2_bvf.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	st, _ := db.SaveStorage(store.Storage{ID: "gy1", Name: "GY", DriverType: "guangya", Enabled: true, Config: store.StorageConfig{RootPath: "/"}})
	eng := NewEngine(db, nil, func(store.Storage) (storage.Driver, error) {
		return &n2MockDriver{mockCloudDriver: mockCloudDriver{driverType: "guangya", caps: storage.Capabilities{CanWrite: true, CanShare: true}}}, nil
	})
	subObj, _ := db.SaveSubscription(store.Subscription{
		Title: "PackShow", MediaType: "tv", SeasonNum: 1, StartEpisode: 1, TotalEpisode: 12,
		PrimaryStorageID: st.ID, PrimaryDstPath: "/tv", AllowUpgrade: true, BestVersionFull: false, CurrentPriority: 100, SearchIntervalHours: 6,
	})
	// Only EP01 exists as verified prio=100; EP02..EP12 rows not created yet.
	_ = db.MarkEpisodeVerifiedWithPriority(subObj.ID, 1, 1, st.ID, "/tv/S01E01.mkv", "f1", 100, 0, true, 100, "test")
	epMap := map[int]store.SubscriptionEpisode{1: {EpisodeNum: 1, Status: "verified", Priority: 100}}
	lack, curPrio, _, _ := eng.computeLackAndPriority(subObj, epMap, time.Now().UTC(), ScheduleOverride{})
	if lack != 11 || curPrio != 0 {
		t.Fatalf("expected lack=11 curPrio=0 for missing EP02..EP12 rows, got lack=%d curPrio=%d", lack, curPrio)
	}
	ws, _, _, _ := ComputeNextCheck(subObj, []store.SubscriptionEpisode{{EpisodeNum: 1, Status: "verified"}}, time.Now().UTC(), true)
	if ws == "COMPLETED" {
		t.Fatalf("must NOT complete when only 1/12 episodes exist")
	}
}

func TestSpecialSeasonS00MultiEpRegexAndCustomWords(t *testing.T) {
	// 1. S00 / Specials distinguished from unspecified season
	if sh, ok := ExtractSeasonHintExplicit("Show.S00E01.1080p.mkv"); !ok || sh != 0 {
		t.Fatalf("expected S00 -> (0, true), got (%d, %v)", sh, ok)
	}
	if sh, ok := ExtractSeasonHintExplicit("/tv/Specials/E01.mkv"); !ok || sh != 0 {
		t.Fatalf("expected Specials -> (0, true), got (%d, %v)", sh, ok)
	}
	if _, ok := ExtractSeasonHintExplicit("Show.E01.1080p.mkv"); ok {
		t.Fatal("expected unspecified season -> ok=false")
	}
	if conf := ComputeConfidence(store.Subscription{Title: "Show", SeasonNum: 1}, []int{1}, Candidate{Title: "Show S00E01", SeasonHint: 0, HasSeasonHint: true, Episodes: []int{1}}); conf >= 0.45 {
		t.Fatalf("expected S00 rejected for S01 subscription, got conf=%v", conf)
	}

	// 2. Multi-episode range regexes
	if got := ExtractEpisodes("Show.S01E01-E03.1080p.mkv"); !reflect.DeepEqual(got, []int{1, 2, 3}) {
		t.Fatalf("S01E01-E03 got %v", got)
	}
	if got := ExtractEpisodes("Show.EP01-EP03.mkv"); !reflect.DeepEqual(got, []int{1, 2, 3}) {
		t.Fatalf("EP01-EP03 got %v", got)
	}
	if got := ExtractEpisodes("更新至第12集"); !reflect.DeepEqual(got, []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}) {
		t.Fatalf("更新至第12集 got %v", got)
	}

	// 3. CustomWords EP offset flows through extractEntryEpisodes
	s := store.Subscription{Title: "Anime", MediaType: "tv", SeasonNum: 2, CustomWords: ".* <> EP-12"}
	if got := extractEntryEpisodes(s, "Anime.EP13.1080p.mkv"); !reflect.DeepEqual(got, []int{1}) {
		t.Fatalf("expected CustomWords EP13-12 -> [1], got %v", got)
	}
}

func TestRetryOfflineJobLockedAndMirrorBothFailureIsolation(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "n2_retry.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	st, _ := db.SaveStorage(store.Storage{ID: "gy1", Name: "GY", DriverType: "guangya", Enabled: true, Config: store.StorageConfig{RootPath: "/"}})
	drv := &n2MockDriver{
		mockCloudDriver: mockCloudDriver{
			driverType: "guangya",
			caps:       storage.Capabilities{CanWrite: true, CanOffline: true},
			offlineTk:  storage.OfflineTask{TaskID: "off_fail_sib", Status: "failed", ErrorMsg: "disk full"},
		},
	}
	eng := NewEngine(db, nil, func(store.Storage) (storage.Driver, error) { return drv, nil })
	subObj, _ := db.SaveSubscription(store.Subscription{Title: "MirrorShow", MediaType: "tv", SeasonNum: 1, PrimaryStorageID: st.ID, PrimaryDstPath: "/tv"})
	cand, _, _ := db.UpsertSubscriptionCandidate(store.SubscriptionCandidate{
		SubscriptionID: subObj.ID, Fingerprint: "mag:mirror1", Origin: "tg", Kind: "magnet",
		Title: "MirrorShow S01E01", URL: "magnet:?xt=urn:btih:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Episodes: []int{1}, Status: "executed",
	})
	_ = db.MarkEpisodeVerifiedWithPriority(subObj.ID, 1, 1, st.ID, "/tv/S01E01.mkv", "f1", 1000, 1, true, 50, "offline")
	// Primary succeeded job (archived) + secondary failed job sharing same CandidateID.
	_, _ = db.CreateOfflineJob(store.SubscriptionOfflineJob{
		SubscriptionID: subObj.ID, CandidateID: cand.ID, StorageID: st.ID, Provider: "guangya",
		RemoteTaskID: "off_ok_sib", MagnetURL: cand.URL, TargetDir: "/tv", Episodes: []int{1}, Status: "archived",
	})
	jFail, _ := db.CreateOfflineJob(store.SubscriptionOfflineJob{
		SubscriptionID: subObj.ID, CandidateID: cand.ID, StorageID: st.ID, Provider: "guangya",
		RemoteTaskID: "off_fail_sib", MagnetURL: cand.URL, TargetDir: "/tv", Episodes: []int{1}, Status: "running",
	})

	// Polling failing sibling must NOT downgrade candidate or revert verified EP01.
	eng.PollOfflineJobs(context.Background())
	gotCand, _ := db.GetSubscriptionCandidate(cand.ID)
	if gotCand.Status != "executed" {
		t.Fatalf("expected mirror sibling failure NOT to overwrite executed candidate, got %s", gotCand.Status)
	}
	eps, _ := db.ListSubscriptionEpisodes(subObj.ID)
	if eps[0].Status != "verified" {
		t.Fatalf("expected verified EP01 NOT reverted by sibling failure, got %s", eps[0].Status)
	}

	// RetryOfflineJob rejects non-failed job, accepts failed job.
	jRun, _ := db.CreateOfflineJob(store.SubscriptionOfflineJob{
		SubscriptionID: subObj.ID, StorageID: st.ID, Provider: "guangya",
		RemoteTaskID: "r_run", MagnetURL: cand.URL, TargetDir: "/tv", Episodes: []int{2}, Status: "running",
	})
	if _, err := eng.RetryOfflineJob(context.Background(), jRun.ID); err == nil {
		t.Fatal("expected RetryOfflineJob to reject non-failed job")
	}
	if _, err := eng.RetryOfflineJob(context.Background(), jFail.ID); err != nil {
		t.Fatalf("expected RetryOfflineJob to accept failed job, got %v", err)
	}
}
