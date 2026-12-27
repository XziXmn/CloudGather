package storage

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestLocalDriverTraversalAndMountGuard(t *testing.T) {
	root := t.TempDir()
	// Path traversal blocked
	if _, err := SafeJoin(root, "../../etc/passwd"); err == nil {
		t.Fatalf("expected traversal error")
	}
	// Anti-unmount guard blocks write/list when marker missing
	d := NewLocalDriver(root, true, ".mount_ok")
	if _, err := d.List(context.Background(), "/"); !errors.Is(err, ErrMountOffline) {
		t.Fatalf("expected ErrMountOffline, got %v", err)
	}
	if _, err := d.WriteStream(context.Background(), "/a.txt", 2, strings.NewReader("hi"), true); !errors.Is(err, ErrMountOffline) {
		t.Fatalf("write must fail when mount offline")
	}
	// Create marker -> succeeds
	if err := os.WriteFile(filepath.Join(root, ".mount_ok"), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := d.WriteStream(context.Background(), "/movies/Dune.mkv", 5, strings.NewReader("video"), true); err != nil {
		t.Fatalf("write failed: %v", err)
	}
	entries, err := d.List(context.Background(), "/movies")
	if err != nil || len(entries) != 1 || entries[0].Name != "Dune.mkv" {
		t.Fatalf("unexpected list: %+v err=%v", entries, err)
	}
	if err := d.Rename(context.Background(), "/movies/Dune.mkv", "Dune2.mkv"); err != nil {
		t.Fatalf("rename failed: %v", err)
	}
	if err := d.Rename(context.Background(), "/movies/Dune2.mkv", "../escape.mkv"); err == nil {
		t.Fatalf("rename traversal must fail")
	}
}

func TestOpenListMockDriver(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "raw-tok" {
			t.Errorf("expected raw token without Bearer, got %q", r.Header.Get("Authorization"))
		}
		if r.URL.Path == "/api/fs/list" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 200,
				"data": map[string]any{"content": []map[string]any{{"id": "123", "name": "Film.mkv", "size": 1024, "is_dir": false}}},
			})
			return
		}
		if r.URL.Path == "/api/fs/get" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 200,
				"data": map[string]any{"raw_url": "https://cdn.example/Film.mkv"},
			})
			return
		}
		w.WriteHeader(404)
	}))
	defer srv.Close()

	d := NewOpenListDriver(store.StorageConfig{Host: srv.URL, Token: "raw-tok", RootPath: "/"})
	items, err := d.List(context.Background(), "/")
	if err != nil || len(items) != 1 || items[0].FileID != "123" {
		t.Fatalf("openlist list failed: %+v err=%v", items, err)
	}
	u, _, err := d.ResolveDirectURL(context.Background(), "/Film.mkv", "123")
	if err != nil || u != "https://cdn.example/Film.mkv" {
		t.Fatalf("openlist direct url failed: %s err=%v", u, err)
	}
}

func TestCloudDriversAndDirectoryResolution(t *testing.T) {
	drivers := ListDrivers()
	if len(drivers) != 13 {
		t.Fatalf("expected 13 SmartStrm drivers, got %d", len(drivers))
	}
	if !IsReadOnlyDriver("guangya") || !IsReadOnlyDriver("quark_tv") || !IsReadOnlyDriver("ani") {
		t.Fatalf("expected guangya/quark_tv/ani to be marked read-only")
	}

	// Pan123Driver recursive directory ID resolution: /Movies/2026
	p123Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pid := r.URL.Query().Get("parentFileId")
		switch pid {
		case "0":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"lastFileId": -1, "fileList": []map[string]any{{"fileId": 11, "filename": "Movies", "type": 1}}}})
		case "11":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"lastFileId": -1, "fileList": []map[string]any{{"fileId": 22, "filename": "2026", "type": 1}}}})
		case "22":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"lastFileId": -1, "fileList": []map[string]any{{"fileId": 33, "filename": "Dune.mkv", "type": 0, "size": 2048}}}})
		default:
			w.WriteHeader(404)
		}
	}))
	defer p123Srv.Close()
	p123 := NewPan123Driver(store.StorageConfig{Host: p123Srv.URL, Token: "tok", RootPath: "/"})
	items, err := p123.List(context.Background(), "/Movies/2026")
	if err != nil || len(items) != 1 || items[0].Name != "Dune.mkv" || items[0].FileID != "33" {
		t.Fatalf("pan123 recursive list failed: %+v err=%v", items, err)
	}

	// WebDAV proxy mode resolves 302 CDN Location without following redirect.
	wdSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.Header().Set("Location", "https://cdn.dav.example/real.mkv")
			w.WriteHeader(http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer wdSrv.Close()
	wd := NewWebDAVDriver(store.StorageConfig{Host: wdSrv.URL, RootPath: "/", Extra: map[string]any{"strm_mode": "proxy"}})
	cdnURL, _, err := wd.ResolveDirectURL(context.Background(), "/real.mkv", "")
	if err != nil || cdnURL != "https://cdn.dav.example/real.mkv" {
		t.Fatalf("webdav proxy resolve failed: %s err=%v", cdnURL, err)
	}

	// Pan115Driver rejects missing directory when API silently returns root path.
	p115Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"state": true,
			"path":  []map[string]any{{"cid": "0"}},
			"data":  []map[string]any{},
		})
	}))
	defer p115Srv.Close()
	p115 := NewPan115Driver(store.StorageConfig{Host: p115Srv.URL, Token: "tok"})
	if _, err := p115.List(context.Background(), "/999999"); err == nil {
		t.Fatalf("expected 115open missing-dir guard to return error")
	}

	// AuthSessionManager creates and polls QR session cleanly.
	mgr := NewAuthSessionManager()
	sess := mgr.Start("pan115", "我的115")
	if sess.ID == "" || sess.Status != "pending" {
		t.Fatalf("unexpected QR session: %+v", sess)
	}
	polled, ok := mgr.Poll(sess.ID)
	if !ok || polled.ID != sess.ID {
		t.Fatalf("poll QR session failed: ok=%v", ok)
	}
}
