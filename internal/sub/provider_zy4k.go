package sub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	defaultZy4kBaseURL = "https://www.zy4k.com"
	zy4kPluginID       = "ext_src_zy4k"
	zy4kAjaxPath       = "/zy-admin/admin-ajax.php"
	zy4kMaxBodyBytes   = 4 << 20
	zy4kDefaultCheckin = "08:30"
	zy4kMaxFilePreview = 5
	// Zy4kLockedScheme marks a 臻影4K resource that requires points before revealing its share URL.
	Zy4kLockedScheme = "zy4k-locked://"
)

// Zy4kUnlockResult holds the revealed cloud share link and point balance after unlocking a card.
type Zy4kUnlockResult struct {
	PanID    string `json:"panId"`
	URL      string `json:"url"`
	PassCode string `json:"passCode,omitempty"`
	Points   int    `json:"points,omitempty"`
	Balance  int    `json:"balance,omitempty"`
	Message  string `json:"message"`
}

// FormatZy4kLockedURL encodes a locked 臻影4K resource reference without storing any secret link.
func FormatZy4kLockedURL(panID string, points int) string {
	if points < 0 {
		points = 0
	}
	return fmt.Sprintf("%s%s?points=%d", Zy4kLockedScheme, strings.TrimSpace(panID), points)
}

// ParseZy4kLockedURL parses a zy4k-locked://<panId>?points=<N> URL.
func ParseZy4kLockedURL(rawURL string) (panID string, points int, ok bool) {
	s := strings.TrimSpace(rawURL)
	if !strings.HasPrefix(s, Zy4kLockedScheme) {
		return "", 0, false
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", 0, false
	}
	panID = strings.TrimSpace(u.Host)
	if panID == "" {
		panID = strings.Trim(strings.TrimSpace(u.Path), "/")
	}
	if panID == "" {
		return "", 0, false
	}
	if pv := strings.TrimSpace(u.Query().Get("points")); pv != "" {
		if n, perr := strconv.Atoi(pv); perr == nil && n > 0 {
			points = n
		}
	}
	return panID, points, true
}

// IsLockedPointsURL reports whether rawURL represents an un-unlocked point-gated resource.
func IsLockedPointsURL(rawURL string) bool {
	_, _, ok := ParseZy4kLockedURL(rawURL)
	return ok
}

// CandidateLockedPoints checks whether a candidate requires points to unlock and returns the cost.
func CandidateLockedPoints(c Candidate) (locked bool, points int) {
	if _, pts, ok := ParseZy4kLockedURL(c.URL); ok {
		if pts == 0 && c.RawMeta != nil {
			pts = cfgInt(c.RawMeta["points"], 0)
		}
		return true, pts
	}
	if c.RawMeta != nil && cfgBool(c.RawMeta["locked"], false) {
		return true, cfgInt(c.RawMeta["points"], 0)
	}
	return false, 0
}

var (
	reZy4kThemeJSON   = regexp.MustCompile(`var\s+ZY_THEME\s*=\s*(\{.*?\})\s*;`)
	reZy4kPoints      = regexp.MustCompile(`(\d+)\s*积分`)
	reZy4kDetailPath  = regexp.MustCompile(`^/(movie|tv)/[^/?#]+/?$`)
	reZy4kCheckinTime = regexp.MustCompile(`^([01]?\d|2[0-3]):([0-5]\d)$`)
)

// Zy4kProvider implements the built-in 臻影4K (zy4k) discovery and daily check-in provider.
type Zy4kProvider struct {
	db        *store.DB
	cache     *siteResultCache
	nowFn     func() time.Time
	execSem   chan struct{}
	checkinMu sync.Mutex
	stateMu   sync.Mutex
	lastRunAt time.Time
}

// NewZy4kProvider constructs a Zy4kProvider bound to db.
func NewZy4kProvider(db *store.DB) *Zy4kProvider {
	return &Zy4kProvider{
		db:      db,
		cache:   newSiteResultCache(defaultSiteCacheTTL, 128),
		nowFn:   time.Now,
		execSem: make(chan struct{}, 1),
	}
}

func (z *Zy4kProvider) Name() string { return "zy4k" }

// ResetSession clears cached search results and rate-limit state.
func (z *Zy4kProvider) ResetSession() {
	z.stateMu.Lock()
	z.lastRunAt = time.Time{}
	z.stateMu.Unlock()
	if z.cache != nil {
		z.cache.clear()
	}
}

func (z *Zy4kProvider) now() time.Time {
	if z.nowFn != nil {
		return z.nowFn()
	}
	return time.Now()
}

func (z *Zy4kProvider) resolveConfig() SitePluginConfig {
	return resolveSiteConfig(z.db, zy4kPluginID, defaultZy4kBaseURL, false, 3, 6)
}

func (z *Zy4kProvider) persistCookie(cookie string) {
	if z.db == nil || strings.TrimSpace(cookie) == "" {
		return
	}
	_ = z.db.PatchPluginConfigKeys(zy4kPluginID, map[string]any{"cookie": strings.TrimSpace(cookie)})
}

func (z *Zy4kProvider) persistCheckinPatch(patch map[string]any) {
	if z.db == nil || len(patch) == 0 {
		return
	}
	_ = z.db.PatchPluginConfigKeys(zy4kPluginID, patch)
}

