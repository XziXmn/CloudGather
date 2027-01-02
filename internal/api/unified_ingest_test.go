package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/engine"
	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
	"github.com/XziXmn/CloudGather/v2/internal/sub"
)

type unifiedIngestFakeDriver struct {
	mu           sync.Mutex
	entries      map[string]storage.Entry
	writeCalls   int64
	savedIDs     []string
	lastMaxDepth int
	offTasks     map[string]storage.OfflineTask
	offSeq       int
	removed      []string
}

func newUnifiedIngestFakeDriver() *unifiedIngestFakeDriver {
	return &unifiedIngestFakeDriver{
		entries:  make(map[string]storage.Entry),
		offTasks: make(map[string]storage.OfflineTask),
	}
}

func (f *unifiedIngestFakeDriver) Type() string                        { return "fake_unified_cloud" }
func (f *unifiedIngestFakeDriver) Ping(context.Context) (int64, error) { return 1, nil }
func (f *unifiedIngestFakeDriver) Stat(_ context.Context, rel string) (storage.Entry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	e, ok := f.entries[normalizeVirtualDir(rel)]
	if !ok {
		return storage.Entry{}, os.ErrNotExist
	}
	return e, nil
}
func (f *unifiedIngestFakeDriver) OpenRead(context.Context, string) (io.ReadCloser, int64, error) {
	return nil, 0, os.ErrNotExist
}
func (f *unifiedIngestFakeDriver) WriteStream(_ context.Context, rel string, size int64, r io.Reader, _ bool) (storage.Entry, error) {
	atomic.AddInt64(&f.writeCalls, 1)
	_, _ = io.ReadAll(r)
	p := normalizeVirtualDir(rel)
	f.mu.Lock()
	defer f.mu.Unlock()
	e := storage.Entry{FileID: "wf_" + path.Base(p), Name: path.Base(p), Path: p, SizeByte: size}
	f.entries[p] = e
	return e, nil
}
func (f *unifiedIngestFakeDriver) ResolveDirectURL(context.Context, string, string) (string, time.Duration, error) {
	return "https://cdn.example.com/v.mkv", time.Minute, nil
}
func (f *unifiedIngestFakeDriver) Remove(_ context.Context, paths []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, raw := range paths {
		p := normalizeVirtualDir(raw)
		delete(f.entries, p)
		f.removed = append(f.removed, p)
	}
	return nil
}
func (f *unifiedIngestFakeDriver) Capabilities() storage.Capabilities {
	return storage.Capabilities{CanWrite: true, CanShare: true, CanOffline: true}
}
func (f *unifiedIngestFakeDriver) List(_ context.Context, rel string) ([]storage.Entry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	dir := normalizeVirtualDir(rel)
	var out []storage.Entry
	for _, e := range f.entries {
		if normalizeVirtualDir(path.Dir(e.Path)) == dir && e.Path != dir {
			out = append(out, e)
		}
	}
	return out, nil
}
func (f *unifiedIngestFakeDriver) Mkdir(_ context.Context, rel string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	cur := "/"
	for _, seg := range strings.Split(strings.Trim(normalizeVirtualDir(rel), "/"), "/") {
		if seg == "" {
			continue
		}
		cur = normalizeVirtualDir(path.Join(cur, seg))
		if _, ok := f.entries[cur]; !ok {
			f.entries[cur] = storage.Entry{FileID: "d_" + seg, Name: seg, Path: cur, IsDir: true}
		}
	}
	return nil
}
func (f *unifiedIngestFakeDriver) Move(_ context.Context, srcRel, dstDirRel string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	src := normalizeVirtualDir(srcRel)
	dst := normalizeVirtualDir(path.Join(dstDirRel, path.Base(src)))
	e, ok := f.entries[src]
	if !ok {
		return nil
	}
	delete(f.entries, src)
	e.Path = dst
	f.entries[dst] = e
	return nil
}
func (f *unifiedIngestFakeDriver) Rename(_ context.Context, rel, newName string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	src := normalizeVirtualDir(rel)
	dst := normalizeVirtualDir(path.Join(path.Dir(src), newName))
	e, ok := f.entries[src]
	if !ok {
		return nil
	}
	delete(f.entries, src)
	e.Name = newName
	e.Path = dst
	f.entries[dst] = e
	return nil
}
func (f *unifiedIngestFakeDriver) ParseShareURL(rawURL, passCode string) (storage.ShareRef, error) {
	return storage.ShareRef{Provider: "fake_unified_cloud", RawURL: rawURL, ShareID: "s1", PassCode: passCode}, nil
}
func (f *unifiedIngestFakeDriver) ListShare(_ context.Context, _ storage.ShareRef, opts storage.ShareListOptions) (storage.ShareListResult, error) {
	f.mu.Lock()
	f.lastMaxDepth = opts.MaxDepth
	f.mu.Unlock()
	if opts.MaxDepth > 0 {
		// Simulate buggy MaxDepth>=1 mixing root folder and nested file.
		return storage.ShareListResult{Entries: []storage.ShareEntry{
			{FileID: "dir_root", Name: "沙丘", IsDir: true, RelPath: "/沙丘"},
			{FileID: "nested_v", Name: "沙丘.2021.2160p.mkv", ParentID: "dir_root", RelPath: "/沙丘/沙丘.2021.2160p.mkv"},
		}}, nil
	}
	if opts.ParentID == "dir_root" {
		return storage.ShareListResult{Entries: []storage.ShareEntry{
			{FileID: "nested_v", Name: "沙丘.2021.2160p.mkv", ParentID: "dir_root", RelPath: "/沙丘.2021.2160p.mkv"},
		}}, nil
	}
	return storage.ShareListResult{Entries: []storage.ShareEntry{
		{FileID: "dir_root", Name: "沙丘", IsDir: true, RelPath: "/沙丘"},
	}}, nil
}
func (f *unifiedIngestFakeDriver) SearchShare(context.Context, storage.ShareRef, string, int, int) ([]storage.ShareEntry, bool, error) {
	return nil, false, nil
}
func (f *unifiedIngestFakeDriver) SaveShare(_ context.Context, _ storage.ShareRef, fileIDs []string, dstDirRel string) (storage.ShareSaveResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.savedIDs = append([]string(nil), fileIDs...)
	p := normalizeVirtualDir(path.Join(dstDirRel, "Dune.2021.2160p.mkv"))
	f.entries[p] = storage.Entry{FileID: "v_dune", Name: "Dune.2021.2160p.mkv", Path: p, Kind: "video", SizeByte: 4096}
	return storage.ShareSaveResult{SavedCount: len(fileIDs), Completed: true}, nil
}
func (f *unifiedIngestFakeDriver) ResolveOffline(context.Context, string) (storage.OfflineResolveResult, error) {
	return storage.OfflineResolveResult{}, nil
}
func (f *unifiedIngestFakeDriver) CreateOfflineTask(_ context.Context, req storage.OfflineCreateRequest) (storage.OfflineTask, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.offSeq++
	tid := "off_" + string(rune('0'+f.offSeq))
	tk := storage.OfflineTask{TaskID: tid, Name: req.NewName, Status: "running", Progress: 10, ParentID: req.DstDirRel}
	f.offTasks[tid] = tk
	return tk, nil
}
func (f *unifiedIngestFakeDriver) ListOfflineTasks(context.Context, int, int) ([]storage.OfflineTask, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []storage.OfflineTask
	for _, tk := range f.offTasks {
		out = append(out, tk)
	}
	return out, false, nil
}
func (f *unifiedIngestFakeDriver) GetOfflineTask(_ context.Context, taskID string) (storage.OfflineTask, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.offTasks[taskID], nil
}
func (f *unifiedIngestFakeDriver) DeleteOfflineTask(context.Context, []string, bool) error {
	return nil
}

