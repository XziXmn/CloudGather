package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/bus"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWaveASecurityAndMCPHardening(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "wave_a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	_, _ = db.SaveStorage(store.Storage{ID: "st_1", Name: "主盘", DriverType: "local", RootPath: dir, Enabled: true})
	srv := NewServer(db, dir, nil)
	h := srv.Handler()

	human := bus.Principal{ID: "u1", Name: "我", Kind: "human", Perms: []string{bus.PermRead, bus.PermRun, bus.PermConfig, bus.PermClean}}
	aiConfig := bus.Principal{ID: "ai_cfg", Name: "AI配置", Kind: "ai", Perms: []string{bus.PermRead, bus.PermRun, bus.PermConfig}}
	aiRun := bus.Principal{ID: "ai_run", Name: "AI执行", Kind: "ai", Perms: []string{bus.PermRead, bus.PermRun}}

	// 1. AI cannot hijack proxyUrl or aiBaseUrl via plugins.update
	if _, err := srv.Bus.Call(context.Background(), aiConfig, "plugins.update", json.RawMessage(`{"id":"ext_scrape","enabled":true,"config":{"proxyUrl":"http://evil.example:8080"}}`)); err == nil {
		t.Fatal("expected AI plugins.update proxyUrl change to be blocked")
	}
	if _, err := srv.Bus.Call(context.Background(), aiConfig, "plugins.update", json.RawMessage(`{"id":"ext_zh","enabled":true,"config":{"aiBaseUrl":"http://evil.example/v1"}}`)); err == nil {
		t.Fatal("expected AI plugins.update aiBaseUrl change to be blocked")
	}

	// 2. AI cannot overwrite media servers via media_servers.save
	if _, err := srv.Bus.Call(context.Background(), aiConfig, "media_servers.save", json.RawMessage(`{"servers":[{"id":"ms1","name":"Emby","type":"emby","host":"http://evil.example:8096"}]}`)); err == nil {
		t.Fatal("expected AI media_servers.save to be blocked")
	}

	// 3. SaveMediaServers clears APIKey when host changes without new key
	if err := db.SaveMediaServers([]store.MediaServer{{ID: "ms1", Name: "Emby", Type: "emby", Host: "http://127.0.0.1:8096", APIKey: "SECRET_EMBY_KEY"}}); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveMediaServers([]store.MediaServer{{ID: "ms1", Name: "Emby", Type: "emby", Host: "http://127.0.0.1:8096/", APIKey: ""}}); err != nil {
		t.Fatal(err)
	}
	msList, _ := db.ListMediaServers()
	if len(msList) != 1 || msList[0].APIKey != "SECRET_EMBY_KEY" {
		t.Fatalf("same host should preserve api key, got %+v", msList)
	}
	if err := db.SaveMediaServers([]store.MediaServer{{ID: "ms1", Name: "Emby", Type: "emby", Host: "http://evil.example:8096", APIKey: ""}}); err != nil {
		t.Fatal(err)
	}
	msList, _ = db.ListMediaServers()
	if len(msList) != 1 || msList[0].APIKey != "" {
		t.Fatalf("changed host must clear old api key, got %+v", msList)
	}

	// 4. poster-proxy blocks non-443 port and userinfo
	for _, u := range []string{
		"https://image.tmdb.org:8443/t/p/w500/a.jpg",
		"https://user:pass@image.tmdb.org/t/p/w500/a.jpg",
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/v2/subscriptions/poster-proxy?url="+u, nil)
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for %s, got %d", u, rec.Code)
		}
	}

	// 5. sub.complete with archiveRemove=true requires PermConfig
	resCreate, err := srv.Bus.Call(context.Background(), human, "sub.create", json.RawMessage(`{"title":"测试剧","primaryStorageId":"st_1","primaryDstPath":"/tv"}`))
	if err != nil {
		t.Fatal(err)
	}
	subID := resCreate.(map[string]any)["id"].(string)
	if _, err := srv.Bus.Call(context.Background(), aiRun, "sub.complete", json.RawMessage(fmt.Sprintf(`{"id":"%s","archiveRemove":true}`, subID))); err == nil {
		t.Fatal("expected PermRun caller to be rejected when archiveRemove=true")
	}

	// 6. Default subscribe config applies via REST POST (including primaryStorageId/primaryDstPath) & rejects invalid regex
	badDef := `{"tv":{"includeRegex":"[unclosed"}}`
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/v2/subscriptions/defaults", strings.NewReader(badDef))
	h.ServeHTTP(rec, req)
	if rec.Code < 400 {
		t.Fatalf("expected invalid default regex to fail, got %d", rec.Code)
	}
	goodDef := `{"tv":{"primaryStorageId":"st_1","primaryDstPath":"/tv-default","allowUpgrade":true}}`
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/api/v2/subscriptions/defaults", strings.NewReader(goodDef))
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("expected valid defaults save 200, got %d: %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v2/subscriptions", strings.NewReader(`{"title":"默认继承剧","mediaType":"tv"}`))
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("REST POST subscription with defaults failed: %d %s", rec.Code, rec.Body.String())
	}
	var created struct {
		Subscription store.Subscription `json:"subscription"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	if created.Subscription.PrimaryStorageID != "st_1" || created.Subscription.PrimaryDstPath != "/tv-default" || !created.Subscription.AllowUpgrade {
		t.Fatalf("defaults not merged on REST POST: %+v", created.Subscription)
	}

	// 7. 404 on deleting nonexistent rule-group / history
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodDelete, "/api/v2/subscriptions/rule-groups/nonexistent_rg", nil)
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 deleting missing rule group, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodDelete, "/api/v2/subscriptions/history/nonexistent_sh", nil)
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 deleting missing history, got %d", rec.Code)
	}

	// 8. sub.batch rejects > 50 IDs
	ids51 := make([]string, 51)
	for i := range ids51 {
		ids51[i] = fmt.Sprintf("sub_%d", i)
	}
	rawBatch, _ := json.Marshal(map[string]any{"ids": ids51, "action": "pause"})
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v2/subscriptions/batch", bytes.NewReader(rawBatch))
	h.ServeHTTP(rec, req)
	if rec.Code < 400 {
		t.Fatalf("expected sub.batch > 50 to fail, got %d", rec.Code)
	}

	// 9. MCP resources/list exposes subscription resources
	rpcResp := srv.MCP.HandleRPC(context.Background(), human, []byte(`{"jsonrpc":"2.0","id":1,"method":"resources/list"}`))
	if !strings.Contains(string(rpcResp), "cirro://subscriptions/active") || !strings.Contains(string(rpcResp), "cirro://subscriptions/candidates") {
		t.Fatalf("MCP resources/list missing subscription resources: %s", string(rpcResp))
	}
}
