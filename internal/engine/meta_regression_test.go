package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

// --- merged from round14b_meta_nfo_refresh_test.go ---

func TestRound14BNFOCharsetAndSizeGuardAndCJKFallback(t *testing.T) {
	// 1. Oversized NFO (>2MB) must mark UnsafeXML=true (never silently bypass lockdata).
	big := make([]byte, (2<<20)+10)
	copy(big, []byte("<movie><lockdata>true</lockdata>"))
	if parsed := ParseNFOExtended(big); !parsed.UnsafeXML {
		t.Fatal("expected oversized NFO marked UnsafeXML=true")
	}

	// 2. Non-UTF8 GBK declaration must mark UnsafeXML=true.
	gbk := []byte(`<?xml version="1.0" encoding="GBK"?><movie><lockdata>true</lockdata></movie>`)
	if parsed := ParseNFOExtended(gbk); !parsed.UnsafeXML {
		t.Fatal("expected GBK NFO marked UnsafeXML=true")
	}

	// 3. UTF-16 BOM must mark UnsafeXML=true.
	utf16 := append([]byte{0xFF, 0xFE}, []byte("<movie/>")...)
	if parsed := ParseNFOExtended(utf16); !parsed.UnsafeXML {
		t.Fatal("expected UTF-16 BOM NFO marked UnsafeXML=true")
	}

	// 4. applyChineseTranslationFallback handles Japanese kana+kanji title, empty tagline & zh-SG order.
	m := RichMediaMeta{Title: "葬送のフリーレン", Plot: "フリーレンの物語", Tagline: ""}
	trs := []tmdbTranslation{
		{ISO6391: "zh", ISO31661: "SG", Data: struct {
			Title    string `json:"title"`
			Name     string `json:"name"`
			Overview string `json:"overview"`
			Tagline  string `json:"tagline"`
		}{Title: "葬送的芙莉莲", Overview: "魔法使芙莉莲在打倒魔王后的新旅程故事。", Tagline: "冒险结束之后的冒险"}},
		{ISO6391: "zh", ISO31661: "TW", Data: struct {
			Title    string `json:"title"`
			Name     string `json:"name"`
			Overview string `json:"overview"`
			Tagline  string `json:"tagline"`
		}{Title: "葬送的芙莉蓮"}},
	}
	applyChineseTranslationFallback(&m, trs, "zh-CN")
	if m.Title != "葬送的芙莉莲" || m.Tagline != "冒险结束之后的冒险" {
		t.Fatalf("expected zh-SG fallback title & tagline applied, got %+v", m)
	}
	if got := chineseRegionPriority("zh-TW"); got[0] != "TW" {
		t.Fatalf("expected zh-TW priority to start with TW, got %+v", got)
	}
}

func TestRound14BSearchMultiStepNoNegCachePoisonAndTranslateSSRF(t *testing.T) {
	// TranslateViaOpenAI blocks cloud metadata endpoints.
	if _, err := TranslateViaOpenAI(context.Background(), "http://169.254.169.254/latest/meta-data", "sk-test", "gpt-4o-mini", "", "Hello", "title"); err == nil {
		t.Fatal("expected TranslateViaOpenAI to reject cloud metadata SSRF URL")
	}

	// SearchTMDBMultiStepErr returns error if step 1 is empty 200 and step 2 is 502.
	step := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		step++
		if step == 1 {
			_ = json.NewEncoder(w).Encode(map[string]any{"results": []any{}})
			return
		}
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()

	oldBase := tmdbAPIBase
	tmdbAPIBase = srv.URL
	defer func() { tmdbAPIBase = oldBase }()
	_, ok, err := SearchTMDBMultiStepErr(context.Background(), "key", "zh-CN", "", "movie", "无此片名", "FallbackEng", "2024")
	if ok || err == nil {
		t.Fatalf("expected SearchTMDBMultiStepErr to return error on partial 502, got ok=%v err=%v", ok, err)
	}
}

