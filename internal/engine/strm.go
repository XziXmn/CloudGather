package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/mediawarp"
	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

var _ = time.Now

// StrmRunStats captures detailed per-run SmartStrm metrics.
type StrmRunStats struct {
	Total                int
	Created              int
	Skipped              int
	Deleted              int
	Failed               int
	ExtraSynced          int
	ExtraFailed          int
	PrunedDirs           int
	CoversExtracted      int
	SanitizedNames       int
	ScanIncomplete       bool
	FlattenCollision     bool
	DeletionSkipReason   string
	ProtectedKept        int
	ProtectedReturned    int
	ScanErrors           []string
	GeneratedLocalPaths  []string
}

// ProcessBDMVFiles merges /BDMV/STREAM/*.m2ts entries per movie root, choosing the largest file
// and naming the logical entry <MovieDirName>.m2ts (1:1 port of V1 core/strm_generator.py).
func ProcessBDMVFiles(files []storage.Entry) []storage.Entry {
	var bdmv, nonBDMV []storage.Entry
	for _, f := range files {
		norm := strings.ReplaceAll(f.Path, "\\", "/")
		if strings.Contains(norm, "/BDMV/STREAM/") && strings.EqualFold(filepath.Ext(f.Name), ".m2ts") {
			bdmv = append(bdmv, f)
		} else {
			nonBDMV = append(nonBDMV, f)
		}
	}
	if len(bdmv) == 0 {
		return files
	}
	groups := make(map[string][]storage.Entry)
	for _, f := range bdmv {
		norm := strings.ReplaceAll(f.Path, "\\", "/")
		parts := strings.SplitN(norm, "/BDMV/", 2)
		if len(parts) == 2 {
			groups[parts[0]] = append(groups[parts[0]], f)
		}
	}
	selected := make([]storage.Entry, 0, len(groups))
	for movieRoot, grp := range groups {
		largest := grp[0]
		for _, g := range grp[1:] {
			if g.SizeByte > largest.SizeByte {
				largest = g
			}
		}
		movieName := path.Base(movieRoot)
		largest.Name = movieName + ".m2ts"
		selected = append(selected, largest)
	}
	return append(nonBDMV, selected...)
}

