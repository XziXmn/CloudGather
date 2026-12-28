package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Allowed silent-principle event types.
var allowedEventTypes = map[string]bool{
	"new_episodes":    true,
	"missing_alert":   true,
	"needs_review":    true,
	"source_expired":  true,
	"credential_warn": true,
	"anti_bot_trip":   true,
}

// Config configures the three outbound notification channels.
type Config struct {
	WebhookURL string
	MuseURL    string
	MuseChatID string
	TGBotToken string
	TGChatID   string
	ProxyURL   string
}

// Event describes one outbound notification payload.
type Event struct {
	Type  string    `json:"type"`
	Title string    `json:"title"`
	Items []string  `json:"items,omitempty"`
	At    time.Time `json:"at"`
}

// FormatText renders a concise Chinese bullet list without Markdown tables or dashes.
func FormatText(ev Event) string {
	var b strings.Builder
	b.WriteString(strings.TrimSpace(ev.Title))
	for _, it := range ev.Items {
		line := strings.TrimSpace(it)
		if line == "" {
			continue
		}
		b.WriteString("\n• ")
		b.WriteString(line)
	}
	return b.String()
}

func redactURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "<invalid-url>"
	}
	if u.Path != "" && u.Path != "/" {
		return u.Scheme + "://" + u.Host + "/<redacted>"
	}
	return u.Scheme + "://" + u.Host
}

func validateHTTPURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("仅支持 http/https 协议的通知地址：%s", redactURL(raw))
	}
	return nil
}

func truncateRunes(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	if maxRunes <= 1 {
		return "…"
	}
	return string(r[:maxRunes-1]) + "…"
}

func newClient(proxyURL string) (*http.Client, *http.Transport) {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if pu := strings.TrimSpace(proxyURL); pu != "" {
		if parsed, err := url.Parse(pu); err == nil {
			tr.Proxy = http.ProxyURL(parsed)
		}
	}
	return &http.Client{
		Transport: tr,
		Timeout:   8 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}, tr
}

// Send dispatches ev to all configured channels concurrently in best-effort mode.
// Unknown event types are silently dropped to respect the quiet notification principle.
func Send(ctx context.Context, cfg Config, ev Event) []error {
	if !allowedEventTypes[strings.TrimSpace(ev.Type)] {
		return nil
	}
	if ev.At.IsZero() {
		ev.At = time.Now()
	}
	text := FormatText(ev)
	client, tr := newClient(cfg.ProxyURL)
	defer tr.CloseIdleConnections()

	type task struct {
		name string
		fn   func(context.Context) error
	}
	var tasks []task
	if wh := strings.TrimSpace(cfg.WebhookURL); wh != "" {
		tasks = append(tasks, task{name: "webhook", fn: func(c context.Context) error {
			if err := validateHTTPURL(wh); err != nil {
				return err
			}
			body, _ := json.Marshal(map[string]any{
				"type":  ev.Type,
				"title": ev.Title,
				"items": ev.Items,
				"text":  text,
				"at":    ev.At.Format(time.RFC3339),
			})
			req, err := http.NewRequestWithContext(c, http.MethodPost, wh, bytes.NewReader(body))
			if err != nil {
				return fmt.Errorf("webhook 请求构造失败：%s", redactURL(wh))
			}
			req.Header.Set("Content-Type", "application/json")
			resp, err := client.Do(req)
			if err != nil {
				return fmt.Errorf("webhook 发送失败：%s", redactURL(wh))
			}
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			if resp.StatusCode >= 400 {
				return fmt.Errorf("webhook 响应异常（HTTP %d）", resp.StatusCode)
			}
			return nil
		}})
	}
	if mu := strings.TrimSpace(cfg.MuseURL); mu != "" {
		tasks = append(tasks, task{name: "muse", fn: func(c context.Context) error {
			if err := validateHTTPURL(mu); err != nil {
				return err
			}
			payload := map[string]any{
				"type":    ev.Type,
				"title":   ev.Title,
				"message": text,
				"items":   ev.Items,
			}
			if cid := strings.TrimSpace(cfg.MuseChatID); cid != "" {
				payload["chatId"] = cid
			}
			body, _ := json.Marshal(payload)
			req, err := http.NewRequestWithContext(c, http.MethodPost, mu, bytes.NewReader(body))
			if err != nil {
				return fmt.Errorf("muse 通知构造失败：%s", redactURL(mu))
			}
			req.Header.Set("Content-Type", "application/json")
			resp, err := client.Do(req)
			if err != nil {
				return fmt.Errorf("muse 通知发送失败：%s", redactURL(mu))
			}
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			if resp.StatusCode >= 400 {
				return fmt.Errorf("muse 通知响应异常（HTTP %d）", resp.StatusCode)
			}
			return nil
		}})
	}
	if tok := strings.TrimSpace(cfg.TGBotToken); tok != "" && strings.TrimSpace(cfg.TGChatID) != "" {
		chatID := strings.TrimSpace(cfg.TGChatID)
		tasks = append(tasks, task{name: "telegram", fn: func(c context.Context) error {
			endpoint := "https://api.telegram.org/bot" + tok + "/sendMessage"
			body, _ := json.Marshal(map[string]any{
				"chat_id":                  chatID,
				"text":                     truncateRunes(text, 4000),
				"disable_web_page_preview": true,
			})
			req, err := http.NewRequestWithContext(c, http.MethodPost, endpoint, bytes.NewReader(body))
			if err != nil {
				return fmt.Errorf("telegram 通知构造失败")
			}
			req.Header.Set("Content-Type", "application/json")
			resp, err := client.Do(req)
			if err != nil {
				return fmt.Errorf("telegram 通知发送失败")
			}
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			if resp.StatusCode >= 400 {
				return fmt.Errorf("telegram 通知响应异常（HTTP %d）", resp.StatusCode)
			}
			return nil
		}})
	}
	if len(tasks) == 0 {
		return nil
	}

	var mu sync.Mutex
	var errs []error
	var wg sync.WaitGroup
	for _, tk := range tasks {
		wg.Add(1)
		go func(t task) {
			defer wg.Done()
			tCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
			defer cancel()
			if err := t.fn(tCtx); err != nil {
				mu.Lock()
				errs = append(errs, err)
				mu.Unlock()
			}
		}(tk)
	}
	wg.Wait()
	return errs
}
