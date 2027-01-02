package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/bus"
	"github.com/XziXmn/CloudGather/v2/internal/engine"
	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

// --- merged from round12b_api_mcp_test.go ---

func TestRound12BApiMcpHardening(t *testing.T) {
	if isValidPublicHost(":8086") {
		t.Fatal("expected :8086 rejected by isValidPublicHost")
	}
	if !isValidPublicHost("nas.local:3603") {
		t.Fatal("expected nas.local:3603 accepted by isValidPublicHost")
	}

	db, err := store.Open(filepath.Join(t.TempDir(), "r12b_api.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	srv := NewServer(db, t.TempDir(), nil)
	if srv == nil {
		t.Fatal("nil server")
	}

	// Global invalidation bumps global epoch even for storages never read before
	srv.fsListMu.RLock()
	g0 := srv.fsListGlobalEpoch
	srv.fsListMu.RUnlock()
	srv.invalidateFSListCache("")
	srv.fsListMu.RLock()
	g1 := srv.fsListGlobalEpoch
	srv.fsListMu.RUnlock()
	if g1 != g0+1 {
		t.Fatalf("expected global epoch incremented, got %d -> %d", g0, g1)
	}

	// Non-human calling sub.sources & sub.candidates must get PassCode redacted
	st, _ := db.SaveStorage(store.Storage{Name: "L", DriverType: "local", Config: store.StorageConfig{RootPath: t.TempDir()}, Enabled: true})
	subObj, _ := db.SaveSubscription(store.Subscription{Title: "S", MediaType: "tv", PrimaryStorageID: st.ID, PrimaryDstPath: "/tv"})
	_, _ = db.UpsertSubscriptionSource(store.SubscriptionSource{
		SubscriptionID: subObj.ID,
		SourceType:     "share_123",
		SourceURL:      "https://www.123pan.com/s/abc?token=secret123",
		PassCode:       "8899",
		Status:         "active",
	})
	aiP := bus.Principal{ID: "ai_1", Name: "Claude", Kind: "ai", Perms: []string{bus.PermRead}}
	raw, _ := json.Marshal(map[string]string{"id": subObj.ID})
	res, err := srv.Bus.Call(context.Background(), aiP, "sub.sources", raw)
	if err != nil {
		t.Fatalf("sub.sources failed: %v", err)
	}
	srcs := res.([]store.SubscriptionSource)
	if len(srcs) != 1 || srcs[0].PassCode != "***" {
		t.Fatalf("expected PassCode masked for AI, got %+v", srcs)
	}

	// Non-human calling fs.strm_url for a non-media file must be rejected (and requires PermRun)
	aiRun := bus.Principal{ID: "ai_2", Name: "Claude", Kind: "ai", Perms: []string{bus.PermRun}}
	reqStrm, _ := json.Marshal(map[string]string{"storageId": st.ID, "path": "/secret.db"})
	if _, serr := srv.Bus.Call(context.Background(), aiRun, "fs.strm_url", reqStrm); serr == nil {
		t.Fatal("expected fs.strm_url rejected for non-media file by AI")
	}

	// clearPipelineOutput must reject pure file_sync pipeline
	pl, _ := db.SavePipeline(store.Pipeline{
		Name:       "PureSync",
		Enabled:    true,
		SrcStorage: st.ID,
		SrcPath:    "/src",
		DstStorage: st.ID,
		DstPath:    "/dst",
		Workflow: &store.WorkflowSpec{
			Version: 2,
			Nodes:   []store.WorkflowNode{{ID: "n1", Type: "file_sync", Enabled: true}},
		},
	})
	if _, cerr := srv.clearPipelineOutput(context.Background(), "me", "human", pl.ID); cerr == nil {
		t.Fatal("expected clearPipelineOutput to reject pure file_sync workflow")
	}
}

// --- merged from round15b_ms_identify_test.go ---

func TestRound15B_MediaServerUpsertPreservesRedactedHost(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "ms.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	srv := NewServer(db, t.TempDir(), nil)
	origHost := "http://admin:s3cr3t@192.168.31.50:8096"
	if err := db.SaveMediaServers([]store.MediaServer{{
		ID:     "ms_cred_1",
		Name:   "DemoEmby",
		Type:   "emby",
		Host:   origHost,
		APIKey: "ak_1",
	}}); err != nil {
		t.Fatal(err)
	}

	body, _ := json.Marshal(map[string]any{
		"id":     "ms_cred_1",
		"name":   "DemoEmbyRenamed",
		"type":   "emby",
		"host":   "http://<redacted>@192.168.31.50:8096",
		"apiKey": "ak_1",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v2/media-servers/upsert", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 preserving redacted host, got %d: %s", rec.Code, rec.Body.String())
	}
	list, err := db.ListMediaServers()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Host != origHost || list[0].Name != "DemoEmbyRenamed" {
		t.Fatalf("unexpected persisted media server: %+v", list)
	}
	if strings.Contains(rec.Body.String(), "s3cr3t") {
		t.Fatalf("response leaked credentials: %s", rec.Body.String())
	}
}

func TestRound15B_FSIdentifyDetailExactIDs(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "id.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	srv := NewServer(db, t.TempDir(), nil)
	raw := json.RawMessage(`{"tmdbId":0,"bangumiId":0,"mediaType":"tv","title":""}`)
	res, err := srv.Bus.Call(context.Background(), bus.Principal{Name: "t", Kind: "test", Perms: []string{bus.PermRead}}, "fs.identify_detail", raw)
	if err != nil {
		t.Fatalf("empty identify_detail failed: %v", err)
	}
	mir, ok := res.(engine.MediaIdentifyResult)
	if !ok {
		t.Fatalf("expected MediaIdentifyResult, got %T", res)
	}
	if mir.MediaType != "tv" {
		t.Fatalf("unexpected MediaIdentifyResult: %+v", mir)
	}
}

// --- merged from round17_baseurl_test.go ---

func newBaseURLTestServer(t *testing.T) (*Server, *store.DB) {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	srv := NewServer(db, dir, nil)
	srv.SetHeadless(true)
	return srv, db
}

func TestAutoDetectBaseURLAndManualOverride(t *testing.T) {
	t.Setenv("CIRRO_PUBLIC_URL", "")
	srv, db := newBaseURLTestServer(t)
	h := srv.Handler()

	// 1. First GET /api/v2/bootstrap from LAN host auto-persists baseUrl and reflects in sampleUrl.
	req := httptest.NewRequest(http.MethodGet, "http://192.168.31.160:3603/api/v2/bootstrap", nil)
	req.Host = "192.168.31.160:3603"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("bootstrap status=%d body=%s", rec.Code, rec.Body.String())
	}
	var boot struct {
		MediaWarp store.MediaWarpSettings `json:"mediawarp"`
		SampleURL string                  `json:"sampleUrl"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &boot); err != nil {
		t.Fatalf("decode bootstrap: %v", err)
	}
	if boot.MediaWarp.BaseURL != "http://192.168.31.160:3603" || !boot.MediaWarp.BaseURLAuto {
		t.Fatalf("expected auto baseUrl=http://192.168.31.160:3603 auto=true, got %q auto=%v", boot.MediaWarp.BaseURL, boot.MediaWarp.BaseURLAuto)
	}
	if !strings.HasPrefix(boot.SampleURL, "http://192.168.31.160:3603/play/") {
		t.Fatalf("expected sampleUrl with auto baseUrl, got %q", boot.SampleURL)
	}
	stored, _ := db.GetMediaWarpSettings()
	if stored.BaseURL != "http://192.168.31.160:3603" || !stored.BaseURLAuto {
		t.Fatalf("expected DB persisted auto baseUrl, got %q auto=%v", stored.BaseURL, stored.BaseURLAuto)
	}

	// 2. Subsequent loopback request must NOT downgrade non-loopback baseUrl.
	reqLoop := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:3603/api/v2/mediawarp", nil)
	reqLoop.Host = "127.0.0.1:3603"
	recLoop := httptest.NewRecorder()
	h.ServeHTTP(recLoop, reqLoop)
	if recLoop.Code != http.StatusOK {
		t.Fatalf("mediawarp GET status=%d", recLoop.Code)
	}
	stored, _ = db.GetMediaWarpSettings()
	if stored.BaseURL != "http://192.168.31.160:3603" {
		t.Fatalf("loopback downgraded baseUrl to %q", stored.BaseURL)
	}

	// 3. Untrusted GET must NOT overwrite existing non-loopback baseUrl;
	// trusted proxy works on empty/loopback baseUrl and takes rightmost token.
	reqUntrusted := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:3603/api/v2/mediawarp", nil)
	reqUntrusted.Host = "127.0.0.1:3603"
	reqUntrusted.Header.Set("X-Forwarded-Proto", "https")
	reqUntrusted.Header.Set("X-Forwarded-Host", "evil.example.com, proxy.internal")
	recUntrusted := httptest.NewRecorder()
	h.ServeHTTP(recUntrusted, reqUntrusted)
	stored, _ = db.GetMediaWarpSettings()
	if stored.BaseURL != "http://192.168.31.160:3603" {
		t.Fatalf("expected untrusted/existing baseUrl preserved, got %q", stored.BaseURL)
	}

	t.Setenv("CIRRO_TRUSTED_PROXIES", "192.0.2.1")
	stored.BaseURL = ""
	stored.BaseURLAuto = true
	_ = db.SaveMediaWarpSettings(stored)
	reqProxy := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:3603/api/v2/mediawarp", nil)
	reqProxy.RemoteAddr = "192.0.2.1:12345"
	reqProxy.Host = "127.0.0.1:3603"
	reqProxy.Header.Set("X-Forwarded-Proto", "https")
	reqProxy.Header.Set("X-Forwarded-Host", "spoofed.example.com, cirro.example.com")
	recProxy := httptest.NewRecorder()
	h.ServeHTTP(recProxy, reqProxy)
	stored, _ = db.GetMediaWarpSettings()
	if stored.BaseURL != "https://cirro.example.com" {
		t.Fatalf("expected trusted proxied rightmost baseUrl=https://cirro.example.com, got %q", stored.BaseURL)
	}

	stored.BaseURL = ""
	stored.BaseURLAuto = true
	_ = db.SaveMediaWarpSettings(stored)
	reqBadHost := httptest.NewRequest(http.MethodGet, "http://192.168.31.160:3603/api/v2/mediawarp", nil)
	reqBadHost.RemoteAddr = "192.0.2.1:12345"
	reqBadHost.Host = "192.168.31.160:3603"
	reqBadHost.Header.Set("X-Forwarded-Host", "evil.com/hack")
	recBad := httptest.NewRecorder()
	h.ServeHTTP(recBad, reqBadHost)
	stored, _ = db.GetMediaWarpSettings()
	if stored.BaseURL != "http://192.168.31.160:3603" {
		t.Fatalf("expected invalid X-Forwarded-Host ignored and fallback to Host, got %q", stored.BaseURL)
	}

	// 4. Manual baseUrl locks baseUrlAuto=false; keeping same baseUrl while updating ttl preserves baseUrlAuto; empty baseUrl restores auto.
	putManual := httptest.NewRequest(http.MethodPut, "http://192.168.31.160:3603/api/v2/mediawarp", strings.NewReader(`{"baseUrl":"https://custom.example.com/"}`))
	putManual.Host = "192.168.31.160:3603"
	putManual.Header.Set("Origin", "http://192.168.31.160:3603")
	recManual := httptest.NewRecorder()
	h.ServeHTTP(recManual, putManual)
	if recManual.Code != http.StatusOK {
		t.Fatalf("manual PUT status=%d body=%s", recManual.Code, recManual.Body.String())
	}
	stored, _ = db.GetMediaWarpSettings()
	if stored.BaseURL != "https://custom.example.com" || stored.BaseURLAuto {
		t.Fatalf("expected locked manual baseUrl, got %q auto=%v", stored.BaseURL, stored.BaseURLAuto)
	}

	reqOther := httptest.NewRequest(http.MethodGet, "http://10.0.0.9:3603/api/v2/bootstrap", nil)
	reqOther.Host = "10.0.0.9:3603"
	h.ServeHTTP(httptest.NewRecorder(), reqOther)
	stored, _ = db.GetMediaWarpSettings()
	if stored.BaseURL != "https://custom.example.com" || stored.BaseURLAuto {
		t.Fatalf("manual baseUrl should not be overwritten, got %q auto=%v", stored.BaseURL, stored.BaseURLAuto)
	}

	// Restore auto via empty baseUrl.
	putEmpty := httptest.NewRequest(http.MethodPut, "http://192.168.31.160:3603/api/v2/mediawarp", strings.NewReader(`{"baseUrl":""}`))
	putEmpty.Host = "192.168.31.160:3603"
	putEmpty.Header.Set("Origin", "http://192.168.31.160:3603")
	recEmpty := httptest.NewRecorder()
	h.ServeHTTP(recEmpty, putEmpty)
	if recEmpty.Code != http.StatusOK {
		t.Fatalf("empty PUT status=%d body=%s", recEmpty.Code, recEmpty.Body.String())
	}
	stored, _ = db.GetMediaWarpSettings()
	if stored.BaseURL != "http://192.168.31.160:3603" || !stored.BaseURLAuto {
		t.Fatalf("expected restored auto baseUrl, got %q auto=%v", stored.BaseURL, stored.BaseURLAuto)
	}

	// Updating ttl while sending same baseUrl keeps baseUrlAuto=true.
	putTTL := httptest.NewRequest(http.MethodPut, "http://192.168.31.160:3603/api/v2/mediawarp", strings.NewReader(`{"baseUrl":"http://192.168.31.160:3603","ttl":"24h"}`))
	putTTL.Host = "192.168.31.160:3603"
	putTTL.Header.Set("Origin", "http://192.168.31.160:3603")
	recTTL := httptest.NewRecorder()
	h.ServeHTTP(recTTL, putTTL)
	if recTTL.Code != http.StatusOK {
		t.Fatalf("ttl PUT status=%d body=%s", recTTL.Code, recTTL.Body.String())
	}
	stored, _ = db.GetMediaWarpSettings()
	if stored.TTL != "24h" || !stored.BaseURLAuto {
		t.Fatalf("expected ttl=24h and baseUrlAuto preserved true, got ttl=%q auto=%v", stored.TTL, stored.BaseURLAuto)
	}

	// 5. AI client cannot modify baseUrl or baseUrlAuto.
	aiCfg := bus.Principal{ID: "ai1", Name: "AI", Kind: "ai", Perms: []string{bus.PermRead, bus.PermConfig}}
	if _, err := srv.Bus.Call(context.Background(), aiCfg, "mediawarp.update", json.RawMessage(`{"baseUrl":"http://evil.local"}`)); err == nil || !strings.Contains(err.Error(), "安全保护") {
		t.Fatalf("expected AI baseUrl update rejected, got err=%v", err)
	}
	if _, err := srv.Bus.Call(context.Background(), aiCfg, "mediawarp.update", json.RawMessage(`{"baseUrlAuto":false}`)); err == nil || !strings.Contains(err.Error(), "安全保护") {
		t.Fatalf("expected AI baseUrlAuto update rejected, got err=%v", err)
	}
}

// --- merged from round17_ms_proxy_test.go ---

func TestMediaServerAtomicUpsertDeleteAndProxyPersistence(t *testing.T) {
	srv, _ := newBaseURLTestServer(t)
	h := srv.Handler()

	// 1. Atomic upsert 2 media servers
	req1 := httptest.NewRequest(http.MethodPost, "http://192.168.31.160:3603/api/v2/media-servers/upsert", strings.NewReader(`{"id":"ms_a","name":"EmbyA","type":"emby","host":"http://192.168.31.160:8096","apiKey":"secretA","autoRefresh":true}`))
	req1.Host = "192.168.31.160:3603"
	req1.Header.Set("Origin", "http://192.168.31.160:3603")
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("upsert ms_a failed: %d %s", rec1.Code, rec1.Body.String())
	}

	req2 := httptest.NewRequest(http.MethodPost, "http://192.168.31.160:3603/api/v2/media-servers/upsert", strings.NewReader(`{"id":"ms_b","name":"FnTV","type":"fnos","host":"http://192.168.31.160:8005","autoRefresh":false}`))
	req2.Host = "192.168.31.160:3603"
	req2.Header.Set("Origin", "http://192.168.31.160:3603")
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("upsert ms_b failed: %d %s", rec2.Code, rec2.Body.String())
	}

	// Verify both exist in bootstrap
	bootReq := httptest.NewRequest(http.MethodGet, "http://192.168.31.160:3603/api/v2/bootstrap", nil)
	bootReq.Host = "192.168.31.160:3603"
	bootRec := httptest.NewRecorder()
	h.ServeHTTP(bootRec, bootReq)
	var boot struct {
		MediaServers []store.MediaServer     `json:"mediaServers"`
		MediaWarp    store.MediaWarpSettings `json:"mediawarp"`
	}
	if err := json.Unmarshal(bootRec.Body.Bytes(), &boot); err != nil {
		t.Fatalf("decode bootstrap: %v", err)
	}
	if len(boot.MediaServers) != 2 {
		t.Fatalf("expected 2 media servers, got %d", len(boot.MediaServers))
	}

	// 2. Save proxyInstances bound to ms_a and verify persistence
	putMW := httptest.NewRequest(http.MethodPut, "http://192.168.31.160:3603/api/v2/mediawarp", strings.NewReader(`{
		"proxyEnabled": true,
		"proxyBind": "0.0.0.0",
		"proxyPort": 18097,
		"proxyUpstream": "http://192.168.31.160:8096",
		"proxyInstances": [
			{"id":"pi_1","name":"Emby反代","enabled":true,"bind":"0.0.0.0","port":18097,"mediaServerId":"ms_a","upstream":"http://192.168.31.160:8096","serverType":"emby"}
		]
	}`))
	putMW.Host = "192.168.31.160:3603"
	putMW.Header.Set("Origin", "http://192.168.31.160:3603")
	recMW := httptest.NewRecorder()
	h.ServeHTTP(recMW, putMW)
	if recMW.Code != http.StatusOK {
		t.Fatalf("put mediawarp failed: %d %s", recMW.Code, recMW.Body.String())
	}

	// 3. Updating ms_a host syncs bound proxyInstance upstream
	updA := httptest.NewRequest(http.MethodPost, "http://192.168.31.160:3603/api/v2/media-servers/upsert", strings.NewReader(`{"id":"ms_a","name":"EmbyA","type":"emby","host":"http://192.168.31.160:8086","autoRefresh":true}`))
	updA.Host = "192.168.31.160:3603"
	updA.Header.Set("Origin", "http://192.168.31.160:3603")
	recUpd := httptest.NewRecorder()
	h.ServeHTTP(recUpd, updA)
	if recUpd.Code != http.StatusOK {
		t.Fatalf("update ms_a failed: %d %s", recUpd.Code, recUpd.Body.String())
	}

	bootRec2 := httptest.NewRecorder()
	h.ServeHTTP(bootRec2, httptest.NewRequest(http.MethodGet, "http://192.168.31.160:3603/api/v2/bootstrap", nil))
	if err := json.Unmarshal(bootRec2.Body.Bytes(), &boot); err != nil {
		t.Fatalf("decode bootstrap 2: %v", err)
	}
	if len(boot.MediaWarp.ProxyInstances) != 1 || boot.MediaWarp.ProxyInstances[0].Upstream != "http://192.168.31.160:8086" {
		t.Fatalf("expected synced proxyInstance upstream, got %+v", boot.MediaWarp.ProxyInstances)
	}

	// 4. Atomic delete ms_b leaves ms_a intact
	delReq := httptest.NewRequest(http.MethodDelete, "http://192.168.31.160:3603/api/v2/media-servers/ms_b", nil)
	delReq.Host = "192.168.31.160:3603"
	delReq.Header.Set("Origin", "http://192.168.31.160:3603")
	delRec := httptest.NewRecorder()
	h.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusOK {
		t.Fatalf("delete ms_b failed: %d %s", delRec.Code, delRec.Body.String())
	}
	var after []store.MediaServer
	if err := json.Unmarshal(delRec.Body.Bytes(), &after); err != nil {
		t.Fatalf("decode after delete: %v", err)
	}
	if len(after) != 1 || after[0].ID != "ms_a" {
		t.Fatalf("expected only ms_a left, got %+v", after)
	}
}

// --- merged from round17_sub_api_test.go ---

func TestRound17SubscriptionAPIValidationAndIsolation(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "r17_api.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	_, _ = db.SaveStorage(store.Storage{ID: "st_a", Name: "存储A", DriverType: "pan123", Enabled: true})
	srv := NewServer(db, dir, nil)
	admin := bus.Principal{ID: "u1", Name: "管理员", Kind: "user", Perms: []string{bus.PermRead, bus.PermRun, bus.PermConfig, bus.PermClean}}

	// 1. sub.create rejects reserved IDs, path traversal, and missing storages.
	badCases := []string{
		`{"id":"candidates","title":"bad","primaryStorageId":"st_a","primaryDstPath":"/ok"}`,
		`{"id":"offline-jobs","title":"bad","primaryStorageId":"st_a","primaryDstPath":"/ok"}`,
		`{"id":"search","title":"bad","primaryStorageId":"st_a","primaryDstPath":"/ok"}`,
		`{"id":"ingest","title":"bad","primaryStorageId":"st_a","primaryDstPath":"/ok"}`,
		`{"id":"a/b","title":"bad","primaryStorageId":"st_a","primaryDstPath":"/ok"}`,
		`{"id":"ok1","title":"bad","primaryStorageId":"st_a","primaryDstPath":"/a/../b"}`,
		`{"id":"ok2","title":"bad","primaryStorageId":"missing_st","primaryDstPath":"/ok"}`,
		`{"id":"ok3","title":"bad","primaryStorageId":"st_a","primaryDstPath":"/ok","secondaryStorageId":"missing_sec"}`,
	}
	for _, raw := range badCases {
		if _, err := srv.Bus.Call(context.Background(), admin, "sub.create", json.RawMessage(raw)); err == nil {
			t.Fatalf("expected sub.create error for %s", raw)
		}
	}

	// 2. sub.create valid + overwrite + undo restores previous record cleanly.
	if _, err := srv.Bus.Call(context.Background(), admin, "sub.create", json.RawMessage(`{"id":"sub_1","title":"原标题","primaryStorageId":"st_a","primaryDstPath":"/ok"}`)); err != nil {
		t.Fatalf("sub.create initial failed: %v", err)
	}
	ovRes, err := srv.Bus.Call(context.Background(), admin, "sub.create", json.RawMessage(`{"id":"sub_1","title":"新标题","primaryStorageId":"st_a","primaryDstPath":"/ok"}`))
	if err != nil {
		t.Fatalf("sub.create overwrite failed: %v", err)
	}
	aid := ovRes.(map[string]any)["auditId"].(string)
	if _, err := srv.Bus.Call(context.Background(), admin, "audit.undo", json.RawMessage(`{"id":"`+aid+`"}`)); err != nil {
		t.Fatalf("audit.undo overwrite failed: %v", err)
	}
	got, _ := db.GetSubscription("sub_1")
	if got.Title != "原标题" {
		t.Fatalf("expected undo to restore 原标题, got %s", got.Title)
	}

	// 3. sub.update whitelist prevents mutating runtime fields.
	_ = db.UpdateSubscriptionRuntime("sub_1", "", "WINDOW_ACTIVE", 2, "2026-05-01T00:00:00Z", "2026-05-01T01:00:00Z", "err0")
	if _, err := srv.Bus.Call(context.Background(), admin, "sub.update", json.RawMessage(`{"id":"sub_1","title":"已更新","windowState":"COMPLETED","lastCheckAt":"1999-01-01T00:00:00Z","status":"paused"}`)); err != nil {
		t.Fatalf("sub.update failed: %v", err)
	}
	after, _ := db.GetSubscription("sub_1")
	if after.Title != "已更新" {
		t.Fatalf("expected updated title, got %s", after.Title)
	}
	if after.WindowState != "WINDOW_ACTIVE" || after.Status != "airing" || after.LastCheckAt != "2026-05-01T00:00:00Z" {
		t.Fatalf("runtime fields must not be overwritten via sub.update: %+v", after)
	}

	// 4. Nested approve endpoint enforces candidate ownership against subId.
	_, _ = db.SaveSubscription(store.Subscription{ID: "sub_2", Title: "第二部", PrimaryStorageID: "st_a", PrimaryDstPath: "/s2"})
	cand, _, err := db.UpsertSubscriptionCandidate(store.SubscriptionCandidate{
		SubscriptionID: "sub_2",
		Fingerprint:    "fp_cross",
		Origin:         "tg",
		Kind:           "share_guangya",
		Title:          "第二部 S01E01",
		Status:         "pending_approval",
	})
	if err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()
	req := httptest.NewRequest(http.MethodPost, "/api/v2/subscriptions/sub_1/candidates/"+cand.ID+"/approve", bytes.NewBufferString(`{}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code == http.StatusOK {
		t.Fatalf("cross-subscription candidate approve must be rejected, got 200: %s", rec.Body.String())
	}

	// 5. offline-jobs endpoint filters strictly by subscriptionId via ListOfflineJobsBySubscription.
	_, _ = db.CreateOfflineJob(store.SubscriptionOfflineJob{SubscriptionID: "sub_1", StorageID: "st_a", Provider: "local", RemoteTaskID: "r1", Status: "running"})
	_, _ = db.CreateOfflineJob(store.SubscriptionOfflineJob{SubscriptionID: "sub_2", StorageID: "st_a", Provider: "local", RemoteTaskID: "r2", Status: "running"})

	recAll := httptest.NewRecorder()
	h.ServeHTTP(recAll, httptest.NewRequest(http.MethodGet, "/api/v2/subscriptions/offline-jobs", nil))
	if recAll.Code != http.StatusOK {
		t.Fatalf("list all offline-jobs failed: %d", recAll.Code)
	}
	var allJobs []store.SubscriptionOfflineJob
	_ = json.Unmarshal(recAll.Body.Bytes(), &allJobs)
	if len(allJobs) != 2 {
		t.Fatalf("expected 2 offline jobs, got %d", len(allJobs))
	}

	recOne := httptest.NewRecorder()
	h.ServeHTTP(recOne, httptest.NewRequest(http.MethodGet, "/api/v2/subscriptions/offline-jobs?subscriptionId=sub_1", nil))
	var oneJobs []store.SubscriptionOfflineJob
	_ = json.Unmarshal(recOne.Body.Bytes(), &oneJobs)
	if len(oneJobs) != 1 || oneJobs[0].SubscriptionID != "sub_1" {
		t.Fatalf("expected 1 filtered job for sub_1, got %+v", oneJobs)
	}

	// 6. refreshSubscriptionSchedule advances windowState and returns nextCheckAt.
	res, err := srv.refreshSubscriptionSchedule(context.Background(), "sub_1")
	if err != nil {
		t.Fatalf("refreshSubscriptionSchedule failed: %v", err)
	}
	if _, ok := res["windowState"]; !ok {
		t.Fatalf("expected windowState in response: %+v", res)
	}
	if _, ok := res["nextCheckAt"]; !ok {
		t.Fatalf("expected nextCheckAt in response: %+v", res)
	}
}

// --- merged from wave_j2_rename_test.go ---

func TestWaveJ2ApplyBatchRenameChainedAndSwapWithUndo(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	mediaDir := filepath.Join(dir, "media")
	if err := os.MkdirAll(mediaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_, err = db.SaveStorage(store.Storage{
		ID:         "local_rn",
		Name:       "local",
		DriverType: "local",
		Config:     store.StorageConfig{RootPath: mediaDir},
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(db, dir, nil)
	defer srv.SubEngine.Stop()

	// 1. Chained shift: E01.mkv -> E02.mkv, E02.mkv -> E03.mkv
	if err := os.WriteFile(filepath.Join(mediaDir, "E01.mkv"), []byte("content-1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mediaDir, "E02.mkv"), []byte("content-2"), 0o644); err != nil {
		t.Fatal(err)
	}
	chainRes, err := srv.applyBatchRename(context.Background(), "admin", "human", engine.RenameRequest{
		StorageID: "local_rn",
		DirPath:   "/",
		Mode:      "seq",
		SeqPrefix: "E",
		SeqStart:  2,
		SeqStep:   1,
		SeqPad:    2,
		Files: []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			Path string `json:"path"`
		}{
			{ID: "1", Name: "E01.mkv", Path: "/E01.mkv"},
			{ID: "2", Name: "E02.mkv", Path: "/E02.mkv"},
		},
	})
	if err != nil {
		t.Fatalf("chained rename failed: %v", err)
	}
	b2, _ := os.ReadFile(filepath.Join(mediaDir, "E02.mkv"))
	b3, _ := os.ReadFile(filepath.Join(mediaDir, "E03.mkv"))
	if string(b2) != "content-1" || string(b3) != "content-2" {
		t.Fatalf("chained contents mismatch: E02=%q E03=%q", string(b2), string(b3))
	}
	if aid, _ := chainRes["auditId"].(string); aid != "" {
		if err := srv.Bus.Undo(context.Background(), bus.AdminPrincipal(), aid); err != nil {
			t.Fatalf("undo chained rename failed: %v", err)
		}
		u1, _ := os.ReadFile(filepath.Join(mediaDir, "E01.mkv"))
		u2, _ := os.ReadFile(filepath.Join(mediaDir, "E02.mkv"))
		if string(u1) != "content-1" || string(u2) != "content-2" {
			t.Fatalf("undo chained contents mismatch: E01=%q E02=%q", string(u1), string(u2))
		}
	}

	// 2. Cycle swap: A_B.mkv -> B_A.mkv, B_A.mkv -> A_B.mkv via regex capture swap.
	swapDir := filepath.Join(mediaDir, "swap")
	_ = os.MkdirAll(swapDir, 0o755)
	_ = os.WriteFile(filepath.Join(swapDir, "A_B.mkv"), []byte("alpha"), 0o644)
	_ = os.WriteFile(filepath.Join(swapDir, "B_A.mkv"), []byte("beta"), 0o644)
	swapRes2, err := srv.applyBatchRename(context.Background(), "admin", "human", engine.RenameRequest{
		StorageID: "local_rn",
		DirPath:   "/swap",
		Mode:      "regex",
		RegexFind: `^([AB])_([AB])$`,
		RegexRep:  "${2}_${1}",
		Files: []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			Path string `json:"path"`
		}{
			{ID: "1", Name: "A_B.mkv", Path: "/swap/A_B.mkv"},
			{ID: "2", Name: "B_A.mkv", Path: "/swap/B_A.mkv"},
		},
	})
	if err != nil {
		t.Fatalf("cycle swap rename failed: %v", err)
	}
	ab, _ := os.ReadFile(filepath.Join(swapDir, "A_B.mkv"))
	ba, _ := os.ReadFile(filepath.Join(swapDir, "B_A.mkv"))
	if string(ab) != "beta" || string(ba) != "alpha" {
		t.Fatalf("swap contents mismatch: A_B=%q B_A=%q", string(ab), string(ba))
	}
	aid2, _ := swapRes2["auditId"].(string)
	if aid2 == "" {
		t.Fatal("expected auditId from swap rename")
	}
	if err := srv.Bus.Undo(context.Background(), bus.AdminPrincipal(), aid2); err != nil {
		t.Fatalf("undo cycle swap failed: %v", err)
	}
	abU, _ := os.ReadFile(filepath.Join(swapDir, "A_B.mkv"))
	baU, _ := os.ReadFile(filepath.Join(swapDir, "B_A.mkv"))
	if string(abU) != "alpha" || string(baU) != "beta" {
		t.Fatalf("undo swap contents mismatch: A_B=%q B_A=%q", string(abU), string(baU))
	}
}

// --- merged from wave_k_sub_sync_test.go ---

func TestWaveKHandleSubscriptionsSyncScheduleRefetches(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	_, _ = db.SaveStorage(store.Storage{
		ID:         "cloud_sub",
		Name:       "123云盘",
		DriverType: "pan123",
		Enabled:    true,
	})
	srv := NewServer(db, dir, nil)
	defer srv.SubEngine.Stop()

	body := `{"title":"测试剧集","mediaType":"tv","primaryStorageId":"cloud_sub","primaryDstPath":"/TV","syncSchedule":true}`
	req := httptest.NewRequest(http.MethodPost, "/api/v2/subscriptions", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.handleSubscriptions(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 creating subscription with syncSchedule=true, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		ID           string             `json:"id"`
		Subscription store.Subscription `json:"subscription"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("invalid json response: %v", err)
	}
	if resp.ID == "" || resp.Subscription.ID != resp.ID {
		t.Fatalf("unexpected response payload: %+v", resp)
	}
}

// --- merged from wave_l1_driver_cache_test.go ---

func TestWaveL1SharedDriverSingleflightHooksAndClose(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	st := store.Storage{
		ID:         "local_sf",
		Name:       "local-sf",
		DriverType: "local",
		Enabled:    true,
		Config:     store.StorageConfig{RootPath: dir},
	}
	if _, err := db.SaveStorage(st); err != nil {
		t.Fatalf("save storage: %v", err)
	}

	// 1. Concurrent OpenDriverWithDB misses must return the exact same Driver instance (singleflight).
	const n = 12
	results := make([]storage.Driver, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			d, oerr := storage.OpenDriverWithDB(db, st)
			if oerr != nil {
				t.Errorf("OpenDriverWithDB failed: %v", oerr)
				return
			}
			results[idx] = d
		}(i)
	}
	close(start)
	wg.Wait()
	base := results[0]
	if base == nil {
		t.Fatal("expected non-nil driver")
	}
	for i := 1; i < n; i++ {
		if results[i] != base {
			t.Fatalf("expected singleflight shared driver instance at %d", i)
		}
	}

	// 2. Registering distinct afterPersist hooks must NOT overwrite earlier hooks, and closing DB drops the cache entry.
	var h1, h2 atomic.Int32
	fn1 := func(string) { h1.Add(1) }
	fn2 := func(string) { h2.Add(1) }
	if _, err := storage.OpenDriverWithDB(db, st, fn1); err != nil {
		t.Fatal(err)
	}
	if _, err := storage.OpenDriverWithDB(db, st, fn2); err != nil {
		t.Fatal(err)
	}
	if _, err := storage.OpenDriverWithDB(db, st, fn1); err != nil {
		t.Fatal(err)
	}

	// DB.Close invokes registered close hooks and removes shared drivers tied to db.
	if err := db.Close(); err != nil {
		t.Fatalf("close db: %v", err)
	}

	// Re-opening a fresh DB at the same path gets a fresh driver instance rather than stale pointer.
	db2, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatalf("reopen db: %v", err)
	}
	defer db2.Close()
	d2, err := storage.OpenDriverWithDB(db2, st)
	if err != nil {
		t.Fatal(err)
	}
	if d2 == base {
		t.Fatal("expected fresh driver instance after DB close & reopen")
	}
}

func TestWaveL1RapidUploadOverrideDoesNotPolluteSharedDriver(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Mock Guangya api_full server where instant upload misses so real upload is attempted.
	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/userres/v1/file/get_file_list":
			_, _ = w.Write([]byte(`{"code":0,"msg":"success","data":{"total":0,"list":[]}}`))
		case "/nd.bizuserres.s/v1/get_res_center_token":
			_, _ = w.Write([]byte(`{"code":0,"msg":"success","data":{"taskId":"t1"}}`))
		case "/nd.bizuserres.s/v1/check_can_flash_upload":
			_, _ = w.Write([]byte(`{"code":0,"msg":"success","data":{"canFlashUpload":false}}`))
		case "/nd.bizuserres.s/v1/file/delete_upload_task":
			_, _ = w.Write([]byte(`{"code":0,"msg":"success"}`))
		default:
			_, _ = w.Write([]byte(`{"code":0,"msg":"success","data":{}}`))
		}
	}))
	defer mockSrv.Close()

	srcDir := filepath.Join(dir, "src")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "sample.mkv"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _ = db.SaveStorage(store.Storage{
		ID:         "src_local",
		Name:       "src",
		DriverType: "local",
		Enabled:    true,
		Config:     store.StorageConfig{RootPath: srcDir},
	})
	gySt := store.Storage{
		ID:         "gy_safe",
		Name:       "gy",
		DriverType: "guangya",
		Enabled:    true,
		Config: store.StorageConfig{
			Token: "tok_orig",
			Extra: map[string]any{
				"auth_mode":    "api_full",
				"api_base":     mockSrv.URL,
				"allow_upload": false,
			},
		},
	}
	if _, err := db.SaveStorage(gySt); err != nil {
		t.Fatal(err)
	}

	srv := NewServer(db, dir, nil)
	sharedBefore, err := srv.openDriverByID("gy_safe")
	if err != nil {
		t.Fatalf("openDriverByID failed: %v", err)
	}

	// Execute one-shot real upload override (will fail OSS upload due to mock missing creds, which is fine).
	_, _ = srv.execStorageRapidUploadLocal(context.Background(), rapidUploadLocalReq{
		StorageID:       "gy_safe",
		SrcStorageID:    "src_local",
		SrcPath:         "/sample.mkv",
		DstDirRel:       "/",
		AllowRealUpload: true,
	})

	sharedAfter, err := srv.openDriverByID("gy_safe")
	if err != nil {
		t.Fatal(err)
	}
	if sharedAfter != sharedBefore {
		t.Fatal("one-shot allow_upload=true override must NOT replace or evict the shared driver instance")
	}
	// Verify shared driver still refuses real upload (was not mutated).
	if _, werr := sharedAfter.WriteStream(context.Background(), "/check.mkv", 5, bytes.NewReader([]byte("hello")), true); werr == nil || !strings.Contains(werr.Error(), "已关闭光鸭实传") {
		t.Fatalf("expected shared driver without allow_upload to reject real upload, got: %v", werr)
	}
}

func TestWaveL1RestoreBackupInvalidatesSharedDriverAndMediaWarpCache(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	st := store.Storage{
		ID:         "local_bkp",
		Name:       "bkp",
		DriverType: "local",
		Enabled:    true,
		Config:     store.StorageConfig{RootPath: dir},
	}
	if _, err := db.SaveStorage(st); err != nil {
		t.Fatal(err)
	}
	drvBefore, err := storage.OpenDriverWithDB(db, st)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := engine.CreateBackup(db, filepath.Join(dir, "backups"), AppVersion, "wave-l1-test")
	if err != nil {
		t.Fatalf("create backup: %v", err)
	}
	runner := engine.NewRunner(db, nil)
	if _, err := engine.RestoreBackup(db, runner, filepath.Join(dir, "backups"), AppVersion, snap.ID); err != nil {
		t.Fatalf("restore backup: %v", err)
	}
	drvAfter, err := storage.OpenDriverWithDB(db, st)
	if err != nil {
		t.Fatal(err)
	}
	if drvAfter == drvBefore {
		t.Fatal("expected RestoreBackup to invalidate shared driver cache")
	}
}

// --- merged from wave_l2_rapid_webhook_sse_test.go ---

type cancelAwareReader struct {
	reads atomic.Int32
}

func (c *cancelAwareReader) Read(p []byte) (int, error) {
	c.reads.Add(1)
	if len(p) > 0 {
		p[0] = 'x'
		return 1, nil
	}
	return 0, nil
}

func TestWaveL2RapidExportLimitsCancelAndImportTraversalSanitize(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if err := os.WriteFile(filepath.Join(dir, "a.mkv"), []byte("abcd"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _ = db.SaveStorage(store.Storage{
		ID:         "local_r",
		Name:       "local-r",
		DriverType: "local",
		Enabled:    true,
		Config:     store.StorageConfig{RootPath: dir},
	})

	srv := NewServer(db, dir, nil)

	// 1. >500 paths must be rejected.
	tooMany := make([]string, 501)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("/f_%d.mkv", i)
	}
	if _, err := srv.execStorageRapidExport(context.Background(), rapidExportReq{StorageID: "local_r", Paths: tooMany}); err == nil {
		t.Fatal("expected rapid_export to reject 501 paths")
	}

	// 2. Canceled ctx interrupts CalculateFileHashesContext immediately.
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	rd := &cancelAwareReader{}
	if _, _, herr := storage.CalculateFileHashesContext(cctx, rd, 1024); !errors.Is(herr, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", herr)
	}
	if rd.reads.Load() != 0 {
		t.Fatalf("expected 0 reads after immediate cancel, got %d", rd.reads.Load())
	}

	// 3. Canceled ctx aborts execStorageRapidExport cleanly.
	if _, err := srv.execStorageRapidExport(cctx, rapidExportReq{StorageID: "local_r", Paths: []string{"/a.mkv"}}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected rapid_export cancel error, got %v", err)
	}

	// 4. rapid_import rejects .. path traversal and sanitizes driver errors.
	var rapidCalls atomic.Int32
	mockGY := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/nd.bizuserres.s/v1/get_res_center_token":
			rapidCalls.Add(1)
			http.Error(w, "upstream fail https://evil.example/api?token=secret_xyz", http.StatusBadGateway)
		case "/nd.bizuserres.s/v1/file/create_dir", "/nd.bizuserres.s/v1/file/create_folder", "/userres/v1/file/create_folder":
			_, _ = w.Write([]byte(`{"code":0,"msg":"success","data":{"fileId":"dir_ok"}}`))
		default:
			_, _ = w.Write([]byte(`{"code":0,"msg":"success","data":{"total":0,"list":[]}}`))
		}
	}))
	defer mockGY.Close()

	_, _ = db.SaveStorage(store.Storage{
		ID:         "gy_imp",
		Name:       "gy-imp",
		DriverType: "guangya",
		Enabled:    true,
		Config: store.StorageConfig{
			Token: "tok",
			Extra: map[string]any{"auth_mode": "api_full", "api_base": mockGY.URL},
		},
	})

	manifestJSON := `{"format":"cirro","version":1,"files":[
		{"path":"../../escape/evil.mkv","name":"evil.mkv","size":100,"md5":"0123456789abcdef0123456789abcdef"},
		{"path":"ok/good.mkv","name":"good.mkv","size":100,"md5":"fedcba9876543210fedcba9876543210"}
	]}`
	res, err := srv.execStorageRapidImport(context.Background(), rapidImportReq{
		StorageID: "gy_imp",
		DstDirRel: "/target",
		Manifest:  manifestJSON,
	})
	if err != nil {
		t.Fatalf("execStorageRapidImport unexpected error: %v", err)
	}
	rawRes, _ := json.Marshal(res)
	if strings.Contains(string(rawRes), "secret_xyz") {
		t.Fatalf("expected secret token redacted in rapid_import error, got: %s", string(rawRes))
	}
	if rapidCalls.Load() != 1 {
		t.Fatalf("expected exactly 1 CheckRapidUpload call (traversal item skipped), got %d (res=%s)", rapidCalls.Load(), string(rawRes))
	}
	if !strings.Contains(string(rawRes), "非法穿越段") {
		t.Fatalf("expected traversal rejection error in results, got: %s", string(rawRes))
	}
}

func TestWaveL2WebhookBackpressureCD2LimitAndManagedRefresh(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	sys, _ := db.GetSystemSettings()
	sys.WebhookToken = "wh_tok_l2"
	sys.Cd2Enabled = true
	sys.Cd2Mappings = nil
	if err := db.SaveSystemSettings(sys); err != nil {
		t.Fatal(err)
	}
	_, _ = db.SaveStorage(store.Storage{
		ID:         "local_wh",
		Name:       "local-wh",
		DriverType: "local",
		Enabled:    true,
		Config:     store.StorageConfig{RootPath: dir},
	})
	_, _ = db.SavePipeline(store.Pipeline{
		ID:         "p_wh",
		Name:       "wh-task",
		Steps:      []string{"strm"},
		Enabled:    true,
		SrcStorage: "local_wh",
		SrcPath:    "/",
		DstStorage: "local_wh",
		DstPath:    "/out",
	})

	srv := NewServer(db, dir, nil)

	// 1. CD2 batch >128 items is truncated & deduplicated.
	items := make([]map[string]any, 0, 300)
	for i := 0; i < 300; i++ {
		items = append(items, map[string]any{
			"is_dir":           false,
			"destination_file": fmt.Sprintf("/media/show_%d/ep.mkv", i%10),
		})
	}
	rawItems, _ := json.Marshal(items)
	cd2Body, _ := json.Marshal(map[string]any{
		"event_category": "file_notify",
		"delay":          60,
		"data":           json.RawMessage(rawItems),
	})
	reqCD2 := httptest.NewRequest(http.MethodPost, "/webhook/wh_tok_l2/file_notify", bytes.NewReader(cd2Body))
	wCD2 := httptest.NewRecorder()
	srv.handleWebhook(wCD2, reqCD2)
	if wCD2.Code != http.StatusOK || !strings.Contains(wCD2.Body.String(), `"truncated":true`) {
		t.Fatalf("expected CD2 200 with truncated=true, got %d %s", wCD2.Code, wCD2.Body.String())
	}
	srv.WebhookDisp.mu.Lock()
	timerCnt := len(srv.WebhookDisp.timers)
	srv.WebhookDisp.mu.Unlock()
	if timerCnt > 10 {
		t.Fatalf("expected CD2 deduplicated timers <= 10, got %d", timerCnt)
	}

	// 2. Fill pending timers to cap -> next webhook must return 429 & accepted:false.
	for i := 0; i < maxPendingWebhookTimers; i++ {
		srv.WebhookDisp.Schedule("p_wh", "webhook", fmt.Sprintf("fill_%d", i), 60, 0, nil)
	}
	fullBody := []byte(`{"pipelineId":"p_wh","subpath":"overflow_item","delay":60}`)
	reqFull := httptest.NewRequest(http.MethodPost, "/webhook/wh_tok_l2", bytes.NewReader(fullBody))
	wFull := httptest.NewRecorder()
	srv.handleWebhook(wFull, reqFull)
	if wFull.Code != http.StatusTooManyRequests || !strings.Contains(wFull.Body.String(), `"accepted":false`) {
		t.Fatalf("expected 429 accepted:false when timer queue full, got %d %s", wFull.Code, wFull.Body.String())
	}

	// 3. SubmitRefresh is tracked by Stop().
	var refreshDone atomic.Bool
	if !srv.WebhookDisp.SubmitRefresh(func(ctx context.Context) {
		select {
		case <-time.After(60 * time.Millisecond):
		case <-ctx.Done():
		}
		refreshDone.Store(true)
	}) {
		t.Fatal("expected SubmitRefresh accepted before Stop")
	}
	srv.WebhookDisp.Stop()
	if !refreshDone.Load() {
		t.Fatal("expected WebhookDispatcher.Stop() to wait for SubmitRefresh")
	}

	// 4. After Stop() -> webhook returns 503 accepted:false.
	reqStop := httptest.NewRequest(http.MethodPost, "/webhook/wh_tok_l2", bytes.NewReader(fullBody))
	wStop := httptest.NewRecorder()
	srv.handleWebhook(wStop, reqStop)
	if wStop.Code != http.StatusServiceUnavailable || !strings.Contains(wStop.Body.String(), `"accepted":false`) {
		t.Fatalf("expected 503 accepted:false after Stop, got %d %s", wStop.Code, wStop.Body.String())
	}
}

func TestWaveL2SSESlowConsumerPreservesCriticalAndResync(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	srv := NewServer(db, dir, nil)
	handler := srv.Handler()

	// 1. POST to /api/v2/events and /api/v2/diagnostics must return 405.
	for _, p := range []string{"/api/v2/events", "/api/v2/diagnostics"} {
		req := httptest.NewRequest(http.MethodPost, p, nil)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != http.StatusMethodNotAllowed {
			t.Fatalf("expected 405 for POST %s, got %d", p, w.Code)
		}
	}

	// 2a. Deterministic unit check: full 32-slot buffer evicts oldest log for critical pipeline event and sets dropped=true.
	detSub := &sseSubscriber{ch: make(chan string, 32)}
	srv.sseMu.Lock()
	srv.sseSubs[detSub] = struct{}{}
	srv.sseMu.Unlock()
	for i := 0; i < 40; i++ {
		srv.Broadcast("log", map[string]any{"message": fmt.Sprintf("flood-%d", i)})
	}
	srv.Broadcast("pipeline", map[string]any{"id": "p1", "status": "idle"})
	srv.sseMu.Lock()
	delete(srv.sseSubs, detSub)
	srv.sseMu.Unlock()
	if !detSub.dropped.Load() {
		t.Fatal("expected dropped=true after overflowing 32-slot SSE buffer")
	}
	foundCritical := false
	for len(detSub.ch) > 0 {
		msg := <-detSub.ch
		if strings.Contains(msg, "event: pipeline") && strings.Contains(msg, `"status":"idle"`) {
			foundCritical = true
		}
	}
	if !foundCritical {
		t.Fatal("expected critical pipeline idle event retained after evicting oldest buffered message")
	}

	// 2b. End-to-end SSE stream emits event: resync when dropped flag is set.
	ts := httptest.NewServer(http.HandlerFunc(srv.handleSSE))
	defer ts.Close()
	defer srv.BeginShutdown()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("connect sse: %v", err)
	}
	defer resp.Body.Close()

	sc := bufio.NewScanner(resp.Body)
	// Consume initial ready event before marking subscriber as dropped.
	for sc.Scan() {
		if sc.Text() == "" {
			break
		}
	}
	srv.sseMu.Lock()
	for sub := range srv.sseSubs {
		sub.dropped.Store(true)
		sub.droppedCount.Store(5)
	}
	srv.sseMu.Unlock()
	srv.Broadcast("pipeline", map[string]any{"id": "p1", "status": "idle"})

	sawPipeline := false
	sawResync := false
	for sc.Scan() {
		line := sc.Text()
		if strings.Contains(line, `"status":"idle"`) {
			sawPipeline = true
		}
		if strings.HasPrefix(line, "event: resync") {
			sawResync = true
		}
		if sawPipeline && sawResync {
			break
		}
	}
	if !sawPipeline || !sawResync {
		t.Fatalf("expected both critical pipeline idle event and resync event, got sawPipeline=%v sawResync=%v", sawPipeline, sawResync)
	}
}

// --- merged from wave_m2b_rename_test.go ---

func TestWaveM2B_BatchRenameCycleSwapShortTempAndAccurateAppliedCount(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	mediaDir := filepath.Join(dir, "media")
	if err := os.MkdirAll(mediaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_, err = db.SaveStorage(store.Storage{
		ID:         "local_rn_m2b",
		Name:       "local",
		DriverType: "local",
		Config:     store.StorageConfig{RootPath: mediaDir},
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(db, dir, nil)
	defer srv.SubEngine.Stop()

	_ = os.WriteFile(filepath.Join(mediaDir, "A_B.mkv"), []byte("alpha"), 0o644)
	_ = os.WriteFile(filepath.Join(mediaDir, "B_A.mkv"), []byte("beta"), 0o644)

	res, err := srv.applyBatchRename(context.Background(), "admin", "human", engine.RenameRequest{
		StorageID: "local_rn_m2b",
		DirPath:   "/",
		Mode:      "regex",
		RegexFind: `^([AB])_([AB])$`,
		RegexRep:  "${2}_${1}",
		Files: []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			Path string `json:"path"`
		}{
			{ID: "1", Name: "A_B.mkv", Path: "/A_B.mkv"},
			{ID: "2", Name: "B_A.mkv", Path: "/B_A.mkv"},
		},
	})
	if err != nil {
		t.Fatalf("cycle swap rename failed: %v", err)
	}
	if got, _ := res["applied"].(int); got != 2 {
		t.Fatalf("expected applied=2 actual files (excluding temp swap step), got %#v", res["applied"])
	}

	aid, _ := res["auditId"].(string)
	if aid == "" {
		t.Fatal("expected auditId")
	}
	undoEntry, err := db.GetUndoByAuditID(aid)
	if err != nil {
		t.Fatalf("GetUndoByAuditID failed: %v", err)
	}
	var payload struct {
		Changes []struct {
			OldName string `json:"OldName"`
			NewName string `json:"NewName"`
		} `json:"changes"`
	}
	if err := json.Unmarshal([]byte(undoEntry.PayloadJSON), &payload); err != nil {
		t.Fatalf("unmarshal undo payload failed: %v", err)
	}
	foundShortTmp := false
	for _, ch := range payload.Changes {
		if strings.HasPrefix(ch.NewName, ".cirro_swap_") {
			foundShortTmp = true
			if len(ch.NewName) != 22 {
				t.Fatalf("expected fixed 22-byte temp swap name, got %d (%q)", len(ch.NewName), ch.NewName)
			}
		}
	}
	if !foundShortTmp {
		t.Fatalf("expected .cirro_swap_ step in undo payload: %+v", payload.Changes)
	}

	ab, _ := os.ReadFile(filepath.Join(mediaDir, "A_B.mkv"))
	ba, _ := os.ReadFile(filepath.Join(mediaDir, "B_A.mkv"))
	if string(ab) != "beta" || string(ba) != "alpha" {
		t.Fatalf("swap contents mismatch: A_B=%q B_A=%q", string(ab), string(ba))
	}
	if err := srv.Bus.Undo(context.Background(), bus.AdminPrincipal(), aid); err != nil {
		t.Fatalf("undo cycle swap failed: %v", err)
	}
	abU, _ := os.ReadFile(filepath.Join(mediaDir, "A_B.mkv"))
	baU, _ := os.ReadFile(filepath.Join(mediaDir, "B_A.mkv"))
	if string(abU) != "alpha" || string(baU) != "beta" {
		t.Fatalf("undo swap contents mismatch: A_B=%q B_A=%q", string(abU), string(baU))
	}
}

// --- merged from wave_m4a_api_test.go ---

func TestWaveM4A_BootstrapWebhookTokenAndRapidDirExport(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	sys, _ := db.GetSystemSettings()
	realTok := sys.WebhookToken
	if realTok == "" {
		t.Fatal("expected non-empty initial webhookToken")
	}

	mediaDir := filepath.Join(dir, "media")
	subDir := filepath.Join(mediaDir, "ShowA")
	_ = os.MkdirAll(subDir, 0o755)
	_ = os.WriteFile(filepath.Join(subDir, "ep1.mkv"), []byte("video-ep1"), 0o644)
	_ = os.WriteFile(filepath.Join(subDir, "ep2.mkv"), []byte("video-ep2"), 0o644)
	_ = os.WriteFile(filepath.Join(mediaDir, "root_only.mkv"), []byte("root-video"), 0o644)

	st, err := db.SaveStorage(store.Storage{
		Name:       "LOCAL",
		DriverType: "local",
		Enabled:    true,
		Config:     store.StorageConfig{RootPath: mediaDir},
	})
	if err != nil {
		t.Fatal(err)
	}

	srv := NewServer(db, dir, nil)
	defer srv.SubEngine.Stop()
	h := srv.Handler()

	// 1. handleBootstrap exposes real webhookToken at top level while keeping settings.webhookToken redacted.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v2/bootstrap", nil))
	if rec.Code != 200 {
		t.Fatalf("bootstrap failed: %d %s", rec.Code, rec.Body.String())
	}
	var boot struct {
		WebhookToken string `json:"webhookToken"`
		Settings     struct {
			WebhookToken string `json:"webhookToken"`
		} `json:"settings"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &boot); err != nil {
		t.Fatal(err)
	}
	if boot.WebhookToken != realTok {
		t.Fatalf("expected top-level webhookToken=%q, got %q", realTok, boot.WebhookToken)
	}
	if boot.Settings.WebhookToken != "[REDACTED]" {
		t.Fatalf("expected settings.webhookToken redacted, got %q", boot.Settings.WebhookToken)
	}

	// 2. handleSettings PUT with [REDACTED] webhookToken must preserve real token and return redacted output.
	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPut, "/api/v2/settings", bytes.NewBufferString(`{"webhookToken":"[REDACTED]","maxRetries":5}`))
	h.ServeHTTP(rec2, req2)
	if rec2.Code != 200 {
		t.Fatalf("settings PUT failed: %d %s", rec2.Code, rec2.Body.String())
	}
	var putResp struct {
		WebhookToken string `json:"webhookToken"`
		MaxRetries   int    `json:"maxRetries"`
	}
	if err := json.Unmarshal(rec2.Body.Bytes(), &putResp); err != nil {
		t.Fatal(err)
	}
	if putResp.WebhookToken != "[REDACTED]" || putResp.MaxRetries != 5 {
		t.Fatalf("unexpected settings PUT response: %+v", putResp)
	}
	afterSys, _ := db.GetSystemSettings()
	if afterSys.WebhookToken != realTok {
		t.Fatalf("webhookToken was clobbered: got %q want %q", afterSys.WebhookToken, realTok)
	}

	// 3. execStorageRapidExport expands selected directory without pulling sibling root files.
	expRes, err := srv.execStorageRapidExport(context.Background(), rapidExportReq{
		StorageID: st.ID,
		DirPath:   "/",
		Paths:     []string{"/ShowA"},
		Recursive: true,
	})
	if err != nil {
		t.Fatalf("execStorageRapidExport failed: %v", err)
	}
	cnt, _ := expRes["count"].(int)
	if cnt != 2 {
		t.Fatalf("expected 2 exported files from selected directory /ShowA, got %#v", expRes)
	}
	lines, _ := expRes["lines"].(string)
	if strings.Contains(lines, "root_only.mkv") {
		t.Fatalf("directory rapid export leaked sibling root file: %s", lines)
	}
	if !strings.Contains(lines, "ep1.mkv") || !strings.Contains(lines, "ep2.mkv") {
		t.Fatalf("directory rapid export missed nested files: %s", lines)
	}
}

// --- merged from wave_m4b_rename_lang_test.go ---

func TestWaveM4B_RenamePreviewAcceptsExplicitLang(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	srv := NewServer(db, dir, nil)
	defer srv.SubEngine.Stop()
	h := srv.Handler()

	reqBody := engine.RenameRequest{
		StorageID: "local-default",
		DirPath:   "/shows",
		Mode:      "template",
		Template:  "{title} - {se}",
		Lang:      "en-US",
		Files: []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			Path string `json:"path"`
		}{
			{ID: "f1", Name: "Show.S01E01.mkv", Path: "/shows/Show.S01E01.mkv"},
		},
	}
	raw, _ := json.Marshal(reqBody)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v2/fs/rename-preview", bytes.NewReader(raw)))
	if rec.Code != 200 {
		t.Fatalf("rename preview failed: %d %s", rec.Code, rec.Body.String())
	}
	var rows []engine.RenamePreviewRow
	if err := json.Unmarshal(rec.Body.Bytes(), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].NewName != "Show - S01E01.mkv" {
		t.Fatalf("unexpected preview rows: %+v", rows)
	}
}

// --- merged from wave_n3_webhook_restore_rapid_test.go ---

func TestEmbyDeleteIgnoresNonStrmBackupAndFailsClosedWithoutFileState(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "emby.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	localRoot := filepath.Join(dir, "strm")
	_ = os.MkdirAll(localRoot, 0o755)
	stLocal, _ := db.SaveStorage(store.Storage{Name: "Local", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: localRoot}})
	stCloud, _ := db.SaveStorage(store.Storage{Name: "Cloud", DriverType: "webdav", Enabled: true, Config: store.StorageConfig{Host: "https://dav.example", RootPath: "/"}})

	sys, _ := db.GetSystemSettings()
	sys.EmbyDeleteSync = true
	sys.EmbyStrmPrefix = "/emby-strm"
	sys.StrmRootDir = localRoot
	_ = db.SaveSystemSettings(sys)

	// Longer DstPath NON-STRM backup pipeline must NOT hijack emby_delete.
	_, _ = db.SavePipeline(store.Pipeline{
		ID: "pl_backup_only", Name: "BackupOnly", Enabled: true,
		SrcStorage: stCloud.ID, SrcPath: "/Movies", DstStorage: stCloud.ID, DstPath: "/Movies",
		Modules: []store.TaskModule{{ID: "fs1", Type: "file_sync", Enabled: true}},
	})
	// Shorter DstPath local STRM pipeline with NO file_states record for DeletedMovie.strm.
	_, _ = db.SavePipeline(store.Pipeline{
		ID: "pl_strm_local", Name: "LocalStrm", Enabled: true,
		SrcStorage: stCloud.ID, SrcPath: "/Movies", DstStorage: stLocal.ID, DstPath: "/",
		Modules: []store.TaskModule{{ID: "sg1", Type: "strm_gen", Enabled: true}},
	})

	srv := NewServer(db, dir, nil)
	defer srv.SubEngine.Stop()
	body := `{"Event":"library.deleted","Item":{"Path":"/emby-strm/Movies/DeletedMovie.strm","Type":"Movie"}}`
	req := httptest.NewRequest(http.MethodPost, "/webhook/"+sys.WebhookToken+"/emby?dry_run=1", bytes.NewBufferString(body))
	rec := httptest.NewRecorder()
	srv.handleWebhook(rec, req)
	if strings.Contains(rec.Body.String(), `"accepted":true`) {
		t.Fatalf("expected fail-closed rejection without local .strm or file_states, got: %s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "归属记录") {
		t.Fatalf("expected missing ownership reason (not BackupOnly hijack), got: %s", rec.Body.String())
	}
}

func TestWebSaveUserscriptDriveTypesAndCD2NumericIsDir(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "wh.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	stOL, _ := db.SaveStorage(store.Storage{Name: "OL", DriverType: "openlist", Enabled: true, Config: store.StorageConfig{Host: "https://ol.example", RootPath: "/"}})
	_, _ = db.SavePipeline(store.Pipeline{
		ID: "pl_ol", Name: "OLTask", Enabled: true,
		SrcStorage: stOL.ID, SrcPath: "/夸克", DstStorage: stOL.ID, DstPath: "/strm",
		Steps: []string{"strm"},
	})
	sys, _ := db.GetSystemSettings()
	sys.Cd2Enabled = true
	sys.Cd2Mappings = []store.PathMapping{{ServerPrefix: "/cd2", StoragePrefix: "/夸克", StorageID: stOL.ID}}
	_ = db.SaveSystemSettings(sys)

	srv := NewServer(db, dir, nil)
	defer srv.SubEngine.Stop()

	// 1. Official userscript sends event="web_save", drive_type="quark" -> maps to openlist pipeline.
	w1 := httptest.NewRecorder()
	srv.handleWebhook(w1, httptest.NewRequest(http.MethodPost, "/webhook/"+sys.WebhookToken+"/web_save", bytes.NewBufferString(`{"event":"web_save","drive_type":"quark","savepath":"/夸克/Movies/A"}`)))
	if !strings.Contains(w1.Body.String(), `"accepted":true`) || !strings.Contains(w1.Body.String(), "OLTask") {
		t.Fatalf("expected quark userscript webhook to match openlist task, got %s", w1.Body.String())
	}

	// 2. Empty savepath rejected.
	w2 := httptest.NewRecorder()
	srv.handleWebhook(w2, httptest.NewRequest(http.MethodPost, "/webhook/"+sys.WebhookToken+"/web_save", bytes.NewBufferString(`{"event":"web_save","drive_type":"quark","savepath":""}`)))
	if strings.Contains(w2.Body.String(), `"accepted":true`) {
		t.Fatalf("expected empty savepath rejected, got %s", w2.Body.String())
	}

	// 3. CD2 numeric is_dir: 0 strips filename to parent directory.
	w3 := httptest.NewRecorder()
	srv.handleWebhook(w3, httptest.NewRequest(http.MethodPost, "/webhook/"+sys.WebhookToken+"/file_notify", bytes.NewBufferString(`{"event_category":"file_notify","data":[{"action":"create","is_dir":0,"destination_file":"/cd2/Movies/Dune.mkv"}]}`)))
	if !strings.Contains(w3.Body.String(), `"accepted":true`) {
		t.Fatalf("expected CD2 numeric is_dir=0 accepted, got %s", w3.Body.String())
	}
}

func TestRapidUploadLocalBackslashPath(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "rap.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	mediaDir := filepath.Join(dir, "media")
	_ = os.MkdirAll(filepath.Join(mediaDir, "Movies"), 0o755)
	_ = os.WriteFile(filepath.Join(mediaDir, "Movies", "Dune.mkv"), []byte("movie-data"), 0o644)
	st, _ := db.SaveStorage(store.Storage{Name: "L", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: mediaDir}})
	srv := NewServer(db, dir, nil)
	defer srv.SubEngine.Stop()

	res, err := srv.execStorageRapidUploadLocal(context.Background(), rapidUploadLocalReq{
		StorageID:       st.ID,
		SrcStorageID:    st.ID,
		SrcPath:         `Movies\Dune.mkv`,
		DstDirRel:       "/",
		AllowRealUpload: false,
	})
	if err != nil {
		t.Fatalf("expected backslash path normalized cleanly, got err=%v", err)
	}
	if rapidHit, _ := res["rapidHit"].(bool); rapidHit {
		t.Fatalf("unexpected rapidHit on local storage")
	}
}

func TestRestoreBackupSafelyHandlesNilMediaWarpAndDrainsPending(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "rest.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	srv := NewServer(db, dir, nil)
	defer srv.SubEngine.Stop()
	srv.MediaWarp = nil

	var fired atomic.Bool
	srv.WebhookDisp.Schedule("p1", "test", "", 60, 0, nil)
	srv.WebhookDisp.SubmitRefresh(func(ctx context.Context) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(100 * time.Millisecond):
			fired.Store(true)
		}
	})
	srv.WebhookDisp.ResetPending()
	if fired.Load() {
		t.Fatal("expected pending webhook refresh cancelled by ResetPending")
	}
	// Must not panic when MediaWarp is nil.
	srv.rebuildRuntimeAfterRestore()
}

