// Native pure-Go aipan (爱盘 / aipan.me) discovery provider aligned with the
// current Next.js + Meilisearch architecture:
// - Search API: GET /api/movies/search?q=<kw>&page=1&pageSize=<n>
// - Magnet API: GET /api/movies/<id>/magnet-links
// - Detail Page: GET /movie/<id> (fetched only when panKinds includes guangya / 123)
// Automatically solves Cloudflare challenges via a companion Byparr/FlareSolverr `/v1`
// headless browser service, strips Firefox `<pre>` wrappers around JSON responses, and
// persists refreshed Cookie/User-Agent into SQLite for reuse.
package sub

import (
	"context"
	"encoding/json"
	"fmt"
	stdhtml "html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

const (
	defaultAipanBaseURL = "https://www.aipan.me"
	aipanCFErrorMsg     = "爱盘触发了 Cloudflare 安全验证，请在插件配置中填写过盾服务地址（Byparr/FlareSolverr）或手动粘贴浏览器 Cookie（含 cf_clearance）与 User-Agent"
)

var reAipanPreJSON = regexp.MustCompile(`(?is)<pre[^>]*>(.*?)</pre>`)

type AipanProvider struct {
	db    *store.DB
	cache *siteResultCache
	cf    cfSessionStore
}

func NewAipanProvider(db *store.DB) *AipanProvider {
	return &AipanProvider{db: db, cache: newSiteResultCache(defaultSiteCacheTTL, 128)}
}

func (p *AipanProvider) Name() string { return "aipan" }

func (p *AipanProvider) ResetCache() {
	if p.cache != nil {
		p.cache.clear()
	}
	p.cf.reset()
}

func (p *AipanProvider) currentSession(cfg SitePluginConfig) (cookie, ua string) {
	return p.cf.current(cfg)
}

func (p *AipanProvider) Health(_ context.Context) ProviderHealth {
	cfg := resolveSiteConfig(p.db, "ext_src_aipan", defaultAipanBaseURL, true, 2, 4)
	if !cfg.Enabled {
		return ProviderHealth{Name: p.Name(), Healthy: false, Detail: "已在插件中停用"}
	}
	solverURL := resolveSeedHubSolverURL(cfg)
	cookie, _ := p.currentSession(cfg)
	switch {
	case solverURL != "" && cookie != "":
		return ProviderHealth{Name: p.Name(), Healthy: true, Detail: "就绪（自动过盾 + 已缓存 Cookie）"}
	case solverURL != "":
		return ProviderHealth{Name: p.Name(), Healthy: true, Detail: "就绪（已接入无头浏览器过盾）"}
	case cookie != "":
		return ProviderHealth{Name: p.Name(), Healthy: true, Detail: "就绪（已配置 Cookie）"}
	default:
		return ProviderHealth{Name: p.Name(), Healthy: true, Detail: "就绪（如遇 Cloudflare 验证可配置过盾服务或 Cookie）"}
	}
}

// SolveCF calls the configured FlareSolverr/Byparr service to pass Cloudflare and persist Cookie/UA.
func (p *AipanProvider) SolveCF(ctx context.Context) (int, bool, error) {
	cfg := resolveSiteConfig(p.db, "ext_src_aipan", defaultAipanBaseURL, true, 2, 4)
	solverURL := resolveSeedHubSolverURL(cfg)
	if solverURL == "" {
		return 0, false, fmt.Errorf("未配置过盾服务地址（请在插件配置填写 Byparr/FlareSolverr 地址，或设置环境变量 CIRRO_CF_SOLVER_URL）")
	}
	sol, _, _, _, err := p.cf.solveWithLock(ctx, p.db, "ext_src_aipan", solverURL, cfg.BaseURL, cfg.BaseURL+"/", "", 60*time.Second, false)
	if err != nil {
		return 0, false, err
	}
	if p.cache != nil {
		p.cache.clear()
	}
	if sol.CookieCount == 0 && sol.HTML == "" {
		return 0, false, fmt.Errorf("过盾完成但未返回有效 Cookie")
	}
	return sol.CookieCount, sol.HasClearance, nil
}

// extractJSONFromBrowserBody unwraps JSON when Byparr/Firefox renders an API endpoint inside `<pre>`.
func extractJSONFromBrowserBody(raw []byte) []byte {
	trimmed := strings.TrimSpace(string(raw))
	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		return []byte(trimmed)
	}
	if m := reAipanPreJSON.FindStringSubmatch(trimmed); len(m) == 2 {
		unescaped := strings.TrimSpace(stdhtml.UnescapeString(m[1]))
		if unescaped != "" {
			return []byte(unescaped)
		}
	}
	return raw
}

