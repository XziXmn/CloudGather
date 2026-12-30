package api

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestRound9BDetectRequestBaseURLAndGetNoHijack(t *testing.T) {
	t.Setenv("CIRRO_TRUSTED_PROXIES", "")
	t.Setenv("CIRRO_PUBLIC_URL", "")

	req := httptest.NewRequest(http.MethodGet, "http://192.168.31.160:3603/api/v2/bootstrap", nil)
	req.RemoteAddr = "10.20.30.40:5555"
	req.Header.Set("X-Forwarded-Host", "evil.tld")
	req.Header.Set("X-Forwarded-Proto", "https")

	if got := detectRequestBaseURL(req); got != "http://192.168.31.160:3603" {
		t.Fatalf("untrusted proxy header must be ignored, got %q", got)
	}

	tmp := t.TempDir()
	db, err := store.Open(filepath.Join(tmp, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_ = db.SaveMediaWarpSettings(store.MediaWarpSettings{
		BaseURL:     "http://192.168.31.160:3603",
		BaseURLAuto: true,
	})
	srv := NewServer(db, tmp, nil)
	evilReq := httptest.NewRequest(http.MethodGet, "http://evil.example:9999/api/v2/bootstrap", nil)
	mw := srv.resolveAutoMediaWarp(evilReq)
	if mw.BaseURL != "http://192.168.31.160:3603" {
		t.Fatalf("GET must not overwrite non-loopback BaseURL, got %q", mw.BaseURL)
	}
}

func TestRound9BMaskExtraAndSanitizeURLSecrets(t *testing.T) {
	masked := store.MaskExtra(map[string]any{
		"webhookUrl":   "https://discord.com/api/webhooks/12345/secret-token",
		"webhookUrls":  []string{"https://hooks.slack.com/services/A/B/C"},
		"mirrorUrl":    "https://user:pass@mirror.example.com/api?key=abc",
		"metaAiBaseUrl": "https://user:pass@ai.example.com/v1?token=xyz",
	})
	if strings.Contains(masked["webhookUrl"].(string), "secret-token") {
		t.Fatalf("webhookUrl leaked path secret: %q", masked["webhookUrl"])
	}
	if strings.Contains(masked["webhookUrls"].([]string)[0], "/services/A/B/C") {
		t.Fatalf("webhookUrls leaked path secret: %v", masked["webhookUrls"])
	}
	if strings.Contains(masked["mirrorUrl"].(string), "pass") || strings.Contains(masked["mirrorUrl"].(string), "abc") {
		t.Fatalf("mirrorUrl leaked secret: %q", masked["mirrorUrl"])
	}
	if got := store.SanitizeURLSecrets("http://192.168.31.160:3603/play/s/999999/deadbeef/id/st_1/123.iso"); strings.Contains(got, "deadbeef") {
		t.Fatalf("SanitizeURLSecrets leaked /play/s/ path sig: %q", got)
	}
}

func TestRound9BValidateProxyURLBlocksMetadataAllowsLAN(t *testing.T) {
	if _, err := store.ValidateProxyURL("http://169.254.169.254:80"); err == nil {
		t.Fatalf("expected cloud metadata proxy to be rejected")
	}
	if _, err := store.ValidateProxyURL("http://metadata.google.internal:80"); err == nil {
		t.Fatalf("expected metadata.google.internal proxy to be rejected")
	}
	if got, err := store.ValidateProxyURL("http://192.168.31.233:7890"); err != nil || got != "http://192.168.31.233:7890" {
		t.Fatalf("expected LAN proxy to be allowed, got %q err=%v", got, err)
	}
}
