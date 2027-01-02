package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func p6OpenDB(t *testing.T) *store.DB {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "p6.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

type p6MemDrv struct {
	storage.Driver
	mu         sync.Mutex
	statByPath map[string]storage.Entry
	statErr    error
	listItems  []storage.Entry
	listErr    error
	onWrite    func(p string)
	onRemove   func(p string)
	removed    []string
	writeEnt   storage.Entry
	writeErr   error
}

func (d *p6MemDrv) Ping(context.Context) (int64, error) { return 1, nil }
func (d *p6MemDrv) Stat(_ context.Context, p string) (storage.Entry, error) {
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
func (d *p6MemDrv) List(context.Context, string) ([]storage.Entry, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.listErr != nil {
		return nil, d.listErr
	}
	return append([]storage.Entry(nil), d.listItems...), nil
}
func (d *p6MemDrv) WriteStream(_ context.Context, p string, size int64, r io.Reader, _ bool) (storage.Entry, error) {
	n, _ := io.Copy(io.Discard, r)
	if d.onWrite != nil {
		d.onWrite(p)
	}
	if d.writeErr != nil {
		return storage.Entry{}, d.writeErr
	}
	e := d.writeEnt
	if e.Path == "" {
		e.Path = p
	}
	if e.SizeByte == 0 {
		e.SizeByte = n
	}
	return e, nil
}
func (d *p6MemDrv) Remove(_ context.Context, ps []string) error {
	for _, p := range ps {
		if d.onRemove != nil {
			d.onRemove(p)
		}
		d.mu.Lock()
		d.removed = append(d.removed, p)
		d.mu.Unlock()
	}
	return nil
}

func TestOpenListSyncCleanup_ReplacedEqualSizeContentBlocked(t *testing.T) {
	var mu sync.Mutex
	files := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/fs/get":
			var req struct{ Path string `json:"path"` }
			_ = json.NewDecoder(r.Body).Decode(&req)
			mu.Lock()
			content, ok := files[req.Path]
			mu.Unlock()
			if !ok {
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 404, "message": "not found"})
				return
			}
			// Simulate concurrent equal-size replacement right before post-upload Stat.
			if req.Path == "/movie.mkv" {
				content = "replaced"
			}
			sum := sha256.Sum256([]byte(content))
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 200,
				"data": map[string]any{
					"id": "ol-1", "name": path.Base(req.Path), "size": len(content), "is_dir": false,
					"hash_info": map[string]string{"sha256": hex.EncodeToString(sum[:])},
				},
			})
		case "/api/fs/put":
			fp, _ := url.PathUnescape(r.Header.Get("File-Path"))
			raw, _ := io.ReadAll(r.Body)
			mu.Lock()
			files[fp] = string(raw)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "message": "ok"})
		case "/api/fs/rename":
			var req struct{ Path, Name string }
			_ = json.NewDecoder(r.Body).Decode(&req)
			dst := path.Clean(path.Join(path.Dir(req.Path), req.Name))
			mu.Lock()
			files[dst] = files[req.Path]
			delete(files, req.Path)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "message": "ok"})
		case "/api/fs/remove":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "message": "ok"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	db := p6OpenDB(t)
	srcDir := t.TempDir()
	srcFile := filepath.Join(srcDir, "movie.mkv")
	_ = os.WriteFile(srcFile, []byte("original"), 0o600)
	srcSt, _ := db.SaveStorage(store.Storage{Name: "src", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: srcDir}})
	dstSt, _ := db.SaveStorage(store.Storage{Name: "ol", DriverType: "openlist", Enabled: true, Config: store.StorageConfig{Host: srv.URL, RootPath: "/", Token: "tok"}})
	srcDrv, _ := storage.OpenDriverWithDB(db, srcSt)
	dstDrv, _ := storage.OpenDriverWithDB(db, dstSt)

	res := copyStreamWithBinding(context.Background(), srcSt, dstSt, srcDrv, dstDrv, storage.Entry{Name: "movie.mkv", Path: "/movie.mkv", SizeByte: 8}, "/movie.mkv", true, true, storage.WritePrecondition{}, 0, nil)
	if res.err == nil && (res.streamOK || res.targetHash != "") {
		t.Fatalf("equal-size replaced content MUST NOT pass stream binding: %+v", res)
	}
	if _, err := os.Stat(srcFile); err != nil {
		t.Fatalf("source file must stay intact: %v", err)
	}
}

