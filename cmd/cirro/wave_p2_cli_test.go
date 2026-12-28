package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWaveP2HealthcheckRejectsInvalidAndMigrateDryRunNoDB(t *testing.T) {
	for _, bad := range []string{"invalid-addr-no-port", ":abc", "ftp://127.0.0.1:8086", "127.0.0.1:99999"} {
		if err := runHealthcheck(bad); err == nil {
			t.Fatalf("expected runHealthcheck(%q) to return error without falling back to 8086", bad)
		}
	}

	// Dry-run on non-existent data dir must NOT create cirro.db.
	dir := t.TempDir()
	v1Dir := filepath.Join(dir, "v1")
	dataDir := filepath.Join(dir, "empty-data")
	_ = os.MkdirAll(v1Dir, 0o755)
	_ = os.WriteFile(filepath.Join(v1Dir, "tasks.json"), []byte(`{"tasks":[]}`), 0o644)

	runMigrate([]string{"--from", v1Dir, "--data", dataDir, "--dry-run"})
	if _, err := os.Stat(filepath.Join(dataDir, "cirro.db")); !os.IsNotExist(err) {
		t.Fatalf("expected dry-run migrate NOT to create cirro.db, stat err=%v", err)
	}
}
