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

func TestMCPPermissionsAndHTTP(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "mcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	reg := bus.NewRegistry(db)
	reg.Register(bus.Operation{
		ID:      "pipeline.list",
		Summary: "列出任务",
		Perm:    bus.PermRead,
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			return db.ListPipelines()
		},
	})
	reg.Register(bus.Operation{
		ID:      "cleanup.execute",
		Summary: "执行清源",
		Perm:    bus.PermClean,
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			return map[string]bool{"ok": true}, nil
		},
	})

	srv := NewServer(reg, db)
	_, rawKey, err := db.CreateMcpClient("ReadOnlyAI", []string{bus.PermRead})
	if err != nil {
		t.Fatal(err)
	}

	// Unauthenticated request rejected
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", rec.Code)
	}

	// Authenticated read-only only sees pipeline_list, not cleanup_execute
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	req.Header.Set("Authorization", "Bearer "+rawKey)
	srv.ServeHTTP(rec, req)
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "cleanup_execute") || !strings.Contains(rec.Body.String(), "pipeline_list") {
		t.Fatalf("unexpected tools/list response: %s", rec.Body.String())
	}

	// Calling forbidden tool returns isError=true
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewBufferString(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"cleanup_execute","arguments":{}}}`))
	req.Header.Set("Authorization", "Bearer "+rawKey)
	srv.ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), `"isError":true`) && !strings.Contains(rec.Body.String(), `permission denied`) {
		t.Fatalf("expected permission denial, got %s", rec.Body.String())
	}

	// JSON-RPC 2.0 standard error codes (-32600 / -32601 / -32602)
	checkCode := func(body string, want string) {
		r := httptest.NewRecorder()
		q := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
		q.Header.Set("Authorization", "Bearer "+rawKey)
		srv.ServeHTTP(r, q)
		if !strings.Contains(r.Body.String(), want) {
			t.Fatalf("expected %s for %s, got %s", want, body, r.Body.String())
		}
	}
	checkCode(`{"jsonrpc":"1.0","id":3,"method":"tools/list"}`, `-32600`)
	checkCode(`{"jsonrpc":"2.0","id":4,"method":"no_such_method"}`, `-32601`)
	checkCode(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":"bad"}`, `-32602`)
}
