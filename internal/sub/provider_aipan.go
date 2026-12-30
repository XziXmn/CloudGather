// Native pure-Go aipan (爱盘) discovery provider modeled after fish2018/pansou plugin/aipan.
package sub

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

type AipanProvider struct {
	db    *store.DB
	cache *siteResultCache
}

func NewAipanProvider(db *store.DB) *AipanProvider {
	return &AipanProvider{db: db, cache: newSiteResultCache(defaultSiteCacheTTL, 128)}
}

func (p *AipanProvider) Name() string { return "aipan" }

func (p *AipanProvider) ResetCache() { p.cache.clear() }

func (p *AipanProvider) Health(_ context.Context) ProviderHealth {
	cfg := resolveSiteConfig(p.db, "ext_src_aipan", "https://www.aipan.me", false, 2, 8)
	if !cfg.Enabled {
		return ProviderHealth{Name: p.Name(), Healthy: false, Detail: "已在插件中停用"}
	}
	return ProviderHealth{Name: p.Name(), Healthy: true, Detail: "就绪（免登录）"}
}

func (p *AipanProvider) Search(ctx context.Context, q SearchQuery) ([]Candidate, error) {
	cfg := resolveSiteConfig(p.db, "ext_src_aipan", "https://www.aipan.me", false, 2, 8)
	if !cfg.Enabled && !q.DirectTest {
		return nil, nil
	}
	kw := strings.TrimSpace(q.Keyword)
	if kw == "" {
		return nil, nil
	}
	cacheKey := fmt.Sprintf("aipan|%s|%s|%d", cfg.BaseURL, kw, cfg.MaxResults)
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
	target := cfg.BaseURL + "/api/movies/search?q=" + url.QueryEscape(kw)
	body, status, err := siteGET(ctx, client, target, cfg.BaseURL+"/", defaultSiteMaxBodySize)
	if err != nil {
		return nil, err
	}
	if status == http.StatusTooManyRequests {
		return nil, fmt.Errorf("爱盘触发访问限流（HTTP 429），请稍后重试或切换代理出口")
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("爱盘搜索返回 HTTP %d", status)
	}
	var sr struct {
		Movies []struct {
			ID    string `json:"id"`
			Title string `json:"title"`
			Year  int    `json:"year"`
		} `json:"movies"`
	}
	if err := json.Unmarshal(body, &sr); err != nil {
		return nil, fmt.Errorf("爱盘搜索响应解析失败")
	}
	items := sr.Movies
	if len(items) > cfg.MaxResults {
		items = items[:cfg.MaxResults]
	}
	type itemRes struct {
		cands []Candidate
	}
	resCh := make(chan itemRes, len(items))
	sem := make(chan struct{}, 3)
	var wg sync.WaitGroup
	for _, it := range items {
		id := strings.TrimSpace(it.ID)
		if id == "" {
			continue
		}
		title := strings.TrimSpace(it.Title)
		if it.Year > 0 && !strings.Contains(title, fmt.Sprintf("%d", it.Year)) {
			title = fmt.Sprintf("%s (%d)", title, it.Year)
		}
		wg.Add(1)
		go func(mid, mtitle string) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			dURL := cfg.BaseURL + "/api/movies/detail/" + url.PathEscape(mid)
			dBody, dStatus, derr := siteGET(ctx, client, dURL, cfg.BaseURL+"/movie/"+url.PathEscape(mid), defaultSiteMaxBodySize)
			if derr != nil || dStatus != http.StatusOK {
				return
			}
			var detail struct {
				Title    string `json:"title"`
				PanLinks []struct {
					Kind      string `json:"kind"`
					URL       string `json:"url"`
					Title     string `json:"title"`
					SizeLabel string `json:"sizeLabel"`
				} `json:"panLinks"`
				Resources []struct {
					Kind      string `json:"kind"`
					URL       string `json:"url"`
					Name      string `json:"name"`
					SizeLabel string `json:"sizeLabel"`
				} `json:"resources"`
			}
			if json.Unmarshal(dBody, &detail) != nil {
				return
			}
			baseTitle := strings.TrimSpace(detail.Title)
			if baseTitle == "" {
				baseTitle = mtitle
			}
			originRef := "aipan:" + mid
			var list []Candidate
			for _, pl := range detail.PanLinks {
				label := strings.TrimSpace(pl.Title)
				if label == "" {
					label = baseTitle
				}
				pass := extractPassCodeNear(pl.URL, pl.Title, 0, 0)
				if c, ok := makeSiteCandidate(q.SubscriptionID, "aipan", originRef, label, pl.URL, pass, -1, parseHumanBytes(pl.SizeLabel)); ok {
					list = append(list, c)
				}
			}
			for _, r := range detail.Resources {
				label := strings.TrimSpace(r.Name)
				if label == "" {
					label = baseTitle
				}
				pass := extractPassCodeNear(r.URL, r.Name, 0, 0)
				if c, ok := makeSiteCandidate(q.SubscriptionID, "aipan", originRef, label, r.URL, pass, -1, parseHumanBytes(r.SizeLabel)); ok {
					list = append(list, c)
				}
			}
			resCh <- itemRes{cands: list}
		}(id, title)
	}
	wg.Wait()
	close(resCh)
	var out []Candidate
	for r := range resCh {
		out = append(out, r.cands...)
	}
	out = dedupeCandidates(out)
	if len(out) > 0 {
		p.cache.set(cacheKey, out)
	}
	return out, nil
}
