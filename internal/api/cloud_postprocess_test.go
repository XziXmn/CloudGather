package api

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

type fakeCloudPostDriver struct {
	mu      sync.Mutex
	entries map[string]storage.Entry
	mkDirs  []string
	moves   [][2]string
	renames [][2]string
	offTask storage.OfflineTask
}

func newFakeCloudPostDriver() *fakeCloudPostDriver {
	return &fakeCloudPostDriver{
		entries: map[string]storage.Entry{
			"/电影/老电影.mkv": {FileID: "old1", Name: "老电影.mkv", Path: "/电影/老电影.mkv", SizeByte: 100},
		},
	}
}

func (f *fakeCloudPostDriver) Type() string                              { return "fake_cloud" }
func (f *fakeCloudPostDriver) Ping(context.Context) (int64, error)       { return 1, nil }
func (f *fakeCloudPostDriver) Stat(context.Context, string) (storage.Entry, error) {
	return storage.Entry{}, nil
}
func (f *fakeCloudPostDriver) OpenRead(context.Context, string) (io.ReadCloser, int64, error) {
	return nil, 0, storage.ErrNotSupported
}
func (f *fakeCloudPostDriver) WriteStream(context.Context, string, int64, io.Reader, bool) (storage.Entry, error) {
	return storage.Entry{}, storage.ErrNotSupported
}
func (f *fakeCloudPostDriver) ResolveDirectURL(context.Context, string, string) (string, time.Duration, error) {
	return "", 0, storage.ErrNotSupported
}
func (f *fakeCloudPostDriver) Remove(context.Context, []string) error { return nil }
func (f *fakeCloudPostDriver) Capabilities() storage.Capabilities {
	return storage.Capabilities{CanWrite: true, CanShare: true, CanOffline: true}
}
func (f *fakeCloudPostDriver) List(_ context.Context, relPath string) ([]storage.Entry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	dir := normalizeVirtualDir(relPath)
	var out []storage.Entry
	for _, e := range f.entries {
		if normalizeVirtualDir(path.Dir(e.Path)) == dir && e.Path != dir {
			out = append(out, e)
		}
	}
	return out, nil
}
func (f *fakeCloudPostDriver) Mkdir(_ context.Context, relPath string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	d := normalizeVirtualDir(relPath)
	f.mkDirs = append(f.mkDirs, d)
	f.entries[d] = storage.Entry{FileID: "dir_" + path.Base(d), Name: path.Base(d), Path: d, IsDir: true}
	return nil
}
func (f *fakeCloudPostDriver) Move(_ context.Context, srcRel, dstDirRel string) error {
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
	f.moves = append(f.moves, [2]string{src, dst})
	return nil
}
func (f *fakeCloudPostDriver) Rename(_ context.Context, relPath, newName string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	src := normalizeVirtualDir(relPath)
	dst := normalizeVirtualDir(path.Join(path.Dir(src), newName))
	e, ok := f.entries[src]
	if !ok {
		return nil
	}
	delete(f.entries, src)
	e.Name = newName
	e.Path = dst
	f.entries[dst] = e
	f.renames = append(f.renames, [2]string{src, dst})
	return nil
}
func (f *fakeCloudPostDriver) ParseShareURL(rawURL, passCode string) (storage.ShareRef, error) {
	return storage.ShareRef{Provider: "fake_cloud", RawURL: rawURL, ShareID: "s1", PassCode: passCode}, nil
}
func (f *fakeCloudPostDriver) ListShare(context.Context, storage.ShareRef, storage.ShareListOptions) (storage.ShareListResult, error) {
	return storage.ShareListResult{Entries: []storage.ShareEntry{{FileID: "new1", Name: "沙丘.2021.2160p.mkv", RelPath: "/沙丘.2021.2160p.mkv"}}}, nil
}
func (f *fakeCloudPostDriver) SearchShare(context.Context, storage.ShareRef, string, int, int) ([]storage.ShareEntry, bool, error) {
	return nil, false, nil
}
func (f *fakeCloudPostDriver) SaveShare(_ context.Context, _ storage.ShareRef, _ []string, dstDirRel string) (storage.ShareSaveResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := normalizeVirtualDir(path.Join(dstDirRel, "沙丘.2021.2160p.mkv"))
	f.entries[p] = storage.Entry{FileID: "new1", Name: "沙丘.2021.2160p.mkv", Path: p, SizeByte: 2048}
	return storage.ShareSaveResult{SavedCount: 1, Completed: true}, nil
}
func (f *fakeCloudPostDriver) ResolveOffline(context.Context, string) (storage.OfflineResolveResult, error) {
	return storage.OfflineResolveResult{}, nil
}
func (f *fakeCloudPostDriver) CreateOfflineTask(_ context.Context, req storage.OfflineCreateRequest) (storage.OfflineTask, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.offTask = storage.OfflineTask{TaskID: "ot_100", Name: req.NewName, Status: "running", Progress: 10}
	return f.offTask, nil
}
func (f *fakeCloudPostDriver) ListOfflineTasks(context.Context, int, int) ([]storage.OfflineTask, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return []storage.OfflineTask{f.offTask}, false, nil
}
func (f *fakeCloudPostDriver) GetOfflineTask(_ context.Context, taskID string) (storage.OfflineTask, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.offTask, nil
}
func (f *fakeCloudPostDriver) DeleteOfflineTask(context.Context, []string, bool) error { return nil }

