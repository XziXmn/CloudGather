//go:build !no_guangya

package guangya

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestWaveO2GuangyaOfflineNoInfiniteCursor(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0,
			"data": map[string]any{
				"cursor": "always-non-empty",
				"total":  1,
				"list": []map[string]any{
					{"taskId": "t1", "fileName": "a.mkv", "status": 2, "progress": 100},
				},
			},
		})
	}))
	defer srv.Close()

	d := &Driver{
		apiBase:  srv.URL,
		authMode: modeFull,
		token:    "tok",
		client:   srv.Client(),
	}
	tasks, hasMore, err := d.ListOfflineTasks(context.Background(), 1, 20)
	if err != nil {
		t.Fatalf("ListOfflineTasks error: %v", err)
	}
	if len(tasks) != 1 || hasMore {
		t.Fatalf("expected 1 task and hasMore=false, got len=%d hasMore=%v", len(tasks), hasMore)
	}
}

func TestWaveO2GuangyaQRTransientError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	ap := &authProvider{}
	res, err := ap.PollQRLogin(context.Background(), map[string]string{
		"device_code":  "dc1",
		"account_base": srv.URL,
		"device_id":    "dev1",
	})
	if err == nil || res != nil {
		t.Fatalf("expected transient error on HTTP 502, got res=%+v err=%v", res, err)
	}
}

func TestWaveO2GuangyaFlashProbeErrBlocksRealUploadAndDeleteTempKept(t *testing.T) {
	var ossHit atomic.Bool
	var tempDeleted atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/userres/v1/file/get_file_list":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"list": []map[string]any{{"fileId": "old_1", "name": "dup.bin", "fileType": 1}},
				},
			})
		case "/nd.bizuserres.s/v1/get_res_center_token":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{"taskId": "tk_1"},
			})
		case "/nd.bizuserres.s/v1/check_can_flash_upload":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"code":0,"msg":"server err"}`))
		case "/nd.bizuserres.s/v1/file/delete_file":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if ids, ok := body["fileIds"].([]any); ok && len(ids) > 0 && ids[0] == "new_tmp" {
				tempDeleted.Store(true)
			}
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte("bad gateway"))
		case "/nd.bizuserres.s/v1/file/delete_upload_task":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0})
		default:
			ossHit.Store(true)
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer srv.Close()

	d := &Driver{
		apiBase:     srv.URL,
		authMode:    modeFull,
		token:       "tok",
		allowUpload: true,
		client:      srv.Client(),
		idCache:     map[string]cachedDirID{"/": {id: "0"}},
	}
	_, err := d.WriteStream(context.Background(), "/dup.bin", 4, strings.NewReader("data"), true)
	if err == nil {
		t.Fatal("expected WriteStream to fail when flash probe fails")
	}
	if ossHit.Load() {
		t.Fatal("expected OSS real upload NOT to run after flash probe error")
	}
	if tempDeleted.Load() {
		t.Fatal("expected temp file NOT to be deleted on uncertain delete_file failure")
	}
}
