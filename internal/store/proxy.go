package store

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/proxy"
)

// DefaultProxyURL is empty by default so new installations start in direct connection mode
// without routing traffic through any hardcoded private proxy address.
const DefaultProxyURL = ""

var (
	proxyPrefixZeroNet    = netip.MustParsePrefix("0.0.0.0/8")
	proxyPrefixCGNAT      = netip.MustParsePrefix("100.64.0.0/10")
	proxyPrefixLinkLocal4 = netip.MustParsePrefix("169.254.0.0/16")
	proxyPrefixLinkLocal6 = netip.MustParsePrefix("fe80::/10")
	proxyPrefixNAT64      = netip.MustParsePrefix("64:ff9b::/96")
	proxyPrefixNAT64Local = netip.MustParsePrefix("64:ff9b:1::/48")
	proxyAWSMetaV6        = netip.MustParseAddr("fd00:ec2::254")
)

// ValidateProxyURL normalizes and validates a global proxy URL.
// An empty string is valid and represents direct connection mode.
func ValidateProxyURL(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	if strings.ContainsAny(s, " \t\r\n") {
		return "", fmt.Errorf("代理地址不能包含空白字符")
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", fmt.Errorf("代理地址格式无效：%w", err)
	}
	sc := strings.ToLower(strings.TrimSpace(u.Scheme))
	switch sc {
	case "http", "https", "socks5", "socks5h":
	default:
		return "", fmt.Errorf("不支持的代理协议：%s（仅支持 http / https / socks5 / socks5h）", sc)
	}
	if strings.TrimSpace(u.Hostname()) == "" {
		return "", fmt.Errorf("代理地址缺少主机名或 IP")
	}
	if IsBlockedProxyHost(u.Hostname()) {
		return "", fmt.Errorf("禁止使用保留地址或云元数据地址作为代理：%s", u.Hostname())
	}
	return s, nil
}

// validateTMDBEndpointURL ensures alternative TMDB API/image base URLs use http/https,
// contain no credentials, and do not point to reserved/cloud-metadata addresses.
// ValidateTMDBEndpointURL validates optional alternative TMDB API/image base URLs.
func ValidateTMDBEndpointURL(raw string) (string, error) {
	return validateTMDBEndpointURL(raw)
}

func validateTMDBEndpointURL(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	if strings.ContainsAny(s, " \t\r\n") {
		return "", fmt.Errorf("地址不能包含空白字符")
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", fmt.Errorf("地址格式无效：%w", err)
	}
	sc := strings.ToLower(strings.TrimSpace(u.Scheme))
	if sc != "http" && sc != "https" {
		return "", fmt.Errorf("仅支持 http 或 https 协议")
	}
	if u.User != nil {
		return "", fmt.Errorf("禁止在替代地址中包含用户名或密码凭据")
	}
	if strings.TrimSpace(u.Hostname()) == "" {
		return "", fmt.Errorf("地址缺少主机名或 IP")
	}
	if IsBlockedProxyHost(u.Hostname()) {
		return "", fmt.Errorf("禁止指向保留地址或云元数据地址：%s", u.Hostname())
	}
	u.RawQuery = ""
	u.Fragment = ""
	return strings.TrimRight(u.String(), "/"), nil
}

