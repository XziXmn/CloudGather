package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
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

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

// EventFunc pushes real-time updates to SSE subscribers.
type EventFunc func(eventType string, payload any)

// Runner orchestrates composable multi-step pipelines (backup / strm / metadata / refresh).
type Runner struct {
	db      *store.DB
	emit    EventFunc
	mu      sync.Mutex
	running map[string]context.CancelFunc
}

func NewRunner(db *store.DB, emit EventFunc) *Runner {
	if emit == nil {
		emit = func(string, any) {}
	}
	return &Runner{db: db, emit: emit, running: make(map[string]context.CancelFunc)}
}

// IsRunning reports whether a pipeline is currently executing.
func (r *Runner) IsRunning(pipelineID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.running[pipelineID]
	return ok
}

// Cancel stops an active pipeline run cooperatively.
func (r *Runner) Cancel(pipelineID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	cancel, ok := r.running[pipelineID]
	if ok {
		cancel()
		return true
	}
	return false
}

// Run executes a pipeline asynchronously or synchronously depending on syncMode.
func (r *Runner) Run(ctx context.Context, pipelineID, triggerSource, subpath string, forceOverwrite, syncMode bool) (store.RunRecord, error) {
	p, err := r.db.GetPipeline(pipelineID)
	if err != nil {
		return store.RunRecord{}, err
	}
	r.mu.Lock()
	if _, busy := r.running[pipelineID]; busy {
		r.mu.Unlock()
		return store.RunRecord{}, fmt.Errorf("任务「%s」已在运行中", p.Name)
	}
	runCtx, cancel := context.WithCancel(ctx)
	r.running[pipelineID] = cancel
	r.mu.Unlock()

	rec := store.RunRecord{
		ID:            fmt.Sprintf("r_%d", time.Now().UnixNano()%1_000_000_000),
		TaskID:        p.ID,
		TaskName:      p.Name,
		TriggerSource: triggerSource,
		Subpath:       subpath,
		Status:        "running",
		Start:         time.Now().Format(time.RFC3339),
	}
	_ = r.db.CreateRun(rec)

	exec := func() store.RunRecord {
		defer func() {
			r.mu.Lock()
			delete(r.running, pipelineID)
			r.mu.Unlock()
			cancel()
		}()
		return r.execute(runCtx, p, rec, subpath, forceOverwrite)
	}

	if syncMode {
		return exec(), nil
	}
	go exec()
	return rec, nil
}

func (r *Runner) log(runID, taskID, taskName, lvl, msg string) {
	line, err := r.db.AppendLog(runID, taskID, taskName, lvl, msg)
	if err == nil {
		r.emit("log", line)
	}
}

