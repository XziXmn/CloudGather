package api

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/bus"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestRound12BApiMcpHardening(t *testing.T) {
	if isValidPublicHost(":8086") {
		t.Fatal("expected :8086 rejected by isValidPublicHost")
	}
	if !isValidPublicHost("nas.local:3603") {
		t.Fatal("expected nas.local:3603 accepted by isValidPublicHost")
	}

	db, err := store.Open(filepath.Join(t.TempDir(), "r12b_api.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	srv := NewServer(db, t.TempDir(), nil)
	if srv == nil {
		t.Fatal("nil server")
	}

	// Global invalidation bumps global epoch even for storages never read before
	srv.fsListMu.RLock()
	g0 := srv.fsListGlobalEpoch
	srv.fsListMu.RUnlock()
	srv.invalidateFSListCache("")
	srv.fsListMu.RLock()
	g1 := srv.fsListGlobalEpoch
	srv.fsListMu.RUnlock()
	if g1 != g0+1 {
		t.Fatalf("expected global epoch incremented, got %d -> %d", g0, g1)
	}

	// Non-human calling sub.sources & sub.candidates must get PassCode redacted
	st, _ := db.SaveStorage(store.Storage{Name: "L", DriverType: "local", Config: store.StorageConfig{RootPath: t.TempDir()}, Enabled: true})
	subObj, _ := db.SaveSubscription(store.Subscription{Title: "S", MediaType: "tv", PrimaryStorageID: st.ID, PrimaryDstPath: "/tv"})
	_, _ = db.UpsertSubscriptionSource(store.SubscriptionSource{
		SubscriptionID: subObj.ID,
		SourceType:     "share_123",
		SourceURL:      "https://www.123pan.com/s/abc?token=secret123",
		PassCode:       "8899",
		Status:         "active",
	})
	aiP := bus.Principal{ID: "ai_1", Name: "Claude", Kind: "ai", Perms: []string{bus.PermRead}}
	raw, _ := json.Marshal(map[string]string{"id": subObj.ID})
	res, err := srv.Bus.Call(context.Background(), aiP, "sub.sources", raw)
	if err != nil {
		t.Fatalf("sub.sources failed: %v", err)
	}
	srcs := res.([]store.SubscriptionSource)
	if len(srcs) != 1 || srcs[0].PassCode != "***" {
		t.Fatalf("expected PassCode masked for AI, got %+v", srcs)
	}

	// Non-human calling fs.strm_url for a non-media file must be rejected (and requires PermRun)
	aiRun := bus.Principal{ID: "ai_2", Name: "Claude", Kind: "ai", Perms: []string{bus.PermRun}}
	reqStrm, _ := json.Marshal(map[string]string{"storageId": st.ID, "path": "/secret.db"})
	if _, serr := srv.Bus.Call(context.Background(), aiRun, "fs.strm_url", reqStrm); serr == nil {
		t.Fatal("expected fs.strm_url rejected for non-media file by AI")
	}

	// clearPipelineOutput must reject pure file_sync pipeline
	pl, _ := db.SavePipeline(store.Pipeline{
		Name:       "PureSync",
		Enabled:    true,
		SrcStorage: st.ID,
		SrcPath:    "/src",
		DstStorage: st.ID,
		DstPath:    "/dst",
		Workflow: &store.WorkflowSpec{
			Version: 2,
			Nodes:   []store.WorkflowNode{{ID: "n1", Type: "file_sync", Enabled: true}},
		},
	})
	if _, cerr := srv.clearPipelineOutput(context.Background(), "me", "human", pl.ID); cerr == nil {
		t.Fatal("expected clearPipelineOutput to reject pure file_sync workflow")
	}
}
