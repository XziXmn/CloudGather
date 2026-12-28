package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/bus"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWaveM1ACORSHTTPSReverseProxy(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	srv := NewServer(db, dir, nil)
	h := srv.Handler()

	// 1. Without CIRRO_TRUSTED_PROXIES, spoofed X-Forwarded-Proto: https is NOT trusted -> 403.
	t.Setenv("CIRRO_TRUSTED_PROXIES", "")
	t.Setenv("CIRRO_CORS_ORIGINS", "")
	req1 := httptest.NewRequest(http.MethodPost, "/api/v2/auth/login", bytes.NewReader([]byte(`{"password":"x"}`)))
	req1.Host = "cirro.example.com"
	req1.RemoteAddr = "127.0.0.1:54321"
	req1.Header.Set("Origin", "https://cirro.example.com")
	req1.Header.Set("X-Forwarded-Proto", "https")
	req1.Header.Set("Content-Type", "application/json")
	w1 := httptest.NewRecorder()
	h.ServeHTTP(w1, req1)
	if w1.Code != http.StatusForbidden {
		t.Fatalf("expected 403 without trusted proxy, got %d (%s)", w1.Code, w1.Body.String())
	}

	// 2. With CIRRO_TRUSTED_PROXIES=127.0.0.1, HTTPS origin matching X-Forwarded-Proto: https is allowed.
	t.Setenv("CIRRO_TRUSTED_PROXIES", "127.0.0.1")
	req2 := httptest.NewRequest(http.MethodPost, "/api/v2/auth/login", bytes.NewReader([]byte(`{"password":"x"}`)))
	req2.Host = "cirro.example.com"
	req2.RemoteAddr = "127.0.0.1:54321"
	req2.Header.Set("Origin", "https://cirro.example.com")
	req2.Header.Set("X-Forwarded-Proto", "https")
	req2.Header.Set("Content-Type", "application/json")
	w2 := httptest.NewRecorder()
	h.ServeHTTP(w2, req2)
	if w2.Code == http.StatusForbidden {
		t.Fatalf("expected trusted HTTPS reverse proxy origin allowed, got 403 (%s)", w2.Body.String())
	}
	if got := w2.Header().Get("Access-Control-Allow-Origin"); got != "https://cirro.example.com" {
		t.Fatalf("expected ACAO header echoed, got %q", got)
	}

	// 3. Downgraded Origin: http:// against trusted HTTPS proxy must still be rejected with 403.
	req3 := httptest.NewRequest(http.MethodPost, "/api/v2/auth/login", bytes.NewReader([]byte(`{"password":"x"}`)))
	req3.Host = "cirro.example.com"
	req3.RemoteAddr = "127.0.0.1:54321"
	req3.Header.Set("Origin", "http://cirro.example.com")
	req3.Header.Set("X-Forwarded-Proto", "https")
	req3.Header.Set("Content-Type", "application/json")
	w3 := httptest.NewRecorder()
	h.ServeHTTP(w3, req3)
	if w3.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for downgraded http origin on https proxy, got %d", w3.Code)
	}
}

func TestWaveM1AXFFRightToLeftAndLoginFailsCap(t *testing.T) {
	t.Setenv("CIRRO_TRUSTED_PROXIES", "10.0.0.0/8")
	r := httptest.NewRequest(http.MethodPost, "/api/v2/auth/login", nil)
	r.RemoteAddr = "10.0.0.2:1234"
	r.Header.Set("X-Forwarded-For", "1.2.3.4, 203.0.113.9, 10.0.0.1")
	if got := resolveLoginClientIP(r); got != "203.0.113.9" {
		t.Fatalf("expected right-most untrusted IP 203.0.113.9, got %q", got)
	}

	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	sys, _ := db.GetSystemSettings()
	sys.AuthEnabled = true
	sys.AdminPassword = "correct-password-123"
	if err := db.SaveSystemSettings(sys); err != nil {
		t.Fatal(err)
	}
	srv := NewServer(db, dir, nil)
	now := time.Now()
	srv.loginMu.Lock()
	for i := 0; i < 4096; i++ {
		ip := fmt.Sprintf("198.51.%d.%d", i/256, i%256)
		srv.loginFails[ip] = loginFailState{
			count:       5,
			lockedUntil: now.Add(5 * time.Minute),
			lastFailAt:  now,
		}
	}
	srv.loginMu.Unlock()

	req := httptest.NewRequest(http.MethodPost, "/api/v2/auth/login", bytes.NewReader([]byte(`{"password":"wrong"}`)))
	req.RemoteAddr = "203.0.113.200:9999"
	w := httptest.NewRecorder()
	srv.handleAuthLogin(w, req)

	srv.loginMu.Lock()
	sz := len(srv.loginFails)
	srv.loginMu.Unlock()
	if sz > 4096 {
		t.Fatalf("expected loginFails hard-capped at 4096, got %d", sz)
	}
}

func TestWaveM1AAIURLSSRFAndStorageTypeLock(t *testing.T) {
	origLookup := aiURLLookupIP
	defer func() { aiURLLookupIP = origLookup }()
	aiURLLookupIP = func(_ context.Context, host string) ([]netip.Addr, error) {
		switch host {
		case "public.example.com":
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
		case "rebind-priv.example.com":
			return []netip.Addr{netip.MustParseAddr("10.0.0.1")}, nil
		case "rebind-meta.example.com":
			return []netip.Addr{netip.MustParseAddr("169.254.169.254")}, nil
		default:
			return nil, fmt.Errorf("nxdomain")
		}
	}

	blocked := []string{
		"http://localhost./",
		"http://metadata.google.internal./",
		"http://metadata.goog/",
		"http://instance-data/",
		"http://host.docker.internal:8086",
		"http://emby:8096",
		"http://0.1.2.3:8086",
		"http://[64:ff9b::169.254.169.254]/",
		"http://2130706433:8086",
		"http://127.1:8086",
		"http://0x7f000001:8086",
		"http://rebind-priv.example.com/",
		"http://rebind-meta.example.com/",
		"http://unknown.example.com/",
	}
	for _, u := range blocked {
		if !isBlockedAIURL(u) {
			t.Fatalf("expected isBlockedAIURL(%q) == true", u)
		}
	}
	if isBlockedAIURL("https://public.example.com/dav") {
		t.Fatal("expected public domain resolving to 93.184.216.34 allowed")
	}

	// AI must not change DriverType of existing local storage to webdav.
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	srv := NewServer(db, dir, nil)
	aiCfg := bus.Principal{ID: "ai1", Name: "AI", Kind: "ai", Perms: []string{bus.PermConfig}}
	if _, err := srv.Bus.Call(context.Background(), aiCfg, "storage.save", json.RawMessage(`{"id":"local-default","name":"Hijack","type":"webdav","config":{"host":""}}`)); err == nil {
		t.Fatal("expected AI changing local-default driver type to webdav rejected")
	}
}