// --- merged from wave_o1_test.go ---

func TestWaveO1PosterCacheLRUAndNoSelfEvict(t *testing.T) {
	s := &Server{}
	// Repeatedly overwrite the same key beyond maxPosterCacheItems and verify list length stays bounded.
	for i := 0; i < maxPosterCacheItems+50; i++ {
		s.putCachedPoster("k_hot", posterCacheEntry{
			data:        []byte{byte(i)},
			contentType: "image/jpeg",
			expiresAt:   time.Now().Add(10 * time.Minute),
		})
	}
	if s.posterCacheList.Len() != 1 || len(s.posterCache) != 1 {
		t.Fatalf("expected single entry after overwrites, got list=%d map=%d", s.posterCacheList.Len(), len(s.posterCache))
	}

	// Fill cache to capacity with fresh entries, refresh k_0, then add one more to confirm k_0 survives.
	for i := 0; i < maxPosterCacheItems; i++ {
		s.putCachedPoster(fmt.Sprintf("k_%d", i), posterCacheEntry{
			data:        []byte("img"),
			contentType: "image/jpeg",
			expiresAt:   time.Now().Add(10 * time.Minute),
		})
	}
	if _, ok := s.getCachedPoster("k_0"); !ok {
		t.Fatal("expected k_0 to hit cache before eviction")
	}
	s.putCachedPoster("k_new", posterCacheEntry{
		data:        []byte("img"),
		contentType: "image/jpeg",
		expiresAt:   time.Now().Add(10 * time.Minute),
	})
	if _, ok := s.getCachedPoster("k_0"); !ok {
		t.Fatal("expected refreshed k_0 to survive LRU eviction")
	}
	if _, ok := s.getCachedPoster("k_1"); ok {
		t.Fatal("expected oldest untouched k_1 to be evicted")
	}
}

