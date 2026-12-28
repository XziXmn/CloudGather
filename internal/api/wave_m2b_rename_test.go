package api

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/bus"
	"github.com/XziXmn/CloudGather/v2/internal/engine"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWaveM2B_BatchRenameCycleSwapShortTempAndAccurateAppliedCount(t *testing.T) {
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
		ID:         "local_rn_m2b",
		Name:       "local",
		DriverType: "local",
		Config:     store.StorageConfig{RootPath: mediaDir},
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(db, dir, nil)
	defer srv.SubEngine.Stop()

	_ = os.WriteFile(filepath.Join(mediaDir, "A_B.mkv"), []byte("alpha"), 0o644)
	_ = os.WriteFile(filepath.Join(mediaDir, "B_A.mkv"), []byte("beta"), 0o644)

	res, err := srv.applyBatchRename(context.Background(), "admin", "human", engine.RenameRequest{
		StorageID: "local_rn_m2b",
		DirPath:   "/",
		Mode:      "regex",
		RegexFind: `^([AB])_([AB])$`,
		RegexRep:  "${2}_${1}",
		Files: []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			Path string `json:"path"`
		}{
			{ID: "1", Name: "A_B.mkv", Path: "/A_B.mkv"},
			{ID: "2", Name: "B_A.mkv", Path: "/B_A.mkv"},
		},
	})
	if err != nil {
		t.Fatalf("cycle swap rename failed: %v", err)
	}
	if got, _ := res["applied"].(int); got != 2 {
		t.Fatalf("expected applied=2 actual files (excluding temp swap step), got %#v", res["applied"])
	}

	aid, _ := res["auditId"].(string)
	if aid == "" {
		t.Fatal("expected auditId")
	}
	undoEntry, err := db.GetUndoByAuditID(aid)
	if err != nil {
		t.Fatalf("GetUndoByAuditID failed: %v", err)
	}
	var payload struct {
		Changes []struct {
			OldName string `json:"OldName"`
			NewName string `json:"NewName"`
		} `json:"changes"`
	}
	if err := json.Unmarshal([]byte(undoEntry.PayloadJSON), &payload); err != nil {
		t.Fatalf("unmarshal undo payload failed: %v", err)
	}
	foundShortTmp := false
	for _, ch := range payload.Changes {
		if strings.HasPrefix(ch.NewName, ".cirro_swap_") {
			foundShortTmp = true
			if len(ch.NewName) != 22 {
				t.Fatalf("expected fixed 22-byte temp swap name, got %d (%q)", len(ch.NewName), ch.NewName)
			}
		}
	}
	if !foundShortTmp {
		t.Fatalf("expected .cirro_swap_ step in undo payload: %+v", payload.Changes)
	}

	ab, _ := os.ReadFile(filepath.Join(mediaDir, "A_B.mkv"))
	ba, _ := os.ReadFile(filepath.Join(mediaDir, "B_A.mkv"))
	if string(ab) != "beta" || string(ba) != "alpha" {
		t.Fatalf("swap contents mismatch: A_B=%q B_A=%q", string(ab), string(ba))
	}
	if err := srv.Bus.Undo(context.Background(), bus.AdminPrincipal(), aid); err != nil {
		t.Fatalf("undo cycle swap failed: %v", err)
	}
	abU, _ := os.ReadFile(filepath.Join(mediaDir, "A_B.mkv"))
	baU, _ := os.ReadFile(filepath.Join(mediaDir, "B_A.mkv"))
	if string(abU) != "alpha" || string(baU) != "beta" {
		t.Fatalf("undo swap contents mismatch: A_B=%q B_A=%q", string(abU), string(baU))
	}
}
