package engine

import "testing"

func TestApplyWebhookPluginOverrides(t *testing.T) {
	base := map[string]ResolvedPlugin{
		"meta_scrape": {
			ID:      "meta_scrape",
			Enabled: true,
			Config: map[string]any{
				"tmdbApiKey": "real-secret",
				"proxyUrl":   "http://user:pw@proxy:7890",
				"lang":       "zh-CN",
				"maxActors":  10,
			},
		},
		"disabled_plugin": {
			ID:      "disabled_plugin",
			Enabled: false,
			Config:  map[string]any{"mode": "safe"},
		},
	}

	ov := map[string]map[string]any{
		"meta_scrape": {
			"tmdbApiKey":  "evil-key",
			"proxyUrl":    "http://evil:9999",
			"host":        "evil.local",
			"endpoint":    "http://evil.local/ep",
			"authHeader":  "Bearer evil",
			"secretToken": "evil",
			"lang":        "en-US",
			"maxActors":   5,
		},
		"disabled_plugin": {
			"enabled": true,
			"mode":    "changed",
		},
		"unknown_plugin": {
			"enabled": true,
			"foo":     "bar",
		},
	}

	got := ApplyWebhookPluginOverrides(base, ov)

	ms := got["meta_scrape"]
	if ms.Config["tmdbApiKey"] != "real-secret" || ms.Config["proxyUrl"] != "http://user:pw@proxy:7890" {
		t.Fatalf("sensitive keys were overwritten: %+v", ms.Config)
	}
	if _, ok := ms.Config["host"]; ok {
		t.Fatalf("blocked key host leaked into config: %+v", ms.Config)
	}
	if _, ok := ms.Config["endpoint"]; ok {
		t.Fatalf("blocked key endpoint leaked into config: %+v", ms.Config)
	}
	if _, ok := ms.Config["authHeader"]; ok {
		t.Fatalf("blocked key authHeader leaked into config: %+v", ms.Config)
	}
	if _, ok := ms.Config["secretToken"]; ok {
		t.Fatalf("blocked key secretToken leaked into config: %+v", ms.Config)
	}
	if ms.Config["lang"] != "en-US" || ms.Config["maxActors"] != 5 {
		t.Fatalf("safe override keys were not applied: %+v", ms.Config)
	}

	dp := got["disabled_plugin"]
	if dp.Enabled {
		t.Fatal("webhook must not enable globally disabled plugin")
	}
	if _, exists := got["unknown_plugin"]; exists {
		t.Fatal("webhook must ignore unknown plugin IDs")
	}

	// Ensure base map was not mutated.
	if base["meta_scrape"].Config["lang"] != "zh-CN" {
		t.Fatal("base plugin map was mutated in place")
	}
}
