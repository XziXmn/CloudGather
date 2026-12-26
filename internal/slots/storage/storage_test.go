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
