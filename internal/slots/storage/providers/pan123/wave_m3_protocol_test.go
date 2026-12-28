//go:build !no_pan123

package pan123

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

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
					"Total": 5,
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
