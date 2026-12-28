//go:build !no_pan123

package pan123

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

var reInfoHash40 = regexp.MustCompile(`^[0-9a-fA-F]{40}$`)

type flexInt64 int64

func (fi *flexInt64) UnmarshalJSON(data []byte) error {
	s := strings.Trim(strings.TrimSpace(string(data)), `"`)
	if s == "" || s == "null" {
		*fi = 0
		return nil
	}
	if v, err := strconv.ParseInt(s, 10, 64); err == nil {
		*fi = flexInt64(v)
		return nil
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		if f >= float64(1<<62) {
			*fi = flexInt64(1<<62 - 1)
			return nil
		}
		*fi = flexInt64(f)
		return nil
	}
	*fi = 0
	return nil
}

func (p *Driver) readWebTokenLocked() string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if tok := strings.TrimSpace(p.webAuthToken); tok != "" {
		return tok
	}
	if p.authMode == "web" {
		return strings.TrimSpace(p.token)
	}
	return ""
}

func (p *Driver) webOrigin() string {
	low := strings.ToLower(p.webBase)
	if strings.Contains(low, "127.0.0.1") || strings.Contains(low, "localhost") {
		return p.webBase
	}
	if strings.Contains(low, "123pan.cn") {
		return "https://yun.123pan.cn"
	}
	return "https://yun.123pan.com"
}

func (p *Driver) deleteFileMeta(fid string) {
	p.fileMetaMu.Lock()
	delete(p.fileMeta, fid)
	p.fileMetaMu.Unlock()
}

type flexBool bool

func (b *flexBool) UnmarshalJSON(data []byte) error {
	s := strings.TrimSpace(strings.ToLower(string(data)))
	switch s {
	case "", "null", "false", "0", `"0"`, `"false"`:
		*b = false
		return nil
	case "true", "1", `"1"`, `"true"`:
		*b = true
		return nil
	}
	return fmt.Errorf("invalid bool value: %s", s)
}

type flexString string

func (fs *flexString) UnmarshalJSON(data []byte) error {
	s := strings.TrimSpace(string(data))
	if s == "" || s == "null" {
		*fs = ""
		return nil
	}
	var str string
	if err := json.Unmarshal(data, &str); err == nil {
		*fs = flexString(str)
		return nil
	}
	*fs = flexString(strings.Trim(s, `"`))
	return nil
}

type webFileObj struct {
	FileName    string   `json:"FileName"`
	Size        int64    `json:"Size"`
	UpdateAt    string   `json:"UpdateAt"`
	FileID      int64    `json:"FileId"`
	Type        int      `json:"Type"` // 1=dir
	Status      int      `json:"Status"`
	PunishFlag  int      `json:"PunishFlag"`
	Etag        string   `json:"Etag"`
	S3KeyFlag   string   `json:"S3KeyFlag"`
	DownloadURL string   `json:"DownloadUrl"`
	Trashed     flexBool `json:"Trashed"`
}

const fileMetaCacheTTL = 5 * time.Minute

func (p *Driver) rememberFileMeta(f webFileObj) {
	if f.FileID <= 0 {
		return
	}
	fid := strconv.FormatInt(f.FileID, 10)
	p.fileMetaMu.Lock()
	if len(p.fileMeta) >= 8192 {
		p.fileMeta = make(map[string]cachedWebFileMeta)
	}
	p.fileMeta[fid] = cachedWebFileMeta{obj: f, fetchedAt: time.Now()}
	p.fileMetaMu.Unlock()
}

func (p *Driver) getFileMeta(fid string) (webFileObj, bool) {
	p.fileMetaMu.RLock()
	entry, ok := p.fileMeta[fid]
	p.fileMetaMu.RUnlock()
	if !ok || time.Since(entry.fetchedAt) > fileMetaCacheTTL {
		return webFileObj{}, false
	}
	return entry.obj, true
}

func (p *Driver) activeWebToken(ctx context.Context) (string, error) {
	if tok := p.readWebTokenLocked(); tok != "" {
		return tok, nil
	}
	if p.username != "" && p.password != "" {
		return p.webLoginPassword(ctx, "")
	}
	return "", errors.New("123 云盘未登录，请使用账号密码或扫码登录")
}

