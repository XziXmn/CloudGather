package mcp

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/bus"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestRound14AMCPClientIPAndSemAndErrorRedaction(t *testing.T) {
	t.Setenv("CIRRO_TRUSTED_PROXIES", "10.0.0.1")

	// Malformed XFF entry must fail-closed to remoteHost instead of scanning left to attacker spoofed IP.
	req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	req.RemoteAddr = "10.0.0.1:4444"
	req.Header.Set("X-Forwarded-For", "198.51.100.7, not-an-ip")
	if got := mcpClientIP(req); got != "10.0.0.1" {
		t.Fatalf("expected fail-closed remoteHost 10.0.0.1, got %q", got)
	}

	// Valid IPv6 normalizes to /64 prefix.
	req2 := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	req2.RemoteAddr = "10.0.0.1:4444"
	req2.Header.Set("X-Forwarded-For", "2001:db8:1234:5678::99")
	if got := mcpClientIP(req2); !strings.HasSuffix(got, "/64") {
		t.Fatalf("expected /64 IPv6 prefix, got %q", got)
	}

	// Unauthenticated request returns 401 even when httpSem is completely full.
	db, err := store.Open(filepath.Join(t.TempDir(), "r14a_mcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	reg := bus.NewRegistry(db)
	srv := NewServer(reg, db)
	srv.httpSem <- struct{}{}
	defer func() { <-srv.httpSem }()
	for cap(srv.httpSem) > len(srv.httpSem) {
		srv.httpSem <- struct{}{}
	}
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewBufferString(`{}`))
	srv.ServeHTTP(rec, httpReq)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 (not 429) for unauthenticated request with full sem, got %d", rec.Code)
	}
}
