package store

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestWave72MergeExtraSecretsWipesDanglingRedactedEvenWithPrevEmpty(t *testing.T) {
	prev := map[string]any{"proxyUrl": ""}
	cur := map[string]any{"proxyUrl": "http://%3Credacted%3E@127.0.0.1:7890"}
	out := MergeExtraSecrets(prev, cur)
	if got := out["proxyUrl"]; got != "" {
		t.Fatalf("expected dangling redacted proxyUrl wiped when prev was empty, got %q", got)
	}
}

func TestWave72SavePluginPreservesRedactedProxyURLAndPatchKeysAtomic(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	origProxy := "http://user:pass123@192.168.31.233:7890"
	if err := db.SavePlugin("ext_meta_tmdb", true, map[string]any{
		"useProxy": false,
		"proxyUrl": origProxy,
	}); err != nil {
		t.Fatal(err)
	}

	// Simulate frontend saving back the masked proxy URL.
	masked := SanitizeURLSecrets(origProxy)
	if err := db.SavePlugin("ext_meta_tmdb", true, map[string]any{
		"useProxy": false,
		"proxyUrl": masked,
	}); err != nil {
		t.Fatal(err)
	}
	plugs, err := db.ListPlugins()
	if err != nil {
		t.Fatal(err)
	}
	var gotProxy string
	for _, pl := range plugs {
		if pl.ID == "ext_meta_tmdb" {
			gotProxy, _ = pl.Config["proxyUrl"].(string)
		}
	}
	if gotProxy != origProxy {
		t.Fatalf("expected masked proxyUrl to preserve %q, got %q", origProxy, gotProxy)
	}

	// PatchPluginConfigKeys must update only the specified keys without touching proxyUrl.
	if err := db.PatchPluginConfigKeys("ext_meta_tmdb", map[string]any{"userAgent": "UA/1.0"}); err != nil {
		t.Fatal(err)
	}
	plugs2, _ := db.ListPlugins()
	for _, pl := range plugs2 {
		if pl.ID == "ext_meta_tmdb" {
			if pl.Config["proxyUrl"] != origProxy {
				t.Fatalf("PatchPluginConfigKeys clobbered proxyUrl: %+v", pl.Config)
			}
			if pl.Config["userAgent"] != "UA/1.0" {
				t.Fatalf("PatchPluginConfigKeys missed userAgent: %+v", pl.Config)
			}
		}
	}
}

func TestWave72SanitizeSystemSettingsRedactsTMDBBaseURLs(t *testing.T) {
	sys := SystemSettings{
		TmdbAPIBaseURL: "https://u:s3cr3t@tmdb.example.com/api",
		TmdbImgBaseURL: "https://u:s3cr3t@img.example.com/t/p",
	}
	san := SanitizeSystemSettings(sys, "[REDACTED]")
	if strings.Contains(san.TmdbAPIBaseURL, "s3cr3t") || strings.Contains(san.TmdbImgBaseURL, "s3cr3t") {
		t.Fatalf("expected TMDB endpoint credentials redacted, got api=%q img=%q", san.TmdbAPIBaseURL, san.TmdbImgBaseURL)
	}
}
