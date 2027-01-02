// Native pure-Go gying (观影 / hgeme) discovery provider aligned 1:1 with
// the verified Tencent Cloud hgeme_search.py implementation:
// - Mirror pool (www.hgeme.com primary, with legacy fallback)
// - Edge 159 browser headers, Sec-Fetch-* navigation vs XHR distinction & Referer chain
// - Stream JSON decoding of `_obj.<key> = <JSON>` (`_obj.header.u`, `_obj.search.l`)
// - 4-round PoW auto-solver supporting HTML challenge, legacy JSON challenge & XHR {"refresh":1}
// - Login with email suffix fallback, post-login `_obj.header.u` verification & cookie persistence
// - Two-step detail fetching: `GET /{kind}/{id}` + XHR `GET /res/downurl/{kind}/{id}` (including seeds)
package sub

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"math/rand"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/html"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

const (
	defaultGyingBaseURL = "https://www.hgeme.com"
	gyingBrowserUA      = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/159.0.0.0 Safari/537.36 Edg/159.0.0.0"
	gyingSecChUA        = `"Microsoft Edge";v="159", "Not/A)Brand";v="8", "Chromium";v="159"`
	gyingAcceptLang     = "zh-CN,zh;q=0.9,en;q=0.8,en-GB;q=0.7,en-US;q=0.6"
	gyingAcceptHTML     = "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,image/apng,*/*;q=0.8,application/signed-exchange;v=b3;q=0.7"
	gyingAcceptXHR      = "*/*"
	gyingMaxPowSteps    = 2_000_000
	gyingMaxPowHexLen   = 8192
	gyingMaxBodyBytes   = 5 << 20
)

var (
	gyingDefaultMirrors = []string{
		"https://www.hgeme.com",
		"https://hgeme.com",
		"https://hgeme.net",
		"https://hgeme.org",
	}
	gyingSearchPaths = []string{
		"/search?q={q}&type={t}&mode=1",
		"/search?q={q}",
		"/search/{q}",
		"/s/{q}",
		"/mv?q={q}",
		"/rsc?q={q}",
		"/search?keyword={q}",
	}
	gyingEmailSuffixes = []string{
		"@qq.com", "@163.com", "@126.com", "@gmail.com",
		"@foxmail.com", "@outlook.com", "@sina.com", "@139.com",
	}
	gyingDetailKinds = map[string]bool{
		"mv": true, "tv": true, "ac": true, "dm": true,
		"ds": true, "rsc": true, "zjx": true, "bads": true,
	}
	gyingAntiBotMarkers = []string{"安全验证", "正在准备验证", "人机验证", "请完成验证", "cf-chl"}
	gyingLoginMarkers   = []string{"登录后访问", "立即登录", "请先登录", "请登录", "未登录", "登录/注册", "登录后查看"}

	reGyingChallengeJSON  = regexp.MustCompile(`(?s)const\s+json\s*=\s*(\{.*?\})\s*;\s*const\s+jss\s*=`)
	reGyingPowChallengeID = regexp.MustCompile(`powChallengeId\s*=\s*["']([A-Za-z0-9_-]+)["']`)
	reGyingObjAssign      = regexp.MustCompile(`_obj\.([A-Za-z0-9_]+)\s*=\s*`)
	reGyingDetailPath     = regexp.MustCompile(`^/(mv|tv|ac|dm|ds|rsc|zjx|bads)/([A-Za-z0-9_-]{3,})(?:/|$)`)
	reGyingSafeID         = regexp.MustCompile(`^[A-Za-z0-9_-]{3,}$`)
	reGyingEmail          = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)
	reGyingHexOnly        = regexp.MustCompile(`^[0-9a-fA-F]+$`)
	reGyingMagnetHash     = regexp.MustCompile(`(?i)^[a-f0-9]{40}$`)
	reGyingLoginForm      = regexp.MustCompile(`(?i)<input[^>]+type\s*=\s*["']?password`)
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

type gyingDetailData struct {
	Code     any `json:"code"`
	Downlist struct {
		List struct {
			M []string `json:"m"`
			T []string `json:"t"`
			S []string `json:"s"`
			N []string `json:"n"`
			E []any    `json:"e"`
			K []any    `json:"k"`
		} `json:"list"`
	} `json:"downlist"`
	Panlist struct {
		Name  []string `json:"name"`
		P     []string `json:"p"`
		URL   []string `json:"url"`
		Type  []any    `json:"type"`
		User  []string `json:"user"`
		UID   []string `json:"uid"`
		Time  []string `json:"time"`
		Heart []any    `json:"heart"`
		TName []string `json:"tname"`
	} `json:"panlist"`
}

type gyingSession struct {
	provider      *GyingProvider
	client        *http.Client
	baseURL       string
	origin        string
	host          string
	lastURL       string
	loginAttempts int
	lastReqAt     time.Time
}

// GyingProvider implements built-in pure-Go gying/hgeme search aligned with hgeme_search.py.
type GyingProvider struct {
	db         *store.DB
	legacy     *HgemeProvider
	onTrip     func(reason string, cooldown time.Duration)
	cache      *siteResultCache
	nowFn      func() time.Time
	powMinWait time.Duration
	reqDelayLo time.Duration
	reqDelayHi time.Duration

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
		reqDelayLo: 400 * time.Millisecond,
		reqDelayHi: 900 * time.Millisecond,
	}
}

func (g *GyingProvider) Name() string { return "gying" }

// ResetSession clears anti-bot breaker and cached search results.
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
	cfg := resolveSiteConfig(g.db, "ext_src_gying", defaultGyingBaseURL, true, 3, 6)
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
		if lh := g.legacy.Health(ctx); lh.Healthy {
			return ProviderHealth{Name: g.Name(), Healthy: true, Detail: "就绪（兼容旧脚本模式）"}
		}
	}
	return ProviderHealth{Name: g.Name(), Healthy: false, Detail: "待配置 Cookie 或账号密码"}
}

func isGyingDefaultMirrorHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	switch h {
	case "www.hgeme.com", "hgeme.com", "hgeme.net", "hgeme.org", "www.xn--wcv59z.com", "xn--wcv59z.com":
		return true
	default:
		return false
	}
}

func gyingCandidateBases(configuredBase string) []string {
	clean := strings.TrimRight(strings.TrimSpace(configuredBase), "/")
	if clean == "" {
		return append([]string(nil), gyingDefaultMirrors...)
	}
	u, err := url.Parse(clean)
	if err != nil || !isGyingDefaultMirrorHost(u.Hostname()) {
		return []string{clean}
	}
	var out []string
	seen := make(map[string]bool)
	add := func(s string) {
		k := strings.ToLower(strings.TrimRight(s, "/"))
		if !seen[k] {
			seen[k] = true
			out = append(out, strings.TrimRight(s, "/"))
		}
	}
	// Primary verified mirrors first; keep legacy host as fallback if user had it configured.
	if !strings.Contains(strings.ToLower(u.Hostname()), "xn--wcv59z.com") {
		add(clean)
	}
	for _, m := range gyingDefaultMirrors {
		add(m)
	}
	if strings.Contains(strings.ToLower(u.Hostname()), "xn--wcv59z.com") {
		add(clean)
	}
	return out
}

func gyingLoginUsernameCandidates(username string) []string {
	raw := strings.TrimSpace(username)
	if raw == "" {
		return nil
	}
	if reGyingEmail.MatchString(raw) {
		return []string{raw}
	}
	var cands []string
	seen := make(map[string]bool)
	add := func(v string) {
		v = strings.TrimSpace(v)
		if v != "" && !seen[v] {
			seen[v] = true
			cands = append(cands, v)
		}
	}
	decoded := raw
	if strings.Contains(raw, "%") {
		if d, err := url.QueryUnescape(raw); err == nil {
			decoded = strings.TrimSpace(d)
			if decoded != raw && reGyingEmail.MatchString(decoded) {
				add(decoded)
				return cands
			}
		}
	}
	add(raw)
	if decoded != raw {
		add(decoded)
	}
	for _, base := range []string{raw, decoded} {
		if base == "" || strings.ContainsAny(base, " \t\r\n") {
			continue
		}
		if reGyingEmail.MatchString(base) {
			add(base)
			continue
		}
		for _, suffix := range gyingEmailSuffixes {
			add(base + suffix)
		}
	}
	return cands
}

func isGyingLoginFormatError(codeStr, msg string, hasCaptcha bool) bool {
	if codeStr != "403" || hasCaptcha {
		return false
	}
	m := strings.TrimSpace(msg)
	if m == "" {
		return true
	}
	for _, marker := range []string{"用户名", "电子邮件", "邮箱", "格式"} {
		if strings.Contains(m, marker) {
			return true
		}
	}
	return false
}

func parseGyingObjData(body []byte) map[string]any {
	out := make(map[string]any)
	text := string(body)
	idxs := reGyingObjAssign.FindAllStringSubmatchIndex(text, 64)
	for _, loc := range idxs {
		if len(loc) < 4 {
			continue
		}
		key := strings.TrimSpace(text[loc[2]:loc[3]])
		if key == "" || len(key) > 64 {
			continue
		}
		end := loc[1] + (1 << 20)
		if end > len(text) {
			end = len(text)
		}
		dec := json.NewDecoder(strings.NewReader(text[loc[1]:end]))
		dec.UseNumber()
		var val any
		if err := dec.Decode(&val); err != nil {
			continue
		}
		out[key] = val
	}
	return out
}

func gyingLoginState(body []byte) (known bool, loggedIn bool) {
	obj := parseGyingObjData(body)
	hdr, ok := obj["header"].(map[string]any)
	if !ok {
		return false, false
	}
	uVal, hasU := hdr["u"]
	if !hasU {
		return false, false
	}
	uMap, ok := uVal.(map[string]any)
	return true, ok && len(uMap) > 0
}

func gyingPageState(body []byte, status int) string {
	if status == http.StatusTooManyRequests {
		return "rate_limited"
	}
	if status == 0 {
		return "unreachable"
	}
	low := strings.ToLower(string(body))
	for _, m := range gyingAntiBotMarkers {
		if strings.Contains(low, strings.ToLower(m)) {
			return "anti_bot"
		}
	}
	if status == http.StatusForbidden {
		return "need_login"
	}
	if status < 200 || status >= 300 {
		return "http_error"
	}
	if known, logged := gyingLoginState(body); known {
		if !logged {
			return "need_login"
		}
		return "ok"
	}
	text := string(body)
	for _, marker := range gyingLoginMarkers {
		if strings.Contains(text, marker) {
			return "need_login"
		}
	}
	if reGyingLoginForm.Match(body) {
		return "need_login"
	}
	return "ok"
}

