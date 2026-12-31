//go:build !no_guangya

package guangya

import (
	"context"
	"errors"
	"os"
	"path"
	"strings"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

func (g *Driver) cleanupRapidTask(taskID string) {
	if strings.TrimSpace(taskID) == "" {
		return
	}
	cctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	g.deleteUploadTask(cctx, taskID)
}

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
	if err := storage.ValidateSafeFilename(probe.Name); err != nil {
		return storage.RapidUploadResult{}, err
	}
	if probe.SizeByte <= 0 {
		return storage.RapidUploadResult{}, errors.New("秒传探测需要有效的文件名与体积")
	}
	md5Clean := strings.ToLower(strings.TrimSpace(probe.MD5))
	gcidClean := strings.ToUpper(strings.TrimSpace(probe.GCID))
	if md5Clean == "" && gcidClean == "" {
		return storage.RapidUploadResult{Matched: false}, nil
	}
	if md5Clean != "" && !storage.IsHexLen(md5Clean, 32) {
		return storage.RapidUploadResult{}, errors.New("秒传探测需要 32 位十六进制 MD5")
	}
	if gcidClean != "" && !storage.IsHexLen(gcidClean, 40) {
		return storage.RapidUploadResult{}, errors.New("秒传探测需要 40 位十六进制 GCID")
	}
	parentID, err := g.EnsureDir(ctx, probe.DstDirRel)
	if err != nil {
		return storage.RapidUploadResult{}, err
	}
	parentFull := storage.JoinRemote(g.root, probe.DstDirRel)
	cleanDstRel := path.Clean(strings.TrimSuffix("/"+strings.TrimPrefix(strings.ReplaceAll(probe.DstDirRel, "\\", "/"), "/"), "/") + "/" + probe.Name)
	uploadName := probe.Name
	oldFileID := ""
	if probe.Overwrite {
		unlockOW := g.acquireOverwriteLock(parentID + "\x00" + probe.Name)
		defer unlockOW()
		if existing, serr := g.Stat(ctx, cleanDstRel); serr == nil && existing.FileID != "" && !existing.IsDir {
			oldFileID = existing.FileID
			uploadName = ".cirro_tmp_" + randomHex(5)
		} else if serr != nil && !errors.Is(serr, os.ErrNotExist) {
			return storage.RapidUploadResult{}, serr
		}
	}
	resBody := map[string]any{"fileSize": probe.SizeByte}
	if md5Clean != "" {
		resBody["md5"] = md5Clean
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
		"name":     uploadName,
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
		if strings.TrimSpace(fid) == "" {
			g.cleanupRapidTask(taskID)
			return storage.RapidUploadResult{}, errors.New("光鸭秒传返回成功但未确认落盘 fileId")
		}
		if oldFileID != "" && fid != oldFileID {
			if _, _, rerr := g.replaceOldAndRename(ctx, fid, oldFileID, uploadName, probe.Name, cleanDstRel, parentFull); rerr != nil {
				return storage.RapidUploadResult{}, rerr
			}
		} else {
			g.invalidateCachePrefix(parentFull)
		}
		return storage.RapidUploadResult{Matched: true, FileID: fid}, nil
	}
	gcid := gcidClean
	if gcid == "" {
		gcid = strings.ToUpper(strings.TrimSpace(tokResp.Data.GCID))
	}
	if taskID == "" || gcid == "" {
		g.cleanupRapidTask(taskID)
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
		g.cleanupRapidTask(taskID)
		return storage.RapidUploadResult{}, err
	}
	if !flashResp.Data.CanFlashUpload {
		g.cleanupRapidTask(taskID)
		if md5Clean == "" {
			return storage.RapidUploadResult{Matched: false}, errors.New("光鸭云盘纯 GCID 未命中秒传（服务端目前需提供 32 位 MD5 才能触发秒传，请使用包含 MD5 的 .cas 清单或从本地计算双哈希）")
		}
		return storage.RapidUploadResult{Matched: false}, nil
	}
	fid, err := g.waitUploadFileID(ctx, taskID)
	if err != nil {
		fid, _ = g.lookupFileIDByTask(ctx, taskID)
	}
	if strings.TrimSpace(fid) == "" {
		g.cleanupRapidTask(taskID)
		return storage.RapidUploadResult{}, errors.New("光鸭秒传探测命中但未确认落盘 fileId")
	}
	if oldFileID != "" && fid != oldFileID {
		if _, _, rerr := g.replaceOldAndRename(ctx, fid, oldFileID, uploadName, probe.Name, cleanDstRel, parentFull); rerr != nil {
			return storage.RapidUploadResult{}, rerr
		}
	} else {
		g.invalidateCachePrefix(parentFull)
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
