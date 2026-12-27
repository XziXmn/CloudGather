package storage

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

/* ---------------- Helpers ---------------- */

func cfgExtraStr(cfg store.StorageConfig, key, def string) string {
	if cfg.Extra == nil {
		return def
	}
	if s, ok := cfg.Extra[key].(string); ok && strings.TrimSpace(s) != "" {
		return strings.TrimSpace(s)
	}
	return def
}

func parseAnyTimeNs(raw string) int64 {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	layouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		time.RFC1123,
		time.RFC1123Z,
		"2006-01-02 15:04:05",
		"2006-01-02T15:04:05",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.UnixNano()
		}
	}
	return 0
}

// CompleteM3U8URLs converts relative segment URLs inside an m3u8 playlist to absolute URLs
// (ported from SmartStrm v0.5.2 Quark compatibility fix for clients like Hills).
func CompleteM3U8URLs(playlist, baseURL string) string {
	base, err := url.Parse(baseURL)
	if err != nil {
		return playlist
	}
	lines := strings.Split(playlist, "\n")
	for i, line := range lines {
		trim := strings.TrimSpace(line)
		if trim == "" || strings.HasPrefix(trim, "#") {
			continue
		}
		if strings.HasPrefix(trim, "http://") || strings.HasPrefix(trim, "https://") {
			continue
		}
		ref, err := url.Parse(trim)
		if err == nil {
			lines[i] = base.ResolveReference(ref).String()
		}
	}
	return strings.Join(lines, "\n")
}

// Simple rate limiter for APIs such as 115 OpenAPI.
type qpsLimiter struct {
	mu       sync.Mutex
	interval time.Duration
	last     time.Time
}

func newQPSLimiter(qps float64) *qpsLimiter {
	if qps <= 0 {
		qps = 2
	}
	return &qpsLimiter{interval: time.Duration(float64(time.Second) / qps)}
}

