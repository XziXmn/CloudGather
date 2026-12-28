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

func TestWaveGGuangyaOverwriteSafetyOfflineHashAndAuthExp(t *testing.T) {
	var failUpload atomic.Bool
	var oldDeleted atomic.Bool
	var renamedTo string
	var capturedCreateURL string
	var uploadedName string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch r.URL.Path {
		case "/userres/v1/file/get_file_list":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0, "msg": "success",
				"data": map[string]any{
					"total": 1,
					"list": []map[string]any{
						{"fileId": "fid_old", "fileName": "movie.mkv", "resType": 1, "fileSize": 100},
					},
				},
			})
		case "/nd.bizuserres.s/v1/get_res_center_token":
			uploadedName, _ = body["name"].(string)
			if failUpload.Load() {
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 500, "msg": "upload denied"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 156, "msg": "文件已存在",
				"data": map[string]any{"taskId": "task_ok"},
			})
		case "/nd.bizuserres.s/v1/file/get_info_by_task_id":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0, "msg": "success",
				"data": map[string]any{"fileId": "fid_new"},
			})
		case "/nd.bizuserres.s/v1/file/delete_file":
			if ids, ok := body["fileIds"].([]any); ok && len(ids) == 1 && ids[0] == "fid_old" {
				oldDeleted.Store(true)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"taskId": "del_1"}})
		case "/nd.bizuserres.s/v1/get_task_status":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"status": 2}})
		case "/nd.bizuserres.s/v1/file/get_task_info", "/nd.bizuserres.s/v1/file/task_info":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"status": 2}})
		case "/nd.bizuserres.s/v1/file/rename":
			renamedTo, _ = body["newName"].(string)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success"})
		case "/cloudcollection/v1/create_task":
			capturedCreateURL, _ = body["url"].(string)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"taskId": "off_1"}})
		case "/v1/auth/token":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "acc_qr", "refresh_token": "ref_qr", "expires_in": 3600,
			})
		case "/v1/auth/verification/verify":
			_ = json.NewEncoder(w).Encode(map[string]any{"verification_token": "vtok"})
		case "/v1/auth/signin":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "acc_sms", "refresh_token": "ref_sms", "expires_in": 7200,
			})
		default:
			// Catch any task polling endpoint with generic success
			if strings.Contains(r.URL.Path, "task") {
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"status": 2}})
				return
			}
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	d := New(storage.DriverConfig{
		DriverType: "guangya",
		Token:      "tok",
		Extra:      map[string]any{"auth_mode": "api_full", "api_base": srv.URL},
	})

	// 1. Failed overwrite must NOT delete the existing old file.
	failUpload.Store(true)
	if _, err := d.WriteStream(context.Background(), "/movie.mkv", 4, bytes.NewReader([]byte("test")), true); err == nil {
		t.Fatal("expected failed upload error")
	}
	if oldDeleted.Load() {
		t.Fatal("existing file MUST NOT be deleted before replacement succeeds")
	}
	if !strings.HasPrefix(uploadedName, ".cirro_tmp_") {
		t.Fatalf("expected temp upload name when overwriting, got %q", uploadedName)
	}

	// 2. Successful overwrite uploads under temp name, deletes old by fileID, then renames new to target name.
	failUpload.Store(false)
	ent, err := d.WriteStream(context.Background(), "/movie.mkv", 4, bytes.NewReader([]byte("test")), true)
	if err != nil {
		t.Fatalf("overwrite failed: %v", err)
	}
	if ent.FileID != "fid_new" || !oldDeleted.Load() || renamedTo != "movie.mkv" {
		t.Fatalf("unexpected overwrite finalize: ent=%+v oldDeleted=%v renamedTo=%q", ent, oldDeleted.Load(), renamedTo)
	}

	// 3. 40-char hex InfoHash normalized to magnet:?xt=urn:btih:... BEFORE building request body.
	rawHash := "ABCDEF0123456789ABCDEF0123456789ABCDEF01"
	if _, err := d.CreateOfflineTask(context.Background(), storage.OfflineCreateRequest{
		URL:       rawHash,
		DstDirRel: "/",
		NewName:   "TestShow",
	}); err != nil {
		t.Fatalf("CreateOfflineTask failed: %v", err)
	}
	wantMagnet := "magnet:?xt=urn:btih:" + strings.ToLower(rawHash)
	if capturedCreateURL != wantMagnet {
		t.Fatalf("expected normalized magnet in body, got %q want %q", capturedCreateURL, wantMagnet)
	}

	// 4. PollQRLogin and VerifySMSLogin persist token_expires_at.
	ap := &authProvider{}
	qrRes, err := ap.PollQRLogin(context.Background(), map[string]string{
		"device_code":  "dc1",
		"account_base": srv.URL,
		"client_id":    "cid",
		"device_id":    "did",
	})
	if err != nil || qrRes.Extra["token_expires_at"] == "" || qrRes.Extra["token_expires_at"] == nil {
		t.Fatalf("expected token_expires_at from PollQRLogin, got res=%+v err=%v", qrRes, err)
	}
	smsRes, err := ap.VerifySMSLogin(context.Background(), "13800138000", "123456", map[string]string{
		"verification_id": "vid1",
		"account_base":    srv.URL,
		"client_id":       "cid",
		"device_id":       "did",
	})
	if err != nil || smsRes.Extra["token_expires_at"] == "" || smsRes.Extra["token_expires_at"] == nil {
		t.Fatalf("expected token_expires_at from VerifySMSLogin, got res=%+v err=%v", smsRes, err)
	}
}
