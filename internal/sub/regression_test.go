package sub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/engine"
	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

// --- merged from round10_pool_and_sub_test.go ---

func TestRound10SharedTransportAndParserFixes(t *testing.T) {
	// 1. Same proxy URL must reuse the exact same *http.Transport instance with H2 and >=16 idle conns per host.
	tr1, err := getSharedSiteTransport("")
	if err != nil {
		t.Fatal(err)
	}
	tr2, err := getSharedSiteTransport("")
	if err != nil {
		t.Fatal(err)
	}
	if tr1 != tr2 {
		t.Fatalf("expected shared transport reuse for direct mode")
	}
	if !tr1.ForceAttemptHTTP2 || tr1.MaxIdleConnsPerHost < 16 {
		t.Fatalf("unexpected transport config: h2=%v idlePerHost=%d", tr1.ForceAttemptHTTP2, tr1.MaxIdleConnsPerHost)
	}

	// 2. extractPassCodeNear with endIdx=0 parses passCode from title/text.
	if got := extractPassCodeNear("https://www.123pan.com/s/abc", "资源标题 提取码: xy12", 0, 0); got != "xy12" {
		t.Fatalf("expected passCode=xy12, got %q", got)
	}

	// 3. DTS2.0 must NOT be misparsed as Season 2.
	if sh, ok := ExtractSeasonHintExplicit("Show.2024.E05.1080p.DTS2.0.mkv"); ok {
		t.Fatalf("DTS2.0 must not trigger season hint, got S%d", sh)
	}

	// 4. CanonicalResourceKey strips .html on share_123.
	k1 := CanonicalResourceKey(Candidate{Kind: "share_123", URL: "https://www.123pan.com/s/AbCdEf.html"})
	k2 := CanonicalResourceKey(Candidate{Kind: "share_123", URL: "https://www.123pan.com/s/AbCdEf"})
	if k1 != k2 || k1 != "share_123|AbCdEf" {
		t.Fatalf("expected identical canonical keys share_123|AbCdEf, got %q vs %q", k1, k2)
	}

	// 5. extractSiteCandidatesFromText ignores distant sidebar season/zh noise.
	rawText := "https://www.123pan.com/s/CleanLink123 " +
		string(make([]byte, 260)) + " 热门推荐：别的剧 第二季 中字 4K"
	cands := extractSiteCandidatesFromText("s1", "seedhub", "ref1", "测试剧 EP01", rawText, nil)
	if len(cands) != 1 {
		t.Fatalf("expected 1 candidate, got %d", len(cands))
	}
	if cands[0].HasSeasonHint && cands[0].SeasonHint == 2 {
		t.Fatalf("distant sidebar polluted SeasonHint=2: %+v", cands[0])
	}
	if cands[0].HasChineseSub {
		t.Fatalf("distant sidebar polluted HasChineseSub=true: %+v", cands[0])
	}

	// 6. Uppercase HTTPS / urn:BTIH parsing.
	tg := ParseTGMessage("@demo", "1", "HTTPS://www.123pan.com/s/UpperCase1\nmagnet:?xt=urn:BTIH:0123456789abcdef0123456789abcdef01234567")
	if len(tg) != 2 {
		t.Fatalf("expected 2 uppercase tg links parsed, got %d (%+v)", len(tg), tg)
	}
}

// --- merged from round12a_sub_hardening_test.go ---

func TestRound12AMovieTitleBoundaryAndYearConflict(t *testing.T) {
	dune := store.Subscription{Title: "沙丘", Aliases: []string{"Dune"}, MediaType: "movie", Year: 2021}
	if matchMovieTitle("沙丘2.2024.4K.mkv", dune) {
		t.Fatal("沙丘(2021) must not match 沙丘2.2024")
	}
	if matchMovieTitle("沙丘2.2160p.DV.mkv", dune) {
		t.Fatal("沙丘(2021) must not match 沙丘2 without year")
	}
	if !matchMovieTitle("沙丘.2021.2160p.DV.mkv", dune) {
		t.Fatal("沙丘(2021) should match 沙丘.2021.2160p.DV.mkv")
	}
	if !matchMovieTitle("Dune.2021.1080p.mkv", dune) {
		t.Fatal("Dune(2021) should match Dune.2021.1080p.mkv")
	}

	avg := store.Subscription{Title: "复仇者联盟", MediaType: "movie", Year: 2012}
	if matchMovieTitle("复仇者联盟4.终局之战.2019.4K.mkv", avg) {
		t.Fatal("复仇者联盟 must not match 复仇者联盟4")
	}
	if conf := ComputeConfidence(dune, []int{1}, Candidate{Title: "沙丘2.2024.4K.WEB-DL"}); conf >= 0.5 {
		t.Fatalf("expected low confidence for sequel mismatch, got %.2f", conf)
	}
	if conf := ComputeConfidence(dune, []int{1}, Candidate{Title: "沙丘.2024.4K.WEB-DL"}); conf >= 0.5 {
		t.Fatalf("expected low confidence for year mismatch, got %.2f", conf)
	}
	if conf := ComputeConfidence(dune, []int{1}, Candidate{Title: "沙丘.2021.2160p.DV.mkv"}); conf < 0.75 {
		t.Fatalf("expected high confidence for exact movie match, got %.2f", conf)
	}
}

