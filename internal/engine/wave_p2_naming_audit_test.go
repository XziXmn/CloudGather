package engine

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWaveP2NamingTemplateAndDisambigGuards(t *testing.T) {
	// 1. SanitizeFilenameText Windows reserved first-segment names, CONIN$/CONOUT$, dot-only, and >255 bytes.
	if got := SanitizeFilenameText("CON.mkv", "_", true, false); got != "CON_.mkv" {
		t.Fatalf("expected CON_.mkv, got %q", got)
	}
	if got := SanitizeFilenameText("AUX.foo.strm", "_", true, false); got != "AUX_.foo.strm" {
		t.Fatalf("expected AUX_.foo.strm, got %q", got)
	}
	if got := SanitizeFilenameText("CONIN$.mp4", "_", true, false); got != "CONIN$_.mp4" {
		t.Fatalf("expected CONIN$_.mp4, got %q", got)
	}
	if got := SanitizeFilenameText("CONOUT$.mp4", "_", true, false); got != "CONOUT$_.mp4" {
		t.Fatalf("expected CONOUT$_.mp4, got %q", got)
	}
	if got := SanitizeFilenameText("..", "_", true, false); got != "unnamed" {
		t.Fatalf("expected unnamed for .., got %q", got)
	}
	// Truncation landing on a reserved name must still be guarded and bounded.
	longName := strings.Repeat("汉", 120) + ".strm"
	if got := SanitizeFilenameText(longName, "_", true, false); len(got) > 255 {
		t.Fatalf("expected <=255 bytes, got %d", len(got))
	}

	// 2. BuildStrmFilenameWithContext enforces baseline safety even with ext_clean disabled.
	if got := BuildStrmFilenameWithContext("CON.mkv", StrmNameContext{}, ResolvedPlugin{}, ResolvedPlugin{}); got != "CON_.strm" {
		t.Fatalf("expected CON_.strm, got %q", got)
	}
	if got := BuildStrmFilenameWithContext("Title....mkv", StrmNameContext{}, ResolvedPlugin{}, ResolvedPlugin{}); got != "Title.strm" {
		t.Fatalf("expected Title.strm, got %q", got)
	}
	if got := BuildStrmFilenameWithContext(strings.Repeat("影", 100)+".mkv", StrmNameContext{}, ResolvedPlugin{}, ResolvedPlugin{}); len(got) > 255 || !strings.HasSuffix(got, ".strm") {
		t.Fatalf("expected bounded .strm <=255 bytes, got len=%d name=%q", len(got), got)
	}

	// 3. disambiguateStrmOutputs keeps <=255 bytes even when ext_clean is off.
	veryLongStem := strings.Repeat("长", 82)
	vids := []storage.Entry{
		{Name: veryLongStem + " 1080p.mkv", Path: "/a/" + veryLongStem + " 1080p.mkv"},
		{Name: veryLongStem + " 2160p.mkv", Path: "/b/" + veryLongStem + " 2160p.mkv"},
	}
	planned, _, _, _ := disambiguateStrmOutputs(
		vids, "/", "flat",
		store.Storage{Name: "123盘", DriverType: "pan123"},
		ResolvedPlugin{ID: "ext_name", Enabled: true, Config: map[string]any{"pattern": "{stem}{(,cloud,)}.strm"}},
		ResolvedPlugin{},
		ResolvedPlugin{ID: "ext_clean", Enabled: false},
		nil,
	)
	for _, pl := range planned {
		if len(pl.outName) > 255 {
			t.Fatalf("expected disambiguated outName <= 255 bytes, got %d (%q)", len(pl.outName), pl.outName)
		}
	}

	// 4. ShortenParsedMediaTitle preserves sequel digits/years in parsed title.
	namePlug := ResolvedPlugin{ID: "ext_name", Enabled: true, Config: map[string]any{"pattern": "{short}.strm", "stripEnglishAlias": true, "maxTitleLen": 40}}
	if got := BuildStrmFilenameWithContext("Wonder Woman 1984 (2020).mkv", StrmNameContext{}, namePlug, ResolvedPlugin{}); !strings.Contains(got, "1984") {
		t.Fatalf("expected 1984 preserved in Wonder Woman 1984, got %q", got)
	}
	if got := BuildStrmFilenameWithContext("Spider-Man - 2 (2004).mkv", StrmNameContext{}, namePlug, ResolvedPlugin{}); !strings.Contains(got, "2") {
		t.Fatalf("expected sequel 2 preserved in Spider-Man - 2, got %q", got)
	}

	// 5. multiContEpRe refuses cross-season merge; strongEpRe ignores E2024/E1080.
	cross := ParseMediaInfoFull("Show.S01E01-S02E02.mkv")
	if cross.Season != 1 || cross.Episode != 1 || cross.EpisodeEnd != 0 {
		t.Fatalf("expected cross-season S01E01-S02E02 NOT merged, got %+v", cross)
	}
	same := ParseMediaInfoFull("Show.S01E01-S01E02.mkv")
	if same.Season != 1 || same.Episode != 1 || same.EpisodeEnd != 2 {
		t.Fatalf("expected same-season S01E01-S01E02 merged, got %+v", same)
	}
	for _, title := range []string{"Formula E2024.mkv", "Project E1080.mkv"} {
		info := ParseMediaInfoFull(title)
		if info.Episode != 0 {
			t.Fatalf("expected %q NOT parsed as episode number, got %+v", title, info)
		}
	}
}

func TestWaveP2AuditFileURLCrossDirAndScopedSubdir(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "wave_p2_audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// 1. resolveLocalStrmTargetPath handles file://C:/... on Windows (and file:///path on Unix).
	realVideo := filepath.Join(dir, "real.mkv")
	if err := os.WriteFile(realVideo, []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	slash := filepath.ToSlash(realVideo)
	var fileURL string
	if runtime.GOOS == "windows" {
		fileURL = "file://" + slash
	} else {
		u := &url.URL{Scheme: "file", Path: slash}
		fileURL = u.String()
	}
	resolved, ok := resolveLocalStrmTargetPath(fileURL)
	if !ok || filepath.Clean(resolved) != filepath.Clean(realVideo) {
		t.Fatalf("resolveLocalStrmTargetPath(%q) = (%q, %v), want (%q, true)", fileURL, resolved, ok, realVideo)
	}

	// 2. Two distinct shows without year in different directories must NOT cross-collide as missing episodes.
	showA := filepath.Join(dir, "ShowA", "同名剧")
	showB := filepath.Join(dir, "ShowB", "同名剧")
	_ = os.MkdirAll(showA, 0o755)
	_ = os.MkdirAll(showB, 0o755)
	_ = os.WriteFile(filepath.Join(showA, "同名剧.S01E01.mkv"), []byte("1"), 0o644)
	_ = os.WriteFile(filepath.Join(showB, "同名剧.S01E05.mkv"), []byte("5"), 0o644)
	_, stats, err := AuditLocalLibraryScoped(context.Background(), db, dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if stats["missing"] != 0 {
		t.Fatalf("expected 0 missing episodes across separate yearless dirs, got %d", stats["missing"])
	}

	// 3. replaceScopedOnly=true collapses BDMV directly under rootDir and inherits rootDir name.
	discDir := filepath.Join(dir, "Dune (2021)")
	_ = os.MkdirAll(filepath.Join(discDir, "BDMV"), 0o755)
	assets, _, err := AuditLocalLibraryScoped(context.Background(), db, discDir, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(assets) != 1 || assets[0].Title != "Dune" || assets[0].Year != 2021 {
		t.Fatalf("expected scoped BDMV collapsed to Dune (2021), got %+v", assets)
	}
}
