package sub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/engine"
	"github.com/XziXmn/CloudGather/v2/internal/notify"
	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

// CheckSummary reports the outcome of one 7-step subscription check cycle.
type CheckSummary struct {
	SubscriptionID string   `json:"subscriptionId"`
	Trigger        string   `json:"trigger"`
	Reconciled     int      `json:"reconciled"`
	MissingEps     []int    `json:"missingEps,omitempty"`
	OldShareHits   int      `json:"oldShareHits"`
	NewCandidates  int      `json:"newCandidates"`
	AutoExecuted   int      `json:"autoExecuted"`
	QueuedReview   int      `json:"queuedReview"`
	QueuedApproval int      `json:"queuedApproval"`
	WindowState    string   `json:"windowState"`
	NextCheckAt    string   `json:"nextCheckAt,omitempty"`
	Errors         []string `json:"errors,omitempty"`
}

// Engine orchestrates the deterministic 7-step subscription loop, offline job tracking,
// TG Push ingestion, health auditing, and downstream pipeline cascading.
type Engine struct {
	db           *store.DB
	runner       *engine.Runner
	providers    []SearchProvider
	driverOpener func(st store.Storage) (storage.Driver, error)
	notifyFn     func(ctx context.Context, ev notify.Event)

	lockMu    sync.Mutex
	subLocks  map[string]*sync.Mutex
	ingestSem chan struct{}
}

// NewEngine wires up a subscription Engine with default TG + hgeme providers and quiet notifier.
func NewEngine(db *store.DB, runner *engine.Runner, driverOpener func(st store.Storage) (storage.Driver, error)) *Engine {
	e := &Engine{
		db:           db,
		runner:       runner,
		driverOpener: driverOpener,
		subLocks:     make(map[string]*sync.Mutex),
		ingestSem:    make(chan struct{}, 2),
	}
	if e.driverOpener == nil {
		e.driverOpener = func(st store.Storage) (storage.Driver, error) {
			return storage.OpenDriverWithDB(db, st)
		}
	}
	e.notifyFn = func(ctx context.Context, ev notify.Event) {
		sys, _ := db.GetSystemSettings()
		if errs := notify.Send(ctx, notify.Config{
			WebhookURL: sys.NotifyWebhookURL,
			MuseURL:    sys.NotifyMuseURL,
			MuseChatID: sys.NotifyMuseChatID,
			TGBotToken: sys.NotifyTGBotToken,
			TGChatID:   sys.NotifyTGChatID,
			ProxyURL:   sys.ProxyURL,
		}, ev); len(errs) > 0 {
			for _, err := range errs {
				log.Printf("notify.Send warning (%s): %v", ev.Type, err)
			}
		}
	}
	tgProv := NewTGSearchProvider(db)
	hgProv := NewHgemeProvider(db, func(reason string, cooldown time.Duration) {
		go func() {
			nctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			e.notifyFn(nctx, notify.Event{
				Type:  "anti_bot_trip",
				Title: "hgeme 触发反爬保护已熔断",
				Items: []string{reason, fmt.Sprintf("冷却时间：%s", cooldown)},
			})
		}()
	})
	e.providers = []SearchProvider{tgProv, hgProv}
	return e
}

// SetProviders overrides discovery providers (primarily for unit tests or custom plugins).
func (e *Engine) SetProviders(ps ...SearchProvider) { e.providers = ps }

// SetNotifier overrides outbound notification delivery (for tests).
func (e *Engine) SetNotifier(fn func(context.Context, notify.Event)) { e.notifyFn = fn }

func (e *Engine) subLock(subID string) *sync.Mutex {
	e.lockMu.Lock()
	defer e.lockMu.Unlock()
	m, ok := e.subLocks[subID]
	if !ok {
		m = &sync.Mutex{}
		e.subLocks[subID] = m
	}
	return m
}

func (e *Engine) openStorage(id string) (store.Storage, storage.Driver, error) {
	st, err := e.db.GetStorage(id, true)
	if err != nil {
		return store.Storage{}, nil, err
	}
	drv, err := e.driverOpener(st)
	if err != nil {
		return st, nil, err
	}
	return st, drv, nil
}

func (e *Engine) resolveTargetStorage(s store.Subscription, candKind string) (store.Storage, storage.Driver, string, error) {
	type targetOpt struct {
		sid string
		dst string
	}
	var order []targetOpt
	if s.RoutingPolicy == "match_source_drive" {
		if candKind == "share_guangya" {
			if st, err := e.db.GetStorage(s.PrimaryStorageID, false); err == nil && st.DriverType == "guangya" {
				order = append(order, targetOpt{s.PrimaryStorageID, s.PrimaryDstPath})
			} else if s.SecondaryStorageID != "" && s.SecondaryDstPath != "" {
				order = append(order, targetOpt{s.SecondaryStorageID, s.SecondaryDstPath})
			}
		} else if candKind == "share_123" {
			if st, err := e.db.GetStorage(s.PrimaryStorageID, false); err == nil && strings.HasPrefix(st.DriverType, "pan123") {
				order = append(order, targetOpt{s.PrimaryStorageID, s.PrimaryDstPath})
			} else if s.SecondaryStorageID != "" && s.SecondaryDstPath != "" {
				order = append(order, targetOpt{s.SecondaryStorageID, s.SecondaryDstPath})
			}
		}
	}
	order = append(order, targetOpt{s.PrimaryStorageID, s.PrimaryDstPath})
	if s.SecondaryStorageID != "" && s.SecondaryDstPath != "" {
		order = append(order, targetOpt{s.SecondaryStorageID, s.SecondaryDstPath})
	}
	seen := make(map[string]bool)
	var lastErr error
	for _, opt := range order {
		if opt.sid == "" || strings.TrimSpace(opt.dst) == "" || seen[opt.sid] {
			continue
		}
		seen[opt.sid] = true
		st, drv, err := e.openStorage(opt.sid)
		if err != nil {
			lastErr = err
			continue
		}
		caps := storage.CapabilitiesOf(drv)
		if candKind == "magnet" {
			if caps.CanOffline {
				return st, drv, opt.dst, nil
			}
			continue
		}
		if ((candKind == "share_guangya" && st.DriverType == "guangya") ||
			(candKind == "share_123" && strings.HasPrefix(st.DriverType, "pan123"))) && caps.CanShare {
			return st, drv, opt.dst, nil
		}
	}
	if lastErr != nil {
		return store.Storage{}, nil, "", lastErr
	}
	return store.Storage{}, nil, "", fmt.Errorf("未找到支持 %s 的目标存储", candKind)
}

