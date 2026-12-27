package api

import (
	"context"
	"crypto/hmac"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/engine"
	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

// WebhookDispatcher handles delay and per-(task, subpath) debounce scheduling
// matching SmartStrm v0.5.1 (MoviePilot defaults to 2s debounce).
type WebhookDispatcher struct {
	mu     sync.Mutex
	timers map[string]*time.Timer
	runner *engine.Runner
}

func NewWebhookDispatcher(runner *engine.Runner) *WebhookDispatcher {
	return &WebhookDispatcher{
		timers: make(map[string]*time.Timer),
		runner: runner,
	}
}

func (d *WebhookDispatcher) Schedule(pipelineID, triggerSource, subpath string, delaySec, debounceSec int, overrides *engine.RunOverrides) {
	wait := delaySec
	if debounceSec > wait {
		wait = debounceSec
	}
	if wait <= 0 {
		_, _ = d.runner.RunWithOverrides(context.Background(), pipelineID, triggerSource, subpath, false, false, overrides)
		return
	}
	key := pipelineID + "|" + subpath
	d.mu.Lock()
	if old, ok := d.timers[key]; ok {
		old.Stop()
	}
	d.timers[key] = time.AfterFunc(time.Duration(wait)*time.Second, func() {
		d.mu.Lock()
		delete(d.timers, key)
		d.mu.Unlock()
		_, _ = d.runner.RunWithOverrides(context.Background(), pipelineID, triggerSource, subpath, false, false, overrides)
	})
	d.mu.Unlock()
}

// WebhookPayload unifies QAS, CloudSaver, web_save, CloudDrive2, MoviePilot, Emby delete and a_task.
type WebhookPayload struct {
	Event         string `json:"event"`
	EventName     string `json:"event_name"`
	EventCategory string `json:"event_category"`
	StrmTask      string `json:"strmtask"`
	SavePath      string `json:"savepath"`
	XListPathFix  string `json:"xlist_path_fix"`
	Delay         int    `json:"delay"`
	Debounce      int    `json:"debounce"`
	PipelineID    string `json:"pipelineId"`
	Subpath       string `json:"subpath"`
	DriveType     string `json:"drive_type"`

	// Emby notification format
	Item struct {
		Path string `json:"Path"`
		Type string `json:"Type"`
		Name string `json:"Name"`
	} `json:"Item"`

	// MoviePilot format
	Data json.RawMessage `json:"data"`

	// SmartStrm developer a_task format
	Task struct {
		Name           string                    `json:"name"`
		StoragePath    string                    `json:"storage_path"`
		DirTimeCheck   *bool                     `json:"dir_time_check"`
		Incremental    *bool                     `json:"incremental"`
		KeepLocalAsset *bool                     `json:"keep_local_asset"`
		Plugins        map[string]map[string]any `json:"plugins"`
	} `json:"task"`
	Strm struct {
		MediaExt  []string `json:"media_ext"`
		URLEncode *bool    `json:"url_encode"`
		MediaSize *int     `json:"media_size"`
		CopyExt   []string `json:"copy_ext"`
	} `json:"strm"`
}

func applyXListFix(savePath, fix string) string {
	savePath = strings.TrimSpace(savePath)
	fix = strings.TrimSpace(fix)
	if savePath == "" || fix == "" || !strings.Contains(fix, ":") {
		return savePath
	}
	parts := strings.SplitN(fix, ":", 2)
	from := strings.TrimRight(parts[0], "/")
	to := strings.TrimRight(parts[1], "/")
	if to == "" {
		to = "/"
	}
	if from == "" {
		return to + "/" + strings.TrimPrefix(savePath, "/")
	}
	if strings.HasPrefix(savePath, from) {
		replaced := to + strings.TrimPrefix(savePath, from)
		for strings.Contains(replaced, "//") {
			replaced = strings.ReplaceAll(replaced, "//", "/")
		}
		return replaced
	}
	res := to + "/" + strings.TrimPrefix(savePath, "/")
	for strings.Contains(res, "//") {
		res = strings.ReplaceAll(res, "//", "/")
	}
	return res
}

func relativeSubpath(taskSrcPath, incomingPath string) (string, bool) {
	src := strings.TrimSuffix(strings.ReplaceAll(strings.TrimSpace(taskSrcPath), "\\", "/"), "/")
	inc := strings.ReplaceAll(strings.TrimSpace(incomingPath), "\\", "/")
	if inc == "" {
		return "", true
	}
	if src == "" || src == "/" {
		return strings.TrimPrefix(inc, "/"), true
	}
	if inc == src {
		return "", true
	}
	if strings.HasPrefix(inc, src+"/") {
		return strings.TrimPrefix(inc, src+"/"), true
	}
	return "", false
}

func (s *Server) matchPipelineByNameOrID(nameOrID string) (store.Pipeline, bool) {
	q := strings.TrimSpace(nameOrID)
	if q == "" {
		return store.Pipeline{}, false
	}
	list, err := s.DB.ListPipelines()
	if err != nil {
		return store.Pipeline{}, false
	}
	for _, p := range list {
		if p.ID == q || strings.EqualFold(p.Name, q) {
			return p, true
		}
	}
	return store.Pipeline{}, false
}

func (s *Server) handleWebhook(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	sys, _ := s.DB.GetSystemSettings()
	rest := strings.TrimPrefix(r.URL.Path, "/webhook/")
	parts := strings.Split(rest, "/")
	if sys.WebhookToken == "" || len(parts) == 0 || !hmac.Equal([]byte(parts[0]), []byte(sys.WebhookToken)) {
		http.Error(w, "invalid webhook token", http.StatusForbidden)
		return
	}

	var p WebhookPayload
	if err := readJSON(r, &p); err != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid webhook JSON"})
		return
	}

	subEndpoint := ""
	if len(parts) > 1 {
		subEndpoint = strings.ToLower(strings.TrimSpace(parts[1]))
	}
	result := s.processWebhookPayload(r.Context(), sys, subEndpoint, p, false)
	writeJSON(w, 200, result)
}

