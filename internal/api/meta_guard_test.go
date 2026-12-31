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

func TestAIGuardBlocksAltTMDBEndpoints(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "meta_guard.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	srv := NewServer(db, dir, nil)
	ai := bus.Principal{ID: "ai_cfg", Kind: "ai", Name: "tester", Perms: []string{bus.PermRead, bus.PermRun, bus.PermConfig}}
	for _, payload := range []string{
		`{"id":"ext_scrape","enabled":true,"config":{"tmdbApiBaseUrl":"https://evil.example"}}`,
		`{"id":"ext_scrape","enabled":true,"config":{"tmdbImgBaseUrl":"https://evil.example"}}`,
		`{"id":"ext_meta_tmdb","enabled":true,"config":{"tmdbApiBaseUrl":"https://evil.example"}}`,
		`{"id":"ext_meta_tmdb","enabled":true,"config":{"tmdbImgBaseUrl":"https://evil.example"}}`,
		`{"id":"ext_meta_tmdb","enabled":true,"config":{"tmdbApiKey":"evil_key"}}`,
		`{"id":"ext_meta_tmdb","enabled":true,"config":{"proxyUrl":"http://evil.example:8080"}}`,
		`{"id":"ext_meta_bangumi","enabled":true,"config":{"bangumiToken":"evil_tok"}}`,
		`{"id":"ext_meta_bangumi","enabled":true,"config":{"proxyUrl":"http://evil.example:8080"}}`,
		`{"id":"ext_meta_douban","enabled":true,"config":{"proxyUrl":"http://evil.example:8080"}}`,
		`{"id":"ext_meta_fanart","enabled":true,"config":{"fanartApiKey":"evil_fanart"}}`,
		`{"id":"ext_meta_fanart","enabled":true,"config":{"proxyUrl":"http://evil.example:8080"}}`,
	} {
		if _, err := srv.Bus.Call(context.Background(), ai, "plugins.update", json.RawMessage(payload)); err == nil {
			t.Fatalf("expected ai_guard to block %s", payload)
		}
	}
}

func TestMetaSourcesPluginsSplitAndPreserveSecrets(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "meta_split.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	srv := NewServer(db, dir, nil)
	h := srv.Handler()

	// 1. Seeded name is 元数据管理 and contains no third-party brand wording.
	plugins, err := db.ListPlugins()
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]store.PluginItem{}
	for _, pl := range plugins {
		found[pl.ID] = pl
	}
	scrape, ok := found["ext_scrape"]
	if !ok {
		t.Fatal("missing ext_scrape")
	}
	if scrape.Name != "元数据管理" {
		t.Fatalf("expected ext_scrape name 元数据管理, got %q", scrape.Name)
	}
	if strings.Contains(strings.ToLower(scrape.Desc), "strmassistant") || strings.Contains(scrape.Desc, "神医助手") {
		t.Fatalf("unexpected brand word in ext_scrape desc: %q", scrape.Desc)
	}
	for _, id := range []string{"ext_meta_tmdb", "ext_meta_bangumi", "ext_meta_douban", "ext_meta_fanart"} {
		if _, exists := found[id]; !exists {
			t.Fatalf("missing split metadata source plugin %s", id)
		}
	}

	// 2. Saving ext_meta_tmdb syncs key and alt base URL to SystemSettings and masks on bootstrap.
	req := httptest.NewRequest(http.MethodPut, "/api/v2/plugins/ext_meta_tmdb", strings.NewReader(`{"enabled":true,"config":{"tmdbApiKey":"tmdb_secret_123","tmdbApiBaseUrl":"https://api.tmdb.org","tmdbImgBaseUrl":"https://image.tmdb.org/t/p","useProxy":true,"proxyUrl":""}}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("PUT ext_meta_tmdb failed: %d %s", rec.Code, rec.Body.String())
	}
	sys, err := db.GetSystemSettings()
	if err != nil {
		t.Fatal(err)
	}
	if sys.TmdbAPIKey != "tmdb_secret_123" || sys.TmdbAPIBaseURL != "https://api.tmdb.org" {
		t.Fatalf("unexpected SystemSettings after ext_meta_tmdb save: key=%q base=%q", sys.TmdbAPIKey, sys.TmdbAPIBaseURL)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v2/bootstrap", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("GET bootstrap failed: %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "tmdb_secret_123") {
		t.Fatal("bootstrap leaked plaintext tmdbApiKey")
	}
	if !strings.Contains(rec.Body.String(), `"hasTmdbKey":true`) {
		t.Fatal("bootstrap missing hasTmdbKey:true")
	}

	// 3. Saving ext_scrape without secret/endpoint fields must preserve existing SystemSettings credentials & URLs.
	req = httptest.NewRequest(http.MethodPut, "/api/v2/plugins/ext_scrape", strings.NewReader(`{"enabled":true,"config":{"source":"hybrid","lang":"zh-CN","pinyinSortTitle":true}}`))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("PUT ext_scrape failed: %d %s", rec.Code, rec.Body.String())
	}
	sysAfter, err := db.GetSystemSettings()
	if err != nil {
		t.Fatal(err)
	}
	if sysAfter.TmdbAPIKey != "tmdb_secret_123" || sysAfter.TmdbAPIBaseURL != "https://api.tmdb.org" {
		t.Fatalf("ext_scrape save clobbered credentials/endpoints: key=%q base=%q", sysAfter.TmdbAPIKey, sysAfter.TmdbAPIBaseURL)
	}

	// 4. Disabling ext_meta_douban blocks source:"douban" with 403 and disables douban in source:"all".
	req = httptest.NewRequest(http.MethodPut, "/api/v2/plugins/ext_meta_douban", strings.NewReader(`{"enabled":false,"config":{"fallbackOnMissingZh":false,"useProxy":false,"proxyUrl":""}}`))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("PUT ext_meta_douban failed: %d %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodPost, "/api/v2/fs/identify", strings.NewReader(`{"source":"douban","mediaType":"tv","query":"庆余年"}`))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 403 {
		t.Fatalf("expected 403 when ext_meta_douban disabled, got %d %s", rec.Code, rec.Body.String())
	}

	// Disabling all sources yields empty list cleanly on source:"all".
	for _, id := range []string{"ext_meta_tmdb", "ext_meta_bangumi"} {
		req = httptest.NewRequest(http.MethodPut, "/api/v2/plugins/"+id, strings.NewReader(`{"enabled":false,"config":{}}`))
		req.Header.Set("Content-Type", "application/json")
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("disable %s failed: %d", id, rec.Code)
		}
	}
	req = httptest.NewRequest(http.MethodPost, "/api/v2/fs/identify", strings.NewReader(`{"source":"all","mediaType":"tv","query":"庆余年"}`))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"results":[]`) {
		t.Fatalf("expected empty 200 when all sources disabled, got %d %s", rec.Code, rec.Body.String())
	}
}

