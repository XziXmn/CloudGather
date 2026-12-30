// Native pure-Go pansearch discovery provider modeled after fish2018/pansou plugin/pansearch.
package sub

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

var rePanSearchBuildID = regexp.MustCompile(`"buildId":"([^"]+)"`)

type PanSearchProvider struct {
	db        *store.DB
	cache     *siteResultCache
	buildMu   sync.Mutex
	buildID   string
	buildBase string
	buildExp  time.Time
}

func NewPanSearchProvider(db *store.DB) *PanSearchProvider {
	return &PanSearchProvider{db: db, cache: newSiteResultCache(defaultSiteCacheTTL, 128)}
}

func (p *PanSearchProvider) Name() string { return "pansearch" }

func (p *PanSearchProvider) ResetCache() {
	p.cache.clear()
	p.buildMu.Lock()
	p.buildID = ""
	p.buildExp = time.Time{}
	p.buildMu.Unlock()
}

func (p *PanSearchProvider) Health(_ context.Context) ProviderHealth {
	cfg := resolveSiteConfig(p.db, "ext_src_pansearch", "https://www.pansearch.me", true, 2, 10)
	if !cfg.Enabled {
		return ProviderHealth{Name: p.Name(), Healthy: false, Detail: "已在插件中停用"}
	}
	return ProviderHealth{Name: p.Name(), Healthy: true, Detail: "就绪（免登录）"}
}

func (p *PanSearchProvider) fetchBuildID(ctx context.Context, client *http.Client, baseURL string, force bool) (string, error) {
	p.buildMu.Lock()
	if !force && p.buildID != "" && p.buildBase == baseURL && time.Now().Before(p.buildExp) {
		bid := p.buildID
		p.buildMu.Unlock()
		return bid, nil
	}
	p.buildMu.Unlock()

	body, status, err := siteGET(ctx, client, baseURL+"/search", baseURL+"/", defaultSiteMaxBodySize)
	if err != nil {
		low := strings.ToLower(err.Error())
		if strings.Contains(low, "eof") || strings.Contains(low, "handshake") || strings.Contains(low, "tls") {
			return "", fmt.Errorf("PanSearch 域名连接失败（TLS/EOF，站点可能已下线或需更换镜像地址）")
		}
		return "", err
	}
	if status != http.StatusOK {
		return "", fmt.Errorf("PanSearch 页面返回 HTTP %d", status)
	}
	m := rePanSearchBuildID.FindSubmatch(body)
	if len(m) < 2 {
		return "", fmt.Errorf("未能从 PanSearch 提取 buildId")
	}
	bid := string(m[1])
	p.buildMu.Lock()
	p.buildID = bid
	p.buildBase = baseURL
	p.buildExp = time.Now().Add(10 * time.Minute)
	p.buildMu.Unlock()
	return bid, nil
}

func (p *PanSearchProvider) Search(ctx context.Context, q SearchQuery) ([]Candidate, error) {
	cfg := resolveSiteConfig(p.db, "ext_src_pansearch", "https://www.pansearch.me", true, 2, 10)
	if !cfg.Enabled && !q.DirectTest {
		return nil, nil
	}
	kw := strings.TrimSpace(q.Keyword)
	if kw == "" {
		return nil, nil
	}
	cacheKey := fmt.Sprintf("pansearch|%s|%s|%d", cfg.BaseURL, kw, cfg.MaxResults)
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

	var body []byte
	var status int
	for attempt := 0; attempt < 2; attempt++ {
		buildID, berr := p.fetchBuildID(ctx, client, cfg.BaseURL, attempt > 0)
		if berr != nil {
			return nil, berr
		}
		apiURL := fmt.Sprintf("%s/_next/data/%s/search.json?keyword=%s&offset=0&pan=123", cfg.BaseURL, url.PathEscape(buildID), url.QueryEscape(kw))
		body, status, err = siteGET(ctx, client, apiURL, cfg.BaseURL+"/", defaultSiteMaxBodySize)
		if err != nil {
			return nil, err
		}
		if status == http.StatusNotFound && attempt == 0 {
			continue
		}
		break
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("PanSearch 接口返回 HTTP %d", status)
	}
	var resp struct {
		PageProps struct {
			Data struct {
				Data []struct {
					ID      int    `json:"id"`
					Content string `json:"content"`
					Pan     string `json:"pan"`
				} `json:"data"`
			} `json:"data"`
		} `json:"pageProps"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("PanSearch 响应解析失败")
	}
	var out []Candidate
	for _, it := range resp.PageProps.Data.Data {
		rawHTML := strings.NewReplacer("<br>", "\n", "<br/>", "\n", "<br />", "\n").Replace(it.Content)
		doc, perr := parseHTMLDoc([]byte("<div>" + rawHTML + "</div>"))
		var links []string
		plain := html.UnescapeString(stripHTMLTags(rawHTML))
		if perr == nil {
			links = extractAnchors(doc)
			plain = html.UnescapeString(innerText(doc, true))
		}
		title := firstNonEmptyLine(plain)
		if title == "" {
			title = kw
		}
		originRef := fmt.Sprintf("pansearch:%d", it.ID)
		cands := extractSiteCandidatesFromText(q.SubscriptionID, "pansearch", originRef, title, plain, links)
		out = append(out, cands...)
		if len(out) >= cfg.MaxResults {
			out = out[:cfg.MaxResults]
			break
		}
	}
	out = dedupeCandidates(out)
	if len(out) > 0 {
		p.cache.set(cacheKey, out)
	}
	return out, nil
}
