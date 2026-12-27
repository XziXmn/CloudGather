package store

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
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

func TestNight4StoreDSNThrottleMigrateAndPrune(t *testing.T) {
	// 1. Special characters (#, %, space) in SQLite DB path.
	base := t.TempDir()
	specialDir := filepath.Join(base, "dir#1%20test")
	specialDBPath := filepath.Join(specialDir, "cirro#v2.db")
	db, err := Open(specialDBPath)
	if err != nil {
		t.Fatalf("open special path db: %v", err)
	}
	if _, err := os.Stat(specialDBPath); err != nil {
		_ = db.Close()
		t.Fatalf("expected db file at %q, got err=%v", specialDBPath, err)
	}
	if _, err := os.Stat(filepath.Join(base, "dir")); err == nil {
		_ = db.Close()
		t.Fatalf("db path was truncated at '#'!")
	}

	// 2. MCP usage throttling, immediate first flush, threshold batch flush & concurrent Close flush.
	mc, raw, err := db.CreateMcpClient("ThrottleClient", []string{"read"})
	if err != nil {
		_ = db.Close()
		t.Fatalf("create mcp client: %v", err)
	}
	dbCalls := func() int {
		var n int
		if qerr := db.SQL().QueryRow(`SELECT calls FROM mcp_clients WHERE id=?`, mc.ID).Scan(&n); qerr != nil {
			t.Fatalf("query mcp calls: %v", qerr)
		}
		return n
	}
	// Call 1 flushes immediately.
	if _, ok := db.AuthenticateMcpToken(raw); !ok {
		t.Fatalf("auth 1 failed")
	}
	if got := dbCalls(); got != 1 {
		t.Fatalf("expected first auth flushed to DB (1), got %d", got)
	}
	// Calls 2..19 stay buffered in memory while ListMcpClients reflects live count.
	for i := 2; i <= 19; i++ {
		if _, ok := db.AuthenticateMcpToken(raw); !ok {
			t.Fatalf("auth %d failed", i)
		}
	}
	if got := dbCalls(); got != 1 {
		t.Fatalf("expected calls 2..19 throttled (DB=1), got %d", got)
	}
	clients, err := db.ListMcpClients()
	if err != nil || len(clients) != 1 || clients[0].Calls != 19 {
		t.Fatalf("expected ListMcpClients live count=19, got %+v err=%v", clients, err)
	}
	// Call 20 stays buffered (delta=19), call 21 hits delta==20 and flushes!
	for i := 20; i <= 25; i++ {
		if _, ok := db.AuthenticateMcpToken(raw); !ok {
			t.Fatalf("auth %d failed", i)
		}
	}
	if got := dbCalls(); got != 21 {
		t.Fatalf("expected flush at delta=20 (DB=21), got %d", got)
	}
	db.FlushMcpUsage()
	if got := dbCalls(); got != 25 {
		t.Fatalf("expected DB=25 after FlushMcpUsage, got %d", got)
	}

	// 50 concurrent auths + Close() must persist exact total = 75.
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, ok := db.AuthenticateMcpToken(raw); !ok {
				t.Errorf("concurrent auth failed")
			}
		}()
	}
	wg.Wait()
	if err := db.Close(); err != nil {
		t.Fatalf("close db: %v", err)
	}

	db, err = Open(specialDBPath)
	if err != nil {
		t.Fatalf("reopen special path db: %v", err)
	}
	defer db.Close()
	if got := dbCalls(); got != 75 {
		t.Fatalf("expected DB=75 after concurrent auth + Close flush, got %d", got)
	}

	// 3. V1 migration: storage name collision auto-renamed, default STRM CronExpr="12 4 * * *".
	if _, err := db.SaveStorage(Storage{
		ID:         "existing_ol",
		Name:       "OpenList（V1）",
		DriverType: "openlist",
		Enabled:    true,
		Config:     StorageConfig{Host: "http://127.0.0.1:15244", RootPath: "/"},
	}); err != nil {
		t.Fatalf("seed conflicting storage: %v", err)
	}
	v1Dir := filepath.Join(base, "v1_ok")
	if err := os.MkdirAll(v1Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(v1Dir, "openlist.json"), []byte(`{"url":"http://127.0.0.1:5244","token":"tok"}`), 0o644)
	_ = os.WriteFile(filepath.Join(v1Dir, "strm_tasks.json"), []byte(`[{"id":"s1","name":"STRM 缺 Cron","source_dir":"/a","target_dir":"/b"}]`), 0o644)
	rep, err := db.MigrateV1Config(v1Dir, false)
	if err != nil {
		t.Fatalf("migrate with name collision failed: %v", err)
	}
	if rep.ImportedStorages != 1 || rep.ImportedTasks != 1 {
		t.Fatalf("unexpected migrate report: %+v", rep)
	}
	olMigrated, err := db.GetStorage("openlist-default", false)
	if err != nil || olMigrated.Name == "OpenList（V1）" {
		t.Fatalf("expected auto-renamed storage, got %+v err=%v", olMigrated, err)
	}
	strmPipe, err := db.GetPipeline("v1_strm_s1")
	if err != nil || strmPipe.CronExpr != "12 4 * * *" {
		t.Fatalf("expected default cron '12 4 * * *', got %+v err=%v", strmPipe, err)
	}

	// 4. V1 migration rollback on mid-flight error (no partial storage left behind).
	if _, err := db.SQL().Exec(`CREATE TRIGGER block_v1_pipe BEFORE INSERT ON pipelines BEGIN SELECT RAISE(ABORT, 'injected failure'); END;`); err != nil {
		t.Fatalf("create trigger: %v", err)
	}
	v1FailDir := filepath.Join(base, "v1_fail")
	_ = os.MkdirAll(v1FailDir, 0o755)
	_ = os.WriteFile(filepath.Join(v1FailDir, "webdav.json"), []byte(`{"url":"http://127.0.0.1:5245"}`), 0o644)
	_ = os.WriteFile(filepath.Join(v1FailDir, "tasks.json"), []byte(`[{"id":"f1","name":"ShouldRollback","source":"/a","target":"/b"}]`), 0o644)
	if _, err := db.MigrateV1Config(v1FailDir, false); err == nil {
		t.Fatalf("expected migrate error from injected trigger")
	}
	if _, err := db.GetStorage("webdav-default", false); err == nil {
		t.Fatalf("expected webdav-default rolled back after mid-flight failure")
	}
	_, _ = db.SQL().Exec(`DROP TRIGGER block_v1_pipe`)

	// 5. Backup rotation keeps newest 20 and never deletes files outside backups/.
	backupDir := filepath.Join(specialDir, "backups")
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(base, "outside_sentinel.db")
	if err := os.WriteFile(sentinel, []byte("keep-me"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Oldest record points outside backups/.
	if _, err := db.SQL().Exec(
		`INSERT INTO backups(id,path,version,size_bytes,sha256,note,verified,created_at) VALUES(?,?,?,?,?,?,1,?)`,
		"bk_outside", sentinel, "v2", 7, "abc", "sentinel", "2020-01-01T00:00:00Z",
	); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 25; i++ {
		id := fmt.Sprintf("bk_%02d", i)
		p := filepath.Join(backupDir, id+".db")
		if err := os.WriteFile(p, []byte("snap"), 0o600); err != nil {
			t.Fatal(err)
		}
		ts := fmt.Sprintf("2026-12-%02dT00:00:00Z", i)
		if _, err := db.SQL().Exec(
			`INSERT INTO backups(id,path,version,size_bytes,sha256,note,verified,created_at) VALUES(?,?,?,?,?,?,1,?)`,
			id, p, "v2", 4, "hash", "snap", ts,
		); err != nil {
			t.Fatal(err)
		}
	}
	db.PruneOldRecords()
	bks, err := db.ListBackups()
	if err != nil {
		t.Fatalf("list backups: %v", err)
	}
	if len(bks) != 20 {
		t.Fatalf("expected 20 retained backups, got %d", len(bks))
	}
	if _, err := os.Stat(filepath.Join(backupDir, "bk_01.db")); !os.IsNotExist(err) {
		t.Fatalf("expected oldest backup bk_01.db deleted, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(backupDir, "bk_05.db")); !os.IsNotExist(err) {
		t.Fatalf("expected bk_05.db deleted, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(backupDir, "bk_06.db")); err != nil {
		t.Fatalf("expected bk_06.db kept, err=%v", err)
	}
	if _, err := os.Stat(sentinel); err != nil {
		t.Fatalf("external sentinel file must NOT be deleted! err=%v", err)
	}
}