func TestOpenListSyncCleanup_FileIDOnlyWithoutHashInfoBlocked(t *testing.T) {
	db := p6OpenDB(t)
	srcDir := t.TempDir()
	srcFile := filepath.Join(srcDir, "clip.mkv")
	_ = os.WriteFile(srcFile, []byte("hello"), 0o600)
	h, _ := fileSHA256(srcFile)
	srcSt, _ := db.SaveStorage(store.Storage{Name: "src", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: srcDir}})
	drvName := "p6_fid_only"
	d := &p6MemDrv{statByPath: map[string]storage.Entry{"/clip.mkv": {FileID: "fid-99", SizeByte: 5, Hash: ""}}}
	storage.RegisterDriverFactory(drvName, 260, storage.DriverDescriptor{}, func(storage.DriverConfig) (storage.Driver, error) { return d, nil }, nil)
	dstSt, _ := db.SaveStorage(store.Storage{Name: "dst", DriverType: drvName, Enabled: true})
	pl, _ := db.SavePipeline(store.Pipeline{Name: "p", Enabled: true, Steps: []string{"backup"}, SrcStorage: srcSt.ID, SrcPath: "/", DstStorage: dstSt.ID, DstPath: "/"})
	id, err := db.EnqueueCleanup(store.CleanupItem{
		TaskID: pl.ID, Task: pl.Name, File: srcFile, TargetRef: dstSt.ID + ":/clip.mkv",
		ExpectedSize: 5, ExpectedHash: h, SourceHash: h, SourceHashAlg: "sha256",
		TargetFileID: "fid-99", TargetHash: "", TargetHashAlg: "",
		Due: time.Now().Add(-time.Hour).Format(time.RFC3339), Status: "ready",
	})
	if err != nil {
		t.Fatal(err)
	}
	del, blk := VerifyAndDeleteCleanup(db, []int64{id})
	if del != 0 || blk != 1 {
		t.Fatalf("FileID-only without hash must be blocked: del=%d blk=%d", del, blk)
	}
	if _, err := os.Stat(srcFile); err != nil {
		t.Fatalf("source file must remain intact: %v", err)
	}
}

func TestLocalSyncCleanup_WriteStreamStatInsideLock(t *testing.T) {
	dstDir := t.TempDir()
	drv := storage.NewLocalDriver(dstDir, false, "")
	ent, err := drv.WriteStream(context.Background(), "/a.mkv", 5, strings.NewReader("hello"), true)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("hello"))
	if ent.HashAlg != "sha256" || !strings.EqualFold(ent.Hash, hex.EncodeToString(sum[:])) || ent.SizeByte != 5 {
		t.Fatalf("expected locked sha256 metadata, got %+v", ent)
	}
}

func TestUploadStream_SourceMutatedMidStreamRejected(t *testing.T) {
	db := p6OpenDB(t)
	srcDir := t.TempDir()
	srcFile := filepath.Join(srcDir, "mut.mkv")
	_ = os.WriteFile(srcFile, []byte("aaaa"), 0o600)
	srcSt, _ := db.SaveStorage(store.Storage{Name: "src", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: srcDir}})
	srcDrv, _ := storage.OpenDriverWithDB(db, srcSt)
	dstDrv := &p6MemDrv{
		onWrite: func(string) {
			_ = os.WriteFile(srcFile, []byte("bbbb"), 0o600)
		},
	}
	dstSt := store.Storage{Name: "dst", DriverType: "openlist"}
	res := copyStreamWithBinding(context.Background(), srcSt, dstSt, srcDrv, dstDrv, storage.Entry{Name: "mut.mkv", Path: "/mut.mkv", SizeByte: 4}, "/mut.mkv", true, true, storage.WritePrecondition{}, 0, nil)
	if res.streamOK {
		t.Fatalf("mutated source mid-stream must fail streamOK: %+v", res)
	}
}

