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
	negKey := "neg:meta:movie:tmdb:outagefilm:2024"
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
