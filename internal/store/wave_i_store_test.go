package store

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestWaveICloneSystemSettingsDeepCopiesAllFields(t *testing.T) {
	orig := DefaultSystemSettings()
	orig.SubExts = []string{".srt"}
	orig.ImgExts = []string{".jpg"}
	orig.NfoExts = []string{".nfo"}
	orig.OtherExts = []string{".txt"}
	orig.Cd2Mappings = []PathMapping{{ServerPrefix: "/a", StorageID: "s1", StoragePrefix: "/b"}}
	orig.MpMappings = []PathMapping{{ServerPrefix: "/c", StorageID: "s2", StoragePrefix: "/d"}}
	orig.DefaultSubscribeConfigs = map[string]DefaultSubscribeConfig{
		"tv": {
			FilterGroupIDs: []string{"g1"},
			SourceSites:    []string{"tg"},
		},
	}

	cp := cloneSystemSettings(orig)
	cp.SubExts[0] = ".ass"
	cp.ImgExts[0] = ".png"
	cp.NfoExts[0] = ".xml"
	cp.OtherExts[0] = ".bin"
	cp.Cd2Mappings[0].ServerPrefix = "/changed"
	cp.MpMappings[0].StoragePrefix = "/changed"
	cfg := cp.DefaultSubscribeConfigs["tv"]
	cfg.FilterGroupIDs[0] = "mutated"
	cfg.SourceSites[0] = "mutated"
	cp.DefaultSubscribeConfigs["tv"] = cfg

	if orig.SubExts[0] != ".srt" || orig.ImgExts[0] != ".jpg" || orig.NfoExts[0] != ".nfo" || orig.OtherExts[0] != ".txt" {
		t.Fatal("cloneSystemSettings leaked slice mutation")
	}
	if orig.Cd2Mappings[0].ServerPrefix != "/a" || orig.MpMappings[0].StoragePrefix != "/d" {
		t.Fatal("cloneSystemSettings leaked mapping mutation")
	}
	if orig.DefaultSubscribeConfigs["tv"].FilterGroupIDs[0] != "g1" || orig.DefaultSubscribeConfigs["tv"].SourceSites[0] != "tg" {
		t.Fatal("cloneSystemSettings leaked DefaultSubscribeConfigs mutation")
	}
}

func TestWaveIMaskExtraAndPipelineURLs(t *testing.T) {
	masked := MaskExtra(map[string]any{
		"api_base":           "https://user:pass@api.example.com/v1?token=abc",
		"account_base":       "https://user:pass@acc.example.com",
		"web_api_base":       "https://web.example.com?key=xyz",
		"login_api_base":     "https://login.example.com?secret=123",
		"external_share_url": "https://share.example.com/s/secretTokenPath",
	})
	for _, k := range []string{"api_base", "account_base", "web_api_base", "login_api_base"} {
		s, _ := masked[k].(string)
		if strings.Contains(s, "pass") || strings.Contains(s, "abc") || strings.Contains(s, "xyz") || strings.Contains(s, "123") {
			t.Fatalf("expected %s to be sanitized, got %q", k, s)
		}
	}
	if s, _ := masked["external_share_url"].(string); strings.Contains(s, "secretTokenPath") {
		t.Fatalf("expected external_share_url path secret masked, got %q", s)
	}

	p := Pipeline{
		Strm: StrmOptions{
			CustomBase:     "https://user:pass@cdn.example.com/play?token=tok1",
			OverrideServer: "https://user:pass@srv.example.com",
		},
	}
	mp := MaskPipelineSecrets(p)
	if strings.Contains(mp.Strm.CustomBase, "pass") || strings.Contains(mp.Strm.CustomBase, "tok1") || strings.Contains(mp.Strm.OverrideServer, "pass") {
		t.Fatalf("expected Strm URLs masked, got %+v", mp.Strm)
	}
}

func TestWaveISaveStorageHostChangedAndPublicURLClear(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	st, err := db.SaveStorage(Storage{
		ID:         "st1",
		Name:       "WebDAV Test",
		DriverType: "webdav",
		Config: StorageConfig{
			Host:      "https://dav-a.example.com",
			PublicURL: "https://pub-a.example.com",
			Password:  "old-pass",
			Token:     "old-tok",
			Extra:     map[string]any{"api_secret": "old-sec"},
		},
	})
	if err != nil {
		t.Fatalf("initial SaveStorage: %v", err)
	}

	// 1. Clearing PublicURL while keeping Host must NOT wipe Host credentials.
	st.Config.PublicURL = ""
	st.Config.Password = "<redacted>"
	st.Config.Token = "<redacted>"
	st.Config.Extra = map[string]any{"api_secret": "<redacted>"}
	if _, err := db.SaveStorage(st); err != nil {
		t.Fatalf("clear PublicURL SaveStorage: %v", err)
	}
	saved1, err := db.GetStorage(st.ID, true)
	if err != nil {
		t.Fatalf("GetStorage(includeSecrets=true) #1: %v", err)
	}
	if saved1.Config.Password != "old-pass" || saved1.Config.Token != "old-tok" {
		t.Fatalf("clearing PublicURL should keep host creds, got pass=%q tok=%q", saved1.Config.Password, saved1.Config.Token)
	}

	// 2. Changing Host must strip redacted placeholders but keep newly submitted plaintext creds.
	saved1.Config.Host = "https://dav-b.example.com"
	saved1.Config.Password = "new-pass"
	saved1.Config.Token = "<redacted>"
	saved1.Config.Extra = map[string]any{
		"api_secret": "<redacted>",
		"new_key":    "fresh-plain",
	}
	if _, err := db.SaveStorage(saved1); err != nil {
		t.Fatalf("change Host SaveStorage: %v", err)
	}
	saved2, err := db.GetStorage(st.ID, true)
	if err != nil {
		t.Fatalf("GetStorage(includeSecrets=true) #2: %v", err)
	}
	if saved2.Config.Password != "new-pass" || saved2.Config.Token != "" {
		t.Fatalf("hostChanged should keep new-pass and clear redacted token, got pass=%q tok=%q", saved2.Config.Password, saved2.Config.Token)
	}
	if _, hasOld := saved2.Config.Extra["api_secret"]; hasOld {
		t.Fatalf("expected redacted api_secret dropped on host change, got %+v", saved2.Config.Extra)
	}
	if saved2.Config.Extra["new_key"] != "fresh-plain" {
		t.Fatalf("expected fresh plaintext extra preserved on host change, got %+v", saved2.Config.Extra)
	}
}
