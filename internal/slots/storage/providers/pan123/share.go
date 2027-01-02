//go:build !no_pan123

package pan123

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"math"
	"math/rand"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

var (
	rePan123ShareURL       = regexp.MustCompile(`(?i)(?:123pan\.(?:com|cn)|123684\.com|123685\.com|123865\.com|123912\.com|123592\.com|123panfx\.com)/s/([A-Za-z0-9_-]+)`)
	rePan123OpenShareURL   = regexp.MustCompile(`(?i)[a-z0-9-]+\.share\.123pan\.(?:cn|com)/123pan/([A-Za-z0-9_-]+)`)
	rePan123InlinePassCode = regexp.MustCompile(`(?i)(?:提取码|访问码|密码)\s*[:：=]?\s*([A-Za-z0-9]{4,8})`)

	globalShareMetaMu sync.RWMutex
	globalShareMeta   = make(map[string]shareMetaEntry)
)

type shareMetaEntry struct {
	meta      shareFileMeta
	expiresAt time.Time
}

func (p *Driver) ParseShareURL(rawURL, passCode string) (storage.ShareRef, error) {
	uStr := strings.TrimSpace(rawURL)
	shareID := ""
	if m := rePan123ShareURL.FindStringSubmatch(uStr); len(m) == 2 {
		shareID = m[1]
	} else if m := rePan123OpenShareURL.FindStringSubmatch(uStr); len(m) == 2 {
		shareID = m[1]
	}
	if shareID == "" {
		return storage.ShareRef{}, fmt.Errorf("无效的 123 云盘分享链接：%s", uStr)
	}
	code := strings.TrimSpace(passCode)
	if code == "" {
		if pu, err := url.Parse(uStr); err == nil {
			q := pu.Query()
			if c := strings.TrimSpace(q.Get("pwd")); c != "" {
				code = c
			} else if c := strings.TrimSpace(q.Get("code")); c != "" {
				code = c
			}
		}
	}
	if code == "" {
		if m := rePan123InlinePassCode.FindStringSubmatch(uStr); len(m) == 2 {
			code = m[1]
		}
	}
	return storage.ShareRef{
		Provider:  "pan123",
		RawURL:    uStr,
		ShareID:   shareID,
		PassCode:  code,
		ShareCode: code,
	}, nil
}

// signWebPath reproduces OpenList/drivers/123_share CRC32 query signature 1:1.
func signWebPath(urlPath, osName, version string) (string, string) {
	table := []byte{'a', 'd', 'e', 'f', 'g', 'h', 'l', 'm', 'y', 'i', 'j', 'n', 'o', 'p', 'k', 'q', 'r', 's', 't', 'u', 'b', 'c', 'v', 'w', 's', 'z'}
	random := fmt.Sprintf("%.f", math.Round(1e7*rand.Float64()))
	now := time.Now().In(time.FixedZone("CST", 8*3600))
	timestamp := strconv.FormatInt(now.Unix(), 10)
	nowStr := []byte(now.Format("200601021504"))
	for i := 0; i < len(nowStr); i++ {
		nowStr[i] = table[nowStr[i]-'0']
	}
	timeSign := strconv.FormatUint(uint64(crc32.ChecksumIEEE(nowStr)), 10)
	data := strings.Join([]string{timestamp, random, urlPath, osName, version, timeSign}, "|")
	dataSign := strconv.FormatUint(uint64(crc32.ChecksumIEEE([]byte(data))), 10)
	return timeSign, strings.Join([]string{timestamp, random, dataSign}, "-")
}

func (p *Driver) signedWebURL(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	plat := strings.TrimSpace(p.platform)
	if plat == "" {
		plat = "web"
	}
	q := u.Query()
	k, v := signWebPath(u.Path, plat, "3")
	q.Add(k, v)
	u.RawQuery = q.Encode()
	return u.String()
}

func (p *Driver) rememberShareMeta(shareID, fileID string, meta shareFileMeta) {
	key := shareID + "|" + fileID
	p.shareMetaMu.Lock()
	if len(p.shareMeta) >= 8192 {
		p.shareMeta = make(map[string]shareFileMeta)
	}
	p.shareMeta[key] = meta
	p.shareMetaMu.Unlock()

	now := time.Now()
	globalShareMetaMu.Lock()
	if len(globalShareMeta) >= 8192 {
		for k, v := range globalShareMeta {
			if now.After(v.expiresAt) {
				delete(globalShareMeta, k)
			}
		}
		if len(globalShareMeta) >= 8192 {
			globalShareMeta = make(map[string]shareMetaEntry)
		}
	}
	globalShareMeta[key] = shareMetaEntry{meta: meta, expiresAt: now.Add(30 * time.Minute)}
	globalShareMetaMu.Unlock()
}

