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

func TestWaveJ1AuditScopeCancelAndCapPriority(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	lib := filepath.Join(dir, "lib")
	moviesDir := filepath.Join(lib, "Movies")
	tvDir := filepath.Join(lib, "TV")
	if err := os.MkdirAll(moviesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(tvDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(moviesDir, "Inception (2010).mp4"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tvDir, "Breaking Bad (2008) S01E01.mp4"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Dead STRM must rank before OK in ListMediaAssets default ordering.
	if err := os.WriteFile(filepath.Join(moviesDir, "DeadLink (2022).strm"), []byte("not-a-valid-url"), 0o644); err != nil {
		t.Fatal(err)
	}

	_, stats, err := AuditLocalLibraryContext(context.Background(), db, lib)
	if err != nil {
		t.Fatalf("full audit failed: %v", err)
	}
	if stats["total"] != 3 || stats["deadLink"] != 1 {
		t.Fatalf("unexpected full stats: %+v", stats)
	}
	listed, err := db.ListMediaAssets("", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 3 || listed[0].State != "DEAD_LINK" {
		t.Fatalf("expected DEAD_LINK sorted first, got %+v", listed)
	}

	// Subdir scoped audit must preserve TV entries.
	if err := os.WriteFile(filepath.Join(moviesDir, "Dune (2021).mp4"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := AuditLocalLibraryScoped(context.Background(), db, moviesDir, true); err != nil {
		t.Fatalf("scoped audit failed: %v", err)
	}
	after, err := db.GetMediaAssetStats()
	if err != nil {
		t.Fatal(err)
	}
	if after["total"] != 4 {
		t.Fatalf("scoped audit wiped sibling TV dir; expected total=4 got %+v", after)
	}

	// Canceled ctx must abort immediately without overwriting DB.
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := AuditLocalLibraryContext(cctx, db, lib); err == nil {
		t.Fatal("expected canceled context error")
	}
	still, _ := db.GetMediaAssetStats()
	if still["total"] != 4 {
		t.Fatalf("canceled audit must not modify DB, got %+v", still)
	}
}

func TestWaveJ1AuditThousandFilesStatsVsListLimit(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	lib := filepath.Join(dir, "big")
	if err := os.MkdirAll(lib, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 1005; i++ {
		name := fmt.Sprintf("Movie%04d (2020).mp4", i)
		if err := os.WriteFile(filepath.Join(lib, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	assets, stats, err := AuditLocalLibraryContext(context.Background(), db, lib)
	if err != nil {
		t.Fatalf("big audit failed: %v", err)
	}
	if stats["total"] != 1005 || len(assets) != 1005 {
		t.Fatalf("expected 1005 assets, got stats=%+v len=%d", stats, len(assets))
	}
	capped, err := db.ListMediaAssets("", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(capped) > 200 {
		t.Fatalf("expected ListMediaAssets capped <= 200, got %d", len(capped))
	}
}

func TestWaveJ1AuditSeasonInheritBDMVEditionsAndSTRM(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	lib := filepath.Join(dir, "media")
	mk := func(rel string, body []byte) string {
		full := filepath.Join(lib, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, body, 0o644); err != nil {
			t.Fatal(err)
		}
		return full
	}

	// 1. Season inheritance + Specials + Chinese season dir + missing E01/E02.
	mk("Show (2023)/Season 01/EP01.mkv", []byte("1"))
	mk("Show (2023)/Season 02/EP01.mkv", []byte("2"))
	mk("Show (2023)/第二季/第02集.mkv", []byte("2b"))
	mk("Show (2023)/Specials/EP01.mkv", []byte("0"))

	// Missing episode detection: E02 & E04 present => E01 & E03 missing inside GapShow/Season 01.
	mk("GapShow (2024)/Season 01/S01E02.mkv", []byte("g2"))
	mk("GapShow (2024)/Season 01/S01E04.mkv", []byte("g4"))

	// 2. BDMV collapsed to single movie asset, Extras ignored.
	mk("Dune (2021)/BDMV/STREAM/00001.m2ts", []byte("m"))
	mk("Dune (2021)/BDMV/STREAM/00002.m2ts", []byte("m"))
	mk("Dune (2021)/Extras/trailer.mkv", []byte("t"))

	// 3. Generic category dir must NOT overwrite distinct movie titles.
	mk("2024新片/沙丘.mkv", []byte("a"))
	mk("2024新片/奥本海默.mkv", []byte("b"))

	// 4. Multi-edition movies must NOT report DUPLICATE.
	mk("Blade Runner (1982) - Director's Cut.mkv", []byte("dc"))
	mk("Blade Runner (1982) - Theatrical.mkv", []byte("th"))

	// 5. STRM BOM, single-decode file:// with %20 and %25, uppercase scheme, smb://, #EXTM3U.
	realPct := mk("targets/Movie%20100%25.mkv", []byte("ok"))
	fileURL := "file:///" + strings.ReplaceAll(strings.ReplaceAll(filepath.ToSlash(realPct), "%", "%25"), " ", "%20")
	mk("strm/bom (2024).strm", append([]byte{0xEF, 0xBB, 0xBF}, []byte("http://example.com/1.mkv")...))
	mk("strm/pct (2024).strm", []byte(fileURL))
	mk("strm/upper (2024).strm", []byte("HTTPS://example.com/2.mkv"))
	mk("strm/smb (2024).strm", []byte("smb://nas/media/3.mkv"))
	mk("strm/ext (2024).strm", []byte("#EXTM3U\nhttps://example.com/4.mkv\n"))

	assets, stats, err := AuditLocalLibraryContext(context.Background(), db, lib)
	if err != nil {
		t.Fatalf("audit failed: %v", err)
	}
	if stats["duplicate"] != 0 {
		t.Fatalf("expected 0 duplicates, got stats=%+v assets=%+v", stats, assets)
	}
	if stats["deadLink"] != 0 {
		t.Fatalf("expected 0 dead links, got stats=%+v assets=%+v", stats, assets)
	}

	var bdmvCount, missingE1, missingE3 int
	for _, a := range assets {
		if strings.Contains(a.LocalPath, "STREAM") || strings.Contains(a.Title, "STREAM") {
			t.Fatalf("BDMV STREAM file leaked into assets: %+v", a)
		}
		if strings.Contains(a.LocalPath, "Extras") {
			t.Fatalf("Extras file leaked into assets: %+v", a)
		}
		if a.Title == "Dune" && a.Year == 2021 {
			bdmvCount++
		}
		if a.Title == "2024新片" {
			t.Fatalf("generic dir overwrote movie title: %+v", a)
		}
		if strings.Contains(a.LocalPath, "Show (2023)") && strings.Contains(a.LocalPath, "Specials") && a.SeasonNum != 0 {
			t.Fatalf("Specials should be SeasonNum=0, got %+v", a)
		}
		if strings.Contains(a.LocalPath, "Season 02") && a.SeasonNum != 2 {
			t.Fatalf("Season 02 should be SeasonNum=2, got %+v", a)
		}
		if strings.Contains(a.LocalPath, "第二季") && a.SeasonNum != 2 {
			t.Fatalf("第二季 should be SeasonNum=2, got %+v", a)
		}
		if a.State == "MISSING" && a.SeasonNum == 1 && a.EpisodeNum == 1 && strings.Contains(a.LocalPath, "GapShow") {
			missingE1++
		}
		if a.State == "MISSING" && a.SeasonNum == 1 && a.EpisodeNum == 3 && strings.Contains(a.LocalPath, "GapShow") {
			missingE3++
		}
	}
	if bdmvCount != 1 {
		t.Fatalf("expected exactly 1 Dune BDMV movie asset, got %d", bdmvCount)
	}
	if missingE1 != 1 || missingE3 != 1 {
		t.Fatalf("expected MISSING E01 & E03 for GapShow, got e1=%d e3=%d", missingE1, missingE3)
	}
}
