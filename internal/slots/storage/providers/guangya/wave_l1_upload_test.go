//go:build !no_guangya

package guangya

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

func TestWaveL1GuangyaUploadEmptyTaskIDDeleteCleanupRenameRetryAndLongName(t *testing.T) {
	t.Run("oss_empty_taskid_returns_error", func(t *testing.T) {
		ossSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		defer ossSrv.Close()

		apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/userres/v1/file/get_file_list":
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"total": 0, "list": []any{}}})
			case "/nd.bizuserres.s/v1/get_res_center_token":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code": 0, "msg": "success",
					"data": map[string]any{
						"taskId":          "",
						"objectPath":      "obj/a.mkv",
						"bucketName":      "bkt",
						"fullEndPoint":    ossSrv.URL,
						"accessKeyID":     "ak",
						"secretAccessKey": "sk",
						"sessionToken":    "st",
					},
				})
			default:
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{}})
			}
		}))
		defer apiSrv.Close()

		d := New(storage.DriverConfig{
			DriverType: "guangya",
			Token:      "tok",
			Extra:      map[string]any{"auth_mode": "api_full", "api_base": apiSrv.URL, "allow_upload": true},
		})
		if _, err := d.WriteStream(context.Background(), "/empty_task.mkv", 0, bytes.NewReader(nil), true); err == nil {
			t.Fatal("expected error when OSS upload returns empty taskId / empty fileId")
		}
	})

	t.Run("delete_old_fail_cleans_up_temp_file", func(t *testing.T) {
		var tempDeleted atomic.Bool
		apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			switch r.URL.Path {
			case "/userres/v1/file/get_file_list":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code": 0, "msg": "success",
					"data": map[string]any{"total": 1, "list": []map[string]any{{"fileId": "fid_old", "fileName": "movie.mkv", "resType": 1, "fileSize": 10}}},
				})
			case "/nd.bizuserres.s/v1/get_res_center_token":
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 156, "msg": "文件已存在", "data": map[string]any{"taskId": "task_1"}})
			case "/nd.bizuserres.s/v1/file/get_info_by_task_id":
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"fileId": "fid_tmp_new"}})
			case "/nd.bizuserres.s/v1/file/delete_file":
				if ids, ok := body["fileIds"].([]any); ok && len(ids) == 1 {
					if ids[0] == "fid_old" {
						_ = json.NewEncoder(w).Encode(map[string]any{"code": 500, "msg": "delete old denied"})
						return
					}
					if ids[0] == "fid_tmp_new" {
						tempDeleted.Store(true)
						_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success"})
						return
					}
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success"})
			default:
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{}})
			}
		}))
		defer apiSrv.Close()

		d := New(storage.DriverConfig{
			DriverType: "guangya",
			Token:      "tok",
			Extra:      map[string]any{"auth_mode": "api_full", "api_base": apiSrv.URL},
		})
		if _, err := d.WriteStream(context.Background(), "/movie.mkv", 4, bytes.NewReader([]byte("test")), true); err == nil {
			t.Fatal("expected error when deleting old file fails")
		}
		if !tempDeleted.Load() {
			t.Fatal("expected best-effort cleanup of temp file fid_tmp_new when deleting old file fails")
		}
	})

	t.Run("rename_retry_and_cache_invalidation_plus_long_filename", func(t *testing.T) {
		var renameCalls atomic.Int32
		var uploadedName string
		longName := strings.Repeat("a", 240) + ".mkv"

		apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			switch r.URL.Path {
			case "/userres/v1/file/get_file_list":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code": 0, "msg": "success",
					"data": map[string]any{"total": 1, "list": []map[string]any{{"fileId": "fid_old", "fileName": longName, "resType": 1, "fileSize": 10}}},
				})
			case "/nd.bizuserres.s/v1/get_res_center_token":
				uploadedName, _ = body["name"].(string)
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 156, "msg": "文件已存在", "data": map[string]any{"taskId": "task_1"}})
			case "/nd.bizuserres.s/v1/file/get_info_by_task_id":
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"fileId": "fid_new"}})
			case "/nd.bizuserres.s/v1/file/delete_file":
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"taskId": "del_1"}})
			case "/nd.bizuserres.s/v1/file/rename":
				if renameCalls.Add(1) == 1 {
					_ = json.NewEncoder(w).Encode(map[string]any{"code": 500, "msg": "transient rename fail"})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success"})
			default:
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"status": 2}})
			}
		}))
		defer apiSrv.Close()

		d := New(storage.DriverConfig{
			DriverType: "guangya",
			Token:      "tok",
			Extra:      map[string]any{"auth_mode": "api_full", "api_base": apiSrv.URL},
		})
		d.setCache("/dir", "dir_id_stale")
		ent, err := d.WriteStream(context.Background(), "/dir/"+longName, 4, bytes.NewReader([]byte("test")), true)
		if err != nil {
			t.Fatalf("expected rename retry to succeed, got: %v", err)
		}
		if ent.FileID != "fid_new" {
			t.Fatalf("unexpected fileId: %+v", ent)
		}
		if renameCalls.Load() != 2 {
			t.Fatalf("expected 2 rename attempts, got %d", renameCalls.Load())
		}
		if len(uploadedName) > 32 || !strings.HasPrefix(uploadedName, ".cirro_tmp_") {
			t.Fatalf("expected fixed short temp name <= 32 bytes, got %q (len=%d)", uploadedName, len(uploadedName))
		}
		if _, ok := d.getCache("/dir"); ok {
			t.Fatal("expected parent directory cache invalidated after overwrite")
		}
	})

	t.Run("new_file_upload_invalidates_parent_cache", func(t *testing.T) {
		apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/userres/v1/file/get_file_list":
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"total": 0, "list": []any{}}})
			case "/nd.bizuserres.s/v1/get_res_center_token":
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 156, "msg": "文件已存在", "data": map[string]any{"taskId": "task_1"}})
			case "/nd.bizuserres.s/v1/file/get_info_by_task_id":
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"fileId": "fid_created"}})
			default:
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{}})
			}
		}))
		defer apiSrv.Close()

		d := New(storage.DriverConfig{
			DriverType: "guangya",
			Token:      "tok",
			Extra:      map[string]any{"auth_mode": "api_full", "api_base": apiSrv.URL},
		})
		d.setCache("/newdir", "dir_1")
		if _, err := d.WriteStream(context.Background(), "/newdir/fresh.mkv", 4, bytes.NewReader([]byte("test")), false); err != nil {
			t.Fatalf("new file upload failed: %v", err)
		}
		if _, ok := d.getCache("/newdir"); ok {
			t.Fatal("expected parent directory cache invalidated on normal new file upload")
		}
	})
}
