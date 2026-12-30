// Native pure-Go SeedHub (sidhub.cc) discovery provider modeled after public DOM structure.
// Strictly avoids any anti-bot/Cloudflare challenge bypassing; supports user-supplied browser
// Cookie/User-Agent and custom mirror baseUrl, stripping credentials on cross-origin redirects.
package sub

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/html"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

const (
	defaultSeedHubBaseURL = "https://sidhub.cc"
	seedHubCFErrorMsg     = "SeedHub 触发了 Cloudflare 安全验证，请在插件配置中填写浏览器 Cookie（含 cf_clearance）与对应的 User-Agent，或切换可用镜像地址"
)

var (
	reSeedHubMovieHref = regexp.MustCompile(`^/movies/\d+/?$`)
	reSeedHubUCWord    = regexp.MustCompile(`(?i)(?:\buc\b|uc网盘|ucdrive|pan\.uc)`)
)

type SeedHubProvider struct {
	db    *store.DB
	cache *siteResultCache
}

func NewSeedHubProvider(db *store.DB) *SeedHubProvider {
	return &SeedHubProvider{db: db, cache: newSiteResultCache(defaultSiteCacheTTL, 128)}
}

func (p *SeedHubProvider) Name() string { return "seedhub" }

func (p *SeedHubProvider) ResetCache() { p.cache.clear() }

func (p *SeedHubProvider) Health(_ context.Context) ProviderHealth {
	cfg := resolveSiteConfig(p.db, "ext_src_seedhub", defaultSeedHubBaseURL, true, 3, 6)
	if !cfg.Enabled {
		return ProviderHealth{Name: p.Name(), Healthy: false, Detail: "已在插件中停用"}
	}
	if strings.TrimSpace(cfgString(cfg.Raw["cookie"])) != "" {
		return ProviderHealth{Name: p.Name(), Healthy: true, Detail: "就绪（已配置 Cookie）"}
	}
	return ProviderHealth{Name: p.Name(), Healthy: true, Detail: "就绪（如遇 Cloudflare 验证可填写 Cookie）"}
}

func isCloudflareChallenge(status int, body []byte) bool {
	if status != http.StatusForbidden && status != http.StatusServiceUnavailable {
		return false
	}
	low := strings.ToLower(string(body))
	for _, sig := range []string{
		"<title>just a moment",
		"cf-browser-verification",
		"_cf_chl_opt",
		"challenge-platform",
		"attention required! | cloudflare",
	} {
		if strings.Contains(low, sig) {
			return true
		}
	}
	return false
}

func normalizedOriginPort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	if strings.EqualFold(u.Scheme, "https") {
		return "443"
	}
	if strings.EqualFold(u.Scheme, "http") {
		return "80"
	}
	return ""
}

func isSameOrigin(target, base *url.URL) bool {
	if target == nil || base == nil {
		return false
	}
	return strings.EqualFold(target.Scheme, base.Scheme) &&
		strings.EqualFold(target.Hostname(), base.Hostname()) &&
		normalizedOriginPort(target) == normalizedOriginPort(base)
}

func newSeedHubHTTPClient(proxyURL string, timeout time.Duration, baseURL *url.URL) (*http.Client, error) {
	client, err := newSiteHTTPClient(proxyURL, timeout, false)
	if err != nil {
		return nil, err
	}
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 6 {
			return fmt.Errorf("重定向次数过多")
		}
		if !strings.EqualFold(req.URL.Scheme, "http") && !strings.EqualFold(req.URL.Scheme, "https") {
			if classifySupportedLink(req.URL.String()) != "" {
				return http.ErrUseLastResponse
			}
			return fmt.Errorf("不允许重定向到非 HTTP 协议: %s", req.URL.Scheme)
		}
		if classifySupportedLink(req.URL.String()) != "" {
			return http.ErrUseLastResponse
		}
		if baseURL != nil && !isSameOrigin(req.URL, baseURL) {
			req.Header.Del("Cookie")
			req.Header.Del("Referer")
			req.Header.Del("Authorization")
		}
		return nil
	}
	return client, nil
}

