package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWave78HandleSettingsClearsAIKeyOnOriginChangeAndClear(t *testing.T) {
	srv := newWave74TestServer(t)
	sys := store.DefaultSystemSettings()
	sys.MetaAIBaseURL = "https://a.openai.test/v1"
	sys.MetaAIAPIKey = "sk-real-secret"
	if err := srv.DB.SaveSystemSettings(sys); err != nil {
		t.Fatal(err)
	}

	// Change origin via HTTP handleSettings without sending a new API key.
	body1, _ := json.Marshal(map[string]any{"metaAiBaseUrl": "https://b.evil.test/v1"})
	rec1 := httptest.NewRecorder()
	srv.handleSettings(rec1, httptest.NewRequest(http.MethodPut, "/api/v2/settings", bytes.NewReader(body1)))
	if rec1.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec1.Code, rec1.Body.String())
	}
	got1, _ := srv.DB.GetSystemSettings()
	if got1.MetaAIAPIKey != "" {
		t.Fatalf("expected MetaAIAPIKey cleared on HTTP origin change, got %q", got1.MetaAIAPIKey)
	}

	// Set again then verify GET returns hasMetaAiKey=true, then clear URL to "".
	got1.MetaAIAPIKey = "sk-second-secret"
	if err := srv.DB.SaveSystemSettings(got1); err != nil {
		t.Fatal(err)
	}
	recGet := httptest.NewRecorder()
	srv.handleSettings(recGet, httptest.NewRequest(http.MethodGet, "/api/v2/settings", nil))
	if recGet.Code != http.StatusOK {
		t.Fatalf("expected GET 200, got %d: %s", recGet.Code, recGet.Body.String())
	}
	var getResp struct {
		HasMetaAIKey bool `json:"hasMetaAiKey"`
	}
	if err := json.Unmarshal(recGet.Body.Bytes(), &getResp); err != nil || !getResp.HasMetaAIKey {
		t.Fatalf("expected GET hasMetaAiKey=true, got err=%v body=%s", err, recGet.Body.String())
	}
	var put1Resp struct {
		HasMetaAIKey *bool `json:"hasMetaAiKey"`
	}
	if err := json.Unmarshal(rec1.Body.Bytes(), &put1Resp); err != nil || put1Resp.HasMetaAIKey == nil || *put1Resp.HasMetaAIKey {
		t.Fatalf("expected PUT origin-change hasMetaAiKey=false, got err=%v body=%s", err, rec1.Body.String())
	}
	body2, _ := json.Marshal(map[string]any{"metaAiBaseUrl": ""})
	rec2 := httptest.NewRecorder()
	srv.handleSettings(rec2, httptest.NewRequest(http.MethodPut, "/api/v2/settings", bytes.NewReader(body2)))
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec2.Code, rec2.Body.String())
	}
	var put2Resp struct {
		HasMetaAIKey *bool `json:"hasMetaAiKey"`
	}
	if err := json.Unmarshal(rec2.Body.Bytes(), &put2Resp); err != nil || put2Resp.HasMetaAIKey == nil || *put2Resp.HasMetaAIKey {
		t.Fatalf("expected PUT clear hasMetaAiKey=false, got err=%v body=%s", err, rec2.Body.String())
	}
	got2, _ := srv.DB.GetSystemSettings()
	if got2.MetaAIAPIKey != "" {
		t.Fatalf("expected MetaAIAPIKey cleared when base URL cleared, got %q", got2.MetaAIAPIKey)
	}
}

func TestWave78AIGuardBlocksDisablingOverrideToRelaxStrictSafety(t *testing.T) {
	sys := store.DefaultSystemSettings()
	sys.DefaultBlockOnError = true
	sys.DefaultBlockFlatConflict = true
	sys.DefaultMaxDeletePct = 30
	sys.DefaultMinFileCount = 100
	sys.DefaultGraceRuns = 3

	prevStrict := &store.Pipeline{
		Name: "strict-task",
		Safety: store.SafetyOptions{
			Override:          true,
			BlockOnError:      true,
			BlockFlatConflict: true,
			MaxDeletePct:      5,
			MinFileCount:      200,
			GraceRuns:         10,
		},
	}
	relaxByClearingOverride := store.Pipeline{
		Name:   "strict-task",
		Safety: store.SafetyOptions{Override: false},
	}
	if err := validatePipelineSafetyAndCleanForAI(relaxByClearingOverride, prevStrict, sys, true); err == nil {
		t.Fatal("expected AI disabling safety.override on strict task to be rejected")
	}

	disableMaxDeletePct := store.Pipeline{
		Name: "strict-task",
		Safety: store.SafetyOptions{
			Override:          true,
			BlockOnError:      true,
			BlockFlatConflict: true,
			MaxDeletePct:      0,
			MinFileCount:      200,
			GraceRuns:         10,
		},
	}
	if err := validatePipelineSafetyAndCleanForAI(disableMaxDeletePct, prevStrict, sys, true); err == nil {
		t.Fatal("expected AI setting safety.maxDeletePct=0 to be rejected")
	}

	// Also verify []string compatibility in validateSafeMapForAI.
	if err := validateSafeMapForAI(
		map[string]any{"webhook_urls": []any{"https://a.example/hook"}},
		map[string]any{"webhook_urls": []string{"https://a.example/hook"}},
		"插件配置",
	); err != nil {
		t.Fatalf("expected identical []string prev webhook_urls to be allowed, got %v", err)
	}
}

func TestWave78ResolveMediaWarpPatchServersBackfillsNewInstance(t *testing.T) {
	ms := store.MediaServer{
		ID:   "ms_auth",
		Name: "emby-auth",
		Type: "emby",
		Host: "http://admin:secret@192.168.31.160:8096",
	}
	masked := store.SanitizeURLSecrets(ms.Host)
	raw, _ := json.Marshal(map[string]any{
		"proxyInstances": []map[string]any{
			{
				"id":            "new_inst",
				"name":          "new",
				"enabled":       true,
				"port":          8099,
				"mediaServerId": ms.ID,
				"upstream":      masked,
			},
		},
	})
	resolved := resolveMediaWarpPatchServers(raw, []store.MediaServer{ms})
	merged, err := mergeMediaWarpPatch(store.DefaultMediaWarpSettings(), resolved, true)
	if err != nil {
		t.Fatalf("expected new instance bound to credentialed MediaServer to succeed, got %v", err)
	}
	if len(merged.ProxyInstances) != 1 || merged.ProxyInstances[0].Upstream != ms.Host {
		t.Fatalf("expected upstream backfilled to real ms.Host, got %+v", merged.ProxyInstances)
	}
	_ = context.Background()
}
