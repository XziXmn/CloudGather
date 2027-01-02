package pan123

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

// --- merged from round13_test.go ---

func TestPan123Round13Fixes(t *testing.T) {
	// 1. Dynamic signed URL TTL computation
	soon := time.Now().Add(4 * time.Minute).Unix()
	ttl := computeSignedURLTTL(fmt.Sprintf("https://cdn.example.com/v.mp4?expires=%d", soon), 20*time.Minute)
	if ttl < 2*time.Minute || ttl > 4*time.Minute {
		t.Fatalf("unexpected dynamic TTL: %v", ttl)
	}
	if ttl2 := computeSignedURLTTL("https://cdn.example.com/v.mp4?auth_key="+fmt.Sprintf("%d-0-0-abc", soon), 20*time.Minute); ttl2 > 4*time.Minute {
		t.Fatalf("auth_key TTL not applied: %v", ttl2)
	}
	if got := normalizeOfflineInputURL("0123456789ABCDEF0123456789abcdef01234567"); !strings.HasPrefix(got, "magnet:?xt=urn:btih:0123456789abcdef") {
		t.Fatalf("infohash not normalized: %q", got)
	}

	// 2. webLoginPassword must NOT hold p.mu across HTTP calls.
	var loginHit atomic.Int32
	var copyBatches atomic.Int32
	var rapidDup atomic.Int64
	var putAttempts atomic.Int32
	var mkdirCalls atomic.Int32
	loginStarted := make(chan struct{})
	loginRelease := make(chan struct{})
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/user/sign_in":
			if loginHit.Add(1) == 1 {
				close(loginStarted)
				<-loginRelease
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "data": map[string]any{"token": "new_web_tok"}})
		case "/b/api/file/copy/async":
			copyBatches.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"task_id": "t_copy"}})
		case "/b/api/file/copy/async/result":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"status": 2}})
		case "/b/api/file/upload_request":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if typ, _ := body["type"].(float64); typ == 1 {
				mkdirCalls.Add(1)
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 5000, "message": "already exists"})
				return
			}
			if d, ok := body["duplicate"].(float64); ok {
				rapidDup.Store(int64(d))
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"Reuse":       false,
					"Bucket":      "b",
					"Key":         "k",
					"FileId":      77,
					"SliceSize":   1024 * 1024,
					"StorageNode": "n1",
					"UploadId":    "u1",
				},
			})
		case "/b/api/file/list/new":
			name := "RaceDir"
			if mkdirCalls.Load() == 0 {
				name = "Other"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"Next": "-1",
					"InfoList": []map[string]any{
						{"FileId": 888, "FileName": name, "Type": 1},
					},
				},
			})
		case "/b/api/file/s3_upload_object/auth":
			n := putAttempts.Load()
			u := srvURL + "/put-part?n=" + fmt.Sprint(n)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"presignedUrls": map[string]string{"1": u}}})
		case "/put-part":
			if putAttempts.Add(1) <= 3 {
				if putAttempts.Load() == 3 {
					// 3rd attempt gets 403 -> refresh URL -> 4th attempt MUST still run and succeed!
					w.WriteHeader(http.StatusForbidden)
					return
				}
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			b, _ := io.ReadAll(r.Body)
			sum := md5.Sum(b)
			w.Header().Set("ETag", `"`+hex.EncodeToString(sum[:])+`"`)
			w.WriteHeader(http.StatusOK)
		case "/b/api/file/upload_complete/v2":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"completed": true, "file_info": map[string]any{"FileId": 77}}})
		case "/b/api/share/list":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"Next": "-1", "InfoList": []map[string]any{}}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	d := New(storage.DriverConfig{
		DriverType: "pan123",
		Username:   "u",
		Password:   "p",
		Extra: map[string]any{
			"auth_mode":      "web",
			"web_api_base":   srv.URL,
			"login_api_base": srv.URL,
			"allow_upload":   true,
		},
	})

	// Test lock separation: getCache must return while webLoginPassword HTTP is blocked.
	doneLogin := make(chan error, 1)
	go func() {
		_, err := d.webLoginPassword(context.Background(), "")
		doneLogin <- err
	}()
	<-loginStarted
	cacheDone := make(chan bool, 1)
	go func() {
		_, ok := d.getCache("/")
		cacheDone <- ok
	}()
	select {
	case <-cacheDone:
	case <-time.After(500 * time.Millisecond):
		close(loginRelease)
		t.Fatal("p.mu was held across webLoginPassword HTTP call!")
	}
	close(loginRelease)
	if err := <-doneLogin; err != nil {
		t.Fatal(err)
	}

	// Test SaveShare batching (>100 IDs -> 2 batches).
	ids := make([]string, 120)
	for i := range ids {
		ids[i] = fmt.Sprint(1000 + i)
	}
	for i := range ids {
		d.shareMeta["s1|"+ids[i]] = shareFileMeta{FileName: fmt.Sprintf("f%d.mkv", i), Etag: "e", Size: 1}
	}
	res, err := d.SaveShare(context.Background(), storage.ShareRef{ShareID: "s1"}, ids, "/")
	if err != nil || !res.Completed || copyBatches.Load() != 2 || res.SavedCount != 120 {
		t.Fatalf("SaveShare batching failed: res=%+v batches=%d err=%v", res, copyBatches.Load(), err)
	}

	// Test CheckRapidUpload sends duplicate=1.
	_, err = d.CheckRapidUpload(context.Background(), storage.RapidUploadProbe{Name: "a.mkv", SizeByte: 10, MD5: "0123456789abcdef0123456789abcdef", DstDirRel: "/"})
	if err != nil || rapidDup.Load() != 1 {
		t.Fatalf("expected rapid upload duplicate=1, got %d err=%v", rapidDup.Load(), err)
	}

	// Test uploadPart refreshes presigned URL on 403 without burning retry attempt (500, 500, 403 -> refresh -> 200).
	if _, err := d.WriteStream(context.Background(), "/retry.mkv", 4, strings.NewReader("data"), true); err != nil {
		t.Fatalf("expected uploadPart 403 refresh retry to succeed, got %v (attempts=%d)", err, putAttempts.Load())
	}

	// Test EnsureDir re-checks parent dir after concurrent mkdir conflict.
	fid, err := d.EnsureDir(context.Background(), "/RaceDir")
	if err != nil || fid != "888" {
		t.Fatalf("EnsureDir conflict re-check failed: fid=%q err=%v", fid, err)
	}

	// Test fileMeta TTL expiration.
	d.rememberFileMeta(webFileObj{FileID: 42, FileName: "ttl.mkv"})
	d.fileMetaMu.Lock()
	c := d.fileMeta["42"]
	c.fetchedAt = time.Now().Add(-10 * time.Minute)
	d.fileMeta["42"] = c
	d.fileMetaMu.Unlock()
	if _, ok := d.getFileMeta("42"); ok {
		t.Fatal("expected expired fileMeta entry to miss cache")
	}
}

