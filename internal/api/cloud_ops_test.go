package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/bus"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestCloudOpsBusAuthRapidExportAndImport(t *testing.T) {
	dir := t.TempDir()
	mediaDir := filepath.Join(dir, "media")
	if err := os.MkdirAll(mediaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mediaDir, "Sample.mkv"), []byte("hello-rapid-world-123456"), 0o644); err != nil {
		t.Fatal(err)
	}

	db, err := store.Open(filepath.Join(dir, "cloudops.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	_, err = db.SaveStorage(store.Storage{
		ID:         "local-media",
		Name:       "测试本地库",
		DriverType: "local",
		Enabled:    true,
		Config:     store.StorageConfig{RootPath: mediaDir},
	})
	if err != nil {
		t.Fatal(err)
	}

	srv := NewServer(db, dir, nil)
	h := srv.Handler()

	// 1. All 5 new Bus/MCP operations registered and PermRead enforced
	newOps := []string{
		"storage.offline_resolve",
		"storage.offline_delete",
		"storage.rapid_import",
		"storage.rapid_export",
		"storage.rapid_upload_local",
	}
	busSet := make(map[string]bool)
	for _, op := range srv.Bus.List() {
		busSet[op.ID] = true
	}
	for _, id := range newOps {
		if !busSet[id] {
			t.Fatalf("missing Bus op: %s", id)
		}
	}
	readAI := bus.Principal{ID: "ai_r", Name: "只读AI", Kind: "ai", Perms: []string{bus.PermRead}}
	for _, id := range []string{"storage.offline_delete", "storage.rapid_import", "storage.rapid_upload_local"} {
		if _, err := srv.Bus.Call(context.Background(), readAI, id, json.RawMessage(`{"storageId":"x"}`)); err == nil {
			t.Fatalf("PermRead AI unexpectedly allowed %s", id)
		}
	}

	// 2. Rapid export from local storage returns valid .cas JSON + text lines
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v2/storages/local-media/rapid/export", strings.NewReader(`{"dirPath":"/","recursive":true}`))
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("rapid export failed: %d %s", rec.Code, rec.Body.String())
	}
	var exp struct {
		Count   int    `json:"count"`
		CasJSON string `json:"casJson"`
		Lines   string `json:"lines"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &exp); err != nil {
		t.Fatal(err)
	}
	if exp.Count != 1 || !strings.Contains(exp.CasJSON, "Sample.mkv") || !strings.Contains(exp.Lines, "#") {
		t.Fatalf("unexpected rapid export output: %+v", exp)
	}

	// 3. Auth endpoints validate methods cleanly (no panic, no secret leak)
	for _, ep := range []string{
		"/api/v2/storages/auth/pan123/password",
		"/api/v2/storages/auth/guangya/sms/send",
		"/api/v2/storages/auth/guangya/sms/verify",
	} {
		rec = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodGet, ep, nil)
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("expected 405 on GET %s, got %d", ep, rec.Code)
		}
	}

	// 4. QR start returns real PNG data URL image
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v2/storages/auth/qr", bytes.NewBufferString(`{"driverType":"mock_qr","name":"测试"}`))
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "data:image/png;base64,") {
		t.Fatalf("expected qrImage PNG data URL, got %d %s", rec.Code, rec.Body.String())
	}
}
