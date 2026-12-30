//go:build !no_pan123

package pan123

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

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
