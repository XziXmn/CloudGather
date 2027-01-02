//go:build !no_guangya

package guangya

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

type uploadTokenInfo struct {
	TaskID          string `json:"taskId"`
	ObjectPath      string `json:"objectPath"`
	BucketName      string `json:"bucketName"`
	EndPoint        string `json:"endPoint"`
	FullEndPoint    string `json:"fullEndPoint"`
	AccessKeyID     string `json:"accessKeyID"`
	SecretAccessKey string `json:"secretAccessKey"`
	SessionToken    string `json:"sessionToken"`
	Creds           struct {
		AccessKeyID     string `json:"accessKeyID"`
		SecretAccessKey string `json:"secretAccessKey"`
		SessionToken    string `json:"sessionToken"`
	} `json:"creds"`
}

func (u *uploadTokenInfo) normalize() {
	if u.AccessKeyID == "" {
		u.AccessKeyID = u.Creds.AccessKeyID
	}
	if u.SecretAccessKey == "" {
		u.SecretAccessKey = u.Creds.SecretAccessKey
	}
	if u.SessionToken == "" {
		u.SessionToken = u.Creds.SessionToken
	}
	if strings.TrimSpace(u.FullEndPoint) == "" && strings.TrimSpace(u.EndPoint) != "" {
		ep := strings.TrimSpace(u.EndPoint)
		if !strings.HasPrefix(ep, "http://") && !strings.HasPrefix(ep, "https://") {
			if u.BucketName != "" && !strings.HasPrefix(ep, u.BucketName+".") {
				ep = "https://" + u.BucketName + "." + ep
			} else {
				ep = "https://" + ep
			}
		}
		u.FullEndPoint = ep
	}
}

// signOSSHeaders reproduces guangyaclient/client.py oss_sign_headers in pure stdlib.
func signOSSHeaders(method, bucket, objectKey, ak, sk, secTok, contentType, contentMD5 string, subRes map[string]string) http.Header {
	date := time.Now().UTC().Format(http.TimeFormat)
	secTok = strings.TrimSpace(secTok)
	resource := "/" + bucket + "/" + objectKey
	if len(subRes) > 0 {
		keys := make([]string, 0, len(subRes))
		for k := range subRes {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			if subRes[k] == "" {
				parts = append(parts, k)
			} else {
				parts = append(parts, k+"="+subRes[k])
			}
		}
		resource += "?" + strings.Join(parts, "&")
	}
	canonicalLines := []string{
		strings.ToUpper(method),
		contentMD5,
		contentType,
		date,
		"x-oss-date:" + date,
	}
	if secTok != "" {
		canonicalLines = append(canonicalLines, "x-oss-security-token:"+secTok)
	}
	canonicalLines = append(canonicalLines, resource)
	canonical := strings.Join(canonicalLines, "\n")
	mac := hmac.New(sha1.New, []byte(sk))
	_, _ = mac.Write([]byte(canonical))
	sig := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	h := make(http.Header)
	h.Set("Authorization", "OSS "+ak+":"+sig)
	h.Set("X-Oss-Date", date)
	if secTok != "" {
		h.Set("X-Oss-Security-Token", secTok)
	}
	if contentType != "" {
		h.Set("Content-Type", contentType)
	}
	if contentMD5 != "" {
		h.Set("Content-MD5", contentMD5)
	}
	return h
}

func (g *Driver) ossDo(ctx context.Context, method, baseURL string, tok uploadTokenInfo, body []byte, contentType, contentMD5 string, subRes map[string]string) (*http.Response, error) {
	objectKey := strings.TrimLeft(tok.ObjectPath, "/")
	u := baseURL
	if len(subRes) > 0 {
		keys := make([]string, 0, len(subRes))
		for k := range subRes {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			if subRes[k] == "" {
				parts = append(parts, url.QueryEscape(k))
			} else {
				parts = append(parts, url.QueryEscape(k)+"="+url.QueryEscape(subRes[k]))
			}
		}
		u += "?" + strings.Join(parts, "&")
	}
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, r)
	if err != nil {
		return nil, storage.SanitizeNetErr(err)
	}
	req.Header = signOSSHeaders(method, tok.BucketName, objectKey, tok.AccessKeyID, tok.SecretAccessKey, tok.SessionToken, contentType, contentMD5, subRes)
	if body != nil {
		req.ContentLength = int64(len(body))
	}
	resp, err := g.streamClient.Do(req)
	if err != nil {
		return nil, storage.SanitizeNetErr(err)
	}
	return resp, nil
}