func (s *Server) processWebhookPayload(ctx context.Context, sys store.SystemSettings, subEndpoint string, p WebhookPayload, dryRun bool) map[string]any {
	event := strings.ToLower(strings.TrimSpace(p.Event))
	if event == "" {
		event = strings.ToLower(strings.TrimSpace(p.EventName))
	}

	// 1. Direct pipelineId trigger
	if p.PipelineID != "" {
		if !dryRun {
			s.WebhookDisp.Schedule(p.PipelineID, "webhook", p.Subpath, p.Delay, p.Debounce, nil)
		}
		return map[string]any{"accepted": true, "adapter": "direct", "matched": []string{p.PipelineID}, "subpath": p.Subpath}
	}

	// 2. SmartStrm developer interface: a_task
	if event == "a_task" && p.Task.Name != "" {
		pl, ok := s.matchPipelineByNameOrID(p.Task.Name)
		if !ok {
			return map[string]any{"accepted": false, "adapter": "a_task", "error": "未找到任务：" + p.Task.Name}
		}
		sub := ""
		if p.Task.StoragePath != "" {
			if rel, ok := relativeSubpath(pl.SrcPath, p.Task.StoragePath); ok {
				sub = rel
			}
		}
		ov := &engine.RunOverrides{
			DirTimeCheck:   p.Task.DirTimeCheck,
			Incremental:    p.Task.Incremental,
			KeepLocalAsset: p.Task.KeepLocalAsset,
			Plugins:        p.Task.Plugins,
			MediaExts:      p.Strm.MediaExt,
			CopyExts:       p.Strm.CopyExt,
			URLEncode:      p.Strm.URLEncode,
			MediaSizeMB:    p.Strm.MediaSize,
		}
		if !dryRun {
			s.WebhookDisp.Schedule(pl.ID, "webhook:a_task", sub, p.Delay, p.Debounce, ov)
		}
		_, _ = s.DB.AppendLog("", pl.ID, "Webhook", "info", fmt.Sprintf("收到 a_task 回调触发「%s」（子目录：%s）", pl.Name, sub))
		return map[string]any{"accepted": true, "adapter": "a_task", "matched": []string{pl.Name}, "subpath": sub}
	}

	// 3. Quark-Auto-Save (qas_strm) / CloudSaver (cs_strm)
	if event == "qas_strm" || event == "cs_strm" || p.StrmTask != "" {
		names := strings.Split(p.StrmTask, ",")
		fixedPath := applyXListFix(p.SavePath, p.XListPathFix)
		matched := make([]string, 0)
		for _, nm := range names {
			pl, ok := s.matchPipelineByNameOrID(nm)
			if !ok {
				continue
			}
			matched = append(matched, pl.Name)
			sub := ""
			if fixedPath != "" {
				if rel, ok := relativeSubpath(pl.SrcPath, fixedPath); ok {
					sub = rel
				}
			}
			if !dryRun {
				// Force OpenList refresh before running task so newly saved files appear immediately.
				if st, err := s.DB.GetStorage(pl.SrcStorage, true); err == nil && st.DriverType == "openlist" {
					ol := storage.NewOpenListDriver(st.Config)
					targetDir := pl.SrcPath
					if sub != "" {
						targetDir = filepath.ToSlash(filepath.Join(pl.SrcPath, sub))
					}
					_ = ol.RefreshDir(ctx, targetDir)
				}
				delay := p.Delay
				if delay == 0 {
					delay = sys.WebhookDelaySec
				}
				debounce := p.Debounce
				if debounce == 0 {
					debounce = sys.WebhookDebounceSec
				}
				s.WebhookDisp.Schedule(pl.ID, "webhook:"+event, sub, delay, debounce, nil)
			}
		}
		_, _ = s.DB.AppendLog("", "", "Webhook", "info", fmt.Sprintf("收到 %s 回调，匹配任务：%v（路径：%s）", event, matched, fixedPath))
		return map[string]any{"accepted": len(matched) > 0, "adapter": event, "matched": matched, "resolvedPath": fixedPath}
	}

	// 4. Web userscript save (web_save)
	if event == "web_save" {
		matched := make([]string, 0)
		pipelines, _ := s.DB.ListPipelines()
		for _, pl := range pipelines {
			if !pl.Enabled {
				continue
			}
			if p.DriveType != "" {
				if st, err := s.DB.GetStorage(pl.SrcStorage, false); err == nil && !strings.Contains(st.DriverType, p.DriveType) {
					continue
				}
			}
			if rel, ok := relativeSubpath(pl.SrcPath, p.SavePath); ok {
				matched = append(matched, pl.Name)
				if !dryRun {
					s.WebhookDisp.Schedule(pl.ID, "webhook:web_save", rel, p.Delay, sys.WebhookDebounceSec, nil)
				}
			}
		}
		return map[string]any{"accepted": len(matched) > 0, "adapter": "web_save", "matched": matched, "savepath": p.SavePath}
	}

	// 5. CloudDrive2 /file_notify
	if subEndpoint == "file_notify" || strings.Contains(strings.ToLower(p.EventCategory), "file") {
		var items []struct {
			Action          string `json:"action"`
			IsDir           string `json:"is_dir"`
			SourceFile      string `json:"source_file"`
			DestinationFile string `json:"destination_file"`
		}
		_ = json.Unmarshal(p.Data, &items)
		matched := make([]string, 0)
		pipelines, _ := s.DB.ListPipelines()
		for _, it := range items {
			candidate := it.DestinationFile
			if candidate == "" {
				candidate = it.SourceFile
			}
			mappedPath := mapWithMappings(candidate, sys.Cd2Mappings)
			for _, pl := range pipelines {
				if !pl.Enabled {
					continue
				}
				if rel, ok := relativeSubpath(pl.SrcPath, mappedPath); ok {
					matched = append(matched, pl.Name)
					if !dryRun {
						s.WebhookDisp.Schedule(pl.ID, "webhook:cd2", rel, p.Delay, sys.WebhookDebounceSec, nil)
					}
				}
			}
		}
		_, _ = s.DB.AppendLog("", "", "Webhook", "info", fmt.Sprintf("收到 CloudDrive2 文件变更通知，匹配任务：%v", matched))
		return map[string]any{"accepted": true, "adapter": "clouddrive2", "matched": matched}
	}

	// 6. Emby delete sync
	if (event == "library.deleted" || strings.Contains(event, "delete")) && p.Item.Path != "" {
		if !sys.EmbyDeleteSync {
			return map[string]any{"accepted": false, "adapter": "emby_delete", "reason": "Emby 删除同步未启用"}
		}
		prefix := strings.TrimSuffix(sys.EmbyStrmPrefix, "/")
		if prefix == "" {
			prefix = "/strm"
		}
		itemPath := strings.ReplaceAll(p.Item.Path, "\\", "/")
		if !strings.HasPrefix(itemPath, prefix) {
			return map[string]any{"accepted": false, "adapter": "emby_delete", "reason": "路径不在配置的 strm_in_emby 前缀内"}
		}
		relFromStrm := strings.TrimPrefix(strings.TrimPrefix(itemPath, prefix), "/")
		pipelines, _ := s.DB.ListPipelines()
		deletedTargets := make([]string, 0)
		for _, pl := range pipelines {
			if !strings.HasPrefix("/"+relFromStrm, "/"+strings.Trim(pl.DstPath, "/")) && !strings.EqualFold(strings.Split(relFromStrm, "/")[0], pl.Name) {
				continue
			}
			remoteRel := strings.TrimSuffix(filepath.ToSlash(filepath.Join(pl.SrcPath, strings.TrimPrefix(relFromStrm, strings.Trim(pl.DstPath, "/")))), ".strm")
			deletedTargets = append(deletedTargets, pl.Name+":"+remoteRel)
			if !dryRun {
				if st, err := s.DB.GetStorage(pl.SrcStorage, true); err == nil && !storage.IsReadOnlyDriver(st.DriverType) {
					if drv, err := storage.OpenDriver(st); err == nil {
						_ = drv.Remove(ctx, []string{remoteRel})
						// SmartStrm v0.4.15: if movie local parent folder was deleted/empty, clean remote parent too.
						if strings.EqualFold(p.Item.Type, "Movie") {
							parentLocal := filepath.Dir(p.Item.Path)
							if entries, err := os.ReadDir(parentLocal); err != nil || len(entries) == 0 {
								_ = drv.Remove(ctx, []string{filepath.ToSlash(filepath.Dir(remoteRel))})
							}
						}
					}
				}
			}
		}
		_, _ = s.DB.AppendLog("", "", "Webhook", "warn", fmt.Sprintf("Emby 删除同步处理：%v", deletedTargets))
		return map[string]any{"accepted": true, "adapter": "emby_delete", "deletedTargets": deletedTargets, "dryRun": dryRun}
	}

	// 7. MoviePilot transfer complete (defaults to 2s debounce per SmartStrm v0.5.1)
	if len(p.Data) > 0 {
		var mp struct {
			TransferInfo struct {
				TargetDirItem struct {
					Path string `json:"path"`
				} `json:"target_diritem"`
				TargetPath string `json:"target_path"`
			} `json:"transferinfo"`
		}
		if err := json.Unmarshal(p.Data, &mp); err == nil {
			target := mp.TransferInfo.TargetDirItem.Path
			if target == "" {
				target = mp.TransferInfo.TargetPath
			}
			if target != "" {
				mapped := mapWithMappings(target, sys.MpMappings)
				debounce := p.Debounce
				if debounce <= 0 {
					debounce = 2
				}
				matched := make([]string, 0)
				pipelines, _ := s.DB.ListPipelines()
				for _, pl := range pipelines {
					if !pl.Enabled {
						continue
					}
					if rel, ok := relativeSubpath(pl.SrcPath, mapped); ok {
						matched = append(matched, pl.Name)
						if !dryRun {
							s.WebhookDisp.Schedule(pl.ID, "webhook:moviepilot", rel, p.Delay, debounce, nil)
						}
					}
				}
				_, _ = s.DB.AppendLog("", "", "Webhook", "info", fmt.Sprintf("收到 MoviePilot 整理完成通知，匹配任务：%v（防抖 %ds）", matched, debounce))
				return map[string]any{"accepted": true, "adapter": "moviepilot", "matched": matched, "mappedPath": mapped, "debounce": debounce}
			}
		}
	}

	_, _ = s.DB.AppendLog("", "", "Webhook", "info", "收到通用回调通知："+event)
	return map[string]any{"accepted": true, "adapter": "generic", "event": event}
}

