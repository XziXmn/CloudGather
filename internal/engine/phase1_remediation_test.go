package engine

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func phase1DB(t *testing.T) *store.DB {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "phase1.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestPhase1WriteLegacySkipAndShortRead(t *testing.T) {
	t.Run("legacySkip", func(t *testing.T) {
		db := phase1DB(t)
		src, dst := t.TempDir(), t.TempDir()
		_, _ = db.SaveStorage(store.Storage{ID: "s_src", Name: "src", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: src}})
		_, _ = db.SaveStorage(store.Storage{ID: "s_dst", Name: "dst", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: dst}})
		const name = "Movie.2024.mkv"
		source, target := filepath.Join(src, name), filepath.Join(dst, name)
		_ = os.WriteFile(source, []byte("older"), 0o600)
		oldT := time.Now().Add(-time.Hour)
		_ = os.Chtimes(source, oldT, oldT)
		_ = os.WriteFile(target, []byte("newer"), 0o600)

		p, err := db.SavePipeline(store.Pipeline{
			Name: "legacy-skip", Steps: []string{"backup"}, Enabled: true,
			SrcStorage: "s_src", SrcPath: "/", DstStorage: "s_dst", DstPath: "/",
			Backup: store.BackupOptions{WriteMode: "copy", IfMissing: true, CleanEnabled: true, CleanDays: 0},
		})
		if err != nil {
			t.Fatal(err)
		}
		rec, err := NewRunner(db, nil).Run(context.Background(), p.ID, "manual", "", false, true)
		if err != nil {
			t.Fatal(err)
		}
		q, _ := db.ListCleanupQueue()
		if len(q) > 0 {
			_, _ = VerifyAndDeleteCleanup(db, []int64{q[0].ID})
		}
		b, _ := os.ReadFile(target)
		_, serr := os.Stat(source)
		if len(q) > 0 || string(b) != "newer" || serr != nil || rec.OK != 0 {
			t.Fatalf("legacySkip failed: ok=%d skip=%d queued=%d sourceMissing=%t target=%q", rec.OK, rec.Skip, len(q), os.IsNotExist(serr), b)
		}
	})

	t.Run("shortRead", func(t *testing.T) {
		dst := t.TempDir()
		target := filepath.Join(dst, "Movie.2024.mkv")
		_ = os.WriteFile(target, []byte("newer"), 0o600)
		drv, err := storage.OpenDriver(store.Storage{DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: dst}})
		if err != nil {
			t.Fatal(err)
		}
		_, err = drv.WriteStream(context.Background(), "/Movie.2024.mkv", 5, strings.NewReader("xx"), true)
		b, _ := os.ReadFile(target)
		if err == nil || string(b) != "newer" {
			t.Fatalf("shortRead failed: err=%v final=%q", err, b)
		}
	})
}

type t13StatDriver struct {
	storage.Driver
	statFn func(ctx context.Context, relPath string) (storage.Entry, error)
}

func (d *t13StatDriver) Ping(context.Context) (int64, error) { return 1, nil }
func (d *t13StatDriver) Stat(ctx context.Context, relPath string) (storage.Entry, error) {
	return d.statFn(ctx, relPath)
}

