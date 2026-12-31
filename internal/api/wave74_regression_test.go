package api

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

func newWave74TestServer(t *testing.T) *Server {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	srv := NewServerWithOptions(db, dir, nil, true)
	t.Cleanup(func() {
		srv.BeginShutdown()
		if srv.WebhookDisp != nil {
			srv.WebhookDisp.Stop()
		}
		if srv.Scheduler != nil {
			srv.Scheduler.Stop()
		}
		if srv.SubEngine != nil {
			srv.SubEngine.StopWithContext(context.Background())
		}
		if srv.MediaWarp != nil {
			srv.MediaWarp.Shutdown(context.Background())
		}
	})
	return srv
}

func TestWave74TestAIAllowsSwitchingToGlobalProxy(t *testing.T) {
	srv := newWave74TestServer(t)
	aiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}]}`))
	}))
	defer aiSrv.Close()

	sys, _ := srv.DB.GetSystemSettings()
	sys.ProxyURL = "http://127.0.0.1:1"
	sys.MetaAIBaseURL = aiSrv.URL + "/v1"
	sys.MetaAIAPIKey = "sk-saved-secret"
	sys.MetaAIUseProxy = false
	sys.MetaAIProxyURL = ""
	if err := srv.DB.SaveSystemSettings(sys); err != nil {
		t.Fatal(err)
	}

	// Switching to saved global proxy with redacted key must NOT fail with "修改代理地址后请填写新的 API 密钥".
	body, _ := json.Marshal(map[string]any{
		"baseUrl":  "http://%3Credacted%3E@example.invalid/v1",
		"apiKey":   "<redacted>",
		"useProxy": true,
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v2/settings/ai/test", bytes.NewReader(body))
	srv.handleSettingsTestAI(rec, req)
	if strings.Contains(rec.Body.String(), "修改代理地址后请填写新的 API 密钥") {
		t.Fatalf("unexpected proxy guard rejection when switching to saved global proxy: %s", rec.Body.String())
	}
}

func TestWave74AIGuardBlocksAIFallbackAndSyncWithoutClean(t *testing.T) {
	srv := newWave74TestServer(t)
	aiNoClean := bus.Principal{ID: "ai1", Name: "ai", Kind: "ai", Perms: []string{bus.PermRead, bus.PermConfig}}

	// 1. aiFallback and useAi must be blocked via plugins.update.
	if _, err := srv.Bus.Call(context.Background(), aiNoClean, "plugins.update", json.RawMessage(`{"id":"ext_zh","enabled":true,"config":{"aiFallback":true}}`)); err == nil {
		t.Fatal("expected AI plugins.update setting aiFallback=true to be rejected")
	}
	if _, err := srv.Bus.Call(context.Background(), aiNoClean, "plugins.update", json.RawMessage(`{"id":"ext_name","enabled":true,"config":{"useAi":true}}`)); err == nil {
		t.Fatal("expected AI plugins.update setting useAi=true to be rejected")
	}

	// 2. AI without PermClean cannot enable strm.updateMode=sync, backup.cleanEnabled, or disable safety.blockOnError.
	if _, err := srv.Bus.Call(context.Background(), aiNoClean, "pipeline.create", json.RawMessage(`{"name":"bad-sync","strm":{"updateMode":"sync"}}`)); err == nil {
		t.Fatal("expected AI without PermClean rejected when setting strm.updateMode=sync")
	}
	if _, err := srv.Bus.Call(context.Background(), aiNoClean, "pipeline.create", json.RawMessage(`{"name":"bad-clean","backup":{"cleanEnabled":true}}`)); err == nil {
		t.Fatal("expected AI without PermClean rejected when setting backup.cleanEnabled=true")
	}
	if _, err := srv.Bus.Call(context.Background(), aiNoClean, "pipeline.create", json.RawMessage(`{"name":"bad-safety","safety":{"override":true,"blockOnError":false}}`)); err == nil {
		t.Fatal("expected AI rejected when turning off safety.blockOnError")
	}
}

func TestWave74StorageSaveAIOmitExtraPreservesClientID(t *testing.T) {
	srv := newWave74TestServer(t)
	st := store.Storage{
		ID:         "gy_test",
		Name:       "光鸭测试",
		DriverType: "guangya",
		Enabled:    true,
		Config: store.StorageConfig{
			Extra: map[string]any{
				"client_id": "cid_keep",
				"device_id": "did_keep",
				"platform":  "web",
			},
		},
	}
	if _, err := srv.DB.SaveStorage(st); err != nil {
		t.Fatal(err)
	}
	aiCfg := bus.Principal{ID: "ai2", Name: "ai", Kind: "ai", Perms: []string{bus.PermRead, bus.PermConfig}}
	if _, err := srv.Bus.Call(context.Background(), aiCfg, "storage.save", json.RawMessage(`{"id":"gy_test","name":"光鸭改名","type":"guangya","enabled":true,"config":{}}`)); err != nil {
		t.Fatalf("storage.save unexpected err: %v", err)
	}
	got, err := srv.DB.GetStorage("gy_test", true)
	if err != nil {
		t.Fatal(err)
	}
	if got.Config.Extra["client_id"] != "cid_keep" || got.Config.Extra["device_id"] != "did_keep" {
		t.Fatalf("expected extra metadata preserved, got %#v", got.Config.Extra)
	}
}

func TestWave74PluginUpdateValidatesEndpoints(t *testing.T) {
	srv := newWave74TestServer(t)
	badCases := []struct {
		id   string
		body string
	}{
		{"ext_zh", `{"enabled":true,"config":{"aiBaseUrl":"http://169.254.169.254/latest/meta-data"}}`},
		{"ext_src_tg", `{"enabled":true,"config":{"tgBridgeUrl":"http://169.254.169.254:8080"}}`},
		{"ext_src_seedhub", `{"enabled":true,"config":{"proxyUrl":"ftp://127.0.0.1:7890"}}`},
	}
	for _, tc := range badCases {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPut, "/api/v2/plugins/"+tc.id, strings.NewReader(tc.body))
		srv.handlePluginUpdate(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for %s %s, got %d body=%s", tc.id, tc.body, rec.Code, rec.Body.String())
		}
	}
}

func TestWave74MediaWarpRejectsMetadataUpstreamAndBadCacheDir(t *testing.T) {
	cur := store.DefaultMediaWarpSettings()
	if _, err := mergeMediaWarpPatch(cur, json.RawMessage(`{"proxyUpstream":"http://169.254.169.254/latest"}`), true); err == nil {
		t.Fatal("expected mergeMediaWarpPatch to block cloud metadata upstream")
	}
	if _, err := mergeMediaWarpPatch(cur, json.RawMessage(`{"proxyInstances":[{"id":"i1","name":"n","enabled":true,"port":8097,"upstream":"http://metadata.google.internal"}]}`), true); err == nil {
		t.Fatal("expected mergeMediaWarpPatch to block metadata instance upstream")
	}
	dataDir := t.TempDir()
	if err := validateMediaWarpCacheDir("../escape", dataDir); err == nil {
		t.Fatal("expected traversal cacheDir rejected")
	}
	if err := validateMediaWarpCacheDir(dataDir, dataDir); err == nil {
		t.Fatal("expected dataDir root as cacheDir rejected")
	}
	if err := validateMediaWarpCacheDir(filepath.Join(dataDir, "mw-cache"), dataDir); err != nil {
		t.Fatalf("expected valid subdir cacheDir allowed, got %v", err)
	}
}
