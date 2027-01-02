package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

type p7TamperFastPathDrv struct {
	storage.Driver
	tamperFn func()
	calls    atomic.Int32
}

func (d *p7TamperFastPathDrv) Type() string                       { return "guangya" }
func (d *p7TamperFastPathDrv) Ping(context.Context) (int64, error) { return 1, nil }
func (d *p7TamperFastPathDrv) WriteStream(_ context.Context, dstRel string, size int64, r io.Reader, _ bool) (storage.Entry, error) {
	if d.calls.Add(1) == 1 && d.tamperFn != nil {
		// Simulate content tampered and mtime restored between pre-hash and driver reading *os.File.
		d.tamperFn()
	}
	b, err := io.ReadAll(r)
	if err != nil {
		return storage.Entry{}, err
	}
	_, gcid, herr := storage.CalculateFileHashes(strings.NewReader(string(b)), int64(len(b)))
	if herr != nil {
		return storage.Entry{}, herr
	}
	return storage.Entry{
		FileID:   "gy-fid-1",
		Name:     filepath.Base(dstRel),
		Path:     dstRel,
		SizeByte: int64(len(b)),
		Hash:     gcid,
		HashAlg:  "gcid",
	}, nil
}

func TestFastPath_ChangedAndRestoredBlockedByGCID(t *testing.T) {
	dir := t.TempDir()
	srcFile := filepath.Join(dir, "video.mkv")
	orig := []byte("AAAAAAAAAAAA")
	if err := os.WriteFile(srcFile, orig, 0o600); err != nil {
		t.Fatal(err)
	}
	origInfo, _ := os.Stat(srcFile)
	origMod := origInfo.ModTime()

	drv := &p7TamperFastPathDrv{
		tamperFn: func() {
			_ = os.WriteFile(srcFile, []byte("BBBBBBBBBBBB"), 0o600)
			_ = os.Chtimes(srcFile, origMod, origMod)
		},
	}
	srcSt := store.Storage{ID: "src", DriverType: "local", Config: store.StorageConfig{RootPath: dir}}
	dstSt := store.Storage{ID: "dst", DriverType: "guangya"}
	srcDrv, _ := storage.OpenDriver(srcSt)

	res := copyStreamWithBinding(context.Background(), srcSt, dstSt, srcDrv, drv, storage.Entry{Name: "video.mkv", Path: "/video.mkv", SizeByte: int64(len(orig))}, "/video.mkv", true, true, storage.WritePrecondition{}, 0, nil)
	if drv.calls.Load() != 1 {
		t.Fatalf("expected guangya fast-path WriteStream called once, got %d", drv.calls.Load())
	}
	if !errors.Is(res.err, storage.ErrContentMismatch) || res.streamOK {
		t.Fatalf("changedAndRestored MUST be rejected by GCID mismatch and streamOK=false, got %+v", res)
	}
	if _, err := os.Stat(srcFile); err != nil {
		t.Fatalf("source file must remain intact: %v", err)
	}
}

type p7PanicRemoveParentDrv struct {
	storage.Driver
	removed atomic.Bool
}

func (d *p7PanicRemoveParentDrv) Type() string                       { return "p7panicparent" }
func (d *p7PanicRemoveParentDrv) Ping(context.Context) (int64, error) { return 1, nil }
func (d *p7PanicRemoveParentDrv) Stat(context.Context, string) (storage.Entry, error) {
	return storage.Entry{}, os.ErrNotExist
}
func (d *p7PanicRemoveParentDrv) List(context.Context, string) ([]storage.Entry, error) {
	panic("boom during post-delete parent dir cleanup")
}
func (d *p7PanicRemoveParentDrv) Remove(context.Context, []string) error {
	d.removed.Store(true)
	return nil
}

