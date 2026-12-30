//go:build !no_pan123

// Package pan123 implements a decoupled, detachable 123 Cloud driver ported 1:1 from:
//   - okatu-loli/go-123pan (OpenAPI SDK, offline download, quota, rapid upload)
//   - OpenListTeam/OpenList (drivers/123_share, AGPL-3.0)
//   - ChenyangGao/p123client (Web share copy/async transfer reference)
package pan123

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

const (
	defaultOpenAPIBase = "https://open-api.123pan.com"
	defaultWebAPIBase  = "https://www.123pan.com"
)

// Driver implements 123 OpenAPI storage, offline downloads, quota, rapid upload probe,
// and optional Web/external share transfer channels.
type Driver struct {
	driverType   string
	authMode     string // openapi | web
	base         string
	webBase      string
	loginBase    string
	platform     string
	username     string
	password     string
	clientID     string
	clientSecret string
	shareMode    string // web_token (default) | external_adapter | disabled
	webAuthToken string
	externalURL  string
	allowUpload  bool
	root         string
	client       *http.Client
	streamClient *http.Client
	onPersist    storage.TokenPersistFunc

	tokenMu sync.Mutex
	mu      sync.RWMutex
	token   string
	tokExp  time.Time
	idCache     map[string]cachedDirID

	rateMu      sync.Mutex
	nextAPITime time.Time

	shareMetaMu sync.RWMutex
	shareMeta   map[string]shareFileMeta // key: shareId|fileId

	fileMetaMu sync.RWMutex
	fileMeta   map[string]cachedWebFileMeta // key: fileId

	offlineResolveMu    sync.Mutex
	offlineResolveCache map[string]cachedOfflineResolve
}

type cachedOfflineResolve struct {
	res       storage.OfflineResolveResult
	taskID    int64
	fileIDs   []int64
	fetchedAt time.Time
}

const (
	offlineResolveCacheTTL = 60 * time.Second
	offlineResolveCacheMax = 64
)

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