func TestRound14BFnosEmojiJSONAndPathMappingAndAudit(t *testing.T) {
	// 1. NotifyFnosRefresh sends valid JSON for emoji path and does NOT hijack server host.
	var receivedPath string
	var invalidJSON bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]string
		if json.Unmarshal(raw, &body) != nil {
			invalidJSON = true
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		receivedPath = body["path"]
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	ResetFnosRefreshCache()
	err := NotifyFnosRefresh(
		context.Background(),
		ResolvedPlugin{ID: "ext_fnos", Enabled: true, Config: map[string]any{"host": "http://127.0.0.1:1", "debounce": 0}},
		store.MediaServer{ID: "fn1", Name: "FN", Type: "fnos", Host: srv.URL, APIKey: "tok"},
		"/strm/🎬 电影",
	)
	if err != nil || invalidJSON || receivedPath != "/strm/🎬 电影" {
		t.Fatalf("expected valid emoji JSON hitting srv.URL, got err=%v invalidJSON=%v path=%q", err, invalidJSON, receivedPath)
	}

	// 2. resolveMediaRefreshPath maps exact root "/" and Windows drive separators cleanly.
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "r14b.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	st, _ := db.SaveStorage(store.Storage{Name: "L", DriverType: "local", Config: store.StorageConfig{RootPath: dir}, Enabled: true})
	mw := store.DefaultMediaWarpSettings()
	mw.PathMappings = []store.PathMapping{
		{StorageID: st.ID, StoragePrefix: "/strm", ServerPrefix: "/"},
	}
	_ = db.SaveMediaWarpSettings(mw)
	runner := NewRunner(db, nil)
	if got := runner.resolveMediaRefreshPath(st.ID, "/strm"); got != "/" {
		t.Fatalf("expected exact /strm -> /, got %q", got)
	}
	if got := joinMappedServerPath(`Z:\Media\`, "/电影/A.mkv"); got != `Z:\Media\电影\A.mkv` {
		t.Fatalf("expected clean Windows path, got %q", got)
	}

	// 3. AuditLocalLibraryScoped flags empty-host http:// and dir target as DEAD_LINK without false MISSING.
	lib := filepath.Join(dir, "lib")
	showDir := filepath.Join(lib, "Demo (2024)", "Season 01")
	subDir := filepath.Join(lib, "sub_dir_target")
	if err := os.MkdirAll(showDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(showDir, "Demo.S01E01.strm"), []byte("https://example.com/e1.mkv"), 0o644)
	_ = os.WriteFile(filepath.Join(showDir, "Demo.S01E05.strm"), []byte("http://"), 0o644)
	_ = os.WriteFile(filepath.Join(lib, "dir_bad.2024.strm"), []byte(subDir), 0o644)

	assets, stats, err := AuditLocalLibrary(db, lib)
	if err != nil {
		t.Fatal(err)
	}
	if stats["deadLink"] != 2 {
		t.Fatalf("expected 2 deadLinks (http:// and dir target), got stats=%+v assets=%+v", stats, assets)
	}
	if stats["missing"] != 0 {
		t.Fatalf("expected DEAD_LINK S01E05 not to fabricate MISSING episodes, got stats=%+v", stats)
	}

	// 4. inferTitleFromRelPath skips generic outer category when season subdir exists and strips explicit ID tags.
	if got := inferTitleFromRelPath("Show [tmdbid=12345]/Season 01/01.mkv"); got != "Show" {
		t.Fatalf("expected stripped explicit ID tag 'Show', got %q", got)
	}
	if got := inferTitleFromRelPath("Movies/剧集/Season 01/01.mkv"); got != "Movies" {
		t.Fatalf("expected outer parent when generic dir wraps Season 01, got %q", got)
	}

	// 5. Invalid proxy URL fails closed instead of silently returning direct client.
	badClient := metadataHTTPClientWithTimeout("socks://127.0.0.1:7890", 0, map[string]*http.Client{}, &[]string{})
	badReq, _ := http.NewRequest(http.MethodGet, "https://example.com", bytes.NewReader(nil))
	if _, err := badClient.Do(badReq); err == nil || !strings.Contains(err.Error(), "代理") {
		t.Fatalf("expected fail-closed proxy error, got %v", err)
	}
}

// --- merged from round15b_meta_sched_test.go ---

func TestRound15B_IsCloudMetadataHost(t *testing.T) {
	blocked := []string{
		"169.254.169.254",
		"169.254.1.2",
		"100.100.100.200",
		"0.0.0.0",
		"0.1.2.3",
		"::",
		"fe80::1",
		"fe80::1%eth0",
		"fd00:ec2::254",
		"[fd00:ec2::254]",
		"::ffff:169.254.169.254",
		"metadata.google.internal",
		"metadata.google.internal.",
		"metadata.goog",
		"metadata.goog.",
		"metadata.azure.com",
		"metadata.azure.com.",
	}
	for _, h := range blocked {
		if !isCloudMetadataHost(h) {
			t.Fatalf("expected %q to be blocked as cloud metadata host", h)
		}
	}
	allowed := []string{
		"127.0.0.1",
		"::1",
		"192.168.31.233",
		"10.0.0.5",
		"api.openai.com",
	}
	for _, h := range allowed {
		if isCloudMetadataHost(h) {
			t.Fatalf("expected %q to be allowed", h)
		}
	}
}

func TestRound15B_NotifyFnosRefresh_MultiInstanceTokenIsolation(t *testing.T) {
	var mu sync.Mutex
	var gotAuth []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotAuth = append(gotAuth, r.Header.Get("Authorization"))
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	fnosPlugin := ResolvedPlugin{
		Enabled: true,
		Config: map[string]any{
			"host":     "http://127.0.0.1:9999",
			"token":    "global-stale-token",
			"debounce": 0,
		},
	}
	fb := store.MediaServer{
		ID:     "fnos-2",
		Type:   "fnos",
		Host:   srv.URL,
		APIKey: "instance-own-token",
	}
	if err := NotifyFnosRefresh(context.Background(), fnosPlugin, fb, "/movies"); err != nil {
		t.Fatalf("NotifyFnosRefresh failed: %v", err)
	}
	mu.Lock()
	firstAuth := append([]string(nil), gotAuth...)
	mu.Unlock()
	if len(firstAuth) != 1 || firstAuth[0] != "Bearer instance-own-token" {
		t.Fatalf("expected instance token, got %v", firstAuth)
	}

	// Instance with empty APIKey on different host must NOT inherit global token from another host.
	fbNoKey := store.MediaServer{
		ID:   "fnos-3",
		Type: "fnos",
		Host: srv.URL,
	}
	if err := NotifyFnosRefresh(context.Background(), fnosPlugin, fbNoKey, "/tv"); err != nil {
		t.Fatalf("NotifyFnosRefresh empty key failed: %v", err)
	}
	mu.Lock()
	secondAuth := append([]string(nil), gotAuth...)
	mu.Unlock()
	if len(secondAuth) != 2 || secondAuth[1] != "" {
		t.Fatalf("expected empty Authorization header for mismatched host, got %v", secondAuth)
	}
}

func TestRound15B_SchedulerReloadTimeoutKeepsCronCancel(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "sched.db")
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	s := NewScheduler(db, NewRunner(db, nil))
	s.started = true
	_, cronCancel := context.WithCancel(context.Background())
	s.cronCancel = cronCancel
	var wg sync.WaitGroup
	wg.Add(1)
	s.watchWG = &wg
	done := make(chan struct{})
	s.watchCancel = func() { /* intentionally hold wg past 3s timeout */ }

	err = s.Reload()
	if err == nil || !strings.Contains(err.Error(), "尚未排空") {
		wg.Done()
		t.Fatalf("expected drain timeout error, got %v", err)
	}

	s.mu.Lock()
	hasCancel := s.cronCancel != nil
	s.mu.Unlock()
	if !hasCancel {
		wg.Done()
		t.Fatalf("expected s.cronCancel to remain set after Reload timeout")
	}

	// Now simulate Stop/Pause cleanup releasing watchWG cleanly.
	s.mu.Lock()
	s.stopped = true
	s.mu.Unlock()
	wg.Done()
	close(done)
	<-done
}

func TestRound15B_ScrapeProtectsUnsafeXML(t *testing.T) {
	tmp := t.TempDir()
	db, err := store.Open(filepath.Join(tmp, "meta.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	movieDir := filepath.Join(tmp, "media", "TestMovie (2024)")
	if err := os.MkdirAll(movieDir, 0o755); err != nil {
		t.Fatal(err)
	}
	videoPath := filepath.Join(movieDir, "TestMovie.2024.mkv")
	if err := os.WriteFile(videoPath, []byte("fake"), 0o644); err != nil {
		t.Fatal(err)
	}
	nfoPath := filepath.Join(movieDir, "TestMovie.2024.nfo")
	unsafeContent := "<?xml version=\"1.0\" encoding=\"GBK\"?><movie><title>Locked</title><lockdata>true</lockdata></movie>"
	if err := os.WriteFile(nfoPath, []byte(unsafeContent), 0o644); err != nil {
		t.Fatal(err)
	}

	drv := storage.NewLocalDriver(filepath.Join(tmp, "media"), false, "")
	oldTMDB := tmdbAPIBase
	defer func() { tmdbAPIBase = oldTMDB }()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[{"id":123,"title":"NewTitle","release_date":"2024-01-01"}]}`))
	}))
	defer ts.Close()
	tmdbAPIBase = ts.URL

	cfg := map[string]any{
		"keepExisting": false,
		"writeNfo":     true,
		"dlPoster":     false,
		"dlFanart":     false,
		"dlLogo":       false,
		"source":       "tmdb",
		"tmdbApiKey":   "dummy-key",
	}
	_, skipCnt, _ := RunMetadataScrape(context.Background(), db, drv, "/", drv, "/", store.SystemSettings{}, cfg, store.FilterOptions{}, ResolvedPlugin{}, nil)
	if skipCnt < 1 {
		t.Fatalf("expected UnsafeXML NFO to be skipped, got skipCnt=%d", skipCnt)
	}
	got, err := os.ReadFile(nfoPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != unsafeContent {
		t.Fatalf("UnsafeXML NFO was overwritten! got=%q", string(got))
	}
}

