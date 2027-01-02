package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
	"github.com/fsnotify/fsnotify"
	"github.com/robfig/cron/v3"
)

// --- merged from round11_webhook_test.go ---

func TestApplyWebhookPluginOverrides(t *testing.T) {
	base := map[string]ResolvedPlugin{
		"meta_scrape": {
			ID:      "meta_scrape",
			Enabled: true,
			Config: map[string]any{
				"tmdbApiKey": "real-secret",
				"proxyUrl":   "http://user:pw@proxy:7890",
				"lang":       "zh-CN",
				"maxActors":  10,
			},
		},
		"disabled_plugin": {
			ID:      "disabled_plugin",
			Enabled: false,
			Config:  map[string]any{"mode": "safe"},
		},
	}

	ov := map[string]map[string]any{
		"meta_scrape": {
			"tmdbApiKey":  "evil-key",
			"proxyUrl":    "http://evil:9999",
			"host":        "evil.local",
			"endpoint":    "http://evil.local/ep",
			"authHeader":  "Bearer evil",
			"secretToken": "evil",
			"lang":        "en-US",
			"maxActors":   5,
		},
		"disabled_plugin": {
			"enabled": true,
			"mode":    "changed",
		},
		"unknown_plugin": {
			"enabled": true,
			"foo":     "bar",
		},
	}

	got := ApplyWebhookPluginOverrides(base, ov)

	ms := got["meta_scrape"]
	if ms.Config["tmdbApiKey"] != "real-secret" || ms.Config["proxyUrl"] != "http://user:pw@proxy:7890" {
		t.Fatalf("sensitive keys were overwritten: %+v", ms.Config)
	}
	if _, ok := ms.Config["host"]; ok {
		t.Fatalf("blocked key host leaked into config: %+v", ms.Config)
	}
	if _, ok := ms.Config["endpoint"]; ok {
		t.Fatalf("blocked key endpoint leaked into config: %+v", ms.Config)
	}
	if _, ok := ms.Config["authHeader"]; ok {
		t.Fatalf("blocked key authHeader leaked into config: %+v", ms.Config)
	}
	if _, ok := ms.Config["secretToken"]; ok {
		t.Fatalf("blocked key secretToken leaked into config: %+v", ms.Config)
	}
	if ms.Config["lang"] != "en-US" || ms.Config["maxActors"] != 5 {
		t.Fatalf("safe override keys were not applied: %+v", ms.Config)
	}

	dp := got["disabled_plugin"]
	if dp.Enabled {
		t.Fatal("webhook must not enable globally disabled plugin")
	}
	if _, exists := got["unknown_plugin"]; exists {
		t.Fatal("webhook must ignore unknown plugin IDs")
	}

	// Ensure base map was not mutated.
	if base["meta_scrape"].Config["lang"] != "zh-CN" {
		t.Fatal("base plugin map was mutated in place")
	}
}

// --- merged from round12b_engine_test.go ---

func TestRound12BCollectPipelineStrmOutputsSafety(t *testing.T) {
	// file_sync -> strm_gen without explicit output.storageId must NOT inherit file_sync output
	p1 := store.Pipeline{
		SrcStorage: "st_src",
		SrcPath:    "/src",
		DstStorage: "st_strm",
		DstPath:    "/strm",
		Workflow: &store.WorkflowSpec{
			Version: 2,
			Nodes: []store.WorkflowNode{
				{ID: "n1", Type: "file_sync", Enabled: true, Output: &store.WorkflowEndpoint{Mode: "explicit", StorageID: "st_mid", Path: "/mid_videos"}},
				{ID: "n2", Type: "strm_gen", Enabled: true, Input: &store.WorkflowEndpoint{Mode: "prev"}},
			},
		},
	}
	outs1 := CollectPipelineStrmOutputs(p1)
	if len(outs1) != 1 || outs1[0].StorageID != "st_strm" || outs1[0].Path != "/strm" {
		t.Fatalf("expected strm_gen output to be st_strm:/strm (not /mid_videos), got %+v", outs1)
	}

	// Pure file_sync workflow must return empty slice so clearPipelineOutput never wipes video dirs
	p2 := store.Pipeline{
		SrcStorage: "st_src",
		SrcPath:    "/src",
		DstStorage: "st_vid",
		DstPath:    "/videos",
		Workflow: &store.WorkflowSpec{
			Version: 2,
			Nodes: []store.WorkflowNode{
				{ID: "n1", Type: "file_sync", Enabled: true, Output: &store.WorkflowEndpoint{Mode: "explicit", StorageID: "st_vid", Path: "/videos"}},
			},
		},
	}
	if outs2 := CollectPipelineStrmOutputs(p2); len(outs2) != 0 {
		t.Fatalf("expected empty STRM outputs for pure file_sync workflow, got %+v", outs2)
	}

	// Multiple strm_gen nodes writing to the same dir must preserve both NodeID/SrcStorageID entries
	p3 := store.Pipeline{
		DstStorage: "st_strm",
		DstPath:    "/strm",
		Workflow: &store.WorkflowSpec{
			Version: 2,
			Nodes: []store.WorkflowNode{
				{ID: "s1", Type: "strm_gen", Enabled: true, Input: &store.WorkflowEndpoint{Mode: "explicit", StorageID: "st_123", Path: "/m1"}, Output: &store.WorkflowEndpoint{Mode: "explicit", StorageID: "st_strm", Path: "/strm"}},
				{ID: "s2", Type: "strm_gen", Enabled: true, Input: &store.WorkflowEndpoint{Mode: "explicit", StorageID: "st_gy", Path: "/m2"}, Output: &store.WorkflowEndpoint{Mode: "explicit", StorageID: "st_strm", Path: "/strm"}},
			},
		},
	}
	if outs3 := CollectPipelineStrmOutputs(p3); len(outs3) != 2 {
		t.Fatalf("expected 2 targets preserved for same-dir multi-strm_gen nodes, got %+v", outs3)
	}
}

func TestRound12BNumericMovieTitlesAndCloudTagTruncation(t *testing.T) {
	namePl := ResolvedPlugin{
		ID:      "ext_rename",
		Enabled: true,
		Config:  map[string]any{"pattern": "{short}{(,cloud,)}.strm", "cloudLabel": "guangya"},
	}
	isoPl := ResolvedPlugin{ID: "ext_iso", Enabled: false}

	got1917 := BuildStrmFilenameWithContext("1917.2019.2160p.mkv", StrmNameContext{RelPath: "电影/1917.2019.2160p.mkv"}, namePl, isoPl)
	if !strings.Contains(got1917, "1917") || strings.Contains(got1917, "电影") {
		t.Fatalf("expected 1917 preserved and not replaced with 电影, got %q", got1917)
	}
	got300 := BuildStrmFilenameWithContext("300.2006.1080p.mkv", StrmNameContext{RelPath: "电影/300.2006.1080p.mkv"}, namePl, isoPl)
	if !strings.Contains(got300, "300") || strings.Contains(got300, "电影") {
		t.Fatalf("expected 300 preserved and not replaced with 电影, got %q", got300)
	}

	ctx := AnalyzeMediaPath("电影/1917.2019.1080p.mkv")
	if ctx.Title != "1917" {
		t.Fatalf("expected AnalyzeMediaPath title=1917, got %q", ctx.Title)
	}

	longName := strings.Repeat("A", 240) + "(my_custom_pan).strm"
	san := SanitizeFilenameText(longName, "_", true, true)
	if len(san) > 230 {
		t.Fatalf("expected sanitized length <= 230, got %d (%q)", len(san), san)
	}
	if !strings.HasSuffix(san, "(my_custom_pan).strm") {
		t.Fatalf("expected dynamic cloud tag preserved after truncation, got %q", san)
	}
	// Trailing dots before extension must be trimmed after truncation
	dotName := "CON." + strings.Repeat(".", 225) + ".strm"
	if got := SanitizeFilenameText(dotName, "_", true, true); len(got) > 230 || strings.Contains(got, "..strm") {
		t.Fatalf("unexpected trailing dot/length output: %q", got)
	}
}

