package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/bus"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestMCPAuditSanitize_WindowsDriveRootAndLinuxColonPath(t *testing.T) {
	srv, db, _ := newP5TestServer(t)
	h := srv.Handler()

	// Seed local asset, Linux colon-containing asset, and historical deleted cloud storage asset.
	assets := []store.MediaAsset{
		{MediaType: "tv", Title: "ReZero", LocalPath: "/media/Re:Zero/S01E01.mkv", State: "OK"},
		{MediaType: "movie", Title: "DeletedCloud", LocalPath: "st_deleted99:/movies/Ghost.mkv", State: "OK"},
	}
	if err := db.ReplaceMediaAssets(assets); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v2/library/assets?storageId=local", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("expected 200, got %d %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Re:Zero") {
		t.Fatalf("local view must preserve Linux colon path Re:Zero: %s", body)
	}
	if strings.Contains(body, "st_deleted99") {
		t.Fatalf("local view MUST exclude historical deleted cloud storage prefix: %s", body)
	}

	// Verify MCP non-human library.audit sanitization on Windows drive root via Bus invocation.
	raw, _ := json.Marshal(map[string]any{"storageId": "local-default", "dir": "/"})
	res, err := srv.Bus.Call(context.Background(), bus.Principal{Kind: "mcp", Name: "test-agent", Perms: []string{bus.PermRead, bus.PermRun}}, "library.audit", raw)
	if err != nil {
		t.Fatalf("library.audit call failed: %v", err)
	}
	outMap, ok := res.(map[string]any)
	if !ok {
		t.Fatalf("unexpected result type: %T", res)
	}
	sr, _ := outMap["scannedRoot"].(string)
	if sr == "C:" || sr == "c:" {
		t.Fatalf("MCP scannedRoot must NOT leak bare Windows drive letter %q", sr)
	}

	// Explicit boundary assertions for sanitizeMCPAuditPath.
	for _, tc := range []struct{ in, want string }{
		{`C:\`, "/"},
		{`C:/`, "/"},
		{`C:\media\foo`, "foo"},
		{`/data/a:/b`, "b"},
		{`st1:/movies/foo`, "st1:foo"},
	} {
		if got := sanitizeMCPAuditPath(tc.in); got != tc.want {
			t.Fatalf("sanitizeMCPAuditPath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
