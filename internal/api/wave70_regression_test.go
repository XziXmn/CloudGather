package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/bus"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWave70AIGuardOmittedKeyPreservationAndMCPReadRedaction(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "w70_api.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	srv := NewServerWithOptions(db, dir, nil, true)
	defer func() {
		srv.BeginShutdown()
		if srv.WebhookDisp != nil {
			srv.WebhookDisp.Stop()
		}
		if srv.Scheduler != nil {
			srv.Scheduler.Stop()
		}
		if srv.SubEngine != nil {
			srv.SubEngine.StopWithContext(context.Background())
		}
		if srv.MediaWarp != nil {
			srv.MediaWarp.Shutdown(context.Background())
		}
		if srv.Runner != nil {
			srv.Runner.Shutdown(context.Background())
		}
	}()

	// 1. preserveProtectedKeysForAI keeps omitted baseUrl / allow_upload / host.
	cur := map[string]any{"debounce": 5}
	prev := map[string]any{"baseUrl": "https://a.example.com", "host": "http://127.0.0.1:8080", "allow_upload": true}
	preserveProtectedKeysForAI(cur, prev, true)
	if cur["baseUrl"] != "https://a.example.com" || cur["host"] != "http://127.0.0.1:8080" || cur["allow_upload"] != true {
		t.Fatalf("expected omitted protected keys preserved, got %+v", cur)
	}

	// 2. AI storage.list & backup.list redact host paths / mountFile / username.
	mediaDir := t.TempDir()
	st, err := db.SaveStorage(store.Storage{
		ID:         "loc_w70",
		Name:       "Loc",
		DriverType: "local",
		Enabled:    true,
		Config:     store.StorageConfig{RootPath: mediaDir, MountFile: ".mounted", Username: "admin"},
	})
	if err != nil {
		t.Fatal(err)
	}
	aiPrincipal := bus.Principal{ID: "ai1", Name: "AI", Kind: "ai", Perms: []string{bus.PermRead, bus.PermClean, bus.PermConfig}}
	res, err := srv.Bus.Call(context.Background(), aiPrincipal, "storage.list", json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	rawList, _ := json.Marshal(res)
	if strings.Contains(string(rawList), mediaDir) || strings.Contains(string(rawList), ".mounted") {
		t.Fatalf("expected AI storage.list to redact rootPath/mountFile, got %s", string(rawList))
	}

	// 3. AI metadata.nfo_patch forces respectLocks=true even when caller passes false.
	lockedPath := filepath.Join(mediaDir, "locked.nfo")
	if err := os.WriteFile(lockedPath, []byte(`<movie><title>Keep</title><lockdata>true</lockdata></movie>`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.Bus.Call(context.Background(), aiPrincipal, "metadata.nfo_patch", json.RawMessage(`{"storageId":"`+st.ID+`","path":"/locked.nfo","fields":{"title":"Hacked"},"respectLocks":false}`)); err == nil {
		t.Fatal("expected AI metadata.nfo_patch to enforce respectLocks=true even when false is passed")
	}
}

func TestWave70IngestTGRateLimitAndListDirCachedCancelAndWebhookEvict(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "w70_sec.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	sys, _ := db.GetSystemSettings()
	sys.TgIngestSecret = "real-secret-123"
	if err := db.SaveSystemSettings(sys); err != nil {
		t.Fatal(err)
	}
	srv := NewServerWithOptions(db, dir, nil, true)
	defer func() {
		srv.BeginShutdown()
		if srv.WebhookDisp != nil {
			srv.WebhookDisp.Stop()
		}
		if srv.Scheduler != nil {
			srv.Scheduler.Stop()
		}
		if srv.SubEngine != nil {
			srv.SubEngine.StopWithContext(context.Background())
		}
		if srv.MediaWarp != nil {
			srv.MediaWarp.Shutdown(context.Background())
		}
		if srv.Runner != nil {
			srv.Runner.Shutdown(context.Background())
		}
	}()

	// 1. /api/v2/subscriptions/ingest/tg rejects oversized text (>64KB) and rate-limits bad secrets.
	bigBody, _ := json.Marshal(map[string]string{"text": strings.Repeat("a", 70*1024)})
	req := httptest.NewRequest(http.MethodPost, "/api/v2/subscriptions/ingest/tg", bytes.NewReader(bigBody))
	req.Header.Set("X-Ingest-Secret", "real-secret-123")
	rec := httptest.NewRecorder()
	srv.handleSubscriptionIngestTG(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for >64KB ingest text, got %d (%s)", rec.Code, rec.Body.String())
	}

	for i := 0; i < webhookAuthFailMax; i++ {
		badReq := httptest.NewRequest(http.MethodPost, "/api/v2/subscriptions/ingest/tg", bytes.NewReader([]byte(`{"text":"hi"}`)))
		badReq.RemoteAddr = "203.0.113.5:1234"
		badReq.Header.Set("X-Ingest-Secret", "wrong")
		badRec := httptest.NewRecorder()
		srv.handleSubscriptionIngestTG(badRec, badReq)
		if badRec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 on bad secret attempt %d, got %d", i, badRec.Code)
		}
	}
	limReq := httptest.NewRequest(http.MethodPost, "/api/v2/subscriptions/ingest/tg", bytes.NewReader([]byte(`{"text":"hi"}`)))
	limReq.RemoteAddr = "203.0.113.5:1234"
	limReq.Header.Set("X-Ingest-Secret", "wrong")
	limRec := httptest.NewRecorder()
	srv.handleSubscriptionIngestTG(limRec, limReq)
	if limRec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 after max bad ingest attempts, got %d", limRec.Code)
	}

	// 2. recordWebhookAuthFail stays bounded even when all 1024 slots are saturated with banned IPs.
	now := time.Now()
	srv.whFailMu.Lock()
	srv.whFails = make(map[string][]time.Time, webhookAuthFailMaxIPs)
	for i := 0; i < webhookAuthFailMaxIPs; i++ {
		times := make([]time.Time, webhookAuthFailMax)
		for j := range times {
			times[j] = now.Add(-time.Duration(i) * time.Millisecond)
		}
		srv.whFails["198.51.100."+string(rune('a'+(i%26)))+"."+string(rune('0'+(i/26)%10))+string(rune('0'+(i/260)%10))] = times
	}
	srv.whFailMu.Unlock()
	srv.recordWebhookAuthFail("203.0.113.99", now)
	srv.whFailMu.Lock()
	whLen := len(srv.whFails)
	srv.whFailMu.Unlock()
	if whLen > webhookAuthFailMaxIPs {
		t.Fatalf("expected whFails bounded <= %d, got %d", webhookAuthFailMaxIPs, whLen)
	}

	// 3. listDirCached leader cancels promptly when caller ctx is canceled.
	blockCh := make(chan struct{})
	hangSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-blockCh:
		case <-r.Context().Done():
		}
	}))
	defer func() {
		close(blockCh)
		hangSrv.Close()
	}()
	if _, serr := db.SaveStorage(store.Storage{
		ID: "st_block", Name: "Hang", DriverType: "openlist", Enabled: true,
		Config: store.StorageConfig{Host: hangSrv.URL, Token: "t", RootPath: "/"},
	}); serr != nil {
		t.Fatal(serr)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	_, err = srv.listDirCached(ctx, "st_block", "/", false)
	if err == nil {
		t.Fatal("expected context canceled error from listDirCached leader")
	}
}
