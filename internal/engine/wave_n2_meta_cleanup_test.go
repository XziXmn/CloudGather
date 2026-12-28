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
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestVerifyCleanupBlocksSharedMultiEpisodeOldFile(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cl.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	root := filepath.Join(dir, "media")
	_ = os.MkdirAll(root, 0o755)
	oldFile := filepath.Join(root, "Show.S01E01E02.1080p.mkv")
	newFile := filepath.Join(root, "Show.S01E01.2160p.mkv")
	_ = os.WriteFile(oldFile, []byte("old-pack-bytes"), 0o644)
	_ = os.WriteFile(newFile, []byte("new-single-bytes-longer"), 0o644)

	st, err := db.SaveStorage(store.Storage{Name: "L", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: root}})
	if err != nil {
		t.Fatal(err)
	}
	subObj, _ := db.SaveSubscription(store.Subscription{Title: "Show", MediaType: "tv", SeasonNum: 1, PrimaryStorageID: st.ID, PrimaryDstPath: "/"})
	_ = db.MarkEpisodeVerifiedWithPriority(subObj.ID, 1, 2, st.ID, "/Show.S01E01E02.1080p.mkv", "", 14, 1, false, 30, "reconcile")

	_ = db.EnqueueUpgradeDeletionItem(subObj.ID, "Show", st.ID, "/Show.S01E01E02.1080p.mkv", st.ID, "/Show.S01E01.2160p.mkv", "test", 1, 0)
	q, _ := db.ListCleanupQueue()
	if len(q) != 1 {
		t.Fatalf("expected 1 cleanup item, got %d", len(q))
	}
	deleted, blocked := verifyOneCleanupItem(db, q[0].ID, time.Now().Add(time.Minute))
	if deleted || !blocked {
		t.Fatalf("expected shared multi-ep old file blocked, got deleted=%v blocked=%v", deleted, blocked)
	}
	if _, err := os.Stat(oldFile); err != nil {
		t.Fatalf("old multi-episode file MUST remain on disk: %v", err)
	}
}

func TestMetadataScrapeDoesNotPersistSkeletonOnSeasonError(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "meta.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(r.URL.Path, "/search/tv"):
			_ = json.NewEncoder(w).Encode(map[string]any{"results": []map[string]any{{"id": 555, "name": "TestShow", "first_air_date": "2024-01-01"}}})
		case r.URL.Path == "/3/tv/555":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 555, "name": "测试剧", "overview": "完整剧集简介内容", "first_air_date": "2024-01-01", "status": "Returning Series"})
		case r.URL.Path == "/3/tv/555/season/1":
			http.Error(w, "bad gateway", http.StatusBadGateway)
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{})
		}
	}))
	defer srv.Close()

	oldBase := tmdbAPIBase
	tmdbAPIBase = srv.URL
	defer func() { tmdbAPIBase = oldBase }()

	mediaDir := filepath.Join(dir, "tv")
	showDir := filepath.Join(mediaDir, "TestShow (2024)", "Season 1")
	_ = os.MkdirAll(showDir, 0o755)
	_ = os.WriteFile(filepath.Join(showDir, "TestShow.S01E01.strm"), []byte("https://example/1"), 0o644)

	st, _ := db.SaveStorage(store.Storage{Name: "L", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: mediaDir}})
	drv, _ := storage.OpenDriverWithDB(db, st)

	sys := store.DefaultSystemSettings()
	sys.TmdbAPIKey = "dummy_key"
	_, _, failCnt := RunMetadataScrape(context.Background(), db, drv, "/", drv, "/", sys, map[string]any{
		"source": "tmdb", "lang": "zh-CN", "writeNfo": true, "downloadPoster": false, "downloadFanart": false,
		"downloadClearlogo": false, "downloadSeasonPoster": false, "downloadEpisodeThumb": false, "keepExisting": true,
	}, store.FilterOptions{}, ResolvedPlugin{}, nil)

	if failCnt == 0 {
		t.Fatalf("expected failCnt > 0 when season endpoint fails")
	}
	if _, err := os.Stat(filepath.Join(showDir, "season.nfo")); err == nil {
		t.Fatal("skeleton season.nfo must NOT be written when season fetch fails")
	}
	if _, err := os.Stat(filepath.Join(showDir, "TestShow.S01E01.nfo")); err == nil {
		t.Fatal("skeleton episode NFO must NOT be written when season fetch fails")
	}
}

