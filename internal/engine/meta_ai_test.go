package engine

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestIdentifyMediaWithAICacheNegAndCircuit(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "ai_scrape.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var calls atomic.Int32
	var mode atomic.Int32 // 0: valid fenced json, 1: invalid text, 2: HTTP 500
	aiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch mode.Load() {
		case 0:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{
					{"message": map[string]string{"content": "```json\n{\"title\":\"星际穿越\",\"originalTitle\":\"Interstellar\",\"year\":\"2014\",\"mediaType\":\"movie\",\"season\":0,\"episode\":0}\n```"}},
				},
			})
		case 1:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{
					{"message": map[string]string{"content": "sorry, cannot identify"}},
				},
			})
		default:
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"message":"upstream down"}}`))
		}
	}))
	defer aiSrv.Close()

	opts := MetaRuntimeOptions{
		AIScrapeEnabled:   true,
		AIBaseURL:         aiSrv.URL + "/v1",
		AIAPIKey:          "sk-unit",
		AIModel:           "gpt-4o-mini",
		AITimeoutSec:      10,
		AIScrapeFailCount: new(atomic.Int32),
	}

	// 1. Valid fenced JSON response + SQLite cache hit (only 1 HTTP call)
	h1, ok := IdentifyMediaWithAI(context.Background(), db, opts, "weird/[grp]/IS_2014_bluray.mkv", "IS", "movie")
	if !ok || h1.Title != "星际穿越" || h1.OriginalTitle != "Interstellar" || h1.Year != "2014" || h1.MediaType != "movie" {
		t.Fatalf("unexpected hint: ok=%v hint=%+v", ok, h1)
	}
	h2, ok := IdentifyMediaWithAI(context.Background(), db, opts, "weird/[grp]/IS_2014_bluray.mkv", "IS", "movie")
	if !ok || h2.Title != "星际穿越" || calls.Load() != 1 {
		t.Fatalf("expected cache hit with 1 call, got ok=%v calls=%d", ok, calls.Load())
	}

	// 2. Invalid output writes negative cache (no repeated call)
	mode.Store(1)
	if _, ok := IdentifyMediaWithAI(context.Background(), db, opts, "bad/zzz.mkv", "zzz", "movie"); ok {
		t.Fatal("expected invalid AI response to return false")
	}
	beforeNeg := calls.Load()
	if _, ok := IdentifyMediaWithAI(context.Background(), db, opts, "bad/zzz.mkv", "zzz", "movie"); ok {
		t.Fatal("expected negative cache hit to return false")
	}
	if calls.Load() != beforeNeg {
		t.Fatalf("expected negative cache to skip HTTP call, got before=%d after=%d", beforeNeg, calls.Load())
	}

	// 3. Circuit breaker trips after 3 consecutive failures
	mode.Store(2)
	beforeCB := calls.Load()
	for i := 0; i < 5; i++ {
		_, _ = IdentifyMediaWithAI(context.Background(), db, opts, "fail/file_"+string(rune('a'+i))+".mkv", "x", "movie")
	}
	if calls.Load()-beforeCB != 3 {
		t.Fatalf("expected circuit breaker to stop after 3 failures, got %d calls", calls.Load()-beforeCB)
	}

	// 4. Cloud metadata SSRF blocked
	badOpts := opts
	badOpts.AIBaseURL = "http://169.254.169.254/latest/meta-data"
	badOpts.AIScrapeFailCount = new(atomic.Int32)
	if _, ok := IdentifyMediaWithAI(context.Background(), db, badOpts, "ssrf/a.mkv", "a", "movie"); ok {
		t.Fatal("expected cloud metadata URL to be blocked")
	}
}

func TestAIConnectionCheckAndErrorFormatting(t *testing.T) {
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk-good" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"message":"invalid api key sk-bad"}}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"content": "OK"}},
			},
		})
	}))
	defer okSrv.Close()

	res := TestAIConnection(context.Background(), okSrv.URL+"/v1", "sk-good", "test-model", "", 10*time.Second)
	if !res.OK || res.Reply != "OK" || res.Model != "test-model" {
		t.Fatalf("expected TestAIConnection OK, got %+v", res)
	}
	bad := TestAIConnection(context.Background(), okSrv.URL+"/v1", "sk-bad", "test-model", "", 10*time.Second)
	if bad.OK || strings.Contains(bad.Error, "sk-bad") || !strings.Contains(bad.Error, "401") {
		t.Fatalf("expected sanitized 401 error, got %+v", bad)
	}
}

func TestResolveFullMetaFallsBackToAIScrapeHints(t *testing.T) {
	origTMDB := tmdbAPIBase
	defer func() { tmdbAPIBase = origTMDB }()

	db, err := store.Open(filepath.Join(t.TempDir(), "ai_fallback.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	tmdbSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("query")
		switch {
		case strings.HasPrefix(r.URL.Path, "/3/search/movie"):
			if strings.Contains(q, "星际穿越") || strings.Contains(q, "Interstellar") {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"results": []map[string]any{{"id": 157336, "title": "星际穿越", "original_title": "Interstellar", "release_date": "2014-11-05"}},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"results": []any{}})
		case r.URL.Path == "/3/movie/157336":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": 157336, "title": "星际穿越", "original_title": "Interstellar", "release_date": "2014-11-05",
				"overview": "穿越虫洞寻找人类新家园。",
			})
		case strings.HasPrefix(r.URL.Path, "/3/search/tv"):
			if strings.Contains(q, "庆余年") {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"results": []map[string]any{{"id": 95322, "name": "庆余年", "original_name": "Joy of Life", "first_air_date": "2019-11-26"}},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"results": []any{}})
		case r.URL.Path == "/3/tv/95322":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": 95322, "name": "庆余年", "original_name": "Joy of Life", "first_air_date": "2019-11-26",
				"overview": "范闲成长传奇。",
			})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{})
		}
	}))
	defer tmdbSrv.Close()
	tmdbAPIBase = tmdbSrv.URL

	aiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		prompt := ""
		if len(req.Messages) > 0 {
			prompt = req.Messages[len(req.Messages)-1].Content
		}
		if strings.Contains(prompt, "期望类型：movie") {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{"message": map[string]string{"content": `{"title":"星际穿越","originalTitle":"Interstellar","year":"2014","mediaType":"movie"}`}}},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"content": `{"title":"庆余年","originalTitle":"Joy of Life","year":"2019","mediaType":"tv"}`}}},
		})
	}))
	defer aiSrv.Close()

	sys := store.DefaultSystemSettings()
	sys.MetaAIBaseURL = aiSrv.URL + "/v1"
	sys.MetaAIAPIKey = "sk-test"
	sys.MetaAIModel = "gpt-4o-mini"
	sys.MetaAIScrapeEnabled = true
	sys.MetaAIUseProxy = false
	ctx := WithMetaRuntimeOptions(context.Background(), BuildMetaRuntimeOptions(sys, nil))

	mvMeta, err := resolveFullMovieMeta(ctx, db, "tmdb", "zh-CN", "tmdb_key", "", "", "", "original", 5, MediaPathContext{
		Title:      "IS_REPACK_4K_XX",
		EngTitle:   "IS_REPACK_4K_XX",
		RawRelPath: "movies/IS_REPACK_4K_XX.mkv",
	}, ParsedNFOEx{})
	if err != nil || mvMeta.TMDBID != 157336 || mvMeta.Title != "星际穿越" {
		t.Fatalf("expected movie AI scrape fallback hit 157336, got meta=%+v err=%v", mvMeta, err)
	}

	tvMeta, err := resolveFullTVMeta(ctx, db, "tmdb", "zh-CN", "tmdb_key", "", "", "", "original", 5, MediaPathContext{
		Title:      "QYN_WEBDL_1080",
		EngTitle:   "QYN_WEBDL_1080",
		RawRelPath: "tv/QYN_WEBDL_1080/S01E01.mkv",
	}, ParsedNFOEx{})
	if err != nil || tvMeta.TMDBID != 95322 || tvMeta.Title != "庆余年" {
		t.Fatalf("expected tv AI scrape fallback hit 95322, got meta=%+v err=%v", tvMeta, err)
	}
}

func TestRunMetadataZhRespectsSystemAITranslateEnabled(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "ai_zh_sys.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var aiCalls atomic.Int32
	aiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		aiCalls.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"content": "一名年轻战士踏上了守护星球的旅程。"}},
			},
		})
	}))
	defer aiSrv.Close()

	tmp := t.TempDir()
	drv := storage.NewLocalDriver(tmp, false, "")
	nfo := `<?xml version="1.0" encoding="utf-8"?><movie><title>星际旅途</title><plot>A young warrior begins a journey to protect his planet.</plot></movie>`
	if _, err := drv.WriteStream(context.Background(), "/movie.nfo", int64(len(nfo)), strings.NewReader(nfo), true); err != nil {
		t.Fatal(err)
	}

	sys := store.DefaultSystemSettings()
	sys.MetaAIBaseURL = aiSrv.URL + "/v1"
	sys.MetaAIAPIKey = "sk-test"
	sys.MetaAIModel = "gpt-4o-mini"
	sys.MetaAITranslateEnabled = true
	sys.MetaAIUseProxy = false
	sys.ProxyURL = "http://127.0.0.1:1" // must NOT be used because MetaAIUseProxy=false

	// cfg intentionally omits aiFallback so it must inherit sys.MetaAITranslateEnabled.
	upd, _, failed := RunMetadataZhWithDBFiltered(context.Background(), db, drv, "/", sys, map[string]any{
		"translateTitle":  false,
		"translatePlot":   true,
		"translateGenre":  false,
		"fallbackBangumi": false,
		"doubanFallback":  false,
	}, store.FilterOptions{}, ResolvedPlugin{}, nil)
	if upd != 1 || failed != 0 || aiCalls.Load() == 0 {
		t.Fatalf("expected AI translate from sys setting (direct, bypassing bad global proxy), got upd=%d failed=%d calls=%d", upd, failed, aiCalls.Load())
	}
}

func TestReviewSubscriptionCandidateWithAI(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "ai_sub_rev.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var calls atomic.Int32
	aiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"content": "```json\n{\"decision\":\"approve\",\"confidence\":0.92,\"reason\":\"匹配4K中字正片\"}\n```"}},
			},
		})
	}))
	defer aiSrv.Close()

	sys := store.DefaultSystemSettings()
	sys.MetaAIBaseURL = aiSrv.URL + "/v1"
	sys.MetaAIAPIKey = "sk-test"
	sys.MetaAIUseProxy = false

	r1, err := ReviewSubscriptionCandidateWithAI(context.Background(), db, sys, "庆余年", 2, "tv", "4K 中字", "庆余年.S02E01.2160p.中字", "share", "gying", []int{1})
	if err != nil || r1.Decision != "approve" || r1.Confidence < 0.9 {
		t.Fatalf("unexpected AI review result: %+v err=%v", r1, err)
	}
	// Cache hit
	r2, err := ReviewSubscriptionCandidateWithAI(context.Background(), db, sys, "庆余年", 2, "tv", "4K 中字", "庆余年.S02E01.2160p.中字", "share", "gying", []int{1})
	if err != nil || r2.Decision != "approve" || calls.Load() != 1 {
		t.Fatalf("expected cached review with 1 call, got %+v calls=%d err=%v", r2, calls.Load(), err)
	}
}

