package mediawarp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWaveGCredResourceIsolationSubtitleProbeAndCacheSafety(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "mw_wave_g.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	probePaths := make([]string, 0, 8)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			probePaths = append(probePaths, r.URL.Path)
		}
		if r.URL.Query().Get("api_key") != "KEY1" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/emby/Videos/1/stream":
			w.WriteHeader(http.StatusOK)
		case "/emby/Videos/2/stream":
			w.WriteHeader(http.StatusNotFound)
		case "/emby/Videos/3/stream":
			w.WriteHeader(http.StatusForbidden)
		case "/emby/Videos/9/ms1/Subtitles/0/0/Stream.srt":
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("1\n00:00:01,000 --> 00:00:02,000\nWaveG\n"))
		case "/emby/Videos/9/ms1/Subtitles/0/0/Stream.ass":
			// Upstream only has .srt, never .ass
			w.WriteHeader(http.StatusNotFound)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer up.Close()

	svc := NewService(db)
	target, _ := url.Parse(up.URL)

	// 1. Item-scoped credential cache: 404/403 on item 2/3 must NOT poison item 1, and 200 on item 1 must NOT grant item 3.
	r1 := httptest.NewRequest(http.MethodGet, "http://proxy.local/emby/Videos/1/stream?api_key=KEY1", nil)
	r2 := httptest.NewRequest(http.MethodGet, "http://proxy.local/emby/Videos/2/stream?api_key=KEY1", nil)
	r3 := httptest.NewRequest(http.MethodGet, "http://proxy.local/emby/Videos/3/stream?api_key=KEY1", nil)
	if !svc.verifyUpstreamCred(context.Background(), target, r1) {
		t.Fatal("expected item 1 valid")
	}
	if svc.verifyUpstreamCred(context.Background(), target, r2) {
		t.Fatal("expected item 2 404 fail-closed")
	}
	if svc.verifyUpstreamCred(context.Background(), target, r3) {
		t.Fatal("expected item 3 403 fail-closed (must not reuse item 1 cache)")
	}
	if !svc.verifyUpstreamCred(context.Background(), target, r1) {
		t.Fatal("item 1 must stay valid after item 2/3 denials")
	}

	// 2. credCacheTag uses normalized extractMediaServerCredParts consistently across casing/header names.
	ta := httptest.NewRequest(http.MethodGet, "http://proxy.local/a?API_KEY=ABC", nil)
	tb := httptest.NewRequest(http.MethodGet, "http://proxy.local/b?api_key=ABC", nil)
	if credCacheTag(ta) != credCacheTag(tb) || credCacheTag(ta) == "anon" {
		t.Fatalf("expected identical non-anon credCacheTag, got %q vs %q", credCacheTag(ta), credCacheTag(tb))
	}

	// 3. handleSubtitle probes rewritten upPath (.srt) instead of .ass on cache hit.
	mw := store.MediaWarpSettings{
		LanBypass:                false,
		SubtitleCacheEnabled:     true,
		SubtitleTranscodeEnabled: true,
		SubtitleCacheTTL:         "1h",
		SubtitleMemMaxMB:         8,
	}
	h := svc.NewProxyHandler(target, mw)
	rec1 := httptest.NewRecorder()
	req1 := httptest.NewRequest(http.MethodGet, "http://proxy.local/emby/Videos/9/ms1/Subtitles/0/0/Stream.ass?_mw_src_ext=srt&api_key=KEY1", nil)
	req1.RemoteAddr = "203.0.113.20:9999"
	h.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("first transcoded subtitle fetch failed: %d", rec1.Code)
	}
	probePaths = probePaths[:0]
	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodGet, "http://proxy.local/emby/Videos/9/ms1/Subtitles/0/0/Stream.ass?_mw_src_ext=srt&api_key=KEY1", nil)
	req2.RemoteAddr = "203.0.113.20:9999"
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK || len(probePaths) == 0 || probePaths[0] != "/emby/Videos/9/ms1/Subtitles/0/0/Stream.srt" {
		t.Fatalf("expected cache-hit HEAD probe against .srt, got code=%d probes=%v", rec2.Code, probePaths)
	}

	// 4. TieredCache disk eviction keeps refreshed entries written after scan started.
	dir := t.TempDir()
	tc := NewTieredCache("waveg", 1, true, dir, 1)
	oldTime := time.Now().Add(-10 * time.Minute)
	tc.Set("k_refreshed", &CachedResponse{StatusCode: 200, Header: http.Header{}, Body: make([]byte, 256)}, time.Hour)
	fp := tc.diskPathFor(dir, "k_refreshed")
	if err := os.Chtimes(fp, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	tc.Set("k_fresh", &CachedResponse{StatusCode: 200, Header: http.Header{}, Body: make([]byte, 256)}, time.Hour)
	tc.mu.Lock()
	tc.maxDiskBytes = 100
	tc.mu.Unlock()
	tc.lastEvictNano.Store(0)
	tc.evictDiskIfNeeded()
	// Also test scheduleReEvict does not drop queued re-eviction flag.
	tc.needReEvict.Store(false)
	tc.lastEvictNano.Store(time.Now().UnixNano())
	tc.evictDiskIfNeeded()
	if !tc.needReEvict.Load() {
		t.Fatal("expected throttled evictDiskIfNeeded to keep needReEvict=true")
	}
}
