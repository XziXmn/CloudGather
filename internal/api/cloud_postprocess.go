package api

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/engine"
	"github.com/XziXmn/CloudGather/v2/internal/notify"
	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
	"github.com/XziXmn/CloudGather/v2/internal/sub"
)

// CloudLandingRequest describes a newly landed cloud batch (share save or completed offline job).
type CloudLandingRequest struct {
	StorageID    string
	TargetDir    string
	TitleHint    string
	PreSnapshot  []string
	SourceKind   string // share_save | rapid_import | offline_done
	AutoOrganize bool
	AutoScrape   bool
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

func deriveOrganizeFolderName(titleHint string, firstVideoName string) string {
	source := strings.TrimSpace(firstVideoName)
	info := engine.ParseMediaInfoFull(source)
	title := strings.TrimSpace(info.Title)
	year := strings.TrimSpace(info.Year)
	if title == "" && strings.TrimSpace(titleHint) != "" {
		hi := engine.ParseMediaInfoFull(titleHint)
		title = strings.TrimSpace(hi.Title)
		if year == "" {
			year = strings.TrimSpace(hi.Year)
		}
	}
	if title == "" {
		title = strings.TrimSpace(titleHint)
	}
	if title == "" {
		ext := path.Ext(source)
		title = strings.TrimSuffix(source, ext)
	}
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
	if len(newDirs) == 1 && len(newMediaFiles) == 0 {
		scopeDir = normalizeVirtualDir(newDirs[0].Path)
	} else if req.AutoOrganize && caps.CanWrite && len(newMediaFiles) > 0 {
		// Group newly landed loose video/subtitle files into a dedicated title folder without touching older files.
		firstVid := newMediaFiles[0].Name
		for _, mf := range newMediaFiles {
			if sub.IsVideoFileName(mf.Name) {
				firstVid = mf.Name
				break
			}
		}
		if folder := deriveOrganizeFolderName(req.TitleHint, firstVid); folder != "" {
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
			if out.MovedCount > 0 || existingDest[strings.ToLower(cleanChildName(firstVid))] {
				scopeDir = destDir
			}
		}
	}
	out.ScopeDir = scopeDir

	// Standardized rename inside the dedicated scope directory (never rename unrelated files in targetDir).
	if req.AutoOrganize && caps.CanWrite && scopeDir != targetDir {
		if scopeEntries, serr := drv.List(ctx, scopeDir); serr == nil {
			rreq := engine.RenameRequest{
				StorageID: req.StorageID,
				DirPath:   scopeDir,
				Mode:      "meta",
			}
			for _, se := range scopeEntries {
				if se.IsDir || !isMediaOrSubForOrganize(se.Name) || sub.IsJunkMediaName(se.Name) {
					continue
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
	}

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

	// Direct in-cloud metadata scrape when requested and no covering scrape pipeline was triggered.
	if req.AutoScrape && caps.CanWrite && !coveredByScrapePipeline && scopeDir != targetDir {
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
			sys, _ := s.DB.GetSystemSettings()
			okCnt, _, failCnt := engine.RunMetadataScrape(ctx, s.DB, drv, scopeDir, drv, scopeDir, sys, scrapeCfg, store.FilterOptions{}, engine.ResolvedPlugin{}, nil)
			out.ScrapedCount = okCnt
			if failCnt > 0 {
				log.Printf("[postprocess] cloud scrape finished with %d failures in %s", failCnt, scopeDir)
			}
		}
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
		unlock := lockCloudPostJob(snap.ID)
		func() {
			defer unlock()
			job, gerr := s.DB.GetCloudOfflinePostJob(snap.ID)
			if gerr != nil || (job.Status != "pending" && job.Status != "running" && job.Status != "organizing") {
				return
			}
			drv, derr := s.openDriverByID(job.StorageID)
			if derr != nil {
				return
			}
			od, ok := drv.(storage.OfflineDriver)
			if !ok {
				_ = s.DB.UpdateCloudOfflinePostJob(job.ID, "failed", job.Progress, "存储驱动不支持离线查询", "")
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
				_, _ = s.DB.AppendLog("", "cloud_postprocess", "离线完成后处理", "warn", fmt.Sprintf("离线任务「%s」失败：%s", job.Title, reason))
				return
			}
			if tk.Status != "completed" {
				_ = s.DB.UpdateCloudOfflinePostJob(job.ID, tk.Status, tk.Progress, store.SanitizeURLSecrets(tk.ErrorMsg), "")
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
						_ = s.DB.UpdateCloudOfflinePostJob(job.ID, "failed", 99, "离线完成但超过 10 分钟未在目标目录发现新文件", "")
						return
					}
					return
				}
				_ = s.DB.UpdateCloudOfflinePostJob(job.ID, "running", 99, gracePrefix+time.Now().UTC().Format(time.RFC3339), "")
				return
			}

			_ = s.DB.UpdateCloudOfflinePostJob(job.ID, "organizing", 99, "", "")
			sum, perr := s.runCloudPostProcess(ctx, CloudLandingRequest{
				StorageID:    job.StorageID,
				TargetDir:    job.TargetDir,
				TitleHint:    job.Title,
				PreSnapshot:  job.PreFiles,
				SourceKind:   "offline_done",
				AutoOrganize: job.AutoOrganize,
				AutoScrape:   job.AutoScrape,
			})
			if perr != nil {
				_ = s.DB.UpdateCloudOfflinePostJob(job.ID, "failed", 99, store.SanitizeURLSecrets(perr.Error()), "")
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
		}()
	}
}

func (s *Server) handleStorageOfflinePostJobs(w http.ResponseWriter, r *http.Request, storageID string) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	list, err := s.DB.ListCloudOfflinePostJobsByStorage(storageID, 30)
	writeResult(w, list, err)
}