func (p *Driver) waitWebRate(ctx context.Context) error {
	// Respect OpenList's gentle API pacing (bypass in localhost httptest).
	if strings.Contains(p.webBase, "127.0.0.1") || strings.Contains(p.webBase, "localhost") {
		return nil
	}
	p.rateMu.Lock()
	now := time.Now()
	wait := time.Until(p.nextAPITime)
	if wait < 0 {
		wait = 0
	}
	p.nextAPITime = now.Add(wait + 700*time.Millisecond)
	p.rateMu.Unlock()
	if wait > 0 {
		return waitCtx(ctx, wait)
	}
	return nil
}

func (p *Driver) webAPICall(ctx context.Context, method, fullURL string, body any, out any) error {
	var bodyBytes []byte
	if body != nil {
		var merr error
		bodyBytes, merr = json.Marshal(body)
		if merr != nil {
			return merr
		}
	}
	backoffs := []time.Duration{400 * time.Millisecond, 1200 * time.Millisecond}
	retried := false
	retries := 0
	idempotent := isIdempotentPan123Endpoint(method, fullURL)
	for {
		tok, err := p.activeWebToken(ctx)
		if err != nil {
			return err
		}
		var r io.Reader
		if bodyBytes != nil {
			r = bytes.NewReader(bodyBytes)
		}
		req, err := http.NewRequestWithContext(ctx, method, p.signedWebURL(fullURL), r)
		if err != nil {
			return storage.SanitizeNetErr(err)
		}
		origin := p.webOrigin()
		req.Header.Set("Origin", origin)
		req.Header.Set("Referer", origin+"/")
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) openlist-client")
		plat := strings.TrimSpace(p.platform)
		if plat == "" {
			plat = "web"
		}
		req.Header.Set("Platform", plat)
		req.Header.Set("App-Version", "3")
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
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
		traceID := strings.TrimSpace(resp.Header.Get("x-traceID"))
		drainAndClose(resp.Body)
		if rerr != nil {
			return rerr
		}
		var status struct {
			Code    *int   `json:"code"`
			Message string `json:"message"`
		}
		parsed := json.Unmarshal(rawResp, &status) == nil && status.Code != nil
		bizCode := 0
		if parsed {
			bizCode = *status.Code
		}
		if (resp.StatusCode == http.StatusUnauthorized || (parsed && bizCode == 401)) && !retried && p.username != "" && p.password != "" {
			retried = true
			if _, lerr := p.webLoginPassword(ctx, tok); lerr != nil {
				return lerr
			}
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
			if parsed {
				if traceID != "" {
					return fmt.Errorf("123 云盘 Web 请求失败（HTTP %d, code=%d, trace=%s）：%s", resp.StatusCode, bizCode, traceID, strings.TrimSpace(status.Message))
				}
				return fmt.Errorf("123 云盘 Web 请求失败（HTTP %d, code=%d）：%s", resp.StatusCode, bizCode, strings.TrimSpace(status.Message))
			}
			return fmt.Errorf("123 云盘 Web 请求失败（HTTP %d）", resp.StatusCode)
		}
		if !parsed {
			return errors.New("123 云盘 Web 接口返回非 JSON 响应（可能被网关或风控拦截）")
		}
		if bizCode != 0 {
			if traceID != "" {
				return fmt.Errorf("123 云盘 Web 接口错误（code=%d, trace=%s）：%s", bizCode, traceID, status.Message)
			}
			return fmt.Errorf("123 云盘 Web 接口错误（code=%d）：%s", bizCode, status.Message)
		}
		if out != nil {
			return json.Unmarshal(rawResp, out)
		}
		return nil
	}
}

func make123Thumb(downloadURL, fileName string) string {
	if downloadURL == "" {
		return ""
	}
	du, err := url.Parse(downloadURL)
	if err != nil {
		return ""
	}
	du.Path = strings.TrimSuffix(du.Path, "_24_24") + "_70_70"
	q := du.Query()
	q.Set("w", "70")
	q.Set("h", "70")
	if !q.Has("type") {
		q.Set("type", strings.TrimPrefix(path.Ext(fileName), "."))
	}
	if !q.Has("trade_key") {
		q.Set("trade_key", "123pan-thumbnail")
	}
	du.RawQuery = q.Encode()
	return du.String()
}

