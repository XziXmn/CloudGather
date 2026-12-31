//go:build !no_guangya

package guangya

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

func (g *Driver) getOfflineResolveCache(key string) (storage.OfflineResolveResult, bool) {
	g.offlineResolveMu.Lock()
	defer g.offlineResolveMu.Unlock()
	if g.offlineResolveCache == nil {
		return storage.OfflineResolveResult{}, false
	}
	ent, ok := g.offlineResolveCache[key]
	if !ok {
		return storage.OfflineResolveResult{}, false
	}
	if time.Since(ent.fetchedAt) > offlineResolveCacheTTL {
		delete(g.offlineResolveCache, key)
		return storage.OfflineResolveResult{}, false
	}
	return ent.res, true
}

func (g *Driver) setOfflineResolveCache(key string, res storage.OfflineResolveResult) {
	g.offlineResolveMu.Lock()
	defer g.offlineResolveMu.Unlock()
	if g.offlineResolveCache == nil {
		g.offlineResolveCache = make(map[string]cachedOfflineResolve)
	}
	if len(g.offlineResolveCache) >= offlineResolveCacheMax {
		now := time.Now()
		for k, v := range g.offlineResolveCache {
			if now.Sub(v.fetchedAt) > offlineResolveCacheTTL {
				delete(g.offlineResolveCache, k)
			}
		}
		if len(g.offlineResolveCache) >= offlineResolveCacheMax {
			g.offlineResolveCache = make(map[string]cachedOfflineResolve)
		}
	}
	g.offlineResolveCache[key] = cachedOfflineResolve{res: res, fetchedAt: time.Now()}
}

func (g *Driver) ResolveOffline(ctx context.Context, rawURL string) (storage.OfflineResolveResult, error) {
	if g.authMode != modeFull {
		return storage.OfflineResolveResult{}, storage.ErrNotSupported
	}
	u := strings.TrimSpace(rawURL)
	if u == "" {
		return storage.OfflineResolveResult{}, errors.New("离线链接不能为空")
	}
	if cached, ok := g.getOfflineResolveCache(u); ok {
		return cached, nil
	}
	resolveCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	var resp struct {
		Data struct {
			ResType   int    `json:"resType"`
			URL       string `json:"url"`
			BTResInfo *struct {
				FileName string `json:"fileName"`
				Subfiles []struct {
					FileName  string `json:"fileName"`
					FileIndex *int   `json:"fileIndex"`
					FileSize  int64  `json:"fileSize"`
				} `json:"subfiles"`
			} `json:"btResInfo"`
		} `json:"data"`
	}
	if err := g.postAPI(resolveCtx, "/cloudcollection/v1/resolve_res", map[string]any{"url": u}, &resp); err != nil {
		if errors.Is(resolveCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
			return storage.OfflineResolveResult{}, errors.New("光鸭云盘离线链接解析超时（冷门磁力或上游无响应），已快速中止")
		}
		return storage.OfflineResolveResult{}, err
	}
	res := storage.OfflineResolveResult{
		ResolvedURL: strings.TrimSpace(resp.Data.URL),
		ResType:     strconv.Itoa(resp.Data.ResType),
	}
	if res.ResolvedURL == "" {
		res.ResolvedURL = u
	}
	if resp.Data.BTResInfo != nil {
		res.Title = strings.TrimSpace(resp.Data.BTResInfo.FileName)
		for i, sf := range resp.Data.BTResInfo.Subfiles {
			idx := i
			if sf.FileIndex != nil {
				idx = *sf.FileIndex
			}
			res.Files = append(res.Files, storage.OfflineFileItem{
				Index: idx,
				Name:  sf.FileName,
				Size:  sf.FileSize,
			})
			res.RecommendIndexes = append(res.RecommendIndexes, idx)
		}
	}
	g.setOfflineResolveCache(u, res)
	return res, nil
}