func (e *Engine) reconcileDisk(ctx context.Context, s store.Subscription) (int, map[int]store.SubscriptionEpisode, error) {
	eps, _ := e.db.ListSubscriptionEpisodes(s.ID)
	epMap := make(map[int]store.SubscriptionEpisode, len(eps))
	for _, ep := range eps {
		epMap[ep.EpisodeNum] = ep
	}
	reconciled := 0
	scanTarget := func(sid, dst string) {
		if sid == "" || dst == "" {
			return
		}
		_, drv, err := e.openStorage(sid)
		if err != nil {
			return
		}
		type dirNode struct {
			p     string
			depth int
		}
		queue := []dirNode{{p: dst, depth: 0}}
		visited := make(map[string]bool)
		var allItems []storage.Entry
		for len(queue) > 0 && len(allItems) < 2000 {
			cur := queue[0]
			queue = queue[1:]
			if visited[cur.p] {
				continue
			}
			visited[cur.p] = true
			items, err := drv.List(ctx, cur.p)
			if err != nil {
				continue
			}
			for _, it := range items {
				if it.IsDir {
					low := strings.ToLower(it.Name)
					if cur.depth < 3 && low != "@eadir" && low != "#recycle" && low != ".git" {
						queue = append(queue, dirNode{p: it.Path, depth: cur.depth + 1})
					}
					continue
				}
				allItems = append(allItems, it)
			}
		}
		for _, it := range allItems {
			if !IsVideoFileName(it.Name) || IsJunkMediaName(it.Name) {
				continue
			}
			foundEps := ExtractEpisodes(it.Name)
			qr := DetectQualityRank(it.Name)
			zh := DetectChineseSub(it.Name)
			for _, en := range foundEps {
				cur, exists := epMap[en]
				if exists && cur.Status == "verified" && cur.QualityRank <= qr && (cur.HasZhSub || !zh) {
					continue
				}
				if !exists || cur.Status != "verified" || (s.AllowUpgrade && isStrictUpgrade(qr, zh, cur.QualityRank, cur.HasZhSub)) {
					_ = e.db.MarkEpisodeVerified(s.ID, s.SeasonNum, en, sid, it.Path, it.FileID, it.SizeByte, qr, zh, "reconcile")
					reconciled++
					updated := cur
					updated.EpisodeNum = en
					updated.SeasonNum = s.SeasonNum
					updated.Status = "verified"
					updated.TargetStorageID = sid
					updated.LandedPath = it.Path
					updated.LandedSize = it.SizeByte
					updated.QualityRank = qr
					updated.HasZhSub = zh
					epMap[en] = updated
				}
			}
		}
	}
	scanTarget(s.PrimaryStorageID, s.PrimaryDstPath)
	if s.SecondaryStorageID != "" {
		scanTarget(s.SecondaryStorageID, s.SecondaryDstPath)
	}
	return reconciled, epMap, nil
}

type sourceSnapshot struct {
	SeenIDs map[string]bool `json:"seenIds"`
}