func (p *Driver) getShareMeta(shareID, fileID string) shareFileMeta {
	key := shareID + "|" + fileID
	p.shareMetaMu.RLock()
	m, ok := p.shareMeta[key]
	p.shareMetaMu.RUnlock()
	if ok {
		return m
	}
	globalShareMetaMu.RLock()
	ge, gok := globalShareMeta[key]
	globalShareMetaMu.RUnlock()
	if gok && time.Now().Before(ge.expiresAt) {
		return ge.meta
	}
	return shareFileMeta{}
}

func (p *Driver) webRequest(ctx context.Context, method, fullURL string, body any, requireAuth bool, out any) error {
	var bodyBytes []byte
	if body != nil {
		var merr error
		bodyBytes, merr = json.Marshal(body)
		if merr != nil {
			return merr
		}
	}
	backoffs := []time.Duration{400 * time.Millisecond, 1200 * time.Millisecond}
	retries := 0
	anonFallback := false
	stripAuth := false
	idempotent := isIdempotentPan123Endpoint(method, fullURL)
	for {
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
		req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Cirro/2.0")
		plat := strings.TrimSpace(p.platform)
		if plat == "" {
			plat = "web"
		}
		req.Header.Set("Platform", plat)
		req.Header.Set("App-Version", "3")
		if bodyBytes != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		tok := ""
		if !stripAuth {
			tok = p.readWebTokenLocked()
		}
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		} else if requireAuth {
			return storage.ErrShareChannelNotConfigured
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
		storage.DrainAndClose(resp.Body)
		if rerr != nil {
			return rerr
		}
		var status struct {
			Code    *int   `json:"code"`
			Message string `json:"message"`
			TraceID string `json:"trace_id"`
		}
		parsed := json.Unmarshal(rawResp, &status) == nil && status.Code != nil
		bizCode := 0
		if parsed {
			bizCode = *status.Code
		}
		if !requireAuth && !anonFallback && tok != "" && (resp.StatusCode == http.StatusUnauthorized || (parsed && bizCode == 401)) {
			anonFallback = true
			stripAuth = true
			continue
		}
		canRetry := (resp.StatusCode == http.StatusTooManyRequests || (idempotent && isTransient123(resp.StatusCode, bizCode, status.Message))) && retries < len(backoffs)
		if canRetry {
			wait := backoffs[retries]
			if ra := storage.ParseRetryAfter(resp.Header.Get("Retry-After")); ra > 0 {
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
				return fmt.Errorf("123 分享接口请求失败（HTTP %d, code=%d）：%s", resp.StatusCode, bizCode, strings.TrimSpace(status.Message))
			}
			return fmt.Errorf("123 分享接口请求失败（HTTP %d）", resp.StatusCode)
		}
		if !parsed {
			return errors.New("123 分享接口返回非 JSON 响应（可能被网关或风控拦截）")
		}
		if bizCode != 0 {
			low := strings.ToLower(status.Message)
			if strings.Contains(low, "expired") || strings.Contains(low, "过期") || strings.Contains(low, "不存在") || strings.Contains(low, "取消") {
				return fmt.Errorf("%w: %s", storage.ErrShareExpired, status.Message)
			}
			return fmt.Errorf("123 分享接口错误（错误码 %d）：%s", bizCode, status.Message)
		}
		if out != nil {
			return json.Unmarshal(rawResp, out)
		}
		return nil
	}
}