func (p *Driver) webListByParentID(ctx context.Context, parentID, fullPath, relPath string) ([]storage.Entry, error) {
	const maxPages = 1000
	out := make([]storage.Entry, 0)
	nextCursor := "0"
	seenNext := make(map[string]bool)
	seenFileIDs := make(map[int64]bool)
	seenNoIDNames := make(map[string]bool)
	for page := 1; page <= maxPages; page++ {
		if err := p.waitWebRate(ctx); err != nil {
			return nil, err
		}
		q := url.Values{
			"driveId":              {"0"},
			"limit":                {"100"},
			"next":                 {nextCursor},
			"orderBy":              {"file_id"},
			"orderDirection":       {"desc"},
			"parentFileId":         {parentID},
			"trashed":              {"false"},
			"SearchData":           {""},
			"Page":                 {strconv.Itoa(page)},
			"OnlyLookAbnormalFile": {"0"},
			"event":                {"homeListFile"},
			"operateType":          {"4"},
			"inDirectSpace":        {"false"},
		}
		var resp struct {
			Data struct {
				Next     flexString   `json:"Next"`
				Total    int          `json:"Total"`
				InfoList []webFileObj `json:"InfoList"`
			} `json:"data"`
		}
		if err := p.webAPICall(ctx, http.MethodGet, p.webBase+"/b/api/file/list/new?"+q.Encode(), nil, &resp); err != nil {
			return nil, err
		}
		added := 0
		for _, f := range resp.Data.InfoList {
			if bool(f.Trashed) || f.Status > 100 || f.PunishFlag != 0 {
				continue
			}
			if f.FileID > 0 {
				if seenFileIDs[f.FileID] {
					continue
				}
				seenFileIDs[f.FileID] = true
			} else {
				nameKey := strings.ToLower(strings.TrimSpace(f.FileName))
				if nameKey == "" || seenNoIDNames[nameKey] {
					continue
				}
				seenNoIDNames[nameKey] = true
			}
			added++
			p.rememberFileMeta(f)
			isDir := f.Type == 1
			childPath := path.Clean(strings.TrimSuffix(relPath, "/") + "/" + f.FileName)
			cacheKey := path.Clean(strings.TrimSuffix(fullPath, "/") + "/" + f.FileName)
			fid := strconv.FormatInt(f.FileID, 10)
			if isDir {
				p.setCache(cacheKey, fid)
			}
			out = append(out, storage.Entry{
				ID:        "p123_" + fid,
				FileID:    fid,
				Name:      f.FileName,
				Path:      childPath,
				IsDir:     isDir,
				SizeByte:  f.Size,
				Size:      storage.FormatBytes(f.Size),
				Mtime:     f.UpdateAt,
				MtimeNs:   storage.ParseAnyTimeNs(f.UpdateAt),
				ThumbURL:  make123Thumb(f.DownloadURL, f.FileName),
				Hash:      strings.ToLower(strings.TrimSpace(f.Etag)),
				S3KeyFlag: f.S3KeyFlag,
				Kind:      storage.DetectKind(f.FileName, isDir),
			})
		}
		nxt := strings.TrimSpace(string(resp.Data.Next))
		if len(resp.Data.InfoList) == 0 || nxt == "-1" {
			break
		}
		if (nxt == "" || nxt == "0") && (added == 0 || len(resp.Data.InfoList) < 100 || (resp.Data.Total > 0 && len(out) >= resp.Data.Total)) {
			break
		}
		if page == maxPages {
			return nil, fmt.Errorf("123 云盘目录条目过多（超过 %d 页），为防漏项已中止扫描", maxPages)
		}
		if nxt != "" && nxt != "0" {
			if seenNext[nxt] {
				return nil, fmt.Errorf("123 云盘分页游标重复（Next=%s），为防漏项已中止扫描", nxt)
			}
			seenNext[nxt] = true
			nextCursor = nxt
		}
	}
	return out, nil
}

