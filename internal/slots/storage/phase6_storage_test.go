package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestRemoteWriteStream_FailedUploadNeverDeletesFinalPath(t *testing.T) {
	t.Run("webdav", func(t *testing.T) {
		var mu sync.Mutex
		var deleted []string
		files := map[string]string{"/Review.mkv": "concurrent-winner"}

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p := path.Clean("/" + strings.TrimPrefix(r.URL.Path, "/"))
			switch r.Method {
			case "PROPFIND":
				mu.Lock()
				body, ok := files[p]
				mu.Unlock()
				if !ok {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				w.Header().Set("Content-Type", "application/xml")
				w.WriteHeader(http.StatusMultiStatus)
				_, _ = fmt.Fprintf(w, `<multistatus xmlns="DAV:"><response><href>%s</href><propstat><prop><getcontentlength>%d</getcontentlength></prop><status>HTTP/1.1 200 OK</status></propstat></response></multistatus>`, p, len(body))
			case http.MethodPut:
				_, _ = io.ReadAll(r.Body)
				mu.Lock()
				files[p] = "partial"
				mu.Unlock()
				w.WriteHeader(http.StatusCreated)
			case http.MethodDelete:
				mu.Lock()
				deleted = append(deleted, p)
				delete(files, p)
				mu.Unlock()
				w.WriteHeader(http.StatusNoContent)
			default:
				w.WriteHeader(http.StatusMethodNotAllowed)
			}
		}))
		defer srv.Close()

		wd := NewWebDAVDriver(store.StorageConfig{Host: srv.URL, RootPath: "/", TimeoutSec: 5})
		// Declared 5, actual 8 -> oversized stream fails; must delete ONLY temp file, NEVER /Review.mkv.
		_, err := wd.WriteStream(context.Background(), "/Review.mkv", 5, strings.NewReader("12345678"), true)
		if !errors.Is(err, ErrShortWrite) {
			t.Fatalf("expected ErrShortWrite, got %v", err)
		}
		mu.Lock()
		defer mu.Unlock()
		if files["/Review.mkv"] != "concurrent-winner" {
			t.Fatalf("final file was clobbered or deleted: %+v", files)
		}
		for _, dp := range deleted {
			if dp == "/Review.mkv" {
				t.Fatalf("must NEVER delete final path /Review.mkv, deleted=%v", deleted)
			}
		}
		if len(deleted) != 1 || !strings.Contains(deleted[0], ".cirro-up-") {
			t.Fatalf("expected exactly 1 temp file deletion, got %v", deleted)
		}
	})

	t.Run("openlist", func(t *testing.T) {
		var mu sync.Mutex
		var deleted []string
		files := map[string]string{"/Review.mkv": "concurrent-winner"}

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/fs/get":
				var req struct{ Path string `json:"path"` }
				_ = json.NewDecoder(r.Body).Decode(&req)
				mu.Lock()
				body, ok := files[req.Path]
				mu.Unlock()
				if !ok {
					_ = json.NewEncoder(w).Encode(map[string]any{"code": 404, "message": "not found"})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "data": map[string]any{"id": "f1", "name": path.Base(req.Path), "size": len(body), "is_dir": false}})
			case "/api/fs/put":
				fp, _ := url.PathUnescape(r.Header.Get("File-Path"))
				raw, _ := io.ReadAll(r.Body)
				mu.Lock()
				files[fp] = string(raw)
				mu.Unlock()
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "message": "ok"})
			case "/api/fs/remove":
				var req struct {
					Dir   string   `json:"dir"`
					Names []string `json:"names"`
				}
				_ = json.NewDecoder(r.Body).Decode(&req)
				mu.Lock()
				for _, n := range req.Names {
					full := path.Clean(path.Join(req.Dir, n))
					deleted = append(deleted, full)
					delete(files, full)
				}
				mu.Unlock()
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "message": "ok"})
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		od := NewOpenListDriver(store.StorageConfig{Host: srv.URL, RootPath: "/", Token: "tok", TimeoutSec: 5})
		_, err := od.WriteStream(context.Background(), "/Review.mkv", 5, strings.NewReader("12345678"), true)
		if !errors.Is(err, ErrShortWrite) {
			t.Fatalf("expected ErrShortWrite, got %v", err)
		}
		mu.Lock()
		defer mu.Unlock()
		if files["/Review.mkv"] != "concurrent-winner" {
			t.Fatalf("final file was clobbered: %+v", files)
		}
		if len(deleted) != 1 || !strings.Contains(deleted[0], ".cirro-up-") {
			t.Fatalf("expected only temp file deleted, got %v", deleted)
		}
	})
}

