package storage

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func validateDirectURLForOrigin(ctx context.Context, rawURL, originURL string, allowPrivate bool) error {
	if allowPrivate {
		return ValidateDirectURL(ctx, rawURL, true)
	}
	originHost, isDomain := isSelfHostedOriginHostname(originURL)
	if isDomain {
		if targetHost, _ := isSelfHostedOriginHostname(rawURL); targetHost != "" && targetHost == originHost {
			return ValidateDirectURL(ctx, rawURL, true)
		}
	}
	return ValidateDirectURL(ctx, rawURL, false)
}

func safeRedirectCheckFor(allowPrivate bool) func(req *http.Request, via []*http.Request) error {
	return safeRedirectCheckForOrigin("", allowPrivate)
}

func safeRedirectCheckForOrigin(originURL string, allowPrivate bool) func(req *http.Request, via []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return fmt.Errorf("重定向次数超过安全上限（10 次）")
		}
		if len(via) > 0 && strings.EqualFold(via[len(via)-1].URL.Scheme, "https") && strings.EqualFold(req.URL.Scheme, "http") {
			return errors.New("出于安全限制，拒绝从 HTTPS 降级重定向至 HTTP")
		}
		if err := validateDirectURLForOrigin(req.Context(), req.URL.String(), originURL, allowPrivate); err != nil {
			return err
		}
		if len(via) > 0 && !sameOriginURL(via[0].URL, req.URL) {
			req.Header.Del("Authorization")
			req.Header.Del("Cookie")
		}
		return nil
	}
}

func sameOriginURL(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	return strings.EqualFold(a.Scheme, b.Scheme) && strings.EqualFold(a.Host, b.Host)
}

func isSelfHostedOriginHostname(rawURL string) (host string, isNonLiteralHost bool) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "", false
	}
	h := strings.ToLower(strings.Trim(strings.TrimSpace(strings.TrimSuffix(u.Hostname(), ".")), "[]"))
	if h == "" || store.IsBlockedProxyHost(h) {
		return "", false
	}
	if _, perr := netip.ParseAddr(h); perr == nil {
		return h, false
	}
	return h, true
}

func newStorageSafeDialContext(originURL string, allowPrivate bool) func(ctx context.Context, network, address string) (net.Conn, error) {
	originHost, isDomain := isSelfHostedOriginHostname(originURL)
	if !isDomain || allowPrivate {
		return store.NewSafeDialContext(allowPrivate)
	}
	// Admin-configured self-hosted DNS names (e.g. http://openlist:5244, http://nas.local:5005) may resolve
	// to RFC1918 private IPs for THAT exact hostname only (never 169.254.0.0/16 or metadata/reserved IPs).
	// Redirects to any other host remain strictly blocked from private/loopback targets.
	selfDial := store.NewSafeDialContext(true)
	publicDial := store.NewSafeDialContext(false)
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, _, serr := net.SplitHostPort(address)
		if serr == nil {
			norm := strings.ToLower(strings.Trim(strings.TrimSpace(strings.TrimSuffix(host, ".")), "[]"))
			if norm == originHost {
				return selfDial(ctx, network, address)
			}
		}
		return publicDial(ctx, network, address)
	}
}