// detectGyingPowTrigger identifies HTML PoW page, legacy inline JSON challenge,
// or XHR JSON `{"refresh": 1}` challenge trigger.
func detectGyingPowTrigger(body []byte) (kind string, challengeID string) {
	if len(body) == 0 {
		return "", ""
	}
	if m := reGyingChallengeJSON.FindSubmatch(body); len(m) == 2 {
		return "legacy_html", ""
	}
	if cm := reGyingPowChallengeID.FindSubmatch(body); len(cm) == 2 {
		return "html", strings.TrimSpace(string(cm[1]))
	}
	text := string(body)
	if strings.Contains(text, "浏览器安全验证") &&
		(strings.Contains(text, "powSolve") || strings.Contains(text, "pow.core") || strings.Contains(text, "正在准备验证")) {
		return "html", ""
	}
	if strings.Contains(text, "powSolve-") || strings.Contains(text, "pow.core-") || strings.Contains(text, "pow.worker-") || strings.Contains(text, "/res/pow") {
		return "html", ""
	}
	trimmed := strings.TrimSpace(text)
	if strings.HasPrefix(trimmed, "{") {
		var m map[string]any
		if json.Unmarshal([]byte(trimmed), &m) == nil {
			if rv, ok := m["refresh"]; ok {
				switch tv := rv.(type) {
				case float64:
					if tv == 1 {
						return "json", ""
					}
				case string:
					if strings.TrimSpace(tv) == "1" {
						return "json", ""
					}
				case bool:
					if tv {
						return "json", ""
					}
				}
			}
		}
	}
	return "", ""
}

func computeGyingPow(ctx context.Context, ch *gyingChallengeData) (string, error) {
	if ch == nil || ch.N == "" || ch.X == "" || ch.T < 0 {
		return "", fmt.Errorf("PoW 参数无效")
	}
	if len(ch.N) > gyingMaxPowHexLen || len(ch.X) > gyingMaxPowHexLen {
		return "", fmt.Errorf("PoW 参数长度超出安全上限")
	}
	if !reGyingHexOnly.MatchString(ch.N) || !reGyingHexOnly.MatchString(ch.X) {
		return "", fmt.Errorf("PoW 参数格式无效")
	}
	if ch.T > gyingMaxPowSteps {
		return "", fmt.Errorf("PoW 迭代次数超出安全上限")
	}
	mod, ok := new(big.Int).SetString(ch.N, 16)
	if !ok || mod.Cmp(big.NewInt(1)) <= 0 {
		return "", fmt.Errorf("PoW 模数无效")
	}
	y, ok := new(big.Int).SetString(ch.X, 16)
	if !ok || y.Sign() < 0 {
		return "", fmt.Errorf("PoW 初值无效")
	}
	deadline := time.Now().Add(15 * time.Second)
	checkMask := 4095
	if len(ch.N) > 512 {
		checkMask = 255
	}
	for i := 0; i < ch.T; i++ {
		if i&checkMask == 0 {
			if ctx != nil && ctx.Err() != nil {
				return "", ctx.Err()
			}
			if time.Now().After(deadline) {
				return "", fmt.Errorf("PoW 计算超时")
			}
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
	deadline := time.Now().Add(15 * time.Second)
	for n := 0; n <= maxNonce && len(remaining) > 0; n++ {
		if n&4095 == 0 {
			if ctx != nil && ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if time.Now().After(deadline) {
				return nil, fmt.Errorf("哈希验证超时")
			}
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
	skipAttrs := map[string]bool{
		"path": true, "domain": true, "expires": true, "max-age": true,
		"secure": true, "httponly": true, "samesite": true, "priority": true,
	}
	var cookies []*http.Cookie
	for _, part := range strings.Split(rawCookie, ";") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			continue
		}
		k := strings.TrimSpace(kv[0])
		v := strings.TrimSpace(kv[1])
		if k == "" || skipAttrs[strings.ToLower(k)] {
			continue
		}
		cookies = append(cookies, &http.Cookie{Name: k, Value: v, Path: "/"})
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
	seen := make(map[string]bool)
	for _, c := range client.Jar.Cookies(u) {
		if c.Name == "" {
			continue
		}
		pair := c.Name + "=" + c.Value
		if !seen[pair] {
			seen[pair] = true
			parts = append(parts, pair)
		}
	}
	return strings.Join(parts, "; ")
}

func newGyingHTTPClient(proxyURL string, timeout time.Duration, baseParsed *url.URL) (*http.Client, error) {
	client, err := newSiteHTTPClient(proxyURL, timeout, true)
	if err != nil {
		return nil, err
	}
	viaProxy := strings.TrimSpace(proxyURL) != ""
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 6 {
			return fmt.Errorf("重定向次数过多")
		}
		if err := checkSafeSiteRedirect(req, via, viaProxy); err != nil {
			return err
		}
		if baseParsed != nil && !isSameOrigin(req.URL, baseParsed) {
			return fmt.Errorf("拦截跨站重定向: %s", req.URL.Hostname())
		}
		return nil
	}
	return client, nil
}

func (g *GyingProvider) newSession(proxyURL string, timeout time.Duration, baseURL, cookie string) (*gyingSession, error) {
	bp, err := url.Parse(baseURL)
	if err != nil || bp.Host == "" {
		return nil, fmt.Errorf("观影站点地址无效: %s", baseURL)
	}
	client, err := newGyingHTTPClient(proxyURL, timeout, bp)
	if err != nil {
		return nil, err
	}
	if cookie != "" {
		parseCookieHeaderToJar(client, baseURL, cookie)
	}
	return &gyingSession{
		provider: g,
		client:   client,
		baseURL:  strings.TrimRight(baseURL, "/"),
		origin:   bp.Scheme + "://" + bp.Host,
		host:     bp.Hostname(),
	}, nil
}

func (s *gyingSession) politeWait(ctx context.Context) error {
	if s.lastReqAt.IsZero() {
		s.lastReqAt = time.Now()
		return nil
	}
	lo, hi := s.provider.reqDelayLo, s.provider.reqDelayHi
	if hi <= 0 {
		s.lastReqAt = time.Now()
		return nil
	}
	delay := lo
	if hi > lo {
		delay += time.Duration(rand.Int63n(int64(hi - lo)))
	}
	if wait := delay - time.Since(s.lastReqAt); wait > 0 {
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		case <-t.C:
		}
	}
	s.lastReqAt = time.Now()
	return nil
}

func (s *gyingSession) applyHeaders(req *http.Request, navigate bool, referer, contentType string, withOrigin bool, extra map[string]string) {
	if navigate {
		req.Header.Set("Accept", gyingAcceptHTML)
		req.Header.Set("Sec-Fetch-Dest", "document")
		req.Header.Set("Sec-Fetch-Mode", "navigate")
		req.Header.Set("Sec-Fetch-User", "?1")
		req.Header.Set("Upgrade-Insecure-Requests", "1")
	} else {
		req.Header.Set("Accept", gyingAcceptXHR)
		req.Header.Set("Sec-Fetch-Dest", "empty")
		req.Header.Set("Sec-Fetch-Mode", "cors")
	}
	if referer != "" {
		req.Header.Set("Referer", referer)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
	} else if navigate {
		req.Header.Set("Sec-Fetch-Site", "none")
	} else {
		req.Header.Set("Sec-Fetch-Site", "same-origin")
	}
	req.Header.Set("Accept-Language", gyingAcceptLang)
	req.Header.Set("Sec-Ch-Ua", gyingSecChUA)
	req.Header.Set("Sec-Ch-Ua-Mobile", "?0")
	req.Header.Set("Sec-Ch-Ua-Platform", `"Windows"`)
	req.Header.Set("User-Agent", gyingBrowserUA)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if withOrigin {
		req.Header.Set("Origin", s.origin)
	}
	for k, v := range extra {
		req.Header.Set(k, v)
	}
}

func (s *gyingSession) sendOnce(ctx context.Context, method, targetURL string, navigate bool, referer, contentType string, withOrigin bool, formBody string, extra map[string]string) ([]byte, string, int, error) {
	if err := validateOutboundTargetURL(targetURL); err != nil {
		return nil, targetURL, 0, err
	}
	if err := s.politeWait(ctx); err != nil {
		return nil, targetURL, 0, err
	}
	var bodyReader io.Reader
	if formBody != "" {
		bodyReader = strings.NewReader(formBody)
	}
	req, err := http.NewRequestWithContext(ctx, method, targetURL, bodyReader)
	if err != nil {
		return nil, targetURL, 0, err
	}
	s.applyHeaders(req, navigate, referer, contentType, withOrigin, extra)
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, targetURL, 0, err
	}
	defer drainAndClose(resp.Body)
	data, rerr := readLimited(resp.Body, gyingMaxBodyBytes)
	finalURL := targetURL
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL.String()
	}
	return data, finalURL, resp.StatusCode, rerr
}