func (e *Engine) checkOldSources(ctx context.Context, s store.Subscription, missingEps []int) ([]Candidate, []string) {
	sources, err := e.db.ListSubscriptionSources(s.ID)
	if err != nil {
		return nil, nil
	}
	missSet := make(map[int]bool, len(missingEps))
	for _, n := range missingEps {
		missSet[n] = true
	}
	var cands []Candidate
	var errs []string
	now := time.Now().UTC().Format(time.RFC3339)

	for _, src := range sources {
		if src.Status != "active" {
			continue
		}
		if src.SourceType != "share_guangya" && src.SourceType != "share_123" {
			continue
		}
		_, drv, dstRel, err := e.resolveTargetStorage(s, src.SourceType)
		if err != nil {
			errs = append(errs, "老源缺少可用存储："+err.Error())
			continue
		}
		sd, ok := drv.(storage.ShareDriver)
		if !ok {
			continue
		}
		ref, err := sd.ParseShareURL(src.SourceURL, src.PassCode)
		if err != nil {
			_ = e.db.UpdateSubscriptionSourceState(src.ID, "expired", src.SnapshotJSON, src.FailCount+1, now, src.LastNewItemAt, err.Error())
			continue
		}
		res, err := sd.ListShare(ctx, ref, storage.ShareListOptions{MaxDepth: 5, MaxItems: 2000})
		if err != nil {
			fails := src.FailCount + 1
			newStatus := "active"
			if errors.Is(err, storage.ErrSelfShare) {
				newStatus = "disabled_self_share"
			} else if errors.Is(err, storage.ErrShareExpired) || fails >= 2 {
				newStatus = "expired"
			}
			_ = e.db.UpdateSubscriptionSourceState(src.ID, newStatus, src.SnapshotJSON, fails, now, src.LastNewItemAt, err.Error())
			errs = append(errs, fmt.Sprintf("老源失败(%s): %v", src.SourceType, err))
			if newStatus == "expired" {
				e.notifyFn(ctx, notify.Event{
					Type:  "source_expired",
					Title: fmt.Sprintf("《%s》老源已失效", s.Title),
					Items: []string{src.SourceURL, err.Error()},
				})
			}
			continue
		}

		var snap sourceSnapshot
		_ = json.Unmarshal([]byte(src.SnapshotJSON), &snap)
		if snap.SeenIDs == nil {
			snap.SeenIDs = make(map[string]bool)
		}
		var newFileIDs []string
		var hitEps []int
		bestName := s.Title
		bestQR := 3
		hasZh := false
		var totalSize int64
		for _, ent := range res.Entries {
			if ent.IsDir || !IsVideoFileName(ent.Name) || IsJunkMediaName(ent.Name) {
				continue
			}
			if s.SeasonNum > 0 {
				if sh := ExtractSeasonHint(ent.Name); sh > 0 && sh != s.SeasonNum {
					continue
				}
			}
			eps := ExtractEpisodes(ent.Name)
			matchesMissing := false
			for _, en := range eps {
				if missSet[en] {
					matchesMissing = true
					break
				}
			}
			if !matchesMissing && snap.SeenIDs[ent.FileID] {
				continue
			}
			if matchesMissing {
				newFileIDs = append(newFileIDs, ent.FileID)
				hitEps = append(hitEps, eps...)
				totalSize += ent.SizeByte
				if qr := DetectQualityRank(ent.Name); qr < bestQR {
					bestQR = qr
					bestName = ent.Name
				}
				if DetectChineseSub(ent.Name) {
					hasZh = true
				}
			}
			snap.SeenIDs[ent.FileID] = true
		}
		snapRaw, _ := json.Marshal(snap)
		lastNew := src.LastNewItemAt
		if len(newFileIDs) > 0 {
			lastNew = now
			sort.Ints(hitEps)
			sortedIDs := append([]string(nil), newFileIDs...)
			sort.Strings(sortedIDs)
			cands = append(cands, Candidate{
				SubscriptionID: s.ID,
				Fingerprint:    "share:" + src.ID + ":" + ShortHash8(strings.Join(sortedIDs, ",")),
				Origin:         "old_share",
				OriginRef:      src.ID,
				Kind:           src.SourceType,
				Title:          bestName,
				URL:            src.SourceURL,
				PassCode:       src.PassCode,
				ShareFileIDs:   newFileIDs,
				Episodes:       hitEps,
				SeasonHint:     s.SeasonNum,
				HasChineseSub:  hasZh,
				QualityRank:    bestQR,
				SizeBytes:      totalSize,
				Seeds:          -1,
				ActivityLabel:  ActivityLabel(-1),
				RawMeta:        map[string]any{"dstDirRel": dstRel, "sourceId": src.ID},
			})
		}
		_ = e.db.UpdateSubscriptionSourceState(src.ID, "active", string(snapRaw), 0, now, lastNew, "")
	}
	return cands, errs
}

func (e *Engine) persistCandidate(c Candidate, status, note string) (store.SubscriptionCandidate, bool, error) {
	sc := store.SubscriptionCandidate{
		SubscriptionID: c.SubscriptionID,
		Fingerprint:    c.Fingerprint,
		Origin:         c.Origin,
		OriginRef:      c.OriginRef,
		Kind:           c.Kind,
		Title:          c.Title,
		URL:            c.URL,
		PassCode:       c.PassCode,
		InfoHash:       c.InfoHash,
		ShareFileIDs:   c.ShareFileIDs,
		Episodes:       c.Episodes,
		HasZhSub:       c.HasChineseSub,
		QualityRank:    c.QualityRank,
		SizeBytes:      c.SizeBytes,
		Seeds:          c.Seeds,
		ActivityLabel:  c.ActivityLabel,
		Confidence:     c.Confidence,
		Score:          c.Score,
		Status:         status,
		DecisionNote:   note,
		RawMeta:        c.RawMeta,
	}
	return e.db.UpsertSubscriptionCandidate(sc)
}

func (e *Engine) computePipelineSubpath(pipelineID, targetDir string) string {
	if e.db == nil || pipelineID == "" || strings.TrimSpace(targetDir) == "" {
		return ""
	}
	pl, err := e.db.GetPipeline(pipelineID)
	if err != nil || strings.TrimSpace(pl.SrcPath) == "" {
		return ""
	}
	src := path.Clean("/" + strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(pl.SrcPath), "\\", "/"), "/"))
	dst := path.Clean("/" + strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(targetDir), "\\", "/"), "/"))
	if src == "/" {
		return strings.TrimPrefix(dst, "/")
	}
	if dst == src {
		return ""
	}
	if strings.HasPrefix(dst, src+"/") {
		return strings.TrimPrefix(dst, src+"/")
	}
	return ""
}

// isStrictUpgrade reports whether candidate strictly improves quality/subtitle without downgrading either dimension.
func isStrictUpgrade(newQR int, newZh bool, oldQR int, oldZh bool) bool {
	if newQR < oldQR && (!oldZh || newZh) {
		return true
	}
	if newQR == oldQR && newZh && !oldZh {
		return true
	}
	return false
}

func episodesOverlap(a, b []int) bool {
	if len(a) == 0 || len(b) == 0 {
		return true
	}
	set := make(map[int]bool, len(a))
	for _, x := range a {
		set[x] = true
	}
	for _, y := range b {
		if set[y] {
			return true
		}
	}
	return false
}