func httpClientForOrigin(originURL string, timeoutSec int, allowPrivate bool) *http.Client {
	if timeoutSec <= 0 {
		timeoutSec = 30
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	tr.DialContext = newStorageSafeDialContext(originURL, allowPrivate)
	return &http.Client{
		Timeout:       time.Duration(timeoutSec) * time.Second,
		Transport:     tr,
		CheckRedirect: safeRedirectCheckForOrigin(originURL, allowPrivate),
	}
}

func httpClient(timeoutSec int) *http.Client {
	return httpClientFor(timeoutSec, false)
}

func httpClientFor(timeoutSec int, allowPrivate bool) *http.Client {
	if timeoutSec <= 0 {
		timeoutSec = 30
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	tr.DialContext = store.NewSafeDialContext(allowPrivate)
	return &http.Client{
		Timeout:       time.Duration(timeoutSec) * time.Second,
		Transport:     tr,
		CheckRedirect: safeRedirectCheckFor(allowPrivate),
	}
}

type streamTrKey struct {
	timeoutSec   int
	allowPrivate bool
}

var (
	streamTrMu    sync.Mutex
	streamTrCache = make(map[streamTrKey]*http.Transport)
)

// streamHTTPClient removes whole-request Client.Timeout while keeping native HTTP/2 enabled so
// cloud CDN downloads are not aborted mid-body and work reliably with HTTP/2-capable edge nodes.
// Transports are pooled by (timeoutSec, allowPrivate) to prevent cross-policy SSRF reuse.
func streamHTTPClientFor(timeoutSec int, allowPrivate bool) *http.Client {
	if timeoutSec <= 0 {
		timeoutSec = 30
	}
	key := streamTrKey{timeoutSec: timeoutSec, allowPrivate: allowPrivate}
	streamTrMu.Lock()
	tr, ok := streamTrCache[key]
	if !ok {
		tr = http.DefaultTransport.(*http.Transport).Clone()
		tr.Proxy = nil
		tr.DialContext = store.NewSafeDialContext(allowPrivate)
		tr.TLSHandshakeTimeout = 15 * time.Second
		tr.ResponseHeaderTimeout = time.Duration(timeoutSec) * time.Second
		streamTrCache[key] = tr
	}
	streamTrMu.Unlock()
	return &http.Client{Transport: tr, CheckRedirect: safeRedirectCheckFor(allowPrivate)}
}

func streamHTTPClientForOrigin(originURL string, timeoutSec int, allowPrivate bool) *http.Client {
	if _, isDomain := isSelfHostedOriginHostname(originURL); !isDomain || allowPrivate {
		return streamHTTPClientFor(timeoutSec, allowPrivate)
	}
	if timeoutSec <= 0 {
		timeoutSec = 30
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	tr.DialContext = newStorageSafeDialContext(originURL, allowPrivate)
	tr.TLSHandshakeTimeout = 15 * time.Second
	tr.ResponseHeaderTimeout = time.Duration(timeoutSec) * time.Second
	return &http.Client{Transport: tr, CheckRedirect: safeRedirectCheckForOrigin(originURL, allowPrivate)}
}

func streamHTTPClient(timeoutSec int) *http.Client {
	return streamHTTPClientFor(timeoutSec, false)
}

func isPrivateOrLoopbackHost(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	host := strings.TrimSpace(u.Hostname())
	if store.IsLoopbackHost(host) {
		return true
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		addr = addr.Unmap()
		// Strictly exclude 169.254.0.0/16 (IsLinkLocalUnicast) so cloud metadata endpoints are never allowed.
		return addr.IsLoopback() || addr.IsPrivate()
	}
	return false
}

func randomTempName(prefix string) string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return prefix + hex.EncodeToString(b[:]) + ".tmp"
}

// ValidateRemotePath rejects path traversal segments ("..") and optionally root paths.
func ValidateRemotePath(rel string, allowRoot bool) (string, error) {
	norm := strings.ReplaceAll(strings.TrimSpace(rel), "\\", "/")
	for _, seg := range strings.Split(norm, "/") {
		if seg == ".." {
			return "", fmt.Errorf("安全保护：路径包含非法上级引用（..）：%s", rel)
		}
	}
	cleaned := path.Clean("/" + strings.TrimPrefix(norm, "/"))
	if !allowRoot && (cleaned == "/" || cleaned == "" || cleaned == ".") {
		return "", fmt.Errorf("安全保护：禁止操作存储根目录")
	}
	return cleaned, nil
}

func joinRemote(root, rel string) string {
	norm := strings.ReplaceAll(rel, "\\", "/")
	segs := make([]string, 0)
	for _, s := range strings.Split(norm, "/") {
		if s == "" || s == "." || s == ".." {
			continue
		}
		segs = append(segs, s)
	}
	r := "/" + strings.Trim(strings.ReplaceAll(root, "\\", "/"), "/")
	p := "/" + strings.Join(segs, "/")
	if r == "/" {
		return p
	}
	if p == "/" {
		return r
	}
	joined := path.Clean(r + p)
	if joined != r && !strings.HasPrefix(joined, r+"/") {
		return r
	}
	return joined
}

/* ---------------- OpenList Driver (with username/password login & 401 refresh) ---------------- */

type OpenListDriver struct {
	base         string
	username     string
	password     string
	mu           sync.Mutex
	loginMu      sync.Mutex
	token        string
	publicURL    string
	root         string
	client       *http.Client
	streamClient *http.Client
}

func sanitizeNetErr(err error) error {
	if err == nil {
		return nil
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		clean := ue.URL
		if parsed, perr := url.Parse(ue.URL); perr == nil {
			if parsed.User != nil {
				parsed.User = url.User("<redacted>")
			}
			hadQuery := parsed.RawQuery != ""
			parsed.RawQuery = ""
			clean = parsed.String()
			if hadQuery {
				clean += "?<redacted>"
			}
		}
		return fmt.Errorf("%s %q: %v", ue.Op, clean, ue.Err)
	}
	return err
}

func NewOpenListDriver(cfg store.StorageConfig) *OpenListDriver {
	base := strings.TrimRight(cfg.Host, "/")
	allowPrivate := isPrivateOrLoopbackHost(base)
	return &OpenListDriver{
		base:         base,
		username:     cfg.Username,
		password:     cfg.Password,
		token:        cfg.Token,
		publicURL:    strings.TrimRight(cfg.PublicURL, "/"),
		root:         cfg.RootPath,
		client:       httpClientForOrigin(base, cfg.TimeoutSec, allowPrivate),
		streamClient: streamHTTPClientForOrigin(base, cfg.TimeoutSec, allowPrivate),
	}
}

func (o *OpenListDriver) Type() string { return "openlist" }

func (o *OpenListDriver) login(ctx context.Context, failedTok string) (string, error) {
	if o.username == "" || o.password == "" {
		return "", fmt.Errorf("OpenList 未配置访问令牌或用户名/密码")
	}
	o.loginMu.Lock()
	defer o.loginMu.Unlock()
	// Double-check after acquiring login lock so concurrent 401s share one refresh.
	o.mu.Lock()
	curTok := o.token
	o.mu.Unlock()
	if curTok != "" && curTok != failedTok {
		return curTok, nil
	}
	raw, _ := json.Marshal(map[string]string{"username": o.username, "password": o.password})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.base+"/api/auth/login", bytes.NewReader(raw))
	if err != nil {
		return "", sanitizeNetErr(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := o.client.Do(req)
	if err != nil {
		return "", sanitizeNetErr(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("OpenList 登录失败（HTTP %d）", resp.StatusCode)
	}
	var out struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			Token string `json:"token"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return "", err
	}
	if out.Code != 200 || out.Data.Token == "" {
		return "", fmt.Errorf("OpenList 登录失败（错误码 %d）：%s", out.Code, out.Message)
	}
	o.mu.Lock()
	o.token = out.Data.Token
	o.mu.Unlock()
	return out.Data.Token, nil
}

func (o *OpenListDriver) getToken(ctx context.Context) (string, error) {
	o.mu.Lock()
	tok := o.token
	hasCreds := o.username != "" && o.password != ""
	o.mu.Unlock()
	if tok != "" {
		return tok, nil
	}
	if hasCreds {
		return o.login(ctx, "")
	}
	return "", nil
}

func isTransientOpenListHTTP(status int) bool {
	return status == http.StatusTooManyRequests ||
		status == http.StatusBadGateway ||
		status == http.StatusServiceUnavailable ||
		status == http.StatusGatewayTimeout
}

func isTransientOpenListBiz(code int, msg string) bool {
	if code == http.StatusTooManyRequests {
		return true
	}
	low := strings.ToLower(msg)
	return strings.Contains(low, "too many requests") ||
		strings.Contains(low, "rate limit") ||
		strings.Contains(low, "frequen")
}

func waitBackoffCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (o *OpenListDriver) postJSON(ctx context.Context, endpoint string, body any, out any) error {
	return o.postJSONOpts(ctx, endpoint, body, out, true)
}

func (o *OpenListDriver) postJSONOpts(ctx context.Context, endpoint string, body any, out any, idempotent bool) error {
	tok, err := o.getToken(ctx)
	if err != nil {
		return err
	}
	raw, _ := json.Marshal(body)
	backoffs := []time.Duration{400 * time.Millisecond, 1200 * time.Millisecond}
	refreshed := false
	retries := 0
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.base+endpoint, bytes.NewReader(raw))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		if tok != "" {
			// OpenList expects the raw token without Bearer prefix.
			req.Header.Set("Authorization", tok)
		}
		resp, err := o.client.Do(req)
		if err != nil {
			if idempotent && ctx.Err() == nil && retries < len(backoffs) {
				wait := backoffs[retries]
				retries++
				if werr := waitBackoffCtx(ctx, wait); werr != nil {
					return sanitizeNetErr(werr)
				}
				continue
			}
			return sanitizeNetErr(err)
		}
		data, rerr := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		_ = resp.Body.Close()
		if rerr != nil {
			return rerr
		}
		var probe struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		}
		parsedProbe := len(data) > 0 && json.Unmarshal(data, &probe) == nil
		needRefresh := resp.StatusCode == http.StatusUnauthorized || (parsedProbe && probe.Code == 401)
		if needRefresh && !refreshed && o.username != "" && o.password != "" {
			newTok, lerr := o.login(ctx, tok)
			if lerr != nil {
				return fmt.Errorf("OpenList 令牌已失效且自动重新登录失败：%w", lerr)
			}
			tok = newTok
			refreshed = true
			continue
		}
		if idempotent && (isTransientOpenListHTTP(resp.StatusCode) || (parsedProbe && isTransientOpenListBiz(probe.Code, probe.Message))) && retries < len(backoffs) {
			wait := backoffs[retries]
			retries++
			if werr := waitBackoffCtx(ctx, wait); werr != nil {
				return sanitizeNetErr(werr)
			}
			continue
		}
		if resp.StatusCode >= 400 {
			return fmt.Errorf("OpenList 请求失败（HTTP %d），请检查服务地址或访问令牌", resp.StatusCode)
		}
		if out != nil {
			return json.Unmarshal(data, out)
		}
		if code, _, verr := validateOpenListJSONResponse(data); verr != nil {
			if code == 401 {
				o.mu.Lock()
				if o.token == tok {
					o.token = ""
				}
				o.mu.Unlock()
			}
			return verr
		}
		return nil
	}
}

func validateOpenListJSONResponse(raw []byte) (int, string, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return 0, "", errors.New("OpenList 返回空响应体")
	}
	var env struct {
		Code    *int   `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return 0, "", errors.New("OpenList 返回非 JSON 响应（可能被网关或错误页拦截）")
	}
	if env.Code == nil {
		return 0, "", errors.New("OpenList 响应缺少 code 状态字段")
	}
	if *env.Code != 200 {
		return *env.Code, env.Message, fmt.Errorf("OpenList 操作失败（错误码 %d）：%s", *env.Code, env.Message)
	}
	return *env.Code, env.Message, nil
}

func (o *OpenListDriver) Ping(ctx context.Context) (int64, error) {
	start := time.Now()
	_, err := o.List(ctx, "/")
	return maxInt64(1, time.Since(start).Milliseconds()), err
}

func (o *OpenListDriver) List(ctx context.Context, relPath string) ([]Entry, error) {
	full := joinRemote(o.root, relPath)
	const perPage = 200
	out := make([]Entry, 0)
	seenKeys := make(map[string]bool)
	for page := 1; page <= 50; page++ {
		var resp struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
			Data    struct {
				Total   int `json:"total"`
				Content []struct {
					ID       string            `json:"id"`
					Name     string            `json:"name"`
					Size     int64             `json:"size"`
					IsDir    bool              `json:"is_dir"`
					Modified string            `json:"modified"`
					Thumb    string            `json:"thumb"`
					HashInfo map[string]string `json:"hash_info"`
				} `json:"content"`
			} `json:"data"`
		}
		if err := o.postJSON(ctx, "/api/fs/list", map[string]any{"path": full, "page": page, "per_page": perPage, "refresh": false}, &resp); err != nil {
			return nil, err
		}
		if resp.Code != 200 {
			if resp.Code == 404 || strings.Contains(strings.ToLower(resp.Message), "not found") {
				return nil, fmt.Errorf("openlist list not found (code=%d): %w", resp.Code, os.ErrNotExist)
			}
			return nil, fmt.Errorf("openlist error %d: %s", resp.Code, resp.Message)
		}
		added := 0
		for _, it := range resp.Data.Content {
			if it.Name == "" || it.Name == "." || it.Name == ".." || strings.ContainsAny(it.Name, "/\\") {
				continue
			}
			key := it.ID + "|" + it.Name + "|" + fmt.Sprintf("%t", it.IsDir)
			if seenKeys[key] {
				continue
			}
			seenKeys[key] = true
			added++
			child := path.Clean(strings.TrimSuffix(relPath, "/") + "/" + it.Name)
			hVal, hAlg := pickOpenListHash(it.HashInfo)
			out = append(out, Entry{
				ID:       "ol_" + it.Name,
				FileID:   it.ID,
				Name:     it.Name,
				Path:     child,
				IsDir:    it.IsDir,
				SizeByte: it.Size,
				Size:     store.FormatBytes(it.Size),
				Mtime:    it.Modified,
				MtimeNs:  parseAnyTimeNs(it.Modified),
				ThumbURL: strings.TrimSpace(it.Thumb),
				Hash:     hVal,
				HashAlg:  hAlg,
				Kind:     DetectKind(it.Name, it.IsDir),
			})
		}
		if len(resp.Data.Content) == 0 {
			if resp.Data.Total > 0 && len(out) < resp.Data.Total {
				return nil, fmt.Errorf("OpenList 目录分页提前结束（已获取 %d/%d），为防漏项已中止扫描", len(out), resp.Data.Total)
			}
			break
		}
		if page > 1 && added == 0 {
			if resp.Data.Total > 0 && len(out) < resp.Data.Total {
				return nil, fmt.Errorf("OpenList 目录分页重复停滞（已获取 %d/%d），为防漏项已中止扫描", len(out), resp.Data.Total)
			}
			return nil, errors.New("OpenList 目录分页返回重复条目，为防漏项已中止扫描")
		}
		if resp.Data.Total > 0 {
			if len(out) >= resp.Data.Total {
				break
			}
		} else if len(resp.Data.Content) < perPage {
			break
		}
		if page == 50 {
			return nil, fmt.Errorf("OpenList 目录条目过多（超过 %d 页），为防漏项已中止扫描", 50)
		}
	}
	return out, nil
}

func (o *OpenListDriver) Mkdir(ctx context.Context, relPath string) error {
	cleanRel, err := ValidateRemotePath(relPath, false)
	if err != nil {
		return err
	}
	return o.postJSON(ctx, "/api/fs/mkdir", map[string]any{"path": joinRemote(o.root, cleanRel)}, nil)
}

func (o *OpenListDriver) Rename(ctx context.Context, relPath, newName string) error {
	if err := ValidateSafeFilename(newName); err != nil {
		return err
	}
	cleanRel, err := ValidateRemotePath(relPath, false)
	if err != nil {
		return err
	}
	return o.postJSONOpts(ctx, "/api/fs/rename", map[string]any{"path": joinRemote(o.root, cleanRel), "name": newName}, nil, false)
}

func (o *OpenListDriver) Move(ctx context.Context, srcRel, dstDirRel string) error {
	cleanSrc, err := ValidateRemotePath(srcRel, false)
	if err != nil {
		return err
	}
	cleanDst, err := ValidateRemotePath(dstDirRel, true)
	if err != nil {
		return err
	}
	if cleanDst == cleanSrc || strings.HasPrefix(cleanDst, cleanSrc+"/") {
		return fmt.Errorf("不能将目录移动到自身或其子目录内")
	}
	return o.postJSONOpts(ctx, "/api/fs/move", map[string]any{
		"src_dir": path.Dir(joinRemote(o.root, cleanSrc)),
		"dst_dir": joinRemote(o.root, cleanDst),
		"names":   []string{path.Base(cleanSrc)},
	}, nil, false)
}

func (o *OpenListDriver) Remove(ctx context.Context, relPaths []string) error {
	if err := ValidateRemovePaths(relPaths); err != nil {
		return err
	}
	groups := make(map[string][]string)
	for _, rp := range relPaths {
		full := joinRemote(o.root, rp)
		dir := path.Dir(full)
		groups[dir] = append(groups[dir], path.Base(full))
	}
	for dir, names := range groups {
		if err := o.postJSONOpts(ctx, "/api/fs/remove", map[string]any{"dir": dir, "names": names}, nil, false); err != nil {
			return err
		}
	}
	return nil
}

func pickOpenListHash(hashInfo map[string]string) (string, string) {
	if len(hashInfo) == 0 {
		return "", ""
	}
	norm := make(map[string]string, len(hashInfo))
	for k, v := range hashInfo {
		tv := strings.TrimSpace(v)
		if tv != "" {
			norm[strings.ToLower(strings.TrimSpace(k))] = tv
		}
	}
	for _, alg := range []string{"sha256", "sha1", "md5"} {
		if v := norm[alg]; v != "" {
			return v, alg
		}
	}
	return "", ""
}

func cleanStrongETag(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || strings.HasPrefix(s, "W/") || strings.HasPrefix(s, "w/") {
		return ""
	}
	return strings.Trim(s, `"`)
}

func (o *OpenListDriver) Stat(ctx context.Context, relPath string) (Entry, error) {
	var resp struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			ID       string            `json:"id"`
			Name     string            `json:"name"`
			Size     int64             `json:"size"`
			IsDir    bool              `json:"is_dir"`
			Modified string            `json:"modified"`
			Thumb    string            `json:"thumb"`
			RawURL   string            `json:"raw_url"`
			HashInfo map[string]string `json:"hash_info"`
		} `json:"data"`
	}
	if err := o.postJSON(ctx, "/api/fs/get", map[string]any{"path": joinRemote(o.root, relPath)}, &resp); err != nil {
		return Entry{}, err
	}
	if resp.Code != 200 {
		if resp.Code == 404 || strings.Contains(strings.ToLower(resp.Message), "not found") {
			return Entry{}, fmt.Errorf("openlist stat object not found (code=%d): %w", resp.Code, os.ErrNotExist)
		}
		return Entry{}, fmt.Errorf("openlist stat code %d: %s", resp.Code, resp.Message)
	}
	hVal, hAlg := pickOpenListHash(resp.Data.HashInfo)
	return Entry{
		FileID:   resp.Data.ID,
		Name:     resp.Data.Name,
		Path:     relPath,
		IsDir:    resp.Data.IsDir,
		SizeByte: resp.Data.Size,
		Size:     store.FormatBytes(resp.Data.Size),
		Mtime:    resp.Data.Modified,
		MtimeNs:  parseAnyTimeNs(resp.Data.Modified),
		ThumbURL: strings.TrimSpace(resp.Data.Thumb),
		Hash:     hVal,
		HashAlg:  hAlg,
		Kind:     DetectKind(resp.Data.Name, resp.Data.IsDir),
	}, nil
}