func (p *Driver) webGetFileInfoByID(ctx context.Context, fileID string) (webFileObj, error) {
	if f, ok := p.getFileMeta(fileID); ok && f.Etag != "" {
		return f, nil
	}
	idVal, err := strconv.ParseInt(fileID, 10, 64)
	if err != nil {
		return webFileObj{}, fmt.Errorf("无效的 123 文件 ID：%s", fileID)
	}
	var resp struct {
		Data struct {
			InfoList []webFileObj `json:"infoList"`
		} `json:"data"`
	}
	if err := p.webAPICall(ctx, http.MethodPost, p.webBase+"/b/api/file/info", map[string]any{
		"fileIdList": []map[string]any{{"FileId": idVal}},
	}, &resp); err != nil {
		return webFileObj{}, err
	}
	if len(resp.Data.InfoList) == 0 {
		return webFileObj{}, os.ErrNotExist
	}
	f := resp.Data.InfoList[0]
	if bool(f.Trashed) {
		return webFileObj{}, os.ErrNotExist
	}
	p.rememberFileMeta(f)
	return f, nil
}

// webResolveDirectURL mirrors OpenList drivers/123 Link() 1:1 (Base64 params decode + 302 Location unwrap).
func (p *Driver) webResolveDirectURL(ctx context.Context, relPath, fileID string) (string, time.Duration, error) {
	var f webFileObj
	var err error
	if fileID != "" {
		f, err = p.webGetFileInfoByID(ctx, fileID)
		if err != nil {
			return "", 0, err
		}
	} else {
		st, serr := p.Stat(ctx, relPath)
		if serr != nil {
			return "", 0, serr
		}
		f, err = p.webGetFileInfoByID(ctx, st.FileID)
		if err != nil {
			return "", 0, err
		}
	}
	if f.Type == 1 {
		return "", 0, errors.New("不能对目录解析直链")
	}
	var resp struct {
		Data struct {
			DownloadURL string `json:"DownloadUrl"`
		} `json:"data"`
	}
	if err := p.webAPICall(ctx, http.MethodPost, p.webBase+"/b/api/file/download_info", map[string]any{
		"driveId":   0,
		"etag":      f.Etag,
		"fileId":    f.FileID,
		"fileName":  f.FileName,
		"s3keyFlag": f.S3KeyFlag,
		"size":      f.Size,
		"type":      f.Type,
	}, &resp); err != nil {
		return "", 0, err
	}
	dlRaw := strings.TrimSpace(resp.Data.DownloadURL)
	if dlRaw == "" {
		return "", 0, errors.New("123 云盘未返回下载链接")
	}
	ou, err := url.Parse(dlRaw)
	if err != nil {
		return dlRaw, 10 * time.Minute, nil
	}
	target := ou.String()
	if encParams := ou.Query().Get("params"); encParams != "" {
		for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
			if dec, derr := enc.DecodeString(encParams); derr == nil {
				if pu, perr := url.Parse(string(dec)); perr == nil && pu.Scheme != "" {
					target = pu.String()
					break
				}
			}
		}
	}
	noRedirClient := &http.Client{
		Timeout:   10 * time.Second,
		Transport: p.client.Transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	if tu, uerr := url.Parse(target); uerr != nil || (tu.Scheme != "http" && tu.Scheme != "https") {
		return "", 0, fmt.Errorf("123 云盘直链协议非法：%s", target)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return target, 10 * time.Minute, nil
	}
	req.Header.Set("Range", "bytes=0-0")
	req.Header.Set("Referer", p.webOrigin()+"/")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Cirro/2.0")
	res, err := noRedirClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return "", 0, ctx.Err()
		}
		return target, computeSignedURLTTL(target, 10*time.Minute), nil
	}
	defer drainAndClose(res.Body)
	if res.StatusCode >= 400 {
		return "", 0, fmt.Errorf("123 云盘直链解析失败（HTTP %d）", res.StatusCode)
	}
	if res.StatusCode == http.StatusFound || res.StatusCode == http.StatusMovedPermanently || res.StatusCode == http.StatusSeeOther || res.StatusCode == http.StatusTemporaryRedirect || res.StatusCode == http.StatusPermanentRedirect {
		if loc := strings.TrimSpace(res.Header.Get("Location")); loc != "" {
			if lu, lerr := url.Parse(loc); lerr == nil && res.Request != nil && res.Request.URL != nil {
				loc = res.Request.URL.ResolveReference(lu).String()
			}
			if lu, lerr := url.Parse(loc); lerr != nil || (lu.Scheme != "http" && lu.Scheme != "https") {
				return "", 0, fmt.Errorf("123 云盘直链重定向协议非法：%s", loc)
			}
			return loc, computeSignedURLTTL(loc, 20*time.Minute), nil
		}
	} else if res.StatusCode < 300 && strings.Contains(strings.ToLower(res.Header.Get("Content-Type")), "json") {
		rawBody, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		var redirResp struct {
			Data struct {
				RedirectURL string `json:"redirect_url"`
			} `json:"data"`
		}
		if json.Unmarshal(rawBody, &redirResp) == nil && redirResp.Data.RedirectURL != "" {
			rurl := strings.TrimSpace(redirResp.Data.RedirectURL)
			if ru, rerr := url.Parse(rurl); rerr != nil || (ru.Scheme != "http" && ru.Scheme != "https") {
				return "", 0, fmt.Errorf("123 云盘直链返回协议非法：%s", rurl)
			}
			return rurl, computeSignedURLTTL(rurl, 20*time.Minute), nil
		}
	}
	return target, computeSignedURLTTL(target, 15*time.Minute), nil
}

