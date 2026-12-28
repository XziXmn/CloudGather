package store

import (
	"path/filepath"
	"testing"
)

func TestWaveM2B_ReplaceMediaAssetsUnderPrefixUnicodeNoDuplicates(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	initial := []MediaAsset{
		{ID: "a1", MediaType: "tv", Title: "Élite", LocalPath: "/media/Élite/S01E01.mkv", State: "OK"},
		{ID: "a2", MediaType: "tv", Title: "Pokémon", LocalPath: "/media/Pokémon/S01E01.mkv", State: "OK"},
		{ID: "a3", MediaType: "movie", Title: "Other", LocalPath: "/media/Other/A.mkv", State: "OK"},
	}
	if err := db.ReplaceMediaAssets(initial); err != nil {
		t.Fatal(err)
	}

	// Re-audit Élite using lowercase scope prefix; old non-ASCII row must be replaced, not duplicated.
	updated := []MediaAsset{
		{ID: "a1_new", MediaType: "tv", Title: "Élite", LocalPath: "/media/Élite/S01E01.mkv", State: "OK"},
	}
	if err := db.ReplaceMediaAssetsUnderPrefix("/media/élite", updated); err != nil {
		t.Fatal(err)
	}

	stats, err := db.GetMediaAssetStats()
	if err != nil {
		t.Fatal(err)
	}
	if stats["total"] != 3 {
		t.Fatalf("expected total=3 (no duplicate for non-ASCII path), got %+v", stats)
	}
	// Replace Pokémon too using different casing
	if err := db.ReplaceMediaAssetsUnderPrefix("/media/pokémon", []MediaAsset{
		{ID: "a2_new", MediaType: "tv", Title: "Pokémon", LocalPath: "/media/Pokémon/S01E01.mkv", State: "OK"},
	}); err != nil {
		t.Fatal(err)
	}
	stats2, err := db.GetMediaAssetStats()
	if err != nil {
		t.Fatal(err)
	}
	if stats2["total"] != 3 {
		t.Fatalf("expected total=3 after Pokémon replace, got %+v", stats2)
	}
}
