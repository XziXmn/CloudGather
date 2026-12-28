package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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
	for _, it := range qAfterArc {
		if it.TaskID == sub2.ID {
			t.Fatalf("expected sub_upgrade cleanup item removed on ArchiveSubscription(removeActive=true), found %+v", it)
		}
	}
}
