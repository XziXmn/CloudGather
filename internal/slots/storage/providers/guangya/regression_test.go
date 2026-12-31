package guangya

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

// --- merged from round13_test.go ---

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

// --- merged from round13b_guangya_test.go ---

func TestRound13BResolveResNonIdempotentAndCache(t *testing.T) {
	if isIdempotentGuangyaEndpoint("/cloudcollection/v1/resolve_res") {
		t.Fatal("/resolve_res must NOT be treated as idempotent")
	}

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/cloudcollection/v1/resolve_res" {
			hits.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0, "msg": "success",
				"data": map[string]any{
					"resType": 1, "url": "magnet:?xt=urn:btih:2222222222222222222222222222222222222222",
					"btResInfo": map[string]any{"fileName": "Demo", "subfiles": []map[string]any{{"fileName": "a.mkv", "fileIndex": 0, "fileSize": 100}}},
				},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	d := New(storage.DriverConfig{
		DriverType: "guangya", Token: "tok",
		Extra: map[string]any{"auth_mode": "api_full", "api_base": srv.URL},
	})
	u := "magnet:?xt=urn:btih:2222222222222222222222222222222222222222"
	if _, err := d.ResolveOffline(context.Background(), u); err != nil {
		t.Fatalf("first ResolveOffline failed: %v", err)
	}
	if _, err := d.ResolveOffline(context.Background(), u); err != nil {
		t.Fatalf("second ResolveOffline failed: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected resolve_res cached once, hits=%d", hits.Load())
	}
}

// --- merged from round13c_upload_hardening_test.go ---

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

// --- merged from round14a_rapid_cleanup_test.go ---

func TestRound14ARapidCleanupAndSanitizeNameLength(t *testing.T) {
	// 1. SanitizeSensitiveName caps UTF-8 byte length <= 255 while preserving extension.
	longName := strings.Repeat("电影标题", 60) + ".mkv"
	safe := SanitizeSensitiveName(longName)
	if len(safe) > 255 || !strings.HasSuffix(safe, ".mkv") {
		t.Fatalf("expected safe name <=255 bytes ending in .mkv, got len=%d name=%q", len(safe), safe)
	}

	// 2. code=156 with empty fileId cleans up zombie upload task.
	var deleteUploadHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/nd.bizuserres.s/v1/get_res_center_token":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 156, "msg": "exists", "data": map[string]any{"taskId": "tk_z"}})
		case "/nd.bizuserres.s/v1/file/get_info_by_task_id":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 500, "msg": "err"})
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
		Extra: map[string]any{"auth_mode": "api_full", "api_base": srv.URL},
	})
	if _, err := d.CheckRapidUpload(context.Background(), storage.RapidUploadProbe{
		Name: "a.mkv", SizeByte: 100, MD5: "0123456789abcdef0123456789abcdef", DstDirRel: "/",
	}); err == nil {
		t.Fatal("expected error when rapid upload returns empty fileId")
	}
	if deleteUploadHits.Load() != 1 {
		t.Fatalf("expected cleanupRapidTask called once, got %d", deleteUploadHits.Load())
	}
}

// --- merged from wave_c_guangya_test.go ---

