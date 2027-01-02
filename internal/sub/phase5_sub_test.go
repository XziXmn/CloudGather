package sub

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestPhase5EnqueueUpgradeCleanups_DriftedOldFileNotQueued(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "p5sub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	root := t.TempDir()
	st, _ := db.SaveStorage(store.Storage{Name: "L", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: root}})
	oldFile := filepath.Join(root, "Show.S01E01.720p.mkv")
	newFile := filepath.Join(root, "Show.S01E01.2160p.mkv")
	_ = os.WriteFile(oldFile, []byte("old-10byte"), 0o644)
	_ = os.WriteFile(newFile, []byte("new-20bytes-content!"), 0o644)

	subObj, _ := db.SaveSubscription(store.Subscription{
		Title: "Show", MediaType: "tv", SeasonNum: 1,
		PrimaryStorageID: st.ID, PrimaryDstPath: "/", AllowUpgrade: true,
	})
	eng := NewEngine(db, nil, nil)

	// Record historical size=10, then replace file with different size=25 (drifted/reused).
	_ = os.WriteFile(oldFile, []byte("replaced-with-25-bytes-!!"), 0o644)
	prevEps := map[int]store.SubscriptionEpisode{
		1: {
			SubscriptionID: subObj.ID, SeasonNum: 1, EpisodeNum: 1, Status: "verified",
			TargetStorageID: st.ID, LandedPath: "/Show.S01E01.720p.mkv", LandedFileID: "fid-old", LandedSize: 10,
		},
	}
	eng.enqueueUpgradeCleanups(context.Background(), subObj, "/", st.ID, prevEps, map[int]bool{1: true}, []upgradeCleanupCandidate{
		{ep: 1, path: "/Show.S01E01.2160p.mkv", fid: "fid-new", size: 20, prev: prevEps[1], hasPrv: true},
	}, "upgrade test")

	q, _ := db.ListCleanupQueue()
	if len(q) != 0 {
		t.Fatalf("drifted old file MUST NOT be queued for deletion, got %+v", q)
	}
}

func TestPhase5MarkEpisodeVerified_NewPathZeroSizeClearsOldSize(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "p5sz.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	st, _ := db.SaveStorage(store.Storage{Name: "C", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: t.TempDir()}})
	subObj, _ := db.SaveSubscription(store.Subscription{Title: "S", MediaType: "tv", SeasonNum: 1, PrimaryStorageID: st.ID, PrimaryDstPath: "/", AllowUpgrade: true})
	_ = db.MarkEpisodeVerifiedWithPriority(subObj.ID, 1, 1, st.ID, "/old.mkv", "f1", 12345, 2, false, 10, "share")
	_ = db.MarkEpisodeVerifiedWithPriority(subObj.ID, 1, 1, st.ID, "/new.mkv", "f2", 0, 0, true, 50, "share")
	eps, _ := db.ListSubscriptionEpisodes(subObj.ID)
	if len(eps) != 1 || eps[0].LandedPath != "/new.mkv" || eps[0].LandedSize != 0 {
		t.Fatalf("switching to new landed_path with size 0 must clear old landed_size, got %+v", eps)
	}
}

func TestPhase5ComputeMissing_LiveTMDBWithoutOverrideNotAllMissing(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "p5sched.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	sys, _ := db.GetSystemSettings()
	sys.TmdbAPIKey = "demo-key"
	_ = db.SaveSystemSettings(sys)

	eng := NewEngine(db, nil, nil)
	s := store.Subscription{
		Title: "LiveShow", MediaType: "tv", Year: 2024, SeasonNum: 1,
		TMDBID: 12345, StartEpisode: 1, TotalEpisode: 10, ManualTotalEpisode: false,
	}
	_, _, missing, _ := eng.computeLackAndPriority(s, map[int]store.SubscriptionEpisode{}, time.Now(), ScheduleOverride{})
	if len(missing) != 0 {
		t.Fatalf("live TMDB airing series without schedule override must not mark all episodes missing, got %v", missing)
	}
}

func TestPhase5MatchSeriesIdentityAndSubdirs(t *testing.T) {
	s := store.Subscription{Title: "Planet Earth", MediaType: "tv", Year: 2020, SeasonNum: 1}
	if matchSeriesIdentity(s, "/tv/Planet Earth", "/tv/Planet Earth/Breaking.Bad.S01.1080p.WEB-DL/01.mkv", "01.mkv", true) {
		t.Fatal("dedicated dir must reject foreign series subdir containing quality tags")
	}
	if !matchSeriesIdentity(s, "/tv/Planet Earth (2020)/Season 01", "/tv/Planet Earth (2020)/Season 01/01.mkv", "01.mkv", true) {
		t.Fatal("season subdir under dedicated series dir must match")
	}
	if !matchSeriesIdentityWithMode(s, "/", "/群主分享/Planet.Earth.S01E01.mkv", "Planet.Earth.S01E01.mkv", false, true) {
		t.Fatal("share pack wrapper dir above matched title must match")
	}
	if matchSeriesIdentityWithMode(s, "/", "/群主分享/Planet Earth/ForeignShow/01.mkv", "01.mkv", false, true) {
		t.Fatal("share pack foreign subdir below matched title must be rejected")
	}

	movie := store.Subscription{Title: "沙丘", MediaType: "movie", Year: 2021}
	if !matchSeriesIdentity(movie, "/movies", "/2024收藏/沙丘/BDMV/STREAM/00001.m2ts", "00001.m2ts", false) {
		t.Fatal("movie BDMV under archive year dir must match")
	}
	if !matchTitleBoundary("风", "风") {
		t.Fatal("single-char title exact match must succeed")
	}
	if matchTitleBoundary("风云", "风") {
		t.Fatal("single-char title substring match must fail")
	}
}