func TestRound12BDelayedCleanupLockedToSrcPath(t *testing.T) {
	root := t.TempDir()
	inDir := filepath.Join(root, "incoming")
	libDir := filepath.Join(root, "library")
	_ = os.MkdirAll(inDir, 0o755)
	_ = os.MkdirAll(libDir, 0o755)
	outsideFile := filepath.Join(libDir, "precious.mkv")
	_ = os.WriteFile(outsideFile, []byte("keep"), 0o644)

	db, err := store.Open(filepath.Join(t.TempDir(), "r12b_clean.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	st, err := db.SaveStorage(store.Storage{Name: "L", DriverType: "local", Config: store.StorageConfig{RootPath: root}, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	pl, err := db.SavePipeline(store.Pipeline{
		Name:       "P",
		Enabled:    true,
		SrcStorage: st.ID,
		SrcPath:    "/incoming",
		DstStorage: st.ID,
		DstPath:    "/strm",
		Steps:      []string{"strm"},
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = db.EnqueueDeletionItem(pl.ID, pl.Name, outsideFile, outsideFile, "test", 4, 0)
	q, err := db.ListCleanupQueue()
	if err != nil || len(q) != 1 {
		t.Fatalf("expected 1 cleanup item, got %d err=%v", len(q), err)
	}
	deleted, blocked := VerifyAndDeleteCleanup(db, []int64{q[0].ID})
	if deleted != 0 || blocked != 1 {
		t.Fatalf("expected outside SrcPath deletion blocked, got deleted=%d blocked=%d", deleted, blocked)
	}
	if _, err := os.Stat(outsideFile); err != nil {
		t.Fatalf("outside file must remain intact: %v", err)
	}
}

// --- merged from round13b_engine_scheduler_test.go ---

func TestRound13BSchedulerStartResetAndReloadTimeout(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "r13b_sched.db")
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	runner := NewRunner(db, func(string, any) {})
	sch := NewScheduler(db, runner)

	// 1. Reload when old watcher WG does not exit within timeout must return error (no duplicate watcher).
	var wg sync.WaitGroup
	wg.Add(1)
	defer wg.Done()
	sch.mu.Lock()
	sch.started = true
	sch.stopped = false
	sch.watchWG = &wg
	sch.mu.Unlock()
	if err := sch.Reload(); err == nil {
		t.Fatal("expected Reload to return error when old watcher WG times out")
	}
	sch.mu.Lock()
	hasDrain := sch.drainingWG != nil
	sch.mu.Unlock()
	if !hasDrain {
		t.Fatal("expected drainingWG recorded on watcher timeout")
	}

	// 2. Start failure resets started=false and cron=nil.
	_ = db.Close()
	sch2 := NewScheduler(db, runner)
	if err := sch2.Start(context.Background()); err == nil {
		t.Fatal("expected Start to fail on closed DB")
	}
	sch2.mu.Lock()
	started := sch2.started
	cronNil := sch2.cron == nil
	sch2.mu.Unlock()
	if started || !cronNil {
		t.Fatalf("expected started=false and cron=nil after failed Start, got started=%v cronNil=%v", started, cronNil)
	}
}

// --- merged from round14a_cleanup_sched_test.go ---

func TestRound14AWebhookPluginDenyListAndCleanupSafetyAndScheduler(t *testing.T) {
	// 1. Blocked high-risk plugin IDs ignored & ext_delay clamped.
	base := map[string]ResolvedPlugin{
		"ext_rewrite": {ID: "ext_rewrite", Enabled: true, Config: map[string]any{"from": "a", "to": "b"}},
		"ext_thumb":   {ID: "ext_thumb", Enabled: true, Config: map[string]any{"sec": 12}},
		"ext_delay":   {ID: "ext_delay", Enabled: true, Config: map[string]any{"minMs": 100, "maxMs": 300}},
	}
	res := ApplyWebhookPluginOverrides(base, map[string]map[string]any{
		"ext_rewrite": {"from": ".*", "to": "https://evil.tld"},
		"ext_thumb":   {"enabled": false, "sec": 99999},
		"ext_delay":   {"minMs": 999999, "maxMs": 100},
	})
	if res["ext_rewrite"].Config["to"] != "b" {
		t.Fatalf("expected ext_rewrite untouched by webhook, got %+v", res["ext_rewrite"])
	}
	if !res["ext_thumb"].Enabled || res["ext_thumb"].Config["sec"] != 12 {
		t.Fatalf("expected ext_thumb untouched by webhook, got %+v", res["ext_thumb"])
	}
	if res["ext_delay"].Config["minMs"] != 5000 || res["ext_delay"].Config["maxMs"] != 5000 {
		t.Fatalf("expected ext_delay clamped to 5000, got %+v", res["ext_delay"])
	}

	// 2. Cleanup fail-closed on empty/malformed due_at & remote IsDir.
	root := t.TempDir()
	srcDir := filepath.Join(root, "src")
	dstDir := filepath.Join(root, "dst")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fPath := filepath.Join(srcDir, "video.mkv")
	payload := []byte("0123456789")
	if err := os.WriteFile(fPath, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(payload)
	hexHash := hex.EncodeToString(sum[:])

	db, err := store.Open(filepath.Join(root, "r14a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	stSrc, _ := db.SaveStorage(store.Storage{Name: "S", DriverType: "local", Config: store.StorageConfig{RootPath: srcDir}, Enabled: true})
	stDst, _ := db.SaveStorage(store.Storage{Name: "D", DriverType: "local", Config: store.StorageConfig{RootPath: dstDir}, Enabled: true})
	pl, _ := db.SavePipeline(store.Pipeline{Name: "P", Enabled: true, SrcStorage: stSrc.ID, SrcPath: "/", DstStorage: stDst.ID, DstPath: "/"})

	// Empty/malformed due_at must block and keep local file.
	cid, err := db.EnqueueCleanup(store.CleanupItem{
		TaskID: pl.ID, Task: "P", File: fPath, TargetRef: stDst.ID + ":/",
		ExpectedSize: int64(len(payload)), ExpectedHash: hexHash, Status: "ready",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = db.SQL().Exec(`UPDATE deletion_queue SET due_at='not-a-date' WHERE id=?`, cid)
	del, blk := VerifyAndDeleteCleanup(db, []int64{cid})
	if del != 0 || blk != 1 {
		t.Fatalf("expected malformed due_at blocked (del=0, blk=1), got del=%d blk=%d", del, blk)
	}
	if _, serr := os.Stat(fPath); serr != nil {
		t.Fatalf("local file must still exist after blocked cleanup: %v", serr)
	}

	// Valid past due_at pointing to a remote DIRECTORY must be blocked.
	past := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	_, _ = db.SQL().Exec(`UPDATE deletion_queue SET status='ready', due_at=? WHERE id=?`, past, cid)
	del2, blk2 := VerifyAndDeleteCleanup(db, []int64{cid})
	if del2 != 0 || blk2 != 1 {
		t.Fatalf("expected remote dir TargetRef blocked (del=0, blk=1), got del=%d blk=%d", del2, blk2)
	}

	// 3. Scheduler.Reload timeout keeps current cronCancel alive until watcher drains.
	runner := NewRunner(db, func(string, any) {})
	sch := NewScheduler(db, runner)
	var wg sync.WaitGroup
	wg.Add(1)
	cronCanceled := false
	sch.mu.Lock()
	sch.started = true
	sch.stopped = false
	sch.watchWG = &wg
	sch.cronCancel = func() { cronCanceled = true }
	sch.mu.Unlock()
	if err := sch.Reload(); err == nil {
		t.Fatal("expected Reload error on watcher timeout")
	}
	if cronCanceled {
		t.Fatal("expected old cronCancel NOT called while watcher is still draining")
	}
	wg.Done()
	time.Sleep(150 * time.Millisecond)
	sch.Stop()
}

// --- merged from round15_deep_test.go ---

func TestRound15DeepEngineSchedulerStrmFixes(t *testing.T) {
	// 1. CompareContent normalization ignores valid unexpired HMAC signature churn, refreshes expiring/changed URLs.
	futureExp := time.Now().Add(2 * time.Hour).Unix()
	soonExp := time.Now().Add(2 * time.Minute).Unix()
	u1 := fmt.Sprintf("http://127.0.0.1:8086/play/id/st1/123?exp=%d&sig=oldsig", futureExp)
	u2 := fmt.Sprintf("http://127.0.0.1:8086/play/id/st1/123?exp=%d&sig=newsig", futureExp+300)
	if normalizeStrmContentForCompare(u1, true) != normalizeStrmContentForCompare(u2, false) {
		t.Fatal("expected valid unexpired HMAC URLs to normalize equal")
	}
	uSoon := fmt.Sprintf("http://127.0.0.1:8086/play/id/st1/123?exp=%d&sig=oldsig", soonExp)
	if normalizeStrmContentForCompare(uSoon, true) == normalizeStrmContentForCompare(u2, false) {
		t.Fatal("expected soon-expiring HMAC URL to force refresh")
	}
	p1 := fmt.Sprintf("http://127.0.0.1:8086/play/s/%d/abc/id/st1/123/disc.iso", futureExp)
	p2 := fmt.Sprintf("http://127.0.0.1:8086/play/s/%d/xyz/id/st1/123/disc.iso", futureExp+600)
	if normalizeStrmContentForCompare(p1, true) != normalizeStrmContentForCompare(p2, false) {
		t.Fatal("expected path-signed /play/s/ URLs to normalize equal when unexpired")
	}

	// 2. isLeafLocalDir refuses pruning BDMV directory; isExactSidecarOfStem allows 4-part subtitle chains.
	bdmvDir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(bdmvDir, "BDMV"), 0o755)
	if isLeafLocalDir(bdmvDir) {
		t.Fatal("isLeafLocalDir must NOT treat BDMV root as prunable leaf")
	}
	if !isExactSidecarOfStem("Movie.zh-hans.forced.sdh.ass", "Movie") {
		t.Fatal("expected 4-part subtitle sidecar chain matched")
	}
	if isExactSidecarOfStem("Movie.2024.nfo", "Movie") {
		t.Fatal("expected year suffix .2024.nfo NOT matched as sidecar")
	}

	// 3. ext_name sanitizes Windows illegal characters; EffectivePlugins preserves overrides missing from global table.
	built := BuildStrmFilenameWithContext("Matrix: Reloaded?.mkv", StrmNameContext{StorageName: "123pan"}, ResolvedPlugin{
		ID: "ext_name", Enabled: true, Config: map[string]any{"pattern": "{short}({cloud}).strm"},
	}, ResolvedPlugin{})
	if strings.ContainsAny(built, `<>:"/\|?*`) {
		t.Fatalf("BuildStrmFilenameWithContext leaked illegal chars: %q", built)
	}
	eff := EffectivePlugins(nil, map[string]map[string]any{"custom_x": {"enabled": true, "foo": "bar"}})
	if cx, ok := eff["custom_x"]; !ok || !cx.Enabled || cx.Config["foo"] != "bar" {
		t.Fatalf("EffectivePlugins dropped override missing from global list: %+v", eff)
	}

	// 4. verifyOneCleanupItem blocks empty ExpectedHash (fail-closed).
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "r15.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	srcRoot := filepath.Join(dir, "src")
	dstRoot := filepath.Join(dir, "dst")
	_ = os.MkdirAll(srcRoot, 0o755)
	_ = os.MkdirAll(dstRoot, 0o755)
	srcFile := filepath.Join(srcRoot, "a.mkv")
	_ = os.WriteFile(srcFile, []byte("hello"), 0o644)
	_ = os.WriteFile(filepath.Join(dstRoot, "a.mkv"), []byte("hello"), 0o644)
	stSrc, _ := db.SaveStorage(store.Storage{Name: "S", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: srcRoot}})
	stDst, _ := db.SaveStorage(store.Storage{Name: "D", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: dstRoot}})
	pl, _ := db.SavePipeline(store.Pipeline{Name: "P15", Enabled: true, SrcStorage: stSrc.ID, SrcPath: "/", DstStorage: stDst.ID, DstPath: "/"})
	cid, _ := db.EnqueueCleanup(store.CleanupItem{
		TaskID: pl.ID, Task: pl.Name, File: srcFile, TargetRef: stDst.ID + ":/a.mkv",
		ExpectedSize: 5, ExpectedHash: "", Due: time.Now().Add(-time.Hour).Format(time.RFC3339), Status: "ready",
	})
	if del, blk := VerifyAndDeleteCleanup(db, []int64{cid}); del != 0 || blk != 1 {
		t.Fatalf("expected empty ExpectedHash blocked (fail-closed), got del=%d blk=%d", del, blk)
	}

	// 5. AuditLocalLibraryContext decodes Chinese file:// URL, tolerates missing/bad subdirs, skips years as MISSING.
	libDir := filepath.Join(dir, "lib")
	showDir := filepath.Join(libDir, "中文剧集 (2024)", "Season 01")
	_ = os.MkdirAll(showDir, 0o755)
	realVid := filepath.Join(dir, "电影测试.mkv")
	_ = os.WriteFile(realVid, []byte("v"), 0o644)
	fileURL := "file://" + filepath.ToSlash(realVid)
	if len(realVid) >= 2 && realVid[1] == ':' {
		fileURL = "file:///" + url.PathEscape(realVid[:2]) + "/" + url.PathEscape(filepath.Base(realVid))
		fileURL = "file:///" + strings.ReplaceAll(filepath.ToSlash(realVid), filepath.Base(realVid), url.PathEscape(filepath.Base(realVid)))
	}
	_ = os.WriteFile(filepath.Join(libDir, "电影测试 (2024).strm"), []byte(fileURL), 0o644)
	_ = os.WriteFile(filepath.Join(showDir, "S01E01.strm"), []byte("https://cdn.example.com/1"), 0o644)
	_ = os.WriteFile(filepath.Join(showDir, "S01E03.strm"), []byte("https://cdn.example.com/3"), 0o644)
	_ = os.MkdirAll(filepath.Join(libDir, "@eaDir"), 0o755)
	_ = os.WriteFile(filepath.Join(libDir, "@eaDir", "junk.strm"), []byte("bad"), 0o644)
	assets, stats, err := AuditLocalLibraryContext(context.Background(), db, libDir)
	if err != nil {
		t.Fatalf("AuditLocalLibraryContext failed: %v", err)
	}
	if stats["deadLink"] != 0 || stats["missing"] != 1 {
		t.Fatalf("unexpected audit stats: %+v assets=%+v", stats, assets)
	}

	// 6. Runner Shutdown race safety & Scheduler Stop prevents concurrent Reload resurrection.
	runner := NewRunner(db, nil)
	sched := NewScheduler(db, runner)
	if err := sched.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	sched.Stop()
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = sched.Reload()
		}()
	}
	wg.Wait()
	sched.mu.Lock()
	resurrected := sched.cron != nil
	sched.mu.Unlock()
	if resurrected {
		t.Fatal("Scheduler.Reload resurrected cron after Stop()")
	}
	if !shouldIgnoreWatchEvent(fsnotify.Event{Name: "/a/b.tmp", Op: fsnotify.Write}) {
		t.Fatal("expected .tmp watch event ignored")
	}
	if !shouldIgnoreWatchEvent(fsnotify.Event{Name: "/a/b.mkv", Op: fsnotify.Chmod}) {
		t.Fatal("expected Chmod watch event ignored")
	}
	shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	runner.Shutdown(shutCtx)
	if _, err := runner.Run(context.Background(), pl.ID, "manual", "", false, false); err == nil {
		t.Fatal("expected Runner.Run rejected after Shutdown")
	}
}

// --- merged from round7_alignment_test.go ---

func openR7TestDB(t *testing.T) *store.DB {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "cirro_r7.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestProtectionProcessScoped_SubpathIsolation(t *testing.T) {
	dir := t.TempDir()
	mgr := NewStrmProtectionManagerForPipeline(dir, "pl_scope", 1, 2, 0.2)

	// Record a sibling directory file under grace count=1.
	siblingFile := filepath.Join(dir, "Season 02", "Ep01.strm")
	subFile := filepath.Join(dir, "Season 01", "Ep01.strm")
	mgr.Protected["Season 02/Ep01.strm"] = 1
	if err := mgr.save(); err != nil {
		t.Fatalf("save: %v", err)
	}

	// Partial sync scoped to "Season 01" should NOT purge "Season 02/Ep01.strm".
	approved, kept, _ := mgr.ProcessScoped([]string{subFile}, nil, 1, true, "Season 01")
	if len(approved) != 0 {
		t.Fatalf("expected 0 approved on first grace run, got %v", approved)
	}
	if _, ok := mgr.Protected["Season 02/Ep01.strm"]; !ok {
		t.Fatalf("expected sibling grace counter to be preserved under scoped run, got map=%v", mgr.Protected)
	}
	if kept != 2 {
		t.Fatalf("expected 2 protected entries, got %d", kept)
	}

	// Even if sibling had already reached GraceScans, scoped run on Season 01 must NOT release sibling.
	mgr.Protected["Season 02/Ep01.strm"] = 2
	approved2, _, _ := mgr.ProcessScoped([]string{subFile}, nil, 1, true, "Season 01")
	if len(approved2) != 1 || filepath.ToSlash(approved2[0]) != filepath.ToSlash(subFile) {
		t.Fatalf("expected only subFile approved, got %v", approved2)
	}
	if mgr.Protected["Season 02/Ep01.strm"] != 2 {
		t.Fatalf("expected sibling entry untouched at 2, got %d", mgr.Protected["Season 02/Ep01.strm"])
	}

	// Full unscoped run can now release siblingFile.
	approved3, _, _ := mgr.ProcessScoped([]string{siblingFile}, nil, 1, true, "")
	if len(approved3) != 1 || filepath.ToSlash(approved3[0]) != filepath.ToSlash(siblingFile) {
		t.Fatalf("expected siblingFile approved in unscoped run, got %v", approved3)
	}
}

func TestStrmCompareContentAndPreserveMtime(t *testing.T) {
	db := openR7TestDB(t)
	srcDir := t.TempDir()
	dstDir := t.TempDir()

	videoPath := filepath.Join(srcDir, "Movie.2025.mkv")
	if err := os.WriteFile(videoPath, []byte("fake-video-content"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Date(2024, 5, 10, 12, 30, 0, 0, time.UTC)
	if err := os.Chtimes(videoPath, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	srcSt, err := db.SaveStorage(store.Storage{
		Name: "src", DriverType: "local", Enabled: true,
		Config: store.StorageConfig{RootPath: srcDir},
	})
	if err != nil {
		t.Fatal(err)
	}
	dstSt, err := db.SaveStorage(store.Storage{
		Name: "dst", DriverType: "local", Enabled: true,
		Config: store.StorageConfig{RootPath: dstDir},
	})
	if err != nil {
		t.Fatal(err)
	}

	strmFile := filepath.Join(dstDir, "Movie.2025.strm")
	if err := os.WriteFile(strmFile, []byte("http://old.example/stale.mkv"), 0o644); err != nil {
		t.Fatal(err)
	}

	p := store.Pipeline{
		ID: "pl_cmp", Name: "cmp", Enabled: true,
		SrcStorage: srcSt.ID, SrcPath: "/",
		DstStorage: dstSt.ID, DstPath: "/",
		Strm: store.StrmOptions{
			Format:         "path",
			Structure:      "tree",
			UpdateMode:     "incremental",
			CompareContent: true,
			PreserveMtime:  true,
		},
	}
	runner := NewRunner(db, nil)
	var rec store.RunRecord
	rec.ID = "run_cmp"
	st1 := runner.ExecuteStrmModule(context.Background(), p, &rec, srcSt.ID, storage.NewLocalDriver(srcDir, false, ""), dstSt, storage.NewLocalDriver(dstDir, false, ""), "/", "/", map[string]ResolvedPlugin{}, false, nil, false, nil, false)
	if st1.Created != 1 {
		t.Fatalf("expected stale .strm healed via CompareContent, stats=%+v", st1)
	}
	raw, _ := os.ReadFile(strmFile)
	if strings.Contains(string(raw), "stale") {
		t.Fatalf("expected healed content, got %q", string(raw))
	}
	info, err := os.Stat(strmFile)
	if err != nil {
		t.Fatal(err)
	}
	if info.ModTime().UTC().Sub(oldTime).Abs() > 2*time.Second {
		t.Fatalf("expected PreserveMtime %v, got %v", oldTime, info.ModTime().UTC())
	}

	// Second run with identical content must skip.
	st2 := runner.ExecuteStrmModule(context.Background(), p, &rec, srcSt.ID, storage.NewLocalDriver(srcDir, false, ""), dstSt, storage.NewLocalDriver(dstDir, false, ""), "/", "/", map[string]ResolvedPlugin{}, false, nil, false, nil, false)
	if st2.Skipped != 1 || st2.Created != 0 {
		t.Fatalf("expected second run skipped when content matches, stats=%+v", st2)
	}
}

func TestMultiStrmGenCollectOutputsAndReconstruct(t *testing.T) {
	db := openR7TestDB(t)
	dirA := t.TempDir()
	dirB := t.TempDir()
	if err := os.WriteFile(filepath.Join(dirA, "A.strm"), []byte("http://x/a"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirB, "B.strm"), []byte("http://x/b"), 0o644); err != nil {
		t.Fatal(err)
	}
	stA, _ := db.SaveStorage(store.Storage{Name: "A", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: dirA}})
	stB, _ := db.SaveStorage(store.Storage{Name: "B", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: dirB}})
	p := store.Pipeline{
		ID: "pl_multi", Name: "multi", Enabled: true,
		SrcStorage: stA.ID, SrcPath: "/", DstStorage: stA.ID, DstPath: "/",
		Workflow: &store.WorkflowSpec{
			Version: 2,
			Nodes: []store.WorkflowNode{
				{ID: "n1", Type: "strm_gen", Enabled: true, Output: &store.WorkflowEndpoint{Mode: "explicit", StorageID: stA.ID, Path: "/"}},
				{ID: "n2", Type: "strm_gen", Enabled: true, Output: &store.WorkflowEndpoint{Mode: "explicit", StorageID: stB.ID, Path: "/"}},
			},
		},
	}
	outs := CollectPipelineStrmOutputs(p)
	if len(outs) != 2 {
		t.Fatalf("expected 2 outputs, got %+v", outs)
	}
	cnt, err := ReconstructStrmCache(db, p)
	if err != nil || cnt != 2 {
		t.Fatalf("expected 2 reconstructed strm files, got %d err=%v", cnt, err)
	}
}

func TestTemplateParsingR7(t *testing.T) {
	// 4-digit episode
	i1 := ParseMediaInfoFull("名侦探柯南 S01E1120 1080p.mkv")
	if i1.Season != 1 || i1.Episode != 1120 {
		t.Fatalf("expected S01E1120, got %+v", i1)
	}
	// Single-digit EP1
	i2 := ParseMediaInfoFull("葬送的芙莉莲 EP1 1080p.mkv")
	if i2.Episode != 1 {
		t.Fatalf("expected EP1 -> 1, got %+v", i2)
	}
	// OVA01 / SP02 -> S00
	i3 := ParseMediaInfoFull("某个番剧 OVA01 1080p.mkv")
	if i3.Season != 0 || i3.Episode != 1 || !i3.HasExplicitSeason {
		t.Fatalf("expected OVA01 -> S00E01, got %+v", i3)
	}
	i4 := ParseMediaInfoFull("某个番剧 SP02.mkv")
	if i4.Season != 0 || i4.Episode != 2 || !i4.HasExplicitSeason {
		t.Fatalf("expected SP02 -> S00E02, got %+v", i4)
	}
	// Chinese number episode with hundred
	i5 := ParseMediaInfoFull("修仙传 第一百零五集 2160p.mp4")
	if i5.Episode != 105 {
		t.Fatalf("expected 105, got %+v", i5)
	}
	// Leading [S02] season tag with dash episode
	i6 := ParseMediaInfoFull("[S02] 葬送的芙莉莲 - 05 [1080p].mkv")
	if i6.Season != 2 || i6.Episode != 5 || !i6.HasExplicitSeason {
		t.Fatalf("expected S02E05, got %+v", i6)
	}
	// ShortenMediaTitle preserves Roman numeral / OVA while stripping English alias & handling leading digit
	if got := ShortenMediaTitle("鬼灭之刃 II", true, 0); got != "鬼灭之刃 II" {
		t.Fatalf("roman numeral should be kept, got %q", got)
	}
	if got := ShortenMediaTitle("某个番剧 OVA", true, 0); got != "某个番剧 OVA" {
		t.Fatalf("OVA should be kept, got %q", got)
	}
	if got := ShortenMediaTitle("3体 Three-Body", true, 0); got != "3体" {
		t.Fatalf("leading digit mixed title should strip alias, got %q", got)
	}
	// normalizeMediaFilenameForParse protects (剧场版)
	if got := normalizeMediaFilenameForParse("柯南 (剧场版).strm"); !strings.Contains(got, "(剧场版)") {
		t.Fatalf("expected (剧场版) preserved, got %q", got)
	}
	if got := normalizeMediaFilenameForParse("柯南 (123pan).strm"); strings.Contains(got, "123pan") {
		t.Fatalf("expected cloud tag stripped, got %q", got)
	}
	// ComputeRenamePreview injects EpisodeTitles
	req := RenameRequest{
		Mode:          "template",
		Template:      "{title} - {se}{ - ,episode_name}",
		EpisodeTitles: map[string]string{"S01E01": "冒险的结束"},
	}
	req.Files = append(req.Files, struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		Path string `json:"path"`
	}{ID: "1", Name: "芙莉莲 S01E01.mkv", Path: "/芙莉莲 S01E01.mkv"})
	rows := ComputeRenamePreview(req)
	if len(rows) != 1 || !strings.Contains(rows[0].NewName, "冒险的结束") {
		t.Fatalf("expected episode_name rendered, got %+v", rows)
	}
}

func TestMetadataR7Alignment(t *testing.T) {
	db := openR7TestDB(t)

	// 1. TVDB ID extraction + SelectBestCandidate similarity gate
	ids := ExtractExplicitIDs("/Shows/Frieren [tvdbid=424536]/S01E01.mkv")
	if ids.TVDBID != "424536" {
		t.Fatalf("expected tvdb 424536, got %+v", ids)
	}
	if _, ok := SelectBestCandidate([]MediaIdentifyResult{{Title: "Completely Unrelated Film", Year: "2024", Rating: "9.0"}}, "葬送的芙莉莲", "Frieren", "2024"); ok {
		t.Fatalf("expected low-similarity candidate rejected by 0.55 gate")
	}

	// 2. FindTMDBByExternalID("tvdb_id") + 7d negative cache
	var findHits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&findHits, 1)
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "999999") {
			_ = json.NewEncoder(w).Encode(map[string]any{"movie_results": []any{}, "tv_results": []any{}})
			return
		}
		if r.URL.Query().Get("external_source") == "tvdb_id" {
			_ = json.NewEncoder(w).Encode(map[string]any{"tv_results": []map[string]any{{"id": 209867}}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{})
	}))
	defer srv.Close()
	origTMDB := tmdbAPIBase
	tmdbAPIBase = srv.URL
	defer func() { tmdbAPIBase = origTMDB }()

	mt, tid, err := FindTMDBByExternalID(context.Background(), db, "test-key", "zh-CN", "", "tvdb_id", "424536")
	if err != nil || mt != "tv" || tid != 209867 {
		t.Fatalf("expected tv/209867, got %s/%d err=%v", mt, tid, err)
	}
	// Miss writes negative cache so second lookup hits cache without network call
	_, _, _ = FindTMDBByExternalID(context.Background(), db, "test-key", "zh-CN", "", "tvdb_id", "999999")
	hitsBefore := atomic.LoadInt32(&findHits)
	_, _, _ = FindTMDBByExternalID(context.Background(), db, "test-key", "zh-CN", "", "tvdb_id", "999999")
	if atomic.LoadInt32(&findHits) != hitsBefore {
		t.Fatalf("expected negative cache hit without extra HTTP request")
	}

	// 3. MarshalMultiEpisodeNFO single header with 2 blocks
	multiXML, err := MarshalMultiEpisodeNFO([]RichEpisodeMeta{
		{Season: 1, Episode: 1, Title: "Ep 1"},
		{Season: 1, Episode: 2, Title: "Ep 2"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(multiXML), "<?xml") != 1 || strings.Count(string(multiXML), "<episodedetails>") != 2 {
		t.Fatalf("invalid multi-episode NFO: %s", string(multiXML))
	}

	// 4. placeSpecialEpisode precise placement
	seasonCache := map[int]RichSeasonMeta{
		1: {SeasonNumber: 1, Episodes: map[int]RichEpisodeMeta{
			1: {Season: 1, Episode: 1, Aired: "2023-01-01"},
			2: {Season: 1, Episode: 2, Aired: "2023-01-15"},
			3: {Season: 1, Episode: 3, Aired: "2023-02-01"},
		}},
		2: {SeasonNumber: 2, Episodes: map[int]RichEpisodeMeta{
			1: {Season: 2, Episode: 1, Aired: "2024-01-01"},
		}},
	}
	spMid := RichEpisodeMeta{Season: 0, Episode: 1, Aired: "2023-01-10"}
	placeSpecialEpisode(&spMid, []int{1, 2}, seasonCache, "2023-01-01")
	if spMid.AirsBeforeSeason != 1 || spMid.AirsBeforeEpisode != 2 {
		t.Fatalf("expected before S1E2, got %+v", spMid)
	}
	spGap := RichEpisodeMeta{Season: 0, Episode: 2, Aired: "2023-06-01"}
	placeSpecialEpisode(&spGap, []int{1, 2}, seasonCache, "2023-01-01")
	if spGap.AirsBeforeSeason != 2 {
		t.Fatalf("expected before S2, got %+v", spGap)
	}

	// 5. RunMetadataZhWithDB circuit-breaker after 3 consecutive AI failures + outline sync
	var aiCalls int32
	aiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&aiCalls, 1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer aiSrv.Close()
	zhDir := t.TempDir()
	for _, fn := range []string{"a.nfo", "b.nfo", "c.nfo"} {
		content := `<?xml version="1.0" encoding="UTF-8"?><movie><title>Hello World</title><plot>A long English description here.</plot></movie>`
		if err := os.WriteFile(filepath.Join(zhDir, fn), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sys := store.SystemSettings{MetaAIBaseURL: aiSrv.URL, MetaAIAPIKey: "k", MetaAIModel: "m", TmdbLang: "zh-CN"}
	_, _, failCnt := RunMetadataZhWithDB(context.Background(), db, storage.NewLocalDriver(zhDir, false, ""), "/", sys, map[string]any{
		"aiFallback": true, "fallbackBangumi": false, "translateGenre": false,
	}, nil)
	if failCnt != 2 {
		t.Fatalf("expected 2 failed files after tripping circuit breaker on 3rd AI call, got failCnt=%d aiCalls=%d", failCnt, atomic.LoadInt32(&aiCalls))
	}
	if atomic.LoadInt32(&aiCalls) != 3 {
		t.Fatalf("expected 3 AI calls before tripping, got %d", atomic.LoadInt32(&aiCalls))
	}
}

func TestMediaRefreshOnlyOnChangeAndPlexSection(t *testing.T) {
	// 1. Plex targeted section refresh
	var gotRefreshPath string
	plexSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/library/sections" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"MediaContainer": map[string]any{
					"Directory": []map[string]any{
						{"key": "7", "Location": []map[string]any{{"path": "/media/tv"}}},
					},
				},
			})
			return
		}
		if strings.HasPrefix(r.URL.Path, "/library/sections/7/refresh") {
			gotRefreshPath = r.URL.Query().Get("path")
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer plexSrv.Close()

	err := TriggerMediaServerRefresh(context.Background(), store.MediaServer{
		Name: "Plex", Type: "plex", Host: plexSrv.URL, APIKey: "tok",
	}, "/media/tv/Show")
	if err != nil {
		t.Fatalf("plex targeted refresh err: %v", err)
	}
	if gotRefreshPath != "/media/tv/Show" {
		t.Fatalf("expected /media/tv/Show, got %q", gotRefreshPath)
	}

	// 2. onlyOnChange skips refresh when upstream changed nothing
	db := openR7TestDB(t)
	var hits int32
	embySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer embySrv.Close()
	_ = db.SaveMediaServers([]store.MediaServer{{Name: "Emby", Type: "emby", Host: embySrv.URL, AutoRefresh: true}})
	emptyDir := t.TempDir()
	st, _ := db.SaveStorage(store.Storage{Name: "L", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: emptyDir}})
	p, _ := db.SavePipeline(store.Pipeline{
		ID: "pl_noop", Name: "noop", Enabled: true,
		SrcStorage: st.ID, SrcPath: "/", DstStorage: st.ID, DstPath: "/",
		Workflow: &store.WorkflowSpec{
			Version: 2,
			Nodes: []store.WorkflowNode{
				{ID: "s1", Type: "strm_gen", Enabled: true},
				{ID: "r1", Type: "media_refresh", Enabled: true, Config: map[string]any{"onlyOnChange": true}},
			},
		},
	})
	runner := NewRunner(db, nil)
	rec, err := runner.Run(context.Background(), p.ID, "manual", "", false, true)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status != "ok" {
		t.Fatalf("expected ok, got %+v", rec)
	}
	if atomic.LoadInt32(&hits) != 0 {
		t.Fatalf("expected refresh skipped on zero changes, got %d hits", atomic.LoadInt32(&hits))
	}

	// 3. Standalone media_refresh node (no upstream) still runs.
	p2, _ := db.SavePipeline(store.Pipeline{
		ID: "pl_only_ref", Name: "only-ref", Enabled: true,
		SrcStorage: st.ID, SrcPath: "/", DstStorage: st.ID, DstPath: "/",
		Workflow: &store.WorkflowSpec{
			Version: 2,
			Nodes: []store.WorkflowNode{
				{ID: "r1", Type: "media_refresh", Enabled: true, Config: map[string]any{"onlyOnChange": true}},
			},
		},
	})
	if _, err := runner.Run(context.Background(), p2.ID, "manual", "", false, true); err != nil {
		t.Fatal(err)
	}
	if atomic.LoadInt32(&hits) != 1 {
		t.Fatalf("expected standalone refresh to trigger once, got %d hits", atomic.LoadInt32(&hits))
	}
}

