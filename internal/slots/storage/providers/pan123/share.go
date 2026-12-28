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
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

var rePan123ShareURL = regexp.MustCompile(`(?i)(?:123pan\.(?:com|cn)|123684\.com|123865\.com|123912\.com)/s/([A-Za-z0-9_-]+)`)

func (p *Driver) ParseShareURL(rawURL, passCode string) (storage.ShareRef, error) {
	uStr := strings.TrimSpace(rawURL)
	m := rePan123ShareURL.FindStringSubmatch(uStr)
	if len(m) != 2 {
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
	return storage.ShareRef{
		Provider:  "pan123",
		RawURL:    uStr,
		ShareID:   m[1],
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
	q := u.Query()
	k, v := signWebPath(u.Path, "web", "3")
	q.Add(k, v)
	u.RawQuery = q.Encode()
	return u.String()
}

func (p *Driver) rememberShareMeta(shareID, fileID string, meta shareFileMeta) {
	p.shareMetaMu.Lock()
	if len(p.shareMeta) >= 8192 {
		p.shareMeta = make(map[string]shareFileMeta)
	}
	p.shareMeta[shareID+"|"+fileID] = meta
	p.shareMetaMu.Unlock()
}

func (p *Driver) getShareMeta(shareID, fileID string) shareFileMeta {
	p.shareMetaMu.RLock()
	m := p.shareMeta[shareID+"|"+fileID]
	p.shareMetaMu.RUnlock()
	return m
}

func (p *Driver) webRequest(ctx context.Context, method, fullURL string, body any, requireAuth bool, out any) error {
	var r io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		r = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, p.signedWebURL(fullURL), r)
	if err != nil {
		return storage.SanitizeNetErr(err)
	}
	req.Header.Set("Origin", p.webBase)
	req.Header.Set("Referer", p.webBase+"/")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Cirro/2.0")
	req.Header.Set("Platform", "web")
	req.Header.Set("App-Version", "3")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if p.webAuthToken != "" {
		req.Header.Set("Authorization", "Bearer "+p.webAuthToken)
	} else if requireAuth {
		return storage.ErrShareChannelNotConfigured
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return storage.SanitizeNetErr(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("123 分享接口请求失败（HTTP %d）", resp.StatusCode)
	}
	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return err
	}
	var status struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	if json.Unmarshal(rawResp, &status) == nil && status.Code != 0 {
		low := strings.ToLower(status.Message)
		if strings.Contains(low, "expired") || strings.Contains(low, "过期") || strings.Contains(low, "不存在") || strings.Contains(low, "取消") {
			return fmt.Errorf("%w: %s", storage.ErrShareExpired, status.Message)
		}
		return fmt.Errorf("123 分享接口错误（错误码 %d）：%s", status.Code, status.Message)
	}
	if out != nil {
		return json.Unmarshal(rawResp, out)
	}
	return nil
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

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for page := 1; page <= 50; page++ {
			q := url.Values{}
			q.Set("limit", strconv.Itoa(limit))
			q.Set("next", "0")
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
					Next     string `json:"Next"`
					InfoList []struct {
						FileID   int64  `json:"FileId"`
						FileName string `json:"FileName"`
						Size     int64  `json:"Size"`
						Type     int    `json:"Type"` // 1=dir
						Etag     string `json:"Etag"`
						UpdateAt string `json:"UpdateAt"`
					} `json:"InfoList"`
				} `json:"data"`
			}
			if err := p.webRequest(ctx, http.MethodGet, p.webBase+"/b/api/share/get?"+q.Encode(), nil, false, &resp); err != nil {
				return out, err
			}
			for _, it := range resp.Data.InfoList {
				if len(out.Entries) >= maxItems {
					out.Truncated = true
					return out, nil
				}
				isDir := it.Type == 1
				fid := strconv.FormatInt(it.FileID, 10)
				rel := path.Clean("/" + strings.TrimPrefix(cur.prefix+"/"+it.FileName, "/"))
				p.rememberShareMeta(ref.ShareID, fid, shareFileMeta{
					FileName: it.FileName,
					Etag:     it.Etag,
					Size:     it.Size,
				})
				out.Entries = append(out.Entries, storage.ShareEntry{
					FileID:   fid,
					ParentID: cur.parentID,
					Name:     it.FileName,
					RelPath:  rel,
					IsDir:    isDir,
					SizeByte: it.Size,
					Mtime:    it.UpdateAt,
				})
				if isDir && opts.MaxDepth > 0 && cur.depth < opts.MaxDepth {
					queue = append(queue, node{parentID: fid, prefix: rel, depth: cur.depth + 1})
				}
			}
			if len(resp.Data.InfoList) == 0 || resp.Data.Next == "-1" {
				break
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
		resp, err := p.client.Do(req)
		if err != nil {
			return storage.ShareSaveResult{}, storage.SanitizeNetErr(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 400 {
			return storage.ShareSaveResult{}, fmt.Errorf("外部 123 转存适配器失败（HTTP %d）", resp.StatusCode)
		}
		var out storage.ShareSaveResult
		if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
			return storage.ShareSaveResult{SavedCount: len(fileIDs), Completed: true}, nil
		}
		return out, nil
	}

	// Default: web_token channel (p123client POST /api/file/copy/async using snake_case).
	if p.webAuthToken == "" {
		return storage.ShareSaveResult{}, storage.ErrShareChannelNotConfigured
	}
	dstDirIDStr, err := p.EnsureDir(ctx, dstDirRel)
	if err != nil {
		return storage.ShareSaveResult{}, err
	}
	dstDirID, _ := strconv.ParseInt(dstDirIDStr, 10, 64)

	fileList := make([]map[string]any, 0, len(fileIDs))
	for _, fid := range fileIDs {
		meta := p.getShareMeta(ref.ShareID, fid)
		idVal, _ := strconv.ParseInt(fid, 10, 64)
		item := map[string]any{
			"file_id":        idVal,
			"parent_file_id": dstDirID,
			"drive_id":       0,
		}
		if idVal == 0 {
			item["file_id"] = fid
		}
		if meta.FileName != "" {
			item["file_name"] = meta.FileName
		}
		if meta.Etag != "" {
			item["etag"] = meta.Etag
		}
		if meta.Size > 0 {
			item["size"] = meta.Size
		}
		fileList = append(fileList, item)
	}
	payload := map[string]any{
		"share_key":     ref.ShareID,
		"current_level": 1,
		"event":         "transfer",
		"file_list":     fileList,
	}
	if ref.PassCode != "" {
		payload["share_pwd"] = ref.PassCode
	}
	var resp struct {
		Data struct {
			TaskID any `json:"task_id"`
		} `json:"data"`
	}
	if err := p.webRequest(ctx, http.MethodPost, p.webBase+"/api/file/copy/async", payload, true, &resp); err != nil {
		return storage.ShareSaveResult{}, err
	}
	taskID := ""
	if resp.Data.TaskID != nil {
		taskID = strings.TrimSpace(fmt.Sprint(resp.Data.TaskID))
	}
	return storage.ShareSaveResult{
		TaskID:     taskID,
		SavedCount: len(fileIDs),
		Completed:  true,
	}, nil
}
