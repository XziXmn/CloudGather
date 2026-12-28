package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

type cancelAwareReader struct {
	reads atomic.Int32
}

func (c *cancelAwareReader) Read(p []byte) (int, error) {
	c.reads.Add(1)
	if len(p) > 0 {
		p[0] = 'x'
		return 1, nil
	}
	return 0, nil
}

func TestWaveL2RapidExportLimitsCancelAndImportTraversalSanitize(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if err := os.WriteFile(filepath.Join(dir, "a.mkv"), []byte("abcd"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _ = db.SaveStorage(store.Storage{
		ID:         "local_r",
		Name:       "local-r",
		DriverType: "local",
		Enabled:    true,
		Config:     store.StorageConfig{RootPath: dir},
	})

	srv := NewServer(db, dir, nil)

	// 1. >500 paths must be rejected.
	tooMany := make([]string, 501)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("/f_%d.mkv", i)
	}
	if _, err := srv.execStorageRapidExport(context.Background(), rapidExportReq{StorageID: "local_r", Paths: tooMany}); err == nil {
		t.Fatal("expected rapid_export to reject 501 paths")
	}

	// 2. Canceled ctx interrupts CalculateFileHashesContext immediately.
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	rd := &cancelAwareReader{}
	if _, _, herr := storage.CalculateFileHashesContext(cctx, rd, 1024); !errors.Is(herr, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", herr)
	}
	if rd.reads.Load() != 0 {
		t.Fatalf("expected 0 reads after immediate cancel, got %d", rd.reads.Load())
	}

	// 3. Canceled ctx aborts execStorageRapidExport cleanly.
	if _, err := srv.execStorageRapidExport(cctx, rapidExportReq{StorageID: "local_r", Paths: []string{"/a.mkv"}}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected rapid_export cancel error, got %v", err)
	}

	// 4. rapid_import rejects .. path traversal and sanitizes driver errors.
	var rapidCalls atomic.Int32
	mockGY := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/nd.bizuserres.s/v1/get_res_center_token":
			rapidCalls.Add(1)
			http.Error(w, "upstream fail https://evil.example/api?token=secret_xyz", http.StatusBadGateway)
		case "/nd.bizuserres.s/v1/file/create_dir", "/nd.bizuserres.s/v1/file/create_folder", "/userres/v1/file/create_folder":
			_, _ = w.Write([]byte(`{"code":0,"msg":"success","data":{"fileId":"dir_ok"}}`))
		default:
			_, _ = w.Write([]byte(`{"code":0,"msg":"success","data":{"total":0,"list":[]}}`))
		}
	}))
	defer mockGY.Close()

	_, _ = db.SaveStorage(store.Storage{
		ID:         "gy_imp",
		Name:       "gy-imp",
		DriverType: "guangya",
		Enabled:    true,
		Config: store.StorageConfig{
			Token: "tok",
			Extra: map[string]any{"auth_mode": "api_full", "api_base": mockGY.URL},
		},
	})

	manifestJSON := `{"format":"cirro","version":1,"files":[
		{"path":"../../escape/evil.mkv","name":"evil.mkv","size":100,"md5":"0123456789abcdef0123456789abcdef"},
		{"path":"ok/good.mkv","name":"good.mkv","size":100,"md5":"fedcba9876543210fedcba9876543210"}
	]}`
	res, err := srv.execStorageRapidImport(context.Background(), rapidImportReq{
		StorageID: "gy_imp",
		DstDirRel: "/target",
		Manifest:  manifestJSON,
	})
	if err != nil {
		t.Fatalf("execStorageRapidImport unexpected error: %v", err)
	}
	rawRes, _ := json.Marshal(res)
	if strings.Contains(string(rawRes), "secret_xyz") {
		t.Fatalf("expected secret token redacted in rapid_import error, got: %s", string(rawRes))
	}
	if rapidCalls.Load() != 1 {
		t.Fatalf("expected exactly 1 CheckRapidUpload call (traversal item skipped), got %d (res=%s)", rapidCalls.Load(), string(rawRes))
	}
	if !strings.Contains(string(rawRes), "非法穿越段") {
		t.Fatalf("expected traversal rejection error in results, got: %s", string(rawRes))
	}
}

