package api

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestNight7SSEHundredConcurrentAndShutdownZeroLeak(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "sse.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	srv := NewServer(db, dir, nil)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	tr := &http.Transport{
		MaxIdleConnsPerHost: 150,
		MaxConnsPerHost:     150,
	}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr}

	const nClients = 100
	ready := make(chan struct{}, nClients)
	var wg sync.WaitGroup
	errs := make(chan error, nClients)
	baseG := runtime.NumGoroutine()

	for i := 0; i < nClients; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			resp, rerr := client.Get(ts.URL + "/api/v2/events")
			if rerr != nil {
				errs <- fmt.Errorf("client %d connect: %w", idx, rerr)
				return
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				errs <- fmt.Errorf("client %d status=%d", idx, resp.StatusCode)
				return
			}
			ready <- struct{}{}
			sc := bufio.NewScanner(resp.Body)
			for sc.Scan() {
				// Drain events until EOF caused by BeginShutdown.
			}
		}(i)
	}

	// Wait until all 100 SSE clients are connected and subscribed.
	for i := 0; i < nClients; i++ {
		select {
		case <-ready:
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for SSE client %d to connect", i)
		}
	}
	// Give handlers a moment to register into sseSubs.
	deadlineSub := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadlineSub) {
		srv.sseMu.Lock()
		cnt := len(srv.sseSubs)
		srv.sseMu.Unlock()
		if cnt == nClients {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Broadcast 50 events concurrently while 100 SSE readers are active.
	var bwg sync.WaitGroup
	for i := 0; i < 50; i++ {
		bwg.Add(1)
		go func(n int) {
			defer bwg.Done()
			srv.Broadcast("ping", map[string]any{"n": n})
		}(i)
	}
	bwg.Wait()

	// Measure BeginShutdown disconnect latency.
	shutStart := time.Now()
	srv.BeginShutdown()
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatalf("SSE clients did not exit promptly after BeginShutdown")
	}
	shutDur := time.Since(shutStart)
	if shutDur >= time.Second {
		t.Fatalf("expected BeginShutdown to disconnect 100 SSE clients in <1s, took %v", shutDur)
	}
	close(errs)
	for e := range errs {
		t.Fatalf("SSE client error: %v", e)
	}
	srv.sseMu.Lock()
	leftover := len(srv.sseSubs)
	srv.sseMu.Unlock()
	if leftover != 0 {
		t.Fatalf("expected 0 leftover sseSubs, got %d", leftover)
	}
	tr.CloseIdleConnections()
	ts.Close()

	deadlineG := time.Now().Add(1500 * time.Millisecond)
	for {
		runtime.GC()
		if runtime.NumGoroutine() <= baseG+10 {
			break
		}
		if time.Now().After(deadlineG) {
			t.Fatalf("goroutine leak after SSE shutdown: base=%d after=%d", baseG, runtime.NumGoroutine())
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Logf("100 concurrent SSE clients disconnected in %v (subs=0)", shutDur)
}

func TestNight7APIEndpointsFullCoverage(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cov.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	srv := NewServer(db, dir, nil)
	h := srv.Handler()

	doReq := func(method, path string, body string) *httptest.ResponseRecorder {
		var r *http.Request
		if body != "" {
			r = httptest.NewRequest(method, path, strings.NewReader(body))
			r.Header.Set("Content-Type", "application/json")
		} else {
			r = httptest.NewRequest(method, path, nil)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}

	// Bootstrap & auth/me
	if rec := doReq(http.MethodGet, "/api/v2/bootstrap", ""); rec.Code != 200 {
		t.Fatalf("bootstrap failed: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodGet, "/api/v2/auth/me", ""); rec.Code != 200 {
		t.Fatalf("auth/me failed: %d %s", rec.Code, rec.Body.String())
	}

	// Storage CRUD + test (keep storage root outside DataDir to satisfy clear-output safety guard)
	stRoot := t.TempDir()
	stBody, _ := json.Marshal(map[string]any{"id": "st_cov", "name": "覆盖率盘", "type": "local", "enabled": true, "config": map[string]any{"root_path": stRoot}})
	if rec := doReq(http.MethodPost, "/api/v2/storages", string(stBody)); rec.Code != 200 {
		t.Fatalf("save storage failed: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodGet, "/api/v2/storages", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), "st_cov") {
		t.Fatalf("list storages failed: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPost, "/api/v2/storages/st_cov/test", ""); rec.Code != 200 {
		t.Fatalf("test storage failed: %d %s", rec.Code, rec.Body.String())
	}

	// FS lifecycle: mkdir -> list -> strm-url -> rename -> rename-preview -> rename-apply -> move -> remove
	if rec := doReq(http.MethodPost, "/api/v2/fs/mkdir", `{"storageId":"st_cov","path":"/Shows"}`); rec.Code != 200 {
		t.Fatalf("mkdir failed: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPost, "/api/v2/fs/mkdir", `{"storageId":"st_cov","path":"/Archive"}`); rec.Code != 200 {
		t.Fatalf("mkdir Archive failed: %d %s", rec.Code, rec.Body.String())
	}
	_ = os.WriteFile(filepath.Join(stRoot, "Shows", "Dune.2024.1080p.mkv"), []byte("v"), 0o644)
	if rec := doReq(http.MethodGet, "/api/v2/fs/list?storageId=st_cov&path=/Shows", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), "Dune.2024.1080p.mkv") {
		t.Fatalf("fs/list failed: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodGet, "/api/v2/fs/strm-url?storageId=st_cov&path=/Shows/Dune.2024.1080p.mkv&format=path", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), "/play/path/st_cov") {
		t.Fatalf("fs/strm-url failed: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPost, "/api/v2/fs/rename", `{"storageId":"st_cov","path":"/Shows/Dune.2024.1080p.mkv","newName":"Dune.Part.One.2024.mkv"}`); rec.Code != 200 {
		t.Fatalf("fs/rename failed: %d %s", rec.Code, rec.Body.String())
	}
	pvBody := `{"storageId":"st_cov","dirPath":"/Shows","mode":"seq","seqPrefix":"EP","seqStart":1,"seqStep":1,"seqPad":2,"files":[{"id":"1","name":"Dune.Part.One.2024.mkv","path":"/Shows/Dune.Part.One.2024.mkv"}]}`
	if rec := doReq(http.MethodPost, "/api/v2/fs/rename-preview", pvBody); rec.Code != 200 || !strings.Contains(rec.Body.String(), "EP01.mkv") {
		t.Fatalf("rename-preview failed: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPost, "/api/v2/fs/rename-apply", pvBody); rec.Code != 200 {
		t.Fatalf("rename-apply failed: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPost, "/api/v2/fs/move", `{"storageId":"st_cov","paths":["/Shows/EP01.mkv"],"dstDir":"/Archive"}`); rec.Code != 200 {
		t.Fatalf("fs/move failed: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPost, "/api/v2/fs/remove", `{"storageId":"st_cov","paths":["/Archive/EP01.mkv"]}`); rec.Code != 200 {
		t.Fatalf("fs/remove failed: %d %s", rec.Code, rec.Body.String())
	}

	// Pipeline clear-output
	outDir := filepath.Join(stRoot, "out_clear")
	_ = os.MkdirAll(outDir, 0o755)
	_ = os.WriteFile(filepath.Join(outDir, "a.strm"), []byte("x"), 0o644)
	if _, err := db.SavePipeline(store.Pipeline{ID: "p_clr", Name: "ClearMe", Steps: []string{"strm"}, Enabled: true, SrcStorage: "st_cov", SrcPath: "/", DstStorage: "st_cov", DstPath: "/out_clear"}); err != nil {
		t.Fatal(err)
	}
	if rec := doReq(http.MethodPost, "/api/v2/pipelines/p_clr/clear-output", ""); rec.Code != 200 {
		t.Fatalf("clear-output failed: %d %s", rec.Code, rec.Body.String())
	}

	// MCP clients CRUD
	rec := doReq(http.MethodPost, "/api/v2/mcp/clients", `{"name":"CovBot","perms":["read"]}`)
	if rec.Code != 200 {
		t.Fatalf("create mcp client failed: %d %s", rec.Code, rec.Body.String())
	}
	var mcResp struct {
		Client store.McpClient `json:"client"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &mcResp)
	if r2 := doReq(http.MethodGet, "/api/v2/mcp/clients", ""); r2.Code != 200 {
		t.Fatalf("list mcp clients failed: %d", r2.Code)
	}
	if r3 := doReq(http.MethodDelete, "/api/v2/mcp/clients/"+mcResp.Client.ID, ""); r3.Code != 200 {
		t.Fatalf("delete mcp client failed: %d", r3.Code)
	}

	// Webhook reset + Logs clear + Cleanup dismiss
	if rec := doReq(http.MethodPost, "/api/v2/webhook/reset", ""); rec.Code != 200 {
		t.Fatalf("webhook reset failed: %d", rec.Code)
	}
	if rec := doReq(http.MethodDelete, "/api/v2/logs", ""); rec.Code != 200 {
		t.Fatalf("logs clear failed: %d", rec.Code)
	}
	cid, _ := db.EnqueueCleanup(store.CleanupItem{TaskID: "p_clr", Task: "ClearMe", File: filepath.Join(stRoot, "gone.mkv"), Status: "ready"})
	if rec := doReq(http.MethodPost, "/api/v2/cleanup/dismiss", fmt.Sprintf(`{"id":%d}`, cid)); rec.Code != 200 {
		t.Fatalf("cleanup dismiss failed: %d %s", rec.Code, rec.Body.String())
	}

	// Backups create -> verify -> restore
	brec := doReq(http.MethodPost, "/api/v2/backups", `{"note":"cov"}`)
	if brec.Code != 200 {
		t.Fatalf("backup create failed: %d %s", brec.Code, brec.Body.String())
	}
	var bk store.BackupSnapshot
	_ = json.Unmarshal(brec.Body.Bytes(), &bk)
	if vrec := doReq(http.MethodGet, "/api/v2/backups/verify?id="+bk.ID, ""); vrec.Code != 200 || !strings.Contains(vrec.Body.String(), `"ok":true`) {
		t.Fatalf("backup verify failed: %d %s", vrec.Code, vrec.Body.String())
	}
	if rrec := doReq(http.MethodPost, "/api/v2/backups/restore", fmt.Sprintf(`{"id":%q}`, bk.ID)); rrec.Code != 200 {
		t.Fatalf("backup restore failed: %d %s", rrec.Code, rrec.Body.String())
	}

	// Migrate traversal blocked
	if mrec := doReq(http.MethodGet, "/api/v2/migrate/preview?from=../../etc", ""); mrec.Code == 200 {
		t.Fatalf("expected migrate traversal rejected, got 200 %s", mrec.Body.String())
	}
	if mrec := doReq(http.MethodPost, "/api/v2/migrate/apply", `{"from":"../../etc"}`); mrec.Code == 200 {
		t.Fatalf("expected migrate apply traversal rejected, got 200")
	}

	// QR auth start & poll
	qrec := doReq(http.MethodPost, "/api/v2/storages/auth/qr", `{"driverType":"pan123_oauth","name":"QRTest"}`)
	if qrec.Code != 200 {
		t.Fatalf("qr start failed: %d %s", qrec.Code, qrec.Body.String())
	}
	var qr struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(qrec.Body.Bytes(), &qr)
	if prec := doReq(http.MethodGet, "/api/v2/storages/auth/qr/"+qr.ID, ""); prec.Code != 200 {
		t.Fatalf("qr poll failed: %d %s", prec.Code, prec.Body.String())
	}

	// Delete storage while referenced by p_clr must be rejected; after deleting p_clr it succeeds.
	if drec := doReq(http.MethodDelete, "/api/v2/storages/st_cov", ""); drec.Code == 200 {
		t.Fatalf("expected referenced storage delete rejected, got 200 %s", drec.Body.String())
	}
	if err := db.DeletePipeline("p_clr"); err != nil {
		t.Fatal(err)
	}
	if drec := doReq(http.MethodDelete, "/api/v2/storages/st_cov", ""); drec.Code != 200 {
		t.Fatalf("delete storage failed: %d %s", drec.Code, drec.Body.String())
	}
	if !hasDotDotSegment("/a/../b") || hasDotDotSegment("/a/b..c/d") {
		t.Fatalf("hasDotDotSegment behaved unexpectedly")
	}
	if cacheScopeLabel("image") == "" || cacheScopeLabel("subtitle") == "" || cacheScopeLabel("all") == "" {
		t.Fatalf("cacheScopeLabel returned empty")
	}

	// Metadata secret redaction + cache clear endpoint & Bus op
	if rec := doReq(http.MethodPut, "/api/v2/settings", `{"fanartApiKey":"fa_secret_999","metaAiApiKey":"ai_secret_888"}`); rec.Code != 200 || strings.Contains(rec.Body.String(), "fa_secret_999") || strings.Contains(rec.Body.String(), "ai_secret_888") {
		t.Fatalf("settings PUT leaked new metadata secrets: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodGet, "/api/v2/bootstrap", ""); rec.Code != 200 || strings.Contains(rec.Body.String(), "fa_secret_999") || strings.Contains(rec.Body.String(), "ai_secret_888") || !strings.Contains(rec.Body.String(), `"hasFanartKey":true`) || !strings.Contains(rec.Body.String(), `"hasMetaAiKey":true`) {
		t.Fatalf("bootstrap leaked secrets or missing flags: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodGet, "/api/v2/settings", ""); rec.Code != 200 || strings.Contains(rec.Body.String(), "fa_secret_999") || strings.Contains(rec.Body.String(), "ai_secret_888") {
		t.Fatalf("settings GET leaked new metadata secrets: %d %s", rec.Code, rec.Body.String())
	}
	_ = db.SetMetadataCache("k_test", "tmdb", `{"ok":true}`, time.Hour)
	if rec := doReq(http.MethodGet, "/api/v2/metadata/cache/clear", ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 for GET metadata cache clear, got %d", rec.Code)
	}
	if rec := doReq(http.MethodPost, "/api/v2/metadata/cache/clear", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"cleared":1`) {
		t.Fatalf("metadata cache clear failed: %d %s", rec.Code, rec.Body.String())
	}
	_ = bytes.Buffer{}
}