func calcGuangyaPartSize(fileSize int64) int64 {
	const (
		minPart  int64 = 5 * 1024 * 1024
		align    int64 = 1024 * 1024
		maxParts int64 = 10000
	)
	if fileSize <= minPart*maxParts {
		return minPart
	}
	part := (fileSize + maxParts - 1) / maxParts
	if rem := part % align; rem != 0 {
		part += align - rem
	}
	if part < minPart {
		part = minPart
	}
	return part
}

func (g *Driver) deleteUploadTask(ctx context.Context, taskID string) {
	tid := strings.TrimSpace(taskID)
	if tid == "" {
		return
	}
	_ = g.postAPI(ctx, "/nd.bizuserres.s/v1/file/delete_upload_task", map[string]any{"taskId": tid}, nil)
}

func escapeOSSObjectPath(objectKey string) string {
	segs := strings.Split(objectKey, "/")
	for i, seg := range segs {
		segs[i] = url.PathEscape(seg)
	}
	return strings.Join(segs, "/")
}

func (g *Driver) multipartUploadOSS(ctx context.Context, tok uploadTokenInfo, file *os.File, fileSize int64) error {
	tok.normalize()
	if tok.FullEndPoint == "" || tok.BucketName == "" || tok.ObjectPath == "" || tok.AccessKeyID == "" || tok.SecretAccessKey == "" {
		return errors.New("光鸭上传 OSS 凭据不完整")
	}
	objectKey := strings.TrimLeft(tok.ObjectPath, "/")
	baseURL := strings.TrimRight(tok.FullEndPoint, "/") + "/" + escapeOSSObjectPath(objectKey)

	// 0-byte files must use a single PUT object (OSS rejects empty CompleteMultipartUpload).
	if fileSize == 0 {
		emptySum := md5.Sum(nil)
		emptyMD5 := base64.StdEncoding.EncodeToString(emptySum[:])
		resp, err := g.ossDo(ctx, http.MethodPut, baseURL, tok, []byte{}, "application/octet-stream", emptyMD5, nil)
		if err != nil {
			return err
		}
		storage.DrainAndClose(resp.Body)
		if resp.StatusCode >= 300 {
			return fmt.Errorf("光鸭 OSS 空文件上传失败（HTTP %d）", resp.StatusCode)
		}
		return nil
	}

	initResp, err := g.ossDo(ctx, http.MethodPost, baseURL, tok, nil, "application/octet-stream", "", map[string]string{
		"uploads":    "",
		"sequential": "",
	})
	if err != nil {
		return err
	}
	initBody, _ := io.ReadAll(io.LimitReader(initResp.Body, 1<<20))
	storage.DrainAndClose(initResp.Body)
	if initResp.StatusCode >= 300 {
		return fmt.Errorf("光鸭初始化 OSS 分片上传失败（HTTP %d）", initResp.StatusCode)
	}
	var initXML struct {
		UploadID string `xml:"UploadId"`
	}
	if err := xml.Unmarshal(initBody, &initXML); err != nil || strings.TrimSpace(initXML.UploadID) == "" {
		return errors.New("光鸭初始化 OSS 分片上传未返回 UploadId")
	}

	completed := false
	defer func() {
		if !completed {
			abortCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if ar, aerr := g.ossDo(abortCtx, http.MethodDelete, baseURL, tok, nil, "", "", map[string]string{"uploadId": initXML.UploadID}); aerr == nil && ar != nil {
				_, _ = io.Copy(io.Discard, io.LimitReader(ar.Body, 4096))
				_ = ar.Body.Close()
			}
		}
	}()

	chunkSize := calcGuangyaPartSize(fileSize)
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	type partItem struct {
		num  int
		etag string
	}
	var parts []partItem
	buf := make([]byte, chunkSize)
	partNum := 1
	var totalUploaded int64
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, rerr := io.ReadFull(file, buf)
		if n > 0 {
			chunk := buf[:n]
			sum := md5.Sum(chunk)
			cMD5 := base64.StdEncoding.EncodeToString(sum[:])
			localMD5Hex := hex.EncodeToString(sum[:])
			var etag string
			var lastErr error
			for attempt := 0; attempt < 3; attempt++ {
				resp, err := g.ossDo(ctx, http.MethodPut, baseURL, tok, chunk, "application/octet-stream", cMD5, map[string]string{
					"partNumber": strconv.Itoa(partNum),
					"uploadId":   initXML.UploadID,
				})
				if err != nil {
					lastErr = err
				} else {
					storage.DrainAndClose(resp.Body)
					if resp.StatusCode >= 300 {
						lastErr = fmt.Errorf("光鸭 OSS 分片 %d 上传失败（HTTP %d）", partNum, resp.StatusCode)
						if resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusForbidden {
							return lastErr
						}
					} else {
						gotETag := strings.ToLower(strings.Trim(resp.Header.Get("ETag"), `"`))
						if gotETag == "" {
							gotETag = localMD5Hex
						}
						if len(gotETag) == 32 && gotETag != localMD5Hex {
							lastErr = fmt.Errorf("光鸭 OSS 分片 %d ETag 校验不一致", partNum)
						} else {
							etag = gotETag
							lastErr = nil
							break
						}
					}
				}
				if attempt < 2 && ctx.Err() == nil {
					t := time.NewTimer(time.Duration(400*(1<<attempt)) * time.Millisecond)
					select {
					case <-ctx.Done():
						t.Stop()
						return ctx.Err()
					case <-t.C:
					}
				}
			}
			if lastErr != nil {
				return lastErr
			}
			parts = append(parts, partItem{num: partNum, etag: etag})
			totalUploaded += int64(n)
			partNum++
		}
		if rerr == io.EOF || rerr == io.ErrUnexpectedEOF {
			break
		}
		if rerr != nil {
			return rerr
		}
	}
	if fileSize >= 0 && totalUploaded != fileSize {
		return fmt.Errorf("%w: 光鸭分片上传预期 %d 字节，实际发送 %d 字节", storage.ErrShortWrite, fileSize, totalUploaded)
	}

	var xmlBuf strings.Builder
	xmlBuf.WriteString(`<?xml version="1.0" encoding="UTF-8"?><CompleteMultipartUpload>`)
	for _, pt := range parts {
		fmt.Fprintf(&xmlBuf, `<Part><PartNumber>%d</PartNumber><ETag>"%s"</ETag></Part>`, pt.num, pt.etag)
	}
	xmlBuf.WriteString(`</CompleteMultipartUpload>`)
	compBytes := []byte(xmlBuf.String())
	compSum := md5.Sum(compBytes)
	compMD5 := base64.StdEncoding.EncodeToString(compSum[:])
	compResp, err := g.ossDo(ctx, http.MethodPost, baseURL, tok, compBytes, "application/xml", compMD5, map[string]string{
		"uploadId": initXML.UploadID,
	})
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(compResp.Body, 1<<20))
	_ = compResp.Body.Close()
	if compResp.StatusCode >= 300 {
		return fmt.Errorf("光鸭完成 OSS 分片上传失败（HTTP %d）", compResp.StatusCode)
	}
	completed = true
	return nil
}

