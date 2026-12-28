package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWaveM2A_DisambiguateLongNameNoInfiniteLoop(t *testing.T) {
	longPrefix := strings.Repeat("超长影视名称测试片名", 10) // 300 bytes in UTF-8
	videos := make([]storage.Entry, 0, 5)
	for i := 0; i < 5; i++ {
		videos = append(videos, storage.Entry{
			ID:       fmt.Sprintf("v%d", i),
			FileID:   fmt.Sprintf("fid_%d", i),
			Name:     longPrefix + ".mkv",
			Path:     fmt.Sprintf("/dir%d/%s.mkv", i, longPrefix),
			SizeByte: int64(1000 + i),
		})
	}
	srcSt := store.Storage{ID: "s1", Name: strings.Repeat("云盘", 12), DriverType: "pan123"}
	namePlug := ResolvedPlugin{ID: "ext_name", Enabled: true, Config: map[string]any{"pattern": "{stem}({cloud}).strm"}}
	cleanPlug := ResolvedPlugin{ID: "ext_clean", Enabled: true, Config: map[string]any{"replace": "_", "trim": true, "compatTruncate": true}}

	done := make(chan struct{})
	var planned []plannedStrmOutput
	var flatColl bool
	go func() {
		planned, _, flatColl, _ = disambiguateStrmOutputs(videos, "/", "flat", srcSt, namePlug, ResolvedPlugin{}, cleanPlug, nil)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("disambiguateStrmOutputs deadlocked / timed out on long conflicting names")
	}
	if !flatColl {
		t.Fatal("expected flatCollision=true for colliding flat outputs")
	}
	seen := make(map[string]bool)
	for _, pl := range planned {
		if len(pl.outName) > 230 {
			t.Fatalf("output name exceeded 230 bytes (%d): %q", len(pl.outName), pl.outName)
		}
		key := strings.ToLower(pl.outRel)
		if seen[key] {
			t.Fatalf("duplicate disambiguated output: %q", pl.outRel)
		}
		seen[key] = true
	}
}

