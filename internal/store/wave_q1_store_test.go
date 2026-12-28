package store

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestWaveQ1RuntimeGuardClearStatesAndDeleteRefs(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "wave_q1_store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// 1. SavePipeline protects live running/queued state and preserves LastRun.
	_, err = db.SavePipeline(Pipeline{
		ID:           "p_live",
		Name:         "运行中任务",
		Steps:        []string{"backup"},
		Enabled:      true,
		Status:       "idle",
		ScheduleMode: "manual",
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = db.UpdatePipelineStatus("p_live", "running", "strm", "2026-12-29 07:00", "2026-12-30 07:00")
	saved, err := db.SavePipeline(Pipeline{
		ID:           "p_live",
		Name:         "运行中任务改名",
		Steps:        []string{"backup"},
		Enabled:      false,
		Status:       "paused",
		ActiveStep:   "",
		LastRun:      "",
		ScheduleMode: "manual",
	})
	if err != nil {
		t.Fatal(err)
	}
	if saved.Status != "running" || saved.ActiveStep != "strm" || saved.LastRun != "2026-12-29 07:00" {
		t.Fatalf("expected running state & lastRun preserved, got status=%q step=%q last=%q", saved.Status, saved.ActiveStep, saved.LastRun)
	}

	// 2. FormatRunRecordForDisplay populates Empty, Bytes, Start, Duration.
	r := FormatRunRecordForDisplay(RunRecord{
		Status:     "ok",
		OK:         0,
		Fail:       0,
		BytesTotal: 0,
		Start:      "2026-12-29T07:00:00Z",
	})
	if !r.Empty || r.Bytes == "" || strings.Contains(r.Start, "T") {
		t.Fatalf("unexpected formatted run record: %+v", r)
	}
	rq := FormatRunRecordForDisplay(RunRecord{Status: "queued", BytesTotal: 1024})
	if rq.Duration != "排队中" || rq.Bytes == "" {
		t.Fatalf("unexpected formatted queued run record: %+v", rq)
	}

	// 3. ClearPipelineFileStates clears Workflow v2 sharded p.ID::nodeID rows.
	if err := db.UpsertFileState("p_live", "/a.strm", "STRM_SYNCED", 10, 1, "", ""); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertFileState("p_live::n1", "/b.strm", "STRM_SYNCED", 10, 1, "", ""); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertFileState("other_p::n1", "/c.strm", "STRM_SYNCED", 10, 1, "", ""); err != nil {
		t.Fatal(err)
	}
	if err := db.ClearPipelineFileStates("p_live"); err != nil {
		t.Fatal(err)
	}
	var pCnt, otherCnt int
	_ = db.SQL().QueryRow(`SELECT COUNT(*) FROM file_states WHERE pipeline_id LIKE 'p_live%'`).Scan(&pCnt)
	_ = db.SQL().QueryRow(`SELECT COUNT(*) FROM file_states WHERE pipeline_id='other_p::n1'`).Scan(&otherCnt)
	if pCnt != 0 || otherCnt != 1 {
		t.Fatalf("expected p_live* cleared (0) and other_p kept (1), got %d / %d", pCnt, otherCnt)
	}

	// 4. DeletePipeline clears dangling LinkedPipelineID in DefaultSubscribeConfigs.
	if err := db.SaveDefaultSubscribeConfigs(map[string]DefaultSubscribeConfig{
		"tv": {LinkedPipelineID: "p_live"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.DeletePipeline("p_live"); err != nil {
		t.Fatal(err)
	}
	defs, err := db.GetDefaultSubscribeConfigs()
	if err != nil {
		t.Fatal(err)
	}
	if defs["tv"].LinkedPipelineID != "" {
		t.Fatalf("expected LinkedPipelineID cleared on DeletePipeline, got %q", defs["tv"].LinkedPipelineID)
	}

	// 5. DeleteStorage blocks removal when referenced by non-upgrade v2_verified deletion_queue target_ref.
	st, err := db.SaveStorage(Storage{ID: "st_q1", Name: "Q1", DriverType: "local", Config: StorageConfig{RootPath: t.TempDir()}, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.EnqueueCleanup(CleanupItem{
		TaskID:    "p_x",
		Task:      "X",
		File:      "/src/a.mkv",
		TargetRef: st.ID + ":/dst/a.mkv",
		Status:    "ready",
		Origin:    "v2_verified",
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteStorage(st.ID); err == nil {
		t.Fatal("expected DeleteStorage blocked by active v2_verified cleanup target_ref")
	}
}
