// Generic FlareSolverr / Byparr `/v1` HTTP client for solving Cloudflare challenges
// via a companion headless browser service (e.g. `http://byparr:8191/v1`).
package sub

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

// cfSessionStore serializes remote CF challenges via solveMu while keeping memory
// reads/writes under cfMu so concurrent callers reuse fresh cookies without blocking.
type cfSessionStore struct {
	solveInit   sync.Once
	solveSem    chan struct{}
	cfMu        sync.Mutex
	memBase     string
	memCookie   string
	memUA       string
	lastSolveAt time.Time
}

func (s *cfSessionStore) acquireSolve(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.solveInit.Do(func() {
		s.solveSem = make(chan struct{}, 1)
	})
	select {
	case s.solveSem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *cfSessionStore) releaseSolve() {
	<-s.solveSem
}

func (s *cfSessionStore) current(cfg SitePluginConfig) (cookie, ua string) {
	cookie = strings.TrimSpace(cfgString(cfg.Raw["cookie"]))
	ua = strings.TrimSpace(cfgString(cfg.Raw["userAgent"]))
	s.cfMu.Lock()
	if s.memBase == cfg.BaseURL {
		if s.memCookie != "" {
			cookie = s.memCookie
		}
		if s.memUA != "" {
			ua = s.memUA
		}
	}
	s.cfMu.Unlock()
	return cookie, ua
}

func (s *cfSessionStore) updateMemory(baseURL, cookie, ua string) {
	cookie = strings.TrimSpace(cookie)
	ua = strings.TrimSpace(ua)
	s.cfMu.Lock()
	if s.memBase != baseURL {
		s.memCookie = ""
		s.memUA = ""
	}
	s.memBase = baseURL
	if cookie != "" {
		s.memCookie = cookie
	}
	if ua != "" {
		s.memUA = ua
	}
	s.lastSolveAt = time.Now()
	s.cfMu.Unlock()
}

func (s *cfSessionStore) reset() {
	s.cfMu.Lock()
	s.memBase = ""
	s.memCookie = ""
	s.memUA = ""
	s.lastSolveAt = time.Time{}
	s.cfMu.Unlock()
}

func (s *cfSessionStore) persistDB(db *store.DB, pluginID, cookie, ua string) {
	cookie = strings.TrimSpace(cookie)
	ua = strings.TrimSpace(ua)
	if db == nil || (cookie == "" && ua == "") {
		return
	}
	patch := make(map[string]any, 2)
	if cookie != "" {
		patch["cookie"] = cookie
	}
	if ua != "" {
		patch["userAgent"] = ua
	}
	_ = db.PatchPluginConfigKeys(pluginID, patch)
}

func (s *cfSessionStore) solveWithLock(ctx context.Context, db *store.DB, pluginID, solverURL, baseURL, targetURL, staleCookie string, timeout time.Duration, allowReuse bool) (*CFSolution, bool, string, string, error) {
	if allowReuse {
		s.cfMu.Lock()
		fresh := s.memBase == baseURL && !s.lastSolveAt.IsZero() && time.Since(s.lastSolveAt) < 25*time.Second && s.memCookie != "" && s.memCookie != staleCookie
		ck, ua := s.memCookie, s.memUA
		s.cfMu.Unlock()
		if fresh {
			return nil, true, ck, ua, nil
		}
	}
	if err := s.acquireSolve(ctx); err != nil {
		return nil, false, "", "", err
	}
	defer s.releaseSolve()
	if allowReuse {
		s.cfMu.Lock()
		fresh := s.memBase == baseURL && !s.lastSolveAt.IsZero() && time.Since(s.lastSolveAt) < 25*time.Second && s.memCookie != "" && s.memCookie != staleCookie
		ck, ua := s.memCookie, s.memUA
		s.cfMu.Unlock()
		if fresh {
			return nil, true, ck, ua, nil
		}
	}
	sol, err := SolveCloudflare(ctx, solverURL, targetURL, timeout)
	if err != nil {
		return nil, false, "", "", err
	}
	// Update both in-memory session and DB inside solveMu so concurrent solves cannot overwrite newer cookies.
	if sol.CookieHeader != "" || sol.UserAgent != "" {
		s.updateMemory(baseURL, sol.CookieHeader, sol.UserAgent)
		s.persistDB(db, pluginID, sol.CookieHeader, sol.UserAgent)
	}
	return sol, false, sol.CookieHeader, sol.UserAgent, nil
}

// CFSolution holds the browser-verified HTML, cookies and User-Agent returned by the solver.
type CFSolution struct {
	FinalURL     string
	Status       int
	HTML         string
	UserAgent    string
	CookieHeader string
	CookieCount  int
	HasClearance bool
}

func normalizeCFSolverURL(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", fmt.Errorf("未配置无头浏览器过盾服务地址")
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || (!strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https")) {
		return "", fmt.Errorf("过盾服务地址无效（须以 http:// 或 https:// 开头）：%s", s)
	}
	if store.IsBlockedProxyHost(u.Hostname()) {
		return "", fmt.Errorf("禁止连接云元数据或保留地址：%s", u.Hostname())
	}
	p := strings.TrimRight(u.Path, "/")
	if p == "" || (!strings.HasSuffix(p, "/v1") && !strings.Contains(p, "/v1/")) {
		u.Path = p + "/v1"
	} else {
		u.Path = p
	}
	u.RawQuery = ""
	u.Fragment = ""
	return u.String(), nil
}

// allowLoopbackCFTargetForTest is strictly for in-package httptest.NewServer unit tests;
// production always defaults to false and rejects loopback/private CF target URLs.
var allowLoopbackCFTargetForTest atomic.Bool

// SolveCloudflare calls a FlareSolverr/Byparr-compatible `/v1` endpoint to fetch targetURL.
// The request to the local/LAN solver itself is always direct (bypasses system outbound proxy).
func SolveCloudflare(ctx context.Context, solverURL, targetURL string, timeout time.Duration) (*CFSolution, error) {
	endpoint, err := normalizeCFSolverURL(solverURL)
	if err != nil {
		return nil, err
	}
	if err := validateOutboundTargetURL(targetURL); err != nil {
		return nil, fmt.Errorf("过盾目标地址非法：%w", err)
	}
	if tu, terr := url.Parse(targetURL); terr == nil && tu.Hostname() != "" {
		host := tu.Hostname()
		if ip := net.ParseIP(host); ip != nil {
			if ip.IsLoopback() && allowLoopbackCFTargetForTest.Load() {
				// Allowed solely for in-package unit tests targeting httptest.NewServer.
			} else if store.IsBlockedProxyHost(host) || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() {
				return nil, fmt.Errorf("过盾目标禁止使用内网、回环或云元数据地址：%s", host)
			}
		} else {
			ips, lerr := net.DefaultResolver.LookupIPAddr(ctx, host)
			if lerr != nil || len(ips) == 0 {
				return nil, fmt.Errorf("过盾目标域名解析失败：%s", host)
			}
			for _, ip := range ips {
				s := ip.IP.String()
				if store.IsBlockedProxyHost(s) || ip.IP.IsPrivate() || ip.IP.IsLoopback() || ip.IP.IsLinkLocalUnicast() || ip.IP.IsLinkLocalMulticast() || ip.IP.IsUnspecified() {
					return nil, fmt.Errorf("过盾目标域名解析到内网、回环或云元数据地址：%s", s)
				}
			}
		}
	}
	if timeout <= 0 {
		timeout = 65 * time.Second
	}
	maxTimeoutMs := int(timeout.Milliseconds())
	if maxTimeoutMs < 5000 {
		maxTimeoutMs = 5000
	}
	payload, err := json.Marshal(map[string]any{
		"cmd":        "request.get",
		"url":        targetURL,
		"maxTimeout": maxTimeoutMs,
	})
	if err != nil {
		return nil, err
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout+10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	// Direct transport for companion solver container on localhost/docker network,
	// while still blocking link-local / cloud metadata addresses (e.g. 169.254.169.254).
	dialer := &net.Dialer{Timeout: 8 * time.Second, KeepAlive: 15 * time.Second}
	tr := &http.Transport{
		Proxy:               nil,
		MaxIdleConns:        4,
		IdleConnTimeout:     30 * time.Second,
		TLSHandshakeTimeout: 8 * time.Second,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			if store.IsBlockedProxyHost(host) {
				return nil, fmt.Errorf("禁止连接云元数据或保留地址：%s", host)
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil {
				return nil, err
			}
			if len(ips) == 0 {
				return nil, fmt.Errorf("无法解析过盾服务地址：%s", host)
			}
			var lastErr error
			for _, ip := range ips {
				if a, ok := netip.AddrFromSlice(ip.IP); ok {
					if store.IsBlockedProxyHost(a.Unmap().String()) {
						return nil, fmt.Errorf("禁止连接链路本地或元数据地址：%s", ip.IP.String())
					}
				}
			}
			for _, ip := range ips {
				hostIP := ip.IP.String()
				if ip.Zone != "" {
					hostIP += "%" + ip.Zone
				}
				conn, derr := dialer.DialContext(ctx, network, net.JoinHostPort(hostIP, port))
				if derr == nil {
					return conn, nil
				}
				lastErr = derr
			}
			return nil, lastErr
		},
	}
	defer tr.CloseIdleConnections()
	client := &http.Client{
		Transport: tr,
		Timeout:   timeout + 10*time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("连接过盾服务失败：%w", err)
	}
	defer drainAndClose(resp.Body)
	raw, err := readLimited(resp.Body, 8<<20)
	if err != nil {
		return nil, fmt.Errorf("读取过盾响应失败：%w", err)
	}
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("过盾服务返回 HTTP %d：%s", resp.StatusCode, strings.TrimSpace(string(raw[:min(len(raw), 200)])))
	}
	var parsed struct {
		Status   string `json:"status"`
		Message  string `json:"message"`
		Solution struct {
			URL      string `json:"url"`
			Status   int    `json:"status"`
			Response string `json:"response"`
			Cookies  []struct {
				Name  string `json:"name"`
				Value string `json:"value"`
			} `json:"cookies"`
			UserAgent string `json:"userAgent"`
		} `json:"solution"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("过盾服务响应格式异常")
	}
	if !strings.EqualFold(parsed.Status, "ok") {
		msg := strings.TrimSpace(parsed.Message)
		if msg == "" {
			msg = parsed.Status
		}
		return nil, fmt.Errorf("过盾失败：%s", msg)
	}
	var ckParts []string
	seen := make(map[string]bool)
	hasClearance := false
	for _, ck := range parsed.Solution.Cookies {
		n := strings.TrimSpace(ck.Name)
		if n == "" || seen[n] {
			continue
		}
		seen[n] = true
		if strings.EqualFold(n, "cf_clearance") {
			hasClearance = true
		}
		ckParts = append(ckParts, n+"="+ck.Value)
	}
	finalURL := strings.TrimSpace(parsed.Solution.URL)
	if finalURL == "" {
		finalURL = targetURL
	}
	return &CFSolution{
		FinalURL:     finalURL,
		Status:       parsed.Solution.Status,
		HTML:         parsed.Solution.Response,
		UserAgent:    strings.TrimSpace(parsed.Solution.UserAgent),
		CookieHeader: strings.Join(ckParts, "; "),
		CookieCount:  len(ckParts),
		HasClearance: hasClearance,
	}, nil
}
