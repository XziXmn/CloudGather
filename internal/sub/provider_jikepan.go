// Native pure-Go jikepan (即刻盘) discovery provider modeled after fish2018/pansou plugin/jikepan.
package sub

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

type JikepanProvider struct {
	db    *store.DB
	cache *siteResultCache
}

func NewJikepanProvider(db *store.DB) *JikepanProvider {
	return &JikepanProvider{db: db, cache: newSiteResultCache(defaultSiteCacheTTL, 128)}
}

func (p *JikepanProvider) Name() string { return "jikepan" }

func (p *JikepanProvider) ResetCache() { p.cache.clear() }

func (p *JikepanProvider) Health(_ context.Context) ProviderHealth {
	cfg := resolveSiteConfig(p.db, "ext_src_jikepan", "https://api.jikepan.xyz", false, 2, 10)
	if !cfg.Enabled {
		return ProviderHealth{Name: p.Name(), Healthy: false, Detail: "已在插件中停用"}
	}
	return ProviderHealth{Name: p.Name(), Healthy: true, Detail: "就绪（免登录）"}
}

func (p *JikepanProvider) Search(ctx context.Context, q SearchQuery) ([]Candidate, error) {
	cfg := resolveSiteConfig(p.db, "ext_src_jikepan", "https://api.jikepan.xyz", false, 2, 10)
	if !cfg.Enabled && !q.DirectTest {
		return nil, nil
	}
	kw := strings.TrimSpace(q.Keyword)
	if kw == "" {
		return nil, nil
	}
	cacheKey := fmt.Sprintf("jikepan|%s|%s|%d", cfg.BaseURL, kw, cfg.MaxResults)
	if !q.DirectTest {
		if cached, ok := p.cache.get(cacheKey); ok {
			for i := range cached {
				cached[i].SubscriptionID = q.SubscriptionID
			}
			return cached, nil
		}
	}
	timeout := time.Duration(cfg.TimeoutSec) * time.Second
	if timeout <= 0 || timeout > 5*time.Second {
		timeout = 5 * time.Second
	}
	client, err := newSiteHTTPClient(cfg.effectiveProxy(), timeout, false)
	if err != nil {
		return nil, err
	}
	payload, _ := json.Marshal(map[string]any{"name": kw, "is_all": false})
	target := cfg.BaseURL
	if !strings.HasSuffix(strings.ToLower(target), "/search") {
		target += "/search"
	}
	body, status, err := sitePOSTJSON(ctx, client, target, "https://jikepan.xyz/", payload, defaultSiteMaxBodySize)
	if err != nil {
		low := strings.ToLower(err.Error())
		if strings.Contains(low, "timeout") || strings.Contains(low, "deadline exceeded") {
			return nil, fmt.Errorf("即刻盘连接超时（站点可能已下线或需更换镜像地址）")
		}
		if strings.Contains(low, "eof") || strings.Contains(low, "handshake") || strings.Contains(low, "tls") {
			return nil, fmt.Errorf("即刻盘域名连接失败（TLS/EOF，站点可能已下线或需更换镜像地址）")
		}
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("即刻盘搜索返回 HTTP %d", status)
	}
	var resp struct {
		Msg  string `json:"msg"`
		List []struct {
			Name  string `json:"name"`
			Links []struct {
				Service string `json:"service"`
				Link    string `json:"link"`
				Pwd     string `json:"pwd"`
			} `json:"links"`
		} `json:"list"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("即刻盘响应解析失败")
	}
	if resp.Msg != "" && !strings.EqualFold(resp.Msg, "success") {
		return nil, fmt.Errorf("即刻盘接口异常：%s", resp.Msg)
	}
	var out []Candidate
	for i, it := range resp.List {
		originRef := fmt.Sprintf("jikepan:%d", i)
		for _, lnk := range it.Links {
			if c, ok := makeSiteCandidate(q.SubscriptionID, "jikepan", originRef, it.Name, lnk.Link, lnk.Pwd, -1, 0); ok {
				out = append(out, c)
				if len(out) >= cfg.MaxResults*2 {
					break
				}
			}
		}
		if len(out) >= cfg.MaxResults*2 {
			break
		}
	}
	out = dedupeCandidates(out)
	if len(out) > 0 {
		p.cache.set(cacheKey, out)
	}
	return out, nil
}