// computeSignedURLTTL inspects common CDN expiration parameters (t/e/expires/X-Amz-Expires/auth_key)
// and subtracts a 60s safety margin, returning -time.Second if already expired/imminent (do not cache)
// or clamped to max 20m.
func computeSignedURLTTL(rawURL string, fallback time.Duration) time.Duration {
	const maxTTL = 20 * time.Minute
	clamp := func(d time.Duration) time.Duration {
		if d <= 0 {
			return -time.Second
		}
		if d > maxTTL {
			return maxTTL
		}
		return d
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return fallback
	}
	q := u.Query()
	now := time.Now()
	if authKey := strings.TrimSpace(q.Get("auth_key")); authKey != "" {
		if idx := strings.IndexByte(authKey, '-'); idx > 0 {
			if ts, err := strconv.ParseInt(authKey[:idx], 10, 64); err == nil && ts > 1_000_000_000 {
				return clamp(time.Until(time.Unix(ts, 0)) - 60*time.Second)
			}
		}
	}
	for _, key := range []string{"t", "e", "expires", "Expires"} {
		v := strings.TrimSpace(q.Get(key))
		if v == "" {
			continue
		}
		if ts, err := strconv.ParseInt(v, 10, 64); err == nil && ts > now.Unix()-3600 {
			return clamp(time.Until(time.Unix(ts, 0)) - 60*time.Second)
		}
	}
	if amzExp := strings.TrimSpace(q.Get("X-Amz-Expires")); amzExp != "" {
		if secs, err := strconv.ParseInt(amzExp, 10, 64); err == nil && secs > 0 {
			if dateStr := strings.TrimSpace(q.Get("X-Amz-Date")); dateStr != "" {
				if t, err := time.Parse("20060102T150405Z", dateStr); err == nil {
					return clamp(time.Until(t.Add(time.Duration(secs)*time.Second)) - 60*time.Second)
				}
			}
			return clamp(time.Duration(secs)*time.Second - 60*time.Second)
		}
	}
	return fallback
}

