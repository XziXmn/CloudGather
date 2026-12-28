package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func httpClient(timeoutSec int) *http.Client {
	if timeoutSec <= 0 {
		timeoutSec = 30
	}
	return &http.Client{Timeout: time.Duration(timeoutSec) * time.Second}
}

var (
	streamTrMu    sync.Mutex
	streamTrCache = make(map[int]*http.Transport)
)

// streamHTTPClient removes whole-request Client.Timeout while keeping native HTTP/2 enabled so
// cloud CDN downloads are not aborted mid-body and work reliably with HTTP/2-capable edge nodes.
// Transports are pooled by timeoutSec to avoid leaking idle connection pools per OpenDriver call.
func streamHTTPClient(timeoutSec int) *http.Client {
	if timeoutSec <= 0 {
		timeoutSec = 30
	}
	streamTrMu.Lock()
	tr, ok := streamTrCache[timeoutSec]
	if !ok {
		tr = http.DefaultTransport.(*http.Transport).Clone()
		tr.DialContext = (&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}).DialContext
		tr.TLSHandshakeTimeout = 15 * time.Second
		tr.ResponseHeaderTimeout = time.Duration(timeoutSec) * time.Second
		streamTrCache[timeoutSec] = tr
	}
	streamTrMu.Unlock()
	return &http.Client{Transport: tr}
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
	return &OpenListDriver{
		base:         strings.TrimRight(cfg.Host, "/"),
		username:     cfg.Username,
		password:     cfg.Password,
		token:        cfg.Token,
		publicURL:    strings.TrimRight(cfg.PublicURL, "/"),
		root:         cfg.RootPath,
		client:       httpClient(cfg.TimeoutSec),
		streamClient: streamHTTPClient(cfg.TimeoutSec),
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
			if ctx.Err() == nil && retries < len(backoffs) {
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
		if (isTransientOpenListHTTP(resp.StatusCode) || (parsedProbe && isTransientOpenListBiz(probe.Code, probe.Message))) && retries < len(backoffs) {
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
		// Even when out == nil (Mkdir/Rename/Move/Remove/RefreshDir), verify OpenList business code.
		if parsedProbe && probe.Code != 0 && probe.Code != 200 {
			return fmt.Errorf("OpenList 操作失败（错误码 %d）：%s", probe.Code, probe.Message)
		}
		return nil
	}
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
					ID       string `json:"id"`
					Name     string `json:"name"`
					Size     int64  `json:"size"`
					IsDir    bool   `json:"is_dir"`
					Modified string `json:"modified"`
					Thumb    string `json:"thumb"`
				} `json:"content"`
			} `json:"data"`
		}
		if err := o.postJSON(ctx, "/api/fs/list", map[string]any{"path": full, "page": page, "per_page": perPage, "refresh": false}, &resp); err != nil {
			return nil, err
		}
		if resp.Code != 200 {
			return nil, fmt.Errorf("openlist error %d: %s", resp.Code, resp.Message)
		}
		added := 0
		for _, it := range resp.Data.Content {
			key := it.ID + "|" + it.Name + "|" + fmt.Sprintf("%t", it.IsDir)
			if seenKeys[key] {
				continue
			}
			seenKeys[key] = true
			added++
			child := path.Clean(strings.TrimSuffix(relPath, "/") + "/" + it.Name)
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
				Kind:     DetectKind(it.Name, it.IsDir),
			})
		}
		if len(resp.Data.Content) == 0 || (page > 1 && added == 0) {
			break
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
	return o.postJSON(ctx, "/api/fs/mkdir", map[string]any{"path": joinRemote(o.root, relPath)}, nil)
}

func (o *OpenListDriver) Rename(ctx context.Context, relPath, newName string) error {
	if err := ValidateSafeFilename(newName); err != nil {
		return err
	}
	cleanRel, err := ValidateRemotePath(relPath, false)
	if err != nil {
		return err
	}
	return o.postJSON(ctx, "/api/fs/rename", map[string]any{"path": joinRemote(o.root, cleanRel), "name": newName}, nil)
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
	return o.postJSON(ctx, "/api/fs/move", map[string]any{
		"src_dir": path.Dir(joinRemote(o.root, cleanSrc)),
		"dst_dir": joinRemote(o.root, cleanDst),
		"names":   []string{path.Base(cleanSrc)},
	}, nil)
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
		if err := o.postJSON(ctx, "/api/fs/remove", map[string]any{"dir": dir, "names": names}, nil); err != nil {
			return err
		}
	}
	return nil
}

