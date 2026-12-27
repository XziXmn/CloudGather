package engine

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func newRunID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return "r_" + hex.EncodeToString(b)
}

// EventFunc pushes real-time updates to SSE subscribers.
type EventFunc func(eventType string, payload any)

// RunOverrides allows Webhook (e.g. SmartStrm a_task) to override per-run task options.
type RunOverrides struct {
	DirTimeCheck   *bool                     `json:"dir_time_check,omitempty"`
	Incremental    *bool                     `json:"incremental,omitempty"`
	KeepLocalAsset *bool                     `json:"keep_local_asset,omitempty"`
	Plugins        map[string]map[string]any `json:"plugins,omitempty"`
	MediaExts      []string                  `json:"media_ext,omitempty"`
	CopyExts       []string                  `json:"copy_ext,omitempty"`
	URLEncode      *bool                     `json:"url_encode,omitempty"`
	MediaSizeMB    *int                      `json:"media_size,omitempty"`
}

type queuedRun struct {
	ctx            context.Context
	pipelineID     string
	triggerSource  string
	subpath        string
	forceOverwrite bool
	overrides      *RunOverrides
	rec            store.RunRecord
}

// Runner orchestrates composable multi-module pipelines with per-task FIFO queueing.
type Runner struct {
	db      *store.DB
	emit    EventFunc
	mu      sync.Mutex
	running map[string]context.CancelFunc
	queues  map[string][]queuedRun
}

func NewRunner(db *store.DB, emit EventFunc) *Runner {
	if emit == nil {
		emit = func(string, any) {}
	}
	return &Runner{
		db:      db,
		emit:    emit,
		running: make(map[string]context.CancelFunc),
		queues:  make(map[string][]queuedRun),
	}
}

// IsRunning reports whether a pipeline is currently executing.
func (r *Runner) IsRunning(pipelineID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.running[pipelineID]
	return ok
}

// Cancel stops an active pipeline run cooperatively and marks queued DB rows cancelled.
func (r *Runner) Cancel(pipelineID string) bool {
	r.mu.Lock()
	dropped := r.queues[pipelineID]
	delete(r.queues, pipelineID)
	cancel, ok := r.running[pipelineID]
	r.mu.Unlock()

	for _, qr := range dropped {
		qr.rec.Status = "cancelled"
		qr.rec.Detail = "任务已手动取消（未开始执行）"
		_ = r.db.FinishRun(qr.rec)
	}
	if ok {
		cancel()
		return true
	}
	return len(dropped) > 0
}

// HasActiveRuns returns true if any pipeline is currently executing.
func (r *Runner) HasActiveRuns() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.running) > 0
}

// Run executes a pipeline asynchronously (queueing if already busy) or synchronously depending on syncMode.
func (r *Runner) Run(ctx context.Context, pipelineID, triggerSource, subpath string, forceOverwrite, syncMode bool) (store.RunRecord, error) {
	return r.RunWithOverrides(ctx, pipelineID, triggerSource, subpath, forceOverwrite, syncMode, nil)
}

// RunWithOverrides triggers a pipeline run with optional per-run Webhook parameter overrides.
func (r *Runner) RunWithOverrides(ctx context.Context, pipelineID, triggerSource, subpath string, forceOverwrite, syncMode bool, overrides *RunOverrides) (store.RunRecord, error) {
	p, err := r.db.GetPipeline(pipelineID)
	if err != nil {
		return store.RunRecord{}, err
	}
	rec := store.RunRecord{
		ID:            newRunID(),
		TaskID:        p.ID,
		TaskName:      p.Name,
		TriggerSource: triggerSource,
		Subpath:       subpath,
		Status:        "running",
		Start:         time.Now().Format(time.RFC3339),
	}

	r.mu.Lock()
	if _, busy := r.running[pipelineID]; busy {
		if syncMode {
			r.mu.Unlock()
			return store.RunRecord{}, fmt.Errorf("任务「%s」已在运行中", p.Name)
		}
		if len(r.queues[pipelineID]) >= 16 {
			r.mu.Unlock()
			return store.RunRecord{}, fmt.Errorf("任务「%s」排队已满（最多 16 项）", p.Name)
		}
		rec.Status = "queued"
		rec.Detail = "任务运行中，已自动加入串行队列"
		_ = r.db.CreateRun(rec)
		r.queues[pipelineID] = append(r.queues[pipelineID], queuedRun{
			ctx: ctx, pipelineID: pipelineID, triggerSource: triggerSource,
			subpath: subpath, forceOverwrite: forceOverwrite, overrides: overrides, rec: rec,
		})
		r.mu.Unlock()
		return rec, nil
	}
	runCtx, cancel := context.WithCancel(ctx)
	r.running[pipelineID] = cancel
	r.mu.Unlock()

	_ = r.db.CreateRun(rec)

	drainNext := func() {
		r.mu.Lock()
		q := r.queues[pipelineID]
		if len(q) == 0 {
			delete(r.running, pipelineID)
			r.mu.Unlock()
			return
		}
		next := q[0]
		r.queues[pipelineID] = q[1:]
		nextCtx, nextCancel := context.WithCancel(next.ctx)
		r.running[pipelineID] = nextCancel
		r.mu.Unlock()
		nextP, err := r.db.GetPipeline(pipelineID)
		if err != nil {
			next.rec.Status = "error"
			next.rec.Detail = "任务已不存在，排队项中止"
			_ = r.db.FinishRun(next.rec)
			r.mu.Lock()
			rem := r.queues[pipelineID]
			delete(r.queues, pipelineID)
			delete(r.running, pipelineID)
			r.mu.Unlock()
			for _, rq := range rem {
				rq.rec.Status = "cancelled"
				rq.rec.Detail = "任务已不存在"
				_ = r.db.FinishRun(rq.rec)
			}
			nextCancel()
			return
		}
		next.rec.Status = "running"
		_ = r.db.MarkRunRunning(next.rec.ID)
		go r.runLoop(nextCtx, nextCancel, nextP, next.rec, next.subpath, next.forceOverwrite, next.overrides)
	}

	if syncMode {
		res := r.execute(runCtx, p, rec, subpath, forceOverwrite, overrides)
		cancel()
		drainNext()
		return res, nil
	}
	go func() {
		_ = r.execute(runCtx, p, rec, subpath, forceOverwrite, overrides)
		cancel()
		drainNext()
	}()
	return rec, nil
}

func (r *Runner) runLoop(ctx context.Context, cancel context.CancelFunc, p store.Pipeline, rec store.RunRecord, subpath string, forceOverwrite bool, overrides *RunOverrides) {
	for {
		_ = r.execute(ctx, p, rec, subpath, forceOverwrite, overrides)
		cancel()
		r.mu.Lock()
		q := r.queues[p.ID]
		if len(q) == 0 {
			delete(r.running, p.ID)
			r.mu.Unlock()
			return
		}
		next := q[0]
		r.queues[p.ID] = q[1:]
		ctx, cancel = context.WithCancel(next.ctx)
		r.running[p.ID] = cancel
		r.mu.Unlock()
		nextP, err := r.db.GetPipeline(p.ID)
		if err != nil {
			next.rec.Status = "error"
			next.rec.Detail = "任务已不存在，排队项中止"
			_ = r.db.FinishRun(next.rec)
			r.mu.Lock()
			rem := r.queues[p.ID]
			delete(r.queues, p.ID)
			delete(r.running, p.ID)
			r.mu.Unlock()
			for _, rq := range rem {
				rq.rec.Status = "cancelled"
				rq.rec.Detail = "任务已不存在"
				_ = r.db.FinishRun(rq.rec)
			}
			cancel()
			return
		}
		p, rec, subpath, forceOverwrite, overrides = nextP, next.rec, next.subpath, next.forceOverwrite, next.overrides
		rec.Status = "running"
		_ = r.db.MarkRunRunning(rec.ID)
	}
}

func (r *Runner) log(runID, taskID, taskName, lvl, msg string) {
	line, err := r.db.AppendLog(runID, taskID, taskName, lvl, msg)
	if err == nil {
		r.emit("log", line)
	}
}