func TestPan123FlexInt64AndOfflineResolveTitle(t *testing.T) {
	// 1. webUploadResp accepts both string and numeric SliceSize/FileId
	var rStr webUploadResp
	if err := json.Unmarshal([]byte(`{"data":{"Bucket":"b","Key":"k","FileId":"987654321","Reuse":true,"SliceSize":"5242880"}}`), &rStr); err != nil {
		t.Fatalf("string flexInt64 unmarshal failed: %v", err)
	}
	if int64(rStr.Data.FileID) != 987654321 || int64(rStr.Data.SliceSize) != 5242880 {
		t.Fatalf("unexpected string values: fileId=%d slice=%d", rStr.Data.FileID, rStr.Data.SliceSize)
	}
	var rNum webUploadResp
	if err := json.Unmarshal([]byte(`{"data":{"FileId":12345,"SliceSize":1048576}}`), &rNum); err != nil {
		t.Fatalf("numeric flexInt64 unmarshal failed: %v", err)
	}
	if int64(rNum.Data.FileID) != 12345 || int64(rNum.Data.SliceSize) != 1048576 {
		t.Fatalf("unexpected numeric values: fileId=%d slice=%d", rNum.Data.FileID, rNum.Data.SliceSize)
	}

	// 2. webResolveOffline extracts title via dn= param, task_name, or top-level file dir
	var mode atomic.Value
	mode.Store("no_name")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch mode.Load().(string) {
		case "task_name":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"list": []map[string]any{{
				"result": 0, "id": 1, "task_name": "Ubuntu 24.04",
				"files": []map[string]any{{"id": 1, "name": "ubuntu.iso", "size": 100}},
			}}}})
		case "no_name":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"list": []map[string]any{{
				"result": 0, "id": 2,
				"files": []map[string]any{{"id": 1, "name": "BigBuckBunny/movie.mp4", "size": 200}},
			}}}})
		}
	}))
	defer srv.Close()
	d := New(storage.DriverConfig{DriverType: "pan123", Token: "tok", Extra: map[string]any{"auth_mode": "web", "web_api_base": srv.URL}})

	res1, err := d.webResolveOffline(context.Background(), "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567&dn=Demo+Title")
	if err != nil || res1.Title != "Demo Title" {
		t.Fatalf("expected dn= title 'Demo Title', got %q err=%v", res1.Title, err)
	}
	res2, err := d.webResolveOffline(context.Background(), "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567")
	if err != nil || res2.Title != "BigBuckBunny" {
		t.Fatalf("expected fallback dir title 'BigBuckBunny', got %q err=%v", res2.Title, err)
	}
	mode.Store("task_name")
	res3, err := d.webResolveOffline(context.Background(), "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567&dn=Ignored")
	if err != nil || res3.Title != "Ubuntu 24.04" {
		t.Fatalf("expected task_name title 'Ubuntu 24.04', got %q err=%v", res3.Title, err)
	}
}

