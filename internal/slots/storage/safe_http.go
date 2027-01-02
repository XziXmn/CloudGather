package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/http/httpproxy"
)

// ErrBlockedDirectURL indicates a direct-link or external URL failed SSRF validation.
var ErrBlockedDirectURL = errors.New("直链被安全策略拦截")

// NewContextReader wraps r so every Read checks ctx.Err() before blocking.
func NewContextReader(ctx context.Context, r io.Reader) io.Reader {
	if ctx == nil {
		return r
	}
	return ctxReader{ctx: ctx, r: r}
}

// IsHexLen reports whether s has length want and contains only ASCII hex digits.
func IsHexLen(s string, want int) bool {
	if len(s) != want {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

// WaitContext waits for d or returns early with ctx.Err() when ctx is canceled.
func WaitContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// IsLocalOrPrivateOrigin reports whether rawBase points to localhost, loopback, or an RFC1918 private IP
// (used to permit httptest.NewServer and local NAS storage backends while blocking cloud SSRF).
func IsLocalOrPrivateOrigin(rawBase string) bool {
	u, err := url.Parse(strings.TrimSpace(rawBase))
	if err != nil {
		return false
	}
	h := strings.ToLower(strings.Trim(strings.TrimSpace(strings.TrimSuffix(u.Hostname(), ".")), "[]"))
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	if addr, perr := netip.ParseAddr(h); perr == nil {
		ua := addr.WithZone("").Unmap()
		return ua.IsLoopback() || ua.IsPrivate()
	}
	return false
}

// ValidateExternalAdapterURL validates user-configured external share adapter endpoints.
// Allows LAN/loopback self-hosted adapters while rejecting non-HTTP(S) and cloud metadata/reserved hosts.
func ValidateExternalAdapterURL(rawURL string) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (strings.ToLower(u.Scheme) != "http" && strings.ToLower(u.Scheme) != "https") {
		return fmt.Errorf("%w：仅允许 http/https 协议", ErrBlockedDirectURL)
	}
	host := strings.ToLower(strings.Trim(strings.TrimSpace(strings.TrimSuffix(u.Hostname(), ".")), "[]"))
	if host == "" || IsBlockedMetadataHost(host) {
		return fmt.Errorf("%w：非法或指向云元数据/保留地址", ErrBlockedDirectURL)
	}
	return nil
}

// ValidateDirectURL validates a cloud storage direct download URL against SSRF rules.
// Protocol, metadata, localhost, and literal IP checks always run even when HTTP_PROXY/HTTPS_PROXY is set.
func ValidateDirectURL(ctx context.Context, rawURL string, allowLocal bool) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (strings.ToLower(u.Scheme) != "http" && strings.ToLower(u.Scheme) != "https") {
		sc := ""
		if u != nil {
			sc = u.Scheme
		}
		return fmt.Errorf("%w：协议非法 %s", ErrBlockedDirectURL, sc)
	}
	host := strings.ToLower(strings.Trim(strings.TrimSpace(strings.TrimSuffix(u.Hostname(), ".")), "[]"))
	if host == "" {
		return fmt.Errorf("%w：主机为空", ErrBlockedDirectURL)
	}
	if IsBlockedMetadataHost(host) {
		return fmt.Errorf("%w：指向云元数据或保留地址", ErrBlockedDirectURL)
	}
	if !allowLocal && (host == "localhost" || strings.HasSuffix(host, ".localhost")) {
		return fmt.Errorf("%w：指向回环地址", ErrBlockedDirectURL)
	}
	if addr, perr := netip.ParseAddr(host); perr == nil {
		ua := addr.WithZone("").Unmap()
		if IsBlockedMetadataHost(ua.String()) || ua.IsMulticast() {
			return fmt.Errorf("%w：指向云元数据或保留地址", ErrBlockedDirectURL)
		}
		if !allowLocal && (ua.IsLoopback() || ua.IsPrivate()) {
			return fmt.Errorf("%w：指向内网或回环地址", ErrBlockedDirectURL)
		}
		return nil
	}
	// Even when an environment proxy is configured, still reject cloud metadata / reserved targets via DNS.
	proxyU, perr := envProxyForURL(u)
	useEnvProxy := perr == nil && proxyU != nil
	ips, lerr := net.DefaultResolver.LookupIPAddr(ctx, host)
	if lerr != nil {
		if useEnvProxy {
			return nil
		}
		return fmt.Errorf("%w：域名解析失败：%v", ErrBlockedDirectURL, lerr)
	}
	if len(ips) == 0 {
		if useEnvProxy {
			return nil
		}
		return fmt.Errorf("%w：域名解析为空", ErrBlockedDirectURL)
	}
	for _, ip := range ips {
		if a, ok := netip.AddrFromSlice(ip.IP); ok {
			ua := a.WithZone("").Unmap()
			if IsBlockedMetadataHost(ua.String()) || ua.IsMulticast() {
				return fmt.Errorf("%w：指向云元数据或保留地址", ErrBlockedDirectURL)
			}
			if !useEnvProxy && !allowLocal && (ua.IsLoopback() || ua.IsPrivate()) {
				return fmt.Errorf("%w：指向内网或回环地址", ErrBlockedDirectURL)
			}
		}
	}
	return nil
}

