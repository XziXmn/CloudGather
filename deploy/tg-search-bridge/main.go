// Command tg-search-bridge is a minimal Tailscale-only HTTP wrapper around the single
// resident tgcli sync --follow session on Tencent Cloud.
// Zero third-party dependencies: build directly with `go build -o tg-search-bridge .`.
package main

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	bridgeToken string
	tgcliBin    string
	sem         = make(chan struct{}, 2) // max 2 concurrent tgcli invocations
)

func envOr(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

func runTGCLI(parent context.Context, args ...string) ([]byte, error) {
	select {
	case sem <- struct{}{}:
		defer func() { <-sem }()
	case <-parent.Done():
		return nil, parent.Err()
	}
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, tgcliBin, args...)
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func withAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if bridgeToken != "" {
			got := strings.TrimSpace(r.Header.Get("X-Bridge-Token"))
			if subtle.ConstantTimeCompare([]byte(got), []byte(bridgeToken)) != 1 {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
		} else if os.Getenv("ALLOW_INSECURE_NO_AUTH") != "1" {
			http.Error(w, "bridge token not configured", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		next(w, r)
	}
}

func handleHealth(w http.ResponseWriter, r *http.Request) {
	raw, err := runTGCLI(r.Context(), "doctor", "--json")
	if err != nil {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "detail": "tgcli doctor failed"})
		return
	}
	trimmed := bytes.TrimSpace(raw)
	if !json.Valid(trimmed) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "detail": "tgcli returned non-JSON output", "rawText": string(trimmed)})
		return
	}
	okVal := true
	var obj map[string]any
	if json.Unmarshal(trimmed, &obj) == nil {
		if b, exists := obj["ok"].(bool); exists {
			okVal = b
		}
	}
	detail := "tgcli ready"
	if !okVal {
		detail = "tgcli doctor reported unhealthy"
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": okVal, "detail": detail, "raw": json.RawMessage(trimmed)})
}

func normalizeBridgeMessage(row map[string]any, fallbackChat string) map[string]any {
	firstStr := func(keys ...string) string {
		for _, k := range keys {
			if s := strings.TrimSpace(toStr(row[k])); s != "" {
				return s
			}
		}
		return ""
	}
	chatRef := firstStr("chatRef", "chat_ref", "chatUsername", "username")
	if chatRef == "" {
		chatRef = fallbackChat
	}
	return map[string]any{
		"chatId":  firstStr("chatId", "chat_id", "peerId", "peer_id"),
		"chatRef": chatRef,
		"msgId":   firstStr("msgId", "msg_id", "message_id", "id"),
		"text":    firstStr("text", "message", "body", "content"),
		"date":    firstStr("date", "createdAt", "created_at", "timestamp"),
	}
}

func normalizeBridgeChannel(row map[string]any) map[string]any {
	firstStr := func(keys ...string) string {
		for _, k := range keys {
			if s := strings.TrimSpace(toStr(row[k])); s != "" {
				return s
			}
		}
		return ""
	}
	return map[string]any{
		"chatId":  firstStr("chatId", "chat_id", "id"),
		"chatRef": firstStr("chatRef", "chat_ref", "username", "handle", "id"),
		"title":   firstStr("title", "name", "displayName"),
	}
}

func validateRFC3339Optional(after string) bool {
	if after == "" {
		return true
	}
	_, err := time.Parse(time.RFC3339, after)
	return err == nil
}

func handleChannels(w http.ResponseWriter, r *http.Request) {
	raw, err := runTGCLI(r.Context(), "channels", "list", "--json")
	if err != nil {
		http.Error(w, `{"error":"channels list failed"}`, http.StatusBadGateway)
		return
	}
	var rows []map[string]any
	if json.Unmarshal(bytes.TrimSpace(raw), &rows) != nil {
		_, _ = w.Write(raw)
		return
	}
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		out = append(out, normalizeBridgeChannel(row))
	}
	_ = json.NewEncoder(w).Encode(out)
}

func handleMessages(w http.ResponseWriter, r *http.Request) {
	chat := strings.TrimSpace(r.URL.Query().Get("chat"))
	if chat == "" {
		http.Error(w, `{"error":"chat is required"}`, http.StatusBadRequest)
		return
	}
	after := strings.TrimSpace(r.URL.Query().Get("after"))
	if !validateRFC3339Optional(after) {
		http.Error(w, `{"error":"after must be RFC3339 timestamp"}`, http.StatusBadRequest)
		return
	}
	limit := r.URL.Query().Get("limit")
	if n, err := strconv.Atoi(limit); err != nil || n <= 0 || n > 100 {
		limit = "50"
	}
	args := []string{"messages", "list", "--chat=" + chat, "--source=both", "--limit=" + limit, "--json"}
	if after != "" {
		args = append(args, "--after="+after)
	}
	raw, err := runTGCLI(r.Context(), args...)
	if err != nil {
		http.Error(w, `{"error":"messages list failed"}`, http.StatusBadGateway)
		return
	}
	var rows []map[string]any
	if json.Unmarshal(bytes.TrimSpace(raw), &rows) != nil {
		_, _ = w.Write(raw)
		return
	}
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		out = append(out, normalizeBridgeMessage(row, chat))
	}
	_ = json.NewEncoder(w).Encode(out)
}