func TestPhase1ConditionalOverwriteSemantics(t *testing.T) {
	for _, mode := range []string{"v2Newer", "v2Size", "legacyNewer", "ifMissingWriteNew", "ifNewerOverwriteOlder", "ifSizeDiffSameSizeSkip"} {
		t.Run(mode, func(t *testing.T) {
			db := phase1DB(t)
			src, dst := t.TempDir(), t.TempDir()
			_, _ = db.SaveStorage(store.Storage{ID: "s_src", Name: "src", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: src}})
			_, _ = db.SaveStorage(store.Storage{ID: "s_dst", Name: "dst", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: dst}})
			const name = "Movie.2024.mkv"
			source, target := filepath.Join(src, name), filepath.Join(dst, name)
			oldT := time.Now().Add(-2 * time.Hour)
			newT := time.Now().Add(-10 * time.Minute)

			wantContent := "newer"
			switch mode {
			case "v2Newer", "v2Size", "legacyNewer":
				_ = os.WriteFile(source, []byte("older"), 0o600)
				_ = os.Chtimes(source, oldT, oldT)
				_ = os.WriteFile(target, []byte("newer"), 0o600)
				_ = os.Chtimes(target, newT, newT)
				wantContent = "newer"
			case "ifMissingWriteNew":
				_ = os.WriteFile(source, []byte("fresh"), 0o600)
				wantContent = "fresh"
			case "ifNewerOverwriteOlder":
				_ = os.WriteFile(source, []byte("brandnew"), 0o600)
				_ = os.Chtimes(source, newT, newT)
				_ = os.WriteFile(target, []byte("stale123"), 0o600)
				_ = os.Chtimes(target, oldT, oldT)
				wantContent = "brandnew"
			case "ifSizeDiffSameSizeSkip":
				_ = os.WriteFile(source, []byte("12345"), 0o600)
				_ = os.Chtimes(source, oldT, oldT)
				_ = os.WriteFile(target, []byte("abcde"), 0o600)
				_ = os.Chtimes(target, newT, newT)
				wantContent = "abcde"
			}

			pl := store.Pipeline{
				Name: "t13-" + mode, Steps: []string{"backup"}, Enabled: true,
				SrcStorage: "s_src", SrcPath: "/", DstStorage: "s_dst", DstPath: "/",
				Backup: store.BackupOptions{
					WriteMode:  "copy",
					IfMissing:  true,
					IfNewer:    mode == "legacyNewer",
					IfSizeDiff: false,
				},
			}
			if mode != "legacyNewer" {
				pl.Workflow = &store.WorkflowSpec{
					Version: 2,
					Nodes: []store.WorkflowNode{{
						ID: "n1", Type: "file_sync", Enabled: true,
						Input:  &store.WorkflowEndpoint{Mode: "explicit", StorageID: "s_src", Path: "/"},
						Output: &store.WorkflowEndpoint{Mode: "explicit", StorageID: "s_dst", Path: "/"},
						Config: map[string]any{
							"ifMissing":      mode == "ifMissingWriteNew" || mode == "v2Newer" || mode == "v2Size",
							"ifNewer":        mode == "v2Newer" || mode == "ifNewerOverwriteOlder",
							"ifSizeDiff":     mode == "v2Size" || mode == "ifSizeDiffSameSizeSkip",
							"forceOverwrite": false,
						},
					}},
				}
			}
			p, err := db.SavePipeline(pl)
			if err != nil {
				t.Fatal(err)
			}
			rec, err := NewRunner(db, nil).Run(context.Background(), p.ID, "manual", "", false, true)
			if err != nil || rec.Fail != 0 {
				t.Fatalf("run failed: rec=%+v err=%v", rec, err)
			}
			got, err := os.ReadFile(target)
			if err != nil {
				t.Fatalf("target missing: %v", err)
			}
			if string(got) != wantContent {
				t.Fatalf("mode=%s got %q want %q (ok=%d skip=%d)", mode, got, wantContent, rec.OK, rec.Skip)
			}
		})
	}

	// Non-NotExist Stat error or directory target MUST fail-closed.
	t.Run("statErrorAndDirTarget", func(t *testing.T) {
		db := phase1DB(t)
		src := t.TempDir()
		_, _ = db.SaveStorage(store.Storage{ID: "s_src", Name: "src", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: src}})
		_ = os.WriteFile(filepath.Join(src, "a.mkv"), []byte("12345"), 0o600)

		errDrv := &t13StatDriver{statFn: func(context.Context, string) (storage.Entry, error) {
			return storage.Entry{}, errors.New("permission denied")
		}}
		storage.RegisterDriverFactory("t13err", 290, storage.DriverDescriptor{}, func(storage.DriverConfig) (storage.Driver, error) { return errDrv, nil }, nil)
		_, _ = db.SaveStorage(store.Storage{ID: "s_err", Name: "err", DriverType: "t13err", Enabled: true})

		pl, _ := db.SavePipeline(store.Pipeline{
			Name: "t13-err", Steps: []string{"backup"}, Enabled: true,
			SrcStorage: "s_src", SrcPath: "/", DstStorage: "s_err", DstPath: "/",
			Backup: store.BackupOptions{WriteMode: "copy", IfMissing: true, IfNewer: true},
		})
		rec, _ := NewRunner(db, nil).Run(context.Background(), pl.ID, "manual", "", false, true)
		if rec.Fail != 1 || rec.OK != 0 {
			t.Fatalf("expected fail-closed on Stat error, got ok=%d skip=%d fail=%d", rec.OK, rec.Skip, rec.Fail)
		}

		// Target is directory
		dirDrv := &t13StatDriver{statFn: func(context.Context, string) (storage.Entry, error) {
			return storage.Entry{Name: "a.mkv", IsDir: true}, nil
		}}
		storage.RegisterDriverFactory("t13dir", 291, storage.DriverDescriptor{}, func(storage.DriverConfig) (storage.Driver, error) { return dirDrv, nil }, nil)
		_, _ = db.SaveStorage(store.Storage{ID: "s_dir", Name: "dir", DriverType: "t13dir", Enabled: true})
		pl2, _ := db.SavePipeline(store.Pipeline{
			Name: "t13-dir", Steps: []string{"backup"}, Enabled: true,
			SrcStorage: "s_src", SrcPath: "/", DstStorage: "s_dir", DstPath: "/",
			Backup: store.BackupOptions{WriteMode: "copy", IfMissing: true, IfNewer: true},
		})
		rec2, _ := NewRunner(db, nil).Run(context.Background(), pl2.ID, "manual", "", false, true)
		if rec2.Fail != 1 || rec2.OK != 0 {
			t.Fatalf("expected fail-closed on dir target, got ok=%d skip=%d fail=%d", rec2.OK, rec2.Skip, rec2.Fail)
		}

		// Target exists with missing MtimeNs (0) and only ifNewer -> conservative skip.
		noMtimeDrv := &t13StatDriver{statFn: func(context.Context, string) (storage.Entry, error) {
			return storage.Entry{Name: "a.mkv", SizeByte: 5, MtimeNs: 0}, nil
		}}
		storage.RegisterDriverFactory("t13nomt", 292, storage.DriverDescriptor{}, func(storage.DriverConfig) (storage.Driver, error) { return noMtimeDrv, nil }, nil)
		_, _ = db.SaveStorage(store.Storage{ID: "s_nm", Name: "nm", DriverType: "t13nomt", Enabled: true})
		pl3, _ := db.SavePipeline(store.Pipeline{
			Name: "t13-nm", Steps: []string{"backup"}, Enabled: true,
			SrcStorage: "s_src", SrcPath: "/", DstStorage: "s_nm", DstPath: "/",
			Backup: store.BackupOptions{WriteMode: "copy", IfMissing: true, IfNewer: true},
		})
		rec3, _ := NewRunner(db, nil).Run(context.Background(), pl3.ID, "manual", "", false, true)
		if rec3.Skip != 1 || rec3.OK != 0 || rec3.Fail != 0 {
			t.Fatalf("expected conservative skip when dst MtimeNs==0, got ok=%d skip=%d fail=%d", rec3.OK, rec3.Skip, rec3.Fail)
		}
	})
}

