//go:build !no_guangya

// Package guangya implements a decoupled, detachable Guangya Cloud driver ported 1:1 from:
//   - OpenListTeam/OpenList (drivers/guangyapan, AGPL-3.0)
//   - DDSRem-Dev/guangyaclient (MIT)
//   - ChenyangGao/guangyapan (Python C-API reference)
package guangya

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

const (
	defaultOpenAPIBase = "https://openapi.guangyapan.com"
	defaultAPIBase     = "https://api.guangyapan.com"
	defaultAccountBase = "https://account.guangyapan.com"
	defaultClientID    = "aMe-8VSlkrbQXpUR"
	defaultUserAgent   = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/147.0.0.0 Safari/537.36"
	modeReadOnly       = "openapi_readonly"
	modeFull           = "api_full"
)

// Driver supports both legacy openapi_readonly and full api_full modes.
type Driver struct {
	authMode     string
	openAPIBase  string
	apiBase      string
	accountBase  string
	clientID     string
	deviceID     string
	deviceSign   string
	allowUpload  bool
	root         string
	client       *http.Client
	streamClient *http.Client
	onPersist    storage.TokenPersistFunc

	refreshMu sync.Mutex
	owMu      sync.Mutex
	owLocks   map[string]*owLockEntry
	mu        sync.RWMutex
	token     string
	refresh   string
	tokenExp  time.Time
	idCache   map[string]cachedDirID

	offlineResolveMu    sync.Mutex
	offlineResolveCache map[string]cachedOfflineResolve
}

type cachedOfflineResolve struct {
	res       storage.OfflineResolveResult
	fetchedAt time.Time
}

const (
	offlineResolveCacheTTL = 60 * time.Second
	offlineResolveCacheMax = 64
)

type owLockEntry struct {
	mu   sync.Mutex
	refs int
}

type cachedDirID struct {
	id        string
	expiresAt time.Time
}

const dirCacheTTL = 5 * time.Minute

func drainAndClose(rc io.ReadCloser) {
	if rc == nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(rc, 64<<10))
	_ = rc.Close()
}

func parseRetryAfter(val string) time.Duration {
	s := strings.TrimSpace(val)
	if s == "" {
		return 0
	}
	if secs, err := strconv.Atoi(s); err == nil && secs > 0 {
		if secs > 30 {
			secs = 30
		}
		return time.Duration(secs) * time.Second
	}
	return 0
}