func registerFakeCloudPostDriver(t *testing.T, drv *fakeCloudPostDriver) string {
	t.Helper()
	const dt = "fake_cloud_post_test"
	storage.RegisterDriverFactory(dt, 999, storage.DriverDescriptor{ID: dt, Name: "测试云盘"}, func(storage.DriverConfig) (storage.Driver, error) {
		return drv, nil
	}, func(storage.DriverConfig) storage.Capabilities {
		return drv.Capabilities()
	})
	return dt
}

func TestCloudPostProcess_QuickSaveAndOfflineLifecycle(t *testing.T) {
	drv := newFakeCloudPostDriver()
	dt := registerFakeCloudPostDriver(t, drv)
	srv, db, _ := newP5TestServer(t)
	if _, err := db.SaveStorage(store.Storage{ID: "st_fake_post", Name: "测试云盘", DriverType: dt, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	// Disable ext_scrape to keep this unit test offline & deterministic while verifying organize + post-job lifecycle.
	_ = db.SavePlugin("ext_scrape", false, map[string]any{})
	_ = db.SavePlugin("ext_meta_bangumi", false, map[string]any{})
	_ = db.SavePlugin("ext_meta_douban", false, map[string]any{})

	// 1. Quick-save now directly scopes into /电影/沙丘 (2021) without touching /电影/老电影.mkv.
	res, err := srv.execStorageShareQuickSave(context.Background(), shareQuickSaveReq{
		StorageID: "st_fake_post",
		URL:       "https://example.com/s/abc",
		DstDirRel: "/电影",
		Title:     "沙丘 (2021)",
	})
	if err != nil {
		t.Fatalf("execStorageShareQuickSave failed: %v", err)
	}
	if !res.PostProcessQueued || res.DstDir != "/电影/沙丘 (2021)" {
		t.Fatalf("expected PostProcessQueued=true and dstDir=/电影/沙丘 (2021), got %+v", res)
	}
	srv.postProcWG.Wait()

	drv.mu.Lock()
	_, oldStillAtRoot := drv.entries["/电影/老电影.mkv"]
	landedInTitleDir := false
	for p := range drv.entries {
		if strings.HasPrefix(p, "/电影/沙丘 (2021)/") && strings.HasSuffix(p, ".mkv") {
			landedInTitleDir = true
			break
		}
	}
	mkDirs := append([]string(nil), drv.mkDirs...)
	drv.mu.Unlock()
	if !oldStillAtRoot {
		t.Fatal("expected pre-existing file /电影/老电影.mkv untouched")
	}
	hasTitleDir := false
	for _, d := range mkDirs {
		if strings.Contains(d, "沙丘") {
			hasTitleDir = true
			break
		}
	}
	if !hasTitleDir || !landedInTitleDir {
		t.Fatalf("expected newly saved video placed directly in title folder, mkDirs=%v landed=%v", mkDirs, landedInTitleDir)
	}

	// 2. Offline add creates an independent cloud_offline_post_jobs row and does NOT run organize until completed.
	drv.mu.Lock()
	drv.mkDirs = nil
	drv.moves = nil
	drv.mu.Unlock()
	offRes, err := srv.execStorageOfflineAdd(context.Background(), offlineAddReq{
		StorageID: "st_fake_post",
		URL:       "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567",
		DstDirRel: "/电影",
		Title:     "星际穿越 (2014)",
	})
	if err != nil {
		t.Fatalf("execStorageOfflineAdd failed: %v", err)
	}
	if !offRes.AutoPostProcess || offRes.PostJobID == "" {
		t.Fatalf("expected offline add to register post-process job, got %+v", offRes)
	}

	// While still running -> progress updates, no organize yet.
	drv.mu.Lock()
	drv.offTask.Status = "running"
	drv.offTask.Progress = 55
	drv.mu.Unlock()
	srv.PollCloudOfflinePostJobs(context.Background())
	j, err := db.GetCloudOfflinePostJob(offRes.PostJobID)
	if err != nil || j.Status != "running" || j.Progress != 55 {
		t.Fatalf("expected job running at 55%%, got %+v err=%v", j, err)
	}

	// When completed and new file appears -> auto organizes into folder and marks completed.
	drv.mu.Lock()
	drv.offTask.Status = "completed"
	drv.offTask.Progress = 100
	drv.entries["/电影/Interstellar.2014.1080p.mkv"] = storage.Entry{FileID: "off1", Name: "Interstellar.2014.1080p.mkv", Path: "/电影/Interstellar.2014.1080p.mkv", SizeByte: 4096}
	drv.mu.Unlock()
	srv.PollCloudOfflinePostJobs(context.Background())

	j2, err := db.GetCloudOfflinePostJob(offRes.PostJobID)
	if err != nil || j2.Status != "completed" || j2.Progress != 100 {
		t.Fatalf("expected job completed after offline landing, got %+v err=%v", j2, err)
	}
	drv.mu.Lock()
	offMoves := len(drv.moves)
	_, oldStillAtRoot2 := drv.entries["/电影/老电影.mkv"]
	drv.mu.Unlock()
	if offMoves != 1 || !oldStillAtRoot2 {
		t.Fatalf("expected completed offline file organized cleanly without touching老电影.mkv, moves=%d old=%v", offMoves, oldStillAtRoot2)
	}

	// 3. GET /api/v2/storages/{id}/offline/post-jobs returns the completed job.
	h := srv.Handler()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v2/storages/st_fake_post/offline/post-jobs", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), offRes.PostJobID) {
		t.Fatalf("expected 200 post-jobs containing %s, got %d body=%s", offRes.PostJobID, rec.Code, rec.Body.String())
	}
}

func TestCloudPostProcess_DefaultShareDirAndProgressAPI(t *testing.T) {
	drv := newFakeCloudPostDriver()
	dt := registerFakeCloudPostDriver(t, drv)
	srv, db, _ := newP5TestServer(t)
	if _, err := db.SaveStorage(store.Storage{ID: "st_fake_def", Name: "默认测试云盘", DriverType: dt, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	_ = db.SavePlugin("ext_scrape", false, map[string]any{})
	_ = db.SavePlugin("ext_meta_bangumi", false, map[string]any{})
	_ = db.SavePlugin("ext_meta_douban", false, map[string]any{})

	// 1. Empty dstDirRel on quick-save defaults to "/分享", creates it, and exposes 3-step progress via API.
	qres, err := srv.execStorageShareQuickSave(context.Background(), shareQuickSaveReq{
		StorageID: "st_fake_def",
		URL:       "https://example.com/s/def1",
		DstDirRel: "",
		Title:     "沙丘 (2021)",
	})
	if err != nil {
		t.Fatalf("quick-save default dir failed: %v", err)
	}
	if qres.DstDir != "/分享" && !strings.HasPrefix(qres.DstDir, cloudRelayStagingDir+"/沙丘 (2021)_") || qres.PostJobID == "" {
		t.Fatalf("expected isolated staging dstDir under /分享/_处理中/沙丘 (2021)_ and postJobId set, got %+v", qres)
	}
	// ListActiveCloudOfflinePostJobs must exclude share_save jobs.
	activeJobs, err := db.ListActiveCloudOfflinePostJobs()
	if err != nil {
		t.Fatal(err)
	}
	for _, aj := range activeJobs {
		if aj.ID == qres.PostJobID {
			t.Fatalf("share_save job %s must not appear in ListActiveCloudOfflinePostJobs", qres.PostJobID)
		}
	}
	srv.postProcWG.Wait()

	h := srv.Handler()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v2/storages/st_fake_def/post-jobs/"+qres.PostJobID, nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"progress":100`) || !strings.Contains(rec.Body.String(), `"status":"completed"`) {
		t.Fatalf("expected completed share post-job progress, got %d body=%s", rec.Code, rec.Body.String())
	}

	// 2. Root "/" on manual SaveShare also stages under /分享/_处理中/ and returns PostJobID.
	sres, err := srv.execStorageShareSave(context.Background(), shareSaveReq{
		StorageID: "st_fake_def",
		URL:       "https://example.com/s/def2",
		FileIDs:   []string{"f1"},
		DstDirRel: "/",
		Title:     "沙丘 (2021)",
	})
	if err != nil {
		t.Fatalf("manual save default dir failed: %v", err)
	}
	if !strings.HasPrefix(sres.DstDir, cloudRelayStagingDir+"/沙丘 (2021)_") || sres.PostJobID == "" {
		t.Fatalf("expected manual save isolated staging dstDir and postJobId set, got %+v", sres)
	}
	srv.postProcWG.Wait()

	// 3. Offline add with "/" stages under /分享/_处理中/, ?refresh=1 updates downloadProgress, then completes organize.
	drv.mu.Lock()
	drv.mkDirs = nil
	drv.moves = nil
	drv.mu.Unlock()
	ores, err := srv.execStorageOfflineAdd(context.Background(), offlineAddReq{
		StorageID: "st_fake_def",
		URL:       "magnet:?xt=urn:btih:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		DstDirRel: "/",
		Title:     "星际穿越 (2014)",
	})
	if err != nil {
		t.Fatalf("offline add default dir failed: %v", err)
	}
	if !strings.HasPrefix(ores.DstDir, cloudRelayStagingDir+"/星际穿越 (2014)_") || ores.PostJobID == "" {
		t.Fatalf("expected offline isolated staging dstDir and postJobId set, got %+v", ores)
	}
	drv.mu.Lock()
	drv.offTask.Status = "running"
	drv.offTask.Progress = 50
	drv.mu.Unlock()
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v2/storages/st_fake_def/post-jobs/"+ores.PostJobID+"?refresh=1", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"downloadProgress":50`) {
		t.Fatalf("expected offline downloadProgress=50 via refresh=1, got %d body=%s", rec.Code, rec.Body.String())
	}

	// Simulate completion + landed file inside isolated staging dir + bypass 2s debounce via direct poll.
	drv.mu.Lock()
	drv.offTask.Status = "completed"
	drv.offTask.Progress = 100
	landed := normalizeVirtualDir(path.Join(ores.DstDir, "Interstellar.2014.1080p.mkv"))
	drv.entries[landed] = storage.Entry{FileID: "off2", Name: "Interstellar.2014.1080p.mkv", Path: landed, SizeByte: 4096}
	drv.mu.Unlock()
	srv.pollSingleCloudOfflinePostJob(context.Background(), ores.PostJobID, true)
	srv.postProcWG.Wait()

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v2/storages/st_fake_def/post-jobs/"+ores.PostJobID, nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"completed"`) || !strings.Contains(rec.Body.String(), `"progress":100`) {
		t.Fatalf("expected offline job completed via async organize, got %d body=%s", rec.Code, rec.Body.String())
	}

	// 4. List endpoint returns jobs for this storage.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v2/storages/st_fake_def/post-jobs", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), ores.PostJobID) || !strings.Contains(rec.Body.String(), qres.PostJobID) {
		t.Fatalf("expected post-jobs list to contain both jobs, got %d body=%s", rec.Code, rec.Body.String())
	}
}

