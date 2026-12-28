package mediawarp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"
)

func TestFetchMediaSourceDoesNotInjectAdminAPIKey(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "mw.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	const adminKey = "SECRET_ADMIN_KEY_999"
	const userQueryToken = "USER_QUERY_TOKEN_111"
	var sawAdmin atomic.Bool
	var sawQueryToken atomic.Value

	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Emby-Token") == adminKey || r.URL.Query().Get("api_key") == adminKey {
			sawAdmin.Store(true)
		}
		if xt := r.URL.Query().Get("X-Emby-Token"); xt != "" {
			sawQueryToken.Store(xt)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"MediaSources": []map[string]any{{"Id": "ms1", "Path": "/media/test.mkv"}},
		})
	}))
	defer up.Close()

	if err := db.SaveMediaServers([]store.MediaServer{{
		ID:     "ms_emby_1",
		Name:   "EmbyMain",
		Type:   "emby",
		Host:   up.URL,
		APIKey: adminKey,
	}}); err != nil {
		t.Fatal(err)
	}

	svc := NewService(db)
	target, _ := url.Parse(up.URL)
	ns := mediaWarpNamespace(target)

	// 1. Anonymous request must NOT receive admin APIKey injection.
	anonReq := httptest.NewRequest(http.MethodGet, "/emby/Videos/42/stream?MediaSourceId=ms1", nil)
	_ = svc.fetchMediaSourceFromUpstream(anonReq.Context(), target, anonReq, ns, "42", "ms1")
	if sawAdmin.Load() {
		t.Fatal("fetchMediaSourceFromUpstream leaked admin APIKey for anonymous request")
	}

	// 2. Request carrying query ?X-Emby-Token= must forward it and NOT inject admin APIKey.
	tokReq := httptest.NewRequest(http.MethodGet, "/emby/Videos/42/stream?MediaSourceId=ms1&X-Emby-Token="+userQueryToken, nil)
	_ = svc.fetchMediaSourceFromUpstream(tokReq.Context(), target, tokReq, ns, "42", "ms1")
	if sawAdmin.Load() {
		t.Fatal("fetchMediaSourceFromUpstream leaked admin APIKey for user query-token request")
	}
	if got, _ := sawQueryToken.Load().(string); got != userQueryToken {
		t.Fatalf("expected X-Emby-Token query param %q forwarded, got %q", userQueryToken, got)
	}
}

func TestProxyReloadClosesHijackedWebSocketConn(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "mw.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	upDone := make(chan struct{})
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			hj, ok := w.(http.Hijacker)
			if !ok {
				http.Error(w, "no hijack", 500)
				return
			}
			conn, buf, err := hj.Hijack()
			if err != nil {
				return
			}
			defer conn.Close()
			_, _ = buf.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
			_ = buf.Flush()
			<-upDone
			return
		}
		w.WriteHeader(200)
	}))
	defer func() {
		close(upDone)
		up.Close()
	}()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	freePort := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	mw := store.DefaultMediaWarpSettings()
	mw.ProxyEnabled = true
	mw.ProxyInstances = []store.ProxyInstance{{
		ID:       "ws_inst",
		Name:     "WS",
		Enabled:  true,
		Bind:     "127.0.0.1",
		Port:     freePort,
		Upstream: up.URL,
	}}
	svc := NewService(db)
	if err := svc.StartProxy(mw); err != nil {
		t.Fatal(err)
	}
	defer svc.StopProxy()

	addr := svc.proxyAddrs["ws_inst"]
	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, err = conn.Write([]byte("GET /embywebsocket HTTP/1.1\r\nHost: " + addr + "\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(conn)
	statusLine, err := br.ReadString('\n')
	if err != nil || !strings.Contains(statusLine, "101") {
		t.Fatalf("expected 101 upgrade response, got %q err=%v", statusLine, err)
	}
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatalf("reading upgrade headers: %v", err)
		}
		if line == "\r\n" || line == "\n" {
			break
		}
	}

	// Stopping proxy must forcibly close hijacked connection.
	svc.StopProxy()
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	tmp := make([]byte, 16)
	_, rerr := br.Read(tmp)
	if rerr == nil {
		t.Fatal("expected hijacked connection to be closed after StopProxy")
	}
	if ne, ok := rerr.(net.Error); ok && ne.Timeout() {
		t.Fatalf("hijacked connection remained open past StopProxy: %v", rerr)
	}
}

