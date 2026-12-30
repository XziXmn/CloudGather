package sub

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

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

	if err := db.SavePlugin("ext_src_aipan", true, map[string]any{"minIntervalSec": 5, "baseUrl": "https://a.example", "cookie": "sid=old"}); err != nil {
		t.Fatal(err)
	}
	// Changing origin without providing a new cookie must clear stale cookie.
	if err := db.SavePlugin("ext_src_aipan", true, map[string]any{"minIntervalSec": 5, "baseUrl": "https://b.example"}); err != nil {
		t.Fatal(err)
	}
	plugins, err := db.ListPlugins()
	if err != nil {
		t.Fatal(err)
	}
	for _, pl := range plugins {
		if pl.ID == "ext_src_aipan" {
			if ck, _ := pl.Config["cookie"].(string); ck != "" {
				t.Fatalf("expected cookie cleared after baseUrl origin change, got %q", ck)
			}
		}
	}

	reg := NewProviderRegistry()
	reg.SetDB(db)
	reg.Register(ProviderDescriptor{ID: "aipan", PluginID: "ext_src_aipan", Name: "爱盘", MinIntervalS: 1}, NewAipanProvider(db))
	now := time.Now().UTC()
	if ok, _ := reg.Allow("aipan", now); !ok {
		t.Fatal("first call should be allowed")
	}
	if ok, _ := reg.Allow("aipan", now.Add(2*time.Second)); ok {
		t.Fatal("expected DB minIntervalSec=5s to block call at +2s")
	}
	if ok, _ := reg.Allow("aipan", now.Add(6*time.Second)); !ok {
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
	_, _, cerr := g.getWithChallenge(context.Background(), srv.Client(), srv.URL, srv.URL+"/search")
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
