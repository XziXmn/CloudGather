package store

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func TestPhase1SchemaMigrationRuleGroupsHistoryAndDefaults(t *testing.T) {
	// 1. Simulate a legacy DB missing the 21 new subscription columns and priority column.
	dbPath := filepath.Join(t.TempDir(), "legacy.db")
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	legacyDDL := `
	CREATE TABLE subscriptions (
	  id TEXT PRIMARY KEY,
	  title TEXT NOT NULL,
	  aliases_json TEXT NOT NULL DEFAULT '[]',
	  media_type TEXT NOT NULL DEFAULT 'tv',
	  year INTEGER NOT NULL DEFAULT 0,
	  season_num INTEGER NOT NULL DEFAULT 1,
	  tmdb_id INTEGER NOT NULL DEFAULT 0,
	  bgm_id INTEGER NOT NULL DEFAULT 0,
	  imdb_id TEXT NOT NULL DEFAULT '',
	  primary_storage_id TEXT NOT NULL,
	  primary_dst_path TEXT NOT NULL,
	  secondary_storage_id TEXT NOT NULL DEFAULT '',
	  secondary_dst_path TEXT NOT NULL DEFAULT '',
	  routing_policy TEXT NOT NULL DEFAULT 'prefer_primary',
	  linked_pipeline_id TEXT NOT NULL DEFAULT '',
	  auto_mode TEXT NOT NULL DEFAULT 'auto',
	  zh_only INTEGER NOT NULL DEFAULT 1,
	  min_quality TEXT NOT NULL DEFAULT '1080p',
	  min_seeds INTEGER NOT NULL DEFAULT 5,
	  allow_upgrade INTEGER NOT NULL DEFAULT 0,
	  schedule_override_json TEXT NOT NULL DEFAULT '{}',
	  status TEXT NOT NULL DEFAULT 'airing',
	  window_state TEXT NOT NULL DEFAULT 'UPCOMING',
	  window_retry_count INTEGER NOT NULL DEFAULT 0,
	  last_check_at TEXT NOT NULL DEFAULT '',
	  next_check_at TEXT NOT NULL DEFAULT '',
	  last_error TEXT NOT NULL DEFAULT '',
	  created_at TEXT NOT NULL,
	  updated_at TEXT NOT NULL
	);
	CREATE TABLE subscription_episodes (
	  id TEXT PRIMARY KEY,
	  subscription_id TEXT NOT NULL,
	  season_num INTEGER NOT NULL,
	  episode_num INTEGER NOT NULL,
	  title TEXT NOT NULL DEFAULT '',
	  air_date TEXT NOT NULL DEFAULT '',
	  status TEXT NOT NULL DEFAULT 'upcoming',
	  target_storage_id TEXT NOT NULL DEFAULT '',
	  landed_path TEXT NOT NULL DEFAULT '',
	  landed_file_id TEXT NOT NULL DEFAULT '',
	  landed_size INTEGER NOT NULL DEFAULT 0,
	  quality_rank INTEGER NOT NULL DEFAULT 9,
	  has_zh_sub INTEGER NOT NULL DEFAULT 0,
	  source_origin TEXT NOT NULL DEFAULT '',
	  updated_at TEXT NOT NULL,
	  UNIQUE(subscription_id, season_num, episode_num)
	);
	INSERT INTO subscriptions (id,title,primary_storage_id,primary_dst_path,created_at,updated_at)
	VALUES ('old_sub','老剧迁移测试','st_1','/tv/old','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z');
	`
	if _, err := rawDB.Exec(legacyDDL); err != nil {
		t.Fatal(err)
	}
	_ = rawDB.Close()

	// 2. Open with Cirro store.Open -> triggers idempotent column migrations + preset rule groups.
	db, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open legacy DB failed: %v", err)
	}
	defer db.Close()

	oldSub, err := db.GetSubscription("old_sub")
	if err != nil || oldSub.Title != "老剧迁移测试" || oldSub.StartEpisode != 1 {
		t.Fatalf("legacy row lost or bad defaults: %+v err=%v", oldSub, err)
	}

	// 3. Preset rule groups seeded cleanly (3 defaults).
	groups, err := db.ListFilterRuleGroups()
	if err != nil || len(groups) != 3 {
		t.Fatalf("expected 3 seeded rule groups, got %d (err=%v)", len(groups), err)
	}
	customRG, err := db.SaveFilterRuleGroup(FilterRuleGroup{
		Name:       "测试自定义组",
		MediaType:  "tv",
		Category:   "国漫",
		RuleString: "4K & CNSUB > 1080P & CNSUB",
		SortOrder:  5,
	})
	if err != nil {
		t.Fatalf("SaveFilterRuleGroup failed: %v", err)
	}
	if _, err := db.SaveFilterRuleGroup(FilterRuleGroup{Name: "测试自定义组", RuleString: "4K"}); err == nil {
		t.Fatalf("duplicate rule group name must fail")
	}
	if err := db.DeleteFilterRuleGroup(customRG.ID); err != nil {
		t.Fatalf("DeleteFilterRuleGroup failed: %v", err)
	}

	// 4. Full round-trip for new Subscription fields & MarkEpisodeVerifiedWithPriority.
	s, err := db.SaveSubscription(Subscription{
		ID:                  "sub_mp1",
		Title:               "测试番剧",
		MediaType:           "anime",
		Year:                2026,
		SeasonNum:           2,
		TMDBID:              12345,
		PrimaryStorageID:    "st_1",
		PrimaryDstPath:      "/anime/test",
		PosterURL:           "https://image.tmdb.org/t/p/w500/p.jpg",
		BackdropURL:         "https://image.tmdb.org/t/p/w1280/b.jpg",
		VoteAverage:         8.9,
		Overview:            "测试简介",
		Keyword:             "测试 关键词",
		Quality:             "WEB-?DL",
		Resolution:          "4k|2160p",
		Effect:              "HDR",
		IncludeRegex:        "CNSUB|中字",
		ExcludeRegex:        "CAM",
		FilterGroupIDs:      []string{"rg_4k_zh"},
		CustomWords:         "测试别名 => 测试番剧",
		SourceSites:         []string{"tg:@duck_pan", "hgeme"},
		StartEpisode:        13,
		TotalEpisode:        24,
		ManualTotalEpisode:  true,
		LackEpisode:         12,
		EpisodeGroup:        "eg_abc",
		SearchIntervalHours: 6,
		AllowUpgrade:        true,
		BestVersionFull:     true,
		CurrentPriority:     70,
	})
	if err != nil {
		t.Fatalf("SaveSubscription new fields failed: %v", err)
	}
	got, err := db.GetSubscription(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.StartEpisode != 13 || got.TotalEpisode != 24 || !got.ManualTotalEpisode || !got.BestVersionFull || got.CurrentPriority != 70 || got.SearchIntervalHours != 6 || len(got.FilterGroupIDs) != 1 || len(got.SourceSites) != 2 {
		t.Fatalf("new fields mismatch: %+v", got)
	}
	if err := db.MarkEpisodeVerifiedWithPriority(s.ID, 2, 13, "st_1", "/anime/test/E13.mkv", "f1", 500, 0, true, 70, "tg"); err != nil {
		t.Fatal(err)
	}
	// Lower priority must not downgrade recorded episode priority.
	if err := db.MarkEpisodeVerifiedWithPriority(s.ID, 2, 13, "st_1", "/anime/test/E13b.mkv", "f2", 500, 1, true, 40, "tg"); err != nil {
		t.Fatal(err)
	}
	eps, _ := db.ListSubscriptionEpisodes(s.ID)
	if len(eps) != 1 || eps[0].Priority != 70 {
		t.Fatalf("expected priority preserved at 70, got %+v", eps)
	}

	// 5. Reset clears progress & priority while keeping filter rules & manual total episodes.
	if err := db.ResetSubscriptionProgress(s.ID); err != nil {
		t.Fatalf("ResetSubscriptionProgress failed: %v", err)
	}
	afterReset, _ := db.GetSubscription(s.ID)
	if afterReset.CurrentPriority != 0 || !afterReset.ManualTotalEpisode || afterReset.LackEpisode != 12 || afterReset.Keyword != "测试 关键词" {
		t.Fatalf("reset mismatch: %+v", afterReset)
	}
	epsReset, _ := db.ListSubscriptionEpisodes(s.ID)
	if len(epsReset) != 1 || epsReset[0].Priority != 0 || epsReset[0].Status != "missing" {
		t.Fatalf("reset episode mismatch: %+v", epsReset)
	}

	// 6. Archive into history (mark completed, keep active) and list/delete.
	hist, err := db.ArchiveSubscription(s.ID, "completed", false)
	if err != nil {
		t.Fatalf("ArchiveSubscription failed: %v", err)
	}
	histList, err := db.ListSubscriptionHistory("anime", "测试番剧", 20, 0)
	if err != nil || len(histList) != 1 || histList[0].ID != hist.ID {
		t.Fatalf("ListSubscriptionHistory mismatch: %+v err=%v", histList, err)
	}
	if err := db.DeleteSubscriptionHistory(hist.ID); err != nil {
		t.Fatal(err)
	}

	// 7. DefaultSubscribeConfigs round-trip.
	if err := db.SaveDefaultSubscribeConfigs(map[string]DefaultSubscribeConfig{
		"tv": {AutoMode: "ask_first", MinQuality: "4k", FilterGroupIDs: []string{"rg_4k_zh"}},
	}); err != nil {
		t.Fatal(err)
	}
	cfgs, err := db.GetDefaultSubscribeConfigs()
	if err != nil || cfgs["tv"].MinQuality != "4k" || cfgs["tv"].AutoMode != "ask_first" {
		t.Fatalf("DefaultSubscribeConfigs mismatch: %+v err=%v", cfgs, err)
	}

	// 8. Composite candidate fingerprint allows same fingerprint on different subscriptions.
	c1, ok1, err := db.UpsertSubscriptionCandidate(SubscriptionCandidate{SubscriptionID: "old_sub", Fingerprint: "shared_fp", Origin: "tg", Kind: "share_123", Title: "A", URL: "u"})
	if err != nil || !ok1 || c1.SubscriptionID != "old_sub" {
		t.Fatalf("upsert c1 failed: %v", err)
	}
	c2, ok2, err := db.UpsertSubscriptionCandidate(SubscriptionCandidate{SubscriptionID: s.ID, Fingerprint: "shared_fp", Origin: "tg", Kind: "share_123", Title: "B", URL: "u"})
	if err != nil || !ok2 || c2.SubscriptionID != s.ID {
		t.Fatalf("upsert c2 failed: %v", err)
	}
	dup, okDup, err := db.UpsertSubscriptionCandidate(SubscriptionCandidate{SubscriptionID: s.ID, Fingerprint: "shared_fp", Origin: "tg", Kind: "share_123", Title: "B", URL: "u"})
	if err != nil || okDup || dup.SubscriptionID != s.ID {
		t.Fatalf("expected composite duplicate match on %s, got %+v ok=%v err=%v", s.ID, dup, okDup, err)
	}
}
