package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestRound12BCollectPipelineStrmOutputsSafety(t *testing.T) {
	// file_sync -> strm_gen without explicit output.storageId must NOT inherit file_sync output
	p1 := store.Pipeline{
		SrcStorage: "st_src",
		SrcPath:    "/src",
		DstStorage: "st_strm",
		DstPath:    "/strm",
		Workflow: &store.WorkflowSpec{
			Version: 2,
			Nodes: []store.WorkflowNode{
				{ID: "n1", Type: "file_sync", Enabled: true, Output: &store.WorkflowEndpoint{Mode: "explicit", StorageID: "st_mid", Path: "/mid_videos"}},
				{ID: "n2", Type: "strm_gen", Enabled: true, Input: &store.WorkflowEndpoint{Mode: "prev"}},
			},
		},
	}
	outs1 := CollectPipelineStrmOutputs(p1)
	if len(outs1) != 1 || outs1[0].StorageID != "st_strm" || outs1[0].Path != "/strm" {
		t.Fatalf("expected strm_gen output to be st_strm:/strm (not /mid_videos), got %+v", outs1)
	}

	// Pure file_sync workflow must return empty slice so clearPipelineOutput never wipes video dirs
	p2 := store.Pipeline{
		SrcStorage: "st_src",
		SrcPath:    "/src",
		DstStorage: "st_vid",
		DstPath:    "/videos",
		Workflow: &store.WorkflowSpec{
			Version: 2,
			Nodes: []store.WorkflowNode{
				{ID: "n1", Type: "file_sync", Enabled: true, Output: &store.WorkflowEndpoint{Mode: "explicit", StorageID: "st_vid", Path: "/videos"}},
			},
		},
	}
	if outs2 := CollectPipelineStrmOutputs(p2); len(outs2) != 0 {
		t.Fatalf("expected empty STRM outputs for pure file_sync workflow, got %+v", outs2)
	}

	// Multiple strm_gen nodes writing to the same dir must preserve both NodeID/SrcStorageID entries
	p3 := store.Pipeline{
		DstStorage: "st_strm",
		DstPath:    "/strm",
		Workflow: &store.WorkflowSpec{
			Version: 2,
			Nodes: []store.WorkflowNode{
				{ID: "s1", Type: "strm_gen", Enabled: true, Input: &store.WorkflowEndpoint{Mode: "explicit", StorageID: "st_123", Path: "/m1"}, Output: &store.WorkflowEndpoint{Mode: "explicit", StorageID: "st_strm", Path: "/strm"}},
				{ID: "s2", Type: "strm_gen", Enabled: true, Input: &store.WorkflowEndpoint{Mode: "explicit", StorageID: "st_gy", Path: "/m2"}, Output: &store.WorkflowEndpoint{Mode: "explicit", StorageID: "st_strm", Path: "/strm"}},
			},
		},
	}
	if outs3 := CollectPipelineStrmOutputs(p3); len(outs3) != 2 {
		t.Fatalf("expected 2 targets preserved for same-dir multi-strm_gen nodes, got %+v", outs3)
	}
}

func TestRound12BNumericMovieTitlesAndCloudTagTruncation(t *testing.T) {
	namePl := ResolvedPlugin{
		ID:      "ext_rename",
		Enabled: true,
		Config:  map[string]any{"pattern": "{short}{(,cloud,)}.strm", "cloudLabel": "guangya"},
	}
	isoPl := ResolvedPlugin{ID: "ext_iso", Enabled: false}

	got1917 := BuildStrmFilenameWithContext("1917.2019.2160p.mkv", StrmNameContext{RelPath: "电影/1917.2019.2160p.mkv"}, namePl, isoPl)
	if !strings.Contains(got1917, "1917") || strings.Contains(got1917, "电影") {
		t.Fatalf("expected 1917 preserved and not replaced with 电影, got %q", got1917)
	}
	got300 := BuildStrmFilenameWithContext("300.2006.1080p.mkv", StrmNameContext{RelPath: "电影/300.2006.1080p.mkv"}, namePl, isoPl)
	if !strings.Contains(got300, "300") || strings.Contains(got300, "电影") {
		t.Fatalf("expected 300 preserved and not replaced with 电影, got %q", got300)
	}

	ctx := AnalyzeMediaPath("电影/1917.2019.1080p.mkv")
	if ctx.Title != "1917" {
		t.Fatalf("expected AnalyzeMediaPath title=1917, got %q", ctx.Title)
	}

	longName := strings.Repeat("A", 240) + "(my_custom_pan).strm"
	san := SanitizeFilenameText(longName, "_", true, true)
	if len(san) > 230 {
		t.Fatalf("expected sanitized length <= 230, got %d (%q)", len(san), san)
	}
	if !strings.HasSuffix(san, "(my_custom_pan).strm") {
		t.Fatalf("expected dynamic cloud tag preserved after truncation, got %q", san)
	}
	// Trailing dots before extension must be trimmed after truncation
	dotName := "CON." + strings.Repeat(".", 225) + ".strm"
	if got := SanitizeFilenameText(dotName, "_", true, true); len(got) > 230 || strings.Contains(got, "..strm") {
		t.Fatalf("unexpected trailing dot/length output: %q", got)
	}
}

func TestRound12BDelayedCleanupLockedToSrcPath(t *testing.T) {
	root := t.TempDir()
	inDir := filepath.Join(root, "incoming")
	libDir := filepath.Join(root, "library")
	_ = os.MkdirAll(inDir, 0o755)
	_ = os.MkdirAll(libDir, 0o755)
	outsideFile := filepath.Join(libDir, "precious.mkv")
	_ = os.WriteFile(outsideFile, []byte("keep"), 0o644)

	db, err := store.Open(filepath.Join(t.TempDir(), "r12b_clean.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	st, err := db.SaveStorage(store.Storage{Name: "L", DriverType: "local", Config: store.StorageConfig{RootPath: root}, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	pl, err := db.SavePipeline(store.Pipeline{
		Name:       "P",
		Enabled:    true,
		SrcStorage: st.ID,
		SrcPath:    "/incoming",
		DstStorage: st.ID,
		DstPath:    "/strm",
		Steps:      []string{"strm"},
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = db.EnqueueDeletionItem(pl.ID, pl.Name, outsideFile, outsideFile, "test", 4, 0)
	q, err := db.ListCleanupQueue()
	if err != nil || len(q) != 1 {
		t.Fatalf("expected 1 cleanup item, got %d err=%v", len(q), err)
	}
	deleted, blocked := VerifyAndDeleteCleanup(db, []int64{q[0].ID})
	if deleted != 0 || blocked != 1 {
		t.Fatalf("expected outside SrcPath deletion blocked, got deleted=%d blocked=%d", deleted, blocked)
	}
	if _, err := os.Stat(outsideFile); err != nil {
		t.Fatalf("outside file must remain intact: %v", err)
	}
}