func (p *Driver) webMkdirByParent(ctx context.Context, parentID, dirName string) (string, error) {
	var resp struct {
		Data struct {
			Info struct {
				FileID int64 `json:"FileId"`
			} `json:"Info"`
			FileID int64 `json:"FileId"`
		} `json:"data"`
	}
	pidVal, _ := strconv.ParseInt(parentID, 10, 64)
	if err := p.webAPICall(ctx, http.MethodPost, p.webBase+"/b/api/file/upload_request", map[string]any{
		"driveId":      0,
		"etag":         "",
		"fileName":     dirName,
		"parentFileId": pidVal,
		"size":         0,
		"type":         1,
	}, &resp); err != nil {
		return "", err
	}
	fid := resp.Data.Info.FileID
	if fid == 0 {
		fid = resp.Data.FileID
	}
	if fid <= 0 {
		return "", errors.New("123 云盘创建目录未返回有效 ID")
	}
	return strconv.FormatInt(fid, 10), nil
}

func (p *Driver) webRename(ctx context.Context, fileID, newName string) error {
	fidVal, _ := strconv.ParseInt(fileID, 10, 64)
	return p.webAPICall(ctx, http.MethodPost, p.webBase+"/b/api/file/rename", map[string]any{
		"driveId":  0,
		"fileId":   fidVal,
		"fileName": newName,
	}, nil)
}

func (p *Driver) webMove(ctx context.Context, fileID, dstDirID string) error {
	fidVal, _ := strconv.ParseInt(fileID, 10, 64)
	dstVal, _ := strconv.ParseInt(dstDirID, 10, 64)
	return p.webAPICall(ctx, http.MethodPost, p.webBase+"/b/api/file/mod_pid", map[string]any{
		"fileIdList":   []map[string]any{{"FileId": fidVal}},
		"parentFileId": dstVal,
	}, nil)
}

func (p *Driver) webRemove(ctx context.Context, fileIDs []string) error {
	list := make([]webFileObj, 0, len(fileIDs))
	for _, fid := range fileIDs {
		f, err := p.webGetFileInfoByID(ctx, fid)
		if err != nil {
			fidVal, _ := strconv.ParseInt(fid, 10, 64)
			f = webFileObj{FileID: fidVal}
		}
		list = append(list, f)
	}
	return p.webAPICall(ctx, http.MethodPost, p.webBase+"/b/api/file/trash", map[string]any{
		"driveId":           0,
		"operation":         true,
		"fileTrashInfoList": list,
	}, nil)
}

func (p *Driver) webGetQuota(ctx context.Context) (storage.QuotaInfo, error) {
	var resp struct {
		Data struct {
			SpaceUsed           flexInt64 `json:"SpaceUsed"`
			SpacePermanent      flexInt64 `json:"SpacePermanent"`
			SpaceTemp           flexInt64 `json:"SpaceTemp"`
			SpaceUsedTotal      flexInt64 `json:"SpaceUsedTotal"`
			SpacePermanentTotal flexInt64 `json:"SpacePermanentTotal"`
		} `json:"data"`
	}
	if err := p.webAPICall(ctx, http.MethodGet, p.webBase+"/b/api/user/info", nil, &resp); err != nil {
		return storage.QuotaInfo{}, err
	}
	used := int64(resp.Data.SpaceUsed)
	if used <= 0 && resp.Data.SpaceUsedTotal > 0 {
		used = int64(resp.Data.SpaceUsedTotal)
	}
	perm := int64(resp.Data.SpacePermanent)
	if perm <= 0 && resp.Data.SpacePermanentTotal > 0 {
		perm = int64(resp.Data.SpacePermanentTotal)
	}
	total := perm + int64(resp.Data.SpaceTemp)
	free := total - used
	if free < 0 {
		free = 0
	}
	return storage.QuotaInfo{
		TotalBytes: total,
		UsedBytes:  used,
		FreeBytes:  free,
		CheckedAt:  time.Now(),
	}, nil
}

/* ---------------- Web Offline Download (OpenList drivers/123) ---------------- */

func normalizeOfflineInputURL(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if reInfoHash40.MatchString(trimmed) {
		return "magnet:?xt=urn:btih:" + strings.ToLower(trimmed)
	}
	return trimmed
}

