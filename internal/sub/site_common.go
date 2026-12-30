package sub

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/html"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

const (
	defaultSiteUserAgent   = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	defaultSiteMaxBodySize = 2 << 20 // 2 MiB safety cap
	defaultSiteCacheTTL    = 5 * time.Minute
)

// SitePluginConfig holds resolved runtime settings for any built-in ext_src_* plugin.
type SitePluginConfig struct {
	Enabled      bool
	BaseURL      string
	UseProxy     bool
	ProxyURL     string
	GlobalProxy  string
	MinIntervalS int
	MaxResults   int
	TimeoutSec   int
	Raw          map[string]any
}

func resolveSiteConfig(db *store.DB, pluginID, defaultBase string, defaultUseProxy bool, defaultInterval, defaultMax int) SitePluginConfig {
	out := SitePluginConfig{
		Enabled:      true,
		BaseURL:      strings.TrimRight(defaultBase, "/"),
		UseProxy:     defaultUseProxy,
		MinIntervalS: defaultInterval,
		MaxResults:   defaultMax,
		TimeoutSec:   12,
		Raw:          map[string]any{},
	}
	if db == nil {
		return out
	}
	if sys, err := db.GetSystemSettings(); err == nil {
		out.GlobalProxy = strings.TrimSpace(sys.ProxyURL)
	}
	plugs, err := db.ListPlugins()
	if err != nil {
		return out
	}
	for _, p := range plugs {
		if p.ID != pluginID {
			continue
		}
		out.Enabled = p.Enabled
		if p.Config != nil {
			out.Raw = p.Config
			if s := strings.TrimSpace(cfgString(p.Config["baseUrl"])); s != "" {
				out.BaseURL = strings.TrimRight(normalizeHTTPBase(s), "/")
			}
			out.UseProxy = cfgBool(p.Config["useProxy"], defaultUseProxy)
			out.ProxyURL = strings.TrimSpace(cfgString(p.Config["proxyUrl"]))
			if n := cfgInt(p.Config["minIntervalSec"], defaultInterval); n >= 0 && n <= 60 {
				out.MinIntervalS = n
			}
			if n := cfgInt(p.Config["maxResults"], defaultMax); n > 0 && n <= 50 {
				out.MaxResults = n
			}
			if n := cfgInt(p.Config["requestTimeoutSec"], 12); n >= 2 && n <= 60 {
				out.TimeoutSec = n
			}
		}
		break
	}
	return out
}

func normalizeHTTPBase(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if !strings.HasPrefix(s, "http://") && !strings.HasPrefix(s, "https://") {
		s = "https://" + s
	}
	return strings.TrimRight(s, "/")
}

func cfgString(v any) string {
	switch tv := v.(type) {
	case string:
		return tv
	case int:
		return strconv.Itoa(tv)
	case int64:
		return strconv.FormatInt(tv, 10)
	case float64:
		if tv == float64(int64(tv)) {
			return strconv.FormatInt(int64(tv), 10)
		}
		return strconv.FormatFloat(tv, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(tv)
	default:
		return ""
	}
}

func cfgBool(v any, def bool) bool {
	switch tv := v.(type) {
	case bool:
		return tv
	case string:
		low := strings.ToLower(strings.TrimSpace(tv))
		if low == "true" || low == "1" || low == "yes" {
			return true
		}
		if low == "false" || low == "0" || low == "no" {
			return false
		}
	}
	return def
}

func cfgInt(v any, def int) int {
	switch tv := v.(type) {
	case int:
		return tv
	case int64:
		return int(tv)
	case float64:
		return int(tv)
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(tv)); err == nil {
			return n
		}
	}
	return def
}

// effectiveProxy returns the active proxy URL (plugin-specific overrides global when enabled).
func (c SitePluginConfig) effectiveProxy() string {
	if c.ProxyURL != "" {
		return c.ProxyURL
	}
	if c.UseProxy {
		return c.GlobalProxy
	}
	return ""
}

const maxSiteTransports = 8

var (
	siteTransportMu    sync.Mutex
	siteTransportCache = make(map[string]*http.Transport)
	siteTransportOrder []string
)

func drainAndClose(body io.ReadCloser) {
	if body == nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(body, 64<<10))
	_ = body.Close()
}

