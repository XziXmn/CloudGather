//go:build !no_guangya

package guangya

import (
	"context"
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

func init() {
	desc := storage.DriverDescriptor{
		ID:       "guangya",
		Name:     "光鸭云盘",
		Sub:      "扫码 / 验证码登录，支持分享、离线与秒传",
		Auth:     "qr",
		ReadOnly: false,
		Schema:   json.RawMessage(`[{"k":"auth_mode","label":"认证模式（openapi_readonly / api_full）","type":"text"},{"k":"host","label":"OpenAPI 地址（只读模式）","type":"text"},{"k":"api_base","label":"API 地址（全能模式，默认 api.guangyapan.com）","type":"text"},{"k":"account_base","label":"账号服务地址（默认 account.guangyapan.com）","type":"text"},{"k":"token","label":"AccessToken","type":"password"},{"k":"refresh_token","label":"RefreshToken（可选，自动续期）","type":"password"},{"k":"client_id","label":"Client ID（可选）","type":"text"},{"k":"device_id","label":"设备 ID（可选）","type":"text"},{"k":"allow_upload","label":"未命中秒传时允许实传（默认开启，约 1TB/月高速上传额度）","type":"bool"},{"k":"root_path","label":"根路径","type":"text"}]`),
	}
	capsFn := func(cfg storage.DriverConfig) storage.Capabilities {
		if strings.EqualFold(storage.ExtraStr(cfg.Extra, "auth_mode", modeReadOnly), modeFull) {
			allowUp := resolveAllowUpload(cfg.Extra)
			return storage.Capabilities{
				CanWrite:          true,
				CanShare:          true,
				CanOffline:        true,
				CanQuota:          true,
				CanRapidUpload:    true,
				RealUploadEnabled: &allowUp,
				UploadLimitNote:   guangyaUploadLimitNote,
				Mode:              modeFull,
			}
		}
		ro := false
		return storage.Capabilities{RealUploadEnabled: &ro, Mode: modeReadOnly}
	}
	storage.RegisterDriverFactory("guangya", 60, desc, func(cfg storage.DriverConfig) (storage.Driver, error) {
		return New(cfg), nil
	}, capsFn)
	storage.RegisterAuthProvider("guangya", &authProvider{})
}

func (g *Driver) Type() string { return "guangya" }

func (g *Driver) Capabilities() storage.Capabilities {
	if g.authMode == modeFull {
		allowUp := g.allowUpload
		return storage.Capabilities{
			CanWrite:          true,
			CanShare:          true,
			CanOffline:        true,
			CanQuota:          true,
			CanRapidUpload:    true,
			RealUploadEnabled: &allowUp,
			UploadLimitNote:   guangyaUploadLimitNote,
			Mode:              modeFull,
		}
	}
	ro := false
	return storage.Capabilities{RealUploadEnabled: &ro, Mode: modeReadOnly}
}

func (g *Driver) Ping(ctx context.Context) (int64, error) {
	start := time.Now()
	_, err := g.List(ctx, "/")
	return storage.MaxInt64(1, time.Since(start).Milliseconds()), err
}

func (g *Driver) listByParentOpenAPI(ctx context.Context, parentID, fullPath, relPath string) ([]storage.Entry, error) {
	const (
		pageSize = 100
		maxPages = 500
	)
	out := make([]storage.Entry, 0)
	seenIDs := make(map[string]bool)
	seenCursors := make(map[string]bool)
	cursor := ""
	for page := 1; page <= maxPages; page++ {
		var resp struct {
			Data struct {
				Items []struct {
					FileID     string `json:"file_id"`
					Name       string `json:"name"`
					Size       int64  `json:"size"`
					IsDir      bool   `json:"is_dir"`
					UpdatedAt  string `json:"updated_at"`
					ModifyTime string `json:"modify_time"`
					Thumb      string `json:"thumb_url"`
				} `json:"items"`
				NextCursor string `json:"next_cursor"`
				Marker     string `json:"marker"`
				HasMore    bool   `json:"has_more"`
				Total      int    `json:"total"`
			} `json:"data"`
		}
		payload := map[string]any{"parent_id": parentID, "page": page, "page_size": pageSize}
		if cursor != "" {
			payload["cursor"] = cursor
			payload["marker"] = cursor
		}
		if err := g.postOpenAPI(ctx, "/openapi/v1/file/get_file_list", payload, &resp); err != nil {
			return nil, err
		}
		added := 0
		for _, it := range resp.Data.Items {
			key := it.FileID + "|" + it.Name
			if seenIDs[key] {
				continue
			}
			seenIDs[key] = true
			added++
			safeName := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(it.Name, "/", "_"), "\\", "_"))
			if safeName == "" || safeName == "." || safeName == ".." {
				continue
			}
			it.Name = safeName
			childPath := path.Clean(strings.TrimSuffix(relPath, "/") + "/" + it.Name)
			cacheKey := path.Clean(strings.TrimSuffix(fullPath, "/") + "/" + it.Name)
			if it.IsDir {
				g.setCache(cacheKey, it.FileID)
			}
			mt := it.ModifyTime
			if mt == "" {
				mt = it.UpdatedAt
			}
			out = append(out, storage.Entry{
				ID:       "gy_" + it.FileID,
				FileID:   it.FileID,
				Name:     it.Name,
				Path:     childPath,
				IsDir:    it.IsDir,
				SizeByte: it.Size,
				Size:     storage.FormatBytes(it.Size),
				Mtime:    mt,
				MtimeNs:  storage.ParseAnyTimeNs(mt),
				ThumbURL: it.Thumb,
				Kind:     storage.DetectKind(it.Name, it.IsDir),
			})
		}
		nextCur := strings.TrimSpace(resp.Data.NextCursor)
		if nextCur == "" {
			nextCur = strings.TrimSpace(resp.Data.Marker)
		}
		if nextCur != "" {
			if seenCursors[nextCur] {
				return nil, errors.New("光鸭云盘分页游标重复，为防漏项已中止扫描")
			}
			if page == maxPages {
				return nil, fmt.Errorf("光鸭云盘目录条目过多（超过 %d 页），为防漏项已中止扫描", maxPages)
			}
			seenCursors[nextCur] = true
			cursor = nextCur
			continue
		}
		if len(resp.Data.Items) == 0 {
			if resp.Data.Total > 0 && len(seenIDs) < resp.Data.Total {
				return nil, fmt.Errorf("光鸭云盘分页提前结束（已获取 %d/%d），为防漏项已中止扫描", len(seenIDs), resp.Data.Total)
			}
			break
		}
		if !resp.Data.HasMore {
			if resp.Data.Total > 0 {
				if len(seenIDs) >= resp.Data.Total {
					break
				}
			} else if len(resp.Data.Items) < pageSize {
				break
			}
		}
		if page > 1 && added == 0 {
			return nil, errors.New("光鸭云盘分页返回重复条目，为防漏项已中止扫描")
		}
		if page == maxPages {
			return nil, fmt.Errorf("光鸭云盘目录条目过多（超过 %d 页），为防漏项已中止扫描", maxPages)
		}
	}
	return out, nil
}

