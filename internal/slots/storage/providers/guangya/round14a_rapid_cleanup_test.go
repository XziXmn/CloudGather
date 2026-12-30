//go:build !no_guangya

package guangya

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

func TestRound14ARapidCleanupAndSanitizeNameLength(t *testing.T) {
	// 1. SanitizeSensitiveName caps UTF-8 byte length <= 255 while preserving extension.
	longName := strings.Repeat("电影标题", 60) + ".mkv"
	safe := SanitizeSensitiveName(longName)
	if len(safe) > 255 || !strings.HasSuffix(safe, ".mkv") {
		t.Fatalf("expected safe name <=255 bytes ending in .mkv, got len=%d name=%q", len(safe), safe)
	}

	// 2. code=156 with empty fileId cleans up zombie upload task.
	var deleteUploadHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/nd.bizuserres.s/v1/get_res_center_token":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 156, "msg": "exists", "data": map[string]any{"taskId": "tk_z"}})
		case "/nd.bizuserres.s/v1/file/get_info_by_task_id":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 500, "msg": "err"})
		case "/nd.bizuserres.s/v1/file/delete_upload_task":
			deleteUploadHits.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	d := New(storage.DriverConfig{
		DriverType: "guangya", Token: "tok",
		Extra: map[string]any{"auth_mode": "api_full", "api_base": srv.URL},
	})
	if _, err := d.CheckRapidUpload(context.Background(), storage.RapidUploadProbe{
		Name: "a.mkv", SizeByte: 100, MD5: "0123456789abcdef0123456789abcdef", DstDirRel: "/",
	}); err == nil {
		t.Fatal("expected error when rapid upload returns empty fileId")
	}
	if deleteUploadHits.Load() != 1 {
		t.Fatalf("expected cleanupRapidTask called once, got %d", deleteUploadHits.Load())
	}
}