func TestRound15B_ZhAIFailSingleCountAndEpNegCacheKey(t *testing.T) {
	tmp := t.TempDir()
	db, err := store.Open(filepath.Join(tmp, "zh.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	showDir := filepath.Join(tmp, "media", "ShowA", "Season 01")
	if err := os.MkdirAll(showDir, 0o755); err != nil {
		t.Fatal(err)
	}
	epNFO := filepath.Join(showDir, "ShowA.S01E01.nfo")
	epXML := `<?xml version="1.0" encoding="UTF-8"?>
<episodedetails>
  <title>Hello World</title>
  <plot>This is an English plot description long enough.</plot>
  <tagline>A cool tagline</tagline>
  <season>1</season>
  <episode>1</episode>
</episodedetails>`
	if err := os.WriteFile(epNFO, []byte(epXML), 0o644); err != nil {
		t.Fatal(err)
	}

	aiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer aiSrv.Close()

	drv := storage.NewLocalDriver(filepath.Join(tmp, "media"), false, "")
	cfg := map[string]any{
		"onlyNonChinese":   true,
		"translateTitle":   true,
		"translatePlot":    true,
		"translateTagline": true,
		"translateGenre":   false,
		"fallbackBangumi":  false,
		"aiFallback":       true,
		"aiBaseUrl":        aiSrv.URL,
		"aiApiKey":         "k-test",
		"aiModel":          "gpt-4o-mini",
	}
	updated, skipped, failed := RunMetadataZhWithDBFiltered(context.Background(), db, drv, "/", store.SystemSettings{}, cfg, store.FilterOptions{}, ResolvedPlugin{}, nil)
	if updated != 0 || skipped != 0 || failed != 1 {
		t.Fatalf("expected updated=0 skipped=0 failed=1 for single failing NFO, got updated=%d skipped=%d failed=%d", updated, skipped, failed)
	}
}

// --- merged from round16_meta_test.go ---

func TestRound16MetadataDeepFixes(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "r16.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// 1. localizeGenresInXML skips XML comments and CDATA sections while translating real <genre> tags.
	xmlIn := []byte(`<?xml version="1.0"?><movie><genre>Action</genre><!-- <genre>Action</genre> --><![CDATA[<genre>Drama</genre>]]><genre>Comedy</genre></movie>`)
	xmlOut, changed := localizeGenresInXML(xmlIn)
	outStr := string(xmlOut)
	if !changed || !strings.Contains(outStr, "<genre>动作</genre>") || !strings.Contains(outStr, "<genre>喜剧</genre>") ||
		!strings.Contains(outStr, "<!-- <genre>Action</genre> -->") || !strings.Contains(outStr, "<![CDATA[<genre>Drama</genre>]]>") {
		t.Fatalf("localizeGenresInXML corrupted comment/CDATA or failed to translate: %s", outStr)
	}

	// 2. PatchNFOFields refuses structural field overwrite on multi-episode NFOs.
	multiNFO := []byte(`<episodedetails><title>Ep1</title></episodedetails><episodedetails><title>Ep2</title></episodedetails>`)
	if patched, chg := PatchNFOFields(multiNFO, map[string]string{"title": "Overwrite"}, false); chg || string(patched) != string(multiNFO) {
		t.Fatalf("PatchNFOFields mutated multi-episode NFO: chg=%v out=%s", chg, string(patched))
	}

	// Mock TMDB server
	var movieOutage atomic.Bool
	var tmdbHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tmdbHits.Add(1)
		switch r.URL.Path {
		case "/3/movie/100":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": 100, "title": "测试电影", "release_date": "2024-01-01",
				"credits": map[string]any{
					"cast": []map[string]any{
						{"id": 1, "name": "A1", "known_for_department": "Acting"},
						{"id": 2, "name": "A2", "known_for_department": "Acting"},
						{"id": 3, "name": "A3", "known_for_department": "Acting"},
					},
				},
			})
		case "/3/search/movie":
			if movieOutage.Load() {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"results": []any{}})
		case "/3/tv/200":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": 200, "name": "锁定的剧", "first_air_date": "2024-01-01",
				"aggregate_credits": map[string]any{"cast": []any{}},
			})
		case "/3/tv/200/season/1":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"season_number": 1, "name": "第 1 季",
				"episodes": []map[string]any{
					{"episode_number": 1, "name": "第一集标题", "overview": "这是一段足够长的第一集剧情简介"},
				},
			})
		case "/3/search/tv":
			_ = json.NewEncoder(w).Encode(map[string]any{"results": []any{}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	oldBase := tmdbAPIBase
	tmdbAPIBase = srv.URL
	defer func() { tmdbAPIBase = oldBase }()

	// 3. maxActors=0 returns empty actors without poisoning shared cache for maxActors=2.
	m0, err := FetchTMDBMovieFull(context.Background(), db, "k", "zh-CN", "", "original", 100, 0)
	if err != nil || len(m0.Actors) != 0 {
		t.Fatalf("expected maxActors=0 to return 0 actors, got %d err=%v", len(m0.Actors), err)
	}
	hitsBefore := tmdbHits.Load()
	m2, err := FetchTMDBMovieFull(context.Background(), db, "k", "zh-CN", "", "original", 100, 2)
	if err != nil || len(m2.Actors) != 2 || tmdbHits.Load() != hitsBefore {
		t.Fatalf("expected cached read with maxActors=2 returning 2 actors, got %d hitsDelta=%d err=%v", len(m2.Actors), tmdbHits.Load()-hitsBefore, err)
	}

	// 4. Transient 503 outage must NOT write negative cache; confirmed 200 empty DOES write negative cache.
	movieOutage.Store(true)
	_, err = resolveFullMovieMeta(context.Background(), db, "tmdb", "zh-CN", "k", "", "", "", "original", 5, MediaPathContext{Title: "OutageFilm", ChsTitle: "OutageFilm", Year: "2024"}, ParsedNFOEx{})
	if err == nil {
		t.Fatal("expected outage movie lookup to fail")
	}
	negKey := "neg:meta:movie:tmdb:outagefilm:2024:zh-cn" + metaBaseCacheSuffix(context.Background())
	if isNegCacheHit(db, negKey) {
		t.Fatal("transient 503 must NOT poison negative cache")
	}
	movieOutage.Store(false)
	_, _ = resolveFullMovieMeta(context.Background(), db, "tmdb", "zh-CN", "k", "", "", "", "original", 5, MediaPathContext{Title: "OutageFilm", ChsTitle: "OutageFilm", Year: "2024"}, ParsedNFOEx{})
	if !isNegCacheHit(db, negKey) {
		t.Fatal("expected genuine empty miss to populate negative cache")
	}

	// 5. Locked tvshow.nfo preserves tvshow.nfo verbatim while STILL scraping new episodes.
	lib := filepath.Join(dir, "lib")
	showDir := filepath.Join(lib, "LockedShow (2024)", "Season 01")
	if err := os.MkdirAll(showDir, 0o755); err != nil {
		t.Fatal(err)
	}
	lockedShowNFO := `<?xml version="1.0"?><tvshow><title>用户自定义剧名</title><uniqueid type="tmdb" default="true">200</uniqueid><lockdata>true</lockdata></tvshow>`
	showNFOPath := filepath.Join(lib, "LockedShow (2024)", "tvshow.nfo")
	_ = os.WriteFile(showNFOPath, []byte(lockedShowNFO), 0o644)
	_ = os.WriteFile(filepath.Join(showDir, "LockedShow.S01E01.strm"), []byte("https://cdn.example/1"), 0o644)

	drv := storage.NewLocalDriver(lib, false, "")
	sys := store.DefaultSystemSettings()
	sys.TmdbAPIKey = "k"
	okCnt, _, failCnt := RunMetadataScrape(context.Background(), db, drv, "/", drv, "/", sys, map[string]any{
		"source": "tmdb", "lang": "zh-CN", "writeNfo": true, "keepExisting": true,
		"downloadPoster": false, "downloadFanart": false, "downloadClearlogo": false,
		"downloadSeasonPoster": false, "downloadEpisodeThumb": false,
	}, store.FilterOptions{}, ResolvedPlugin{}, nil)
	if failCnt != 0 || okCnt == 0 {
		t.Fatalf("expected locked show to still scrape new episode, ok=%d fail=%d", okCnt, failCnt)
	}
	afterShow, _ := os.ReadFile(showNFOPath)
	if string(afterShow) != lockedShowNFO {
		t.Fatalf("locked tvshow.nfo was modified: %s", string(afterShow))
	}
	epNFO, err := os.ReadFile(filepath.Join(showDir, "LockedShow.S01E01.nfo"))
	if err != nil || !strings.Contains(string(epNFO), "第一集标题") {
		t.Fatalf("expected new episode NFO scraped under locked show, got err=%v content=%s", err, string(epNFO))
	}
}

// --- merged from wave_j1_nfo_test.go ---

func TestWaveJ1PatchNFOHandlesUnclosedBRAndNamespaceSelfClosing(t *testing.T) {
	// 1. Unclosed <br> inside <plot> must NOT eat </plot> or misplace inserted <outline>.
	raw := []byte("<movie>\n  <title>Interstellar</title>\n  <plot>Line 1<br>Line 2</plot>\n</movie>\n")
	out, changed := PatchNFOFields(raw, map[string]string{
		"plot":    "星际穿越",
		"outline": "太空歌剧",
	}, false)
	if !changed {
		t.Fatal("expected PatchNFOFields to report changed=true")
	}
	s := string(out)
	if !strings.Contains(s, "<plot>星际穿越</plot>") {
		t.Fatalf("missing closing </plot>, got:\n%s", s)
	}
	outlineIdx := strings.Index(s, "<outline>太空歌剧</outline>")
	movieCloseIdx := strings.Index(s, "</movie>")
	if outlineIdx < 0 || movieCloseIdx < 0 || outlineIdx > movieCloseIdx {
		t.Fatalf("outline placed outside </movie>, got:\n%s", s)
	}
	dec := xml.NewDecoder(bytes.NewReader(out))
	dec.Strict = true
	for {
		_, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("patched NFO failed Strict XML parse: %v\n%s", err, s)
		}
	}

	// 2. Namespaced self-closing tag <n:plot/> must preserve prefix in </n:plot>.
	nsRaw := []byte(`<movie xmlns:n="urn:x"><n:plot/></movie>`)
	nsOut, nsChanged := replaceDirectXMLTag(nsRaw, "plot", "测试简介")
	if !nsChanged || !strings.Contains(string(nsOut), "<n:plot>测试简介</n:plot>") {
		t.Fatalf("expected <n:plot>测试简介</n:plot>, got changed=%v out=%s", nsChanged, string(nsOut))
	}
}

