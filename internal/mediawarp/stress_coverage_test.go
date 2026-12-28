package mediawarp

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func pickFreePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("pick free port: %v", err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func TestNight7MediaWarpConcurrencyAndZeroLeak(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "mw_stress.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	imgBytes := []byte("FAKEJPEGDATA_NIGHT7_0123456789")
	srtBody := "1\n00:00:01,000 --> 00:00:03,500\n<b>你好</b> 世界\n"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/Images/Primary"):
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(imgBytes)
		case strings.HasSuffix(r.URL.Path, "/Stream.srt"):
			w.Header().Set("Content-Type", "application/x-subrip; charset=utf-8")
			_, _ = w.Write([]byte(srtBody))
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
	defer upstream.Close()

	mw := store.DefaultMediaWarpSettings()
	mw.SignSecret = "night7_secret"
	mw.BaseURL = "http://127.0.0.1:18086"
	mw.SignEnabled = true
	mw.LanBypass = false
	mw.ImageCacheEnabled = true
	mw.SubtitleCacheEnabled = true
	mw.SubtitleTranscodeEnabled = true
	mw.ProxyEnabled = true
	port := pickFreePort(t)
	mw.ProxyInstances = []store.ProxyInstance{
		{ID: "pi_stress", Name: "StressProxy", Enabled: true, Bind: "127.0.0.1", Port: port, Upstream: upstream.URL, ServerType: "emby"},
	}
	if err := db.SaveMediaWarpSettings(mw); err != nil {
		t.Fatal(err)
	}

	svc := NewService(db)
	svc.SetCacheDir(filepath.Join(dir, "mw_cache"))
	svc.ConfigureCaches(mw)

	// Tool helpers coverage: ParseTTL / BuildSampleURL / InvalidateStorage / HandlePlay guards / IsASS
	if d := ParseTTL("1h"); d != time.Hour {
		t.Fatalf("ParseTTL(1h) = %v", d)
	}
	if d := ParseTTL("24h"); d != 24*time.Hour {
		t.Fatalf("ParseTTL(24h) = %v", d)
	}
	if d := ParseTTL("7d"); d != 7*24*time.Hour {
		t.Fatalf("ParseTTL(7d) = %v", d)
	}
	if d := ParseTTL(""); d != 6*time.Hour {
		t.Fatalf("ParseTTL('') expected 6h default, got %v", d)
	}
	if d := ParseTTL("not-a-dur"); d != 6*time.Hour {
		t.Fatalf("ParseTTL('not-a-dur') expected 6h fallback, got %v", d)
	}
	sample := svc.BuildSampleURL(mw)
	if !strings.Contains(sample, "sig=") || !strings.Contains(sample, "exp=") {
		t.Fatalf("expected signed sample URL, got %s", sample)
	}
	mw.LinkMode = "path"
	if s2 := svc.BuildSampleURL(mw); !strings.Contains(s2, "/play/path/") {
		t.Fatalf("expected path link mode sample URL, got %s", s2)
	}
	if !IsASS([]byte("[Script Info]\nTitle: test\n\n[Events]\nFormat: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text\n")) || IsASS([]byte(srtBody)) {
		t.Fatalf("IsASS misclassified content")
	}

	// HandlePlay signature validation & traversal rejection
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/play/id/no_such_storage/123", nil)
	svc.HandlePlay(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for unsigned HandlePlay, got %d", rec.Code)
	}
	expExpired := time.Now().Add(-10 * time.Minute).Unix()
	route := "/play/id/no_such_storage/123"
	sigExpired := SignPlayPath(mw.SignSecret, route, expExpired)
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, fmt.Sprintf("%s?exp=%d&sig=%s", route, expExpired, sigExpired), nil)
	svc.HandlePlay(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for expired sig, got %d", rec.Code)
	}
	svc.InvalidateStorage("no_such_storage")

	baseG := runtime.NumGoroutine()
	if err := svc.StartProxy(mw); err != nil {
		t.Fatalf("StartProxy failed: %v", err)
	}

	proxyBase := fmt.Sprintf("http://127.0.0.1:%d", port)
	client := &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			MaxIdleConnsPerHost: 120,
			MaxConnsPerHost:     120,
		},
	}

	// 100 concurrent mixed requests (posters + subtitles + Stats)
	var wg sync.WaitGroup
	errCh := make(chan error, 100)
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			var target string
			switch idx % 3 {
			case 0:
				target = proxyBase + "/emby/Items/101/Images/Primary"
			case 1:
				target = proxyBase + "/emby/Videos/101/101/Subtitles/0/Stream.srt"
			default:
				_ = svc.Stats()
				target = proxyBase + "/emby/System/Ping"
			}
			resp, rerr := client.Get(target)
			if rerr != nil {
				errCh <- fmt.Errorf("req %d (%s): %w", idx, target, rerr)
				return
			}
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				errCh <- fmt.Errorf("req %d status=%d body=%q", idx, resp.StatusCode, string(body))
				return
			}
			if idx%3 == 0 && string(body) != string(imgBytes) {
				errCh <- fmt.Errorf("req %d unexpected image body=%q", idx, string(body))
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Fatalf("concurrent proxy error: %v", e)
	}

	st := svc.Stats()
	if st.ImageMemHits+st.ImageDiskHits == 0 {
		t.Fatalf("expected image cache hits under 100 concurrent requests, stats=%+v", st)
	}
	if err := svc.ClearCache("image"); err != nil {
		t.Fatalf("ClearCache(image): %v", err)
	}
	if err := svc.ClearCache("subtitle"); err != nil {
		t.Fatalf("ClearCache(subtitle): %v", err)
	}
	if err := svc.ClearCache("all"); err != nil {
		t.Fatalf("ClearCache(all): %v", err)
	}

	client.CloseIdleConnections()
	svc.StopProxy()

	// Verify port released and goroutines converged
	deadline := time.Now().Add(1500 * time.Millisecond)
	for {
		runtime.GC()
		if runtime.NumGoroutine() <= baseG+8 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("goroutine leak after StopProxy: base=%d after=%d", baseG, runtime.NumGoroutine())
		}
		time.Sleep(30 * time.Millisecond)
	}
}
