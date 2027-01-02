package engine

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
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
	past := time.Now().Add(-5 * time.Minute).Truncate(time.Second)
	_ = os.Chtimes(filepath.Join(srcDir, "MovieA"), past, past)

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

func (m *mockFlakySidecarDriver) Type() string                                 { return "mock" }
func (m *mockFlakySidecarDriver) Ping(context.Context) (int64, error)          { return 1, nil }
func (m *mockFlakySidecarDriver) Mkdir(context.Context, string) error          { return nil }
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

func TestRound2Regressions(t *testing.T) {
	// 1. NFO localization preserves comments, BOM, nested actor tmdbid, CDATA, and literal '$100'
	rawNFO := "\xef\xbb\xbf<?xml version=\"1.0\"?>\n<movie><!-- <title>comment</title> --><actor><tmdbid>999999</tmdbid></actor><title><![CDATA[Dune]]></title><plot>Original plot</plot><tmdbid>693134</tmdbid></movie>"
	parsed := parseNFODirectFields([]byte(rawNFO))
	if parsed.TMDBID != 693134 || parsed.Title != "Dune" {
		t.Fatalf("parseNFODirectFields mismatch: %+v", parsed)
	}
	outBytes, changed := LocalizeNFOContent([]byte(rawNFO), "沙丘", "悬赏 $100 万 & <测试>", true, true)
	outStr := string(outBytes)
	if !changed || !strings.Contains(outStr, "<!-- <title>comment</title> -->") || !strings.Contains(outStr, "悬赏 $100 万 &amp; &lt;测试&gt;") || !strings.Contains(outStr, "<tmdbid>999999</tmdbid>") {
		t.Fatalf("LocalizeNFOContent regression failed: %s", outStr)
	}

	// 2. SanitizeErrForLog strips Basic Auth, query secrets, and /play/s/ signatures
	uerr := &url.Error{Op: "Get", URL: "https://user:secret@dav.example.com/file?api_key=TMDB_KEY&sig=XYZ", Err: fmt.Errorf("timeout")}
	san := SanitizeErrForLog(uerr)
	if strings.Contains(san, "secret") || strings.Contains(san, "TMDB_KEY") || strings.Contains(san, "XYZ") {
		t.Fatalf("SanitizeErrForLog leaked secret: %s", san)
	}
	playErr := SanitizeErrForLog(fmt.Errorf("failed http://host/play/s/1770000000/SECRET_SIG/id/s1/f1"))
	if strings.Contains(playErr, "SECRET_SIG") {
		t.Fatalf("SanitizeErrForLog leaked path sig: %s", playErr)
	}

	// 3. Keyword filter keeps task blacklist even in include mode
	incl := ResolvedPlugin{Enabled: true, Config: map[string]any{"mode": "include", "words": "4K"}}
	if ShouldKeepByKeywordFilter("电影.4K.预告片.mkv", incl, []string{"预告片"}) {
		t.Fatalf("task blacklist must reject even in include mode")
	}
	if !ShouldKeepByKeywordFilter("电影.4K.mkv", incl, []string{"预告片"}) {
		t.Fatalf("expected include match to pass")
	}

	// 4. BuildStrmFilename {name} keeps extension & strips traversal
	nameP := ResolvedPlugin{Enabled: true, Config: map[string]any{"pattern": "../{name}.strm"}}
	if got := BuildStrmFilename("Dune.2024.mkv", nameP, ResolvedPlugin{}); got != ".._Dune.2024.mkv.strm" {
		t.Fatalf("unexpected BuildStrmFilename output: %s", got)
	}

	// 5. SanitizeFilenameText never exceeds limit or returns empty stem on CJK + long ext
	weird := strings.Repeat("汉", 100) + "." + strings.Repeat("x", 240)
	fixed := SanitizeFilenameText(weird, "_", true, true)
	if fixed == "" || len(fixed) > 230 {
		t.Fatalf("SanitizeFilenameText invalid boundary result: len=%d val=%q", len(fixed), fixed)
	}

	// 6. rmvb video detection
	if got := storage.DetectKind("movie.rmvb", false); got != "video" {
		t.Fatalf("expected rmvb to be video, got %s", got)
	}

	// 7. Protection manager respects MinFileCount floor for tiny libraries & cleans ghost keys
	pdir := t.TempDir()
	pm := NewStrmProtectionManager(pdir, 100, 3, 0.3)
	pm.SetMinFileCount(100)
	pm.Protected["ghost.strm"] = 2
	approved, prot, _ := pm.Process([]string{filepath.Join(pdir, "a.strm")}, []string{filepath.Join(pdir, "b.strm"), filepath.Join(pdir, "c.strm")}, 3, true)
	if len(approved) != 1 || prot != 0 {
		t.Fatalf("tiny library below MinFileCount should release deletion & purge ghost: approved=%d prot=%d", len(approved), prot)
	}
}

func TestRound2NestedDirTimeCheckAndCancelSafety(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	srcDir := filepath.Join(dir, "src")
	dstDir := filepath.Join(dir, "dst")
	season1 := filepath.Join(srcDir, "ShowA", "Season 01")
	_ = os.MkdirAll(season1, 0o755)
	_ = os.MkdirAll(dstDir, 0o755)
	_ = os.WriteFile(filepath.Join(season1, "S01E01.mkv"), []byte("ep1"), 0o644)

	srcSt, _ := db.SaveStorage(store.Storage{Name: "SRC", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: srcDir}})
	dstSt, _ := db.SaveStorage(store.Storage{Name: "DST", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: dstDir}})
	p, err := db.SavePipeline(store.Pipeline{
		Name: "Nested", Steps: []string{"strm"}, Enabled: true,
		SrcStorage: srcSt.ID, SrcPath: "/", DstStorage: dstSt.ID, DstPath: "/",
		Strm:   store.StrmOptions{Format: "path", Structure: "tree", UpdateMode: "sync", DirTimeCheck: true, KeepLocalAsset: true},
		Safety: store.SafetyOptions{Override: true, BlockOnError: true, BlockFlatConflict: true, MaxDeletePct: 30, MinFileCount: 100, GraceRuns: 3},
	})
	if err != nil {
		t.Fatal(err)
	}
	runner := NewRunner(db, nil)
	// First run creates S01E01.strm
	if rec, err := runner.Run(context.Background(), p.ID, "test", "", false, true); err != nil || rec.OK != 1 {
		t.Fatalf("first run failed: rec=%+v err=%v", rec, err)
	}
	// Add S01E02.mkv inside Season 01 without touching parent ShowA mtime
	_ = os.WriteFile(filepath.Join(season1, "S01E02.mkv"), []byte("ep2"), 0o644)
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(season1, future, future)

	if rec, err := runner.Run(context.Background(), p.ID, "test", "", false, true); err != nil || rec.OK != 1 {
		t.Fatalf("second run missed nested S01E02 due to dir_time_check pruning: rec=%+v err=%v", rec, err)
	}
	if _, err := os.Stat(filepath.Join(dstDir, "ShowA", "Season 01", "S01E02.strm")); err != nil {
		t.Fatalf("expected S01E02.strm to be generated: %v", err)
	}

	// Cancelled run must not delete existing STRMs
	cCtx, cancel := context.WithCancel(context.Background())
	cancel()
	srcDrv, _ := storage.OpenDriver(srcSt)
	dstDrv, _ := storage.OpenDriver(dstSt)
	rec := store.RunRecord{ID: "r_cancel", TaskID: p.ID, TaskName: p.Name, Status: "running"}
	st := runner.ExecuteStrmModule(cCtx, p, &rec, srcSt.ID, srcDrv, dstSt, dstDrv, "/", "/", map[string]ResolvedPlugin{}, false, nil, false, nil, false)
	if st.Deleted != 0 || st.DeletionSkipReason != "cancelled" {
		t.Fatalf("cancelled run must skip deletion: %+v", st)
	}
	if _, err := os.Stat(filepath.Join(dstDir, "ShowA", "Season 01", "S01E01.strm")); err != nil {
		t.Fatalf("cancelled run deleted S01E01.strm: %v", err)
	}
}