func (g *Driver) CreateOfflineTask(ctx context.Context, req storage.OfflineCreateRequest) (storage.OfflineTask, error) {
	if g.authMode != modeFull {
		return storage.OfflineTask{}, storage.ErrNotSupported
	}
	targetURL := strings.TrimSpace(req.URL)
	if targetURL == "" {
		return storage.OfflineTask{}, errors.New("离线任务 URL 不能为空")
	}
	parentID, err := g.EnsureDir(ctx, req.DstDirRel)
	if err != nil {
		return storage.OfflineTask{}, err
	}
	if storage.IsHexLen(targetURL, 40) {
		targetURL = "magnet:?xt=urn:btih:" + strings.ToLower(targetURL)
	}
	body := map[string]any{
		"url":      targetURL,
		"parentId": parentID,
	}
	newName := strings.TrimSpace(req.NewName)
	fileIndexes := req.FileIndexes
	if strings.HasPrefix(strings.ToLower(targetURL), "magnet:") && (len(fileIndexes) == 0 || newName == "") {
		rsv, rerr := g.ResolveOffline(ctx, targetURL)
		if rerr != nil {
			if ctx.Err() != nil {
				return storage.OfflineTask{}, ctx.Err()
			}
			// Fail fast on definitive auth/policy errors when caller did not specify fileIndexes;
			// allow transient timeout/parse misses to proceed with raw magnet creation.
			lowErr := strings.ToLower(rerr.Error())
			if len(fileIndexes) == 0 && (strings.Contains(lowErr, "401") || strings.Contains(lowErr, "unauthorized") || strings.Contains(lowErr, "登录失效") || strings.Contains(lowErr, "凭证失效") || strings.Contains(lowErr, "非法")) {
				return storage.OfflineTask{}, rerr
			}
		} else {
			if newName == "" && strings.TrimSpace(rsv.Title) != "" {
				newName = strings.TrimSpace(rsv.Title)
			}
			if len(fileIndexes) == 0 && len(rsv.RecommendIndexes) > 0 {
				fileIndexes = rsv.RecommendIndexes
			}
		}
	}
	if newName != "" {
		body["newName"] = newName
	}
	if len(fileIndexes) > 0 {
		body["fileIndexes"] = fileIndexes
	}
	var resp struct {
		Data struct {
			TaskID string `json:"taskId"`
			URL    string `json:"url"`
		} `json:"data"`
	}
	if err := g.postAPI(ctx, "/cloudcollection/v1/create_task", body, &resp); err != nil {
		return storage.OfflineTask{}, err
	}
	tid := strings.TrimSpace(resp.Data.TaskID)
	if tid == "" {
		return storage.OfflineTask{}, errors.New("光鸭创建离线任务返回空 taskId")
	}
	return storage.OfflineTask{
		TaskID:    tid,
		Name:      newName,
		URL:       targetURL,
		Status:    "pending",
		Progress:  0,
		ParentID:  parentID,
		UpdatedAt: time.Now().Format(time.RFC3339),
	}, nil
}

func mapOfflineStatus(s int) string {
	// Upstream enum: 0=pending, 1=running, 2=completed, 3=retrying, 4=running, 5=failed/partial.
	switch s {
	case 0:
		return "pending"
	case 1, 3, 4:
		return "running"
	case 2:
		return "completed"
	case 5:
		return "failed"
	default:
		return "running"
	}
}