func TestCleanupSubUpgrade_ZeroSizeAndNoFingerprintBlocked(t *testing.T) {
	db := p6OpenDB(t)
	dir := t.TempDir()
	oldFile := filepath.Join(dir, "S01E01.720p.mkv")
	newFile := filepath.Join(dir, "S01E01.2160p.mkv")
	_ = os.WriteFile(oldFile, []byte("olddata"), 0o600)
	_ = os.WriteFile(newFile, []byte{}, 0o600)
	oldH, _ := fileSHA256(oldFile)
	st, _ := db.SaveStorage(store.Storage{Name: "L", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: dir}})
	subObj, _ := db.SaveSubscription(store.Subscription{Title: "S", MediaType: "tv", SeasonNum: 1, PrimaryStorageID: st.ID, PrimaryDstPath: "/", AllowUpgrade: true})
	_ = db.EnqueueUpgradeDeletionWithSnapshot(store.UpgradeDeletionInput{
		SubID: subObj.ID, SubTitle: "S", OldStorageID: st.ID, OldPath: "/S01E01.720p.mkv",
		OldSize: 7, OldHash: oldH, OldHashAlg: "sha256",
		NewStorageID: st.ID, NewPath: "/S01E01.2160p.mkv", NewSize: 0,
		GraceHours: 1,
	})
	q, _ := db.ListCleanupQueue()
	if len(q) != 1 {
		t.Fatalf("expected 1 queued item, got %d", len(q))
	}
	_, _ = db.SQL().Exec(`UPDATE deletion_queue SET due_at=? WHERE id=?`, time.Now().Add(-time.Hour).Format(time.RFC3339), q[0].ID)
	del, blk := VerifyAndDeleteCleanup(db, []int64{q[0].ID})
	if del != 0 || blk != 1 {
		t.Fatalf("zero-size / fingerprint-less replacement must be blocked: del=%d blk=%d", del, blk)
	}
	if _, err := os.Stat(oldFile); err != nil {
		t.Fatalf("old file must stay intact: %v", err)
	}
}

func TestVerifyOneCleanupItem_PanicDuringDeletingMarksBlocked(t *testing.T) {
	db := p6OpenDB(t)
	dir := t.TempDir()
	oldFile := filepath.Join(dir, "S01E01.mkv")
	_ = os.WriteFile(oldFile, []byte("old"), 0o600)
	var panicking atomic.Bool
	panicking.Store(true)
	drvName := "p6_panic_del"
	d := &p6MemDrv{
		statByPath: map[string]storage.Entry{
			"/old.mkv": {FileID: "old-fid", SizeByte: 10, Hash: "h-old"},
			"/new.mkv": {FileID: "new-fid", SizeByte: 20, Hash: "h-new"},
		},
		onRemove: func(p string) {
			if panicking.Load() && p == "/old.mkv" {
				panic("simulated crash during Remove")
			}
		},
	}
	storage.RegisterDriverFactory(drvName, 261, storage.DriverDescriptor{}, func(storage.DriverConfig) (storage.Driver, error) { return d, nil }, nil)
	st, _ := db.SaveStorage(store.Storage{Name: "P", DriverType: drvName, Enabled: true})
	subObj, _ := db.SaveSubscription(store.Subscription{Title: "S", MediaType: "tv", SeasonNum: 1, PrimaryStorageID: st.ID, PrimaryDstPath: "/", AllowUpgrade: true})
	_ = db.EnqueueUpgradeDeletionWithSnapshot(store.UpgradeDeletionInput{
		SubID: subObj.ID, SubTitle: "S", OldStorageID: st.ID, OldPath: "/old.mkv", OldFileID: "old-fid", OldSize: 10, OldHash: "h-old",
		NewStorageID: st.ID, NewPath: "/new.mkv", NewFileID: "new-fid", NewSize: 20, NewHash: "h-new", GraceHours: 1,
	})
	q, _ := db.ListCleanupQueue()
	_, _ = db.SQL().Exec(`UPDATE deletion_queue SET due_at=? WHERE id=?`, time.Now().Add(-time.Hour).Format(time.RFC3339), q[0].ID)
	del, blk := VerifyAndDeleteCleanup(db, []int64{q[0].ID})
	if del != 0 || blk != 1 {
		t.Fatalf("panic during deleting must return del=0 blk=1, got %d %d", del, blk)
	}
	got, _ := db.GetCleanupItem(q[0].ID)
	if got.Status != "blocked" {
		t.Fatalf("panic during deleting must transition DB row to blocked (not stuck deleting), got %s", got.Status)
	}
}

