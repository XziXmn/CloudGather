package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestNormalizeBridgeAndRFC3339(t *testing.T) {
	msg := normalizeBridgeMessage(map[string]any{
		"chat_id":    12345,
		"message_id": 678,
		"body":       "测试剧 S01E02\nhttps://www.123pan.cn/s/abc?a=1&b=2",
		"created_at": "2026-12-28T10:00:00Z",
	}, "@fallback_ch")
	wantText := "测试剧 S01E02\nhttps://www.123pan.cn/s/abc?a=1&b=2"
	if msg["chatId"] != "12345" || msg["msgId"] != "678" || msg["chatRef"] != "@fallback_ch" || msg["text"] != wantText {
		t.Fatalf("unexpected normalized message (double-escaped?): %#v", msg)
	}
	ch := normalizeBridgeChannel(map[string]any{
		"id":       999,
		"username": "duck_pan",
		"name":     "鸭鸭频道",
	})
	if ch["chatId"] != "999" || ch["chatRef"] != "duck_pan" || ch["title"] != "鸭鸭频道" {
		t.Fatalf("unexpected normalized channel: %+v", ch)
	}
	if !validateRFC3339Optional("") || !validateRFC3339Optional("2026-12-28T10:00:00Z") {
		t.Fatalf("expected valid RFC3339 accepted")
	}
	if validateRFC3339Optional("not-a-time") {
		t.Fatalf("expected invalid RFC3339 rejected")
	}
	// Fail-closed auth when token unset
	oldTok := bridgeToken
	bridgeToken = ""
	defer func() { bridgeToken = oldTok }()
	h := withAuth(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) })
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/api/tg/health", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected fail-closed 503 without BRIDGE_TOKEN, got %d", rec.Code)
	}
}
