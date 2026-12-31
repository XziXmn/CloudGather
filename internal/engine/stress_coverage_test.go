package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func waitGoroutinesConverge(t *testing.T, base, slack int) int {
	t.Helper()
	deadline := time.Now().Add(1500 * time.Millisecond)
	var cur int
	for {
		runtime.GC()
		cur = runtime.NumGoroutine()
		if cur <= base+slack {
			return cur
		}
		if time.Now().After(deadline) {
			return cur
		}
		time.Sleep(30 * time.Millisecond)
	}
}

func TestNight7LargeDirConcurrentStrmAndDisambig(t *testing.T) {
	dir := t.TempDir()
	srcRoot := filepath.Join(dir, "src")
	dstRoot := filepath.Join(dir, "dst")
	if err := os.MkdirAll(srcRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dstRoot, 0o755); err != nil {
		t.Fatal(err)
	}

	const numDirs = 100
	const filesPerDir = 21 // 100 * 21 = 2100 files
	for i := 0; i < numDirs; i++ {
		sub := filepath.Join(srcRoot, fmt.Sprintf("Show_%03d", i))
		if err := os.MkdirAll(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		// Multi-version pair + multilingual subtitles + nfo + poster + 11 extra episodes/sidecars
		files := map[string]string{
			fmt.Sprintf("Dune.Show%03d.2024.1080p.WEB-DL.mkv", i):        "v1",
			fmt.Sprintf("Dune.Show%03d.2024.1080p.WEB-DL.zh.srt", i):     "s1",
			fmt.Sprintf("Dune.Show%03d.2024.1080p.WEB-DL.en.srt", i):     "s2",
			fmt.Sprintf("Dune.Show%03d.2024.1080p.WEB-DL.nfo", i):        "<movie/>",
			fmt.Sprintf("Dune.Show%03d.2024.1080p.WEB-DL-poster.jpg", i): "jpg",
			fmt.Sprintf("Dune.Show%03d.2024.2160p.REMUX.mkv", i):         "v2",
			fmt.Sprintf("Dune.Show%03d.2024.2160p.REMUX.zh.srt", i):      "s3",
			fmt.Sprintf("Dune.Show%03d.2024.2160p.REMUX.en.srt", i):      "s4",
			fmt.Sprintf("Dune.Show%03d.2024.2160p.REMUX.nfo", i):         "<movie/>",
			fmt.Sprintf("Dune.Show%03d.2024.2160p.REMUX-poster.jpg", i):  "jpg",
		}
		for ep := 1; ep <= 11; ep++ {
			files[fmt.Sprintf("Show%03d.S01E%02d.1080p.mkv", i, ep)] = "ep"
		}
		if len(files) != filesPerDir {
			t.Fatalf("expected %d files per dir, got %d", filesPerDir, len(files))
		}
		for name, body := range files {
			if err := os.WriteFile(filepath.Join(sub, name), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}

	db, err := store.Open(filepath.Join(dir, "stress.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Disable request delay and crank concurrency to stress concurrent scan & disambig.
	sys, _ := db.GetSystemSettings()
	sys.DefaultDelayMs = 0
	sys.DefaultJitter = false
	sys.DefaultScanConc = 8
	sys.DefaultSubConc = 4
	sys.MaxTasks = 4
	if err := db.SaveSystemSettings(sys); err != nil {
		t.Fatal(err)
	}
	if err := db.SavePlugin("ext_delay", false, map[string]any{"minMs": "0", "maxMs": "0"}); err != nil {
		t.Fatal(err)
	}
	if err := db.SavePlugin("ext_name", true, map[string]any{"pattern": "{short}{(,cloud,)}.strm", "cloudLabel": "123pan", "maxTitleLen": "24", "stripEnglishAlias": true}); err != nil {
		t.Fatal(err)
	}

	if _, err := db.SaveStorage(store.Storage{
		ID:         "st_src",
		Name:       "压测源",
		DriverType: "local",
		Enabled:    true,
		Status:     "online",
		Config:     store.StorageConfig{RootPath: srcRoot},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SaveStorage(store.Storage{
		ID:         "st_dst",
		Name:       "压测目标",
		DriverType: "local",
		Enabled:    true,
		Status:     "online",
		Config:     store.StorageConfig{RootPath: dstRoot},
	}); err != nil {
		t.Fatal(err)
	}

	p, err := db.SavePipeline(store.Pipeline{
		ID:         "stress_2100",
		Name:       "2100文件并发压测",
		Steps:      []string{"strm"},
		Enabled:    true,
		SrcStorage: "st_src",
		SrcPath:    "/",
		DstStorage: "st_dst",
		DstPath:    "/",
		Workflow: &store.WorkflowSpec{
			Version: 2,
			Nodes: []store.WorkflowNode{
				{
					ID:      "n_strm",
					Type:    "strm_gen",
					Enabled: true,
					Input:   &store.WorkflowEndpoint{Mode: "explicit", StorageID: "st_src", Path: "/"},
					Output:  &store.WorkflowEndpoint{Mode: "explicit", StorageID: "st_dst", Path: "/"},
					Config: map[string]any{
						"format":         "path",
						"structure":      "tree",
						"updateMode":     "incremental",
						"dirTimeCheck":   false,
						"urlEncode":      true,
						"bdmvMerge":      true,
						"overwrite":      true,
						"keepLocalAsset": true,
					},
					Modifiers: []store.WorkflowModifier{
						{ID: "m_side", Type: "sidecar_sync", Enabled: true, Config: map[string]any{"sub": true, "img": true, "nfo": true}},
						{ID: "m_name", Type: "strm_rename", Enabled: true, Config: map[string]any{"pattern": "{short}{(,cloud,)}.strm", "cloudLabel": "123pan"}},
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	runner := NewRunner(db, nil)
	baseG := runtime.NumGoroutine()
	start := time.Now()
	rec, err := runner.Run(context.Background(), p.ID, "stress", "", true, true)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("stress run failed: %v", err)
	}
	if rec.Status != "ok" || rec.Fail != 0 {
		t.Fatalf("unexpected run record: %+v", rec)
	}
	// Verify every directory generated 13 strm files (2 disambiguated movie versions + 11 eps) and aligned subtitles.
	strmTotal := 0
	subTotal := 0
	for i := 0; i < numDirs; i++ {
		sub := filepath.Join(dstRoot, fmt.Sprintf("Show_%03d", i))
		entries, err := os.ReadDir(sub)
		if err != nil {
			t.Fatalf("missing output dir %s: %v", sub, err)
		}
		dirStrm := 0
		dirSub := 0
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".strm") {
				dirStrm++
			}
			if strings.HasSuffix(e.Name(), ".srt") {
				dirSub++
			}
		}
		if dirStrm != 13 {
			t.Fatalf("dir Show_%03d expected 13 strm files, got %d", i, dirStrm)
		}
		if dirSub != 4 {
			t.Fatalf("dir Show_%03d expected 4 subtitle files, got %d", i, dirSub)
		}
		strmTotal += dirStrm
		subTotal += dirSub
	}
	t.Logf("2100-file concurrent STRM run finished in %v (ok=%d strm=%d subs=%d)", elapsed, rec.OK, strmTotal, subTotal)
	afterG := waitGoroutinesConverge(t, baseG, 6)
	if afterG > baseG+6 {
		t.Fatalf("goroutine leak detected: base=%d after=%d", baseG, afterG)
	}
}

func TestNight7RunnerSchedulerLifecycleAndBackupRestore(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "life.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Helper metadata/module functions
	mods := ModuleCatalog()
	if len(mods) < 10 {
		t.Fatalf("expected full module catalog, got %d", len(mods))
	}
	schema := WorkflowSchemaSpec()
	if schema["version"] == nil {
		t.Fatalf("expected WorkflowSchemaSpec version")
	}
	wp := store.Pipeline{
		Workflow: &store.WorkflowSpec{
			Version: 2,
			Nodes: []store.WorkflowNode{
				{ID: "n1", Type: "file_sync", Enabled: true, Input: &store.WorkflowEndpoint{Mode: "explicit", StorageID: "local-default", Path: "/in"}, Output: &store.WorkflowEndpoint{Mode: "explicit", StorageID: "local-default", Path: "/out"}},
			},
		},
	}
	SyncLegacyFieldsFromWorkflow(&wp)
	if wp.SrcPath != "/in" || wp.DstPath != "/out" {
		t.Fatalf("SyncLegacyFieldsFromWorkflow failed: %+v", wp)
	}

	// collectSkipWords / shouldSkipByWord
	words := collectSkipWords([]string{"custom_skip"}, []store.PluginItem{{ID: "ext_skip", Enabled: true, Config: map[string]any{"words": "预告片, sample"}}})
	if !shouldSkipByWord("Movie.sample.mkv", words) || !shouldSkipByWord("MY_CUSTOM_SKIP.mkv", words) || shouldSkipByWord("Dune.2024.mkv", words) {
		t.Fatalf("unexpected shouldSkipByWord results with words=%v", words)
	}

	// SanitizeRemoteFilename via LocalDriver
	srcDir := filepath.Join(dir, "files")
	_ = os.MkdirAll(srcDir, 0o755)
	badFile := filepath.Join(srcDir, "Movie  Trail.mkv")
	_ = os.WriteFile(badFile, []byte("x"), 0o644)
	ld := storage.NewLocalDriver(srcDir, false, "")
	cleanEnt, renamed, err := SanitizeRemoteFilename(context.Background(), ld, storage.Entry{Name: "Movie  Trail.mkv", Path: "/Movie  Trail.mkv"}, ResolvedPlugin{Enabled: true, Config: map[string]any{"replace": "_", "trim": true, "compatTruncate": true}})
	if err != nil {
		t.Fatalf("SanitizeRemoteFilename err: %v", err)
	}
	_ = cleanEnt
	_ = renamed

	// RewriteStrmContents
	strmDir := filepath.Join(dir, "strm_rewrite")
	_ = os.MkdirAll(strmDir, 0o755)
	sf := filepath.Join(strmDir, "A.strm")
	_ = os.WriteFile(sf, []byte("http://old.local:8086/play/id/s/1"), 0o644)
	replaced, orig, err := RewriteStrmContents(strmDir, "http://old.local:8086", "https://new.example.com")
	if err != nil || replaced != 1 || len(orig) != 1 {
		t.Fatalf("RewriteStrmContents failed: replaced=%d orig=%d err=%v", replaced, len(orig), err)
	}
	raw, _ := os.ReadFile(sf)
	if !strings.HasPrefix(string(raw), "https://new.example.com") {
		t.Fatalf("unexpected rewritten strm: %s", raw)
	}

	// Mock Emby / Jellyfin / fnOS media servers for TestMediaServer & TriggerMediaServerRefresh
	var hitPaths []string
	var hitMu sync.Mutex
	msSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitMu.Lock()
		hitPaths = append(hitPaths, r.URL.Path)
		hitMu.Unlock()
		if strings.Contains(r.URL.Path, "/System/Info") {
			_ = json.NewEncoder(w).Encode(map[string]any{"ServerName": "MockEmby"})
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer msSrv.Close()
	for _, tp := range []string{"emby", "jellyfin", "fnos"} {
		srv := store.MediaServer{Name: tp, Type: tp, Host: msSrv.URL, APIKey: "tok"}
		if _, err := TestMediaServer(context.Background(), srv); err != nil {
			t.Fatalf("TestMediaServer(%s) failed: %v", tp, err)
		}
		if err := TriggerMediaServerRefresh(context.Background(), srv, "/movies/Dune"); err != nil {
			t.Fatalf("TriggerMediaServerRefresh(%s) failed: %v", tp, err)
		}
	}

	// Backup -> mutate -> RestoreBackup
	bkDir := filepath.Join(dir, "backups")
	_, err = db.SavePipeline(store.Pipeline{ID: "bk_keep", Name: "保留任务", Steps: []string{"strm"}, Enabled: true, SrcStorage: "local-default", SrcPath: "/", DstStorage: "local-default", DstPath: "/out"})
	if err != nil {
		t.Fatal(err)
	}
	snap, err := CreateBackup(db, bkDir, "v2-test", "pre-change")
	if err != nil {
		t.Fatalf("CreateBackup failed: %v", err)
	}
	if err := db.DeletePipeline("bk_keep"); err != nil {
		t.Fatal(err)
	}
	runner := NewRunner(db, nil)
	preSnap, err := RestoreBackup(db, runner, bkDir, "v2-test", snap.ID)
	if err != nil {
		t.Fatalf("RestoreBackup failed: %v", err)
	}
	if preSnap.ID == "" {
		t.Fatalf("expected pre-restore safety backup snapshot")
	}
	if got, err := db.GetPipeline("bk_keep"); err != nil || got.Name != "保留任务" {
		t.Fatalf("expected bk_keep restored, got %+v err=%v", got, err)
	}

	// Runner async + queue + Cancel + Shutdown + Scheduler lifecycle + zero goroutine leak
	if _, err := db.SaveStorage(store.Storage{ID: "st_loop", Name: "Loop", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: srcDir}}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		_, _ = db.SavePipeline(store.Pipeline{ID: fmt.Sprintf("async_%d", i), Name: fmt.Sprintf("Async%d", i), Steps: []string{"strm"}, Enabled: true, CronExpr: "15 4 * * *", ScheduleMode: "cron", SrcStorage: "st_loop", SrcPath: "/", DstStorage: "st_loop", DstPath: "/out"})
	}
	baseG := runtime.NumGoroutine()
	if expr, txt := RandomOffPeakCron(); expr == "" || txt == "" {
		t.Fatalf("unexpected RandomOffPeakCron: %q %q", expr, txt)
	}
	sched := NewScheduler(db, runner)
	if err := sched.Start(context.Background()); err != nil {
		t.Fatalf("sched Start: %v", err)
	}
	if err := sched.Reload(); err != nil {
		t.Fatalf("sched Reload: %v", err)
	}
	_, _ = runner.Run(context.Background(), "async_0", "manual", "", false, false)
	_, _ = runner.Run(context.Background(), "async_0", "manual", "", false, false) // queued
	_ = runner.IsRunning("async_0")
	_ = runner.Cancel("async_0")
	shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	runner.Shutdown(shutCtx)
	sched.Stop()
	if runner.HasActiveRuns() {
		t.Fatalf("expected zero active runs after Shutdown")
	}
	afterG := waitGoroutinesConverge(t, baseG, 6)
	if afterG > baseG+6 {
		t.Fatalf("goroutine leak after runner/scheduler stop: base=%d after=%d", baseG, afterG)
	}
}
