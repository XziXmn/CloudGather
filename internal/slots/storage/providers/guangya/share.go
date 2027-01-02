//go:build !no_guangya

package guangya

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

var (
	reGuangyaShareURL       = regexp.MustCompile(`(?i)guangyapan\.com/s/([A-Za-z0-9_-]+)`)
	reGuangyaInlinePassCode = regexp.MustCompile(`(?i)(?:提取码|访问码|密码)\s*[:：=]?\s*([A-Za-z0-9]{4,8})`)
)

const shareSaveBatchSize = 100

func (g *Driver) ParseShareURL(rawURL, passCode string) (storage.ShareRef, error) {
	uStr := strings.TrimSpace(rawURL)
	m := reGuangyaShareURL.FindStringSubmatch(uStr)
	if len(m) != 2 {
		return storage.ShareRef{}, fmt.Errorf("无效的光鸭分享链接：%s", uStr)
	}
	code := strings.TrimSpace(passCode)
	if code == "" {
		if pu, err := url.Parse(uStr); err == nil {
			q := pu.Query()
			if c := strings.TrimSpace(q.Get("code")); c != "" {
				code = c
			} else if p := strings.TrimSpace(q.Get("pwd")); p != "" {
				code = p
			}
		}
	}
	if code == "" {
		if m := reGuangyaInlinePassCode.FindStringSubmatch(uStr); len(m) == 2 {
			code = m[1]
		}
	}
	return storage.ShareRef{
		Provider:  "guangya",
		RawURL:    uStr,
		ShareID:   m[1],
		PassCode:  code,
		ShareCode: code,
	}, nil
}

func (g *Driver) getShareAccessToken(ctx context.Context, ref storage.ShareRef) (string, error) {
	var resp struct {
		Data struct {
			AccessToken string `json:"accessToken"`
		} `json:"data"`
	}
	err := g.postPublic(ctx, "/userres/v1/get_share_access_token", map[string]any{
		"shareId": ref.ShareID,
		"code":    ref.PassCode,
	}, &resp)
	if err != nil {
		return "", err
	}
	tok := strings.TrimSpace(resp.Data.AccessToken)
	if tok == "" {
		return "", storage.ErrShareExpired
	}
	return tok, nil
}

type shareListPageResp struct {
	Data struct {
		Total int `json:"total"`
		List  []struct {
			FileID   string `json:"fileId"`
			ParentID string `json:"parentId"`
			FileName string `json:"fileName"`
			FileSize int64  `json:"fileSize"`
			ResType  int    `json:"resType"` // 2 = dir
			UTime    int64  `json:"utime"`
		} `json:"list"`
	} `json:"data"`
}

func (g *Driver) listShareFolder(ctx context.Context, accessToken, parentID string, page, pageSize int) (shareListPageResp, error) {
	var resp shareListPageResp
	err := g.postPublic(ctx, "/userres/v1/get_share_page_files_list", map[string]any{
		"accessToken": accessToken,
		"parentId":    parentID,
		"page":        page,
		"pageSize":    pageSize,
		"orderBy":     0,
		"sortType":    0,
	}, &resp)
	return resp, err
}

func sanitizeShareName(name string) string {
	s := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(name, "/", "_"), "\\", "_"))
	if s == "" || s == "." || s == ".." {
		return ""
	}
	return s
}

func (g *Driver) ListShare(ctx context.Context, ref storage.ShareRef, opts storage.ShareListOptions) (storage.ShareListResult, error) {
	if ref.ShareID == "" {
		return storage.ShareListResult{}, errors.New("缺少光鸭 shareId")
	}
	pageSize := opts.PageSize
	if pageSize <= 0 || pageSize > 100 {
		pageSize = 100
	}
	maxItems := opts.MaxItems
	if maxItems <= 0 {
		maxItems = 2000
	}
	maxDepth := opts.MaxDepth
	if maxDepth < 0 {
		maxDepth = 0
	}
	accTok, err := g.getShareAccessToken(ctx, ref)
	if err != nil {
		return storage.ShareListResult{}, err
	}

	var out storage.ShareListResult
	type node struct {
		parentID string
		prefix   string
		depth    int
	}
	startPage := 0
	if c := strings.TrimSpace(opts.Cursor); c != "" {
		if n, perr := strconv.Atoi(c); perr == nil && n >= 0 {
			startPage = n
		}
	}
	queue := []node{{parentID: opts.ParentID, prefix: "", depth: 0}}
	seenIDs := make(map[string]bool)
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		page := 0
		if cur.depth == 0 {
			page = startPage
		}
		dirLoaded := 0
		for ; page < 100; page++ {
			resp, err := g.listShareFolder(ctx, accTok, cur.parentID, page, pageSize)
			if err != nil {
				return out, err
			}
			dirLoaded += len(resp.Data.List)
			added := 0
			for _, it := range resp.Data.List {
				safeName := sanitizeShareName(it.FileName)
				if safeName == "" {
					continue
				}
				isDir := it.ResType == 2
				dedupeKey := it.FileID
				if dedupeKey == "" {
					dedupeKey = fmt.Sprintf("noid:%s|%s|%t", cur.parentID, safeName, isDir)
				}
				if seenIDs[dedupeKey] {
					continue
				}
				seenIDs[dedupeKey] = true
				added++
				if len(out.Entries) >= maxItems {
					out.Truncated = true
					return out, nil
				}
				rel := path.Clean("/" + strings.TrimPrefix(cur.prefix+"/"+safeName, "/"))
				mt := ""
				if it.UTime > 0 {
					mt = time.Unix(it.UTime, 0).Format(time.RFC3339)
				}
				out.Entries = append(out.Entries, storage.ShareEntry{
					FileID:   it.FileID,
					ParentID: it.ParentID,
					Name:     safeName,
					RelPath:  rel,
					IsDir:    isDir,
					SizeByte: it.FileSize,
					Mtime:    mt,
				})
				if isDir && it.FileID != "" && maxDepth > 0 && cur.depth < maxDepth {
					queue = append(queue, node{parentID: it.FileID, prefix: rel, depth: cur.depth + 1})
				}
			}
			if len(resp.Data.List) == 0 || (added == 0 && (resp.Data.Total <= 0 || (page+1)*pageSize >= resp.Data.Total)) {
				break
			}
			if maxDepth == 0 && opts.PageSize > 0 {
				hasMore := (resp.Data.Total > 0 && (page+1)*pageSize < resp.Data.Total) ||
					(resp.Data.Total <= 0 && len(resp.Data.List) >= pageSize)
				if hasMore {
					out.NextCursor = strconv.Itoa(page + 1)
				} else {
					out.NextCursor = ""
				}
				return out, nil
			}
			if resp.Data.Total > 0 {
				if dirLoaded >= resp.Data.Total {
					break
				}
			} else if len(resp.Data.List) < pageSize {
				break
			}
			if page == 99 {
				out.Truncated = true
			}
		}
	}
	return out, nil
}