// EncodeURLPath segments path parts cleanly while preserving slashes and handling #, % and Unicode.
func EncodeURLPath(rawPath string) string {
	segs := strings.Split(strings.ReplaceAll(rawPath, "\\", "/"), "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return strings.Join(segs, "/")
}

// BuildStrmContent renders the exact line written inside a .strm file,
// preserving existing query parameters, handling #/% encoding, applying ext_rewrite
// BEFORE signing, and respecting Infuse ISO compatibility.
func BuildStrmContent(
	format string,
	overrideServer string,
	customBase string,
	storageID string,
	file storage.Entry,
	relPath string,
	srcDrv storage.Driver,
	mw store.MediaWarpSettings,
	urlEncode bool,
	rewritePlugin ResolvedPlugin,
	isoPlugin ResolvedPlugin,
) string {
	baseURL := strings.TrimRight(mw.BaseURL, "/")
	if baseURL == "" {
		baseURL = "http://127.0.0.1:8086"
	}
	if strings.TrimSpace(overrideServer) != "" {
		baseURL = strings.TrimRight(strings.TrimSpace(overrideServer), "/")
	}

	effectiveFormat := strings.ToLower(strings.TrimSpace(format))
	if effectiveFormat == "" {
		effectiveFormat = "fileid"
	}
	if effectiveFormat == "fileid" && file.FileID == "" {
		effectiveFormat = "path"
	}

	var content string
	var routeForSign string

	switch effectiveFormat {
	case "fileid":
		fid := file.FileID
		if urlEncode {
			fid = url.PathEscape(fid)
		}
		routeForSign = fmt.Sprintf("/play/id/%s/%s", storageID, fid)
		content = baseURL + routeForSign

	case "path":
		p := "/" + strings.TrimPrefix(strings.ReplaceAll(file.Path, "\\", "/"), "/")
		if urlEncode {
			p = EncodeURLPath(p)
		}
		routeForSign = fmt.Sprintf("/play/path/%s%s", storageID, p)
		content = baseURL + routeForSign

	case "direct":
		if ol, ok := srcDrv.(*storage.OpenListDriver); ok {
			content = ol.DirectLinkURL(file.Path)
		} else if u, _, err := srcDrv.ResolveDirectURL(context.Background(), file.Path, file.FileID); err == nil && u != "" {
			content = u
		} else {
			p := "/" + strings.TrimPrefix(strings.ReplaceAll(file.Path, "\\", "/"), "/")
			if urlEncode {
				p = EncodeURLPath(p)
			}
			routeForSign = fmt.Sprintf("/play/path/%s%s", storageID, p)
			content = baseURL + routeForSign
		}

	case "custom":
		cb := strings.TrimRight(strings.TrimSpace(customBase), "/")
		rp := "/" + strings.TrimPrefix(strings.ReplaceAll(relPath, "\\", "/"), "/")
		if urlEncode && (strings.HasPrefix(cb, "http://") || strings.HasPrefix(cb, "https://")) {
			rp = EncodeURLPath(rp)
		}
		content = cb + rp
	default:
		p := "/" + strings.TrimPrefix(strings.ReplaceAll(file.Path, "\\", "/"), "/")
		if urlEncode {
			p = EncodeURLPath(p)
		}
		routeForSign = fmt.Sprintf("/play/path/%s%s", storageID, p)
		content = baseURL + routeForSign
	}

	// SmartStrm v0.4.20: apply content rewrite BEFORE signing so HMAC signature matches final URL.
	rewritten := ApplyContentRewrite(content, rewritePlugin)
	if rewritten != content {
		content = rewritten
		if u, err := url.Parse(content); err == nil {
			routeForSign = u.Path
		}
	}

	isISO := strings.EqualFold(filepath.Ext(file.Name), ".iso")
	skipSignForISO := isISO && isoPlugin.Enabled && cfgBool(isoPlugin.Config, "stripSignQuery", true)

	if mw.SignEnabled && routeForSign != "" && !skipSignForISO && (strings.Contains(content, "/play/id/") || strings.Contains(content, "/play/path/")) {
		exp := time.Now().Add(mediawarp.ParseTTL(mw.TTL)).Unix()
		rawRoute := routeForSign
		if unesc, err := url.PathUnescape(routeForSign); err == nil {
			rawRoute = unesc
		}
		sig := mediawarp.SignPlayPath(mw.SignSecret, rawRoute, exp)
		// Preserve existing query parameters (SmartStrm v0.5.2 fix).
		if u, err := url.Parse(content); err == nil {
			q := u.Query()
			q.Set("exp", strconv.FormatInt(exp, 10))
			q.Set("sig", sig)
			u.RawQuery = q.Encode()
			content = u.String()
		} else {
			sep := "?"
			if strings.Contains(content, "?") {
				sep = "&"
			}
			content = fmt.Sprintf("%s%sexp=%d&sig=%s", content, sep, exp, sig)
		}
	}
	return content
}

func resolveEffectiveMediaExts(taskFilter store.FilterOptions, sys store.SystemSettings, scanPlugin ResolvedPlugin, strmOpts store.StrmOptions) []string {
	if scanPlugin.Enabled {
		if list := splitCSV(cfgStr(scanPlugin.Config, "mediaExts", "")); len(list) > 0 {
			return normalizeExts(list)
		}
	}
	if len(strmOpts.MediaExts) > 0 {
		return normalizeExts(strmOpts.MediaExts)
	}
	if taskFilter.ExtMode == "include" && len(taskFilter.Exts) > 0 {
		return normalizeExts(taskFilter.Exts)
	}
	if len(sys.MediaExts) > 0 {
		return normalizeExts(sys.MediaExts)
	}
	return []string{"mkv", "mp4", "mov", "avi", "ts", "m2ts", "iso", "flv", "wmv", "webm", "rmvb"}
}

func resolveEffectiveCopyExts(sys store.SystemSettings, scanPlugin ResolvedPlugin, strmOpts store.StrmOptions, sidecarCfg map[string]any) []string {
	if scanPlugin.Enabled {
		if list := splitCSV(cfgStr(scanPlugin.Config, "copyExts", "")); len(list) > 0 {
			return normalizeExts(list)
		}
	}
	if len(strmOpts.CopyExts) > 0 {
		return normalizeExts(strmOpts.CopyExts)
	}
	subOn := strmOpts.Sub
	imgOn := strmOpts.Img
	nfoOn := strmOpts.Nfo
	otherOn := strmOpts.Other
	if sidecarCfg != nil {
		subOn = cfgBool(sidecarCfg, "sub", subOn)
		imgOn = cfgBool(sidecarCfg, "img", imgOn)
		nfoOn = cfgBool(sidecarCfg, "nfo", nfoOn)
		otherOn = cfgBool(sidecarCfg, "other", otherOn)
	}
	out := make([]string, 0)
	if subOn {
		out = append(out, sys.SubExts...)
	}
	if imgOn {
		out = append(out, sys.ImgExts...)
	}
	if nfoOn {
		out = append(out, sys.NfoExts...)
	}
	if otherOn {
		out = append(out, sys.OtherExts...)
	}
	if len(out) == 0 && !subOn && !imgOn && !nfoOn && !otherOn {
		return nil
	}
	return normalizeExts(out)
}

func normalizeExts(exts []string) []string {
	out := make([]string, 0, len(exts))
	seen := make(map[string]bool)
	for _, e := range exts {
		t := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(e)), ".")
		if t != "" && !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	return out
}

func containsExt(exts []string, filename string) bool {
	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(filename)), ".")
	for _, e := range exts {
		if e == ext {
			return true
		}
	}
	return false
}

