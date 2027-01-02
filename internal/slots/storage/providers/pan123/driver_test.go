//go:build !no_pan123

package pan123

import (
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

func TestPan123OpenAPIAndOfflineRapidShare(t *testing.T) {
	var persistedTok string
	var listHits atomic.Int32
	var processCalls atomic.Int32
	var sawSnakeCase atomic.Bool
	var sawWebSign atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/access_token":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{"accessToken": "fresh_123_tok", "expiredAt": "2099-01-01T00:00:00Z"},
			})
		case "/api/v2/file/list":
			if listHits.Add(1) == 1 {
				w.WriteHeader(http.StatusTooManyRequests)
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 429, "message": "too many requests"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"lastFileId": -1,
					"fileList": []map[string]any{
						{"fileId": 100, "filename": "nas", "type": 1, "size": 0},
						{"fileId": 200, "filename": "Demo.mkv", "type": 0, "size": 4096},
					},
				},
			})
		case "/upload/v1/file/mkdir":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"dirID": 300}})
		case "/api/v1/user/info":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{"spaceUsed": 2000, "spacePermanent": 10000, "spaceTemp": 5000},
			})
		case "/api/v1/offline/download":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"taskID": 98765}})
		case "/api/v1/offline/download/process":
			n := processCalls.Add(1)
			st := 3 // retrying (non-terminal)
			prog := 50.0
			if n >= 2 {
				st = 2 // success
				prog = 100.0
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"status": st, "process": prog}})
		case "/upload/v2/file/create":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["etag"] == "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" {
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"reuse": true, "fileID": 777}})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"reuse": false}})
		case "/b/api/share/get":
			if len(r.URL.Query()) > 5 {
				sawWebSign.Store(true)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"Next": "-1",
					"InfoList": []map[string]any{
						{"FileId": 555, "FileName": "S01E01.mkv", "Size": 8192, "Type": 0, "Etag": "etag555"},
					},
				},
			})
		case "/b/api/file/copy/async":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			_, hasShareKey := body["share_key"]
			fl, _ := body["file_list"].([]any)
			if hasShareKey && len(fl) == 1 {
				item, _ := fl[0].(map[string]any)
				if item["file_name"] == "S01E01.mkv" && item["etag"] == "etag555" {
					sawSnakeCase.Store(true)
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"task_id": "tr_123"}})
		case "/b/api/file/copy/async/result":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"status": 2}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// 1. OpenAPI + token persist + 429 retry
	d := New(storage.DriverConfig{
		DriverType: "pan123",
		Host:       srv.URL,
		Extra: map[string]any{
			"client_id":      "cid",
			"client_secret":  "sec",
			"web_api_base":   srv.URL,
			"share_mode":     "web_token",
			"web_auth_token": "web_tok_demo",
		},
		OnTokenPersist: func(acc, _ string, _ map[string]any) error {
			persistedTok = acc
			return nil
		},
	})
	if caps := d.Capabilities(); !caps.CanWrite || !caps.CanShare || !caps.CanOffline || !caps.CanQuota || !caps.CanRapidUpload || caps.Mode != "openapi_plus_web_share" {
		t.Fatalf("unexpected caps: %+v", caps)
	}
	items, err := d.List(context.Background(), "/")
	if err != nil || len(items) != 2 || listHits.Load() != 2 || persistedTok != "fresh_123_tok" {
		t.Fatalf("List/429/persist failed: items=%d hits=%d tok=%q err=%v", len(items), listHits.Load(), persistedTok, err)
	}
	if q, err := d.GetQuota(context.Background()); err != nil || q.TotalBytes != 15000 || q.FreeBytes != 13000 {
		t.Fatalf("GetQuota mismatch: %+v err=%v", q, err)
	}

	// 2. Offline download create & status 3 (retrying->running) -> 2 (completed)
	tk, err := d.CreateOfflineTask(context.Background(), storage.OfflineCreateRequest{URL: "https://example.com/v.mp4", NewName: "v.mp4"})
	if err != nil || tk.TaskID != "98765" {
		t.Fatalf("CreateOfflineTask failed: %+v err=%v", tk, err)
	}
	st1, err := d.GetOfflineTask(context.Background(), tk.TaskID)
	if err != nil || st1.Status != "running" || st1.Progress != 50 {
		t.Fatalf("expected status=3 mapped to running/50, got %+v err=%v", st1, err)
	}
	st2, err := d.GetOfflineTask(context.Background(), tk.TaskID)
	if err != nil || st2.Status != "completed" || st2.Progress != 100 {
		t.Fatalf("expected status=2 mapped to completed/100, got %+v err=%v", st2, err)
	}

	// 3. Rapid upload probe: reuse=true hits, reuse=false misses with zero upload
	hit, err := d.CheckRapidUpload(context.Background(), storage.RapidUploadProbe{Name: "a.mkv", SizeByte: 100, MD5: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", DstDirRel: "/"})
	if err != nil || !hit.Matched || hit.FileID != "777" {
		t.Fatalf("expected rapid hit, got %+v err=%v", hit, err)
	}
	miss, err := d.CheckRapidUpload(context.Background(), storage.RapidUploadProbe{Name: "b.mkv", SizeByte: 100, MD5: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", DstDirRel: "/"})
	if err != nil || miss.Matched {
		t.Fatalf("expected rapid miss, got %+v err=%v", miss, err)
	}
	if _, err := d.WriteStream(context.Background(), "/a.mkv", 10, strings.NewReader("x"), false); err == nil {
		t.Fatalf("WriteStream must refuse real upload")
	}

	// 4. Multi-domain share parse, signed list & snake_case web copy
	for _, raw := range []string{
		"https://www.123pan.com/s/ABCD-1234?pwd=9999",
		"https://www.123684.com/s/ABCD-1234?code=9999",
		"https://www.123865.com/s/ABCD-1234",
	} {
		if ref, err := d.ParseShareURL(raw, ""); err != nil || ref.ShareID != "ABCD-1234" {
			t.Fatalf("ParseShareURL(%q) failed: %+v err=%v", raw, ref, err)
		}
	}
	ref, _ := d.ParseShareURL("https://www.123pan.cn/s/ABCD-1234?pwd=9999", "")
	sl, err := d.ListShare(context.Background(), ref, storage.ShareListOptions{})
	if err != nil || len(sl.Entries) != 1 || !sawWebSign.Load() {
		t.Fatalf("ListShare failed: entries=%d signed=%v err=%v", len(sl.Entries), sawWebSign.Load(), err)
	}
	saved, err := d.SaveShare(context.Background(), ref, []string{"555"}, "/nas")
	if err != nil || !saved.Completed || !sawSnakeCase.Load() {
		t.Fatalf("SaveShare failed: saved=%+v snakeCase=%v err=%v", saved, sawSnakeCase.Load(), err)
	}

	// 5. Graceful degrade when web_auth_token missing
	dNoShare := New(storage.DriverConfig{
		DriverType: "pan123",
		Host:       srv.URL,
		Extra:      map[string]any{"share_mode": "web_token"},
	})
	if dNoShare.Capabilities().CanShare || dNoShare.Capabilities().Mode != "openapi_only" {
		t.Fatalf("expected CanShare=false without web_auth_token, got %+v", dNoShare.Capabilities())
	}
	if _, err := dNoShare.SaveShare(context.Background(), ref, []string{"555"}, "/"); !errors.Is(err, storage.ErrShareChannelNotConfigured) {
		t.Fatalf("expected ErrShareChannelNotConfigured, got %v", err)
	}
}

func TestPan123WebAuth302OfflineRapidAndUpload(t *testing.T) {
	var qrPolls atomic.Int32
	var listCalls atomic.Int32
	var signInCalls atomic.Int32
	var s3PutCalls atomic.Int32
	var completedCalls atomic.Int32
	var persistedTok string
	var srvURL string

	hitData := []byte("rapid-hit-content-123")
	hitSum := md5.Sum(hitData)
	hitMD5 := hex.EncodeToString(hitSum[:])

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if r.Body != nil && r.Method == http.MethodPost {
			_ = json.NewDecoder(r.Body).Decode(&body)
		}
		switch r.URL.Path {
		case "/api/user/sign_in":
			signInCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "data": map[string]any{"token": "web_tok_new"}})
		case "/api/user/qr-code/generate":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"uniID": "u123", "url": srvURL + "/qr"}})
		case "/api/user/qr-code/result":
			n := qrPolls.Add(1)
			if n == 1 {
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"loginStatus": 1}})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "data": map[string]any{"loginStatus": 3, "token": "qr_tok_123"}})
		case "/b/api/file/list/new":
			if listCalls.Add(1) == 1 {
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 401, "message": "expired"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"Next": "-1",
					"InfoList": []map[string]any{
						{"FileId": 888, "FileName": "Movie.mkv", "Size": 4096, "Type": 0, "Etag": "etag888", "S3KeyFlag": "1-0", "Trashed": false},
						{"FileId": 889, "FileName": "Trash.mkv", "Size": 1024, "Type": 0, "Etag": "etag889", "S3KeyFlag": "1-0", "Trashed": true},
					},
				},
			})
		case "/b/api/file/info":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"infoList": []map[string]any{
						{"FileId": 888, "FileName": "Movie.mkv", "Size": 4096, "Type": 0, "Etag": "etag888", "S3KeyFlag": "1-0"},
					},
				},
			})
		case "/b/api/file/download_info":
			inner := srvURL + "/dl-redirect"
			b64 := base64.StdEncoding.EncodeToString([]byte(inner))
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{"DownloadUrl": srvURL + "/wrap?params=" + b64},
			})
		case "/dl-redirect":
			w.Header().Set("Location", "https://cdn.123pan.example/final.mkv")
			w.WriteHeader(http.StatusFound)
		case "/b/api/user/info":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{"SpaceUsed": 500, "SpacePermanent": 5000, "SpaceTemp": 1000},
			})
		case "/b/api/v2/offline_download/task/resolve":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"list": []map[string]any{{
						"result": 0, "id": 11,
						"files": []map[string]any{{"id": 22, "name": "ep1.mkv", "size": 1024}},
					}},
				},
			})
		case "/b/api/v2/offline_download/task/submit":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{"task_list": []map[string]any{{"task_id": 9001, "result": 0}}},
			})
		case "/b/api/offline_download/task/list":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"total": 1,
					"list":  []map[string]any{{"task_id": 9001, "name": "ep1.mkv", "status": 2, "progress": 100}},
				},
			})
		case "/b/api/offline_download/task/delete":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0})
		case "/b/api/file/upload_request":
			if body["etag"] == hitMD5 {
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"FileId": 3001, "Reuse": true}})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{"FileId": 3002, "Reuse": false, "Bucket": "bkt", "Key": "k/file", "UploadId": "up1", "StorageNode": "n1"},
			})
		case "/b/api/file/s3_upload_object/auth":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"presignedUrls": map[string]string{"1": srvURL + "/s3-put-1"}}})
		case "/s3-put-1":
			s3PutCalls.Add(1)
			b, _ := io.ReadAll(r.Body)
			sum := md5.Sum(b)
			w.Header().Set("ETag", `"`+hex.EncodeToString(sum[:])+`"`)
			w.WriteHeader(http.StatusOK)
		case "/b/api/file/upload_complete/v2":
			completedCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"completed": true}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	// 1. Password & QR auth provider flows
	ap, ok := storage.GetAuthProvider("pan123")
	if !ok {
		t.Fatalf("pan123 auth provider not registered")
	}
	loginRes, err := ap.LoginPassword(context.Background(), "user@example.com", "pw", map[string]string{"login_api_base": srv.URL})
	if err != nil || loginRes.Token != "web_tok_new" {
		t.Fatalf("LoginPassword failed: %+v err=%v", loginRes, err)
	}
	qrStart, err := ap.StartQRLogin(context.Background(), map[string]string{"login_api_base": srv.URL})
	if err != nil || !strings.Contains(qrStart.QRContent, "uniID=u123") {
		t.Fatalf("StartQRLogin failed: %+v err=%v", qrStart, err)
	}
	p1, err := ap.PollQRLogin(context.Background(), qrStart.SessionData)
	if err != nil || p1.Status != "scanned" {
		t.Fatalf("expected scanned, got %+v err=%v", p1, err)
	}
	p2, err := ap.PollQRLogin(context.Background(), qrStart.SessionData)
	if err != nil || p2.Status != "authorized" || p2.Token != "qr_tok_123" {
		t.Fatalf("expected authorized, got %+v err=%v", p2, err)
	}

	// 2. Web driver: auto-relogin on 401 + list hash + 302 unwrap via file/info
	d := New(storage.DriverConfig{
		DriverType: "pan123",
		Host:       srv.URL,
		Username:   "13800138000",
		Password:   "pw123",
		Token:      "stale_tok",
		Extra:      map[string]any{"auth_mode": "web", "login_api_base": srv.URL, "web_api_base": srv.URL, "allow_upload": true},
		OnTokenPersist: func(acc, _ string, _ map[string]any) error {
			persistedTok = acc
			return nil
		},
	})
	if !d.Capabilities().CanShare || d.Capabilities().Mode != "web_full" {
		t.Fatalf("unexpected web caps: %+v", d.Capabilities())
	}
	items, err := d.List(context.Background(), "/")
	if err != nil || len(items) != 1 || items[0].Hash != "etag888" || items[0].S3KeyFlag != "1-0" || persistedTok != "web_tok_new" {
		t.Fatalf("web list/relogin failed: items=%+v tok=%s err=%v", items, persistedTok, err)
	}
	direct, _, err := d.ResolveDirectURL(context.Background(), "", "888")
	if err != nil || direct != "https://cdn.123pan.example/final.mkv" {
		t.Fatalf("expected unwrapped 302 CDN URL, got %q err=%v", direct, err)
	}

	// 3. Web quota & offline full lifecycle
	q, err := d.GetQuota(context.Background())
	if err != nil || q.TotalBytes != 6000 || q.FreeBytes != 5500 {
		t.Fatalf("web quota failed: %+v err=%v", q, err)
	}
	resv, err := d.ResolveOffline(context.Background(), "magnet:?xt=urn:btih:abc")
	if err != nil || len(resv.Files) != 1 {
		t.Fatalf("web ResolveOffline failed: %+v err=%v", resv, err)
	}
	tk, err := d.CreateOfflineTask(context.Background(), storage.OfflineCreateRequest{URL: "magnet:?xt=urn:btih:abc", DstDirRel: "/"})
	if err != nil || tk.TaskID != "9001" {
		t.Fatalf("web CreateOfflineTask failed: %+v err=%v", tk, err)
	}
	listTks, _, err := d.ListOfflineTasks(context.Background(), 1, 20)
	if err != nil || len(listTks) != 1 || listTks[0].Status != "completed" {
		t.Fatalf("web ListOfflineTasks failed: %+v err=%v", listTks, err)
	}
	if err := d.DeleteOfflineTask(context.Background(), []string{"9001"}, false); err != nil {
		t.Fatalf("web DeleteOfflineTask failed: %v", err)
	}

	// 4. Web rapid hit skips S3 PUT; miss executes pure-Go S3 presigned upload + complete
	eHit, err := d.WriteStream(context.Background(), "/hit.mkv", int64(len(hitData)), strings.NewReader(string(hitData)), true)
	if err != nil || eHit.FileID != "3001" || s3PutCalls.Load() != 0 {
		t.Fatalf("rapid hit failed: entry=%+v s3=%d err=%v", eHit, s3PutCalls.Load(), err)
	}
	missData := "real-upload-content-xyz"
	eMiss, err := d.WriteStream(context.Background(), "/miss.mkv", int64(len(missData)), strings.NewReader(missData), true)
	if err != nil || eMiss.FileID != "3002" || s3PutCalls.Load() != 1 || completedCalls.Load() != 1 {
		t.Fatalf("web upload failed: entry=%+v s3=%d complete=%d err=%v", eMiss, s3PutCalls.Load(), completedCalls.Load(), err)
	}
	if signInCalls.Load() < 2 {
		t.Fatalf("expected LoginPassword + auto-relogin >= 2 calls, got %d", signInCalls.Load())
	}
}

