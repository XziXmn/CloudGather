package mediawarp

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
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

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"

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

	// HTML must pass through untouched (Web enhancement injection removed).
	r3, err := http.Get(proxySrv.URL + "/web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	defer r3.Body.Close()
	raw, _ := io.ReadAll(r3.Body)
	expectedHTML := `<html><head><title>Emby</title></head><body>hi</body></html>`
	if string(raw) != expectedHTML || strings.Contains(string(raw), "__CIRRO_MEDIAWARP__") {
		t.Fatalf("expected HTML passthrough without injection, got %s", string(raw))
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

func TestMediaWarpFNTVStreamAndHTMLPassthrough(t *testing.T) {
	dir := t.TempDir()
	strmFile := filepath.Join(dir, "Movie.strm")
	_ = os.WriteFile(strmFile, []byte("https://cdn.fntv.example/dune.mkv"), 0o644)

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
		if r.URL.Path == "/web/modules/htmlvideoplayer/basehtmlplayer.js" {
			w.Header().Set("Content-Type", "application/javascript")
			_, _ = w.Write([]byte(`cors=mediaSource.IsRemote&&"DirectPlay"===playMethod?null:"anonymous";`))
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

	// 2. HTML passed through untouched
	r2, err := http.Get(proxySrv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer r2.Body.Close()
	body2, _ := io.ReadAll(r2.Body)
	if string(body2) != "<html><head></head><body>ok</body></html>" {
		t.Fatalf("expected clean HTML passthrough, got %s", string(body2))
	}

	// 3. basehtmlplayer.js CORS patch still works for 302 direct play
	r3, err := http.Get(proxySrv.URL + "/web/modules/htmlvideoplayer/basehtmlplayer.js")
	if err != nil {
		t.Fatal(err)
	}
	defer r3.Body.Close()
	js, _ := io.ReadAll(r3.Body)
	if string(js) != "cors=null;" {
		t.Fatalf("expected basehtmlplayer.js patched, got %s", string(js))
	}
}

func TestMediaWarpImageTieredCacheMemoryDiskAndETag(t *testing.T) {
	dir := t.TempDir()
	cacheDir := filepath.Join(dir, "mw-cache")
	var upCalls atomic.Int32
	imgPayload := bytes.Repeat([]byte{0xFF, 0xD8, 0xFF, 0xE0}, 128)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upCalls.Add(1)
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(imgPayload)
	}))
	defer upstream.Close()

	db, _ := store.Open(filepath.Join(dir, "img.db"))
	defer db.Close()
	mw := store.DefaultMediaWarpSettings()
	mw.CacheDir = cacheDir
	mw.ImageCacheEnabled = true
	mw.ImageCacheTTL = "24h"
	mw.ImageMemMaxMB = 8
	mw.ImageDiskEnabled = true
	mw.ImageDiskMaxMB = 32

	svc := NewService(db)
	u, _ := url.Parse(upstream.URL)
	proxy := httptest.NewServer(svc.NewProxyHandler(u, mw))
	defer proxy.Close()

	// 1. First fetch -> MISS
	r1, err := http.Get(proxy.URL + "/emby/Items/123/Images/Primary?maxWidth=300&tag=v1&api_key=aaa")
	if err != nil {
		t.Fatal(err)
	}
	etag := r1.Header.Get("ETag")
	b1, _ := io.ReadAll(r1.Body)
	_ = r1.Body.Close()
	if r1.Header.Get("X-Cirro-Cache") != "MISS" || !bytes.Equal(b1, imgPayload) || etag == "" || upCalls.Load() != 1 {
		t.Fatalf("unexpected 1st image fetch: cache=%s etag=%s calls=%d", r1.Header.Get("X-Cirro-Cache"), etag, upCalls.Load())
	}

	// 2. Different tag/api_key -> HIT-MEM (same cache key)
	r2, _ := http.Get(proxy.URL + "/emby/Items/123/Images/Primary?maxWidth=300&tag=v2&api_key=bbb")
	_, _ = io.ReadAll(r2.Body)
	_ = r2.Body.Close()
	if r2.Header.Get("X-Cirro-Cache") != "HIT-MEM" || upCalls.Load() != 1 {
		t.Fatalf("expected HIT-MEM ignoring tag/api_key: cache=%s calls=%d", r2.Header.Get("X-Cirro-Cache"), upCalls.Load())
	}

	// 3. ETag negotiation -> 304 Not Modified
	req304, _ := http.NewRequest(http.MethodGet, proxy.URL+"/emby/Items/123/Images/Primary?maxWidth=300", nil)
	req304.Header.Set("If-None-Match", etag)
	r304, _ := http.DefaultClient.Do(req304)
	_ = r304.Body.Close()
	if r304.StatusCode != http.StatusNotModified {
		t.Fatalf("expected 304 Not Modified, got %d", r304.StatusCode)
	}

	// 4. Different maxWidth -> MISS
	r3, _ := http.Get(proxy.URL + "/emby/Items/123/Images/Primary?maxWidth=600")
	_, _ = io.ReadAll(r3.Body)
	_ = r3.Body.Close()
	if r3.Header.Get("X-Cirro-Cache") != "MISS" || upCalls.Load() != 2 {
		t.Fatalf("expected MISS for different maxWidth: cache=%s calls=%d", r3.Header.Get("X-Cirro-Cache"), upCalls.Load())
	}

	// 5. FNTV image route cached too
	rf1, _ := http.Get(proxy.URL + "/v/api/v1/sys/img/ab/cd/poster123.jpg")
	_, _ = io.ReadAll(rf1.Body)
	_ = rf1.Body.Close()
	rf2, _ := http.Get(proxy.URL + "/v/api/v1/sys/img/ab/cd/poster123.jpg")
	_, _ = io.ReadAll(rf2.Body)
	_ = rf2.Body.Close()
	if rf1.Header.Get("X-Cirro-Cache") != "MISS" || rf2.Header.Get("X-Cirro-Cache") != "HIT-MEM" || upCalls.Load() != 3 {
		t.Fatalf("expected FNTV image MISS then HIT-MEM: %s %s calls=%d", rf1.Header.Get("X-Cirro-Cache"), rf2.Header.Get("X-Cirro-Cache"), upCalls.Load())
	}

	// 6. Simulate service restart (fresh empty memory cache pointing to same disk cache dir)
	svc2 := NewService(db)
	proxy2 := httptest.NewServer(svc2.NewProxyHandler(u, mw))
	defer proxy2.Close()

	rd1, _ := http.Get(proxy2.URL + "/emby/Items/123/Images/Primary?maxWidth=300")
	_, _ = io.ReadAll(rd1.Body)
	_ = rd1.Body.Close()
	if rd1.Header.Get("X-Cirro-Cache") != "HIT-DISK" || upCalls.Load() != 3 {
		t.Fatalf("expected HIT-DISK after restart without upstream call: cache=%s calls=%d", rd1.Header.Get("X-Cirro-Cache"), upCalls.Load())
	}
	rd2, _ := http.Get(proxy2.URL + "/emby/Items/123/Images/Primary?maxWidth=300")
	_, _ = io.ReadAll(rd2.Body)
	_ = rd2.Body.Close()
	if rd2.Header.Get("X-Cirro-Cache") != "HIT-MEM" {
		t.Fatalf("expected L1 backfill HIT-MEM after HIT-DISK, got %s", rd2.Header.Get("X-Cirro-Cache"))
	}

	// 7. ClearCache("image") wipes both memory and disk
	if err := svc2.ClearCache("image"); err != nil {
		t.Fatal(err)
	}
	ra, _ := http.Get(proxy2.URL + "/emby/Items/123/Images/Primary?maxWidth=300")
	_, _ = io.ReadAll(ra.Body)
	_ = ra.Body.Close()
	if ra.Header.Get("X-Cirro-Cache") != "MISS" || upCalls.Load() != 4 {
		t.Fatalf("expected MISS after ClearCache(image): cache=%s calls=%d", ra.Header.Get("X-Cirro-Cache"), upCalls.Load())
	}
}

func TestMediaWarpImageCacheSingleflightAndLRUEviction(t *testing.T) {
	var hits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		time.Sleep(40 * time.Millisecond)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(bytes.Repeat([]byte{0x89, 0x50}, 256))
	}))
	defer upstream.Close()

	db, _ := store.Open(filepath.Join(t.TempDir(), "sf.db"))
	defer db.Close()
	svc := NewService(db)
	mw := store.DefaultMediaWarpSettings()
	mw.ImageCacheEnabled = true
	mw.ImageDiskEnabled = false
	mw.ImageMemMaxMB = 4
	u, _ := url.Parse(upstream.URL)
	proxy := httptest.NewServer(svc.NewProxyHandler(u, mw))
	defer proxy.Close()

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := http.Get(proxy.URL + "/Items/99/Images/Primary")
			if err == nil {
				_, _ = io.ReadAll(resp.Body)
				_ = resp.Body.Close()
			}
		}()
	}
	wg.Wait()
	if hits.Load() != 1 {
		t.Fatalf("expected singleflight to collapse 8 image fetches into 1, got %d", hits.Load())
	}

	// Verify LRU eviction stays within maxMemBytes
	lru := NewTieredCache("lru-test", 1, false, "", 0)
	big := bytes.Repeat([]byte("x"), 600*1024)
	lru.Set("k1", &CachedResponse{StatusCode: 200, Body: big}, time.Hour)
	lru.Set("k2", &CachedResponse{StatusCode: 200, Body: big}, time.Hour)
	if lru.Stats().MemBytes > (1 << 20) {
		t.Fatalf("LRU exceeded 1 MiB budget: %d", lru.Stats().MemBytes)
	}
	if resp, _ := lru.Get("k1"); resp != nil {
		t.Fatalf("expected oldest key k1 evicted")
	}
	if resp, status := lru.Get("k2"); resp == nil || status != "HIT-MEM" {
		t.Fatalf("expected newest key k2 retained in memory")
	}
}

