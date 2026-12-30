// Native pure-Go erxiao (二小影视) discovery provider modeled after fish2018/pansou plugin/erxiao.
package sub

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/html"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

var erxiaoMirrorFallbacks = []string{
	"https://www.2xiaopan.top",
	"https://www.wexwp.cc",
}

type ErxiaoProvider struct {
	db    *store.DB
	cache *siteResultCache
}

func NewErxiaoProvider(db *store.DB) *ErxiaoProvider {
	return &ErxiaoProvider{db: db, cache: newSiteResultCache(defaultSiteCacheTTL, 128)}
}

func (p *ErxiaoProvider) Name() string { return "erxiao" }

func (p *ErxiaoProvider) ResetCache() { p.cache.clear() }

func (p *ErxiaoProvider) Health(_ context.Context) ProviderHealth {
	cfg := resolveSiteConfig(p.db, "ext_src_erxiao", "https://www.2xiaopan.one", false, 3, 6)
	if !cfg.Enabled {
		return ProviderHealth{Name: p.Name(), Healthy: false, Detail: "已在插件中停用"}
	}
	return ProviderHealth{Name: p.Name(), Healthy: true, Detail: "就绪（支持自动镜像切换）"}
}

func (p *ErxiaoProvider) Search(ctx context.Context, q SearchQuery) ([]Candidate, error) {
	cfg := resolveSiteConfig(p.db, "ext_src_erxiao", "https://www.2xiaopan.one", false, 3, 6)
	if !cfg.Enabled && !q.DirectTest {
		return nil, nil
	}
	kw := strings.TrimSpace(q.Keyword)
	if kw == "" {
		return nil, nil
	}
	cacheKey := fmt.Sprintf("erxiao|%s|%s|%d", cfg.BaseURL, kw, cfg.MaxResults)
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

	bases := []string{cfg.BaseURL}
	// Only append mirror fallbacks when using default/public domain (skip in isolated httptest servers).
	if strings.Contains(cfg.BaseURL, "2xiaopan.one") || strings.Contains(cfg.BaseURL, "wexwp.cc") || strings.Contains(cfg.BaseURL, "2xiaopan.top") {
		for _, m := range erxiaoMirrorFallbacks {
			if !strings.EqualFold(m, cfg.BaseURL) {
				bases = append(bases, m)
			}
		}
	}

	type searchItem struct {
		title string
		href  string
		base  string
	}
	var items []searchItem
	var lastErr error
	for _, base := range bases {
		sURL := fmt.Sprintf("%s/index.php/vod/search/wd/%s.html", strings.TrimRight(base, "/"), url.PathEscape(kw))
		body, status, ferr := siteGET(ctx, client, sURL, base+"/", defaultSiteMaxBodySize)
		if ferr != nil {
			lastErr = ferr
			continue
		}
		if status != http.StatusOK {
			lastErr = fmt.Errorf("HTTP %d", status)
			continue
		}
		doc, perr := parseHTMLDoc(body)
		if perr != nil {
			continue
		}
		seenHref := make(map[string]bool)
		for _, itemNode := range findNodes(doc, func(n *html.Node) bool {
			return n.Type == html.ElementNode && hasClass(n, "module-search-item")
		}) {
			a := findFirstNode(itemNode, func(n *html.Node) bool {
				return n.Type == html.ElementNode && strings.EqualFold(n.Data, "a") && strings.Contains(attrVal(n, "href"), "/vod/detail/")
			})
			if a == nil {
				continue
			}
			href := resolveAbsURL(base, attrVal(a, "href"))
			if href == "" || seenHref[href] {
				continue
			}
			title := strings.TrimSpace(attrVal(a, "title"))
			if title == "" {
				title = innerText(a, false)
			}
			if title == "" {
				continue
			}
			seenHref[href] = true
			items = append(items, searchItem{title: title, href: href, base: base})
			if len(items) >= cfg.MaxResults {
				break
			}
		}
		if len(items) > 0 {
			lastErr = nil
			break
		}
		lastErr = nil
		break
	}
	if len(items) == 0 && lastErr != nil {
		return nil, fmt.Errorf("二小影视搜索失败：%v", lastErr)
	}

	var out []Candidate
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 2)
	for _, it := range items {
		wg.Add(1)
		go func(d searchItem) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			db, ds, derr := siteGET(ctx, client, d.href, d.base+"/", defaultSiteMaxBodySize)
			if derr != nil || ds != http.StatusOK {
				return
			}
			ddoc, perr := parseHTMLDoc(db)
			if perr != nil {
				return
			}
			plain := innerText(ddoc, true)
			links := extractAnchors(ddoc)
			cands := extractSiteCandidatesFromText(q.SubscriptionID, "erxiao", d.href, d.title, plain, links)
			if len(cands) > 0 {
				mu.Lock()
				out = append(out, cands...)
				mu.Unlock()
			}
		}(it)
	}
	wg.Wait()

	out = dedupeCandidates(out)
	if len(out) > 0 {
		p.cache.set(cacheKey, out)
	}
	return out, nil
}
