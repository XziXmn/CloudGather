package engine

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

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