func (o *OpenListDriver) Stat(ctx context.Context, relPath string) (Entry, error) {
	var resp struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			ID       string `json:"id"`
			Name     string `json:"name"`
			Size     int64  `json:"size"`
			IsDir    bool   `json:"is_dir"`
			Modified string `json:"modified"`
			Thumb    string `json:"thumb"`
			RawURL   string `json:"raw_url"`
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
	resp, err := o.streamClient.Do(req)
	if err != nil {
		return nil, 0, sanitizeNetErr(err)
	}
	if resp.StatusCode >= 400 {
		_ = resp.Body.Close()
		return nil, 0, fmt.Errorf("openlist read HTTP %d", resp.StatusCode)
	}
	return resp.Body, resp.ContentLength, nil
}

func (o *OpenListDriver) WriteStream(ctx context.Context, relPath string, size int64, r io.Reader, overwrite bool) (Entry, error) {
	if !overwrite {
		if existing, err := o.Stat(ctx, relPath); err == nil {
			return existing, nil
		}
	}
	tok, err := o.getToken(ctx)
	if err != nil {
		return Entry{}, err
	}
	full := joinRemote(o.root, relPath)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, o.base+"/api/fs/put", r)
	if err != nil {
		return Entry{}, err
	}
	req.ContentLength = size
	req.Header.Set("File-Path", url.PathEscape(full))
	if tok != "" {
		req.Header.Set("Authorization", tok)
	}
	resp, err := o.streamClient.Do(req)
	if err != nil {
		return Entry{}, sanitizeNetErr(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		o.mu.Lock()
		if o.token == tok {
			o.token = ""
		}
		o.mu.Unlock()
		return Entry{}, fmt.Errorf("OpenList 令牌已失效（HTTP 401）")
	}
	if resp.StatusCode >= 400 {
		return Entry{}, fmt.Errorf("OpenList 上传失败（HTTP %d）", resp.StatusCode)
	}
	var bodyResp struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	if raw, rerr := io.ReadAll(io.LimitReader(resp.Body, 4096)); rerr == nil && len(raw) > 0 {
		if json.Unmarshal(raw, &bodyResp) == nil && bodyResp.Code != 0 && bodyResp.Code != 200 {
			if bodyResp.Code == 401 {
				o.mu.Lock()
				if o.token == tok {
					o.token = ""
				}
				o.mu.Unlock()
			}
			return Entry{}, fmt.Errorf("OpenList 上传失败（错误码 %d）：%s", bodyResp.Code, bodyResp.Message)
		}
	}
	return Entry{Name: path.Base(relPath), Path: relPath, SizeByte: size, Size: store.FormatBytes(size), Kind: DetectKind(path.Base(relPath), false)}, nil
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
	return resp.Data.RawURL, 10 * time.Minute, nil
}

/* ---------------- WebDAV Driver ---------------- */

type WebDAVDriver struct {
	base         string
	basePath     string
	user         string
	pass         string
	root         string
	strmMode     string // proxy | direct
	client       *http.Client
	streamClient *http.Client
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
	return &WebDAVDriver{
		base:         base,
		basePath:     basePath,
		user:         cfg.Username,
		pass:         cfg.Password,
		root:         cfg.RootPath,
		strmMode:     mode,
		client:       httpClient(cfg.TimeoutSec),
		streamClient: streamHTTPClient(cfg.TimeoutSec),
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
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("WebDAV 读取目录失败（HTTP %d，请检查地址与账号密码）", resp.StatusCode)
	}
	out := make([]Entry, 0)
	baseFull := strings.TrimSuffix(path.Clean(w.basePath+joinRemote(w.root, relPath)), "/")
	if baseFull == "" {
		baseFull = "/"
	}
	dec := xml.NewDecoder(io.LimitReader(resp.Body, maxWebDAVXMLBytes))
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
		out = append(out, Entry{
			ID:       "wd_" + name,
			Name:     name,
			Path:     child,
			IsDir:    isDir,
			SizeByte: size,
			Size:     store.FormatBytes(size),
			Mtime:    chosen.LastModified,
			MtimeNs:  parseAnyTimeNs(chosen.LastModified),
			Kind:     DetectKind(name, isDir),
		})
		if len(out) >= maxWebDAVListEntries {
			return out, nil
		}
	}
	if !sawMultistatus {
		return nil, fmt.Errorf("WebDAV 返回数据格式异常：缺少 multistatus 根节点")
	}
	return out, nil
}