func (z *Zy4kProvider) newClient(cfg SitePluginConfig, baseURL, cookie string) (*http.Client, error) {
	timeout := time.Duration(cfg.TimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	client, err := newSiteHTTPClient(cfg.effectiveProxy(), timeout, true)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(cookie) != "" {
		parseCookieHeaderToJar(client, baseURL, cookie)
	}
	return client, nil
}

func (z *Zy4kProvider) uaFor(cfg SitePluginConfig) string {
	if ua := strings.TrimSpace(cfgString(cfg.Raw["userAgent"])); ua != "" {
		return ua
	}
	return defaultSiteUserAgent
}

func originOfURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return strings.TrimRight(raw, "/")
	}
	return u.Scheme + "://" + u.Host
}

type zy4kAjaxEnvelope struct {
	Success bool            `json:"success"`
	Data    json.RawMessage `json:"data"`
}

func (z *Zy4kProvider) postAjaxRaw(ctx context.Context, client *http.Client, ua, baseURL, referer string, form url.Values) (zy4kAjaxEnvelope, int, error) {
	var env zy4kAjaxEnvelope
	endpoint := strings.TrimRight(baseURL, "/") + zy4kAjaxPath
	if err := validateOutboundTargetURL(endpoint); err != nil {
		return env, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return env, 0, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=UTF-8")
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	req.Header.Set("Accept", "application/json, text/javascript, */*; q=0.01")
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Origin", originOfURL(baseURL))
	if referer == "" {
		referer = strings.TrimRight(baseURL, "/") + "/"
	}
	req.Header.Set("Referer", referer)

	resp, err := client.Do(req)
	if err != nil {
		return env, 0, err
	}
	defer drainAndClose(resp.Body)
	body, rerr := readLimited(resp.Body, zy4kMaxBodyBytes)
	if rerr != nil {
		return env, resp.StatusCode, rerr
	}
	if len(body) == 0 {
		return env, resp.StatusCode, fmt.Errorf("站点返回空响应（HTTP %d）", resp.StatusCode)
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return env, resp.StatusCode, fmt.Errorf("解析臻影4K响应失败（HTTP %d）", resp.StatusCode)
	}
	return env, resp.StatusCode, nil
}

func zy4kExtractErrMeta(data json.RawMessage) (code, msg string) {
	if len(data) == 0 {
		return "", ""
	}
	var obj struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		Msg     string `json:"msg"`
	}
	if json.Unmarshal(data, &obj) == nil {
		msg = strings.TrimSpace(obj.Message)
		if msg == "" {
			msg = strings.TrimSpace(obj.Msg)
		}
		return strings.TrimSpace(obj.Code), msg
	}
	var s string
	if json.Unmarshal(data, &s) == nil {
		return "", strings.TrimSpace(s)
	}
	return "", ""
}

func zy4kIsStaleNonce(env zy4kAjaxEnvelope) bool {
	if env.Success {
		return false
	}
	code, msg := zy4kExtractErrMeta(env.Data)
	if strings.EqualFold(code, "stale_nonce") || strings.EqualFold(code, "invalid_nonce") {
		return true
	}
	low := strings.ToLower(msg)
	return strings.Contains(low, "nonce") && (strings.Contains(low, "过期") || strings.Contains(low, "失效") || strings.Contains(low, "stale") || strings.Contains(low, "invalid"))
}

func zy4kIsNotLoggedIn(env zy4kAjaxEnvelope, status int) bool {
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return true
	}
	if env.Success {
		return false
	}
	code, msg := zy4kExtractErrMeta(env.Data)
	lc := strings.ToLower(code)
	lm := strings.ToLower(msg)
	return lc == "not_logged_in" || lc == "unauthorized" || lc == "login_required" ||
		strings.Contains(lm, "请先登录") || strings.Contains(lm, "未登录") || strings.Contains(lm, "登录已失效")
}

func (z *Zy4kProvider) fetchNonces(ctx context.Context, client *http.Client, ua, baseURL string) (nonce, authNonce string, err error) {
	form := url.Values{}
	form.Set("action", "zy_nonce")
	env, status, aerr := z.postAjaxRaw(ctx, client, ua, baseURL, baseURL+"/", form)
	if aerr == nil && status == http.StatusOK && env.Success {
		var d struct {
			Nonce     string `json:"nonce"`
			AuthNonce string `json:"auth_nonce"`
		}
		if json.Unmarshal(env.Data, &d) == nil {
			nonce = strings.TrimSpace(d.Nonce)
			authNonce = strings.TrimSpace(d.AuthNonce)
			if nonce != "" || authNonce != "" {
				if authNonce == "" {
					authNonce = nonce
				}
				if nonce == "" {
					nonce = authNonce
				}
				return nonce, authNonce, nil
			}
		}
	}
	// Fallback: parse `var ZY_THEME = {...};` from homepage HTML.
	homeURL := strings.TrimRight(baseURL, "/") + "/"
	if verr := validateOutboundTargetURL(homeURL); verr != nil {
		return "", "", verr
	}
	body, _, gerr := siteGET(ctx, client, homeURL, homeURL, zy4kMaxBodyBytes)
	if gerr != nil {
		if aerr != nil {
			return "", "", aerr
		}
		return "", "", gerr
	}
	if m := reZy4kThemeJSON.FindSubmatch(body); len(m) == 2 {
		var theme struct {
			Nonce string `json:"nonce"`
			Auth  struct {
				Nonce string `json:"nonce"`
			} `json:"auth"`
		}
		if json.Unmarshal(m[1], &theme) == nil {
			nonce = strings.TrimSpace(theme.Nonce)
			authNonce = strings.TrimSpace(theme.Auth.Nonce)
			if authNonce == "" {
				authNonce = nonce
			}
			if nonce == "" {
				nonce = authNonce
			}
			if nonce != "" {
				return nonce, authNonce, nil
			}
		}
	}
	return "", "", errors.New("无法获取臻影4K会话令牌（nonce）")
}