func (e *Engine) executeCandidate(ctx context.Context, s store.Subscription, c Candidate, prevEps map[int]store.SubscriptionEpisode) error {
	st, drv, dstDir, err := e.resolveTargetStorage(s, c.Kind)
	if err != nil {
		return err
	}
	caps := storage.CapabilitiesOf(drv)
	if c.Kind == "magnet" {
		od, ok := drv.(storage.OfflineDriver)
		if !ok || !caps.CanOffline {
			return storage.ErrNotSupported
		}
		resv, _ := od.ResolveOffline(ctx, c.URL)
		targetURL := c.URL
		if resv.ResolvedURL != "" {
			targetURL = resv.ResolvedURL
		}
		task, err := od.CreateOfflineTask(ctx, storage.OfflineCreateRequest{
			URL:         targetURL,
			ResType:     resv.ResType,
			DstDirRel:   dstDir,
			NewName:     c.Title,
			FileIndexes: resv.RecommendIndexes,
		})
		if err != nil {
			return err
		}
		_, err = e.db.CreateOfflineJob(store.SubscriptionOfflineJob{
			SubscriptionID: s.ID,
			CandidateID:    c.ID,
			StorageID:      st.ID,
			Provider:       st.DriverType,
			RemoteTaskID:   task.TaskID,
			MagnetURL:      targetURL,
			TargetDir:      dstDir,
			Episodes:       c.Episodes,
			Status:         "running",
			Progress:       task.Progress,
		})
		for _, ep := range c.Episodes {
			_ = e.db.SetEpisodeStatus(s.ID, s.SeasonNum, ep, "offline_pending")
		}
		// Best-effort mirror offline job onto secondary storage when routing_policy=mirror_both.
		if s.RoutingPolicy == "mirror_both" && s.SecondaryStorageID != "" && s.SecondaryStorageID != st.ID && s.SecondaryDstPath != "" {
			if secSt, secDrv, serr := e.openStorage(s.SecondaryStorageID); serr == nil && storage.CapabilitiesOf(secDrv).CanOffline {
				if secOD, ok := secDrv.(storage.OfflineDriver); ok {
					if secTk, terr := secOD.CreateOfflineTask(ctx, storage.OfflineCreateRequest{
						URL: targetURL, ResType: resv.ResType, DstDirRel: s.SecondaryDstPath, NewName: c.Title, FileIndexes: resv.RecommendIndexes,
					}); terr == nil {
						_, _ = e.db.CreateOfflineJob(store.SubscriptionOfflineJob{
							SubscriptionID: s.ID, CandidateID: c.ID, StorageID: secSt.ID, Provider: secSt.DriverType,
							RemoteTaskID: secTk.TaskID, MagnetURL: targetURL, TargetDir: s.SecondaryDstPath,
							Episodes: c.Episodes, Status: "running", Progress: secTk.Progress,
						})
					}
				}
			}
		}
		return err
	}

	sd, ok := drv.(storage.ShareDriver)
	if !ok || !caps.CanShare {
		return storage.ErrShareChannelNotConfigured
	}
	ref, err := sd.ParseShareURL(c.URL, c.PassCode)
	if err != nil {
		return err
	}
	fileIDs := c.ShareFileIDs
	if len(fileIDs) == 0 {
		listed, lerr := sd.ListShare(ctx, ref, storage.ShareListOptions{MaxDepth: 5, MaxItems: 2000})
		if lerr != nil {
			return lerr
		}
		var allVideoIDs []string
		var missingVideoIDs []string
		missingSet := make(map[int]bool, len(c.Episodes))
		for _, ep := range c.Episodes {
			if prev, ok := prevEps[ep]; ok && prev.Status == "verified" && !s.AllowUpgrade {
				continue
			}
			missingSet[ep] = true
		}
		for _, ent := range listed.Entries {
			if ent.IsDir || !IsVideoFileName(ent.Name) || IsJunkMediaName(ent.Name) {
				continue
			}
			allVideoIDs = append(allVideoIDs, ent.FileID)
			if len(missingSet) > 0 {
				entEps := ExtractEpisodes(ent.Name)
				matchedMissing := false
				for _, ep := range entEps {
					if missingSet[ep] {
						matchedMissing = true
						break
					}
				}
				if matchedMissing {
					missingVideoIDs = append(missingVideoIDs, ent.FileID)
				}
			}
		}
		if len(missingVideoIDs) > 0 {
			fileIDs = missingVideoIDs
		} else {
			fileIDs = allVideoIDs
		}
	}
	if len(fileIDs) == 0 {
		return errors.New("分享内未找到可转存的有效视频文件")
	}
	saveRes, err := sd.SaveShare(ctx, ref, fileIDs, dstDir)
	if err != nil {
		if errors.Is(err, storage.ErrSelfShare) && c.Origin == "old_share" && c.OriginRef != "" {
			_ = e.db.UpdateSubscriptionSourceState(c.OriginRef, "disabled_self_share", "{}", 1, time.Now().UTC().Format(time.RFC3339), "", err.Error())
		}
		return err
	}

	// Best-effort mirror share save onto secondary storage when routing_policy=mirror_both.
	if s.RoutingPolicy == "mirror_both" && s.SecondaryStorageID != "" && s.SecondaryStorageID != st.ID && s.SecondaryDstPath != "" {
		if secSt, secDrv, serr := e.openStorage(s.SecondaryStorageID); serr == nil && storage.CapabilitiesOf(secDrv).CanShare {
			sameDrive := (c.Kind == "share_guangya" && secSt.DriverType == "guangya") ||
				(c.Kind == "share_123" && strings.HasPrefix(secSt.DriverType, "pan123"))
			if sameDrive {
				if secSD, ok := secDrv.(storage.ShareDriver); ok {
					_, _ = secSD.SaveShare(ctx, ref, fileIDs, s.SecondaryDstPath)
				}
			}
		}
	}

	// Bind new share as a recurring old source for future incremental updates.
	if c.Origin != "old_share" {
		_, _ = e.db.UpsertSubscriptionSource(store.SubscriptionSource{
			SubscriptionID: s.ID,
			SourceType:     c.Kind,
			SourceURL:      c.URL,
			PassCode:       c.PassCode,
			Label:          c.Title,
			Status:         "active",
		})
	}

	// Reconcile disk/cloud to capture exact landed file paths (never record directory dstDir as LandedPath).
	_, afterMap, _ := e.reconcileDisk(ctx, s)

	// Safe upgrade: strict non-downgrade partial order & never pass whole-pack size as single-episode expected size.
	for _, ep := range c.Episodes {
		newPath := ""
		newFID := ""
		var newSize int64
		if len(c.Episodes) == 1 {
			newSize = c.SizeBytes
		}
		if afterEp, ok := afterMap[ep]; ok && afterEp.LandedPath != "" && afterEp.LandedPath != dstDir {
			newPath = afterEp.LandedPath
			newFID = afterEp.LandedFileID
			if afterEp.LandedSize > 0 {
				newSize = afterEp.LandedSize
			}
		}
		if !saveRes.Completed && newPath == "" {
			// Async share copy not yet confirmed landed: mark 'saved' instead of falsely marking 'verified'.
			_ = e.db.SetEpisodeStatus(s.ID, s.SeasonNum, ep, "saved")
			continue
		}
		if prev, ok := prevEps[ep]; ok && prev.Status == "verified" && s.AllowUpgrade && prev.LandedPath != "" && prev.LandedPath != dstDir && prev.LandedPath != newPath && newPath != "" {
			if isStrictUpgrade(c.QualityRank, c.HasChineseSub, prev.QualityRank, prev.HasZhSub) {
				_ = e.db.EnqueueUpgradeDeletionItem(s.ID, s.Title, prev.TargetStorageID, prev.LandedPath, st.ID, newPath, "订阅洗版替换旧版本（延迟保护）", newSize, 72)
			}
		}
		_ = e.db.MarkEpisodeVerified(s.ID, s.SeasonNum, ep, st.ID, newPath, newFID, newSize, c.QualityRank, c.HasChineseSub, c.Origin)
	}

	// Cascade downstream pipeline with independent context & targeted subpath.
	if s.LinkedPipelineID != "" && e.runner != nil {
		subpath := e.computePipelineSubpath(s.LinkedPipelineID, dstDir)
		_, _ = e.runner.Run(context.Background(), s.LinkedPipelineID, "subscription", subpath, false, false)
	}
	e.notifyFn(ctx, notify.Event{
		Type:  "new_episodes",
		Title: fmt.Sprintf("《%s》新集已转存到账", s.Title),
		Items: []string{fmt.Sprintf("集数：%v · %s", c.Episodes, c.Title)},
	})
	return nil
}