func TestWaveJ1LockdataRespectedOnOverwriteScrape(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	lib := filepath.Join(dir, "lib")
	mk := func(rel, body string) string {
		p := filepath.Join(lib, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}

	mk("Movies/Dune (2021)/Dune (2021).mkv", "m")
	lockedMovie := `<movie><title>手锁电影</title><lockdata>true</lockdata></movie>`
	mNFO := mk("Movies/Dune (2021)/Dune (2021).nfo", lockedMovie)

	mk("TV/Show (2023)/Season 01/Show.S01E01.mkv", "e")
	lockedShow := `<tvshow><title>手锁剧集</title><tmdbid>123</tmdbid><lockdata>true</lockdata></tvshow>`
	lockedSeason := `<season><title>手锁季</title><seasonnumber>1</seasonnumber><lockdata>true</lockdata></season>`
	lockedEp := `<episodedetails><title>手锁单集</title><season>1</season><episode>1</episode><lockdata>true</lockdata></episodedetails>`
	tvNFO := mk("TV/Show (2023)/tvshow.nfo", lockedShow)
	sNFO := mk("TV/Show (2023)/Season 01/season.nfo", lockedSeason)
	eNFO := mk("TV/Show (2023)/Season 01/Show.S01E01.nfo", lockedEp)

	drv := storage.NewLocalDriver(lib, false, "")
	sys := store.DefaultSystemSettings()
	cfg := map[string]any{
		"source":          "tmdb",
		"keepExisting":    false,
		"writeNfo":        true,
		"downloadPoster":  false,
		"downloadFanart":  false,
		"downloadLogo":    false,
		"downloadEpThumb": false,
	}
	_, _, _ = RunMetadataScrape(context.Background(), db, drv, "/", drv, "/", sys, cfg, store.FilterOptions{}, ResolvedPlugin{}, nil)

	for _, tc := range []struct{ path, want string }{
		{mNFO, lockedMovie},
		{tvNFO, lockedShow},
		{sNFO, lockedSeason},
		{eNFO, lockedEp},
	} {
		got, err := os.ReadFile(tc.path)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != tc.want {
			t.Fatalf("locked NFO %s was overwritten!\nwant: %s\ngot:  %s", tc.path, tc.want, string(got))
		}
	}
}

func TestWaveJ1NFOCompatMultiEpNoAIAndCDATA(t *testing.T) {
	// 1. FormatStandardNFO for TV episode must NOT pollute with ShowTMDBID.
	epNFO := FormatStandardNFO(MediaIdentifyResult{
		Provider:  "tmdb",
		MediaType: "tv",
		TMDBID:    209867,
		Title:     "葬送的芙莉莲",
	}, 1, 1)
	if strings.Contains(epNFO, "<tmdbid>209867</tmdbid>") {
		t.Fatalf("FormatStandardNFO polluted episode NFO with show TMDBID:\n%s", epNFO)
	}

	// 2. MarshalEpisodeNFO with only AirsAfterSeason must NOT emit <displayseason>.
	spRaw, err := MarshalEpisodeNFO(RichEpisodeMeta{
		Season:          0,
		Episode:         1,
		Title:           "OVA",
		AirsAfterSeason: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(spRaw), "<airsafter_season>1</airsafter_season>") || strings.Contains(string(spRaw), "<displayseason>") {
		t.Fatalf("expected airsafter_season without displayseason, got:\n%s", string(spRaw))
	}

	// 3. MarshalTVShowNFO includes <episodeguide>.
	tvRaw, err := MarshalTVShowNFO(RichMediaMeta{Title: "Frieren", TMDBID: 209867})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(tvRaw), "<episodeguide>") {
		t.Fatalf("expected <episodeguide> in tvshow NFO, got:\n%s", string(tvRaw))
	}

	// 4. <genre><![CDATA[Action]]></genre> translates cleanly.
	gRaw := []byte(`<movie><title>T</title><genre><![CDATA[Action]]></genre></movie>`)
	gOut, gChanged := PatchNFOFields(gRaw, nil, true)
	if !gChanged || !strings.Contains(string(gOut), "<genre>动作</genre>") {
		t.Fatalf("expected CDATA genre translated to 动作, got changed=%v out=%s", gChanged, string(gOut))
	}

	// 5. Multi-episode NFO must trigger ZERO AI requests during RunMetadataZhWithDBFiltered.
	var aiHits atomic.Int32
	aiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		aiHits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"不应该调用"}}]}`))
	}))
	defer aiSrv.Close()

	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib := filepath.Join(dir, "lib")
	_ = os.MkdirAll(lib, 0o755)
	multiXML := `<episodedetails><title>Ep 1</title><plot>Hello</plot></episodedetails><episodedetails><title>Ep 2</title><plot>World</plot></episodedetails>`
	_ = os.WriteFile(filepath.Join(lib, "multi.nfo"), []byte(multiXML), 0o644)
	_ = os.WriteFile(filepath.Join(lib, "locked.nfo"), []byte(`<movie><title>English Title</title><lockdata>true</lockdata></movie>`), 0o644)

	drv := storage.NewLocalDriver(lib, false, "")
	sys := store.DefaultSystemSettings()
	sys.MetaAIBaseURL = aiSrv.URL
	sys.MetaAIAPIKey = "test-key"
	sys.MetaAIModel = "gpt-test"
	RunMetadataZhWithDBFiltered(context.Background(), db, drv, "/", sys, map[string]any{
		"aiFallback":     true,
		"translateTitle": true,
		"translatePlot":  true,
		"translateGenre": false,
	}, store.FilterOptions{}, ResolvedPlugin{}, nil)
	if aiHits.Load() != 0 {
		t.Fatalf("multi-episode NFO wasted %d AI API calls", aiHits.Load())
	}

	// 6. RunMetadataZh respects lockdata and XXE.
	var lookupHits atomic.Int32
	_ = os.WriteFile(filepath.Join(lib, "xxe.nfo"), []byte(`<!DOCTYPE foo [<!ENTITY xxe SYSTEM "file:///etc/passwd">]><movie><title>&xxe;</title></movie>`), 0o644)
	RunMetadataZh(context.Background(), drv, "/", sys, map[string]any{"translateTitle": true}, func(ctx context.Context, mediaType string, tmdbID int, query, year string) (MediaIdentifyResult, bool) {
		lookupHits.Add(1)
		return MediaIdentifyResult{Title: "中文覆盖", Overview: "中文简介"}, true
	})
	if lookupHits.Load() != 0 {
		t.Fatalf("expected locked/xxe/multi-ep NFOs skipped by RunMetadataZh, got %d lookups", lookupHits.Load())
	}
}

// --- merged from wave_j2_meta_test.go ---

func TestWaveJ2AnimeAndMultiEpisodeParsing(t *testing.T) {
	cases := []struct {
		name   string
		title  string
		season int
		ep     int
		epEnd  int
	}{
		{"[Nekomoe] 葬送的芙莉莲 - 01.mkv", "葬送的芙莉莲", 1, 1, 0},
		{"[ANi] 葬送的芙莉莲 - 01v2 [1080p].mkv", "葬送的芙莉莲", 1, 1, 0},
		{"[桜都字幕组] 葬送的芙莉莲 [01][1080p][简体内嵌].mkv", "葬送的芙莉莲", 1, 1, 0},
		{"葬送的芙莉莲 - 01 END.mkv", "葬送的芙莉莲", 1, 1, 0},
		{"Show.S01E01E02E03.mkv", "Show", 1, 1, 3},
		{"Show.S01E01.S01E02.S01E03.mkv", "Show", 1, 1, 3},
		{"[字幕组][S02] 鬼灭之刃 - 05 [1080p].mkv", "鬼灭之刃", 2, 5, 0},
		{"鬼灭之刃 第二季 第05集.mkv", "鬼灭之刃", 2, 5, 0},
		{"Show 2nd Season - 03.mkv", "Show", 2, 3, 0},
	}
	for _, tc := range cases {
		info := ParseMediaInfoFull(tc.name)
		if info.Season != tc.season || info.Episode != tc.ep || info.EpisodeEnd != tc.epEnd {
			t.Errorf("%q => got S%02dE%02d-E%02d (title=%q), want S%02dE%02d-E%02d (title=%q)",
				tc.name, info.Season, info.Episode, info.EpisodeEnd, info.Title, tc.season, tc.ep, tc.epEnd, tc.title)
		}
		if tc.title != "" && info.Title != tc.title {
			t.Errorf("%q => got title=%q, want %q", tc.name, info.Title, tc.title)
		}
	}
}

func TestWaveJ2SplitChsEngAndSelectBestCandidate(t *testing.T) {
	splitCases := []struct {
		in, wantChs, wantEng string
	}{
		{"Dune 沙丘", "沙丘", "Dune"},
		{"三体 3 Body Problem", "三体", "3 Body Problem"},
		{"沙丘 (Dune)", "沙丘", "Dune"},
		{"沙丘/Dune", "沙丘", "Dune"},
		{"2001太空漫游 2001 A Space Odyssey", "2001太空漫游", "2001 A Space Odyssey"},
	}
	for _, tc := range splitCases {
		c, e := SplitChsEngTitles(tc.in)
		if c != tc.wantChs || e != tc.wantEng {
			t.Errorf("SplitChsEngTitles(%q) = (%q, %q), want (%q, %q)", tc.in, c, e, tc.wantChs, tc.wantEng)
		}
	}

	// 1. Sequel year must still match original exact title (2013) over same-year spinoff (2017).
	best, ok := SelectBestCandidate([]MediaIdentifyResult{
		{Title: "进击的巨人 特别回顾", Year: "2017", Rating: "8.0"},
		{Title: "进击的巨人", Year: "2013", Rating: "8.7"},
	}, "进击的巨人", "", "2017")
	if !ok || best.Year != "2013" || best.Title != "进击的巨人" {
		t.Fatalf("expected exact 2013 series to beat 2017 spinoff, got ok=%v %+v", ok, best)
	}

	// 2. Unrelated same-year candidate must NOT displace a high-similarity candidate.
	best2, ok2 := SelectBestCandidate([]MediaIdentifyResult{
		{Title: "完全无关片", Year: "2024", Rating: "9.0"},
		{Title: "沙丘 第二部", Year: "2024", Rating: "8.5"},
	}, "沙丘：第二部", "", "2024")
	if !ok2 || !strings.Contains(best2.Title, "沙丘") {
		t.Fatalf("expected unrelated same-year title filtered out, got ok=%v %+v", ok2, best2)
	}
}

func TestWaveJ2RetryAfterBangumiPaginationAndFanartNegCache(t *testing.T) {
	now := time.Date(2026, 12, 29, 3, 0, 0, 0, time.UTC)
	if d, ok := parseRetryAfterHeader("12", now); !ok || d != 12*time.Second {
		t.Fatalf("expected 12s Retry-After, got %v %v", d, ok)
	}
	httpDate := now.Add(25 * time.Second).Format(http.TimeFormat)
	if d, ok := parseRetryAfterHeader(httpDate, now); !ok || d < 24*time.Second || d > 26*time.Second {
		t.Fatalf("expected ~25s HTTP-date Retry-After, got %v %v", d, ok)
	}

	// 429 with Retry-After: 1 must actually wait >= 900ms instead of falling back.
	var hits atomic.Int32
	srv429 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv429.Close()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, srv429.URL, nil)
	start := time.Now()
	resp, err := doMetadataHTTPWithRetry(context.Background(), srv429.Client(), req)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("unexpected retry error: %v", err)
	}
	_ = resp.Body.Close()
	if hits.Load() != 2 || elapsed < 850*time.Millisecond {
		t.Fatalf("expected 2 hits and >=850ms backoff, got hits=%d elapsed=%v", hits.Load(), elapsed)
	}

	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Bangumi episodes: total=600, ep 0 prologue, ep 12 + fractional 12.5 recap must NOT overwrite ep 12.
	oldBgmBase := bgmAPIBase
	defer func() { bgmAPIBase = oldBgmBase }()
	var legacyHits atomic.Int32
	bgmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v0/search/subjects") {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/search/subject/") {
			legacyHits.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"list":[]}`))
			return
		}
		if strings.HasPrefix(r.URL.Path, "/v0/episodes") {
			offset := 0
			_, _ = fmt.Sscanf(r.URL.Query().Get("offset"), "%d", &offset)
			var data []map[string]any
			if offset == 0 {
				data = append(data, map[string]any{"id": 1000, "type": 0, "sort": 0, "ep": 0, "name_cn": "序章"})
				data = append(data, map[string]any{"id": 1012, "type": 0, "sort": 12, "ep": 12, "name_cn": "正片第12集"})
				data = append(data, map[string]any{"id": 1125, "type": 0, "sort": 12.5, "ep": 0, "name_cn": "总集篇12.5"})
			}
			for i := 1; i <= 50; i++ {
				epNum := offset + i
				if epNum > 600 {
					break
				}
				if offset == 0 && (epNum == 12) {
					continue
				}
				data = append(data, map[string]any{"id": epNum, "type": 0, "sort": epNum, "ep": epNum, "name_cn": fmt.Sprintf("第%d话", epNum)})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"total": 600, "data": data})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer bgmSrv.Close()
	bgmAPIBase = bgmSrv.URL

	// Reset limiter pause from any previous test.
	bgmLimiter = newMetaRateLimiter(1000, 1000)

	norm, _, err := FetchBangumiEpisodes(context.Background(), db, "", "", 99999)
	if err != nil {
		t.Fatalf("FetchBangumiEpisodes failed: %v", err)
	}
	if norm[0].Title != "序章" {
		t.Fatalf("expected prologue ep 0 preserved, got %+v", norm[0])
	}
	if norm[12].Title != "正片第12集" {
		t.Fatalf("fractional 12.5 overwrote ep 12: %+v", norm[12])
	}
	if norm[550].Title != "第550话" {
		t.Fatalf("expected ep 550 fetched beyond legacy 500 cap, got %+v", norm[550])
	}
	if _, berr := IdentifyBangumi(context.Background(), "", "", "Frieren"); berr == nil || legacyHits.Load() != 0 {
		t.Fatalf("expected v0 429 to return error without hitting legacy GET, got err=%v legacyHits=%d", berr, legacyHits.Load())
	}

	// Fanart 404 negative cache.
	oldFanart := fanartAPIBase
	defer func() { fanartAPIBase = oldFanart }()
	var faHits atomic.Int32
	faSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		faHits.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer faSrv.Close()
	fanartAPIBase = faSrv.URL
	meta := RichMediaMeta{MediaType: "movie", TMDBID: 77777}
	EnrichWithFanart(context.Background(), db, "fa-key", "", "zh-CN", &meta)
	EnrichWithFanart(context.Background(), db, "fa-key", "", "zh-CN", &meta)
	if faHits.Load() != 1 {
		t.Fatalf("expected Fanart 404 negative-cached (1 hit), got %d", faHits.Load())
	}
}