func TestRound12ARuleGroupsFailClosedAndHardFilters(t *testing.T) {
	s := store.Subscription{Resolution: "4K", Effect: "HDR10+"}
	if !MatchHardFilters(s, "Dune.2021.2160p.HDR10+.DV.mkv") {
		t.Fatal("expected 4K to match 2160p and HDR10+ to match via builtin rule")
	}
	if MatchHardFilters(store.Subscription{IncludeRegex: "[invalid"}, "Dune.2021.4K.mkv") {
		t.Fatal("invalid includeRegex must fail-closed")
	}
	if MatchHardFilters(store.Subscription{ExcludeRegex: "[invalid"}, "Dune.2021.4K.mkv") {
		t.Fatal("invalid excludeRegex must fail-closed")
	}

	all := []store.FilterRuleGroup{
		{ID: "rg_sub", MediaType: "tv", IsDefaultSub: true, RuleString: "1080P"},
	}
	picked := ResolveEffectiveRuleGroups(all, store.Subscription{MediaType: "tv", AllowUpgrade: true})
	if len(picked) != 1 || picked[0].ID != "rg_sub" {
		t.Fatalf("expected AllowUpgrade without default upgrade group to fall back to IsDefaultSub, got %+v", picked)
	}

	db, err := store.Open(filepath.Join(t.TempDir(), "r12a_rules.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	eng := NewEngine(db, nil, nil)
	subObj := store.Subscription{ID: "s_dead_rg", Title: "DeadRG", MediaType: "tv", FilterGroupIDs: []string{"rg_deleted"}}
	if _, rerr := eng.effectiveRuleSetStrict(subObj); rerr == nil {
		t.Fatal("expected error when all explicit FilterGroupIDs are missing (fail-closed)")
	}
}

func TestRound12AResetSubscriptionPreservesManualTotalAndClearsQueue(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "r12a_reset.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	st, err := db.SaveStorage(store.Storage{Name: "S", DriverType: "local", Config: store.StorageConfig{RootPath: t.TempDir()}, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	created, err := db.SaveSubscription(store.Subscription{
		Title:              "沙丘",
		MediaType:          "movie",
		Year:               2021,
		TotalEpisode:       1,
		ManualTotalEpisode: true,
		PrimaryStorageID:   st.ID,
		PrimaryDstPath:     "/movie",
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = db.UpsertSubscriptionEpisode(store.SubscriptionEpisode{
		SubscriptionID: created.ID,
		SeasonNum:      1,
		EpisodeNum:     1,
		Status:         "verified",
		LandedPath:     "/movie/Dune.mkv",
	})
	if err := db.EnqueueUpgradeDeletionItem(created.ID, created.Title, st.ID, "/movie/old.mkv", st.ID, "/movie/new.mkv", "upgrade", 10, 72); err != nil {
		t.Fatal(err)
	}

	eng := NewEngine(db, nil, nil)
	if err := eng.ResetSubscription(created.ID); err != nil {
		t.Fatalf("ResetSubscription failed: %v", err)
	}
	got, err := db.GetSubscription(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !got.ManualTotalEpisode {
		t.Fatal("ResetSubscriptionProgress must preserve ManualTotalEpisode")
	}
	if got.WindowState != "WINDOW_ACTIVE" {
		t.Fatalf("expected movie reset window_state=WINDOW_ACTIVE, got %q", got.WindowState)
	}
	eps, _ := db.ListSubscriptionEpisodes(created.ID)
	if len(eps) != 1 || eps[0].Status != "missing" {
		t.Fatalf("expected movie episode reset to missing, got %+v", eps)
	}
	var qCnt int
	_ = db.SQL().QueryRow(`SELECT COUNT(*) FROM deletion_queue WHERE origin='sub_upgrade' AND pipeline_id=?`, created.ID).Scan(&qCnt)
	if qCnt != 0 {
		t.Fatalf("expected queued upgrade deletions cleared, got %d", qCnt)
	}
}

func TestRound12ARegistryDBMinIntervalAndCookieResetOnOriginChange(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "r12a_prov.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if err := db.SavePlugin("ext_src_seedhub", true, map[string]any{"minIntervalSec": 5, "baseUrl": "https://a.example", "cookie": "sid=old"}); err != nil {
		t.Fatal(err)
	}
	// Changing origin without providing a new cookie must clear stale cookie.
	if err := db.SavePlugin("ext_src_seedhub", true, map[string]any{"minIntervalSec": 5, "baseUrl": "https://b.example"}); err != nil {
		t.Fatal(err)
	}
	plugins, err := db.ListPlugins()
	if err != nil {
		t.Fatal(err)
	}
	for _, pl := range plugins {
		if pl.ID == "ext_src_seedhub" {
			if ck, _ := pl.Config["cookie"].(string); ck != "" {
				t.Fatalf("expected cookie cleared after baseUrl origin change, got %q", ck)
			}
		}
	}

	reg := NewProviderRegistry()
	reg.SetDB(db)
	reg.Register(ProviderDescriptor{ID: "seedhub", PluginID: "ext_src_seedhub", Name: "SeedHub", MinIntervalS: 1}, NewSeedHubProvider(db))
	now := time.Now().UTC()
	if ok, _ := reg.Allow("seedhub", now); !ok {
		t.Fatal("first call should be allowed")
	}
	if ok, _ := reg.Allow("seedhub", now.Add(2*time.Second)); ok {
		t.Fatal("expected DB minIntervalSec=5s to block call at +2s")
	}
	if ok, _ := reg.Allow("seedhub", now.Add(6*time.Second)); !ok {
		t.Fatal("expected DB minIntervalSec=5s to allow call at +6s")
	}
}

func TestRound12AGyingSecondChallengeAndNoTripReset(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`<html><title>安全验证</title><script src="/res/powSolve-demo.js"></script></html>`))
	}))
	defer srv.Close()

	db, err := store.Open(filepath.Join(t.TempDir(), "r12a_gying.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	g := NewGyingProvider(db, nil, nil)
	g.powMinWait = 0
	g.reqDelayLo = 0
	g.reqDelayHi = 0
	sess, serr := g.newSession("", 0, srv.URL, "")
	if serr != nil {
		t.Fatal(serr)
	}
	_, _, _, cerr := sess.doRequest(context.Background(), http.MethodGet, srv.URL+"/search", true, "", "", false, "")
	if cerr == nil || !strings.Contains(cerr.Error(), "anti_bot") {
		t.Fatalf("expected anti_bot error on persistent challenge, got %v", cerr)
	}
}

func TestRound12ASeasonEpisodesChineseSubAndCrossSeasonIsolation(t *testing.T) {
	if s, ok := ExtractSeasonHintExplicit("/anime/Show/S02/E01.mkv"); !ok || s != 2 {
		t.Fatalf("expected S02 from /S02/E01.mkv, got (%d, %v)", s, ok)
	}
	if s, ok := ExtractSeasonHintExplicit("【S02】剧集合集"); !ok || s != 2 {
		t.Fatalf("expected S02 from 【S02】, got (%d, %v)", s, ok)
	}
	if s, ok := ExtractSeasonHintExplicit("某剧 第十二季 1080p"); !ok || s != 12 {
		t.Fatalf("expected 12 from 第十二季, got (%d, %v)", s, ok)
	}
	if s, ok := ExtractSeasonHintExplicit("某剧 第二季"); !ok || s != 2 {
		t.Fatalf("expected 2 from 第二季, got (%d, %v)", s, ok)
	}
	if eps := ExtractEpisodes("某剧 全2季 4K"); len(eps) != 0 {
		t.Fatalf("expected 全2季 not to parse episodes, got %v", eps)
	}
	if eps := ExtractEpisodes("某剧 第1-2季 1080p"); len(eps) != 0 {
		t.Fatalf("expected 第1-2季 not to parse episodes, got %v", eps)
	}
	if DetectChineseSub("Movie.2025.TC.1080p.mkv") {
		t.Fatal("standalone telecine TC must not be detected as Chinese subtitle")
	}
	if !DetectChineseSub("Show.S01E01.[SC&TC].1080p.mkv") {
		t.Fatal("expected [SC&TC] to be detected as Chinese subtitle")
	}
	if !DetectChineseSub("Show.S01E01.中英双字.1080p.mkv") {
		t.Fatal("expected 中英 to be detected as Chinese subtitle")
	}

	subObj := store.Subscription{SeasonNum: 2, StartEpisode: 1, TotalEpisode: 1}
	eps := []store.SubscriptionEpisode{
		{SeasonNum: 1, EpisodeNum: 1, Status: "missing"},
		{SeasonNum: 2, EpisodeNum: 1, Status: "verified"},
	}
	if !allTargetEpisodesVerified(subObj, eps) {
		t.Fatal("expected season 1 missing row to be ignored when checking season 2 completion")
	}
}

// --- merged from round13b_offline_failfast_test.go ---

type round13BFailFastOfflineDriver struct {
	resolveErr  error
	createCalls atomic.Int32
}

func (d *round13BFailFastOfflineDriver) Type() string { return "pan123" }
func (d *round13BFailFastOfflineDriver) Capabilities() storage.Capabilities {
	return storage.Capabilities{CanOffline: true}
}
func (d *round13BFailFastOfflineDriver) Ping(context.Context) (int64, error) { return 5, nil }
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

// --- merged from round17_deep_test.go ---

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

// --- merged from round8r2_sub_test.go ---

func TestRound8R2SubRobustness(t *testing.T) {
	// 1. CanonicalResourceKey cross-site & 123 multi-domain normalization
	c1 := Candidate{Kind: "share_123", URL: "https://www.123pan.com/s/AbCdEf?pwd=1234", Origin: "tg"}
	c2 := Candidate{Kind: "share_123", URL: "https://www.123684.com/s/AbCdEf", Origin: "btbtlb", PassCode: "1234"}
	if CanonicalResourceKey(c1) != CanonicalResourceKey(c2) {
		t.Fatalf("expected same canonical key across 123 domains: %q vs %q", CanonicalResourceKey(c1), CanonicalResourceKey(c2))
	}
	deduped := dedupeCandidates([]Candidate{c1, c2})
	if len(deduped) != 1 {
		t.Fatalf("expected 1 deduped candidate across 123 domains, got %d", len(deduped))
	}
	m1 := Candidate{Kind: "magnet", InfoHash: "ABCDEF0123456789ABCDEF0123456789ABCDEF01", Origin: "btbtlb", Fingerprint: "btbtlb:mag:1"}
	m2 := Candidate{Kind: "magnet", InfoHash: "abcdef0123456789abcdef0123456789abcdef01", Origin: "gying", Fingerprint: "gying:mag:2"}
	if len(dedupeCandidates([]Candidate{m1, m2})) != 1 {
		t.Fatal("expected magnet deduplication across different origins")
	}

	// 2. MatchSourceSiteFilter gying <-> hgeme bidirectional alias
	if !MatchSourceSiteFilter([]string{"hgeme"}, Candidate{Origin: "gying"}) {
		t.Fatal("expected hgeme whitelist to allow gying candidate")
	}
	if !MatchSourceSiteFilter([]string{"gying"}, Candidate{Origin: "hgeme"}) {
		t.Fatal("expected gying whitelist to allow hgeme candidate")
	}

	// 3. extractPassCodeNear & classifySupportedLink hardening
	if pc := extractPassCodeNear("https://www.123pan.com/s/AbC?pwd=1234%EF%BC%884K%EF%BC%89", "https://www.123pan.com/s/AbC?pwd=1234（4K）", 0, 42); pc != "1234" {
		t.Fatalf("expected clean passcode 1234, got %q", pc)
	}
	txt := "SourceCode2011 Encode2025 https://www.123pan.com/s/AbC 无提取码"
	idx := strings.Index(txt, "https://")
	if pc := extractPassCodeNear("https://www.123pan.com/s/AbC", txt, idx, idx+28); pc != "" {
		t.Fatalf("expected no false passcode from title, got %q", pc)
	}
	if kind := classifySupportedLink("https://evil.example/go?url=https://www.123pan.com/s/abc"); kind != "" {
		t.Fatalf("expected redirect URL rejected, got %q", kind)
	}
	if kind := classifySupportedLink("https://www.123865.com/s/xyz"); kind != "share_123" {
		t.Fatalf("expected valid 123865 link accepted, got %q", kind)
	}

	// 4. Manual subscription with totalEpisode and no schedule source emits missing episodes
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "r8r2.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	eng := NewEngine(db, nil, nil)
	manualSub := store.Subscription{ID: "s_manual", Title: "手动剧", MediaType: "tv", Year: 2025, TotalEpisode: 3, StartEpisode: 1}
	lack, _, missing, _ := eng.computeLackAndPriority(manualSub, map[int]store.SubscriptionEpisode{}, time.Now().UTC(), ScheduleOverride{})
	if lack != 3 || len(missing) != 3 {
		t.Fatalf("expected 3 missing eps for manual sub, got lack=%d missing=%v", lack, missing)
	}

	// 5. ComputeNextCheck does not archive ongoing allowUpgrade show with totalEpisode=0 & showEnded=false
	ongoing := store.Subscription{ID: "s_up", MediaType: "tv", AllowUpgrade: true, TotalEpisode: 0, CurrentPriority: 100, SearchIntervalHours: 6}
	eps := []store.SubscriptionEpisode{{EpisodeNum: 1, Status: "verified", Priority: 100}}
	ws, _, _, _ := ComputeNextCheck(ongoing, eps, time.Now().UTC(), false)
	if ws == "COMPLETED" {
		t.Fatal("expected ongoing upgrade show with totalEpisode=0 not archived COMPLETED")
	}

	// 6. gying PoW respects cancelled context
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := computeGyingPow(cctx, &gyingChallengeData{N: "ff", X: "2", T: 10000}); err == nil {
		t.Fatal("expected computeGyingPow to abort on cancelled ctx")
	}

	// 7. TG public search keeps healthy channel candidates even when one channel fails (without polluting cache)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "bad_ch") {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte(`<div class="tgme_widget_message_wrap"><div class="tgme_widget_message" data-post="good_ch/101"><div class="tgme_widget_message_text">测试好剧 S01E01 https://www.123pan.com/s/good123 提取码: abcd</div><a class="tgme_widget_message_date"><time datetime="2026-12-29T00:00:00+00:00"></time></a></div></div>`))
	}))
	defer srv.Close()
	_, _ = db.UpsertTGSourceChannel(store.TGSourceChannel{ChatRef: "@good_ch", Enabled: true})
	_, _ = db.UpsertTGSourceChannel(store.TGSourceChannel{ChatRef: "@bad_ch", Enabled: true})
	_ = db.SavePlugin("ext_src_tg", true, map[string]any{"mode": "public_web", "baseUrl": srv.URL, "useProxy": false})
	tg := NewTGSearchProvider(db)
	cands, err := tg.Search(context.Background(), SearchQuery{Keyword: "测试好剧", Limit: 5})
	if err != nil || len(cands) == 0 {
		t.Fatalf("expected healthy TG channel result kept despite 1 failed channel, got len=%d err=%v", len(cands), err)
	}
}