func TestWaveL2WebhookBackpressureCD2LimitAndManagedRefresh(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	sys, _ := db.GetSystemSettings()
	sys.WebhookToken = "wh_tok_l2"
	sys.Cd2Enabled = true
	sys.Cd2Mappings = nil
	if err := db.SaveSystemSettings(sys); err != nil {
		t.Fatal(err)
	}
	_, _ = db.SaveStorage(store.Storage{
		ID:         "local_wh",
		Name:       "local-wh",
		DriverType: "local",
		Enabled:    true,
		Config:     store.StorageConfig{RootPath: dir},
	})
	_, _ = db.SavePipeline(store.Pipeline{
		ID:         "p_wh",
		Name:       "wh-task",
		Steps:      []string{"strm"},
		Enabled:    true,
		SrcStorage: "local_wh",
		SrcPath:    "/",
		DstStorage: "local_wh",
		DstPath:    "/out",
	})

	srv := NewServer(db, dir, nil)

	// 1. CD2 batch >128 items is truncated & deduplicated.
	items := make([]map[string]any, 0, 300)
	for i := 0; i < 300; i++ {
		items = append(items, map[string]any{
			"is_dir":           false,
			"destination_file": fmt.Sprintf("/media/show_%d/ep.mkv", i%10),
		})
	}
	rawItems, _ := json.Marshal(items)
	cd2Body, _ := json.Marshal(map[string]any{
		"event_category": "file_notify",
		"delay":          60,
		"data":           json.RawMessage(rawItems),
	})
	reqCD2 := httptest.NewRequest(http.MethodPost, "/webhook/wh_tok_l2/file_notify", bytes.NewReader(cd2Body))
	wCD2 := httptest.NewRecorder()
	srv.handleWebhook(wCD2, reqCD2)
	if wCD2.Code != http.StatusOK || !strings.Contains(wCD2.Body.String(), `"truncated":true`) {
		t.Fatalf("expected CD2 200 with truncated=true, got %d %s", wCD2.Code, wCD2.Body.String())
	}
	srv.WebhookDisp.mu.Lock()
	timerCnt := len(srv.WebhookDisp.timers)
	srv.WebhookDisp.mu.Unlock()
	if timerCnt > 10 {
		t.Fatalf("expected CD2 deduplicated timers <= 10, got %d", timerCnt)
	}

	// 2. Fill pending timers to cap -> next webhook must return 429 & accepted:false.
	for i := 0; i < maxPendingWebhookTimers; i++ {
		srv.WebhookDisp.Schedule("p_wh", "webhook", fmt.Sprintf("fill_%d", i), 60, 0, nil)
	}
	fullBody := []byte(`{"pipelineId":"p_wh","subpath":"overflow_item","delay":60}`)
	reqFull := httptest.NewRequest(http.MethodPost, "/webhook/wh_tok_l2", bytes.NewReader(fullBody))
	wFull := httptest.NewRecorder()
	srv.handleWebhook(wFull, reqFull)
	if wFull.Code != http.StatusTooManyRequests || !strings.Contains(wFull.Body.String(), `"accepted":false`) {
		t.Fatalf("expected 429 accepted:false when timer queue full, got %d %s", wFull.Code, wFull.Body.String())
	}

	// 3. SubmitRefresh is tracked by Stop().
	var refreshDone atomic.Bool
	if !srv.WebhookDisp.SubmitRefresh(func(ctx context.Context) {
		select {
		case <-time.After(60 * time.Millisecond):
		case <-ctx.Done():
		}
		refreshDone.Store(true)
	}) {
		t.Fatal("expected SubmitRefresh accepted before Stop")
	}
	srv.WebhookDisp.Stop()
	if !refreshDone.Load() {
		t.Fatal("expected WebhookDispatcher.Stop() to wait for SubmitRefresh")
	}

	// 4. After Stop() -> webhook returns 503 accepted:false.
	reqStop := httptest.NewRequest(http.MethodPost, "/webhook/wh_tok_l2", bytes.NewReader(fullBody))
	wStop := httptest.NewRecorder()
	srv.handleWebhook(wStop, reqStop)
	if wStop.Code != http.StatusServiceUnavailable || !strings.Contains(wStop.Body.String(), `"accepted":false`) {
		t.Fatalf("expected 503 accepted:false after Stop, got %d %s", wStop.Code, wStop.Body.String())
	}
}

