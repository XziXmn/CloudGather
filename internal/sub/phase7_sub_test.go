package sub

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestTGPublic_CallbackFailedDuringFirstBatchZeroLoss(t *testing.T) {
	db := p6OpenSubDB(t)
	var pageHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pageHits.Add(1)
		before, _ := strconv.Atoi(r.URL.Query().Get("before"))
		if before <= 0 || before > 36 {
			before = 36
		}
		hi := before - 1
		lo := hi - 4
		if lo < 1 {
			lo = 1
		}
		var sb strings.Builder
		sb.WriteString(`<html><body>`)
		if lo > 1 {
			fmt.Fprintf(&sb, `<a class="tme_messages_more" href="/s/testchan?before=%d">more</a>`, lo)
		}
		for id := lo; id <= hi; id++ {
			fmt.Fprintf(&sb, `<div class="tgme_widget_message" data-post="testchan/%d"><div class="tgme_widget_message_text">Show magnet:?xt=urn:btih:%040d</div></div>`, id, id)
		}
		sb.WriteString(`</body></html>`)
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(sb.String()))
	}))
	defer srv.Close()

	_ = db.SavePlugin("ext_src_tg", true, map[string]any{"mode": "public_web", "baseUrl": srv.URL + "/s", "timeoutSec": 5})
	_, _ = db.UpsertTGSourceChannel(store.TGSourceChannel{
		ChatRef: "testchan", Title: "Test", Enabled: true, DriveTags: []string{"magnet"}, LastCursorISO: "msg:1",
	})
	seen := make(map[string]bool)
	var fail15 atomic.Bool
	fail15.Store(true)
	cb := func(_ context.Context, _, msgID, _ string) error {
		if msgID == "15" && fail15.Swap(false) {
			return fmt.Errorf("callback failed on 15")
		}
		seen[msgID] = true
		return nil
	}
	for round := 0; round < 4; round++ {
		if _, _, err := PollPublicChannels(context.Background(), db, cb); err != nil {
			t.Fatal(err)
		}
	}
	if pageHits.Load() == 0 {
		t.Fatal("expected HTTP server hit")
	}
	if !seen["15"] {
		t.Fatal("message 15 MUST be delivered after retry")
	}
	if len(seen) != 34 {
		t.Fatalf("expected 34/34 messages delivered across 4 rounds, got %d", len(seen))
	}
}

func TestSchedule_SearchIntervalWithMissingStrikeNotCompleted(t *testing.T) {
	now := time.Now().UTC()
	subObj := store.Subscription{
		MediaType:           "movie",
		SeasonNum:           1,
		TotalEpisode:        1,
		SearchIntervalHours: 6,
		AllowUpgrade:        false,
	}
	eps := []store.SubscriptionEpisode{
		{SeasonNum: 1, EpisodeNum: 1, Status: "verified", MissingStrikes: 1},
	}
	st, _, _, _ := ComputeNextCheck(subObj, eps, now, true)
	if st == "COMPLETED" {
		t.Fatalf("fixed-interval subscription with MissingStrikes=1 MUST NOT transition to COMPLETED")
	}
	// Strike on another season must NOT block current season completion.
	epsOtherSeason := []store.SubscriptionEpisode{
		{SeasonNum: 1, EpisodeNum: 1, Status: "verified", MissingStrikes: 0},
		{SeasonNum: 2, EpisodeNum: 1, Status: "verified", MissingStrikes: 1},
	}
	st2, _, _, _ := ComputeNextCheck(subObj, epsOtherSeason, now, true)
	if st2 != "COMPLETED" {
		t.Fatalf("expected COMPLETED when only another season has MissingStrikes=1, got %s", st2)
	}
}