// IsLoopbackHost reports whether host refers to localhost or a loopback IP address.
func IsLoopbackHost(host string) bool {
	h := strings.Trim(strings.TrimSpace(strings.TrimSuffix(host, ".")), "[]")
	if h == "" {
		return false
	}
	if strings.EqualFold(h, "localhost") || strings.HasSuffix(strings.ToLower(h), ".localhost") {
		return true
	}
	if addr, err := netip.ParseAddr(h); err == nil {
		return addr.Unmap().IsLoopback()
	}
	if ip := net.ParseIP(h); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

// ProxyFuncBypassLoopback returns an http.Transport Proxy func that routes non-loopback
// traffic through raw while bypassing the proxy for localhost and loopback IPs.
func ProxyFuncBypassLoopback(raw string) func(*http.Request) (*url.URL, error) {
	norm, err := ValidateProxyURL(raw)
	if err != nil || norm == "" {
		return nil
	}
	pu, err := url.Parse(norm)
	if err != nil {
		return nil
	}
	return func(req *http.Request) (*url.URL, error) {
		if req != nil && req.URL != nil {
			h := req.URL.Hostname()
			if IsBlockedProxyHost(h) {
				return nil, fmt.Errorf("出于安全限制，禁止连接云元数据或保留地址：%s", h)
			}
			if IsLoopbackHost(h) {
				return nil, nil
			}
			trimmed := strings.Trim(strings.TrimSuffix(strings.TrimSpace(h), "."), "[]")
			if trimmed != "" && net.ParseIP(trimmed) == nil {
				lctx, cancel := context.WithTimeout(req.Context(), 2*time.Second)
				ips, lerr := net.DefaultResolver.LookupIPAddr(lctx, trimmed)
				cancel()
				if lerr == nil {
					for _, ip := range ips {
						if IsBlockedProxyHost(ip.IP.String()) {
							return nil, fmt.Errorf("出于安全限制，禁止连接云元数据或保留地址：%s", ip.IP.String())
						}
					}
				}
			}
		}
		return pu, nil
	}
}

// isNonCanonicalNumericHost detects legacy inet_aton-style numeric hosts (e.g. 0177.0.0.1,
// 127.1, 2130706433, 0x7f000001, 0x7f.0.0.1) that netip.ParseAddr rejects but some clients accept.
func isNonCanonicalNumericHost(h string) bool {
	if h == "" {
		return false
	}
	parts := strings.Split(h, ".")
	if len(parts) > 4 {
		return false
	}
	for _, p := range parts {
		if p == "" {
			return false
		}
		if strings.HasPrefix(p, "0x") {
			if len(p) <= 2 {
				return false
			}
			for i := 2; i < len(p); i++ {
				c := p[i]
				if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
					return false
				}
			}
			continue
		}
		for i := 0; i < len(p); i++ {
			if p[i] < '0' || p[i] > '9' {
				return false
			}
		}
	}
	return true
}

// IsBlockedProxyHost rejects cloud metadata and reserved/unspecified addresses as proxy endpoints,
// while permitting LAN private IPs (e.g. 192.168.1.10, 10.x.x.x) and loopback (127.0.0.1).
func IsBlockedProxyHost(host string) bool {
	h := strings.ToLower(strings.Trim(strings.TrimSpace(strings.TrimSuffix(host, ".")), "[]"))
	if h == "" || strings.Contains(h, "%") {
		return true
	}
	if h == "metadata.google.internal" || strings.HasSuffix(h, ".metadata.google.internal") ||
		h == "metadata.goog" || strings.HasSuffix(h, ".metadata.goog") ||
		h == "metadata.azure.com" || strings.HasSuffix(h, ".metadata.azure.com") ||
		h == "instance-data" || strings.HasSuffix(h, ".instance-data") {
		return true
	}
	if addr, err := netip.ParseAddr(h); err == nil {
		addr = addr.WithZone("").Unmap()
		if addr.IsUnspecified() ||
			addr.IsLinkLocalUnicast() ||
			addr.IsLinkLocalMulticast() ||
			addr.IsMulticast() ||
			proxyPrefixZeroNet.Contains(addr) ||
			proxyPrefixCGNAT.Contains(addr) ||
			proxyPrefixLinkLocal4.Contains(addr) ||
			proxyPrefixLinkLocal6.Contains(addr) ||
			proxyPrefixNAT64.Contains(addr) ||
			proxyPrefixNAT64Local.Contains(addr) ||
			addr == proxyAWSMetaV6 {
			return true
		}
		return false
	}
	if isNonCanonicalNumericHost(h) {
		return true
	}
	return false
}