func TestWaveL2SSESlowConsumerPreservesCriticalAndResync(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	srv := NewServer(db, dir, nil)
	handler := srv.Handler()

	// 1. POST to /api/v2/events and /api/v2/diagnostics must return 405.
	for _, p := range []string{"/api/v2/events", "/api/v2/diagnostics"} {
		req := httptest.NewRequest(http.MethodPost, p, nil)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != http.StatusMethodNotAllowed {
			t.Fatalf("expected 405 for POST %s, got %d", p, w.Code)
		}
	}

	// 2a. Deterministic unit check: full 32-slot buffer evicts oldest log for critical pipeline event and sets dropped=true.
	detSub := &sseSubscriber{ch: make(chan string, 32)}
	srv.sseMu.Lock()
	srv.sseSubs[detSub] = struct{}{}
	srv.sseMu.Unlock()
	for i := 0; i < 40; i++ {
		srv.Broadcast("log", map[string]any{"message": fmt.Sprintf("flood-%d", i)})
	}
	srv.Broadcast("pipeline", map[string]any{"id": "p1", "status": "idle"})
	srv.sseMu.Lock()
	delete(srv.sseSubs, detSub)
	srv.sseMu.Unlock()
	if !detSub.dropped.Load() {
		t.Fatal("expected dropped=true after overflowing 32-slot SSE buffer")
	}
	foundCritical := false
	for len(detSub.ch) > 0 {
		msg := <-detSub.ch
		if strings.Contains(msg, "event: pipeline") && strings.Contains(msg, `"status":"idle"`) {
			foundCritical = true
		}
	}
	if !foundCritical {
		t.Fatal("expected critical pipeline idle event retained after evicting oldest buffered message")
	}

	// 2b. End-to-end SSE stream emits event: resync when dropped flag is set.
	ts := httptest.NewServer(http.HandlerFunc(srv.handleSSE))
	defer ts.Close()
	defer srv.BeginShutdown()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("connect sse: %v", err)
	}
	defer resp.Body.Close()

	sc := bufio.NewScanner(resp.Body)
	// Consume initial ready event before marking subscriber as dropped.
	for sc.Scan() {
		if sc.Text() == "" {
			break
		}
	}
	srv.sseMu.Lock()
	for sub := range srv.sseSubs {
		sub.dropped.Store(true)
		sub.droppedCount.Store(5)
	}
	srv.sseMu.Unlock()
	srv.Broadcast("pipeline", map[string]any{"id": "p1", "status": "idle"})

	sawPipeline := false
	sawResync := false
	for sc.Scan() {
		line := sc.Text()
		if strings.Contains(line, `"status":"idle"`) {
			sawPipeline = true
		}
		if strings.HasPrefix(line, "event: resync") {
			sawResync = true
		}
		if sawPipeline && sawResync {
			break
		}
	}
	if !sawPipeline || !sawResync {
		t.Fatalf("expected both critical pipeline idle event and resync event, got sawPipeline=%v sawResync=%v", sawPipeline, sawResync)
	}
}
