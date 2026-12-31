//go:build !no_guangya

package guangya

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

func TestWave68GuangyaPaginationFailClosedPersistDirtyAndNoTempFile(t *testing.T) {
	var failPersist atomic.Bool
	failPersist.Store(true)
	var persistCalls atomic.Int32
	var dupPage atomic.Bool
	var renamed atomic.Bool
	var deletedOld atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/auth/token":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  "tok_rotated",
				"refresh_token": "ref_rotated",
				"expires_in":    3600,
			})
		case "/userres/v1/file/get_file_list":
			if dupPage.Load() {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code": 0,
					"data": map[string]any{
						"total": 200,
						"list": []map[string]any{
							{"fileId": "f1", "fileName": "dup.mkv", "fileSize": 10, "resType": 1},
						},
					},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"total": 1,
					"list": []map[string]any{
						{"fileId": "old_1", "fileName": "movie.mkv", "fileSize": 10, "resType": 1},
					},
				},
			})
		case "/nd.bizuserres.s/v1/get_res_center_token":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 156,
				"msg":  "上传已完成",
				"data": map[string]any{"taskId": "tk_rapid"},
			})
		case "/nd.bizuserres.s/v1/file/get_info_by_task_id":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{"status": 2, "fileId": "new_1"},
			})
		case "/nd.bizuserres.s/v1/file/delete_file":
			deletedOld.Store(true)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{"taskId": "tk_del"},
			})
		case "/nd.bizuserres.s/v1/get_task_status":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{"status": 2},
			})
		case "/nd.bizuserres.s/v1/file/rename":
			renamed.Store(true)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{}})
		}
	}))
	defer srv.Close()

	d := New(storage.DriverConfig{
		DriverType: "guangya",
		Token:      "tok_expired",
		Extra: map[string]any{
			"auth_mode":        "api_full",
			"api_base":         srv.URL,
			"account_base":     srv.URL,
			"refresh_token":    "ref_init",
			"token_expires_at": time.Now().Add(-time.Minute).Format(time.RFC3339),
			"allow_upload":     false,
		},
		OnTokenPersist: func(accessToken, refreshToken string, extraPatch map[string]any) error {
			persistCalls.Add(1)
			if failPersist.Load() {
				return errors.New("sqlite busy")
			}
			return nil
		},
	})

	// 1. persistDirty retries persistence on next ensureToken after transient DB failure.
	if _, err := d.ensureToken(context.Background()); err == nil {
		t.Fatal("expected refresh error when onPersist fails")
	}
	failPersist.Store(false)
	tok, err := d.ensureToken(context.Background())
	if err != nil || tok != "tok_rotated" || persistCalls.Load() < 2 {
		t.Fatalf("expected dirty persist flushed on next ensureToken, tok=%q calls=%d err=%v", tok, persistCalls.Load(), err)
	}

	// 2. EnsureDir blocks path traversal.
	if _, err := d.EnsureDir(context.Background(), "/a/../b"); err == nil {
		t.Fatal("expected EnsureDir to reject '..'")
	}

	// 3. Pagination returning all-duplicate items must fail closed instead of returning truncated list.
	dupPage.Store(true)
	if _, err := d.listByParentFullAPI(context.Background(), "", "/", "/"); err == nil {
		t.Fatal("expected listByParentFullAPI to fail closed on duplicate page")
	}
	dupPage.Store(false)

	// 4. CheckRapidUpload validates safe filename and supports Overwrite flow.
	if _, err := d.CheckRapidUpload(context.Background(), storage.RapidUploadProbe{
		Name: "bad/name.mkv", SizeByte: 10, MD5: "0123456789abcdef0123456789abcdef", DstDirRel: "/",
	}); err == nil {
		t.Fatal("expected CheckRapidUpload to reject illegal filename")
	}
	res, err := d.CheckRapidUpload(context.Background(), storage.RapidUploadProbe{
		Name:      "movie.mkv",
		SizeByte:  10,
		MD5:       "0123456789abcdef0123456789abcdef",
		DstDirRel: "/",
		Overwrite: true,
	})
	if err != nil || !res.Matched || !deletedOld.Load() || !renamed.Load() {
		t.Fatalf("expected overwrite rapid upload to delete old and rename new, res=%+v del=%v ren=%v err=%v", res, deletedOld.Load(), renamed.Load(), err)
	}

	// 5. allowUpload=false with non-*os.File reader must NOT create cirro-gy-up-* temp file.
	tmpDir := t.TempDir()
	t.Setenv("TMP", tmpDir)
	t.Setenv("TEMP", tmpDir)
	t.Setenv("TMPDIR", tmpDir)
	_, _ = d.WriteStream(context.Background(), "/nodisk.mkv", 10, strings.NewReader("0123456789"), false)
	ents, _ := os.ReadDir(tmpDir)
	for _, ent := range ents {
		if strings.HasPrefix(ent.Name(), "cirro-gy-up-") {
			t.Fatalf("unexpected temp file created when allowUpload=false: %s", filepath.Join(tmpDir, ent.Name()))
		}
	}
}
