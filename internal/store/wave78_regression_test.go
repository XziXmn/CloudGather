package store

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestWave78MergeRedactedURLSliceMixedFormatsNoDoubleConsume(t *testing.T) {
	// Single secret URL; caller submits BOTH SanitizeEndpointURL and SanitizeURLSecrets masked copies.
	orig := "https://hooks.example/path?key=TOPSECRET"
	prev := map[string]any{"webhookUrls": []any{orig}}
	m1 := SanitizeEndpointURL(orig)
	m2 := SanitizeURLSecrets(orig)
	cur := map[string]any{"webhookUrls": []any{m1, m2}}

	// Put m1 at index 1 and m2 at index 0 to exercise Phase 2 FIFO index queue.
	if m1 != m2 {
		cur = map[string]any{"webhookUrls": []any{m2, m1}}
	}
	merged := MergeExtraSecretsRecursive(prev, cur)
	urls, ok := merged["webhookUrls"].([]any)
	if !ok {
		t.Fatalf("expected []any, got %#v", merged["webhookUrls"])
	}
	count := 0
	for _, u := range urls {
		if u == orig {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("expected single secret restored at most once, got count=%d urls=%#v", count, urls)
	}
}

func TestWave78SaveStorageClearsDanglingHostPublicURL(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	saved, err := db.SaveStorage(Storage{
		Name:       "wd-fresh",
		DriverType: "webdav",
		Enabled:    true,
		Config: StorageConfig{
			Host:      "https://example.com/?tok=<redacted>",
			PublicURL: "https://cdn.example.com/?k=%3Credacted%3E",
			RootPath:  "/",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(saved.Config.Host, "redacted") || strings.Contains(saved.Config.PublicURL, "redacted") {
		t.Fatalf("expected dangling redacted markers cleared on fresh storage, got host=%q pub=%q", saved.Config.Host, saved.Config.PublicURL)
	}
}

func TestWave78SaveSystemSettingsClearsSecretWhenBaseCleared(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	sys := DefaultSystemSettings()
	sys.MetaAIBaseURL = "https://api.openai.com/v1"
	sys.MetaAIAPIKey = "sk-old-secret"
	if err := db.SaveSystemSettings(sys); err != nil {
		t.Fatal(err)
	}
	sys.MetaAIBaseURL = ""
	sys.MetaAIAPIKey = ""
	if err := db.SaveSystemSettings(sys); err != nil {
		t.Fatal(err)
	}
	got, err := db.GetSystemSettings()
	if err != nil {
		t.Fatal(err)
	}
	if got.MetaAIAPIKey != "" {
		t.Fatalf("expected MetaAIAPIKey cleared when MetaAIBaseURL cleared, got %q", got.MetaAIAPIKey)
	}
}

func TestWave79SaveSystemSettingsRedactedURLPreservesKey(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	sys := DefaultSystemSettings()
	origURL := "https://user:pass@api.openai.com/v1"
	sys.MetaAIBaseURL = origURL
	sys.MetaAIAPIKey = "sk-keep-me"
	if err := db.SaveSystemSettings(sys); err != nil {
		t.Fatal(err)
	}
	sys.MetaAIBaseURL = SanitizeURLSecrets(origURL)
	sys.MetaAIAPIKey = ""
	if err := db.SaveSystemSettings(sys); err != nil {
		t.Fatal(err)
	}
	got, err := db.GetSystemSettings()
	if err != nil {
		t.Fatal(err)
	}
	if got.MetaAIBaseURL != origURL {
		t.Fatalf("expected MetaAIBaseURL preserved as %q, got %q", origURL, got.MetaAIBaseURL)
	}
	if got.MetaAIAPIKey != "sk-keep-me" {
		t.Fatalf("expected MetaAIAPIKey preserved as sk-keep-me, got %q", got.MetaAIAPIKey)
	}
}
