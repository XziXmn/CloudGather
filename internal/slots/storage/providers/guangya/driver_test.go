//go:build !no_guangya

package guangya

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

func TestGuangyaFullAndReadOnlyCompatibility(t *testing.T) {
	var persistedTok, persistedRef string
	var listCalls atomic.Int32
	var restoreBatches atomic.Int32
	var refreshCalls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch r.URL.Path {
		// Legacy openapi_readonly endpoints
		case "/openapi/v1/file/get_file_list":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"items": []map[string]any{{"file_id": "ro1", "name": "demo.mkv", "size": 100, "is_dir": false}},
				},
			})
		// Token refresh
		case "/v1/auth/token":
			refreshCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  "new_gy_tok",
				"refresh_token": "new_gy_ref",
				"expires_in":    7200,
			})
		// Full API file ops
		case "/userres/v1/file/get_file_list":
			if listCalls.Add(1) == 1 {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			pid, _ := body["parentId"].(string)
			if pid == "" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code": 0, "msg": "success",
					"data": map[string]any{
						"total": 2,
						"list": []map[string]any{
							{"fileId": "d_nas", "fileName": "nas", "resType": 2, "utime": 1700000000},
							{"fileId": "f1", "fileName": "Movie.mkv", "resType": 1, "fileSize": 4096, "utime": 1700000000},
						},
					},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"total": 0, "list": []any{}}})
		case "/nd.bizuserres.s/v1/file/create_dir":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"fileId": "d_new"}})
		case "/nd.bizuserres.s/v1/file/rename":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success"})
		case "/nd.bizuserres.s/v1/file/move_file", "/nd.bizuserres.s/v1/file/delete_file":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"taskId": "tk1"}})
		case "/nd.bizuserres.s/v1/get_task_status":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"status": 2}})
		case "/nd.bizuserres.s/v1/get_res_download_url":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"signedURL": "https://cdn.guangya.example/m.mkv"}})
		case "/assets/v1/get_assets":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"totalSpaceSize": 10000, "usedSpaceSize": 2500}})
		// Share endpoints
		case "/userres/v1/get_share_access_token":
			sid, _ := body["shareId"].(string)
			if sid == "self" {
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 204, "msg": "cannot restore own share"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"accessToken": "sh_tok_" + sid}})
		case "/userres/v1/get_share_page_files_list":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0, "msg": "success",
				"data": map[string]any{
					"total": 1,
					"list":  []map[string]any{{"fileId": "sf1", "fileName": "EP01.mkv", "resType": 1, "fileSize": 1024}},
				},
			})
		case "/userres/v1/share_page_search_files":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0, "msg": "success",
				"data": map[string]any{
					"total": 1,
					"list":  []map[string]any{{"fileId": "sf2", "fileName": "EP02.mkv", "resType": 1, "fileSize": 2048}},
				},
			})
		case "/userres/v1/restore_share":
			if tok, _ := body["accessToken"].(string); tok == "sh_tok_sensitive" {
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 166, "msg": "sensitive filename"})
				return
			}
			restoreBatches.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"taskId": "tk_save"}})
		// Offline endpoints
		case "/cloudcollection/v1/resolve_res":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0, "msg": "success",
				"data": map[string]any{
					"resType": 2,
					"url":     "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567",
					"btResInfo": map[string]any{
						"fileName": "DemoPack",
						"subfiles": []map[string]any{{"fileName": "ep1.mkv", "fileIndex": 0, "fileSize": 999}},
					},
				},
			})
		case "/cloudcollection/v1/create_task":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"taskId": "off_1"}})
		case "/cloudcollection/v1/list_task":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0, "msg": "success",
				"data": map[string]any{
					"total": 1,
					"list":  []map[string]any{{"taskId": "off_1", "fileName": "DemoPack", "status": 2, "progress": 100, "fileId": "lf1"}},
				},
			})
		case "/cloudcollection/v2/delete_task":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success"})
		// Rapid upload probe
		case "/nd.bizuserres.s/v1/get_res_center_token":
			resMap, _ := body["res"].(map[string]any)
			if md5, _ := resMap["md5"].(string); md5 == "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" {
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 156, "msg": "instant", "data": map[string]any{"taskId": "rt_hit"}})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"taskId": "rt_miss"}})
		case "/nd.bizuserres.s/v1/check_can_flash_upload":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"canFlashUpload": false}})
		case "/nd.bizuserres.s/v1/file/get_info_by_task_id":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"fileId": "rapid_f1"}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// 1. Legacy openapi_readonly keeps read-only behavior
	ro := New(storage.DriverConfig{Host: srv.URL, Token: "t"})
	if ro.Capabilities().CanWrite || ro.Capabilities().Mode != modeReadOnly {
		t.Fatalf("expected readonly caps, got %+v", ro.Capabilities())
	}
	if items, err := ro.List(context.Background(), "/"); err != nil || len(items) != 1 {
		t.Fatalf("readonly List failed: %+v err=%v", items, err)
	}
	if err := ro.Mkdir(context.Background(), "/x"); err == nil {
		t.Fatalf("readonly Mkdir must fail")
	}

	// 2. api_full auto-refreshes 401 and calls OnTokenPersist
	full := New(storage.DriverConfig{
		DriverType: "guangya",
		Host:       srv.URL,
		Token:      "old_tok",
		Extra: map[string]any{
			"auth_mode":     modeFull,
			"api_base":      srv.URL,
			"account_base":  srv.URL,
			"refresh_token": "old_ref",
		},
		OnTokenPersist: func(acc, ref string, _ map[string]any) error {
			persistedTok, persistedRef = acc, ref
			return nil
		},
	})
	if !full.Capabilities().CanWrite || !full.Capabilities().CanShare || !full.Capabilities().CanOffline {
		t.Fatalf("expected full caps, got %+v", full.Capabilities())
	}
	entries, err := full.List(context.Background(), "/")
	if err != nil || len(entries) != 2 || refreshCalls.Load() != 1 || persistedTok != "new_gy_tok" || persistedRef != "new_gy_ref" {
		t.Fatalf("api_full List/refresh failed: entries=%d refresh=%d pTok=%q err=%v", len(entries), refreshCalls.Load(), persistedTok, err)
	}
	if err := full.Mkdir(context.Background(), "/newdir"); err != nil {
		t.Fatal(err)
	}
	if err := full.Rename(context.Background(), "/Movie.mkv", "Movie2.mkv"); err != nil {
		t.Fatal(err)
	}
	if err := full.Move(context.Background(), "/Movie.mkv", "/nas"); err != nil {
		t.Fatal(err)
	}
	if err := full.Remove(context.Background(), []string{"/Movie.mkv"}); err != nil {
		t.Fatal(err)
	}
	if _, err := full.WriteStream(context.Background(), "/a.mkv", 10, strings.NewReader("x"), false); err == nil {
		t.Fatalf("WriteStream must refuse real upload to protect monthly quota")
	}
	if q, err := full.GetQuota(context.Background()); err != nil || q.TotalBytes != 10000 || q.FreeBytes != 7500 {
		t.Fatalf("GetQuota mismatch: %+v err=%v", q, err)
	}

	// 3. Share parsing, list, search, >100 batching, code=204 & code=166
	ref, err := full.ParseShareURL("https://www.guangyapan.com/s/abc123?code=8888", "")
	if err != nil || ref.ShareID != "abc123" || ref.PassCode != "8888" {
		t.Fatalf("ParseShareURL failed: %+v err=%v", ref, err)
	}
	if sl, err := full.ListShare(context.Background(), ref, storage.ShareListOptions{}); err != nil || len(sl.Entries) != 1 {
		t.Fatalf("ListShare failed: %+v err=%v", sl, err)
	}
	if sr, _, err := full.SearchShare(context.Background(), ref, "EP", 0, 20); err != nil || len(sr) != 1 {
		t.Fatalf("SearchShare failed: %+v err=%v", sr, err)
	}
	ids125 := make([]string, 125)
	for i := range ids125 {
		ids125[i] = fmt.Sprintf("fid_%d", i)
	}
	saved, err := full.SaveShare(context.Background(), ref, ids125, "/nas")
	if err != nil || saved.SavedCount != 125 || restoreBatches.Load() != 2 {
		t.Fatalf("expected 125 ids saved in 2 batches, got saved=%+v batches=%d err=%v", saved, restoreBatches.Load(), err)
	}
	if _, err := full.SaveShare(context.Background(), storage.ShareRef{ShareID: "self"}, []string{"f1"}, "/"); !errors.Is(err, storage.ErrSelfShare) {
		t.Fatalf("expected ErrSelfShare for code=204, got %v", err)
	}
	if _, err := full.SaveShare(context.Background(), storage.ShareRef{ShareID: "sensitive"}, []string{"f1"}, "/"); !errors.Is(err, storage.ErrSensitiveFilename) {
		t.Fatalf("expected ErrSensitiveFilename for code=166, got %v", err)
	}

	// 4. Offline resolve / create / get / delete
	resv, err := full.ResolveOffline(context.Background(), "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567")
	if err != nil || len(resv.Files) != 1 || resv.Title != "DemoPack" {
		t.Fatalf("ResolveOffline failed: %+v err=%v", resv, err)
	}
	if _, err := full.CreateOfflineTask(context.Background(), storage.OfflineCreateRequest{URL: resv.ResolvedURL, DstDirRel: "/nas", NewName: "DemoPack"}); err != nil {
		t.Fatal(err)
	}
	if tk, err := full.GetOfflineTask(context.Background(), "off_1"); err != nil || tk.Status != "completed" || tk.Progress != 100 {
		t.Fatalf("GetOfflineTask failed: %+v err=%v", tk, err)
	}
	if err := full.DeleteOfflineTask(context.Background(), []string{"off_1"}, false); err != nil {
		t.Fatal(err)
	}

	// 5. Rapid upload probe: hit returns Matched=true, miss returns Matched=false without real upload
	hit, err := full.CheckRapidUpload(context.Background(), storage.RapidUploadProbe{Name: "a.mkv", SizeByte: 1000, MD5: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", DstDirRel: "/nas"})
	if err != nil || !hit.Matched || hit.FileID != "rapid_f1" {
		t.Fatalf("expected rapid hit, got %+v err=%v", hit, err)
	}
	miss, err := full.CheckRapidUpload(context.Background(), storage.RapidUploadProbe{Name: "b.mkv", SizeByte: 1000, MD5: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", GCID: "0123456789abcdef0123456789abcdef01234567", DstDirRel: "/nas"})
	if err != nil || miss.Matched {
		t.Fatalf("expected rapid miss with zero upload, got %+v err=%v", miss, err)
	}
	if sn := SanitizeSensitiveName("敏感片名.mkv"); sn == "敏感片名.mkv" || !strings.HasSuffix(sn, ".mkv") {
		t.Fatalf("SanitizeSensitiveName unexpected: %q", sn)
	}
}

func TestGuangyaSMSQRAndOSSUpload(t *testing.T) {
	var qrPolls atomic.Int32
	var ossPutCalls atomic.Int32
	var ossCompleteCalls atomic.Int32
	var srvURL string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/shield/captcha/init":
			_ = json.NewEncoder(w).Encode(map[string]any{"captcha_token": "cap_ok"})
		case "/v1/auth/verification":
			_ = json.NewEncoder(w).Encode(map[string]any{"verification_id": "ver_1"})
		case "/v1/auth/verification/verify":
			_ = json.NewEncoder(w).Encode(map[string]any{"verification_token": "vtok_1"})
		case "/v1/auth/signin":
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "sms_acc", "refresh_token": "sms_ref"})
		case "/v1/auth/device/code":
			_ = json.NewEncoder(w).Encode(map[string]any{"device_code": "dev_1", "verification_uri_complete": srvURL + "/scan", "expires_in": 180})
		case "/v1/auth/token":
			if qrPolls.Add(1) == 1 {
				_ = json.NewEncoder(w).Encode(map[string]any{"error": "authorization_pending"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "qr_acc", "refresh_token": "qr_ref"})
		case "/nd.bizassets.s/v1/get_assets":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"totalSpaceSize": 20000, "usedSpaceSize": 4000}})
		case "/userres/v1/file/get_file_list":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"total": 0, "list": []any{}}})
		case "/nd.bizuserres.s/v1/get_res_center_token":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			name, _ := body["name"].(string)
			if name == "rapid.mkv" {
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 156, "msg": "秒传成功", "data": map[string]any{"taskId": "tk_hit"}})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0, "msg": "success",
				"data": map[string]any{
					"taskId":       "tk_up",
					"objectPath":   "obj/miss.mkv",
					"bucketName":   "gy-bkt",
					"fullEndPoint": srvURL + "/oss",
					"creds": map[string]any{
						"accessKeyID":     "ak",
						"secretAccessKey": "sk",
						"sessionToken":    "st",
					},
				},
			})
		case "/nd.bizuserres.s/v1/check_can_flash_upload":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"canFlashUpload": false}})
		case "/nd.bizuserres.s/v1/file/get_info_by_task_id":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"fileId": "gy_file_99"}})
		case "/oss/obj/miss.mkv":
			switch r.Method {
			case http.MethodPost:
				if r.URL.Query().Has("uploads") {
					_, _ = fmt.Fprint(w, `<InitiateMultipartUploadResult><UploadId>oss_up_1</UploadId></InitiateMultipartUploadResult>`)
					return
				}
				ossCompleteCalls.Add(1)
				_, _ = fmt.Fprint(w, `<CompleteMultipartUploadResult><ETag>"final"</ETag></CompleteMultipartUploadResult>`)
			case http.MethodPut:
				ossPutCalls.Add(1)
				w.Header().Set("ETag", `"part1"`)
				w.WriteHeader(http.StatusOK)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	// 1. SMS 2-step & Device QR login
	ap, ok := storage.GetAuthProvider("guangya")
	if !ok {
		t.Fatalf("guangya auth provider not registered")
	}
	smsSent, err := ap.SendSMSCode(context.Background(), "13800138000", map[string]string{"account_base": srv.URL})
	if err != nil || smsSent.VerificationID != "ver_1" {
		t.Fatalf("SendSMSCode failed: %+v err=%v", smsSent, err)
	}
	smsRes, err := ap.VerifySMSLogin(context.Background(), "13800138000", "123456", map[string]string{
		"account_base":    srv.URL,
		"verification_id": smsSent.VerificationID,
		"captcha_token":   smsSent.CaptchaToken,
		"device_id":       smsSent.DeviceID,
	})
	if err != nil || smsRes.Token != "sms_acc" || smsRes.RefreshToken != "sms_ref" {
		t.Fatalf("VerifySMSLogin failed: %+v err=%v", smsRes, err)
	}
	qrStart, err := ap.StartQRLogin(context.Background(), map[string]string{"account_base": srv.URL})
	if err != nil || !strings.Contains(qrStart.QRContent, "/scan") {
		t.Fatalf("StartQRLogin failed: %+v err=%v", qrStart, err)
	}
	p1, err := ap.PollQRLogin(context.Background(), qrStart.SessionData)
	if err != nil || p1.Status != "pending" {
		t.Fatalf("expected pending, got %+v err=%v", p1, err)
	}
	p2, err := ap.PollQRLogin(context.Background(), qrStart.SessionData)
	if err != nil || p2.Status != "authorized" || p2.Token != "qr_acc" {
		t.Fatalf("expected authorized, got %+v err=%v", p2, err)
	}

	// 2. Quota new OpenList path + rapid hit zero upload + explicit allow_upload=false guard + default allow_upload=true OSS multipart
	dGuard := New(storage.DriverConfig{
		DriverType: "guangya",
		Host:       srv.URL,
		Token:      "tok",
		Extra:      map[string]any{"auth_mode": "api_full", "api_base": srv.URL, "account_base": srv.URL, "allow_upload": false},
	})
	q, err := dGuard.GetQuota(context.Background())
	if err != nil || q.TotalBytes != 20000 || q.FreeBytes != 16000 {
		t.Fatalf("GetQuota failed: %+v err=%v", q, err)
	}
	hit, err := dGuard.WriteStream(context.Background(), "/rapid.mkv", 5, strings.NewReader("hello"), true)
	if err != nil || hit.FileID != "gy_file_99" || ossPutCalls.Load() != 0 {
		t.Fatalf("rapid hit failed: %+v oss=%d err=%v", hit, ossPutCalls.Load(), err)
	}
	if _, err := dGuard.WriteStream(context.Background(), "/miss.mkv", 5, strings.NewReader("hello"), true); err == nil {
		t.Fatalf("expected explicit allow_upload=false to reject real OSS upload")
	}

	dDefault := New(storage.DriverConfig{
		DriverType: "guangya",
		Host:       srv.URL,
		Token:      "tok",
		Extra:      map[string]any{"auth_mode": "api_full", "api_base": srv.URL, "account_base": srv.URL},
	})
	up, err := dDefault.WriteStream(context.Background(), "/miss.mkv", 5, strings.NewReader("hello"), true)
	if err != nil || up.FileID != "gy_file_99" || ossPutCalls.Load() != 1 || ossCompleteCalls.Load() != 1 {
		t.Fatalf("default allow_upload=true OSS multipart upload failed: entry=%+v put=%d comp=%d err=%v", up, ossPutCalls.Load(), ossCompleteCalls.Load(), err)
	}
}