func (r *Runner) execute(ctx context.Context, p store.Pipeline, rec store.RunRecord, subpath string, forceOverwrite bool, overrides *RunOverrides) store.RunRecord {
	start := time.Now()
	if overrides != nil {
		if overrides.DirTimeCheck != nil {
			p.Strm.DirTimeCheck = *overrides.DirTimeCheck
		}
		if overrides.Incremental != nil {
			if *overrides.Incremental {
				p.Strm.UpdateMode = "incremental"
				p.Strm.SyncDeleteCloud = false
			} else {
				p.Strm.UpdateMode = "sync"
				p.Strm.SyncDeleteCloud = true
			}
		}
		if overrides.KeepLocalAsset != nil {
			p.Strm.KeepLocalAsset = *overrides.KeepLocalAsset
			p.Strm.KeepLocal = *overrides.KeepLocalAsset
		}
		if overrides.URLEncode != nil {
			p.Strm.URLEncode = *overrides.URLEncode
		}
		if len(overrides.MediaExts) > 0 {
			p.Strm.MediaExts = overrides.MediaExts
		}
		if len(overrides.CopyExts) > 0 {
			p.Strm.CopyExts = overrides.CopyExts
		}
		if overrides.MediaSizeMB != nil {
			p.Filter.MinSize = strconv.Itoa(*overrides.MediaSizeMB)
			p.Filter.MinUnit = "MB"
		}
		if len(overrides.Plugins) > 0 {
			if p.PluginOverrides == nil {
				p.PluginOverrides = make(map[string]map[string]any)
			}
			for k, v := range overrides.Plugins {
				p.PluginOverrides[k] = v
			}
		}
	}

	mods := NormalizePipelineModules(p)
	updateStep := func(step string) {
		_ = r.db.UpdatePipelineStatus(p.ID, "running", step, "正在运行", "")
		r.emit("pipeline", map[string]any{"id": p.ID, "status": "running", "activeStep": step})
	}

	srcSt, err := r.db.GetStorage(p.SrcStorage, true)
	if err != nil {
		rec.Status = "error"
		rec.ErrorMessage = "来源存储不存在"
		rec.Detail = rec.ErrorMessage
		rec.Duration = time.Since(start).Round(time.Second).String()
		_ = r.db.FinishRun(rec)
		_ = r.db.UpdatePipelineStatus(p.ID, "error", "", "刚刚", "")
		return rec
	}
	if p.MountCheck && srcSt.DriverType == "local" {
		srcSt.MountGuard = true
		if p.MountFile != "" {
			srcSt.Config.MountFile = p.MountFile
		}
	}
	srcDrv, err := storage.OpenDriver(srcSt)
	if err != nil {
		rec.Status = "offline"
		rec.ErrorMessage = err.Error()
		rec.Detail = rec.ErrorMessage
		_ = r.db.FinishRun(rec)
		_ = r.db.UpdatePipelineStatus(p.ID, "offline", "", "刚刚", "等待存储恢复")
		return rec
	}
	if _, err := srcDrv.Ping(ctx); err != nil {
		rec.Status = "offline"
		rec.ErrorMessage = "来源存储离线或防掉盘校验未通过，已自动暂停保护"
		rec.Detail = rec.ErrorMessage
		_ = r.db.UpdateStorageHealth(srcSt.ID, "offline", 0, err.Error())
		_ = r.db.UpdatePipelineStatus(p.ID, "offline", "", "刚刚", "等待存储恢复")
		_ = r.db.FinishRun(rec)
		r.log(rec.ID, p.ID, p.Name, "warn", rec.ErrorMessage)
		return rec
	}

	scanRoot := p.SrcPath
	if subpath != "" {
		for _, seg := range strings.Split(strings.ReplaceAll(subpath, "\\", "/"), "/") {
			if seg == ".." {
				rec.Status = "error"
				rec.ErrorMessage = "子目录路径不合法"
				rec.Detail = rec.ErrorMessage
				_ = r.db.FinishRun(rec)
				_ = r.db.UpdatePipelineStatus(p.ID, "error", "", "刚刚", "")
				return rec
			}
		}
		scanRoot = filepath.ToSlash(filepath.Join(p.SrcPath, subpath))
	}

	// Load and merge global plugins with task-level plugin overrides.
	globalPlugins, _ := r.db.ListPlugins()
	effPlugins := EffectivePlugins(globalPlugins, p.PluginOverrides)

	sys, _ := r.db.GetSystemSettings()
	// Inherit global default scan/filter & safety guardrails when task leaves fields unset.
	if p.Filter.ScanConc <= 0 {
		p.Filter.ScanConc = sys.DefaultScanConc
	}
	if p.Filter.SubConc <= 0 {
		p.Filter.SubConc = sys.DefaultSubConc
	}
	if p.Filter.DelayMs == 0 && sys.DefaultDelayMs > 0 {
		p.Filter.DelayMs = sys.DefaultDelayMs
	}
	if p.Filter.IgnoreRegex == "" && sys.DefaultIgnoreRegex != "" {
		p.Filter.IgnoreRegex = sys.DefaultIgnoreRegex
	}
	if p.Safety.MaxDeletePct <= 0 {
		p.Safety.MaxDeletePct = sys.DefaultMaxDeletePct
	}
	if p.Safety.MinFileCount <= 0 {
		p.Safety.MinFileCount = sys.DefaultMinFileCount
	}
	if p.Safety.GraceRuns <= 0 {
		p.Safety.GraceRuns = sys.DefaultGraceRuns
	}

	// Module flags from the dynamic workflow module list.
	_, hasBackup := HasModule(mods, "file_sync")
	strmMod, hasStrm := HasModule(mods, "strm_gen")
	sidecarMod, hasSidecar := HasModule(mods, "sidecar_sync")
	metaMod, hasMeta := HasModule(mods, "metadata_scrape")
	metaCompleteMod, hasMetaComplete := HasModule(mods, "metadata_complete")
	metaZhMod, hasMetaZh := HasModule(mods, "metadata_zh")
	coverMod, hasCover := HasModule(mods, "cover_extract")
	fixMod, hasFix := HasModule(mods, "filename_fix")
	renameMod, hasRename := HasModule(mods, "strm_rename")
	rewriteMod, hasRewrite := HasModule(mods, "strm_rewrite")
	isoMod, hasISO := HasModule(mods, "iso_compat")
	kwMod, hasKW := HasModule(mods, "keyword_filter")
	rateMod, hasRate := HasModule(mods, "rate_limit")
	refreshMod, hasRefresh := HasModule(mods, "media_refresh")
	cleanupMod, hasCleanup := HasModule(mods, "source_cleanup")

	// Apply inline module configs seamlessly onto effective options.
	fileSyncMod, hasFileSyncMod := HasModule(mods, "file_sync")
	if hasFileSyncMod && len(fileSyncMod.Config) > 0 {
		if wm := cfgStr(fileSyncMod.Config, "writeMode", ""); wm != "" {
			p.Backup.WriteMode = wm
		}
		if _, ok := fileSyncMod.Config["ifMissing"]; ok {
			p.Backup.IfMissing = cfgBool(fileSyncMod.Config, "ifMissing", p.Backup.IfMissing)
		}
		if _, ok := fileSyncMod.Config["ifSizeDiff"]; ok {
			p.Backup.IfSizeDiff = cfgBool(fileSyncMod.Config, "ifSizeDiff", p.Backup.IfSizeDiff)
		}
		if _, ok := fileSyncMod.Config["ifNewer"]; ok {
			p.Backup.IfNewer = cfgBool(fileSyncMod.Config, "ifNewer", p.Backup.IfNewer)
		}
		if _, ok := fileSyncMod.Config["forceOverwrite"]; ok {
			p.Backup.ForceOverwrite = cfgBool(fileSyncMod.Config, "forceOverwrite", p.Backup.ForceOverwrite)
		}
		if _, ok := fileSyncMod.Config["slowMode"]; ok {
			p.Backup.SlowMode = cfgBool(fileSyncMod.Config, "slowMode", p.Backup.SlowMode)
		}
		if th := cfgInt(fileSyncMod.Config, "threads", 0); th > 0 {
			p.Backup.Threads = th
		}
	}
	// Workflow rule modules directly override global plugin defaults (AI & workflow friendly).
	if hasFix {
		effPlugins["ext_clean"] = ResolvedPlugin{ID: "ext_clean", Enabled: true, Config: fixMod.Config}
	}
	if hasRename {
		effPlugins["ext_name"] = ResolvedPlugin{ID: "ext_name", Enabled: true, Config: renameMod.Config}
	}
	if hasRewrite {
		effPlugins["ext_rewrite"] = ResolvedPlugin{ID: "ext_rewrite", Enabled: true, Config: rewriteMod.Config}
	}
	if hasISO {
		effPlugins["ext_iso"] = ResolvedPlugin{ID: "ext_iso", Enabled: true, Config: isoMod.Config}
	}
	if hasKW {
		effPlugins["ext_skip"] = ResolvedPlugin{ID: "ext_skip", Enabled: true, Config: kwMod.Config}
	}
	if hasRate {
		effPlugins["ext_delay"] = ResolvedPlugin{ID: "ext_delay", Enabled: true, Config: rateMod.Config}
	}
	if hasStrm && len(strmMod.Config) > 0 {
		if f := cfgStr(strmMod.Config, "format", ""); f != "" {
			p.Strm.Format = f
		}
		if cb := cfgStr(strmMod.Config, "customBase", ""); cb != "" {
			p.Strm.CustomBase = cb
		}
		if osrv := cfgStr(strmMod.Config, "overrideServer", ""); osrv != "" {
			p.Strm.OverrideServer = osrv
		}
		if st := cfgStr(strmMod.Config, "structure", ""); st != "" {
			p.Strm.Structure = st
		}
		if um := cfgStr(strmMod.Config, "updateMode", ""); um != "" {
			p.Strm.UpdateMode = um
			p.Strm.SyncDeleteCloud = (um == "sync")
		}
		if _, ok := strmMod.Config["dirTimeCheck"]; ok {
			p.Strm.DirTimeCheck = cfgBool(strmMod.Config, "dirTimeCheck", p.Strm.DirTimeCheck)
		}
		if _, ok := strmMod.Config["urlEncode"]; ok {
			p.Strm.URLEncode = cfgBool(strmMod.Config, "urlEncode", p.Strm.URLEncode)
		}
		if _, ok := strmMod.Config["bdmvMerge"]; ok {
			p.Strm.BDMVMerge = cfgBool(strmMod.Config, "bdmvMerge", p.Strm.BDMVMerge)
		}
		if _, ok := strmMod.Config["overwrite"]; ok {
			p.Strm.Overwrite = cfgBool(strmMod.Config, "overwrite", p.Strm.Overwrite)
		}
		if _, ok := strmMod.Config["keepLocalAsset"]; ok {
			p.Strm.KeepLocalAsset = cfgBool(strmMod.Config, "keepLocalAsset", p.Strm.KeepLocalAsset)
			p.Strm.KeepLocal = p.Strm.KeepLocalAsset
		}
	}
	if hasCleanup {
		p.Backup.CleanEnabled = true
		p.Backup.CleanDays = cfgInt(cleanupMod.Config, "cleanDays", p.Backup.CleanDays)
		if cb := cfgStr(cleanupMod.Config, "cleanBase", ""); cb != "" {
			p.Backup.CleanBase = cb
		}
		p.Backup.RemoveEmptyParent = cfgBool(cleanupMod.Config, "removeEmptyParent", p.Backup.RemoveEmptyParent)
		p.Backup.MaxParentDepth = cfgInt(cleanupMod.Config, "maxParentDepth", p.Backup.MaxParentDepth)
		p.Backup.ForceRemoveNonEmpty = cfgBool(cleanupMod.Config, "forceRemoveNonEmpty", p.Backup.ForceRemoveNonEmpty)
	}

	executedLabels := make([]string, 0, len(mods))

	// Preserve subpath directory hierarchy on target & intermediate storage roots.
	effectiveTargetRoot := p.DstPath
	effectiveMidRoot := p.MidPath
	if subpath != "" {
		effectiveTargetRoot = filepath.ToSlash(filepath.Join(p.DstPath, subpath))
		if p.MidPath != "" {
			effectiveMidRoot = filepath.ToSlash(filepath.Join(p.MidPath, subpath))
		}
	}

	// Global settings already loaded above as sys.
	maxRetries := sys.MaxRetries
	if maxRetries < 0 {
		maxRetries = 0
	}

	// Step 1: File backup sync module (supports copy / atomic hardlink / symlink + worker pool + retries + due_at queue).
	if hasBackup {
		updateStep("backup")
		executedLabels = append(executedLabels, "备份同步")
		targetStID := p.DstStorage
		targetRoot := effectiveTargetRoot
		if hasStrm && p.MidStorage != "" {
			targetStID = p.MidStorage
			targetRoot = effectiveMidRoot
		}
		dstSt, dstErr := r.db.GetStorage(targetStID, true)
		var dstDrv storage.Driver
		if dstErr == nil {
			dstDrv, dstErr = storage.OpenDriver(dstSt)
		}
		if dstErr != nil {
			rec.Fail++
			r.log(rec.ID, p.ID, p.Name, "err", "目标存储不可用："+dstErr.Error())
		} else if _, pingErr := dstDrv.Ping(ctx); pingErr != nil {
			rec.Fail++
			_ = r.db.UpdateStorageHealth(dstSt.ID, "offline", 0, pingErr.Error())
			r.log(rec.ID, p.ID, p.Name, "err", "目标存储离线或防掉盘校验未通过，已阻断写入："+pingErr.Error())
		} else {
			files, scanErr := walkStorage(ctx, srcDrv, scanRoot)
			if scanErr != nil {
				rec.Fail++
				r.log(rec.ID, p.ID, p.Name, "err", "扫描来源目录失败："+scanErr.Error())
			} else {
				filtered := filterEntries(files, p.Filter, effPlugins["ext_skip"])
				r.log(rec.ID, p.ID, p.Name, "info", fmt.Sprintf("开始模块 [文件备份同步]：%s（共 %d 个候选文件，并发 %d）", scanRoot, len(filtered), max(1, p.Backup.Threads)))
				workers := p.Backup.Threads
				if p.Backup.SlowMode || workers <= 0 {
					workers = 1
				}
				if workers > 8 {
					workers = 8
				}
				type syncOutcome struct {
					ok    int
					skip  int
					fail  int
					bytes int64
				}
				var resMu sync.Mutex
				var total syncOutcome
				jobs := make(chan storage.Entry)
				var wg sync.WaitGroup
				for w := 0; w < workers; w++ {
					wg.Add(1)
					go func() {
						defer wg.Done()
						for f := range jobs {
							if ctx.Err() != nil {
								return
							}
							rel := relUnderRoot(f.Path, scanRoot, f.Name)
							// Keep file_states key stable relative to p.SrcPath even for subpath runs.
							stateKey := relUnderRoot(f.Path, p.SrcPath, f.Name)
							dstRel := filepath.ToSlash(filepath.Join(targetRoot, rel))
							prevSize, prevMtime, seen := r.db.GetFileState(p.ID, stateKey)
							shouldSync := forceOverwrite || p.Backup.ForceOverwrite
							if !shouldSync {
								if p.Backup.IfMissing {
									if _, serr := dstDrv.Stat(ctx, dstRel); serr != nil {
										shouldSync = true
									}
								}
								if !shouldSync && !seen {
									shouldSync = true
								}
								if !shouldSync && seen {
									if p.Backup.IfSizeDiff && prevSize != f.SizeByte {
										shouldSync = true
									}
									if p.Backup.IfNewer && f.MtimeNs > prevMtime {
										shouldSync = true
									}
								}
							}
							if !shouldSync {
								resMu.Lock()
								total.skip++
								resMu.Unlock()
								continue
							}
							var sz int64
							var localHash string
							var done bool
							if srcSt.DriverType == "local" {
								if resolvedSrc, serr := storage.SafeJoin(srcSt.Config.RootPath, f.Path); serr == nil {
									// Only hash local file when deferred cleanup verification is enabled.
									if p.Backup.CleanEnabled {
										localHash, _ = fileSHA256Ctx(ctx, resolvedSrc)
									}
									// Atomic temp-link + rename when both sides are local.
									if dstSt.DriverType == "local" && (p.Backup.WriteMode == "hardlink" || p.Backup.WriteMode == "symlink") {
										if resolvedDst, derr := storage.SafeJoin(dstSt.Config.RootPath, dstRel); derr == nil {
											_ = os.MkdirAll(filepath.Dir(resolvedDst), 0o755)
											tmpDst := fmt.Sprintf("%s.cirro_%d.tmp", resolvedDst, time.Now().UnixNano())
											_ = os.Remove(tmpDst)
											var linkErr error
											if p.Backup.WriteMode == "hardlink" {
												linkErr = os.Link(resolvedSrc, tmpDst)
											} else {
												linkErr = os.Symlink(resolvedSrc, tmpDst)
											}
											if linkErr == nil {
												if err := os.Rename(tmpDst, resolvedDst); err == nil {
													sz = f.SizeByte
													done = true
												} else {
													_ = os.Remove(tmpDst)
												}
											}
											if !done {
												r.log(rec.ID, p.ID, p.Name, "warn", "链接写入降级为复制："+f.Name)
											}
										}
									}
								}
							}
							var lastErr error
							if !done {
								for attempt := 0; attempt <= maxRetries; attempt++ {
									if ctx.Err() != nil {
										lastErr = ctx.Err()
										break
									}
									rc, readSz, err := srcDrv.OpenRead(ctx, f.Path)
									if err != nil {
										lastErr = err
									} else {
										sz = readSz
										_, werr := dstDrv.WriteStream(ctx, dstRel, sz, rc, forceOverwrite || p.Backup.ForceOverwrite)
										_ = rc.Close()
										lastErr = werr
									}
									ApplyDelay(ctx, effPlugins["ext_delay"], p.Filter.DelayMs, p.Filter.Jitter)
									if lastErr == nil {
										done = true
										break
									}
									if attempt < maxRetries {
										timer := time.NewTimer(time.Duration(attempt+1) * 300 * time.Millisecond)
										select {
										case <-ctx.Done():
											timer.Stop()
											lastErr = ctx.Err()
										case <-timer.C:
										}
									}
								}
							}
							if !done {
								r.log(rec.ID, p.ID, p.Name, "err", "同步失败："+f.Name+" ("+sanitizeErrForLog(lastErr)+")")
								resMu.Lock()
								total.fail++
								resMu.Unlock()
								continue
							}
							_ = r.db.UpsertFileState(p.ID, stateKey, f.FileID, f.SizeByte, f.MtimeNs, localHash, "SYNCED")
							if p.Backup.CleanEnabled && srcSt.DriverType == "local" {
								baseTime := time.Now()
								if p.Backup.CleanBase == "created" && f.MtimeNs > 0 {
									baseTime = time.Unix(0, f.MtimeNs)
								}
								dueAt := baseTime.Add(time.Duration(max(0, p.Backup.CleanDays)) * 24 * time.Hour)
								if srcFull, serr := storage.SafeJoin(srcSt.Config.RootPath, f.Path); serr == nil {
									_, _ = r.db.EnqueueCleanup(store.CleanupItem{
										TaskID:       p.ID,
										Task:         p.Name,
										File:         srcFull,
										TargetRef:    targetStID + ":" + dstRel,
										ExpectedSize: sz,
										ExpectedHash: localHash,
										Due:          dueAt.Format(time.RFC3339),
										Status:       "ready",
										Reason:       "远端落盘完成，到期并双校验后安全清理",
									})
								}
							}
							resMu.Lock()
							total.ok++
							total.bytes += sz
							resMu.Unlock()
						}
					}()
				}
				for _, f := range filtered {
					if ctx.Err() != nil {
						rec.Status = "cancelled"
						break
					}
					jobs <- f
				}
				close(jobs)
				wg.Wait()
				rec.OK += total.ok
				rec.Skip += total.skip
				rec.Fail += total.fail
				rec.BytesTotal += total.bytes
			}
		}
	}

	// Step 2: Full SmartStrm + V1 STRM generation module.
	if hasStrm && ctx.Err() == nil {
		updateStep("strm")
		executedLabels = append(executedLabels, "STRM 生成")
		strmSrcID := p.SrcStorage
		strmSrcDrv := srcDrv
		strmScanRoot := scanRoot
		if hasBackup && p.MidStorage != "" {
			if midSt, err := r.db.GetStorage(p.MidStorage, true); err == nil {
				if midDrv, err := storage.OpenDriver(midSt); err == nil {
					if _, perr := midDrv.Ping(ctx); perr == nil {
						strmSrcID = p.MidStorage
						strmSrcDrv = midDrv
						strmScanRoot = effectiveMidRoot
					} else {
						rec.Fail++
						r.log(rec.ID, p.ID, p.Name, "err", "中转存储离线，跳过 STRM 生成："+perr.Error())
						strmSrcDrv = nil
					}
				}
			}
		}
		dstSt, err := r.db.GetStorage(p.DstStorage, true)
		if err == nil && strmSrcDrv != nil {
			if dstDrv, err := storage.OpenDriver(dstSt); err == nil {
				// Disable sync deletion during partial subpath run in flat mode to prevent wiping other movies.
				runP := p
				if subpath != "" && runP.Strm.Structure == "flat" && runP.Strm.UpdateMode == "sync" {
					runP.Strm.UpdateMode = "incremental"
					runP.Strm.SyncDeleteCloud = false
				}
				r.log(rec.ID, p.ID, p.Name, "info", fmt.Sprintf("开始模块 [STRM 生成]（模式：%s，更新：%s）→ %s", runP.Strm.Format, runP.Strm.UpdateMode, effectiveTargetRoot))
				ss := r.ExecuteStrmModule(
					ctx, runP, &rec, strmSrcID, strmSrcDrv, dstSt, dstDrv,
					strmScanRoot, effectiveTargetRoot, effPlugins,
					hasSidecar, sidecarMod.Config,
					hasCover, coverMod.Config,
					forceOverwrite,
				)
				rec.OK += ss.Created
				rec.Skip += ss.Skipped
				rec.Fail += ss.Failed
				if ss.ExtraSynced > 0 {
					r.log(rec.ID, p.ID, p.Name, "ok", fmt.Sprintf("已同步刮削与字幕等附属文件 %d 个", ss.ExtraSynced))
				}
				if ss.Deleted > 0 {
					r.log(rec.ID, p.ID, p.Name, "info", fmt.Sprintf("同步生成已安全清理过期 STRM %d 个", ss.Deleted))
				}
				if ss.CoversExtracted > 0 {
					r.log(rec.ID, p.ID, p.Name, "ok", fmt.Sprintf("已提取视频封面 %d 张", ss.CoversExtracted))
				}
				if ss.SanitizedNames > 0 {
					r.log(rec.ID, p.ID, p.Name, "info", fmt.Sprintf("已修正非法文件名 %d 个", ss.SanitizedNames))
				}
			}
		}
	}

	// Step 3: Metadata scraping module (real TMDB/Bangumi + NFO + Poster download).
	if hasMeta && ctx.Err() == nil {
		updateStep("metadata")
		executedLabels = append(executedLabels, "影视刮削")
		src := cfgStr(metaMod.Config, "source", p.Metadata.Source)
		lang := cfgStr(metaMod.Config, "lang", p.Metadata.Lang)
		writeNfo := cfgBool(metaMod.Config, "writeNfo", p.Metadata.WriteNfo)
		downloadPoster := cfgBool(metaMod.Config, "downloadPoster", p.Metadata.DownloadPoster)
		keepExisting := cfgBool(metaMod.Config, "keepExisting", p.Metadata.KeepExisting)
		r.log(rec.ID, p.ID, p.Name, "info", fmt.Sprintf("开始模块 [影视识别与刮削]：%s（%s）", src, lang))
		if writeNfo || downloadPoster {
			if files, err := walkStorage(ctx, srcDrv, scanRoot); err == nil {
				filtered := filterEntries(files, p.Filter, effPlugins["ext_skip"])
				if dstSt, err := r.db.GetStorage(p.DstStorage, true); err == nil {
					if dstDrv, err := storage.OpenDriver(dstSt); err == nil {
						for _, f := range filtered {
							if ctx.Err() != nil {
								break
							}
							if f.Kind != "video" {
								continue
							}
							title, year, season, ep, _ := ParseMediaInfo(f.Name)
							meta := MediaIdentifyResult{
								Title:     title,
								Year:      year,
								MediaType: map[bool]string{true: "tv", false: "movie"}[ep > 0],
							}
							if src == "tmdb" && sys.TmdbAPIKey != "" {
								if res, err := IdentifyTMDB(ctx, sys.TmdbAPIKey, lang, sys.ProxyURL, meta.MediaType, title, year); err == nil && len(res) > 0 {
									meta = res[0]
								}
							} else if src == "bangumi" {
								if res, err := IdentifyBangumi(ctx, sys.BangumiToken, sys.ProxyURL, title); err == nil && len(res) > 0 {
									meta = res[0]
								}
							}
							rel := relUnderRoot(f.Path, scanRoot, f.Name)
							stemRel := strings.TrimSuffix(rel, filepath.Ext(rel))
							if writeNfo {
								nfoRel := filepath.ToSlash(filepath.Join(effectiveTargetRoot, stemRel+".nfo"))
								nfo := FormatStandardNFO(meta, season, ep)
								if _, werr := dstDrv.WriteStream(ctx, nfoRel, int64(len(nfo)), strings.NewReader(nfo), !keepExisting); werr != nil {
									rec.Fail++
								}
							}
							if downloadPoster && meta.PosterURL != "" {
								posterRel := filepath.ToSlash(filepath.Join(effectiveTargetRoot, stemRel+"-poster.jpg"))
								if keepExisting {
									if _, serr := dstDrv.Stat(ctx, posterRel); serr == nil {
										continue
									}
								}
								if imgData, derr := DownloadPosterImage(ctx, meta.PosterURL, sys.ProxyURL); derr == nil && len(imgData) > 0 {
									if _, werr := dstDrv.WriteStream(ctx, posterRel, int64(len(imgData)), bytes.NewReader(imgData), !keepExisting); werr != nil {
										rec.Fail++
									}
								}
							}
						}
					}
				}
			}
		}
	}

	// Step 3b: Metadata completion module (fill missing NFO/poster/fanart without overwriting).
	if hasMetaComplete && ctx.Err() == nil {
		updateStep("metadata")
		executedLabels = append(executedLabels, "刮削补全")
		r.log(rec.ID, p.ID, p.Name, "info", "开始模块 [刮削补全]")
		if dstSt, err := r.db.GetStorage(p.DstStorage, true); err == nil {
			if dstDrv, err := storage.OpenDriver(dstSt); err == nil {
				filled, skipped, failed := RunMetadataComplete(ctx, dstDrv, effectiveTargetRoot, sys, metaCompleteMod.Config, nil)
				rec.OK += filled
				rec.Skip += skipped
				rec.Fail += failed
				r.log(rec.ID, p.ID, p.Name, "ok", fmt.Sprintf("刮削补全完成：补齐 %d · 已有跳过 %d · 失败 %d", filled, skipped, failed))
			}
		}
	}

	// Step 3c: Metadata localization module (translate English NFO titles & plots to Chinese).
	if hasMetaZh && ctx.Err() == nil {
		updateStep("metadata")
		executedLabels = append(executedLabels, "元数据汉化")
		r.log(rec.ID, p.ID, p.Name, "info", "开始模块 [元数据汉化]")
		if dstSt, err := r.db.GetStorage(p.DstStorage, true); err == nil {
			if dstDrv, err := storage.OpenDriver(dstSt); err == nil {
				updated, skipped, failed := RunMetadataZh(ctx, dstDrv, effectiveTargetRoot, sys, metaZhMod.Config, nil)
				rec.OK += updated
				rec.Skip += skipped
				rec.Fail += failed
				r.log(rec.ID, p.ID, p.Name, "ok", fmt.Sprintf("元数据汉化完成：更新 %d · 跳过 %d · 失败 %d", updated, skipped, failed))
			}
		}
	}

	// Step 4: Media server targeted refresh module.
	if hasRefresh && ctx.Err() == nil {
		updateStep("refresh")
		executedLabels = append(executedLabels, "媒体服务器刷新")
		servers, _ := r.db.ListMediaServers()
		targetServers := p.Refresh.Servers
		if rawList, ok := refreshMod.Config["servers"].([]any); ok && len(rawList) > 0 {
			targetServers = make([]string, 0, len(rawList))
			for _, x := range rawList {
				if s, ok := x.(string); ok {
					targetServers = append(targetServers, s)
				}
			}
		}
		refreshMode := cfgStr(refreshMod.Config, "mode", p.Refresh.Mode)
		refreshPath := effectiveTargetRoot
		if refreshMode == "library" {
			refreshPath = ""
		}
		fnosPlugin := effPlugins["ext_fnos"]
		refreshed := 0
		for _, srv := range servers {
			if len(targetServers) > 0 && !slices.Contains(targetServers, srv.Name) {
				continue
			}
			if srv.Host == "" {
				continue
			}
			if srv.Type == "fnos" && fnosPlugin.Enabled {
				if err := NotifyFnosRefresh(ctx, fnosPlugin, srv, refreshPath); err != nil {
					r.log(rec.ID, p.ID, p.Name, "warn", err.Error())
				} else {
					refreshed++
				}
				continue
			}
			if err := TriggerMediaServerRefresh(ctx, srv, refreshPath); err == nil {
				refreshed++
			}
		}
		r.log(rec.ID, p.ID, p.Name, "ok", fmt.Sprintf("模块 [媒体服务器刷新] 已通知 %d 台服务器", refreshed))
	}

	if ctx.Err() != nil {
		rec.Status = "cancelled"
	} else if rec.Status == "running" {
		if rec.Fail > 0 {
			rec.Status = "error"
		} else {
			rec.Status = "ok"
		}
	}
	dur := time.Since(start)
	if dur < time.Second {
		rec.Duration = fmt.Sprintf("%d ms", dur.Milliseconds())
	} else {
		rec.Duration = dur.Round(time.Second).String()
	}
	rec.Detail = fmt.Sprintf("完成模块 [%s]：成功 %d · 跳过 %d · 失败 %d", strings.Join(executedLabels, " → "), rec.OK, rec.Skip, rec.Fail)
	_ = r.db.FinishRun(rec)
	nextStatus := "idle"
	if rec.Status == "error" {
		nextStatus = "error"
	} else if !p.Enabled {
		nextStatus = "paused"
	}
	_ = r.db.UpdatePipelineStatus(p.ID, nextStatus, "", "刚刚", "")
	r.emit("pipeline", map[string]any{"id": p.ID, "status": nextStatus, "activeStep": ""})
	r.emit("run", rec)
	r.log(rec.ID, p.ID, p.Name, map[bool]string{true: "ok", false: "warn"}[rec.Fail == 0], rec.Detail)
	return rec
}