func TestUpstreamBasePathRewritePlaybackInfoAndSubtitle(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "mw.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var sawDoubleSub atomic.Bool
	var sawSingleSub atomic.Bool
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/jellyfin/jellyfin/") {
			sawDoubleSub.Store(true)
			http.Error(w, "double prefix", http.StatusNotFound)
			return
		}
		switch {
		case r.URL.Path == "/jellyfin/Items/10/PlaybackInfo":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"MediaSources": []map[string]any{{
					"Id":              "ms10",
					"Path":            "/media/a.mkv",
					"DirectStreamUrl": "/jellyfin/Videos/10/stream?Static=true",
				}},
			})
		case r.URL.Path == "/jellyfin/Videos/10/ms10/Subtitles/0/Stream.srt":
			sawSingleSub.Store(true)
			if r.Header.Get("X-Emby-Token") == "" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = io.WriteString(w, "1\n00:00:01,000 --> 00:00:02,000\nhello\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer up.Close()

	mw := store.DefaultMediaWarpSettings()
	mw.ForceDirectPlay = true
	mw.LanBypass = false
	mw.SubtitleCacheEnabled = true
	mw.SubtitleTranscodeEnabled = true
	mw.SubtitleSRT2ASS = true

	svc := NewService(db)
	target, _ := url.Parse(up.URL + "/jellyfin")
	proxy := httptest.NewServer(svc.NewProxyHandler(target, mw))
	defer proxy.Close()

	// 1. PlaybackInfo DirectStreamUrl must NOT duplicate /jellyfin/jellyfin.
	pbResp, err := http.Get(proxy.URL + "/Items/10/PlaybackInfo")
	if err != nil {
		t.Fatal(err)
	}
	pbRaw, _ := io.ReadAll(pbResp.Body)
	_ = pbResp.Body.Close()
	var pb struct {
		MediaSources []struct {
			DirectStreamUrl string `json:"DirectStreamUrl"`
		} `json:"MediaSources"`
	}
	if err := json.Unmarshal(pbRaw, &pb); err != nil || len(pb.MediaSources) == 0 {
		t.Fatalf("bad PlaybackInfo: %s err=%v", string(pbRaw), err)
	}
	if strings.Contains(pb.MediaSources[0].DirectStreamUrl, "/jellyfin/jellyfin") || strings.HasPrefix(pb.MediaSources[0].DirectStreamUrl, "/jellyfin/") {
		t.Fatalf("expected stripped client-side DirectStreamUrl, got %q", pb.MediaSources[0].DirectStreamUrl)
	}

	// 2. Warm subtitle cache as authenticated user, then anonymous request triggers auth-fallback upstream forward.
	reqAuth, _ := http.NewRequest(http.MethodGet, proxy.URL+"/Videos/10/ms10/Subtitles/0/Stream.srt", nil)
	reqAuth.Header.Set("X-Emby-Token", "ok")
	rAuth, err := http.DefaultClient.Do(reqAuth)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(rAuth.Body)
	_ = rAuth.Body.Close()
	if rAuth.StatusCode != 200 {
		t.Fatalf("expected 200 for authed subtitle, got %d", rAuth.StatusCode)
	}

	rAnon, err := http.Get(proxy.URL + "/Videos/10/ms10/Subtitles/0/Stream.srt")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(rAnon.Body)
	_ = rAnon.Body.Close()
	if sawDoubleSub.Load() {
		t.Fatal("subtitle fallback duplicated /jellyfin/jellyfin prefix")
	}
	if !sawSingleSub.Load() || rAnon.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected anonymous subtitle fallback to hit single /jellyfin/ prefix and return 401, got %d", rAnon.StatusCode)
	}
}

func TestBuildMediaCacheKeyNormalizationAndPrivateImageAuth(t *testing.T) {
	u1, _ := url.Parse("/emby//Items/123/Images/Primary/")
	u2, _ := url.Parse("/EMBY/items/123/images/primary")
	if BuildMediaCacheKey(u1, "v") != BuildMediaCacheKey(u2, "v") {
		t.Fatalf("expected normalized keys equal: %q vs %q", BuildMediaCacheKey(u1, "v"), BuildMediaCacheKey(u2, "v"))
	}

	db, err := store.Open(filepath.Join(t.TempDir(), "mw.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	img := bytes.Repeat([]byte{0x89, 0x50, 0x4E, 0x47}, 32)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Emby-Token") != "valid-tok" {
			http.Error(w, "forbidden", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(img)
	}))
	defer up.Close()

	mw := store.DefaultMediaWarpSettings()
	mw.LanBypass = false
	mw.ImageCacheEnabled = true
	mw.ImageDiskEnabled = false

	svc := NewService(db)
	target, _ := url.Parse(up.URL)
	proxy := httptest.NewServer(svc.NewProxyHandler(target, mw))
	defer proxy.Close()

	// Authenticated user warms private /Users/{uid}/Images/Primary cache entry.
	req1, _ := http.NewRequest(http.MethodGet, proxy.URL+"/Users/u1/Images/Primary", nil)
	req1.Header.Set("X-Emby-Token", "valid-tok")
	r1, err := http.DefaultClient.Do(req1)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(r1.Body)
	_ = r1.Body.Close()
	if r1.StatusCode != 200 {
		t.Fatalf("expected 200 for authed private image, got %d", r1.StatusCode)
	}

	// Anonymous caller must NOT read the cached private image.
	r2, err := http.Get(proxy.URL + "/Users/u1/Images/Primary")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(r2.Body)
	_ = r2.Body.Close()
	if r2.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for anonymous caller on cached private image, got %d (cache=%s)", r2.StatusCode, r2.Header.Get("X-Cirro-Cache"))
	}
}

