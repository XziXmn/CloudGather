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

	// Test CheckRapidUpload clear error when pure GCID misses without MD5.
	dNoUpload := New(storage.DriverConfig{
		DriverType: "guangya",
		Token:      "tok",
		Extra:      map[string]any{"auth_mode": "api_full", "api_base": srv.URL, "allow_upload": false},
	})
	if res, rerr := dNoUpload.CheckRapidUpload(context.Background(), storage.RapidUploadProbe{
		Name: "gcid.mkv", SizeByte: 100, GCID: "0123456789ABCDEF0123456789ABCDEF01234567", DstDirRel: "/",
	}); rerr == nil || !strings.Contains(rerr.Error(), "MD5") || res.Matched {
		t.Fatalf("expected clear MD5 hint for pure GCID miss, got res=%+v err=%v", res, rerr)
	}
}

func TestGuangyaOmittedCodeSuccessAndErrors(t *testing.T) {
	var mode atomic.Value
	mode.Store("ok_omitted")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch mode.Load().(string) {
		case "ok_omitted":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"msg": "success",
				"data": map[string]any{
					"total": 1,
					"list": []map[string]any{
						{"fileId": "f1", "fileName": "demo.mkv", "resType": 1, "fileSize": 100, "gcid": "0123456789abcdef0123456789abcdef01234567", "thumbnail": "https://img.example.com/t.jpg"},
					},
				},
			})
		case "denied_omitted":
			_ = json.NewEncoder(w).Encode(map[string]any{"msg": "access denied"})
		case "oauth_err":
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "invalid_grant", "error_description": "expired"})
		default:
			_, _ = w.Write([]byte("<html>blocked</html>"))
		}
	}))
	defer srv.Close()

	d := New(storage.DriverConfig{
		DriverType: "guangya",
		Token:      "tok",
		Extra:      map[string]any{"auth_mode": "api_full", "api_base": srv.URL},
	})

	items, err := d.List(context.Background(), "/")
	if err != nil || len(items) != 1 || items[0].Name != "demo.mkv" {
		t.Fatalf("expected omitted-code success list with 1 item, got len=%d err=%v", len(items), err)
	}
	if items[0].Hash != "0123456789abcdef0123456789abcdef01234567" || items[0].ThumbURL != "https://img.example.com/t.jpg" {
		t.Fatalf("expected gcid and thumbnail mapped, got hash=%q thumb=%q", items[0].Hash, items[0].ThumbURL)
	}

	mode.Store("denied_omitted")
	if _, err := d.List(context.Background(), "/"); err == nil || !strings.Contains(err.Error(), "access denied") {
		t.Fatalf("expected denied_omitted error, got %v", err)
	}

	mode.Store("oauth_err")
	if _, err := d.List(context.Background(), "/"); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("expected oauth_err error, got %v", err)
	}

	mode.Store("html")
	if _, err := d.List(context.Background(), "/"); err == nil || !strings.Contains(err.Error(), "非 JSON") {
		t.Fatalf("expected non-JSON error, got %v", err)
	}

	// postPublic (share access token / list) also accepts omitted "code": 0
	var pubMode atomic.Value
	pubMode.Store("ok")
	pubSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if pubMode.Load().(string) == "ok" {
			switch r.URL.Path {
			case "/userres/v1/get_share_access_token":
				_ = json.NewEncoder(w).Encode(map[string]any{"msg": "success", "data": map[string]any{"accessToken": "acc_ok"}})
			default:
				_ = json.NewEncoder(w).Encode(map[string]any{
					"msg":  "success",
					"data": map[string]any{"total": 1, "list": []map[string]any{{"fileId": "sf1", "fileName": "s.mkv", "resType": 1, "fileSize": 42}}},
				})
			}
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"msg": "share expired"})
	}))
	defer pubSrv.Close()
	dp := New(storage.DriverConfig{DriverType: "guangya", Extra: map[string]any{"auth_mode": "api_full", "api_base": pubSrv.URL}})
	ref, _ := dp.ParseShareURL("https://www.guangyapan.com/s/test_share_1", "")
	sr, err := dp.ListShare(context.Background(), ref, storage.ShareListOptions{MaxDepth: 1})
	if err != nil || len(sr.Entries) != 1 || sr.Entries[0].Name != "s.mkv" {
		t.Fatalf("expected ListShare omitted-code success, got entries=%d err=%v", len(sr.Entries), err)
	}
	pubMode.Store("err")
	if _, err := dp.ListShare(context.Background(), ref, storage.ShareListOptions{MaxDepth: 1}); err == nil || !strings.Contains(err.Error(), "share expired") {
		t.Fatalf("expected ListShare error for non-success msg, got %v", err)
	}
}