func TestSubtitleSRTAndVTT2ASSAndEncodings(t *testing.T) {
	// 1. Standard SRT with UTF-8 BOM, no leading blank line, multi-line cue, HTML tags, negative timestamp, trailing orphan number
	rawSRT := append([]byte{0xEF, 0xBB, 0xBF}, []byte("1\r\n-0:00:01,500 --> 00:00:03,259\r\n<b>第一行</b>\r\n<i><font color=\"#FF112233\">第二行</font></i>\r\n\r\n2\r\n")...)
	if !IsSRT(rawSRT) {
		t.Fatalf("expected IsSRT=true")
	}
	ass := string(SRT2ASS(rawSRT, nil))
	if !strings.Contains(ass, "Style: Default,楷体,20") {
		t.Fatalf("expected default MediaWarp style in ASS, got:\n%s", ass)
	}
	if !strings.Contains(ass, `Dialogue: 0,0:00:00.00,0:00:03.25,Default,,0,0,0,,{\b1}第一行{\b0}\N{\i1}{\c&H2211FF&}{\alpha&HCC&}第二行{\c}{\alpha}{\i0}`) {
		t.Fatalf("unexpected converted SRT->ASS dialogue:\n%s", ass)
	}
	if !strings.Contains(ass, "PlayResX: 1920") || !strings.Contains(ass, "ScaledBorderAndShadow: yes") {
		t.Fatalf("missing PlayRes/ScaledBorderAndShadow header in ASS:\n%s", ass)
	}

	// 2. GB18030 Chinese SRT
	gbkSRT, _, err := transform.Bytes(simplifiedchinese.GB18030.NewEncoder(), []byte("1\n00:00:02,000 --> 00:00:04,500\n你好世界\n"))
	if err != nil {
		t.Fatal(err)
	}
	assGBK := string(SRT2ASS(gbkSRT, nil))
	if !strings.Contains(assGBK, "你好世界") {
		t.Fatalf("expected GB18030 decoded Chinese text, got:\n%s", assGBK)
	}

	// 3. WebVTT with NOTE block and MM:SS.mmm timestamps
	vtt := []byte("WEBVTT\n\nNOTE ignore this comment\n\n01:02.345 --> 01:05.678 align:start position:10%\nHello\nWorld\n")
	if !IsVTT(vtt) {
		t.Fatalf("expected IsVTT=true")
	}
	assVTT := string(VTT2ASS(vtt, nil))
	if !strings.Contains(assVTT, `Dialogue: 0,0:01:02.34,0:01:05.67,Default,,0,0,0,,Hello\NWorld`) {
		t.Fatalf("unexpected VTT->ASS dialogue:\n%s", assVTT)
	}

	// 4. Existing ASS must pass through untouched
	existingASS := []byte("[Script Info]\nTitle: test\n\n[Events]\nDialogue: 0,0:00:01.00,0:00:02.00,Default,,0,0,0,,Hi\n")
	mw := store.DefaultMediaWarpSettings()
	out, kind, changed := TranscodeSubtitleToASS(existingASS, mw)
	if changed || kind != "" || !bytes.Equal(out, existingASS) {
		t.Fatalf("existing ASS must not be re-transcoded: changed=%v kind=%s", changed, kind)
	}
}

func TestMediaWarpSubtitleCacheTranscodeAndPlaybackInfo(t *testing.T) {
	dir := t.TempDir()
	cacheDir := filepath.Join(dir, "sub-cache")
	var subCalls atomic.Int32
	var lastSubPath atomic.Value
	var lastSubQuery atomic.Value

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "PlaybackInfo") {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"MediaSources": []map[string]any{
					{
						"Id":   "ms1",
						"Path": "/media/demo.mkv",
						"MediaStreams": []map[string]any{
							{
								"Type":        "Subtitle",
								"IsExternal":  true,
								"Codec":       "subrip",
								"DeliveryUrl": "/Videos/10/ms1/Subtitles/2/0/Stream.srt?api_key=tok1",
							},
							{
								"Type":        "Subtitle",
								"IsExternal":  false,
								"Codec":       "pgssub",
								"DeliveryUrl": "/Videos/10/ms1/Subtitles/3/0/Stream.sup",
							},
						},
					},
				},
			})
			return
		}
		if strings.Contains(r.URL.Path, "/Subtitles/") || strings.HasPrefix(r.URL.Path, "/v/api/v1/subtitle/dl/") {
			if r.Method == http.MethodHead {
				w.WriteHeader(http.StatusOK)
				return
			}
			subCalls.Add(1)
			lastSubPath.Store(r.URL.Path)
			lastSubQuery.Store(r.URL.RawQuery)
			w.Header().Set("Content-Type", "application/x-subrip")
			_, _ = w.Write([]byte("1\n00:00:01,000 --> 00:00:03,000\n测试字幕\n"))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer upstream.Close()

	db, _ := store.Open(filepath.Join(dir, "sub.db"))
	defer db.Close()
	mw := store.DefaultMediaWarpSettings()
	mw.CacheDir = cacheDir
	mw.SubtitleCacheEnabled = true
	mw.SubtitleCacheTTL = "2h"
	mw.SubtitleTranscodeEnabled = true
	mw.SubtitleSRT2ASS = true
	mw.SubtitleVTT2ASS = true
	mw.SubtitleRewritePlaybackInfo = true

	svc := NewService(db)
	u, _ := url.Parse(upstream.URL)
	proxy := httptest.NewServer(svc.NewProxyHandler(u, mw))
	defer proxy.Close()

	// 1. PlaybackInfo rewrites external SRT stream -> ASS with _mw_src_ext=srt, leaves PGS untouched
	pbResp, err := http.Get(proxy.URL + "/Items/10/PlaybackInfo")
	if err != nil {
		t.Fatal(err)
	}
	defer pbResp.Body.Close()
	var pb map[string]any
	_ = json.NewDecoder(pbResp.Body).Decode(&pb)
	streams := pb["MediaSources"].([]any)[0].(map[string]any)["MediaStreams"].([]any)
	s0 := streams[0].(map[string]any)
	s1 := streams[1].(map[string]any)
	if s0["Codec"] != "ass" || !strings.Contains(s0["DeliveryUrl"].(string), "/Stream.ass") || !strings.Contains(s0["DeliveryUrl"].(string), "_mw_src_ext=srt") {
		t.Fatalf("expected external SRT rewritten to ASS, got %+v", s0)
	}
	if s1["Codec"] != "pgssub" {
		t.Fatalf("internal PGS subtitle must stay untouched, got %+v", s1)
	}

	// 2. Request rewritten DeliveryUrl -> upstream fetches /Stream.srt without _mw_src_ext, client gets ASS
	subURL := proxy.URL + s0["DeliveryUrl"].(string)
	sr1, err := http.Get(subURL)
	if err != nil {
		t.Fatal(err)
	}
	sb1, _ := io.ReadAll(sr1.Body)
	_ = sr1.Body.Close()
	if gotPath := lastSubPath.Load().(string); !strings.HasSuffix(gotPath, "/Stream.srt") {
		t.Fatalf("expected upstream path restored to .srt, got %s", gotPath)
	}
	if gotQ := lastSubQuery.Load().(string); strings.Contains(gotQ, "_mw_src_ext") || !strings.Contains(gotQ, "api_key=tok1") {
		t.Fatalf("expected _mw_src_ext stripped while keeping api_key, got %s", gotQ)
	}
	if sr1.Header.Get("X-Cirro-Cache") != "MISS" || sr1.Header.Get("X-Cirro-Subtitle-Transcoded") != "srt2ass" || !strings.Contains(sr1.Header.Get("Content-Type"), "text/x-ssa") {
		t.Fatalf("unexpected subtitle transcode headers: cache=%s tx=%s ct=%s", sr1.Header.Get("X-Cirro-Cache"), sr1.Header.Get("X-Cirro-Subtitle-Transcoded"), sr1.Header.Get("Content-Type"))
	}
	if !strings.Contains(string(sb1), "Style: Default,楷体,20") || !strings.Contains(string(sb1), "测试字幕") {
		t.Fatalf("unexpected ASS body:\n%s", string(sb1))
	}

	// 3. Second fetch -> HIT-MEM (upstream call count stays 1)
	sr2, _ := http.Get(subURL)
	_, _ = io.ReadAll(sr2.Body)
	_ = sr2.Body.Close()
	if sr2.Header.Get("X-Cirro-Cache") != "HIT-MEM" || subCalls.Load() != 1 {
		t.Fatalf("expected subtitle HIT-MEM: cache=%s calls=%d", sr2.Header.Get("X-Cirro-Cache"), subCalls.Load())
	}

	// 4. Changing ASS style invalidates cache via fingerprint
	mwCustom := mw
	mwCustom.SubtitleASSStyle = []string{
		"Format: Name, Fontname, Fontsize, PrimaryColour, SecondaryColour, OutlineColour, BackColour, Bold, Italic, Underline, StrikeOut, ScaleX, ScaleY, Spacing, Angle, BorderStyle, Outline, Shadow, Alignment, MarginL, MarginR, MarginV, Encoding",
		"Style: Default,微软雅黑,24,&H00FFFFFF,&H00FFFFFF,&H00000000,&H02000000,0,0,0,0,100,100,0,0,1,2,0,2,10,10,15,1",
	}
	proxyCustom := httptest.NewServer(svc.NewProxyHandler(u, mwCustom))
	defer proxyCustom.Close()
	sr3, _ := http.Get(proxyCustom.URL + s0["DeliveryUrl"].(string))
	sb3, _ := io.ReadAll(sr3.Body)
	_ = sr3.Body.Close()
	if sr3.Header.Get("X-Cirro-Cache") != "MISS" || subCalls.Load() != 2 || !strings.Contains(string(sb3), "微软雅黑") {
		t.Fatalf("expected style change cache invalidation: cache=%s calls=%d", sr3.Header.Get("X-Cirro-Cache"), subCalls.Load())
	}

	// 5. FNTV subtitle route (/v/api/v1/subtitle/dl/sub01) transcodes & caches
	fn1, _ := http.Get(proxyCustom.URL + "/v/api/v1/subtitle/dl/sub01")
	fnb1, _ := io.ReadAll(fn1.Body)
	_ = fn1.Body.Close()
	fn2, _ := http.Get(proxyCustom.URL + "/v/api/v1/subtitle/dl/sub01")
	_, _ = io.ReadAll(fn2.Body)
	_ = fn2.Body.Close()
	if fn1.Header.Get("X-Cirro-Cache") != "MISS" || fn2.Header.Get("X-Cirro-Cache") != "HIT-MEM" || !strings.Contains(string(fnb1), "Dialogue: 0,0:00:01.00") {
		t.Fatalf("FNTV subtitle transcode/cache failed: h1=%s h2=%s", fn1.Header.Get("X-Cirro-Cache"), fn2.Header.Get("X-Cirro-Cache"))
	}

	// 6. Verify Stats() counters
	st := svc.Stats()
	if st.SubtitleMemHits != 2 || st.SubtitleTranscoded != 3 || st.SubtitleMisses != 3 {
		t.Fatalf("unexpected subtitle stats: %+v", st)
	}
}

