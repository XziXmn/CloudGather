package sub

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

type failingSecretProvider struct{}

func (failingSecretProvider) Name() string { return "secret_prov" }
func (failingSecretProvider) Health(ctx context.Context) ProviderHealth {
	return ProviderHealth{Name: "secret_prov"}
}
func (failingSecretProvider) Search(ctx context.Context, q SearchQuery) ([]Candidate, error) {
	return nil, errors.New("GET https://user:supersecret@api.example.com/search?token=tok123&api_key=ak999 failed")
}

func TestWaveP1DrainTimeoutAutoRecoveryAndErrorSanitize(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "wave_p1_sub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	eng := NewEngine(db, nil, nil)
	defer eng.Stop()

	// Simulate an in-flight worker ignoring cancellation for slightly longer than 5s DrainAndReset deadline.
	release := make(chan struct{})
	eng.wg.Add(1)
	go func() {
		defer eng.wg.Done()
		<-release
	}()

	err = eng.DrainAndReset()
	if err == nil {
		close(release)
		t.Fatal("expected DrainAndReset timeout error while worker is blocked")
	}

	// Unblock worker and verify engine recovers automatically (stopped=false, baseCtx live).
	close(release)
	deadline := time.Now().Add(3 * time.Second)
	recovered := false
	for time.Now().Before(deadline) {
		eng.stopMu.RLock()
		st := eng.stopped
		ctxErr := error(nil)
		if eng.baseCtx != nil {
			ctxErr = eng.baseCtx.Err()
		}
		eng.stopMu.RUnlock()
		if !st && ctxErr == nil {
			recovered = true
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !recovered {
		t.Fatal("expected subscription engine to auto-recover after blocked worker drained")
	}

	// Verify SearchAllSources redacts secrets/tokens from provider errors.
	eng.providers = []SearchProvider{failingSecretProvider{}}
	_, errs := eng.SearchAllSources(context.Background(), SearchQuery{Keyword: "test"})
	if len(errs) != 1 {
		t.Fatalf("expected 1 error, got %v", errs)
	}
	if strings.Contains(errs[0], "supersecret") || strings.Contains(errs[0], "tok123") || strings.Contains(errs[0], "ak999") {
		t.Fatalf("expected provider error sanitized, got %q", errs[0])
	}
}
