package api

import (
	"context"
	"crypto/hmac"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/engine"
	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

const (
	maxPendingWebhookTimers      = 1024
	maxQASBatchTasks             = 16
	maxCD2WebhookItems           = 128
	maxWebhookRefreshConcurrency = 8
	maxWebhookSyncConcurrency    = 32
	webhookAuthFailWindow        = time.Minute
	webhookAuthFailMax           = 20
	webhookAuthFailMaxIPs        = 1024
)

// WebhookDispatcher handles delay and per-(task, subpath) debounce scheduling
// matching SmartStrm v0.5.1 (MoviePilot defaults to 2s debounce).
type WebhookDispatcher struct {
	mu         sync.Mutex
	stopped    bool
	paused     bool
	timers     map[string]*time.Timer
	refreshSem chan struct{}
	syncSem    chan struct{}
	runner     *engine.Runner
	db         *store.DB
	baseCtx    context.Context
	baseCancel context.CancelFunc
	wg         sync.WaitGroup
}

func NewWebhookDispatcher(runner *engine.Runner) *WebhookDispatcher {
	ctx, cancel := context.WithCancel(context.Background())
	return &WebhookDispatcher{
		timers:     make(map[string]*time.Timer),
		refreshSem: make(chan struct{}, maxWebhookRefreshConcurrency),
		syncSem:    make(chan struct{}, maxWebhookSyncConcurrency),
		runner:     runner,
		baseCtx:    ctx,
		baseCancel: cancel,
	}
}

func (d *WebhookDispatcher) SetDB(db *store.DB) {
	d.mu.Lock()
	d.db = db
	d.mu.Unlock()
}

// CancelPipeline stops and discards all pending delayed/debounced timers for pipelineID.
func (d *WebhookDispatcher) CancelPipeline(pipelineID string) int {
	if strings.TrimSpace(pipelineID) == "" {
		return 0
	}
	prefix := pipelineID + "|"
	cancelled := 0
	d.mu.Lock()
	for k, t := range d.timers {
		if strings.HasPrefix(k, prefix) {
			t.Stop()
			delete(d.timers, k)
			cancelled++
		}
	}
	d.mu.Unlock()
	return cancelled
}

// IsStopped reports whether the dispatcher is shutting down.
func (d *WebhookDispatcher) IsStopped() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.stopped
}

// SubmitRefresh runs a bounded, shutdown-tracked asynchronous directory refresh task.
func (d *WebhookDispatcher) SubmitRefresh(fn func(ctx context.Context)) bool {
	if fn == nil {
		return false
	}
	d.mu.Lock()
	if d.stopped || d.paused {
		d.mu.Unlock()
		return false
	}
	select {
	case d.refreshSem <- struct{}{}:
	default:
		d.mu.Unlock()
		return false
	}
	ctx := d.baseCtx
	d.wg.Add(1)
	d.mu.Unlock()
	go func() {
		defer d.wg.Done()
		defer func() { <-d.refreshSem }()
		rCtx, rCancel := context.WithTimeout(ctx, 5*time.Second)
		defer rCancel()
		fn(rCtx)
	}()
	return true
}

func (d *WebhookDispatcher) drainWG(timeout time.Duration, label string) {
	done := make(chan struct{})
	go func() {
		d.wg.Wait()
		close(done)
	}()
	t := time.NewTimer(timeout)
	defer t.Stop()
	select {
	case <-done:
	case <-t.C:
		if label != "" {
			log.Printf("[webhook] %s 等待在途 Webhook 排空超时（%s），保持暂停状态", label, timeout)
		}
	}
}

// PauseAndReset cancels pending timers, interrupts in-flight refresh callbacks,
// and keeps paused=true until Resume() is called.
func (d *WebhookDispatcher) PauseAndReset() {
	d.mu.Lock()
	if d.stopped {
		d.mu.Unlock()
		return
	}
	d.paused = true
	d.baseCancel()
	dropped := len(d.timers)
	for k, t := range d.timers {
		t.Stop()
		delete(d.timers, k)
	}
	d.mu.Unlock()
	if dropped > 0 {
		log.Printf("[webhook] PauseAndReset 丢弃 %d 个待调度 Webhook 定时任务", dropped)
	}
	d.drainWG(2*time.Second, "PauseAndReset")
}

// Resume restarts webhook intake after PauseAndReset.
func (d *WebhookDispatcher) Resume() {
	d.mu.Lock()
	if !d.stopped {
		d.baseCtx, d.baseCancel = context.WithCancel(context.Background())
		d.paused = false
	}
	d.mu.Unlock()
}

// ResetPending cancels all pending delayed/debounced timers and immediately resumes.
func (d *WebhookDispatcher) ResetPending() {
	d.PauseAndReset()
	d.Resume()
}

// Stop cancels all pending debounced/delayed webhook triggers cleanly before DB shutdown.
func (d *WebhookDispatcher) Stop() {
	d.mu.Lock()
	d.stopped = true
	d.baseCancel()
	dropped := len(d.timers)
	for k, t := range d.timers {
		t.Stop()
		delete(d.timers, k)
	}
	d.mu.Unlock()
	if dropped > 0 {
		log.Printf("[webhook] Stop 丢弃 %d 个待调度 Webhook 定时任务", dropped)
	}
	d.drainWG(3*time.Second, "")
}