type t14DismissDriver struct {
	storage.Driver
	onStat func()
	entry  storage.Entry
}

func (d *t14DismissDriver) Ping(context.Context) (int64, error) { return 1, nil }
func (d *t14DismissDriver) Stat(_ context.Context, p string) (storage.Entry, error) {
	if d.onStat != nil {
		d.onStat()
	}
	if d.entry.Name != "" {
		return d.entry, nil
	}
	return storage.Entry{Name: filepath.Base(p), Path: p, SizeByte: 5, Hash: "dummy"}, nil
}

func TestPhase1CleanupTargetChangedAndZeroByteAndRemoteProof(t *testing.T) {
	t.Run("targetChangedSameLength", func(t *testing.T) {
		db := phase1DB(t)
		src, dst := t.TempDir(), t.TempDir()
		_, _ = db.SaveStorage(store.Storage{ID: "s_src", Name: "src", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: src}})
		_, _ = db.SaveStorage(store.Storage{ID: "s_dst", Name: "dst", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: dst}})
		const name = "Movie.2024.mkv"
		_ = os.WriteFile(filepath.Join(src, name), []byte("original"), 0o600)
		p, err := db.SavePipeline(store.Pipeline{
			Name: "t14-chg", Steps: []string{"backup"}, Enabled: true,
			SrcStorage: "s_src", SrcPath: "/", DstStorage: "s_dst", DstPath: "/",
			Workflow: &store.WorkflowSpec{Version: 2, Nodes: []store.WorkflowNode{{
				ID: "sync1", Type: "file_sync", Enabled: true,
				Config:    map[string]any{"writeMode": "copy", "ifMissing": true},
				Modifiers: []store.WorkflowModifier{{ID: "cln", Type: "source_cleanup", Enabled: true, Config: map[string]any{"cleanDays": 0}}},
			}}},
			Backup: store.BackupOptions{WriteMode: "copy", IfMissing: true, CleanEnabled: true, CleanDays: 0},
		})
		if err != nil {
			t.Fatal(err)
		}
		_, err = NewRunner(db, nil).Run(context.Background(), p.ID, "manual", "", false, true)
		if err != nil {
			t.Fatal(err)
		}
		q, _ := db.ListCleanupQueue()
		if len(q) != 1 {
			t.Fatalf("expected 1 queued item, got %d", len(q))
		}
		target := filepath.Join(dst, name)
		_ = os.WriteFile(target, []byte("replaced"), 0o600)
		del, blk := VerifyAndDeleteCleanup(db, []int64{q[0].ID})
		_, serr := os.Stat(filepath.Join(src, name))
		if del != 0 || blk != 1 || serr != nil {
			t.Fatalf("target replaced same length must block cleanup: del=%d blk=%d srcMissing=%v", del, blk, os.IsNotExist(serr))
		}
	})

	t.Run("zeroByteTargetMismatch", func(t *testing.T) {
		db := phase1DB(t)
		src, dst := t.TempDir(), t.TempDir()
		_, _ = db.SaveStorage(store.Storage{ID: "s_src", Name: "src", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: src}})
		_, _ = db.SaveStorage(store.Storage{ID: "s_dst", Name: "dst", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: dst}})
		srcFile := filepath.Join(src, "empty.txt")
		dstFile := filepath.Join(dst, "empty.txt")
		_ = os.WriteFile(srcFile, nil, 0o600)
		_ = os.WriteFile(dstFile, []byte("abc"), 0o600)
		h, _ := fileSHA256(srcFile)
		pl, _ := db.SavePipeline(store.Pipeline{Name: "t14-zero", Steps: []string{"backup"}, Enabled: true, SrcStorage: "s_src", SrcPath: "/", DstStorage: "s_dst", DstPath: "/"})
		id, err := db.EnqueueCleanup(store.CleanupItem{
			TaskID: pl.ID, File: srcFile, TargetRef: "s_dst:/empty.txt",
			ExpectedSize: 0, ExpectedHash: h, Due: time.Now().Add(-time.Hour).Format(time.RFC3339),
		})
		if err != nil {
			t.Fatal(err)
		}
		del, blk := VerifyAndDeleteCleanup(db, []int64{id})
		if del != 0 || blk != 1 {
			t.Fatalf("zero-byte expected size mismatch MUST block deletion: del=%d blk=%d", del, blk)
		}
	})

	t.Run("remoteWithoutContentProofBlocked", func(t *testing.T) {
		db := phase1DB(t)
		src := t.TempDir()
		_, _ = db.SaveStorage(store.Storage{ID: "s_src", Name: "src", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: src}})
		noProofDrv := &t14DismissDriver{entry: storage.Entry{Name: "m.mkv", Path: "/m.mkv", SizeByte: 5, FileID: "", Hash: ""}}
		storage.RegisterDriverFactory("t14noproof", 293, storage.DriverDescriptor{}, func(storage.DriverConfig) (storage.Driver, error) { return noProofDrv, nil }, nil)
		_, _ = db.SaveStorage(store.Storage{ID: "s_rm", Name: "rm", DriverType: "t14noproof", Enabled: true})
		srcFile := filepath.Join(src, "m.mkv")
		_ = os.WriteFile(srcFile, []byte("hello"), 0o600)
		h, _ := fileSHA256(srcFile)
		pl, _ := db.SavePipeline(store.Pipeline{Name: "t14-rm", Steps: []string{"backup"}, Enabled: true, SrcStorage: "s_src", SrcPath: "/", DstStorage: "s_rm", DstPath: "/"})
		id, _ := db.EnqueueCleanup(store.CleanupItem{
			TaskID: pl.ID, File: srcFile, TargetRef: "s_rm:/m.mkv",
			ExpectedSize: 5, ExpectedHash: h, Due: time.Now().Add(-time.Hour).Format(time.RFC3339),
		})
		del, blk := VerifyAndDeleteCleanup(db, []int64{id})
		if del != 0 || blk != 1 {
			t.Fatalf("remote target without content hash or fileId proof MUST block deletion: del=%d blk=%d", del, blk)
		}
	})
}

