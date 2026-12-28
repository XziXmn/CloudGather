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

func TestNight7MCPResourcesAndStdio(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "mcp_res.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	_, _ = db.SavePipeline(store.Pipeline{
		ID:         "p_err",
		Name:       "ErrTask",
		Steps:      []string{"strm"},
		Enabled:    true,
		Status:     "error",
		SrcStorage: "local-default",
		SrcPath:    "/",
		DstStorage: "local-default",
		DstPath:    "/out",
	})

	reg := bus.NewRegistry(db)
	reg.Register(bus.Operation{
		ID:      "pipeline.list",
		Summary: "列出任务",
		Perm:    bus.PermRead,
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			return db.ListPipelines()
		},
	})

	srv := NewServer(reg, db)
	srv.SetVersion("v2.0.0-night7")
	srv.SetMediaWarpStatsProvider(func() any { return map[string]any{"imageHitRate": "95.0%"} })

	for _, uri := range []string{
		"cirro://overview/pulse",
		"cirro://storages/pool",
		"cirro://pipelines/issues",
		"cirro://library/audit",
		"cirro://mediawarp/stats",
	} {
		data, rerr := srv.readResource(uri)
		if rerr != nil || data == nil {
			t.Fatalf("readResource(%s) failed: data=%v err=%v", uri, data, rerr)
		}
	}
	if _, rerr := srv.readResource("cirro://unknown/uri"); rerr == nil {
		t.Fatalf("expected error for unknown resource URI")
	}

	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"resources/list"}`,
		`{"jsonrpc":"2.0","id":4,"method":"resources/read","params":{"uri":"cirro://overview/pulse"}}`,
		`{"jsonrpc":"2.0","id":5,"method":"prompts/list"}`,
		`{"jsonrpc":"2.0","id":6,"method":"no_such_method"}`,
	}, "\n") + "\n"
	var out bytes.Buffer
	if err := srv.ServeStdio(context.Background(), strings.NewReader(input), &out); err != nil {
		t.Fatalf("ServeStdio failed: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 6 {
		t.Fatalf("expected 6 JSON-RPC responses, got %d: %s", len(lines), out.String())
	}
	if !strings.Contains(lines[0], "v2.0.0-night7") {
		t.Fatalf("expected injected version in initialize response: %s", lines[0])
	}
	if !strings.Contains(lines[3], "95.0%") {
		t.Fatalf("expected mediawarp stats provider output in resource read: %s", lines[3])
	}
	if !strings.Contains(lines[5], "-32601") {
		t.Fatalf("expected -32601 error code: %s", lines[5])
	}
}
