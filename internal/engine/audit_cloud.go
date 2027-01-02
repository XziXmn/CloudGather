package engine

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

var (
	reAuditVarietySeq = regexp.MustCompile(`^0*(\d{1,3})\s*-\s*第\s*\d+\s*期[上下]?`)
	reAuditBareEp     = regexp.MustCompile(`(?i)^0*(\d{1,4})(?:$|\s+(?:4k|2160p|1080[pi]|720p|hdr|sdr|dv|hevc|h\.?26[45]|web|mp4|mkv)|\s*-\s*)`)
	reAuditExplicitE0 = regexp.MustCompile(`(?i)(?:S(\d{1,4})E0+(?:$|[^0-9]))`)
	reDupDirSuffix    = regexp.MustCompile(`\(\d{1,2}\)$`)
)

type auditEpGroup struct {
	title   string
	year    int
	season  int
	tmdbID  int
	dir     string
	eps     []int
	seenEps map[int]bool
}

type auditDirEntry struct {
	parentCat string
	dirName   string
	fullPath  string
	tmdbID    int
	normTitle string
	year      int
}

func parseAuditFallbackEp(fileName string) (ep int, ok bool) {
	stem, _ := StripMediaCompoundExt(fileName)
	stem = strings.TrimSpace(stem)
	if m := reAuditVarietySeq.FindStringSubmatch(stem); len(m) == 2 {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 && n <= 2000 {
			return n, true
		}
	}
	if m := reAuditBareEp.FindStringSubmatch(stem); len(m) == 2 {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 && n <= 2000 && !isYearOrResolutionNum(n) {
			return n, true
		}
	}
	return 0, false
}

func parseAuditExplicitE0(fileName string) (season int, isE0 bool) {
	if m := reAuditExplicitE0.FindStringSubmatch(fileName); len(m) == 2 {
		if s, err := strconv.Atoi(m[1]); err == nil && s >= 0 {
			return s, true
		}
	}
	return 0, false
}

func normalizeAuditDirTitle(dirName string) (normTitle string, year int, tmdbID int) {
	ids := ExtractExplicitIDs(dirName)
	clean := reExplicitTMDB.ReplaceAllString(dirName, "")
	clean = reExplicitIMDB.ReplaceAllString(clean, "")
	clean = reExplicitTVDB.ReplaceAllString(clean, "")
	clean = reExplicitBangumi.ReplaceAllString(clean, "")
	clean = reDupDirSuffix.ReplaceAllString(strings.TrimSpace(clean), "")
	info := ParseMediaInfoFull(normalizeMediaFilenameForParse(strings.TrimSpace(clean) + ".mkv"))
	title := strings.TrimSpace(info.Title)
	if title == "" {
		title = strings.TrimSpace(clean)
	}
	title = strings.ToLower(reNormStrip.ReplaceAllString(title, ""))
	y, _ := strconv.Atoi(info.Year)
	return title, y, ids.TMDBID
}

// detectDuplicateShowDirs flags sibling folders inside the same category folder that represent
// the same show/movie (e.g. "[tmdbid=282326]" vs "{tmdbid-282326}" or "(2023)" vs "(2023)(1)").
func detectDuplicateShowDirs(dirEntries []auditDirEntry) []store.MediaAsset {
	byTMDB := make(map[string][]auditDirEntry)
	byTitleYear := make(map[string][]auditDirEntry)
	for _, de := range dirEntries {
		if de.dirName == "" || isGenericAuditDir(de.dirName) || IsVersionGroupDir(de.dirName) {
			continue
		}
		if _, isS := ParseSeasonDirName(de.dirName); isS {
			continue
		}
		if de.tmdbID > 0 {
			k := de.parentCat + "|tmdb:" + strconv.Itoa(de.tmdbID)
			byTMDB[k] = append(byTMDB[k], de)
		} else if de.normTitle != "" && de.year > 0 {
			k := fmt.Sprintf("%s|ty:%s|%d", de.parentCat, de.normTitle, de.year)
			byTitleYear[k] = append(byTitleYear[k], de)
		}
	}
	seenDup := make(map[string]bool)
	var out []store.MediaAsset
	emit := func(list []auditDirEntry, reason string) {
		if len(list) < 2 {
			return
		}
		for _, de := range list {
			if seenDup[de.fullPath] {
				continue
			}
			seenDup[de.fullPath] = true
			out = append(out, store.MediaAsset{
				MediaType: "series",
				Title:     de.dirName,
				Year:      de.year,
				LocalPath: de.fullPath,
				State:     "DUPLICATE",
				Detail:    reason,
			})
		}
	}
	for _, list := range byTMDB {
		if len(list) > 1 {
			emit(list, fmt.Sprintf("检测到 %d 个同 TMDB 重复目录", len(list)))
		}
	}
	for _, list := range byTitleYear {
		if len(list) > 1 {
			emit(list, fmt.Sprintf("检测到 %d 个同名同年份重复目录", len(list)))
		}
	}
	return out
}

