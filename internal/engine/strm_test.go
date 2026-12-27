package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestStrmProtectionManager_FiveFold(t *testing.T) {
	dir := t.TempDir()
	mgr := NewStrmProtectionManager(dir, 10, 3, 0.3)

	// 1. Incomplete scan never advances counts.
	approved, prot, _ := mgr.Process([]string{filepath.Join(dir, "a.strm")}, nil, 2, false)
	if len(approved) != 0 || prot != 0 {
		t.Fatalf("incomplete scan must not approve or advance: approved=%d prot=%d", len(approved), prot)
	}

	// 2. Over ratio (>30%) enters protection for graceScans=3.
	toDel := []string{filepath.Join(dir, "a.strm"), filepath.Join(dir, "b.strm")}
	present := []string{filepath.Join(dir, "c.strm")}
	approved, prot, _ = mgr.Process(toDel, present, 3, true)
	if len(approved) != 0 || prot != 2 {
		t.Fatalf("scan 1 should protect both: approved=%d prot=%d", len(approved), prot)
	}
	// Regression: b.strm returns and resets its counter.
	approved, prot, ret := mgr.Process([]string{filepath.Join(dir, "a.strm")}, []string{filepath.Join(dir, "b.strm"), filepath.Join(dir, "c.strm")}, 3, true)
	if len(approved) != 0 || prot != 1 || ret != 1 {
		t.Fatalf("scan 2 regression failed: approved=%d prot=%d ret=%d", len(approved), prot, ret)
	}
	// 3rd missing confirmation releases a.strm.
	approved, prot, _ = mgr.Process([]string{filepath.Join(dir, "a.strm")}, []string{filepath.Join(dir, "b.strm"), filepath.Join(dir, "c.strm")}, 3, true)
	if len(approved) != 1 || prot != 0 {
		t.Fatalf("scan 3 should release a.strm: approved=%d prot=%d", len(approved), prot)
	}
}

func TestBDMVMergeAndPlugins(t *testing.T) {
	files := []storage.Entry{
		{Name: "00001.m2ts", Path: "/Movies/Avatar/BDMV/STREAM/00001.m2ts", SizeByte: 100},
		{Name: "00002.m2ts", Path: "/Movies/Avatar/BDMV/STREAM/00002.m2ts", SizeByte: 50000},
		{Name: "Dune.mkv", Path: "/Movies/Dune.mkv", SizeByte: 1000},
	}
	merged := ProcessBDMVFiles(files)
	if len(merged) != 2 {
		t.Fatalf("expected 2 merged entries, got %d", len(merged))
	}
	foundAvatar := false
	for _, m := range merged {
		if m.Name == "Avatar.m2ts" && m.SizeByte == 50000 {
			foundAvatar = true
		}
	}
	if !foundAvatar {
		t.Fatalf("expected Avatar.m2ts with largest stream, got %+v", merged)
	}

	// 230-byte compatibility truncation preserves -poster suffix.
	longName := strings.Repeat("a", 240) + "-poster.jpg"
	fixed := SanitizeFilenameText(longName, "_", true, true)
	if len(fixed) > 230 || !strings.HasSuffix(fixed, "-poster.jpg") {
		t.Fatalf("compat truncate failed: len=%d val=%s", len(fixed), fixed)
	}

	// Keyword filter include vs exclude mode.
	excl := ResolvedPlugin{Enabled: true, Config: map[string]any{"mode": "exclude", "words": "Sample,预告"}}
	if ShouldKeepByKeywordFilter("Movie.Sample.mkv", excl, nil) {
		t.Fatalf("exclude mode should reject Sample")
	}
	incl := ResolvedPlugin{Enabled: true, Config: map[string]any{"mode": "include", "words": "4K,HDR"}}
	if !ShouldKeepByKeywordFilter("Dune.4K.mkv", incl, nil) || ShouldKeepByKeywordFilter("Dune.1080p.mkv", incl, nil) {
		t.Fatalf("include mode failed")
	}

	// Infuse ISO suffix & custom STRM name trimming.
	isoP := ResolvedPlugin{Enabled: true, Config: map[string]any{"suffix": ".iso.strm"}}
	if got := BuildStrmFilename("Blade.Runner.iso", ResolvedPlugin{}, isoP); got != "Blade.Runner.iso.strm" {
		t.Fatalf("expected Blade.Runner.iso.strm, got %s", got)
	}
	nameP := ResolvedPlugin{Enabled: true, Config: map[string]any{"pattern": "  {stem}.{ext}.strm  "}}
	if got := BuildStrmFilename("Frieren.mkv", nameP, isoP); got != "Frieren.mkv.strm" {
		t.Fatalf("expected Frieren.mkv.strm, got %s", got)
	}
}