func getSharedSiteTransport(proxyURL string) (*http.Transport, error) {
	key := strings.TrimSpace(proxyURL)
	if key != "" {
		norm, err := store.ValidateProxyURL(key)
		if err != nil {
			return nil, fmt.Errorf("代理地址无效: %w", err)
		}
		key = norm
	}
	siteTransportMu.Lock()
	defer siteTransportMu.Unlock()
	if tr, ok := siteTransportCache[key]; ok {
		return tr, nil
	}
	directDialer := &net.Dialer{
		Timeout:   8 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	tr := &http.Transport{
		DialContext:         directDialer.DialContext,
		ForceAttemptHTTP2:   true,
		MaxIdleConns:        128,
		MaxIdleConnsPerHost: 16,
		IdleConnTimeout:     60 * time.Second,
		TLSHandshakeTimeout: 8 * time.Second,
	}
	if key != "" {
		if err := store.ApplyProxyToTransport(tr, key); err != nil {
			return nil, fmt.Errorf("代理初始化失败: %w", err)
		}
	}
	if len(siteTransportCache) >= maxSiteTransports && len(siteTransportOrder) > 0 {
		oldest := siteTransportOrder[0]
		siteTransportOrder = siteTransportOrder[1:]
		if oldTr, ok := siteTransportCache[oldest]; ok {
			oldTr.CloseIdleConnections()
			delete(siteTransportCache, oldest)
		}
	}
	siteTransportCache[key] = tr
	siteTransportOrder = append(siteTransportOrder, key)
	return tr, nil
}

func newSiteHTTPClient(proxyURL string, timeout time.Duration, withJar bool) (*http.Client, error) {
	if timeout <= 0 {
		timeout = 12 * time.Second
	}
	tr, err := getSharedSiteTransport(proxyURL)
	if err != nil {
		return nil, err
	}
	client := &http.Client{
		Transport: tr,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 6 {
				return fmt.Errorf("重定向次数过多")
			}
			return nil
		},
	}
	if withJar {
		jar, _ := cookiejar.New(nil)
		client.Jar = jar
	}
	return client, nil
}

func setSiteHeaders(req *http.Request, referer string) {
	req.Header.Set("User-Agent", defaultSiteUserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
}

func readLimited(r io.Reader, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = defaultSiteMaxBodySize
	}
	return io.ReadAll(io.LimitReader(r, maxBytes))
}

func siteGET(ctx context.Context, client *http.Client, targetURL, referer string, maxBytes int64) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, 0, err
	}
	setSiteHeaders(req, referer)
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer drainAndClose(resp.Body)
	body, err := readLimited(resp.Body, maxBytes)
	return body, resp.StatusCode, err
}

func sitePOSTJSON(ctx context.Context, client *http.Client, targetURL, referer string, payload []byte, maxBytes int64) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(payload))
	if err != nil {
		return nil, 0, err
	}
	setSiteHeaders(req, referer)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/plain, */*")
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer drainAndClose(resp.Body)
	body, err := readLimited(resp.Body, maxBytes)
	return body, resp.StatusCode, err
}

/* ---------------- Lightweight golang.org/x/net/html helpers ---------------- */

func parseHTMLDoc(body []byte) (*html.Node, error) {
	return html.Parse(bytes.NewReader(body))
}

func attrVal(n *html.Node, key string) string {
	if n == nil {
		return ""
	}
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return a.Val
		}
	}
	return ""
}

func hasClass(n *html.Node, cls string) bool {
	if n == nil || n.Type != html.ElementNode {
		return false
	}
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, "class") {
			for _, tok := range strings.Fields(a.Val) {
				if tok == cls {
					return true
				}
			}
		}
	}
	return false
}