func TestQuarantineLocal_CancelDoesNotMarkBlockedAndRestoreNoClobber(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "video.mkv")
	_ = os.WriteFile(target, []byte("abcdef"), 0o600)
	linfo, _ := os.Lstat(target)
	h, _ := fileSHA256(target)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	del, cancelled, why := quarantineAndVerifyDeleteLocal(ctx, target, linfo, 6, h)
	if del || !cancelled {
		t.Fatalf("cancelled quarantine delete must return cancelled=true del=false, got del=%v cancel=%v why=%s", del, cancelled, why)
	}
	b, err := os.ReadFile(target)
	if err != nil || string(b) != "abcdef" {
		t.Fatalf("cancelled quarantine delete must restore original file, got %q err=%v", string(b), err)
	}
}

func TestStrmSync_DoesNotHijackUnownedExistingStrm(t *testing.T) {
	db := p6OpenDB(t)
	srcDir := t.TempDir()
	dstDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(srcDir, "Movie.mkv"), []byte("video"), 0o600)
	manualStrm := filepath.Join(dstDir, "Movie.strm")
	_ = os.WriteFile(manualStrm, []byte("http://manual.example/custom.mkv"), 0o600)

	srcSt, _ := db.SaveStorage(store.Storage{Name: "src", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: srcDir}})
	dstSt, _ := db.SaveStorage(store.Storage{Name: "dst", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: dstDir}})
	pl, _ := db.SavePipeline(store.Pipeline{
		Name: "strm_no_hijack", Enabled: true, Steps: []string{"strm"},
		SrcStorage: srcSt.ID, SrcPath: "/", DstStorage: dstSt.ID, DstPath: "/",
		Strm: store.StrmOptions{UpdateMode: "sync", CompareContent: false, Overwrite: false},
		Safety: store.SafetyOptions{GraceRuns: 1, MinFileCount: 0, MaxDeletePct: 0},
	})
	r := NewRunner(db, nil)
	if _, err := r.RunWithOverrides(context.Background(), pl.ID, "manual", "", false, true, nil); err != nil {
		t.Fatal(err)
	}
	// Remove source video and re-run sync; manually created .strm MUST NOT be deleted.
	_ = os.Remove(filepath.Join(srcDir, "Movie.mkv"))
	if _, err := r.RunWithOverrides(context.Background(), pl.ID, "manual", "", false, true, nil); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(manualStrm)
	if err != nil || string(b) != "http://manual.example/custom.mkv" {
		t.Fatalf("unowned manual .strm was hijacked or deleted: %q err=%v", string(b), err)
	}
}

