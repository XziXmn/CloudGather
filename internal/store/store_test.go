package store

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOpenCRUDAndMigration(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	// Seeded plugins == 13 (4 media plugins + 9 STRM/sync rule plugins)
	plugins, err := db.ListPlugins()
	if err != nil || len(plugins) != 13 {
		t.Fatalf("expected 13 seeded plugins, got %d (err=%v)", len(plugins), err)
	}

	// Storage save masks password on output
	st, err := db.SaveStorage(Storage{
		ID:         "st_test",
		Name:       "测试 WebDAV",
		DriverType: "webdav",
		Enabled:    true,
		Config:     StorageConfig{Host: "http://example.local", Password: "secret", RootPath: "/"},
	})
	if err != nil {
		t.Fatalf("save storage: %v", err)
	}
	if st.Config.Password != "" {
		t.Fatalf("password must be masked in public output")
	}
	stFull, err := db.GetStorage("st_test", true)
	if err != nil || stFull.Config.Password != "secret" {
		t.Fatalf("secret should be preserved when requested")
	}

	// Composable pipeline save & load
	p, err := db.SavePipeline(Pipeline{
		Name:       "四步电影任务",
		Steps:      []string{"backup", "strm", "metadata", "refresh"},
		Enabled:    true,
		SrcStorage: "local-default",
		SrcPath:    "/movies",
		DstStorage: "local-default",
		DstPath:    "/strm",
	})
	if err != nil {
		t.Fatalf("save pipeline: %v", err)
	}
	if len(p.Steps) != 4 {
		t.Fatalf("expected 4 steps, got %v", p.Steps)
	}

	// FTS5 media asset search
	if err := db.ReplaceMediaAssets([]MediaAsset{
		{ID: "a1", MediaType: "movie", Title: "沙丘 Dune", Year: 2024, LocalPath: "/strm/Dune.strm", State: "OK"},
		{ID: "a2", MediaType: "strm", Title: "失效影片", LocalPath: "/strm/Broken.strm", State: "DEAD_LINK"},
	}); err != nil {
		t.Fatalf("replace assets: %v", err)
	}
	found, err := db.ListMediaAssets("", "Dune")
	if err != nil || len(found) != 1 {
		t.Fatalf("fts query expected 1 hit, got %d (err=%v)", len(found), err)
	}

	// Idempotent V1 migration
	v1Dir := filepath.Join(dir, "v1")
	_ = os.MkdirAll(v1Dir, 0o755)
	_ = os.WriteFile(filepath.Join(v1Dir, "openlist.json"), []byte(`{"url":"http://127.0.0.1:5244","token":"abc"}`), 0o644)
	_ = os.WriteFile(filepath.Join(v1Dir, "tasks.json"), []byte(`[{"id":"1","name":"旧备份","source":"/a","target":"/b"}]`), 0o644)
	_ = os.WriteFile(filepath.Join(v1Dir, "delete_queue.json"), []byte(`[{"path":"/tmp/old.mkv"}]`), 0o644)

	rep1, err := db.MigrateV1Config(v1Dir, false)
	if err != nil {
		t.Fatalf("migrate 1: %v", err)
	}
	if rep1.ImportedStorages != 1 || rep1.ImportedTasks != 1 || rep1.FrozenCleanups != 1 {
		t.Fatalf("unexpected migrate report: %+v", rep1)
	}
	rep2, err := db.MigrateV1Config(v1Dir, false)
	if err != nil {
		t.Fatalf("migrate 2: %v", err)
	}
	if rep2.ImportedStorages != 0 || rep2.ImportedTasks != 0 {
		t.Fatalf("second migration must be idempotent, got %+v", rep2)
	}

	// MCP auth check
	mc, raw, err := db.CreateMcpClient("Claude", []string{"read", "run"})
	if err != nil || raw == "" {
		t.Fatalf("create mcp client: %v", err)
	}
	authC, ok := db.AuthenticateMcpToken(raw)
	if !ok || authC.ID != mc.ID {
		t.Fatalf("expected valid token auth")
	}
	if _, ok := db.AuthenticateMcpToken("wrong_key"); ok {
		t.Fatalf("wrong token must fail")
	}
}