func TestWorkflowV2NodeIOAndPerNodeModifiers(t *testing.T) {
	dir := t.TempDir()
	srcDir := filepath.Join(dir, "src")
	midDir := filepath.Join(dir, "mid")
	dstDir := filepath.Join(dir, "dst")
	nfoDir := filepath.Join(dir, "nfo_only")
	for _, d := range []string{srcDir, midDir, dstDir, nfoDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(srcDir, "Dune.2024.mkv"), []byte("video-data"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nfoDir, "Sample.nfo"), []byte("<movie><title>Sample</title><plot>A test plot</plot></movie>"), 0o644); err != nil {
		t.Fatal(err)
	}

	db, err := store.Open(filepath.Join(dir, "wfv2.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	srcSt, _ := db.SaveStorage(store.Storage{Name: "SRC", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: srcDir}})
	midSt, _ := db.SaveStorage(store.Storage{Name: "MID", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: midDir}})
	dstSt, _ := db.SaveStorage(store.Storage{Name: "DST", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: dstDir}})
	nfoSt, _ := db.SaveStorage(store.Storage{Name: "NFO", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: nfoDir}})

	// 1. file_sync -> strm_gen (input.mode="prev") with per-node strm_rename modifier
	p, err := db.SavePipeline(store.Pipeline{
		Name:    "WFv2 Sync and Custom STRM",
		Enabled: true,
		Workflow: &store.WorkflowSpec{
			Version: 2,
			Nodes: []store.WorkflowNode{
				{
					ID:      "n_sync",
					Type:    "file_sync",
					Enabled: true,
					Input:   &store.WorkflowEndpoint{Mode: "explicit", StorageID: srcSt.ID, Path: "/"},
					Output:  &store.WorkflowEndpoint{Mode: "explicit", StorageID: midSt.ID, Path: "/"},
				},
				{
					ID:      "n_strm",
					Type:    "strm_gen",
					Enabled: true,
					Input:   &store.WorkflowEndpoint{Mode: "prev"},
					Output:  &store.WorkflowEndpoint{Mode: "explicit", StorageID: dstSt.ID, Path: "/"},
					Modifiers: []store.WorkflowModifier{
						{ID: "mod_ren", Type: "strm_rename", Enabled: true, Config: map[string]any{"pattern": "{stem}.custom.strm"}},
					},
					Config: map[string]any{"format": "path", "structure": "tree", "updateMode": "incremental"},
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	runner := NewRunner(db, nil)
	rec, err := runner.Run(context.Background(), p.ID, "test", "", false, true)
	if err != nil || rec.Fail > 0 {
		t.Fatalf("wfv2 sync+strm failed: rec=%+v err=%v", rec, err)
	}
	if _, err := os.Stat(filepath.Join(midDir, "Dune.2024.mkv")); err != nil {
		t.Fatalf("expected file_sync output in midDir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dstDir, "Dune.2024.custom.strm")); err != nil {
		t.Fatalf("expected strm_rename modifier output Dune.2024.custom.strm: %v", err)
	}

	// 2. Maintenance-only workflow metadata_complete -> metadata_zh without SrcStorage
	pMaint, err := db.SavePipeline(store.Pipeline{
		Name:    "WFv2 Target Only Maint",
		Enabled: true,
		Workflow: &store.WorkflowSpec{
			Version: 2,
			Nodes: []store.WorkflowNode{
				{
					ID:      "n_comp",
					Type:    "metadata_complete",
					Enabled: true,
					Input:   &store.WorkflowEndpoint{Mode: "explicit", StorageID: nfoSt.ID, Path: "/"},
					Output:  &store.WorkflowEndpoint{Mode: "explicit", StorageID: nfoSt.ID, Path: "/"},
				},
				{
					ID:      "n_zh",
					Type:    "metadata_zh",
					Enabled: true,
					Input:   &store.WorkflowEndpoint{Mode: "prev"},
					Output:  &store.WorkflowEndpoint{Mode: "prev"},
					Config:  map[string]any{"fallbackBangumi": false, "translateGenre": false},
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	recM, _ := runner.Run(context.Background(), pMaint.ID, "test", "", false, true)
	if strings.Contains(recM.ErrorMessage, "存储不存在") || strings.Contains(recM.Detail, "存储不存在") {
		t.Fatalf("target-only maintenance workflow must not fail due to missing SrcStorage: %+v", recM)
	}

	// 3. ListPipelines must preserve Workflow v2
	list, err := db.ListPipelines()
	if err != nil {
		t.Fatal(err)
	}
	foundWF := false
	for _, it := range list {
		if it.ID == p.ID && it.Workflow != nil && len(it.Workflow.Nodes) == 2 {
			foundWF = true
		}
	}
	if !foundWF {
		t.Fatalf("ListPipelines did not preserve Workflow v2 for pipeline %s", p.ID)
	}

	// 4. Exact sidecar matching must not delete sibling movie with year suffix
	if !isExactSidecarOfStem("Movie.nfo", "Movie") || !isExactSidecarOfStem("Movie-poster.jpg", "Movie") || !isExactSidecarOfStem("Movie.zh-hans.ass", "Movie") {
		t.Fatalf("expected exact sidecar matches for Movie")
	}
	if isExactSidecarOfStem("Movie.2024.nfo", "Movie") || isExactSidecarOfStem("Movie.2024-poster.jpg", "Movie") {
		t.Fatalf("must not treat Movie.2024.* as sidecar of Movie")
	}

	// 5. replaceDirectXMLTag must handle '>' inside quoted XML attributes without corrupting markup
	xmlIn := []byte(`<movie><title note="a>b">Old</title><plot>Hello</plot></movie>`)
	xmlOut, ok := replaceDirectXMLTag(xmlIn, "title", "New Title")
	if !ok || string(xmlOut) != `<movie><title note="a>b">New Title</title><plot>Hello</plot></movie>` {
		t.Fatalf("replaceDirectXMLTag corrupted attribute XML: ok=%v out=%s", ok, string(xmlOut))
	}

	// 6. Subpath propagation preserves subpath on explicit downstream output & skips downstream when prev failed
	subSrc := filepath.Join(srcDir, "电影", "2025")
	_ = os.MkdirAll(subSrc, 0o755)
	_ = os.WriteFile(filepath.Join(subSrc, "Avatar.2025.mkv"), []byte("av-data"), 0o644)
	recSub, err := runner.Run(context.Background(), p.ID, "webhook", "电影/2025", false, true)
	if err != nil || recSub.Fail > 0 {
		t.Fatalf("subpath wfv2 run failed: rec=%+v err=%v", recSub, err)
	}
	if _, err := os.Stat(filepath.Join(midDir, "电影", "2025", "Avatar.2025.mkv")); err != nil {
		t.Fatalf("expected subpath file_sync output under midDir/电影/2025: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dstDir, "电影", "2025", "Avatar.2025.custom.strm")); err != nil {
		t.Fatalf("expected subpath strm_gen output under dstDir/电影/2025 (no root drop): %v", err)
	}

	pFailChain, err := db.SavePipeline(store.Pipeline{
		Name:       "WFv2 Upstream Fail Skip",
		Enabled:    true,
		SrcStorage: srcSt.ID, SrcPath: "/",
		DstStorage: dstSt.ID, DstPath: "/",
		Workflow: &store.WorkflowSpec{
			Version: 2,
			Nodes: []store.WorkflowNode{
				{ID: "n1", Type: "file_sync", Enabled: true, Input: &store.WorkflowEndpoint{Mode: "explicit", StorageID: "nonexistent_st", Path: "/"}, Output: &store.WorkflowEndpoint{Mode: "explicit", StorageID: midSt.ID, Path: "/"}},
				{ID: "n2", Type: "strm_gen", Enabled: true, Input: &store.WorkflowEndpoint{Mode: "prev"}, Output: &store.WorkflowEndpoint{Mode: "explicit", StorageID: dstSt.ID, Path: "/"}},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	recFail, _ := runner.Run(context.Background(), pFailChain.ID, "test", "", false, true)
	if recFail.Fail == 0 || recFail.OK != 0 {
		t.Fatalf("downstream prev node must skip when upstream failed: %+v", recFail)
	}
}

func TestStrmRenameShortenAndCloudTag(t *testing.T) {
	ctx123 := StrmNameContext{StorageName: "123 云盘", DriverType: "pan123", RelPath: "龙门镖局/S01/video.mkv"}
	noISO := ResolvedPlugin{ID: "ext_iso", Enabled: false}
	withISO := ResolvedPlugin{ID: "ext_iso", Enabled: true, Config: map[string]any{"suffix": ".iso.strm"}}

	cases := []struct {
		name      string
		video     string
		ctx       StrmNameContext
		nameCfg   map[string]any
		isoPlugin ResolvedPlugin
		want      string
	}{
		{
			name:    "tv paren cloud",
			video:   "[高清组] 龙门镖局.Longmen.Express.2013.S01E01.2160p.WEB-DL.H265.mkv",
			ctx:     ctx123,
			nameCfg: map[string]any{"pattern": "{short}{(,cloud,)}.strm", "stripEnglishAlias": true, "maxTitleLen": "24"},
			want:    "龙门镖局S01E01(123pan).strm",
		},
		{
			name:    "tv dash cloud",
			video:   "[高清组] 龙门镖局.Longmen.Express.2013.S01E01.2160p.WEB-DL.H265.mkv",
			ctx:     ctx123,
			nameCfg: map[string]any{"pattern": "{short}{-,cloud}.strm", "stripEnglishAlias": true, "maxTitleLen": "24"},
			want:    "龙门镖局S01E01-123pan.strm",
		},
		{
			name:    "chinese ep + custom cloudLabel",
			video:   "龙门镖局 第02集 2160p.mkv",
			ctx:     StrmNameContext{StorageName: "光鸭云盘", DriverType: "guangya"},
			nameCfg: map[string]any{"pattern": "{short}{(,cloud,)}.strm", "cloudLabel": "光鸭"},
			want:    "龙门镖局S01E02(光鸭).strm",
		},
		{
			name:    "pure episode name falls back to parent dir",
			video:   "S01E03.mkv",
			ctx:     StrmNameContext{StorageName: "123 云盘", DriverType: "pan123", RelPath: "龙门镖局/Season 01/S01E03.mkv"},
			nameCfg: map[string]any{"pattern": "{short}{-,cloud}.strm"},
			want:    "龙门镖局S01E03-123pan.strm",
		},
		{
			name:    "movie omits empty se cleanly",
			video:   "沙丘2.Dune.Part.Two.2024.2160p.REMUX.mkv",
			ctx:     ctx123,
			nameCfg: map[string]any{"pattern": "{title}{(,year,)}{se}{-,cloud}.strm", "stripEnglishAlias": true},
			want:    "沙丘2(2024)-123pan.strm",
		},
		{
			name:    "maxTitleLen rune truncation",
			video:   "非常非常非常长的中文电影名称.2024.1080p.mkv",
			ctx:     ctx123,
			nameCfg: map[string]any{"pattern": "{short}{-,cloud}.strm", "maxTitleLen": "6"},
			want:    "非常非常非常-123pan.strm",
		},
		{
			name:      "iso keeps iso.strm suffix",
			video:     "阿凡达.Avatar.2009.2160p.iso",
			ctx:       ctx123,
			nameCfg:   map[string]any{"pattern": "{short}{(,cloud,)}.strm", "stripEnglishAlias": true},
			isoPlugin: withISO,
			want:      "阿凡达(123pan).iso.strm",
		},
	}

	for _, tc := range cases {
		isoP := tc.isoPlugin
		if isoP.ID == "" {
			isoP = noISO
		}
		got := BuildStrmFilenameWithContext(tc.video, tc.ctx, ResolvedPlugin{ID: "ext_name", Enabled: true, Config: tc.nameCfg}, isoP)
		if got != tc.want {
			t.Errorf("[%s] got %q, want %q", tc.name, got, tc.want)
		}
	}

	// End-to-end Runner.Run test verifying generated .strm file on disk uses shortened name + cloud label
	dir := t.TempDir()
	srcDir := filepath.Join(dir, "src")
	dstDir := filepath.Join(dir, "dst")
	_ = os.MkdirAll(srcDir, 0o755)
	_ = os.MkdirAll(dstDir, 0o755)
	_ = os.WriteFile(filepath.Join(srcDir, "[高清组] 龙门镖局.Longmen.Express.2013.S01E01.2160p.WEB-DL.H265.mkv"), []byte("v"), 0o644)

	db, err := store.Open(filepath.Join(dir, "ren.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	srcSt, _ := db.SaveStorage(store.Storage{Name: "123云盘", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: srcDir}})
	dstSt, _ := db.SaveStorage(store.Storage{Name: "STRM输出", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: dstDir}})
	p, err := db.SavePipeline(store.Pipeline{
		Name: "Shorten Test", Enabled: true,
		Workflow: &store.WorkflowSpec{
			Version: 2,
			Nodes: []store.WorkflowNode{
				{
					ID: "n_strm", Type: "strm_gen", Enabled: true,
					Input:  &store.WorkflowEndpoint{Mode: "explicit", StorageID: srcSt.ID, Path: "/"},
					Output: &store.WorkflowEndpoint{Mode: "explicit", StorageID: dstSt.ID, Path: "/"},
					Config: map[string]any{"format": "path", "structure": "tree", "updateMode": "incremental"},
					Modifiers: []store.WorkflowModifier{
						{ID: "m_ren", Type: "strm_rename", Enabled: true, Config: map[string]any{"pattern": "{short}{(,cloud,)}.strm", "cloudLabel": "123pan", "stripEnglishAlias": true, "maxTitleLen": "24"}},
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	runner := NewRunner(db, nil)
	rec, err := runner.Run(context.Background(), p.ID, "test", "", false, true)
	if err != nil || rec.OK != 1 || rec.Fail > 0 {
		t.Fatalf("runner failed: rec=%+v err=%v", rec, err)
	}
	if _, err := os.Stat(filepath.Join(dstDir, "龙门镖局S01E01(123pan).strm")); err != nil {
		t.Fatalf("expected 龙门镖局S01E01(123pan).strm on disk: %v", err)
	}
}

func TestGapFixesEndToEnd(t *testing.T) {
	dir := t.TempDir()
	srcDir := filepath.Join(dir, "src")
	midDir := filepath.Join(dir, "mid")
	dstDir := filepath.Join(dir, "dst")
	for _, d := range []string{srcDir, midDir, dstDir} {
		_ = os.MkdirAll(d, 0o755)
	}
	// Write a video + same-stem subtitle for GAP-01 & GAP-05 verification
	_ = os.WriteFile(filepath.Join(srcDir, "龙门镖局.S01E01.2160p.mkv"), []byte("video"), 0o644)
	_ = os.WriteFile(filepath.Join(srcDir, "龙门镖局.S01E01.2160p.ass"), []byte("[Script Info]\nOK=1\n"), 0o644)

	db, err := store.Open(filepath.Join(dir, "gaps.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	srcSt, _ := db.SaveStorage(store.Storage{Name: "123云盘", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: srcDir}})
	midSt, _ := db.SaveStorage(store.Storage{Name: "归档盘", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: midDir}})
	dstSt, _ := db.SaveStorage(store.Storage{Name: "STRM库", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: dstDir}})

	p, err := db.SavePipeline(store.Pipeline{
		Name: "GapCheck", Enabled: true,
		Workflow: &store.WorkflowSpec{
			Version: 2,
			Nodes: []store.WorkflowNode{
				{
					ID: "n1", Type: "file_sync", Enabled: true,
					Input:  &store.WorkflowEndpoint{Mode: "explicit", StorageID: srcSt.ID, Path: "/"},
					Output: &store.WorkflowEndpoint{Mode: "explicit", StorageID: midSt.ID, Path: "/"},
					Modifiers: []store.WorkflowModifier{
						{ID: "m_fix", Type: "filename_fix", Enabled: true, Config: map[string]any{"replace": "_", "trim": true, "compatTruncate": true}},
					},
				},
				{
					ID: "n2", Type: "strm_gen", Enabled: true,
					Input:  &store.WorkflowEndpoint{Mode: "prev"},
					Output: &store.WorkflowEndpoint{Mode: "explicit", StorageID: dstSt.ID, Path: "/"},
					Config: map[string]any{"format": "path", "structure": "tree", "updateMode": "incremental"},
					Modifiers: []store.WorkflowModifier{
						{ID: "m_sc", Type: "sidecar_sync", Enabled: true, Config: map[string]any{"sub": true, "img": true, "nfo": true}},
						{ID: "m_rn", Type: "strm_rename", Enabled: true, Config: map[string]any{"pattern": "{short}{(,cloud,)}.strm", "stripEnglishAlias": true}},
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	runner := NewRunner(db, nil)
	rec, err := runner.Run(context.Background(), p.ID, "test", "", false, true)
	if err != nil || rec.Fail > 0 {
		t.Fatalf("gap check run failed: rec=%+v err=%v", rec, err)
	}
	// Both .strm and .ass MUST share the exact shortened + cloud-tagged stem (归档盘)
	if _, err := os.Stat(filepath.Join(dstDir, "龙门镖局S01E01(归档盘).strm")); err != nil {
		t.Fatalf("expected 龙门镖局S01E01(归档盘).strm: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dstDir, "龙门镖局S01E01(归档盘).ass")); err != nil {
		t.Fatalf("GAP-05 regression: expected matching sidecar 龙门镖局S01E01(归档盘).ass: %v", err)
	}
}

func TestStrmRenameEnglishAndEdgeCases(t *testing.T) {
	ctx123 := StrmNameContext{StorageName: "123 云盘", DriverType: "pan123"}
	noISO := ResolvedPlugin{ID: "ext_iso", Enabled: false}

	cases := []struct {
		name    string
		video   string
		ctx     StrmNameContext
		nameCfg map[string]any
		want    string
	}{
		{
			name:    "english tv paren cloud",
			video:   "Breaking.Bad.S01E01.2160p.NF.WEB-DL.DDP5.1.H265-NTb.mkv",
			ctx:     ctx123,
			nameCfg: map[string]any{"pattern": "{short}{(,cloud,)}.strm", "stripEnglishAlias": true, "maxTitleLen": "24"},
			want:    "Breaking Bad S01E01(123pan).strm",
		},
		{
			name:    "english tv dash cloud",
			video:   "Breaking.Bad.S01E01.2160p.NF.WEB-DL.DDP5.1.H265-NTb.mkv",
			ctx:     ctx123,
			nameCfg: map[string]any{"pattern": "{short}{-,cloud}.strm", "stripEnglishAlias": true, "maxTitleLen": "24"},
			want:    "Breaking Bad S01E01-123pan.strm",
		},
		{
			name:    "word containing dv not chopped",
			video:   "The.Adventures.of.Tintin.2011.1080p.BluRay.x264.mkv",
			ctx:     ctx123,
			nameCfg: map[string]any{"pattern": "{short}{(,cloud,)}.strm", "stripEnglishAlias": true, "maxTitleLen": "24"},
			want:    "The Adventures of Tintin(123pan).strm",
		},
		{
			name:    "word containing dv with year template",
			video:   "The.Adventures.of.Tintin.2011.1080p.BluRay.x264.mkv",
			ctx:     ctx123,
			nameCfg: map[string]any{"pattern": "{title}{(,year,)}{se}{-,cloud}.strm", "stripEnglishAlias": true, "maxTitleLen": "24"},
			want:    "The Adventures of Tintin(2011)-123pan.strm",
		},
		{
			name:    "leading edition word Uncut preserved",
			video:   "Uncut.Gems.2019.1080p.BluRay.mkv",
			ctx:     ctx123,
			nameCfg: map[string]any{"pattern": "{title}{(,year,)}{se}{-,cloud}.strm", "stripEnglishAlias": true},
			want:    "Uncut Gems(2019)-123pan.strm",
		},
		{
			name:    "leading word It preserved",
			video:   "It.Chapter.Two.2019.2160p.UHD.BluRay.mkv",
			ctx:     ctx123,
			nameCfg: map[string]any{"pattern": "{title}{(,year,)}{se}{-,cloud}.strm", "stripEnglishAlias": true},
			want:    "It Chapter Two(2019)-123pan.strm",
		},
		{
			name:    "numeric movie Apollo 13 with year not episode",
			video:   "Apollo.13.1995.1080p.BluRay.mkv",
			ctx:     ctx123,
			nameCfg: map[string]any{"pattern": "{short}{(,cloud,)}.strm", "stripEnglishAlias": true},
			want:    "Apollo 13(123pan).strm",
		},
		{
			name:    "numeric movie Apollo 13 1080p not episode",
			video:   "Apollo 13 1080p.mkv",
			ctx:     ctx123,
			nameCfg: map[string]any{"pattern": "{short}{(,cloud,)}.strm", "stripEnglishAlias": true},
			want:    "Apollo 13(123pan).strm",
		},
		{
			name:    "title containing 2049 with release year 2017",
			video:   "Blade.Runner.2049.2017.2160p.UHD.BluRay.mkv",
			ctx:     ctx123,
			nameCfg: map[string]any{"pattern": "{title}{(,year,)}{se}{-,cloud}.strm", "stripEnglishAlias": true},
			want:    "Blade Runner 2049(2017)-123pan.strm",
		},
		{
			name:    "title containing 2049 without release year",
			video:   "Blade.Runner.2049.2160p.mkv",
			ctx:     ctx123,
			nameCfg: map[string]any{"pattern": "{short}{(,cloud,)}.strm", "stripEnglishAlias": true},
			want:    "Blade Runner 2049(123pan).strm",
		},
		{
			name:    "year title 1917 with release year 2019",
			video:   "1917.2019.2160p.UHD.BluRay.REMUX.mkv",
			ctx:     ctx123,
			nameCfg: map[string]any{"pattern": "{title}{(,year,)}{se}{-,cloud}.strm", "stripEnglishAlias": true},
			want:    "1917(2019)-123pan.strm",
		},
		{
			name:    "year title 1917 without release year",
			video:   "1917.1080p.BluRay.mkv",
			ctx:     ctx123,
			nameCfg: map[string]any{"pattern": "{short}{(,cloud,)}.strm", "stripEnglishAlias": true},
			want:    "1917(123pan).strm",
		},
		{
			name:    "year prefix title 2001 A Space Odyssey",
			video:   "2001.A.Space.Odyssey.1968.2160p.mkv",
			ctx:     ctx123,
			nameCfg: map[string]any{"pattern": "{title}{(,year,)}{se}{-,cloud}.strm", "stripEnglishAlias": true},
			want:    "2001 A Space Odyssey(1968)-123pan.strm",
		},
		{
			name:    "long english title word boundary LOTR",
			video:   "The.Lord.of.the.Rings.The.Fellowship.of.the.Ring.2001.2160p.UHD.BluRay.mkv",
			ctx:     ctx123,
			nameCfg: map[string]any{"pattern": "{short}{(,cloud,)}.strm", "stripEnglishAlias": true, "maxTitleLen": "24"},
			want:    "The Lord of the Rings(123pan).strm",
		},
		{
			name:    "long english title word boundary EEAAO",
			video:   "Everything.Everywhere.All.at.Once.2022.2160p.mkv",
			ctx:     ctx123,
			nameCfg: map[string]any{"pattern": "{short}{(,cloud,)}.strm", "stripEnglishAlias": true, "maxTitleLen": "24"},
			want:    "Everything Everywhere(123pan).strm",
		},
		{
			name:    "long english title untruncated maxTitleLen 0",
			video:   "Everything.Everywhere.All.at.Once.2022.2160p.mkv",
			ctx:     ctx123,
			nameCfg: map[string]any{"pattern": "{short}{(,cloud,)}.strm", "stripEnglishAlias": true, "maxTitleLen": "0"},
			want:    "Everything Everywhere All at Once(123pan).strm",
		},
		{
			name:    "pure episode with noise falls back to english parent dir",
			video:   "S01E01.2160p.NF.WEB-DL.mkv",
			ctx:     StrmNameContext{StorageName: "123 云盘", DriverType: "pan123", RelPath: "Breaking.Bad/Season 01/S01E01.2160p.NF.WEB-DL.mkv"},
			nameCfg: map[string]any{"pattern": "{short}{(,cloud,)}.strm", "stripEnglishAlias": true},
			want:    "Breaking Bad S01E01(123pan).strm",
		},
		{
			name:    "anime release group dash episode",
			video:   "[SubsPlease] Frieren - 01 (1080p) [ABCDEF12].mkv",
			ctx:     ctx123,
			nameCfg: map[string]any{"pattern": "{short}{(,cloud,)}.strm", "stripEnglishAlias": true},
			want:    "Frieren S01E01(123pan).strm",
		},
	}

	for _, tc := range cases {
		got := BuildStrmFilenameWithContext(tc.video, tc.ctx, ResolvedPlugin{ID: "ext_name", Enabled: true, Config: tc.nameCfg}, noISO)
		if got != tc.want {
			t.Errorf("[%s] got %q, want %q", tc.name, got, tc.want)
		}
	}

	// Verify ComputeRenamePreview meta mode benefits from improved ParseMediaInfo.
	rows := ComputeRenamePreview(RenameRequest{
		Mode: "meta",
		Files: []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			Path string `json:"path"`
		}{
			{ID: "1", Name: "The.Adventures.of.Tintin.2011.1080p.BluRay.x264.mkv", Path: "/The.Adventures.of.Tintin.2011.1080p.BluRay.x264.mkv"},
			{ID: "2", Name: "Blade.Runner.2049.2017.2160p.mkv", Path: "/Blade.Runner.2049.2017.2160p.mkv"},
			{ID: "3", Name: "1917.2019.2160p.mkv", Path: "/1917.2019.2160p.mkv"},
		},
	})
	wantMeta := []string{
		"The Adventures of Tintin (2011) [1080p].mkv",
		"Blade Runner 2049 (2017) [2160p].mkv",
		"1917 (2019) [2160p].mkv",
	}
	for i, w := range wantMeta {
		if rows[i].NewName != w {
			t.Errorf("meta rename [%d] got %q, want %q", i, rows[i].NewName, w)
		}
	}

	// End-to-end Runner.Run verifying English episode & matching .srt sidecar rename identically.
	dir := t.TempDir()
	srcDir := filepath.Join(dir, "src")
	dstDir := filepath.Join(dir, "dst")
	_ = os.MkdirAll(srcDir, 0o755)
	_ = os.MkdirAll(dstDir, 0o755)
	_ = os.WriteFile(filepath.Join(srcDir, "Breaking.Bad.S01E01.2160p.NF.WEB-DL.DDP5.1.H265-NTb.mkv"), []byte("video"), 0o644)
	_ = os.WriteFile(filepath.Join(srcDir, "Breaking.Bad.S01E01.2160p.NF.WEB-DL.DDP5.1.H265-NTb.srt"), []byte("1\n00:00:00,000 --> 00:00:01,000\nHi\n"), 0o644)

	db, err := store.Open(filepath.Join(dir, "en_ren.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	srcSt, _ := db.SaveStorage(store.Storage{Name: "123云盘", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: srcDir}})
	dstSt, _ := db.SaveStorage(store.Storage{Name: "STRM库", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: dstDir}})
	p, err := db.SavePipeline(store.Pipeline{
		Name: "EnglishShorten", Enabled: true,
		Workflow: &store.WorkflowSpec{
			Version: 2,
			Nodes: []store.WorkflowNode{
				{
					ID: "n1", Type: "strm_gen", Enabled: true,
					Input:  &store.WorkflowEndpoint{Mode: "explicit", StorageID: srcSt.ID, Path: "/"},
					Output: &store.WorkflowEndpoint{Mode: "explicit", StorageID: dstSt.ID, Path: "/"},
					Config: map[string]any{"format": "path", "structure": "tree", "updateMode": "incremental"},
					Modifiers: []store.WorkflowModifier{
						{ID: "m_sc", Type: "sidecar_sync", Enabled: true, Config: map[string]any{"sub": true, "img": true, "nfo": true}},
						{ID: "m_rn", Type: "strm_rename", Enabled: true, Config: map[string]any{"pattern": "{short}{(,cloud,)}.strm", "cloudLabel": "123pan", "stripEnglishAlias": true, "maxTitleLen": "24"}},
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	runner := NewRunner(db, nil)
	rec, err := runner.Run(context.Background(), p.ID, "test", "", false, true)
	if err != nil || rec.OK < 1 || rec.Fail > 0 {
		t.Fatalf("english runner failed: rec=%+v err=%v", rec, err)
	}
	if _, err := os.Stat(filepath.Join(dstDir, "Breaking Bad S01E01(123pan).strm")); err != nil {
		t.Fatalf("expected Breaking Bad S01E01(123pan).strm: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dstDir, "Breaking Bad S01E01(123pan).srt")); err != nil {
		t.Fatalf("expected matching English sidecar Breaking Bad S01E01(123pan).srt: %v", err)
	}
}

func TestStrmRenameCompletenessAndLinkage(t *testing.T) {
	ctx123 := StrmNameContext{StorageName: "123 云盘", DriverType: "pan123"}
	noISO := ResolvedPlugin{ID: "ext_iso", Enabled: false}
	parenCfg := map[string]any{"pattern": "{short}{(,cloud,)}.strm", "stripEnglishAlias": true, "maxTitleLen": "24"}

	// 1-4: S00 specials, multi-episode ranges, 1x01 format, Latin accented titles
	cases := []struct {
		name  string
		video string
		want  string
	}{
		{"S00E01 english special", "Breaking.Bad.S00E01.1080p.mkv", "Breaking Bad S00E01(123pan).strm"},
		{"S00E01 chinese special", "龙门镖局.S00E01.mkv", "龙门镖局S00E01(123pan).strm"},
		{"multi-ep S01E01E02", "Breaking.Bad.S01E01E02.1080p.mkv", "Breaking Bad S01E01-E02(123pan).strm"},
		{"multi-ep S01E01-E02", "Friends.S01E01-E02.mkv", "Friends S01E01-E02(123pan).strm"},
		{"multi-ep S01E01-02", "Show.S01E01-02.mkv", "Show S01E01-E02(123pan).strm"},
		{"ep followed by year not multi-ep", "Show.S01E01-2024.mkv", "Show S01E01(123pan).strm"},
		{"classic 1x01 format", "Friends.1x01.1080p.BluRay.mkv", "Friends S01E01(123pan).strm"},
		{"classic 1x01-02 range", "Friends.1x01-02.1080p.mkv", "Friends S01E01-E02(123pan).strm"},
		{"latin accent tv spacing", "Pokémon.S01E01.1080p.mkv", "Pokémon S01E01(123pan).strm"},
		{"latin accent movie", "Amélie.2001.1080p.mkv", "Amélie(123pan).strm"},
	}
	for _, tc := range cases {
		got := BuildStrmFilenameWithContext(tc.video, ctx123, ResolvedPlugin{ID: "ext_name", Enabled: true, Config: parenCfg}, noISO)
		if got != tc.want {
			t.Errorf("[%s] got %q, want %q", tc.name, got, tc.want)
		}
	}

	// Year preset must NOT glue title and se on English TV without year
	if got := BuildStrmFilenameWithContext(
		"Breaking.Bad.S01E01.2160p.NF.WEB-DL.mkv",
		ctx123,
		ResolvedPlugin{ID: "ext_name", Enabled: true, Config: map[string]any{"pattern": "{title}{(,year,)}{ ,se}{-,cloud}.strm", "stripEnglishAlias": true}},
		noISO,
	); got != "Breaking Bad S01E01-123pan.strm" {
		t.Fatalf("year preset english tv spacing mismatch: %q", got)
	}

	// 5. Same-directory multi-version disambiguation + multilingual subtitles & -poster.jpg alignment (E2E)
	dir := t.TempDir()
	srcDir := filepath.Join(dir, "src")
	dstDir := filepath.Join(dir, "dst")
	_ = os.MkdirAll(srcDir, 0o755)
	_ = os.MkdirAll(dstDir, 0o755)
	for name, body := range map[string]string{
		"Dune.2021.1080p.WEB-DL.mkv":               "v1",
		"Dune.2021.1080p.WEB-DL.zh.srt":            "zh",
		"Dune.2021.1080p.WEB-DL.en.srt":            "en",
		"Dune.2021.2160p.REMUX.mkv":                "v2",
		"Dune.2021.2160p.REMUX.zh-Hans.forced.ass": "ass",
		"Dune.2021.2160p.REMUX-poster.jpg":         "jpg",
		"Titanic.1997.CD1.1080p.mkv":               "c1",
		"Titanic.1997.CD2.1080p.mkv":               "c2",
	} {
		if err := os.WriteFile(filepath.Join(srcDir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	db, err := store.Open(filepath.Join(dir, "complete.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Verify ext_name default pattern is {short}{(,cloud,)}.strm
	extList, _ := db.ListPlugins()
	for _, pl := range extList {
		if pl.ID == "ext_name" {
			if pat, _ := pl.Config["pattern"].(string); pat != "{short}{(,cloud,)}.strm" {
				t.Fatalf("expected ext_name default pattern {short}{(,cloud,)}.strm, got %q", pat)
			}
		}
	}

	srcSt, _ := db.SaveStorage(store.Storage{Name: "123云盘", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: srcDir}})
	dstSt, _ := db.SaveStorage(store.Storage{Name: "STRM库", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: dstDir}})
	p, err := db.SavePipeline(store.Pipeline{
		Name: "MultiVersion", Enabled: true,
		Workflow: &store.WorkflowSpec{
			Version: 2,
			Nodes: []store.WorkflowNode{
				{
					ID: "n1", Type: "strm_gen", Enabled: true,
					Input:  &store.WorkflowEndpoint{Mode: "explicit", StorageID: srcSt.ID, Path: "/"},
					Output: &store.WorkflowEndpoint{Mode: "explicit", StorageID: dstSt.ID, Path: "/"},
					Config: map[string]any{"format": "path", "structure": "tree", "updateMode": "sync"},
					Modifiers: []store.WorkflowModifier{
						{ID: "m_sc", Type: "sidecar_sync", Enabled: true, Config: map[string]any{"sub": true, "img": true, "nfo": true}},
						{ID: "m_rn", Type: "strm_rename", Enabled: true, Config: map[string]any{"pattern": "{short}{(,cloud,)}.strm", "cloudLabel": "123pan", "stripEnglishAlias": true, "maxTitleLen": "24"}},
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	runner := NewRunner(db, nil)
	rec, err := runner.Run(context.Background(), p.ID, "test", "", false, true)
	if err != nil || rec.Fail > 0 {
		t.Fatalf("multi-version run failed: rec=%+v err=%v", rec, err)
	}
	expectedFiles := []string{
		"Dune [1080p](123pan).strm",
		"Dune [1080p](123pan).zh.srt",
		"Dune [1080p](123pan).en.srt",
		"Dune [2160p REMUX](123pan).strm",
		"Dune [2160p REMUX](123pan).zh-Hans.forced.ass",
		"Dune [2160p REMUX](123pan)-poster.jpg",
		"Titanic [CD1 1080p](123pan).strm",
		"Titanic [CD2 1080p](123pan).strm",
	}
	for _, fn := range expectedFiles {
		if _, err := os.Stat(filepath.Join(dstDir, fn)); err != nil {
			entries, _ := os.ReadDir(dstDir)
			var names []string
			for _, e := range entries {
				names = append(names, e.Name())
			}
			t.Fatalf("missing expected output %q (actual dir: %v): %v", fn, names, err)
		}
	}

	// Second incremental sync must create 0 new files and delete 0 files
	rec2, err := runner.Run(context.Background(), p.ID, "test", "", false, true)
	if err != nil || rec2.Fail > 0 || rec2.Skip < 4 {
		t.Fatalf("second sync run unexpected: rec=%+v err=%v", rec2, err)
	}
	for _, fn := range expectedFiles {
		if _, err := os.Stat(filepath.Join(dstDir, fn)); err != nil {
			t.Fatalf("second sync unexpectedly removed %q: %v", fn, err)
		}
	}

	// 7. Identical-tag collision falls back deterministically to (2)
	cDir := t.TempDir()
	cSrc := filepath.Join(cDir, "src")
	cDst := filepath.Join(cDir, "dst")
	_ = os.MkdirAll(filepath.Join(cSrc, "a"), 0o755)
	_ = os.MkdirAll(filepath.Join(cSrc, "b"), 0o755)
	_ = os.MkdirAll(cDst, 0o755)
	_ = os.WriteFile(filepath.Join(cSrc, "a", "Movie.mkv"), []byte("1"), 0o644)
	_ = os.WriteFile(filepath.Join(cSrc, "b", "Movie.mkv"), []byte("2"), 0o644)
	cPlanned, _, flatCol, disCnt := disambiguateStrmOutputs(
		[]storage.Entry{
			{Name: "Movie.mkv", Path: "/b/Movie.mkv"},
			{Name: "Movie.mkv", Path: "/a/Movie.mkv"},
		},
		"/", "flat",
		store.Storage{Name: "123盘", DriverType: "pan123"},
		ResolvedPlugin{ID: "ext_name", Enabled: true, Config: parenCfg},
		noISO, ResolvedPlugin{}, nil,
	)
	if !flatCol || disCnt < 1 {
		t.Fatalf("expected flat collision + disambiguation, got flatCol=%v disCnt=%d", flatCol, disCnt)
	}
	gotNames := map[string]bool{}
	for _, pl := range cPlanned {
		gotNames[pl.outName] = true
	}
	if !gotNames["Movie(123pan).strm"] || !gotNames["Movie (2)(123pan).strm"] {
		t.Fatalf("unexpected deterministic numbered disambiguation: %+v", gotNames)
	}

	// 8. ExtractVideoCoverWithStem saves cover matching renamed STRM stem
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00})
	}))
	defer ts.Close()
	covDir := t.TempDir()
	covPath, created, err := ExtractVideoCoverWithStem(
		context.Background(),
		storage.NewLocalDriver(covDir, false, ""),
		storage.Entry{Name: "Breaking.Bad.S01E01.2160p.mkv", ThumbURL: ts.URL + "/thumb.jpg"},
		covDir,
		"Breaking Bad S01E01(123pan)",
		ResolvedPlugin{ID: "ext_thumb", Enabled: true, Config: map[string]any{"preferCloudThumb": true, "ffmpegFallback": false, "template": "{name}.jpg"}},
	)
	if err != nil || !created || filepath.Base(covPath) != "Breaking Bad S01E01(123pan).jpg" {
		t.Fatalf("cover stem alignment failed: path=%q created=%v err=%v", covPath, created, err)
	}

	// 9a. normalizeMediaFilenameForParse preserves real (US) / (2024) / Spider-Man while stripping cloud tags
	normCases := map[string]string{
		"Dune(123pan).strm":                "Dune.strm",
		"沙丘2 [2160p](123pan).strm":         "沙丘2 [2160p].strm",
		"Dune (2)(123pan).strm":            "Dune.strm",
		"Dune-123pan.strm":                 "Dune.strm",
		"The Office (US).strm":             "The Office (US).strm",
		"Dune (2024).strm":                 "Dune (2024).strm",
		"Spider-Man.strm":                  "Spider-Man.strm",
		"Avatar(123pan).iso.strm":          "Avatar.iso",
		"Breaking Bad S01E01(123pan).strm": "Breaking Bad S01E01.strm",
	}
	for in, want := range normCases {
		if got := normalizeMediaFilenameForParse(in); got != want {
			t.Errorf("normalizeMediaFilenameForParse(%q) = %q, want %q", in, got, want)
		}
	}

	// 9b. RunMetadataComplete receives clean titles without cloud suffix
	metaDir := t.TempDir()
	for _, fn := range []string{"Dune(123pan).strm", "沙丘2(光鸭).strm", "Breaking Bad S01E01(123pan).strm"} {
		_ = os.WriteFile(filepath.Join(metaDir, fn), []byte("http://127.0.0.1/play/1"), 0o644)
	}
	seenTitles := map[string]bool{}
	filled, _, failed := RunMetadataComplete(context.Background(), storage.NewLocalDriver(metaDir, false, ""), "/", store.DefaultSystemSettings(), map[string]any{
		"fillNfo": true, "fillPoster": false, "fillFanart": false,
	}, func(_ context.Context, _, title, _ string) (MediaIdentifyResult, bool) {
		seenTitles[title] = true
		return MediaIdentifyResult{Title: title, Year: "2024"}, true
	})
	if filled != 3 || failed != 0 || !seenTitles["Dune"] || !seenTitles["沙丘2"] || !seenTitles["Breaking Bad"] {
		t.Fatalf("metadata complete clean titles mismatch: filled=%d failed=%d seen=%v", filled, failed, seenTitles)
	}

	// 9c. AuditLocalLibrary reads adjacent NFO year & detects cross-cloud duplicates without false UNMATCHED
	auditDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(auditDir, "Dune(123pan).strm"), []byte("http://127.0.0.1/1"), 0o644)
	_ = os.WriteFile(filepath.Join(auditDir, "Dune(123pan).nfo"), []byte("<movie><title>Dune</title><year>2021</year></movie>"), 0o644)
	_ = os.WriteFile(filepath.Join(auditDir, "Dune(光鸭).strm"), []byte("http://127.0.0.1/2"), 0o644)
	_ = os.WriteFile(filepath.Join(auditDir, "Dune(光鸭).nfo"), []byte("<movie><title>Dune</title><year>2021</year></movie>"), 0o644)
	_, aStats, err := AuditLocalLibrary(db, auditDir)
	if err != nil {
		t.Fatal(err)
	}
	if aStats["duplicate"] != 2 || aStats["unmatched"] != 0 {
		t.Fatalf("expected 2 cross-cloud duplicates and 0 unmatched, got %+v", aStats)
	}

	// 9d. Sync deletion of .iso.strm cleans matching .nfo using StripMediaCompoundExt
	isoDir := t.TempDir()
	isoSrc := filepath.Join(isoDir, "src")
	isoDst := filepath.Join(isoDir, "dst")
	_ = os.MkdirAll(isoSrc, 0o755)
	_ = os.MkdirAll(isoDst, 0o755)
	isoDB, err := store.Open(filepath.Join(isoDir, "iso.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer isoDB.Close()
	_ = os.WriteFile(filepath.Join(isoDst, "Avatar(123pan).iso.strm"), []byte("http://x/1"), 0o644)
	_ = os.WriteFile(filepath.Join(isoDst, "Avatar(123pan).nfo"), []byte("<movie/>"), 0o644)
	isoStSrc, _ := isoDB.SaveStorage(store.Storage{Name: "SRC", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: isoSrc}})
	isoStDst, _ := isoDB.SaveStorage(store.Storage{Name: "DST", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: isoDst}})
	isoP, _ := isoDB.SavePipeline(store.Pipeline{
		Name: "ISO Del", Enabled: true, SrcStorage: isoStSrc.ID, SrcPath: "/", DstStorage: isoStDst.ID, DstPath: "/",
		Strm:   store.StrmOptions{UpdateMode: "sync", KeepLocalAsset: false},
		Safety: store.SafetyOptions{Override: true, MaxDeletePct: 100, MinFileCount: 0, GraceRuns: 1},
	})
	_ = isoDB.UpsertFileState(isoP.ID, "/Avatar(123pan).iso.strm", "f1", 10, 1, "", "STRM_SYNCED")
	isoRunner := NewRunner(isoDB, nil)
	isoRec := store.RunRecord{ID: "iso_del_run", TaskID: isoP.ID, TaskName: isoP.Name, Status: "running"}
	_ = isoDB.CreateRun(isoRec)
	isoRunner.ExecuteStrmModule(context.Background(), isoP, &isoRec, isoStSrc.ID, storage.NewLocalDriver(isoSrc, false, ""), isoStDst, storage.NewLocalDriver(isoDst, false, ""), "/", "/", map[string]ResolvedPlugin{}, false, nil, false, nil, false)
	if _, err := os.Stat(filepath.Join(isoDst, "Avatar(123pan).iso.strm")); !os.IsNotExist(err) {
		t.Fatalf("expected Avatar(123pan).iso.strm deleted in sync mode")
	}
	if _, err := os.Stat(filepath.Join(isoDst, "Avatar(123pan).nfo")); !os.IsNotExist(err) {
		t.Fatalf("expected Avatar(123pan).nfo cleaned alongside .iso.strm")
	}

	// 9e. ComputeRenamePreview meta mode handles S00E01, S01E01E02, 1x01
	rows := ComputeRenamePreview(RenameRequest{
		Mode: "meta",
		Files: []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			Path string `json:"path"`
		}{
			{ID: "1", Name: "Breaking.Bad.S00E01.1080p.mkv", Path: "/1.mkv"},
			{ID: "2", Name: "Breaking.Bad.S01E01E02.1080p.mkv", Path: "/2.mkv"},
			{ID: "3", Name: "Friends.1x01.1080p.BluRay.mkv", Path: "/3.mkv"},
		},
	})
	wantMeta := []string{
		"Breaking Bad - S00E01 [1080p].mkv",
		"Breaking Bad - S01E01-E02 [1080p].mkv",
		"Friends - S01E01 [1080p].mkv",
	}
	for i, w := range wantMeta {
		if rows[i].NewName != w {
			t.Errorf("meta rename [%d] got %q, want %q", i, rows[i].NewName, w)
		}
	}
}

func TestFullAuditRegressions(t *testing.T) {
	// 1. ext_clean replace="" removes illegal chars cleanly; preserves .iso.strm on compatTruncate
	if got := SanitizeFilenameText("Dune: Part? Two.mkv", "", true, false); got != "Dune Part Two.mkv" {
		t.Fatalf("expected illegal chars removed when replace is empty, got %q", got)
	}
	longISO := strings.Repeat("a", 240) + ".iso.strm"
	if got := SanitizeFilenameText(longISO, "_", true, true); len(got) > 230 || !strings.HasSuffix(got, ".iso.strm") {
		t.Fatalf("expected .iso.strm suffix preserved under 230B truncate, got len=%d %q", len(got), got)
	}

	// 2. splitRegexTerms keeps quantifier commas like \d{1,3} intact
	skipP := ResolvedPlugin{Enabled: true, Config: map[string]any{"mode": "exclude", "useRegex": true, "words": `EP\d{1,3},Sample`}}
	if ShouldKeepByKeywordFilter("Show.EP12.mkv", skipP, nil) || ShouldKeepByKeywordFilter("Movie.Sample.mkv", skipP, nil) {
		t.Fatalf("expected quantifier regex EP\\d{1,3} and Sample to be excluded")
	}

	// 3. Date filename Concert 2024-05-12 1080p.mp4 must NOT be misclassified as S01E05
	dInfo := ParseMediaInfoFull("Concert 2024-05-12 1080p.mp4")
	if dInfo.Episode != 0 {
		t.Fatalf("expected date filename not classified as episode, got %+v", dInfo)
	}

	// 4. BDMV + ext_clean MUST NOT rename remote BDMV/STREAM/00001.m2ts
	dir := t.TempDir()
	srcDir := filepath.Join(dir, "src")
	dstDir := filepath.Join(dir, "dst")
	streamDir := filepath.Join(srcDir, "Avatar 2009 Extended", "BDMV", "STREAM")
	_ = os.MkdirAll(streamDir, 0o755)
	_ = os.MkdirAll(dstDir, 0o755)
	_ = os.WriteFile(filepath.Join(streamDir, "00001.m2ts"), []byte("bigstream"), 0o644)

	db, err := store.Open(filepath.Join(dir, "audit_reg.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	srcSt, _ := db.SaveStorage(store.Storage{Name: "SRC", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: srcDir}})
	dstSt, _ := db.SaveStorage(store.Storage{Name: "DST", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: dstDir}})
	p, _ := db.SavePipeline(store.Pipeline{
		Name: "BDMVGuard", Enabled: true, SrcStorage: srcSt.ID, SrcPath: "/", DstStorage: dstSt.ID, DstPath: "/",
		Strm: store.StrmOptions{BDMVMerge: true, Format: "path", Structure: "tree"},
	})
	rec := store.RunRecord{ID: "bdmv_reg", TaskID: p.ID, TaskName: p.Name, Status: "running"}
	_ = db.CreateRun(rec)
	NewRunner(db, nil).ExecuteStrmModule(
		context.Background(), p, &rec, srcSt.ID,
		storage.NewLocalDriver(srcDir, false, ""), dstSt, storage.NewLocalDriver(dstDir, false, ""),
		"/", "/", map[string]ResolvedPlugin{"ext_clean": {ID: "ext_clean", Enabled: true, Config: map[string]any{"replace": "_", "trim": true, "compatTruncate": true}}},
		false, nil, false, nil, false,
	)
	if _, err := os.Stat(filepath.Join(streamDir, "00001.m2ts")); err != nil {
		t.Fatalf("BDMV/STREAM/00001.m2ts was illegally renamed: %v", err)
	}

	// 5. NotifyFnosRefresh with empty default strings MUST fall back to fallbackServer
	var fnosCalled bool
	var gotAuth string
	fnosSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fnosCalled = true
		gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(200)
	}))
	defer fnosSrv.Close()
	if err := NotifyFnosRefresh(context.Background(), ResolvedPlugin{ID: "ext_fnos", Enabled: true, Config: map[string]any{"host": "", "token": ""}}, store.MediaServer{Host: fnosSrv.URL, APIKey: "tok_fallback"}, "/movies"); err != nil {
		t.Fatalf("NotifyFnosRefresh fallback failed: %v", err)
	}
	if !fnosCalled || gotAuth != "Bearer tok_fallback" {
		t.Fatalf("expected fnOS fallback call with Bearer tok_fallback, called=%v auth=%q", fnosCalled, gotAuth)
	}

	// 6. verifyOneCleanupItem fail-closed on malformed TargetRef & 0-byte remote
	cFile := filepath.Join(srcDir, "keepme.mkv")
	_ = os.WriteFile(cFile, []byte("hello"), 0o644)
	badID, _ := db.EnqueueCleanup(store.CleanupItem{
		TaskID: p.ID, Task: p.Name, File: cFile, TargetRef: "malformed_no_colon", ExpectedSize: 5,
		Due: time.Now().Add(-time.Hour).Format(time.RFC3339), Status: "ready",
	})
	if del, blk := VerifyAndDeleteCleanup(db, []int64{badID}); del != 0 || blk != 1 {
		t.Fatalf("expected malformed TargetRef blocked, got del=%d blk=%d", del, blk)
	}
	cFile2 := filepath.Join(srcDir, "keepme_zero.mkv")
	_ = os.WriteFile(cFile2, []byte("hello"), 0o644)
	_ = os.WriteFile(filepath.Join(dstDir, "zero.mkv"), []byte{}, 0o644)
	zeroID, _ := db.EnqueueCleanup(store.CleanupItem{
		TaskID: p.ID, Task: p.Name, File: cFile2, TargetRef: dstSt.ID + ":/zero.mkv", ExpectedSize: 5,
		Due: time.Now().Add(-time.Hour).Format(time.RFC3339), Status: "ready",
	})
	if del, blk := VerifyAndDeleteCleanup(db, []int64{zeroID}); del != 0 || blk != 1 {
		t.Fatalf("expected 0-byte remote target blocked, got del=%d blk=%d", del, blk)
	}
}

func TestNight1EngineConcurrencyAndPriorities(t *testing.T) {
	// 1. Priority: strmOpts.MediaExts / taskFilter > ext_scan > sys.MediaExts
	sys := store.DefaultSystemSettings()
	sys.MediaExts = []string{"mp4"}
	scanP := ResolvedPlugin{ID: "ext_scan", Enabled: true, Config: map[string]any{"mediaExts": "avi", "copyExts": "nfo", "minSizeMB": "50"}}
	if got := resolveEffectiveMediaExts(store.FilterOptions{ExtMode: "include", Exts: []string{"mkv"}}, sys, scanP, store.StrmOptions{}); len(got) != 1 || got[0] != "mkv" {
		t.Fatalf("expected taskFilter include to beat ext_scan, got %v", got)
	}
	if got := resolveEffectiveMediaExts(store.FilterOptions{ExtMode: "include", Exts: []string{"mkv"}}, sys, scanP, store.StrmOptions{MediaExts: []string{"ts"}}); len(got) != 1 || got[0] != "ts" {
		t.Fatalf("expected strmOpts.MediaExts to beat taskFilter & ext_scan, got %v", got)
	}
	if got := resolveEffectiveCopyExts(sys, scanP, store.StrmOptions{Sub: true}, map[string]any{"sub": true, "img": false, "nfo": false, "other": false}); len(got) == 0 || !containsExt(got, "a.srt") {
		t.Fatalf("expected explicit sidecar_sync module to beat ext_scan copyExts, got %v", got)
	}
	if !matchMediaSize(storage.Entry{Name: "a.mkv", SizeByte: 2 * 1024 * 1024}, store.FilterOptions{MinSize: "1", MinUnit: "MB"}, sys, scanP) {
		t.Fatalf("expected task MinSize=1MB to beat ext_scan minSizeMB=50")
	}

	// 2. Concurrent walkWithDirMtimeCheck with scanConc=4 (race-free)
	wDir := t.TempDir()
	for i := 0; i < 6; i++ {
		sub := filepath.Join(wDir, fmt.Sprintf("dir_%d", i))
		_ = os.MkdirAll(sub, 0o755)
		_ = os.WriteFile(filepath.Join(sub, fmt.Sprintf("movie_%d.mkv", i)), []byte("v"), 0o644)
	}
	wRes := walkWithDirMtimeCheck(
		context.Background(), storage.NewLocalDriver(wDir, false, ""), "/", "", false, nil,
		ResolvedPlugin{}, nil, nil, ResolvedPlugin{}, 0, false, 4,
	)
	if !wRes.complete || len(wRes.files) != 6 {
		t.Fatalf("concurrent walk mismatch: complete=%v files=%d errs=%v", wRes.complete, len(wRes.files), wRes.errors)
	}

	// 3. NotifyFnosRefresh debounce (8s deduplicates identical path; debounce=0 always fires)
	var hits int
	var hMu sync.Mutex
	fnosSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hMu.Lock()
		hits++
		hMu.Unlock()
		w.WriteHeader(200)
	}))
	defer fnosSrv.Close()
	fnosP := ResolvedPlugin{ID: "ext_fnos", Enabled: true, Config: map[string]any{"host": fnosSrv.URL, "token": "t", "debounce": "8"}}
	_ = NotifyFnosRefresh(context.Background(), fnosP, store.MediaServer{}, "/deb_a")
	_ = NotifyFnosRefresh(context.Background(), fnosP, store.MediaServer{}, "/deb_a")
	_ = NotifyFnosRefresh(context.Background(), fnosP, store.MediaServer{}, "/deb_b")
	fnosNoDeb := ResolvedPlugin{ID: "ext_fnos", Enabled: true, Config: map[string]any{"host": fnosSrv.URL, "token": "t", "debounce": "0"}}
	_ = NotifyFnosRefresh(context.Background(), fnosNoDeb, store.MediaServer{}, "/deb_a")
	hMu.Lock()
	gotHits := hits
	hMu.Unlock()
	if gotHits != 3 {
		t.Fatalf("expected 3 fnOS HTTP calls (1 deduped), got %d", gotHits)
	}

	// 4. forceRemoveNonEmpty removes sidecar-only parent dir, preserves dir containing another video
	fDir := t.TempDir()
	fSrc := filepath.Join(fDir, "src")
	fDst := filepath.Join(fDir, "dst")
	sideOnlyDir := filepath.Join(fSrc, "MovieSidecarOnly")
	vidKeepDir := filepath.Join(fSrc, "SeriesKeepVideo")
	_ = os.MkdirAll(sideOnlyDir, 0o755)
	_ = os.MkdirAll(vidKeepDir, 0o755)
	_ = os.MkdirAll(fDst, 0o755)

	sideVid := filepath.Join(sideOnlyDir, "a.mkv")
	_ = os.WriteFile(sideVid, []byte("hello"), 0o644)
	_ = os.WriteFile(filepath.Join(sideOnlyDir, "poster.jpg"), []byte("img"), 0o644)
	_ = os.WriteFile(filepath.Join(fDst, "a.mkv"), []byte("hello"), 0o644)

	seriesVid1 := filepath.Join(vidKeepDir, "ep1.mkv")
	_ = os.WriteFile(seriesVid1, []byte("hello"), 0o644)
	_ = os.WriteFile(filepath.Join(vidKeepDir, "ep2.mkv"), []byte("other"), 0o644)
	_ = os.WriteFile(filepath.Join(fDst, "ep1.mkv"), []byte("hello"), 0o644)

	db, err := store.Open(filepath.Join(fDir, "n1.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	stSrc, _ := db.SaveStorage(store.Storage{Name: "SRC", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: fSrc}})
	stDst, _ := db.SaveStorage(store.Storage{Name: "DST", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: fDst}})
	pl, _ := db.SavePipeline(store.Pipeline{
		Name: "ForceClean", Enabled: true, SrcStorage: stSrc.ID, SrcPath: "/", DstStorage: stDst.ID, DstPath: "/",
		Backup: store.BackupOptions{RemoveEmptyParent: true, MaxParentDepth: 1, ForceRemoveNonEmpty: true},
	})
	h1, _ := fileSHA256(sideVid)
	h2, _ := fileSHA256(seriesVid1)
	id1, _ := db.EnqueueCleanup(store.CleanupItem{TaskID: pl.ID, Task: pl.Name, File: sideVid, TargetRef: stDst.ID + ":/a.mkv", ExpectedSize: 5, ExpectedHash: h1, Due: time.Now().Add(-time.Hour).Format(time.RFC3339), Status: "ready"})
	id2, _ := db.EnqueueCleanup(store.CleanupItem{TaskID: pl.ID, Task: pl.Name, File: seriesVid1, TargetRef: stDst.ID + ":/ep1.mkv", ExpectedSize: 5, ExpectedHash: h2, Due: time.Now().Add(-time.Hour).Format(time.RFC3339), Status: "ready"})
	del, blk := VerifyAndDeleteCleanup(db, []int64{id1, id2})
	if del != 2 || blk != 0 {
		t.Fatalf("expected 2 cleaned 0 blocked, got del=%d blk=%d", del, blk)
	}
	if _, err := os.Stat(sideOnlyDir); !os.IsNotExist(err) {
		t.Fatalf("expected sidecar-only parent dir removed when forceRemoveNonEmpty=true")
	}
	if _, err := os.Stat(vidKeepDir); err != nil {
		t.Fatalf("expected series dir containing ep2.mkv preserved: %v", err)
	}

	// 5. Multiple strm_gen nodes isolate customBase; all-failed file_sync skips downstream prev node
	mDir := t.TempDir()
	mSrc := filepath.Join(mDir, "src")
	mDst1 := filepath.Join(mDir, "dst1")
	mDst2 := filepath.Join(mDir, "dst2")
	for _, d := range []string{mSrc, mDst1, mDst2} {
		_ = os.MkdirAll(d, 0o755)
	}
	_ = os.WriteFile(filepath.Join(mSrc, "Film.mkv"), []byte("video"), 0o644)
	mStSrc, _ := db.SaveStorage(store.Storage{Name: "MSRC", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: mSrc}})
	mStDst1, _ := db.SaveStorage(store.Storage{Name: "MDST1", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: mDst1}})
	mStDst2, _ := db.SaveStorage(store.Storage{Name: "MDST2", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: mDst2}})
	mp, _ := db.SavePipeline(store.Pipeline{
		Name: "MultiStrmIsolate", Enabled: true,
		Workflow: &store.WorkflowSpec{
			Version: 2,
			Nodes: []store.WorkflowNode{
				{
					ID: "s1", Type: "strm_gen", Enabled: true,
					Input:  &store.WorkflowEndpoint{Mode: "explicit", StorageID: mStSrc.ID, Path: "/"},
					Output: &store.WorkflowEndpoint{Mode: "explicit", StorageID: mStDst1.ID, Path: "/"},
					Config: map[string]any{"format": "custom", "customBase": "https://cdn-a.example"},
				},
				{
					ID: "s2", Type: "strm_gen", Enabled: true,
					Input:  &store.WorkflowEndpoint{Mode: "explicit", StorageID: mStSrc.ID, Path: "/"},
					Output: &store.WorkflowEndpoint{Mode: "explicit", StorageID: mStDst2.ID, Path: "/"},
					Config: map[string]any{"format": "path"},
				},
			},
		},
	})
	rec, err := NewRunner(db, nil).Run(context.Background(), mp.ID, "test", "", false, true)
	if err != nil || rec.Fail > 0 {
		t.Fatalf("multi strm_gen run failed: rec=%+v err=%v", rec, err)
	}
	b1, _ := os.ReadFile(filepath.Join(mDst1, "Film.strm"))
	b2, _ := os.ReadFile(filepath.Join(mDst2, "Film.strm"))
	if !strings.HasPrefix(string(b1), "https://cdn-a.example") {
		t.Fatalf("expected node1 customBase https://cdn-a.example, got %q", string(b1))
	}
	if strings.Contains(string(b2), "cdn-a.example") {
		t.Fatalf("node2 leaked node1 customBase: %q", string(b2))
	}
}

func TestNASRound2RealFilenameParsingRenameAndDisambig(t *testing.T) {
	np := ResolvedPlugin{
		Enabled: true,
		Config: map[string]any{
			"pattern":           "{short}{(,cloud,)}.strm",
			"cloudLabel":        "123pan",
			"maxTitleLen":       "24",
			"stripEnglishAlias": true,
		},
	}
	iso := ResolvedPlugin{Enabled: false}

	// 1. 4-digit year season numbers (classic cartoons / docs) must NOT collapse to S00E00.
	tomCases := map[string]string{
		"Tom and Jerry (1940) - S1960E45 - Shutter-Bugged Cat (1080p AMZN WEB-DL x265 Ghost).mkv":   "Tom and Jerry S1960E45(123pan).strm",
		"Tom and Jerry (1940) - S1960E47 - Purr-Chance to Dream (1080p AMZN WEB-DL x265 Ghost).mkv": "Tom and Jerry S1960E47(123pan).strm",
		"Tom and Jerry (1940) - S1950E68 - Tot Watchers (1080p AMZN WEB-DL x265 Ghost).mkv":         "Tom and Jerry S1950E68(123pan).strm",
		"Tom and Jerry (1940) - S1940E44 - Love That Pup (1080p AMZN WEB-DL x265 Ghost).mkv":        "Tom and Jerry S1940E44(123pan).strm",
	}
	for raw, want := range tomCases {
		got := BuildStrmFilenameWithContext(raw, StrmNameContext{}, np, iso)
		if got != want {
			t.Fatalf("4-digit season rename(%q) = %q, want %q", raw, got, want)
		}
	}

	// 2. Real movie/anime/EN names with [tmdbid=], subtitle groups & HDR10P tags.
	realCases := map[string]string{
		"花束般的恋爱 (2021) [tmdbid=695932] - WEB-DL(2160p).mp4":                                    "花束般的恋爱(123pan).strm",
		"入凶宅 (2026) [tmdbid=1726224] - WEB-DL HDR(2160p) - ADWeb.mkv":                          "入凶宅(123pan).strm",
		"[绿茶字幕组] 不动声色的柏田小姐与喜形于色的太田君 (2025) [tmdbid=286388] S01E06.mkv":                         "不动声色的柏田小姐与喜形于色的太田君S01E06(123pan).strm",
		"山海经密码.Threads of Fate：A War Untold.2025.S01E06.2160p.WEB-DL.H265 10bit.AAC.UBWEB.mkv": "山海经密码S01E06(123pan).strm",
		"Big.Mouth.S01E14.2022.DSNP.WEB-DL.1080p.H264.AAC-Xiaomi.mkv":                          "Big Mouth S01E14(123pan).strm",
		"Chainsaw.Man.The.Movie.--.Reze.Arc.2025.2160p.iT.WEB-DL.DD5.1.HDR10P.H.265-JZMM.mkv":  "Chainsaw Man The Movie(123pan).strm",
	}
	for raw, want := range realCases {
		got := BuildStrmFilenameWithContext(raw, StrmNameContext{}, np, iso)
		if got != want {
			t.Fatalf("real rename(%q) = %q, want %q", raw, got, want)
		}
	}

	// 3. Multi-version disambiguation distinguishes 2160p SDR vs 2160p DV vs 1080p cleanly.
	videos := []storage.Entry{
		{Name: "罗小黑战记 2.2025.2160p.WEB-DL.HQ.SDR.H.265.DTS 5.1.mp4", Path: "/m/罗小黑战记 2.2025.2160p.WEB-DL.HQ.SDR.H.265.DTS 5.1.mp4"},
		{Name: "罗小黑战记 2.2025.2160p.WEB-DL.HQ.DoVi.H.265.DTS 5.1.mp4", Path: "/m/罗小黑战记 2.2025.2160p.WEB-DL.HQ.DoVi.H.265.DTS 5.1.mp4"},
		{Name: "罗小黑战记 2.2025.1080p.WEB-DL.H.264.AAC.mp4", Path: "/m/罗小黑战记 2.2025.1080p.WEB-DL.H.264.AAC.mp4"},
	}
	planned, _, _, _ := disambiguateStrmOutputs(videos, "/m", "tree", store.Storage{Name: "123", DriverType: "pan123"}, np, iso, ResolvedPlugin{}, nil)
	gotNames := []string{planned[0].outName, planned[1].outName, planned[2].outName}
	if gotNames[0] != "罗小黑战记 2 [2160p SDR](123pan).strm" ||
		gotNames[1] != "罗小黑战记 2 [2160p DV](123pan).strm" ||
		gotNames[2] != "罗小黑战记 2 [1080p](123pan).strm" {
		t.Fatalf("unexpected 3-version disambiguation: %v", gotNames)
	}
}

type r5MockDriver struct {
	storage.Driver
	dirs map[string][]storage.Entry
	errs map[string]error
}

func (m *r5MockDriver) List(_ context.Context, relPath string) ([]storage.Entry, error) {
	if err, ok := m.errs[relPath]; ok {
		return nil, err
	}
	return m.dirs[relPath], nil
}

func TestNASRound5PrunedDirSkippedCountAndPartialErrorProtection(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "r5.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// 1. Pruned leaf dir accumulates existing .strm count into stats.Skipped
	outDir := filepath.Join(dir, "out")
	_ = os.MkdirAll(outDir, 0o755)
	oldMtime := time.Now().Add(-2 * time.Hour).UnixNano()
	mock1 := &r5MockDriver{
		dirs: map[string][]storage.Entry{
			"/": {
				{Name: "MovieA", Path: "/MovieA", IsDir: true, MtimeNs: oldMtime},
			},
			"/MovieA": {
				{Name: "MovieA.1080p.mkv", Path: "/MovieA/MovieA.1080p.mkv", IsDir: false, SizeByte: 1000, MtimeNs: oldMtime},
				{Name: "MovieA.2160p.mkv", Path: "/MovieA/MovieA.2160p.mkv", IsDir: false, SizeByte: 2000, MtimeNs: oldMtime},
			},
		},
	}
	dstSt := store.Storage{ID: "dst", Name: "local", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: outDir}}
	dstDrv := storage.NewLocalDriver(outDir, false, "")
	runner := NewRunner(db, nil)
	p := store.Pipeline{
		ID:     "p_r5",
		Name:   "R5",
		Filter: store.FilterOptions{ScanConc: 2},
		Strm:   store.StrmOptions{DirTimeCheck: true, UpdateMode: "incremental", Format: "path", URLEncode: true},
	}
	rec := &store.RunRecord{ID: "rec1", TaskID: p.ID, TaskName: p.Name}
	s1 := runner.ExecuteStrmModule(context.Background(), p, rec, "src", mock1, dstSt, dstDrv, "/", "/", map[string]ResolvedPlugin{}, false, nil, false, nil, false)
	if s1.Created != 2 || s1.PrunedDirs != 0 {
		t.Fatalf("pass1 expected created=2 pruned=0, got %+v", s1)
	}
	s2 := runner.ExecuteStrmModule(context.Background(), p, rec, "src", mock1, dstSt, dstDrv, "/", "/", map[string]ResolvedPlugin{}, false, nil, false, nil, false)
	if s2.PrunedDirs != 1 || s2.Skipped != 2 || s2.Created != 0 {
		t.Fatalf("pass2 expected pruned=1 skipped=2 created=0, got %+v", s2)
	}

	// 2. Partial encrypted dir error marks ScanIncomplete=true, protects existing .strm, still creates sibling .strm
	outErrDir := filepath.Join(dir, "out_err")
	_ = os.MkdirAll(outErrDir, 0o755)
	keepFile := filepath.Join(outErrDir, "keep.strm")
	_ = os.WriteFile(keepFile, []byte("http://example.invalid/keep.mkv"), 0o644)
	mock2 := &r5MockDriver{
		dirs: map[string][]storage.Entry{
			"/": {
				{Name: "保险箱", Path: "/保险箱", IsDir: true},
				{Name: "正常目录", Path: "/正常目录", IsDir: true},
			},
			"/正常目录": {
				{Name: "Ok.mkv", Path: "/正常目录/Ok.mkv", IsDir: false, SizeByte: 512},
			},
		},
		errs: map[string]error{
			"/保险箱": fmt.Errorf("openlist error 500: list files failed: code=179 msg=保险箱token无效"),
		},
	}
	dstErrSt := store.Storage{ID: "dst_err", Name: "local", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: outErrDir}}
	dstErrDrv := storage.NewLocalDriver(outErrDir, false, "")
	pSync := store.Pipeline{
		ID:     "p_r5_err",
		Name:   "R5Err",
		Filter: store.FilterOptions{ScanConc: 2},
		Strm:   store.StrmOptions{DirTimeCheck: false, UpdateMode: "sync", SyncDeleteCloud: true, Format: "path", URLEncode: true},
	}
	s3 := runner.ExecuteStrmModule(context.Background(), pSync, rec, "src", mock2, dstErrSt, dstErrDrv, "/", "/", map[string]ResolvedPlugin{}, false, nil, false, nil, false)
	if !s3.ScanIncomplete || s3.Created != 1 || s3.Deleted != 0 {
		t.Fatalf("expected ScanIncomplete=true created=1 deleted=0, got %+v", s3)
	}
	if _, err := os.Stat(keepFile); err != nil {
		t.Fatalf("keep.strm must be preserved when ScanIncomplete=true")
	}
}
