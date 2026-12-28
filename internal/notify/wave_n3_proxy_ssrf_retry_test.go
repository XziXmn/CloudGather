package notify

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestIsBlockedProxyIPAndRetryBudget(t *testing.T) {
	for _, blocked := range []string{"169.254.169.254", "0.0.0.0", "fe80::1", "fd00:ec2::254", "64:ff9b::169.254.169.254"} {
		if !isBlockedProxyIP(net.ParseIP(blocked)) {
			t.Fatalf("expected proxy IP %s to be blocked", blocked)
		}
	}
	for _, allowed := range []string{"127.0.0.1", "::1", "192.168.1.2", "10.0.0.5", "8.8.8.8"} {
		if isBlockedProxyIP(net.ParseIP(allowed)) {
			t.Fatalf("expected proxy IP %s to be allowed", allowed)
		}
	}

	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			time.Sleep(150 * time.Millisecond)
			http.Error(w, "temporary", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	client, err := getNotifyClient("", true)
	if err != nil {
		t.Fatal(err)
	}
	if client.Timeout >= 8*time.Second {
		t.Fatalf("expected per-attempt timeout < 8s to preserve retry budget, got %v", client.Timeout)
	}
	if err := doJSONPostWithRetry(context.Background(), client, srv.URL, []byte(`{"ok":true}`), "test", true); err != nil {
		t.Fatalf("expected 2nd retry to succeed, got %v (calls=%d)", err, calls.Load())
	}
	if calls.Load() != 2 {
		t.Fatalf("expected 2 attempts, got %d", calls.Load())
	}
}
