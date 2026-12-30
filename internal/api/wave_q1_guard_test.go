package api

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/engine"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWaveQ1ChainedCollisionsWebhookArrayGuardDefaultsAndRestoring503(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "wave_q1_api.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	_, _ = db.SaveStorage(store.Storage{ID: "st_loc", Name: "本地", DriverType: "local", Config: store.StorageConfig{RootPath: dir}, Enabled: true})
	srv := NewServer(db, dir, nil)
	h := srv.Handler()

	// 1. Chained external collision: A->B, B->C while unselected C exists -> both rows must be Conflict=true.
	for _, fn := range []string{"A.mkv", "B.mkv", "C.mkv"} {
		_ = os.WriteFile(filepath.Join(dir, fn), []byte("x"), 0o644)
	}
	rows := []engine.RenamePreviewRow{
		{ID: "1", Path: "/A.mkv", OldName: "A.mkv", NewName: "B.mkv"},
		{ID: "2", Path: "/B.mkv", OldName: "B.mkv", NewName: "C.mkv"},
	}
	srv.flagExternalRenameCollisions(context.Background(), "st_loc", nil, rows, nil)
	if !rows[0].Conflict || !rows[1].Conflict {
		t.Fatalf("expected both chained rows flagged Conflict=true, got %+v", rows)
	}

	// 2. ai_guard strictly blocks webhookUrls truncation/empty/null/object.
	prev := map[string]any{"webhookUrls": []any{"https://hook1.example/a", "https://hook2.example/b"}}
	for _, bad := range []map[string]any{
		{"webhookUrls": []any{"https://hook1.example/a"}},
		{"webhookUrls": []any{"", "https://hook2.example/b"}},
		{"webhookUrls": []any{nil, "https://hook2.example/b"}},
		{"webhookUrls": []any{map[string]any{}, "https://hook2.example/b"}},
	} {
		if err := validateSafePluginMapForAI(bad, prev); err == nil {
			t.Fatalf("expected ai_guard to reject %#v", bad)
		}
	}

	// 3. saveDefaultSubscribeConfigs merges by key for human too (single-type save does not wipe other types).
	if _, err := srv.saveDefaultSubscribeConfigs(map[string]store.DefaultSubscribeConfig{
		"tv":    {MinQuality: "1080p"},
		"anime": {MinQuality: "4k"},
	}, "我", "human"); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.saveDefaultSubscribeConfigs(map[string]store.DefaultSubscribeConfig{
		"tv": {MinQuality: "4k"},
	}, "我", "human"); err != nil {
		t.Fatal(err)
	}
	defs, _ := db.GetDefaultSubscribeConfigs()
	if defs["tv"].MinQuality != "4k" || defs["anime"].MinQuality != "4k" {
		t.Fatalf("expected anime preserved after human tv update, got %+v", defs)
	}

	// 4. restoring=true blocks write endpoints with 503.
	srv.restoring.Store(true)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/api/v2/pipelines", bytes.NewBufferString(`{}`)))
	srv.restoring.Store(false)
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 while restoring, got %d %s", rr.Code, rr.Body.String())
	}
}
