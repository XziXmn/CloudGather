package mediawarp

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWaveACredentialCacheAndMsPathsBounds(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "mw_wave_a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Upstream accepts only token=VALID_TOK
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("token") == "VALID_TOK" || r.Header.Get("authx") == "VALID_AUTHX" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("1\n00:00:01,000 --> 00:00:02,000\nhello\n"))
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer up.Close()

	svc := NewService(db)
	target, _ := url.Parse(up.URL)

	// 1. Valid request with ?token=VALID_TOK caches valid for its own key only (no empty-key collision).
	rValid := httptest.NewRequest(http.MethodGet, "http://proxy.local/Videos/1/stream?token=VALID_TOK", nil)
	if !svc.verifyUpstreamCred(rValid.Context(), target, rValid) {
		t.Fatal("expected valid token to pass")
	}
	rFake := httptest.NewRequest(http.MethodGet, "http://proxy.local/Videos/1/stream?token=FORGED", nil)
	if svc.verifyUpstreamCred(rFake.Context(), target, rFake) {
		t.Fatal("forged token must NEVER hit empty-key credential cache")
	}
	rEmpty := httptest.NewRequest(http.MethodGet, "http://proxy.local/Videos/1/stream", nil)
	if svc.verifyUpstreamCred(rEmpty.Context(), target, rEmpty) {
		t.Fatal("empty credentials must fail closed")
	}

	// 2. Cached subtitle must not be served anonymously when LanBypass=false.
	mw := store.MediaWarpSettings{
		LanBypass:            false,
		SubtitleCacheEnabled: true,
		SubtitleCacheTTL:     "1h",
		SubtitleMemMaxMB:     8,
	}
	handler := svc.NewProxyHandler(target, mw)
	rec1 := httptest.NewRecorder()
	req1 := httptest.NewRequest(http.MethodGet, "http://proxy.local/Videos/1/ms1/Subtitles/0/0/Stream.srt?token=VALID_TOK", nil)
	req1.RemoteAddr = "203.0.113.10:12345"
	handler.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("authenticated subtitle fetch failed: %d", rec1.Code)
	}
	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodGet, "http://proxy.local/Videos/1/ms1/Subtitles/0/0/Stream.srt", nil)
	req2.RemoteAddr = "203.0.113.10:12345"
	handler.ServeHTTP(rec2, req2)
	if rec2.Code == http.StatusOK {
		t.Fatal("unauthenticated remote request must not read cached private subtitle")
	}

	// 3. rememberMediaSource keeps mediasource_ alias keys bounded within maxTrackedEntries.
	for i := 0; i < maxTrackedEntries+500; i++ {
		svc.rememberMediaSource(fmt.Sprintf("ns|mediasource_item_%d", i), fmt.Sprintf("/media/%d.mkv", i))
	}
	svc.msMu.Lock()
	mapLen := len(svc.msPaths)
	svc.msMu.Unlock()
	if mapLen > maxTrackedEntries {
		t.Fatalf("msPaths grew beyond maxTrackedEntries: got %d > %d", mapLen, maxTrackedEntries)
	}
}
