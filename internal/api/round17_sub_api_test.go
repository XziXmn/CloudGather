package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/bus"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestRound17SubscriptionAPIValidationAndIsolation(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "r17_api.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	_, _ = db.SaveStorage(store.Storage{ID: "st_a", Name: "存储A", DriverType: "local", RootPath: dir, Enabled: true})
	srv := NewServer(db, dir, nil)
	admin := bus.Principal{ID: "u1", Name: "管理员", Kind: "user", Perms: []string{bus.PermRead, bus.PermRun, bus.PermConfig, bus.PermClean}}

	// 1. sub.create rejects reserved IDs, path traversal, and missing storages.
	badCases := []string{
		`{"id":"candidates","title":"bad","primaryStorageId":"st_a","primaryDstPath":"/ok"}`,
		`{"id":"offline-jobs","title":"bad","primaryStorageId":"st_a","primaryDstPath":"/ok"}`,
		`{"id":"search","title":"bad","primaryStorageId":"st_a","primaryDstPath":"/ok"}`,
		`{"id":"ingest","title":"bad","primaryStorageId":"st_a","primaryDstPath":"/ok"}`,
		`{"id":"a/b","title":"bad","primaryStorageId":"st_a","primaryDstPath":"/ok"}`,
		`{"id":"ok1","title":"bad","primaryStorageId":"st_a","primaryDstPath":"/a/../b"}`,
		`{"id":"ok2","title":"bad","primaryStorageId":"missing_st","primaryDstPath":"/ok"}`,
		`{"id":"ok3","title":"bad","primaryStorageId":"st_a","primaryDstPath":"/ok","secondaryStorageId":"missing_sec"}`,
	}
	for _, raw := range badCases {
		if _, err := srv.Bus.Call(context.Background(), admin, "sub.create", json.RawMessage(raw)); err == nil {
			t.Fatalf("expected sub.create error for %s", raw)
		}
	}

	// 2. sub.create valid + overwrite + undo restores previous record cleanly.
	if _, err := srv.Bus.Call(context.Background(), admin, "sub.create", json.RawMessage(`{"id":"sub_1","title":"原标题","primaryStorageId":"st_a","primaryDstPath":"/ok"}`)); err != nil {
		t.Fatalf("sub.create initial failed: %v", err)
	}
	ovRes, err := srv.Bus.Call(context.Background(), admin, "sub.create", json.RawMessage(`{"id":"sub_1","title":"新标题","primaryStorageId":"st_a","primaryDstPath":"/ok"}`))
	if err != nil {
		t.Fatalf("sub.create overwrite failed: %v", err)
	}
	aid := ovRes.(map[string]any)["auditId"].(string)
	if _, err := srv.Bus.Call(context.Background(), admin, "audit.undo", json.RawMessage(`{"id":"`+aid+`"}`)); err != nil {
		t.Fatalf("audit.undo overwrite failed: %v", err)
	}
	got, _ := db.GetSubscription("sub_1")
	if got.Title != "原标题" {
		t.Fatalf("expected undo to restore 原标题, got %s", got.Title)
	}

	// 3. sub.update whitelist prevents mutating runtime fields.
	_ = db.UpdateSubscriptionRuntime("sub_1", "", "WINDOW_ACTIVE", 2, "2026-05-01T00:00:00Z", "2026-05-01T01:00:00Z", "err0")
	if _, err := srv.Bus.Call(context.Background(), admin, "sub.update", json.RawMessage(`{"id":"sub_1","title":"已更新","windowState":"COMPLETED","lastCheckAt":"1999-01-01T00:00:00Z","status":"paused"}`)); err != nil {
		t.Fatalf("sub.update failed: %v", err)
	}
	after, _ := db.GetSubscription("sub_1")
	if after.Title != "已更新" {
		t.Fatalf("expected updated title, got %s", after.Title)
	}
	if after.WindowState != "WINDOW_ACTIVE" || after.Status != "airing" || after.LastCheckAt != "2026-05-01T00:00:00Z" {
		t.Fatalf("runtime fields must not be overwritten via sub.update: %+v", after)
	}

	// 4. Nested approve endpoint enforces candidate ownership against subId.
	_, _ = db.SaveSubscription(store.Subscription{ID: "sub_2", Title: "第二部", PrimaryStorageID: "st_a", PrimaryDstPath: "/s2"})
	cand, _, err := db.UpsertSubscriptionCandidate(store.SubscriptionCandidate{
		SubscriptionID: "sub_2",
		Fingerprint:    "fp_cross",
		Origin:         "tg",
		Kind:           "share_guangya",
		Title:          "第二部 S01E01",
		Status:         "pending_approval",
	})
	if err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()
	req := httptest.NewRequest(http.MethodPost, "/api/v2/subscriptions/sub_1/candidates/"+cand.ID+"/approve", bytes.NewBufferString(`{}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code == http.StatusOK {
		t.Fatalf("cross-subscription candidate approve must be rejected, got 200: %s", rec.Body.String())
	}

	// 5. offline-jobs endpoint filters strictly by subscriptionId via ListOfflineJobsBySubscription.
	_, _ = db.CreateOfflineJob(store.SubscriptionOfflineJob{SubscriptionID: "sub_1", StorageID: "st_a", Provider: "local", RemoteTaskID: "r1", Status: "running"})
	_, _ = db.CreateOfflineJob(store.SubscriptionOfflineJob{SubscriptionID: "sub_2", StorageID: "st_a", Provider: "local", RemoteTaskID: "r2", Status: "running"})

	recAll := httptest.NewRecorder()
	h.ServeHTTP(recAll, httptest.NewRequest(http.MethodGet, "/api/v2/subscriptions/offline-jobs", nil))
	if recAll.Code != http.StatusOK {
		t.Fatalf("list all offline-jobs failed: %d", recAll.Code)
	}
	var allJobs []store.SubscriptionOfflineJob
	_ = json.Unmarshal(recAll.Body.Bytes(), &allJobs)
	if len(allJobs) != 2 {
		t.Fatalf("expected 2 offline jobs, got %d", len(allJobs))
	}

	recOne := httptest.NewRecorder()
	h.ServeHTTP(recOne, httptest.NewRequest(http.MethodGet, "/api/v2/subscriptions/offline-jobs?subscriptionId=sub_1", nil))
	var oneJobs []store.SubscriptionOfflineJob
	_ = json.Unmarshal(recOne.Body.Bytes(), &oneJobs)
	if len(oneJobs) != 1 || oneJobs[0].SubscriptionID != "sub_1" {
		t.Fatalf("expected 1 filtered job for sub_1, got %+v", oneJobs)
	}

	// 6. refreshSubscriptionSchedule advances windowState and returns nextCheckAt.
	res, err := srv.refreshSubscriptionSchedule(context.Background(), "sub_1")
	if err != nil {
		t.Fatalf("refreshSubscriptionSchedule failed: %v", err)
	}
	if _, ok := res["windowState"]; !ok {
		t.Fatalf("expected windowState in response: %+v", res)
	}
	if _, ok := res["nextCheckAt"]; !ok {
		t.Fatalf("expected nextCheckAt in response: %+v", res)
	}
}