func (d *WebhookDispatcher) Schedule(pipelineID, triggerSource, subpath string, delaySec, debounceSec int, overrides *engine.RunOverrides) bool {
	wait := delaySec
	if debounceSec > wait {
		wait = debounceSec
	}
	normSub := ""
	if strings.TrimSpace(subpath) != "" {
		normSub = strings.Trim(path.Clean("/"+strings.ReplaceAll(subpath, "\\", "/")), "/")
		if normSub == "." {
			normSub = ""
		}
		if len(normSub) > 1024 {
			log.Printf("[webhook] 拒绝超长 subpath 入队（len=%d）", len(normSub))
			return false
		}
	}
	if wait <= 0 {
		d.mu.Lock()
		if d.stopped || d.paused {
			d.mu.Unlock()
			return false
		}
		select {
		case d.syncSem <- struct{}{}:
		default:
			d.mu.Unlock()
			return false
		}
		d.wg.Add(1)
		d.mu.Unlock()
		defer d.wg.Done()
		defer func() { <-d.syncSem }()
		// Decouple running task lifetime from WebhookDisp.baseCtx so PauseAndReset never kills active runs.
		_, err := d.runner.RunWithOverrides(context.Background(), pipelineID, triggerSource, normSub, false, false, overrides)
		return err == nil
	}
	key := pipelineID + "|" + normSub
	d.mu.Lock()
	if d.stopped || d.paused {
		d.mu.Unlock()
		return false
	}
	if old, ok := d.timers[key]; ok {
		old.Stop()
	} else {
		if len(d.timers) >= maxPendingWebhookTimers {
			d.mu.Unlock()
			return false
		}
		pipePrefix := pipelineID + "|"
		pipeCount := 0
		for tk := range d.timers {
			if strings.HasPrefix(tk, pipePrefix) {
				pipeCount++
			}
		}
		if pipeCount >= 32 {
			d.mu.Unlock()
			return false
		}
	}
	var timer *time.Timer
	timer = time.AfterFunc(time.Duration(wait)*time.Second, func() {
		d.mu.Lock()
		if d.stopped || d.paused || d.timers[key] != timer {
			d.mu.Unlock()
			return
		}
		delete(d.timers, key)
		dbRef := d.db
		d.wg.Add(1)
		d.mu.Unlock()
		defer d.wg.Done()
		if _, err := d.runner.RunWithOverrides(context.Background(), pipelineID, triggerSource, normSub, false, false, overrides); err != nil {
			msg := fmt.Sprintf("延迟 Webhook 触发失败：%s", engine.SanitizeErrForLog(err))
			log.Printf("webhook timer run skipped/failed (%s): %s", pipelineID, msg)
			if dbRef != nil {
				_, _ = dbRef.AppendLog("", pipelineID, "Webhook", "warn", msg)
			}
		}
	})
	d.timers[key] = timer
	d.mu.Unlock()
	return true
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
	Path          string `json:"path"`
	StorageID     string `json:"storageId"`
	Name          string `json:"name"`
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

// applyXListFix matches SmartStrm semantics: "<openlist_mount_prefix>:<cloud_native_prefix>"
// e.g. "/quark:/" replaces leading "/" in savePath with "/quark/".
// e.g. "/alist_189:/全部文件" replaces leading "/全部文件" in savePath with "/alist_189".
func applyXListFix(savePath, fix string) string {
	savePath = strings.TrimSpace(savePath)
	fix = strings.TrimSpace(fix)
	if savePath == "" || fix == "" || !strings.Contains(fix, ":") {
		return savePath
	}
	parts := strings.SplitN(fix, ":", 2)
	openlistPrefix := strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(parts[0]), "\\", "/"), "/")
	nativePrefix := strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(parts[1]), "\\", "/"), "/")
	normSave := "/" + strings.TrimPrefix(strings.ReplaceAll(savePath, "\\", "/"), "/")

	var out string
	if nativePrefix == "" {
		out = openlistPrefix + normSave
	} else if normSave == nativePrefix {
		out = openlistPrefix
	} else if strings.HasPrefix(normSave, nativePrefix+"/") {
		out = openlistPrefix + strings.TrimPrefix(normSave, nativePrefix)
	} else {
		out = openlistPrefix + normSave
	}
	for strings.Contains(out, "//") {
		out = strings.ReplaceAll(out, "//", "/")
	}
	if out == "" {
		return "/"
	}
	return out
}

