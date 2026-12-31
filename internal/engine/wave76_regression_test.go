package engine

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestWave76CoverTransportBlocksPrivateUnlessApprovedProxy(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	// Even with HTTP_PROXY set to srv.URL, NO_PROXY excludes it so direct dial must be blocked by public cover transport.
	t.Setenv("HTTP_PROXY", srv.URL)
	t.Setenv("HTTPS_PROXY", srv.URL)
	t.Setenv("NO_PROXY", u.Hostname())

	c := &http.Client{Transport: buildSafeCoverTransport(false)}
	defer c.CloseIdleConnections()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL+"/thumb.jpg", nil)
	if _, err := c.Do(req); err == nil {
		t.Fatal("expected public cover transport to block direct loopback request")
	}
	if hits != 0 {
		t.Fatalf("expected 0 hits on loopback server, got %d", hits)
	}
}

func TestWave76FFmpegSupportsMaxRedirectsPerBinary(t *testing.T) {
	ffmpegMaxRedirMu.Lock()
	ffmpegMaxRedirCache["/fake/bin-a"] = true
	ffmpegMaxRedirCache["/fake/bin-b"] = false
	ffmpegMaxRedirMu.Unlock()
	defer func() {
		ffmpegMaxRedirMu.Lock()
		delete(ffmpegMaxRedirCache, "/fake/bin-a")
		delete(ffmpegMaxRedirCache, "/fake/bin-b")
		ffmpegMaxRedirMu.Unlock()
	}()

	if !ffmpegSupportsMaxRedirects("/fake/bin-a") {
		t.Fatal("expected /fake/bin-a cache hit true")
	}
	if ffmpegSupportsMaxRedirects("/fake/bin-b") {
		t.Fatal("expected /fake/bin-b cache hit false")
	}
}