func TestStrmGenerationModesAndPreSignRewrite(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	srcDir := filepath.Join(dir, "src")
	dstDir := filepath.Join(dir, "dst")
	_ = os.MkdirAll(filepath.Join(srcDir, "MovieA"), 0o755)
	_ = os.MkdirAll(dstDir, 0o755)
	_ = os.WriteFile(filepath.Join(srcDir, "MovieA", "Movie #1.mkv"), []byte("video"), 0o644)
	_ = os.WriteFile(filepath.Join(srcDir, "MovieA", "Movie #1.nfo"), []byte("<movie/>"), 0o644)
	_ = os.WriteFile(filepath.Join(srcDir, "MovieA", "poster.jpg"), []byte("img"), 0o644)

	srcSt, _ := db.SaveStorage(store.Storage{Name: "SRC", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: srcDir}})
	dstSt, _ := db.SaveStorage(store.Storage{Name: "DST", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: dstDir}})
	mw, _ := db.GetMediaWarpSettings()
	mw.BaseURL = "http://old.local:8086"
	mw.SignEnabled = true
	mw.SignSecret = "secret123"
	_ = db.SaveMediaWarpSettings(mw)

	rewriteP := ResolvedPlugin{ID: "ext_rewrite", Enabled: true, Config: map[string]any{"from": "old.local", "to": "new.local"}}
	entry := storage.Entry{Name: "Movie #1.mkv", Path: "/MovieA/Movie #1.mkv", FileID: "fid123"}
	srcDrv := storage.NewLocalDriver(srcDir, false, "")
	content := BuildStrmContent("path", "", "", srcSt.ID, entry, "MovieA/Movie #1.mkv", srcDrv, mw, true, rewriteP, ResolvedPlugin{})
	if !strings.Contains(content, "http://new.local:8086/play/path/") || !strings.Contains(content, "%23") || !strings.Contains(content, "sig=") {
		t.Fatalf("unexpected strm content: %s", content)
	}

	// Execute full module pipeline with sidecar sync & directory mtime writeback.
	p, err := db.SavePipeline(store.Pipeline{
		Name:       "STRM Full Test",
		Enabled:    true,
		SrcStorage: srcSt.ID,
		SrcPath:    "/",
		DstStorage: dstSt.ID,
		DstPath:    "/",
		Modules: []store.TaskModule{
			{ID: "m1", Type: "strm_gen", Enabled: true, Order: 0, Config: map[string]any{"format": "path", "structure": "tree", "updateMode": "sync", "dirTimeCheck": true, "urlEncode": true, "bdmvMerge": true}},
			{ID: "m2", Type: "sidecar_sync", Enabled: true, Order: 1, Config: map[string]any{"sub": true, "img": true, "nfo": true}},
		},
		Strm: store.StrmOptions{KeepLocalAsset: true, Sub: true, Img: true, Nfo: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	runner := NewRunner(db, nil)
	rec, err := runner.Run(context.Background(), p.ID, "test", "", false, true)
	if err != nil || rec.OK < 1 {
		entries, _ := os.ReadDir(dstDir)
		t.Fatalf("run failed: err=%v rec=%+v dstEntries=%v", err, rec, entries)
	}
	if _, err := os.Stat(filepath.Join(dstDir, "MovieA", "Movie #1.strm")); err != nil {
		var found []string
		_ = filepath.WalkDir(dstDir, func(p string, d os.DirEntry, e error) error {
			if e == nil {
				found = append(found, p)
			}
			return nil
		})
		t.Fatalf("expected Movie #1.strm to be generated: %v (dst tree: %v)", err, found)
	}
	if _, err := os.Stat(filepath.Join(dstDir, "MovieA", "poster.jpg")); err != nil {
		t.Fatalf("expected non-matching poster.jpg sidecar to be copied: %v", err)
	}
	// SmartStrm v0.0.3: same-stem nfo renamed to .(media_ext).nfo.
	if _, err := os.Stat(filepath.Join(dstDir, "MovieA", "Movie #1.(mkv).nfo")); err != nil {
		t.Fatalf("expected Movie #1.(mkv).nfo to be created: %v", err)
	}

	// Second run with dir_time_check should skip unchanged dir.
	future := time.Now().Add(time.Hour)
	_ = os.Chtimes(filepath.Join(dstDir, "MovieA"), future, future)
	p.Strm.DirTimeCheck = true
	dstDrv := storage.NewLocalDriver(dstDir, false, "")
	stats := runner.ExecuteStrmModule(context.Background(), p, &rec, srcSt.ID, srcDrv, dstSt, dstDrv, "/", "/", map[string]ResolvedPlugin{}, true, map[string]any{"nfo": true}, false, nil, false)
	if stats.PrunedDirs < 1 {
		t.Fatalf("expected dir_time_check to prune unchanged directory, got %d", stats.PrunedDirs)
	}
}

func TestIsLocalScrapedAsset(t *testing.T) {
	for _, yes := range []string{"tvshow.nfo", "poster.jpg", "Avatar-fanart.png", "Movie.zh-Hans.srt"} {
		if !IsLocalScrapedAsset(yes) {
			t.Fatalf("expected %s to be recognized as local scraped asset", yes)
		}
	}
	for _, no := range []string{"Avatar.2009.strm", "Avatar.2009.mkv"} {
		if IsLocalScrapedAsset(no) {
			t.Fatalf("expected %s NOT to be local scraped asset", no)
		}
	}
}
