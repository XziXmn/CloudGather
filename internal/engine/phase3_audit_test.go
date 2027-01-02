package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

type p3MockAuditDriver struct {
	storage.Driver
	dirs map[string][]storage.Entry
	errs map[string]error
}

func (d *p3MockAuditDriver) List(_ context.Context, p string) ([]storage.Entry, error) {
	if err, ok := d.errs[p]; ok {
		return nil, err
	}
	return d.dirs[p], nil
}

func TestPhase3AuditLocalIsolationAndIncomplete(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "p3a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Seed a cloud asset row that local root audit MUST NOT wipe (GPT-12).
	if err := db.ReplaceMediaAssetsUnderPrefix("cloud_1:", []store.MediaAsset{
		{ID: "c1", MediaType: "movie", Title: "CloudMovie", Year: 2024, LocalPath: "cloud_1:/Movies/CloudMovie (2024).mkv", State: "OK"},
	}); err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	showDir := filepath.Join(root, "Show (2024)")
	_ = os.MkdirAll(showDir, 0o755)
	_ = os.WriteFile(filepath.Join(showDir, "Show.S01E01.1080p.mkv"), []byte("x"), 0o644)

	if _, _, err := AuditLocalLibraryScoped(context.Background(), db, root, false); err != nil {
		t.Fatalf("local audit failed: %v", err)
	}
	assets, err := db.ListMediaAssets("ALL", "")
	if err != nil {
		t.Fatal(err)
	}
	foundCloud := false
	for _, a := range assets {
		if a.LocalPath == "cloud_1:/Movies/CloudMovie (2024).mkv" {
			foundCloud = true
		}
	}
	if !foundCloud {
		t.Fatalf("GPT-12: local root audit wiped cloud storage media_assets: %+v", assets)
	}
}

func TestPhase3CloudVirtualPathIdempotentAndFlatGrouping(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "p3c.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// GPT-13: Windows filepath.Clean must NOT turn "st_1:/a.mkv" into "./st_1:/a.mkv"
	row := []store.MediaAsset{
		{MediaType: "movie", Title: "Alpha", Year: 2024, LocalPath: "st_1:/Movies/Alpha (2024).mkv", State: "OK"},
	}
	if err := db.ReplaceMediaAssetsUnderPrefix("st_1:", row); err != nil {
		t.Fatal(err)
	}
	if err := db.ReplaceMediaAssetsUnderPrefix("st_1:", row); err != nil {
		t.Fatal(err)
	}
	all, _ := db.ListMediaAssets("ALL", "")
	if len(all) != 1 {
		t.Fatalf("GPT-13: expected 1 asset after repeated ReplaceMediaAssetsUnderPrefix('st_1:'), got %d: %+v", len(all), all)
	}

	// Subdir replacement must also be idempotent and not touch sibling.
	subRow := []store.MediaAsset{
		{MediaType: "movie", Title: "Beta", Year: 2024, LocalPath: "st_1:/TV/Beta (2024).mkv", State: "OK"},
	}
	if err := db.ReplaceMediaAssetsUnderPrefix("st_1:/TV", subRow); err != nil {
		t.Fatal(err)
	}
	if err := db.ReplaceMediaAssetsUnderPrefix("st_1:/TV", subRow); err != nil {
		t.Fatal(err)
	}
	all2, _ := db.ListMediaAssets("ALL", "")
	if len(all2) != 2 {
		t.Fatalf("GPT-13: expected 2 assets (Alpha + single Beta), got %d: %+v", len(all2), all2)
	}
}

func TestPhase3AuditCloudDriverIncompleteAndGrouping(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "p3cd.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	st := store.Storage{ID: "cl_mock", Name: "MockCloud", DriverType: "pan123", Enabled: true}
	// Seed existing good snapshot
	_ = db.ReplaceMediaAssetsUnderPrefix("cl_mock:", []store.MediaAsset{
		{MediaType: "episode", Title: "ShowA", Year: 2024, SeasonNum: 1, EpisodeNum: 1, LocalPath: "cl_mock:/ShowA.S01E01.mkv", State: "OK"},
	})

	// Subdir error must NOT overwrite existing snapshot (GPT-11)
	badDrv := &p3MockAuditDriver{
		dirs: map[string][]storage.Entry{
			"/": {{Name: "BrokenDir", Path: "/BrokenDir", IsDir: true}},
		},
		errs: map[string]error{"/BrokenDir": errors.New("permission denied")},
	}
	res, err := AuditStorageLibraryWithDriver(context.Background(), db, st, "/", false, badDrv)
	if err == nil && !res.ScanIncomplete {
		t.Fatalf("expected scanIncomplete or error when subdir List fails")
	}
	after, _ := db.ListMediaAssets("ALL", "")
	if len(after) != 1 || after[0].LocalPath != "cl_mock:/ShowA.S01E01.mkv" {
		t.Fatalf("GPT-11: incomplete cloud audit overwrote previous snapshot: %+v", after)
	}

	// Flat root with two different shows must NOT mix episode groups (ADD-09)
	flatDrv := &p3MockAuditDriver{
		dirs: map[string][]storage.Entry{
			"/": {
				{Name: "ShowA.2024.S01E01.1080p.mkv", Path: "/ShowA.2024.S01E01.1080p.mkv"},
				{Name: "ShowB.2024.S01E03.1080p.mkv", Path: "/ShowB.2024.S01E03.1080p.mkv"},
			},
		},
	}
	flatRes, ferr := AuditStorageLibraryWithDriver(context.Background(), db, st, "/", false, flatDrv)
	if ferr != nil {
		t.Fatalf("flat audit failed: %v", ferr)
	}
	for _, a := range flatRes.Assets {
		if a.State == "MISSING" && strings.Contains(a.Detail, "E02") {
			t.Fatalf("ADD-09: flat cloud root mixed ShowA and ShowB and emitted bogus MISSING E02: %+v", flatRes.Assets)
		}
	}
}
