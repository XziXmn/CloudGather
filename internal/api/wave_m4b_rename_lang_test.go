package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/engine"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWaveM4B_RenamePreviewAcceptsExplicitLang(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	srv := NewServer(db, dir, nil)
	defer srv.SubEngine.Stop()
	h := srv.Handler()

	reqBody := engine.RenameRequest{
		StorageID: "local-default",
		DirPath:   "/shows",
		Mode:      "template",
		Template:  "{title} - {se}",
		Lang:      "en-US",
		Files: []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			Path string `json:"path"`
		}{
			{ID: "f1", Name: "Show.S01E01.mkv", Path: "/shows/Show.S01E01.mkv"},
		},
	}
	raw, _ := json.Marshal(reqBody)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v2/fs/rename-preview", bytes.NewReader(raw)))
	if rec.Code != 200 {
		t.Fatalf("rename preview failed: %d %s", rec.Code, rec.Body.String())
	}
	var rows []engine.RenamePreviewRow
	if err := json.Unmarshal(rec.Body.Bytes(), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].NewName != "Show - S01E01.mkv" {
		t.Fatalf("unexpected preview rows: %+v", rows)
	}
}
