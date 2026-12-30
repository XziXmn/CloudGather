// Native pure-Go hunhepan (混合盘) discovery provider modeled after fish2018/pansou plugin/hunhepan.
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

type HunhepanProvider struct {
	db    *store.DB
	cache *siteResultCache
}

func NewHunhepanProvider(db *store.DB) *HunhepanProvider {
	return &HunhepanProvider{db: db, cache: newSiteResultCache(defaultSiteCacheTTL, 128)}
}

func (p *HunhepanProvider) Name() string { return "hunhepan" }

func (p *HunhepanProvider) ResetCache() { p.cache.clear() }

func (p *HunhepanProvider) Health(_ context.Context) ProviderHealth {
	cfg := resolveSiteConfig(p.db, "ext_src_hunhepan", "https://hunhepan.com", false, 2, 10)
	if !cfg.Enabled {
		return ProviderHealth{Name: p.Name(), Healthy: false, Detail: "已在插件中停用"}
	}
	return ProviderHealth{Name: p.Name(), Healthy: true, Detail: "就绪（免登录）"}
}

func (p *HunhepanProvider) Search(ctx context.Context, q SearchQuery) ([]Candidate, error) {
	cfg := resolveSiteConfig(p.db, "ext_src_hunhepan", "https://hunhepan.com", false, 2, 10)
	if !cfg.Enabled && !q.DirectTest {
		return nil, nil
	}
	kw := strings.TrimSpace(q.Keyword)
	if kw == "" {
		return nil, nil
	}
	cacheKey := fmt.Sprintf("hunhepan|%s|%s|%d", cfg.BaseURL, kw, cfg.MaxResults)
	if !q.DirectTest {
		if cached, ok := p.cache.get(cacheKey); ok {
			for i := range cached {
				cached[i].SubscriptionID = q.SubscriptionID
			}
			return cached, nil
		}
	}
	client, err := newSiteHTTPClient(cfg.effectiveProxy(), time.Duration(cfg.TimeoutSec)*time.Second, false)
	if err != nil {
		return nil, err
	}
	reqBody, _ := json.Marshal(map[string]any{
		"page":         1,
		"q":            kw,
		"user":         "",
		"exact":        false,
		"format":       []string{},
		"share_time":   "",
		"size":         30,
		"type":         "123PAN",
		"exclude_user": []string{},
		"adv_params": map[string]any{
			"wechat_pwd": "",
			"platform":   "pc",
		},
	})
	endpoint := cfg.BaseURL + "/open/search/disk"
	body, status, err := sitePOSTJSON(ctx, client, endpoint, cfg.BaseURL+"/search", reqBody, defaultSiteMaxBodySize)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		var errResp struct {
			Msg string `json:"msg"`
		}
		if json.Unmarshal(body, &errResp) == nil && strings.TrimSpace(errResp.Msg) != "" {
			return nil, fmt.Errorf("混合盘接口拒绝（HTTP %d）：%s", status, strings.TrimSpace(errResp.Msg))
		}
		return nil, fmt.Errorf("混合盘搜索返回 HTTP %d", status)
	}
	var resp struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			List []struct {
				DiskID   string `json:"disk_id"`
				DiskName string `json:"disk_name"`
				DiskPass string `json:"disk_pass"`
				DiskType string `json:"disk_type"`
				Link     string `json:"link"`
			} `json:"list"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("混合盘响应解析失败")
	}
	if resp.Code != 200 {
		return nil, fmt.Errorf("混合盘接口返回 code=%d：%s", resp.Code, resp.Msg)
	}
	var out []Candidate
	for i, it := range resp.Data.List {
		title := stripHTMLTags(it.DiskName)
		if title == "" {
			title = kw
		}
		originRef := fmt.Sprintf("hunhepan:%s", it.DiskID)
		if it.DiskID == "" {
			originRef = fmt.Sprintf("hunhepan:%d", i)
		}
		if c, ok := makeSiteCandidate(q.SubscriptionID, "hunhepan", originRef, title, it.Link, it.DiskPass, -1, 0); ok {
			out = append(out, c)
			if len(out) >= cfg.MaxResults {
				break
			}
		}
	}
	out = dedupeCandidates(out)
	if len(out) > 0 {
		p.cache.set(cacheKey, out)
	}
	return out, nil
}