// CheckOne executes the full 7-step deterministic subscription cycle for one show.
func (e *Engine) CheckOne(ctx context.Context, subID, trigger string) (CheckSummary, error) {
	lock := e.subLock(subID)
	lock.Lock()
	defer lock.Unlock()

	sum := CheckSummary{SubscriptionID: subID, Trigger: trigger}
	s, err := e.db.GetSubscription(subID)
	if err != nil {
		return sum, err
	}
	now := time.Now().UTC()
	nowStr := now.Format(time.RFC3339)

	// Step 1: Reconcile target directories on disk/cloud to prevent duplicate saves.
	reconciled, epMap, _ := e.reconcileDisk(ctx, s)
	sum.Reconciled = reconciled

	// Step 2: Determine due missing episodes (and eligible upgrade episodes when AllowUpgrade=true).
	ov, _ := ParseScheduleOverride(s.ScheduleOverrideJSON)
	delay := time.Duration(ov.DelayMin) * time.Minute
	maxDesiredQR := minQualityMaxRank(s.MinQuality)
	var missing []int
	var upgradeTargets []int
	for _, ep := range epMap {
		if ep.Status == "verified" {
			if s.AllowUpgrade && (ep.QualityRank > maxDesiredQR || (s.ZhOnly && !ep.HasZhSub)) {
				upgradeTargets = append(upgradeTargets, ep.EpisodeNum)
			}
			continue
		}
		if ep.Status == "offline_pending" || ep.Status == "saved" {
			continue
		}
		if ep.Status == "missing" {
			missing = append(missing, ep.EpisodeNum)
			continue
		}
		if airT, ok := parseEpisodeAirTime(ep.AirDate, ov); ok && !now.Before(airT.Add(delay)) {
			missing = append(missing, ep.EpisodeNum)
		}
	}
	if len(missing) == 0 && len(upgradeTargets) > 0 {
		missing = upgradeTargets
	}
	sort.Ints(missing)
	sum.MissingEps = missing

	if len(missing) == 0 {
		eps, _ := e.db.ListSubscriptionEpisodes(s.ID)
		ws, nr, nt, _ := ComputeNextCheck(s, eps, now, ov.ShowEnded)
		sum.WindowState = ws
		if !nt.IsZero() {
			sum.NextCheckAt = nt.UTC().Format(time.RFC3339)
		}
		nextStatus := ""
		if ws == "COMPLETED" {
			nextStatus = "completed"
		}
		_ = e.db.UpdateSubscriptionRuntime(s.ID, nextStatus, ws, nr, nowStr, sum.NextCheckAt, "")
		return sum, nil
	}

	// Step 3a: Priority 1 — incremental diff on bound old share sources.
	oldCands, oldErrs := e.checkOldSources(ctx, s, missing)
	sum.OldShareHits = len(oldCands)
	sum.Errors = append(sum.Errors, oldErrs...)

	allCands := append([]Candidate(nil), oldCands...)

	// Step 3b: Priority 2+3 — parallel discovery via TG + hgeme for any episodes not covered by old sources.
	coveredByOld := make(map[int]bool)
	for _, oc := range oldCands {
		for _, ep := range oc.Episodes {
			coveredByOld[ep] = true
		}
	}
	var stillMissing []int
	for _, ep := range missing {
		if !coveredByOld[ep] {
			stillMissing = append(stillMissing, ep)
		}
	}
	if len(stillMissing) > 0 {
		q := SearchQuery{
			SubscriptionID: s.ID,
			Keyword:        s.Title,
			Aliases:        s.Aliases,
			MediaType:      s.MediaType,
			SeasonNum:      s.SeasonNum,
			Year:           s.Year,
			AfterISO:       s.LastCheckAt,
			Limit:          10,
		}
		var wg sync.WaitGroup
		var cmu sync.Mutex
		for _, prov := range e.providers {
			wg.Add(1)
			go func(p SearchProvider) {
				defer wg.Done()
				res, perr := p.Search(ctx, q)
				cmu.Lock()
				if perr != nil {
					sum.Errors = append(sum.Errors, p.Name()+": "+perr.Error())
				}
				allCands = append(allCands, res...)
				cmu.Unlock()
			}(prov)
		}
		wg.Wait()
	}

	// Step 4: Unified filter, confidence scoring & ranking (excluding previously rejected/failed fingerprints).
	rankedRaw := ScoreAndRankCandidates(s, missing, allCands)
	skipFP := make(map[string]bool)
	if hist, herr := e.db.ListSubscriptionCandidates(s.ID, ""); herr == nil {
		for _, hc := range hist {
			if hc.Status == "rejected" || hc.Status == "failed" {
				skipFP[hc.Fingerprint] = true
			}
		}
	}
	ranked := make([]Candidate, 0, len(rankedRaw))
	for _, rc := range rankedRaw {
		if skipFP[rc.Fingerprint] {
			continue
		}
		ranked = append(ranked, rc)
	}
	sum.NewCandidates = len(ranked)

	// Step 5 & 6: Policy decision (auto >= 0.85 / gray-zone AI review / ask_first or missing share cap).
	if len(ranked) > 0 {
		best := ranked[0]
		canAuto := s.AutoMode == "auto" && best.Confidence >= 0.85
		// Gray-zone tie check only between two distinct top candidates covering overlapping episodes.
		tieConflict := len(ranked) > 1 && ranked[1].Score >= best.Score-3.0 && ranked[1].URL != best.URL && episodesOverlap(best.Episodes, ranked[1].Episodes)
		if canAuto && !tieConflict {
			stored, _, _ := e.persistCandidate(best, "approved", "高置信度自动匹配")
			best.ID = stored.ID
			if err := e.executeCandidate(ctx, s, best, epMap); err != nil {
				sum.Errors = append(sum.Errors, err.Error())
				if errors.Is(err, storage.ErrShareChannelNotConfigured) {
					_ = e.db.UpdateCandidateDecision(stored.ID, "pending_approval", "目标存储未配置分享转存通道")
					sum.QueuedApproval++
				} else {
					_ = e.db.UpdateCandidateDecision(stored.ID, "failed", err.Error())
				}
			} else {
				_ = e.db.UpdateCandidateDecision(stored.ID, "executed", "自动执行成功")
				sum.AutoExecuted++
			}
		} else if s.AutoMode == "auto" && (best.Confidence >= 0.5 || tieConflict) {
			if _, isNew, _ := e.persistCandidate(best, "needs_ai_review", "灰区候选或多源冲突，等待 AI 裁决"); isNew {
				sum.QueuedReview++
				e.notifyFn(ctx, notify.Event{
					Type:  "needs_review",
					Title: fmt.Sprintf("《%s》发现待 AI 裁决候选", s.Title),
					Items: []string{fmt.Sprintf("%s（置信度 %.2f）", best.Title, best.Confidence)},
				})
			}
		} else {
			if _, isNew, _ := e.persistCandidate(best, "pending_approval", "等待人工确认转存"); isNew {
				sum.QueuedApproval++
				e.notifyFn(ctx, notify.Event{
					Type:  "needs_review",
					Title: fmt.Sprintf("《%s》发现新候选待确认", s.Title),
					Items: []string{best.Title},
				})
			}
		}
	}

	// Step 7: Advance window state machine & persist runtime status.
	epsAfter, _ := e.db.ListSubscriptionEpisodes(s.ID)
	ws, nr, nt, alertMissing := ComputeNextCheck(s, epsAfter, now, ov.ShowEnded)
	sum.WindowState = ws
	if !nt.IsZero() {
		sum.NextCheckAt = nt.UTC().Format(time.RFC3339)
	}
	nextStatus := ""
	if ws == "COMPLETED" {
		nextStatus = "completed"
	}
	lastErr := strings.Join(sum.Errors, "；")
	_ = e.db.UpdateSubscriptionRuntime(s.ID, nextStatus, ws, nr, nowStr, sum.NextCheckAt, lastErr)
	if alertMissing {
		e.notifyFn(ctx, notify.Event{
			Type:  "missing_alert",
			Title: fmt.Sprintf("《%s》超 48 小时仍缺集", s.Title),
			Items: []string{fmt.Sprintf("缺失集数：%v", missing)},
		})
	}
	return sum, nil
}

