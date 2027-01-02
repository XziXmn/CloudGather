package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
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

type p7OpenListObj struct {
	id   string
	data []byte
	hash string
}

func TestOpenList_CorruptOverwriteAndUnknownCommitPreserveBackup(t *testing.T) {
	cases := []string{"corruptOverwrite", "unknownCommit", "rollbackAlsoFails"}
	for _, tc := range cases {
		t.Run(tc, func(t *testing.T) {
			var (
				mu          sync.Mutex
				files       = map[string]p7OpenListObj{"/final.mkv": {id: "old-id", data: []byte("old-good"), hash: sha256HexBytes([]byte("old-good"))}}
				putHits     atomic.Int32
				renameHits  atomic.Int32
				removeHits  atomic.Int32
				bakRemoved  atomic.Bool
				bakPathSeen string
				orderMu     sync.Mutex
				opOrder     []string
			)
			record := func(op string) {
				orderMu.Lock()
				opOrder = append(opOrder, op)
				orderMu.Unlock()
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/fs/get":
					var req struct {
						Path string `json:"path"`
					}
					_ = json.NewDecoder(r.Body).Decode(&req)
					record("stat:" + req.Path)
					mu.Lock()
					obj, ok := files[req.Path]
					mu.Unlock()
					if !ok {
						_ = json.NewEncoder(w).Encode(map[string]any{"code": 404, "message": "object not found"})
						return
					}
					_ = json.NewEncoder(w).Encode(map[string]any{
						"code": 200,
						"data": map[string]any{
							"id":     obj.id,
							"name":   path.Base(req.Path),
							"size":   len(obj.data),
							"is_dir": false,
							"hash_info": map[string]any{
								"sha256": obj.hash,
							},
						},
					})
				case "/api/fs/put":
					putHits.Add(1)
					fp, _ := url.PathUnescape(r.Header.Get("File-Path"))
					b, _ := io.ReadAll(r.Body)
					record("put:" + fp)
					mu.Lock()
					files[fp] = p7OpenListObj{id: "new-id", data: b, hash: sha256HexBytes(b)}
					mu.Unlock()
					_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "message": "ok"})
				case "/api/fs/rename":
					n := renameHits.Add(1)
					var req struct {
						Path string `json:"path"`
						Name string `json:"name"`
					}
					_ = json.NewDecoder(r.Body).Decode(&req)
					dst := path.Join(path.Dir(req.Path), req.Name)
					record("rename:" + req.Path + "->" + dst)
					if strings.Contains(dst, ".cirro-bak-") {
						bakPathSeen = dst
					}
					mu.Lock()
					if tc == "rollbackAlsoFails" && strings.Contains(req.Path, ".cirro-bak-") {
						mu.Unlock()
						w.WriteHeader(http.StatusInternalServerError)
						return
					}
					obj, ok := files[req.Path]
					if ok {
						if tc == "corruptOverwrite" && dst == "/final.mkv" && strings.Contains(req.Path, ".cirro-up-") {
							obj.hash = strings.Repeat("0", 64)
						}
						if tc == "unknownCommit" && n == 2 && dst == "/final.mkv" {
							delete(files, req.Path)
							mu.Unlock()
							_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "message": "ok"})
							return
						}
						if tc == "rollbackAlsoFails" && n == 2 && dst == "/final.mkv" {
							delete(files, req.Path)
							mu.Unlock()
							_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "message": "ok"})
							return
						}
						files[dst] = obj
						delete(files, req.Path)
					}
					mu.Unlock()
					_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "message": "ok"})
				case "/api/fs/remove":
					removeHits.Add(1)
					var req struct {
						Dir   string   `json:"dir"`
						Names []string `json:"names"`
					}
					_ = json.NewDecoder(r.Body).Decode(&req)
					mu.Lock()
					for _, nm := range req.Names {
						p := path.Join(req.Dir, nm)
						record("remove:" + p)
						if strings.Contains(nm, ".cirro-bak-") {
							bakRemoved.Store(true)
						}
						delete(files, p)
					}
					mu.Unlock()
					_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "message": "ok"})
				default:
					t.Errorf("unexpected route hit: %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()

			drv := NewOpenListDriver(store.StorageConfig{Host: srv.URL, RootPath: "/", Token: "tok"})
			payload := []byte("new-payload")
			wantHash := sha256HexBytes(payload)
			precond := WritePrecondition{
				VerifyContent: func(e Entry) error {
					if e.Hash != "" && !strings.EqualFold(e.Hash, wantHash) {
						return ErrContentMismatch
					}
					return nil
				},
			}
			_, err := drv.WriteStreamConditional(context.Background(), "/final.mkv", int64(len(payload)), bytes.NewReader(payload), true, precond)
			if putHits.Load() != 1 {
				t.Fatalf("expected putHits=1, got %d", putHits.Load())
			}
			if err == nil {
				t.Fatalf("case %s MUST return error", tc)
			}
			if bakRemoved.Load() {
				t.Fatalf("case %s MUST NEVER delete .cirro-bak- before final verification succeeds (ops=%v)", tc, opOrder)
			}
			mu.Lock()
			finalObj, hasFinal := files["/final.mkv"]
			_, hasBak := files[bakPathSeen]
			mu.Unlock()
			if tc == "rollbackAlsoFails" {
				if !hasBak || bakPathSeen == "" || !strings.Contains(err.Error(), bakPathSeen) {
					t.Fatalf("rollbackAlsoFails must keep backup %q and report path in err=%v", bakPathSeen, err)
				}
				// Verify non-idempotent rename was NOT auto-retried after 500.
				if renameHits.Load() != 3 {
					t.Fatalf("non-idempotent rename must NOT retry (expected 3 rename calls, got %d)", renameHits.Load())
				}
			} else {
				if !hasFinal || string(finalObj.data) != "old-good" {
					t.Fatalf("case %s must restore intact old-good backup at /final.mkv, got exists=%v data=%q err=%v", tc, hasFinal, string(finalObj.data), err)
				}
			}
			_ = removeHits.Load()
		})
	}
}