func isUploadPollingCode(code int) bool {
	switch code {
	case 145, 146, 147, 155, 163:
		return true
	default:
		return false
	}
}

func (g *Driver) waitUploadFileID(ctx context.Context, taskID string) (string, error) {
	if taskID == "" {
		return "", nil
	}
	for i := 0; i < 60; i++ {
		var infoResp struct {
			Code int    `json:"code"`
			Msg  string `json:"msg"`
			Data struct {
				FileID string `json:"fileId"`
			} `json:"data"`
		}
		var code int
		err := g.postAPIRaw(ctx, "/nd.bizuserres.s/v1/file/get_info_by_task_id", map[string]any{"taskId": taskID}, &infoResp, &code, false)
		if err != nil {
			// Allow Guangya async processing codes (145/146/147/155/163) to continue polling.
			if isUploadPollingCode(code) {
				// continue polling
			} else {
				return "", err
			}
		} else if infoResp.Data.FileID != "" {
			return infoResp.Data.FileID, nil
		}
		if i == 59 {
			break
		}
		t := time.NewTimer(500 * time.Millisecond)
		select {
		case <-ctx.Done():
			t.Stop()
			return "", ctx.Err()
		case <-t.C:
		}
	}
	return "", fmt.Errorf("等待光鸭上传任务完成超时（taskId=%s）", taskID)
}