func relativeSubpath(taskSrcPath, incomingPath string) (string, bool) {
	incRaw := strings.ReplaceAll(strings.TrimSpace(incomingPath), "\\", "/")
	if incRaw == "" {
		return "", false
	}
	for _, seg := range strings.Split(incRaw, "/") {
		if seg == ".." {
			return "", false
		}
	}
	inc := path.Clean("/" + strings.TrimPrefix(incRaw, "/"))
	srcRaw := strings.ReplaceAll(strings.TrimSpace(taskSrcPath), "\\", "/")
	src := "/"
	if srcRaw != "" {
		src = path.Clean("/" + strings.TrimPrefix(srcRaw, "/"))
	}
	if src == "/" {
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

func matchesWebSaveDriveType(wantDrive, driverType string) bool {
	if wantDrive == "" {
		return true
	}
	got := strings.ToLower(strings.TrimSpace(driverType))
	switch strings.ToLower(strings.TrimSpace(wantDrive)) {
	case "quark", "pan115", "115", "cloud189", "ali", "aliyun", "alipan", "pikpak":
		return got == "openlist" || got == "webdav"
	case "123", "pan123", "pan123_oauth":
		return got == "pan123" || got == "pan123_oauth"
	case "guangya":
		return got == "guangya"
	default:
		return got == strings.ToLower(strings.TrimSpace(wantDrive))
	}
}

func resolveWebhookDelay(payloadSec, sysSec int) int {
	sysClamped := clampWebhookSec(sysSec)
	if payloadSec <= 0 {
		return sysClamped
	}
	maxAllowed := sysClamped
	if maxAllowed < 60 {
		maxAllowed = 60
	}
	if maxAllowed > 300 {
		maxAllowed = 300
	}
	v := clampWebhookSec(payloadSec)
	if v > maxAllowed {
		return maxAllowed
	}
	return v
}

func clampWebhookSec(v int) int {
	if v < 0 {
		return 0
	}
	if v > 300 {
		return 300
	}
	return v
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

func (s *Server) isWebhookAuthRateLimited(ip string, now time.Time) bool {
	s.whFailMu.Lock()
	defer s.whFailMu.Unlock()
	list := s.whFails[ip]
	if len(list) == 0 {
		return false
	}
	cutoff := now.Add(-webhookAuthFailWindow)
	kept := list[:0]
	for _, ts := range list {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	if len(kept) == 0 {
		delete(s.whFails, ip)
		return false
	}
	s.whFails[ip] = kept
	return len(kept) >= webhookAuthFailMax
}

func (s *Server) recordWebhookAuthFail(ip string, now time.Time) {
	s.whFailMu.Lock()
	defer s.whFailMu.Unlock()
	if s.whFails == nil {
		s.whFails = make(map[string][]time.Time)
	}
	cutoff := now.Add(-webhookAuthFailWindow)
	if len(s.whFails) >= webhookAuthFailMaxIPs {
		for k, v := range s.whFails {
			valid := v[:0]
			for _, ts := range v {
				if ts.After(cutoff) {
					valid = append(valid, ts)
				}
			}
			if len(valid) == 0 {
				delete(s.whFails, k)
			} else {
				s.whFails[k] = valid
			}
		}
		if len(s.whFails) >= webhookAuthFailMaxIPs {
			evicted := false
			for k, v := range s.whFails {
				if len(v) < webhookAuthFailMax {
					delete(s.whFails, k)
					evicted = true
					break
				}
			}
			if !evicted {
				var oldestKey string
				var oldestTime time.Time
				first := true
				for k, v := range s.whFails {
					var last time.Time
					if len(v) > 0 {
						last = v[len(v)-1]
					}
					if first || last.Before(oldestTime) {
						first = false
						oldestKey = k
						oldestTime = last
					}
				}
				if oldestKey != "" {
					delete(s.whFails, oldestKey)
				}
			}
		}
	}
	s.whFails[ip] = append(s.whFails[ip], now)
}

func (s *Server) clearWebhookAuthFail(ip string) {
	s.whFailMu.Lock()
	delete(s.whFails, ip)
	s.whFailMu.Unlock()
}

func (s *Server) handleWebhook(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	now := time.Now()
	clientIP := resolveLoginClientIP(r)
	if s.isWebhookAuthRateLimited(clientIP, now) {
		http.Error(w, "too many failed webhook attempts", http.StatusTooManyRequests)
		return
	}
	sys, err := s.DB.GetSystemSettings()
	if err != nil {
		http.Error(w, "service unavailable", http.StatusServiceUnavailable)
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/webhook/")
	parts := strings.Split(rest, "/")
	if sys.WebhookToken == "" || len(parts) == 0 || !hmac.Equal([]byte(parts[0]), []byte(sys.WebhookToken)) {
		s.recordWebhookAuthFail(clientIP, now)
		http.Error(w, "invalid webhook token", http.StatusForbidden)
		return
	}
	s.clearWebhookAuthFail(clientIP)

	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(15 * time.Second))
	var p WebhookPayload
	readErr := readJSON(r, &p)
	_ = rc.SetReadDeadline(time.Time{})
	if readErr != nil {
		var maxErr *http.MaxBytesError
		if errors.As(readErr, &maxErr) {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "请求体超过 2MB 上限"})
			return
		}
		writeJSON(w, 400, map[string]string{"error": "invalid webhook JSON"})
		return
	}

	subEndpoint := ""
	if len(parts) > 1 {
		subEndpoint = strings.ToLower(strings.TrimSpace(parts[1]))
	}
	result := s.processWebhookPayload(r.Context(), sys, subEndpoint, p, false)
	if code, ok := result["_httpStatus"].(int); ok {
		delete(result, "_httpStatus")
		writeJSON(w, code, result)
		return
	}
	writeJSON(w, 200, result)
}

func (s *Server) webhookBackpressureResult(adapter string, dropped int, extra map[string]any) map[string]any {
	status := http.StatusTooManyRequests
	if s.WebhookDisp != nil && s.WebhookDisp.IsStopped() {
		status = http.StatusServiceUnavailable
	}
	out := map[string]any{
		"accepted":    false,
		"adapter":     adapter,
		"dropped":     dropped,
		"reason":      "Webhook 调度队列已满或服务正在停机",
		"_httpStatus": status,
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

func (s *Server) processWebhookPayload(ctx context.Context, sys store.SystemSettings, subEndpoint string, p WebhookPayload, dryRun bool) map[string]any {
	if strings.TrimSpace(p.SavePath) == "" && strings.TrimSpace(p.Path) != "" {
		p.SavePath = p.Path
	}
	event := strings.ToLower(strings.TrimSpace(p.Event))
	if event == "" {
		event = strings.ToLower(strings.TrimSpace(p.EventName))
	}
	if strings.TrimSpace(p.StrmTask) == "" && strings.TrimSpace(p.Name) != "" &&
		(event == "qas_strm" || event == "cs_strm" || subEndpoint == "qas_strm" || subEndpoint == "cs_strm") {
		p.StrmTask = p.Name
	}

	// 1. Direct pipelineId trigger
	if p.PipelineID != "" {
		pl, err := s.DB.GetPipeline(p.PipelineID)
		if err != nil || !pl.Enabled {
			return map[string]any{"accepted": false, "adapter": "direct", "error": "任务不存在或已停用"}
		}
		for _, seg := range strings.Split(strings.ReplaceAll(p.Subpath, "\\", "/"), "/") {
			if seg == ".." {
				return map[string]any{"accepted": false, "adapter": "direct", "error": "子目录包含非法穿越段"}
			}
		}
		delay := resolveWebhookDelay(p.Delay, sys.WebhookDelaySec)
		debounce := resolveWebhookDelay(p.Debounce, sys.WebhookDebounceSec)
		if !dryRun {
			if s.WebhookDisp == nil || !s.WebhookDisp.Schedule(pl.ID, "webhook", p.Subpath, delay, debounce, nil) {
				return s.webhookBackpressureResult("direct", 1, map[string]any{"matched": []string{pl.Name}, "subpath": p.Subpath})
			}
		}
		return map[string]any{"accepted": true, "adapter": "direct", "matched": []string{pl.Name}, "subpath": p.Subpath}
	}

	// 2. SmartStrm developer interface: a_task
	if event == "a_task" && p.Task.Name != "" {
		pl, ok := s.matchPipelineByNameOrID(p.Task.Name)
		if !ok {
			return map[string]any{"accepted": false, "adapter": "a_task", "error": "未找到任务：" + p.Task.Name}
		}
		if !pl.Enabled {
			return map[string]any{"accepted": false, "adapter": "a_task", "reason": "目标任务已暂停：" + pl.Name}
		}
		sub := ""
		if p.Task.StoragePath != "" {
			rel, ok := relativeSubpath(pl.SrcPath, p.Task.StoragePath)
			if !ok {
				return map[string]any{"accepted": false, "adapter": "a_task", "error": "storage_path 不属于该任务的扫描路径范围"}
			}
			sub = rel
		}
		delay := resolveWebhookDelay(p.Delay, sys.WebhookDelaySec)
		debounce := resolveWebhookDelay(p.Debounce, sys.WebhookDebounceSec)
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
			if s.WebhookDisp == nil || !s.WebhookDisp.Schedule(pl.ID, "webhook:a_task", sub, delay, debounce, ov) {
				return s.webhookBackpressureResult("a_task", 1, map[string]any{"matched": []string{pl.Name}, "subpath": sub})
			}
			_, _ = s.DB.AppendLog("", pl.ID, "Webhook", "info", fmt.Sprintf("收到 a_task 回调触发「%s」（子目录：%s）", pl.Name, sub))
		}
		return map[string]any{"accepted": true, "adapter": "a_task", "matched": []string{pl.Name}, "subpath": sub}
	}

	// 3. Quark-Auto-Save (qas_strm) / CloudSaver (cs_strm)
	if event == "qas_strm" || event == "cs_strm" || p.StrmTask != "" {
		names := strings.Split(p.StrmTask, ",")
		if len(names) > maxQASBatchTasks*4 {
			names = names[:maxQASBatchTasks*4]
		}
		allPipelines, _ := s.DB.ListPipelines()
		byID := make(map[string]store.Pipeline, len(allPipelines))
		byName := make(map[string]store.Pipeline, len(allPipelines))
		for _, item := range allPipelines {
			byID[item.ID] = item
			lowName := strings.ToLower(item.Name)
			if _, exists := byName[lowName]; !exists {
				byName[lowName] = item
			}
		}
		fixedPath := applyXListFix(p.SavePath, p.XListPathFix)
		matched := make([]string, 0)
		seenIDs := make(map[string]bool)
		scheduled, dropped := 0, 0
		for _, nm := range names {
			if len(matched) >= maxQASBatchTasks {
				break
			}
			q := strings.TrimSpace(nm)
			if q == "" {
				continue
			}
			pl, ok := byID[q]
			if !ok {
				pl, ok = byName[strings.ToLower(q)]
			}
			if !ok || !pl.Enabled || seenIDs[pl.ID] {
				continue
			}
			seenIDs[pl.ID] = true
			sub := ""
			if fixedPath != "" {
				rel, okRel := relativeSubpath(pl.SrcPath, fixedPath)
				if !okRel {
					continue
				}
				sub = rel
			}
			matched = append(matched, pl.Name)
			if !dryRun {
				// Force OpenList refresh asynchronously inside bounded dispatcher pool.
				if s.WebhookDisp != nil {
					if st, err := s.DB.GetStorage(pl.SrcStorage, true); err == nil && st.DriverType == "openlist" {
						stCopy := st
						targetDir := pl.SrcPath
						if sub != "" {
							targetDir = path.Clean("/" + path.Join(strings.ReplaceAll(pl.SrcPath, "\\", "/"), sub))
						}
						s.WebhookDisp.SubmitRefresh(func(rCtx context.Context) {
							drv, oerr := storage.OpenDriverWithDB(s.DB, stCopy)
							if oerr != nil {
								return
							}
							if rd, ok := drv.(interface {
								RefreshDir(context.Context, string) error
							}); ok {
								_ = rd.RefreshDir(rCtx, targetDir)
							}
						})
					}
				}
				delay := resolveWebhookDelay(p.Delay, sys.WebhookDelaySec)
				debounce := resolveWebhookDelay(p.Debounce, sys.WebhookDebounceSec)
				if s.WebhookDisp != nil && s.WebhookDisp.Schedule(pl.ID, "webhook:"+event, sub, delay, debounce, nil) {
					scheduled++
				} else {
					dropped++
				}
			}
		}
		if !dryRun {
			_, _ = s.DB.AppendLog("", "", "Webhook", "info", fmt.Sprintf("收到 %s 回调，匹配任务：%v（路径：%s）", event, matched, fixedPath))
			if dropped > 0 && scheduled == 0 {
				return s.webhookBackpressureResult(event, dropped, map[string]any{"matched": matched, "resolvedPath": fixedPath})
			}
		}
		res := map[string]any{"accepted": len(matched) > 0, "adapter": event, "matched": matched, "resolvedPath": fixedPath}
		if dropped > 0 {
			res["dropped"] = dropped
		}
		return res
	}

	// 4. Web userscript save (web_save)
	if event == "web_save" || subEndpoint == "web_save" {
		matched := make([]string, 0)
		scheduled, dropped := 0, 0
		pipelines, _ := s.DB.ListPipelines()
		dt := strings.ToLower(strings.TrimSpace(p.DriveType))
		delay := resolveWebhookDelay(p.Delay, sys.WebhookDelaySec)
		debounce := resolveWebhookDelay(p.Debounce, sys.WebhookDebounceSec)
		if strings.TrimSpace(p.SavePath) == "" {
			return map[string]any{"accepted": false, "adapter": "web_save", "reason": "savepath 不能为空"}
		}
		for _, pl := range pipelines {
			if !pl.Enabled {
				continue
			}
			if dt != "" {
				st, err := s.DB.GetStorage(pl.SrcStorage, false)
				if err != nil || !matchesWebSaveDriveType(dt, st.DriverType) {
					continue
				}
			}
			if rel, ok := relativeSubpath(pl.SrcPath, p.SavePath); ok {
				matched = append(matched, pl.Name)
				if !dryRun {
					if s.WebhookDisp != nil && s.WebhookDisp.Schedule(pl.ID, "webhook:web_save", rel, delay, debounce, nil) {
						scheduled++
					} else {
						dropped++
					}
				}
			}
		}
		if !dryRun && dropped > 0 && scheduled == 0 {
			return s.webhookBackpressureResult("web_save", dropped, map[string]any{"matched": matched, "savepath": p.SavePath})
		}
		res := map[string]any{"accepted": len(matched) > 0, "adapter": "web_save", "matched": matched, "savepath": p.SavePath}
		if dropped > 0 {
			res["dropped"] = dropped
		}
		return res
	}

	// 5. CloudDrive2 /file_notify
	if subEndpoint == "file_notify" || strings.Contains(strings.ToLower(p.EventCategory), "file") {
		if !sys.Cd2Enabled {
			return map[string]any{"accepted": false, "adapter": "clouddrive2", "reason": "CloudDrive2 回调联动未启用"}
		}
		var items []struct {
			Action          string `json:"action"`
			IsDir           any    `json:"is_dir"`
			SourceFile      string `json:"source_file"`
			DestinationFile string `json:"destination_file"`
		}
		if err := json.Unmarshal(p.Data, &items); err != nil || len(items) == 0 {
			return map[string]any{"accepted": false, "adapter": "clouddrive2", "reason": "CloudDrive2 data 为空或格式无效"}
		}
		truncated := false
		if len(items) > maxCD2WebhookItems {
			items = items[:maxCD2WebhookItems]
			truncated = true
		}
		delay := resolveWebhookDelay(p.Delay, sys.WebhookDelaySec)
		debounce := resolveWebhookDelay(p.Debounce, sys.WebhookDebounceSec)
		matched := make([]string, 0)
		seenTargets := make(map[string]bool)
		scheduled, dropped := 0, 0
		pipelines, _ := s.DB.ListPipelines()
		for _, it := range items {
			candidate := it.DestinationFile
			if candidate == "" {
				candidate = it.SourceFile
			}
			isDirFlag := true
			switch v := it.IsDir.(type) {
			case bool:
				isDirFlag = v
			case float64:
				isDirFlag = v != 0
			case string:
				lv := strings.ToLower(strings.TrimSpace(v))
				if lv == "false" || lv == "0" || lv == "no" {
					isDirFlag = false
				}
			}
			if !isDirFlag && candidate != "" {
				candidate = path.Dir(strings.ReplaceAll(candidate, "\\", "/"))
			}
			targetStID, mappedPath, okMap := mapWithMappings(candidate, sys.Cd2Mappings)
			if !okMap {
				continue
			}
			dedupKey := targetStID + "\x00" + mappedPath
			if seenTargets[dedupKey] {
				continue
			}
			seenTargets[dedupKey] = true
			for _, pl := range pipelines {
				if !pl.Enabled {
					continue
				}
				if targetStID != "" && pl.SrcStorage != targetStID {
					continue
				}
				if rel, ok := relativeSubpath(pl.SrcPath, mappedPath); ok {
					matched = append(matched, pl.Name)
					if !dryRun {
						if s.WebhookDisp != nil && s.WebhookDisp.Schedule(pl.ID, "webhook:cd2", rel, delay, debounce, nil) {
							scheduled++
						} else {
							dropped++
						}
					}
				}
			}
		}
		if !dryRun {
			_, _ = s.DB.AppendLog("", "", "Webhook", "info", fmt.Sprintf("收到 CloudDrive2 文件变更通知，匹配任务：%v", matched))
			if dropped > 0 && scheduled == 0 {
				extra := map[string]any{"matched": matched}
				if truncated {
					extra["truncated"] = true
				}
				return s.webhookBackpressureResult("clouddrive2", dropped, extra)
			}
		}
		res := map[string]any{"accepted": len(matched) > 0, "adapter": "clouddrive2", "matched": matched}
		if truncated {
			res["truncated"] = true
		}
		if dropped > 0 {
			res["dropped"] = dropped
		}
		return res
	}

	// 6. Emby delete sync (strictly validates .strm suffix, prefix boundary, remote containment & empty dir check)
	if (event == "library.deleted" || strings.Contains(event, "delete")) && p.Item.Path != "" {
		if !sys.EmbyDeleteSync {
			return map[string]any{"accepted": false, "adapter": "emby_delete", "reason": "Emby 删除同步未启用"}
		}
		rawPrefix := strings.TrimSpace(strings.ReplaceAll(sys.EmbyStrmPrefix, "\\", "/"))
		if rawPrefix == "" || rawPrefix == "/" || !strings.HasPrefix(rawPrefix, "/") || strings.Contains(rawPrefix, "..") {
			return map[string]any{"accepted": false, "adapter": "emby_delete", "reason": "Emby STRM 根前缀配置不安全或为空"}
		}
		prefix := strings.TrimRight(rawPrefix, "/")
		itemPath := strings.ReplaceAll(strings.TrimSpace(p.Item.Path), "\\", "/")
		if strings.ContainsRune(itemPath, 0) {
			return map[string]any{"accepted": false, "adapter": "emby_delete", "reason": "路径包含非法空字节"}
		}
		for _, seg := range strings.Split(itemPath, "/") {
			if seg == ".." {
				return map[string]any{"accepted": false, "adapter": "emby_delete", "reason": "路径包含非法穿越段"}
			}
		}
		if itemPath != prefix && !strings.HasPrefix(itemPath, prefix+"/") {
			return map[string]any{"accepted": false, "adapter": "emby_delete", "reason": "路径不在配置的 STRM 根前缀内"}
		}
		if !strings.HasSuffix(strings.ToLower(itemPath), ".strm") {
			return map[string]any{"accepted": false, "adapter": "emby_delete", "reason": "仅同步删除 .strm 对应的远端媒体文件"}
		}
		relFromStrm := "/" + strings.TrimPrefix(strings.TrimPrefix(itemPath, prefix), "/")
		pipelines, _ := s.DB.ListPipelines()
		var best *store.Pipeline
		var bestTarget engine.StrmOutputTarget
		bestLen := -1
		for i := range pipelines {
			pl := &pipelines[i]
			if !pl.Enabled || !engine.PipelineHasEnabledStrm(*pl) {
				continue
			}
			for _, tgt := range engine.CollectPipelineStrmOutputs(*pl) {
				dstSt, serr := s.DB.GetStorage(tgt.StorageID, false)
				if serr != nil || dstSt.DriverType != "local" {
					continue
				}
				dst := strings.TrimRight(strings.ReplaceAll(tgt.Path, "\\", "/"), "/")
				if dst == "" {
					dst = "/"
				}
				matched := false
				if dst == "/" {
					matched = true
				} else if relFromStrm == dst || strings.HasPrefix(relFromStrm, dst+"/") {
					matched = true
				}
				if matched && len(dst) > bestLen {
					best = pl
					bestTarget = tgt
					bestLen = len(dst)
				}
			}
		}
		if best == nil {
			return map[string]any{"accepted": false, "adapter": "emby_delete", "reason": "未匹配到对应的已启用本地 STRM 任务"}
		}
		srcStorageID := bestTarget.SrcStorageID
		if srcStorageID == "" {
			srcStorageID = best.SrcStorage
		}
		srcBasePath := bestTarget.SrcPath
		if srcBasePath == "" {
			srcBasePath = best.SrcPath
		}
		cleanSrc := path.Clean("/" + strings.TrimPrefix(strings.ReplaceAll(srcBasePath, "\\", "/"), "/"))
		localStrmRoot := ""
		if bestTarget.StorageID != "" {
			if dstSt, derr := s.DB.GetStorage(bestTarget.StorageID, true); derr == nil && strings.TrimSpace(dstSt.Config.RootPath) != "" {
				localStrmRoot = strings.TrimRight(strings.ReplaceAll(dstSt.Config.RootPath, "\\", "/"), "/")
			}
		}
		if localStrmRoot == "" {
			localStrmRoot = strings.TrimRight(strings.ReplaceAll(sys.StrmRootDir, "\\", "/"), "/")
		}
		localStrmPath := ""
		var remoteTarget string
		if localStrmRoot != "" {
			if joined, jerr := storage.SafeJoin(localStrmRoot, relFromStrm); jerr == nil {
				localStrmPath = joined
				if line, ok := readSafeFirstLineLimited(localStrmPath, 64<<10); ok {
					line = stripSignedPlayPrefix(line)
					if strings.Contains(line, "/play/path/") {
						parts := strings.SplitN(line[strings.Index(line, "/play/path/")+len("/play/path/"):], "/", 2)
						if len(parts) == 2 {
							if parts[0] != srcStorageID {
								return map[string]any{"accepted": false, "adapter": "emby_delete", "reason": "STRM 文件指向其他存储（" + parts[0] + "），已拦截删除"}
							}
							rawP := strings.Split(parts[1], "?")[0]
							if unesc, uerr := url.PathUnescape(rawP); uerr == nil {
								rawP = unesc
							}
							remoteTarget = "/" + strings.TrimPrefix(rawP, "/")
						}
					} else if strings.Contains(line, "/play/id/") {
						parts := strings.SplitN(line[strings.Index(line, "/play/id/")+len("/play/id/"):], "/", 2)
						if len(parts) == 2 {
							if parts[0] != srcStorageID {
								return map[string]any{"accepted": false, "adapter": "emby_delete", "reason": "STRM 文件指向其他存储（" + parts[0] + "），已拦截删除"}
							}
							fid := strings.Split(parts[1], "?")[0]
							fid = strings.Split(fid, "/")[0]
							if unesc, uerr := url.PathUnescape(fid); uerr == nil {
								fid = unesc
							}
							// Prefer persisted remote_path (accurate even under fileid mode + strm_rename + disambiguation).
							if rp, rerr := s.DB.GetRemotePathForFileStateScoped(best.ID, bestTarget.NodeID, "", fid); rerr == nil && rp != "" {
								remoteTarget = rp
							} else {
								var foundRel string
								if bestTarget.NodeID != "" {
									_ = s.DB.SQL().QueryRow(`SELECT rel_path FROM file_states WHERE pipeline_id IN (?,?) AND remote_fid=? ORDER BY updated_at DESC LIMIT 1`, best.ID+"::"+bestTarget.NodeID, best.ID+"_"+bestTarget.NodeID, fid).Scan(&foundRel)
								} else {
									_ = s.DB.SQL().QueryRow(`SELECT rel_path FROM file_states WHERE pipeline_id=? AND remote_fid=? ORDER BY updated_at DESC LIMIT 1`, best.ID, fid).Scan(&foundRel)
								}
								if foundRel != "" {
									cleanDst := strings.TrimRight(strings.ReplaceAll(bestTarget.Path, "\\", "/"), "/")
									trimmedRel := strings.TrimPrefix(foundRel, cleanDst)
									if cleanDst == "/" || trimmedRel == "" || strings.HasPrefix(trimmedRel, "/") {
										trimmedRel = strings.TrimPrefix(trimmedRel, "/")
										if strings.HasSuffix(strings.ToLower(trimmedRel), ".strm") {
											trimmedRel = trimmedRel[:len(trimmedRel)-len(".strm")]
										}
										if trimmedRel != "" {
											remoteTarget = path.Join(cleanSrc, trimmedRel)
										}
									}
								}
							}
						}
					}
				}
			}
		}
		if remoteTarget == "" {
			if rp, rerr := s.DB.GetRemotePathForFileStateScoped(best.ID, bestTarget.NodeID, relFromStrm, ""); rerr == nil && rp != "" {
				remoteTarget = rp
			}
		}
		if remoteTarget == "" {
			return map[string]any{"accepted": false, "adapter": "emby_delete", "reason": "未找到该 .strm 的文件归属记录，出于安全保护拒绝盲拼远端路径删除"}
		}
		if strings.ContainsRune(remoteTarget, 0) {
			return map[string]any{"accepted": false, "adapter": "emby_delete", "reason": "远端目标路径包含非法空字节"}
		}
		// Strictly ensure remoteTarget is a proper child inside cleanSrc (never equal to cleanSrc or root).
		for _, seg := range strings.Split(strings.ReplaceAll(remoteTarget, "\\", "/"), "/") {
			if seg == ".." {
				return map[string]any{"accepted": false, "adapter": "emby_delete", "reason": "远端目标路径包含非法穿越段"}
			}
		}
		remoteTarget = path.Clean("/" + strings.TrimPrefix(strings.ReplaceAll(remoteTarget, "\\", "/"), "/"))
		if remoteTarget == "/" || remoteTarget == cleanSrc || (cleanSrc != "/" && !strings.HasPrefix(remoteTarget, cleanSrc+"/")) {
			return map[string]any{"accepted": false, "adapter": "emby_delete", "reason": "远端目标路径超出任务源目录安全范围"}
		}

		deletedTargets := make([]string, 0)
		failedTargets := make([]string, 0)
		if !dryRun {
			st, err := s.DB.GetStorage(srcStorageID, true)
			if err != nil {
				failedTargets = append(failedTargets, "存储不存在")
			} else if !storage.DriverCapabilities(st).CanWrite {
				failedTargets = append(failedTargets, "源存储为只读驱动，跳过删除")
			} else if drv, err := storage.OpenDriverWithDB(s.DB, st); err != nil {
				failedTargets = append(failedTargets, engine.SanitizeErrForLog(err))
			} else if info, serr := drv.Stat(ctx, remoteTarget); serr != nil {
				failedTargets = append(failedTargets, "无法确认远端目标存在或非目录："+engine.SanitizeErrForLog(serr))
			} else if info.IsDir {
				failedTargets = append(failedTargets, "安全保护：拒绝通过 Emby 删除同步移除远端目录："+remoteTarget)
			} else if err := drv.Remove(ctx, []string{remoteTarget}); err != nil {
				failedTargets = append(failedTargets, engine.SanitizeErrForLog(err))
			} else {
				s.invalidateFSListCache(srcStorageID)
				deletedTargets = append(deletedTargets, best.Name+":"+remoteTarget)
				_, _ = s.DB.RecordAuditAndUndo("Emby 删除同步", "system", "Webhook", "删除远端文件 "+remoteTarget, "webhook.emby_delete", nil)
				// Only remove remote parent movie folder if BOTH local AND remote folders are confirmed empty.
				if strings.EqualFold(p.Item.Type, "Movie") && localStrmPath != "" {
					parentLocal := filepath.Dir(localStrmPath)
					if entries, err := os.ReadDir(parentLocal); err == nil && len(entries) == 0 {
						remoteParent := path.Dir(remoteTarget)
						if remoteParent != "" && remoteParent != "/" && remoteParent != cleanSrc && (cleanSrc == "/" || strings.HasPrefix(remoteParent, cleanSrc+"/")) {
							if remItems, lerr := drv.List(ctx, remoteParent); lerr == nil && len(remItems) == 0 {
								_ = drv.Remove(ctx, []string{remoteParent})
							}
						}
					}
				}
			}
			lvl := "warn"
			if len(failedTargets) > 0 {
				lvl = "err"
			}
			_, _ = s.DB.AppendLog("", best.ID, "Webhook", lvl, fmt.Sprintf("Emby 删除同步：已删 %v 失败 %v", deletedTargets, failedTargets))
			return map[string]any{
				"accepted":       len(failedTargets) == 0,
				"adapter":        "emby_delete",
				"deletedTargets": deletedTargets,
				"failedTargets":  failedTargets,
				"dryRun":         false,
			}
		}
		deletedTargets = append(deletedTargets, best.Name+":"+remoteTarget)
		return map[string]any{"accepted": true, "adapter": "emby_delete", "deletedTargets": deletedTargets, "dryRun": true}
	}

	// 7. MoviePilot transfer complete (respects global delay/debounce settings)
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
				if !sys.MpEnabled {
					return map[string]any{"accepted": false, "adapter": "moviepilot", "reason": "MoviePilot 回调联动未启用"}
				}
				targetStID, mapped, okMap := mapWithMappings(target, sys.MpMappings)
				if !okMap {
					return map[string]any{"accepted": false, "adapter": "moviepilot", "reason": "未命中任何 MoviePilot 路径映射规则"}
				}
				delay := resolveWebhookDelay(p.Delay, sys.WebhookDelaySec)
				debounce := resolveWebhookDelay(p.Debounce, sys.WebhookDebounceSec)
				if debounce == 0 {
					debounce = 2
				}
				matched := make([]string, 0)
				scheduled, dropped := 0, 0
				pipelines, _ := s.DB.ListPipelines()
				for _, pl := range pipelines {
					if !pl.Enabled {
						continue
					}
					if targetStID != "" && pl.SrcStorage != targetStID {
						continue
					}
					if rel, ok := relativeSubpath(pl.SrcPath, mapped); ok {
						matched = append(matched, pl.Name)
						if !dryRun {
							if s.WebhookDisp != nil && s.WebhookDisp.Schedule(pl.ID, "webhook:moviepilot", rel, delay, debounce, nil) {
								scheduled++
							} else {
								dropped++
							}
						}
					}
				}
				if !dryRun {
					_, _ = s.DB.AppendLog("", "", "Webhook", "info", fmt.Sprintf("收到 MoviePilot 整理完成通知，匹配任务：%v（防抖 %ds）", matched, debounce))
					if dropped > 0 && scheduled == 0 {
						return s.webhookBackpressureResult("moviepilot", dropped, map[string]any{"matched": matched, "mappedPath": mapped, "debounce": debounce})
					}
				}
				res := map[string]any{"accepted": len(matched) > 0, "adapter": "moviepilot", "matched": matched, "mappedPath": mapped, "debounce": debounce}
				if dropped > 0 {
					res["dropped"] = dropped
				}
				return res
			}
		}
	}

	if !dryRun {
		_, _ = s.DB.AppendLog("", "", "Webhook", "info", "收到通用回调通知："+event)
	}
	return map[string]any{"accepted": true, "adapter": "generic", "event": event}
}

