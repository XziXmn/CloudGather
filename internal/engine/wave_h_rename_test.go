package engine

import "testing"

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
