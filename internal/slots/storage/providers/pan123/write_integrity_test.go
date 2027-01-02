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

func TestT12Pan123WebWriteIntegrity(t *testing.T) {
	var uploadReqHits atomic.Int32
	var listExists atomic.Bool
	listExists.Store(true)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/b/api/file/list/new":
			if listExists.Load() {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code": 0,
					"data": map[string]any{
						"Next": "-1",
						"InfoList": []map[string]any{
							{"FileId": 200, "FileName": "exists.mkv", "Type": 0, "Size": 8, "Etag": "etag200"},
						},
					},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{"Next": "-1", "InfoList": []any{}},
			})
		case "/b/api/file/upload_request":
			uploadReqHits.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{"Reuse": true, "FileId": 999},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	d := New(storage.DriverConfig{
		DriverType: "pan123",
		Host:       srv.URL,
		Extra: map[string]any{
			"web_api_base":   srv.URL,
			"web_auth_token": "tok_demo",
			"allow_upload":   true,
		},
	})

	// 1. overwrite=false when file exists -> ErrAlreadyExists and NO upload_request.
	if _, err := d.WriteStream(context.Background(), "/exists.mkv", 5, strings.NewReader("hello"), false); !errors.Is(err, storage.ErrAlreadyExists) {
		t.Errorf("expected ErrAlreadyExists when overwrite=false on existing pan123 file, got %v", err)
	}
	if uploadReqHits.Load() != 0 {
		t.Errorf("expected 0 upload_request hits, got %d", uploadReqHits.Load())
	}

	// 2. Short read (declared=5, actual=2) -> ErrShortWrite and NO upload_request.
	listExists.Store(false)
	if _, err := d.WriteStream(context.Background(), "/short.mkv", 5, strings.NewReader("xx"), true); !errors.Is(err, storage.ErrShortWrite) {
		t.Errorf("expected ErrShortWrite on pan123 short read, got %v", err)
	}
	if uploadReqHits.Load() != 0 {
		t.Errorf("expected 0 upload_request hits on short read, got %d", uploadReqHits.Load())
	}

	// 3. size=0 empty stream succeeds.
	if ent, err := d.WriteStream(context.Background(), "/empty.txt", 0, strings.NewReader(""), true); err != nil || ent.SizeByte != 0 {
		t.Errorf("expected 0-byte pan123 write success, got ent=%+v err=%v", ent, err)
	}
}
