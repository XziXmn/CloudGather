package api

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestGlobalProxySettingsValidationAndTestEndpoint(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "proxy.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	srv := NewServer(db, dir, nil)
	h := srv.Handler()

	// 1. Default proxy is empty (direct mode) on fresh DB.
	sys, err := db.GetSystemSettings()
	if err != nil {
		t.Fatal(err)
	}
	if sys.ProxyURL != "" {
		t.Fatalf("expected empty default proxy (direct mode), got %q", sys.ProxyURL)
	}

	// 2. PUT /api/v2/settings rejects invalid proxyUrl with HTTP 400.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/v2/settings", strings.NewReader(`{"proxyUrl":"ftp://192.168.31.233:7890"}`))
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid proxyUrl, got %d (%s)", rec.Code, rec.Body.String())
	}

	// 3. POST /api/v2/settings/test-proxy empty returns ok:false friendly message.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v2/settings/test-proxy", strings.NewReader(`{"proxyUrl":""}`))
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":false`) || !strings.Contains(rec.Body.String(), "请先填写代理地址") {
		t.Fatalf("unexpected empty test-proxy response: %d %s", rec.Code, rec.Body.String())
	}

	// 4. POST /api/v2/settings/test-proxy blocks cloud metadata IP.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v2/settings/test-proxy", strings.NewReader(`{"proxyUrl":"http://169.254.169.254:80"}`))
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":false`) || !strings.Contains(rec.Body.String(), "元数据") {
		t.Fatalf("expected metadata proxy blocked, got %d %s", rec.Code, rec.Body.String())
	}

	// 5. Redacted placeholder resolves to stored real proxyUrl (and fails without leaking secret).
	sys.ProxyURL = "http://myuser:top_secret_pw@127.0.0.1:1"
	if err := db.SaveSystemSettings(sys); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v2/settings/test-proxy", strings.NewReader(`{"proxyUrl":"http://<redacted>@127.0.0.1:1"}`))
	h.ServeHTTP(rec, req)
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, `"ok":false`) || !strings.Contains(body, "127.0.0.1:1") {
		t.Fatalf("expected redacted proxy to fall back to stored addr, got %d %s", rec.Code, body)
	}
	if strings.Contains(body, "top_secret_pw") || strings.Contains(body, "myuser") {
		t.Fatalf("test-proxy leaked proxy credentials: %s", body)
	}

	// 6. Clearing proxyUrl via PUT /api/v2/settings switches to direct mode.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/api/v2/settings", strings.NewReader(`{"proxyUrl":""}`))
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("failed to clear proxyUrl: %d %s", rec.Code, rec.Body.String())
	}
	after, _ := db.GetSystemSettings()
	if after.ProxyURL != "" {
		t.Fatalf("expected empty proxyUrl after clearing, got %q", after.ProxyURL)
	}
}
