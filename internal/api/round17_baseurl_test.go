package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/bus"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func newBaseURLTestServer(t *testing.T) (*Server, *store.DB) {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	srv := NewServer(db, dir, nil)
	srv.SetHeadless(true)
	return srv, db
}

func TestAutoDetectBaseURLAndManualOverride(t *testing.T) {
	t.Setenv("CIRRO_PUBLIC_URL", "")
	srv, db := newBaseURLTestServer(t)
	h := srv.Handler()

	// 1. First GET /api/v2/bootstrap from LAN host auto-persists baseUrl and reflects in sampleUrl.
	req := httptest.NewRequest(http.MethodGet, "http://192.168.31.160:3603/api/v2/bootstrap", nil)
	req.Host = "192.168.31.160:3603"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("bootstrap status=%d body=%s", rec.Code, rec.Body.String())
	}
	var boot struct {
		MediaWarp store.MediaWarpSettings `json:"mediawarp"`
		SampleURL string                  `json:"sampleUrl"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &boot); err != nil {
		t.Fatalf("decode bootstrap: %v", err)
	}
	if boot.MediaWarp.BaseURL != "http://192.168.31.160:3603" || !boot.MediaWarp.BaseURLAuto {
		t.Fatalf("expected auto baseUrl=http://192.168.31.160:3603 auto=true, got %q auto=%v", boot.MediaWarp.BaseURL, boot.MediaWarp.BaseURLAuto)
	}
	if !strings.HasPrefix(boot.SampleURL, "http://192.168.31.160:3603/play/") {
		t.Fatalf("expected sampleUrl with auto baseUrl, got %q", boot.SampleURL)
	}
	stored, _ := db.GetMediaWarpSettings()
	if stored.BaseURL != "http://192.168.31.160:3603" || !stored.BaseURLAuto {
		t.Fatalf("expected DB persisted auto baseUrl, got %q auto=%v", stored.BaseURL, stored.BaseURLAuto)
	}

	// 2. Subsequent loopback request must NOT downgrade non-loopback baseUrl.
	reqLoop := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:3603/api/v2/mediawarp", nil)
	reqLoop.Host = "127.0.0.1:3603"
	recLoop := httptest.NewRecorder()
	h.ServeHTTP(recLoop, reqLoop)
	if recLoop.Code != http.StatusOK {
		t.Fatalf("mediawarp GET status=%d", recLoop.Code)
	}
	stored, _ = db.GetMediaWarpSettings()
	if stored.BaseURL != "http://192.168.31.160:3603" {
		t.Fatalf("loopback downgraded baseUrl to %q", stored.BaseURL)
	}

	// 3. Untrusted GET must NOT overwrite existing non-loopback baseUrl;
	// trusted proxy works on empty/loopback baseUrl and takes rightmost token.
	reqUntrusted := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:3603/api/v2/mediawarp", nil)
	reqUntrusted.Host = "127.0.0.1:3603"
	reqUntrusted.Header.Set("X-Forwarded-Proto", "https")
	reqUntrusted.Header.Set("X-Forwarded-Host", "evil.example.com, proxy.internal")
	recUntrusted := httptest.NewRecorder()
	h.ServeHTTP(recUntrusted, reqUntrusted)
	stored, _ = db.GetMediaWarpSettings()
	if stored.BaseURL != "http://192.168.31.160:3603" {
		t.Fatalf("expected untrusted/existing baseUrl preserved, got %q", stored.BaseURL)
	}

	t.Setenv("CIRRO_TRUSTED_PROXIES", "192.0.2.1")
	stored.BaseURL = ""
	stored.BaseURLAuto = true
	_ = db.SaveMediaWarpSettings(stored)
	reqProxy := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:3603/api/v2/mediawarp", nil)
	reqProxy.RemoteAddr = "192.0.2.1:12345"
	reqProxy.Host = "127.0.0.1:3603"
	reqProxy.Header.Set("X-Forwarded-Proto", "https")
	reqProxy.Header.Set("X-Forwarded-Host", "spoofed.example.com, cirro.example.com")
	recProxy := httptest.NewRecorder()
	h.ServeHTTP(recProxy, reqProxy)
	stored, _ = db.GetMediaWarpSettings()
	if stored.BaseURL != "https://cirro.example.com" {
		t.Fatalf("expected trusted proxied rightmost baseUrl=https://cirro.example.com, got %q", stored.BaseURL)
	}

	stored.BaseURL = ""
	stored.BaseURLAuto = true
	_ = db.SaveMediaWarpSettings(stored)
	reqBadHost := httptest.NewRequest(http.MethodGet, "http://192.168.31.160:3603/api/v2/mediawarp", nil)
	reqBadHost.RemoteAddr = "192.0.2.1:12345"
	reqBadHost.Host = "192.168.31.160:3603"
	reqBadHost.Header.Set("X-Forwarded-Host", "evil.com/hack")
	recBad := httptest.NewRecorder()
	h.ServeHTTP(recBad, reqBadHost)
	stored, _ = db.GetMediaWarpSettings()
	if stored.BaseURL != "http://192.168.31.160:3603" {
		t.Fatalf("expected invalid X-Forwarded-Host ignored and fallback to Host, got %q", stored.BaseURL)
	}

	// 4. Manual baseUrl locks baseUrlAuto=false; keeping same baseUrl while updating ttl preserves baseUrlAuto; empty baseUrl restores auto.
	putManual := httptest.NewRequest(http.MethodPut, "http://192.168.31.160:3603/api/v2/mediawarp", strings.NewReader(`{"baseUrl":"https://custom.example.com/"}`))
	putManual.Host = "192.168.31.160:3603"
	putManual.Header.Set("Origin", "http://192.168.31.160:3603")
	recManual := httptest.NewRecorder()
	h.ServeHTTP(recManual, putManual)
	if recManual.Code != http.StatusOK {
		t.Fatalf("manual PUT status=%d body=%s", recManual.Code, recManual.Body.String())
	}
	stored, _ = db.GetMediaWarpSettings()
	if stored.BaseURL != "https://custom.example.com" || stored.BaseURLAuto {
		t.Fatalf("expected locked manual baseUrl, got %q auto=%v", stored.BaseURL, stored.BaseURLAuto)
	}

	reqOther := httptest.NewRequest(http.MethodGet, "http://10.0.0.9:3603/api/v2/bootstrap", nil)
	reqOther.Host = "10.0.0.9:3603"
	h.ServeHTTP(httptest.NewRecorder(), reqOther)
	stored, _ = db.GetMediaWarpSettings()
	if stored.BaseURL != "https://custom.example.com" || stored.BaseURLAuto {
		t.Fatalf("manual baseUrl should not be overwritten, got %q auto=%v", stored.BaseURL, stored.BaseURLAuto)
	}

	// Restore auto via empty baseUrl.
	putEmpty := httptest.NewRequest(http.MethodPut, "http://192.168.31.160:3603/api/v2/mediawarp", strings.NewReader(`{"baseUrl":""}`))
	putEmpty.Host = "192.168.31.160:3603"
	putEmpty.Header.Set("Origin", "http://192.168.31.160:3603")
	recEmpty := httptest.NewRecorder()
	h.ServeHTTP(recEmpty, putEmpty)
	if recEmpty.Code != http.StatusOK {
		t.Fatalf("empty PUT status=%d body=%s", recEmpty.Code, recEmpty.Body.String())
	}
	stored, _ = db.GetMediaWarpSettings()
	if stored.BaseURL != "http://192.168.31.160:3603" || !stored.BaseURLAuto {
		t.Fatalf("expected restored auto baseUrl, got %q auto=%v", stored.BaseURL, stored.BaseURLAuto)
	}

	// Updating ttl while sending same baseUrl keeps baseUrlAuto=true.
	putTTL := httptest.NewRequest(http.MethodPut, "http://192.168.31.160:3603/api/v2/mediawarp", strings.NewReader(`{"baseUrl":"http://192.168.31.160:3603","ttl":"24h"}`))
	putTTL.Host = "192.168.31.160:3603"
	putTTL.Header.Set("Origin", "http://192.168.31.160:3603")
	recTTL := httptest.NewRecorder()
	h.ServeHTTP(recTTL, putTTL)
	if recTTL.Code != http.StatusOK {
		t.Fatalf("ttl PUT status=%d body=%s", recTTL.Code, recTTL.Body.String())
	}
	stored, _ = db.GetMediaWarpSettings()
	if stored.TTL != "24h" || !stored.BaseURLAuto {
		t.Fatalf("expected ttl=24h and baseUrlAuto preserved true, got ttl=%q auto=%v", stored.TTL, stored.BaseURLAuto)
	}

	// 5. AI client cannot modify baseUrl or baseUrlAuto.
	aiCfg := bus.Principal{ID: "ai1", Name: "AI", Kind: "ai", Perms: []string{bus.PermRead, bus.PermConfig}}
	if _, err := srv.Bus.Call(context.Background(), aiCfg, "mediawarp.update", json.RawMessage(`{"baseUrl":"http://evil.local"}`)); err == nil || !strings.Contains(err.Error(), "安全保护") {
		t.Fatalf("expected AI baseUrl update rejected, got err=%v", err)
	}
	if _, err := srv.Bus.Call(context.Background(), aiCfg, "mediawarp.update", json.RawMessage(`{"baseUrlAuto":false}`)); err == nil || !strings.Contains(err.Error(), "安全保护") {
		t.Fatalf("expected AI baseUrlAuto update rejected, got err=%v", err)
	}
}
