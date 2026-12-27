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

// streamHTTPClient removes whole-request Client.Timeout while keeping native HTTP/2 enabled so
// cloud CDN downloads are not aborted mid-body and work reliably with HTTP/2-capable edge nodes.
func streamHTTPClient(timeoutSec int) *http.Client {
	if timeoutSec <= 0 {
		timeoutSec = 30
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = (&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	tr.TLSHandshakeTimeout = 15 * time.Second
	tr.ResponseHeaderTimeout = time.Duration(timeoutSec) * time.Second
	return &http.Client{Transport: tr}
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

func (o *OpenListDriver) login(ctx context.Context) (string, error) {
	if o.username == "" || o.password == "" {
		return "", fmt.Errorf("OpenList 未配置访问令牌或用户名/密码")
	}
	o.loginMu.Lock()
	defer o.loginMu.Unlock()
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
		return o.login(ctx)
	}
	return "", nil
}

func (o *OpenListDriver) postJSON(ctx context.Context, endpoint string, body any, out any) error {
	tok, err := o.getToken(ctx)
	if err != nil {
		return err
	}
	raw, _ := json.Marshal(body)
	for attempt := 0; attempt < 2; attempt++ {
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
		if needRefresh && attempt == 0 && o.username != "" && o.password != "" {
			newTok, lerr := o.login(ctx)
			if lerr != nil {
				return fmt.Errorf("OpenList 令牌已失效且自动重新登录失败：%w", lerr)
			}
			tok = newTok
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
	return fmt.Errorf("OpenList 鉴权失败，请检查账号密码或访问令牌")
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
				} `json:"content"`
			} `json:"data"`
		}
		if err := o.postJSON(ctx, "/api/fs/list", map[string]any{"path": full, "page": page, "per_page": perPage, "refresh": false}, &resp); err != nil {
			return nil, err
		}
		if resp.Code != 200 {
			return nil, fmt.Errorf("openlist error %d: %s", resp.Code, resp.Message)
		}
		for _, it := range resp.Data.Content {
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
				Kind:     DetectKind(it.Name, it.IsDir),
			})
		}
		if len(resp.Data.Content) == 0 {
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
	return o.postJSON(ctx, "/api/fs/rename", map[string]any{"path": joinRemote(o.root, relPath), "name": newName}, nil)
}

func (o *OpenListDriver) Move(ctx context.Context, srcRel, dstDirRel string) error {
	return o.postJSON(ctx, "/api/fs/move", map[string]any{
		"src_dir": path.Dir(joinRemote(o.root, srcRel)),
		"dst_dir": joinRemote(o.root, dstDirRel),
		"names":   []string{path.Base(srcRel)},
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
		Code int `json:"code"`
		Data struct {
			ID     string `json:"id"`
			Name   string `json:"name"`
			Size   int64  `json:"size"`
			IsDir  bool   `json:"is_dir"`
			RawURL string `json:"raw_url"`
		} `json:"data"`
	}
	if err := o.postJSON(ctx, "/api/fs/get", map[string]any{"path": joinRemote(o.root, relPath)}, &resp); err != nil {
		return Entry{}, err
	}
	if resp.Code != 200 {
		return Entry{}, fmt.Errorf("openlist stat code %d", resp.Code)
	}
	return Entry{FileID: resp.Data.ID, Name: resp.Data.Name, Path: relPath, IsDir: resp.Data.IsDir, SizeByte: resp.Data.Size, Size: store.FormatBytes(resp.Data.Size), Kind: DetectKind(resp.Data.Name, resp.Data.IsDir)}, nil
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
		segs[i] = url.PathEscape(s)
	}
	return base + "/d" + strings.Join(segs, "/")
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
		return Entry{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return Entry{}, fmt.Errorf("OpenList 上传失败（HTTP %d）", resp.StatusCode)
	}
	var bodyResp struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	if raw, rerr := io.ReadAll(io.LimitReader(resp.Body, 4096)); rerr == nil && len(raw) > 0 {
		if json.Unmarshal(raw, &bodyResp) == nil && bodyResp.Code != 0 && bodyResp.Code != 200 {
			return Entry{}, fmt.Errorf("OpenList 上传失败（错误码 %d）：%s", bodyResp.Code, bodyResp.Message)
		}
	}
	return Entry{Name: path.Base(relPath), Path: relPath, SizeByte: size, Size: store.FormatBytes(size), Kind: DetectKind(path.Base(relPath), false)}, nil
}

