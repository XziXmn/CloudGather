package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
)

var reTGBotToken = regexp.MustCompile(`^[0-9]{5,16}:[A-Za-z0-9_-]{20,128}$`)

// Allowed silent-principle event types.
var allowedEventTypes = map[string]bool{
	"new_episodes":    true,
	"missing_alert":   true,
	"needs_review":    true,
	"source_expired":  true,
	"credential_warn": true,
	"anti_bot_trip":   true,
}

// Config configures the three outbound notification channels.
type Config struct {
	WebhookURL    string
	MuseURL       string
	MuseChatID    string
	TGBotToken    string
	TGChatID      string
	ProxyURL      string
	AllowLoopback bool
}

// Event describes one outbound notification payload.
type Event struct {
	Type  string    `json:"type"`
	Title string    `json:"title"`
	Items []string  `json:"items,omitempty"`
	At    time.Time `json:"at"`
}

// FormatText renders a concise Chinese bullet list without Markdown tables or dashes.
func FormatText(ev Event) string {
	var b strings.Builder
	b.WriteString(strings.TrimSpace(ev.Title))
	for _, it := range ev.Items {
		line := strings.TrimSpace(it)
		if line == "" {
			continue
		}
		b.WriteString("\n• ")
		b.WriteString(line)
	}
	return b.String()
}

func redactURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "<invalid-url>"
	}
	if u.Path != "" && u.Path != "/" {
		return u.Scheme + "://" + u.Host + "/<redacted>"
	}
	return u.Scheme + "://" + u.Host
}

func effectiveAllowLoopback(cfg Config) bool {
	if cfg.AllowLoopback {
		return true
	}
	v := strings.TrimSpace(strings.ToLower(os.Getenv("CIRRO_ALLOW_LOOPBACK_NOTIFY")))
	return v == "1" || v == "true" || v == "yes"
}

var (
	notifyPrefixZeroNet    = netip.MustParsePrefix("0.0.0.0/8")
	notifyPrefixCGNAT      = netip.MustParsePrefix("100.64.0.0/10")
	notifyPrefixLinkLocal4 = netip.MustParsePrefix("169.254.0.0/16")
	notifyPrefixLinkLocal6 = netip.MustParsePrefix("fe80::/10")
	notifyPrefixNAT64      = netip.MustParsePrefix("64:ff9b::/96")
	notifyPrefixNAT64Local = netip.MustParsePrefix("64:ff9b:1::/48")
	notifyAWSMetaV6        = netip.MustParseAddr("fd00:ec2::254")
)

func isDisallowedNotifyIP(ip net.IP, allowLoopback bool) bool {
	if ip == nil {
		return true
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	addr = addr.Unmap()
	if addr.IsUnspecified() || addr.IsMulticast() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() {
		return true
	}
	if notifyPrefixZeroNet.Contains(addr) || notifyPrefixCGNAT.Contains(addr) ||
		notifyPrefixLinkLocal4.Contains(addr) || notifyPrefixLinkLocal6.Contains(addr) ||
		notifyPrefixNAT64.Contains(addr) || notifyPrefixNAT64Local.Contains(addr) ||
		addr == notifyAWSMetaV6 {
		return true
	}
	if !allowLoopback && addr.IsLoopback() {
		return true
	}
	return false
}

func isNonCanonicalNumericHost(host string) bool {
	if host == "" {
		return true
	}
	if !strings.Contains(host, ".") {
		if strings.HasPrefix(host, "0x") || strings.HasPrefix(host, "0X") {
			if len(host) <= 2 {
				return false
			}
			for _, r := range host[2:] {
				if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
					return false
				}
			}
			return true
		}
		for _, r := range host {
			if r < '0' || r > '9' {
				return false
			}
		}
		return true
	}
	allNumeric := true
	for _, seg := range strings.Split(host, ".") {
		if seg == "" {
			return true
		}
		if strings.HasPrefix(seg, "0x") || strings.HasPrefix(seg, "0X") {
			if len(seg) == 2 {
				allNumeric = false
				break
			}
			for _, r := range seg[2:] {
				if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
					allNumeric = false
					break
				}
			}
			continue
		}
		for _, r := range seg {
			if r < '0' || r > '9' {
				allNumeric = false
				break
			}
		}
		if !allNumeric {
			break
		}
	}
	return allNumeric
}

func isMetadataHostname(host string) bool {
	return host == "metadata.google.internal" || strings.HasSuffix(host, ".metadata.google.internal") ||
		host == "metadata.goog" || strings.HasSuffix(host, ".metadata.goog") ||
		host == "metadata.azure.com" || strings.HasSuffix(host, ".metadata.azure.com") ||
		host == "instance-data" || strings.HasSuffix(host, ".instance-data")
}

func isBlockedProxyIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	addr = addr.Unmap()
	return addr.IsUnspecified() || addr.IsMulticast() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() ||
		notifyPrefixZeroNet.Contains(addr) || notifyPrefixCGNAT.Contains(addr) ||
		notifyPrefixLinkLocal4.Contains(addr) || notifyPrefixLinkLocal6.Contains(addr) ||
		notifyPrefixNAT64.Contains(addr) || notifyPrefixNAT64Local.Contains(addr) ||
		addr == notifyAWSMetaV6
}

func isMetadataProxyHost(host string) bool {
	norm := strings.TrimRight(strings.ToLower(strings.TrimSpace(host)), ".")
	if isMetadataHostname(norm) {
		return true
	}
	if addr, err := netip.ParseAddr(norm); err == nil {
		return isBlockedProxyIP(addr.AsSlice())
	} else if isNonCanonicalNumericHost(norm) {
		return true
	}
	return false
}

func validateHTTPURL(raw string, allowLoopback bool) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("仅支持 http/https 协议的通知地址：%s", redactURL(raw))
	}
	host := strings.TrimRight(strings.ToLower(strings.TrimSpace(u.Hostname())), ".")
	if host == "" {
		return fmt.Errorf("通知地址缺少主机名：%s", redactURL(raw))
	}
	if isMetadataHostname(host) {
		return fmt.Errorf("出于安全限制禁止通知元数据地址：%s", redactURL(raw))
	}
	if strings.Contains(host, "%") {
		return fmt.Errorf("出于安全限制禁止含 zone ID 的通知地址：%s", redactURL(raw))
	}
	if !allowLoopback && (host == "localhost" || strings.HasSuffix(host, ".localhost")) {
		return fmt.Errorf("出于安全限制禁止通知回环地址：%s", redactURL(raw))
	}
	if addr, aerr := netip.ParseAddr(host); aerr == nil {
		if isDisallowedNotifyIP(addr.AsSlice(), allowLoopback) {
			return fmt.Errorf("出于安全限制禁止通知目标地址：%s", redactURL(raw))
		}
	} else if isNonCanonicalNumericHost(host) {
		return fmt.Errorf("出于安全限制禁止非标准数字主机名：%s", redactURL(raw))
	}
	return nil
}

func validateTargetDNSForProxy(ctx context.Context, raw string, allowLoopback bool) error {
	if err := validateHTTPURL(raw, allowLoopback); err != nil {
		return err
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return err
	}
	host := strings.TrimSpace(u.Hostname())
	if _, err := netip.ParseAddr(host); err == nil {
		return nil
	}
	lookupCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	ips, lerr := net.DefaultResolver.LookupIPAddr(lookupCtx, host)
	if lerr != nil || len(ips) == 0 {
		// Allow unresolvable public hostnames through explicit proxy (e.g. api.telegram.org behind local proxy).
		return nil
	}
	for _, ia := range ips {
		if isDisallowedNotifyIP(ia.IP, allowLoopback) {
			return fmt.Errorf("出于安全限制禁止经代理通知内网/元数据目标：%s", redactURL(raw))
		}
	}
	return nil
}

func truncateRunes(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	if maxRunes <= 1 {
		return "…"
	}
	return string(r[:maxRunes-1]) + "…"
}

type cachedClientEntry struct {
	client *http.Client
	tr     *http.Transport
}

var (
	notifyClientMu    sync.Mutex
	notifyClientCache = make(map[string]cachedClientEntry)
	notifyClientOrder []string
	asyncSem          = make(chan struct{}, 16)
)

