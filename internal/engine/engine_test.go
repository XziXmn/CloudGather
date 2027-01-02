package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestComposableRunnerAndSafetyAndAuditor(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "eng.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	srcRoot := filepath.Join(dir, "src")
	midRoot := filepath.Join(dir, "mid")
	dstRoot := filepath.Join(dir, "dst")
	_ = os.MkdirAll(filepath.Join(srcRoot, "movies"), 0o755)
	_ = os.MkdirAll(midRoot, 0o755)
	_ = os.MkdirAll(dstRoot, 0o755)
	_ = os.WriteFile(filepath.Join(srcRoot, "movies", "Dune.2024.2160p.mkv"), []byte("video-bytes"), 0o644)
	_ = os.WriteFile(filepath.Join(srcRoot, "movies", "Sample.Trailer.mkv"), []byte("skip-me"), 0o644)

	_, _ = db.SaveStorage(store.Storage{ID: "s_src", Name: "源盘", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: srcRoot}})
	_, _ = db.SaveStorage(store.Storage{ID: "s_mid", Name: "云盘", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: midRoot}})
	_, _ = db.SaveStorage(store.Storage{ID: "s_dst", Name: "输出", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: dstRoot}})

	p, err := db.SavePipeline(store.Pipeline{
		Name:       "四步电影任务",
		Steps:      []string{"backup", "strm", "metadata"},
		Enabled:    true,
		SrcStorage: "s_src", SrcPath: "/movies",
		MidStorage: "s_mid", MidPath: "/cloud",
		DstStorage: "s_dst", DstPath: "/strm",
		Backup:   store.BackupOptions{WriteMode: "copy", IfMissing: true, CleanEnabled: true, CleanDays: 0},
		Strm:     store.StrmOptions{Format: "fileid", Structure: "tree", Overwrite: true},
		Metadata: store.MetadataOptions{Source: "tmdb", Lang: "zh-CN", WriteNfo: true, KeepExisting: true},
		Filter:   store.FilterOptions{SkipKeywords: []string{"Trailer"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	runner := NewRunner(db, nil)
	rec, err := runner.Run(context.Background(), p.ID, "manual", "", false, true)
	if err != nil {
		t.Fatalf("run returned error: %+v err=%v", rec, err)
	}
	// Without TMDB API key, metadata_scrape must NOT write an empty stub NFO and should skip gracefully without failing downstream steps.
	if rec.OK != 2 || rec.Fail != 0 || rec.Status != "ok" {
		t.Fatalf("unexpected run outcome without TMDB key: %+v", rec)
	}
	if _, err := os.Stat(filepath.Join(midRoot, "cloud", "Dune.2024.2160p.mkv")); err != nil {
		t.Fatalf("backup file missing: %v", err)
	}
	strmPath := filepath.Join(dstRoot, "strm", "Dune.2024.2160p.strm")
	if raw, err := os.ReadFile(strmPath); err != nil || !strings.Contains(string(raw), "/play/path/s_mid/") || !strings.Contains(string(raw), "exp=") || !strings.Contains(string(raw), "sig=") {
		t.Fatalf("strm content invalid: %q err=%v", string(raw), err)
	}
	if _, err := os.Stat(filepath.Join(dstRoot, "strm", "Dune.2024.2160p.nfo")); err == nil {
		t.Fatalf("must not write empty stub nfo without TMDB key")
	}
	if _, err := os.Stat(filepath.Join(midRoot, "cloud", "Sample.Trailer.mkv")); err == nil {
		t.Fatalf("skipped keyword file should not be backed up")
	}

	// Safety gate
	if ok, _ := CheckSafetyGate(100, 40, false, false, store.SafetyOptions{MaxDeletePct: 30, MinFileCount: 50}); ok {
		t.Fatalf("expected safety gate to block >30%% delete")
	}
	if ok, _ := CheckSafetyGate(100, 1, true, false, store.SafetyOptions{BlockOnError: true}); ok {
		t.Fatalf("expected safety gate to block on scan error")
	}

	// Cleanup verification blocks when source size changed
	cq, _ := db.ListCleanupQueue()
	if len(cq) != 1 {
		t.Fatalf("expected 1 cleanup item, got %d", len(cq))
	}
	_ = os.WriteFile(cq[0].File, []byte("modified-larger-bytes"), 0o644)
	del, blk := VerifyAndDeleteCleanup(db, []int64{cq[0].ID})
	if del != 0 || blk != 1 {
		t.Fatalf("expected blocked cleanup on size mismatch, got del=%d blk=%d", del, blk)
	}

	// Magic template + rename conflict
	out := RenderMagicTemplate("{title}{ (,year,)} - S{season:2}E{episode:2}", map[string]string{"title": "芙莉莲", "year": "2023", "season": "1", "episode": "3"})
	if out != "芙莉莲 (2023) - S01E03" {
		t.Fatalf("unexpected template output: %s", out)
	}

	// Library audit detects dead link & duplicate & missing episode
	libDir := filepath.Join(dir, "lib")
	_ = os.MkdirAll(libDir, 0o755)
	_ = os.WriteFile(filepath.Join(libDir, "Show.S01E01.1080p.strm"), []byte("https://cdn.example/1"), 0o644)
	_ = os.WriteFile(filepath.Join(libDir, "Show.S01E03.1080p.strm"), []byte("https://cdn.example/3"), 0o644)
	_ = os.WriteFile(filepath.Join(libDir, "Broken.2024.strm"), []byte(""), 0o644)
	_ = os.WriteFile(filepath.Join(libDir, "Movie.2024.1080p.mkv"), []byte("a"), 0o644)
	_ = os.WriteFile(filepath.Join(libDir, "Movie.2024.2160p.mkv"), []byte("b"), 0o644)
	_, stats, err := AuditLocalLibrary(db, libDir)
	if err != nil {
		t.Fatal(err)
	}
	if stats["deadLink"] < 1 || stats["duplicate"] < 2 || stats["missing"] < 1 {
		t.Fatalf("unexpected audit stats: %+v", stats)
	}

	// Hot backup + verify
	snap, err := CreateBackup(db, filepath.Join(dir, "backups"), "2.0.0", "test")
	if err != nil {
		t.Fatal(err)
	}
	ok, _, err := VerifyBackup(db, snap.ID)
	if err != nil || !ok {
		t.Fatalf("backup verification failed: ok=%v err=%v", ok, err)
	}

	// Sanitized diagnostics hides secrets
	diag, err := ExportDiagnostics(db, "2.0.0", dir)
	if err != nil || strings.Contains(string(diag), "mw_") {
		t.Fatalf("diagnostics must redact sign secret")
	}
}
