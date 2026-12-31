package mediawarp

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWave74AsyncLogsFlushOnListAndShutdown(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "mw.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	svc := NewService(db)
	for i := 0; i < 65; i++ {
		svc.RecordLog(ProxyLogEntry{
			Level:    "ok",
			Kind:     "image",
			Instance: "inst-a",
			Method:   "GET",
			Path:     "/Items/1/Images/Primary",
			Status:   200,
			Cache:    "HIT-MEM",
		})
	}
	// ListLogs must flush async queue for strong consistency.
	rows := svc.ListLogs("image", "all", "", 100)
	if len(rows) != 65 {
		t.Fatalf("expected 65 flushed image logs, got %d", len(rows))
	}
	svc.RecordLog(ProxyLogEntry{
		Level:    "ok",
		Kind:     "302",
		Instance: "inst-a",
		Method:   "GET",
		Path:     "/play/id/s/1",
		Status:   302,
		Cache:    "302",
	})
	svc.Shutdown(context.Background())

	dbRows, err := db.ListProxyLogs("302", "all", "", 10)
	if err != nil || len(dbRows) != 1 {
		t.Fatalf("expected Shutdown to flush final 302 log, got len=%d err=%v", len(dbRows), err)
	}
}

func TestWave74StatsSortedAndRejectsMetadataUpstream(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "mw.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	mw := store.DefaultMediaWarpSettings()
	mw.ProxyEnabled = true
	mw.ProxyInstances = []store.ProxyInstance{
		{ID: "z-inst", Name: "Z", Enabled: true, Port: 8099, Upstream: "http://169.254.169.254"},
		{ID: "a-inst", Name: "A", Enabled: false, Port: 8098, Upstream: "http://127.0.0.1:8096"},
	}
	if err := db.SaveMediaWarpSettings(mw); err != nil {
		t.Fatal(err)
	}
	svc := NewService(db)
	defer svc.Shutdown(context.Background())
	if err := svc.SyncProxy(); err == nil {
		t.Fatal("expected SyncProxy to reject metadata upstream")
	}
	st := svc.Stats()
	if len(st.ProxyInstances) != 2 || st.ProxyInstances[0].ID != "a-inst" || st.ProxyInstances[1].ID != "z-inst" {
		t.Fatalf("expected ProxyInstances sorted by ID, got %+v", st.ProxyInstances)
	}
}