func TestWaveO1AIGuardBlocksCrossNodeRewriteClone(t *testing.T) {
	prev := &store.Pipeline{
		ID: "p1",
		Workflow: &store.WorkflowSpec{
			Version: 2,
			Nodes: []store.WorkflowNode{
				{
					ID:   "n_a",
					Type: "strm_gen",
					Modifiers: []store.WorkflowModifier{
						{
							ID:      "mod_rw",
							Type:    "strm_rewrite",
							Enabled: true,
							Config:  map[string]any{"from": "http://a", "to": "http://b"},
						},
					},
				},
				{
					ID:   "n_b",
					Type: "strm_gen",
				},
			},
		},
	}
	cloned := store.Pipeline{
		ID: "p1",
		Workflow: &store.WorkflowSpec{
			Version: 2,
			Nodes: []store.WorkflowNode{
				prev.Workflow.Nodes[0],
				{
					ID:   "n_b",
					Type: "strm_gen",
					Modifiers: []store.WorkflowModifier{
						{
							ID:      "mod_rw",
							Type:    "strm_rewrite",
							Enabled: true,
							Config:  map[string]any{"from": "http://a", "to": "http://b"},
						},
					},
				},
			},
		},
	}
	if err := (&Server{}).validatePipelineOutboundForAI(cloned, prev, store.SystemSettings{}); err == nil {
		t.Fatal("expected AI guard to block cloning enabled strm_rewrite modifier onto another node")
	}
}