func mapWithMappings(rawPath string, mappings []store.PathMapping) (storageID string, mappedPath string, matched bool) {
	if hasDotDotSegment(rawPath) {
		return "", "", false
	}
	norm := path.Clean("/" + strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(rawPath), "\\", "/"), "/"))
	if len(mappings) == 0 {
		return "", norm, true
	}
	bestLen := -1
	for _, m := range mappings {
		rawSP := strings.TrimSpace(strings.ReplaceAll(m.ServerPrefix, "\\", "/"))
		if rawSP == "" {
			continue
		}
		sp := path.Clean("/" + strings.TrimPrefix(strings.TrimRight(rawSP, "/"), "/"))
		hit := false
		var tail string
		if sp == "/" {
			hit = true
			tail = norm
		} else if norm == sp || strings.HasPrefix(norm, sp+"/") {
			hit = true
			tail = strings.TrimPrefix(norm, sp)
		}
		if hit && len(sp) > bestLen {
			tp := strings.TrimRight(strings.TrimSpace(strings.ReplaceAll(m.StoragePrefix, "\\", "/")), "/")
			if tp != "" && !strings.HasPrefix(tp, "/") {
				tp = "/" + tp
			}
			mappedPath = path.Clean(tp + "/" + strings.TrimPrefix(tail, "/"))
			if mappedPath == "." || mappedPath == "" {
				mappedPath = "/"
			}
			storageID = strings.TrimSpace(m.StorageID)
			bestLen = len(sp)
			matched = true
		}
	}
	return storageID, mappedPath, matched
}