func seedhubGET(ctx context.Context, client *http.Client, targetURL string, baseURL *url.URL, referer, cookie, userAgent string, maxBytes int64) ([]byte, string, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, "", 0, err
	}
	sameOrigin := baseURL == nil || isSameOrigin(req.URL, baseURL)
	effRef := referer
	if !sameOrigin {
		effRef = ""
	}
	setSiteHeaders(req, effRef)
	if ua := strings.TrimSpace(userAgent); ua != "" {
		req.Header.Set("User-Agent", ua)
	}
	if ck := strings.TrimSpace(cookie); ck != "" && sameOrigin {
		req.Header.Set("Cookie", ck)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", 0, err
	}
	defer drainAndClose(resp.Body)
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		if loc := strings.TrimSpace(resp.Header.Get("Location")); loc != "" && classifySupportedLink(loc) != "" {
			return nil, loc, resp.StatusCode, nil
		}
	}
	body, err := readLimited(resp.Body, maxBytes)
	finalURL := targetURL
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL.String()
	}
	return body, finalURL, resp.StatusCode, err
}

func isUnsupportedSeedHubPan(hint string) bool {
	low := strings.ToLower(hint)
	if strings.Contains(low, "123") ||
		strings.Contains(low, "guangya") ||
		strings.Contains(low, "光鸭") ||
		strings.Contains(low, "magnet") ||
		strings.Contains(low, "磁力") {
		return false
	}
	for _, tok := range []string{"quark", "夸克", "baidu", "百度", "alipan", "aliyun", "阿里", "xunlei", "迅雷"} {
		if strings.Contains(low, tok) {
			return true
		}
	}
	return reSeedHubUCWord.MatchString(low)
}

func parseSeedHubTitle(doc *html.Node, fallback string) string {
	h1 := findFirstNode(doc, func(n *html.Node) bool {
		return n.Type == html.ElementNode && strings.EqualFold(n.Data, "h1")
	})
	if h1 != nil {
		t := strings.TrimSpace(innerText(h1, false))
		t = strings.TrimSpace(strings.TrimLeft(t, "# \t\r\n"))
		if t != "" {
			return t
		}
	}
	return strings.TrimSpace(fallback)
}

