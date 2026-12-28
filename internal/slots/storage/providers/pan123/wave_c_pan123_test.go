//go:build !no_pan123

package pan123

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

func TestWaveCPan123Hardening(t *testing.T) {
	// 1. Default allow_upload=false in web mode must refuse real upload
	dDef := New(storage.DriverConfig{
		DriverType: "pan123",
		Host:       "http://127.0.0.1:1",
		Token:      "tok",
		Extra:      map[string]any{"auth_mode": "web"},
	})
	if dDef.allowUpload {
		t.Fatal("expected pan123 web mode allowUpload default to false")
	}

	// 2. ListShare cursor pagination >100 items, trashed skip, anon 401 fallback
	var listHits atomic.Int32
	var anonFallbackHit atomic.Bool
	var mkdirHits atomic.Int32
	var copySaved atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/b/api/share/get":
			if r.Header.Get("Authorization") != "" && listHits.Load() == 0 {
				listHits.Add(1)
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"code":401,"message":"expired"}`))
				return
			}
			if r.Header.Get("Authorization") == "" {
				anonFallbackHit.Store(true)
			}
			nxt := r.URL.Query().Get("next")
			if nxt == "0" || nxt == "" {
				items := make([]map[string]any, 0, 100)
				for i := 1; i <= 100; i++ {
					items = append(items, map[string]any{"FileId": i, "FileName": fmt.Sprintf("f_%d.mkv", i), "Size": 10, "Type": 0, "Trashed": false})
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"Next": "cursor_2", "InfoList": items}})
				return
			}
			if nxt == "cursor_2" {
				items := []map[string]any{
					{"FileId": 101, "FileName": "f_101.mkv", "Size": 10, "Type": 0, "Trashed": false},
					{"FileId": 102, "FileName": "deleted.mkv", "Size": 10, "Type": 0, "Trashed": true},
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"Next": "-1", "InfoList": items}})
				return
			}
		case r.URL.Path == "/b/api/file/upload_request":
			mkdirHits.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"code":500,"message":"boom"}`))
			return
		case r.URL.Path == "/b/api/file/copy/async":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"task_id": "tk_fail"}})
			return
		case r.URL.Path == "/b/api/file/copy/async/result":
			copySaved.Store(true)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"status": -1, "message": "copy failed"}})
			return
		case r.URL.Path == "/api/user/sign_in":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "data": map[string]any{"token": "new_web_tok"}})
			return
		case r.URL.Path == "/b/api/v2/offline_download/task/resolve":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"list": []map[string]any{{"result": 0, "id": 99, "files": []map[string]any{{"id": 0}}}}}})
			return
		case r.URL.Path == "/b/api/v2/offline_download/task/submit":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"task_id": 777}})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	d := New(storage.DriverConfig{
		DriverType: "pan123",
		Host:       srv.URL,
		Token:      "stale_tok",
		Extra:      map[string]any{"auth_mode": "web", "web_api_base": srv.URL, "login_api_base": srv.URL},
	})
	listed, err := d.ListShare(context.Background(), storage.ShareRef{ShareID: "s_big"}, storage.ShareListOptions{MaxDepth: 0})
	if err != nil {
		t.Fatalf("ListShare failed: %v", err)
	}
	if !anonFallbackHit.Load() {
		t.Fatal("expected public ListShare to retry anonymously after 401")
	}
	if len(listed.Entries) != 101 {
		t.Fatalf("expected 101 non-trashed entries across 2 cursor pages, got %d", len(listed.Entries))
	}

	// 3. Non-idempotent write endpoint (mkdir) must NOT retry on HTTP 500
	if _, err := d.webMkdirByParent(context.Background(), "0", "dir1"); err == nil {
		t.Fatal("expected mkdir 500 error")
	}
	if mkdirHits.Load() != 1 {
		t.Fatalf("non-idempotent mkdir must not retry on 500, got %d calls", mkdirHits.Load())
	}

	// 4. Async share copy failure must report SavedCount=0
	saveRes, err := d.SaveShare(context.Background(), storage.ShareRef{ShareID: "s_big"}, []string{"1", "2"}, "/")
	if err == nil || !copySaved.Load() || saveRes.SavedCount != 0 {
		t.Fatalf("expected async failure SavedCount=0, got res=%+v err=%v", saveRes, err)
	}

	// 5. Offline FileIndexes rejects all-invalid list instead of selecting all
	if _, err := d.webCreateOfflineTask(context.Background(), storage.OfflineCreateRequest{URL: "magnet:?xt=urn:btih:abc", FileIndexes: []int{-1}}); err == nil {
		t.Fatal("expected all-negative FileIndexes to fail")
	}

	// 6. OpenAPI mode webLoginPassword must NOT clobber authMode or OpenAPI token
	persistedMode := ""
	dOA := New(storage.DriverConfig{
		DriverType: "pan123_oauth",
		Host:       srv.URL,
		Username:   "u",
		Password:   "p",
		Token:      "openapi_tok",
		Extra:      map[string]any{"auth_mode": "openapi", "login_api_base": srv.URL, "web_api_base": srv.URL},
		OnTokenPersist: func(acc, _ string, extra map[string]any) error {
			if m, ok := extra["auth_mode"].(string); ok {
				persistedMode = m
			}
			if acc != "" {
				t.Fatalf("openapi mode webLoginPassword must not overwrite main access token: %q", acc)
			}
			return nil
		},
	})
	if _, err := dOA.webLoginPassword(context.Background(), "old_web"); err != nil {
		t.Fatalf("webLoginPassword failed: %v", err)
	}
	if persistedMode != "" || dOA.token != "openapi_tok" || dOA.webAuthToken != "new_web_tok" {
		t.Fatalf("openapi state corrupted: mode=%q tok=%q webTok=%q", persistedMode, dOA.token, dOA.webAuthToken)
	}
	if !strings.Contains(rePan123InlinePassCode.FindString("提取码 Ab12"), "Ab12") {
		t.Fatal("expected space-separated passcode regex match")
	}
}