func hasSupportedAipanPanKind(kinds []string) bool {
	for _, k := range kinds {
		low := strings.ToLower(strings.TrimSpace(k))
		if low == "guangya" || low == "123" || low == "123pan" || low == "pan123" || strings.Contains(low, "guangya") || strings.Contains(low, "123") {
			return true
		}
	}
	return false
}

func (p *AipanProvider) fetchWithCF(ctx context.Context, client *http.Client, targetURL string, baseParsed *url.URL, referer string, cfg SitePluginConfig) ([]byte, string, int, error) {
	cookie, ua := p.currentSession(cfg)
	body, finalURL, status, err := seedhubGET(ctx, client, targetURL, baseParsed, referer, cookie, ua, defaultSiteMaxBodySize)
	if err != nil {
		return body, finalURL, status, err
	}
	if !isCloudflareChallenge(status, body) && status != http.StatusTooManyRequests {
		return body, finalURL, status, nil
	}
	if baseParsed != nil {
		if fu, ferr := url.Parse(finalURL); ferr != nil || !isSameOrigin(fu, baseParsed) {
			return body, finalURL, status, nil
		}
	}
	solverURL := resolveSeedHubSolverURL(cfg)
	autoSolve := cfgBool(cfg.Raw["autoSolveCf"], true)
	if solverURL == "" || !autoSolve {
		return body, finalURL, status, nil
	}

	sol, reused, freshCk, freshUA, serr := p.cf.solveWithLock(ctx, p.db, "ext_src_aipan", solverURL, cfg.BaseURL, targetURL, cookie, 60*time.Second, true)
	if reused {
		rbody, rfinal, rstatus, rerr := seedhubGET(ctx, client, targetURL, baseParsed, referer, freshCk, freshUA, defaultSiteMaxBodySize)
		if rerr == nil && !isCloudflareChallenge(rstatus, rbody) && rstatus != http.StatusTooManyRequests {
			return rbody, rfinal, rstatus, nil
		}
		sol, _, _, _, serr = p.cf.solveWithLock(ctx, p.db, "ext_src_aipan", solverURL, cfg.BaseURL, targetURL, freshCk, 60*time.Second, false)
	}
	if serr != nil {
		return body, finalURL, status, fmt.Errorf("%s（自动过盾失败：%v）", aipanCFErrorMsg, serr)
	}
	if sol != nil && sol.HTML != "" && !isCloudflareChallenge(sol.Status, []byte(sol.HTML)) {
		st := sol.Status
		if st == 0 {
			st = http.StatusOK
		}
		return []byte(sol.HTML), sol.FinalURL, st, nil
	}
	ckNow, uaNow := p.currentSession(cfg)
	return seedhubGET(ctx, client, targetURL, baseParsed, referer, ckNow, uaNow, defaultSiteMaxBodySize)
}