func (s *gyingSession) solvePow(ctx context.Context, kind, challengeID, pageURL string, body []byte) error {
	var form url.Values
	submitURL := s.baseURL + "/res/pow"
	if kind == "legacy_html" {
		m := reGyingChallengeJSON.FindSubmatch(body)
		if len(m) < 2 {
			return fmt.Errorf("解析验证 JSON 失败")
		}
		var ch gyingChallengeData
		if err := json.Unmarshal(m[1], &ch); err != nil {
			return fmt.Errorf("解析挑战 JSON 失败: %w", err)
		}
		submitURL = pageURL
		form = url.Values{}
		form.Set("action", "verify")
		form.Set("id", ch.ID)
		if ch.N != "" && ch.X != "" && ch.T > 0 {
			y, err := computeGyingPow(ctx, &ch)
			if err != nil {
				return err
			}
			form.Set("y", y)
		} else {
			nonces, err := solveGyingLegacyHash(ctx, &ch)
			if err != nil {
				return err
			}
			for _, n := range nonces {
				form.Add("nonce[]", strconv.Itoa(n))
			}
		}
	} else {
		var extra map[string]string
		if challengeID != "" {
			extra = map[string]string{"X-Pow-Id": challengeID}
		}
		pBody, _, pStatus, perr := s.sendOnce(ctx, http.MethodGet, submitURL, false, pageURL, "", false, "", extra)
		if perr != nil {
			return fmt.Errorf("获取远程 PoW 失败: %w", perr)
		}
		if pStatus < 200 || pStatus >= 300 {
			return fmt.Errorf("获取远程 PoW 失败（HTTP %d）", pStatus)
		}
		var ch gyingChallengeData
		if err := json.Unmarshal(pBody, &ch); err != nil {
			return fmt.Errorf("解析远程 PoW 失败: %w", err)
		}
		start := time.Now()
		y, err := computeGyingPow(ctx, &ch)
		if err != nil {
			return err
		}
		if s.provider.powMinWait > 0 {
			if rem := s.provider.powMinWait - time.Since(start); rem > 0 {
				t := time.NewTimer(rem)
				select {
				case <-ctx.Done():
					t.Stop()
					return ctx.Err()
				case <-t.C:
				}
			}
		}
		cid := strings.TrimSpace(ch.ChallengeID)
		if cid == "" {
			cid = challengeID
		}
		form = url.Values{}
		form.Set("y", y)
		if cid != "" {
			form.Set("id", cid)
		}
	}
	vBody, _, vStatus, verr := s.sendOnce(ctx, http.MethodPost, submitURL, false, pageURL, "application/x-www-form-urlencoded", true, form.Encode(), nil)
	if verr != nil {
		return verr
	}
	if vStatus < 200 || vStatus >= 300 {
		return fmt.Errorf("提交验证失败（HTTP %d）", vStatus)
	}
	var vr gyingVerifyResp
	if err := json.Unmarshal(vBody, &vr); err != nil {
		return fmt.Errorf("验证响应解析失败: %w", err)
	}
	if !vr.Success {
		if vr.Msg != "" {
			return fmt.Errorf("安全验证未通过: %s", vr.Msg)
		}
		return fmt.Errorf("安全验证未通过")
	}
	return nil
}

