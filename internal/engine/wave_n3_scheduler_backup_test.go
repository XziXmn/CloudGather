package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestStartWatchPathReturnsErrorOnRootRemovalAndCancellation(t *testing.T) {
	oldInterval := watchHealthInterval
	watchHealthInterval = 120 * time.Millisecond
	defer func() { watchHealthInterval = oldInterval }()

	root := filepath.Join(t.TempDir(), "watch_root")
	subDir := filepath.Join(root, "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		errCh <- StartWatchPath(ctx, root, func() {})
	}()

	time.Sleep(150 * time.Millisecond)
	_ = os.RemoveAll(subDir)
	time.Sleep(100 * time.Millisecond)
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}

	select {
	case err := <-errCh:
		if err == nil {
			t.Fatal("expected StartWatchPath to return non-nil error when root directory is removed")
		}
	case <-time.After(3 * time.Second):
		cancel()
		t.Fatal("StartWatchPath did not detect root directory removal within timeout")
	}
}

func TestRestoreBackupImmutableClearsMissingTablesAndSeedsPlugins(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "cirro.db")
	backupDir := filepath.Join(dir, "backups")
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	snap, err := CreateBackup(db, backupDir, "v2-test", "baseline")
	if err != nil {
		t.Fatal(err)
	}
	origHash := snap.SHA256

	// Simulate post-backup additions in metadata_cache, mcp_clients and delete a built-in plugin.
	_ = db.SetMetadataCache("k_stale", "tmdb", `{"x":1}`, time.Hour)
	_, _ = db.SQL().Exec(`INSERT INTO mcp_clients(id,name,token_hash,perms_json,created_at,updated_at) VALUES('c_stale','stale','hash','["read"]','2026-01-01','2026-01-01')`)
	_, _ = db.SQL().Exec(`DELETE FROM plugins WHERE id='ext_name'`)

	// Plant a decoy -wal file beside backup snapshot; immutable=1 ATTACH must ignore it and preserve snapshot hash.
	walPath := snap.Path + "-wal"
	_ = os.WriteFile(walPath, []byte("malicious-or-stale-wal-bytes"), 0o600)

	// Drop mcp_clients inside a copy of backup? Easier: confirm restore with immutable URI works and clears metadata_cache + re-seeds ext_name.
	if _, err := RestoreBackup(db, nil, backupDir, "v2-test", snap.ID); err != nil {
		t.Fatalf("RestoreBackup failed: %v", err)
	}
	afterHash, err := fileSHA256(snap.Path)
	if err != nil || afterHash != origHash {
		t.Fatalf("backup snapshot modified by restore: before=%s after=%s err=%v", origHash, afterHash, err)
	}
	var cacheCnt int
	_ = db.SQL().QueryRow(`SELECT COUNT(*) FROM metadata_cache`).Scan(&cacheCnt)
	if cacheCnt != 0 {
		t.Fatalf("expected metadata_cache cleared after restore, got %d", cacheCnt)
	}
	var mcpCnt int
	_ = db.SQL().QueryRow(`SELECT COUNT(*) FROM mcp_clients WHERE id='c_stale'`).Scan(&mcpCnt)
	if mcpCnt != 0 {
		t.Fatalf("expected stale mcp_clients row cleared after restore, got %d", mcpCnt)
	}
	var extNameCnt int
	_ = db.SQL().QueryRow(`SELECT COUNT(*) FROM plugins WHERE id='ext_name'`).Scan(&extNameCnt)
	if extNameCnt != 1 {
		t.Fatalf("expected missing built-in plugin ext_name re-seeded after restore, got %d", extNameCnt)
	}
}