func (g *Driver) SearchShare(ctx context.Context, ref storage.ShareRef, keyword string, page, pageSize int) ([]storage.ShareEntry, bool, error) {
	if ref.ShareID == "" {
		return nil, false, errors.New("缺少光鸭 shareId")
	}
	if pageSize <= 0 || pageSize > 100 {
		pageSize = 50
	}
	if page < 0 {
		page = 0
	}
	accTok, err := g.getShareAccessToken(ctx, ref)
	if err != nil {
		return nil, false, err
	}
	var resp shareListPageResp
	if err := g.postPublic(ctx, "/userres/v1/share_page_search_files", map[string]any{
		"accessToken": accTok,
		"keyword":     strings.TrimSpace(keyword),
		"page":        page,
		"pageSize":    pageSize,
	}, &resp); err != nil {
		return nil, false, err
	}
	out := make([]storage.ShareEntry, 0, len(resp.Data.List))
	for _, it := range resp.Data.List {
		safeName := sanitizeShareName(it.FileName)
		if safeName == "" {
			continue
		}
		mt := ""
		if it.UTime > 0 {
			mt = time.Unix(it.UTime, 0).Format(time.RFC3339)
		}
		out = append(out, storage.ShareEntry{
			FileID:   it.FileID,
			ParentID: it.ParentID,
			Name:     safeName,
			RelPath:  "/" + safeName,
			IsDir:    it.ResType == 2,
			SizeByte: it.FileSize,
			Mtime:    mt,
		})
	}
	hasMore := len(resp.Data.List) >= pageSize && (resp.Data.Total <= 0 || (page+1)*pageSize < resp.Data.Total)
	return out, hasMore, nil
}

func (g *Driver) SaveShare(ctx context.Context, ref storage.ShareRef, fileIDs []string, dstDirRel string) (storage.ShareSaveResult, error) {
	if g.authMode != modeFull {
		return storage.ShareSaveResult{}, storage.ErrNotSupported
	}
	if ref.ShareID == "" {
		return storage.ShareSaveResult{}, errors.New("缺少光鸭 shareId")
	}
	if len(fileIDs) == 0 {
		return storage.ShareSaveResult{}, errors.New("待转存文件 ID 列表不能为空")
	}
	parentID, err := g.EnsureDir(ctx, dstDirRel)
	if err != nil {
		return storage.ShareSaveResult{}, err
	}
	accTok, err := g.getShareAccessToken(ctx, ref)
	if err != nil {
		return storage.ShareSaveResult{}, err
	}

	res := storage.ShareSaveResult{Completed: true}
	for start := 0; start < len(fileIDs); start += shareSaveBatchSize {
		end := start + shareSaveBatchSize
		if end > len(fileIDs) {
			end = len(fileIDs)
		}
		batch := fileIDs[start:end]
		var resp struct {
			Data struct {
				TaskID string `json:"taskId"`
			} `json:"data"`
		}
		payload := map[string]any{
			"accessToken": accTok,
			"fileIds":     batch,
			"parentId":    parentID,
		}
		if err := g.postAPI(ctx, "/userres/v1/restore_share", payload, &resp); err != nil {
			res.Completed = false
			return res, err
		}
		if resp.Data.TaskID != "" {
			res.TaskID = resp.Data.TaskID
			if err := g.waitTaskDone(ctx, resp.Data.TaskID); err != nil {
				res.Completed = false
				return res, err
			}
		}
		res.SavedCount += len(batch)
	}
	g.invalidateCachePrefix(storage.JoinRemote(g.root, dstDirRel))
	return res, nil
}