// RefreshDir forces OpenList to bypass cache and refresh the remote directory listing.
func (o *OpenListDriver) RefreshDir(ctx context.Context, relPath string) error {
	full := joinRemote(o.root, relPath)
	return o.postJSON(ctx, "/api/fs/list", map[string]any{"path": full, "page": 1, "per_page": 20, "refresh": true}, nil)
}

// DirectLinkURL builds the raw OpenList /d/... download URL for direct STRM mode.
func (o *OpenListDriver) DirectLinkURL(relPath string) string {
	base := o.base
	if o.publicURL != "" {
		base = o.publicURL
	}
	full := joinRemote(o.root, relPath)
	segs := strings.Split(full, "/")
	for i, s := range segs {
		segs[i] = escapeStrictPathSeg(s)
	}
	return base + "/d" + strings.Join(segs, "/")
}

func escapeStrictPathSeg(s string) string {
	esc := url.PathEscape(s)
	return strings.NewReplacer("&", "%26", "+", "%2B", "=", "%3D", ";", "%3B", ",", "%2C").Replace(esc)
}

func (o *OpenListDriver) OpenRead(ctx context.Context, relPath string) (io.ReadCloser, int64, error) {
	u, _, err := o.ResolveDirectURL(ctx, relPath, "")
	if err != nil {
		return nil, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", "Cirro/2.0 (SmartStrm-Compatible)")
	client := &http.Client{
		Transport:     o.streamClient.Transport,
		CheckRedirect: safeRedirectCheckForOrigin(o.base, isPrivateOrLoopbackHost(o.base)),
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, sanitizeNetErr(err)
	}
	if resp.StatusCode >= 400 {
		_ = resp.Body.Close()
		return nil, 0, fmt.Errorf("openlist read HTTP %d", resp.StatusCode)
	}
	return resp.Body, resp.ContentLength, nil
}

func matchesWritePrecondition(cur Entry, p WritePrecondition) bool {
	if !p.ExpectTargetVersion {
		return true
	}
	if p.ExpectedFileID != "" && cur.FileID != p.ExpectedFileID {
		return false
	}
	if p.ExpectedSize >= 0 && cur.SizeByte != p.ExpectedSize {
		return false
	}
	if p.ExpectedMtimeNs > 0 && cur.MtimeNs != p.ExpectedMtimeNs {
		return false
	}
	if p.ExpectedHash != "" && !strings.EqualFold(cur.Hash, p.ExpectedHash) {
		return false
	}
	return true
}

func (o *OpenListDriver) WriteStream(ctx context.Context, relPath string, size int64, r io.Reader, overwrite bool) (Entry, error) {
	return o.WriteStreamConditional(ctx, relPath, size, r, overwrite, WritePrecondition{})
}

func (o *OpenListDriver) WriteStreamConditional(ctx context.Context, relPath string, size int64, r io.Reader, overwrite bool, precond WritePrecondition) (Entry, error) {
	cleanRel, err := ValidateRemotePath(relPath, false)
	if err != nil {
		return Entry{}, err
	}
	existing, serr := o.Stat(ctx, cleanRel)
	if serr != nil && !errors.Is(serr, os.ErrNotExist) {
		return Entry{}, serr
	}
	targetExisted := serr == nil
	if targetExisted {
		if existing.IsDir {
			return Entry{}, fmt.Errorf("目标路径是目录，拒绝覆盖写入：%s", cleanRel)
		}
		if !overwrite {
			return existing, ErrAlreadyExists
		}
		if precond.ExpectTargetVersion && !matchesWritePrecondition(existing, precond) {
			return existing, ErrPreconditionFailed
		}
	}
	tok, err := o.getToken(ctx)
	if err != nil {
		return Entry{}, err
	}
	// Upload to a unique temp filename in the same directory so failed uploads
	// NEVER delete or truncate a concurrent writer's or existing intact final file.
	tmpName := randomTempName(".cirro-up-")
	tmpRel := path.Clean(path.Join(path.Dir(cleanRel), tmpName))
	tmpFull := joinRemote(o.root, tmpRel)
	cleanupPath := func(p string) {
		cctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = o.Remove(cctx, []string{p})
	}
	cleanupTmp := func() { cleanupPath(tmpRel) }
	sr := newStrictSizeReader(r, size)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, o.base+"/api/fs/put", sr)
	if err != nil {
		return Entry{}, err
	}
	if size >= 0 {
		req.ContentLength = size
	}
	req.Header.Set("File-Path", url.PathEscape(tmpFull))
	if tok != "" {
		req.Header.Set("Authorization", tok)
	}
	resp, err := o.streamClient.Do(req)
	if err != nil {
		cleanupTmp()
		if se := sr.ShortErr(); se != nil {
			return Entry{}, se
		}
		return Entry{}, sanitizeNetErr(err)
	}
	defer resp.Body.Close()
	if se := sr.ShortErr(); se != nil {
		cleanupTmp()
		return Entry{}, se
	}
	if resp.StatusCode == http.StatusUnauthorized {
		cleanupTmp()
		o.mu.Lock()
		if o.token == tok {
			o.token = ""
		}
		o.mu.Unlock()
		return Entry{}, fmt.Errorf("OpenList 令牌已失效（HTTP 401）")
	}
	if resp.StatusCode >= 400 {
		cleanupTmp()
		return Entry{}, fmt.Errorf("OpenList 上传失败（HTTP %d）", resp.StatusCode)
	}
	raw, rerr := io.ReadAll(io.LimitReader(resp.Body, 8192))
	if rerr != nil {
		cleanupTmp()
		return Entry{}, fmt.Errorf("OpenList 读取上传响应失败：%w", rerr)
	}
	if code, _, verr := validateOpenListJSONResponse(raw); verr != nil {
		cleanupTmp()
		if code == 401 {
			o.mu.Lock()
			if o.token == tok {
				o.token = ""
			}
			o.mu.Unlock()
		}
		return Entry{}, verr
	}
	written := sr.Written()
	if eerr := sr.CheckExactEOF(); eerr != nil {
		cleanupTmp()
		return Entry{}, eerr
	}
	// Step A: Verify uploaded temp object BEFORE touching any existing final target.
	tmpSt, tmpErr := o.Stat(ctx, tmpRel)
	if tmpErr != nil && !errors.Is(tmpErr, os.ErrNotExist) {
		cleanupTmp()
		return Entry{}, fmt.Errorf("OpenList 校验临时对象失败：%w", tmpErr)
	}
	if tmpErr == nil {
		if tmpSt.IsDir || tmpSt.SizeByte != written {
			cleanupTmp()
			return Entry{}, fmt.Errorf("%w: OpenList 临时对象大小不符（预期 %d，实际 %d）", ErrShortWrite, written, tmpSt.SizeByte)
		}
		if precond.VerifyContent != nil {
			if verr := precond.VerifyContent(tmpSt); verr != nil {
				cleanupTmp()
				return Entry{}, verr
			}
		}
	}
	// Step B: Re-verify target version right before backing up on conditional overwrites.
	if precond.ExpectTargetVersion {
		cur, cerr := o.Stat(ctx, cleanRel)
		if cerr != nil {
			cleanupTmp()
			if errors.Is(cerr, os.ErrNotExist) && !targetExisted {
				// Target still absent, proceed.
			} else if errors.Is(cerr, os.ErrNotExist) {
				return Entry{}, ErrPreconditionFailed
			} else {
				return Entry{}, fmt.Errorf("OpenList 条件覆盖复核目标状态失败：%w", cerr)
			}
		} else {
			if !targetExisted || cur.IsDir || !matchesWritePrecondition(cur, precond) {
				cleanupTmp()
				return Entry{}, ErrPreconditionFailed
			}
		}
	}
	targetName := path.Base(cleanRel)
	var finalSt Entry
	haveFinalSt := false
	if overwrite && targetExisted {
		// Step C: Conservative 3-step replacement. NEVER delete backup until final object is verified intact.
		bakName := randomTempName(".cirro-bak-")
		bakRel := path.Clean(path.Join(path.Dir(cleanRel), bakName))
		if berr := o.Rename(ctx, cleanRel, bakName); berr != nil {
			cleanupTmp()
			return Entry{}, fmt.Errorf("OpenList 覆盖前备份原文件失败：%w", berr)
		}
		restoreBackup := func() error {
			rctx, rcancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer rcancel()
			return o.Rename(rctx, bakRel, targetName)
		}
		if rerr := o.Rename(ctx, tmpRel, targetName); rerr != nil {
			if restErr := restoreBackup(); restErr != nil {
				cleanupTmp()
				return Entry{}, fmt.Errorf("OpenList 提交新文件失败且还原备份失败（备份保留于 %s）：%w", bakRel, rerr)
			}
			cleanupTmp()
			return Entry{}, fmt.Errorf("OpenList 提交新文件失败（已还原原文件）：%w", rerr)
		}
		// Verify final path BEFORE deleting backup.
		vSt, vErr := o.Stat(ctx, cleanRel)
		var verifyErr error
		if vErr != nil {
			verifyErr = fmt.Errorf("OpenList 提交后核验最终文件失败：%w", vErr)
		} else if vSt.IsDir || vSt.SizeByte != written {
			verifyErr = fmt.Errorf("%w: OpenList 最终文件大小不符（预期 %d，实际 %d）", ErrShortWrite, written, vSt.SizeByte)
		} else if precond.VerifyContent != nil {
			verifyErr = precond.VerifyContent(vSt)
		}
		if verifyErr != nil {
			// Move aside corrupted final file if present, then restore intact backup.
			badRel := ""
			if vErr == nil {
				badName := randomTempName(".cirro-bad-")
				badRel = path.Clean(path.Join(path.Dir(cleanRel), badName))
				mctx, mcancel := context.WithTimeout(context.Background(), 10*time.Second)
				if merr := o.Rename(mctx, cleanRel, badName); merr != nil {
					mcancel()
					return Entry{}, fmt.Errorf("%w（旧备份保留于 %s，移走异常新文件失败：%v）", verifyErr, bakRel, merr)
				}
				mcancel()
			}
			if restErr := restoreBackup(); restErr != nil {
				return Entry{}, fmt.Errorf("%w（旧备份保留于 %s，自动还原失败：%v）", verifyErr, bakRel, restErr)
			}
			if badRel != "" {
				cleanupPath(badRel)
			}
			return Entry{}, fmt.Errorf("%w（已安全还原旧备份）", verifyErr)
		}
		finalSt = vSt
		haveFinalSt = true
		cleanupPath(bakRel)
	} else {
		if rerr := o.Rename(ctx, tmpRel, targetName); rerr != nil {
			cleanupTmp()
			msg := strings.ToLower(rerr.Error())
			if !overwrite && (strings.Contains(msg, "exist") || strings.Contains(msg, "already") || strings.Contains(msg, "409") || strings.Contains(msg, "已存在")) {
				ex, _ := o.Stat(ctx, cleanRel)
				return ex, ErrAlreadyExists
			}
			return Entry{}, fmt.Errorf("OpenList 提交临时文件失败：%w", rerr)
		}
		vSt, vErr := o.Stat(ctx, cleanRel)
		if vErr != nil {
			return Entry{}, fmt.Errorf("OpenList 提交后核验最终文件失败：%w", vErr)
		}
		if vSt.IsDir || vSt.SizeByte != written {
			return Entry{}, fmt.Errorf("%w: OpenList 最终文件大小不符（预期 %d，实际 %d）", ErrShortWrite, written, vSt.SizeByte)
		}
		if precond.VerifyContent != nil {
			if verr := precond.VerifyContent(vSt); verr != nil {
				return Entry{}, verr
			}
		}
		finalSt = vSt
		haveFinalSt = true
	}
	ent := Entry{Name: targetName, Path: cleanRel, SizeByte: written, Size: store.FormatBytes(written), Kind: DetectKind(targetName, false)}
	if haveFinalSt && !finalSt.IsDir {
		if finalSt.FileID != "" {
			ent.FileID = finalSt.FileID
		}
		if finalSt.Hash != "" {
			ent.Hash = finalSt.Hash
			ent.HashAlg = finalSt.HashAlg
		}
		if finalSt.MtimeNs > 0 {
			ent.Mtime = finalSt.Mtime
			ent.MtimeNs = finalSt.MtimeNs
		}
	}
	return ent, nil
}

