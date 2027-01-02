package mediawarp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestPhase3TieredCacheSetIfEpochPreventsBackfill(t *testing.T) {
	c := NewTieredCache("test", 4, true, t.TempDir(), 8)
	startEpoch := c.Epoch()
	// Simulate concurrent Clear while an upstream fetch was in flight.
	if err := c.Clear(); err != nil {
		t.Fatal(err)
	}
	wrote := c.SetIfEpoch(startEpoch, "poster_1", &CachedResponse{
		StatusCode: 200,
		Header:     http.Header{"Content-Type": []string{"image/jpeg"}},
		Body:       []byte("stale-image-bytes"),
	}, time.Minute)
	if wrote {
		t.Fatalf("GPT-15: SetIfEpoch MUST reject stale write after Clear()")
	}
	if got, hit := c.Get("poster_1"); got != nil || hit != "" {
		t.Fatalf("GPT-15: stale image leaked back into TieredCache: hit=%s", hit)
	}
	// Fresh epoch write succeeds.
	curEpoch := c.Epoch()
	if !c.SetIfEpoch(curEpoch, "poster_1", &CachedResponse{
		StatusCode: 200,
		Header:     http.Header{"Content-Type": []string{"image/jpeg"}},
		Body:       []byte("fresh-image-bytes"),
	}, time.Minute) {
		t.Fatalf("expected fresh epoch write to succeed")
	}
}

func TestPhase3ServiceEpochInvalidationAllCaches(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "mw.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	svc := NewService(db)
	defer svc.Shutdown(context.Background())

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		if n == 1 {
			time.Sleep(150 * time.Millisecond)
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	// Exercise credCache invalidation while first probe is in flight.
	target, _ := http.NewRequest(http.MethodGet, srv.URL+"/Items/1/Images/Primary", nil)
	target.Header.Set("X-Emby-Token", "tok_test")
	u := target.URL

	done := make(chan bool, 1)
	go func() {
		done <- svc.verifyUpstreamCredFor(context.Background(), u, target, "/Items/1/Images/Primary", "")
	}()
	time.Sleep(40 * time.Millisecond)
	svc.InvalidateStorage("")
	firstValid := <-done
	if !firstValid {
		t.Fatalf("expected first probe to return valid=true from 200 response")
	}
	// Second probe MUST NOT hit stale cached valid=true; it hits 401 -> false.
	secondValid := svc.verifyUpstreamCredFor(context.Background(), u, target, "/Items/1/Images/Primary", "")
	if secondValid {
		t.Fatalf("GPT-15: stale credCache entry backfilled after InvalidateStorage(\"\")")
	}
}