func TestBuildStrmFilenameWithAIOnlyCallsOnMessyNames(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "ai_strm_name.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var calls atomic.Int32
	aiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"content": `{"title":"星际穿越","originalTitle":"Interstellar","year":"2014","mediaType":"movie","season":0,"episode":0}`}},
			},
		})
	}))
	defer aiSrv.Close()

	sys := store.DefaultSystemSettings()
	sys.MetaAIBaseURL = aiSrv.URL + "/v1"
	sys.MetaAIAPIKey = "sk-test"
	sys.MetaAIUseProxy = false

	namePlug := ResolvedPlugin{ID: "ext_name", Enabled: true, Config: map[string]any{"pattern": "{short}{(,cloud,)}.strm", "useAi": true}}
	sctx := StrmNameContext{StorageName: "123pan", DriverType: "pan123"}

	// 1. Clean Chinese filename must NOT invoke AI
	cleanOut := BuildStrmFilenameWithAI(context.Background(), db, sys, "龙门镖局.S01E01.2160p.mkv", sctx, namePlug, ResolvedPlugin{}, new(atomic.Int32))
	if calls.Load() != 0 || !strings.Contains(cleanOut, "龙门镖局") {
		t.Fatalf("expected clean filename to skip AI, calls=%d out=%q", calls.Load(), cleanOut)
	}

	// 2. Messy coded filename triggers AI and formats with cloud suffix
	messyOut := BuildStrmFilenameWithAI(context.Background(), db, sys, "IS_4K_REPACK_H265_XX.mkv", sctx, namePlug, ResolvedPlugin{}, new(atomic.Int32))
	if calls.Load() != 1 || !strings.Contains(messyOut, "星际穿越") || !strings.Contains(messyOut, "123pan") {
		t.Fatalf("expected messy filename to use AI hint, calls=%d out=%q", calls.Load(), messyOut)
	}
}

