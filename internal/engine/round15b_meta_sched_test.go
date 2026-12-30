package engine

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestRound15B_IsCloudMetadataHost(t *testing.T) {
	blocked := []string{
		"169.254.169.254",
		"169.254.1.2",
		"100.100.100.200",
		"0.0.0.0",
		"0.1.2.3",
		"::",
		"fe80::1",
		"fe80::1%eth0",
		"fd00:ec2::254",
		"[fd00:ec2::254]",
		"::ffff:169.254.169.254",
		"metadata.google.internal",
		"metadata.google.internal.",
		"metadata.goog",
		"metadata.goog.",
		"metadata.azure.com",
		"metadata.azure.com.",
	}
	for _, h := range blocked {
		if !isCloudMetadataHost(h) {
			t.Fatalf("expected %q to be blocked as cloud metadata host", h)
		}
	}
	allowed := []string{
		"127.0.0.1",
		"::1",
		"192.168.31.233",
		"10.0.0.5",
		"api.openai.com",
	}
	for _, h := range allowed {
		if isCloudMetadataHost(h) {
			t.Fatalf("expected %q to be allowed", h)
		}
	}
}

func TestRound15B_NotifyFnosRefresh_MultiInstanceTokenIsolation(t *testing.T) {
	var mu sync.Mutex
	var gotAuth []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotAuth = append(gotAuth, r.Header.Get("Authorization"))
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	fnosPlugin := ResolvedPlugin{
		Enabled: true,
		Config: map[string]any{
			"host":     "http://127.0.0.1:9999",
			"token":    "global-stale-token",
			"debounce": 0,
		},
	}
	fb := store.MediaServer{
		ID:     "fnos-2",
		Type:   "fnos",
		Host:   srv.URL,
		APIKey: "instance-own-token",
	}
	if err := NotifyFnosRefresh(context.Background(), fnosPlugin, fb, "/movies"); err != nil {
		t.Fatalf("NotifyFnosRefresh failed: %v", err)
	}
	mu.Lock()
	firstAuth := append([]string(nil), gotAuth...)
	mu.Unlock()
	if len(firstAuth) != 1 || firstAuth[0] != "Bearer instance-own-token" {
		t.Fatalf("expected instance token, got %v", firstAuth)
	}

	// Instance with empty APIKey on different host must NOT inherit global token from another host.
	fbNoKey := store.MediaServer{
		ID:   "fnos-3",
		Type: "fnos",
		Host: srv.URL,
	}
	if err := NotifyFnosRefresh(context.Background(), fnosPlugin, fbNoKey, "/tv"); err != nil {
		t.Fatalf("NotifyFnosRefresh empty key failed: %v", err)
	}
	mu.Lock()
	secondAuth := append([]string(nil), gotAuth...)
	mu.Unlock()
	if len(secondAuth) != 2 || secondAuth[1] != "" {
		t.Fatalf("expected empty Authorization header for mismatched host, got %v", secondAuth)
	}
}

func TestRound15B_SchedulerReloadTimeoutKeepsCronCancel(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "sched.db")
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	s := NewScheduler(db, NewRunner(db, nil))
	s.started = true
	_, cronCancel := context.WithCancel(context.Background())
	s.cronCancel = cronCancel
	var wg sync.WaitGroup
	wg.Add(1)
	s.watchWG = &wg
	done := make(chan struct{})
	s.watchCancel = func() { /* intentionally hold wg past 3s timeout */ }

	err = s.Reload()
	if err == nil || !strings.Contains(err.Error(), "尚未排空") {
		wg.Done()
		t.Fatalf("expected drain timeout error, got %v", err)
	}

	s.mu.Lock()
	hasCancel := s.cronCancel != nil
	s.mu.Unlock()
	if !hasCancel {
		wg.Done()
		t.Fatalf("expected s.cronCancel to remain set after Reload timeout")
	}

	// Now simulate Stop/Pause cleanup releasing watchWG cleanly.
	s.mu.Lock()
	s.stopped = true
	s.mu.Unlock()
	wg.Done()
	close(done)
	<-done
}

