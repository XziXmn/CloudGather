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

func TestWaveM2A_LocalDriverWriteStreamPermAndSync(t *testing.T) {
	dir := t.TempDir()
	marker := ".cirro_mount_ok"
	if err := os.WriteFile(filepath.Join(dir, marker), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	drv := NewLocalDriver(dir, true, marker)

	// 1. Create new file -> no leftover .tmp, perm 0644 on Unix
	ent, err := drv.WriteStream(context.Background(), "/movies/demo.strm", 12, bytes.NewBufferString("http://a/b\n"), true)
	if err != nil {
		t.Fatalf("WriteStream create failed: %v", err)
	}
	if ent.Name != "demo.strm" {
		t.Fatalf("unexpected entry name: %+v", ent)
	}
	movieDir := filepath.Join(dir, "movies")
	entries, err := os.ReadDir(movieDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, de := range entries {
		if strings.HasSuffix(de.Name(), ".tmp") {
			t.Fatalf("leftover temp file found: %s", de.Name())
		}
	}
	fullPath := filepath.Join(movieDir, "demo.strm")
	if runtime.GOOS != "windows" {
		info, err := os.Stat(fullPath)
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o644 {
			t.Fatalf("expected new file perm 0644, got %o", perm)
		}
		// Overwrite should preserve existing custom perm
		if err := os.Chmod(fullPath, 0o640); err != nil {
			t.Fatal(err)
		}
		if _, err := drv.WriteStream(context.Background(), "/movies/demo.strm", 12, bytes.NewBufferString("http://c/d\n"), true); err != nil {
			t.Fatalf("WriteStream overwrite failed: %v", err)
		}
		info2, err := os.Stat(fullPath)
		if err != nil {
			t.Fatal(err)
		}
		if perm := info2.Mode().Perm(); perm != 0o640 {
			t.Fatalf("expected overwritten file to preserve perm 0640, got %o", perm)
		}
	}

	// 2. Refuse writing to root directory or mount marker
	if _, err := drv.WriteStream(context.Background(), "/", 4, bytes.NewBufferString("nope"), true); err == nil {
		t.Fatal("expected error when writing to storage root")
	}
	if _, err := drv.WriteStream(context.Background(), "/"+marker, 4, bytes.NewBufferString("nope"), true); err == nil {
		t.Fatal("expected error when overwriting mount marker")
	}
}
