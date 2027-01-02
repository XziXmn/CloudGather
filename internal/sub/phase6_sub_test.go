package sub

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

type p6SubDisk struct {
	storage.Driver
	mu         sync.Mutex
	items      []storage.Entry
	statByPath map[string]storage.Entry
	statErr    error
	listErr    error
}

func (d *p6SubDisk) Ping(context.Context) (int64, error) { return 1, nil }
func (d *p6SubDisk) List(context.Context, string) ([]storage.Entry, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.listErr != nil {
		return nil, d.listErr
	}
	return append([]storage.Entry(nil), d.items...), nil
}
func (d *p6SubDisk) Stat(_ context.Context, p string) (storage.Entry, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.statErr != nil {
		return storage.Entry{}, d.statErr
	}
	if d.statByPath != nil {
		if e, ok := d.statByPath[p]; ok {
			return e, nil
		}
		return storage.Entry{}, os.ErrNotExist
	}
	return storage.Entry{}, os.ErrNotExist
}

func p6OpenSubDB(t *testing.T) *store.DB {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "p6sub.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestEnqueueUpgradeCleanups_NewFileReplacedOrTruncatedSkipped(t *testing.T) {
	for _, tc := range []string{"newIDChanged", "sizeShrank", "statError"} {
		t.Run(tc, func(t *testing.T) {
			db := p6OpenSubDB(t)
			st, _ := db.SaveStorage(store.Storage{Name: "C", DriverType: "guangya", Enabled: true})
			subObj, _ := db.SaveSubscription(store.Subscription{Title: "S", MediaType: "tv", SeasonNum: 1, PrimaryStorageID: st.ID, PrimaryDstPath: "/", AllowUpgrade: true})
			disk := &p6SubDisk{
				statByPath: map[string]storage.Entry{
					"/old.mkv": {FileID: "old-id", SizeByte: 100, Hash: "h-old"},
					"/new.mkv": {FileID: "new-id", SizeByte: 200, Hash: "h-new"},
				},
			}
			switch tc {
			case "newIDChanged":
				disk.statByPath["/new.mkv"] = storage.Entry{FileID: "other-id", SizeByte: 200, Hash: "h-new"}
			case "sizeShrank":
				disk.statByPath["/new.mkv"] = storage.Entry{FileID: "new-id", SizeByte: 0, Hash: "h-new"}
			case "statError":
				delete(disk.statByPath, "/new.mkv")
			}
			eng := NewEngine(db, nil, func(store.Storage) (storage.Driver, error) { return disk, nil })
			defer eng.Stop()
			prev := map[int]store.SubscriptionEpisode{
				1: {SubscriptionID: subObj.ID, SeasonNum: 1, EpisodeNum: 1, Status: "verified", TargetStorageID: st.ID, LandedPath: "/old.mkv", LandedFileID: "old-id", LandedSize: 100},
			}
			eng.enqueueUpgradeCleanups(context.Background(), subObj, "/", st.ID, prev, map[int]bool{1: true}, []upgradeCleanupCandidate{
				{ep: 1, path: "/new.mkv", fid: "new-id", size: 200, prev: prev[1], hasPrv: true},
			}, "test")
			q, _ := db.ListCleanupQueue()
			if len(q) != 0 {
				t.Fatalf("case %s MUST NOT enqueue cleanup, got %+v", tc, q)
			}
		})
	}
}

type p6OffDisk struct {
	p6SubDisk
	taskStatus string
	taskFileID string
}

func (d *p6OffDisk) ResolveOffline(context.Context, string) (storage.OfflineResolveResult, error) {
	return storage.OfflineResolveResult{}, storage.ErrNotSupported
}
func (d *p6OffDisk) CreateOfflineTask(context.Context, storage.OfflineCreateRequest) (storage.OfflineTask, error) {
	return storage.OfflineTask{TaskID: "rt-new", Status: "running"}, nil
}
func (d *p6OffDisk) ListOfflineTasks(context.Context, int, int) ([]storage.OfflineTask, bool, error) {
	return nil, false, nil
}
func (d *p6OffDisk) GetOfflineTask(_ context.Context, id string) (storage.OfflineTask, error) {
	return storage.OfflineTask{TaskID: id, Status: d.taskStatus, FileID: d.taskFileID, Progress: 100}, nil
}
func (d *p6OffDisk) DeleteOfflineTask(context.Context, []string, bool) error { return nil }

