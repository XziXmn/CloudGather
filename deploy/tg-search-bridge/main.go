// Command tg-search-bridge is a minimal Tailscale-only HTTP wrapper around the single
// resident tgcli sync --follow session on Tencent Cloud.
// Zero third-party dependencies: build directly with `go build -o tg-search-bridge .`.
package main

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	maxStdoutBytes = 8 << 20
	maxStderrBytes = 256 << 10
	maxSearchChats = 20
	maxQueryLen    = 256
	maxChatLen     = 128
	healthCacheTTL = 5 * time.Second
)

var (
	bridgeToken string
	tgcliBin    string
	searchSem   = make(chan struct{}, 2) // max 2 concurrent tgcli search/list invocations
	healthSem   = make(chan struct{}, 1) // isolated health slot so slow searches never starve health

	healthMu      sync.Mutex
	healthCached  []byte
	healthExpires time.Time
)

type limitedBuffer struct {
	buf       bytes.Buffer
	max       int
	truncated bool
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	origLen := len(p)
	remain := l.max - l.buf.Len()
	if remain <= 0 {
		l.truncated = true
		return origLen, nil
	}
	if len(p) > remain {
		p = p[:remain]
		l.truncated = true
	}
	_, _ = l.buf.Write(p)
	return origLen, nil
}

func (l *limitedBuffer) Bytes() []byte  { return l.buf.Bytes() }
func (l *limitedBuffer) String() string { return l.buf.String() }

func envOr(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

func writeJSONError(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func hasControlChars(s string) bool {
	return strings.ContainsAny(s, "\x00\r\n")
}

func runTGCLIWithTimeout(parent context.Context, timeout time.Duration, sem chan struct{}, args ...string) ([]byte, error) {
	if timeout <= 0 {
		timeout = 8 * time.Second
	}
	if dl, ok := parent.Deadline(); ok {
		rem := time.Until(dl)
		if rem <= 100*time.Millisecond {
			return nil, context.DeadlineExceeded
		}
		if rem < timeout {
			timeout = rem
		}
	}
	select {
	case sem <- struct{}{}:
		defer func() { <-sem }()
	case <-parent.Done():
		return nil, parent.Err()
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, tgcliBin, args...)
	cmd.WaitDelay = 3 * time.Second
	outBuf := &limitedBuffer{max: maxStdoutBytes}
	errBuf := &limitedBuffer{max: maxStderrBytes}
	cmd.Stdout = outBuf
	cmd.Stderr = errBuf
	if err := cmd.Run(); err != nil {
		if es := strings.TrimSpace(errBuf.String()); es != "" {
			if len(es) > 300 {
				es = es[:300]
			}
			log.Printf("tgcli %v failed: %v | stderr=%s", args[0:min(len(args), 2)], err, es)
		}
		return nil, err
	}
	if outBuf.truncated {
		return nil, fmt.Errorf("tgcli stdout exceeded %d bytes limit", maxStdoutBytes)
	}
	return outBuf.Bytes(), nil
}

func withAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if bridgeToken != "" {
			got := strings.TrimSpace(r.Header.Get("X-Bridge-Token"))
			if subtle.ConstantTimeCompare([]byte(got), []byte(bridgeToken)) != 1 {
				writeJSONError(w, http.StatusUnauthorized, "unauthorized")
				return
			}
		} else if os.Getenv("ALLOW_INSECURE_NO_AUTH") != "1" {
			writeJSONError(w, http.StatusServiceUnavailable, "bridge token not configured")
			return
		}
		if r.Method != http.MethodGet {
			writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		next(w, r)
	}
}

func decodeJSONUseNumberStrict(raw []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return errors.New("trailing non-whitespace data after JSON payload")
	}
	return nil
}