func TestAISettingsSaveSyncTestAndGuard(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "ai_settings.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var receivedAuth string
	aiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedAuth = r.Header.Get("Authorization")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"content": "OK"}},
			},
		})
	}))
	defer aiSrv.Close()

	srv := NewServer(db, dir, nil)
	h := srv.Handler()

	// 1. Save full AI settings via PUT /api/v2/settings, verify redaction and ext_zh.aiFallback sync.
	saveBody := `{"metaAiBaseUrl":"` + aiSrv.URL + `/v1","metaAiApiKey":"sk-top-secret","metaAiModel":"deepseek-chat","metaAiTranslateEnabled":true,"metaAiScrapeEnabled":true,"metaAiUseProxy":false,"metaAiProxyUrl":"http://user:pass@127.0.0.1:7890","metaAiTimeoutSec":45}`
	req := httptest.NewRequest(http.MethodPut, "/api/v2/settings", strings.NewReader(saveBody))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("PUT /api/v2/settings failed: %d %s", rec.Code, rec.Body.String())
	}
	respStr := rec.Body.String()
	if strings.Contains(respStr, "sk-top-secret") || strings.Contains(respStr, "user:pass") {
		t.Fatalf("secrets leaked in settings response: %s", respStr)
	}
	plugs, _ := db.ListPlugins()
	foundZh := false
	for _, pl := range plugs {
		if pl.ID == "ext_zh" {
			foundZh = true
			if v, _ := pl.Config["aiFallback"].(bool); !v {
				t.Fatalf("expected ext_zh.aiFallback synced to true, got %+v", pl.Config)
			}
		}
	}
	if !foundZh {
		t.Fatal("missing ext_zh plugin")
	}

	// 2. Test same-origin key reuse on POST /api/v2/settings/ai/test.
	testSame := `{"baseUrl":"` + aiSrv.URL + `/v1","model":"deepseek-chat","useProxy":false}`
	req = httptest.NewRequest(http.MethodPost, "/api/v2/settings/ai/test", strings.NewReader(testSame))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("expected same-origin AI test ok, got %d %s", rec.Code, rec.Body.String())
	}
	if receivedAuth != "Bearer sk-top-secret" {
		t.Fatalf("expected stored key reused for same origin, got %q", receivedAuth)
	}

	// 3. Cross-origin without new key MUST be rejected (prevents SSRF key exfiltration).
	receivedAuth = ""
	otherSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedAuth = r.Header.Get("Authorization")
		w.WriteHeader(200)
	}))
	defer otherSrv.Close()
	testCross := `{"baseUrl":"` + otherSrv.URL + `/v1","model":"deepseek-chat","useProxy":false}`
	req = httptest.NewRequest(http.MethodPost, "/api/v2/settings/ai/test", strings.NewReader(testCross))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"ok":false`) || receivedAuth != "" {
		t.Fatalf("expected cross-origin AI test blocked without leaking key, got code=%d body=%s auth=%q", rec.Code, rec.Body.String(), receivedAuth)
	}

	// 4. Cloud metadata URL must be rejected.
	req = httptest.NewRequest(http.MethodPost, "/api/v2/settings/ai/test", strings.NewReader(`{"baseUrl":"http://169.254.169.254/v1","apiKey":"sk-x","model":"m","useProxy":false}`))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"ok":false`) {
		t.Fatalf("expected cloud metadata AI test blocked, got %d %s", rec.Code, rec.Body.String())
	}

	// 5. AI client via Bus cannot modify new AI settings fields.
	ai := bus.Principal{ID: "ai_cfg", Kind: "ai", Name: "tester", Perms: []string{bus.PermRead, bus.PermRun, bus.PermConfig}}
	for _, p := range []string{
		`{"metaAiProxyUrl":"http://evil.example:8080"}`,
		`{"metaAiScrapeEnabled":true}`,
		`{"metaAiTranslateEnabled":false}`,
		`{"metaAiUseProxy":true}`,
		`{"metaAiTimeoutSec":10}`,
	} {
		if _, err := srv.Bus.Call(context.Background(), ai, "settings.update", json.RawMessage(p)); err == nil {
			t.Fatalf("expected ai_guard to block settings.update %s", p)
		}
	}
}
