package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestRound13BClearPipelineOutputMediaSubdirAndProtections(t *testing.T) {
	dataDir := t.TempDir()
	mediaRoot := filepath.Join(dataDir, "media")
	subDir := filepath.Join(mediaRoot, "strm_out")
	backupsDir := filepath.Join(dataDir, "backups")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(backupsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "demo.strm"), []byte("http://example/play"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(backupsDir, "keep.db"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}

	db, err := store.Open(filepath.Join(dataDir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	srv := NewServer(db, dataDir, nil)
	stMedia, err := db.SaveStorage(store.Storage{
		Name: "LocalMedia", DriverType: "local",
		Config: store.StorageConfig{RootPath: mediaRoot}, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	stData, err := db.SaveStorage(store.Storage{
		Name: "LocalData", DriverType: "local",
		Config: store.StorageConfig{RootPath: dataDir}, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	makeStrmPipe := func(name, stID, dstPath string) store.Pipeline {
		p, perr := db.SavePipeline(store.Pipeline{
			Name: name, Enabled: true, SrcStorage: stMedia.ID, SrcPath: "/src",
			DstStorage: stID, DstPath: dstPath,
			Workflow: &store.WorkflowSpec{
				Version: 2,
				Nodes:   []store.WorkflowNode{{ID: "n1", Type: "strm_gen", Enabled: true}},
			},
		})
		if perr != nil {
			t.Fatal(perr)
		}
		return p
	}

	// 1. Strict subdir under <DataDir>/media must be allowed.
	pOK := makeStrmPipe("AllowSub", stMedia.ID, "/strm_out")
	removed, cerr := srv.clearPipelineOutput(context.Background(), "me", "human", pOK.ID)
	if cerr != nil || removed != 1 {
		t.Fatalf("expected <DataDir>/media/strm_out allowed and removed=1, got removed=%d err=%v", removed, cerr)
	}

	// 2. <DataDir>/media root itself must be rejected.
	pMediaRoot := makeStrmPipe("DenyMediaRoot", stData.ID, "/media")
	if _, err := srv.clearPipelineOutput(context.Background(), "me", "human", pMediaRoot.ID); err == nil {
		t.Fatal("expected <DataDir>/media root rejected")
	}

	// 3. <DataDir>/backups must be rejected.
	pBackups := makeStrmPipe("DenyBackups", stData.ID, "/backups")
	if _, err := srv.clearPipelineOutput(context.Background(), "me", "human", pBackups.ID); err == nil {
		t.Fatal("expected <DataDir>/backups rejected")
	}

	// 4. Symlink escaping out of <DataDir>/media must be rejected (skip cleanly if OS forbids symlinks).
	escapeLink := filepath.Join(mediaRoot, "escape_backups")
	if serr := os.Symlink(backupsDir, escapeLink); serr == nil {
		pEsc := makeStrmPipe("DenySymlinkEscape", stMedia.ID, "/escape_backups")
		if _, err := srv.clearPipelineOutput(context.Background(), "me", "human", pEsc.ID); err == nil {
			t.Fatal("expected symlink escaping out of media dir to be rejected")
		}
	}
	if _, statErr := os.Stat(filepath.Join(backupsDir, "keep.db")); statErr != nil {
		t.Fatalf("backups/keep.db must remain untouched: %v", statErr)
	}
}

func TestRound13BSSEKickAndAuthGuardAndIPv6RateLimit(t *testing.T) {
	// 1. IPv4-mapped IPv6 & IPv6 /64 normalization
	if got := normalizeRateLimitIP("::ffff:192.0.2.10"); got != "192.0.2.10" {
		t.Fatalf("expected IPv4-mapped IPv6 normalized to 192.0.2.10, got %q", got)
	}
	a := normalizeRateLimitIP("2001:db8:abcd:0012::1")
	b := normalizeRateLimitIP("2001:db8:abcd:0012:ffff:ffff:ffff:9999")
	if a != b || !strings.HasSuffix(a, "/64") {
		t.Fatalf("expected same IPv6 /64 prefix, got a=%q b=%q", a, b)
	}

	db, err := store.Open(filepath.Join(t.TempDir(), "r13b_auth.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	srv := NewServer(db, t.TempDir(), nil)

	// 2. Enabling auth without password must return 400.
	body := bytes.NewBufferString(`{"authEnabled":true,"adminPassword":""}`)
	req := httptest.NewRequest(http.MethodPut, "/api/v2/settings", body)
	rec := httptest.NewRecorder()
	srv.handleSettings(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when enabling auth without password, got %d body=%s", rec.Code, rec.Body.String())
	}

	// 3. Logout / clearSessions kicks active SSE connection immediately.
	sid := srv.createSession()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sseReq := httptest.NewRequest(http.MethodGet, "/api/v2/events", nil).WithContext(ctx)
	sseReq.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sid})
	sseRec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.handleSSE(sseRec, sseReq)
	}()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		srv.sseMu.Lock()
		n := len(srv.sseSubs)
		srv.sseMu.Unlock()
		if n == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	logoutReq := httptest.NewRequest(http.MethodPost, "/api/v2/auth/logout", nil)
	logoutReq.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sid})
	logoutRec := httptest.NewRecorder()
	srv.handleAuthLogout(logoutRec, logoutReq)

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("expected SSE handler to exit immediately after logout revoked session")
	}

	// 4. First-time enabling auth kicks existing unauthenticated SSE.
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	sseReq2 := httptest.NewRequest(http.MethodGet, "/api/v2/events", nil).WithContext(ctx2)
	done2 := make(chan struct{})
	go func() {
		defer close(done2)
		srv.handleSSE(httptest.NewRecorder(), sseReq2)
	}()
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		srv.sseMu.Lock()
		n := len(srv.sseSubs)
		srv.sseMu.Unlock()
		if n == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	payload, _ := json.Marshal(map[string]any{"authEnabled": true, "adminPassword": "strong-password-123"})
	rec2 := httptest.NewRecorder()
	srv.handleSettings(rec2, httptest.NewRequest(http.MethodPut, "/api/v2/settings", bytes.NewReader(payload)))
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200 enabling auth with password, got %d body=%s", rec2.Code, rec2.Body.String())
	}
	select {
	case <-done2:
	case <-time.After(2 * time.Second):
		t.Fatal("expected SSE handler to exit immediately when auth is first enabled")
	}
}
