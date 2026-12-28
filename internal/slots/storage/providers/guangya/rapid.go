//go:build !no_guangya

package guangya

import (
	"context"
	"errors"
	"strings"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

func isRapidAlreadyDoneMsg(msg string) bool {
	m := strings.TrimSpace(msg)
	return strings.EqualFold(m, "上传已完成") ||
		strings.EqualFold(m, "upload completed") ||
		strings.EqualFold(m, "already uploaded") ||
		strings.EqualFold(m, "秒传成功")
}

// CheckRapidUpload performs a zero-traffic instant-upload check ONLY.
// On miss it returns Matched=false without ever triggering OSS multipart upload.
func (g *Driver) CheckRapidUpload(ctx context.Context, probe storage.RapidUploadProbe) (storage.RapidUploadResult, error) {
	if g.authMode != modeFull {
		return storage.RapidUploadResult{}, storage.ErrNotSupported
	}
	if strings.TrimSpace(probe.Name) == "" || probe.SizeByte <= 0 {
		return storage.RapidUploadResult{}, errors.New("秒传探测需要有效的文件名与体积")
	}
	if probe.MD5 == "" && probe.GCID == "" {
		return storage.RapidUploadResult{Matched: false}, nil
	}
	parentID, err := g.EnsureDir(ctx, probe.DstDirRel)
	if err != nil {
		return storage.RapidUploadResult{}, err
	}
	resBody := map[string]any{"fileSize": probe.SizeByte}
	if probe.MD5 != "" {
		resBody["md5"] = strings.ToLower(strings.TrimSpace(probe.MD5))
	}
	var tokResp struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			TaskID string `json:"taskId"`
			GCID   string `json:"gcid"`
		} `json:"data"`
	}
	var code int
	if err := g.postAPIRaw(ctx, "/nd.bizuserres.s/v1/get_res_center_token", map[string]any{
		"capacity": 2,
		"name":     probe.Name,
		"res":      resBody,
		"parentId": parentID,
	}, &tokResp, &code, true); err != nil {
		return storage.RapidUploadResult{}, err
	}
	taskID := strings.TrimSpace(tokResp.Data.TaskID)
	// code == 156 or instant-upload message indicates server-side completion.
	if code == 156 || isRapidAlreadyDoneMsg(tokResp.Msg) {
		fid, err := g.waitUploadFileID(ctx, taskID)
		if err != nil {
			fid, _ = g.lookupFileIDByTask(ctx, taskID)
		}
		return storage.RapidUploadResult{Matched: true, FileID: fid}, nil
	}
	gcid := strings.ToUpper(strings.TrimSpace(probe.GCID))
	if gcid == "" {
		gcid = strings.ToUpper(strings.TrimSpace(tokResp.Data.GCID))
	}
	if taskID == "" || gcid == "" {
		g.deleteUploadTask(ctx, taskID)
		return storage.RapidUploadResult{Matched: false}, nil
	}
	var flashResp struct {
		Data struct {
			CanFlashUpload bool `json:"canFlashUpload"`
		} `json:"data"`
	}
	if err := g.postAPI(ctx, "/nd.bizuserres.s/v1/check_can_flash_upload", map[string]any{
		"taskId": taskID,
		"gcid":   gcid,
	}, &flashResp); err != nil {
		g.deleteUploadTask(ctx, taskID)
		return storage.RapidUploadResult{}, err
	}
	if !flashResp.Data.CanFlashUpload {
		g.deleteUploadTask(ctx, taskID)
		return storage.RapidUploadResult{Matched: false}, nil
	}
	fid, err := g.waitUploadFileID(ctx, taskID)
	if err != nil {
		fid, _ = g.lookupFileIDByTask(ctx, taskID)
	}
	return storage.RapidUploadResult{Matched: true, FileID: fid}, nil
}

func (g *Driver) lookupFileIDByTask(ctx context.Context, taskID string) (string, error) {
	if taskID == "" {
		return "", nil
	}
	var infoResp struct {
		Data struct {
			FileID string `json:"fileId"`
		} `json:"data"`
	}
	if err := g.postAPI(ctx, "/nd.bizuserres.s/v1/file/get_info_by_task_id", map[string]any{"taskId": taskID}, &infoResp); err != nil {
		return "", err
	}
	return infoResp.Data.FileID, nil
}
