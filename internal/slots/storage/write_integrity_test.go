package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestT12LocalDriverWriteIntegrity(t *testing.T) {
	root := t.TempDir()
	drv, err := OpenDriver(store.Storage{DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: root}})
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, "movie.mkv")
	if err := os.WriteFile(target, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}

	// overwrite=false on existing file MUST return ErrAlreadyExists and keep original bytes.
	if _, err := drv.WriteStream(context.Background(), "/movie.mkv", 5, strings.NewReader("newer"), false); !errors.Is(err, ErrAlreadyExists) {
		t.Errorf("expected ErrAlreadyExists when overwrite=false on existing local file, got %v", err)
	}
	if b, _ := os.ReadFile(target); string(b) != "original" {
		t.Fatalf("existing local file modified on overwrite=false: %q", b)
	}

	// shortRead with overwrite=true MUST return ErrShortWrite and keep original bytes intact.
	if _, err := drv.WriteStream(context.Background(), "/movie.mkv", 5, strings.NewReader("xx"), true); !errors.Is(err, ErrShortWrite) {
		t.Errorf("expected ErrShortWrite on short read (declared=5 actual=2), got %v", err)
	}
	if b, _ := os.ReadFile(target); string(b) != "original" {
		t.Fatalf("existing local file corrupted by short read: %q", b)
	}

	// target is a directory MUST fail.
	if err := os.Mkdir(filepath.Join(root, "dir"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := drv.WriteStream(context.Background(), "/dir", 3, strings.NewReader("abc"), true); err == nil {
		t.Errorf("expected error writing over directory")
	}

	// size=0 empty stream succeeds.
	if ent, err := drv.WriteStream(context.Background(), "/empty.txt", 0, strings.NewReader(""), false); err != nil || ent.SizeByte != 0 {
		t.Errorf("expected 0-byte write success, got ent=%+v err=%v", ent, err)
	}

	// Concurrent overwrite=false on same new path: exactly one succeeds.
	var okCnt atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			payload := fmt.Sprintf("writer-%d", i)
			if _, err := drv.WriteStream(context.Background(), "/race.txt", int64(len(payload)), strings.NewReader(payload), false); err == nil {
				okCnt.Add(1)
			}
		}(i)
	}
	wg.Wait()
	if okCnt.Load() != 1 {
		t.Errorf("expected exactly 1 writer to succeed with overwrite=false, got %d", okCnt.Load())
	}
}

func TestT12OpenListWriteIntegrity(t *testing.T) {
	var statStatus atomic.Int32
	statStatus.Store(200)
	var putHits atomic.Int32
	var mkdirHits atomic.Int32
	var existIsDir atomic.Bool
	var filesMu sync.Mutex
	files := map[string]int64{}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/fs/get":
			var req struct {
				Path string `json:"path"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			st := statStatus.Load()
			if st == 500 {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			if st == 404 {
				filesMu.Lock()
				sz, ok := files[req.Path]
				filesMu.Unlock()
				if ok {
					_ = json.NewEncoder(w).Encode(map[string]any{
						"code": 200,
						"data": map[string]any{"id": "f-unk", "name": filepath.Base(req.Path), "size": sz, "is_dir": false},
					})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 404, "message": "object not found"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 200,
				"data": map[string]any{"id": "f1", "name": "movie.mkv", "size": 8, "is_dir": existIsDir.Load()},
			})
		case "/api/fs/put":
			putHits.Add(1)
			fp, _ := url.PathUnescape(r.Header.Get("File-Path"))
			n, _ := io.Copy(io.Discard, r.Body)
			if statStatus.Load() == 404 {
				filesMu.Lock()
				files[fp] = n
				filesMu.Unlock()
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "message": "ok"})
		case "/api/fs/rename":
			var req struct {
				Path string `json:"path"`
				Name string `json:"name"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			filesMu.Lock()
			if sz, ok := files[req.Path]; ok {
				dstP := path.Join(path.Dir(req.Path), req.Name)
				files[dstP] = sz
				delete(files, req.Path)
			}
			filesMu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "message": "ok"})
		case "/api/fs/remove":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "message": "ok"})
		case "/api/fs/mkdir":
			mkdirHits.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "message": "ok"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	drv := NewOpenListDriver(store.StorageConfig{Host: srv.URL, RootPath: "/", Token: "tok"})

	// 1. Existing file with overwrite=false -> ErrAlreadyExists and NO PUT.
	if _, err := drv.WriteStream(context.Background(), "/movie.mkv", 5, strings.NewReader("hello"), false); !errors.Is(err, ErrAlreadyExists) {
		t.Errorf("expected ErrAlreadyExists when overwrite=false on existing OpenList file, got %v", err)
	}
	if putHits.Load() != 0 {
		t.Errorf("expected 0 PUT calls when file exists and overwrite=false, got %d", putHits.Load())
	}

	// 2. Stat returns 500 -> MUST abort without PUT.
	statStatus.Store(500)
	if _, err := drv.WriteStream(context.Background(), "/movie.mkv", 5, strings.NewReader("hello"), true); err == nil {
		t.Errorf("expected error when OpenList Stat returns 500")
	}
	if putHits.Load() != 0 {
		t.Errorf("expected 0 PUT calls when Stat returns 500, got %d", putHits.Load())
	}

	// 3. Target is directory -> MUST fail.
	statStatus.Store(200)
	existIsDir.Store(true)
	if _, err := drv.WriteStream(context.Background(), "/movie.mkv", 5, strings.NewReader("hello"), true); err == nil {
		t.Errorf("expected error writing over OpenList directory")
	}
	existIsDir.Store(false)

	// 4. Short read -> ErrShortWrite.
	statStatus.Store(404)
	if _, err := drv.WriteStream(context.Background(), "/short.mkv", 5, strings.NewReader("xx"), true); !errors.Is(err, ErrShortWrite) {
		t.Errorf("expected ErrShortWrite on short read for OpenList WriteStream, got %v", err)
	}

	// 5. Unknown size (-1) -> returns actual written byte count, not -1.
	ent, err := drv.WriteStream(context.Background(), "/unk.mkv", -1, strings.NewReader("abcdef"), true)
	if err != nil {
		t.Fatalf("unexpected error on unknown-size OpenList WriteStream: %v", err)
	}
	if ent.SizeByte != 6 {
		t.Errorf("expected SizeByte=6 for unknown-size stream, got %d", ent.SizeByte)
	}

	// 6. Mkdir("/") rejected.
	if err := drv.Mkdir(context.Background(), "/"); err == nil {
		t.Errorf("expected OpenList Mkdir('/') to be rejected")
	}
	if mkdirHits.Load() != 0 {
		t.Errorf("expected 0 mkdir calls for '/', got %d", mkdirHits.Load())
	}
}