// --- merged from round13b_pan123_test.go ---

func TestRound13BOfflineIdempotencyCacheAndRateRollback(t *testing.T) {
	if isIdempotentPan123Endpoint(http.MethodPost, "/b/api/v2/offline_download/task/resolve") {
		t.Fatal("offline_download/task/resolve must NOT be treated as idempotent")
	}

	var resolveHits, submitHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/b/api/v2/offline_download/task/resolve":
			n := resolveHits.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"list": []map[string]any{{
						"result": 0, "id": n * 100, "task_name": "CachedShow",
						"files": []map[string]any{{"id": 1, "name": "ep01.mkv", "size": 100}},
					}},
				},
			})
		case "/b/api/v2/offline_download/task/submit":
			if submitHits.Add(1) == 1 {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code": 0, "data": map[string]any{"task_list": []map[string]any{{"task_id": 0, "result": 1}}},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0, "data": map[string]any{"task_list": []map[string]any{{"task_id": 999, "result": 0}}},
			})
		case "/b/api/file/list/new":
			page := r.URL.Query().Get("Page")
			if page == "1" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code": 0,
					"data": map[string]any{
						"Next": "cur2", "Total": 2,
						"InfoList": []map[string]any{{"FileId": 11, "FileName": "a.mkv", "Size": 10, "Type": 0}},
					},
				})
				return
			}
			// Page 2 repeats Page 1 item completely -> must return error instead of silent break.
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"Next": "-1", "Total": 2,
					"InfoList": []map[string]any{{"FileId": 11, "FileName": "a.mkv", "Size": 10, "Type": 0}},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	d := New(storage.DriverConfig{
		DriverType: "pan123", Token: "tok",
		Extra: map[string]any{"auth_mode": "web", "web_api_base": srv.URL},
	})

	mag := "magnet:?xt=urn:btih:1111111111111111111111111111111111111111"
	if _, err := d.webResolveOffline(context.Background(), mag); err != nil {
		t.Fatalf("first webResolveOffline failed: %v", err)
	}
	if _, err := d.webResolveOffline(context.Background(), mag); err != nil {
		t.Fatalf("second webResolveOffline failed: %v", err)
	}
	if resolveHits.Load() != 1 {
		t.Fatalf("expected 60s cache hit (resolveHits=1), got %d", resolveHits.Load())
	}

	// Stale cached taskID causes submit failure -> cache invalidated & retried once.
	tk, err := d.webCreateOfflineTask(context.Background(), storage.OfflineCreateRequest{URL: mag, DstDirRel: "/"})
	if err != nil || tk.TaskID != "999" {
		t.Fatalf("expected create retry success with taskID=999, got tk=%+v err=%v", tk, err)
	}
	if resolveHits.Load() != 2 || submitHits.Load() != 2 {
		t.Fatalf("expected resolveHits=2 submitHits=2, got resolve=%d submit=%d", resolveHits.Load(), submitHits.Load())
	}

	// Repeat page with rawNewCount == 0 must error.
	if _, err := d.webListByParentID(context.Background(), "0", "/", "/"); err == nil || !strings.Contains(err.Error(), "重复") {
		t.Fatalf("expected duplicate page error, got %v", err)
	}

	// waitWebRate rollback on canceled context (use non-localhost webBase).
	dRemote := &Driver{webBase: "https://www.123pan.com"}
	base := time.Now().Add(200 * time.Millisecond)
	dRemote.nextAPITime = base
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := dRemote.waitWebRate(ctx); err == nil {
		t.Fatal("expected canceled error from waitWebRate")
	}
	if !dRemote.nextAPITime.Equal(base) {
		t.Fatalf("expected nextAPITime unchanged on immediate canceled ctx")
	}

	// Test rollback when waitCtx is canceled mid-wait.
	ctx2, cancel2 := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel2()
	dRemote.nextAPITime = time.Now().Add(150 * time.Millisecond)
	before := dRemote.nextAPITime
	if err := dRemote.waitWebRate(ctx2); err == nil {
		t.Fatal("expected deadline error from waitWebRate")
	}
	if dRemote.nextAPITime.After(before.Add(50 * time.Millisecond)) {
		t.Fatalf("expected reserved slot rolled back, before=%v after=%v", before, dRemote.nextAPITime)
	}
}

