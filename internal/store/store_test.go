package store

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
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

	// Seeded plugins == 23 (6 discovery source plugins + 4 metadata source plugins + 4 media plugins + 9 STRM/sync rule plugins)
	plugins, err := db.ListPlugins()
	if err != nil || len(plugins) != 24 {
		t.Fatalf("expected 24 seeded plugins, got %d (err=%v)", len(plugins), err)
	}
	var gotTGName, gotGyingName, gotSeedHubName, gotAipanName string
	for _, pl := range plugins {
		if pl.ID == "ext_src_tg" {
			gotTGName = pl.Name
		} else if pl.ID == "ext_src_gying" {
			gotGyingName = pl.Name
		} else if pl.ID == "ext_src_seedhub" {
			gotSeedHubName = pl.Name
		} else if pl.ID == "ext_src_aipan" {
			gotAipanName = pl.Name
		}
	}
	if gotTGName != "Telegram频道" || gotGyingName != "观影" || gotSeedHubName != "SeedHub" || gotAipanName != "爱盘" {
		t.Fatalf("unexpected source plugin names: tg=%q gying=%q seedhub=%q aipan=%q", gotTGName, gotGyingName, gotSeedHubName, gotAipanName)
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

func TestNight7StoreRepoFullCoverage(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(filepath.Join(dir, "repo_cov.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Storage list / health / delete
	if _, err := db.SaveStorage(Storage{ID: "st_cov", Name: "Repo盘", DriverType: "local", Enabled: true, Config: StorageConfig{RootPath: dir}}); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateStorageHealth("st_cov", "offline", 55, "timeout"); err != nil {
		t.Fatal(err)
	}
	sts, err := db.ListStorages(false)
	if err != nil || len(sts) < 2 {
		t.Fatalf("ListStorages failed: %+v err=%v", sts, err)
	}
	if err := db.DeleteStorage("st_cov"); err != nil {
		t.Fatal(err)
	}

	// Pipeline list / status / delete
	if _, err := db.SavePipeline(Pipeline{ID: "p_cov", Name: "CovPipe", Steps: []string{"strm"}, Enabled: true, SrcStorage: "local-default", SrcPath: "/", DstStorage: "local-default", DstPath: "/out"}); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdatePipelineStatus("p_cov", "running", "strm", "刚刚", ""); err != nil {
		t.Fatal(err)
	}
	if ps, err := db.ListPipelines(); err != nil || len(ps) != 1 {
		t.Fatalf("ListPipelines failed: %+v err=%v", ps, err)
	}

	// RunRecord & RunLogs CRUD
	if err := db.CreateRun(RunRecord{ID: "r_cov", TaskID: "p_cov", TaskName: "CovPipe", Status: "queued"}); err != nil {
		t.Fatal(err)
	}
	if err := db.MarkRunRunning("r_cov"); err != nil {
		t.Fatal(err)
	}
	if err := db.FinishRun(RunRecord{ID: "r_cov", TaskID: "p_cov", Status: "ok", OK: 3, Detail: "done"}); err != nil {
		t.Fatal(err)
	}
	if runs, err := db.ListRuns(10); err != nil || len(runs) != 1 || runs[0].Status != "ok" {
		t.Fatalf("ListRuns failed: %+v err=%v", runs, err)
	}
	if _, err := db.AppendLog("r_cov", "p_cov", "CovPipe", "info", "hello"); err != nil {
		t.Fatal(err)
	}
	if logs, err := db.ListLogs(10); err != nil || len(logs) != 1 {
		t.Fatalf("ListLogs failed: %+v err=%v", logs, err)
	}
	if err := db.ClearLogs(); err != nil {
		t.Fatal(err)
	}

	// FileStates CRUD
	if err := db.UpsertFileStateWithRemote("p_cov", "Movies/Dune.strm", "fid_1", "/Movies/Dune.mkv", 100, 200, "h1", "STRM_SYNCED"); err != nil {
		t.Fatal(err)
	}
	if sz, mt, ok := db.GetFileState("p_cov", "Movies/Dune.strm"); !ok || sz != 100 || mt != 200 {
		t.Fatalf("GetFileState mismatch: %d %d %v", sz, mt, ok)
	}
	if _, _, ex, err := db.GetFileStateErr("p_cov", "Movies/Dune.strm"); err != nil || !ex {
		t.Fatalf("GetFileStateErr mismatch: ex=%v err=%v", ex, err)
	}
	if rp, err := db.GetRemotePathForFileState("p_cov", "Movies/Dune.strm", "fid_1"); err != nil || rp != "/Movies/Dune.mkv" {
		t.Fatalf("GetRemotePathForFileState mismatch: %q err=%v", rp, err)
	}
	if has, err := db.HasAnyStrmHistory("p_cov"); err != nil || !has {
		t.Fatalf("HasAnyStrmHistory expected true, got %v err=%v", has, err)
	}
	if err := db.DeleteFileState("p_cov", "Movies/Dune.strm"); err != nil {
		t.Fatal(err)
	}
	if err := db.ClearPipelineFileStates("p_cov"); err != nil {
		t.Fatal(err)
	}
	if err := db.DeletePipeline("p_cov"); err != nil {
		t.Fatal(err)
	}

	// CleanupQueue CRUD
	cid, err := db.EnqueueCleanup(CleanupItem{TaskID: "p_cov", Task: "CovPipe", File: "/tmp/old.mkv", Status: "ready"})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateCleanupStatus(cid, "dismissed", "manual"); err != nil {
		t.Fatal(err)
	}
	if it, err := db.GetCleanupItem(cid); err != nil || it.Status != "dismissed" {
		t.Fatalf("GetCleanupItem mismatch: %+v err=%v", it, err)
	}
	if list, err := db.ListCleanupQueue(); err != nil || len(list) != 0 {
		t.Fatalf("ListCleanupQueue expected dismissed item excluded, got %+v err=%v", list, err)
	}

	// SavePlugin ext_scrape must move secrets to SystemSettings, not config_json
	if err := db.SavePlugin("ext_scrape", true, map[string]any{"tmdbApiKey": "tok_tmdb_secret", "lang": "zh-TW", "proxyUrl": "http://127.0.0.1:7890"}); err != nil {
		t.Fatal(err)
	}
	var cfgRaw string
	_ = db.SQL().QueryRow(`SELECT config_json FROM plugins WHERE id='ext_scrape'`).Scan(&cfgRaw)
	if strings.Contains(cfgRaw, "tok_tmdb_secret") {
		t.Fatalf("secret leaked into plugins.config_json: %s", cfgRaw)
	}
	sys, _ := db.GetSystemSettings()
	if sys.TmdbAPIKey != "tok_tmdb_secret" || sys.TmdbLang != "zh-TW" {
		t.Fatalf("ext_scrape did not sync to SystemSettings: %+v", sys)
	}

	// MediaAsset stats
	_ = db.ReplaceMediaAssets([]MediaAsset{
		{ID: "m1", MediaType: "movie", Title: "A", LocalPath: "/a.strm", State: "OK"},
		{ID: "m2", MediaType: "movie", Title: "B", LocalPath: "/b.strm", State: "DEAD_LINK"},
	})
	if stats, err := db.GetMediaAssetStats(); err != nil || stats["total"] != 2 || stats["deadLink"] != 1 {
		t.Fatalf("GetMediaAssetStats mismatch: %+v err=%v", stats, err)
	}

	// MCP revoke + Audit/Undo + double undo rejection
	mc, _, err := db.CreateMcpClient("RevokeMe", []string{"read"})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.RevokeMcpClient(mc.ID); err != nil {
		t.Fatal(err)
	}
	aid, err := db.RecordAuditAndUndo("tester", "human", "test", "do", "op.test", map[string]string{"k": "v"})
	if err != nil {
		t.Fatal(err)
	}
	if aus, err := db.ListAuditLogs(10); err != nil || len(aus) != 1 {
		t.Fatalf("ListAuditLogs failed: %+v err=%v", aus, err)
	}
	u, err := db.GetUndoByAuditID(aid)
	if err != nil || u.ID == "" {
		t.Fatalf("GetUndoByAuditID failed: %+v err=%v", u, err)
	}
	if err := db.MarkAuditUndone(aid, u.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.MarkAuditUndone(aid, u.ID); err == nil {
		t.Fatalf("expected double MarkAuditUndone error")
	}

	// Backup meta save/get
	bk := BackupSnapshot{ID: "bk_cov", Path: filepath.Join(dir, "bk_cov.db"), Ver: "v2", SizeByte: 123, SHA256: "abc", Note: "n", Verified: true}
	if err := db.SaveBackupMeta(bk); err != nil {
		t.Fatal(err)
	}
	if got, err := db.GetBackupByID("bk_cov"); err != nil || got.SHA256 != "abc" {
		t.Fatalf("GetBackupByID mismatch: %+v err=%v", got, err)
	}
}

func TestNASRound8CrashRecoveryRecoversRunningAndQueued(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "r8_crash.db")
	db, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	pl1, err := db.SavePipeline(Pipeline{Name: "RunP", Enabled: true, SrcStorage: "local-default", DstStorage: "local-default"})
	if err != nil {
		t.Fatal(err)
	}
	pl2, err := db.SavePipeline(Pipeline{Name: "QueueP", Enabled: true, SrcStorage: "local-default", DstStorage: "local-default"})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.CreateRun(RunRecord{ID: "r_run", TaskID: pl1.ID, TaskName: pl1.Name, Status: "running", Start: nowISO()}); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateRun(RunRecord{ID: "r_que", TaskID: pl2.ID, TaskName: pl2.Name, Status: "queued", Start: nowISO()}); err != nil {
		t.Fatal(err)
	}
	_, _ = db.SQL().Exec(`UPDATE pipelines SET status='running', active_step='strm_gen' WHERE id=?`, pl1.ID)
	_, _ = db.SQL().Exec(`UPDATE pipelines SET status='queued', active_step='wait' WHERE id=?`, pl2.ID)
	_ = db.Close()

	// Re-open alone must NOT clobber active runs (read-only CLI/doctor commands may open DB).
	db2, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()

	runsBefore, err := db2.ListRuns(10)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range runsBefore {
		if r.Status != "running" && r.Status != "queued" {
			t.Fatalf("Open() unexpectedly mutated active run %s: %+v", r.ID, r)
		}
	}
	if err := db2.RecoverStaleRuns(); err != nil {
		t.Fatal(err)
	}

	runs, err := db2.ListRuns(10)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range runs {
		if r.Status != "error" || !strings.Contains(r.ErrorMessage, "服务重启") {
			t.Fatalf("expected stale run %s recovered to error, got %+v", r.ID, r)
		}
	}
	for _, id := range []string{pl1.ID, pl2.ID} {
		p, err := db2.GetPipeline(id)
		if err != nil || p.Status != "idle" || p.ActiveStep != "" {
			t.Fatalf("expected stale pipeline %s reset to idle, got %+v err=%v", id, p, err)
		}
	}
}

// --- Wave 56 regression tests ---

func TestWave56ListProxyLogsEscapesLikeWildcards(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "wave56_like.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.AppendProxyLog(ProxyLogRecord{Level: "info", Kind: "proxy", Path: "/normal/path", Detail: "plain", Status: 200}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.AppendProxyLog(ProxyLogRecord{Level: "info", Kind: "proxy", Path: "/weird/%_%/file", Detail: "literal wildcard", Status: 200}); err != nil {
		t.Fatal(err)
	}
	rows, err := db.ListProxyLogs("", "", "%_%", 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Path != "/weird/%_%/file" {
		t.Fatalf("expected only literal %%_%% log, got %+v", rows)
	}
}

func TestUpsertAndGetSubscriptionCandidatePreservesSharer(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "cand_sharer.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	subItem, err := db.SaveSubscription(Subscription{
		Title:            "测试作品",
		MediaType:        "tv",
		PrimaryStorageID: "local-default",
		PrimaryDstPath:   "/tv",
	})
	if err != nil {
		t.Fatal(err)
	}
	origMeta := map[string]any{"sharedAt": "2026/12/27"}
	saved, inserted, err := db.UpsertSubscriptionCandidate(SubscriptionCandidate{
		SubscriptionID: subItem.ID,
		Fingerprint:    "zy4k:sharer:1",
		Origin:         "zy4k",
		OriginRef:      "zy4k:1",
		Sharer:         "Qige",
		Kind:           "share_guangya",
		Title:          "测试作品 4K",
		URL:            "https://www.guangyapan.com/s/test-sharer",
		RawMeta:        origMeta,
	})
	if err != nil || !inserted {
		t.Fatalf("upsert failed: inserted=%v err=%v", inserted, err)
	}
	if _, mutated := origMeta["sharer"]; mutated {
		t.Fatal("UpsertSubscriptionCandidate must not mutate caller RawMeta map")
	}
	got, err := db.GetSubscriptionCandidate(saved.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Sharer != "Qige" || got.RawMeta["sharer"] != "Qige" || got.RawMeta["sharedAt"] != "2026/12/27" {
		t.Fatalf("expected sharer roundtrip preserved, got sharer=%q meta=%+v", got.Sharer, got.RawMeta)
	}
}
