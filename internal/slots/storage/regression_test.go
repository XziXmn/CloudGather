package storage

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

// --- merged from round12_local_test.go ---

func TestRound12MountMarkerAncestorAndOverwriteGuards(t *testing.T) {
	root := t.TempDir()
	markerDir := filepath.Join(root, "guard")
	if err := os.MkdirAll(markerDir, 0o755); err != nil {
		t.Fatal(err)
	}
	markerFile := filepath.Join(markerDir, ".mounted")
	if err := os.WriteFile(markerFile, []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	drv := NewLocalDriver(root, true, "/guard/.mounted")
	ctx := context.Background()

	if err := drv.Remove(ctx, []string{"/guard"}); err == nil || !strings.Contains(err.Error(), "防掉盘") {
		t.Fatalf("expected Remove ancestor dir blocked, got %v", err)
	}
	if err := drv.Rename(ctx, "/guard", "guard2"); err == nil || !strings.Contains(err.Error(), "防掉盘") {
		t.Fatalf("expected Rename ancestor dir blocked, got %v", err)
	}
	if err := drv.Move(ctx, "/guard", "/other"); err == nil || !strings.Contains(err.Error(), "防掉盘") {
		t.Fatalf("expected Move ancestor dir blocked, got %v", err)
	}
	if _, err := drv.WriteStream(ctx, "/guard/.mounted", 3, strings.NewReader("bad"), true); err == nil || !strings.Contains(err.Error(), "防掉盘") {
		t.Fatalf("expected WriteStream overwrite marker blocked, got %v", err)
	}
	data, err := os.ReadFile(markerFile)
	if err != nil || string(data) != "ok" {
		t.Fatalf("marker file was modified: data=%q err=%v", string(data), err)
	}
}

func TestRound12FormatBytesLargeUnits(t *testing.T) {
	if got := FormatBytes(1 << 50); got != "1.0 PB" {
		t.Fatalf("1 PiB expected '1.0 PB', got %q", got)
	}
	if got := FormatBytes(1 << 60); got != "1.0 EB" {
		t.Fatalf("1 EiB expected '1.0 EB', got %q", got)
	}
}

// --- merged from round13_auth_test.go ---

type raceAuthProvider struct {
	started  chan struct{}
	release  chan struct{}
	once     sync.Once
	pollHits atomic.Int32
}

func (r *raceAuthProvider) StartQRLogin(_ context.Context, _ map[string]string) (*QRStartResult, error) {
	return &QRStartResult{QRContent: "https://example.com/qr", SessionData: map[string]string{"k": "1"}}, nil
}

func (r *raceAuthProvider) PollQRLogin(_ context.Context, _ map[string]string) (*QRPollResult, error) {
	r.pollHits.Add(1)
	r.once.Do(func() { close(r.started) })
	<-r.release
	return &QRPollResult{Status: "failed", Message: "stale slow failure"}, nil
}

func (r *raceAuthProvider) LoginPassword(_ context.Context, _, _ string, _ map[string]string) (*LoginResult, error) {
	return nil, ErrNotSupported
}

func (r *raceAuthProvider) SendSMSCode(_ context.Context, _ string, _ map[string]string) (*SMSSendResult, error) {
	return nil, ErrNotSupported
}

func (r *raceAuthProvider) VerifySMSLogin(_ context.Context, _, _ string, _ map[string]string) (*LoginResult, error) {
	return nil, ErrNotSupported
}

func TestRound13PollContextDedupeAndTerminalProtection(t *testing.T) {
	prov := &raceAuthProvider{
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
	RegisterAuthProvider("mock_r13_qr", prov)

	mgr := NewAuthSessionManager()
	sess, err := mgr.StartContext(context.Background(), "mock_r13_qr", "TestQR", nil)
	if err != nil {
		t.Fatal(err)
	}

	var (
		firstGot *AuthSession
		firstOK  bool
	)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		firstGot, firstOK = mgr.PollContext(context.Background(), sess.ID)
	}()
	<-prov.started

	// Concurrent second poll must not stampede upstream.
	mgr.PollContext(context.Background(), sess.ID)
	if prov.pollHits.Load() != 1 {
		close(prov.release)
		wg.Wait()
		t.Fatalf("expected single in-flight upstream poll, got %d", prov.pollHits.Load())
	}

	// Simulate session transitioning to authorized while slow poll is in flight.
	mgr.mu.Lock()
	mgr.sessions[sess.ID].Status = "authorized"
	mgr.sessions[sess.ID].Token = "good_tok"
	mgr.mu.Unlock()

	close(prov.release)
	wg.Wait()

	if !firstOK || firstGot == nil || firstGot.Status != "authorized" || firstGot.Token != "good_tok" {
		t.Fatalf("authorized session overwritten by slow poll: %+v", firstGot)
	}
	// Second read must NOT re-expose plaintext token stored in server memory.
	second, ok := mgr.Poll(sess.ID)
	if !ok || second.Status != "authorized" || second.Token != "" {
		t.Fatalf("expected plaintext token cleared after first authorized consumption, got %+v", second)
	}
}

// --- merged from wave_c_storage_test.go ---

type cancelAuthProvider struct {
	err error
}

func (c *cancelAuthProvider) DriverType() string { return "mock_wave_c" }
func (c *cancelAuthProvider) LoginPassword(context.Context, string, string, map[string]string) (*LoginResult, error) {
	return nil, ErrNotSupported
}
func (c *cancelAuthProvider) StartQRLogin(context.Context, map[string]string) (*QRStartResult, error) {
	return &QRStartResult{QRContent: "qr://ok", ExpiresInSec: 60, SessionData: map[string]string{"k": "v"}}, nil
}
func (c *cancelAuthProvider) PollQRLogin(context.Context, map[string]string) (*QRPollResult, error) {
	return nil, c.err
}
func (c *cancelAuthProvider) SendSMSCode(context.Context, string, map[string]string) (*SMSSendResult, error) {
	return nil, ErrNotSupported
}
func (c *cancelAuthProvider) VerifySMSLogin(context.Context, string, string, map[string]string) (*LoginResult, error) {
	return nil, ErrNotSupported
}

func TestWaveCRapidParseAndAuthCancel(t *testing.T) {
	// 1. 123:// keeps '?' inside filename and only strips trailing ?flag after hash
	entries, err := ParseRapidManifest("123://Why?.mkv|1024|0123456789abcdef0123456789abcdef?s3=1")
	if err != nil || len(entries) != 1 || entries[0].Name != "Why?.mkv" || entries[0].MD5 != "0123456789abcdef0123456789abcdef" {
		t.Fatalf("expected filename '?' preserved, got %+v err=%v", entries, err)
	}

	// 2. 40-char GCID must NOT populate SHA1 field
	gcid := "0123456789abcdef0123456789abcdef01234567"
	entries2, err := ParseRapidManifest(gcid + "#2048#movie.mkv")
	if err != nil || len(entries2) != 1 || entries2[0].GCID != "0123456789ABCDEF0123456789ABCDEF01234567" || entries2[0].SHA1 != "" {
		t.Fatalf("expected GCID set and SHA1 empty, got %+v err=%v", entries2, err)
	}

	// 3. AuthSessionManager.PollContext does not count context.Canceled as failure
	RegisterAuthProvider("mock_wave_c", &cancelAuthProvider{err: context.Canceled})
	mgr := NewAuthSessionManager()
	sess, err := mgr.StartContext(context.Background(), "mock_wave_c", "mock", nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		got, ok := mgr.PollContext(context.Background(), sess.ID)
		if !ok || got.Status == "failed" {
			t.Fatalf("context.Canceled must not fail QR session, iteration=%d got=%+v", i, got)
		}
	}
}

// --- merged from wave_g_shared_test.go ---

func TestWaveGSharedDriverCacheAndBounds(t *testing.T) {
	InvalidateSharedDriver("")
	defer InvalidateSharedDriver("")

	db, err := store.Open(filepath.Join(t.TempDir(), "shared_drv.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	st := store.Storage{
		ID:         "st_local_g",
		Name:       "原始名称",
		DriverType: "local",
		Enabled:    true,
		Config:     store.StorageConfig{RootPath: t.TempDir()},
	}
	if _, err := db.SaveStorage(st); err != nil {
		t.Fatal(err)
	}

	// 1. Same db + storageID + stable config returns same cached instance.
	d1, err := OpenDriverWithDB(db, st)
	if err != nil {
		t.Fatal(err)
	}
	d2, err := OpenDriverWithDB(db, st)
	if err != nil {
		t.Fatal(err)
	}
	if d1 != d2 {
		t.Fatal("expected OpenDriverWithDB to reuse cached driver instance")
	}

	// 2. Refreshing volatile extra keys (token_expires_at / refresh_token) keeps the same instance.
	stVol := st
	stVol.Config.Extra = map[string]any{"refresh_token": "rt2", "token_expires_at": "2099-01-01T00:00:00Z"}
	d3, err := OpenDriverWithDB(db, stVol)
	if err != nil {
		t.Fatal(err)
	}
	if d1 != d3 {
		t.Fatal("expected volatile token metadata change to reuse cached driver")
	}

	// 3. Explicit InvalidateSharedDriver forces rebuild.
	InvalidateSharedDriver(st.ID)
	d4, err := OpenDriverWithDB(db, st)
	if err != nil {
		t.Fatal(err)
	}
	if d1 == d4 {
		t.Fatal("expected InvalidateSharedDriver to force new driver instance")
	}

	// 4. Bounded cache never exceeds maxSharedDrivers.
	root := t.TempDir()
	for i := 0; i < maxSharedDrivers+20; i++ {
		s := store.Storage{
			ID:         fmt.Sprintf("st_bound_%d", i),
			Name:       fmt.Sprintf("S%d", i),
			DriverType: "local",
			Enabled:    true,
			Config:     store.StorageConfig{RootPath: root},
		}
		if _, err := OpenDriverWithDB(db, s); err != nil {
			t.Fatal(err)
		}
	}
	sharedDriverMu.Lock()
	n := len(sharedDrivers)
	sharedDriverMu.Unlock()
	if n > maxSharedDrivers {
		t.Fatalf("sharedDrivers exceeded maxSharedDrivers: got %d > %d", n, maxSharedDrivers)
	}
}

// --- merged from wave_m2a_local_test.go ---

func TestWaveM2A_LocalDriverWriteStreamPermAndSync(t *testing.T) {
	dir := t.TempDir()
	marker := ".cirro_mount_ok"
	if err := os.WriteFile(filepath.Join(dir, marker), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	drv := NewLocalDriver(dir, true, marker)

	// 1. Create new file -> no leftover .tmp, perm 0644 on Unix
	ent, err := drv.WriteStream(context.Background(), "/movies/demo.strm", 12, bytes.NewBufferString("http://a/b\n"), true)
	if err != nil {
		t.Fatalf("WriteStream create failed: %v", err)
	}
	if ent.Name != "demo.strm" {
		t.Fatalf("unexpected entry name: %+v", ent)
	}
	movieDir := filepath.Join(dir, "movies")
	entries, err := os.ReadDir(movieDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, de := range entries {
		if strings.HasSuffix(de.Name(), ".tmp") {
			t.Fatalf("leftover temp file found: %s", de.Name())
		}
	}
	fullPath := filepath.Join(movieDir, "demo.strm")
	if runtime.GOOS != "windows" {
		info, err := os.Stat(fullPath)
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o644 {
			t.Fatalf("expected new file perm 0644, got %o", perm)
		}
		// Overwrite should preserve existing custom perm
		if err := os.Chmod(fullPath, 0o640); err != nil {
			t.Fatal(err)
		}
		if _, err := drv.WriteStream(context.Background(), "/movies/demo.strm", 12, bytes.NewBufferString("http://c/d\n"), true); err != nil {
			t.Fatalf("WriteStream overwrite failed: %v", err)
		}
		info2, err := os.Stat(fullPath)
		if err != nil {
			t.Fatal(err)
		}
		if perm := info2.Mode().Perm(); perm != 0o640 {
			t.Fatalf("expected overwritten file to preserve perm 0640, got %o", perm)
		}
	}

	// 2. Refuse writing to root directory or mount marker
	if _, err := drv.WriteStream(context.Background(), "/", 4, bytes.NewBufferString("nope"), true); err == nil {
		t.Fatal("expected error when writing to storage root")
	}
	if _, err := drv.WriteStream(context.Background(), "/"+marker, 4, bytes.NewBufferString("nope"), true); err == nil {
		t.Fatal("expected error when overwriting mount marker")
	}
}

// --- merged from wave_m3_driver_gen_test.go ---

func TestWaveM3_SharedDriverGenerationAndHookNoPCCollision(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// 1. Register a slow mock factory to verify InvalidateSharedDriver prevents stale write-back.
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var builds atomic.Int32
	RegisterDriverFactory("mock_m3_gen", 999, DriverDescriptor{ID: "mock_m3_gen"}, func(cfg DriverConfig) (Driver, error) {
		n := builds.Add(1)
		if n == 1 {
			select {
			case entered <- struct{}{}:
			default:
			}
			<-release
		}
		return &LocalDriver{root: cfg.RootPath}, nil
	}, nil)
	t.Cleanup(func() {
		regMu.Lock()
		delete(regByID, "mock_m3_gen")
		regMu.Unlock()
	})
	st := store.Storage{ID: "st_m3_gen", Name: "M3", DriverType: "mock_m3_gen", Enabled: true, Config: store.StorageConfig{RootPath: t.TempDir()}}

	var staleDrv Driver
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		staleDrv, _ = OpenDriverWithDB(db, st)
	}()
	<-entered
	// Bump generation while first open is in flight.
	InvalidateSharedDriver(st.ID)
	close(release)
	wg.Wait()
	if staleDrv == nil {
		t.Fatal("expected first call to return driver")
	}

	// Next call must NOT get the stale driver written back into cache.
	freshDrv, err := OpenDriverWithDB(db, st)
	if err != nil {
		t.Fatal(err)
	}
	if freshDrv == staleDrv {
		t.Fatal("stale in-flight driver polluted shared cache after invalidation")
	}

	// 2. Two distinct closures sharing the same PC must BOTH fire (no PC dedup collision).
	var c1, c2 atomic.Int32
	makeHook := func(counter *atomic.Int32) func(string) {
		return func(string) { counter.Add(1) }
	}
	h := &sharedAfterHooks{}
	h.add(makeHook(&c1), makeHook(&c2))
	h.fire(st.ID)
	if c1.Load() != 1 || c2.Load() != 1 {
		t.Fatalf("expected both distinct closures to fire, got c1=%d c2=%d", c1.Load(), c2.Load())
	}

	// 3. DB persist hook fires cleanly and is cleared on DB close.
	var dbHookHits atomic.Int32
	RegisterDBPersistHook(db, "test_hook", func(string) { dbHookHits.Add(1) })
	fireDBPersistHooks(db, st.ID)
	if dbHookHits.Load() != 1 {
		t.Fatalf("expected db persist hook hit=1, got %d", dbHookHits.Load())
	}
	InvalidateSharedDriversForDB(db)
	fireDBPersistHooks(db, st.ID)
	if dbHookHits.Load() != 1 {
		t.Fatalf("expected db persist hook cleared after InvalidateSharedDriversForDB, got %d", dbHookHits.Load())
	}

	// 4. Fingerprint excludes volatile web_auth_token refreshes but distinguishes empty vs non-empty.
	stNoWeb := store.Storage{ID: "s_fp", DriverType: "pan123", Config: store.StorageConfig{Extra: map[string]any{}}}
	stWeb1 := store.Storage{ID: "s_fp", DriverType: "pan123", Config: store.StorageConfig{Extra: map[string]any{"web_auth_token": "tok_v1"}}}
	stWeb2 := store.Storage{ID: "s_fp", DriverType: "pan123", Config: store.StorageConfig{Extra: map[string]any{"web_auth_token": "tok_v2"}}}
	if stableConfigFingerprint(stNoWeb) == stableConfigFingerprint(stWeb1) {
		t.Fatal("fingerprint must distinguish missing vs present web_auth_token")
	}
	if stableConfigFingerprint(stWeb1) != stableConfigFingerprint(stWeb2) {
		t.Fatal("fingerprint must ignore web_auth_token refresh value change")
	}
	_ = time.Second
}

// --- merged from wave_n3_local_rapid_test.go ---

func TestParseRapidManifestNormalizesBasename(t *testing.T) {
	raw := "0123456789abcdef0123456789abcdef#2048#Movies/Show/EP01.mkv"
	ents, err := ParseRapidManifest(raw)
	if err != nil || len(ents) != 1 {
		t.Fatalf("ParseRapidManifest failed: %+v err=%v", ents, err)
	}
	if ents[0].Name != "EP01.mkv" {
		t.Fatalf("expected pure filename Name='EP01.mkv', got %q", ents[0].Name)
	}
	if ents[0].Path != "Movies/Show/EP01.mkv" {
		t.Fatalf("expected relative Path preserved, got %q", ents[0].Path)
	}
}

func TestLocalDriverMountMarkerCaseDirRejectAndRFC8089(t *testing.T) {
	root := t.TempDir()
	marker := filepath.Join(root, ".mounted")
	subDir := filepath.Join(root, "SubDir")
	specialFile := filepath.Join(root, "Movie #1 %50.mkv")
	_ = os.WriteFile(marker, []byte("ok"), 0o644)
	_ = os.MkdirAll(subDir, 0o755)
	_ = os.WriteFile(specialFile, []byte("video"), 0o644)

	drv := &LocalDriver{root: root, mountGuard: true, mountFile: ".mounted"}
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		if _, err := drv.WriteStream(context.Background(), "/.MOUNTED", 2, bytes.NewReader([]byte("no")), true); err == nil {
			t.Fatal("expected case-variant mount marker overwrite blocked")
		}
	}
	if _, _, err := drv.OpenRead(context.Background(), "/SubDir"); err == nil {
		t.Fatal("expected OpenRead on directory rejected")
	}
	if _, err := drv.WriteStream(context.Background(), "/SubDir", 3, bytes.NewReader([]byte("abc")), false); err == nil {
		t.Fatal("expected WriteStream on directory rejected")
	}
	u, _, err := drv.ResolveDirectURL(context.Background(), "/Movie #1 %50.mkv", "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(u, "file:///") || strings.Contains(u, "#") || strings.Contains(u, "?") {
		t.Fatalf("expected RFC 8089 encoded file:/// URL, got %q", u)
	}
}

// --- merged from wave_o1_test.go ---

func TestWaveO1ParseLocalFileURLRejectsRemoteAndSpecial(t *testing.T) {
	reject := []string{
		"file://attacker.example/share/a.mp4",
		"file://user@localhost/tmp/a.mp4",
		"file:///tmp/a.mp4?x=1",
		"file:///tmp/a.mp4#frag",
		"file:///tmp/a%00.mp4",
		"file://1:/etc/passwd",
	}
	for _, raw := range reject {
		if p, ok := ParseLocalFileURL(raw); ok {
			t.Errorf("expected %q to be rejected, got %q", raw, p)
		}
	}
	if _, ok := ParseLocalFileURL("file://localhost/tmp/a.mp4"); !ok {
		t.Error("expected file://localhost/tmp/a.mp4 to be accepted")
	}
}

// --- merged from wave_o2_test.go ---

func TestWaveO2ParseRapidFileManifestSchemeQueryStrip(t *testing.T) {
	manifest := "" +
		"pan123://Movie.A.mkv|1024|5d41402abc4b2a76b9719d911017c592?s3_key_flag=1\n" +
		"123fastlink://Movie.B.mkv|2048|7d793037a0760186574b0282f2f435e7?s3_key_flag=2\n"
	entries, err := ParseRapidManifest(manifest)
	if err != nil {
		t.Fatalf("ParseRapidManifest error: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected 2 entries, got %d: %+v", len(entries), entries)
	}
	if entries[0].Name != "Movie.A.mkv" || entries[0].MD5 != "5d41402abc4b2a76b9719d911017c592" {
		t.Fatalf("unexpected entry 0: %+v", entries[0])
	}
	if entries[1].Name != "Movie.B.mkv" || entries[1].MD5 != "7d793037a0760186574b0282f2f435e7" {
		t.Fatalf("unexpected entry 1: %+v", entries[1])
	}
}

// --- merged from wave_p1_local_url_test.go ---

func TestWaveP1ParseLocalFileURLBlocksDoubleSlashUNC(t *testing.T) {
	bad := []string{
		"file:////server/share/a.mkv",
		"file://localhost//server/share/a.mkv",
		"file:///\\server\\share\\a.mkv",
	}
	for _, u := range bad {
		if got, ok := ParseLocalFileURL(u); ok {
			t.Fatalf("expected ParseLocalFileURL to reject %q, got %q", u, got)
		}
	}
}