func envProxyForURL(u *url.URL) (*url.URL, error) {
	if u == nil {
		return nil, nil
	}
	return httpproxy.FromEnvironment().ProxyFunc()(u)
}

func proxyDefaultPort(scheme string) string {
	switch strings.ToLower(strings.TrimSpace(scheme)) {
	case "https":
		return "443"
	case "socks5", "socks5h":
		return "1080"
	default:
		return "80"
	}
}

func matchesProxyURLAddr(proxyU *url.URL, dialAddr string) bool {
	if proxyU == nil {
		return false
	}
	pHost := strings.ToLower(strings.Trim(strings.TrimSpace(strings.TrimSuffix(proxyU.Hostname(), ".")), "[]"))
	if pHost == "" || IsBlockedMetadataHost(pHost) {
		return false
	}
	pPort := proxyU.Port()
	if pPort == "" {
		pPort = proxyDefaultPort(proxyU.Scheme)
	}
	dHost, dPort, derr := net.SplitHostPort(dialAddr)
	if derr != nil {
		return false
	}
	dHost = strings.ToLower(strings.Trim(strings.TrimSpace(strings.TrimSuffix(dHost, ".")), "[]"))
	return dHost == pHost && dPort == pPort
}

func matchesConfiguredEnvProxy(rawTargetURL, dialAddr string) bool {
	if rawTargetURL == "" {
		rawTargetURL = "http://" + dialAddr
	}
	tu, err := url.Parse(rawTargetURL)
	if err != nil {
		return false
	}
	proxyU, perr := envProxyForURL(tu)
	return perr == nil && matchesProxyURLAddr(proxyU, dialAddr)
}

type approvedProxyCtxKey struct{}

type safeDirectRoundTripper struct {
	base *http.Transport
}

func (rt *safeDirectRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req != nil && req.URL != nil {
		approved := ""
		if pu, perr := envProxyForURL(req.URL); perr == nil && pu != nil {
			ph := strings.ToLower(strings.Trim(strings.TrimSpace(strings.TrimSuffix(pu.Hostname(), ".")), "[]"))
			pp := pu.Port()
			if pp == "" {
				pp = proxyDefaultPort(pu.Scheme)
			}
			if ph != "" && pp != "" && !IsBlockedMetadataHost(ph) {
				approved = net.JoinHostPort(ph, pp)
			}
		}
		req = req.Clone(context.WithValue(req.Context(), approvedProxyCtxKey{}, approved))
	}
	return rt.base.RoundTrip(req)
}

func (rt *safeDirectRoundTripper) CloseIdleConnections() {
	rt.base.CloseIdleConnections()
}