type fakeSeasonTreeDriver struct {
	*fakeCloudPostDriver
	savedIDs []string
	savedDst string
}

func (f *fakeSeasonTreeDriver) ListShare(_ context.Context, _ storage.ShareRef, opts storage.ShareListOptions) (storage.ShareListResult, error) {
	if opts.ParentID == "wrap_root" {
		return storage.ShareListResult{
			Entries: []storage.ShareEntry{
				{FileID: "dir_s1", Name: "第一季", IsDir: true, RelPath: "/第一季"},
				{FileID: "dir_s2", Name: "第二季", IsDir: true, RelPath: "/第二季"},
			},
		}, nil
	}
	return storage.ShareListResult{
		Entries: []storage.ShareEntry{
			{FileID: "wrap_root", Name: "喜人奇妙夜合集", IsDir: true, RelPath: "/喜人奇妙夜合集"},
		},
	}, nil
}

func (f *fakeSeasonTreeDriver) SaveShare(_ context.Context, _ storage.ShareRef, fileIDs []string, dstDirRel string) (storage.ShareSaveResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.savedIDs = append([]string(nil), fileIDs...)
	f.savedDst = dstDirRel
	d1 := normalizeVirtualDir(path.Join(dstDirRel, "第一季"))
	d2 := normalizeVirtualDir(path.Join(dstDirRel, "第二季"))
	f.entries[d1] = storage.Entry{FileID: "d1", Name: "第一季", Path: d1, IsDir: true}
	f.entries[d2] = storage.Entry{FileID: "d2", Name: "第二季", Path: d2, IsDir: true}
	f.entries[d1+"/毕业派对：黄渤天放女团舞 - S01E23 [2160p].mp4"] = storage.Entry{
		FileID: "ep1", Name: "毕业派对：黄渤天放女团舞 - S01E23 [2160p].mp4",
		Path: d1 + "/毕业派对：黄渤天放女团舞 - S01E23 [2160p].mp4", SizeByte: 1000,
	}
	f.entries[d1+"/第2季 主题纯享.mp4"] = storage.Entry{
		FileID: "ext1", Name: "第2季 主题纯享.mp4",
		Path: d1 + "/第2季 主题纯享.mp4", SizeByte: 500,
	}
	f.entries[d1+"/花絮幕后.mp4"] = storage.Entry{
		FileID: "ext2", Name: "花絮幕后.mp4",
		Path: d1 + "/花絮幕后.mp4", SizeByte: 400,
	}
	return storage.ShareSaveResult{SavedCount: len(fileIDs), Completed: true}, nil
}