func TestGuangyaRound3UploadAndRapidCleanup(t *testing.T) {
	// 64 GiB must keep <= 10,000 parts (aligned to 1 MiB)
	const gib64 int64 = 64 * 1024 * 1024 * 1024
	ps := calcGuangyaPartSize(gib64)
	if (gib64+ps-1)/ps > 10000 || ps%(1024*1024) != 0 {
		t.Fatalf("calcGuangyaPartSize(64GiB)=%d exceeds 10000 parts or misaligned", ps)
	}

	var deletedTask atomic.Bool
	var zeroPut atomic.Bool
	var pollCount atomic.Int32
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/userres/v1/file/get_file_list":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"list": []any{}, "hasMore": false}})
		case "/nd.bizuserres.s/v1/get_res_center_token":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0, "msg": "success",
				"data": map[string]any{
					"taskId":       "tk_z",
					"gcid":         "DA39A3EE5E6B4B0D3255BFEF95601890AFD80709",
					"objectPath":   "/obj/zero.txt",
					"bucketName":   "gy-bkt",
					"fullEndPoint": srvURL + "/oss",
					"creds":        map[string]any{"accessKeyID": "ak", "secretAccessKey": "sk", "sessionToken": "st"},
				},
			})
		case "/nd.bizuserres.s/v1/check_can_flash_upload":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"canFlashUpload": false}})
		case "/nd.bizuserres.s/v1/file/delete_upload_task":
			deletedTask.Store(true)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success"})
		case "/nd.bizuserres.s/v1/file/get_info_by_task_id":
			if pollCount.Add(1) == 1 {
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 145, "msg": "processing"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"fileId": "f_poll_ok"}})
		case "/oss/obj/zero.txt":
			if r.Method == http.MethodPut && r.URL.RawQuery == "" {
				zeroPut.Store(true)
				w.WriteHeader(http.StatusOK)
				return
			}
			w.WriteHeader(http.StatusBadRequest)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	d := New(storage.DriverConfig{
		DriverType: "guangya",
		Host:       srv.URL,
		Token:      "tok",
		Extra:      map[string]any{"auth_mode": "api_full", "api_base": srv.URL, "allow_upload": true},
	})
	miss, err := d.CheckRapidUpload(context.Background(), storage.RapidUploadProbe{Name: "m.mkv", SizeByte: 100, MD5: "11111111111111111111111111111111", DstDirRel: "/"})
	if err != nil || miss.Matched || !deletedTask.Load() {
		t.Fatalf("expected rapid miss to cleanup zombie taskId, got %+v deleted=%v err=%v", miss, deletedTask.Load(), err)
	}
	zEnt, err := d.WriteStream(context.Background(), "/zero.txt", 0, strings.NewReader(""), true)
	if err != nil || !zeroPut.Load() || zEnt.FileID != "f_poll_ok" {
		t.Fatalf("expected 0-byte single PUT + code=145 poll success, got ent=%+v zeroPut=%v err=%v", zEnt, zeroPut.Load(), err)
	}
}

