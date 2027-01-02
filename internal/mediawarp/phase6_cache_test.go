package mediawarp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestMediaWarp_ConcurrentRangeRequestsDrainActiveTrackingMaps(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "mw.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var redirHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	s := NewService(db)
	s.redirectClient = srv.Client()

	var wg sync.WaitGroup
	for i := 0; i < 30; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			// Real call into resolveCachedURLHit (fails fast due to missing storage, still exercises sf tracking).
			_, _, _ = s.resolveCachedURLHit(context.Background(), "missing-st", "/video.mkv", "f1")
		}()
		go func() {
			defer wg.Done()
			// Real call into followFinalRedirectWithUA (exercises redirSF tracking & cache).
			_, _ = s.followFinalRedirectWithUA(context.Background(), srv.URL+"/r", "RangeTest/1.0")
		}()
	}
	wg.Wait()
	if redirHits.Load() == 0 {
		t.Fatal("expected followFinalRedirectWithUA to hit test server at least once")
	}
	s.sfKeysMu.Lock()
	defer s.sfKeysMu.Unlock()
	if len(s.activeSFKeys) != 0 || len(s.activeRedir) != 0 {
		t.Fatalf("tracking maps leaked: sf=%d redir=%d", len(s.activeSFKeys), len(s.activeRedir))
	}
}