func (s *gyingSession) doRequest(ctx context.Context, method, targetURL string, navigate bool, referer, contentType string, withOrigin bool, formBody string) ([]byte, string, int, error) {
	if referer == "" && s.lastURL != "" {
		referer = s.lastURL
	}
	var lastBody []byte
	var lastFinal string
	var lastStatus int
	var lastErr error
	for attempt := 0; attempt < 4; attempt++ {
		body, finalURL, status, err := s.sendOnce(ctx, method, targetURL, navigate, referer, contentType, withOrigin, formBody, nil)
		lastBody, lastFinal, lastStatus, lastErr = body, finalURL, status, err
		if err != nil {
			if attempt < 3 && ctx.Err() == nil {
				t := time.NewTimer(800 * time.Millisecond)
				select {
				case <-ctx.Done():
					t.Stop()
					return body, finalURL, status, ctx.Err()
				case <-t.C:
				}
				continue
			}
			return body, finalURL, status, err
		}
		if status == http.StatusTooManyRequests {
			return body, finalURL, status, fmt.Errorf("rate_limited: HTTP 429")
		}
		if kind, cid := detectGyingPowTrigger(body); kind != "" {
			pageURL := finalURL
			if kind == "json" {
				if s.lastURL != "" {
					pageURL = s.lastURL
				} else {
					pageURL = s.origin + "/"
				}
			}
			if perr := s.solvePow(ctx, kind, cid, pageURL, body); perr != nil {
				if attempt < 3 && ctx.Err() == nil {
					t := time.NewTimer(900 * time.Millisecond)
					select {
					case <-ctx.Done():
						t.Stop()
						return body, finalURL, status, ctx.Err()
					case <-t.C:
					}
					continue
				}
				return body, finalURL, status, fmt.Errorf("anti_bot: %w", perr)
			}
			if s.provider.powMinWait > 0 {
				t := time.NewTimer(350 * time.Millisecond)
				select {
				case <-ctx.Done():
					t.Stop()
					return body, finalURL, status, ctx.Err()
				case <-t.C:
				}
			}
			continue
		}
		if navigate && status >= 200 && status < 300 {
			s.lastURL = finalURL
		}
		return body, finalURL, status, nil
	}
	if lastErr != nil {
		return lastBody, lastFinal, lastStatus, lastErr
	}
	if kind, _ := detectGyingPowTrigger(lastBody); kind != "" {
		return lastBody, lastFinal, lastStatus, fmt.Errorf("anti_bot: PoW 验证重试次数耗尽")
	}
	return lastBody, lastFinal, lastStatus, nil
}

func (s *gyingSession) login(ctx context.Context, username, password string, persist bool) (string, error) {
	cands := gyingLoginUsernameCandidates(username)
	if len(cands) == 0 || password == "" {
		return "", fmt.Errorf("缺少账号或密码")
	}
	loginURL := s.baseURL + "/user/login"
	page, _, status, err := s.doRequest(ctx, http.MethodGet, loginURL, true, s.baseURL+"/user/logout", "", false, "")
	if err != nil {
		return "", err
	}
	if status == http.StatusTooManyRequests {
		return "", fmt.Errorf("rate_limited: HTTP 429")
	}
	if status < 200 || status >= 300 {
		return "", fmt.Errorf("获取登录页失败（HTTP %d）", status)
	}
	if st := gyingPageState(page, status); st == "anti_bot" {
		return "", fmt.Errorf("anti_bot: 访问登录页触发安全验证")
	}

	var loginOK bool
	var lastMsg string
	for idx, cand := range cands {
		form := url.Values{}
		form.Set("code", "")
		form.Set("siteid", "1")
		form.Set("dosubmit", "1")
		form.Set("cookietime", "10506240")
		form.Set("username", cand)
		form.Set("password", password)
		respBody, _, respStatus, rerr := s.doRequest(ctx, http.MethodPost, loginURL, false, loginURL, "application/x-www-form-urlencoded", true, form.Encode())
		if rerr != nil {
			return "", rerr
		}
		if respStatus == http.StatusTooManyRequests {
			return "", fmt.Errorf("rate_limited: HTTP 429")
		}
		if respStatus < 200 || respStatus >= 300 {
			return "", fmt.Errorf("登录接口 HTTP %d", respStatus)
		}
		var resp struct {
			Code    any    `json:"code"`
			Msg     string `json:"msg"`
			Message string `json:"message"`
			Captcha any    `json:"captcha"`
		}
		if err := json.Unmarshal(respBody, &resp); err != nil {
			return "", fmt.Errorf("登录响应格式异常（可能触发人机验证）")
		}
		codeStr := strings.TrimSpace(cfgString(resp.Code))
		if codeStr == "200" {
			loginOK = true
			break
		}
		msg := strings.TrimSpace(resp.Msg)
		if msg == "" {
			msg = strings.TrimSpace(resp.Message)
		}
		hasCaptcha := resp.Captcha != nil && cfgString(resp.Captcha) != "" && cfgString(resp.Captcha) != "false"
		if isGyingLoginFormatError(codeStr, msg, hasCaptcha) && idx+1 < len(cands) {
			continue
		}
		detail := "code=" + codeStr
		if hasCaptcha {
			detail += "，需要图形点选验证码"
		}
		if msg != "" {
			detail += "，" + msg
		}
		lastMsg = detail
		break
	}
	if !loginOK {
		if lastMsg == "" {
			lastMsg = "无可用用户名候选"
		}
		return "", fmt.Errorf("观影登录失败（%s）", lastMsg)
	}

	// Verify session actually took effect via homepage `_obj.header.u`.
	homeBody, _, homeStatus, herr := s.doRequest(ctx, http.MethodGet, s.baseURL+"/", true, loginURL, "", false, "")
	if herr != nil {
		return "", herr
	}
	homeState := gyingPageState(homeBody, homeStatus)
	if homeState == "anti_bot" || homeState == "rate_limited" {
		return "", fmt.Errorf("%s: 登录后校验被拦截", homeState)
	}
	if known, logged := gyingLoginState(homeBody); known && !logged {
		return "", fmt.Errorf("登录接口返回成功但登录态未生效")
	} else if !known && homeState == "need_login" {
		return "", fmt.Errorf("登录接口返回成功但登录态未生效")
	}
	cookie := exportJarCookies(s.client, s.baseURL)
	if persist && cookie != "" {
		s.provider.persistCookie(cookie, s.baseURL)
	}
	return cookie, nil
}