func findNodes(root *html.Node, pred func(*html.Node) bool) []*html.Node {
	var out []*html.Node
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n == nil {
			return
		}
		if pred(n) {
			out = append(out, n)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	return out
}

func findFirstNode(root *html.Node, pred func(*html.Node) bool) *html.Node {
	if root == nil {
		return nil
	}
	if pred(root) {
		return root
	}
	for c := root.FirstChild; c != nil; c = c.NextSibling {
		if found := findFirstNode(c, pred); found != nil {
			return found
		}
	}
	return nil
}

func innerText(n *html.Node, keepBreaks bool) string {
	if n == nil {
		return ""
	}
	var sb strings.Builder
	var walk func(*html.Node)
	walk = func(cur *html.Node) {
		if cur == nil {
			return
		}
		if cur.Type == html.TextNode {
			sb.WriteString(cur.Data)
			return
		}
		if cur.Type == html.ElementNode {
			tag := strings.ToLower(cur.Data)
			if tag == "script" || tag == "style" {
				return
			}
			if keepBreaks && (tag == "br" || tag == "p" || tag == "div" || tag == "li") {
				sb.WriteByte('\n')
			}
		}
		for c := cur.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
		if keepBreaks && cur.Type == html.ElementNode {
			tag := strings.ToLower(cur.Data)
			if tag == "p" || tag == "div" || tag == "li" {
				sb.WriteByte('\n')
			}
		}
	}
	walk(n)
	res := sb.String()
	if !keepBreaks {
		return strings.Join(strings.Fields(res), " ")
	}
	lines := strings.Split(res, "\n")
	cleaned := make([]string, 0, len(lines))
	for _, ln := range lines {
		t := strings.TrimSpace(ln)
		if t != "" {
			cleaned = append(cleaned, t)
		}
	}
	return strings.Join(cleaned, "\n")
}

func extractAnchors(root *html.Node) []string {
	var urls []string
	seen := make(map[string]bool)
	for _, n := range findNodes(root, func(n *html.Node) bool {
		return n.Type == html.ElementNode && strings.EqualFold(n.Data, "a")
	}) {
		href := strings.TrimSpace(attrVal(n, "href"))
		if href == "" || strings.HasPrefix(href, "#") || strings.HasPrefix(strings.ToLower(href), "javascript:") {
			continue
		}
		if seen[href] {
			continue
		}
		seen[href] = true
		urls = append(urls, href)
	}
	return urls
}

func resolveAbsURL(baseURL, raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	low := strings.ToLower(s)
	if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") || strings.HasPrefix(low, "magnet:") {
		return s
	}
	if strings.HasPrefix(s, "//") {
		return "https:" + s
	}
	return strings.TrimRight(baseURL, "/") + "/" + strings.TrimPrefix(s, "/")
}

/* ---------------- Candidate extraction helper ---------------- */

// classifySupportedLink maps a URL to Cirro's supported candidate kinds (share_guangya | share_123 | magnet | "").
func classifySupportedLink(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return ""
	}
	low := strings.ToLower(trimmed)
	if strings.HasPrefix(low, "magnet:?xt=urn:btih:") {
		return "magnet"
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return ""
	}
	sc := strings.ToLower(u.Scheme)
	if sc != "http" && sc != "https" {
		return ""
	}
	if !strings.HasPrefix(u.Path, "/s/") || len(strings.TrimPrefix(u.Path, "/s/")) == 0 {
		return ""
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "guangyapan.com" || host == "www.guangyapan.com" {
		return "share_guangya"
	}
	for _, dom := range []string{"123pan.com", "123pan.cn", "123684.com", "123685.com", "123865.com", "123912.com", "123592.com"} {
		if host == dom || strings.HasSuffix(host, "."+dom) {
			return "share_123"
		}
	}
	return ""
}

// CanonicalResourceKey produces a cross-site, multi-domain normalized deduplication key for a Candidate.
func CanonicalResourceKey(c Candidate) string {
	if c.Kind == "magnet" {
		ih := strings.ToLower(strings.TrimSpace(c.InfoHash))
		if ih == "" {
			ih = strings.ToLower(strings.TrimSpace(ExtractInfoHash(c.URL)))
		}
		if ih != "" {
			return "magnet|" + ih
		}
	}
	if c.Kind == "share_123" || c.Kind == "share_guangya" {
		if u, err := url.Parse(strings.TrimSpace(c.URL)); err == nil && strings.HasPrefix(u.Path, "/s/") {
			code := strings.Trim(strings.TrimPrefix(u.Path, "/s/"), "/")
			if idx := strings.IndexByte(code, '/'); idx > 0 {
				code = code[:idx]
			}
			if c.Kind == "share_123" {
				low := strings.ToLower(code)
				if strings.HasSuffix(low, ".html") {
					code = code[:len(code)-5]
				} else if strings.HasSuffix(low, ".htm") {
					code = code[:len(code)-4]
				}
			}
			if code != "" {
				return c.Kind + "|" + code
			}
		}
	}
	if strings.TrimSpace(c.URL) != "" {
		return c.Kind + "|" + strings.TrimSpace(c.URL)
	}
	return c.Fingerprint
}

