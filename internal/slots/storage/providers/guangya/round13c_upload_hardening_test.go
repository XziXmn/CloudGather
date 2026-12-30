//go:build !no_guangya

package guangya

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

func TestRound13CUploadSameHashShortCircuitSensitiveRenameAnd156Cleanup(t *testing.T) {
	content := "hello-same-hash"
	tmpF := filepath.Join(t.TempDir(), "sample.bin")
	if err := os.WriteFile(tmpF, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(tmpF)
	if err != nil {
		t.Fatal(err)
	}
	_, gcidHex, err := storage.CalculateFileHashesContext(context.Background(), f, int64(len(content)))
	_ = f.Close()
	if err != nil || gcidHex == "" {
		t.Fatalf("failed to compute gcid: %v", err)
	}

	var deleteFileHits, uploadTokHits, renameHits, deleteUploadHits atomic.Int32
	var mode atomic.Value
	mode.Store("same_hash")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/userres/v1/file/get_file_list":
			m := mode.Load().(string)
			hashVal := gcidHex
			name := "demo.mkv"
			if m == "sensitive_rename" {
				hashVal = "0000000000000000000000000000000000000000"
				name = "敏感片名.mkv"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0, "msg": "success",
				"data": map[string]any{
					"list": []map[string]any{{
						"fileId": "f_old", "fileName": name, "resType": 1,
						"fileSize": len(content), "gcid": hashVal,
					}},
					"total": 1,
				},
			})
		case "/nd.bizuserres.s/v1/get_res_center_token":
			uploadTokHits.Add(1)
			if mode.Load().(string) == "code156_fail" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code": 156, "msg": "already exists",
					"data": map[string]any{"taskId": "z_156"},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 156, "msg": "already exists",
				"data": map[string]any{"taskId": "ok_156"},
			})
		case "/nd.bizuserres.s/v1/file/get_info_by_task_id":
			if mode.Load().(string) == "code156_fail" {
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 500, "msg": "upstream failed"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"fileId": "f_new"}})
		case "/nd.bizuserres.s/v1/get_task_status":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"status": 2}})
		case "/nd.bizuserres.s/v1/file/delete_file":
			deleteFileHits.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"taskId": "del_tk"}})
		case "/nd.bizuserres.s/v1/file/rename":
			renameHits.Add(1)
			var body struct {
				NewName string `json:"newName"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body.NewName == "敏感片名.mkv" {
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 166, "msg": "sensitive filename"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success"})
		case "/nd.bizuserres.s/v1/file/delete_upload_task":
			deleteUploadHits.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	d := New(storage.DriverConfig{
		DriverType: "guangya", Token: "tok",
		Extra: map[string]any{"auth_mode": "api_full", "api_base": srv.URL, "allow_upload": true},
	})

	// 1. Same GCID overwrite short-circuits with zero delete/upload calls.
	ent, err := d.WriteStream(context.Background(), "/demo.mkv", int64(len(content)), strings.NewReader(content), true)
	if err != nil || ent.FileID != "f_old" {
		t.Fatalf("expected same-hash overwrite short-circuit returning f_old, got ent=%+v err=%v", ent, err)
	}
	if uploadTokHits.Load() != 0 || deleteFileHits.Load() != 0 {
		t.Fatalf("expected zero upload/delete hits, got upload=%d delete=%d", uploadTokHits.Load(), deleteFileHits.Load())
	}

	// 2. Sensitive filename rename (code=166) falls back to SanitizeSensitiveName.
	mode.Store("sensitive_rename")
	d.invalidateCachePrefix("/")
	ent2, err := d.WriteStream(context.Background(), "/敏感片名.mkv", int64(len(content)), strings.NewReader(content), true)
	if err != nil {
		t.Fatalf("expected sensitive rename fallback success, got err=%v", err)
	}
	if ent2.Name == "敏感片名.mkv" || !strings.HasSuffix(ent2.Name, ".mkv") || renameHits.Load() != 2 {
		t.Fatalf("expected sanitized name and 2 rename attempts, got name=%q hits=%d", ent2.Name, renameHits.Load())
	}

	// 3. code=156 waitUploadFileID failure cleans up zombie upload task.
	mode.Store("code156_fail")
	d.invalidateCachePrefix("/")
	if _, err := d.WriteStream(context.Background(), "/fail156.mkv", int64(len(content)), strings.NewReader(content), true); err == nil {
		t.Fatal("expected code=156 wait failure to return error")
	}
	if deleteUploadHits.Load() != 1 {
		t.Fatalf("expected cleanupZombie called on code=156 failure, got hits=%d", deleteUploadHits.Load())
	}
}
