package sub

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

// TGBridgeMessage represents one message returned by Tencent Cloud tg-search-bridge.
type TGBridgeMessage struct {
	ChatID   string `json:"chatId"`
	ChatRef  string `json:"chatRef"`
	MsgID    string `json:"msgId"`
	Text     string `json:"text"`
	DateISO  string `json:"date"`
}

// TGBridgeChannel represents one synced Telegram channel from tgcli.
type TGBridgeChannel struct {
	ChatRef string `json:"chatRef"`
	Title   string `json:"title"`
}

// TGBridgeClient communicates with the Tailscale-only tg-search-bridge service.
type TGBridgeClient struct {
	base   string
	token  string
	client *http.Client
}

func NewTGBridgeClient(baseURL, token string) *TGBridgeClient {
	return &TGBridgeClient{
		base:  strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		token: strings.TrimSpace(token),
		client: &http.Client{
			Timeout: 20 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

func (c *TGBridgeClient) getJSON(ctx context.Context, pathWithQuery string, out any) error {
	if c.base == "" {
		return fmt.Errorf("未配置 tg-search-bridge 服务地址")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+pathWithQuery, nil)
	if err != nil {
		return err
	}
	if c.token != "" {
		req.Header.Set("X-Bridge-Token", c.token)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("tg-search-bridge 请求失败")
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("tg-search-bridge 返回异常（HTTP %d）", resp.StatusCode)
	}
	if out != nil {
		return json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(out)
	}
	return nil
}

func (c *TGBridgeClient) Health(ctx context.Context) (bool, string) {
	if c.base == "" {
		return false, "未配置桥接地址"
	}
	var resp struct {
		OK     bool   `json:"ok"`
		Detail string `json:"detail"`
	}
	if err := c.getJSON(ctx, "/api/tg/health", &resp); err != nil {
		return false, err.Error()
	}
	return resp.OK, resp.Detail
}

func (c *TGBridgeClient) Channels(ctx context.Context) ([]TGBridgeChannel, error) {
	var out []TGBridgeChannel
	if err := c.getJSON(ctx, "/api/tg/channels", &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *TGBridgeClient) Search(ctx context.Context, query string, chats []string, afterISO string, limit int) ([]TGBridgeMessage, error) {
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	q := url.Values{}
	q.Set("q", query)
	if len(chats) > 0 {
		q.Set("chats", strings.Join(chats, ","))
	}
	if afterISO != "" {
		q.Set("after", afterISO)
	}
	q.Set("limit", fmt.Sprintf("%d", limit))
	var out []TGBridgeMessage
	if err := c.getJSON(ctx, "/api/tg/search?"+q.Encode(), &out); err != nil {
		return nil, err
	}
	return out, nil
}

// TGSearchProvider adapts tg-search-bridge + enabled tg_source_channels to SearchProvider.
type TGSearchProvider struct {
	db *store.DB
}

func NewTGSearchProvider(db *store.DB) *TGSearchProvider {
	return &TGSearchProvider{db: db}
}

func (p *TGSearchProvider) Name() string { return "tg" }

func (p *TGSearchProvider) client() *TGBridgeClient {
	sys, _ := p.db.GetSystemSettings()
	return NewTGBridgeClient(sys.TgBridgeURL, sys.TgBridgeToken)
}

func (p *TGSearchProvider) Health(ctx context.Context) ProviderHealth {
	ok, detail := p.client().Health(ctx)
	return ProviderHealth{Name: p.Name(), Healthy: ok, Detail: detail}
}

func (p *TGSearchProvider) Search(ctx context.Context, q SearchQuery) ([]Candidate, error) {
	sys, _ := p.db.GetSystemSettings()
	if strings.TrimSpace(sys.TgBridgeURL) == "" {
		return nil, nil
	}
	channels, err := p.db.ListTGSourceChannels(true)
	if err != nil || len(channels) == 0 {
		return nil, err
	}
	chats := make([]string, 0, len(channels))
	for _, ch := range channels {
		chats = append(chats, ch.ChatRef)
	}
	after := q.AfterISO
	if after == "" {
		after = time.Now().UTC().AddDate(0, 0, -14).Format(time.RFC3339)
	} else if t, perr := time.Parse(time.RFC3339, after); perr == nil {
		// Rewind 10 minutes to tolerate minor clock skew between Cirro and tg-search-bridge.
		after = t.UTC().Add(-10 * time.Minute).Format(time.RFC3339)
	}
	kws := []string{strings.TrimSpace(q.Keyword)}
	for _, al := range q.Aliases {
		t := strings.TrimSpace(al)
		if t != "" && !strings.EqualFold(t, kws[0]) {
			kws = append(kws, t)
		}
	}
	seenFP := make(map[string]bool)
	var out []Candidate
	client := NewTGBridgeClient(sys.TgBridgeURL, sys.TgBridgeToken)
	for _, kw := range kws {
		if kw == "" {
			continue
		}
		msgs, err := client.Search(ctx, kw, chats, after, q.Limit)
		if err != nil {
			return out, err
		}
		for _, m := range msgs {
			ref := m.ChatRef
			if ref == "" {
				ref = m.ChatID
			}
			for _, c := range ParseTGMessage(ref, m.MsgID, m.Text) {
				if seenFP[c.Fingerprint] {
					continue
				}
				seenFP[c.Fingerprint] = true
				c.SubscriptionID = q.SubscriptionID
				out = append(out, c)
			}
		}
		if len(out) > 0 {
			break
		}
	}
	return out, nil
}
