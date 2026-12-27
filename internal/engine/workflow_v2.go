package engine

import (
	"bytes"
	"context"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func clonePlugins(src map[string]ResolvedPlugin) map[string]ResolvedPlugin {
	out := make(map[string]ResolvedPlugin, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

func resolveNodeEndpoint(ep *store.WorkflowEndpoint, prev *store.WorkflowEndpoint, fallbackID, fallbackPath string) (string, string) {
	if ep != nil {
		if ep.Mode == "prev" && prev != nil && prev.StorageID != "" {
			return prev.StorageID, cleanSlashPath(prev.Path)
		}
		if ep.StorageID != "" {
			return ep.StorageID, cleanSlashPath(ep.Path)
		}
	}
	if prev != nil && prev.StorageID != "" {
		return prev.StorageID, cleanSlashPath(prev.Path)
	}
	return fallbackID, cleanSlashPath(fallbackPath)
}

func cleanSlashPath(p string) string {
	s := strings.TrimSpace(strings.ReplaceAll(p, "\\", "/"))
	if s == "" {
		return "/"
	}
	if !strings.HasPrefix(s, "/") {
		s = "/" + s
	}
	return path.Clean(s)
}

func joinSubpath(base, sub string) string {
	if sub == "" {
		return cleanSlashPath(base)
	}
	return cleanSlashPath(path.Join(cleanSlashPath(base), strings.TrimPrefix(strings.ReplaceAll(sub, "\\", "/"), "/")))
}

// executeWorkflowV2 runs a canonical WorkflowSpec v2 node-by-node, passing each node's output
// to downstream nodes whose input.mode == "prev", with strict per-node modifier scoping.
func (r *Runner) executeWorkflowV2(
	ctx context.Context,
	p store.Pipeline,
	rec store.RunRecord,
	subpath string,
	forceOverwrite bool,
	overrides *RunOverrides,
) (retRec store.RunRecord) {
	start := time.Now()
	defer func() {
		if pv := recover(); pv != nil {
			errMsg := fmt.Sprintf("工作流执行发生内部异常：%v", pv)
			rec.Status = "error"
			rec.Fail++
			rec.ErrorMessage = errMsg
			rec.Detail = errMsg
			rec.Duration = time.Since(start).Round(time.Second).String()
			_ = r.db.FinishRun(rec)
			_ = r.db.UpdatePipelineStatus(p.ID, "error", "", "刚刚", "")
			r.emit("pipeline", map[string]any{"id": p.ID, "status": "error", "activeStep": ""})
			r.emit("run", rec)
			r.log(rec.ID, p.ID, p.Name, "err", errMsg)
			retRec = rec
		}
	}()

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
	}

	wf := NormalizePipelineWorkflow(p)
	sys, _ := r.db.GetSystemSettings()
	globalPlugins, _ := r.db.ListPlugins()
	basePlugins := EffectivePlugins(globalPlugins, p.PluginOverrides)

	// Inherit global default filter & safety policies when task override is off.
	if !p.Filter.Override {
		if sys.DefaultScanConc > 0 {
			p.Filter.ScanConc = sys.DefaultScanConc
		}
		if sys.DefaultSubConc > 0 {
			p.Filter.SubConc = sys.DefaultSubConc
		}
		if sys.DefaultDelayMs > 0 {
			p.Filter.DelayMs = sys.DefaultDelayMs
		}
		p.Filter.Jitter = sys.DefaultJitter
		if p.Filter.IgnoreRegex == "" && sys.DefaultIgnoreRegex != "" {
			p.Filter.IgnoreRegex = sys.DefaultIgnoreRegex
		}
		if strings.TrimSpace(p.Filter.MinSize) == "" && sys.MediaMinSizeMB > 0 {
			p.Filter.MinSize = strconv.Itoa(sys.MediaMinSizeMB)
			p.Filter.MinUnit = "MB"
		}
	}
	if !p.Safety.Override {
		p.Safety.BlockOnError = sys.DefaultBlockOnError
		p.Safety.BlockFlatConflict = sys.DefaultBlockFlatConflict
		if sys.DefaultMaxDeletePct > 0 {
			p.Safety.MaxDeletePct = sys.DefaultMaxDeletePct
		}
		if sys.DefaultMinFileCount > 0 {
			p.Safety.MinFileCount = sys.DefaultMinFileCount
		}
		if sys.DefaultGraceRuns > 0 {
			p.Safety.GraceRuns = sys.DefaultGraceRuns
		}
	}

	updateStep := func(step string) {
		_ = r.db.UpdatePipelineStatus(p.ID, "running", step, "正在运行", "")
		r.emit("pipeline", map[string]any{"id": p.ID, "status": "running", "activeStep": step})
	}

	openVerifiedStorage := func(stID, label string, applyMountGuard bool) (store.Storage, storage.Driver, bool) {
		st, err := r.db.GetStorage(stID, true)
		if err != nil {
			rec.Fail++
			r.log(rec.ID, p.ID, p.Name, "err", label+"存储不存在："+stID)
			return store.Storage{}, nil, false
		}
		if applyMountGuard && p.MountCheck && st.DriverType == "local" {
			st.MountGuard = true
			if p.MountFile != "" {
				st.Config.MountFile = p.MountFile
			}
		}
		drv, err := storage.OpenDriver(st)
		if err != nil {
			rec.Status = "offline"
			rec.Fail++
			rec.ErrorMessage = SanitizeErrForLog(err)
			r.log(rec.ID, p.ID, p.Name, "err", label+"打开存储失败："+rec.ErrorMessage)
			return store.Storage{}, nil, false
		}
		if _, perr := drv.Ping(ctx); perr != nil {
			rec.Status = "offline"
			rec.Fail++
			msg := label + "存储离线或防掉盘校验未通过：" + SanitizeErrForLog(perr)
			rec.ErrorMessage = msg
			_ = r.db.UpdateStorageHealth(st.ID, "offline", 0, SanitizeErrForLog(perr))
			r.log(rec.ID, p.ID, p.Name, "warn", msg)
			return store.Storage{}, nil, false
		}
		return st, drv, true
	}

	maxRetries := sys.MaxRetries
	if maxRetries < 0 {
		maxRetries = 0
	}

	var prevOut *store.WorkflowEndpoint
	executedLabels := make([]string, 0, len(wf.Nodes))
	subpathApplied := false

	for idx, node := range wf.Nodes {
		if !node.Enabled || ctx.Err() != nil {
			continue
		}

		// Per-node plugin & modifier scope.
		nodePlugins := clonePlugins(basePlugins)
		var sidecarCfg, coverCfg, cleanupCfg map[string]any
		hasSidecar, hasCover, hasCleanup := false, false, false

		for _, mod := range node.Modifiers {
			switch mod.Type {
			case "filename_fix":
				nodePlugins["ext_clean"] = ResolvedPlugin{ID: "ext_clean", Enabled: mod.Enabled, Config: mod.Config}
			case "strm_rename":
				nodePlugins["ext_name"] = ResolvedPlugin{ID: "ext_name", Enabled: mod.Enabled, Config: mod.Config}
			case "strm_rewrite":
				nodePlugins["ext_rewrite"] = ResolvedPlugin{ID: "ext_rewrite", Enabled: mod.Enabled, Config: mod.Config}
			case "iso_compat":
				nodePlugins["ext_iso"] = ResolvedPlugin{ID: "ext_iso", Enabled: mod.Enabled, Config: mod.Config}
			case "keyword_filter":
				nodePlugins["ext_skip"] = ResolvedPlugin{ID: "ext_skip", Enabled: mod.Enabled, Config: mod.Config}
			case "rate_limit":
				nodePlugins["ext_delay"] = ResolvedPlugin{ID: "ext_delay", Enabled: mod.Enabled, Config: mod.Config}
			case "sidecar_sync":
				if mod.Enabled {
					hasSidecar = true
					sidecarCfg = mod.Config
				}
			case "cover_extract":
				if mod.Enabled {
					hasCover = true
					coverCfg = mod.Config
				}
			case "source_cleanup":
				if mod.Enabled {
					hasCleanup = true
					cleanupCfg = mod.Config
				}
			}
		}

		// Apply single-run Webhook overrides after node modifiers.
		nodeP := p
		if overrides != nil {
			for k, v := range overrides.Plugins {
				en := true
				if b, ok := v["enabled"].(bool); ok {
					en = b
				}
				nodePlugins[k] = ResolvedPlugin{ID: k, Enabled: en, Config: v}
			}
			if overrides.MediaSizeMB != nil {
				nodeP.Filter.MinSize = strconv.Itoa(*overrides.MediaSizeMB)
				nodeP.Filter.MinUnit = "MB"
			}
		}

		switch node.Type {
		case "file_sync":
			updateStep("backup")
			executedLabels = append(executedLabels, "文件同步")
			inID, inPath := resolveNodeEndpoint(node.Input, prevOut, p.SrcStorage, p.SrcPath)
			outID, outPath := resolveNodeEndpoint(node.Output, nil, p.DstStorage, p.DstPath)
			if subpath != "" && !subpathApplied {
				inPath = joinSubpath(inPath, subpath)
				outPath = joinSubpath(outPath, subpath)
				subpathApplied = true
			}
			srcSt, srcDrv, ok1 := openVerifiedStorage(inID, "文件同步输入", true)
			if !ok1 {
				break
			}
			_, dstDrv, ok2 := openVerifiedStorage(outID, "文件同步输出", false)
			if !ok2 {
				break
			}
			writeMode := cfgStr(node.Config, "writeMode", p.Backup.WriteMode)
			if writeMode == "" {
				writeMode = "copy"
			}
			ifMissing := cfgBool(node.Config, "ifMissing", true)
			ifSizeDiff := cfgBool(node.Config, "ifSizeDiff", false)
			ifNewer := cfgBool(node.Config, "ifNewer", true)
			forceOv := forceOverwrite || cfgBool(node.Config, "forceOverwrite", false)
			slowMode := cfgBool(node.Config, "slowMode", false)
			workers := cfgInt(node.Config, "threads", 2)
			if slowMode || workers <= 0 {
				workers = 1
			}
			if workers > 8 {
				workers = 8
			}

			files, scanErr := walkStorage(ctx, srcDrv, inPath)
			if scanErr != nil {
				rec.Fail++
				r.log(rec.ID, p.ID, p.Name, "err", "扫描输入目录失败："+SanitizeErrForLog(scanErr))
				break
			}
			filtered := filterEntries(files, nodeP.Filter, nodePlugins["ext_skip"])
			r.log(rec.ID, p.ID, p.Name, "info", fmt.Sprintf("[节点 %d · 文件同步] %s → %s（%d 项，并发 %d）", idx+1, inPath, outPath, len(filtered), workers))

			var resMu sync.Mutex
			var okCnt, skipCnt, failCnt int
			var bytesSum int64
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
						rel := relUnderRoot(f.Path, inPath, f.Name)
						stateKey := fmt.Sprintf("v2:%s:%s", node.ID, rel)
						dstRel := cleanSlashPath(path.Join(outPath, rel))
						prevSize, prevMtime, seen := r.db.GetFileState(p.ID, stateKey)
						shouldSync := forceOv
						if !shouldSync {
							if ifMissing {
								if _, serr := dstDrv.Stat(ctx, dstRel); serr != nil {
									shouldSync = true
								}
							}
							if !shouldSync && !seen {
								shouldSync = true
							}
							if !shouldSync && seen {
								if ifSizeDiff && prevSize != f.SizeByte {
									shouldSync = true
								}
								if ifNewer && f.MtimeNs > prevMtime {
									shouldSync = true
								}
							}
						}
						if !shouldSync {
							resMu.Lock()
							skipCnt++
							resMu.Unlock()
							continue
						}

						var sz int64
						var localHash string
						done := false
						var lastErr error
						for attempt := 0; attempt <= maxRetries; attempt++ {
							rc, fileSize, oerr := srcDrv.OpenRead(ctx, f.Path)
							if oerr != nil {
								lastErr = oerr
							} else {
								if fileSize <= 0 {
									fileSize = f.SizeByte
								}
								_, werr := dstDrv.WriteStream(ctx, dstRel, fileSize, rc, forceOv || ifSizeDiff || ifNewer)
								_ = rc.Close()
								if werr == nil {
									sz = fileSize
									done = true
									break
								}
								lastErr = werr
							}
							if attempt < maxRetries {
								t := time.NewTimer(time.Duration(attempt+1) * 500 * time.Millisecond)
								select {
								case <-ctx.Done():
									t.Stop()
									lastErr = ctx.Err()
								case <-t.C:
								}
							}
						}
						ApplyDelay(ctx, nodePlugins["ext_delay"], nodeP.Filter.DelayMs, nodeP.Filter.Jitter)
						if !done {
							r.log(rec.ID, p.ID, p.Name, "err", "同步失败："+f.Name+" ("+SanitizeErrForLog(lastErr)+")")
							resMu.Lock()
							failCnt++
							resMu.Unlock()
							continue
						}
						_ = r.db.UpsertFileState(p.ID, stateKey, f.FileID, sz, f.MtimeNs, localHash, "SYNCED")
						if hasCleanup && srcSt.DriverType == "local" {
							if writeMode == "symlink" {
								r.log(rec.ID, p.ID, p.Name, "warn", "软链接模式下已跳过源盘延迟清理入队："+f.Name)
							} else {
								cleanDays := cfgInt(cleanupCfg, "cleanDays", 7)
								cleanBase := cfgStr(cleanupCfg, "cleanBase", "synced")
								baseTime := time.Now()
								if cleanBase == "created" && f.MtimeNs > 0 {
									baseTime = time.Unix(0, f.MtimeNs)
								}
								dueAt := baseTime.Add(time.Duration(max(0, cleanDays)) * 24 * time.Hour)
								if srcFull, serr := storage.SafeJoin(srcSt.Config.RootPath, f.Path); serr == nil {
									_, _ = r.db.EnqueueCleanup(store.CleanupItem{
										TaskID:       p.ID,
										Task:         p.Name,
										File:         srcFull,
										TargetRef:    outID + ":" + dstRel,
										ExpectedSize: sz,
										ExpectedHash: localHash,
										Due:          dueAt.Format(time.RFC3339),
										Status:       "ready",
										Reason:       "远端落盘完成，到期并双校验后安全清理",
									})
								}
							}
						}
						resMu.Lock()
						okCnt++
						bytesSum += sz
						resMu.Unlock()
					}
				}()
			}
		sendV2Loop:
			for _, f := range filtered {
				select {
				case <-ctx.Done():
					rec.Status = "cancelled"
					break sendV2Loop
				case jobs <- f:
				}
			}
			close(jobs)
			wg.Wait()
			rec.OK += okCnt
			rec.Skip += skipCnt
			rec.Fail += failCnt
			rec.BytesTotal += bytesSum
			prevOut = &store.WorkflowEndpoint{Mode: "explicit", StorageID: outID, Path: outPath}

		case "strm_gen":
			updateStep("strm")
			executedLabels = append(executedLabels, "STRM 生成")
			inID, inPath := resolveNodeEndpoint(node.Input, prevOut, p.SrcStorage, p.SrcPath)
			outID, outPath := resolveNodeEndpoint(node.Output, nil, p.DstStorage, p.DstPath)
			if subpath != "" && !subpathApplied {
				inPath = joinSubpath(inPath, subpath)
				outPath = joinSubpath(outPath, subpath)
				subpathApplied = true
			}
			_, srcDrv, ok1 := openVerifiedStorage(inID, "STRM 输入", true)
			if !ok1 {
				break
			}
			dstSt, dstDrv, ok2 := openVerifiedStorage(outID, "STRM 输出", false)
			if !ok2 {
				break
			}
			runP := nodeP
			runP.SrcStorage = inID
			runP.SrcPath = inPath
			runP.DstStorage = outID
			runP.DstPath = outPath
			if f := cfgStr(node.Config, "format", ""); f != "" {
				runP.Strm.Format = f
			}
			if cb := cfgStr(node.Config, "customBase", ""); cb != "" {
				runP.Strm.CustomBase = cb
			}
			if osrv := cfgStr(node.Config, "overrideServer", ""); osrv != "" {
				runP.Strm.OverrideServer = osrv
			}
			if st := cfgStr(node.Config, "structure", ""); st != "" {
				runP.Strm.Structure = st
			}
			if um := cfgStr(node.Config, "updateMode", ""); um != "" {
				runP.Strm.UpdateMode = um
				runP.Strm.SyncDeleteCloud = (um == "sync")
			}
			if _, ok := node.Config["dirTimeCheck"]; ok {
				runP.Strm.DirTimeCheck = cfgBool(node.Config, "dirTimeCheck", runP.Strm.DirTimeCheck)
			}
			if _, ok := node.Config["urlEncode"]; ok {
				runP.Strm.URLEncode = cfgBool(node.Config, "urlEncode", runP.Strm.URLEncode)
			} else {
				runP.Strm.URLEncode = sys.URLEncode
			}
			if _, ok := node.Config["bdmvMerge"]; ok {
				runP.Strm.BDMVMerge = cfgBool(node.Config, "bdmvMerge", runP.Strm.BDMVMerge)
			}
			if _, ok := node.Config["overwrite"]; ok {
				runP.Strm.Overwrite = cfgBool(node.Config, "overwrite", runP.Strm.Overwrite)
			}
			if _, ok := node.Config["keepLocalAsset"]; ok {
				runP.Strm.KeepLocalAsset = cfgBool(node.Config, "keepLocalAsset", runP.Strm.KeepLocalAsset)
				runP.Strm.KeepLocal = runP.Strm.KeepLocalAsset
			}
			if overrides != nil {
				if overrides.DirTimeCheck != nil {
					runP.Strm.DirTimeCheck = *overrides.DirTimeCheck
				}
				if overrides.Incremental != nil {
					if *overrides.Incremental {
						runP.Strm.UpdateMode = "incremental"
						runP.Strm.SyncDeleteCloud = false
					} else {
						runP.Strm.UpdateMode = "sync"
						runP.Strm.SyncDeleteCloud = true
					}
				}
				if overrides.KeepLocalAsset != nil {
					runP.Strm.KeepLocalAsset = *overrides.KeepLocalAsset
					runP.Strm.KeepLocal = *overrides.KeepLocalAsset
				}
				if overrides.URLEncode != nil {
					runP.Strm.URLEncode = *overrides.URLEncode
				}
				if len(overrides.MediaExts) > 0 {
					runP.Strm.MediaExts = overrides.MediaExts
				}
				if len(overrides.CopyExts) > 0 {
					runP.Strm.CopyExts = overrides.CopyExts
				}
			}
			if subpath != "" && runP.Strm.Structure == "flat" && runP.Strm.UpdateMode == "sync" {
				runP.Strm.UpdateMode = "incremental"
				runP.Strm.SyncDeleteCloud = false
			}
			r.log(rec.ID, p.ID, p.Name, "info", fmt.Sprintf("[节点 %d · STRM 生成] %s → %s（模式：%s）", idx+1, inPath, outPath, runP.Strm.Format))
			ss := r.ExecuteStrmModule(
				ctx, runP, &rec, inID, srcDrv, dstSt, dstDrv,
				inPath, outPath, nodePlugins,
				hasSidecar, sidecarCfg,
				hasCover, coverCfg,
				forceOverwrite,
			)
			rec.OK += ss.Created
			rec.Skip += ss.Skipped
			rec.Fail += ss.Failed
			if ss.ExtraSynced > 0 {
				r.log(rec.ID, p.ID, p.Name, "ok", fmt.Sprintf("已同步附属文件 %d 个", ss.ExtraSynced))
			}
			if ss.Deleted > 0 {
				r.log(rec.ID, p.ID, p.Name, "info", fmt.Sprintf("已安全清理过期 STRM %d 个", ss.Deleted))
			}
			if ss.CoversExtracted > 0 {
				r.log(rec.ID, p.ID, p.Name, "ok", fmt.Sprintf("已提取封面 %d 张", ss.CoversExtracted))
			}
			prevOut = &store.WorkflowEndpoint{Mode: "explicit", StorageID: outID, Path: outPath}

		case "metadata_scrape":
			updateStep("metadata")
			executedLabels = append(executedLabels, "自动刮削")
			inID, inPath := resolveNodeEndpoint(node.Input, prevOut, p.SrcStorage, p.SrcPath)
			outID, outPath := resolveNodeEndpoint(node.Output, prevOut, p.DstStorage, p.DstPath)
			if subpath != "" && !subpathApplied {
				inPath = joinSubpath(inPath, subpath)
				outPath = joinSubpath(outPath, subpath)
				subpathApplied = true
			}
			// Inherit defaults from ext_scrape plugin.
			scrapePlug := nodePlugins["ext_scrape"]
			src := cfgStr(node.Config, "source", cfgStr(scrapePlug.Config, "source", p.Metadata.Source))
			lang := cfgStr(node.Config, "lang", cfgStr(scrapePlug.Config, "lang", sys.TmdbLang))
			writeNfo := cfgBool(node.Config, "writeNfo", cfgBool(scrapePlug.Config, "writeNfo", true))
			downloadPoster := cfgBool(node.Config, "downloadPoster", cfgBool(scrapePlug.Config, "downloadPoster", true))
			keepExisting := cfgBool(node.Config, "keepExisting", cfgBool(scrapePlug.Config, "keepExisting", true))
			if !writeNfo && !downloadPoster {
				prevOut = &store.WorkflowEndpoint{Mode: "explicit", StorageID: outID, Path: outPath}
				continue
			}
			if src == "tmdb" && strings.TrimSpace(sys.TmdbAPIKey) == "" {
				rec.Fail++
				r.log(rec.ID, p.ID, p.Name, "warn", "未配置 TMDB API 密钥（请在「插件 → 媒体刮削」配置），跳过自动刮削")
				continue
			}
			_, srcDrv, ok1 := openVerifiedStorage(inID, "自动刮削输入", false)
			if !ok1 {
				break
			}
			_, dstDrv, ok2 := openVerifiedStorage(outID, "自动刮削输出", false)
			if !ok2 {
				break
			}
			files, ferr := walkStorage(ctx, srcDrv, inPath)
			if ferr != nil {
				rec.Fail++
				r.log(rec.ID, p.ID, p.Name, "err", "扫描刮削输入目录失败："+SanitizeErrForLog(ferr))
				continue
			}
			filtered := filterEntries(files, nodeP.Filter, nodePlugins["ext_skip"])
			for _, f := range filtered {
				if ctx.Err() != nil {
					break
				}
				if f.Kind != "video" && !strings.EqualFold(filepath.Ext(f.Name), ".strm") {
					continue
				}
				rel := relUnderRoot(f.Path, inPath, f.Name)
				stemRel := strings.TrimSuffix(rel, filepath.Ext(rel))
				nfoRel := cleanSlashPath(path.Join(outPath, stemRel+".nfo"))
				posterRel := cleanSlashPath(path.Join(outPath, stemRel+"-poster.jpg"))
				needNfo := writeNfo
				if needNfo && keepExisting {
					if _, serr := dstDrv.Stat(ctx, nfoRel); serr == nil {
						needNfo = false
					}
				}
				needPoster := downloadPoster
				if needPoster && keepExisting {
					if _, serr := dstDrv.Stat(ctx, posterRel); serr == nil {
						needPoster = false
					}
				}
				if !needNfo && !needPoster {
					rec.Skip++
					continue
				}
				title, year, season, ep, _ := ParseMediaInfo(normalizeMediaFilenameForParse(f.Name))
				mediaType := map[bool]string{true: "tv", false: "movie"}[ep > 0]
				var meta MediaIdentifyResult
				matched := false
				if src == "tmdb" {
					if res, err := IdentifyTMDB(ctx, sys.TmdbAPIKey, lang, sys.ProxyURL, mediaType, title, year); err == nil && len(res) > 0 {
						meta, matched = res[0], true
					}
				} else if src == "bangumi" {
					if res, err := IdentifyBangumi(ctx, sys.BangumiToken, sys.ProxyURL, title); err == nil && len(res) > 0 {
						meta, matched = res[0], true
					}
				}
				if !matched {
					rec.Fail++
					continue
				}
				didOK := false
				if needNfo {
					nfo := FormatStandardNFO(meta, season, ep)
					if _, werr := dstDrv.WriteStream(ctx, nfoRel, int64(len(nfo)), strings.NewReader(nfo), !keepExisting); werr != nil {
						rec.Fail++
					} else {
						didOK = true
					}
				}
				if needPoster && meta.PosterURL != "" {
					if imgData, derr := DownloadPosterImage(ctx, meta.PosterURL, sys.ProxyURL); derr != nil || len(imgData) == 0 {
						rec.Fail++
					} else if _, werr := dstDrv.WriteStream(ctx, posterRel, int64(len(imgData)), bytes.NewReader(imgData), !keepExisting); werr != nil {
						rec.Fail++
					} else {
						didOK = true
					}
				}
				if didOK {
					rec.OK++
				} else {
					rec.Skip++
				}
			}
			prevOut = &store.WorkflowEndpoint{Mode: "explicit", StorageID: outID, Path: outPath}

		case "metadata_complete":
			updateStep("metadata")
			executedLabels = append(executedLabels, "刮削补全")
			inID, inPath := resolveNodeEndpoint(node.Input, prevOut, p.DstStorage, p.DstPath)
			if subpath != "" && !subpathApplied {
				inPath = joinSubpath(inPath, subpath)
				subpathApplied = true
			}
			_, dstDrv, ok := openVerifiedStorage(inID, "刮削补全", false)
			if !ok {
				break
			}
			mergedCfg := cloneMap(nodePlugins["ext_complete"].Config)
			for k, v := range node.Config {
				mergedCfg[k] = v
			}
			filled, skipped, failed := RunMetadataComplete(ctx, dstDrv, inPath, sys, mergedCfg, nil)
			rec.OK += filled
			rec.Skip += skipped
			rec.Fail += failed
			r.log(rec.ID, p.ID, p.Name, "ok", fmt.Sprintf("[节点 %d · 刮削补全] %s：补齐 %d · 跳过 %d · 失败 %d", idx+1, inPath, filled, skipped, failed))
			prevOut = &store.WorkflowEndpoint{Mode: "explicit", StorageID: inID, Path: inPath}

		case "metadata_zh":
			updateStep("metadata")
			executedLabels = append(executedLabels, "元数据汉化")
			inID, inPath := resolveNodeEndpoint(node.Input, prevOut, p.DstStorage, p.DstPath)
			if subpath != "" && !subpathApplied {
				inPath = joinSubpath(inPath, subpath)
				subpathApplied = true
			}
			_, dstDrv, ok := openVerifiedStorage(inID, "元数据汉化", false)
			if !ok {
				break
			}
			mergedCfg := cloneMap(nodePlugins["ext_zh"].Config)
			for k, v := range node.Config {
				mergedCfg[k] = v
			}
			updated, skipped, failed := RunMetadataZh(ctx, dstDrv, inPath, sys, mergedCfg, nil)
			rec.OK += updated
			rec.Skip += skipped
			rec.Fail += failed
			r.log(rec.ID, p.ID, p.Name, "ok", fmt.Sprintf("[节点 %d · 元数据汉化] %s：更新 %d · 跳过 %d · 失败 %d", idx+1, inPath, updated, skipped, failed))
			prevOut = &store.WorkflowEndpoint{Mode: "explicit", StorageID: inID, Path: inPath}

		case "media_refresh":
			updateStep("refresh")
			executedLabels = append(executedLabels, "自动刷新")
			_, refreshPath := resolveNodeEndpoint(node.Input, prevOut, p.DstStorage, p.DstPath)
			servers, _ := r.db.ListMediaServers()
			targetServers := p.Refresh.Servers
			hasExplicitServers := false
			if rawVal, exists := node.Config["servers"]; exists && rawVal != nil {
				hasExplicitServers = true
				targetServers = nil
				switch lst := rawVal.(type) {
				case []any:
					for _, x := range lst {
						if s, ok := x.(string); ok && strings.TrimSpace(s) != "" {
							targetServers = append(targetServers, s)
						}
					}
				case []string:
					for _, s := range lst {
						if strings.TrimSpace(s) != "" {
							targetServers = append(targetServers, s)
						}
					}
				}
			}
			if hasExplicitServers && len(targetServers) == 0 {
				r.log(rec.ID, p.ID, p.Name, "info", "节点 [自动刷新] 未勾选任何服务器，已跳过")
				continue
			}
			if cfgStr(node.Config, "mode", p.Refresh.Mode) == "library" {
				refreshPath = ""
			}
			fnosPlugin := nodePlugins["ext_fnos"]
			refreshed := 0
			for _, srv := range servers {
				if len(targetServers) > 0 && !slices.Contains(targetServers, srv.Name) {
					continue
				}
				if srv.Type == "fnos" && fnosPlugin.Enabled {
					if err := NotifyFnosRefresh(ctx, fnosPlugin, srv, refreshPath); err != nil {
						rec.Fail++
						r.log(rec.ID, p.ID, p.Name, "warn", SanitizeErrForLog(err))
					} else {
						refreshed++
					}
					continue
				}
				if srv.Host == "" {
					continue
				}
				if err := TriggerMediaServerRefresh(ctx, srv, refreshPath); err != nil {
					rec.Fail++
					r.log(rec.ID, p.ID, p.Name, "warn", SanitizeErrForLog(err))
				} else {
					refreshed++
				}
			}
			r.log(rec.ID, p.ID, p.Name, "ok", fmt.Sprintf("[节点 %d · 自动刷新] 已通知 %d 台服务器", idx+1, refreshed))
		}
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
	rec.Detail = fmt.Sprintf("完成工作流 [%s]：成功 %d · 跳过 %d · 失败 %d", strings.Join(executedLabels, " → "), rec.OK, rec.Skip, rec.Fail)
	_ = r.db.FinishRun(rec)
	nextStatus := "idle"
	if rec.Status == "error" {
		nextStatus = "error"
	} else if rec.Status == "offline" {
		nextStatus = "offline"
	} else if !p.Enabled {
		nextStatus = "paused"
	}
	_ = r.db.UpdatePipelineStatus(p.ID, nextStatus, "", "刚刚", "")
	r.emit("pipeline", map[string]any{"id": p.ID, "status": nextStatus, "activeStep": ""})
	r.emit("run", rec)
	r.log(rec.ID, p.ID, p.Name, map[bool]string{true: "ok", false: "warn"}[rec.Fail == 0], rec.Detail)
	return rec
}