func (s *Server) handleWebhookTest(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var p WebhookPayload
	if err := readJSON(r, &p); err != nil {
		writeJSON(w, 400, map[string]string{"error": "JSON 格式错误：" + err.Error()})
		return
	}
	sub := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("sub")))
	sys, err := s.DB.GetSystemSettings()
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "读取系统设置失败"})
		return
	}
	res := s.processWebhookPayload(r.Context(), sys, sub, p, true)
	res["dryRun"] = true
	writeJSON(w, 200, res)
}

func (s *Server) handleUserscript(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	sys, err := s.DB.GetSystemSettings()
	if err != nil || strings.TrimSpace(sys.WebhookToken) == "" {
		http.Error(w, "webhook token unavailable", http.StatusServiceUnavailable)
		return
	}
	mw := s.resolveAutoMediaWarp(r)
	base := strings.TrimRight(mw.BaseURL, "/")
	if base == "" {
		base = detectRequestBaseURL(r)
	}
	if base == "" {
		base = "http://127.0.0.1:8086"
	}
	whURL := base + "/webhook/" + sys.WebhookToken
	script := fmt.Sprintf(`// ==UserScript==
// @name         Cirro 助手 - 网盘转存自动触发任务
// @namespace    https://github.com/XziXmn/CloudGather
// @version      0.1.0
// @description  在夸克 / 115 / 天翼网页端转存后自动通知 Cirro 触发任务（可配合 OpenList 挂载使用）
// @match        *://pan.quark.cn/*
// @match        *://115.com/*
// @match        *://cloud.189.cn/*
// @connect      *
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
  function notifySave(driveType, savePath) {
    GM_xmlhttpRequest({
      method: 'POST',
      url: getWebhook(),
      headers: { 'Content-Type': 'application/json' },
      data: JSON.stringify({ event: 'web_save', drive_type: driveType, savepath: savePath || '/' }),
      onload: () => console.log('[Cirro] 已自动触发任务更新：', driveType, savePath)
    });
  }
  const origFetch = window.fetch;
  if (origFetch) {
    window.fetch = async function(...args) {
      const resp = await origFetch.apply(this, args);
      try {
        const urlStr = typeof args[0] === 'string' ? args[0] : (args[0] && args[0].url) || '';
        if (urlStr.includes('/share/sharepage/save') || urlStr.includes('/share/receive')) {
          const drive = location.hostname.includes('quark') ? 'quark' : location.hostname.includes('115') ? 'pan115' : 'cloud189';
          resp.clone().json().then(j => {
            if (j && (j.status === 200 || j.state === true || j.code === 0)) {
              const p = (j.data && (j.data.save_as_top_fids_path || j.data.path || j.data.savepath)) || '/';
              notifySave(drive, p);
            }
          }).catch(() => {});
        }
      } catch (e) {}
      return resp;
    };
  }
})();
`, whURL)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="cirro-autosave-helper.user.js"`)
	_, _ = w.Write([]byte(script))
}

func readSafeFirstLineLimited(p string, maxBytes int64) (string, bool) {
	if hasDotDotSegment(p) {
		return "", false
	}
	info, err := os.Lstat(p)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxBytes {
		return "", false
	}
	f, err := os.Open(p)
	if err != nil {
		return "", false
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxBytes))
	if err != nil {
		return "", false
	}
	for _, ln := range strings.Split(string(raw), "\n") {
		if t := strings.TrimSpace(ln); t != "" {
			return t, true
		}
	}
	return "", false
}

// stripSignedPlayPrefix normalizes /play/s/{exp}/{sig}/{path|id}/... into /play/{path|id}/...
func stripSignedPlayPrefix(line string) string {
	const marker = "/play/s/"
	idx := strings.Index(line, marker)
	if idx < 0 {
		return line
	}
	rest := line[idx+len(marker):]
	parts := strings.SplitN(rest, "/", 4)
	if len(parts) < 4 {
		return line
	}
	if parts[2] != "path" && parts[2] != "id" {
		return line
	}
	return line[:idx] + "/play/" + parts[2] + "/" + parts[3]
}