func TestPhase1CleanupUpgradeReusedPathAndDismiss(t *testing.T) {
	t.Run("upgradeReusedPath", func(t *testing.T) {
		db := phase1DB(t)
		root := t.TempDir()
		storage.RegisterDriverFactory("t14up", 294, storage.DriverDescriptor{}, func(storage.DriverConfig) (storage.Driver, error) {
			return storage.OpenDriver(store.Storage{DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: root}})
		}, nil)
		st, _ := db.SaveStorage(store.Storage{Name: "up", DriverType: "t14up", Enabled: true, Config: store.StorageConfig{RootPath: "/"}})
		s, _ := db.SaveSubscription(store.Subscription{Title: "Review", MediaType: "tv", PrimaryStorageID: st.ID, PrimaryDstPath: "/tv", AllowUpgrade: true})
		_ = os.Mkdir(filepath.Join(root, "tv"), 0o700)
		oldRel, newRel := "/tv/Review.S01E01.720p.mkv", "/tv/Review.S01E01.1080p.mkv"
		oldFile := filepath.Join(root, oldRel)
		_ = os.WriteFile(oldFile, []byte("old"), 0o600)
		_ = os.WriteFile(filepath.Join(root, newRel), []byte("new-version"), 0o600)
		_ = db.EnqueueUpgradeDeletionItem(s.ID, s.Title, st.ID, oldRel, st.ID, newRel, "test", 11, 72)
		q, _ := db.ListCleanupQueue()
		if len(q) != 1 {
			t.Fatalf("expected 1 cleanup item, got %d", len(q))
		}
		_ = os.WriteFile(oldFile, []byte("unrelated-fresh-content"), 0o600)
		del, blk := verifyOneCleanupItem(context.Background(), db, q[0].ID, time.Now().Add(73*time.Hour))
		_, err := os.Stat(oldFile)
		if del || !blk || err != nil {
			t.Fatalf("reused/unsnapshotted old path must block deletion: del=%v blk=%v err=%v", del, blk, err)
		}
	})

	t.Run("dismissDuringStat", func(t *testing.T) {
		db := phase1DB(t)
		src := t.TempDir()
		st, _ := db.SaveStorage(store.Storage{Name: "src", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: src}})
		d := &t14DismissDriver{entry: storage.Entry{Name: "Movie.mkv", Path: "/Movie.mkv", SizeByte: 5, FileID: "fid1", Hash: "h1"}}
		storage.RegisterDriverFactory("t14dis", 295, storage.DriverDescriptor{}, func(storage.DriverConfig) (storage.Driver, error) { return d, nil }, nil)
		dst, _ := db.SaveStorage(store.Storage{Name: "dst", DriverType: "t14dis", Enabled: true})
		pl, _ := db.SavePipeline(store.Pipeline{Name: "t14-dis", Steps: []string{"backup"}, Enabled: true, SrcStorage: st.ID, SrcPath: "/", DstStorage: dst.ID, DstPath: "/"})
		p := filepath.Join(src, "Movie.mkv")
		_ = os.WriteFile(p, []byte("video"), 0o600)
		h, _ := fileSHA256(p)
		id, _ := db.EnqueueCleanup(store.CleanupItem{TaskID: pl.ID, File: p, TargetRef: dst.ID + ":/Movie.mkv", ExpectedHash: h, ExpectedSize: 5, Due: time.Now().Add(-time.Hour).Format(time.RFC3339)})
		d.onStat = func() {
			_ = db.UpdateCleanupStatus(id, "dismissed", "user dismissed")
		}
		del, _ := VerifyAndDeleteCleanup(db, []int64{id})
		q, _ := db.GetCleanupItem(id)
		_, serr := os.Stat(p)
		if del != 0 || q.Status != "dismissed" || serr != nil {
			t.Fatalf("dismissed during Stat must not delete: del=%d status=%s srcMissing=%v", del, q.Status, os.IsNotExist(serr))
		}
	})

	t.Run("defaultGlobalCleanupFalse", func(t *testing.T) {
		if store.DefaultSystemSettings().GlobalCleanup {
			t.Fatalf("DefaultSystemSettings().GlobalCleanup MUST default to false")
		}
	})
}