var downloaderTempExts = []string{".!qb", ".part", ".crdownload", ".aria2", ".downloading", ".bc!", ".utpart", ".tmp"}

func isDownloaderTemp(name string) bool {
	low := strings.ToLower(name)
	for _, ext := range downloaderTempExts {
		if strings.HasSuffix(low, ext) {
			return true
		}
	}
	return false
}

func filterEntries(files []storage.Entry, f store.FilterOptions, skipPlugin ResolvedPlugin) []storage.Entry {
	var ignoreRe *regexp.Regexp
	if f.IgnoreRegex != "" {
		ignoreRe, _ = regexp.Compile(f.IgnoreRegex)
	}
	minB := parseSizeBytes(f.MinSize, f.MinUnit)
	maxB := parseSizeBytes(f.MaxSize, f.MaxUnit)
	out := make([]storage.Entry, 0, len(files))
	for _, it := range files {
		if it.IsDir || isDownloaderTemp(it.Name) {
			continue
		}
		if ignoreRe != nil && ignoreRe.MatchString(it.Path) {
			continue
		}
		if !ShouldKeepByKeywordFilter(it.Name, skipPlugin, f.SkipKeywords) {
			continue
		}
		if !matchExtFilter(it.Name, f.ExtMode, f.Exts) {
			continue
		}
		if minB > 0 && it.SizeByte > 0 && it.SizeByte < minB {
			continue
		}
		if maxB > 0 && it.SizeByte > maxB {
			continue
		}
		out = append(out, it)
	}
	return out
}

