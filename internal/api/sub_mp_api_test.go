package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/bus"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestPhase2SubscriptionMPAPIsAndPosterProxySSRF(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "p2_api.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	_, _ = db.SaveStorage(store.Storage{ID: "st_1", Name: "主盘", DriverType: "local", RootPath: dir, Enabled: true})
	srv := NewServer(db, dir, nil)
	h := srv.Handler()

	// 1. Verify all new MCP tools registered cleanly & read-only AI blocked from mutations.
	admin := bus.Principal{ID: "u1", Name: "管理员", Kind: "user", Perms: []string{bus.PermRead, bus.PermRun, bus.PermConfig, bus.PermClean}}
	readAI := bus.Principal{ID: "ai_ro", Name: "只读AI", Kind: "ai", Perms: []string{bus.PermRead}}
	newOps := []string{
		"sub.reset", "sub.complete", "sub.batch",
		"sub.history.list", "sub.history.delete", "sub.history.resubscribe",
		"sub.defaults.get", "sub.defaults.save",
		"sub.rules.list", "sub.rules.save", "sub.rules.delete", "sub.rules.test",
		"sub.providers.list", "sub.tmdb.episode_groups",
	}
	busSet := map[string]bool{}
	for _, op := range srv.Bus.List() {
		busSet[op.ID] = true
	}
	for _, id := range newOps {
		if !busSet[id] {
			t.Fatalf("missing Bus op: %s", id)
		}
	}
	if _, err := srv.Bus.Call(context.Background(), readAI, "sub.batch", json.RawMessage(`{"ids":["x"],"action":"delete"}`)); err == nil {
		t.Fatalf("read-only AI must be denied sub.batch")
	}

	// 2. DefaultSubscribeConfigs applied on sub.create for omitted fields.
	_, err = srv.Bus.Call(context.Background(), admin, "sub.defaults.save", json.RawMessage(`{"tv":{"minQuality":"4k","zhOnly":true,"filterGroupIds":["rg_4k_zh"],"searchIntervalHours":12}}`))
	if err != nil {
		t.Fatalf("sub.defaults.save failed: %v", err)
	}
	createdAny, err := srv.Bus.Call(context.Background(), admin, "sub.create", json.RawMessage(`{"id":"sub_def","title":"默认继承剧","mediaType":"tv","primaryStorageId":"st_1","primaryDstPath":"/tv/def"}`))
	if err != nil {
		t.Fatalf("sub.create failed: %v", err)
	}
	subDef := createdAny.(map[string]any)["subscription"].(store.Subscription)
	if subDef.MinQuality != "4k" || subDef.SearchIntervalHours != 12 || len(subDef.FilterGroupIDs) != 1 || subDef.FilterGroupIDs[0] != "rg_4k_zh" {
		t.Fatalf("defaults not merged properly: %+v", subDef)
	}

	// 3. Rule group CRUD + live test endpoint.
	recTest := httptest.NewRecorder()
	reqTest := httptest.NewRequest(http.MethodPost, "/api/v2/subscriptions/rule-groups/test", bytes.NewBufferString(`{"title":"Dune.2024.2160p.WEB-DL.中字.mkv","groupIds":["rg_4k_zh"]}`))
	reqTest.Header.Set("Content-Type", "application/json")
	h.ServeHTTP(recTest, reqTest)
	if recTest.Code != http.StatusOK {
		t.Fatalf("rule-groups/test failed: %d %s", recTest.Code, recTest.Body.String())
	}
	var testResp map[string]any
	_ = json.Unmarshal(recTest.Body.Bytes(), &testResp)
	if testResp["matched"] != true || testResp["priority"].(float64) != 100 {
		t.Fatalf("unexpected rule test output: %+v", testResp)
	}

	// 4. Invalid regex rejected by validation.
	if _, err := srv.Bus.Call(context.Background(), admin, "sub.create", json.RawMessage(`{"id":"sub_bad_re","title":"BadRe","primaryStorageId":"st_1","primaryDstPath":"/tv","includeRegex":"[unclosed"}`)); err == nil {
		t.Fatalf("expected invalid includeRegex rejection")
	}

	// 5. Reset + Batch + Archive (complete) + History + Resubscribe lifecycle.
	if _, err := srv.Bus.Call(context.Background(), admin, "sub.batch", json.RawMessage(`{"ids":["sub_def"],"action":"pause"}`)); err != nil {
		t.Fatalf("batch pause failed: %v", err)
	}
	if got, _ := db.GetSubscription("sub_def"); got.Status != "paused" {
		t.Fatalf("expected paused after batch, got %s", got.Status)
	}
	if _, err := srv.Bus.Call(context.Background(), admin, "sub.reset", json.RawMessage(`{"id":"sub_def"}`)); err != nil {
		t.Fatalf("sub.reset failed: %v", err)
	}
	compRes, err := srv.Bus.Call(context.Background(), admin, "sub.complete", json.RawMessage(`{"id":"sub_def","archiveRemove":true}`))
	if err != nil {
		t.Fatalf("sub.complete failed: %v", err)
	}
	hist := compRes.(map[string]any)["history"].(store.SubscriptionHistory)
	if _, err := db.GetSubscription("sub_def"); err == nil {
		t.Fatalf("expected sub_def removed when archiveRemove=true")
	}
	resubAny, err := srv.Bus.Call(context.Background(), admin, "sub.history.resubscribe", json.RawMessage(`{"id":"`+hist.ID+`"}`))
	if err != nil {
		t.Fatalf("sub.history.resubscribe failed: %v", err)
	}
	resub := resubAny.(store.Subscription)
	if resub.Title != "默认继承剧" || resub.MinQuality != "4k" {
		t.Fatalf("resubscribed fields mismatch: %+v", resub)
	}

	// 6. Anti-SSRF poster-proxy blocks non-whitelist hosts and plain HTTP.
	for _, badURL := range []string{
		"http://image.tmdb.org/t/p/w500/a.jpg",
		"https://127.0.0.1:8086/api/v2/health",
		"https://evil.example.com/x.jpg",
		"file:///etc/passwd",
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v2/subscriptions/poster-proxy?url="+badURL, nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 SSRF block for %s, got %d", badURL, rec.Code)
		}
	}

	// 7. Providers list endpoint responds cleanly.
	recProv := httptest.NewRecorder()
	h.ServeHTTP(recProv, httptest.NewRequest(http.MethodGet, "/api/v2/subscriptions/providers", nil))
	if recProv.Code != http.StatusOK {
		t.Fatalf("providers list failed: %d", recProv.Code)
	}
}
