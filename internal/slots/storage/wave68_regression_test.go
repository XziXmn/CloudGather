package storage

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWave68SafeDirectURLAndAuthSessionConsumeAndMoveLstat(t *testing.T) {
	// 1. ValidateDirectURL enforces metadata/loopback/private rules even when HTTP_PROXY is set.
	t.Setenv("HTTP_PROXY", "http://192.168.31.233:7890")
	t.Setenv("HTTPS_PROXY", "http://192.168.31.233:7890")
	for _, bad := range []string{
		"http://169.254.169.254/latest/meta-data",
		"https://metadata.azure.com/metadata",
		"http://0177.0.0.1/test",
		"http://127.0.0.1/test",
		"http://10.0.0.1/test",
		"http://sub.localhost/test",
		"ftp://example.com/a.mkv",
	} {
		if err := ValidateDirectURL(context.Background(), bad, false); err == nil {
			t.Errorf("expected ValidateDirectURL(%s, false) to fail", bad)
		}
	}
	if err := ValidateDirectURL(context.Background(), "http://127.0.0.1:8080/a.mkv", true); err != nil {
		t.Errorf("expected allowLocal=true to permit loopback httptest URL, got %v", err)
	}
	if !matchesConfiguredEnvProxy("http://cdn.example.com/a.mkv", "192.168.31.233:7890") {
		t.Error("expected exact env proxy host:port to match")
	}
	if matchesConfiguredEnvProxy("http://cdn.example.com/a.mkv", "192.168.31.233:9999") {
		t.Error("expected non-proxy LAN port NOT to bypass SSRF dial checks")
	}

	// 2. stableConfigFingerprint ignores device_id.
	s1 := store.Storage{DriverType: "guangya", Config: store.StorageConfig{Extra: map[string]any{"auth_mode": "api_full", "device_id": "dev_a"}}}
	s2 := store.Storage{DriverType: "guangya", Config: store.StorageConfig{Extra: map[string]any{"auth_mode": "api_full", "device_id": "dev_b"}}}
	if stableConfigFingerprint(s1) != stableConfigFingerprint(s2) {
		t.Fatal("stableConfigFingerprint must ignore auto-generated device_id")
	}

	// 3. AuthSessionManager clears plaintext credentials from server memory after first authorized read.
	mgr := NewAuthSessionManager()
	sess := mgr.Start("pan123", "123")
	mgr.mu.Lock()
	mgr.sessions[sess.ID].Status = "authorized"
	mgr.sessions[sess.ID].Token = "secret_tok"
	mgr.sessions[sess.ID].RefreshToken = "secret_ref"
	mgr.sessions[sess.ID].Extra = map[string]any{"web_auth_token": "secret_web"}
	mgr.mu.Unlock()

	first, ok := mgr.Poll(sess.ID)
	if !ok || first.Token != "secret_tok" || first.RefreshToken != "secret_ref" {
		t.Fatalf("first authorized Poll must deliver credentials, got %+v", first)
	}
	second, ok := mgr.Poll(sess.ID)
	if !ok || second.Token != "" || second.RefreshToken != "" || second.Extra != nil {
		t.Fatalf("subsequent Poll must NOT re-expose consumed credentials, got %+v", second)
	}

	// 4. SafeJoin works when root does not exist yet.
	missingRoot := filepath.Join(t.TempDir(), "not-yet-created", "sub")
	joined, err := SafeJoin(missingRoot, "/movie/a.mkv")
	if err != nil || !strings.HasSuffix(filepath.ToSlash(joined), "/movie/a.mkv") {
		t.Fatalf("SafeJoin on non-existent root failed: %q err=%v", joined, err)
	}

	// 5. LocalDriver.Move refuses to overwrite a dangling symlink destination.
	root := t.TempDir()
	srcDir := filepath.Join(root, "src")
	dstDir := filepath.Join(root, "dst")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "a.txt"), []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	danglingTarget := filepath.Join(root, "does-not-exist")
	if err := os.Symlink(danglingTarget, filepath.Join(dstDir, "a.txt")); err == nil {
		drv := NewLocalDriver(root, false, "")
		if merr := drv.Move(context.Background(), "/src/a.txt", "/dst"); merr == nil {
			t.Fatal("expected LocalDriver.Move to refuse overwriting dangling symlink")
		}
	} else if runtime.GOOS != "windows" {
		t.Fatalf("unexpected symlink creation failure: %v", err)
	}
}
