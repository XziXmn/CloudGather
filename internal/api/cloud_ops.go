package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"strings"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/bus"
	"github.com/XziXmn/CloudGather/v2/internal/engine"
	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

func (s *Server) registerCloudOpsBusOps() {
	s.Bus.Register(bus.Operation{
		ID: "storage.offline_resolve", Domain: "storage", Summary: "解析磁力或 HTTP 离线链接的子文件列表", Perm: bus.PermRead,
		InputSchema: json.RawMessage(`{"type":"object","required":["storageId","url"],"properties":{"storageId":{"type":"string"},"url":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				StorageID string `json:"storageId"`
				URL       string `json:"url"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			return s.execStorageOfflineResolve(ctx, in.StorageID, in.URL)
		},
	})

	s.Bus.Register(bus.Operation{
		ID: "storage.offline_delete", Domain: "storage", Summary: "删除指定的云盘离线任务", Perm: bus.PermClean,
		InputSchema: json.RawMessage(`{"type":"object","required":["storageId","taskIds"],"properties":{"storageId":{"type":"string"},"taskIds":{"type":"array","items":{"type":"string"}},"deleteFiles":{"type":"boolean"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in offlineDeleteReq
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			deleted, err := s.execStorageOfflineDelete(ctx, in)
			if err != nil {
				return nil, err
			}
			_, _ = s.DB.RecordAuditAndUndo(p.Name, p.Kind, "云盘离线", fmt.Sprintf("删除了 %d 条离线任务", deleted), "storage.offline_delete", nil)
			return map[string]any{"ok": true, "deleted": deleted}, nil
		},
	})

	s.Bus.Register(bus.Operation{
		ID: "storage.rapid_import", Domain: "storage", Summary: "解析 .cas / 123FastLink / 哈希清单并零流量批量秒传到目标网盘目录（支持 conflictPolicy: skip|rename|overwrite）", Perm: bus.PermRun,
		InputSchema: json.RawMessage(`{"type":"object","required":["storageId","dstDirRel","manifest"],"properties":{"storageId":{"type":"string"},"dstDirRel":{"type":"string"},"manifest":{"type":"string"},"conflictPolicy":{"type":"string","enum":["skip","rename","overwrite"]}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in rapidImportReq
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			if p.Kind != "human" && strings.EqualFold(strings.TrimSpace(in.ConflictPolicy), "overwrite") && !principalHasPerm(p, bus.PermClean) {
				return nil, fmt.Errorf("安全保护：AI 使用 overwrite 冲突策略执行秒传需要 clean 权限")
			}
			res, err := s.execStorageRapidImport(ctx, in)
			if err == nil {
				_, _ = s.DB.RecordAuditAndUndo(p.Name, p.Kind, "秒传导入", fmt.Sprintf("秒传导入完成：命中 %d / 跳过 %d / 未命中 %d", res["matched"], res["skipped"], res["missed"]), "storage.rapid_import", nil)
			}
			return res, err
		},
	})

	s.Bus.Register(bus.Operation{
		ID: "storage.rapid_export", Domain: "storage", Summary: "将指定目录或文件列表导出为 .cas JSON 与哈希文本秒传清单", Perm: bus.PermRead,
		InputSchema: json.RawMessage(`{"type":"object","required":["storageId"],"properties":{"storageId":{"type":"string"},"dirPath":{"type":"string"},"paths":{"type":"array","items":{"type":"string"}},"recursive":{"type":"boolean"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in rapidExportReq
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			return s.execStorageRapidExport(ctx, in)
		},
	})

	s.Bus.Register(bus.Operation{
		ID: "storage.rapid_upload_local", Domain: "storage", Summary: "计算本地文件 MD5+GCID 并优先秒传到 123/光鸭（可选允许实传）", Perm: bus.PermRun,
		InputSchema: json.RawMessage(`{"type":"object","required":["storageId","srcStorageId","srcPath","dstDirRel"],"properties":{"storageId":{"type":"string"},"srcStorageId":{"type":"string"},"srcPath":{"type":"string"},"dstDirRel":{"type":"string"},"allowRealUpload":{"type":"boolean"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in rapidUploadLocalReq
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			if p.Kind != "human" {
				in.AllowRealUpload = false
			}
			res, err := s.execStorageRapidUploadLocal(ctx, in)
			if err == nil {
				_, _ = s.DB.RecordAuditAndUndo(p.Name, p.Kind, "秒传上传", "从本地推送文件到「"+in.StorageID+"」", "storage.rapid_upload_local", nil)
			}
			return res, err
		},
	})

	s.Bus.Register(bus.Operation{
		ID: "storage.post_jobs", Domain: "storage", Summary: "查询指定存储最近的统一入库 5 步进度列表（手动转存/离线与订阅通用）", Perm: bus.PermRead,
		InputSchema: json.RawMessage(`{"type":"object","required":["storageId"],"properties":{"storageId":{"type":"string"},"limit":{"type":"integer"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				StorageID string `json:"storageId"`
				Limit     int    `json:"limit"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			if in.Limit <= 0 || in.Limit > 100 {
				in.Limit = 30
			}
			jobs, err := s.DB.ListCloudOfflinePostJobsByStorage(strings.TrimSpace(in.StorageID), in.Limit)
			if err != nil {
				return nil, err
			}
			out := make([]*CloudPostProgress, 0, len(jobs))
			for _, j := range jobs {
				if prog, perr := s.getCloudPostProgress(in.StorageID, j.ID); perr == nil && prog != nil {
					out = append(out, prog)
				}
			}
			return map[string]any{"jobs": out}, nil
		},
	})

	s.Bus.Register(bus.Operation{
		ID: "storage.post_job_get", Domain: "storage", Summary: "查询单条统一入库任务的 5 步实时进度、识别结果与最终归档目录", Perm: bus.PermRead,
		InputSchema: json.RawMessage(`{"type":"object","required":["storageId","jobId"],"properties":{"storageId":{"type":"string"},"jobId":{"type":"string"},"refresh":{"type":"boolean"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				StorageID string `json:"storageId"`
				JobID     string `json:"jobId"`
				Refresh   bool   `json:"refresh"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			sid := strings.TrimSpace(in.StorageID)
			jid := strings.TrimSpace(in.JobID)
			if in.Refresh && jid != "" {
				shouldPoll := false
				s.postTrackMu.Lock()
				if s.postRefreshAt == nil {
					s.postRefreshAt = make(map[string]time.Time)
				}
				if time.Since(s.postRefreshAt[jid]) >= cloudPostRefreshMinWait {
					s.postRefreshAt[jid] = time.Now()
					shouldPoll = true
				}
				s.postTrackMu.Unlock()
				if shouldPoll {
					s.pollSingleCloudOfflinePostJob(ctx, jid, true)
				}
			}
			return s.getCloudPostProgress(sid, jid)
		},
	})
}

/* ---------------- Interactive Cloud Auth REST Handlers ---------------- */

func rejectAuthBaseOverride(extra map[string]string) error {
	allowedOfficial := map[string]map[string]bool{
		"account_base": {
			"https://account.guangyapan.com": true,
		},
		"api_base": {
			"https://api.guangyapan.com": true,
		},
		"login_api_base": {
			"https://login.123pan.com":    true,
			"https://www.123pan.com":      true,
			"https://open-api.123pan.com": true,
		},
		"web_api_base": {
			"https://www.123pan.com": true,
			"https://www.123684.com": true,
			"https://www.123865.com": true,
		},
	}
	for k, v := range extra {
		lk := strings.ToLower(strings.TrimSpace(k))
		val := strings.TrimRight(strings.ToLower(strings.TrimSpace(v)), "/")
		switch lk {
		case "login_api_base", "account_base", "api_base", "web_api_base", "external_share_url":
			if val == "" {
				continue
			}
			if allowed := allowedOfficial[lk]; allowed != nil && allowed[val] {
				continue
			}
			return fmt.Errorf("安全保护：禁止通过登录接口覆盖认证基址（%s）", k)
		}
	}
	return nil
}

func (s *Server) handleAuthPan123Password(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var in struct {
		Username  string            `json:"username"`
		Password  string            `json:"password"`
		StorageID string            `json:"storageId"`
		Extra     map[string]string `json:"extra"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if err := rejectAuthBaseOverride(in.Extra); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	prov, ok := storage.GetAuthProvider("pan123")
	if !ok {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "当前构建未启用 123 云盘认证模块"})
		return
	}
	if sid := strings.TrimSpace(in.StorageID); sid != "" {
		cur, gerr := s.DB.GetStorage(sid, true)
		if gerr != nil {
			if errors.Is(gerr, sql.ErrNoRows) {
				writeJSON(w, http.StatusNotFound, map[string]string{"error": "目标存储不存在"})
				return
			}
			writeResult(w, nil, gerr)
			return
		}
		if cur.DriverType != "pan123" && cur.DriverType != "pan123_oauth" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "目标存储并非 123 云盘，已拒绝覆写凭据"})
			return
		}
	}
	res, err := prov.LoginPassword(r.Context(), in.Username, in.Password, in.Extra)
	if err != nil {
		writeResult(w, nil, err)
		return
	}
	if strings.TrimSpace(in.StorageID) != "" {
		cur, gerr := s.DB.GetStorage(in.StorageID, true)
		if gerr != nil {
			res.Token, res.RefreshToken, res.Extra = "", "", nil
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "目标存储不存在或已移除"})
			return
		}
		if cur.DriverType != "pan123" && cur.DriverType != "pan123_oauth" {
			res.Token, res.RefreshToken, res.Extra = "", "", nil
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "目标存储类型已变更，已拒绝覆写凭据"})
			return
		}
		extraPatch := make(map[string]any, len(res.Extra))
		for k, v := range res.Extra {
			extraPatch[k] = v
		}
		if perr := s.DB.PatchStorageTokens(cur.ID, in.Username, in.Password, res.Token, "", extraPatch); perr != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "保存登录凭据失败：" + engine.SanitizeErrForLog(perr)})
			return
		}
		storage.InvalidateSharedDriver(cur.ID)
		s.invalidateFSListCache(cur.ID)
		if s.MediaWarp != nil {
			s.MediaWarp.InvalidateStorage(cur.ID)
		}
		_ = s.DB.UpdateStorageHealth(cur.ID, "online", 0, "")
		_, _, _ = s.refreshStorageQuota(r.Context(), cur.ID)
		_, _ = s.DB.RecordAuditAndUndo("我", "human", "存储连接", "通过密码重新登录了「"+cur.Name+"」", "storage.reauth", nil)
		res.Token = ""
		res.RefreshToken = ""
		res.Extra = nil
	}
	writeJSON(w, 200, res)
}

func (s *Server) handleAuthGuangyaSMSSend(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var in struct {
		Phone string            `json:"phone"`
		Extra map[string]string `json:"extra"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if err := rejectAuthBaseOverride(in.Extra); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	prov, ok := storage.GetAuthProvider("guangya")
	if !ok {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "当前构建未启用光鸭云盘认证模块"})
		return
	}
	res, err := prov.SendSMSCode(r.Context(), in.Phone, in.Extra)
	writeResult(w, res, err)
}

func (s *Server) handleAuthGuangyaSMSVerify(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var in struct {
		Phone          string            `json:"phone"`
		Code           string            `json:"code"`
		VerificationID string            `json:"verificationId"`
		CaptchaToken   string            `json:"captchaToken"`
		DeviceID       string            `json:"deviceId"`
		StorageID      string            `json:"storageId"`
		Extra          map[string]string `json:"extra"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	prov, ok := storage.GetAuthProvider("guangya")
	if !ok {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "当前构建未启用光鸭云盘认证模块"})
		return
	}
	extra := make(map[string]string)
	for k, v := range in.Extra {
		extra[k] = v
	}
	if in.VerificationID != "" {
		extra["verification_id"] = in.VerificationID
	}
	if in.CaptchaToken != "" {
		extra["captcha_token"] = in.CaptchaToken
	}
	if in.DeviceID != "" {
		extra["device_id"] = in.DeviceID
	}
	if err := rejectAuthBaseOverride(extra); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if sid := strings.TrimSpace(in.StorageID); sid != "" {
		cur, gerr := s.DB.GetStorage(sid, true)
		if gerr != nil {
			if errors.Is(gerr, sql.ErrNoRows) {
				writeJSON(w, http.StatusNotFound, map[string]string{"error": "目标存储不存在"})
				return
			}
			writeResult(w, nil, gerr)
			return
		}
		if cur.DriverType != "guangya" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "目标存储并非光鸭云盘，已拒绝覆写凭据"})
			return
		}
	}
	res, err := prov.VerifySMSLogin(r.Context(), in.Phone, in.Code, extra)
	if err != nil {
		writeResult(w, nil, err)
		return
	}
	if strings.TrimSpace(in.StorageID) != "" {
		cur, gerr := s.DB.GetStorage(in.StorageID, true)
		if gerr != nil {
			res.Token, res.RefreshToken, res.Extra = "", "", nil
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "目标存储不存在或已移除"})
			return
		}
		if cur.DriverType != "guangya" {
			res.Token, res.RefreshToken, res.Extra = "", "", nil
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "目标存储类型已变更，已拒绝覆写凭据"})
			return
		}
		extraPatch := make(map[string]any, len(res.Extra))
		for k, v := range res.Extra {
			extraPatch[k] = v
		}
		if perr := s.DB.PatchStorageTokens(cur.ID, "", "", res.Token, "", extraPatch); perr != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "保存登录凭据失败：" + engine.SanitizeErrForLog(perr)})
			return
		}
		storage.InvalidateSharedDriver(cur.ID)
		s.invalidateFSListCache(cur.ID)
		if s.MediaWarp != nil {
			s.MediaWarp.InvalidateStorage(cur.ID)
		}
		_ = s.DB.UpdateStorageHealth(cur.ID, "online", 0, "")
		_, _, _ = s.refreshStorageQuota(r.Context(), cur.ID)
		_, _ = s.DB.RecordAuditAndUndo("我", "human", "存储连接", "通过短信验证码重新登录了「"+cur.Name+"」", "storage.reauth", nil)
		res.Token = ""
		res.RefreshToken = ""
		res.Extra = nil
	}
	writeJSON(w, 200, res)
}

/* ---------------- Offline Resolve & Delete ---------------- */

func (s *Server) execStorageOfflineResolve(ctx context.Context, storageID, rawURL string) (storage.OfflineResolveResult, error) {
	if strings.TrimSpace(storageID) == "" || strings.TrimSpace(rawURL) == "" {
		return storage.OfflineResolveResult{}, fmt.Errorf("storageId 和 url 不能为空")
	}
	if len(rawURL) > 16384 {
		return storage.OfflineResolveResult{}, fmt.Errorf("离线链接长度超出安全上限（16KB）")
	}
	if !isAllowedOfflineURL(rawURL) {
		return storage.OfflineResolveResult{}, fmt.Errorf("不支持的离线链接协议（仅支持 magnet:/ed2k:/http:/https: 或 40 位 infohash）")
	}
	drv, err := s.openDriverByID(storageID)
	if err != nil {
		return storage.OfflineResolveResult{}, err
	}
	od, ok := drv.(storage.OfflineDriver)
	if !ok || !storage.CapabilitiesOf(drv).CanOffline {
		return storage.OfflineResolveResult{}, storage.ErrNotSupported
	}
	return od.ResolveOffline(ctx, rawURL)
}

type offlineDeleteReq struct {
	StorageID   string   `json:"storageId"`
	TaskIDs     []string `json:"taskIds"`
	DeleteFiles bool     `json:"deleteFiles"`
}

func (s *Server) execStorageOfflineDelete(ctx context.Context, req offlineDeleteReq) (int, error) {
	if strings.TrimSpace(req.StorageID) == "" || len(req.TaskIDs) == 0 {
		return 0, fmt.Errorf("storageId 和 taskIds 不能为空")
	}
	dedup := make([]string, 0, len(req.TaskIDs))
	seen := make(map[string]bool, len(req.TaskIDs))
	for _, tid := range req.TaskIDs {
		tid = strings.TrimSpace(tid)
		if tid == "" || seen[tid] {
			continue
		}
		seen[tid] = true
		dedup = append(dedup, tid)
	}
	if len(dedup) == 0 {
		return 0, fmt.Errorf("taskIds 不能为空")
	}
	if len(dedup) > 500 {
		return 0, fmt.Errorf("单次批量删除离线任务最多支持 500 项（当前 %d 项）", len(dedup))
	}
	drv, err := s.openDriverByID(req.StorageID)
	if err != nil {
		return 0, err
	}
	od, ok := drv.(storage.OfflineDriver)
	if !ok || !storage.CapabilitiesOf(drv).CanOffline {
		return 0, storage.ErrNotSupported
	}
	err = od.DeleteOfflineTask(ctx, dedup, req.DeleteFiles)
	if err == nil && req.DeleteFiles {
		s.invalidateFSListCache(req.StorageID)
	}
	if err != nil {
		return 0, err
	}
	return len(dedup), nil
}

func (s *Server) handleStorageOfflineResolve(w http.ResponseWriter, r *http.Request, storageID string) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var in struct {
		URL string `json:"url"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	res, err := s.execStorageOfflineResolve(r.Context(), storageID, in.URL)
	writeResult(w, res, err)
}

func (s *Server) handleStorageOfflineDelete(w http.ResponseWriter, r *http.Request, storageID string) {
	if !requireMethod(w, r, http.MethodDelete) {
		return
	}
	var in offlineDeleteReq
	if !decodeJSON(w, r, &in) {
		return
	}
	in.StorageID = storageID
	deleted, err := s.execStorageOfflineDelete(r.Context(), in)
	if err != nil {
		writeResult(w, nil, err)
		return
	}
	_, _ = s.DB.RecordAuditAndUndo("我", "human", "云盘离线", fmt.Sprintf("删除了 %d 条离线任务", deleted), "storage.offline_delete", nil)
	writeJSON(w, 200, map[string]any{"ok": true, "deleted": deleted})
}

/* ---------------- Rapid Upload Import / Export / Local ---------------- */

type rapidImportReq struct {
	StorageID      string `json:"storageId"`
	DstDirRel      string `json:"dstDirRel"`
	Manifest       string `json:"manifest"`
	ConflictPolicy string `json:"conflictPolicy"` // skip (default) | rename | overwrite
}

func (s *Server) execStorageRapidImport(ctx context.Context, req rapidImportReq) (map[string]any, error) {
	if strings.TrimSpace(req.StorageID) == "" || strings.TrimSpace(req.Manifest) == "" {
		return nil, fmt.Errorf("storageId 和 manifest 不能为空")
	}
	entries, err := storage.ParseRapidManifest(req.Manifest)
	if err != nil {
		return nil, err
	}
	if len(entries) > 500 {
		return nil, fmt.Errorf("单次秒传导入最多支持 500 条（当前 %d 条），请分批导入", len(entries))
	}
	drv, err := s.openDriverByID(req.StorageID)
	if err != nil {
		return nil, err
	}
	rd, ok := drv.(storage.RapidUploadDriver)
	if !ok || !storage.CapabilitiesOf(drv).CanRapidUpload {
		return nil, storage.ErrNotSupported
	}
	baseDir := strings.TrimSpace(req.DstDirRel)
	if baseDir == "" {
		baseDir = "/"
	}
	if hasDotDotSegment(baseDir) {
		return nil, fmt.Errorf("目标目录不能包含非法路径段")
	}
	policy := strings.ToLower(strings.TrimSpace(req.ConflictPolicy))
	if policy == "" {
		policy = "skip"
	}
	if policy != "skip" && policy != "rename" && policy != "overwrite" {
		return nil, fmt.Errorf("不支持的冲突策略：%s（仅支持 skip / rename / overwrite）", policy)
	}

	type itemResult struct {
		Name    string `json:"name"`
		DstDir  string `json:"dstDir"`
		Matched bool   `json:"matched"`
		Skipped bool   `json:"skipped,omitempty"`
		FileID  string `json:"fileId,omitempty"`
		Error   string `json:"error,omitempty"`
	}
	dirExistingCache := make(map[string]map[string]string)
	lookupExisting := func(dir, name string) (string, bool, error) {
		m, loaded := dirExistingCache[dir]
		if !loaded {
			list, lerr := drv.List(ctx, dir)
			if lerr != nil {
				if errors.Is(lerr, os.ErrNotExist) || strings.Contains(lerr.Error(), "不存在") {
					m = make(map[string]string)
					dirExistingCache[dir] = m
				} else {
					return "", false, lerr
				}
			} else {
				m = make(map[string]string, len(list))
				for _, it := range list {
					if !it.IsDir {
						m[it.Name] = it.FileID
					}
				}
				dirExistingCache[dir] = m
			}
		}
		fid, ok := m[name]
		return fid, ok, nil
	}
	results := make([]itemResult, 0, len(entries))
	matched := 0
	missed := 0
	skipped := 0
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		safeName := path.Base(e.Name)
		if verr := storage.ValidateSafeFilename(safeName); verr != nil {
			results = append(results, itemResult{Name: e.Name, DstDir: baseDir, Error: verr.Error()})
			missed++
			continue
		}
		if hasDotDotSegment(e.Path) {
			results = append(results, itemResult{Name: e.Name, DstDir: baseDir, Error: "清单路径包含非法穿越段，已拒绝导入"})
			missed++
			continue
		}
		subDir := path.Dir(strings.TrimPrefix(strings.ReplaceAll(e.Path, "\\", "/"), "/"))
		dstDir := baseDir
		if subDir != "." && subDir != "/" && subDir != "" && !hasDotDotSegment(subDir) {
			dstDir = path.Clean("/" + strings.Trim(baseDir, "/") + "/" + subDir)
		}
		if policy == "skip" {
			existID, exists, lerr := lookupExisting(dstDir, safeName)
			if lerr != nil {
				results = append(results, itemResult{Name: e.Name, DstDir: dstDir, Error: "冲突检测失败（fail-closed）：" + engine.SanitizeErrForLog(lerr)})
				missed++
				continue
			}
			if exists {
				skipped++
				results = append(results, itemResult{Name: e.Name, DstDir: dstDir, Matched: true, Skipped: true, FileID: existID})
				continue
			}
		} else if policy == "rename" {
			_, exists, lerr := lookupExisting(dstDir, safeName)
			if lerr != nil {
				results = append(results, itemResult{Name: e.Name, DstDir: dstDir, Error: "冲突检测失败（fail-closed）：" + engine.SanitizeErrForLog(lerr)})
				missed++
				continue
			}
			if exists {
				ext := path.Ext(safeName)
				stem := strings.TrimSuffix(safeName, ext)
				renamed := false
				for idx := 1; idx <= 999; idx++ {
					suffix := fmt.Sprintf(" (%d)%s", idx, ext)
					truncStem := stem
					if len(truncStem)+len(suffix) > 240 {
						budget := 240 - len(suffix)
						if budget < 1 {
							break
						}
						end := 0
						for bi := range truncStem {
							if bi > budget {
								break
							}
							end = bi
						}
						truncStem = truncStem[:end]
					}
					cand := truncStem + suffix
					if _, taken, terr := lookupExisting(dstDir, cand); terr == nil && !taken {
						safeName = cand
						renamed = true
						break
					}
				}
				if !renamed {
					results = append(results, itemResult{Name: e.Name, DstDir: dstDir, Error: "自动重命名候选已耗尽，已跳过避免覆写冲突文件"})
					missed++
					continue
				}
			}
		}
		res, rerr := rd.CheckRapidUpload(ctx, storage.RapidUploadProbe{
			Name:      safeName,
			SizeByte:  e.Size,
			MD5:       e.MD5,
			GCID:      e.GCID,
			SHA1:      e.SHA1,
			DstDirRel: dstDir,
			Overwrite: policy == "overwrite",
		})
		ir := itemResult{Name: safeName, DstDir: dstDir, Matched: res.Matched, FileID: res.FileID}
		if rerr != nil {
			ir.Error = engine.SanitizeErrForLog(rerr)
			missed++
		} else if res.Matched {
			matched++
			if m, loaded := dirExistingCache[dstDir]; loaded {
				m[safeName] = res.FileID
			}
		} else {
			missed++
		}
		results = append(results, ir)
	}
	if matched > 0 {
		s.invalidateFSListCache(req.StorageID)
	}
	return map[string]any{
		"total":   len(entries),
		"matched": matched,
		"skipped": skipped,
		"missed":  missed,
		"results": results,
	}, nil
}

type rapidExportReq struct {
	StorageID string   `json:"storageId"`
	DirPath   string   `json:"dirPath"`
	Paths     []string `json:"paths"`
	Recursive bool     `json:"recursive"`
}

var (
	rapidLocalHashSem              = make(chan struct{}, 2)
	rapidExportLocalMaxBytes int64 = 8 << 30
)

func isHexLen(s string, want int) bool {
	if len(s) != want {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func (s *Server) execStorageRapidExport(ctx context.Context, req rapidExportReq) (map[string]any, error) {
	if strings.TrimSpace(req.StorageID) == "" {
		return nil, fmt.Errorf("storageId 不能为空")
	}
	st, err := s.DB.GetStorage(req.StorageID, true)
	if err != nil {
		return nil, err
	}
	drv, err := s.openDriverByID(req.StorageID)
	if err != nil {
		return nil, err
	}
	dirPath := strings.TrimSpace(req.DirPath)
	if dirPath == "" {
		dirPath = "/"
	}
	if hasDotDotSegment(dirPath) {
		return nil, fmt.Errorf("目录路径非法")
	}

	var targets []storage.Entry
	if len(req.Paths) > 0 {
		if len(req.Paths) > 500 {
			return nil, fmt.Errorf("单次秒传导出最多支持 500 个文件路径（当前 %d 个），请分批导出", len(req.Paths))
		}
		seenPaths := make(map[string]bool, len(req.Paths))
		seenTargetPaths := make(map[string]bool, len(req.Paths))
		addTarget := func(ent storage.Entry) {
			if ent.IsDir || len(targets) >= 500 {
				return
			}
			tp := path.Clean("/" + strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(ent.Path), "\\", "/"), "/"))
			if seenTargetPaths[tp] {
				return
			}
			seenTargetPaths[tp] = true
			targets = append(targets, ent)
		}
		for _, p := range req.Paths {
			if len(targets) >= 500 {
				break
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if hasDotDotSegment(p) {
				continue
			}
			normP := path.Clean("/" + strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(p), "\\", "/"), "/"))
			if seenPaths[normP] {
				continue
			}
			seenPaths[normP] = true
			ent, serr := drv.Stat(ctx, normP)
			if serr != nil {
				continue
			}
			if !ent.IsDir {
				addTarget(ent)
				continue
			}
			type walkNode struct {
				p     string
				depth int
			}
			queue := []walkNode{{p: normP, depth: 0}}
			listCalls := 0
			const maxListCalls = 200
			for len(queue) > 0 && len(targets) < 500 && listCalls < maxListCalls {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				cur := queue[0]
				queue = queue[1:]
				listCalls++
				list, lerr := drv.List(ctx, cur.p)
				if lerr != nil {
					continue
				}
				for _, it := range list {
					if it.IsDir {
						if req.Recursive && cur.depth < 4 {
							queue = append(queue, walkNode{p: it.Path, depth: cur.depth + 1})
						}
						continue
					}
					addTarget(it)
					if len(targets) >= 500 {
						break
					}
				}
			}
		}
	} else {
		type walkNode struct {
			p     string
			depth int
		}
		queue := []walkNode{{p: dirPath, depth: 0}}
		listCalls := 0
		const maxListCalls = 200
		for len(queue) > 0 && len(targets) < 500 && listCalls < maxListCalls {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			cur := queue[0]
			queue = queue[1:]
			listCalls++
			list, lerr := drv.List(ctx, cur.p)
			if lerr != nil {
				return nil, lerr
			}
			for _, it := range list {
				if it.IsDir {
					if req.Recursive && cur.depth < 4 {
						queue = append(queue, walkNode{p: it.Path, depth: cur.depth + 1})
					}
					continue
				}
				targets = append(targets, it)
				if len(targets) >= 500 {
					break
				}
			}
		}
	}

	out := make([]storage.RapidFileEntry, 0, len(targets))
	baseTrim := strings.TrimRight(path.Clean("/"+strings.TrimPrefix(dirPath, "/")), "/")
	// When exporting a single explicit file without dirPath, export only its basename so import won't recreate the full source tree.
	singleExplicitFile := len(req.Paths) == 1 && strings.TrimSpace(req.DirPath) == "" && len(targets) == 1
	var hashedBytes int64
	hashBudgetExceeded := false
	for _, it := range targets {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		normItPath := path.Clean("/" + strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(it.Path), "\\", "/"), "/"))
		relName := it.Name
		if singleExplicitFile {
			relName = it.Name
		} else if baseTrim != "" && strings.HasPrefix(normItPath, baseTrim+"/") {
			relName = strings.TrimPrefix(normItPath, baseTrim+"/")
		} else if baseTrim == "" {
			if trimmed := strings.TrimPrefix(normItPath, "/"); trimmed != "" {
				relName = trimmed
			}
		}
		rawHash := strings.TrimSpace(it.Hash)
		md5Hex := ""
		gcidHex := ""
		if isHexLen(rawHash, 32) {
			md5Hex = strings.ToLower(rawHash)
		} else if isHexLen(rawHash, 40) {
			gcidHex = strings.ToUpper(rawHash)
		}
		// For local storage (or entries lacking cloud hash), compute MD5 + GCID under bounded concurrency and byte budget.
		if md5Hex == "" && gcidHex == "" && st.DriverType == "local" {
			if rapidExportLocalMaxBytes > 0 && it.SizeByte > 0 && (hashedBytes+it.SizeByte > rapidExportLocalMaxBytes) {
				hashBudgetExceeded = true
				continue
			}
			errHash := func() error {
				select {
				case rapidLocalHashSem <- struct{}{}:
				case <-ctx.Done():
					return ctx.Err()
				}
				defer func() { <-rapidLocalHashSem }()
				rc, sz, oerr := drv.OpenRead(ctx, it.Path)
				if oerr != nil {
					return nil
				}
				defer rc.Close()
				if sz <= 0 {
					sz = it.SizeByte
				}
				if rapidExportLocalMaxBytes > 0 && sz > 0 && (hashedBytes+sz > rapidExportLocalMaxBytes) {
					hashBudgetExceeded = true
					return nil
				}
				m, g, herr := storage.CalculateFileHashesContext(ctx, rc, sz)
				if herr != nil {
					if ctx.Err() != nil {
						return ctx.Err()
					}
					return nil
				}
				hashedBytes += sz
				md5Hex, gcidHex = m, g
				return nil
			}()
			if errHash != nil {
				return nil, errHash
			}
		}
		if md5Hex == "" && gcidHex == "" {
			continue
		}
		out = append(out, storage.RapidFileEntry{
			Path: relName,
			Name: it.Name,
			Size: it.SizeByte,
			MD5:  md5Hex,
			GCID: gcidHex,
		})
	}
	casJSON, err := storage.EncodeRapidCAS(out, st.Name)
	if err != nil {
		return nil, err
	}
	res := map[string]any{
		"count":     len(out),
		"truncated": len(targets) >= 500,
		"entries":   out,
		"casJson":   casJSON,
		"lines":     storage.EncodeRapidLines(out),
	}
	if hashBudgetExceeded {
		res["hashBudgetExceeded"] = true
	}
	return res, nil
}

type rapidUploadLocalReq struct {
	StorageID       string `json:"storageId"`
	SrcStorageID    string `json:"srcStorageId"`
	SrcPath         string `json:"srcPath"`
	DstDirRel       string `json:"dstDirRel"`
	AllowRealUpload bool   `json:"allowRealUpload"`
}

func (s *Server) execStorageRapidUploadLocal(ctx context.Context, req rapidUploadLocalReq) (map[string]any, error) {
	if req.StorageID == "" || req.SrcStorageID == "" || req.SrcPath == "" {
		return nil, fmt.Errorf("storageId、srcStorageId 和 srcPath 不能为空")
	}
	if hasDotDotSegment(req.SrcPath) || hasDotDotSegment(req.DstDirRel) {
		return nil, fmt.Errorf("路径不能包含非法穿越段")
	}
	normSrcPath := path.Clean("/" + strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(req.SrcPath), "\\", "/"), "/"))
	fileName := path.Base(normSrcPath)
	if err := storage.ValidateSafeFilename(fileName); err != nil {
		return nil, fmt.Errorf("源文件名非法：%w", err)
	}
	normDstDir := "/"
	if strings.TrimSpace(req.DstDirRel) != "" {
		normDstDir = path.Clean("/" + strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(req.DstDirRel), "\\", "/"), "/"))
	}
	srcSt, err := s.DB.GetStorage(req.SrcStorageID, true)
	if err != nil {
		return nil, err
	}
	if srcSt.DriverType != "local" {
		return nil, fmt.Errorf("秒传上传仅支持从本地存储读取源文件（当前来源：%s）", srcSt.DriverType)
	}
	srcDrv, err := s.openDriverByID(req.SrcStorageID)
	if err != nil {
		return nil, err
	}
	rc, sz, err := srcDrv.OpenRead(ctx, normSrcPath)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	if sz <= 0 {
		if stInfo, serr := srcDrv.Stat(ctx, normSrcPath); serr == nil && stInfo.SizeByte > 0 {
			sz = stInfo.SizeByte
		}
	}

	select {
	case rapidLocalHashSem <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	md5Hex, gcidHex, err := func() (string, string, error) {
		defer func() { <-rapidLocalHashSem }()
		return storage.CalculateFileHashesContext(ctx, rc, sz)
	}()
	if err != nil {
		return nil, err
	}
	_ = rc.Close()

	dstDrv, err := s.openDriverByID(req.StorageID)
	if err != nil {
		return nil, err
	}
	dstDir := normDstDir
	if rd, ok := dstDrv.(storage.RapidUploadDriver); ok && storage.CapabilitiesOf(dstDrv).CanRapidUpload {
		res, rerr := rd.CheckRapidUpload(ctx, storage.RapidUploadProbe{
			Name:      fileName,
			SizeByte:  sz,
			MD5:       md5Hex,
			GCID:      gcidHex,
			DstDirRel: dstDir,
		})
		if rerr != nil {
			return nil, fmt.Errorf("秒传校验失败：%w", rerr)
		}
		if res.Matched {
			s.invalidateFSListCache(req.StorageID)
			return map[string]any{
				"rapidHit": true,
				"fileId":   res.FileID,
				"md5":      md5Hex,
				"gcid":     gcidHex,
			}, nil
		}
	}
	if !req.AllowRealUpload {
		return map[string]any{
			"rapidHit": false,
			"uploaded": false,
			"md5":      md5Hex,
			"gcid":     gcidHex,
			"message":  "秒传未命中（未开启允许实传，已保护流量）",
		}, nil
	}
	// One-shot real upload override without mutating persisted storage allow_upload config.
	if dstSt, gerr := s.DB.GetStorage(req.StorageID, true); gerr == nil {
		if dstSt.DriverType == "guangya" || dstSt.DriverType == "pan123" || dstSt.DriverType == "pan123_oauth" {
			clone := dstSt
			extraCopy := make(map[string]any, len(dstSt.Config.Extra)+1)
			for k, v := range dstSt.Config.Extra {
				extraCopy[k] = v
			}
			extraCopy["allow_upload"] = true
			clone.Config.Extra = extraCopy
			ovDrv, oerr := storage.OpenDriverWithPersist(clone, s.makeTokenPersistFunc(req.StorageID))
			if oerr != nil {
				return nil, fmt.Errorf("初始化上传通道失败：%w", oerr)
			}
			if closer, ok := ovDrv.(io.Closer); ok {
				defer closer.Close()
			}
			dstDrv = ovDrv
		}
	}
	rc2, sz2, err := srcDrv.OpenRead(ctx, normSrcPath)
	if err != nil {
		return nil, err
	}
	defer rc2.Close()
	if sz2 <= 0 {
		sz2 = sz
	}
	ent, err := dstDrv.WriteStream(ctx, path.Clean(dstDir+"/"+fileName), sz2, rc2, true)
	if err != nil {
		return nil, err
	}
	s.invalidateFSListCache(req.StorageID)
	return map[string]any{
		"rapidHit": false,
		"uploaded": true,
		"entry":    ent,
		"md5":      md5Hex,
		"gcid":     gcidHex,
	}, nil
}