func TestWaveJ2RenamePreviewDirSeasonPartAndPerDirConflict(t *testing.T) {
	// 1. DirPath season context inheritance.
	rows := ComputeRenamePreview(RenameRequest{
		DirPath:     "/Show/Season 02",
		Mode:        "meta",
		PickedTitle: "Frieren",
		Files: []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			Path string `json:"path"`
		}{
			{ID: "1", Name: "EP01.mkv", Path: "/Show/Season 02/EP01.mkv"},
		},
	})
	if len(rows) != 1 || !strings.Contains(rows[0].NewName, "S02E01") {
		t.Fatalf("expected S02E01 from DirPath season context, got %+v", rows)
	}

	// 2. PartTag preserved in meta mode (zero conflict).
	partRows := ComputeRenamePreview(RenameRequest{
		DirPath: "/Movies/Dune",
		Mode:    "meta",
		Files: []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			Path string `json:"path"`
		}{
			{ID: "1", Name: "Dune.2021.CD1.mkv", Path: "/Movies/Dune/Dune.2021.CD1.mkv"},
			{ID: "2", Name: "Dune.2021.CD2.mkv", Path: "/Movies/Dune/Dune.2021.CD2.mkv"},
		},
	})
	if partRows[0].Conflict || partRows[1].Conflict || !strings.Contains(partRows[0].NewName, "CD1") || !strings.Contains(partRows[1].NewName, "CD2") {
		t.Fatalf("expected CD1/CD2 preserved with zero conflict, got %+v", partRows)
	}

	// 3. Per-directory collision scoping (same target name in distinct subdirs is NOT a conflict).
	dirRows := ComputeRenamePreview(RenameRequest{
		DirPath: "/Movies",
		Mode:    "meta",
		Files: []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			Path string `json:"path"`
		}{
			{ID: "1", Name: "Dune.2021.mkv", Path: "/Movies/A/Dune.2021.mkv"},
			{ID: "2", Name: "Dune.2021.mkv", Path: "/Movies/B/Dune.2021.mkv"},
		},
	})
	if dirRows[0].Conflict || dirRows[1].Conflict {
		t.Fatalf("cross-directory identical target names must not conflict: %+v", dirRows)
	}

	// 4. seq mode skips excluded items without leaving number gaps.
	seqRows := ComputeRenamePreview(RenameRequest{
		DirPath:   "/Clips",
		Mode:      "seq",
		SeqPrefix: "C",
		SeqStart:  1,
		SeqStep:   1,
		SeqPad:    2,
		SkipIDs:   []string{"2"},
		Files: []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			Path string `json:"path"`
		}{
			{ID: "1", Name: "a.mkv", Path: "/Clips/a.mkv"},
			{ID: "2", Name: "b.mkv", Path: "/Clips/b.mkv"},
			{ID: "3", Name: "c.mkv", Path: "/Clips/c.mkv"},
		},
	})
	if seqRows[0].NewName != "C01.mkv" || seqRows[1].NewName != "b.mkv" || seqRows[2].NewName != "C02.mkv" {
		t.Fatalf("seq mode skipped item must not consume sequence number, got %+v", seqRows)
	}
}

