package engine

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWave78SchedulerReloadReusesCronCtxCanceledByPause(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "sch.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	sys := store.DefaultSystemSettings()
	sys.SchedulerRunning = true
	if err := db.SaveSystemSettings(sys); err != nil {
		t.Fatal(err)
	}

	s := NewScheduler(db, NewRunner(db, nil))
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer s.Stop()

	s.mu.Lock()
	firstCtx := s.cronCtx
	s.mu.Unlock()
	if firstCtx == nil {
		t.Fatal("expected cronCtx initialized after Start")
	}

	if err := s.Reload(); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	secondCtx := s.cronCtx
	s.mu.Unlock()
	if secondCtx != firstCtx {
		t.Fatal("expected Reload to reuse cronCtx without leaking previous cancel func")
	}

	if err := s.Pause(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-firstCtx.Done():
	default:
		t.Fatal("expected Pause to cancel reused cronCtx")
	}
}

func TestWave78CoverProxyBlocksLoopbackWhenNotAllowLocal(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	t.Setenv("HTTP_PROXY", srv.URL)
	t.Setenv("HTTPS_PROXY", srv.URL)
	t.Setenv("NO_PROXY", "")

	c := &http.Client{Transport: buildSafeCoverTransport(false)}
	defer c.CloseIdleConnections()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://127.0.0.1:18080/secret.jpg", nil)
	if _, err := c.Do(req); err == nil {
		t.Fatal("expected public cover transport proxy hook to reject loopback target even when env proxy is set")
	}
}