func (g *Driver) listByParentFullAPI(ctx context.Context, parentID, fullPath, relPath string) ([]storage.Entry, error) {
	const (
		pageSize = 100
		maxPages = 500
	)
	out := make([]storage.Entry, 0)
	seen := make(map[string]bool)
	for page := 0; page < maxPages; page++ {
		var resp struct {
			Code int    `json:"code"`
			Msg  string `json:"msg"`
			Data struct {
				Total int `json:"total"`
				List  []struct {
					FileID    string `json:"fileId"`
					ParentID  string `json:"parentId"`
					FileName  string `json:"fileName"`
					FileSize  int64  `json:"fileSize"`
					ResType   int    `json:"resType"` // 2 = dir
					GCID      string `json:"gcid"`
					Thumbnail string `json:"thumbnail"`
					CTime     int64  `json:"ctime"`
					UTime     int64  `json:"utime"`
				} `json:"list"`
			} `json:"data"`
		}
		body := map[string]any{
			"parentId": parentID,
			"page":     page,
			"pageSize": pageSize,
			"orderBy":  0,
			"sortType": 0,
		}
		if err := g.postAPI(ctx, "/userres/v1/file/get_file_list", body, &resp); err != nil {
			return nil, err
		}
		added := 0
		rawFetched := 0
		for _, it := range resp.Data.List {
			rawFetched++
			key := it.FileID + "|" + it.FileName
			if seen[key] {
				continue
			}
			seen[key] = true
			added++
			isDir := it.ResType == 2
			safeName := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(it.FileName, "/", "_"), "\\", "_"))
			if safeName == "" || safeName == "." || safeName == ".." {
				continue
			}
			childPath := path.Clean(strings.TrimSuffix(relPath, "/") + "/" + safeName)
			cacheKey := path.Clean(strings.TrimSuffix(fullPath, "/") + "/" + safeName)
			if isDir {
				g.setCache(cacheKey, it.FileID)
			}
			var mt string
			var mtNs int64
			if it.UTime > 0 {
				t := time.Unix(it.UTime, 0)
				mt = t.Format(time.RFC3339)
				mtNs = t.UnixNano()
			}
			out = append(out, storage.Entry{
				ID:       "gy_" + it.FileID,
				FileID:   it.FileID,
				Name:     safeName,
				Path:     childPath,
				IsDir:    isDir,
				SizeByte: it.FileSize,
				Size:     storage.FormatBytes(it.FileSize),
				Mtime:    mt,
				MtimeNs:  mtNs,
				ThumbURL: strings.TrimSpace(it.Thumbnail),
				Hash:     strings.TrimSpace(it.GCID),
				HashAlg:  func() string { if strings.TrimSpace(it.GCID) != "" { return "gcid" }; return "" }(),
				Kind:     storage.DetectKind(safeName, isDir),
			})
		}
		if len(resp.Data.List) == 0 {
			if resp.Data.Total > 0 && len(seen) < resp.Data.Total {
				return nil, fmt.Errorf("光鸭云盘分页提前结束（已获取 %d/%d），为防漏项已中止扫描", len(seen), resp.Data.Total)
			}
			break
		}
		if added == 0 {
			return nil, errors.New("光鸭云盘分页返回重复条目，为防漏项已中止扫描")
		}
		if resp.Data.Total > 0 && len(seen) >= resp.Data.Total {
			break
		}
		if resp.Data.Total <= 0 && rawFetched < pageSize {
			break
		}
		if page == maxPages-1 {
			return nil, fmt.Errorf("光鸭云盘目录条目过多（超过 %d 页），为防漏项已中止扫描", maxPages)
		}
	}
	return out, nil
}