func TestRunMetadataCompleteTranslatesForeignEpisodeWithAI(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "ai_comp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var calls atomic.Int32
	aiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"content": "战士们在边境小镇展开秘密行动。"}},
			},
		})
	}))
	defer aiSrv.Close()

	dir := t.TempDir()
	drv := storage.NewLocalDriver(dir, false, "")
	epNFO := `<?xml version="1.0" encoding="utf-8"?><episodedetails><title>第1集</title><season>1</season><episode>1</episode><plot>Soldiers launch a secret mission in a border town.</plot></episodedetails>`
	if _, err := drv.WriteStream(context.Background(), "/S01E01.nfo", int64(len(epNFO)), strings.NewReader(epNFO), true); err != nil {
		t.Fatal(err)
	}

	sys := store.DefaultSystemSettings()
	sys.MetaAIBaseURL = aiSrv.URL + "/v1"
	sys.MetaAIAPIKey = "sk-test"
	sys.MetaAITranslateEnabled = true
	sys.MetaAIUseProxy = false

	filled, _, failed := RunMetadataCompleteWithFilter(context.Background(), db, drv, "/", sys, map[string]any{
		"lang":                "zh-CN",
		"fillNfo":             false,
		"fillPoster":          false,
		"fillFanart":          false,
		"fillClearlogo":       false,
		"fillSeasonPoster":    false,
		"fillEpisodeThumb":    false,
		"fillMissingFields":   true,
		"episodeRefreshScope": "NonChineseOverview",
	}, store.FilterOptions{}, ResolvedPlugin{}, nil)
	if filled != 1 || failed != 0 || calls.Load() == 0 {
		t.Fatalf("expected ext_complete AI translation, filled=%d failed=%d calls=%d", filled, failed, calls.Load())
	}
}