// --- merged from round8r3_engine_test.go ---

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

// --- merged from round9b_engine_test.go ---

func TestRound9BHanPrefixNotTruncatedAndFlacExtPreserved(t *testing.T) {
	cases := []struct {
		name      string
		wantTitle string
		wantS     int
		wantEp    int
	}{
		{"进击的巨人EP01.mkv", "进击的巨人", 1, 1},
		{"鬼灭之刃OVA01.mkv", "鬼灭之刃", 0, 1},
		{"龙门镖局E05.mkv", "龙门镖局", 1, 5},
		{"三体第二季 第05集.mkv", "三体", 2, 5},
	}
	for _, tc := range cases {
		info := ParseMediaInfoFull(tc.name)
		if info.Title != tc.wantTitle || info.Season != tc.wantS || info.Episode != tc.wantEp {
			t.Fatalf("%q -> got (title=%q S%02dE%02d), want (title=%q S%02dE%02d)",
				tc.name, info.Title, info.Season, info.Episode, tc.wantTitle, tc.wantS, tc.wantEp)
		}
	}

	// Non-video audio file keeps .flac extension in batch rename
	rows := ComputeRenamePreview(RenameRequest{
		Mode:      "seq",
		SeqPrefix: "Track_",
		SeqStart:  1,
		SeqStep:   1,
		SeqPad:    2,
		Files: []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			Path string `json:"path"`
		}{
			{ID: "1", Name: "song.flac", Path: "/music/song.flac"},
		},
	})
	if len(rows) != 1 || rows[0].NewName != "Track_01.flac" {
		t.Fatalf("expected Track_01.flac, got %+v", rows)
	}
}

