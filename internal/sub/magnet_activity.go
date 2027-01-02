package sub

import (
	"bytes"
	"context"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

const (
	defaultMagnetScrapeTTL    = 30 * time.Minute
	defaultMagnetScrapeBudget = 2500 * time.Millisecond
	maxMagnetScrapeHashes     = 8
	maxMagnetScrapeConc       = 4
	maxTrackerRespBytes       = 128 << 10
)

var (
	defaultHTTPTrackers = []string{
		"https://tracker.tamersunion.org:443/scrape",
		"https://tracker.opentrackr.org:1337/scrape",
	}

	reSeedsLabelCN = regexp.MustCompile(`(?:做种[数人]?|种子数|健康度|热度)\s*[:：=]?\s*(\d{1,6}(?:,\d{3})*(?:\.\d+)?)\s*([kKwW万]?)`)
	reSeedsLabelEN = regexp.MustCompile(`(?i)(?:^|[^A-Za-z])(?:seed(?:er)?s?)\s*[:：=]\s*(\d{1,6}(?:,\d{3})*(?:\.\d+)?)\s*([kKwW]?)`)
	reSeedsSLPair  = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9])S\s*[:=]\s*(\d{1,6})\s*[/|]\s*L\s*[:=]\s*\d+`)
	reSeedsParenEN = regexp.MustCompile(`(?i)\b(\d{1,6})\s*seed(?:er)?s?\b`)
)

// MagnetScrapeResult holds seed/leech counts obtained from a BitTorrent tracker scrape or probe.
type MagnetScrapeResult struct {
	Seeds    int
	Leechers int
	Source   string
}

// MagnetProbeFunc abstracts tracker scrape probing for deterministic offline unit testing.
type MagnetProbeFunc func(ctx context.Context, infoHash string, magnetURL string) (MagnetScrapeResult, bool)

type magnetScrapeCacheEntry struct {
	expires time.Time
	res     MagnetScrapeResult
	hit     bool
}

type magnetScrapeCache struct {
	mu      sync.Mutex
	ttl     time.Duration
	maxSize int
	entries map[string]magnetScrapeCacheEntry
}

func newMagnetScrapeCache(ttl time.Duration, maxSize int) *magnetScrapeCache {
	if ttl <= 0 {
		ttl = defaultMagnetScrapeTTL
	}
	if maxSize <= 0 {
		maxSize = 512
	}
	return &magnetScrapeCache{
		ttl:     ttl,
		maxSize: maxSize,
		entries: make(map[string]magnetScrapeCacheEntry),
	}
}

func (c *magnetScrapeCache) get(hash string) (MagnetScrapeResult, bool, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ent, ok := c.entries[hash]
	if !ok {
		return MagnetScrapeResult{}, false, false
	}
	if time.Now().After(ent.expires) {
		delete(c.entries, hash)
		return MagnetScrapeResult{}, false, false
	}
	return ent.res, ent.hit, true
}

func (c *magnetScrapeCache) set(hash string, res MagnetScrapeResult, hit bool) {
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
	ttl := c.ttl
	if !hit {
		ttl = 5 * time.Minute
	}
	c.entries[hash] = magnetScrapeCacheEntry{expires: now.Add(ttl), res: res, hit: hit}
}

func parseScaledCount(numStr, unit string) (int, bool) {
	clean := strings.ReplaceAll(strings.TrimSpace(numStr), ",", "")
	val, err := strconv.ParseFloat(clean, 64)
	if err != nil || val < 0 {
		return -1, false
	}
	switch strings.ToLower(strings.TrimSpace(unit)) {
	case "k":
		val *= 1000
	case "w", "万":
		val *= 10000
	}
	if val > 1_000_000 {
		return 1_000_000, true
	}
	return int(val + 0.5), true
}

// ExtractSeedsFromContext extracts explicit seeder counts from nearby page/message text.
// Strictly matches labeled seed fields so resolutions (1080) or years (2024) are never mistaken.
func ExtractSeedsFromContext(text string) (int, bool) {
	s := strings.TrimSpace(text)
	if s == "" {
		return -1, false
	}
	if m := reSeedsLabelCN.FindStringSubmatch(s); len(m) >= 3 {
		return parseScaledCount(m[1], m[2])
	}
	if m := reSeedsSLPair.FindStringSubmatch(s); len(m) >= 2 {
		if n, err := strconv.Atoi(m[1]); err == nil && n >= 0 {
			return n, true
		}
	}
	if m := reSeedsLabelEN.FindStringSubmatch(s); len(m) >= 3 {
		return parseScaledCount(m[1], m[2])
	}
	if m := reSeedsParenEN.FindStringSubmatch(s); len(m) >= 2 {
		if n, err := strconv.Atoi(m[1]); err == nil && n >= 0 {
			return n, true
		}
	}
	return -1, false
}

func recordCandidateOrigin(c *Candidate, origin string) {
	orig := strings.ToLower(strings.TrimSpace(origin))
	if orig == "" {
		return
	}
	if c.RawMeta == nil {
		c.RawMeta = make(map[string]any)
	}
	var list []string
	switch existing := c.RawMeta["origins"].(type) {
	case []string:
		list = append(list, existing...)
	case []any:
		for _, it := range existing {
			if s, ok := it.(string); ok && strings.TrimSpace(s) != "" {
				list = append(list, strings.ToLower(strings.TrimSpace(s)))
			}
		}
	}
	if c.Origin != "" {
		cur := strings.ToLower(strings.TrimSpace(c.Origin))
		found := false
		for _, x := range list {
			if x == cur {
				found = true
				break
			}
		}
		if !found {
			list = append(list, cur)
		}
	}
	found := false
	for _, x := range list {
		if x == orig {
			found = true
			break
		}
	}
	if !found {
		list = append(list, orig)
	}
	c.RawMeta["origins"] = list
}

func countCandidateOrigins(c Candidate) int {
	if c.RawMeta == nil {
		if strings.TrimSpace(c.Origin) != "" {
			return 1
		}
		return 0
	}
	switch existing := c.RawMeta["origins"].(type) {
	case []string:
		if len(existing) > 0 {
			return len(existing)
		}
	case []any:
		if len(existing) > 0 {
			return len(existing)
		}
	}
	if strings.TrimSpace(c.Origin) != "" {
		return 1
	}
	return 0
}

func setCandidateSeeds(c *Candidate, seeds int, source string) {
	c.Seeds = seeds
	c.ActivityLabel = ActivityLabel(seeds)
	if c.RawMeta == nil {
		c.RawMeta = make(map[string]any)
	}
	if source != "" {
		c.RawMeta["activitySource"] = source
	}
}

func decodeInfoHashBytes(rawHash string) ([]byte, bool) {
	h := strings.TrimSpace(rawHash)
	if len(h) == 40 {
		b, err := hex.DecodeString(h)
		if err == nil && len(b) == 20 {
			return b, true
		}
	}
	return nil, false
}

func percentEncodeRawBytes(b []byte) string {
	var sb strings.Builder
	const hexDigits = "0123456789ABCDEF"
	for _, v := range b {
		sb.WriteByte('%')
		sb.WriteByte(hexDigits[v>>4])
		sb.WriteByte(hexDigits[v&0x0F])
	}
	return sb.String()
}

func isBlockedTrackerURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return true
	}
	sch := strings.ToLower(u.Scheme)
	if sch != "http" && sch != "https" {
		return true
	}
	host := strings.ToLower(strings.Trim(strings.TrimSpace(strings.TrimSuffix(u.Hostname(), ".")), "[]"))
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".localhost") ||
		strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") ||
		store.IsBlockedProxyHost(host) {
		return true
	}
	if addr, perr := netip.ParseAddr(host); perr == nil {
		addr = addr.WithZone("").Unmap()
		if addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsUnspecified() || addr.IsMulticast() {
			return true
		}
	}
	return false
}

func isPublicTrackerIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	addr = addr.WithZone("").Unmap()
	if addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsUnspecified() || addr.IsMulticast() {
		return false
	}
	return !store.IsBlockedProxyHost(addr.String())
}

var (
	sharedTrackerDirectOnce sync.Once
	sharedTrackerDirectTr   *http.Transport
)

func getSharedTrackerDirectTransport() *http.Transport {
	sharedTrackerDirectOnce.Do(func() {
		dialer := &net.Dialer{Timeout: 4 * time.Second, KeepAlive: 15 * time.Second}
		sharedTrackerDirectTr = &http.Transport{
			Proxy:                 nil,
			TLSHandshakeTimeout:   4 * time.Second,
			ResponseHeaderTimeout: 5 * time.Second,
			MaxIdleConns:          32,
			MaxIdleConnsPerHost:   4,
			IdleConnTimeout:       30 * time.Second,
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				host, port, err := net.SplitHostPort(addr)
				if err != nil {
					return nil, err
				}
				host = strings.TrimSuffix(strings.Trim(strings.TrimSpace(host), "[]"), ".")
				if store.IsBlockedProxyHost(host) {
					return nil, fmt.Errorf("blocked tracker host")
				}
				if ip := net.ParseIP(host); ip != nil {
					if !isPublicTrackerIP(ip) {
						return nil, fmt.Errorf("blocked tracker ip")
					}
					return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
				}
				ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
				if err != nil || len(ips) == 0 {
					return nil, fmt.Errorf("tracker dns lookup failed")
				}
				for _, ip := range ips {
					if !isPublicTrackerIP(ip.IP) {
						return nil, fmt.Errorf("blocked tracker resolved ip")
					}
				}
				var lastErr error
				for _, ip := range ips {
					conn, derr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), port))
					if derr == nil {
						return conn, nil
					}
					lastErr = derr
				}
				return nil, lastErr
			},
		}
	})
	return sharedTrackerDirectTr
}

func newTrackerDirectClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Transport: getSharedTrackerDirectTransport(),
		Timeout:   timeout,
	}
}

func isBuiltinDefaultTracker(ep string) bool {
	low := strings.ToLower(strings.TrimSpace(ep))
	for _, def := range defaultHTTPTrackers {
		d := strings.ToLower(strings.TrimSpace(def))
		dScrape := strings.Replace(d, "/announce", "/scrape", 1)
		if low == d || low == dScrape {
			return true
		}
	}
	return false
}

func trackerResolvesPublic(ctx context.Context, rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	host := strings.TrimSuffix(strings.Trim(strings.TrimSpace(u.Hostname()), "[]"), ".")
	if host == "" || store.IsBlockedProxyHost(host) {
		return false
	}
	if ip := net.ParseIP(host); ip != nil {
		return isPublicTrackerIP(ip)
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil || len(ips) == 0 {
		return false
	}
	for _, ip := range ips {
		if !isPublicTrackerIP(ip.IP) {
			return false
		}
	}
	return true
}

func extractHTTPScrapeURLs(magnetURL string) []string {
	seen := make(map[string]bool)
	var out []string
	add := func(raw string) {
		s := strings.TrimSpace(raw)
		if s == "" {
			return
		}
		if strings.HasSuffix(strings.ToLower(s), "/announce") {
			s = s[:len(s)-len("/announce")] + "/scrape"
		} else if idx := strings.Index(strings.ToLower(s), "/announce?"); idx >= 0 {
			s = s[:idx] + "/scrape" + s[idx+len("/announce"):]
		} else if !strings.Contains(strings.ToLower(s), "/scrape") {
			return
		}
		if isBlockedTrackerURL(s) || seen[s] {
			return
		}
		seen[s] = true
		out = append(out, s)
	}
	if u, err := url.Parse(strings.TrimSpace(magnetURL)); err == nil {
		for _, tr := range u.Query()["tr"] {
			add(tr)
		}
	}
	for _, def := range defaultHTTPTrackers {
		add(def)
	}
	if len(out) > 4 {
		out = out[:4]
	}
	return out
}

const maxBencodeDepth = 32

// Minimal dependency-free bencode parser to extract files[infoHash20].complete / incomplete.
type bencodeParser struct {
	data  []byte
	pos   int
	depth int
}

func (p *bencodeParser) readByte() (byte, bool) {
	if p.pos >= len(p.data) {
		return 0, false
	}
	b := p.data[p.pos]
	p.pos++
	return b, true
}

func (p *bencodeParser) readInt() (int64, bool) {
	if b, ok := p.readByte(); !ok || b != 'i' {
		return 0, false
	}
	end := bytes.IndexByte(p.data[p.pos:], 'e')
	if end < 0 {
		return 0, false
	}
	numStr := string(p.data[p.pos : p.pos+end])
	p.pos += end + 1
	n, err := strconv.ParseInt(numStr, 10, 64)
	if err != nil {
		return 0, false
	}
	return n, true
}

func (p *bencodeParser) readBytes() ([]byte, bool) {
	colon := bytes.IndexByte(p.data[p.pos:], ':')
	if colon <= 0 {
		return nil, false
	}
	length, err := strconv.Atoi(string(p.data[p.pos : p.pos+colon]))
	if err != nil || length < 0 {
		return nil, false
	}
	p.pos += colon + 1
	if p.pos+length > len(p.data) {
		return nil, false
	}
	out := p.data[p.pos : p.pos+length]
	p.pos += length
	return out, true
}

func (p *bencodeParser) skipValue() bool {
	if p.pos >= len(p.data) || p.depth >= maxBencodeDepth {
		return false
	}
	switch p.data[p.pos] {
	case 'i':
		_, ok := p.readInt()
		return ok
	case 'l':
		p.depth++
		defer func() { p.depth-- }()
		p.pos++
		for p.pos < len(p.data) && p.data[p.pos] != 'e' {
			if !p.skipValue() {
				return false
			}
		}
		if p.pos >= len(p.data) {
			return false
		}
		p.pos++
		return true
	case 'd':
		p.depth++
		defer func() { p.depth-- }()
		p.pos++
		for p.pos < len(p.data) && p.data[p.pos] != 'e' {
			if _, ok := p.readBytes(); !ok {
				return false
			}
			if !p.skipValue() {
				return false
			}
		}
		if p.pos >= len(p.data) {
			return false
		}
		p.pos++
		return true
	default:
		if p.data[p.pos] >= '0' && p.data[p.pos] <= '9' {
			_, ok := p.readBytes()
			return ok
		}
		return false
	}
}

// ParseTrackerScrapeResponse extracts (complete/seeds, incomplete/leechers) for targetHash20.
func ParseTrackerScrapeResponse(body []byte, targetHash20 []byte) (seeds int, leechers int, ok bool) {
	if len(body) == 0 || len(targetHash20) != 20 {
		return -1, -1, false
	}
	p := &bencodeParser{data: body}
	if b, okB := p.readByte(); !okB || b != 'd' {
		return -1, -1, false
	}
	for p.pos < len(p.data) && p.data[p.pos] != 'e' {
		key, okK := p.readBytes()
		if !okK {
			return -1, -1, false
		}
		if string(key) != "files" {
			if !p.skipValue() {
				return -1, -1, false
			}
			continue
		}
		if b, okB := p.readByte(); !okB || b != 'd' {
			return -1, -1, false
		}
		for p.pos < len(p.data) && p.data[p.pos] != 'e' {
			fHash, okH := p.readBytes()
			if !okH {
				return -1, -1, false
			}
			if !bytes.Equal(fHash, targetHash20) {
				if !p.skipValue() {
					return -1, -1, false
				}
				continue
			}
			if b2, okB2 := p.readByte(); !okB2 || b2 != 'd' {
				return -1, -1, false
			}
			sVal := -1
			lVal := -1
			for p.pos < len(p.data) && p.data[p.pos] != 'e' {
				statKey, okS := p.readBytes()
				if !okS {
					return -1, -1, false
				}
				if string(statKey) == "complete" {
					if v, okV := p.readInt(); okV && v >= 0 {
						sVal = int(v)
					}
				} else if string(statKey) == "incomplete" {
					if v, okV := p.readInt(); okV && v >= 0 {
						lVal = int(v)
					}
				} else {
					if !p.skipValue() {
						return -1, -1, false
					}
				}
			}
			if sVal >= 0 {
				return sVal, lVal, true
			}
			return -1, -1, false
		}
		return -1, -1, false
	}
	return -1, -1, false
}

func scrapeSingleHTTPTracker(ctx context.Context, client *http.Client, scrapeBase, infoHashHex string, hashBytes []byte) (MagnetScrapeResult, bool) {
	if isBlockedTrackerURL(scrapeBase) {
		return MagnetScrapeResult{}, false
	}
	sep := "?"
	if strings.Contains(scrapeBase, "?") {
		sep = "&"
	}
	target := scrapeBase + sep + "info_hash=" + percentEncodeRawBytes(hashBytes)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return MagnetScrapeResult{}, false
	}
	req.Header.Set("User-Agent", "Cirro/2.0")
	resp, err := client.Do(req)
	if err != nil {
		return MagnetScrapeResult{}, false
	}
	defer drainAndClose(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return MagnetScrapeResult{}, false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxTrackerRespBytes))
	if err != nil {
		return MagnetScrapeResult{}, false
	}
	seeds, leechers, ok := ParseTrackerScrapeResponse(body, hashBytes)
	if !ok {
		return MagnetScrapeResult{}, false
	}
	_ = infoHashHex
	return MagnetScrapeResult{Seeds: seeds, Leechers: leechers, Source: "tracker_scrape"}, true
}

func (e *Engine) defaultProbeMagnet(ctx context.Context, infoHash, magnetURL string) (MagnetScrapeResult, bool) {
	hashBytes, ok := decodeInfoHashBytes(infoHash)
	if !ok {
		return MagnetScrapeResult{}, false
	}
	endpoints := extractHTTPScrapeURLs(magnetURL)
	if len(endpoints) == 0 {
		return MagnetScrapeResult{}, false
	}
	proxyURL := ""
	if e.db != nil {
		if sys, err := e.db.GetSystemSettings(); err == nil {
			proxyURL = strings.TrimSpace(sys.ProxyURL)
		}
	}
	directClient := newTrackerDirectClient(defaultMagnetScrapeBudget)
	directClient.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if len(via) >= 2 || isBlockedTrackerURL(r.URL.String()) {
			return fmt.Errorf("blocked tracker redirect")
		}
		if len(via) > 0 && strings.EqualFold(via[len(via)-1].URL.Scheme, "https") && strings.EqualFold(r.URL.Scheme, "http") {
			return fmt.Errorf("blocked tracker downgrade redirect")
		}
		return nil
	}
	var proxyClient *http.Client
	if proxyURL != "" {
		if pc, err := newSiteHTTPClient(proxyURL, defaultMagnetScrapeBudget, false); err == nil {
			pc.CheckRedirect = func(r *http.Request, via []*http.Request) error {
				if len(via) >= 2 || isBlockedTrackerURL(r.URL.String()) {
					return fmt.Errorf("blocked tracker redirect")
				}
				if len(via) > 0 && strings.EqualFold(via[len(via)-1].URL.Scheme, "https") && strings.EqualFold(r.URL.Scheme, "http") {
					return fmt.Errorf("blocked tracker downgrade redirect")
				}
				if !trackerResolvesPublic(r.Context(), r.URL.String()) {
					return fmt.Errorf("blocked tracker private redirect")
				}
				return nil
			}
			proxyClient = pc
		}
	}
	for _, ep := range endpoints {
		if ctx.Err() != nil {
			return MagnetScrapeResult{}, false
		}
		// Only built-in public trackers may route through the configured LAN proxy;
		// untrusted tr= URLs from external magnets always use the public-only direct client.
		useClient := directClient
		if proxyClient != nil && isBuiltinDefaultTracker(ep) {
			useClient = proxyClient
		}
		if res, ok := scrapeSingleHTTPTracker(ctx, useClient, ep, infoHash, hashBytes); ok {
			return res, true
		}
	}
	return MagnetScrapeResult{}, false
}

// SetMagnetProbeFn overrides the tracker scrape prober (for deterministic offline tests).
func (e *Engine) SetMagnetProbeFn(fn MagnetProbeFunc) {
	e.cfgMu.Lock()
	e.magnetProbeFn = fn
	e.cfgMu.Unlock()
}

func (e *Engine) getMagnetProbeFn() MagnetProbeFunc {
	e.cfgMu.RLock()
	fn := e.magnetProbeFn
	e.cfgMu.RUnlock()
	return fn
}

func looksAnimeOrLatin(title string) bool {
	s := strings.TrimSpace(title)
	if s == "" {
		return false
	}
	asciiLetters := 0
	total := 0
	for _, r := range s {
		if r >= 0x3040 && r <= 0x30FF {
			return true
		}
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			asciiLetters++
		}
		total++
	}
	return total > 0 && float64(asciiLetters)/float64(total) >= 0.45
}

// EnrichMagnetActivity applies 4-level seed/activity enrichment for magnet candidates:
// L1: cross-source infoHash enrichment + origin counting (zero network)
// L2: optional hgeme (gying) / nyaa index lookup when not yet queried in this round
// L3: safe HTTP BitTorrent tracker scrape with 30m cache & 2.5s budget
// L4: honest multi-source / unknown labeling
func (e *Engine) EnrichMagnetActivity(ctx context.Context, q SearchQuery, cands []Candidate, searchedSites map[string]bool) []Candidate {
	if len(cands) == 0 {
		return cands
	}
	out := make([]Candidate, len(cands))
	for i, c := range cands {
		if c.RawMeta != nil {
			cp := make(map[string]any, len(c.RawMeta)+4)
			for k, v := range c.RawMeta {
				cp[k] = v
			}
			c.RawMeta = cp
		}
		out[i] = c
	}

	// L1: Aggregate known seeds and origins by infoHash across the batch
	bestSeedsByHash := make(map[string]int)
	bestSrcByHash := make(map[string]string)
	originsByHash := make(map[string]map[string]bool)
	hasUnknownMagnet := false

	for i := range out {
		if out[i].Kind != "magnet" {
			continue
		}
		ih := strings.ToLower(strings.TrimSpace(out[i].InfoHash))
		if ih == "" {
			ih = ExtractInfoHash(out[i].URL)
			out[i].InfoHash = ih
		}
		recordCandidateOrigin(&out[i], out[i].Origin)
		if ih == "" {
			continue
		}
		if originsByHash[ih] == nil {
			originsByHash[ih] = make(map[string]bool)
		}
		if orig := strings.ToLower(strings.TrimSpace(out[i].Origin)); orig != "" {
			originsByHash[ih][orig] = true
		}
		if out[i].RawMeta != nil {
			if arr, ok := out[i].RawMeta["origins"].([]string); ok {
				for _, a := range arr {
					originsByHash[ih][strings.ToLower(strings.TrimSpace(a))] = true
				}
			}
		}
		if out[i].Seeds >= 0 {
			if prev, exists := bestSeedsByHash[ih]; !exists || out[i].Seeds > prev {
				bestSeedsByHash[ih] = out[i].Seeds
				src := out[i].Origin
				if out[i].RawMeta != nil {
					if s, ok := out[i].RawMeta["activitySource"].(string); ok && s != "" {
						src = s
					}
				}
				bestSrcByHash[ih] = src
			}
		} else {
			hasUnknownMagnet = true
		}
	}

	// Backfill L1 hits immediately
	for i := range out {
		if out[i].Kind != "magnet" {
			continue
		}
		ih := strings.ToLower(strings.TrimSpace(out[i].InfoHash))
		if ih == "" {
			continue
		}
		if out[i].Seeds < 0 {
			if s, ok := bestSeedsByHash[ih]; ok {
				src := "cross_site"
				if bs := bestSrcByHash[ih]; bs != "" && bs != out[i].Origin {
					src = bs
				}
				setCandidateSeeds(&out[i], s, src)
			}
		}
		if osMap := originsByHash[ih]; len(osMap) > 0 {
			if out[i].RawMeta == nil {
				out[i].RawMeta = make(map[string]any)
			}
			merged := make([]string, 0, len(osMap))
			for o := range osMap {
				merged = append(merged, o)
			}
			out[i].RawMeta["origins"] = merged
		}
	}

	// L2: Secondary index lookup (gying/hgeme & optionally nyaa) for exact infoHash seed enrichment
	stillUnknown := false
	for i := range out {
		if out[i].Kind == "magnet" && out[i].Seeds < 0 && out[i].InfoHash != "" {
			stillUnknown = true
			break
		}
	}
	if hasUnknownMagnet && stillUnknown && strings.TrimSpace(q.Keyword) != "" && e != nil {
		allowIndexLookup := searchedSites != nil && !q.DirectTest
		provs := e.getProviders()
		if allowIndexLookup && len(provs) > 0 {
			for _, prov := range provs {
				pName := strings.ToLower(strings.TrimSpace(prov.Name()))
				if searchedSites[pName] {
					continue
				}
				var timeout time.Duration
				switch pName {
				case "gying":
					if h := prov.Health(ctx); !h.Healthy {
						continue
					}
					timeout = 3 * time.Second
				case "nyaa":
					if !strings.EqualFold(q.MediaType, "anime") && !looksAnimeOrLatin(q.Keyword) {
						continue
					}
					if h := prov.Health(ctx); !h.Healthy {
						continue
					}
					timeout = 2500 * time.Millisecond
				default:
					continue
				}
				lCtx, lCancel := context.WithTimeout(ctx, timeout)
				if e != nil {
					if reg := e.getRegistry(); reg != nil {
						if ok, _ := reg.Acquire(lCtx, prov.Name()); !ok {
							lCancel()
							continue
						}
					}
				}
				lRes, lErr := prov.Search(lCtx, SearchQuery{Keyword: q.Keyword, MediaType: q.MediaType, Limit: 10})
				lCancel()
				if lErr != nil || len(lRes) == 0 {
					continue
				}
				for _, lc := range lRes {
					if lc.Kind != "magnet" || lc.Seeds < 0 {
						continue
					}
					ih := strings.ToLower(strings.TrimSpace(lc.InfoHash))
					if ih == "" {
						ih = ExtractInfoHash(lc.URL)
					}
					if ih == "" {
						continue
					}
					if prev, ok := bestSeedsByHash[ih]; !ok || lc.Seeds > prev {
						bestSeedsByHash[ih] = lc.Seeds
						bestSrcByHash[ih] = pName
					}
				}
			}
			for i := range out {
				if out[i].Kind == "magnet" && out[i].Seeds < 0 {
					ih := strings.ToLower(strings.TrimSpace(out[i].InfoHash))
					if s, ok := bestSeedsByHash[ih]; ok {
						setCandidateSeeds(&out[i], s, bestSrcByHash[ih])
					}
				}
			}
		}
	}

	// L3: Safe HTTP BitTorrent Tracker Scrape (up to 8 unique hashes, 2.5s total budget, 30m cache)
	if e != nil {
		e.scrapeCacheOnce.Do(func() {
			if e.scrapeCache == nil {
				e.scrapeCache = newMagnetScrapeCache(defaultMagnetScrapeTTL, 512)
			}
		})
		probeTargets := make(map[string]string)
		var orderedHashes []string
		for i := range out {
			if out[i].Kind != "magnet" || out[i].Seeds >= 0 {
				continue
			}
			ih := strings.ToLower(strings.TrimSpace(out[i].InfoHash))
			if ih == "" {
				continue
			}
			if cached, hit, ok := e.scrapeCache.get(ih); ok {
				if hit {
					setCandidateSeeds(&out[i], cached.Seeds, cached.Source)
					if cached.Leechers >= 0 {
						out[i].RawMeta["leechers"] = cached.Leechers
					}
				}
				continue
			}
			if _, queued := probeTargets[ih]; !queued && len(orderedHashes) < maxMagnetScrapeHashes {
				probeTargets[ih] = out[i].URL
				orderedHashes = append(orderedHashes, ih)
			}
		}
		if len(orderedHashes) > 0 && ctx.Err() == nil {
			probeFn := e.getMagnetProbeFn()
			if probeFn == nil {
				probeFn = e.defaultProbeMagnet
			}
			sCtx, sCancel := context.WithTimeout(ctx, defaultMagnetScrapeBudget)
			results := make(map[string]MagnetScrapeResult, len(orderedHashes))
			var rmu sync.Mutex
			var wg sync.WaitGroup
			sem := make(chan struct{}, maxMagnetScrapeConc)
			for _, ih := range orderedHashes {
				wg.Add(1)
				go func(hash, magURL string) {
					defer wg.Done()
					select {
					case sem <- struct{}{}:
						defer func() { <-sem }()
					case <-sCtx.Done():
						return
					}
					res, hit := probeFn(sCtx, hash, magURL)
					if hit || sCtx.Err() == nil {
						e.scrapeCache.set(hash, res, hit)
					}
					if hit && res.Seeds >= 0 {
						if res.Source == "" {
							res.Source = "tracker_scrape"
						}
						rmu.Lock()
						results[hash] = res
						rmu.Unlock()
					}
				}(ih, probeTargets[ih])
			}
			wg.Wait()
			sCancel()
			if len(results) > 0 {
				for i := range out {
					if out[i].Kind != "magnet" || out[i].Seeds >= 0 {
						continue
					}
					ih := strings.ToLower(strings.TrimSpace(out[i].InfoHash))
					if res, ok := results[ih]; ok {
						setCandidateSeeds(&out[i], res.Seeds, res.Source)
						if res.Leechers >= 0 {
							out[i].RawMeta["leechers"] = res.Leechers
						}
					}
				}
			}
		}
	}

	// L4: Honest labeling for still-unknown magnets
	for i := range out {
		if out[i].Kind != "magnet" {
			continue
		}
		if out[i].RawMeta == nil {
			out[i].RawMeta = make(map[string]any)
		}
		if out[i].Seeds >= 0 {
			out[i].ActivityLabel = ActivityLabel(out[i].Seeds)
		} else if countCandidateOrigins(out[i]) >= 2 {
			out[i].ActivityLabel = "多源收录"
			out[i].RawMeta["activitySource"] = "multi_source"
		} else {
			out[i].ActivityLabel = "活跃度未知"
			out[i].RawMeta["activitySource"] = "unknown"
		}
		out[i].RawMeta["activityChecked"] = true
	}
	return out
}