func relUnderRoot(fullPath, scanRoot, fallbackName string) string {
	return relUnderRootStrm(fullPath, scanRoot, fallbackName)
}

func walkStorage(ctx context.Context, d storage.Driver, root string) ([]storage.Entry, error) {
	visited := make(map[string]bool)
	return walkStorageDepth(ctx, d, root, 0, visited)
}

func walkStorageDepth(ctx context.Context, d storage.Driver, root string, depth int, visited map[string]bool) ([]storage.Entry, error) {
	if depth > 24 || visited[root] {
		return nil, nil
	}
	visited[root] = true
	items, err := d.List(ctx, root)
	if err != nil {
		return nil, err
	}
	out := make([]storage.Entry, 0, len(items))
	for _, it := range items {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		if it.IsDir {
			sub, err := walkStorageDepth(ctx, d, it.Path, depth+1, visited)
			if err != nil {
				return out, err
			}
			out = append(out, sub...)
		} else {
			out = append(out, it)
		}
	}
	return out, nil
}

func collectSkipWords(taskWords []string, plugins []store.PluginItem) []string {
	out := append([]string{}, taskWords...)
	for _, p := range plugins {
		if p.ID == "ext_skip" && p.Enabled {
			if raw, ok := p.Config["words"].(string); ok {
				for _, w := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == '，' }) {
					if t := strings.TrimSpace(w); t != "" {
						out = append(out, t)
					}
				}
			}
		}
	}
	return out
}

