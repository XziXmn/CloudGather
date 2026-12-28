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
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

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
