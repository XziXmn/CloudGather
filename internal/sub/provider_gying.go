// Native pure-Go gying (观影) discovery provider modeled after fish2018/pansou plugin/gying
// and Cirro's existing HgemeProvider (serial limiter + anti-bot circuit breaker).
package sub

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

var (
	reGyingChallengeJSON  = regexp.MustCompile(`(?s)const\s+json\s*=\s*(\{.*?\})\s*;\s*const\s+jss\s*=`)
	reGyingPowChallengeID = regexp.MustCompile(`window\.powChallengeId\s*=\s*["']([^"']+)["']`)
	reGyingSearchData     = regexp.MustCompile(`(?s)_obj\s*\.\s*search\s*=\s*(\{.*?\})\s*;`)
	reGyingMagnetHash     = regexp.MustCompile(`(?i)^[a-f0-9]{40}$`)
)

type gyingChallengeData struct {
	ID          string   `json:"id"`
	ChallengeID string   `json:"challenge_id"`
	Challenge   []string `json:"challenge"`
	Diff        int      `json:"diff"`
	Salt        string   `json:"salt"`
	N           string   `json:"N"`
	X           string   `json:"x"`
	T           int      `json:"t"`
}

type gyingVerifyResp struct {
	Success bool   `json:"success"`
	Msg     string `json:"msg"`
}

type gyingSearchData struct {
	Q string `json:"q"`
	L struct {
		Title []string `json:"title"`
		Year  []int    `json:"year"`
		D     []string `json:"d"`
		I     []string `json:"i"`
		Info  []string `json:"info"`
	} `json:"l"`
}

type gyingDetailData struct {
	Code     int `json:"code"`
	Downlist struct {
		List struct {
			M []string `json:"m"`
			T []string `json:"t"`
			S []string `json:"s"`
			N []string `json:"n"`
		} `json:"list"`
	} `json:"downlist"`
	Panlist struct {
		Name  []string `json:"name"`
		P     []string `json:"p"`
		URL   []string `json:"url"`
		Type  []int    `json:"type"`
		TName []string `json:"tname"`
	} `json:"panlist"`
}

// GyingProvider implements built-in pure-Go gying search with PoW challenge solving,
// cookie persistence, auto-relogin, serial rate limiting, anti-bot circuit breaking,
// and graceful fallback to legacy hgeme_search.py when configured without native creds.
type GyingProvider struct {
	db         *store.DB
	legacy     *HgemeProvider
	onTrip     func(reason string, cooldown time.Duration)
	cache      *siteResultCache
	nowFn      func() time.Time
	powMinWait time.Duration

	execSem     chan struct{}
	stateMu     sync.Mutex
	lastRunAt   time.Time
	tripCount   int
	openUntil   time.Time
	lastTripMsg string
}

func NewGyingProvider(db *store.DB, legacy *HgemeProvider, onTrip func(reason string, cooldown time.Duration)) *GyingProvider {
	return &GyingProvider{
		db:         db,
		legacy:     legacy,
		onTrip:     onTrip,
		cache:      newSiteResultCache(defaultSiteCacheTTL, 128),
		execSem:    make(chan struct{}, 1),
		nowFn:      time.Now,
		powMinWait: 1050 * time.Millisecond,
	}
}

func (g *GyingProvider) Name() string { return "gying" }

// ResetSession clears anti-bot breaker and cached search results (e.g. after config update).
func (g *GyingProvider) ResetSession() {
	g.stateMu.Lock()
	g.tripCount = 0
	g.openUntil = time.Time{}
	g.lastTripMsg = ""
	g.lastRunAt = time.Time{}
	g.stateMu.Unlock()
	if g.cache != nil {
		g.cache.clear()
	}
	if g.legacy != nil {
		g.legacy.ResetCircuit()
	}
}

func (g *GyingProvider) tripCircuit(reason string) {
	g.stateMu.Lock()
	g.tripCount++
	cool := 30 * time.Minute
	if g.tripCount >= 2 {
		cool = 60 * time.Minute
	}
	g.openUntil = g.nowFn().Add(cool)
	g.lastTripMsg = reason
	cb := g.onTrip
	g.stateMu.Unlock()
	if cb != nil {
		cb(reason, cool)
	}
}