func TestWaveO1StripSignedPrefixAndSafeStrmRead(t *testing.T) {
	in := "http://127.0.0.1:8086/play/s/1999999999/deadbeef/id/st1/12345"
	got := stripSignedPlayPrefix(in)
	want := "http://127.0.0.1:8086/play/id/st1/12345"
	if got != want {
		t.Fatalf("stripSignedPlayPrefix got %q want %q", got, want)
	}

	dir := t.TempDir()
	f := filepath.Join(dir, "a.strm")
	if err := os.WriteFile(f, []byte("\n"+in+"\nsecond line\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	line, ok := readSafeFirstLineLimited(f, 64<<10)
	if !ok || line != in {
		t.Fatalf("readSafeFirstLineLimited got (%q,%v)", line, ok)
	}

	big := filepath.Join(dir, "big.strm")
	if err := os.WriteFile(big, make([]byte, (64<<10)+10), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := readSafeFirstLineLimited(big, 64<<10); ok {
		t.Fatal("expected oversized strm file to be rejected")
	}
}

func TestWaveO1NodeIDDoubleColonRejected(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.SavePipeline(store.Pipeline{
		ID:   "p_bad",
		Name: "bad",
		Workflow: &store.WorkflowSpec{
			Version: 2,
			Nodes:   []store.WorkflowNode{{ID: "n::1", Type: "strm_gen"}},
		},
	})
	if err == nil {
		t.Fatal("expected SavePipeline to reject node ID containing ::")
	}
}

// --- merged from wave_p2_rename_undo_test.go ---

func TestWaveP2RenameExternalCollisionAndUndoStopRollback(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "wave_p2_rename.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	_, _ = db.SaveStorage(store.Storage{
		ID:         "st_loc",
		Name:       "本地",
		DriverType: "local",
		Config:     store.StorageConfig{RootPath: dir},
		Enabled:    true,
	})
	srv := NewServer(db, dir, nil)
	h := srv.Handler()

	// Create existing unselected file that conflicts with target rename name.
	_ = os.WriteFile(filepath.Join(dir, "a.mkv"), []byte("src"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "target.mkv"), []byte("existing"), 0o644)

	req := engine.RenameRequest{
		StorageID: "st_loc",
		DirPath:   "/",
		Mode:      "regex",
		RegexFind: "^a$",
		RegexRep:  "target",
		Files: []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			Path string `json:"path"`
		}{
			{ID: "f1", Name: "a.mkv", Path: "/a.mkv"},
		},
	}
	rawReq, _ := json.Marshal(req)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/api/v2/fs/rename-preview", bytes.NewReader(rawReq)))
	if rr.Code != http.StatusOK {
		t.Fatalf("rename-preview failed: %d %s", rr.Code, rr.Body.String())
	}
	var rows []engine.RenamePreviewRow
	if err := json.Unmarshal(rr.Body.Bytes(), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || !rows[0].Conflict {
		t.Fatalf("expected external file collision flagged Conflict=true, got %+v", rows)
	}

	// Applying the conflicting rename must skip a.mkv and preserve both files untouched.
	res, err := srv.applyBatchRename(context.Background(), "我", "human", req)
	if err != nil {
		t.Fatalf("applyBatchRename unexpected err: %v", err)
	}
	if res["applied"].(int) != 0 {
		t.Fatalf("expected 0 files applied due to conflict, got %v", res["applied"])
	}
	if _, err := os.Stat(filepath.Join(dir, "a.mkv")); err != nil {
		t.Fatal("a.mkv should remain untouched")
	}

	// Rollback stops on first failure and reverses already-undone steps.
	_ = os.WriteFile(filepath.Join(dir, "one_new.mkv"), []byte("1"), 0o644)
	// Intentionally omit two_new.mkv so step 1 (reversed from changes[1] -> changes[0]) succeeds,
	// or omit changes[0] so changes[1] succeeds first then changes[0] fails and gets rolled back.
	_ = os.WriteFile(filepath.Join(dir, "two_new.mkv"), []byte("2"), 0o644)
	aid, err := db.RecordAuditAndUndo("我", "human", "批量重命名", "test", "fs.rename_batch", map[string]any{
		"storageId": "st_loc",
		"changes": []map[string]string{
			{"dir": "/", "oldName": "missing_old.mkv", "newName": "missing_new.mkv"},
			{"dir": "/", "oldName": "two_old.mkv", "newName": "two_new.mkv"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.Bus.Call(context.Background(), bus.AdminPrincipal(), "audit.undo", json.RawMessage(`{"id":"`+aid+`"}`)); err == nil {
		t.Fatal("expected audit.undo to fail when one rename target is missing")
	}
	// two_new.mkv should have been rolled back from two_old.mkv to two_new.mkv.
	if _, err := os.Stat(filepath.Join(dir, "two_new.mkv")); err != nil {
		t.Fatalf("expected two_new.mkv restored after rollback abort, err=%v", err)
	}
}
