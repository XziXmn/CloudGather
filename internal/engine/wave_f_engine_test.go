package engine

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWaveFPathSafetyAndBDMVCustom(t *testing.T) {
	// relUnderRootStrm never returns traversal fallback
	if got := relUnderRootStrm("/other/escape.mkv", "/movies", "../../escape.mkv"); strings.Contains(got, "..") {
		t.Fatalf("relUnderRootStrm leaked traversal: %q", got)
	}
	if got := relUnderRootStrm("/movies/Avatar/BDMV/STREAM/00001.m2ts", "/movies/", "00001.m2ts"); got != "Avatar/BDMV/STREAM/00001.m2ts" {
		t.Fatalf("unexpected BDMV real rel: %q", got)
	}
	if got := cleanSlashPath("/movies/"); got != "/movies" {
		t.Fatalf("unexpected cleanSlashPath: %q", got)
	}

	// isExactSidecarOfStem blocks .2160p.nfo / .IMAX.srt while allowing .zh-hans.forced.srt
	if isExactSidecarOfStem("Dune.2160p.nfo", "Dune") {
		t.Fatal("should reject Dune.2160p.nfo as sidecar of Dune")
	}
	if isExactSidecarOfStem("Dune.Part2.jpg", "Dune") {
		t.Fatal("should reject Dune.Part2.jpg as sidecar of Dune")
	}
	if isExactSidecarOfStem("Dune.IMAX.srt", "Dune") {
		t.Fatal("should reject Dune.IMAX.srt as sidecar of Dune")
	}
	if !isExactSidecarOfStem("Dune.zh-hans.forced.srt", "Dune") {
		t.Fatal("should allow Dune.zh-hans.forced.srt as sidecar of Dune")
	}
	if !isExactSidecarOfStem("Dune.nfo", "Dune") || !isExactSidecarOfStem("Dune-poster.jpg", "Dune") {
		t.Fatal("should allow exact .nfo and -poster.jpg sidecars")
	}
}

func TestWaveFProtectionSubpathAndCleanupWhitelist(t *testing.T) {
	dir := t.TempDir()
	mgr := NewStrmProtectionManagerForPipeline(dir, "p_wf", 0, 3, 0.3)
	mgr.SetMinFileCount(100)
	var toDel []string
	for i := 0; i < 23; i++ {
		toDel = append(toDel, filepath.Join(dir, "Show", "Season 01", fmt.Sprintf("E%02d.strm", i+1)))
	}
	present := []string{filepath.Join(dir, "Show", "Season 01", "E24.strm")}
	approved, prot, _ := mgr.ProcessScoped(toDel, present, 24, true, "Show/Season 01")
	if len(approved) != 0 || prot != 23 {
		t.Fatalf("expected subpath wipe protected despite MinFileCount=100, got approved=%d prot=%d", len(approved), prot)
	}

	// Verify full-library tiny scan wiping >50% (>=3 files) also enters grace scans
	mgr2 := NewStrmProtectionManagerForPipeline(t.TempDir(), "p_wf2", 0, 3, 0.3)
	mgr2.SetMinFileCount(100)
	approved2, prot2, _ := mgr2.ProcessScoped(toDel[:4], present, 5, true, "")
	if len(approved2) != 0 || prot2 != 4 {
		t.Fatalf("expected >50%% tiny-lib wipe protected, got approved=%d prot=%d", len(approved2), prot2)
	}
}

func TestWaveFFilterMetaAndNFOLockedAndXML(t *testing.T) {
	entries := []storage.Entry{
		{Name: "Show.S01E01.strm", Path: "/Show.S01E01.strm", SizeByte: 120},
		{Name: "Show.S01E01.nfo", Path: "/Show.S01E01.nfo", SizeByte: 800},
		{Name: "tiny.mkv", Path: "/tiny.mkv", SizeByte: 1024},
		{Name: "big.mkv", Path: "/big.mkv", SizeByte: 100 << 20},
	}
	got := filterMetaEntries(entries, store.FilterOptions{
		ExtMode: "include", Exts: []string{"mkv"},
		MinSize: "50", MinUnit: "MB",
	}, ResolvedPlugin{})
	if len(got) != 3 {
		t.Fatalf("expected strm/nfo exempted + big.mkv kept (3 entries), got %d: %+v", len(got), got)
	}

	// NFO locked fields + &amp; compound genre + self-closing <Plot/>
	if !isFieldLocked("Name|Genres", "title") || !isFieldLocked("Name|Genres", "genre") {
		t.Fatal("expected title and genre locked")
	}
	if isFieldLocked("Name|Genres", "plot") {
		t.Fatal("expected plot not locked")
	}
	raw := []byte(`<tvshow><title>Show</title><Plot/><genre>Sci-Fi &amp; Fantasy</genre><genre>Action &amp; Adventure</genre></tvshow>`)
	patched, changed := PatchNFOFields(raw, map[string]string{"plot": "简介"}, true)
	if !changed {
		t.Fatal("expected NFO changed")
	}
	s := string(patched)
	if !strings.Contains(s, "<Plot>简介</Plot>") {
		t.Fatalf("expected symmetric <Plot> closing tag, got: %s", s)
	}
	if !strings.Contains(s, "科幻") || !strings.Contains(s, "动作") {
		t.Fatalf("expected compound &amp; genres localized, got: %s", s)
	}
}

