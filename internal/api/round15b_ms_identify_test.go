package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/bus"
	"github.com/XziXmn/CloudGather/v2/internal/engine"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestRound15B_MediaServerUpsertPreservesRedactedHost(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "ms.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	srv := NewServer(db, t.TempDir(), nil)
	origHost := "http://admin:s3cr3t@192.168.31.50:8096"
	if err := db.SaveMediaServers([]store.MediaServer{{
		ID:     "ms_cred_1",
		Name:   "DemoEmby",
		Type:   "emby",
		Host:   origHost,
		APIKey: "ak_1",
	}}); err != nil {
		t.Fatal(err)
	}

	body, _ := json.Marshal(map[string]any{
		"id":     "ms_cred_1",
		"name":   "DemoEmbyRenamed",
		"type":   "emby",
		"host":   "http://<redacted>@192.168.31.50:8096",
		"apiKey": "ak_1",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v2/media-servers/upsert", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 preserving redacted host, got %d: %s", rec.Code, rec.Body.String())
	}
	list, err := db.ListMediaServers()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Host != origHost || list[0].Name != "DemoEmbyRenamed" {
		t.Fatalf("unexpected persisted media server: %+v", list)
	}
	if strings.Contains(rec.Body.String(), "s3cr3t") {
		t.Fatalf("response leaked credentials: %s", rec.Body.String())
	}
}

func TestRound15B_FSIdentifyDetailExactIDs(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "id.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	srv := NewServer(db, t.TempDir(), nil)
	raw := json.RawMessage(`{"tmdbId":0,"bangumiId":0,"mediaType":"tv","title":""}`)
	res, err := srv.Bus.Call(context.Background(), bus.Principal{Name: "t", Kind: "test", Perms: []string{bus.PermRead}}, "fs.identify_detail", raw)
	if err != nil {
		t.Fatalf("empty identify_detail failed: %v", err)
	}
	mir, ok := res.(engine.MediaIdentifyResult)
	if !ok {
		t.Fatalf("expected MediaIdentifyResult, got %T", res)
	}
	if mir.MediaType != "tv" {
		t.Fatalf("unexpected MediaIdentifyResult: %+v", mir)
	}
}
