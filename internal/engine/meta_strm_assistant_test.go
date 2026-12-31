package engine

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestStrmAssistantLanguageUtilityAndPinyin(t *testing.T) {
	if !IsEnglishText("Breaking Bad") || IsEnglishText("庆余年") {
		t.Fatal("IsEnglishText mismatch")
	}
	if !IsChineseText("庆余年") || IsChineseText("葬送のフリーレン") || !IsChineseText("你好・世界") {
		t.Fatal("IsChineseText mismatch (kana distinction or middle dot)")
	}
	if !IsJapaneseText("葬送のフリーレン") || IsJapaneseText("你好・世界") {
		t.Fatal("IsJapaneseText mismatch")
	}
	if !IsKoreanText("오징어 게임") || IsKoreanText("庆余年") {
		t.Fatal("IsKoreanText mismatch")
	}
	if GetLanguageByTitle("のび太") != "ja" || GetLanguageByTitle("한국어") != "ko" || GetLanguageByTitle("庆余年") != "zh" || GetLanguageByTitle("Dune") != "en" {
		t.Fatal("GetLanguageByTitle priority mismatch")
	}
	for _, s := range []string{"Episode 12", "EP05", "第 12 集", "第 3 話", ""} {
		if !IsDefaultEpisodeTitle(s) {
			t.Fatalf("expected IsDefaultEpisodeTitle(%q)=true", s)
		}
	}
	if IsDefaultEpisodeTitle("真正的结局") {
		t.Fatal("unexpected default episode title")
	}
	if got := CleanPersonName("張 三 丰"); got != "張三丰" {
		t.Fatalf("CleanPersonName CJK failed: %q", got)
	}
	if got := CleanPersonName("  Tom Cruise  "); got != "Tom Cruise" {
		t.Fatalf("CleanPersonName ASCII failed: %q", got)
	}
	if got := CleanEpisodeName("决战时刻.S01E05"); got != "决战时刻" {
		t.Fatalf("CleanEpisodeName failed: %q", got)
	}
	if got := RemoveDefaultCollectionSuffix("流浪地球（系列）"); got != "流浪地球" {
		t.Fatalf("RemoveDefaultCollectionSuffix failed: %q", got)
	}
	if got := ConvertTraditionalToSimplified("慶餘年與龍門鏢局・紀錄片電影"); !strings.Contains(got, "庆余年") || !strings.Contains(got, "龙门镖局") || !strings.Contains(got, "纪录") || !strings.Contains(got, "电影") {
		t.Fatalf("ConvertTraditionalToSimplified failed: %q", got)
	}
	if got := ToPinyinInitials("庆余年"); got != "qyn" {
		t.Fatalf("expected qyn, got %q", got)
	}
	if got := ToPinyinInitials("沙丘2"); got != "sq2" {
		t.Fatalf("expected sq2, got %q", got)
	}
	if got := BuildPinyinSortTitle("庆余年"); got != "qyn 庆余年" {
		t.Fatalf("expected 'qyn 庆余年', got %q", got)
	}
	if got := BuildPinyinSortTitle("Dune"); got != "" {
		t.Fatalf("expected empty sorttitle for pure ASCII, got %q", got)
	}
}

