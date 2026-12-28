package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/bus"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWaveEMCPProtocolAndOrigin(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "mcp_e.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	reg := bus.NewRegistry(db)
	reg.Register(bus.Operation{
		ID:        "backup.restore",
		Summary:   "restore",
		Perm:      bus.PermConfig,
		HumanOnly: true,
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			return map[string]bool{"ok": true}, nil
		},
	})
	reg.Register(bus.Operation{
		ID:      "audit.undo",
		Summary: "undo",
		Perm:    bus.PermRead,
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			return map[string]bool{"ok": true}, nil
		},
	})
	srv := NewServer(reg, db)
	_, rawKey, _ := db.CreateMcpClient("CfgAI", []string{bus.PermRead, bus.PermConfig})

	// Missing jsonrpc must return -32600
	if out := srv.HandleRPC(context.Background(), bus.AdminPrincipal(), []byte(`{"id":1,"method":"tools/list"}`)); !strings.Contains(string(out), "-32600") {
		t.Fatalf("expected -32600 for missing jsonrpc, got %s", out)
	}
	// Notification (absent id) even without notifications/ prefix must return nil
	if out := srv.HandleRPC(context.Background(), bus.AdminPrincipal(), []byte(`{"jsonrpc":"2.0","method":"$/cancelRequest"}`)); out != nil {
		t.Fatalf("expected nil response for notification without id, got %s", out)
	}
	// Explicit "id": null must return a response
	if out := srv.HandleRPC(context.Background(), bus.AdminPrincipal(), []byte(`{"jsonrpc":"2.0","id":null,"method":"initialize"}`)); len(out) == 0 || !strings.Contains(string(out), `"id":null`) {
		t.Fatalf("expected response for explicit id:null, got %s", out)
	}
	// Unknown tool -> -32602, unknown resource -> -32002
	if out := srv.HandleRPC(context.Background(), bus.AdminPrincipal(), []byte(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"no_such_tool"}}`)); !strings.Contains(string(out), "-32602") {
		t.Fatalf("expected -32602 for unknown tool, got %s", out)
	}
	if out := srv.HandleRPC(context.Background(), bus.AdminPrincipal(), []byte(`{"jsonrpc":"2.0","id":3,"method":"resources/read","params":{"uri":"cirro://missing"}}`)); !strings.Contains(string(out), "-32002") {
		t.Fatalf("expected -32002 for unknown resource, got %s", out)
	}
	// HumanOnly filtered from AI tools/list, and audit_undo hidden from read-only AI
	aiOut := string(srv.HandleRPC(context.Background(), bus.Principal{Kind: "ai", Perms: []string{bus.PermRead, bus.PermConfig}}, []byte(`{"jsonrpc":"2.0","id":4,"method":"tools/list"}`)))
	if strings.Contains(aiOut, "backup_restore") {
		t.Fatalf("HumanOnly tool should be hidden from AI tools/list: %s", aiOut)
	}
	roOut := string(srv.HandleRPC(context.Background(), bus.Principal{Kind: "ai", Perms: []string{bus.PermRead}}, []byte(`{"jsonrpc":"2.0","id":5,"method":"tools/list"}`)))
	if strings.Contains(roOut, "audit_undo") {
		t.Fatalf("audit_undo should be hidden from read-only AI tools/list: %s", roOut)
	}

	// Cross-origin POST /mcp rejected with 403
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8086/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	req.Header.Set("Origin", "https://evil.example")
	req.Header.Set("Authorization", "Bearer "+rawKey)
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-origin /mcp, got %d", rec.Code)
	}

	// ServeStdio survives >4MB single line and exits cleanly on ctx cancel
	bigLine := strings.Repeat("a", 4*1024*1024+128) + "\n" + `{"jsonrpc":"2.0","id":9,"method":"initialize"}` + "\n"
	var buf bytes.Buffer
	if err := srv.ServeStdio(context.Background(), strings.NewReader(bigLine), &buf); err != nil {
		t.Fatalf("ServeStdio failed after oversized line: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], "-32700") || !strings.Contains(lines[1], "protocolVersion") {
		t.Fatalf("unexpected ServeStdio recovery output: %s", buf.String())
	}

	pr, pw := io.Pipe()
	defer pw.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- srv.ServeStdio(ctx, pr, &bytes.Buffer{}) }()
	select {
	case <-done:
	case <-time.After(1 * time.Second):
		t.Fatal("ServeStdio did not exit on ctx cancellation")
	}
}