func (p *AipanProvider) Search(ctx context.Context, q SearchQuery) ([]Candidate, error) {
	cfg := resolveSiteConfig(p.db, "ext_src_aipan", defaultAipanBaseURL, true, 2, 4)
	if !cfg.Enabled && !q.DirectTest {
		return nil, nil
	}
	kw := strings.TrimSpace(q.Keyword)
	if kw == "" {
		return nil, nil
	}
	cookie, ua := p.currentSession(cfg)
	cacheKey := fmt.Sprintf("aipan|%s|%s|%d|%s", cfg.BaseURL, kw, cfg.MaxResults, ShortHash8(cookie+"|"+ua))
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
		return nil, fmt.Errorf("爱盘站点地址无效：%s", cfg.BaseURL)
	}
	client, err := newSeedHubHTTPClient(cfg.effectiveProxy(), time.Duration(cfg.TimeoutSec)*time.Second, baseParsed)
	if err != nil {
		return nil, err
	}

	pageSize := cfg.MaxResults
	if pageSize < 8 {
		pageSize = 8
	}
	searchURL := fmt.Sprintf("%s/api/movies/search?q=%s&page=1&pageSize=%d", cfg.BaseURL, url.QueryEscape(kw), pageSize)
	body, _, status, err := p.fetchWithCF(ctx, client, searchURL, baseParsed, cfg.BaseURL+"/", cfg)
	if err != nil {
		return nil, err
	}
	if isCloudflareChallenge(status, body) {
		return nil, fmt.Errorf("%s", aipanCFErrorMsg)
	}
	if status == http.StatusTooManyRequests {
		return nil, fmt.Errorf("爱盘触发访问限流（HTTP 429），请稍后重试或切换代理出口")
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("爱盘搜索返回 HTTP %d", status)
	}

	var sr struct {
		Movies []struct {
			ID          string   `json:"id"`
			Title       string   `json:"title"`
			Year        int      `json:"year"`
			PanKinds    []string `json:"panKinds"`
			MagnetCount int      `json:"magnetCount"`
		} `json:"movies"`
	}
	if err := json.Unmarshal(extractJSONFromBrowserBody(body), &sr); err != nil {
		return nil, fmt.Errorf("爱盘搜索响应解析失败")
	}
	items := sr.Movies
	if len(items) > cfg.MaxResults {
		items = items[:cfg.MaxResults]
	}
	if len(items) == 0 {
		return nil, nil
	}

	var out []Candidate
	var firstCFErr error
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 1)

	recordCF := func(err error) {
		mu.Lock()
		if firstCFErr == nil {
			firstCFErr = err
		}
		mu.Unlock()
	}

	for _, it := range items {
		id := strings.TrimSpace(it.ID)
		if id == "" {
			continue
		}
		title := strings.TrimSpace(it.Title)
		if it.Year > 0 && !strings.Contains(title, fmt.Sprintf("%d", it.Year)) {
			title = fmt.Sprintf("%s (%d)", title, it.Year)
		}
		needMagnets := it.MagnetCount > 0 || (it.MagnetCount == 0 && len(it.PanKinds) == 0)
		needDetail := hasSupportedAipanPanKind(it.PanKinds)
		if !needMagnets && !needDetail {
			continue
		}

		wg.Add(1)
		go func(mid, mtitle string, fetchMag, fetchDet bool) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}

			originRef := "aipan:" + mid
			detailURL := cfg.BaseURL + "/movie/" + url.PathEscape(mid)
			var local []Candidate

			if fetchMag {
				magURL := fmt.Sprintf("%s/api/movies/%s/magnet-links", cfg.BaseURL, url.PathEscape(mid))
				mbody, _, mstatus, merr := p.fetchWithCF(ctx, client, magURL, baseParsed, detailURL, cfg)
				if merr != nil {
					if strings.Contains(merr.Error(), "Cloudflare") || strings.Contains(merr.Error(), "过盾") {
						recordCF(merr)
					}
				} else if isCloudflareChallenge(mstatus, mbody) {
					recordCF(fmt.Errorf("%s", aipanCFErrorMsg))
				} else if mstatus == http.StatusOK {
					var mr struct {
						Items []struct {
							URL       string `json:"url"`
							Name      string `json:"name"`
							SizeLabel string `json:"sizeLabel"`
						} `json:"items"`
					}
					if json.Unmarshal(extractJSONFromBrowserBody(mbody), &mr) == nil {
						for _, item := range mr.Items {
							rawURL := strings.TrimSpace(item.URL)
							if rawURL == "" {
								continue
							}
							label := strings.TrimSpace(item.Name)
							if label == "" {
								label = mtitle
							}
							if c, ok := makeSiteCandidate(q.SubscriptionID, "aipan", originRef, label, rawURL, "", -1, parseHumanBytes(item.SizeLabel)); ok {
								local = append(local, c)
							}
						}
					}
				}
			}

			if fetchDet && ctx.Err() == nil {
				dbody, _, dstatus, derr := p.fetchWithCF(ctx, client, detailURL, baseParsed, cfg.BaseURL+"/", cfg)
				if derr != nil {
					if strings.Contains(derr.Error(), "Cloudflare") || strings.Contains(derr.Error(), "过盾") {
						recordCF(derr)
					}
				} else if isCloudflareChallenge(dstatus, dbody) {
					recordCF(fmt.Errorf("%s", aipanCFErrorMsg))
				} else if dstatus == http.StatusOK {
					plain := stdhtml.UnescapeString(string(dbody))
					var anchors []string
					if ddoc, perr := parseHTMLDoc(dbody); perr == nil {
						anchors = extractAnchors(ddoc)
						if txt := innerText(ddoc, true); txt != "" {
							plain = txt + "\n" + plain
						}
					}
					local = append(local, extractSiteCandidatesFromText(q.SubscriptionID, "aipan", originRef, mtitle, plain, anchors)...)
				}
			}

			if len(local) > 0 {
				mu.Lock()
				out = append(out, local...)
				mu.Unlock()
			}
		}(id, title, needMagnets, needDetail)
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