func (l *qpsLimiter) wait(ctx context.Context) error {
	l.mu.Lock()
	now := time.Now()
	next := l.last.Add(l.interval)
	if next.Before(now) {
		l.last = now
		l.mu.Unlock()
		return nil
	}
	wait := time.Until(next)
	l.last = next
	l.mu.Unlock()
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

/* ---------------- Quark / Quark TV Driver ---------------- */

type QuarkDriver struct {
	base      string
	cookie    string
	mobileURL string
	root      string
	readOnly  bool
	client    *http.Client
	mu        sync.RWMutex
	idCache   map[string]string
}

func NewQuarkDriver(cfg store.StorageConfig, tvMode bool) *QuarkDriver {
	base := strings.TrimRight(cfg.Host, "/")
	if base == "" {
		base = "https://drive-pc.quark.cn"
	}
	return &QuarkDriver{
		base:      base,
		cookie:    cfg.Token,
		mobileURL: cfgExtraStr(cfg, "mobile_url", ""),
		root:      cfg.RootPath,
		readOnly:  tvMode,
		client:    httpClient(cfg.TimeoutSec),
		idCache:   map[string]string{"/": "0", "": "0"},
	}
}

func (q *QuarkDriver) getCache(k string) (string, bool) {
	q.mu.RLock()
	defer q.mu.RUnlock()
	v, ok := q.idCache[k]
	return v, ok
}

func (q *QuarkDriver) setCache(k, v string) {
	q.mu.Lock()
	q.idCache[k] = v
	q.mu.Unlock()
}

func (q *QuarkDriver) Type() string {
	if q.readOnly {
		return "quark_tv"
	}
	return "quark"
}

func (q *QuarkDriver) req(ctx context.Context, method, endpoint string, body any, out any) error {
	var r io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		r = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, q.base+endpoint, r)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 quark-cloud-drive/2.5.20")
	req.Header.Set("Referer", "https://pan.quark.cn/")
	if q.cookie != "" {
		if q.readOnly {
			req.Header.Set("Authorization", "Bearer "+q.cookie)
		} else {
			req.Header.Set("Cookie", q.cookie)
		}
	}
	resp, err := q.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("quark HTTP %d", resp.StatusCode)
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

func (q *QuarkDriver) Ping(ctx context.Context) (int64, error) {
	if q.cookie == "" {
		return 0, fmt.Errorf("夸克网盘尚未配置 Cookie 或扫码授权令牌")
	}
	start := time.Now()
	_, err := q.List(ctx, "/")
	return maxInt64(1, time.Since(start).Milliseconds()), err
}

func (q *QuarkDriver) listByDirID(ctx context.Context, pdir, relPath string) ([]Entry, error) {
	var out []Entry
	for page := 1; page <= 50; page++ {
		var resp struct {
			Status int    `json:"status"`
			Code   int    `json:"code"`
			Msg    string `json:"message"`
			Data   struct {
				List []struct {
					FID       string `json:"fid"`
					FileName  string `json:"file_name"`
					Size      int64  `json:"size"`
					Dir       bool   `json:"dir"`
					UpdatedAt int64  `json:"updated_at"`
					Thumb     string `json:"thumbnail"`
				} `json:"list"`
			} `json:"data"`
		}
		ep := fmt.Sprintf("/1/clouddrive/file/sort?pr=ucpro&fr=pc&pdir_fid=%s&_page=%d&_size=100", url.QueryEscape(pdir), page)
		if err := q.req(ctx, http.MethodGet, ep, nil, &resp); err != nil {
			return nil, err
		}
		if resp.Code != 0 && resp.Status != 200 {
			return nil, fmt.Errorf("quark api error %d: %s", resp.Code, resp.Msg)
		}
		for _, it := range resp.Data.List {
			t := time.UnixMilli(it.UpdatedAt)
			childPath := path.Clean(strings.TrimSuffix(relPath, "/") + "/" + it.FileName)
			if it.Dir {
				q.setCache(joinRemote(q.root, childPath), it.FID)
			}
			out = append(out, Entry{
				ID:       "qk_" + it.FID,
				FileID:   it.FID,
				Name:     it.FileName,
				Path:     childPath,
				IsDir:    it.Dir,
				SizeByte: it.Size,
				Size:     store.FormatBytes(it.Size),
				Mtime:    formatMtime(t),
				MtimeNs:  t.UnixNano(),
				ThumbURL: it.Thumb,
				Kind:     DetectKind(it.FileName, it.Dir),
			})
		}
		if len(resp.Data.List) < 100 {
			break
		}
	}
	return out, nil
}

func (q *QuarkDriver) resolveDirID(ctx context.Context, relPath string) (string, error) {
	full := joinRemote(q.root, relPath)
	if full == "/" || full == "" {
		return "0", nil
	}
	if id, ok := q.getCache(full); ok {
		return id, nil
	}
	curID := "0"
	curPath := "/"
	for _, seg := range strings.Split(strings.Trim(full, "/"), "/") {
		if seg == "" {
			continue
		}
		nextPath := path.Clean(strings.TrimSuffix(curPath, "/") + "/" + seg)
		if cached, ok := q.getCache(nextPath); ok {
			curID = cached
			curPath = nextPath
			continue
		}
		items, err := q.listByDirID(ctx, curID, curPath)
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
			return "", fmt.Errorf("quark 目录不存在: %s", nextPath)
		}
		q.setCache(nextPath, found)
		curID = found
		curPath = nextPath
	}
	return curID, nil
}

func (q *QuarkDriver) List(ctx context.Context, relPath string) ([]Entry, error) {
	pdir, err := q.resolveDirID(ctx, relPath)
	if err != nil {
		return nil, err
	}
	return q.listByDirID(ctx, pdir, relPath)
}

func (q *QuarkDriver) Mkdir(ctx context.Context, relPath string) error {
	if q.readOnly {
		return fmt.Errorf("夸克网盘 TV 为只读驱动，不支持创建目录")
	}
	return q.req(ctx, http.MethodPost, "/1/clouddrive/file?pr=ucpro&fr=pc", map[string]any{"pdir_fid": "0", "file_name": path.Base(relPath)}, nil)
}

