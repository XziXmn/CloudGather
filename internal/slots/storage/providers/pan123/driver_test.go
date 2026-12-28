//go:build !no_pan123

package pan123

import (
	"context"
	"encoding/json"
	"errors"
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
			if body["etag"] == "md5_hit" {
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
		case "/api/file/copy/async":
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
	hit, err := d.CheckRapidUpload(context.Background(), storage.RapidUploadProbe{Name: "a.mkv", SizeByte: 100, MD5: "md5_hit", DstDirRel: "/"})
	if err != nil || !hit.Matched || hit.FileID != "777" {
		t.Fatalf("expected rapid hit, got %+v err=%v", hit, err)
	}
	miss, err := d.CheckRapidUpload(context.Background(), storage.RapidUploadProbe{Name: "b.mkv", SizeByte: 100, MD5: "md5_miss", DstDirRel: "/"})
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