type countingReader struct {
	r io.Reader
	n *int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	nr, err := c.r.Read(p)
	if nr > 0 {
		*c.n += int64(nr)
	}
	return nr, err
}

// replaceOldAndRename deletes oldFileID, waits for completion, and renames the newly uploaded
// temp file back to fileName (falling back to sanitized name on sensitive filename rejection).
func (g *Driver) replaceOldAndRename(ctx context.Context, fid, oldFileID, uploadName, fileName, cleanRel, parentFull string) (string, string, error) {
	outName := fileName
	outPath := cleanRel
	cleanupTempFile := func() {
		cctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = g.postAPI(cctx, "/nd.bizuserres.s/v1/file/delete_file", map[string]any{
			"fileIds": []string{fid},
		}, nil)
	}
	var delOut struct {
		Data struct {
			TaskID string `json:"taskId"`
		} `json:"data"`
	}
	var delCode int
	if err := g.postAPIRaw(ctx, "/nd.bizuserres.s/v1/file/delete_file", map[string]any{
		"fileIds": []string{oldFileID},
	}, &delOut, &delCode, false); err != nil {
		if ctx.Err() == nil && delCode != 0 {
			cleanupTempFile()
		}
		return "", "", fmt.Errorf("新文件已上传为临时名 %s，但删除旧文件失败（不确定状态时已保留临时文件防数据丢失）：%w", uploadName, err)
	}
	if err := g.waitTaskDone(ctx, delOut.Data.TaskID); err != nil {
		if errors.Is(err, errGuangyaTaskFailed) {
			cleanupTempFile()
		}
		return "", "", fmt.Errorf("新文件已上传为临时名 %s，但等待旧文件删除完成失败（不确定状态时已保留临时文件防数据丢失）：%w", uploadName, err)
	}
	// Once the old file has been removed, always invalidate parent cache regardless of rename outcome.
	defer g.invalidateCachePrefix(parentFull)
	var renErr error
	renBackoffs := []time.Duration{300 * time.Millisecond, 800 * time.Millisecond}
	for attempt := 0; attempt <= len(renBackoffs); attempt++ {
		renErr = g.postAPI(ctx, "/nd.bizuserres.s/v1/file/rename", map[string]any{
			"fileId":  fid,
			"newName": fileName,
		}, nil)
		if renErr == nil || errors.Is(renErr, storage.ErrSensitiveFilename) {
			break
		}
		if attempt < len(renBackoffs) {
			if werr := storage.WaitContext(ctx, renBackoffs[attempt]); werr != nil {
				return "", "", fmt.Errorf("旧文件已移除，但新文件 %s 改回原名失败：%w", uploadName, werr)
			}
		}
	}
	if renErr != nil {
		if errors.Is(renErr, storage.ErrSensitiveFilename) {
			safeName := SanitizeSensitiveName(fileName)
			if safeName != "" && safeName != fileName {
				if serr := g.postAPI(ctx, "/nd.bizuserres.s/v1/file/rename", map[string]any{
					"fileId":  fid,
					"newName": safeName,
				}, nil); serr == nil {
					outName = safeName
					outPath = path.Clean(path.Join(path.Dir(cleanRel), safeName))
					renErr = nil
				}
			}
		}
	}
	if renErr != nil {
		return "", "", fmt.Errorf("旧文件已移除，但新文件 %s 改回原名失败：%w", uploadName, renErr)
	}
	return outName, outPath, nil
}

