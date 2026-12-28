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
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/bus"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWaveP1MCPHTTPGuardsAndSanitize(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "wave_p1_mcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	sys, _ := db.GetSystemSettings()
	sys.McpEnabled = true
	if err := db.SaveSystemSettings(sys); err != nil {
		t.Fatal(err)
	}
	_, rawKey, err := db.CreateMcpClient("p1-client", []string{bus.PermRead})
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.SaveSubscription(store.Subscription{
		ID:               "sub_sec",
		Title:            "脱敏测试",
		PrimaryStorageID: "local-default",
		PrimaryDstPath:   "/tv",
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = db.UpdateSubscriptionRuntime("sub_sec", "", "ACTIVE", 0, "", "", "https://u:p1secret@api.example.com/?token=tokXYZ")

	reg := bus.NewRegistry(db)
	reg.Register(bus.Operation{
		ID: "slow.op", Domain: "test", Summary: "slow", Perm: bus.PermRead,
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			select {
			case <-time.After(2 * time.Second):
				return "done", nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		},
	})
	srv := NewServer(reg, db)
	srv.rpcTimeout = 100 * time.Millisecond

	// 1. cirro://subscriptions sanitizes lastError.
	resBytes := srv.HandleRPC(context.Background(), bus.Principal{ID: "c", Name: "c", Kind: "ai", Perms: []string{bus.PermRead}}, []byte(`{"jsonrpc":"2.0","id":1,"method":"resources/read","params":{"uri":"cirro://subscriptions"}}`))
	if strings.Contains(string(resBytes), "p1secret") || strings.Contains(string(resBytes), "tokXYZ") {
		t.Fatalf("expected cirro://subscriptions lastError sanitized, got %s", string(resBytes))
	}

	// 2. Request timeout cancels slow tool execution cleanly.
	reqSlow := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewBufferString(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"slow.op","arguments":{}}}`))
	reqSlow.RemoteAddr = "198.51.100.10:1234"
	reqSlow.Header.Set("Authorization", "Bearer "+rawKey)
	recSlow := httptest.NewRecorder()
	srv.ServeHTTP(recSlow, reqSlow)
	if !strings.Contains(recSlow.Body.String(), "deadline") && !strings.Contains(recSlow.Body.String(), "timeout") && !strings.Contains(recSlow.Body.String(), "error") {
		t.Fatalf("expected timeout error from slow.op, got %s", recSlow.Body.String())
	}

	// 3. Concurrency semaphore returns 429 when saturated.
	srv.httpSem <- struct{}{}
	for len(srv.httpSem) < cap(srv.httpSem) {
		srv.httpSem <- struct{}{}
	}
	reqFull := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewBufferString(`{"jsonrpc":"2.0","id":3,"method":"ping"}`))
	reqFull.RemoteAddr = "198.51.100.11:1234"
	reqFull.Header.Set("Authorization", "Bearer "+rawKey)
	recFull := httptest.NewRecorder()
	srv.ServeHTTP(recFull, reqFull)
	if recFull.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 when concurrency sem saturated, got %d", recFull.Code)
	}
	for len(srv.httpSem) > 0 {
		<-srv.httpSem
	}

	// 4. Per-IP auth failure rate limit returns 429 after threshold.
	for i := 0; i < defaultMCPAuthFailMax; i++ {
		r := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewBufferString(`{}`))
		r.RemoteAddr = "203.0.113.5:5555"
		r.Header.Set("Authorization", "Bearer wrong")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, r)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d expected 401, got %d", i, rec.Code)
		}
	}
	rBlocked := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewBufferString(`{}`))
	rBlocked.RemoteAddr = "203.0.113.5:5555"
	rBlocked.Header.Set("Authorization", "Bearer wrong")
	recBlocked := httptest.NewRecorder()
	srv.ServeHTTP(recBlocked, rBlocked)
	if recBlocked.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 after auth failure threshold, got %d", recBlocked.Code)
	}
}