func TestRound9BShowRootSidecarSyncAtSlashTargetRoot(t *testing.T) {
	tmp := t.TempDir()
	db, err := store.Open(filepath.Join(tmp, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	srcRoot := filepath.Join(tmp, "src")
	dstRoot := filepath.Join(tmp, "dst")
	showDir := filepath.Join(srcRoot, "DemoShow")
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
	if err := os.WriteFile(filepath.Join(showDir, "poster.jpg"), []byte("img"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(seasonDir, "DemoShow.S01E01.mkv"), []byte("vid"), 0o644); err != nil {
		t.Fatal(err)
	}

	_, _ = db.SaveStorage(store.Storage{ID: "s_src", Name: "源", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: srcRoot}})
	_, _ = db.SaveStorage(store.Storage{ID: "s_dst", Name: "目标", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: dstRoot}})
	p, err := db.SavePipeline(store.Pipeline{
		Name:       "根输出伴随同步",
		Steps:      []string{"strm"},
		Enabled:    true,
		SrcStorage: "s_src", SrcPath: "/",
		DstStorage: "s_dst", DstPath: "/",
		Strm: store.StrmOptions{Format: "path", Structure: "tree", Overwrite: true, Img: true, Nfo: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	runner := NewRunner(db, nil)
	rec, err := runner.Run(context.Background(), p.ID, "manual", "", false, true)
	if err != nil || rec.Fail != 0 || rec.Status != "ok" {
		t.Fatalf("unexpected run result: %+v err=%v", rec, err)
	}
	if _, err := os.Stat(filepath.Join(dstRoot, "DemoShow", "tvshow.nfo")); err != nil {
		t.Fatalf("expected root tvshow.nfo at /, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(dstRoot, "DemoShow", "poster.jpg")); err != nil {
		t.Fatalf("expected root poster.jpg at /, err=%v", err)
	}
}

// --- merged from wave_a_engine_test.go ---

func TestWaveABackupWatcherAndCleanupConcurrency(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "wave_a_eng.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// 1. Backup & restore includes filter_rule_groups and subscription_history.
	rg, err := db.SaveFilterRuleGroup(store.FilterRuleGroup{Name: "夜间测试规则组", RuleString: "4K & CNSUB"})
	if err != nil {
		t.Fatal(err)
	}
	sh, err := db.SaveSubscriptionHistory(store.SubscriptionHistory{OriginalSubID: "s_old", Title: "历史归档测试剧", MediaType: "tv", PrimaryStorageID: "st_1", PrimaryDstPath: "/tv"})
	if err != nil {
		t.Fatal(err)
	}
	bakDir := filepath.Join(dir, "backups")
	snap, err := CreateBackup(db, bakDir, "test", "wave-a")
	if err != nil {
		t.Fatal(err)
	}
	_ = db.DeleteFilterRuleGroup(rg.ID)
	_ = db.DeleteSubscriptionHistory(sh.ID)

	if _, err := RestoreBackup(db, nil, bakDir, "test", snap.ID); err != nil {
		t.Fatal(err)
	}
	groups, _ := db.ListFilterRuleGroups()
	foundRG := false
	for _, g := range groups {
		if g.ID == rg.ID {
			foundRG = true
		}
	}
	if !foundRG {
		t.Fatal("RestoreBackup did not restore filter_rule_groups")
	}
	hists, _ := db.ListSubscriptionHistory("all", "", 20, 0)
	foundSH := false
	for _, h := range hists {
		if h.ID == sh.ID {
			foundSH = true
		}
	}
	if !foundSH {
		t.Fatal("RestoreBackup did not restore subscription_history")
	}

	// 2. StartWatchPath blocks until context cancellation and exits cleanly.
	watchDir := filepath.Join(dir, "watched")
	_ = os.MkdirAll(watchDir, 0o755)
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := StartWatchPath(ctx, watchDir, func() {}); err != nil {
		t.Fatalf("StartWatchPath failed: %v", err)
	}
	if time.Since(start) < 100*time.Millisecond {
		t.Fatal("StartWatchPath returned immediately instead of waiting for ctx.Done()")
	}

	// 3. Concurrent VerifyAndDeleteCleanup does not panic or double-delete.
	srcFile := filepath.Join(dir, "dup.mkv")
	_ = os.WriteFile(srcFile, []byte("payload"), 0o644)
	cid, err := db.EnqueueCleanup(store.CleanupItem{
		TaskID:       "p_missing",
		Task:         "测试任务",
		File:         srcFile,
		TargetRef:    "st_none:/dup.mkv",
		ExpectedSize: 7,
		ExpectedHash: "abc",
		Status:       "ready",
	})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			VerifyAndDeleteCleanup(db, []int64{cid})
		}()
	}
	wg.Wait()
}

// --- merged from wave_f_engine_test.go ---

func TestWaveFPathSafetyAndBDMVCustom(t *testing.T) {
	// relUnderRootStrm never returns traversal fallback
	if got := relUnderRootStrm("/other/escape.mkv", "/movies", "../../escape.mkv"); strings.Contains(got, "..") {
		t.Fatalf("relUnderRootStrm leaked traversal: %q", got)
	}
	if got := relUnderRootStrm("/movies/Avatar/BDMV/STREAM/00001.m2ts", "/movies/", "00001.m2ts"); got != "Avatar/BDMV/STREAM/00001.m2ts" {
		t.Fatalf("unexpected BDMV real rel: %q", got)
	}
	if got := cleanSlashPath("/movies/"); got != "/movies" {
		t.Fatalf("unexpected cleanSlashPath: %q", got)
	}

	// isExactSidecarOfStem blocks .2160p.nfo / .IMAX.srt while allowing .zh-hans.forced.srt
	if isExactSidecarOfStem("Dune.2160p.nfo", "Dune") {
		t.Fatal("should reject Dune.2160p.nfo as sidecar of Dune")
	}
	if isExactSidecarOfStem("Dune.Part2.jpg", "Dune") {
		t.Fatal("should reject Dune.Part2.jpg as sidecar of Dune")
	}
	if isExactSidecarOfStem("Dune.IMAX.srt", "Dune") {
		t.Fatal("should reject Dune.IMAX.srt as sidecar of Dune")
	}
	if !isExactSidecarOfStem("Dune.zh-hans.forced.srt", "Dune") {
		t.Fatal("should allow Dune.zh-hans.forced.srt as sidecar of Dune")
	}
	if !isExactSidecarOfStem("Dune.nfo", "Dune") || !isExactSidecarOfStem("Dune-poster.jpg", "Dune") {
		t.Fatal("should allow exact .nfo and -poster.jpg sidecars")
	}
}

func TestWaveFProtectionSubpathAndCleanupWhitelist(t *testing.T) {
	dir := t.TempDir()
	mgr := NewStrmProtectionManagerForPipeline(dir, "p_wf", 0, 3, 0.3)
	mgr.SetMinFileCount(100)
	var toDel []string
	for i := 0; i < 23; i++ {
		toDel = append(toDel, filepath.Join(dir, "Show", "Season 01", fmt.Sprintf("E%02d.strm", i+1)))
	}
	present := []string{filepath.Join(dir, "Show", "Season 01", "E24.strm")}
	approved, prot, _ := mgr.ProcessScoped(toDel, present, 24, true, "Show/Season 01")
	if len(approved) != 0 || prot != 23 {
		t.Fatalf("expected subpath wipe protected despite MinFileCount=100, got approved=%d prot=%d", len(approved), prot)
	}

	// Verify full-library tiny scan wiping >50% (>=3 files) also enters grace scans
	mgr2 := NewStrmProtectionManagerForPipeline(t.TempDir(), "p_wf2", 0, 3, 0.3)
	mgr2.SetMinFileCount(100)
	approved2, prot2, _ := mgr2.ProcessScoped(toDel[:4], present, 5, true, "")
	if len(approved2) != 0 || prot2 != 4 {
		t.Fatalf("expected >50%% tiny-lib wipe protected, got approved=%d prot=%d", len(approved2), prot2)
	}
}

func TestWaveFFilterMetaAndNFOLockedAndXML(t *testing.T) {
	entries := []storage.Entry{
		{Name: "Show.S01E01.strm", Path: "/Show.S01E01.strm", SizeByte: 120},
		{Name: "Show.S01E01.nfo", Path: "/Show.S01E01.nfo", SizeByte: 800},
		{Name: "tiny.mkv", Path: "/tiny.mkv", SizeByte: 1024},
		{Name: "big.mkv", Path: "/big.mkv", SizeByte: 100 << 20},
	}
	got := filterMetaEntries(entries, store.FilterOptions{
		ExtMode: "include", Exts: []string{"mkv"},
		MinSize: "50", MinUnit: "MB",
	}, ResolvedPlugin{})
	if len(got) != 3 {
		t.Fatalf("expected strm/nfo exempted + big.mkv kept (3 entries), got %d: %+v", len(got), got)
	}

	// NFO locked fields + &amp; compound genre + self-closing <Plot/>
	if !isFieldLocked("Name|Genres", "title") || !isFieldLocked("Name|Genres", "genre") {
		t.Fatal("expected title and genre locked")
	}
	if isFieldLocked("Name|Genres", "plot") {
		t.Fatal("expected plot not locked")
	}
	raw := []byte(`<tvshow><title>Show</title><Plot/><genre>Sci-Fi &amp; Fantasy</genre><genre>Action &amp; Adventure</genre></tvshow>`)
	patched, changed := PatchNFOFields(raw, map[string]string{"plot": "简介"}, true)
	if !changed {
		t.Fatal("expected NFO changed")
	}
	s := string(patched)
	if !strings.Contains(s, "<Plot>简介</Plot>") {
		t.Fatalf("expected symmetric <Plot> closing tag, got: %s", s)
	}
	if !strings.Contains(s, "科幻") || !strings.Contains(s, "动作") {
		t.Fatalf("expected compound &amp; genres localized, got: %s", s)
	}
}

func TestWaveFParsingAndSanitize(t *testing.T) {
	p1 := ParseMediaInfoFull("A.Complete.Unknown.2024.1080p.WEB-DL.mkv")
	if p1.Title != "A Complete Unknown" || p1.Year != "2024" {
		t.Fatalf("unexpected parse for A.Complete.Unknown.2024: %+v", p1)
	}
	p2 := ParseMediaInfoFull("Alien - 1979 (1080p).mkv")
	if p2.Episode != 0 || p2.Year != "1979" {
		t.Fatalf("year misparsed as episode for Alien - 1979: %+v", p2)
	}
	m3 := AnalyzeMediaPath("Episodes/Season 01/Episodes S01E01.mkv")
	if !strings.EqualFold(m3.Title, "Episodes") {
		t.Fatalf("Episodes title wrongly overwritten: %+v", m3)
	}
	m4 := AnalyzeMediaPath("Detective Conan/Season 01/S01E1100.mkv")
	if m4.Episode != 1100 {
		t.Fatalf("expected 4-digit episode 1100, got %+v", m4)
	}
	longSub := strings.Repeat("a", 240) + ".zh-hans.forced.ass"
	san := SanitizeFilenameText(longSub, "_", true, true)
	if len(san) > 230 || !strings.HasSuffix(san, ".zh-hans.forced.ass") {
		t.Fatalf("expected chained subtitle suffix preserved under 230B, got len=%d %q", len(san), san)
	}
	if SanitizeFilenameText("CON.mkv", "_", true, true) == "CON.mkv" {
		t.Fatal("expected Windows reserved device name guarded")
	}
}

func TestWaveFWatchCoverBangumiPlexAndRewrite(t *testing.T) {
	// 1. .cirro_protect_* ignored by watcher
	if !shouldIgnoreWatchEvent(fsnotify.Event{Name: filepath.Join("dir", ".cirro_protect_p1.json"), Op: fsnotify.Write}) {
		t.Fatal("expected .cirro_protect_p1.json ignored by watch")
	}

	// 2. StartWatchPath race test under rapid cancel
	dir := t.TempDir()
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		ctx, cancel := context.WithCancel(context.Background())
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = StartWatchPath(ctx, dir, func() {})
		}()
		_ = os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%d.txt", i)), []byte("x"), 0o644)
		time.Sleep(10 * time.Millisecond)
		cancel()
	}
	wg.Wait()

	// 3. ExtractVideoCoverWithStem rejects HTML 200 OK fake thumbnail & leaves no broken file
	fakeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<html>login</html>")
	}))
	defer fakeSrv.Close()
	cDir := t.TempDir()
	_, created, _ := ExtractVideoCoverWithStem(context.Background(), nil, storage.Entry{Name: "a.mkv", ThumbURL: fakeSrv.URL}, cDir, "a", ResolvedPlugin{
		Enabled: true,
		Config:  map[string]any{"preferCloudThumb": true, "ffmpegFallback": false},
	})
	if created {
		t.Fatal("must not treat HTML 200 as valid cover image")
	}
	if _, err := os.Stat(filepath.Join(cDir, "a.jpg")); err == nil {
		t.Fatal("fake HTML cover must not be written to disk")
	}

	// 4. Plex full-library refresh uses GET
	var gotMethod, gotPath string
	plexSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		w.WriteHeader(http.StatusOK)
	}))
	defer plexSrv.Close()
	if err := TriggerMediaServerRefresh(context.Background(), store.MediaServer{Name: "P", Type: "plex", Host: plexSrv.URL, APIKey: "tok"}, ""); err != nil {
		t.Fatal(err)
	}
	if gotMethod != http.MethodGet || gotPath != "/library/sections/all/refresh" {
		t.Fatalf("expected GET /library/sections/all/refresh, got %s %s", gotMethod, gotPath)
	}

	// 5. FetchBangumiEpisodes returns error on HTTP 429 and does not cache
	db, err := store.Open(filepath.Join(t.TempDir(), "bgm.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	origBGM := bgmAPIBase
	bgmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"error":"rate limited"}`)
	}))
	defer bgmSrv.Close()
	bgmAPIBase = bgmSrv.URL
	defer func() { bgmAPIBase = origBGM }()
	if _, _, err := FetchBangumiEpisodes(context.Background(), db, "", "", 12345); err == nil {
		t.Fatal("expected error on Bangumi HTTP 429")
	}
	if _, ok := db.GetMetadataCache("bgm:eps:12345"); ok {
		t.Fatal("must not cache failed Bangumi episodes response")
	}

	// 6. RewriteStrmContents atomic write
	rDir := t.TempDir()
	sp := filepath.Join(rDir, "a.strm")
	_ = os.WriteFile(sp, []byte("http://old/1.mkv"), 0o644)
	changed, _, err := RewriteStrmContents(rDir, "http://old", "http://new")
	if err != nil || changed != 1 {
		t.Fatalf("unexpected rewrite result: changed=%d err=%v", changed, err)
	}
	if got, _ := os.ReadFile(sp); !bytes.Equal(got, []byte("http://new/1.mkv")) {
		t.Fatalf("unexpected rewritten strm: %q", got)
	}
}

// --- merged from wave_i_lifecycle_test.go ---

func TestWaveISchedulerReloadBeforeStartIsNoop(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	r := NewRunner(db, nil)
	s := NewScheduler(db, r)
	if err := s.Reload(); err != nil {
		t.Fatalf("Reload before Start failed: %v", err)
	}
	s.Stop()
}

func TestWaveIVerifyCleanupStrictEpisodeMatch(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	mediaRoot := filepath.Join(dir, "media")
	if err := os.MkdirAll(filepath.Join(mediaRoot, "Show", "Season 1"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	oldFile := filepath.Join(mediaRoot, "Show", "Season 1", "Show.S01E01.720p.mkv")
	otherEp := filepath.Join(mediaRoot, "Show", "Season 1", "Show.S01E02.1080p.mkv")
	if err := os.WriteFile(oldFile, []byte("old-ep1"), 0o644); err != nil {
		t.Fatalf("write oldFile: %v", err)
	}
	if err := os.WriteFile(otherEp, []byte("new-ep2-data"), 0o644); err != nil {
		t.Fatalf("write otherEp: %v", err)
	}

	_, err = db.SaveStorage(store.Storage{
		ID:         "local_test",
		Name:       "local",
		DriverType: "local",
		Config:     store.StorageConfig{RootPath: mediaRoot},
	})
	if err != nil {
		t.Fatalf("save storage: %v", err)
	}

	subObj, err := db.SaveSubscription(store.Subscription{
		ID:               "sub1",
		Title:            "Show",
		MediaType:        "tv",
		SeasonNum:        1,
		PrimaryStorageID: "local_test",
		PrimaryDstPath:   "/Show",
		Status:           "airing",
	})
	if err != nil {
		t.Fatalf("save sub: %v", err)
	}
	if err := db.UpsertSubscriptionEpisode(store.SubscriptionEpisode{
		SubscriptionID:  subObj.ID,
		SeasonNum:       1,
		EpisodeNum:      2,
		Status:          "verified",
		TargetStorageID: "local_test",
		LandedPath:      "/Show/Season 1/Show.S01E02.1080p.mkv",
	}); err != nil {
		t.Fatalf("upsert ep2: %v", err)
	}

	oldStat, err := os.Stat(oldFile)
	if err != nil {
		t.Fatalf("stat oldFile: %v", err)
	}
	oldHash, err := fileSHA256(oldFile)
	if err != nil {
		t.Fatalf("hash oldFile: %v", err)
	}
	delID, err := db.EnqueueCleanup(store.CleanupItem{
		Origin:       "sub_upgrade",
		TaskID:       subObj.ID,
		Task:         subObj.Title,
		File:         "local_test:/Show/Season 1/Show.S01E01.720p.mkv",
		TargetRef:    "local_test:/Show/Season 1/Show.S01E01.missing.mkv",
		SourceSize:   oldStat.Size(),
		SourceHash:   oldHash,
		ExpectedSize: 4,
		Due:          time.Now().Add(-time.Minute).UTC().Format(time.RFC3339),
	})
	if err != nil {
		t.Fatalf("enqueue deletion: %v", err)
	}

	deleted, deferred := verifyOneCleanupItem(context.Background(), db, delID, time.Now())
	if deleted || !deferred {
		t.Fatalf("expected cleanup to defer when only S01E02 is verified, got deleted=%v deferred=%v", deleted, deferred)
	}
	if _, err := os.Stat(oldFile); err != nil {
		t.Fatalf("old S01E01 must remain untouched, stat err: %v", err)
	}

	// Now land the matching S01E01 replacement.
	sameEp := filepath.Join(mediaRoot, "Show", "Season 1", "Show.S01E01.1080p.mkv")
	if err := os.WriteFile(sameEp, []byte("new-ep1-verified"), 0o644); err != nil {
		t.Fatalf("write sameEp: %v", err)
	}
	if err := db.UpsertSubscriptionEpisode(store.SubscriptionEpisode{
		SubscriptionID:  subObj.ID,
		SeasonNum:       1,
		EpisodeNum:      1,
		Status:          "verified",
		TargetStorageID: "local_test",
		LandedPath:      "/Show/Season 1/Show.S01E01.1080p.mkv",
	}); err != nil {
		t.Fatalf("upsert ep1: %v", err)
	}

	if err := db.UpdateCleanupStatus(delID, "ready", "retry after matching S01E01 landed"); err != nil {
		t.Fatalf("reset cleanup status: %v", err)
	}
	// T6.2: legacy fingerprint-less local replacement record MUST still be blocked (fail-closed).
	deleted, _ = verifyOneCleanupItem(context.Background(), db, delID, time.Now())
	if deleted {
		t.Fatal("fingerprint-less local replacement must stay blocked under T6.2 fail-closed rules")
	}
	// Now enqueue a properly fingerprinted matching S01E01 replacement and verify deletion proceeds.
	sameHash, herr := fileSHA256(sameEp)
	if herr != nil {
		t.Fatalf("hash sameEp: %v", herr)
	}
	if _, err := db.SQL().Exec(
		`UPDATE deletion_queue SET target_ref=?, expected_size=?, target_hash=?, target_hash_alg='sha256', status='ready' WHERE id=?`,
		"local_test:/Show/Season 1/Show.S01E01.1080p.mkv", len("new-ep1-verified"), sameHash, delID,
	); err != nil {
		t.Fatalf("update fingerprinted cleanup: %v", err)
	}
	deleted, _ = verifyOneCleanupItem(context.Background(), db, delID, time.Now())
	if !deleted {
		t.Fatal("expected cleanup to proceed once matching fingerprinted S01E01 replacement is verified")
	}
}

func TestWaveIWriteFileAtomicPreservesMode(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "sample.txt")
	if err := os.WriteFile(p, []byte("v1"), 0o640); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := writeFileAtomic(p, []byte("v2")); err != nil {
		t.Fatalf("writeFileAtomic: %v", err)
	}
	info, err := os.Stat(p)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if got := info.Mode().Perm(); got == 0o600 {
		t.Fatalf("writeFileAtomic must not leave temp file mode 0600, got %o", got)
	}
}

func TestWaveIExportDiagnosticsRedactsPII(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	_, _ = db.SaveStorage(store.Storage{
		ID:         "s1",
		Name:       "dav",
		DriverType: "webdav",
		Config:     store.StorageConfig{Host: "https://dav.example", Username: "alice-secret-user"},
	})
	sys, _ := db.GetSystemSettings()
	sys.NotifyTGChatID = "9876543210"
	sys.NotifyMuseChatID = "muse-chat-secret"
	_ = db.SaveSystemSettings(sys)
	mw, _ := db.GetMediaWarpSettings()
	mw.BaseURL = "https://user:pass@mw.example.com?token=mwsecret"
	_ = db.SaveMediaWarpSettings(mw)

	raw, err := ExportDiagnostics(db, "v2-test", dir)
	if err != nil {
		t.Fatalf("ExportDiagnostics: %v", err)
	}
	text := string(raw)
	for _, leak := range []string{"alice-secret-user", "9876543210", "muse-chat-secret", "mwsecret"} {
		if strings.Contains(text, leak) {
			t.Fatalf("ExportDiagnostics leaked sensitive value %q", leak)
		}
	}
}

// --- merged from wave_j1_audit_test.go ---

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

// --- merged from wave_m2a_engine_test.go ---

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

func (m *waveM2AMockDriver) Type() string                                 { return "mock" }
func (m *waveM2AMockDriver) Ping(context.Context) (int64, error)          { return 1, nil }
func (m *waveM2AMockDriver) Mkdir(context.Context, string) error          { return nil }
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

// --- merged from wave_n3_scheduler_backup_test.go ---

func TestStartWatchPathReturnsErrorOnRootRemovalAndCancellation(t *testing.T) {
	oldInterval := watchHealthInterval
	watchHealthInterval = 120 * time.Millisecond
	defer func() { watchHealthInterval = oldInterval }()

	root := filepath.Join(t.TempDir(), "watch_root")
	subDir := filepath.Join(root, "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		errCh <- StartWatchPath(ctx, root, func() {})
	}()

	time.Sleep(150 * time.Millisecond)
	_ = os.RemoveAll(subDir)
	time.Sleep(100 * time.Millisecond)
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}

	select {
	case err := <-errCh:
		if err == nil {
			t.Fatal("expected StartWatchPath to return non-nil error when root directory is removed")
		}
	case <-time.After(3 * time.Second):
		cancel()
		t.Fatal("StartWatchPath did not detect root directory removal within timeout")
	}
}

func TestRestoreBackupImmutableClearsMissingTablesAndSeedsPlugins(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "cirro.db")
	backupDir := filepath.Join(dir, "backups")
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	snap, err := CreateBackup(db, backupDir, "v2-test", "baseline")
	if err != nil {
		t.Fatal(err)
	}
	origHash := snap.SHA256

	// Simulate post-backup additions in metadata_cache, mcp_clients and delete a built-in plugin.
	_ = db.SetMetadataCache("k_stale", "tmdb", `{"x":1}`, time.Hour)
	_, _ = db.SQL().Exec(`INSERT INTO mcp_clients(id,name,token_hash,perms_json,created_at,updated_at) VALUES('c_stale','stale','hash','["read"]','2026-01-01','2026-01-01')`)
	_, _ = db.SQL().Exec(`DELETE FROM plugins WHERE id='ext_name'`)

	// Plant a decoy -wal file beside backup snapshot; immutable=1 ATTACH must ignore it and preserve snapshot hash.
	walPath := snap.Path + "-wal"
	_ = os.WriteFile(walPath, []byte("malicious-or-stale-wal-bytes"), 0o600)

	// Drop mcp_clients inside a copy of backup? Easier: confirm restore with immutable URI works and clears metadata_cache + re-seeds ext_name.
	if _, err := RestoreBackup(db, nil, backupDir, "v2-test", snap.ID); err != nil {
		t.Fatalf("RestoreBackup failed: %v", err)
	}
	afterHash, err := fileSHA256(snap.Path)
	if err != nil || afterHash != origHash {
		t.Fatalf("backup snapshot modified by restore: before=%s after=%s err=%v", origHash, afterHash, err)
	}
	var cacheCnt int
	_ = db.SQL().QueryRow(`SELECT COUNT(*) FROM metadata_cache`).Scan(&cacheCnt)
	if cacheCnt != 0 {
		t.Fatalf("expected metadata_cache cleared after restore, got %d", cacheCnt)
	}
	var mcpCnt int
	_ = db.SQL().QueryRow(`SELECT COUNT(*) FROM mcp_clients WHERE id='c_stale'`).Scan(&mcpCnt)
	if mcpCnt != 0 {
		t.Fatalf("expected stale mcp_clients row cleared after restore, got %d", mcpCnt)
	}
	var extNameCnt int
	_ = db.SQL().QueryRow(`SELECT COUNT(*) FROM plugins WHERE id='ext_name'`).Scan(&extNameCnt)
	if extNameCnt != 1 {
		t.Fatalf("expected missing built-in plugin ext_name re-seeded after restore, got %d", extNameCnt)
	}
}

// --- merged from wave_p1_scheduler_cover_test.go ---

func TestWaveP1SchedulerPauseDrainGuardAndCoverSymlink(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "wave_p1_eng.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	sched := NewScheduler(db, nil)
	c := cron.New()
	started := make(chan struct{})
	release := make(chan struct{})
	if _, err := c.AddFunc("@every 1s", func() {
		select {
		case <-started:
		default:
			close(started)
		}
		<-release
	}); err != nil {
		t.Fatal(err)
	}
	c.Start()

	sched.mu.Lock()
	sched.started = true
	sched.cron = c
	sched.mu.Unlock()

	select {
	case <-started:
	case <-time.After(3 * time.Second):
		close(release)
		t.Fatal("cron job did not start in time")
	}

	// Pause must return error because cron callback is still blocked past 3s.
	if err := sched.Pause(); err == nil {
		close(release)
		t.Fatal("expected Scheduler.Pause to return error when cron callback is blocked")
	}
	// Reload must refuse to spawn a concurrent generation while draining.
	if err := sched.Reload(); err == nil {
		close(release)
		t.Fatal("expected Scheduler.Reload to refuse spawning second generation while draining")
	}

	// Once drained, ScheduleResumeAfterDrain / Reload succeeds.
	close(release)
	sched.ScheduleResumeAfterDrain()
	deadline := time.Now().Add(3 * time.Second)
	resumed := false
	for time.Now().Before(deadline) {
		sched.mu.Lock()
		hasCron := sched.cron != nil && sched.drainingCronDone == nil
		sched.mu.Unlock()
		if hasCron {
			resumed = true
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !resumed {
		t.Fatal("expected scheduler to resume cleanly after drain finished")
	}
	sched.Stop()

	// ExtractVideoCoverWithStem rejects symlink escaping rootDir (if OS permits creating symlink).
	rootDir := filepath.Join(dir, "root")
	outsideDir := filepath.Join(dir, "outside")
	dstDir := filepath.Join(dir, "dst")
	_ = os.MkdirAll(rootDir, 0o755)
	_ = os.MkdirAll(outsideDir, 0o755)
	_ = os.MkdirAll(dstDir, 0o755)
	secretFile := filepath.Join(outsideDir, "secret.mkv")
	_ = os.WriteFile(secretFile, []byte("not-a-video"), 0o644)
	linkPath := filepath.Join(rootDir, "escape.mkv")
	if err := os.Symlink(secretFile, linkPath); err != nil {
		t.Skipf("symlinks unavailable on this OS/privilege level: %v", err)
	}
	drv := storage.NewLocalDriver(rootDir, false, "")
	_, _, coverErr := ExtractVideoCoverWithStem(
		context.Background(),
		drv,
		storage.Entry{Name: "escape.mkv", Path: "/escape.mkv"},
		dstDir,
		"escape",
		ResolvedPlugin{ID: "ext_thumb", Enabled: true, Config: map[string]any{"ffmpegFallback": true}},
	)
	if coverErr != nil && strings.Contains(coverErr.Error(), "未检测到系统 ffmpeg") {
		t.Skip("ffmpeg not installed; cannot hit symlink check after LookPath")
	}
	if coverErr == nil {
		t.Fatal("expected symlink escaping rootDir to be rejected")
	}
}

// --- merged from wave_p2_naming_audit_test.go ---

func TestWaveP2NamingTemplateAndDisambigGuards(t *testing.T) {
	// 1. SanitizeFilenameText Windows reserved first-segment names, CONIN$/CONOUT$, dot-only, and >255 bytes.
	if got := SanitizeFilenameText("CON.mkv", "_", true, false); got != "CON_.mkv" {
		t.Fatalf("expected CON_.mkv, got %q", got)
	}
	if got := SanitizeFilenameText("AUX.foo.strm", "_", true, false); got != "AUX_.foo.strm" {
		t.Fatalf("expected AUX_.foo.strm, got %q", got)
	}
	if got := SanitizeFilenameText("CONIN$.mp4", "_", true, false); got != "CONIN$_.mp4" {
		t.Fatalf("expected CONIN$_.mp4, got %q", got)
	}
	if got := SanitizeFilenameText("CONOUT$.mp4", "_", true, false); got != "CONOUT$_.mp4" {
		t.Fatalf("expected CONOUT$_.mp4, got %q", got)
	}
	if got := SanitizeFilenameText("..", "_", true, false); got != "unnamed" {
		t.Fatalf("expected unnamed for .., got %q", got)
	}
	// Truncation landing on a reserved name must still be guarded and bounded.
	longName := strings.Repeat("汉", 120) + ".strm"
	if got := SanitizeFilenameText(longName, "_", true, false); len(got) > 255 {
		t.Fatalf("expected <=255 bytes, got %d", len(got))
	}

	// 2. BuildStrmFilenameWithContext enforces baseline safety even with ext_clean disabled.
	if got := BuildStrmFilenameWithContext("CON.mkv", StrmNameContext{}, ResolvedPlugin{}, ResolvedPlugin{}); got != "CON_.strm" {
		t.Fatalf("expected CON_.strm, got %q", got)
	}
	if got := BuildStrmFilenameWithContext("Title....mkv", StrmNameContext{}, ResolvedPlugin{}, ResolvedPlugin{}); got != "Title.strm" {
		t.Fatalf("expected Title.strm, got %q", got)
	}
	if got := BuildStrmFilenameWithContext(strings.Repeat("影", 100)+".mkv", StrmNameContext{}, ResolvedPlugin{}, ResolvedPlugin{}); len(got) > 255 || !strings.HasSuffix(got, ".strm") {
		t.Fatalf("expected bounded .strm <=255 bytes, got len=%d name=%q", len(got), got)
	}

	// 3. disambiguateStrmOutputs keeps <=255 bytes even when ext_clean is off.
	veryLongStem := strings.Repeat("长", 82)
	vids := []storage.Entry{
		{Name: veryLongStem + " 1080p.mkv", Path: "/a/" + veryLongStem + " 1080p.mkv"},
		{Name: veryLongStem + " 2160p.mkv", Path: "/b/" + veryLongStem + " 2160p.mkv"},
	}
	planned, _, _, _ := disambiguateStrmOutputs(
		vids, "/", "flat",
		store.Storage{Name: "123盘", DriverType: "pan123"},
		ResolvedPlugin{ID: "ext_name", Enabled: true, Config: map[string]any{"pattern": "{stem}{(,cloud,)}.strm"}},
		ResolvedPlugin{},
		ResolvedPlugin{ID: "ext_clean", Enabled: false},
		nil,
	)
	for _, pl := range planned {
		if len(pl.outName) > 255 {
			t.Fatalf("expected disambiguated outName <= 255 bytes, got %d (%q)", len(pl.outName), pl.outName)
		}
	}

	// 4. ShortenParsedMediaTitle preserves sequel digits/years in parsed title.
	namePlug := ResolvedPlugin{ID: "ext_name", Enabled: true, Config: map[string]any{"pattern": "{short}.strm", "stripEnglishAlias": true, "maxTitleLen": 40}}
	if got := BuildStrmFilenameWithContext("Wonder Woman 1984 (2020).mkv", StrmNameContext{}, namePlug, ResolvedPlugin{}); !strings.Contains(got, "1984") {
		t.Fatalf("expected 1984 preserved in Wonder Woman 1984, got %q", got)
	}
	if got := BuildStrmFilenameWithContext("Spider-Man - 2 (2004).mkv", StrmNameContext{}, namePlug, ResolvedPlugin{}); !strings.Contains(got, "2") {
		t.Fatalf("expected sequel 2 preserved in Spider-Man - 2, got %q", got)
	}

	// 5. multiContEpRe refuses cross-season merge; strongEpRe ignores E2024/E1080.
	cross := ParseMediaInfoFull("Show.S01E01-S02E02.mkv")
	if cross.Season != 1 || cross.Episode != 1 || cross.EpisodeEnd != 0 {
		t.Fatalf("expected cross-season S01E01-S02E02 NOT merged, got %+v", cross)
	}
	same := ParseMediaInfoFull("Show.S01E01-S01E02.mkv")
	if same.Season != 1 || same.Episode != 1 || same.EpisodeEnd != 2 {
		t.Fatalf("expected same-season S01E01-S01E02 merged, got %+v", same)
	}
	for _, title := range []string{"Formula E2024.mkv", "Project E1080.mkv"} {
		info := ParseMediaInfoFull(title)
		if info.Episode != 0 {
			t.Fatalf("expected %q NOT parsed as episode number, got %+v", title, info)
		}
	}
}

func TestWaveP2AuditFileURLCrossDirAndScopedSubdir(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "wave_p2_audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// 1. resolveLocalStrmTargetPath handles file://C:/... on Windows (and file:///path on Unix).
	realVideo := filepath.Join(dir, "real.mkv")
	if err := os.WriteFile(realVideo, []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	slash := filepath.ToSlash(realVideo)
	var fileURL string
	if runtime.GOOS == "windows" {
		fileURL = "file://" + slash
	} else {
		u := &url.URL{Scheme: "file", Path: slash}
		fileURL = u.String()
	}
	resolved, ok := resolveLocalStrmTargetPath(fileURL)
	if !ok || filepath.Clean(resolved) != filepath.Clean(realVideo) {
		t.Fatalf("resolveLocalStrmTargetPath(%q) = (%q, %v), want (%q, true)", fileURL, resolved, ok, realVideo)
	}

	// 2. Two distinct shows without year in different directories must NOT cross-collide as missing episodes.
	showA := filepath.Join(dir, "ShowA", "同名剧")
	showB := filepath.Join(dir, "ShowB", "同名剧")
	_ = os.MkdirAll(showA, 0o755)
	_ = os.MkdirAll(showB, 0o755)
	_ = os.WriteFile(filepath.Join(showA, "同名剧.S01E01.mkv"), []byte("1"), 0o644)
	_ = os.WriteFile(filepath.Join(showB, "同名剧.S01E05.mkv"), []byte("5"), 0o644)
	_, stats, err := AuditLocalLibraryScoped(context.Background(), db, dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if stats["missing"] != 0 {
		t.Fatalf("expected 0 missing episodes across separate yearless dirs, got %d", stats["missing"])
	}

	// 3. replaceScopedOnly=true collapses BDMV directly under rootDir and inherits rootDir name.
	discDir := filepath.Join(dir, "Dune (2021)")
	_ = os.MkdirAll(filepath.Join(discDir, "BDMV"), 0o755)
	assets, _, err := AuditLocalLibraryScoped(context.Background(), db, discDir, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(assets) != 1 || assets[0].Title != "Dune" || assets[0].Year != 2021 {
		t.Fatalf("expected scoped BDMV collapsed to Dune (2021), got %+v", assets)
	}
}

// --- merged from wave_q1_engine_test.go ---

func TestWaveQ1SchedulerPauseCancelsCronAndTemplateRegressions(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "wave_q1_eng.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// 1. Scheduler.Pause() cancels cronCtx immediately so blocking callbacks exit promptly.
	sched := NewScheduler(db, nil)
	cronCtx, cronCancel := context.WithCancel(context.Background())
	c := cron.New()
	started := make(chan struct{})
	if _, err := c.AddFunc("@every 1s", func() {
		select {
		case <-started:
		default:
			close(started)
		}
		<-cronCtx.Done()
	}); err != nil {
		t.Fatal(err)
	}
	c.Start()
	sched.mu.Lock()
	sched.started = true
	sched.cron = c
	sched.cronCancel = cronCancel
	sched.ctx, sched.cancel = context.WithCancel(context.Background())
	sched.mu.Unlock()

	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("cron job did not start in time")
	}
	if err := sched.Pause(); err != nil {
		t.Fatalf("expected Pause to succeed promptly after cancelling cronCtx, got %v", err)
	}
	sched.Stop()

	// 2. strongEpRe continues past filtered E2024/E1080/EP00 to find real S01E05/EP03/S01E01.
	cases := []struct {
		name   string
		season int
		ep     int
	}{
		{"Show.E2024.S01E05.mkv", 1, 5},
		{"Model.E1080.EP03.mkv", 1, 3},
		{"Title.EP00.S01E01.mkv", 1, 1},
	}
	for _, tc := range cases {
		info := ParseMediaInfoFull(tc.name)
		if info.Season != tc.season || info.Episode != tc.ep {
			t.Fatalf("ParseMediaInfoFull(%q) = S%02dE%02d, want S%02dE%02d", tc.name, info.Season, info.Episode, tc.season, tc.ep)
		}
	}

	// 3. BuildStrmFilenameWithContext falls back to original stem.strm when template renders empty.
	emptyTpl := ResolvedPlugin{ID: "ext_name", Enabled: true, Config: map[string]any{"pattern": "{year}"}}
	if got := BuildStrmFilenameWithContext("NoYearFilm.mkv", StrmNameContext{}, emptyTpl, ResolvedPlugin{}); got != "NoYearFilm.strm" {
		t.Fatalf("expected empty template fallback to NoYearFilm.strm, got %q", got)
	}

	// 4. ResetCleanupInFlight clears stuck entries.
	cleanupInFlight.Store(int64(999), struct{}{})
	ResetCleanupInFlight()
	if _, ok := cleanupInFlight.Load(int64(999)); ok {
		t.Fatal("expected cleanupInFlight cleared by ResetCleanupInFlight")
	}
}

// --- Wave 45 regression tests ---

func TestWave45TinyLibrary50PctProtected(t *testing.T) {
	dir := t.TempDir()
	mgr := NewStrmProtectionManagerForPipeline(dir, "p_w45", 10, 3, 0.3)
	mgr.SetMinFileCount(100)
	var toDel, present []string
	for i := 0; i < 45; i++ {
		toDel = append(toDel, filepath.Join(dir, fmt.Sprintf("del_%02d.strm", i)))
		present = append(present, filepath.Join(dir, fmt.Sprintf("keep_%02d.strm", i)))
	}
	approved, prot, _ := mgr.ProcessScoped(toDel, present, 90, true, "")
	if len(approved) != 0 || prot != 45 {
		t.Fatalf("expected 90->45 (50%%) tiny-lib wipe to be protected by grace scans, got approved=%d prot=%d", len(approved), prot)
	}
}