func TestWaveM2A_MultiStrmNodeFileStatesIsolationAndDeleteCascade(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	src1 := filepath.Join(dir, "src1")
	src2 := filepath.Join(dir, "src2")
	dst1 := filepath.Join(dir, "dst1")
	dst2 := filepath.Join(dir, "dst2")
	for _, d := range []string{src1, src2, dst1, dst2} {
		_ = os.MkdirAll(d, 0o755)
	}
	_ = os.WriteFile(filepath.Join(src1, "Same.mkv"), []byte("v1"), 0o644)
	_ = os.WriteFile(filepath.Join(src2, "Same.mkv"), []byte("v2"), 0o644)

	stSrc1, _ := db.SaveStorage(store.Storage{Name: "S1", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: src1}})
	stSrc2, _ := db.SaveStorage(store.Storage{Name: "S2", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: src2}})
	stDst1, _ := db.SaveStorage(store.Storage{Name: "D1", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: dst1}})
	stDst2, _ := db.SaveStorage(store.Storage{Name: "D2", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: dst2}})

	p, err := db.SavePipeline(store.Pipeline{
		Name:    "MultiStrm",
		Enabled: true,
		Workflow: &store.WorkflowSpec{
			Version: 2,
			Nodes: []store.WorkflowNode{
				{
					ID:      "n_a",
					Type:    "strm_gen",
					Enabled: true,
					Input:   &store.WorkflowEndpoint{Mode: "explicit", StorageID: stSrc1.ID, Path: "/"},
					Output:  &store.WorkflowEndpoint{Mode: "explicit", StorageID: stDst1.ID, Path: "/out"},
					Config:  map[string]any{"format": "path", "structure": "tree", "updateMode": "sync"},
				},
				{
					ID:      "n_b",
					Type:    "strm_gen",
					Enabled: true,
					Input:   &store.WorkflowEndpoint{Mode: "explicit", StorageID: stSrc2.ID, Path: "/"},
					Output:  &store.WorkflowEndpoint{Mode: "explicit", StorageID: stDst2.ID, Path: "/out"},
					Config:  map[string]any{"format": "path", "structure": "tree", "updateMode": "sync"},
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	runner := NewRunner(db, nil)
	if rec, err := runner.Run(context.Background(), p.ID, "test", "", false, true); err != nil || rec.OK != 2 {
		t.Fatalf("multi strm run failed: rec=%+v err=%v", rec, err)
	}

	scopeA := p.ID + "::n_a"
	scopeB := p.ID + "::n_b"
	if _, _, exA, err := db.GetFileStateErr(scopeA, "/out/Same.strm"); err != nil || !exA {
		t.Fatalf("expected scopeA file_state, got exists=%v err=%v", exA, err)
	}
	if _, _, exB, err := db.GetFileStateErr(scopeB, "/out/Same.strm"); err != nil || !exB {
		t.Fatalf("expected scopeB file_state, got exists=%v err=%v", exB, err)
	}
	// Bare pipeline ID must NOT have been clobbered
	if _, _, exBare, _ := db.GetFileStateErr(p.ID, "/out/Same.strm"); exBare {
		t.Fatal("expected bare pipeline ID NOT to receive multi-node STRM state")
	}
	// GetRemotePathForFileState(p.ID, ...) should fall back to scoped nodes
	if rp, err := db.GetRemotePathForFileState(p.ID, "/out/Same.strm", ""); err != nil || rp == "" {
		t.Fatalf("expected fallback remote path lookup for multi-node pipeline, got %q err=%v", rp, err)
	}

	// DeletePipeline must cascade delete all scoped file_states
	if err := db.DeletePipeline(p.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, exA, _ := db.GetFileStateErr(scopeA, "/out/Same.strm"); exA {
		t.Fatal("expected scopeA file_state deleted on DeletePipeline")
	}
	if _, _, exB, _ := db.GetFileStateErr(scopeB, "/out/Same.strm"); exB {
		t.Fatal("expected scopeB file_state deleted on DeletePipeline")
	}

	// ReconstructStrmCache must also write scoped node keys
	p2, err := db.SavePipeline(p)
	if err != nil {
		t.Fatal(err)
	}
	cnt, err := ReconstructStrmCache(db, p2)
	if err != nil || cnt != 2 {
		t.Fatalf("ReconstructStrmCache expected 2, got %d err=%v", cnt, err)
	}
	if _, _, exA, _ := db.GetFileStateErr(p2.ID+"::n_a", "/out/Same.strm"); !exA {
		t.Fatal("expected ReconstructStrmCache to write scoped key for n_a")
	}
	if _, _, exB, _ := db.GetFileStateErr(p2.ID+"::n_b", "/out/Same.strm"); !exB {
		t.Fatal("expected ReconstructStrmCache to write scoped key for n_b")
	}
}

func TestWaveM2A_HardlinkOverwriteAndSameInodeGuard(t *testing.T) {
	dir := t.TempDir()
	srcDir := filepath.Join(dir, "src")
	dstDir := filepath.Join(dir, "dst")
	_ = os.MkdirAll(srcDir, 0o755)
	_ = os.MkdirAll(dstDir, 0o755)

	marker := ".mount_ok"
	srcFile := filepath.Join(srcDir, "Movie.mkv")
	dstFile := filepath.Join(dstDir, "Movie.mkv")
	_ = os.WriteFile(filepath.Join(dstDir, marker), []byte("guard"), 0o644)
	_ = os.WriteFile(srcFile, []byte("new-content"), 0o644)
	_ = os.WriteFile(dstFile, []byte("old-content"), 0o644)

	dstSt := store.Storage{Name: "DST", DriverType: "local", Enabled: true, MountGuard: true, Config: store.StorageConfig{RootPath: dstDir, MountFile: marker}}
	dstDrv := storage.NewLocalDriver(dstDir, true, marker)

	// 1. Disallow overwrite when allowOverwrite=false
	done, skipped, blocked, _ := tryAtomicLocalLink(context.Background(), dstSt, dstDrv, srcFile, "/Movie.mkv", "hardlink", false)
	if !done || !skipped || blocked != nil {
		t.Fatalf("expected skipped=true when overwrite disabled, got done=%v skipped=%v blocked=%v", done, skipped, blocked)
	}
	if raw, _ := os.ReadFile(dstFile); string(raw) != "old-content" {
		t.Fatalf("existing file must not be overwritten, got %q", string(raw))
	}

	// 2. Same inode short-circuit leaves zero .cirro_*.tmp files
	_ = os.Remove(dstFile)
	if err := os.Link(srcFile, dstFile); err != nil {
		t.Skipf("hardlink unsupported in temp dir: %v", err)
	}
	done, skipped, blocked, _ = tryAtomicLocalLink(context.Background(), dstSt, dstDrv, srcFile, "/Movie.mkv", "hardlink", true)
	if !done || skipped || blocked != nil {
		t.Fatalf("expected same-inode success, got done=%v skipped=%v blocked=%v", done, skipped, blocked)
	}
	entries, _ := os.ReadDir(dstDir)
	for _, de := range entries {
		if strings.Contains(de.Name(), ".cirro_") {
			t.Fatalf("unexpected temp link leftover: %s", de.Name())
		}
	}

	// 3. Block overwriting mount marker even with allowOverwrite=true
	_, _, blocked, _ = tryAtomicLocalLink(context.Background(), dstSt, dstDrv, srcFile, "/"+marker, "hardlink", true)
	if blocked == nil {
		t.Fatal("expected blockedErr when targeting mount marker file")
	}
}

type waveM2AMockDriver struct {
	mu           sync.Mutex
	dirs         map[string][]storage.Entry
	files        map[string]string
	failReadPath string
}

func (m *waveM2AMockDriver) Type() string                              { return "mock" }
func (m *waveM2AMockDriver) Ping(context.Context) (int64, error)       { return 1, nil }
func (m *waveM2AMockDriver) Mkdir(context.Context, string) error       { return nil }
func (m *waveM2AMockDriver) Rename(context.Context, string, string) error { return nil }
func (m *waveM2AMockDriver) Move(context.Context, string, string) error   { return nil }
func (m *waveM2AMockDriver) Remove(context.Context, []string) error       { return nil }
func (m *waveM2AMockDriver) List(_ context.Context, p string) ([]storage.Entry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]storage.Entry(nil), m.dirs[cleanSlashPath(p)]...), nil
}
func (m *waveM2AMockDriver) Stat(_ context.Context, p string) (storage.Entry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := cleanSlashPath(p)
	for _, items := range m.dirs {
		for _, it := range items {
			if cleanSlashPath(it.Path) == cp {
				return it, nil
			}
		}
	}
	return storage.Entry{}, os.ErrNotExist
}
func (m *waveM2AMockDriver) OpenRead(_ context.Context, p string) (io.ReadCloser, int64, error) {
	m.mu.Lock()
	fail := m.failReadPath
	body, ok := m.files[cleanSlashPath(p)]
	m.mu.Unlock()
	if cleanSlashPath(p) == fail {
		return nil, 0, fmt.Errorf("simulated sidecar read failure")
	}
	if !ok {
		return nil, 0, os.ErrNotExist
	}
	return io.NopCloser(strings.NewReader(body)), int64(len(body)), nil
}
func (m *waveM2AMockDriver) WriteStream(_ context.Context, _ string, size int64, r io.Reader, _ bool) (storage.Entry, error) {
	_, _ = io.Copy(io.Discard, r)
	return storage.Entry{SizeByte: size}, nil
}
func (m *waveM2AMockDriver) ResolveDirectURL(_ context.Context, p, _ string) (string, time.Duration, error) {
	return "http://example.invalid" + p, time.Minute, nil
}

func TestWaveM2A_DirTimeCheckDecoupledFromLocalModTimeAndSidecarFail(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	outDir := filepath.Join(dir, "out")
	_ = os.MkdirAll(outDir, 0o755)
	dstSt := store.Storage{ID: "dst", Name: "DST", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: outDir}}
	dstDrv := storage.NewLocalDriver(outDir, false, "")
	runner := NewRunner(db, nil)

	t1 := time.Now().Add(-10 * time.Minute).Truncate(time.Second)
	t2 := t1.Add(2 * time.Minute)
	mock := &waveM2AMockDriver{
		dirs: map[string][]storage.Entry{
			"/": {{Name: "MovieA", Path: "/MovieA", IsDir: true, MtimeNs: t1.UnixNano()}},
			"/MovieA": {
				{Name: "A1.mkv", Path: "/MovieA/A1.mkv", SizeByte: 100, MtimeNs: t1.UnixNano()},
				{Name: "A1.srt", Path: "/MovieA/A1.srt", SizeByte: 10, MtimeNs: t1.UnixNano()},
			},
		},
		files: map[string]string{"/MovieA/A1.srt": "1\n00:00:00,000 --> 00:00:01,000\nhi\n"},
	}
	p := store.Pipeline{
		ID:   "p_m2a_dt",
		Name: "DT",
		Strm: store.StrmOptions{DirTimeCheck: true, UpdateMode: "incremental", Format: "path", URLEncode: true, Sub: true},
	}
	rec := &store.RunRecord{ID: "r1", TaskID: p.ID, TaskName: p.Name}

	// Pass 1: succeeds and persists dir_mtime:/MovieA = t1
	s1 := runner.ExecuteStrmModule(context.Background(), p, rec, "src", mock, dstSt, dstDrv, "/", "/", map[string]ResolvedPlugin{}, true, map[string]any{"sub": true}, false, nil, false)
	if s1.Created != 1 || s1.ExtraSynced != 1 {
		t.Fatalf("pass1 unexpected stats: %+v", s1)
	}
	// Simulate downstream scraper writing NFO and pushing local OS dir mtime far into future
	localMovieDir := filepath.Join(outDir, "MovieA")
	_ = os.WriteFile(filepath.Join(localMovieDir, "movie.nfo"), []byte("<movie/>"), 0o644)
	future := time.Now().Add(2 * time.Hour)
	_ = os.Chtimes(localMovieDir, future, future)

	// Advance remote mtime to t2 and add A2.mkv -> MUST NOT prune!
	mock.mu.Lock()
	mock.dirs["/"][0].MtimeNs = t2.UnixNano()
	mock.dirs["/MovieA"] = append(mock.dirs["/MovieA"], storage.Entry{Name: "A2.mkv", Path: "/MovieA/A2.mkv", SizeByte: 120, MtimeNs: t2.UnixNano()})
	mock.mu.Unlock()

	s2 := runner.ExecuteStrmModule(context.Background(), p, rec, "src", mock, dstSt, dstDrv, "/", "/", map[string]ResolvedPlugin{}, true, map[string]any{"sub": true}, false, nil, false)
	if s2.PrunedDirs != 0 || s2.Created != 1 {
		t.Fatalf("pass2 must not prune when remote mtime advanced despite future local ModTime, got %+v", s2)
	}

	// Pass 3: unchanged remote mtime -> MUST prune even with future local ModTime
	s3 := runner.ExecuteStrmModule(context.Background(), p, rec, "src", mock, dstSt, dstDrv, "/", "/", map[string]ResolvedPlugin{}, true, map[string]any{"sub": true}, false, nil, false)
	if s3.PrunedDirs != 1 {
		t.Fatalf("pass3 expected pruned=1, got %+v", s3)
	}

	// Sidecar failure test: must NOT persist dir_mtime and must clear existing record so next run retries
	mock.mu.Lock()
	mock.dirs["/"][0].MtimeNs = t2.Add(time.Minute).UnixNano()
	mock.dirs["/MovieA"] = append(mock.dirs["/MovieA"], storage.Entry{Name: "A2.srt", Path: "/MovieA/A2.srt", SizeByte: 12, MtimeNs: t2.UnixNano()})
	mock.files["/MovieA/A2.srt"] = "sub"
	mock.failReadPath = "/MovieA/A2.srt"
	mock.mu.Unlock()

	s4 := runner.ExecuteStrmModule(context.Background(), p, rec, "src", mock, dstSt, dstDrv, "/", "/", map[string]ResolvedPlugin{}, true, map[string]any{"sub": true}, false, nil, false)
	if s4.ExtraFailed != 1 {
		t.Fatalf("pass4 expected ExtraFailed=1, got %+v", s4)
	}
	if _, _, exists, _ := db.GetFileStateErr(p.ID, dirMtimeStateKey("/MovieA")); exists {
		t.Fatal("expected dir_mtime record cleared after sidecar failure")
	}
	// Now heal sidecar failure and verify next run does NOT prune and syncs A2.srt
	mock.mu.Lock()
	mock.failReadPath = ""
	mock.mu.Unlock()
	s5 := runner.ExecuteStrmModule(context.Background(), p, rec, "src", mock, dstSt, dstDrv, "/", "/", map[string]ResolvedPlugin{}, true, map[string]any{"sub": true}, false, nil, false)
	if s5.PrunedDirs != 0 || s5.ExtraSynced != 1 {
		t.Fatalf("pass5 expected pruned=0 and sidecar synced=1, got %+v", s5)
	}
}

func TestWaveM2A_StrmRenameInheritsParentSeasonAndNumericEp(t *testing.T) {
	namePlug := ResolvedPlugin{ID: "ext_name", Enabled: true, Config: map[string]any{"pattern": "{short}({cloud}).strm", "stripEnglishAlias": true}}
	cases := []struct {
		video string
		rel   string
		want  string
	}{
		{"01.mkv", "Show/Season 2/01.mkv", "Show S02E01(123pan).strm"},
		{"E05.mkv", "剧集/第二季/E05.mkv", "剧集S02E05(123pan).strm"},
		{"03.mkv", "Anime/Specials/03.mkv", "Anime S00E03(123pan).strm"},
		{"2024.mkv", "Movie/Season 1/2024.mkv", "Movie(123pan).strm"},
	}
	for _, tc := range cases {
		ctx := StrmNameContext{DriverType: "pan123", StorageName: "123", RelPath: tc.rel}
		got := BuildStrmFilenameWithContext(tc.video, ctx, namePlug, ResolvedPlugin{})
		if got != tc.want {
			t.Fatalf("video=%q rel=%q: got %q want %q", tc.video, tc.rel, got, tc.want)
		}
	}
}

func TestWaveM2A_LegacyRefreshPathMappingPlexCaseAndScrapeSource(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	srcDir := filepath.Join(dir, "src")
	dstDir := filepath.Join(dir, "dst")
	_ = os.MkdirAll(srcDir, 0o755)
	_ = os.MkdirAll(dstDir, 0o755)
	stSrc, _ := db.SaveStorage(store.Storage{Name: "SRC", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: srcDir}})
	stDst, _ := db.SaveStorage(store.Storage{Name: "DST", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: dstDir}})

	mw, _ := db.GetMediaWarpSettings()
	mw.PathMappings = []store.PathMapping{
		{StorageID: stDst.ID, StoragePrefix: "/strm", ServerPrefix: "/media/strm"},
	}
	_ = db.SaveMediaWarpSettings(mw)

	runner := NewRunner(db, nil)
	if got := runner.resolveMediaRefreshPath(stDst.ID, "/strm/movies"); got != "/media/strm/movies" {
		t.Fatalf("expected mapped path /media/strm/movies, got %q", got)
	}
	expectedLocal := filepath.Join(dstDir, "other")
	if got := runner.resolveMediaRefreshPath(stDst.ID, "/other"); filepath.Clean(got) != filepath.Clean(expectedLocal) {
		t.Fatalf("expected local joined path %q, got %q", expectedLocal, got)
	}

	// Plex case-insensitive Windows path matching
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"MediaContainer": map[string]any{
				"Directory": []map[string]any{
					{"key": "7", "Location": []map[string]any{{"path": `D:\Media\Movies`}}},
				},
			},
		})
	}))
	defer srv.Close()
	if key := lookupPlexSectionKey(context.Background(), srv.Client(), srv.URL, "tok", `d:/media/movies/Avatar`); key != "7" {
		t.Fatalf("expected plex section key 7 for case-insensitive windows path, got %q", key)
	}

	// Legacy strm_gen -> metadata_scrape should scan generated .strm dir (dstDir)
	_ = os.WriteFile(filepath.Join(srcDir, "TestShow.S01E01.mkv"), []byte("video"), 0o644)
	_ = db.SavePlugin("ext_name", true, map[string]any{"pattern": "{short}({cloud}).strm"})
	_ = db.SavePlugin("ext_scrape", true, map[string]any{"source": "tmdb", "lang": "zh-CN", "writeNfo": true})
	p, err := db.SavePipeline(store.Pipeline{
		Name:       "LegacyStrmThenScrape",
		Enabled:    true,
		SrcStorage: stSrc.ID,
		SrcPath:    "/",
		DstStorage: stDst.ID,
		DstPath:    "/",
		Modules: []store.TaskModule{
			{ID: "m1", Type: "strm_gen", Enabled: true, Order: 1, Config: map[string]any{"format": "path", "structure": "tree"}},
			{ID: "m2", Type: "metadata_scrape", Enabled: true, Order: 2, Config: map[string]any{"source": "tmdb", "lang": "zh-CN"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	rec, err := runner.Run(context.Background(), p.ID, "test", "", false, true)
	if err != nil {
		t.Fatalf("legacy run failed: %v", err)
	}
	// Verify STRM was generated in dstDir with renamed filename
	dstEntries, _ := os.ReadDir(dstDir)
	foundRenamed := false
	for _, de := range dstEntries {
		if strings.HasSuffix(de.Name(), ".strm") && strings.Contains(de.Name(), "S01E01") {
			foundRenamed = true
		}
	}
	if !foundRenamed {
		t.Fatalf("expected renamed .strm in dstDir, got entries=%v rec=%+v", dstEntries, rec)
	}
}