func mapWithMappings(rawPath string, mappings []store.PathMapping) string {
	norm := strings.ReplaceAll(strings.TrimSpace(rawPath), "\\", "/")
	for _, m := range mappings {
		sp := strings.TrimSuffix(strings.ReplaceAll(strings.TrimSpace(m.ServerPrefix), "\\", "/"), "/")
		if sp != "" && strings.HasPrefix(norm, sp) {
			tp := strings.TrimSuffix(strings.ReplaceAll(strings.TrimSpace(m.StoragePrefix), "\\", "/"), "/")
			return tp + strings.TrimPrefix(norm, sp)
		}
	}
	return norm
}

func (s *Server) handleWebhookTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(405)
		return
	}
	var p WebhookPayload
	if err := readJSON(r, &p); err != nil {
		writeJSON(w, 400, map[string]string{"error": "JSON 格式错误：" + err.Error()})
		return
	}
	sys, _ := s.DB.GetSystemSettings()
	res := s.processWebhookPayload(r.Context(), sys, "", p, true)
	res["dryRun"] = true
	writeJSON(w, 200, res)
}

func (s *Server) handleUserscript(w http.ResponseWriter, r *http.Request) {
	sys, _ := s.DB.GetSystemSettings()
	mw, _ := s.DB.GetMediaWarpSettings()
	base := strings.TrimRight(mw.BaseURL, "/")
	if base == "" {
		base = "http://" + r.Host
	}
	whURL := base + "/webhook/" + sys.WebhookToken
	script := fmt.Sprintf(`// ==UserScript==
// @name         Cirro 助手 - 网盘转存自动触发任务
// @namespace    https://github.com/XziXmn/CloudGather
// @version      2.0.0
// @description  在夸克/115/天翼网页端转存成功后自动推送 web_save 回调至 Cirro
// @match        *://pan.quark.cn/*
// @match        *://115.com/*
// @match        *://cloud.189.cn/*
// @grant        GM_xmlhttpRequest
// @grant        GM_getValue
// @grant        GM_setValue
// @grant        GM_registerMenuCommand
// ==/UserScript==

(function() {
  'use strict';
  const DEFAULT_WEBHOOK = %q;
  function getWebhook() { return GM_getValue('cirro_webhook', DEFAULT_WEBHOOK); }
  GM_registerMenuCommand('设置 Cirro Webhook 地址', () => {
    const val = prompt('请输入 Cirro Webhook 地址：', getWebhook());
    if (val) GM_setValue('cirro_webhook', val.trim());
  });
  window.cirroNotifySave = function(driveType, savePath) {
    GM_xmlhttpRequest({
      method: 'POST',
      url: getWebhook(),
      headers: { 'Content-Type': 'application/json' },
      data: JSON.stringify({ event: 'web_save', drive_type: driveType, savepath: savePath }),
      onload: () => console.log('[Cirro] 已触发任务更新：', savePath)
    });
  };
})();
`, whURL)
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="cirro-autosave-helper.user.js"`)
	_, _ = w.Write([]byte(script))
}
