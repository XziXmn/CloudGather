package storage

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWave76SafeDirectClientPerRequestProxyIsolation(t *testing.T) {
	directHits := 0
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		directHits++
		w.WriteHeader(http.StatusOK)
	}))
	defer targetSrv.Close()

	u, err := url.Parse(targetSrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	// Configure proxy pointing to targetSrv while NO_PROXY excludes its host:
	// neither first nor subsequent request may bypass loopback SSRF guard via cached proxy map.
	t.Setenv("HTTP_PROXY", targetSrv.URL)
	t.Setenv("HTTPS_PROXY", targetSrv.URL)
	t.Setenv("NO_PROXY", u.Hostname())

	client := NewSafeDirectClient("https://api.guangyapan.com", 3*time.Second)
	defer client.CloseIdleConnections()

	// Also verify nil request guard on Transport.Proxy does not panic.
	if rt, ok := client.Transport.(*safeDirectRoundTripper); ok {
		if _, perr := rt.base.Proxy(nil); perr != nil {
			t.Fatalf("expected nil req Proxy to return nil err, got %v", perr)
		}
	}

	req1, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, targetSrv.URL+"/a", nil)
	if _, err := client.Do(req1); err == nil {
		t.Fatal("expected direct loopback request excluded by NO_PROXY to be blocked")
	}
	req2, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, targetSrv.URL+"/b", nil)
	if _, err := client.Do(req2); err == nil {
		t.Fatal("expected second direct loopback request to stay blocked")
	}
	if directHits != 0 {
		t.Fatalf("expected 0 direct hits, got %d", directHits)
	}
}

func TestWave76LocalDriverListSymlinks(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	innerDir := filepath.Join(root, "real_dir")
	if err := os.Mkdir(innerDir, 0o755); err != nil {
		t.Fatal(err)
	}
	outsideFile := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(innerDir, filepath.Join(root, "link_in")); err != nil {
		t.Skipf("symlink not supported in this environment: %v", err)
	}
	_ = os.Symlink(outsideFile, filepath.Join(root, "link_out"))
	_ = os.Symlink(filepath.Join(root, "does_not_exist"), filepath.Join(root, "link_dangling"))

	drv := NewLocalDriver(root, false, "")
	entries, err := drv.List(context.Background(), "/")
	if err != nil {
		t.Fatal(err)
	}
	byName := make(map[string]Entry, len(entries))
	for _, e := range entries {
		byName[e.Name] = e
	}
	if inEnt, ok := byName["link_in"]; !ok || !inEnt.IsDir {
		t.Fatalf("expected in-root symlink dir to be listed with IsDir=true, got ok=%v ent=%+v", ok, inEnt)
	}
	if _, ok := byName["link_out"]; ok {
		t.Fatal("expected outside symlink to be skipped")
	}
	if _, ok := byName["link_dangling"]; ok {
		t.Fatal("expected dangling symlink to be skipped")
	}
}
