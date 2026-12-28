package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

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