func (g *GyingProvider) Health(ctx context.Context) ProviderHealth {
	cfg := resolveSiteConfig(g.db, "ext_src_gying", "https://www.xn--wcv59z.com", true, 3, 6)
	if !cfg.Enabled {
		return ProviderHealth{Name: g.Name(), Healthy: false, Detail: "已在插件中停用"}
	}
	g.stateMu.Lock()
	openUntil := g.openUntil
	lastMsg := g.lastTripMsg
	g.stateMu.Unlock()
	if g.nowFn().Before(openUntil) {
		return ProviderHealth{Name: g.Name(), Healthy: false, Detail: "反爬熔断冷却中：" + lastMsg}
	}
	cookie := strings.TrimSpace(cfgString(cfg.Raw["cookie"]))
	user := strings.TrimSpace(cfgString(cfg.Raw["username"]))
	pass := strings.TrimSpace(cfgString(cfg.Raw["password"]))
	if cookie != "" {
		return ProviderHealth{Name: g.Name(), Healthy: true, Detail: "就绪（Cookie 已配置）"}
	}
	if user != "" && pass != "" {
		return ProviderHealth{Name: g.Name(), Healthy: true, Detail: "就绪（账号自动登录）"}
	}
	if g.legacy != nil {
		lh := g.legacy.Health(ctx)
		if lh.Healthy {
			return ProviderHealth{Name: g.Name(), Healthy: true, Detail: "就绪（兼容旧脚本模式）"}
		}
	}
	return ProviderHealth{Name: g.Name(), Healthy: false, Detail: "待配置 Cookie 或账号密码"}
}

func isGyingBotChallenge(body []byte) bool {
	s := string(body)
	return strings.Contains(s, "powSolve-") ||
		strings.Contains(s, "pow.core-") ||
		strings.Contains(s, "pow.worker-") ||
		strings.Contains(s, "/res/pow") ||
		reGyingPowChallengeID.Match(body) ||
		reGyingChallengeJSON.Match(body)
}

func isGyingLoginShell(body []byte) bool {
	s := string(body)
	return strings.Contains(s, "_BT.PC.HTML('login')") ||
		strings.Contains(s, "_BT.PC.HTML('nologin')") ||
		strings.Contains(s, "未登录，访问受限")
}

// computeGyingPow solves y = x^(2^t) mod N using standard library math/big.
func computeGyingPow(ctx context.Context, ch *gyingChallengeData) (string, error) {
	if ch == nil || ch.N == "" || ch.X == "" || ch.T <= 0 {
		return "", fmt.Errorf("PoW 参数无效")
	}
	if len(ch.N) > 4096 || len(ch.X) > 4096 {
		return "", fmt.Errorf("PoW 参数长度超出安全上限")
	}
	if ch.T > 20_000_000 {
		return "", fmt.Errorf("PoW 迭代次数超出安全上限")
	}
	mod, ok := new(big.Int).SetString(ch.N, 16)
	if !ok || mod.Sign() <= 0 {
		return "", fmt.Errorf("PoW 模数无效")
	}
	y, ok := new(big.Int).SetString(ch.X, 16)
	if !ok || y.Sign() < 0 {
		return "", fmt.Errorf("PoW 初值无效")
	}
	for i := 0; i < ch.T; i++ {
		if i&4095 == 0 && ctx != nil && ctx.Err() != nil {
			return "", ctx.Err()
		}
		y.Mul(y, y)
		y.Mod(y, mod)
	}
	return y.Text(16), nil
}

func solveGyingLegacyHash(ctx context.Context, ch *gyingChallengeData) ([]int, error) {
	if ch == nil || ch.ID == "" || ch.Salt == "" || ch.Diff <= 0 || len(ch.Challenge) == 0 {
		return nil, fmt.Errorf("验证数据无效")
	}
	remaining := make(map[string][]int, len(ch.Challenge))
	for i, target := range ch.Challenge {
		h := strings.ToLower(strings.TrimSpace(target))
		remaining[h] = append(remaining[h], i)
	}
	nonces := make([]int, len(ch.Challenge))
	maxNonce := 5_000_000
	if ch.Diff > maxNonce {
		maxNonce = ch.Diff * 2
		if maxNonce > 10_000_000 {
			maxNonce = 10_000_000
		}
	}
	for n := 0; n <= maxNonce && len(remaining) > 0; n++ {
		if n&4095 == 0 && ctx != nil && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		sum := sha256.Sum256([]byte(ch.Salt + strconv.Itoa(n)))
		hexStr := hex.EncodeToString(sum[:])
		if idxs, ok := remaining[hexStr]; ok {
			for _, idx := range idxs {
				nonces[idx] = n
			}
			delete(remaining, hexStr)
		}
	}
	if len(remaining) > 0 {
		return nil, fmt.Errorf("无法完成哈希验证")
	}
	return nonces, nil
}

