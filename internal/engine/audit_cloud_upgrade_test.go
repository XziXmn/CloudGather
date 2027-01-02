package engine

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

type auditCloudMockDriver struct {
	storage.Driver
	dirs map[string][]storage.Entry
	errs map[string]error
}

func (d *auditCloudMockDriver) List(_ context.Context, p string) ([]storage.Entry, error) {
	if err, ok := d.errs[p]; ok {
		return nil, err
	}
	return d.dirs[p], nil
}

func TestAuditCloudUpgradeLocalFeatures(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	root := t.TempDir()
	// 1. 4-digit year season dir (Season 1940)
	if n, ok := ParseSeasonDirName("Season 1940"); !ok || n != 1940 {
		t.Fatalf("expected Season 1940 parsed, got n=%d ok=%v", n, ok)
	}
	// 2. Mixed naming styles in same show dir should NOT trigger false missing episodes
	show1 := filepath.Join(root, "tv", "喜人奇妙夜 (2024)", "Season 01")
	_ = os.MkdirAll(show1, 0o755)
	_ = os.WriteFile(filepath.Join(show1, "喜人奇妙夜.S01E01.2024.mkv"), []byte("1"), 0o644)
	_ = os.WriteFile(filepath.Join(show1, "S01E02.2024.mkv"), []byte("2"), 0o644)
	// E00 special should be episode + OK (never UNMATCHED)
	_ = os.WriteFile(filepath.Join(show1, "喜人奇妙夜.S01E00.mkv"), []byte("0"), 0o644)

	// 3. Duplicate show folders with [tmdbid=] vs {tmdbid-}
	_ = os.MkdirAll(filepath.Join(root, "tv", "兰香如故 (2026) [tmdbid=282326]"), 0o755)
	_ = os.MkdirAll(filepath.Join(root, "tv", "兰香如故 (2026) {tmdbid-282326}"), 0o755)

	// 4. Variety leading sequence numbering (01 - 第1期上 & 02 - 第1期下) must not collide as DUPLICATE
	show2 := filepath.Join(root, "variety", "哈哈哈哈哈 (2020)", "Season 02")
	_ = os.MkdirAll(show2, 0o755)
	_ = os.WriteFile(filepath.Join(show2, "01 - 第1期上：开启.mp4"), []byte("a"), 0o644)
	_ = os.WriteFile(filepath.Join(show2, "02 - 第1期下：续集.mp4"), []byte("b"), 0o644)

	assets, stats, err := AuditLocalLibraryScoped(context.Background(), db, root, false)
	if err != nil {
		t.Fatal(err)
	}
	if stats["missing"] != 0 {
		t.Fatalf("expected 0 missing episodes, got stats=%+v assets=%+v", stats, assets)
	}
	if stats["unmatched"] != 0 {
		t.Fatalf("expected 0 unmatched (E00 & variety seq recognized), got stats=%+v assets=%+v", stats, assets)
	}
	dupDirs := 0
	for _, a := range assets {
		if a.State == "DUPLICATE" && strings.Contains(a.Detail, "同 TMDB 重复目录") {
			dupDirs++
		}
	}
	if dupDirs != 2 {
		t.Fatalf("expected 2 duplicate TMDB folder entries, got %d (assets=%+v)", dupDirs, assets)
	}
}

