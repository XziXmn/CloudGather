package store

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// --- merged from round12_persistence_test.go ---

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

// --- merged from round13b_store_index_test.go ---

func TestRound13BIndexesAndAuditQueryPlanAndBatchedPrune(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "r13b_store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// 1. Hot indexes exist.
	for _, idx := range []string{"idx_file_states_fid", "idx_file_states_rel", "idx_audit_created_asc"} {
		var name string
		if err := db.sql.QueryRow(`SELECT name FROM sqlite_master WHERE type='index' AND name=?`, idx).Scan(&name); err != nil {
			t.Fatalf("missing index %s: %v", idx, err)
		}
	}

	// 2. ListAuditLogs query plan should NOT use Temp B-Tree for ORDER BY.
	rows, err := db.sql.Query(`EXPLAIN QUERY PLAN SELECT a.id,a.actor,a.actor_kind,a.scope,a.action,a.undo_id,a.undone,a.created_at,COALESCE(u.payload_json,'')
		FROM audit_logs a LEFT JOIN undo_journal u ON a.undo_id = u.id
		ORDER BY a.created_at DESC, a.rowid DESC LIMIT 50`)
	if err != nil {
		t.Fatal(err)
	}
	var plans []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if serr := rows.Scan(&id, &parent, &notused, &detail); serr != nil {
			_ = rows.Close()
			t.Fatal(serr)
		}
		plans = append(plans, detail)
	}
	_ = rows.Close()
	joined := strings.Join(plans, " | ")
	if strings.Contains(strings.ToUpper(joined), "TEMP B-TREE FOR ORDER BY") {
		t.Fatalf("unexpected TEMP B-TREE FOR ORDER BY in plan: %s", joined)
	}

	// 3. Same-second audit rows preserve reverse insertion order.
	sameTS := time.Now().UTC().Format(time.RFC3339)
	for i := 1; i <= 3; i++ {
		if _, err := db.sql.Exec(
			`INSERT INTO audit_logs(id,actor,actor_kind,scope,action,undo_id,undone,created_at) VALUES(?,?,?,?,?,?,0,?)`,
			fmt.Sprintf("au_r13b_%d", i), "me", "human", "test", fmt.Sprintf("act_%d", i), "", sameTS,
		); err != nil {
			t.Fatal(err)
		}
	}
	items, err := db.ListAuditLogs(3)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 3 || items[0].Action != "act_3" || items[2].Action != "act_1" {
		t.Fatalf("expected reverse order act_3..act_1, got %+v", items)
	}

	// 4. Batched PruneOldRecords trims old undo payload and excess subscription_history.
	oldTS := time.Now().UTC().AddDate(0, 0, -10).Format(time.RFC3339)
	if _, err := db.sql.Exec(`INSERT INTO undo_journal(id,operation_id,actor,payload_json,undone_at,created_at) VALUES('u_old','op','me','{"a":1}','',?)`, oldTS); err != nil {
		t.Fatal(err)
	}
	db.PruneOldRecords()
	var payload string
	if err := db.sql.QueryRow(`SELECT payload_json FROM undo_journal WHERE id='u_old'`).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	if payload != "{}" {
		t.Fatalf("expected old undo payload cleared to '{}', got %q", payload)
	}
}

// --- merged from round14b_fts_cjk_test.go ---

func TestRound14BFTSChineseSubstringAndSpecialChars(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "r14b_fts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if err := db.ReplaceMediaAssets([]MediaAsset{
		{ID: "a1", MediaType: "movie", Title: "流浪地球2", Year: 2023, LocalPath: "/movies/流浪地球2.mkv", State: "OK"},
		{ID: "a2", MediaType: "movie", Title: "Dune", Year: 2021, LocalPath: "/movies/Dune.mkv", State: "OK"},
	}); err != nil {
		t.Fatal(err)
	}

	got, err := db.ListMediaAssets("ALL", "地球")
	if err != nil {
		t.Fatalf("ListMediaAssets CJK failed: %v", err)
	}
	if len(got) != 1 || got[0].Title != "流浪地球2" {
		t.Fatalf("expected 1 match 流浪地球2 for query '地球', got %+v", got)
	}

	if _, err := db.ListMediaAssets("ALL", `"""`); err != nil {
		t.Fatalf("expected quotes query not to error, got %v", err)
	}
}

// --- merged from round15b_plugin_proxy_test.go ---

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

// --- merged from wave_b_store_test.go ---