func TestStrmAssistantPosterFallbackAndOverviewBlocking(t *testing.T) {
	items := []tmdbImageItem{
		{FilePath: "/zh.jpg", ISO6391: "zh", VoteAverage: 7.0},
		{FilePath: "/ja.jpg", ISO6391: "ja", VoteAverage: 8.0},
		{FilePath: "/en.jpg", ISO6391: "en", VoteAverage: 9.0},
	}
	if got := pickTMDBImageWithMode(items, "zh-CN", "ja", false, false); got != "/zh.jpg" {
		t.Fatalf("expected zh poster when preferOriginal=false, got %q", got)
	}
	if got := pickTMDBImageWithMode(items, "zh-CN", "ja", false, true); got != "/ja.jpg" {
		t.Fatalf("expected ja poster when preferOriginal=true, got %q", got)
	}

	m := RichMediaMeta{Title: "Original Title", Plot: "English plot only."}
	opts := DefaultMetaRuntimeOptions()
	opts.FallbackLanguages = []string{"zh-TW", "ja-JP"}
	opts.ConvertToSimplified = true
	opts.BlockNonFallbackOverview = true
	applyTranslationFallbackWithOpts(&m, []tmdbTranslation{
		{ISO6391: "zh", ISO31661: "TW", Data: struct {
			Title    string `json:"title"`
			Name     string `json:"name"`
			Overview string `json:"overview"`
			Tagline  string `json:"tagline"`
		}{Title: "龍門鏢局", Overview: "一部經典古裝喜劇電影故事。"}},
	}, "zh-CN", opts)
	if m.Title != "龙门镖局" || !strings.Contains(m.Plot, "经典") {
		t.Fatalf("expected TW->Simplified fallback, got %+v", m)
	}

	mEn := RichMediaMeta{Title: "Dune", Plot: "A long English overview that should be blocked by fallback policy."}
	applyTranslationFallbackWithOpts(&mEn, nil, "zh-CN", opts)
	if mEn.Plot != "" {
		t.Fatalf("expected English overview blocked, got %q", mEn.Plot)
	}
}

