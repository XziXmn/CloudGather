//go:build !no_pan123

package pan123

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

type flexBool bool

func (b *flexBool) UnmarshalJSON(data []byte) error {
	s := strings.TrimSpace(strings.ToLower(string(data)))
	switch s {
	case "", "null", "false", "0", `"0"`, `"false"`:
		*b = false
		return nil
	case "true", "1", `"1"`, `"true"`:
		*b = true
		return nil
	}
	return fmt.Errorf("invalid bool value: %s", s)
}

type flexString string

func (fs *flexString) UnmarshalJSON(data []byte) error {
	s := strings.TrimSpace(string(data))
	if s == "" || s == "null" {
		*fs = ""
		return nil
	}
	var str string
	if err := json.Unmarshal(data, &str); err == nil {
		*fs = flexString(str)
		return nil
	}
	*fs = flexString(strings.Trim(s, `"`))
	return nil
}

type webFileObj struct {
	FileName    string   `json:"FileName"`
	Size        int64    `json:"Size"`
	UpdateAt    string   `json:"UpdateAt"`
	FileID      int64    `json:"FileId"`
	Type        int      `json:"Type"` // 1=dir
	Etag        string   `json:"Etag"`
	S3KeyFlag   string   `json:"S3KeyFlag"`
	DownloadURL string   `json:"DownloadUrl"`
	Trashed     flexBool `json:"Trashed"`
}

func (p *Driver) rememberFileMeta(f webFileObj) {
	if f.FileID <= 0 {
		return
	}
	fid := strconv.FormatInt(f.FileID, 10)
	p.fileMetaMu.Lock()
	if len(p.fileMeta) >= 8192 {
		p.fileMeta = make(map[string]webFileObj)
	}
	p.fileMeta[fid] = f
	p.fileMetaMu.Unlock()
}

func (p *Driver) getFileMeta(fid string) (webFileObj, bool) {
	p.fileMetaMu.RLock()
	f, ok := p.fileMeta[fid]
	p.fileMetaMu.RUnlock()
	return f, ok
}

func (p *Driver) activeWebToken(ctx context.Context) (string, error) {
	p.mu.RLock()
	tok := strings.TrimSpace(p.webAuthToken)
	if tok == "" {
		tok = strings.TrimSpace(p.token)
	}
	p.mu.RUnlock()
	if tok != "" {
		return tok, nil
	}
	if p.username != "" && p.password != "" {
		return p.webLoginPassword(ctx)
	}
	return "", errors.New("123 云盘未登录，请使用账号密码或扫码登录")
}

func (p *Driver) waitWebRate(ctx context.Context) error {
	// Respect OpenList's gentle API pacing (bypass in localhost httptest).
	if strings.Contains(p.webBase, "127.0.0.1") || strings.Contains(p.webBase, "localhost") {
		return nil
	}
	p.rateMu.Lock()
	now := time.Now()
	wait := time.Until(p.nextAPITime)
	if wait < 0 {
		wait = 0
	}
	p.nextAPITime = now.Add(wait + 700*time.Millisecond)
	p.rateMu.Unlock()
	if wait > 0 {
		return waitCtx(ctx, wait)
	}
	return nil
}

func (p *Driver) webAPICall(ctx context.Context, method, fullURL string, body any, out any) error {
	var bodyBytes []byte
	if body != nil {
		bodyBytes, _ = json.Marshal(body)
	}
	retried := false
	for {
		tok, err := p.activeWebToken(ctx)
		if err != nil {
			return err
		}
		var r io.Reader
		if bodyBytes != nil {
			r = bytes.NewReader(bodyBytes)
		}
		req, err := http.NewRequestWithContext(ctx, method, p.signedWebURL(fullURL), r)
		if err != nil {
			return storage.SanitizeNetErr(err)
		}
		req.Header.Set("Origin", p.webBase)
		req.Header.Set("Referer", p.webBase+"/")
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) openlist-client")
		req.Header.Set("Platform", p.platform)
		req.Header.Set("App-Version", "3")
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := p.client.Do(req)
		if err != nil {
			return storage.SanitizeNetErr(err)
		}
		rawResp, rerr := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		_ = resp.Body.Close()
		if rerr != nil {
			return rerr
		}
		var status struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		}
		parsed := json.Unmarshal(rawResp, &status) == nil
		if (resp.StatusCode == http.StatusUnauthorized || (parsed && status.Code == 401)) && !retried && p.username != "" && p.password != "" {
			retried = true
			p.mu.Lock()
			p.webAuthToken = ""
			p.token = ""
			p.mu.Unlock()
			if _, lerr := p.webLoginPassword(ctx); lerr != nil {
				return lerr
			}
			continue
		}
		if resp.StatusCode >= 400 {
			return fmt.Errorf("123 云盘 Web 请求失败（HTTP %d）", resp.StatusCode)
		}
		if parsed && status.Code != 0 {
			return fmt.Errorf("123 云盘 Web 接口错误（code=%d）：%s", status.Code, status.Message)
		}
		if out != nil {
			return json.Unmarshal(rawResp, out)
		}
		return nil
	}
}