func (p *Driver) ListShare(ctx context.Context, ref storage.ShareRef, opts storage.ShareListOptions) (storage.ShareListResult, error) {
	if ref.ShareID == "" {
		return storage.ShareListResult{}, errors.New("缺少 123 分享码 shareId")
	}
	limit := opts.PageSize
	if limit <= 0 || limit > 100 {
		limit = 100
	}
	maxItems := opts.MaxItems
	if maxItems <= 0 {
		maxItems = 2000
	}
	type node struct {
		parentID string
		prefix   string
		depth    int
	}
	startParent := opts.ParentID
	if startParent == "" {
		startParent = "0"
	}
	queue := []node{{parentID: startParent, prefix: "", depth: 0}}
	var out storage.ShareListResult
	seenFileIDs := make(map[string]bool)

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		nextCursor := "0"
		if cur.depth == 0 {
			if c := strings.TrimSpace(opts.Cursor); c != "" {
				nextCursor = c
			}
		}
		seenNext := make(map[string]bool)
		for page := 1; page <= 50; page++ {
			if err := p.waitWebRate(ctx); err != nil {
				return out, err
			}
			q := url.Values{}
			q.Set("limit", strconv.Itoa(limit))
			q.Set("next", nextCursor)
			q.Set("orderBy", "file_id")
			q.Set("orderDirection", "desc")
			q.Set("parentFileId", cur.parentID)
			q.Set("Page", strconv.Itoa(page))
			q.Set("shareKey", ref.ShareID)
			if ref.PassCode != "" {
				q.Set("SharePwd", ref.PassCode)
			}
			var resp struct {
				Data struct {
					Next     flexString `json:"Next"`
					InfoList []struct {
						FileID   int64    `json:"FileId"`
						FileName string   `json:"FileName"`
						Size     int64    `json:"Size"`
						Type     int      `json:"Type"` // 1=dir
						Trashed  flexBool `json:"Trashed"`
						Etag     string   `json:"Etag"`
						UpdateAt string   `json:"UpdateAt"`
					} `json:"InfoList"`
				} `json:"data"`
			}
			if err := p.webRequest(ctx, http.MethodGet, p.webBase+"/b/api/share/get?"+q.Encode(), nil, false, &resp); err != nil {
				return out, err
			}
			pageNewCount := 0
			for _, it := range resp.Data.InfoList {
				if bool(it.Trashed) {
					continue
				}
				safeName := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(it.FileName, "/", "_"), "\\", "_"))
				if safeName == "" || safeName == "." || safeName == ".." {
					continue
				}
				if len(out.Entries) >= maxItems {
					out.Truncated = true
					return out, nil
				}
				fid := strconv.FormatInt(it.FileID, 10)
				if seenFileIDs[fid] {
					continue
				}
				seenFileIDs[fid] = true
				pageNewCount++
				isDir := it.Type == 1
				rel := path.Clean("/" + strings.TrimPrefix(cur.prefix+"/"+safeName, "/"))
				p.rememberShareMeta(ref.ShareID, fid, shareFileMeta{
					FileName: safeName,
					Etag:     it.Etag,
					Size:     it.Size,
					Type:     it.Type,
				})
				out.Entries = append(out.Entries, storage.ShareEntry{
					FileID:   fid,
					ParentID: cur.parentID,
					Name:     safeName,
					RelPath:  rel,
					IsDir:    isDir,
					SizeByte: it.Size,
					Mtime:    it.UpdateAt,
				})
				if isDir && opts.MaxDepth > 0 && cur.depth < opts.MaxDepth {
					queue = append(queue, node{parentID: fid, prefix: rel, depth: cur.depth + 1})
				}
			}
			nxt := strings.TrimSpace(string(resp.Data.Next))
			noCursor := nxt == "" || nxt == "0" || nxt == "-1"
			if len(resp.Data.InfoList) == 0 || nxt == "-1" || (!noCursor && seenNext[nxt]) || (pageNewCount == 0 && noCursor) {
				if opts.MaxDepth == 0 {
					out.NextCursor = ""
				}
				break
			}
			if noCursor {
				// Some 123 share endpoints paginate strictly by Page without returning Next.
				if len(resp.Data.InfoList) < limit {
					if opts.MaxDepth == 0 {
						out.NextCursor = ""
					}
					break
				}
				if page == 50 {
					out.Truncated = true
					break
				}
				continue
			}
			seenNext[nxt] = true
			nextCursor = nxt
			if opts.MaxDepth == 0 {
				out.NextCursor = nxt
				if opts.PageSize > 0 {
					return out, nil
				}
			}
			if page == 50 {
				out.Truncated = true
			}
		}
	}
	return out, nil
}

