package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func httpClient(timeoutSec int) *http.Client {
	if timeoutSec <= 0 {
		timeoutSec = 30
	}
	return &http.Client{Timeout: time.Duration(timeoutSec) * time.Second}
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

/* ---------------- OpenList Driver ---------------- */

type OpenListDriver struct {
	base   string
	token  string
	root   string
	client *http.Client
}

func NewOpenListDriver(cfg store.StorageConfig) *OpenListDriver {
	return &OpenListDriver{
		base:   strings.TrimRight(cfg.Host, "/"),
		token:  cfg.Token,
		root:   cfg.RootPath,
		client: httpClient(cfg.TimeoutSec),
	}
}

func (o *OpenListDriver) Type() string { return "openlist" }

func (o *OpenListDriver) postJSON(ctx context.Context, endpoint string, body any, out any) error {
	raw, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.base+endpoint, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if o.token != "" {
		// OpenList expects the raw token without Bearer prefix.
		req.Header.Set("Authorization", o.token)
	}
	resp, err := o.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("openlist HTTP %d", resp.StatusCode)
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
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
				Kind:     DetectKind(it.Name, it.IsDir),
			})
		}
		if len(resp.Data.Content) < perPage || (resp.Data.Total > 0 && len(out) >= resp.Data.Total) {
			break
		}
	}
	return out, nil
}

func (o *OpenListDriver) Mkdir(ctx context.Context, relPath string) error {
	return o.postJSON(ctx, "/api/fs/mkdir", map[string]any{"path": joinRemote(o.root, relPath)}, nil)
}