func isIdempotentPan123Endpoint(method, endpoint string) bool {
	if strings.EqualFold(method, http.MethodGet) || strings.EqualFold(method, http.MethodHead) {
		return true
	}
	low := strings.ToLower(endpoint)
	if strings.Contains(low, "copy/async/result") {
		return true
	}
	for _, nonIdemp := range []string{
		"mkdir", "offline/download", "offline_download/task/submit",
		"offline_download/task/resolve", "offline_download/task/delete",
		"copy/async", "upload_request", "upload_complete",
		"file/delete", "file/trash", "file/create",
		"file/rename", "file/name", "file/move", "file/mod_pid",
	} {
		if strings.Contains(low, nonIdemp) {
			return false
		}
	}
	return true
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

type cachedWebFileMeta struct {
	obj       webFileObj
	fetchedAt time.Time
}

func resolveAuthMode(cfg storage.DriverConfig) string {
	if explicit := strings.ToLower(storage.ExtraStr(cfg.Extra, "auth_mode", "")); explicit == "web" || explicit == "openapi" {
		return explicit
	}
	if storage.ExtraStr(cfg.Extra, "client_id", "") != "" || storage.ExtraStr(cfg.Extra, "client_secret", "") != "" {
		return "openapi"
	}
	if strings.TrimSpace(cfg.Username) != "" && strings.TrimSpace(cfg.Password) != "" {
		return "web"
	}
	if storage.ExtraStr(cfg.Extra, "web_auth_token", "") != "" {
		return "web"
	}
	host := strings.ToLower(strings.TrimSpace(cfg.Host))
	if strings.Contains(host, "open-api.123pan.com") {
		return "openapi"
	}
	if host == "" || strings.Contains(host, "yun.123pan.com") || strings.Contains(host, "yun.123pan.cn") ||
		strings.Contains(host, "www.123pan.com") || strings.Contains(host, "api.123278.com") {
		return "web"
	}
	return "openapi"
}

func extraBool(extra map[string]any, key string, def bool) bool {
	if extra == nil {
		return def
	}
	v, ok := extra[key]
	if !ok || v == nil {
		return def
	}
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

type shareFileMeta struct {
	FileName string
	Etag     string
	Size     int64
}

// New constructs a 123 Driver from a store-agnostic DriverConfig.
func New(cfg storage.DriverConfig) *Driver {
	dt := cfg.DriverType
	if dt == "" {
		dt = "pan123"
	}
	authMode := resolveAuthMode(cfg)
	base := strings.TrimRight(cfg.Host, "/")
	if base == "" {
		base = defaultOpenAPIBase
	}
	webDefault := defaultWebAPIBase
	if authMode == "web" {
		webDefault = "https://yun.123pan.com"
	}
	webBase := strings.TrimRight(storage.ExtraStr(cfg.Extra, "web_api_base", webDefault), "/")
	if authMode == "web" && storage.ExtraStr(cfg.Extra, "web_api_base", "") == "" && strings.TrimSpace(cfg.Host) != "" && !strings.Contains(cfg.Host, "open-api.123pan.com") {
		webBase = strings.TrimRight(cfg.Host, "/")
	}
	loginBase := strings.TrimRight(storage.ExtraStr(cfg.Extra, "login_api_base", defaultLoginAPIBase), "/")
	platform := storage.ExtraStr(cfg.Extra, "platform", "web")
	shareMode := strings.ToLower(storage.ExtraStr(cfg.Extra, "share_mode", "web_token"))
	if shareMode != "web_token" && shareMode != "external_adapter" && shareMode != "disabled" {
		shareMode = "web_token"
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = storage.NewHTTPClient(cfg.TimeoutSec)
	}
	sc := cfg.StreamClient
	if sc == nil {
		sc = storage.NewStreamHTTPClient(cfg.TimeoutSec)
	}
	webTok := storage.ExtraStr(cfg.Extra, "web_auth_token", "")
	if authMode == "web" && webTok == "" {
		webTok = strings.TrimSpace(cfg.Token)
	}
	return &Driver{
		driverType:   dt,
		authMode:     authMode,
		base:         base,
		webBase:      webBase,
		loginBase:    loginBase,
		platform:     platform,
		username:     strings.TrimSpace(cfg.Username),
		password:     cfg.Password,
		clientID:     storage.ExtraStr(cfg.Extra, "client_id", ""),
		clientSecret: storage.ExtraStr(cfg.Extra, "client_secret", ""),
		shareMode:    shareMode,
		webAuthToken: webTok,
		externalURL:  strings.TrimRight(storage.ExtraStr(cfg.Extra, "external_share_url", ""), "/"),
		allowUpload:  extraBool(cfg.Extra, "allow_upload", false),
		token:        strings.TrimSpace(cfg.Token),
		root:         cfg.RootPath,
		client:       hc,
		streamClient: sc,
		onPersist:    cfg.OnTokenPersist,
		idCache:      map[string]cachedDirID{"/": {id: "0"}, "": {id: "0"}},
		shareMeta:    make(map[string]shareFileMeta),
		fileMeta:     make(map[string]cachedWebFileMeta),
	}
}

func (p *Driver) ensureToken(ctx context.Context) (string, error) {
	p.mu.RLock()
	tok, exp := p.token, p.tokExp
	p.mu.RUnlock()
	if tok != "" && (exp.IsZero() || time.Now().Before(exp)) {
		return tok, nil
	}
	if p.clientID == "" || p.clientSecret == "" {
		return tok, nil
	}
	p.tokenMu.Lock()
	defer p.tokenMu.Unlock()
	p.mu.RLock()
	tok, exp = p.token, p.tokExp
	p.mu.RUnlock()
	if tok != "" && (exp.IsZero() || time.Now().Before(exp)) {
		return tok, nil
	}
	raw, _ := json.Marshal(map[string]string{"clientID": p.clientID, "clientSecret": p.clientSecret})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.base+"/api/v1/access_token", bytes.NewReader(raw))
	if err != nil {
		return "", storage.SanitizeNetErr(err)
	}
	req.Header.Set("Platform", "open_platform")
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.client.Do(req)
	if err != nil {
		return "", storage.SanitizeNetErr(err)
	}
	defer drainAndClose(resp.Body)
	rawTok, rerr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if rerr != nil {
		return "", rerr
	}
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("123 云盘获取令牌失败（HTTP %d）", resp.StatusCode)
	}
	var out struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			AccessToken string `json:"accessToken"`
			ExpiredAt   string `json:"expiredAt"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rawTok, &out); err != nil {
		return "", err
	}
	if out.Code != 0 || out.Data.AccessToken == "" {
		return "", fmt.Errorf("123 云盘获取令牌失败（错误码 %d）：%s", out.Code, out.Message)
	}
	expTime := time.Now().Add(2 * time.Hour)
	if ns := storage.ParseAnyTimeNs(out.Data.ExpiredAt); ns > 0 {
		expTime = time.Unix(0, ns).Add(-5 * time.Minute)
		if minExp := time.Now().Add(10 * time.Second); expTime.Before(minExp) {
			expTime = minExp
		}
	}
	p.mu.Lock()
	p.token = out.Data.AccessToken
	p.tokExp = expTime
	p.mu.Unlock()
	if p.onPersist != nil {
		_ = p.onPersist(out.Data.AccessToken, "", nil)
	}
	return out.Data.AccessToken, nil
}

func (p *Driver) getCache(key string) (string, bool) {
	p.mu.RLock()
	ent, ok := p.idCache[key]
	p.mu.RUnlock()
	if !ok {
		return "", false
	}
	if !ent.expiresAt.IsZero() && time.Now().After(ent.expiresAt) {
		p.mu.Lock()
		delete(p.idCache, key)
		p.mu.Unlock()
		return "", false
	}
	return ent.id, true
}

func (p *Driver) setCache(key, val string) {
	p.mu.Lock()
	if len(p.idCache) >= 4096 {
		p.idCache = map[string]cachedDirID{"/": {id: "0"}, "": {id: "0"}}
	}
	var exp time.Time
	if key != "/" && key != "" {
		exp = time.Now().Add(dirCacheTTL)
	}
	p.idCache[key] = cachedDirID{id: val, expiresAt: exp}
	p.mu.Unlock()
}

func (p *Driver) invalidateCachePrefix(fullPath string) {
	clean := path.Clean("/" + strings.TrimPrefix(fullPath, "/"))
	p.mu.Lock()
	delete(p.idCache, clean)
	for k := range p.idCache {
		if k != "/" && k != "" && strings.HasPrefix(k, clean+"/") {
			delete(p.idCache, k)
		}
	}
	p.mu.Unlock()
}

func isTransient123(httpCode, bizCode int, msg string) bool {
	if httpCode == http.StatusTooManyRequests || httpCode == http.StatusBadGateway || httpCode == http.StatusServiceUnavailable || httpCode == http.StatusGatewayTimeout {
		return true
	}
	if bizCode == http.StatusTooManyRequests {
		return true
	}
	low := strings.ToLower(msg)
	return strings.Contains(low, "too many requests") || strings.Contains(low, "qps") || strings.Contains(low, "rate limit") || strings.Contains(low, "频繁")
}

func waitCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (p *Driver) call(ctx context.Context, method, endpoint string, body any, out any) error {
	var bodyBytes []byte
	if body != nil {
		bodyBytes, _ = json.Marshal(body)
	}
	backoffs := []time.Duration{400 * time.Millisecond, 1200 * time.Millisecond}
	refreshed := false
	retries := 0
	idempotent := isIdempotentPan123Endpoint(method, endpoint)
	for {
		tok, err := p.ensureToken(ctx)
		if err != nil {
			return err
		}
		var r io.Reader
		if bodyBytes != nil {
			r = bytes.NewReader(bodyBytes)
		}
		req, err := http.NewRequestWithContext(ctx, method, p.base+endpoint, r)
		if err != nil {
			return storage.SanitizeNetErr(err)
		}
		req.Header.Set("Platform", "open_platform")
		req.Header.Set("Content-Type", "application/json")
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		resp, err := p.client.Do(req)
		if err != nil {
			if idempotent && ctx.Err() == nil && retries < len(backoffs) {
				wait := backoffs[retries]
				retries++
				if werr := waitCtx(ctx, wait); werr != nil {
					return storage.SanitizeNetErr(werr)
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
		var status struct {
			Code    *int   `json:"code"`
			Message string `json:"message"`
		}
		traceID := strings.TrimSpace(resp.Header.Get("x-traceID"))
		parsedStatus := json.Unmarshal(rawResp, &status) == nil && status.Code != nil
		bizCode := 0
		if parsedStatus {
			bizCode = *status.Code
		}
		if (resp.StatusCode == http.StatusUnauthorized || (parsedStatus && bizCode == 401)) && !refreshed && p.clientID != "" && p.clientSecret != "" {
			p.mu.Lock()
			if p.token == tok {
				p.token = ""
				p.tokExp = time.Time{}
			}
			p.mu.Unlock()
			refreshed = true
			continue
		}
		canRetry := (resp.StatusCode == http.StatusTooManyRequests || (idempotent && isTransient123(resp.StatusCode, bizCode, status.Message))) && retries < len(backoffs)
		if canRetry {
			wait := backoffs[retries]
			if ra := parseRetryAfter(resp.Header.Get("Retry-After")); ra > 0 {
				wait = ra
			}
			retries++
			if werr := waitCtx(ctx, wait); werr != nil {
				return storage.SanitizeNetErr(werr)
			}
			continue
		}
		if resp.StatusCode >= 400 {
			if parsedStatus {
				if traceID != "" {
					return fmt.Errorf("123 云盘请求失败（HTTP %d, code=%d, trace=%s）：%s", resp.StatusCode, bizCode, traceID, strings.TrimSpace(status.Message))
				}
				return fmt.Errorf("123 云盘请求失败（HTTP %d, code=%d）：%s", resp.StatusCode, bizCode, strings.TrimSpace(status.Message))
			}
			return fmt.Errorf("123 云盘请求失败（HTTP %d）", resp.StatusCode)
		}
		if !parsedStatus {
			return errors.New("123 云盘接口返回非 JSON 响应")
		}
		if bizCode != 0 {
			if traceID != "" {
				return fmt.Errorf("123 云盘接口错误（错误码 %d, trace=%s）：%s", bizCode, traceID, status.Message)
			}
			return fmt.Errorf("123 云盘接口错误（错误码 %d）：%s", bizCode, status.Message)
		}
		if out != nil {
			return json.Unmarshal(rawResp, out)
		}
		return nil
	}
}

func (p *Driver) listByParentID(ctx context.Context, parentID, fullPath, relPath string) ([]storage.Entry, error) {
	if p.authMode == "web" {
		return p.webListByParentID(ctx, parentID, fullPath, relPath)
	}
	const maxPages = 1000
	var out []storage.Entry
	lastFileID := int64(0)
	seenCursors := make(map[int64]bool)
	for page := 0; page < maxPages; page++ {
		var resp struct {
			Code int `json:"code"`
			Data struct {
				LastFileID int64 `json:"lastFileId"`
				FileList   []struct {
					FileID     int64  `json:"fileId"`
					Filename   string `json:"filename"`
					Type       int    `json:"type"` // 1=dir
					Size       int64  `json:"size"`
					Etag       string `json:"etag"`
					S3KeyFlag  string `json:"s3KeyFlag"`
					Trashed    int    `json:"trashed"`
					Status     int    `json:"status"`
					PunishFlag int    `json:"punishFlag"`
					UpdateAt   string `json:"updateAt"`
				} `json:"fileList"`
			} `json:"data"`
		}
		ep := fmt.Sprintf("/api/v2/file/list?parentFileId=%s&limit=100", url.QueryEscape(parentID))
		if lastFileID > 0 {
			ep += fmt.Sprintf("&lastFileId=%d", lastFileID)
		}
		if err := p.call(ctx, http.MethodGet, ep, nil, &resp); err != nil {
			return nil, err
		}
		for _, f := range resp.Data.FileList {
			if f.Trashed != 0 || f.Status > 100 || f.PunishFlag != 0 {
				continue
			}
			isDir := f.Type == 1
			childPath := path.Clean(strings.TrimSuffix(relPath, "/") + "/" + f.Filename)
			cacheKey := path.Clean(strings.TrimSuffix(fullPath, "/") + "/" + f.Filename)
			fid := fmt.Sprintf("%d", f.FileID)
			if isDir {
				p.setCache(cacheKey, fid)
			}
			out = append(out, storage.Entry{
				ID:        "p123_" + fid,
				FileID:    fid,
				Name:      f.Filename,
				Path:      childPath,
				IsDir:     isDir,
				SizeByte:  f.Size,
				Size:      storage.FormatBytes(f.Size),
				Mtime:     f.UpdateAt,
				MtimeNs:   storage.ParseAnyTimeNs(f.UpdateAt),
				Hash:      strings.ToLower(strings.TrimSpace(f.Etag)),
				S3KeyFlag: f.S3KeyFlag,
				Kind:      storage.DetectKind(f.Filename, isDir),
			})
		}
		if resp.Data.LastFileID <= 0 || resp.Data.LastFileID == -1 {
			break
		}
		if resp.Data.LastFileID == lastFileID || seenCursors[resp.Data.LastFileID] {
			return nil, fmt.Errorf("123 云盘分页游标重复（lastFileId=%d），为防漏项已中止扫描", resp.Data.LastFileID)
		}
		seenCursors[resp.Data.LastFileID] = true
		lastFileID = resp.Data.LastFileID
		if page == maxPages-1 {
			return nil, fmt.Errorf("123 云盘目录条目过多（超过 %d 页），为防漏项已中止扫描", maxPages)
		}
	}
	return out, nil
}

func (p *Driver) resolveDirID(ctx context.Context, relPath string) (string, error) {
	full := storage.JoinRemote(p.root, relPath)
	if full == "/" || full == "" {
		return "0", nil
	}
	if id, ok := p.getCache(full); ok {
		return id, nil
	}
	curID := "0"
	curPath := "/"
	for _, seg := range strings.Split(strings.Trim(full, "/"), "/") {
		if seg == "" {
			continue
		}
		if seg == "." || seg == ".." || strings.IndexFunc(seg, func(r rune) bool { return r < 0x20 }) >= 0 {
			return "", fmt.Errorf("123pan 路径段非法: %s", seg)
		}
		nextPath := path.Clean(strings.TrimSuffix(curPath, "/") + "/" + seg)
		if cached, ok := p.getCache(nextPath); ok {
			curID = cached
			curPath = nextPath
			continue
		}
		items, err := p.listByParentID(ctx, curID, curPath, curPath)
		if err != nil {
			return "", err
		}
		found := ""
		for _, it := range items {
			if it.IsDir && it.Name == seg {
				found = it.FileID
				break
			}
		}
		if found == "" {
			return "", fmt.Errorf("123pan 目录不存在: %s", nextPath)
		}
		p.setCache(nextPath, found)
		curID = found
		curPath = nextPath
	}
	return curID, nil
}

// EnsureDir creates missing nested directories and returns the final directory ID.
func (p *Driver) EnsureDir(ctx context.Context, relPath string) (string, error) {
	full := storage.JoinRemote(p.root, relPath)
	if full == "/" || full == "" {
		return "0", nil
	}
	if id, ok := p.getCache(full); ok {
		return id, nil
	}
	curID := "0"
	curPath := "/"
	for _, seg := range strings.Split(strings.Trim(full, "/"), "/") {
		if seg == "" {
			continue
		}
		if seg == "." || seg == ".." || strings.IndexFunc(seg, func(r rune) bool { return r < 0x20 }) >= 0 {
			return "", fmt.Errorf("123pan 路径段非法: %s", seg)
		}
		nextPath := path.Clean(strings.TrimSuffix(curPath, "/") + "/" + seg)
		if cached, ok := p.getCache(nextPath); ok {
			curID = cached
			curPath = nextPath
			continue
		}
		items, err := p.listByParentID(ctx, curID, curPath, curPath)
		if err != nil {
			return "", err
		}
		found := ""
		for _, it := range items {
			if it.IsDir && it.Name == seg {
				found = it.FileID
				break
			}
		}
		if found == "" {
			if p.authMode == "web" {
				fid, err := p.webMkdirByParent(ctx, curID, seg)
				if err != nil {
					if retryItems, rerr := p.listByParentID(ctx, curID, curPath, curPath); rerr == nil {
						for _, it := range retryItems {
							if it.IsDir && it.Name == seg && strings.TrimSpace(it.FileID) != "" {
								found = strings.TrimSpace(it.FileID)
								break
							}
						}
					}
					if found == "" {
						return "", err
					}
				} else {
					found = fid
				}
			} else {
				pidInt, _ := strconv.ParseInt(curID, 10, 64)
				var cr struct {
					Data struct {
						DirID int64 `json:"dirID"`
					} `json:"data"`
				}
				if err := p.call(ctx, http.MethodPost, "/upload/v1/file/mkdir", map[string]any{"name": seg, "parentID": pidInt}, &cr); err != nil {
					if retryItems, rerr := p.listByParentID(ctx, curID, curPath, curPath); rerr == nil {
						for _, it := range retryItems {
							if it.IsDir && it.Name == seg && strings.TrimSpace(it.FileID) != "" {
								found = strings.TrimSpace(it.FileID)
								break
							}
						}
					}
					if found == "" {
						return "", err
					}
				} else if cr.Data.DirID <= 0 {
					return "", errors.New("123 云盘创建目录未返回有效 dirID")
				} else {
					found = strconv.FormatInt(cr.Data.DirID, 10)
				}
			}
		}
		p.setCache(nextPath, found)
		curID = found
		curPath = nextPath
	}
	return curID, nil
}

func (p *Driver) Ping(ctx context.Context) (int64, error) {
	start := time.Now()
	_, err := p.List(ctx, "/")
	return storage.MaxInt64(1, time.Since(start).Milliseconds()), err
}

func (p *Driver) List(ctx context.Context, relPath string) ([]storage.Entry, error) {
	cleanRel, err := storage.ValidateRemotePath(relPath, true)
	if err != nil {
		return nil, err
	}
	parentID, err := p.resolveDirID(ctx, cleanRel)
	if err != nil {
		return nil, err
	}
	return p.listByParentID(ctx, parentID, storage.JoinRemote(p.root, cleanRel), cleanRel)
}

func (p *Driver) Mkdir(ctx context.Context, relPath string) error {
	cleanRel, err := storage.ValidateRemotePath(relPath, false)
	if err != nil {
		return err
	}
	if err := storage.ValidateSafeFilename(path.Base(cleanRel)); err != nil {
		return err
	}
	parentID, err := p.resolveDirID(ctx, path.Dir(cleanRel))
	if err != nil {
		return err
	}
	if p.authMode == "web" {
		if _, err := p.webMkdirByParent(ctx, parentID, path.Base(cleanRel)); err != nil {
			return err
		}
		p.invalidateCachePrefix(storage.JoinRemote(p.root, cleanRel))
		return nil
	}
	pidInt, _ := strconv.ParseInt(parentID, 10, 64)
	if err := p.call(ctx, http.MethodPost, "/upload/v1/file/mkdir", map[string]any{"name": path.Base(cleanRel), "parentID": pidInt}, nil); err != nil {
		return err
	}
	p.invalidateCachePrefix(storage.JoinRemote(p.root, cleanRel))
	return nil
}

func (p *Driver) Rename(ctx context.Context, relPath, newName string) error {
	if err := storage.ValidateSafeFilename(newName); err != nil {
		return err
	}
	cleanRel, err := storage.ValidateRemotePath(relPath, false)
	if err != nil {
		return err
	}
	st, err := p.Stat(ctx, cleanRel)
	if err != nil || st.FileID == "" {
		return fmt.Errorf("123 云盘未找到目标文件：%s", cleanRel)
	}
	if p.authMode == "web" {
		if err := p.webRename(ctx, st.FileID, newName); err != nil {
			return err
		}
		p.deleteFileMeta(st.FileID)
		p.invalidateCachePrefix(storage.JoinRemote(p.root, cleanRel))
		p.invalidateCachePrefix(storage.JoinRemote(p.root, path.Join(path.Dir(cleanRel), newName)))
		return nil
	}
	fidInt, _ := strconv.ParseInt(st.FileID, 10, 64)
	if err := p.call(ctx, http.MethodPut, "/api/v1/file/name", map[string]any{"fileId": fidInt, "fileName": newName}, nil); err != nil {
		return err
	}
	p.deleteFileMeta(st.FileID)
	p.invalidateCachePrefix(storage.JoinRemote(p.root, cleanRel))
	p.invalidateCachePrefix(storage.JoinRemote(p.root, path.Join(path.Dir(cleanRel), newName)))
	return nil
}

func (p *Driver) Move(ctx context.Context, srcRel, dstDirRel string) error {
	cleanSrc, err := storage.ValidateRemotePath(srcRel, false)
	if err != nil {
		return err
	}
	cleanDst, err := storage.ValidateRemotePath(dstDirRel, true)
	if err != nil {
		return err
	}
	if cleanDst == cleanSrc || strings.HasPrefix(cleanDst, cleanSrc+"/") {
		return fmt.Errorf("不能将目录移动到自身或其子目录内")
	}
	st, err := p.Stat(ctx, cleanSrc)
	if err != nil || st.FileID == "" {
		return fmt.Errorf("123 云盘未找到源文件：%s", cleanSrc)
	}
	dstID, err := p.resolveDirID(ctx, cleanDst)
	if err != nil {
		return err
	}
	if p.authMode == "web" {
		if err := p.webMove(ctx, st.FileID, dstID); err != nil {
			return err
		}
		p.deleteFileMeta(st.FileID)
		p.invalidateCachePrefix(storage.JoinRemote(p.root, cleanSrc))
		p.invalidateCachePrefix(storage.JoinRemote(p.root, path.Join(cleanDst, path.Base(cleanSrc))))
		return nil
	}
	fidInt, _ := strconv.ParseInt(st.FileID, 10, 64)
	dstIDInt, _ := strconv.ParseInt(dstID, 10, 64)
	if err := p.call(ctx, http.MethodPost, "/api/v1/file/move", map[string]any{"fileIDs": []int64{fidInt}, "toParentFileID": dstIDInt}, nil); err != nil {
		return err
	}
	p.deleteFileMeta(st.FileID)
	p.invalidateCachePrefix(storage.JoinRemote(p.root, cleanSrc))
	p.invalidateCachePrefix(storage.JoinRemote(p.root, path.Join(cleanDst, path.Base(cleanSrc))))
	return nil
}

func (p *Driver) Remove(ctx context.Context, relPaths []string) error {
	if err := storage.ValidateRemovePaths(relPaths); err != nil {
		return err
	}
	ids := make([]int64, 0, len(relPaths))
	idStrs := make([]string, 0, len(relPaths))
	cleanPaths := make([]string, 0, len(relPaths))
	for _, rp := range relPaths {
		cleanRP, err := storage.ValidateRemotePath(rp, false)
		if err != nil {
			return err
		}
		st, err := p.Stat(ctx, cleanRP)
		if err != nil || st.FileID == "" {
			return fmt.Errorf("123 云盘未找到待删除文件：%s", cleanRP)
		}
		fidInt, _ := strconv.ParseInt(st.FileID, 10, 64)
		ids = append(ids, fidInt)
		idStrs = append(idStrs, st.FileID)
		cleanPaths = append(cleanPaths, cleanRP)
	}
	if p.authMode == "web" {
		if err := p.webRemove(ctx, idStrs); err != nil {
			return err
		}
		for _, fid := range idStrs {
			p.deleteFileMeta(fid)
		}
		for _, cp := range cleanPaths {
			p.invalidateCachePrefix(storage.JoinRemote(p.root, cp))
		}
		return nil
	}
	if err := p.call(ctx, http.MethodPost, "/api/v1/file/trash", map[string]any{"fileIDs": ids}, nil); err != nil {
		return err
	}
	for _, fid := range idStrs {
		p.deleteFileMeta(fid)
	}
	for _, cp := range cleanPaths {
		p.invalidateCachePrefix(storage.JoinRemote(p.root, cp))
	}
	return nil
}

func (p *Driver) Stat(ctx context.Context, relPath string) (storage.Entry, error) {
	cleanRel, err := storage.ValidateRemotePath(relPath, true)
	if err != nil {
		return storage.Entry{}, err
	}
	if cleanRel == "/" {
		fid := "0"
		if strings.Trim(p.root, "/") != "" {
			if resolved, rerr := p.resolveDirID(ctx, "/"); rerr == nil && resolved != "" {
				fid = resolved
			}
		}
		return storage.Entry{FileID: fid, Name: "/", Path: "/", IsDir: true, Kind: "folder"}, nil
	}
	parentItems, err := p.List(ctx, path.Dir(cleanRel))
	if err != nil {
		return storage.Entry{}, err
	}
	base := path.Base(cleanRel)
	for _, it := range parentItems {
		if it.Name == base {
			return it, nil
		}
	}
	return storage.Entry{}, os.ErrNotExist
}

func (p *Driver) OpenRead(ctx context.Context, relPath string) (io.ReadCloser, int64, error) {
	u, _, err := p.ResolveDirectURL(ctx, relPath, "")
	if err != nil {
		return nil, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, 0, storage.SanitizeNetErr(err)
	}
	req.Header.Set("User-Agent", "Cirro/2.0 (SmartStrm-Compatible)")
	req.Header.Set("Referer", p.webOrigin()+"/")
	resp, err := p.streamClient.Do(req)
	if err != nil {
		return nil, 0, storage.SanitizeNetErr(err)
	}
	if resp.StatusCode >= 400 {
		drainAndClose(resp.Body)
		return nil, 0, fmt.Errorf("123 云盘下载失败（HTTP %d）", resp.StatusCode)
	}
	return resp.Body, resp.ContentLength, nil
}

func (p *Driver) WriteStream(ctx context.Context, relPath string, size int64, r io.Reader, overwrite bool) (storage.Entry, error) {
	if p.authMode == "web" {
		return p.webWriteStream(ctx, relPath, size, r, overwrite)
	}
	return storage.Entry{}, fmt.Errorf("123 云盘开放接口暂不支持直接上传文件，请改用账号密码/扫码 Web 模式、分享转存、秒传探测或离线下载")
}

func (p *Driver) ResolveDirectURL(ctx context.Context, relPath, fileID string) (string, time.Duration, error) {
	fileID = strings.TrimPrefix(strings.TrimSpace(fileID), "p123_")
	if p.authMode == "web" {
		return p.webResolveDirectURL(ctx, relPath, fileID)
	}
	if fileID == "" && relPath != "" {
		st, err := p.Stat(ctx, relPath)
		if err != nil {
			return "", 0, fmt.Errorf("123 云盘未找到文件：%s (%w)", relPath, err)
		}
		fileID = st.FileID
	}
	if fileID == "" {
		return "", 0, fmt.Errorf("123 云盘缺少有效文件 ID：%s", relPath)
	}
	var resp struct {
		Code int `json:"code"`
		Data struct {
			DownloadURL string `json:"downloadUrl"`
		} `json:"data"`
	}
	if err := p.call(ctx, http.MethodGet, "/api/v1/file/download_info?fileId="+url.QueryEscape(fileID), nil, &resp); err != nil {
		return "", 0, err
	}
	if resp.Data.DownloadURL == "" {
		return "", 0, fmt.Errorf("123 云盘未返回有效直链，请检查授权令牌是否已过期")
	}
	return resp.Data.DownloadURL, computeSignedURLTTL(resp.Data.DownloadURL, 10*time.Minute), nil
}

// GetQuota queries storage space usage via Web /b/api/user/info or OpenAPI /api/v1/user/info.
func (p *Driver) GetQuota(ctx context.Context) (storage.QuotaInfo, error) {
	if p.authMode == "web" {
		return p.webGetQuota(ctx)
	}
	var resp struct {
		Data struct {
			SpaceUsed      int64 `json:"spaceUsed"`
			SpacePermanent int64 `json:"spacePermanent"`
			SpaceTemp      int64 `json:"spaceTemp"`
		} `json:"data"`
	}
	if err := p.call(ctx, http.MethodGet, "/api/v1/user/info", nil, &resp); err != nil {
		return storage.QuotaInfo{}, err
	}
	total := resp.Data.SpacePermanent + resp.Data.SpaceTemp
	free := total - resp.Data.SpaceUsed
	if free < 0 {
		free = 0
	}
	return storage.QuotaInfo{
		TotalBytes: total,
		UsedBytes:  resp.Data.SpaceUsed,
		FreeBytes:  free,
		CheckedAt:  time.Now(),
	}, nil
}
