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
	ChatID  string `json:"chatId"`
	ChatRef string `json:"chatRef"`
	MsgID   string `json:"msgId"`
	Text    string `json:"text"`
	DateISO string `json:"date"`
}

// TGBridgeClient communicates with the Tailscale-only tg-search-bridge service.
type TGBridgeClient struct {
	base   string
	token  string
	client *http.Client
}

func NewTGBridgeClient(baseURL, token string) *TGBridgeClient {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = store.NewSafeDialContext(true)
	return &TGBridgeClient{
		base:  strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		token: strings.TrimSpace(token),
		client: &http.Client{
			Timeout:   20 * time.Second,
			Transport: tr,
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
	targetURL := c.base + pathWithQuery
	if err := validateOutboundTargetURL(targetURL); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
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
	defer drainAndClose(resp.Body)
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
	hCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var resp struct {
		OK     bool   `json:"ok"`
		Detail string `json:"detail"`
	}
	if err := c.getJSON(hCtx, "/api/tg/health", &resp); err != nil {
		return false, err.Error()
	}
	return resp.OK, resp.Detail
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

// TGSearchProvider supports both public Telegram web preview (t.me/s/, default zero-login mode)
// and optional external tg-search-bridge mode configured via built-in plugin ext_src_tg.
type TGSearchProvider struct {
	db    *store.DB
	cache *siteResultCache
}

func NewTGSearchProvider(db *store.DB) *TGSearchProvider {
	return &TGSearchProvider{
		db:    db,
		cache: newSiteResultCache(defaultSiteCacheTTL, 128),
	}
}

func (p *TGSearchProvider) Name() string { return "tg" }

func (p *TGSearchProvider) ResetCache() {
	if p.cache != nil {
		p.cache.clear()
	}
}

func (p *TGSearchProvider) client() *TGBridgeClient {
	sys, _ := p.db.GetSystemSettings()
	return NewTGBridgeClient(sys.TgBridgeURL, sys.TgBridgeToken)
}

func resolveTGMode(cfg SitePluginConfig, db *store.DB) string {
	mode := strings.ToLower(strings.TrimSpace(cfgString(cfg.Raw["mode"])))
	if mode == "bridge" || mode == "public_web" {
		return mode
	}
	if db != nil {
		if sys, err := db.GetSystemSettings(); err == nil && strings.TrimSpace(sys.TgBridgeURL) != "" {
			return "bridge"
		}
	}
	return "public_web"
}

func (p *TGSearchProvider) Health(ctx context.Context) ProviderHealth {
	cfg := resolveSiteConfig(p.db, "ext_src_tg", "https://t.me/s", true, 1, 20)
	if !cfg.Enabled {
		return ProviderHealth{Name: p.Name(), Healthy: false, Detail: "已在插件中停用"}
	}
	mode := resolveTGMode(cfg, p.db)
	if mode == "bridge" {
		ok, detail := p.client().Health(ctx)
		return ProviderHealth{Name: p.Name(), Healthy: ok, Detail: detail}
	}
	channels, err := p.db.ListTGSourceChannels(true)
	if err != nil {
		return ProviderHealth{Name: p.Name(), Healthy: false, Detail: "读取频道池失败"}
	}
	if len(channels) == 0 {
		return ProviderHealth{Name: p.Name(), Healthy: false, Detail: "未添加公开频道（可一键导入推荐频道）"}
	}
	return ProviderHealth{Name: p.Name(), Healthy: true, Detail: fmt.Sprintf("公开直连就绪（%d 个启用频道）", len(channels))}
}

func (p *TGSearchProvider) Search(ctx context.Context, q SearchQuery) ([]Candidate, error) {
	cfg := resolveSiteConfig(p.db, "ext_src_tg", "https://t.me/s", true, 1, 20)
	if !cfg.Enabled && !q.DirectTest {
		return nil, nil
	}
	channels, err := p.db.ListTGSourceChannels(true)
	if err != nil {
		return nil, err
	}
	if len(channels) == 0 {
		if q.DirectTest {
			return nil, fmt.Errorf("尚未添加启用的 Telegram 频道，请先在配置中一键导入精选频道")
		}
		return nil, nil
	}
	mode := resolveTGMode(cfg, p.db)
	if mode != "bridge" {
		return p.searchPublicWeb(ctx, cfg, channels, q)
	}
	return p.searchBridge(ctx, channels, q)
}

func (p *TGSearchProvider) searchBridge(ctx context.Context, channels []store.TGSourceChannel, q SearchQuery) ([]Candidate, error) {
	sys, _ := p.db.GetSystemSettings()
	if strings.TrimSpace(sys.TgBridgeURL) == "" {
		return nil, nil
	}
	chats := make([]string, 0, len(channels))
	tagMap := make(map[string][]string, len(channels))
	titleMap := make(map[string]string, len(channels))
	for _, ch := range channels {
		chats = append(chats, ch.ChatRef)
		slug := strings.ToLower(NormalizeTGChannelSlug(ch.ChatRef))
		tagMap[slug] = ch.DriveTags
		titleMap[slug] = ch.Title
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
			slug := strings.ToLower(NormalizeTGChannelSlug(ref))
			tags := tagMap[slug]
			sharerLabel := tgChannelSharerLabel(titleMap[slug], ref)
			for _, c := range ParseTGMessage(ref, m.MsgID, m.Text) {
				if !matchDriveTags(c.Kind, tags) {
					continue
				}
				if seenFP[c.Fingerprint] {
					continue
				}
				seenFP[c.Fingerprint] = true
				setCandidateSharer(&c, sharerLabel)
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