// fullWriteStream always attempts zero-traffic instant upload (MD5/GCID) first.
// Real OSS multipart upload runs by default (subject to Guangya's ~1TB/month quota) unless allow_upload is explicitly false.
func (g *Driver) fullWriteStream(ctx context.Context, relPath string, size int64, r io.Reader, overwrite bool) (storage.Entry, error) {
	if g.authMode != modeFull {
		return storage.Entry{}, storage.ErrNotSupported
	}
	cleanRel, err := storage.ValidateRemotePath(relPath, false)
	if err != nil {
		return storage.Entry{}, err
	}
	fileName := path.Base(cleanRel)
	parentDir := path.Dir(cleanRel)
	parentFull := storage.JoinRemote(g.root, parentDir)
	parentID, err := g.EnsureDir(ctx, parentDir)
	if err != nil {
		return storage.Entry{}, err
	}
	unlock := g.acquireOverwriteLock(parentID + "\x00" + fileName)
	defer unlock()

	var oldFileID string
	var existingEntry *storage.Entry
	uploadName := fileName
	existing, serr := g.Stat(ctx, cleanRel)
	if serr != nil && !errors.Is(serr, os.ErrNotExist) {
		return storage.Entry{}, serr
	}
	if serr == nil && existing.IsDir {
		return storage.Entry{}, fmt.Errorf("目标路径已是目录，无法覆盖写入文件：%s", cleanRel)
	}
	if serr == nil && existing.FileID != "" && !existing.IsDir {
		if !overwrite {
			return existing, storage.ErrAlreadyExists
		}
		exCopy := existing
		existingEntry = &exCopy
		// Never delete the old file before the replacement succeeds.
		// Use a fixed short temp name so long media filenames never exceed 255 bytes.
		oldFileID = existing.FileID
		uploadName = ".cirro_tmp_" + randomHex(5)
	}

	var file *os.File
	var written int64
	var md5Hex, gcidHex string
	if f, ok := r.(*os.File); ok {
		if pos, serr := f.Seek(0, io.SeekCurrent); serr == nil && pos == 0 {
			if fi, ferr := f.Stat(); ferr == nil && fi.Mode().IsRegular() {
				file = f
				written = fi.Size()
			}
		}
	}
	if file == nil {
		if !g.allowUpload {
			// Zero-disk rapid-probe path when real uploads are disabled.
			if size > 0 {
				var count int64
				counting := &countingReader{r: storage.NewContextReader(ctx, r), n: &count}
				mHex, gHex, herr := storage.CalculateFileHashesContext(ctx, counting, size)
				if herr != nil {
					return storage.Entry{}, herr
				}
				md5Hex = mHex
				gcidHex = gHex
				written = count
			} else {
				h := md5.New()
				n, cerr := io.Copy(h, storage.NewContextReader(ctx, r))
				if cerr != nil {
					return storage.Entry{}, cerr
				}
				md5Hex = hex.EncodeToString(h.Sum(nil))
				written = n
			}
		} else {
			tmp, err := os.CreateTemp("", "cirro-gy-up-*")
			if err != nil {
				return storage.Entry{}, err
			}
			tmpPath := tmp.Name()
			defer func() {
				_ = tmp.Close()
				_ = os.Remove(tmpPath)
			}()

			n, err := io.Copy(tmp, storage.NewContextReader(ctx, r))
			if err != nil {
				return storage.Entry{}, err
			}
			written = n
			if _, err := tmp.Seek(0, io.SeekStart); err != nil {
				return storage.Entry{}, err
			}
			file = tmp
		}
	}
	if size >= 0 && written != size {
		return storage.Entry{}, fmt.Errorf("%w: 预期 %d 字节，实际 %d 字节", storage.ErrShortWrite, size, written)
	}
	if file != nil {
		var actualRead int64
		counting := &countingReader{r: file, n: &actualRead}
		md5Hex, gcidHex, err = storage.CalculateFileHashesContext(ctx, counting, written)
		if err != nil {
			return storage.Entry{}, err
		}
		if size >= 0 && actualRead != size {
			return storage.Entry{}, fmt.Errorf("%w: 预期 %d 字节，实际读取 %d 字节", storage.ErrShortWrite, size, actualRead)
		}
		written = actualRead
		if _, serr := file.Seek(0, io.SeekStart); serr != nil {
			return storage.Entry{}, serr
		}
	}
	if existingEntry != nil && existingEntry.SizeByte == written && existingEntry.Hash != "" &&
		(strings.EqualFold(existingEntry.Hash, md5Hex) || (gcidHex != "" && strings.EqualFold(existingEntry.Hash, gcidHex))) {
		return *existingEntry, nil
	}

	finalizeEntry := func(fid string) (storage.Entry, error) {
		fid = strings.TrimSpace(fid)
		if fid == "" {
			return storage.Entry{}, errors.New("光鸭上传完成但未返回有效 fileId")
		}
		outName := fileName
		outPath := cleanRel
		if oldFileID != "" && fid != oldFileID {
			var rerr error
			outName, outPath, rerr = g.replaceOldAndRename(ctx, fid, oldFileID, uploadName, fileName, cleanRel, parentFull)
			if rerr != nil {
				return storage.Entry{}, rerr
			}
		} else {
			g.invalidateCachePrefix(parentFull)
		}
		// Align Entry.Hash with FullAPI Stat/List which returns 40-char GCID (never mix MD5 into GCID slot).
		return storage.Entry{
			ID:       "gy_" + fid,
			FileID:   fid,
			Name:     outName,
			Path:     outPath,
			SizeByte: written,
			Size:     storage.FormatBytes(written),
			Hash:     strings.TrimSpace(gcidHex),
			HashAlg:  func() string { if strings.TrimSpace(gcidHex) != "" { return "gcid" }; return "" }(),
			Kind:     storage.DetectKind(outName, false),
			Mtime:    time.Now().Format(time.RFC3339),
		}, nil
	}

	var tokResp struct {
		Code int             `json:"code"`
		Msg  string          `json:"msg"`
		Data uploadTokenInfo `json:"data"`
	}
	var code int
	resBody := map[string]any{"fileSize": written, "md5": md5Hex}
	if err := g.postAPIRaw(ctx, "/nd.bizuserres.s/v1/get_res_center_token", map[string]any{
		"capacity": 2,
		"name":     uploadName,
		"res":      resBody,
		"parentId": parentID,
	}, &tokResp, &code, true); err != nil {
		return storage.Entry{}, err
	}
	taskID := strings.TrimSpace(tokResp.Data.TaskID)
	cleanupZombie := func() {
		if taskID == "" {
			return
		}
		cctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		g.deleteUploadTask(cctx, taskID)
	}
	if code == 156 || isRapidAlreadyDoneMsg(tokResp.Msg) {
		fid, werr := g.waitUploadFileID(ctx, taskID)
		if werr != nil || strings.TrimSpace(fid) == "" {
			cleanupZombie()
			if werr == nil {
				werr = errors.New("光鸭秒传完成但未返回有效 fileId")
			}
			return storage.Entry{}, werr
		}
		return finalizeEntry(fid)
	}
	if taskID != "" && gcidHex != "" {
		var flashResp struct {
			Data struct {
				CanFlashUpload bool `json:"canFlashUpload"`
			} `json:"data"`
		}
		if err := g.postAPI(ctx, "/nd.bizuserres.s/v1/check_can_flash_upload", map[string]any{
			"taskId": taskID,
			"gcid":   gcidHex,
		}, &flashResp); err != nil {
			cleanupZombie()
			return storage.Entry{}, fmt.Errorf("光鸭 GCID 秒传探测失败（已中止上传避免消耗实传额度）：%w", err)
		}
		if flashResp.Data.CanFlashUpload {
			fid, werr := g.waitUploadFileID(ctx, taskID)
			if werr != nil || strings.TrimSpace(fid) == "" {
				cleanupZombie()
				if werr == nil {
					werr = errors.New("光鸭 GCID 秒传完成但未返回有效 fileId")
				}
				return storage.Entry{}, werr
			}
			return finalizeEntry(fid)
		}
	}
	if !g.allowUpload {
		cleanupZombie()
		return storage.Entry{}, errors.New("秒传未命中；当前存储已关闭光鸭实传（光鸭约 1TB/月上传额度，可在存储高级设置开启允许实传）")
	}
	if err := g.multipartUploadOSS(ctx, tokResp.Data, file, written); err != nil {
		cleanupZombie()
		return storage.Entry{}, err
	}
	fid, werr := g.waitUploadFileID(ctx, taskID)
	if werr != nil || strings.TrimSpace(fid) == "" {
		cleanupZombie()
		if werr == nil {
			werr = errors.New("光鸭 OSS 上传完成但未返回有效 fileId")
		}
		return storage.Entry{}, werr
	}
	return finalizeEntry(fid)
}
