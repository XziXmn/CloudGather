package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/bus"
	"github.com/XziXmn/CloudGather/v2/internal/engine"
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
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 for GET library audit, got %d", rec.Code)
	}
	req = httptest.NewRequest(http.MethodPost, "/api/v2/library/audit?dir=../../etc", nil)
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

	// 6. MediaServer APIKey preserved across save & masked on GET
	_, _ = http.NewRequest("", "", nil)
	msBody := `[{"id":"emby1","name":"Emby","type":"emby","host":"http://127.0.0.1:8096","apiKey":"super_secret_emby_key","autoRefresh":true}]`
	req = httptest.NewRequest(http.MethodPut, "/api/v2/media-servers", strings.NewReader(msBody))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "super_secret_emby_key") {
		t.Fatalf("media-servers PUT failed or leaked apiKey: code=%d body=%s", rec.Code, rec.Body.String())
	}
	// Save again with empty apiKey -> DB must preserve original key
	msBody2 := `[{"id":"emby1","name":"Emby","type":"emby","host":"http://127.0.0.1:8096","autoRefresh":false}]`
	req = httptest.NewRequest(http.MethodPut, "/api/v2/media-servers", strings.NewReader(msBody2))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	storedMS, _ := db.ListMediaServers()
	if len(storedMS) != 1 || storedMS[0].APIKey != "super_secret_emby_key" || !storedMS[0].HasAPIKey {
		t.Fatalf("media-servers save clobbered APIKey: %+v", storedMS)
	}

	// 7. Storage extra.client_secret must be masked on output
	stIn := `{"id":"p123_test","name":"123Test","type":"pan123","enabled":true,"config":{"host":"https://open-api.123pan.com","root_path":"/","extra":{"client_id":"cid1","client_secret":"top_secret_123"}}}`
	req = httptest.NewRequest(http.MethodPost, "/api/v2/storages", strings.NewReader(stIn))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	req = httptest.NewRequest(http.MethodGet, "/api/v2/storages", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if strings.Contains(rec.Body.String(), "top_secret_123") {
		t.Fatalf("GET /api/v2/storages leaked client_secret: %s", rec.Body.String())
	}

	// 8. MediaWarp partial PATCH must NOT zero out unspecified fields
	req = httptest.NewRequest(http.MethodPut, "/api/v2/mediawarp", strings.NewReader(`{"imageOriginal":true}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("mediawarp PATCH failed: %d %s", rec.Code, rec.Body.String())
	}
	mwAfter, _ := db.GetMediaWarpSettings()
	if !mwAfter.Enabled || !mwAfter.ImageCacheEnabled || !mwAfter.ImageOriginal {
		t.Fatalf("mediawarp partial patch clobbered fields: %+v", mwAfter)
	}

	// 9. replace-strm rejects non-local destination storage
	plRemote := `{"id":"pl_rem","name":"RemTask","steps":["strm"],"enabled":true,"srcStorage":"p123_test","srcPath":"/","dstStorage":"p123_test","dstPath":"/out"}`
	req = httptest.NewRequest(http.MethodPost, "/api/v2/pipelines", strings.NewReader(plRemote))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	req = httptest.NewRequest(http.MethodPost, "/api/v2/pipelines/pl_rem/replace-strm", strings.NewReader(`{"find":"a","replace":"b"}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 rejecting replace-strm on remote storage, got %d %s", rec.Code, rec.Body.String())
	}

	// 10. GET on mutating endpoints must return 405
	for _, ep := range []string{"/api/v2/auth/logout", "/api/v2/fs/mkdir", "/api/v2/cleanup/execute", "/api/v2/audit/undo", "/api/v2/mediawarp/cache/clear"} {
		req = httptest.NewRequest(http.MethodGet, ep, nil)
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("expected 405 for GET %s, got %d", ep, rec.Code)
		}
	}

	// 11. MCP notification over HTTP returns 202 Accepted with empty body
	req = httptest.NewRequest(http.MethodPut, "/api/v2/settings", bytes.NewBufferString(`{"mcpEnabled":true}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	_, rawMcpKey, err := db.CreateMcpClient("TestAI", []string{"read"})
	if err != nil {
		t.Fatal(err)
	}
	req = httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","method":"notifications/initialized"}`))
	req.Header.Set("Authorization", "Bearer "+rawMcpKey)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted || rec.Body.Len() != 0 {
		t.Fatalf("expected 202 empty body for MCP notification, got %d %q", rec.Code, rec.Body.String())
	}
}

