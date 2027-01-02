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
	FinalDir           string          `json:"finalDir,omitempty"`
	IdentifiedTitle    string          `json:"identifiedTitle,omitempty"`
	Category           string          `json:"category,omitempty"`
	ScrapeTarget       string          `json:"scrapeTarget,omitempty"` // local_strm|cloud|none
	Origin             string          `json:"origin,omitempty"`       // manual_share|manual_offline|subscription
	Status             string          `json:"status"`                 // pending|downloading|saving|identifying|organizing|scraping|refreshing|completed|failed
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

// CloudPostProgressEvent reports intermediate progress from RunUnifiedIngest.
type CloudPostProgressEvent struct {
	Phase              string // identifying|organizing|scraping|refreshing|done
	Stage              string
	Progress           int
	ScopeDir           string
	FinalDir           string
	IdentifiedTitle    string
	Category           string
	ScrapeTarget       string
	MovedCount         int
	RenamedCount       int
	ScrapedCount       int
	TriggeredPipelines []string
	LogLine            string
	IdentifyStatus     string // active|done|skipped|error
	IdentifyDetail     string
	OrganizeDone       bool
	OrganizeDetail     string
	ScrapeStatus       string // active|done|skipped|error
	ScrapeDetail       string
	RefreshStatus      string // active|done|skipped|error
	RefreshDetail      string
	Summary            string
}

// CloudLandingRequest describes a newly landed cloud batch (share save, offline job, or subscription).
type CloudLandingRequest struct {
	StorageID         string
	TargetDir         string
	TitleHint         string
	PreSnapshot       []string
	PreScopedDir      bool
	AutoArchive       bool
	Origin            string // manual_share | manual_offline | subscription
	SourceKind        string // share_save | rapid_import | offline_done
	ExplicitMediaType string
	ExplicitTMDBID    int
	ExplicitSeason    int
	LinkedPipelineID  string
	OnlyPaths         []string
	AutoOrganize      bool
	AutoScrape        bool
	OnProgress        func(CloudPostProgressEvent)
}

// CloudPostProcessSummary summarizes what automated organize/scrape performed.
type CloudPostProcessSummary struct {
	ScopeDir           string            `json:"scopeDir"`
	FinalDir           string            `json:"finalDir,omitempty"`
	IdentifiedTitle    string            `json:"identifiedTitle,omitempty"`
	Category           string            `json:"category,omitempty"`
	ScrapeTarget       string            `json:"scrapeTarget,omitempty"`
	MovedCount         int               `json:"movedCount"`
	RenamedCount       int               `json:"renamedCount"`
	ScrapedCount       int               `json:"scrapedCount"`
	RefreshedServers   int               `json:"refreshedServers,omitempty"`
	TriggeredPipelines []string          `json:"triggeredPipelines,omitempty"`
	PathRemap          map[string]string `json:"pathRemap,omitempty"`
	Summary            string            `json:"summary"`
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
		{Key: "identify", Label: "识别片名与分类", Status: "pending"},
		{Key: "organize", Label: "归档并重命名", Status: "pending"},
		{Key: "scrape", Label: "元数据刮削", Status: "pending"},
		{Key: "refresh", Label: "刷新媒体库", Status: "pending"},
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
			status = "identifying"
			stage = "等待识别与归档"
			setStepState(steps, firstKey, "done", "已转存")
			setStepState(steps, "identify", "active", "等待中")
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
		progress = 5 + int(float64(dlPct)*0.22)
	case "organizing":
		stage = "正在识别、归档与刮削"
		dlPct = 100
		setStepState(steps, firstKey, "done", "已完成")
		setStepState(steps, "identify", "done", "已完成")
		if job.AutoOrganize {
			setStepState(steps, "organize", "active", "整理中")
		}
		if progress < 55 {
			progress = 55
		}
	case "completed":
		stage = "入库流程已完成"
		dlPct = 100
		progress = 100
		setStepState(steps, firstKey, "done", "已完成")
		setStepState(steps, "identify", "done", "已完成")
		if job.AutoOrganize {
			setStepState(steps, "organize", "done", "已完成")
		}
		if job.AutoScrape {
			setStepState(steps, "scrape", "done", "已完成")
		}
		setStepState(steps, "refresh", "done", "已完成")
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
	return s.RunUnifiedIngest(ctx, req)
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
		runCtx, rcancel := context.WithTimeout(ctx, 20*time.Minute)
		defer rcancel()
		fn(runCtx)
	}()
}

