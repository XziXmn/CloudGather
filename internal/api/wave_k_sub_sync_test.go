package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWaveKHandleSubscriptionsSyncScheduleRefetches(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	_, _ = db.SaveStorage(store.Storage{
		ID:         "local_sub",
		Name:       "local",
		DriverType: "local",
		Config:     store.StorageConfig{RootPath: dir},
	})
	srv := NewServer(db, dir, nil)
	defer srv.SubEngine.Stop()

	body := `{"title":"测试剧集","mediaType":"tv","primaryStorageId":"local_sub","primaryDstPath":"/TV","syncSchedule":true}`
	req := httptest.NewRequest(http.MethodPost, "/api/v2/subscriptions", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.handleSubscriptions(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 creating subscription with syncSchedule=true, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		ID           string             `json:"id"`
		Subscription store.Subscription `json:"subscription"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("invalid json response: %v", err)
	}
	if resp.ID == "" || resp.Subscription.ID != resp.ID {
		t.Fatalf("unexpected response payload: %+v", resp)
	}
}
