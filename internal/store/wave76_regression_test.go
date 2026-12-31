package store

import (
	"path/filepath"
	"testing"
)

func TestWave76MergeRedactedURLSliceSameHostDistinctSecrets(t *testing.T) {
	prev := map[string]any{
		"webhookUrls": []any{
			"https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=AAA",
			"https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=BBB",
		},
	}
	masked := MaskExtra(prev)
	merged := MergeExtraSecretsRecursive(prev, masked)
	urls, ok := merged["webhookUrls"].([]any)
	if !ok || len(urls) != 2 {
		t.Fatalf("expected 2 webhook URLs, got %#v", merged["webhookUrls"])
	}
	if urls[0] != "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=AAA" || urls[1] != "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=BBB" {
		t.Fatalf("expected distinct secrets preserved on same host, got %#v", urls)
	}
}

func TestWave76StripRedactedExtraValuesCleansSlices(t *testing.T) {
	in := map[string]any{
		"webhookUrls": []any{"https://a.example/<redacted>", "https://b.example/ok"},
		"webhook_urls": []string{
			"https://c.example/%3Credacted%3E",
			"https://d.example/ok",
		},
	}
	out := stripRedactedExtraValues(in)
	if s1, ok := out["webhookUrls"].([]any); !ok || len(s1) != 1 || s1[0] != "https://b.example/ok" {
		t.Fatalf("expected dangling redacted element removed from []any, got %#v", out["webhookUrls"])
	}
	if s2, ok := out["webhook_urls"].([]string); !ok || len(s2) != 1 || s2[0] != "https://d.example/ok" {
		t.Fatalf("expected dangling redacted element removed from []string, got %#v", out["webhook_urls"])
	}
}

func TestWave76SavePluginClearsSecretsOnOriginChange(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// ext_zh: change MetaAIBaseURL origin without supplying a new key must clear old MetaAIAPIKey.
	if err := db.SavePlugin("ext_zh", true, map[string]any{
		"aiBaseUrl": "https://a.openai.test/v1",
		"aiApiKey":  "sk-old-ai-secret",
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.SavePlugin("ext_zh", true, map[string]any{
		"aiBaseUrl": "https://b.evil.test/v1",
		"aiApiKey":  "<redacted>",
	}); err != nil {
		t.Fatal(err)
	}
	sys, err := db.GetSystemSettings()
	if err != nil {
		t.Fatal(err)
	}
	if sys.MetaAIAPIKey != "" {
		t.Fatalf("expected MetaAIAPIKey cleared on origin change, got %q", sys.MetaAIAPIKey)
	}

	// ext_src_tg: change TgBridgeURL origin without supplying a new token must clear old TgBridgeToken.
	if err := db.SavePlugin("ext_src_tg", true, map[string]any{
		"tgBridgeUrl":   "http://192.168.31.10:8088",
		"tgBridgeToken": "old-tg-token",
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.SavePlugin("ext_src_tg", true, map[string]any{
		"tgBridgeUrl":   "http://192.168.31.20:8088",
		"tgBridgeToken": "<redacted>",
	}); err != nil {
		t.Fatal(err)
	}
	sys, err = db.GetSystemSettings()
	if err != nil {
		t.Fatal(err)
	}
	if sys.TgBridgeToken != "" {
		t.Fatalf("expected TgBridgeToken cleared on origin change, got %q", sys.TgBridgeToken)
	}
}