func (g *Driver) listByParentID(ctx context.Context, parentID, fullPath, relPath string) ([]storage.Entry, error) {
	if g.authMode == modeFull {
		return g.listByParentFullAPI(ctx, parentID, fullPath, relPath)
	}
	return g.listByParentOpenAPI(ctx, parentID, fullPath, relPath)
}

func (g *Driver) resolveDirID(ctx context.Context, relPath string) (string, error) {
	if _, err := storage.ValidateRemotePath(relPath, true); err != nil {
		return "", err
	}
	full := storage.JoinRemote(g.root, relPath)
	if full == "/" || full == "" {
		return "", nil
	}
	if id, ok := g.getCache(full); ok {
		return id, nil
	}
	curID := ""
	curPath := "/"
	for _, seg := range strings.Split(strings.Trim(full, "/"), "/") {
		if seg == "" {
			continue
		}
		if seg == "." || seg == ".." || strings.IndexFunc(seg, func(r rune) bool { return r < 0x20 }) >= 0 {
			return "", fmt.Errorf("光鸭云盘路径段非法：%s", seg)
		}
		nextPath := path.Clean(strings.TrimSuffix(curPath, "/") + "/" + seg)
		if cached, ok := g.getCache(nextPath); ok {
			curID = cached
			curPath = nextPath
			continue
		}
		items, err := g.listByParentID(ctx, curID, curPath, curPath)
		if err != nil {
			return "", err
		}
		found := ""
		for _, it := range items {
			if it.IsDir && it.Name == seg {
				found = it.FileID
				break
			}
		}
		if found == "" {
			return "", fmt.Errorf("光鸭云盘目录不存在：%s: %w", nextPath, os.ErrNotExist)
		}
		g.setCache(nextPath, found)
		curID = found
		curPath = nextPath
	}
	return curID, nil
}