func TestMetadataCompleteAndZhSkipBangumiForSeason2AndMissingSeason(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "bgm_s2.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var bgmHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/v0/episodes") {
			bgmHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"total": 1,
				"data":  []map[string]any{{"id": 1001, "type": 0, "sort": 1, "name_cn": "第一季第一集错误覆盖", "desc": "错误的S1简介内容"}},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	oldBgm := bgmAPIBase
	bgmAPIBase = srv.URL
	defer func() { bgmAPIBase = oldBgm }()

	root := filepath.Join(dir, "anime")
	_ = os.MkdirAll(filepath.Join(root, "Show", "Season 2"), 0o755)
	_ = os.WriteFile(filepath.Join(root, "Show", "tvshow.nfo"), []byte(`<tvshow><title>Show</title><uniqueid type="bangumi" default="true">12345</uniqueid></tvshow>`), 0o644)
	s2nfo := filepath.Join(root, "Show", "Season 2", "Show.S02E01.nfo")
	_ = os.WriteFile(s2nfo, []byte(`<episodedetails><season>2</season><episode>1</episode><title>Episode 1</title><plot>English plot</plot></episodedetails>`), 0o644)
	noSeasonNFO := filepath.Join(root, "Show", "Season 2", "Show.NoSeason.nfo")
	_ = os.WriteFile(noSeasonNFO, []byte(`<episodedetails><episode>1</episode><title>Episode 1</title><plot></plot></episodedetails>`), 0o644)

	st, _ := db.SaveStorage(store.Storage{Name: "L", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: root}})
	drv, _ := storage.OpenDriverWithDB(db, st)

	sys := store.DefaultSystemSettings()
	RunMetadataCompleteWithFilter(context.Background(), db, drv, "/", sys, map[string]any{"fillMissingFields": true}, store.FilterOptions{}, ResolvedPlugin{}, nil)
	RunMetadataZhWithDBFiltered(context.Background(), db, drv, "/", sys, map[string]any{"fallbackBangumi": true, "translateTitle": true, "translatePlot": true}, store.FilterOptions{}, ResolvedPlugin{}, nil)

	if bgmHits.Load() != 0 {
		t.Fatalf("expected 0 Bangumi episode hits for Season 2 / missing-season NFOs, got %d", bgmHits.Load())
	}
	rawS2, _ := os.ReadFile(s2nfo)
	if strings.Contains(string(rawS2), "第一季第一集错误覆盖") {
		t.Fatalf("S2 NFO was poisoned with S1 Bangumi episode data: %s", string(rawS2))
	}
}

func TestLegacyPipelineMergesCompleteAndZhGlobalPlugins(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "leg.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var zhCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		zhCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"id": 1, "name_cn": "中文剧名", "summary": "中文剧情简介内容"})
	}))
	defer srv.Close()
	oldBgm := bgmAPIBase
	bgmAPIBase = srv.URL
	defer func() { bgmAPIBase = oldBgm }()

	root := filepath.Join(dir, "lib")
	_ = os.MkdirAll(root, 0o755)
	_ = os.WriteFile(filepath.Join(root, "tvshow.nfo"), []byte(`<tvshow><title>English Title</title><plot>English plot here</plot><uniqueid type="bangumi">99</uniqueid></tvshow>`), 0o644)

	st, _ := db.SaveStorage(store.Storage{Name: "L", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: root}})
	// Disable ext_zh globally; legacy pipeline metadata_zh must respect disabled global plugin.
	_ = db.SavePlugin("ext_zh", false, map[string]any{"fallbackBangumi": true})

	pl, err := db.SavePipeline(store.Pipeline{
		Name: "LegacyZh", Enabled: true, SrcStorage: st.ID, SrcPath: "/", DstStorage: st.ID, DstPath: "/",
		Modules: []store.TaskModule{{ID: "mz", Type: "metadata_zh", Enabled: true, Config: map[string]any{}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	runner := NewRunner(db, nil)
	if _, err := runner.Run(context.Background(), pl.ID, "test", "", false, true); err != nil {
		t.Fatal(err)
	}
	if zhCalls.Load() != 0 {
		t.Fatalf("expected legacy metadata_zh skipped when global ext_zh is disabled, got %d calls", zhCalls.Load())
	}
}

func TestMetadataZhNoNegCacheWithoutProvidersAndShortScheduleCache(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cache_n2.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// 1. Running metadata_zh without any provider configured must NOT write 24h negative cache.
	root := filepath.Join(dir, "zh")
	_ = os.MkdirAll(root, 0o755)
	_ = os.WriteFile(filepath.Join(root, "movie.nfo"), []byte(`<movie><title>Inception</title><uniqueid type="tmdb">27205</uniqueid></movie>`), 0o644)
	st, _ := db.SaveStorage(store.Storage{Name: "L", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: root}})
	drv, _ := storage.OpenDriverWithDB(db, st)
	sys := store.DefaultSystemSettings()
	RunMetadataZhWithDBFiltered(context.Background(), db, drv, "/", sys, map[string]any{"fallbackBangumi": false, "aiFallback": false}, store.FilterOptions{}, ResolvedPlugin{}, nil)
	var negCnt int
	_ = db.SQL().QueryRow(`SELECT COUNT(*) FROM metadata_cache WHERE cache_key LIKE 'neg:zh:%'`).Scan(&negCnt)
	if negCnt != 0 {
		t.Fatalf("expected 0 negative cache rows when no providers configured, got %d", negCnt)
	}

	// 2. FetchTMDBShowSchedule uses short schedule cache (not 30-day metadata cache).
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/3/tv/777":
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "Returning Series", "overview": "连载中"})
		case "/3/tv/777/season/1":
			_ = json.NewEncoder(w).Encode(map[string]any{"episodes": []map[string]any{{"episode_number": 1, "name": "Ep1", "air_date": "2020-01-01"}}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	oldBase := tmdbAPIBase
	tmdbAPIBase = srv.URL
	defer func() { tmdbAPIBase = oldBase }()

	if _, err := FetchTMDBShowSchedule(context.Background(), db, "k", "zh-CN", "", 777, 1); err != nil {
		t.Fatal(err)
	}
	var schedKey string
	if err := db.SQL().QueryRow(`SELECT cache_key FROM metadata_cache WHERE cache_key LIKE 'schedule:tmdb:777:%'`).Scan(&schedKey); err != nil || schedKey == "" {
		t.Fatalf("expected dedicated schedule:tmdb cache key, err=%v", err)
	}
}
