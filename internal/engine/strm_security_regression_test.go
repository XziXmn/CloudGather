package engine

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf8"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

// --- merged from wave_h_rename_test.go ---

func TestWaveHComputeRenamePreviewSkipConflicts(t *testing.T) {
	files := []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		Path string `json:"path"`
	}{
		{ID: "f1", Name: "Show.S01E01.a.mkv", Path: "/Show.S01E01.a.mkv"},
		{ID: "f2", Name: "Show.S01E01.b.mkv", Path: "/Show.S01E01.b.mkv"},
	}

	// 1. Without SkipIDs, both rows collide on the same target name.
	rows1 := ComputeRenamePreview(RenameRequest{
		Mode:        "meta",
		PickedTitle: "测试剧",
		Files:       files,
	})
	if len(rows1) != 2 || !rows1[0].Conflict || !rows1[1].Conflict {
		t.Fatalf("expected both rows to conflict without skipIds, got %+v", rows1)
	}

	// 2. Skipping f2 releases conflict on f1 because f2 stays at its original filename.
	rows2 := ComputeRenamePreview(RenameRequest{
		Mode:        "meta",
		PickedTitle: "测试剧",
		SkipIDs:     []string{"f2"},
		Files:       files,
	})
	if rows2[0].Conflict || rows2[1].Conflict {
		t.Fatalf("expected skipping f2 to resolve collision, got %+v", rows2)
	}

	// 3. Active row colliding with a skipped row's original name must still report conflict.
	rows3 := ComputeRenamePreview(RenameRequest{
		Mode:     "template",
		Template: "Show.S01E01.b",
		SkipIDs:  []string{"f2"},
		Files:    files,
	})
	if !rows3[0].Conflict || rows3[1].Conflict {
		t.Fatalf("expected active f1 colliding with skipped f2's original name to conflict, got %+v", rows3)
	}
}

// --- Wave 60 regression tests ---

func TestWave60MediaServerBlocksMetadataAndRedirects(t *testing.T) {
	if _, err := TestMediaServer(context.Background(), store.MediaServer{Type: "emby", Host: "http://169.254.169.254/"}); err == nil {
		t.Fatal("expected TestMediaServer to reject metadata host")
	}
	var thirdPartyToken atomic.Value
	third := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		thirdPartyToken.Store(r.Header.Get("X-Emby-Token") + r.Header.Get("X-Plex-Token"))
		w.WriteHeader(http.StatusOK)
	}))
	defer third.Close()
	var gotPlexHdr atomic.Value
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPlexHdr.Store(r.Header.Get("X-Plex-Token"))
		http.Redirect(w, r, third.URL+"/steal", http.StatusFound)
	}))
	defer primary.Close()
	_, _ = TestMediaServer(context.Background(), store.MediaServer{Type: "emby", Host: primary.URL, APIKey: "secret-emby-tok"})
	if v, _ := gotPlexHdr.Load().(string); v != "" {
		t.Fatalf("emby request must not send X-Plex-Token, got %q", v)
	}
	if v, _ := thirdPartyToken.Load().(string); v != "" {
		t.Fatalf("redirect target leaked auth header: %q", v)
	}
}

// --- Wave 61 regression tests ---

func TestWave61TryAtomicLocalLinkDanglingSymlinkNoOverwrite(t *testing.T) {
	srcDir := t.TempDir()
	dstDir := t.TempDir()
	srcFile := filepath.Join(srcDir, "movie.mkv")
	if err := os.WriteFile(srcFile, []byte("video-data"), 0o644); err != nil {
		t.Fatalf("write srcFile: %v", err)
	}
	missingTarget := filepath.Join(dstDir, "does-not-exist.mkv")
	dstLink := filepath.Join(dstDir, "movie.mkv")
	if err := os.Symlink(missingTarget, dstLink); err != nil {
		t.Skipf("symlink not permitted in current environment: %v", err)
	}

	dstSt := store.Storage{
		ID:         "local-dst",
		DriverType: "local",
		Config:     store.StorageConfig{RootPath: dstDir},
	}
	dstDrv, err := storage.OpenDriverWithDB(nil, dstSt)
	if err != nil {
		t.Fatalf("OpenDriverWithDB: %v", err)
	}

	// Dangling symlink must be rejected fail-closed by SafeJoin and preserved untouched.
	done, skipped, bErr, warnMsg := tryAtomicLocalLink(context.Background(), dstSt, dstDrv, srcFile, "/movie.mkv", "symlink", false)
	if done || skipped || bErr == nil || warnMsg != "" {
		t.Fatalf("expected SafeJoin block for dangling symlink (false, false, err, \"\"), got (%v, %v, %v, %q)", done, skipped, bErr, warnMsg)
	}
	fi, lerr := os.Lstat(dstLink)
	if lerr != nil {
		t.Fatalf("expected dangling symlink to remain: %v", lerr)
	}
	if fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("expected dstLink to remain a symlink, got mode %v", fi.Mode())
	}
	gotTarget, _ := os.Readlink(dstLink)
	if gotTarget != missingTarget {
		t.Fatalf("expected symlink target %q, got %q", missingTarget, gotTarget)
	}

	// Even with allowOverwrite=true, dangling symlink stays blocked by SafeJoin.
	done, skipped, bErr, warnMsg = tryAtomicLocalLink(context.Background(), dstSt, dstDrv, srcFile, "/movie.mkv", "symlink", true)
	if done || skipped || bErr == nil || warnMsg != "" {
		t.Fatalf("expected SafeJoin block with allowOverwrite=true, got (%v, %v, %v, %q)", done, skipped, bErr, warnMsg)
	}

	// Regular existing file: allowOverwrite=false skips via os.Lstat; allowOverwrite=true atomically replaces.
	regDst := filepath.Join(dstDir, "existing.mkv")
	if err := os.WriteFile(regDst, []byte("old-data"), 0o644); err != nil {
		t.Fatalf("write regDst: %v", err)
	}
	done, skipped, bErr, warnMsg = tryAtomicLocalLink(context.Background(), dstSt, dstDrv, srcFile, "/existing.mkv", "symlink", false)
	if !done || !skipped || bErr != nil || warnMsg != "" {
		t.Fatalf("expected skip for existing file (true, true, nil, \"\"), got (%v, %v, %v, %q)", done, skipped, bErr, warnMsg)
	}
	done, skipped, bErr, warnMsg = tryAtomicLocalLink(context.Background(), dstSt, dstDrv, srcFile, "/existing.mkv", "symlink", true)
	if !done || skipped || bErr != nil || warnMsg != "" {
		t.Fatalf("expected overwrite (true, false, nil, \"\"), got (%v, %v, %v, %q)", done, skipped, bErr, warnMsg)
	}
	gotTarget, err = os.Readlink(regDst)
	if err != nil || gotTarget != srcFile {
		t.Fatalf("expected overwritten symlink target %q, got %q (err=%v)", srcFile, gotTarget, err)
	}
}