func (p *Driver) webResolveOffline(ctx context.Context, rawURL string) (storage.OfflineResolveResult, error) {
	rawURL = normalizeOfflineInputURL(rawURL)
	var resp struct {
		Data struct {
			List []struct {
				Result int    `json:"result"`
				ID     int64  `json:"id"`
				ErrMsg string `json:"err_msg"`
				Files  []struct {
					ID   int64  `json:"id"`
					Name string `json:"name"`
					Size int64  `json:"size"`
				} `json:"files"`
			} `json:"list"`
		} `json:"data"`
	}
	if err := p.webAPICall(ctx, http.MethodPost, p.webBase+"/b/api/v2/offline_download/task/resolve", map[string]any{
		"urls": rawURL,
	}, &resp); err != nil {
		return storage.OfflineResolveResult{}, err
	}
	if len(resp.Data.List) == 0 {
		return storage.OfflineResolveResult{}, errors.New("123 云盘离线解析返回空列表")
	}
	first := resp.Data.List[0]
	if first.Result != 0 {
		msg := strings.TrimSpace(first.ErrMsg)
		if msg == "" {
			msg = "离线链接解析失败"
		}
		return storage.OfflineResolveResult{}, errors.New(msg)
	}
	files := make([]storage.OfflineFileItem, 0, len(first.Files))
	rec := make([]int, 0, len(first.Files))
	for _, f := range first.Files {
		files = append(files, storage.OfflineFileItem{
			Index: int(f.ID),
			Name:  f.Name,
			Size:  f.Size,
		})
		if f.ID > 0 {
			rec = append(rec, int(f.ID))
		}
	}
	lowURL := strings.ToLower(strings.TrimSpace(rawURL))
	if reInfoHash40.MatchString(strings.TrimSpace(rawURL)) {
		rawURL = "magnet:?xt=urn:btih:" + strings.TrimSpace(rawURL)
		lowURL = strings.ToLower(rawURL)
	}
	resType := "url"
	if strings.HasPrefix(lowURL, "magnet:") {
		resType = "magnet"
	} else if strings.HasPrefix(lowURL, "ed2k:") {
		resType = "ed2k"
	}
	return storage.OfflineResolveResult{
		ResolvedURL:      rawURL,
		ResType:          resType,
		Files:            files,
		RecommendIndexes: rec,
	}, nil
}

func (p *Driver) webCreateOfflineTask(ctx context.Context, req storage.OfflineCreateRequest) (storage.OfflineTask, error) {
	var resolveResp struct {
		Data struct {
			List []struct {
				Result int    `json:"result"`
				ID     int64  `json:"id"`
				ErrMsg string `json:"err_msg"`
				Files  []struct {
					ID int64 `json:"id"`
				} `json:"files"`
			} `json:"list"`
		} `json:"data"`
	}
	if err := p.webAPICall(ctx, http.MethodPost, p.webBase+"/b/api/v2/offline_download/task/resolve", map[string]any{
		"urls": normalizeOfflineInputURL(req.URL),
	}, &resolveResp); err != nil {
		return storage.OfflineTask{}, err
	}
	if len(resolveResp.Data.List) == 0 || resolveResp.Data.List[0].Result != 0 || resolveResp.Data.List[0].ID == 0 {
		msg := "123 云盘离线资源解析失败"
		if len(resolveResp.Data.List) > 0 && resolveResp.Data.List[0].ErrMsg != "" {
			msg = resolveResp.Data.List[0].ErrMsg
		}
		return storage.OfflineTask{}, errors.New(msg)
	}
	first := resolveResp.Data.List[0]
	var selectIDs []int64
	if len(req.FileIndexes) > 0 {
		for _, id := range req.FileIndexes {
			if id >= 0 {
				selectIDs = append(selectIDs, int64(id))
			}
		}
		if len(selectIDs) == 0 {
			return storage.OfflineTask{}, errors.New("指定的文件索引列表全部无效，已取消提交离线任务")
		}
	} else {
		for _, f := range first.Files {
			if f.ID > 0 {
				selectIDs = append(selectIDs, f.ID)
			}
		}
	}
	if len(selectIDs) == 0 {
		return storage.OfflineTask{}, errors.New("离线资源内没有可选文件")
	}
	dstDirIDStr, err := p.EnsureDir(ctx, req.DstDirRel)
	if err != nil {
		return storage.OfflineTask{}, err
	}
	dstDirID, _ := strconv.ParseInt(dstDirIDStr, 10, 64)
	var submitResp struct {
		Data struct {
			TaskList []struct {
				TaskID int64 `json:"task_id"`
				Result int   `json:"result"`
			} `json:"task_list"`
		} `json:"data"`
	}
	if err := p.webAPICall(ctx, http.MethodPost, p.webBase+"/b/api/v2/offline_download/task/submit", map[string]any{
		"resource_list": []map[string]any{
			{
				"resource_id":    first.ID,
				"select_file_id": selectIDs,
			},
		},
		"upload_dir": dstDirID,
	}, &submitResp); err != nil {
		return storage.OfflineTask{}, err
	}
	if len(submitResp.Data.TaskList) == 0 || submitResp.Data.TaskList[0].Result != 0 || submitResp.Data.TaskList[0].TaskID == 0 {
		resCode := 0
		if len(submitResp.Data.TaskList) > 0 {
			resCode = submitResp.Data.TaskList[0].Result
		}
		return storage.OfflineTask{}, fmt.Errorf("123 云盘提交离线任务失败（result=%d）", resCode)
	}
	tid := strconv.FormatInt(submitResp.Data.TaskList[0].TaskID, 10)
	return storage.OfflineTask{
		TaskID:    tid,
		Name:      req.NewName,
		URL:       req.URL,
		Status:    "pending",
		Progress:  0,
		UpdatedAt: time.Now().Format(time.RFC3339),
	}, nil
}

