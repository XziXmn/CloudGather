package store

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestWave74MergeExtraSecretsWebhookSliceAndNoEmptyMap(t *testing.T) {
	prev := map[string]any{
		"webhookUrls": []any{"https://a.example/secret1", "https://b.example/secret2"},
		"nestedPlain": map[string]any{"flag": "yes"},
		"nestedEmpty": map[string]any{},
		"proxyUrl":    "http://user:pass@127.0.0.1:7890",
	}
	// Removing first webhook while keeping second redacted + adding a new one must restore secret2 and drop unmatched redacted.
	cur := map[string]any{
		"webhookUrls": []any{
			SanitizeEndpointURL("https://b.example/secret2"),
			"https://c.example/new",
			"https://d.example/<redacted>",
		},
		"customProxyUrl": "http://%3Credacted%3E@proxy.example:8080",
	}
	merged := MergeExtraSecretsRecursive(prev, cur)
	urls, ok := merged["webhookUrls"].([]any)
	if !ok || len(urls) != 2 {
		t.Fatalf("expected 2 merged webhook URLs, got %#v", merged["webhookUrls"])
	}
	if urls[0] != "https://b.example/secret2" || urls[1] != "https://c.example/new" {
		t.Fatalf("unexpected webhook URLs: %#v", urls)
	}
	if _, hasEmpty := merged["nestedEmpty"]; hasEmpty {
		t.Fatalf("expected empty nested map not to be resurrected, got %#v", merged["nestedEmpty"])
	}
	if got := merged["customProxyUrl"]; got != "" {
		t.Fatalf("expected dangling percent-encoded redacted customProxyUrl scrubbed to empty, got %#v", got)
	}
}

func TestWave74MaskExtraMatchesURLSecretKeys(t *testing.T) {
	extra := map[string]any{
		"url":            "https://u:p@host.example/a?tok=1",
		"customBase":     "https://u:p@base.example/b",
		"overrideServer": "https://u:p@srv.example/c",
		"myProxyUrl":     "http://u:p@127.0.0.1:7890",
	}
	masked := MaskExtra(extra)
	for k, v := range masked {
		s, _ := v.(string)
		if !strings.Contains(s, "<redacted>") && !strings.Contains(strings.ToLower(s), "%3credacted%3e") {
			t.Fatalf("expected %s to be redacted, got %q", k, s)
		}
	}
	// Round-trip through MergeExtraSecrets must restore all original URLs.
	restored := MergeExtraSecrets(extra, masked)
	for k, orig := range extra {
		if restored[k] != orig {
			t.Fatalf("expected %s restored to %q, got %#v", k, orig, restored[k])
		}
	}
}

func TestWave74SavePluginOriginChangePreservesProxyURL(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if err := db.SavePlugin("ext_src_seedhub", true, map[string]any{
		"baseUrl":  "https://old.seedhub.test",
		"cookie":   "cf_clearance=oldsecret",
		"proxyUrl": "http://u:p@192.168.31.233:7890",
	}); err != nil {
		t.Fatal(err)
	}
	// Change baseUrl origin while sending redacted proxyUrl back.
	if err := db.SavePlugin("ext_src_seedhub", true, map[string]any{
		"baseUrl":  "https://new.seedhub.test",
		"proxyUrl": "http://%3Credacted%3E@192.168.31.233:7890",
	}); err != nil {
		t.Fatal(err)
	}
	list, err := db.ListPlugins()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range list {
		if p.ID != "ext_src_seedhub" {
			continue
		}
		if p.Config["cookie"] != "" {
			t.Fatalf("expected cookie cleared on origin change, got %#v", p.Config["cookie"])
		}
		if p.Config["proxyUrl"] != "http://u:p@192.168.31.233:7890" {
			t.Fatalf("expected proxyUrl preserved on origin change, got %#v", p.Config["proxyUrl"])
		}
		return
	}
	t.Fatal("plugin ext_src_seedhub not found")
}

func TestWave74PatchPluginConfigKeysRejectsCorruptJSON(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if _, err := db.SQL().Exec(`UPDATE plugins SET config_json='{not-valid-json' WHERE id='ext_src_seedhub'`); err != nil {
		t.Fatal(err)
	}
	if err := db.PatchPluginConfigKeys("ext_src_seedhub", map[string]any{"cookie": "x=1"}); err == nil {
		t.Fatal("expected PatchPluginConfigKeys to reject corrupt JSON config")
	}
}

func TestWave74AppendProxyLogsBatch(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	recs := []ProxyLogRecord{
		{Time: "10:00:01", Level: "ok", Kind: "proxy", Instance: "i1", Method: "GET", Path: "/a", Status: 200},
		{Time: "10:00:02", Level: "ok", Kind: "302", Instance: "i1", Method: "GET", Path: "/b", Status: 302, Cache: "302"},
	}
	if err := db.AppendProxyLogsBatch(recs); err != nil {
		t.Fatalf("AppendProxyLogsBatch failed: %v", err)
	}
	rows, err := db.ListProxyLogs("all", "all", "", 10)
	if err != nil || len(rows) != 2 {
		t.Fatalf("expected 2 persisted rows, got len=%d err=%v", len(rows), err)
	}
}