func (p *SeedHubProvider) Search(ctx context.Context, q SearchQuery) ([]Candidate, error) {
	cfg := resolveSiteConfig(p.db, "ext_src_seedhub", defaultSeedHubBaseURL, true, 3, 6)
	if !cfg.Enabled && !q.DirectTest {
		return nil, nil
	}
	kw := strings.TrimSpace(q.Keyword)
	if kw == "" {
		return nil, nil
	}
	cookie := strings.TrimSpace(cfgString(cfg.Raw["cookie"]))
	ua := strings.TrimSpace(cfgString(cfg.Raw["userAgent"]))
	cacheKey := fmt.Sprintf("seedhub|%s|%s|%d|%s", cfg.BaseURL, kw, cfg.MaxResults, ShortHash8(cookie+"|"+ua))
	if !q.DirectTest {
		if cached, ok := p.cache.get(cacheKey); ok {
			for i := range cached {
				cached[i].SubscriptionID = q.SubscriptionID
			}
			return cached, nil
		}
	}
	baseParsed, err := url.Parse(cfg.BaseURL)
	if err != nil || baseParsed.Host == "" || (!strings.EqualFold(baseParsed.Scheme, "http") && !strings.EqualFold(baseParsed.Scheme, "https")) {
		return nil, fmt.Errorf("SeedHub 站点地址无效：%s", cfg.BaseURL)
	}
	client, err := newSeedHubHTTPClient(cfg.effectiveProxy(), time.Duration(cfg.TimeoutSec)*time.Second, baseParsed)
	if err != nil {
		return nil, err
	}

	searchURL := cfg.BaseURL + "/s/" + url.PathEscape(kw) + "/"
	body, _, status, err := seedhubGET(ctx, client, searchURL, baseParsed, cfg.BaseURL+"/", cookie, ua, defaultSiteMaxBodySize)
	if err != nil {
		return nil, err
	}
	if isCloudflareChallenge(status, body) {
		return nil, fmt.Errorf("%s", seedHubCFErrorMsg)
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("SeedHub 搜索返回 HTTP %d", status)
	}
	doc, err := parseHTMLDoc(body)
	if err != nil {
		return nil, fmt.Errorf("SeedHub 搜索页解析失败")
	}

	type movieItem struct {
		title string
		href  string
	}
	var movies []movieItem
	seenMovie := make(map[string]bool)
	for _, a := range findNodes(doc, func(n *html.Node) bool {
		if n.Type != html.ElementNode || !strings.EqualFold(n.Data, "a") {
			return false
		}
		rawHref := strings.TrimSpace(attrVal(n, "href"))
		if rawHref == "" {
			return false
		}
		if u, perr := url.Parse(rawHref); perr == nil && reSeedHubMovieHref.MatchString(u.Path) {
			return true
		}
		return false
	}) {
		abs := resolveAbsURL(cfg.BaseURL, attrVal(a, "href"))
		if abs == "" || seenMovie[abs] {
			continue
		}
		if au, aerr := url.Parse(abs); aerr != nil || !isSameOrigin(au, baseParsed) {
			continue
		}
		title := strings.TrimSpace(attrVal(a, "title"))
		if title == "" {
			title = strings.TrimSpace(innerText(a, false))
		}
		if title == "" {
			continue
		}
		seenMovie[abs] = true
		movies = append(movies, movieItem{title: title, href: abs})
		if len(movies) >= cfg.MaxResults {
			break
		}
	}
	if len(movies) == 0 {
		return nil, nil
	}

	var out []Candidate
	var firstCFErr error
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 2)

	recordCF := func(err error) {
		mu.Lock()
		if firstCFErr == nil {
			firstCFErr = err
		}
		mu.Unlock()
	}

	for _, mv := range movies {
		wg.Add(1)
		go func(item movieItem) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			dbody, _, dstatus, derr := seedhubGET(ctx, client, item.href, baseParsed, cfg.BaseURL+"/", cookie, ua, defaultSiteMaxBodySize)
			if derr != nil {
				return
			}
			if isCloudflareChallenge(dstatus, dbody) {
				recordCF(fmt.Errorf("%s", seedHubCFErrorMsg))
				return
			}
			if dstatus != http.StatusOK {
				return
			}
			ddoc, perr := parseHTMLDoc(dbody)
			if perr != nil {
				return
			}
			movieTitle := parseSeedHubTitle(ddoc, item.title)

			var localCands []Candidate
			// 1. Parse structured magnet entries inside .seeds li (aligned with ovnrain/seedhub DOM).
			for _, seedsContainer := range findNodes(ddoc, func(n *html.Node) bool {
				return n.Type == html.ElementNode && hasClass(n, "seeds")
			}) {
				for _, li := range findNodes(seedsContainer, func(n *html.Node) bool {
					return n.Type == html.ElementNode && strings.EqualFold(n.Data, "li")
				}) {
					a := findFirstNode(li, func(n *html.Node) bool {
						return n.Type == html.ElementNode && strings.EqualFold(n.Data, "a") && strings.HasPrefix(strings.ToLower(strings.TrimSpace(attrVal(n, "href"))), "magnet:?xt=urn:btih:")
					})
					if a == nil {
						continue
					}
					mag := strings.TrimSpace(attrVal(a, "href"))
					if mag == "" {
						continue
					}
					t := strings.TrimSpace(attrVal(a, "title"))
					if t == "" {
						t = strings.TrimSpace(innerText(a, false))
					}
					if t == "" {
						t = movieTitle
					}
					var sizeBytes int64
					if sizeNode := findFirstNode(li, func(n *html.Node) bool {
						return n.Type == html.ElementNode && hasClass(n, "size")
					}); sizeNode != nil {
						sizeBytes = parseHumanBytes(innerText(sizeNode, false))
					}
					infoHash := ExtractInfoHash(mag)
					fp := "seedhub:" + ShortHash8(item.href+"|"+mag)
					if infoHash != "" {
						fp = "seedhub:mag:" + strings.ToLower(infoHash)
					}
					sh, hasSH := ExtractSeasonHintExplicit(t)
					localCands = append(localCands, Candidate{
						SubscriptionID: q.SubscriptionID,
						Fingerprint:    fp,
						Origin:         "seedhub",
						OriginRef:      item.href,
						Kind:           "magnet",
						Title:          t,
						URL:            mag,
						InfoHash:       infoHash,
						SizeBytes:      sizeBytes,
						Episodes:       ExtractEpisodes(t),
						SeasonHint:     sh,
						HasSeasonHint:  hasSH,
						HasChineseSub:  DetectChineseSub(t),
						QualityRank:    DetectQualityRank(t),
						Seeds:          -1,
						ActivityLabel:  ActivityLabel(-1),
					})
				}
			}

			// 2. Fallback: extract any directly visible 123pan / guangya / magnet links on the detail page.
			plain := innerText(ddoc, true)
			anchors := extractAnchors(ddoc)
			localCands = append(localCands, extractSiteCandidatesFromText(q.SubscriptionID, "seedhub", item.href, movieTitle, plain, anchors)...)

			// 3. Follow /link_start/ redirects (aligned with CaliCastle/seedhub-cli DOM), skipping unsupported drives.
			type panRedirect struct {
				href  string
				title string
			}
			var redirects []panRedirect
			seenRedir := make(map[string]bool)
			for _, a := range findNodes(ddoc, func(n *html.Node) bool {
				return n.Type == html.ElementNode && strings.EqualFold(n.Data, "a") && strings.Contains(attrVal(n, "href"), "/link_start/")
			}) {
				abs := resolveAbsURL(cfg.BaseURL, attrVal(a, "href"))
				if abs == "" || seenRedir[abs] {
					continue
				}
				if au, aerr := url.Parse(abs); aerr != nil || !isSameOrigin(au, baseParsed) {
					continue
				}
				seenRedir[abs] = true
				linkTitle := strings.TrimSpace(attrVal(a, "title"))
				linkText := strings.TrimSpace(innerText(a, false))
				ownHint := strings.Join([]string{attrVal(a, "data-link"), linkTitle, linkText}, " ")
				hint := ownHint
				if !isUnsupportedSeedHubPan(ownHint) && a.Parent != nil {
					siblingLinks := findNodes(a.Parent, func(n *html.Node) bool {
						return n.Type == html.ElementNode && strings.EqualFold(n.Data, "a") && strings.Contains(attrVal(n, "href"), "/link_start/")
					})
					if len(siblingLinks) == 1 {
						hint = ownHint + " " + innerText(a.Parent, false)
					}
				}
				if isUnsupportedSeedHubPan(hint) {
					continue
				}
				title := linkTitle
				if title == "" {
					title = linkText
				}
				if title == "" {
					title = movieTitle
				}
				redirects = append(redirects, panRedirect{href: abs, title: title})
				if len(redirects) >= 4 {
					break
				}
			}

			for _, rd := range redirects {
				if ctx.Err() != nil {
					break
				}
				rbody, finalURL, rstatus, rerr := seedhubGET(ctx, client, rd.href, baseParsed, item.href, cookie, ua, defaultSiteMaxBodySize)
				if rerr != nil {
					continue
				}
				finalSameOrigin := false
				if fu, ferr := url.Parse(finalURL); ferr == nil {
					finalSameOrigin = isSameOrigin(fu, baseParsed)
				}
				if finalSameOrigin && isCloudflareChallenge(rstatus, rbody) {
					recordCF(fmt.Errorf("%s", seedHubCFErrorMsg))
					continue
				}
				rplain := ""
				var ranchors []string
				if rdoc, rperr := parseHTMLDoc(rbody); rperr == nil {
					rplain = innerText(rdoc, true)
					ranchors = extractAnchors(rdoc)
				}
				combinedText := strings.TrimSpace(finalURL + "\n" + rplain)
				localCands = append(localCands, extractSiteCandidatesFromText(q.SubscriptionID, "seedhub", item.href, rd.title, combinedText, ranchors)...)
			}

			if len(localCands) > 0 {
				mu.Lock()
				out = append(out, localCands...)
				mu.Unlock()
			}
		}(mv)
	}
	wg.Wait()

	out = dedupeCandidates(out)
	if len(out) == 0 && firstCFErr != nil {
		return nil, firstCFErr
	}
	if len(out) > 0 {
		p.cache.set(cacheKey, out)
	}
	return out, nil
}