func TestMediaWarp302AuthGuard(t *testing.T) {
	dir := t.TempDir()
	strmFile := filepath.Join(dir, "Movie.strm")
	_ = os.WriteFile(strmFile, []byte("https://cdn.example/secret.mkv"), 0o644)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "PlaybackInfo") {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"MediaSources": []map[string]any{{"Id": "ms1", "Path": strmFile}},
			})
			return
		}
		if r.URL.Query().Get("api_key") == "valid" {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer upstream.Close()

	db, _ := store.Open(filepath.Join(dir, "auth.db"))
	defer db.Close()
	svc := NewService(db)
	mw := store.DefaultMediaWarpSettings()
	mw.LanBypass = false
	mw.Prewarm = false
	u, _ := url.Parse(upstream.URL)
	h := svc.NewProxyHandler(u, mw)

	// Warm msPaths via PlaybackInfo
	recPB := httptest.NewRecorder()
	reqPB := httptest.NewRequest(http.MethodGet, "/emby/Items/42/PlaybackInfo", nil)
	h.ServeHTTP(recPB, reqPB)

	// Anonymous public request WITHOUT credential MUST NOT receive 302 redirect
	recAnon := httptest.NewRecorder()
	reqAnon := httptest.NewRequest(http.MethodGet, "/emby/Videos/42/stream?MediaSourceId=ms1", nil)
	reqAnon.RemoteAddr = "203.0.113.55:4444"
	h.ServeHTTP(recAnon, reqAnon)
	if recAnon.Code == http.StatusFound {
		t.Fatalf("anonymous public request must NOT hijack 302 direct URL")
	}

	// Authenticated request WITH api_key gets 302
	recAuth := httptest.NewRecorder()
	reqAuth := httptest.NewRequest(http.MethodGet, "/emby/Videos/42/stream?MediaSourceId=ms1&api_key=valid", nil)
	reqAuth.RemoteAddr = "203.0.113.55:4444"
	h.ServeHTTP(recAuth, reqAuth)
	if recAuth.Code != http.StatusFound || recAuth.Header().Get("Location") != "https://cdn.example/secret.mkv" {
		t.Fatalf("expected 302 for authenticated request, got %d %q", recAuth.Code, recAuth.Header().Get("Location"))
	}
}

func TestMediaWarpImageOriginalAndContentEncodingIsolation(t *testing.T) {
	var calls atomic.Int32
	var lastQuery atomic.Value
	var lastAE atomic.Value
	imgBytes := bytes.Repeat([]byte{0xFF, 0xD8, 0xFF, 0xE1}, 64)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		lastQuery.Store(r.URL.RawQuery)
		lastAE.Store(r.Header.Get("Accept-Encoding"))
		// Return gzip-encoded payload to verify transparent decompression before caching
		var buf bytes.Buffer
		gw := gzip.NewWriter(&buf)
		_, _ = gw.Write(imgBytes)
		_ = gw.Close()
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("Content-Encoding", "gzip")
		_, _ = w.Write(buf.Bytes())
	}))
	defer upstream.Close()

	db, _ := store.Open(filepath.Join(t.TempDir(), "orig.db"))
	defer db.Close()
	svc := NewService(db)
	mw := store.DefaultMediaWarpSettings()
	mw.ImageCacheEnabled = true
	mw.ImageDiskEnabled = false
	mw.ImageOriginal = true
	u, _ := url.Parse(upstream.URL)
	proxy := httptest.NewServer(svc.NewProxyHandler(u, mw))
	defer proxy.Close()

	// Client 1 requests br encoding with maxWidth=300
	req1, _ := http.NewRequest(http.MethodGet, proxy.URL+"/Items/77/Images/Primary?maxWidth=300&quality=70", nil)
	req1.Header.Set("Accept-Encoding", "br, gzip")
	r1, err := http.DefaultClient.Do(req1)
	if err != nil {
		t.Fatal(err)
	}
	b1, _ := io.ReadAll(r1.Body)
	_ = r1.Body.Close()
	if gotQ := lastQuery.Load().(string); strings.Contains(gotQ, "maxWidth") || strings.Contains(gotQ, "quality") {
		t.Fatalf("ImageOriginal should strip resize query params, got %q", gotQ)
	}
	if gotAE := lastAE.Load().(string); gotAE != "identity" {
		t.Fatalf("expected upstream Accept-Encoding=identity, got %q", gotAE)
	}
	if r1.Header.Get("Content-Encoding") != "" || !bytes.Equal(b1, imgBytes) {
		t.Fatalf("expected decompressed plain image bytes cached, enc=%q len=%d", r1.Header.Get("Content-Encoding"), len(b1))
	}

	// Client 2 with different maxWidth & plain Accept-Encoding hits SAME cached original
	req2, _ := http.NewRequest(http.MethodGet, proxy.URL+"/Items/77/Images/Primary?MaxWidth=1200", nil)
	req2.Header.Set("Accept-Encoding", "identity")
	r2, _ := http.DefaultClient.Do(req2)
	b2, _ := io.ReadAll(r2.Body)
	_ = r2.Body.Close()
	if r2.Header.Get("X-Cirro-Cache") != "HIT-MEM" || calls.Load() != 1 || !bytes.Equal(b2, imgBytes) {
		t.Fatalf("expected shared HIT-MEM original: cache=%s calls=%d", r2.Header.Get("X-Cirro-Cache"), calls.Load())
	}
}

