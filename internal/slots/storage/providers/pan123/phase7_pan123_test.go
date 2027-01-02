package pan123

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

func TestPan123_OverlapPageRawNewCountAndUploadPartETag(t *testing.T) {
	t.Run("overlap_page_truncation", func(t *testing.T) {
		var listHits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/b/api/file/list/new" {
				http.NotFound(w, r)
				return
			}
			n := listHits.Add(1)
			info := make([]map[string]any, 0, 100)
			if n == 1 {
				for i := 1; i <= 100; i++ {
					info = append(info, map[string]any{"FileId": i, "FileName": fmt.Sprintf("f%d.mkv", i), "Size": 10, "Type": 0, "Etag": "abcd"})
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"Next": "p2", "Total": 200, "InfoList": info}})
				return
			}
			for i := 2; i <= 101; i++ {
				info = append(info, map[string]any{"FileId": i, "FileName": fmt.Sprintf("f%d.mkv", i), "Size": 10, "Type": 0, "Etag": "abcd"})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"Next": "-1", "Total": 200, "InfoList": info}})
		}))
		defer srv.Close()

		d := New(storage.DriverConfig{
			DriverType: "pan123",
			Host:       srv.URL,
			Token:      "tok",
			Extra:      map[string]any{"auth_mode": "web", "web_api_base": srv.URL},
		})
		_, err := d.List(context.Background(), "/")
		if listHits.Load() < 2 {
			t.Fatalf("expected >= 2 hits on /b/api/file/list/new, got %d", listHits.Load())
		}
		if err == nil || !strings.Contains(err.Error(), "101/200") {
			t.Fatalf("expected truncation error 101/200, got %v", err)
		}
	})

	for _, tc := range []struct {
		name string
		etag string
	}{
		{name: "missing_etag", etag: ""},
		{name: "wrong_etag", etag: `"` + strings.Repeat("f", 32) + `"`},
	} {
		t.Run("upload_part_"+tc.name, func(t *testing.T) {
			var s3Hits atomic.Int32
			var srvURL string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/b/api/file/list/new":
					_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"Next": "-1", "InfoList": []any{}}})
				case "/b/api/file/upload_request":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"code": 0,
						"data": map[string]any{"FileId": 600, "Reuse": false, "Key": "k", "Bucket": "b", "UploadId": "u1", "StorageNode": "n1", "SliceSize": 1024},
					})
				case "/b/api/file/s3_upload_object/auth":
					_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"presignedUrls": map[string]string{"1": srvURL + "/s3"}}})
				case "/s3":
					s3Hits.Add(1)
					_, _ = io.Copy(io.Discard, r.Body)
					if tc.etag != "" {
						w.Header().Set("ETag", tc.etag)
					}
					w.WriteHeader(http.StatusOK)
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
			_, err := d.WriteStream(context.Background(), "/bad.mkv", 4, strings.NewReader("data"), true)
			if s3Hits.Load() == 0 {
				t.Fatal("expected S3 PUT hit")
			}
			if err == nil || !strings.Contains(strings.ToUpper(err.Error()), "ETAG") {
				t.Fatalf("expected ETag validation error for %s, got %v", tc.name, err)
			}
		})
	}

	t.Run("list_sets_hash_alg_md5_and_valid_etag_passes", func(t *testing.T) {
		var srvURL string
		data := "good"
		sum := md5.Sum([]byte(data))
		goodETag := hex.EncodeToString(sum[:])
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/b/api/file/list/new":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code": 0,
					"data": map[string]any{"Next": "-1", "Total": 1, "InfoList": []map[string]any{{"FileId": 1, "FileName": "a.mkv", "Size": 4, "Type": 0, "Etag": goodETag}}},
				})
			case "/b/api/file/upload_request":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code": 0,
					"data": map[string]any{"FileId": 601, "Reuse": false, "Key": "k", "Bucket": "b", "UploadId": "u1", "StorageNode": "n1", "SliceSize": 1024},
				})
			case "/b/api/file/s3_upload_object/auth":
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"presignedUrls": map[string]string{"1": srvURL + "/s3"}}})
			case "/s3":
				b, _ := io.ReadAll(r.Body)
				s := md5.Sum(b)
				w.Header().Set("ETag", `"`+hex.EncodeToString(s[:])+`"`)
				w.WriteHeader(http.StatusOK)
			case "/b/api/file/upload_complete/v2":
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"completed": true, "file_info": map[string]any{"FileId": 601}}})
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
		items, err := d.List(context.Background(), "/")
		if err != nil || len(items) != 1 || items[0].HashAlg != "md5" {
			t.Fatalf("expected List HashAlg=md5, got items=%+v err=%v", items, err)
		}
		if _, err := d.WriteStream(context.Background(), "/good.mkv", int64(len(data)), strings.NewReader(data), true); err != nil {
			t.Fatalf("expected valid ETag upload to pass, got %v", err)
		}
	})
}
