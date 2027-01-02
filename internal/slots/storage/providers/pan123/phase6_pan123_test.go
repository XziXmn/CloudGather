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

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

func TestPan123_WebClientDuplicatePageAndZeroFileIDRejected(t *testing.T) {
	t.Run("partial_overlap_page_truncation", func(t *testing.T) {
		var listHits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/b/api/file/list/new" {
				t.Errorf("unexpected route hit: %s", r.URL.Path)
				http.NotFound(w, r)
				return
			}
			n := listHits.Add(1)
			info := make([]map[string]any, 0, 100)
			if n == 1 {
				for i := 1; i <= 100; i++ {
					info = append(info, map[string]any{"FileId": i, "FileName": fmt.Sprintf("f%d.mkv", i), "Size": 10, "Type": 0})
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code": 0,
					"data": map[string]any{"Next": "p2", "Total": 200, "InfoList": info},
				})
				return
			}
			// Page 2: 99 duplicates (2..100) + 1 new item (101) -> rawNewCount=1, rawFetched=101 < Total=200.
			for i := 2; i <= 101; i++ {
				info = append(info, map[string]any{"FileId": i, "FileName": fmt.Sprintf("f%d.mkv", i), "Size": 10, "Type": 0})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{"Next": "-1", "Total": 200, "InfoList": info},
			})
		}))
		defer srv.Close()

		d := New(storage.DriverConfig{
			DriverType: "pan123",
			Host:       srv.URL,
			Token:      "tok",
			Extra:      map[string]any{"auth_mode": "web", "web_api_base": srv.URL, "allow_upload": true},
		})
		_, err := d.List(context.Background(), "/")
		if listHits.Load() < 2 {
			t.Fatalf("expected >= 2 hits on /b/api/file/list/new, got %d", listHits.Load())
		}
		if err == nil || !strings.Contains(err.Error(), "101/200") {
			t.Fatalf("expected truncation error reporting 101/200, got %v", err)
		}
	})

	t.Run("zero_file_id_rapid_rejected", func(t *testing.T) {
		var listHits, uploadReqHits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/b/api/file/list/new":
				listHits.Add(1)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code": 0,
					"data": map[string]any{"Next": "-1", "Total": 0, "InfoList": []any{}},
				})
			case "/b/api/file/upload_request":
				uploadReqHits.Add(1)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code": 0,
					"data": map[string]any{"Reuse": true, "FileId": 0},
				})
			default:
				t.Errorf("unexpected route hit: %s", r.URL.Path)
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		d := New(storage.DriverConfig{
			DriverType: "pan123",
			Host:       srv.URL,
			Token:      "tok",
			Extra:      map[string]any{"auth_mode": "web", "web_api_base": srv.URL, "allow_upload": true},
		})
		_, err := d.WriteStream(context.Background(), "/bad.mkv", 4, strings.NewReader("data"), false)
		if uploadReqHits.Load() != 1 {
			t.Fatalf("expected /b/api/file/upload_request hit exactly once, got %d (listHits=%d)", uploadReqHits.Load(), listHits.Load())
		}
		if err == nil || !strings.Contains(strings.ToLower(err.Error()), "fileid") {
			t.Fatalf("expected error mentioning invalid FileId, got %v", err)
		}
	})
}