func TestMediaWarpHeadAndWeakETag304(t *testing.T) {
	if !matchIfNoneMatch(`"other", W/"abc123"`, `"abc123"`) {
		t.Fatalf("expected weak multi-value ETag match")
	}
	if !matchIfNoneMatch(`*`, `"xyz"`) {
		t.Fatalf("expected wildcard ETag match")
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("ETag", `W/"img-v1"`)
		_, _ = w.Write([]byte("jpegdata"))
	}))
	defer upstream.Close()
	db, _ := store.Open(filepath.Join(t.TempDir(), "etag.db"))
	defer db.Close()
	svc := NewService(db)
	mw := store.DefaultMediaWarpSettings()
	mw.ImageDiskEnabled = false
	u, _ := url.Parse(upstream.URL)
	proxy := httptest.NewServer(svc.NewProxyHandler(u, mw))
	defer proxy.Close()

	// HEAD populates & returns empty body with Content-Length
	reqH, _ := http.NewRequest(http.MethodHead, proxy.URL+"/Items/5/Images/Primary", nil)
	rh, _ := http.DefaultClient.Do(reqH)
	hb, _ := io.ReadAll(rh.Body)
	_ = rh.Body.Close()
	if len(hb) != 0 || rh.Header.Get("Content-Length") != "8" {
		t.Fatalf("expected empty HEAD body with Content-Length=8, got len=%d cl=%s", len(hb), rh.Header.Get("Content-Length"))
	}

	// Weak ETag list returns 304
	req304, _ := http.NewRequest(http.MethodGet, proxy.URL+"/Items/5/Images/Primary", nil)
	req304.Header.Set("If-None-Match", `"old", "img-v1"`)
	r304, _ := http.DefaultClient.Do(req304)
	_ = r304.Body.Close()
	if r304.StatusCode != http.StatusNotModified {
		t.Fatalf("expected 304 for weak ETag list, got %d", r304.StatusCode)
	}
}

func TestSubtitleEdgeCases(t *testing.T) {
	// 1. Unnumbered SRT with 1-digit millis, HTML entities, </font> reset
	unnum := []byte("00:00:01,5 --> 00:00:03,20\n<font color='#FF0000'>A &amp; B</font> normal\n")
	if !IsSRT(unnum) {
		t.Fatalf("expected unnumbered SRT with 1-digit millis detected")
	}
	ass := string(SRT2ASS(unnum, nil))
	if !strings.Contains(ass, `0:00:01.50,0:00:03.20,Default,,0,0,0,,{\c&H0000FF&}A & B{\c} normal`) {
		t.Fatalf("unexpected unnumbered SRT->ASS:\n%s", ass)
	}

	// 2. UTF-16LE without BOM
	plain := "1\n00:00:01,000 --> 00:00:02,000\nHello UTF16\n"
	utf16NoBOM := make([]byte, 0, len(plain)*2)
	for _, r := range plain {
		utf16NoBOM = append(utf16NoBOM, byte(r), 0)
	}
	ass16 := string(SRT2ASS(utf16NoBOM, nil))
	if !strings.Contains(ass16, "Hello UTF16") {
		t.Fatalf("expected UTF-16LE no-BOM decoded, got:\n%s", ass16)
	}

	// 3. VTT inline voice/color tags stripped cleanly
	vtt := []byte("WEBVTT\n\n00:01.000 --> 00:02.500\n<v Alice><c.yellow>Hi &lt;there&gt;</c></v>\n")
	assVTT := string(VTT2ASS(vtt, nil))
	if !strings.Contains(assVTT, "Hi <there>") || strings.Contains(assVTT, "<v Alice>") || strings.Contains(assVTT, "<c.yellow>") {
		t.Fatalf("expected VTT tags stripped & entities unescaped, got:\n%s", assVTT)
	}
}

