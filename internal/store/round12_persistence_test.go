package store

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRound12PersistenceAndTxGuards(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "r12.db")
	db, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// 1. GetStorage(id, false) sanitizes Host/PublicURL; SaveStorage rejects <redacted>; PatchStorageTokens is atomic.
	st, err := db.SaveStorage(Storage{
		ID:         "st_r12",
		Name:       "原始名称",
		DriverType: "webdav",
		Enabled:    true,
		Config: StorageConfig{
			Host:      "https://u:pw_secret@dav.example.com/root",
			PublicURL: "https://u2:pub_secret@cdn.example.com",
			Password:  "real_pw",
			Token:     "tok_1",
			RootPath:  "/",
			Extra:     map[string]any{"refresh_token": "ref_1", "note": "ok"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(st.Host, "pw_secret") || strings.Contains(st.Config.Host, "pw_secret") || strings.Contains(st.Config.PublicURL, "pub_secret") {
		t.Fatalf("SaveStorage/GetStorage leaked URL secret: host=%s cfg=%+v", st.Host, st.Config)
	}
	gotMasked, err := db.GetStorage("st_r12", false)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(gotMasked.Config.Host, "pw_secret") || strings.Contains(gotMasked.Config.PublicURL, "pub_secret") {
		t.Fatalf("GetStorage(false) leaked URL secret: %+v", gotMasked.Config)
	}
	// Save back masked values: must preserve originals.
	gotMasked.Name = "更新后名称"
	gotMasked.Enabled = false
	gotMasked.Config.Password = "<redacted>"
	gotMasked.Config.Token = "[REDACTED]"
	if _, err := db.SaveStorage(gotMasked); err != nil {
		t.Fatal(err)
	}
	// PatchStorageTokens must only mutate tokens, leaving Name/Enabled intact.
	if err := db.PatchStorageTokens("st_r12", "", "", "tok_2", "ref_2", map[string]any{"custom": "v"}); err != nil {
		t.Fatal(err)
	}
	after, _ := db.GetStorage("st_r12", true)
	if after.Name != "更新后名称" || after.Enabled || after.Config.Password != "real_pw" || after.Config.Token != "tok_2" ||
		after.Config.Host != "https://u:pw_secret@dav.example.com/root" || after.Config.PublicURL != "https://u2:pub_secret@cdn.example.com" ||
		after.Config.Extra["refresh_token"] != "ref_2" || after.Config.Extra["custom"] != "v" {
		t.Fatalf("SaveStorage/PatchStorageTokens mismatch: %+v", after)
	}

	// 2. SavePipeline recursively preserves secrets in PluginOverrides, Modules, and Workflow nodes.
	pl, err := db.SavePipeline(Pipeline{
		ID:         "p_r12",
		Name:       "R12Pipe",
		Enabled:    true,
		SrcStorage: "st_r12",
		DstStorage: "local-default",
		PluginOverrides: map[string]map[string]any{
			"meta_scrape": {
				"tmdb_api_key": "ov_secret",
				"proxyUrl":     "http://pu:pp@proxy.local:7890",
				"nested":       map[string]any{"api_key": "nested_secret"},
			},
		},
		Modules: []TaskModule{
			{ID: "m1", Type: "metadata_scrape", Enabled: true, Config: map[string]any{"tmdb_api_key": "mod_secret"}},
		},
		Workflow: &WorkflowSpec{
			Version: 2,
			Nodes: []WorkflowNode{
				{ID: "n1", Type: "metadata_scrape", Enabled: true, Config: map[string]any{"tmdb_api_key": "node_secret"}},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Save back masked/blank/redacted fields.
	pl.PluginOverrides = map[string]map[string]any{
		"meta_scrape": {
			"tmdb_api_key": "",
			"proxyUrl":     "http://<redacted>@proxy.local:7890",
			"nested":       map[string]any{"api_key": "<redacted>"},
		},
	}
	pl.Modules[0].Config = map[string]any{"tmdb_api_key": ""}
	pl.Workflow.Nodes[0].Config = map[string]any{"tmdb_api_key": "[REDACTED]"}
	if _, err := db.SavePipeline(pl); err != nil {
		t.Fatal(err)
	}
	gotPl, _ := db.GetPipeline("p_r12")
	nested := gotPl.PluginOverrides["meta_scrape"]["nested"].(map[string]any)
	if gotPl.PluginOverrides["meta_scrape"]["tmdb_api_key"] != "ov_secret" ||
		gotPl.PluginOverrides["meta_scrape"]["proxyUrl"] != "http://pu:pp@proxy.local:7890" ||
		nested["api_key"] != "nested_secret" ||
		gotPl.Modules[0].Config["tmdb_api_key"] != "mod_secret" ||
		gotPl.Workflow.Nodes[0].Config["tmdb_api_key"] != "node_secret" {
		t.Fatalf("SavePipeline failed to preserve recursive secrets: %+v", gotPl)
	}

	// 3. DeleteStorage refuses deletion while referenced by pipeline or subscription.
	if err := db.DeleteStorage("st_r12"); err == nil || !strings.Contains(err.Error(), "引用") {
		t.Fatalf("expected DeleteStorage to block referenced storage, got %v", err)
	}

	// 4. DeletePipeline cleans deletion_queue and clears subscriptions.linked_pipeline_id.
	sub, err := db.SaveSubscription(Subscription{
		ID:               "sub_r12",
		Title:            "TestSub",
		PrimaryStorageID: "st_r12",
		PrimaryDstPath:   "/tv/test",
		LinkedPipelineID: "p_r12",
		Status:           "airing",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.EnqueueUpgradeDeletionItem("p_r12", "R12Pipe", "st_r12", "/old.mkv", "st_r12", "/new.mkv", "upgrade", 100, 72); err != nil {
		t.Fatal(err)
	}
	// Duplicate enqueue updates instead of inserting a second active row.
	if err := db.EnqueueUpgradeDeletionItem("p_r12", "R12Pipe", "st_r12", "/old.mkv", "st_r12", "/new2.mkv", "upgrade2", 200, 72); err != nil {
		t.Fatal(err)
	}
	var qCnt int
	_ = db.SQL().QueryRow(`SELECT COUNT(*) FROM deletion_queue WHERE pipeline_id='p_r12'`).Scan(&qCnt)
	if qCnt != 1 {
		t.Fatalf("expected deduplicated deletion_queue count=1, got %d", qCnt)
	}
	if err := db.DeletePipeline("p_r12"); err != nil {
		t.Fatal(err)
	}
	_ = db.SQL().QueryRow(`SELECT COUNT(*) FROM deletion_queue WHERE pipeline_id='p_r12'`).Scan(&qCnt)
	if qCnt != 0 {
		t.Fatalf("expected deletion_queue orphaned rows deleted, got %d", qCnt)
	}
	gotSub, _ := db.GetSubscription(sub.ID)
	if gotSub.LinkedPipelineID != "" {
		t.Fatalf("expected linked_pipeline_id cleared, got %q", gotSub.LinkedPipelineID)
	}

	// 5. ListPlugins/SavePlugin backfills fanartApiKey and MetaAI*, blocks redacted proxyUrl/aiBaseUrl.
	if err := db.SavePlugin("ext_scrape", true, map[string]any{
		"tmdbApiKey":   "t_key",
		"fanartApiKey": "f_key",
		"proxyUrl":     "http://pu:pp@proxy.local:7890",
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.SavePlugin("ext_zh", true, map[string]any{
		"aiBaseUrl": "https://u:p@ai.local/v1",
		"aiApiKey":  "ai_key",
		"aiModel":   "gpt-4o-mini",
	}); err != nil {
		t.Fatal(err)
	}
	// Save back redacted URLs & keys.
	if err := db.SavePlugin("ext_scrape", true, map[string]any{
		"tmdbApiKey":   "<redacted>",
		"fanartApiKey": "[REDACTED]",
		"proxyUrl":     "http://<redacted>@proxy.local:7890",
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.SavePlugin("ext_zh", true, map[string]any{
		"aiBaseUrl": "https://<redacted>@ai.local/v1",
		"aiApiKey":  "<redacted>",
		"aiModel":   "gpt-4o-mini",
	}); err != nil {
		t.Fatal(err)
	}
	plugins, err := db.ListPlugins()
	if err != nil {
		t.Fatal(err)
	}
	var gotScrape, gotZh PluginItem
	for _, p := range plugins {
		if p.ID == "ext_scrape" {
			gotScrape = p
		}
		if p.ID == "ext_zh" {
			gotZh = p
		}
	}
	if gotScrape.Config["fanartApiKey"] != "f_key" || gotScrape.Config["tmdbApiKey"] != "t_key" || gotScrape.Config["proxyUrl"] != "http://pu:pp@proxy.local:7890" {
		t.Fatalf("ext_scrape backfill/preservation failed: %+v", gotScrape.Config)
	}
	if gotZh.Config["aiBaseUrl"] != "https://u:p@ai.local/v1" || gotZh.Config["aiApiKey"] != "ai_key" || gotZh.Config["aiModel"] != "gpt-4o-mini" {
		t.Fatalf("ext_zh backfill/preservation failed: %+v", gotZh.Config)
	}

	// 6. UpsertSubscriptionEpisode protects saved/offline_pending/verified.
	for idx, status := range []string{"verified", "saved", "offline_pending"} {
		epNum := idx + 1
		_ = db.UpsertSubscriptionEpisode(SubscriptionEpisode{SubscriptionID: sub.ID, SeasonNum: 1, EpisodeNum: epNum, Status: status})
		_ = db.UpsertSubscriptionEpisode(SubscriptionEpisode{SubscriptionID: sub.ID, SeasonNum: 1, EpisodeNum: epNum, Status: "missing"})
	}
	eps, _ := db.ListSubscriptionEpisodes(sub.ID)
	want := []string{"verified", "saved", "offline_pending"}
	for i, w := range want {
		if eps[i].Status != w {
			t.Fatalf("ep %d status downgraded: got %s want %s", i+1, eps[i].Status, w)
		}
	}

	// 7. UpsertSubscriptionSource & UpsertTGSourceChannel return real ID on conflict; P0 preserved.
	s1, err := db.UpsertSubscriptionSource(SubscriptionSource{SubscriptionID: sub.ID, SourceType: "share_123", SourceURL: "https://123pan.com/s/abc"})
	if err != nil {
		t.Fatal(err)
	}
	s2, err := db.UpsertSubscriptionSource(SubscriptionSource{SubscriptionID: sub.ID, SourceType: "share_123", SourceURL: "https://123pan.com/s/abc", Label: "updated"})
	if err != nil {
		t.Fatal(err)
	}
	if s2.ID != s1.ID {
		t.Fatalf("UpsertSubscriptionSource conflict returned fake id: got %s want %s", s2.ID, s1.ID)
	}
	c1, err := db.UpsertTGSourceChannel(TGSourceChannel{ChatRef: "@r12chan", Title: "C1", Priority: 0, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if c1.Priority != 0 {
		t.Fatalf("expected P0 priority preserved, got %d", c1.Priority)
	}
	c2, err := db.UpsertTGSourceChannel(TGSourceChannel{ChatRef: "@r12chan", Title: "C2", Priority: 0, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if c2.ID != c1.ID {
		t.Fatalf("UpsertTGSourceChannel conflict returned fake id: got %s want %s", c2.ID, c1.ID)
	}

	// 8. PruneOldRecords trims terminal subscription candidates and offline jobs.
	oldISO := time.Now().UTC().AddDate(0, 0, -45).Format(time.RFC3339)
	_, err = db.SQL().Exec(`INSERT INTO subscription_candidates(id,subscription_id,fingerprint,origin,kind,title,url,status,created_at,updated_at) VALUES('old_c',?,'fp_old','tg','magnet','old','magnet:?xt=urn:btih:0000','rejected',?,?)`, sub.ID, oldISO, oldISO)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.SQL().Exec(`INSERT INTO subscription_offline_jobs(id,subscription_id,storage_id,provider,remote_task_id,magnet_url,target_dir,status,created_at,updated_at) VALUES('old_j',?,'st_r12','pan123','1','magnet:?x','/','completed',?,?)`, sub.ID, oldISO, oldISO)
	if err != nil {
		t.Fatal(err)
	}
	db.PruneOldRecords()
	var oldCand, oldJob int
	_ = db.SQL().QueryRow(`SELECT COUNT(*) FROM subscription_candidates WHERE id='old_c'`).Scan(&oldCand)
	_ = db.SQL().QueryRow(`SELECT COUNT(*) FROM subscription_offline_jobs WHERE id='old_j'`).Scan(&oldJob)
	if oldCand != 0 || oldJob != 0 {
		t.Fatalf("PruneOldRecords did not clean terminal subscription rows: cand=%d job=%d", oldCand, oldJob)
	}
}

func TestRound12LegacyCandidateUniqueMigration(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "legacy.db")
	db, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	// Replace subscription_candidates with legacy schema having global UNIQUE(fingerprint).
	for _, q := range []string{
		`DROP TABLE subscription_candidates`,
		`CREATE TABLE subscription_candidates (
		  id TEXT PRIMARY KEY,
		  subscription_id TEXT NOT NULL,
		  fingerprint TEXT NOT NULL UNIQUE,
		  origin TEXT NOT NULL,
		  origin_ref TEXT NOT NULL DEFAULT '',
		  kind TEXT NOT NULL,
		  title TEXT NOT NULL,
		  url TEXT NOT NULL,
		  pass_code TEXT NOT NULL DEFAULT '',
		  info_hash TEXT NOT NULL DEFAULT '',
		  share_file_ids_json TEXT NOT NULL DEFAULT '[]',
		  episodes_json TEXT NOT NULL DEFAULT '[]',
		  has_zh_sub INTEGER NOT NULL DEFAULT 0,
		  quality_rank INTEGER NOT NULL DEFAULT 3,
		  size_bytes INTEGER NOT NULL DEFAULT 0,
		  seeds INTEGER NOT NULL DEFAULT -1,
		  activity_label TEXT NOT NULL DEFAULT '',
		  confidence REAL NOT NULL DEFAULT 0,
		  score REAL NOT NULL DEFAULT 0,
		  status TEXT NOT NULL DEFAULT 'pending_approval',
		  decision_note TEXT NOT NULL DEFAULT '',
		  raw_meta_json TEXT NOT NULL DEFAULT '{}',
		  created_at TEXT NOT NULL,
		  updated_at TEXT NOT NULL,
		  FOREIGN KEY (subscription_id) REFERENCES subscriptions(id) ON DELETE CASCADE
		)`,
	} {
		if _, err := db.SQL().Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.SaveSubscription(Subscription{ID: "sub_a", Title: "A", PrimaryStorageID: "local-default", PrimaryDstPath: "/a", Status: "airing"}); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if _, err := db.SaveSubscription(Subscription{ID: "sub_b", Title: "B", PrimaryStorageID: "local-default", PrimaryDstPath: "/b", Status: "airing"}); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	now := nowISO()
	if _, err := db.SQL().Exec(`INSERT INTO subscription_candidates(id,subscription_id,fingerprint,origin,kind,title,url,created_at,updated_at) VALUES('c1','sub_a','shared_fp','tg','magnet','T','m',?,?)`, now, now); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	_ = db.Close()

	// Re-open runs migration.
	db2, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()

	// Same fingerprint in a different subscription must now succeed!
	if _, err := db2.SQL().Exec(`INSERT INTO subscription_candidates(id,subscription_id,fingerprint,origin,kind,title,url,created_at,updated_at) VALUES('c2','sub_b','shared_fp','tg','magnet','T','m',?,?)`, now, now); err != nil {
		t.Fatalf("expected cross-subscription same fingerprint allowed after migration: %v", err)
	}
	// Duplicate fingerprint inside the SAME subscription must still fail!
	if _, err := db2.SQL().Exec(`INSERT INTO subscription_candidates(id,subscription_id,fingerprint,origin,kind,title,url,created_at,updated_at) VALUES('c3','sub_a','shared_fp','tg','magnet','T','m',?,?)`, now, now); err == nil {
		t.Fatal("expected duplicate fingerprint within same subscription to be rejected")
	}
	var cnt int
	_ = db2.SQL().QueryRow(`SELECT COUNT(*) FROM subscription_candidates`).Scan(&cnt)
	if cnt != 2 {
		t.Fatalf("expected 2 rows preserved across migration, got %d", cnt)
	}
	_ = fmt.Sprint(cnt)
}