type p6BlockDrv struct {
	storage.Driver
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (d *p6BlockDrv) Type() string                       { return "p6blockdrv" }
func (d *p6BlockDrv) Ping(context.Context) (int64, error) { return 1, nil }
func (d *p6BlockDrv) List(ctx context.Context, _ string) ([]storage.Entry, error) {
	d.once.Do(func() {
		close(d.entered)
		select {
		case <-d.release:
		case <-ctx.Done():
		}
	})
	return nil, nil
}
func (d *p6BlockDrv) Stat(context.Context, string) (storage.Entry, error) {
	return storage.Entry{}, os.ErrNotExist
}

var (
	p6BlockMu      sync.Mutex
	p6BlockCurrent *p6BlockDrv
	p6BlockRegOnce sync.Once
)

func registerP6BlockDriver() {
	p6BlockRegOnce.Do(func() {
		storage.RegisterDriverFactory("p6blockdrv", 999, storage.DriverDescriptor{ID: "p6blockdrv", Name: "p6block"}, func(storage.DriverConfig) (storage.Driver, error) {
			p6BlockMu.Lock()
			defer p6BlockMu.Unlock()
			return p6BlockCurrent, nil
		}, nil)
	})
}

func TestRunner_PausedQueueSkipsAutoKeepsManual(t *testing.T) {
	registerP6BlockDriver()
	blk := &p6BlockDrv{entered: make(chan struct{}), release: make(chan struct{})}
	p6BlockMu.Lock()
	p6BlockCurrent = blk
	p6BlockMu.Unlock()

	db := p6OpenDB(t)
	dstDir := t.TempDir()
	srcSt, _ := db.SaveStorage(store.Storage{Name: "blk", DriverType: "p6blockdrv", Enabled: true})
	dstSt, _ := db.SaveStorage(store.Storage{Name: "dst", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: dstDir}})
	pl, _ := db.SavePipeline(store.Pipeline{
		Name: "pause_keep_manual", Enabled: true, Steps: []string{"backup"},
		SrcStorage: srcSt.ID, SrcPath: "/", DstStorage: dstSt.ID, DstPath: "/",
	})
	r := NewRunner(db, nil)

	// Start blocking holder run.
	holderRec, err := r.RunWithOverrides(context.Background(), pl.ID, "manual", "", false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-blk.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("holder run did not enter blocking List")
	}

	// Enqueue cron first, then manual while holder is actively running.
	cronRec, err := r.RunWithOverrides(context.Background(), pl.ID, "cron", "", false, false, nil)
	if err != nil || cronRec.Status != "queued" {
		close(blk.release)
		t.Fatalf("expected cron run queued, got %+v err=%v", cronRec, err)
	}
	manRec, err := r.RunWithOverrides(context.Background(), pl.ID, "manual", "", false, false, nil)
	if err != nil || manRec.Status != "queued" {
		close(blk.release)
		t.Fatalf("expected manual run queued, got %+v err=%v", manRec, err)
	}

	// Pause the pipeline BEFORE releasing holder; drainNext must cancel cron and execute manual.
	pl.Enabled = false
	if _, err := db.SavePipeline(pl); err != nil {
		close(blk.release)
		t.Fatal(err)
	}
	close(blk.release)

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		runs, _ := db.ListRuns(20)
		byID := map[string]store.RunRecord{}
		for _, x := range runs {
			byID[x.ID] = x
		}
		if byID[holderRec.ID].Status == "ok" && byID[cronRec.ID].Status == "cancelled" && byID[manRec.ID].Status == "ok" {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	runs, _ := db.ListRuns(20)
	t.Fatalf("expected holder=ok, cron=cancelled, manual=ok; got %+v", runs)
}

func TestRestoreBackup_NormalizesInFlightCleanupRows(t *testing.T) {
	db := p6OpenDB(t)
	bkDir := t.TempDir()
	idV, _ := db.EnqueueCleanup(store.CleanupItem{TaskID: "t", File: "/a", TargetRef: "s:/a", Due: time.Now().Format(time.RFC3339), Status: "verifying"})
	idD, _ := db.EnqueueCleanup(store.CleanupItem{TaskID: "t", File: "/b", TargetRef: "s:/b", Due: time.Now().Format(time.RFC3339), Status: "deleting"})
	snap, err := CreateBackup(db, bkDir, "v0.1.0", "test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RestoreBackupUnderMaintenance(db, bkDir, "v0.1.0", snap.ID); err != nil {
		t.Fatal(err)
	}
	gotV, _ := db.GetCleanupItem(idV)
	gotD, _ := db.GetCleanupItem(idD)
	if gotV.Status != "ready" || gotD.Status != "blocked" {
		t.Fatalf("expected verifying->ready and deleting->blocked after restore, got v=%s d=%s", gotV.Status, gotD.Status)
	}
}

func TestStrm_DeterministicScanAndZeroMaxDeletePctSemantics(t *testing.T) {
	mgr := NewStrmProtectionManagerForPipeline(t.TempDir(), "zero_pct", 10, 1, 0)
	if mgr.MaxDeleteRatio != 0 {
		t.Fatalf("MaxDeleteRatio==0 must disable ratio threshold instead of forcing 0.3, got %v", mgr.MaxDeleteRatio)
	}
	// With threshold=10 and maxDeleteRatio=0, deleting 5 of 6 items (83%) must NOT trigger protection.
	approved, prot, _ := mgr.ProcessScoped([]string{"a", "b", "c", "d", "e"}, []string{"f"}, 6, true, "")
	if len(approved) != 5 || prot != 0 {
		t.Fatalf("expected all 5 approved when maxDeleteRatio==0 and below threshold, got approved=%d prot=%d", len(approved), prot)
	}
	// Negative ratio defaults to 0.3.
	mgrNeg := NewStrmProtectionManagerForPipeline(t.TempDir(), "neg_pct", 10, 1, -1)
	if mgrNeg.MaxDeleteRatio != 0.3 {
		t.Fatalf("expected negative ratio to default to 0.3, got %v", mgrNeg.MaxDeleteRatio)
	}
}

func TestEntrypointScript_WhitelistNestedMountAndDeepMixedOwner(t *testing.T) {
	scriptPath := filepath.Join("..", "..", "docker-entrypoint.sh")
	raw, err := os.ReadFile(scriptPath)
	if err != nil {
		t.Fatalf("read docker-entrypoint.sh: %v", err)
	}
	text := string(raw)
	if strings.Contains(text, "\r") {
		t.Fatal("docker-entrypoint.sh MUST use pure LF line endings (no CR)")
	}
	for _, must := range []string{"case \"$PUID\" in", "case \"$PGID\" in", "readlink -f", "/data|/data/*", "-xdev", "! -type l", "chown -h", "exec su-exec"} {
		if !strings.Contains(text, must) {
			t.Fatalf("docker-entrypoint.sh missing required guardrail %q", must)
		}
	}
	if strings.Contains(text, "-maxdepth 3") {
		t.Fatal("docker-entrypoint.sh must NOT use -maxdepth 3 (misses deep mixed ownership)")
	}
	if sh, err := exec.LookPath("sh"); err == nil && runtime.GOOS != "windows" {
		if out, err := exec.Command(sh, "-n", scriptPath).CombinedOutput(); err != nil {
			t.Fatalf("sh -n failed: %v %s", err, string(out))
		}
	}
}

func TestCrossBuild_VersionInjectionForAPIAndMCP(t *testing.T) {
	outBin := filepath.Join(t.TempDir(), "cirro-ver-check")
	ver := "v9.8.7-p6test"
	ld := "-X github.com/XziXmn/CloudGather/v2/internal/api.AppVersion=" + ver +
		" -X github.com/XziXmn/CloudGather/v2/internal/mcp.DefaultServerVersion=" + ver
	cmd := exec.Command("go", "build", "-mod=readonly", "-ldflags="+ld, "-o", outBin, "../../cmd/cirro")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("version-injected build failed: %v %s", err, string(out))
	}
	b, err := os.ReadFile(outBin)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), ver) {
		t.Fatalf("expected injected version %q inside compiled binary", ver)
	}
}

