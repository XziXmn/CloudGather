//go:build !no_pan123

package pan123

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

type webUploadResp struct {
	Data struct {
		Bucket      string `json:"Bucket"`
		Key         string `json:"Key"`
		FileID      int64  `json:"FileId"`
		Reuse       bool   `json:"Reuse"`
		EndPoint    string `json:"EndPoint"`
		StorageNode string `json:"StorageNode"`
		UploadID    string `json:"UploadId"`
	} `json:"data"`
}

func (p *Driver) webCheckRapidUpload(ctx context.Context, probe storage.RapidUploadProbe) (storage.RapidUploadResult, error) {
	etag := strings.ToLower(strings.TrimSpace(probe.MD5))
	if etag == "" {
		return storage.RapidUploadResult{Matched: false}, nil
	}
	parentIDStr, err := p.EnsureDir(ctx, probe.DstDirRel)
	if err != nil {
		return storage.RapidUploadResult{}, err
	}
	parentID, _ := strconv.ParseInt(parentIDStr, 10, 64)
	var resp webUploadResp
	if err := p.webAPICall(ctx, http.MethodPost, p.webBase+"/b/api/file/upload_request", map[string]any{
		"driveId":      0,
		"duplicate":    2,
		"etag":         etag,
		"fileName":     probe.Name,
		"parentFileId": parentID,
		"size":         probe.SizeByte,
		"type":         0,
	}, &resp); err != nil {
		return storage.RapidUploadResult{}, err
	}
	if !resp.Data.Reuse && resp.Data.Key != "" {
		return storage.RapidUploadResult{Matched: false}, nil
	}
	return storage.RapidUploadResult{
		Matched: true,
		FileID:  strconv.FormatInt(resp.Data.FileID, 10),
	}, nil
}

func (p *Driver) webGetPreSignedURLs(ctx context.Context, endpoint string, upReq *webUploadResp, start, end int) (map[string]string, error) {
	var resp struct {
		Data struct {
			PreSignedURLs map[string]string `json:"presignedUrls"`
		} `json:"data"`
	}
	if err := p.webAPICall(ctx, http.MethodPost, p.webBase+endpoint, map[string]any{
		"StorageNode":     upReq.Data.StorageNode,
		"bucket":          upReq.Data.Bucket,
		"key":             upReq.Data.Key,
		"partNumberStart": start,
		"partNumberEnd":   end,
		"uploadId":        upReq.Data.UploadID,
	}, &resp); err != nil {
		return nil, err
	}
	return resp.Data.PreSignedURLs, nil
}