// ApproveCandidate executes a queued candidate manually or via AI decision.
func (e *Engine) ApproveCandidate(ctx context.Context, candID, note string) error {
	sc, err := e.db.GetSubscriptionCandidate(candID)
	if err != nil {
		return err
	}
	lock := e.subLock(sc.SubscriptionID)
	lock.Lock()
	defer lock.Unlock()
	sc, err = e.db.GetSubscriptionCandidate(candID)
	if err != nil {
		return err
	}
	if sc.Status == "executed" {
		return errors.New("该候选已执行完成，请勿重复批准")
	}
	s, err := e.db.GetSubscription(sc.SubscriptionID)
	if err != nil {
		return err
	}
	_, epMap, _ := e.reconcileDisk(ctx, s)
	c := Candidate{
		ID:             sc.ID,
		SubscriptionID: sc.SubscriptionID,
		Fingerprint:    sc.Fingerprint,
		Origin:         sc.Origin,
		OriginRef:      sc.OriginRef,
		Kind:           sc.Kind,
		Title:          sc.Title,
		URL:            sc.URL,
		PassCode:       sc.PassCode,
		InfoHash:       sc.InfoHash,
		ShareFileIDs:   sc.ShareFileIDs,
		Episodes:       sc.Episodes,
		HasChineseSub:  sc.HasZhSub,
		QualityRank:    sc.QualityRank,
		SizeBytes:      sc.SizeBytes,
	}
	if err := e.executeCandidate(ctx, s, c, epMap); err != nil {
		_ = e.db.UpdateCandidateDecision(sc.ID, "failed", err.Error())
		return err
	}
	if note == "" {
		note = "已批准并执行"
	}
	return e.db.UpdateCandidateDecision(sc.ID, "executed", note)
}