func parseSizeBytes(val, unit string) int64 {
	v := strings.TrimSpace(val)
	if v == "" {
		return 0
	}
	n, err := strconv.ParseFloat(v, 64)
	if err != nil || n <= 0 {
		return 0
	}
	switch strings.ToUpper(strings.TrimSpace(unit)) {
	case "KB":
		return int64(n * 1024)
	case "GB":
		return int64(n * 1024 * 1024 * 1024)
	default:
		return int64(n * 1024 * 1024)
	}
}

// matchMediaSize checks min/max thresholds while exempting .cas instant-link files (SmartStrm v0.4.12).
func matchMediaSize(f storage.Entry, taskFilter store.FilterOptions, sys store.SystemSettings, scanPlugin ResolvedPlugin) bool {
	if strings.EqualFold(filepath.Ext(f.Name), ".cas") {
		return true
	}
	var minB, maxB int64
	if scanPlugin.Enabled {
		if mb := cfgInt(scanPlugin.Config, "minSizeMB", 0); mb > 0 {
			minB = int64(mb) * 1024 * 1024
		}
		if mb := cfgInt(scanPlugin.Config, "maxSizeMB", 0); mb > 0 {
			maxB = int64(mb) * 1024 * 1024
		}
	} else {
		minB = parseSizeBytes(taskFilter.MinSize, taskFilter.MinUnit)
		maxB = parseSizeBytes(taskFilter.MaxSize, taskFilter.MaxUnit)
		if minB == 0 && sys.MediaMinSizeMB > 0 {
			minB = int64(sys.MediaMinSizeMB) * 1024 * 1024
		}
	}
	if minB > 0 && f.SizeByte > 0 && f.SizeByte < minB {
		return false
	}
	if maxB > 0 && f.SizeByte > maxB {
		return false
	}
	return true
}

type walkResult struct {
	files      []storage.Entry
	dirEntries map[string][]storage.Entry
	dirMtimes  map[string]int64
	complete   bool
	prunedDirs int
	errors     []string
}

func walkWithDirMtimeCheck(
	ctx context.Context,
	srcDrv storage.Driver,
	scanRoot string,
	localDstRoot string,
	dirTimeCheck bool,
	skipPlugin ResolvedPlugin,
	taskKeywords []string,
	ignoreRe *regexp.Regexp,
	delayPlugin ResolvedPlugin,
	fallbackDelayMs int,
	jitter bool,
) walkResult {
	res := walkResult{
		dirEntries: make(map[string][]storage.Entry),
		dirMtimes:  make(map[string]int64),
		complete:   true,
	}
	visited := make(map[string]bool)

	var walk func(cur string, depth int)
	walk = func(cur string, depth int) {
		if depth > 24 || visited[cur] || ctx.Err() != nil {
			if ctx.Err() != nil {
				res.complete = false
			}
			return
		}
		visited[cur] = true
		items, err := srcDrv.List(ctx, cur)
		// SmartStrm v0.4.7: delay even when listing fails.
		ApplyDelay(ctx, delayPlugin, fallbackDelayMs, jitter)
		if err != nil {
			res.complete = false
			res.errors = append(res.errors, fmt.Sprintf("%s: %s", cur, err.Error()))
			return
		}
		res.dirEntries[cur] = items
		for _, it := range items {
			if ctx.Err() != nil {
				res.complete = false
				return
			}
			if ignoreRe != nil && ignoreRe.MatchString(it.Path) {
				continue
			}
			if !ShouldKeepByKeywordFilter(it.Name, skipPlugin, taskKeywords) {
				continue
			}
			if it.IsDir {
				res.dirMtimes[it.Path] = it.MtimeNs
				if dirTimeCheck && localDstRoot != "" && it.MtimeNs > 0 {
					rel := relUnderRoot(it.Path, scanRoot, it.Name)
					localDir := filepath.Join(localDstRoot, filepath.FromSlash(rel))
					if info, serr := os.Stat(localDir); serr == nil && info.IsDir() {
						if it.MtimeNs <= info.ModTime().UnixNano() {
							res.prunedDirs++
							continue
						}
					}
				}
				walk(it.Path, depth+1)
			} else {
				res.files = append(res.files, it)
			}
		}
	}
	walk(scanRoot, 0)
	return res
}

