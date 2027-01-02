package engine

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestParseVarietyPeriodsSpecialsAndDates(t *testing.T) {
	cases := []struct {
		name        string
		wantEp      int
		wantPart    string
		wantSpecial bool
		wantAirDate string
		wantSeason  int
	}{
		{name: "喜人奇妙夜 第三季 第1期上 4K.mkv", wantEp: 1, wantPart: "上", wantSeason: 3},
		{name: "喜人奇妙夜 S03 第01期(下).mp4", wantEp: 1, wantPart: "下", wantSeason: 3},
		{name: "喜人奇妙夜 第三季 先导片 4K.mkv", wantEp: 0, wantSpecial: true, wantSeason: 0},
		{name: "喜人奇妙夜 纯享版 笑点合集.mkv", wantEp: 0, wantSpecial: true, wantSeason: 0},
		{name: "喜人奇妙夜 第2期 加更版.mkv", wantEp: 2, wantSeason: 1},
		{name: "王牌对王牌 20261211 4K.mp4", wantEp: 0, wantAirDate: "2026-12-11"},
	}
	for _, tc := range cases {
		got := ParseMediaInfoFull(tc.name)
		if got.Episode != tc.wantEp {
			t.Fatalf("%q: episode got %d want %d (full=%+v)", tc.name, got.Episode, tc.wantEp, got)
		}
		if got.VarietyPart != tc.wantPart {
			t.Fatalf("%q: varietyPart got %q want %q", tc.name, got.VarietyPart, tc.wantPart)
		}
		if got.IsSpecial != tc.wantSpecial {
			t.Fatalf("%q: isSpecial got %v want %v", tc.name, got.IsSpecial, tc.wantSpecial)
		}
		if got.AirDate != tc.wantAirDate {
			t.Fatalf("%q: airDate got %q want %q", tc.name, got.AirDate, tc.wantAirDate)
		}
		if tc.wantSeason > 0 && got.Season != tc.wantSeason {
			t.Fatalf("%q: season got %d want %d", tc.name, got.Season, tc.wantSeason)
		}
	}

	// Ensure 上/下 parts of the same episode never collide during meta rename preview.
	rows := ComputeRenamePreview(RenameRequest{
		Mode:        "meta",
		PickedTitle: "喜人奇妙夜",
		PickedYear:  "2024",
		Files: []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			Path string `json:"path"`
		}{
			{ID: "1", Name: "喜人奇妙夜 第三季 第1期上.mkv", Path: "/喜人奇妙夜/喜人奇妙夜 第三季 第1期上.mkv"},
			{ID: "2", Name: "喜人奇妙夜 第三季 第1期下.mkv", Path: "/喜人奇妙夜/喜人奇妙夜 第三季 第1期下.mkv"},
		},
	})
	if len(rows) != 2 || rows[0].Conflict || rows[1].Conflict || rows[0].NewName == rows[1].NewName {
		t.Fatalf("expected non-conflicting 上/下 renamed names, got %+v", rows)
	}
	if !strings.Contains(rows[0].NewName, "S03E01 - 上") || !strings.Contains(rows[1].NewName, "S03E01 - 下") {
		t.Fatalf("expected S03E01 - 上/下 in rename preview, got %+v", rows)
	}
}

func TestIdentifyWorkForIngest_TrailingSeasonAndVarietyCategory(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/3/search/tv":
			q := r.URL.Query().Get("query")
			if q == "喜人奇妙夜" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"results": []map[string]any{
						{"id": 255001, "name": "喜人奇妙夜", "original_name": "喜人奇妙夜", "first_air_date": "2024-06-28", "vote_average": 7.5},
					},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"results": []any{}})
		case "/3/tv/255001":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":              255001,
				"name":            "喜人奇妙夜",
				"original_name":   "喜人奇妙夜",
				"first_air_date":  "2024-06-28",
				"original_language": "zh",
				"genres":          []map[string]any{{"id": 10764, "name": "真人秀"}},
			})
		case "/3/tv/255001/season/3":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":            9003,
				"season_number": 3,
				"name":          "第 3 季",
				"episodes": []map[string]any{
					{"episode_number": 1, "name": "第1期", "air_date": "2026-12-11"},
				},
			})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"results": []any{}})
		}
	}))
	defer ts.Close()

	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	ctx := WithMetaRuntimeOptions(context.Background(), MetaRuntimeOptions{TMDBAPIBase: ts.URL})
	id := IdentifyWorkForIngest(ctx, db, store.SystemSettings{
		TmdbAPIKey: "test-key",
		TmdbLang:   "zh-CN",
	}, map[string]any{}, IngestIdentifyHints{
		TitleHint:     "《喜人奇妙夜3》(2026)【更至01-02期】【4K】",
		VideoRelPaths: []string{"/tmp/喜人奇妙夜3 第1期上.mkv", "/tmp/喜人奇妙夜3 第1期下.mkv"},
	})
	if !id.Identified || id.TMDBID != 255001 || id.Category != "variety" || id.SeasonHint != 3 {
		t.Fatalf("unexpected identify result: %+v", id)
	}
	if id.CanonicalTitle != "喜人奇妙夜" {
		t.Fatalf("expected canonical title 喜人奇妙夜, got %q", id.CanonicalTitle)
	}
	if id.SeasonEpisodes[1].Aired != "2026-12-11" {
		t.Fatalf("expected season 3 ep 1 air date loaded, got %+v", id.SeasonEpisodes)
	}
}
