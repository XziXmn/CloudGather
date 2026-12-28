package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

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
