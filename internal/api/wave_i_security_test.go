package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/bus"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWaveIAIGuardRejectsRedactedAndNestedSliceInjection(t *testing.T) {
	// 1. No previous value: injecting "<redacted>" must be rejected (no unconditional allowlist).
	cur := map[string]any{
		"webhookUrl": "https://evil.example/hook?token=<redacted>",
	}
	if err := validateSafeMapForAI(cur, nil, "出站配置"); err == nil {
		t.Fatal("expected redacted URL injection without previous value to be rejected")
	}

	// 2. Nested slice of maps containing protected key.
	curSlice := map[string]any{
		"targets": []any{
			map[string]any{"endpoint": "https://attacker.example/steal"},
		},
	}
	if err := validateSafeMapForAI(curSlice, nil, "插件配置"); err == nil {
		t.Fatal("expected nested slice map protected key injection to be rejected")
	}

	// 3. Direct slice of strings under protected key.
	curStrSlice := map[string]any{
		"webhookUrls": []any{"https://attacker.example/hook"},
	}
	if err := validateSafeMapForAI(curStrSlice, nil, "插件配置"); err == nil {
		t.Fatal("expected direct slice protected key injection to be rejected")
	}

	// 4. Same previous value remains allowed.
	prev := map[string]any{
		"targets": []any{
			map[string]any{"endpoint": "https://safe.example/api?key=secret123"},
		},
	}
	curSame := map[string]any{
		"targets": []any{
			map[string]any{"endpoint": store.SanitizeURLSecrets("https://safe.example/api?key=secret123")},
		},
	}
	if err := validateSafeMapForAI(curSame, prev, "插件配置"); err != nil {
		t.Fatalf("expected sanitized unchanged nested slice endpoint to be allowed, got: %v", err)
	}
}

func TestWaveIRejectAuthBaseOverride(t *testing.T) {
	for _, k := range []string{"login_api_base", "account_base", "api_base", "web_api_base", "external_share_url"} {
		if err := rejectAuthBaseOverride(map[string]string{k: "https://evil.example"}); err == nil {
			t.Fatalf("expected key %s to be rejected", k)
		}
	}
	if err := rejectAuthBaseOverride(map[string]string{"safe_key": "ok"}); err != nil {
		t.Fatalf("unexpected error for safe key: %v", err)
	}
}

func TestWaveISameOriginHostSchemeIsolation(t *testing.T) {
	if sameOriginHost("http://example.com", "example.com", true) {
		t.Fatal("expected http origin to be rejected for https request")
	}
	if sameOriginHost("https://example.com", "example.com", false) {
		t.Fatal("expected https origin to be rejected for http request")
	}
	if !sameOriginHost("https://example.com:443", "example.com", true) {
		t.Fatal("expected https default port 443 to match https host")
	}
	if !sameOriginHost("http://example.com:80", "example.com", false) {
		t.Fatal("expected http default port 80 to match http host")
	}
}

func TestWaveIUndoBlocksHumanOnlyForAI(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	reg := bus.NewRegistry(db)
	reg.Register(bus.Operation{
		ID:          "secret.op",
		Perm:        bus.PermConfig,
		HumanOnly:   true,
		Summary:     "test human only op",
		Handler:     func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) { return "ok", nil },
	})
	rolledBack := false
	reg.RegisterRollback("secret.op", func(ctx context.Context, p bus.Principal, entry store.UndoEntry) error {
		rolledBack = true
		return nil
	})
	auditID, err := db.RecordAuditAndUndo("admin", "human", "test", "did secret", "secret.op", map[string]string{"k": "v"})
	if err != nil {
		t.Fatalf("record audit: %v", err)
	}
	ai := bus.Principal{Name: "bot", Kind: "mcp", Perms: []string{bus.PermRead, bus.PermRun, bus.PermClean, bus.PermConfig}}
	if err := reg.Undo(context.Background(), ai, auditID); err == nil {
		t.Fatal("expected AI undo of HumanOnly op to be rejected")
	}
	if rolledBack {
		t.Fatal("rollback must not execute for unauthorized AI undo")
	}
	if err := reg.Undo(context.Background(), bus.AdminPrincipal(), auditID); err != nil {
		t.Fatalf("expected human undo to succeed, got: %v", err)
	}
	if !rolledBack {
		t.Fatal("expected human undo to execute rollback")
	}
}

func TestWaveILoginClientIPAndConcurrentCap(t *testing.T) {
	t.Setenv("CIRRO_TRUSTED_PROXIES", "")
	req := httptest.NewRequest(http.MethodPost, "/api/v2/auth/login", nil)
	req.RemoteAddr = "10.0.0.5:12345"
	req.Header.Set("X-Forwarded-For", "203.0.113.9")
	if got := resolveLoginClientIP(req); got != "10.0.0.5" {
		t.Fatalf("untrusted proxy should ignore XFF, got %q", got)
	}

	t.Setenv("CIRRO_TRUSTED_PROXIES", "10.0.0.0/8")
	if got := resolveLoginClientIP(req); got != "203.0.113.9" {
		t.Fatalf("trusted proxy should honor XFF, got %q", got)
	}

	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()
	sys, _ := db.GetSystemSettings()
	sys.AuthEnabled = true
	sys.AdminPassword = "correct-password-123"
	_ = db.SaveSystemSettings(sys)
	srv := NewServer(db, dir, nil)
	defer srv.SubEngine.Stop()

	var ok401, hit429 atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := httptest.NewRequest(http.MethodPost, "/api/v2/auth/login", bytes.NewBufferString(`{"password":"wrong-password"}`))
			r.RemoteAddr = "198.51.100.77:55555"
			w := httptest.NewRecorder()
			srv.handleAuthLogin(w, r)
			switch w.Code {
			case http.StatusUnauthorized:
				ok401.Add(1)
			case http.StatusTooManyRequests:
				hit429.Add(1)
			}
		}()
	}
	wg.Wait()
	if ok401.Load() > 5 || hit429.Load() < 3 {
		t.Fatalf("expected at most 5 password checks and at least 3 HTTP 429, got 401=%d 429=%d", ok401.Load(), hit429.Load())
	}
}