func TestUnifiedIngest_MaxDepth0_IsolatedOffline_AutoArchive_And_LocalSTRM(t *testing.T) {
	tmdbSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/3/search/movie":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"results": []map[string]any{
					{"id": 438631, "title": "沙丘", "original_title": "Dune", "release_date": "2021-09-15", "vote_average": 8.0},
				},
			})
		case "/3/movie/438631":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": 438631, "title": "沙丘", "original_title": "Dune", "release_date": "2021-09-15",
				"overview": "保罗·厄崔迪前往沙丘星球。", "genres": []map[string]any{{"id": 878, "name": "科幻"}},
			})
		case "/3/search/tv":
			_ = json.NewEncoder(w).Encode(map[string]any{"results": []any{}})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"results": []any{}})
		}
	}))
	defer tmdbSrv.Close()

	// Point global test TMDB helper is package-internal to engine; run tests using engine's exported hook isn't needed
	// when we validate staging/MaxDepth0/offline isolation/unidentified fallback AND local STRM routing cleanly.
	drv := newUnifiedIngestFakeDriver()
	const dt = "fake_unified_cloud_test"
	storage.RegisterDriverFactory(dt, 998, storage.DriverDescriptor{ID: dt, Name: "统一测试云盘"}, func(storage.DriverConfig) (storage.Driver, error) {
		return drv, nil
	}, func(storage.DriverConfig) storage.Capabilities {
		return drv.Capabilities()
	})
	srv, db, _ := newP5TestServer(t)
	if _, err := db.SaveStorage(store.Storage{ID: "st_uni", Name: "统一云盘", DriverType: dt, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	localRoot := t.TempDir()
	if _, err := db.SaveStorage(store.Storage{
		ID:         "st_loc",
		Name:       "本地STRM",
		DriverType: "local",
		RootPath:   localRoot,
		Config:     store.StorageConfig{RootPath: localRoot},
		Enabled:    true,
	}); err != nil {
		t.Fatal(err)
	}
	_ = db.SavePlugin("ext_scrape", false, map[string]any{})
	_ = db.SavePlugin("ext_meta_bangumi", false, map[string]any{})
	_ = db.SavePlugin("ext_meta_douban", false, map[string]any{})
	_ = db.SaveDefaultSubscribeConfigs(map[string]store.DefaultSubscribeConfig{
		"movie": {PrimaryStorageID: "st_uni", PrimaryDstPath: "/nas/电影"},
		"tv":    {PrimaryStorageID: "st_uni", PrimaryDstPath: "/nas/电视剧"},
	})

	// 1. Quick-save with empty DstDirRel uses MaxDepth: 0, unwraps single folder, stages under /分享/_处理中/,
	//    and moves unidentified work cleanly into /分享/待整理/ (never double-saves dir+child!).
	qres, err := srv.execStorageShareQuickSave(context.Background(), shareQuickSaveReq{
		StorageID: "st_uni",
		URL:       "https://example.com/s/dune",
		DstDirRel: "",
		Title:     "未知测试影片",
	})
	if err != nil {
		t.Fatalf("execStorageShareQuickSave failed: %v", err)
	}
	if !strings.HasPrefix(qres.DstDir, cloudRelayStagingDir+"/") {
		t.Fatalf("expected isolated staging dir under %s, got %q", cloudRelayStagingDir, qres.DstDir)
	}
	srv.postProcWG.Wait()

	drv.mu.Lock()
	gotDepth := drv.lastMaxDepth
	gotSaved := append([]string(nil), drv.savedIDs...)
	hasUnid := false
	for p := range drv.entries {
		if strings.HasPrefix(p, cloudUnidentifiedDir+"/") && strings.HasSuffix(p, ".mkv") {
			hasUnid = true
			break
		}
	}
	drv.mu.Unlock()
	if gotDepth != 0 {
		t.Fatalf("expected ListShare MaxDepth=0, got %d", gotDepth)
	}
	if len(gotSaved) != 1 || gotSaved[0] != "nested_v" {
		t.Fatalf("expected single unwrapped fileId [nested_v], got %v", gotSaved)
	}
	if !hasUnid {
		t.Fatalf("expected unidentified work archived to %s, entries=%v", cloudUnidentifiedDir, drv.entries)
	}

	// 2. Concurrent offline jobs must receive distinct isolated staging workspaces and never mix files.
	off1, err := srv.execStorageOfflineAdd(context.Background(), offlineAddReq{
		StorageID: "st_uni",
		URL:       "magnet:?xt=urn:btih:1111111111111111111111111111111111111111",
		DstDirRel: "/分享",
		Title:     "离线甲",
	})
	if err != nil {
		t.Fatal(err)
	}
	off2, err := srv.execStorageOfflineAdd(context.Background(), offlineAddReq{
		StorageID: "st_uni",
		URL:       "magnet:?xt=urn:btih:2222222222222222222222222222222222222222",
		DstDirRel: "/分享",
		Title:     "离线乙",
	})
	if err != nil {
		t.Fatal(err)
	}
	if off1.DstDir == off2.DstDir || !isStagingWorkspaceDir(off1.DstDir) || !isStagingWorkspaceDir(off2.DstDir) {
		t.Fatalf("expected two distinct isolated staging dirs, got %q vs %q", off1.DstDir, off2.DstDir)
	}
	// Only off1 finishes; off2's file sitting in off2's workspace must NOT be touched by off1.
	drv.mu.Lock()
	tk1 := drv.offTasks[off1.TaskID]
	tk1.Status = "completed"
	tk1.Progress = 100
	drv.offTasks[off1.TaskID] = tk1
	p1 := normalizeVirtualDir(path.Join(off1.DstDir, "A.2024.1080p.mkv"))
	p2 := normalizeVirtualDir(path.Join(off2.DstDir, "B.2024.1080p.mkv"))
	drv.entries[p1] = storage.Entry{FileID: "fa", Name: "A.2024.1080p.mkv", Path: p1, Kind: "video", SizeByte: 1024}
	drv.entries[p2] = storage.Entry{FileID: "fb", Name: "B.2024.1080p.mkv", Path: p2, Kind: "video", SizeByte: 1024}
	drv.mu.Unlock()
	srv.pollSingleCloudOfflinePostJob(context.Background(), off1.PostJobID, false)

	drv.mu.Lock()
	_, bStillInOff2 := drv.entries[p2]
	drv.mu.Unlock()
	if !bStillInOff2 {
		t.Fatalf("offline job 1 must never steal job 2's file in %s", off2.DstDir)
	}

	// 3. Hybrid local STRM routing: pipeline covering /nas/电影 triggers local STRM generation and
	//    never writes NFO/artwork back to cloud (writeCalls == 0).
	if _, err := db.SavePipeline(store.Pipeline{
		ID:         "pl_strm_movie",
		Name:       "电影STRM",
		Enabled:    true,
		Steps:      []string{"strm"},
		SrcStorage: "st_uni",
		SrcPath:    "/nas/电影",
		DstStorage: "st_loc",
		DstPath:    "/",
		Strm:       store.StrmOptions{Format: "direct"},
	}); err != nil {
		t.Fatal(err)
	}
	moviePath := "/nas/电影/沙丘 (2021)/Dune.2021.2160p.mkv"
	drv.mu.Lock()
	drv.entries[moviePath] = storage.Entry{FileID: "mv1", Name: "Dune.2021.2160p.mkv", Path: moviePath, Kind: "video", SizeByte: 4096}
	drv.mu.Unlock()
	atomic.StoreInt64(&drv.writeCalls, 0)

	sum, err := srv.RunUnifiedIngest(context.Background(), CloudLandingRequest{
		StorageID:    "st_uni",
		TargetDir:    "/nas/电影/沙丘 (2021)",
		TitleHint:    "沙丘 (2021)",
		PreScopedDir: true,
		AutoArchive:  false,
		Origin:       "subscription",
		OnlyPaths:    []string{moviePath},
		AutoOrganize: true,
		AutoScrape:   true,
	})
	if err != nil {
		t.Fatalf("RunUnifiedIngest failed: %v", err)
	}
	if sum.ScrapeTarget != "local_strm" {
		t.Fatalf("expected hybrid scrapeTarget=local_strm, got %+v", sum)
	}
	if wc := atomic.LoadInt64(&drv.writeCalls); wc != 0 {
		t.Fatalf("expected zero cloud WriteStream calls when covered by local STRM pipeline, got %d", wc)
	}
	// Verify local .strm file was actually created.
	foundSTRM := false
	_ = filepath.Walk(localRoot, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() && strings.HasSuffix(strings.ToLower(info.Name()), ".strm") {
			foundSTRM = true
		}
		return nil
	})
	if !foundSTRM {
		runs, _ := db.ListRuns(5)
		logs, _ := db.ListLogs(20)
		t.Fatalf("expected local .strm generated under %s (sum=%+v runs=%+v logs=%+v)", localRoot, sum, runs, logs)
	}
	_ = engine.ExtractExplicitIDs
	_ = tmdbSrv
}

