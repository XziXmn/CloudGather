package storage

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestT15WebDAVAndOpenListScanIntegrity(t *testing.T) {
	t.Run("webdav20001MustError", func(t *testing.T) {
		var count atomic.Int32
		count.Store(20000)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(207)
			_, _ = fmt.Fprint(w, `<multistatus xmlns="DAV:">`)
			n := int(count.Load())
			for i := 0; i < n; i++ {
				_, _ = fmt.Fprintf(w, `<response><href>/sub/f%d.txt</href><propstat><prop><getcontentlength>1</getcontentlength></prop><status>HTTP/1.1 200 OK</status></propstat></response>`, i)
			}
			// Inject a non-child href that reverse proxies may return.
			_, _ = fmt.Fprint(w, `<response><href>/other/leak.mkv</href><propstat><prop><getcontentlength>1</getcontentlength></prop><status>HTTP/1.1 200 OK</status></propstat></response>`)
			_, _ = fmt.Fprint(w, `</multistatus>`)
		}))
		defer srv.Close()

		drv := NewWebDAVDriver(store.StorageConfig{Host: srv.URL, RootPath: "/"})
		rows, err := drv.List(context.Background(), "/sub")
		if err != nil {
			t.Fatalf("expected 20000 valid child entries to pass (non-child filtered), got err=%v", err)
		}
		if len(rows) != 20000 {
			t.Fatalf("expected 20000 entries (filtering /other/leak.mkv), got %d", len(rows))
		}
		count.Store(20001)
		if _, err := drv.List(context.Background(), "/sub"); err == nil {
			t.Fatalf("expected error when WebDAV returns 20001 entries (truncation guard)")
		}
	})

	t.Run("openlistRepeatedPageMustError", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, `{"code":200,"data":{"total":2,"content":[{"id":"a","name":"one.mkv","size":10}]}}`)
		}))
		defer srv.Close()
		drv := NewOpenListDriver(store.StorageConfig{Host: srv.URL, RootPath: "/"})
		rows, err := drv.List(context.Background(), "/")
		if err == nil && len(rows) < 2 {
			t.Fatalf("expected error on OpenList repeated incomplete page (total=2 got=%d)", len(rows))
		}
	})

	t.Run("openlistEarlyEmptyPageMustError", func(t *testing.T) {
		var page atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if page.Add(1) == 1 {
				_, _ = fmt.Fprint(w, `{"code":200,"data":{"total":2,"content":[{"id":"a","name":"one.mkv","size":10}]}}`)
				return
			}
			_, _ = fmt.Fprint(w, `{"code":200,"data":{"total":2,"content":[]}}`)
		}))
		defer srv.Close()
		drv := NewOpenListDriver(store.StorageConfig{Host: srv.URL, RootPath: "/"})
		if _, err := drv.List(context.Background(), "/"); err == nil {
			t.Fatalf("expected error on OpenList early empty page when total=2")
		}
	})
}

func TestT15SafeJoinAndMountMarkerAlias(t *testing.T) {
	root := t.TempDir()
	// NUL byte rejected on all platforms.
	if _, err := SafeJoin(root, "/a\x00b.mkv"); err == nil {
		t.Fatalf("expected SafeJoin to reject NUL byte")
	}
	if runtime.GOOS == "windows" {
		if _, err := SafeJoin(root, "/a.mkv::$DATA"); err == nil {
			t.Fatalf("expected SafeJoin to reject NTFS ADS colon on Windows")
		}
		if _, err := SafeJoin(root, "/sub:evil/a.mkv"); err == nil {
			t.Fatalf("expected SafeJoin to reject colon in path segment on Windows")
		}
	}

	// Symlink alias to directory containing mountFile MUST still be blocked by touchesMountMarker.
	realDir := filepath.Join(root, "real")
	_ = os.MkdirAll(realDir, 0o700)
	marker := filepath.Join(realDir, ".mount_ok")
	_ = os.WriteFile(marker, []byte("ok"), 0o600)
	aliasDir := filepath.Join(root, "alias")
	if err := os.Symlink(realDir, aliasDir); err != nil {
		t.Skipf("symlink creation unavailable in this environment: %v", err)
	}
	drv := NewLocalDriver(root, true, "/real/.mount_ok")
	if err := drv.Remove(context.Background(), []string{"/alias"}); err == nil {
		t.Fatalf("expected Remove via symlink alias containing mountFile to be blocked")
	}
	if _, err := drv.WriteStream(context.Background(), "/alias/.mount_ok", 3, strings.NewReader("bad"), true); err == nil {
		t.Fatalf("expected WriteStream via symlink alias over mountFile to be blocked")
	}
}