// --- merged from rules_wave_a_test.go ---

func TestWaveARuleParserDoSBLUAndRegexEscapes(t *testing.T) {
	// 1. Deep nesting must fail cleanly instead of stack overflow.
	deepParens := strings.Repeat("(", 60) + "4K" + strings.Repeat(")", 60)
	if err := ValidateRuleString(deepParens); err == nil {
		t.Fatal("expected deep paren nesting to be rejected")
	}
	deepNot := strings.Repeat("!", 60) + "4K"
	if err := ValidateRuleString(deepNot); err == nil {
		t.Fatal("expected deep ! nesting to be rejected")
	}
	if err := ValidateRuleString(strings.Repeat("4K & ", 1000) + "4K"); err == nil {
		t.Fatal("expected oversized rule string to be rejected")
	}

	// 2. BLU rule accuracy: ordinary 2160p HEVC != BLU, BDMV with H.265 == BLU.
	cs, err := CompileRuleString("4K & CNSUB & !BLU")
	if err != nil {
		t.Fatalf("compile failed: %v", err)
	}
	ok, _, _, prio := cs.Evaluate("庆余年 S02E01 2160p HEVC 中字.mkv", "")
	if !ok || prio != 100 {
		t.Fatalf("ordinary 2160p HEVC with Chinese sub should pass !BLU, got ok=%v prio=%d", ok, prio)
	}
	bluSpec := builtinRuleMap["BLU"]
	if matchBuiltin(bluSpec, "庆余年 S02E01 2160p HEVC 中字.mkv", "") {
		t.Fatal("ordinary 2160p HEVC must not match BLU")
	}
	if !matchBuiltin(bluSpec, "Dune.2024.2160p.UHD.BluRay.H.265.BDMV", "") {
		t.Fatal("real UHD BluRay BDMV with H.265 must match BLU")
	}

	// 3. Regex atoms with escaped parens and '>' inside group name should compile & evaluate cleanly.
	cs2, err := CompileRuleString(`4K & re:\(FRDS\) > 1080P & re:(?<g>Wiki)`)
	if err != nil {
		t.Fatalf("expected escaped regex & '>' inside re: to compile, got %v", err)
	}
	if ok, tier, total, _ := cs2.Evaluate("Show.2160p.(FRDS).mkv", ""); !ok || tier != 1 || total != 2 {
		t.Fatalf("tier 1 mismatch: ok=%v tier=%d total=%d", ok, tier, total)
	}
	if ok, tier, total, _ := cs2.Evaluate("Show.1080p.Wiki.mkv", ""); !ok || tier != 2 || total != 2 {
		t.Fatalf("tier 2 mismatch: ok=%v tier=%d total=%d", ok, tier, total)
	}
	if err := ValidateHardFilters("[bad", ""); err == nil {
		t.Fatal("expected invalid includeRegex to be rejected")
	}
}

