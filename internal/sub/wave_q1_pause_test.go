package sub

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWaveQ1PauseAndDrainStaysStoppedAndResetsProviders(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "wave_q1_sub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	eng := NewEngine(db, nil, nil)
	defer eng.Stop()

	if err := eng.PauseAndDrain(); err != nil {
		t.Fatalf("PauseAndDrain failed: %v", err)
	}
	eng.stopMu.RLock()
	st := eng.stopped
	eng.stopMu.RUnlock()
	if !st {
		t.Fatal("expected engine to stay stopped=true after PauseAndDrain until Resume()")
	}
	// Calling PauseAndDrain twice consecutively must be safe (no WaitGroup reuse panic).
	if err := eng.PauseAndDrain(); err != nil {
		t.Fatalf("second PauseAndDrain failed: %v", err)
	}
	eng.Resume()
	eng.stopMu.RLock()
	st2 := eng.stopped
	eng.stopMu.RUnlock()
	if st2 {
		t.Fatal("expected engine stopped=false after Resume()")
	}

	// ResetProviderStates clears cooldown budget.
	eng.registry.budget.RecordFailure("tg", time.Now())
	eng.registry.budget.cooldown["tg"] = time.Now().Add(10 * time.Minute)
	eng.ResetProviderStates()
	if ok, _ := eng.registry.budget.Allow("tg", 0, time.Now()); !ok {
		t.Fatal("expected cooldown cleared after ResetProviderStates")
	}
}