// NewSafeDirectTransport builds an http.Transport for fetching cloud direct URLs with DNS-rebinding
// protection. Only the exact configured HTTP(S)/SOCKS5 proxy host:port bypasses private-IP dial checks
// (while still blocking cloud metadata IPs even on proxy hostnames).
func NewSafeDirectTransport(targetURL string, origBase string, timeout time.Duration) *http.Transport {
	return newSafeDirectTransportWithOpts(targetURL, IsLocalOrPrivateOrigin(origBase), timeout)
}

func newSafeDirectTransportWithOpts(targetURL string, allowLocal bool, timeout time.Duration) *http.Transport {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	dialer := &net.Dialer{Timeout: 8 * time.Second, KeepAlive: 30 * time.Second}
	return &http.Transport{
		Proxy: func(req *http.Request) (*url.URL, error) {
			if req == nil || req.URL == nil {
				return nil, nil
			}
			sc := strings.ToLower(req.URL.Scheme)
			if sc != "http" && sc != "https" {
				return nil, fmt.Errorf("%w：协议非法 %s", ErrBlockedDirectURL, sc)
			}
			h := strings.ToLower(strings.Trim(strings.TrimSpace(strings.TrimSuffix(req.URL.Hostname(), ".")), "[]"))
			if h == "" || IsBlockedMetadataHost(h) {
				return nil, fmt.Errorf("%w：指向云元数据或保留地址", ErrBlockedDirectURL)
			}
			if !allowLocal && (h == "localhost" || strings.HasSuffix(h, ".localhost")) {
				return nil, fmt.Errorf("%w：指向回环地址", ErrBlockedDirectURL)
			}
			if addr, perr := netip.ParseAddr(h); perr == nil {
				ua := addr.WithZone("").Unmap()
				if IsBlockedMetadataHost(ua.String()) || ua.IsMulticast() {
					return nil, fmt.Errorf("%w：指向云元数据或保留地址", ErrBlockedDirectURL)
				}
				if !allowLocal && (ua.IsLoopback() || ua.IsPrivate()) {
					return nil, fmt.Errorf("%w：指向内网或回环地址", ErrBlockedDirectURL)
				}
			}
			return envProxyForURL(req.URL)
		},
		TLSHandshakeTimeout:   8 * time.Second,
		ResponseHeaderTimeout: timeout,
		MaxIdleConns:          64,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       60 * time.Second,
		DialContext: func(dctx context.Context, network, addr string) (net.Conn, error) {
			host, port, serr := net.SplitHostPort(addr)
			if serr != nil {
				return nil, serr
			}
			normHost := strings.ToLower(strings.Trim(strings.TrimSpace(strings.TrimSuffix(host, ".")), "[]"))
			if IsBlockedMetadataHost(normHost) {
				return nil, fmt.Errorf("%w：指向云元数据或保留地址", ErrBlockedDirectURL)
			}
			var isEnvProxy bool
			if approved, hasKey := dctx.Value(approvedProxyCtxKey{}).(string); hasKey {
				isEnvProxy = approved != "" && approved == net.JoinHostPort(normHost, port)
			} else if targetURL != "" {
				isEnvProxy = matchesConfiguredEnvProxy(targetURL, addr)
			}
			if !isEnvProxy && !allowLocal && (normHost == "localhost" || strings.HasSuffix(normHost, ".localhost")) {
				return nil, fmt.Errorf("%w：指向回环地址", ErrBlockedDirectURL)
			}
			if ip := net.ParseIP(normHost); ip != nil {
				if a, ok := netip.AddrFromSlice(ip); ok {
					ua := a.WithZone("").Unmap()
					if IsBlockedMetadataHost(ua.String()) || ua.IsMulticast() {
						return nil, fmt.Errorf("%w：指向云元数据或保留地址", ErrBlockedDirectURL)
					}
					if !isEnvProxy && !allowLocal && (ua.IsLoopback() || ua.IsPrivate()) {
						return nil, fmt.Errorf("%w：指向内网或回环地址", ErrBlockedDirectURL)
					}
				}
				return dialer.DialContext(dctx, network, net.JoinHostPort(ip.String(), port))
			}
			ips, lerr := net.DefaultResolver.LookupIPAddr(dctx, normHost)
			if lerr != nil {
				return nil, fmt.Errorf("%w：域名解析失败：%v", ErrBlockedDirectURL, lerr)
			}
			if len(ips) == 0 {
				return nil, fmt.Errorf("%w：域名解析为空", ErrBlockedDirectURL)
			}
			for _, ip := range ips {
				if a, ok := netip.AddrFromSlice(ip.IP); ok {
					ua := a.WithZone("").Unmap()
					if IsBlockedMetadataHost(ua.String()) || ua.IsMulticast() {
						return nil, fmt.Errorf("%w：指向云元数据或保留地址", ErrBlockedDirectURL)
					}
					if !isEnvProxy && !allowLocal && (ua.IsLoopback() || ua.IsPrivate()) {
						return nil, fmt.Errorf("%w：指向内网或回环地址", ErrBlockedDirectURL)
					}
				}
			}
			var lastErr error
			for _, ip := range ips {
				hostIP := ip.IP.String()
				if ip.Zone != "" {
					hostIP += "%" + ip.Zone
				}
				conn, derr := dialer.DialContext(dctx, network, net.JoinHostPort(hostIP, port))
				if derr == nil {
					return conn, nil
				}
				lastErr = derr
			}
			return nil, lastErr
		},
	}
}