func (r *Runner) execute(ctx context.Context, p store.Pipeline, rec store.RunRecord, subpath string, forceOverwrite bool) store.RunRecord {
	start := time.Now()
	steps := p.Steps
	if len(steps) == 0 {
		steps = []string{"backup"}
	}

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
		rec.ErrorMessage = "来源存储离线，已自动暂停保护"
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

	// Collect files recursively from source
	files, scanErr := walkStorage(ctx, srcDrv, scanRoot)
	if scanErr != nil {
		rec.Status = "error"
		rec.ErrorMessage = scanErr.Error()
		rec.Detail = "扫描来源目录失败：" + scanErr.Error()
		_ = r.db.FinishRun(rec)
		_ = r.db.UpdatePipelineStatus(p.ID, "error", "", "刚刚", "")
		r.log(rec.ID, p.ID, p.Name, "err", rec.Detail)
		return rec
	}

	// Load active plugin middleware settings
	plugins, _ := r.db.ListPlugins()
	skipWords := collectSkipWords(p.Filter.SkipKeywords, plugins)
	var ignoreRe *regexp.Regexp
	if p.Filter.IgnoreRegex != "" {
		ignoreRe, _ = regexp.Compile(p.Filter.IgnoreRegex)
	}

	filtered := make([]storage.Entry, 0, len(files))
	for _, f := range files {
		if f.IsDir {
			continue
		}
		if ignoreRe != nil && ignoreRe.MatchString(f.Path) {
			rec.Skip++
			continue
		}
		if shouldSkipByWord(f.Name, skipWords) {
			rec.Skip++
			continue
		}
		if !matchExtFilter(f.Name, p.Filter.ExtMode, p.Filter.Exts) {
			rec.Skip++
			continue
		}
		filtered = append(filtered, f)
	}

	hasBackup := slices.Contains(steps, "backup")
	hasStrm := slices.Contains(steps, "strm")
	hasMeta := slices.Contains(steps, "metadata")
	hasRefresh := slices.Contains(steps, "refresh")

	// Step 1: Backup
	if hasBackup {
		updateStep("backup")
		r.log(rec.ID, p.ID, p.Name, "info", fmt.Sprintf("开始步骤 [备份]：%s（共 %d 个候选文件）", scanRoot, len(filtered)))
		targetStID := p.DstStorage
		targetRoot := p.DstPath
		if hasStrm && p.MidStorage != "" {
			targetStID = p.MidStorage
			targetRoot = p.MidPath
		}
		dstSt, err := r.db.GetStorage(targetStID, true)
		if err == nil {
			if dstDrv, err := storage.OpenDriver(dstSt); err == nil {
				for _, f := range filtered {
					if ctx.Err() != nil {
						rec.Status = "cancelled"
						break
					}
					rel := strings.TrimPrefix(strings.TrimPrefix(f.Path, scanRoot), "/")
					if rel == "" {
						rel = f.Name
					}
					prevSize, prevMtime, seen := r.db.GetFileState(p.ID, rel)
					if !forceOverwrite && !p.Backup.ForceOverwrite && seen && prevSize == f.SizeByte && prevMtime == f.MtimeNs {
						rec.Skip++
						continue
					}
					rc, sz, err := srcDrv.OpenRead(ctx, f.Path)
					if err != nil {
						rec.Fail++
						r.log(rec.ID, p.ID, p.Name, "err", "读取失败："+f.Name)
						continue
					}
					dstRel := filepath.ToSlash(filepath.Join(targetRoot, rel))
					_, werr := dstDrv.WriteStream(ctx, dstRel, sz, rc, forceOverwrite || p.Backup.ForceOverwrite)
					_ = rc.Close()
					if werr != nil {
						rec.Fail++
						r.log(rec.ID, p.ID, p.Name, "err", "写入失败："+f.Name+" ("+werr.Error()+")")
						continue
					}
					rec.OK++
					rec.BytesTotal += sz
					_ = r.db.UpsertFileState(p.ID, rel, f.FileID, f.SizeByte, f.MtimeNs, "", "SYNCED")
					if p.Backup.CleanEnabled {
						due := "已到期"
						if p.Backup.CleanDays > 0 {
							due = fmt.Sprintf("%d 天后到期", p.Backup.CleanDays)
						}
						srcFull := f.Path
						if srcSt.DriverType == "local" {
							if resolved, err := storage.SafeJoin(srcSt.Config.RootPath, f.Path); err == nil {
								srcFull = resolved
							}
						}
						_, _ = r.db.EnqueueCleanup(store.CleanupItem{
							TaskID:       p.ID,
							Task:         p.Name,
							File:         srcFull,
							TargetRef:    dstRel,
							ExpectedSize: sz,
							Due:          due,
							Status:       "ready",
							Reason:       "远端落盘完成，待复核后清理",
						})
					}
				}
			}
		}
	}

	// Step 2: STRM generation
	if hasStrm && ctx.Err() == nil {
		updateStep("strm")
		mw, _ := r.db.GetMediaWarpSettings()
		baseURL := strings.TrimRight(mw.BaseURL, "/")
		if p.Strm.OverrideServer != "" {
			baseURL = strings.TrimRight(p.Strm.OverrideServer, "/")
		} else if p.Strm.Format == "custom" && p.Strm.CustomBase != "" {
			baseURL = strings.TrimRight(p.Strm.CustomBase, "/")
		}
		strmSrcID := p.SrcStorage
		if hasBackup && p.MidStorage != "" {
			strmSrcID = p.MidStorage
		}
		dstSt, err := r.db.GetStorage(p.DstStorage, true)
		if err == nil {
			if dstDrv, err := storage.OpenDriver(dstSt); err == nil {
				r.log(rec.ID, p.ID, p.Name, "info", fmt.Sprintf("开始步骤 [STRM 生成] → %s", p.DstPath))
				for _, f := range filtered {
					if ctx.Err() != nil {
						rec.Status = "cancelled"
						break
					}
					if f.Kind != "video" || strings.HasSuffix(strings.ToLower(f.Name), ".strm") {
						continue
					}
					rel := relUnderRoot(f.Path, scanRoot, f.Name)
					outRel := rel
					if p.Strm.Structure == "flat" {
						outRel = f.Name
					}
					strmRel := filepath.ToSlash(filepath.Join(p.DstPath, strings.TrimSuffix(outRel, filepath.Ext(outRel))+".strm"))
					link := fmt.Sprintf("%s/play/path/%s/%s", baseURL, strmSrcID, strings.TrimPrefix(f.Path, "/"))
					if p.Strm.Format == "fileid" && f.FileID != "" {
						link = fmt.Sprintf("%s/play/id/%s/%s", baseURL, strmSrcID, f.FileID)
					}
					_, werr := dstDrv.WriteStream(ctx, strmRel, int64(len(link)), strings.NewReader(link), forceOverwrite || p.Strm.Overwrite)
					if werr != nil {
						rec.Fail++
						continue
					}
					rec.OK++
				}
			}
		}
	}

	// Step 3: Metadata update (NFO stub generation respecting keepExisting)
	if hasMeta && ctx.Err() == nil {
		updateStep("metadata")
		r.log(rec.ID, p.ID, p.Name, "info", fmt.Sprintf("开始步骤 [元数据更新]：%s（%s）", p.Metadata.Source, p.Metadata.Lang))
		if p.Metadata.WriteNfo {
			if dstSt, err := r.db.GetStorage(p.DstStorage, true); err == nil {
				if dstDrv, err := storage.OpenDriver(dstSt); err == nil {
					for _, f := range filtered {
						if f.Kind != "video" {
							continue
						}
						title, year, _, _, _ := ParseMediaInfo(f.Name)
						rel := strings.TrimPrefix(strings.TrimPrefix(f.Path, scanRoot), "/")
						if rel == "" {
							rel = f.Name
						}
						nfoRel := filepath.ToSlash(filepath.Join(p.DstPath, strings.TrimSuffix(rel, filepath.Ext(rel))+".nfo"))
						var tb strings.Builder
						_ = xml.EscapeText(&tb, []byte(title))
						nfo := fmt.Sprintf("<?xml version=\"1.0\" encoding=\"utf-8\"?>\n<movie><title>%s</title><year>%s</year></movie>\n", tb.String(), year)
						if _, werr := dstDrv.WriteStream(ctx, nfoRel, int64(len(nfo)), strings.NewReader(nfo), !p.Metadata.KeepExisting); werr != nil {
							rec.Fail++
						}
					}
				}
			}
		}
	}

	// Step 4: Media server refresh
	if hasRefresh && ctx.Err() == nil {
		updateStep("refresh")
		servers, _ := r.db.ListMediaServers()
		refreshed := 0
		for _, srv := range servers {
			if len(p.Refresh.Servers) > 0 && !slices.Contains(p.Refresh.Servers, srv.Name) {
				continue
			}
			if srv.Host == "" {
				continue
			}
			_ = TriggerMediaServerRefresh(ctx, srv, p.DstPath)
			refreshed++
		}
		r.log(rec.ID, p.ID, p.Name, "ok", fmt.Sprintf("步骤 [影库刷新] 已通知 %d 台影院服务器", refreshed))
	}

	if rec.Status == "running" {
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
	rec.Detail = fmt.Sprintf("完成步骤 [%s]：成功 %d · 跳过 %d · 失败 %d", strings.Join(steps, " → "), rec.OK, rec.Skip, rec.Fail)
	_ = r.db.FinishRun(rec)
	nextStatus := "idle"
	if rec.Status == "error" {
		nextStatus = "error"
	} else if !p.Enabled {
		nextStatus = "paused"
	}
	_ = r.db.UpdatePipelineStatus(p.ID, nextStatus, "", "刚刚", "")
	r.emit("pipeline", map[string]any{"id": p.ID, "status": nextStatus, "activeStep": ""})
	r.log(rec.ID, p.ID, p.Name, map[bool]string{true: "ok", false: "warn"}[rec.Fail == 0], rec.Detail)
	return rec
}

func relUnderRoot(fullPath, scanRoot, fallbackName string) string {
	cleanFull := filepath.ToSlash(filepath.Clean("/" + strings.TrimPrefix(fullPath, "/")))
	cleanRoot := strings.TrimSuffix(filepath.ToSlash(filepath.Clean("/"+strings.TrimPrefix(scanRoot, "/"))), "/")
	if cleanRoot != "" && cleanRoot != "/" && strings.HasPrefix(cleanFull, cleanRoot+"/") {
		return strings.TrimPrefix(cleanFull, cleanRoot+"/")
	}
	if cleanRoot == "/" {
		return strings.TrimPrefix(cleanFull, "/")
	}
	return fallbackName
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

// CheckSafetyGate evaluates the 5-fold anti-accidental-deletion rule.
func CheckSafetyGate(totalExisting, deleteCount int, scanHadError, flatConflict bool, opts store.SafetyOptions) (bool, string) {
	if opts.BlockOnError && scanHadError {
		return false, "本次扫描存在异常或部分失败，已拦截删除操作"
	}
	if opts.BlockFlatConflict && flatConflict {
		return false, "检测到扁平化输出同名冲突，已拦截删除操作"
	}
	if totalExisting >= opts.MinFileCount && opts.MinFileCount > 0 && opts.MaxDeletePct > 0 {
		pct := float64(deleteCount) * 100.0 / float64(totalExisting)
		if pct > float64(opts.MaxDeletePct) {
			return false, fmt.Sprintf("待删除比例 %.1f%% 超过安全上限 %d%%", pct, opts.MaxDeletePct)
		}
	}
	return true, ""
}

// VerifyAndDeleteCleanup verifies local file size/hash before removing a source file.
func VerifyAndDeleteCleanup(db *store.DB, ids []int64) (deleted int, blocked int) {
	for _, id := range ids {
		item, err := db.GetCleanupItem(id)
		if err != nil {
			continue
		}
		if item.Origin == "v1_legacy_frozen" {
			_ = db.UpdateCleanupStatus(id, "blocked", "来自旧版冻结队列，需先人工确认")
			blocked++
			continue
		}
		info, err := os.Stat(item.File)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				_ = db.UpdateCleanupStatus(id, "deleted", "本地文件已不存在")
			} else {
				_ = db.UpdateCleanupStatus(id, "blocked", "无法读取本地文件："+err.Error())
				blocked++
			}
			continue
		}
		if item.ExpectedSize > 0 && info.Size() != item.ExpectedSize {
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
		if err := os.Remove(item.File); err != nil {
			_ = db.UpdateCleanupStatus(id, "blocked", "删除失败："+err.Error())
			blocked++
			continue
		}
		_ = db.UpdateCleanupStatus(id, "deleted", "已完成校验并安全清理")
		deleted++
	}
	return deleted, blocked
}

func fileSHA256(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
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
				assets = append(assets, store.MediaAsset{
					MediaType: "episode",
					Title:     parts[0],
					State:     "MISSING",
					Detail:    fmt.Sprintf("疑似缺失 %sE%02d", parts[1], e),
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
	var endpoint string
	switch srv.Type {
	case "emby", "jellyfin":
		endpoint = base + "/Library/Refresh"
	case "plex":
		endpoint = base + "/library/sections/all/refresh"
	default:
		endpoint = base + "/api/v1/library/refresh"
	}
	c := &http.Client{Timeout: 8 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, nil)
	if err != nil {
		return err
	}
	if srv.APIKey != "" {
		req.Header.Set("X-Emby-Token", srv.APIKey)
		req.Header.Set("X-Plex-Token", srv.APIKey)
	}
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("%s refresh HTTP %d", srv.Name, resp.StatusCode)
	}
	_ = targetPath
	return nil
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
	bDB, err := store.Open(b.Path)
	if err != nil {
		return false, hash, err
	}
	defer bDB.Close()
	var integrity string
	if err := bDB.SQL().QueryRow(`PRAGMA integrity_check`).Scan(&integrity); err != nil || integrity != "ok" {
		return false, hash, err
	}
	return true, hash, nil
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
	if sys.ProxyURL != "" && strings.Contains(sys.ProxyURL, "@") {
		sys.ProxyURL = "[REDACTED_PROXY]"
	}
	mw, _ := db.GetMediaWarpSettings()
	mw.SignSecret = "[REDACTED]"
	payload := map[string]any{
		"version":   version,
		"dataDir":   dataDir,
		"exportedAt": time.Now().Format(time.RFC3339),
		"system":    sys,
		"mediawarp": mw,
		"storages":  storages,
		"pipelines": pipelines,
		"plugins":   plugins,
		"recentRuns": runs,
	}
	return json.MarshalIndent(payload, "", "  ")
}
