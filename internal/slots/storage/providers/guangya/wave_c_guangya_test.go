//go:build !no_guangya

package guangya

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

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