func makeSiteCandidate(subID, origin, originRef, title, rawURL, passCode string, seeds int, sizeBytes int64) (Candidate, bool) {
	u := strings.TrimRight(strings.TrimSpace(rawURL), ".,;)>]】）")
	kind := classifySupportedLink(u)
	if kind == "" {
		return Candidate{}, false
	}
	infoHash := ""
	if kind == "magnet" {
		infoHash = ExtractInfoHash(u)
		passCode = ""
	}
	if passCode == "" && kind != "magnet" {
		passCode = extractPassCodeNear(u, title, 0, 0)
	}
	sh, hasSH := ExtractSeasonHintExplicit(title)
	fpKey := ShortHash8(u)
	if infoHash != "" {
		fpKey = infoHash
	}
	if kind == "magnet" {
		return Candidate{
			SubscriptionID: subID,
			Fingerprint:    origin + ":mag:" + fpKey,
			Origin:         origin,
			OriginRef:      originRef,
			Kind:           kind,
			Title:          strings.TrimSpace(title),
			URL:            u,
			InfoHash:       infoHash,
			Episodes:       ExtractEpisodes(title),
			SeasonHint:     sh,
			HasSeasonHint:  hasSH,
			HasChineseSub:  DetectChineseSub(title),
			QualityRank:    DetectQualityRank(title),
			SizeBytes:      sizeBytes,
			Seeds:          seeds,
			ActivityLabel:  ActivityLabel(seeds),
		}, true
	}
	return Candidate{
		SubscriptionID: subID,
		Fingerprint:    origin + ":" + ShortHash8(originRef+"|"+u),
		Origin:         origin,
		OriginRef:      originRef,
		Kind:           kind,
		Title:          strings.TrimSpace(title),
		URL:            u,
		PassCode:       strings.TrimSpace(passCode),
		Episodes:       ExtractEpisodes(title),
		SeasonHint:     sh,
		HasSeasonHint:  hasSH,
		HasChineseSub:  DetectChineseSub(title),
		QualityRank:    DetectQualityRank(title),
		SizeBytes:      sizeBytes,
		Seeds:          -1,
		ActivityLabel:  ActivityLabel(-1),
	}, true
}

func extractSiteCandidatesFromText(subID, origin, originRef, pageTitle, rawText string, extraLinks []string) []Candidate {
	var sb strings.Builder
	if strings.TrimSpace(pageTitle) != "" {
		sb.WriteString(strings.TrimSpace(pageTitle))
		sb.WriteByte('\n')
	}
	sb.WriteString(rawText)
	fullText := sb.String()
	for _, lnk := range extraLinks {
		if classifySupportedLink(lnk) != "" && !strings.Contains(fullText, lnk) {
			sb.WriteByte('\n')
			sb.WriteString(lnk)
		}
	}
	parsed := ParseTGMessage(origin, ShortHash8(originRef), sb.String())
	if len(parsed) == 0 {
		return nil
	}
	out := make([]Candidate, 0, len(parsed))
	for _, c := range parsed {
		c.SubscriptionID = subID
		c.Origin = origin
		c.OriginRef = originRef
		c.Fingerprint = origin + ":" + ShortHash8(originRef+"|"+c.URL)
		if c.Kind != "magnet" && c.PassCode == "" && len(parsed) == 1 {
			if m := reTGPassCode.FindStringSubmatch(rawText); len(m) == 2 {
				c.PassCode = m[1]
			}
		}
		if strings.TrimSpace(pageTitle) != "" {
			c.Title = strings.TrimSpace(pageTitle)
			localCtx := strings.TrimSpace(pageTitle)
			if pos := strings.Index(rawText, c.URL); pos >= 0 {
				start := pos - 160
				if start < 0 {
					start = 0
				}
				end := pos + len(c.URL) + 160
				if end > len(rawText) {
					end = len(rawText)
				}
				// Trim cleanly on UTF-8 rune boundaries
				for start < pos && (rawText[start]&0xC0) == 0x80 {
					start++
				}
				for end > pos && end < len(rawText) && (rawText[end]&0xC0) == 0x80 {
					end--
				}
				localCtx = strings.TrimSpace(pageTitle) + " " + rawText[start:end]
			}
			c.Episodes = ExtractEpisodes(localCtx)
			sh, hasSH := ExtractSeasonHintExplicit(localCtx)
			c.SeasonHint = sh
			c.HasSeasonHint = hasSH
			c.HasChineseSub = DetectChineseSub(localCtx)
			c.QualityRank = DetectQualityRank(localCtx)
		}
		out = append(out, c)
	}
	return out
}