func TestAuditStorageLibraryScopedCloudAndTMDBTrailingMissing(t *testing.T) {
	// Mock TMDB season endpoint returning 3 aired episodes (while cloud only has E01)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/tv/12345/season/1") {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":            12345,
				"season_number": 1,
				"name":          "Season 1",
				"episodes": []map[string]any{
					{"episode_number": 1, "name": "Ep1", "air_date": "2024-01-01"},
					{"episode_number": 2, "name": "Ep2", "air_date": "2024-01-08"},
					{"episode_number": 3, "name": "Ep3", "air_date": "2024-01-15"},
					{"episode_number": 4, "name": "Ep4", "air_date": "2099-01-01"}, // future episode, must NOT be MISSING
					{"episode_number": 5, "name": "Ep5", "air_date": ""},           // unscheduled episode, must NOT be MISSING
				},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer ts.Close()

	origBase := tmdbAPIBase
	tmdbAPIBase = ts.URL
	defer func() { tmdbAPIBase = origBase }()

	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	sys := store.DefaultSystemSettings()
	sys.TmdbAPIKey = "test-key"
	sys.ProxyURL = ""
	if err := db.SaveSystemSettings(sys); err != nil {
		t.Fatal(err)
	}

	// Real cloud audit entrypoint via AuditStorageLibraryWithDriver (GPT-19)
	stCloud := store.Storage{ID: "cloud_mock", Name: "Mock123", DriverType: "pan123", Enabled: true}
	drv := &auditCloudMockDriver{
		dirs: map[string][]storage.Entry{
			"/":                                     {{Name: "测试剧 (2024) [tmdbid=12345]", Path: "/测试剧 (2024) [tmdbid=12345]", IsDir: true}},
			"/测试剧 (2024) [tmdbid=12345]":            {{Name: "Season 01", Path: "/测试剧 (2024) [tmdbid=12345]/Season 01", IsDir: true}},
			"/测试剧 (2024) [tmdbid=12345]/Season 01":  {{Name: "S01E01.mkv", Path: "/测试剧 (2024) [tmdbid=12345]/Season 01/S01E01.mkv"}},
		},
	}
	// Run twice to verify Windows-compatible idempotency (GPT-13)
	out, err := AuditStorageLibraryWithDriver(context.Background(), db, stCloud, "/", false, drv)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := AuditStorageLibraryWithDriver(context.Background(), db, stCloud, "/", false, drv); err != nil {
		t.Fatal(err)
	}
	if out.Stats["missing"] != 2 {
		t.Fatalf("expected 2 trailing missing episodes (E02, E03; not future E04 or unscheduled E05), got stats=%+v assets=%+v", out.Stats, out.Assets)
	}
	stored, _ := db.ListMediaAssets("ALL", "")
	if len(stored) != len(out.Assets) {
		t.Fatalf("expected idempotent stored asset count %d after repeat cloud audit, got %d", len(out.Assets), len(stored))
	}

	// Partial failure on another dir preserves existing cloud_mock snapshot (GPT-11)
	badDrv := &auditCloudMockDriver{
		dirs: map[string][]storage.Entry{"/": {{Name: "BadSub", Path: "/BadSub", IsDir: true}}},
		errs: map[string]error{"/BadSub": errors.New("timeout")},
	}
	badOut, err := AuditStorageLibraryWithDriver(context.Background(), db, stCloud, "/", false, badDrv)
	if err != nil {
		t.Fatal(err)
	}
	if !badOut.ScanIncomplete || len(badOut.FailedDirs) != 1 {
		t.Fatalf("expected ScanIncomplete=true with 1 failedDir, got %+v", badOut)
	}
	afterBad, _ := db.ListMediaAssets("ALL", "")
	if len(afterBad) != len(out.Assets) {
		t.Fatalf("incomplete cloud audit must preserve snapshot (%d), got %d", len(out.Assets), len(afterBad))
	}

	// Cross-storage isolation with a second cloud storage (GPT-12)
	stCloud2 := store.Storage{ID: "cloud_other", Name: "OtherGY", DriverType: "guangya", Enabled: true}
	drv2 := &auditCloudMockDriver{
		dirs: map[string][]storage.Entry{
			"/": {{Name: "Another.Movie.2025.1080p.mkv", Path: "/Another.Movie.2025.1080p.mkv"}},
		},
	}
	if _, err := AuditStorageLibraryWithDriver(context.Background(), db, stCloud2, "/", false, drv2); err != nil {
		t.Fatal(err)
	}
	combined, _ := db.ListMediaAssets("ALL", "")
	if len(combined) != len(out.Assets)+1 {
		t.Fatalf("expected combined isolated assets=%d, got %d", len(out.Assets)+1, len(combined))
	}
}
