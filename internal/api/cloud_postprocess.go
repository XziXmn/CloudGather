package api

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"path"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/XziXmn/CloudGather/v2/internal/engine"
	"github.com/XziXmn/CloudGather/v2/internal/notify"
	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
	"github.com/XziXmn/CloudGather/v2/internal/sub"
)

const (
	defaultCloudShareDir    = "/分享"
	maxCloudPostTrackers    = 200
	maxCloudPostLogs        = 16
	cloudPostRefreshMinWait = 2 * time.Second
)

// CloudPostStep represents one step inside a tracked cloud share-save or offline post-process dialog.
type CloudPostStep struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	Status string `json:"status"` // pending|active|done|skipped|error
	Detail string `json:"detail,omitempty"`
}

// CloudPostProgress holds live UI progress for one share-save or offline organize+scrape workflow.
type CloudPostProgress struct {
	ID                 string          `json:"id"`
	Kind               string          `json:"kind"` // share_save|offline
	StorageID          string          `json:"storageId"`
	StorageName        string          `json:"storageName,omitempty"`
	Title              string          `json:"title"`
	TargetDir          string          `json:"targetDir"`
	ScopeDir           string          `json:"scopeDir,omitempty"`
	Status             string          `json:"status"` // pending|downloading|saving|organizing|scraping|completed|failed
	Stage              string          `json:"stage"`
	Progress           int             `json:"progress"`
	DownloadProgress   int             `json:"downloadProgress,omitempty"`
	SavedCount         int             `json:"savedCount,omitempty"`
	MovedCount         int             `json:"movedCount,omitempty"`
	RenamedCount       int             `json:"renamedCount,omitempty"`
	ScrapedCount       int             `json:"scrapedCount,omitempty"`
	TriggeredPipelines []string        `json:"triggeredPipelines,omitempty"`
	Steps              []CloudPostStep `json:"steps"`
	Logs               []string        `json:"logs,omitempty"`
	Summary            string          `json:"summary,omitempty"`
	Error              string          `json:"error,omitempty"`
	CreatedAt          string          `json:"createdAt"`
	UpdatedAt          string          `json:"updatedAt"`
}

// CloudPostProgressEvent reports intermediate progress from runCloudPostProcess.
type CloudPostProgressEvent struct {
	Phase              string // organizing|scraping|done
	Stage              string
	Progress           int
	ScopeDir           string
	MovedCount         int
	RenamedCount       int
	ScrapedCount       int
	TriggeredPipelines []string
	LogLine            string
	OrganizeDone       bool
	OrganizeDetail     string
	ScrapeStatus       string // active|done|skipped|error
	ScrapeDetail       string
	Summary            string
}

// CloudLandingRequest describes a newly landed cloud batch (share save or completed offline job).
type CloudLandingRequest struct {
	StorageID    string
	TargetDir    string
	TitleHint    string
	PreSnapshot  []string
	PreScopedDir bool
	SourceKind   string // share_save | rapid_import | offline_done
	AutoOrganize bool
	AutoScrape   bool
	OnProgress   func(CloudPostProgressEvent)
}

// CloudPostProcessSummary summarizes what automated organize/scrape performed.
type CloudPostProcessSummary struct {
	ScopeDir           string   `json:"scopeDir"`
	MovedCount         int      `json:"movedCount"`
	RenamedCount       int      `json:"renamedCount"`
	ScrapedCount       int      `json:"scrapedCount"`
	TriggeredPipelines []string `json:"triggeredPipelines,omitempty"`
	Summary            string   `json:"summary"`
}

func normalizeVirtualDir(raw string) string {
	cleaned := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	if cleaned == "" {
		return "/"
	}
	p := path.Clean("/" + strings.TrimPrefix(cleaned, "/"))
	if p == "." || p == "" {
		return "/"
	}
	return p
}

// resolveManualCloudDstDir defaults empty or root paths to "/分享" so manual saves/offline
// never scatter loose media files into the cloud drive root.
func resolveManualCloudDstDir(raw string) string {
	norm := normalizeVirtualDir(raw)
	if norm == "/" {
		return defaultCloudShareDir
	}
	return norm
}