func TestWorkflowSchemaAndMediaPluginsSecretSync(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "api_wfv2.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	srv := NewServer(db, dir, nil)
	h := srv.Handler()

	// 1. GET /api/v2/workflow/schema returns version 2 with nodes and modifiers
	req := httptest.NewRequest(http.MethodGet, "/api/v2/workflow/schema", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("workflow/schema failed: %d %s", rec.Code, rec.Body.String())
	}
	var schema map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &schema); err != nil {
		t.Fatalf("invalid workflow/schema JSON: %v", err)
	}
	if int(schema["version"].(float64)) != 2 || schema["actionNodes"] == nil || schema["modifiersByNode"] == nil {
		t.Fatalf("unexpected workflow/schema payload: %+v", schema)
	}

	// 2. GET /api/v2/plugins returns 13 built-in plugins including the 4 media plugins
	req = httptest.NewRequest(http.MethodGet, "/api/v2/plugins", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("GET /api/v2/plugins failed: %d", rec.Code)
	}
	var plugins []store.PluginItem
	if err := json.Unmarshal(rec.Body.Bytes(), &plugins); err != nil {
		t.Fatal(err)
	}
	if len(plugins) != 23 {
		t.Fatalf("expected 23 plugins, got %d", len(plugins))
	}
	found := map[string]bool{}
	for _, p := range plugins {
		found[p.ID] = true
	}
	for _, id := range []string{"ext_audit", "ext_scrape", "ext_complete", "ext_zh", "ext_meta_tmdb", "ext_meta_bangumi", "ext_meta_douban", "ext_meta_fanart"} {
		if !found[id] {
			t.Fatalf("missing media/meta plugin %s", id)
		}
	}

	// 3. PUT /api/v2/plugins/ext_scrape syncs to SystemSettings and masks secrets on GET
	putBody := `{"enabled":true,"config":{"source":"tmdb","lang":"zh-CN","tmdbApiKey":"tmdb_secret_xyz","bangumiToken":"bgm_tok_123","proxyUrl":"http://127.0.0.1:7890"}}`
	req = httptest.NewRequest(http.MethodPut, "/api/v2/plugins/ext_scrape", strings.NewReader(putBody))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("PUT ext_scrape failed: %d %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v2/plugins", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if strings.Contains(rec.Body.String(), "tmdb_secret_xyz") || strings.Contains(rec.Body.String(), "bgm_tok_123") {
		t.Fatalf("plugin secrets leaked in GET /api/v2/plugins: %s", rec.Body.String())
	}
	sys, err := db.GetSystemSettings()
	if err != nil {
		t.Fatal(err)
	}
	if sys.TmdbAPIKey != "tmdb_secret_xyz" || sys.BangumiToken != "bgm_tok_123" || sys.ProxyURL != "http://127.0.0.1:7890" {
		t.Fatalf("ext_scrape did not sync to SystemSettings: %+v", sys)
	}

	// 4. Re-saving ext_scrape with empty secret must preserve existing credentials
	putBody2 := `{"enabled":true,"config":{"source":"tmdb","lang":"ja-JP","tmdbApiKey":"","bangumiToken":"","proxyUrl":"http://127.0.0.1:7890"}}`
	req = httptest.NewRequest(http.MethodPut, "/api/v2/plugins/ext_scrape", strings.NewReader(putBody2))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("second PUT ext_scrape failed: %d %s", rec.Code, rec.Body.String())
	}
	sysAfter, _ := db.GetSystemSettings()
	if sysAfter.TmdbAPIKey != "tmdb_secret_xyz" || sysAfter.BangumiToken != "bgm_tok_123" || sysAfter.TmdbLang != "ja-JP" {
		t.Fatalf("re-saving ext_scrape with blank secrets clobbered credentials: %+v", sysAfter)
	}

	// 5. Diagnostics endpoint must redact all secrets including plugin Fields and proxy credentials
	putFnos := `{"enabled":true,"config":{"debounce":"8","host":"http://fnos.local","token":"fnos_secret_tok"}}`
	req = httptest.NewRequest(http.MethodPut, "/api/v2/plugins/ext_fnos", strings.NewReader(putFnos))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	req = httptest.NewRequest(http.MethodPut, "/api/v2/settings", strings.NewReader(`{"proxyUrl":"http://user:pass_secret@127.0.0.1:7890"}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	req = httptest.NewRequest(http.MethodGet, "/api/v2/diagnostics", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("diagnostics failed: %d", rec.Code)
	}
	diag := rec.Body.String()
	for _, secret := range []string{"tmdb_secret_xyz", "bgm_tok_123", "fnos_secret_tok", "pass_secret"} {
		if strings.Contains(diag, secret) {
			t.Fatalf("diagnostics leaked secret %q", secret)
		}
	}

	// 6. Disabling ext_audit / ext_scrape blocks /api/v2/library/audit & /api/v2/fs/identify with 403
	req = httptest.NewRequest(http.MethodPut, "/api/v2/plugins/ext_audit", strings.NewReader(`{"enabled":false,"config":{"auditDir":""}}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	req = httptest.NewRequest(http.MethodPost, "/api/v2/library/audit", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when ext_audit disabled, got %d %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPut, "/api/v2/plugins/ext_scrape", strings.NewReader(`{"enabled":false,"config":{"source":"tmdb","lang":"zh-CN"}}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	req = httptest.NewRequest(http.MethodPost, "/api/v2/fs/identify", strings.NewReader(`{"source":"tmdb","query":"Dune"}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when ext_scrape disabled, got %d %s", rec.Code, rec.Body.String())
	}

	// 7. CD2 webhook accepts boolean is_dir=false and resolves parent directory
	req = httptest.NewRequest(http.MethodPut, "/api/v2/settings", strings.NewReader(`{"cd2Enabled":true}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	req = httptest.NewRequest(http.MethodPost, "/api/v2/pipelines", strings.NewReader(`{"id":"cd2_pl","name":"CD2Task","steps":["strm"],"enabled":true,"srcStorage":"local-default","srcPath":"/movie","dstStorage":"local-default","dstPath":"/out"}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	req = httptest.NewRequest(http.MethodPost, "/api/v2/webhook/test", strings.NewReader(`{"event_category":"file","data":[{"action":"create","is_dir":false,"destination_file":"/movie/Dune (2024)/Dune.mkv"}]}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"accepted":true`) {
		t.Fatalf("CD2 boolean is_dir=false webhook failed: %d %s", rec.Code, rec.Body.String())
	}

	// 8. Case-insensitive adminpassword="" patch must NOT clear adminPassword (V2R8-01)
	req = httptest.NewRequest(http.MethodPut, "/api/v2/settings", strings.NewReader(`{"authEnabled":true,"adminPassword":"MyStrongPass123"}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	req = httptest.NewRequest(http.MethodPut, "/api/v2/settings", strings.NewReader(`{"adminpassword":""}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	sysCheck, _ := db.GetSystemSettings()
	if sysCheck.AdminPassword == "" || !store.VerifyPassword("MyStrongPass123", sysCheck.AdminPassword) {
		t.Fatalf("case-variant adminpassword patch bypassed protection and cleared password!")
	}
	// Reset authEnabled=false for safety in subsequent assertions
	sysCheck.AuthEnabled = false
	sysCheck.AdminPassword = ""
	_ = db.SaveSystemSettings(sysCheck)

	// 9. mediawarp PATCH must NOT overwrite SignSecret (V2R8-05)
	mwBefore, _ := db.GetMediaWarpSettings()
	req = httptest.NewRequest(http.MethodPut, "/api/v2/mediawarp", strings.NewReader(`{"signSecret":"evil_override","SIGNSECRET":"evil2","enabled":true}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	mwAfter2, _ := db.GetMediaWarpSettings()
	if mwAfter2.SignSecret != mwBefore.SignSecret {
		t.Fatalf("mediawarp PATCH overwrote SignSecret: got %q want %q", mwAfter2.SignSecret, mwBefore.SignSecret)
	}

	// 10. Authorization header supports case-insensitive "bearer <token>" (RFC 7235)
	req = httptest.NewRequest(http.MethodPut, "/api/v2/settings", strings.NewReader(`{"authEnabled":true,"adminPassword":"BearerCaseTest123"}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	req = httptest.NewRequest(http.MethodPost, "/api/v2/auth/login", strings.NewReader(`{"password":"BearerCaseTest123"}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("login failed: %d %s", rec.Code, rec.Body.String())
	}
	var loginResp struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &loginResp)
	req = httptest.NewRequest(http.MethodGet, "/api/v2/pipelines", nil)
	req.Header.Set("Authorization", "bearer "+loginResp.Token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("lowercase bearer token rejected: %d %s", rec.Code, rec.Body.String())
	}
	// Logout with lowercase bearer must revoke session immediately
	req = httptest.NewRequest(http.MethodPost, "/api/v2/auth/logout", nil)
	req.Header.Set("Authorization", "bearer "+loginResp.Token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	req = httptest.NewRequest(http.MethodGet, "/api/v2/pipelines", nil)
	req.Header.Set("Authorization", "bearer "+loginResp.Token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 after lowercase bearer logout, got %d", rec.Code)
	}

	// 11. Unicode case-fold bypass ("adminPa\u017fsword") must NOT clear AdminPassword
	req = httptest.NewRequest(http.MethodPost, "/api/v2/auth/login", strings.NewReader(`{"password":"BearerCaseTest123"}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	_ = json.Unmarshal(rec.Body.Bytes(), &loginResp)

	req = httptest.NewRequest(http.MethodPut, "/api/v2/settings", strings.NewReader("{\"adminPa\u017fsword\":\"\"}"))
	req.Header.Set("Authorization", "Bearer "+loginResp.Token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	sysAfterFold, _ := db.GetSystemSettings()
	if sysAfterFold.AdminPassword == "" || !store.VerifyPassword("BearerCaseTest123", sysAfterFold.AdminPassword) {
		t.Fatalf("Unicode long-s bypass cleared AdminPassword!")
	}

	// 12. /api/v2/health must NOT leak mediawarp proxy topology when unauthenticated
	req = httptest.NewRequest(http.MethodGet, "/api/v2/health", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "proxyUpstream") {
		t.Fatalf("/api/v2/health leaked internal proxy info: %d %s", rec.Code, rec.Body.String())
	}
}

func TestNight3WebhookAndMCPContracts(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "n3.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	srv := NewServer(db, dir, nil)
	h := srv.Handler()

	// 1. WebhookDispatcher subpath normalization dedup + hard cap 1024 + safe Stop
	d := NewWebhookDispatcher(srv.Runner)
	d.Schedule("p1", "webhook", "/a//b/", 60, 0, nil)
	d.Schedule("p1", "webhook", "a/b", 60, 0, nil)
	d.mu.Lock()
	if len(d.timers) != 1 {
		d.mu.Unlock()
		t.Fatalf("expected normalized subpath timers deduplicated to 1, got %d", len(d.timers))
	}
	d.mu.Unlock()
	for i := 0; i < 1100; i++ {
		d.Schedule("p1", "webhook", fmt.Sprintf("sub_%d", i), 60, 0, nil)
	}
	d.mu.Lock()
	gotTimers := len(d.timers)
	d.mu.Unlock()
	if gotTimers > maxPendingWebhookTimers {
		t.Fatalf("expected timers capped at %d, got %d", maxPendingWebhookTimers, gotTimers)
	}
	d.Stop()

	// 2. Malformed JSON on /pipelines/{id}/run & /backups returns 400; empty body allowed
	_, _ = db.SavePipeline(store.Pipeline{ID: "p_json", Name: "JSONTest", Enabled: true, SrcStorage: "local-default", DstStorage: "local-default"})
	req := httptest.NewRequest(http.MethodPost, "/api/v2/pipelines/p_json/run", strings.NewReader("{bad"))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 400 {
		t.Fatalf("expected 400 on malformed JSON /run, got %d", rec.Code)
	}
	req = httptest.NewRequest(http.MethodPost, "/api/v2/backups", strings.NewReader("{bad"))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 400 {
		t.Fatalf("expected 400 on malformed JSON /backups, got %d", rec.Code)
	}
	req = httptest.NewRequest(http.MethodPost, "/api/v2/backups", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("expected 200 on empty body /backups, got %d %s", rec.Code, rec.Body.String())
	}

	// 3. MCP fs.rename_preview rejects invalid regex
	_, err = srv.Bus.Call(context.Background(), bus.AdminPrincipal(), "fs.rename_preview", json.RawMessage(`{"storageId":"local-default","dirPath":"/","mode":"regex","regexFind":"[unclosed","files":[{"id":"1","name":"a.mkv","path":"/a.mkv"}]}`))
	if err == nil {
		t.Fatalf("expected fs.rename_preview to reject invalid regex")
	}

	// 4. MCP media_servers.save syncs bound ProxyInstances upstream
	mw, _ := db.GetMediaWarpSettings()
	mw.ProxyInstances = []store.ProxyInstance{{ID: "px1", Name: "PX1", Enabled: false, Bind: "127.0.0.1", Port: 18999, MediaServerID: "ms1", Upstream: "http://old:8096", ServerType: "emby"}}
	_ = db.SaveMediaWarpSettings(mw)
	_, err = srv.Bus.Call(context.Background(), bus.AdminPrincipal(), "media_servers.save", json.RawMessage(`{"servers":[{"id":"ms1","name":"Emby","type":"emby","host":"http://new:8096","apiKey":"k"}]}`))
	if err != nil {
		t.Fatalf("media_servers.save failed: %v", err)
	}
	mwAfter, _ := db.GetMediaWarpSettings()
	if mwAfter.ProxyInstances[0].Upstream != "http://new:8096" {
		t.Fatalf("expected bound proxy upstream synced to http://new:8096, got %q", mwAfter.ProxyInstances[0].Upstream)
	}

	// 5. PermConfig AI can undo its own pipeline.delete; PermRead AI is denied
	cfgAI := bus.Principal{ID: "ai_cfg", Name: "ConfigAI", Kind: "ai", Perms: []string{bus.PermRead, bus.PermConfig}}
	readAI := bus.Principal{ID: "ai_read", Name: "ReadAI", Kind: "ai", Perms: []string{bus.PermRead}}
	delOut, err := srv.Bus.Call(context.Background(), cfgAI, "pipeline.delete", json.RawMessage(`{"id":"p_json"}`))
	if err != nil {
		t.Fatalf("cfgAI pipeline.delete failed: %v", err)
	}
	aid := delOut.(map[string]any)["auditId"].(string)
	if _, err := srv.Bus.Call(context.Background(), readAI, "audit.undo", json.RawMessage(`{"id":"`+aid+`"}`)); err == nil {
		t.Fatalf("readAI must NOT be allowed to undo pipeline.delete")
	}
	if _, err := srv.Bus.Call(context.Background(), cfgAI, "audit.undo", json.RawMessage(`{"id":"`+aid+`"}`)); err != nil {
		t.Fatalf("cfgAI should be allowed to undo its own pipeline.delete: %v", err)
	}

	// 6. ReconstructStrmCache adapts Workflow v2 strm_gen output directory
	wfDst := filepath.Join(dir, "wf_strm_out")
	_ = os.MkdirAll(wfDst, 0o755)
	_ = os.WriteFile(filepath.Join(wfDst, "Movie.strm"), []byte("http://x/1"), 0o644)
	stDst, _ := db.SaveStorage(store.Storage{Name: "WFDST", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: wfDst}})
	wfPl, _ := db.SavePipeline(store.Pipeline{
		Name: "WFRecon", Enabled: true, SrcStorage: "local-default", DstStorage: "local-default", DstPath: "/unused",
		Workflow: &store.WorkflowSpec{
			Version: 2,
			Nodes: []store.WorkflowNode{
				{ID: "n1", Type: "strm_gen", Enabled: true, Output: &store.WorkflowEndpoint{Mode: "explicit", StorageID: stDst.ID, Path: "/"}},
			},
		},
	})
	rebuilt, err := engine.ReconstructStrmCache(db, wfPl)
	if err != nil || rebuilt != 1 {
		t.Fatalf("expected ReconstructStrmCache to index 1 workflow v2 strm, got %d err=%v", rebuilt, err)
	}
}

func TestNASRound6IdentifySmartStrmURLGuardAndWebhookDebounce(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "r6.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	srv := NewServer(db, dir, nil)
	h := srv.Handler()

	// 1. /api/v2/fs/strm-url rejects non-GET (405) and traversal / empty params (400)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v2/fs/strm-url", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 on POST /api/v2/fs/strm-url, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v2/fs/strm-url?storageId=local-default&path=/../etc/passwd", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on traversal strm-url, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v2/fs/strm-url?storageId=&path=", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on empty strm-url params, got %d", rec.Code)
	}

	// 2. MCP fs.strm_url, fs.mkdir, fs.rename reject traversal ..
	for _, tc := range []struct {
		op   string
		body string
	}{
		{"fs.strm_url", `{"storageId":"local-default","path":"/../secret.mkv"}`},
		{"fs.mkdir", `{"storageId":"local-default","path":"/../escape"}`},
		{"fs.rename", `{"storageId":"local-default","path":"/../a.mkv","newName":"b.mkv"}`},
	} {
		if _, err := srv.Bus.Call(context.Background(), bus.AdminPrincipal(), tc.op, json.RawMessage(tc.body)); err == nil {
			t.Fatalf("expected %s to reject traversal path", tc.op)
		}
	}

	// 3. 5 rapid identical-subpath Webhook schedules coalesce into 1 timer and Stop() cleans up
	d := NewWebhookDispatcher(srv.Runner)
	for i := 0; i < 5; i++ {
		d.Schedule("p_demo", "webhook", "番剧/测试目录", 0, 60, nil)
	}
	d.mu.Lock()
	timerCount := len(d.timers)
	d.mu.Unlock()
	if timerCount != 1 {
		t.Fatalf("expected 5 rapid identical-subpath webhooks to coalesce to 1 timer, got %d", timerCount)
	}
	d.Stop()
	d.mu.Lock()
	afterStop := len(d.timers)
	d.mu.Unlock()
	if afterStop != 0 {
		t.Fatalf("expected 0 timers after Stop(), got %d", afterStop)
	}

	// 4. Rename template with {ext} or .{ext} must not duplicate extension
	var r1Req engine.RenameRequest
	r1Req.Mode = "template"
	r1Req.Template = "{title} S{season:02}E{episode:02}{ext}"
	_ = json.Unmarshal([]byte(`[{"id":"1","name":"Tom and Jerry (1940) - S1960E45 - Shutter-Bugged Cat (1080p).mkv","path":"/1.mkv"}]`), &r1Req.Files)
	rows := engine.ComputeRenamePreview(r1Req)
	if len(rows) != 1 || rows[0].NewName != "Tom and Jerry S1960E45.mkv" {
		t.Fatalf("expected no duplicate ext with {ext}, got %+v", rows)
	}
	var r2Req engine.RenameRequest
	r2Req.Mode = "template"
	r2Req.Template = "{title} S{season:02}E{episode:02}.{ext}"
	_ = json.Unmarshal([]byte(`[{"id":"1","name":"Big.Mouth.S01E14.2022.1080p.mkv","path":"/2.mkv"}]`), &r2Req.Files)
	rows2 := engine.ComputeRenamePreview(r2Req)
	if len(rows2) != 1 || rows2[0].NewName != "Big Mouth S01E14.mkv" {
		t.Fatalf("expected no duplicate ext with .{ext}, got %+v", rows2)
	}
}

func TestNASRound8IPv6LoginRateLimitAndBackupRestoreResetsStatus(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "r8.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	srv := NewServer(db, dir, nil)
	h := srv.Handler()

	sys, _ := db.GetSystemSettings()
	sys.AuthEnabled = true
	sys.AdminPassword = "R8Test!Password"
	if err := db.SaveSystemSettings(sys); err != nil {
		t.Fatal(err)
	}

	// 1. 5 failed logins from IPv6 #1 lock only IPv6 #1, NOT IPv6 #2
	for i := 0; i < 5; i++ {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v2/auth/login", strings.NewReader(`{"password":"wrong"}`))
		req.RemoteAddr = "[2001:db8::1]:12345"
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d expected 401, got %d", i+1, rec.Code)
		}
	}
	recLocked := httptest.NewRecorder()
	reqLocked := httptest.NewRequest(http.MethodPost, "/api/v2/auth/login", strings.NewReader(`{"password":"R8Test!Password"}`))
	reqLocked.RemoteAddr = "[2001:db8::1]:22222"
	h.ServeHTTP(recLocked, reqLocked)
	if recLocked.Code != http.StatusTooManyRequests {
		t.Fatalf("expected IPv6 #1 locked with 429, got %d", recLocked.Code)
	}

	recSameSubnet := httptest.NewRecorder()
	reqSameSubnet := httptest.NewRequest(http.MethodPost, "/api/v2/auth/login", strings.NewReader(`{"password":"R8Test!Password"}`))
	reqSameSubnet.RemoteAddr = "[2001:db8::2]:54321"
	h.ServeHTTP(recSameSubnet, reqSameSubnet)
	if recSameSubnet.Code != http.StatusTooManyRequests {
		t.Fatalf("expected same /64 IPv6 #2 locked by IPv6 #1 lock, got %d %s", recSameSubnet.Code, recSameSubnet.Body.String())
	}

	recOther := httptest.NewRecorder()
	reqOther := httptest.NewRequest(http.MethodPost, "/api/v2/auth/login", strings.NewReader(`{"password":"R8Test!Password"}`))
	reqOther.RemoteAddr = "[2001:db8:0:2::2]:54321"
	h.ServeHTTP(recOther, reqOther)
	if recOther.Code != http.StatusOK {
		t.Fatalf("expected different /64 IPv6 NOT affected by IPv6 #1 lock, got %d %s", recOther.Code, recOther.Body.String())
	}

	// 2. Snapshot taken while pipeline is running/queued resets to idle upon RestoreBackup
	pl, err := db.SavePipeline(store.Pipeline{Name: "SnapRunning", Enabled: true, SrcStorage: "local-default", DstStorage: "local-default"})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = db.SQL().Exec(`UPDATE pipelines SET status='running', active_step='strm_gen' WHERE id=?`, pl.ID)
	snap, err := engine.CreateBackup(db, filepath.Join(dir, "backups"), AppVersion, "while-running")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.DeletePipeline(pl.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.RestoreBackup(db, srv.Runner, filepath.Join(dir, "backups"), AppVersion, snap.ID); err != nil {
		t.Fatal(err)
	}
	restored, err := db.GetPipeline(pl.ID)
	if err != nil || restored.Status != "idle" || restored.ActiveStep != "" {
		t.Fatalf("expected restored pipeline reset to idle, got %+v err=%v", restored, err)
	}
}