// --- merged from wave_b_engine_test.go ---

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
		URL:      "0123456789abcdef0123456789abcdef#1000#秒传剧S01E01.mkv",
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

// --- merged from wave_b_parse_test.go ---

func TestWaveBParsingAndCustomWords(t *testing.T) {
	if eps := ExtractEpisodes("The 05-12 4K.mkv"); len(eps) != 0 {
		t.Fatalf("expected no false episodes for 'The 05-12 4K.mkv', got %v", eps)
	}
	if eps := ExtractEpisodes("Movie 全3D 全60fps 全10bit.mkv"); len(eps) != 0 {
		t.Fatalf("expected no false episodes for technical tags, got %v", eps)
	}
	if eps := ExtractEpisodes("动漫【E05】1080p.mkv"); len(eps) != 1 || eps[0] != 5 {
		t.Fatalf("expected [5] for '动漫【E05】1080p.mkv', got %v", eps)
	}

	s := store.Subscription{
		Title:       "测试剧",
		MediaType:   "tv",
		SeasonNum:   1,
		ZhOnly:      true,
		MinQuality:  "4k",
		CustomWords: "超高清 => 2160p\n官译 => 中字",
	}
	ranked := ScoreAndRankCandidatesWithRules(s, []int{1}, []Candidate{{
		Fingerprint: "cw:1", Origin: "tg", Kind: "share_123",
		Title: "测试剧 S01E01 超高清 官译", URL: "https://www.123pan.cn/s/cw1",
		Episodes: []int{1}, QualityRank: 3, HasChineseSub: false,
	}}, nil, "")
	if len(ranked) != 1 || ranked[0].QualityRank != 0 || !ranked[0].HasChineseSub {
		t.Fatalf("expected CustomWords to recompute QR=0 and HasChineseSub=true, got %+v", ranked)
	}

	gcid := "0123456789abcdef0123456789abcdef01234567"
	msg := "测试剧 S01E01 2160p 中字\n" + gcid + "#12345#测试剧S01E01.mkv\nhttps://www.123pan.cn/s/nopass\nhttps://www.guangyapan.com/s/haspass 提取码: Ab12"
	cands := ParseTGMessage("@ch", "99", msg)
	foundGCID := false
	for _, c := range cands {
		if c.Kind == "rapid" {
			foundGCID = true
		}
		if c.Kind == "share_123" && c.PassCode != "" {
			t.Fatalf("nopass 123 link bled passcode from next link: %q", c.PassCode)
		}
		if c.Kind == "share_guangya" && c.PassCode != "Ab12" {
			t.Fatalf("expected guangya link passcode Ab12, got %q", c.PassCode)
		}
	}
	if !foundGCID {
		t.Fatalf("expected 40-char GCID rapid link parsed, got %+v", cands)
	}
}

