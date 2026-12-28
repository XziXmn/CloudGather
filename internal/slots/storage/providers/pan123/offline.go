//go:build !no_pan123

package pan123

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

func (p *Driver) ResolveOffline(ctx context.Context, rawURL string) (storage.OfflineResolveResult, error) {
	u := strings.TrimSpace(rawURL)
	if u == "" {
		return storage.OfflineResolveResult{}, errors.New("离线下载链接不能为空")
	}
	if p.authMode == "web" {
		return p.webResolveOffline(ctx, u)
	}
	low := strings.ToLower(u)
	if strings.HasPrefix(low, "magnet:") {
		return storage.OfflineResolveResult{}, errors.New("123 开放平台接口不支持磁力链接，请使用账号密码或扫码登录的 Web 模式")
	}
	if !strings.HasPrefix(low, "http://") && !strings.HasPrefix(low, "https://") {
		return storage.OfflineResolveResult{}, fmt.Errorf("123 云盘不支持的离线协议：%s", u)
	}
	return storage.OfflineResolveResult{
		ResolvedURL: u,
		ResType:     "url",
	}, nil
}

func (p *Driver) CreateOfflineTask(ctx context.Context, req storage.OfflineCreateRequest) (storage.OfflineTask, error) {
	u := strings.TrimSpace(req.URL)
	if u == "" {
		return storage.OfflineTask{}, errors.New("离线任务 URL 不能为空")
	}
	if p.authMode == "web" {
		return p.webCreateOfflineTask(ctx, req)
	}
	body := map[string]any{"url": u}
	if nm := strings.TrimSpace(req.NewName); nm != "" {
		body["fileName"] = nm
	}
	// Per go-123pan / OpenAPI docs, root dirID=0 is not accepted; omit to use default offline dir.
	if strings.TrimSpace(req.DstDirRel) != "" && strings.Trim(req.DstDirRel, "/") != "" {
		dirIDStr, err := p.EnsureDir(ctx, req.DstDirRel)
		if err != nil {
			return storage.OfflineTask{}, err
		}
		if dirID, err := strconv.ParseInt(dirIDStr, 10, 64); err == nil && dirID > 0 {
			body["dirID"] = dirID
		}
	}
	var resp struct {
		Data struct {
			TaskID int64 `json:"taskID"`
		} `json:"data"`
	}
	if err := p.call(ctx, http.MethodPost, "/api/v1/offline/download", body, &resp); err != nil {
		return storage.OfflineTask{}, err
	}
	if resp.Data.TaskID <= 0 {
		return storage.OfflineTask{}, errors.New("123 云盘创建离线任务返回无效 taskID")
	}
	return storage.OfflineTask{
		TaskID:    strconv.FormatInt(resp.Data.TaskID, 10),
		Name:      req.NewName,
		URL:       u,
		Status:    "pending",
		Progress:  0,
		UpdatedAt: time.Now().Format(time.RFC3339),
	}, nil
}

func (p *Driver) ListOfflineTasks(ctx context.Context, page, pageSize int) ([]storage.OfflineTask, bool, error) {
	if p.authMode == "web" {
		return p.webListOfflineTasks(ctx, page, pageSize)
	}
	return nil, false, storage.ErrNotSupported
}

func (p *Driver) GetOfflineTask(ctx context.Context, taskID string) (storage.OfflineTask, error) {
	tid := strings.TrimSpace(taskID)
	if tid == "" {
		return storage.OfflineTask{}, errors.New("taskID 不能为空")
	}
	if p.authMode == "web" {
		for page := 1; page <= 10; page++ {
			items, hasMore, err := p.webListOfflineTasks(ctx, page, 100)
			if err != nil {
				return storage.OfflineTask{}, err
			}
			for _, it := range items {
				if it.TaskID == tid {
					return it, nil
				}
			}
			if !hasMore {
				break
			}
		}
		return storage.OfflineTask{}, errors.New("未找到对应的 123 离线任务")
	}
	var resp struct {
		Data struct {
			Process float64 `json:"process"`
			Status  int     `json:"status"` // 0=running, 1=failed, 2=success, 3=retrying (non-terminal)
		} `json:"data"`
	}
	if err := p.call(ctx, http.MethodGet, "/api/v1/offline/download/process?taskID="+url.QueryEscape(tid), nil, &resp); err != nil {
		return storage.OfflineTask{}, err
	}
	status := "running"
	switch resp.Data.Status {
	case 0, 3:
		status = "running"
	case 1:
		status = "failed"
	case 2:
		status = "completed"
	}
	prog := int(resp.Data.Process)
	if prog < 0 {
		prog = 0
	}
	if prog > 100 {
		prog = 100
	}
	return storage.OfflineTask{
		TaskID:    tid,
		Status:    status,
		Progress:  prog,
		UpdatedAt: time.Now().Format(time.RFC3339),
	}, nil
}

func (p *Driver) DeleteOfflineTask(ctx context.Context, taskIDs []string, _ bool) error {
	if p.authMode == "web" {
		return p.webDeleteOfflineTasks(ctx, taskIDs)
	}
	return storage.ErrNotSupported
}