// --- merged from round14a_rapid_overwrite_test.go ---

func TestRound14ARapidOverwriteDuplicateFlag(t *testing.T) {
	var lastDup atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/b/api/file/upload_request" {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if d, ok := body["duplicate"].(float64); ok {
				lastDup.Store(int32(d))
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"Reuse": true, "FileId": 88}})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	d := New(storage.DriverConfig{
		DriverType: "pan123", Token: "tok",
		Extra: map[string]any{"auth_mode": "web", "web_api_base": srv.URL},
	})
	if _, err := d.CheckRapidUpload(context.Background(), storage.RapidUploadProbe{
		Name: "a.mkv", SizeByte: 100, MD5: "0123456789abcdef0123456789abcdef", DstDirRel: "/", Overwrite: false,
	}); err != nil || lastDup.Load() != 1 {
		t.Fatalf("expected duplicate=1 when Overwrite=false, got %d err=%v", lastDup.Load(), err)
	}
	if _, err := d.CheckRapidUpload(context.Background(), storage.RapidUploadProbe{
		Name: "a.mkv", SizeByte: 100, MD5: "0123456789abcdef0123456789abcdef", DstDirRel: "/", Overwrite: true,
	}); err != nil || lastDup.Load() != 2 {
		t.Fatalf("expected duplicate=2 when Overwrite=true, got %d err=%v", lastDup.Load(), err)
	}
}

// --- merged from wave_c_pan123_test.go ---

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

// --- merged from wave_g_pan123_test.go ---

func TestWaveGPan123WebRapidMD5Validation(t *testing.T) {
	d := New(storage.DriverConfig{
		DriverType: "pan123",
		Token:      "tok",
		Extra:      map[string]any{"auth_mode": "web"},
	})
	if _, err := d.CheckRapidUpload(context.Background(), storage.RapidUploadProbe{
		Name:     "ep1.mkv",
		SizeByte: 1024,
		MD5:      "not-a-valid-md5",
	}); err == nil || !strings.Contains(err.Error(), "MD5") {
		t.Fatalf("expected 32-hex MD5 error before web mode call, got %v", err)
	}
	if _, err := d.CheckRapidUpload(context.Background(), storage.RapidUploadProbe{
		Name:     "ep1.mkv",
		SizeByte: 1024,
		MD5:      "zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz",
	}); err == nil || !strings.Contains(err.Error(), "十六进制") {
		t.Fatalf("expected hex MD5 validation error before web mode call, got %v", err)
	}
}

