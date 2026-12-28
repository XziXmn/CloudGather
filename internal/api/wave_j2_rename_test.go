package api

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/bus"
	"github.com/XziXmn/CloudGather/v2/internal/engine"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWaveJ2ApplyBatchRenameChainedAndSwapWithUndo(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	mediaDir := filepath.Join(dir, "media")
	if err := os.MkdirAll(mediaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_, err = db.SaveStorage(store.Storage{
		ID:         "local_rn",
		Name:       "local",
		DriverType: "local",
		Config:     store.StorageConfig{RootPath: mediaDir},
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(db, dir, nil)
	defer srv.SubEngine.Stop()

	// 1. Chained shift: E01.mkv -> E02.mkv, E02.mkv -> E03.mkv
	if err := os.WriteFile(filepath.Join(mediaDir, "E01.mkv"), []byte("content-1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mediaDir, "E02.mkv"), []byte("content-2"), 0o644); err != nil {
		t.Fatal(err)
	}
	chainRes, err := srv.applyBatchRename(context.Background(), "admin", "human", engine.RenameRequest{
		StorageID: "local_rn",
		DirPath:   "/",
		Mode:      "seq",
		SeqPrefix: "E",
		SeqStart:  2,
		SeqStep:   1,
		SeqPad:    2,
		Files: []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			Path string `json:"path"`
		}{
			{ID: "1", Name: "E01.mkv", Path: "/E01.mkv"},
			{ID: "2", Name: "E02.mkv", Path: "/E02.mkv"},
		},
	})
	if err != nil {
		t.Fatalf("chained rename failed: %v", err)
	}
	b2, _ := os.ReadFile(filepath.Join(mediaDir, "E02.mkv"))
	b3, _ := os.ReadFile(filepath.Join(mediaDir, "E03.mkv"))
	if string(b2) != "content-1" || string(b3) != "content-2" {
		t.Fatalf("chained contents mismatch: E02=%q E03=%q", string(b2), string(b3))
	}
	if aid, _ := chainRes["auditId"].(string); aid != "" {
		if err := srv.Bus.Undo(context.Background(), bus.AdminPrincipal(), aid); err != nil {
			t.Fatalf("undo chained rename failed: %v", err)
		}
		u1, _ := os.ReadFile(filepath.Join(mediaDir, "E01.mkv"))
		u2, _ := os.ReadFile(filepath.Join(mediaDir, "E02.mkv"))
		if string(u1) != "content-1" || string(u2) != "content-2" {
			t.Fatalf("undo chained contents mismatch: E01=%q E02=%q", string(u1), string(u2))
		}
	}

	// 2. Cycle swap: A_B.mkv -> B_A.mkv, B_A.mkv -> A_B.mkv via regex capture swap.
	swapDir := filepath.Join(mediaDir, "swap")
	_ = os.MkdirAll(swapDir, 0o755)
	_ = os.WriteFile(filepath.Join(swapDir, "A_B.mkv"), []byte("alpha"), 0o644)
	_ = os.WriteFile(filepath.Join(swapDir, "B_A.mkv"), []byte("beta"), 0o644)
	swapRes2, err := srv.applyBatchRename(context.Background(), "admin", "human", engine.RenameRequest{
		StorageID: "local_rn",
		DirPath:   "/swap",
		Mode:      "regex",
		RegexFind: `^([AB])_([AB])$`,
		RegexRep:  "${2}_${1}",
		Files: []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			Path string `json:"path"`
		}{
			{ID: "1", Name: "A_B.mkv", Path: "/swap/A_B.mkv"},
			{ID: "2", Name: "B_A.mkv", Path: "/swap/B_A.mkv"},
		},
	})
	if err != nil {
		t.Fatalf("cycle swap rename failed: %v", err)
	}
	ab, _ := os.ReadFile(filepath.Join(swapDir, "A_B.mkv"))
	ba, _ := os.ReadFile(filepath.Join(swapDir, "B_A.mkv"))
	if string(ab) != "beta" || string(ba) != "alpha" {
		t.Fatalf("swap contents mismatch: A_B=%q B_A=%q", string(ab), string(ba))
	}
	aid2, _ := swapRes2["auditId"].(string)
	if aid2 == "" {
		t.Fatal("expected auditId from swap rename")
	}
	if err := srv.Bus.Undo(context.Background(), bus.AdminPrincipal(), aid2); err != nil {
		t.Fatalf("undo cycle swap failed: %v", err)
	}
	abU, _ := os.ReadFile(filepath.Join(swapDir, "A_B.mkv"))
	baU, _ := os.ReadFile(filepath.Join(swapDir, "B_A.mkv"))
	if string(abU) != "alpha" || string(baU) != "beta" {
		t.Fatalf("undo swap contents mismatch: A_B=%q B_A=%q", string(abU), string(baU))
	}
}