func TestT12WebDAVWriteIntegrity(t *testing.T) {
	var statStatus atomic.Int32
	statStatus.Store(207)
	var putStatus atomic.Int32
	putStatus.Store(201)
	var putHits atomic.Int32
	var sawIfNoneMatch atomic.Bool
	var mkcolStatus atomic.Int32
	mkcolStatus.Store(201)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "PROPFIND":
			st := statStatus.Load()
			if st == 404 {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			if st == 500 {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(207)
			_, _ = fmt.Fprintf(w, `<multistatus xmlns="DAV:"><response><href>%s</href><propstat><prop><getcontentlength>8</getcontentlength></prop><status>HTTP/1.1 200 OK</status></propstat></response></multistatus>`, r.URL.Path)
		case "MKCOL":
			w.WriteHeader(int(mkcolStatus.Load()))
		case http.MethodPut:
			putHits.Add(1)
			if r.Header.Get("If-None-Match") == "*" {
				sawIfNoneMatch.Store(true)
			}
			w.WriteHeader(http.StatusCreated)
		case "MOVE":
			if r.Header.Get("Overwrite") == "F" && putStatus.Load() == http.StatusPreconditionFailed {
				w.WriteHeader(http.StatusPreconditionFailed)
				return
			}
			w.WriteHeader(http.StatusCreated)
		case http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	drv := NewWebDAVDriver(store.StorageConfig{Host: srv.URL, RootPath: "/"})

	// 1. Stat 404 wraps os.ErrNotExist.
	statStatus.Store(404)
	if _, err := drv.Stat(context.Background(), "/missing.mkv"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("expected os.ErrNotExist on WebDAV 404, got %v", err)
	}

	// 2. Existing file with overwrite=false -> ErrAlreadyExists and NO PUT.
	statStatus.Store(207)
	if _, err := drv.WriteStream(context.Background(), "/movie.mkv", 5, strings.NewReader("hello"), false); !errors.Is(err, ErrAlreadyExists) {
		t.Errorf("expected ErrAlreadyExists when overwrite=false on existing WebDAV file, got %v", err)
	}
	if putHits.Load() != 0 {
		t.Errorf("expected 0 PUT calls when file exists and overwrite=false, got %d", putHits.Load())
	}

	// 3. Stat 500 -> MUST abort without PUT.
	statStatus.Store(500)
	if _, err := drv.WriteStream(context.Background(), "/movie.mkv", 5, strings.NewReader("hello"), true); err == nil {
		t.Errorf("expected error when WebDAV Stat returns 500")
	}
	if putHits.Load() != 0 {
		t.Errorf("expected 0 PUT calls when Stat returns 500, got %d", putHits.Load())
	}

	// 4. Concurrent 412 Precondition Failed with overwrite=false sends If-None-Match: * and returns ErrAlreadyExists.
	statStatus.Store(404)
	putStatus.Store(http.StatusPreconditionFailed)
	if _, err := drv.WriteStream(context.Background(), "/race.mkv", 5, strings.NewReader("hello"), false); !errors.Is(err, ErrAlreadyExists) {
		t.Errorf("expected ErrAlreadyExists on WebDAV 412 Precondition Failed, got %v", err)
	}
	if !sawIfNoneMatch.Load() {
		t.Errorf("expected If-None-Match: * header on overwrite=false PUT")
	}
	putStatus.Store(http.StatusCreated)

	// 5. ensureParentDirs propagates non-405 MKCOL errors.
	mkcolStatus.Store(http.StatusForbidden)
	if _, err := drv.WriteStream(context.Background(), "/sub/file.mkv", 5, strings.NewReader("hello"), false); err == nil {
		t.Errorf("expected error when MKCOL returns 403")
	}
	mkcolStatus.Store(http.StatusCreated)

	// 6. Short read fails with ErrShortWrite.
	if _, err := drv.WriteStream(context.Background(), "/short.mkv", 5, strings.NewReader("xx"), true); !errors.Is(err, ErrShortWrite) {
		t.Errorf("expected ErrShortWrite on short read for WebDAV WriteStream, got %v", err)
	}

	// 7. Root path rejected.
	if err := drv.Mkdir(context.Background(), "/"); err == nil {
		t.Errorf("expected WebDAV Mkdir('/') to be rejected")
	}
	if _, err := drv.WriteStream(context.Background(), "/", 1, strings.NewReader("x"), true); err == nil {
		t.Errorf("expected WebDAV WriteStream('/') to be rejected")
	}
}