func TestOfflineUpgrade_Priority2TruncatedRetryAndDepth3(t *testing.T) {
	db := p6OpenSubDB(t)
	st, _ := db.SaveStorage(store.Storage{Name: "P", DriverType: "guangya", Enabled: true})
	sec, _ := db.SaveStorage(store.Storage{Name: "S", DriverType: "guangya", Enabled: true})
	subObj, _ := db.SaveSubscription(store.Subscription{
		Title: "Dune", Year: 2021, MediaType: "tv", SeasonNum: 1,
		PrimaryStorageID: st.ID, PrimaryDstPath: "/",
		SecondaryStorageID: sec.ID, SecondaryDstPath: "/",
		AllowUpgrade: true,
	})

	// Test season_num > 0 cleans up legacy season_num == 0 placeholder row in MarkEpisodeVerifiedWithPriority.
	_ = db.SetEpisodeStatus(subObj.ID, 0, 1, "missing")
	if err := db.MarkEpisodeVerifiedWithPriority(subObj.ID, 1, 1, st.ID, "/Dune.S01E01.mkv", "f1", 100, 1, true, 80, "share"); err != nil {
		t.Fatal(err)
	}
	eps, _ := db.ListSubscriptionEpisodes(subObj.ID)
	if len(eps) != 1 || eps[0].SeasonNum != 1 {
		t.Fatalf("expected legacy season_num=0 row cleaned up, got %+v", eps)
	}

	// Test secondary mirror offline failure updates subscription last_mirror_status=failed.
	_, err := db.CreateOfflineJob(store.SubscriptionOfflineJob{
		SubscriptionID: subObj.ID, StorageID: sec.ID, Provider: "guangya", RemoteTaskID: "sec-fail-1",
		MagnetURL: "magnet:?xt=urn:btih:sec1", TargetDir: "/", Episodes: []int{1}, Status: "running",
	})
	if err != nil {
		t.Fatal(err)
	}
	secDrv := &p6OffDisk{taskStatus: "failed"}
	eng := NewEngine(db, nil, func(store.Storage) (storage.Driver, error) { return secDrv, nil })
	defer eng.Stop()
	eng.PollOfflineJobs(context.Background())

	gotSub, _ := db.GetSubscription(subObj.ID)
	if gotSub.LastMirrorStatus != "failed" {
		t.Fatalf("expected secondary mirror failure to set LastMirrorStatus=failed, got %q", gotSub.LastMirrorStatus)
	}

	// Test RetryOfflineJob re-captures snapshot when List succeeds with existing file,
	// and writes __truncated__ fail-closed sentinel when List fails.
	secDrv.mu.Lock()
	secDrv.items = []storage.Entry{{Name: "Dune.S01E01.mkv", Path: "/Dune.S01E01.mkv", FileID: "f1", SizeByte: 100}}
	secDrv.mu.Unlock()
	oldJob, err := db.CreateOfflineJob(store.SubscriptionOfflineJob{
		SubscriptionID: subObj.ID, StorageID: st.ID, Provider: "guangya", RemoteTaskID: "old-rt",
		MagnetURL: "magnet:?xt=urn:btih:retry1", TargetDir: "/", Episodes: []int{1}, Status: "failed",
		PreSnapshotJSON: `{"/Old.mkv":true}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	retried, err := eng.RetryOfflineJob(context.Background(), oldJob.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(retried.PreSnapshotJSON, "Dune.S01E01.mkv") {
		t.Fatalf("expected RetryOfflineJob to re-capture PreSnapshotJSON, got %q", retried.PreSnapshotJSON)
	}
	secDrv.mu.Lock()
	secDrv.listErr = fmt.Errorf("transient list error")
	secDrv.mu.Unlock()
	oldJob2, err := db.CreateOfflineJob(store.SubscriptionOfflineJob{
		SubscriptionID: subObj.ID, StorageID: st.ID, Provider: "guangya", RemoteTaskID: "old-rt-2",
		MagnetURL: "magnet:?xt=urn:btih:retry2", TargetDir: "/", Episodes: []int{1}, Status: "failed",
		PreSnapshotJSON: `{"/Old.mkv":true}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	retried2, err := eng.RetryOfflineJob(context.Background(), oldJob2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(retried2.PreSnapshotJSON, `"__truncated__":true`) {
		t.Fatalf("expected RetryOfflineJob to store __truncated__ sentinel on List failure, got %q", retried2.PreSnapshotJSON)
	}
}
