package mcp

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/bus"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWaveM1BLibraryAuditResourceRedactsStrmTarget(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if err := db.ReplaceMediaAssets([]store.MediaAsset{
		{
			ID:         "ma_m1b",
			MediaType:  "movie",
			Title:      "Secret",
			LocalPath:  filepath.Join(dir, "secret.strm"),
			StrmTarget: "https://user:pass123@cdn.example/video.mkv?token=topsecret999",
			State:      "OK",
		},
	}); err != nil {
		t.Fatal(err)
	}

	srv := NewServer(bus.NewRegistry(db), db)
	data, err := srv.readResource("cirro://library/audit")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(data)
	s := string(raw)
	if strings.Contains(s, "pass123") || strings.Contains(s, "topsecret999") {
		t.Fatalf("cirro://library/audit leaked strmTarget credentials: %s", s)
	}
}