func TestIdentifyAllSourcesFallsBackToAI(t *testing.T) {
	origTMDB := tmdbAPIBase
	defer func() { tmdbAPIBase = origTMDB }()

	db, err := store.Open(filepath.Join(t.TempDir(), "ai_all_src.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	tmdbSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Query().Get("query"), "星际穿越") {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"results": []map[string]any{{"id": 157336, "title": "星际穿越", "original_title": "Interstellar", "release_date": "2014-11-05"}},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"results": []any{}})
	}))
	defer tmdbSrv.Close()
	tmdbAPIBase = tmdbSrv.URL

	aiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"content": `{"title":"星际穿越","originalTitle":"Interstellar","year":"2014","mediaType":"movie"}`}},
			},
		})
	}))
	defer aiSrv.Close()

	sys := store.DefaultSystemSettings()
	sys.TmdbAPIKey = "tmdb_test"
	sys.MetaAIBaseURL = aiSrv.URL + "/v1"
	sys.MetaAIAPIKey = "sk-test"
	sys.MetaAIScrapeEnabled = true
	sys.MetaAIUseProxy = false

	opts := BuildMetaRuntimeOptions(sys, nil)
	opts.MetaSourcesApplied = true
	opts.TMDBEnabled = true
	opts.DoubanEnabled = false
	opts.BangumiEnabled = false
	ctx := WithMetaRuntimeOptions(context.Background(), opts)

	res, err := IdentifyAllSources(ctx, db, sys, "movie", "IS_REPACK_4K_XX", "", "zh-CN")
	if err != nil || len(res) == 0 || res[0].TMDBID != 157336 {
		t.Fatalf("expected IdentifyAllSources AI fallback hit 157336, got res=%+v err=%v", res, err)
	}
}