func getNotifyClient(proxyURL string, allowLoopback bool) (*http.Client, error) {
	pu := strings.TrimSpace(proxyURL)
	if pu != "" {
		parsed, err := url.Parse(pu)
		if err != nil || parsed.Host == "" {
			return nil, fmt.Errorf("通知代理地址无效")
		}
		sc := strings.ToLower(parsed.Scheme)
		if sc != "http" && sc != "https" && sc != "socks5" && sc != "socks5h" {
			return nil, fmt.Errorf("不支持的通知代理协议：%s", sc)
		}
		if isMetadataProxyHost(parsed.Hostname()) {
			return nil, fmt.Errorf("出于安全限制禁止将元数据或保留地址作为通知代理")
		}
	}
	cacheKey := fmt.Sprintf("%s|%t", pu, allowLoopback)
	notifyClientMu.Lock()
	if ent, ok := notifyClientCache[cacheKey]; ok {
		notifyClientMu.Unlock()
		return ent.client, nil
	}
	notifyClientMu.Unlock()

	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	var proxyAddr string
	if pu != "" {
		parsed, _ := url.Parse(pu)
		if allowLoopback {
			tr.Proxy = func(req *http.Request) (*url.URL, error) {
				if req != nil && req.URL != nil {
					h := strings.Trim(strings.TrimSuffix(strings.TrimSpace(req.URL.Hostname()), "."), "[]")
					if strings.EqualFold(h, "localhost") || strings.HasSuffix(strings.ToLower(h), ".localhost") {
						return nil, nil
					}
					if addr, aerr := netip.ParseAddr(h); aerr == nil && addr.Unmap().IsLoopback() {
						return nil, nil
					}
				}
				return parsed, nil
			}
		} else {
			tr.Proxy = http.ProxyURL(parsed)
		}
		pPort := parsed.Port()
		if pPort == "" {
			switch strings.ToLower(parsed.Scheme) {
			case "https":
				pPort = "443"
			case "socks5", "socks5h":
				pPort = "1080"
			default:
				pPort = "80"
			}
		}
		proxyAddr = net.JoinHostPort(parsed.Hostname(), pPort)
	}
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		// Permit dialing the explicitly configured proxy server itself (e.g. local http://127.0.0.1:7890),
		// while still resolving hostnames and blocking cloud metadata / reserved proxy IPs.
		if proxyAddr != "" && strings.EqualFold(addr, proxyAddr) {
			pHost, pPort, perr := net.SplitHostPort(addr)
			if perr != nil {
				return nil, perr
			}
			if ip := net.ParseIP(pHost); ip != nil {
				if isBlockedProxyIP(ip) {
					return nil, fmt.Errorf("出于安全限制禁止将元数据或保留地址作为通知代理")
				}
				return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), pPort))
			}
			pIPs, lerr := net.DefaultResolver.LookupIPAddr(ctx, pHost)
			if lerr != nil || len(pIPs) == 0 {
				return nil, fmt.Errorf("解析通知代理主机失败")
			}
			for _, ipAddr := range pIPs {
				if isBlockedProxyIP(ipAddr.IP) {
					return nil, fmt.Errorf("出于安全限制禁止通知代理域名解析至元数据或保留地址")
				}
			}
			var lastErr error
			for _, ipAddr := range pIPs {
				conn, derr := dialer.DialContext(ctx, network, net.JoinHostPort(ipAddr.IP.String(), pPort))
				if derr == nil {
					return conn, nil
				}
				lastErr = derr
			}
			return nil, lastErr
		}
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		if ip := net.ParseIP(host); ip != nil {
			if isDisallowedNotifyIP(ip, allowLoopback) {
				return nil, fmt.Errorf("出于安全限制禁止连接通知目标 IP：%s", ip.String())
			}
			return dialer.DialContext(ctx, network, addr)
		}
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil || len(ips) == 0 {
			return nil, fmt.Errorf("解析通知主机失败")
		}
		var allowed []net.IP
		for _, ipAddr := range ips {
			if isDisallowedNotifyIP(ipAddr.IP, allowLoopback) {
				return nil, fmt.Errorf("出于安全限制禁止连接通知目标 IP")
			}
			allowed = append(allowed, ipAddr.IP)
		}
		var lastErr error
		for _, ip := range allowed {
			conn, derr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			if derr == nil {
				return conn, nil
			}
			lastErr = derr
		}
		return nil, lastErr
	}
	client := &http.Client{
		Transport: tr,
		Timeout:   5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	notifyClientMu.Lock()
	if ent, ok := notifyClientCache[cacheKey]; ok {
		notifyClientMu.Unlock()
		tr.CloseIdleConnections()
		return ent.client, nil
	}
	if len(notifyClientOrder) >= 8 {
		oldest := notifyClientOrder[0]
		notifyClientOrder = notifyClientOrder[1:]
		if oldEnt, ok := notifyClientCache[oldest]; ok {
			oldEnt.tr.CloseIdleConnections()
			delete(notifyClientCache, oldest)
		}
	}
	notifyClientCache[cacheKey] = cachedClientEntry{client: client, tr: tr}
	notifyClientOrder = append(notifyClientOrder, cacheKey)
	notifyClientMu.Unlock()
	return client, nil
}

func doJSONPostWithRetry(ctx context.Context, client *http.Client, endpoint string, body []byte, label string, showRedacted bool) error {
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			t := time.NewTimer(300 * time.Millisecond)
			select {
			case <-ctx.Done():
				t.Stop()
				return ctx.Err()
			case <-t.C:
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
		if err != nil {
			if showRedacted {
				return fmt.Errorf("%s请求构造失败：%s", label, redactURL(endpoint))
			}
			return fmt.Errorf("%s请求构造失败", label)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			if attempt == 0 && ctx.Err() == nil {
				continue
			}
			if showRedacted {
				return fmt.Errorf("%s发送失败：%s", label, redactURL(endpoint))
			}
			return fmt.Errorf("%s发送失败", label)
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			return fmt.Errorf("%s返回重定向（HTTP %d，已安全禁止跟随）", label, resp.StatusCode)
		}
		if (resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500) && attempt == 0 && ctx.Err() == nil {
			continue
		}
		if resp.StatusCode >= 400 {
			return fmt.Errorf("%s响应异常（HTTP %d）", label, resp.StatusCode)
		}
		return nil
	}
	return nil
}

