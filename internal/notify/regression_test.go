package notify

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// --- merged from round14_test.go ---

func TestRound14NotifierHardening(t *testing.T) {
	// 1. redactURL strips path tokens as well as query/userinfo.
	if got := redactURL("https://user:pw@qyapi.weixin.qq.com/cgi-bin/webhook/send?key=secret"); got != "https://qyapi.weixin.qq.com/<redacted>" {
		t.Fatalf("unexpected redactURL output: %q", got)
	}
	if got := redactURL("https://hooks.example.com/services/T123/B456/SECRET"); got != "https://hooks.example.com/<redacted>" {
		t.Fatalf("path token not redacted: %q", got)
	}

	// 2. Non-http(s) URL schemes rejected.
	errs := Send(context.Background(), Config{WebhookURL: "file:///etc/passwd", MuseURL: "ftp://example.com/hook"}, Event{
		Type:  "new_episodes",
		Title: "Test",
	})
	if len(errs) != 2 {
		t.Fatalf("expected 2 scheme errors, got %v", errs)
	}

	// 3. truncateRunes respects UTF-8 runes and <= 4000 limit.
	longText := strings.Repeat("番", 4500)
	tr := truncateRunes(longText, 4000)
	if len([]rune(tr)) != 4000 || !strings.HasSuffix(tr, "…") {
		t.Fatalf("unexpected truncateRunes result: len=%d", len([]rune(tr)))
	}

	// 4. Redirects are NOT followed.
	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer redir.Close()
	_ = Send(context.Background(), Config{WebhookURL: redir.URL}, Event{Type: "new_episodes", Title: "Redir"})
	if targetHits.Load() != 0 {
		t.Fatalf("notifier unexpectedly followed 302 redirect (%d hits)", targetHits.Load())
	}
}

// --- merged from wave_i_notify_test.go ---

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

// --- merged from wave_m1a_ssrf_test.go ---

func TestWaveM1ANotifyFQDNTrailingDotAndMetadataProxyBlocked(t *testing.T) {
	blocked := []string{
		"http://localhost.:8080/hook",
		"http://metadata.google.internal./computeMetadata",
		"http://metadata.goog/computeMetadata",
		"http://instance-data/latest/meta-data",
		"http://2130706433/hook",
		"http://0x7f000001/hook",
		"http://127.1/hook",
	}
	for _, raw := range blocked {
		if err := validateHTTPURL(raw, false); err == nil {
			t.Fatalf("expected validateHTTPURL(%q, false) to fail", raw)
		}
	}

	if _, err := getNotifyClient("http://169.254.169.254:80", false); err == nil {
		t.Fatal("expected metadata IPv4 proxy rejected")
	}
	if _, err := getNotifyClient("http://[fd00:ec2::254]:80", false); err == nil {
		t.Fatal("expected AWS metadata IPv6 proxy rejected")
	}
	if _, err := getNotifyClient("http://metadata.google.internal.:80", false); err == nil {
		t.Fatal("expected metadata hostname proxy rejected")
	}
	if _, err := getNotifyClient("http://127.0.0.1:7890", false); err != nil {
		t.Fatalf("expected explicit local proxy allowed, got err=%v", err)
	}
}

// --- merged from wave_n3_proxy_ssrf_retry_test.go ---

func TestIsBlockedProxyIPAndRetryBudget(t *testing.T) {
	for _, blocked := range []string{"169.254.169.254", "0.0.0.0", "fe80::1", "fd00:ec2::254", "64:ff9b::169.254.169.254"} {
		if !isBlockedProxyIP(net.ParseIP(blocked)) {
			t.Fatalf("expected proxy IP %s to be blocked", blocked)
		}
	}
	for _, allowed := range []string{"127.0.0.1", "::1", "192.168.1.2", "10.0.0.5", "8.8.8.8"} {
		if isBlockedProxyIP(net.ParseIP(allowed)) {
			t.Fatalf("expected proxy IP %s to be allowed", allowed)
		}
	}

	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			time.Sleep(150 * time.Millisecond)
			http.Error(w, "temporary", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	client, err := getNotifyClient("", true)
	if err != nil {
		t.Fatal(err)
	}
	if client.Timeout >= 8*time.Second {
		t.Fatalf("expected per-attempt timeout < 8s to preserve retry budget, got %v", client.Timeout)
	}
	if err := doJSONPostWithRetry(context.Background(), client, srv.URL, []byte(`{"ok":true}`), "test", true); err != nil {
		t.Fatalf("expected 2nd retry to succeed, got %v (calls=%d)", err, calls.Load())
	}
	if calls.Load() != 2 {
		t.Fatalf("expected 2 attempts, got %d", calls.Load())
	}
}

// --- merged from wave_o1_test.go ---

func TestWaveO1IsBlockedProxyIP(t *testing.T) {
	blocked := []string{
		"100.100.100.200", // Aliyun metadata in CGNAT 100.64.0.0/10
		"100.64.0.1",
		"169.254.169.254",
		"64:ff9b:1::1",
		"64:ff9b::169.254.169.254",
		"fd00:ec2::254",
	}
	for _, s := range blocked {
		ip := net.ParseIP(s)
		if !isBlockedProxyIP(ip) {
			t.Errorf("expected %s to be blocked by isBlockedProxyIP", s)
		}
	}
	if isBlockedProxyIP(net.ParseIP("192.168.1.10")) {
		t.Error("expected LAN proxy IP 192.168.1.10 to be allowed")
	}
}
