package store

import (
	"net/http"
	"net/url"
	"path/filepath"
	"testing"
)

func TestDefaultProxyAndValidateProxyURL(t *testing.T) {
	if got := DefaultSystemSettings().ProxyURL; got != "http://192.168.31.233:7890" {
		t.Fatalf("DefaultSystemSettings().ProxyURL = %q, want http://192.168.31.233:7890", got)
	}
	validCases := []string{
		"",
		"   ",
		"http://192.168.31.233:7890",
		"https://user:pass@proxy.example.com:8443",
		"socks5://127.0.0.1:1080",
		"socks5h://u:p@10.0.0.2:1080",
	}
	for _, tc := range validCases {
		if _, err := ValidateProxyURL(tc); err != nil {
			t.Errorf("ValidateProxyURL(%q) unexpected error: %v", tc, err)
		}
	}
	invalidCases := []string{
		"ftp://127.0.0.1:21",
		"192.168.31.233:7890",
		"http://",
		"http://bad host:7890",
	}
	for _, tc := range invalidCases {
		if _, err := ValidateProxyURL(tc); err == nil {
			t.Errorf("ValidateProxyURL(%q) expected error, got nil", tc)
		}
	}
}

func TestProxyFuncBypassLoopback(t *testing.T) {
	fn := ProxyFuncBypassLoopback(DefaultProxyURL)
	if fn == nil {
		t.Fatal("expected non-nil proxy func")
	}
	for _, target := range []string{
		"http://127.0.0.1:8086/api/v2/health",
		"http://localhost:8096/emby",
		"http://[::1]:8080/test",
		"http://sub.localhost:9000/x",
	} {
		u, _ := url.Parse(target)
		req := &http.Request{URL: u}
		got, err := fn(req)
		if err != nil || got != nil {
			t.Errorf("expected loopback bypass for %s, got proxy=%v err=%v", target, got, err)
		}
	}
	extURL, _ := url.Parse("https://api.themoviedb.org/3/search/tv")
	got, err := fn(&http.Request{URL: extURL})
	if err != nil || got == nil || got.String() != DefaultProxyURL {
		t.Fatalf("expected external URL routed via %s, got proxy=%v err=%v", DefaultProxyURL, got, err)
	}
}

func TestIsBlockedProxyHost(t *testing.T) {
	for _, blocked := range []string{
		"",
		"metadata.google.internal",
		"metadata.goog",
		"169.254.169.254",
		"0.0.0.0",
		"fe80::1",
		"fd00:ec2::254",
	} {
		if !IsBlockedProxyHost(blocked) {
			t.Errorf("expected host %q blocked", blocked)
		}
	}
	for _, allowed := range []string{
		"192.168.31.233",
		"10.0.0.1",
		"127.0.0.1",
		"proxy.example.com",
	} {
		if IsBlockedProxyHost(allowed) {
			t.Errorf("expected host %q allowed", allowed)
		}
	}
}

func TestLegacyEmptyProxyOneTimeMigration(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy.db")
	db, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a legacy DB that has empty proxyUrl and no default_proxy_seeded marker.
	sys, err := db.GetSystemSettings()
	if err != nil {
		t.Fatal(err)
	}
	if sys.ProxyURL != DefaultProxyURL {
		t.Fatalf("new DB expected default proxy %q, got %q", DefaultProxyURL, sys.ProxyURL)
	}
	sys.ProxyURL = ""
	if err := db.SaveSystemSettings(sys); err != nil {
		t.Fatal(err)
	}
	if _, err := db.sql.Exec(`DELETE FROM kv_config WHERE namespace='system' AND key='default_proxy_seeded'`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	// Re-open: legacy empty proxyUrl must migrate once to DefaultProxyURL.
	db2, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	sys2, err := db2.GetSystemSettings()
	if err != nil {
		t.Fatal(err)
	}
	if sys2.ProxyURL != DefaultProxyURL {
		t.Fatalf("legacy DB expected migrated proxy %q, got %q", DefaultProxyURL, sys2.ProxyURL)
	}
	// Now user explicitly clears proxyUrl to use direct mode.
	sys2.ProxyURL = ""
	if err := db2.SaveSystemSettings(sys2); err != nil {
		t.Fatal(err)
	}
	_ = db2.Close()

	// Re-open again: explicit empty proxyUrl must remain empty and not be overwritten.
	db3, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db3.Close()
	sys3, err := db3.GetSystemSettings()
	if err != nil {
		t.Fatal(err)
	}
	if sys3.ProxyURL != "" {
		t.Fatalf("explicitly cleared proxyUrl was overwritten on reopen: %q", sys3.ProxyURL)
	}
}

func TestApplyProxyToTransportSocks5h(t *testing.T) {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if err := ApplyProxyToTransport(tr, "socks5h://user:pass@127.0.0.1:1080"); err != nil {
		t.Fatalf("ApplyProxyToTransport socks5h failed: %v", err)
	}
	if tr.Proxy != nil || tr.DialContext == nil {
		t.Fatal("expected socks5h to clear tr.Proxy and install custom DialContext")
	}
	tr2 := http.DefaultTransport.(*http.Transport).Clone()
	if err := ApplyProxyToTransport(tr2, DefaultProxyURL); err != nil {
		t.Fatalf("ApplyProxyToTransport http failed: %v", err)
	}
	if tr2.Proxy == nil {
		t.Fatal("expected http proxy to install Proxy func")
	}
}

func TestWave53IsBlockedProxyHostBlocksCGNATZeroNetAndTrailingDot(t *testing.T) {
	blocked := []string{
		"100.100.100.200",
		"100.64.0.1",
		"0.0.0.1",
		"fd00:ec2::254",
		"64:ff9b::a9fe:a9fe",
		"metadata.google.internal.",
		"METADATA.GOOG.",
		"metadata.azure.com",
		"64:ff9b:1::1",
		"::ffff:100.100.100.200",
	}
	for _, h := range blocked {
		if !IsBlockedProxyHost(h) {
			t.Fatalf("expected IsBlockedProxyHost(%q) == true", h)
		}
	}
	for _, h := range []string{"192.168.31.233", "10.0.0.1", "127.0.0.1", "example.com"} {
		if IsBlockedProxyHost(h) {
			t.Fatalf("expected IsBlockedProxyHost(%q) == false", h)
		}
	}
}