func parseCookieHeaderToJar(client *http.Client, baseURL, rawCookie string) {
	if client == nil || client.Jar == nil || strings.TrimSpace(rawCookie) == "" {
		return
	}
	u, err := url.Parse(baseURL)
	if err != nil {
		return
	}
	var cookies []*http.Cookie
	for _, part := range strings.Split(rawCookie, ";") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			continue
		}
		k := strings.TrimSpace(kv[0])
		v := strings.TrimSpace(kv[1])
		if k != "" {
			cookies = append(cookies, &http.Cookie{Name: k, Value: v, Path: "/"})
		}
	}
	if len(cookies) > 0 {
		client.Jar.SetCookies(u, cookies)
	}
}

func exportJarCookies(client *http.Client, baseURL string) string {
	if client == nil || client.Jar == nil {
		return ""
	}
	u, err := url.Parse(baseURL)
	if err != nil {
		return ""
	}
	var parts []string
	for _, c := range client.Jar.Cookies(u) {
		if c.Name != "" {
			parts = append(parts, c.Name+"="+c.Value)
		}
	}
	return strings.Join(parts, "; ")
}

func (g *GyingProvider) submitForm(ctx context.Context, client *http.Client, targetURL, referer string, form url.Values) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, 0, err
	}
	setSiteHeaders(req, referer)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer drainAndClose(resp.Body)
	body, err := readLimited(resp.Body, defaultSiteMaxBodySize)
	return body, resp.StatusCode, err
}

func (g *GyingProvider) solveChallenge(ctx context.Context, client *http.Client, baseURL, requestURL string, body []byte) error {
	var form url.Values
	submitURL := requestURL
	if m := reGyingChallengeJSON.FindSubmatch(body); len(m) == 2 {
		var ch gyingChallengeData
		if err := json.Unmarshal(m[1], &ch); err != nil {
			return fmt.Errorf("解析挑战 JSON 失败: %w", err)
		}
		if ch.N != "" && ch.X != "" && ch.T > 0 {
			y, err := computeGyingPow(ctx, &ch)
			if err != nil {
				return err
			}
			form = url.Values{}
			form.Set("action", "verify")
			form.Set("id", ch.ID)
			form.Set("y", y)
		} else {
			nonces, err := solveGyingLegacyHash(ctx, &ch)
			if err != nil {
				return err
			}
			form = url.Values{}
			form.Set("action", "verify")
			form.Set("id", ch.ID)
			for _, n := range nonces {
				form.Add("nonce[]", strconv.Itoa(n))
			}
		}
	} else {
		powURL := strings.TrimRight(baseURL, "/") + "/res/pow"
		cid := ""
		if cm := reGyingPowChallengeID.FindSubmatch(body); len(cm) == 2 {
			cid = strings.TrimSpace(string(cm[1]))
		}
		pReq, rerr := http.NewRequestWithContext(ctx, http.MethodGet, powURL, nil)
		if rerr != nil {
			return fmt.Errorf("构造 PoW 请求失败: %w", rerr)
		}
		setSiteHeaders(pReq, baseURL+"/")
		if cid != "" {
			pReq.Header.Set("X-Pow-Id", cid)
		}
		pResp, perr := client.Do(pReq)
		if perr != nil {
			return fmt.Errorf("获取远程 PoW 失败: %w", perr)
		}
		pBody, rberr := readLimited(pResp.Body, 1<<20)
		drainAndClose(pResp.Body)
		if rberr != nil || pResp.StatusCode != http.StatusOK {
			return fmt.Errorf("获取远程 PoW 失败（HTTP %d）", pResp.StatusCode)
		}
		var ch gyingChallengeData
		if err := json.Unmarshal(pBody, &ch); err != nil {
			return fmt.Errorf("解析远程 PoW 失败: %w", err)
		}
		solveStart := time.Now()
		y, err := computeGyingPow(ctx, &ch)
		if err != nil {
			return err
		}
		if g.powMinWait > 0 {
			if rem := g.powMinWait - time.Since(solveStart); rem > 0 {
				timer := time.NewTimer(rem)
				select {
				case <-ctx.Done():
					timer.Stop()
					return ctx.Err()
				case <-timer.C:
				}
			}
		}
		submitURL = powURL
		form = url.Values{}
		form.Set("y", y)
		subID := strings.TrimSpace(ch.ChallengeID)
		if subID == "" {
			subID = cid
		}
		if subID != "" {
			form.Set("id", subID)
		}
	}
	respBody, status, err := g.submitForm(ctx, client, submitURL, baseURL+"/", form)
	if err != nil {
		return err
	}
	if status >= 400 {
		return fmt.Errorf("提交验证失败（HTTP %d）", status)
	}
	if isGyingBotChallenge(respBody) {
		return fmt.Errorf("机器人验证循环")
	}
	var vr gyingVerifyResp
	if err := json.Unmarshal(respBody, &vr); err != nil {
		return fmt.Errorf("验证响应解析失败: %w", err)
	}
	if !vr.Success {
		if vr.Msg != "" {
			return fmt.Errorf("机器人验证未通过: %s", vr.Msg)
		}
		return fmt.Errorf("机器人验证未通过")
	}
	return nil
}