func (g *Driver) queryOfflineTasks(ctx context.Context, taskIDs []string, page, pageSize int) ([]storage.OfflineTask, bool, error) {
	if pageSize <= 0 || pageSize > 100 {
		pageSize = 50
	}
	body := map[string]any{
		"page":     page,
		"pageSize": pageSize,
	}
	if len(taskIDs) > 0 {
		body["taskIds"] = taskIDs
	} else {
		body["status"] = []int{0, 1, 2, 3, 4, 5}
	}
	var resp struct {
		Data struct {
			Total  int    `json:"total"`
			Cursor string `json:"cursor"`
			List   []struct {
				TaskID     string  `json:"taskId"`
				FileName   string  `json:"fileName"`
				Status     int     `json:"status"`
				CreateTime int64   `json:"createTime"`
				Res        string  `json:"res"`
				Progress   float64 `json:"progress"`
				FileID     string  `json:"fileId"`
			} `json:"list"`
		} `json:"data"`
	}
	if err := g.postAPI(ctx, "/cloudcollection/v1/list_task", body, &resp); err != nil {
		return nil, false, err
	}
	out := make([]storage.OfflineTask, 0, len(resp.Data.List))
	for _, it := range resp.Data.List {
		ut := ""
		if it.CreateTime > 0 {
			ut = time.Unix(it.CreateTime, 0).Format(time.RFC3339)
		}
		prog := int(it.Progress)
		if prog < 0 {
			prog = 0
		} else if prog > 100 {
			prog = 100
		}
		out = append(out, storage.OfflineTask{
			TaskID:    it.TaskID,
			Name:      it.FileName,
			URL:       it.Res,
			Status:    mapOfflineStatus(it.Status),
			Progress:  prog,
			FileID:    it.FileID,
			UpdatedAt: ut,
		})
	}
	hasMore := false
	if len(resp.Data.List) > 0 {
		if resp.Data.Total > 0 {
			hasMore = (page+1)*pageSize < resp.Data.Total
		} else {
			hasMore = len(resp.Data.List) >= pageSize
		}
	}
	return out, hasMore, nil
}

func (g *Driver) ListOfflineTasks(ctx context.Context, page, pageSize int) ([]storage.OfflineTask, bool, error) {
	if g.authMode != modeFull {
		return nil, false, storage.ErrNotSupported
	}
	// External contract is 1-based; Guangya API list_task is 0-based.
	apiPage := 0
	if page > 1 {
		apiPage = page - 1
	}
	return g.queryOfflineTasks(ctx, nil, apiPage, pageSize)
}

func (g *Driver) GetOfflineTask(ctx context.Context, taskID string) (storage.OfflineTask, error) {
	if g.authMode != modeFull {
		return storage.OfflineTask{}, storage.ErrNotSupported
	}
	tid := strings.TrimSpace(taskID)
	if tid == "" {
		return storage.OfflineTask{}, errors.New("taskID 不能为空")
	}
	items, _, err := g.queryOfflineTasks(ctx, []string{tid}, 0, 10)
	if err != nil {
		return storage.OfflineTask{}, err
	}
	for _, it := range items {
		if it.TaskID == tid {
			return it, nil
		}
	}
	return storage.OfflineTask{}, fmt.Errorf("未找到光鸭离线任务：%s", tid)
}

func (g *Driver) DeleteOfflineTask(ctx context.Context, taskIDs []string, deleteFiles bool) error {
	if g.authMode != modeFull {
		return storage.ErrNotSupported
	}
	if len(taskIDs) == 0 {
		return nil
	}
	const batchSize = 50
	cacheDirty := false
	defer func() {
		if cacheDirty {
			g.invalidateCachePrefix("/")
		}
	}()
	for start := 0; start < len(taskIDs); start += batchSize {
		end := start + batchSize
		if end > len(taskIDs) {
			end = len(taskIDs)
		}
		batch := taskIDs[start:end]
		if deleteFiles {
			items, _, err := g.queryOfflineTasks(ctx, batch, 0, len(batch))
			if err != nil {
				return fmt.Errorf("查询待删离线任务文件失败：%w", err)
			}
			var fids []string
			for _, it := range items {
				if strings.TrimSpace(it.FileID) != "" {
					fids = append(fids, strings.TrimSpace(it.FileID))
				}
			}
			if len(fids) > 0 {
				var delResp struct {
					Data struct {
						TaskID string `json:"taskId"`
					} `json:"data"`
				}
				if derr := g.postAPI(ctx, "/nd.bizuserres.s/v1/file/delete_file", map[string]any{"fileIds": fids}, &delResp); derr != nil {
					return fmt.Errorf("删除离线关联文件失败：%w", derr)
				}
				cacheDirty = true
				if werr := g.waitTaskDone(ctx, delResp.Data.TaskID); werr != nil {
					return fmt.Errorf("等待删除离线关联文件完成失败：%w", werr)
				}
			}
		}
		if err := g.postAPI(ctx, "/cloudcollection/v2/delete_task", map[string]any{
			"taskIds": batch,
		}, nil); err != nil {
			return err
		}
	}
	return nil
}
