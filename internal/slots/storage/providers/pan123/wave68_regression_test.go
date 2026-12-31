//go:build !no_pan123

package pan123

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

func TestWave68Pan123StrictIDsFlexInt64DirectURLAndShareTask(t *testing.T) {
	// 1. flexInt64 rejects malformed non-empty strings instead of silently returning 0.
	var fi flexInt64
	if err := json.Unmarshal([]byte(`"not-a-number"`), &fi); err == nil {
		t.Fatal("expected flexInt64 to reject invalid string")
	}
	if _, err := parsePan123FileID("abc"); err == nil {
		t.Fatal("expected parsePan123FileID to reject non-numeric ID")
	}
	if _, err := parsePan123FileID("0"); err == nil {
		t.Fatal("expected parsePan123FileID to reject root ID 0")
	}
	if id, err := parsePan123DirID("0"); err != nil || id != 0 {
		t.Fatalf("expected parsePan123DirID('0')==0, got %d err=%v", id, err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(r.URL.Path, "/api/v1/file/download_info"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{"downloadUrl": "http://169.254.169.254/latest/meta-data"},
			})
		case strings.Contains(r.URL.Path, "/b/api/file/copy/async/result"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{"status": 0},
			})
		case strings.Contains(r.URL.Path, "/b/api/file/copy/async"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{"task_id": 0},
			})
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

	// 2. OpenAPI ResolveDirectURL blocks cloud metadata URL; EnsureDir blocks '..'.
	dOpen := New(storage.DriverConfig{
		DriverType: "pan123",
		Host:       srv.URL,
		Token:      "tok",
		Extra:      map[string]any{"auth_mode": "openapi"},
	})
	if _, err := dOpen.EnsureDir(context.Background(), "/a/../b"); err == nil {
		t.Fatal("expected EnsureDir to reject '..'")
	}
	if _, _, err := dOpen.ResolveDirectURL(context.Background(), "", "12345"); err == nil {
		t.Fatal("expected OpenAPI ResolveDirectURL to block metadata URL")
	}

	// 3. external_adapter rejects metadata URL.
	dExt := New(storage.DriverConfig{
		DriverType: "pan123",
		Token:      "tok",
		Extra: map[string]any{
			"share_mode":         "external_adapter",
			"external_share_url": "http://metadata.azure.com/save",
		},
	})
	if _, err := dExt.SaveShare(context.Background(), storage.ShareRef{ShareID: "s1"}, []string{"1"}, "/"); err == nil {
		t.Fatal("expected external_adapter SaveShare to reject metadata URL")
	}

	// 4. SaveShare ignores task_id=0 and rejects missing share metadata; allowUpload=false writes no temp file.
	dWeb := New(storage.DriverConfig{
		DriverType: "pan123",
		Token:      "wtok",
		Extra: map[string]any{
			"auth_mode":      "web",
			"web_api_base":   srv.URL,
			"web_auth_token": "wtok",
			"allow_upload":   false,
		},
	})
	if _, err := dWeb.SaveShare(context.Background(), storage.ShareRef{ShareID: "s1"}, []string{"999"}, "/"); err == nil {
		t.Fatal("expected SaveShare to reject missing share file metadata")
	}
	dWeb.shareMeta["s1|999"] = shareFileMeta{FileName: "ep01.mkv", Etag: "abc", Size: 10}
	res, err := dWeb.SaveShare(context.Background(), storage.ShareRef{ShareID: "s1"}, []string{"999"}, "/")
	if err != nil || res.TaskID != "" || res.SavedCount != 1 {
		t.Fatalf("expected task_id=0 filtered cleanly, res=%+v err=%v", res, err)
	}

	tmpDir := t.TempDir()
	t.Setenv("TMP", tmpDir)
	t.Setenv("TEMP", tmpDir)
	t.Setenv("TMPDIR", tmpDir)
	if _, err := dWeb.WriteStream(context.Background(), "/nodisk.mkv", 5, strings.NewReader("hello"), true); err != nil {
		t.Fatalf("expected allowUpload=false rapid hit to succeed without temp file: %v", err)
	}
	ents, _ := os.ReadDir(tmpDir)
	for _, ent := range ents {
		if strings.HasPrefix(ent.Name(), "cirro-p123-up-") {
			t.Fatalf("unexpected temp file created when allowUpload=false: %s", filepath.Join(tmpDir, ent.Name()))
		}
	}
}
