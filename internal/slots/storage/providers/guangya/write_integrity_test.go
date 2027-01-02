//go:build !no_guangya

package guangya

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

func TestT12GuangyaFullWriteIntegrity(t *testing.T) {
	var tokenHits atomic.Int32
	var listExists atomic.Bool
	listExists.Store(true)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/userres/v1/file/get_file_list":
			if listExists.Load() {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code": 0, "msg": "success",
					"data": map[string]any{
						"total": 1,
						"list":  []map[string]any{{"fileId": "f1", "fileName": "exists.mkv", "resType": 1, "fileSize": 8}},
					},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0, "msg": "success",
				"data": map[string]any{"total": 0, "list": []any{}},
			})
		case "/nd.bizuserres.s/v1/get_res_center_token":
			tokenHits.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 156, "msg": "instant", "data": map[string]any{"taskId": "tk1"}})
		case "/nd.bizuserres.s/v1/file/get_info_by_task_id":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"fileId": "new1"}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	d := New(storage.DriverConfig{
		DriverType: "guangya",
		Host:       srv.URL,
		Token:      "gy_tok",
		Extra: map[string]any{
			"auth_mode":    "api_full",
			"api_base":     srv.URL,
			"allow_upload": true,
		},
	})

	// 1. overwrite=false when file exists -> ErrAlreadyExists and NO upload token request.
	if _, err := d.WriteStream(context.Background(), "/exists.mkv", 5, strings.NewReader("hello"), false); !errors.Is(err, storage.ErrAlreadyExists) {
		t.Errorf("expected ErrAlreadyExists when overwrite=false on existing guangya file, got %v", err)
	}
	if tokenHits.Load() != 0 {
		t.Errorf("expected 0 upload token hits, got %d", tokenHits.Load())
	}

	// 2. Short read (declared=5, actual=2) -> ErrShortWrite and NO upload token request.
	listExists.Store(false)
	if _, err := d.WriteStream(context.Background(), "/short.mkv", 5, strings.NewReader("xx"), true); !errors.Is(err, storage.ErrShortWrite) {
		t.Errorf("expected ErrShortWrite on guangya short read, got %v", err)
	}
	if tokenHits.Load() != 0 {
		t.Errorf("expected 0 upload token hits on short read, got %d", tokenHits.Load())
	}

	// 3. size=0 empty stream succeeds.
	if ent, err := d.WriteStream(context.Background(), "/empty.txt", 0, strings.NewReader(""), true); err != nil || ent.SizeByte != 0 {
		t.Errorf("expected 0-byte guangya write success, got ent=%+v err=%v", ent, err)
	}
}