func TestWaveBStorePersistenceHardening(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(filepath.Join(dir, "wave_b_store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// 1. OriginalLang & ScheduleOverride atomic partial updates do not clobber poster/overview
	subObj, err := db.SaveSubscription(Subscription{
		Title: "国产剧测试", MediaType: "tv", SeasonNum: 0,
		PrimaryStorageID: "st_1", PrimaryDstPath: "/tv",
	})
	if err != nil {
		t.Fatal(err)
	}
	if subObj.SeasonNum != 1 {
		t.Fatalf("expected SeasonNum normalized to 1, got %d", subObj.SeasonNum)
	}
	_ = db.UpdateSubscriptionMetadata(subObj.ID, "https://image.tmdb.org/p.jpg", "", 8.5, "简介", 24, true)
	_ = db.UpdateSubscriptionOriginalLang(subObj.ID, "zh")
	_ = db.UpdateSubscriptionScheduleOverride(subObj.ID, `{"showEnded":true}`)
	got, _ := db.GetSubscription(subObj.ID)
	if got.PosterURL != "https://image.tmdb.org/p.jpg" || got.Overview != "简介" || got.OriginalLang != "zh" || got.ScheduleOverrideJSON != `{"showEnded":true}` {
		t.Fatalf("partial updates clobbered fields: %+v", got)
	}

	// 2. MarkEpisodeVerifiedWithPriority never erases landed_path or downgrades priority metadata
	_ = db.MarkEpisodeVerifiedWithPriority(subObj.ID, 1, 1, "st_1", "/tv/ep1_4k.mkv", "f1", 5000, 0, true, 100, "share")
	_ = db.MarkEpisodeVerifiedWithPriority(subObj.ID, 1, 1, "st_1", "", "", 0, 2, false, 40, "reconcile")
	eps, _ := db.ListSubscriptionEpisodes(subObj.ID)
	if len(eps) != 1 || eps[0].LandedPath != "/tv/ep1_4k.mkv" || eps[0].Priority != 100 || eps[0].QualityRank != 0 || !eps[0].HasZhSub {
		t.Fatalf("low-priority/empty-path write corrupted verified episode: %+v", eps)
	}

	// 3. ResetSubscriptionProgress clears candidates, source snapshots, and running offline jobs
	_, _, _ = db.UpsertSubscriptionCandidate(SubscriptionCandidate{
		SubscriptionID: subObj.ID, Fingerprint: "fp_1", Kind: "share_123", Title: "c1", URL: "u1", Status: "rejected",
	})
	src, _ := db.UpsertSubscriptionSource(SubscriptionSource{
		SubscriptionID: subObj.ID, SourceType: "share_123", SourceURL: "https://www.123pan.cn/s/reset", SnapshotJSON: `{"seenIds":{"a":true}}`, Status: "active",
	})
	job, _ := db.CreateOfflineJob(SubscriptionOfflineJob{
		SubscriptionID: subObj.ID, StorageID: "st_1", Provider: "pan123", RemoteTaskID: "tk1", MagnetURL: "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567", TargetDir: "/tv", Status: "running",
	})
	if err := db.ResetSubscriptionProgress(subObj.ID); err != nil {
		t.Fatal(err)
	}
	if cands, _ := db.ListSubscriptionCandidates(subObj.ID, ""); len(cands) != 0 {
		t.Fatalf("expected candidates cleared on reset, got %d", len(cands))
	}
	srcs, _ := db.ListSubscriptionSources(subObj.ID)
	if len(srcs) != 1 || srcs[0].ID != src.ID || srcs[0].SnapshotJSON != "{}" {
		t.Fatalf("expected source kept with snapshot cleared, got %+v", srcs)
	}
	if jAfter, _ := db.GetOfflineJob(job.ID); jAfter.Status != "failed" {
		t.Fatalf("expected active offline job marked failed on reset, got %s", jAfter.Status)
	}

	// 4. UpsertTGSourceChannel edits chatRef without PK conflict and allows clearing title
	ch, err := db.UpsertTGSourceChannel(TGSourceChannel{ChatRef: "@old_ch", Title: "旧备注", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	ch.ChatRef = "@new_ch"
	ch.Title = ""
	ch2, err := db.UpsertTGSourceChannel(ch)
	if err != nil {
		t.Fatalf("editing chatRef failed: %v", err)
	}
	if ch2.ID != ch.ID || ch2.ChatRef != "@new_ch" || ch2.Title != "" {
		t.Fatalf("unexpected updated TG channel: %+v", ch2)
	}

	// 5. EnqueueUpgradeDeletionItem deduplicates blocked items WITHOUT reopening them to ready.
	_ = db.EnqueueUpgradeDeletionItem(subObj.ID, subObj.Title, "st_1", "/tv/old.mkv", "st_1", "/tv/new1.mkv", "r1", 100, 72)
	items, _ := db.ListCleanupQueue()
	if len(items) != 1 {
		t.Fatalf("expected 1 cleanup item, got %d", len(items))
	}
	_ = db.UpdateCleanupStatus(items[0].ID, "blocked", "temp")
	_ = db.EnqueueUpgradeDeletionItem(subObj.ID, subObj.Title, "st_1", "/tv/old.mkv", "st_1", "/tv/new2.mkv", "r2", 200, 72)
	itemsAfter, _ := db.ListCleanupQueue()
	if len(itemsAfter) != 1 || itemsAfter[0].Status != "blocked" || !strings.Contains(itemsAfter[0].MetaJSON, "/tv/new2.mkv") {
		t.Fatalf("expected blocked item deduplicated, kept blocked, and merged refs, got %+v", itemsAfter)
	}

	// 6. GetLatestSubscriptionHistoryByOriginalID
	if _, err := db.ArchiveSubscription(subObj.ID, "manual", true); err != nil {
		t.Fatal(err)
	}
	hist, err := db.GetLatestSubscriptionHistoryByOriginalID(subObj.ID)
	if err != nil || hist.PrimaryDstPath != "/tv" {
		t.Fatalf("expected archived history found by original ID, got %+v err=%v", hist, err)
	}
}

// --- merged from wave_e_store_test.go ---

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

// --- merged from wave_i_store_test.go ---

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

// --- merged from wave_l2_migrate_index_cascade_test.go ---

func TestWaveL2MigrateV1ValidationIdempotencyAndDryRunDedup(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// 1. Missing directory returns error.
	if _, err := db.MigrateV1Config(filepath.Join(dir, "does-not-exist"), false); err == nil {
		t.Fatal("expected error for missing V1 directory")
	}

	v1Dir := filepath.Join(dir, "v1")
	if err := os.MkdirAll(v1Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(v1Dir, "system.json"), []byte(`{"sync_retry_count":7,"max_concurrent_storages":4}`), 0o644)
	_ = os.WriteFile(filepath.Join(v1Dir, "extensions.json"), []byte(`{"subtitle":"srt,ass"}`), 0o644)
	_ = os.WriteFile(filepath.Join(v1Dir, "tasks.json"), []byte(`{"tasks":[],"delete_queue":[{"path":"/dup/a.mkv"}]}`), 0o644)
	_ = os.WriteFile(filepath.Join(v1Dir, "delete_queue.json"), []byte(`[{"path":"/dup/a.mkv"},{"path":"/uniq/b.mkv"}]`), 0o644)
	_ = os.WriteFile(filepath.Join(v1Dir, "strm_tasks.json"), []byte(`[{"id":"s1","name":"STRM1","source_dir":"/a","target_dir":"/b"}]`), 0o644)

	// 2. dryRun deduplicates delete_queue across files and previews systemSettingsMigrated.
	dryRep, err := db.MigrateV1Config(v1Dir, true)
	if err != nil {
		t.Fatalf("dryRun migrate: %v", err)
	}
	if !dryRep.SystemSettingsMigrated || dryRep.FrozenCleanups != 2 {
		t.Fatalf("unexpected dryRun report: %+v", dryRep)
	}

	realRep, err := db.MigrateV1Config(v1Dir, false)
	if err != nil {
		t.Fatalf("real migrate: %v", err)
	}
	if realRep.FrozenCleanups != dryRep.FrozenCleanups || !realRep.SystemSettingsMigrated {
		t.Fatalf("dryRun/real mismatch: dry=%+v real=%+v", dryRep, realRep)
	}

	// STRM task has no hardcoded "飞牛影视" and populates standard modules.
	pl, err := db.GetPipeline("v1_strm_s1")
	if err != nil {
		t.Fatalf("get migrated strm pipeline: %v", err)
	}
	if len(pl.Modules) == 0 {
		t.Fatalf("expected non-empty Modules on migrated STRM task: %+v", pl)
	}
	for _, s := range pl.Refresh.Servers {
		if s == "飞牛影视" {
			t.Fatalf("migrated STRM task must not hardcode 飞牛影视: %+v", pl.Refresh.Servers)
		}
	}

	// 3. Re-running migration MUST NOT overwrite modified V2 system settings.
	sys, _ := db.GetSystemSettings()
	sys.MaxRetries = 9
	sys.SubExts = []string{"vtt"}
	if err := db.SaveSystemSettings(sys); err != nil {
		t.Fatal(err)
	}
	rep2, err := db.MigrateV1Config(v1Dir, false)
	if err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	if rep2.SystemSettingsMigrated {
		t.Fatalf("expected second migration to skip system settings, got %+v", rep2)
	}
	sysAfter, _ := db.GetSystemSettings()
	if sysAfter.MaxRetries != 9 || len(sysAfter.SubExts) != 1 || sysAfter.SubExts[0] != "vtt" {
		t.Fatalf("V2 system settings overwritten on second migration: %+v", sysAfter)
	}
}

func TestWaveL2SQLiteIndexesAndQueryPlans(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	checkUsesIndex := func(label, q string, args ...any) {
		t.Helper()
		rows, err := db.SQL().Query("EXPLAIN QUERY PLAN "+q, args...)
		if err != nil {
			t.Fatalf("%s explain failed: %v", label, err)
		}
		defer rows.Close()
		var details []string
		for rows.Next() {
			var id, parent, notused int
			var detail string
			if err := rows.Scan(&id, &parent, &notused, &detail); err == nil {
				details = append(details, detail)
			}
		}
		joined := strings.Join(details, " | ")
		if !strings.Contains(joined, "USING INDEX") && !strings.Contains(joined, "USING COVERING INDEX") {
			t.Fatalf("%s query did not use an index: %s", label, joined)
		}
	}

	checkUsesIndex("HasAnyStrmHistory", `SELECT EXISTS(SELECT 1 FROM file_states WHERE pipeline_id=? AND status='STRM_SYNCED' LIMIT 1)`, "p1")
	checkUsesIndex("ListOfflineJobsAll", `SELECT id FROM subscription_offline_jobs ORDER BY updated_at DESC LIMIT 50`)
	checkUsesIndex("ListSubscriptionHistoryAll", `SELECT id FROM subscription_history ORDER BY completed_at DESC LIMIT 50 OFFSET 0`)
	checkUsesIndex("ListMediaAssetsState", `SELECT id FROM media_assets WHERE state=? ORDER BY title ASC LIMIT 200`, "OK")
	checkUsesIndex("SubCandCleanup", `SELECT id FROM subscription_candidates WHERE status=? AND updated_at<?`, "rejected", "2026-01-01")
}

func TestWaveL2CascadeCleanupAndDeleteGuards(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	stDef, err := db.SaveStorage(Storage{ID: "st_def", Name: "st-def", DriverType: "local", Enabled: true, Config: StorageConfig{RootPath: dir}})
	if err != nil {
		t.Fatal(err)
	}
	stUp, err := db.SaveStorage(Storage{ID: "st_up", Name: "st-up", DriverType: "local", Enabled: true, Config: StorageConfig{RootPath: dir}})
	if err != nil {
		t.Fatal(err)
	}

	// 1. DeleteStorage blocked by DefaultSubscribeConfigs.
	if err := db.SaveDefaultSubscribeConfigs(map[string]DefaultSubscribeConfig{
		"tv": {PrimaryStorageID: stDef.ID, PrimaryDstPath: "/"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteStorage(stDef.ID); err == nil || !strings.Contains(err.Error(), "默认订阅模板") {
		t.Fatalf("expected DeleteStorage blocked by default subscribe config, got %v", err)
	}

	// 2. DeleteStorage blocked by active sub_upgrade deletion_queue entry.
	rg, err := db.SaveFilterRuleGroup(FilterRuleGroup{Name: "测试专属规则组", RuleString: "4K > 1080P"})
	if err != nil {
		t.Fatal(err)
	}
	sub1, err := db.SaveSubscription(Subscription{
		ID:               "sub_del_1",
		Title:            "剧1",
		MediaType:        "tv",
		PrimaryStorageID: stUp.ID,
		PrimaryDstPath:   "/",
		FilterGroupIDs:   []string{rg.ID},
		Status:           "airing",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.EnqueueUpgradeDeletionItem(sub1.ID, sub1.Title, stUp.ID, "/old1.mkv", stUp.ID, "/new1.mkv", "upg", 100, 72); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteStorage(stUp.ID); err == nil || !strings.Contains(err.Error(), "活跃洗版清理项") {
		t.Fatalf("expected DeleteStorage blocked by active sub_upgrade queue, got %v", err)
	}

	// 3. DeleteFilterRuleGroup scrubs dangling IDs from subscriptions.filter_group_ids_json.
	if err := db.DeleteFilterRuleGroup(rg.ID); err != nil {
		t.Fatalf("DeleteFilterRuleGroup: %v", err)
	}
	subAfterRG, err := db.GetSubscription(sub1.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(subAfterRG.FilterGroupIDs) != 0 {
		t.Fatalf("expected deleted rule group scrubbed from subscription, got %+v", subAfterRG.FilterGroupIDs)
	}

	// 4. DeleteSubscription cascades active sub_upgrade deletion_queue items.
	if err := db.DeleteSubscription(sub1.ID); err != nil {
		t.Fatal(err)
	}
	qAfterDel, _ := db.ListCleanupQueue()
	for _, it := range qAfterDel {
		if it.TaskID == sub1.ID {
			t.Fatalf("expected sub_upgrade cleanup item removed on DeleteSubscription, found %+v", it)
		}
	}

	// 5. ArchiveSubscription(removeActive=true) cascades active sub_upgrade deletion_queue items.
	sub2, err := db.SaveSubscription(Subscription{
		ID:               "sub_arc_2",
		Title:            "剧2",
		MediaType:        "tv",
		PrimaryStorageID: stUp.ID,
		PrimaryDstPath:   "/",
		Status:           "airing",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.EnqueueUpgradeDeletionItem(sub2.ID, sub2.Title, stUp.ID, "/old2.mkv", stUp.ID, "/new2.mkv", "upg", 100, 72); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ArchiveSubscription(sub2.ID, "manual", true); err != nil {
		t.Fatalf("ArchiveSubscription: %v", err)
	}
	qAfterArc, _ := db.ListCleanupQueue()
	foundUpgrade := false
	for _, it := range qAfterArc {
		if it.TaskID == sub2.ID {
			foundUpgrade = true
		}
	}
	if !foundUpgrade {
		t.Fatalf("expected pending sub_upgrade cleanup item preserved on ArchiveSubscription(removeActive=true), got %+v", qAfterArc)
	}
}

// --- merged from wave_m2b_assets_unicode_test.go ---

func TestWaveM2B_ReplaceMediaAssetsUnderPrefixUnicodeNoDuplicates(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	initial := []MediaAsset{
		{ID: "a1", MediaType: "tv", Title: "Élite", LocalPath: "/media/Élite/S01E01.mkv", State: "OK"},
		{ID: "a2", MediaType: "tv", Title: "Pokémon", LocalPath: "/media/Pokémon/S01E01.mkv", State: "OK"},
		{ID: "a3", MediaType: "movie", Title: "Other", LocalPath: "/media/Other/A.mkv", State: "OK"},
	}
	if err := db.ReplaceMediaAssets(initial); err != nil {
		t.Fatal(err)
	}

	// Re-audit Élite using lowercase scope prefix; old non-ASCII row must be replaced, not duplicated.
	updated := []MediaAsset{
		{ID: "a1_new", MediaType: "tv", Title: "Élite", LocalPath: "/media/Élite/S01E01.mkv", State: "OK"},
	}
	if err := db.ReplaceMediaAssetsUnderPrefix("/media/élite", updated); err != nil {
		t.Fatal(err)
	}

	stats, err := db.GetMediaAssetStats()
	if err != nil {
		t.Fatal(err)
	}
	if stats["total"] != 3 {
		t.Fatalf("expected total=3 (no duplicate for non-ASCII path), got %+v", stats)
	}
	// Replace Pokémon too using different casing
	if err := db.ReplaceMediaAssetsUnderPrefix("/media/pokémon", []MediaAsset{
		{ID: "a2_new", MediaType: "tv", Title: "Pokémon", LocalPath: "/media/Pokémon/S01E01.mkv", State: "OK"},
	}); err != nil {
		t.Fatal(err)
	}
	stats2, err := db.GetMediaAssetStats()
	if err != nil {
		t.Fatal(err)
	}
	if stats2["total"] != 3 {
		t.Fatalf("expected total=3 after Pokémon replace, got %+v", stats2)
	}
}

// --- merged from wave_m3_rule_group_cleanup_test.go ---

func TestWaveM3_DeleteFilterRuleGroupCleansDefaultSubscribeConfigs(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	g1, err := db.SaveFilterRuleGroup(FilterRuleGroup{Name: "G1", RuleString: "4K"})
	if err != nil {
		t.Fatal(err)
	}
	g2, err := db.SaveFilterRuleGroup(FilterRuleGroup{Name: "G2", RuleString: "HDR"})
	if err != nil {
		t.Fatal(err)
	}
	st, err := db.SaveStorage(Storage{Name: "S", DriverType: "local", Enabled: true, Config: StorageConfig{RootPath: t.TempDir()}})
	if err != nil {
		t.Fatal(err)
	}
	subItem, err := db.SaveSubscription(Subscription{
		Title:            "Show",
		MediaType:        "tv",
		PrimaryStorageID: st.ID,
		PrimaryDstPath:   "/",
		FilterGroupIDs:   []string{g1.ID, g2.ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SaveDefaultSubscribeConfigs(map[string]DefaultSubscribeConfig{
		"tv": {PrimaryStorageID: st.ID, PrimaryDstPath: "/", FilterGroupIDs: []string{g1.ID, g2.ID}},
	}); err != nil {
		t.Fatal(err)
	}

	if err := db.DeleteFilterRuleGroup(g1.ID); err != nil {
		t.Fatal(err)
	}
	gotSub, err := db.GetSubscription(subItem.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(gotSub.FilterGroupIDs) != 1 || gotSub.FilterGroupIDs[0] != g2.ID {
		t.Fatalf("expected subscription filter groups [%s], got %+v", g2.ID, gotSub.FilterGroupIDs)
	}
	defs, err := db.GetDefaultSubscribeConfigs()
	if err != nil {
		t.Fatal(err)
	}
	if got := defs["tv"].FilterGroupIDs; len(got) != 1 || got[0] != g2.ID {
		t.Fatalf("expected default template filter groups [%s], got %+v", g2.ID, got)
	}
}

// --- merged from wave_n1_pipeline_scope_test.go ---

func TestPipelinePrefixNoCollisionOnDeleteAndLookup(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Reject reserved separator in user-defined pipeline ID.
	if _, err := db.SavePipeline(Pipeline{ID: "bad::id", Name: "bad"}); err == nil {
		t.Fatal("expected SavePipeline to reject ID containing '::'")
	}

	pBase, err := db.SavePipeline(Pipeline{
		ID:   "pl",
		Name: "Base",
		Workflow: &WorkflowSpec{
			Version: 2,
			Nodes: []WorkflowNode{
				{ID: "n1", Type: "strm_gen", Enabled: true},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	pSibling, err := db.SavePipeline(Pipeline{ID: "pl_4k", Name: "Sibling4K"})
	if err != nil {
		t.Fatal(err)
	}

	// Write scoped states for pBase (both new :: format and legacy _n1 format) and unrelated pSibling.
	if err := db.UpsertFileStateWithRemote(pBase.ID+"::n1", "/out/A.strm", "f1", "/remote/base-new/A.mkv", 10, 1, "", "STRM_SYNCED"); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertFileStateWithRemote(pBase.ID+"_n1", "/out/Legacy.strm", "f2", "/remote/base-legacy/Legacy.mkv", 10, 1, "", "STRM_SYNCED"); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertFileStateWithRemote(pSibling.ID, "/out/OnlySibling.strm", "f3", "/remote/4k/OnlySibling.mkv", 10, 1, "", "STRM_SYNCED"); err != nil {
		t.Fatal(err)
	}

	// Lookup for pBase must NEVER leak pSibling's remote_path.
	if rp, err := db.GetRemotePathForFileState(pBase.ID, "/out/OnlySibling.strm", "f3"); err != nil || rp != "" {
		t.Fatalf("expected no cross-pipeline lookup leak, got %q err=%v", rp, err)
	}
	// Lookup for pBase still finds both new :: scope and exact legacy workflow node scope.
	if rp, err := db.GetRemotePathForFileState(pBase.ID, "/out/A.strm", ""); err != nil || rp != "/remote/base-new/A.mkv" {
		t.Fatalf("expected new :: scoped lookup hit, got %q err=%v", rp, err)
	}
	if rp, err := db.GetRemotePathForFileState(pBase.ID, "/out/Legacy.strm", ""); err != nil || rp != "/remote/base-legacy/Legacy.mkv" {
		t.Fatalf("expected legacy scoped lookup hit, got %q err=%v", rp, err)
	}

	// Deleting pBase must remove its ::n1 and _n1 states while leaving pSibling intact.
	if err := db.DeletePipeline(pBase.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, ex, _ := db.GetFileStateErr(pBase.ID+"::n1", "/out/A.strm"); ex {
		t.Fatal("expected pBase::n1 deleted")
	}
	if _, _, ex, _ := db.GetFileStateErr(pBase.ID+"_n1", "/out/Legacy.strm"); ex {
		t.Fatal("expected pBase_n1 legacy state deleted")
	}
	if _, _, ex, err := db.GetFileStateErr(pSibling.ID, "/out/OnlySibling.strm"); err != nil || !ex {
		t.Fatalf("expected sibling pipeline pl_4k file_state preserved, exists=%v err=%v", ex, err)
	}
}

// --- merged from wave_p1_store_test.go ---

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

// --- merged from wave_p2_migrate_test.go ---

func TestWaveP2MigrateDryRunWithoutDBAndWarnings(t *testing.T) {
	dir := t.TempDir()
	v1Dir := filepath.Join(dir, "v1")
	_ = os.MkdirAll(v1Dir, 0o755)
	_ = os.WriteFile(filepath.Join(v1Dir, "openlist.json"), []byte(`{corrupt json`), 0o644)
	_ = os.WriteFile(filepath.Join(v1Dir, "extensions.json"), []byte(`{"subtitle":" , , "}`), 0o644)
	_ = os.WriteFile(filepath.Join(v1Dir, "tasks.json"), []byte(`{"tasks":[{"id":"t1","name":"短周期","schedule_type":"interval","interval":10}]}`), 0o644)
	_ = os.WriteFile(filepath.Join(v1Dir, "strm_tasks.json"), []byte(`{"tasks":[{"id":"s1","name":"缺失源任务","src_storage":"missing_cloud"}]}`), 0o644)

	rep, err := PreviewV1ConfigWithoutDB(v1Dir)
	if err != nil {
		t.Fatal(err)
	}
	if rep.ImportedTasks != 2 {
		t.Fatalf("expected 2 imported tasks in preview, got %d", rep.ImportedTasks)
	}
	joined := strings.Join(rep.Warnings, " | ")
	if !strings.Contains(joined, "openlist.json") {
		t.Fatalf("expected corrupt JSON warning for openlist.json, got %q", joined)
	}
	if !strings.Contains(joined, "missing_cloud") {
		t.Fatalf("expected missing source storage warning during dry-run, got %q", joined)
	}

	// Real migration keeps default SubExts when extensions.json has empty tokens and switches interval<60 to cron.
	db, err := Open(filepath.Join(dir, "wave_p2_mig.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	origSys, _ := db.GetSystemSettings()
	if _, err := db.MigrateV1Config(v1Dir, false); err != nil {
		t.Fatal(err)
	}
	afterSys, _ := db.GetSystemSettings()
	if len(origSys.SubExts) > 0 && len(afterSys.SubExts) == 0 {
		t.Fatal("expected empty comma extension string NOT to wipe default SubExts")
	}
	pl, err := db.GetPipeline("v1_sync_t1")
	if err != nil {
		t.Fatal(err)
	}
	if pl.ScheduleMode != "cron" {
		t.Fatalf("expected interval<60 fallback to scheduleMode=cron, got %q", pl.ScheduleMode)
	}
}

// --- merged from wave_q1_store_test.go ---

func TestWaveQ1RuntimeGuardClearStatesAndDeleteRefs(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "wave_q1_store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// 1. SavePipeline protects live running/queued state and preserves LastRun.
	_, err = db.SavePipeline(Pipeline{
		ID:           "p_live",
		Name:         "运行中任务",
		Steps:        []string{"backup"},
		Enabled:      true,
		Status:       "idle",
		ScheduleMode: "manual",
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = db.UpdatePipelineStatus("p_live", "running", "strm", "2026-12-29 07:00", "2026-12-30 07:00")
	saved, err := db.SavePipeline(Pipeline{
		ID:           "p_live",
		Name:         "运行中任务改名",
		Steps:        []string{"backup"},
		Enabled:      false,
		Status:       "paused",
		ActiveStep:   "",
		LastRun:      "",
		ScheduleMode: "manual",
	})
	if err != nil {
		t.Fatal(err)
	}
	if saved.Status != "running" || saved.ActiveStep != "strm" || saved.LastRun != "2026-12-29 07:00" {
		t.Fatalf("expected running state & lastRun preserved, got status=%q step=%q last=%q", saved.Status, saved.ActiveStep, saved.LastRun)
	}

	// 2. FormatRunRecordForDisplay populates Empty, Bytes, Start, Duration.
	r := FormatRunRecordForDisplay(RunRecord{
		Status:     "ok",
		OK:         0,
		Fail:       0,
		BytesTotal: 0,
		Start:      "2026-12-29T07:00:00Z",
	})
	if !r.Empty || r.Bytes == "" || strings.Contains(r.Start, "T") {
		t.Fatalf("unexpected formatted run record: %+v", r)
	}
	rq := FormatRunRecordForDisplay(RunRecord{Status: "queued", BytesTotal: 1024})
	if rq.Duration != "排队中" || rq.Bytes == "" {
		t.Fatalf("unexpected formatted queued run record: %+v", rq)
	}

	// 3. ClearPipelineFileStates clears Workflow v2 sharded p.ID::nodeID rows.
	if err := db.UpsertFileState("p_live", "/a.strm", "STRM_SYNCED", 10, 1, "", ""); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertFileState("p_live::n1", "/b.strm", "STRM_SYNCED", 10, 1, "", ""); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertFileState("other_p::n1", "/c.strm", "STRM_SYNCED", 10, 1, "", ""); err != nil {
		t.Fatal(err)
	}
	if err := db.ClearPipelineFileStates("p_live"); err != nil {
		t.Fatal(err)
	}
	var pCnt, otherCnt int
	_ = db.SQL().QueryRow(`SELECT COUNT(*) FROM file_states WHERE pipeline_id LIKE 'p_live%'`).Scan(&pCnt)
	_ = db.SQL().QueryRow(`SELECT COUNT(*) FROM file_states WHERE pipeline_id='other_p::n1'`).Scan(&otherCnt)
	if pCnt != 0 || otherCnt != 1 {
		t.Fatalf("expected p_live* cleared (0) and other_p kept (1), got %d / %d", pCnt, otherCnt)
	}

	// 4. DeletePipeline clears dangling LinkedPipelineID in DefaultSubscribeConfigs.
	if err := db.SaveDefaultSubscribeConfigs(map[string]DefaultSubscribeConfig{
		"tv": {LinkedPipelineID: "p_live"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.DeletePipeline("p_live"); err != nil {
		t.Fatal(err)
	}
	defs, err := db.GetDefaultSubscribeConfigs()
	if err != nil {
		t.Fatal(err)
	}
	if defs["tv"].LinkedPipelineID != "" {
		t.Fatalf("expected LinkedPipelineID cleared on DeletePipeline, got %q", defs["tv"].LinkedPipelineID)
	}

	// 5. DeleteStorage blocks removal when referenced by non-upgrade v2_verified deletion_queue target_ref.
	st, err := db.SaveStorage(Storage{ID: "st_q1", Name: "Q1", DriverType: "local", Config: StorageConfig{RootPath: t.TempDir()}, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.EnqueueCleanup(CleanupItem{
		TaskID:    "p_x",
		Task:      "X",
		File:      "/src/a.mkv",
		TargetRef: st.ID + ":/dst/a.mkv",
		Status:    "ready",
		Origin:    "v2_verified",
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteStorage(st.ID); err == nil {
		t.Fatal("expected DeleteStorage blocked by active v2_verified cleanup target_ref")
	}
}

// --- Wave 45 regression tests ---

func TestWave45SetEpisodeStatusUpsertsWithoutDowngradingVerified(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	sub, err := db.SaveSubscription(Subscription{
		Title: "TestShow", MediaType: "tv", PrimaryStorageID: "s1", PrimaryDstPath: "/tv", Status: "active",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetEpisodeStatus(sub.ID, 1, 7, "offline_pending"); err != nil {
		t.Fatalf("SetEpisodeStatus upsert failed: %v", err)
	}
	eps, err := db.ListSubscriptionEpisodes(sub.ID)
	if err != nil || len(eps) != 1 || eps[0].EpisodeNum != 7 || eps[0].Status != "offline_pending" {
		t.Fatalf("expected episode 7 upserted as offline_pending, got err=%v eps=%+v", err, eps)
	}
	if err := db.MarkEpisodeVerified(sub.ID, 1, 7, "s1", "/tv/ep7.mkv", "f7", 1024, 1, true, "test"); err != nil {
		t.Fatal(err)
	}
	if err := db.SetEpisodeStatus(sub.ID, 1, 7, "offline_pending"); err != nil {
		t.Fatal(err)
	}
	eps, _ = db.ListSubscriptionEpisodes(sub.ID)
	if len(eps) != 1 || eps[0].Status != "verified" {
		t.Fatalf("expected verified episode not to be downgraded, got %+v", eps)
	}
}

// --- Wave 46 regression tests ---

func TestWave46FailedCandidateReentersReviewAfterCooldown(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	sub, err := db.SaveSubscription(Subscription{
		Title: "CooldownShow", MediaType: "tv", PrimaryStorageID: "s1", PrimaryDstPath: "/tv", Status: "active",
	})
	if err != nil {
		t.Fatal(err)
	}
	c, created, err := db.UpsertSubscriptionCandidate(SubscriptionCandidate{
		SubscriptionID: sub.ID,
		Fingerprint:    "fp-cooldown-1",
		Origin:         "tg",
		Kind:           "share_123",
		Title:          "CooldownShow S01E01 1080p",
		URL:            "https://www.123pan.com/s/test",
		Status:         "needs_ai_review",
	})
	if err != nil || !created {
		t.Fatalf("initial upsert failed: created=%v err=%v", created, err)
	}
	if err := db.UpdateCandidateDecision(c.ID, "failed", "temp error"); err != nil {
		t.Fatal(err)
	}
	updated, reentered, err := db.UpsertSubscriptionCandidate(SubscriptionCandidate{
		SubscriptionID: sub.ID,
		Fingerprint:    "fp-cooldown-1",
		Origin:         "tg",
		Kind:           "share_123",
		Title:          "CooldownShow S01E01 1080p",
		URL:            "https://www.123pan.com/s/test",
		Status:         "needs_ai_review",
		DecisionNote:   "retry after cooldown",
	})
	if err != nil || !reentered {
		t.Fatalf("expected failed candidate to re-enter review: reentered=%v err=%v", reentered, err)
	}
	if updated.Status != "needs_ai_review" {
		t.Fatalf("expected status reset to needs_ai_review, got %q", updated.Status)
	}
}

// --- Wave 60 regression tests ---

func TestWave60SanitizeURLSecretsMalformedUserinfo(t *testing.T) {
	got := SanitizeURLSecrets("http://admin:SecretPass@host:badport/path?token=abc")
	if strings.Contains(got, "SecretPass") || strings.Contains(got, "token=abc") {
		t.Fatalf("SanitizeURLSecrets leaked credentials on malformed URL: %q", got)
	}
}