func TestGuangyaRound4Alignment(t *testing.T) {
	// 1. Offline status mapping (0=pending, 1/3/4=running, 2=completed, 5=failed)
	wantStatuses := map[int]string{0: "pending", 1: "running", 2: "completed", 3: "running", 4: "running", 5: "failed"}
	for code, want := range wantStatuses {
		if got := mapOfflineStatus(code); got != want {
			t.Fatalf("mapOfflineStatus(%d)=%q want %q", code, got, want)
		}
	}

	// 2. Phone normalization for +86 with hyphens and 0086 prefix
	if got := normalizePhoneE164("+86-138-0013-8000"); got != "+86 13800138000" {
		t.Fatalf("unexpected +86 hyphen norm: %q", got)
	}
	if got := normalizePhoneE164("008613800138000"); got != "+86 13800138000" {
		t.Fatalf("unexpected 0086 norm: %q", got)
	}

	var listPageSeen int
	var hasStatus5 atomic.Bool
	var sawDeleteFile atomic.Bool
	var deleteTaskHasLegacyField atomic.Bool
	var sawDownloadFID string
	var captchaInits atomic.Int32
	var verifyCalls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch r.URL.Path {
		case "/cloudcollection/v1/list_task":
			if pg, ok := body["page"].(float64); ok {
				listPageSeen = int(pg)
			}
			if arr, ok := body["status"].([]any); ok {
				for _, v := range arr {
					if int(v.(float64)) == 5 {
						hasStatus5.Store(true)
					}
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0, "msg": "success",
				"data": map[string]any{
					"total": 100,
					"list":  []map[string]any{{"taskId": "off_x", "fileId": "fid_del", "status": 5, "progress": 0}},
				},
			})
		case "/nd.bizuserres.s/v1/file/delete_file":
			sawDeleteFile.Store(true)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"taskId": "tdel"}})
		case "/nd.bizuserres.s/v1/get_task_status":
			tid, _ := body["taskId"].(string)
			st := 2
			if tid == "t_fail_neg1" {
				st = -1
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"status": st}})
		case "/cloudcollection/v2/delete_task":
			if _, exists := body["deleteFile"]; exists {
				deleteTaskHasLegacyField.Store(true)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success"})
		case "/userres/v1/get_share_access_token":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"accessToken": "pub_tok"}})
		case "/userres/v1/get_share_page_files_list":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0, "msg": "success",
				"data": map[string]any{
					"total": 5,
					"list": []map[string]any{
						{"fileId": "dup1", "fileName": "A.mkv", "resType": 1, "fileSize": 10},
						{"fileId": "dup1", "fileName": "A.mkv", "resType": 1, "fileSize": 10},
					},
				},
			})
		case "/nd.bizuserres.s/v1/file/create_dir":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"fileId": ""}})
		case "/userres/v1/file/get_file_list":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"total": 0, "list": []any{}}})
		case "/nd.bizassets.s/v1/get_assets", "/assets/v1/get_assets":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"totalSpaceSize": 0, "usedSpaceSize": 0}})
		case "/nd.bizuserres.s/v1/get_res_download_url":
			sawDownloadFID, _ = body["fileId"].(string)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"signedURL": "https://cdn.example/f.mkv"}})
		case "/v1/shield/captcha/init":
			captchaInits.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"captcha_token": "fresh_cap"})
		case "/v1/auth/verification":
			if verifyCalls.Add(1) == 1 {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": "captcha_invalid", "error_description": "captcha expired"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"verification_id": "ver_fresh"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	d := New(storage.DriverConfig{
		DriverType: "guangya",
		Host:       srv.URL,
		Token:      "tok",
		Extra:      map[string]any{"auth_mode": modeFull, "api_base": srv.URL, "account_base": srv.URL},
	})

	// 1-based -> 0-based page conversion & status=5
	tks, hasMore, err := d.ListOfflineTasks(context.Background(), 1, 2)
	if err != nil || listPageSeen != 0 || !hasStatus5.Load() || !hasMore || len(tks) != 1 || tks[0].Status != "failed" {
		t.Fatalf("ListOfflineTasks(page=1) failed: pageSeen=%d has5=%v hasMore=%v tks=%+v err=%v", listPageSeen, hasStatus5.Load(), hasMore, tks, err)
	}
	if _, _, err := d.ListOfflineTasks(context.Background(), 2, 2); err != nil || listPageSeen != 1 {
		t.Fatalf("expected ListOfflineTasks(page=2) -> api page 1, got %d err=%v", listPageSeen, err)
	}

	// DeleteOfflineTask(deleteFiles=true) cleans file via delete_file without legacy deleteFile field
	if err := d.DeleteOfflineTask(context.Background(), []string{"off_x"}, true); err != nil || !sawDeleteFile.Load() || deleteTaskHasLegacyField.Load() {
		t.Fatalf("DeleteOfflineTask failed: sawDel=%v legacy=%v err=%v", sawDeleteFile.Load(), deleteTaskHasLegacyField.Load(), err)
	}

	// Share cursor on page > 0 + dedup + inline Chinese passcode + readonly ListShare allowed
	ro := New(storage.DriverConfig{DriverType: "guangya", Host: srv.URL, Extra: map[string]any{"api_base": srv.URL}})
	sref, err := ro.ParseShareURL("https://www.guangyapan.com/s/SH123 提取码：Ab99", "")
	if err != nil || sref.PassCode != "Ab99" {
		t.Fatalf("ParseShareURL inline passcode failed: %+v err=%v", sref, err)
	}
	sl, err := ro.ListShare(context.Background(), sref, storage.ShareListOptions{Cursor: "1", PageSize: 2})
	if err != nil || len(sl.Entries) != 1 || sl.NextCursor != "2" {
		t.Fatalf("ListShare cursor=1/dedup failed: %+v err=%v", sl, err)
	}

	// waitTaskDone treats status=-1 as immediate failure
	if err := d.waitTaskDone(context.Background(), "t_fail_neg1"); err == nil {
		t.Fatalf("expected waitTaskDone to fail on status=-1")
	}

	// EnsureDir refuses empty fileId without caching root
	if _, err := d.EnsureDir(context.Background(), "/empty_dir"); err == nil {
		t.Fatalf("expected EnsureDir to fail when create_dir returns empty fileId")
	}

	// GetQuota fails when totalSpaceSize is 0
	if _, err := d.GetQuota(context.Background()); err == nil {
		t.Fatalf("expected GetQuota to error on zero totalSpaceSize")
	}

	// ResolveDirectURL strips gy_ prefix
	if _, _, err := d.ResolveDirectURL(context.Background(), "", "gy_abc123"); err != nil || sawDownloadFID != "abc123" {
		t.Fatalf("expected gy_ prefix stripped, got %q err=%v", sawDownloadFID, err)
	}

	// SendSMSCode auto-refreshes expired captcha_token
	ap, _ := storage.GetAuthProvider("guangya")
	smsRes, err := ap.SendSMSCode(context.Background(), "+86-138-0013-8000", map[string]string{"account_base": srv.URL, "captcha_token": "stale_cap"})
	if err != nil || smsRes.VerificationID != "ver_fresh" || captchaInits.Load() != 1 || verifyCalls.Load() != 2 {
		t.Fatalf("SendSMSCode captcha auto-refresh failed: res=%+v inits=%d verifies=%d err=%v", smsRes, captchaInits.Load(), verifyCalls.Load(), err)
	}
}
