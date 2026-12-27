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

func TestGateway302SigningAndSingleflightCache(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "mw.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var hits atomic.Int32
	mockOL := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		time.Sleep(40 * time.Millisecond)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 200,
			"data": map[string]any{"raw_url": "https://cdn.example/video.mkv"},
		})
	}))
	defer mockOL.Close()

	_, _ = db.SaveStorage(store.Storage{
		ID: "ol1", Name: "OL", DriverType: "openlist", Enabled: true,
		Config: store.StorageConfig{Host: mockOL.URL, Token: "t", RootPath: "/"},
	})
	mw, _ := db.GetMediaWarpSettings()
	mw.Enabled = true
	mw.SignEnabled = true
	mw.LanBypass = false
	mw.SignSecret = "unit_secret"
	_ = db.SaveMediaWarpSettings(mw)

	svc := NewService(db)

	// Unsigned request rejected
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/play/path/ol1/movies/a.mkv", nil)
	req.RemoteAddr = "203.0.113.10:1234"
	svc.HandlePlay(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for unsigned public request, got %d", rec.Code)
	}

	// Signed concurrent requests coalesce via singleflight
	route := "/play/path/ol1/movies/a.mkv"
	exp := time.Now().Add(time.Hour).Unix()
	sig := SignPlayPath("unit_secret", route, exp)
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := httptest.NewRequest(http.MethodGet, fmt.Sprintf("%s?exp=%d&sig=%s", route, exp, sig), nil)
			r.RemoteAddr = "203.0.113.10:1234"
			w := httptest.NewRecorder()
			svc.HandlePlay(w, r)
			if w.Code != http.StatusFound || w.Header().Get("Location") != "https://cdn.example/video.mkv" {
				t.Errorf("unexpected 302 response: %d %s", w.Code, w.Header().Get("Location"))
			}
		}()
	}
	wg.Wait()
	if hits.Load() != 1 {
		t.Fatalf("singleflight should collapse 6 concurrent calls to 1, got %d", hits.Load())
	}
}

func TestMediaWarpClientFilterRewriteAndInject(t *testing.T) {
	if ClientAllowed("Fileball/1.0", "", "blacklist", []string{"Fileball"}) {
		t.Fatalf("blacklist should block Fileball")
	}
	if !ClientAllowed("Infuse/8.0", "", "whitelist", []string{"Infuse"}) {
		t.Fatalf("whitelist should allow Infuse")
	}

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "PlaybackInfo") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"MediaSources":[{"SupportsTranscoding":true,"Path":"/a.iso"}]}`))
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<html><head><title>Emby</title></head><body>hi</body></html>`))
	}))
	defer upstream.Close()

	db, _ := store.Open(filepath.Join(t.TempDir(), "mw2.db"))
	defer db.Close()
	svc := NewService(db)
	mw := store.DefaultMediaWarpSettings()
	mw.ClientFilterMode = "blacklist"
	mw.ClientFilterList = []string{"BlockedPlayer"}
	u, _ := url.Parse(upstream.URL)
	proxySrv := httptest.NewServer(svc.NewProxyHandler(u, mw))
	defer proxySrv.Close()

	// Blocked client gets 403
	req, _ := http.NewRequest(http.MethodGet, proxySrv.URL+"/web/index.html", nil)
	req.Header.Set("User-Agent", "BlockedPlayer/2.0")
	resp, _ := http.DefaultClient.Do(req)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for blocked client, got %d", resp.StatusCode)
	}

	// PlaybackInfo rewritten
	r2, err := http.Get(proxySrv.URL + "/Items/1/PlaybackInfo")
	if err != nil {
		t.Fatal(err)
	}
	defer r2.Body.Close()
	var pb map[string]any
	_ = json.NewDecoder(r2.Body).Decode(&pb)
	ms := pb["MediaSources"].([]any)[0].(map[string]any)
	if ms["SupportsTranscoding"] != false || ms["Container"] != "iso" {
		t.Fatalf("expected transcode disabled & iso fix, got %+v", ms)
	}

	// HTML enhanced
	r3, _ := http.Get(proxySrv.URL + "/web/index.html")
	defer r3.Body.Close()
	buf := new(strings.Builder)
	_, _ = buf.Write([]byte{})
	raw := make([]byte, 2048)
	n, _ := r3.Body.Read(raw)
	if !strings.Contains(string(raw[:n]), "__CIRRO_MEDIAWARP__") {
		t.Fatalf("expected MediaWarp script injection, got %s", string(raw[:n]))
	}
}

