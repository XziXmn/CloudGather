package store

import (
	"path/filepath"
	"testing"
)

func TestRound15B_SavePluginExtScrapeValidatesProxy(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "proxy.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Seed a valid default proxy first.
	sys, err := db.GetSystemSettings()
	if err != nil {
		t.Fatal(err)
	}
	sys.ProxyURL = "http://192.168.31.233:7890"
	if err := db.SaveSystemSettings(sys); err != nil {
		t.Fatal(err)
	}

	// Attempt to save cloud metadata address through ext_scrape plugin.
	if err := db.SavePlugin("ext_scrape", true, map[string]any{
		"proxyUrl": "http://169.254.169.254:80",
	}); err == nil {
		t.Fatal("expected SavePlugin(ext_scrape) to reject cloud metadata proxy URL")
	}
	after, err := db.GetSystemSettings()
	if err != nil {
		t.Fatal(err)
	}
	if after.ProxyURL != "http://192.168.31.233:7890" {
		t.Fatalf("expected original proxy preserved after rollback, got %q", after.ProxyURL)
	}
}

func TestRound16_PercentEncodedRedactedURLMarker(t *testing.T) {
	if !ShouldPreserveURL("http://u:p@127.0.0.1:8096", "http://%3Credacted%3E@127.0.0.1:8097") {
		t.Fatal("expected percent-encoded %3Credacted%3E URL to be preserved")
	}
	if !ShouldPreserveURL("http://u:p@127.0.0.1:8096", "http://%5Bredacted%5D@127.0.0.1:8097") {
		t.Fatal("expected percent-encoded %5Bredacted%5D URL to be preserved")
	}
	cleaned := stripRedactedExtraValues(map[string]any{
		"proxyUrl": "http://%3Credacted%3E@127.0.0.1:7890",
	})
	if cleaned["proxyUrl"] != "" {
		t.Fatalf("expected dangling percent-encoded redacted URL stripped, got %q", cleaned["proxyUrl"])
	}
}