func shouldSkipByWord(name string, words []string) bool {
	low := strings.ToLower(name)
	for _, w := range words {
		if w != "" && strings.Contains(low, strings.ToLower(w)) {
			return true
		}
	}
	return false
}

func matchExtFilter(name, mode string, exts []string) bool {
	if mode == "" || mode == "all" || len(exts) == 0 {
		return true
	}
	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(name)), ".")
	found := false
	for _, e := range exts {
		if strings.TrimPrefix(strings.ToLower(strings.TrimSpace(e)), ".") == ext {
			found = true
			break
		}
	}
	if mode == "include" {
		return found
	}
	return !found
}

/* ---------------- Safety Gate & Verifier ---------------- */

// CheckSafetyGate evaluates the hard anti-accidental-deletion guardrails.
func CheckSafetyGate(totalExisting, deleteCount int, scanHadError, flatConflict bool, opts store.SafetyOptions) (bool, string) {
	if opts.BlockOnError && scanHadError {
		return false, "本次扫描存在异常或部分失败，已拦截删除操作"
	}
	if opts.BlockFlatConflict && flatConflict {
		return false, "检测到平铺目录重名冲突，已拦截删除操作"
	}
	if totalExisting >= opts.MinFileCount && opts.MinFileCount > 0 && opts.MaxDeletePct > 0 {
		pct := float64(deleteCount) * 100.0 / float64(totalExisting)
		if pct > float64(opts.MaxDeletePct) {
			return false, fmt.Sprintf("待删除比例 %.1f%% 超过安全上限 %d%%", pct, opts.MaxDeletePct)
		}
	}
	return true, ""
}