func isTokenAuthFailureMsg(msg string) bool {
	low := strings.ToLower(strings.TrimSpace(msg))
	for _, kw := range []string{"token_expired", "invalid_token", "unauthorized", "token无效", "token已过期", "登录失效", "凭证失效"} {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}

// New constructs a Guangya Driver from a store-agnostic DriverConfig.
func New(cfg storage.DriverConfig) *Driver {
	mode := strings.ToLower(storage.ExtraStr(cfg.Extra, "auth_mode", modeReadOnly))
	if mode != modeFull {
		mode = modeReadOnly
	}
	openBase := strings.TrimRight(cfg.Host, "/")
	if openBase == "" {
		openBase = defaultOpenAPIBase
	}
	apiBase := strings.TrimRight(storage.ExtraStr(cfg.Extra, "api_base", defaultAPIBase), "/")
	accBase := strings.TrimRight(storage.ExtraStr(cfg.Extra, "account_base", defaultAccountBase), "/")
	// Allow Host override in tests when auth_mode=api_full and api_base is omitted.
	if mode == modeFull && storage.ExtraStr(cfg.Extra, "api_base", "") == "" && strings.TrimSpace(cfg.Host) != "" && !strings.Contains(cfg.Host, "openapi.guangyapan.com") {
		apiBase = strings.TrimRight(cfg.Host, "/")
	}
	devID := normalizeDeviceID(storage.ExtraStr(cfg.Extra, "device_id", ""))
	if devID == "" {
		devID = randomHex(16)
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = storage.NewHTTPClient(cfg.TimeoutSec)
	}
	sc := cfg.StreamClient
	if sc == nil {
		sc = storage.NewStreamHTTPClient(cfg.TimeoutSec)
	}
	allowUpload := false
	if cfg.Extra != nil {
		switch tv := cfg.Extra["allow_upload"].(type) {
		case bool:
			allowUpload = tv
		case string:
			low := strings.ToLower(strings.TrimSpace(tv))
			allowUpload = low == "true" || low == "1" || low == "yes"
		}
	}
	var tokExp time.Time
	if rawExp := storage.ExtraStr(cfg.Extra, "token_expires_at", ""); rawExp != "" {
		if ns := storage.ParseAnyTimeNs(rawExp); ns > 0 {
			tokExp = time.Unix(0, ns)
		}
	}
	return &Driver{
		authMode:     mode,
		openAPIBase:  openBase,
		apiBase:      apiBase,
		accountBase:  accBase,
		clientID:     storage.ExtraStr(cfg.Extra, "client_id", defaultClientID),
		deviceID:     devID,
		deviceSign:   "wdi10." + devID + randomHex(16),
		allowUpload:  allowUpload,
		root:         cfg.RootPath,
		client:       hc,
		streamClient: sc,
		onPersist:    cfg.OnTokenPersist,
		token:        strings.TrimSpace(cfg.Token),
		refresh:      storage.ExtraStr(cfg.Extra, "refresh_token", ""),
		tokenExp:     tokExp,
		owLocks:      make(map[string]*owLockEntry),
		idCache:      map[string]cachedDirID{"/": {id: ""}, "": {id: ""}},
	}
}

func (g *Driver) acquireOverwriteLock(key string) func() {
	g.owMu.Lock()
	if g.owLocks == nil {
		g.owLocks = make(map[string]*owLockEntry)
	}
	ent, ok := g.owLocks[key]
	if !ok {
		ent = &owLockEntry{}
		g.owLocks[key] = ent
	}
	ent.refs++
	g.owMu.Unlock()

	ent.mu.Lock()
	return func() {
		ent.mu.Unlock()
		g.owMu.Lock()
		ent.refs--
		if ent.refs <= 0 && g.owLocks[key] == ent {
			delete(g.owLocks, key)
		}
		g.owMu.Unlock()
	}
}

func randomHex(bytesLen int) string {
	b := make([]byte, bytesLen)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

var reDeviceIDHex = regexp.MustCompile(`^[0-9a-f]{32}$`)

func normalizeDeviceID(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if reDeviceIDHex.MatchString(s) {
		return s
	}
	return ""
}

func (g *Driver) getCache(key string) (string, bool) {
	g.mu.RLock()
	ent, ok := g.idCache[key]
	g.mu.RUnlock()
	if !ok {
		return "", false
	}
	if !ent.expiresAt.IsZero() && time.Now().After(ent.expiresAt) {
		g.mu.Lock()
		delete(g.idCache, key)
		g.mu.Unlock()
		return "", false
	}
	return ent.id, true
}

func (g *Driver) setCache(key, val string) {
	g.mu.Lock()
	if len(g.idCache) >= 4096 {
		g.idCache = map[string]cachedDirID{"/": {id: ""}, "": {id: ""}}
	}
	var exp time.Time
	if key != "/" && key != "" {
		exp = time.Now().Add(dirCacheTTL)
	}
	g.idCache[key] = cachedDirID{id: val, expiresAt: exp}
	g.mu.Unlock()
}

func (g *Driver) invalidateCachePrefix(fullPath string) {
	clean := strings.TrimRight(storage.JoinRemote("/", fullPath), "/")
	if clean == "" {
		clean = "/"
	}
	g.mu.Lock()
	if clean == "/" {
		for k := range g.idCache {
			if k != "/" && k != "" {
				delete(g.idCache, k)
			}
		}
		g.mu.Unlock()
		return
	}
	delete(g.idCache, clean)
	for k := range g.idCache {
		if k != "/" && k != "" && strings.HasPrefix(k, clean+"/") {
			delete(g.idCache, k)
		}
	}
	g.mu.Unlock()
}

func (g *Driver) accountHeaders() http.Header {
	h := make(http.Header)
	h.Set("Accept", "*/*")
	h.Set("Content-Type", "application/json")
	h.Set("Origin", "https://www.guangyapan.com")
	h.Set("Referer", "https://www.guangyapan.com/")
	h.Set("User-Agent", defaultUserAgent)
	h.Set("X-Client-Id", g.clientID)
	h.Set("X-Client-Version", "0.0.1")
	h.Set("X-Device-Id", g.deviceID)
	h.Set("X-Device-Model", "chrome%2F147.0.0.0")
	h.Set("X-Device-Name", "PC-Chrome")
	h.Set("X-Device-Sign", g.deviceSign)
	h.Set("X-Net-Work-Type", "NONE")
	h.Set("X-OS-Version", "MacIntel")
	h.Set("X-Platform-Version", "1")
	h.Set("X-Protocol-Version", "301")
	h.Set("X-Provider-Name", "NONE")
	h.Set("X-SDK-Version", "9.0.2")
	return h
}

func (g *Driver) applyAPIHeaders(h http.Header, tok string) {
	h.Set("Accept", "application/json, text/plain, */*")
	h.Set("Content-Type", "application/json")
	h.Set("Did", g.deviceID)
	h.Set("Dt", "4")
	h.Set("Origin", "https://www.guangyapan.com")
	h.Set("Referer", "https://www.guangyapan.com/")
	h.Set("User-Agent", defaultUserAgent)
	h.Set("traceparent", storage.NewTraceparent())
	if tok != "" {
		h.Set("Authorization", "Bearer "+tok)
	}
}

func (g *Driver) refreshAccessToken(ctx context.Context, failedTok string) (string, error) {
	g.refreshMu.Lock()
	defer g.refreshMu.Unlock()
	g.mu.RLock()
	curTok, curRef, exp := g.token, g.refresh, g.tokenExp
	g.mu.RUnlock()
	if curTok != "" && curTok != failedTok && (exp.IsZero() || time.Now().Before(exp)) {
		return curTok, nil
	}
	if curRef == "" {
		return "", errors.New("光鸭云盘缺少 refresh_token，无法自动续期")
	}
	body, _ := json.Marshal(map[string]string{
		"client_id":     g.clientID,
		"grant_type":    "refresh_token",
		"refresh_token": curRef,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.accountBase+"/v1/auth/token", bytes.NewReader(body))
	if err != nil {
		return "", storage.SanitizeNetErr(err)
	}
	req.Header = g.accountHeaders()
	req.Header.Set("X-Action", "401")
	resp, err := g.client.Do(req)
	if err != nil {
		return "", storage.SanitizeNetErr(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("光鸭云盘令牌续期失败（HTTP %d）", resp.StatusCode)
	}
	var out struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.AccessToken == "" {
		return "", errors.New("光鸭云盘令牌续期响应无效")
	}
	newRef := out.RefreshToken
	if newRef == "" {
		newRef = curRef
	}
	var newExp time.Time
	extraPatch := map[string]any{"device_id": g.deviceID}
	if out.ExpiresIn > 0 {
		var ttl time.Duration
		if out.ExpiresIn <= 120 {
			ttl = time.Duration(out.ExpiresIn*4/5) * time.Second
		} else {
			ttl = time.Duration(out.ExpiresIn)*time.Second - 2*time.Minute
		}
		if ttl < 10*time.Second {
			ttl = 10 * time.Second
		}
		newExp = time.Now().Add(ttl)
		extraPatch["token_expires_at"] = newExp.Format(time.RFC3339)
	} else {
		extraPatch["token_expires_at"] = ""
	}
	g.mu.Lock()
	g.token = out.AccessToken
	g.refresh = newRef
	g.tokenExp = newExp
	g.mu.Unlock()
	if g.onPersist != nil {
		_ = g.onPersist(out.AccessToken, newRef, extraPatch)
	}
	return out.AccessToken, nil
}

func (g *Driver) ensureToken(ctx context.Context) (string, error) {
	g.mu.RLock()
	tok, ref, exp := g.token, g.refresh, g.tokenExp
	g.mu.RUnlock()
	if tok != "" && (exp.IsZero() || time.Now().Before(exp)) {
		return tok, nil
	}
	if ref != "" {
		return g.refreshAccessToken(ctx, tok)
	}
	return tok, nil
}

// classifyCode maps documented Guangya business error codes to standard storage sentinels.
func classifyCode(code int, msg string) error {
	switch code {
	case 204:
		return fmt.Errorf("%w: %s", storage.ErrSelfShare, msg)
	case 166:
		return fmt.Errorf("%w: %s", storage.ErrSensitiveFilename, msg)
	default:
		return fmt.Errorf("光鸭云盘接口错误（错误码 %d）：%s", code, msg)
	}
}

func isSuccessCodeMsg(code int, msg string) bool {
	if code != 0 {
		return false
	}
	m := strings.TrimSpace(msg)
	return m == "" || strings.EqualFold(m, "success")
}

// postOpenAPI handles legacy openapi_readonly requests with 429/5xx backoff.
func (g *Driver) postOpenAPI(ctx context.Context, endpoint string, body any, out any) error {
	raw, _ := json.Marshal(body)
	backoffs := []time.Duration{400 * time.Millisecond, 1200 * time.Millisecond}
	retries := 0
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.openAPIBase+endpoint, bytes.NewReader(raw))
		if err != nil {
			return storage.SanitizeNetErr(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("traceparent", storage.NewTraceparent())
		g.mu.RLock()
		tok := g.token
		g.mu.RUnlock()
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		resp, err := g.client.Do(req)
		if err != nil {
			if ctx.Err() == nil && retries < len(backoffs) {
				wait := backoffs[retries]
				retries++
				t := time.NewTimer(wait)
				select {
				case <-ctx.Done():
					t.Stop()
					return storage.SanitizeNetErr(ctx.Err())
				case <-t.C:
				}
				continue
			}
			return storage.SanitizeNetErr(err)
		}
		rawResp, rerr := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		drainAndClose(resp.Body)
		if rerr != nil {
			return rerr
		}
		if (resp.StatusCode == http.StatusTooManyRequests || isTransientGuangya(resp.StatusCode)) && retries < len(backoffs) && ctx.Err() == nil {
			wait := backoffs[retries]
			if ra := parseRetryAfter(resp.Header.Get("Retry-After")); ra > 0 {
				wait = ra
			}
			retries++
			t := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				t.Stop()
				return storage.SanitizeNetErr(ctx.Err())
			case <-t.C:
			}
			continue
		}
		if resp.StatusCode >= 400 {
			return fmt.Errorf("光鸭云盘请求失败（HTTP %d）", resp.StatusCode)
		}
		if !json.Valid(rawResp) {
			return errors.New("光鸭云盘返回非 JSON 响应（可能被网关或风控拦截）")
		}
		var status struct {
			Code    *int   `json:"code"`
			Message string `json:"message"`
			Msg     string `json:"msg"`
		}
		if json.Unmarshal(rawResp, &status) == nil && status.Code != nil && *status.Code != 0 {
			msg := status.Message
			if msg == "" {
				msg = status.Msg
			}
			return classifyCode(*status.Code, msg)
		}
		if out != nil {
			return json.Unmarshal(rawResp, out)
		}
		return nil
	}
}

// postAPI handles api_full authenticated requests with concurrent-safe 401 refresh.
func (g *Driver) postAPI(ctx context.Context, endpoint string, body any, out any) error {
	var code int
	err := g.postAPIRaw(ctx, endpoint, body, out, &code, false)
	return err
}

func isTransientGuangya(httpCode int) bool {
	return httpCode == http.StatusTooManyRequests ||
		httpCode == http.StatusBadGateway ||
		httpCode == http.StatusServiceUnavailable ||
		httpCode == http.StatusGatewayTimeout
}

func isIdempotentGuangyaEndpoint(endpoint string) bool {
	low := strings.ToLower(endpoint)
	for _, mut := range []string{
		"/create_task", "/resolve_res", "/create_dir", "/delete_file", "/delete_task",
		"/delete_upload_task", "/move_file", "/copy_file", "/rename",
		"/restore_share", "/get_res_center_token", "/save_file",
	} {
		if strings.Contains(low, mut) {
			return false
		}
	}
	return true
}

// parseGuangyaJSONStatus decodes a Guangya JSON object response, accepting omitted "code" (Protobuf omitempty for code=0).
func parseGuangyaJSONStatus(rawResp []byte) (bizCode int, errField, errMsg, rawMsg string, ok bool) {
	var rawObj map[string]json.RawMessage
	if json.Unmarshal(rawResp, &rawObj) != nil || rawObj == nil {
		return 0, "", "", "", false
	}
	var status struct {
		Code      *int   `json:"code"`
		Message   string `json:"message"`
		Msg       string `json:"msg"`
		Error     string `json:"error"`
		ErrorDesc string `json:"error_description"`
	}
	if json.Unmarshal(rawResp, &status) != nil {
		return 0, "", "", "", false
	}
	if status.Code != nil {
		bizCode = *status.Code
		ok = true
	} else {
		for _, k := range []string{"msg", "message", "data", "error", "error_description"} {
			if _, exists := rawObj[k]; exists {
				ok = true
				break
			}
		}
	}
	rawMsg = status.Msg
	errField = strings.TrimSpace(status.Error)
	if errField == "" && strings.TrimSpace(status.ErrorDesc) != "" {
		errField = strings.TrimSpace(status.ErrorDesc)
	}
	errMsg = strings.TrimSpace(status.Msg)
	if errMsg == "" {
		errMsg = strings.TrimSpace(status.Message)
	}
	if errMsg == "" {
		errMsg = strings.TrimSpace(status.ErrorDesc)
	}
	if errMsg == "" {
		errMsg = strings.TrimSpace(status.Error)
	}
	return bizCode, errField, errMsg, rawMsg, ok
}

func (g *Driver) postAPIRaw(ctx context.Context, endpoint string, body any, out any, outCode *int, allowCode156 bool) error {
	raw, merr := json.Marshal(body)
	if merr != nil {
		return merr
	}
	idempotent := isIdempotentGuangyaEndpoint(endpoint)
	backoffs := []time.Duration{400 * time.Millisecond, 1200 * time.Millisecond, 2500 * time.Millisecond}
	refreshed := false
	retries := 0
	for {
		tok, err := g.ensureToken(ctx)
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.apiBase+endpoint, bytes.NewReader(raw))
		if err != nil {
			return storage.SanitizeNetErr(err)
		}
		g.applyAPIHeaders(req.Header, tok)
		resp, err := g.client.Do(req)
		if err != nil {
			if idempotent && ctx.Err() == nil && retries < len(backoffs) {
				wait := backoffs[retries]
				retries++
				t := time.NewTimer(wait)
				select {
				case <-ctx.Done():
					t.Stop()
					return storage.SanitizeNetErr(ctx.Err())
				case <-t.C:
				}
				continue
			}
			return storage.SanitizeNetErr(err)
		}
		rawResp, rerr := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		drainAndClose(resp.Body)
		if rerr != nil {
			return rerr
		}
		bizCode, errField, errMsg, rawMsg, parsed := parseGuangyaJSONStatus(rawResp)
		if outCode != nil && parsed {
			*outCode = bizCode
		}
		shouldRefresh := resp.StatusCode == http.StatusUnauthorized ||
			(parsed && bizCode == 401) ||
			(resp.StatusCode == http.StatusForbidden && isTokenAuthFailureMsg(errMsg)) ||
			(parsed && (bizCode != 0 || errField != "" || (rawMsg != "" && !isSuccessCodeMsg(bizCode, rawMsg))) && isTokenAuthFailureMsg(errMsg))
		if shouldRefresh && !refreshed {
			g.mu.RLock()
			hasRef := g.refresh != ""
			g.mu.RUnlock()
			if hasRef {
				refreshed = true
				if _, rerr := g.refreshAccessToken(ctx, tok); rerr != nil {
					return rerr
				}
				continue
			}
		}
		canRetryStatus := resp.StatusCode == http.StatusTooManyRequests || (idempotent && isTransientGuangya(resp.StatusCode))
		if canRetryStatus && retries < len(backoffs) && ctx.Err() == nil {
			wait := backoffs[retries]
			if ra := parseRetryAfter(resp.Header.Get("Retry-After")); ra > 0 {
				wait = ra
			}
			retries++
			t := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				t.Stop()
				return storage.SanitizeNetErr(ctx.Err())
			case <-t.C:
			}
			continue
		}
		if resp.StatusCode >= 400 {
			if errMsg != "" {
				return fmt.Errorf("光鸭云盘请求失败（HTTP %d）：%s", resp.StatusCode, errMsg)
			}
			return fmt.Errorf("光鸭云盘请求失败（HTTP %d）", resp.StatusCode)
		}
		if !parsed {
			return errors.New("光鸭云盘返回非 JSON 响应（可能被网关或风控拦截）")
		}
		if errField != "" {
			return fmt.Errorf("光鸭云盘接口错误：%s", errMsg)
		}
		if !(allowCode156 && bizCode == 156) && !isSuccessCodeMsg(bizCode, rawMsg) && bizCode != 0 {
			return classifyCode(bizCode, errMsg)
		}
		if bizCode == 0 && rawMsg != "" && !isSuccessCodeMsg(bizCode, rawMsg) && !(allowCode156 && isRapidAlreadyDoneMsg(rawMsg)) {
			return classifyCode(bizCode, errMsg)
		}
		if out != nil {
			return json.Unmarshal(rawResp, out)
		}
		return nil
	}
}

// postPublic posts unauthenticated requests for public share discovery with 429/5xx backoff.
func (g *Driver) postPublic(ctx context.Context, endpoint string, body any, out any) error {
	raw, _ := json.Marshal(body)
	backoffs := []time.Duration{400 * time.Millisecond, 1200 * time.Millisecond}
	retries := 0
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.apiBase+endpoint, bytes.NewReader(raw))
		if err != nil {
			return storage.SanitizeNetErr(err)
		}
		g.applyAPIHeaders(req.Header, "")
		resp, err := g.client.Do(req)
		if err != nil {
			if ctx.Err() == nil && retries < len(backoffs) {
				wait := backoffs[retries]
				retries++
				t := time.NewTimer(wait)
				select {
				case <-ctx.Done():
					t.Stop()
					return storage.SanitizeNetErr(ctx.Err())
				case <-t.C:
				}
				continue
			}
			return storage.SanitizeNetErr(err)
		}
		rawResp, rerr := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		drainAndClose(resp.Body)
		if rerr != nil {
			return rerr
		}
		if (resp.StatusCode == http.StatusTooManyRequests || isTransientGuangya(resp.StatusCode)) && retries < len(backoffs) && ctx.Err() == nil {
			wait := backoffs[retries]
			if ra := parseRetryAfter(resp.Header.Get("Retry-After")); ra > 0 {
				wait = ra
			}
			retries++
			t := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				t.Stop()
				return storage.SanitizeNetErr(ctx.Err())
			case <-t.C:
			}
			continue
		}
		if resp.StatusCode >= 400 {
			return fmt.Errorf("光鸭分享接口请求失败（HTTP %d）", resp.StatusCode)
		}
		bizCode, errField, errMsg, rawMsg, parsed := parseGuangyaJSONStatus(rawResp)
		if !parsed {
			return errors.New("光鸭分享接口返回非 JSON 响应（可能被网关或风控拦截）")
		}
		if errField != "" {
			return fmt.Errorf("光鸭分享接口错误：%s", errMsg)
		}
		if bizCode != 0 {
			return classifyCode(bizCode, errMsg)
		}
		if rawMsg != "" && !isSuccessCodeMsg(bizCode, rawMsg) {
			return classifyCode(bizCode, errMsg)
		}
		if out != nil {
			return json.Unmarshal(rawResp, out)
		}
		return nil
	}
}