func TestPan123WechatQRTwoStepExchange(t *testing.T) {
	var polls atomic.Int32
	var boundFlag atomic.Bool
	boundFlag.Store(true)
	var sawRemember atomic.Bool
	var sawWechatSignIn atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/user/qr-code/result":
			if r.URL.Query().Get("remember") == "true" {
				sawRemember.Store(true)
			}
			if polls.Add(1) == 1 {
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"loginStatus": 1, "scanPlatform": 4}})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"loginStatus": 3, "scanPlatform": 4, "login_type": 4}})
		case "/api/user/qr-code/wx_code":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"wxCode": "wx_code_999"}})
		case "/api/user/sign_in":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["from"] == "web" && body["wechat_code"] == "wx_code_999" && int(body["type"].(float64)) == 4 && body["remember"] == true {
				sawWechatSignIn.Store(true)
			}
			if !boundFlag.Load() {
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "data": map[string]any{"bind": false}})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "data": map[string]any{"token": "wx_tok_123", "bind": true}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	ap, ok := storage.GetAuthProvider("pan123")
	if !ok {
		t.Fatalf("pan123 auth provider missing")
	}
	state := map[string]string{"uniID": "wx-uni-1", "login_api_base": srv.URL}
	r1, err := ap.PollQRLogin(context.Background(), state)
	if err != nil || r1.Status != "scanned" || !sawRemember.Load() {
		t.Fatalf("expected scanned with remember=true, got %+v remember=%v err=%v", r1, sawRemember.Load(), err)
	}
	r2, err := ap.PollQRLogin(context.Background(), state)
	if err != nil || r2.Status != "authorized" || r2.Token != "wx_tok_123" || !sawWechatSignIn.Load() {
		t.Fatalf("expected WeChat two-step authorized token wx_tok_123, got %+v sawSignIn=%v err=%v", r2, sawWechatSignIn.Load(), err)
	}

	// Unbound WeChat returns clear failed error
	boundFlag.Store(false)
	r3, err := ap.PollQRLogin(context.Background(), state)
	if err != nil || r3.Status != "failed" || !strings.Contains(r3.Message, "绑定") {
		t.Fatalf("expected unbound WeChat failed message, got %+v err=%v", r3, err)
	}
}

