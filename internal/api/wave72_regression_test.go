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

func TestWave72AIGuardBlocksEmptyPluginAndStorageExtraBypass(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	srv := NewServerWithOptions(db, dir, nil, true)
	defer func() {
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
		if srv.Runner != nil {
			srv.Runner.Shutdown(context.Background())
		}
	}()

	// Seed ext_rewrite rule and pan123 storage with share_mode=disabled.
	if err := db.SavePlugin("ext_rewrite", true, map[string]any{"from": "a.example", "to": "b.example", "regex": false}); err != nil {
		t.Fatal(err)
	}
	st, err := db.SaveStorage(store.Storage{
		ID:         "st_w72",
		Name:       "123 Test",
		DriverType: "pan123",
		Config: store.StorageConfig{
			Host:     "https://yun.123pan.com",
			Username: "13800138000",
			Extra:    map[string]any{"share_mode": "disabled"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	aiPrincipal := bus.Principal{Name: "ai-test", Kind: "mcp", Perms: []string{bus.PermRead, bus.PermConfig}}

	// 1. AI calling plugins.update with empty config must NOT clear ext_rewrite from/to.
	rawPlug, _ := json.Marshal(map[string]any{"id": "ext_rewrite", "enabled": true, "config": map[string]any{}})
	if _, err := srv.Bus.Call(context.Background(), aiPrincipal, "plugins.update", rawPlug); err != nil {
		t.Fatalf("plugins.update empty config unexpected err: %v", err)
	}
	plugs, _ := db.ListPlugins()
	for _, pl := range plugs {
		if pl.ID == "ext_rewrite" {
			if pl.Config["from"] != "a.example" || pl.Config["to"] != "b.example" {
				t.Fatalf("AI empty config wiped ext_rewrite: %+v", pl.Config)
			}
		}
	}

	// 2. AI calling storage.save omitting extra must preserve share_mode=disabled and redact username.
	rawSt, _ := json.Marshal(map[string]any{
		"id":     st.ID,
		"name":   "123 Renamed",
		"type":   "pan123",
		"config": map[string]any{"host": "https://yun.123pan.com"},
	})
	res, err := srv.Bus.Call(context.Background(), aiPrincipal, "storage.save", rawSt)
	if err != nil {
		t.Fatalf("storage.save unexpected err: %v", err)
	}
	saved, ok := res.(store.Storage)
	if !ok {
		t.Fatalf("expected store.Storage, got %T", res)
	}
	if saved.Config.Username != "" {
		t.Fatalf("expected username redacted for AI, got %q", saved.Config.Username)
	}
	reloaded, err := db.GetStorage(st.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Config.Extra["share_mode"] != "disabled" {
		t.Fatalf("AI omitting extra wiped share_mode: %+v", reloaded.Config.Extra)
	}
}

func TestWave72TestAIBlocksReusingKeyOnProxyChange(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	sys, _ := db.GetSystemSettings()
	sys.MetaAIBaseURL = "https://api.openai.com/v1"
	sys.MetaAIAPIKey = "sk-saved-key"
	sys.MetaAIProxyURL = "http://127.0.0.1:7890"
	sys.MetaAIUseProxy = false
	if err := db.SaveSystemSettings(sys); err != nil {
		t.Fatal(err)
	}

	srv := NewServerWithOptions(db, dir, nil, true)
	defer func() {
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
		if srv.Runner != nil {
			srv.Runner.Shutdown(context.Background())
		}
	}()

	body, _ := json.Marshal(map[string]any{
		"baseUrl":  "https://api.openai.com/v1",
		"proxyUrl": "http://127.0.0.1:9999",
		"useProxy": false,
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v2/settings/ai/test", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	var out struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if out.OK || out.Error == "" {
		t.Fatalf("expected proxy change to reject reusing saved API key, got %+v", out)
	}
}