func make123Thumb(downloadURL, fileName string) string {
	if downloadURL == "" {
		return ""
	}
	du, err := url.Parse(downloadURL)
	if err != nil {
		return ""
	}
	du.Path = strings.TrimSuffix(du.Path, "_24_24") + "_70_70"
	q := du.Query()
	q.Set("w", "70")
	q.Set("h", "70")
	if !q.Has("type") {
		q.Set("type", strings.TrimPrefix(path.Ext(fileName), "."))
	}
	if !q.Has("trade_key") {
		q.Set("trade_key", "123pan-thumbnail")
	}
	du.RawQuery = q.Encode()
	return du.String()
}

func (p *Driver) webListByParentID(ctx context.Context, parentID, fullPath, relPath string) ([]storage.Entry, error) {
	out := make([]storage.Entry, 0)
	for page := 1; page <= 50; page++ {
		if err := p.waitWebRate(ctx); err != nil {
			return nil, err
		}
		q := url.Values{
			"driveId":              {"0"},
			"limit":                {"100"},
			"next":                 {"0"},
			"orderBy":              {"file_id"},
			"orderDirection":       {"desc"},
			"parentFileId":         {parentID},
			"trashed":              {"false"},
			"SearchData":           {""},
			"Page":                 {strconv.Itoa(page)},
			"OnlyLookAbnormalFile": {"0"},
			"event":                {"homeListFile"},
			"operateType":          {"4"},
			"inDirectSpace":        {"false"},
		}
		var resp struct {
			Data struct {
				Next     flexString   `json:"Next"`
				Total    int          `json:"Total"`
				InfoList []webFileObj `json:"InfoList"`
			} `json:"data"`
		}
		if err := p.webAPICall(ctx, http.MethodGet, p.webBase+"/b/api/file/list/new?"+q.Encode(), nil, &resp); err != nil {
			return nil, err
		}
		for _, f := range resp.Data.InfoList {
			if bool(f.Trashed) {
				continue
			}
			p.rememberFileMeta(f)
			isDir := f.Type == 1
			childPath := path.Clean(strings.TrimSuffix(relPath, "/") + "/" + f.FileName)
			cacheKey := path.Clean(strings.TrimSuffix(fullPath, "/") + "/" + f.FileName)
			fid := strconv.FormatInt(f.FileID, 10)
			if isDir {
				p.setCache(cacheKey, fid)
			}
			out = append(out, storage.Entry{
				ID:        "p123_" + fid,
				FileID:    fid,
				Name:      f.FileName,
				Path:      childPath,
				IsDir:     isDir,
				SizeByte:  f.Size,
				Size:      storage.FormatBytes(f.Size),
				Mtime:     f.UpdateAt,
				MtimeNs:   storage.ParseAnyTimeNs(f.UpdateAt),
				ThumbURL:  make123Thumb(f.DownloadURL, f.FileName),
				Hash:      strings.ToLower(strings.TrimSpace(f.Etag)),
				S3KeyFlag: f.S3KeyFlag,
				Kind:      storage.DetectKind(f.FileName, isDir),
			})
		}
		if len(resp.Data.InfoList) == 0 || string(resp.Data.Next) == "-1" {
			break
		}
	}
	return out, nil
}

func (p *Driver) webGetFileInfoByID(ctx context.Context, fileID string) (webFileObj, error) {
	if f, ok := p.getFileMeta(fileID); ok && f.Etag != "" {
		return f, nil
	}
	idVal, err := strconv.ParseInt(fileID, 10, 64)
	if err != nil {
		return webFileObj{}, fmt.Errorf("无效的 123 文件 ID：%s", fileID)
	}
	var resp struct {
		Data struct {
			InfoList []webFileObj `json:"infoList"`
		} `json:"data"`
	}
	if err := p.webAPICall(ctx, http.MethodPost, p.webBase+"/b/api/file/info", map[string]any{
		"fileIdList": []map[string]any{{"FileId": idVal}},
	}, &resp); err != nil {
		return webFileObj{}, err
	}
	if len(resp.Data.InfoList) == 0 {
		return webFileObj{}, os.ErrNotExist
	}
	f := resp.Data.InfoList[0]
	p.rememberFileMeta(f)
	return f, nil
}

