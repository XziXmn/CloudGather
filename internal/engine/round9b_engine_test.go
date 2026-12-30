package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestRound9BHanPrefixNotTruncatedAndFlacExtPreserved(t *testing.T) {
	cases := []struct {
		name      string
		wantTitle string
		wantS     int
		wantEp    int
	}{
		{"进击的巨人EP01.mkv", "进击的巨人", 1, 1},
		{"鬼灭之刃OVA01.mkv", "鬼灭之刃", 0, 1},
		{"龙门镖局E05.mkv", "龙门镖局", 1, 5},
		{"三体第二季 第05集.mkv", "三体", 2, 5},
	}
	for _, tc := range cases {
		info := ParseMediaInfoFull(tc.name)
		if info.Title != tc.wantTitle || info.Season != tc.wantS || info.Episode != tc.wantEp {
			t.Fatalf("%q -> got (title=%q S%02dE%02d), want (title=%q S%02dE%02d)",
				tc.name, info.Title, info.Season, info.Episode, tc.wantTitle, tc.wantS, tc.wantEp)
		}
	}

	// Non-video audio file keeps .flac extension in batch rename
	rows := ComputeRenamePreview(RenameRequest{
		Mode:      "seq",
		SeqPrefix: "Track_",
		SeqStart:  1,
		SeqStep:   1,
		SeqPad:    2,
		Files: []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			Path string `json:"path"`
		}{
			{ID: "1", Name: "song.flac", Path: "/music/song.flac"},
		},
	})
	if len(rows) != 1 || rows[0].NewName != "Track_01.flac" {
		t.Fatalf("expected Track_01.flac, got %+v", rows)
	}
}

func TestRound9BShowRootSidecarSyncAtSlashTargetRoot(t *testing.T) {
	tmp := t.TempDir()
	db, err := store.Open(filepath.Join(tmp, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	srcRoot := filepath.Join(tmp, "src")
	dstRoot := filepath.Join(tmp, "dst")
	showDir := filepath.Join(srcRoot, "DemoShow")
	seasonDir := filepath.Join(showDir, "Season 01")
	if err := os.MkdirAll(seasonDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dstRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(showDir, "tvshow.nfo"), []byte("<tvshow><title>Demo</title></tvshow>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(showDir, "poster.jpg"), []byte("img"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(seasonDir, "DemoShow.S01E01.mkv"), []byte("vid"), 0o644); err != nil {
		t.Fatal(err)
	}

	_, _ = db.SaveStorage(store.Storage{ID: "s_src", Name: "源", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: srcRoot}})
	_, _ = db.SaveStorage(store.Storage{ID: "s_dst", Name: "目标", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: dstRoot}})
	p, err := db.SavePipeline(store.Pipeline{
		Name:       "根输出伴随同步",
		Steps:      []string{"strm"},
		Enabled:    true,
		SrcStorage: "s_src", SrcPath: "/",
		DstStorage: "s_dst", DstPath: "/",
		Strm: store.StrmOptions{Format: "path", Structure: "tree", Overwrite: true, Img: true, Nfo: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	runner := NewRunner(db, nil)
	rec, err := runner.Run(context.Background(), p.ID, "manual", "", false, true)
	if err != nil || rec.Fail != 0 || rec.Status != "ok" {
		t.Fatalf("unexpected run result: %+v err=%v", rec, err)
	}
	if _, err := os.Stat(filepath.Join(dstRoot, "DemoShow", "tvshow.nfo")); err != nil {
		t.Fatalf("expected root tvshow.nfo at /, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(dstRoot, "DemoShow", "poster.jpg")); err != nil {
		t.Fatalf("expected root poster.jpg at /, err=%v", err)
	}
}