func (g *GyingProvider) getWithChallenge(ctx context.Context, client *http.Client, baseURL, targetURL string) ([]byte, int, error) {
	for attempt := 0; attempt < 2; attempt++ {
		body, status, err := siteGET(ctx, client, targetURL, baseURL+"/", defaultSiteMaxBodySize)
		if err != nil {
			return nil, status, err
		}
		if status == http.StatusTooManyRequests {
			return body, status, fmt.Errorf("rate_limited: HTTP 429")
		}
		if isGyingBotChallenge(body) {
			if attempt == 0 {
				if cerr := g.solveChallenge(ctx, client, baseURL, targetURL, body); cerr != nil {
					return body, status, fmt.Errorf("anti_bot: %w", cerr)
				}
				continue
			}
			return body, status, fmt.Errorf("anti_bot: 二次请求仍触发反爬挑战")
		}
		return body, status, nil
	}
	return nil, 0, fmt.Errorf("anti_bot: 验证次数耗尽")
}

func (g *GyingProvider) login(ctx context.Context, client *http.Client, baseURL, username, password string) (string, error) {
	homeURL := strings.TrimRight(baseURL, "/") + "/"
	loginURL := strings.TrimRight(baseURL, "/") + "/user/login"
	_, status, err := g.getWithChallenge(ctx, client, baseURL, homeURL)
	if err == nil && status == http.StatusNotFound {
		_, status, err = g.getWithChallenge(ctx, client, baseURL, loginURL)
	}
	if err != nil || status >= 400 {
		if err != nil {
			return "", err
		}
		return "", fmt.Errorf("打开站点首页失败（HTTP %d）", status)
	}
	form := url.Values{}
	form.Set("code", "")
	form.Set("siteid", "1")
	form.Set("dosubmit", "1")
	form.Set("cookietime", "10506240")
	form.Set("username", username)
	form.Set("password", password)
	body, status, err := g.submitForm(ctx, client, loginURL, homeURL, form)
	if err != nil {
		return "", err
	}
	if isGyingBotChallenge(body) {
		if cerr := g.solveChallenge(ctx, client, baseURL, loginURL, body); cerr != nil {
			return "", fmt.Errorf("anti_bot: %w", cerr)
		}
		body, status, err = g.submitForm(ctx, client, loginURL, homeURL, form)
		if err != nil {
			return "", err
		}
	}
	if status == http.StatusTooManyRequests {
		return "", fmt.Errorf("rate_limited: HTTP 429")
	}
	var resp struct {
		Code any    `json:"code"`
		Msg  string `json:"msg"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return "", fmt.Errorf("登录响应格式异常")
	}
	codeStr := strings.TrimSpace(cfgString(resp.Code))
	if codeStr != "200" {
		if resp.Msg != "" {
			return "", fmt.Errorf("观影登录失败（%s）", resp.Msg)
		}
		return "", fmt.Errorf("观影登录失败（code=%s）", codeStr)
	}
	cookie := exportJarCookies(client, baseURL)
	g.persistCookie(cookie)
	return cookie, nil
}

func (g *GyingProvider) persistCookie(cookie string) {
	if g.db == nil || strings.TrimSpace(cookie) == "" {
		return
	}
	plugs, err := g.db.ListPlugins()
	if err != nil {
		return
	}
	for _, p := range plugs {
		if p.ID != "ext_src_gying" {
			continue
		}
		cfg := make(map[string]any, len(p.Config)+1)
		for k, v := range p.Config {
			cfg[k] = v
		}
		cfg["cookie"] = cookie
		_ = g.db.SavePlugin("ext_src_gying", p.Enabled, cfg)
		break
	}
}

func (g *GyingProvider) Search(ctx context.Context, q SearchQuery) ([]Candidate, error) {
	cfg := resolveSiteConfig(g.db, "ext_src_gying", "https://www.xn--wcv59z.com", true, 3, 6)
	if !cfg.Enabled && !q.DirectTest {
		return nil, nil
	}
	kw := strings.TrimSpace(q.Keyword)
	if kw == "" {
		return nil, nil
	}
	cookie := strings.TrimSpace(cfgString(cfg.Raw["cookie"]))
	user := strings.TrimSpace(cfgString(cfg.Raw["username"]))
	pass := strings.TrimSpace(cfgString(cfg.Raw["password"]))
	if cookie == "" && (user == "" || pass == "") {
		if g.legacy != nil {
			if lh := g.legacy.Health(ctx); lh.Healthy {
				return g.legacy.Search(ctx, q)
			}
		}
		if q.DirectTest {
			return nil, fmt.Errorf("观影需登录后才可搜索：请填写账号密码（支持自动登录）或粘贴登录 Cookie")
		}
		return nil, nil
	}

	cacheKey := fmt.Sprintf("gying|%s|%s|%d|%s", cfg.BaseURL, kw, cfg.MaxResults, ShortHash8(cfg.ProxyURL+"|"+cookie))
	if !q.DirectTest {
		if cached, ok := g.cache.get(cacheKey); ok {
			for i := range cached {
				cached[i].SubscriptionID = q.SubscriptionID
			}
			return cached, nil
		}
	}

	select {
	case g.execSem <- struct{}{}:
		defer func() { <-g.execSem }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	g.stateMu.Lock()
	now := g.nowFn()
	openUntil := g.openUntil
	lastMsg := g.lastTripMsg
	lastRun := g.lastRunAt
	g.stateMu.Unlock()
	if now.Before(openUntil) {
		return nil, fmt.Errorf("观影熔断冷却中（剩余 %s）：%s", openUntil.Sub(now).Round(time.Second), lastMsg)
	}
	if !lastRun.IsZero() && cfg.MinIntervalS > 0 {
		wait := time.Duration(cfg.MinIntervalS)*time.Second - now.Sub(lastRun)
		if wait > 0 {
			t := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				t.Stop()
				return nil, ctx.Err()
			case <-t.C:
			}
		}
	}

	client, err := newSiteHTTPClient(cfg.effectiveProxy(), time.Duration(cfg.TimeoutSec)*time.Second, true)
	if err != nil {
		return nil, err
	}
	if cookie != "" {
		parseCookieHeaderToJar(client, cfg.BaseURL, cookie)
	} else if _, lerr := g.login(ctx, client, cfg.BaseURL, user, pass); lerr != nil {
		if strings.Contains(strings.ToLower(lerr.Error()), "rate_limited") || strings.Contains(strings.ToLower(lerr.Error()), "anti_bot") {
			g.tripCircuit(lerr.Error())
		}
		return nil, lerr
	}

	searchURL := fmt.Sprintf("%s/search?q=%s&type=0&mode=2", cfg.BaseURL, url.QueryEscape(kw))
	body, status, err := g.getWithChallenge(ctx, client, cfg.BaseURL, searchURL)
	if err == nil && status == http.StatusNotFound {
		legacyURL := cfg.BaseURL + "/s/1---1/" + url.PathEscape(kw)
		body, status, err = g.getWithChallenge(ctx, client, cfg.BaseURL, legacyURL)
		if err == nil {
			searchURL = legacyURL
		}
	}
	g.stateMu.Lock()
	g.lastRunAt = g.nowFn()
	g.stateMu.Unlock()
	if err != nil {
		low := strings.ToLower(err.Error())
		if strings.Contains(low, "anti_bot") || strings.Contains(low, "rate_limited") {
			g.tripCircuit(err.Error())
		}
		return nil, err
	}
	if (status == http.StatusForbidden || isGyingLoginShell(body)) && user != "" && pass != "" {
		if _, lerr := g.login(ctx, client, cfg.BaseURL, user, pass); lerr != nil {
			return nil, lerr
		}
		body, status, err = g.getWithChallenge(ctx, client, cfg.BaseURL, searchURL)
		if err != nil {
			return nil, err
		}
	}
	if status == http.StatusForbidden || isGyingLoginShell(body) {
		return nil, fmt.Errorf("观影登录态已失效，请更新 Cookie 或填写账号密码")
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("观影搜索返回 HTTP %d", status)
	}

	match := reGyingSearchData.FindSubmatch(body)
	if len(match) < 2 {
		return nil, nil
	}
	var sd gyingSearchData
	if err := json.Unmarshal(match[1], &sd); err != nil {
		return nil, fmt.Errorf("观影搜索数据解析失败")
	}
	count := len(sd.L.I)
	if len(sd.L.Title) < count {
		count = len(sd.L.Title)
	}
	if len(sd.L.D) < count {
		count = len(sd.L.D)
	}
	if count > cfg.MaxResults {
		count = cfg.MaxResults
	}

	var out []Candidate
	var circuitErr error
	for i := 0; i < count; i++ {
		if ctx.Err() != nil {
			break
		}
		resID := strings.TrimSpace(sd.L.I[i])
		resType := strings.TrimSpace(sd.L.D[i])
		title := strings.TrimSpace(sd.L.Title[i])
		if resID == "" || resType == "" {
			continue
		}
		if i < len(sd.L.Year) && sd.L.Year[i] > 0 {
			title = fmt.Sprintf("%s (%d)", title, sd.L.Year[i])
		}
		detailURL := fmt.Sprintf("%s/res/downurl/%s/%s", cfg.BaseURL, url.PathEscape(resType), url.PathEscape(resID))
		dBody, dStatus, derr := g.getWithChallenge(ctx, client, cfg.BaseURL, detailURL)
		if derr != nil {
			errMsg := strings.ToLower(derr.Error())
			if strings.Contains(errMsg, "429") || strings.Contains(errMsg, "anti_bot") || strings.Contains(errMsg, "反爬") || strings.Contains(errMsg, "挑战") || strings.Contains(errMsg, "验证") {
				g.tripCircuit(cfg.BaseURL)
				circuitErr = derr
				break
			}
			continue
		}
		if dStatus == http.StatusTooManyRequests {
			g.tripCircuit(cfg.BaseURL)
			circuitErr = fmt.Errorf("rate_limited: HTTP 429")
			break
		}
		if dStatus != http.StatusOK {
			continue
		}
		var detail gyingDetailData
		if err := json.Unmarshal(dBody, &detail); err != nil || detail.Code == 403 {
			continue
		}
		originRef := fmt.Sprintf("gying:%s/%s", resType, resID)
		for j := 0; j < len(detail.Panlist.URL); j++ {
			rawURL := strings.TrimSpace(detail.Panlist.URL[j])
			if rawURL == "" {
				continue
			}
			passCode := ""
			if j < len(detail.Panlist.P) {
				passCode = strings.TrimSpace(detail.Panlist.P[j])
			}
			label := title
			if j < len(detail.Panlist.Name) && strings.TrimSpace(detail.Panlist.Name[j]) != "" {
				label = strings.TrimSpace(detail.Panlist.Name[j])
			}
			if c, ok := makeSiteCandidate(q.SubscriptionID, "gying", originRef, label, rawURL, passCode, -1, 0); ok {
				out = append(out, c)
			}
		}
		for j := 0; j < len(detail.Downlist.List.M); j++ {
			hash := strings.ToLower(strings.TrimSpace(detail.Downlist.List.M[j]))
			if !reGyingMagnetHash.MatchString(hash) {
				continue
			}
			label := title
			if j < len(detail.Downlist.List.T) && strings.TrimSpace(detail.Downlist.List.T[j]) != "" {
				label = strings.TrimSpace(detail.Downlist.List.T[j])
			}
			var sizeB int64
			if j < len(detail.Downlist.List.S) {
				sizeB = parseHumanBytes(detail.Downlist.List.S[j])
			}
			magURL := "magnet:?xt=urn:btih:" + hash
			if label != "" {
				magURL += "&dn=" + url.QueryEscape(label)
			}
			if c, ok := makeSiteCandidate(q.SubscriptionID, "gying", originRef, label, magURL, "", -1, sizeB); ok {
				out = append(out, c)
			}
		}
	}

	if newCookie := exportJarCookies(client, cfg.BaseURL); newCookie != "" && newCookie != cookie {
		g.persistCookie(newCookie)
	}
	out = dedupeCandidates(out)
	if circuitErr != nil {
		return out, circuitErr
	}
	g.stateMu.Lock()
	g.tripCount = 0
	g.stateMu.Unlock()
	if len(out) > 0 {
		g.cache.set(cacheKey, out)
	}
	return out, nil
}