func (s *gyingSession) fetchPage(ctx context.Context, targetURL, user, pass string, allowRelogin bool) ([]byte, string, int, string, error) {
	body, finalURL, status, err := s.doRequest(ctx, http.MethodGet, targetURL, true, "", "", false, "")
	if err != nil {
		return body, finalURL, status, "", err
	}
	st := gyingPageState(body, status)
	if st == "need_login" && allowRelogin && user != "" && pass != "" && s.loginAttempts < 2 {
		s.loginAttempts++
		if _, lerr := s.login(ctx, user, pass, true); lerr != nil {
			return body, finalURL, status, st, lerr
		}
		body, finalURL, status, err = s.doRequest(ctx, http.MethodGet, targetURL, true, "", "", false, "")
		if err != nil {
			return body, finalURL, status, "", err
		}
		st = gyingPageState(body, status)
	}
	return body, finalURL, status, st, nil
}

func (g *GyingProvider) persistCookie(cookie, activeBase string) {
	if g.db == nil || strings.TrimSpace(cookie) == "" {
		return
	}
	patch := map[string]any{"cookie": cookie}
	if activeBase != "" && isGyingDefaultMirrorHost(strings.TrimPrefix(strings.TrimPrefix(strings.ToLower(activeBase), "https://"), "http://")) {
		patch["baseUrl"] = activeBase
	}
	_ = g.db.PatchPluginConfigKeys("ext_src_gying", patch)
}

func gyingKindArg(mediaType string) string {
	switch strings.ToLower(strings.TrimSpace(mediaType)) {
	case "movie":
		return "mv"
	case "anime":
		return "ac"
	case "tv", "variety":
		return "tv"
	default:
		return ""
	}
}

func (g *GyingProvider) Login(ctx context.Context) (int, error) {
	cfg := resolveSiteConfig(g.db, "ext_src_gying", defaultGyingBaseURL, true, 3, 6)
	user := strings.TrimSpace(cfgString(cfg.Raw["username"]))
	pass := cfgString(cfg.Raw["password"])
	if user == "" || pass == "" {
		return 0, fmt.Errorf("请先填写观影账号和密码")
	}
	select {
	case g.execSem <- struct{}{}:
		defer func() { <-g.execSem }()
	case <-ctx.Done():
		return 0, ctx.Err()
	}
	bases := gyingCandidateBases(cfg.BaseURL)
	var lastErr error
	for _, base := range bases {
		sess, err := g.newSession(cfg.effectiveProxy(), time.Duration(cfg.TimeoutSec)*time.Second, base, "")
		if err != nil {
			lastErr = err
			continue
		}
		cookie, lerr := sess.login(ctx, user, pass, true)
		if lerr != nil {
			lastErr = lerr
			low := strings.ToLower(lerr.Error())
			if strings.Contains(low, "anti_bot") || strings.Contains(low, "rate_limited") {
				g.tripCircuit(lerr.Error())
				return 0, lerr
			}
			if strings.Contains(lerr.Error(), "图形点选验证码") || strings.Contains(lerr.Error(), "密码") {
				return 0, lerr
			}
			continue
		}
		if strings.TrimSpace(cookie) == "" {
			lastErr = fmt.Errorf("登录完成但未获取到有效 Cookie")
			continue
		}
		g.ResetSession()
		cnt := 0
		for _, part := range strings.Split(cookie, ";") {
			if strings.Contains(strings.TrimSpace(part), "=") {
				cnt++
			}
		}
		if cnt == 0 {
			cnt = 1
		}
		return cnt, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("观影登录失败")
	}
	return 0, lastErr
}

type gyingSearchItem struct {
	title string
	kind  string
	id    string
	year  int
	url   string
}

func extractGyingSearchItems(baseURL string, body []byte, kindFilter string) []gyingSearchItem {
	var out []gyingSearchItem
	seen := make(map[string]bool)
	addItem := func(it gyingSearchItem) {
		if it.id == "" || !gyingDetailKinds[it.kind] || !reGyingSafeID.MatchString(it.id) {
			return
		}
		if kindFilter != "" && it.kind != kindFilter {
			return
		}
		if it.url == "" {
			it.url = fmt.Sprintf("%s/%s/%s", baseURL, it.kind, it.id)
		}
		key := it.kind + "/" + it.id
		if seen[key] {
			return
		}
		seen[key] = true
		if it.title == "" {
			it.title = it.id
		}
		out = append(out, it)
	}

	// 1. Primary: `_obj.search.l` (aligned with hgeme_search.py)
	obj := parseGyingObjData(body)
	if searchObj, ok := obj["search"].(map[string]any); ok {
		data := searchObj
		if lObj, ok := searchObj["l"].(map[string]any); ok {
			data = lObj
		}
		titles, _ := data["title"].([]any)
		kinds, _ := data["d"].([]any)
		ids, _ := data["i"].([]any)
		years, _ := data["year"].([]any)
		for i := 0; i < len(titles) && i < len(ids); i++ {
			title, _ := titles[i].(string)
			ident, _ := ids[i].(string)
			k := ""
			if i < len(kinds) {
				k, _ = kinds[i].(string)
			}
			yr := 0
			if i < len(years) {
				yr = cfgInt(years[i], 0)
			}
			addItem(gyingSearchItem{
				title: strings.TrimSpace(title),
				kind:  strings.TrimSpace(k),
				id:    strings.TrimSpace(ident),
				year:  yr,
			})
		}
	}

	// 2. Fallback: HTML anchor links matching `/(mv|tv|ac|dm|ds|rsc|zjx|bads)/<id>`
	if doc, err := parseHTMLDoc(body); err == nil {
		for _, a := range findNodes(doc, func(n *html.Node) bool {
			return n.Type == html.ElementNode && strings.EqualFold(n.Data, "a")
		}) {
			href := strings.TrimSpace(attrVal(a, "href"))
			if href == "" {
				continue
			}
			abs := resolveAbsURL(baseURL, href)
			u, uerr := url.Parse(abs)
			if uerr != nil {
				continue
			}
			m := reGyingDetailPath.FindStringSubmatch(u.Path)
			if len(m) < 3 {
				continue
			}
			title := strings.TrimSpace(innerText(a, false))
			if title == "" {
				title = strings.TrimSpace(attrVal(a, "title"))
			}
			addItem(gyingSearchItem{
				title: title,
				kind:  m[1],
				id:    m[2],
				url:   fmt.Sprintf("%s/%s/%s", baseURL, m[1], m[2]),
			})
		}
	}
	return out
}

