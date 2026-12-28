package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWaveP2MigrateDryRunWithoutDBAndWarnings(t *testing.T) {
	dir := t.TempDir()
	v1Dir := filepath.Join(dir, "v1")
	_ = os.MkdirAll(v1Dir, 0o755)
	_ = os.WriteFile(filepath.Join(v1Dir, "openlist.json"), []byte(`{corrupt json`), 0o644)
	_ = os.WriteFile(filepath.Join(v1Dir, "extensions.json"), []byte(`{"subtitle":" , , "}`), 0o644)
	_ = os.WriteFile(filepath.Join(v1Dir, "tasks.json"), []byte(`{"tasks":[{"id":"t1","name":"短周期","schedule_type":"interval","interval":10}]}`), 0o644)
	_ = os.WriteFile(filepath.Join(v1Dir, "strm_tasks.json"), []byte(`{"tasks":[{"id":"s1","name":"缺失源任务","src_storage":"missing_cloud"}]}`), 0o644)

	rep, err := PreviewV1ConfigWithoutDB(v1Dir)
	if err != nil {
		t.Fatal(err)
	}
	if rep.ImportedTasks != 2 {
		t.Fatalf("expected 2 imported tasks in preview, got %d", rep.ImportedTasks)
	}
	joined := strings.Join(rep.Warnings, " | ")
	if !strings.Contains(joined, "openlist.json") {
		t.Fatalf("expected corrupt JSON warning for openlist.json, got %q", joined)
	}
	if !strings.Contains(joined, "missing_cloud") {
		t.Fatalf("expected missing source storage warning during dry-run, got %q", joined)
	}

	// Real migration keeps default SubExts when extensions.json has empty tokens and switches interval<60 to cron.
	db, err := Open(filepath.Join(dir, "wave_p2_mig.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	origSys, _ := db.GetSystemSettings()
	if _, err := db.MigrateV1Config(v1Dir, false); err != nil {
		t.Fatal(err)
	}
	afterSys, _ := db.GetSystemSettings()
	if len(origSys.SubExts) > 0 && len(afterSys.SubExts) == 0 {
		t.Fatal("expected empty comma extension string NOT to wipe default SubExts")
	}
	pl, err := db.GetPipeline("v1_sync_t1")
	if err != nil {
		t.Fatal(err)
	}
	if pl.ScheduleMode != "cron" {
		t.Fatalf("expected interval<60 fallback to scheduleMode=cron, got %q", pl.ScheduleMode)
	}
}