var errGuangyaTaskFailed = errors.New("光鸭异步任务失败")

// waitTaskDone polls /nd.bizuserres.s/v1/get_task_status for async move/copy/delete ops.
func (g *Driver) waitTaskDone(ctx context.Context, taskID string) error {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return nil
	}
	for i := 0; i < 65; i++ {
		var resp struct {
			Code int    `json:"code"`
			Msg  string `json:"msg"`
			Data struct {
				Status int `json:"status"`
			} `json:"data"`
		}
		if err := g.postAPI(ctx, "/nd.bizuserres.s/v1/get_task_status", map[string]any{"taskId": taskID}, &resp); err != nil {
			return err
		}
		// Observed status enum in OpenList: 2=done, -1/3=failed, 0/1=pending/running.
		switch resp.Data.Status {
		case 2:
			return nil
		case -1, 3:
			return fmt.Errorf("%w（taskId=%s, status=%d）", errGuangyaTaskFailed, taskID, resp.Data.Status)
		}
		interval := 300 * time.Millisecond
		if i >= 10 {
			interval = 1 * time.Second
		}
		t := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		case <-t.C:
		}
	}
	return fmt.Errorf("光鸭异步任务等待超时（taskId=%s）", taskID)
}

var reIllegalNameChars = regexp.MustCompile(`[<>:"/\\|?*\x00-\x1f]+`)

// SanitizeSensitiveName gently renames filenames rejected by Guangya code=166
// while keeping the title human-readable for media scraping.
func SanitizeSensitiveName(name string) string {
	cleaned := reIllegalNameChars.ReplaceAllString(strings.TrimSpace(name), "_")
	ext := ""
	if idx := strings.LastIndex(cleaned, "."); idx > 0 {
		ext = cleaned[idx:]
		cleaned = cleaned[:idx]
	}
	rs := []rune(cleaned)
	var out string
	if len(rs) >= 2 {
		// Insert subtle separator between first two characters to avoid keyword block.
		out = string(rs[0]) + "_" + string(rs[1:])
	} else {
		out = cleaned + "_safe"
	}
	maxStemBytes := 255 - len(ext)
	if maxStemBytes < 8 {
		maxStemBytes = 8
	}
	if len(out) > maxStemBytes {
		runes := []rune(out)
		for len(runes) > 0 && len(string(runes)) > maxStemBytes {
			runes = runes[:len(runes)-1]
		}
		out = string(runes)
	}
	return out + ext
}