// webResolveDirectURL mirrors OpenList drivers/123 Link() 1:1 (Base64 params decode + 302 Location unwrap).
func (p *Driver) webResolveDirectURL(ctx context.Context, relPath, fileID string) (string, time.Duration, error) {
	var f webFileObj
	var err error
	if fileID != "" {
		f, err = p.webGetFileInfoByID(ctx, fileID)
		if err != nil {
			return "", 0, err
		}
	} else {
		st, serr := p.Stat(ctx, relPath)
		if serr != nil {
			return "", 0, serr
		}
		f, err = p.webGetFileInfoByID(ctx, st.FileID)
		if err != nil {
			return "", 0, err
		}
	}
	if f.Type == 1 {
		return "", 0, errors.New("不能对目录解析直链")
	}
	var resp struct {
		Data struct {
			DownloadURL string `json:"DownloadUrl"`
		} `json:"data"`
	}
	if err := p.webAPICall(ctx, http.MethodPost, p.webBase+"/b/api/file/download_info", map[string]any{
		"driveId":   0,
		"etag":      f.Etag,
		"fileId":    f.FileID,
		"fileName":  f.FileName,
		"s3keyFlag": f.S3KeyFlag,
		"size":      f.Size,
		"type":      f.Type,
	}, &resp); err != nil {
		return "", 0, err
	}
	dlRaw := strings.TrimSpace(resp.Data.DownloadURL)
	if dlRaw == "" {
		return "", 0, errors.New("123 云盘未返回下载链接")
	}
	ou, err := url.Parse(dlRaw)
	if err != nil {
		return dlRaw, 10 * time.Minute, nil
	}
	target := ou.String()
	if encParams := ou.Query().Get("params"); encParams != "" {
		if dec, derr := base64.StdEncoding.DecodeString(encParams); derr == nil {
			if pu, perr := url.Parse(string(dec)); perr == nil && pu.Scheme != "" {
				target = pu.String()
			}
		}
	}
	noRedirClient := &http.Client{
		Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return target, 10 * time.Minute, nil
	}
	req.Header.Set("Referer", "https://yun.123pan.com/")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Cirro/2.0")
	res, err := noRedirClient.Do(req)
	if err != nil {
		return target, 10 * time.Minute, nil
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusFound || res.StatusCode == http.StatusMovedPermanently || res.StatusCode == http.StatusTemporaryRedirect {
		if loc := strings.TrimSpace(res.Header.Get("Location")); loc != "" {
			return loc, 20 * time.Minute, nil
		}
	} else if res.StatusCode < 300 {
		var redirResp struct {
			Data struct {
				RedirectURL string `json:"redirect_url"`
			} `json:"data"`
		}
		if json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&redirResp) == nil && redirResp.Data.RedirectURL != "" {
			return redirResp.Data.RedirectURL, 20 * time.Minute, nil
		}
	}
	return target, 15 * time.Minute, nil
}

func (p *Driver) webMkdirByParent(ctx context.Context, parentID, dirName string) (string, error) {
	var resp struct {
		Data struct {
			Info struct {
				FileID int64 `json:"FileId"`
			} `json:"Info"`
			FileID int64 `json:"FileId"`
		} `json:"data"`
	}
	pidVal, _ := strconv.ParseInt(parentID, 10, 64)
	if err := p.webAPICall(ctx, http.MethodPost, p.webBase+"/b/api/file/upload_request", map[string]any{
		"driveId":      0,
		"etag":         "",
		"fileName":     dirName,
		"parentFileId": pidVal,
		"size":         0,
		"type":         1,
	}, &resp); err != nil {
		return "", err
	}
	fid := resp.Data.Info.FileID
	if fid == 0 {
		fid = resp.Data.FileID
	}
	return strconv.FormatInt(fid, 10), nil
}

func (p *Driver) webRename(ctx context.Context, fileID, newName string) error {
	fidVal, _ := strconv.ParseInt(fileID, 10, 64)
	return p.webAPICall(ctx, http.MethodPost, p.webBase+"/b/api/file/rename", map[string]any{
		"driveId":  0,
		"fileId":   fidVal,
		"fileName": newName,
	}, nil)
}

func (p *Driver) webMove(ctx context.Context, fileID, dstDirID string) error {
	fidVal, _ := strconv.ParseInt(fileID, 10, 64)
	dstVal, _ := strconv.ParseInt(dstDirID, 10, 64)
	return p.webAPICall(ctx, http.MethodPost, p.webBase+"/b/api/file/mod_pid", map[string]any{
		"fileIdList":   []map[string]any{{"FileId": fidVal}},
		"parentFileId": dstVal,
	}, nil)
}