func TestCleanup_PostDeleteParentPanicReturnsDeletedTrue(t *testing.T) {
	db := p6OpenDB(t)
	srcDir := t.TempDir()
	dstDir := t.TempDir()
	srcSub := filepath.Join(srcDir, "sub")
	_ = os.MkdirAll(srcSub, 0o755)
	srcFile := filepath.Join(srcSub, "a.mkv")
	content := []byte("hello-cleanup")
	_ = os.WriteFile(srcFile, content, 0o600)
	dstFile := filepath.Join(dstDir, "a.mkv")
	_ = os.WriteFile(dstFile, content, 0o600)
	sum := sha256.Sum256(content)
	hexSum := hex.EncodeToString(sum[:])

	srcSt, _ := db.SaveStorage(store.Storage{Name: "src", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: srcDir}})
	dstSt, _ := db.SaveStorage(store.Storage{Name: "dst", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: dstDir}})
	pl, _ := db.SavePipeline(store.Pipeline{
		Name: "p-panic-cleanup", Enabled: true, Steps: []string{"backup"},
		SrcStorage: srcSt.ID, SrcPath: "/", DstStorage: dstSt.ID, DstPath: "/",
		Backup: store.BackupOptions{CleanEnabled: true, CleanDays: 0},
	})
	fi, _ := os.Lstat(srcFile)
	id, err := db.EnqueueCleanup(store.CleanupItem{
		TaskID:        pl.ID,
		File:          srcFile,
		TargetRef:     dstSt.ID + ":/a.mkv",
		Due:           time.Now().Add(-time.Minute).Format(time.RFC3339),
		Status:        "ready",
		ExpectedSize:  int64(len(content)),
		ExpectedHash:  hexSum,
		SourceSize:    int64(len(content)),
		SourceMtimeNs: fi.ModTime().UnixNano(),
		SourceHash:    hexSum,
		TargetHash:    hexSum,
		TargetHashAlg: "sha256",
	})
	if err != nil {
		t.Fatal(err)
	}
	panicked := false
	testPostDeleteCleanupHook = func() {
		panicked = true
		panic("simulated post-delete parent cleanup panic")
	}
	t.Cleanup(func() { testPostDeleteCleanupHook = nil })

	deleted, blocked := verifyOneCleanupItem(context.Background(), db, id, time.Now())
	item, _ := db.GetCleanupItem(id)
	if !panicked {
		t.Fatal("expected testPostDeleteCleanupHook to trigger panic after phase=deleted")
	}
	if !deleted || blocked {
		t.Fatalf("expected deleted=true blocked=false after post-delete panic, got deleted=%v blocked=%v reason=%s", deleted, blocked, item.Reason)
	}
	if item.Status != "deleted" {
		t.Fatalf("expected DB cleanup status to remain deleted, got %q", item.Status)
	}
	if _, err := os.Stat(srcFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected source file deleted, err=%v", err)
	}
}

func TestQuarantineLocal_CancelWithFailedRestoreMarksBlocked(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "keep.mkv")
	data := []byte("important-data")
	_ = os.WriteFile(target, data, 0o600)
	linfo, _ := os.Lstat(target)
	sum := sha256.Sum256(data)
	hexSum := hex.EncodeToString(sum[:])

	// Case: context cancelled while a new occupant file blocks restoring targetPath.
	ctx, cancel := context.WithCancel(context.Background())
	var qPath string
	testAfterQuarantineHook = func(tp, qp string) {
		qPath = qp
		_ = os.WriteFile(tp, []byte("new-occupant"), 0o600)
		cancel()
	}
	t.Cleanup(func() { testAfterQuarantineHook = nil })

	del, cancelled, why := quarantineAndVerifyDeleteLocal(ctx, target, linfo, int64(len(data)), hexSum)
	if del || cancelled {
		t.Fatalf("failed restore on cancel MUST return del=false cancelled=false (turn blocked), got del=%v cancelled=%v why=%s", del, cancelled, why)
	}
	if !strings.Contains(why, ".cirro-del-") {
		t.Fatalf("expected reason to include quarantine path .cirro-del-, got %q", why)
	}
	if b, err := os.ReadFile(target); err != nil || string(b) != "new-occupant" {
		t.Fatalf("expected new occupant preserved at targetPath, got %q err=%v", string(b), err)
	}
	if b, err := os.ReadFile(qPath); err != nil || string(b) != string(data) {
		t.Fatalf("expected quarantine file intact at %s, got %q err=%v", qPath, string(b), err)
	}
}

