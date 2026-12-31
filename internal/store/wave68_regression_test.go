package store

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func TestWave68SaveStorageExtraEndpointChangeAndTokenExpiresAt(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "w68_store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// 1. token_expires_at must NOT be treated as a sensitive key.
	if isSensitiveKey("token_expires_at") || isSensitiveKey("TokenExpiresAt") {
		t.Fatal("token_expires_at must not be classified as sensitive")
	}
	if !isSensitiveKey("refresh_token") || !isSensitiveKey("web_auth_token") {
		t.Fatal("refresh_token/web_auth_token must stay sensitive")
	}

	// 2. Create initial storage with Extra api_base + secrets + token_expires_at.
	saved, err := db.SaveStorage(Storage{
		ID:         "gy_w68",
		Name:       "GY",
		DriverType: "guangya",
		Enabled:    true,
		Config: StorageConfig{
			Token:    "tok_old",
			Password: "pw_old",
			Extra: map[string]any{
				"auth_mode":        "api_full",
				"api_base":         "https://api.guangyapan.com",
				"refresh_token":    "ref_old",
				"token_expires_at": "2020-01-01T00:00:00Z",
			},
		},
	})
	if err != nil {
		t.Fatalf("initial SaveStorage failed: %v", err)
	}
	if got := saved.Config.Extra["token_expires_at"]; got != "2020-01-01T00:00:00Z" {
		t.Fatalf("expected token_expires_at visible after mask, got %v", got)
	}

	// 3. Updating plaintext Token without changing endpoint clears stale token_expires_at.
	if _, err := db.SaveStorage(Storage{
		ID:         "gy_w68",
		Name:       "GY",
		DriverType: "guangya",
		Enabled:    true,
		Config: StorageConfig{
			Token:    "tok_new_manual",
			Password: "<redacted>",
			Extra: map[string]any{
				"auth_mode":     "api_full",
				"api_base":      "https://api.guangyapan.com",
				"refresh_token": "<redacted>",
			},
		},
	}); err != nil {
		t.Fatalf("manual token update failed: %v", err)
	}
	raw, err := db.GetStorage("gy_w68", true)
	if err != nil {
		t.Fatal(err)
	}
	if raw.Config.Token != "tok_new_manual" || raw.Config.Password != "pw_old" {
		t.Fatalf("unexpected credentials after same-host token update: %+v", raw.Config)
	}
	if _, stillHas := raw.Config.Extra["token_expires_at"]; stillHas {
		t.Fatalf("expected stale token_expires_at cleared on plaintext token change, got %v", raw.Config.Extra["token_expires_at"])
	}

	// 4. Changing Extra.api_base must clear inherited Password/Token/refresh_token.
	if _, err := db.SaveStorage(Storage{
		ID:         "gy_w68",
		Name:       "GY",
		DriverType: "guangya",
		Enabled:    true,
		Config: StorageConfig{
			Token:    "<redacted>",
			Password: "<redacted>",
			Extra: map[string]any{
				"auth_mode":     "api_full",
				"api_base":      "https://evil.example.com",
				"refresh_token": "<redacted>",
			},
		},
	}); err != nil {
		t.Fatalf("extra api_base change SaveStorage failed: %v", err)
	}
	after, err := db.GetStorage("gy_w68", true)
	if err != nil {
		t.Fatal(err)
	}
	if after.Config.Token != "" || after.Config.Password != "" {
		t.Fatalf("expected inherited Token/Password cleared on Extra.api_base change, got %+v", after.Config)
	}
	if ref, _ := after.Config.Extra["refresh_token"].(string); ref != "" {
		t.Fatalf("expected inherited refresh_token cleared on Extra.api_base change, got %q", ref)
	}

	// 5. Blocked metadata / octal hosts rejected; LAN & loopback allowed.
	for _, bad := range []string{"http://metadata.azure.com", "http://0177.0.0.1:8080"} {
		if _, err := db.SaveStorage(Storage{
			ID: "bad_" + bad, Name: "Bad", DriverType: "openlist", Enabled: true,
			Config: StorageConfig{Host: bad},
		}); err == nil {
			t.Errorf("expected SaveStorage to reject %s", bad)
		}
		if _, err := db.SaveStorage(Storage{
			ID: "bad_ext", Name: "BadExt", DriverType: "guangya", Enabled: true,
			Config: StorageConfig{Extra: map[string]any{"api_base": bad}},
		}); err == nil {
			t.Errorf("expected SaveStorage to reject Extra.api_base=%s", bad)
		}
	}
	for _, okHost := range []string{"http://192.168.31.100:5244", "http://127.0.0.1:5244"} {
		if _, err := db.SaveStorage(Storage{
			ID: "ok_host", Name: "OK", DriverType: "openlist", Enabled: true,
			Config: StorageConfig{Host: okHost},
		}); err != nil {
			t.Errorf("expected SaveStorage to allow %s, got %v", okHost, err)
		}
	}

	// 6. SavePlugin clears inherited secrets when baseUrl origin changes.
	if err := db.SavePlugin("ext_src_seedhub", true, map[string]any{
		"baseUrl":  "https://a.example.com",
		"apiKey":   "k_old",
		"password": "p_old",
		"token":    "t_old",
		"cookie":   "c_old",
	}); err != nil {
		t.Fatalf("SavePlugin initial failed: %v", err)
	}
	if err := db.SavePlugin("ext_src_seedhub", true, map[string]any{
		"baseUrl": "https://b.example.com",
		"apiKey":  "<redacted>",
		"token":   "<redacted>",
	}); err != nil {
		t.Fatalf("SavePlugin origin change failed: %v", err)
	}
	var rawPlug string
	if err := db.sql.QueryRow(`SELECT config_json FROM plugins WHERE id='ext_src_seedhub'`).Scan(&rawPlug); err != nil {
		t.Fatal(err)
	}
	for _, leaked := range []string{"k_old", "p_old", "t_old", "c_old"} {
		if strings.Contains(rawPlug, leaked) {
			t.Fatalf("expected old plugin secret %s cleared on origin change, got %s", leaked, rawPlug)
		}
	}
}