func parseGyingDetailData(apiBody []byte, subID, originRef, title string) ([]Candidate, bool) {
	var detail gyingDetailData
	if json.Unmarshal(apiBody, &detail) != nil || strings.TrimSpace(cfgString(detail.Code)) != "200" {
		return nil, false
	}
	var out []Candidate
	for j := 0; j < len(detail.Panlist.URL); j++ {
		rawURL := strings.TrimSpace(detail.Panlist.URL[j])
		if rawURL == "" {
			continue
		}
		passCode := ""
		if j < len(detail.Panlist.P) {
			passCode = cleanPassCode(detail.Panlist.P[j])
		}
		label := title
		if j < len(detail.Panlist.Name) && strings.TrimSpace(detail.Panlist.Name[j]) != "" {
			label = strings.TrimSpace(detail.Panlist.Name[j])
		}
		if c, ok := makeSiteCandidate(subID, "gying", originRef, label, rawURL, passCode, -1, 0); ok {
			if j < len(detail.Panlist.User) {
				setCandidateSharer(&c, detail.Panlist.User[j])
			}
			if j < len(detail.Panlist.UID) {
				if uid := strings.TrimSpace(detail.Panlist.UID[j]); uid != "" {
					if c.RawMeta == nil {
						c.RawMeta = make(map[string]any)
					}
					c.RawMeta["sharerId"] = uid
				}
			}
			if j < len(detail.Panlist.Time) {
				if tm := strings.TrimSpace(detail.Panlist.Time[j]); tm != "" {
					if c.RawMeta == nil {
						c.RawMeta = make(map[string]any)
					}
					c.RawMeta["sharedAt"] = tm
				}
			}
			if j < len(detail.Panlist.Heart) {
				if h := cfgInt(detail.Panlist.Heart[j], 0); h > 0 {
					if c.RawMeta == nil {
						c.RawMeta = make(map[string]any)
					}
					c.RawMeta["heart"] = h
				}
			}
			out = append(out, c)
		}
	}
	for j := 0; j < len(detail.Downlist.List.M); j++ {
		if j < len(detail.Downlist.List.K) {
			kv := strings.TrimSpace(cfgString(detail.Downlist.List.K[j]))
			if kv != "" && kv != "0" {
				continue
			}
		}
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
		seeds := -1
		if j < len(detail.Downlist.List.E) {
			seeds = parseSeedsAny(detail.Downlist.List.E[j])
		}
		if seeds < 0 && j < len(detail.Downlist.List.N) {
			if n, ok := ExtractSeedsFromContext(detail.Downlist.List.N[j]); ok {
				seeds = n
			}
		}
		if seeds < 0 {
			if n, ok := ExtractSeedsFromContext(label); ok {
				seeds = n
			}
		}
		magURL := "magnet:?xt=urn:btih:" + hash
		if label != "" {
			magURL += "&dn=" + url.QueryEscape(label)
		}
		if c, ok := makeSiteCandidate(subID, "gying", originRef, label, magURL, "", seeds, sizeB); ok {
			if seeds >= 0 {
				if c.RawMeta == nil {
					c.RawMeta = make(map[string]any)
				}
				c.RawMeta["activitySource"] = "gying"
			}
			out = append(out, c)
		}
	}
	return out, true
}