func (z *Zy4kProvider) postAjaxWithNonceRetry(
	ctx context.Context,
	client *http.Client,
	ua, baseURL, referer, action string,
	extra url.Values,
	useAuthNonce bool,
	savedCookie string,
) (zy4kAjaxEnvelope, int, string, error) {
	nonce, authNonce, err := z.fetchNonces(ctx, client, ua, baseURL)
	if err != nil {
		return zy4kAjaxEnvelope{}, 0, savedCookie, err
	}
	buildForm := func(n, an string) url.Values {
		f := url.Values{}
		for k, vs := range extra {
			for _, v := range vs {
				f.Add(k, v)
			}
		}
		f.Set("action", action)
		if useAuthNonce {
			f.Set("nonce", an)
		} else {
			f.Set("nonce", n)
		}
		return f
	}
	env, status, aerr := z.postAjaxRaw(ctx, client, ua, baseURL, referer, buildForm(nonce, authNonce))
	if aerr == nil && zy4kIsStaleNonce(env) {
		n2, an2, ferr := z.fetchNonces(ctx, client, ua, baseURL)
		if ferr == nil {
			env, status, aerr = z.postAjaxRaw(ctx, client, ua, baseURL, referer, buildForm(n2, an2))
		}
	}
	if newCk := exportJarCookies(client, baseURL); newCk != "" && newCk != savedCookie {
		savedCookie = newCk
		z.persistCookie(newCk)
	}
	return env, status, savedCookie, aerr
}

func countCookiePairs(cookie string) int {
	n := 0
	for _, part := range strings.Split(cookie, ";") {
		if strings.Contains(strings.TrimSpace(part), "=") {
			n++
		}
	}
	return n
}

// Login authenticates against 臻影4K using username/password and persists refreshed cookies.
func (z *Zy4kProvider) Login(ctx context.Context) (int, error) {
	cfg := z.resolveConfig()
	user := strings.TrimSpace(cfgString(cfg.Raw["username"]))
	pass := strings.TrimSpace(cfgString(cfg.Raw["password"]))
	if user == "" || pass == "" {
		return 0, errors.New("请先填写臻影4K账号用户名和密码，或直接粘贴浏览器 Cookie")
	}
	savedCookie := strings.TrimSpace(cfgString(cfg.Raw["cookie"]))
	client, err := z.newClient(cfg, cfg.BaseURL, savedCookie)
	if err != nil {
		return 0, err
	}
	ua := z.uaFor(cfg)
	form := url.Values{}
	form.Set("user_login", user)
	form.Set("user_password", pass)
	form.Set("remember", "1")
	env, status, nextCookie, err := z.postAjaxWithNonceRetry(ctx, client, ua, cfg.BaseURL, cfg.BaseURL+"/", "zy_auth_login", form, true, savedCookie)
	if err != nil {
		return 0, err
	}
	if !env.Success {
		code, msg := zy4kExtractErrMeta(env.Data)
		comb := strings.ToLower(code + " " + msg)
		if strings.Contains(comb, "captcha") || strings.Contains(comb, "slider") || strings.Contains(comb, "滑块") ||
			strings.Contains(comb, "totp") || strings.Contains(comb, "2fa") || strings.Contains(comb, "动态口令") || strings.Contains(comb, "二次验证") || strings.Contains(comb, "验证码") {
			return 0, errors.New("臻影4K触发人机验证或二次验证，请在浏览器登录后复制 Cookie 粘贴至插件配置中")
		}
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d", status)
		}
		return 0, fmt.Errorf("臻影4K登录失败：%s", msg)
	}
	if strings.TrimSpace(nextCookie) == "" {
		nextCookie = exportJarCookies(client, cfg.BaseURL)
		if nextCookie != "" {
			z.persistCookie(nextCookie)
		}
	}
	cnt := countCookiePairs(nextCookie)
	if cnt == 0 {
		return 0, errors.New("臻影4K登录响应未返回有效 Cookie，请改用浏览器复制 Cookie")
	}
	z.ResetSession()
	return cnt, nil
}

func (z *Zy4kProvider) recordCheckinFail(now time.Time, msg string) {
	z.persistCheckinPatch(map[string]any{
		"lastCheckinAt":  now.Format(time.RFC3339),
		"lastCheckinOk":  false,
		"lastCheckinMsg": msg,
	})
}

func zy4kIsAlreadyCheckedIn(env zy4kAjaxEnvelope) (bool, string) {
	if env.Success {
		return false, ""
	}
	code, msg := zy4kExtractErrMeta(env.Data)
	lc := strings.ToLower(code)
	lm := strings.ToLower(msg)
	if strings.Contains(lc, "already") ||
		strings.Contains(lm, "已签到") ||
		strings.Contains(lm, "今日已") ||
		strings.Contains(lm, "明天") ||
		strings.Contains(lm, "already") {
		if msg == "" {
			msg = "今日已签到"
		}
		return true, msg
	}
	return false, msg
}