func (p *Driver) webRemove(ctx context.Context, fileIDs []string) error {
	list := make([]webFileObj, 0, len(fileIDs))
	for _, fid := range fileIDs {
		f, err := p.webGetFileInfoByID(ctx, fid)
		if err != nil {
			fidVal, _ := strconv.ParseInt(fid, 10, 64)
			f = webFileObj{FileID: fidVal}
		}
		list = append(list, f)
	}
	return p.webAPICall(ctx, http.MethodPost, p.webBase+"/b/api/file/trash", map[string]any{
		"driveId":           0,
		"operation":         true,
		"fileTrashInfoList": list,
	}, nil)
}

func (p *Driver) webGetQuota(ctx context.Context) (storage.QuotaInfo, error) {
	var resp struct {
		Data struct {
			SpaceUsed      int64 `json:"SpaceUsed"`
			SpacePermanent int64 `json:"SpacePermanent"`
			SpaceTemp      int64 `json:"SpaceTemp"`
		} `json:"data"`
	}
	if err := p.webAPICall(ctx, http.MethodGet, p.webBase+"/b/api/user/info", nil, &resp); err != nil {
		return storage.QuotaInfo{}, err
	}
	total := resp.Data.SpacePermanent + resp.Data.SpaceTemp
	free := total - resp.Data.SpaceUsed
	if free < 0 {
		free = 0
	}
	return storage.QuotaInfo{
		TotalBytes: total,
		UsedBytes:  resp.Data.SpaceUsed,
		FreeBytes:  free,
		CheckedAt:  time.Now(),
	}, nil
}

/* ---------------- Web Offline Download (OpenList drivers/123) ---------------- */

func (p *Driver) webResolveOffline(ctx context.Context, rawURL string) (storage.OfflineResolveResult, error) {
	var resp struct {
		Data struct {
			List []struct {
				Result int    `json:"result"`
				ID     int64  `json:"id"`
				ErrMsg string `json:"err_msg"`
				Files  []struct {
					ID   int64  `json:"id"`
					Name string `json:"name"`
					Size int64  `json:"size"`
				} `json:"files"`
			} `json:"list"`
		} `json:"data"`
	}
	if err := p.webAPICall(ctx, http.MethodPost, p.webBase+"/b/api/v2/offline_download/task/resolve", map[string]any{
		"urls": rawURL,
	}, &resp); err != nil {
		return storage.OfflineResolveResult{}, err
	}
	if len(resp.Data.List) == 0 {
		return storage.OfflineResolveResult{}, errors.New("123 云盘离线解析返回空列表")
	}
	first := resp.Data.List[0]
	if first.Result != 0 {
		msg := strings.TrimSpace(first.ErrMsg)
		if msg == "" {
			msg = "离线链接解析失败"
		}
		return storage.OfflineResolveResult{}, errors.New(msg)
	}
	files := make([]storage.OfflineFileItem, 0, len(first.Files))
	rec := make([]int, 0, len(first.Files))
	for _, f := range first.Files {
		files = append(files, storage.OfflineFileItem{
			Index: int(f.ID),
			Name:  f.Name,
			Size:  f.Size,
		})
		if f.ID > 0 {
			rec = append(rec, int(f.ID))
		}
	}
	resType := "url"
	if strings.HasPrefix(strings.ToLower(rawURL), "magnet:") {
		resType = "magnet"
	}
	return storage.OfflineResolveResult{
		ResolvedURL:      rawURL,
		ResType:          resType,
		Files:            files,
		RecommendIndexes: rec,
	}, nil
}

