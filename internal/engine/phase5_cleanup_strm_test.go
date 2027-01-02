package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

type p5CleanupDrv struct {
	storage.Driver
	onStat     func(p string)
	statEntry  storage.Entry
	statByPath map[string]storage.Entry
	removedIDs []string
	removed    []string
	remErr     error
	curFileID  string
}

func (d *p5CleanupDrv) Stat(_ context.Context, p string) (storage.Entry, error) {
	if d.onStat != nil {
		d.onStat(p)
	}
	if d.statByPath != nil {
		if e, ok := d.statByPath[p]; ok {
			return e, nil
		}
		return storage.Entry{}, os.ErrNotExist
	}
	return d.statEntry, nil
}
func (d *p5CleanupDrv) Remove(_ context.Context, ps []string) error {
	d.removed = append(d.removed, ps...)
	return d.remErr
}
func (d *p5CleanupDrv) RemoveByID(_ context.Context, p, expected string) error {
	if d.curFileID != "" && d.curFileID != expected {
		return os.ErrInvalid
	}
	d.removedIDs = append(d.removedIDs, expected)
	d.removed = append(d.removed, p)
	return d.remErr
}

func TestPhase5CleanupLocalTOCTOUAndCancelAndStates(t *testing.T) {
	for _, tc := range []string{"replaceDuringStat", "cancelDuringStat", "control"} {
		t.Run(tc, func(t *testing.T) {
			db, err := store.Open(filepath.Join(t.TempDir(), "p5.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			root := t.TempDir()
			srcSt, _ := db.SaveStorage(store.Storage{Name: "src", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: root}})
			source := filepath.Join(root, "Review.mkv")
			_ = os.WriteFile(source, []byte("video"), 0o600)
			h, _ := fileSHA256(source)

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			d := &p5CleanupDrv{
				statEntry: storage.Entry{FileID: "dst-1", Hash: h, SizeByte: 5},
				onStat: func(string) {
					switch tc {
					case "replaceDuringStat":
						_ = os.Rename(source, source+".saved")
						_ = os.WriteFile(source, []byte("other"), 0o600)
					case "cancelDuringStat":
						cancel()
					}
				},
			}
			drvName := "p5drv_" + tc
			storage.RegisterDriverFactory(drvName, 250, storage.DriverDescriptor{}, func(storage.DriverConfig) (storage.Driver, error) { return d, nil }, nil)
			dstSt, _ := db.SaveStorage(store.Storage{Name: "dst", DriverType: drvName, Enabled: true})
			pl, _ := db.SavePipeline(store.Pipeline{Name: "p5", Steps: []string{"backup"}, Enabled: true, SrcStorage: srcSt.ID, SrcPath: "/", DstStorage: dstSt.ID, DstPath: "/"})
			id, err := db.EnqueueCleanup(store.CleanupItem{
				TaskID: pl.ID, File: source, TargetRef: dstSt.ID + ":/Review.mkv",
				ExpectedHash: h, ExpectedSize: 5, SourceHash: h, SourceSize: 5,
				TargetFileID: "dst-1", TargetHash: h,
				Due: time.Now().Add(-time.Hour).Format(time.RFC3339),
			})
			if err != nil {
				t.Fatal(err)
			}
			del, blk := VerifyAndDeleteCleanupContext(ctx, db, []int64{id})
			q, _ := db.GetCleanupItem(id)
			rawAfter, serr := os.ReadFile(source)
			switch tc {
			case "replaceDuringStat":
				if del != 0 || blk != 1 || q.Status != "blocked" || serr != nil || string(rawAfter) != "other" {
					t.Fatalf("TOCTOU failed: del=%d blk=%d status=%s err=%v raw=%q", del, blk, q.Status, serr, rawAfter)
				}
			case "cancelDuringStat":
				if del != 0 || blk != 0 || q.Status != "ready" || serr != nil {
					t.Fatalf("cancel failed: del=%d blk=%d status=%s err=%v", del, blk, q.Status, serr)
				}
			case "control":
				if del != 1 || q.Status != "deleted" || !os.IsNotExist(serr) {
					t.Fatalf("control failed: del=%d status=%s err=%v", del, q.Status, serr)
				}
			}
		})
	}
}

func TestPhase5CleanupMissingEvidenceRemoveByIDAndRecover(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "p5r.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// 1. RecoverStaleRuns: verifying -> ready, deleting -> blocked
	idV, _ := db.EnqueueCleanup(store.CleanupItem{TaskID: "t1", File: "/a.mkv", Status: "verifying", Due: time.Now().Format(time.RFC3339)})
	idD, _ := db.EnqueueCleanup(store.CleanupItem{TaskID: "t1", File: "/b.mkv", Status: "deleting", Due: time.Now().Format(time.RFC3339)})
	// Dedups verifying/deleting without inserting duplicates
	idV2, _ := db.EnqueueCleanup(store.CleanupItem{TaskID: "t1", File: "/a.mkv", Status: "ready", Due: time.Now().Format(time.RFC3339)})
	idD2, _ := db.EnqueueCleanup(store.CleanupItem{TaskID: "t1", File: "/b.mkv", Status: "ready", Due: time.Now().Format(time.RFC3339)})
	if idV2 != idV || idD2 != idD {
		t.Fatalf("expected verifying/deleting deduped: got (%d,%d) want (%d,%d)", idV2, idD2, idV, idD)
	}
	// UpdateCleanupStatus must NOT mutate deleting
	_ = db.UpdateCleanupStatus(idD, "ready", "bad")
	if err := db.RecoverStaleRuns(); err != nil {
		t.Fatal(err)
	}
	qV, _ := db.GetCleanupItem(idV)
	qD, _ := db.GetCleanupItem(idD)
	if qV.Status != "ready" || qD.Status != "blocked" {
		t.Fatalf("RecoverStaleRuns wrong states: verifying=%s deleting=%s", qV.Status, qD.Status)
	}

	// 2. sub_upgrade missing replacement metadata MUST block + RemoveByID rejects swapped FileID
	d := &p5CleanupDrv{
		curFileID: "swapped-id",
		statByPath: map[string]storage.Entry{
			"/tv/old.mkv": {Path: "/tv/old.mkv", FileID: "old-id", SizeByte: 10, Hash: "old-h", MtimeNs: 100},
			"/tv/new.mkv": {Path: "/tv/new.mkv", FileID: "", SizeByte: 20, Hash: ""},
		},
	}
	storage.RegisterDriverFactory("p5upgid", 251, storage.DriverDescriptor{}, func(storage.DriverConfig) (storage.Driver, error) { return d, nil }, nil)
	st, _ := db.SaveStorage(store.Storage{Name: "up", DriverType: "p5upgid", Enabled: true})
	subObj, _ := db.SaveSubscription(store.Subscription{Title: "Show", MediaType: "tv", PrimaryStorageID: st.ID, PrimaryDstPath: "/tv", AllowUpgrade: true})
	_ = db.EnqueueUpgradeDeletionWithSnapshot(store.UpgradeDeletionInput{
		SubID: subObj.ID, SubTitle: "Show", OldStorageID: st.ID, OldPath: "/tv/old.mkv",
		OldFileID: "old-id", OldSize: 10, OldMtimeNs: 100, OldHash: "old-h",
		NewStorageID: st.ID, NewPath: "/tv/new.mkv", NewFileID: "new-id", NewSize: 20, NewHash: "new-h",
		GraceHours: 72,
	})
	q, _ := db.ListCleanupQueue()
	var upgID int64
	for _, it := range q {
		if it.TaskID == subObj.ID {
			upgID = it.ID
		}
	}
	_, _ = db.SQL().Exec(`UPDATE deletion_queue SET due_at=? WHERE id=?`, time.Now().Add(-time.Hour).Format(time.RFC3339), upgID)
	del, blk := VerifyAndDeleteCleanup(db, []int64{upgID})
	if del != 0 || blk != 1 || len(d.removed) != 0 {
		t.Fatalf("missing replacement metadata must block: del=%d blk=%d removed=%v", del, blk, d.removed)
	}

	// Restore replacement metadata, but swap FileID before RemoveByID executes
	d.statByPath["/tv/new.mkv"] = storage.Entry{Path: "/tv/new.mkv", FileID: "new-id", SizeByte: 20, Hash: "new-h"}
	_, _ = db.SQL().Exec(`UPDATE deletion_queue SET status='ready', due_at=? WHERE id=?`, time.Now().Add(-time.Hour).Format(time.RFC3339), upgID)
	del2, blk2 := VerifyAndDeleteCleanup(db, []int64{upgID})
	if del2 != 0 || blk2 != 1 || len(d.removedIDs) != 0 {
		t.Fatalf("RemoveByID must reject swapped FileID: del=%d blk=%d removedIDs=%v", del2, blk2, d.removedIDs)
	}

	// 3. WaitActiveCleanups concurrent stress (no WaitGroup panic / race)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
			defer cancel()
			_ = WaitActiveCleanups(ctx)
		}()
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = VerifyAndDeleteCleanupContext(context.Background(), db, []int64{upgID})
		}()
	}
	wg.Wait()
	_ = strings.TrimSpace("")
}

