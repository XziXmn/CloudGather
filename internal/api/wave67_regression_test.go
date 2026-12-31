package api

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWave67BatchCheckNilEngineAndHeadlessNewServer(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "api.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	srv := NewServerWithOptions(db, t.TempDir(), nil, true)
	defer func() {
		srv.BeginShutdown()
		if srv.WebhookDisp != nil {
			srv.WebhookDisp.Stop()
		}
		if srv.Scheduler != nil {
			srv.Scheduler.Stop()
		}
		if srv.SubEngine != nil {
			srv.SubEngine.StopWithContext(context.Background())
		}
		if srv.MediaWarp != nil {
			srv.MediaWarp.Shutdown(context.Background())
		}
		if srv.Runner != nil {
			srv.Runner.Shutdown(context.Background())
		}
	}()
	if !srv.Headless {
		t.Fatal("expected NewServerWithOptions(..., true) to set Headless=true")
	}

	nilSrv := &Server{}
	res, err := nilSrv.batchSubscriptions(context.Background(), "tester", "human", []string{"sub1"}, "check")
	if err != nil {
		t.Fatalf("expected structured batch failure result instead of error, got %v", err)
	}
	if failed, _ := res["failed"].(int); failed != 1 {
		t.Fatalf("expected failed=1 when SubEngine is nil, got %+v", res)
	}
}