func (o *OpenListDriver) ResolveDirectURL(ctx context.Context, relPath, fileID string) (string, time.Duration, error) {
	var resp struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			RawURL string `json:"raw_url"`
		} `json:"data"`
	}
	if err := o.postJSON(ctx, "/api/fs/get", map[string]any{"path": joinRemote(o.root, relPath)}, &resp); err != nil {
		return "", 0, err
	}
	if resp.Code != 200 || resp.Data.RawURL == "" {
		if resp.Code == 404 || strings.Contains(strings.ToLower(resp.Message), "not found") {
			return "", 0, fmt.Errorf("openlist object not found (code=%d): %w", resp.Code, os.ErrNotExist)
		}
		return "", 0, fmt.Errorf("openlist direct url unavailable (code=%d): %s", resp.Code, resp.Message)
	}
	allowLocal := isPrivateOrLoopbackHost(o.base)
	if verr := validateDirectURLForOrigin(ctx, resp.Data.RawURL, o.base, allowLocal); verr != nil {
		return "", 0, verr
	}
	return resp.Data.RawURL, 10 * time.Minute, nil
}

/* ---------------- WebDAV Driver ---------------- */

type WebDAVDriver struct {
	base         string
	basePath     string
	user         string
	pass         string
	root         string
	strmMode        string // proxy | direct
	allowDirectAuth bool
	client          *http.Client
	streamClient    *http.Client
}

