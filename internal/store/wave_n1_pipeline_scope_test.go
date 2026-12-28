package store

import (
	"path/filepath"
	"testing"
)

func TestPipelinePrefixNoCollisionOnDeleteAndLookup(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Reject reserved separator in user-defined pipeline ID.
	if _, err := db.SavePipeline(Pipeline{ID: "bad::id", Name: "bad"}); err == nil {
		t.Fatal("expected SavePipeline to reject ID containing '::'")
	}

	pBase, err := db.SavePipeline(Pipeline{
		ID:   "pl",
		Name: "Base",
		Workflow: &WorkflowSpec{
			Version: 2,
			Nodes: []WorkflowNode{
				{ID: "n1", Type: "strm_gen", Enabled: true},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	pSibling, err := db.SavePipeline(Pipeline{ID: "pl_4k", Name: "Sibling4K"})
	if err != nil {
		t.Fatal(err)
	}

	// Write scoped states for pBase (both new :: format and legacy _n1 format) and unrelated pSibling.
	if err := db.UpsertFileStateWithRemote(pBase.ID+"::n1", "/out/A.strm", "f1", "/remote/base-new/A.mkv", 10, 1, "", "STRM_SYNCED"); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertFileStateWithRemote(pBase.ID+"_n1", "/out/Legacy.strm", "f2", "/remote/base-legacy/Legacy.mkv", 10, 1, "", "STRM_SYNCED"); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertFileStateWithRemote(pSibling.ID, "/out/OnlySibling.strm", "f3", "/remote/4k/OnlySibling.mkv", 10, 1, "", "STRM_SYNCED"); err != nil {
		t.Fatal(err)
	}

	// Lookup for pBase must NEVER leak pSibling's remote_path.
	if rp, err := db.GetRemotePathForFileState(pBase.ID, "/out/OnlySibling.strm", "f3"); err != nil || rp != "" {
		t.Fatalf("expected no cross-pipeline lookup leak, got %q err=%v", rp, err)
	}
	// Lookup for pBase still finds both new :: scope and exact legacy workflow node scope.
	if rp, err := db.GetRemotePathForFileState(pBase.ID, "/out/A.strm", ""); err != nil || rp != "/remote/base-new/A.mkv" {
		t.Fatalf("expected new :: scoped lookup hit, got %q err=%v", rp, err)
	}
	if rp, err := db.GetRemotePathForFileState(pBase.ID, "/out/Legacy.strm", ""); err != nil || rp != "/remote/base-legacy/Legacy.mkv" {
		t.Fatalf("expected legacy scoped lookup hit, got %q err=%v", rp, err)
	}

	// Deleting pBase must remove its ::n1 and _n1 states while leaving pSibling intact.
	if err := db.DeletePipeline(pBase.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, ex, _ := db.GetFileStateErr(pBase.ID+"::n1", "/out/A.strm"); ex {
		t.Fatal("expected pBase::n1 deleted")
	}
	if _, _, ex, _ := db.GetFileStateErr(pBase.ID+"_n1", "/out/Legacy.strm"); ex {
		t.Fatal("expected pBase_n1 legacy state deleted")
	}
	if _, _, ex, err := db.GetFileStateErr(pSibling.ID, "/out/OnlySibling.strm"); err != nil || !ex {
		t.Fatalf("expected sibling pipeline pl_4k file_state preserved, exists=%v err=%v", ex, err)
	}
}