func TestOpenListProtocolV2_RenameCommitConflictAndBackupRollback(t *testing.T) {
	type node struct {
		content string
		id      string
	}
	var mu sync.Mutex
	files := map[string]node{}
	var raceCreateBeforeRename atomic.Bool
	var failRename atomic.Bool
	var disableRename atomic.Bool
	var idSeq atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/fs/get":
			var req struct{ Path string `json:"path"` }
			_ = json.NewDecoder(r.Body).Decode(&req)
			mu.Lock()
			n, ok := files[req.Path]
			mu.Unlock()
			if !ok {
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 404, "message": "object not found"})
				return
			}
			sum := sha256.Sum256([]byte(n.content))
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 200,
				"data": map[string]any{
					"id":        n.id,
					"name":      path.Base(req.Path),
					"size":      len(n.content),
					"is_dir":    false,
					"hash_info": map[string]string{"sha256": hex.EncodeToString(sum[:])},
				},
			})
		case "/api/fs/put":
			fp, _ := url.PathUnescape(r.Header.Get("File-Path"))
			raw, _ := io.ReadAll(r.Body)
			mu.Lock()
			files[fp] = node{content: string(raw), id: fmt.Sprintf("id-%d", idSeq.Add(1))}
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "message": "ok"})
		case "/api/fs/rename":
			if disableRename.Load() {
				http.NotFound(w, r)
				return
			}
			var req struct {
				Path string `json:"path"`
				Name string `json:"name"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			dst := path.Clean(path.Join(path.Dir(req.Path), req.Name))
			if raceCreateBeforeRename.CompareAndSwap(true, false) {
				mu.Lock()
				files[dst] = node{content: "other-writer", id: "id-other"}
				mu.Unlock()
			}
			if failRename.Load() && strings.Contains(req.Path, ".cirro-up-") {
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 500, "message": "rename failed"})
				return
			}
			mu.Lock()
			if _, exists := files[dst]; exists {
				mu.Unlock()
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 409, "message": "file already exists"})
				return
			}
			n, ok := files[req.Path]
			if !ok {
				mu.Unlock()
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 404, "message": "source missing"})
				return
			}
			files[dst] = n
			delete(files, req.Path)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "message": "ok"})
		case "/api/fs/remove":
			var req struct {
				Dir   string   `json:"dir"`
				Names []string `json:"names"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			mu.Lock()
			for _, name := range req.Names {
				delete(files, path.Clean(path.Join(req.Dir, name)))
			}
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "message": "ok"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	od := NewOpenListDriver(store.StorageConfig{Host: srv.URL, RootPath: "/", Token: "tok", TimeoutSec: 5})

	// 1. Valid temp upload + rename commit returns sha256 HashAlg.
	ent, err := od.WriteStream(context.Background(), "/a.mkv", 5, strings.NewReader("hello"), false)
	if err != nil {
		t.Fatalf("valid commit failed: %v", err)
	}
	wantSum := sha256.Sum256([]byte("hello"))
	if ent.HashAlg != "sha256" || !strings.EqualFold(ent.Hash, hex.EncodeToString(wantSum[:])) {
		t.Fatalf("expected sha256 hash proof, got %+v", ent)
	}

	// 2. Race: another client creates target between Stat and Rename -> ErrAlreadyExists, target intact.
	raceCreateBeforeRename.Store(true)
	_, err = od.WriteStream(context.Background(), "/race.mkv", 4, strings.NewReader("mine"), false)
	if !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("expected ErrAlreadyExists on race, got %v", err)
	}
	mu.Lock()
	if got := files["/race.mkv"].content; got != "other-writer" {
		mu.Unlock()
		t.Fatalf("concurrent target corrupted: %q", got)
	}
	mu.Unlock()

	// 3. Overwrite=true rename failure rolls back backup and keeps original intact.
	failRename.Store(true)
	_, err = od.WriteStream(context.Background(), "/a.mkv", 3, strings.NewReader("new"), true)
	if err == nil {
		t.Fatal("expected error when rename fails during overwrite")
	}
	failRename.Store(false)
	mu.Lock()
	if got := files["/a.mkv"].content; got != "hello" {
		mu.Unlock()
		t.Fatalf("original intact file lost on overwrite failure: %q", got)
	}
	mu.Unlock()

	// 4. Backend without /api/fs/rename fails safely and leaves no leftover target.
	disableRename.Store(true)
	if _, err := od.WriteStream(context.Background(), "/norename.mkv", 3, strings.NewReader("abc"), false); err == nil {
		t.Fatal("expected failure when backend does not support rename")
	}
	mu.Lock()
	if _, exists := files["/norename.mkv"]; exists {
		mu.Unlock()
		t.Fatal("must not leave target file when rename unsupported")
	}
	mu.Unlock()
}

