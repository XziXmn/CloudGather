package engine

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

var (
	tinyJPEG = []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0xFF, 0xD9}
	tinyPNG  = []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x00, 0x00, 0x00}
)

func overrideMetaBases(t *testing.T, tmdb, img, bgm, fanart string) {
	t.Helper()
	oldT, oldI, oldB, oldF := tmdbAPIBase, tmdbImgBase, bgmAPIBase, fanartAPIBase
	if tmdb != "" {
		tmdbAPIBase = tmdb
	}
	if img != "" {
		tmdbImgBase = img
	}
	if bgm != "" {
		bgmAPIBase = bgm
	}
	if fanart != "" {
		fanartAPIBase = fanart
	}
	t.Cleanup(func() {
		tmdbAPIBase, tmdbImgBase, bgmAPIBase, fanartAPIBase = oldT, oldI, oldB, oldF
	})
}

func TestMetaFourTierNFOAndPitfallFixes(t *testing.T) {
	// 1. Movie NFO: no CDATA, clean XML header, separate actor/director/credits, multi uniqueid
	mXML, err := MarshalMovieNFO(RichMediaMeta{
		Provider:      "tmdb",
		MediaType:     "movie",
		TMDBID:        693134,
		IMDBID:        "tt15239678",
		Title:         "沙丘2",
		OriginalTitle: "Dune: Part Two",
		Year:          "2024",
		Premiered:     "2024-02-27",
		Runtime:       166,
		MPAA:          "PG-13",
		Rating:        "8.3",
		Votes:         5200,
		Genres:        []string{"科幻", "冒险"},
		Directors:     []string{"丹尼斯·维伦纽瓦"},
		Credits:       []string{"乔·斯派茨"},
		Actors:        []RichActor{{Name: "提莫西·查拉梅", Role: "保罗·厄崔迪", Thumb: "https://img/p.jpg", TMDBID: 1190668, Order: 0}},
		Plot:          "测试 < & ]]> 纯文本",
	})
	if err != nil {
		t.Fatal(err)
	}
	ms := string(mXML)
	if !strings.HasPrefix(ms, "<?xml version=\"1.0\" encoding=\"UTF-8\" standalone=\"yes\"?>") {
		t.Fatalf("missing standalone XML header: %s", ms)
	}
	if strings.Contains(ms, "CDATA") {
		t.Fatalf("must not emit CDATA for Infuse compatibility: %s", ms)
	}
	if !strings.Contains(ms, "<uniqueid type=\"tmdb\" default=\"true\">693134</uniqueid>") || !strings.Contains(ms, "<uniqueid type=\"imdb\">tt15239678</uniqueid>") || !strings.Contains(ms, "<actor>") || !strings.Contains(ms, "<director>丹尼斯·维伦纽瓦</director>") {
		t.Fatalf("missing expected movie NFO tags: %s", ms)
	}

	// 2. Season 0 NFO preserves <seasonnumber>0</seasonnumber>
	sXML, err := MarshalSeasonNFO(RichSeasonMeta{SeasonNumber: 0, Title: "特别篇"})
	if err != nil || !strings.Contains(string(sXML), "<seasonnumber>0</seasonnumber>") {
		t.Fatalf("season 0 swallowed: %s err=%v", string(sXML), err)
	}

	// 3. Episode NFO uses EpisodeTMDBID ONLY (never ShowTMDBID) and S00 position tags
	eXML, err := MarshalEpisodeNFO(RichEpisodeMeta{
		EpisodeTMDBID:    998877,
		ShowTMDBID:       209867,
		Season:           0,
		Episode:          1,
		Title:            "特典 OVA",
		AirsBeforeSeason: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	es := string(eXML)
	if !strings.Contains(es, "<tmdbid>998877</tmdbid>") || strings.Contains(es, "209867") || !strings.Contains(es, "<season>0</season>") || !strings.Contains(es, "<airsbefore_season>2</airsbefore_season>") || !strings.Contains(es, "<displayseason>2</displayseason>") {
		t.Fatalf("episode NFO invalid: %s", es)
	}

	// 4. Bangumi ID must NEVER pollute <uniqueid type="tmdb">
	bNFO := FormatStandardNFO(MediaIdentifyResult{Provider: "bangumi", BangumiID: 400602, MediaType: "tv", Title: "葬送的芙莉莲"}, 1, 0)
	if strings.Contains(bNFO, "type=\"tmdb\"") || !strings.Contains(bNFO, "type=\"bangumi\"") || !strings.Contains(bNFO, "400602") {
		t.Fatalf("bangumi ID mislabeled as tmdb: %s", bNFO)
	}

	// 5. XXE guard & lockdata detection
	xxe := ParseNFOExtended([]byte(`<!DOCTYPE foo [<!ENTITY xxe SYSTEM "file:///etc/passwd">]><movie><title>&xxe;</title></movie>`))
	if !xxe.UnsafeXML {
		t.Fatalf("expected XXE flagged unsafe")
	}
}

func TestMetaMatchingIDsContextAndScoring(t *testing.T) {
	// Explicit ID tags
	ids := ExtractExplicitIDs("Shows/Frieren [tmdbid=209867] {imdb-tt22248376} [bgm=400602]/S01E01.mkv")
	if ids.TMDBID != 209867 || ids.IMDBID != "tt22248376" || ids.BangumiID != 400602 {
		t.Fatalf("unexpected explicit IDs: %+v", ids)
	}

	// Excluded dirs
	for _, ex := range []string{".trickplay/foo.mkv", "Show/EXTRAS/making.mkv", "Show/花絮/clip.mkv", "Movie/BDMV/STREAM/00001.m2ts"} {
		if !AnalyzeMediaPath(ex).Skip {
			t.Fatalf("expected %s skipped", ex)
		}
	}

	// Parent context + Roman IV=4 (MetaShark bug fixed)
	if s, ok := ParseSeasonDirName("IV"); !ok || s != 4 {
		t.Fatalf("expected Roman IV == 4, got %d ok=%v", s, ok)
	}
	ctx := AnalyzeMediaPath("葬送的芙莉莲 (2023) [tmdbid=209867]/Season 01/01.mkv")
	if !ctx.IsEpisode || ctx.Season != 1 || ctx.Episode != 1 || ctx.Title != "葬送的芙莉莲" || ctx.Year != "2023" || ctx.ShowRootRel != "葬送的芙莉莲 (2023) [tmdbid=209867]" || ctx.IDs.TMDBID != 209867 {
		t.Fatalf("unexpected AnalyzeMediaPath result: %+v", ctx)
	}

	// Jaro-Winkler tiered candidate selection
	cands := []MediaIdentifyResult{
		{TMDBID: 1, Title: "Dune", Year: "1984", Rating: "6.3"},
		{TMDBID: 2, Title: "Dune: Part Two", OriginalTitle: "Dune: Part Two", Year: "2024", Rating: "8.3"},
		{TMDBID: 3, Title: "Dune", OriginalTitle: "Dune", Year: "2021", Rating: "7.8"},
	}
	best, ok := SelectBestCandidate(cands, "", "Dune", "2021")
	if !ok || best.TMDBID != 3 {
		t.Fatalf("expected Dune 2021 (id=3), got %+v ok=%v", best, ok)
	}

	// Japanese kana detection vs Chinese
	if !NeedsChineseLocalization("フリーレンは勇者ヒンメルの葬儀で涙を流す。") {
		t.Fatalf("expected Japanese summary with kanji+kana flagged for localization")
	}
	if NeedsChineseLocalization("芙莉莲在勇者辛美尔的葬礼上流下了眼泪。") {
		t.Fatalf("expected Chinese summary NOT flagged")
	}
	if !IsGenericEpisodeTitle("第 1 集", "S01E01") || !IsGenericEpisodeTitle("Episode 12", "S01E12") || IsGenericEpisodeTitle("冒险的终点", "S01E01") {
		t.Fatalf("IsGenericEpisodeTitle misclassified")
	}
}

func TestMetaEndToEndTVThreeTierFanartCacheHybridAndZh(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "meta.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var tmdbTVHits int32
	var fanartHits int32
	var aiFailMode int32

	imgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".png") {
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(tinyPNG)
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(tinyJPEG)
	}))
	defer imgSrv.Close()

	tmdbSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lang := r.URL.Query().Get("language")
		switch {
		case r.URL.Path == "/3/tv/209867":
			atomic.AddInt32(&tmdbTVHits, 1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":                 209867,
				"name":               "Frieren", // intentionally English to verify translations fallback CN->TW
				"original_name":      "葬送のフリーレン",
				"original_language":  "ja",
				"overview":           "After a 10-year quest...",
				"first_air_date":     "2023-09-29",
				"vote_average":       8.9,
				"vote_count":         900,
				"number_of_seasons":  1,
				"number_of_episodes": 2,
				"genres":             []map[string]any{{"name": "动画"}, {"name": "奇幻"}},
				"networks":           []map[string]any{{"name": "Nippon TV"}},
				"external_ids":       map[string]any{"imdb_id": "tt22248376", "tvdb_id": 424536},
				"content_ratings":    map[string]any{"results": []map[string]any{{"iso_3166_1": "US", "rating": "TV-14"}}},
				"aggregate_credits": map[string]any{
					"cast": []map[string]any{{"id": 10, "name": "种崎敦美", "profile_path": "/va.jpg", "roles": []map[string]any{{"character": "芙莉莲"}}}},
					"crew": []map[string]any{{"name": "斋藤圭一郎", "jobs": []map[string]any{{"job": "Director"}}}},
				},
				"images": map[string]any{
					"posters":   []map[string]any{{"file_path": "/p_zh.jpg", "iso_639_1": "zh", "vote_average": 9.0, "vote_count": 10}},
					"backdrops": []map[string]any{{"file_path": "/b_null.jpg", "iso_639_1": "", "vote_average": 9.5, "vote_count": 20}},
					"logos":     []map[string]any{{"file_path": "/l_tmdb.png", "iso_639_1": "zh", "vote_average": 8.0, "vote_count": 5}},
				},
				"seasons": []map[string]any{{"season_number": 1, "name": "第 1 季", "poster_path": "/s1.jpg"}},
				"translations": map[string]any{
					"translations": []map[string]any{
						{"iso_3166_1": "TW", "iso_639_1": "zh", "data": map[string]any{"name": "葬送的芙莉蓮", "overview": "打倒魔王後的漫長旅程。"}},
					},
				},
			})
		case r.URL.Path == "/3/tv/209867/season/1":
			ep1Title := "第 1 集"
			ep1Plot := ""
			if lang == "zh-TW" {
				ep1Title = "冒險的終點"
				ep1Plot = "勇者一行人凱旋歸來，迎來流星雨。"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":            30001,
				"season_number": 1,
				"name":          "Season 1",
				"air_date":      "2023-09-29",
				"poster_path":   "/s1.jpg",
				"episodes": []map[string]any{
					{"id": 555001, "season_number": 1, "episode_number": 1, "name": ep1Title, "overview": ep1Plot, "air_date": "2023-09-29", "runtime": 24, "still_path": "/ep1.jpg"},
				},
			})
		case r.URL.Path == "/3/movie/100":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":             100,
				"title":          "Interstellar",
				"overview":       "A team of explorers travel through a wormhole in space.",
				"release_date":   "2014-11-05",
				"genres":         []map[string]any{{"name": "Science Fiction"}},
				"images":         map[string]any{},
				"translations":   map[string]any{"translations": []any{}},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer tmdbSrv.Close()

	fanartSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&fanartHits, 1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"hdtvlogo": []map[string]any{
				{"url": imgSrv.URL + "/fanart_logo_zh.png", "lang": "zh", "likes": "99"},
			},
		})
	}))
	defer fanartSrv.Close()

	bgmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v0/search/subjects":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{
					{"id": 400602, "name": "葬送のフリーレン", "name_cn": "葬送的芙莉莲", "date": "2023-09-29", "platform": "TV", "rating": map[string]any{"score": 8.8}},
				},
			})
		case r.URL.Path == "/v0/subjects/400602":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": 400602, "name": "葬送のフリーレン", "name_cn": "葬送的芙莉莲", "date": "2023-09-29", "summary": "魔王被打倒后的后日谈奇幻故事。",
			})
		case r.URL.Path == "/v0/episodes":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"total": 1,
				"data":  []map[string]any{{"id": 8801, "type": 0, "sort": 1, "name": "冒険の終わり", "name_cn": "冒险的终点", "desc": "勇者一行凯旋。", "airdate": "2023-09-29"}},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer bgmSrv.Close()

	aiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.LoadInt32(&aiFailMode) == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]any{"content": "一队探险家穿越虫洞拯救人类。"}}},
		})
	}))
	defer aiSrv.Close()

	overrideMetaBases(t, tmdbSrv.URL, imgSrv.URL, bgmSrv.URL, fanartSrv.URL)

	libDir := filepath.Join(dir, "lib")
	epFile := filepath.Join(libDir, "Frieren [tmdbid=209867]", "Season 01", "01.mkv")
	_ = os.MkdirAll(filepath.Dir(epFile), 0o755)
	_ = os.WriteFile(epFile, []byte("vid"), 0o644)
	drv := storage.NewLocalDriver(libDir, false, "")
	sys := store.DefaultSystemSettings()
	sys.TmdbAPIKey = "tmdb_test"
	sys.FanartAPIKey = "fanart_test"
	sys.MetaAIBaseURL = aiSrv.URL
	sys.MetaAIAPIKey = "ai_test"
	sys.MetaAIModel = "test-model"

	cfg := map[string]any{
		"source":               "hybrid",
		"lang":                 "zh-CN",
		"writeNfo":             true,
		"downloadPoster":       true,
		"downloadFanart":       true,
		"downloadClearlogo":    true,
		"downloadSeasonPoster": true,
		"downloadEpisodeThumb": true,
		"keepExisting":         true,
		"concurrency":          4,
	}
	ok1, _, fail1 := RunMetadataScrape(context.Background(), db, drv, "/", drv, "/", sys, cfg, store.FilterOptions{}, ResolvedPlugin{}, nil)
	if ok1 == 0 || fail1 != 0 {
		t.Fatalf("hybrid 3-tier scrape failed: ok=%d fail=%d", ok1, fail1)
	}

	// Verify all 3 layers + artwork created
	showDir := filepath.Join(libDir, "Frieren [tmdbid=209867]")
	for _, rel := range []string{
		"tvshow.nfo", "poster.jpg", "fanart.jpg", "clearlogo.png", "season01-poster.jpg",
		filepath.Join("Season 01", "season.nfo"),
		filepath.Join("Season 01", "poster.jpg"),
		filepath.Join("Season 01", "01.nfo"),
		filepath.Join("Season 01", "01-thumb.jpg"),
	} {
		if _, err := os.Stat(filepath.Join(showDir, rel)); err != nil {
			t.Fatalf("expected artifact %s missing: %v", rel, err)
		}
	}
	tvRaw, _ := os.ReadFile(filepath.Join(showDir, "tvshow.nfo"))
	tvStr := string(tvRaw)
	if !strings.Contains(tvStr, "葬送的芙莉蓮") || !strings.Contains(tvStr, "type=\"bangumi\">400602") || !strings.Contains(tvStr, "种崎敦美") || !strings.Contains(tvStr, "fanart_logo_zh.png") {
		t.Fatalf("unexpected tvshow.nfo content: %s", tvStr)
	}
	epRaw, _ := os.ReadFile(filepath.Join(showDir, "Season 01", "01.nfo"))
	epStr := string(epRaw)
	if !strings.Contains(epStr, "<tmdbid>555001</tmdbid>") || !strings.Contains(epStr, "冒險的終點") && !strings.Contains(epStr, "冒险的终点") {
		t.Fatalf("unexpected episode 01.nfo content: %s", epStr)
	}

	// Second call hits SQLite cache for TMDB & Fanart (0 additional hits!)
	hitsBefore := atomic.LoadInt32(&tmdbTVHits)
	fanartBefore := atomic.LoadInt32(&fanartHits)
	_, err = FetchTMDBTVFull(context.Background(), db, "tmdb_test", "zh-CN", "", "original", 209867, 15)
	if err != nil || atomic.LoadInt32(&tmdbTVHits) != hitsBefore {
		t.Fatalf("expected SQLite cache hit for TMDB TV, before=%d after=%d err=%v", hitsBefore, atomic.LoadInt32(&tmdbTVHits), err)
	}
	var dummyMeta = RichMediaMeta{MediaType: "tv", TVDBID: "424536"}
	EnrichWithFanart(context.Background(), db, "fanart_test", "", "zh-CN", &dummyMeta)
	if atomic.LoadInt32(&fanartHits) != fanartBefore {
		t.Fatalf("expected SQLite cache hit for Fanart, before=%d after=%d", fanartBefore, atomic.LoadInt32(&fanartHits))
	}

	// Completion: locked NFO skipped, placeholder episode title patched
	compDir := filepath.Join(dir, "comp")
	_ = os.MkdirAll(filepath.Join(compDir, "Show [tmdbid=209867]", "Season 01"), 0o755)
	_ = os.WriteFile(filepath.Join(compDir, "Show [tmdbid=209867]", "tvshow.nfo"), []byte(`<tvshow><title>Test</title><tmdbid>209867</tmdbid></tvshow>`), 0o644)
	_ = os.WriteFile(filepath.Join(compDir, "Show [tmdbid=209867]", "Season 01", "01.nfo"), []byte(`<episodedetails><title>第 1 集</title><season>1</season><episode>1</episode><plot></plot></episodedetails>`), 0o644)
	compDrv := storage.NewLocalDriver(compDir, false, "")
	filled, _, cfail := RunMetadataCompleteWithDB(context.Background(), db, compDrv, "/", sys, map[string]any{"fillNfo": false, "fillPoster": false, "fillFanart": false, "fillClearlogo": true, "fillSeasonPoster": false, "fillEpisodeThumb": false, "fillMissingFields": true}, nil)
	if filled == 0 || cfail != 0 {
		t.Fatalf("expected completion patch ok, filled=%d fail=%d", filled, cfail)
	}
	patchedEp, _ := os.ReadFile(filepath.Join(compDir, "Show [tmdbid=209867]", "Season 01", "01.nfo"))
	if !strings.Contains(string(patchedEp), "冒險的終點") {
		t.Fatalf("expected placeholder episode title patched, got: %s", string(patchedEp))
	}

	// Localization: genre dict + AI failure leaves original intact + AI success translates
	zhDir := filepath.Join(dir, "zh")
	_ = os.MkdirAll(zhDir, 0o755)
	zhFile := filepath.Join(zhDir, "Interstellar.nfo")
	origEnglish := `<movie><title>Interstellar</title><tmdbid>100</tmdbid><genre>Science Fiction</genre><plot>A team of explorers travel through a wormhole.</plot></movie>`
	_ = os.WriteFile(zhFile, []byte(origEnglish), 0o644)
	zhDrv := storage.NewLocalDriver(zhDir, false, "")

	atomic.StoreInt32(&aiFailMode, 1)
	_, _, _ = RunMetadataZhWithDB(context.Background(), db, zhDrv, "/", sys, map[string]any{"translateTitle": false, "translatePlot": true, "translateGenre": true, "fallbackBangumi": false, "aiFallback": true}, nil)
	afterFail, _ := os.ReadFile(zhFile)
	if !strings.Contains(string(afterFail), "<genre>科幻</genre>") || !strings.Contains(string(afterFail), "travel through a wormhole") {
		t.Fatalf("expected genre translated & original English plot preserved on AI error: %s", string(afterFail))
	}

	atomic.StoreInt32(&aiFailMode, 0)
	upd, _, _ := RunMetadataZhWithDB(context.Background(), db, zhDrv, "/", sys, map[string]any{"translateTitle": false, "translatePlot": true, "translateGenre": true, "fallbackBangumi": false, "aiFallback": true}, nil)
	afterOK, _ := os.ReadFile(zhFile)
	if upd != 1 || !strings.Contains(string(afterOK), "穿越虫洞拯救人类") {
		t.Fatalf("expected AI translation applied, upd=%d nfo=%s", upd, string(afterOK))
	}
}