func TestWaveFParsingAndSanitize(t *testing.T) {
	p1 := ParseMediaInfoFull("A.Complete.Unknown.2024.1080p.WEB-DL.mkv")
	if p1.Title != "A Complete Unknown" || p1.Year != "2024" {
		t.Fatalf("unexpected parse for A.Complete.Unknown.2024: %+v", p1)
	}
	p2 := ParseMediaInfoFull("Alien - 1979 (1080p).mkv")
	if p2.Episode != 0 || p2.Year != "1979" {
		t.Fatalf("year misparsed as episode for Alien - 1979: %+v", p2)
	}
	m3 := AnalyzeMediaPath("Episodes/Season 01/Episodes S01E01.mkv")
	if !strings.EqualFold(m3.Title, "Episodes") {
		t.Fatalf("Episodes title wrongly overwritten: %+v", m3)
	}
	m4 := AnalyzeMediaPath("Detective Conan/Season 01/S01E1100.mkv")
	if m4.Episode != 1100 {
		t.Fatalf("expected 4-digit episode 1100, got %+v", m4)
	}
	longSub := strings.Repeat("a", 240) + ".zh-hans.forced.ass"
	san := SanitizeFilenameText(longSub, "_", true, true)
	if len(san) > 230 || !strings.HasSuffix(san, ".zh-hans.forced.ass") {
		t.Fatalf("expected chained subtitle suffix preserved under 230B, got len=%d %q", len(san), san)
	}
	if SanitizeFilenameText("CON.mkv", "_", true, true) == "CON.mkv" {
		t.Fatal("expected Windows reserved device name guarded")
	}
}

func TestWaveFWatchCoverBangumiPlexAndRewrite(t *testing.T) {
	// 1. .cirro_protect_* ignored by watcher
	if !shouldIgnoreWatchEvent(fsnotify.Event{Name: filepath.Join("dir", ".cirro_protect_p1.json"), Op: fsnotify.Write}) {
		t.Fatal("expected .cirro_protect_p1.json ignored by watch")
	}

	// 2. StartWatchPath race test under rapid cancel
	dir := t.TempDir()
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		ctx, cancel := context.WithCancel(context.Background())
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = StartWatchPath(ctx, dir, func() {})
		}()
		_ = os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%d.txt", i)), []byte("x"), 0o644)
		time.Sleep(10 * time.Millisecond)
		cancel()
	}
	wg.Wait()

	// 3. ExtractVideoCoverWithStem rejects HTML 200 OK fake thumbnail & leaves no broken file
	fakeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<html>login</html>")
	}))
	defer fakeSrv.Close()
	cDir := t.TempDir()
	_, created, _ := ExtractVideoCoverWithStem(context.Background(), nil, storage.Entry{Name: "a.mkv", ThumbURL: fakeSrv.URL}, cDir, "a", ResolvedPlugin{
		Enabled: true,
		Config:  map[string]any{"preferCloudThumb": true, "ffmpegFallback": false},
	})
	if created {
		t.Fatal("must not treat HTML 200 as valid cover image")
	}
	if _, err := os.Stat(filepath.Join(cDir, "a.jpg")); err == nil {
		t.Fatal("fake HTML cover must not be written to disk")
	}

	// 4. Plex full-library refresh uses GET
	var gotMethod, gotPath string
	plexSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		w.WriteHeader(http.StatusOK)
	}))
	defer plexSrv.Close()
	if err := TriggerMediaServerRefresh(context.Background(), store.MediaServer{Name: "P", Type: "plex", Host: plexSrv.URL, APIKey: "tok"}, ""); err != nil {
		t.Fatal(err)
	}
	if gotMethod != http.MethodGet || gotPath != "/library/sections/all/refresh" {
		t.Fatalf("expected GET /library/sections/all/refresh, got %s %s", gotMethod, gotPath)
	}

	// 5. FetchBangumiEpisodes returns error on HTTP 429 and does not cache
	db, err := store.Open(filepath.Join(t.TempDir(), "bgm.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	origBGM := bgmAPIBase
	bgmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"error":"rate limited"}`)
	}))
	defer bgmSrv.Close()
	bgmAPIBase = bgmSrv.URL
	defer func() { bgmAPIBase = origBGM }()
	if _, _, err := FetchBangumiEpisodes(context.Background(), db, "", "", 12345); err == nil {
		t.Fatal("expected error on Bangumi HTTP 429")
	}
	if _, ok := db.GetMetadataCache("bgm:eps:12345"); ok {
		t.Fatal("must not cache failed Bangumi episodes response")
	}

	// 6. RewriteStrmContents atomic write
	rDir := t.TempDir()
	sp := filepath.Join(rDir, "a.strm")
	_ = os.WriteFile(sp, []byte("http://old/1.mkv"), 0o644)
	changed, _, err := RewriteStrmContents(rDir, "http://old", "http://new")
	if err != nil || changed != 1 {
		t.Fatalf("unexpected rewrite result: changed=%d err=%v", changed, err)
	}
	if got, _ := os.ReadFile(sp); !bytes.Equal(got, []byte("http://new/1.mkv")) {
		t.Fatalf("unexpected rewritten strm: %q", got)
	}
}
