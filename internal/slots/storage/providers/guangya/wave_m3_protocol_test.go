//go:build !no_guangya

package guangya

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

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

		d := New(storage.DriverConfig{DriverType: "guangya"})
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
