package engine

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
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
	// Single-video directory: sidecar NFO aligns with STRM stem (NOT .(mkv).nfo).
	if _, err := os.Stat(filepath.Join(dstDir, "MovieA", "Movie #1.nfo")); err != nil {
		t.Fatalf("expected Movie #1.nfo to align with single video stem: %v", err)
	}

	// VerifyBackup must be read-only and never corrupt SHA-256 hash.
	bk, err := CreateBackup(db, filepath.Join(dir, "backups"), "v2-test", "unit")
	if err != nil {
		t.Fatalf("create backup failed: %v", err)
	}
	ok1, h1, err := VerifyBackup(db, bk.ID)
	if err != nil || !ok1 {
		t.Fatalf("first verify failed: ok=%v err=%v", ok1, err)
	}
	ok2, h2, err := VerifyBackup(db, bk.ID)
	if err != nil || !ok2 || h1 != h2 {
		t.Fatalf("second verify failed (backup mutated?): ok=%v h1=%s h2=%s err=%v", ok2, h1, h2, err)
	}

	// VerifyAndDeleteCleanup blocks future due items AND blocks missing target storage.
	futureSrc := filepath.Join(srcDir, "MovieA", "Movie #1.mkv")
	futureID, _ := db.EnqueueCleanup(store.CleanupItem{
		TaskID: p.ID, Task: p.Name, File: futureSrc,
		TargetRef: "missing-storage:/x", ExpectedSize: 5,
		Due: time.Now().Add(48 * time.Hour).Format(time.RFC3339), Status: "ready",
	})
	if del, blk := VerifyAndDeleteCleanup(db, []int64{futureID}); del != 0 || blk != 1 {
		t.Fatalf("expected future cleanup blocked, got del=%d blk=%d", del, blk)
	}
	dueID, _ := db.EnqueueCleanup(store.CleanupItem{
		TaskID: p.ID, Task: p.Name, File: futureSrc,
		TargetRef: "missing-storage:/x", ExpectedSize: 5,
		Due: time.Now().Add(-time.Hour).Format(time.RFC3339), Status: "ready",
	})
	if del, blk := VerifyAndDeleteCleanup(db, []int64{dueID}); del != 0 || blk != 1 {
		t.Fatalf("expected missing-storage cleanup fail-closed blocked, got del=%d blk=%d", del, blk)
	}

	// Path-signed ISO URL works without query string.
	isoEntry := storage.Entry{Name: "Avatar.iso", Path: "/Movies/Avatar.iso", FileID: "iso99"}
	isoURL := BuildStrmContent("path", "", "", srcSt.ID, isoEntry, "Movies/Avatar.iso", srcDrv, mw, true, ResolvedPlugin{}, ResolvedPlugin{Enabled: true, Config: map[string]any{"stripSignQuery": true}})
	if !strings.Contains(isoURL, "/play/s/") || strings.Contains(isoURL, "?") || !strings.HasSuffix(isoURL, ".iso") {
		t.Fatalf("expected path-signed .iso URL without query string, got %s", isoURL)
	}

	// Second run with dir_time_check AND sync mode should prune unchanged dir AND keep its .strm files!
	future := time.Now().Add(time.Hour)
	_ = os.Chtimes(filepath.Join(dstDir, "MovieA"), future, future)
	p.Strm.DirTimeCheck = true
	p.Strm.UpdateMode = "sync"
	p.Strm.SyncDeleteCloud = true
	dstDrv := storage.NewLocalDriver(dstDir, false, "")
	stats := runner.ExecuteStrmModule(context.Background(), p, &rec, srcSt.ID, srcDrv, dstSt, dstDrv, "/", "/", map[string]ResolvedPlugin{}, true, map[string]any{"nfo": true}, false, nil, false)
	if stats.PrunedDirs < 1 {
		t.Fatalf("expected dir_time_check to prune unchanged directory, got %d", stats.PrunedDirs)
	}
	if stats.Deleted != 0 {
		t.Fatalf("pruned directory MUST NOT be deleted in sync mode, deleted=%d", stats.Deleted)
	}
	if _, err := os.Stat(filepath.Join(dstDir, "MovieA", "Movie #1.strm")); err != nil {
		t.Fatalf("expected Movie #1.strm preserved when dir pruned: %v", err)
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

type mockFlakySidecarDriver struct {
	mu       sync.Mutex
	attempts map[string]int
}

func (m *mockFlakySidecarDriver) Type() string                              { return "mock" }
func (m *mockFlakySidecarDriver) Ping(context.Context) (int64, error)       { return 1, nil }
func (m *mockFlakySidecarDriver) Mkdir(context.Context, string) error       { return nil }
func (m *mockFlakySidecarDriver) Rename(context.Context, string, string) error { return nil }
func (m *mockFlakySidecarDriver) Move(context.Context, string, string) error   { return nil }
func (m *mockFlakySidecarDriver) Remove(context.Context, []string) error       { return nil }
func (m *mockFlakySidecarDriver) Stat(context.Context, string) (storage.Entry, error) {
	return storage.Entry{}, os.ErrNotExist
}
func (m *mockFlakySidecarDriver) WriteStream(context.Context, string, int64, io.Reader, bool) (storage.Entry, error) {
	return storage.Entry{}, fmt.Errorf("read-only")
}
func (m *mockFlakySidecarDriver) ResolveDirectURL(context.Context, string, string) (string, time.Duration, error) {
	return "http://mock.local/file", time.Minute, nil
}
func (m *mockFlakySidecarDriver) List(_ context.Context, relPath string) ([]storage.Entry, error) {
	if relPath != "/" && relPath != "/Show" {
		return nil, nil
	}
	return []storage.Entry{
		{ID: "v1", FileID: "v1", Name: "Show.S01E01.mkv", Path: "/Show/Show.S01E01.mkv", SizeByte: 1024, MtimeNs: 1000, Kind: "video"},
		{ID: "s1", FileID: "s1", Name: "flaky.ass", Path: "/Show/flaky.ass", SizeByte: 19, MtimeNs: 1000, Kind: "sub"},
		{ID: "s2", FileID: "s2", Name: "broken.ass", Path: "/Show/broken.ass", SizeByte: 20, MtimeNs: 1000, Kind: "sub"},
	}, nil
}
func (m *mockFlakySidecarDriver) OpenRead(_ context.Context, relPath string) (io.ReadCloser, int64, error) {
	m.mu.Lock()
	m.attempts[relPath]++
	n := m.attempts[relPath]
	m.mu.Unlock()

	switch relPath {
	case "/Show/flaky.ass":
		if n < 3 {
			return nil, 0, fmt.Errorf("transient stream error attempt %d", n)
		}
		data := "[Script Info]\nOK=1\n"
		return io.NopCloser(strings.NewReader(data)), int64(len(data)), nil
	case "/Show/broken.ass":
		return nil, 0, &url.Error{
			Op:  "Get",
			URL: "https://cdn.example.com/download/?fid=123&at=SECRET_TOKEN",
			Err: fmt.Errorf("permanent stream error attempt %d", n),
		}
	default:
		return nil, 0, os.ErrNotExist
	}
}

func TestSyncDirSidecarsRetriesTransientStreamFailure(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	dstDir := filepath.Join(dir, "dst")
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dstSt, err := db.SaveStorage(store.Storage{
		Name: "DST", DriverType: "local", Enabled: true,
		Config: store.StorageConfig{RootPath: dstDir},
	})
	if err != nil {
		t.Fatal(err)
	}
	p, err := db.SavePipeline(store.Pipeline{
		Name: "Retry Test", Enabled: true,
		SrcStorage: "mock", SrcPath: "/Show",
		DstStorage: dstSt.ID, DstPath: "/",
		Strm: store.StrmOptions{
			Format: "path", Structure: "tree", UpdateMode: "incremental",
			Sub: true, Overwrite: true,
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	mockDrv := &mockFlakySidecarDriver{attempts: make(map[string]int)}
	dstDrv := storage.NewLocalDriver(dstDir, false, "")
	runner := NewRunner(db, nil)
	rec := store.RunRecord{ID: "run_retry_test", TaskID: p.ID, TaskName: p.Name, Status: "running", Start: time.Now().Format(time.RFC3339)}
	_ = db.CreateRun(rec)

	stats := runner.ExecuteStrmModule(
		context.Background(), p, &rec,
		"mock", mockDrv, dstSt, dstDrv,
		"/Show", "/",
		map[string]ResolvedPlugin{},
		true, map[string]any{"sub": true},
		true, nil, false,
	)

	flakyBytes, err := os.ReadFile(filepath.Join(dstDir, "flaky.ass"))
	if err != nil {
		t.Fatalf("expected flaky.ass written after retry: %v", err)
	}
	if string(flakyBytes) != "[Script Info]\nOK=1\n" {
		t.Fatalf("unexpected flaky.ass content: %q", string(flakyBytes))
	}
	if stats.ExtraSynced != 1 || stats.ExtraFailed != 1 || stats.Failed != 1 {
		t.Fatalf("unexpected stats: synced=%d extraFail=%d fail=%d", stats.ExtraSynced, stats.ExtraFailed, stats.Failed)
	}

	mockDrv.mu.Lock()
	flakyTries := mockDrv.attempts["/Show/flaky.ass"]
	brokenTries := mockDrv.attempts["/Show/broken.ass"]
	mockDrv.mu.Unlock()
	if flakyTries != 3 || brokenTries != 3 {
		t.Fatalf("expected 3 attempts each, got flaky=%d broken=%d", flakyTries, brokenTries)
	}

	logs, err := db.ListLogs(20)
	if err != nil {
		t.Fatal(err)
	}
	foundBrokenLog := false
	for _, l := range logs {
		if strings.Contains(l.Msg, "broken.ass") &&
			strings.Contains(l.Msg, "cdn.example.com") &&
			strings.Contains(l.Msg, "<redacted>") &&
			strings.Contains(l.Msg, "permanent stream error") {
			if strings.Contains(l.Msg, "SECRET_TOKEN") || strings.Contains(l.Msg, "fid=123") {
				t.Fatalf("log leaked signed query params: %s", l.Msg)
			}
			foundBrokenLog = true
			break
		}
	}
	if !foundBrokenLog {
		t.Fatalf("expected detailed redacted warning log for broken.ass, got %+v", logs)
	}
}

func TestWorkflowRuleModulesAndMetadataZhComplete(t *testing.T) {
	dir := t.TempDir()
	dstDrv := storage.NewLocalDriver(dir, false, "")
	ctx := context.Background()

	// 1. Metadata completion only fills missing NFO and never overwrites existing NFO
	_ = os.WriteFile(filepath.Join(dir, "Existing.2024.strm"), []byte("http://x/1"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "Existing.2024.nfo"), []byte("<movie><title>KeepMe</title></movie>"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "Missing.2024.strm"), []byte("http://x/2"), 0o644)

	filled, skipped, failed := RunMetadataComplete(ctx, dstDrv, "/", store.DefaultSystemSettings(), map[string]any{
		"fillNfo": true, "fillPoster": false, "fillFanart": false,
	}, func(_ context.Context, _, title, _ string) (MediaIdentifyResult, bool) {
		return MediaIdentifyResult{Title: title + " ZH", Year: "2024", MediaType: "movie"}, true
	})
	if filled != 1 || skipped != 1 || failed != 0 {
		t.Fatalf("metadata_complete mismatch: filled=%d skipped=%d failed=%d", filled, skipped, failed)
	}
	existingRaw, _ := os.ReadFile(filepath.Join(dir, "Existing.2024.nfo"))
	if !strings.Contains(string(existingRaw), "KeepMe") {
		t.Fatalf("metadata_complete must not overwrite existing NFO: %s", string(existingRaw))
	}
	missingRaw, _ := os.ReadFile(filepath.Join(dir, "Missing.2024.nfo"))
	if !strings.Contains(string(missingRaw), "Missing ZH") {
		t.Fatalf("expected filled NFO with title: %s", string(missingRaw))
	}

	// 2. Metadata localization replaces English <title>/<plot> while preserving <tmdbid> & other tags
	engNFO := `<movie><title>Dune: Part Two</title><originaltitle>Dune: Part Two</originaltitle><tmdbid>693134</tmdbid><plot>Follow the mythic journey.</plot><year>2024</year></movie>`
	_ = os.WriteFile(filepath.Join(dir, "Dune.2024.nfo"), []byte(engNFO), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "AlreadyZh.2024.nfo"), []byte(`<movie><title>沙丘</title><plot>已经汉化过</plot></movie>`), 0o644)

	upd, zhSkip, zhFail := RunMetadataZh(ctx, dstDrv, "/", store.DefaultSystemSettings(), map[string]any{
		"translateTitle": true, "translatePlot": true, "onlyNonChinese": true,
	}, func(_ context.Context, _ string, tmdbID int, _, _ string) (MediaIdentifyResult, bool) {
		if tmdbID == 693134 {
			return MediaIdentifyResult{Title: "沙丘2", Overview: "保罗·厄崔迪与弗雷曼人携手踏上复仇之路。"}, true
		}
		return MediaIdentifyResult{}, false
	})
	if upd != 1 || zhSkip != 3 || zhFail != 0 {
		t.Fatalf("metadata_zh mismatch: updated=%d skipped=%d failed=%d", upd, zhSkip, zhFail)
	}
	duneRaw, _ := os.ReadFile(filepath.Join(dir, "Dune.2024.nfo"))
	duneStr := string(duneRaw)
	if !strings.Contains(duneStr, "<title>沙丘2</title>") || !strings.Contains(duneStr, "<tmdbid>693134</tmdbid>") || !strings.Contains(duneStr, "弗雷曼人") {
		t.Fatalf("unexpected localized NFO: %s", duneStr)
	}
}