func (q *QuarkDriver) Rename(ctx context.Context, relPath, newName string) error {
	if q.readOnly {
		return fmt.Errorf("夸克网盘 TV 为只读驱动，不支持重命名")
	}
	return q.req(ctx, http.MethodPost, "/1/clouddrive/file/rename?pr=ucpro&fr=pc", map[string]any{"fid": relPath, "file_name": newName}, nil)
}

func (q *QuarkDriver) Move(ctx context.Context, srcRel, dstDirRel string) error {
	if q.readOnly {
		return fmt.Errorf("夸克网盘 TV 为只读驱动，不支持移动文件")
	}
	return q.req(ctx, http.MethodPost, "/1/clouddrive/file/move?pr=ucpro&fr=pc", map[string]any{"filelist": []string{srcRel}, "to_pdir_fid": dstDirRel}, nil)
}

func (q *QuarkDriver) Remove(ctx context.Context, relPaths []string) error {
	if q.readOnly {
		return fmt.Errorf("夸克网盘 TV 为只读驱动，不支持删除文件")
	}
	return q.req(ctx, http.MethodPost, "/1/clouddrive/file/delete?pr=ucpro&fr=pc", map[string]any{"action_type": 2, "filelist": relPaths}, nil)
}

func (q *QuarkDriver) Stat(ctx context.Context, relPath string) (Entry, error) {
	items, err := q.List(ctx, path.Dir(relPath))
	if err != nil {
		return Entry{}, err
	}
	base := path.Base(relPath)
	for _, it := range items {
		if it.Name == base {
			return it, nil
		}
	}
	return Entry{}, os.ErrNotExist
}