func TestRound4SecurityAndConcurrencyRegressions(t *testing.T) {
	// 1. ASS injection & entity newline forgery must be neutralized
	malicious := []byte("1\n00:00:01,000 --> 00:00:03,000\n{\\p1}fake &#123;\\fnBad&#125;&#10;Dialogue: 0,0:00:00.00,9:00:00.00,Default,,0,0,0,,INJECTED\n")
	ass := string(SRT2ASS(malicious, []string{"Style: Default,Arial,20,&H00FFFFFF,&H00FFFFFF,&H00000000,&H00000000,0,0,0,0,100,100,0,0,1,1,0,2,10,10,10,1", "[Events]\nInjected: 1"}))
	if strings.Contains(ass, `{\p1}`) || strings.Contains(ass, `{\fnBad}`) || strings.Count(ass, "\nDialogue: ") != 1 || strings.Contains(ass, "Injected: 1") {
		t.Fatalf("ASS injection/forgery was not blocked:\n%s", ass)
	}

	// 2. Empty/NOTE-only VTT returns changed=false; STYLE1 cue ID is NOT skipped
	mw := store.DefaultMediaWarpSettings()
	mw.SubtitleTranscodeEnabled = true
	mw.SubtitleVTT2ASS = true
	if _, _, changed := TranscodeSubtitleToASS([]byte("WEBVTT\n\nNOTE just a comment\n"), mw); changed {
		t.Fatalf("NOTE-only VTT must not transcode")
	}
	vttCueID := []byte("WEBVTT\n\nSTYLE1\n00:01.000 --> 00:02.000\nValid cue\n")
	if out, _, changed := TranscodeSubtitleToASS(vttCueID, mw); !changed || !strings.Contains(string(out), "Valid cue") {
		t.Fatalf("STYLE1 cue identifier must not be skipped: changed=%v out=%s", changed, string(out))
	}

	// 3. Invalid timecodes (mm>=60 or end<=start) are skipped
	badTime := []byte("1\n00:99:01,000 --> 00:00:02,000\nBad\n\n2\n00:00:05,000 --> 00:00:02,000\nRev\n")
	if _, _, changed := TranscodeSubtitleToASS(badTime, mw); changed {
		t.Fatalf("invalid/reversed timecodes must not produce dialogues")
	}

	// 4. SSRF private IP blocker
	if !isBlockedSSRFIp(net.ParseIP("127.0.0.1")) || !isBlockedSSRFIp(net.ParseIP("169.254.169.254")) || !isBlockedSSRFIp(net.ParseIP("10.0.0.5")) {
		t.Fatalf("expected private/link-local IPs to be blocked")
	}
	if isBlockedSSRFIp(net.ParseIP("1.1.1.1")) {
		t.Fatalf("expected public IP 1.1.1.1 to be allowed")
	}

	// 5. readSafeStrmFirstLine rejects '..' and oversized files
	if _, ok := readSafeStrmFirstLine("/tmp/../etc/passwd.strm"); ok {
		t.Fatalf("expected .. path rejected")
	}
	bigFile := filepath.Join(t.TempDir(), "big.strm")
	_ = os.WriteFile(bigFile, bytes.Repeat([]byte("a"), 70<<10), 0o644)
	if _, ok := readSafeStrmFirstLine(bigFile); ok {
		t.Fatalf("expected >64KiB .strm rejected")
	}

	// 6. TieredCache concurrent Get/Set/Clear/Configure under -race & orphaned .tmp cleanup
	cdir := t.TempDir()
	tc := NewTieredCache("r4-race", 2, true, cdir, 4)
	tmpFile := filepath.Join(cdir, ".mw-orphan.tmp")
	_ = os.WriteFile(tmpFile, []byte("junk"), 0o644)
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				k := fmt.Sprintf("k-%d-%d", id, i%8)
				tc.Set(k, &CachedResponse{StatusCode: 200, Body: []byte("hello"), Header: http.Header{"Content-Type": {"image/jpeg"}}}, time.Hour)
				_, _ = tc.Get(k)
				if i%17 == 0 {
					_ = tc.Clear()
				}
			}
		}(g)
	}
	wg.Wait()
	_ = tc.Clear()
	if _, err := os.Stat(tmpFile); err == nil {
		t.Fatalf("expected Clear() to remove orphaned .mw-*.tmp file")
	}

	// 7. resolveOwnPlayURL blocks external host & invalid signature
	db, err := store.Open(filepath.Join(t.TempDir(), "mw.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	svc := NewService(db)
	mwOwn := store.DefaultMediaWarpSettings()
	mwOwn.Enabled = true
	mwOwn.BaseURL = "http://cirro.local:8086"
	mwOwn.SignEnabled = true
	mwOwn.SignSecret = "test-secret"
	if _, ok := svc.resolveOwnPlayURL(context.Background(), "https://evil.example/play/id/s1/f1", mwOwn); ok {
		t.Fatalf("external host /play/ URL must not be resolved")
	}
	if _, ok := svc.resolveOwnPlayURL(context.Background(), "http://cirro.local:8086/play/s/0/BAD/id/s1/f1", mwOwn); ok {
		t.Fatalf("expired/invalid signed /play/ URL must not be resolved")
	}
}

func TestMultiPortProxyInstancesAndConflict(t *testing.T) {
	upA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Up", "A")
		_, _ = w.Write([]byte("from-emby-A"))
	}))
	defer upA.Close()
	upB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Up", "B")
		_, _ = w.Write([]byte("from-jellyfin-B"))
	}))
	defer upB.Close()

	pickFreePort := func() int {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		port := ln.Addr().(*net.TCPAddr).Port
		_ = ln.Close()
		return port
	}
	portA := pickFreePort()
	portB := pickFreePort()
	for portB == portA {
		portB = pickFreePort()
	}

	db, err := store.Open(filepath.Join(t.TempDir(), "mp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	svc := NewService(db)
	defer svc.StopProxy()

	// Intentionally leave legacy ProxyEnabled=false to verify multi-instance SyncProxy logic
	mw := store.DefaultMediaWarpSettings()
	mw.ProxyEnabled = false
	mw.ProxyInstances = []store.ProxyInstance{
		{ID: "inst_a", Name: "Emby A", Enabled: true, Bind: "127.0.0.1", Port: portA, Upstream: upA.URL, ServerType: "emby"},
		{ID: "inst_b", Name: "Jellyfin B", Enabled: true, Bind: "127.0.0.1", Port: portB, Upstream: upB.URL, ServerType: "jellyfin"},
	}
	if err := db.SaveMediaWarpSettings(mw); err != nil {
		t.Fatal(err)
	}
	if err := svc.SyncProxy(); err != nil {
		t.Fatalf("SyncProxy failed: %v", err)
	}

	st := svc.Stats()
	if !st.ProxyRunning || len(st.ProxyInstances) != 2 {
		t.Fatalf("expected 2 running proxy instances, got running=%v list=%+v", st.ProxyRunning, st.ProxyInstances)
	}
	for _, pi := range st.ProxyInstances {
		if !pi.Running {
			t.Fatalf("expected instance %s running, got %+v", pi.ID, pi)
		}
	}

	checkProxy := func(port int, wantUp, wantBody string) {
		resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/ping", port))
		if err != nil {
			t.Fatalf("request to port %d failed: %v", port, err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.Header.Get("X-Up") != wantUp || string(b) != wantBody {
			t.Fatalf("port %d unexpected response: X-Up=%q body=%q", port, resp.Header.Get("X-Up"), string(b))
		}
	}
	checkProxy(portA, "A", "from-emby-A")
	checkProxy(portB, "B", "from-jellyfin-B")

	// Duplicate port conflict (even across different bind addresses) must return an error
	mwConflict := mw
	mwConflict.ProxyInstances = []store.ProxyInstance{
		{ID: "c1", Name: "C1", Enabled: true, Bind: "0.0.0.0", Port: portA, Upstream: upA.URL},
		{ID: "c2", Name: "C2", Enabled: true, Bind: "127.0.0.1", Port: portA, Upstream: upB.URL},
	}
	if err := svc.StartProxy(mwConflict); err == nil {
		t.Fatalf("expected port conflict error when two instances share port %d", portA)
	}

	// Disabling all instances stops listeners via SyncProxy
	mw.ProxyInstances[0].Enabled = false
	mw.ProxyInstances[1].Enabled = false
	if err := db.SaveMediaWarpSettings(mw); err != nil {
		t.Fatal(err)
	}
	if err := svc.SyncProxy(); err != nil {
		t.Fatalf("SyncProxy stop failed: %v", err)
	}
	if st2 := svc.Stats(); st2.ProxyRunning {
		t.Fatalf("expected ProxyRunning=false after disabling all instances, got %+v", st2)
	}

	// SSRF reserved IP blocks (100.64.0.0/10 Alibaba metadata & 0.0.0.0/8)
	for _, blocked := range []string{"100.100.100.200", "100.64.0.1", "0.0.0.1", "198.18.0.1", "127.0.0.1", "169.254.169.254"} {
		if !isBlockedSSRFIp(net.ParseIP(blocked)) {
			t.Fatalf("expected SSRF IP %s to be blocked", blocked)
		}
	}

	// Empty whitelist must fail-closed
	if ClientAllowed("Infuse/8.0", "", "whitelist", nil) || ClientAllowed("Infuse/8.0", "", "whitelist", []string{"  "}) {
		t.Fatalf("empty whitelist must fail-closed")
	}

	// Duplicate instance IDs must return error without leaking listener
	mwDupID := mw
	mwDupID.ProxyInstances = []store.ProxyInstance{
		{ID: "dup", Name: "D1", Enabled: true, Bind: "127.0.0.1", Port: portA, Upstream: upA.URL},
		{ID: "dup", Name: "D2", Enabled: true, Bind: "127.0.0.1", Port: portB, Upstream: upB.URL},
	}
	if err := svc.StartProxy(mwDupID); err == nil {
		t.Fatalf("expected duplicate instance ID error")
	}
	svc.StopProxy()
	if st3 := svc.Stats(); len(st3.ProxyInstances) != 0 {
		t.Fatalf("StopProxy must clear stale proxy status entries, got %+v", st3.ProxyInstances)
	}
}

func TestNight2MediaWarpPerfAndHardening(t *testing.T) {
	// 1. verifyUpstreamCred 60s cache collapses repeated HEAD probes
	dir := t.TempDir()
	strmFile := filepath.Join(dir, "Cached.strm")
	_ = os.WriteFile(strmFile, []byte("https://cdn.example/cached.mkv"), 0o644)

	var headHits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "PlaybackInfo") {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"MediaSources": []map[string]any{{"Id": "ms9", "Path": strmFile}}})
			return
		}
		if r.Method == http.MethodHead {
			headHits.Add(1)
			if r.URL.Query().Get("api_key") == "oktok" {
				w.WriteHeader(http.StatusOK)
			} else {
				w.WriteHeader(http.StatusUnauthorized)
			}
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer up.Close()

	db, _ := store.Open(filepath.Join(dir, "n2.db"))
	defer db.Close()
	svc := NewService(db)
	mw := store.DefaultMediaWarpSettings()
	mw.LanBypass = false
	mw.Prewarm = false
	u, _ := url.Parse(up.URL)
	h := svc.NewProxyHandler(u, mw)

	pbRec := httptest.NewRecorder()
	h.ServeHTTP(pbRec, httptest.NewRequest(http.MethodGet, "/emby/Items/9/PlaybackInfo", nil))
	if pbRec.Code != http.StatusOK {
		t.Fatalf("playback info failed: %d", pbRec.Code)
	}
	// Fail-closed: 404/405 responses from upstream must NOT authenticate fake credentials.
	badUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "PlaybackInfo") {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"MediaSources": []map[string]any{{"Id": "ms9b", "Path": strmFile}}})
			return
		}
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer badUp.Close()
	bu, _ := url.Parse(badUp.URL)
	if svc.verifyUpstreamCred(context.Background(), bu, httptest.NewRequest(http.MethodGet, "/emby/Videos/9/stream?api_key=fake405", nil)) {
		t.Fatalf("verifyUpstreamCred must fail-closed on HTTP 405")
	}
	for i := 0; i < 5; i++ {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/emby/Videos/9/stream?MediaSourceId=ms9&api_key=oktok", nil)
		req.RemoteAddr = "203.0.113.20:5555"
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusFound {
			t.Fatalf("call %d expected 302, got %d", i, rec.Code)
		}
	}
	if headHits.Load() != 1 {
		t.Fatalf("expected cred cache to collapse 5 HEAD probes to 1, got %d", headHits.Load())
	}

	// 2. StartProxy incremental diff reload keeps unchanged instance A server pointer intact
	lnA, _ := net.Listen("tcp", "127.0.0.1:0")
	portA := lnA.Addr().(*net.TCPAddr).Port
	_ = lnA.Close()
	lnB, _ := net.Listen("tcp", "127.0.0.1:0")
	portB := lnB.Addr().(*net.TCPAddr).Port
	_ = lnB.Close()
	mwInc := mw
	mwInc.ProxyInstances = []store.ProxyInstance{
		{ID: "a", Name: "A", Enabled: true, Bind: "127.0.0.1", Port: portA, Upstream: up.URL},
		{ID: "b", Name: "B", Enabled: true, Bind: "127.0.0.1", Port: portB, Upstream: up.URL},
	}
	if err := svc.StartProxy(mwInc); err != nil {
		t.Fatalf("initial StartProxy failed: %v", err)
	}
	svc.proxyMu.Lock()
	srvABefore := svc.proxyServers["a"]
	srvBBefore := svc.proxyServers["b"]
	svc.proxyMu.Unlock()

	mwInc.ProxyInstances[1].Upstream = up.URL + "/sub"
	if err := svc.StartProxy(mwInc); err != nil {
		t.Fatalf("incremental StartProxy failed: %v", err)
	}
	svc.proxyMu.Lock()
	srvAAfter := svc.proxyServers["a"]
	srvBAfter := svc.proxyServers["b"]
	svc.proxyMu.Unlock()
	if srvAAfter != srvABefore {
		t.Fatalf("unchanged proxy instance A should NOT be restarted during incremental reload")
	}
	if srvBAfter == srvBBefore {
		t.Fatalf("changed proxy instance B MUST be restarted during incremental reload")
	}
	svc.StopProxy()

	// 3. Concurrent L2 cache reads/writes + eviction race check
	tc := NewTieredCache("race", 1, true, filepath.Join(dir, "l2"), 1)
	var wg sync.WaitGroup
	for g := 0; g < 6; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			payload := bytes.Repeat([]byte{byte('A' + id)}, 4096)
			for i := 0; i < 20; i++ {
				k := fmt.Sprintf("k_%d_%d", id, i)
				tc.Set(k, &CachedResponse{StatusCode: 200, Header: make(http.Header), Body: payload}, time.Hour)
				_, _ = tc.Get(k)
				if i%5 == 0 {
					tc.evictDiskIfNeeded()
				}
			}
		}(g)
	}
	wg.Wait()

	// 4. BOM-less CJK-heavy UTF-16LE SRT decodes properly & >8 MiB subtitle skips transcode
	srtText := "1\n00:00:01,000 --> 00:00:03,000\n这是一段用来测试无字节序标记的长中文对白内容确保不会误判为国标编码\n"
	utf16LE := make([]byte, 0, len(srtText)*2)
	for _, r := range srtText {
		utf16LE = append(utf16LE, byte(r), byte(r>>8))
	}
	ass := SRT2ASS(utf16LE, nil)
	if !strings.Contains(string(ass), "长中文对白内容确保不会误判") {
		t.Fatalf("BOM-less UTF-16LE CJK subtitle decoded wrong: %s", string(ass))
	}
	huge := bytes.Repeat([]byte("a"), maxSubtitleTranscodeBytes+10)
	if _, _, changed := TranscodeSubtitleToASS(huge, mw); changed {
		t.Fatalf("oversized >8 MiB subtitle must NOT be transcoded")
	}
}