func TestWaveCGuangyaHardening(t *testing.T) {
	var refreshHits atomic.Int32
	var listPages atomic.Int32
	var resolvedOffline atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/userres/v1/file/get_file_list":
			var body struct {
				Page     int `json:"page"`
				PageSize int `json:"pageSize"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			listPages.Add(1)
			if body.PageSize != 100 {
				t.Errorf("expected pageSize=100, got %d", body.PageSize)
			}
			items := make([]map[string]any, 0, 100)
			start := body.Page * 100
			end := start + 100
			if end > 150 {
				end = 150
			}
			for i := start; i < end; i++ {
				items = append(items, map[string]any{"fileId": fmt.Sprintf("f_%d", i), "fileName": fmt.Sprintf("v_%d.mkv", i), "fileSize": 100, "resType": 1})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"total": 150, "list": items}})
			return
		case "/forbidden":
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"code":403,"msg":"risk control blocked"}`))
			return
		case "/oauth/token":
			refreshHits.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"access_token": "new_tok"}})
			return
		case "/nd.bizuserres.s/v1/get_res_center_token":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 156, "msg": "秒传成功", "data": map[string]any{"taskId": "rt1"}})
			return
		case "/nd.bizuserres.s/v1/get_task_status":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"status": 2, "fileId": ""}})
			return
		case "/nd.bizuserres.s/v1/get_upload_info":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"fileId": ""}})
			return
		case "/cloudcollection/v1/resolve_res":
			resolvedOffline.Store(true)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"resType": 1, "btResInfo": map[string]any{"fileName": "Show", "subfiles": []map[string]any{{"fileIndex": 0, "name": "a.mkv", "size": 1000}}}}})
			return
		case "/cloudcollection/v1/create_task":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"taskId": "off_1"}})
			return
		case "/cloudcollection/v1/list_task":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"total": 1, "list": []map[string]any{{"taskId": "off_1", "fileName": "a.mkv", "status": 1, "progress": 42.7}}}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{}})
	}))
	defer srv.Close()

	d := New(storage.DriverConfig{
		DriverType: "guangya",
		Host:       srv.URL,
		Token:      "tok",
		Extra:      map[string]any{"auth_mode": "api_full", "api_base": srv.URL, "account_base": srv.URL, "refresh_token": "ref_tok"},
	})

	// 1. listByParentFullAPI fetches all 150 items across 2 pages of 100
	items, err := d.listByParentFullAPI(context.Background(), "", "/", "/")
	if err != nil || len(items) != 150 || listPages.Load() != 2 {
		t.Fatalf("expected 150 items over 2 pages, got len=%d pages=%d err=%v", len(items), listPages.Load(), err)
	}

	// 2. Ordinary HTTP 403 must NOT trigger token refresh
	if err := d.postAPI(context.Background(), "/forbidden", map[string]any{}, nil); err == nil {
		t.Fatal("expected 403 error")
	}
	if refreshHits.Load() != 0 {
		t.Fatalf("ordinary 403 must not refresh token, got %d refresh calls", refreshHits.Load())
	}

	// 3. Rapid upload completion with empty fileId must NOT report Matched=true
	shortCtx, shortCancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer shortCancel()
	if _, err := d.CheckRapidUpload(shortCtx, storage.RapidUploadProbe{
		Name: "a.mkv", SizeByte: 100, MD5: "0123456789abcdef0123456789abcdef", DstDirRel: "/",
	}); err == nil {
		t.Fatal("expected error when rapid upload returns empty fileId")
	}

	// 4. Offline CreateOfflineTask with NewName still fills fileIndexes and supports bare 40-char infohash
	if _, err := d.CreateOfflineTask(context.Background(), storage.OfflineCreateRequest{
		URL: "0123456789abcdef0123456789abcdef01234567", NewName: "Custom", DstDirRel: "/",
	}); err != nil {
		t.Fatalf("CreateOfflineTask failed: %v", err)
	}
	if !resolvedOffline.Load() {
		t.Fatal("expected ResolveOffline called when NewName set but FileIndexes empty")
	}

	// 5. Float progress decoded cleanly
	tks, _, err := d.ListOfflineTasks(context.Background(), 1, 10)
	if err != nil || len(tks) != 1 || tks[0].Progress != 42 {
		t.Fatalf("expected float progress 42.7 -> 42, got %+v err=%v", tks, err)
	}

	// 6. idCache TTL expires cleanly
	d.mu.Lock()
	d.idCache["/expired"] = cachedDirID{id: "old", expiresAt: time.Now().Add(-time.Second)}
	d.mu.Unlock()
	if _, ok := d.getCache("/expired"); ok {
		t.Fatal("expected expired idCache entry to miss")
	}
}

// --- merged from wave_g_guangya_test.go ---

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

// --- merged from wave_l1_upload_test.go ---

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

// --- merged from wave_m3_protocol_test.go ---