func parseTGCLIList(raw []byte) ([]map[string]any, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return []map[string]any{}, nil
	}
	var candidates [][]byte
	// Only consider line-start '[' / '{' offsets so log lines containing "[INFO]" or "cfg={...}"
	// never shadow the real JSON payload or cause O(N^2) decoding amplification.
	for i := 0; i < len(trimmed); {
		j := i
		for j < len(trimmed) && (trimmed[j] == ' ' || trimmed[j] == '\t' || trimmed[j] == '\r') {
			j++
		}
		if j < len(trimmed) && (trimmed[j] == '[' || trimmed[j] == '{') {
			candidates = append(candidates, bytes.TrimSpace(trimmed[j:]))
		}
		nl := bytes.IndexByte(trimmed[i:], '\n')
		if nl < 0 {
			break
		}
		i += nl + 1
	}
	var explicitErr error
	for _, cand := range candidates {
		if len(cand) == 0 {
			continue
		}
		if cand[0] == '[' {
			var rows []map[string]any
			if err := decodeJSONAllowTrailingLog(cand, &rows); err == nil {
				if rows == nil {
					rows = []map[string]any{}
				}
				return rows, nil
			}
		}
		if cand[0] == '{' {
			var obj map[string]any
			if err := decodeJSONAllowTrailingLog(cand, &obj); err == nil {
				if okVal, hasOK := obj["ok"].(bool); hasOK && !okVal {
					msg := "tgcli returned ok=false"
					for _, ek := range []string{"error", "err", "message"} {
						if s, ok := obj[ek].(string); ok && strings.TrimSpace(s) != "" {
							msg = strings.TrimSpace(s)
							break
						}
					}
					explicitErr = errors.New(msg)
					continue
				}
				for _, ek := range []string{"error", "err"} {
					if s, ok := obj[ek].(string); ok && strings.TrimSpace(s) != "" {
						explicitErr = errors.New(strings.TrimSpace(s))
						break
					} else if m, ok := obj[ek].(map[string]any); ok && len(m) > 0 {
						explicitErr = errors.New("tgcli returned error object")
						break
					}
				}
				if explicitErr != nil {
					return nil, explicitErr
				}
				for _, key := range []string{"messages", "channels", "items", "data", "results"} {
					if arr, ok := obj[key].([]any); ok {
						rows := make([]map[string]any, 0, len(arr))
						for _, it := range arr {
							if m, ok := it.(map[string]any); ok {
								rows = append(rows, m)
							}
						}
						return rows, nil
					}
					if nested, ok := obj[key].(map[string]any); ok {
						for _, nk := range []string{"messages", "channels", "items", "list"} {
							if arr, ok := nested[nk].([]any); ok {
								rows := make([]map[string]any, 0, len(arr))
								for _, it := range arr {
									if m, ok := it.(map[string]any); ok {
										rows = append(rows, m)
									}
								}
								return rows, nil
							}
						}
					}
				}
				if len(obj) == 0 {
					return []map[string]any{}, nil
				}
			}
		}
	}
	if explicitErr != nil {
		return nil, explicitErr
	}
	return nil, errors.New("invalid JSON list output from tgcli")
}

func handleHealth(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	healthMu.Lock()
	if len(healthCached) > 0 && now.Before(healthExpires) {
		cp := append([]byte(nil), healthCached...)
		healthMu.Unlock()
		_, _ = w.Write(cp)
		return
	}
	healthMu.Unlock()

	raw, err := runTGCLIWithTimeout(r.Context(), 8*time.Second, healthSem, "doctor", "--json")
	if err != nil {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "detail": "tgcli doctor failed"})
		return
	}
	trimmed := bytes.TrimSpace(raw)
	var healthJSON []byte
	okVal := false
	parsedOK := false
	for i := 0; i < len(trimmed); {
		j := i
		for j < len(trimmed) && (trimmed[j] == ' ' || trimmed[j] == '\t' || trimmed[j] == '\r') {
			j++
		}
		if j < len(trimmed) && trimmed[j] == '{' {
			cand := bytes.TrimSpace(trimmed[j:])
			var obj map[string]any
			if err := decodeJSONAllowTrailingLog(cand, &obj); err == nil {
				parsedOK = true
				okVal = true
				if b, exists := obj["ok"].(bool); exists {
					okVal = b
				}
				healthJSON, _ = json.Marshal(obj)
				break
			}
		}
		nl := bytes.IndexByte(trimmed[i:], '\n')
		if nl < 0 {
			break
		}
		i += nl + 1
	}
	if !parsedOK {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "detail": "tgcli returned non-JSON output"})
		return
	}
	detail := "tgcli ready"
	if !okVal {
		detail = "tgcli doctor reported unhealthy"
	}
	payload, _ := json.Marshal(map[string]any{"ok": okVal, "detail": detail, "raw": json.RawMessage(healthJSON)})
	healthMu.Lock()
	healthCached = payload
	healthExpires = time.Now().Add(healthCacheTTL)
	healthMu.Unlock()
	_, _ = w.Write(payload)
}