// VerifyAndDeleteCleanup verifies due time, symlink safety, local file size/hash AND remote target existence
// before removing a source file, then optionally cleans empty parent directories up to maxParentDepth.
// IMPORTANT: any failure reading/opening the remote target MUST block deletion (never fail-open).
func VerifyAndDeleteCleanup(db *store.DB, ids []int64) (deleted int, blocked int) {
	now := time.Now()
	for _, id := range ids {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		item, err := db.GetCleanupItem(id)
		if err != nil {
			cancel()
			continue
		}
		if item.Origin == "v1_legacy_frozen" {
			_ = db.UpdateCleanupStatus(id, "blocked", "来自旧版暂缓队列，需先人工确认")
			blocked++
			cancel()
			continue
		}
		// Enforce real RFC3339 due_at gating when set.
		if item.DueAtISO != "" {
			if dueTime, err := time.Parse(time.RFC3339, item.DueAtISO); err == nil && now.Before(dueTime) {
				_ = db.UpdateCleanupStatus(id, "blocked", fmt.Sprintf("尚未到期（将于 %s 到期）", dueTime.Format("2006-01-02 15:04")))
				blocked++
				continue
			}
		}
		linfo, err := os.Lstat(item.File)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				_ = db.UpdateCleanupStatus(id, "deleted", "本地文件已不存在")
			} else {
				_ = db.UpdateCleanupStatus(id, "blocked", "无法读取本地文件："+err.Error())
				blocked++
			}
			continue
		}
		if linfo.Mode()&os.ModeSymlink != 0 {
			_ = db.UpdateCleanupStatus(id, "blocked", "本地文件为软链接，已拦截删除")
			blocked++
			continue
		}
		if item.ExpectedSize > 0 && linfo.Size() != item.ExpectedSize {
			_ = db.UpdateCleanupStatus(id, "blocked", "本地文件大小已变化，疑似被替换，已拦截删除")
			blocked++
			continue
		}
		if item.ExpectedHash != "" {
			h, err := fileSHA256(item.File)
			if err != nil || h != item.ExpectedHash {
				_ = db.UpdateCleanupStatus(id, "blocked", "本地文件校验失败或哈希不符，已拦截删除")
				blocked++
				continue
			}
		}
		// Verify remote target exists and matches size — FAIL CLOSED on any error.
		if parts := strings.SplitN(item.TargetRef, ":", 2); len(parts) == 2 && parts[0] != "" {
			dstSt, err := db.GetStorage(parts[0], true)
			if err != nil {
				_ = db.UpdateCleanupStatus(id, "blocked", "目标存储不存在或已移除，已拦截删除")
				blocked++
				continue
			}
			drv, err := storage.OpenDriver(dstSt)
			if err != nil {
				_ = db.UpdateCleanupStatus(id, "blocked", "无法打开目标存储驱动，已拦截删除："+err.Error())
				blocked++
				continue
			}
			remoteEntry, serr := drv.Stat(ctx, parts[1])
			if serr != nil {
				_ = db.UpdateCleanupStatus(id, "blocked", "远端目标文件无法确认存在，已拦截删除："+serr.Error())
				blocked++
				continue
			}
			if item.ExpectedSize > 0 && remoteEntry.SizeByte > 0 && remoteEntry.SizeByte != item.ExpectedSize {
				_ = db.UpdateCleanupStatus(id, "blocked", "远端目标文件大小与源文件不一致，已拦截删除")
				blocked++
				continue
			}
		} else if item.TargetRef == "" {
			_ = db.UpdateCleanupStatus(id, "blocked", "缺少远端目标引用信息，已拦截删除")
			blocked++
			continue
		}
		if err := os.Remove(item.File); err != nil {
			_ = db.UpdateCleanupStatus(id, "blocked", "删除失败："+err.Error())
			blocked++
			continue
		}
		_ = db.UpdateCleanupStatus(id, "deleted", "已完成到期与双校验并安全清理")
		deleted++

		// Optionally remove empty parent directories up to maxParentDepth without crossing storage root.
		if p, err := db.GetPipeline(item.TaskID); err == nil && p.Backup.RemoveEmptyParent {
			depth := p.Backup.MaxParentDepth
			if depth <= 0 {
				depth = 2
			}
			srcRoot := ""
			if srcSt, err := db.GetStorage(p.SrcStorage, false); err == nil && srcSt.DriverType == "local" {
				srcRoot, _ = filepath.Abs(srcSt.Config.RootPath)
			}
			cur := filepath.Dir(item.File)
			for i := 0; i < depth; i++ {
				absCur, _ := filepath.Abs(cur)
				if srcRoot != "" {
					if rel, rerr := filepath.Rel(strings.ToLower(srcRoot), strings.ToLower(absCur)); rerr == nil && (rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))) {
						break
					}
				}
				entries, err := os.ReadDir(cur)
				if err != nil || len(entries) > 0 {
					break
				}
				if err := os.Remove(cur); err != nil {
					break
				}
				cur = filepath.Dir(cur)
			}
		}
		cancel()
	}
	return deleted, blocked
}

