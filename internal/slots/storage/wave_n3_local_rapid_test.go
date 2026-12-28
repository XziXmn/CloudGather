package storage

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestParseRapidManifestNormalizesBasename(t *testing.T) {
	raw := "0123456789abcdef0123456789abcdef#2048#Movies/Show/EP01.mkv"
	ents, err := ParseRapidManifest(raw)
	if err != nil || len(ents) != 1 {
		t.Fatalf("ParseRapidManifest failed: %+v err=%v", ents, err)
	}
	if ents[0].Name != "EP01.mkv" {
		t.Fatalf("expected pure filename Name='EP01.mkv', got %q", ents[0].Name)
	}
	if ents[0].Path != "Movies/Show/EP01.mkv" {
		t.Fatalf("expected relative Path preserved, got %q", ents[0].Path)
	}
}

func TestLocalDriverMountMarkerCaseDirRejectAndRFC8089(t *testing.T) {
	root := t.TempDir()
	marker := filepath.Join(root, ".mounted")
	subDir := filepath.Join(root, "SubDir")
	specialFile := filepath.Join(root, "Movie #1 %50.mkv")
	_ = os.WriteFile(marker, []byte("ok"), 0o644)
	_ = os.MkdirAll(subDir, 0o755)
	_ = os.WriteFile(specialFile, []byte("video"), 0o644)

	drv := &LocalDriver{root: root, mountGuard: true, mountFile: ".mounted"}
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		if _, err := drv.WriteStream(context.Background(), "/.MOUNTED", 2, bytes.NewReader([]byte("no")), true); err == nil {
			t.Fatal("expected case-variant mount marker overwrite blocked")
		}
	}
	if _, _, err := drv.OpenRead(context.Background(), "/SubDir"); err == nil {
		t.Fatal("expected OpenRead on directory rejected")
	}
	if _, err := drv.WriteStream(context.Background(), "/SubDir", 3, bytes.NewReader([]byte("abc")), false); err == nil {
		t.Fatal("expected WriteStream on directory rejected")
	}
	u, _, err := drv.ResolveDirectURL(context.Background(), "/Movie #1 %50.mkv", "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(u, "file:///") || strings.Contains(u, "#") || strings.Contains(u, "?") {
		t.Fatalf("expected RFC 8089 encoded file:/// URL, got %q", u)
	}
}
