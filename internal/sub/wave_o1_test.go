package sub

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWaveO1DrainAndResetRespectsPermanentStopAndContext(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "sub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	e := NewEngine(db, nil, nil)
	if err := e.DrainAndReset(); err != nil {
		t.Fatalf("unexpected DrainAndReset error on idle engine: %v", err)
	}
	e.StopWithContext(context.Background())
	if err := e.DrainAndReset(); err == nil {
		t.Fatal("expected DrainAndReset after Stop to return error")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	e.RunDueChecks(ctx)
}