// Checkin performs an idempotent daily check-in against 臻影4K.
func (z *Zy4kProvider) Checkin(ctx context.Context) (CheckinResult, error) {
	z.checkinMu.Lock()
	defer z.checkinMu.Unlock()

	start := time.Now()
	now := z.now()
	res := CheckinResult{
		ProviderID: z.Name(),
		PluginID:   zy4kPluginID,
		SiteName:   "臻影4K",
		CheckedAt:  now.Format(time.RFC3339),
	}
	cfg := z.resolveConfig()
	if !cfg.Enabled {
		res.Message = "臻影4K插件已停用"
		res.DurationMs = time.Since(start).Milliseconds()
		return res, errors.New(res.Message)
	}
	cookie := strings.TrimSpace(cfgString(cfg.Raw["cookie"]))
	user := strings.TrimSpace(cfgString(cfg.Raw["username"]))
	pass := strings.TrimSpace(cfgString(cfg.Raw["password"]))
	if cookie == "" && user != "" && pass != "" {
		if _, lerr := z.Login(ctx); lerr != nil {
			res.Message = lerr.Error()
			res.DurationMs = time.Since(start).Milliseconds()
			z.recordCheckinFail(now, res.Message)
			return res, lerr
		}
		cfg = z.resolveConfig()
		cookie = strings.TrimSpace(cfgString(cfg.Raw["cookie"]))
	}
	if cookie == "" {
		res.Message = "尚未配置登录凭证，请先填写账密登录或粘贴浏览器 Cookie"
		res.DurationMs = time.Since(start).Milliseconds()
		z.recordCheckinFail(now, res.Message)
		return res, errors.New(res.Message)
	}

	ua := z.uaFor(cfg)
	doCheckin := func(ck string) (zy4kAjaxEnvelope, int, error) {
		client, err := z.newClient(cfg, cfg.BaseURL, ck)
		if err != nil {
			return zy4kAjaxEnvelope{}, 0, err
		}
		env, status, _, aerr := z.postAjaxWithNonceRetry(ctx, client, ua, cfg.BaseURL, cfg.BaseURL+"/", "checkin", nil, false, ck)
		return env, status, aerr
	}

	env, status, err := doCheckin(cookie)
	if err != nil {
		res.Message = fmt.Sprintf("签到请求失败：%s", err.Error())
		res.DurationMs = time.Since(start).Milliseconds()
		z.recordCheckinFail(now, res.Message)
		return res, err
	}
	if zy4kIsNotLoggedIn(env, status) && user != "" && pass != "" {
		if _, lerr := z.Login(ctx); lerr == nil {
			cfg = z.resolveConfig()
			cookie = strings.TrimSpace(cfgString(cfg.Raw["cookie"]))
			env, status, err = doCheckin(cookie)
			if err != nil {
				res.Message = fmt.Sprintf("重登后签到请求失败：%s", err.Error())
				res.DurationMs = time.Since(start).Milliseconds()
				z.recordCheckinFail(now, res.Message)
				return res, err
			}
		}
	}

	today := now.Format("2006-01-02")
	if env.Success {
		var d struct {
			Points      int    `json:"points"`
			Streak      int    `json:"streak"`
			TotalPoints int    `json:"total_points"`
			Message     string `json:"message"`
		}
		_ = json.Unmarshal(env.Data, &d)
		msg := strings.TrimSpace(d.Message)
		if msg == "" {
			msg = fmt.Sprintf("签到成功，获得 %d 积分（连续 %d 天，余额 %d）", d.Points, d.Streak, d.TotalPoints)
		}
		res.OK = true
		res.Already = false
		res.Points = d.Points
		res.Streak = d.Streak
		res.TotalPoints = d.TotalPoints
		res.Message = msg
		res.DurationMs = time.Since(start).Milliseconds()
		z.persistCheckinPatch(map[string]any{
			"lastCheckinDate":    today,
			"lastCheckinAt":      now.Format(time.RFC3339),
			"lastCheckinOk":      true,
			"lastCheckinPoints":  d.Points,
			"lastCheckinStreak":  d.Streak,
			"lastCheckinBalance": d.TotalPoints,
			"lastCheckinMsg":     msg,
		})
		return res, nil
	}

	if already, msg := zy4kIsAlreadyCheckedIn(env); already {
		res.OK = true
		res.Already = true
		res.Message = msg
		res.DurationMs = time.Since(start).Milliseconds()
		z.persistCheckinPatch(map[string]any{
			"lastCheckinDate": today,
			"lastCheckinAt":   now.Format(time.RFC3339),
			"lastCheckinOk":   true,
			"lastCheckinMsg":  msg,
		})
		return res, nil
	}

	_, errMsg := zy4kExtractErrMeta(env.Data)
	if errMsg == "" {
		errMsg = fmt.Sprintf("签到失败（HTTP %d）", status)
	}
	res.Message = errMsg
	res.DurationMs = time.Since(start).Milliseconds()
	z.recordCheckinFail(now, errMsg)
	return res, errors.New(errMsg)
}