type failProvider struct {
	name  string
	calls atomic.Int32
}

func (f *failProvider) Name() string { return f.name }
func (f *failProvider) Health(context.Context) ProviderHealth {
	return ProviderHealth{Name: f.name, Healthy: true}
}
func (f *failProvider) Search(context.Context, SearchQuery) ([]Candidate, error) {
	f.calls.Add(1)
	return nil, errors.New("upstream boom")
}

func TestWaveBProviderBudgetAllowAndScheduleRange(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "wave_b_budget.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	eng := NewEngine(db, nil, nil)
	fp := &failProvider{name: "flaky"}
	eng.SetProviders(fp)
	for i := 0; i < 4; i++ {
		_, errs := eng.SearchAllSources(context.Background(), SearchQuery{Keyword: "test"})
		if i == 3 && len(errs) == 0 {
			t.Fatal("expected cooldown notice on 4th call")
		}
	}
	if fp.calls.Load() != 3 {
		t.Fatalf("expected 4th call short-circuited by ProviderBudget.Allow, got %d calls", fp.calls.Load())
	}

	s := store.Subscription{
		StartEpisode: 13, TotalEpisode: 14, AllowUpgrade: true, CurrentPriority: 40,
		WindowRetryCount: 10, WindowState: "WINDOW_ACTIVE",
	}
	eps := []store.SubscriptionEpisode{
		{SeasonNum: 1, EpisodeNum: 1, Status: "missing"},
		{SeasonNum: 1, EpisodeNum: 12, Status: "missing"},
		{SeasonNum: 1, EpisodeNum: 13, Status: "verified"},
		{SeasonNum: 1, EpisodeNum: 14, Status: "verified"},
	}
	ws, _, _, alert := ComputeNextCheck(s, eps, time.Now().UTC(), true)
	if ws == "MISSING_ALERT" || alert {
		t.Fatalf("E01..E12 must not trigger MISSING_ALERT when startEpisode=13, got ws=%s alert=%v", ws, alert)
	}
	if ws == "COMPLETED" {
		t.Fatalf("showEnded with AllowUpgrade=true and priority=40 must NOT prematurely complete, got ws=%s", ws)
	}
	s.CurrentPriority = 100
	wsDone, _, _, _ := ComputeNextCheck(s, eps, time.Now().UTC(), true)
	if wsDone != "COMPLETED" {
		t.Fatalf("expected COMPLETED once priority hits 100, got %s", wsDone)
	}
}