type p5SharePackDrv struct {
	storage.Driver
	entries []storage.ShareEntry
	saved   atomic.Int32
}

func (d *p5SharePackDrv) Type() string { return "p5sharepack" }
func (d *p5SharePackDrv) ParseShareURL(raw, pass string) (storage.ShareRef, error) {
	return storage.ShareRef{ShareID: "s1"}, nil
}
func (d *p5SharePackDrv) ListShare(context.Context, storage.ShareRef, storage.ShareListOptions) (storage.ShareListResult, error) {
	return storage.ShareListResult{Entries: d.entries}, nil
}
func (d *p5SharePackDrv) SaveShare(context.Context, storage.ShareRef, []string, string) (storage.ShareSaveResult, error) {
	d.saved.Add(1)
	return storage.ShareSaveResult{SavedCount: 1, Completed: true}, nil
}

func TestPhase5ExecuteCandidate_PackWithoutExplicitEpsAllOwnedNoSave(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "p5pack.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	drv := &p5SharePackDrv{
		entries: []storage.ShareEntry{
			{FileID: "e1", Name: "DemoShow.S01E01.1080p.mkv", RelPath: "/DemoShow.S01E01.1080p.mkv", SizeByte: 100},
			{FileID: "e2", Name: "DemoShow.S01E02.1080p.mkv", RelPath: "/DemoShow.S01E02.1080p.mkv", SizeByte: 100},
		},
	}
	storage.RegisterDriverFactory("p5sharepack", 260, storage.DriverDescriptor{}, func(storage.DriverConfig) (storage.Driver, error) { return drv, nil }, nil)
	st, _ := db.SaveStorage(store.Storage{Name: "sh", DriverType: "p5sharepack", Enabled: true})
	subObj, _ := db.SaveSubscription(store.Subscription{Title: "DemoShow", MediaType: "tv", SeasonNum: 1, PrimaryStorageID: st.ID, PrimaryDstPath: "/"})
	_ = db.MarkEpisodeVerifiedWithPriority(subObj.ID, 1, 1, st.ID, "/DemoShow.S01E01.1080p.mkv", "e1", 100, 1, true, 80, "share")
	_ = db.MarkEpisodeVerifiedWithPriority(subObj.ID, 1, 2, st.ID, "/DemoShow.S01E02.1080p.mkv", "e2", 100, 1, true, 80, "share")
	eps, _ := db.ListSubscriptionEpisodes(subObj.ID)
	epMap := map[int]store.SubscriptionEpisode{1: eps[0], 2: eps[1]}

	eng := NewEngine(db, nil, nil)
	err = eng.executeCandidate(context.Background(), subObj, Candidate{
		Title: "DemoShow 全集", Kind: "share_123", URL: "https://example.com/s/1", QualityRank: 1, HasChineseSub: true,
	}, epMap)
	if err == nil || drv.saved.Load() != 0 {
		t.Fatalf("expected save refused when all parsed pack eps owned, err=%v saved=%d", err, drv.saved.Load())
	}
}

type p5ReconcileDrv struct {
	storage.Driver
	items []storage.Entry
}

func (d *p5ReconcileDrv) List(context.Context, string) ([]storage.Entry, error) { return d.items, nil }
func (d *p5ReconcileDrv) Stat(_ context.Context, p string) (storage.Entry, error) {
	for _, it := range d.items {
		if it.Path == p {
			return it, nil
		}
	}
	return storage.Entry{}, os.ErrNotExist
}