// EnsureDir creates missing nested directories in api_full mode and returns the final directory ID.
func (g *Driver) EnsureDir(ctx context.Context, relPath string) (string, error) {
	if g.authMode != modeFull {
		return "", errors.New("光鸭云盘 openapi_readonly 模式不支持创建目录")
	}
	if _, err := storage.ValidateRemotePath(relPath, true); err != nil {
		return "", err
	}
	full := storage.JoinRemote(g.root, relPath)
	if full == "/" || full == "" {
		return "", nil
	}
	if id, ok := g.getCache(full); ok {
		return id, nil
	}
	curID := ""
	curPath := "/"
	for _, seg := range strings.Split(strings.Trim(full, "/"), "/") {
		if seg == "" {
			continue
		}
		if seg == "." || seg == ".." || strings.IndexFunc(seg, func(r rune) bool { return r < 0x20 }) >= 0 {
			return "", fmt.Errorf("光鸭云盘路径段非法：%s", seg)
		}
		nextPath := path.Clean(strings.TrimSuffix(curPath, "/") + "/" + seg)
		if cached, ok := g.getCache(nextPath); ok {
			curID = cached
			curPath = nextPath
			continue
		}
		items, err := g.listByParentFullAPI(ctx, curID, curPath, curPath)
		if err != nil {
			return "", err
		}
		found := ""
		for _, it := range items {
			if it.IsDir && it.Name == seg {
				found = it.FileID
				break
			}
		}
		if found == "" {
			var cr struct {
				Data struct {
					FileID string `json:"fileId"`
				} `json:"data"`
			}
			if err := g.postAPI(ctx, "/nd.bizuserres.s/v1/file/create_dir", map[string]any{
				"parentId":        curID,
				"dirName":         seg,
				"failIfNameExist": true,
			}, &cr); err != nil {
				// Re-check parent directory in case of concurrent creation or name-exists conflict.
				if retryItems, rerr := g.listByParentFullAPI(ctx, curID, curPath, curPath); rerr == nil {
					for _, it := range retryItems {
						if it.IsDir && it.Name == seg && strings.TrimSpace(it.FileID) != "" {
							found = strings.TrimSpace(it.FileID)
							break
						}
					}
				}
				if found == "" {
					return "", err
				}
			} else {
				found = strings.TrimSpace(cr.Data.FileID)
			}
			if found == "" {
				if retryItems, rerr := g.listByParentFullAPI(ctx, curID, curPath, curPath); rerr == nil {
					for _, it := range retryItems {
						if it.IsDir && it.Name == seg && strings.TrimSpace(it.FileID) != "" {
							found = strings.TrimSpace(it.FileID)
							break
						}
					}
				}
			}
			if found == "" {
				return "", fmt.Errorf("光鸭云盘创建目录未返回有效 ID：%s", nextPath)
			}
		}
		g.setCache(nextPath, found)
		curID = found
		curPath = nextPath
	}
	return curID, nil
}

