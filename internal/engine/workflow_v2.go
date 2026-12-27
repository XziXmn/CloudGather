package engine

import (
	"bytes"
	"context"
	"fmt"
	"os"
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
				rec.Duration = fmt.Sprintf("%d ms", time.Since(start).Milliseconds())
				_ = r.db.FinishRun(rec)
				_ = r.db.UpdatePipelineStatus(p.ID, "error", "", "刚刚", "")
				r.emit("pipeline", map[string]any{"id": p.ID, "status": "error", "activeStep": ""})
				r.emit("run", rec)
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
	prevFailed := false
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

		// Apply single-run Webhook overrides after node modifiers (highest priority, merge without wiping existing keys).
		nodeP := p
		var overridePlugins map[string]map[string]any
		if overrides != nil {
			overridePlugins = overrides.Plugins
			for k, v := range overrides.Plugins {
				base := nodePlugins[k]
				merged := make(map[string]any, len(base.Config)+len(v))
				for ck, cv := range base.Config {
					merged[ck] = cv
				}
				for ck, cv := range v {
					// Block Webhook overrides from injecting remote hosts, proxies, or credentials.
					lk := strings.ToLower(strings.TrimSpace(ck))
					if lk == "host" || lk == "proxyurl" || lk == "proxy_url" || lk == "token" || lk == "apikey" || lk == "api_key" || lk == "secret" || lk == "password" {
						continue
					}
					merged[ck] = cv
				}
				en := base.Enabled
				if b, ok := v["enabled"].(bool); ok {
					// Allow Webhook to disable an enabled plugin, never re-enable a globally disabled one.
					if !b || base.Enabled {
						en = b
					}
				}
				nodePlugins[k] = ResolvedPlugin{ID: k, Enabled: en, Config: merged}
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
			inID, baseInPath := resolveNodeEndpoint(node.Input, prevOut, p.SrcStorage, p.SrcPath)
			outFallbackID, outFallbackPath := p.DstStorage, p.DstPath
			if p.MidStorage != "" {
				outFallbackID, outFallbackPath = p.MidStorage, p.MidPath
			}
			outID, outPath := resolveNodeEndpoint(node.Output, nil, outFallbackID, outFallbackPath)
			inPath := baseInPath
			if subpath != "" {
				if node.Input == nil || node.Input.Mode != "prev" || prevOut == nil {
					inPath = joinSubpath(baseInPath, subpath)
				}
				if node.Output == nil || node.Output.Mode != "prev" {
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
			ifMissing := cfgBool(node.Config, "ifMissing", p.Backup.IfMissing)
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
						if srcSt.DriverType == "local" {
							if resolvedSrc, serr := storage.SafeJoin(srcSt.Config.RootPath, f.Path); serr == nil {
								if hasCleanup {
									var herr error
									localHash, herr = fileSHA256Ctx(ctx, resolvedSrc)
									if herr != nil {
										r.log(rec.ID, p.ID, p.Name, "warn", "计算源文件校验哈希失败，已跳过延迟清理入队："+f.Name)
									}
								}
								if dstSt.DriverType == "local" && (writeMode == "hardlink" || writeMode == "symlink") {
									if _, pingErr := dstDrv.Ping(ctx); pingErr == nil {
										if resolvedDst, derr := storage.SafeJoin(dstSt.Config.RootPath, dstRel); derr == nil {
											_ = os.MkdirAll(filepath.Dir(resolvedDst), 0o755)
											tmpDst := fmt.Sprintf("%s.cirro_%d.tmp", resolvedDst, time.Now().UnixNano())
											_ = os.Remove(tmpDst)
											var linkErr error
											if writeMode == "hardlink" {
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
									} else {
										r.log(rec.ID, p.ID, p.Name, "warn", "目标存储挂载校验失败，跳过硬链/软链写入："+f.Name)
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
										attempt = maxRetries + 1
									case <-t.C:
									}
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
			if ctx.Err() != nil || (len(filtered) > 0 && okCnt == 0 && skipCnt == 0 && failCnt > 0) {
				prevFailed = true
			} else {
				prevFailed = false
			}

		case "strm_gen":
			updateStep("strm")
			executedLabels = append(executedLabels, "STRM 生成")
			inID, inPath := resolveNodeEndpoint(node.Input, prevOut, p.SrcStorage, p.SrcPath)
			outID, outPath := resolveNodeEndpoint(node.Output, nil, p.DstStorage, p.DstPath)
			if subpath != "" {
				if node.Input == nil || node.Input.Mode != "prev" || prevOut == nil {
					inPath = joinSubpath(inPath, subpath)
				}
				if node.Output == nil || node.Output.Mode != "prev" {
					outPath = joinSubpath(outPath, subpath)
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
				runP.Strm.CustomBase = strings.TrimSpace(fmt.Sprint(rawCB))
			} else if len(wf.Nodes) > 1 {
				runP.Strm.CustomBase = ""
			}
			if rawOS, exists := node.Config["overrideServer"]; exists {
				runP.Strm.OverrideServer = strings.TrimSpace(fmt.Sprint(rawOS))
			} else if len(wf.Nodes) > 1 {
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
			prevFailed = ctx.Err() != nil

		case "metadata_scrape":
			updateStep("metadata")
			executedLabels = append(executedLabels, "自动刮削")
			inID, inPath := resolveNodeEndpoint(node.Input, prevOut, p.SrcStorage, p.SrcPath)
			outID, outPath := resolveNodeEndpoint(node.Output, prevOut, p.DstStorage, p.DstPath)
			if subpath != "" {
				if node.Input == nil || node.Input.Mode != "prev" || prevOut == nil {
					inPath = joinSubpath(inPath, subpath)
				}
				if node.Output == nil || node.Output.Mode != "prev" || prevOut == nil {
					outPath = joinSubpath(outPath, subpath)
				}
			}
			// Inherit defaults from ext_scrape plugin; honor enabled switch & webhook overrides highest.
			scrapePlug := nodePlugins["ext_scrape"]
			if _, hasOverride := overridePlugins["ext_scrape"]; !hasOverride && scrapePlug.ID != "" && !scrapePlug.Enabled {
				r.log(rec.ID, p.ID, p.Name, "info", "全局插件「媒体刮削」已停用，跳过自动刮削节点")
				continue
			}
			scrapeCfg := cloneMap(scrapePlug.Config)
			for k, v := range node.Config {
				scrapeCfg[k] = v
			}
			if ov, ok := overridePlugins["ext_scrape"]; ok {
				for k, v := range ov {
					scrapeCfg[k] = v
				}
			}
			src := cfgNonEmptyStr(scrapeCfg, "source", cfgNonEmptyStr(map[string]any{"source": p.Metadata.Source}, "source", "tmdb"))
			lang := cfgNonEmptyStr(scrapeCfg, "lang", cfgNonEmptyStr(map[string]any{"lang": p.Metadata.Lang}, "lang", sys.TmdbLang))
			if lang == "" {
				lang = "zh-CN"
			}
			writeNfo := cfgBool(scrapeCfg, "writeNfo", true)
			downloadPoster := cfgBool(scrapeCfg, "downloadPoster", true)
			keepExisting := cfgBool(scrapeCfg, "keepExisting", true)
			if !writeNfo && !downloadPoster {
				continue
			}
			if src == "tmdb" && strings.TrimSpace(sys.TmdbAPIKey) == "" {
				rec.Fail++
				prevFailed = true
				r.log(rec.ID, p.ID, p.Name, "warn", "未配置 TMDB API 密钥（请在「插件 → 媒体刮削」配置），跳过自动刮削")
				continue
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
			files, ferr := walkStorage(ctx, srcDrv, inPath)
			if ferr != nil {
				rec.Fail++
				prevFailed = true
				r.log(rec.ID, p.ID, p.Name, "err", "扫描刮削输入目录失败："+SanitizeErrForLog(ferr))
				continue
			}
			if src == "tmdb" && strings.TrimSpace(cfgNonEmptyStr(scrapeCfg, "tmdbApiKey", sys.TmdbAPIKey)) == "" {
				r.log(rec.ID, p.ID, p.Name, "warn", "自动刮削已跳过：未配置 TMDB API Key")
				continue
			}
			tmdbKey := cfgNonEmptyStr(scrapeCfg, "tmdbApiKey", sys.TmdbAPIKey)
			bangumiTok := cfgNonEmptyStr(scrapeCfg, "bangumiToken", sys.BangumiToken)
			proxyURL := cfgNonEmptyStr(scrapeCfg, "proxyUrl", sys.ProxyURL)
			scrapeCache := make(map[string]struct {
				meta MediaIdentifyResult
				ok   bool
			})
			filtered := filterEntries(files, nodeP.Filter, nodePlugins["ext_skip"])
			for _, f := range filtered {
				if ctx.Err() != nil {
					break
				}
				if f.Kind != "video" && !strings.EqualFold(filepath.Ext(f.Name), ".strm") {
					continue
				}
				rel := relUnderRoot(f.Path, inPath, f.Name)
				relDir := path.Dir(rel)
				origStem, _ := StripMediaCompoundExt(path.Base(rel))
				stemRel := path.Join(relDir, origStem)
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
				cacheKey := src + "|" + mediaType + "|" + strings.ToLower(strings.TrimSpace(title)) + "|" + year
				var meta MediaIdentifyResult
				matched := false
				if cached, ok := scrapeCache[cacheKey]; ok {
					meta, matched = cached.meta, cached.ok
				} else {
					if src == "tmdb" {
						if res, err := IdentifyTMDB(ctx, tmdbKey, lang, proxyURL, mediaType, title, year); err == nil && len(res) > 0 {
							meta, matched = res[0], true
						}
					} else if src == "bangumi" {
						if res, err := IdentifyBangumi(ctx, bangumiTok, proxyURL, title); err == nil && len(res) > 0 {
							meta, matched = res[0], true
						}
					}
					scrapeCache[cacheKey] = struct {
						meta MediaIdentifyResult
						ok   bool
					}{meta: meta, ok: matched}
				}
				if !matched {
					rec.Fail++
					continue
				}
				didOK := false
				hadErr := false
				if needNfo {
					nfo := FormatStandardNFO(meta, season, ep)
					if _, werr := dstDrv.WriteStream(ctx, nfoRel, int64(len(nfo)), strings.NewReader(nfo), !keepExisting); werr != nil {
						rec.Fail++
						hadErr = true
					} else {
						didOK = true
					}
				}
				if needPoster && meta.PosterURL != "" {
					if imgData, derr := DownloadPosterImage(ctx, meta.PosterURL, proxyURL); derr != nil || len(imgData) == 0 {
						rec.Fail++
						hadErr = true
					} else if _, werr := dstDrv.WriteStream(ctx, posterRel, int64(len(imgData)), bytes.NewReader(imgData), !keepExisting); werr != nil {
						rec.Fail++
						hadErr = true
					} else {
						didOK = true
					}
				}
				if didOK {
					rec.OK++
				} else if !hadErr {
					rec.Skip++
				}
			}
			prevOut = &store.WorkflowEndpoint{Mode: "explicit", StorageID: outID, Path: outPath}
			prevFailed = ctx.Err() != nil

		case "metadata_complete":
			updateStep("metadata")
			executedLabels = append(executedLabels, "刮削补全")
			inID, inPath := resolveNodeEndpoint(node.Input, prevOut, p.DstStorage, p.DstPath)
			if subpath != "" && (node.Input == nil || node.Input.Mode != "prev" || prevOut == nil) {
				inPath = joinSubpath(inPath, subpath)
			}
			_, dstDrv, ok := openVerifiedStorage(inID, "刮削补全", true)
			if !ok {
				prevFailed = true
				break
			}
			compPlug := nodePlugins["ext_complete"]
			if _, hasOverride := overridePlugins["ext_complete"]; !hasOverride && compPlug.ID != "" && !compPlug.Enabled {
				r.log(rec.ID, p.ID, p.Name, "info", "全局插件「刮削补全」已停用，跳过刮削补全节点")
				continue
			}
			mergedCfg := cloneMap(compPlug.Config)
			for k, v := range node.Config {
				mergedCfg[k] = v
			}
			if ov, ok := overridePlugins["ext_complete"]; ok {
				for k, v := range ov {
					mergedCfg[k] = v
				}
			}
			if strings.TrimSpace(cfgStr(mergedCfg, "source", "")) == "" {
				mergedCfg["source"] = "tmdb"
			}
			filled, skipped, failed := RunMetadataComplete(ctx, dstDrv, inPath, sys, mergedCfg, nil)
			rec.OK += filled
			rec.Skip += skipped
			rec.Fail += failed
			r.log(rec.ID, p.ID, p.Name, "ok", fmt.Sprintf("[节点 %d · 刮削补全] %s：补齐 %d · 跳过 %d · 失败 %d", idx+1, inPath, filled, skipped, failed))
			prevOut = &store.WorkflowEndpoint{Mode: "explicit", StorageID: inID, Path: inPath}
			prevFailed = false

		case "metadata_zh":
			updateStep("metadata")
			executedLabels = append(executedLabels, "元数据汉化")
			inID, inPath := resolveNodeEndpoint(node.Input, prevOut, p.DstStorage, p.DstPath)
			if subpath != "" && (node.Input == nil || node.Input.Mode != "prev" || prevOut == nil) {
				inPath = joinSubpath(inPath, subpath)
			}
			_, dstDrv, ok := openVerifiedStorage(inID, "元数据汉化", true)
			if !ok {
				prevFailed = true
				break
			}
			zhPlug := nodePlugins["ext_zh"]
			if _, hasOverride := overridePlugins["ext_zh"]; !hasOverride && zhPlug.ID != "" && !zhPlug.Enabled {
				r.log(rec.ID, p.ID, p.Name, "info", "全局插件「元数据汉化」已停用，跳过元数据汉化节点")
				continue
			}
			mergedCfg := cloneMap(zhPlug.Config)
			for k, v := range node.Config {
				mergedCfg[k] = v
			}
			if ov, ok := overridePlugins["ext_zh"]; ok {
				for k, v := range ov {
					mergedCfg[k] = v
				}
			}
			updated, skipped, failed := RunMetadataZh(ctx, dstDrv, inPath, sys, mergedCfg, nil)
			rec.OK += updated
			rec.Skip += skipped
			rec.Fail += failed
			r.log(rec.ID, p.ID, p.Name, "ok", fmt.Sprintf("[节点 %d · 元数据汉化] %s：更新 %d · 跳过 %d · 失败 %d", idx+1, inPath, updated, skipped, failed))
			prevOut = &store.WorkflowEndpoint{Mode: "explicit", StorageID: inID, Path: inPath}
			prevFailed = false

		case "media_refresh":
			updateStep("refresh")
			executedLabels = append(executedLabels, "自动刷新")
			_, refreshPath := resolveNodeEndpoint(node.Input, prevOut, p.DstStorage, p.DstPath)
			if subpath != "" && (node.Input == nil || node.Input.Mode != "prev" || prevOut == nil) {
				refreshPath = joinSubpath(refreshPath, subpath)
			}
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
	logLvl := "ok"
	if rec.Status == "cancelled" || rec.Fail > 0 {
		logLvl = "warn"
	}
	r.log(rec.ID, p.ID, p.Name, logLvl, rec.Detail)
	return rec
}
