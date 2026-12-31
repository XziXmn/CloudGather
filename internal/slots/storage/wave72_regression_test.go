package storage

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestWave72SafeAdapterClientAllowsLocalButBlocksMetadata(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	c := NewSafeAdapterClient(srv.URL, 5*time.Second)
	resp, err := c.Get(srv.URL)
	if err != nil {
		t.Fatalf("expected NewSafeAdapterClient to allow local adapter server, got %v", err)
	}
	_ = resp.Body.Close()

	if _, err := c.Get("http://169.254.169.254/latest/meta-data/"); err == nil {
		t.Fatal("expected NewSafeAdapterClient to block cloud metadata host")
	}
}

func TestWave72SafeDirectTransportBlocksMetadataUnderEnvProxy(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:7890")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:7890")
	tr := NewSafeDirectTransport("", "https://cdn.example.com", 3*time.Second)
	req, _ := http.NewRequest(http.MethodGet, "http://169.254.169.254/latest/meta-data/", nil)
	if _, err := tr.Proxy(req); err == nil {
		t.Fatal("expected Proxy callback to reject cloud metadata target URL even when HTTP_PROXY is set")
	}
	req2, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:8080/internal", nil)
	if _, err := tr.Proxy(req2); err == nil {
		t.Fatal("expected Proxy callback to reject loopback target URL for public origBase")
	}
}