func parseZy4kCheckinTime(raw string) (hour, min int) {
	m := reZy4kCheckinTime.FindStringSubmatch(strings.TrimSpace(raw))
	if len(m) != 3 {
		return 8, 30
	}
	h, _ := strconv.Atoi(m[1])
	mi, _ := strconv.Atoi(m[2])
	return h, mi
}

// AutoCheckinDue reports whether automatic daily check-in should run at now.
func (z *Zy4kProvider) AutoCheckinDue(now time.Time) bool {
	cfg := z.resolveConfig()
	if !cfg.Enabled || !cfgBool(cfg.Raw["autoCheckin"], true) {
		return false
	}
	cookie := strings.TrimSpace(cfgString(cfg.Raw["cookie"]))
	user := strings.TrimSpace(cfgString(cfg.Raw["username"]))
	pass := strings.TrimSpace(cfgString(cfg.Raw["password"]))
	if cookie == "" && (user == "" || pass == "") {
		return false
	}
	lastDate := strings.TrimSpace(cfgString(cfg.Raw["lastCheckinDate"]))
	if lastDate == now.Format("2006-01-02") {
		return false
	}
	hh, mm := parseZy4kCheckinTime(cfgString(cfg.Raw["checkinTime"]))
	if hh == 0 && mm == 0 && strings.TrimSpace(cfgString(cfg.Raw["checkinTime"])) == "" {
		hh, mm = 8, 30
	}
	return now.Hour() > hh || (now.Hour() == hh && now.Minute() >= mm)
}

// Health summarizes current availability and check-in status.
func (z *Zy4kProvider) Health(_ context.Context) ProviderHealth {
	cfg := z.resolveConfig()
	if !cfg.Enabled {
		return ProviderHealth{Name: z.Name(), Healthy: false, Detail: "已在插件中停用"}
	}
	cookie := strings.TrimSpace(cfgString(cfg.Raw["cookie"]))
	user := strings.TrimSpace(cfgString(cfg.Raw["username"]))
	pass := strings.TrimSpace(cfgString(cfg.Raw["password"]))
	todaySuffix := ""
	if strings.TrimSpace(cfgString(cfg.Raw["lastCheckinDate"])) == z.now().Format("2006-01-02") {
		todaySuffix = " · 今日已签到"
	}
	if cookie != "" {
		return ProviderHealth{Name: z.Name(), Healthy: true, Detail: "就绪（Cookie 已配置）" + todaySuffix}
	}
	if user != "" && pass != "" {
		return ProviderHealth{Name: z.Name(), Healthy: true, Detail: "就绪（账号自动登录）" + todaySuffix}
	}
	return ProviderHealth{Name: z.Name(), Healthy: true, Detail: "就绪（访客模式，登录后可自动签到与解锁）"}
}

func mapZy4kPanType(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "guangya", "guangyapan":
		return "share_guangya"
	case "123", "123pan", "pan123":
		return "share_123"
	case "magnet":
		return "magnet"
	default:
		return ""
	}
}

func extractZy4kDetailLinks(baseURL string, doc *html.Node, mediaType string, maxItems int) []string {
	if doc == nil || maxItems <= 0 {
		return nil
	}
	baseParsed, err := url.Parse(baseURL)
	if err != nil {
		return nil
	}
	wantPrefix := ""
	switch strings.ToLower(strings.TrimSpace(mediaType)) {
	case "movie":
		wantPrefix = "/movie/"
	case "tv", "anime", "variety":
		wantPrefix = "/tv/"
	}
	seen := make(map[string]bool)
	var preferred, others []string
	for _, a := range findNodes(doc, func(n *html.Node) bool { return n.Type == html.ElementNode && n.Data == "a" }) {
		href := strings.TrimSpace(attrVal(a, "href"))
		if href == "" {
			continue
		}
		abs := resolveAbsURL(baseURL, href)
		u, perr := url.Parse(abs)
		if perr != nil || !strings.EqualFold(u.Host, baseParsed.Host) {
			continue
		}
		if !reZy4kDetailPath.MatchString(u.Path) {
			continue
		}
		u.Fragment = ""
		u.RawQuery = ""
		clean := u.String()
		if seen[clean] {
			continue
		}
		seen[clean] = true
		if wantPrefix != "" && strings.HasPrefix(u.Path, wantPrefix) {
			preferred = append(preferred, clean)
		} else {
			others = append(others, clean)
		}
	}
	merged := append(preferred, others...)
	if len(merged) > maxItems {
		merged = merged[:maxItems]
	}
	return merged
}

func extractZy4kPageTitle(doc *html.Node) string {
	if doc == nil {
		return ""
	}
	if h1 := findFirstNode(doc, func(n *html.Node) bool { return n.Type == html.ElementNode && n.Data == "h1" }); h1 != nil {
		if t := strings.TrimSpace(innerText(h1, false)); t != "" {
			return t
		}
	}
	if titleNode := findFirstNode(doc, func(n *html.Node) bool { return n.Type == html.ElementNode && n.Data == "title" }); titleNode != nil {
		t := strings.TrimSpace(innerText(titleNode, false))
		for _, sep := range []string{" - ", " – ", " | ", "｜"} {
			if idx := strings.Index(t, sep); idx > 0 {
				return strings.TrimSpace(t[:idx])
			}
		}
		return t
	}
	return ""
}

