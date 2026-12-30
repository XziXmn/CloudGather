// Native pure-Go nyaa (Nyaa 动漫) discovery provider modeled after fish2018/pansou plugin/nyaa.
package sub

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/html"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

type NyaaProvider struct {
	db    *store.DB
	cache *siteResultCache
}

func NewNyaaProvider(db *store.DB) *NyaaProvider {
	return &NyaaProvider{db: db, cache: newSiteResultCache(defaultSiteCacheTTL, 128)}
}

func (p *NyaaProvider) Name() string { return "nyaa" }

func (p *NyaaProvider) ResetCache() { p.cache.clear() }

func (p *NyaaProvider) Health(_ context.Context) ProviderHealth {
	cfg := resolveSiteConfig(p.db, "ext_src_nyaa", "https://nyaa.si", true, 3, 12)
	if !cfg.Enabled {
		return ProviderHealth{Name: p.Name(), Healthy: false, Detail: "已在插件中停用"}
	}
	return ProviderHealth{Name: p.Name(), Healthy: true, Detail: "就绪（免登录，建议代理）"}
}

func (p *NyaaProvider) Search(ctx context.Context, q SearchQuery) ([]Candidate, error) {
	cfg := resolveSiteConfig(p.db, "ext_src_nyaa", "https://nyaa.si", true, 3, 12)
	if !cfg.Enabled && !q.DirectTest {
		return nil, nil
	}
	kw := strings.TrimSpace(q.Keyword)
	if kw == "" {
		return nil, nil
	}
	cacheKey := fmt.Sprintf("nyaa|%s|%s|%d", cfg.BaseURL, kw, cfg.MaxResults)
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
	target := fmt.Sprintf("%s/?f=0&c=0_0&q=%s", cfg.BaseURL, url.QueryEscape(kw))
	body, status, err := siteGET(ctx, client, target, cfg.BaseURL+"/", defaultSiteMaxBodySize)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("Nyaa 搜索返回 HTTP %d", status)
	}
	doc, err := parseHTMLDoc(body)
	if err != nil {
		return nil, fmt.Errorf("Nyaa 页面解析失败")
	}
	tbody := findFirstNode(doc, func(n *html.Node) bool {
		if n.Type != html.ElementNode || !strings.EqualFold(n.Data, "table") {
			return false
		}
		return hasClass(n, "torrent-list")
	})
	if tbody == nil {
		return nil, nil
	}
	rows := findNodes(tbody, func(n *html.Node) bool {
		return n.Type == html.ElementNode && strings.EqualFold(n.Data, "tr")
	})
	var out []Candidate
	for _, tr := range rows {
		tds := make([]*html.Node, 0, 8)
		for c := tr.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == html.ElementNode && strings.EqualFold(c.Data, "td") {
				tds = append(tds, c)
			}
		}
		if len(tds) < 6 {
			continue
		}
		// Title cell: colspan="2"
		title := ""
		originRef := "nyaa"
		for _, td := range tds {
			if attrVal(td, "colspan") == "2" {
				anchors := findNodes(td, func(n *html.Node) bool {
					return n.Type == html.ElementNode && strings.EqualFold(n.Data, "a") && !hasClass(n, "comments")
				})
				if len(anchors) > 0 {
					a := anchors[len(anchors)-1]
					title = strings.TrimSpace(attrVal(a, "title"))
					if title == "" {
						title = innerText(a, false)
					}
					if h := strings.TrimSpace(attrVal(a, "href")); h != "" {
						originRef = "nyaa:" + h
					}
				}
				break
			}
		}
		if title == "" {
			continue
		}
		magnetURL := ""
		for _, a := range findNodes(tr, func(n *html.Node) bool {
			return n.Type == html.ElementNode && strings.EqualFold(n.Data, "a") && strings.HasPrefix(strings.ToLower(attrVal(n, "href")), "magnet:")
		}) {
			magnetURL = strings.TrimSpace(attrVal(a, "href"))
			break
		}
		if magnetURL == "" {
			continue
		}
		// Columns after title: links, size, date, seeders, leechers, completed
		var sizeB int64
		seeds := -1
		var centerTds []*html.Node
		for _, td := range tds {
			if hasClass(td, "text-center") {
				centerTds = append(centerTds, td)
			}
		}
		if len(centerTds) >= 5 {
			sizeB = parseHumanBytes(innerText(centerTds[len(centerTds)-5], false))
			if s, serr := strconv.Atoi(strings.TrimSpace(innerText(centerTds[len(centerTds)-3], false))); serr == nil {
				seeds = s
			}
		}
		if c, ok := makeSiteCandidate(q.SubscriptionID, "nyaa", originRef, title, magnetURL, "", seeds, sizeB); ok {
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
