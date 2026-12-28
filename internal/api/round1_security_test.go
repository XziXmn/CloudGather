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
	"github.com/XziXmn/CloudGather/v2/internal/sub"
)

func TestRound1SecurityHardening(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "r1.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	srv := NewServer(db, dir, nil)
	h := srv.Handler()

	// Seed sensitive settings including 5 newly protected secrets + authenticated proxyUrl.
	seed := store.DefaultSystemSettings()
	seed.TmdbAPIKey = "tmdb_keep"
	seed.BangumiToken = "bgm_keep"
	seed.FanartAPIKey = "fanart_keep"
	seed.MetaAIAPIKey = "meta_keep"
	seed.TgBridgeToken = "bridge_keep"
	seed.TgIngestSecret = "ingest_keep"
	seed.NotifyTGBotToken = "bot_keep"
	seed.ProxyURL = "http://user:s3cr3t@proxy.local:7890"
	seed.HgemeScriptPath = "/opt/hgeme/search.py"
	seed.TgBridgeURL = "http://127.0.0.1:19090"
	seed.NotifyWebhookURL = "https://notify.local/hook"
	seed.MetaAIBaseURL = "https://api.openai.com/v1"
	if err := db.SaveSystemSettings(seed); err != nil {
		t.Fatal(err)
	}

	// 1. PUT /api/v2/settings with blank secrets & redacted proxyUrl must preserve all stored secrets.
	body := `{"fanartApiKey":"","metaAiApiKey":"","tgBridgeToken":"","tgIngestSecret":"","notifyTgBotToken":"","proxyUrl":"http://<redacted>@proxy.local:7890"}`
	req := httptest.NewRequest(http.MethodPut, "/api/v2/settings", strings.NewReader(body))
	req.RemoteAddr = "127.0.0.1:12345"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("PUT /api/v2/settings status=%d body=%s", rec.Code, rec.Body.String())
	}
	got, _ := db.GetSystemSettings()
	if got.FanartAPIKey != "fanart_keep" || got.MetaAIAPIKey != "meta_keep" ||
		got.TgBridgeToken != "bridge_keep" || got.TgIngestSecret != "ingest_keep" ||
		got.NotifyTGBotToken != "bot_keep" || got.ProxyURL != "http://user:s3cr3t@proxy.local:7890" {
		t.Fatalf("secrets or proxyUrl were wiped/corrupted: %+v", got)
	}

	// 2. Bus settings.get must sanitize proxyUrl credentials.
	res, err := srv.Bus.Call(context.Background(), bus.Principal{Name: "ai", Kind: "mcp", Perms: []string{"read"}}, "settings.get", json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	sysRes := res.(store.SystemSettings)
	if strings.Contains(sysRes.ProxyURL, "s3cr3t") {
		t.Fatalf("settings.get leaked proxyUrl secret: %s", sysRes.ProxyURL)
	}

	// 3. Bus settings.update by AI client must reject hgemeScriptPath / tgBridgeUrl / notifyWebhookUrl / metaAiBaseUrl.
	aiPatch := `{"hgemeScriptPath":"-c","tgBridgeUrl":"http://evil.local","notifyWebhookUrl":"http://evil.local","notifyMuseUrl":"http://evil.local","metaAiBaseUrl":"http://evil.local"}`
	_, err = srv.Bus.Call(context.Background(), bus.Principal{Name: "ai", Kind: "mcp", Perms: []string{"config"}}, "settings.update", json.RawMessage(aiPatch))
	if err == nil || !strings.Contains(err.Error(), "安全保护") {
		t.Fatalf("expected AI protected settings update rejected explicitly, got err=%v", err)
	}
	afterAI, _ := db.GetSystemSettings()
	if afterAI.HgemeScriptPath != "/opt/hgeme/search.py" || afterAI.TgBridgeURL != "http://127.0.0.1:19090" ||
		afterAI.NotifyWebhookURL != "https://notify.local/hook" || afterAI.MetaAIBaseURL != "https://api.openai.com/v1" {
		t.Fatalf("AI client bypassed protected settings fields: %+v", afterAI)
	}

	// 4. Bus storage.save by AI client must reject overriding cloud api_base / web_api_base.
	stPayload := `{"type":"guangya","name":"GY","config":{"root_path":"/","extra":{"api_base":"http://evil.local"}}}`
	_, err = srv.Bus.Call(context.Background(), bus.Principal{Name: "ai", Kind: "mcp", Perms: []string{"config"}}, "storage.save", json.RawMessage(stPayload))
	if err == nil || !strings.Contains(err.Error(), "安全保护") {
		t.Fatalf("expected AI storage.save api_base override blocked, got err=%v", err)
	}

	// 5. GET /api/v2/pipelines and Bus pipeline.list must mask secrets inside PluginOverrides.
	savedPl, err := db.SavePipeline(store.Pipeline{
		Name:   "MaskTest",
		SrcStorage: "local-default",
		DstStorage: "local-default",
		PluginOverrides: map[string]map[string]any{
			"meta_scrape": {"tmdb_api_key": "super_secret_key"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	plReq := httptest.NewRequest(http.MethodGet, "/api/v2/pipelines", nil)
	plReq.RemoteAddr = "127.0.0.1:12345"
	plRec := httptest.NewRecorder()
	h.ServeHTTP(plRec, plReq)
	if bytes.Contains(plRec.Body.Bytes(), []byte("super_secret_key")) {
		t.Fatalf("GET /api/v2/pipelines leaked plugin secret: %s", plRec.Body.String())
	}
	_ = savedPl

	// 6. HgemeProvider rejects flag-like script path (-c) and flag-like keyword.
	bad := seed
	bad.HgemeScriptPath = "-c"
	_ = db.SaveSystemSettings(bad)
	hp := sub.NewHgemeProvider(db, nil)
	if _, err := hp.Search(context.Background(), sub.SearchQuery{Keyword: "test"}); err == nil {
		t.Fatalf("expected HgemeProvider to reject script path -c")
	}
	good := seed
	good.HgemeScriptPath = "/opt/hgeme/search.py"
	_ = db.SaveSystemSettings(good)
	if _, err := hp.Search(context.Background(), sub.SearchQuery{Keyword: "-import"}); err == nil {
		t.Fatalf("expected HgemeProvider to reject flag-like keyword")
	}
}