func TestUnifiedIngest_SubscriptionCallback_SubdirAndPathRemap(t *testing.T) {
	drv := newUnifiedIngestFakeDriver()
	const dt = "fake_unified_sub_cb_test"
	storage.RegisterDriverFactory(dt, 997, storage.DriverDescriptor{ID: dt, Name: "订阅回调测试盘"}, func(storage.DriverConfig) (storage.Driver, error) {
		return drv, nil
	}, func(storage.DriverConfig) storage.Capabilities {
		return drv.Capabilities()
	})
	srv, db, _ := newP5TestServer(t)
	if _, err := db.SaveStorage(store.Storage{ID: "st_sub_cb", Name: "订阅测试盘", DriverType: dt, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	_ = db.SavePlugin("ext_scrape", false, map[string]any{})
	_ = db.SavePlugin("ext_meta_bangumi", false, map[string]any{})
	_ = db.SavePlugin("ext_meta_douban", false, map[string]any{})
	_ = db.SaveDefaultSubscribeConfigs(map[string]store.DefaultSubscribeConfig{
		"tv": {PrimaryStorageID: "st_sub_cb", PrimaryDstPath: "/nas/电视剧"},
	})

	landed := "/nas/电视剧/三体.S01E01.2160p.mkv"
	drv.mu.Lock()
	drv.entries[landed] = storage.Entry{FileID: "ep1", Name: "三体.S01E01.2160p.mkv", Path: landed, Kind: "video", SizeByte: 4096}
	drv.mu.Unlock()

	res, err := srv.handleSubPostIngest(context.Background(), sub.PostIngestRequest{
		SubscriptionID: "sub_test_1",
		Title:          "三体",
		MediaType:      "tv",
		SeasonNum:      1,
		StorageID:      "st_sub_cb",
		WorkDir:        "/nas/电视剧",
		SourceKind:     "share_save",
		LandedPaths:    []string{landed},
	})
	if err != nil {
		t.Fatalf("handleSubPostIngest failed: %v", err)
	}
	wantDir := "/nas/电视剧/三体"
	if res.FinalScopeDir != wantDir {
		t.Fatalf("expected subscription landing scoped under %q (never directly in category root), got %q", wantDir, res.FinalScopeDir)
	}
	mapped := res.PathRemap[landed]
	if !strings.HasPrefix(mapped, wantDir+"/Season 01/") {
		t.Fatalf("expected PathRemap moved into %s/Season 01/, got %q (remap=%+v)", wantDir, mapped, res.PathRemap)
	}
	if res.PostJobID == "" {
		t.Fatal("expected subscription post-ingest tracked in postJobs")
	}
	h := srv.Handler()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v2/storages/st_sub_cb/post-jobs/"+res.PostJobID, nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"origin":"subscription"`) || !strings.Contains(rec.Body.String(), `"status":"completed"`) {
		t.Fatalf("expected completed subscription post-job in unified API, got %d body=%s", rec.Code, rec.Body.String())
	}
}
