//go:build !no_pan123

package pan123

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

func TestRound14ARapidOverwriteDuplicateFlag(t *testing.T) {
	var lastDup atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/b/api/file/upload_request" {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if d, ok := body["duplicate"].(float64); ok {
				lastDup.Store(int32(d))
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"Reuse": true, "FileId": 88}})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	d := New(storage.DriverConfig{
		DriverType: "pan123", Token: "tok",
		Extra: map[string]any{"auth_mode": "web", "web_api_base": srv.URL},
	})
	if _, err := d.CheckRapidUpload(context.Background(), storage.RapidUploadProbe{
		Name: "a.mkv", SizeByte: 100, MD5: "0123456789abcdef0123456789abcdef", DstDirRel: "/", Overwrite: false,
	}); err != nil || lastDup.Load() != 1 {
		t.Fatalf("expected duplicate=1 when Overwrite=false, got %d err=%v", lastDup.Load(), err)
	}
	if _, err := d.CheckRapidUpload(context.Background(), storage.RapidUploadProbe{
		Name: "a.mkv", SizeByte: 100, MD5: "0123456789abcdef0123456789abcdef", DstDirRel: "/", Overwrite: true,
	}); err != nil || lastDup.Load() != 2 {
		t.Fatalf("expected duplicate=2 when Overwrite=true, got %d err=%v", lastDup.Load(), err)
	}
}