func extractZy4kCardSharer(card *html.Node) (sharer, sharedAt string) {
	if card == nil {
		return "", ""
	}
	if userNode := findFirstNode(card, func(n *html.Node) bool {
		return n.Type == html.ElementNode && hasClass(n, "zy-pan-user")
	}); userNode != nil {
		sharer = cleanSharerName(innerText(userNode, false))
		if sharer == "" {
			sharer = cleanSharerName(attrVal(userNode, "title"))
		}
	}
	if sharer == "" {
		if ownerNode := findFirstNode(card, func(n *html.Node) bool {
			return n.Type == html.ElementNode && hasClass(n, "zy-pan-owner")
		}); ownerNode != nil {
			href := strings.TrimSpace(attrVal(ownerNode, "href"))
			if u, err := url.Parse(href); err == nil {
				if idx := strings.Index(u.Path, "/sharer/"); idx >= 0 {
					seg := strings.Trim(u.Path[idx+len("/sharer/"):], "/")
					if slash := strings.IndexByte(seg, '/'); slash >= 0 {
						seg = seg[:slash]
					}
					if dec, derr := url.PathUnescape(seg); derr == nil {
						seg = dec
					}
					sharer = cleanSharerName(seg)
				}
			}
		}
	}
	if dateNode := findFirstNode(card, func(n *html.Node) bool {
		return n.Type == html.ElementNode && hasClass(n, "zy-pan-date")
	}); dateNode != nil {
		d := strings.TrimSpace(innerText(dateNode, false))
		d = strings.TrimSpace(strings.TrimPrefix(d, "发布于"))
		sharedAt = d
	}
	return sharer, sharedAt
}

func parseZy4kPoints(card *html.Node) int {
	if card == nil {
		return 0
	}
	if ptsNode := findFirstNode(card, func(n *html.Node) bool { return n.Type == html.ElementNode && hasClass(n, "zy-pan-points") }); ptsNode != nil {
		if m := reZy4kPoints.FindStringSubmatch(innerText(ptsNode, false)); len(m) == 2 {
			n, _ := strconv.Atoi(m[1])
			return n
		}
	}
	if m := reZy4kPoints.FindStringSubmatch(innerText(card, false)); len(m) == 2 {
		n, _ := strconv.Atoi(m[1])
		return n
	}
	return 0
}

func composeZy4kTitle(pageTitle, panTitle, panSubtitle string) string {
	var parts []string
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" {
			return
		}
		for _, existing := range parts {
			if strings.Contains(existing, s) {
				return
			}
		}
		parts = append(parts, s)
	}
	add(pageTitle)
	add(panTitle)
	add(panSubtitle)
	return strings.Join(parts, " ")
}

func (z *Zy4kProvider) fetchPanFilesMeta(ctx context.Context, client *http.Client, ua, baseURL, referer, panID, savedCookie string) (totalBytes int64, eps []int, hasZh bool, nextCookie string) {
	nextCookie = savedCookie
	form := url.Values{}
	form.Set("post_id", panID)
	env, status, ck, err := z.postAjaxWithNonceRetry(ctx, client, ua, baseURL, referer, "pan_files", form, false, savedCookie)
	nextCookie = ck
	if err != nil || status != http.StatusOK || !env.Success {
		return 0, nil, false, nextCookie
	}
	var payload struct {
		Files []struct {
			Name     string `json:"name"`
			Size     int64  `json:"size"`
			SizeText string `json:"size_text"`
			IsDir    bool   `json:"is_dir"`
		} `json:"files"`
	}
	if json.Unmarshal(env.Data, &payload) != nil {
		return 0, nil, false, nextCookie
	}
	epSeen := make(map[int]bool)
	for _, f := range payload.Files {
		if f.IsDir {
			continue
		}
		if f.Size > 0 {
			totalBytes += f.Size
		} else if f.SizeText != "" {
			totalBytes += parseHumanBytes(f.SizeText)
		}
		if !hasZh && DetectChineseSub(f.Name) {
			hasZh = true
		}
		for _, e := range ExtractFileEpisodes(f.Name) {
			epSeen[e] = true
		}
	}
	for e := range epSeen {
		eps = append(eps, e)
	}
	if len(eps) > 1 {
		for i := 1; i < len(eps); i++ {
			for j := i; j > 0 && eps[j-1] > eps[j]; j-- {
				eps[j-1], eps[j] = eps[j], eps[j-1]
			}
		}
	}
	return totalBytes, eps, hasZh, nextCookie
}

// CanAutoUnlock reports whether automatic point unlocking is permitted for a given point cost.
func (z *Zy4kProvider) CanAutoUnlock(points int) bool {
	cfg := z.resolveConfig()
	if !cfg.Enabled || !cfgBool(cfg.Raw["autoUnlock"], false) {
		return false
	}
	maxPts := cfgInt(cfg.Raw["maxUnlockPoints"], 5)
	if maxPts < 0 {
		maxPts = 0
	}
	if points > maxPts {
		return false
	}
	cookie := strings.TrimSpace(cfgString(cfg.Raw["cookie"]))
	user := strings.TrimSpace(cfgString(cfg.Raw["username"]))
	pass := strings.TrimSpace(cfgString(cfg.Raw["password"]))
	return cookie != "" || (user != "" && pass != "")
}

