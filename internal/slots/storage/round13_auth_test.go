package storage

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type raceAuthProvider struct {
	started  chan struct{}
	release  chan struct{}
	once     sync.Once
	pollHits atomic.Int32
}

func (r *raceAuthProvider) StartQRLogin(_ context.Context, _ map[string]string) (*QRStartResult, error) {
	return &QRStartResult{QRContent: "https://example.com/qr", SessionData: map[string]string{"k": "1"}}, nil
}

func (r *raceAuthProvider) PollQRLogin(_ context.Context, _ map[string]string) (*QRPollResult, error) {
	r.pollHits.Add(1)
	r.once.Do(func() { close(r.started) })
	<-r.release
	return &QRPollResult{Status: "failed", Message: "stale slow failure"}, nil
}

func (r *raceAuthProvider) LoginPassword(_ context.Context, _, _ string, _ map[string]string) (*LoginResult, error) {
	return nil, ErrNotSupported
}

func (r *raceAuthProvider) SendSMSCode(_ context.Context, _ string, _ map[string]string) (*SMSSendResult, error) {
	return nil, ErrNotSupported
}

func (r *raceAuthProvider) VerifySMSLogin(_ context.Context, _, _ string, _ map[string]string) (*LoginResult, error) {
	return nil, ErrNotSupported
}

func TestRound13PollContextDedupeAndTerminalProtection(t *testing.T) {
	prov := &raceAuthProvider{
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
	RegisterAuthProvider("mock_r13_qr", prov)

	mgr := NewAuthSessionManager()
	sess, err := mgr.StartContext(context.Background(), "mock_r13_qr", "TestQR", nil)
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		mgr.PollContext(context.Background(), sess.ID)
	}()
	<-prov.started

	// Concurrent second poll must not stampede upstream.
	mgr.PollContext(context.Background(), sess.ID)
	if prov.pollHits.Load() != 1 {
		close(prov.release)
		wg.Wait()
		t.Fatalf("expected single in-flight upstream poll, got %d", prov.pollHits.Load())
	}

	// Simulate session transitioning to authorized while slow poll is in flight.
	mgr.mu.Lock()
	mgr.sessions[sess.ID].Status = "authorized"
	mgr.sessions[sess.ID].Token = "good_tok"
	mgr.mu.Unlock()

	close(prov.release)
	wg.Wait()

	// Brief settle then verify authorized state was NOT overwritten by stale failed result.
	time.Sleep(10 * time.Millisecond)
	final, ok := mgr.Poll(sess.ID)
	if !ok || final.Status != "authorized" || final.Token != "good_tok" {
		t.Fatalf("authorized session overwritten by slow poll: %+v", final)
	}
}