func (w *WebDAVDriver) Mkdir(ctx context.Context, relPath string) error {
	resp, err := w.do(ctx, "MKCOL", relPath, nil, nil)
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
		if hresp.StatusCode >= 400 {
			return Entry{}, fmt.Errorf("WebDAV 读取文件信息失败（HTTP %d）", hresp.StatusCode)
		}
		size := hresp.ContentLength
		if size < 0 {
			size = 0
		}
		mtime := hresp.Header.Get("Last-Modified")
		name := path.Base(relPath)
		return Entry{
			Name:     name,
			Path:     relPath,
			IsDir:    false,
			SizeByte: size,
			Size:     store.FormatBytes(size),
			Mtime:    mtime,
			MtimeNs:  parseAnyTimeNs(mtime),
			Kind:     DetectKind(name, false),
		}, nil
	}
	defer resp.Body.Close()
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
		return Entry{
			ID:       "wd_" + name,
			Name:     name,
			Path:     relPath,
			IsDir:    isDir,
			SizeByte: size,
			Size:     store.FormatBytes(size),
			Mtime:    chosen.LastModified,
			MtimeNs:  parseAnyTimeNs(chosen.LastModified),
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
	resp, err := w.doStream(ctx, http.MethodGet, relPath, nil, -1, nil)
	if err != nil {
		return nil, 0, err
	}
	if resp.StatusCode >= 400 {
		_ = resp.Body.Close()
		return nil, 0, fmt.Errorf("WebDAV 下载失败（HTTP %d）", resp.StatusCode)
	}
	return resp.Body, resp.ContentLength, nil
}

func (w *WebDAVDriver) ensureParentDirs(ctx context.Context, relPath string) {
	dir := path.Clean(path.Dir(relPath))
	if dir == "." || dir == "/" || dir == "" {
		return
	}
	cur := ""
	for _, seg := range strings.Split(strings.Trim(dir, "/"), "/") {
		if seg == "" {
			continue
		}
		cur += "/" + seg
		_ = w.Mkdir(ctx, cur)
	}
}