func parseHumanBytes(raw string) int64 {
	s := strings.ToUpper(strings.TrimSpace(raw))
	if s == "" {
		return 0
	}
	var numStr strings.Builder
	var unitStr strings.Builder
	seenDot := false
	for _, r := range s {
		if (r >= '0' && r <= '9') || (r == '.' && !seenDot) {
			if r == '.' {
				seenDot = true
			}
			numStr.WriteRune(r)
		} else if r != ' ' && r != ',' {
			unitStr.WriteRune(r)
		}
	}
	val, err := strconv.ParseFloat(numStr.String(), 64)
	if err != nil || val <= 0 {
		return 0
	}
	unit := unitStr.String()
	switch {
	case strings.HasPrefix(unit, "TI"), strings.HasPrefix(unit, "TB"), unit == "T":
		return int64(val * 1024 * 1024 * 1024 * 1024)
	case strings.HasPrefix(unit, "GI"), strings.HasPrefix(unit, "GB"), unit == "G":
		return int64(val * 1024 * 1024 * 1024)
	case strings.HasPrefix(unit, "MI"), strings.HasPrefix(unit, "MB"), unit == "M":
		return int64(val * 1024 * 1024)
	case strings.HasPrefix(unit, "KI"), strings.HasPrefix(unit, "KB"), unit == "K":
		return int64(val * 1024)
	default:
		return int64(val)
	}
}

/* ---------------- Simple bounded TTL cache ---------------- */

type siteCacheEntry struct {
	expires time.Time
	items   []Candidate
}

type siteResultCache struct {
	mu      sync.Mutex
	ttl     time.Duration
	maxSize int
	entries map[string]siteCacheEntry
}

func newSiteResultCache(ttl time.Duration, maxSize int) *siteResultCache {
	if ttl <= 0 {
		ttl = defaultSiteCacheTTL
	}
	if maxSize <= 0 {
		maxSize = 128
	}
	return &siteResultCache{
		ttl:     ttl,
		maxSize: maxSize,
		entries: make(map[string]siteCacheEntry),
	}
}

func (c *siteResultCache) get(key string) ([]Candidate, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ent, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	if time.Now().After(ent.expires) {
		delete(c.entries, key)
		return nil, false
	}
	cp := make([]Candidate, len(ent.items))
	copy(cp, ent.items)
	return cp, true
}

func (c *siteResultCache) set(key string, items []Candidate) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	if len(c.entries) >= c.maxSize {
		for k, v := range c.entries {
			if now.After(v.expires) {
				delete(c.entries, k)
			}
		}
		if len(c.entries) >= c.maxSize {
			for k := range c.entries {
				delete(c.entries, k)
				break
			}
		}
	}
	cp := make([]Candidate, len(items))
	copy(cp, items)
	c.entries[key] = siteCacheEntry{expires: now.Add(c.ttl), items: cp}
}

func (c *siteResultCache) clear() {
	c.mu.Lock()
	c.entries = make(map[string]siteCacheEntry)
	c.mu.Unlock()
}

func stripHTMLTags(raw string) string {
	doc, err := html.Parse(strings.NewReader("<div>" + raw + "</div>"))
	if err != nil {
		return strings.TrimSpace(raw)
	}
	return innerText(doc, false)
}

func dedupeCandidates(in []Candidate) []Candidate {
	if len(in) == 0 {
		return []Candidate{}
	}
	if len(in) == 1 {
		return in
	}
	seenIdx := make(map[string]int, len(in))
	out := make([]Candidate, 0, len(in))
	for _, c := range in {
		key := CanonicalResourceKey(c)
		if key == "" {
			key = c.Fingerprint
		}
		if idx, exists := seenIdx[key]; exists {
			if out[idx].PassCode == "" && c.PassCode != "" {
				out[idx].PassCode = c.PassCode
			}
			if c.Seeds > out[idx].Seeds {
				out[idx].Seeds = c.Seeds
			}
			continue
		}
		seenIdx[key] = len(out)
		out = append(out, c)
	}
	return out
}

func matchDriveTags(kind string, tags []string) bool {
	if len(tags) == 0 {
		return true
	}
	for _, raw := range tags {
		t := strings.ToLower(strings.TrimSpace(raw))
		switch t {
		case "guangya", "光鸭":
			if kind == "share_guangya" {
				return true
			}
		case "123", "123pan", "pan123", "123盘":
			if kind == "share_123" || kind == "rapid" {
				return true
			}
		case "magnet", "bt", "磁力":
			if kind == "magnet" {
				return true
			}
		}
	}
	return false
}
