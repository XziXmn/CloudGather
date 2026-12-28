package store

import (
	"path/filepath"
	"testing"
)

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

	// 5. EnqueueUpgradeDeletionItem deduplicates blocked items
	_ = db.EnqueueUpgradeDeletionItem(subObj.ID, subObj.Title, "st_1", "/tv/old.mkv", "st_1", "/tv/new1.mkv", "r1", 100, 72)
	items, _ := db.ListCleanupQueue()
	if len(items) != 1 {
		t.Fatalf("expected 1 cleanup item, got %d", len(items))
	}
	_ = db.UpdateCleanupStatus(items[0].ID, "blocked", "temp")
	_ = db.EnqueueUpgradeDeletionItem(subObj.ID, subObj.Title, "st_1", "/tv/old.mkv", "st_1", "/tv/new2.mkv", "r2", 200, 72)
	itemsAfter, _ := db.ListCleanupQueue()
	if len(itemsAfter) != 1 || itemsAfter[0].TargetRef != "st_1:/tv/new2.mkv" {
		t.Fatalf("expected blocked item deduplicated & updated, got %+v", itemsAfter)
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
