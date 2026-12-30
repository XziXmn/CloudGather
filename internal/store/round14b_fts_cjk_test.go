package store

import (
	"path/filepath"
	"testing"
)

func TestRound14BFTSChineseSubstringAndSpecialChars(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "r14b_fts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if err := db.ReplaceMediaAssets([]MediaAsset{
		{ID: "a1", MediaType: "movie", Title: "流浪地球2", Year: 2023, LocalPath: "/movies/流浪地球2.mkv", State: "OK"},
		{ID: "a2", MediaType: "movie", Title: "Dune", Year: 2021, LocalPath: "/movies/Dune.mkv", State: "OK"},
	}); err != nil {
		t.Fatal(err)
	}

	got, err := db.ListMediaAssets("ALL", "地球")
	if err != nil {
		t.Fatalf("ListMediaAssets CJK failed: %v", err)
	}
	if len(got) != 1 || got[0].Title != "流浪地球2" {
		t.Fatalf("expected 1 match 流浪地球2 for query '地球', got %+v", got)
	}

	if _, err := db.ListMediaAssets("ALL", `"""`); err != nil {
		t.Fatalf("expected quotes query not to error, got %v", err)
	}
}
