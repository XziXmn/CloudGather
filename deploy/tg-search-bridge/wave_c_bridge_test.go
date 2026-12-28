package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWaveCBridgeParsingAuthAndEntities(t *testing.T) {
	// 1. Empty, null, wrapped object, leading logs, and 64-bit integer precision
	if rows, err := parseTGCLIList([]byte("   ")); err != nil || len(rows) != 0 {
		t.Fatalf("empty output should parse as empty slice: %v %v", rows, err)
	}
	if rows, err := parseTGCLIList([]byte("null")); err != nil || len(rows) != 0 {
		t.Fatalf("null should parse as empty slice: %v %v", rows, err)
	}
	wrapped := "INFO connecting...\n{\"messages\":[{\"id\":9007199254740993,\"caption\":\"测试 &amp; 剧\",\"entities\":[{\"url\":\"https://www.123pan.cn/s/abc?pwd=1234\"}]}]}"
	rows, err := parseTGCLIList([]byte(wrapped))
	if err != nil || len(rows) != 1 {
		t.Fatalf("wrapped output parse failed: %+v err=%v", rows, err)
	}
	norm := normalizeBridgeMessage(rows[0], "@ch")
	if norm["msgId"] != "9007199254740993" {
		t.Fatalf("64-bit integer ID lost precision: %v", norm["msgId"])
	}
	txt := norm["text"].(string)
	if !strings.Contains(txt, "测试 & 剧") || !strings.Contains(txt, "https://www.123pan.cn/s/abc?pwd=1234") {
		t.Fatalf("caption/entity URL missing: %q", txt)
	}

	// 2. Log prefix containing '[' must not block decoding the following JSON array/object.
	noisy := "[INFO] start fetching...\n[{\"id\":1,\"text\":\"ok\"}]"
	rows2, err := parseTGCLIList([]byte(noisy))
	if err != nil || len(rows2) != 1 {
		t.Fatalf("expected noisy [INFO] prefix to decode real JSON array, got %+v err=%v", rows2, err)
	}

	// 3. Explicit ok=false or error field must fail instead of returning empty slice.
	if _, err := parseTGCLIList([]byte(`{"ok":false,"error":"session expired"}`)); err == nil || !strings.Contains(err.Error(), "session expired") {
		t.Fatalf("expected explicit ok=false error, got %v", err)
	}
	if _, err := parseTGCLIList([]byte(`{"error":{"code":401}}`)); err == nil {
		t.Fatal("expected error object to return non-nil error")
	}

	// 4. withAuth rejects non-GET with 405 JSON
	bridgeToken = "tok123"
	h := withAuth(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]bool{"ok": true})
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/tg/search?q=x&chats=@a", nil)
	req.Header.Set("X-Bridge-Token", "tok123")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed || !strings.Contains(rec.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("expected 405 JSON, got code=%d ct=%s", rec.Code, rec.Header().Get("Content-Type"))
	}
}
