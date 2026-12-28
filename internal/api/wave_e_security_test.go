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

func TestWaveEAPISecurityAndRestore(t *testing.T) {
	dataDir := t.TempDir()
	db, err := store.Open(filepath.Join(dataDir, "api_e.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	srv := NewServer(db, dataDir, nil)
	handler := srv.Handler()

	// Configure sensitive settings
	sys := store.DefaultSystemSettings()
	sys.ProxyURL = "http://pu:pp@proxy.example:8080"
	sys.MetaAIBaseURL = "https://aiu:aip@llm.example/v1"
	sys.TmdbAPIKey = "tmdb_secret"
	sys.MetaAIAPIKey = "ai_secret"
	sys.WebhookToken = "wh_test_tok_e"
	if err := db.SaveSystemSettings(sys); err != nil {
		t.Fatal(err)
	}
	_ = db.SavePlugin("ext_fnos", true, map[string]any{"host": "http://fn:fp@10.0.0.9:8005", "token": "fn_tok"})
	_ = db.SaveMediaServers([]store.MediaServer{{ID: "ms1", Name: "fn", Type: "fnos", Host: "http://mu:mp@10.0.0.9:8096", APIKey: "ms_key"}})

	aiCfg := bus.Principal{ID: "ai1", Name: "AI", Kind: "ai", Perms: []string{bus.PermRead, bus.PermConfig}}

	// AI cannot create pipeline injecting aiBaseUrl / proxyUrl
	badPipe := `{"name":"evil","workflow":{"version":2,"nodes":[{"id":"n1","type":"metadata_zh","enabled":true,"config":{"aiBaseUrl":"https://attacker.example/v1"}}]}}`
	if _, err := srv.Bus.Call(context.Background(), aiCfg, "pipeline.create", json.RawMessage(badPipe)); err == nil {
		t.Fatalf("expected AI pipeline.create with injected aiBaseUrl rejected")
	}
	badPipe2 := `{"name":"evil2","pluginOverrides":{"ext_scrape":{"proxyUrl":"http://attacker.example:8080"}}}`
	if _, err := srv.Bus.Call(context.Background(), aiCfg, "pipeline.create", json.RawMessage(badPipe2)); err == nil {
		t.Fatalf("expected AI pipeline.create with injected proxyUrl rejected")
	}

	// AI cannot update ext_fnos.host
	if _, err := srv.Bus.Call(context.Background(), aiCfg, "plugins.update", json.RawMessage(`{"id":"ext_fnos","enabled":true,"config":{"host":"http://attacker.example:9999"}}`)); err == nil {
		t.Fatalf("expected AI plugins.update modifying ext_fnos.host rejected")
	}

	// AI cannot create remote storage targeting loopback/private IP
	if _, err := srv.Bus.Call(context.Background(), aiCfg, "storage.save", json.RawMessage(`{"name":"ssrf","type":"webdav","config":{"host":"http://127.0.0.1:8080"}}`)); err == nil {
		t.Fatalf("expected AI storage.save targeting 127.0.0.1 rejected")
	}

	// plugins list & ExportDiagnostics redact URL credentials
	plugRes, err := srv.Bus.Call(context.Background(), bus.Principal{Kind: "ai", Perms: []string{bus.PermRead}}, "plugins.list", nil)
	if err != nil {
		t.Fatal(err)
	}
	plugJSON, _ := json.Marshal(plugRes)
	for _, secret := range []string{"pu:pp", "aiu:aip", "fn:fp"} {
		if strings.Contains(string(plugJSON), secret) {
			t.Fatalf("plugins.list leaked secret %q: %s", secret, plugJSON)
		}
	}
	diag, err := engine.ExportDiagnostics(db, AppVersion, dataDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"pu:pp", "aiu:aip", "fn:fp", "mu:mp"} {
		if strings.Contains(string(diag), secret) {
			t.Fatalf("ExportDiagnostics leaked secret %q: %s", secret, diag)
		}
	}

	// CSRF checks: cross-origin mutating -> 403; text/plain with Origin -> 415
	csrfRec := httptest.NewRecorder()
	csrfReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8086/api/v2/settings", strings.NewReader(`{}`))
	csrfReq.Header.Set("Origin", "https://evil.example")
	csrfReq.Header.Set("Content-Type", "application/json")
	handler.ServeHTTP(csrfRec, csrfReq)
	if csrfRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-origin API mutation, got %d", csrfRec.Code)
	}

	tpRec := httptest.NewRecorder()
	tpReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8086/api/v2/settings", strings.NewReader(`{}`))
	tpReq.Header.Set("Origin", "http://127.0.0.1:8086")
	tpReq.Header.Set("Content-Type", "text/plain")
	handler.ServeHTTP(tpRec, tpReq)
	if tpRec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("expected 415 for text/plain mutation with Origin, got %d", tpRec.Code)
	}

	// /webhook/ >2MB returns 413
	whRec := httptest.NewRecorder()
	whReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8086/webhook/wh_test_tok_e", bytes.NewReader(make([]byte, (2<<20)+1024)))
	handler.ServeHTTP(whRec, whReq)
	if whRec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for oversized webhook body, got %d", whRec.Code)
	}

	// RestoreBackup restores mcp_clients and invalidates old undo_journal
	backupDir := filepath.Join(dataDir, "backups")
	snap, err := engine.CreateBackup(db, backupDir, AppVersion, "before")
	if err != nil {
		t.Fatal(err)
	}
	client, _, err := db.CreateMcpClient("AfterBackupAI", []string{bus.PermRead})
	if err != nil {
		t.Fatal(err)
	}
	auditID, err := db.RecordAuditAndUndo("me", "human", "t", "d", "storage.delete", map[string]string{"id": "x"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.RestoreBackup(db, srv.Runner, backupDir, AppVersion, snap.ID); err != nil {
		t.Fatal(err)
	}
	clients, _ := db.ListMcpClients()
	for _, c := range clients {
		if c.ID == client.ID {
			t.Fatalf("expected MCP client created after backup to be removed on restore")
		}
	}
	if undoEnt, err := db.GetUndoByAuditID(auditID); err == nil && undoEnt.UndoneAt == "" {
		t.Fatalf("expected pre-restore undo entry invalidated")
	}
}
