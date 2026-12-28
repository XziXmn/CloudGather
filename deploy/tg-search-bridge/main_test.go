package main

import "testing"

func TestNormalizeBridgeAndRFC3339(t *testing.T) {
	msg := normalizeBridgeMessage(map[string]any{
		"chat_id":    12345,
		"message_id": 678,
		"body":       "测试剧 S01E02 https://www.123pan.cn/s/abc",
		"created_at": "2026-12-28T10:00:00Z",
	}, "@fallback_ch")
	if msg["chatId"] != "12345" || msg["msgId"] != "678" || msg["chatRef"] != "@fallback_ch" || msg["text"] == "" {
		t.Fatalf("unexpected normalized message: %+v", msg)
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
}