func TestCopyStreamWithBinding_RetryAlreadyExistsDoesNotMaskInitialError(t *testing.T) {
	db := p6OpenDB(t)
	srcDir := t.TempDir()
	srcFile := filepath.Join(srcDir, "retry.mkv")
	_ = os.WriteFile(srcFile, []byte("hello"), 0o600)
	srcSt, _ := db.SaveStorage(store.Storage{Name: "src", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: srcDir}})
	srcDrv, _ := storage.OpenDriverWithDB(db, srcSt)
	var calls atomic.Int32
	dstDrv := &p6MemDrv{}
	dstDrv.onWrite = func(string) {
		if calls.Add(1) == 1 {
			dstDrv.writeErr = errors.New("gateway html error")
		} else {
			dstDrv.writeErr = storage.ErrAlreadyExists
		}
	}
	res := copyStreamWithBinding(context.Background(), srcSt, store.Storage{DriverType: "openlist"}, srcDrv, dstDrv, storage.Entry{Name: "retry.mkv", Path: "/retry.mkv", SizeByte: 5}, "/retry.mkv", false, true, storage.WritePrecondition{}, 1, nil)
	if res.err == nil || res.skippedExisting {
		t.Fatalf("retry ErrAlreadyExists must NOT mask initial failure as skippedExisting: %+v", res)
	}
	if !strings.Contains(res.err.Error(), "gateway html error") {
		t.Fatalf("expected wrapped initial error, got %v", res.err)
	}
}

var _ = errors.Is