// ExecuteStrmModule runs the full SmartStrm + V1 STRM generation pipeline with:
// dir_time_check pruning + Chtimes, BDMV merging, 4 link modes, pre-sign rewrite,
// full-directory sidecar sync (with same-name .(media_ext).copy_ext), and 5-fold protection.
func (r *Runner) ExecuteStrmModule(
	ctx context.Context,
	p store.Pipeline,
	rec *store.RunRecord,
	srcStorageID string,
	srcDrv storage.Driver,
	dstSt store.Storage,
	dstDrv storage.Driver,
	scanRoot string,
	targetRoot string,
	effPlugins map[string]ResolvedPlugin,
	sidecarEnabled bool,
	sidecarCfg map[string]any,
	coverEnabled bool,
	coverCfg map[string]any,
	forceOverwrite bool,
) StrmRunStats {
	stats := StrmRunStats{}
	sys, _ := r.db.GetSystemSettings()
	mw, _ := r.db.GetMediaWarpSettings()

	skipPlugin := effPlugins["ext_skip"]
	scanPlugin := effPlugins["ext_scan"]
	rewritePlugin := effPlugins["ext_rewrite"]
	cleanPlugin := effPlugins["ext_clean"]
	namePlugin := effPlugins["ext_name"]
	isoPlugin := effPlugins["ext_iso"]
	delayPlugin := effPlugins["ext_delay"]
	thumbPlugin := effPlugins["ext_thumb"]
	if coverEnabled && !thumbPlugin.Enabled {
		thumbPlugin = ResolvedPlugin{ID: "ext_thumb", Enabled: true, Config: coverCfg}
	}

	var ignoreRe *regexp.Regexp
	regexStr := p.Filter.IgnoreRegex
	if scanPlugin.Enabled {
		if rStr := cfgStr(scanPlugin.Config, "ignoreRegex", ""); rStr != "" {
			regexStr = rStr
		}
	}
	if regexStr != "" {
		ignoreRe, _ = regexp.Compile(regexStr)
	}

	localTargetDir := ""
	if dstSt.DriverType == "local" {
		if resolved, err := storage.SafeJoin(dstSt.Config.RootPath, targetRoot); err == nil {
			localTargetDir = resolved
		}
	}

	urlEncode := p.Strm.URLEncode || sys.URLEncode
	dirTimeCheck := p.Strm.DirTimeCheck
	updateMode := p.Strm.UpdateMode
	if updateMode == "" {
		if p.Strm.SyncDeleteCloud {
			updateMode = "sync"
		} else {
			updateMode = "incremental"
		}
	}
	keepLocalAsset := p.Strm.KeepLocalAsset || p.Strm.KeepLocal

	walkRes := walkWithDirMtimeCheck(
		ctx, srcDrv, scanRoot, localTargetDir, dirTimeCheck,
		skipPlugin, p.Filter.SkipKeywords, ignoreRe,
		delayPlugin, p.Filter.DelayMs, p.Filter.Jitter,
	)
	stats.ScanIncomplete = !walkRes.complete
	stats.PrunedDirs = walkRes.prunedDirs
	stats.ScanErrors = walkRes.errors

	if !walkRes.complete {
		r.log(rec.ID, p.ID, p.Name, "warn", fmt.Sprintf("远端扫描不完整（%d 处异常），本轮跳过全部删除决策", len(walkRes.errors)))
	}
	if walkRes.prunedDirs > 0 {
		r.log(rec.ID, p.ID, p.Name, "info", fmt.Sprintf("目录时间检查跳过 %d 个未变动目录", walkRes.prunedDirs))
	}

	mediaExts := resolveEffectiveMediaExts(p.Filter, sys, scanPlugin, p.Strm)
	copyExts := resolveEffectiveCopyExts(sys, scanPlugin, p.Strm, sidecarCfg)
	if !sidecarEnabled && !(p.Strm.Sub || p.Strm.Img || p.Strm.Nfo || p.Strm.Other) {
		copyExts = nil
	}

	// Filter video files by extension and size threshold (with .cas exemption).
	videos := make([]storage.Entry, 0)
	for _, f := range walkRes.files {
		if strings.EqualFold(filepath.Ext(f.Name), ".strm") {
			continue
		}
		if p.Filter.ExtMode == "exclude" && containsExt(p.Filter.Exts, f.Name) {
			stats.Skipped++
			continue
		}
		if !containsExt(mediaExts, f.Name) {
			continue
		}
		if !matchMediaSize(f, p.Filter, sys, scanPlugin) {
			stats.Skipped++
			continue
		}
		videos = append(videos, f)
	}

	// Optional BDMV Blu-ray disc main stream consolidation (default true).
	if p.Strm.BDMVMerge || len(videos) > 0 {
		if p.Strm.BDMVMerge {
			videos = ProcessBDMVFiles(videos)
		}
	}
	stats.Total = len(videos)

	// Flatten collision protection: abort deletion if two remote files map to one .strm.
	generatedRelSet := make(map[string]bool)
	generatedLocalSet := make(map[string]bool)
	if p.Strm.Structure == "flat" {
		seen := make(map[string]string)
		for _, f := range videos {
			outName := BuildStrmFilename(f.Name, namePlugin, isoPlugin)
			if prev, ok := seen[outName]; ok && prev != f.Path {
				stats.FlattenCollision = true
				stats.DeletionSkipReason = "flatten_collision"
				r.log(rec.ID, p.ID, p.Name, "warn", fmt.Sprintf("检测到平铺重名冲突：%s 与 %s，本轮跳过删除", prev, f.Path))
			} else {
				seen[outName] = f.Path
			}
		}
	}

	// Group videos by parent dir for sidecar sync + Chtimes.
	syncedSidecarDirs := make(map[string]bool)
	writtenLocalDirs := make(map[string]int64)
	r.log(rec.ID, p.ID, p.Name, "info", fmt.Sprintf("扫描到 %d 个待生成视频（过滤后）", len(videos)))

	// Optional filename sanitization before STRM creation.
	// Note: rel is computed before renaming so local target tree matches original structure cleanly,
	// and on Windows/local paths we pass a forward-slashed relative path.
	for _, f := range videos {
		if ctx.Err() != nil {
			rec.Status = "cancelled"
			break
		}
		if cleanPlugin.Enabled {
			if fixed, changed, err := SanitizeRemoteFilename(ctx, srcDrv, f, cleanPlugin); err == nil && changed {
				f = fixed
				stats.SanitizedNames++
			}
		}

		rel := relUnderRoot(f.Path, scanRoot, f.Name)
		outName := BuildStrmFilename(f.Name, namePlugin, isoPlugin)
		var outRel string
		if p.Strm.Structure == "flat" {
			outRel = outName
		} else {
			relDir := path.Dir(rel)
			if relDir == "." || relDir == "/" {
				outRel = outName
			} else {
				outRel = path.Join(relDir, outName)
			}
		}
		strmRel := filepath.ToSlash(filepath.Join(targetRoot, outRel))
		generatedRelSet[strmRel] = true

		localStrmPath := ""
		if localTargetDir != "" {
			localStrmPath = filepath.Join(localTargetDir, filepath.FromSlash(outRel))
			generatedLocalSet[localStrmPath] = true
			if !forceOverwrite && !p.Strm.Overwrite {
				if _, err := os.Stat(localStrmPath); err == nil {
					stats.Skipped++
					_ = r.db.UpsertFileState(p.ID, strmRel, f.FileID, 0, f.MtimeNs, "", "STRM_SYNCED")
					continue
				}
			}
		}

		content := BuildStrmContent(
			p.Strm.Format, p.Strm.OverrideServer, p.Strm.CustomBase,
			srcStorageID, f, rel, srcDrv, mw, urlEncode, rewritePlugin, isoPlugin,
		)
		_, werr := dstDrv.WriteStream(ctx, strmRel, int64(len(content)), strings.NewReader(content), forceOverwrite || p.Strm.Overwrite)
		if werr != nil {
			stats.Failed++
			r.log(rec.ID, p.ID, p.Name, "err", "写入 STRM 失败："+outName+" ("+werr.Error()+")")
			continue
		}
		stats.Created++
		if localStrmPath != "" {
			stats.GeneratedLocalPaths = append(stats.GeneratedLocalPaths, localStrmPath)
			parent := filepath.Dir(localStrmPath)
			remoteParent := path.Dir(f.Path)
			if mt := walkRes.dirMtimes[remoteParent]; mt > 0 {
				writtenLocalDirs[parent] = mt
			}
		}
		_ = r.db.UpsertFileState(p.ID, strmRel, f.FileID, int64(len(content)), f.MtimeNs, "", "STRM_SYNCED")

		// Full-directory sidecar sync (non-matching tvshow.nfo/poster.jpg + same-name .(media_ext).copy_ext).
		remoteParent := path.Dir(f.Path)
		if len(copyExts) > 0 && !syncedSidecarDirs[remoteParent] {
			syncedSidecarDirs[remoteParent] = true
			dstDirRel := path.Dir(strmRel)
			extraOK, extraFail := r.syncDirSidecars(ctx, srcDrv, dstDrv, walkRes.dirEntries[remoteParent], dstDirRel, copyExts, mediaExts, forceOverwrite || p.Strm.Overwrite, delayPlugin, p.Filter.DelayMs, p.Filter.Jitter)
			stats.ExtraSynced += extraOK
			stats.ExtraFailed += extraFail
			stats.Failed += extraFail
		}

		// Optional video cover extraction.
		if thumbPlugin.Enabled && localStrmPath != "" {
			if _, err := ExtractVideoCover(ctx, srcDrv, f, filepath.Dir(localStrmPath), thumbPlugin); err == nil {
				stats.CoversExtracted++
			}
		}
	}

	// Write back remote directory mtime for accurate future dir_time_check pruning.
	for lDir, mtNs := range writtenLocalDirs {
		t := time.Unix(0, mtNs)
		_ = os.Chtimes(lDir, t, t)
	}

	// Sync-mode deletion with 5-fold anti-accidental-deletion guardrails.
	if updateMode == "sync" && localTargetDir != "" {
		existingStrms := collectExistingStrms(localTargetDir)
		toDelete := make([]string, 0)
		present := make([]string, 0)
		for _, ep := range existingStrms {
			if generatedLocalSet[ep] {
				present = append(present, ep)
				continue
			}
			if keepLocalAsset && IsLocalScrapedAsset(filepath.Base(ep)) {
				continue
			}
			relFromTarget, _ := filepath.Rel(localTargetDir, ep)
			stateKey := filepath.ToSlash(filepath.Join(targetRoot, filepath.ToSlash(relFromTarget)))
			// Only allow deleting files proven to be created by this task if history exists.
			if _, _, seen := r.db.GetFileState(p.ID, stateKey); !seen {
				// Check whether task has any historical STRM records before pruning unknown files.
				if hasAnyStrmHistory(r.db, p.ID) {
					continue
				}
			}
			toDelete = append(toDelete, ep)
		}

		gateOK, gateReason := CheckSafetyGate(len(existingStrms), len(toDelete), !walkRes.complete || stats.Failed > 0, stats.FlattenCollision, p.Safety)
		if !gateOK {
			stats.DeletionSkipReason = gateReason
			r.log(rec.ID, p.ID, p.Name, "warn", "五重防误删拦截删除："+gateReason)
		} else if len(toDelete) > 0 {
			mgr := NewStrmProtectionManager(localTargetDir, p.Safety.MinFileCount, p.Safety.GraceRuns, float64(p.Safety.MaxDeletePct)/100.0)
			approved, protCnt, retCnt := mgr.Process(toDelete, present, len(existingStrms), walkRes.complete)
			stats.ProtectedKept = protCnt
			stats.ProtectedReturned = retCnt
			for _, delPath := range approved {
				if err := os.Remove(delPath); err == nil {
					stats.Deleted++
				}
			}
		}
	}

	return stats
}