func NewWebDAVDriver(cfg store.StorageConfig) *WebDAVDriver {
	mode := cfgExtraStr(cfg, "strm_mode", "proxy")
	if mode != "direct" {
		mode = "proxy"
	}
	base := strings.TrimRight(cfg.Host, "/")
	basePath := ""
	if u, err := url.Parse(base); err == nil {
		basePath = strings.TrimSuffix(u.Path, "/")
	}
	allowPrivate := isPrivateOrLoopbackHost(base)
	return &WebDAVDriver{
		base:            base,
		basePath:        basePath,
		user:            cfg.Username,
		pass:            cfg.Password,
		root:            cfg.RootPath,
		strmMode:        mode,
		allowDirectAuth: func() bool {
			if cfg.Extra == nil {
				return false
			}
			if v, ok := cfg.Extra["allow_direct_auth"].(bool); ok {
				return v
			}
			if s, ok := cfg.Extra["allow_direct_auth"].(string); ok {
				return strings.EqualFold(strings.TrimSpace(s), "true") || strings.TrimSpace(s) == "1"
			}
			return false
		}(),
		client:          httpClientForOrigin(base, cfg.TimeoutSec, allowPrivate),
		streamClient:    streamHTTPClientForOrigin(base, cfg.TimeoutSec, allowPrivate),
	}
}

func (w *WebDAVDriver) Type() string { return "webdav" }