// --- merged from wave_g_sub_test.go ---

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

	// 5. EnqueueUpgradeDeletionItem preserves blocked status on duplicate enqueue (never silently reopens).
	subObj, err := db.SaveSubscription(store.Subscription{Title: "测试剧", MediaType: "tv", PrimaryStorageID: "st1", PrimaryDstPath: "/tv", Status: "airing"})
	if err != nil {
		t.Fatal(err)
	}
	_ = db.EnqueueUpgradeDeletionItem(subObj.ID, subObj.Title, "st1", "/tv/old.mkv", "st1", "/tv/new1.mkv", "r1", 10, 72)
	q, _ := db.ListCleanupQueue()
	_ = db.UpdateCleanupStatus(q[0].ID, "blocked", "temp")
	_ = db.EnqueueUpgradeDeletionItem(subObj.ID, subObj.Title, "st1", "/tv/old.mkv", "st1", "/tv/new2.mkv", "r2", 20, 72)
	q2, _ := db.ListCleanupQueue()
	if len(q2) != 1 || q2[0].Status != "blocked" {
		t.Fatalf("expected duplicate enqueue to keep status blocked, got %+v", q2)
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

// --- merged from wave_i_stop_test.go ---

func TestWaveIStopWithContextHaltsCascadeAndIngest(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	runner := engine.NewRunner(db, nil)
	e := NewEngine(db, runner, nil)
	e.cascadeDebounce = 40 * time.Millisecond

	e.scheduleCascade("nonexistent-pipeline", "/a")
	stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	e.StopWithContext(stopCtx)

	if err := stopCtx.Err(); err != nil {
		t.Fatalf("StopWithContext timed out: %v", err)
	}

	// Scheduling or ingesting after StopWithContext must be a safe no-op.
	var called atomic.Int32
	e.cascadeTimers = map[string]*time.Timer{}
	e.scheduleCascade("nonexistent-pipeline", "/b")
	if len(e.cascadeTimers) != 0 {
		t.Fatal("expected scheduleCascade after stop to register no timer")
	}
	if matched, err := e.IngestTGMessage(context.Background(), "@ch", "1", "test"); err != nil || len(matched) != 0 || called.Load() != 0 {
		t.Fatalf("expected IngestTGMessage after stop to return 0,nil got %v,%v", matched, err)
	}
}

// --- merged from wave_l1_concurrency_test.go ---

type stubSearchProvider struct {
	name   string
	calls  atomic.Int32
	onCall func(ctx context.Context, q SearchQuery) ([]Candidate, error)
}

func (p *stubSearchProvider) Name() string { return p.name }
func (p *stubSearchProvider) Health(context.Context) ProviderHealth {
	return ProviderHealth{Name: p.name, Healthy: true}
}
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

// --- merged from wave_m3_shutdown_race_test.go ---

func TestWaveM3_ScheduleCascadeAndStopRaceFree(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	runner := engine.NewRunner(db, nil)
	eng := NewEngine(db, runner, nil)
	eng.cascadeDebounce = 10 * time.Millisecond

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				eng.scheduleCascade("nonexistent_pipeline", "")
			}
		}()
	}
	time.Sleep(5 * time.Millisecond)
	stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	eng.StopWithContext(stopCtx)
	wg.Wait()

	// Verify sync branch also respects StopWithContext safely under -race.
	engSync := NewEngine(db, runner, nil)
	engSync.cascadeDebounce = 0
	var wg2 sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg2.Add(1)
		go func() {
			defer wg2.Done()
			engSync.scheduleCascade("nonexistent_pipeline", "")
		}()
	}
	engSync.StopWithContext(stopCtx)
	wg2.Wait()
}