func TestPhase1CleanupUpgradeMultiEpCrossSubAndStateGuards(t *testing.T) {
	t.Run("multiEpMissingOneReplacementBlocked", func(t *testing.T) {
		db := phase1DB(t)
		root := t.TempDir()
		storage.RegisterDriverFactory("t14multi", 296, storage.DriverDescriptor{}, func(storage.DriverConfig) (storage.Driver, error) {
			return storage.OpenDriver(store.Storage{DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: root}})
		}, nil)
		st, _ := db.SaveStorage(store.Storage{Name: "m", DriverType: "t14multi", Enabled: true, Config: store.StorageConfig{RootPath: "/"}})
		s, _ := db.SaveSubscription(store.Subscription{Title: "Pack", MediaType: "tv", PrimaryStorageID: st.ID, PrimaryDstPath: "/tv", AllowUpgrade: true})
		_ = os.Mkdir(filepath.Join(root, "tv"), 0o700)
		oldFile := filepath.Join(root, "tv", "Pack.S01E01E02.1080p.mkv")
		new1 := filepath.Join(root, "tv", "Pack.S01E01.2160p.mkv")
		_ = os.WriteFile(oldFile, []byte("old-pack"), 0o600)
		_ = os.WriteFile(new1, []byte("new-ep1-4k"), 0o600)
		// E02 replacement file deliberately missing.
		if err := db.EnqueueUpgradeDeletionWithSnapshot(store.UpgradeDeletionInput{
			SubID: s.ID, SubTitle: s.Title,
			OldStorageID: st.ID, OldPath: "/tv/Pack.S01E01E02.1080p.mkv",
			OldSize: 8,
			NewStorageID: st.ID, NewPath: "/tv/Pack.S01E01.2160p.mkv", NewSize: 10,
			Reason: "test", GraceHours: 72,
			CoveredEpisodes: []int{1, 2},
			ReplacementRefs: []store.UpgradeReplacementRef{
				{StorageID: st.ID, Path: "/tv/Pack.S01E01.2160p.mkv", Size: 10, Episode: 1},
				{StorageID: st.ID, Path: "/tv/Pack.S01E02.2160p.mkv", Size: 10, Episode: 2},
			},
		}); err != nil {
			t.Fatal(err)
		}
		q, _ := db.ListCleanupQueue()
		del, blk := verifyOneCleanupItem(context.Background(), db, q[0].ID, time.Now().Add(73*time.Hour))
		if del || !blk {
			t.Fatalf("expected missing E02 replacement to block multi-ep deletion, got del=%v blk=%v", del, blk)
		}
		// Duplicate enqueue must NOT reopen blocked item back to ready.
		_ = db.EnqueueUpgradeDeletionWithSnapshot(store.UpgradeDeletionInput{
			SubID: s.ID, SubTitle: s.Title,
			OldStorageID: st.ID, OldPath: "/tv/Pack.S01E01E02.1080p.mkv", OldSize: 8,
			NewStorageID: st.ID, NewPath: "/tv/Pack.S01E01.2160p.mkv", NewSize: 10,
			Reason: "re-enqueue", GraceHours: 72,
		})
		got, _ := db.GetCleanupItem(q[0].ID)
		if got.Status != "blocked" {
			t.Fatalf("duplicate enqueue must NOT reopen blocked item, got status=%s", got.Status)
		}
	})

	t.Run("crossSubscriptionReferenceBlocked", func(t *testing.T) {
		db := phase1DB(t)
		root := t.TempDir()
		storage.RegisterDriverFactory("t14xsub", 297, storage.DriverDescriptor{}, func(storage.DriverConfig) (storage.Driver, error) {
			return storage.OpenDriver(store.Storage{DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: root}})
		}, nil)
		st, _ := db.SaveStorage(store.Storage{Name: "xs", DriverType: "t14xsub", Enabled: true, Config: store.StorageConfig{RootPath: "/"}})
		s1, _ := db.SaveSubscription(store.Subscription{Title: "SubA", MediaType: "tv", PrimaryStorageID: st.ID, PrimaryDstPath: "/tv", AllowUpgrade: true})
		s2, _ := db.SaveSubscription(store.Subscription{Title: "SubB", MediaType: "tv", PrimaryStorageID: st.ID, PrimaryDstPath: "/tv", AllowUpgrade: true})
		_ = os.Mkdir(filepath.Join(root, "tv"), 0o700)
		oldRel, newRel := "/tv/Shared.S01E01.720p.mkv", "/tv/Shared.S01E01.2160p.mkv"
		_ = os.WriteFile(filepath.Join(root, oldRel), []byte("old720"), 0o600)
		_ = os.WriteFile(filepath.Join(root, newRel), []byte("new2160"), 0o600)
		// Another subscription still references oldRel.
		_ = db.MarkEpisodeVerifiedWithPriority(s2.ID, 1, 1, st.ID, oldRel, "", 6, 2, false, 30, "reconcile")
		_ = db.EnqueueUpgradeDeletionWithSnapshot(store.UpgradeDeletionInput{
			SubID: s1.ID, SubTitle: s1.Title,
			OldStorageID: st.ID, OldPath: oldRel, OldSize: 6,
			NewStorageID: st.ID, NewPath: newRel, NewSize: 7,
			Reason: "test", GraceHours: 72,
		})
		q, _ := db.ListCleanupQueue()
		del, blk := verifyOneCleanupItem(context.Background(), db, q[0].ID, time.Now().Add(73*time.Hour))
		if del || !blk {
			t.Fatalf("expected cross-subscription reference to block deletion, got del=%v blk=%v", del, blk)
		}
	})

	t.Run("notDueDismissNoReviveAndRecoverStale", func(t *testing.T) {
		db := phase1DB(t)
		src := t.TempDir()
		_, _ = db.SaveStorage(store.Storage{ID: "s_src", Name: "src", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: src}})
		p := filepath.Join(src, "future.mkv")
		_ = os.WriteFile(p, []byte("abc"), 0o600)
		pl, _ := db.SavePipeline(store.Pipeline{Name: "t14-fut", Steps: []string{"backup"}, Enabled: true, SrcStorage: "s_src", SrcPath: "/"})
		id, _ := db.EnqueueCleanup(store.CleanupItem{TaskID: pl.ID, File: p, TargetRef: "s_src:/x", ExpectedSize: 3, Due: time.Now().Add(48 * time.Hour).Format(time.RFC3339)})
		// Claim then dismiss before not-due FinishCleanupStatus -> dismissed must win.
		ok, err := db.ClaimCleanupForVerify(id)
		if err != nil || !ok {
			t.Fatalf("claim failed: ok=%v err=%v", ok, err)
		}
		dok, st, err := db.DismissCleanupItem(id, "user dismissed")
		if err != nil || !dok || st != "dismissed" {
			t.Fatalf("dismiss failed: ok=%v status=%s err=%v", dok, st, err)
		}
		_, _ = db.FinishCleanupStatus(id, "verifying", "ready", "not due")
		_ = db.UpdateCleanupStatus(id, "ready", "must not revive")
		got, _ := db.GetCleanupItem(id)
		if got.Status != "dismissed" {
			t.Fatalf("dismissed terminal status MUST NOT be overwritten, got %s", got.Status)
		}
		// RecoverStaleRuns restores verifying/deleting back to ready.
		id2, _ := db.EnqueueCleanup(store.CleanupItem{TaskID: pl.ID, File: filepath.Join(src, "stale.mkv"), TargetRef: "s_src:/y", ExpectedSize: 3, Due: time.Now().Add(time.Hour).Format(time.RFC3339)})
		_, _ = db.ClaimCleanupForVerify(id2)
		if err := db.RecoverStaleRuns(); err != nil {
			t.Fatal(err)
		}
		got2, _ := db.GetCleanupItem(id2)
		if got2.Status != "ready" {
			t.Fatalf("RecoverStaleRuns expected verifying->ready, got %s", got2.Status)
		}
	})

	t.Run("concurrentDismissVsVerify200", func(t *testing.T) {
		db := phase1DB(t)
		src, dst := t.TempDir(), t.TempDir()
		_, _ = db.SaveStorage(store.Storage{ID: "s_src", Name: "src", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: src}})
		_, _ = db.SaveStorage(store.Storage{ID: "s_dst", Name: "dst", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: dst}})
		pl, _ := db.SavePipeline(store.Pipeline{Name: "t14-race", Steps: []string{"backup"}, Enabled: true, SrcStorage: "s_src", SrcPath: "/", DstStorage: "s_dst", DstPath: "/"})
		for i := 0; i < 200; i++ {
			name := "f.mkv"
			sf := filepath.Join(src, name)
			df := filepath.Join(dst, name)
			_ = os.WriteFile(sf, []byte("hello"), 0o600)
			_ = os.WriteFile(df, []byte("hello"), 0o600)
			h, _ := fileSHA256(sf)
			id, _ := db.EnqueueCleanup(store.CleanupItem{
				TaskID: pl.ID, File: sf, TargetRef: "s_dst:/" + name,
				ExpectedSize: 5, ExpectedHash: h, SourceSize: 5, SourceHash: h, TargetHash: h, TargetHashAlg: "sha256",
				Due: time.Now().Add(-time.Hour).Format(time.RFC3339),
			})
			var dismissedOK bool
			var wg sync.WaitGroup
			wg.Add(2)
			go func() {
				defer wg.Done()
				VerifyAndDeleteCleanup(db, []int64{id})
			}()
			go func() {
				defer wg.Done()
				ok, _, _ := db.DismissCleanupItem(id, "user dismissed")
				dismissedOK = ok
			}()
			wg.Wait()
			_, statErr := os.Stat(sf)
			if dismissedOK && os.IsNotExist(statErr) {
				t.Fatalf("iter %d: dismiss succeeded yet source file was deleted!", i)
			}
		}
	})
}