func TestWave68DefaultSubscribeTxAndProxyLogPrune(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "w68_tx.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if err := db.SaveDefaultSubscribeConfigs(map[string]DefaultSubscribeConfig{
		"tv": {PrimaryStorageID: "local-default", PrimaryDstPath: "/TV"},
	}); err != nil {
		t.Fatal(err)
	}
	gotCfg, err := db.GetDefaultSubscribeConfigs()
	if err != nil || gotCfg["tv"].PrimaryDstPath != "/TV" {
		t.Fatalf("unexpected default subscribe configs: %+v err=%v", gotCfg, err)
	}

	sub, err := db.SaveSubscription(Subscription{
		ID:               "sub1",
		Title:            "Show",
		MediaType:        "tv",
		Status:           "airing",
		PrimaryStorageID: "local-default",
		PrimaryDstPath:   "/TV",
	})
	if err != nil {
		t.Fatal(err)
	}
	cand, created, err := db.UpsertSubscriptionCandidate(SubscriptionCandidate{
		SubscriptionID: sub.ID,
		Fingerprint:    "fp1",
		Origin:         "tg",
		Kind:           "share_123",
		Title:          "Show S01E01",
		URL:            "https://www.123pan.com/s/abc",
	})
	if err != nil || !created || cand.ID == "" {
		t.Fatalf("UpsertSubscriptionCandidate failed: %+v created=%v err=%v", cand, created, err)
	}

	// Verify AppendProxyLog range prune triggers cleanly at id%100==0.
	for i := 0; i < 105; i++ {
		if _, err := db.AppendProxyLog(ProxyLogRecord{
			Level: "info", Kind: "proxy", Instance: "emby", Method: "GET", Path: fmt.Sprintf("/p/%d", i), Status: 200,
		}); err != nil {
			t.Fatalf("AppendProxyLog(%d) failed: %v", i, err)
		}
	}
	var cnt int
	if err := db.sql.QueryRow(`SELECT COUNT(1) FROM proxy_logs`).Scan(&cnt); err != nil {
		t.Fatal(err)
	}
	if cnt != 105 {
		t.Fatalf("expected 105 proxy logs retained (<2000 limit), got %d", cnt)
	}
}