func TestPhase5ReconcileDisk_SeasonZeroAndMissingStrikes(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "p5rec.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	drv := &p5ReconcileDrv{items: []storage.Entry{}}
	storage.RegisterDriverFactory("p5rec", 261, storage.DriverDescriptor{}, func(storage.DriverConfig) (storage.Driver, error) { return drv, nil }, nil)
	st, _ := db.SaveStorage(store.Storage{Name: "r", DriverType: "p5rec", Enabled: true})
	subObj, _ := db.SaveSubscription(store.Subscription{Title: "MyShow", MediaType: "tv", SeasonNum: 1, PrimaryStorageID: st.ID, PrimaryDstPath: "/"})
	_ = db.MarkEpisodeVerifiedWithPriority(subObj.ID, 0, 1, st.ID, "/MyShow.S01E01.mkv", "f1", 100, 1, true, 50, "share")
	_ = db.MarkEpisodeVerifiedWithPriority(subObj.ID, 1, 2, st.ID, "/MyShow.S01E02.mkv", "f2", 100, 1, true, 50, "share")

	eng := NewEngine(db, nil, nil)
	// Round 1: whole directory suddenly empty (>1 verified eps) -> strike 1/2, stay verified
	_, epMap1, _ := eng.reconcileDisk(context.Background(), subObj)
	if epMap1[1].Status != "verified" || epMap1[1].MissingStrikes != 1 {
		t.Fatalf("expected strike=1 keep verified on round 1, got %+v", epMap1[1])
	}
	// Round 2: still empty -> strike 2/2, both (including season_num=0!) roll back to missing
	_, epMap2, _ := eng.reconcileDisk(context.Background(), subObj)
	if epMap2[1].Status != "missing" || epMap2[2].Status != "missing" {
		t.Fatalf("expected rollback to missing on strike 2 (including season 0), got ep1=%+v ep2=%+v", epMap2[1], epMap2[2])
	}
}

func TestPhase5TGPublicPoll_MidPageFailureDoesNotAdvanceWatermark(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "p5tg.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		before := r.URL.Query().Get("before")
		if before == "" {
			_, _ = w.Write([]byte(`<div class="tgme_widget_message" data-post="chan/10"><div class="tgme_widget_message_text">Show.S01E10 https://www.123pan.com/s/aaa</div></div><div class="tgme_widget_message" data-post="chan/9"><div class="tgme_widget_message_text">Show.S01E09</div></div><a class="tme_messages_more" data-before="9" href="/s/chan?before=9">more</a>`))
			return
		}
		http.Error(w, "boom", http.StatusBadGateway)
	}))
	defer srv.Close()

	ch, _ := db.UpsertTGSourceChannel(store.TGSourceChannel{ChatRef: "@chan", Title: "chan", Enabled: true, LastCursorISO: "msg:5"})
	_ = db.SavePlugin("ext_src_tg", true, map[string]any{"base_url": srv.URL, "timeout_sec": 5})

	_, _, _ = PollPublicChannels(context.Background(), db, func(context.Context, string, string, string) error { return nil })
	chs, _ := db.ListTGSourceChannels(false)
	for _, it := range chs {
		if it.ID == ch.ID && it.LastCursorISO != "msg:5" {
			t.Fatalf("mid-page failure must NOT advance watermark beyond msg:5, got %s", it.LastCursorISO)
		}
	}
}

func TestPhase5Types_SeasonCoversAndReEpUpdateToAndZhCase(t *testing.T) {
	if !DetectChineseSub("Movie.1080p.CHS.AAC.mkv") {
		t.Fatal("expected CHS matched")
	}
	if !reZhCNKeywords.MatchString("Movie.中日ass.mkv") {
		t.Fatal("expected case-insensitive reZhCNKeywords match")
	}
	if ok, has := SeasonCovers("S01-S03.S01.1080p", 2); !has || ok {
		t.Fatalf("explicit single season S01 must beat range endpoint S01-S03 for wantSeason=2, got ok=%v has=%v", ok, has)
	}
	if ok, has := SeasonCovers("Show (1-6) 4K", 3); has || ok {
		t.Fatalf("'(1-6) 4K' must not be parsed as season range, got ok=%v has=%v", ok, has)
	}
	if eps := ExtractEpisodes("更至 10.5GB"); len(eps) != 0 {
		t.Fatalf("decimal file size must not expand as episodes, got %v", eps)
	}
	if eps := ExtractEpisodes("全 1280x720"); len(eps) != 0 {
		t.Fatalf("resolution WxH must not expand as episodes, got %v", eps)
	}
	if conf := ComputeConfidence(store.Subscription{Title: "Sample", MediaType: "adult"}, []int{1}, Candidate{Title: "Sample2", Kind: "magnet", Episodes: []int{1}}); conf >= 0.8 {
		t.Fatalf("adult single-video must use boundary matching like movie, got conf=%.2f", conf)
	}
	_ = errors.New("")
	_ = strings.TrimSpace("")
}

func TestPhase5SolveCloudflareBlocksLoopbackAndPrivateAndDNSFail(t *testing.T) {
	if allowLoopbackCFTargetForTest.Load() {
		t.Fatal("allowLoopbackCFTargetForTest must default to false")
	}
	for _, target := range []string{"http://127.0.0.1:8080/", "http://10.0.0.1/", "http://169.254.169.254/latest/meta-data/"} {
		if _, err := SolveCloudflare(context.Background(), "http://127.0.0.1:8191/v1", target, 2*time.Second); err == nil {
			t.Fatalf("expected SolveCloudflare to block %s", target)
		}
	}
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := SolveCloudflare(cancelCtx, "http://127.0.0.1:8191/v1", "https://example.com/", 2*time.Second); err == nil || !strings.Contains(err.Error(), "解析失败") {
		t.Fatalf("expected SolveCloudflare DNS fail-closed error, got %v", err)
	}
}