func TestRemoteWriteStream_OverwriteFailurePreservesOriginal(t *testing.T) {
	mu := sync.Mutex{}
	files := map[string]string{"/intact.bin": "ORIGINAL-DATA"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := path.Clean("/" + strings.TrimPrefix(r.URL.Path, "/"))
		switch r.Method {
		case "PROPFIND":
			mu.Lock()
			body, ok := files[p]
			mu.Unlock()
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusMultiStatus)
			_, _ = fmt.Fprintf(w, `<multistatus xmlns="DAV:"><response><href>%s</href><propstat><prop><getcontentlength>%d</getcontentlength></prop><status>HTTP/1.1 200 OK</status></propstat></response></multistatus>`, p, len(body))
		case http.MethodPut:
			raw, _ := io.ReadAll(r.Body)
			mu.Lock()
			files[p] = string(raw)
			mu.Unlock()
			w.WriteHeader(http.StatusCreated)
		case http.MethodDelete:
			mu.Lock()
			delete(files, p)
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer srv.Close()

	wd := NewWebDAVDriver(store.StorageConfig{Host: srv.URL, RootPath: "/", TimeoutSec: 5})
	if _, err := wd.WriteStream(context.Background(), "/intact.bin", 10, strings.NewReader("short"), true); !errors.Is(err, ErrShortWrite) {
		t.Fatalf("expected ErrShortWrite, got %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if files["/intact.bin"] != "ORIGINAL-DATA" {
		t.Fatalf("overwrite failure corrupted original file: %q", files["/intact.bin"])
	}
}

func TestOpenList_HTMLAndEmptyResponseRejected(t *testing.T) {
	var body atomic.Value
	body.Store("<html>gateway error</html>")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/fs/get":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 404, "message": "not found"})
		case "/api/fs/put", "/api/fs/mkdir", "/api/fs/remove":
			_, _ = io.WriteString(w, body.Load().(string))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	od := NewOpenListDriver(store.StorageConfig{Host: srv.URL, RootPath: "/", Token: "tok", TimeoutSec: 5})
	for _, payload := range []string{"<html>gateway error</html>", "", "{}"} {
		body.Store(payload)
		if _, err := od.WriteStream(context.Background(), "/x.mkv", 3, strings.NewReader("abc"), false); err == nil {
			t.Fatalf("WriteStream must reject payload %q", payload)
		}
		if err := od.Mkdir(context.Background(), "/dir"); err == nil {
			t.Fatalf("Mkdir must reject payload %q", payload)
		}
		if err := od.Remove(context.Background(), []string{"/x.mkv"}); err == nil {
			t.Fatalf("Remove must reject payload %q", payload)
		}
	}
}

func TestRemoteSSRF_PublicOpenListBlocks302ToLoopbackAndMetadata(t *testing.T) {
	if isPrivateOrLoopbackHost("http://169.254.169.254/latest/meta-data/") {
		t.Fatal("169.254.169.254 link-local metadata must NEVER be treated as allowed private host")
	}
	if !isPrivateOrLoopbackHost("http://127.0.0.1:8080") {
		t.Fatal("127.0.0.1 must be detected as loopback")
	}
	check := safeRedirectCheckFor(false)
	for _, target := range []string{"http://127.0.0.1:8086/api/v2/settings", "http://169.254.169.254/latest/meta-data/", "http://10.0.0.1/secret"} {
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, target, nil)
		if err := check(req, []*http.Request{}); err == nil {
			t.Fatalf("public redirect check must block %s", target)
		}
	}
	// Cross-origin redirect must strip Authorization and Cookie headers even when allowPrivate=true.
	allowCheck := safeRedirectCheckFor(true)
	origReq, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://127.0.0.1:5244/d/a.mkv", nil)
	nextReq, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://192.168.1.5:8080/a.mkv", nil)
	nextReq.Header.Set("Authorization", "Bearer secret")
	nextReq.Header.Set("Cookie", "sid=abc")
	if err := allowCheck(nextReq, []*http.Request{origReq}); err != nil {
		t.Fatalf("unexpected error for private LAN redirect: %v", err)
	}
	if nextReq.Header.Get("Authorization") != "" || nextReq.Header.Get("Cookie") != "" {
		t.Fatal("cross-origin redirect must strip Authorization and Cookie headers")
	}
}

func TestRemoteList_404IsErrNotExistAndRejectsTraversalName(t *testing.T) {
	t.Run("openlist", func(t *testing.T) {
		var mode atomic.Value
		mode.Store("404")
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/fs/list" {
				if mode.Load().(string) == "404" {
					_ = json.NewEncoder(w).Encode(map[string]any{"code": 404, "message": "not found"})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code": 200,
					"data": map[string]any{
						"total": 0,
						"content": []map[string]any{
							{"id": "1", "name": "../evil.mkv", "size": 10, "is_dir": false},
							{"id": "2", "name": "a/b.mkv", "size": 10, "is_dir": false},
							{"id": "3", "name": "good.mkv", "size": 10, "is_dir": false, "hash_info": map[string]string{"md5": "deadbeef"}},
						},
					},
				})
				return
			}
			http.NotFound(w, r)
		}))
		defer srv.Close()

		od := NewOpenListDriver(store.StorageConfig{Host: srv.URL, RootPath: "/", Token: "tok", TimeoutSec: 5})
		if _, err := od.List(context.Background(), "/missing"); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected os.ErrNotExist on OpenList List 404, got %v", err)
		}
		mode.Store("ok")
		items, err := od.List(context.Background(), "/")
		if err != nil {
			t.Fatalf("unexpected list error: %v", err)
		}
		if len(items) != 1 || items[0].Name != "good.mkv" || items[0].Hash != "deadbeef" || items[0].HashAlg != "md5" {
			t.Fatalf("expected traversal names filtered and hash_info extracted, got %+v", items)
		}
	})

	t.Run("webdav", func(t *testing.T) {
		var status atomic.Int32
		status.Store(http.StatusNotFound)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if status.Load() == http.StatusNotFound {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusMultiStatus)
			_, _ = io.WriteString(w, `<multistatus xmlns="DAV:">
				<response><href>/</href><propstat><prop><resourcetype><collection/></resourcetype></prop><status>HTTP/1.1 200 OK</status></propstat></response>
				<response><href>/good.mkv</href><propstat><prop><getcontentlength>42</getcontentlength><getetag>"abc123"</getetag></prop><status>HTTP/1.1 200 OK</status></propstat></response>
			</multistatus>`)
		}))
		defer srv.Close()

		wd := NewWebDAVDriver(store.StorageConfig{Host: srv.URL, RootPath: "/", TimeoutSec: 5})
		if _, err := wd.List(context.Background(), "/missing"); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected os.ErrNotExist on WebDAV List 404, got %v", err)
		}
		status.Store(http.StatusMultiStatus)
		items, err := wd.List(context.Background(), "/")
		if err != nil || len(items) != 1 || items[0].Hash != "abc123" || items[0].HashAlg != "etag" {
			t.Fatalf("expected strong ETag extracted on WebDAV List, got %+v err=%v", items, err)
		}
	})
}