func map123WebOfflineStatus(st int) string {
	switch st {
	case 0, 3:
		return "running" // 0=进行中, 3=重试中
	case 1:
		return "failed" // 1=下载失败
	case 2:
		return "completed" // 2=下载成功
	case 4:
		return "pending" // 4=等待中
	default:
		return "running"
	}
}

func (p *Driver) webListOfflineTasks(ctx context.Context, page, pageSize int) ([]storage.OfflineTask, bool, error) {
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 || pageSize > 100 {
		pageSize = 50
	}
	var resp struct {
		Data struct {
			Total int `json:"total"`
			List  []struct {
				TaskID     int64   `json:"task_id"`
				Name       string  `json:"name"`
				Status     int     `json:"status"`
				Progress   float64 `json:"progress"`
				UploadIDR  int64   `json:"upload_idr"`
				UploadName string  `json:"upload_name"`
			} `json:"list"`
		} `json:"data"`
	}
	if err := p.webAPICall(ctx, http.MethodPost, p.webBase+"/b/api/offline_download/task/list", map[string]any{
		"current_page": page,
		"page_size":    pageSize,
		"status_arr":   []int{0, 1, 2, 3, 4},
	}, &resp); err != nil {
		return nil, false, err
	}
	items := make([]storage.OfflineTask, 0, len(resp.Data.List))
	for _, tk := range resp.Data.List {
		prog := int(tk.Progress)
		if prog < 0 {
			prog = 0
		}
		if prog > 100 {
			prog = 100
		}
		items = append(items, storage.OfflineTask{
			TaskID:    strconv.FormatInt(tk.TaskID, 10),
			Name:      tk.Name,
			Status:    map123WebOfflineStatus(tk.Status),
			Progress:  prog,
			ParentID:  strconv.FormatInt(tk.UploadIDR, 10),
			UpdatedAt: time.Now().Format(time.RFC3339),
		})
	}
	return items, page*pageSize < resp.Data.Total, nil
}

func (p *Driver) webDeleteOfflineTasks(ctx context.Context, taskIDs []string) error {
	ids := make([]int64, 0, len(taskIDs))
	for _, tid := range taskIDs {
		if n, err := strconv.ParseInt(strings.TrimSpace(tid), 10, 64); err == nil && n > 0 {
			ids = append(ids, n)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	return p.webAPICall(ctx, http.MethodPost, p.webBase+"/b/api/offline_download/task/delete", map[string]any{
		"task_ids":   ids,
		"status_arr": []int{},
	}, nil)
}