// Send dispatches ev to all configured channels concurrently in best-effort mode.
// Unknown event types are silently dropped to respect the quiet notification principle.
func Send(ctx context.Context, cfg Config, ev Event) []error {
	if !allowedEventTypes[strings.TrimSpace(ev.Type)] {
		return nil
	}
	if ev.At.IsZero() {
		ev.At = time.Now()
	}
	allowLoopback := effectiveAllowLoopback(cfg)
	client, cerr := getNotifyClient(cfg.ProxyURL, allowLoopback)
	if cerr != nil {
		return []error{cerr}
	}
	text := FormatText(ev)

	type task struct {
		name string
		fn   func(context.Context) error
	}
	var tasks []task
	if wh := strings.TrimSpace(cfg.WebhookURL); wh != "" {
		tasks = append(tasks, task{name: "webhook", fn: func(c context.Context) error {
			if err := validateHTTPURL(wh, allowLoopback); err != nil {
				return err
			}
			if strings.TrimSpace(cfg.ProxyURL) != "" {
				if err := validateTargetDNSForProxy(c, wh, allowLoopback); err != nil {
					return err
				}
			}
			body, _ := json.Marshal(map[string]any{
				"type":  ev.Type,
				"title": ev.Title,
				"items": ev.Items,
				"text":  text,
				"at":    ev.At.Format(time.RFC3339),
			})
			return doJSONPostWithRetry(c, client, wh, body, "webhook ", true)
		}})
	}
	if mu := strings.TrimSpace(cfg.MuseURL); mu != "" {
		tasks = append(tasks, task{name: "muse", fn: func(c context.Context) error {
			if err := validateHTTPURL(mu, allowLoopback); err != nil {
				return err
			}
			if strings.TrimSpace(cfg.ProxyURL) != "" {
				if err := validateTargetDNSForProxy(c, mu, allowLoopback); err != nil {
					return err
				}
			}
			payload := map[string]any{
				"type":    ev.Type,
				"title":   ev.Title,
				"message": text,
				"items":   ev.Items,
			}
			if cid := strings.TrimSpace(cfg.MuseChatID); cid != "" {
				payload["chatId"] = cid
			}
			body, _ := json.Marshal(payload)
			return doJSONPostWithRetry(c, client, mu, body, "muse 通知", true)
		}})
	}
	if tok := strings.TrimSpace(cfg.TGBotToken); tok != "" && strings.TrimSpace(cfg.TGChatID) != "" {
		chatID := strings.TrimSpace(cfg.TGChatID)
		tasks = append(tasks, task{name: "telegram", fn: func(c context.Context) error {
			if !reTGBotToken.MatchString(tok) {
				return fmt.Errorf("telegram Bot Token 格式非法")
			}
			endpoint := "https://api.telegram.org/bot" + tok + "/sendMessage"
			body, _ := json.Marshal(map[string]any{
				"chat_id":                  chatID,
				"text":                     truncateRunes(text, 4000),
				"disable_web_page_preview": true,
			})
			return doJSONPostWithRetry(c, client, endpoint, body, "telegram 通知", false)
		}})
	}
	if len(tasks) == 0 {
		return nil
	}

	var mu sync.Mutex
	var errs []error
	var wg sync.WaitGroup
	for _, tk := range tasks {
		wg.Add(1)
		go func(t task) {
			defer wg.Done()
			tCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
			defer cancel()
			if err := t.fn(tCtx); err != nil {
				mu.Lock()
				errs = append(errs, err)
				mu.Unlock()
			}
		}(tk)
	}
	wg.Wait()
	return errs
}

// SendAsync dispatches ev asynchronously in a bounded worker pool without blocking callers
// or tying delivery lifetime to a caller's request context.
func SendAsync(cfg Config, ev Event) {
	if !allowedEventTypes[strings.TrimSpace(ev.Type)] {
		return
	}
	select {
	case asyncSem <- struct{}{}:
		go func() {
			defer func() { <-asyncSem }()
			defer func() {
				if r := recover(); r != nil {
					log.Printf("notify.SendAsync panic (%s): %v", ev.Type, r)
				}
			}()
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			if errs := Send(ctx, cfg, ev); len(errs) > 0 {
				for _, err := range errs {
					log.Printf("notify.SendAsync warning (%s): %v", ev.Type, err)
				}
			}
		}()
	default:
		log.Printf("notify.SendAsync dropped (%s): queue full", ev.Type)
	}
}
