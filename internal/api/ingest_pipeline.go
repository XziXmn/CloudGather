package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"path"
	"sort"
	"strings"

	"github.com/XziXmn/CloudGather/v2/internal/engine"
	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
	"github.com/XziXmn/CloudGather/v2/internal/sub"
)

const (
	cloudRelayStagingDir = "/分享/_处理中"
	cloudUnidentifiedDir = "/分享/待整理"
)

func ingestShortHex(n int) string {
	if n <= 0 {
		n = 4
	}
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// isRelayCloudDstDir returns true when the caller did not specify a custom destination
// (empty, "/", or "/分享"), meaning files land in an isolated staging workspace and auto-archive.
func isRelayCloudDstDir(raw string) bool {
	norm := normalizeVirtualDir(raw)
	return norm == "/" || norm == defaultCloudShareDir
}

func isStagingWorkspaceDir(dir string) bool {
	norm := normalizeVirtualDir(dir)
	return strings.HasPrefix(norm, cloudRelayStagingDir+"/")
}

// allocateCloudRelayWorkspace returns a unique staging folder under /分享/_处理中/
// so concurrent share-saves and offline downloads never mix files or race on snapshots.
func allocateCloudRelayWorkspace(titleHint, prefix string) string {
	folder := deriveOrganizeFolderName(titleHint, "")
	if folder == "" {
		folder = sanitizeDirSegment(prefix)
	}
	if folder == "" {
		folder = "task"
	}
	rs := []rune(folder)
	if len(rs) > 48 {
		folder = strings.TrimSpace(string(rs[:48]))
	}
	tag := ingestShortHex(3)
	return normalizeVirtualDir(path.Join(cloudRelayStagingDir, fmt.Sprintf("%s_%s", folder, tag)))
}

// isDirectShareChild ensures only single-level direct children enter top-level share picks.
func isDirectShareChild(entry storage.ShareEntry, expectedParentID string) bool {
	if expectedParentID != "" && entry.ParentID != "" && entry.ParentID != expectedParentID {
		return false
	}
	rel := strings.Trim(strings.ReplaceAll(strings.TrimSpace(entry.RelPath), "\\", "/"), "/")
	if rel != "" && strings.Contains(rel, "/") {
		return false
	}
	return true
}

func defaultCategoryDir(category string) string {
	switch strings.ToLower(strings.TrimSpace(category)) {
	case "movie":
		return "/nas/电影"
	case "tv":
		return "/nas/电视剧"
	case "anime":
		return "/nas/番剧"
	case "variety":
		return "/nas/综艺"
	case "adult":
		return "/nas/xxx"
	default:
		return "/nas/电视剧"
	}
}

func categoryDisplayName(category string) string {
	switch strings.ToLower(strings.TrimSpace(category)) {
	case "movie":
		return "电影"
	case "tv":
		return "电视剧"
	case "anime":
		return "番剧"
	case "variety":
		return "综艺"
	case "adult":
		return "成人"
	default:
		return "影视"
	}
}

func (s *Server) isGenericLibraryRootDir(dir string) bool {
	norm := normalizeVirtualDir(dir)
	if norm == "/" || norm == defaultCloudShareDir || norm == cloudRelayStagingDir || norm == cloudUnidentifiedDir {
		return true
	}
	if s.DB != nil {
		if defs, err := s.DB.GetDefaultSubscribeConfigs(); err == nil {
			for _, cfg := range defs {
				if strings.TrimSpace(cfg.PrimaryDstPath) != "" && normalizeVirtualDir(cfg.PrimaryDstPath) == norm {
					return true
				}
				if strings.TrimSpace(cfg.SecondaryDstPath) != "" && normalizeVirtualDir(cfg.SecondaryDstPath) == norm {
					return true
				}
			}
		}
	}
	base := strings.ToLower(strings.TrimSpace(path.Base(norm)))
	switch base {
	case "电影", "电视剧", "剧集", "综艺", "番剧", "动漫", "动画", "纪录片", "老电影", "老动画", "特摄剧", "剧场版", "xxx", "nas", "分享", "movies", "tv", "shows", "anime", "variety":
		return true
	}
	return false
}

func (s *Server) runPipelineSyncOrQueue(ctx context.Context, pl store.Pipeline, triggerSrc, subpath string) (queued bool, err error) {
	if s.Runner == nil {
		return false, nil
	}
	if _, rerr := s.Runner.Run(ctx, pl.ID, triggerSrc, subpath, false, true); rerr != nil {
		if strings.Contains(rerr.Error(), "已在运行中") {
			if _, qerr := s.Runner.Run(ctx, pl.ID, triggerSrc, subpath, false, false); qerr != nil {
				return false, qerr
			}
			log.Printf("[ingest] pipeline %s busy, queued async follow-up (subpath=%s)", pl.ID, subpath)
			return true, nil
		}
		return false, rerr
	}
	return false, nil
}

// resolveCategoryLibraryRoot resolves the target library root strictly on the same storageID
// (never moves media across different cloud drives).
func (s *Server) resolveCategoryLibraryRoot(storageID, category string) string {
	cat := strings.ToLower(strings.TrimSpace(category))
	if cat == "" {
		cat = "tv"
	}
	if s.DB != nil {
		if defs, err := s.DB.GetDefaultSubscribeConfigs(); err == nil {
			if cfg, ok := defs[cat]; ok {
				if cfg.PrimaryStorageID == storageID && strings.TrimSpace(cfg.PrimaryDstPath) != "" {
					return normalizeVirtualDir(cfg.PrimaryDstPath)
				}
				if cfg.SecondaryStorageID == storageID && strings.TrimSpace(cfg.SecondaryDstPath) != "" {
					return normalizeVirtualDir(cfg.SecondaryDstPath)
				}
				if strings.TrimSpace(cfg.PrimaryDstPath) != "" {
					return normalizeVirtualDir(cfg.PrimaryDstPath)
				}
			}
		}
	}
	return defaultCategoryDir(cat)
}

func pipelineHasSTRMStep(p store.Pipeline) bool {
	if p.Workflow != nil {
		for _, n := range p.Workflow.Nodes {
			if n.Enabled && (n.Type == "strm_generate" || n.Type == "strm") {
				return true
			}
		}
	}
	for _, st := range p.Steps {
		if st == "strm" || st == "strm_generate" {
			return true
		}
	}
	for _, m := range p.Modules {
		if m.Enabled && (m.Type == "strm" || m.Type == "strm_generate") {
			return true
		}
	}
	return false
}

func pipelineHasRefreshStep(p store.Pipeline) bool {
	if p.Workflow != nil {
		for _, n := range p.Workflow.Nodes {
			if n.Enabled && (n.Type == "media_refresh" || n.Type == "refresh") {
				return true
			}
		}
	}
	for _, st := range p.Steps {
		if st == "refresh" || st == "media_refresh" {
			return true
		}
	}
	for _, m := range p.Modules {
		if m.Enabled && (m.Type == "refresh" || m.Type == "media_refresh") {
			return true
		}
	}
	return false
}

func (s *Server) pipelineIsLocalSTRM(p store.Pipeline) bool {
	if !pipelineHasSTRMStep(p) || p.DstStorage == "" || s.DB == nil {
		return false
	}
	dstSt, err := s.DB.GetStorage(p.DstStorage, false)
	if err != nil {
		return false
	}
	return strings.EqualFold(dstSt.DriverType, "local")
}

func (s *Server) resolveLocalSTRMWorkDir(pl store.Pipeline, cloudScopeDir string) (localScopeDir, subpath string, ok bool) {
	sp, covered := s.computePipelineSubpathForLanding(pl, cloudScopeDir)
	if !covered {
		return "", "", false
	}
	dstRoot := normalizeVirtualDir(pl.DstPath)
	if sp == "" {
		return dstRoot, "", true
	}
	return normalizeVirtualDir(path.Join(dstRoot, sp)), sp, true
}

func (s *Server) walkMediaFilesRecursive(ctx context.Context, drv storage.Driver, rootDir string, maxDepth int) ([]storage.Entry, []string) {
	type node struct {
		dir   string
		depth int
	}
	root := normalizeVirtualDir(rootDir)
	queue := []node{{dir: root, depth: 0}}
	visited := map[string]bool{root: true}
	var files []storage.Entry
	var dirs []string
	for len(queue) > 0 {
		if ctx.Err() != nil {
			break
		}
		cur := queue[0]
		queue = queue[1:]
		entries, err := drv.List(ctx, cur.dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			name := cleanChildName(e.Name)
			if name == "" || name == "." || name == ".." {
				continue
			}
			full := normalizeVirtualDir(e.Path)
			if full == "/" || full == cur.dir {
				full = normalizeVirtualDir(path.Join(cur.dir, name))
			}
			if e.IsDir {
				if engine.IsExcludedMetaDir(name) {
					continue
				}
				if cur.depth < maxDepth && !visited[full] {
					visited[full] = true
					dirs = append(dirs, full)
					queue = append(queue, node{dir: full, depth: cur.depth + 1})
				}
				continue
			}
			if isMediaOrSubForOrganize(name) && !sub.IsJunkMediaName(name) {
				e.Path = full
				files = append(files, e)
			}
		}
	}
	return files, dirs
}

func buildCanonicalFolderName(title, year string) string {
	safeTitle := sanitizeDirSegment(title)
	if safeTitle == "" {
		return ""
	}
	if year != "" && !strings.Contains(safeTitle, year) {
		return fmt.Sprintf("%s (%s)", safeTitle, year)
	}
	return safeTitle
}

func (s *Server) cleanupEmptyStagingTree(ctx context.Context, drv storage.Driver, stagingRoot string) {
	root := normalizeVirtualDir(stagingRoot)
	if !isStagingWorkspaceDir(root) {
		return
	}
	// Remove deepest empty subdirectories first, then stagingRoot if completely empty.
	_, subDirs := s.walkMediaFilesRecursive(ctx, drv, root, 5)
	sort.Slice(subDirs, func(i, j int) bool {
		return len(subDirs[i]) > len(subDirs[j])
	})
	for _, d := range subDirs {
		if items, err := drv.List(ctx, d); err == nil && len(items) == 0 {
			_ = drv.Remove(ctx, []string{d})
		}
	}
	if items, err := drv.List(ctx, root); err == nil && len(items) == 0 {
		_ = drv.Remove(ctx, []string{root})
	}
}

func matchEpisodeByAirDate(eps map[int]engine.RichEpisodeMeta, airDate string) int {
	if len(eps) == 0 || airDate == "" {
		return 0
	}
	for epNum, em := range eps {
		if epNum > 0 && strings.HasPrefix(strings.TrimSpace(em.Aired), airDate) {
			return epNum
		}
	}
	return 0
}

func formatOrganizedEpisodeName(baseTitle, year string, season, episode, episodeEnd int, varietyPart, partTag, quality, ext string) string {
	name := sanitizeDirSegment(baseTitle)
	if year != "" && !strings.Contains(name, year) {
		name = fmt.Sprintf("%s (%s)", name, year)
	}
	if episodeEnd > episode && episode > 0 {
		name += fmt.Sprintf(" - S%02dE%02d-E%02d", season, episode, episodeEnd)
	} else {
		name += fmt.Sprintf(" - S%02dE%02d", season, episode)
	}
	if varietyPart != "" && !strings.Contains(partTag, varietyPart) {
		name += " - " + varietyPart
	}
	if partTag != "" {
		name += " - " + partTag
	}
	if quality != "" {
		name += fmt.Sprintf(" [%s]", quality)
	}
	return engine.SanitizeFilenameText(name+ext, "_", true, false)
}

func formatOrganizedMovieName(baseTitle, year, partTag, quality, ext string) string {
	name := sanitizeDirSegment(baseTitle)
	if year != "" && !strings.Contains(name, year) {
		name = fmt.Sprintf("%s (%s)", name, year)
	}
	if partTag != "" {
		name += " - " + partTag
	}
	if quality != "" {
		name += fmt.Sprintf(" [%s]", quality)
	}
	return engine.SanitizeFilenameText(name+ext, "_", true, false)
}

func (s *Server) moveAndRenameCloudFile(ctx context.Context, drv storage.Driver, srcPath, dstDir, newName string, usedNames map[string]bool) (finalPath string, moved, renamed bool, err error) {
	src := normalizeVirtualDir(srcPath)
	oldDir := normalizeVirtualDir(path.Dir(src))
	oldName := path.Base(src)
	targetDir := normalizeVirtualDir(dstDir)
	targetName := strings.TrimSpace(newName)
	if targetName == "" {
		targetName = oldName
	}

	// Avoid overwriting another file inside the destination directory.
	key := strings.ToLower(targetDir + "/" + targetName)
	curKey := strings.ToLower(src)
	if key != curKey && usedNames[key] {
		// Keep original filename if the canonical target is already taken.
		targetName = oldName
		key = strings.ToLower(targetDir + "/" + targetName)
		if key != curKey && usedNames[key] {
			return src, false, false, fmt.Errorf("目标文件冲突：%s/%s", targetDir, targetName)
		}
	}

	curPath := src
	if oldDir != targetDir {
		if merr := drv.Move(ctx, curPath, targetDir); merr != nil {
			return src, false, false, merr
		}
		moved = true
		curPath = normalizeVirtualDir(path.Join(targetDir, oldName))
	}
	if targetName != oldName {
		if rerr := drv.Rename(ctx, curPath, targetName); rerr == nil {
			renamed = true
			curPath = normalizeVirtualDir(path.Join(targetDir, targetName))
		} else {
			log.Printf("[ingest] rename skipped (%s -> %s): %v", curPath, targetName, rerr)
		}
	}
	usedNames[strings.ToLower(curPath)] = true
	return curPath, moved, renamed, nil
}

func (s *Server) getScrapePluginConfig() (bool, map[string]any) {
	if s.DB == nil {
		return false, map[string]any{}
	}
	plugs, err := s.DB.ListPlugins()
	if err != nil {
		return false, map[string]any{}
	}
	for _, pl := range plugs {
		if pl.ID == "ext_scrape" {
			cfg := pl.Config
			if cfg == nil {
				cfg = map[string]any{}
			}
			return pl.Enabled, cfg
		}
	}
	return false, map[string]any{}
}

// RunUnifiedIngest executes the single canonical 5-step ingest pipeline shared by
// manual share-saves, manual offline downloads, and automated subscription landings:
//  1. Identify (metadata-first: TMDB / Bangumi / optional AI)
//  2. Organize & Rename (auto-archive /分享/_处理中/* -> /nas/<category>/<Title (Year)>, or /分享/待整理/*)
//  3. Scrape (hybrid: local STRM workflow + local NFO/art when covered; cloud write fallback otherwise)
//  4. Refresh (skip if covered by workflow refresh node; otherwise notify AutoRefresh media servers)
func (s *Server) RunUnifiedIngest(ctx context.Context, req CloudLandingRequest) (CloudPostProcessSummary, error) {
	workDir := normalizeVirtualDir(req.TargetDir)
	out := CloudPostProcessSummary{
		ScopeDir:  workDir,
		FinalDir:  workDir,
		PathRemap: make(map[string]string),
	}
	if !req.AutoOrganize && !req.AutoScrape {
		return out, nil
	}
	emit := func(ev CloudPostProgressEvent) {
		if req.OnProgress != nil {
			req.OnProgress(ev)
		}
	}

	autoArchive := req.AutoArchive || isStagingWorkspaceDir(workDir)
	st, err := s.DB.GetStorage(req.StorageID, false)
	if err != nil {
		return out, fmt.Errorf("后处理存储不存在：%s", req.StorageID)
	}
	if strings.EqualFold(st.DriverType, "local") {
		return out, nil
	}
	drv, err := s.openDriverByID(req.StorageID)
	if err != nil {
		return out, err
	}
	caps := storage.CapabilitiesOf(drv)

	// Step 0: Collect newly landed files (recursive up to 5 levels).
	var candidateFiles []storage.Entry
	if len(req.OnlyPaths) > 0 {
		for _, p := range req.OnlyPaths {
			np := normalizeVirtualDir(p)
			if np == "/" {
				continue
			}
			candidateFiles = append(candidateFiles, storage.Entry{Name: path.Base(np), Path: np})
		}
	} else {
		allFiles, _ := s.walkMediaFilesRecursive(ctx, drv, workDir, 5)
		if len(req.PreSnapshot) > 0 && !req.PreScopedDir && !isStagingWorkspaceDir(workDir) {
			preSet := make(map[string]bool, len(req.PreSnapshot))
			for _, n := range req.PreSnapshot {
				preSet[cleanChildName(n)] = true
			}
			for _, f := range allFiles {
				rel := strings.TrimPrefix(strings.TrimPrefix(f.Path, workDir), "/")
				topSeg := rel
				if idx := strings.IndexByte(rel, '/'); idx > 0 {
					topSeg = rel[:idx]
				}
				if !preSet[cleanChildName(topSeg)] {
					candidateFiles = append(candidateFiles, f)
				}
			}
		} else {
			candidateFiles = allFiles
		}
	}

	var videoFiles, subFiles []storage.Entry
	videoPaths := make([]string, 0, len(candidateFiles))
	for _, f := range candidateFiles {
		if sub.IsVideoFileName(f.Name) {
			videoFiles = append(videoFiles, f)
			videoPaths = append(videoPaths, f.Path)
		} else {
			ext := strings.ToLower(path.Ext(strings.TrimSpace(f.Name)))
			if quickSaveSubtitleExts[ext] {
				subFiles = append(subFiles, f)
			}
		}
	}
	if len(videoFiles) == 0 && len(subFiles) == 0 {
		out.Summary = fmt.Sprintf("已扫描「%s」（无新增媒体文件）", workDir)
		emit(CloudPostProgressEvent{
			Phase:          "done",
			Stage:          "未发现新增媒体文件",
			Progress:       100,
			ScopeDir:       workDir,
			FinalDir:       workDir,
			IdentifyStatus: "skipped",
			IdentifyDetail: "无媒体文件",
			OrganizeDone:   true,
			OrganizeDetail: "无新增文件",
			ScrapeStatus:   "skipped",
			ScrapeDetail:   "无新增文件",
			RefreshStatus:  "skipped",
			RefreshDetail:  "无需刷新",
			Summary:        out.Summary,
		})
		return out, nil
	}

	// Step 1: Identify metadata & category BEFORE touching/renaming any files.
	emit(CloudPostProgressEvent{
		Phase:          "identifying",
		Stage:          "正在识别片名、年份与媒体分类",
		Progress:       30,
		ScopeDir:       workDir,
		IdentifyStatus: "active",
		IdentifyDetail: "识别中",
		LogLine:        fmt.Sprintf("开始识别 %d 个视频文件", len(videoFiles)),
	})
	sys, _ := s.DB.GetSystemSettings()
	scrapeEnabled, scrapeCfg := s.getScrapePluginConfig()
	folderHint := path.Base(workDir)
	if isStagingWorkspaceDir(workDir) {
		// Strip trailing _xxxxxx staging tag before using folder name as a hint.
		if idx := strings.LastIndexByte(folderHint, '_'); idx > 0 && len(folderHint)-idx == 7 {
			folderHint = folderHint[:idx]
		}
	}
	identity := engine.IdentifyWorkForIngest(ctx, s.DB, sys, scrapeCfg, engine.IngestIdentifyHints{
		TitleHint:         req.TitleHint,
		FolderName:        folderHint,
		VideoRelPaths:     videoPaths,
		ExplicitMediaType: req.ExplicitMediaType,
		ExplicitTMDBID:    req.ExplicitTMDBID,
		ExplicitSeason:    req.ExplicitSeason,
	})
	out.IdentifiedTitle = identity.CanonicalTitle
	out.Category = identity.Category

	identifyStatus := "done"
	identifyDetail := ""
	if identity.Identified {
		identifyDetail = fmt.Sprintf("%s · %s", identity.CanonicalTitle, categoryDisplayName(identity.Category))
		if identity.Year != "" {
			identifyDetail = fmt.Sprintf("%s (%s) · %s", identity.CanonicalTitle, identity.Year, categoryDisplayName(identity.Category))
		}
	} else {
		identifyStatus = "skipped"
		identifyDetail = "未匹配到元数据，保留原名"
	}
	emit(CloudPostProgressEvent{
		Phase:           "organizing",
		Stage:           "正在归档目录并标准化命名",
		Progress:        48,
		ScopeDir:        workDir,
		IdentifiedTitle: identity.CanonicalTitle,
		Category:        identity.Category,
		IdentifyStatus:  identifyStatus,
		IdentifyDetail:  identifyDetail,
		LogLine:         "识别结果：" + identifyDetail,
	})

	// Step 2: Compute destination finalScopeDir and organize + rename all media/subtitle files.
	finalScopeDir := workDir
	if autoArchive {
		if identity.Identified {
			libRoot := s.resolveCategoryLibraryRoot(req.StorageID, identity.Category)
			folder := buildCanonicalFolderName(identity.CanonicalTitle, identity.Year)
			if folder == "" {
				folder = sanitizeDirSegment(folderHint)
			}
			if folder != "" {
				finalScopeDir = normalizeVirtualDir(path.Join(libRoot, folder))
			} else {
				finalScopeDir = libRoot
			}
		} else {
			unidFolder := sanitizeDirSegment(folderHint)
			if unidFolder == "" {
				unidFolder = "未识别_" + ingestShortHex(2)
			}
			finalScopeDir = normalizeVirtualDir(path.Join(cloudUnidentifiedDir, unidFolder))
		}
	} else if req.Origin == "subscription" {
		if s.isGenericLibraryRootDir(workDir) {
			folder := buildCanonicalFolderName(identity.CanonicalTitle, identity.Year)
			if folder == "" {
				folder = deriveOrganizeFolderName(req.TitleHint, "")
			}
			if folder != "" {
				finalScopeDir = normalizeVirtualDir(path.Join(workDir, folder))
			}
		} else {
			// Subscription already landed files inside a dedicated show/movie folder.
			finalScopeDir = workDir
		}
	} else if req.AutoOrganize && !req.PreScopedDir && len(req.OnlyPaths) == 0 {
		folder := buildCanonicalFolderName(identity.CanonicalTitle, identity.Year)
		if folder != "" && !strings.EqualFold(path.Base(workDir), folder) {
			finalScopeDir = normalizeVirtualDir(path.Join(workDir, folder))
		}
	}
	out.ScopeDir = finalScopeDir
	out.FinalDir = finalScopeDir

	isSeries := identity.MediaType == "tv" || identity.Category == "tv" || identity.Category == "anime" || identity.Category == "variety"
	if req.AutoOrganize && caps.CanWrite {
		_ = drv.Mkdir(ctx, finalScopeDir)
		usedNames := make(map[string]bool)
		// Track existing files in finalScopeDir and Season dirs to prevent overwrite conflicts.
		if exFiles, _ := s.walkMediaFilesRecursive(ctx, drv, finalScopeDir, 2); len(exFiles) > 0 {
			for _, ef := range exFiles {
				usedNames[strings.ToLower(ef.Path)] = true
			}
		}
		ensuredDirs := map[string]bool{finalScopeDir: true}
		ensureDir := func(d string) {
			nd := normalizeVirtualDir(d)
			if !ensuredDirs[nd] {
				_ = drv.Mkdir(ctx, nd)
				ensuredDirs[nd] = true
			}
		}
		videoFinalMap := make(map[string]string, len(videoFiles)) // old dir+stem -> new dir+stem
		for _, vf := range videoFiles {
			oldDir := normalizeVirtualDir(path.Dir(vf.Path))
			oldStem, ext := engine.StripMediaCompoundExt(vf.Name)
			if ext == "" {
				ext = path.Ext(vf.Name)
				oldStem = strings.TrimSuffix(vf.Name, ext)
			}
			info := engine.ParseMediaInfoFull(vf.Name)
			if !info.HasExplicitSeason {
				if sn, ok := engine.ParseSeasonDirName(path.Base(oldDir)); ok {
					info.Season = sn
					info.HasExplicitSeason = true
				}
			}
			targetDir := finalScopeDir
			targetName := vf.Name

			if isSeries {
				seasonNum := info.Season
				if !info.HasExplicitSeason {
					if identity.SeasonHint > 0 {
						seasonNum = identity.SeasonHint
					} else {
						seasonNum = 1
					}
				}
				epNum := info.Episode
				if epNum <= 0 && !info.IsSpecial && info.AirDate != "" {
					if matchedEp := matchEpisodeByAirDate(identity.SeasonEpisodes, info.AirDate); matchedEp > 0 {
						epNum = matchedEp
					}
				}
				if info.IsSpecial {
					seasonNum = 0
					targetDir = normalizeVirtualDir(path.Join(finalScopeDir, "Season 00"))
					// Keep descriptive special title when episode number is absent so extras never collide.
					if epNum > 0 && identity.Identified && identity.CanonicalTitle != "" {
						targetName = formatOrganizedEpisodeName(identity.CanonicalTitle, identity.Year, 0, epNum, info.EpisodeEnd, info.VarietyPart, info.PartTag, info.Quality, ext)
					}
				} else if epNum > 0 {
					targetDir = normalizeVirtualDir(path.Join(finalScopeDir, fmt.Sprintf("Season %02d", seasonNum)))
					if identity.Identified && identity.CanonicalTitle != "" {
						targetName = formatOrganizedEpisodeName(identity.CanonicalTitle, identity.Year, seasonNum, epNum, info.EpisodeEnd, info.VarietyPart, info.PartTag, info.Quality, ext)
					}
				} else if info.AirDate != "" {
					targetDir = normalizeVirtualDir(path.Join(finalScopeDir, fmt.Sprintf("Season %02d", seasonNum)))
					if identity.Identified && identity.CanonicalTitle != "" {
						base := sanitizeDirSegment(identity.CanonicalTitle) + " - " + info.AirDate
						if info.VarietyPart != "" {
							base += " - " + info.VarietyPart
						}
						if info.Quality != "" {
							base += fmt.Sprintf(" [%s]", info.Quality)
						}
						targetName = engine.SanitizeFilenameText(base+ext, "_", true, false)
					}
				} else if len(videoFiles) > 1 {
					// Ambiguous extra/clip inside multi-video show folder -> Season 00, keep original name.
					targetDir = normalizeVirtualDir(path.Join(finalScopeDir, "Season 00"))
				}
			} else {
				// Movie: single canonical work directory, avoid renaming ambiguous multi-video extras.
				if identity.Identified && identity.CanonicalTitle != "" && len(videoFiles) == 1 {
					targetName = formatOrganizedMovieName(identity.CanonicalTitle, identity.Year, info.PartTag, info.Quality, ext)
				}
			}

			ensureDir(targetDir)
			finalPath, moved, renamed, merr := s.moveAndRenameCloudFile(ctx, drv, vf.Path, targetDir, targetName, usedNames)
			if merr != nil {
				log.Printf("[ingest] move/rename skipped (%s -> %s/%s): %v", vf.Path, targetDir, targetName, merr)
				continue
			}
			if moved {
				out.MovedCount++
			}
			if renamed {
				out.RenamedCount++
			}
			out.PathRemap[vf.Path] = finalPath
			newStem, _ := engine.StripMediaCompoundExt(path.Base(finalPath))
			if newStem == "" {
				newStem = strings.TrimSuffix(path.Base(finalPath), path.Ext(finalPath))
			}
			videoFinalMap[strings.ToLower(oldDir+"\x00"+oldStem)] = targetDir + "\x00" + newStem
		}

		// Follow companion subtitles to matching videos or finalScopeDir.
		for _, sf := range subFiles {
			oldDir := normalizeVirtualDir(path.Dir(sf.Path))
			ext := path.Ext(sf.Name)
			stem := strings.TrimSuffix(sf.Name, ext)
			targetDir := finalScopeDir
			targetName := sf.Name
			if mapped, ok := videoFinalMap[strings.ToLower(oldDir+"\x00"+stem)]; ok {
				parts := strings.SplitN(mapped, "\x00", 2)
				targetDir = parts[0]
				targetName = parts[1] + ext
			} else {
				// Also support language-suffixed subtitles like Show.S01E01.zh.srt.
				for k, mapped := range videoFinalMap {
					kp := strings.SplitN(k, "\x00", 2)
					if kp[0] == strings.ToLower(oldDir) && strings.HasPrefix(strings.ToLower(stem), kp[1]+".") {
						suffix := stem[len(kp[1]):]
						mp := strings.SplitN(mapped, "\x00", 2)
						targetDir = mp[0]
						targetName = mp[1] + suffix + ext
						break
					}
				}
			}
			ensureDir(targetDir)
			finalPath, moved, renamed, merr := s.moveAndRenameCloudFile(ctx, drv, sf.Path, targetDir, targetName, usedNames)
			if merr != nil {
				continue
			}
			if moved {
				out.MovedCount++
			}
			if renamed {
				out.RenamedCount++
			}
			out.PathRemap[sf.Path] = finalPath
		}

		if isStagingWorkspaceDir(workDir) && finalScopeDir != workDir {
			s.cleanupEmptyStagingTree(ctx, drv, workDir)
		}
	}

	orgDetail := "目录已规整"
	if out.MovedCount > 0 && out.RenamedCount > 0 {
		orgDetail = fmt.Sprintf("归档 %d · 命名 %d", out.MovedCount, out.RenamedCount)
	} else if out.MovedCount > 0 {
		orgDetail = fmt.Sprintf("归档 %d 项", out.MovedCount)
	} else if out.RenamedCount > 0 {
		orgDetail = fmt.Sprintf("命名 %d 项", out.RenamedCount)
	} else if !req.AutoOrganize {
		orgDetail = "未开启"
	}
	emit(CloudPostProgressEvent{
		Phase:          "scraping",
		Stage:          "正在执行 STRM 与元数据刮削",
		Progress:       66,
		ScopeDir:       finalScopeDir,
		FinalDir:       finalScopeDir,
		MovedCount:     out.MovedCount,
		RenamedCount:   out.RenamedCount,
		OrganizeDone:   true,
		OrganizeDetail: orgDetail,
		ScrapeStatus:   "active",
		ScrapeDetail:   "匹配工作流",
		LogLine:        fmt.Sprintf("整理完成：%s → %s", orgDetail, finalScopeDir),
	})

	// Step 3: Hybrid STRM + Metadata Scraping (Plan A).
	// If any enabled local STRM pipeline covers finalScopeDir, run it synchronously and write
	// NFO/artwork directly into the local STRM directory (zero cloud upload quota usage).
	var matchedPipelines []store.Pipeline
	if s.Runner != nil && s.DB != nil {
		if pls, perr := s.DB.ListPipelines(); perr == nil {
			for _, pl := range pls {
				if !pl.Enabled {
					continue
				}
				if req.LinkedPipelineID != "" && pl.ID == req.LinkedPipelineID {
					if pl.SrcStorage == req.StorageID {
						matchedPipelines = append(matchedPipelines, pl)
						continue
					}
				}
				if pl.SrcStorage != req.StorageID {
					continue
				}
				if _, ok := s.computePipelineSubpathForLanding(pl, finalScopeDir); ok {
					matchedPipelines = append(matchedPipelines, pl)
				}
			}
		}
	}

	scrapeStatus := "skipped"
	scrapeDetail := "未开启"
	out.ScrapeTarget = "none"
	refreshedByPipeline := false
	localRefreshPath := ""
	triggerSrc := "cloud_postprocess"
	if req.Origin == "subscription" {
		triggerSrc = "subscription"
	}

	var localSTRMPipelines []store.Pipeline
	for _, pl := range matchedPipelines {
		if s.pipelineIsLocalSTRM(pl) {
			localSTRMPipelines = append(localSTRMPipelines, pl)
		}
	}

	if len(localSTRMPipelines) > 0 {
		out.ScrapeTarget = "local_strm"
		coveredScrape := false
		for _, pl := range localSTRMPipelines {
			localScopeDir, subpath, ok := s.resolveLocalSTRMWorkDir(pl, finalScopeDir)
			if !ok {
				continue
			}
			out.TriggeredPipelines = append(out.TriggeredPipelines, pl.Name)
			emit(CloudPostProgressEvent{
				Phase:        "scraping",
				Stage:        fmt.Sprintf("正在运行 STRM 工作流「%s」", pl.Name),
				Progress:     74,
				ScopeDir:     finalScopeDir,
				FinalDir:     finalScopeDir,
				ScrapeTarget: "local_strm",
				ScrapeStatus: "active",
				ScrapeDetail: "生成 STRM 中",
				LogLine:      fmt.Sprintf("同步执行工作流「%s」（子路径：%s）", pl.Name, subpath),
			})
			if queued, rerr := s.runPipelineSyncOrQueue(ctx, pl, triggerSrc, subpath); rerr != nil {
				log.Printf("[ingest] local STRM pipeline error (%s): %v", pl.ID, rerr)
				emit(CloudPostProgressEvent{
					Phase:        "scraping",
					Stage:        fmt.Sprintf("工作流「%s」执行告警", pl.Name),
					Progress:     78,
					ScrapeStatus: "active",
					ScrapeDetail: "告警",
					LogLine:      "工作流告警：" + store.SanitizeURLSecrets(rerr.Error()),
				})
			} else if queued {
				emit(CloudPostProgressEvent{
					Phase:        "scraping",
					Stage:        fmt.Sprintf("工作流「%s」繁忙，已排队处理", pl.Name),
					Progress:     78,
					ScrapeStatus: "active",
					ScrapeDetail: "已排队",
					LogLine:      fmt.Sprintf("工作流「%s」正在运行，已加入串行队列", pl.Name),
				})
			}
			if pipelineHasRefreshStep(pl) {
				refreshedByPipeline = true
			}
			if localRefreshPath == "" {
				localRefreshPath = localScopeDir
			}
			if s.pipelineHasScrapeStep(pl) {
				coveredScrape = true
				continue
			}
			if req.AutoScrape && scrapeEnabled {
				if localSt, lerr := s.DB.GetStorage(pl.DstStorage, false); lerr == nil {
					if localDrv, oerr := storage.OpenDriverWithDB(s.DB, localSt); oerr == nil {
						localParent := normalizeVirtualDir(path.Dir(localScopeDir))
						okCnt, skipCnt, failCnt := engine.RunMetadataScrapeScoped(ctx, s.DB, localDrv, localScopeDir, localParent, localDrv, localParent, sys, scrapeCfg, store.FilterOptions{}, engine.ResolvedPlugin{}, func(_, msg string) {
							if m := strings.TrimSpace(msg); m != "" {
								emit(CloudPostProgressEvent{
									Phase:        "scraping",
									Stage:        "正在向本地 STRM 目录刮削元数据",
									Progress:     82,
									ScrapeTarget: "local_strm",
									ScrapeStatus: "active",
									ScrapeDetail: "本地刮削中",
									LogLine:      m,
								})
							}
						})
						out.ScrapedCount += okCnt
						coveredScrape = true
						scrapeStatus = "done"
						scrapeDetail = fmt.Sprintf("本地 STRM（刮削 %d · 跳过 %d · 失败 %d）", okCnt, skipCnt, failCnt)
					}
				}
			}
		}
		if scrapeStatus == "skipped" && coveredScrape {
			scrapeStatus = "done"
			scrapeDetail = fmt.Sprintf("已由工作流「%s」本地刮削", strings.Join(out.TriggeredPipelines, "、"))
		}
	} else {
		// Execute any non-STRM covering pipelines synchronously as well.
		coveredByScrapePipeline := false
		for _, pl := range matchedPipelines {
			subpath, ok := s.computePipelineSubpathForLanding(pl, finalScopeDir)
			if !ok {
				continue
			}
			out.TriggeredPipelines = append(out.TriggeredPipelines, pl.Name)
			if s.pipelineHasScrapeStep(pl) {
				coveredByScrapePipeline = true
			}
			if pipelineHasRefreshStep(pl) {
				refreshedByPipeline = true
			}
			if _, rerr := s.runPipelineSyncOrQueue(ctx, pl, triggerSrc, subpath); rerr != nil {
				log.Printf("[ingest] pipeline error (%s): %v", pl.ID, rerr)
			}
		}
		if coveredByScrapePipeline {
			out.ScrapeTarget = "cloud"
			scrapeStatus = "done"
			scrapeDetail = fmt.Sprintf("已由工作流「%s」完成", strings.Join(out.TriggeredPipelines, "、"))
		} else if req.AutoScrape && caps.CanWrite && (req.PreScopedDir || autoArchive || finalScopeDir != workDir) {
			if scrapeEnabled {
				out.ScrapeTarget = "cloud"
				emit(CloudPostProgressEvent{
					Phase:        "scraping",
					Stage:        "未命中本地 STRM，正在刮削至云盘目录",
					Progress:     76,
					ScopeDir:     finalScopeDir,
					FinalDir:     finalScopeDir,
					ScrapeTarget: "cloud",
					ScrapeStatus: "active",
					ScrapeDetail: "云盘刮削中",
					LogLine:      "开始刮削元数据至云盘：" + finalScopeDir,
				})
				parentDir := normalizeVirtualDir(path.Dir(finalScopeDir))
				firstWarn := ""
				okCnt, skipCnt, failCnt := engine.RunMetadataScrapeScoped(ctx, s.DB, drv, finalScopeDir, parentDir, drv, parentDir, sys, scrapeCfg, store.FilterOptions{}, engine.ResolvedPlugin{}, func(level, msg string) {
					trimmed := strings.TrimSpace(msg)
					if trimmed == "" {
						return
					}
					if (level == "warn" || level == "err") && firstWarn == "" {
						firstWarn = trimmed
					}
					emit(CloudPostProgressEvent{
						Phase:        "scraping",
						Stage:        "正在刮削海报与 NFO 元数据",
						Progress:     84,
						ScrapeTarget: "cloud",
						ScrapeStatus: "active",
						ScrapeDetail: "刮削中",
						LogLine:      trimmed,
					})
				})
				out.ScrapedCount = okCnt
				scrapeStatus = "done"
				if okCnt > 0 {
					scrapeDetail = fmt.Sprintf("已刮削 %d 项（云盘）", okCnt)
				} else if skipCnt > 0 {
					scrapeDetail = fmt.Sprintf("已跳过 %d 项", skipCnt)
				} else if failCnt > 0 {
					scrapeDetail = fmt.Sprintf("失败 %d 项", failCnt)
				} else if firstWarn != "" {
					scrapeStatus = "skipped"
					scrapeDetail = firstWarn
				} else {
					scrapeDetail = "已完成"
				}
			} else {
				scrapeDetail = "刮削插件未启用"
			}
		}
	}

	// Step 4: Refresh media servers (unless already triggered by a pipeline node).
	refreshStatus := "skipped"
	refreshDetail := "无需刷新"
	emit(CloudPostProgressEvent{
		Phase:         "refreshing",
		Stage:         "正在通知媒体服务器刷新",
		Progress:      92,
		ScopeDir:      finalScopeDir,
		FinalDir:      finalScopeDir,
		ScrapeTarget:  out.ScrapeTarget,
		ScrapeStatus:  scrapeStatus,
		ScrapeDetail:  scrapeDetail,
		RefreshStatus: "active",
		RefreshDetail: "刷新中",
	})
	if refreshedByPipeline {
		refreshStatus = "done"
		refreshDetail = "已随工作流刷新"
	} else if s.DB != nil {
		if servers, serr := s.DB.ListMediaServers(); serr == nil {
			okServers := 0
			for _, ms := range servers {
				if !ms.AutoRefresh || strings.TrimSpace(ms.Host) == "" {
					continue
				}
				if rerr := engine.TriggerMediaServerRefresh(ctx, ms, localRefreshPath); rerr == nil {
					okServers++
					out.RefreshedServers++
				} else {
					log.Printf("[ingest] media server refresh skipped (%s): %v", ms.Name, rerr)
				}
			}
			if okServers > 0 {
				refreshStatus = "done"
				refreshDetail = fmt.Sprintf("已通知 %d 台", okServers)
			}
		}
	}

	s.invalidateFSListCache(req.StorageID)

	var parts []string
	if identity.Identified {
		parts = append(parts, fmt.Sprintf("识别《%s》(%s)", identity.CanonicalTitle, categoryDisplayName(identity.Category)))
	}
	if out.MovedCount > 0 {
		parts = append(parts, fmt.Sprintf("归档 %d 项", out.MovedCount))
	}
	if out.RenamedCount > 0 {
		parts = append(parts, fmt.Sprintf("重命名 %d 项", out.RenamedCount))
	}
	if out.ScrapedCount > 0 {
		if out.ScrapeTarget == "local_strm" {
			parts = append(parts, fmt.Sprintf("本地刮削 %d 项", out.ScrapedCount))
		} else {
			parts = append(parts, fmt.Sprintf("刮削 %d 项", out.ScrapedCount))
		}
	}
	if len(out.TriggeredPipelines) > 0 {
		parts = append(parts, fmt.Sprintf("联动工作流「%s」", strings.Join(out.TriggeredPipelines, "、")))
	}
	if out.RefreshedServers > 0 {
		parts = append(parts, fmt.Sprintf("刷新 %d 台媒体库", out.RefreshedServers))
	}
	if len(parts) == 0 {
		out.Summary = fmt.Sprintf("已处理「%s」", finalScopeDir)
	} else {
		out.Summary = fmt.Sprintf("%s（%s）", strings.Join(parts, " · "), finalScopeDir)
	}
	label := "统一入库管线"
	if req.Origin == "subscription" {
		label = "订阅自动入库"
	} else if req.SourceKind == "offline_done" {
		label = "离线完成入库"
	}
	_, _ = s.DB.AppendLog("", "cloud_postprocess", label, "info", out.Summary)

	emit(CloudPostProgressEvent{
		Phase:              "done",
		Stage:              "入库流程已全部完成",
		Progress:           100,
		ScopeDir:           finalScopeDir,
		FinalDir:           finalScopeDir,
		IdentifiedTitle:    identity.CanonicalTitle,
		Category:           identity.Category,
		ScrapeTarget:       out.ScrapeTarget,
		MovedCount:         out.MovedCount,
		RenamedCount:       out.RenamedCount,
		ScrapedCount:       out.ScrapedCount,
		TriggeredPipelines: out.TriggeredPipelines,
		IdentifyStatus:     identifyStatus,
		IdentifyDetail:     identifyDetail,
		OrganizeDone:       true,
		OrganizeDetail:     orgDetail,
		ScrapeStatus:       scrapeStatus,
		ScrapeDetail:       scrapeDetail,
		RefreshStatus:      refreshStatus,
		RefreshDetail:      refreshDetail,
		Summary:            out.Summary,
		LogLine:            out.Summary,
	})
	return out, nil
}

// handleSubPostIngest bridges subscription landings directly into the unified ingest pipeline
// and exposes them in the same post-job progress tracker as manual share-saves/offline jobs.
func (s *Server) handleSubPostIngest(ctx context.Context, req sub.PostIngestRequest) (sub.PostIngestResult, error) {
	workDir := normalizeVirtualDir(req.WorkDir)
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = "订阅自动入库"
	}
	jobID := ""
	if s.DB != nil {
		if rec, err := s.DB.CreateCloudOfflinePostJob(store.CloudOfflinePostJob{
			StorageID:    req.StorageID,
			RemoteTaskID: "share_save",
			Title:        title,
			TargetDir:    workDir,
			AutoOrganize: true,
			AutoScrape:   true,
			Status:       "organizing",
			Progress:     25,
		}); err == nil {
			jobID = rec.ID
		}
	}
	if jobID == "" {
		jobID = fmt.Sprintf("subp_%s", ingestShortHex(5))
	}
	s.initCloudPostTracker(CloudPostProgress{
		ID:          jobID,
		Kind:        "share_save",
		Origin:      "subscription",
		StorageID:   req.StorageID,
		StorageName: s.storageNameByID(req.StorageID),
		Title:       title,
		TargetDir:   workDir,
		ScopeDir:    workDir,
		Status:      "identifying",
		Stage:       "订阅已落盘，正在识别片名与分类",
		Progress:    25,
		SavedCount:  len(req.LandedPaths),
		Steps: []CloudPostStep{
			{Key: "transfer", Label: "订阅入盘", Status: "done", Detail: fmt.Sprintf("已落盘 %d 项", len(req.LandedPaths))},
			{Key: "identify", Label: "识别片名与分类", Status: "active", Detail: "准备中"},
			{Key: "organize", Label: "归档并重命名", Status: "pending"},
			{Key: "scrape", Label: "元数据刮削", Status: "pending"},
			{Key: "refresh", Label: "刷新媒体库", Status: "pending"},
		},
		Logs: []string{fmt.Sprintf("订阅《%s》已落盘 %d 项至 %s", title, len(req.LandedPaths), workDir)},
	})

	sum, err := s.RunUnifiedIngest(ctx, CloudLandingRequest{
		StorageID:         req.StorageID,
		TargetDir:         req.WorkDir,
		TitleHint:         req.Title,
		PreScopedDir:      !s.isGenericLibraryRootDir(req.WorkDir),
		AutoArchive:       false,
		Origin:            "subscription",
		SourceKind:        req.SourceKind,
		ExplicitMediaType: req.MediaType,
		ExplicitTMDBID:    req.TMDBID,
		ExplicitSeason:    req.SeasonNum,
		LinkedPipelineID:  req.LinkedPipelineID,
		OnlyPaths:         req.LandedPaths,
		AutoOrganize:      true,
		AutoScrape:        true,
		OnProgress: func(ev CloudPostProgressEvent) {
			s.applyPostProgressEvent(jobID, ev)
		},
	})
	if err != nil {
		errMsg := store.SanitizeURLSecrets(err.Error())
		s.updateCloudPostTracker(jobID, func(p *CloudPostProgress) {
			p.Status = "failed"
			p.Stage = "订阅入库后处理失败"
			p.Error = errMsg
			for i := range p.Steps {
				if p.Steps[i].Status == "active" {
					p.Steps[i].Status = "error"
					p.Steps[i].Detail = "失败"
				}
			}
			appendPostLog(p, "失败："+errMsg)
		})
		if s.DB != nil {
			_ = s.DB.UpdateCloudOfflinePostJob(jobID, "failed", 100, errMsg, "")
		}
	} else if s.DB != nil {
		_ = s.DB.UpdateCloudOfflinePostJob(jobID, "completed", 100, "", sum.Summary)
	}
	return sub.PostIngestResult{
		FinalScopeDir: sum.FinalDir,
		PathRemap:     sum.PathRemap,
		PostJobID:     jobID,
		Summary:       sum.Summary,
	}, err
}
