package sub

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/engine"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWaveIStopWithContextHaltsCascadeAndIngest(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	runner := engine.NewRunner(db, nil)
	e := NewEngine(db, runner, nil)
	e.cascadeDebounce = 40 * time.Millisecond

	e.scheduleCascade("nonexistent-pipeline", "/a")
	stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	e.StopWithContext(stopCtx)

	if err := stopCtx.Err(); err != nil {
		t.Fatalf("StopWithContext timed out: %v", err)
	}

	// Scheduling or ingesting after StopWithContext must be a safe no-op.
	var called atomic.Int32
	e.cascadeTimers = map[string]*time.Timer{}
	e.scheduleCascade("nonexistent-pipeline", "/b")
	if len(e.cascadeTimers) != 0 {
		t.Fatal("expected scheduleCascade after stop to register no timer")
	}
	if matched, err := e.IngestTGMessage(context.Background(), "@ch", "1", "test"); err != nil || len(matched) != 0 || called.Load() != 0 {
		t.Fatalf("expected IngestTGMessage after stop to return 0,nil got %v,%v", matched, err)
	}
}