func (q *QuarkDriver) OpenRead(ctx context.Context, relPath string) (io.ReadCloser, int64, error) {
	u, _, err := q.ResolveDirectURL(ctx, relPath, relPath)
	if err != nil {
		return nil, 0, err
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if q.cookie != "" && !q.readOnly {
		req.Header.Set("Cookie", q.cookie)
	}
	resp, err := q.client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	if resp.StatusCode >= 400 {
		_ = resp.Body.Close()
		return nil, 0, fmt.Errorf("quark read HTTP %d", resp.StatusCode)
	}
	return resp.Body, resp.ContentLength, nil
}

func (q *QuarkDriver) WriteStream(ctx context.Context, relPath string, size int64, r io.Reader, overwrite bool) (Entry, error) {
	return Entry{}, fmt.Errorf("夸克网盘驱动暂不支持流式写入上传")
}

func (q *QuarkDriver) ResolveDirectURL(ctx context.Context, relPath, fileID string) (string, time.Duration, error) {
	if fileID == "" {
		if st, err := q.Stat(ctx, relPath); err == nil && st.FileID != "" {
			fileID = st.FileID
		} else {
			fileID = relPath
		}
	}
	var resp struct {
		Data []struct {
			DownloadURL string `json:"download_url"`
		} `json:"data"`
	}
	if err := q.req(ctx, http.MethodPost, "/1/clouddrive/file/download?pr=ucpro&fr=pc", map[string]any{"fids": []string{fileID}}, &resp); err != nil {
		return "", 0, err
	}
	if len(resp.Data) == 0 || resp.Data[0].DownloadURL == "" {
		return "", 0, fmt.Errorf("夸克网盘未返回直链（如需转码 302 请配置有效的移动端授权参数）")
	}
	return resp.Data[0].DownloadURL, 10 * time.Minute, nil
}

/* ---------------- 115 OpenAPI Driver (with QPS limiter + missing-dir guard) ---------------- */

type Pan115Driver struct {
	base    string
	token   string
	root    string
	limiter *qpsLimiter
	client  *http.Client
}

func NewPan115Driver(cfg store.StorageConfig) *Pan115Driver {
	base := strings.TrimRight(cfg.Host, "/")
	if base == "" {
		base = "https://proapi.115.com"
	}
	qps := 2.0
	if raw := cfgExtraStr(cfg, "qps", ""); raw != "" {
		var parsed float64
		if _, err := fmt.Sscanf(raw, "%f", &parsed); err == nil && parsed > 0 {
			qps = parsed
		}
	}
	return &Pan115Driver{base: base, token: cfg.Token, root: cfg.RootPath, limiter: newQPSLimiter(qps), client: httpClient(cfg.TimeoutSec)}
}

func (p *Pan115Driver) Type() string { return "pan115" }

func (p *Pan115Driver) do(ctx context.Context, method, endpoint string, body any, out any) error {
	if err := p.limiter.wait(ctx); err != nil {
		return err
	}
	var r io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		r = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, p.base+endpoint, r)
	if err != nil {
		return err
	}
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
		return fmt.Errorf("115open HTTP %d", resp.StatusCode)
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

func (p *Pan115Driver) Ping(ctx context.Context) (int64, error) {
	if p.token == "" {
		return 0, fmt.Errorf("115 开放平台尚未授权")
	}
	start := time.Now()
	_, err := p.List(ctx, "/")
	return maxInt64(1, time.Since(start).Milliseconds()), err
}

func (p *Pan115Driver) List(ctx context.Context, relPath string) ([]Entry, error) {
	cid := "0"
	if t := strings.Trim(relPath, "/"); t != "" {
		cid = t
	}
	var resp struct {
		State   bool   `json:"state"`
		Code    int    `json:"code"`
		Message string `json:"message"`
		Path    []struct {
			CID string `json:"cid"`
		} `json:"path"`
		Data []struct {
			FID      string `json:"fid"`
			Name     string `json:"fn"`
			Size     int64  `json:"fs"`
			IsFile   int    `json:"fc"` // 0=dir 1=file
			PickCode string `json:"pc"`
			Updated  int64  `json:"upt"`
		} `json:"data"`
	}
	if err := p.do(ctx, http.MethodGet, "/open/ufile/files?cid="+url.QueryEscape(cid)+"&limit=200", nil, &resp); err != nil {
		return nil, err
	}
	// SmartStrm v0.4.14 fix: when cid does not exist, 115 OpenAPI returns root directory instead of error.
	if cid != "0" && len(resp.Path) > 0 && resp.Path[len(resp.Path)-1].CID != cid {
		return nil, fmt.Errorf("115open 目录不存在: %s", cid)
	}
	out := make([]Entry, 0, len(resp.Data))
	for _, it := range resp.Data {
		isDir := it.IsFile == 0
		fid := it.FID
		if it.PickCode != "" {
			fid = it.PickCode
		}
		t := time.Unix(it.Updated, 0)
		out = append(out, Entry{
			ID:       "115_" + it.FID,
			FileID:   fid,
			Name:     it.Name,
			Path:     path.Clean(strings.TrimSuffix(relPath, "/") + "/" + it.Name),
			IsDir:    isDir,
			SizeByte: it.Size,
			Size:     store.FormatBytes(it.Size),
			Mtime:    formatMtime(t),
			MtimeNs:  t.UnixNano(),
			Kind:     DetectKind(it.Name, isDir),
		})
	}
	return out, nil
}

func (p *Pan115Driver) Mkdir(ctx context.Context, relPath string) error {
	return p.do(ctx, http.MethodPost, "/open/folder/add", map[string]any{"pid": "0", "file_name": path.Base(relPath)}, nil)
}
func (p *Pan115Driver) Rename(ctx context.Context, relPath, newName string) error {
	return p.do(ctx, http.MethodPost, "/open/ufile/update", map[string]any{"file_id": relPath, "file_name": newName}, nil)
}
func (p *Pan115Driver) Move(ctx context.Context, srcRel, dstDirRel string) error {
	return p.do(ctx, http.MethodPost, "/open/ufile/move", map[string]any{"file_ids": srcRel, "to_cid": dstDirRel}, nil)
}
func (p *Pan115Driver) Remove(ctx context.Context, relPaths []string) error {
	return p.do(ctx, http.MethodPost, "/open/ufile/delete", map[string]any{"file_ids": strings.Join(relPaths, ",")}, nil)
}
func (p *Pan115Driver) Stat(ctx context.Context, relPath string) (Entry, error) {
	items, err := p.List(ctx, path.Dir(relPath))
	if err != nil {
		return Entry{}, err
	}
	base := path.Base(relPath)
	for _, it := range items {
		if it.Name == base {
			return it, nil
		}
	}
	return Entry{}, os.ErrNotExist
}
func (p *Pan115Driver) OpenRead(ctx context.Context, relPath string) (io.ReadCloser, int64, error) {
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
		return nil, 0, fmt.Errorf("115open read HTTP %d", resp.StatusCode)
	}
	return resp.Body, resp.ContentLength, nil
}
func (p *Pan115Driver) WriteStream(ctx context.Context, relPath string, size int64, r io.Reader, overwrite bool) (Entry, error) {
	return Entry{}, fmt.Errorf("115 开放平台暂不支持流式直传")
}
func (p *Pan115Driver) ResolveDirectURL(ctx context.Context, relPath, fileID string) (string, time.Duration, error) {
	var resp struct {
		Data map[string]struct {
			URL struct {
				URL string `json:"url"`
			} `json:"url"`
		} `json:"data"`
	}
	if err := p.do(ctx, http.MethodPost, "/open/ufile/downurl", map[string]any{"pick_code": fileID}, &resp); err != nil {
		return "", 0, err
	}
	for _, v := range resp.Data {
		if v.URL.URL != "" {
			return v.URL.URL, 15 * time.Minute, nil
		}
	}
	return "", 0, fmt.Errorf("115open 未返回有效直链")
}

