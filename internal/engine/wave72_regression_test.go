package engine

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestWave72CoverPreflightBlocksPrivateRedirect(t *testing.T) {
	c := newSafeCoverHTTPClientForOrigin("https://cdn.example.com/v.mp4", 5*time.Second)
	prevReq, _ := http.NewRequest(http.MethodGet, "https://cdn.example.com/v.mp4", nil)
	for _, bad := range []string{
		"http://127.0.0.1:8080/internal",
		"http://192.168.1.2/x",
		"http://169.254.169.254/latest/meta-data/",
		"http://cdn.example.com/downgrade",
	} {
		nextReq, _ := http.NewRequest(http.MethodGet, bad, nil)
		if err := c.CheckRedirect(nextReq, []*http.Request{prevReq}); err == nil {
			t.Fatalf("expected CheckRedirect to block %s", bad)
		}
	}
	if _, err := resolveSafeCoverDirectURL(context.Background(), "http://169.254.169.254/v.mp4", "TestUA"); err == nil {
		t.Fatal("expected resolveSafeCoverDirectURL to reject cloud metadata URL")
	}
}

func TestWave72IsNFOFieldLockedCoversGenresAndOutline(t *testing.T) {
	if !IsNFOFieldLocked("genres|overview", "genres") {
		t.Fatal("expected genres locked")
	}
	if !IsNFOFieldLocked("genres|overview", "genre") {
		t.Fatal("expected genre locked")
	}
	if !IsNFOFieldLocked("overview", "outline") {
		t.Fatal("expected outline locked when overview is locked")
	}
	if !IsNFOFieldLocked("name", "title") {
		t.Fatal("expected title locked when name is locked")
	}
	if IsNFOFieldLocked("name", "genres") {
		t.Fatal("expected genres unlocked when only name is locked")
	}
}

func TestWave72AISubRevCircuitBreaker(t *testing.T) {
	key := "https://example-cb-test.invalid|m1"
	recordAISubRevOutcome(key, false, false, false)
	recordAISubRevOutcome(key, false, false, false)
	if blocked, _ := checkAISubRevCircuit(key); blocked {
		t.Fatal("circuit must remain closed after 2 failures")
	}
	recordAISubRevOutcome(key, false, false, false)
	if blocked, _ := checkAISubRevCircuit(key); !blocked {
		t.Fatal("circuit must open after 3 failures")
	}
	recordAISubRevOutcome(key, true, false, false)
	if blocked, _ := checkAISubRevCircuit(key); blocked {
		t.Fatal("circuit must close after success")
	}
}

func TestWave72OpenAIClientRejectsCrossHostRedirect(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}]}`))
	}))
	defer target.Close()

	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/v1/chat/completions", http.StatusTemporaryRedirect)
	}))
	defer redir.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := callOpenAIChat(ctx, redir.URL, "sk-secret", "gpt-4o-mini", "", 4*time.Second, 0.1, 32, "", "hi")
	if err == nil {
		t.Fatal("expected callOpenAIChat to reject cross-host redirect or loopback target")
	}
	if strings.Contains(err.Error(), "sk-secret") {
		t.Fatalf("error leaked API key: %v", err)
	}
}