func TestMediaWarpMultiVersionAuto302AndLocalPassthrough(t *testing.T) {
	dir := t.TempDir()
	strmFile := filepath.Join(dir, "Movie.4K.strm")
	if err := os.WriteFile(strmFile, []byte("https://cdn.example/4k.mkv"), 0o644); err != nil {
		t.Fatal(err)
	}
	localFile := filepath.Join(dir, "Movie.1080p.mkv")
	if err := os.WriteFile(localFile, []byte("local-video-data"), 0o644); err != nil {
		t.Fatal(err)
	}

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "PlaybackInfo") {
			w.Header().Set("Content-Type", "application/json")
			resp := map[string]any{
				"MediaSources": []map[string]any{
					{"Id": "ms_strm", "Path": strmFile, "SupportsTranscoding": true},
					{"Id": "ms_local", "Path": localFile, "SupportsTranscoding": true},
				},
			}
			_ = json.NewEncoder(w).Encode(resp)
			return
		}
		if strings.Contains(r.URL.Path, "/stream") {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("proxied-local-ok"))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer upstream.Close()

	db, err := store.Open(filepath.Join(dir, "mw3.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	svc := NewService(db)
	mw := store.DefaultMediaWarpSettings()
	mw.DisableTranscode = true
	mw.ForceDirectPlay = true
	mw.Prewarm = false
	u, _ := url.Parse(upstream.URL)
	proxySrv := httptest.NewServer(svc.NewProxyHandler(u, mw))
	defer proxySrv.Close()

	// 1. PlaybackInfo rewrites BOTH versions and caches their paths.
	pbResp, err := http.Get(proxySrv.URL + "/Items/101/PlaybackInfo")
	if err != nil {
		t.Fatal(err)
	}
	defer pbResp.Body.Close()
	var pb map[string]any
	if err := json.NewDecoder(pbResp.Body).Decode(&pb); err != nil {
		t.Fatal(err)
	}
	sources := pb["MediaSources"].([]any)
	if len(sources) != 2 {
		t.Fatalf("expected 2 media sources, got %d", len(sources))
	}
	for i, s := range sources {
		ms := s.(map[string]any)
		if ms["SupportsTranscoding"] != false {
			t.Fatalf("source %d should disable transcoding, got %+v", i, ms)
		}
	}

	// 2. Requesting STRM version redirects 302 to CDN URL.
	noFollow := &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error { return http.ErrUseLastResponse }}
	rStrm, err := noFollow.Get(proxySrv.URL + "/Videos/101/stream?MediaSourceId=ms_strm")
	if err != nil {
		t.Fatal(err)
	}
	_ = rStrm.Body.Close()
	if rStrm.StatusCode != http.StatusFound || rStrm.Header.Get("Location") != "https://cdn.example/4k.mkv" {
		t.Fatalf("expected 302 to CDN, got status=%d loc=%q", rStrm.StatusCode, rStrm.Header.Get("Location"))
	}

	// 3. Requesting local real file passes through untouched (200).
	rLocal, err := noFollow.Get(proxySrv.URL + "/Videos/101/stream?MediaSourceId=ms_local")
	if err != nil {
		t.Fatal(err)
	}
	defer rLocal.Body.Close()
	if rLocal.StatusCode != http.StatusOK {
		t.Fatalf("expected local file passthrough 200, got %d", rLocal.StatusCode)
	}
}

func TestMediaWarpFNTVStreamAndCustomAssets(t *testing.T) {
	dir := t.TempDir()
	strmFile := filepath.Join(dir, "Movie.strm")
	_ = os.WriteFile(strmFile, []byte("https://cdn.fntv.example/dune.mkv"), 0o644)
	customDir := filepath.Join(dir, "custom")
	_ = os.MkdirAll(customDir, 0o755)
	_ = os.WriteFile(filepath.Join(customDir, "theme.js"), []byte("console.log('ok')"), 0o644)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v/api/v1/stream" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"file_stream":           map[string]any{"path": strmFile},
					"direct_link_qualities": []map[string]any{{"resolution": "原画", "url": "http://fntv/raw"}},
				},
			})
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html><head></head><body>ok</body></html>"))
	}))
	defer upstream.Close()

	db, _ := store.Open(filepath.Join(dir, "fntv.db"))
	defer db.Close()
	svc := NewService(db)
	mw := store.DefaultMediaWarpSettings()
	mw.CustomDir = customDir
	mw.CustomHead = `<script src="/MediaWarp/custom/theme.js"></script>`
	u, _ := url.Parse(upstream.URL)
	proxySrv := httptest.NewServer(svc.NewProxyHandler(u, mw))
	defer proxySrv.Close()

	// 1. FNTV /v/api/v1/stream rewrites direct_link_qualities.0.url
	r1, err := http.Get(proxySrv.URL + "/v/api/v1/stream")
	if err != nil {
		t.Fatal(err)
	}
	defer r1.Body.Close()
	var fnResp map[string]any
	_ = json.NewDecoder(r1.Body).Decode(&fnResp)
	q0 := fnResp["data"].(map[string]any)["direct_link_qualities"].([]any)[0].(map[string]any)
	if q0["url"] != "https://cdn.fntv.example/dune.mkv" {
		t.Fatalf("FNTV stream rewrite failed: %+v", q0)
	}

	// 2. /MediaWarp/custom/theme.js served cleanly
	r2, err := http.Get(proxySrv.URL + "/MediaWarp/custom/theme.js")
	if err != nil || r2.StatusCode != 200 {
		t.Fatalf("custom asset failed: err=%v status=%v", err, r2)
	}
	_ = r2.Body.Close()

	// 3. Custom <head> injected into HTML
	r3, _ := http.Get(proxySrv.URL + "/")
	defer r3.Body.Close()
	buf := make([]byte, 4096)
	n, _ := r3.Body.Read(buf)
	if !strings.Contains(string(buf[:n]), "/MediaWarp/custom/theme.js") {
		t.Fatalf("custom head not injected: %s", string(buf[:n]))
	}
}