func (o *OpenListDriver) Rename(ctx context.Context, relPath, newName string) error {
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

func (o *OpenListDriver) OpenRead(ctx context.Context, relPath string) (io.ReadCloser, int64, error) {
	u, _, err := o.ResolveDirectURL(ctx, relPath, "")
	if err != nil {
		return nil, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, 0, err
	}
	resp, err := o.client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	if resp.StatusCode >= 400 {
		_ = resp.Body.Close()
		return nil, 0, fmt.Errorf("openlist read HTTP %d", resp.StatusCode)
	}
	return resp.Body, resp.ContentLength, nil
}

func (o *OpenListDriver) WriteStream(ctx context.Context, relPath string, size int64, r io.Reader, overwrite bool) (Entry, error) {
	full := joinRemote(o.root, relPath)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, o.base+"/api/fs/put", r)
	if err != nil {
		return Entry{}, err
	}
	req.ContentLength = size
	req.Header.Set("File-Path", url.PathEscape(full))
	if o.token != "" {
		req.Header.Set("Authorization", o.token)
	}
	resp, err := o.client.Do(req)
	if err != nil {
		return Entry{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return Entry{}, fmt.Errorf("openlist put HTTP %d", resp.StatusCode)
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
	base   string
	user   string
	pass   string
	root   string
	client *http.Client
}

func NewWebDAVDriver(cfg store.StorageConfig) *WebDAVDriver {
	return &WebDAVDriver{
		base:   strings.TrimRight(cfg.Host, "/"),
		user:   cfg.Username,
		pass:   cfg.Password,
		root:   cfg.RootPath,
		client: httpClient(cfg.TimeoutSec),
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
		return nil, fmt.Errorf("webdav PROPFIND HTTP %d", resp.StatusCode)
	}
	var ms struct {
		Responses []struct {
			Href string `xml:"href"`
			Prop struct {
				DisplayName   string `xml:"prop>displayname"`
				ContentLength int64  `xml:"prop>getcontentlength"`
				ResourceType  struct {
					Collection *struct{} `xml:"collection"`
				} `xml:"prop>resourcetype"`
			} `xml:"propstat"`
		} `xml:"response"`
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if err := xml.Unmarshal(raw, &ms); err != nil {
		return nil, fmt.Errorf("webdav invalid XML: %w", err)
	}
	out := make([]Entry, 0)
	baseFull := strings.TrimSuffix(joinRemote(w.root, relPath), "/")
	if baseFull == "" {
		baseFull = "/"
	}
	for _, r := range ms.Responses {
		uHref, _ := url.PathUnescape(r.Href)
		normHref := strings.TrimSuffix(uHref, "/")
		if normHref == "" {
			normHref = "/"
		}
		if normHref == baseFull || strings.HasSuffix(normHref, baseFull) && len(r.Href) <= len(baseFull)+1 {
			continue
		}
		name := r.Prop.DisplayName
		if name == "" {
			name = path.Base(normHref)
		}
		isDir := r.Prop.ResourceType.Collection != nil
		child := path.Clean(strings.TrimSuffix(relPath, "/") + "/" + name)
		out = append(out, Entry{
			ID:       "wd_" + name,
			Name:     name,
			Path:     child,
			IsDir:    isDir,
			SizeByte: r.Prop.ContentLength,
			Size:     store.FormatBytes(r.Prop.ContentLength),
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
		return fmt.Errorf("webdav MKCOL HTTP %d", resp.StatusCode)
	}
	return nil
}

func (w *WebDAVDriver) Rename(ctx context.Context, relPath, newName string) error {
	dstRel := path.Join(path.Dir(relPath), newName)
	resp, err := w.do(ctx, "MOVE", relPath, nil, map[string]string{"Destination": w.reqURL(dstRel), "Overwrite": "F"})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("webdav MOVE HTTP %d", resp.StatusCode)
	}
	return nil
}

func (w *WebDAVDriver) Move(ctx context.Context, srcRel, dstDirRel string) error {
	dstRel := path.Join(dstDirRel, path.Base(srcRel))
	resp, err := w.do(ctx, "MOVE", srcRel, nil, map[string]string{"Destination": w.reqURL(dstRel), "Overwrite": "T"})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("webdav MOVE HTTP %d", resp.StatusCode)
	}
	return nil
}

func (w *WebDAVDriver) Remove(ctx context.Context, relPaths []string) error {
	for _, rp := range relPaths {
		resp, err := w.do(ctx, http.MethodDelete, rp, nil, nil)
		if err != nil {
			return err
		}
		_ = resp.Body.Close()
		if resp.StatusCode >= 400 && resp.StatusCode != 404 {
			return fmt.Errorf("webdav DELETE HTTP %d", resp.StatusCode)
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
		return Entry{}, fmt.Errorf("webdav HEAD HTTP %d", resp.StatusCode)
	}
	return Entry{Name: path.Base(relPath), Path: relPath, SizeByte: resp.ContentLength, Size: store.FormatBytes(resp.ContentLength), Kind: DetectKind(path.Base(relPath), false)}, nil
}

func (w *WebDAVDriver) OpenRead(ctx context.Context, relPath string) (io.ReadCloser, int64, error) {
	resp, err := w.do(ctx, http.MethodGet, relPath, nil, nil)
	if err != nil {
		return nil, 0, err
	}
	if resp.StatusCode >= 400 {
		_ = resp.Body.Close()
		return nil, 0, fmt.Errorf("webdav GET HTTP %d", resp.StatusCode)
	}
	return resp.Body, resp.ContentLength, nil
}

func (w *WebDAVDriver) WriteStream(ctx context.Context, relPath string, size int64, r io.Reader, overwrite bool) (Entry, error) {
	resp, err := w.do(ctx, http.MethodPut, relPath, r, nil)
	if err != nil {
		return Entry{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return Entry{}, fmt.Errorf("webdav PUT HTTP %d", resp.StatusCode)
	}
	return Entry{Name: path.Base(relPath), Path: relPath, SizeByte: size, Size: store.FormatBytes(size), Kind: DetectKind(path.Base(relPath), false)}, nil
}

func (w *WebDAVDriver) ResolveDirectURL(ctx context.Context, relPath, fileID string) (string, time.Duration, error) {
	return w.reqURL(relPath), 15 * time.Minute, nil
}

/* ---------------- 123 OpenAPI & Guangya OpenAPI Drivers ---------------- */

type Pan123Driver struct {
	base   string
	token  string
	root   string
	client *http.Client
}

func NewPan123Driver(cfg store.StorageConfig) *Pan123Driver {
	base := strings.TrimRight(cfg.Host, "/")
	if base == "" {
		base = "https://open-api.123pan.com"
	}
	return &Pan123Driver{base: base, token: cfg.Token, root: cfg.RootPath, client: httpClient(cfg.TimeoutSec)}
}

func (p *Pan123Driver) Type() string { return "pan123" }

func (p *Pan123Driver) call(ctx context.Context, method, endpoint string, body any, out any) error {
	var r io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		r = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, p.base+endpoint, r)
	if err != nil {
		return err
	}
	req.Header.Set("Platform", "open_platform")
	req.Header.Set("Content-Type", "application/json")
	if p.token != "" {
		req.Header.Set("Authorization", "Bearer "+p.token)
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("123pan HTTP %d", resp.StatusCode)
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

func (p *Pan123Driver) Ping(ctx context.Context) (int64, error) {
	start := time.Now()
	_, err := p.List(ctx, "/")
	return maxInt64(1, time.Since(start).Milliseconds()), err
}

func (p *Pan123Driver) List(ctx context.Context, relPath string) ([]Entry, error) {
	var resp struct {
		Code int `json:"code"`
		Data struct {
			FileList []struct {
				FileID   int64  `json:"fileId"`
				Filename string `json:"filename"`
				Type     int    `json:"type"` // 1=dir
				Size     int64  `json:"size"`
			} `json:"fileList"`
		} `json:"data"`
	}
	if err := p.call(ctx, http.MethodGet, "/api/v2/file/list?parentFileId=0&limit=100", nil, &resp); err != nil {
		return nil, err
	}
	out := make([]Entry, 0, len(resp.Data.FileList))
	for _, f := range resp.Data.FileList {
		isDir := f.Type == 1
		out = append(out, Entry{
			ID:       fmt.Sprintf("p123_%d", f.FileID),
			FileID:   fmt.Sprintf("%d", f.FileID),
			Name:     f.Filename,
			Path:     path.Join(relPath, f.Filename),
			IsDir:    isDir,
			SizeByte: f.Size,
			Size:     store.FormatBytes(f.Size),
			Kind:     DetectKind(f.Filename, isDir),
		})
	}
	return out, nil
}

func (p *Pan123Driver) Mkdir(ctx context.Context, relPath string) error {
	return p.call(ctx, http.MethodPost, "/upload/v1/file/mkdir", map[string]any{"name": path.Base(relPath), "parentID": 0}, nil)
}
func (p *Pan123Driver) Rename(ctx context.Context, relPath, newName string) error {
	return p.call(ctx, http.MethodPut, "/api/v1/file/rename", map[string]any{"renameList": []string{relPath + "|" + newName}}, nil)
}
func (p *Pan123Driver) Move(ctx context.Context, srcRel, dstDirRel string) error {
	return p.call(ctx, http.MethodPost, "/api/v1/file/move", map[string]any{"fileIDs": []string{srcRel}, "toParentFileID": dstDirRel}, nil)
}
func (p *Pan123Driver) Remove(ctx context.Context, relPaths []string) error {
	return p.call(ctx, http.MethodPost, "/api/v1/file/trash", map[string]any{"fileIDs": relPaths}, nil)
}
func (p *Pan123Driver) Stat(ctx context.Context, relPath string) (Entry, error) {
	return Entry{Name: path.Base(relPath), Path: relPath, Kind: DetectKind(path.Base(relPath), false)}, nil
}
func (p *Pan123Driver) OpenRead(ctx context.Context, relPath string) (io.ReadCloser, int64, error) {
	u, _, err := p.ResolveDirectURL(ctx, relPath, relPath)
	if err != nil {
		return nil, 0, err
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	if resp.StatusCode >= 400 {
		_ = resp.Body.Close()
		return nil, 0, fmt.Errorf("123pan read HTTP %d", resp.StatusCode)
	}
	return resp.Body, resp.ContentLength, nil
}
func (p *Pan123Driver) WriteStream(ctx context.Context, relPath string, size int64, r io.Reader, overwrite bool) (Entry, error) {
	return Entry{}, fmt.Errorf("123pan OpenAPI streaming upload requires configured OSS presigned flow")
}
func (p *Pan123Driver) ResolveDirectURL(ctx context.Context, relPath, fileID string) (string, time.Duration, error) {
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
		return "", 0, fmt.Errorf("123pan empty downloadUrl")
	}
	return resp.Data.DownloadURL, 10 * time.Minute, nil
}

type GuangyaDriver struct {
	base   string
	token  string
	root   string
	client *http.Client
}

func NewGuangyaDriver(cfg store.StorageConfig) *GuangyaDriver {
	base := strings.TrimRight(cfg.Host, "/")
	if base == "" {
		base = "https://openapi.guangyapan.com"
	}
	return &GuangyaDriver{base: base, token: cfg.Token, root: cfg.RootPath, client: httpClient(cfg.TimeoutSec)}
}

func (g *GuangyaDriver) Type() string { return "guangya" }

func (g *GuangyaDriver) call(ctx context.Context, endpoint string, body any, out any) error {
	raw, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.base+endpoint, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if g.token != "" {
		req.Header.Set("Authorization", "Bearer "+g.token)
	}
	resp, err := g.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("guangya HTTP %d", resp.StatusCode)
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

func (g *GuangyaDriver) Ping(ctx context.Context) (int64, error) {
	start := time.Now()
	_, err := g.List(ctx, "/")
	return maxInt64(1, time.Since(start).Milliseconds()), err
}

func (g *GuangyaDriver) List(ctx context.Context, relPath string) ([]Entry, error) {
	var resp struct {
		Data struct {
			Items []struct {
				FileID string `json:"file_id"`
				Name   string `json:"name"`
				Size   int64  `json:"size"`
				IsDir  bool   `json:"is_dir"`
			} `json:"items"`
		} `json:"data"`
	}
	if err := g.call(ctx, "/openapi/v1/file/get_file_list", map[string]any{"parent_id": ""}, &resp); err != nil {
		return nil, err
	}
	out := make([]Entry, 0, len(resp.Data.Items))
	for _, it := range resp.Data.Items {
		out = append(out, Entry{
			ID:       "gy_" + it.FileID,
			FileID:   it.FileID,
			Name:     it.Name,
			Path:     path.Join(relPath, it.Name),
			IsDir:    it.IsDir,
			SizeByte: it.Size,
			Size:     store.FormatBytes(it.Size),
			Kind:     DetectKind(it.Name, it.IsDir),
		})
	}
	return out, nil
}

func (g *GuangyaDriver) Mkdir(ctx context.Context, relPath string) error {
	return g.call(ctx, "/openapi/v1/file/create_dir", map[string]any{"name": path.Base(relPath)}, nil)
}
func (g *GuangyaDriver) Rename(ctx context.Context, relPath, newName string) error {
	return g.call(ctx, "/openapi/v1/file/rename", map[string]any{"file_id": relPath, "name": newName}, nil)
}
func (g *GuangyaDriver) Move(ctx context.Context, srcRel, dstDirRel string) error {
	return g.call(ctx, "/openapi/v1/file/move_file", map[string]any{"file_ids": []string{srcRel}, "target_parent_id": dstDirRel}, nil)
}
func (g *GuangyaDriver) Remove(ctx context.Context, relPaths []string) error {
	return g.call(ctx, "/openapi/v1/file/delete", map[string]any{"file_ids": relPaths}, nil)
}
func (g *GuangyaDriver) Stat(ctx context.Context, relPath string) (Entry, error) {
	return Entry{Name: path.Base(relPath), Path: relPath, Kind: DetectKind(path.Base(relPath), false)}, nil
}
func (g *GuangyaDriver) OpenRead(ctx context.Context, relPath string) (io.ReadCloser, int64, error) {
	u, _, err := g.ResolveDirectURL(ctx, relPath, relPath)
	if err != nil {
		return nil, 0, err
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	resp, err := g.client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	if resp.StatusCode >= 400 {
		_ = resp.Body.Close()
		return nil, 0, fmt.Errorf("guangya read HTTP %d", resp.StatusCode)
	}
	return resp.Body, resp.ContentLength, nil
}
func (g *GuangyaDriver) WriteStream(ctx context.Context, relPath string, size int64, r io.Reader, overwrite bool) (Entry, error) {
	return Entry{}, fmt.Errorf("guangya OpenAPI streaming upload requires presigned session")
}
func (g *GuangyaDriver) ResolveDirectURL(ctx context.Context, relPath, fileID string) (string, time.Duration, error) {
	var resp struct {
		Data struct {
			URL string `json:"download_url"`
		} `json:"data"`
	}
	if err := g.call(ctx, "/openapi/v1/file/get_res_download_url", map[string]any{"file_id": fileID}, &resp); err != nil {
		return "", 0, err
	}
	if resp.Data.URL == "" {
		return "", 0, fmt.Errorf("guangya empty download_url")
	}
	return resp.Data.URL, 10 * time.Minute, nil
}