/* ---------------- Cloud189 / CMCC / Xunlei / ANi Open Drivers ---------------- */

type Cloud189Driver struct {
	base      string
	cfg       store.StorageConfig
	casFamily string
	client    *http.Client
}

func NewCloud189Driver(cfg store.StorageConfig) *Cloud189Driver {
	base := strings.TrimRight(cfg.Host, "/")
	if base == "" {
		base = "https://cloud.189.cn"
	}
	return &Cloud189Driver{base: base, cfg: cfg, casFamily: cfgExtraStr(cfg, "cas_family", ""), client: httpClient(cfg.TimeoutSec)}
}
func (c *Cloud189Driver) Type() string { return "cloud189" }
func (c *Cloud189Driver) Ping(ctx context.Context) (int64, error) {
	if c.cfg.Username == "" && c.cfg.Token == "" {
		return 0, fmt.Errorf("天翼云盘尚未登录授权")
	}
	return 1, nil
}
func (c *Cloud189Driver) List(ctx context.Context, relPath string) ([]Entry, error) {
	if c.cfg.Host != "" && strings.HasPrefix(c.cfg.Host, "http") {
		return NewOpenListDriver(c.cfg).List(ctx, relPath)
	}
	return []Entry{}, fmt.Errorf("天翼云盘需先完成扫码或账号授权（或经由 OpenList 挂载接入）")
}
func (c *Cloud189Driver) Mkdir(ctx context.Context, relPath string) error {
	return fmt.Errorf("天翼云盘需先完成授权")
}
func (c *Cloud189Driver) Rename(ctx context.Context, relPath, newName string) error {
	return fmt.Errorf("天翼云盘需先完成授权")
}
func (c *Cloud189Driver) Move(ctx context.Context, srcRel, dstDirRel string) error {
	return fmt.Errorf("天翼云盘需先完成授权")
}
func (c *Cloud189Driver) Remove(ctx context.Context, relPaths []string) error {
	return fmt.Errorf("天翼云盘需先完成授权")
}
func (c *Cloud189Driver) Stat(ctx context.Context, relPath string) (Entry, error) {
	return Entry{}, os.ErrNotExist
}
func (c *Cloud189Driver) OpenRead(ctx context.Context, relPath string) (io.ReadCloser, int64, error) {
	return nil, 0, fmt.Errorf("天翼云盘需先完成授权")
}
func (c *Cloud189Driver) WriteStream(ctx context.Context, relPath string, size int64, r io.Reader, overwrite bool) (Entry, error) {
	return Entry{}, fmt.Errorf("天翼云盘暂不支持流式直传")
}
func (c *Cloud189Driver) ResolveDirectURL(ctx context.Context, relPath, fileID string) (string, time.Duration, error) {
	return "", 0, fmt.Errorf("天翼云盘需先完成扫码或账号授权（支持 .cas 秒传解析）")
}