func TestPhase5StrmSyncGraceRunsOverMaxDeletePct(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "p5strm.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	srcDir := t.TempDir()
	dstDir := t.TempDir()
	for i := 1; i <= 5; i++ {
		_ = os.WriteFile(filepath.Join(srcDir, "m"+string(rune('0'+i))+".mkv"), []byte("x"), 0o600)
	}
	srcSt, _ := db.SaveStorage(store.Storage{Name: "s", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: srcDir}})
	dstSt, _ := db.SaveStorage(store.Storage{Name: "d", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: dstDir}})
	pl, _ := db.SavePipeline(store.Pipeline{
		Name: "strm-grace", Steps: []string{"strm"}, Enabled: true,
		SrcStorage: srcSt.ID, SrcPath: "/", DstStorage: dstSt.ID, DstPath: "/",
		Strm:   store.StrmOptions{UpdateMode: "sync", Format: "local_path"},
		Safety: store.SafetyOptions{BlockOnError: true, MinFileCount: 1, MaxDeletePct: 20, GraceRuns: 3},
	})
	runner := NewRunner(db, nil)
	if _, err := runner.Run(context.Background(), pl.ID, "manual", "", false, true); err != nil {
		t.Fatal(err)
	}
	// Remove 3 of 5 source files (60% > 20% MaxDeletePct) -> MUST enter GraceRuns, not hard-block forever.
	for i := 1; i <= 3; i++ {
		_ = os.Remove(filepath.Join(srcDir, "m"+string(rune('0'+i))+".mkv"))
	}
	for round := 1; round <= 2; round++ {
		if _, err := runner.Run(context.Background(), pl.ID, "manual", "", false, true); err != nil {
			t.Fatal(err)
		}
		if _, serr := os.Stat(filepath.Join(dstDir, "m1.strm")); serr != nil {
			t.Fatalf("round %d: expected m1.strm kept during GraceRuns, got err=%v", round, serr)
		}
	}
	if _, err := runner.Run(context.Background(), pl.ID, "manual", "", false, true); err != nil {
		t.Fatal(err)
	}
	if _, serr := os.Stat(filepath.Join(dstDir, "m1.strm")); !os.IsNotExist(serr) {
		t.Fatalf("round 3: expected m1.strm deleted after completing 3 grace runs, got err=%v", serr)
	}
}
