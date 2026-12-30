package engine

import (
	"context"
	"path/filepath"
	"sync"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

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
