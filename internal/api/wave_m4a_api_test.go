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

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWaveM4A_BootstrapWebhookTokenAndRapidDirExport(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	sys, _ := db.GetSystemSettings()
	realTok := sys.WebhookToken
	if realTok == "" {
		t.Fatal("expected non-empty initial webhookToken")
	}

	mediaDir := filepath.Join(dir, "media")
	subDir := filepath.Join(mediaDir, "ShowA")
	_ = os.MkdirAll(subDir, 0o755)
	_ = os.WriteFile(filepath.Join(subDir, "ep1.mkv"), []byte("video-ep1"), 0o644)
	_ = os.WriteFile(filepath.Join(subDir, "ep2.mkv"), []byte("video-ep2"), 0o644)
	_ = os.WriteFile(filepath.Join(mediaDir, "root_only.mkv"), []byte("root-video"), 0o644)

	st, err := db.SaveStorage(store.Storage{
		Name:       "LOCAL",
		DriverType: "local",
		Enabled:    true,
		Config:     store.StorageConfig{RootPath: mediaDir},
	})
	if err != nil {
		t.Fatal(err)
	}

	srv := NewServer(db, dir, nil)
	defer srv.SubEngine.Stop()
	h := srv.Handler()

	// 1. handleBootstrap exposes real webhookToken at top level while keeping settings.webhookToken redacted.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v2/bootstrap", nil))
	if rec.Code != 200 {
		t.Fatalf("bootstrap failed: %d %s", rec.Code, rec.Body.String())
	}
	var boot struct {
		WebhookToken string `json:"webhookToken"`
		Settings     struct {
			WebhookToken string `json:"webhookToken"`
		} `json:"settings"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &boot); err != nil {
		t.Fatal(err)
	}
	if boot.WebhookToken != realTok {
		t.Fatalf("expected top-level webhookToken=%q, got %q", realTok, boot.WebhookToken)
	}
	if boot.Settings.WebhookToken != "[REDACTED]" {
		t.Fatalf("expected settings.webhookToken redacted, got %q", boot.Settings.WebhookToken)
	}

	// 2. handleSettings PUT with [REDACTED] webhookToken must preserve real token and return redacted output.
	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPut, "/api/v2/settings", bytes.NewBufferString(`{"webhookToken":"[REDACTED]","maxRetries":5}`))
	h.ServeHTTP(rec2, req2)
	if rec2.Code != 200 {
		t.Fatalf("settings PUT failed: %d %s", rec2.Code, rec2.Body.String())
	}
	var putResp struct {
		WebhookToken string `json:"webhookToken"`
		MaxRetries   int    `json:"maxRetries"`
	}
	if err := json.Unmarshal(rec2.Body.Bytes(), &putResp); err != nil {
		t.Fatal(err)
	}
	if putResp.WebhookToken != "[REDACTED]" || putResp.MaxRetries != 5 {
		t.Fatalf("unexpected settings PUT response: %+v", putResp)
	}
	afterSys, _ := db.GetSystemSettings()
	if afterSys.WebhookToken != realTok {
		t.Fatalf("webhookToken was clobbered: got %q want %q", afterSys.WebhookToken, realTok)
	}

	// 3. execStorageRapidExport expands selected directory without pulling sibling root files.
	expRes, err := srv.execStorageRapidExport(context.Background(), rapidExportReq{
		StorageID: st.ID,
		DirPath:   "/",
		Paths:     []string{"/ShowA"},
		Recursive: true,
	})
	if err != nil {
		t.Fatalf("execStorageRapidExport failed: %v", err)
	}
	cnt, _ := expRes["count"].(int)
	if cnt != 2 {
		t.Fatalf("expected 2 exported files from selected directory /ShowA, got %#v", expRes)
	}
	lines, _ := expRes["lines"].(string)
	if strings.Contains(lines, "root_only.mkv") {
		t.Fatalf("directory rapid export leaked sibling root file: %s", lines)
	}
	if !strings.Contains(lines, "ep1.mkv") || !strings.Contains(lines, "ep2.mkv") {
		t.Fatalf("directory rapid export missed nested files: %s", lines)
	}
}