// --- merged from wave_m2b_parse_meta_audit_test.go ---

func TestWaveM2B_ParseMediaTwoTierEpisodeAndFalsePositiveGuards(t *testing.T) {
	cases := []struct {
		name      string
		wantS     int
		wantE     int
		wantTitle string
	}{
		{"2024-05-12 - Show S01E05 1080p.mkv", 1, 5, ""},
		{"[Sub] Anime 2024-05-12 - 07 [1080p].mkv", 1, 7, ""},
		{"Concert - 5.1 DTS-HD.mkv", 0, 0, ""},
		{"Movie - 7.1.2024.mkv", 0, 0, ""},
		{"Dune - 2 (2024) 2160p.mkv", 0, 0, ""},
		{"Spider-Man - 2 [2004].mkv", 0, 0, ""},
		{"[S02] 葬送的芙莉莲 - 05 [1080p].mkv", 2, 5, "葬送的芙莉莲"},
		{"Show - 02 (2024) [1080p].mkv", 1, 2, "Show"},
	}
	for _, tc := range cases {
		got := ParseMediaInfoFull(tc.name)
		if got.Season != tc.wantS || got.Episode != tc.wantE {
			t.Fatalf("%q: got S%02dE%02d (title=%q), want S%02dE%02d", tc.name, got.Season, got.Episode, got.Title, tc.wantS, tc.wantE)
		}
		if tc.wantTitle != "" && got.Title != tc.wantTitle {
			t.Fatalf("%q: got title %q, want %q", tc.name, got.Title, tc.wantTitle)
		}
	}
}