func TestNASRound3Emby410EncodingAndImagePatterns(t *testing.T) {
	// 1. Accept-Encoding narrowing helper
	if got := normalizeRewriteAcceptEncoding("gzip, deflate, br, zstd"); got != "gzip" {
		t.Fatalf("expected gzip, got %q", got)
	}
	if got := normalizeRewriteAcceptEncoding("br, zstd"); got != "identity" {
		t.Fatalf("expected identity when only br/zstd sent, got %q", got)
	}
	if got := normalizeRewriteAcceptEncoding("gzip;q=0, br"); got != "identity" {
		t.Fatalf("expected identity when gzip;q=0, got %q", got)
	}
	if got := normalizeRewriteAcceptEncoding("gzip"); got != "gzip" {
		t.Fatalf("expected pure gzip untouched, got %q", got)
	}

	// 2. Upstream verifies narrowed Accept-Encoding on rewrite endpoints, untouched passthrough on others,
	//    and returns gzip-encoded PlaybackInfo that ModifyResponse decodes and rewrites properly.
	var lastAE sync.Map
	imgPNG := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0, 0, 0, 1}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastAE.Store(r.URL.Path, r.Header.Get("Accept-Encoding"))
		switch {
		case reEmbyPlaybackInfo.MatchString(r.URL.Path):
			w.Header().Set("Content-Type", "application/json")
			raw := []byte(`{"MediaSources":[{"Id":"m1","Path":"/v/a.mkv","SupportsTranscoding":true}]}`)
			if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
				w.Header().Set("Content-Encoding", "gzip")
				gz := gzip.NewWriter(w)
				_, _ = gz.Write(raw)
				_ = gz.Close()
				return
			}
			_, _ = w.Write(raw)
			return
		case r.URL.Path == "/web/modules/htmlvideoplayer/basehtmlplayer.js":
			w.Header().Set("Content-Type", "application/x-javascript")
			_, _ = w.Write([]byte(`BaseHtmlPlayer.prototype.getCrossOriginValue=function(m,p){return p==="DirectPlay"?null:"anonymous"}`))
			return
		case strings.Contains(r.URL.Path, "/Images/"):
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(imgPNG)
			return
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Version":"4.10.3.0"}`))
		}
	}))
	defer up.Close()

	db, err := store.Open(filepath.Join(t.TempDir(), "r3.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	svc := NewService(db)
	mw := store.DefaultMediaWarpSettings()
	mw.DisableTranscode = true
	mw.ForceDirectPlay = true
	mw.ImageCacheEnabled = true
	mw.ImageMemMaxMB = 16
	mw.Prewarm = false
	u, _ := url.Parse(up.URL)
	proxy := httptest.NewServer(svc.NewProxyHandler(u, mw))
	defer proxy.Close()

	client := &http.Client{}
	doReq := func(p, ae string) *http.Response {
		req, _ := http.NewRequest(http.MethodGet, proxy.URL+p, nil)
		if ae != "" {
			req.Header.Set("Accept-Encoding", ae)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("GET %s failed: %v", p, err)
		}
		return resp
	}

	// PlaybackInfo receives br,zstd,deflate,gzip -> upstream sees gzip, response decoded & rewritten
	rPB := doReq("/emby/Items/42/PlaybackInfo", "br, zstd, deflate, gzip")
	pbBody, _ := io.ReadAll(rPB.Body)
	_ = rPB.Body.Close()
	if ae, _ := lastAE.Load("/emby/Items/42/PlaybackInfo"); ae != "gzip" {
		t.Fatalf("PlaybackInfo upstream Accept-Encoding should be gzip, got %v", ae)
	}
	if !strings.Contains(string(pbBody), `"SupportsTranscoding":false`) {
		t.Fatalf("gzipped PlaybackInfo should be rewritten, got %s", string(pbBody))
	}

	// basehtmlplayer.js with br,zstd only -> upstream sees identity, crossOrigin method patched
	rJS := doReq("/web/modules/htmlvideoplayer/basehtmlplayer.js", "br, zstd")
	jsBody, _ := io.ReadAll(rJS.Body)
	_ = rJS.Body.Close()
	if ae, _ := lastAE.Load("/web/modules/htmlvideoplayer/basehtmlplayer.js"); ae != "identity" {
		t.Fatalf("basehtmlplayer.js upstream Accept-Encoding should be identity, got %v", ae)
	}
	if strings.Contains(string(jsBody), `"anonymous"`) {
		t.Fatalf("expected anonymous removed in getCrossOriginValue, got %s", string(jsBody))
	}

	// Passthrough endpoint keeps client Accept-Encoding unchanged
	rInfo := doReq("/emby/System/Info/Public", "gzip, deflate, br, zstd")
	_ = rInfo.Body.Close()
	if ae, _ := lastAE.Load("/emby/System/Info/Public"); ae != "gzip, deflate, br, zstd" {
		t.Fatalf("passthrough Accept-Encoding should stay intact, got %v", ae)
	}

	// Extended Emby image patterns hit L1 cache on second request
	imgPaths := []string{
		"/emby/Users/u12345/Images/Primary",
		"/emby/Persons/%E6%A2%81%E6%9C%9D%E4%BC%9F/Images/Primary",
		"/emby/Genres/Action/Images/Primary",
		"/emby/Studios/A24/Images/Primary",
		"/emby/Artists/Jay/Images/Primary",
		"/emby/Years/2026/Images/Primary",
	}
	for _, ip := range imgPaths {
		r1 := doReq(ip, "")
		_ = r1.Body.Close()
		if r1.Header.Get("X-Cirro-Cache") != "MISS" {
			t.Fatalf("%s first request expected MISS, got %q", ip, r1.Header.Get("X-Cirro-Cache"))
		}
		r2 := doReq(ip, "")
		_ = r2.Body.Close()
		if r2.Header.Get("X-Cirro-Cache") != "HIT-MEM" {
			t.Fatalf("%s second request expected HIT-MEM, got %q", ip, r2.Header.Get("X-Cirro-Cache"))
		}
	}

	// Traversal segment must NOT enter image cache handler
	if !hasDotDotSegment("/emby/Users/../secret/Images/Primary") {
		t.Fatalf("expected hasDotDotSegment to catch ..")
	}
}

func TestNASRound7SubtitleNamespaceFallbackDiskCacheAndPathSign(t *testing.T) {
	dir := t.TempDir()
	cacheDir := filepath.Join(dir, "mw-cache")
	srtUTF8 := "1\n00:00:01,000 --> 00:00:03,000\n你好，Cirro 动态字幕！\n"
	vttSample := "WEBVTT\n\n00:01.000 --> 00:03.500\n<v Alice>Hello WebVTT</v>\n"

	var subHits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/emby/Items/77/PlaybackInfo":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"MediaSources":[{"Id":"ms77","Path":"/v/demo.mkv","MediaStreams":[{"Type":"Subtitle","IsExternal":true,"Codec":"subrip","DeliveryUrl":"/emby/Videos/77/ms77/Subtitles/0/Stream.srt?api_key=abc"}]}]}`))
		case "/emby/Videos/77/ms77/Subtitles/0/Stream.srt":
			subHits.Add(1)
			w.Header().Set("Content-Type", "application/x-subrip")
			_, _ = w.Write([]byte(srtUTF8))
		case "/emby/Videos/77/ms77/Subtitles/1/Stream.vtt":
			subHits.Add(1)
			w.Header().Set("Content-Type", "text/vtt")
			_, _ = w.Write([]byte(vttSample))
		default:
			http.NotFound(w, r)
		}
	}))
	defer up.Close()

	db, err := store.Open(filepath.Join(dir, "r7.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	mw := store.DefaultMediaWarpSettings()
	mw.CacheDir = cacheDir
	mw.SubtitleCacheEnabled = true
	mw.SubtitleDiskEnabled = true
	mw.SubtitleMemMaxMB = 8
	mw.SubtitleDiskMaxMB = 32
	mw.SubtitleTranscodeEnabled = true
	mw.SubtitleSRT2ASS = true
	mw.SubtitleVTT2ASS = true
	mw.SubtitleRewritePlaybackInfo = true
	mw.SubtitleCacheTTL = "24h"
	mw.Prewarm = false
	_ = db.SaveMediaWarpSettings(mw)

	svc1 := NewService(db)
	svc1.SetCacheDir(cacheDir)
	u, _ := url.Parse(up.URL)
	px1 := httptest.NewServer(svc1.NewProxyHandler(u, mw))
	defer px1.Close()

	// 1. PlaybackInfo rewrites SRT delivery URL to .ass?_mw_src_ext=srt and stores mapping with full mediaWarpNamespace
	rPB, err := http.Get(px1.URL + "/emby/Items/77/PlaybackInfo")
	if err != nil {
		t.Fatal(err)
	}
	pbRaw, _ := io.ReadAll(rPB.Body)
	_ = rPB.Body.Close()
	if !strings.Contains(string(pbRaw), "Stream.ass") || !strings.Contains(string(pbRaw), "_mw_src_ext=srt") {
		t.Fatalf("expected rewritten subtitle url in PlaybackInfo, got %s", string(pbRaw))
	}

	// 2. Client STRIPS _mw_src_ext query param; namespace fallback MUST resolve original Stream.srt and transcode!
	rSub1, err := http.Get(px1.URL + "/emby/Videos/77/ms77/Subtitles/0/Stream.ass")
	if err != nil {
		t.Fatal(err)
	}
	subBody1, _ := io.ReadAll(rSub1.Body)
	_ = rSub1.Body.Close()
	if rSub1.StatusCode != 200 || rSub1.Header.Get("X-Cirro-Subtitle-Transcoded") != "srt2ass" || rSub1.Header.Get("X-Cirro-Cache") != "MISS" {
		t.Fatalf("expected 200 srt2ass MISS via namespace fallback, got status=%d trans=%q cache=%q body=%s",
			rSub1.StatusCode, rSub1.Header.Get("X-Cirro-Subtitle-Transcoded"), rSub1.Header.Get("X-Cirro-Cache"), string(subBody1))
	}
	if !strings.Contains(string(subBody1), "你好，Cirro 动态字幕！") {
		t.Fatalf("transcoded ASS missing dialogue: %s", string(subBody1))
	}

	// Also verify VTT -> ASS dynamic transcode
	rVTT, err := http.Get(px1.URL + "/emby/Videos/77/ms77/Subtitles/1/Stream.vtt")
	if err != nil {
		t.Fatal(err)
	}
	vttBody, _ := io.ReadAll(rVTT.Body)
	_ = rVTT.Body.Close()
	if rVTT.StatusCode != 200 || rVTT.Header.Get("X-Cirro-Subtitle-Transcoded") != "vtt2ass" || !strings.Contains(string(vttBody), "Hello WebVTT") {
		t.Fatalf("expected vtt2ass transcode, status=%d trans=%q body=%s", rVTT.StatusCode, rVTT.Header.Get("X-Cirro-Subtitle-Transcoded"), string(vttBody))
	}

	// 3. Simulated restart: new Service instance hits L2 disk cache (HIT-DISK) without upstream call
	svc2 := NewService(db)
	svc2.SetCacheDir(cacheDir)
	px2 := httptest.NewServer(svc2.NewProxyHandler(u, mw))
	defer px2.Close()
	hitsBeforeRestart := subHits.Load()
	rDisk, err := http.Get(px2.URL + "/emby/Videos/77/ms77/Subtitles/0/Stream.ass?_mw_src_ext=srt")
	if err != nil {
		t.Fatal(err)
	}
	_ = rDisk.Body.Close()
	if rDisk.Header.Get("X-Cirro-Cache") != "HIT-DISK" || subHits.Load() != hitsBeforeRestart {
		t.Fatalf("expected HIT-DISK after restart without upstream fetch, cache=%q hitsBefore=%d after=%d",
			rDisk.Header.Get("X-Cirro-Cache"), hitsBeforeRestart, subHits.Load())
	}

	// 4. Modifying SubtitleASSStyle invalidates fingerprint and triggers fresh transcode
	mwStyle := mw
	mwStyle.SubtitleASSStyle = []string{
		"Format: Name, Fontname, Fontsize, PrimaryColour, SecondaryColour, OutlineColour, BackColour, Bold, Italic, Underline, StrikeOut, ScaleX, ScaleY, Spacing, Angle, BorderStyle, Outline, Shadow, Alignment, MarginL, MarginR, MarginV, Encoding",
		"Style: Default,Noto Sans,72,&H00FFFFFF,&H000000FF,&H00000000,&H00000000,0,0,0,0,100,100,0,0,1,2,1,2,10,10,20,1",
	}
	px3 := httptest.NewServer(svc2.NewProxyHandler(u, mwStyle))
	defer px3.Close()
	rStyle, err := http.Get(px3.URL + "/emby/Videos/77/ms77/Subtitles/0/Stream.ass?_mw_src_ext=srt")
	if err != nil {
		t.Fatal(err)
	}
	styleBody, _ := io.ReadAll(rStyle.Body)
	_ = rStyle.Body.Close()
	if rStyle.Header.Get("X-Cirro-Cache") != "MISS" || !strings.Contains(string(styleBody), "Noto Sans,72") {
		t.Fatalf("expected style fingerprint change to miss & rebuild ASS, cache=%q", rStyle.Header.Get("X-Cirro-Cache"))
	}

	// 5. Path-signed /play/s/{exp}/{sig}/path/... & lanBypass + X-Forwarded-For enforcement
	olMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "data": map[string]any{"raw_url": "https://cdn.example/signed.mkv"}})
	}))
	defer olMock.Close()
	_, _ = db.SaveStorage(store.Storage{
		ID: "ol_r7", Name: "OL7", DriverType: "openlist", Enabled: true,
		Config: store.StorageConfig{Host: olMock.URL, Token: "t", RootPath: "/"},
	})
	mwSign := mw
	mwSign.Enabled = true
	mwSign.SignEnabled = true
	mwSign.LanBypass = true
	mwSign.SignSecret = "r7_secret_key"
	_ = db.SaveMediaWarpSettings(mwSign)

	exp := time.Now().Add(time.Hour).Unix()
	canon := "/play/path/ol_r7/movies/Demo.mkv"
	sig := SignPlayPath(mwSign.SignSecret, canon, exp)

	// Valid path-signed from public IP -> 302
	reqOK := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/play/s/%d/%s/path/ol_r7/movies/Demo.mkv", exp, sig), nil)
	reqOK.RemoteAddr = "203.0.113.11:4444"
	recOK := httptest.NewRecorder()
	svc2.HandlePlay(recOK, reqOK)
	if recOK.Code != http.StatusFound || recOK.Header().Get("Location") != "https://cdn.example/signed.mkv" {
		t.Fatalf("expected 302 for valid path-signed URL, got %d %s", recOK.Code, recOK.Header().Get("Location"))
	}

	// Tampered sig -> 403
	badSig := sig[:len(sig)-1] + "X"
	if badSig == sig {
		badSig = sig[:len(sig)-1] + "Y"
	}
	reqBad := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/play/s/%d/%s/path/ol_r7/movies/Demo.mkv", exp, badSig), nil)
	reqBad.RemoteAddr = "203.0.113.11:4444"
	recBad := httptest.NewRecorder()
	svc2.HandlePlay(recBad, reqBad)
	if recBad.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for tampered path-signed sig, got %d", recBad.Code)
	}

	// lanBypass=true + loopback direct -> 302, but with X-Forwarded-For -> 403
	reqLan := httptest.NewRequest(http.MethodGet, canon, nil)
	reqLan.RemoteAddr = "127.0.0.1:5555"
	recLan := httptest.NewRecorder()
	svc2.HandlePlay(recLan, reqLan)
	if recLan.Code != http.StatusFound {
		t.Fatalf("expected 302 for trusted direct LAN with lanBypass=true, got %d", recLan.Code)
	}
	reqXFF := httptest.NewRequest(http.MethodGet, canon, nil)
	reqXFF.RemoteAddr = "127.0.0.1:5555"
	reqXFF.Header.Set("X-Forwarded-For", "203.0.113.99")
	recXFF := httptest.NewRecorder()
	svc2.HandlePlay(recXFF, reqXFF)
	if recXFF.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when X-Forwarded-For present even on loopback, got %d", recXFF.Code)
	}
}