func TestPan123Round2Alignment(t *testing.T) {
	// 1. Offline status mapping (0=running, 1=failed, 2=completed, 3=running, 4=pending)
	cases := map[int]string{0: "running", 1: "failed", 2: "completed", 3: "running", 4: "pending"}
	for code, want := range cases {
		if got := map123WebOfflineStatus(code); got != want {
			t.Fatalf("map123WebOfflineStatus(%d)=%q want %q", code, got, want)
		}
	}

	// 2. ParseShareURL supports open-share subdomain and inline Chinese passcode
	d := New(storage.DriverConfig{DriverType: "pan123"})
	refOpen, err := d.ParseShareURL("https://12345.share.123pan.cn/123pan/OPENKEY-1?提取码:Ab12", "")
	if err != nil || refOpen.ShareID != "OPENKEY-1" || refOpen.PassCode != "Ab12" {
		t.Fatalf("open share parse failed: %+v err=%v", refOpen, err)
	}

	// 3. Singleflight 401 refresh + quota big-string total + cross-instance SaveShare metadata backfill + status_arr includes 4
	var signIns atomic.Int32
	var sawStatus4 atomic.Bool
	var sawShareMeta atomic.Bool
	var sawPutName atomic.Bool
	var listCount atomic.Int32
	var srvURL string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/user/sign_in":
			signIns.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "data": map[string]any{"token": "fresh_sf_tok"}})
		case "/b/api/user/info":
			if r.Header.Get("Authorization") != "Bearer fresh_sf_tok" {
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 401, "message": "expired"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{"SpaceUsed": 0, "SpacePermanent": 0, "SpaceUsedTotal": "2048", "SpacePermanentTotal": "10240"},
			})
		case "/b/api/offline_download/task/list":
			var body struct {
				StatusArr []int `json:"status_arr"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			for _, st := range body.StatusArr {
				if st == 4 {
					sawStatus4.Store(true)
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{"total": 1, "list": []map[string]any{{"task_id": 1, "status": 4, "progress": 0}}},
			})
		case "/b/api/share/get":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"Next":     "-1",
					"InfoList": []map[string]any{{"FileId": 7771, "FileName": "CrossReq.mkv", "Size": 4096, "Type": 0, "Etag": "et7771"}},
				},
			})
		case "/b/api/file/copy/async":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if fl, ok := body["file_list"].([]any); ok && len(fl) == 1 {
				it := fl[0].(map[string]any)
				if it["file_name"] == "CrossReq.mkv" && it["etag"] == "et7771" {
					sawShareMeta.Store(true)
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"task_id": "t_cross"}})
		case "/b/api/file/info":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{"infoList": []map[string]any{{"FileId": 99, "FileName": "Clip.mkv", "Size": 100, "Type": 0, "Etag": "e99", "S3KeyFlag": "1-0"}}},
			})
		case "/b/api/file/download_info":
			// RawStdEncoding (no padding)
			b64 := base64.RawStdEncoding.EncodeToString([]byte(srvURL + "/dl-err"))
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"DownloadUrl": srvURL + "/wrap?params=" + b64}})
		case "/dl-err":
			w.WriteHeader(http.StatusForbidden)
		case "/api/v2/file/list":
			listCount.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"lastFileId": -1,
					"fileList": []map[string]any{
						{"fileId": 42, "filename": "Old.mkv", "type": 0, "size": 512, "etag": "AABBCC", "s3KeyFlag": "2-1", "status": 1, "punishFlag": 0},
						{"fileId": 43, "filename": "Banned.mkv", "type": 0, "size": 512, "punishFlag": 1},
					},
				},
			})
		case "/api/v1/file/name":
			if r.Method == http.MethodPut {
				sawPutName.Store(true)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	wd := New(storage.DriverConfig{
		DriverType: "pan123",
		Host:       srv.URL,
		Username:   "13800138000",
		Password:   "pw",
		Token:      "stale",
		Extra:      map[string]any{"auth_mode": "web", "login_api_base": srv.URL, "web_api_base": srv.URL, "allow_upload": true},
	})
	q, err := wd.GetQuota(context.Background())
	if err != nil || q.TotalBytes != 10240 || q.UsedBytes != 2048 || signIns.Load() != 1 {
		t.Fatalf("webGetQuota big string or singleflight failed: %+v signIns=%d err=%v", q, signIns.Load(), err)
	}
	tks, _, err := wd.ListOfflineTasks(context.Background(), 1, 20)
	if err != nil || !sawStatus4.Load() || len(tks) != 1 || tks[0].Status != "pending" {
		t.Fatalf("offline status=4 failed: tks=%+v sawStatus4=%v err=%v", tks, sawStatus4.Load(), err)
	}
	// Cross-instance SaveShare (no prior ListShare on this instance)
	globalShareMetaMu.Lock()
	globalShareMeta = make(map[string]shareMetaEntry)
	globalShareMetaMu.Unlock()
	refCross, _ := wd.ParseShareURL("https://www.123pan.cn/s/CROSS1", "")
	if _, err := wd.SaveShare(context.Background(), refCross, []string{"7771"}, "/"); err != nil || !sawShareMeta.Load() {
		t.Fatalf("cross-instance SaveShare backfill failed: sawMeta=%v err=%v", sawShareMeta.Load(), err)
	}
	// 403 on unwrapped direct URL must error instead of caching dead link
	if _, _, err := wd.ResolveDirectURL(context.Background(), "", "99"); err == nil {
		t.Fatalf("expected HTTP 403 unwrap error, got nil")
	}

	// 4. OpenAPI List returns Hash/S3KeyFlag, filters PunishFlag!=0, and Rename uses PUT /api/v1/file/name
	od := New(storage.DriverConfig{
		DriverType: "pan123",
		Host:       srv.URL,
		Token:      "oa_tok",
		Extra:      map[string]any{"auth_mode": "openapi"},
	})
	items, err := od.List(context.Background(), "/")
	if err != nil || len(items) != 1 || items[0].Hash != "aabbcc" || items[0].S3KeyFlag != "2-1" {
		t.Fatalf("openapi List etag/filter failed: %+v err=%v", items, err)
	}
	if err := od.Rename(context.Background(), "/Old.mkv", "New.mkv"); err != nil || !sawPutName.Load() {
		t.Fatalf("openapi Rename PUT /api/v1/file/name failed: saw=%v err=%v", sawPutName.Load(), err)
	}
	// OpenAPI ResolveOffline rejects magnet:
	if _, err := od.ResolveOffline(context.Background(), "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567"); err == nil {
		t.Fatalf("expected openapi ResolveOffline to reject magnet:")
	}
}

func TestPan123Round3UploadHardening(t *testing.T) {
	// False positive guard: Reuse=false, Key="", FileId=0 must NOT match rapid upload.
	var upHits atomic.Int32
	var s3Hits atomic.Int32
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/b/api/file/list/new":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"InfoList": []any{}, "Next": "-1"}})
		case "/b/api/file/upload_request":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["fileName"] == "fake.mkv" {
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"Reuse": false, "Key": "", "FileId": 0}})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{"FileId": 500, "Reuse": false, "Key": "k/u", "Bucket": "b", "UploadId": "u1", "StorageNode": "n1", "SliceSize": 1024},
			})
		case "/b/api/file/s3_upload_object/auth", "/b/api/file/s3_repare_upload_parts_batch":
			n := upHits.Add(1)
			u := srvURL + "/put-exp"
			if n >= 2 {
				u = srvURL + "/put-ok"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"presignedUrls": map[string]string{"1": u}}})
		case "/put-exp":
			w.WriteHeader(http.StatusForbidden)
		case "/put-ok":
			s3Hits.Add(1)
			b, _ := io.ReadAll(r.Body)
			sum := md5.Sum(b)
			w.Header().Set("ETag", `"`+hex.EncodeToString(sum[:])+`"`)
			w.WriteHeader(http.StatusOK)
		case "/b/api/file/upload_complete/v2":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"completed": true, "file_info": map[string]any{"FileId": 599}}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	d := New(storage.DriverConfig{
		DriverType: "pan123",
		Host:       srv.URL,
		Token:      "tok",
		Extra:      map[string]any{"auth_mode": "web", "web_api_base": srv.URL, "allow_upload": true},
	})
	if res, err := d.CheckRapidUpload(context.Background(), storage.RapidUploadProbe{Name: "fake.mkv", SizeByte: 10, MD5: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", DstDirRel: "/"}); err != nil || res.Matched {
		t.Fatalf("expected false-positive guarded miss, got %+v err=%v", res, err)
	}
	ent, err := d.WriteStream(context.Background(), "/real.mkv", 12, strings.NewReader("hello-upload"), true)
	if err != nil || ent.FileID != "599" || s3Hits.Load() != 1 || upHits.Load() < 2 {
		t.Fatalf("expected 403 presign refresh & complete file_info id=599, got ent=%+v s3=%d upHits=%d err=%v", ent, s3Hits.Load(), upHits.Load(), err)
	}
}

func TestPan123SaveShare_FolderIncludesTypeField(t *testing.T) {
	var gotItem map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/b/api/share/get":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"Next": "-1",
					"InfoList": []map[string]any{
						{"FileId": 888, "FileName": "喜人奇妙夜", "Size": 4096, "Type": 1, "Etag": "dir_etag_should_omit"},
					},
				},
			})
		case "/b/api/file/list/new":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"Next": "-1",
					"InfoList": []map[string]any{
						{"FileId": 1001, "FileName": "分享", "Type": 1},
					},
				},
			})
		case "/b/api/file/copy/async":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if fl, ok := body["file_list"].([]any); ok && len(fl) == 1 {
				gotItem, _ = fl[0].(map[string]any)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"task_id": "tr_dir_1"}})
		case "/b/api/file/copy/async/result":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"status": 2}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	d := New(storage.DriverConfig{
		DriverType: "pan123",
		Host:       srv.URL,
		Token:      "web_tok",
		Extra:      map[string]any{"auth_mode": "web", "web_api_base": srv.URL, "share_mode": "web_token"},
	})
	ref, err := d.ParseShareURL("https://www.123pan.com/s/testdir", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.ListShare(context.Background(), ref, storage.ShareListOptions{MaxDepth: 0}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.SaveShare(context.Background(), ref, []string{"888"}, "/分享"); err != nil {
		t.Fatal(err)
	}
	if gotItem == nil {
		t.Fatal("expected copy/async request with folder item")
	}
	if tv, ok := gotItem["type"].(float64); !ok || int(tv) != 1 {
		t.Fatalf("expected type=1 for folder transfer, got %+v", gotItem)
	}
	if _, hasSize := gotItem["size"]; hasSize {
		t.Fatalf("folder transfer must not include size, got %+v", gotItem)
	}
	if _, hasEtag := gotItem["etag"]; hasEtag {
		t.Fatalf("folder transfer must not include etag, got %+v", gotItem)
	}
}
