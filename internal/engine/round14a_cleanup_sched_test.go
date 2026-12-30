package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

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