func TestWaveM2B_BuildAbsoluteEpisodeMapStopsOnMissingOrEmptySeason(t *testing.T) {
	makeSeason := func(n int) RichSeasonMeta {
		eps := make(map[int]RichEpisodeMeta, n)
		for i := 1; i <= n; i++ {
			eps[i] = RichEpisodeMeta{Episode: i, Title: fmt.Sprintf("Ep %d", i)}
		}
		return RichSeasonMeta{Episodes: eps}
	}

	// 1. Season 2 fetch failure must stop before Season 3
	var warns []string
	logFn := func(level, msg string) {
		if level == "warn" {
			warns = append(warns, msg)
		}
	}
	cache1 := map[int]RichSeasonMeta{1: makeSeason(12)}
	abs1 := buildAbsoluteEpisodeMap(3, cache1, func(sn int) (RichSeasonMeta, error) {
		if sn == 2 {
			return RichSeasonMeta{}, fmt.Errorf("tmdb 503")
		}
		return makeSeason(12), nil
	}, logFn, "DemoShow")
	if len(abs1) != 12 {
		t.Fatalf("expected absMap truncated at 12 when season 2 fails, got %d (%+v)", len(abs1), abs1)
	}
	if _, exists := abs1[13]; exists {
		t.Fatal("episode 13 must not be shifted into season 3")
	}
	if len(warns) == 0 {
		t.Fatal("expected warn log when season 2 fetch fails")
	}

	// 2. Season 2 empty episodes must also stop before Season 3
	warns = nil
	cache2 := map[int]RichSeasonMeta{1: makeSeason(12)}
	abs2 := buildAbsoluteEpisodeMap(3, cache2, func(sn int) (RichSeasonMeta, error) {
		if sn == 2 {
			return RichSeasonMeta{Episodes: map[int]RichEpisodeMeta{}}, nil
		}
		return makeSeason(12), nil
	}, logFn, "DemoShow")
	if len(abs2) != 12 {
		t.Fatalf("expected absMap truncated at 12 when season 2 empty, got %d", len(abs2))
	}
	if len(warns) == 0 {
		t.Fatal("expected warn log when season 2 is empty")
	}
}