func TestCloudPostProcess_TitleHintAndPreserveSeasonFolders(t *testing.T) {
	if got := deriveOrganizeFolderName("《喜人奇妙夜3》(2026)【更至01-02期】【4K 超高清】【内置中文字幕】", "毕业派对：黄渤天放女团舞PK.mp4"); got != "喜人奇妙夜3 (2026)" {
		t.Fatalf("unexpected folder from book title hint: %q", got)
	}
	if got := deriveOrganizeFolderName("👑👑👑【更新至 12.26 集】【喜人奇妙夜 第三季（2026）】【4K 60FPS】", "毕业派对：黄渤天放女团舞PK.mp4"); got != "喜人奇妙夜 第三季 (2026)" {
		t.Fatalf("unexpected folder from bracket title hint: %q", got)
	}

	base := newFakeCloudPostDriver()
	drv := &fakeSeasonTreeDriver{fakeCloudPostDriver: base}
	const dt = "fake_season_tree_test"
	storage.RegisterDriverFactory(dt, 998, storage.DriverDescriptor{ID: dt, Name: "分季测试云盘"}, func(storage.DriverConfig) (storage.Driver, error) {
		return drv, nil
	}, func(storage.DriverConfig) storage.Capabilities {
		return drv.Capabilities()
	})
	srv, db, _ := newP5TestServer(t)
	if _, err := db.SaveStorage(store.Storage{ID: "st_season_tree", Name: "分季测试云盘", DriverType: dt, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	_ = db.SavePlugin("ext_scrape", false, map[string]any{})
	_ = db.SavePlugin("ext_meta_bangumi", false, map[string]any{})
	_ = db.SavePlugin("ext_meta_douban", false, map[string]any{})

	res, err := srv.execStorageShareQuickSave(context.Background(), shareQuickSaveReq{
		StorageID: "st_season_tree",
		URL:       "https://example.com/s/seasonpack",
		DstDirRel: "",
		Title:     "《喜人奇妙夜3》(2026)【更至01-02期】【4K 超高清】",
	})
	if err != nil {
		t.Fatalf("quick-save season tree failed: %v", err)
	}
	if !strings.HasPrefix(res.DstDir, cloudRelayStagingDir+"/喜人奇妙夜3 (2026)_") {
		srv.postProcWG.Wait()
		t.Fatalf("expected isolated staging under /分享/_处理中/喜人奇妙夜3 (2026)_, got %q", res.DstDir)
	}
	srv.postProcWG.Wait()

	drv.mu.Lock()
	ids := append([]string(nil), drv.savedIDs...)
	renames := append([][2]string(nil), drv.renames...)
	drv.mu.Unlock()
	if len(ids) != 2 || ids[0] != "dir_s1" || ids[1] != "dir_s2" {
		t.Fatalf("expected unwrapped season folder IDs [dir_s1 dir_s2], got %v", ids)
	}
	// When unidentified, keep original filenames safely without blind renaming.
	if len(renames) != 0 {
		t.Fatalf("expected unidentified show filenames preserved safely, got renames=%v", renames)
	}
}

func TestPluginsMaskReflectsSystemTMDBKeyWithoutLeak(t *testing.T) {
	srv, db, _ := newP5TestServer(t)
	sys := store.DefaultSystemSettings()
	sys.TmdbAPIKey = "tmdb_sys_only_secret_999"
	if err := db.SaveSystemSettings(sys); err != nil {
		t.Fatal(err)
	}
	// Ensure ext_meta_tmdb plugin config itself has no tmdbApiKey.
	if err := db.SavePlugin("ext_meta_tmdb", true, map[string]any{"useProxy": true, "proxyUrl": ""}); err != nil {
		t.Fatal(err)
	}

	h := srv.Handler()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v2/plugins", nil))
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v2/plugins failed: %d %s", rec.Code, body)
	}
	if strings.Contains(body, "tmdb_sys_only_secret_999") {
		t.Fatal("GET /api/v2/plugins must NEVER leak plaintext TMDB key")
	}
	if !strings.Contains(body, `"hasTmdbKey":true`) {
		t.Fatalf("expected ext_meta_tmdb to report hasTmdbKey=true from SystemSettings, got %s", body)
	}
}
