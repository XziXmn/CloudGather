package engine

import (
	"context"
	"fmt"
	"path"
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

func resolveNodeEndpoint(ep *store.WorkflowEndpoint, prev *store.WorkflowEndpoint, fallbackID, fallbackPath string) (string, string, bool) {
	if ep != nil {
		if ep.Mode == "prev" && prev != nil && prev.StorageID != "" {
			return prev.StorageID, cleanSlashPath(prev.Path), true
		}
		if ep.StorageID != "" {
			return ep.StorageID, cleanSlashPath(ep.Path), false
		}
	}
	if prev != nil && prev.StorageID != "" {
		return prev.StorageID, cleanSlashPath(prev.Path), true
	}
	return fallbackID, cleanSlashPath(fallbackPath), false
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
			r.emitRun(rec)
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
				rec.Duration = fmt.Sprintf("%d ms", time.Since(start).Milliseconds())
				_ = r.db.FinishRun(rec)
				_ = r.db.UpdatePipelineStatus(p.ID, "error", "", "刚刚", "")
				r.emit("pipeline", map[string]any{"id": p.ID, "status": "error", "activeStep": ""})
				r.emitRun(rec)
				r.log(rec.ID, p.ID, p.Name, "err", rec.ErrorMessage)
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
			rec.ErrorMessage = label + "存储不存在：" + stID
			r.log(rec.ID, p.ID, p.Name, "err", rec.ErrorMessage)
			return store.Storage{}, nil, false
		}
		if applyMountGuard && p.MountCheck && st.DriverType == "local" {
			st.MountGuard = true
			if p.MountFile != "" && st.Config.MountFile == "" {
				st.Config.MountFile = p.MountFile
			}
		}
		drv, err := storage.OpenDriverWithDB(r.db, st)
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
	} else if maxRetries > 20 {
		maxRetries = 20
	}

	var prevOut *store.WorkflowEndpoint
	prevFailed := false
	anyUpstreamExecuted := false
	anyUpstreamFailed := false
	anyIncomplete := false
	anySyncOrStrmChanged := 0
	strmNodeCount := 0
	for _, n := range wf.Nodes {
		if n.Enabled && n.Type == "strm_gen" {
			strmNodeCount++
		}
	}
	executedLabels := make([]string, 0, len(wf.Nodes))

	for idx, node := range wf.Nodes {
		if !node.Enabled || ctx.Err() != nil {
			continue
		}
		// Never silently fall back to legacy/root paths when an upstream action failed.
		if node.Input != nil && node.Input.Mode == "prev" && prevFailed {
			r.log(rec.ID, p.ID, p.Name, "warn", fmt.Sprintf("[节点 %d · %s] 因上游节点执行失败，已安全跳过", idx+1, node.Type))
			continue
		}

		// Per-node plugin & modifier scope.
		nodePlugins := clonePlugins(basePlugins)
		var sidecarCfg, coverCfg, cleanupCfg map[string]any
		hasSidecar, hasCover, hasCleanup := false, false, false

		mergePluginCfg := func(baseCfg, modCfg map[string]any) map[string]any {
			out := cloneMap(baseCfg)
			for k, v := range modCfg {
				if v != nil {
					out[k] = v
				}
			}
			return out
		}
		applyModPlugin := func(id string, mod store.WorkflowModifier, lockWhenGloballyOff bool) {
			cur, hasCur := basePlugins[id]
			en := mod.Enabled
			if lockWhenGloballyOff && hasCur && !cur.Enabled {
				en = false
			}
			nodePlugins[id] = ResolvedPlugin{ID: id, Enabled: en, Config: mergePluginCfg(cur.Config, mod.Config)}
		}
		for _, mod := range node.Modifiers {
			switch mod.Type {
			case "filename_fix":
				applyModPlugin("ext_clean", mod, false)
			case "strm_rename":
				applyModPlugin("ext_name", mod, false)
			case "strm_rewrite":
				applyModPlugin("ext_rewrite", mod, true)
			case "iso_compat":
				applyModPlugin("ext_iso", mod, false)
			case "keyword_filter":
				applyModPlugin("ext_skip", mod, false)
			case "rate_limit":
				applyModPlugin("ext_delay", mod, false)
			case "sidecar_sync":
				if mod.Enabled {
					hasSidecar = true
					sidecarCfg = mod.Config
				}
			case "cover_extract":
				if mod.Enabled {
					if cur, hasCur := basePlugins["ext_thumb"]; hasCur && !cur.Enabled {
						nodePlugins["ext_thumb"] = ResolvedPlugin{ID: "ext_thumb", Enabled: false, Config: cur.Config}
					} else {
						hasCover = true
						coverCfg = mod.Config
					}
				} else {
					nodePlugins["ext_thumb"] = ResolvedPlugin{ID: "ext_thumb", Enabled: false}
				}
			case "source_cleanup":
				if mod.Enabled {
					hasCleanup = true
					cleanupCfg = mod.Config
				}
			}
		}

		// Respect explicit task-level delay override when neither rate_limit modifier nor pluginOverride is set.
		hasRateLimitMod := false
		for _, mod := range node.Modifiers {
			if mod.Type == "rate_limit" {
				hasRateLimitMod = true
				break
			}
		}
		if p.Filter.Override && p.Filter.DelayMs > 0 && !hasRateLimitMod && p.PluginOverrides["ext_delay"] == nil {
			minD := p.Filter.DelayMs
			if p.Filter.Jitter {
				minD = p.Filter.DelayMs / 2
			}
			nodePlugins["ext_delay"] = ResolvedPlugin{
				ID:      "ext_delay",
				Enabled: true,
				Config:  map[string]any{"minMs": minD, "maxMs": p.Filter.DelayMs},
			}
		}

		// Apply single-run Webhook overrides after node modifiers (strictly filtered, never enables disabled plugins).
		nodeP := p
		if overrides != nil {
			nodePlugins = ApplyWebhookPluginOverrides(nodePlugins, overrides.Plugins)
			if overrides.MediaSizeMB != nil {
				mb := clampInt(*overrides.MediaSizeMB, 0, 102400)
				nodeP.Filter.MinSize = strconv.Itoa(mb)
				nodeP.Filter.MinUnit = "MB"
			}
		}

		switch node.Type {
		case "file_sync":
			updateStep("backup")
			executedLabels = append(executedLabels, "文件同步")
			inID, baseInPath, inFromPrev := resolveNodeEndpoint(node.Input, prevOut, p.SrcStorage, p.SrcPath)
			outFallbackID, outFallbackPath := p.DstStorage, p.DstPath
			if p.MidStorage != "" {
				outFallbackID, outFallbackPath = p.MidStorage, p.MidPath
			}
			var outPrev *store.WorkflowEndpoint
			if node.Output != nil && node.Output.Mode == "prev" {
				outPrev = prevOut
			}
			outID, outPath, outFromPrev := resolveNodeEndpoint(node.Output, outPrev, outFallbackID, outFallbackPath)
			inPath := baseInPath
			if subpath != "" {
				if !inFromPrev {
					inPath = joinSubpath(baseInPath, subpath)
				}
				if !outFromPrev {
					outPath = joinSubpath(outPath, subpath)
				}
			}
			srcSt, srcDrv, ok1 := openVerifiedStorage(inID, "文件同步输入", true)
			if !ok1 {
				prevFailed = true
				break
			}
			dstSt, dstDrv, ok2 := openVerifiedStorage(outID, "文件同步输出", true)
			if !ok2 {
				prevFailed = true
				break
			}
			writeMode := cfgNonEmptyStr(node.Config, "writeMode", p.Backup.WriteMode)
			if writeMode == "" {
				writeMode = "copy"
			}
			defIfMissing := p.Backup.IfMissing
			if !defIfMissing && !p.Backup.IfSizeDiff && !p.Backup.IfNewer && !p.Backup.ForceOverwrite {
				defIfMissing = true
			}
			ifMissing := cfgBool(node.Config, "ifMissing", defIfMissing)
			ifSizeDiff := cfgBool(node.Config, "ifSizeDiff", p.Backup.IfSizeDiff)
			ifNewer := cfgBool(node.Config, "ifNewer", p.Backup.IfNewer)
			forceOv := forceOverwrite || cfgBool(node.Config, "forceOverwrite", p.Backup.ForceOverwrite)
			slowMode := cfgBool(node.Config, "slowMode", p.Backup.SlowMode)
			workers := cfgInt(node.Config, "threads", max(1, p.Backup.Threads))
			if slowMode || workers <= 0 {
				workers = 1
			}
			if workers > 8 {
				workers = 8
			}

			files, scanErr := walkStorage(ctx, srcDrv, inPath)
			if scanErr != nil {
				rec.Fail++
				prevFailed = true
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
						stateRel := relUnderRoot(f.Path, baseInPath, f.Name)
						stateKey := fmt.Sprintf("v2:%s:%s", node.ID, stateRel)
						dstSubRel := rel
						if cleanPlug := nodePlugins["ext_clean"]; cleanPlug.Enabled {
							fixedBase := SanitizeFilenameText(
								path.Base(rel),
								cfgStr(cleanPlug.Config, "replace", "_"),
								cfgBool(cleanPlug.Config, "trim", true),
								cfgBool(cleanPlug.Config, "compatTruncate", true),
							)
							if fixedBase != "" {
								relDir := path.Dir(rel)
								if relDir == "." || relDir == "/" {
									dstSubRel = fixedBase
								} else {
									dstSubRel = path.Join(relDir, fixedBase)
								}
							}
						}
						dstRel := cleanSlashPath(path.Join(outPath, dstSubRel))
						act, observedDst, warnMsg, derr := decideSyncAction(ctx, dstDrv, dstRel, f, syncDecisionOpts{
							ifMissing:      ifMissing,
							ifSizeDiff:     ifSizeDiff,
							ifNewer:        ifNewer,
							forceOverwrite: forceOv,
						})
						if derr != nil {
							r.log(rec.ID, p.ID, p.Name, "err", "同步失败："+f.Name+" ("+SanitizeErrForLog(derr)+")")
							resMu.Lock()
							failCnt++
							resMu.Unlock()
							continue
						}
						if warnMsg != "" {
							r.log(rec.ID, p.ID, p.Name, "warn", warnMsg+"："+f.Name)
						}
						if act == syncSkip {
							resMu.Lock()
							skipCnt++
							resMu.Unlock()
							continue
						}

						shouldOv := act == syncOverwrite
						var precond storage.WritePrecondition
						if shouldOv && !forceOv && (observedDst.FileID != "" || observedDst.SizeByte > 0 || observedDst.MtimeNs > 0 || observedDst.Hash != "") {
							precond = storage.WritePrecondition{
								ExpectTargetVersion: true,
								ExpectedFileID:      observedDst.FileID,
								ExpectedSize:        observedDst.SizeByte,
								ExpectedMtimeNs:     observedDst.MtimeNs,
								ExpectedHash:        observedDst.Hash,
							}
						}
						var sz int64
						var localHash, targetHash, targetHashAlg string
						var streamOK bool
						var writtenEntry storage.Entry
						var lastErr error
						done := false
						skippedExisting := false
						blockedLink := false
						if srcSt.DriverType == "local" {
							if resolvedSrc, serr := storage.SafeJoin(srcSt.Config.RootPath, f.Path); serr == nil {
								if dstSt.DriverType == "local" && (writeMode == "hardlink" || writeMode == "symlink") {
									linked, skipEx, bErr, warnMsg := tryAtomicLocalLink(ctx, dstSt, dstDrv, resolvedSrc, dstRel, writeMode, shouldOv)
									if bErr != nil {
										lastErr = bErr
										blockedLink = true
									} else {
										if warnMsg != "" {
											r.log(rec.ID, p.ID, p.Name, "warn", warnMsg+"："+f.Name)
										}
										if skipEx {
											skippedExisting = true
											done = true
										} else if linked {
											sz = f.SizeByte
											done = true
										}
									}
								}
							}
						}
						if !done && !blockedLink {
							needHash := hasCleanup && srcSt.DriverType == "local" && writeMode != "symlink" && writeMode != "hardlink"
							upRes := copyStreamWithBinding(ctx, srcSt, dstSt, srcDrv, dstDrv, f, dstRel, shouldOv, needHash, precond, maxRetries, func(attempt int) {
								if attempt == 0 {
									return
								}
							})
							if upRes.warnMsg != "" {
								r.log(rec.ID, p.ID, p.Name, "warn", upRes.warnMsg+"："+f.Name)
							}
							if upRes.skippedExisting {
								skippedExisting = true
								done = true
							} else if upRes.err == nil {
								writtenEntry = upRes.written
								sz = upRes.size
								localHash = upRes.srcHash
								targetHash = upRes.targetHash
								targetHashAlg = upRes.targetHashAlg
								streamOK = upRes.streamOK
								done = true
							} else {
								lastErr = upRes.err
							}
						}
						if skippedExisting {
							resMu.Lock()
							skipCnt++
							resMu.Unlock()
							continue
						}
						ApplyDelay(ctx, nodePlugins["ext_delay"], nodeP.Filter.DelayMs, nodeP.Filter.Jitter)
						if !done {
							r.log(rec.ID, p.ID, p.Name, "err", "同步失败："+f.Name+" ("+SanitizeErrForLog(lastErr)+")")
							resMu.Lock()
							failCnt++
							resMu.Unlock()
							continue
						}
						stateSize := f.SizeByte
						if stateSize <= 0 {
							stateSize = sz
						}
						_ = r.db.UpsertFileState(p.ID, stateKey, f.FileID, stateSize, f.MtimeNs, localHash, "SYNCED")
						if hasCleanup && srcSt.DriverType == "local" {
							if writeMode == "symlink" || writeMode == "hardlink" {
								r.log(rec.ID, p.ID, p.Name, "warn", "链接模式下已跳过源盘延迟清理入队："+f.Name)
							} else if !streamOK || strings.TrimSpace(localHash) == "" || strings.TrimSpace(targetHash) == "" || strings.TrimSpace(targetHashAlg) == "" {
								r.log(rec.ID, p.ID, p.Name, "warn", "缺少可靠内容摘要一致性证明，已跳过延迟清理入队："+f.Name)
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
										TaskID:        p.ID,
										Task:          p.Name,
										File:          srcFull,
										TargetRef:     outID + ":" + dstRel,
										ExpectedSize:  sz,
										ExpectedHash:  localHash,
										SourceSize:    f.SizeByte,
										SourceMtimeNs: f.MtimeNs,
										SourceHash:    localHash,
										SourceHashAlg: "sha256",
										TargetFileID:  writtenEntry.FileID,
										TargetHash:    targetHash,
										TargetHashAlg: targetHashAlg,
										Due:           dueAt.Format(time.RFC3339),
										Status:        "ready",
										Reason:        "远端落盘完成，到期并双校验后安全清理",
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
			anyUpstreamExecuted = true
			anySyncOrStrmChanged += okCnt
			prevOut = &store.WorkflowEndpoint{Mode: "explicit", StorageID: outID, Path: outPath}
			if ctx.Err() != nil || (len(filtered) > 0 && okCnt == 0 && skipCnt == 0 && failCnt > 0) {
				prevFailed = true
				anyUpstreamFailed = true
			} else {
				prevFailed = false
			}

		case "strm_gen":
			updateStep("strm")
			executedLabels = append(executedLabels, "STRM 生成")
			inID, inPath, inFromPrev := resolveNodeEndpoint(node.Input, prevOut, p.SrcStorage, p.SrcPath)
			var outPrev *store.WorkflowEndpoint
			if node.Output != nil && node.Output.Mode == "prev" {
				outPrev = prevOut
			}
			outID, baseOutPath, outFromPrev := resolveNodeEndpoint(node.Output, outPrev, p.DstStorage, p.DstPath)
			outPath := baseOutPath
			scopePrefix := ""
			if subpath != "" {
				if !inFromPrev {
					inPath = joinSubpath(inPath, subpath)
				}
				if !outFromPrev {
					outPath = joinSubpath(baseOutPath, subpath)
					scopePrefix = subpath
				}
			}
			_, srcDrv, ok1 := openVerifiedStorage(inID, "STRM 输入", true)
			if !ok1 {
				prevFailed = true
				break
			}
			dstSt, dstDrv, ok2 := openVerifiedStorage(outID, "STRM 输出", true)
			if !ok2 {
				prevFailed = true
				break
			}
			runP := nodeP
			runP.SrcStorage = inID
			runP.SrcPath = inPath
			runP.DstStorage = outID
			runP.DstPath = outPath
			// Strict per-node sidecar scoping: only node modifier enables sidecar sync.
			if !hasSidecar {
				runP.Strm.Sub = false
				runP.Strm.Img = false
				runP.Strm.Nfo = false
				runP.Strm.Other = false
			}
			if f := cfgStr(node.Config, "format", ""); f != "" {
				runP.Strm.Format = f
			}
			// Isolate per-node customBase/overrideServer so multiple strm_gen nodes never leak values across each other.
			if rawCB, exists := node.Config["customBase"]; exists {
				if rawCB == nil {
					runP.Strm.CustomBase = ""
				} else {
					runP.Strm.CustomBase = strings.TrimSpace(fmt.Sprint(rawCB))
				}
			} else if strmNodeCount > 1 {
				runP.Strm.CustomBase = ""
			}
			if rawOS, exists := node.Config["overrideServer"]; exists {
				if rawOS == nil {
					runP.Strm.OverrideServer = ""
				} else {
					runP.Strm.OverrideServer = strings.TrimSpace(fmt.Sprint(rawOS))
				}
			} else if strmNodeCount > 1 {
				runP.Strm.OverrideServer = ""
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
			} else if !p.Strm.URLEncode {
				runP.Strm.URLEncode = sys.URLEncode
			}
			if _, ok := node.Config["bdmvMerge"]; ok {
				runP.Strm.BDMVMerge = cfgBool(node.Config, "bdmvMerge", runP.Strm.BDMVMerge)
			}
			if _, ok := node.Config["overwrite"]; ok {
				runP.Strm.Overwrite = cfgBool(node.Config, "overwrite", runP.Strm.Overwrite)
			}
			if _, ok := node.Config["compareContent"]; ok {
				runP.Strm.CompareContent = cfgBool(node.Config, "compareContent", runP.Strm.CompareContent)
			}
			if _, ok := node.Config["preserveMtime"]; ok {
				runP.Strm.PreserveMtime = cfgBool(node.Config, "preserveMtime", runP.Strm.PreserveMtime)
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
					} else if runP.Strm.UpdateMode != "incremental" {
						// Never let external webhook overrides downgrade an incremental task into destructive sync-delete mode.
						runP.Strm.UpdateMode = "sync"
						runP.Strm.SyncDeleteCloud = true
					}
				}
				if overrides.KeepLocalAsset != nil {
					if *overrides.KeepLocalAsset {
						runP.Strm.KeepLocalAsset = true
						runP.Strm.KeepLocal = true
					}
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
				if hasWebhookFilterOverride(overrides) {
					// Never allow single-run webhook filter overrides to trigger sync deletions.
					runP.Strm.UpdateMode = "incremental"
					runP.Strm.SyncDeleteCloud = false
				}
			}
			if subpath != "" && runP.Strm.Structure == "flat" && runP.Strm.UpdateMode == "sync" {
				runP.Strm.UpdateMode = "incremental"
				runP.Strm.SyncDeleteCloud = false
			}
			scopeKey := p.ID
			if strmNodeCount > 1 && strings.TrimSpace(node.ID) != "" {
				scopeKey = p.ID + "::" + strings.TrimSpace(node.ID)
			}
			stateBaseDir := ""
			if scopePrefix != "" && dstSt.DriverType == "local" && dstSt.Config.RootPath != "" {
				if j, jerr := storage.SafeJoin(dstSt.Config.RootPath, baseOutPath); jerr == nil {
					stateBaseDir = j
				}
			}
			r.log(rec.ID, p.ID, p.Name, "info", fmt.Sprintf("[节点 %d · STRM 生成] %s → %s（模式：%s）", idx+1, inPath, outPath, runP.Strm.Format))
			ss := r.ExecuteStrmModuleWithScope(
				ctx, runP, &rec, inID, srcDrv, dstSt, dstDrv,
				inPath, outPath, nodePlugins,
				hasSidecar, sidecarCfg,
				hasCover, coverCfg,
				forceOverwrite,
				scopeKey, scopePrefix, stateBaseDir,
			)
			rec.OK += ss.Created
			rec.Skip += ss.Skipped
			rec.Fail += ss.Failed
			anyUpstreamExecuted = true
			strmChanged := ss.Created + ss.Deleted + ss.ExtraSynced + ss.CoversExtracted
			anySyncOrStrmChanged += strmChanged
			if ss.ScanIncomplete {
				anyIncomplete = true
				rec.Fail++
			}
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
			prevFailed = ctx.Err() != nil || ss.ScanIncomplete || (ss.Failed > 0 && ss.Created == 0 && ss.Skipped == 0)
			if prevFailed {
				anyUpstreamFailed = true
			}

		case "metadata_scrape":
			updateStep("metadata")
			executedLabels = append(executedLabels, "自动刮削")
			inID, inPath, inFromPrev := resolveNodeEndpoint(node.Input, prevOut, p.SrcStorage, p.SrcPath)
			outID, outPath, outFromPrev := resolveNodeEndpoint(node.Output, prevOut, p.DstStorage, p.DstPath)
			if subpath != "" {
				if !inFromPrev {
					inPath = joinSubpath(inPath, subpath)
				}
				if !outFromPrev {
					outPath = joinSubpath(outPath, subpath)
				}
			}
			// Inherit defaults from filtered nodePlugins["ext_scrape"]; never bypass global disabled switch.
			scrapePlug := nodePlugins["ext_scrape"]
			if scrapePlug.ID != "" && !scrapePlug.Enabled {
				r.log(rec.ID, p.ID, p.Name, "info", "全局插件「元数据管理」已停用，跳过自动刮削节点")
				continue
			}
			scrapeCfg := cloneMap(scrapePlug.Config)
			for k, v := range node.Config {
				scrapeCfg[k] = v
			}
			if strings.TrimSpace(cfgStr(scrapeCfg, "source", "")) == "" {
				scrapeCfg["source"] = cfgNonEmptyStr(map[string]any{"source": p.Metadata.Source}, "source", "tmdb")
			}
			if strings.TrimSpace(cfgStr(scrapeCfg, "lang", "")) == "" {
				scrapeCfg["lang"] = cfgNonEmptyStr(map[string]any{"lang": p.Metadata.Lang}, "lang", sys.TmdbLang)
			}
			_, srcDrv, ok1 := openVerifiedStorage(inID, "自动刮削输入", true)
			if !ok1 {
				prevFailed = true
				break
			}
			_, dstDrv, ok2 := openVerifiedStorage(outID, "自动刮削输出", true)
			if !ok2 {
				prevFailed = true
				break
			}
			okCnt, skipCnt, failCnt := RunMetadataScrape(ctx, r.db, srcDrv, inPath, dstDrv, outPath, sys, scrapeCfg, nodeP.Filter, nodePlugins["ext_skip"], func(level, msg string) {
				r.log(rec.ID, p.ID, p.Name, level, msg)
			})
			rec.OK += okCnt
			rec.Skip += skipCnt
			rec.Fail += failCnt
			anyUpstreamExecuted = true
			anySyncOrStrmChanged += okCnt
			prevOut = &store.WorkflowEndpoint{Mode: "explicit", StorageID: outID, Path: outPath}
			prevFailed = ctx.Err() != nil || (failCnt > 0 && okCnt == 0 && skipCnt == 0)
			if prevFailed {
				anyUpstreamFailed = true
			}

		case "metadata_complete":
			updateStep("metadata")
			executedLabels = append(executedLabels, "刮削补全")
			inID, inPath, inFromPrev := resolveNodeEndpoint(node.Input, prevOut, p.DstStorage, p.DstPath)
			if subpath != "" && !inFromPrev {
				inPath = joinSubpath(inPath, subpath)
			}
			_, dstDrv, ok := openVerifiedStorage(inID, "刮削补全", true)
			if !ok {
				prevFailed = true
				break
			}
			compPlug := nodePlugins["ext_complete"]
			if compPlug.ID != "" && !compPlug.Enabled {
				r.log(rec.ID, p.ID, p.Name, "info", "全局插件「刮削补全」已停用，跳过刮削补全节点")
				continue
			}
			mergedCfg := cloneMap(compPlug.Config)
			if scrapeCfg := nodePlugins["ext_scrape"].Config; scrapeCfg != nil {
				inheritMetaEnhanceConfig(mergedCfg, scrapeCfg)
			}
			for k, v := range node.Config {
				mergedCfg[k] = v
			}
			if strings.TrimSpace(cfgStr(mergedCfg, "source", "")) == "" {
				mergedCfg["source"] = "tmdb"
			}
			filled, skipped, failed := RunMetadataCompleteWithFilter(ctx, r.db, dstDrv, inPath, sys, mergedCfg, nodeP.Filter, nodePlugins["ext_skip"], nil)
			rec.OK += filled
			rec.Skip += skipped
			rec.Fail += failed
			anyUpstreamExecuted = true
			anySyncOrStrmChanged += filled
			r.log(rec.ID, p.ID, p.Name, "ok", fmt.Sprintf("[节点 %d · 刮削补全] %s：补齐 %d · 跳过 %d · 失败 %d", idx+1, inPath, filled, skipped, failed))
			prevOut = &store.WorkflowEndpoint{Mode: "explicit", StorageID: inID, Path: inPath}
			prevFailed = ctx.Err() != nil || (failed > 0 && filled == 0 && skipped == 0)
			if prevFailed {
				anyUpstreamFailed = true
			}

		case "metadata_zh":
			updateStep("metadata")
			executedLabels = append(executedLabels, "元数据汉化")
			inID, inPath, inFromPrev := resolveNodeEndpoint(node.Input, prevOut, p.DstStorage, p.DstPath)
			if subpath != "" && !inFromPrev {
				inPath = joinSubpath(inPath, subpath)
			}
			_, dstDrv, ok := openVerifiedStorage(inID, "元数据汉化", true)
			if !ok {
				prevFailed = true
				break
			}
			zhPlug := nodePlugins["ext_zh"]
			if zhPlug.ID != "" && !zhPlug.Enabled {
				r.log(rec.ID, p.ID, p.Name, "info", "全局插件「元数据汉化」已停用，跳过元数据汉化节点")
				continue
			}
			mergedCfg := cloneMap(zhPlug.Config)
			if scrapeCfg := nodePlugins["ext_scrape"].Config; scrapeCfg != nil {
				inheritMetaEnhanceConfig(mergedCfg, scrapeCfg)
			}
			for k, v := range node.Config {
				mergedCfg[k] = v
			}
			updated, skipped, failed := RunMetadataZhWithDBFiltered(ctx, r.db, dstDrv, inPath, sys, mergedCfg, nodeP.Filter, nodePlugins["ext_skip"], nil)
			rec.OK += updated
			rec.Skip += skipped
			rec.Fail += failed
			anyUpstreamExecuted = true
			anySyncOrStrmChanged += updated
			r.log(rec.ID, p.ID, p.Name, "ok", fmt.Sprintf("[节点 %d · 元数据汉化] %s：更新 %d · 跳过 %d · 失败 %d", idx+1, inPath, updated, skipped, failed))
			prevOut = &store.WorkflowEndpoint{Mode: "explicit", StorageID: inID, Path: inPath}
			prevFailed = ctx.Err() != nil || (failed > 0 && updated == 0 && skipped == 0)
			if prevFailed {
				anyUpstreamFailed = true
			}

		case "media_refresh":
			updateStep("refresh")
			executedLabels = append(executedLabels, "自动刷新")
			if prevFailed || anyIncomplete {
				r.log(rec.ID, p.ID, p.Name, "warn", fmt.Sprintf("[节点 %d · 自动刷新] 因上游节点失败或远端扫描不完整，已跳过媒体库刷新", idx+1))
				continue
			}
			onlyOnChange := cfgBool(node.Config, "onlyOnChange", true)
			if onlyOnChange && anyUpstreamExecuted && anySyncOrStrmChanged == 0 {
				r.log(rec.ID, p.ID, p.Name, "info", fmt.Sprintf("[节点 %d · 自动刷新] 本轮无新增或变更文件，已跳过媒体库刷新", idx+1))
				continue
			}
			refreshStorageID, refreshPath, inFromPrev := resolveNodeEndpoint(node.Input, prevOut, p.DstStorage, p.DstPath)
			if subpath != "" && !inFromPrev {
				refreshPath = joinSubpath(refreshPath, subpath)
			}
			// Convert storage-relative path to media-server-visible path (PathMappings reverse lookup or local RootPath).
			refreshPath = r.resolveMediaRefreshPath(refreshStorageID, refreshPath)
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
				if !srv.AutoRefresh {
					r.log(rec.ID, p.ID, p.Name, "info", fmt.Sprintf("媒体服务器「%s」已关闭自动刷新，已跳过", srv.Name))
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
		if rec.Fail > 0 || anyIncomplete || anyUpstreamFailed {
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
	r.emitRun(rec)
	logLvl := "ok"
	if rec.Status == "cancelled" || rec.Fail > 0 {
		logLvl = "warn"
	}
	r.log(rec.ID, p.ID, p.Name, logLvl, rec.Detail)
	return rec
}
