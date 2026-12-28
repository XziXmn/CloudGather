package mediawarp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWaveL1HandlePlayRejectsDotDotTraversalBypass(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	mw := store.DefaultMediaWarpSettings()
	mw.Enabled = true
	mw.SignEnabled = true
	mw.SignSecret = "secret-key-wave-l1"
	mw.LanBypass = false
	if err := db.SaveMediaWarpSettings(mw); err != nil {
		t.Fatal(err)
	}

	svc := NewService(db)
	exp := time.Now().Add(time.Hour).Unix()
	sig := SignPlayPath(mw.SignSecret, "/play/path/pub/movie.mkv", exp)

	// Craft raw uncleaned path directly on http.Request (bypassing ServeMux cleaning).
	req := httptest.NewRequest(http.MethodGet, "http://example.com/placeholder", nil)
	req.URL.Path = "/play/path/priv/../pub/movie.mkv"
	req.URL.RawQuery = "exp=" + strconv.FormatInt(exp, 10) + "&sig=" + sig
	req.RemoteAddr = "203.0.113.10:12345"

	rr := httptest.NewRecorder()
	svc.HandlePlay(rr, req)
	if rr.Code != http.StatusBadRequest && rr.Code != http.StatusForbidden {
		t.Fatalf("expected 400 or 403 for priv/../pub traversal, got %d (%s)", rr.Code, rr.Body.String())
	}
}

func TestWaveL1VerifyUpstreamCredQueryIsolation(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		msid := r.URL.Query().Get("MediaSourceId")
		if msid == "allow" {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusForbidden)
	}))
	defer up.Close()

	u, _ := url.Parse(up.URL)
	svc := NewService(db)

	reqAllow := httptest.NewRequest(http.MethodGet, up.URL+"/Videos/1/stream?MediaSourceId=allow&api_key=tok1", nil)
	if !svc.verifyUpstreamCredFor(context.Background(), u, reqAllow, "/Videos/1/stream", "MediaSourceId=allow&api_key=tok1") {
		t.Fatal("expected MediaSourceId=allow to pass upstream verification")
	}

	reqDeny := httptest.NewRequest(http.MethodGet, up.URL+"/Videos/1/stream?MediaSourceId=deny&api_key=tok1", nil)
	if svc.verifyUpstreamCredFor(context.Background(), u, reqDeny, "/Videos/1/stream", "MediaSourceId=deny&api_key=tok1") {
		t.Fatal("expected MediaSourceId=deny NOT to inherit cached allow from MediaSourceId=allow")
	}
}

func TestWaveL1SubtitleHead405FallbackAndRealPathAuthFallback(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	mw := store.DefaultMediaWarpSettings()
	mw.LanBypass = false
	mw.SubtitleCacheEnabled = true
	mw.SubtitleTranscodeEnabled = true
	mw.SubtitleSRT2ASS = true

	var mu sync.Mutex
	var fallbackPaths []string
	var denyToken atomic.Bool
	var rangeGetSeen atomic.Bool

	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if r.Header.Get("Range") == "bytes=0-0" {
			rangeGetSeen.Store(true)
			if denyToken.Load() || r.URL.Query().Get("api_key") != "good" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			w.WriteHeader(http.StatusPartialContent)
			return
		}
		if r.URL.Query().Get("api_key") != "good" || denyToken.Load() {
			mu.Lock()
			fallbackPaths = append(fallbackPaths, r.URL.RequestURI())
			mu.Unlock()
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/x-subrip; charset=utf-8")
		_, _ = w.Write([]byte("1\n00:00:01,000 --> 00:00:02,000\n你好世界\n"))
	}))
	defer up.Close()

	u, _ := url.Parse(up.URL)
	svc := NewService(db)
	svc.SetCacheDir(filepath.Join(dir, "cache"))
	h := svc.NewProxyHandler(u, mw)

	// 1. First request populates subtitle cache and transcodes SRT -> ASS.
	r1 := httptest.NewRequest(http.MethodGet, "/Videos/v1/Subtitles/0/Stream.ass?_mw_src_ext=srt&api_key=good", nil)
	r1.RemoteAddr = "203.0.113.20:1234"
	w1 := httptest.NewRecorder()
	h.ServeHTTP(w1, r1)
	if w1.Code != http.StatusOK || !strings.Contains(w1.Body.String(), "你好世界") {
		t.Fatalf("first subtitle request failed: code=%d body=%s", w1.Code, w1.Body.String())
	}

	// 2. Second request hits cache; HEAD returns 405, falls back to ranged GET (206) and succeeds.
	r2 := httptest.NewRequest(http.MethodGet, "/Videos/v1/Subtitles/0/Stream.ass?_mw_src_ext=srt&api_key=good", nil)
	r2.RemoteAddr = "203.0.113.20:1234"
	w2 := httptest.NewRecorder()
	h.ServeHTTP(w2, r2)
	if w2.Code != http.StatusOK {
		t.Fatalf("second subtitle request failed on HEAD 405 fallback: code=%d body=%s", w2.Code, w2.Body.String())
	}
	if !rangeGetSeen.Load() {
		t.Fatal("expected HEAD 405 to fall back to GET Range: bytes=0-0")
	}

	// 3. Unauthorized cached subtitle request must forward real .srt path (no .ass / no _mw_src_ext).
	denyToken.Store(true)
	r3 := httptest.NewRequest(http.MethodGet, "/Videos/v1/Subtitles/0/Stream.ass?_mw_src_ext=srt&api_key=bad", nil)
	r3.RemoteAddr = "203.0.113.20:1234"
	w3 := httptest.NewRecorder()
	h.ServeHTTP(w3, r3)
	if w3.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for unauthorized caller, got %d", w3.Code)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(fallbackPaths) == 0 {
		t.Fatal("expected fallback upstream auth call")
	}
	for _, fp := range fallbackPaths {
		if strings.Contains(fp, "_mw_src_ext") || strings.Contains(strings.ToLower(fp), "stream.ass") {
			t.Fatalf("expected fallback to forward real .srt path, got %q", fp)
		}
		if !strings.Contains(strings.ToLower(fp), "stream.srt") {
			t.Fatalf("expected stream.srt in fallback path, got %q", fp)
		}
	}
}