func TestRound15B_ScrapeProtectsUnsafeXML(t *testing.T) {
	tmp := t.TempDir()
	db, err := store.Open(filepath.Join(tmp, "meta.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	movieDir := filepath.Join(tmp, "media", "TestMovie (2024)")
	if err := os.MkdirAll(movieDir, 0o755); err != nil {
		t.Fatal(err)
	}
	videoPath := filepath.Join(movieDir, "TestMovie.2024.mkv")
	if err := os.WriteFile(videoPath, []byte("fake"), 0o644); err != nil {
		t.Fatal(err)
	}
	nfoPath := filepath.Join(movieDir, "TestMovie.2024.nfo")
	unsafeContent := "<?xml version=\"1.0\" encoding=\"GBK\"?><movie><title>Locked</title><lockdata>true</lockdata></movie>"
	if err := os.WriteFile(nfoPath, []byte(unsafeContent), 0o644); err != nil {
		t.Fatal(err)
	}

	drv := storage.NewLocalDriver(filepath.Join(tmp, "media"), false, "")
	oldTMDB := tmdbAPIBase
	defer func() { tmdbAPIBase = oldTMDB }()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[{"id":123,"title":"NewTitle","release_date":"2024-01-01"}]}`))
	}))
	defer ts.Close()
	tmdbAPIBase = ts.URL

	cfg := map[string]any{
		"keepExisting": false,
		"writeNfo":     true,
		"dlPoster":     false,
		"dlFanart":     false,
		"dlLogo":       false,
		"source":       "tmdb",
		"tmdbApiKey":   "dummy-key",
	}
	_, skipCnt, _ := RunMetadataScrape(context.Background(), db, drv, "/", drv, "/", store.SystemSettings{}, cfg, store.FilterOptions{}, ResolvedPlugin{}, nil)
	if skipCnt < 1 {
		t.Fatalf("expected UnsafeXML NFO to be skipped, got skipCnt=%d", skipCnt)
	}
	got, err := os.ReadFile(nfoPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != unsafeContent {
		t.Fatalf("UnsafeXML NFO was overwritten! got=%q", string(got))
	}
}

func TestRound15B_ZhAIFailSingleCountAndEpNegCacheKey(t *testing.T) {
	tmp := t.TempDir()
	db, err := store.Open(filepath.Join(tmp, "zh.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	showDir := filepath.Join(tmp, "media", "ShowA", "Season 01")
	if err := os.MkdirAll(showDir, 0o755); err != nil {
		t.Fatal(err)
	}
	epNFO := filepath.Join(showDir, "ShowA.S01E01.nfo")
	epXML := `<?xml version="1.0" encoding="UTF-8"?>
<episodedetails>
  <title>Hello World</title>
  <plot>This is an English plot description long enough.</plot>
  <tagline>A cool tagline</tagline>
  <season>1</season>
  <episode>1</episode>
</episodedetails>`
	if err := os.WriteFile(epNFO, []byte(epXML), 0o644); err != nil {
		t.Fatal(err)
	}

	aiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer aiSrv.Close()

	drv := storage.NewLocalDriver(filepath.Join(tmp, "media"), false, "")
	cfg := map[string]any{
		"onlyNonChinese":   true,
		"translateTitle":   true,
		"translatePlot":    true,
		"translateTagline": true,
		"translateGenre":   false,
		"fallbackBangumi":  false,
		"aiFallback":       true,
		"aiBaseUrl":        aiSrv.URL,
		"aiApiKey":         "k-test",
		"aiModel":          "gpt-4o-mini",
	}
	updated, skipped, failed := RunMetadataZhWithDBFiltered(context.Background(), db, drv, "/", store.SystemSettings{}, cfg, store.FilterOptions{}, ResolvedPlugin{}, nil)
	if updated != 0 || skipped != 0 || failed != 1 {
		t.Fatalf("expected updated=0 skipped=0 failed=1 for single failing NFO, got updated=%d skipped=%d failed=%d", updated, skipped, failed)
	}
}