// --- merged from wave_n2_sub_test.go ---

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
			shareItems: []storage.ShareEntry{{FileID: "sf_new", Name: "Show.S01E01.mkv", RelPath: "/Show.2160p.中字/Show.S01E01.mkv", SizeByte: 5000}},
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

// --- merged from wave_o1_test.go ---

func TestWaveO1DrainAndResetRespectsPermanentStopAndContext(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "sub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	e := NewEngine(db, nil, nil)
	if err := e.DrainAndReset(); err != nil {
		t.Fatalf("unexpected DrainAndReset error on idle engine: %v", err)
	}
	e.StopWithContext(context.Background())
	if err := e.DrainAndReset(); err == nil {
		t.Fatal("expected DrainAndReset after Stop to return error")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	e.RunDueChecks(ctx)
}

// --- merged from wave_p1_drain_test.go ---

type failingSecretProvider struct{}

func (failingSecretProvider) Name() string { return "secret_prov" }
func (failingSecretProvider) Health(ctx context.Context) ProviderHealth {
	return ProviderHealth{Name: "secret_prov"}
}
func (failingSecretProvider) Search(ctx context.Context, q SearchQuery) ([]Candidate, error) {
	return nil, errors.New("GET https://user:supersecret@api.example.com/search?token=tok123&api_key=ak999 failed")
}

func TestWaveP1DrainTimeoutAutoRecoveryAndErrorSanitize(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "wave_p1_sub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	eng := NewEngine(db, nil, nil)
	defer eng.Stop()

	// Simulate an in-flight worker ignoring cancellation for slightly longer than 5s DrainAndReset deadline.
	release := make(chan struct{})
	eng.wg.Add(1)
	go func() {
		defer eng.wg.Done()
		<-release
	}()

	err = eng.DrainAndReset()
	if err == nil {
		close(release)
		t.Fatal("expected DrainAndReset timeout error while worker is blocked")
	}

	// Unblock worker and verify engine recovers automatically (stopped=false, baseCtx live).
	close(release)
	deadline := time.Now().Add(3 * time.Second)
	recovered := false
	for time.Now().Before(deadline) {
		eng.stopMu.RLock()
		st := eng.stopped
		ctxErr := error(nil)
		if eng.baseCtx != nil {
			ctxErr = eng.baseCtx.Err()
		}
		eng.stopMu.RUnlock()
		if !st && ctxErr == nil {
			recovered = true
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !recovered {
		t.Fatal("expected subscription engine to auto-recover after blocked worker drained")
	}

	// Verify SearchAllSources redacts secrets/tokens from provider errors.
	eng.providers = []SearchProvider{failingSecretProvider{}}
	_, errs := eng.SearchAllSources(context.Background(), SearchQuery{Keyword: "test"})
	if len(errs) != 1 {
		t.Fatalf("expected 1 error, got %v", errs)
	}
	if strings.Contains(errs[0], "supersecret") || strings.Contains(errs[0], "tok123") || strings.Contains(errs[0], "ak999") {
		t.Fatalf("expected provider error sanitized, got %q", errs[0])
	}
}

// --- merged from wave_q1_pause_test.go ---

func TestWaveQ1PauseAndDrainStaysStoppedAndResetsProviders(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "wave_q1_sub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	eng := NewEngine(db, nil, nil)
	defer eng.Stop()

	if err := eng.PauseAndDrain(); err != nil {
		t.Fatalf("PauseAndDrain failed: %v", err)
	}
	eng.stopMu.RLock()
	st := eng.stopped
	eng.stopMu.RUnlock()
	if !st {
		t.Fatal("expected engine to stay stopped=true after PauseAndDrain until Resume()")
	}
	// Calling PauseAndDrain twice consecutively must be safe (no WaitGroup reuse panic).
	if err := eng.PauseAndDrain(); err != nil {
		t.Fatalf("second PauseAndDrain failed: %v", err)
	}
	eng.Resume()
	eng.stopMu.RLock()
	st2 := eng.stopped
	eng.stopMu.RUnlock()
	if st2 {
		t.Fatal("expected engine stopped=false after Resume()")
	}

	// ResetProviderStates clears cooldown budget.
	eng.registry.budget.RecordFailure("tg", time.Now())
	eng.registry.budget.cooldown["tg"] = time.Now().Add(10 * time.Minute)
	eng.ResetProviderStates()
	if ok, _ := eng.registry.budget.Allow("tg", 0, time.Now()); !ok {
		t.Fatal("expected cooldown cleared after ResetProviderStates")
	}
}

// --- Wave 46 regression tests ---

func TestWave46SeedHubBlocksMetadataRedirect(t *testing.T) {
	base, _ := url.Parse("https://sidhub.cc")
	client, err := newSeedHubHTTPClient("", 5*time.Second, base)
	if err != nil {
		t.Fatal(err)
	}
	origReq, _ := http.NewRequest(http.MethodGet, "https://sidhub.cc/s/1", nil)
	for _, target := range []string{"http://169.254.169.254/latest/meta-data/", "http://127.0.0.1:8080/admin", "http://metadata.google.internal/computeMetadata/v1/"} {
		redirReq, _ := http.NewRequest(http.MethodGet, target, nil)
		if err := client.CheckRedirect(redirReq, []*http.Request{origReq}); err == nil {
			t.Fatalf("expected SeedHub redirect to %s to be blocked", target)
		}
	}
}

// --- Wave 49 regression tests ---

func TestWave49CFSolverBlocksCGNATAndMetadataHost(t *testing.T) {
	for _, u := range []string{"http://metadata.google.internal/v1", "http://100.100.100.200/latest/meta-data", "http://169.254.169.254/latest"} {
		if _, err := SolveCloudflare(context.Background(), u, "https://sidhub.cc/", 5*time.Second); err == nil {
			t.Fatalf("expected SolveCloudflare to block %s", u)
		}
	}
}

// --- Wave 53 regression tests ---

func TestWave53CanUpgradeEpisodeConsistency(t *testing.T) {
	// prev.Status != "verified" -> always allow
	if !canUpgradeEpisode(false, 10, 1, false, store.SubscriptionEpisode{Status: "saved", Priority: 99}) {
		t.Fatal("expected non-verified episode to allow landing even when allowUpgrade=false")
	}
	// prev.Priority == 0 should fall back to FallbackPriority(prev.QualityRank, prev.HasZhSub)
	prev1080 := store.SubscriptionEpisode{Status: "verified", Priority: 0, QualityRank: 2, HasZhSub: false}
	fb := FallbackPriority(prev1080.QualityRank, prev1080.HasZhSub)
	if canUpgradeEpisode(true, fb, 2, false, prev1080) {
		t.Fatal("expected equal priority + non-strict upgrade to be rejected")
	}
	if !canUpgradeEpisode(true, fb, 1, false, prev1080) {
		t.Fatal("expected strict quality upgrade (2->1) to be allowed even with equal priority")
	}
	if canUpgradeEpisode(true, fb, 3, false, prev1080) {
		t.Fatal("expected quality downgrade (2->3) to be rejected with equal priority")
	}
	if !canUpgradeEpisode(true, fb+1, 2, false, prev1080) {
		t.Fatal("expected higher candidate priority to be allowed")
	}
	if canUpgradeEpisode(false, fb+10, 4, true, prev1080) {
		t.Fatal("expected allowUpgrade=false to reject upgrading a verified episode")
	}
}
