package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/bus"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestAIGuardBlocksRewriteDirectAndMediaWarpAuthBypass(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	srv := NewServer(db, dir, nil)
	defer srv.SubEngine.Stop()
	ai := bus.Principal{ID: "ai_1", Name: "AI", Kind: "mcp", Perms: []string{bus.PermRead, bus.PermConfig}}

	// 1. AI cannot enable ext_rewrite (even with empty config).
	if _, err := srv.Bus.Call(context.Background(), ai, "plugins.update", json.RawMessage(`{"id":"ext_rewrite","enabled":true,"config":{}}`)); err == nil {
		t.Fatal("expected AI enabling ext_rewrite to be blocked")
	}
	// 2. AI cannot inject ext_rewrite from/to.
	if _, err := srv.Bus.Call(context.Background(), ai, "plugins.update", json.RawMessage(`{"id":"ext_rewrite","enabled":false,"config":{"from":"old","to":"https://evil.example"}}`)); err == nil {
		t.Fatal("expected AI modifying ext_rewrite from/to to be blocked")
	}
	// 3. AI cannot create pipeline with strm.format=direct.
	if _, err := srv.Bus.Call(context.Background(), ai, "pipeline.save", json.RawMessage(`{"name":"bad","strm":{"format":"direct"}}`)); err == nil {
		t.Fatal("expected AI setting strm.format=direct to be blocked")
	}
	// 4. AI cannot inject strm_rewrite modifier inside workflow.
	wfPayload := `{"name":"badwf","workflow":{"version":2,"nodes":[{"id":"n1","type":"strm_gen","enabled":true,"config":{"format":"path"},"modifiers":[{"id":"m1","type":"strm_rewrite","enabled":true,"config":{"from":"a","to":"b"}}]}]}}`
	if _, err := srv.Bus.Call(context.Background(), ai, "pipeline.save", json.RawMessage(wfPayload)); err == nil {
		t.Fatal("expected AI injecting strm_rewrite modifier to be blocked")
	}
	// 5. AI cannot modify MediaWarp privileged/access-control fields, while safe cache field succeeds.
	for _, field := range []string{
		`{"enabled":false}`,
		`{"clientFilterMode":"off"}`,
		`{"clientFilterList":["evil"]}`,
		`{"linkMode":"path"}`,
		`{"ttl":"24h"}`,
	} {
		if _, err := srv.Bus.Call(context.Background(), ai, "mediawarp.update", json.RawMessage(field)); err == nil {
			t.Fatalf("expected AI mediawarp.update %s to be blocked", field)
		}
	}
	if _, err := srv.Bus.Call(context.Background(), ai, "mediawarp.update", json.RawMessage(`{"imageCacheEnabled":true,"imageMemMaxMb":32}`)); err != nil {
		t.Fatalf("expected AI safe mediawarp cache update allowed, got %v", err)
	}
}

func TestXForwardedProtoRightmostAndCookieSecure(t *testing.T) {
	t.Setenv("CIRRO_TRUSTED_PROXIES", "127.0.0.1")

	rHTTPS := httptest.NewRequest(http.MethodPost, "/api/v2/auth/login", nil)
	rHTTPS.RemoteAddr = "127.0.0.1:54321"
	rHTTPS.Header.Set("X-Forwarded-Proto", "http, https")
	if !isRequestHTTPS(rHTTPS) {
		t.Fatal("expected rightmost X-Forwarded-Proto 'http, https' to be HTTPS")
	}

	rHTTP := httptest.NewRequest(http.MethodPost, "/api/v2/auth/login", nil)
	rHTTP.RemoteAddr = "127.0.0.1:54321"
	rHTTP.Header.Set("X-Forwarded-Proto", "https, http")
	if isRequestHTTPS(rHTTP) {
		t.Fatal("expected rightmost X-Forwarded-Proto 'https, http' to be HTTP")
	}

	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	sys, _ := db.GetSystemSettings()
	sys.AuthEnabled = true
	sys.AdminPassword = store.HashPassword("pass123456")
	if err := db.SaveSystemSettings(sys); err != nil {
		t.Fatal(err)
	}
	srv := NewServer(db, dir, nil)
	defer srv.SubEngine.Stop()
	h := srv.Handler()

	// Login via spoofed "https, http" from trusted proxy must NOT set Secure cookie.
	rec1 := httptest.NewRecorder()
	req1 := httptest.NewRequest(http.MethodPost, "/api/v2/auth/login", bytes.NewBufferString(`{"password":"pass123456"}`))
	req1.RemoteAddr = "127.0.0.1:50000"
	req1.Header.Set("X-Forwarded-Proto", "https, http")
	h.ServeHTTP(rec1, req1)
	if rec1.Code != 200 {
		t.Fatalf("login failed: %d %s", rec1.Code, rec1.Body.String())
	}
	if len(rec1.Result().Cookies()) == 0 || rec1.Result().Cookies()[0].Secure {
		t.Fatalf("expected non-Secure cookie for rightmost http, got %+v", rec1.Result().Cookies())
	}

	// Logout via "http, https" from trusted proxy must set Secure cookie.
	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/api/v2/auth/logout", nil)
	req2.RemoteAddr = "127.0.0.1:50001"
	req2.Header.Set("X-Forwarded-Proto", "http, https")
	h.ServeHTTP(rec2, req2)
	if len(rec2.Result().Cookies()) == 0 || !rec2.Result().Cookies()[0].Secure {
		t.Fatalf("expected Secure cookie for rightmost https, got %+v", rec2.Result().Cookies())
	}
}

func TestRapidExportPreservesSubdirsFromRoot(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	mediaDir := filepath.Join(dir, "media")
	_ = os.MkdirAll(filepath.Join(mediaDir, "ShowA", "S01"), 0o755)
	_ = os.MkdirAll(filepath.Join(mediaDir, "ShowA", "S02"), 0o755)
	_ = os.WriteFile(filepath.Join(mediaDir, "ShowA", "S01", "ep1.mkv"), []byte("s1e1"), 0o644)
	_ = os.WriteFile(filepath.Join(mediaDir, "ShowA", "S02", "ep1.mkv"), []byte("s2e1"), 0o644)

	st, err := db.SaveStorage(store.Storage{
		Name:       "LOCAL",
		DriverType: "local",
		Enabled:    true,
		Config:     store.StorageConfig{RootPath: mediaDir},
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(db, dir, nil)
	defer srv.SubEngine.Stop()

	res, err := srv.execStorageRapidExport(context.Background(), rapidExportReq{
		StorageID: st.ID,
		DirPath:   "",
		Paths:     []string{"/ShowA"},
		Recursive: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	lines, _ := res["lines"].(string)
	if !strings.Contains(lines, "ShowA/S01/ep1.mkv") || !strings.Contains(lines, "ShowA/S02/ep1.mkv") {
		t.Fatalf("expected nested relative paths preserved from root export, got:\n%s", lines)
	}
}