func TestWaveM3_GuangyaOverwriteSafetyShareOSSAndTTL(t *testing.T) {
	t.Run("overwrite_wait_task_uncertain_keeps_temp_while_explicit_fail_deletes_temp", func(t *testing.T) {
		runCase := func(mode string) bool {
			var tempDeleted atomic.Bool
			var polls atomic.Int32
			apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				switch r.URL.Path {
				case "/userres/v1/file/get_file_list":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"code": 0, "msg": "success",
						"data": map[string]any{
							"total": 1,
							"list": []map[string]any{
								{"fileId": "old_1", "parentId": "0", "fileName": "movie.mkv", "resType": 1, "fileSize": 10},
							},
						},
					})
				case "/nd.bizuserres.s/v1/get_res_center_token":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"code": 156, "msg": "already exists",
						"data": map[string]any{"taskId": "up_task_1"},
					})
				case "/nd.bizuserres.s/v1/file/delete_file":
					ids, _ := body["fileIds"].([]any)
					if len(ids) > 0 && ids[0] == "new_tmp_fid" {
						tempDeleted.Store(true)
						_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{}})
						return
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"taskId": "del_task_1"}})
				case "/nd.bizuserres.s/v1/file/get_info_by_task_id":
					_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"fileId": "new_tmp_fid"}})
				case "/nd.bizuserres.s/v1/get_task_status":
					if mode == "explicit_fail" {
						_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"status": -1}})
						return
					}
					polls.Add(1)
					w.WriteHeader(http.StatusBadGateway)
					_ = json.NewEncoder(w).Encode(map[string]any{"code": 502, "msg": "bad gateway"})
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
			_, err := d.WriteStream(context.Background(), "/movie.mkv", 5, bytes.NewReader([]byte("hello")), true)
			if err == nil {
				t.Fatalf("mode=%s expected overwrite error", mode)
			}
			return tempDeleted.Load()
		}

		if !runCase("explicit_fail") {
			t.Fatal("explicit delete_old task failure (-1) must clean up new temp file")
		}
		if runCase("uncertain_net_err") {
			t.Fatal("uncertain waitTaskDone error (network/502/cancel) must NOT delete new temp file")
		}
	})

	t.Run("share_sanitize_total_paging_and_100page_truncated", func(t *testing.T) {
		var mode atomic.Value
		mode.Store("normal")
		apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			switch r.URL.Path {
			case "/userres/v1/get_share_access_token":
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"accessToken": "acc"}})
			case "/userres/v1/get_share_page_files_list":
				page := int(body["page"].(float64))
				if mode.Load().(string) == "normal" {
					if page == 0 {
						_ = json.NewEncoder(w).Encode(map[string]any{
							"code": 0, "msg": "success",
							"data": map[string]any{
								"total": 3,
								"list": []map[string]any{
									{"fileId": "bad1", "fileName": "..", "resType": 1, "fileSize": 1},
									{"fileId": "ok1", "fileName": "a/b.mkv", "resType": 1, "fileSize": 10},
								},
							},
						})
					} else {
						_ = json.NewEncoder(w).Encode(map[string]any{
							"code": 0, "msg": "success",
							"data": map[string]any{
								"total": 3,
								"list": []map[string]any{
									{"fileId": "ok2", "fileName": "c.mkv", "resType": 1, "fileSize": 12},
								},
							},
						})
					}
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code": 0, "msg": "success",
					"data": map[string]any{
						"total": 50000,
						"list":  []map[string]any{{"fileId": fmt.Sprintf("f_%d", page), "fileName": fmt.Sprintf("f_%d.mkv", page), "resType": 1, "fileSize": 1}},
					},
				})
			case "/userres/v1/share_page_search_files":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code": 0, "msg": "success",
					"data": map[string]any{
						"total": 2,
						"list": []map[string]any{
							{"fileId": "s1", "fileName": "..", "resType": 1, "fileSize": 1},
							{"fileId": "s2", "fileName": `x\y.mkv`, "resType": 1, "fileSize": 5},
						},
					},
				})
			}
		}))
		defer apiSrv.Close()

		d := New(storage.DriverConfig{
			DriverType: "guangya",
			Extra:      map[string]any{"auth_mode": "public_readonly", "api_base": apiSrv.URL},
		})
		res, err := d.ListShare(context.Background(), storage.ShareRef{ShareID: "sh1"}, storage.ShareListOptions{MaxDepth: 1})
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Entries) != 2 || res.Entries[0].Name != "a_b.mkv" || res.Entries[1].Name != "c.mkv" {
			t.Fatalf("unexpected share list entries: %+v", res.Entries)
		}
		sres, _, err := d.SearchShare(context.Background(), storage.ShareRef{ShareID: "sh1"}, "x", 0, 50)
		if err != nil || len(sres) != 1 || sres[0].Name != "x_y.mkv" {
			t.Fatalf("unexpected share search entries: %+v err=%v", sres, err)
		}
		mode.Store("truncated")
		tres, err := d.ListShare(context.Background(), storage.ShareRef{ShareID: "sh1"}, storage.ShareListOptions{MaxDepth: 1, MaxItems: 5000})
		if err != nil || !tres.Truncated || len(tres.Entries) != 100 {
			t.Fatalf("expected truncated=true at 100 pages, got len=%d trunc=%v err=%v", len(tres.Entries), tres.Truncated, err)
		}
	})

	t.Run("oss_path_escape_and_empty_sts_token", func(t *testing.T) {
		var gotEscapedPath string
		var hasSecTok atomic.Bool
		ossSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotEscapedPath = r.URL.EscapedPath()
			if r.Header.Get("X-Oss-Security-Token") != "" {
				hasSecTok.Store(true)
			}
			w.WriteHeader(http.StatusOK)
		}))
		defer ossSrv.Close()

		d := New(storage.DriverConfig{DriverType: "guangya", StreamClient: ossSrv.Client()})
		tok := uploadTokenInfo{
			FullEndPoint:    ossSrv.URL,
			BucketName:      "bkt",
			ObjectPath:      "dir/hello #1 中文.mkv",
			AccessKeyID:     "ak",
			SecretAccessKey: "sk",
			SessionToken:    "",
		}
		if err := d.multipartUploadOSS(context.Background(), tok, nil, 0); err != nil {
			t.Fatalf("multipartUploadOSS 0-byte failed: %v", err)
		}
		if !strings.Contains(gotEscapedPath, "%20") || !strings.Contains(gotEscapedPath, "%23") {
			t.Fatalf("expected object path escaped segment-wise, got %q", gotEscapedPath)
		}
		if hasSecTok.Load() {
			t.Fatal("empty SessionToken must not emit X-Oss-Security-Token header")
		}
	})

	t.Run("http200_nonzero_token_error_triggers_refresh", func(t *testing.T) {
		var refreshed atomic.Bool
		var calls atomic.Int32
		apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v1/auth/token":
				refreshed.Store(true)
				_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "new_tok", "refresh_token": "new_ref", "expires_in": 3600})
			case "/userres/v1/file/get_file_list":
				if calls.Add(1) == 1 {
					_ = json.NewEncoder(w).Encode(map[string]any{"code": 1002, "msg": "token_expired"})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"total": 0, "list": []any{}}})
			}
		}))
		defer apiSrv.Close()

		d := New(storage.DriverConfig{
			DriverType: "guangya",
			Token:      "old_tok",
			Extra:      map[string]any{"auth_mode": "api_full", "api_base": apiSrv.URL, "account_base": apiSrv.URL, "refresh_token": "old_ref"},
		})
		if _, err := d.List(context.Background(), "/"); err != nil {
			t.Fatalf("expected HTTP 200 bizCode token expired to refresh and succeed, got %v", err)
		}
		if !refreshed.Load() || calls.Load() != 2 {
			t.Fatalf("expected refresh=true and calls=2, got refresh=%v calls=%d", refreshed.Load(), calls.Load())
		}
	})

	t.Run("parse_signed_url_ttl_no_inflate_and_zero_expired", func(t *testing.T) {
		expiredURL := "https://cdn.example/f?Expires=" + strconv.FormatInt(time.Now().Add(-time.Minute).Unix(), 10)
		if got := parseSignedURLTTL(expiredURL); got >= 0 {
			t.Fatalf("expected expired URL TTL < 0 to skip caching, got %v", got)
		}
		shortURL := "https://cdn.example/f?Expires=" + strconv.FormatInt(time.Now().Add(45*time.Second).Unix(), 10)
		got := parseSignedURLTTL(shortURL)
		if got <= 0 || got >= 30*time.Second {
			t.Fatalf("expected ~15s TTL without inflating to 1m, got %v", got)
		}
	})
}

// --- merged from wave_o2_test.go ---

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