func (g *Driver) List(ctx context.Context, relPath string) ([]storage.Entry, error) {
	cleanRel, err := storage.ValidateRemotePath(relPath, true)
	if err != nil {
		return nil, err
	}
	parentID, err := g.resolveDirID(ctx, cleanRel)
	if err != nil {
		return nil, err
	}
	return g.listByParentID(ctx, parentID, storage.JoinRemote(g.root, cleanRel), cleanRel)
}

func (g *Driver) Mkdir(ctx context.Context, relPath string) error {
	if g.authMode != modeFull {
		return errors.New("光鸭云盘目前处于 openapi_readonly 模式，仅支持只读访问")
	}
	cleanRel, err := storage.ValidateRemotePath(relPath, false)
	if err != nil {
		return err
	}
	if err := storage.ValidateSafeFilename(path.Base(cleanRel)); err != nil {
		return err
	}
	parentID, err := g.resolveDirID(ctx, path.Dir(cleanRel))
	if err != nil {
		return err
	}
	var out struct {
		Data struct {
			FileID string `json:"fileId"`
		} `json:"data"`
	}
	if err := g.postAPI(ctx, "/nd.bizuserres.s/v1/file/create_dir", map[string]any{
		"parentId": parentID,
		"dirName":  path.Base(cleanRel),
	}, &out); err != nil {
		return err
	}
	if out.Data.FileID != "" {
		g.setCache(storage.JoinRemote(g.root, cleanRel), out.Data.FileID)
	}
	return nil
}

func (g *Driver) Rename(ctx context.Context, relPath, newName string) error {
	if g.authMode != modeFull {
		return errors.New("光鸭云盘目前处于 openapi_readonly 模式，仅支持只读访问")
	}
	if err := storage.ValidateSafeFilename(newName); err != nil {
		return err
	}
	cleanRel, err := storage.ValidateRemotePath(relPath, false)
	if err != nil {
		return err
	}
	st, err := g.Stat(ctx, cleanRel)
	if err != nil || st.FileID == "" {
		return fmt.Errorf("光鸭云盘未找到目标：%s", cleanRel)
	}
	if err := g.postAPI(ctx, "/nd.bizuserres.s/v1/file/rename", map[string]any{
		"fileId":  st.FileID,
		"newName": newName,
	}, nil); err != nil {
		return err
	}
	g.invalidateCachePrefix(storage.JoinRemote(g.root, cleanRel))
	newRel := path.Clean(path.Join(path.Dir(cleanRel), newName))
	g.invalidateCachePrefix(storage.JoinRemote(g.root, newRel))
	return nil
}

func (g *Driver) Move(ctx context.Context, srcRel, dstDirRel string) error {
	if g.authMode != modeFull {
		return errors.New("光鸭云盘目前处于 openapi_readonly 模式，仅支持只读访问")
	}
	cleanSrc, err := storage.ValidateRemotePath(srcRel, false)
	if err != nil {
		return err
	}
	cleanDst, err := storage.ValidateRemotePath(dstDirRel, true)
	if err != nil {
		return err
	}
	if cleanDst == cleanSrc || strings.HasPrefix(cleanDst, cleanSrc+"/") {
		return errors.New("不能将目录移动到自身或其子目录内")
	}
	st, err := g.Stat(ctx, cleanSrc)
	if err != nil || st.FileID == "" {
		return fmt.Errorf("光鸭云盘未找到源文件：%s", cleanSrc)
	}
	dstID, err := g.resolveDirID(ctx, cleanDst)
	if err != nil {
		return err
	}
	var out struct {
		Data struct {
			TaskID string `json:"taskId"`
		} `json:"data"`
	}
	if err := g.postAPI(ctx, "/nd.bizuserres.s/v1/file/move_file", map[string]any{
		"fileIds":  []string{st.FileID},
		"parentId": dstID,
	}, &out); err != nil {
		return err
	}
	newRel := path.Clean(path.Join(cleanDst, path.Base(cleanSrc)))
	defer func() {
		g.invalidateCachePrefix(storage.JoinRemote(g.root, cleanSrc))
		g.invalidateCachePrefix(storage.JoinRemote(g.root, newRel))
	}()
	if err := g.waitTaskDone(ctx, out.Data.TaskID); err != nil {
		return err
	}
	return nil
}