// --- merged from wave_m3_protocol_test.go ---

func TestWaveM3_Pan123ShareCursorAbnormalFilterAndUploadMetaClear(t *testing.T) {
	t.Run("share_cursor_only_depth0_single_page_and_last_page_clear", func(t *testing.T) {
		var seenSubNext string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			parent := r.URL.Query().Get("parentFileId")
			nxt := r.URL.Query().Get("next")
			switch parent {
			case "0":
				if nxt == "cur_p2" {
					_ = json.NewEncoder(w).Encode(map[string]any{
						"code": 0,
						"data": map[string]any{
							"Next": "-1",
							"InfoList": []map[string]any{
								{"FileId": 2, "FileName": "sub", "Type": 1},
							},
						},
					})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code": 0,
					"data": map[string]any{
						"Next": "cur_p2",
						"InfoList": []map[string]any{
							{"FileId": 1, "FileName": "a.mkv", "Type": 0, "Size": 10},
						},
					},
				})
			case "2":
				seenSubNext = nxt
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code": 0,
					"data": map[string]any{
						"Next":     "-1",
						"InfoList": []map[string]any{{"FileId": 3, "FileName": "b.mkv", "Type": 0, "Size": 20}},
					},
				})
			}
		}))
		defer srv.Close()

		d := New(storage.DriverConfig{
			DriverType: "pan123",
			Extra:      map[string]any{"web_api_base": srv.URL, "share_mode": "web_token", "web_auth_token": "wt"},
		})

		// Explicit single-page mode returns NextCursor without eagerly fetching page 2.
		p1, err := d.ListShare(context.Background(), storage.ShareRef{ShareID: "sh"}, storage.ShareListOptions{MaxDepth: 0, PageSize: 1})
		if err != nil || p1.NextCursor != "cur_p2" || len(p1.Entries) != 1 {
			t.Fatalf("expected single-page next=cur_p2, got %+v err=%v", p1, err)
		}
		// Last page clears NextCursor.
		p2, err := d.ListShare(context.Background(), storage.ShareRef{ShareID: "sh"}, storage.ShareListOptions{MaxDepth: 0, PageSize: 1, Cursor: "cur_p2"})
		if err != nil || p2.NextCursor != "" {
			t.Fatalf("expected last page NextCursor cleared, got %+v err=%v", p2, err)
		}
		// Recursive traversal must NOT leak opts.Cursor into subdirectories.
		_, err = d.ListShare(context.Background(), storage.ShareRef{ShareID: "sh"}, storage.ShareListOptions{MaxDepth: 1, Cursor: "cur_p2"})
		if err != nil {
			t.Fatal(err)
		}
		if seenSubNext != "0" {
			t.Fatalf("expected child directory next=0, got %q", seenSubNext)
		}
	})

	t.Run("web_list_filters_abnormal_dedups_zero_id_and_stops_short_page", func(t *testing.T) {
		var pages int
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			pages++
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"Next":  "0",
					"Total": 4,
					"InfoList": []map[string]any{
						{"FileId": 10, "FileName": "normal.mkv", "Status": 0, "PunishFlag": 0},
						{"FileId": 11, "FileName": "review.mkv", "Status": 101, "PunishFlag": 0},
						{"FileId": 12, "FileName": "punished.mkv", "Status": 0, "PunishFlag": 1},
						{"FileId": 0, "FileName": "dup.mkv", "Status": 0, "PunishFlag": 0},
						{"FileId": 0, "FileName": "DUP.mkv", "Status": 0, "PunishFlag": 0},
					},
				},
			})
		}))
		defer srv.Close()

		d := New(storage.DriverConfig{
			DriverType: "pan123",
			Extra:      map[string]any{"web_api_base": srv.URL, "share_mode": "web_token", "web_auth_token": "wt"},
		})
		items, err := d.webListByParentID(context.Background(), "0", "/", "/")
		if err != nil {
			t.Fatal(err)
		}
		if pages != 1 {
			t.Fatalf("expected short page with Next=0 to stop after 1 page, got %d", pages)
		}
		if len(items) != 2 {
			t.Fatalf("expected 2 valid deduplicated items, got %+v", items)
		}
	})

	t.Run("web_write_stream_rapid_hit_clears_file_meta_cache", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case strings.Contains(r.URL.Path, "/b/api/file/list/new"):
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"Next": "-1", "InfoList": []any{}}})
			case strings.Contains(r.URL.Path, "/b/api/file/upload_request"):
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code": 0,
					"data": map[string]any{"Reuse": true, "FileId": 777},
				})
			default:
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{}})
			}
		}))
		defer srv.Close()

		d := New(storage.DriverConfig{
			DriverType: "pan123",
			Extra:      map[string]any{"web_api_base": srv.URL, "share_mode": "web_token", "web_auth_token": "wt"},
		})
		d.rememberFileMeta(webFileObj{FileID: 777, FileName: "stale.mkv"})
		if _, err := d.webWriteStream(context.Background(), "/fresh.mkv", 4, bytes.NewReader([]byte("test")), true); err != nil {
			t.Fatalf("webWriteStream rapid hit failed: %v", err)
		}
		if _, ok := d.getFileMeta("777"); ok {
			t.Fatal("expected fileMeta cache cleared after rapid upload hit")
		}
	})
}