func (w *WebDAVDriver) reqURL(rel string) string {
	full := joinRemote(w.root, rel)
	segs := strings.Split(full, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return w.base + strings.Join(segs, "/")
}

func (w *WebDAVDriver) do(ctx context.Context, method, rel string, body io.Reader, hdr map[string]string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, w.reqURL(rel), body)
	if err != nil {
		return nil, err
	}
	if w.user != "" || w.pass != "" {
		req.SetBasicAuth(w.user, w.pass)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := w.client.Do(req)
	if err != nil {
		return nil, sanitizeNetErr(err)
	}
	return resp, nil
}

func (w *WebDAVDriver) Ping(ctx context.Context) (int64, error) {
	start := time.Now()
	_, err := w.List(ctx, "/")
	return maxInt64(1, time.Since(start).Milliseconds()), err
}

const (
	maxWebDAVListEntries = 20000
	maxWebDAVXMLBytes    = 64 << 20
)

type davProp struct {
	DisplayName   string `xml:"displayname"`
	ContentLength int64  `xml:"getcontentlength"`
	LastModified  string `xml:"getlastmodified"`
	ETag          string `xml:"getetag"`
	ResourceType  struct {
		Collection *struct{} `xml:"collection"`
	} `xml:"resourcetype"`
}

type davPropstat struct {
	Status string  `xml:"status"`
	Prop   davProp `xml:"prop"`
}

type davResponse struct {
	Href      string        `xml:"href"`
	Propstats []davPropstat `xml:"propstat"`
}

func chooseOKProp(propstats []davPropstat) *davProp {
	for i := range propstats {
		st := strings.TrimSpace(propstats[i].Status)
		if st == "" || strings.Contains(st, " 200 ") || strings.HasSuffix(st, " 200") {
			return &propstats[i].Prop
		}
	}
	return nil
}

func (w *WebDAVDriver) List(ctx context.Context, relPath string) ([]Entry, error) {
	resp, err := w.do(ctx, "PROPFIND", relPath, nil, map[string]string{"Depth": "1"})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("WebDAV 目录不存在（HTTP 404）: %w", os.ErrNotExist)
	}
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("WebDAV 读取目录失败（HTTP %d，请检查地址与账号密码）", resp.StatusCode)
	}
	out := make([]Entry, 0)
	baseFull := strings.TrimSuffix(path.Clean(w.basePath+joinRemote(w.root, relPath)), "/")
	if baseFull == "" {
		baseFull = "/"
	}
	lr := &io.LimitedReader{R: resp.Body, N: maxWebDAVXMLBytes + 1}
	dec := xml.NewDecoder(lr)
	sawMultistatus := false
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("WebDAV 返回数据格式异常：%w", err)
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		if strings.EqualFold(se.Name.Local, "multistatus") {
			sawMultistatus = true
			continue
		}
		if !strings.EqualFold(se.Name.Local, "response") {
			continue
		}
		var r davResponse
		if err := dec.DecodeElement(&r, &se); err != nil {
			return nil, fmt.Errorf("WebDAV 返回数据格式异常：%w", err)
		}
		uHref := r.Href
		if parsed, perr := url.Parse(r.Href); perr == nil {
			uHref = parsed.Path
		} else if unesc, uerr := url.PathUnescape(uHref); uerr == nil {
			uHref = unesc
		}
		normHref := strings.TrimSuffix(path.Clean("/"+strings.TrimPrefix(uHref, "/")), "/")
		if normHref == "" {
			normHref = "/"
		}
		if normHref == baseFull {
			continue
		}
		if baseFull != "/" && !strings.HasPrefix(normHref, baseFull+"/") {
			continue
		}
		chosen := chooseOKProp(r.Propstats)
		if chosen == nil {
			continue
		}
		// Prefer canonical href basename to avoid displayname path pollution/traversal.
		name := path.Base(normHref)
		if name == "" || name == "." || name == "/" || strings.ContainsAny(name, "/\\") {
			name = chosen.DisplayName
		}
		if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\") {
			continue
		}
		isDir := chosen.ResourceType.Collection != nil
		size := chosen.ContentLength
		if size < 0 {
			size = 0
		}
		child := path.Clean(strings.TrimSuffix(relPath, "/") + "/" + name)
		if len(out) >= maxWebDAVListEntries {
			return nil, fmt.Errorf("WebDAV 目录条目超过上限 %d，为防误删已中止扫描", maxWebDAVListEntries)
		}
		et := cleanStrongETag(chosen.ETag)
		hAlg := ""
		if et != "" {
			hAlg = "etag"
		}
		out = append(out, Entry{
			ID:       "wd_" + name,
			Name:     name,
			Path:     child,
			IsDir:    isDir,
			SizeByte: size,
			Size:     store.FormatBytes(size),
			Mtime:    chosen.LastModified,
			MtimeNs:  parseAnyTimeNs(chosen.LastModified),
			Hash:     et,
			HashAlg:  hAlg,
			Kind:     DetectKind(name, isDir),
		})
	}
	if lr.N == 0 {
		return nil, fmt.Errorf("WebDAV 响应超过大小上限 %d 字节，为防截断误删已中止扫描", maxWebDAVXMLBytes)
	}
	if !sawMultistatus {
		return nil, fmt.Errorf("WebDAV 返回数据格式异常：缺少 multistatus 根节点")
	}
	return out, nil
}

func (w *WebDAVDriver) Mkdir(ctx context.Context, relPath string) error {
	cleanRel, err := ValidateRemotePath(relPath, false)
	if err != nil {
		return err
	}
	resp, err := w.do(ctx, "MKCOL", cleanRel, nil, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 && resp.StatusCode != 405 {
		return fmt.Errorf("WebDAV 新建目录失败（HTTP %d）", resp.StatusCode)
	}
	return nil
}

func (w *WebDAVDriver) Rename(ctx context.Context, relPath, newName string) error {
	if err := ValidateSafeFilename(newName); err != nil {
		return err
	}
	cleanRel, err := ValidateRemotePath(relPath, false)
	if err != nil {
		return err
	}
	dstRel := path.Join(path.Dir(cleanRel), newName)
	resp, err := w.do(ctx, "MOVE", cleanRel, nil, map[string]string{"Destination": w.reqURL(dstRel), "Overwrite": "F"})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("WebDAV 重命名失败（HTTP %d）", resp.StatusCode)
	}
	return nil
}

func (w *WebDAVDriver) Move(ctx context.Context, srcRel, dstDirRel string) error {
	cleanSrc, err := ValidateRemotePath(srcRel, false)
	if err != nil {
		return err
	}
	cleanDst, err := ValidateRemotePath(dstDirRel, true)
	if err != nil {
		return err
	}
	if cleanDst == cleanSrc || strings.HasPrefix(cleanDst, cleanSrc+"/") {
		return fmt.Errorf("不能将目录移动到自身或其子目录内")
	}
	dstRel := path.Join(cleanDst, path.Base(cleanSrc))
	resp, err := w.do(ctx, "MOVE", cleanSrc, nil, map[string]string{"Destination": w.reqURL(dstRel), "Overwrite": "F"})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusPreconditionFailed {
		return fmt.Errorf("目标位置已存在同名文件或目录，已阻止覆盖")
	}
	if resp.StatusCode >= 400 {
		return fmt.Errorf("WebDAV 移动失败（HTTP %d）", resp.StatusCode)
	}
	return nil
}

func (w *WebDAVDriver) Remove(ctx context.Context, relPaths []string) error {
	if err := ValidateRemovePaths(relPaths); err != nil {
		return err
	}
	for _, rp := range relPaths {
		resp, err := w.do(ctx, http.MethodDelete, rp, nil, nil)
		if err != nil {
			return err
		}
		_ = resp.Body.Close()
		if resp.StatusCode >= 400 && resp.StatusCode != 404 {
			return fmt.Errorf("WebDAV 删除失败（HTTP %d）", resp.StatusCode)
		}
	}
	return nil
}