func (p *Driver) SearchShare(ctx context.Context, ref storage.ShareRef, keyword string, page, pageSize int) ([]storage.ShareEntry, bool, error) {
	all, err := p.ListShare(ctx, ref, storage.ShareListOptions{MaxDepth: 3, MaxItems: 1000})
	if err != nil {
		return nil, false, err
	}
	kw := strings.ToLower(strings.TrimSpace(keyword))
	var matched []storage.ShareEntry
	for _, it := range all.Entries {
		if kw == "" || strings.Contains(strings.ToLower(it.Name), kw) {
			matched = append(matched, it)
		}
	}
	if pageSize <= 0 {
		pageSize = 50
	}
	if page < 0 {
		page = 0
	}
	start := page * pageSize
	if start >= len(matched) {
		return nil, false, nil
	}
	end := start + pageSize
	hasMore := end < len(matched)
	if end > len(matched) {
		end = len(matched)
	}
	return matched[start:end], hasMore, nil
}

func (p *Driver) SaveShare(ctx context.Context, ref storage.ShareRef, fileIDs []string, dstDirRel string) (storage.ShareSaveResult, error) {
	if ref.ShareID == "" {
		return storage.ShareSaveResult{}, errors.New("缺少 123 分享码 shareId")
	}
	if len(fileIDs) == 0 {
		return storage.ShareSaveResult{}, errors.New("待转存文件 ID 列表不能为空")
	}
	switch p.shareMode {
	case "disabled":
		return storage.ShareSaveResult{}, storage.ErrShareChannelNotConfigured
	case "external_adapter":
		if p.externalURL == "" {
			return storage.ShareSaveResult{}, storage.ErrShareChannelNotConfigured
		}
		if err := storage.ValidateExternalAdapterURL(p.externalURL); err != nil {
			return storage.ShareSaveResult{}, fmt.Errorf("外部 123 转存适配器地址不安全：%w", err)
		}
		raw, _ := json.Marshal(map[string]any{
			"provider":  "pan123",
			"shareId":   ref.ShareID,
			"passCode":  ref.PassCode,
			"fileIds":   fileIDs,
			"dstDirRel": dstDirRel,
		})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.externalURL, bytes.NewReader(raw))
		if err != nil {
			return storage.ShareSaveResult{}, storage.SanitizeNetErr(err)
		}
		req.Header.Set("Content-Type", "application/json")
		extTimeout := 15 * time.Second
		if p.client != nil && p.client.Timeout > 0 {
			extTimeout = p.client.Timeout
		}
		extClient := storage.NewSafeAdapterClient(p.externalURL, extTimeout)
		extClient.Timeout = extTimeout
		defer extClient.CloseIdleConnections()
		resp, err := extClient.Do(req)
		if err != nil {
			return storage.ShareSaveResult{}, storage.SanitizeNetErr(err)
		}
		defer storage.DrainAndClose(resp.Body)
		if resp.StatusCode >= 400 {
			return storage.ShareSaveResult{}, fmt.Errorf("外部 123 转存适配器失败（HTTP %d）", resp.StatusCode)
		}
		var out storage.ShareSaveResult
		if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
			return storage.ShareSaveResult{}, fmt.Errorf("外部 123 转存适配器返回非 JSON 响应（HTTP %d）：%w", resp.StatusCode, err)
		}
		return out, nil
	}

	// Default: web_token channel (p123client POST /b/api/file/copy/async using snake_case).
	if p.readWebTokenLocked() == "" && (p.username == "" || p.password == "") {
		return storage.ShareSaveResult{}, storage.ErrShareChannelNotConfigured
	}
	cleanIDs := make([]string, 0, len(fileIDs))
	for _, rawFID := range fileIDs {
		clean := strings.TrimPrefix(strings.TrimSpace(rawFID), "p123_")
		if clean != "" {
			cleanIDs = append(cleanIDs, clean)
		}
	}
	if len(cleanIDs) == 0 {
		return storage.ShareSaveResult{}, fmt.Errorf("未选择有效的待转存文件 ID")
	}
	fileIDs = cleanIDs
	dstDirIDStr, err := p.EnsureDir(ctx, dstDirRel)
	if err != nil {
		return storage.ShareSaveResult{}, err
	}
	dstDirID, derr := parsePan123DirID(dstDirIDStr)
	if derr != nil {
		return storage.ShareSaveResult{}, derr
	}

	// Cross-request resilience: if any selected fileID lacks cached metadata (file_name/etag/size), fetch share list once.
	needFetchMeta := false
	for _, fid := range fileIDs {
		if m := p.getShareMeta(ref.ShareID, fid); m.FileName == "" {
			needFetchMeta = true
			break
		}
	}
	if needFetchMeta {
		if _, lerr := p.ListShare(ctx, ref, storage.ShareListOptions{MaxDepth: 5, MaxItems: 2000}); lerr != nil {
			return storage.ShareSaveResult{}, lerr
		}
	}

	fileList := make([]map[string]any, 0, len(fileIDs))
	for _, fid := range fileIDs {
		meta := p.getShareMeta(ref.ShareID, fid)
		if strings.TrimSpace(meta.FileName) == "" {
			return storage.ShareSaveResult{}, fmt.Errorf("123 云盘分享文件元数据缺失（file_id=%s），已拒绝提交残缺转存请求", fid)
		}
		idVal, _ := strconv.ParseInt(fid, 10, 64)
		item := map[string]any{
			"file_id":        idVal,
			"parent_file_id": dstDirID,
			"drive_id":       0,
			"file_name":      meta.FileName,
			"type":           meta.Type,
		}
		if idVal == 0 {
			item["file_id"] = fid
		}
		if meta.Type == 0 {
			if meta.Etag != "" {
				item["etag"] = meta.Etag
			}
			if meta.Size > 0 {
				item["size"] = meta.Size
			}
		}
		fileList = append(fileList, item)
	}
	const copyBatchSize = 100
	var lastTaskID string
	savedCount := 0
	allCompleted := true
	for start := 0; start < len(fileList); start += copyBatchSize {
		end := start + copyBatchSize
		if end > len(fileList) {
			end = len(fileList)
		}
		payload := map[string]any{
			"share_key":     ref.ShareID,
			"current_level": 1,
			"event":         "transfer",
			"file_list":     fileList[start:end],
		}
		if ref.PassCode != "" {
			payload["share_pwd"] = ref.PassCode
		}
		var resp struct {
			Data struct {
				TaskID any `json:"task_id"`
			} `json:"data"`
		}
		if err := p.webAPICall(ctx, http.MethodPost, p.webBase+"/b/api/file/copy/async", payload, &resp); err != nil {
			return storage.ShareSaveResult{TaskID: lastTaskID, SavedCount: savedCount, Completed: false}, err
		}
		taskID := ""
		if resp.Data.TaskID != nil {
			cand := strings.TrimSpace(fmt.Sprint(resp.Data.TaskID))
			if cand != "" && cand != "0" && cand != "<nil>" {
				taskID = cand
			}
		}
		if taskID != "" {
			lastTaskID = taskID
			done, werr := p.waitCopyAsyncDone(ctx, taskID)
			if werr != nil {
				return storage.ShareSaveResult{TaskID: taskID, SavedCount: savedCount, Completed: false}, werr
			}
			if !done {
				allCompleted = false
				continue
			}
		}
		savedCount += end - start
	}
	return storage.ShareSaveResult{
		TaskID:     lastTaskID,
		SavedCount: savedCount,
		Completed:  allCompleted,
	}, nil
}