// RejectCandidate marks a candidate rejected with optional reason.
func (e *Engine) RejectCandidate(candID, note string) error {
	return e.db.UpdateCandidateDecision(candID, "rejected", note)
}

// PollOfflineJobs refreshes active offline download tasks and triggers downstream pipeline on completion.
func (e *Engine) PollOfflineJobs(ctx context.Context) {
	jobs, err := e.db.ListActiveOfflineJobs()
	if err != nil {
		return
	}
	for _, j := range jobs {
		if ctx.Err() != nil {
			return
		}
		lock := e.subLock(j.SubscriptionID)
		lock.Lock()
		// Timeout self-healing: offline jobs stuck for >48h are marked failed and rolled back to missing.
		if createdT, perr := time.Parse(time.RFC3339, j.CreatedAt); perr == nil && time.Since(createdT) > 48*time.Hour {
			_ = e.db.UpdateOfflineJob(j.ID, "failed", j.Progress, "离线任务超过 48 小时未完成，已超时回退待追更")
			if s, serr := e.db.GetSubscription(j.SubscriptionID); serr == nil {
				for _, ep := range j.Episodes {
					_ = e.db.SetEpisodeStatus(j.SubscriptionID, s.SeasonNum, ep, "missing")
				}
				e.notifyFn(ctx, notify.Event{
					Type:  "missing_alert",
					Title: fmt.Sprintf("《%s》离线任务超时，已退回待追更", s.Title),
					Items: []string{fmt.Sprintf("集数：%v", j.Episodes)},
				})
			}
			lock.Unlock()
			continue
		}
		_, drv, err := e.openStorage(j.StorageID)
		if err != nil {
			lock.Unlock()
			continue
		}
		od, ok := drv.(storage.OfflineDriver)
		if !ok {
			lock.Unlock()
			continue
		}
		tk, err := od.GetOfflineTask(ctx, j.RemoteTaskID)
		if err != nil {
			_ = e.db.UpdateOfflineJob(j.ID, j.Status, j.Progress, err.Error())
			lock.Unlock()
			continue
		}
		_ = e.db.UpdateOfflineJob(j.ID, tk.Status, tk.Progress, tk.ErrorMsg)
		if tk.Status == "failed" {
			s, serr := e.db.GetSubscription(j.SubscriptionID)
			for _, ep := range j.Episodes {
				_ = e.db.SetEpisodeStatus(j.SubscriptionID, s.SeasonNum, ep, "missing")
			}
			if serr == nil {
				e.notifyFn(ctx, notify.Event{
					Type:  "missing_alert",
					Title: fmt.Sprintf("《%s》离线任务失败，已退回待追更", s.Title),
					Items: []string{fmt.Sprintf("集数：%v · %s", j.Episodes, tk.ErrorMsg)},
				})
			}
			lock.Unlock()
			continue
		}
		if tk.Status == "completed" {
			s, serr := e.db.GetSubscription(j.SubscriptionID)
			if serr != nil {
				lock.Unlock()
				continue
			}
			// Preserve real qualityRank & hasZhSub from the originating candidate instead of hardcoding 1/s.ZhOnly.
			qr := 1
			hasZh := s.ZhOnly
			if j.CandidateID != "" {
				if cand, cerr := e.db.GetSubscriptionCandidate(j.CandidateID); cerr == nil {
					qr = cand.QualityRank
					hasZh = cand.HasZhSub
				}
			}
			_, afterMap, _ := e.reconcileDisk(ctx, s)
			for _, ep := range j.Episodes {
				landedPath := ""
				landedFID := tk.FileID
				var landedSize int64
				if afterEp, ok := afterMap[ep]; ok && afterEp.LandedPath != "" && afterEp.LandedPath != j.TargetDir {
					landedPath = afterEp.LandedPath
					if afterEp.LandedFileID != "" {
						landedFID = afterEp.LandedFileID
					}
					landedSize = afterEp.LandedSize
				}
				_ = e.db.MarkEpisodeVerified(s.ID, s.SeasonNum, ep, j.StorageID, landedPath, landedFID, landedSize, qr, hasZh, "offline")
			}
			_ = e.db.UpdateOfflineJob(j.ID, "archived", 100, "")
			epsAfter, _ := e.db.ListSubscriptionEpisodes(s.ID)
			ov, _ := ParseScheduleOverride(s.ScheduleOverrideJSON)
			now := time.Now().UTC()
			ws, nr, nt, _ := ComputeNextCheck(s, epsAfter, now, ov.ShowEnded)
			nextCheckStr := ""
			if !nt.IsZero() {
				nextCheckStr = nt.UTC().Format(time.RFC3339)
			}
			nextStatus := ""
			if ws == "COMPLETED" {
				nextStatus = "completed"
			}
			_ = e.db.UpdateSubscriptionRuntime(s.ID, nextStatus, ws, nr, now.Format(time.RFC3339), nextCheckStr, "")
			if s.LinkedPipelineID != "" && e.runner != nil {
				subpath := e.computePipelineSubpath(s.LinkedPipelineID, j.TargetDir)
				_, _ = e.runner.Run(context.Background(), s.LinkedPipelineID, "subscription", subpath, false, false)
			}
			e.notifyFn(ctx, notify.Event{
				Type:  "new_episodes",
				Title: fmt.Sprintf("《%s》离线任务已完成", s.Title),
				Items: []string{fmt.Sprintf("集数：%v", j.Episodes)},
			})
		}
		lock.Unlock()
	}
}

