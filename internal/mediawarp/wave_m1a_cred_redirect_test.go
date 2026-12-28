package mediawarp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWaveM1AVerifyUpstreamCredRejects3xxLoginRedirect(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Case 1: HEAD returns 302 redirect to login page -> MUST fail closed.
	up1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/web/login", http.StatusFound)
	}))
	defer up1.Close()
	u1, _ := url.Parse(up1.URL)
	svc := NewService(db)

	req1 := httptest.NewRequest(http.MethodGet, up1.URL+"/Videos/1/Subtitles/0/Stream.srt?token=fake", nil)
	if svc.verifyUpstreamCredFor(context.Background(), u1, req1, "/Videos/1/Subtitles/0/Stream.srt", "token=fake") {
		t.Fatal("expected 302 login redirect on HEAD to be rejected by verifyUpstreamCredFor")
	}

	// Case 2: HEAD returns 405, fallback GET returns 302 login redirect -> MUST fail closed.
	up2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		http.Redirect(w, r, "/web/login", http.StatusFound)
	}))
	defer up2.Close()
	u2, _ := url.Parse(up2.URL)

	req2 := httptest.NewRequest(http.MethodGet, up2.URL+"/Videos/2/Subtitles/0/Stream.srt?token=fake", nil)
	if svc.verifyUpstreamCredFor(context.Background(), u2, req2, "/Videos/2/Subtitles/0/Stream.srt", "token=fake") {
		t.Fatal("expected 302 login redirect on 405->GET fallback to be rejected by verifyUpstreamCredFor")
	}
}
