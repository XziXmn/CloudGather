package engine

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWave74CoverPublicTransportBlocksLoopbackAndLocalAllows(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	pubClient := newSafeCoverHTTPClientWithLocal(false, 3*time.Second)
	if _, err := pubClient.Get(srv.URL); err == nil {
		t.Fatal("expected public cover transport to block loopback server")
	}
	locClient := newSafeCoverHTTPClientWithLocal(true, 3*time.Second)
	resp, err := locClient.Get(srv.URL)
	if err != nil {
		t.Fatalf("expected local cover transport to allow loopback server, got %v", err)
	}
	_ = resp.Body.Close()

	if isPublicCoverIP(net.ParseIP("127.0.0.1")) || isPublicCoverIP(net.ParseIP("192.168.1.10")) || isPublicCoverIP(net.ParseIP("169.254.169.254")) {
		t.Fatal("private/loopback/metadata IPs must not be classified as public")
	}
	if !isPublicCoverIP(net.ParseIP("93.184.216.34")) {
		t.Fatal("expected public IPv4 to be classified as public")
	}
}

func TestWave74CoverPreflight405FallsBackToHead(t *testing.T) {
	headCalled := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.Header.Get("Range") != "" {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if r.Method == http.MethodHead {
			headCalled = true
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	finalURL, err := resolveSafeCoverDirectURLWithLocal(context.Background(), srv.URL, "TestUA/1.0", true)
	if err != nil {
		t.Fatalf("unexpected preflight error: %v", err)
	}
	if finalURL != srv.URL {
		t.Fatalf("unexpected finalURL=%q", finalURL)
	}
	if !headCalled {
		t.Fatal("expected HEAD fallback after 405 on ranged GET")
	}
}

func TestWave74IsNFOFieldLockedOriginalTitle(t *testing.T) {
	if !IsNFOFieldLocked("OriginalTitle", "originaltitle") {
		t.Fatal("expected OriginalTitle to lock originaltitle")
	}
	if IsNFOFieldLocked("OriginalTitle", "title") {
		t.Fatal("expected OriginalTitle NOT to lock title")
	}
	if !IsNFOFieldLocked("Title|Overview", "title") {
		t.Fatal("expected Title to lock title")
	}
	if IsNFOFieldLocked("Title", "originaltitle") {
		t.Fatal("expected Title NOT to lock originaltitle")
	}
}

func TestWave74AISubRevCircuitCanceledAndHalfOpen(t *testing.T) {
	key := "wave74-cb-test"
	aiSubRevCBmu.Lock()
	delete(aiSubRevCBMap, key)
	aiSubRevCBmu.Unlock()
	defer func() {
		aiSubRevCBmu.Lock()
		delete(aiSubRevCBMap, key)
		aiSubRevCBmu.Unlock()
	}()

	// Context cancellation must not increment consecutive failures.
	for i := 0; i < 5; i++ {
		recordAISubRevOutcome(key, false, false, true)
	}
	if blocked, _ := checkAISubRevCircuit(key); blocked {
		t.Fatal("canceled calls must not trip circuit breaker")
	}
	// Three real failures trip the circuit.
	for i := 0; i < aiSubRevMaxFails; i++ {
		recordAISubRevOutcome(key, false, false, false)
	}
	if blocked, _ := checkAISubRevCircuit(key); !blocked {
		t.Fatal("expected circuit breaker to open after max fails")
	}
	// Expire cooldown -> allow single half-open probe, block second concurrent caller.
	aiSubRevCBmu.Lock()
	aiSubRevCBMap[key].openUntil = time.Now().Add(-time.Second)
	aiSubRevCBmu.Unlock()
	blocked1, probe1 := checkAISubRevCircuit(key)
	if blocked1 || !probe1 {
		t.Fatalf("expected first caller to become half-open probe, got blocked=%v probe=%v", blocked1, probe1)
	}
	if blocked2, _ := checkAISubRevCircuit(key); !blocked2 {
		t.Fatal("expected concurrent caller blocked while probe in flight")
	}
	// Failed probe immediately re-opens cooldown.
	recordAISubRevOutcome(key, false, true, false)
	if blocked3, _ := checkAISubRevCircuit(key); !blocked3 {
		t.Fatal("expected failed probe to re-open circuit immediately")
	}
}

func TestWave74RewriteStrmPreservesMode(t *testing.T) {
	dir := t.TempDir()
	fp := filepath.Join(dir, "movie.strm")
	if err := os.WriteFile(fp, []byte("http://old.example/video.mkv"), 0o640); err != nil {
		t.Fatal(err)
	}
	n, undo, err := RewriteStrmContents(dir, "http://old.example", "http://new.example")
	if err != nil || n != 1 || len(undo) != 1 {
		t.Fatalf("unexpected rewrite result: n=%d undo=%d err=%v", n, len(undo), err)
	}
	data, _ := os.ReadFile(fp)
	if string(data) != "http://new.example/video.mkv" {
		t.Fatalf("unexpected rewritten content: %q", string(data))
	}
}
