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
	"sync"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

type webUploadResp struct {
	Data struct {
		Bucket      string    `json:"Bucket"`
		Key         string    `json:"Key"`
		FileID      flexInt64 `json:"FileId"`
		Reuse       bool      `json:"Reuse"`
		SliceSize   flexInt64 `json:"SliceSize"`
		EndPoint    string    `json:"EndPoint"`
		StorageNode string    `json:"StorageNode"`
		UploadID    string    `json:"UploadId"`
	} `json:"data"`
}

func is123RapidHit(data *webUploadResp) bool {
	return data.Data.Reuse || (data.Data.Key == "" && data.Data.FileID > 0)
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
	parentID, perr := parsePan123DirID(parentIDStr)
	if perr != nil {
		return storage.RapidUploadResult{}, perr
	}
	dup := 1
	if probe.Overwrite {
		dup = 2
	}
	var resp webUploadResp
	if err := p.webAPICall(ctx, http.MethodPost, p.webBase+"/b/api/file/upload_request", map[string]any{
		"driveId":      0,
		"duplicate":    dup,
		"etag":         etag,
		"fileName":     probe.Name,
		"parentFileId": parentID,
		"size":         probe.SizeByte,
		"type":         0,
	}, &resp); err != nil {
		return storage.RapidUploadResult{}, err
	}
	if !is123RapidHit(&resp) {
		return storage.RapidUploadResult{Matched: false}, nil
	}
	return storage.RapidUploadResult{
		Matched: true,
		FileID:  strconv.FormatInt(int64(resp.Data.FileID), 10),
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
	existing, serr := p.Stat(ctx, cleanRel)
	if serr != nil && !errors.Is(serr, os.ErrNotExist) {
		return storage.Entry{}, serr
	}
	if serr == nil && existing.IsDir {
		return storage.Entry{}, fmt.Errorf("目标路径已是目录，无法覆盖写入文件：%s", cleanRel)
	}
	if !overwrite && serr == nil && existing.FileID != "" && !existing.IsDir {
		return existing, nil
	}
	parentIDStr, err := p.EnsureDir(ctx, parentDir)
	if err != nil {
		return storage.Entry{}, err
	}
	parentID, perr := parsePan123DirID(parentIDStr)
	if perr != nil {
		return storage.Entry{}, perr
	}

	var file *os.File
	var written int64
	h := md5.New()
	if f, ok := r.(*os.File); ok {
		if pos, serr := f.Seek(0, io.SeekCurrent); serr == nil && pos == 0 {
			n, cerr := io.Copy(h, storage.NewContextReader(ctx, f))
			if cerr != nil {
				return storage.Entry{}, cerr
			}
			written = n
			file = f
		}
	}
	if file == nil {
		if !p.allowUpload {
			n, cerr := io.Copy(h, storage.NewContextReader(ctx, r))
			if cerr != nil {
				return storage.Entry{}, cerr
			}
			written = n
		} else {
			tmp, err := os.CreateTemp("", "cirro-p123-up-*")
			if err != nil {
				return storage.Entry{}, err
			}
			tmpPath := tmp.Name()
			defer func() {
				_ = tmp.Close()
				_ = os.Remove(tmpPath)
			}()
			n, err := io.Copy(io.MultiWriter(tmp, h), storage.NewContextReader(ctx, r))
			if err != nil {
				return storage.Entry{}, err
			}
			written = n
			file = tmp
		}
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
	if is123RapidHit(&upResp) {
		fid := strconv.FormatInt(int64(upResp.Data.FileID), 10)
		p.deleteFileMeta(fid)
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
	if upResp.Data.Key == "" {
		return storage.Entry{}, errors.New("123 云盘上传请求未返回有效 Key 或秒传结果")
	}
	if !p.allowUpload {
		return storage.Entry{}, errors.New("秒传未命中，当前存储已禁止实际上传（可在存储设置开启允许上传）")
	}

	chunkSize := int64(upResp.Data.SliceSize)
	if chunkSize <= 0 {
		chunkSize = 16 * 1024 * 1024
	}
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

	uploadPart := func(pctx context.Context, partNum int, initialURL string) error {
		uploadURL := strings.TrimSpace(initialURL)
		offset := int64(partNum-1) * chunkSize
		curSize := chunkSize
		if offset+curSize > written {
			curSize = written - offset
		}
		refreshedURL := false
		for attempt := 0; attempt < 3; {
			if uploadURL == "" {
				return fmt.Errorf("123 云盘上传分片 %d 缺少预签名地址", partNum)
			}
			sr := io.NewSectionReader(file, offset, curSize)
			req, err := http.NewRequestWithContext(pctx, http.MethodPut, uploadURL, sr)
			if err != nil {
				return storage.SanitizeNetErr(err)
			}
			req.ContentLength = curSize
			resp, err := p.streamClient.Do(req)
			if err != nil {
				if attempt < 2 && pctx.Err() == nil {
					if werr := waitCtx(pctx, time.Duration(500*(1<<attempt))*time.Millisecond); werr != nil {
						return werr
					}
					attempt++
					continue
				}
				return storage.SanitizeNetErr(err)
			}
			storage.DrainAndClose(resp.Body)
			if resp.StatusCode < 300 {
				return nil
			}
			if resp.StatusCode == http.StatusForbidden && !refreshedURL {
				refreshedURL = true
				urls, uerr := p.webGetPreSignedURLs(pctx, presignEndpoint, &upResp, partNum, partNum+1)
				if uerr == nil && strings.TrimSpace(urls[strconv.Itoa(partNum)]) != "" {
					uploadURL = strings.TrimSpace(urls[strconv.Itoa(partNum)])
					// Do not burn a normal retry attempt on a presigned-URL refresh.
					continue
				}
			}
			if attempt < 2 && (resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500) {
				if werr := waitCtx(pctx, time.Duration(500*(1<<attempt))*time.Millisecond); werr != nil {
					return werr
				}
				attempt++
				continue
			}
			return fmt.Errorf("123 云盘分片 %d 上传失败（HTTP %d）", partNum, resp.StatusCode)
		}
		return fmt.Errorf("123 云盘分片 %d 上传重试耗尽", partNum)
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
		partCtx, cancel := context.WithCancel(ctx)
		workers := 3
		if end-start < workers {
			workers = end - start
		}
		jobs := make(chan int, end-start)
		for cur := start; cur < end; cur++ {
			jobs <- cur
		}
		close(jobs)
		var firstErr error
		var errMu sync.Mutex
		var wg sync.WaitGroup
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for cur := range jobs {
					if partCtx.Err() != nil {
						return
					}
					if uerr := uploadPart(partCtx, cur, urls[strconv.Itoa(cur)]); uerr != nil {
						errMu.Lock()
						if firstErr == nil {
							firstErr = uerr
							cancel()
						}
						errMu.Unlock()
						return
					}
				}
			}()
		}
		wg.Wait()
		cancel()
		if firstErr != nil {
			return storage.Entry{}, firstErr
		}
	}

	var compResp struct {
		Data struct {
			Completed *bool `json:"completed"`
			FileInfo  struct {
				FileID flexInt64 `json:"FileId"`
			} `json:"file_info"`
		} `json:"data"`
	}
	if err := p.webAPICall(ctx, http.MethodPost, p.webBase+"/b/api/file/upload_complete/v2", map[string]any{
		"StorageNode": upResp.Data.StorageNode,
		"bucket":      upResp.Data.Bucket,
		"fileId":      int64(upResp.Data.FileID),
		"fileSize":    written,
		"isMultipart": chunkCount > 1,
		"key":         upResp.Data.Key,
		"uploadId":    upResp.Data.UploadID,
	}, &compResp); err != nil {
		return storage.Entry{}, err
	}
	if compResp.Data.Completed != nil && !*compResp.Data.Completed {
		return storage.Entry{}, errors.New("123 云盘分片合并未完成（completed=false），请稍后重试")
	}
	finalFID := int64(upResp.Data.FileID)
	if int64(compResp.Data.FileInfo.FileID) > 0 {
		finalFID = int64(compResp.Data.FileInfo.FileID)
	}
	fid := strconv.FormatInt(finalFID, 10)
	p.deleteFileMeta(fid)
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
