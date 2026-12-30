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
	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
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

type gcidMockDriver struct {
	storage.Driver
	items []storage.Entry
}

func (m gcidMockDriver) List(_ context.Context, _ string) ([]storage.Entry, error) {
	return m.items, nil
}
func (m gcidMockDriver) Close() error { return nil }

func TestRapidExportGCID40Routing(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "gcid.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	gcidLower := "0123456789abcdef0123456789abcdef01234567"
	md5Upper := "ABCDEF0123456789ABCDEF0123456789"
	_, err = db.SaveStorage(store.Storage{
		ID:         "mock-gy",
		Name:       "光鸭测试",
		DriverType: "mock_gcid_export",
		Enabled:    true,
	})
	if err != nil {
		t.Fatal(err)
	}
	storage.RegisterDriverFactory("mock_gcid_export", 999, storage.DriverDescriptor{ID: "mock_gcid_export"}, func(_ storage.DriverConfig) (storage.Driver, error) {
		return gcidMockDriver{items: []storage.Entry{
			{Name: "gcid_only.mkv", Path: "/gcid_only.mkv", SizeByte: 4096, Hash: gcidLower},
			{Name: "md5_only.mkv", Path: "/md5_only.mkv", SizeByte: 2048, Hash: md5Upper},
		}}, nil
	}, nil)

	srv := NewServer(db, dir, nil)
	res, err := srv.execStorageRapidExport(context.Background(), rapidExportReq{StorageID: "mock-gy", DirPath: "/"})
	if err != nil {
		t.Fatal(err)
	}
	entries := res["entries"].([]storage.RapidFileEntry)
	if len(entries) != 2 {
		t.Fatalf("expected 2 entries, got %d", len(entries))
	}
	if entries[0].MD5 != "" || entries[0].GCID != strings.ToUpper(gcidLower) {
		t.Fatalf("40-hex hash routed wrong: %+v", entries[0])
	}
	if entries[1].GCID != "" || entries[1].MD5 != strings.ToLower(md5Upper) {
		t.Fatalf("32-hex hash routed wrong: %+v", entries[1])
	}
	lines := res["lines"].(string)
	wantLine := strings.ToUpper(gcidLower) + "#4096#gcid_only.mkv"
	if !strings.Contains(lines, wantLine) {
		t.Fatalf("expected gcid line %q in %q", wantLine, lines)
	}
	parsed, err := storage.ParseRapidManifest(lines)
	if err != nil || len(parsed) != 2 {
		t.Fatalf("ParseRapidManifest failed: len=%d err=%v", len(parsed), err)
	}
	if parsed[0].GCID != strings.ToUpper(gcidLower) || parsed[0].MD5 != "" {
		t.Fatalf("ParseRapidManifest lost GCID: %+v", parsed[0])
	}
}
