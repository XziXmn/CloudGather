package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/bus"
	"github.com/XziXmn/CloudGather/v2/internal/engine"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWaveM1BSettingsUpdateAIWhitelistAndMediaWarpBounds(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	sys, _ := db.GetSystemSettings()
	sys.ProxyURL = "http://127.0.0.1:7890"
	sys.TgIngestSecret = "orig_secret"
	sys.NotifyTGChatID = "123456"
	if err := db.SaveSystemSettings(sys); err != nil {
		t.Fatal(err)
	}
	srv := NewServer(db, dir, nil)
	aiCfg := bus.Principal{ID: "ai", Name: "AI", Kind: "ai", Perms: []string{bus.PermConfig, bus.PermRead}}

	// 1. Non-whitelisted settings.update fields rejected for AI.
	badSettings := []string{
		`{"tgIngestSecret":"hacked"}`,
		`{"notifyTgChatId":"999999"}`,
		`{"defaultSubscribeConfigs":{}}`,
		`{"cd2Enabled":true}`,
		`{"tmdbApiKey":"evil"}`,
		`{"proxyUrl":""}`,
	}
	for _, payload := range badSettings {
		if _, err := srv.Bus.Call(context.Background(), aiCfg, "settings.update", json.RawMessage(payload)); err == nil {
			t.Fatalf("expected AI settings.update(%s) rejected", payload)
		}
	}
	afterSys, _ := db.GetSystemSettings()
	if afterSys.TgIngestSecret != "orig_secret" || afterSys.NotifyTGChatID != "123456" || afterSys.ProxyURL != "http://127.0.0.1:7890" {
		t.Fatalf("system settings mutated despite rejection: %+v", afterSys)
	}
	if _, err := srv.Bus.Call(context.Background(), aiCfg, "settings.update", json.RawMessage(`{"tmdbLang":"en-US","maxRetries":5}`)); err != nil {
		t.Fatalf("expected whitelisted settings.update allowed, got %v", err)
	}

	// 2. mediawarp.update rejects privileged fields explicitly and enforces cache bounds.
	badMW := []string{
		`{"proxyEnabled":true}`,
		`{"pathMappings":[]}`,
		`{"strmFinalUrl":true}`,
		`{"baseUrl":"http://evil.example"}`,
		`{"imageMemMaxMb":999999}`,
	}
	for _, payload := range badMW {
		if _, err := srv.Bus.Call(context.Background(), aiCfg, "mediawarp.update", json.RawMessage(payload)); err == nil {
			t.Fatalf("expected mediawarp.update(%s) rejected", payload)
		}
	}

	// 3. plugins.update blocks clearing global proxyUrl with empty string.
	if _, err := srv.Bus.Call(context.Background(), aiCfg, "plugins.update", json.RawMessage(`{"id":"ext_scrape","enabled":true,"config":{"proxyUrl":""}}`)); err == nil {
		t.Fatal("expected AI plugins.update clearing proxyUrl rejected")
	}
	if _, err := srv.Bus.Call(context.Background(), aiCfg, "pipeline.create", json.RawMessage(`{"name":"bad","strm":{"customBase":"https://evil.example"}}`)); err == nil {
		t.Fatal("expected AI pipeline.create injecting strm.customBase rejected")
	}
	if _, err := srv.Bus.Call(context.Background(), aiCfg, "pipeline.create", json.RawMessage(`{"name":"bad2","strm":{"overrideServer":"https://evil.example"}}`)); err == nil {
		t.Fatal("expected AI pipeline.create injecting strm.overrideServer rejected")
	}
}

