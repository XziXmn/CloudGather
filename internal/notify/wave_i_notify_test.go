package notify

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestWaveIDisallowedNotifyIPAndMetadataHost(t *testing.T) {
	blocked := []string{
		"0.0.0.1",
		"100.64.0.10",
		"169.254.169.254",
		"::ffff:169.254.169.254",
		"::ffff:100.64.0.5",
		"fe80::1",
		"64:ff9b::169.254.169.254",
		"fd00:ec2::254",
	}
	for _, raw := range blocked {
		ip := net.ParseIP(raw)
		if ip == nil {
			t.Fatalf("invalid test IP %q", raw)
		}
		if !isDisallowedNotifyIP(ip, true) {
			t.Fatalf("expected %s to be disallowed even with allowLoopback=true", raw)
		}
	}
	if err := validateHTTPURL("http://metadata.google.internal/computeMetadata/v1/", true); err == nil {
		t.Fatal("expected metadata.google.internal to be rejected")
	}
	if err := validateHTTPURL("http://sub.metadata.google.internal/x", true); err == nil {
		t.Fatal("expected subdomain of metadata.google.internal to be rejected")
	}
}

func TestWaveIRedirectRejectedWithoutRetry(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
	}))
	defer srv.Close()

	client, err := getNotifyClient("", true)
	if err != nil {
		t.Fatalf("getNotifyClient: %v", err)
	}
	err = doJSONPostWithRetry(context.Background(), client, srv.URL, []byte(`{"ok":true}`), "testHook", false)
	if err == nil || !strings.Contains(err.Error(), "重定向") {
		t.Fatalf("expected redirect rejection error, got: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected exactly 1 hit (no retry on 3xx), got %d", hits.Load())
	}
}