type t15DeepDriver struct {
	storage.Driver
}

func (d *t15DeepDriver) Ping(context.Context) (int64, error) { return 1, nil }
func (d *t15DeepDriver) List(_ context.Context, p string) ([]storage.Entry, error) {
	depth := strings.Count(strings.Trim(p, "/"), "/")
	if p == "/" {
		depth = 0
	} else {
		depth++
	}
	child := strings.TrimSuffix(p, "/") + "/d"
	if depth >= 26 {
		return []storage.Entry{{Name: "DeepMovie.2024.mkv", Path: strings.TrimSuffix(p, "/") + "/DeepMovie.2024.mkv", SizeByte: 100}}, nil
	}
	return []storage.Entry{{Name: "d", Path: child, IsDir: true}}, nil
}

func TestPhase1WebDAV20001NoStrmDeletion(t *testing.T) {
	db := phase1DB(t)
	var expanded atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "PROPFIND" {
			http.Error(w, "unexpected", 405)
			return
		}
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(207)
		_, _ = fmt.Fprint(w, `<multistatus xmlns="DAV:">`)
		item := func(name string) {
			_, _ = fmt.Fprintf(w, `<response><href>/%s</href><propstat><prop><getcontentlength>100000000</getcontentlength></prop><status>HTTP/1.1 200 OK</status></propstat></response>`, name)
		}
		for i := 0; i < 5; i++ {
			item(fmt.Sprintf("Movie%d.2024.mkv", i))
		}
		if expanded.Load() {
			for i := 0; i < 19995; i++ {
				item(fmt.Sprintf("nonmedia%d.txt", i))
			}
		}
		item("StillHere.2024.mkv")
		_, _ = fmt.Fprint(w, `</multistatus>`)
	}))
	defer srv.Close()

	src, _ := db.SaveStorage(store.Storage{Name: "dav", DriverType: "webdav", Enabled: true, Config: store.StorageConfig{RootPath: "/", Host: srv.URL}})
	dst := t.TempDir()
	target, _ := db.SaveStorage(store.Storage{Name: "local", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: dst}})
	p, _ := db.SavePipeline(store.Pipeline{
		Name: "WebDAV t15", Enabled: true, SrcStorage: src.ID, SrcPath: "/", DstStorage: target.ID, DstPath: "/",
		Modules: []store.TaskModule{{ID: "m1", Type: "strm_gen", Enabled: true, Config: map[string]any{"format": "path", "structure": "tree", "updateMode": "sync", "dirTimeCheck": false}}},
		Strm:    store.StrmOptions{UpdateMode: "sync", Format: "path", Structure: "tree"},
		Safety:  store.SafetyOptions{Override: true, BlockOnError: true, BlockFlatConflict: true, MaxDeletePct: 30, MinFileCount: 50, GraceRuns: 3},
	})
	runner := NewRunner(db, nil)
	before, err := runner.Run(context.Background(), p.ID, "manual", "", false, true)
	if err != nil || before.Status != "ok" {
		t.Fatalf("initial run failed: rec=%+v err=%v", before, err)
	}
	strm := filepath.Join(dst, "StillHere.2024.strm")
	if _, err := os.Stat(strm); err != nil {
		t.Fatalf("setup missing strm: %v", err)
	}
	expanded.Store(true)
	after, err := runner.Run(context.Background(), p.ID, "manual", "", false, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(strm); err != nil || after.Status == "ok" {
		t.Fatalf("20001 items must mark incomplete & keep STRM: status=%s fail=%d strmMissing=%v", after.Status, after.Fail, os.IsNotExist(err))
	}
}

