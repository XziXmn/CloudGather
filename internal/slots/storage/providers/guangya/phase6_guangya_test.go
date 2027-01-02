package guangya

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

func TestGuangya_RemoveByIDWaitsAsyncTaskFailure(t *testing.T) {
	var listHits, deleteHits, taskStatusHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/nd.bizuserres.s/v1/file/delete_file":
			deleteHits.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"taskId": "tk-fail"}})
		case "/nd.bizuserres.s/v1/get_task_status":
			taskStatusHits.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"status": "failed", "message": "async delete denied"}})
		case "/userres/v1/file/get_file_list":
			listHits.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"total": 1, "list": []map[string]any{{"fileId": "fid-1", "fileName": "a.mkv", "resType": 1, "fileSize": 10}}}})
		default:
			t.Errorf("unexpected guangya route hit: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	d := New(storage.DriverConfig{
		DriverType: "guangya",
		Host:       srv.URL,
		Token:      "tok",
		Extra:      map[string]any{"auth_mode": "api_full", "api_base": srv.URL, "allow_upload": true},
	})
	err := d.RemoveByID(context.Background(), "/a.mkv", "fid-1")
	if err == nil {
		t.Fatal("RemoveByID MUST fail when async delete task fails")
	}
	if deleteHits.Load() != 1 || taskStatusHits.Load() < 1 {
		t.Fatalf("expected real delete & task status routes hit (deleteHits=%d taskStatusHits=%d listHits=%d err=%v)", deleteHits.Load(), taskStatusHits.Load(), listHits.Load(), err)
	}
}

func TestGuangya_OpenAPIPaginationAndResolveDirectNotExist(t *testing.T) {
	var resolveMode atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/openapi/v1/file/get_file_list":
			if resolveMode.Load() {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code": 0,
					"data": map[string]any{"total": 0, "has_more": false, "items": []map[string]any{}},
				})
				return
			}
			var req struct{ Page int `json:"page"` }
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.Page == 1 {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code": 0,
					"data": map[string]any{
						"total":    2,
						"has_more": false,
						"items":    []map[string]any{{"file_id": "1", "name": "a.mkv", "size": 5}},
					},
				})
				return
			}
			// Page 2 returns duplicate item -> len(seenIDs) < total must abort.
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"total":    2,
					"has_more": false,
					"items":    []map[string]any{{"file_id": "1", "name": "a.mkv", "size": 5}},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	d := New(storage.DriverConfig{
		DriverType: "guangya",
		Host:       srv.URL,
		Token:      "tok",
		Extra:      map[string]any{"auth_mode": "openapi", "api_base": srv.URL},
	})
	if _, err := d.List(context.Background(), "/"); err == nil {
		t.Fatal("expected error when OpenAPI pagination ends with fewer unique items than total")
	}
	resolveMode.Store(true)
	if _, _, err := d.ResolveDirectURL(context.Background(), "/nope.mkv", ""); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected os.ErrNotExist from ResolveDirectURL when missing, got %v", err)
	}
}
