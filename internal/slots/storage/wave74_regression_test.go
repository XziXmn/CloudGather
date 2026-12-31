package storage

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

func TestWave74SafeDirectClientNoProxyBlocksLoopbackDirect(t *testing.T) {
	hits := 0
	loopSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.WriteHeader(http.StatusOK)
	}))
	defer loopSrv.Close()

	u, err := url.Parse(loopSrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	// Configure HTTP_PROXY pointing to loopSrv, but NO_PROXY excludes its host:
	// direct request to loopSrv must NOT bypass loopback SSRF guard via env proxy match.
	t.Setenv("HTTP_PROXY", loopSrv.URL)
	t.Setenv("HTTPS_PROXY", loopSrv.URL)
	t.Setenv("NO_PROXY", u.Hostname())

	client := NewSafeDirectClient("https://api.guangyapan.com", 3*time.Second)
	defer client.CloseIdleConnections()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, loopSrv.URL+"/secret", nil)
	if _, err := client.Do(req); err == nil {
		t.Fatal("expected loopback request bypassed by NO_PROXY to be blocked")
	}
	if hits != 0 {
		t.Fatalf("expected 0 hits on loopback server, got %d", hits)
	}
}