func TestOfflineUpgrade_Priority2RequiresBeforeSnapshotDiff(t *testing.T) {
	for _, tc := range []struct {
		name string
		snap string
	}{
		{name: "exact_old_snapshot", snap: `{"/Dune.S01E01.1080p.mkv":true}`},
		{name: "truncated_sentinel", snap: `{"__truncated__":true}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := p6OpenSubDB(t)
			st, _ := db.SaveStorage(store.Storage{Name: "C", DriverType: "guangya", Enabled: true})
			subObj, _ := db.SaveSubscription(store.Subscription{Title: "Dune", Year: 2021, MediaType: "tv", SeasonNum: 1, PrimaryStorageID: st.ID, PrimaryDstPath: "/", AllowUpgrade: true})
			_ = db.MarkEpisodeVerifiedWithPriority(subObj.ID, 1, 1, st.ID, "/Dune.S01E01.720p.mkv", "f-720", 500, 2, false, 10, "share")
			_, err := db.CreateOfflineJob(store.SubscriptionOfflineJob{
				SubscriptionID: subObj.ID, StorageID: st.ID, Provider: "guangya", RemoteTaskID: "rt1",
				MagnetURL: "magnet:?xt=urn:btih:1234", TargetDir: "/", Episodes: []int{1}, Status: "running",
				PreSnapshotJSON: tc.snap,
			})
			if err != nil {
				t.Fatal(err)
			}
			disk := &p6OffDisk{
				p6SubDisk: p6SubDisk{
					items: []storage.Entry{
						{Name: "Dune.S01E01.1080p.mkv", Path: "/Dune.S01E01.1080p.mkv", FileID: "f-old-1080", SizeByte: 1000},
					},
					statByPath: map[string]storage.Entry{
						"/Dune.S01E01.720p.mkv":  {FileID: "f-720", SizeByte: 500, Hash: "h720"},
						"/Dune.S01E01.1080p.mkv": {FileID: "f-old-1080", SizeByte: 1000, Hash: "h1080"},
					},
				},
				taskStatus: "completed",
			}
			eng := NewEngine(db, nil, func(store.Storage) (storage.Driver, error) { return disk, nil })
			defer eng.Stop()
			eng.PollOfflineJobs(context.Background())

			q, _ := db.ListCleanupQueue()
			if len(q) != 0 {
				t.Fatalf("case %s: pre-existing file MUST NOT be treated as new upgrade or enqueue cleanup: %+v", tc.name, q)
			}
			jobs, _ := db.ListOfflineJobsBySubscription(subObj.ID, 5)
			if len(jobs) == 0 || jobs[0].Status == "archived" {
				t.Fatalf("case %s: offline job must not archive off pre-existing file, got %+v", tc.name, jobs)
			}
		})
	}
}

func TestExecuteCandidate_ShareExplicitEpsUsesPerFileChoice(t *testing.T) {
	db := p6OpenSubDB(t)
	st, _ := db.SaveStorage(store.Storage{Name: "C", DriverType: "guangya", Enabled: true})
	subObj, _ := db.SaveSubscription(store.Subscription{
		Title: "Show", Year: 2024, MediaType: "tv", SeasonNum: 1, TotalEpisode: 1,
		PrimaryStorageID: st.ID, PrimaryDstPath: "/", AllowUpgrade: true,
	})
	// Already verified at 1080p (priority 60). Candidate claims 4K in title, but share file is 720p.
	_ = db.MarkEpisodeVerifiedWithPriority(subObj.ID, 1, 1, st.ID, "/Show.S01E01.1080p.mkv", "f-old", 1000, 1, true, 60, "share")
	fakeShare := &p6ShareDrv{
		entries: []storage.ShareEntry{{FileID: "f-720", Name: "Show.S01E01.720p.mkv", RelPath: "/Show.S01E01.720p.mkv", SizeByte: 500}},
	}
	eng := NewEngine(db, nil, func(store.Storage) (storage.Driver, error) { return fakeShare, nil })
	defer eng.Stop()
	prevEps := map[int]store.SubscriptionEpisode{
		1: {SubscriptionID: subObj.ID, SeasonNum: 1, EpisodeNum: 1, Status: "verified", TargetStorageID: st.ID, LandedPath: "/Show.S01E01.1080p.mkv", LandedFileID: "f-old", LandedSize: 1000, QualityRank: 1, HasZhSub: true, Priority: 60},
	}
	err := eng.executeCandidate(context.Background(), subObj, Candidate{
		ID: "c1", Kind: "share_guangya", Title: "Show S01E01 4K 2160p 中字", URL: "https://guangyapan.com/s/abc",
		Episodes: []int{1}, QualityRank: 0, HasChineseSub: true,
	}, prevEps)
	if err == nil {
		t.Fatal("share with inflated 4K title but 720p actual file MUST be rejected")
	}
	if fakeShare.saved.Load() {
		t.Fatal("SaveShare must not be called for downgraded actual file")
	}
}

type p6ShareDrv struct {
	storage.Driver
	entries []storage.ShareEntry
	saved   atomic.Bool
}

func (d *p6ShareDrv) Capabilities() storage.Capabilities { return storage.Capabilities{CanShare: true} }
func (d *p6ShareDrv) Ping(context.Context) (int64, error) { return 1, nil }
func (d *p6ShareDrv) ParseShare(string) (storage.ShareRef, error) {
	return storage.ShareRef{ShareID: "abc", Provider: "guangya"}, nil
}
func (d *p6ShareDrv) ListShare(context.Context, storage.ShareRef, storage.ShareListOptions) (storage.ShareListResult, error) {
	return storage.ShareListResult{Entries: d.entries}, nil
}
func (d *p6ShareDrv) SaveShare(context.Context, storage.ShareRef, []string, string) (storage.ShareSaveResult, error) {
	d.saved.Store(true)
	return storage.ShareSaveResult{Completed: true}, nil
}

func TestSubEngine_MagnetActivityNoRecursiveRLockDeadlock(t *testing.T) {
	db := p6OpenSubDB(t)
	eng := NewEngine(db, nil, nil)
	defer eng.Stop()
	done := make(chan struct{})
	go func() {
		defer close(done)
		var wg sync.WaitGroup
		for i := 0; i < 4; i++ {
			wg.Add(2)
			go func() {
				defer wg.Done()
				for j := 0; j < 200; j++ {
					eng.SetProviders()
				}
			}()
			go func() {
				defer wg.Done()
				for j := 0; j < 200; j++ {
					_ = eng.getProviders()
				}
			}()
		}
		wg.Wait()
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("deadlock detected between SetProviders and getProviders")
	}
}

func TestReconcileDisk_PositiveStatResetsStrikes(t *testing.T) {
	db := p6OpenSubDB(t)
	disk := &p6SubDisk{statByPath: map[string]storage.Entry{}}
	st, _ := db.SaveStorage(store.Storage{Name: "C", DriverType: "guangya", Enabled: true})
	subObj, _ := db.SaveSubscription(store.Subscription{Title: "Planet Earth", Year: 2020, MediaType: "tv", SeasonNum: 1, TotalEpisode: 1, PrimaryStorageID: st.ID, PrimaryDstPath: "/"})
	_ = db.MarkEpisodeVerifiedWithPriority(subObj.ID, 1, 1, st.ID, "/Planet.Earth.S01E01.mkv", "fid-1", 10, 1, false, 80, "reconcile")
	eng := NewEngine(db, nil, func(store.Storage) (storage.Driver, error) { return disk, nil })
	defer eng.Stop()

	// Round 1: Stat returns ErrNotExist -> strikes=1, still verified.
	_, m1, _ := eng.reconcileDisk(context.Background(), subObj)
	if m1[1].Status != "verified" || m1[1].MissingStrikes != 1 {
		t.Fatalf("round 1 expected verified strikes=1, got %+v", m1[1])
	}
	// Round 2: Stat returns OK -> strikes reset to 0.
	disk.mu.Lock()
	disk.statByPath["/Planet.Earth.S01E01.mkv"] = storage.Entry{FileID: "fid-1", SizeByte: 10}
	disk.mu.Unlock()
	_, m2, _ := eng.reconcileDisk(context.Background(), subObj)
	if m2[1].Status != "verified" || m2[1].MissingStrikes != 0 {
		t.Fatalf("round 2 positive Stat MUST reset strikes=0, got %+v", m2[1])
	}
	// Round 3: Stat returns ErrNotExist again -> strikes=1, STILL verified.
	disk.mu.Lock()
	delete(disk.statByPath, "/Planet.Earth.S01E01.mkv")
	disk.mu.Unlock()
	_, m3, _ := eng.reconcileDisk(context.Background(), subObj)
	if m3[1].Status != "verified" || m3[1].MissingStrikes != 1 {
		t.Fatalf("round 3 expected verified strikes=1, got %+v", m3[1])
	}
}

func TestReconcileDisk_SingleEpisodeAndDirReplacement(t *testing.T) {
	db := p6OpenSubDB(t)
	disk := &p6SubDisk{statByPath: map[string]storage.Entry{
		"/Movie.2024.mkv": {FileID: "d-1", IsDir: true},
	}}
	st, _ := db.SaveStorage(store.Storage{Name: "C", DriverType: "guangya", Enabled: true})
	subObj, _ := db.SaveSubscription(store.Subscription{Title: "Movie", Year: 2024, MediaType: "movie", SeasonNum: 1, TotalEpisode: 1, PrimaryStorageID: st.ID, PrimaryDstPath: "/"})
	_ = db.MarkEpisodeVerifiedWithPriority(subObj.ID, 1, 1, st.ID, "/Movie.2024.mkv", "f-1", 10, 1, false, 80, "reconcile")
	eng := NewEngine(db, nil, func(store.Storage) (storage.Driver, error) { return disk, nil })
	defer eng.Stop()

	_, m1, _ := eng.reconcileDisk(context.Background(), subObj)
	if m1[1].Status != "verified" || m1[1].MissingStrikes != 1 {
		t.Fatalf("directory replacement round 1 must keep verified with strikes=1, got %+v", m1[1])
	}
	_, m2, _ := eng.reconcileDisk(context.Background(), subObj)
	if m2[1].Status != "missing" {
		t.Fatalf("directory replacement round 2 must roll back to missing, got %+v", m2[1])
	}
}

func TestReconcileDisk_SeasonZeroNoDuplicateConflictRow(t *testing.T) {
	db := p6OpenSubDB(t)
	disk := &p6SubDisk{items: []storage.Entry{{Name: "Show.S01E01.mkv", Path: "/Show.S01E01.mkv", FileID: "f1", SizeByte: 100}}}
	st, _ := db.SaveStorage(store.Storage{Name: "C", DriverType: "guangya", Enabled: true})
	subObj, _ := db.SaveSubscription(store.Subscription{Title: "Show", MediaType: "tv", SeasonNum: 1, TotalEpisode: 1, PrimaryStorageID: st.ID, PrimaryDstPath: "/"})
	_ = db.MarkEpisodeVerifiedWithPriority(subObj.ID, 0, 1, st.ID, "/Show.S01E01.mkv", "f0", 50, 2, false, 10, "reconcile")
	_ = db.SetEpisodeStatus(subObj.ID, 0, 1, "missing")
	eng := NewEngine(db, nil, func(store.Storage) (storage.Driver, error) { return disk, nil })
	defer eng.Stop()
	if _, _, err := eng.reconcileDisk(context.Background(), subObj); err != nil {
		t.Fatal(err)
	}
	eps, _ := db.ListSubscriptionEpisodes(subObj.ID)
	if len(eps) != 1 {
		t.Fatalf("reclaiming legacy season_num=0 episode must NOT create duplicate rows, got %+v", eps)
	}
}

func TestTGPublicPoll_BackfillSevenPagesAcrossRounds(t *testing.T) {
	db := p6OpenSubDB(t)
	// Serve posts 1..35 (5 posts per page => 7 pages above watermark 0; set initial watermark=1).
	renderPage := func(before int) string {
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
		return sb.String()
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := strconv.Atoi(r.URL.Query().Get("before"))
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(renderPage(b)))
	}))
	defer srv.Close()

	_ = db.SavePlugin("ext_src_tg", true, map[string]any{"mode": "public_web", "baseUrl": srv.URL + "/s", "timeoutSec": 5})
	ch, _ := db.UpsertTGSourceChannel(store.TGSourceChannel{
		ChatRef: "testchan", Title: "Test", Enabled: true, DriveTags: []string{"magnet"}, LastCursorISO: "msg:1",
	})
	seen := make(map[string]bool)
	onMsg := func(_ context.Context, _, msgID, _ string) error {
		seen[msgID] = true
		return nil
	}
	// Round 1: fetches 5 pages (msg 12..35), persists backfill cursor before=12, high=35.
	if _, _, err := PollPublicChannels(context.Background(), db, onMsg); err != nil {
		t.Fatal(err)
	}
	chs, _ := db.ListTGSourceChannels(true)
	if chs[0].BackfillBeforeID == "" || chs[0].BackfillHighID != 35 || chs[0].LastCursorISO != "msg:1" {
		t.Fatalf("expected persisted backfill cursor after round 1, got %+v", chs[0])
	}
	// Round 2: resumes from before=12, bridges back to msg:1, commits msg:35 and clears backfill fields.
	if _, _, err := PollPublicChannels(context.Background(), db, onMsg); err != nil {
		t.Fatal(err)
	}
	chs2, _ := db.ListTGSourceChannels(true)
	if chs2[0].BackfillBeforeID != "" || chs2[0].BackfillHighID != 0 || chs2[0].LastCursorISO != "msg:35" {
		t.Fatalf("expected completed backfill committed to msg:35, got %+v", chs2[0])
	}
	if len(seen) < 34 {
		t.Fatalf("expected all 34 burst messages delivered across 2 rounds (id=%s), got %d", ch.ID, len(seen))
	}

	t.Run("callback_failure_and_new_message_resume", func(t *testing.T) {
		db2 := p6OpenSubDB(t)
		var maxPost atomic.Int32
		maxPost.Store(35)
		srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hi := int(maxPost.Load())
			before, _ := strconv.Atoi(r.URL.Query().Get("before"))
			if before <= 0 || before > hi+1 {
				before = hi + 1
			}
			top := before - 1
			lo := top - 4
			if lo < 1 {
				lo = 1
			}
			var sb strings.Builder
			sb.WriteString(`<html><body>`)
			if lo > 1 {
				fmt.Fprintf(&sb, `<a class="tme_messages_more" href="/s/testchan?before=%d">more</a>`, lo)
			}
			for id := lo; id <= top; id++ {
				fmt.Fprintf(&sb, `<div class="tgme_widget_message" data-post="testchan/%d"><div class="tgme_widget_message_text">Show magnet:?xt=urn:btih:%040d</div></div>`, id, id)
			}
			sb.WriteString(`</body></html>`)
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(sb.String()))
		}))
		defer srv2.Close()

		_ = db2.SavePlugin("ext_src_tg", true, map[string]any{"mode": "public_web", "baseUrl": srv2.URL + "/s", "timeoutSec": 5})
		_, _ = db2.UpsertTGSourceChannel(store.TGSourceChannel{
			ChatRef: "testchan", Title: "Test2", Enabled: true, DriveTags: []string{"magnet"}, LastCursorISO: "msg:1",
		})
		seen2 := make(map[string]bool)
		var failOnce atomic.Bool
		failOnce.Store(true)
		cb := func(_ context.Context, _, msgID, _ string) error {
			if msgID == "15" && failOnce.Swap(false) {
				return fmt.Errorf("transient error on 15")
			}
			seen2[msgID] = true
			return nil
		}
		for round := 0; round < 5; round++ {
			if round == 1 {
				maxPost.Store(37)
			}
			if _, _, err := PollPublicChannels(context.Background(), db2, cb); err != nil {
				t.Fatal(err)
			}
		}
		for id := 2; id <= 37; id++ {
			if !seen2[strconv.Itoa(id)] {
				t.Fatalf("missing message %d after resume + new post (seen=%d)", id, len(seen2))
			}
		}
	})
}

func TestMatchSeriesIdentity_SingleCharTitleWithExt(t *testing.T) {
	if !matchTitleBoundary("她.mkv", "她") {
		t.Fatal("single-char title must match filename with media extension")
	}
	subObj := store.Subscription{Title: "她", MediaType: "movie"}
	if !matchSeriesIdentity(subObj, "/", "/movies/她/movie.mkv", "movie.mkv", false) {
		t.Fatal("matchSeriesIdentity must match single-char movie directory segment /movies/她/movie.mkv")
	}
	if matchSeriesIdentity(subObj, "/", "/movies/她们/movie.mkv", "movie.mkv", false) {
		t.Fatal("matchSeriesIdentity must NOT match different multi-char directory segment /movies/她们/movie.mkv")
	}
}
