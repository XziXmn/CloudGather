package notify

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestRound14NotifierHardening(t *testing.T) {
	// 1. redactURL strips path tokens as well as query/userinfo.
	if got := redactURL("https://user:pw@qyapi.weixin.qq.com/cgi-bin/webhook/send?key=secret"); got != "https://qyapi.weixin.qq.com/<redacted>" {
		t.Fatalf("unexpected redactURL output: %q", got)
	}
	if got := redactURL("https://hooks.example.com/services/T123/B456/SECRET"); got != "https://hooks.example.com/<redacted>" {
		t.Fatalf("path token not redacted: %q", got)
	}

	// 2. Non-http(s) URL schemes rejected.
	errs := Send(context.Background(), Config{WebhookURL: "file:///etc/passwd", MuseURL: "ftp://example.com/hook"}, Event{
		Type:  "new_episodes",
		Title: "Test",
	})
	if len(errs) != 2 {
		t.Fatalf("expected 2 scheme errors, got %v", errs)
	}

	// 3. truncateRunes respects UTF-8 runes and <= 4000 limit.
	longText := strings.Repeat("番", 4500)
	tr := truncateRunes(longText, 4000)
	if len([]rune(tr)) != 4000 || !strings.HasSuffix(tr, "…") {
		t.Fatalf("unexpected truncateRunes result: len=%d", len([]rune(tr)))
	}

	// 4. Redirects are NOT followed.
	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer redir.Close()
	_ = Send(context.Background(), Config{WebhookURL: redir.URL}, Event{Type: "new_episodes", Title: "Redir"})
	if targetHits.Load() != 0 {
		t.Fatalf("notifier unexpectedly followed 302 redirect (%d hits)", targetHits.Load())
	}
}