// waitCopyAsyncDone polls 123pan's async share-copy result endpoint with stepped backoff (~35s max).
// Returns (true, nil) when confirmed done, (false, nil) when still running/timed out/endpoint unavailable,
// and (false, err) when the server reports an explicit copy failure.
func (p *Driver) waitCopyAsyncDone(ctx context.Context, taskID string) (bool, error) {
	const maxPolls = 30
	for i := 0; i < maxPolls; i++ {
		var resp struct {
			Data struct {
				Status  int    `json:"status"` // 0/1=pending/running, 2=done, 3/-1=failed
				Message string `json:"message"`
			} `json:"data"`
		}
		err := p.webAPICall(ctx, http.MethodPost, p.webBase+"/b/api/file/copy/async/result", map[string]any{
			"task_id": taskID,
		}, &resp)
		if err != nil {
			msg := strings.ToLower(err.Error())
			if strings.Contains(msg, "http 404") || strings.Contains(msg, "http 405") {
				return false, nil
			}
			return false, err
		}
		switch resp.Data.Status {
		case 2:
			return true, nil
		case -1, 3:
			m := strings.TrimSpace(resp.Data.Message)
			if m == "" {
				m = fmt.Sprintf("123 云盘异步转存失败（task_id=%s）", taskID)
			}
			return false, errors.New(m)
		}
		delay := 500 * time.Millisecond
		if i >= 10 {
			delay = 1500 * time.Millisecond
		}
		if werr := storage.WaitContext(ctx, delay); werr != nil {
			return false, werr
		}
	}
	return false, nil
}