func cleanChildName(raw string) string {
	return strings.TrimSpace(path.Base(strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")))
}

func sanitizeDirSegment(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	repl := strings.NewReplacer(
		"/", " ", "\\", " ", ":", "：", "*", " ", "?", " ", "\"", "", "<", " ", ">", " ", "|", " ",
	)
	s = repl.Replace(s)
	s = strings.Join(strings.Fields(s), " ")
	s = strings.Trim(s, ". ")
	rs := []rune(s)
	if len(rs) > 100 {
		s = strings.TrimSpace(string(rs[:100]))
	}
	if s == "." || s == ".." {
		return ""
	}
	return s
}

func cloneCloudPostProgress(p *CloudPostProgress) *CloudPostProgress {
	if p == nil {
		return nil
	}
	cp := *p
	if p.Steps != nil {
		cp.Steps = make([]CloudPostStep, len(p.Steps))
		copy(cp.Steps, p.Steps)
	}
	if p.Logs != nil {
		cp.Logs = make([]string, len(p.Logs))
		copy(cp.Logs, p.Logs)
	}
	if p.TriggeredPipelines != nil {
		cp.TriggeredPipelines = make([]string, len(p.TriggeredPipelines))
		copy(cp.TriggeredPipelines, p.TriggeredPipelines)
	}
	return &cp
}

func setStepState(steps []CloudPostStep, key, status, detail string) {
	for i := range steps {
		if steps[i].Key == key {
			steps[i].Status = status
			if detail != "" {
				steps[i].Detail = detail
			}
			return
		}
	}
}

func appendPostLog(p *CloudPostProgress, line string) {
	line = strings.TrimSpace(line)
	if line == "" || p == nil {
		return
	}
	if len(p.Logs) > 0 && p.Logs[len(p.Logs)-1] == line {
		return
	}
	p.Logs = append(p.Logs, line)
	if len(p.Logs) > maxCloudPostLogs {
		p.Logs = p.Logs[len(p.Logs)-maxCloudPostLogs:]
	}
}

func isTerminalPostStatus(status string) bool {
	return status == "completed" || status == "failed"
}

func (s *Server) initCloudPostTracker(p CloudPostProgress) {
	now := time.Now().UTC().Format(time.RFC3339)
	if p.CreatedAt == "" {
		p.CreatedAt = now
	}
	p.UpdatedAt = now
	s.postTrackMu.Lock()
	defer s.postTrackMu.Unlock()
	if s.postTrackers == nil {
		s.postTrackers = make(map[string]*CloudPostProgress)
	}
	if s.postRefreshAt == nil {
		s.postRefreshAt = make(map[string]time.Time)
	}
	if _, exists := s.postTrackers[p.ID]; !exists {
		s.postTrackOrder = append(s.postTrackOrder, p.ID)
	}
	s.postTrackers[p.ID] = cloneCloudPostProgress(&p)
	// Evict oldest terminal entries once over capacity.
	for len(s.postTrackOrder) > maxCloudPostTrackers {
		evicted := false
		for i, id := range s.postTrackOrder {
			cur := s.postTrackers[id]
			if cur == nil || isTerminalPostStatus(cur.Status) {
				delete(s.postTrackers, id)
				delete(s.postRefreshAt, id)
				s.postTrackOrder = append(s.postTrackOrder[:i], s.postTrackOrder[i+1:]...)
				evicted = true
				break
			}
		}
		if !evicted {
			oldest := s.postTrackOrder[0]
			s.postTrackOrder = s.postTrackOrder[1:]
			delete(s.postTrackers, oldest)
			delete(s.postRefreshAt, oldest)
		}
	}
}

func (s *Server) updateCloudPostTracker(jobID string, fn func(*CloudPostProgress)) {
	if jobID == "" || fn == nil {
		return
	}
	s.postTrackMu.Lock()
	defer s.postTrackMu.Unlock()
	cur, ok := s.postTrackers[jobID]
	if !ok || cur == nil {
		return
	}
	fn(cur)
	cur.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
}

func (s *Server) storageNameByID(storageID string) string {
	if s.DB == nil || storageID == "" {
		return ""
	}
	if st, err := s.DB.GetStorage(storageID, false); err == nil {
		return st.Name
	}
	return ""
}

func buildCloudPostProgressFromDB(job store.CloudOfflinePostJob, storageName string) CloudPostProgress {
	kind := "offline"
	firstKey, firstLabel := "download", "云盘离线下载"
	if job.RemoteTaskID == "share_save" {
		kind = "share_save"
		firstKey, firstLabel = "transfer", "转存至网盘"
	}
	steps := []CloudPostStep{
		{Key: firstKey, Label: firstLabel, Status: "pending"},
		{Key: "organize", Label: "归档并重命名", Status: "pending"},
		{Key: "scrape", Label: "元数据刮削", Status: "pending"},
	}
	if !job.AutoOrganize {
		setStepState(steps, "organize", "skipped", "未开启")
	}
	if !job.AutoScrape {
		setStepState(steps, "scrape", "skipped", "未开启")
	}

	status := job.Status
	stage := "等待处理"
	progress := job.Progress
	dlPct := 0
	switch job.Status {
	case "pending":
		if kind == "offline" {
			status = "downloading"
			stage = "等待云盘离线下载"
			setStepState(steps, firstKey, "active", "排队中")
			if progress < 5 {
				progress = 5
			}
		} else {
			status = "organizing"
			stage = "等待整理刮削"
			setStepState(steps, firstKey, "done", "已转存")
			if job.AutoOrganize {
				setStepState(steps, "organize", "active", "处理中")
			}
			if progress < 25 {
				progress = 25
			}
		}
	case "running":
		status = "downloading"
		dlPct = job.Progress
		if dlPct < 0 {
			dlPct = 0
		} else if dlPct > 100 {
			dlPct = 100
		}
		stage = fmt.Sprintf("正在离线下载 (%d%%)", dlPct)
		setStepState(steps, firstKey, "active", fmt.Sprintf("%d%%", dlPct))
		progress = 5 + int(float64(dlPct)*0.65)
	case "organizing":
		stage = "正在整理与刮削"
		dlPct = 100
		setStepState(steps, firstKey, "done", "已完成")
		if job.AutoOrganize {
			setStepState(steps, "organize", "active", "整理中")
		}
		if progress < 75 {
			progress = 75
		}
	case "completed":
		stage = "已完成整理与刮削"
		dlPct = 100
		progress = 100
		setStepState(steps, firstKey, "done", "已完成")
		if job.AutoOrganize {
			setStepState(steps, "organize", "done", "已完成")
		}
		if job.AutoScrape {
			setStepState(steps, "scrape", "done", "已完成")
		}
	case "failed":
		stage = "处理失败"
		setStepState(steps, firstKey, "error", "失败")
	}

	return CloudPostProgress{
		ID:               job.ID,
		Kind:             kind,
		StorageID:        job.StorageID,
		StorageName:      storageName,
		Title:            job.Title,
		TargetDir:        normalizeVirtualDir(job.TargetDir),
		Status:           status,
		Stage:            stage,
		Progress:         progress,
		DownloadProgress: dlPct,
		Steps:            steps,
		Summary:          job.ResultSummary,
		Error:            job.LastError,
		CreatedAt:        job.CreatedAt,
		UpdatedAt:        job.UpdatedAt,
	}
}

func (s *Server) getCloudPostProgress(storageID, jobID string) (*CloudPostProgress, error) {
	s.postTrackMu.RLock()
	cur, ok := s.postTrackers[jobID]
	var cp *CloudPostProgress
	if ok && cur != nil {
		cp = cloneCloudPostProgress(cur)
	}
	s.postTrackMu.RUnlock()
	if cp != nil {
		if storageID != "" && cp.StorageID != storageID {
			return nil, fmt.Errorf("未找到任务")
		}
		return cp, nil
	}
	if s.DB == nil {
		return nil, fmt.Errorf("未找到任务")
	}
	job, err := s.DB.GetCloudOfflinePostJob(jobID)
	if err != nil {
		return nil, err
	}
	if storageID != "" && job.StorageID != storageID {
		return nil, fmt.Errorf("未找到任务")
	}
	built := buildCloudPostProgressFromDB(job, s.storageNameByID(job.StorageID))
	return &built, nil
}

func (s *Server) snapshotDirChildNames(ctx context.Context, drv storage.Driver, dir string) []string {
	if drv == nil {
		return nil
	}
	entries, err := drv.List(ctx, normalizeVirtualDir(dir))
	if err != nil || len(entries) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(entries))
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		name := cleanChildName(e.Name)
		if name == "" || name == "." || name == ".." || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

var (
	reHintBookTitle = regexp.MustCompile(`《([^》]{1,80})》`)
	reHintYearParen = regexp.MustCompile(`[（(\[【]\s*((?:19|20)\d{2})\s*[）)\]】]`)
	reHintYearAny   = regexp.MustCompile(`(?:^|[^0-9])((?:19|20)\d{2})(?:$|[^0-9])`)
	reHintBrackets  = regexp.MustCompile(`【[^】]*】`)
	reHintUpdateTag = regexp.MustCompile(`(?i)(?:更新?至|更至|首更|全)\s*(?:第|S\d{1,2}E|E[Pp]?)?\s*\d{1,4}(?:[-.~至到]\d{1,4})?\s*[集期话話部季]?`)
	reHintSeasonCN  = regexp.MustCompile(`(?i)\s*(?:第\s*[一二三四五六七八九十两\d]+\s*[季部]|S0*\d{1,2})\s*$`)
	reHintNoiseTail = regexp.MustCompile(`(?i)\s*(?:4k|2160p|1080[pi]|720p|60fps|120fps|web-?dl|webrip|remux|hdr\d*\+?|sdr|dv|hevc|h\.?26[45]|aac|ddp|atmos|中字|简中|繁中|国语|粤语|双语|双字|内嵌|内封|外挂|无水印|超高清|高码|附前\d+季).*$`)
)

func stripDecorativeRunes(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsSpace(r) {
			b.WriteRune(r)
			continue
		}
		switch r {
		case '(', ')', '（', '）', '[', ']', '【', '】', '《', '》', '-', '_', '.', '·', ':', '：', '!', '！', '?', '？', '/', '&', '+', ',':
			b.WriteRune(r)
		default:
			b.WriteByte(' ')
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

func isPromoBracketContent(inner string) bool {
	low := strings.ToLower(strings.TrimSpace(inner))
	if low == "" {
		return true
	}
	for _, tok := range []string{
		"更新", "更至", "首更", "全", "4k", "2160", "1080", "720", "fps", "hdr", "sdr",
		"中字", "字幕", "简中", "繁中", "国语", "粤语", "双语", "无水印", "超高清", "高码",
		"类型", "附前", "附", "完结", "连载", "web", "remux", "bluray", "蓝光", "原盘",
	} {
		if strings.Contains(low, tok) {
			return true
		}
	}
	return false
}

// extractCleanTitleAndYearFromHint pulls a clean show/movie title and optional year
// from noisy resource-site titles such as "👑【更新至12.26集】【喜人奇妙夜 第三季（2026）】【4K】".
func extractCleanTitleAndYearFromHint(titleHint string) (string, string) {
	raw := strings.TrimSpace(titleHint)
	if raw == "" {
		return "", ""
	}
	year := ""
	if m := reHintYearParen.FindStringSubmatch(raw); len(m) == 2 {
		year = m[1]
	} else if m := reHintYearAny.FindStringSubmatch(raw); len(m) == 2 {
		year = m[1]
	}

	if m := reHintBookTitle.FindStringSubmatch(raw); len(m) == 2 {
		t := strings.TrimSpace(stripDecorativeRunes(m[1]))
		t = strings.TrimSpace(reHintYearParen.ReplaceAllString(t, ""))
		if t != "" {
			return t, year
		}
	}

	// Prefer the first non-promo 【...】 segment when sites wrap the title in brackets.
	for _, seg := range reHintBrackets.FindAllString(raw, -1) {
		inner := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(seg, "【"), "】"))
		if isPromoBracketContent(inner) {
			continue
		}
		cleaned := stripDecorativeRunes(inner)
		cleaned = strings.TrimSpace(reHintYearParen.ReplaceAllString(cleaned, ""))
		cleaned = strings.TrimSpace(reHintNoiseTail.ReplaceAllString(cleaned, ""))
		if cleaned != "" {
			return strings.Trim(cleaned, " -_.·:："), year
		}
	}

	cleaned := stripDecorativeRunes(raw)
	cleaned = reHintBrackets.ReplaceAllString(cleaned, " ")
	cleaned = reHintUpdateTag.ReplaceAllString(cleaned, " ")
	cleaned = reHintYearParen.ReplaceAllString(cleaned, " ")
	cleaned = reHintNoiseTail.ReplaceAllString(cleaned, " ")
	cleaned = strings.TrimSpace(strings.Join(strings.Fields(cleaned), " "))
	if cleaned == "" {
		return "", year
	}
	info := engine.ParseMediaInfoFull(cleaned)
	t := strings.TrimSpace(info.Title)
	if year == "" {
		year = strings.TrimSpace(info.Year)
	}
	if t == "" {
		t = cleaned
	}
	return strings.Trim(t, " -_.·:："), year
}

// deriveOrganizeTitleYear strongly prefers the resource titleHint over individual episode filenames
// so episode subtitles (e.g. "毕业派对：...") never become the folder or series name.
func deriveOrganizeTitleYear(titleHint, fallbackFileName string) (string, string) {
	if t, y := extractCleanTitleAndYearFromHint(titleHint); t != "" {
		return t, y
	}
	source := strings.TrimSpace(fallbackFileName)
	if source == "" {
		return "", ""
	}
	info := engine.ParseMediaInfoFull(source)
	title := strings.TrimSpace(info.Title)
	year := strings.TrimSpace(info.Year)
	if title == "" {
		ext := path.Ext(source)
		title = strings.TrimSuffix(source, ext)
	}
	return strings.TrimSpace(title), year
}

func deriveOrganizeFolderName(titleHint string, firstVideoName string) string {
	title, year := deriveOrganizeTitleYear(titleHint, firstVideoName)
	safeTitle := sanitizeDirSegment(title)
	if safeTitle == "" {
		return ""
	}
	if year != "" && !strings.Contains(safeTitle, year) {
		return fmt.Sprintf("%s (%s)", safeTitle, year)
	}
	return safeTitle
}

func isMediaOrSubForOrganize(name string) bool {
	if sub.IsVideoFileName(name) {
		return true
	}
	ext := strings.ToLower(path.Ext(strings.TrimSpace(name)))
	return quickSaveSubtitleExts[ext]
}

func (s *Server) pipelineHasScrapeStep(p store.Pipeline) bool {
	if p.Workflow != nil {
		for _, n := range p.Workflow.Nodes {
			if n.Enabled && n.Type == "metadata_scrape" {
				return true
			}
		}
	}
	for _, st := range p.Steps {
		if st == "scrape" || st == "metadata_scrape" {
			return true
		}
	}
	for _, m := range p.Modules {
		if m.Enabled && m.Type == "metadata_scrape" {
			return true
		}
	}
	return false
}

func (s *Server) computePipelineSubpathForLanding(p store.Pipeline, scopeDir string) (string, bool) {
	src := normalizeVirtualDir(p.SrcPath)
	dst := normalizeVirtualDir(scopeDir)
	if src == "/" {
		return strings.TrimPrefix(dst, "/"), true
	}
	if dst == src {
		return "", true
	}
	if strings.HasPrefix(dst, src+"/") {
		return strings.TrimPrefix(dst, src+"/"), true
	}
	return "", false
}

func (s *Server) runCloudPostProcess(ctx context.Context, req CloudLandingRequest) (CloudPostProcessSummary, error) {
	targetDir := normalizeVirtualDir(req.TargetDir)
	out := CloudPostProcessSummary{ScopeDir: targetDir}
	if !req.AutoOrganize && !req.AutoScrape {
		return out, nil
	}
	emit := func(ev CloudPostProgressEvent) {
		if req.OnProgress != nil {
			req.OnProgress(ev)
		}
	}
	orgStartPct, orgDonePct, scrapeStartPct := 35, 65, 72
	if req.SourceKind == "offline_done" {
		orgStartPct, orgDonePct, scrapeStartPct = 74, 86, 90
	}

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
	emit(CloudPostProgressEvent{
		Phase:    "organizing",
		Stage:    fmt.Sprintf("正在扫描「%s」中的新增文件", targetDir),
		Progress: orgStartPct,
		ScopeDir: targetDir,
		LogLine:  fmt.Sprintf("扫描目录：%s", targetDir),
	})
	entries, err := drv.List(ctx, targetDir)
	if err != nil {
		return out, err
	}
	preSet := make(map[string]bool, len(req.PreSnapshot))
	for _, name := range req.PreSnapshot {
		preSet[cleanChildName(name)] = true
	}
	var newEntries []storage.Entry
	if len(preSet) > 0 {
		for _, e := range entries {
			if !preSet[cleanChildName(e.Name)] {
				newEntries = append(newEntries, e)
			}
		}
	} else {
		newEntries = append(newEntries, entries...)
	}
	if len(newEntries) == 0 {
		emit(CloudPostProgressEvent{
			Phase:          "done",
			Stage:          "未发现新增媒体文件",
			Progress:       100,
			ScopeDir:       targetDir,
			OrganizeDone:   true,
			OrganizeDetail: "无新增文件",
			ScrapeStatus:   "skipped",
			ScrapeDetail:   "无新增文件",
			Summary:        fmt.Sprintf("已扫描「%s」（无新增文件）", targetDir),
		})
		out.Summary = fmt.Sprintf("已扫描「%s」（无新增文件）", targetDir)
		return out, nil
	}

	var newDirs []storage.Entry
	var newMediaFiles []storage.Entry
	for _, e := range newEntries {
		if e.IsDir {
			newDirs = append(newDirs, e)
		} else if isMediaOrSubForOrganize(e.Name) && !sub.IsJunkMediaName(e.Name) {
			newMediaFiles = append(newMediaFiles, e)
		}
	}

	scopeDir := targetDir
	if req.PreScopedDir {
		scopeDir = targetDir
	} else if len(newDirs) == 1 && len(newMediaFiles) == 0 {
		scopeDir = normalizeVirtualDir(newDirs[0].Path)
	} else if req.AutoOrganize && caps.CanWrite && (len(newMediaFiles) > 0 || len(newDirs) > 1) {
		firstHintName := ""
		for _, mf := range newMediaFiles {
			if sub.IsVideoFileName(mf.Name) {
				firstHintName = mf.Name
				break
			}
		}
		if firstHintName == "" && len(newMediaFiles) > 0 {
			firstHintName = newMediaFiles[0].Name
		}
		if firstHintName == "" && len(newDirs) > 0 {
			firstHintName = newDirs[0].Name
		}
		if folder := deriveOrganizeFolderName(req.TitleHint, firstHintName); folder != "" {
			destDir := normalizeVirtualDir(path.Join(targetDir, folder))
			_ = drv.Mkdir(ctx, destDir)
			existingDest := make(map[string]bool)
			if destItems, derr := drv.List(ctx, destDir); derr == nil {
				for _, di := range destItems {
					existingDest[strings.ToLower(cleanChildName(di.Name))] = true
				}
			}
			for _, mf := range newMediaFiles {
				if existingDest[strings.ToLower(cleanChildName(mf.Name))] {
					continue
				}
				srcPath := normalizeVirtualDir(mf.Path)
				if merr := drv.Move(ctx, srcPath, destDir); merr == nil {
					out.MovedCount++
				} else {
					log.Printf("[postprocess] move skipped (%s -> %s): %v", srcPath, destDir, merr)
				}
			}
			if len(newMediaFiles) == 0 && len(newDirs) > 1 {
				for _, nd := range newDirs {
					srcPath := normalizeVirtualDir(nd.Path)
					if srcPath == destDir || existingDest[strings.ToLower(cleanChildName(nd.Name))] {
						continue
					}
					if merr := drv.Move(ctx, srcPath, destDir); merr == nil {
						out.MovedCount++
					}
				}
			}
			if out.MovedCount > 0 || (firstHintName != "" && existingDest[strings.ToLower(cleanChildName(firstHintName))]) {
				scopeDir = destDir
			}
		}
	}
	out.ScopeDir = scopeDir
	if out.MovedCount > 0 {
		emit(CloudPostProgressEvent{
			Phase:      "organizing",
			Stage:      fmt.Sprintf("已归档 %d 项至「%s」，准备标准化命名", out.MovedCount, scopeDir),
			Progress:   orgStartPct + 14,
			ScopeDir:   scopeDir,
			MovedCount: out.MovedCount,
			LogLine:    fmt.Sprintf("已归档 %d 项至 %s", out.MovedCount, scopeDir),
		})
	}

	// Standardized rename inside the dedicated scope directory and its immediate season subdirs.
	// Never rename unrelated files in targetDir when not pre-scoped; never rename extras without episode numbers.
	canRenameInScope := req.AutoOrganize && caps.CanWrite && (req.PreScopedDir || scopeDir != targetDir)
	if canRenameInScope {
		pickedTitle, pickedYear := deriveOrganizeTitleYear(req.TitleHint, "")
		// Keep base show title free of trailing season marker when renaming multi-season packs.
		pickedTitleBase := strings.TrimSpace(reHintSeasonCN.ReplaceAllString(pickedTitle, ""))
		if pickedTitleBase == "" {
			pickedTitleBase = pickedTitle
		}
		renameOneDir := func(dir string) {
			scopeEntries, serr := drv.List(ctx, dir)
			if serr != nil || len(scopeEntries) == 0 {
				return
			}
			videoCount := 0
			for _, se := range scopeEntries {
				if !se.IsDir && sub.IsVideoFileName(se.Name) && !sub.IsJunkMediaName(se.Name) {
					videoCount++
				}
			}
			rreq := engine.RenameRequest{
				StorageID:   req.StorageID,
				DirPath:     dir,
				Mode:        "meta",
				PickedTitle: pickedTitleBase,
				PickedYear:  pickedYear,
			}
			for _, se := range scopeEntries {
				if se.IsDir || !isMediaOrSubForOrganize(se.Name) || sub.IsJunkMediaName(se.Name) {
					continue
				}
				// Skip ambiguous extras/bonus clips without episode numbers in multi-video folders.
				if videoCount > 1 {
					info := engine.ParseMediaInfoWithDir(normalizeVirtualDir(se.Path), dir)
					if info.Episode <= 0 {
						continue
					}
				}
				rreq.Files = append(rreq.Files, struct {
					ID   string `json:"id"`
					Name string `json:"name"`
					Path string `json:"path"`
				}{
					ID:   se.FileID,
					Name: se.Name,
					Path: normalizeVirtualDir(se.Path),
				})
				if len(rreq.Files) >= 200 {
					break
				}
			}
			if len(rreq.Files) > 0 {
				s.enrichRenameEpisodeTitles(ctx, &rreq)
				preview := engine.ComputeRenamePreview(rreq)
				for _, row := range preview {
					if row.Conflict || row.OldName == "" || row.NewName == "" || row.OldName == row.NewName {
						continue
					}
					if rerr := drv.Rename(ctx, normalizeVirtualDir(row.Path), row.NewName); rerr == nil {
						out.RenamedCount++
					} else {
						log.Printf("[postprocess] rename skipped (%s -> %s): %v", row.Path, row.NewName, rerr)
					}
				}
			}
		}
		renameOneDir(scopeDir)
		if topItems, terr := drv.List(ctx, scopeDir); terr == nil {
			for _, ti := range topItems {
				if ti.IsDir {
					renameOneDir(normalizeVirtualDir(ti.Path))
				}
			}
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
		Stage:          "正在检查工作流与执行元数据刮削",
		Progress:       orgDonePct,
		ScopeDir:       scopeDir,
		MovedCount:     out.MovedCount,
		RenamedCount:   out.RenamedCount,
		OrganizeDone:   true,
		OrganizeDetail: orgDetail,
		ScrapeStatus:   "active",
		ScrapeDetail:   "准备中",
		LogLine:        fmt.Sprintf("整理完成：%s", orgDetail),
	})

	// Trigger matching enabled pipelines covering this cloud storage/path.
	coveredByScrapePipeline := false
	if s.Runner != nil {
		if pls, perr := s.DB.ListPipelines(); perr == nil {
			for _, pl := range pls {
				if !pl.Enabled || pl.SrcStorage != req.StorageID {
					continue
				}
				subpath, ok := s.computePipelineSubpathForLanding(pl, scopeDir)
				if !ok {
					continue
				}
				if s.pipelineHasScrapeStep(pl) {
					coveredByScrapePipeline = true
				}
				pid, pname := pl.ID, pl.Name
				out.TriggeredPipelines = append(out.TriggeredPipelines, pname)
				s.startPostProcTask(func(bgCtx context.Context) {
					if _, rerr := s.Runner.Run(bgCtx, pid, "cloud_postprocess", subpath, false, false); rerr != nil {
						log.Printf("[postprocess] pipeline cascade warning (%s): %v", pid, rerr)
					}
				})
			}
		}
	}

	scrapeStatus := "skipped"
	scrapeDetail := "未开启"
	if len(out.TriggeredPipelines) > 0 && coveredByScrapePipeline {
		scrapeStatus = "done"
		scrapeDetail = fmt.Sprintf("已联动 %s", strings.Join(out.TriggeredPipelines, "、"))
		emit(CloudPostProgressEvent{
			Phase:              "scraping",
			Stage:              "已联动关联工作流执行刮削",
			Progress:           scrapeStartPct + 16,
			ScopeDir:           scopeDir,
			TriggeredPipelines: out.TriggeredPipelines,
			ScrapeStatus:       "done",
			ScrapeDetail:       scrapeDetail,
			LogLine:            scrapeDetail,
		})
	} else if req.AutoScrape && caps.CanWrite && (req.PreScopedDir || scopeDir != targetDir) {
		scrapeEnabled := false
		scrapeCfg := map[string]any{}
		if plugs, perr := s.DB.ListPlugins(); perr == nil {
			for _, pl := range plugs {
				if pl.ID == "ext_scrape" {
					scrapeEnabled = pl.Enabled
					if pl.Config != nil {
						scrapeCfg = pl.Config
					}
					break
				}
			}
		}
		if scrapeEnabled {
			emit(CloudPostProgressEvent{
				Phase:        "scraping",
				Stage:        "正在刮削海报与 NFO 元数据",
				Progress:     scrapeStartPct,
				ScopeDir:     scopeDir,
				ScrapeStatus: "active",
				ScrapeDetail: "刮削中",
				LogLine:      "开始刮削元数据...",
			})
			sys, _ := s.DB.GetSystemSettings()
			firstWarn := ""
			parentDir := normalizeVirtualDir(path.Dir(scopeDir))
			okCnt, skipCnt, failCnt := engine.RunMetadataScrapeScoped(ctx, s.DB, drv, scopeDir, parentDir, drv, parentDir, sys, scrapeCfg, store.FilterOptions{}, engine.ResolvedPlugin{}, func(level, msg string) {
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
					Progress:     scrapeStartPct + 12,
					ScopeDir:     scopeDir,
					ScrapeStatus: "active",
					ScrapeDetail: "刮削中",
					LogLine:      trimmed,
				})
			})
			out.ScrapedCount = okCnt
			scrapeStatus = "done"
			if okCnt > 0 {
				scrapeDetail = fmt.Sprintf("已刮削 %d 部", okCnt)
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
			if failCnt > 0 {
				log.Printf("[postprocess] cloud scrape finished with %d failures in %s", failCnt, scopeDir)
			}
		} else {
			scrapeDetail = "刮削插件未启用"
		}
	} else if req.AutoScrape && !req.PreScopedDir && scopeDir == targetDir {
		scrapeDetail = "未生成独立目录，已跳过原地刮削"
	}

	s.invalidateFSListCache(req.StorageID)

	var parts []string
	if out.MovedCount > 0 {
		parts = append(parts, fmt.Sprintf("归档 %d 个文件", out.MovedCount))
	}
	if out.RenamedCount > 0 {
		parts = append(parts, fmt.Sprintf("重命名 %d 项", out.RenamedCount))
	}
	if out.ScrapedCount > 0 {
		parts = append(parts, fmt.Sprintf("刮削 %d 部", out.ScrapedCount))
	}
	if len(out.TriggeredPipelines) > 0 {
		parts = append(parts, fmt.Sprintf("联动工作流「%s」", strings.Join(out.TriggeredPipelines, "、")))
	}
	if len(parts) == 0 {
		out.Summary = fmt.Sprintf("已扫描「%s」", scopeDir)
	} else {
		out.Summary = fmt.Sprintf("%s（%s）", strings.Join(parts, " · "), scopeDir)
	}
	label := "网盘转存后处理"
	if req.SourceKind == "offline_done" {
		label = "离线完成后处理"
	} else if req.SourceKind == "rapid_import" {
		label = "秒传后处理"
	}
	_, _ = s.DB.AppendLog("", "cloud_postprocess", label, "info", out.Summary)

	emit(CloudPostProgressEvent{
		Phase:              "done",
		Stage:              "已完成整理与刮削",
		Progress:           100,
		ScopeDir:           scopeDir,
		MovedCount:         out.MovedCount,
		RenamedCount:       out.RenamedCount,
		ScrapedCount:       out.ScrapedCount,
		TriggeredPipelines: out.TriggeredPipelines,
		OrganizeDone:       true,
		OrganizeDetail:     orgDetail,
		ScrapeStatus:       scrapeStatus,
		ScrapeDetail:       scrapeDetail,
		Summary:            out.Summary,
		LogLine:            out.Summary,
	})
	return out, nil
}

func (s *Server) startPostProcTask(fn func(context.Context)) {
	select {
	case <-s.shutdownCh:
		return
	default:
	}
	s.postProcWG.Add(1)
	go func() {
		defer s.postProcWG.Done()
		ctx, cancel := s.withShutdownCtx(context.Background())
		defer cancel()
		runCtx, rcancel := context.WithTimeout(ctx, 5*time.Minute)
		defer rcancel()
		fn(runCtx)
	}()
}

func (s *Server) applyPostProgressEvent(jobID string, ev CloudPostProgressEvent) {
	s.updateCloudPostTracker(jobID, func(p *CloudPostProgress) {
		if ev.ScopeDir != "" {
			p.ScopeDir = ev.ScopeDir
		}
		if ev.Progress > p.Progress {
			p.Progress = ev.Progress
		}
		if ev.Stage != "" {
			p.Stage = ev.Stage
		}
		if ev.MovedCount > 0 {
			p.MovedCount = ev.MovedCount
		}
		if ev.RenamedCount > 0 {
			p.RenamedCount = ev.RenamedCount
		}
		if ev.ScrapedCount > 0 {
			p.ScrapedCount = ev.ScrapedCount
		}
		if len(ev.TriggeredPipelines) > 0 {
			p.TriggeredPipelines = append([]string(nil), ev.TriggeredPipelines...)
		}
		if ev.OrganizeDone {
			setStepState(p.Steps, "organize", "done", ev.OrganizeDetail)
		} else if ev.Phase == "organizing" {
			setStepState(p.Steps, "organize", "active", "处理中")
		}
		if ev.ScrapeStatus != "" {
			setStepState(p.Steps, "scrape", ev.ScrapeStatus, ev.ScrapeDetail)
		}
		if ev.Phase == "done" {
			p.Status = "completed"
			p.Progress = 100
			p.Summary = ev.Summary
		} else if ev.Phase == "scraping" {
			p.Status = "scraping"
		} else if ev.Phase == "organizing" {
			p.Status = "organizing"
		}
		if ev.LogLine != "" {
			appendPostLog(p, ev.LogLine)
		}
	})
}

func (s *Server) startTrackedSharePostProcess(req CloudLandingRequest, savedCount int) string {
	targetDir := normalizeVirtualDir(req.TargetDir)
	title := strings.TrimSpace(req.TitleHint)
	if title == "" {
		title = "分享转存资源"
	}
	jobID := ""
	if s.DB != nil {
		if rec, err := s.DB.CreateCloudOfflinePostJob(store.CloudOfflinePostJob{
			StorageID:    req.StorageID,
			RemoteTaskID: "share_save",
			Title:        title,
			TargetDir:    targetDir,
			PreFiles:     req.PreSnapshot,
			AutoOrganize: req.AutoOrganize,
			AutoScrape:   req.AutoScrape,
			Status:       "organizing",
			Progress:     25,
		}); err == nil {
			jobID = rec.ID
		}
	}
	if jobID == "" {
		jobID = fmt.Sprintf("sp_%d", time.Now().UnixNano())
	}
	steps := []CloudPostStep{
		{Key: "transfer", Label: "转存至网盘", Status: "done", Detail: fmt.Sprintf("已转存 %d 项", savedCount)},
		{Key: "organize", Label: "归档并重命名", Status: "active", Detail: "等待扫描"},
		{Key: "scrape", Label: "元数据刮削", Status: "pending"},
	}
	if !req.AutoOrganize {
		setStepState(steps, "organize", "skipped", "未开启")
	}
	if !req.AutoScrape {
		setStepState(steps, "scrape", "skipped", "未开启")
	}
	s.initCloudPostTracker(CloudPostProgress{
		ID:          jobID,
		Kind:        "share_save",
		StorageID:   req.StorageID,
		StorageName: s.storageNameByID(req.StorageID),
		Title:       title,
		TargetDir:   targetDir,
		ScopeDir:    targetDir,
		Status:      "organizing",
		Stage:       fmt.Sprintf("已转存 %d 项至「%s」，正在整理", savedCount, targetDir),
		Progress:    25,
		SavedCount:  savedCount,
		Steps:       steps,
		Logs:        []string{fmt.Sprintf("已转存 %d 项至 %s", savedCount, targetDir)},
	})
	req.OnProgress = func(ev CloudPostProgressEvent) {
		s.applyPostProgressEvent(jobID, ev)
	}
	s.startPostProcTask(func(bgCtx context.Context) {
		sum, err := s.runCloudPostProcess(bgCtx, req)
		if err != nil {
			errMsg := store.SanitizeURLSecrets(err.Error())
			log.Printf("[postprocess] share async error (%s %s): %v", req.StorageID, targetDir, err)
			s.updateCloudPostTracker(jobID, func(p *CloudPostProgress) {
				p.Status = "failed"
				p.Stage = "整理或刮削失败"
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
				_, _ = s.DB.AppendLog("", "cloud_postprocess", "网盘自动整理刮削", "warn", fmt.Sprintf("后处理失败（%s）：%s", targetDir, errMsg))
			}
			return
		}
		if s.DB != nil {
			_ = s.DB.UpdateCloudOfflinePostJob(jobID, "completed", 100, "", sum.Summary)
		}
	})
	return jobID
}

func (s *Server) triggerCloudPostProcessAsync(req CloudLandingRequest) {
	s.startPostProcTask(func(bgCtx context.Context) {
		if _, err := s.runCloudPostProcess(bgCtx, req); err != nil {
			log.Printf("[postprocess] async error (%s %s): %v", req.StorageID, req.TargetDir, err)
			if s.DB != nil {
				_, _ = s.DB.AppendLog("", "cloud_postprocess", "网盘自动整理刮削", "warn", fmt.Sprintf("后处理失败（%s）：%s", req.TargetDir, store.SanitizeURLSecrets(err.Error())))
			}
		}
	})
}

var cloudPostJobLocks sync.Map // map[string]*sync.Mutex

func lockCloudPostJob(id string) func() {
	v, _ := cloudPostJobLocks.LoadOrStore(id, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return func() {
		mu.Unlock()
	}
}

func (s *Server) ensureOfflineTracker(job store.CloudOfflinePostJob) {
	s.postTrackMu.RLock()
	_, ok := s.postTrackers[job.ID]
	s.postTrackMu.RUnlock()
	if ok {
		return
	}
	s.initCloudPostTracker(buildCloudPostProgressFromDB(job, s.storageNameByID(job.StorageID)))
}

func (s *Server) runOfflineOrganizeAndScrape(ctx context.Context, job store.CloudOfflinePostJob) {
	s.updateCloudPostTracker(job.ID, func(p *CloudPostProgress) {
		p.Status = "organizing"
		p.DownloadProgress = 100
		if p.Progress < 72 {
			p.Progress = 72
		}
		p.Stage = "离线已完成，正在整理归档"
		setStepState(p.Steps, "download", "done", "已完成")
		if job.AutoOrganize {
			setStepState(p.Steps, "organize", "active", "处理中")
		}
		appendPostLog(p, "离线下载完成，开始自动整理刮削")
	})
	sum, perr := s.runCloudPostProcess(ctx, CloudLandingRequest{
		StorageID:    job.StorageID,
		TargetDir:    job.TargetDir,
		TitleHint:    job.Title,
		PreSnapshot:  job.PreFiles,
		SourceKind:   "offline_done",
		AutoOrganize: job.AutoOrganize,
		AutoScrape:   job.AutoScrape,
		OnProgress: func(ev CloudPostProgressEvent) {
			s.applyPostProgressEvent(job.ID, ev)
		},
	})
	if perr != nil {
		errMsg := store.SanitizeURLSecrets(perr.Error())
		_ = s.DB.UpdateCloudOfflinePostJob(job.ID, "failed", 99, errMsg, "")
		s.updateCloudPostTracker(job.ID, func(p *CloudPostProgress) {
			p.Status = "failed"
			p.Stage = "整理或刮削失败"
			p.Error = errMsg
			for i := range p.Steps {
				if p.Steps[i].Status == "active" {
					p.Steps[i].Status = "error"
					p.Steps[i].Detail = "失败"
				}
			}
			appendPostLog(p, "失败："+errMsg)
		})
		return
	}
	_ = s.DB.UpdateCloudOfflinePostJob(job.ID, "completed", 100, "", sum.Summary)
	sys, _ := s.DB.GetSystemSettings()
	notify.SendAsync(notify.Config{
		WebhookURL: sys.NotifyWebhookURL,
		MuseURL:    sys.NotifyMuseURL,
		MuseChatID: sys.NotifyMuseChatID,
		TGBotToken: sys.NotifyTGBotToken,
		TGChatID:   sys.NotifyTGChatID,
		ProxyURL:   sys.ProxyURL,
	}, notify.Event{
		Type:  "offline_postprocess_done",
		Title: "离线下载已完成并自动整理",
		Items: []string{sum.Summary},
	})
}

func (s *Server) pollSingleCloudOfflinePostJob(ctx context.Context, jobID string, asyncOrganize bool) {
	if s.DB == nil || jobID == "" {
		return
	}
	unlock := lockCloudPostJob(jobID)
	defer unlock()
	job, gerr := s.DB.GetCloudOfflinePostJob(jobID)
	if gerr != nil || job.RemoteTaskID == "" || job.RemoteTaskID == "share_save" {
		return
	}
	if job.Status != "pending" && job.Status != "running" {
		return
	}
	s.ensureOfflineTracker(job)

	drv, derr := s.openDriverByID(job.StorageID)
	if derr != nil {
		return
	}
	od, ok := drv.(storage.OfflineDriver)
	if !ok {
		const msg = "存储驱动不支持离线查询"
		_ = s.DB.UpdateCloudOfflinePostJob(job.ID, "failed", job.Progress, msg, "")
		s.updateCloudPostTracker(job.ID, func(p *CloudPostProgress) {
			p.Status = "failed"
			p.Stage = "离线查询失败"
			p.Error = msg
			setStepState(p.Steps, "download", "error", "不支持")
		})
		return
	}
	tk, terr := od.GetOfflineTask(ctx, job.RemoteTaskID)
	if terr != nil {
		if list, _, lerr := od.ListOfflineTasks(ctx, 1, 50); lerr == nil {
			for _, it := range list {
				if it.TaskID == job.RemoteTaskID {
					tk = it
					terr = nil
					break
				}
			}
		}
	}
	if terr != nil {
		return
	}
	if tk.Status == "failed" || tk.Status == "deleted" {
		reason := store.SanitizeURLSecrets(tk.ErrorMsg)
		if reason == "" {
			reason = "云盘离线任务已失败或被移除"
		}
		_ = s.DB.UpdateCloudOfflinePostJob(job.ID, "failed", tk.Progress, reason, "")
		s.updateCloudPostTracker(job.ID, func(p *CloudPostProgress) {
			p.Status = "failed"
			p.Stage = "离线下载失败"
			p.Error = reason
			setStepState(p.Steps, "download", "error", "失败")
			appendPostLog(p, "离线失败："+reason)
		})
		_, _ = s.DB.AppendLog("", "cloud_postprocess", "离线完成后处理", "warn", fmt.Sprintf("离线任务「%s」失败：%s", job.Title, reason))
		return
	}
	if tk.Status != "completed" {
		dlPct := tk.Progress
		if dlPct < 0 {
			dlPct = 0
		} else if dlPct > 100 {
			dlPct = 100
		}
		_ = s.DB.UpdateCloudOfflinePostJob(job.ID, tk.Status, dlPct, store.SanitizeURLSecrets(tk.ErrorMsg), "")
		s.updateCloudPostTracker(job.ID, func(p *CloudPostProgress) {
			p.Status = "downloading"
			p.DownloadProgress = dlPct
			p.Progress = 5 + int(float64(dlPct)*0.65)
			p.Stage = fmt.Sprintf("正在离线下载 (%d%%)", dlPct)
			setStepState(p.Steps, "download", "active", fmt.Sprintf("%d%%", dlPct))
		})
		return
	}

	// Remote download completed: verify new entries appeared before organizing & scraping.
	entries, lerr := drv.List(ctx, normalizeVirtualDir(job.TargetDir))
	if lerr != nil {
		return
	}
	preSet := make(map[string]bool, len(job.PreFiles))
	for _, n := range job.PreFiles {
		preSet[cleanChildName(n)] = true
	}
	hasNew := false
	for _, e := range entries {
		if !preSet[cleanChildName(e.Name)] {
			hasNew = true
			break
		}
	}
	if !hasNew {
		const gracePrefix = "等待目录对账|"
		if strings.HasPrefix(job.LastError, gracePrefix) {
			if sinceT, perr := time.Parse(time.RFC3339, strings.TrimPrefix(job.LastError, gracePrefix)); perr == nil && time.Since(sinceT) > 10*time.Minute {
				const timeoutMsg = "离线完成但超过 10 分钟未在目标目录发现新文件"
				_ = s.DB.UpdateCloudOfflinePostJob(job.ID, "failed", 99, timeoutMsg, "")
				s.updateCloudPostTracker(job.ID, func(p *CloudPostProgress) {
					p.Status = "failed"
					p.Stage = "等待文件落盘超时"
					p.Error = timeoutMsg
					setStepState(p.Steps, "download", "error", "超时")
				})
				return
			}
			return
		}
		_ = s.DB.UpdateCloudOfflinePostJob(job.ID, "running", 99, gracePrefix+time.Now().UTC().Format(time.RFC3339), "")
		s.updateCloudPostTracker(job.ID, func(p *CloudPostProgress) {
			p.Status = "downloading"
			p.DownloadProgress = 100
			p.Progress = 70
			p.Stage = "离线已完成，等待目录同步..."
			setStepState(p.Steps, "download", "done", "等待同步")
		})
		return
	}

	_ = s.DB.UpdateCloudOfflinePostJob(job.ID, "organizing", 72, "", "")
	if asyncOrganize {
		s.startPostProcTask(func(bgCtx context.Context) {
			s.runOfflineOrganizeAndScrape(bgCtx, job)
		})
		return
	}
	s.runOfflineOrganizeAndScrape(ctx, job)
}

// PollCloudOfflinePostJobs checks standalone cloud offline jobs and triggers organize+scrape upon completion.
func (s *Server) PollCloudOfflinePostJobs(ctx context.Context) {
	if s.DB == nil {
		return
	}
	jobs, err := s.DB.ListActiveCloudOfflinePostJobs()
	if err != nil || len(jobs) == 0 {
		return
	}
	for _, snap := range jobs {
		if ctx.Err() != nil {
			return
		}
		s.pollSingleCloudOfflinePostJob(ctx, snap.ID, false)
	}
}

func (s *Server) handleStorageOfflinePostJobs(w http.ResponseWriter, r *http.Request, storageID string) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	list, err := s.DB.ListCloudOfflinePostJobsByStorage(storageID, 30)
	writeResult(w, list, err)
}

func (s *Server) handleStoragePostJobsList(w http.ResponseWriter, r *http.Request, storageID string) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	jobs, err := s.DB.ListCloudOfflinePostJobsByStorage(storageID, 30)
	if err != nil {
		writeResult(w, nil, err)
		return
	}
	out := make([]*CloudPostProgress, 0, len(jobs))
	for _, j := range jobs {
		if prog, perr := s.getCloudPostProgress(storageID, j.ID); perr == nil && prog != nil {
			out = append(out, prog)
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleStoragePostJobDetail(w http.ResponseWriter, r *http.Request, storageID, jobID string) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	if r.URL.Query().Get("refresh") == "1" {
		shouldPoll := false
		s.postTrackMu.Lock()
		if s.postRefreshAt == nil {
			s.postRefreshAt = make(map[string]time.Time)
		}
		last := s.postRefreshAt[jobID]
		if time.Since(last) >= cloudPostRefreshMinWait {
			s.postRefreshAt[jobID] = time.Now()
			shouldPoll = true
		}
		s.postTrackMu.Unlock()
		if shouldPoll {
			s.pollSingleCloudOfflinePostJob(r.Context(), jobID, true)
		}
	}
	prog, err := s.getCloudPostProgress(storageID, jobID)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "未找到后处理进度记录"})
		return
	}
	writeJSON(w, http.StatusOK, prog)
}