// RemoveByID deletes a single remote file strictly bound to expectedFileID (never deletes a swapped file at relPath).
func (g *Driver) RemoveByID(ctx context.Context, relPath, expectedFileID string) error {
	if g.authMode != modeFull {
		return errors.New("光鸭云盘目前处于 openapi_readonly 模式，仅支持只读访问")
	}
	expectedFileID = strings.TrimSpace(expectedFileID)
	if expectedFileID == "" {
		return errors.New("缺少预期 FileID，拒绝执行身份绑定删除")
	}
	cp, err := storage.ValidateRemotePath(relPath, false)
	if err != nil {
		return err
	}
	st, err := g.Stat(ctx, cp)
	if err != nil {
		return fmt.Errorf("光鸭云盘未找到待删除文件：%w", err)
	}
	if st.IsDir {
		return fmt.Errorf("安全保护：拒绝将目录作为单文件删除：%s", cp)
	}
	if st.FileID != expectedFileID {
		return fmt.Errorf("光鸭云盘文件编号已变更（预期 %s，实际 %s），已拦截删除", expectedFileID, st.FileID)
	}
	defer g.invalidateCachePrefix(storage.JoinRemote(g.root, cp))
	var out struct {
		Data struct {
			TaskID string `json:"taskId"`
		} `json:"data"`
	}
	if err := g.postAPI(ctx, "/nd.bizuserres.s/v1/file/delete_file", map[string]any{
		"fileIds": []string{expectedFileID},
	}, &out); err != nil {
		return err
	}
	if err := g.waitTaskDone(ctx, out.Data.TaskID); err != nil {
		return err
	}
	return nil
}

func (g *Driver) Remove(ctx context.Context, relPaths []string) error {
	if g.authMode != modeFull {
		return errors.New("光鸭云盘目前处于 openapi_readonly 模式，仅支持只读访问")
	}
	if err := storage.ValidateRemovePaths(relPaths); err != nil {
		return err
	}
	ids := make([]string, 0, len(relPaths))
	cleanPaths := make([]string, 0, len(relPaths))
	for _, rp := range relPaths {
		cp, err := storage.ValidateRemotePath(rp, false)
		if err != nil {
			return err
		}
		st, err := g.Stat(ctx, cp)
		if err != nil || st.FileID == "" {
			return fmt.Errorf("光鸭云盘未找到待删除文件：%s", cp)
		}
		ids = append(ids, st.FileID)
		cleanPaths = append(cleanPaths, cp)
	}
	// delete_file moves regular files/dirs to recycle bin (never permanently deletes).
	var out struct {
		Data struct {
			TaskID string `json:"taskId"`
		} `json:"data"`
	}
	if err := g.postAPI(ctx, "/nd.bizuserres.s/v1/file/delete_file", map[string]any{
		"fileIds": ids,
	}, &out); err != nil {
		return err
	}
	defer func() {
		for _, cp := range cleanPaths {
			g.invalidateCachePrefix(storage.JoinRemote(g.root, cp))
		}
	}()
	if err := g.waitTaskDone(ctx, out.Data.TaskID); err != nil {
		return err
	}
	return nil
}

func (g *Driver) Stat(ctx context.Context, relPath string) (storage.Entry, error) {
	cleanRel, err := storage.ValidateRemotePath(relPath, true)
	if err != nil {
		return storage.Entry{}, err
	}
	if cleanRel == "/" {
		fid := ""
		if strings.Trim(g.root, "/") != "" {
			resolved, rerr := g.resolveDirID(ctx, "/")
			if rerr != nil {
				return storage.Entry{}, rerr
			}
			fid = resolved
		}
		return storage.Entry{FileID: fid, Name: "/", Path: "/", IsDir: true, Kind: "folder"}, nil
	}
	parentItems, err := g.List(ctx, path.Dir(cleanRel))
	if err != nil {
		return storage.Entry{}, err
	}
	base := path.Base(cleanRel)
	for _, it := range parentItems {
		if it.Name == base {
			return it, nil
		}
	}
	return storage.Entry{}, os.ErrNotExist
}