func fileSHA256Ctx(ctx context.Context, p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	buf := make([]byte, 64*1024)
	for {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		n, rerr := f.Read(buf)
		if n > 0 {
			_, _ = h.Write(buf[:n])
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return "", rerr
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func fileSHA256(p string) (string, error) {
	return fileSHA256Ctx(context.Background(), p)
}

/* ---------------- Local Media Library Auditor (MediaAssetGraph) ---------------- */

// AuditLocalLibrary scans a local directory for movies/episodes, duplicates, dead STRM links and unmatched items.
func AuditLocalLibrary(db *store.DB, rootDir string) ([]store.MediaAsset, map[string]int, error) {
	stats := map[string]int{"total": 0, "ok": 0, "duplicate": 0, "deadLink": 0, "unmatched": 0, "missing": 0}
	if rootDir == "" {
		return []store.MediaAsset{}, stats, nil
	}
	if _, err := os.Stat(rootDir); err != nil {
		return nil, stats, fmt.Errorf("媒体库目录不可访问: %w", err)
	}
	assets := make([]store.MediaAsset, 0)
	byTitleKey := make(map[string][]int)
	epTracker := make(map[string][]int)

	walkErr := filepath.WalkDir(rootDir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(d.Name()))
		if ext != ".strm" && ext != ".mkv" && ext != ".mp4" && ext != ".iso" {
			return nil
		}
		title, yearStr, season, ep, quality := ParseMediaInfo(d.Name())
		year, _ := strconv.Atoi(yearStr)
		state := "OK"
		detail := "正常"
		target := ""
		mtype := "movie"
		if ep > 0 {
			mtype = "episode"
			tk := fmt.Sprintf("%s|%d|S%02d", strings.ToLower(title), year, season)
			epTracker[tk] = append(epTracker[tk], ep)
		}
		if ext == ".strm" {
			raw, rerr := os.ReadFile(p)
			target = strings.TrimSpace(string(raw))
			if rerr != nil || target == "" || (!strings.HasPrefix(target, "http://") && !strings.HasPrefix(target, "https://") && !strings.HasPrefix(target, "file://")) {
				state = "DEAD_LINK"
				detail = "STRM 目标地址为空或格式无效"
			} else if strings.HasPrefix(target, "file://") {
				lp := strings.TrimPrefix(target, "file://")
				if _, serr := os.Stat(lp); serr != nil {
					state = "DEAD_LINK"
					detail = "本地目标文件已不存在"
				}
			}
		}
		if year == 0 && ep == 0 && state == "OK" {
			state = "UNMATCHED"
			detail = "缺少发行年份或剧集号，建议规范命名"
		}
		idx := len(assets)
		assets = append(assets, store.MediaAsset{
			MediaType:  mtype,
			Title:      title,
			Year:       year,
			SeasonNum:  season,
			EpisodeNum: ep,
			Quality:    quality,
			LocalPath:  p,
			StrmTarget: target,
			State:      state,
			Detail:     detail,
		})
		key := fmt.Sprintf("%s|%d|%d|%d", strings.ToLower(title), year, season, ep)
		byTitleKey[key] = append(byTitleKey[key], idx)
		return nil
	})
	if walkErr != nil {
		return nil, stats, fmt.Errorf("扫描媒体库失败，未覆盖原有巡检记录: %w", walkErr)
	}

	// Detect duplicate versions (e.g. 1080p & 2160p)
	for _, idxs := range byTitleKey {
		if len(idxs) > 1 {
			for _, i := range idxs {
				if assets[i].State == "OK" {
					assets[i].State = "DUPLICATE"
					assets[i].Detail = fmt.Sprintf("检测到 %d 个重复版本", len(idxs))
				}
			}
		}
	}

	// Detect missing episodes
	for tk, eps := range epTracker {
		sort.Ints(eps)
		if len(eps) < 2 {
			continue
		}
		seen := make(map[int]bool)
		for _, e := range eps {
			seen[e] = true
		}
		for e := eps[0]; e <= eps[len(eps)-1]; e++ {
			if !seen[e] {
				parts := strings.Split(tk, "|")
				seasonLabel := "S01"
				if len(parts) >= 3 && parts[2] != "" {
					seasonLabel = parts[2]
				}
				assets = append(assets, store.MediaAsset{
					MediaType: "episode",
					Title:     parts[0],
					State:     "MISSING",
					Detail:    fmt.Sprintf("疑似缺失 %sE%02d", seasonLabel, e),
					LocalPath: rootDir,
				})
			}
		}
	}

	for _, a := range assets {
		stats["total"]++
		switch a.State {
		case "OK":
			stats["ok"]++
		case "DUPLICATE":
			stats["duplicate"]++
		case "DEAD_LINK":
			stats["deadLink"]++
		case "UNMATCHED":
			stats["unmatched"]++
		case "MISSING":
			stats["missing"]++
		}
	}

	if err := db.ReplaceMediaAssets(assets); err != nil {
		return nil, stats, err
	}
	return assets, stats, nil
}

/* ---------------- Media Server Refresh ---------------- */

func TriggerMediaServerRefresh(ctx context.Context, srv store.MediaServer, targetPath string) error {
	base := strings.TrimRight(srv.Host, "/")
	if base == "" {
		return nil
	}
	c := &http.Client{Timeout: 8 * time.Second}
	var req *http.Request
	var err error
	switch srv.Type {
	case "emby", "jellyfin":
		if strings.TrimSpace(targetPath) != "" {
			body, _ := json.Marshal(map[string]any{
				"Updates": []map[string]string{{"Path": targetPath, "UpdateType": "Modified"}},
			})
			req, err = http.NewRequestWithContext(ctx, http.MethodPost, base+"/Library/Media/Updated", bytes.NewReader(body))
			if err == nil {
				req.Header.Set("Content-Type", "application/json")
			}
		} else {
			req, err = http.NewRequestWithContext(ctx, http.MethodPost, base+"/Library/Refresh", nil)
		}
	case "plex":
		req, err = http.NewRequestWithContext(ctx, http.MethodPost, base+"/library/sections/all/refresh", nil)
	case "fnos":
		body, _ := json.Marshal(map[string]any{"path": targetPath})
		req, err = http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/v1/library/refresh", bytes.NewReader(body))
		if err == nil {
			req.Header.Set("Content-Type", "application/json")
			if srv.APIKey != "" {
				req.Header.Set("Authorization", "Bearer "+srv.APIKey)
			}
		}
	default:
		req, err = http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/v1/library/refresh", nil)
	}
	if err != nil {
		return err
	}
	if srv.APIKey != "" && srv.Type != "fnos" {
		req.Header.Set("X-Emby-Token", srv.APIKey)
		req.Header.Set("X-Plex-Token", srv.APIKey)
	}
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("「%s」刷新失败（HTTP %d），请检查地址与 API 密钥", srv.Name, resp.StatusCode)
	}
	return nil
}