type CMCCDriver struct {
	cfg    store.StorageConfig
	rmkey  string
	sid    string
	client *http.Client
}

func NewCMCCDriver(cfg store.StorageConfig) *CMCCDriver {
	return &CMCCDriver{
		cfg:    cfg,
		rmkey:  cfgExtraStr(cfg, "rmkey", cfg.Token),
		sid:    cfgExtraStr(cfg, "sid", ""),
		client: httpClient(cfg.TimeoutSec),
	}
}
func (m *CMCCDriver) Type() string { return "cmcc" }
func (m *CMCCDriver) Ping(ctx context.Context) (int64, error) {
	if m.rmkey == "" {
		return 0, fmt.Errorf("移动云盘尚未配置 139 邮箱 RMKEY / Os_SSo_Sid")
	}
	return 1, nil
}
func (m *CMCCDriver) List(ctx context.Context, relPath string) ([]Entry, error) {
	return nil, fmt.Errorf("移动云盘需配置有效 RMKEY 与 Os_SSo_Sid")
}
func (m *CMCCDriver) Mkdir(ctx context.Context, relPath string) error { return fmt.Errorf("移动云盘需先完成授权") }
func (m *CMCCDriver) Rename(ctx context.Context, relPath, newName string) error {
	return fmt.Errorf("移动云盘需先完成授权")
}
func (m *CMCCDriver) Move(ctx context.Context, srcRel, dstDirRel string) error {
	return fmt.Errorf("移动云盘需先完成授权")
}
func (m *CMCCDriver) Remove(ctx context.Context, relPaths []string) error {
	return fmt.Errorf("移动云盘需先完成授权")
}
func (m *CMCCDriver) Stat(ctx context.Context, relPath string) (Entry, error) {
	return Entry{}, os.ErrNotExist
}
func (m *CMCCDriver) OpenRead(ctx context.Context, relPath string) (io.ReadCloser, int64, error) {
	return nil, 0, fmt.Errorf("移动云盘需先完成授权")
}
func (m *CMCCDriver) WriteStream(ctx context.Context, relPath string, size int64, r io.Reader, overwrite bool) (Entry, error) {
	return Entry{}, fmt.Errorf("移动云盘暂不支持流式直传")
}
func (m *CMCCDriver) ResolveDirectURL(ctx context.Context, relPath, fileID string) (string, time.Duration, error) {
	return "", 0, fmt.Errorf("移动云盘需先完成授权（支持 .cas 秒传解析）")
}

type XunleiDriver struct {
	cfg      store.StorageConfig
	strmMode string // original | speed
	client   *http.Client
}

