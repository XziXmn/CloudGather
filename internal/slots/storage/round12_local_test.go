package storage

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRound12MountMarkerAncestorAndOverwriteGuards(t *testing.T) {
	root := t.TempDir()
	markerDir := filepath.Join(root, "guard")
	if err := os.MkdirAll(markerDir, 0o755); err != nil {
		t.Fatal(err)
	}
	markerFile := filepath.Join(markerDir, ".mounted")
	if err := os.WriteFile(markerFile, []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	drv := NewLocalDriver(root, true, "/guard/.mounted")
	ctx := context.Background()

	if err := drv.Remove(ctx, []string{"/guard"}); err == nil || !strings.Contains(err.Error(), "防掉盘") {
		t.Fatalf("expected Remove ancestor dir blocked, got %v", err)
	}
	if err := drv.Rename(ctx, "/guard", "guard2"); err == nil || !strings.Contains(err.Error(), "防掉盘") {
		t.Fatalf("expected Rename ancestor dir blocked, got %v", err)
	}
	if err := drv.Move(ctx, "/guard", "/other"); err == nil || !strings.Contains(err.Error(), "防掉盘") {
		t.Fatalf("expected Move ancestor dir blocked, got %v", err)
	}
	if _, err := drv.WriteStream(ctx, "/guard/.mounted", 3, strings.NewReader("bad"), true); err == nil || !strings.Contains(err.Error(), "防掉盘") {
		t.Fatalf("expected WriteStream overwrite marker blocked, got %v", err)
	}
	data, err := os.ReadFile(markerFile)
	if err != nil || string(data) != "ok" {
		t.Fatalf("marker file was modified: data=%q err=%v", string(data), err)
	}
}

func TestRound12FormatBytesLargeUnits(t *testing.T) {
	if got := FormatBytes(1 << 50); got != "1.0 PB" {
		t.Fatalf("1 PiB expected '1.0 PB', got %q", got)
	}
	if got := FormatBytes(1 << 60); got != "1.0 EB" {
		t.Fatalf("1 EiB expected '1.0 EB', got %q", got)
	}
}