// webWriteStream implements OpenList drivers/123 Put() + newUpload() in pure stdlib net/http.
// Always tries zero-traffic instant upload (Reuse) before uploading S3 presigned chunks.
func (p *Driver) webWriteStream(ctx context.Context, relPath string, size int64, r io.Reader, overwrite bool) (storage.Entry, error) {
	cleanRel, err := storage.ValidateRemotePath(relPath, false)
	if err != nil {
		return storage.Entry{}, err
	}
	fileName := path.Base(cleanRel)
	parentDir := path.Dir(cleanRel)
	parentIDStr, err := p.EnsureDir(ctx, parentDir)
	if err != nil {
		return storage.Entry{}, err
	}
	parentID, _ := strconv.ParseInt(parentIDStr, 10, 64)

	tmp, err := os.CreateTemp("", "cirro-p123-up-*")
	if err != nil {
		return storage.Entry{}, err
	}
	tmpPath := tmp.Name()
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}()

	h := md5.New()
	written, err := io.Copy(io.MultiWriter(tmp, h), r)
	if err != nil {
		return storage.Entry{}, err
	}
	if size <= 0 {
		size = written
	}
	etag := hex.EncodeToString(h.Sum(nil))
	dup := 1
	if overwrite {
		dup = 2
	}
	var upResp webUploadResp
	if err := p.webAPICall(ctx, http.MethodPost, p.webBase+"/b/api/file/upload_request", map[string]any{
		"driveId":      0,
		"duplicate":    dup,
		"etag":         etag,
		"fileName":     fileName,
		"parentFileId": parentID,
		"size":         written,
		"type":         0,
	}, &upResp); err != nil {
		return storage.Entry{}, err
	}
	if upResp.Data.Reuse || upResp.Data.Key == "" {
		fid := strconv.FormatInt(upResp.Data.FileID, 10)
		return storage.Entry{
			ID:       "p123_" + fid,
			FileID:   fid,
			Name:     fileName,
			Path:     cleanRel,
			IsDir:    false,
			SizeByte: written,
			Size:     storage.FormatBytes(written),
			Hash:     etag,
			Kind:     storage.DetectKind(fileName, false),
			Mtime:    time.Now().Format(time.RFC3339),
		}, nil
	}
	if !p.allowUpload {
		return storage.Entry{}, errors.New("秒传未命中，当前存储已禁止实际上传（可在存储设置开启允许上传）")
	}

	const chunkSize int64 = 16 * 1024 * 1024
	chunkCount := 1
	if written > chunkSize {
		chunkCount = int((written + chunkSize - 1) / chunkSize)
	}
	batchSize := 1
	presignEndpoint := "/b/api/file/s3_upload_object/auth"
	if chunkCount > 1 {
		batchSize = 10
		presignEndpoint = "/b/api/file/s3_repare_upload_parts_batch"
	}

	for start := 1; start <= chunkCount; start += batchSize {
		end := start + batchSize
		if end > chunkCount+1 {
			end = chunkCount + 1
		}
		urls, err := p.webGetPreSignedURLs(ctx, presignEndpoint, &upResp, start, end)
		if err != nil {
			return storage.Entry{}, err
		}
		for cur := start; cur < end; cur++ {
			uploadURL := strings.TrimSpace(urls[strconv.Itoa(cur)])
			if uploadURL == "" {
				return storage.Entry{}, fmt.Errorf("123 云盘上传分片 %d 缺少预签名地址", cur)
			}
			offset := int64(cur-1) * chunkSize
			curSize := chunkSize
			if offset+curSize > written {
				curSize = written - offset
			}
			sr := io.NewSectionReader(tmp, offset, curSize)
			req, err := http.NewRequestWithContext(ctx, http.MethodPut, uploadURL, sr)
			if err != nil {
				return storage.Entry{}, storage.SanitizeNetErr(err)
			}
			req.ContentLength = curSize
			resp, err := p.streamClient.Do(req)
			if err != nil {
				return storage.Entry{}, storage.SanitizeNetErr(err)
			}
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
			_ = resp.Body.Close()
			if resp.StatusCode >= 300 {
				return storage.Entry{}, fmt.Errorf("123 云盘分片 %d 上传失败（HTTP %d）", cur, resp.StatusCode)
			}
		}
	}

	if err := p.webAPICall(ctx, http.MethodPost, p.webBase+"/b/api/file/upload_complete/v2", map[string]any{
		"StorageNode": upResp.Data.StorageNode,
		"bucket":      upResp.Data.Bucket,
		"fileId":      upResp.Data.FileID,
		"fileSize":    written,
		"isMultipart": chunkCount > 1,
		"key":         upResp.Data.Key,
		"uploadId":    upResp.Data.UploadID,
	}, nil); err != nil {
		return storage.Entry{}, err
	}
	fid := strconv.FormatInt(upResp.Data.FileID, 10)
	return storage.Entry{
		ID:       "p123_" + fid,
		FileID:   fid,
		Name:     fileName,
		Path:     cleanRel,
		IsDir:    false,
		SizeByte: written,
		Size:     storage.FormatBytes(written),
		Hash:     etag,
		Kind:     storage.DetectKind(fileName, false),
		Mtime:    time.Now().Format(time.RFC3339),
	}, nil
}
