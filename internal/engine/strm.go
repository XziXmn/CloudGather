package engine

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/mediawarp"
	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

var _ = time.Now

// StrmRunStats captures detailed per-run SmartStrm metrics.
type StrmRunStats struct {
	Total               int
	Created             int
	Skipped             int
	Deleted             int
	Failed              int
	ExtraSynced         int
	ExtraFailed         int
	PrunedDirs          int
	CoversExtracted     int
	SanitizedNames      int
	ScanIncomplete      bool
	FlattenCollision    bool
	DeletionSkipReason  string
	ProtectedKept       int
	ProtectedReturned   int
	ScanErrors          []string
	GeneratedLocalPaths []string
}

// ProcessBDMVFiles merges /BDMV/STREAM/*.m2ts entries per movie root (case-insensitive),
// choosing the largest file and placing the logical entry at <MovieRoot>/<MovieDirName>.m2ts.
func ProcessBDMVFiles(files []storage.Entry) []storage.Entry {
	var bdmv, nonBDMV []storage.Entry
	for _, f := range files {
		norm := strings.ReplaceAll(f.Path, "\\", "/")
		if strings.Contains(strings.ToLower(norm), "/bdmv/stream/") && strings.EqualFold(filepath.Ext(f.Name), ".m2ts") {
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
		low := strings.ToLower(norm)
		if idx := strings.Index(low, "/bdmv/"); idx >= 0 {
			movieRoot := norm[:idx]
			groups[movieRoot] = append(groups[movieRoot], f)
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
		if movieRoot == "" || movieRoot == "/" || movieName == "." || movieName == "/" {
			movieName = strings.TrimSuffix(largest.Name, filepath.Ext(largest.Name))
			if movieName == "" {
				movieName = "BDMV"
			}
		}
		largest.Name = movieName + ".m2ts"
		// Keep logical dir at movieRoot so tree output lands at Movie/Movie.m2ts.strm, not BDMV/STREAM/.
		largest.ID = "bdmv_root:" + movieRoot
		selected = append(selected, largest)
	}
	return append(nonBDMV, selected...)
}

// EncodeURLPath segments path parts cleanly while preserving slashes and handling #, ?, % and Unicode.
func EncodeURLPath(rawPath string) string {
	strictReplacer := strings.NewReplacer("&", "%26", "+", "%2B", "=", "%3D", ";", "%3B", ",", "%2C")
	segs := strings.Split(strings.ReplaceAll(rawPath, "\\", "/"), "/")
	for i, s := range segs {
		segs[i] = strictReplacer.Replace(url.PathEscape(s))
	}
	return strings.Join(segs, "/")
}

// escapeMinimalPath escapes RFC 3986 delimiters (#, ?, %, space) even when full URL encoding is off
// so url.Parse never truncates the path.
func escapeMinimalPath(rawPath string) string {
	r := strings.NewReplacer("%", "%25", "#", "%23", "?", "%3F", " ", "%20", "\t", "%09")
	return r.Replace(strings.ReplaceAll(rawPath, "\\", "/"))
}

// BuildStrmContent renders the exact line written inside a .strm file (uses background context).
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
	return BuildStrmContentContext(context.Background(), format, overrideServer, customBase, storageID, file, relPath, srcDrv, mw, urlEncode, rewritePlugin, isoPlugin)
}

// BuildStrmContentContext renders the exact line written inside a .strm file, honoring ctx cancellation for direct URLs.
func BuildStrmContentContext(
	ctx context.Context,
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
	var canonicalRoute string // unescaped path.Clean route matching HandlePlay r.URL.Path
	var routeKind string      // "id" | "path"
	var routeTail string      // encoded tail after /play/{kind}/

	switch effectiveFormat {
	case "fileid":
		rawFID := file.FileID
		encFID := escapeMinimalPath(rawFID)
		if urlEncode {
			encFID = url.PathEscape(rawFID)
		}
		routeKind = "id"
		routeTail = storageID + "/" + encFID
		canonicalRoute = path.Clean(fmt.Sprintf("/play/id/%s/%s", storageID, rawFID))
		content = baseURL + "/play/id/" + routeTail

	case "path":
		cleanRaw := path.Clean("/" + strings.TrimPrefix(strings.ReplaceAll(file.Path, "\\", "/"), "/"))
		encP := escapeMinimalPath(cleanRaw)
		if urlEncode {
			encP = EncodeURLPath(cleanRaw)
		}
		routeKind = "path"
		routeTail = storageID + encP
		canonicalRoute = path.Clean("/play/path/" + storageID + cleanRaw)
		content = baseURL + "/play/path/" + routeTail

	case "direct":
		if ol, ok := srcDrv.(*storage.OpenListDriver); ok {
			content = ol.DirectLinkURL(file.Path)
		} else if u, _, err := srcDrv.ResolveDirectURL(ctx, file.Path, file.FileID); err == nil && u != "" {
			content = u
		} else {
			cleanRaw := path.Clean("/" + strings.TrimPrefix(strings.ReplaceAll(file.Path, "\\", "/"), "/"))
			encP := escapeMinimalPath(cleanRaw)
			if urlEncode {
				encP = EncodeURLPath(cleanRaw)
			}
			routeKind = "path"
			routeTail = storageID + encP
			canonicalRoute = path.Clean("/play/path/" + storageID + cleanRaw)
			content = baseURL + "/play/path/" + routeTail
		}

	case "custom":
		cb := strings.TrimRight(strings.TrimSpace(customBase), "/")
		rp := path.Clean("/" + strings.TrimPrefix(strings.ReplaceAll(relPath, "\\", "/"), "/"))
		if strings.HasPrefix(cb, "http://") || strings.HasPrefix(cb, "https://") {
			if urlEncode {
				rp = EncodeURLPath(rp)
			} else {
				rp = escapeMinimalPath(rp)
			}
		}
		content = cb + rp
	default:
		cleanRaw := path.Clean("/" + strings.TrimPrefix(strings.ReplaceAll(file.Path, "\\", "/"), "/"))
		encP := escapeMinimalPath(cleanRaw)
		if urlEncode {
			encP = EncodeURLPath(cleanRaw)
		}
		routeKind = "path"
		routeTail = storageID + encP
		canonicalRoute = path.Clean("/play/path/" + storageID + cleanRaw)
		content = baseURL + "/play/path/" + routeTail
	}

	// SmartStrm v0.4.20: apply content rewrite BEFORE signing so HMAC signature matches final URL,
	// preserving any reverse-proxy subpath prefix before /play/id/ or /play/path/.
	rewritten := ApplyContentRewrite(content, rewritePlugin)
	if rewritten != content {
		content = rewritten
		if u, err := url.Parse(content); err == nil {
			escaped := u.EscapedPath()
			prefix := ""
			if idx := strings.Index(escaped, "/play/id/"); idx >= 0 {
				prefix = escaped[:idx]
				routeKind = "id"
				routeTail = escaped[idx+len("/play/id/"):]
				canonicalRoute = path.Clean(u.Path[strings.Index(u.Path, "/play/id/"):])
			} else if idx := strings.Index(escaped, "/play/path/"); idx >= 0 {
				prefix = escaped[:idx]
				routeKind = "path"
				routeTail = escaped[idx+len("/play/path/"):]
				canonicalRoute = path.Clean(u.Path[strings.Index(u.Path, "/play/path/"):])
			} else if idx := strings.Index(u.Path, "/play/id/"); idx >= 0 {
				prefix = u.Path[:idx]
				routeKind = "id"
				routeTail = EncodeURLPath(u.Path[idx+len("/play/id/"):])
				canonicalRoute = path.Clean(u.Path[idx:])
			} else if idx := strings.Index(u.Path, "/play/path/"); idx >= 0 {
				prefix = u.Path[:idx]
				routeKind = "path"
				routeTail = EncodeURLPath(u.Path[idx+len("/play/path/"):])
				canonicalRoute = path.Clean(u.Path[idx:])
			} else {
				canonicalRoute = path.Clean(u.Path)
			}
			baseURL = u.Scheme + "://" + u.Host + strings.TrimRight(prefix, "/")
		}
	}

	isISO := strings.EqualFold(filepath.Ext(file.Name), ".iso")
	pathSignForISO := isISO && isoPlugin.Enabled && cfgBool(isoPlugin.Config, "stripSignQuery", true)

	if mw.SignEnabled && canonicalRoute != "" && (strings.Contains(content, "/play/id/") || strings.Contains(content, "/play/path/")) {
		exp := time.Now().Add(mediawarp.ParseTTL(mw.TTL)).Unix()
		sig := mediawarp.SignPlayPath(mw.SignSecret, canonicalRoute, exp)
		// For Infuse ISO compatibility, embed signature inside path so URL ends with .iso (zero query string).
		if pathSignForISO && routeKind != "" {
			suffixName := ""
			if routeKind == "id" && !strings.HasSuffix(strings.ToLower(routeTail), ".iso") {
				suffixName = "/" + url.PathEscape(file.Name)
			}
			return fmt.Sprintf("%s/play/s/%d/%s/%s/%s%s", baseURL, exp, sig, routeKind, routeTail, suffixName)
		}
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
	// Priority: webhook/node override > task explicit filter > global ext_scan > system default > built-in.
	if len(strmOpts.MediaExts) > 0 {
		return normalizeExts(strmOpts.MediaExts)
	}
	if taskFilter.ExtMode == "include" && len(taskFilter.Exts) > 0 {
		return normalizeExts(taskFilter.Exts)
	}
	if scanPlugin.Enabled {
		if list := splitCSV(cfgStr(scanPlugin.Config, "mediaExts", "")); len(list) > 0 {
			return normalizeExts(list)
		}
	}
	if len(sys.MediaExts) > 0 {
		return normalizeExts(sys.MediaExts)
	}
	return []string{"mkv", "mp4", "mov", "avi", "ts", "m2ts", "iso", "flv", "wmv", "webm", "rmvb"}
}

func resolveEffectiveCopyExts(sys store.SystemSettings, scanPlugin ResolvedPlugin, strmOpts store.StrmOptions, sidecarCfg map[string]any) []string {
	// Priority: webhook explicit copyExts > workflow sidecar_sync module > global ext_scan > task flags > system default.
	if len(strmOpts.CopyExts) > 0 {
		return normalizeExts(strmOpts.CopyExts)
	}
	if sidecarCfg == nil && scanPlugin.Enabled {
		if list := splitCSV(cfgStr(scanPlugin.Config, "copyExts", "")); len(list) > 0 {
			return normalizeExts(list)
		}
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
	if len(sys.CopyExts) > 0 && sidecarCfg == nil {
		out = append(out, sys.CopyExts...)
	}
	subSet := normalizeExts(sys.SubExts)
	imgSet := normalizeExts(sys.ImgExts)
	nfoSet := normalizeExts(sys.NfoExts)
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
	// Honor global sys.CopyExts in Workflow v2 sidecar_sync for categories explicitly enabled.
	if sidecarCfg != nil && len(sys.CopyExts) > 0 {
		for _, rawExt := range normalizeExts(sys.CopyExts) {
			inSub := containsExt(subSet, "a."+rawExt)
			inImg := containsExt(imgSet, "a."+rawExt)
			inNfo := containsExt(nfoSet, "a."+rawExt)
			if (subOn && inSub) || (imgOn && inImg) || (nfoOn && inNfo) || (otherOn && !inSub && !inImg && !inNfo) {
				out = append(out, rawExt)
			}
		}
	}
	if len(out) == 0 && !subOn && !imgOn && !nfoOn && !otherOn {
		// Respect explicit sidecar_sync module disabling all 4 categories.
		if sidecarCfg != nil {
			return nil
		}
		if len(sys.CopyExts) > 0 {
			return normalizeExts(sys.CopyExts)
		}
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
// Priority: task override/explicit filter > global ext_scan > system default.
func matchMediaSize(f storage.Entry, taskFilter store.FilterOptions, sys store.SystemSettings, scanPlugin ResolvedPlugin) bool {
	if strings.EqualFold(filepath.Ext(f.Name), ".cas") {
		return true
	}
	minB := parseSizeBytes(taskFilter.MinSize, taskFilter.MinUnit)
	maxB := parseSizeBytes(taskFilter.MaxSize, taskFilter.MaxUnit)
	if scanPlugin.Enabled {
		if minB == 0 {
			if mb := cfgInt(scanPlugin.Config, "minSizeMB", 0); mb > 0 {
				minB = int64(mb) * 1024 * 1024
			}
		}
		if maxB == 0 {
			if mb := cfgInt(scanPlugin.Config, "maxSizeMB", 0); mb > 0 {
				maxB = int64(mb) * 1024 * 1024
			}
		}
	}
	if minB == 0 && sys.MediaMinSizeMB > 0 {
		minB = int64(sys.MediaMinSizeMB) * 1024 * 1024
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
	files           []storage.Entry
	dirEntries      map[string][]storage.Entry
	dirMtimes       map[string]int64
	prunedLocalDirs []string
	complete        bool
	prunedDirs      int
	errors          []string
}

func countStrmFilesInPrunedDirs(dirs []string) int {
	total := 0
	for _, d := range dirs {
		entries, err := os.ReadDir(d)
		if err != nil {
			continue
		}
		for _, de := range entries {
			if !de.IsDir() && strings.HasSuffix(strings.ToLower(de.Name()), ".strm") {
				total++
			}
		}
	}
	return total
}

func isLeafLocalDir(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	hasStrm := false
	for _, e := range entries {
		name := e.Name()
		// Never prune BDMV disc directories because STREAM/*.m2ts updates may not bump root mtime.
		if strings.EqualFold(name, "BDMV") || strings.EqualFold(name, "index.bdmv") {
			return false
		}
		if e.IsDir() {
			return false
		}
		if strings.HasSuffix(strings.ToLower(name), ".strm") {
			hasStrm = true
		}
	}
	return hasStrm
}

const dirMtimeStateStatus = "DIR_MTIME"

func dirMtimeStateKey(remoteDir string) string {
	return "dir_mtime:" + cleanSlashPath(remoteDir)
}

func walkWithDirMtimeCheck(
	ctx context.Context,
	srcDrv storage.Driver,
	scanRoot string,
	localDstRoot string,
	dirTimeCheck bool,
	lookupSyncedDirMtime func(remoteDir string) (int64, bool),
	skipPlugin ResolvedPlugin,
	taskKeywords []string,
	ignoreRe *regexp.Regexp,
	delayPlugin ResolvedPlugin,
	fallbackDelayMs int,
	jitter bool,
	scanConc int,
) walkResult {
	res := walkResult{
		dirEntries: make(map[string][]storage.Entry),
		dirMtimes:  make(map[string]int64),
		complete:   true,
	}
	if scanConc > 8 {
		scanConc = 8
	}
	visited := make(map[string]bool)
	skipMode := strings.ToLower(strings.TrimSpace(cfgStr(skipPlugin.Config, "mode", "exclude")))

	if scanConc <= 1 {
		var walk func(cur string, depth int)
		walk = func(cur string, depth int) {
			if ctx.Err() != nil {
				res.complete = false
				return
			}
			if depth > 24 {
				res.complete = false
				res.errors = append(res.errors, fmt.Sprintf("%s: 目录层级超过安全上限（24 层），已中止扫描", cur))
				return
			}
			visitKey := walkDirVisitKey(srcDrv, cur)
			if visited[visitKey] {
				return
			}
			visited[visitKey] = true
			items, err := srcDrv.List(ctx, cur)
			// SmartStrm v0.4.7: delay even when listing fails.
			ApplyDelay(ctx, delayPlugin, fallbackDelayMs, jitter)
			if err != nil {
				res.complete = false
				res.errors = append(res.errors, fmt.Sprintf("%s: %s", cur, SanitizeErrForLog(err)))
				return
			}
			res.dirEntries[cleanSlashPath(cur)] = items
			for _, it := range items {
				if ctx.Err() != nil {
					res.complete = false
					return
				}
				if ignoreRe != nil && ignoreRe.MatchString(it.Path) {
					continue
				}
				if !it.IsDir || skipMode != "include" {
					if !ShouldKeepByKeywordFilter(it.Name, skipPlugin, taskKeywords) {
						continue
					}
				}
				if it.IsDir {
					cleanItPath := cleanSlashPath(it.Path)
					res.dirMtimes[cleanItPath] = it.MtimeNs
					if dirTimeCheck && localDstRoot != "" && lookupSyncedDirMtime != nil && it.MtimeNs > 0 {
						rel := relUnderRoot(it.Path, scanRoot, it.Name)
						if rel != "" {
							if localDir, jerr := storage.SafeJoin(localDstRoot, rel); jerr == nil {
								if info, serr := os.Stat(localDir); serr == nil && info.IsDir() && isLeafLocalDir(localDir) {
									if syncedMt, ok := lookupSyncedDirMtime(cleanItPath); ok && syncedMt > 0 && it.MtimeNs <= syncedMt {
										res.prunedDirs++
										res.prunedLocalDirs = append(res.prunedLocalDirs, localDir)
										continue
									}
								}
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
		sort.Slice(res.files, func(i, j int) bool {
			return cleanSlashPath(res.files[i].Path) < cleanSlashPath(res.files[j].Path)
		})
		res.files = dedupeSortedEntries(res.files)
		sort.Strings(res.errors)
		sort.Strings(res.prunedLocalDirs)
		return res
	}

	// Strict level-by-level bounded worker pool for concurrent directory listing:
	// preserves parallelism within each depth while sorting & deduplicating next-level
	// aliases deterministically by canonical key to avoid symlink path jitter.
	type scanJob struct {
		dir   string
		depth int
	}
	currentLevel := []scanJob{{dir: scanRoot, depth: 0}}
	visited[walkDirVisitKey(srcDrv, scanRoot)] = true
	for len(currentLevel) > 0 {
		if ctx.Err() != nil {
			res.complete = false
			break
		}
		var mu sync.Mutex
		var nextLevel []scanJob
		nextIdx := 0
		workers := scanConc
		if workers > len(currentLevel) {
			workers = len(currentLevel)
		}
		var wg sync.WaitGroup
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for {
					mu.Lock()
					if nextIdx >= len(currentLevel) {
						mu.Unlock()
						return
					}
					job := currentLevel[nextIdx]
					nextIdx++
					mu.Unlock()

					if ctx.Err() != nil {
						mu.Lock()
						res.complete = false
						mu.Unlock()
						continue
					}
					items, err := srcDrv.List(ctx, job.dir)
					ApplyDelay(ctx, delayPlugin, fallbackDelayMs, jitter)

					var subJobs []scanJob
					var localFiles []storage.Entry
					localMtimes := make(map[string]int64)
					var localPruned []string
					var localDepthErrs []string
					prunedCnt := 0
					if err == nil {
						for _, it := range items {
							if ignoreRe != nil && ignoreRe.MatchString(it.Path) {
								continue
							}
							if !it.IsDir || skipMode != "include" {
								if !ShouldKeepByKeywordFilter(it.Name, skipPlugin, taskKeywords) {
									continue
								}
							}
							if it.IsDir {
								cleanItPath := cleanSlashPath(it.Path)
								localMtimes[cleanItPath] = it.MtimeNs
								if dirTimeCheck && localDstRoot != "" && lookupSyncedDirMtime != nil && it.MtimeNs > 0 {
									rel := relUnderRoot(it.Path, scanRoot, it.Name)
									if rel != "" {
										if localDir, jerr := storage.SafeJoin(localDstRoot, rel); jerr == nil {
											if info, serr := os.Stat(localDir); serr == nil && info.IsDir() && isLeafLocalDir(localDir) {
												if syncedMt, ok := lookupSyncedDirMtime(cleanItPath); ok && syncedMt > 0 && it.MtimeNs <= syncedMt {
													prunedCnt++
													localPruned = append(localPruned, localDir)
													continue
												}
											}
										}
									}
								}
								if job.depth+1 <= 24 {
									subJobs = append(subJobs, scanJob{dir: it.Path, depth: job.depth + 1})
								} else {
									localDepthErrs = append(localDepthErrs, fmt.Sprintf("%s: 目录层级超过安全上限（24 层），已中止扫描", it.Path))
								}
							} else {
								localFiles = append(localFiles, it)
							}
						}
					}

					mu.Lock()
					if err != nil {
						res.complete = false
						res.errors = append(res.errors, fmt.Sprintf("%s: %s", job.dir, SanitizeErrForLog(err)))
					} else {
						res.dirEntries[cleanSlashPath(job.dir)] = items
						res.files = append(res.files, localFiles...)
						for k, v := range localMtimes {
							res.dirMtimes[k] = v
						}
						if len(localDepthErrs) > 0 {
							res.complete = false
							res.errors = append(res.errors, localDepthErrs...)
						}
						if prunedCnt > 0 {
							res.prunedDirs += prunedCnt
							res.prunedLocalDirs = append(res.prunedLocalDirs, localPruned...)
						}
						nextLevel = append(nextLevel, subJobs...)
					}
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
		sort.Slice(nextLevel, func(i, j int) bool {
			return cleanSlashPath(nextLevel[i].dir) < cleanSlashPath(nextLevel[j].dir)
		})
		deduped := make([]scanJob, 0, len(nextLevel))
		for _, sj := range nextLevel {
			vk := walkDirVisitKey(srcDrv, sj.dir)
			if !visited[vk] {
				visited[vk] = true
				deduped = append(deduped, sj)
			}
		}
		currentLevel = deduped
	}
	sort.Slice(res.files, func(i, j int) bool {
		return cleanSlashPath(res.files[i].Path) < cleanSlashPath(res.files[j].Path)
	})
	res.files = dedupeSortedEntries(res.files)
	sort.Strings(res.errors)
	sort.Strings(res.prunedLocalDirs)
	return res
}

func dedupeSortedEntries(sorted []storage.Entry) []storage.Entry {
	if len(sorted) <= 1 {
		return sorted
	}
	out := sorted[:1]
	prev := cleanSlashPath(sorted[0].Path)
	for _, ent := range sorted[1:] {
		cur := cleanSlashPath(ent.Path)
		if cur == prev {
			continue
		}
		prev = cur
		out = append(out, ent)
	}
	return out
}

var (
	sidecarSubModTags = map[string]bool{
		"forced": true, "default": true, "sdh": true, "hi": true, "cc": true,
		"hans": true, "hant": true, "zh-hans": true, "zh-hant": true,
		"zh-cn": true, "zh-tw": true, "zh-hk": true, "zh-sg": true,
		"chs": true, "cht": true, "zh": true, "chi": true, "zho": true, "cn": true, "gb": true, "big5": true,
		"en": true, "eng": true, "en-us": true, "en-gb": true,
		"ja": true, "jp": true, "jpn": true, "ko": true, "kr": true, "kor": true,
		"fr": true, "fre": true, "fra": true, "de": true, "ger": true, "deu": true,
		"es": true, "spa": true, "ru": true, "rus": true, "pt": true, "por": true, "pt-br": true,
		"it": true, "ita": true, "ar": true, "ara": true, "th": true, "tha": true, "vi": true, "vie": true,
		"sc": true, "tc": true, "und": true, "mul": true, "bilingual": true, "dual": true,
		"signs": true, "songs": true, "commentary": true, "dub": true, "ass": true, "ssa": true,
	}
	disambigEditionRe = regexp.MustCompile(`(?i)(?:^|[\s._\-\(\[【])(REMUX|HDR10\+?|HDR10Plus|HDR10P|DoVi|DV|HDR|SDR|IMAX|EXTENDED|UNRATED|UNCUT|DIRECTOR'?S?[\s._-]*CUT|THEATRICAL)(?:$|[\s._\-\)\]】])`)
)

func isSubtitleExt(ext string) bool {
	switch strings.ToLower(ext) {
	case ".srt", ".ass", ".ssa", ".vtt", ".sub", ".idx", ".sup":
		return true
	}
	return false
}

func isExactSidecarOfStem(name, stem string) bool {
	if stem == "" || len(name) <= len(stem) {
		return false
	}
	if !strings.HasPrefix(strings.ToLower(name), strings.ToLower(stem)) {
		return false
	}
	rest := strings.ToLower(name[len(stem):])
	// Exact -poster/-fanart/-thumb/-clearlogo/-banner/-disc suffixes.
	for _, pfx := range []string{"-poster.", "-fanart.", "-thumb.", "-clearlogo.", "-clearart.", "-banner.", "-disc.", "-landscape.", "-logo."} {
		if strings.HasPrefix(rest, pfx) {
			return true
		}
	}
	if strings.HasPrefix(rest, ".") {
		parts := strings.Split(rest[1:], ".")
		if len(parts) == 1 {
			return true
		}
		finalExt := "." + parts[len(parts)-1]
		// For NFO / artwork images, forbid arbitrary multi-segment extensions like .2160p.nfo or .Part2.jpg.
		if !isSubtitleExt(finalExt) {
			return false
		}
		// For subtitles, every segment before the final extension must be a known language or modifier tag.
		if len(parts) >= 2 && len(parts) <= 4 {
			for _, mid := range parts[:len(parts)-1] {
				if len(mid) == 0 || len(mid) > 16 || !sidecarSubModTags[mid] {
					return false
				}
			}
			return true
		}
	}
	return false
}

type plannedStrmOutput struct {
	entry         storage.Entry
	logicalPath   string
	rel           string
	outName       string
	outRel        string
	cloud         string
	remoteRenamed bool
}

func extractDisambigTag(videoName string) string {
	info := ParseMediaInfoFull(videoName)
	var parts []string
	if info.PartTag != "" {
		parts = append(parts, info.PartTag)
	}
	if info.Quality != "" && strings.ToLower(info.Quality) != "remux" {
		parts = append(parts, info.Quality)
	}
	if len(parts) < 2 {
		stem, _ := StripMediaCompoundExt(videoName)
		if matches := disambigEditionRe.FindAllStringSubmatch(stem, -1); len(matches) > 0 {
			seen := make(map[string]bool)
			for _, m := range matches {
				if len(parts) >= 2 {
					break
				}
				tok := strings.ToUpper(strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(m[1]), ".", " "), "_", " "))
				if strings.HasPrefix(tok, "DIRECTOR") {
					tok = "DIRECTORS CUT"
				} else if tok == "DOVI" {
					tok = "DV"
				}
				if tok == "" || seen[tok] {
					continue
				}
				if info.Quality != "" && strings.EqualFold(tok, info.Quality) {
					continue
				}
				seen[tok] = true
				parts = append(parts, tok)
			}
		}
	}
	return strings.Join(parts, " ")
}

func insertBeforeCloudSuffixBounded(outName, addition, cloud string, maxBytes int, trim bool) string {
	base, extPart := StripMediaCompoundExt(outName)
	core := base
	cloudSfx := ""
	if cloud != "" {
		for _, sfx := range []string{"(" + cloud + ")", "（" + cloud + "）", "-" + cloud} {
			if strings.HasSuffix(base, sfx) && len(base) > len(sfx) {
				core = base[:len(base)-len(sfx)]
				cloudSfx = sfx
				break
			}
		}
	}
	if maxBytes > 0 {
		allowed := maxBytes - len(extPart) - len(cloudSfx) - len(addition)
		if allowed <= 0 && cloudSfx != "" {
			cloudSfx = ""
			allowed = maxBytes - len(extPart) - len(addition)
		}
		if allowed > 0 {
			if len(core) > allowed {
				core = truncateUTF8Bytes(core, allowed)
				if trim {
					core = strings.TrimRight(strings.TrimSpace(core), ". ")
				}
			}
		} else {
			core = ""
		}
	}
	return core + addition + cloudSfx + extPart
}

func buildPlannedOutRel(structure, rel, outName string) string {
	if structure == "flat" {
		return outName
	}
	relDir := path.Dir(rel)
	if relDir == "." || relDir == "/" {
		return outName
	}
	return path.Join(relDir, outName)
}

func disambiguateStrmOutputs(
	videos []storage.Entry,
	scanRoot string,
	structure string,
	srcSt store.Storage,
	namePlugin ResolvedPlugin,
	isoPlugin ResolvedPlugin,
	cleanPlugin ResolvedPlugin,
	remoteRenamed map[string]bool,
) (planned []plannedStrmOutput, outNameByPath map[string]string, flatCollision bool, disambigCount int) {
	return disambiguateStrmOutputsWithAI(
		context.Background(), nil, store.SystemSettings{},
		videos, scanRoot, structure, srcSt, namePlugin, isoPlugin, cleanPlugin, remoteRenamed,
	)
}

func disambiguateStrmOutputsWithAI(
	aiCtx context.Context,
	db *store.DB,
	sys store.SystemSettings,
	videos []storage.Entry,
	scanRoot string,
	structure string,
	srcSt store.Storage,
	namePlugin ResolvedPlugin,
	isoPlugin ResolvedPlugin,
	cleanPlugin ResolvedPlugin,
	remoteRenamed map[string]bool,
) (planned []plannedStrmOutput, outNameByPath map[string]string, flatCollision bool, disambigCount int) {
	planned = make([]plannedStrmOutput, len(videos))
	groups := make(map[string][]int)
	aiFailCounter := new(atomic.Int32)
	sanitizeLocal := func(name string) string {
		return SanitizeFilenameText(
			name,
			cfgStr(cleanPlugin.Config, "replace", "_"),
			cfgBool(cleanPlugin.Config, "trim", true),
			cfgBool(cleanPlugin.Config, "compatTruncate", true),
		)
	}
	maxBytes := 255
	trimName := cfgBool(cleanPlugin.Config, "trim", true)
	if cleanPlugin.Enabled && cfgBool(cleanPlugin.Config, "compatTruncate", true) {
		maxBytes = 230
	}

	for i, f := range videos {
		logicalPath := f.Path
		if strings.HasPrefix(f.ID, "bdmv_root:") {
			logicalPath = path.Join(strings.TrimPrefix(f.ID, "bdmv_root:"), f.Name)
		}
		rel := relUnderRoot(logicalPath, scanRoot, f.Name)
		ctx := StrmNameContext{StorageName: srcSt.Name, DriverType: srcSt.DriverType, RelPath: rel}
		outName := BuildStrmFilenameWithAI(aiCtx, db, sys, f.Name, ctx, namePlugin, isoPlugin, aiFailCounter)
		wasRemoteRenamed := remoteRenamed[f.Path]
		if cleanPlugin.Enabled {
			outName = sanitizeLocal(outName)
		}
		cloud := resolveCloudLabel(ctx, cfgStr(namePlugin.Config, "cloudLabel", ""))
		outRel := buildPlannedOutRel(structure, rel, outName)
		planned[i] = plannedStrmOutput{
			entry:         f,
			logicalPath:   logicalPath,
			rel:           rel,
			outName:       outName,
			outRel:        outRel,
			cloud:         cloud,
			remoteRenamed: wasRemoteRenamed,
		}
		key := strings.ToLower(outRel)
		groups[key] = append(groups[key], i)
	}

	// Detect collisions across all modes; preserve flatCollision guardrail in flat mode.
	for _, idxs := range groups {
		if len(idxs) <= 1 {
			continue
		}
		if structure == "flat" {
			flatCollision = true
		}
		sort.Slice(idxs, func(a, b int) bool {
			return planned[idxs[a]].entry.Path < planned[idxs[b]].entry.Path
		})
		for _, idx := range idxs {
			tag := extractDisambigTag(planned[idx].entry.Name)
			if tag == "" {
				continue
			}
			cand := insertBeforeCloudSuffixBounded(planned[idx].outName, " ["+tag+"]", planned[idx].cloud, maxBytes, trimName)
			if cleanPlugin.Enabled {
				cand = sanitizeLocal(cand)
			}
			planned[idx].outName = cand
			planned[idx].outRel = buildPlannedOutRel(structure, planned[idx].rel, cand)
			disambigCount++
		}
	}

	// Final deterministic uniqueness guarantee: append (2), (3)... if any collision still remains.
	order := make([]int, len(planned))
	for i := range order {
		order[i] = i
	}
	sort.Slice(order, func(a, b int) bool {
		return planned[order[a]].entry.Path < planned[order[b]].entry.Path
	})
	used := make(map[string]bool, len(planned))
	maxAttempts := len(planned) + 1000
	for _, idx := range order {
		baseName := planned[idx].outName
		lowRel := strings.ToLower(planned[idx].outRel)
		if !used[lowRel] {
			used[lowRel] = true
			continue
		}
		if structure == "flat" {
			flatCollision = true
		}
		resolved := false
		for n := 2; n <= maxAttempts; n++ {
			cand := insertBeforeCloudSuffixBounded(baseName, fmt.Sprintf(" (%d)", n), planned[idx].cloud, maxBytes, trimName)
			if cleanPlugin.Enabled {
				cand = sanitizeLocal(cand)
			}
			candRel := buildPlannedOutRel(structure, planned[idx].rel, cand)
			candLow := strings.ToLower(candRel)
			if !used[candLow] {
				planned[idx].outName = cand
				planned[idx].outRel = candRel
				used[candLow] = true
				disambigCount++
				resolved = true
				break
			}
		}
		if !resolved {
			sum := sha1.Sum([]byte(fmt.Sprintf("%s#%d", planned[idx].entry.Path, idx)))
			cand := insertBeforeCloudSuffixBounded(baseName, "_"+hex.EncodeToString(sum[:4]), planned[idx].cloud, maxBytes, trimName)
			if cleanPlugin.Enabled {
				cand = sanitizeLocal(cand)
			}
			candRel := buildPlannedOutRel(structure, planned[idx].rel, cand)
			planned[idx].outName = cand
			planned[idx].outRel = candRel
			used[strings.ToLower(candRel)] = true
			disambigCount++
		}
	}

	outNameByPath = make(map[string]string, len(planned))
	for _, pl := range planned {
		outNameByPath[pl.entry.Path] = pl.outName
	}
	return planned, outNameByPath, flatCollision, disambigCount
}

func isFourDigitYear(s string) bool {
	if len(s) != 4 {
		return false
	}
	for i := 0; i < 4; i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// StrmOutputTarget identifies one enabled STRM output root of a pipeline (supports multi strm_gen nodes).
type StrmOutputTarget struct {
	StorageID    string
	Path         string
	NodeID       string
	SrcStorageID string
	SrcPath      string
}

// PipelineHasEnabledStrm reports whether the pipeline has an active STRM generation stage.
func PipelineHasEnabledStrm(p store.Pipeline) bool {
	if p.Workflow != nil && len(p.Workflow.Nodes) > 0 {
		for _, n := range p.Workflow.Nodes {
			if n.Enabled && n.Type == "strm_gen" {
				return true
			}
		}
		return false
	}
	if len(p.Modules) > 0 {
		for _, m := range p.Modules {
			if m.Enabled && m.Type == "strm_gen" {
				return true
			}
		}
		return false
	}
	for _, st := range p.Steps {
		if strings.EqualFold(strings.TrimSpace(st), "strm") {
			return true
		}
	}
	return false
}

// CollectPipelineStrmOutputs returns deduplicated local/remote STRM output targets across all enabled strm_gen nodes.
func CollectPipelineStrmOutputs(p store.Pipeline) []StrmOutputTarget {
	out := make([]StrmOutputTarget, 0)
	seen := make(map[string]bool)
	add := func(stID, pth, nodeID, srcID, srcP string) {
		stID = strings.TrimSpace(stID)
		if stID == "" {
			return
		}
		cleanP := cleanSlashPath(pth)
		if strings.TrimSpace(srcID) == "" {
			srcID = p.SrcStorage
		}
		if strings.TrimSpace(srcP) == "" {
			srcP = p.SrcPath
		}
		cleanSrc := cleanSlashPath(srcP)
		key := stID + "|" + cleanP + "|" + strings.TrimSpace(nodeID) + "|" + strings.TrimSpace(srcID) + "|" + cleanSrc
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, StrmOutputTarget{
			StorageID:    stID,
			Path:         cleanP,
			NodeID:       nodeID,
			SrcStorageID: strings.TrimSpace(srcID),
			SrcPath:      cleanSrc,
		})
	}
	if p.Workflow != nil && len(p.Workflow.Nodes) > 0 {
		var prevOut *store.WorkflowEndpoint
		for _, n := range p.Workflow.Nodes {
			if !n.Enabled {
				continue
			}
			switch n.Type {
			case "file_sync":
				outFallbackID, outFallbackPath := p.DstStorage, p.DstPath
				if p.MidStorage != "" {
					outFallbackID, outFallbackPath = p.MidStorage, p.MidPath
				}
				oID, oPath, _ := resolveNodeEndpoint(n.Output, nil, outFallbackID, outFallbackPath)
				prevOut = &store.WorkflowEndpoint{Mode: "explicit", StorageID: oID, Path: oPath}
			case "strm_gen":
				inID, inPath, _ := resolveNodeEndpoint(n.Input, prevOut, p.SrcStorage, p.SrcPath)
				// Match workflow_v2.go: never inherit upstream file_sync output as STRM output when omitted.
				oID, oPath, _ := resolveNodeEndpoint(n.Output, nil, p.DstStorage, p.DstPath)
				add(oID, oPath, n.ID, inID, inPath)
				prevOut = &store.WorkflowEndpoint{Mode: "explicit", StorageID: oID, Path: oPath}
			case "metadata_scrape", "metadata_complete", "metadata_zh":
				inID, inPath, _ := resolveNodeEndpoint(n.Input, prevOut, p.DstStorage, p.DstPath)
				oID, oPath, _ := resolveNodeEndpoint(n.Output, prevOut, inID, inPath)
				prevOut = &store.WorkflowEndpoint{Mode: "explicit", StorageID: oID, Path: oPath}
			}
		}
		// Never fall back to DstPath for workflows without an enabled strm_gen node.
		return out
	}
	if len(out) == 0 && PipelineHasEnabledStrm(p) {
		add(p.DstStorage, p.DstPath, "", p.SrcStorage, p.SrcPath)
	}
	return out
}

// ExecuteStrmModule runs the full SmartStrm + V1 STRM generation pipeline with default pipeline scope.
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
	return r.ExecuteStrmModuleWithScope(
		ctx, p, rec, srcStorageID, srcDrv, dstSt, dstDrv,
		scanRoot, targetRoot, effPlugins,
		sidecarEnabled, sidecarCfg, coverEnabled, coverCfg,
		forceOverwrite, p.ID, "", "",
	)
}

// normalizeStrmContentForCompare strips volatile HMAC exp/sig from Cirro /play/ URLs
// only when the existing signature still has >10 minutes of remaining validity (otherwise forces refresh).
func normalizeStrmContentForCompare(raw string, checkExpiry bool) string {
	s := strings.TrimSpace(raw)
	if !strings.Contains(s, "/play/") {
		return s
	}
	u, err := url.Parse(s)
	if err != nil {
		return s
	}
	const refreshMargin = 10 * time.Minute
	if idx := strings.Index(u.Path, "/play/s/"); idx >= 0 {
		prefix := u.Path[:idx]
		segs := strings.SplitN(strings.TrimPrefix(u.Path[idx:], "/play/s/"), "/", 4)
		if len(segs) == 4 && (segs[2] == "id" || segs[2] == "path") {
			if checkExpiry {
				exp, perr := strconv.ParseInt(segs[0], 10, 64)
				if perr != nil || time.Until(time.Unix(exp, 0)) <= refreshMargin {
					return s
				}
			}
			u.Path = prefix + "/play/" + segs[2] + "/" + segs[3]
			return u.String()
		}
	}
	q := u.Query()
	expStr := q.Get("exp")
	if expStr != "" && q.Get("sig") != "" {
		if checkExpiry {
			exp, perr := strconv.ParseInt(expStr, 10, 64)
			if perr != nil || time.Until(time.Unix(exp, 0)) <= refreshMargin {
				return s
			}
		}
		q.Del("exp")
		q.Del("sig")
		u.RawQuery = q.Encode()
		return u.String()
	}
	return s
}

// ExecuteStrmModuleWithScope runs the full SmartStrm + V1 STRM generation pipeline with explicit
// protection state scoping (scopeKey isolates multi strm_gen nodes; scopePrefix isolates subpath syncs).
func (r *Runner) ExecuteStrmModuleWithScope(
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
	scopeKey string,
	scopePrefix string,
	stateBaseDir string,
) StrmRunStats {
	stats := StrmRunStats{}
	sys, _ := r.db.GetSystemSettings()
	mw, _ := r.db.GetMediaWarpSettings()
	srcSt, _ := r.db.GetStorage(srcStorageID, false)
	effectiveScopeKey := strings.TrimSpace(scopeKey)
	if effectiveScopeKey == "" {
		effectiveScopeKey = p.ID
	}

	skipPlugin := effPlugins["ext_skip"]
	scanPlugin := effPlugins["ext_scan"]
	rewritePlugin := effPlugins["ext_rewrite"]
	cleanPlugin := effPlugins["ext_clean"]
	namePlugin := effPlugins["ext_name"]
	isoPlugin := effPlugins["ext_iso"]
	delayPlugin := effPlugins["ext_delay"]
	thumbPlugin := effPlugins["ext_thumb"]
	if coverEnabled {
		mergedCover := cloneMap(thumbPlugin.Config)
		for k, v := range coverCfg {
			if s, ok := v.(string); ok && strings.TrimSpace(s) == "" && k == "userAgent" {
				continue
			}
			mergedCover[k] = v
		}
		thumbPlugin = ResolvedPlugin{ID: "ext_thumb", Enabled: true, Config: mergedCover}
	}

	var ignoreRe *regexp.Regexp
	regexStr := p.Filter.IgnoreRegex
	if scanPlugin.Enabled {
		if rStr := cfgStr(scanPlugin.Config, "ignoreRegex", ""); rStr != "" {
			regexStr = rStr
		}
	}
	if regexStr != "" {
		var rerr error
		ignoreRe, rerr = regexp.Compile(regexStr)
		if rerr != nil {
			msg := fmt.Sprintf("忽略正则语法非法（%s）：%v", regexStr, rerr)
			stats.ScanIncomplete = true
			stats.Failed++
			stats.ScanErrors = append(stats.ScanErrors, msg)
			r.log(rec.ID, p.ID, p.Name, "err", msg)
			return stats
		}
	}

	localTargetDir := ""
	if dstSt.DriverType == "local" {
		if resolved, err := storage.SafeJoin(dstSt.Config.RootPath, targetRoot); err == nil {
			localTargetDir = resolved
		}
	}

	urlEncode := p.Strm.URLEncode
	dirTimeCheck := p.Strm.DirTimeCheck
	// Full overwrite, content-compare healing, or cloud drives whose parent mtime does not bubble up
	// (pan123/guangya) must bypass dir_time_check pruning to prevent silently skipping new episodes.
	if forceOverwrite || p.Strm.CompareContent {
		dirTimeCheck = false
	}
	if srcSt.DriverType == "pan123" || srcSt.DriverType == "pan123_oauth" || srcSt.DriverType == "guangya" {
		dirTimeCheck = false
	}
	updateMode := p.Strm.UpdateMode
	if updateMode == "" {
		if p.Strm.SyncDeleteCloud {
			updateMode = "sync"
		} else {
			updateMode = "incremental"
		}
	}
	keepLocalAsset := p.Strm.KeepLocalAsset || p.Strm.KeepLocal

	var lookupSyncedDirMtime func(remoteDir string) (int64, bool)
	if dirTimeCheck && r.db != nil {
		lookupSyncedDirMtime = func(remoteDir string) (int64, bool) {
			_, mt, exists, err := r.db.GetFileStateErr(effectiveScopeKey, dirMtimeStateKey(remoteDir))
			return mt, err == nil && exists && mt > 0
		}
	}
	walkRes := walkWithDirMtimeCheck(
		ctx, srcDrv, scanRoot, localTargetDir, dirTimeCheck, lookupSyncedDirMtime,
		skipPlugin, p.Filter.SkipKeywords, ignoreRe,
		delayPlugin, p.Filter.DelayMs, p.Filter.Jitter,
		p.Filter.ScanConc,
	)
	stats.ScanIncomplete = !walkRes.complete
	stats.PrunedDirs = walkRes.prunedDirs
	stats.ScanErrors = walkRes.errors
	prunedStrmCount := countStrmFilesInPrunedDirs(walkRes.prunedLocalDirs)
	if prunedStrmCount > 0 {
		stats.Skipped += prunedStrmCount
	}

	if !walkRes.complete {
		r.log(rec.ID, p.ID, p.Name, "warn", fmt.Sprintf("远端扫描不完整（%d 处异常），本轮跳过全部删除决策", len(walkRes.errors)))
	}
	if walkRes.prunedDirs > 0 {
		r.log(rec.ID, p.ID, p.Name, "info", fmt.Sprintf("目录时间检查跳过 %d 个未变动目录（%d 个 STRM）", walkRes.prunedDirs, prunedStrmCount))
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

	// Optional BDMV Blu-ray disc main stream consolidation.
	if p.Strm.BDMVMerge {
		videos = ProcessBDMVFiles(videos)
	}
	stats.Total = len(videos)

	// Flatten collision protection: abort deletion if two remote files map to one .strm.
	// Flatten collision protection: abort deletion if two remote files map to one .strm.
	generatedRelSet := make(map[string]bool)
	generatedLocalSet := make(map[string]bool)
	normLocalKey := func(p string) string {
		c := filepath.Clean(p)
		if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
			return strings.ToLower(c)
		}
		return c
	}
	r.log(rec.ID, p.ID, p.Name, "info", fmt.Sprintf("扫描到 %d 个待生成视频（过滤后）", len(videos)))

	// Optional remote filename sanitization runs BEFORE disambiguation & sidecar mapping
	// so every downstream lookup uses the final remote name and path.
	// Never rename logical BDMV entries in-place on remote storage (would corrupt BDMV/STREAM/*.m2ts).
	remoteRenamed := make(map[string]bool)
	if cleanPlugin.Enabled {
		for i, f := range videos {
			if ctx.Err() != nil {
				rec.Status = "cancelled"
				break
			}
			if strings.HasPrefix(f.ID, "bdmv_root:") {
				continue
			}
			oldName := f.Name
			if fixed, changed, err := SanitizeRemoteFilename(ctx, srcDrv, f, cleanPlugin); err == nil && changed {
				remoteRenamed[fixed.Path] = true
				rp := cleanSlashPath(path.Dir(f.Path))
				oldStem := strings.TrimSuffix(oldName, filepath.Ext(oldName))
				newStem := strings.TrimSuffix(fixed.Name, filepath.Ext(fixed.Name))
				for j, e := range walkRes.dirEntries[rp] {
					if e.Name == oldName {
						walkRes.dirEntries[rp][j] = fixed
					} else if isExactSidecarOfStem(e.Name, oldStem) {
						if !IsLocalScrapedAsset(e.Name) {
							continue
						}
						cand := newStem + strings.TrimPrefix(e.Name, oldStem)
						if err := srcDrv.Rename(ctx, e.Path, cand); err == nil {
							walkRes.dirEntries[rp][j].Name = cand
							walkRes.dirEntries[rp][j].Path = path.Clean(path.Dir(e.Path) + "/" + cand)
						} else {
							r.log(rec.ID, p.ID, p.Name, "warn", "远端附属文件联动重命名失败："+e.Name+" -> "+SanitizeErrForLog(err))
						}
					}
				}
				videos[i] = fixed
				stats.SanitizedNames++
			}
		}
	}

	plannedOutputs, videoOutNameByPath, flatCollision, disambigCount := disambiguateStrmOutputsWithAI(
		ctx, r.db, sys,
		videos, scanRoot, p.Strm.Structure, srcSt, namePlugin, isoPlugin, cleanPlugin, remoteRenamed,
	)
	if flatCollision {
		stats.FlattenCollision = true
		stats.DeletionSkipReason = "flatten_collision"
		r.log(rec.ID, p.ID, p.Name, "warn", "检测到平铺重名冲突，已自动消歧并跳过本轮删除")
	} else if disambigCount > 0 {
		r.log(rec.ID, p.ID, p.Name, "warn", fmt.Sprintf("检测到同目录多版本重名，已自动消歧 %d 个文件", disambigCount))
	}

	// Group videos by parent dir for sidecar sync + Chtimes / persisted remote dir mtime.
	syncedSidecarDirs := make(map[string]bool)
	syncedShowRootSidecarDirs := make(map[string]bool)
	writtenLocalDirs := make(map[string]int64)
	failedLocalDirs := make(map[string]bool)
	bdmvLocalDirs := make(map[string]bool)
	syncedRemoteDirs := make(map[string]int64)
	failedRemoteDirs := make(map[string]bool)
	bdmvRemoteDirs := make(map[string]bool)
	extraVideosByDir := make(map[string][]storage.Entry)
	for _, pl := range plannedOutputs {
		if strings.HasPrefix(pl.entry.ID, "bdmv_root:") {
			mr := strings.TrimPrefix(pl.entry.ID, "bdmv_root:")
			extraVideosByDir[mr] = append(extraVideosByDir[mr], pl.entry)
		}
	}

	for _, pl := range plannedOutputs {
		if ctx.Err() != nil {
			rec.Status = "cancelled"
			break
		}
		f := pl.entry
		realRel := relUnderRootStrm(f.Path, scanRoot, f.Name)
		outName := pl.outName
		outRel := pl.outRel
		if outRel == "" || strings.HasPrefix(outRel, "../") || strings.Contains(outRel, "/../") || outRel == ".." {
			stats.Failed++
			r.log(rec.ID, p.ID, p.Name, "err", "拒绝非法输出相对路径："+outName)
			continue
		}
		strmRel := filepath.ToSlash(filepath.Join(targetRoot, outRel))
		localStrmPath := ""
		if localTargetDir != "" {
			var jerr error
			localStrmPath, jerr = storage.SafeJoin(localTargetDir, outRel)
			if jerr != nil {
				stats.Failed++
				r.log(rec.ID, p.ID, p.Name, "err", "拦截越界输出路径："+outName)
				continue
			}
			generatedLocalSet[normLocalKey(localStrmPath)] = true
			if strings.HasPrefix(f.ID, "bdmv_root:") {
				bdmvLocalDirs[filepath.Dir(localStrmPath)] = true
			}
		}
		generatedRelSet[strmRel] = true

		// Sync directory sidecars & extract cover BEFORE skipping existing .strm,
		// so newly added subtitles/NFOs still sync in incremental mode.
		remoteParent := cleanSlashPath(path.Dir(f.Path))
		if strings.HasPrefix(f.ID, "bdmv_root:") {
			remoteParent = cleanSlashPath(strings.TrimPrefix(f.ID, "bdmv_root:"))
			bdmvRemoteDirs[remoteParent] = true
		}
		markDirSynced := func() {
			if !bdmvRemoteDirs[remoteParent] && !failedRemoteDirs[remoteParent] {
				if mt := walkRes.dirMtimes[remoteParent]; mt > 0 {
					syncedRemoteDirs[remoteParent] = mt
				}
			}
			if localStrmPath != "" {
				parent := filepath.Dir(localStrmPath)
				if !bdmvLocalDirs[parent] && !failedLocalDirs[parent] {
					if mt := walkRes.dirMtimes[remoteParent]; mt > 0 {
						writtenLocalDirs[parent] = mt
					}
				}
			}
		}
		sidecarOverwrite := forceOverwrite || p.Strm.Overwrite || cfgBool(sidecarCfg, "overwrite", false)
		if len(copyExts) > 0 && !syncedSidecarDirs[remoteParent] {
			syncedSidecarDirs[remoteParent] = true
			dstDirRel := path.Dir(strmRel)
			dirEntries := walkRes.dirEntries[remoteParent]
			if extraVids := extraVideosByDir[remoteParent]; len(extraVids) > 0 {
				merged := make([]storage.Entry, len(dirEntries)+len(extraVids))
				copy(merged, dirEntries)
				copy(merged[len(dirEntries):], extraVids)
				dirEntries = merged
			}
			extraOK, extraFail := r.syncDirSidecarsWithConc(
				ctx, rec.ID, p.ID, p.Name,
				srcDrv, dstDrv, dirEntries, dstDirRel,
				copyExts, mediaExts, p.Strm.Structure == "flat",
				skipPlugin, p.Filter.SkipKeywords, namePlugin, isoPlugin, cleanPlugin,
				StrmNameContext{StorageName: srcSt.Name, DriverType: srcSt.DriverType}, scanRoot,
				videoOutNameByPath,
				sidecarOverwrite, delayPlugin, p.Filter.DelayMs, p.Filter.Jitter,
				p.Filter.SubConc,
			)
			stats.ExtraSynced += extraOK
			stats.ExtraFailed += extraFail
			stats.Failed += extraFail
			if extraFail > 0 {
				failedRemoteDirs[remoteParent] = true
				delete(syncedRemoteDirs, remoteParent)
				if localStrmPath != "" {
					pDir := filepath.Dir(localStrmPath)
					delete(writtenLocalDirs, pDir)
					failedLocalDirs[pDir] = true
				}
			}
			// Sync show-root metadata/artwork (tvshow.nfo, poster.*, fanart.*, season*-poster.*, etc.)
			// when videos live inside a season-like subdirectory in tree structure mode.
			if p.Strm.Structure != "flat" && isSpecialSeasonDir(path.Base(remoteParent)) {
				showParent := cleanSlashPath(path.Dir(remoteParent))
				cleanScanRoot := cleanSlashPath(scanRoot)
				cleanTargetRoot := cleanSlashPath(targetRoot)
				inScanRoot := cleanScanRoot == "/" || showParent == cleanScanRoot || strings.HasPrefix(showParent, cleanScanRoot+"/")
				if showParent != remoteParent && inScanRoot && !syncedShowRootSidecarDirs[showParent] && len(walkRes.dirEntries[showParent]) > 0 {
					syncedShowRootSidecarDirs[showParent] = true
					dstShowDirRel := path.Dir(dstDirRel)
					inTargetRoot := cleanTargetRoot == "/" || dstShowDirRel == cleanTargetRoot || strings.HasPrefix(dstShowDirRel, cleanTargetRoot+"/")
					if inTargetRoot {
						var rootSidecars []storage.Entry
						for _, se := range walkRes.dirEntries[showParent] {
							if se.IsDir {
								continue
							}
							if containsExt(mediaExts, se.Name) || !containsExt(copyExts, se.Name) {
								continue
							}
							low := strings.ToLower(se.Name)
							if low == "tvshow.nfo" ||
								strings.HasPrefix(low, "poster.") ||
								strings.HasPrefix(low, "fanart.") ||
								strings.HasPrefix(low, "banner.") ||
								strings.HasPrefix(low, "clearlogo.") ||
								strings.HasPrefix(low, "clearart.") ||
								strings.HasPrefix(low, "landscape.") ||
								strings.HasPrefix(low, "backdrop.") ||
								strings.HasPrefix(low, "folder.") ||
								strings.HasPrefix(low, "logo.") ||
								strings.HasPrefix(low, "thumb.") ||
								strings.HasPrefix(low, "season") {
								rootSidecars = append(rootSidecars, se)
							}
						}
						if len(rootSidecars) > 0 {
							rootOK, rootFail := r.syncDirSidecarsWithConc(
								ctx, rec.ID, p.ID, p.Name,
								srcDrv, dstDrv, rootSidecars, dstShowDirRel,
								copyExts, mediaExts, false,
								skipPlugin, p.Filter.SkipKeywords, namePlugin, isoPlugin, cleanPlugin,
								StrmNameContext{StorageName: srcSt.Name, DriverType: srcSt.DriverType}, scanRoot,
								nil,
								sidecarOverwrite, delayPlugin, p.Filter.DelayMs, p.Filter.Jitter,
								p.Filter.SubConc,
							)
							stats.ExtraSynced += rootOK
							stats.ExtraFailed += rootFail
							stats.Failed += rootFail
							if rootFail > 0 {
								failedRemoteDirs[remoteParent] = true
								delete(syncedRemoteDirs, remoteParent)
								if localStrmPath != "" {
									pDir := filepath.Dir(localStrmPath)
									delete(writtenLocalDirs, pDir)
									failedLocalDirs[pDir] = true
								}
							}
						}
					}
				}
			}
		}
		if thumbPlugin.Enabled && localStrmPath != "" {
			strmStem, _ := StripMediaCompoundExt(outName)
			if _, created, err := ExtractVideoCoverWithStem(ctx, srcDrv, f, filepath.Dir(localStrmPath), strmStem, thumbPlugin); err == nil && created {
				stats.CoversExtracted++
			}
		}

		var prebuiltContent string
		hasPrebuilt := false
		shouldOverwrite := forceOverwrite || p.Strm.Overwrite
		if localStrmPath != "" && !forceOverwrite && !p.Strm.Overwrite {
			if linfo, err := os.Lstat(localStrmPath); err == nil && !linfo.IsDir() && linfo.Mode()&os.ModeSymlink == 0 {
				if p.Strm.CompareContent {
					prebuiltContent = BuildStrmContentContext(
						ctx,
						p.Strm.Format, p.Strm.OverrideServer, p.Strm.CustomBase,
						srcStorageID, f, realRel, srcDrv, mw, urlEncode, rewritePlugin, isoPlugin,
					)
					hasPrebuilt = true
					if existingRaw, rerr := readLocalRegularFileLimited(localStrmPath, 64<<10); rerr == nil &&
						normalizeStrmContentForCompare(string(existingRaw), true) == normalizeStrmContentForCompare(prebuiltContent, false) {
						stats.Skipped++
						markDirSynced()
						_ = r.db.UpsertFileStateWithRemote(effectiveScopeKey, strmRel, f.FileID, f.Path, int64(len(existingRaw)), f.MtimeNs, "", "STRM_SYNCED")
						continue
					}
					shouldOverwrite = true
				} else {
					stats.Skipped++
					markDirSynced()
					if _, _, seen, serr := r.db.GetFileStateErr(effectiveScopeKey, strmRel); serr == nil && seen {
						_ = r.db.UpsertFileStateWithRemote(effectiveScopeKey, strmRel, f.FileID, f.Path, 0, f.MtimeNs, "", "STRM_SYNCED")
					}
					continue
				}
			}
		}

		content := prebuiltContent
		if !hasPrebuilt {
			content = BuildStrmContentContext(
				ctx,
				p.Strm.Format, p.Strm.OverrideServer, p.Strm.CustomBase,
				srcStorageID, f, realRel, srcDrv, mw, urlEncode, rewritePlugin, isoPlugin,
			)
		}
		_, werr := dstDrv.WriteStream(ctx, strmRel, int64(len(content)), strings.NewReader(content), shouldOverwrite)
		if !shouldOverwrite && errors.Is(werr, storage.ErrAlreadyExists) {
			stats.Skipped++
			markDirSynced()
			if _, _, seen, serr := r.db.GetFileStateErr(effectiveScopeKey, strmRel); serr == nil && seen {
				_ = r.db.UpsertFileStateWithRemote(effectiveScopeKey, strmRel, f.FileID, f.Path, int64(len(content)), f.MtimeNs, "", "STRM_SYNCED")
			}
			continue
		}
		if werr != nil {
			stats.Failed++
			failedRemoteDirs[remoteParent] = true
			delete(syncedRemoteDirs, remoteParent)
			if localStrmPath != "" {
				pDir := filepath.Dir(localStrmPath)
				delete(writtenLocalDirs, pDir)
				failedLocalDirs[pDir] = true
			}
			r.log(rec.ID, p.ID, p.Name, "err", "写入 STRM 失败："+outName+" ("+SanitizeErrForLog(werr)+")")
			continue
		}
		stats.Created++
		if localStrmPath != "" {
			if p.Strm.PreserveMtime && f.MtimeNs > 0 {
				ft := time.Unix(0, f.MtimeNs)
				_ = os.Chtimes(localStrmPath, ft, ft)
			}
			stats.GeneratedLocalPaths = append(stats.GeneratedLocalPaths, localStrmPath)
		}
		markDirSynced()
		_ = r.db.UpsertFileStateWithRemote(effectiveScopeKey, strmRel, f.FileID, f.Path, int64(len(content)), f.MtimeNs, "", "STRM_SYNCED")
	}

	// Persist remote directory mtime only when run wasn't cancelled and directory had zero failures;
	// clear failed directories so dir_time_check always retries them next run.
	if ctx.Err() == nil {
		for rDir, mtNs := range syncedRemoteDirs {
			if failedRemoteDirs[rDir] || bdmvRemoteDirs[rDir] {
				continue
			}
			_ = r.db.UpsertFileStateWithRemote(effectiveScopeKey, dirMtimeStateKey(rDir), "", rDir, 0, mtNs, "", dirMtimeStateStatus)
		}
		for rDir := range failedRemoteDirs {
			_ = r.db.DeleteFileState(effectiveScopeKey, dirMtimeStateKey(rDir))
		}
		for lDir, mtNs := range writtenLocalDirs {
			if failedLocalDirs[lDir] || bdmvLocalDirs[lDir] {
				continue
			}
			t := time.Unix(0, mtNs)
			_ = os.Chtimes(lDir, t, t)
		}
		epoch := time.Unix(0, 1)
		for lDir := range failedLocalDirs {
			_ = os.Chtimes(lDir, epoch, epoch)
		}
	}

	// Sync-mode deletion with 5-fold anti-accidental-deletion guardrails.
	// Cancelled runs MUST NEVER trigger deletion or advance grace-run counters.
	isUnderPrunedDir := func(fp string) bool {
		cleanFP := normLocalKey(fp)
		for _, pd := range walkRes.prunedLocalDirs {
			cleanPD := normLocalKey(pd)
			if cleanFP == cleanPD || strings.HasPrefix(cleanFP, cleanPD+string(filepath.Separator)) {
				return true
			}
		}
		return false
	}

	if ctx.Err() != nil {
		stats.DeletionSkipReason = "cancelled"
	} else if updateMode == "sync" && localTargetDir != "" {
		// Re-verify destination MountGuard before performing any local deletions.
		if _, perr := dstDrv.Ping(ctx); perr != nil {
			stats.DeletionSkipReason = "dst_offline"
			r.log(rec.ID, p.ID, p.Name, "warn", "五重防误删拦截删除：目标存储掉盘或不可用")
		} else if hasHist, herr := r.db.HasAnyStrmHistory(effectiveScopeKey); herr != nil {
			stats.DeletionSkipReason = "db_error"
			r.log(rec.ID, p.ID, p.Name, "warn", "五重防误删拦截删除：读取历史归属索引失败")
		} else if !hasHist {
			// Never wipe pre-existing files in a directory before this task has completed at least one sync.
			stats.DeletionSkipReason = "no_history"
		} else {
			existingStrms := collectExistingStrms(localTargetDir)
			toDelete := make([]string, 0)
			present := make([]string, 0)
			dbFailed := false
			for _, ep := range existingStrms {
				if generatedLocalSet[normLocalKey(ep)] || isUnderPrunedDir(ep) {
					present = append(present, ep)
					continue
				}
				relFromTarget, _ := filepath.Rel(localTargetDir, ep)
				stateKey := filepath.ToSlash(filepath.Join(targetRoot, filepath.ToSlash(relFromTarget)))
				// Only allow deleting files proven to be created by this task.
				_, _, seen, serr := r.db.GetFileStateErr(effectiveScopeKey, stateKey)
				if serr != nil {
					dbFailed = true
					break
				}
				if !seen {
					continue
				}
				toDelete = append(toDelete, ep)
			}
			if dbFailed {
				stats.DeletionSkipReason = "db_error"
				r.log(rec.ID, p.ID, p.Name, "warn", "五重防误删拦截删除：校验文件归属状态失败")
			} else {
				managedTotal := len(toDelete) + len(present)
				// Hard catastrophic gate only: MaxDeletePct is handled by StrmProtectionManager grace runs.
				hardOpts := p.Safety
				hardOpts.MaxDeletePct = 0
				gateOK, gateReason := CheckSafetyGate(managedTotal, len(toDelete), !walkRes.complete || stats.Failed > 0, stats.FlattenCollision, hardOpts)
				if !gateOK {
					stats.DeletionSkipReason = gateReason
					r.log(rec.ID, p.ID, p.Name, "warn", "五重防误删拦截删除："+gateReason)
				} else {
					// Anchor protection state file strictly to current node/pipeline root output directory.
					// Always run ProcessScoped even when len(toDelete)==0 so returned files reset grace counters.
					stateRootDir := localTargetDir
					if strings.TrimSpace(stateBaseDir) != "" {
						stateRootDir = stateBaseDir
					}
					mgr := NewStrmProtectionManagerForPipeline(stateRootDir, effectiveScopeKey, 10, p.Safety.GraceRuns, float64(p.Safety.MaxDeletePct)/100.0)
					mgr.SetMinFileCount(p.Safety.MinFileCount)
					approved, protCnt, retCnt := mgr.ProcessScoped(toDelete, present, managedTotal, walkRes.complete, scopePrefix)
					stats.ProtectedKept = protCnt
					stats.ProtectedReturned = retCnt
					if protCnt > 0 {
						r.log(rec.ID, p.ID, p.Name, "warn", fmt.Sprintf("防误删宽限期保护已暂缓 %d 个待删除 STRM 文件（回归恢复 %d 个）", protCnt, retCnt))
					}
					absTargetRoot := filepath.Clean(localTargetDir)
					for _, delPath := range approved {
						if ctx.Err() != nil {
							stats.DeletionSkipReason = "cancelled"
							break
						}
						if err := os.Remove(delPath); err == nil {
							stats.Deleted++
							if relDel, rerr := filepath.Rel(absTargetRoot, delPath); rerr == nil {
								stateKey := filepath.ToSlash(filepath.Join(targetRoot, filepath.ToSlash(relDel)))
								_ = r.db.DeleteFileState(effectiveScopeKey, stateKey)
							}
							// Clean orphaned sidecar files strictly matching exact stem suffixes (incl. extracted cover .jpg/.png/.webp).
							delDir := filepath.Dir(delPath)
							if !keepLocalAsset {
								delStem, _ := StripMediaCompoundExt(filepath.Base(delPath))
								if sibs, err := os.ReadDir(delDir); err == nil {
									var survivingStems []string
									for _, sib := range sibs {
										if !sib.IsDir() && strings.EqualFold(filepath.Ext(sib.Name()), ".strm") {
											st, _ := StripMediaCompoundExt(sib.Name())
											if st != "" {
												survivingStems = append(survivingStems, st)
											}
										}
									}
									for _, sib := range sibs {
										if sib.IsDir() {
											continue
										}
										sn := sib.Name()
										snExt := strings.ToLower(filepath.Ext(sn))
										isDirectCover := strings.EqualFold(strings.TrimSuffix(sn, snExt), delStem) && (snExt == ".jpg" || snExt == ".jpeg" || snExt == ".png" || snExt == ".webp")
										if !isExactSidecarOfStem(sn, delStem) || (!IsLocalScrapedAsset(sn) && !isDirectCover) {
											continue
										}
										ownedBySurvivor := false
										for _, sStem := range survivingStems {
											if isExactSidecarOfStem(sn, sStem) {
												ownedBySurvivor = true
												break
											}
										}
										if !ownedBySurvivor {
											_ = os.Remove(filepath.Join(delDir, sn))
										}
									}
								}
							}
							// Safely prune now-empty subdirectories strictly inside absTargetRoot.
							curDir := filepath.Clean(delDir)
							for {
								relDir, rerr := filepath.Rel(absTargetRoot, curDir)
								if rerr != nil || relDir == "." || relDir == ".." || strings.HasPrefix(relDir, ".."+string(filepath.Separator)) {
									break
								}
								entries, rerr := os.ReadDir(curDir)
								if rerr != nil || len(entries) > 0 {
									break
								}
								if err := os.Remove(curDir); err != nil {
									break
								}
								curDir = filepath.Dir(curDir)
							}
						}
					}
				}
			}
		}
	}

	return stats
}

func (r *Runner) syncDirSidecarsWithConc(
	ctx context.Context,
	runID, taskID, taskName string,
	srcDrv, dstDrv storage.Driver,
	entries []storage.Entry,
	dstDirRel string,
	copyExts, mediaExts []string,
	flatMode bool,
	skipPlugin ResolvedPlugin,
	taskKeywords []string,
	namePlugin ResolvedPlugin,
	isoPlugin ResolvedPlugin,
	cleanPlugin ResolvedPlugin,
	srcCtxBase StrmNameContext,
	scanRoot string,
	videoOutNameByPath map[string]string,
	overwrite bool,
	delayPlugin ResolvedPlugin,
	fallbackDelayMs int,
	jitter bool,
	subConc int,
) (okCount, failCount int) {
	if len(entries) == 0 {
		return 0, 0
	}
	// Map lowercase stem -> list of media files in this folder, and keep videos sorted
	// by stem length descending so longest prefix wins for language/type sidecars.
	mediaByStem := make(map[string][]storage.Entry)
	type dirVideoRef struct {
		entry storage.Entry
		stem  string
	}
	dirVideos := make([]dirVideoRef, 0)
	for _, it := range entries {
		if !it.IsDir && containsExt(mediaExts, it.Name) {
			vStem := strings.TrimSuffix(it.Name, filepath.Ext(it.Name))
			mediaByStem[strings.ToLower(vStem)] = append(mediaByStem[strings.ToLower(vStem)], it)
			dirVideos = append(dirVideos, dirVideoRef{entry: it, stem: vStem})
		}
	}
	sort.Slice(dirVideos, func(i, j int) bool {
		if len(dirVideos[i].stem) != len(dirVideos[j].stem) {
			return len(dirVideos[i].stem) > len(dirVideos[j].stem)
		}
		return dirVideos[i].entry.Path < dirVideos[j].entry.Path
	})
	dirMetaNames := map[string]bool{
		"tvshow.nfo": true, "season.nfo": true, "movie.nfo": true,
		"poster.jpg": true, "poster.png": true, "fanart.jpg": true, "fanart.png": true,
		"banner.jpg": true, "clearlogo.png": true, "folder.jpg": true, "landscape.jpg": true,
	}
	if subConc < 1 {
		subConc = 1
	}
	if subConc > 8 {
		subConc = 8
	}
	backoffs := []time.Duration{300 * time.Millisecond, 900 * time.Millisecond}
	const maxLoggedFailures = 10
	var statMu sync.Mutex
	loggedFailures := 0
	suppressedFailures := 0
	type sidecarJob struct {
		it     storage.Entry
		dstRel string
	}
	var jobs []sidecarJob
	for _, it := range entries {
		if ctx.Err() != nil {
			break
		}
		if it.IsDir || !containsExt(copyExts, it.Name) {
			continue
		}
		skipMode := strings.ToLower(strings.TrimSpace(cfgStr(skipPlugin.Config, "mode", "exclude")))
		lowName := strings.ToLower(it.Name)
		if dirMetaNames[lowName] && skipMode == "include" {
			// In include mode, keep standard folder-level metadata (poster.jpg/tvshow.nfo/etc.).
		} else if !ShouldKeepByKeywordFilter(it.Name, skipPlugin, taskKeywords) {
			continue
		}
		if flatMode && dirMetaNames[lowName] {
			continue
		}
		targetName := it.Name
		origExt := filepath.Ext(it.Name)
		extNoDot := strings.TrimPrefix(strings.ToLower(origExt), ".")
		stem := strings.TrimSuffix(it.Name, origExt)
		if !dirMetaNames[lowName] {
			var matchedVids []storage.Entry
			matchedVidStem := ""
			if vids, hasSame := mediaByStem[strings.ToLower(stem)]; hasSame && len(vids) > 0 {
				matchedVids = vids
				matchedVidStem = stem
			} else {
				bestLen := 0
				for _, dv := range dirVideos {
					if bestLen > 0 && len(dv.stem) < bestLen {
						break
					}
					if isExactSidecarOfStem(it.Name, dv.stem) {
						bestLen = len(dv.stem)
						matchedVids = append(matchedVids, dv.entry)
						matchedVidStem = dv.stem
					}
				}
			}
			if len(matchedVids) > 1 && extNoDot == "nfo" && strings.EqualFold(stem, matchedVidStem) {
				// Multi-version conflict sharing identical stem: disambiguate by media ext
				mExt := strings.TrimPrefix(strings.ToLower(filepath.Ext(matchedVids[0].Name)), ".")
				targetName = fmt.Sprintf("%s.(%s).%s", stem, mExt, extNoDot)
			} else if len(matchedVids) == 1 && matchedVidStem != "" {
				v := matchedVids[0]
				strmName := videoOutNameByPath[v.Path]
				if strmName == "" {
					vidCtx := srcCtxBase
					vidCtx.RelPath = relUnderRoot(v.Path, scanRoot, v.Name)
					strmName = BuildStrmFilenameWithContext(v.Name, vidCtx, namePlugin, isoPlugin)
				}
				strmStem, _ := StripMediaCompoundExt(strmName)
				suffix := it.Name[len(matchedVidStem):]
				if strmStem != "" && suffix != "" {
					targetName = strmStem + suffix
				}
			}
		}
		if cleanPlugin.Enabled {
			targetName = SanitizeFilenameText(
				targetName,
				cfgStr(cleanPlugin.Config, "replace", "_"),
				cfgBool(cleanPlugin.Config, "trim", true),
				cfgBool(cleanPlugin.Config, "compatTruncate", true),
			)
		}
		dstRel := filepath.ToSlash(filepath.Join(dstDirRel, targetName))
		jobs = append(jobs, sidecarJob{it: it, dstRel: dstRel})
	}
	runJob := func(jb sidecarJob) {
		it, dstRel := jb.it, jb.dstRel
		if ctx.Err() != nil {
			return
		}
		if !overwrite {
			if _, err := dstDrv.Stat(ctx, dstRel); err == nil {
				return
			}
		}
		var lastErr error
		succeeded := false
		for attempt := 0; attempt < 3; attempt++ {
			if attempt > 0 {
				if ctx.Err() != nil {
					lastErr = ctx.Err()
					break
				}
				wait := backoffs[attempt-1]
				t := time.NewTimer(wait)
				select {
				case <-ctx.Done():
					t.Stop()
					lastErr = ctx.Err()
				case <-t.C:
				}
				if lastErr != nil && ctx.Err() != nil {
					break
				}
			}
			rc, sz, err := srcDrv.OpenRead(ctx, it.Path)
			if err != nil {
				lastErr = err
				continue
			}
			if sz < 0 && it.SizeByte > 0 {
				sz = it.SizeByte
			}
			_, werr := dstDrv.WriteStream(ctx, dstRel, sz, rc, overwrite)
			_ = rc.Close()
			if !overwrite && errors.Is(werr, storage.ErrAlreadyExists) {
				succeeded = true
				lastErr = nil
				break
			}
			if werr != nil {
				lastErr = werr
				continue
			}
			succeeded = true
			lastErr = nil
			break
		}
		ApplyDelay(ctx, delayPlugin, fallbackDelayMs, jitter)
		statMu.Lock()
		if !succeeded {
			failCount++
			if loggedFailures < maxLoggedFailures {
				loggedFailures++
				statMu.Unlock()
				r.log(runID, taskID, taskName, "warn", fmt.Sprintf("附属文件下载失败：%s (%s)", it.Name, SanitizeErrForLog(lastErr)))
				return
			}
			suppressedFailures++
			statMu.Unlock()
			return
		}
		okCount++
		statMu.Unlock()
	}
	if subConc <= 1 || len(jobs) <= 1 {
		for _, jb := range jobs {
			if ctx.Err() != nil {
				break
			}
			runJob(jb)
		}
	} else {
		ch := make(chan sidecarJob, len(jobs))
		for _, jb := range jobs {
			ch <- jb
		}
		close(ch)
		workers := subConc
		if len(jobs) < workers {
			workers = len(jobs)
		}
		var wg sync.WaitGroup
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for jb := range ch {
					if ctx.Err() != nil {
						return
					}
					runJob(jb)
				}
			}()
		}
		wg.Wait()
	}
	if suppressedFailures > 0 {
		r.log(runID, taskID, taskName, "warn", fmt.Sprintf("其余 %d 个附属文件下载失败", suppressedFailures))
	}
	return okCount, failCount
}

var (
	logURLQueryRe = regexp.MustCompile(`(?:https?|socks5h?|ftp)://[^\s"'<>()（）,，;；]+`)
	logUserInfoRe = regexp.MustCompile(`://[^/@\s]+@`)
	logPlaySignRe = regexp.MustCompile(`/play/s/(\d+)/[^/\s"']+`)
)

// SanitizeErrForLog strips Basic Auth credentials, signed query parameters,
// and /play/s/<exp>/<sig>/ path signatures from HTTP/SOCKS/FTP error URLs before logging or returning to clients.
func SanitizeErrForLog(err error) string {
	if err == nil {
		return ""
	}
	var msg string
	var ue *url.Error
	if errors.As(err, &ue) {
		cleanURL := ue.URL
		if parsed, perr := url.Parse(ue.URL); perr == nil {
			if parsed.User != nil {
				parsed.User = url.User("<redacted>")
			}
			hadQuery := parsed.RawQuery != ""
			parsed.RawQuery = ""
			cleanURL = parsed.String()
			if hadQuery {
				cleanURL += "?<redacted>"
			}
		} else {
			cleanURL = logUserInfoRe.ReplaceAllString(cleanURL, "://<redacted>@")
			if idx := strings.IndexByte(cleanURL, '?'); idx >= 0 {
				cleanURL = cleanURL[:idx] + "?<redacted>"
			}
		}
		msg = fmt.Sprintf("%s %q: %v", ue.Op, cleanURL, ue.Err)
	} else {
		msg = err.Error()
	}
	msg = logURLQueryRe.ReplaceAllStringFunc(msg, func(raw string) string {
		trimmed := strings.TrimRight(raw, ":.,;")
		tail := raw[len(trimmed):]
		if parsed, perr := url.Parse(trimmed); perr == nil {
			changed := false
			if parsed.User != nil {
				parsed.User = url.User("<redacted>")
				changed = true
			}
			hadQuery := parsed.RawQuery != ""
			if hadQuery {
				parsed.RawQuery = ""
				changed = true
			}
			if changed {
				out := parsed.String()
				if hadQuery {
					out += "?<redacted>"
				}
				return out + tail
			}
			return raw
		}
		out := logUserInfoRe.ReplaceAllString(trimmed, "://<redacted>@")
		if idx := strings.IndexByte(out, '?'); idx >= 0 {
			out = out[:idx] + "?<redacted>"
		}
		return out + tail
	})
	msg = logUserInfoRe.ReplaceAllString(msg, "://<redacted>@")
	return logPlaySignRe.ReplaceAllString(msg, "/play/s/$1/<redacted>")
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
	cleanFull := cleanSlashPath(fullPath)
	cleanRoot := strings.TrimSuffix(cleanSlashPath(scanRoot), "/")
	var res string
	if cleanRoot != "" && cleanRoot != "/" && strings.HasPrefix(cleanFull, cleanRoot+"/") {
		res = strings.TrimPrefix(cleanFull, cleanRoot+"/")
	} else if cleanRoot == "" || cleanRoot == "/" {
		res = strings.TrimPrefix(cleanFull, "/")
	} else {
		base := path.Base(strings.ReplaceAll(strings.TrimSpace(fallbackName), "\\", "/"))
		if base == "" || base == "." || base == ".." || base == "/" {
			return ""
		}
		res = base
	}
	res = strings.TrimPrefix(cleanSlashPath(res), "/")
	if res == "" || res == "." || res == ".." || strings.HasPrefix(res, "../") || strings.Contains(res, "/../") {
		return ""
	}
	return res
}

// ReconstructStrmCache scans all existing local STRM output directories (adapting multiple Workflow v2 strm_gen nodes)
// and registers all .strm files in file_states so sync-mode deletion knows task ownership (V1 port).
func ReconstructStrmCache(db *store.DB, p store.Pipeline) (int, error) {
	enabledStrmNodes := 0
	if p.Workflow != nil {
		for _, n := range p.Workflow.Nodes {
			if n.Enabled && n.Type == "strm_gen" {
				enabledStrmNodes++
			}
		}
	}
	targets := CollectPipelineStrmOutputs(p)
	localTargets := 0
	totalCount := 0
	var lastErr error
	for _, tgt := range targets {
		dstSt, err := db.GetStorage(tgt.StorageID, true)
		if err != nil {
			lastErr = err
			continue
		}
		if dstSt.DriverType != "local" {
			continue
		}
		localTargets++
		targetScopeKey := p.ID
		if enabledStrmNodes > 1 && strings.TrimSpace(tgt.NodeID) != "" {
			targetScopeKey = p.ID + "::" + strings.TrimSpace(tgt.NodeID)
		}
		localDir, err := storage.SafeJoin(dstSt.Config.RootPath, tgt.Path)
		if err != nil {
			lastErr = err
			continue
		}
		strms := collectExistingStrms(localDir)
		for _, sp := range strms {
			relFromTarget, err := filepath.Rel(localDir, sp)
			if err != nil {
				continue
			}
			info, err := os.Stat(sp)
			if err != nil {
				continue
			}
			stateKey := filepath.ToSlash(filepath.Join(tgt.Path, filepath.ToSlash(relFromTarget)))
			if err := db.UpsertFileState(targetScopeKey, stateKey, "", info.Size(), info.ModTime().UnixNano(), "", "STRM_SYNCED"); err == nil {
				totalCount++
			}
		}
	}
	if localTargets == 0 {
		if lastErr != nil {
			return 0, lastErr
		}
		return 0, fmt.Errorf("缓存重构仅支持本地 STRM 输出目录")
	}
	return totalCount, nil
}

// ---------------- Real TMDB & Bangumi Metadata Client ----------------

// MediaIdentifyResult holds rich TMDB/Bangumi recognition output.
type MediaIdentifyResult struct {
	Provider      string   `json:"provider"`
	TMDBID        int      `json:"tmdbId,omitempty"`
	BangumiID     int      `json:"bangumiId,omitempty"`
	DoubanID      string   `json:"doubanId,omitempty"`
	MediaType     string   `json:"mediaType"` // movie | tv
	SubType       string   `json:"subType,omitempty"`
	Title         string   `json:"title"`
	OriginalTitle string   `json:"originalTitle"`
	Subtitle      string   `json:"subtitle,omitempty"`
	Aliases       []string `json:"aliases,omitempty"`
	Year          string   `json:"year"`
	Rating        string   `json:"rating"`
	EpisodesCount int      `json:"episodesCount,omitempty"`
	SeasonNum     int      `json:"seasonNum,omitempty"`
	Overview      string   `json:"overview"`
	PosterURL     string   `json:"posterUrl"`
	BackdropURL   string   `json:"backdropUrl,omitempty"`
}

const maxMetaClients = 4

var (
	metaClientMu        sync.Mutex
	metaClientCache     = make(map[string]*http.Client)
	metaClientOrder     []string
	metaLongClientCache = make(map[string]*http.Client)
	metaLongClientOrder []string
)

func metadataHTTPClientWithTimeout(proxyURL string, timeout time.Duration, cache map[string]*http.Client, order *[]string) *http.Client {
	key := strings.TrimSpace(proxyURL)
	metaClientMu.Lock()
	defer metaClientMu.Unlock()
	if c, ok := cache[key]; ok {
		return c
	}
	if len(cache) >= maxMetaClients && len(*order) > 0 {
		oldest := (*order)[0]
		*order = (*order)[1:]
		if oldClient, ok := cache[oldest]; ok {
			if oldTr, ok := oldClient.Transport.(*http.Transport); ok {
				oldTr.CloseIdleConnections()
			}
			delete(cache, oldest)
		}
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.MaxIdleConns = 64
	tr.MaxIdleConnsPerHost = 16
	tr.IdleConnTimeout = 60 * time.Second
	if key != "" {
		if perr := store.ApplyProxyToTransport(tr, key); perr != nil {
			// Fail closed instead of silently caching a direct client for an invalid proxy URL.
			return &http.Client{
				Transport: errRoundTripper{err: fmt.Errorf("元数据代理配置无效：%w", perr)},
				Timeout:   timeout,
			}
		}
	} else {
		// Pin validated resolved IPs in direct mode to prevent metadata SSRF and DNS rebinding.
		dialer := &net.Dialer{Timeout: 8 * time.Second, KeepAlive: 30 * time.Second}
		tr.DialContext = func(dctx context.Context, network, addr string) (net.Conn, error) {
			host, port, serr := net.SplitHostPort(addr)
			if serr != nil {
				return nil, serr
			}
			if store.IsBlockedProxyHost(host) {
				return nil, fmt.Errorf("禁止连接云元数据或保留地址：%s", host)
			}
			ips, lerr := net.DefaultResolver.LookupIPAddr(dctx, host)
			if lerr != nil || len(ips) == 0 {
				return nil, fmt.Errorf("无法解析目标地址：%s", host)
			}
			for _, ip := range ips {
				if a, ok := netip.AddrFromSlice(ip.IP); ok {
					if store.IsBlockedProxyHost(a.Unmap().String()) {
						return nil, fmt.Errorf("禁止连接云元数据或保留地址：%s", ip.IP.String())
					}
				}
			}
			var lastErr error
			for _, ip := range ips {
				hostIP := ip.IP.String()
				if ip.Zone != "" {
					hostIP += "%" + ip.Zone
				}
				conn, derr := dialer.DialContext(dctx, network, net.JoinHostPort(hostIP, port))
				if derr == nil {
					return conn, nil
				}
				lastErr = derr
			}
			return nil, lastErr
		}
	}
	c := &http.Client{
		Transport: tr,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 6 {
				return fmt.Errorf("重定向次数过多")
			}
			if !strings.EqualFold(req.URL.Scheme, "http") && !strings.EqualFold(req.URL.Scheme, "https") {
				return fmt.Errorf("禁止重定向至非 HTTP(S) 协议")
			}
			if len(via) > 0 && strings.EqualFold(via[len(via)-1].URL.Scheme, "https") && strings.EqualFold(req.URL.Scheme, "http") {
				return fmt.Errorf("禁止从 HTTPS 降级重定向至 HTTP")
			}
			if len(via) > 0 && !strings.EqualFold(via[len(via)-1].URL.Host, req.URL.Host) {
				req.Header.Del("Authorization")
				req.Header.Del("Cookie")
			}
			dstHost := strings.ToLower(strings.Trim(strings.TrimSpace(strings.TrimSuffix(req.URL.Hostname(), ".")), "[]"))
			if store.IsBlockedProxyHost(dstHost) {
				return fmt.Errorf("禁止重定向至云元数据或保留地址")
			}
			origLocal := false
			if len(via) > 0 {
				origHost := strings.TrimSuffix(via[0].URL.Hostname(), ".")
				origIP := net.ParseIP(origHost)
				origLocal = strings.EqualFold(origHost, "localhost") || (origIP != nil && (origIP.IsLoopback() || origIP.IsPrivate()))
			}
			if dstIP := net.ParseIP(dstHost); dstIP != nil {
				if len(via) > 0 && !origLocal && (dstIP.IsLoopback() || dstIP.IsPrivate()) {
					return fmt.Errorf("禁止从公网重定向至内网或回环地址")
				}
				return nil
			}
			if len(via) > 0 && !origLocal {
				if dstHost == "localhost" || strings.HasSuffix(dstHost, ".localhost") {
					return fmt.Errorf("禁止从公网重定向至回环地址")
				}
				// Skip local DNS lookup when using an explicit proxy (Fake-IP / split DNS).
				if key != "" {
					return nil
				}
				ips, err := net.DefaultResolver.LookupIPAddr(req.Context(), dstHost)
				if err != nil || len(ips) == 0 {
					return fmt.Errorf("无法解析重定向目标地址：%s", dstHost)
				}
				for _, ip := range ips {
					if a, ok := netip.AddrFromSlice(ip.IP); ok {
						ua := a.Unmap()
						if store.IsBlockedProxyHost(ua.String()) || ua.IsLoopback() || ua.IsPrivate() {
							return fmt.Errorf("禁止从公网重定向至内网或保留地址")
						}
					}
				}
			}
			return nil
		},
	}
	cache[key] = c
	*order = append(*order, key)
	return c
}

func metadataHTTPClient(proxyURL string) *http.Client {
	return metadataHTTPClientWithTimeout(proxyURL, 15*time.Second, metaClientCache, &metaClientOrder)
}

func metadataLongHTTPClient(proxyURL string) *http.Client {
	return metadataHTTPClientWithTimeout(proxyURL, 60*time.Second, metaLongClientCache, &metaLongClientOrder)
}

// DownloadPosterImage downloads a poster or fanart image safely via the shared proxy HTTP client.
func DownloadPosterImage(ctx context.Context, imageURL, proxyURL string) ([]byte, error) {
	if !strings.HasPrefix(imageURL, "http://") && !strings.HasPrefix(imageURL, "https://") {
		return nil, fmt.Errorf("不支持的图片地址协议")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, imageURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := doMetadataHTTPWithRetry(ctx, metadataHTTPClient(proxyURL), req)
	if err != nil {
		return nil, fmt.Errorf("%s", SanitizeErrForLog(err))
	}
	defer drainAndClose(resp.Body)
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("下载海报失败 HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 8<<20))
}

// IdentifyTMDB queries the real TMDB API and surfaces missing key cleanly.
func IdentifyTMDB(ctx context.Context, apiKey, lang, proxyURL, mediaType, query, year string) ([]MediaIdentifyResult, error) {
	if strings.TrimSpace(apiKey) == "" {
		return nil, fmt.Errorf("missing_tmdb_key: 请先在「插件 → 媒体刮削」中填写 TMDB API 密钥")
	}
	if strings.TrimSpace(lang) == "" {
		lang = "zh-CN"
	}
	endpointType := "multi"
	if mediaType == "movie" || mediaType == "tv" {
		endpointType = mediaType
	}
	u := fmt.Sprintf("%s/3/search/%s?api_key=%s&language=%s&query=%s",
		effectiveTMDBAPIBase(ctx), endpointType, url.QueryEscape(apiKey), url.QueryEscape(lang), url.QueryEscape(query))
	if year != "" {
		if endpointType == "tv" {
			u += "&first_air_date_year=" + url.QueryEscape(year)
		} else if endpointType == "movie" {
			u += "&year=" + url.QueryEscape(year)
		}
	}
	if err := tmdbLimiter.wait(ctx); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := doMetadataHTTPWithRetry(ctx, metadataHTTPClient(proxyURL), req)
	if err != nil {
		return nil, fmt.Errorf("%s", SanitizeErrForLog(err))
	}
	defer drainAndClose(resp.Body)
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
		imgRoot := effectiveTMDBImgBase(ctx)
		poster := ""
		if it.PosterPath != "" {
			poster = imgRoot + "/w500" + it.PosterPath
		}
		backdrop := ""
		if it.BackdropPath != "" {
			backdrop = imgRoot + "/w1280" + it.BackdropPath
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

// IdentifyBangumi queries Bangumi v0 search API first and falls back to legacy search.
// Bangumi Subject ID is stored strictly in BangumiID (never polluting TMDBID).
func IdentifyBangumi(ctx context.Context, token, proxyURL, query string) ([]MediaIdentifyResult, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, nil
	}
	base := strings.TrimRight(bgmAPIBase, "/")

	// 1. Prefer Bangumi v0 POST /v0/search/subjects
	body, _ := json.Marshal(map[string]any{
		"keyword": q,
		"filter":  map[string]any{"type": []int{2}},
	})
	if resp, err := bgmRequest(ctx, http.MethodPost, base+"/v0/search/subjects?limit=10", token, proxyURL, bytes.NewReader(body)); err == nil {
		var v0 struct {
			Data []struct {
				ID       int    `json:"id"`
				Name     string `json:"name"`
				NameCN   string `json:"name_cn"`
				Date     string `json:"date"`
				Platform string `json:"platform"`
				Summary  string `json:"summary"`
				Rating   struct {
					Score float64 `json:"score"`
				} `json:"rating"`
				Images struct {
					Common string `json:"common"`
					Large  string `json:"large"`
				} `json:"images"`
			} `json:"data"`
		}
		derr := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&v0)
		sc := resp.StatusCode
		drainAndClose(resp.Body)
		if sc == http.StatusUnauthorized || sc == http.StatusTooManyRequests || sc >= 500 {
			return nil, fmt.Errorf("Bangumi v0 请求失败 HTTP %d", sc)
		}
		if sc < 400 && derr == nil {
			if len(v0.Data) == 0 {
				return nil, nil
			}
			out := make([]MediaIdentifyResult, 0, len(v0.Data))
			for _, it := range v0.Data {
				origName := html.UnescapeString(strings.TrimSpace(it.Name))
				title := html.UnescapeString(strings.TrimSpace(it.NameCN))
				if title == "" {
					title = origName
				}
				yr := ""
				if len(it.Date) >= 4 {
					yr = it.Date[:4]
				}
				mt := "tv"
				if strings.Contains(it.Platform, "剧场版") {
					mt = "movie"
				}
				out = append(out, MediaIdentifyResult{
					Provider:      "bangumi",
					BangumiID:     it.ID,
					MediaType:     mt,
					Title:         title,
					OriginalTitle: origName,
					Year:          yr,
					Rating:        fmt.Sprintf("%.1f", it.Rating.Score),
					Overview:      it.Summary,
					PosterURL:     cleanBangumiImageURL(it.Images.Large),
					BackdropURL:   cleanBangumiImageURL(it.Images.Large),
				})
			}
			return out, nil
		}
	}

	// 2. Legacy GET search fallback (clean punctuation that breaks Bangumi legacy search).
	cleanQ := strings.NewReplacer("-", " ", "!", " ", "@", " ").Replace(q)
	u := fmt.Sprintf("%s/search/subject/%s?type=2&responseGroup=medium&max_results=8", base, url.PathEscape(cleanQ))
	resp, err := bgmRequest(ctx, http.MethodGet, u, token, proxyURL, nil)
	if err != nil {
		return nil, fmt.Errorf("%s", SanitizeErrForLog(err))
	}
	defer drainAndClose(resp.Body)
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("Bangumi 请求失败 HTTP %d", resp.StatusCode)
	}
	var payload struct {
		Code  int    `json:"code"`
		Error string `json:"error"`
		List  []struct {
			ID      int    `json:"id"`
			Name    string `json:"name"`
			NameCN  string `json:"name_cn"`
			AirDate string `json:"air_date"`
			Summary string `json:"summary"`
			Rating  struct {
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
	if payload.Code != 0 && payload.Code != 404 {
		msg := strings.TrimSpace(payload.Error)
		if msg == "" {
			msg = fmt.Sprintf("code %d", payload.Code)
		}
		return nil, fmt.Errorf("Bangumi legacy 错误：%s", msg)
	}
	out := make([]MediaIdentifyResult, 0, len(payload.List))
	for _, it := range payload.List {
		origName := html.UnescapeString(strings.TrimSpace(it.Name))
		title := html.UnescapeString(strings.TrimSpace(it.NameCN))
		if title == "" {
			title = origName
		}
		yr := ""
		if len(it.AirDate) >= 4 {
			yr = it.AirDate[:4]
		}
		poster := cleanBangumiImageURL(it.Images.Large)
		if poster == "" {
			poster = cleanBangumiImageURL(it.Images.Common)
		}
		out = append(out, MediaIdentifyResult{
			Provider:      "bangumi",
			BangumiID:     it.ID,
			MediaType:     "tv",
			Title:         title,
			OriginalTitle: origName,
			Year:          yr,
			Rating:        fmt.Sprintf("%.1f", it.Rating.Score),
			Overview:      it.Summary,
			PosterURL:     poster,
			BackdropURL:   cleanBangumiImageURL(it.Images.Large),
		})
	}
	return out, nil
}

// SearchBangumiMultiStep tries deduplicated [chsTitle, engTitle, rawTitle] queries against Bangumi
// and selects the best candidate using tiered matching.
func SearchBangumiMultiStep(ctx context.Context, token, proxyURL, chsTitle, engTitle, rawTitle, year string) (MediaIdentifyResult, bool) {
	best, ok, _ := SearchBangumiMultiStepErr(ctx, token, proxyURL, chsTitle, engTitle, rawTitle, year)
	return best, ok
}

// SearchBangumiMultiStepErr distinguishes genuine empty misses from provider/network errors
// so callers never poison negative caches during transient outages.
func SearchBangumiMultiStepErr(ctx context.Context, token, proxyURL, chsTitle, engTitle, rawTitle, year string) (MediaIdentifyResult, bool, error) {
	seen := make(map[string]bool)
	var queries []string
	add := func(q string) {
		t := strings.TrimSpace(q)
		if t == "" {
			return
		}
		key := strings.ToLower(t)
		if seen[key] {
			return
		}
		seen[key] = true
		queries = append(queries, t)
	}
	add(chsTitle)
	add(engTitle)
	add(rawTitle)

	var lastErr error
	for _, q := range queries {
		if ctx.Err() != nil {
			return MediaIdentifyResult{}, false, ctx.Err()
		}
		res, err := IdentifyBangumi(ctx, token, proxyURL, q)
		if err != nil {
			lastErr = err
			continue
		}
		if len(res) == 0 {
			continue
		}
		if best, ok := SelectBestCandidate(res, chsTitle, engTitle, year); ok {
			return best, true, nil
		}
	}
	if lastErr != nil {
		return MediaIdentifyResult{}, false, lastErr
	}
	return MediaIdentifyResult{}, false, nil
}

// IdentifyBangumiSmart queries Bangumi with raw query first, then splits mixed Chinese/English
// queries via SplitChsEngTitles when the raw query returns empty results without error.
func IdentifyBangumiSmart(ctx context.Context, token, proxyURL, query string) ([]MediaIdentifyResult, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, nil
	}
	res, err := IdentifyBangumi(ctx, token, proxyURL, q)
	if err != nil || len(res) > 0 {
		return res, err
	}
	chs, eng := SplitChsEngTitles(q)
	seen := map[string]bool{strings.ToLower(q): true}
	for _, cand := range []string{chs, eng} {
		t := strings.TrimSpace(cand)
		if t == "" || seen[strings.ToLower(t)] {
			continue
		}
		seen[strings.ToLower(t)] = true
		subRes, serr := IdentifyBangumi(ctx, token, proxyURL, t)
		if serr == nil && len(subRes) > 0 {
			return subRes, nil
		}
	}
	return res, nil
}

// FormatStandardNFO produces Emby/Jellyfin/Kodi/Infuse-compatible XML metadata without CDATA.
// Fixes legacy bug where Bangumi IDs were mislabeled as TMDB IDs.
func FormatStandardNFO(meta MediaIdentifyResult, season, episode int) string {
	bgmID := meta.BangumiID
	tmdbID := meta.TMDBID
	if meta.Provider == "bangumi" && bgmID == 0 && tmdbID > 0 {
		bgmID = tmdbID
		tmdbID = 0
	}
	if meta.MediaType == "tv" && episode > 0 {
		ep := RichEpisodeMeta{
			EpisodeTMDBID: 0,
			BangumiEpID:   0,
			Season:        season,
			Episode:       episode,
			Title:         meta.Title,
			OriginalTitle: meta.OriginalTitle,
			ShowTitle:     meta.Title,
			Plot:          meta.Overview,
			Year:          meta.Year,
			Rating:        meta.Rating,
		}
		if raw, err := MarshalEpisodeNFO(ep); err == nil {
			return string(raw)
		}
	}
	mm := RichMediaMeta{
		Provider:      meta.Provider,
		MediaType:     meta.MediaType,
		TMDBID:        tmdbID,
		BangumiID:     bgmID,
		Title:         meta.Title,
		OriginalTitle: meta.OriginalTitle,
		Year:          meta.Year,
		Rating:        meta.Rating,
		Plot:          meta.Overview,
		PosterURL:     meta.PosterURL,
		FanartURL:     meta.BackdropURL,
	}
	if raw, err := MarshalMovieNFO(mm); err == nil {
		return string(raw)
	}
	return ""
}

func readLocalRegularFileLimited(p string, maxBytes int64) ([]byte, error) {
	info, err := os.Lstat(p)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxBytes {
		return nil, fmt.Errorf("file is not regular or exceeds limit")
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, maxBytes))
}

// GenerateStrmOneShot generates .strm files directly from a cloud source path to a target path
// without creating or persisting any pipeline record in SQLite.
func (r *Runner) GenerateStrmOneShot(
	ctx context.Context,
	srcSt store.Storage, srcDrv storage.Driver, scanRoot string,
	dstSt store.Storage, dstDrv storage.Driver, targetRoot string,
	format string, forceOverwrite bool,
) StrmRunStats {
	sys, _ := r.db.GetSystemSettings()
	mw, _ := r.db.GetMediaWarpSettings()
	globalPlugins, _ := r.db.ListPlugins()
	effPlugins := EffectivePlugins(globalPlugins, nil)

	strmFormat := strings.ToLower(strings.TrimSpace(format))
	if strmFormat == "" {
		if strings.ToLower(strings.TrimSpace(mw.LinkMode)) == "path" {
			strmFormat = "path"
		} else {
			strmFormat = "fileid"
		}
	}
	p := store.Pipeline{
		ID:         "oneshot_strm",
		Name:       "单次 STRM 生成",
		Enabled:    true,
		SrcStorage: srcSt.ID,
		SrcPath:    cleanSlashPath(scanRoot),
		DstStorage: dstSt.ID,
		DstPath:    cleanSlashPath(targetRoot),
		Strm: store.StrmOptions{
			Format:     strmFormat,
			Structure:  "tree",
			UpdateMode: "incremental",
			URLEncode:  sys.URLEncode,
			Overwrite:  forceOverwrite,
		},
	}
	rec := store.RunRecord{
		ID:            "os_" + fmt.Sprintf("%d", time.Now().UnixNano()),
		TaskID:        p.ID,
		TaskName:      p.Name,
		TriggerSource: "oneshot",
		Status:        "running",
		Start:         time.Now().Format(time.RFC3339),
	}
	return r.ExecuteStrmModuleWithScope(
		ctx, p, &rec, srcSt.ID, srcDrv, dstSt, dstDrv,
		cleanSlashPath(scanRoot), cleanSlashPath(targetRoot), effPlugins,
		false, nil, false, nil,
		forceOverwrite, p.ID, "", cleanSlashPath(targetRoot),
	)
}
