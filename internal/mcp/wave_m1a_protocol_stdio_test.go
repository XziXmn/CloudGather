package mcp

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
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWaveM1AMCPProtocolComplianceAndStdioAIGuard(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	reg := bus.NewRegistry(db)
	reg.Register(bus.Operation{
		ID: "admin.secret_op", Domain: "admin", Summary: "human only", Perm: bus.PermConfig, HumanOnly: true,
		Handler: func(context.Context, bus.Principal, json.RawMessage) (any, error) {
			return map[string]bool{"ok": true}, nil
		},
	})
	srv := NewServer(reg, db)
	ai := bus.Principal{ID: "ai", Name: "AI", Kind: "ai", Perms: []string{bus.PermRead, bus.PermConfig}}

	// 1. ping returns {}
	pingResp := srv.HandleRPC(context.Background(), ai, []byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	if !strings.Contains(string(pingResp), `"result":{}`) {
		t.Fatalf("expected ping result {}, got %s", pingResp)
	}

	// 2. 64-bit integer id preserved verbatim; object id rejected with -32600.
	bigResp := srv.HandleRPC(context.Background(), ai, []byte(`{"jsonrpc":"2.0","id":9007199254740993,"method":"ping"}`))
	if !strings.Contains(string(bigResp), `"id":9007199254740993`) {
		t.Fatalf("expected 64-bit id preserved verbatim, got %s", bigResp)
	}
	badIDResp := srv.HandleRPC(context.Background(), ai, []byte(`{"jsonrpc":"2.0","id":{"bad":1},"method":"ping"}`))
	if !strings.Contains(string(badIDResp), `-32600`) {
		t.Fatalf("expected -32600 for invalid object id, got %s", badIDResp)
	}

	// 3. Batch support: mixed, empty, notifications-only.
	batchResp := srv.HandleRPC(context.Background(), ai, []byte(`[
		{"jsonrpc":"2.0","id":1,"method":"ping"},
		{"jsonrpc":"2.0","method":"notifications/initialized"},
		{"jsonrpc":"2.0","id":2,"method":"tools/list"}
	]`))
	var batchArr []json.RawMessage
	if err := json.Unmarshal(batchResp, &batchArr); err != nil || len(batchArr) != 2 {
		t.Fatalf("expected 2-item batch response, got %s (err=%v)", batchResp, err)
	}
	emptyBatch := srv.HandleRPC(context.Background(), ai, []byte(`[]`))
	if !strings.Contains(string(emptyBatch), `-32600`) {
		t.Fatalf("expected -32600 for empty batch, got %s", emptyBatch)
	}
	notifOnly := srv.HandleRPC(context.Background(), ai, []byte(`[{"jsonrpc":"2.0","method":"notifications/initialized"}]`))
	if len(notifOnly) != 0 {
		t.Fatalf("expected nil response for notifications-only batch, got %s", notifOnly)
	}

	// 4. prompts/get unknown prompt returns -32602.
	pResp := srv.HandleRPC(context.Background(), ai, []byte(`{"jsonrpc":"2.0","id":3,"method":"prompts/get","params":{"name":"nope"}}`))
	if !strings.Contains(string(pResp), `-32602`) {
		t.Fatalf("expected -32602 for unknown prompt, got %s", pResp)
	}

	// 5. ServeHTTP: 405 sets Allow: POST; HTTPS proxy rejects http:// Origin and allows https:// Origin.
	t.Setenv("CIRRO_TRUSTED_PROXIES", "127.0.0.1")
	t.Setenv("CIRRO_CORS_ORIGINS", "")
	sys, _ := db.GetSystemSettings()
	sys.McpEnabled = true
	_ = db.SaveSystemSettings(sys)
	_, rawTok, err := db.CreateMcpClient("Test", []string{bus.PermRead})
	if err != nil {
		t.Fatal(err)
	}

	rGet := httptest.NewRequest(http.MethodGet, "/mcp", nil)
	wGet := httptest.NewRecorder()
	srv.ServeHTTP(wGet, rGet)
	if wGet.Code != http.StatusMethodNotAllowed || wGet.Header().Get("Allow") != "POST" {
		t.Fatalf("expected 405 with Allow: POST, got %d Allow=%q", wGet.Code, wGet.Header().Get("Allow"))
	}

	rHTTPOrig := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	rHTTPOrig.Host = "cirro.example.com"
	rHTTPOrig.RemoteAddr = "127.0.0.1:4444"
	rHTTPOrig.Header.Set("Origin", "http://cirro.example.com")
	rHTTPOrig.Header.Set("X-Forwarded-Proto", "https")
	rHTTPOrig.Header.Set("Authorization", "Bearer "+rawTok)
	wHTTPOrig := httptest.NewRecorder()
	srv.ServeHTTP(wHTTPOrig, rHTTPOrig)
	if wHTTPOrig.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for http origin on trusted https proxy /mcp, got %d", wHTTPOrig.Code)
	}

	rHTTPSOrig := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	rHTTPSOrig.Host = "cirro.example.com"
	rHTTPSOrig.RemoteAddr = "127.0.0.1:4444"
	rHTTPSOrig.Header.Set("Origin", "https://cirro.example.com")
	rHTTPSOrig.Header.Set("X-Forwarded-Proto", "https")
	rHTTPSOrig.Header.Set("Authorization", "Bearer "+rawTok)
	wHTTPSOrig := httptest.NewRecorder()
	srv.ServeHTTP(wHTTPSOrig, rHTTPSOrig)
	if wHTTPSOrig.Code != http.StatusOK {
		t.Fatalf("expected 200 for https origin on trusted https proxy /mcp, got %d (%s)", wHTTPSOrig.Code, wHTTPSOrig.Body.String())
	}

	// 6. ServeStdio defaults to AI principal (hides & blocks HumanOnly ops); ServeStdioWithPrincipal(AdminPrincipal) allows.
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"admin_secret_op","arguments":{}}}`,
	}, "\n") + "\n"
	var outAI bytes.Buffer
	if err := srv.ServeStdio(context.Background(), strings.NewReader(input), &outAI); err != nil {
		t.Fatalf("ServeStdio failed: %v", err)
	}
	if strings.Contains(outAI.String(), `"name":"admin_secret_op"`) {
		t.Fatalf("default stdio MUST hide HumanOnly tool in tools/list: %s", outAI.String())
	}
	if !strings.Contains(outAI.String(), `"isError":true`) {
		t.Fatalf("default stdio MUST block HumanOnly tool call: %s", outAI.String())
	}
	var outHuman bytes.Buffer
	if err := srv.ServeStdioWithPrincipal(context.Background(), bus.AdminPrincipal(), strings.NewReader(input), &outHuman); err != nil {
		t.Fatalf("ServeStdioWithPrincipal failed: %v", err)
	}
	if !strings.Contains(outHuman.String(), `"name":"admin_secret_op"`) || strings.Contains(outHuman.String(), `"isError":true`) {
		t.Fatalf("admin stdio principal should see and run HumanOnly tool: %s", outHuman.String())
	}
}