func (p *Driver) webCreateOfflineTask(ctx context.Context, req storage.OfflineCreateRequest) (storage.OfflineTask, error) {
	var resolveResp struct {
		Data struct {
			List []struct {
				Result int    `json:"result"`
				ID     int64  `json:"id"`
				ErrMsg string `json:"err_msg"`
				Files  []struct {
					ID int64 `json:"id"`
				} `json:"files"`
			} `json:"list"`
		} `json:"data"`
	}
	if err := p.webAPICall(ctx, http.MethodPost, p.webBase+"/b/api/v2/offline_download/task/resolve", map[string]any{
		"urls": strings.TrimSpace(req.URL),
	}, &resolveResp); err != nil {
		return storage.OfflineTask{}, err
	}
	if len(resolveResp.Data.List) == 0 || resolveResp.Data.List[0].Result != 0 || resolveResp.Data.List[0].ID == 0 {
		msg := "123 云盘离线资源解析失败"
		if len(resolveResp.Data.List) > 0 && resolveResp.Data.List[0].ErrMsg != "" {
			msg = resolveResp.Data.List[0].ErrMsg
		}
		return storage.OfflineTask{}, errors.New(msg)
	}
	first := resolveResp.Data.List[0]
	var selectIDs []int64
	if len(req.FileIndexes) > 0 {
		for _, id := range req.FileIndexes {
			if id > 0 {
				selectIDs = append(selectIDs, int64(id))
			}
		}
	}
	if len(selectIDs) == 0 {
		for _, f := range first.Files {
			if f.ID > 0 {
				selectIDs = append(selectIDs, f.ID)
			}
		}
	}
	if len(selectIDs) == 0 {
		return storage.OfflineTask{}, errors.New("离线资源内没有可选文件")
	}
	dstDirIDStr, err := p.EnsureDir(ctx, req.DstDirRel)
	if err != nil {
		return storage.OfflineTask{}, err
	}
	dstDirID, _ := strconv.ParseInt(dstDirIDStr, 10, 64)
	var submitResp struct {
		Data struct {
			TaskList []struct {
				TaskID int64 `json:"task_id"`
				Result int   `json:"result"`
			} `json:"task_list"`
		} `json:"data"`
	}
	if err := p.webAPICall(ctx, http.MethodPost, p.webBase+"/b/api/v2/offline_download/task/submit", map[string]any{
		"resource_list": []map[string]any{
			{
				"resource_id":    first.ID,
				"select_file_id": selectIDs,
			},
		},
		"upload_dir": dstDirID,
	}, &submitResp); err != nil {
		return storage.OfflineTask{}, err
	}
	if len(submitResp.Data.TaskList) == 0 || submitResp.Data.TaskList[0].Result != 0 || submitResp.Data.TaskList[0].TaskID == 0 {
		return storage.OfflineTask{}, errors.New("123 云盘提交离线任务失败")
	}
	tid := strconv.FormatInt(submitResp.Data.TaskList[0].TaskID, 10)
	return storage.OfflineTask{
		TaskID:    tid,
		Name:      req.NewName,
		URL:       req.URL,
		Status:    "pending",
		Progress:  0,
		UpdatedAt: time.Now().Format(time.RFC3339),
	}, nil
}

func map123WebOfflineStatus(st int) string {
	switch st {
	case 0:
		return "pending"
	case 1:
		return "running"
	case 2:
		return "completed"
	case 3:
		return "failed"
	default:
		return "running"
	}
}

func (p *Driver) webListOfflineTasks(ctx context.Context, page, pageSize int) ([]storage.OfflineTask, bool, error) {
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 || pageSize > 100 {
		pageSize = 50
	}
	var resp struct {
		Data struct {
			Total int `json:"total"`
			List  []struct {
				TaskID     int64   `json:"task_id"`
				Name       string  `json:"name"`
				Status     int     `json:"status"`
				Progress   float64 `json:"progress"`
				UploadIDR  int64   `json:"upload_idr"`
				UploadName string  `json:"upload_name"`
			} `json:"list"`
		} `json:"data"`
	}
	if err := p.webAPICall(ctx, http.MethodPost, p.webBase+"/b/api/offline_download/task/list", map[string]any{
		"current_page": page,
		"page_size":    pageSize,
		"status_arr":   []int{0, 1, 2, 3},
	}, &resp); err != nil {
		return nil, false, err
	}
	items := make([]storage.OfflineTask, 0, len(resp.Data.List))
	for _, tk := range resp.Data.List {
		prog := int(tk.Progress)
		if prog < 0 {
			prog = 0
		}
		if prog > 100 {
			prog = 100
		}
		items = append(items, storage.OfflineTask{
			TaskID:    strconv.FormatInt(tk.TaskID, 10),
			Name:      tk.Name,
			Status:    map123WebOfflineStatus(tk.Status),
			Progress:  prog,
			ParentID:  strconv.FormatInt(tk.UploadIDR, 10),
			UpdatedAt: time.Now().Format(time.RFC3339),
		})
	}
	return items, page*pageSize < resp.Data.Total, nil
}

func (p *Driver) webDeleteOfflineTasks(ctx context.Context, taskIDs []string) error {
	ids := make([]int64, 0, len(taskIDs))
	for _, tid := range taskIDs {
		if n, err := strconv.ParseInt(strings.TrimSpace(tid), 10, 64); err == nil && n > 0 {
			ids = append(ids, n)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	return p.webAPICall(ctx, http.MethodPost, p.webBase+"/b/api/offline_download/task/delete", map[string]any{
		"task_ids": ids,
	}, nil)
}