func (o *OpenListDriver) ResolveDirectURL(ctx context.Context, relPath, fileID string) (string, time.Duration, error) {
	var resp struct {
		Code int `json:"code"`
		Data struct {
			RawURL string `json:"raw_url"`
		} `json:"data"`
	}
	if err := o.postJSON(ctx, "/api/fs/get", map[string]any{"path": joinRemote(o.root, relPath)}, &resp); err != nil {
		return "", 0, err
	}
	if resp.Code != 200 || resp.Data.RawURL == "" {
		return "", 0, fmt.Errorf("openlist direct url unavailable (code=%d)", resp.Code)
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
	return w.client.Do(req)
}

func (w *WebDAVDriver) Ping(ctx context.Context) (int64, error) {
	start := time.Now()
	_, err := w.List(ctx, "/")
	return maxInt64(1, time.Since(start).Milliseconds()), err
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
	type davProp struct {
		DisplayName   string `xml:"displayname"`
		ContentLength int64  `xml:"getcontentlength"`
		LastModified  string `xml:"getlastmodified"`
		ResourceType  struct {
			Collection *struct{} `xml:"collection"`
		} `xml:"resourcetype"`
	}
	var ms struct {
		Responses []struct {
			Href      string `xml:"href"`
			Propstats []struct {
				Status string  `xml:"status"`
				Prop   davProp `xml:"prop"`
			} `xml:"propstat"`
		} `xml:"response"`
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if err := xml.Unmarshal(raw, &ms); err != nil {
		return nil, fmt.Errorf("WebDAV 返回数据格式异常：%w", err)
	}
	out := make([]Entry, 0)
	baseFull := strings.TrimSuffix(path.Clean(w.basePath+joinRemote(w.root, relPath)), "/")
	if baseFull == "" {
		baseFull = "/"
	}
	for _, r := range ms.Responses {
		uHref := r.Href
		if parsed, perr := url.Parse(r.Href); perr == nil {
			uHref = parsed.Path
		}
		if unesc, uerr := url.PathUnescape(uHref); uerr == nil {
			uHref = unesc
		}
		normHref := strings.TrimSuffix(path.Clean("/"+strings.TrimPrefix(uHref, "/")), "/")
		if normHref == "" {
			normHref = "/"
		}
		if normHref == baseFull {
			continue
		}
		var chosen *davProp
		for i := range r.Propstats {
			st := strings.TrimSpace(r.Propstats[i].Status)
			if st == "" || strings.Contains(st, " 200 ") || strings.HasSuffix(st, " 200") {
				chosen = &r.Propstats[i].Prop
				break
			}
		}
		if chosen == nil {
			continue
		}
		name := chosen.DisplayName
		if name == "" {
			name = path.Base(normHref)
		}
		isDir := chosen.ResourceType.Collection != nil
		child := path.Clean(strings.TrimSuffix(relPath, "/") + "/" + name)
		out = append(out, Entry{
			ID:       "wd_" + name,
			Name:     name,
			Path:     child,
			IsDir:    isDir,
			SizeByte: chosen.ContentLength,
			Size:     store.FormatBytes(chosen.ContentLength),
			Mtime:    chosen.LastModified,
			MtimeNs:  parseAnyTimeNs(chosen.LastModified),
			Kind:     DetectKind(name, isDir),
		})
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
	dstRel := path.Join(path.Dir(relPath), newName)
	resp, err := w.do(ctx, "MOVE", relPath, nil, map[string]string{"Destination": w.reqURL(dstRel), "Overwrite": "F"})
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
	dstRel := path.Join(dstDirRel, path.Base(srcRel))
	resp, err := w.do(ctx, "MOVE", srcRel, nil, map[string]string{"Destination": w.reqURL(dstRel), "Overwrite": "F"})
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
	resp, err := w.do(ctx, http.MethodHead, relPath, nil, nil)
	if err != nil {
		return Entry{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return Entry{}, fmt.Errorf("WebDAV 读取文件信息失败（HTTP %d）", resp.StatusCode)
	}
	return Entry{Name: path.Base(relPath), Path: relPath, SizeByte: resp.ContentLength, Size: store.FormatBytes(resp.ContentLength), Kind: DetectKind(path.Base(relPath), false)}, nil
}

func (w *WebDAVDriver) doStream(ctx context.Context, method, rel string, body io.Reader, hdr map[string]string) (*http.Response, error) {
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
	return w.streamClient.Do(req)
}

func (w *WebDAVDriver) OpenRead(ctx context.Context, relPath string) (io.ReadCloser, int64, error) {
	resp, err := w.doStream(ctx, http.MethodGet, relPath, nil, nil)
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
	resp, err := w.doStream(ctx, http.MethodPut, relPath, r, nil)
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
	for _, method := range []string{http.MethodHead, http.MethodGet} {
		req, err := http.NewRequestWithContext(ctx, method, rawURL, nil)
		if err != nil {
			continue
		}
		if method == http.MethodGet {
			req.Header.Set("Range", "bytes=0-0")
		}
		if w.user != "" || w.pass != "" {
			req.SetBasicAuth(w.user, w.pass)
		}
		if resp, err := probeClient.Do(req); err == nil {
			loc := resp.Header.Get("Location")
			_ = resp.Body.Close()
			if resp.StatusCode >= 300 && resp.StatusCode < 400 && (strings.HasPrefix(loc, "http://") || strings.HasPrefix(loc, "https://")) {
				return loc, 10 * time.Minute, nil
			}
		}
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
	p.idCache[key] = val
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

func (p *Pan123Driver) listByParentID(ctx context.Context, parentID, relPath string) ([]Entry, error) {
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
			isDir := f.Type == 1
			childPath := path.Clean(strings.TrimSuffix(relPath, "/") + "/" + f.Filename)
			fid := fmt.Sprintf("%d", f.FileID)
			if isDir {
				p.setCache(joinRemote(p.root, childPath), fid)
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
		if resp.Data.LastFileID <= 0 || resp.Data.LastFileID == -1 || len(resp.Data.FileList) < 100 {
			break
		}
		if resp.Data.LastFileID == lastFileID || seenCursors[resp.Data.LastFileID] {
			break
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
		items, err := p.listByParentID(ctx, curID, curPath)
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
	parentID, err := p.resolveDirID(ctx, relPath)
	if err != nil {
		return nil, err
	}
	return p.listByParentID(ctx, parentID, relPath)
}

func (p *Pan123Driver) Mkdir(ctx context.Context, relPath string) error {
	parentID, err := p.resolveDirID(ctx, path.Dir(relPath))
	if err != nil {
		return err
	}
	return p.call(ctx, http.MethodPost, "/upload/v1/file/mkdir", map[string]any{"name": path.Base(relPath), "parentID": parentID}, nil)
}
func (p *Pan123Driver) Rename(ctx context.Context, relPath, newName string) error {
	if err := ValidateSafeFilename(newName); err != nil {
		return err
	}
	st, err := p.Stat(ctx, relPath)
	if err != nil || st.FileID == "" {
		return fmt.Errorf("123 云盘未找到目标文件：%s", relPath)
	}
	return p.call(ctx, http.MethodPut, "/api/v1/file/rename", map[string]any{"renameList": []string{st.FileID + "|" + newName}}, nil)
}
func (p *Pan123Driver) Move(ctx context.Context, srcRel, dstDirRel string) error {
	st, err := p.Stat(ctx, srcRel)
	if err != nil || st.FileID == "" {
		return fmt.Errorf("123 云盘未找到源文件：%s", srcRel)
	}
	dstID, err := p.resolveDirID(ctx, dstDirRel)
	if err != nil {
		return err
	}
	return p.call(ctx, http.MethodPost, "/api/v1/file/move", map[string]any{"fileIDs": []string{st.FileID}, "toParentFileID": dstID}, nil)
}
func (p *Pan123Driver) Remove(ctx context.Context, relPaths []string) error {
	if err := ValidateRemovePaths(relPaths); err != nil {
		return err
	}
	ids := make([]string, 0, len(relPaths))
	for _, rp := range relPaths {
		st, err := p.Stat(ctx, rp)
		if err != nil || st.FileID == "" {
			return fmt.Errorf("123 云盘未找到待删除文件：%s", rp)
		}
		ids = append(ids, st.FileID)
	}
	return p.call(ctx, http.MethodPost, "/api/v1/file/trash", map[string]any{"fileIDs": ids}, nil)
}
func (p *Pan123Driver) Stat(ctx context.Context, relPath string) (Entry, error) {
	parentItems, err := p.List(ctx, path.Dir(relPath))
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
	g.idCache[key] = val
	g.mu.Unlock()
}

func (g *GuangyaDriver) Type() string { return "guangya" }

func (g *GuangyaDriver) call(ctx context.Context, endpoint string, body any, out any) error {
	raw, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.base+endpoint, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("traceparent", newTraceparent())
	if g.token != "" {
		req.Header.Set("Authorization", "Bearer "+g.token)
	}
	resp, err := g.client.Do(req)
	if err != nil {
		return err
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

func (g *GuangyaDriver) listByParentID(ctx context.Context, parentID, relPath string) ([]Entry, error) {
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
		} `json:"data"`
	}
	if err := g.call(ctx, "/openapi/v1/file/get_file_list", map[string]any{"parent_id": parentID}, &resp); err != nil {
		return nil, err
	}
	out := make([]Entry, 0, len(resp.Data.Items))
	for _, it := range resp.Data.Items {
		childPath := path.Clean(strings.TrimSuffix(relPath, "/") + "/" + it.Name)
		if it.IsDir {
			g.setCache(joinRemote(g.root, childPath), it.FileID)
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
		items, err := g.listByParentID(ctx, curID, curPath)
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
	parentID, err := g.resolveDirID(ctx, relPath)
	if err != nil {
		return nil, err
	}
	return g.listByParentID(ctx, parentID, relPath)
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
	parentItems, err := g.List(ctx, path.Dir(relPath))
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
func (g *GuangyaDriver) OpenRead(ctx context.Context, relPath string) (io.ReadCloser, int64, error) {
	u, _, err := g.ResolveDirectURL(ctx, relPath, "")
	if err != nil {
		return nil, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", "Cirro/2.0 (SmartStrm-Compatible)")
	resp, err := g.streamClient.Do(req)
	if err != nil {
		return nil, 0, err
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