func TestPhase1Depth25AndInvalidIgnoreRegex(t *testing.T) {
	// 1. walkStorage depth > 24 returns truncation error.
	if _, err := walkStorage(context.Background(), &t15DeepDriver{}, "/"); err == nil {
		t.Fatalf("expected walkStorage to return error when depth exceeds 24")
	}

	// 2. STRM walk serial & concurrent both mark complete=false on depth > 24.
	for _, conc := range []int{1, 4} {
		res := walkWithDirMtimeCheck(context.Background(), &t15DeepDriver{}, "/", "", false, nil, ResolvedPlugin{}, nil, nil, ResolvedPlugin{}, 0, false, conc)
		if res.complete {
			t.Fatalf("conc=%d expected res.complete=false on depth > 24", conc)
		}
	}

	// 3. Invalid IgnoreRegex must fail closed instead of silently ignoring regex.
	db := phase1DB(t)
	src, dst := t.TempDir(), t.TempDir()
	_ = os.WriteFile(filepath.Join(src, "Movie.2024.mkv"), []byte("1234"), 0o600)
	srcSt, _ := db.SaveStorage(store.Storage{Name: "s", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: src}})
	dstSt, _ := db.SaveStorage(store.Storage{Name: "d", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: dst}})
	srcDrv, _ := storage.OpenDriver(srcSt)
	dstDrv, _ := storage.OpenDriver(dstSt)
	p := store.Pipeline{
		ID: "p_badre", Name: "BadRegex", SrcStorage: srcSt.ID, SrcPath: "/", DstStorage: dstSt.ID, DstPath: "/",
		Strm:   store.StrmOptions{Format: "path", Structure: "tree", UpdateMode: "sync"},
		Filter: store.FilterOptions{IgnoreRegex: "[unclosed"},
	}
	rec := store.RunRecord{ID: "r_badre", TaskID: p.ID, TaskName: p.Name}
	st := NewRunner(db, nil).ExecuteStrmModuleWithScope(context.Background(), p, &rec, srcSt.ID, srcDrv, dstSt, dstDrv, "/", "/", map[string]ResolvedPlugin{}, false, nil, false, nil, false, p.ID, "", "")
	if !st.ScanIncomplete || st.Failed == 0 {
		t.Fatalf("invalid IgnoreRegex must mark ScanIncomplete=true and Failed>0, got %+v", st)
	}
}

func TestPhase1LocalSymlinkLoopNoExplosion(t *testing.T) {
	root := t.TempDir()
	dirA := filepath.Join(root, "a")
	dirB := filepath.Join(root, "b")
	_ = os.MkdirAll(dirA, 0o700)
	_ = os.MkdirAll(dirB, 0o700)
	_ = os.WriteFile(filepath.Join(dirA, "movie.mkv"), []byte("x"), 0o600)
	if err := os.Symlink(dirB, filepath.Join(dirA, "to_b")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if err := os.Symlink(dirA, filepath.Join(dirB, "to_a")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	drv := storage.NewLocalDriver(root, false, "")
	done := make(chan struct{})
	var files []storage.Entry
	var err error
	go func() {
		files, err = walkStorage(context.Background(), drv, "/")
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatalf("walkStorage hung/exploded on local symlink loop")
	}
	if err != nil {
		t.Fatalf("expected symlink loop handled gracefully via CanonicalDirKey, got err=%v", err)
	}
	if len(files) != 1 {
		t.Fatalf("expected exactly 1 unique file, got %d", len(files))
	}
}