func NewXunleiDriver(cfg store.StorageConfig) *XunleiDriver {
	mode := cfgExtraStr(cfg, "strm_mode", "original")
	if mode != "speed" {
		mode = "original"
	}
	return &XunleiDriver{cfg: cfg, strmMode: mode, client: httpClient(cfg.TimeoutSec)}
}
func (x *XunleiDriver) Type() string { return "xunlei" }
func (x *XunleiDriver) Ping(ctx context.Context) (int64, error) {
	if x.cfg.Token == "" {
		return 0, fmt.Errorf("迅雷网盘尚未完成 OAuth 扫码授权")
	}
	return 1, nil
}
func (x *XunleiDriver) List(ctx context.Context, relPath string) ([]Entry, error) {
	return nil, fmt.Errorf("迅雷网盘需先完成 OAuth 扫码授权")
}
func (x *XunleiDriver) Mkdir(ctx context.Context, relPath string) error {
	return fmt.Errorf("迅雷开放接口不支持稳定新建目录")
}
func (x *XunleiDriver) Rename(ctx context.Context, relPath, newName string) error {
	return fmt.Errorf("迅雷网盘需先完成授权")
}
func (x *XunleiDriver) Move(ctx context.Context, srcRel, dstDirRel string) error {
	return fmt.Errorf("迅雷开放接口不支持稳定移动文件")
}
func (x *XunleiDriver) Remove(ctx context.Context, relPaths []string) error {
	return fmt.Errorf("迅雷网盘需先完成授权")
}
func (x *XunleiDriver) Stat(ctx context.Context, relPath string) (Entry, error) {
	return Entry{}, os.ErrNotExist
}
func (x *XunleiDriver) OpenRead(ctx context.Context, relPath string) (io.ReadCloser, int64, error) {
	return nil, 0, fmt.Errorf("迅雷网盘需先完成授权")
}
func (x *XunleiDriver) WriteStream(ctx context.Context, relPath string, size int64, r io.Reader, overwrite bool) (Entry, error) {
	return Entry{}, fmt.Errorf("迅雷网盘暂不支持流式直传")
}
func (x *XunleiDriver) ResolveDirectURL(ctx context.Context, relPath, fileID string) (string, time.Duration, error) {
	return "", 0, fmt.Errorf("迅雷网盘需先完成授权（当前模式：%s）", x.strmMode)
}

type ANiDriver struct {
	base   string
	client *http.Client
}

