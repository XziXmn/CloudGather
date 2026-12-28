package store

import (
	"errors"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

func TestWaveP1PruneOldRecordsAndStoragePluginGuards(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "wave_p1_store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// 1. PruneOldRecords must trim subscription_history to 500 using completed_at (regression for archived_at bug).
	for i := 0; i < 505; i++ {
		ts := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(i) * time.Minute).Format(time.RFC3339)
		if _, err := db.SQL().Exec(
			`INSERT INTO subscription_history(id,original_sub_id,title,archive_reason,completed_at) VALUES(?,?,?,?,?)`,
			fmt.Sprintf("sh_%04d", i), fmt.Sprintf("sub_%04d", i), fmt.Sprintf("剧_%04d", i), "completed", ts,
		); err != nil {
			t.Fatalf("insert history %d failed: %v", i, err)
		}
	}

	// Non-terminal candidates older than 30 days must NOT be pruned.
	if _, err := db.SaveSubscription(Subscription{ID: "s1", Title: "外键测试剧", PrimaryStorageID: "local-default", PrimaryDstPath: "/tv"}); err != nil {
		t.Fatal(err)
	}
	oldTS := time.Now().UTC().AddDate(0, 0, -40).Format(time.RFC3339)
	for _, tc := range []struct{ id, status string }{
		{"c_exec", "executed"},
		{"c_pend", "pending_approval"},
		{"c_rev", "needs_ai_review"},
	} {
		if _, err := db.SQL().Exec(
			`INSERT INTO subscription_candidates(id,subscription_id,fingerprint,origin,kind,title,url,status,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?)`,
			tc.id, "s1", "fp_"+tc.id, "tg", "share_123", "t", "https://example.com/"+tc.id, tc.status, oldTS, oldTS,
		); err != nil {
			t.Fatalf("insert cand %s failed: %v", tc.id, err)
		}
	}

	db.PruneOldRecords()

	var histCount int
	if err := db.SQL().QueryRow(`SELECT COUNT(*) FROM subscription_history`).Scan(&histCount); err != nil {
		t.Fatal(err)
	}
	if histCount != 500 {
		t.Fatalf("expected subscription_history pruned to 500, got %d", histCount)
	}
	var oldestKept string
	_ = db.SQL().QueryRow(`SELECT id FROM subscription_history ORDER BY completed_at ASC LIMIT 1`).Scan(&oldestKept)
	if oldestKept != "sh_0005" {
		t.Fatalf("expected oldest kept history sh_0005, got %s", oldestKept)
	}

	for id, wantExists := range map[string]bool{"c_exec": false, "c_pend": true, "c_rev": true} {
		var cnt int
		_ = db.SQL().QueryRow(`SELECT COUNT(*) FROM subscription_candidates WHERE id=?`, id).Scan(&cnt)
		if (cnt > 0) != wantExists {
			t.Fatalf("candidate %s exists=%v, want %v", id, cnt > 0, wantExists)
		}
	}

	// 2. SaveStorage clears old credentials when PublicURL changes (empty -> non-empty, A -> B).
	saved, err := db.SaveStorage(Storage{
		ID:         "st_pub",
		Name:       "DAV",
		DriverType: "webdav",
		Enabled:    true,
		Config: StorageConfig{
			Host:      "https://dav.example.com",
			PublicURL: "",
			Password:  "secret-pass",
			Token:     "secret-tok",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.SaveStorage(Storage{
		ID:         saved.ID,
		Name:       "DAV",
		DriverType: "webdav",
		Enabled:    true,
		Config: StorageConfig{
			Host:      "https://dav.example.com",
			PublicURL: "https://evil.example.com",
			Password:  "<redacted>",
			Token:     "<redacted>",
		},
	}); err != nil {
		t.Fatal(err)
	}
	got, err := db.GetStorage(saved.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if got.Config.Password != "" || got.Config.Token != "" {
		t.Fatalf("expected secrets cleared on PublicURL change, got pwd=%q tok=%q", got.Config.Password, got.Config.Token)
	}

	// 3. SavePlugin ignores non-string values for proxyUrl/aiBaseUrl/aiModel.
	sys, err := db.GetSystemSettings()
	if err != nil {
		t.Fatal(err)
	}
	sys.ProxyURL = "http://proxy.internal:7890"
	sys.MetaAIBaseURL = "https://ai.example.com/v1"
	sys.MetaAIModel = "gpt-4o-mini"
	if err := db.SaveSystemSettings(sys); err != nil {
		t.Fatal(err)
	}
	if err := db.SavePlugin("ext_scrape", true, map[string]any{"proxyUrl": []any{}}); err != nil {
		t.Fatal(err)
	}
	if err := db.SavePlugin("ext_zh", true, map[string]any{"aiBaseUrl": map[string]any{}, "aiModel": 12345}); err != nil {
		t.Fatal(err)
	}
	sysAfter, err := db.GetSystemSettings()
	if err != nil {
		t.Fatal(err)
	}
	if sysAfter.ProxyURL != "http://proxy.internal:7890" {
		t.Fatalf("proxyUrl overwritten by non-string: %q", sysAfter.ProxyURL)
	}
	if sysAfter.MetaAIBaseURL != "https://ai.example.com/v1" || sysAfter.MetaAIModel != "gpt-4o-mini" {
		t.Fatalf("meta AI settings overwritten by non-string: base=%q model=%q", sysAfter.MetaAIBaseURL, sysAfter.MetaAIModel)
	}

	// 4. RevokeMcpClient returns sql.ErrNoRows for missing ID and removes existing client.
	if err := db.RevokeMcpClient("missing_id"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected sql.ErrNoRows for missing client, got %v", err)
	}
	mc, _, err := db.CreateMcpClient("test-client", []string{"read"})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.RevokeMcpClient(mc.ID); err != nil {
		t.Fatalf("expected revoke success, got %v", err)
	}
	if err := db.RevokeMcpClient(mc.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected second revoke sql.ErrNoRows, got %v", err)
	}

	// 5. UpdateBackupVerified persists verified flag.
	if err := db.SaveBackupMeta(BackupSnapshot{
		ID:     "bk_p1",
		Path:   filepath.Join(t.TempDir(), "bk_p1.db"),
		Ver:    "2.0.0",
		SHA256: "abc",
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateBackupVerified("bk_p1", true); err != nil {
		t.Fatal(err)
	}
	bk, err := db.GetBackupByID("bk_p1")
	if err != nil || !bk.Verified {
		t.Fatalf("expected backup verified=true, got bk=%+v err=%v", bk, err)
	}
}