// UnlockPan explicitly spends points to unlock one 臻影4K resource card and clears search cache.
func (z *Zy4kProvider) UnlockPan(ctx context.Context, panID string) (Zy4kUnlockResult, error) {
	id := strings.TrimSpace(panID)
	if id == "" {
		return Zy4kUnlockResult{}, errors.New("缺少臻影4K资源 ID（panId）")
	}
	cfg := z.resolveConfig()
	if !cfg.Enabled {
		return Zy4kUnlockResult{}, errors.New("臻影4K插件已停用")
	}
	cookie := strings.TrimSpace(cfgString(cfg.Raw["cookie"]))
	user := strings.TrimSpace(cfgString(cfg.Raw["username"]))
	pass := strings.TrimSpace(cfgString(cfg.Raw["password"]))
	if cookie == "" && user != "" && pass != "" {
		if _, lerr := z.Login(ctx); lerr != nil {
			return Zy4kUnlockResult{}, lerr
		}
		cfg = z.resolveConfig()
		cookie = strings.TrimSpace(cfgString(cfg.Raw["cookie"]))
	}
	if cookie == "" {
		return Zy4kUnlockResult{}, errors.New("请先登录臻影4K或粘贴浏览器 Cookie 后再解锁")
	}
	ua := z.uaFor(cfg)
	doUnlock := func(ck string) (zy4kAjaxEnvelope, int, error) {
		client, err := z.newClient(cfg, cfg.BaseURL, ck)
		if err != nil {
			return zy4kAjaxEnvelope{}, 0, err
		}
		form := url.Values{}
		form.Set("post_id", id)
		env, status, _, aerr := z.postAjaxWithNonceRetry(ctx, client, ua, cfg.BaseURL, cfg.BaseURL+"/", "pan_unlock", form, false, ck)
		return env, status, aerr
	}
	env, status, err := doUnlock(cookie)
	if err != nil {
		return Zy4kUnlockResult{}, err
	}
	if zy4kIsNotLoggedIn(env, status) && user != "" && pass != "" {
		if _, lerr := z.Login(ctx); lerr == nil {
			cfg = z.resolveConfig()
			cookie = strings.TrimSpace(cfgString(cfg.Raw["cookie"]))
			env, status, err = doUnlock(cookie)
			if err != nil {
				return Zy4kUnlockResult{}, err
			}
		}
	}
	if !env.Success {
		_, msg := zy4kExtractErrMeta(env.Data)
		if msg == "" {
			msg = fmt.Sprintf("解锁失败（HTTP %d）", status)
		}
		return Zy4kUnlockResult{}, errors.New(msg)
	}
	var ud struct {
		URL     string `json:"url"`
		Code    string `json:"code"`
		Points  int    `json:"points"`
		Balance int    `json:"balance"`
	}
	if err := json.Unmarshal(env.Data, &ud); err != nil || strings.TrimSpace(ud.URL) == "" {
		return Zy4kUnlockResult{}, errors.New("臻影4K解锁响应未包含有效网盘链接")
	}
	if ud.Balance > 0 {
		z.persistCheckinPatch(map[string]any{"lastCheckinBalance": ud.Balance})
	}
	z.ResetSession()
	msg := "解锁成功"
	if ud.Points > 0 && ud.Balance > 0 {
		msg = fmt.Sprintf("解锁成功，消耗 %d 积分，当前余额 %d 积分", ud.Points, ud.Balance)
	} else if ud.Points > 0 {
		msg = fmt.Sprintf("解锁成功，消耗 %d 积分", ud.Points)
	}
	return Zy4kUnlockResult{
		PanID:    id,
		URL:      strings.TrimSpace(ud.URL),
		PassCode: strings.TrimSpace(ud.Code),
		Points:   ud.Points,
		Balance:  ud.Balance,
		Message:  msg,
	}, nil
}

