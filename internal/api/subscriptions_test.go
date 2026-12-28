package api

import (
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

func TestM4SubscriptionsBusMCPAuthAndUndo(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "m4.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	srv := NewServer(db, dir, nil)
	h := srv.Handler()

	expectedOps := []string{
		"storage.capabilities",
		"sub.list", "sub.get", "sub.create", "sub.update", "sub.delete",
		"sub.pause", "sub.resume", "sub.episodes", "sub.refresh_schedule",
		"sub.sources", "sub.bind_source", "sub.unbind_source", "sub.check_now",
		"sub.candidates", "sub.approve_candidate", "sub.reject_candidate",
		"sub.search_sources", "sub.offline_jobs", "sub.retry_offline",
		"tg.channels.list", "tg.channels.upsert", "tg.channels.delete",
		"tg.search", "tg.health",
		"storage.share_list", "storage.share_save", "storage.offline_add", "storage.offline_tasks",
	}
	if len(expectedOps) != 29 {
		t.Fatalf("expected 29 ops in verification list, got %d", len(expectedOps))
	}

	// 1. All 29 operations visible in Bus and MCP tools/list
	busSet := make(map[string]bool)
	for _, op := range srv.Bus.List() {
		busSet[op.ID] = true
	}
	for _, id := range expectedOps {
		if !busSet[id] {
			t.Fatalf("missing Bus operation: %s", id)
		}
	}

	_, rawKey, err := db.CreateMcpClient("测试AI", []string{bus.PermRead, bus.PermRun, bus.PermConfig, bus.PermClean})
	if err != nil {
		t.Fatal(err)
	}
	mcpReq := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	mcpReq.Header.Set("Authorization", "Bearer "+rawKey)
	mcpReq.Header.Set("Content-Type", "application/json")
	mcpRec := httptest.NewRecorder()
	h.ServeHTTP(mcpRec, mcpReq)
	if mcpRec.Code != http.StatusOK {
		t.Fatalf("MCP tools/list failed: %d %s", mcpRec.Code, mcpRec.Body.String())
	}
	var mcpResp struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(mcpRec.Body.Bytes(), &mcpResp); err != nil {
		t.Fatalf("decode tools/list: %v (%s)", err, mcpRec.Body.String())
	}
	mcpSet := make(map[string]bool)
	for _, tl := range mcpResp.Result.Tools {
		mcpSet[tl.Name] = true
	}
	for _, id := range expectedOps {
		norm := strings.ReplaceAll(id, ".", "_")
		if !mcpSet[id] && !mcpSet[norm] {
			t.Fatalf("missing MCP tool for %s (tools=%d)", id, len(mcpResp.Result.Tools))
		}
	}

	// 2. PermRead AI must be denied write/run operations
	readAI := bus.Principal{ID: "ai_read", Name: "只读AI", Kind: "ai", Perms: []string{bus.PermRead}}
	deniedCalls := []struct {
		op   string
		args string
	}{
		{"sub.create", `{"title":"T","primaryStorageId":"local-default","primaryDstPath":"/tv"}`},
		{"sub.bind_source", `{"subscriptionId":"x","sourceType":"share_123","sourceUrl":"https://123pan.cn/s/abc"}`},
		{"sub.delete", `{"id":"x"}`},
		{"tg.channels.upsert", `{"chatRef":"@demo"}`},
		{"storage.share_save", `{"storageId":"s1","url":"https://123pan.cn/s/abc","fileIds":["1"],"dstDirRel":"/tv"}`},
		{"storage.offline_add", `{"storageId":"s1","url":"magnet:?xt=urn:btih:1234","dstDirRel":"/tv"}`},
	}
	for _, tc := range deniedCalls {
		if _, err := srv.Bus.Call(context.Background(), readAI, tc.op, json.RawMessage(tc.args)); err == nil {
			t.Fatalf("PermRead AI unexpectedly allowed to invoke %s", tc.op)
		}
	}

	// 3. PermConfig AI loop: sub.create -> sub.bind_source -> sub.update -> sub.delete -> audit.undo
	cfgAI := bus.Principal{ID: "ai_cfg", Name: "配置AI", Kind: "ai", Perms: []string{bus.PermRead, bus.PermConfig}}
	ctx := context.Background()

	createRaw, err := srv.Bus.Call(ctx, cfgAI, "sub.create", json.RawMessage(`{"title":"葬送的芙莉莲","mediaType":"anime","seasonNum":1,"primaryStorageId":"local-default","primaryDstPath":"/anime/frieren"}`))
	if err != nil {
		t.Fatalf("sub.create failed: %v", err)
	}
	createMap := createRaw.(map[string]any)
	subID := createMap["id"].(string)
	if subID == "" {
		t.Fatalf("empty subID from sub.create")
	}

	bindRaw, err := srv.Bus.Call(ctx, cfgAI, "sub.bind_source", json.RawMessage(`{"subscriptionId":"`+subID+`","sourceType":"share_123","sourceUrl":"https://www.123pan.cn/s/frieren-demo","label":"主老源"}`))
	if err != nil {
		t.Fatalf("sub.bind_source failed: %v", err)
	}
	bindMap := bindRaw.(map[string]any)
	srcID := bindMap["id"].(string)
	if srcID == "" {
		t.Fatalf("empty srcID from sub.bind_source")
	}

	// Update title via partial patch
	if _, err := srv.Bus.Call(ctx, cfgAI, "sub.update", json.RawMessage(`{"id":"`+subID+`","minQuality":"4k"}`)); err != nil {
		t.Fatalf("sub.update failed: %v", err)
	}
	updated, err := db.GetSubscription(subID)
	if err != nil || updated.MinQuality != "4k" || updated.Title != "葬送的芙莉莲" {
		t.Fatalf("sub.update unexpected state: %+v err=%v", updated, err)
	}

	// Delete subscription and undo it
	delRaw, err := srv.Bus.Call(ctx, cfgAI, "sub.delete", json.RawMessage(`{"id":"`+subID+`"}`))
	if err != nil {
		t.Fatalf("sub.delete failed: %v", err)
	}
	delAuditID := delRaw.(map[string]any)["auditId"].(string)
	if _, err := db.GetSubscription(subID); err == nil {
		t.Fatalf("expected deleted subscription to be missing")
	}
	if _, err := srv.Bus.Call(ctx, cfgAI, "audit.undo", json.RawMessage(`{"id":"`+delAuditID+`"}`)); err != nil {
		t.Fatalf("audit.undo(sub.delete) failed: %v", err)
	}
	restored, err := db.GetSubscription(subID)
	if err != nil || restored.Title != "葬送的芙莉莲" || restored.MinQuality != "4k" {
		t.Fatalf("restored subscription mismatch: %+v err=%v", restored, err)
	}
	restoredSrcs, err := db.ListSubscriptionSources(subID)
	if err != nil || len(restoredSrcs) != 1 || restoredSrcs[0].ID != srcID {
		t.Fatalf("expected bound source %s restored, got %+v err=%v", srcID, restoredSrcs, err)
	}

	// TG channel upsert -> delete -> undo
	tgAddRaw, err := srv.Bus.Call(ctx, cfgAI, "tg.channels.upsert", json.RawMessage(`{"chatRef":"@test_channel","title":"测试频道","enabled":true}`))
	if err != nil {
		t.Fatalf("tg.channels.upsert failed: %v", err)
	}
	tgID := tgAddRaw.(map[string]any)["id"].(string)
	tgDelRaw, err := srv.Bus.Call(ctx, cfgAI, "tg.channels.delete", json.RawMessage(`{"id":"`+tgID+`"}`))
	if err != nil {
		t.Fatalf("tg.channels.delete failed: %v", err)
	}
	tgDelAudit := tgDelRaw.(map[string]any)["auditId"].(string)
	if _, err := srv.Bus.Call(ctx, cfgAI, "audit.undo", json.RawMessage(`{"id":"`+tgDelAudit+`"}`)); err != nil {
		t.Fatalf("audit.undo(tg.channels.delete) failed: %v", err)
	}
	tgList, _ := db.ListTGSourceChannels(false)
	if len(tgList) != 1 || tgList[0].ChatRef != "@test_channel" {
		t.Fatalf("expected TG channel restored, got %+v", tgList)
	}

	// 4. Auth enabled: TG Push uses X-Ingest-Secret independently; ordinary APIs stay 401
	sys, _ := db.GetSystemSettings()
	sys.AuthEnabled = true
	sys.AdminPassword = store.HashPassword("StrongAdmin!123")
	sys.TgBridgeURL = "http://100.64.0.10:19090"
	sys.TgBridgeToken = "BRIDGE_SECRET_TOP_987"
	sys.TgIngestSecret = ""
	sys.NotifyTGBotToken = "NOTIFY_BOT_SECRET_654"
	if err := db.SaveSystemSettings(sys); err != nil {
		t.Fatal(err)
	}

	// Ordinary API without session must return 401
	req := httptest.NewRequest(http.MethodGet, "/api/v2/subscriptions", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on protected subscriptions API, got %d", rec.Code)
	}

	// TG Push GET -> 405
	req = httptest.NewRequest(http.MethodGet, "/api/v2/subscriptions/ingest/tg", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 on TG ingest GET, got %d", rec.Code)
	}

	// TG Push without configured secret -> 403
	req = httptest.NewRequest(http.MethodPost, "/api/v2/subscriptions/ingest/tg", strings.NewReader(`{"chatRef":"@test","msgId":"1","text":"hello"}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when tgIngestSecret unset, got %d", rec.Code)
	}

	// Configure ingest secret
	sys.TgIngestSecret = "INGEST_SECRET_XYZ_321"
	if err := db.SaveSystemSettings(sys); err != nil {
		t.Fatal(err)
	}

	// Wrong secret -> 403
	req = httptest.NewRequest(http.MethodPost, "/api/v2/subscriptions/ingest/tg", strings.NewReader(`{"chatRef":"@test","msgId":"1","text":"hello"}`))
	req.Header.Set("X-Ingest-Secret", "wrong-secret")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 with wrong X-Ingest-Secret, got %d", rec.Code)
	}

	// Valid secret -> 200
	req = httptest.NewRequest(http.MethodPost, "/api/v2/subscriptions/ingest/tg", strings.NewReader(`{"chatRef":"@test","msgId":"1","text":"无关消息测试"}`))
	req.Header.Set("X-Ingest-Secret", "INGEST_SECRET_XYZ_321")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 with valid X-Ingest-Secret, got %d %s", rec.Code, rec.Body.String())
	}

	// 5. Secret masking check on /settings, settings.get, and /bootstrap
	sid := srv.createSession()
	checkMasked := func(name, body string) {
		for _, sec := range []string{"BRIDGE_SECRET_TOP_987", "INGEST_SECRET_XYZ_321", "NOTIFY_BOT_SECRET_654"} {
			if strings.Contains(body, sec) {
				t.Fatalf("%s leaked secret %s", name, sec)
			}
		}
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v2/settings", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sid})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("GET /settings failed: %d", rec.Code)
	}
	checkMasked("GET /api/v2/settings", rec.Body.String())

	sgRaw, err := srv.Bus.Call(ctx, readAI, "settings.get", nil)
	if err != nil {
		t.Fatal(err)
	}
	sgBytes, _ := json.Marshal(sgRaw)
	checkMasked("bus settings.get", string(sgBytes))

	req = httptest.NewRequest(http.MethodGet, "/api/v2/bootstrap", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sid})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("GET /bootstrap failed: %d", rec.Code)
	}
	bootStr := rec.Body.String()
	checkMasked("GET /api/v2/bootstrap", bootStr)
	var boot map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &boot); err != nil {
		t.Fatal(err)
	}
	for _, flag := range []string{"hasTgBridgeToken", "hasTgIngestSecret", "hasNotifyTgToken"} {
		if v, ok := boot[flag].(bool); !ok || !v {
			t.Fatalf("bootstrap.%s expected true, got %v", flag, boot[flag])
		}
	}
	if _, ok := boot["subscriptions"]; !ok {
		t.Fatalf("bootstrap missing subscriptions field")
	}
	if _, ok := boot["storageCapabilities"]; !ok {
		t.Fatalf("bootstrap missing storageCapabilities field")
	}

	// 6. GET /api/v2/storages/{id}/capabilities
	gyRO, err := db.SaveStorage(store.Storage{
		Name:       "光鸭只读",
		DriverType: "guangya",
		Config: store.StorageConfig{
			Token: "tok_dummy_gy_ro",
			Extra: map[string]any{"auth_mode": "openapi_readonly"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	gySaved, err := db.SaveStorage(store.Storage{
		Name:       "光鸭全功能",
		DriverType: "guangya",
		Config: store.StorageConfig{
			Token: "tok_dummy_gy",
			Extra: map[string]any{"auth_mode": "api_full"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	p123Saved, err := db.SaveStorage(store.Storage{
		Name:       "123Web分享",
		DriverType: "pan123",
		Config: store.StorageConfig{
			Token: "tok_dummy_123",
			Extra: map[string]any{"web_auth_token": "web_tok_dummy"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		id         string
		wantShare  bool
		wantOff    bool
	}{
		{gyRO.ID, false, false},
		{gySaved.ID, true, true},
		{p123Saved.ID, true, true},
		{"local-default", false, false},
	} {
		req = httptest.NewRequest(http.MethodGet, "/api/v2/storages/"+tc.id+"/capabilities", nil)
		req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sid})
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("capabilities for %s failed: %d %s", tc.id, rec.Code, rec.Body.String())
		}
		var caps struct {
			CanShare   bool `json:"canShare"`
			CanOffline bool `json:"canOffline"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &caps); err != nil {
			t.Fatal(err)
		}
		if caps.CanShare != tc.wantShare || caps.CanOffline != tc.wantOff {
			t.Fatalf("storage %s caps mismatch: got %+v want share=%v off=%v", tc.id, caps, tc.wantShare, tc.wantOff)
		}
	}

	// Verify Round 6: PermRun can call sub.pause / sub.resume / sub.reject_candidate & top-level REST routes exist
	runAI := bus.Principal{ID: "ai_run", Name: "运行AI", Kind: "mcp", Perms: []string{bus.PermRead, bus.PermRun}}
	sTmp, err := db.SaveSubscription(store.Subscription{Title: "R6Sub", MediaType: "tv", SeasonNum: 1, PrimaryStorageID: "local-default", PrimaryDstPath: "/r6", Status: "airing"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.Bus.Call(context.Background(), runAI, "sub.pause", json.RawMessage(`{"id":"`+sTmp.ID+`"}`)); err != nil {
		t.Fatalf("PermRun must be allowed sub.pause: %v", err)
	}
	if _, err := srv.Bus.Call(context.Background(), runAI, "sub.resume", json.RawMessage(`{"id":"`+sTmp.ID+`"}`)); err != nil {
		t.Fatalf("PermRun must be allowed sub.resume: %v", err)
	}
	offReq := httptest.NewRequest(http.MethodGet, "/api/v2/subscriptions/offline-jobs", nil)
	offReq.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sid})
	offRec := httptest.NewRecorder()
	h.ServeHTTP(offRec, offReq)
	if offRec.Code != 200 {
		t.Fatalf("GET /api/v2/subscriptions/offline-jobs failed: %d %s", offRec.Code, offRec.Body.String())
	}
	// Invalid traversal path rejected on sub.create
	_, err = srv.Bus.Call(context.Background(), bus.Principal{ID: "h", Name: "我", Kind: "human", Perms: []string{bus.PermConfig}}, "sub.create", json.RawMessage(`{"title":"bad","primaryStorageId":"local-default","primaryDstPath":"/../escape"}`))
	if err == nil {
		t.Fatalf("expected sub.create to reject path traversal")
	}
}
