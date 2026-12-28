package mediawarp

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestRound14MediaWarpDeepFixes(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "r14.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	svc := NewService(db)
	defer svc.StopProxy()

	// 1. directLinkCacheKey & InvalidateOwnPlayURLCache consistency
	k := directLinkCacheKey("st1", "/movies/a.mkv", "")
	svc.cacheMu.Lock()
	svc.cache[k] = cacheItem{url: "http://stale.example/v", expiresAt: time.Now().Add(time.Hour)}
	svc.cacheMu.Unlock()
	mw := store.DefaultMediaWarpSettings()
	mw.Enabled = true
	mw.SignEnabled = false
	svc.InvalidateOwnPlayURLCache("http://127.0.0.1:8086/play/path/st1/movies/a.mkv", mw)
	svc.cacheMu.RLock()
	_, stillExists := svc.cache[k]
	svc.cacheMu.RUnlock()
	if stillExists {
		t.Fatal("InvalidateOwnPlayURLCache did not clear directLinkCacheKey entry")
	}

	// 2. Subpath upstream (/emby): image cache, HEAD passthrough (no 302), rewritePlaybackInfo prefix
	var headHits atomic.Int32
	var imgHits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/emby/Items/101/Images/Primary":
			imgHits.Add(1)
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write([]byte("jpegbytes"))
		case "/emby/Videos/101/stream":
			if r.Method == http.MethodHead {
				headHits.Add(1)
				w.Header().Set("Content-Type", "video/mp4")
				w.WriteHeader(http.StatusOK)
				return
			}
			w.WriteHeader(http.StatusOK)
		case "/emby/Items/101/PlaybackInfo":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"MediaSources": []map[string]any{
					{"Id": "ms1", "Path": "/media/a.strm", "MediaStreams": []any{}},
				},
			})
		case "/emby/Videos/101/ms1/Subtitles/0/Stream.srt":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("1\n00:00:01,000 --> 00:00:03,000\nHello\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer up.Close()

	strmDir := filepath.Join(dir, "strm")
	_ = os.MkdirAll(strmDir, 0o755)
	strmFile := filepath.Join(strmDir, "demo.strm")
	_ = os.WriteFile(strmFile, []byte("https://cdn.example.com/movie.mp4"), 0o644)

	mw.ProxyEnabled = true
	mw.LanBypass = true
	mw.ForceDirectPlay = true
	mw.ImageCacheEnabled = true
	mw.SubtitleCacheEnabled = true
	mw.SubtitleTranscodeEnabled = true
	mw.SubtitleSRT2ASS = true
	_ = db.SaveMediaWarpSettings(mw)

	target, _ := url.Parse(up.URL + "/emby")
	h := svc.NewProxyHandler(target, mw)

	// Image hit via subpath upstream
	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodGet, "/Items/101/Images/Primary", nil)
		req.RemoteAddr = "127.0.0.1:1234"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("subpath image #%d failed: %d", i+1, rec.Code)
		}
	}
	if imgHits.Load() != 1 {
		t.Fatalf("expected subpath image cached (1 upstream hit), got %d", imgHits.Load())
	}

	// PlaybackInfo strips upstream base path (/emby) so client-side DirectStreamUrl does not double-prefix on reverse proxy return.
	pbReq := httptest.NewRequest(http.MethodGet, "/Items/101/PlaybackInfo", nil)
	pbReq.RemoteAddr = "127.0.0.1:1234"
	pbRec := httptest.NewRecorder()
	h.ServeHTTP(pbRec, pbReq)
	if !strings.Contains(pbRec.Body.String(), "/Videos/101/stream") || strings.Contains(pbRec.Body.String(), "/emby/Videos/101/stream") {
		t.Fatalf("expected stripped client-side DirectStreamUrl without duplicated /emby prefix, got %s", pbRec.Body.String())
	}

	// HEAD video stream passes through (no 302 hijack); GET triggers 302.
	svc.rememberMediaSource(mediaWarpNamespace(target)+"|101|ms1", strmFile)
	headReq := httptest.NewRequest(http.MethodHead, "/Videos/101/stream?MediaSourceId=ms1", nil)
	headReq.RemoteAddr = "127.0.0.1:1234"
	headRec := httptest.NewRecorder()
	h.ServeHTTP(headRec, headReq)
	if headRec.Code != http.StatusOK || headHits.Load() != 1 {
		t.Fatalf("expected HEAD passthrough 200, got code=%d hits=%d", headRec.Code, headHits.Load())
	}
	getReq := httptest.NewRequest(http.MethodGet, "/Videos/101/stream?MediaSourceId=ms1", nil)
	getReq.RemoteAddr = "127.0.0.1:1234"
	getRec := httptest.NewRecorder()
	h.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusFound || getRec.Header().Get("Location") != "https://cdn.example.com/movie.mp4" {
		t.Fatalf("expected GET 302 redirect, got code=%d loc=%q", getRec.Code, getRec.Header().Get("Location"))
	}

	// 3. Subtitle transcode busy -> .ass returns 503 with X-Cirro-Cache: BYPASS
	for i := 0; i < cap(svc.subTransSem); i++ {
		svc.subTransSem <- struct{}{}
	}
	subReq := httptest.NewRequest(http.MethodGet, "/Videos/101/ms1/Subtitles/0/Stream.ass?_mw_src_ext=srt", nil)
	subReq.RemoteAddr = "127.0.0.1:1234"
	subRec := httptest.NewRecorder()
	h.ServeHTTP(subRec, subReq)
	for i := 0; i < cap(svc.subTransSem); i++ {
		<-svc.subTransSem
	}
	if subRec.Code != http.StatusServiceUnavailable || subRec.Header().Get("X-Cirro-Cache") != "BYPASS" {
		t.Fatalf("expected 503 BYPASS when ASS transcoder busy, got code=%d cache=%q", subRec.Code, subRec.Header().Get("X-Cirro-Cache"))
	}

	// 4. TieredCache concurrent Set + evictDiskIfNeeded keeps accurate non-negative counters.
	cacheDir := filepath.Join(dir, "diskcache")
	tc := NewTieredCache("r14", 2, true, cacheDir, 1)
	tc.Configure(2, true, cacheDir, 1) // 1 MB disk limit
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			payload := make([]byte, 4096)
			tc.Set(fmt.Sprintf("k_%d", idx), &CachedResponse{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": []string{"image/png"}},
				Body:       payload,
			}, time.Hour)
		}(i)
	}
	wg.Wait()
	tc.evictDiskIfNeeded()
	if tc.diskBytes.Load() < 0 || tc.diskEntries.Load() < 0 {
		t.Fatalf("negative disk cache counters: bytes=%d entries=%d", tc.diskBytes.Load(), tc.diskEntries.Load())
	}

	// 5. proxyInstanceSig reflects mw.Enabled toggle.
	inst := store.ProxyInstance{ID: "p1", Bind: "127.0.0.1", Port: 8097, Upstream: "http://127.0.0.1:8096", Enabled: true}
	mwOn := mw
	mwOn.Enabled = true
	mwOff := mw
	mwOff.Enabled = false
	if proxyInstanceSig(inst, mwOn) == proxyInstanceSig(inst, mwOff) {
		t.Fatal("proxyInstanceSig must change when mw.Enabled changes")
	}
}
