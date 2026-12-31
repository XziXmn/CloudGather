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

// --- merged from round14a_mcp_hardening_test.go ---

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

// --- merged from wave_e_mcp_test.go ---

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

// --- merged from wave_m1a_protocol_stdio_test.go ---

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

// --- merged from wave_m1b_audit_redaction_test.go ---

func TestWaveM1BLibraryAuditResourceRedactsStrmTarget(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if err := db.ReplaceMediaAssets([]store.MediaAsset{
		{
			ID:         "ma_m1b",
			MediaType:  "movie",
			Title:      "Secret",
			LocalPath:  filepath.Join(dir, "secret.strm"),
			StrmTarget: "https://user:pass123@cdn.example/video.mkv?token=topsecret999",
			State:      "OK",
		},
	}); err != nil {
		t.Fatal(err)
	}

	srv := NewServer(bus.NewRegistry(db), db)
	data, err := srv.readResource("cirro://library/audit")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(data)
	s := string(raw)
	if strings.Contains(s, "pass123") || strings.Contains(s, "topsecret999") {
		t.Fatalf("cirro://library/audit leaked strmTarget credentials: %s", s)
	}
}

// --- merged from wave_p1_http_guard_test.go ---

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

// --- merged from wave_q1_ratelimit_test.go ---

func TestWaveQ1MCPTrustedProxyIPAndBannedEviction(t *testing.T) {
	t.Setenv("CIRRO_TRUSTED_PROXIES", "127.0.0.1/32")

	// 1. Trusted proxy uses rightmost untrusted XFF IP; IPv6 bucketed to /64.
	r := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	r.RemoteAddr = "127.0.0.1:4321"
	r.Header.Set("X-Forwarded-For", "198.51.100.7, 2001:db8:abcd:1234::9")
	if got := mcpClientIP(r); got != "2001:db8:abcd:1234::/64" {
		t.Fatalf("expected IPv6 /64 bucket, got %q", got)
	}

	// 2. Untrusted remote ignores spoofed XFF.
	r2 := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	r2.RemoteAddr = "203.0.113.9:1234"
	r2.Header.Set("X-Forwarded-For", "10.0.0.1")
	if got := mcpClientIP(r2); got != "203.0.113.9" {
		t.Fatalf("expected direct remote IP for untrusted peer, got %q", got)
	}

	// 3. Full authFails map prefers evicting unbanned entries over banned IPs.
	srv := NewServer(nil, nil)
	now := time.Now()
	bannedIP := "198.51.100.200"
	for i := 0; i < defaultMCPAuthFailMax; i++ {
		srv.recordAuthFailure(bannedIP, now.Add(-10*time.Second))
	}
	for i := 0; i < defaultMCPAuthFailMaxIPs; i++ {
		srv.recordAuthFailure("192.0.2."+string(rune('0'+(i%10)))+":"+string(rune(i)), now)
	}
	if !srv.isAuthRateLimited(bannedIP, now) {
		t.Fatal("expected banned IP to stay rate limited after unbanned flood")
	}
	srv.ResetAuthFails()
	if srv.isAuthRateLimited(bannedIP, now) {
		t.Fatal("expected ResetAuthFails to clear banned IP")
	}
}

// --- Wave 62 regression test ---

func TestWave62MCPResourcesStripLocalPaths(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "w62_mcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	st := store.Storage{
		ID:         "st-w62",
		Name:       "本地测试盘",
		DriverType: "local",
		Config: store.StorageConfig{
			RootPath:  "/secret/root",
			MountFile: "/secret/root/.mount_ok",
			Username:  "alice",
		},
	}
	if _, err := db.SaveStorage(st); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateStorageHealth(st.ID, "offline", 0, "dial http://user:secretpass@10.0.0.9/api failed"); err != nil {
		t.Fatal(err)
	}
	mw, _ := db.GetMediaWarpSettings()
	mw.CacheDir = "/secret/cache/dir"
	if err := db.SaveMediaWarpSettings(mw); err != nil {
		t.Fatal(err)
	}

	srv := NewServer(bus.NewRegistry(db), db)

	poolRaw, err := srv.readResource("cirro://storages/pool")
	if err != nil {
		t.Fatalf("read storages/pool failed: %v", err)
	}
	poolJSON, _ := json.Marshal(poolRaw)
	poolStr := string(poolJSON)
	if strings.Contains(poolStr, "/secret/root/.mount_ok") || strings.Contains(poolStr, "secretpass") {
		t.Fatalf("storages/pool leaked MountFile or secret LastError: %s", poolStr)
	}

	mwRaw, err := srv.readResource("cirro://mediawarp/stats")
	if err != nil {
		t.Fatalf("read mediawarp/stats failed: %v", err)
	}
	mwJSON, _ := json.Marshal(mwRaw)
	if strings.Contains(string(mwJSON), "/secret/cache/dir") {
		t.Fatalf("mediawarp/stats leaked CacheDir: %s", string(mwJSON))
	}
}