func (w *WebDAVDriver) Stat(ctx context.Context, relPath string) (Entry, error) {
	resp, err := w.do(ctx, "PROPFIND", relPath, nil, map[string]string{"Depth": "0"})
	if err != nil {
		return Entry{}, err
	}
	if resp.StatusCode == http.StatusMethodNotAllowed || resp.StatusCode == http.StatusNotImplemented {
		_ = resp.Body.Close()
		hresp, herr := w.do(ctx, http.MethodHead, relPath, nil, nil)
		if herr != nil {
			return Entry{}, herr
		}
		defer hresp.Body.Close()
		if hresp.StatusCode == http.StatusNotFound {
			return Entry{}, fmt.Errorf("WebDAV 文件不存在（HTTP 404）: %w", os.ErrNotExist)
		}
		if hresp.StatusCode >= 400 {
			return Entry{}, fmt.Errorf("WebDAV 读取文件信息失败（HTTP %d）", hresp.StatusCode)
		}
		size := hresp.ContentLength
		if size < 0 {
			size = 0
		}
		mtime := hresp.Header.Get("Last-Modified")
		name := path.Base(relPath)
		et := cleanStrongETag(hresp.Header.Get("ETag"))
		hAlg := ""
		if et != "" {
			hAlg = "etag"
		}
		return Entry{
			Name:     name,
			Path:     relPath,
			IsDir:    false,
			SizeByte: size,
			Size:     store.FormatBytes(size),
			Mtime:    mtime,
			MtimeNs:  parseAnyTimeNs(mtime),
			Hash:     et,
			HashAlg:  hAlg,
			Kind:     DetectKind(name, false),
		}, nil
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return Entry{}, fmt.Errorf("WebDAV 文件不存在（HTTP 404）: %w", os.ErrNotExist)
	}
	if resp.StatusCode >= 400 {
		return Entry{}, fmt.Errorf("WebDAV 读取文件信息失败（HTTP %d）", resp.StatusCode)
	}
	dec := xml.NewDecoder(io.LimitReader(resp.Body, 1<<20))
	for {
		tok, derr := dec.Token()
		if derr == io.EOF {
			break
		}
		if derr != nil {
			return Entry{}, fmt.Errorf("WebDAV 返回数据格式异常：%w", derr)
		}
		se, ok := tok.(xml.StartElement)
		if !ok || !strings.EqualFold(se.Name.Local, "response") {
			continue
		}
		var r davResponse
		if derr := dec.DecodeElement(&r, &se); derr != nil {
			return Entry{}, fmt.Errorf("WebDAV 返回数据格式异常：%w", derr)
		}
		chosen := chooseOKProp(r.Propstats)
		if chosen == nil {
			return Entry{}, fmt.Errorf("WebDAV 读取文件信息失败：缺少有效属性")
		}
		isDir := chosen.ResourceType.Collection != nil
		name := path.Base(relPath)
		if path.Clean("/"+strings.TrimPrefix(relPath, "/")) == "/" {
			name = "/"
			isDir = true
		}
		size := chosen.ContentLength
		if size < 0 {
			size = 0
		}
		et := cleanStrongETag(chosen.ETag)
		hAlg := ""
		if et != "" {
			hAlg = "etag"
		}
		return Entry{
			ID:       "wd_" + name,
			Name:     name,
			Path:     relPath,
			IsDir:    isDir,
			SizeByte: size,
			Size:     store.FormatBytes(size),
			Mtime:    chosen.LastModified,
			MtimeNs:  parseAnyTimeNs(chosen.LastModified),
			Hash:     et,
			HashAlg:  hAlg,
			Kind:     DetectKind(name, isDir),
		}, nil
	}
	return Entry{}, fmt.Errorf("WebDAV 读取文件信息失败：响应缺少资源节点")
}

func (w *WebDAVDriver) doStream(ctx context.Context, method, rel string, body io.Reader, contentLength int64, hdr map[string]string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, w.reqURL(rel), body)
	if err != nil {
		return nil, sanitizeNetErr(err)
	}
	if contentLength >= 0 {
		req.ContentLength = contentLength
	}
	if w.user != "" || w.pass != "" {
		req.SetBasicAuth(w.user, w.pass)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := w.streamClient.Do(req)
	if err != nil {
		return nil, sanitizeNetErr(err)
	}
	return resp, nil
}

func (w *WebDAVDriver) OpenRead(ctx context.Context, relPath string) (io.ReadCloser, int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, w.reqURL(relPath), nil)
	if err != nil {
		return nil, 0, sanitizeNetErr(err)
	}
	if w.user != "" || w.pass != "" {
		req.SetBasicAuth(w.user, w.pass)
	}
	client := &http.Client{
		Transport:     w.streamClient.Transport,
		CheckRedirect: safeRedirectCheckForOrigin(w.base, isPrivateOrLoopbackHost(w.base)),
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, sanitizeNetErr(err)
	}
	if resp.StatusCode >= 400 {
		_ = resp.Body.Close()
		return nil, 0, fmt.Errorf("WebDAV 下载失败（HTTP %d）", resp.StatusCode)
	}
	return resp.Body, resp.ContentLength, nil
}

func (w *WebDAVDriver) ensureParentDirs(ctx context.Context, relPath string) error {
	dir := path.Clean(path.Dir(relPath))
	if dir == "." || dir == "/" || dir == "" {
		return nil
	}
	cur := ""
	for _, seg := range strings.Split(strings.Trim(dir, "/"), "/") {
		if seg == "" {
			continue
		}
		cur += "/" + seg
		if err := w.Mkdir(ctx, cur); err != nil {
			return err
		}
	}
	return nil
}

func parseDAVStatusCode(raw string) int {
	fields := strings.Fields(strings.TrimSpace(raw))
	if len(fields) < 2 {
		return 0
	}
	code, err := strconv.Atoi(fields[1])
	if err != nil {
		return 0
	}
	return code
}

func validateWebDAVMultiStatus(body []byte) error {
	dec := xml.NewDecoder(bytes.NewReader(body))
	responses := 0
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("WebDAV 207 多状态响应解析失败：%w", err)
		}
		se, ok := tok.(xml.StartElement)
		if !ok || !strings.EqualFold(se.Name.Local, "response") {
			continue
		}
		responses++
		var resp struct {
			Status   string `xml:"status"`
			Propstat []struct {
				Status string `xml:"status"`
			} `xml:"propstat"`
		}
		if derr := dec.DecodeElement(&resp, &se); derr != nil {
			return fmt.Errorf("WebDAV 207 多状态节点解析失败：%w", derr)
		}
		checked := false
		if strings.TrimSpace(resp.Status) != "" {
			checked = true
			code := parseDAVStatusCode(resp.Status)
			if code < 200 || code >= 300 {
				return fmt.Errorf("WebDAV MOVE 部分失败（状态：%s）", strings.TrimSpace(resp.Status))
			}
		}
		for _, ps := range resp.Propstat {
			if strings.TrimSpace(ps.Status) == "" {
				continue
			}
			checked = true
			code := parseDAVStatusCode(ps.Status)
			if code < 200 || code >= 300 {
				return fmt.Errorf("WebDAV MOVE 属性失败（状态：%s）", strings.TrimSpace(ps.Status))
			}
		}
		if !checked {
			return errors.New("WebDAV 207 多状态响应缺少 status 字段")
		}
	}
	if responses == 0 {
		return errors.New("WebDAV 207 多状态响应缺少 response 节点")
	}
	return nil
}

func (w *WebDAVDriver) WriteStream(ctx context.Context, relPath string, size int64, r io.Reader, overwrite bool) (Entry, error) {
	return w.WriteStreamConditional(ctx, relPath, size, r, overwrite, WritePrecondition{})
}