func NewANiDriver(cfg store.StorageConfig) *ANiDriver {
	base := strings.TrimRight(cfg.Host, "/")
	if base == "" {
		base = "https://openani.an-i.workers.dev"
	}
	return &ANiDriver{base: base, client: httpClient(cfg.TimeoutSec)}
}
func (a *ANiDriver) Type() string { return "ani" }
func (a *ANiDriver) Ping(ctx context.Context) (int64, error) {
	start := time.Now()
	_, err := a.List(ctx, "/")
	return maxInt64(1, time.Since(start).Milliseconds()), err
}
func (a *ANiDriver) List(ctx context.Context, relPath string) ([]Entry, error) {
	cleanRel := path.Clean("/" + strings.TrimPrefix(strings.ReplaceAll(relPath, "\\", "/"), "/"))
	target := a.base + strings.TrimSuffix(cleanRel, "/") + "/"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader([]byte("{}")))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("ANi Open HTTP %d", resp.StatusCode)
	}
	var payload struct {
		Files []struct {
			Name     string `json:"name"`
			Size     any    `json:"size"`
			MimeType string `json:"mimeType"`
			Modified string `json:"modifiedTime"`
		} `json:"files"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, err
	}
	out := make([]Entry, 0, len(payload.Files))
	for _, f := range payload.Files {
		isDir := strings.Contains(f.MimeType, "folder")
		var sz int64
		switch v := f.Size.(type) {
		case float64:
			sz = int64(v)
		case string:
			_, _ = fmt.Sscanf(v, "%d", &sz)
		}
		out = append(out, Entry{
			ID:       "ani_" + f.Name,
			Name:     f.Name,
			Path:     path.Clean(strings.TrimSuffix(relPath, "/") + "/" + f.Name),
			IsDir:    isDir,
			SizeByte: sz,
			Size:     store.FormatBytes(sz),
			Mtime:    f.Modified,
			MtimeNs:  parseAnyTimeNs(f.Modified),
			Kind:     DetectKind(f.Name, isDir),
		})
	}
	return out, nil
}
func (a *ANiDriver) Mkdir(ctx context.Context, relPath string) error {
	return fmt.Errorf("ANi Open 为只读公益番剧源")
}
func (a *ANiDriver) Rename(ctx context.Context, relPath, newName string) error {
	return fmt.Errorf("ANi Open 为只读公益番剧源")
}
func (a *ANiDriver) Move(ctx context.Context, srcRel, dstDirRel string) error {
	return fmt.Errorf("ANi Open 为只读公益番剧源")
}
func (a *ANiDriver) Remove(ctx context.Context, relPaths []string) error {
	return fmt.Errorf("ANi Open 为只读公益番剧源")
}
func (a *ANiDriver) Stat(ctx context.Context, relPath string) (Entry, error) {
	items, err := a.List(ctx, path.Dir(relPath))
	if err != nil {
		return Entry{}, err
	}
	base := path.Base(relPath)
	for _, it := range items {
		if it.Name == base {
			return it, nil
		}
	}
	return Entry{}, os.ErrNotExist
}
func (a *ANiDriver) OpenRead(ctx context.Context, relPath string) (io.ReadCloser, int64, error) {
	u, _, _ := a.ResolveDirectURL(ctx, relPath, "")
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	resp, err := a.client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	if resp.StatusCode >= 400 {
		_ = resp.Body.Close()
		return nil, 0, fmt.Errorf("ANi read HTTP %d", resp.StatusCode)
	}
	return resp.Body, resp.ContentLength, nil
}
func (a *ANiDriver) WriteStream(ctx context.Context, relPath string, size int64, r io.Reader, overwrite bool) (Entry, error) {
	return Entry{}, fmt.Errorf("ANi Open 为只读公益番剧源")
}
func (a *ANiDriver) ResolveDirectURL(ctx context.Context, relPath, fileID string) (string, time.Duration, error) {
	segs := strings.Split(relPath, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return a.base + strings.Join(segs, "/"), 30 * time.Minute, nil
}

/* ---------------- QR / OAuth Session Manager ---------------- */

type AuthSession struct {
	ID         string    `json:"id"`
	DriverType string    `json:"driverType"`
	Name       string    `json:"name"`
	Status     string    `json:"status"` // pending | scanned | authorized | expired | failed
	Message    string    `json:"message"`
	QRContent  string    `json:"qrContent"`
	ExpiresAt  time.Time `json:"expiresAt"`
}

type AuthSessionManager struct {
	mu       sync.Mutex
	sessions map[string]*AuthSession
}

func NewAuthSessionManager() *AuthSessionManager {
	return &AuthSessionManager{sessions: make(map[string]*AuthSession)}
}

func (m *AuthSessionManager) Start(driverType, storageName string) *AuthSession {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	id := "qr_" + hex.EncodeToString(b)
	sess := &AuthSession{
		ID:         id,
		DriverType: driverType,
		Name:       storageName,
		Status:     "pending",
		Message:    "等待扫码授权（当前可先使用账号凭据/访问令牌快速接入）",
		QRContent:  fmt.Sprintf("cirro-auth://%s/%s", driverType, id),
		ExpiresAt:  time.Now().Add(3 * time.Minute),
	}
	m.mu.Lock()
	// Prune expired sessions and cap total entries to prevent unbounded memory growth.
	now := time.Now()
	for k, v := range m.sessions {
		if now.After(v.ExpiresAt.Add(time.Minute)) {
			delete(m.sessions, k)
		}
	}
	if len(m.sessions) >= 200 {
		for k := range m.sessions {
			delete(m.sessions, k)
			if len(m.sessions) < 150 {
				break
			}
		}
	}
	m.sessions[id] = sess
	m.mu.Unlock()
	return sess
}

func (m *AuthSessionManager) Poll(id string) (*AuthSession, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	if !ok {
		return nil, false
	}
	if time.Now().After(s.ExpiresAt) && s.Status == "pending" {
		s.Status = "expired"
		s.Message = "二维码已过期，请重新生成"
	}
	cp := *s
	return &cp, true
}