func handleSearch(w http.ResponseWriter, r *http.Request) {
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	if query == "" {
		http.Error(w, `{"error":"q is required"}`, http.StatusBadRequest)
		return
	}
	chatsRaw := strings.TrimSpace(r.URL.Query().Get("chats"))
	after := strings.TrimSpace(r.URL.Query().Get("after"))
	if !validateRFC3339Optional(after) {
		http.Error(w, `{"error":"after must be RFC3339 timestamp"}`, http.StatusBadRequest)
		return
	}
	limit := r.URL.Query().Get("limit")
	if n, err := strconv.Atoi(limit); err != nil || n <= 0 || n > 100 {
		limit = "30"
	}
	var chats []string
	for _, c := range strings.Split(chatsRaw, ",") {
		if t := strings.TrimSpace(c); t != "" {
			chats = append(chats, t)
		}
	}
	if len(chats) == 0 {
		http.Error(w, `{"error":"chats is required"}`, http.StatusBadRequest)
		return
	}
	var (
		mu       sync.Mutex
		merged   []map[string]any
		seen     = make(map[string]bool)
		failCnt  int
		failList []string
		wg       sync.WaitGroup
	)
	for _, chat := range chats {
		wg.Add(1)
		go func(ch string) {
			defer wg.Done()
			args := []string{"messages", "search", "--query=" + query, "--chat=" + ch, "--source=both", "--limit=" + limit, "--json"}
			if after != "" {
				args = append(args, "--after="+after)
			}
			raw, err := runTGCLI(r.Context(), args...)
			if err != nil {
				mu.Lock()
				failCnt++
				failList = append(failList, ch)
				mu.Unlock()
				return
			}
			var rows []map[string]any
			if json.Unmarshal(bytes.TrimSpace(raw), &rows) != nil {
				mu.Lock()
				failCnt++
				failList = append(failList, ch)
				mu.Unlock()
				return
			}
			mu.Lock()
			for _, row := range rows {
				norm := normalizeBridgeMessage(row, ch)
				key := ch + "|" + strings.TrimSpace(toStr(norm["msgId"])) + "|" + strings.TrimSpace(toStr(norm["text"]))
				if seen[key] {
					continue
				}
				seen[key] = true
				merged = append(merged, norm)
			}
			mu.Unlock()
		}(chat)
	}
	wg.Wait()
	if failCnt == len(chats) && len(chats) > 0 {
		w.Header().Set("X-Bridge-Failed-Chats", strings.Join(failList, ","))
		http.Error(w, `{"error":"all channel searches failed"}`, http.StatusBadGateway)
		return
	}
	if len(failList) > 0 {
		w.Header().Set("X-Bridge-Failed-Chats", strings.Join(failList, ","))
	}
	if merged == nil {
		merged = []map[string]any{}
	}
	_ = json.NewEncoder(w).Encode(merged)
}

func toStr(v any) string {
	switch tv := v.(type) {
	case nil:
		return ""
	case string:
		return tv
	case json.Number:
		return tv.String()
	case float64:
		return strconv.FormatFloat(tv, 'f', -1, 64)
	case int:
		return strconv.Itoa(tv)
	case int64:
		return strconv.FormatInt(tv, 10)
	case bool:
		return strconv.FormatBool(tv)
	default:
		return fmt.Sprint(tv)
	}
}

func main() {
	listen := envOr("BRIDGE_LISTEN", "127.0.0.1:18790")
	bridgeToken = strings.TrimSpace(os.Getenv("BRIDGE_TOKEN"))
	if bridgeToken == "" && os.Getenv("ALLOW_INSECURE_NO_AUTH") != "1" {
		log.Fatal("BRIDGE_TOKEN is required (set ALLOW_INSECURE_NO_AUTH=1 only for local debugging)")
	}
	tgcliBin = envOr("TGCLI_BIN", "tgcli")

	mux := http.NewServeMux()
	mux.HandleFunc("/api/tg/health", withAuth(handleHealth))
	mux.HandleFunc("/api/tg/channels", withAuth(handleChannels))
	mux.HandleFunc("/api/tg/search", withAuth(handleSearch))
	mux.HandleFunc("/api/tg/messages", withAuth(handleMessages))

	srv := &http.Server{
		Addr:              listen,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	log.Printf("tg-search-bridge listening on %s (bin=%s, auth=%v)", listen, tgcliBin, bridgeToken != "")
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
}