func (r *Runner) syncDirSidecars(
	ctx context.Context,
	srcDrv, dstDrv storage.Driver,
	entries []storage.Entry,
	dstDirRel string,
	copyExts, mediaExts []string,
	overwrite bool,
	delayPlugin ResolvedPlugin,
	fallbackDelayMs int,
	jitter bool,
) (okCount, failCount int) {
	if len(entries) == 0 {
		return 0, 0
	}
	// Map lowercase stem -> list of media extensions in this folder (for SmartStrm v0.0.3 naming).
	mediaStemExt := make(map[string]string)
	for _, it := range entries {
		if !it.IsDir && containsExt(mediaExts, it.Name) {
			ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(it.Name)), ".")
			stem := strings.ToLower(strings.TrimSuffix(it.Name, filepath.Ext(it.Name)))
			mediaStemExt[stem] = ext
		}
	}
	for _, it := range entries {
		if it.IsDir || !containsExt(copyExts, it.Name) {
			continue
		}
		targetName := it.Name
		ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(it.Name)), ".")
		origExt := filepath.Ext(it.Name)
		stem := strings.TrimSuffix(it.Name, origExt)
		// SmartStrm v0.0.3: if a same-stem media file exists and this is an nfo/sub/img file,
		// avoid ambiguity by keeping standard .(media_ext).copy_ext naming when needed.
		if mediaExt, hasSame := mediaStemExt[strings.ToLower(stem)]; hasSame && ext == "nfo" {
			targetName = fmt.Sprintf("%s.(%s).%s", stem, mediaExt, ext)
		}
		dstRel := filepath.ToSlash(filepath.Join(dstDirRel, targetName))
		if !overwrite {
			if _, err := dstDrv.Stat(ctx, dstRel); err == nil {
				continue
			}
		}
		rc, sz, err := srcDrv.OpenRead(ctx, it.Path)
		if err != nil {
			failCount++
			continue
		}
		_, werr := dstDrv.WriteStream(ctx, dstRel, sz, rc, overwrite)
		_ = rc.Close()
		ApplyDelay(ctx, delayPlugin, fallbackDelayMs, jitter)
		if werr != nil {
			failCount++
			continue
		}
		okCount++
	}
	return okCount, failCount
}