func TestRound5MediaWarpUpstreamAlignment(t *testing.T) {
	dir := t.TempDir()
	strmFile := filepath.Join(dir, "R5.strm")
	isoStrm := filepath.Join(dir, "Disc.iso.strm")
	_ = os.WriteFile(strmFile, []byte("https://cdn.example/r5.mkv"), 0o644)
	_ = os.WriteFile(isoStrm, []byte("https://cdn.example/disc.iso"), 0o644)

	var sawIfNoneMatch atomic.Bool
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "PlaybackInfo"):
			w.Header().Set("Content-Type", "application/json")
			if strings.Contains(r.URL.Path, "/Items/iso1/") {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"MediaSources": []map[string]any{
						{"Id": "mediasource_iso", "Path": isoStrm, "SupportsTranscoding": true},
						{"Id": "live1", "Path": "http://iptv.local/live.m3u8", "IsInfiniteStream": true, "SupportsTranscoding": true},
					},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"MediaSources": []map[string]any{
					{
						"Id": "mediasource_77", "Path": strmFile,
						"MediaStreams": []map[string]any{
							{"Type": "Subtitle", "IsExternal": false, "DeliveryMethod": "External", "Codec": "srt", "DeliveryUrl": "/Videos/77/ms77/Subtitles/1/0/Stream.srt"},
						},
					},
				},
			})
		case strings.Contains(r.URL.Path, "/Users/u1/Items/88"):
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"Id": "88", "MediaSources": []map[string]any{{"Id": "ms88", "Path": strmFile}}})
		case strings.HasSuffix(r.URL.Path, "/plugin.js"):
			if r.Header.Get("If-None-Match") != "" {
				sawIfNoneMatch.Store(true)
			}
			w.Header().Set("Content-Type", "application/javascript")
			_, _ = w.Write([]byte("/* emby plugin.js */"))
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer up.Close()

	db, _ := store.Open(filepath.Join(dir, "r5.db"))
	defer db.Close()
	svc := NewService(db)
	mw := store.DefaultMediaWarpSettings()
	mw.LanBypass = true
	mw.ForceDirectPlay = true
	mw.DisableTranscode = true
	mw.InfuseIsoFix = true
	mw.SubtitleTranscodeEnabled = true
	mw.SubtitleRewritePlaybackInfo = true
	mw.SubtitleSRT2ASS = true
	mw.Prewarm = false
	u, _ := url.Parse(up.URL)
	h := svc.NewProxyHandler(u, mw)

	// 1. plugin.js clears If-None-Match and appends CORS prototype patch
	jsReq := httptest.NewRequest(http.MethodGet, "/emby/web/modules/htmlvideoplayer/plugin.js", nil)
	jsReq.Header.Set("If-None-Match", `"etag-1"`)
	jsRec := httptest.NewRecorder()
	h.ServeHTTP(jsRec, jsReq)
	if jsRec.Code != 200 || sawIfNoneMatch.Load() || !strings.Contains(jsRec.Body.String(), "getCrossOriginValue") {
		t.Fatalf("plugin.js patch failed: code=%d inm=%v body=%s", jsRec.Code, sawIfNoneMatch.Load(), jsRec.Body.String())
	}

	// 2. Cache-miss upstream lookup + lowercase mediasourceid + /universal route
	uniReq := httptest.NewRequest(http.MethodGet, "/emby/Videos/77/universal?mediasourceid=77", nil)
	uniReq.RemoteAddr = "127.0.0.1:1234"
	uniRec := httptest.NewRecorder()
	h.ServeHTTP(uniRec, uniReq)
	if uniRec.Code != http.StatusFound || uniRec.Header().Get("Location") != "https://cdn.example/r5.mkv" {
		t.Fatalf("expected 302 via upstream fallback lookup on /universal, got %d loc=%q", uniRec.Code, uniRec.Header().Get("Location"))
	}

	// 3. PlaybackInfo skips IsInfiniteStream, keeps .iso suffix, rewrites extracted internal subtitle
	pbRec := httptest.NewRecorder()
	h.ServeHTTP(pbRec, httptest.NewRequest(http.MethodGet, "/emby/Items/iso1/PlaybackInfo", nil))
	var pb map[string]any
	_ = json.Unmarshal(pbRec.Body.Bytes(), &pb)
	srcs := pb["MediaSources"].([]any)
	isoMS := srcs[0].(map[string]any)
	liveMS := srcs[1].(map[string]any)
	if dsu, _ := isoMS["DirectStreamUrl"].(string); !strings.Contains(dsu, "/stream.iso?") {
		t.Fatalf("expected ISO DirectStreamUrl to preserve .iso suffix, got %q", dsu)
	}
	if liveMS["SupportsTranscoding"] != true {
		t.Fatalf("IsInfiniteStream live source must NOT have transcoding disabled: %+v", liveMS)
	}
	pbSubRec := httptest.NewRecorder()
	h.ServeHTTP(pbSubRec, httptest.NewRequest(http.MethodGet, "/emby/Items/77/PlaybackInfo", nil))
	if !strings.Contains(pbSubRec.Body.String(), "Stream.ass") {
		t.Fatalf("expected DeliveryMethod=External subtitle rewritten to Stream.ass, got %s", pbSubRec.Body.String())
	}

	// 4. Detail endpoint populates msPaths
	detRec := httptest.NewRecorder()
	h.ServeHTTP(detRec, httptest.NewRequest(http.MethodGet, "/emby/Users/u1/Items/88", nil))
	ns := mediaWarpNamespace(u)
	if got := svc.lookupMediaSource(ns+"|88|ms88", ns+"|ms88"); got != strmFile {
		t.Fatalf("expected detail endpoint to populate msPaths, got %q", got)
	}

	// 5. proxyInstanceSig reflects BaseURL/TTL/SignSecret changes; InvalidateStorage clears redirCache
	inst := store.ProxyInstance{ID: "p1", Bind: "0.0.0.0", Port: 8097, Upstream: up.URL, Enabled: true}
	sig1 := proxyInstanceSig(inst, mw)
	mw2 := mw
	mw2.BaseURL = "https://other.example"
	if proxyInstanceSig(inst, mw2) == sig1 {
		t.Fatalf("proxyInstanceSig must change when BaseURL changes")
	}
	svc.redirMu.Lock()
	svc.redirCache["k"] = cacheItem{url: "https://x", expiresAt: time.Now().Add(time.Minute)}
	svc.redirMu.Unlock()
	svc.InvalidateStorage("any")
	svc.redirMu.RLock()
	left := len(svc.redirCache)
	svc.redirMu.RUnlock()
	if left != 0 {
		t.Fatalf("expected InvalidateStorage to clear redirCache, left=%d", left)
	}
}