func TestWaveM2B_LibraryAuditDoesNotSkipValidUserDirs(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	libRoot := filepath.Join(dir, "library")
	files := []string{
		filepath.Join(libRoot, "Backup", "MovieA (2020)", "MovieA (2020).mkv"),
		filepath.Join(libRoot, "Stream", "Live (2022)", "Live (2022).mkv"),
		filepath.Join(libRoot, "Meta", "Doc (2021)", "Doc (2021).mkv"),
		filepath.Join(libRoot, "Disc (2020)", "BDMV", "STREAM", "00001.m2ts"),
	}
	for _, f := range files {
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte("vid"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	assets, _, err := AuditLocalLibraryScoped(context.Background(), db, libRoot, false)
	if err != nil {
		t.Fatalf("AuditLocalLibraryScoped failed: %v", err)
	}
	found := make(map[string]bool)
	for _, a := range assets {
		lp := strings.ToLower(filepath.ToSlash(a.LocalPath))
		switch {
		case strings.Contains(lp, "/backup/moviea (2020)/moviea (2020).mkv"):
			found["backup"] = true
		case strings.Contains(lp, "/stream/live (2022)/live (2022).mkv"):
			found["stream"] = true
		case strings.Contains(lp, "/meta/doc (2021)/doc (2021).mkv"):
			found["meta"] = true
		case strings.HasSuffix(lp, "/disc (2020)"):
			found["disc"] = true
		}
	}
	for _, k := range []string{"backup", "stream", "meta", "disc"} {
		if !found[k] {
			t.Fatalf("missing audited asset %q; got assets=%+v", k, assets)
		}
	}
}

// --- merged from wave_n2_meta_cleanup_test.go ---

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
	deleted, blocked := verifyOneCleanupItem(context.Background(), db, q[0].ID, time.Now().Add(time.Minute))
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