func TestRunLoop_PausedDrainStopsOnMaintenanceAndCleansQueueOnErr(t *testing.T) {
	db := p6OpenDB(t)
	pl, _ := db.SavePipeline(store.Pipeline{
		Name: "maint_drain", Enabled: true, Steps: []string{"backup"},
		SrcStorage: "local-default", SrcPath: "/", DstStorage: "local-default", DstPath: "/out",
	})
	r := NewRunner(db, nil)

	// Case 1: restoring=true cancels queued manual run during drain.
	qRec := store.RunRecord{ID: "q-manual-1", TaskID: pl.ID, TaskName: pl.Name, TriggerSource: "manual", Status: "queued", Start: time.Now().Format(time.RFC3339)}
	_ = db.CreateRun(qRec)
	r.mu.Lock()
	r.restoring = true
	r.running[pl.ID] = func() {}
	r.queues[pl.ID] = []queuedRun{{ctx: context.Background(), pipelineID: pl.ID, triggerSource: "manual", rec: qRec}}
	r.mu.Unlock()

	r.runLoop(context.Background(), func() {}, pl, store.RunRecord{ID: "holder-m", TaskID: pl.ID, TaskName: pl.Name, Status: "running", Start: time.Now().Format(time.RFC3339)}, "", false, nil)
	runs, _ := db.ListRuns(20)
	var got store.RunRecord
	for _, x := range runs {
		if x.ID == "q-manual-1" {
			got = x
			break
		}
	}
	if got.Status != "cancelled" {
		t.Fatalf("expected queued manual run cancelled during maintenance, got %+v", got)
	}
}

func TestEntrypointScript_BusyBoxCompatAndWhitelistBeforeMkdir(t *testing.T) {
	root := filepath.Join("..", "..")
	epBytes, err := os.ReadFile(filepath.Join(root, "docker-entrypoint.sh"))
	if err != nil {
		t.Fatal(err)
	}
	ep := string(epBytes)
	if strings.Contains(ep, "\r") {
		t.Fatal("docker-entrypoint.sh must use pure LF")
	}
	for _, line := range strings.Split(ep, "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "#") {
			continue
		}
		if strings.Contains(trim, "-quit") {
			t.Fatalf("docker-entrypoint.sh must NOT use GNU-only find -quit (breaks Alpine BusyBox): %s", trim)
		}
	}
	idxTravel := strings.Index(ep, "*/../*")
	idxMkdir := strings.Index(ep, `mkdir -p "$DATA_DIR"`)
	if idxTravel < 0 || idxMkdir < 0 || idxTravel > idxMkdir {
		t.Fatalf("whitelist & traversal check MUST appear BEFORE mkdir -p (idxTravel=%d idxMkdir=%d)", idxTravel, idxMkdir)
	}
	if !strings.Contains(ep, "head -n 1") {
		t.Fatal("expected POSIX-compatible head -n 1 check")
	}

	dfBytes, err := os.ReadFile(filepath.Join(root, "Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	df := string(dfBytes)
	if !strings.Contains(df, `id -u`) || !strings.Contains(df, `${PUID:-1000}:${PGID:-1000}`) {
		t.Fatal("Dockerfile HEALTHCHECK must support non-root and dynamic PUID/PGID")
	}

	dcBytes, err := os.ReadFile(filepath.Join(root, "docker-compose.yml"))
	if err != nil {
		t.Fatal(err)
	}
	dc := string(dcBytes)
	if !strings.Contains(dc, "CMD-SHELL") || !strings.Contains(dc, `id -u`) {
		t.Fatal("docker-compose.yml healthcheck must use CMD-SHELL supporting non-root")
	}
}