func (w *WebDAVDriver) WriteStream(ctx context.Context, relPath string, size int64, r io.Reader, overwrite bool) (Entry, error) {
	if !overwrite {
		if existing, err := w.Stat(ctx, relPath); err == nil {
			return existing, nil
		}
	}
	w.ensureParentDirs(ctx, relPath)
	resp, err := w.doStream(ctx, http.MethodPut, relPath, r, size, nil)
	if err != nil {
		return Entry{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return Entry{}, fmt.Errorf("WebDAV 上传失败（HTTP %d）", resp.StatusCode)
	}
	return Entry{Name: path.Base(relPath), Path: relPath, SizeByte: size, Size: store.FormatBytes(size), Kind: DetectKind(path.Base(relPath), false)}, nil
}

func (w *WebDAVDriver) ResolveDirectURL(ctx context.Context, relPath, fileID string) (string, time.Duration, error) {
	rawURL := w.reqURL(relPath)
	if w.strmMode == "direct" {
		if w.user != "" || w.pass != "" {
			if u, err := url.Parse(rawURL); err == nil {
				u.User = url.UserPassword(w.user, w.pass)
				return u.String(), 15 * time.Minute, nil
			}
		}
		return rawURL, 15 * time.Minute, nil
	}
	// Proxy-resolve mode (SmartStrm v0.4.15): probe HEAD, then GET Range 0-0 without auto-following redirects.
	probeClient := &http.Client{
		Timeout: 10 * time.Second,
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
		if resp.StatusCode >= 300 && resp.StatusCode < 400 && (strings.HasPrefix(loc, "http://") || strings.HasPrefix(loc, "https://")) {
			return loc, 10 * time.Minute, nil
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

/* ---------------- 123 OpenAPI & Guangya OpenAPI Drivers ---------------- */

type Pan123Driver struct {
	base         string
	clientID     string
	clientSecret string
	root         string
	client       *http.Client
	streamClient *http.Client
	tokenMu      sync.Mutex
	mu           sync.RWMutex
	token        string
	tokenExp     time.Time
	idCache      map[string]string
}

func NewPan123Driver(cfg store.StorageConfig) *Pan123Driver {
	base := strings.TrimRight(cfg.Host, "/")
	if base == "" {
		base = "https://open-api.123pan.com"
	}
	return &Pan123Driver{
		base:         base,
		clientID:     cfgExtraStr(cfg, "client_id", ""),
		clientSecret: cfgExtraStr(cfg, "client_secret", ""),
		token:        cfg.Token,
		root:         cfg.RootPath,
		client:       httpClient(cfg.TimeoutSec),
		streamClient: streamHTTPClient(cfg.TimeoutSec),
		idCache:      map[string]string{"/": "0", "": "0"},
	}
}

func (p *Pan123Driver) ensureToken(ctx context.Context) (string, error) {
	p.mu.RLock()
	tok, exp := p.token, p.tokenExp
	p.mu.RUnlock()
	if tok != "" && (exp.IsZero() || time.Now().Before(exp)) {
		return tok, nil
	}
	if p.clientID == "" || p.clientSecret == "" {
		return tok, nil
	}
	p.tokenMu.Lock()
	defer p.tokenMu.Unlock()
	// Double-check after acquiring refresh lock.
	p.mu.RLock()
	tok, exp = p.token, p.tokenExp
	p.mu.RUnlock()
	if tok != "" && (exp.IsZero() || time.Now().Before(exp)) {
		return tok, nil
	}
	raw, _ := json.Marshal(map[string]string{"clientID": p.clientID, "clientSecret": p.clientSecret})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.base+"/api/v1/access_token", bytes.NewReader(raw))
	if err != nil {
		return "", sanitizeNetErr(err)
	}
	req.Header.Set("Platform", "open_platform")
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.client.Do(req)
	if err != nil {
		return "", sanitizeNetErr(err)
	}
	defer resp.Body.Close()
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
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return "", err
	}
	if out.Code != 0 || out.Data.AccessToken == "" {
		return "", fmt.Errorf("123 云盘获取令牌失败（错误码 %d）：%s", out.Code, out.Message)
	}
	expTime := time.Now().Add(2 * time.Hour)
	if ns := parseAnyTimeNs(out.Data.ExpiredAt); ns > 0 {
		expTime = time.Unix(0, ns).Add(-5 * time.Minute)
	}
	p.mu.Lock()
	p.token = out.Data.AccessToken
	p.tokenExp = expTime
	p.mu.Unlock()
	return out.Data.AccessToken, nil
}

func (p *Pan123Driver) getCache(key string) (string, bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	v, ok := p.idCache[key]
	return v, ok
}

func (p *Pan123Driver) setCache(key, val string) {
	p.mu.Lock()
	if len(p.idCache) >= 4096 {
		p.idCache = map[string]string{"/": "0", "": "0"}
	}
	p.idCache[key] = val
	p.mu.Unlock()
}

func (p *Pan123Driver) invalidateCachePrefix(fullPath string) {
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

func (p *Pan123Driver) Type() string { return "pan123" }

func (p *Pan123Driver) call(ctx context.Context, method, endpoint string, body any, out any) error {
	var bodyBytes []byte
	if body != nil {
		bodyBytes, _ = json.Marshal(body)
	}
	for attempt := 0; attempt < 2; attempt++ {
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
			return sanitizeNetErr(err)
		}
		req.Header.Set("Platform", "open_platform")
		req.Header.Set("Content-Type", "application/json")
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		resp, err := p.client.Do(req)
		if err != nil {
			return sanitizeNetErr(err)
		}
		rawResp, rerr := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		_ = resp.Body.Close()
		if rerr != nil {
			return rerr
		}
		var status struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		}
		parsedStatus := json.Unmarshal(rawResp, &status) == nil
		if (resp.StatusCode == http.StatusUnauthorized || (parsedStatus && status.Code == 401)) && attempt == 0 && p.clientID != "" && p.clientSecret != "" {
			p.mu.Lock()
			if p.token == tok {
				p.token = ""
				p.tokenExp = time.Time{}
			}
			p.mu.Unlock()
			continue
		}
		if resp.StatusCode >= 400 {
			return fmt.Errorf("123 云盘请求失败（HTTP %d）", resp.StatusCode)
		}
		if parsedStatus && status.Code != 0 {
			return fmt.Errorf("123 云盘接口错误（错误码 %d）：%s", status.Code, status.Message)
		}
		if out != nil {
			return json.Unmarshal(rawResp, out)
		}
		return nil
	}
	return fmt.Errorf("123 云盘鉴权失败，请检查 Client ID / Client Secret 或 AccessToken")
}

func (p *Pan123Driver) Ping(ctx context.Context) (int64, error) {
	start := time.Now()
	_, err := p.List(ctx, "/")
	return maxInt64(1, time.Since(start).Milliseconds()), err
}

func (p *Pan123Driver) listByParentID(ctx context.Context, parentID, fullPath, relPath string) ([]Entry, error) {
	var out []Entry
	lastFileID := int64(0)
	seenCursors := make(map[int64]bool)
	for page := 0; page < 50; page++ {
		var resp struct {
			Code int `json:"code"`
			Data struct {
				LastFileID int64 `json:"lastFileId"`
				FileList   []struct {
					FileID   int64  `json:"fileId"`
					Filename string `json:"filename"`
					Type     int    `json:"type"` // 1=dir
					Size     int64  `json:"size"`
					Trashed  int    `json:"trashed"`
					UpdateAt string `json:"updateAt"`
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
			if f.Trashed != 0 {
				continue
			}
			isDir := f.Type == 1
			childPath := path.Clean(strings.TrimSuffix(relPath, "/") + "/" + f.Filename)
			cacheKey := path.Clean(strings.TrimSuffix(fullPath, "/") + "/" + f.Filename)
			fid := fmt.Sprintf("%d", f.FileID)
			if isDir {
				p.setCache(cacheKey, fid)
			}
			out = append(out, Entry{
				ID:       "p123_" + fid,
				FileID:   fid,
				Name:     f.Filename,
				Path:     childPath,
				IsDir:    isDir,
				SizeByte: f.Size,
				Size:     store.FormatBytes(f.Size),
				Mtime:    f.UpdateAt,
				MtimeNs:  parseAnyTimeNs(f.UpdateAt),
				Kind:     DetectKind(f.Filename, isDir),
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
		if page == 49 {
			return nil, fmt.Errorf("123 云盘目录条目过多（超过 50 页），为防漏项已中止扫描")
		}
	}
	return out, nil
}

func (p *Pan123Driver) resolveDirID(ctx context.Context, relPath string) (string, error) {
	full := joinRemote(p.root, relPath)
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

func (p *Pan123Driver) List(ctx context.Context, relPath string) ([]Entry, error) {
	cleanRel, err := ValidateRemotePath(relPath, true)
	if err != nil {
		return nil, err
	}
	parentID, err := p.resolveDirID(ctx, cleanRel)
	if err != nil {
		return nil, err
	}
	return p.listByParentID(ctx, parentID, joinRemote(p.root, cleanRel), cleanRel)
}

func (p *Pan123Driver) Mkdir(ctx context.Context, relPath string) error {
	cleanRel, err := ValidateRemotePath(relPath, false)
	if err != nil {
		return err
	}
	parentID, err := p.resolveDirID(ctx, path.Dir(cleanRel))
	if err != nil {
		return err
	}
	pidInt, _ := strconv.ParseInt(parentID, 10, 64)
	if err := p.call(ctx, http.MethodPost, "/upload/v1/file/mkdir", map[string]any{"name": path.Base(cleanRel), "parentID": pidInt}, nil); err != nil {
		return err
	}
	p.invalidateCachePrefix(joinRemote(p.root, cleanRel))
	return nil
}
func (p *Pan123Driver) Rename(ctx context.Context, relPath, newName string) error {
	if err := ValidateSafeFilename(newName); err != nil {
		return err
	}
	cleanRel, err := ValidateRemotePath(relPath, false)
	if err != nil {
		return err
	}
	st, err := p.Stat(ctx, cleanRel)
	if err != nil || st.FileID == "" {
		return fmt.Errorf("123 云盘未找到目标文件：%s", cleanRel)
	}
	if err := p.call(ctx, http.MethodPut, "/api/v1/file/rename", map[string]any{"renameList": []string{st.FileID + "|" + newName}}, nil); err != nil {
		return err
	}
	p.invalidateCachePrefix(joinRemote(p.root, cleanRel))
	return nil
}
func (p *Pan123Driver) Move(ctx context.Context, srcRel, dstDirRel string) error {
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
	st, err := p.Stat(ctx, cleanSrc)
	if err != nil || st.FileID == "" {
		return fmt.Errorf("123 云盘未找到源文件：%s", cleanSrc)
	}
	dstID, err := p.resolveDirID(ctx, cleanDst)
	if err != nil {
		return err
	}
	fidInt, _ := strconv.ParseInt(st.FileID, 10, 64)
	dstIDInt, _ := strconv.ParseInt(dstID, 10, 64)
	if err := p.call(ctx, http.MethodPost, "/api/v1/file/move", map[string]any{"fileIDs": []int64{fidInt}, "toParentFileID": dstIDInt}, nil); err != nil {
		return err
	}
	p.invalidateCachePrefix(joinRemote(p.root, cleanSrc))
	return nil
}
func (p *Pan123Driver) Remove(ctx context.Context, relPaths []string) error {
	if err := ValidateRemovePaths(relPaths); err != nil {
		return err
	}
	ids := make([]int64, 0, len(relPaths))
	cleanPaths := make([]string, 0, len(relPaths))
	for _, rp := range relPaths {
		cleanRP, err := ValidateRemotePath(rp, false)
		if err != nil {
			return err
		}
		st, err := p.Stat(ctx, cleanRP)
		if err != nil || st.FileID == "" {
			return fmt.Errorf("123 云盘未找到待删除文件：%s", cleanRP)
		}
		fidInt, _ := strconv.ParseInt(st.FileID, 10, 64)
		ids = append(ids, fidInt)
		cleanPaths = append(cleanPaths, cleanRP)
	}
	if err := p.call(ctx, http.MethodPost, "/api/v1/file/trash", map[string]any{"fileIDs": ids}, nil); err != nil {
		return err
	}
	for _, cp := range cleanPaths {
		p.invalidateCachePrefix(joinRemote(p.root, cp))
	}
	return nil
}
func (p *Pan123Driver) Stat(ctx context.Context, relPath string) (Entry, error) {
	cleanRel, err := ValidateRemotePath(relPath, true)
	if err != nil {
		return Entry{}, err
	}
	if cleanRel == "/" {
		return Entry{FileID: "0", Name: "/", Path: "/", IsDir: true, Kind: "folder"}, nil
	}
	parentItems, err := p.List(ctx, path.Dir(cleanRel))
	if err != nil {
		return Entry{}, err
	}
	base := path.Base(relPath)
	for _, it := range parentItems {
		if it.Name == base {
			return it, nil
		}
	}
	return Entry{}, os.ErrNotExist
}
func (p *Pan123Driver) OpenRead(ctx context.Context, relPath string) (io.ReadCloser, int64, error) {
	u, _, err := p.ResolveDirectURL(ctx, relPath, "")
	if err != nil {
		return nil, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", "Cirro/2.0 (SmartStrm-Compatible)")
	resp, err := p.streamClient.Do(req)
	if err != nil {
		return nil, 0, sanitizeNetErr(err)
	}
	if resp.StatusCode >= 400 {
		_ = resp.Body.Close()
		return nil, 0, fmt.Errorf("123 云盘下载失败（HTTP %d）", resp.StatusCode)
	}
	return resp.Body, resp.ContentLength, nil
}
func (p *Pan123Driver) WriteStream(ctx context.Context, relPath string, size int64, r io.Reader, overwrite bool) (Entry, error) {
	return Entry{}, fmt.Errorf("123 云盘开放接口暂不支持直接上传文件，请改用 OpenList 挂载或将其作为来源盘生成 STRM")
}
func (p *Pan123Driver) ResolveDirectURL(ctx context.Context, relPath, fileID string) (string, time.Duration, error) {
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
	return resp.Data.DownloadURL, 10 * time.Minute, nil
}

type GuangyaDriver struct {
	base         string
	token        string
	root         string
	client       *http.Client
	streamClient *http.Client
	mu           sync.RWMutex
	idCache      map[string]string
}

func NewGuangyaDriver(cfg store.StorageConfig) *GuangyaDriver {
	base := strings.TrimRight(cfg.Host, "/")
	if base == "" {
		base = "https://openapi.guangyapan.com"
	}
	return &GuangyaDriver{
		base:         base,
		token:        cfg.Token,
		root:         cfg.RootPath,
		client:       httpClient(cfg.TimeoutSec),
		streamClient: streamHTTPClient(cfg.TimeoutSec),
		idCache:      map[string]string{"/": "", "": ""},
	}
}

func (g *GuangyaDriver) getCache(key string) (string, bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	v, ok := g.idCache[key]
	return v, ok
}

func (g *GuangyaDriver) setCache(key, val string) {
	g.mu.Lock()
	if len(g.idCache) >= 4096 {
		g.idCache = map[string]string{"/": "", "": ""}
	}
	g.idCache[key] = val
	g.mu.Unlock()
}

func (g *GuangyaDriver) Type() string { return "guangya" }

func (g *GuangyaDriver) call(ctx context.Context, endpoint string, body any, out any) error {
	raw, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.base+endpoint, bytes.NewReader(raw))
	if err != nil {
		return sanitizeNetErr(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("traceparent", newTraceparent())
	if g.token != "" {
		req.Header.Set("Authorization", "Bearer "+g.token)
	}
	resp, err := g.client.Do(req)
	if err != nil {
		return sanitizeNetErr(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("光鸭云盘请求失败（HTTP %d）", resp.StatusCode)
	}
	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return err
	}
	var status struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Msg     string `json:"msg"`
	}
	if json.Unmarshal(rawResp, &status) == nil && status.Code != 0 {
		msg := status.Message
		if msg == "" {
			msg = status.Msg
		}
		return fmt.Errorf("光鸭云盘接口错误（错误码 %d）：%s", status.Code, msg)
	}
	if out != nil {
		return json.Unmarshal(rawResp, out)
	}
	return nil
}

func (g *GuangyaDriver) Ping(ctx context.Context) (int64, error) {
	start := time.Now()
	_, err := g.List(ctx, "/")
	return maxInt64(1, time.Since(start).Milliseconds()), err
}

func (g *GuangyaDriver) listByParentID(ctx context.Context, parentID, fullPath, relPath string) ([]Entry, error) {
	const pageSize = 200
	out := make([]Entry, 0)
	seenIDs := make(map[string]bool)
	seenCursors := make(map[string]bool)
	cursor := ""
	for page := 1; page <= 50; page++ {
		var resp struct {
			Data struct {
				Items []struct {
					FileID     string `json:"file_id"`
					Name       string `json:"name"`
					Size       int64  `json:"size"`
					IsDir      bool   `json:"is_dir"`
					UpdatedAt  string `json:"updated_at"`
					ModifyTime string `json:"modify_time"`
					Thumb      string `json:"thumb_url"`
				} `json:"items"`
				NextCursor string `json:"next_cursor"`
				Marker     string `json:"marker"`
				HasMore    bool   `json:"has_more"`
				Total      int    `json:"total"`
			} `json:"data"`
		}
		payload := map[string]any{"parent_id": parentID, "page": page, "page_size": pageSize}
		if cursor != "" {
			payload["cursor"] = cursor
			payload["marker"] = cursor
		}
		if err := g.call(ctx, "/openapi/v1/file/get_file_list", payload, &resp); err != nil {
			return nil, err
		}
		added := 0
		for _, it := range resp.Data.Items {
			key := it.FileID + "|" + it.Name
			if seenIDs[key] {
				continue
			}
			seenIDs[key] = true
			added++
			childPath := path.Clean(strings.TrimSuffix(relPath, "/") + "/" + it.Name)
			cacheKey := path.Clean(strings.TrimSuffix(fullPath, "/") + "/" + it.Name)
			if it.IsDir {
				g.setCache(cacheKey, it.FileID)
			}
			mt := it.ModifyTime
			if mt == "" {
				mt = it.UpdatedAt
			}
			out = append(out, Entry{
				ID:       "gy_" + it.FileID,
				FileID:   it.FileID,
				Name:     it.Name,
				Path:     childPath,
				IsDir:    it.IsDir,
				SizeByte: it.Size,
				Size:     store.FormatBytes(it.Size),
				Mtime:    mt,
				MtimeNs:  parseAnyTimeNs(mt),
				ThumbURL: it.Thumb,
				Kind:     DetectKind(it.Name, it.IsDir),
			})
		}
		nextCur := strings.TrimSpace(resp.Data.NextCursor)
		if nextCur == "" {
			nextCur = strings.TrimSpace(resp.Data.Marker)
		}
		if nextCur != "" {
			if seenCursors[nextCur] {
				return nil, fmt.Errorf("光鸭云盘分页游标重复，为防漏项已中止扫描")
			}
			seenCursors[nextCur] = true
			cursor = nextCur
			continue
		}
		if !resp.Data.HasMore && (resp.Data.Total <= 0 || len(out) >= resp.Data.Total) {
			break
		}
		if len(resp.Data.Items) == 0 || (page > 1 && added == 0) {
			break
		}
		if page == 50 {
			return nil, fmt.Errorf("光鸭云盘目录条目过多（超过 50 页），为防漏项已中止扫描")
		}
	}
	return out, nil
}

func (g *GuangyaDriver) resolveDirID(ctx context.Context, relPath string) (string, error) {
	full := joinRemote(g.root, relPath)
	if full == "/" || full == "" {
		return "", nil
	}
	if id, ok := g.getCache(full); ok {
		return id, nil
	}
	curID := ""
	curPath := "/"
	for _, seg := range strings.Split(strings.Trim(full, "/"), "/") {
		if seg == "" {
			continue
		}
		nextPath := path.Clean(strings.TrimSuffix(curPath, "/") + "/" + seg)
		if cached, ok := g.getCache(nextPath); ok {
			curID = cached
			curPath = nextPath
			continue
		}
		items, err := g.listByParentID(ctx, curID, curPath, curPath)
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
			return "", fmt.Errorf("光鸭云盘目录不存在：%s", nextPath)
		}
		g.setCache(nextPath, found)
		curID = found
		curPath = nextPath
	}
	return curID, nil
}

func (g *GuangyaDriver) List(ctx context.Context, relPath string) ([]Entry, error) {
	cleanRel, err := ValidateRemotePath(relPath, true)
	if err != nil {
		return nil, err
	}
	parentID, err := g.resolveDirID(ctx, cleanRel)
	if err != nil {
		return nil, err
	}
	return g.listByParentID(ctx, parentID, joinRemote(g.root, cleanRel), cleanRel)
}

func (g *GuangyaDriver) Mkdir(ctx context.Context, relPath string) error {
	return fmt.Errorf("光鸭云盘目前仅支持只读访问")
}
func (g *GuangyaDriver) Rename(ctx context.Context, relPath, newName string) error {
	return fmt.Errorf("光鸭云盘目前仅支持只读访问")
}
func (g *GuangyaDriver) Move(ctx context.Context, srcRel, dstDirRel string) error {
	return fmt.Errorf("光鸭云盘目前仅支持只读访问")
}
func (g *GuangyaDriver) Remove(ctx context.Context, relPaths []string) error {
	return fmt.Errorf("光鸭云盘目前仅支持只读访问")
}
func (g *GuangyaDriver) Stat(ctx context.Context, relPath string) (Entry, error) {
	cleanRel, err := ValidateRemotePath(relPath, true)
	if err != nil {
		return Entry{}, err
	}
	if cleanRel == "/" {
		return Entry{FileID: "", Name: "/", Path: "/", IsDir: true, Kind: "folder"}, nil
	}
	parentItems, err := g.List(ctx, path.Dir(cleanRel))
	if err != nil {
		return Entry{}, err
	}
	base := path.Base(cleanRel)
	for _, it := range parentItems {
		if it.Name == base {
			return it, nil
		}
	}
	return Entry{}, os.ErrNotExist
}
func (g *GuangyaDriver) OpenRead(ctx context.Context, relPath string) (io.ReadCloser, int64, error) {
	u, _, err := g.ResolveDirectURL(ctx, relPath, "")
	if err != nil {
		return nil, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, 0, sanitizeNetErr(err)
	}
	req.Header.Set("User-Agent", "Cirro/2.0 (SmartStrm-Compatible)")
	resp, err := g.streamClient.Do(req)
	if err != nil {
		return nil, 0, sanitizeNetErr(err)
	}
	if resp.StatusCode >= 400 {
		_ = resp.Body.Close()
		return nil, 0, fmt.Errorf("光鸭云盘下载失败（HTTP %d）", resp.StatusCode)
	}
	return resp.Body, resp.ContentLength, nil
}
func (g *GuangyaDriver) WriteStream(ctx context.Context, relPath string, size int64, r io.Reader, overwrite bool) (Entry, error) {
	return Entry{}, fmt.Errorf("光鸭云盘目前仅支持只读访问")
}
func (g *GuangyaDriver) ResolveDirectURL(ctx context.Context, relPath, fileID string) (string, time.Duration, error) {
	if fileID == "" {
		if st, err := g.Stat(ctx, relPath); err == nil && st.FileID != "" {
			fileID = st.FileID
		}
	}
	if fileID == "" {
		return "", 0, fmt.Errorf("光鸭云盘未找到对应文件 ID：%s", relPath)
	}
	var lastErr error
	for _, ep := range []string{"/openapi/v1/file/get_res_download_url", "/openapi/v1/file/get_vod_download_url"} {
		var resp struct {
			Data struct {
				URL string `json:"download_url"`
			} `json:"data"`
		}
		if err := g.call(ctx, ep, map[string]any{"file_id": fileID}, &resp); err == nil && resp.Data.URL != "" {
			return resp.Data.URL, 10 * time.Minute, nil
		} else if err != nil {
			lastErr = err
		}
	}
	if lastErr != nil {
		return "", 0, fmt.Errorf("光鸭云盘获取直链失败：%w", lastErr)
	}
	return "", 0, fmt.Errorf("光鸭云盘未返回有效下载或点播直链")
}
