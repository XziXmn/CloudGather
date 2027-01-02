package storage

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestPhase5StrictSizeReaderCheckExactEOF(t *testing.T) {
	// Oversized stream rejected (declared 5, actual 8)
	sr := newStrictSizeReader(strings.NewReader("12345678"), 5)
	buf := make([]byte, 5)
	if _, err := io.ReadFull(sr, buf); err != nil {
		t.Fatalf("unexpected read error: %v", err)
	}
	if err := sr.CheckExactEOF(); !errors.Is(err, ErrShortWrite) {
		t.Fatalf("expected ErrShortWrite for oversized stream, got %v", err)
	}

	// Non-empty stream when expected==0 rejected
	srZero := newStrictSizeReader(strings.NewReader("ab"), 0)
	if err := srZero.CheckExactEOF(); !errors.Is(err, ErrShortWrite) {
		t.Fatalf("expected ErrShortWrite for non-empty zero-size stream, got %v", err)
	}

	// Exact empty stream accepted
	srOK := newStrictSizeReader(strings.NewReader(""), 0)
	if err := srOK.CheckExactEOF(); err != nil {
		t.Fatalf("expected nil for exact empty stream, got %v", err)
	}
}

func TestPhase5OpenListHashAndWebDAVWeakETag(t *testing.T) {
	if h, alg := pickOpenListHash(map[string]string{"MD5": "aaa", "SHA256": "bbb"}); h != "bbb" || alg != "sha256" {
		t.Fatalf("expected sha256 priority, got hash=%q alg=%q", h, alg)
	}
	if got := cleanStrongETag(`W/"weak-123"`); got != "" {
		t.Fatalf("weak ETag must be rejected, got %q", got)
	}
	if got := cleanStrongETag(`"strong-abc"`); got != "strong-abc" {
		t.Fatalf("expected unquoted strong ETag, got %q", got)
	}

	var deletedPaths []string
	var putDeleted atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "PROPFIND":
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusNotFound)
		case http.MethodPut:
			_, _ = io.ReadAll(r.Body)
			w.Header().Set("ETag", `W/"weak-etag"`)
			w.WriteHeader(http.StatusCreated)
		case http.MethodDelete:
			deletedPaths = append(deletedPaths, r.URL.Path)
			if strings.Contains(r.URL.Path, ".cirro-up-") {
				putDeleted.Store(true)
			}
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer srv.Close()

	wd := NewWebDAVDriver(store.StorageConfig{Host: srv.URL, RootPath: "/", TimeoutSec: 5})
	_, err := wd.WriteStream(context.Background(), "/over.bin", 5, strings.NewReader("12345678"), false)
	if !errors.Is(err, ErrShortWrite) {
		t.Fatalf("WebDAV oversized stream must return ErrShortWrite, got %v", err)
	}
	if !putDeleted.Load() {
		t.Fatalf("expected WebDAV rollback delete of temp file, deleted=%v", deletedPaths)
	}
	for _, dp := range deletedPaths {
		if dp == "/over.bin" {
			t.Fatalf("WebDAV failed upload MUST NEVER delete final path /over.bin, got %v", deletedPaths)
		}
	}

	_, err = wd.WriteStream(context.Background(), "/zero.bin", 0, strings.NewReader("xx"), false)
	if !errors.Is(err, ErrShortWrite) {
		t.Fatalf("WebDAV non-empty zero-size stream must return ErrShortWrite, got %v", err)
	}
}
