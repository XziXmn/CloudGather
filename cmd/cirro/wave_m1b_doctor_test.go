package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWaveM1BDoctorUnwritableDataDirReturnsGracefully(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "not_a_dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	rep, err := buildDoctorReport(blocker)
	if err != nil {
		t.Fatalf("expected graceful non-error report for unwritable path, got err=%v", err)
	}
	if ok, _ := rep["ok"].(bool); ok {
		t.Fatalf("expected ok=false for unwritable path, got %+v", rep)
	}
	if writable, _ := rep["dataWritable"].(bool); writable {
		t.Fatalf("expected dataWritable=false, got %+v", rep)
	}
	if qc, _ := rep["sqliteQuickCheck"].(string); qc != "skipped" {
		t.Fatalf("expected sqliteQuickCheck=skipped, got %q", qc)
	}
}