func TestStrmAssistantAltTMDBPersonEnhanceAndMergeCast(t *testing.T) {
	if _, err := NormalizeTMDBAPIBase("http://169.254.169.254"); err == nil {
		t.Fatal("expected cloud metadata API base rejected")
	}
	if _, err := NormalizeTMDBImgBase("https://user:pass@img.example.com"); err == nil {
		t.Fatal("expected userinfo image base rejected")
	}
	apiNorm, err := NormalizeTMDBAPIBase("https://api.tmdb.org/3/")
	if err != nil || apiNorm != "https://api.tmdb.org" {
		t.Fatalf("unexpected apiNorm=%q err=%v", apiNorm, err)
	}
	imgNorm, err := NormalizeTMDBImgBase("https://img.example.com/")
	if err != nil || imgNorm != "https://img.example.com/t/p" {
		t.Fatalf("unexpected imgNorm=%q err=%v", imgNorm, err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/3/person/101":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"also_known_as": []string{"Timothee", "提莫西·查拉梅", "甜茶"},
			})
		case "/3/tv/episode_group/grp1":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":   "grp1",
				"name": "放送顺",
				"groups": []map[string]any{
					{
						"order": 1,
						"name":  "第一季",
						"episodes": []map[string]any{
							{"id": 9001, "order": 0, "name": "開端.S01E01", "overview": "經典故事開始。"},
						},
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	db, err := store.Open(filepath.Join(t.TempDir(), "meta_sa.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	opts := DefaultMetaRuntimeOptions()
	opts.TMDBAPIBase = srv.URL
	opts.TMDBImgBase = srv.URL + "/t/p"
	opts.EnhancePerson = true
	opts.HideNoImageActors = true
	ctx := WithMetaRuntimeOptions(context.Background(), opts)

	actors := EnrichActorsList(ctx, db, "k_test", "", []RichActor{
		{Name: "NoAvatar", TMDBID: 99, Thumb: ""},
		{Name: "Timothee Chalamet", TMDBID: 101, Thumb: srv.URL + "/p.jpg"},
	}, opts, 10)
	if len(actors) != 1 || !IsChineseText(actors[0].Name) {
		t.Fatalf("expected 1 Chinese-enhanced actor with avatar, got %+v", actors)
	}

	merged := MergeSeriesSeasonActors(
		[]RichActor{{Name: "A"}, {Name: "B"}},
		[][]RichActor{{{Name: "B"}, {Name: "C"}}, {{Name: "D"}, {Name: "A"}}},
	)
	names := make([]string, 0, len(merged))
	for _, a := range merged {
		names = append(names, a.Name)
	}
	if strings.Join(names, ",") != "B,D,A,C" {
		t.Fatalf("unexpected interleaved merged cast order: %v", names)
	}

	eg, err := FetchTMDBEpisodeGroupDetail(ctx, db, "k_test", "zh-CN", "", "original", 77, "grp1")
	if err != nil {
		t.Fatal(err)
	}
	ep1 := eg.Seasons[1].Episodes[1]
	if ep1.Title != "开端" || !strings.Contains(ep1.Plot, "经典") {
		t.Fatalf("unexpected episode group item: %+v", ep1)
	}
}

func TestStrmAssistantEpisodeRefreshScopeAndLookback(t *testing.T) {
	scope := ParseEpisodeRefreshScope("NonChineseOverview,DefaultEpisodeName,NoImage")
	if !scope["nonchineseoverview"] || !scope["defaultepisodename"] || !scope["noimage"] || scope["nooverview"] {
		t.Fatalf("unexpected parsed scope: %+v", scope)
	}

	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "ep_refresh.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/3/tv/555/season/1" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":            5551,
				"season_number": 1,
				"name":          "第一季",
				"episodes": []map[string]any{
					{"id": 1, "season_number": 1, "episode_number": 1, "name": "序章.S01E01", "overview": "這是一段完整的繁體中文劇集簡介內容。"},
				},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	oldBase := tmdbAPIBase
	tmdbAPIBase = srv.URL
	defer func() { tmdbAPIBase = oldBase }()

	drv := storage.NewLocalDriver(dir, false, "")
	tvshow := []byte(`<?xml version="1.0" encoding="utf-8"?><tvshow><title>测试剧</title><tmdbid>555</tmdbid></tvshow>`)
	epNFO := []byte(`<?xml version="1.0" encoding="utf-8"?><episodedetails><title>Episode 1</title><season>1</season><episode>1</episode><plot>English plot for testing non-Chinese refresh.</plot></episodedetails>`)
	_, _ = drv.WriteStream(context.Background(), "/Show/tvshow.nfo", int64(len(tvshow)), strings.NewReader(string(tvshow)), true)
	_, _ = drv.WriteStream(context.Background(), "/Show/Season 01/Show.S01E01.nfo", int64(len(epNFO)), strings.NewReader(string(epNFO)), true)

	sys := store.SystemSettings{TmdbAPIKey: "k_test", TmdbLang: "zh-CN"}
	cfg := map[string]any{
		"source":                     "tmdb",
		"lang":                       "zh-CN",
		"fillNfo":                    false,
		"fillPoster":                 false,
		"fillFanart":                 false,
		"fillClearlogo":              false,
		"fillSeasonPoster":           false,
		"fillEpisodeThumb":           false,
		"fillMissingFields":          true,
		"episodeRefreshScope":        "NonChineseOverview,DefaultEpisodeName",
		"episodeRefreshLookbackDays": "365",
		"cleanEpisodeName":           true,
		"convertToSimplified":        true,
	}
	filled, _, failed := RunMetadataCompleteWithFilter(context.Background(), db, drv, "/Show", sys, cfg, store.FilterOptions{}, ResolvedPlugin{}, nil)
	if failed != 0 || filled != 1 {
		t.Fatalf("expected filled=1 failed=0, got filled=%d failed=%d (ts=%v)", filled, failed, time.Now())
	}
	rc, _, err := drv.OpenRead(context.Background(), "/Show/Season 01/Show.S01E01.nfo")
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	buf := make([]byte, 4096)
	n, _ := rc.Read(buf)
	out := string(buf[:n])
	if !strings.Contains(out, "<title>序章</title>") || !strings.Contains(out, "这是一段完整的繁体中文剧集简介内容") {
		t.Fatalf("expected cleaned simplified episode NFO, got:\n%s", out)
	}
}
