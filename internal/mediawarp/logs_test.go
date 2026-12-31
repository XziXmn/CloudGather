package mediawarp

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestProxyLogsSanitizeFilterAndRingCap(t *testing.T) {
	svc := &Service{}
	// 1. Sensitive URL / signature redaction
	svc.RecordLog(ProxyLogEntry{
		Level:    "ok",
		Kind:     "302",
		Instance: "STRM 代理",
		Method:   "GET",
		Path:     "/play/s/1798600000/SECRET_SIG/id/pan123/89421740?api_key=RAWKEY&token=RAWTOK&MediaSourceId=ms1",
		Client:   summarizeClientUA("Infuse/7.7 Darwin"),
		Status:   302,
		Cache:    "HIT",
	})
	got := svc.ListLogs("302", "ok", "pan123", 10)
	if len(got) != 1 {
		t.Fatalf("expected 1 log entry, got %d", len(got))
	}
	if strings.Contains(got[0].Path, "SECRET_SIG") || strings.Contains(got[0].Path, "RAWKEY") || strings.Contains(got[0].Path, "RAWTOK") {
		t.Fatalf("sensitive info leaked in proxy log path: %s", got[0].Path)
	}
	if got[0].Client != "Infuse" {
		t.Fatalf("expected summarized UA Infuse, got %q", got[0].Client)
	}

	// 2. Ring buffer cap (500)
	for i := 0; i < 550; i++ {
		svc.RecordLog(ProxyLogEntry{
			Level: "info",
			Kind:  "image",
			Path:  fmt.Sprintf("/Items/%d/Images/Primary", i),
		})
	}
	all := svc.ListLogs("all", "all", "", 500)
	if len(all) != maxProxyLogs {
		t.Fatalf("expected ring buffer capped at %d, got %d", maxProxyLogs, len(all))
	}
	if !strings.Contains(all[0].Path, "/Items/549/") {
		t.Fatalf("expected newest entry first, got %s", all[0].Path)
	}

	// 3. Kind filter & Clear
	if imgs := svc.ListLogs("image", "", "549", 10); len(imgs) != 1 {
		t.Fatalf("expected 1 image match for 549, got %d", len(imgs))
	}
	svc.ClearLogs()
	if after := svc.ListLogs("all", "all", "", 10); len(after) != 0 {
		t.Fatalf("expected 0 logs after clear, got %d", len(after))
	}
}

func TestProxyLogsSQLitePersistAndPassthrough(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "proxy_logs.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, ".css"):
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("body{}"))
		case strings.Contains(r.URL.Path, "/Subtitles/"):
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("1\n00:00:01,000 --> 00:00:03,000\n你好世界\n"))
		case strings.Contains(r.URL.Path, "/Videos/"):
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("rawstream"))
		default:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
	defer upstream.Close()
	upURL, _ := url.Parse(upstream.URL)

	svc := NewService(db)
	mw := store.MediaWarpSettings{
		Enabled:                  true,
		SignEnabled:              false,
		LanBypass:                true,
		ImageCacheEnabled:        false,
		SubtitleCacheEnabled:     true,
		SubtitleTranscodeEnabled: true,
		SubtitleSRT2ASS:          true,
	}
	h := svc.newProxyHandlerNamed("测试反代", upURL, mw)

	// 1. Business API passthrough MUST be logged.
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, httptest.NewRequest(http.MethodGet, "/emby/System/Info", nil))
	// 2. Static CSS 200 MUST NOT flood logs.
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/web/app.css", nil))
	// 3. Stream miss MUST log clear passthrough reason.
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, httptest.NewRequest(http.MethodGet, "/emby/Videos/999/stream.mkv", nil))
	// 4. Subtitle MISS + ASS transcode MUST be logged.
	rec4 := httptest.NewRecorder()
	h.ServeHTTP(rec4, httptest.NewRequest(http.MethodGet, "/emby/Videos/1/Subtitles/0/Stream.srt", nil))
	// 5. Proxy 302 record matches kind=302 filter too.
	svc.RecordLog(ProxyLogEntry{Level: "ok", Kind: "proxy", Instance: "测试反代", Method: "GET", Path: "/emby/Videos/1/stream.mkv", Status: 302, Cache: "302", Detail: "劫持直链跳转"})

	// Flush async writer before rebuilding Service from same DB to simulate clean restart.
	svc.Shutdown(context.Background())
	// Rebuild Service from same DB to confirm persistence across restarts.
	svc2 := NewService(db)
	defer svc2.Shutdown(context.Background())
	all := svc2.ListLogs("all", "all", "", 100)
	var sawAPI, sawCSS, sawStreamReason, sawSub bool
	for _, e := range all {
		if e.Path == "/emby/System/Info" {
			sawAPI = true
		}
		if strings.Contains(e.Path, "/web/app.css") {
			sawCSS = true
		}
		if strings.Contains(e.Path, "/emby/Videos/999/stream.mkv") && strings.Contains(e.Detail, "透传上游") {
			sawStreamReason = true
		}
		if e.Kind == "subtitle" && strings.Contains(e.Cache, "ASS") {
			sawSub = true
		}
	}
	if !sawAPI || sawCSS || !sawStreamReason || !sawSub {
		t.Fatalf("unexpected persisted logs: api=%v css=%v streamReason=%v sub=%v all=%+v", sawAPI, sawCSS, sawStreamReason, sawSub, all)
	}
	if only302 := svc2.ListLogs("302", "all", "", 50); len(only302) != 1 {
		t.Fatalf("expected kind=302 filter to include proxy 302 hijack, got %d: %+v", len(only302), only302)
	}
}