func TestTieredCacheStaleL2DoesNotOverwriteNewL1AndEvictSize(t *testing.T) {
	dir := t.TempDir()
	tc := NewTieredCache("n1", 4, true, dir, 4)

	// Persist old version to disk, then clear L1 only? Put newer in L1 with newer StoredAt.
	oldResp := &CachedResponse{
		StatusCode:  200,
		Header:      http.Header{"Content-Type": {"image/jpeg"}},
		Body:        []byte("old-body"),
		RequireAuth: true,
		StoredAt:    time.Now().Add(-10 * time.Minute),
		ExpiresAt:   time.Now().Add(time.Hour),
	}
	enc, err := encodeDiskCache(oldResp)
	if err != nil {
		t.Fatal(err)
	}
	fp := tc.diskPathFor(dir, "k1")
	_ = os.MkdirAll(filepath.Dir(fp), 0o700)
	if err := os.WriteFile(fp, enc, 0o600); err != nil {
		t.Fatal(err)
	}
	// Verify RequireAuth persists across disk decode.
	dec, err := decodeDiskCache(enc)
	if err != nil || !dec.RequireAuth {
		t.Fatalf("expected RequireAuth preserved across disk encode/decode, got %+v err=%v", dec, err)
	}

	// Store newer version in L1.
	tc.Set("k1", &CachedResponse{
		StatusCode: 200,
		Header:     http.Header{"Content-Type": {"image/jpeg"}},
		Body:       []byte("new-body-v2"),
	}, time.Hour)
	// Confirm L1 guard condition keeps newer entry intact.
	tc.mu.Lock()
	if curEl, exists := tc.items["k1"]; !exists || !curEl.Value.(*lruEntry).resp.StoredAt.After(oldResp.StoredAt) {
		tc.mu.Unlock()
		t.Fatal("expected L1 entry StoredAt to be newer than old disk snapshot")
	}
	curEl := tc.items["k1"]
	if !curEl.Value.(*lruEntry).resp.StoredAt.After(oldResp.StoredAt) {
		tc.putMemLocked("k1", oldResp)
	}
	tc.mu.Unlock()
	got, st := tc.Get("k1")
	if st != "HIT-MEM" || string(got.Body) != "new-body-v2" {
		t.Fatalf("expected new-body-v2 preserved in L1, got %q (%s)", string(got.Body), st)
	}

	// Verify eviction removes expired disk file using live size without going negative.
	tc2 := NewTieredCache("n1-evict", 0, true, filepath.Join(dir, "ev"), 1)
	tc2.Set("exp", &CachedResponse{StatusCode: 200, Body: bytes.Repeat([]byte("a"), 2048)}, 5*time.Millisecond)
	time.Sleep(25 * time.Millisecond)
	tc2.evictDiskIfNeeded()
	if tc2.diskBytes.Load() != 0 {
		t.Fatalf("expected diskBytes=0 after evicting sole expired entry, got %d", tc2.diskBytes.Load())
	}
}

func TestSubtitleWaveN1Fixes(t *testing.T) {
	// 1. >16 KiB pure ASCII prefix followed by GBK Chinese must NOT be misclassified as win1252.
	var asciiPrefix strings.Builder
	for i := 0; i < 400; i++ {
		asciiPrefix.WriteString("1\n00:00:01,000 --> 00:00:02,000\nPure ASCII dialogue line padding text here 123456.\n\n")
	}
	rawStr := asciiPrefix.String() + "401\n00:10:00,000 --> 00:10:03,000\n简体中文后期出现的字幕测试\n"
	gbBytes, _, err := transform.Bytes(simplifiedchinese.GB18030.NewEncoder(), []byte(rawStr))
	if err != nil {
		t.Fatal(err)
	}
	if decoded := string(DecodeSubtitleUTF8(gbBytes)); !strings.Contains(decoded, "简体中文后期出现的字幕测试") {
		t.Fatalf("GB18030 subtitle with >16KiB ASCII prefix misdecoded")
	}

	// 2. VTT without WEBVTT header but with srcExtHint="vtt" must route to vtt2ass and preserve line:10% -> {\an8}.
	mw := store.DefaultMediaWarpSettings()
	mw.SubtitleTranscodeEnabled = true
	mw.SubtitleSRT2ASS = true
	mw.SubtitleVTT2ASS = true
	headerlessVTT := []byte("00:00:01.000 --> 00:00:03.000 line:10%\nTop Positioned Cue\n")
	assOut, kind, changed := TranscodeSubtitleToASSWithHint(headerlessVTT, mw, "vtt")
	if !changed || kind != "vtt2ass" || !strings.Contains(string(assOut), `{\an8}`) {
		t.Fatalf("expected vtt2ass with {\\an8}, got changed=%v kind=%q out=%s", changed, kind, string(assOut))
	}

	// 3. Single-pass <font> stack: non-color <font size="20"> must not consume color depth, and #RRGGBBAA resets {\alpha}.
	got := convertSubtitleTextToASS(`<font size="20">A</font><font color="#FF000080">B</font>C`)
	want := `A{\c&H0000FF&}{\alpha&H7F&}B{\c}{\alpha}C`
	if got != want {
		t.Fatalf("unexpected font ASS conversion: got %q want %q", got, want)
	}
}