// IngestTGMessage handles push notifications from Tencent Cloud tg-search-bridge watcher.
func (e *Engine) IngestTGMessage(ctx context.Context, chatRef, msgID, text string) ([]string, error) {
	cands := ParseTGMessage(chatRef, msgID, text)
	if len(cands) == 0 {
		return nil, nil
	}
	subs, err := e.db.ListSubscriptions()
	if err != nil {
		return nil, err
	}
	lowText := strings.ToLower(text)
	var matched []string
	for _, s := range subs {
		if s.Status != "airing" {
			continue
		}
		hit := strings.Contains(lowText, strings.ToLower(s.Title))
		if !hit {
			for _, al := range s.Aliases {
				if t := strings.TrimSpace(al); t != "" && strings.Contains(lowText, strings.ToLower(t)) {
					hit = true
					break
				}
			}
		}
		if !hit {
			continue
		}
		matched = append(matched, s.ID)
		// Directly persist matched parsed candidates instead of throwing them away.
		subCopy := s
		for _, cand := range cands {
			cCopy := cand
			cCopy.SubscriptionID = subCopy.ID
			cCopy.Fingerprint = cand.Fingerprint + ":" + subCopy.ID
			ranked := ScoreAndRankCandidates(subCopy, nil, []Candidate{cCopy})
			if len(ranked) == 0 {
				continue
			}
			best := ranked[0]
			initStatus := "pending_approval"
			note := "来自 TG 实时推送候选"
			if subCopy.AutoMode == "auto" && best.Confidence >= 0.5 && best.Confidence < 0.85 {
				initStatus = "needs_ai_review"
				note = "来自 TG 推送灰区候选，等待 AI 裁决"
			}
			_, _, _ = e.persistCandidate(best, initStatus, note)
		}
		sid := s.ID
		go func() {
			e.ingestSem <- struct{}{}
			defer func() { <-e.ingestSem }()
			bgCtx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			_, _ = e.CheckOne(bgCtx, sid, "tg_push")
		}()
	}
	return matched, nil
}

// RunDueChecks runs CheckOne for all due airing subscriptions with bounded concurrency (2).
func (e *Engine) RunDueChecks(ctx context.Context) {
	due, err := e.db.ListDueSubscriptions(time.Now().UTC().Format(time.RFC3339))
	if err != nil || len(due) == 0 {
		return
	}
	sem := make(chan struct{}, 2)
	var wg sync.WaitGroup
	for _, s := range due {
		if ctx.Err() != nil {
			break
		}
		sem <- struct{}{}
		wg.Add(1)
		go func(id string) {
			defer func() { <-sem; wg.Done() }()
			_, _ = e.CheckOne(ctx, id, "schedule")
		}(s.ID)
	}
	wg.Wait()
}

// SyncAllSchedules refreshes release calendars for all airing subscriptions.
func (e *Engine) SyncAllSchedules(ctx context.Context) {
	subs, err := e.db.ListSubscriptions()
	if err != nil {
		return
	}
	for _, s := range subs {
		if ctx.Err() != nil {
			return
		}
		if s.Status == "airing" {
			_, _ = SyncSubscriptionSchedule(ctx, e.db, s)
		}
	}
}

// HealthStatus returns live provider health (including the active hgeme circuit breaker state).
func (e *Engine) HealthStatus(ctx context.Context) map[string]any {
	out := make([]ProviderHealth, 0, len(e.providers))
	res := map[string]any{}
	for _, p := range e.providers {
		h := p.Health(ctx)
		out = append(out, h)
		res[p.Name()] = h
	}
	res["providers"] = out
	return res
}

// RunHealthAudit probes discovery providers and enabled cloud storages, alerting on unhealthy channels.
func (e *Engine) RunHealthAudit(ctx context.Context) {
	var warns []string
	for _, p := range e.providers {
		h := p.Health(ctx)
		if !h.Healthy && h.Detail != "" && !strings.Contains(h.Detail, "未配置") {
			warns = append(warns, fmt.Sprintf("%s：%s", h.Name, h.Detail))
		}
	}
	if sts, err := e.db.ListStorages(true); err == nil {
		for _, st := range sts {
			if !st.Enabled || (st.DriverType != "guangya" && st.DriverType != "pan123" && st.DriverType != "pan123_oauth") {
				continue
			}
			drv, oerr := e.driverOpener(st)
			if oerr != nil {
				warns = append(warns, fmt.Sprintf("存储「%s」：%s", st.Name, oerr.Error()))
				continue
			}
			pctx, cancel := context.WithTimeout(ctx, 8*time.Second)
			_, perr := drv.Ping(pctx)
			cancel()
			if perr != nil {
				warns = append(warns, fmt.Sprintf("存储「%s」：%s", st.Name, perr.Error()))
			}
		}
	}
	if len(warns) > 0 {
		e.notifyFn(ctx, notify.Event{
			Type:  "credential_warn",
			Title: "订阅与云盘通道健康告警",
			Items: warns,
		})
	}
}

// SearchAllSources performs an immediate cross-source search across all registered providers.
func (e *Engine) SearchAllSources(ctx context.Context, q SearchQuery) ([]Candidate, []string) {
	var mu sync.Mutex
	var all []Candidate
	var errs []string
	var wg sync.WaitGroup
	for _, p := range e.providers {
		wg.Add(1)
		go func(prov SearchProvider) {
			defer wg.Done()
			res, err := prov.Search(ctx, q)
			mu.Lock()
			if err != nil {
				errs = append(errs, prov.Name()+": "+err.Error())
			}
			all = append(all, res...)
			mu.Unlock()
		}(p)
	}
	wg.Wait()
	return all, errs
}
