package mediawarp

import (
	"context"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWave76ShutdownStopsLogWriterPromptly(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "mw.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	before := runtime.NumGoroutine()
	svc := NewService(db)
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 30; i++ {
				svc.RecordLog(ProxyLogEntry{
					Level:    "ok",
					Kind:     "proxy",
					Instance: "inst",
					Method:   "GET",
					Path:     "/Items/1",
					Status:   200,
				})
				if i%10 == 0 {
					svc.flushLogs()
				}
			}
		}(g)
	}
	wg.Wait()
	svc.flushLogs()

	start := time.Now()
	svc.Shutdown(context.Background())
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("expected Shutdown to stop log writer promptly, took %v", elapsed)
	}
	svc.logWorkerMu.Lock()
	running := svc.logWorkerRunning
	svc.logWorkerMu.Unlock()
	if running {
		t.Fatal("expected logWorkerRunning=false after Shutdown")
	}
	rows, err := db.ListProxyLogs("all", "all", "", 200)
	if err != nil || len(rows) != 120 {
		t.Fatalf("expected 120 persisted proxy logs, got len=%d err=%v", len(rows), err)
	}
	// Give scheduler a tiny moment for deferred exit and confirm no leaked writer goroutine.
	time.Sleep(50 * time.Millisecond)
	if after := runtime.NumGoroutine(); after > before+2 {
		t.Fatalf("possible goroutine leak: before=%d after=%d", before, after)
	}
}