// AuditOutcome carries complete library audit results alongside scan completeness diagnostics.
type AuditOutcome struct {
	Assets           []store.MediaAsset
	Stats            map[string]int
	ScanIncomplete   bool
	IncompleteReason string
	FailedDirs       []string
	ScannedRoot      string
}

// appendMissingEpisodes compares each tracked season group against TMDB aired episode list
// (when tmdbID and API key are available, capped at 20 network lookups per audit) and falls back
// to gap detection otherwise.
func appendMissingEpisodes(ctx context.Context, db *store.DB, epTracker map[string]*auditEpGroup, assets []store.MediaAsset) []store.MediaAsset {
	sys, _ := db.GetSystemSettings()
	plugins, _ := db.ListPlugins()
	opts := BuildMetaRuntimeOptionsWithPlugins(sys, nil, plugins)
	ctx = WithMetaRuntimeOptions(ctx, opts)
	tmdbEnabled := true
	for _, pl := range plugins {
		if pl.ID == "ext_meta_tmdb" && !pl.Enabled {
			tmdbEnabled = false
			break
		}
	}
	tmdbKey := strings.TrimSpace(sys.TmdbAPIKey)
	if !tmdbEnabled {
		tmdbKey = ""
	}
	lang := sys.TmdbLang
	if lang == "" {
		lang = "zh-CN"
	}
	today := time.Now().Format("2006-01-02")
	tmdbLookups := 0
	const maxTMDBLookups = 20

	keys := make([]string, 0, len(epTracker))
	for k := range epTracker {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, tk := range keys {
		grp := epTracker[tk]
		seen := make(map[int]bool, len(grp.eps))
		for _, e := range grp.eps {
			if e > 0 {
				seen[e] = true
			}
		}
		if len(seen) == 0 {
			continue
		}

		// Optional TMDB aired-episode check catches trailing missing episodes & single-episode gaps.
		usedTMDB := false
		if tmdbKey != "" && grp.tmdbID > 0 && grp.season > 0 && tmdbLookups < maxTMDBLookups && ctx.Err() == nil {
			tmdbLookups++
			tctx, cancel := context.WithTimeout(ctx, 8*time.Second)
			sm, err := FetchTMDBSeasonFull(tctx, db, tmdbKey, lang, sys.ProxyURL, "w500", grp.tmdbID, grp.season)
			cancel()
			if err == nil && len(sm.Episodes) > 0 {
				var aired []int
				for epNum, meta := range sm.Episodes {
					if epNum <= 0 || epNum > 2000 {
						continue
					}
					// ADD-09: 未定档剧集（air_date == ""）不再误报 MISSING
					if meta.Aired != "" && meta.Aired <= today {
						aired = append(aired, epNum)
					}
				}
				if len(aired) > 0 {
					sort.Ints(aired)
					usedTMDB = true
					for _, epNum := range aired {
						if !seen[epNum] {
							assets = append(assets, store.MediaAsset{
								MediaType:  "episode",
								Title:      grp.title,
								Year:       grp.year,
								SeasonNum:  grp.season,
								EpisodeNum: epNum,
								State:      "MISSING",
								Detail:     fmt.Sprintf("疑似缺失 S%02dE%02d（TMDB 应播 %d 集）", grp.season, epNum, len(aired)),
								LocalPath:  grp.dir,
							})
						}
					}
				}
			}
		}
		if usedTMDB {
			continue
		}

		// Local gap fallback
		eps := make([]int, 0, len(seen))
		for e := range seen {
			eps = append(eps, e)
		}
		sort.Ints(eps)
		if len(eps) < 2 || eps[len(eps)-1]-eps[0] > 200 {
			continue
		}
		startEp := eps[0]
		if startEp > 1 && startEp <= 5 {
			startEp = 1
		}
		for e := startEp; e <= eps[len(eps)-1]; e++ {
			if !seen[e] {
				assets = append(assets, store.MediaAsset{
					MediaType:  "episode",
					Title:      grp.title,
					Year:       grp.year,
					SeasonNum:  grp.season,
					EpisodeNum: e,
					State:      "MISSING",
					Detail:     fmt.Sprintf("疑似缺失 S%02dE%02d", grp.season, e),
					LocalPath:  grp.dir,
				})
			}
		}
	}
	return assets
}

func computeAuditStats(assets []store.MediaAsset) map[string]int {
	stats := map[string]int{"total": 0, "ok": 0, "duplicate": 0, "deadLink": 0, "unmatched": 0, "missing": 0}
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
	return stats
}

// AuditStorageLibraryScoped audits either a local storage (delegating to AuditLocalLibraryScoped)
// or any remote cloud storage via storage.Driver BFS traversal.
func AuditStorageLibraryScoped(ctx context.Context, db *store.DB, st store.Storage, relDir string, replaceScopedOnly bool) ([]store.MediaAsset, map[string]int, error) {
	out, err := AuditStorageLibraryDetailed(ctx, db, st, relDir, replaceScopedOnly)
	if err != nil {
		return out.Assets, out.Stats, err
	}
		if out.ScanIncomplete {
			if out.Stats == nil {
				out.Stats = map[string]int{}
			}
			out.Stats["scanIncomplete"] = 1
			reason := strings.TrimSpace(out.IncompleteReason)
			if reason == "" {
				reason = fmt.Sprintf("失败目录 %d 个", len(out.FailedDirs))
			}
			return out.Assets, out.Stats, fmt.Errorf("媒体库扫描不完整（%s），已保留原有检查记录未覆盖", reason)
		}
	return out.Assets, out.Stats, nil
}

// AuditStorageLibraryDetailed returns full completeness diagnostics (failedDirs/scanIncomplete/scannedRoot).
func AuditStorageLibraryDetailed(ctx context.Context, db *store.DB, st store.Storage, relDir string, replaceScopedOnly bool) (AuditOutcome, error) {
	if strings.EqualFold(st.DriverType, "local") {
		root := st.Config.RootPath
		target := root
		if clean := strings.Trim(strings.ReplaceAll(strings.TrimSpace(relDir), "\\", "/"), "/"); clean != "" {
			joined, err := storage.SafeJoin(root, clean)
			if err != nil {
				return AuditOutcome{Stats: map[string]int{"total": 0, "ok": 0, "duplicate": 0, "deadLink": 0, "unmatched": 0, "missing": 0}, ScannedRoot: root}, err
			}
			target = joined
		}
		return AuditLocalLibraryDetailed(ctx, db, target, replaceScopedOnly)
	}
	drv, err := storage.OpenDriverWithDB(db, st)
	if err != nil {
		return AuditOutcome{Stats: map[string]int{"total": 0, "ok": 0, "duplicate": 0, "deadLink": 0, "unmatched": 0, "missing": 0}}, err
	}
	return AuditStorageLibraryWithDriver(ctx, db, st, relDir, replaceScopedOnly, drv)
}

// AuditStorageLibraryWithDriver audits a remote storage using an injected storage.Driver.
func AuditStorageLibraryWithDriver(ctx context.Context, db *store.DB, st store.Storage, relDir string, replaceScopedOnly bool, drv storage.Driver) (AuditOutcome, error) {
	stats := map[string]int{"total": 0, "ok": 0, "duplicate": 0, "deadLink": 0, "unmatched": 0, "missing": 0}
	out := AuditOutcome{Stats: stats}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	if drv == nil {
		return out, fmt.Errorf("存储驱动为空")
	}
	if !auditRunning.CompareAndSwap(false, true) {
		return out, fmt.Errorf("媒体库检查正在进行中，请稍候再试")
	}
	defer auditRunning.Store(false)

	startPath := "/" + strings.Trim(strings.ReplaceAll(strings.TrimSpace(relDir), "\\", "/"), "/")
	if startPath == "/" {
		startPath = "/"
	}
	out.ScannedRoot = st.ID + ":" + startPath

	allowedExts := map[string]bool{".strm": true, ".mkv": true, ".mp4": true, ".iso": true, ".ts": true, ".avi": true, ".mov": true}
	if sys, serr := db.GetSystemSettings(); serr == nil && len(sys.MediaExts) > 0 {
		for _, ext := range sys.MediaExts {
			ne := strings.ToLower(strings.TrimSpace(ext))
			if ne == "" {
				continue
			}
			if !strings.HasPrefix(ne, ".") {
				ne = "." + ne
			}
			allowedExts[ne] = true
		}
	}
	skipDirs := map[string]bool{
		"@eadir": true, "#recycle": true, ".git": true,
		"$recycle.bin": true, "system volume information": true,
		"extras": true, "trailers": true, "featurettes": true, "samples": true,
		".trickplay": true,
	}

	type dirNode struct {
		p     string
		depth int
	}
	queue := []dirNode{{p: startPath, depth: 0}}
	visited := make(map[string]bool)
	assets := make([]store.MediaAsset, 0)
	byTitleKey := make(map[string][]int)
	epTracker := make(map[string]*auditEpGroup)
	dirEntries := make([]auditDirEntry, 0)
	var failedDirs []string
	scanIncomplete := false
	hitDepthLimit := false
	hitMaxItems := false
	const maxDepth = 6
	const maxItems = 20000
	scanned := 0

	for len(queue) > 0 {
		if scanned >= maxItems {
			scanIncomplete = true
			hitMaxItems = true
			break
		}
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		cur := queue[0]
		queue = queue[1:]
		if visited[cur.p] {
			continue
		}
		visited[cur.p] = true
		items, lerr := drv.List(ctx, cur.p)
		if lerr != nil {
			if cur.p == startPath {
				return out, fmt.Errorf("云盘目录不可访问：%w", lerr)
			}
			scanIncomplete = true
			failedDirs = append(failedDirs, cur.p)
			continue
		}
		for _, it := range items {
			if it.IsDir {
				lowName := strings.ToLower(it.Name)
				if skipDirs[lowName] || IsExcludedMetaDir(it.Name) {
					continue
				}
				scanned++
				if scanned > maxItems {
					scanIncomplete = true
					hitMaxItems = true
					break
				}
				if cur.depth < maxDepth {
					queue = append(queue, dirNode{p: it.Path, depth: cur.depth + 1})
				} else {
					scanIncomplete = true
					hitDepthLimit = true
				}
				normT, y, tid := normalizeAuditDirTitle(it.Name)
				dirEntries = append(dirEntries, auditDirEntry{
					parentCat: cur.p,
					dirName:   it.Name,
					fullPath:  st.ID + ":" + it.Path,
					tmdbID:    tid,
					normTitle: normT,
					year:      y,
				})
				continue
			}
			ext := strings.ToLower(path.Ext(it.Name))
			if !allowedExts[ext] {
				continue
			}
			scanned++
			if scanned > maxItems {
				scanIncomplete = true
				hitMaxItems = true
				break
			}
			normName := normalizeMediaFilenameForParse(it.Name)
			info := ParseMediaInfoFull(normName)
			e0Season, isE0 := parseAuditExplicitE0(normName)
			if info.Episode == 0 && !isE0 {
				if fep, ok := parseAuditFallbackEp(normName); ok {
					info.Episode = fep
				}
			}
			parentDir := path.Dir(it.Path)
			parentBase := path.Base(parentDir)
			seriesDir := parentDir
			showIDs := ExtractExplicitIDs(it.Path)
			if sNum, isS := ParseSeasonDirName(parentBase); isS {
				if !info.HasExplicitSeason {
					info.Season = sNum
					info.HasExplicitSeason = true
				}
				gpDir := path.Dir(parentDir)
				if !sameCleanCloudPath(gpDir, startPath) && !isGenericAuditDir(path.Base(gpDir)) {
					seriesDir = gpDir
				}
			} else if sNum, isRel := ExtractSeasonFromReleaseDir(parentBase); isRel {
				if !info.HasExplicitSeason {
					info.Season = sNum
					info.HasExplicitSeason = true
				}
				gpDir := path.Dir(parentDir)
				if !sameCleanCloudPath(gpDir, startPath) && !isGenericAuditDir(path.Base(gpDir)) {
					seriesDir = gpDir
				}
			} else if IsVersionGroupDir(parentBase) {
				gpDir := path.Dir(parentDir)
				if !sameCleanCloudPath(gpDir, startPath) && !isGenericAuditDir(path.Base(gpDir)) {
					seriesDir = gpDir
				}
			}
			if isE0 && !info.HasExplicitSeason {
				info.Season = e0Season
				info.HasExplicitSeason = true
			}
			showBase := path.Base(seriesDir)
			_, showBaseIsSeason := ParseSeasonDirName(showBase)
			if showBase != "" && showBase != "." && showBase != "/" && !sameCleanCloudPath(seriesDir, startPath) && !showBaseIsSeason {
				shInfo := ParseMediaInfoFull(normalizeMediaFilenameForParse(showBase + ".mkv"))
				trimT := strings.TrimSpace(info.Title)
				if (trimT == "" || pureEpTitleRe.MatchString(trimT) || reAllDigitsName.MatchString(trimT)) && shInfo.Title != "" && !isGenericAuditDir(showBase) {
					info.Title = shInfo.Title
				}
				if info.Year == "" && shInfo.Year != "" && !isGenericAuditDir(showBase) {
					info.Year = shInfo.Year
				}
			}
			title := strings.TrimSpace(info.Title)
			if title == "" {
				title = it.Name
			}
			year, _ := strconv.Atoi(info.Year)
			season := info.Season
			ep := info.Episode
			state := "OK"
			detail := "正常"
			mtype := "movie"
			if (ep > 0 && ep <= 2000) || isE0 {
				mtype = "episode"
			}
			if mtype == "episode" && ep > 0 && season > 0 && !isE0 {
				tk := fmt.Sprintf("dir:%s|S%02d", strings.ToLower(seriesDir), season)
				if sameCleanCloudPath(seriesDir, startPath) {
					tk = fmt.Sprintf("flat:%s|%d|S%02d", strings.ToLower(title), year, season)
				}
				if showIDs.TMDBID > 0 {
					tk = fmt.Sprintf("tmdb:%d|S%02d", showIDs.TMDBID, season)
				}
				grp := epTracker[tk]
				if grp == nil {
					grp = &auditEpGroup{
						title:   title,
						year:    year,
						season:  season,
						tmdbID:  showIDs.TMDBID,
						dir:     st.ID + ":" + parentDir,
						seenEps: make(map[int]bool),
					}
					epTracker[tk] = grp
				}
				endEp := ep
				if info.EpisodeEnd > ep && info.EpisodeEnd <= 2000 {
					endEp = info.EpisodeEnd
				}
				for e := ep; e <= endEp; e++ {
					if !grp.seenEps[e] {
						grp.seenEps[e] = true
						grp.eps = append(grp.eps, e)
					}
				}
			}
			if year == 0 && mtype == "movie" && state == "OK" {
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
				Quality:    info.Quality,
				LocalPath:  st.ID + ":" + it.Path,
				State:      state,
				Detail:     detail,
			})
			if !isE0 {
				ed := extractEditionTag(it.Name)
				key := fmt.Sprintf("%s|%s|%d|%d|%d|%s|%s", strings.ToLower(seriesDir), strings.ToLower(title), year, season, ep, strings.ToLower(info.PartTag), ed)
				byTitleKey[key] = append(byTitleKey[key], idx)
			}
		}
	}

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
	assets = append(assets, detectDuplicateShowDirs(dirEntries)...)
	assets = appendMissingEpisodes(ctx, db, epTracker, assets)
	stats = computeAuditStats(assets)
	out.Assets = assets
	out.Stats = stats
	out.ScanIncomplete = scanIncomplete
	out.FailedDirs = failedDirs
	if scanIncomplete {
		var reasons []string
		if len(failedDirs) > 0 {
			reasons = append(reasons, fmt.Sprintf("%d 个子目录读取失败", len(failedDirs)))
		}
		if hitDepthLimit {
			reasons = append(reasons, fmt.Sprintf("部分子目录超过最大深度 %d", maxDepth))
		}
		if hitMaxItems {
			reasons = append(reasons, fmt.Sprintf("扫描条目超过安全上限 %d", maxItems))
		}
		out.IncompleteReason = strings.Join(reasons, "；")
	}

	// GPT-11: 残缺扫描或存在失败子目录时，严禁覆写原有正常快照
	if !scanIncomplete {
		prefix := st.ID + ":" + startPath
		if !replaceScopedOnly {
			prefix = st.ID + ":"
		}
		if err := db.ReplaceMediaAssetsUnderPrefix(prefix, assets); err != nil {
			return out, err
		}
	}
	return out, nil
}

func sameCleanCloudPath(a, b string) bool {
	ca := "/" + strings.Trim(strings.ReplaceAll(a, "\\", "/"), "/")
	cb := "/" + strings.Trim(strings.ReplaceAll(b, "\\", "/"), "/")
	return strings.EqualFold(ca, cb)
}
