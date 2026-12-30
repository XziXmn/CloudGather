package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestRound8R3ParsingAndGracefulScrape(t *testing.T) {
	// 1. Hyphenated English movies must NOT be misparsed as TV episodes
	for _, fn := range []string{
		"U-571.2000.BluRay.1080p.mkv",
		"K-19.The.Widowmaker.2002.mkv",
		"Catch-22.1970.mkv",
		"T-34.2018.mkv",
	} {
		info := ParseMediaInfoFull(fn)
		if info.Episode != 0 {
			t.Fatalf("expected movie %q to have Episode=0, got S%02dE%02d", fn, info.Season, info.Episode)
		}
	}

	// 2. Chinese no-space season/EP/OVA tags
	i1 := ParseMediaInfoFull("庆余年第二季 第05集.mkv")
	if i1.Season != 2 || i1.Episode != 5 {
		t.Fatalf("expected 庆余年第二季 第05集 -> S02E05, got S%02dE%02d", i1.Season, i1.Episode)
	}
	i2 := ParseMediaInfoFull("龙门镖局EP01.mkv")
	if i2.Episode != 1 {
		t.Fatalf("expected 龙门镖局EP01 -> E01, got S%02dE%02d", i2.Season, i2.Episode)
	}
	i3 := ParseMediaInfoFull("紫罗兰永恒花园OVA01.mkv")
	if i3.Episode != 1 {
		t.Fatalf("expected 紫罗兰永恒花园OVA01 -> E01, got S%02dE%02d", i3.Season, i3.Episode)
	}

	// 3. Extensionless dotted names must not lose season/episode/title
	stem, ext := StripMediaCompoundExt("三体.S01E01")
	if stem != "三体.S01E01" || ext != "" {
		t.Fatalf("StripMediaCompoundExt stripped episode tag: stem=%q ext=%q", stem, ext)
	}
	stem2, ext2 := StripMediaCompoundExt("Dr.Strange")
	if stem2 != "Dr.Strange" || ext2 != "" {
		t.Fatalf("StripMediaCompoundExt stripped title token: stem=%q ext=%q", stem2, ext2)
	}

	// 4. SanitizeFilenameText 230-byte truncation preserves (123pan) tag
	longName := strings.Repeat("超长测试影视剧名称", 12) + "(123pan).strm"
	safe := SanitizeFilenameText(longName, "_", true, true)
	if len(safe) > 230 || !strings.HasSuffix(safe, "(123pan).strm") {
		t.Fatalf("expected <=230B ending with (123pan).strm, got len=%d name=%q", len(safe), safe)
	}

	// 5. RunMetadataScrape returns fail=0 when TMDB key is missing
	ok, sk, fail := RunMetadataScrape(context.Background(), nil, nil, "/", nil, "/", store.SystemSettings{}, map[string]any{"source": "tmdb"}, store.FilterOptions{}, ResolvedPlugin{}, nil)
	if ok != 0 || sk != 0 || fail != 0 {
		t.Fatalf("expected graceful skip (0,0,0) without TMDB key, got (%d,%d,%d)", ok, sk, fail)
	}
	ok2, sk2, fail2 := RunMetadataCompleteWithFilter(context.Background(), nil, nil, "/", store.SystemSettings{}, map[string]any{"source": "tmdb"}, store.FilterOptions{}, ResolvedPlugin{}, nil)
	if ok2 != 0 || sk2 != 0 || fail2 != 0 {
		t.Fatalf("expected graceful complete skip (0,0,0) without TMDB key, got (%d,%d,%d)", ok2, sk2, fail2)
	}
}

func TestSidecarSyncCopiesShowRootArtworkAndNFO(t *testing.T) {
	tmp := t.TempDir()
	db, err := store.Open(filepath.Join(tmp, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	srcRoot := filepath.Join(tmp, "src")
	dstRoot := filepath.Join(tmp, "dst")
	showDir := filepath.Join(srcRoot, "tv", "DemoShow")
	seasonDir := filepath.Join(showDir, "Season 01")
	if err := os.MkdirAll(seasonDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dstRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(showDir, "tvshow.nfo"), []byte("<tvshow><title>Demo</title></tvshow>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(showDir, "poster.jpg"), []byte("fakejpg"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(showDir, "unrelated.txt"), []byte("ignore"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(seasonDir, "DemoShow.S01E01.mkv"), []byte("vid"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := db.SaveStorage(store.Storage{ID: "s_src", Name: "源本地", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: srcRoot}}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SaveStorage(store.Storage{ID: "s_dst", Name: "目标本地", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: dstRoot}}); err != nil {
		t.Fatal(err)
	}

	p, err := db.SavePipeline(store.Pipeline{
		Name:       "剧集根伴随同步",
		Steps:      []string{"strm"},
		Enabled:    true,
		SrcStorage: "s_src", SrcPath: "/tv",
		DstStorage: "s_dst", DstPath: "/strm",
		Strm: store.StrmOptions{Format: "path", Structure: "tree", Overwrite: true, Img: true, Nfo: true},
	})
	if err != nil {
		t.Fatal(err)
	}

	runner := NewRunner(db, nil)
	rec, err := runner.Run(context.Background(), p.ID, "manual", "", false, true)
	if err != nil {
		t.Fatalf("run failed: %+v err=%v", rec, err)
	}
	if rec.Fail != 0 || rec.Status != "ok" {
		logs, _ := db.ListLogs(50)
		t.Fatalf("unexpected run status: %+v logs=%+v", rec, logs)
	}
	if _, err := os.Stat(filepath.Join(dstRoot, "strm", "DemoShow", "tvshow.nfo")); err != nil {
		t.Fatalf("expected show-root tvshow.nfo to be synced: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dstRoot, "strm", "DemoShow", "poster.jpg")); err != nil {
		t.Fatalf("expected show-root poster.jpg to be synced: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dstRoot, "strm", "DemoShow", "Season 01", "DemoShow.S01E01.strm")); err != nil {
		t.Fatalf("expected episode strm to exist: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dstRoot, "strm", "DemoShow", "unrelated.txt")); err == nil {
		t.Fatalf("expected unrelated.txt NOT to be synced")
	}
}