// NewSafeDirectClient returns an *http.Client that enforces SSRF validation on every redirect hop
// and strips Authorization/Cookie on cross-host redirects.
func NewSafeDirectClient(origBase string, timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	allowLocal := IsLocalOrPrivateOrigin(origBase)
	tr := NewSafeDirectTransport("", origBase, timeout)
	return &http.Client{
		Transport: &safeDirectRoundTripper{base: tr},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 6 {
				return fmt.Errorf("%w：重定向次数过多", ErrBlockedDirectURL)
			}
			if len(via) > 0 {
				prev := via[len(via)-1]
				if strings.EqualFold(prev.URL.Scheme, "https") && strings.EqualFold(req.URL.Scheme, "http") {
					return fmt.Errorf("%w：禁止从 HTTPS 降级重定向至 HTTP", ErrBlockedDirectURL)
				}
				if !strings.EqualFold(prev.URL.Host, req.URL.Host) {
					req.Header.Del("Authorization")
					req.Header.Del("Cookie")
				}
			}
			return ValidateDirectURL(req.Context(), req.URL.String(), allowLocal)
		},
	}
}

// NewSafeAdapterClient returns an *http.Client for user-configured self-hosted external adapters
// (e.g. Docker service names like http://share-adapter:9000 or LAN DNS names like http://adapter.lan).
// It allows resolving to private/loopback IPs while still blocking cloud metadata, multicast,
// unspecified addresses, and non-HTTP(S) schemes.
func NewSafeAdapterClient(origBase string, timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	tr := newSafeDirectTransportWithOpts(origBase, true, timeout)
	return &http.Client{
		Transport: &safeDirectRoundTripper{base: tr},
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 6 {
				return fmt.Errorf("%w：重定向次数过多", ErrBlockedDirectURL)
			}
			if len(via) > 0 {
				prev := via[len(via)-1]
				if strings.EqualFold(prev.URL.Scheme, "https") && strings.EqualFold(req.URL.Scheme, "http") {
					return fmt.Errorf("%w：禁止从 HTTPS 降级重定向至 HTTP", ErrBlockedDirectURL)
				}
				if !strings.EqualFold(prev.URL.Host, req.URL.Host) {
					req.Header.Del("Authorization")
					req.Header.Del("Cookie")
				}
			}
			return ValidateDirectURL(req.Context(), req.URL.String(), true)
		},
	}
}
