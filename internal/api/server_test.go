package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestAPISecurityAndEndToEndFlows(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "api.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	srv := NewServer(db, dir, nil)
	h := srv.Handler()

	// 1. CORS must NOT return wildcard * for arbitrary external origin on /api/v2/*
	req := httptest.NewRequest(http.MethodGet, "/api/v2/health", nil)
	req.Header.Set("Origin", "https://evil.example.com")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("unexpected CORS allow for evil origin: %q", got)
	}

	// 2. Webhook rejects GET and wrong token, hides token from logs on valid POST
	sys, _ := db.GetSystemSettings()
	req = httptest.NewRequest(http.MethodGet, "/webhook/"+sys.WebhookToken, nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("webhook GET must return 405, got %d", rec.Code)
	}
	req = httptest.NewRequest(http.MethodPost, "/webhook/"+sys.WebhookToken+"/cd2", strings.NewReader(`{}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("webhook POST failed: %d", rec.Code)
	}
	logs, _ := db.ListLogs(20)
	for _, l := range logs {
		if strings.Contains(l.Msg, sys.WebhookToken) {
			t.Fatalf("webhook token leaked in log: %s", l.Msg)
		}
	}

	// 3. Library audit rejects path traversal outside local storage root
	req = httptest.NewRequest(http.MethodGet, "/api/v2/library/audit?dir=../../etc", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on library audit traversal, got %d", rec.Code)
	}

	// 4. Settings partial PATCH must preserve existing webhookToken
	req = httptest.NewRequest(http.MethodPut, "/api/v2/settings", bytes.NewBufferString(`{"mcpEnabled":false}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("settings update failed: %d %s", rec.Code, rec.Body.String())
	}
	afterSys, _ := db.GetSystemSettings()
	if afterSys.WebhookToken != sys.WebhookToken || afterSys.McpEnabled != false {
		t.Fatalf("partial settings update clobbered token or failed: %+v", afterSys)
	}

	// 5. Pipeline create -> delete -> undo restores pipeline
	body := `{"name":"测试四步任务","steps":["backup","strm","metadata","refresh"],"enabled":true,"srcStorage":"local-default","srcPath":"/","dstStorage":"local-default","dstPath":"/out"}`
	req = httptest.NewRequest(http.MethodPost, "/api/v2/pipelines", strings.NewReader(body))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var saved store.Pipeline
	_ = json.Unmarshal(rec.Body.Bytes(), &saved)
	if saved.ID == "" {
		t.Fatalf("create pipeline failed: %s", rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodDelete, "/api/v2/pipelines/"+saved.ID, nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var delRes map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &delRes)
	auditID, _ := delRes["auditId"].(string)
	if auditID == "" {
		t.Fatalf("expected auditId on delete: %+v", delRes)
	}
	req = httptest.NewRequest(http.MethodPost, "/api/v2/audit/undo", strings.NewReader(`{"id":"`+auditID+`"}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("undo failed: %d %s", rec.Code, rec.Body.String())
	}
	if _, err := db.GetPipeline(saved.ID); err != nil {
		t.Fatalf("expected pipeline restored after undo: %v", err)
	}
}
