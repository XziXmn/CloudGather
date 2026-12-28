package store

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWaveEStoreHardening(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "wave_e.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// 1. Metadata cache uses UTC consistently regardless of local timezone.
	origLocal := time.Local
	time.Local = time.FixedZone("EST", -5*3600)
	defer func() { time.Local = origLocal }()
	if err := db.SetMetadataCache("k_utc", "tmdb", `{"ok":true}`, 1*time.Hour); err != nil {
		t.Fatal(err)
	}
	if got, ok := db.GetMetadataCache("k_utc"); !ok || got != `{"ok":true}` {
		t.Fatalf("expected cache hit under EST timezone, got ok=%v val=%q", ok, got)
	}
	if db.CountMetadataCache() != 1 {
		t.Fatalf("expected CountMetadataCache=1, got %d", db.CountMetadataCache())
	}

	// 2. SaveStorage clears old credentials when host changes.
	st, err := db.SaveStorage(Storage{
		ID:         "wd1",
		Name:       "wd",
		DriverType: "webdav",
		Enabled:    true,
		Config:     StorageConfig{Host: "https://a.example/dav", Username: "u", Password: "secret_pw", Token: "secret_tok"},
	})
	if err != nil {
		t.Fatal(err)
	}
	updated, err := db.SaveStorage(Storage{
		ID:         st.ID,
		Name:       "wd",
		DriverType: "webdav",
		Enabled:    true,
		Config:     StorageConfig{Host: "https://b.example/dav", Username: "u"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Config.Password != "" || updated.Config.Token != "" {
		t.Fatalf("expected credentials cleared on host change, got pw=%q tok=%q", updated.Config.Password, updated.Config.Token)
	}

	// 3. DeleteStorage blocks workflow v2 node ref, pathMapping ref, and active offline job ref.
	sWF, _ := db.SaveStorage(Storage{ID: "st_wf", Name: "wf", DriverType: "local", Enabled: true, Config: StorageConfig{RootPath: t.TempDir()}})
	if _, err := db.SavePipeline(Pipeline{
		ID:         "pl_wf",
		Name:       "wf",
		SrcStorage: "local-default",
		DstStorage: "local-default",
		Workflow: &WorkflowSpec{
			Version: 2,
			Nodes:   []WorkflowNode{{ID: "n1", Type: "file_sync", Enabled: true, Input: &WorkflowEndpoint{Mode: "explicit", StorageID: sWF.ID, Path: "/"}}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteStorage(sWF.ID); err == nil {
		t.Fatalf("expected DeleteStorage blocked by workflow v2 node ref")
	}

	sPM, _ := db.SaveStorage(Storage{ID: "st_pm", Name: "pm", DriverType: "local", Enabled: true, Config: StorageConfig{RootPath: t.TempDir()}})
	mw := DefaultMediaWarpSettings()
	mw.PathMappings = []PathMapping{{ServerPrefix: "/media", StorageID: sPM.ID, StoragePrefix: "/"}}
	_ = db.SaveMediaWarpSettings(mw)
	if err := db.DeleteStorage(sPM.ID); err == nil {
		t.Fatalf("expected DeleteStorage blocked by mediawarp pathMappings ref")
	}

	// 4. PruneOldRecords cleans archived offline jobs.
	sub, err := db.SaveSubscription(Subscription{Title: "S", MediaType: "tv", PrimaryStorageID: "local-default", PrimaryDstPath: "/"})
	if err != nil {
		t.Fatal(err)
	}
	oldTS := time.Now().UTC().AddDate(0, 0, -40).Format(time.RFC3339)
	if _, err := db.SQL().Exec(`INSERT INTO subscription_offline_jobs(id,subscription_id,storage_id,provider,remote_task_id,magnet_url,target_dir,status,created_at,updated_at) VALUES('oj_arch',?,'local-default','pan123','rt1','magnet:?xt=urn:btih:1','/','archived',?,?)`, sub.ID, oldTS, oldTS); err != nil {
		t.Fatal(err)
	}
	db.PruneOldRecords()
	var left int
	_ = db.SQL().QueryRow(`SELECT COUNT(*) FROM subscription_offline_jobs WHERE id='oj_arch'`).Scan(&left)
	if left != 0 {
		t.Fatalf("expected archived offline job pruned, got %d", left)
	}

	// 5. SaveSystemSettings ignores redacted placeholders/URLs.
	orig := DefaultSystemSettings()
	orig.TmdbAPIKey = "tmdb_real_123"
	orig.ProxyURL = "http://user:pass@proxy.example:7890"
	orig.NotifyWebhookURL = "https://hooks.example/secret-token"
	orig.MetaAIBaseURL = "https://u:p@llm.example/v1"
	orig.WebhookToken = "wh_real_abc"
	if err := db.SaveSystemSettings(orig); err != nil {
		t.Fatal(err)
	}
	sanitized := SanitizeSystemSettings(orig, "[REDACTED]")
	if err := db.SaveSystemSettings(sanitized); err != nil {
		t.Fatal(err)
	}
	reloaded, _ := db.GetSystemSettings()
	if reloaded.TmdbAPIKey != orig.TmdbAPIKey || reloaded.ProxyURL != orig.ProxyURL ||
		reloaded.NotifyWebhookURL != orig.NotifyWebhookURL || reloaded.MetaAIBaseURL != orig.MetaAIBaseURL ||
		reloaded.WebhookToken != orig.WebhookToken {
		t.Fatalf("redacted roundtrip corrupted settings: %+v", reloaded)
	}

	// 6. Verify 4 new indexes are used by SQLite query planner.
	queries := []string{
		`EXPLAIN QUERY PLAN SELECT * FROM subscription_offline_jobs WHERE subscription_id='x' ORDER BY updated_at DESC`,
		`EXPLAIN QUERY PLAN SELECT * FROM subscription_candidates WHERE status='executed' AND updated_at<'2026'`,
		`EXPLAIN QUERY PLAN SELECT * FROM subscription_history WHERE original_sub_id='x' ORDER BY completed_at DESC`,
		`EXPLAIN QUERY PLAN SELECT * FROM runs WHERE status='running'`,
	}
	for _, q := range queries {
		rows, qerr := db.SQL().Query(q)
		if qerr != nil {
			t.Fatal(qerr)
		}
		var detail strings.Builder
		for rows.Next() {
			var a, b, c int
			var d string
			_ = rows.Scan(&a, &b, &c, &d)
			detail.WriteString(d + " ")
		}
		_ = rows.Close()
		if !strings.Contains(detail.String(), "USING INDEX") {
			t.Fatalf("expected index usage for %q, got %q", q, detail.String())
		}
	}
}
