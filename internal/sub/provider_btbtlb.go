// Native pure-Go btbtlb (两个BT) discovery provider modeled after fish2018/pansou plugin/btbtlb.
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

type BtbtlbProvider struct {
	db    *store.DB
	cache *siteResultCache
}

func NewBtbtlbProvider(db *store.DB) *BtbtlbProvider {
	return &BtbtlbProvider{db: db, cache: newSiteResultCache(defaultSiteCacheTTL, 128)}
}

func (p *BtbtlbProvider) Name() string { return "btbtlb" }

func (p *BtbtlbProvider) ResetCache() { p.cache.clear() }

func (p *BtbtlbProvider) Health(_ context.Context) ProviderHealth {
	cfg := resolveSiteConfig(p.db, "ext_src_btbtlb", "https://www.btbtlb.com", false, 3, 6)
	if !cfg.Enabled {
		return ProviderHealth{Name: p.Name(), Healthy: false, Detail: "已在插件中停用"}
	}
	return ProviderHealth{Name: p.Name(), Healthy: true, Detail: "就绪（免登录）"}
}

func (p *BtbtlbProvider) Search(ctx context.Context, q SearchQuery) ([]Candidate, error) {
	cfg := resolveSiteConfig(p.db, "ext_src_btbtlb", "https://www.btbtlb.com", false, 3, 6)
	if !cfg.Enabled && !q.DirectTest {
		return nil, nil
	}
	kw := strings.TrimSpace(q.Keyword)
	if kw == "" {
		return nil, nil
	}
	cacheKey := fmt.Sprintf("btbtlb|%s|%s|%d", cfg.BaseURL, kw, cfg.MaxResults)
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
	baseParsed, _ := url.Parse(cfg.BaseURL)
	searchURL := cfg.BaseURL + "/search/" + url.PathEscape(kw)
	body, status, err := siteGET(ctx, client, searchURL, cfg.BaseURL+"/", defaultSiteMaxBodySize)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("两个BT 搜索返回 HTTP %d", status)
	}
	doc, err := parseHTMLDoc(body)
	if err != nil {
		return nil, fmt.Errorf("两个BT 搜索页解析失败")
	}

	type detailItem struct {
		title string
		href  string
	}
	var items []detailItem
	seenHref := make(map[string]bool)
	for _, n := range findNodes(doc, func(n *html.Node) bool {
		return n.Type == html.ElementNode && strings.EqualFold(n.Data, "a") && strings.Contains(attrVal(n, "href"), "/detail/")
	}) {
		href := resolveAbsURL(cfg.BaseURL, attrVal(n, "href"))
		pu, perr := url.Parse(href)
		if href == "" || perr != nil || !isSameOrigin(baseParsed, pu) || seenHref[href] {
			continue
		}
		title := strings.TrimSpace(attrVal(n, "title"))
		if title == "" {
			title = innerText(n, false)
		}
		if title == "" {
			continue
		}
		seenHref[href] = true
		items = append(items, detailItem{title: title, href: href})
		if len(items) >= cfg.MaxResults {
			break
		}
	}

	type resLink struct {
		title string
		href  string
	}
	var resLinks []resLink
	var rmu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 2)
	for _, it := range items {
		wg.Add(1)
		go func(d detailItem) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			db, ds, derr := siteGET(ctx, client, d.href, cfg.BaseURL+"/", defaultSiteMaxBodySize)
			if derr != nil || ds != http.StatusOK {
				return
			}
			ddoc, perr := parseHTMLDoc(db)
			if perr != nil {
				return
			}
			found := 0
			for _, a := range findNodes(ddoc, func(n *html.Node) bool {
				if n.Type != html.ElementNode || !strings.EqualFold(n.Data, "a") {
					return false
				}
				h := attrVal(n, "href")
				return strings.Contains(h, "/pdown/") || strings.Contains(h, "/tdown/")
			}) {
				h := resolveAbsURL(cfg.BaseURL, attrVal(a, "href"))
				pu, perr := url.Parse(h)
				if h == "" || perr != nil || !isSameOrigin(baseParsed, pu) {
					continue
				}
				t := strings.TrimSpace(attrVal(a, "title"))
				if t == "" {
					t = innerText(a, false)
				}
				if t == "" {
					t = d.title
				}
				rmu.Lock()
				resLinks = append(resLinks, resLink{title: t, href: h})
				rmu.Unlock()
				found++
				if found >= 4 {
					break
				}
			}
		}(it)
	}
	wg.Wait()

	if len(resLinks) > cfg.MaxResults*2 {
		resLinks = resLinks[:cfg.MaxResults*2]
	}
	var out []Candidate
	var omu sync.Mutex
	for _, rl := range resLinks {
		wg.Add(1)
		go func(r resLink) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			rb, rs, rerr := siteGET(ctx, client, r.href, cfg.BaseURL+"/", defaultSiteMaxBodySize)
			if rerr != nil || rs != http.StatusOK {
				return
			}
			rdoc, perr := parseHTMLDoc(rb)
			if perr != nil {
				return
			}
			plain := innerText(rdoc, true)
			links := extractAnchors(rdoc)
			cleanTitle := strings.TrimSpace(r.title)
			cleanTitle = strings.TrimSpace(strings.TrimPrefix(cleanTitle, "下载量"))
			cleanTitle = strings.TrimSpace(strings.TrimPrefix(cleanTitle, "下载"))
			if strings.HasSuffix(strings.ToLower(cleanTitle), ".torrent") {
				cleanTitle = strings.TrimSpace(cleanTitle[:len(cleanTitle)-len(".torrent")])
			}
			cands := extractSiteCandidatesFromText(q.SubscriptionID, "btbtlb", r.href, cleanTitle, plain, links)
			if len(cands) > 0 {
				omu.Lock()
				out = append(out, cands...)
				omu.Unlock()
			}
		}(rl)
	}
	wg.Wait()

	out = dedupeCandidates(out)
	if len(out) > 0 {
		p.cache.set(cacheKey, out)
	}
	return out, nil
}
