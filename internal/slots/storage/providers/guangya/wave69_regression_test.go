//go:build !no_guangya

package guangya

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

func TestWave69GuangyaRefreshFailureSingleflightNoStorm(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		time.Sleep(80 * time.Millisecond)
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
	}))
	defer srv.Close()

	d := New(storage.DriverConfig{
		DriverType: "guangya",
		Token:      "old_tok",
		Extra: map[string]any{
			"auth_mode":        "api_full",
			"api_base":         srv.URL,
			"account_base":     srv.URL,
			"refresh_token":    "bad_ref",
			"token_expires_at": time.Now().Add(-time.Minute).Format(time.RFC3339),
		},
	})

	const n = 5
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, errs[idx] = d.refreshAccessToken(context.Background(), "old_tok")
		}(i)
	}
	wg.Wait()

	for i, err := range errs {
		if err == nil {
			t.Fatalf("goroutine %d expected refresh error", i)
		}
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("expected single upstream refresh attempt for concurrent failures, got %d", got)
	}
}