func (s *Server) handleStorageRapidImport(w http.ResponseWriter, r *http.Request, storageID string) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req rapidImportReq
	if !decodeJSON(w, r, &req) {
		return
	}
	req.StorageID = storageID
	res, err := s.execStorageRapidImport(r.Context(), req)
	if err == nil {
		_, _ = s.DB.RecordAuditAndUndo("我", "human", "秒传导入", fmt.Sprintf("秒传导入完成：命中 %d / 跳过 %d / 未命中 %d", res["matched"], res["skipped"], res["missed"]), "storage.rapid_import", nil)
	}
	writeResult(w, res, err)
}

func (s *Server) handleStorageRapidExport(w http.ResponseWriter, r *http.Request, storageID string) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req rapidExportReq
	if !decodeJSON(w, r, &req) {
		return
	}
	req.StorageID = storageID
	res, err := s.execStorageRapidExport(r.Context(), req)
	writeResult(w, res, err)
}

func (s *Server) handleStorageRapidUploadLocal(w http.ResponseWriter, r *http.Request, storageID string) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req rapidUploadLocalReq
	if !decodeJSON(w, r, &req) {
		return
	}
	req.StorageID = storageID
	res, err := s.execStorageRapidUploadLocal(r.Context(), req)
	if err == nil {
		_, _ = s.DB.RecordAuditAndUndo("我", "human", "秒传上传", "从本地推送文件到「"+storageID+"」", "storage.rapid_upload_local", nil)
	}
	writeResult(w, res, err)
}
