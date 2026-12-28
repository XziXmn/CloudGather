package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/bus"
	"github.com/XziXmn/CloudGather/v2/internal/engine"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWaveP2RenameExternalCollisionAndUndoStopRollback(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "wave_p2_rename.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	_, _ = db.SaveStorage(store.Storage{
		ID:         "st_loc",
		Name:       "本地",
		DriverType: "local",
		Config:     store.StorageConfig{RootPath: dir},
		Enabled:    true,
	})
	srv := NewServer(db, dir, nil)
	h := srv.Handler()

	// Create existing unselected file that conflicts with target rename name.
	_ = os.WriteFile(filepath.Join(dir, "a.mkv"), []byte("src"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "target.mkv"), []byte("existing"), 0o644)

	req := engine.RenameRequest{
		StorageID: "st_loc",
		DirPath:   "/",
		Mode:      "regex",
		RegexFind: "^a$",
		RegexRep:  "target",
		Files: []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			Path string `json:"path"`
		}{
			{ID: "f1", Name: "a.mkv", Path: "/a.mkv"},
		},
	}
	rawReq, _ := json.Marshal(req)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/api/v2/fs/rename-preview", bytes.NewReader(rawReq)))
	if rr.Code != http.StatusOK {
		t.Fatalf("rename-preview failed: %d %s", rr.Code, rr.Body.String())
	}
	var rows []engine.RenamePreviewRow
	if err := json.Unmarshal(rr.Body.Bytes(), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || !rows[0].Conflict {
		t.Fatalf("expected external file collision flagged Conflict=true, got %+v", rows)
	}

	// Applying the conflicting rename must skip a.mkv and preserve both files untouched.
	res, err := srv.applyBatchRename(context.Background(), "我", "human", req)
	if err != nil {
		t.Fatalf("applyBatchRename unexpected err: %v", err)
	}
	if res["applied"].(int) != 0 {
		t.Fatalf("expected 0 files applied due to conflict, got %v", res["applied"])
	}
	if _, err := os.Stat(filepath.Join(dir, "a.mkv")); err != nil {
		t.Fatal("a.mkv should remain untouched")
	}

	// Rollback stops on first failure and reverses already-undone steps.
	_ = os.WriteFile(filepath.Join(dir, "one_new.mkv"), []byte("1"), 0o644)
	// Intentionally omit two_new.mkv so step 1 (reversed from changes[1] -> changes[0]) succeeds,
	// or omit changes[0] so changes[1] succeeds first then changes[0] fails and gets rolled back.
	_ = os.WriteFile(filepath.Join(dir, "two_new.mkv"), []byte("2"), 0o644)
	aid, err := db.RecordAuditAndUndo("我", "human", "批量重命名", "test", "fs.rename_batch", map[string]any{
		"storageId": "st_loc",
		"changes": []map[string]string{
			{"dir": "/", "oldName": "missing_old.mkv", "newName": "missing_new.mkv"},
			{"dir": "/", "oldName": "two_old.mkv", "newName": "two_new.mkv"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.Bus.Call(context.Background(), bus.AdminPrincipal(), "audit.undo", json.RawMessage(`{"id":"`+aid+`"}`)); err == nil {
		t.Fatal("expected audit.undo to fail when one rename target is missing")
	}
	// two_new.mkv should have been rolled back from two_old.mkv to two_new.mkv.
	if _, err := os.Stat(filepath.Join(dir, "two_new.mkv")); err != nil {
		t.Fatalf("expected two_new.mkv restored after rollback abort, err=%v", err)
	}
}
