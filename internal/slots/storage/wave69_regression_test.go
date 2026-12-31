package storage

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestWave69SafeDirectClientEnvProxyAndSocks5Port(t *testing.T) {
	// 1. Verify socks5:// defaults to port 1080.
	t.Setenv("HTTP_PROXY", "socks5://192.168.31.233")
	t.Setenv("HTTPS_PROXY", "socks5://192.168.31.233")
	if !matchesConfiguredEnvProxy("", "192.168.31.233:1080") {
		t.Fatal("expected socks5:// env proxy to match default port 1080")
	}
	if matchesConfiguredEnvProxy("", "192.168.31.233:80") {
		t.Fatal("socks5:// env proxy must not match port 80")
	}

	// 2. NewSafeDirectClient with public origBase must still allow dialing configured loopback HTTP proxy.
	proxyHits := 0
	mockProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits++
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("proxied-ok"))
	}))
	defer mockProxy.Close()

	t.Setenv("HTTP_PROXY", mockProxy.URL)
	t.Setenv("HTTPS_PROXY", mockProxy.URL)
	t.Setenv("NO_PROXY", "")

	client := NewSafeDirectClient("https://api.guangyapan.com", 5*time.Second)
	defer client.CloseIdleConnections()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://cdn.example.com/video.mkv", nil)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("expected NewSafeDirectClient to allow configured loopback HTTP proxy, got %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if proxyHits != 1 || string(body) != "proxied-ok" {
		t.Fatalf("unexpected proxy result: hits=%d body=%q", proxyHits, string(body))
	}
}