func extractEntityURLs(row map[string]any) []string {
	ents, ok := row["entities"].([]any)
	if !ok {
		return nil
	}
	var urls []string
	seen := make(map[string]bool)
	for _, it := range ents {
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}
		u := strings.TrimSpace(html.UnescapeString(toStr(m["url"])))
		if u == "" || seen[u] {
			continue
		}
		seen[u] = true
		urls = append(urls, u)
	}
	return urls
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
	text := firstStr("text", "message", "body", "content")
	caption := strings.TrimSpace(toStr(row["caption"]))
	if caption != "" && !strings.Contains(text, caption) {
		if text != "" {
			text += "\n" + caption
		} else {
			text = caption
		}
	}
	text = html.UnescapeString(text)
	for _, eu := range extractEntityURLs(row) {
		if !strings.Contains(text, eu) {
			if text != "" {
				text += "\n" + eu
			} else {
				text = eu
			}
		}
	}
	return map[string]any{
		"chatId":  firstStr("chatId", "chat_id", "peerId", "peer_id"),
		"chatRef": chatRef,
		"msgId":   firstStr("msgId", "msg_id", "message_id", "id"),
		"text":    text,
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
	raw, err := runTGCLIWithTimeout(r.Context(), 10*time.Second, searchSem, "channels", "list", "--json")
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "channels list failed")
		return
	}
	rows, err := parseTGCLIList(raw)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "channels list returned invalid JSON")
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
	if chat == "" || len(chat) > maxChatLen || hasControlChars(chat) {
		writeJSONError(w, http.StatusBadRequest, "chat is invalid or missing")
		return
	}
	after := strings.TrimSpace(r.URL.Query().Get("after"))
	if !validateRFC3339Optional(after) {
		writeJSONError(w, http.StatusBadRequest, "after must be RFC3339 timestamp")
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
	raw, err := runTGCLIWithTimeout(r.Context(), 10*time.Second, searchSem, args...)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "messages list failed")
		return
	}
	rows, err := parseTGCLIList(raw)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "messages list returned invalid JSON")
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
	if query == "" || len(query) > maxQueryLen || hasControlChars(query) {
		writeJSONError(w, http.StatusBadRequest, "q is invalid or missing")
		return
	}
	chatsRaw := strings.TrimSpace(r.URL.Query().Get("chats"))
	after := strings.TrimSpace(r.URL.Query().Get("after"))
	if !validateRFC3339Optional(after) {
		writeJSONError(w, http.StatusBadRequest, "after must be RFC3339 timestamp")
		return
	}
	limit := r.URL.Query().Get("limit")
	if n, err := strconv.Atoi(limit); err != nil || n <= 0 || n > 100 {
		limit = "30"
	}
	seenChat := make(map[string]bool)
	var chats []string
	for _, c := range strings.Split(chatsRaw, ",") {
		t := strings.TrimSpace(c)
		if t == "" || seenChat[t] {
			continue
		}
		if len(t) > maxChatLen || hasControlChars(t) {
			writeJSONError(w, http.StatusBadRequest, "invalid chat identifier")
			return
		}
		seenChat[t] = true
		chats = append(chats, t)
		if len(chats) >= maxSearchChats {
			break
		}
	}
	if len(chats) == 0 {
		writeJSONError(w, http.StatusBadRequest, "chats is required")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 18*time.Second)
	defer cancel()

	jobs := make(chan string, len(chats))
	for _, ch := range chats {
		jobs <- ch
	}
	close(jobs)

	var (
		mu       sync.Mutex
		merged   []map[string]any
		seen     = make(map[string]bool)
		failCnt  int
		failList []string
		wg       sync.WaitGroup
	)
	workers := 2
	if len(chats) < workers {
		workers = len(chats)
	}
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ch := range jobs {
				if ctx.Err() != nil {
					mu.Lock()
					failCnt++
					failList = append(failList, ch)
					mu.Unlock()
					continue
				}
				args := []string{"messages", "search", "--query=" + query, "--chat=" + ch, "--source=both", "--limit=" + limit, "--json"}
				if after != "" {
					args = append(args, "--after="+after)
				}
				raw, err := runTGCLIWithTimeout(ctx, 8*time.Second, searchSem, args...)
				if err != nil {
					mu.Lock()
					failCnt++
					failList = append(failList, ch)
					mu.Unlock()
					continue
				}
				rows, perr := parseTGCLIList(raw)
				if perr != nil {
					mu.Lock()
					failCnt++
					failList = append(failList, ch)
					mu.Unlock()
					continue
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
			}
		}()
	}
	wg.Wait()
	if failCnt == len(chats) && len(chats) > 0 {
		w.Header().Set("X-Bridge-Failed-Chats", strings.Join(failList, ","))
		writeJSONError(w, http.StatusBadGateway, "all channel searches failed")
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
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()

	log.Printf("tg-search-bridge listening on %s (bin=%s, auth=%v)", listen, tgcliBin, bridgeToken != "")
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
}

func decodeJSONAllowTrailingLog(raw []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	rest := raw[dec.InputOffset():]
	if len(bytes.TrimSpace(rest)) == 0 {
		return nil
	}
	// Accept trailing non-JSON log lines separated by newline, reject truncated/garbage JSON fragments.
	if rest[0] == '\n' || (rest[0] == '\r' && len(rest) > 1 && rest[1] == '\n') {
		tr := bytes.TrimSpace(rest)
		if len(tr) > 0 && tr[0] != ',' && tr[0] != ':' && tr[0] != '}' && tr[0] != ']' {
			return nil
		}
	}
	return errors.New("unexpected trailing tokens")
}