func TestWave61WorkflowV2OutputPrevModeAndNilFallback(t *testing.T) {
	prevOut := &store.WorkflowEndpoint{Mode: "explicit", StorageID: "st-prev", Path: "/prev/dir"}

	// Explicit mode="prev" inherits prevOut.
	epPrev := &store.WorkflowEndpoint{Mode: "prev"}
	var outPrev *store.WorkflowEndpoint
	if epPrev != nil && epPrev.Mode == "prev" {
		outPrev = prevOut
	}
	id, p, fromPrev := resolveNodeEndpoint(epPrev, outPrev, "st-fallback", "/fallback")
	if id != "st-prev" || p != "/prev/dir" || !fromPrev {
		t.Fatalf("mode=prev expected (st-prev, /prev/dir, true), got (%q, %q, %v)", id, p, fromPrev)
	}

	// nil output must NOT inherit prevOut; it must fall back to default dst.
	var epNil *store.WorkflowEndpoint
	outPrev = nil
	if epNil != nil && epNil.Mode == "prev" {
		outPrev = prevOut
	}
	id, p, fromPrev = resolveNodeEndpoint(epNil, outPrev, "st-fallback", "/fallback")
	if id != "st-fallback" || p != "/fallback" || fromPrev {
		t.Fatalf("nil output expected (st-fallback, /fallback, false), got (%q, %q, %v)", id, p, fromPrev)
	}
}

// --- Wave 62 regression tests ---

func TestWave62NotifyFnosRefreshBlocksMetadataHost(t *testing.T) {
	ResetFnosRefreshCache()
	for _, host := range []string{"http://169.254.169.254", "file:///etc/passwd"} {
		err := NotifyFnosRefresh(context.Background(), ResolvedPlugin{
			ID:      "ext_fnos",
			Enabled: true,
			Config:  map[string]any{"host": host, "token": "secret-tok"},
		}, store.MediaServer{}, "/media")
		if err == nil {
			t.Fatalf("expected NotifyFnosRefresh to reject unsafe host %q", host)
		}
	}
}

func TestWave62StrictImageMagicRejectsSpoofedExtension(t *testing.T) {
	if got := detectStrictImageMagic([]byte("<html>not an image</html>")); got != "" {
		t.Fatalf("expected HTML bytes rejected, got %q", got)
	}
	if got := detectStrictImageMagic([]byte("plain text spoofed.jpg")); got != "" {
		t.Fatalf("expected plain text rejected, got %q", got)
	}
	if got := detectStrictImageMagic(nil); got != "" {
		t.Fatalf("expected empty bytes rejected, got %q", got)
	}
	if got := detectStrictImageMagic([]byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00}); got != ".jpg" {
		t.Fatalf("expected .jpg for JPEG magic, got %q", got)
	}
	if got := detectStrictImageMagic([]byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}); got != ".png" {
		t.Fatalf("expected .png for PNG magic, got %q", got)
	}
	if got := detectStrictImageMagic([]byte("RIFF\x00\x00\x00\x00WEBP")); got != ".webp" {
		t.Fatalf("expected .webp for WEBP magic, got %q", got)
	}
}

func TestWave62NFOUTF8YearAndMultiEpisodeCommentGuard(t *testing.T) {
	parsed := ParseNFOExtended([]byte(`<movie><title>测试</title><year>未知年份</year></movie>`))
	if parsed.Year != "" {
		t.Fatalf("expected non-digit year to remain empty, got %q (validUTF8=%v)", parsed.Year, utf8.ValidString(parsed.Year))
	}
	parsedOK := ParseNFOExtended([]byte(`<movie><title>测试</title><year>2025年上映</year></movie>`))
	if parsedOK.Year != "2025" {
		t.Fatalf("expected 2025, got %q", parsedOK.Year)
	}

	commented := []byte(`<episodedetails><!-- <episodedetails>fake</episodedetails> --><title>Old</title></episodedetails>`)
	patched, changed := PatchNFOFields(commented, map[string]string{"title": "New"}, false)
	if !changed || !strings.Contains(string(patched), "<title>New</title>") {
		t.Fatalf("expected comment containing <episodedetails> NOT to block PatchNFOFields, changed=%v out=%s", changed, string(patched))
	}

	multi := []byte(`<episodedetails><title>Ep1</title></episodedetails><episodedetails><title>Ep2</title></episodedetails>`)
	_, changedMulti := PatchNFOFields(multi, map[string]string{"title": "Blocked"}, false)
	if changedMulti {
		t.Fatal("expected real multi-episode NFO to skip structural field patching")
	}
}