func collectExistingStrms(rootDir string) []string {
	out := make([]string, 0)
	_ = filepath.WalkDir(rootDir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.EqualFold(filepath.Ext(d.Name()), ".strm") {
			out = append(out, p)
		}
		return nil
	})
	return out
}

func relUnderRootStrm(fullPath, scanRoot, fallbackName string) string {
	cleanFull := path.Clean("/" + strings.TrimPrefix(strings.ReplaceAll(fullPath, "\\", "/"), "/"))
	cleanRoot := strings.TrimSuffix(path.Clean("/"+strings.TrimPrefix(strings.ReplaceAll(scanRoot, "\\", "/"), "/")), "/")
	if cleanRoot != "" && cleanRoot != "/" && strings.HasPrefix(cleanFull, cleanRoot+"/") {
		return strings.TrimPrefix(cleanFull, cleanRoot+"/")
	}
	if cleanRoot == "" || cleanRoot == "/" {
		return strings.TrimPrefix(cleanFull, "/")
	}
	return fallbackName
}

func hasAnyStrmHistory(db *store.DB, pipelineID string) bool {
	var cnt int
	_ = db.SQL().QueryRow(`SELECT COUNT(*) FROM file_states WHERE pipeline_id=? AND status='STRM_SYNCED'`, pipelineID).Scan(&cnt)
	return cnt > 0
}