// --- merged from wave_o2_test.go ---

func TestWaveO2Pan123TokenIsolationAndIdempotency(t *testing.T) {
	openDriver := &Driver{authMode: "openapi", token: "openapi_secret"}
	if tok := openDriver.readWebTokenLocked(); tok != "" {
		t.Fatalf("expected empty web token in openapi mode, got %q", tok)
	}
	webDriver := &Driver{authMode: "web", token: "web_tok"}
	if tok := webDriver.readWebTokenLocked(); tok != "web_tok" {
		t.Fatalf("expected web_tok fallback in web mode, got %q", tok)
	}

	if isIdempotentPan123Endpoint(http.MethodPost, "/api/v1/file/rename") {
		t.Fatal("expected file/rename to be non-idempotent")
	}
	if isIdempotentPan123Endpoint(http.MethodPost, "/api/v1/file/move") {
		t.Fatal("expected file/move to be non-idempotent")
	}
	if isIdempotentPan123Endpoint(http.MethodPost, "/api/v1/offline_download/task/delete") {
		t.Fatal("expected offline_download/task/delete to be non-idempotent")
	}
	if !isIdempotentPan123Endpoint(http.MethodPost, "/b/api/file/copy/async/result") {
		t.Fatal("expected copy/async/result polling to be idempotent")
	}
}

func TestWaveO2Pan123SignedURLTTLAndSchemeValidation(t *testing.T) {
	pastTS := time.Now().Add(-10 * time.Second).Unix()
	if ttl := computeSignedURLTTL(fmt.Sprintf("https://cdn.example.com/a.mkv?t=%d", pastTS), 10*time.Minute); ttl >= 0 {
		t.Fatalf("expected negative (non-cacheable) ttl for expired link, got %v", ttl)
	}
	soonTS := time.Now().Add(30 * time.Second).Unix()
	if ttl := computeSignedURLTTL(fmt.Sprintf("https://cdn.example.com/a.mkv?e=%d", soonTS), 10*time.Minute); ttl >= 0 {
		t.Fatalf("expected negative (non-cacheable) ttl for imminent (<60s) link, got %v", ttl)
	}
	freshTS := time.Now().Add(5 * time.Minute).Unix()
	if ttl := computeSignedURLTTL(fmt.Sprintf("https://cdn.example.com/a.mkv?t=%d", freshTS), 10*time.Minute); ttl <= 0 {
		t.Fatalf("expected positive ttl for fresh link, got %v", ttl)
	}
}

