package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"strings"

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
			if err := s.execStorageOfflineDelete(ctx, in); err != nil {
				return nil, err
			}
			_, _ = s.DB.RecordAuditAndUndo(p.Name, p.Kind, "云盘离线", fmt.Sprintf("删除了 %d 条离线任务", len(in.TaskIDs)), "storage.offline_delete", nil)
			return map[string]any{"ok": true, "deleted": len(in.TaskIDs)}, nil
		},
	})

	s.Bus.Register(bus.Operation{
		ID: "storage.rapid_import", Domain: "storage", Summary: "解析 .cas / 123FastLink / 哈希清单并零流量批量秒传到目标网盘目录", Perm: bus.PermRun,
		InputSchema: json.RawMessage(`{"type":"object","required":["storageId","dstDirRel","manifest"],"properties":{"storageId":{"type":"string"},"dstDirRel":{"type":"string"},"manifest":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in rapidImportReq
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			res, err := s.execStorageRapidImport(ctx, in)
			if err == nil {
				_, _ = s.DB.RecordAuditAndUndo(p.Name, p.Kind, "秒传导入", fmt.Sprintf("秒传导入完成：命中 %d / 未命中 %d", res["matched"], res["missed"]), "storage.rapid_import", nil)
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
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var in struct {
		Username  string            `json:"username"`
		Password  string            `json:"password"`
		StorageID string            `json:"storageId"`
		Extra     map[string]string `json:"extra"`
	}
	if err := readJSON(r, &in); err != nil {
		writeResult(w, nil, err)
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
		if cur, gerr := s.DB.GetStorage(in.StorageID, true); gerr == nil {
			extraPatch := make(map[string]any, len(res.Extra))
			for k, v := range res.Extra {
				extraPatch[k] = v
			}
			_ = s.DB.PatchStorageTokens(cur.ID, in.Username, in.Password, res.Token, "", extraPatch)
			storage.InvalidateSharedDriver(cur.ID)
			if s.MediaWarp != nil {
				s.MediaWarp.InvalidateStorage(cur.ID)
			}
			_ = s.DB.UpdateStorageHealth(cur.ID, "online", 0, "")
			_, _, _ = s.refreshStorageQuota(r.Context(), cur.ID)
			_, _ = s.DB.RecordAuditAndUndo("我", "human", "存储连接", "通过密码重新登录了「"+cur.Name+"」", "storage.reauth", nil)
		}
	}
	writeJSON(w, 200, res)
}

func (s *Server) handleAuthGuangyaSMSSend(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var in struct {
		Phone string            `json:"phone"`
		Extra map[string]string `json:"extra"`
	}
	if err := readJSON(r, &in); err != nil {
		writeResult(w, nil, err)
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
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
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
	if err := readJSON(r, &in); err != nil {
		writeResult(w, nil, err)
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
		if cur, gerr := s.DB.GetStorage(in.StorageID, true); gerr == nil {
			extraPatch := make(map[string]any, len(res.Extra))
			for k, v := range res.Extra {
				extraPatch[k] = v
			}
			_ = s.DB.PatchStorageTokens(cur.ID, "", "", res.Token, "", extraPatch)
			storage.InvalidateSharedDriver(cur.ID)
			if s.MediaWarp != nil {
				s.MediaWarp.InvalidateStorage(cur.ID)
			}
			_ = s.DB.UpdateStorageHealth(cur.ID, "online", 0, "")
			_, _, _ = s.refreshStorageQuota(r.Context(), cur.ID)
			_, _ = s.DB.RecordAuditAndUndo("我", "human", "存储连接", "通过短信验证码重新登录了「"+cur.Name+"」", "storage.reauth", nil)
		}
	}
	writeJSON(w, 200, res)
}

/* ---------------- Offline Resolve & Delete ---------------- */

func (s *Server) execStorageOfflineResolve(ctx context.Context, storageID, rawURL string) (storage.OfflineResolveResult, error) {
	if strings.TrimSpace(storageID) == "" || strings.TrimSpace(rawURL) == "" {
		return storage.OfflineResolveResult{}, fmt.Errorf("storageId 和 url 不能为空")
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

func (s *Server) execStorageOfflineDelete(ctx context.Context, req offlineDeleteReq) error {
	if strings.TrimSpace(req.StorageID) == "" || len(req.TaskIDs) == 0 {
		return fmt.Errorf("storageId 和 taskIds 不能为空")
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
		return fmt.Errorf("taskIds 不能为空")
	}
	if len(dedup) > 500 {
		return fmt.Errorf("单次批量删除离线任务最多支持 500 项（当前 %d 项）", len(dedup))
	}
	drv, err := s.openDriverByID(req.StorageID)
	if err != nil {
		return err
	}
	od, ok := drv.(storage.OfflineDriver)
	if !ok || !storage.CapabilitiesOf(drv).CanOffline {
		return storage.ErrNotSupported
	}
	return od.DeleteOfflineTask(ctx, dedup, req.DeleteFiles)
}

func (s *Server) handleStorageOfflineResolve(w http.ResponseWriter, r *http.Request, storageID string) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var in struct {
		URL string `json:"url"`
	}
	if err := readJSON(r, &in); err != nil {
		writeResult(w, nil, err)
		return
	}
	res, err := s.execStorageOfflineResolve(r.Context(), storageID, in.URL)
	writeResult(w, res, err)
}

func (s *Server) handleStorageOfflineDelete(w http.ResponseWriter, r *http.Request, storageID string) {
	var in offlineDeleteReq
	if err := readJSON(r, &in); err != nil {
		writeResult(w, nil, err)
		return
	}
	in.StorageID = storageID
	if err := s.execStorageOfflineDelete(r.Context(), in); err != nil {
		writeResult(w, nil, err)
		return
	}
	_, _ = s.DB.RecordAuditAndUndo("我", "human", "云盘离线", fmt.Sprintf("删除了 %d 条离线任务", len(in.TaskIDs)), "storage.offline_delete", nil)
	writeJSON(w, 200, map[string]any{"ok": true, "deleted": len(in.TaskIDs)})
}

/* ---------------- Rapid Upload Import / Export / Local ---------------- */

type rapidImportReq struct {
	StorageID string `json:"storageId"`
	DstDirRel string `json:"dstDirRel"`
	Manifest  string `json:"manifest"`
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

	type itemResult struct {
		Name    string `json:"name"`
		DstDir  string `json:"dstDir"`
		Matched bool   `json:"matched"`
		FileID  string `json:"fileId,omitempty"`
		Error   string `json:"error,omitempty"`
	}
	results := make([]itemResult, 0, len(entries))
	matched := 0
	missed := 0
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
		res, rerr := rd.CheckRapidUpload(ctx, storage.RapidUploadProbe{
			Name:      safeName,
			SizeByte:  e.Size,
			MD5:       e.MD5,
			GCID:      e.GCID,
			SHA1:      e.SHA1,
			DstDirRel: dstDir,
		})
		ir := itemResult{Name: e.Name, DstDir: dstDir, Matched: res.Matched, FileID: res.FileID}
		if rerr != nil {
			ir.Error = engine.SanitizeErrForLog(rerr)
			missed++
		} else if res.Matched {
			matched++
		} else {
			missed++
		}
		results = append(results, ir)
	}
	return map[string]any{
		"total":   len(entries),
		"matched": matched,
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
	rapidLocalHashSem        = make(chan struct{}, 2)
	rapidExportLocalMaxBytes int64 = 8 << 30
)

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
			for len(queue) > 0 && len(targets) < 500 {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				cur := queue[0]
				queue = queue[1:]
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
		for len(queue) > 0 && len(targets) < 500 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			cur := queue[0]
			queue = queue[1:]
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
	var hashedBytes int64
	hashBudgetExceeded := false
	for _, it := range targets {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		normItPath := path.Clean("/" + strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(it.Path), "\\", "/"), "/"))
		relName := it.Name
		if baseTrim != "" && strings.HasPrefix(normItPath, baseTrim+"/") {
			relName = strings.TrimPrefix(normItPath, baseTrim+"/")
		} else if baseTrim == "" {
			if trimmed := strings.TrimPrefix(normItPath, "/"); trimmed != "" {
				relName = trimmed
			}
		}
		md5Hex := strings.ToLower(strings.TrimSpace(it.Hash))
		gcidHex := ""
		// For local storage (or entries lacking cloud hash), compute MD5 + GCID under bounded concurrency and byte budget.
		if md5Hex == "" && st.DriverType == "local" {
			if rapidExportLocalMaxBytes > 0 && it.SizeByte > 0 && (hashedBytes+it.SizeByte > rapidExportLocalMaxBytes) {
				hashBudgetExceeded = true
				continue
			}
			select {
			case rapidLocalHashSem <- struct{}{}:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			rc, sz, oerr := drv.OpenRead(ctx, it.Path)
			if oerr == nil {
				if sz <= 0 {
					sz = it.SizeByte
				}
				if rapidExportLocalMaxBytes > 0 && sz > 0 && (hashedBytes+sz > rapidExportLocalMaxBytes) {
					_ = rc.Close()
					<-rapidLocalHashSem
					hashBudgetExceeded = true
					continue
				}
				m, g, herr := storage.CalculateFileHashesContext(ctx, rc, sz)
				_ = rc.Close()
				<-rapidLocalHashSem
				if herr != nil {
					if ctx.Err() != nil {
						return nil, ctx.Err()
					}
				} else {
					hashedBytes += sz
					md5Hex, gcidHex = m, g
				}
			} else {
				<-rapidLocalHashSem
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
		"count":   len(out),
		"entries": out,
		"casJson": casJSON,
		"lines":   storage.EncodeRapidLines(out),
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
	md5Hex, gcidHex, err := storage.CalculateFileHashesContext(ctx, rc, sz)
	<-rapidLocalHashSem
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
		if rerr == nil && res.Matched {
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
			if ovDrv, oerr := storage.OpenDriverWithPersist(clone, s.makeTokenPersistFunc(req.StorageID)); oerr == nil {
				dstDrv = ovDrv
			}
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
	return map[string]any{
		"rapidHit": false,
		"uploaded": true,
		"entry":    ent,
		"md5":      md5Hex,
		"gcid":     gcidHex,
	}, nil
}

func (s *Server) handleStorageRapidImport(w http.ResponseWriter, r *http.Request, storageID string) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req rapidImportReq
	if err := readJSON(r, &req); err != nil {
		writeResult(w, nil, err)
		return
	}
	req.StorageID = storageID
	res, err := s.execStorageRapidImport(r.Context(), req)
	if err == nil {
		_, _ = s.DB.RecordAuditAndUndo("我", "human", "秒传导入", fmt.Sprintf("秒传导入完成：命中 %d / 未命中 %d", res["matched"], res["missed"]), "storage.rapid_import", nil)
	}
	writeResult(w, res, err)
}

func (s *Server) handleStorageRapidExport(w http.ResponseWriter, r *http.Request, storageID string) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req rapidExportReq
	if err := readJSON(r, &req); err != nil {
		writeResult(w, nil, err)
		return
	}
	req.StorageID = storageID
	res, err := s.execStorageRapidExport(r.Context(), req)
	writeResult(w, res, err)
}

func (s *Server) handleStorageRapidUploadLocal(w http.ResponseWriter, r *http.Request, storageID string) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req rapidUploadLocalReq
	if err := readJSON(r, &req); err != nil {
		writeResult(w, nil, err)
		return
	}
	req.StorageID = storageID
	res, err := s.execStorageRapidUploadLocal(r.Context(), req)
	if err == nil {
		_, _ = s.DB.RecordAuditAndUndo("我", "human", "秒传上传", "从本地推送文件到「"+storageID+"」", "storage.rapid_upload_local", nil)
	}
	writeResult(w, res, err)
}