// ReconstructStrmCache scans an existing local STRM output directory and registers
// all .strm files in file_states so sync-mode deletion knows task ownership (V1 port).
func ReconstructStrmCache(db *store.DB, p store.Pipeline) (int, error) {
	dstSt, err := db.GetStorage(p.DstStorage, true)
	if err != nil {
		return 0, err
	}
	if dstSt.DriverType != "local" {
		return 0, fmt.Errorf("缓存重构仅支持本地 STRM 输出目录")
	}
	localDir, err := storage.SafeJoin(dstSt.Config.RootPath, p.DstPath)
	if err != nil {
		return 0, err
	}
	strms := collectExistingStrms(localDir)
	count := 0
	for _, sp := range strms {
		relFromTarget, err := filepath.Rel(localDir, sp)
		if err != nil {
			continue
		}
		info, err := os.Stat(sp)
		if err != nil {
			continue
		}
		stateKey := filepath.ToSlash(filepath.Join(p.DstPath, filepath.ToSlash(relFromTarget)))
		if err := db.UpsertFileState(p.ID, stateKey, "", info.Size(), info.ModTime().UnixNano(), "", "STRM_SYNCED"); err == nil {
			count++
		}
	}
	return count, nil
}

// ---------------- Real TMDB & Bangumi Metadata Client ----------------

// MediaIdentifyResult holds rich TMDB/Bangumi recognition output.
type MediaIdentifyResult struct {
	Provider      string `json:"provider"`
	TMDBID        int    `json:"tmdbId,omitempty"`
	MediaType     string `json:"mediaType"` // movie | tv
	Title         string `json:"title"`
	OriginalTitle string `json:"originalTitle"`
	Year          string `json:"year"`
	Rating        string `json:"rating"`
	Overview      string `json:"overview"`
	PosterURL     string `json:"posterUrl"`
	BackdropURL   string `json:"backdropUrl,omitempty"`
}

func metadataHTTPClient(proxyURL string) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if strings.TrimSpace(proxyURL) != "" {
		if pu, err := url.Parse(strings.TrimSpace(proxyURL)); err == nil {
			tr.Proxy = http.ProxyURL(pu)
		}
	}
	return &http.Client{Transport: tr, Timeout: 12 * time.Second}
}