func (g *Driver) OpenRead(ctx context.Context, relPath string) (io.ReadCloser, int64, error) {
	u, _, err := g.ResolveDirectURL(ctx, relPath, "")
	if err != nil {
		return nil, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, 0, storage.SanitizeNetErr(err)
	}
	req.Header.Set("User-Agent", defaultUserAgent)
	req.Header.Set("Referer", "https://www.guangyapan.com/")
	resp, err := g.streamClient.Do(req)
	if err != nil {
		return nil, 0, storage.SanitizeNetErr(err)
	}
	if resp.StatusCode >= 400 {
		storage.DrainAndClose(resp.Body)
		return nil, 0, fmt.Errorf("光鸭云盘下载失败（HTTP %d）", resp.StatusCode)
	}
	return resp.Body, resp.ContentLength, nil
}

func (g *Driver) WriteStream(ctx context.Context, relPath string, size int64, r io.Reader, overwrite bool) (storage.Entry, error) {
	return g.fullWriteStream(ctx, relPath, size, r, overwrite)
}

func parseSignedURLTTL(rawURL string) time.Duration {
	const defaultTTL = 10 * time.Minute
	pu, err := url.Parse(rawURL)
	if err != nil {
		return defaultTTL
	}
	q := pu.Query()
	for _, k := range []string{"Expires", "expires", "x-oss-expires"} {
		if v := strings.TrimSpace(q.Get(k)); v != "" {
			if n, perr := strconv.ParseInt(v, 10, 64); perr == nil && n > 0 {
				var ttl time.Duration
				if n > 1_000_000_000_000 {
					n /= 1000
				}
				if n > 1_000_000_000 {
					ttl = time.Until(time.Unix(n, 0)) - 30*time.Second
				} else if k == "x-oss-expires" {
					if dateStr := strings.TrimSpace(q.Get("x-oss-date")); dateStr != "" {
						if t, terr := time.Parse("20060102T150405Z", dateStr); terr == nil {
							ttl = time.Until(t.Add(time.Duration(n)*time.Second)) - 30*time.Second
						} else {
							ttl = time.Duration(n)*time.Second - 30*time.Second
						}
					} else {
						ttl = time.Duration(n)*time.Second - 30*time.Second
					}
				} else {
					ttl = time.Duration(n)*time.Second - 30*time.Second
				}
				if ttl <= 0 {
					return -time.Second
				}
				if ttl > 30*time.Minute {
					return 30 * time.Minute
				}
				return ttl
			}
		}
	}
	return defaultTTL
}