func TestOpenList_ConditionalOverwriteRejectsNewerDuringUpload(t *testing.T) {
	var (
		mu       sync.Mutex
		files    = map[string]p7OpenListObj{"/final.mkv": {id: "old-id", data: []byte("old"), hash: sha256HexBytes([]byte("old"))}}
		putHits  atomic.Int32
		renHits  atomic.Int32
		remHits  atomic.Int32
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/fs/get":
			var req struct {
				Path string `json:"path"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			mu.Lock()
			obj, ok := files[req.Path]
			mu.Unlock()
			if !ok {
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 404, "message": "object not found"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 200,
				"data": map[string]any{"id": obj.id, "name": path.Base(req.Path), "size": len(obj.data), "is_dir": false, "hash_info": map[string]any{"sha256": obj.hash}},
			})
		case "/api/fs/put":
			putHits.Add(1)
			fp, _ := url.PathUnescape(r.Header.Get("File-Path"))
			b, _ := io.ReadAll(r.Body)
			mu.Lock()
			files[fp] = p7OpenListObj{id: "tmp-id", data: b, hash: sha256HexBytes(b)}
			// Concurrent writer updates /final.mkv during our upload window!
			files["/final.mkv"] = p7OpenListObj{id: "owner-id", data: []byte("newowner"), hash: sha256HexBytes([]byte("newowner"))}
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "message": "ok"})
		case "/api/fs/rename":
			renHits.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "message": "ok"})
		case "/api/fs/remove":
			remHits.Add(1)
			var req struct {
				Dir   string   `json:"dir"`
				Names []string `json:"names"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			mu.Lock()
			for _, nm := range req.Names {
				delete(files, path.Join(req.Dir, nm))
			}
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "message": "ok"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	drv := NewOpenListDriver(store.StorageConfig{Host: srv.URL, RootPath: "/", Token: "tok"})
	precond := WritePrecondition{
		ExpectTargetVersion: true,
		ExpectedFileID:      "old-id",
		ExpectedSize:        3,
	}
	_, err := drv.WriteStreamConditional(context.Background(), "/final.mkv", 4, bytes.NewReader([]byte("mine")), true, precond)
	if !errors.Is(err, ErrPreconditionFailed) {
		t.Fatalf("expected ErrPreconditionFailed on concurrent update during upload, got %v", err)
	}
	if putHits.Load() != 1 || renHits.Load() != 0 || remHits.Load() != 1 {
		t.Fatalf("expected put=1 rename=0 remove(tmp)=1, got put=%d rename=%d remove=%d", putHits.Load(), renHits.Load(), remHits.Load())
	}
	mu.Lock()
	got := string(files["/final.mkv"].data)
	mu.Unlock()
	if got != "newowner" {
		t.Fatalf("expected concurrent writer file preserved as newowner, got %q", got)
	}
}

func TestWebDAV_MultiStatus423RejectedAndTempConflict412NoDelete(t *testing.T) {
	t.Run("multistatus_423_rejected", func(t *testing.T) {
		var moveHits, deleteHits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Method {
			case "PROPFIND":
				w.WriteHeader(http.StatusNotFound)
			case "PUT":
				w.WriteHeader(http.StatusCreated)
			case "MOVE":
				moveHits.Add(1)
				w.Header().Set("Content-Type", "application/xml")
				w.WriteHeader(http.StatusMultiStatus)
				_, _ = w.Write([]byte(`<?xml version="1.0"?><D:multistatus xmlns:D="DAV:"><D:response><D:href>/file.mkv</D:href><D:status>HTTP/1.1 423 Locked</D:status></D:response></D:multistatus>`))
			case "DELETE":
				deleteHits.Add(1)
				w.WriteHeader(http.StatusNoContent)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		drv := NewWebDAVDriver(store.StorageConfig{Host: srv.URL, RootPath: "/"})
		_, err := drv.WriteStream(context.Background(), "/file.mkv", 4, bytes.NewReader([]byte("data")), true)
		if moveHits.Load() != 1 {
			t.Fatalf("expected moveHits=1, got %d", moveHits.Load())
		}
		if err == nil || !strings.Contains(err.Error(), "423") {
			t.Fatalf("expected WebDAV 207+423 error, got %v (deleteHits=%d)", err, deleteHits.Load())
		}
	})

	t.Run("temp_put_412_no_delete", func(t *testing.T) {
		var putHits, deleteHits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Method {
			case "PROPFIND":
				w.WriteHeader(http.StatusNotFound)
			case "PUT":
				putHits.Add(1)
				w.WriteHeader(http.StatusPreconditionFailed)
			case "DELETE":
				deleteHits.Add(1)
				w.WriteHeader(http.StatusNoContent)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		drv := NewWebDAVDriver(store.StorageConfig{Host: srv.URL, RootPath: "/"})
		_, err := drv.WriteStream(context.Background(), "/file.mkv", 4, bytes.NewReader([]byte("data")), true)
		if putHits.Load() != 1 {
			t.Fatalf("expected putHits=1, got %d", putHits.Load())
		}
		if deleteHits.Load() != 0 {
			t.Fatalf("WebDAV PUT 412 MUST NEVER send DELETE for uncreated temp object, got deleteHits=%d", deleteHits.Load())
		}
		if err == nil || !strings.Contains(err.Error(), "412") {
			t.Fatalf("expected WebDAV 412 error, got %v", err)
		}
	})
}

type infiniteZeroReader struct {
	read atomic.Int64
}

func (r *infiniteZeroReader) Read(p []byte) (int, error) {
	r.read.Add(int64(len(p)))
	return len(p), nil
}

func TestLocalWriteStream_OversizedAbortsWithoutWritingFullTemp(t *testing.T) {
	root := t.TempDir()
	drv := NewLocalDriver(root, false, "")
	inf := &infiniteZeroReader{}
	_, err := drv.WriteStream(context.Background(), "/big.bin", 16, inf, true)
	if err == nil {
		t.Fatal("expected error for oversized stream exceeding declared size")
	}
	if inf.read.Load() > 1<<20 {
		t.Fatalf("oversized stream read too many bytes before aborting: %d", inf.read.Load())
	}
	if _, statErr := os.Stat(filepath.Join(root, "big.bin")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("final file must not exist on aborted oversized write, err=%v", statErr)
	}
}

func TestRemoteSSRF_BlocksHTTPSDowngradeAndProtocolRelativeRedirect(t *testing.T) {
	t.Run("https_downgrade_blocked", func(t *testing.T) {
		chk := safeRedirectCheckForOrigin("https://cdn.example.com", false)
		prev, _ := http.NewRequest(http.MethodGet, "https://cdn.example.com/a", nil)
		next, _ := http.NewRequest(http.MethodGet, "http://cdn.example.com/b", nil)
		if err := chk(next, []*http.Request{prev}); err == nil || !strings.Contains(err.Error(), "HTTPS") {
			t.Fatalf("expected HTTPS->HTTP downgrade blocked, got %v", err)
		}
	})

	t.Run("origin_allows_self_hosted_hostname_but_blocks_metadata_and_other_private", func(t *testing.T) {
		if err := validateDirectURLForOrigin(context.Background(), "http://169.254.169.254/latest/meta-data", "http://openlist:5244", false); err == nil {
			t.Fatal("cloud metadata 169.254.169.254 MUST always be blocked")
		}
		if err := validateDirectURLForOrigin(context.Background(), "http://192.168.1.50/secret", "http://openlist:5244", false); err == nil {
			t.Fatal("redirect to unrelated private IP MUST be blocked for non-IP origin")
		}
	})

	t.Run("webdav_protocol_relative_metadata_redirect_blocked", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			w.Header().Set("Location", "//169.254.169.254/latest/meta-data")
			w.WriteHeader(http.StatusFound)
		}))
		defer srv.Close()

		drv := NewWebDAVDriver(store.StorageConfig{Host: srv.URL, RootPath: "/"})
		_, _, err := drv.ResolveDirectURL(context.Background(), "/a.mkv", "")
		if hits.Load() == 0 {
			t.Fatal("expected WebDAV ResolveDirectURL to probe server")
		}
		if err == nil || !strings.Contains(err.Error(), "安全") {
			t.Fatalf("expected protocol-relative metadata redirect blocked, got %v", err)
		}
	})
}

func sha256HexBytes(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}