// IdentifyTMDB queries the real TMDB API and surfaces missing key cleanly.
func IdentifyTMDB(ctx context.Context, apiKey, lang, proxyURL, mediaType, query, year string) ([]MediaIdentifyResult, error) {
	if strings.TrimSpace(apiKey) == "" {
		return nil, fmt.Errorf("missing_tmdb_key: 请先在「设置 → 影视识别」中填写 TMDB API 密钥")
	}
	if strings.TrimSpace(lang) == "" {
		lang = "zh-CN"
	}
	endpointType := "multi"
	if mediaType == "movie" || mediaType == "tv" {
		endpointType = mediaType
	}
	u := fmt.Sprintf("https://api.themoviedb.org/3/search/%s?api_key=%s&language=%s&query=%s",
		endpointType, url.QueryEscape(apiKey), url.QueryEscape(lang), url.QueryEscape(query))
	if year != "" {
		if endpointType == "tv" {
			u += "&first_air_date_year=" + url.QueryEscape(year)
		} else if endpointType == "movie" {
			u += "&year=" + url.QueryEscape(year)
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := metadataHTTPClient(proxyURL).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("TMDB 请求失败 HTTP %d", resp.StatusCode)
	}
	var payload struct {
		Results []struct {
			ID            int     `json:"id"`
			MediaType     string  `json:"media_type"`
			Title         string  `json:"title"`
			Name          string  `json:"name"`
			OriginalTitle string  `json:"original_title"`
			OriginalName  string  `json:"original_name"`
			ReleaseDate   string  `json:"release_date"`
			FirstAirDate  string  `json:"first_air_date"`
			VoteAverage   float64 `json:"vote_average"`
			Overview      string  `json:"overview"`
			PosterPath    string  `json:"poster_path"`
			BackdropPath  string  `json:"backdrop_path"`
		} `json:"results"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&payload); err != nil {
		return nil, err
	}
	out := make([]MediaIdentifyResult, 0, len(payload.Results))
	for _, it := range payload.Results {
		title := it.Title
		if title == "" {
			title = it.Name
		}
		orig := it.OriginalTitle
		if orig == "" {
			orig = it.OriginalName
		}
		date := it.ReleaseDate
		if date == "" {
			date = it.FirstAirDate
		}
		yr := ""
		if len(date) >= 4 {
			yr = date[:4]
		}
		mt := it.MediaType
		if mt == "" {
			mt = endpointType
		}
		poster := ""
		if it.PosterPath != "" {
			poster = "https://image.tmdb.org/t/p/w342" + it.PosterPath
		}
		backdrop := ""
		if it.BackdropPath != "" {
			backdrop = "https://image.tmdb.org/t/p/w780" + it.BackdropPath
		}
		out = append(out, MediaIdentifyResult{
			Provider:      "tmdb",
			TMDBID:        it.ID,
			MediaType:     mt,
			Title:         title,
			OriginalTitle: orig,
			Year:          yr,
			Rating:        fmt.Sprintf("%.1f", it.VoteAverage),
			Overview:      it.Overview,
			PosterURL:     poster,
			BackdropURL:   backdrop,
		})
		if len(out) >= 10 {
			break
		}
	}
	return out, nil
}

// IdentifyBangumi queries Bangumi's public subject search API.
func IdentifyBangumi(ctx context.Context, token, proxyURL, query string) ([]MediaIdentifyResult, error) {
	u := fmt.Sprintf("https://api.bgm.tv/search/subject/%s?type=2&responseGroup=medium&max_results=8", url.PathEscape(query))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Cirro/2.0 (media-manager)")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := metadataHTTPClient(proxyURL).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("Bangumi 请求失败 HTTP %d", resp.StatusCode)
	}
	var payload struct {
		List []struct {
			ID     int    `json:"id"`
			Name   string `json:"name"`
			NameCN string `json:"name_cn"`
			AirDate string `json:"air_date"`
			Summary string `json:"summary"`
			Rating struct {
				Score float64 `json:"score"`
			} `json:"rating"`
			Images struct {
				Common string `json:"common"`
				Large  string `json:"large"`
			} `json:"images"`
		} `json:"list"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&payload); err != nil {
		return nil, err
	}
	out := make([]MediaIdentifyResult, 0, len(payload.List))
	for _, it := range payload.List {
		title := it.NameCN
		if title == "" {
			title = it.Name
		}
		yr := ""
		if len(it.AirDate) >= 4 {
			yr = it.AirDate[:4]
		}
		out = append(out, MediaIdentifyResult{
			Provider:      "bangumi",
			TMDBID:        it.ID,
			MediaType:     "tv",
			Title:         title,
			OriginalTitle: it.Name,
			Year:          yr,
			Rating:        fmt.Sprintf("%.1f", it.Rating.Score),
			Overview:      it.Summary,
			PosterURL:     it.Images.Common,
			BackdropURL:   it.Images.Large,
		})
	}
	return out, nil
}

// FormatStandardNFO produces Emby/Kodi-compatible XML metadata.
func FormatStandardNFO(meta MediaIdentifyResult, season, episode int) string {
	esc := func(s string) string {
		var b strings.Builder
		_ = xml.EscapeText(&b, []byte(s))
		return b.String()
	}
	if meta.MediaType == "tv" && episode > 0 {
		var buf bytes.Buffer
		fmt.Fprintf(&buf, "<?xml version=\"1.0\" encoding=\"utf-8\"?>\n<episodedetails>\n")
		fmt.Fprintf(&buf, "  <title>%s</title>\n", esc(meta.Title))
		fmt.Fprintf(&buf, "  <season>%d</season>\n  <episode>%d</episode>\n", season, episode)
		if meta.Year != "" {
			fmt.Fprintf(&buf, "  <year>%s</year>\n", esc(meta.Year))
		}
		if meta.Overview != "" {
			fmt.Fprintf(&buf, "  <plot>%s</plot>\n", esc(meta.Overview))
		}
		if meta.TMDBID > 0 {
			fmt.Fprintf(&buf, "  <uniqueid type=\"tmdb\">%d</uniqueid>\n", meta.TMDBID)
		}
		buf.WriteString("</episodedetails>\n")
		return buf.String()
	}
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "<?xml version=\"1.0\" encoding=\"utf-8\"?>\n<movie>\n")
	fmt.Fprintf(&buf, "  <title>%s</title>\n", esc(meta.Title))
	if meta.OriginalTitle != "" {
		fmt.Fprintf(&buf, "  <originaltitle>%s</originaltitle>\n", esc(meta.OriginalTitle))
	}
	if meta.Year != "" {
		fmt.Fprintf(&buf, "  <year>%s</year>\n", esc(meta.Year))
	}
	if meta.Rating != "" {
		fmt.Fprintf(&buf, "  <rating>%s</rating>\n", esc(meta.Rating))
	}
	if meta.Overview != "" {
		fmt.Fprintf(&buf, "  <plot>%s</plot>\n", esc(meta.Overview))
	}
	if meta.TMDBID > 0 {
		fmt.Fprintf(&buf, "  <uniqueid type=\"tmdb\" default=\"true\">%d</uniqueid>\n", meta.TMDBID)
	}
	buf.WriteString("</movie>\n")
	return buf.String()
}
