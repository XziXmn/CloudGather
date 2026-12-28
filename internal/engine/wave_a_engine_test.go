package engine

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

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