// Search queries 臻影4K and returns both free and locked point-gated candidates without spending points.
func (z *Zy4kProvider) Search(ctx context.Context, q SearchQuery) ([]Candidate, error) {
	cfg := z.resolveConfig()
	if !cfg.Enabled && !q.DirectTest {
		return nil, nil
	}
	kw := strings.TrimSpace(q.Keyword)
	if kw == "" {
		return nil, nil
	}
	cookie := strings.TrimSpace(cfgString(cfg.Raw["cookie"]))

	cacheKey := fmt.Sprintf("zy4k|%s|%s|%s|%d|%s", cfg.BaseURL, kw, q.MediaType, cfg.MaxResults, ShortHash8(cfg.effectiveProxy()+"|"+cookie))
	if !q.DirectTest {
		if cached, ok := z.cache.get(cacheKey); ok {
			for i := range cached {
				cached[i].SubscriptionID = q.SubscriptionID
			}
			return cached, nil
		}
	}

	select {
	case z.execSem <- struct{}{}:
		defer func() { <-z.execSem }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	z.stateMu.Lock()
	now := z.now()
	lastRun := z.lastRunAt
	z.stateMu.Unlock()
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
	defer func() {
		z.stateMu.Lock()
		z.lastRunAt = z.now()
		z.stateMu.Unlock()
	}()

	client, err := z.newClient(cfg, cfg.BaseURL, cookie)
	if err != nil {
		return nil, err
	}
	ua := z.uaFor(cfg)
	searchURL := strings.TrimRight(cfg.BaseURL, "/") + "/?s=" + url.QueryEscape(kw)
	if err := validateOutboundTargetURL(searchURL); err != nil {
		return nil, err
	}
	searchBody, status, err := siteGET(ctx, client, searchURL, cfg.BaseURL+"/", zy4kMaxBodyBytes)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("臻影4K搜索页返回 HTTP %d", status)
	}
	searchDoc, err := parseHTMLDoc(searchBody)
	if err != nil {
		return nil, err
	}
	detailLinks := extractZy4kDetailLinks(cfg.BaseURL, searchDoc, q.MediaType, cfg.MaxResults)
	if len(detailLinks) == 0 {
		return nil, nil
	}

	var out []Candidate
	previewsUsed := 0
	savedCookie := cookie

	for _, detailURL := range detailLinks {
		if ctx.Err() != nil {
			break
		}
		if err := validateOutboundTargetURL(detailURL); err != nil {
			continue
		}
		dBody, dStatus, derr := siteGET(ctx, client, detailURL, searchURL, zy4kMaxBodyBytes)
		if derr != nil || dStatus != http.StatusOK {
			continue
		}
		dDoc, perr := parseHTMLDoc(dBody)
		if perr != nil {
			continue
		}
		pageTitle := extractZy4kPageTitle(dDoc)
		cards := findNodes(dDoc, func(n *html.Node) bool {
			return n.Type == html.ElementNode && n.Data == "article" && hasClass(n, "zy-pan-card")
		})
		detailFound := 0
		for _, card := range cards {
			if ctx.Err() != nil {
				break
			}
			rawType := attrVal(card, "data-pan-type")
			kind := mapZy4kPanType(rawType)
			if kind == "" {
				continue
			}
			panID := strings.TrimSpace(attrVal(card, "data-pan-id"))
			panTitle := strings.TrimSpace(attrVal(card, "data-pan-title"))
			panSub := strings.TrimSpace(attrVal(card, "data-pan-subtitle"))
			panURL := strings.TrimSpace(attrVal(card, "data-pan-url"))
			panCode := strings.TrimSpace(attrVal(card, "data-pan-code"))
			points := parseZy4kPoints(card)
			sharer, sharedAt := extractZy4kCardSharer(card)
			title := composeZy4kTitle(pageTitle, panTitle, panSub)

			var cand Candidate
			if panURL == "" {
				if panID == "" {
					continue
				}
				// Expose locked point-gated resource for display & deferred unlocking; never spend points during search.
				sh, hasSH := ExtractSeasonHintExplicit(title)
				cand = Candidate{
					SubscriptionID: q.SubscriptionID,
					Fingerprint:    "zy4k:locked:" + panID,
					Origin:         "zy4k",
					OriginRef:      "zy4k:" + panID,
					Kind:           kind,
					Title:          strings.TrimSpace(title),
					URL:            FormatZy4kLockedURL(panID, points),
					Episodes:       ExtractEpisodes(title),
					SeasonHint:     sh,
					HasSeasonHint:  hasSH,
					HasChineseSub:  DetectChineseSub(title),
					QualityRank:    DetectQualityRank(title),
					Seeds:          -1,
					ActivityLabel:  ActivityLabel(-1),
					RawMeta: map[string]any{
						"panId":     panID,
						"points":    points,
						"locked":    true,
						"detailUrl": detailURL,
					},
				}
			} else {
				originRef := "zy4k:" + panID
				if panID == "" {
					originRef = "zy4k:" + detailURL
				}
				built, ok := makeSiteCandidate(q.SubscriptionID, "zy4k", originRef, title, panURL, panCode, -1, 0)
				if !ok {
					continue
				}
				cand = built
				if cand.RawMeta == nil {
					cand.RawMeta = make(map[string]any)
				}
				if panID != "" {
					cand.RawMeta["panId"] = panID
				}
				cand.RawMeta["points"] = points
				cand.RawMeta["locked"] = false
				cand.RawMeta["detailUrl"] = detailURL
			}
			if sharer != "" {
				setCandidateSharer(&cand, sharer)
			}
			if sharedAt != "" {
				if cand.RawMeta == nil {
					cand.RawMeta = make(map[string]any)
				}
				cand.RawMeta["sharedAt"] = sharedAt
			}

			// Light free metadata enrichment via pan_files (costs 0 points).
			if panID != "" && previewsUsed < zy4kMaxFilePreview && (cand.SizeBytes == 0 || len(cand.Episodes) == 0) {
				previewsUsed++
				sz, eps, hasZh, ck := z.fetchPanFilesMeta(ctx, client, ua, cfg.BaseURL, detailURL, panID, savedCookie)
				savedCookie = ck
				if sz > 0 && cand.SizeBytes == 0 {
					cand.SizeBytes = sz
				}
				if len(eps) > 0 && len(cand.Episodes) == 0 {
					cand.Episodes = eps
				}
				if hasZh {
					cand.HasChineseSub = true
				}
			}
			out = append(out, cand)
			detailFound++
		}
		if detailFound == 0 {
			fallback := extractSiteCandidatesFromText(q.SubscriptionID, "zy4k", "zy4k:"+detailURL, pageTitle, innerText(dDoc, true), extractAnchors(dDoc))
			out = append(out, fallback...)
		}
	}

	result := dedupeCandidates(out)
	if len(result) > 0 {
		z.cache.set(cacheKey, result)
	}
	return result, nil
}
