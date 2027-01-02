package api

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/bus"
	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestMCPNewTools_SubCreateDefaults_OneShotStrm_PostJobs_MediawarpLogs(t *testing.T) {
	drv := newUnifiedIngestFakeDriver()
	const dt = "fake_mcp_unity_cloud"
	storage.RegisterDriverFactory(dt, 996, storage.DriverDescriptor{ID: dt, Name: "MCP测试盘"}, func(storage.DriverConfig) (storage.Driver, error) {
		return drv, nil
	}, func(storage.DriverConfig) storage.Capabilities {
		return drv.Capabilities()
	})

	srv, db, _ := newP5TestServer(t)
	if _, err := db.SaveStorage(store.Storage{ID: "st_mcp_c", Name: "云盘", DriverType: dt, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	strmDir := t.TempDir()
	if _, err := db.SaveStorage(store.Storage{
		ID:         "st_mcp_l",
		Name:       "STRM目录",
		DriverType: "local",
		RootPath:   strmDir,
		Config:     store.StorageConfig{RootPath: strmDir},
		Enabled:    true,
	}); err != nil {
		t.Fatal(err)
	}
	_ = db.SaveDefaultSubscribeConfigs(map[string]store.DefaultSubscribeConfig{
		"variety": {PrimaryStorageID: "st_mcp_c", PrimaryDstPath: "/nas/综艺", AutoMode: "auto"},
	})
	_ = db.SavePlugin("ext_scrape", false, map[string]any{})
	if srv.SubEngine != nil {
		srv.SubEngine.SetProviders() // Offline deterministic test.
	}

	admin := bus.Principal{Name: "ai-test", Kind: "ai", Perms: []string{bus.PermRead, bus.PermRun, bus.PermConfig, bus.PermClean}}

	// 1. sub.create omitting primaryStorageId/primaryDstPath inherits defaults and runs checkNow.
	resRaw, err := srv.Bus.Call(context.Background(), admin, "sub.create", json.RawMessage(`{"title":"喜人奇妙夜3","mediaType":"variety","seasonNum":3,"checkNow":true}`))
	if err != nil {
		t.Fatalf("sub.create with defaults+checkNow failed: %v", err)
	}
	resMap, ok := resRaw.(map[string]any)
	if !ok {
		t.Fatalf("unexpected sub.create response: %#v", resRaw)
	}
	createdSub, ok := resMap["subscription"].(store.Subscription)
	if !ok || createdSub.PrimaryStorageID != "st_mcp_c" || createdSub.PrimaryDstPath != "/nas/综艺" {
		t.Fatalf("expected defaults applied, got %+v", resMap["subscription"])
	}
	if _, hasSum := resMap["checkSummary"]; !hasSum {
		t.Fatalf("expected checkSummary returned when checkNow=true, got %+v", resMap)
	}

	// 2. strm.generate creates .strm directly without persisting any pipeline record.
	_ = drv.Mkdir(context.Background(), "/nas/综艺/喜人奇妙夜/Season 03")
	moviePath := "/nas/综艺/喜人奇妙夜/Season 03/喜人奇妙夜 - S03E01.mkv"
	drv.mu.Lock()
	drv.entries[moviePath] = storage.Entry{FileID: "vid1", Name: "喜人奇妙夜 - S03E01.mkv", Path: moviePath, Kind: "video", SizeByte: 4096}
	drv.mu.Unlock()
	strmRes, err := srv.Bus.Call(context.Background(), admin, "strm.generate", json.RawMessage(`{"storageId":"st_mcp_c","path":"/nas/综艺/喜人奇妙夜","outStorageId":"st_mcp_l","outPath":"/123盘/综艺/喜人奇妙夜","format":"direct"}`))
	if err != nil {
		t.Fatalf("strm.generate failed: %v", err)
	}
	smap := strmRes.(map[string]any)
	if smap["created"].(int) != 1 {
		t.Fatalf("expected 1 strm created, got %+v", smap)
	}
	if pls, _ := db.ListPipelines(); len(pls) != 0 {
		t.Fatalf("strm.generate must not create orphan pipelines, got %d", len(pls))
	}
	foundSTRM := false
	_ = filepath.Walk(strmDir, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() && strings.HasSuffix(p, ".strm") {
			foundSTRM = true
		}
		return nil
	})
	if !foundSTRM {
		t.Fatalf("expected .strm written under %s", strmDir)
	}

	// 3. storage.post_jobs & storage.post_job_get return tracked 5-step progress.
	job, err := db.CreateCloudOfflinePostJob(store.CloudOfflinePostJob{
		StorageID:    "st_mcp_c",
		RemoteTaskID: "share_save",
		Title:        "测试进度",
		TargetDir:    "/分享/_处理中/test_abc123",
		AutoOrganize: true,
		AutoScrape:   true,
		Status:       "completed",
		Progress:     100,
		ResultSummary: "已归档",
	})
	if err != nil {
		t.Fatal(err)
	}
	jobsRaw, err := srv.Bus.Call(context.Background(), admin, "storage.post_jobs", json.RawMessage(`{"storageId":"st_mcp_c"}`))
	if err != nil {
		t.Fatalf("storage.post_jobs failed: %v", err)
	}
	jb, _ := json.Marshal(jobsRaw)
	if !strings.Contains(string(jb), job.ID) {
		t.Fatalf("expected job %s in storage.post_jobs, got %s", job.ID, string(jb))
	}
	jobGetRaw, err := srv.Bus.Call(context.Background(), admin, "storage.post_job_get", json.RawMessage(`{"storageId":"st_mcp_c","jobId":"`+job.ID+`"}`))
	if err != nil {
		t.Fatalf("storage.post_job_get failed: %v", err)
	}
	jgb, _ := json.Marshal(jobGetRaw)
	if !strings.Contains(string(jgb), `"key":"identify"`) || !strings.Contains(string(jgb), `"key":"refresh"`) {
		t.Fatalf("expected 5-step progress in storage.post_job_get, got %s", string(jgb))
	}

	// 4. mediawarp.logs filters by kind and redacts sensitive query tokens.
	_, _ = db.AppendProxyLog(store.ProxyLogRecord{Level: "ok", Kind: "302", Method: "GET", Path: "/play/id/s1/f1?sig=supersecret123", Status: 302, Detail: "token=toksecret456"})
	_, _ = db.AppendProxyLog(store.ProxyLogRecord{Level: "ok", Kind: "proxy", Method: "GET", Path: "/emby/Items", Status: 200, Detail: "ok"})
	logsRaw, err := srv.Bus.Call(context.Background(), admin, "mediawarp.logs", json.RawMessage(`{"kind":"302","limit":10}`))
	if err != nil {
		t.Fatalf("mediawarp.logs failed: %v", err)
	}
	lb, _ := json.Marshal(logsRaw)
	if strings.Contains(string(lb), "supersecret123") || strings.Contains(string(lb), "toksecret456") {
		t.Fatalf("mediawarp.logs leaked secrets: %s", string(lb))
	}
	if !strings.Contains(string(lb), `"kind":"302"`) || strings.Contains(string(lb), `/emby/Items`) {
		t.Fatalf("expected only kind=302 logs, got %s", string(lb))
	}
}
