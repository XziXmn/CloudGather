package mcp

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestWaveQ1MCPTrustedProxyIPAndBannedEviction(t *testing.T) {
	t.Setenv("CIRRO_TRUSTED_PROXIES", "127.0.0.1/32")

	// 1. Trusted proxy uses rightmost untrusted XFF IP; IPv6 bucketed to /64.
	r := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	r.RemoteAddr = "127.0.0.1:4321"
	r.Header.Set("X-Forwarded-For", "198.51.100.7, 2001:db8:abcd:1234::9")
	if got := mcpClientIP(r); got != "2001:db8:abcd:1234::/64" {
		t.Fatalf("expected IPv6 /64 bucket, got %q", got)
	}

	// 2. Untrusted remote ignores spoofed XFF.
	r2 := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	r2.RemoteAddr = "203.0.113.9:1234"
	r2.Header.Set("X-Forwarded-For", "10.0.0.1")
	if got := mcpClientIP(r2); got != "203.0.113.9" {
		t.Fatalf("expected direct remote IP for untrusted peer, got %q", got)
	}

	// 3. Full authFails map prefers evicting unbanned entries over banned IPs.
	srv := NewServer(nil, nil)
	now := time.Now()
	bannedIP := "198.51.100.200"
	for i := 0; i < defaultMCPAuthFailMax; i++ {
		srv.recordAuthFailure(bannedIP, now.Add(-10*time.Second))
	}
	for i := 0; i < defaultMCPAuthFailMaxIPs; i++ {
		srv.recordAuthFailure("192.0.2."+string(rune('0'+(i%10)))+":"+string(rune(i)), now)
	}
	if !srv.isAuthRateLimited(bannedIP, now) {
		t.Fatal("expected banned IP to stay rate limited after unbanned flood")
	}
	srv.ResetAuthFails()
	if srv.isAuthRateLimited(bannedIP, now) {
		t.Fatal("expected ResetAuthFails to clear banned IP")
	}
}