func (g *GyingProvider) searchOnMirror(ctx context.Context, cfg SitePluginConfig, baseURL, cookie, user, pass, kw, kindFilter, subID string) ([]Candidate, string, error) {
	sess, err := g.newSession(cfg.effectiveProxy(), time.Duration(cfg.TimeoutSec)*time.Second, baseURL, cookie)
	if err != nil {
		return nil, "unreachable", err
	}
	// Warm up homepage + verify login state + seed Referer (mirrors hgeme_search.py).
	_, _, _, homeState, herr := sess.fetchPage(ctx, sess.baseURL+"/", user, pass, true)
	if herr != nil {
		return nil, homeState, herr
	}
	if homeState == "anti_bot" || homeState == "rate_limited" {
		return nil, homeState, fmt.Errorf("%s: 访问首页触发反爬保护", homeState)
	}
	if homeState == "need_login" {
		return nil, "need_login", fmt.Errorf("观影登录态已失效，请重新点击登录或更新 Cookie")
	}

	qEsc := url.QueryEscape(kw)
	tEsc := url.QueryEscape(kindFilter)
	var items []gyingSearchItem
	sawOK := false
	lastState := "unreachable"
	for _, tpl := range gyingSearchPaths {
		rel := strings.ReplaceAll(strings.ReplaceAll(tpl, "{q}", qEsc), "{t}", tEsc)
		sURL := sess.baseURL + rel
		sBody, _, sStatus, sState, serr := sess.fetchPage(ctx, sURL, user, pass, true)
		if serr != nil {
			lastState = sState
			if sState == "anti_bot" || sState == "rate_limited" || strings.Contains(serr.Error(), "anti_bot") || strings.Contains(serr.Error(), "rate_limited") {
				return nil, sState, serr
			}
			continue
		}
		if sState == "anti_bot" || sState == "rate_limited" || sState == "need_login" {
			return nil, sState, fmt.Errorf("观影搜索状态异常：%s", sState)
		}
		if sStatus != http.StatusOK {
			lastState = sState
			continue
		}
		sawOK = true
		found := extractGyingSearchItems(sess.baseURL, sBody, kindFilter)
		if len(found) > 0 {
			items = found
			break
		}
	}
	if !sawOK {
		return nil, lastState, fmt.Errorf("观影搜索接口均不可用（%s）", lastState)
	}
	if len(items) > cfg.MaxResults {
		items = items[:cfg.MaxResults]
	}

	var out []Candidate
	var circuitErr error
	for _, it := range items {
		if ctx.Err() != nil {
			break
		}
		title := it.title
		if it.year > 0 && !strings.Contains(title, strconv.Itoa(it.year)) {
			title = fmt.Sprintf("%s (%d)", title, it.year)
		}
		originRef := fmt.Sprintf("gying:%s/%s", it.kind, it.id)

		// Step 1: fetch detail HTML to establish Referer and capture any inline links.
		dHTML, dFinal, _, dState, derr := sess.fetchPage(ctx, it.url, user, pass, true)
		if derr != nil {
			low := strings.ToLower(derr.Error())
			if strings.Contains(low, "429") || strings.Contains(low, "anti_bot") || strings.Contains(low, "rate_limited") {
				circuitErr = derr
				break
			}
			continue
		}
		if dState == "anti_bot" || dState == "rate_limited" {
			circuitErr = fmt.Errorf("%s: 详情页触发反爬保护", dState)
			break
		}

		// Step 2: fetch XHR `/res/downurl/{kind}/{id}?tab=pan` & `?tab=bt` (auto-solves JSON {"refresh":1} PoW).
		// Without `?tab=`, the current site returns a 1-byte "0" response.
		for _, tab := range []string{"pan", "bt"} {
			if ctx.Err() != nil {
				break
			}
			tabURL := fmt.Sprintf("%s/res/downurl/%s/%s?tab=%s", sess.baseURL, url.PathEscape(it.kind), url.PathEscape(it.id), tab)
			apiBody, _, apiStatus, aerr := sess.doRequest(ctx, http.MethodGet, tabURL, false, dFinal, "", false, "")
			if aerr != nil {
				low := strings.ToLower(aerr.Error())
				if strings.Contains(low, "429") || strings.Contains(low, "anti_bot") || strings.Contains(low, "rate_limited") {
					circuitErr = aerr
					break
				}
				continue
			}
			if apiStatus == http.StatusOK {
				if parsed, ok := parseGyingDetailData(apiBody, subID, originRef, title); ok {
					out = append(out, parsed...)
				}
			}
		}
		if circuitErr != nil {
			break
		}

		// Step 3: fallback extract any directly visible links in detail HTML.
		if len(dHTML) > 0 {
			if ddoc, perr := parseHTMLDoc(dHTML); perr == nil {
				out = append(out, extractSiteCandidatesFromText(subID, "gying", originRef, title, innerText(ddoc, true), extractAnchors(ddoc))...)
			}
		}
	}

	if newCookie := exportJarCookies(sess.client, sess.baseURL); newCookie != "" && newCookie != cookie {
		g.persistCookie(newCookie, sess.baseURL)
	}
	if circuitErr != nil {
		return dedupeCandidates(out), "anti_bot", circuitErr
	}
	if ctx.Err() != nil {
		return dedupeCandidates(out), "", ctx.Err()
	}
	return dedupeCandidates(out), "ok", nil
}

func (g *GyingProvider) Search(ctx context.Context, q SearchQuery) ([]Candidate, error) {
	cfg := resolveSiteConfig(g.db, "ext_src_gying", defaultGyingBaseURL, true, 3, 6)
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

	cacheKey := fmt.Sprintf("gying|%s|%s|%s|%d|%s", cfg.BaseURL, kw, q.MediaType, cfg.MaxResults, ShortHash8(cfg.effectiveProxy()+"|"+cookie))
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

	kindFilter := gyingKindArg(q.MediaType)
	bases := gyingCandidateBases(cfg.BaseURL)
	var lastErr error
	for _, base := range bases {
		cands, st, err := g.searchOnMirror(ctx, cfg, base, cookie, user, pass, kw, kindFilter, q.SubscriptionID)
		g.stateMu.Lock()
		g.lastRunAt = g.nowFn()
		g.stateMu.Unlock()
		if err != nil {
			lastErr = err
			low := strings.ToLower(err.Error())
			if st == "anti_bot" || st == "rate_limited" || strings.Contains(low, "anti_bot") || strings.Contains(low, "rate_limited") || strings.Contains(low, "429") {
				g.tripCircuit(base + " " + err.Error())
				return cands, err
			}
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return cands, err
			}
			continue
		}
		g.stateMu.Lock()
		g.tripCount = 0
		g.stateMu.Unlock()
		if len(cands) > 0 {
			g.cache.set(cacheKey, cands)
		}
		return cands, nil
	}
	return nil, lastErr
}