// NewSafeDialContext returns a fail-closed DialContext that resolves all DNS IPs,
// rejects cloud metadata/reserved hosts (and private/loopback hosts when allowPrivate is false),
// and attempts dual-stack fallback across every resolved IP while preserving IPv6 zones.
func NewSafeDialContext(allowPrivate bool) func(ctx context.Context, network, address string) (net.Conn, error) {
	baseDial := &net.Dialer{Timeout: 8 * time.Second, KeepAlive: 30 * time.Second}
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, serr := net.SplitHostPort(address)
		if serr != nil {
			return nil, fmt.Errorf("无效的目标地址：%s", address)
		}
		if IsBlockedProxyHost(host) {
			return nil, fmt.Errorf("出于安全限制，禁止连接云元数据或保留地址：%s", host)
		}
		if ip := net.ParseIP(host); ip != nil {
			if !allowPrivate && (ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified()) {
				return nil, fmt.Errorf("出于安全限制，禁止连接私网或回环地址：%s", host)
			}
			return baseDial.DialContext(ctx, network, address)
		}
		ips, lerr := net.DefaultResolver.LookupIPAddr(ctx, host)
		if lerr != nil || len(ips) == 0 {
			return nil, fmt.Errorf("域名解析失败：%s", host)
		}
		for _, ip := range ips {
			s := ip.IP.String()
			if IsBlockedProxyHost(s) {
				return nil, fmt.Errorf("出于安全限制，禁止连接云元数据或保留地址：%s", s)
			}
			if !allowPrivate && (ip.IP.IsPrivate() || ip.IP.IsLoopback() || ip.IP.IsLinkLocalUnicast() || ip.IP.IsLinkLocalMulticast() || ip.IP.IsUnspecified()) {
				return nil, fmt.Errorf("出于安全限制，禁止连接私网或回环地址：%s", s)
			}
		}
		var lastErr error
		for _, ip := range ips {
			ipStr := ip.IP.String()
			if ip.Zone != "" {
				ipStr += "%" + ip.Zone
			}
			conn, derr := baseDial.DialContext(ctx, network, net.JoinHostPort(ipStr, port))
			if derr == nil {
				return conn, nil
			}
			lastErr = derr
		}
		return nil, lastErr
	}
}

// ApplyProxyToTransport configures tr to route non-loopback requests through proxyURL,
// supporting http/https (via ProxyFuncBypassLoopback) as well as socks5/socks5h (via x/net/proxy).
// Even when proxyURL is empty, a fail-closed safe DialContext is installed.
func ApplyProxyToTransport(tr *http.Transport, proxyURL string) error {
	safeDirect := NewSafeDialContext(true)
	norm, err := ValidateProxyURL(proxyURL)
	if err != nil {
		return err
	}
	if norm == "" {
		tr.Proxy = nil
		tr.DialContext = safeDirect
		return nil
	}
	pu, err := url.Parse(norm)
	if err != nil {
		return err
	}
	sc := strings.ToLower(strings.TrimSpace(pu.Scheme))
	switch sc {
	case "http", "https":
		tr.Proxy = ProxyFuncBypassLoopback(norm)
		tr.DialContext = safeDirect
		return nil
	case "socks5", "socks5h":
		var auth *proxy.Auth
		if pu.User != nil {
			pw, _ := pu.User.Password()
			auth = &proxy.Auth{User: pu.User.Username(), Password: pw}
		}
		socksAddr := pu.Host
		if pu.Port() == "" {
			socksAddr = net.JoinHostPort(pu.Hostname(), "1080")
		}
		safeForward := &safeContextDialer{fn: safeDirect}
		socksDialer, derr := proxy.SOCKS5("tcp", socksAddr, auth, safeForward)
		if derr != nil {
			return derr
		}
		tr.Proxy = nil
		tr.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
			if host, _, serr := net.SplitHostPort(address); serr == nil {
				if IsBlockedProxyHost(host) {
					return nil, fmt.Errorf("出于安全限制，禁止连接云元数据或保留地址：%s", host)
				}
				if IsLoopbackHost(host) {
					return safeDirect(ctx, network, address)
				}
				if net.ParseIP(strings.Trim(host, "[]")) == nil {
					if ips, lerr := net.DefaultResolver.LookupIPAddr(ctx, host); lerr == nil {
						for _, ip := range ips {
							if IsBlockedProxyHost(ip.IP.String()) {
								return nil, fmt.Errorf("出于安全限制，禁止连接云元数据或保留地址：%s", ip.IP.String())
							}
						}
					}
				}
			}
			if cd, ok := socksDialer.(proxy.ContextDialer); ok {
				return cd.DialContext(ctx, network, address)
			}
			return socksDialer.Dial(network, address)
		}
		return nil
	default:
		return fmt.Errorf("不支持的代理协议：%s", sc)
	}
}

type safeContextDialer struct {
	fn func(ctx context.Context, network, address string) (net.Conn, error)
}

func (d *safeContextDialer) Dial(network, addr string) (net.Conn, error) {
	return d.fn(context.Background(), network, addr)
}

func (d *safeContextDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return d.fn(ctx, network, addr)
}