func (s *Server) applyPostProgressEvent(jobID string, ev CloudPostProgressEvent) {
	s.updateCloudPostTracker(jobID, func(p *CloudPostProgress) {
		if ev.ScopeDir != "" {
			p.ScopeDir = ev.ScopeDir
		}
		if ev.FinalDir != "" {
			p.FinalDir = ev.FinalDir
		}
		if ev.IdentifiedTitle != "" {
			p.IdentifiedTitle = ev.IdentifiedTitle
		}
		if ev.Category != "" {
			p.Category = ev.Category
		}
		if ev.ScrapeTarget != "" {
			p.ScrapeTarget = ev.ScrapeTarget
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
		if ev.IdentifyStatus != "" {
			setStepState(p.Steps, "identify", ev.IdentifyStatus, ev.IdentifyDetail)
		}
		if ev.OrganizeDone {
			setStepState(p.Steps, "organize", "done", ev.OrganizeDetail)
		} else if ev.Phase == "organizing" {
			setStepState(p.Steps, "organize", "active", "处理中")
		}
		if ev.ScrapeStatus != "" {
			setStepState(p.Steps, "scrape", ev.ScrapeStatus, ev.ScrapeDetail)
		}
		if ev.RefreshStatus != "" {
			setStepState(p.Steps, "refresh", ev.RefreshStatus, ev.RefreshDetail)
		}
		if ev.Phase == "done" {
			p.Status = "completed"
			p.Progress = 100
			p.Summary = ev.Summary
		} else if ev.Phase != "" {
			p.Status = ev.Phase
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
		{Key: "identify", Label: "识别片名与分类", Status: "active", Detail: "准备中"},
		{Key: "organize", Label: "归档并重命名", Status: "pending"},
		{Key: "scrape", Label: "元数据刮削", Status: "pending"},
		{Key: "refresh", Label: "刷新媒体库", Status: "pending"},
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
		Origin:      req.Origin,
		StorageID:   req.StorageID,
		StorageName: s.storageNameByID(req.StorageID),
		Title:       title,
		TargetDir:   targetDir,
		ScopeDir:    targetDir,
		Status:      "identifying",
		Stage:       fmt.Sprintf("已转存 %d 项，正在识别片名与分类", savedCount),
		Progress:    25,
		SavedCount:  savedCount,
		Steps:       steps,
		Logs:        []string{fmt.Sprintf("已转存 %d 项至 %s", savedCount, targetDir)},
	})
	req.OnProgress = func(ev CloudPostProgressEvent) {
		s.applyPostProgressEvent(jobID, ev)
	}
	s.startPostProcTask(func(bgCtx context.Context) {
		sum, err := s.RunUnifiedIngest(bgCtx, req)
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
				_, _ = s.DB.AppendLog("", "cloud_postprocess", "统一入库管线", "warn", fmt.Sprintf("后处理失败（%s）：%s", targetDir, errMsg))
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
		if _, err := s.RunUnifiedIngest(bgCtx, req); err != nil {
			log.Printf("[postprocess] async error (%s %s): %v", req.StorageID, req.TargetDir, err)
			if s.DB != nil {
				_, _ = s.DB.AppendLog("", "cloud_postprocess", "统一入库管线", "warn", fmt.Sprintf("后处理失败（%s）：%s", req.TargetDir, store.SanitizeURLSecrets(err.Error())))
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
	staged := isStagingWorkspaceDir(job.TargetDir)
	s.updateCloudPostTracker(job.ID, func(p *CloudPostProgress) {
		p.Status = "identifying"
		p.DownloadProgress = 100
		if p.Progress < 28 {
			p.Progress = 28
		}
		p.Stage = "离线已完成，正在识别片名与分类"
		setStepState(p.Steps, "download", "done", "已完成")
		setStepState(p.Steps, "identify", "active", "识别中")
		appendPostLog(p, "离线下载完成，进入统一入库管线")
	})
	sum, perr := s.RunUnifiedIngest(ctx, CloudLandingRequest{
		StorageID:    job.StorageID,
		TargetDir:    job.TargetDir,
		TitleHint:    job.Title,
		PreSnapshot:  job.PreFiles,
		PreScopedDir: staged,
		AutoArchive:  staged,
		Origin:       "manual_offline",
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
		Title: "离线下载已完成并自动入库",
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
			p.Progress = 5 + int(float64(dlPct)*0.22)
			p.Stage = fmt.Sprintf("正在离线下载 (%d%%)", dlPct)
			setStepState(p.Steps, "download", "active", fmt.Sprintf("%d%%", dlPct))
		})
		return
	}

	// Remote download completed: verify files landed inside the target/staging directory.
	hasNew := false
	if isStagingWorkspaceDir(job.TargetDir) {
		files, _ := s.walkMediaFilesRecursive(ctx, drv, job.TargetDir, 4)
		hasNew = len(files) > 0
	} else {
		entries, lerr := drv.List(ctx, normalizeVirtualDir(job.TargetDir))
		if lerr != nil {
			return
		}
		preSet := make(map[string]bool, len(job.PreFiles))
		for _, n := range job.PreFiles {
			preSet[cleanChildName(n)] = true
		}
		for _, e := range entries {
			if !preSet[cleanChildName(e.Name)] {
				hasNew = true
				break
			}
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
			p.Progress = 26
			p.Stage = "离线已完成，等待目录同步..."
			setStepState(p.Steps, "download", "done", "等待同步")
		})
		return
	}

	_ = s.DB.UpdateCloudOfflinePostJob(job.ID, "organizing", 30, "", "")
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