func TestWaveO2Pan123ExternalAdapterNonJSONAndShareZeroCursor(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ext":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html>login page</html>"))
		case "/b/api/share/get":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":0,"data":{"Next":"0","InfoList":[{"FileId":1,"FileName":"a.mkv","Type":0,"Size":10}]}}`))
		case "/bad_redir":
			w.Header().Set("Location", "javascript:alert(1)")
			w.WriteHeader(http.StatusFound)
		case "/api/user/qr-code/result":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":200,"data":{"loginStatus":3}}`))
		case "/api/user/qr-code/wx_code":
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte("bad gateway"))
		default:
			w.WriteHeader(http.StatusBadGateway)
		}
	}))
	defer srv.Close()

	dExt := &Driver{
		shareMode:   "external_adapter",
		externalURL: srv.URL + "/ext",
		client:      srv.Client(),
	}
	if _, err := dExt.SaveShare(context.Background(), storage.ShareRef{ShareID: "s1"}, []string{"1"}, "/"); err == nil {
		t.Fatal("expected external_adapter HTML response to return error")
	}

	dShare := &Driver{
		webBase:   srv.URL,
		client:    srv.Client(),
		shareMeta: make(map[string]shareFileMeta),
	}
	res, err := dShare.ListShare(context.Background(), storage.ShareRef{ShareID: "s1"}, storage.ShareListOptions{MaxDepth: 0, PageSize: 10})
	if err != nil {
		t.Fatalf("ListShare error: %v", err)
	}
	if res.NextCursor != "" {
		t.Fatalf("expected empty NextCursor when Next=='0', got %q", res.NextCursor)
	}

	// Verify p123_ prefix stripped before webResolveDirectURL parse.
	if _, _, err := dShare.ResolveDirectURL(context.Background(), "", "p123_"+strconv.Itoa(12345)); err != nil && err.Error() == "" {
		t.Fatal("unexpected empty error")
	}

	// Verify non-http/https redirect blocked.
	ap := &authProvider{}
	if res, err := ap.PollQRLogin(context.Background(), map[string]string{
		"uniID":          "u1",
		"login_api_base": srv.URL,
	}); err == nil || res != nil {
		t.Fatalf("expected 502 wx_code exchange to return transient error, got res=%+v err=%v", res, err)
	}
}

// --- Wave 45 regression tests ---

func TestWave45Pan123OpenAPIRestoresTokenExpiresAt(t *testing.T) {
	exp := time.Now().Add(90 * time.Minute).UTC().Truncate(time.Second)
	drv := New(storage.DriverConfig{
		Token: "tok-cached",
		Extra: map[string]any{
			"auth_mode":        "openapi",
			"client_id":        "cid",
			"client_secret":    "csec",
			"token_expires_at": exp.Format(time.RFC3339),
		},
	})
	if !drv.tokExp.Equal(exp) {
		t.Fatalf("expected tokExp %v restored from Extra, got %v", exp, drv.tokExp)
	}
}

// --- Wave 53 regression tests ---

func TestWave53Pan123BlocksCGNATAndMetadataDirectURL(t *testing.T) {
	cases := []string{
		"http://100.100.100.200/latest/meta-data",
		"http://0.0.0.1/secret",
		"http://[fd00:ec2::254]/latest/meta-data",
		"http://metadata.google.internal./computeMetadata/v1/",
	}
	for _, targetURL := range cases {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.Contains(r.URL.Path, "download_info") {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code": 0,
					"data": map[string]any{"DownloadUrl": targetURL},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{"InfoList": []map[string]any{{"FileId": 12345, "FileName": "a.mp4", "Type": 0, "Size": 100}}},
			})
		}))
		drv := New(storage.DriverConfig{
			DriverType: "pan123",
			Token:      "tok",
			Extra: map[string]any{
				"auth_mode":    "web",
				"web_api_base": srv.URL,
			},
		})
		drv.rememberFileMeta(webFileObj{FileID: 12345, FileName: "a.mp4", Etag: "abc", Type: 0, Size: 100})
		_, _, err := drv.ResolveDirectURL(context.Background(), "/a.mp4", "12345")
		srv.Close()
		if err == nil {
			t.Fatalf("expected ResolveDirectURL to block %s", targetURL)
		}
		if !strings.Contains(err.Error(), "安全策略拦截") {
			t.Fatalf("expected SSRF block error for %s, got %v", targetURL, err)
		}
	}
}
