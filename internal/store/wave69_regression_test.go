package store

import (
	"path/filepath"
	"testing"
)

func TestWave69LocalStorageSaveAndRedactedExtraBaseRestore(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "w69_store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// 1. Saving local storage with Host="本地目录" must succeed.
	loc, err := db.SaveStorage(Storage{
		ID:         "local-default",
		Name:       "本地存储",
		DriverType: "local",
		Enabled:    true,
		Config: StorageConfig{
			Host:     "本地目录",
			RootPath: t.TempDir(),
		},
	})
	if err != nil {
		t.Fatalf("expected local storage SaveStorage to succeed, got %v", err)
	}
	if loc.ID != "local-default" {
		t.Fatalf("unexpected saved local id: %s", loc.ID)
	}

	// 2. Masked Extra.api_base containing <redacted> must restore original URL without clearing credentials.
	if _, err := db.SaveStorage(Storage{
		ID:         "gy_redacted",
		Name:       "GY",
		DriverType: "guangya",
		Enabled:    true,
		Config: StorageConfig{
			Token:    "tok_keep",
			Password: "pw_keep",
			Extra: map[string]any{
				"auth_mode":     "api_full",
				"api_base":      "https://user:pass@api.guangyapan.com?foo=bar",
				"refresh_token": "ref_keep",
			},
		},
	}); err != nil {
		t.Fatalf("initial SaveStorage failed: %v", err)
	}
	masked, err := db.GetStorage("gy_redacted", false)
	if err != nil {
		t.Fatal(err)
	}
	masked.Name = "GY-Renamed"
	if _, err := db.SaveStorage(masked); err != nil {
		t.Fatalf("resaving masked storage failed: %v", err)
	}
	raw, err := db.GetStorage("gy_redacted", true)
	if err != nil {
		t.Fatal(err)
	}
	if raw.Config.Token != "tok_keep" || raw.Config.Password != "pw_keep" {
		t.Fatalf("resaving masked Extra.api_base unexpectedly cleared credentials: %+v", raw.Config)
	}
	if raw.Config.Extra["refresh_token"] != "ref_keep" {
		t.Fatalf("expected refresh_token preserved, got %+v", raw.Config.Extra)
	}
	if raw.Config.Extra["api_base"] != "https://user:pass@api.guangyapan.com?foo=bar" {
		t.Fatalf("expected original api_base restored, got %v", raw.Config.Extra["api_base"])
	}
}
