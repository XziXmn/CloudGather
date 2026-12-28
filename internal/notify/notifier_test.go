package notify

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestQuietNotifierFormattingAndAllowlist(t *testing.T) {
	var whCalls, museCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		txt, _ := body["text"].(string)
		if txt == "" {
			txt, _ = body["message"].(string)
		}
		if strings.Contains(txt, "|") || strings.Contains(txt, "—") || strings.Contains(txt, "--") {
			t.Errorf("notification text must NOT contain tables or dashes: %q", txt)
		}
		if r.URL.Path == "/wh" {
			whCalls.Add(1)
		} else if r.URL.Path == "/muse" {
			museCalls.Add(1)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	cfg := Config{
		WebhookURL: srv.URL + "/wh",
		MuseURL:    srv.URL + "/muse",
		MuseChatID: "chat_sub",
	}

	// Unknown/noisy event silently dropped
	if errs := Send(context.Background(), cfg, Event{Type: "debug_heartbeat", Title: "忽略"}); len(errs) != 0 || whCalls.Load() != 0 {
		t.Fatalf("expected non-allowlisted event ignored, wh=%d errs=%v", whCalls.Load(), errs)
	}

	// Valid silent event dispatches to both configured channels concurrently
	errs := Send(context.Background(), cfg, Event{
		Type:  "new_episodes",
		Title: "《葬送的芙莉莲》新集已到账",
		Items: []string{"第 12 集 · 1080P 中字", "已触发下游 STRM 与飞牛刷新"},
	})
	if len(errs) != 0 || whCalls.Load() != 1 || museCalls.Load() != 1 {
		t.Fatalf("expected both channels notified cleanly, wh=%d muse=%d errs=%v", whCalls.Load(), museCalls.Load(), errs)
	}
}