// TestMediaServer pings a configured media server to verify reachability and API key.
func TestMediaServer(ctx context.Context, srv store.MediaServer) (int64, error) {
	base := strings.TrimRight(srv.Host, "/")
	if base == "" {
		return 0, fmt.Errorf("未配置服务器地址")
	}
	endpoint := base + "/System/Info/Public"
	if srv.Type == "plex" {
		endpoint = base + "/identity"
	} else if srv.Type == "fnos" {
		endpoint = base + "/"
	}
	start := time.Now()
	c := &http.Client{Timeout: 6 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return 0, err
	}
	if srv.APIKey != "" {
		req.Header.Set("X-Emby-Token", srv.APIKey)
		req.Header.Set("X-Plex-Token", srv.APIKey)
	}
	resp, err := c.Do(req)
	if err != nil {
		return 0, err
	}
	_ = resp.Body.Close()
	if resp.StatusCode >= 400 {
		return 0, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return max(int64(1), time.Since(start).Milliseconds()), nil
}

/* ---------------- Hot SQLite Backup & Verify ---------------- */

func CreateBackup(db *store.DB, backupDir, version, note string) (store.BackupSnapshot, error) {
	if err := os.MkdirAll(backupDir, 0o755); err != nil {
		return store.BackupSnapshot{}, err
	}
	id := fmt.Sprintf("bk_%d_%d", time.Now().Unix(), time.Now().UnixNano()%100000)
	dst := filepath.Join(backupDir, id+".db")
	escaped := strings.ReplaceAll(filepath.ToSlash(dst), "'", "''")
	if _, err := db.SQL().Exec(fmt.Sprintf("VACUUM INTO '%s'", escaped)); err != nil {
		return store.BackupSnapshot{}, fmt.Errorf("vacuum into backup: %w", err)
	}
	info, err := os.Stat(dst)
	if err != nil {
		return store.BackupSnapshot{}, err
	}
	hash, err := fileSHA256(dst)
	if err != nil {
		return store.BackupSnapshot{}, err
	}
	if note == "" {
		note = "手动热快照"
	}
	snap := store.BackupSnapshot{
		ID:       id,
		Path:     dst,
		Ver:      version,
		SizeByte: info.Size(),
		SHA256:   hash,
		Note:     note,
		Verified: true,
		Time:     "刚刚",
		Size:     store.FormatBytes(info.Size()),
	}
	if err := db.SaveBackupMeta(snap); err != nil {
		return snap, err
	}
	return snap, nil
}

func VerifyBackup(db *store.DB, id string) (bool, string, error) {
	b, err := db.GetBackupByID(id)
	if err != nil {
		return false, "", err
	}
	hash, err := fileSHA256(b.Path)
	if err != nil {
		return false, "", err
	}
	if hash != b.SHA256 {
		return false, hash, nil
	}
	// Open strictly READ-ONLY so verifying never modifies the backup file or breaks SHA-256!
	roDSN := b.Path + "?mode=ro&immutable=1"
	roDB, err := sql.Open("sqlite", roDSN)
	if err != nil {
		return false, hash, err
	}
	defer roDB.Close()
	var integrity string
	if err := roDB.QueryRow(`PRAGMA integrity_check`).Scan(&integrity); err != nil || integrity != "ok" {
		return false, hash, err
	}
	return true, hash, nil
}

// RestoreBackup validates the target snapshot, creates a pre-restore safety backup,
// and restores core configuration/data tables atomically without dropping backup history.
func RestoreBackup(db *store.DB, runner *Runner, backupDir, version, id string) (store.BackupSnapshot, error) {
	if runner != nil && runner.HasActiveRuns() {
		return store.BackupSnapshot{}, fmt.Errorf("当前有正在运行的任务，请等待完成后再恢复备份")
	}
	ok, _, err := VerifyBackup(db, id)
	if err != nil {
		return store.BackupSnapshot{}, fmt.Errorf("校验备份失败: %w", err)
	}
	if !ok {
		return store.BackupSnapshot{}, fmt.Errorf("备份快照校验未通过（SHA-256 或完整性异常），已拒绝恢复")
	}
	b, err := db.GetBackupByID(id)
	if err != nil {
		return store.BackupSnapshot{}, err
	}
	// Always create a safety backup before modifying current state.
	preSnap, err := CreateBackup(db, backupDir, version, "恢复前自动保护快照（"+id+"）")
	if err != nil {
		return store.BackupSnapshot{}, fmt.Errorf("创建恢复前安全快照失败：%w", err)
	}

	escaped := strings.ReplaceAll(filepath.ToSlash(b.Path), "'", "''")
	if _, err := db.SQL().Exec(fmt.Sprintf("ATTACH DATABASE '%s' AS restore_src", escaped)); err != nil {
		return preSnap, fmt.Errorf("挂载备份快照失败: %w", err)
	}
	defer func() { _, _ = db.SQL().Exec("DETACH DATABASE restore_src") }()

	tx, err := db.SQL().Begin()
	if err != nil {
		return preSnap, err
	}
	defer func() { _ = tx.Rollback() }()
	tables := []string{"kv_config", "storages", "pipelines", "plugins", "media_assets", "deletion_queue", "file_states"}
	for _, tbl := range tables {
		if _, err := tx.Exec("DELETE FROM main." + tbl); err != nil {
			return preSnap, fmt.Errorf("清空表 %s 失败: %w", tbl, err)
		}
		if _, err := tx.Exec(fmt.Sprintf("INSERT INTO main.%s SELECT * FROM restore_src.%s", tbl, tbl)); err != nil {
			return preSnap, fmt.Errorf("恢复表 %s 失败: %w", tbl, err)
		}
	}
	if _, err := tx.Exec(`INSERT INTO media_assets_fts(media_assets_fts) VALUES('rebuild')`); err != nil {
		return preSnap, err
	}
	if err := tx.Commit(); err != nil {
		return preSnap, err
	}
	return preSnap, nil
}

// RewriteStrmContents replaces matching strings in all .strm files under dirPath and returns reversal map.
func RewriteStrmContents(dirPath, findText, replaceText string) (int, map[string]string, error) {
	if findText == "" {
		return 0, nil, fmt.Errorf("查找内容不能为空")
	}
	changed := 0
	undoMap := make(map[string]string)
	err := filepath.WalkDir(dirPath, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if strings.ToLower(filepath.Ext(d.Name())) != ".strm" {
			return nil
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		oldText := string(raw)
		if !strings.Contains(oldText, findText) {
			return nil
		}
		newText := strings.ReplaceAll(oldText, findText, replaceText)
		if err := os.WriteFile(p, []byte(newText), 0o644); err != nil {
			return err
		}
		undoMap[p] = oldText
		changed++
		return nil
	})
	return changed, undoMap, err
}

// ExportDiagnostics produces a sanitized diagnostic snapshot without any secrets.
func ExportDiagnostics(db *store.DB, version, dataDir string) ([]byte, error) {
	storages, _ := db.ListStorages(false)
	pipelines, _ := db.ListPipelines()
	runs, _ := db.ListRuns(50)
	plugins, _ := db.ListPlugins()
	sys, _ := db.GetSystemSettings()
	sys.AdminPassword = ""
	sys.WebhookToken = "[REDACTED]"
	if sys.TmdbAPIKey != "" {
		sys.TmdbAPIKey = "[REDACTED]"
	}
	if sys.BangumiToken != "" {
		sys.BangumiToken = "[REDACTED]"
	}
	if sys.ProxyURL != "" && strings.Contains(sys.ProxyURL, "@") {
		sys.ProxyURL = "[REDACTED_PROXY]"
	}
	for i := range plugins {
		if plugins[i].Config != nil {
			if tok, ok := plugins[i].Config["token"].(string); ok && tok != "" {
				plugins[i].Config["token"] = "[REDACTED]"
			}
		}
	}
	servers, _ := db.ListMediaServers()
	for i := range servers {
		if servers[i].APIKey != "" {
			servers[i].APIKey = "[REDACTED]"
		}
	}
	mw, _ := db.GetMediaWarpSettings()
	mw.SignSecret = "[REDACTED]"
	payload := map[string]any{
		"version":      version,
		"dataDir":      dataDir,
		"exportedAt":   time.Now().Format(time.RFC3339),
		"system":       sys,
		"mediawarp":    mw,
		"mediaServers": servers,
		"storages":     storages,
		"pipelines":    pipelines,
		"plugins":      plugins,
		"recentRuns":   runs,
	}
	return json.MarshalIndent(payload, "", "  ")
}
