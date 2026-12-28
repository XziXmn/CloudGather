package mediawarp

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWaveEPlayLocalXSSAndSubtitleCollision(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "mw.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	root := filepath.Join(dir, "media")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "evil.html"), []byte("<script>alert(1)</script>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "evil.svg"), []byte("<svg onload=alert(1)/>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "ok.mp4"), []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SaveStorage(store.Storage{
		ID:         "loc_mw",
		Name:       "loc",
		DriverType: "local",
		Enabled:    true,
		Config:     store.StorageConfig{RootPath: root},
	}); err != nil {
		t.Fatal(err)
	}
	mw := store.DefaultMediaWarpSettings()
	mw.Enabled = true
	mw.LanBypass = true
	mw.SignEnabled = false
	if err := db.SaveMediaWarpSettings(mw); err != nil {
		t.Fatal(err)
	}

	svc := NewService(db)
	for _, name := range []string{"evil.html", "evil.svg"} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/play/path/loc_mw/"+name, nil)
		req.RemoteAddr = "127.0.0.1:12345"
		svc.HandlePlay(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for %s, got %d", name, rec.Code)
		}
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/play/path/loc_mw/ok.mp4", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	svc.HandlePlay(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for ok.mp4, got %d", rec.Code)
	}
	if !strings.Contains(rec.Header().Get("Content-Security-Policy"), "sandbox") || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing security headers: csp=%q nosniff=%q", rec.Header().Get("Content-Security-Policy"), rec.Header().Get("X-Content-Type-Options"))
	}

	// writeCachedHTTPResponse must set nosniff and CSP sandbox for SVG/HTML
	cachedRec := httptest.NewRecorder()
	cachedReq := httptest.NewRequest(http.MethodGet, "/img", nil)
	hdr := make(http.Header)
	hdr.Set("Content-Type", "image/svg+xml")
	writeCachedHTTPResponse(cachedRec, cachedReq, &CachedResponse{StatusCode: 200, Header: hdr, Body: []byte("<svg/>")}, "HIT-MEM")
	if cachedRec.Header().Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(cachedRec.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("cached response missing security headers: %v", cachedRec.Header())
	}

	// Subtitle ASS conversion must not allow placeholder collision via &#1;0&#2; or raw \x010\x02
	got := convertSubtitleTextToASS("<b>hi</b> &#1;0&#2; \x010\x02 &lt;b&gt;lit&lt;/b&gt;")
	if strings.Count(got, `{\b1}`) != 1 || !strings.Contains(got, `{\b1}hi{\b0}`) || !strings.Contains(got, "<b>lit</b>") {
		t.Fatalf("unexpected ASS conversion result: %q", got)
	}
}
