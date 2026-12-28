//go:build !no_guangya

package guangya

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

func TestGuangyaRound13Fixes(t *testing.T) {
	// 1. New restores token_expires_at.
	expTime := time.Now().UTC().Add(3 * time.Hour).Truncate(time.Second)
	dExp := New(storage.DriverConfig{
		DriverType: "guangya",
		Token:      "tok",
		Extra:      map[string]any{"auth_mode": "api_full", "token_expires_at": expTime.Format(time.RFC3339)},
	})
	if dExp.tokenExp.IsZero() || !dExp.tokenExp.Equal(expTime) {
		t.Fatalf("token_expires_at not restored: got=%v want=%v", dExp.tokenExp, expTime)
	}

	var createTaskHits atomic.Int32
	var deleteTaskBatches atomic.Int32
	var deleteUploadHits atomic.Int32
	var htmlOnce atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/userres/v1/file/get_file_list":
			if htmlOnce.CompareAndSwap(true, false) {
				_, _ = w.Write([]byte("<html>gateway block</html>"))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"total": 0, "list": []any{}}})
		case "/cloudcollection/v1/create_task":
			if createTaskHits.Add(1) == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"taskId": "t1"}})
		case "/cloudcollection/v1/resolve_res":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0, "msg": "success",
				"data": map[string]any{
					"resType": 1, "url": "magnet:?xt=urn:btih:abc",
					"btResInfo": map[string]any{"fileName": "AutoResolvedShow", "subfiles": []map[string]any{{"fileName": "ep1.mkv", "fileIndex": 0, "fileSize": 100}}},
				},
			})
		case "/cloudcollection/v2/delete_task":
			deleteTaskBatches.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success"})
		case "/nd.bizuserres.s/v1/get_res_center_token":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0, "msg": "success",
				"data": map[string]any{"taskId": "zombie_1", "endpoint": "invalid://"},
			})
		case "/nd.bizuserres.s/v1/check_can_flash_upload":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"canFlashUpload": false}})
		case "/nd.bizuserres.s/v1/file/delete_upload_task":
			deleteUploadHits.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	d := New(storage.DriverConfig{
		DriverType: "guangya",
		Token:      "tok",
		Extra:      map[string]any{"auth_mode": "api_full", "api_base": srv.URL, "allow_upload": true},
	})

	// 2. Non-JSON 200 response must error instead of silent success.
	htmlOnce.Store(true)
	if _, err := d.List(context.Background(), "/"); err == nil || !strings.Contains(err.Error(), "非 JSON") {
		t.Fatalf("expected non-JSON error, got %v", err)
	}

	// 3. Non-idempotent write endpoint must NOT retry on HTTP 503.
	if _, err := d.CreateOfflineTask(context.Background(), storage.OfflineCreateRequest{URL: "http://example.com/a.mkv", DstDirRel: "/"}); err == nil {
		t.Fatal("expected 503 error on create_task")
	}
	if createTaskHits.Load() != 1 {
		t.Fatalf("expected create_task NOT retried on 503, hits=%d", createTaskHits.Load())
	}

	// 4. CreateOfflineTask returns resolved newName.
	tk, err := d.CreateOfflineTask(context.Background(), storage.OfflineCreateRequest{URL: "magnet:?xt=urn:btih:abc", DstDirRel: "/"})
	if err != nil || tk.Name != "AutoResolvedShow" {
		t.Fatalf("expected resolved Name=AutoResolvedShow, got tk=%+v err=%v", tk, err)
	}

	// 5. DeleteOfflineTask batches >50 IDs.
	tids := make([]string, 120)
	for i := range tids {
		tids[i] = fmt.Sprintf("tid_%d", i)
	}
	if err := d.DeleteOfflineTask(context.Background(), tids, false); err != nil || deleteTaskBatches.Load() != 3 {
		t.Fatalf("expected 3 delete batches for 120 IDs, got %d err=%v", deleteTaskBatches.Load(), err)
	}

	// 6. Upload failure cleans up zombie upload task and reuses *os.File directly.
	tmpF := filepath.Join(t.TempDir(), "local.bin")
	if err := os.WriteFile(tmpF, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(tmpF)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := d.WriteStream(context.Background(), "/z.bin", 5, f, true); err == nil {
		t.Fatal("expected multipart upload failure")
	}
	if deleteUploadHits.Load() != 1 {
		t.Fatalf("expected zombie upload task deleted once, got %d", deleteUploadHits.Load())
	}
}