func (w *WebDAVDriver) WriteStreamConditional(ctx context.Context, relPath string, size int64, r io.Reader, overwrite bool, precond WritePrecondition) (Entry, error) {
	cleanRel, err := ValidateRemotePath(relPath, false)
	if err != nil {
		return Entry{}, err
	}
	existing, serr := w.Stat(ctx, cleanRel)
	if serr != nil && !errors.Is(serr, os.ErrNotExist) {
		return Entry{}, serr
	}
	targetExisted := serr == nil
	if targetExisted {
		if existing.IsDir {
			return Entry{}, fmt.Errorf("目标路径是目录，拒绝覆盖写入：%s", cleanRel)
		}
		if !overwrite {
			return existing, ErrAlreadyExists
		}
		if precond.ExpectTargetVersion && !matchesWritePrecondition(existing, precond) {
			return existing, ErrPreconditionFailed
		}
	}
	if err := w.ensureParentDirs(ctx, cleanRel); err != nil {
		return Entry{}, err
	}
	tmpRel := path.Clean(path.Join(path.Dir(cleanRel), randomTempName(".cirro-up-")))
	cleanupTmp := func() {
		cctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = w.Remove(cctx, []string{tmpRel})
	}
	sr := newStrictSizeReader(r, size)
	resp, err := w.doStream(ctx, http.MethodPut, tmpRel, sr, size, map[string]string{"If-None-Match": "*"})
	if err != nil {
		cleanupTmp()
		if se := sr.ShortErr(); se != nil {
			return Entry{}, se
		}
		return Entry{}, err
	}
	defer resp.Body.Close()
	if se := sr.ShortErr(); se != nil {
		cleanupTmp()
		return Entry{}, se
	}
	if resp.StatusCode == http.StatusPreconditionFailed {
		// 412 with If-None-Match: * means temp object was NOT created by us -> NEVER DELETE it!
		return Entry{}, fmt.Errorf("WebDAV 临时文件冲突（HTTP 412），已跳过删除他人对象")
	}
	if resp.StatusCode >= 400 {
		// Any definite 4xx failure means server rejected creating the temp object; avoid blind DELETE.
		if resp.StatusCode >= 500 {
			cleanupTmp()
		}
		return Entry{}, fmt.Errorf("WebDAV 上传失败（HTTP %d）", resp.StatusCode)
	}
	written := sr.Written()
	if eerr := sr.CheckExactEOF(); eerr != nil {
		cleanupTmp()
		return Entry{}, eerr
	}
	if precond.ExpectTargetVersion {
		cur, cerr := w.Stat(ctx, cleanRel)
		if cerr != nil {
			cleanupTmp()
			if errors.Is(cerr, os.ErrNotExist) && targetExisted {
				return Entry{}, ErrPreconditionFailed
			}
			if !errors.Is(cerr, os.ErrNotExist) {
				return Entry{}, fmt.Errorf("WebDAV 条件覆盖复核目标状态失败：%w", cerr)
			}
		} else if !targetExisted || cur.IsDir || !matchesWritePrecondition(cur, precond) {
			cleanupTmp()
			return Entry{}, ErrPreconditionFailed
		}
	}
	ovHeader := "F"
	if overwrite {
		ovHeader = "T"
	}
	mvHdr := map[string]string{
		"Destination": w.reqURL(cleanRel),
		"Overwrite":   ovHeader,
	}
	if precond.ExpectTargetVersion && precond.ExpectedHash != "" {
		mvHdr["If-Match"] = `"` + strings.Trim(precond.ExpectedHash, `"`) + `"`
	}
	mvResp, merr := w.do(ctx, "MOVE", tmpRel, nil, mvHdr)
	if merr != nil {
		// Do not assume MOVE failed on ambiguous transport error; only report error cleanly.
		return Entry{}, fmt.Errorf("WebDAV 提交临时文件失败：%w", merr)
	}
	defer mvResp.Body.Close()
	if !overwrite && mvResp.StatusCode == http.StatusPreconditionFailed {
		cleanupTmp()
		ex, _ := w.Stat(ctx, cleanRel)
		return ex, ErrAlreadyExists
	}
	if mvResp.StatusCode == http.StatusMultiStatus {
		rawMS, _ := io.ReadAll(io.LimitReader(mvResp.Body, 1<<20))
		if merr := validateWebDAVMultiStatus(rawMS); merr != nil {
			cleanupTmp()
			return Entry{}, merr
		}
	} else if mvResp.StatusCode >= 400 {
		cleanupTmp()
		return Entry{}, fmt.Errorf("WebDAV 移动提交失败（HTTP %d）", mvResp.StatusCode)
	} else if mvResp.StatusCode != http.StatusCreated && mvResp.StatusCode != http.StatusNoContent {
		vSt, vErr := w.Stat(ctx, cleanRel)
		if vErr != nil || vSt.IsDir || vSt.SizeByte != written {
			return Entry{}, fmt.Errorf("WebDAV MOVE 返回非标准状态（HTTP %d）且无法确认目标落盘完整", mvResp.StatusCode)
		}
	}
	et := cleanStrongETag(resp.Header.Get("ETag"))
	hAlg := ""
	if et != "" {
		hAlg = "etag"
	}
	ent := Entry{
		Name:     path.Base(cleanRel),
		Path:     cleanRel,
		SizeByte: written,
		Size:     store.FormatBytes(written),
		Hash:     et,
		HashAlg:  hAlg,
		Kind:     DetectKind(path.Base(cleanRel), false),
	}
	if precond.VerifyContent != nil {
		if verr := precond.VerifyContent(ent); verr != nil {
			return Entry{}, verr
		}
	}
	return ent, nil
}

func (w *WebDAVDriver) ResolveDirectURL(ctx context.Context, relPath, fileID string) (string, time.Duration, error) {
	rawURL := w.reqURL(relPath)
	if w.strmMode == "direct" {
		if verr := validateDirectURLForOrigin(ctx, rawURL, w.base, isPrivateOrLoopbackHost(w.base)); verr != nil {
			return "", 0, fmt.Errorf("出于安全限制，WebDAV 拒绝不安全的直链地址：%w", verr)
		}
		if w.allowDirectAuth && (w.user != "" || w.pass != "") {
			if u, err := url.Parse(rawURL); err == nil {
				u.User = url.UserPassword(w.user, w.pass)
				return u.String(), 15 * time.Minute, nil
			}
		}
		return rawURL, 15 * time.Minute, nil
	}
	// Proxy-resolve mode (SmartStrm v0.4.15): probe HEAD, then GET Range 0-0 without auto-following redirects.
	probeClient := &http.Client{
		Timeout:   10 * time.Second,
		Transport: w.streamClient.Transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	var lastStatus int
	var lastErr error
	for _, method := range []string{http.MethodHead, http.MethodGet} {
		req, err := http.NewRequestWithContext(ctx, method, rawURL, nil)
		if err != nil {
			lastErr = sanitizeNetErr(err)
			continue
		}
		if method == http.MethodGet {
			req.Header.Set("Range", "bytes=0-0")
		}
		if w.user != "" || w.pass != "" {
			req.SetBasicAuth(w.user, w.pass)
		}
		resp, err := probeClient.Do(req)
		if err != nil {
			lastErr = sanitizeNetErr(err)
			continue
		}
		loc := resp.Header.Get("Location")
		lastStatus = resp.StatusCode
		_ = resp.Body.Close()
		if resp.StatusCode >= 300 && resp.StatusCode < 400 && strings.TrimSpace(loc) != "" {
			baseU, berr := url.Parse(rawURL)
			if berr != nil {
				return "", 0, fmt.Errorf("WebDAV 原始地址非法：%w", berr)
			}
			resolvedU, rerr := baseU.Parse(strings.TrimSpace(loc))
			if rerr != nil {
				return "", 0, fmt.Errorf("WebDAV 重定向地址非法：%w", rerr)
			}
			if strings.EqualFold(baseU.Scheme, "https") && strings.EqualFold(resolvedU.Scheme, "http") {
				return "", 0, errors.New("出于安全限制，WebDAV 拒绝从 HTTPS 降级重定向至 HTTP")
			}
			resolvedStr := resolvedU.String()
			if verr := validateDirectURLForOrigin(ctx, resolvedStr, w.base, isPrivateOrLoopbackHost(w.base)); verr != nil {
				return "", 0, fmt.Errorf("出于安全限制，WebDAV 拒绝不安全的重定向地址：%w", verr)
			}
			return resolvedStr, 10 * time.Minute, nil
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return rawURL, 15 * time.Minute, nil
		}
	}
	if lastStatus >= 400 {
		return "", 0, fmt.Errorf("WebDAV 解析直链失败（HTTP %d）", lastStatus)
	}
	if lastErr != nil {
		return "", 0, lastErr
	}
	return rawURL, 15 * time.Minute, nil
}
