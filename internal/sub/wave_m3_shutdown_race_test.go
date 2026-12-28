package sub

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/engine"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWaveM3_ScheduleCascadeAndStopRaceFree(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	runner := engine.NewRunner(db, nil)
	eng := NewEngine(db, runner, nil)
	eng.cascadeDebounce = 10 * time.Millisecond

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				eng.scheduleCascade("nonexistent_pipeline", "")
			}
		}()
	}
	time.Sleep(5 * time.Millisecond)
	stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	eng.StopWithContext(stopCtx)
	wg.Wait()

	// Verify sync branch also respects StopWithContext safely under -race.
	engSync := NewEngine(db, runner, nil)
	engSync.cascadeDebounce = 0
	var wg2 sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg2.Add(1)
		go func() {
			defer wg2.Done()
			engSync.scheduleCascade("nonexistent_pipeline", "")
		}()
	}
	engSync.StopWithContext(stopCtx)
	wg2.Wait()
}