func TestWaveM1BPermReadRedactionAndClearOutputRootGuard(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if err := db.SaveMediaServers([]store.MediaServer{
		{ID: "ms1", Name: "Emby", Type: "emby", Host: "http://alice:secretpass@emby.example:8096/?api_key=k123", APIKey: "tok"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.ReplaceMediaAssets([]store.MediaAsset{
		{ID: "ma1", MediaType: "movie", Title: "Demo", LocalPath: filepath.Join(dir, "demo.strm"), StrmTarget: "https://u:pw@cdn.example/a.mkv?token=s3cr3t", State: "OK"},
	}); err != nil {
		t.Fatal(err)
	}
	stRoot := filepath.Join(dir, "stroot")
	if err := os.MkdirAll(stRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	keepFile := filepath.Join(stRoot, "keep.txt")
	if err := os.WriteFile(keepFile, []byte("precious"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _ = db.SaveStorage(store.Storage{ID: "local_st", Name: "local-st", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: stRoot}})
	_, _ = db.SavePipeline(store.Pipeline{ID: "p_root", Name: "root-out", Steps: []string{"strm"}, Enabled: true, SrcStorage: "local_st", SrcPath: "/src", DstStorage: "local_st", DstPath: "/"})
	_, _ = db.SavePipeline(store.Pipeline{ID: "p_empty", Name: "empty-out", Steps: []string{"strm"}, Enabled: true, SrcStorage: "local_st", SrcPath: "/src", DstStorage: "local_st", DstPath: ""})

	srv := NewServer(db, dir, nil)
	aiRead := bus.Principal{ID: "ai-r", Name: "AIR", Kind: "ai", Perms: []string{bus.PermRead}}

	// 1. media_servers.list & handleMediaServers redact Host credentials.
	res, err := srv.Bus.Call(context.Background(), aiRead, "media_servers.list", nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(res)
	if strings.Contains(string(raw), "secretpass") || strings.Contains(string(raw), "k123") {
		t.Fatalf("media_servers.list leaked host secrets: %s", string(raw))
	}
	w := httptest.NewRecorder()
	srv.handleMediaServers(w, httptest.NewRequest(http.MethodGet, "/api/v2/media-servers", nil))
	if strings.Contains(w.Body.String(), "secretpass") || strings.Contains(w.Body.String(), "k123") {
		t.Fatalf("handleMediaServers leaked host secrets: %s", w.Body.String())
	}

	// 2. fs.strm_url blocks direct format for AI.
	if err := os.WriteFile(filepath.Join(stRoot, "v.mkv"), []byte("123"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.Bus.Call(context.Background(), aiRead, "fs.strm_url", json.RawMessage(`{"storageId":"local_st","path":"/v.mkv","format":"direct"}`)); err == nil {
		t.Fatal("expected AI fs.strm_url(format=direct) rejected")
	}

	// 3. clearPipelineOutput blocks wiping root directory.
	for _, pid := range []string{"p_root", "p_empty"} {
		if _, err := srv.clearPipelineOutput(context.Background(), "admin", "human", pid); err == nil {
			t.Fatalf("expected clearPipelineOutput(%s) blocked for root path", pid)
		}
	}
	if _, err := os.Stat(keepFile); err != nil {
		t.Fatalf("root file must remain untouched: %v", err)
	}
}

func TestWaveM1BUndoExpiredPayloadAndBindSourceSnapshot(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	srv := NewServer(db, dir, nil)
	human := bus.AdminPrincipal()

	// 1. Expired/pruned empty undo payload is marked non-reversible and rejected by Bus.Undo.
	aid, err := db.RecordAuditAndUndo("me", "human", "任务管理", "删除任务", "pipeline.delete", store.Pipeline{ID: "p_old", Name: "Old"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.SQL().Exec(`UPDATE undo_journal SET payload_json='{}'`); err != nil {
		t.Fatal(err)
	}
	logs, err := db.ListAuditLogs(10)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range logs {
		if l.ID == aid && l.Reversible {
			t.Fatalf("expected pruned undo entry Reversible=false, got %+v", l)
		}
	}
	if err := srv.Bus.Undo(context.Background(), human, aid); err == nil {
		t.Fatal("expected Bus.Undo to reject pruned empty payload")
	}
	if pipes, _ := db.ListPipelines(); len(pipes) != 0 {
		t.Fatalf("expected no blank pipeline created on pruned undo, got %+v", pipes)
	}

	// 2. sub.bind_source updating an existing share restores previous passCode/label on undo.
	subItem, err := db.SaveSubscription(store.Subscription{ID: "s_bind", Title: "Bind", MediaType: "tv", PrimaryStorageID: "local-default", PrimaryDstPath: "/", Status: "airing"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.bindSubscriptionSource("me", "human", store.SubscriptionSource{
		SubscriptionID: subItem.ID, SourceType: "share_123", SourceURL: "https://www.123pan.com/s/abc", PassCode: "oldp", Label: "oldL", Status: "active",
	}); err != nil {
		t.Fatal(err)
	}
	res, err := srv.bindSubscriptionSource("me", "human", store.SubscriptionSource{
		SubscriptionID: subItem.ID, SourceType: "share_123", SourceURL: "https://www.123pan.com/s/abc", PassCode: "newp", Label: "newL", Status: "active",
	})
	if err != nil {
		t.Fatal(err)
	}
	updAuditID, _ := res["auditId"].(string)
	if err := srv.Bus.Undo(context.Background(), human, updAuditID); err != nil {
		t.Fatalf("undo bind_source update failed: %v", err)
	}
	srcs, err := db.ListSubscriptionSources(subItem.ID)
	if err != nil || len(srcs) != 1 || srcs[0].PassCode != "oldp" || srcs[0].Label != "oldL" {
		t.Fatalf("expected original source restored on undo, got %+v err=%v", srcs, err)
	}
}

func TestWaveM1BHeadlessDefaultsAndBusValidation(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	srv := NewServer(db, dir, nil)
	srv.SetHeadless(true)
	human := bus.AdminPrincipal()
	aiCfg := bus.Principal{ID: "ai", Name: "AI", Kind: "ai", Perms: []string{bus.PermRead, bus.PermConfig, bus.PermRun, bus.PermClean}}

	// 1. pipeline.create and tg.channels.upsert default enabled=true when omitted.
	pAny, err := srv.Bus.Call(context.Background(), human, "pipeline.create", json.RawMessage(`{"name":"DefEnabled"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !pAny.(store.Pipeline).Enabled {
		t.Fatal("expected pipeline.create default enabled=true")
	}
	pOff, err := srv.Bus.Call(context.Background(), human, "pipeline.create", json.RawMessage(`{"name":"ExplicitOff","enabled":false}`))
	if err != nil {
		t.Fatal(err)
	}
	if pOff.(store.Pipeline).Enabled {
		t.Fatal("expected explicit enabled=false preserved")
	}
	tgAny, err := srv.Bus.Call(context.Background(), human, "tg.channels.upsert", json.RawMessage(`{"chatRef":"@demo_ch"}`))
	if err != nil {
		t.Fatal(err)
	}
	tgMap := tgAny.(map[string]any)
	if !tgMap["channel"].(store.TGSourceChannel).Enabled {
		t.Fatal("expected tg.channels.upsert default enabled=true")
	}

	// 2. sub.bind_source rejects unsupported sourceType.
	_, _ = db.SaveSubscription(store.Subscription{ID: "s_enum", Title: "E", MediaType: "tv", PrimaryStorageID: "local-default", PrimaryDstPath: "/", Status: "airing"})
	if _, err := srv.Bus.Call(context.Background(), human, "sub.bind_source", json.RawMessage(`{"subscriptionId":"s_enum","sourceType":"hgeme_detail","sourceUrl":"https://hgeme.example/1"}`)); err == nil {
		t.Fatal("expected sub.bind_source to reject hgeme_detail")
	}

	// 3. offline_add rejects file:// and .. traversal.
	if _, err := srv.execStorageOfflineAdd(context.Background(), offlineAddReq{StorageID: "local-default", URL: "file:///etc/passwd", DstDirRel: "/"}); err == nil {
		t.Fatal("expected offline_add to reject file://")
	}
	if _, err := srv.execStorageOfflineAdd(context.Background(), offlineAddReq{StorageID: "local-default", URL: "https://example.com/a.mkv", DstDirRel: "../evil"}); err == nil {
		t.Fatal("expected offline_add to reject .. dstDirRel")
	}

	// 4. library.audit & cleanup.execute reject invalid JSON types instead of swallowing errors.
	if _, err := srv.Bus.Call(context.Background(), human, "library.audit", json.RawMessage(`{"dir":123}`)); err == nil {
		t.Fatal("expected library.audit to reject non-string dir")
	}
	if _, err := srv.Bus.Call(context.Background(), human, "cleanup.execute", json.RawMessage(`{"ids":"bad"}`)); err == nil {
		t.Fatal("expected cleanup.execute to reject invalid ids")
	}

	// 5. AI sub.defaults.save merges by mediaType without wiping existing movie defaults.
	if _, err := db.SaveStorage(store.Storage{
		ID: "st_pan123_def", Name: "测试123云盘", DriverType: "pan123", Enabled: true, Config: store.StorageConfig{},
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveDefaultSubscribeConfigs(map[string]store.DefaultSubscribeConfig{
		"movie": {PrimaryStorageID: "st_pan123_def", PrimaryDstPath: "/movies"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.Bus.Call(context.Background(), aiCfg, "sub.defaults.save", json.RawMessage(`{"tv":{"primaryStorageId":"st_pan123_def","primaryDstPath":"/tv"}}`)); err != nil {
		t.Fatalf("AI sub.defaults.save failed: %v", err)
	}
	defs, _ := db.GetDefaultSubscribeConfigs()
	if defs["movie"].PrimaryDstPath != "/movies" || defs["tv"].PrimaryDstPath != "/tv" {
		t.Fatalf("expected movie default preserved alongside tv, got %+v", defs)
	}

	// 6. Headless backup.restore does not spin up MediaWarp proxy listener.
	mw := store.DefaultMediaWarpSettings()
	mw.ProxyEnabled = true
	mw.ProxyPort = 18997
	mw.ProxyUpstream = "http://127.0.0.1:18998"
	_ = db.SaveMediaWarpSettings(mw)
	snap, err := engine.CreateBackup(db, filepath.Join(dir, "backups"), AppVersion, "hl")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.Bus.Call(context.Background(), human, "backup.restore", json.RawMessage(`{"id":"`+snap.ID+`"}`)); err != nil {
		t.Fatalf("headless backup.restore failed: %v", err)
	}
	if srv.MediaWarp.Stats().ProxyRunning {
		t.Fatal("headless backup.restore must NOT start MediaWarp proxy")
	}

	// 7. rapid_export enforces local byte budget.
	origBudget := rapidExportLocalMaxBytes
	rapidExportLocalMaxBytes = 10
	defer func() { rapidExportLocalMaxBytes = origBudget }()
	bigDir := filepath.Join(dir, "big")
	_ = os.MkdirAll(bigDir, 0o755)
	_ = os.WriteFile(filepath.Join(bigDir, "f1.mkv"), []byte("123456"), 0o644)
	_ = os.WriteFile(filepath.Join(bigDir, "f2.mkv"), []byte("123456"), 0o644)
	_, _ = db.SaveStorage(store.Storage{ID: "st_big", Name: "st-big", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: bigDir}})
	expRes, err := srv.execStorageRapidExport(context.Background(), rapidExportReq{StorageID: "st_big", DirPath: "/"})
	if err != nil {
		t.Fatalf("rapid_export failed: %v", err)
	}
	if exc, _ := expRes["hashBudgetExceeded"].(bool); !exc {
		t.Fatalf("expected hashBudgetExceeded=true when total bytes exceed budget, got %+v", expRes)
	}
	if cnt, _ := expRes["count"].(int); cnt != 1 {
		t.Fatalf("expected only 1 file hashed within 10-byte budget, got %d", cnt)
	}
}