func (g *Driver) ResolveDirectURL(ctx context.Context, relPath, fileID string) (string, time.Duration, error) {
	fileID = strings.TrimPrefix(strings.TrimSpace(fileID), "gy_")
	if fileID == "" {
		st, err := g.Stat(ctx, relPath)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				return "", 0, err
			}
		} else if st.FileID != "" {
			fileID = strings.TrimPrefix(strings.TrimSpace(st.FileID), "gy_")
		}
	}
	if fileID == "" {
		return "", 0, fmt.Errorf("光鸭云盘未找到对应文件 ID：%s: %w", relPath, os.ErrNotExist)
	}
	if g.authMode == modeFull {
		var resp struct {
			Data struct {
				SignedURL   string `json:"signedURL"`
				DownloadURL string `json:"downloadUrl"`
			} `json:"data"`
		}
		if err := g.postAPI(ctx, "/nd.bizuserres.s/v1/get_res_download_url", map[string]any{"fileId": fileID}, &resp); err != nil {
			return "", 0, fmt.Errorf("光鸭云盘获取直链失败：%w", err)
		}
		u := strings.TrimSpace(resp.Data.SignedURL)
		if u == "" {
			u = strings.TrimSpace(resp.Data.DownloadURL)
		}
		if u == "" {
			return "", 0, errors.New("光鸭云盘未返回有效直链")
		}
		if err := storage.ValidateDirectURL(ctx, u, storage.IsLocalOrPrivateOrigin(g.activeOrigin())); err != nil {
			return "", 0, fmt.Errorf("光鸭云盘直链不安全：%w", err)
		}
		return u, parseSignedURLTTL(u), nil
	}
	var lastErr error
	for _, ep := range []string{"/openapi/v1/file/get_res_download_url", "/openapi/v1/file/get_vod_download_url"} {
		var resp struct {
			Data struct {
				URL string `json:"download_url"`
			} `json:"data"`
		}
		if err := g.postOpenAPI(ctx, ep, map[string]any{"file_id": fileID}, &resp); err == nil && resp.Data.URL != "" {
			u := strings.TrimSpace(resp.Data.URL)
			if verr := storage.ValidateDirectURL(ctx, u, storage.IsLocalOrPrivateOrigin(g.activeOrigin())); verr != nil {
				return "", 0, fmt.Errorf("光鸭云盘直链不安全：%w", verr)
			}
			return u, parseSignedURLTTL(u), nil
		} else if err != nil {
			lastErr = err
		}
	}
	if lastErr != nil {
		return "", 0, fmt.Errorf("光鸭云盘获取直链失败：%w", lastErr)
	}
	return "", 0, errors.New("光鸭云盘未返回有效下载或点播直链")
}

type gyQuotaResp struct {
	Data struct {
		TotalSpaceSize int64 `json:"totalSpaceSize"`
		UsedSpaceSize  int64 `json:"usedSpaceSize"`
	} `json:"data"`
}

// GetQuota queries storage space usage in api_full mode (OpenList /nd.bizassets.s/v1/get_assets with legacy fallback).
func (g *Driver) GetQuota(ctx context.Context) (storage.QuotaInfo, error) {
	if g.authMode != modeFull {
		return storage.QuotaInfo{}, storage.ErrNotSupported
	}
	var resp gyQuotaResp
	err := g.postAPI(ctx, "/nd.bizassets.s/v1/get_assets", map[string]any{}, &resp)
	if err != nil || resp.Data.TotalSpaceSize <= 0 {
		var resp2 gyQuotaResp
		err2 := g.postAPI(ctx, "/assets/v1/get_assets", map[string]any{}, &resp2)
		if err2 != nil {
			if err != nil {
				return storage.QuotaInfo{}, err
			}
			return storage.QuotaInfo{}, err2
		}
		resp = resp2
	}
	if resp.Data.TotalSpaceSize <= 0 {
		return storage.QuotaInfo{}, errors.New("光鸭云盘未返回有效空间配额")
	}
	free := resp.Data.TotalSpaceSize - resp.Data.UsedSpaceSize
	if free < 0 {
		free = 0
	}
	return storage.QuotaInfo{
		TotalBytes:      resp.Data.TotalSpaceSize,
		UsedBytes:       resp.Data.UsedSpaceSize,
		FreeBytes:       free,
		UploadLimitNote: "光鸭上传默认开放，月度高速上传额度约 1TB/月；大体积视频仍建议优先分享转存/离线/秒传，避免耗尽月度额度",
		CheckedAt:       time.Now(),
	}, nil
}

var (
	_ storage.Driver             = (*Driver)(nil)
	_ storage.CapabilityReporter = (*Driver)(nil)
	_ storage.ShareDriver        = (*Driver)(nil)
	_ storage.OfflineDriver      = (*Driver)(nil)
	_ storage.QuotaDriver        = (*Driver)(nil)
	_ storage.RapidUploadDriver  = (*Driver)(nil)
)
