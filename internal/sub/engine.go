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
	db            *store.DB
	runner        *engine.Runner
	registry      *ProviderRegistry
	providers     []SearchProvider
	driverOpener  func(st store.Storage) (storage.Driver, error)
	notifyFn      func(ctx context.Context, ev notify.Event)
	scrapeCache     *magnetScrapeCache
	scrapeCacheOnce sync.Once
	magnetProbeFn MagnetProbeFunc

	lockMu             sync.Mutex
	subLocks           map[string]*subLockEntry
	ingestSem          chan struct{}
	ingestMu           sync.Mutex
	ingestGen          uint64
	ingestActive       map[string]uint64
	ingestSeeds        map[string][]Candidate
	cascadeMu          sync.Mutex
	cascadeTimers      map[string]*time.Timer
	cascadeDebounce    time.Duration
	drainMu            sync.Mutex
	drainGen           uint64
	drainingDone       chan struct{}
	stopMu             sync.RWMutex
	stopped            bool
	permanentlyStopped bool
	baseCtx            context.Context
	baseCancel         context.CancelFunc
	wg                 sync.WaitGroup
}

// NewEngine wires up a subscription Engine with default TG + hgeme providers and quiet notifier.
func NewEngine(db *store.DB, runner *engine.Runner, driverOpener func(st store.Storage) (storage.Driver, error)) *Engine {
	baseCtx, baseCancel := context.WithCancel(context.Background())
	e := &Engine{
		db:              db,
		runner:          runner,
		driverOpener:    driverOpener,
		scrapeCache:     newMagnetScrapeCache(defaultMagnetScrapeTTL, 512),
		subLocks:        make(map[string]*subLockEntry),
		ingestSem:       make(chan struct{}, 2),
		ingestActive:    make(map[string]uint64),
		ingestSeeds:     make(map[string][]Candidate),
		cascadeTimers:   make(map[string]*time.Timer),
		cascadeDebounce: 3 * time.Second,
		baseCtx:         baseCtx,
		baseCancel:      baseCancel,
	}
	if e.driverOpener == nil {
		e.driverOpener = func(st store.Storage) (storage.Driver, error) {
			return storage.OpenDriverWithDB(db, st)
		}
	}
	e.notifyFn = func(_ context.Context, ev notify.Event) {
		sys, _ := db.GetSystemSettings()
		notify.SendAsync(notify.Config{
			WebhookURL: sys.NotifyWebhookURL,
			MuseURL:    sys.NotifyMuseURL,
			MuseChatID: sys.NotifyMuseChatID,
			TGBotToken: sys.NotifyTGBotToken,
			TGChatID:   sys.NotifyTGChatID,
			ProxyURL:   sys.ProxyURL,
		}, ev)
	}
	tgProv := NewTGSearchProvider(db)
	onAntiBot := func(reason string, cooldown time.Duration) {
		e.stopMu.RLock()
		if e.stopped || e.permanentlyStopped {
			e.stopMu.RUnlock()
			return
		}
		bCtx := e.baseCtx
		e.wg.Add(1)
		e.stopMu.RUnlock()
		go func() {
			defer e.wg.Done()
			if bCtx == nil {
				bCtx = context.Background()
			}
			nctx, cancel := context.WithTimeout(bCtx, 10*time.Second)
			defer cancel()
			e.notifyFn(nctx, notify.Event{
				Type:  "anti_bot_trip",
				Title: "观影触发反爬保护已熔断",
				Items: []string{reason, fmt.Sprintf("冷却时间：%s", cooldown)},
			})
		}()
	}
	hgProv := NewHgemeProvider(db, onAntiBot)
	gyingProv := NewGyingProvider(db, hgProv, onAntiBot)
	btbtlbProv := NewBtbtlbProvider(db)
	seedhubProv := NewSeedHubProvider(db)
	aipanProv := NewAipanProvider(db)
	nyaaProv := NewNyaaProvider(db)

	e.providers = []SearchProvider{tgProv, gyingProv, aipanProv, btbtlbProv, seedhubProv, nyaaProv}
	e.registry = NewProviderRegistry()
	e.registry.SetDB(db)
	e.registry.Register(ProviderDescriptor{ID: "tg", PluginID: "ext_src_tg", Name: "Telegram频道", Kinds: []string{"share_guangya", "share_123", "rapid", "magnet"}, SupportsSubs: true, MinIntervalS: 1}, tgProv)
	e.registry.Register(ProviderDescriptor{ID: "gying", PluginID: "ext_src_gying", Name: "观影", Kinds: []string{"share_guangya", "share_123", "magnet"}, SupportsSubs: false, MinIntervalS: 3}, gyingProv)
	e.registry.Register(ProviderDescriptor{ID: "aipan", PluginID: "ext_src_aipan", Name: "爱盘", Kinds: []string{"magnet", "share_guangya", "share_123"}, SupportsSubs: false, MinIntervalS: 2}, aipanProv)
	e.registry.Register(ProviderDescriptor{ID: "btbtlb", PluginID: "ext_src_btbtlb", Name: "两个BT", Kinds: []string{"share_123", "magnet"}, SupportsSubs: false, MinIntervalS: 3}, btbtlbProv)
	e.registry.Register(ProviderDescriptor{ID: "seedhub", PluginID: "ext_src_seedhub", Name: "SeedHub", Kinds: []string{"share_123", "share_guangya", "magnet"}, SupportsSubs: false, MinIntervalS: 3}, seedhubProv)
	e.registry.Register(ProviderDescriptor{ID: "nyaa", PluginID: "ext_src_nyaa", Name: "Nyaa 动漫", Kinds: []string{"magnet"}, SupportsSubs: false, MinIntervalS: 3}, nyaaProv)
	return e
}

// RegisterProvider adds a pluggable discovery site to the engine registry (for future extensions).
func (e *Engine) RegisterProvider(desc ProviderDescriptor, p SearchProvider) {
	if e.registry == nil {
		e.registry = NewProviderRegistry()
		e.registry.SetDB(e.db)
	}
	e.registry.Register(desc, p)
	e.providers = e.registry.Providers()
}

// ListProviders returns all registered discovery sites with live health and cooldown status.
func (e *Engine) ListProviders(ctx context.Context) []ProviderStatus {
	if e.registry == nil {
		return nil
	}
	return e.registry.Statuses(ctx)
}

// SetProviders overrides discovery providers (primarily for unit tests or custom plugins).
func (e *Engine) SetProviders(ps ...SearchProvider) {
	e.providers = ps
	reg := NewProviderRegistry()
	reg.SetDB(e.db)
	for _, p := range ps {
		reg.Register(ProviderDescriptor{ID: p.Name(), Name: p.Name(), Kinds: []string{"share_guangya", "share_123", "rapid", "magnet"}}, p)
	}
	e.registry = reg
}

// SetNotifier overrides outbound notification delivery (for tests).
func (e *Engine) SetNotifier(fn func(context.Context, notify.Event)) { e.notifyFn = fn }

// ReleaseSubLock drops the per-subscription mutex entry only when no goroutine holds or awaits it.
func (e *Engine) ReleaseSubLock(subID string) {
	e.lockMu.Lock()
	defer e.lockMu.Unlock()
	if ent, ok := e.subLocks[subID]; ok && ent.refs <= 0 {
		delete(e.subLocks, subID)
	}
}

// Stop cancels all pending debounced cascade timers and in-flight TG ingest goroutines.
func (e *Engine) Stop() {
	e.StopWithContext(context.Background())
}

// StopWithContext halts new background subscription work and waits for active goroutines up to ctx.
func (e *Engine) StopWithContext(ctx context.Context) {
	e.stopMu.Lock()
	e.stopped = true
	e.permanentlyStopped = true
	cancel := e.baseCancel
	e.stopMu.Unlock()
	if cancel != nil {
		cancel()
	}
	e.cascadeMu.Lock()
	for k, t := range e.cascadeTimers {
		t.Stop()
		delete(e.cascadeTimers, k)
	}
	e.cascadeMu.Unlock()
	done := make(chan struct{})
	go func() {
		e.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// ResetProviderStates clears in-memory provider cooldown budgets and anti-bot circuit breakers
// (used after backup restore so rolled-back healthy configs are not stalled by stale failures).
func (e *Engine) ResetProviderStates() {
	if e.registry != nil && e.registry.budget != nil {
		e.registry.budget.Reset()
	}
	for _, p := range e.providers {
		switch tp := p.(type) {
		case *HgemeProvider:
			if tp != nil {
				tp.ResetCircuit()
			}
		case *GyingProvider:
			if tp != nil {
				tp.ResetSession()
			}
		case *TGSearchProvider:
			if tp != nil {
				tp.ResetCache()
			}
		case *BtbtlbProvider:
			if tp != nil {
				tp.ResetCache()
			}
		case *SeedHubProvider:
			if tp != nil {
				tp.ResetCache()
			}
		case *AipanProvider:
			if tp != nil {
				tp.ResetCache()
			}
		case *NyaaProvider:
			if tp != nil {
				tp.ResetCache()
			}
		}
	}
}

// TestProvider executes a direct live test search against one registered discovery site.
func (e *Engine) TestProvider(ctx context.Context, providerID, keyword string, limit int) ([]Candidate, int64, error) {
	pid := strings.ToLower(strings.TrimSpace(providerID))
	if pid == "hgeme" {
		pid = "gying"
	}
	kw := strings.TrimSpace(keyword)
	if kw == "" {
		return nil, 0, fmt.Errorf("请输入测试关键词")
	}
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	var target SearchProvider
	for _, p := range e.providers {
		if strings.EqualFold(p.Name(), pid) {
			target = p
			break
		}
	}
	if target == nil {
		return nil, 0, fmt.Errorf("未找到搜索站点：%s", providerID)
	}
	start := time.Now()
	tq := SearchQuery{
		Keyword:    kw,
		Limit:      limit,
		DirectTest: true,
	}
	cands, err := target.Search(ctx, tq)
	durMs := time.Since(start).Milliseconds()
	if err == nil && len(cands) > 0 {
		cands = dedupeCandidates(cands)
		cands = e.EnrichMagnetActivity(ctx, tq, cands, nil)
		cands, _ = FilterAndScoreSearchCandidates(tq, cands)
	}
	return cands, durMs, err
}

// LoginGying performs an explicit PoW-assisted login for the Gying provider and persists cookies.
func (e *Engine) LoginGying(ctx context.Context) (int, int64, error) {
	for _, p := range e.providers {
		if gp, ok := p.(*GyingProvider); ok {
			start := time.Now()
			cnt, err := gp.Login(ctx)
			return cnt, time.Since(start).Milliseconds(), err
		}
	}
	return 0, 0, fmt.Errorf("未找到观影搜索插件")
}

// SolveSeedHubCF calls the configured headless browser CF solver for SeedHub and persists Cookie/UA.
func (e *Engine) SolveSeedHubCF(ctx context.Context) (int, bool, int64, error) {
	for _, p := range e.providers {
		if sp, ok := p.(*SeedHubProvider); ok {
			start := time.Now()
			cnt, hasClearance, err := sp.SolveCF(ctx)
			return cnt, hasClearance, time.Since(start).Milliseconds(), err
		}
	}
	return 0, false, 0, fmt.Errorf("未找到 SeedHub 搜索插件")
}

// SolveAipanCF calls the configured headless browser CF solver for Aipan and persists Cookie/UA.
func (e *Engine) SolveAipanCF(ctx context.Context) (int, bool, int64, error) {
	for _, p := range e.providers {
		if ap, ok := p.(*AipanProvider); ok {
			start := time.Now()
			cnt, hasClearance, err := ap.SolveCF(ctx)
			return cnt, hasClearance, time.Since(start).Milliseconds(), err
		}
	}
	return 0, false, 0, fmt.Errorf("未找到爱盘搜索插件")
}

// PollTGPublicChannels polls enabled public Telegram channels for new posts and routes them into IngestTGMessage.
func (e *Engine) PollTGPublicChannels(ctx context.Context) {
	_, _, _ = e.PollTGPublicChannelsWithStats(ctx)
}

// PollTGPublicChannelsWithStats runs one public channel poll and returns (polledCount, newPosts, err).
func (e *Engine) PollTGPublicChannelsWithStats(ctx context.Context) (int, int, error) {
	opCtx, done, ok := e.trackOp(ctx)
	if !ok {
		return 0, 0, nil
	}
	defer done()
	ctx = opCtx
	e.stopMu.RLock()
	stopped := e.stopped || e.permanentlyStopped
	e.stopMu.RUnlock()
	if stopped {
		return 0, 0, nil
	}
	return PollPublicChannels(ctx, e.db, func(c context.Context, chatRef, msgID, text string) error {
		_, err := e.IngestTGMessage(c, chatRef, msgID, text)
		return err
	})
}

// PauseAndDrain stops accepting new async subscription work, cancels pending timers,
// and waits up to 5s for in-flight workers on a single reused WaitGroup waiter channel.
// On success, the engine stays paused (stopped=true) until Resume() is called.
func (e *Engine) PauseAndDrain() error {
	e.drainMu.Lock()
	defer e.drainMu.Unlock()
	e.drainGen++
	myGen := e.drainGen

	e.stopMu.Lock()
	if e.permanentlyStopped {
		e.stopMu.Unlock()
		return errors.New("订阅引擎已永久停止")
	}
	e.stopped = true
	cancel := e.baseCancel
	e.stopMu.Unlock()
	if cancel != nil {
		cancel()
	}

	e.cascadeMu.Lock()
	for k, t := range e.cascadeTimers {
		t.Stop()
		delete(e.cascadeTimers, k)
	}
	e.cascadeMu.Unlock()

	if e.drainingDone == nil {
		ch := make(chan struct{})
		e.drainingDone = ch
		go func(c chan struct{}) {
			e.wg.Wait()
			close(c)
		}(ch)
	}
	done := e.drainingDone
	timer := time.NewTimer(5 * time.Second)
	select {
	case <-done:
		timer.Stop()
		e.drainingDone = nil
	case <-timer.C:
		go func(gen uint64, waitDone <-chan struct{}) {
			<-waitDone
			e.drainMu.Lock()
			if e.drainGen != gen {
				e.drainMu.Unlock()
				return
			}
			e.drainingDone = nil
			e.ingestMu.Lock()
			e.ingestSeeds = make(map[string][]Candidate)
			e.ingestActive = make(map[string]uint64)
			e.ingestMu.Unlock()
			e.stopMu.Lock()
			if !e.permanentlyStopped {
				e.baseCtx, e.baseCancel = context.WithCancel(context.Background())
				e.stopped = false
			}
			e.stopMu.Unlock()
			e.drainMu.Unlock()
		}(myGen, done)
		return errors.New("订阅引擎仍有在途任务未排空，已中止恢复以防并发写库")
	}

	e.ingestMu.Lock()
	e.ingestSeeds = make(map[string][]Candidate)
	e.ingestActive = make(map[string]uint64)
	e.ingestMu.Unlock()
	return nil
}

// Resume restarts async subscription work after PauseAndDrain completes.
func (e *Engine) Resume() {
	e.drainMu.Lock()
	defer e.drainMu.Unlock()
	if e.drainingDone != nil {
		return
	}
	e.drainGen++
	e.stopMu.Lock()
	if !e.permanentlyStopped && e.stopped {
		e.baseCtx, e.baseCancel = context.WithCancel(context.Background())
		e.stopped = false
	}
	e.stopMu.Unlock()
}

// DrainAndReset cancels pending cascade timers, waits for in-flight workers to drain,
// and immediately resumes the engine (kept for standalone drain callers/tests).
func (e *Engine) DrainAndReset() error {
	if err := e.PauseAndDrain(); err != nil {
		return err
	}
	e.Resume()
	return nil
}

func (e *Engine) scheduleCascade(pipelineID, subpath string) {
	if pipelineID == "" || e.runner == nil {
		return
	}
	if e.cascadeDebounce <= 0 {
		e.stopMu.RLock()
		if e.stopped {
			e.stopMu.RUnlock()
			return
		}
		e.wg.Add(1)
		bCtx := e.baseCtx
		e.stopMu.RUnlock()
		defer e.wg.Done()
		if bCtx == nil {
			bCtx = context.Background()
		}
		if _, err := e.runner.Run(bCtx, pipelineID, "subscription", subpath, false, false); err != nil {
			log.Printf("subscription cascade run warning (%s): %v", pipelineID, err)
		}
		return
	}
	key := pipelineID + "|" + subpath
	e.stopMu.RLock()
	if e.stopped {
		e.stopMu.RUnlock()
		return
	}
	e.cascadeMu.Lock()
	if e.cascadeTimers == nil {
		e.cascadeTimers = make(map[string]*time.Timer)
	}
	if t, ok := e.cascadeTimers[key]; ok {
		t.Stop()
	}
	var self *time.Timer
	self = time.AfterFunc(e.cascadeDebounce, func() {
		e.stopMu.RLock()
		if e.stopped {
			e.stopMu.RUnlock()
			return
		}
		e.wg.Add(1)
		cbCtx := e.baseCtx
		e.stopMu.RUnlock()
		defer e.wg.Done()
		e.cascadeMu.Lock()
		if e.cascadeTimers[key] == self {
			delete(e.cascadeTimers, key)
		}
		e.cascadeMu.Unlock()
		if cbCtx == nil {
			cbCtx = context.Background()
		}
		if _, err := e.runner.Run(cbCtx, pipelineID, "subscription", subpath, false, false); err != nil {
			log.Printf("subscription cascade run warning (%s): %v", pipelineID, err)
		}
	})
	e.cascadeTimers[key] = self
	e.cascadeMu.Unlock()
	e.stopMu.RUnlock()
}

func seasonHintWithPath(name, fullPath string) (int, bool) {
	if sh, ok := ExtractSeasonHintExplicit(name); ok {
		return sh, true
	}
	if fullPath != "" {
		return ExtractSeasonHintExplicit(fullPath)
	}
	return 0, false
}

func isSingleVideoMediaType(mt string) bool {
	switch strings.ToLower(strings.TrimSpace(mt)) {
	case "movie", "adult":
		return true
	default:
		return false
	}
}

func extractEntryEpisodes(s store.Subscription, name string) []int {
	if isSingleVideoMediaType(s.MediaType) {
		if matchMovieTitle(name, s) {
			return []int{1}
		}
		return nil
	}
	if strings.TrimSpace(s.CustomWords) != "" {
		cleaned, epOff := ApplyCustomWords(name, s.CustomWords)
		target := name
		if strings.TrimSpace(cleaned) != "" {
			target = cleaned
		}
		eps := ExtractEpisodes(target)
		if epOff == 0 || len(eps) == 0 {
			return eps
		}
		seen := make(map[int]bool, len(eps))
		out := make([]int, 0, len(eps))
		for _, ep := range eps {
			if ne := ep + epOff; ne > 0 && ne <= 2000 && !seen[ne] {
				seen[ne] = true
				out = append(out, ne)
			}
		}
		sort.Ints(out)
		return out
	}
	return ExtractEpisodes(name)
}

func isSharedOldFile(prevEps map[int]store.SubscriptionEpisode, upgradedEpSet map[int]bool, oldSID, oldPath string) bool {
	if oldPath == "" {
		return false
	}
	for epNum, ep := range prevEps {
		if upgradedEpSet[epNum] || ep.Status != "verified" {
			continue
		}
		if ep.TargetStorageID == oldSID && ep.LandedPath == oldPath {
			return true
		}
	}
	return false
}

func matchNewlyLandedEp(s store.Subscription, season, ep int, newlyLanded []storage.Entry, prevPath string, hasPrev, sameStorage bool) (string, string, int64) {
	for _, it := range newlyLanded {
		if !IsVideoFileName(it.Name) || IsJunkMediaName(it.Name) {
			continue
		}
		if !isSingleVideoMediaType(s.MediaType) {
			if sh, ok := seasonHintWithPath(it.Name, it.Path); ok && sh != season {
				continue
			}
		}
		if hasPrev && sameStorage && it.Path == prevPath {
			continue
		}
		for _, matchedEp := range extractEntryEpisodes(s, it.Name) {
			if matchedEp == ep {
				return it.Path, it.FileID, it.SizeByte
			}
		}
	}
	return "", "", 0
}

func (e *Engine) scanStorageDirForEpisodes(ctx context.Context, s store.Subscription, sid, dst string) []storage.Entry {
	if sid == "" || dst == "" {
		return nil
	}
	_, drv, err := e.openStorage(sid)
	if err != nil {
		return nil
	}
	type dirNode struct {
		p     string
		depth int
	}
	queue := []dirNode{{p: dst, depth: 0}}
	visited := make(map[string]bool)
	var out []storage.Entry
	for len(queue) > 0 && len(out) < 2000 {
		cur := queue[0]
		queue = queue[1:]
		if visited[cur.p] {
			continue
		}
		visited[cur.p] = true
		items, lerr := drv.List(ctx, cur.p)
		if lerr != nil {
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
			if IsVideoFileName(it.Name) && !IsJunkMediaName(it.Name) {
				out = append(out, it)
			}
		}
	}
	return out
}

func (e *Engine) hasOtherActiveOrSucceededSiblingOfflineJob(subID, jobID, candID string) bool {
	if candID == "" {
		return false
	}
	jobs, err := e.db.ListOfflineJobsBySubscription(subID, 100)
	if err != nil {
		return false
	}
	for _, other := range jobs {
		if other.ID == jobID || other.CandidateID != candID {
			continue
		}
		if other.Status != "failed" {
			return true
		}
	}
	return false
}

const maxDirSnapshotEntries = 2000

func (e *Engine) snapshotDirEntries(ctx context.Context, drv storage.Driver, rootDir string, maxDepth int) (map[string]bool, bool) {
	out := make(map[string]bool)
	if drv == nil || strings.TrimSpace(rootDir) == "" {
		return out, false
	}
	type node struct {
		p     string
		depth int
	}
	queue := []node{{p: rootDir, depth: 0}}
	visited := make(map[string]bool)
	seen := 0
	truncated := false
	for len(queue) > 0 {
		if seen >= maxDirSnapshotEntries {
			truncated = true
			break
		}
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
			seen++
			if seen > maxDirSnapshotEntries {
				truncated = true
				break
			}
			if it.IsDir {
				low := strings.ToLower(it.Name)
				if cur.depth < maxDepth && low != "@eadir" && low != "#recycle" && low != ".git" {
					queue = append(queue, node{p: it.Path, depth: cur.depth + 1})
				}
				continue
			}
			out[it.Path] = true
		}
		if truncated {
			break
		}
	}
	return out, truncated
}

func (e *Engine) listNewDirEntries(ctx context.Context, drv storage.Driver, rootDir string, maxDepth int, before map[string]bool) ([]storage.Entry, bool) {
	if drv == nil || strings.TrimSpace(rootDir) == "" {
		return nil, false
	}
	type node struct {
		p     string
		depth int
	}
	queue := []node{{p: rootDir, depth: 0}}
	visited := make(map[string]bool)
	var added []storage.Entry
	seen := 0
	truncated := false
	for len(queue) > 0 {
		if seen >= maxDirSnapshotEntries {
			truncated = true
			break
		}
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
			seen++
			if seen > maxDirSnapshotEntries {
				truncated = true
				break
			}
			if it.IsDir {
				low := strings.ToLower(it.Name)
				if cur.depth < maxDepth && low != "@eadir" && low != "#recycle" && low != ".git" {
					queue = append(queue, node{p: it.Path, depth: cur.depth + 1})
				}
				continue
			}
			if !before[it.Path] {
				added = append(added, it)
			}
		}
		if truncated {
			break
		}
	}
	return added, truncated
}

func normalizeCandidateEpisodes(s store.Subscription, eps []int) []int {
	if len(eps) == 0 && isSingleVideoMediaType(s.MediaType) {
		return []int{1}
	}
	return eps
}

func matchMovieTitle(fileName string, s store.Subscription) bool {
	if s.Year > 0 {
		if years := extractTitleYears(fileName); len(years) > 0 {
			yearOK := false
			for _, y := range years {
				diff := y - s.Year
				if diff < 0 {
					diff = -diff
				}
				if diff <= 1 {
					yearOK = true
					break
				}
			}
			if !yearOK {
				return false
			}
		}
	}
	if s.Title != "" && matchTitleBoundary(fileName, s.Title) {
		return true
	}
	for _, al := range s.Aliases {
		if len([]rune(strings.TrimSpace(al))) >= 2 && matchTitleBoundary(fileName, al) {
			return true
		}
	}
	return false
}

type subLockEntry struct {
	mu   sync.Mutex
	refs int
}

// WithSubLock executes fn while holding the per-subscription mutex to prevent concurrent read-modify-write races.
func (e *Engine) WithSubLock(subID string, fn func() error) error {
	_, done, ok := e.trackOp(context.Background())
	if !ok {
		return errors.New("订阅引擎已停止")
	}
	defer done()
	unlock := e.acquireSubLock(subID)
	defer unlock()
	return fn()
}

func (e *Engine) acquireSubLock(subID string) func() {
	e.lockMu.Lock()
	if e.subLocks == nil {
		e.subLocks = make(map[string]*subLockEntry)
	}
	ent, ok := e.subLocks[subID]
	if !ok {
		ent = &subLockEntry{}
		e.subLocks[subID] = ent
	}
	ent.refs++
	e.lockMu.Unlock()

	ent.mu.Lock()
	return func() {
		ent.mu.Unlock()
		e.lockMu.Lock()
		ent.refs--
		if ent.refs <= 0 && e.subLocks[subID] == ent {
			delete(e.subLocks, subID)
		}
		e.lockMu.Unlock()
	}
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
		if candKind == "rapid" {
			if caps.CanRapidUpload {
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
	season := effectiveSeasonNum(s)
	ruleSet := e.effectiveRuleSet(s)
	eps, _ := e.db.ListSubscriptionEpisodes(s.ID)
	epMap := make(map[int]store.SubscriptionEpisode, len(eps))
	for _, ep := range eps {
		if ep.SeasonNum > 0 && ep.SeasonNum != season {
			continue
		}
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
			if !isSingleVideoMediaType(s.MediaType) {
				if sh, ok := seasonHintWithPath(it.Name, it.Path); ok && sh != season {
					continue
				}
			}
			foundEps := extractEntryEpisodes(s, it.Name)
			if len(foundEps) == 0 {
				continue
			}
			qr := DetectQualityRank(it.Name)
			zh := DetectChineseSub(it.Name)
			filePrio := FallbackPriority(qr, zh)
			if ruleSet != nil && !ruleSet.Empty() {
				if matched, _, _, prio := ruleSet.Evaluate(it.Name, s.OriginalLang); matched {
					filePrio = prio
				} else {
					filePrio = 1
				}
			}
			for _, en := range foundEps {
				cur, exists := epMap[en]
				curPrio := cur.Priority
				if curPrio <= 0 {
					if ruleSet != nil && !ruleSet.Empty() {
						curPrio = 1
					} else {
						curPrio = FallbackPriority(cur.QualityRank, cur.HasZhSub)
					}
				}
				shouldUpdate := !exists || cur.Status != "verified" || (s.AllowUpgrade && (filePrio > curPrio || (ruleSet == nil && isStrictUpgrade(qr, zh, cur.QualityRank, cur.HasZhSub))))
				if !shouldUpdate {
					continue
				}
				_ = e.db.MarkEpisodeVerifiedWithPriority(s.ID, season, en, sid, it.Path, it.FileID, it.SizeByte, qr, zh, filePrio, "reconcile")
				reconciled++
				updated := cur
				updated.EpisodeNum = en
				updated.SeasonNum = season
				updated.Status = "verified"
				updated.TargetStorageID = sid
				updated.LandedPath = it.Path
				updated.LandedFileID = it.FileID
				updated.LandedSize = it.SizeByte
				updated.QualityRank = qr
				updated.HasZhSub = zh
				updated.Priority = filePrio
				epMap[en] = updated
			}
		}
	}
	scanTarget(s.PrimaryStorageID, s.PrimaryDstPath)
	if s.SecondaryStorageID != "" {
		scanTarget(s.SecondaryStorageID, s.SecondaryDstPath)
	}
	// Self-heal async share copies stuck in "saved" for more than 24h without appearing on disk.
	for epNum, ep := range epMap {
		if ep.Status == "saved" && ep.UpdatedAt != "" {
			if ut, perr := time.Parse(time.RFC3339, ep.UpdatedAt); perr == nil && time.Since(ut) > 24*time.Hour {
				_ = e.db.SetEpisodeStatus(s.ID, season, epNum, "missing")
				ep.Status = "missing"
				epMap[epNum] = ep
			}
		}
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
			errs = append(errs, "老源缺少可用存储："+engine.SanitizeErrForLog(err))
			continue
		}
		sd, ok := drv.(storage.ShareDriver)
		if !ok {
			continue
		}
		ref, err := sd.ParseShareURL(src.SourceURL, src.PassCode)
		if err != nil {
			_ = e.db.UpdateSubscriptionSourceState(src.ID, "expired", src.SnapshotJSON, src.FailCount+1, now, src.LastNewItemAt, engine.SanitizeErrForLog(err))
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
			sanErr := engine.SanitizeErrForLog(err)
			_ = e.db.UpdateSubscriptionSourceState(src.ID, newStatus, src.SnapshotJSON, fails, now, src.LastNewItemAt, sanErr)
			errs = append(errs, fmt.Sprintf("老源失败(%s): %s", src.SourceType, sanErr))
			if newStatus == "expired" {
				e.notifyFn(ctx, notify.Event{
					Type:  "source_expired",
					Title: fmt.Sprintf("《%s》老源已失效", s.Title),
					Items: []string{store.SanitizeURLSecrets(src.SourceURL), engine.SanitizeErrForLog(err)},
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
		season := effectiveSeasonNum(s)
		for _, ent := range res.Entries {
			if ent.IsDir || !IsVideoFileName(ent.Name) || IsJunkMediaName(ent.Name) {
				continue
			}
			if !isSingleVideoMediaType(s.MediaType) {
				if sh, ok := seasonHintWithPath(ent.Name, ent.RelPath); ok && sh != season {
					continue
				}
			}
			eps := normalizeCandidateEpisodes(s, extractEntryEpisodes(s, ent.Name))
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
	rawMeta := make(map[string]any, len(c.RawMeta)+2)
	for k, v := range c.RawMeta {
		rawMeta[k] = v
	}
	if c.RulePriority > 0 {
		rawMeta["rulePriority"] = c.RulePriority
	}
	if c.MatchedTier > 0 {
		rawMeta["matchedTier"] = c.MatchedTier
	}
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
		RawMeta:        rawMeta,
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

// canUpgradeEpisode returns true if a candidate may replace prev (non-verified, higher priority, or strict quality/sub upgrade).
func canUpgradeEpisode(allowUpgrade bool, candPrio, candQR int, candHasZh bool, prev store.SubscriptionEpisode) bool {
	if prev.Status != "verified" {
		return true
	}
	if !allowUpgrade {
		return false
	}
	prevPrio := prev.Priority
	if prevPrio <= 0 {
		prevPrio = FallbackPriority(prev.QualityRank, prev.HasZhSub)
	}
	return candPrio > prevPrio || isStrictUpgrade(candQR, candHasZh, prev.QualityRank, prev.HasZhSub)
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

func (e *Engine) effectiveRuleSetStrict(s store.Subscription) (*CompiledRuleSet, error) {
	all, err := e.db.ListFilterRuleGroups()
	if err != nil {
		return nil, err
	}
	if len(all) == 0 {
		if len(s.FilterGroupIDs) > 0 {
			return nil, fmt.Errorf("绑定的过滤规则组均已失效，已安全阻断")
		}
		return nil, nil
	}
	picked := ResolveEffectiveRuleGroups(all, s)
	if len(picked) == 0 {
		if len(s.FilterGroupIDs) > 0 {
			return nil, fmt.Errorf("绑定的过滤规则组均已失效，已安全阻断")
		}
		return nil, nil
	}
	cs, err := CompileRuleLayers(picked)
	if err != nil {
		return nil, fmt.Errorf("过滤规则组编译失败（已安全阻断）: %w", err)
	}
	return cs, nil
}

func (e *Engine) effectiveRuleSet(s store.Subscription) *CompiledRuleSet {
	cs, err := e.effectiveRuleSetStrict(s)
	if err != nil {
		log.Printf("effectiveRuleSet warning (%s): %v", s.ID, err)
		return nil
	}
	return cs
}

// ResetSubscription resets a subscription under its per-subscription lock so concurrent polls cannot overwrite state.
func (e *Engine) ResetSubscription(id string) error {
	_, done, ok := e.trackOp(context.Background())
	if !ok {
		return errors.New("订阅引擎已停止")
	}
	defer done()
	unlock := e.acquireSubLock(id)
	defer unlock()
	return e.db.ResetSubscriptionProgress(id)
}

func (e *Engine) resolveEpisodePriority(s store.Subscription, title string, qr int, hasZh bool) int {
	if cs := e.effectiveRuleSet(s); cs != nil && !cs.Empty() {
		if matched, _, _, prio := cs.Evaluate(title, s.OriginalLang); matched {
			return prio
		}
		return 1
	}
	return FallbackPriority(qr, hasZh)
}

func inSubTargetRange(s store.Subscription, epNum int) bool {
	startEp := s.StartEpisode
	if startEp <= 0 {
		startEp = 1
	}
	if epNum < startEp {
		return false
	}
	if s.TotalEpisode > 0 && epNum > s.TotalEpisode {
		return false
	}
	return true
}

func coversFullTargetRange(s store.Subscription, candEps []int) bool {
	if s.TotalEpisode <= 0 {
		return len(candEps) > 0
	}
	startEp := s.StartEpisode
	if startEp <= 0 {
		startEp = 1
	}
	if s.TotalEpisode < startEp {
		return false
	}
	set := make(map[int]bool, len(candEps))
	for _, ep := range candEps {
		set[ep] = true
	}
	for ep := startEp; ep <= s.TotalEpisode; ep++ {
		if !set[ep] {
			return false
		}
	}
	return true
}

func (e *Engine) computeLackAndPriority(s store.Subscription, epMap map[int]store.SubscriptionEpisode, now time.Time, ov ScheduleOverride) (lackCount int, curPriority int, missing []int, upgradeTargets []int) {
	delay := time.Duration(ov.DelayMin) * time.Minute
	startEp := s.StartEpisode
	if startEp <= 0 {
		startEp = 1
	}
	minEpPrio := 100
	sawTargetEp := false
	for _, ep := range epMap {
		if !inSubTargetRange(s, ep.EpisodeNum) {
			continue
		}
		sawTargetEp = true
		if ep.Status == "verified" {
			epPrio := ep.Priority
			if epPrio <= 0 {
				epPrio = FallbackPriority(ep.QualityRank, ep.HasZhSub)
			}
			if epPrio < minEpPrio {
				minEpPrio = epPrio
			}
			if s.AllowUpgrade && !s.BestVersionFull && epPrio < 100 {
				upgradeTargets = append(upgradeTargets, ep.EpisodeNum)
			}
			continue
		}
		minEpPrio = 0
		if ep.Status == "offline_pending" || ep.Status == "saved" {
			continue
		}
		if ep.Status == "missing" {
			missing = append(missing, ep.EpisodeNum)
			lackCount++
			continue
		}
		if airT, ok := parseEpisodeAirTime(ep.AirDate, ov); ok && !now.Before(airT.Add(delay)) {
			missing = append(missing, ep.EpisodeNum)
			lackCount++
		}
	}
	if s.TotalEpisode >= startEp {
		noScheduleSource := len(epMap) == 0 && s.TMDBID <= 0 && s.BangumiID <= 0 && strings.TrimSpace(s.ScheduleOverrideJSON) == ""
		startedYear := s.Year == 0 || s.Year <= now.Year()
		for epNum := startEp; epNum <= s.TotalEpisode; epNum++ {
			if _, exists := epMap[epNum]; !exists {
				minEpPrio = 0
				lackCount++
				sawTargetEp = true
				if noScheduleSource && startedYear {
					missing = append(missing, epNum)
				}
			}
		}
	}
	if s.AllowUpgrade && s.BestVersionFull {
		curPriority = s.CurrentPriority
		if curPriority < 100 && s.TotalEpisode >= startEp {
			for ep := startEp; ep <= s.TotalEpisode; ep++ {
				upgradeTargets = append(upgradeTargets, ep)
			}
		}
	} else if s.AllowUpgrade {
		if sawTargetEp {
			curPriority = minEpPrio
		} else {
			curPriority = 0
		}
	} else {
		curPriority = s.CurrentPriority
	}
	sort.Ints(missing)
	sort.Ints(upgradeTargets)
	return lackCount, curPriority, missing, upgradeTargets
}

// CompleteSubscription atomically writes a completion snapshot into subscription_history.
func (e *Engine) CompleteSubscription(subID, reason string, removeActive bool) (store.SubscriptionHistory, error) {
	_, done, ok := e.trackOp(context.Background())
	if !ok {
		return store.SubscriptionHistory{}, errors.New("订阅引擎已停止")
	}
	defer done()
	unlock := e.acquireSubLock(subID)
	defer unlock()
	return e.db.ArchiveSubscription(subID, reason, removeActive)
}

func (e *Engine) executeCandidate(ctx context.Context, s store.Subscription, c Candidate, prevEps map[int]store.SubscriptionEpisode) error {
	st, drv, dstDir, err := e.resolveTargetStorage(s, c.Kind)
	if err != nil {
		return err
	}
	candPrio := c.RulePriority
	if candPrio <= 0 {
		candPrio = e.resolveEpisodePriority(s, c.Title, c.QualityRank, c.HasChineseSub)
	}
	caps := storage.CapabilitiesOf(drv)
	if c.Kind == "rapid" {
		// Zero-traffic rapid upload channel ONLY (strictly never uploads real file bytes on miss).
		rd, ok := drv.(storage.RapidUploadDriver)
		if !ok || !caps.CanRapidUpload {
			return storage.ErrNotSupported
		}
		entries, perr := storage.ParseRapidManifest(c.URL)
		if perr != nil || len(entries) == 0 {
			return fmt.Errorf("秒传链接解析失败：%v", perr)
		}
		var beforeFiles map[string]bool
		var beforeTrunc bool
		if s.AllowUpgrade {
			beforeFiles, beforeTrunc = e.snapshotDirEntries(ctx, drv, dstDir, 2)
		}
		hits := 0
		hitEpSet := make(map[int]bool)
		hitEntryByEp := make(map[int]struct {
			ent    storage.Entry
			fileID string
		})
		for _, ent := range entries {
			if storage.ValidateSafeFilename(ent.Name) != nil || strings.Contains(ent.Path, "..") {
				continue
			}
			res, rerr := rd.CheckRapidUpload(ctx, storage.RapidUploadProbe{
				Name:      ent.Name,
				SizeByte:  ent.Size,
				MD5:       ent.MD5,
				GCID:      ent.GCID,
				CID:       ent.SHA1,
				DstDirRel: dstDir,
			})
			if rerr == nil && res.Matched {
				hits++
				entEps := extractEntryEpisodes(s, ent.Name)
				if len(entEps) == 0 && len(entries) == 1 {
					entEps = normalizeCandidateEpisodes(s, c.Episodes)
				} else if len(entEps) == 0 && isSingleVideoMediaType(s.MediaType) {
					entEps = []int{1}
				}
				for _, ep := range entEps {
					hitEpSet[ep] = true
					hitEntryByEp[ep] = struct {
						ent    storage.Entry
						fileID string
					}{
						ent:    storage.Entry{Name: ent.Name, Path: path.Clean(path.Join(dstDir, path.Base(ent.Name))), FileID: res.FileID, SizeByte: ent.Size},
						fileID: res.FileID,
					}
				}
			}
		}
		if hits == 0 {
			return errors.New("秒传未命中（严格遵循零实传红线，已放弃）")
		}
		if s.RoutingPolicy == "mirror_both" && s.SecondaryStorageID != "" && s.SecondaryStorageID != st.ID && s.SecondaryDstPath != "" {
			if _, secDrv, serr := e.openStorage(s.SecondaryStorageID); serr == nil && storage.CapabilitiesOf(secDrv).CanRapidUpload {
				if secRD, ok := secDrv.(storage.RapidUploadDriver); ok {
					for _, ent := range entries {
						_, _ = secRD.CheckRapidUpload(ctx, storage.RapidUploadProbe{
							Name: ent.Name, SizeByte: ent.Size, MD5: ent.MD5, GCID: ent.GCID, CID: ent.SHA1, DstDirRel: s.SecondaryDstPath,
						})
					}
				}
			}
		}
		var newlyLanded []storage.Entry
		if s.AllowUpgrade && beforeFiles != nil && !beforeTrunc {
			if list, afterTrunc := e.listNewDirEntries(ctx, drv, dstDir, 2, beforeFiles); !afterTrunc {
				newlyLanded = list
			}
		}
		_, afterMap, _ := e.reconcileDisk(ctx, s)
		season := effectiveSeasonNum(s)
		targetEps := make([]int, 0, len(hitEpSet))
		for ep := range hitEpSet {
			targetEps = append(targetEps, ep)
		}
		sort.Ints(targetEps)
		type landedEpInfo struct {
			ep     int
			path   string
			fid    string
			size   int64
			prev   store.SubscriptionEpisode
			hasPrv bool
		}
		var verifiedList []landedEpInfo
		upgradedEpSet := make(map[int]bool)
		var verifiedTargetEps []int
		for _, ep := range targetEps {
			prev, hasPrev := prevEps[ep]
			newPath, newFID := "", ""
			var newSize int64
			if afterEp, ok := afterMap[ep]; ok && afterEp.TargetStorageID == st.ID && afterEp.LandedPath != "" && afterEp.LandedPath != dstDir {
				newPath = afterEp.LandedPath
				newFID = afterEp.LandedFileID
				newSize = afterEp.LandedSize
			}
			if len(newlyLanded) > 0 && (newPath == "" || (hasPrev && prev.TargetStorageID == st.ID && newPath == prev.LandedPath)) {
				if lp, lfid, lsz := matchNewlyLandedEp(s, season, ep, newlyLanded, prev.LandedPath, hasPrev, prev.TargetStorageID == st.ID); lp != "" {
					newPath, newFID = lp, lfid
					if lsz > 0 {
						newSize = lsz
					}
				}
			}
			if newPath == "" && (!hasPrev || prev.Status != "verified") {
				if meta, ok := hitEntryByEp[ep]; ok && meta.fileID != "" && storage.ValidateSafeFilename(path.Base(meta.ent.Name)) == nil {
					newPath = meta.ent.Path
					newFID = meta.fileID
					newSize = meta.ent.SizeByte
				}
			}
			if newPath == "" || (hasPrev && prev.Status == "verified" && s.AllowUpgrade && prev.TargetStorageID == st.ID && newPath == prev.LandedPath) {
				if !hasPrev || prev.Status != "verified" {
					_ = e.db.SetEpisodeStatus(s.ID, season, ep, "saved")
				}
				continue
			}
			if hasPrev && !canUpgradeEpisode(s.AllowUpgrade, candPrio, c.QualityRank, c.HasChineseSub, prev) {
				continue
			}
			upgradedEpSet[ep] = true
			verifiedTargetEps = append(verifiedTargetEps, ep)
			verifiedList = append(verifiedList, landedEpInfo{ep: ep, path: newPath, fid: newFID, size: newSize, prev: prev, hasPrv: hasPrev})
		}
		queuedOld := make(map[string]bool)
		for _, item := range verifiedList {
			if item.hasPrv && item.prev.Status == "verified" && s.AllowUpgrade && item.prev.LandedPath != "" && item.prev.LandedPath != dstDir && (item.prev.TargetStorageID != st.ID || item.prev.LandedPath != item.path) {
				oldKey := item.prev.TargetStorageID + "|" + item.prev.LandedPath
				if !queuedOld[oldKey] && !isSharedOldFile(prevEps, upgradedEpSet, item.prev.TargetStorageID, item.prev.LandedPath) {
					queuedOld[oldKey] = true
					_ = e.db.EnqueueUpgradeDeletionItem(s.ID, s.Title, item.prev.TargetStorageID, item.prev.LandedPath, st.ID, item.path, "订阅秒传洗版替换旧版本（延迟保护）", item.size, 72)
				}
			}
			_ = e.db.MarkEpisodeVerifiedWithPriority(s.ID, season, item.ep, st.ID, item.path, item.fid, item.size, c.QualityRank, c.HasChineseSub, candPrio, "rapid")
		}
		if s.AllowUpgrade && s.BestVersionFull && coversFullTargetRange(s, verifiedTargetEps) && candPrio > s.CurrentPriority {
			_ = e.db.UpdateSubscriptionProgress(s.ID, 0, candPrio, s.TotalEpisode, false)
		}
		if s.LinkedPipelineID != "" && e.runner != nil {
			subpath := e.computePipelineSubpath(s.LinkedPipelineID, dstDir)
			e.scheduleCascade(s.LinkedPipelineID, subpath)
		}
		e.notifyFn(ctx, notify.Event{
			Type:  "new_episodes",
			Title: fmt.Sprintf("《%s》已零流量秒传入盘", s.Title),
			Items: []string{fmt.Sprintf("命中 %d 个文件 · 集数：%v · %s", hits, targetEps, c.Title)},
		})
		return nil
	}
	if c.Kind == "magnet" {
		od, ok := drv.(storage.OfflineDriver)
		if !ok || !caps.CanOffline {
			return storage.ErrNotSupported
		}
		resv, rerr := od.ResolveOffline(ctx, c.URL)
		if rerr != nil && !errors.Is(rerr, storage.ErrNotSupported) {
			return rerr
		}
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
		normEps := normalizeCandidateEpisodes(s, c.Episodes)
		season := effectiveSeasonNum(s)
		_, err = e.db.CreateOfflineJob(store.SubscriptionOfflineJob{
			SubscriptionID: s.ID,
			CandidateID:    c.ID,
			StorageID:      st.ID,
			Provider:       st.DriverType,
			RemoteTaskID:   task.TaskID,
			MagnetURL:      targetURL,
			TargetDir:      dstDir,
			Episodes:       normEps,
			Status:         "running",
			Progress:       task.Progress,
		})
		if err != nil {
			return err
		}
		for _, ep := range normEps {
			if prev, ok := prevEps[ep]; ok && prev.Status == "verified" {
				continue
			}
			_ = e.db.SetEpisodeStatus(s.ID, season, ep, "offline_pending")
		}
		// Best-effort mirror offline job onto secondary storage when routing_policy=mirror_both.
		if s.RoutingPolicy == "mirror_both" && s.SecondaryStorageID != "" && s.SecondaryStorageID != st.ID && s.SecondaryDstPath != "" {
			if secSt, secDrv, serr := e.openStorage(s.SecondaryStorageID); serr == nil && storage.CapabilitiesOf(secDrv).CanOffline {
				if secOD, ok := secDrv.(storage.OfflineDriver); ok {
					secResType := resv.ResType
					secIndexes := resv.RecommendIndexes
					if secSt.DriverType != st.DriverType {
						secResType = ""
						secIndexes = nil
						if sresv, srerr := secOD.ResolveOffline(ctx, c.URL); srerr == nil {
							secResType = sresv.ResType
							secIndexes = sresv.RecommendIndexes
						}
					}
					if secTk, terr := secOD.CreateOfflineTask(ctx, storage.OfflineCreateRequest{
						URL: targetURL, ResType: secResType, DstDirRel: s.SecondaryDstPath, NewName: c.Title, FileIndexes: secIndexes,
					}); terr == nil {
						_, _ = e.db.CreateOfflineJob(store.SubscriptionOfflineJob{
							SubscriptionID: s.ID, CandidateID: c.ID, StorageID: secSt.ID, Provider: secSt.DriverType,
							RemoteTaskID: secTk.TaskID, MagnetURL: targetURL, TargetDir: s.SecondaryDstPath,
							Episodes: normEps, Status: "running", Progress: secTk.Progress,
						})
					}
				}
			}
		}
		return nil
	}

	sd, ok := drv.(storage.ShareDriver)
	if !ok || !caps.CanShare {
		return storage.ErrShareChannelNotConfigured
	}
	ref, err := sd.ParseShareURL(c.URL, c.PassCode)
	if err != nil {
		return err
	}
	season := effectiveSeasonNum(s)
	targetShareEps := normalizeCandidateEpisodes(s, c.Episodes)
	fileIDs := c.ShareFileIDs
	if len(fileIDs) == 0 {
		listed, lerr := sd.ListShare(ctx, ref, storage.ShareListOptions{MaxDepth: 5, MaxItems: 2000})
		if lerr != nil {
			return lerr
		}
		var allVideoIDs []string
		var missingVideoIDs []string
		var packFilteredIDs []string
		matchedEpsSet := make(map[int]bool)
		packEpsSet := make(map[int]bool)
		missingSet := make(map[int]bool, len(targetShareEps))
		for _, ep := range targetShareEps {
			if !inSubTargetRange(s, ep) && !isSingleVideoMediaType(s.MediaType) {
				continue
			}
			if prev, ok := prevEps[ep]; ok && !canUpgradeEpisode(s.AllowUpgrade, candPrio, c.QualityRank, c.HasChineseSub, prev) {
				continue
			}
			missingSet[ep] = true
		}
		for _, ent := range listed.Entries {
			if ent.IsDir || !IsVideoFileName(ent.Name) || IsJunkMediaName(ent.Name) {
				continue
			}
			if !isSingleVideoMediaType(s.MediaType) {
				if sh, ok := seasonHintWithPath(ent.Name, ent.RelPath); ok && sh != season {
					continue
				}
			}
			allVideoIDs = append(allVideoIDs, ent.FileID)
			entEps := normalizeCandidateEpisodes(s, extractEntryEpisodes(s, ent.Name))
			if len(missingSet) > 0 {
				matchedMissing := false
				for _, ep := range entEps {
					if missingSet[ep] {
						matchedMissing = true
						matchedEpsSet[ep] = true
					}
				}
				if matchedMissing {
					missingVideoIDs = append(missingVideoIDs, ent.FileID)
				}
			} else if !isSingleVideoMediaType(s.MediaType) {
				matchedPack := false
				for _, ep := range entEps {
					if !inSubTargetRange(s, ep) {
						continue
					}
					if prev, ok := prevEps[ep]; ok && !canUpgradeEpisode(s.AllowUpgrade, candPrio, c.QualityRank, c.HasChineseSub, prev) {
						continue
					}
					matchedPack = true
					packEpsSet[ep] = true
				}
				if matchedPack {
					packFilteredIDs = append(packFilteredIDs, ent.FileID)
				}
			}
		}
		if len(missingSet) > 0 {
			if len(missingVideoIDs) == 0 {
				return errors.New("分享内未找到匹配的季号/目标集视频文件（已拒绝全量转存）")
			}
			fileIDs = missingVideoIDs
			targetShareEps = make([]int, 0, len(matchedEpsSet))
			for ep := range matchedEpsSet {
				targetShareEps = append(targetShareEps, ep)
			}
			sort.Ints(targetShareEps)
		} else if len(packFilteredIDs) > 0 {
			fileIDs = packFilteredIDs
			targetShareEps = make([]int, 0, len(packEpsSet))
			for ep := range packEpsSet {
				targetShareEps = append(targetShareEps, ep)
			}
			sort.Ints(targetShareEps)
		} else {
			fileIDs = allVideoIDs
		}
	}
	if len(fileIDs) == 0 {
		return errors.New("分享内未找到可转存的有效视频文件")
	}
	var beforeFiles map[string]bool
	var beforeTrunc bool
	if s.AllowUpgrade {
		beforeFiles, beforeTrunc = e.snapshotDirEntries(ctx, drv, dstDir, 2)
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
	var newlyLanded []storage.Entry
	if s.AllowUpgrade && beforeFiles != nil && !beforeTrunc {
		entries, afterTrunc := e.listNewDirEntries(ctx, drv, dstDir, 2, beforeFiles)
		if !afterTrunc {
			newlyLanded = entries
		}
	}
	_, afterMap, _ := e.reconcileDisk(ctx, s)
	if len(targetShareEps) == 0 && len(newlyLanded) > 0 {
		inferred := make(map[int]bool)
		for _, ent := range newlyLanded {
			if ent.IsDir || !IsVideoFileName(ent.Name) || IsJunkMediaName(ent.Name) {
				continue
			}
			for _, ep := range normalizeCandidateEpisodes(s, extractEntryEpisodes(s, ent.Name)) {
				if isSingleVideoMediaType(s.MediaType) || inSubTargetRange(s, ep) {
					inferred[ep] = true
				}
			}
		}
		for ep := range inferred {
			targetShareEps = append(targetShareEps, ep)
		}
		sort.Ints(targetShareEps)
	}

	// Safe upgrade: strict non-downgrade partial order, cross-storage check & shared multi-episode protection.
	type shareLandedInfo struct {
		ep     int
		path   string
		fid    string
		size   int64
		prev   store.SubscriptionEpisode
		hasPrv bool
	}
	var shareVerified []shareLandedInfo
	shareUpgradedSet := make(map[int]bool)
	var shareVerifiedEps []int
	for _, ep := range targetShareEps {
		prev, hasPrev := prevEps[ep]
		newPath := ""
		newFID := ""
		var newSize int64
		if len(targetShareEps) == 1 {
			newSize = c.SizeBytes
		}
		if afterEp, ok := afterMap[ep]; ok && afterEp.TargetStorageID == st.ID && afterEp.LandedPath != "" && afterEp.LandedPath != dstDir {
			newPath = afterEp.LandedPath
			newFID = afterEp.LandedFileID
			if afterEp.LandedSize > 0 {
				newSize = afterEp.LandedSize
			}
		}
		// Fallback for upgrade rounds where reconcileDisk kept the old path due to identical rule tier/priority.
		if len(newlyLanded) > 0 && (newPath == "" || (hasPrev && prev.TargetStorageID == st.ID && newPath == prev.LandedPath)) {
			if lp, lfid, lsz := matchNewlyLandedEp(s, season, ep, newlyLanded, prev.LandedPath, hasPrev, prev.TargetStorageID == st.ID); lp != "" {
				newPath = lp
				newFID = lfid
				if lsz > 0 {
					newSize = lsz
				}
			}
		}
		if newPath == "" {
			// Share copy not yet confirmed landed on target storage: mark 'saved' instead of falsely marking 'verified'.
			if !hasPrev || prev.Status != "verified" {
				_ = e.db.SetEpisodeStatus(s.ID, season, ep, "saved")
			}
			continue
		}
		if !saveRes.Completed && hasPrev && prev.Status == "verified" && prev.TargetStorageID == st.ID && newPath == prev.LandedPath {
			continue
		}
		if s.AllowUpgrade && hasPrev && prev.Status == "verified" && prev.TargetStorageID == st.ID && newPath == prev.LandedPath {
			continue
		}
		if hasPrev && !canUpgradeEpisode(s.AllowUpgrade, candPrio, c.QualityRank, c.HasChineseSub, prev) {
			continue
		}
		shareUpgradedSet[ep] = true
		shareVerifiedEps = append(shareVerifiedEps, ep)
		shareVerified = append(shareVerified, shareLandedInfo{ep: ep, path: newPath, fid: newFID, size: newSize, prev: prev, hasPrv: hasPrev})
	}
	queuedShareOld := make(map[string]bool)
	for _, item := range shareVerified {
		if item.hasPrv && item.prev.Status == "verified" && s.AllowUpgrade && item.prev.LandedPath != "" && item.prev.LandedPath != dstDir && (item.prev.TargetStorageID != st.ID || item.prev.LandedPath != item.path) {
			oldKey := item.prev.TargetStorageID + "|" + item.prev.LandedPath
			if !queuedShareOld[oldKey] && !isSharedOldFile(prevEps, shareUpgradedSet, item.prev.TargetStorageID, item.prev.LandedPath) {
				queuedShareOld[oldKey] = true
				_ = e.db.EnqueueUpgradeDeletionItem(s.ID, s.Title, item.prev.TargetStorageID, item.prev.LandedPath, st.ID, item.path, "订阅洗版替换旧版本（延迟保护）", item.size, 72)
			}
		}
		_ = e.db.MarkEpisodeVerifiedWithPriority(s.ID, season, item.ep, st.ID, item.path, item.fid, item.size, c.QualityRank, c.HasChineseSub, candPrio, c.Origin)
	}
	if s.AllowUpgrade && s.BestVersionFull && coversFullTargetRange(s, shareVerifiedEps) && candPrio > s.CurrentPriority {
		_ = e.db.UpdateSubscriptionProgress(s.ID, 0, candPrio, s.TotalEpisode, false)
	}

	// Cascade downstream pipeline with debounced independent context & targeted subpath.
	if s.LinkedPipelineID != "" && e.runner != nil {
		subpath := e.computePipelineSubpath(s.LinkedPipelineID, dstDir)
		e.scheduleCascade(s.LinkedPipelineID, subpath)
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
	opCtx, done, ok := e.trackOp(ctx)
	if !ok {
		return CheckSummary{SubscriptionID: subID, Trigger: trigger}, errors.New("订阅引擎正在停机或恢复备份，请稍后重试")
	}
	defer done()
	ctx = opCtx
	return e.checkOneWithSeeds(ctx, subID, trigger, nil)
}

func (e *Engine) checkOneWithSeeds(ctx context.Context, subID, trigger string, seedCands []Candidate) (CheckSummary, error) {
	unlock := e.acquireSubLock(subID)
	defer unlock()

	sum := CheckSummary{SubscriptionID: subID, Trigger: trigger}
	s, err := e.db.GetSubscription(subID)
	if err != nil {
		return sum, err
	}
	if s.Status == "completed" {
		sum.WindowState = "COMPLETED"
		return sum, nil
	}
	now := time.Now().UTC()
	nowStr := now.Format(time.RFC3339)

	// Step 1: Reconcile target directories on disk/cloud to prevent duplicate saves.
	reconciled, epMap, _ := e.reconcileDisk(ctx, s)
	sum.Reconciled = reconciled

	// Self-heal orphaned offline_pending episodes with no active pending/running offline job covering them.
	if activeJobs, jerr := e.db.ListOfflineJobsBySubscription(s.ID, 100); jerr == nil {
		coveredByJob := make(map[int]bool)
		for _, aj := range activeJobs {
			if aj.Status == "pending" || aj.Status == "running" {
				for _, epNum := range normalizeCandidateEpisodes(s, aj.Episodes) {
					coveredByJob[epNum] = true
				}
			}
		}
		season := effectiveSeasonNum(s)
		healed := false
		for epNum, ep := range epMap {
			if ep.Status == "offline_pending" && !coveredByJob[epNum] {
				_ = e.db.SetEpisodeStatus(s.ID, season, epNum, "missing")
				ep.Status = "missing"
				epMap[epNum] = ep
				healed = true
			}
		}
		if healed {
			reconciled++
		}
	}

	// Step 2: Determine target range [startEpisode, totalEpisode], lack_episode, and upgrade targets.
	ov, _ := ParseScheduleOverride(s.ScheduleOverrideJSON)
	lackCount, curPrio, missing, upgradeTargets := e.computeLackAndPriority(s, epMap, now, ov)
	isUpgradeRound := false
	if len(missing) == 0 && len(upgradeTargets) > 0 {
		missing = upgradeTargets
		isUpgradeRound = true
	}
	sort.Ints(missing)
	sum.MissingEps = missing
	_ = e.db.UpdateSubscriptionProgress(s.ID, lackCount, curPrio, s.TotalEpisode, false)
	s.LackEpisode = lackCount
	s.CurrentPriority = curPrio

	// Upgrade completion check: every target episode (or full pack) must be verified and reach rule priority 100.
	startEp := s.StartEpisode
	if startEp <= 0 {
		startEp = 1
	}
	canFinishUpgrade := isSingleVideoMediaType(s.MediaType) || ov.ShowEnded || s.TotalEpisode >= startEp
	if len(missing) == 0 && s.AllowUpgrade && curPrio >= 100 && lackCount == 0 && canFinishUpgrade {
		epsCheck, _ := e.db.ListSubscriptionEpisodes(s.ID)
		if allTargetEpisodesVerified(s, epsCheck) {
			_, _ = e.db.ArchiveSubscription(s.ID, "completed", false)
			sum.WindowState = "COMPLETED"
			sum.NextCheckAt = ""
			e.notifyFn(ctx, notify.Event{
				Type:  "new_episodes",
				Title: fmt.Sprintf("《%s》洗版已达标并归档", s.Title),
				Items: []string{fmt.Sprintf("最终优先级：%d", curPrio)},
			})
			return sum, nil
		}
	}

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
			_, _ = e.db.ArchiveSubscription(s.ID, "completed", false)
		}
		_ = e.db.UpdateSubscriptionRuntime(s.ID, nextStatus, ws, nr, nowStr, sum.NextCheckAt, "")
		return sum, nil
	}

	ruleSet, ruleErr := e.effectiveRuleSetStrict(s)
	if ruleErr != nil {
		errMsg := engine.SanitizeErrForLog(ruleErr)
		sum.Errors = append(sum.Errors, errMsg)
		_ = e.db.UpdateSubscriptionRuntime(s.ID, s.Status, s.WindowState, s.WindowRetryCount, nowStr, now.Add(30*time.Minute).Format(time.RFC3339), errMsg)
		return sum, nil
	}
	skipFP := make(map[string]bool)
	execEpsByFP := make(map[string]map[int]bool)
	if hist, herr := e.db.ListSubscriptionCandidates(s.ID, ""); herr == nil {
		for _, hc := range hist {
			if hc.Status == "rejected" {
				skipFP[hc.Fingerprint] = true
			} else if hc.Status == "failed" {
				// Cooldown temporary execution errors for 30m instead of permanently blacklisting fingerprints.
				if t, terr := time.Parse(time.RFC3339, hc.UpdatedAt); terr == nil && now.Sub(t) < 30*time.Minute {
					skipFP[hc.Fingerprint] = true
				}
			} else if hc.Status == "executed" {
				m := execEpsByFP[hc.Fingerprint]
				if m == nil {
					m = make(map[int]bool)
					execEpsByFP[hc.Fingerprint] = m
				}
				for _, ep := range hc.Episodes {
					m[ep] = true
				}
			}
		}
	}
	passesGates := func(rc Candidate) bool {
		if skipFP[rc.Fingerprint] {
			return false
		}
		if prevExec, wasExec := execEpsByFP[rc.Fingerprint]; wasExec {
			hasUncovered := false
			for _, epNum := range normalizeCandidateEpisodes(s, rc.Episodes) {
				if !prevExec[epNum] {
					hasUncovered = true
					break
				}
			}
			if !hasUncovered {
				return false
			}
		}
		if isUpgradeRound && s.AllowUpgrade && s.BestVersionFull {
			return coversFullTargetRange(s, normalizeCandidateEpisodes(s, rc.Episodes)) && rc.RulePriority > s.CurrentPriority
		}
		if isUpgradeRound && s.AllowUpgrade {
			cEps := normalizeCandidateEpisodes(s, rc.Episodes)
			if len(cEps) == 0 && (rc.Kind == "share_123" || rc.Kind == "share_guangya" || rc.Kind == "magnet") {
				return rc.RulePriority > s.CurrentPriority
			}
			for _, epNum := range cEps {
				if prev, ok := epMap[epNum]; ok && prev.Status == "verified" {
					prevPrio := prev.Priority
					if prevPrio <= 0 {
						prevPrio = FallbackPriority(prev.QualityRank, prev.HasZhSub)
					}
					if rc.RulePriority > prevPrio {
						return true
					}
				}
			}
			return false
		}
		return true
	}

	// Step 3a: Priority 1 — incremental diff on bound old share sources.
	oldCands, oldErrs := e.checkOldSources(ctx, s, missing)
	sum.OldShareHits = len(oldCands)
	sum.Errors = append(sum.Errors, oldErrs...)

	allCands := append([]Candidate(nil), oldCands...)
	if len(seedCands) > 0 {
		allCands = append(allCands, seedCands...)
	}

	// Step 3b: Only mark episodes covered by QUALIFIED old-source or seed candidates (never deadlock upgrade/filters).
	coveredByOld := make(map[int]bool)
	if len(allCands) > 0 {
		for _, oc := range ScoreAndRankCandidatesWithRules(s, missing, allCands, ruleSet, s.OriginalLang) {
			if !passesGates(oc) {
				continue
			}
			for _, ep := range normalizeCandidateEpisodes(s, oc.Episodes) {
				coveredByOld[ep] = true
			}
		}
	}
	var stillMissing []int
	for _, ep := range missing {
		if !coveredByOld[ep] {
			stillMissing = append(stillMissing, ep)
		}
	}
	if len(stillMissing) > 0 {
		kw := strings.TrimSpace(s.Keyword)
		if kw == "" {
			kw = s.Title
		}
		q := SearchQuery{
			SubscriptionID: s.ID,
			Keyword:        kw,
			Aliases:        s.Aliases,
			MediaType:      s.MediaType,
			SeasonNum:      effectiveSeasonNum(s),
			Year:           s.Year,
			AfterISO:       s.LastCheckAt,
			Limit:          10,
		}
		var wg sync.WaitGroup
		var cmu sync.Mutex
		for _, prov := range e.providers {
			if !AllowProvider(s.SourceSites, prov.Name()) {
				continue
			}
			wg.Add(1)
			go func(p SearchProvider) {
				defer wg.Done()
				if e.registry != nil {
					if ok, until := e.registry.Acquire(ctx, p.Name()); !ok {
						if until != "" {
							cmu.Lock()
							sum.Errors = append(sum.Errors, p.Name()+": 冷却中至 "+until)
							cmu.Unlock()
						}
						return
					}
				}
				pCtx, pCancel := context.WithTimeout(ctx, 12*time.Second)
				res, perr := p.Search(pCtx, q)
				pCancel()
				if e.registry != nil && e.registry.budget != nil {
					if perr != nil {
						if !errors.Is(perr, context.Canceled) && ctx.Err() == nil {
							e.registry.budget.RecordFailure(p.Name(), time.Now().UTC())
						}
					} else {
						e.registry.budget.RecordSuccess(p.Name())
					}
				}
				cmu.Lock()
				if perr != nil {
					sum.Errors = append(sum.Errors, p.Name()+": "+engine.SanitizeErrForLog(perr))
				}
				allCands = append(allCands, res...)
				cmu.Unlock()
			}(prov)
		}
		wg.Wait()
	}

	// Step 3c: Enrich magnet seed/activity before filtering and scoring (so minSeeds works accurately).
	if len(allCands) > 0 {
		searchedSites := make(map[string]bool)
		for _, prov := range e.providers {
			if AllowProvider(s.SourceSites, prov.Name()) {
				searchedSites[strings.ToLower(strings.TrimSpace(prov.Name()))] = true
			}
		}
		allCands = e.EnrichMagnetActivity(ctx, SearchQuery{
			SubscriptionID: s.ID,
			Keyword:        s.Title,
			Aliases:        s.Aliases,
			MediaType:      s.MediaType,
			SeasonNum:      effectiveSeasonNum(s),
			Year:           s.Year,
		}, allCands, searchedSites)
	}

	// Step 4: Unified filter, custom_words, source_sites & FilterRuleGroup scoring.
	rankedRaw := ScoreAndRankCandidatesWithRules(s, missing, allCands, ruleSet, s.OriginalLang)
	ranked := make([]Candidate, 0, len(rankedRaw))
	for _, rc := range rankedRaw {
		if !passesGates(rc) {
			continue
		}
		ranked = append(ranked, rc)
	}
	sum.NewCandidates = len(ranked)

	// Step 5 & 6: Policy decision (auto >= 0.85 / gray-zone AI review / ask_first or missing share cap).
	if len(ranked) > 0 {
		best := ranked[0]
		canAuto := s.AutoMode == "auto" && best.Confidence >= 0.85
		sameLink := func(a, b Candidate) bool {
			ka := CanonicalResourceKey(a)
			kb := CanonicalResourceKey(b)
			return ka != "" && ka == kb
		}
		// Gray-zone tie check only between two distinct top candidates covering overlapping episodes.
		tieConflict := len(ranked) > 1 && ranked[1].Score >= best.Score-3.0 && !sameLink(best, ranked[1]) && episodesOverlap(best.Episodes, ranked[1].Episodes)
		if canAuto && !tieConflict {
			stored, _, _ := e.persistCandidate(best, "approved", "高置信度自动匹配")
			best.ID = stored.ID
			if err := e.executeCandidate(ctx, s, best, epMap); err != nil {
				sanErr := engine.SanitizeErrForLog(err)
				sum.Errors = append(sum.Errors, sanErr)
				if errors.Is(err, storage.ErrShareChannelNotConfigured) {
					_ = e.db.UpdateCandidateDecision(stored.ID, "pending_approval", "目标存储未配置分享转存通道")
					sum.QueuedApproval++
				} else {
					_ = e.db.UpdateCandidateDecision(stored.ID, "failed", sanErr)
				}
			} else {
				_ = e.db.UpdateCandidateDecision(stored.ID, "executed", "自动执行成功")
				sum.AutoExecuted++
			}
		} else if s.AutoMode == "auto" && (best.Confidence >= 0.5 || tieConflict) {
			reviewNote := "灰区候选或多源冲突，等待 AI 裁决"
			sys, _ := e.db.GetSystemSettings()
			if sys.MetaAISubReviewEnabled && strings.TrimSpace(sys.MetaAIBaseURL) != "" && strings.TrimSpace(sys.MetaAIAPIKey) != "" {
				ruleSummary := fmt.Sprintf("分辨率=%s 画质=%s 特效=%s 仅中文=%t 最低画质=%s",
					s.Resolution, s.Quality, s.Effect, s.ZhOnly, s.MinQuality)
				rev, rerr := engine.ReviewSubscriptionCandidateWithAI(ctx, e.db, sys, s.Title, effectiveSeasonNum(s), s.MediaType, ruleSummary, best.Title, best.Kind, best.Origin, best.Episodes)
				if rerr == nil {
					if rev.Decision == "approve" && rev.Confidence >= 0.75 {
						stored, _, _ := e.persistCandidate(best, "approved", "内置 AI 裁决通过："+rev.Reason)
						best.ID = stored.ID
						if err := e.executeCandidate(ctx, s, best, epMap); err != nil {
							sanErr := engine.SanitizeErrForLog(err)
							sum.Errors = append(sum.Errors, sanErr)
							if errors.Is(err, storage.ErrShareChannelNotConfigured) {
								_ = e.db.UpdateCandidateDecision(stored.ID, "pending_approval", "目标存储未配置分享转存通道")
								sum.QueuedApproval++
							} else {
								_ = e.db.UpdateCandidateDecision(stored.ID, "failed", sanErr)
							}
						} else {
							_ = e.db.UpdateCandidateDecision(stored.ID, "executed", "内置 AI 裁决并自动执行成功："+rev.Reason)
							sum.AutoExecuted++
						}
						goto afterCandidateDecision
					}
					if rev.Decision == "reject" && rev.Confidence >= 0.75 {
						if stored, isNew, _ := e.persistCandidate(best, "rejected", "内置 AI 裁决拒绝："+rev.Reason); !isNew && stored.ID != "" && stored.Status != "executed" && stored.Status != "rejected" {
							_ = e.db.UpdateCandidateDecision(stored.ID, "rejected", "内置 AI 裁决拒绝："+rev.Reason)
						}
						goto afterCandidateDecision
					}
					if rev.Reason != "" {
						reviewNote = fmt.Sprintf("内置 AI 暂不确定（%.2f）：%s", rev.Confidence, rev.Reason)
					}
				}
			}
			if _, isNew, _ := e.persistCandidate(best, "needs_ai_review", reviewNote); isNew {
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
afterCandidateDecision:

	// Step 7: Reload fresh subscription row so BestVersionFull CurrentPriority updates are never rolled back.
	lastErr := store.SanitizeURLSecrets(strings.Join(sum.Errors, "；"))
	ws, nextCheckStr, alertMissing := e.refreshSubscriptionStateLocked(s.ID, now, ov, sum.AutoExecuted > 0 || sum.Reconciled > 0, lastErr)
	sum.WindowState = ws
	sum.NextCheckAt = nextCheckStr
	if alertMissing {
		e.notifyFn(ctx, notify.Event{
			Type:  "missing_alert",
			Title: fmt.Sprintf("《%s》超 48 小时仍缺集", s.Title),
			Items: []string{fmt.Sprintf("缺失集数：%v", missing)},
		})
	}
	return sum, nil
}

// refreshSubscriptionStateLocked recomputes lack count, priority, window state, next check time,
// and completion archive atomically under the caller's subscription lock.
func (e *Engine) refreshSubscriptionStateLocked(subID string, now time.Time, ov ScheduleOverride, resetRetry bool, lastErr string) (ws string, nextCheckStr string, alertMissing bool) {
	s, gerr := e.db.GetSubscription(subID)
	if gerr != nil {
		return "", "", false
	}
	epsAfter, _ := e.db.ListSubscriptionEpisodes(s.ID)
	afterMap := make(map[int]store.SubscriptionEpisode, len(epsAfter))
	season := effectiveSeasonNum(s)
	for _, epa := range epsAfter {
		if epa.SeasonNum > 0 && epa.SeasonNum != season {
			continue
		}
		afterMap[epa.EpisodeNum] = epa
	}
	lackAfter, prioAfter, _, _ := e.computeLackAndPriority(s, afterMap, now, ov)
	_ = e.db.UpdateSubscriptionProgress(s.ID, lackAfter, prioAfter, s.TotalEpisode, false)
	s.LackEpisode = lackAfter
	s.CurrentPriority = prioAfter
	if resetRetry {
		s.WindowRetryCount = 0
	}
	var nr int
	var nt time.Time
	ws, nr, nt, alertMissing = ComputeNextCheck(s, epsAfter, now, ov.ShowEnded)
	if !nt.IsZero() {
		nextCheckStr = nt.UTC().Format(time.RFC3339)
	}
	nextStatus := ""
	if ws == "COMPLETED" {
		nextStatus = "completed"
		_, _ = e.db.ArchiveSubscription(s.ID, "completed", false)
	}
	_ = e.db.UpdateSubscriptionRuntime(s.ID, nextStatus, ws, nr, now.UTC().Format(time.RFC3339), nextCheckStr, lastErr)
	return ws, nextCheckStr, alertMissing
}

// ApproveCandidate executes a queued candidate manually or via AI decision.
func (e *Engine) ApproveCandidate(ctx context.Context, candID, note string) error {
	opCtx, done, ok := e.trackOp(ctx)
	if !ok {
		return errors.New("订阅引擎正在停机或恢复备份，请稍后重试")
	}
	defer done()
	ctx = opCtx
	sc, err := e.db.GetSubscriptionCandidate(candID)
	if err != nil {
		return err
	}
	unlock := e.acquireSubLock(sc.SubscriptionID)
	defer unlock()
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
		RulePriority:   int(sc.Score / 2), // refined below if rules exist
	}
	evalTitle := c.Title
	if strings.TrimSpace(s.CustomWords) != "" {
		if cleaned, _ := ApplyCustomWords(c.Title, s.CustomWords); strings.TrimSpace(cleaned) != "" {
			evalTitle = cleaned
		}
	}
	c.RulePriority = e.resolveEpisodePriority(s, evalTitle, c.QualityRank, c.HasChineseSub)
	if err := e.executeCandidate(ctx, s, c, epMap); err != nil {
		_ = e.db.UpdateCandidateDecision(sc.ID, "failed", engine.SanitizeErrForLog(err))
		return err
	}
	if note == "" {
		note = "已批准并执行"
	}
	if uerr := e.db.UpdateCandidateDecision(sc.ID, "executed", note); uerr != nil {
		return uerr
	}
	ov, _ := ParseScheduleOverride(s.ScheduleOverrideJSON)
	e.refreshSubscriptionStateLocked(s.ID, time.Now().UTC(), ov, true, "")
	return nil
}

// RejectCandidate marks a candidate rejected with optional reason.
func (e *Engine) RejectCandidate(candID, note string) error {
	return e.db.UpdateCandidateDecision(candID, "rejected", note)
}

// RetryOfflineJob validates, locks, re-submits a failed offline job, and resets unverified episodes to offline_pending.
func (e *Engine) RetryOfflineJob(ctx context.Context, jobID string) (store.SubscriptionOfflineJob, error) {
	opCtx, done, ok := e.trackOp(ctx)
	if !ok {
		return store.SubscriptionOfflineJob{}, errors.New("订阅引擎正在停机或恢复备份，请稍后重试")
	}
	defer done()
	ctx = opCtx
	initial, err := e.db.GetOfflineJob(jobID)
	if err != nil {
		return store.SubscriptionOfflineJob{}, err
	}
	unlock := e.acquireSubLock(initial.SubscriptionID)
	defer unlock()
	job, err := e.db.GetOfflineJob(jobID)
	if err != nil {
		return store.SubscriptionOfflineJob{}, err
	}
	if job.Status != "failed" {
		return store.SubscriptionOfflineJob{}, fmt.Errorf("仅失败状态的离线任务允许重试（当前状态：%s）", job.Status)
	}
	_, drv, err := e.openStorage(job.StorageID)
	if err != nil {
		return store.SubscriptionOfflineJob{}, err
	}
	od, ok := drv.(storage.OfflineDriver)
	if !ok {
		return store.SubscriptionOfflineJob{}, storage.ErrNotSupported
	}
	resv, rerr := od.ResolveOffline(ctx, job.MagnetURL)
	if rerr != nil && !errors.Is(rerr, storage.ErrNotSupported) {
		_ = e.db.UpdateOfflineJob(job.ID, "failed", job.Progress, engine.SanitizeErrForLog(rerr))
		return store.SubscriptionOfflineJob{}, rerr
	}
	targetURL := job.MagnetURL
	if resv.ResolvedURL != "" {
		targetURL = resv.ResolvedURL
	}
	tk, err := od.CreateOfflineTask(ctx, storage.OfflineCreateRequest{
		URL:         targetURL,
		ResType:     resv.ResType,
		DstDirRel:   job.TargetDir,
		FileIndexes: resv.RecommendIndexes,
	})
	if err != nil {
		_ = e.db.UpdateOfflineJob(job.ID, "failed", job.Progress, engine.SanitizeErrForLog(err))
		return store.SubscriptionOfflineJob{}, err
	}
	created, err := e.db.CreateOfflineJob(store.SubscriptionOfflineJob{
		SubscriptionID: job.SubscriptionID,
		CandidateID:    job.CandidateID,
		StorageID:      job.StorageID,
		Provider:       job.Provider,
		RemoteTaskID:   tk.TaskID,
		MagnetURL:      targetURL,
		TargetDir:      job.TargetDir,
		Episodes:       job.Episodes,
		Status:         "running",
		Progress:       tk.Progress,
	})
	if err == nil {
		if job.CandidateID != "" {
			_ = e.db.UpdateCandidateDecision(job.CandidateID, "executed", "已重新投递离线任务 "+created.ID)
		}
		_ = e.db.UpdateOfflineJob(job.ID, "archived", job.Progress, "已重新投递为 "+created.ID)
		if s, serr := e.db.GetSubscription(job.SubscriptionID); serr == nil {
			season := effectiveSeasonNum(s)
			eps, _ := e.db.ListSubscriptionEpisodes(s.ID)
			verifiedSet := make(map[int]bool, len(eps))
			for _, ep := range eps {
				if (ep.SeasonNum == 0 || ep.SeasonNum == season) && ep.Status == "verified" {
					verifiedSet[ep.EpisodeNum] = true
				}
			}
			for _, epNum := range normalizeCandidateEpisodes(s, job.Episodes) {
				if !verifiedSet[epNum] {
					_ = e.db.SetEpisodeStatus(s.ID, season, epNum, "offline_pending")
				}
			}
		}
	}
	return created, err
}

// PollOfflineJobs refreshes active offline download tasks and triggers downstream pipeline on completion.
func (e *Engine) PollOfflineJobs(ctx context.Context) {
	opCtx, done, ok := e.trackOp(ctx)
	if !ok {
		return
	}
	defer done()
	ctx = opCtx
	jobs, err := e.db.ListActiveOfflineJobs()
	if err != nil {
		return
	}
	for _, snapshot := range jobs {
		if ctx.Err() != nil {
			return
		}
		pendingNotify := func() []notify.Event {
			var pendingNotify []notify.Event
			unlock := e.acquireSubLock(snapshot.SubscriptionID)
			defer unlock()
			j, gerr := e.db.GetOfflineJob(snapshot.ID)
			if gerr != nil || (j.Status != "pending" && j.Status != "running") {
				return nil
			}
			handleOfflineFail := func(reason string, notifyTitle string) []notify.Event {
				var evs []notify.Event
				safeReason := store.SanitizeURLSecrets(reason)
				_ = e.db.UpdateOfflineJob(j.ID, "failed", j.Progress, safeReason)
				s, serr := e.db.GetSubscription(j.SubscriptionID)
				season := 1
				if serr == nil {
					season = effectiveSeasonNum(s)
				}
				epsCur, _ := e.db.ListSubscriptionEpisodes(j.SubscriptionID)
				verifiedSet := make(map[int]bool, len(epsCur))
				for _, ep := range epsCur {
					if (ep.SeasonNum == 0 || ep.SeasonNum == season) && ep.Status == "verified" {
						verifiedSet[ep.EpisodeNum] = true
					}
				}
				targetEps := j.Episodes
				if serr == nil {
					targetEps = normalizeCandidateEpisodes(s, j.Episodes)
				}
				allAlreadyVerified := len(targetEps) > 0
				for _, ep := range targetEps {
					if !verifiedSet[ep] {
						allAlreadyVerified = false
						_ = e.db.SetEpisodeStatus(j.SubscriptionID, season, ep, "missing")
					}
				}
				hasSibling := e.hasOtherActiveOrSucceededSiblingOfflineJob(j.SubscriptionID, j.ID, j.CandidateID)
				if !hasSibling && (!allAlreadyVerified || (serr == nil && s.AllowUpgrade)) {
					if j.CandidateID != "" {
						_ = e.db.UpdateCandidateDecision(j.CandidateID, "failed", safeReason)
					}
					if serr == nil {
						evs = append(evs, notify.Event{
							Type:  "missing_alert",
							Title: fmt.Sprintf(notifyTitle, s.Title),
							Items: []string{fmt.Sprintf("集数：%v · %s", j.Episodes, safeReason)},
						})
					}
				}
				return evs
			}
			// Timeout self-healing: offline jobs stuck for >48h are marked failed and rolled back to missing.
			if createdT, perr := time.Parse(time.RFC3339, j.CreatedAt); perr == nil && time.Since(createdT) > 48*time.Hour {
				return handleOfflineFail("离线任务超过 48 小时未完成，已超时回退待追更", "《%s》离线任务超时，已退回待追更")
			}
			_, drv, err := e.openStorage(j.StorageID)
			if err != nil {
				return nil
			}
			od, ok := drv.(storage.OfflineDriver)
			if !ok {
				return nil
			}
			pctx, pcancel := context.WithTimeout(ctx, 15*time.Second)
			tk, err := od.GetOfflineTask(pctx, j.RemoteTaskID)
			pcancel()
			if err != nil {
				if !strings.HasPrefix(j.LastError, "等待目录对账|") {
					_ = e.db.UpdateOfflineJob(j.ID, j.Status, j.Progress, engine.SanitizeErrForLog(err))
				}
				return nil
			}
			if tk.Status == "failed" {
				return handleOfflineFail(tk.ErrorMsg, "《%s》离线任务失败，已退回待追更")
			}
			if tk.Status != "completed" {
				_ = e.db.UpdateOfflineJob(j.ID, tk.Status, tk.Progress, tk.ErrorMsg)
				return nil
			}
			s, serr := e.db.GetSubscription(j.SubscriptionID)
			if serr != nil {
				return nil
			}
			season := effectiveSeasonNum(s)
			// Snapshot previous episode state BEFORE reconcileDisk so upgrades enqueue the old file safely.
			prevEpList, _ := e.db.ListSubscriptionEpisodes(s.ID)
			prevEps := make(map[int]store.SubscriptionEpisode, len(prevEpList))
			for _, ep := range prevEpList {
				if ep.SeasonNum > 0 && ep.SeasonNum != season {
					continue
				}
				prevEps[ep.EpisodeNum] = ep
			}
			// Preserve real qualityRank, hasZhSub & rule priority from the originating candidate.
			qr := 1
			hasZh := s.ZhOnly
			candPrio := 0
			if j.CandidateID != "" {
				if cand, cerr := e.db.GetSubscriptionCandidate(j.CandidateID); cerr == nil {
					qr = cand.QualityRank
					hasZh = cand.HasZhSub
					evalTitle := cand.Title
					if strings.TrimSpace(s.CustomWords) != "" {
						if cleaned, _ := ApplyCustomWords(cand.Title, s.CustomWords); strings.TrimSpace(cleaned) != "" {
							evalTitle = cleaned
						}
					}
					candPrio = e.resolveEpisodePriority(s, evalTitle, qr, hasZh)
				}
			}
			if candPrio <= 0 {
				candPrio = FallbackPriority(qr, hasZh)
			}
			// Scan ONLY the job's own target storage/directory to avoid cross-storage path mixups.
			dirEntries := e.scanStorageDirForEpisodes(ctx, s, j.StorageID, j.TargetDir)
			targetEps := normalizeCandidateEpisodes(s, j.Episodes)
			type offLandedInfo struct {
				ep     int
				path   string
				fid    string
				size   int64
				prev   store.SubscriptionEpisode
				hasPrv bool
			}
			var offVerified []offLandedInfo
			offUpgradedSet := make(map[int]bool)
			var offVerifiedEps []int
			if len(targetEps) == 0 && !isSingleVideoMediaType(s.MediaType) {
				epSeen := make(map[int]bool)
				for _, it := range dirEntries {
					if sh, ok := seasonHintWithPath(it.Name, it.Path); ok && sh != season {
						continue
					}
					for _, me := range extractEntryEpisodes(s, it.Name) {
						if me > 0 && !epSeen[me] {
							epSeen[me] = true
							targetEps = append(targetEps, me)
						}
					}
				}
				sort.Ints(targetEps)
			}
			for _, ep := range targetEps {
				prev, hasPrev := prevEps[ep]
				landedPath := ""
				landedFID := tk.FileID
				var landedSize int64
				// Priority 1: exact FileID match inside target directory for this episode.
				if tk.FileID != "" {
					for _, it := range dirEntries {
						if it.FileID != tk.FileID {
							continue
						}
						if !isSingleVideoMediaType(s.MediaType) {
							if sh, ok := seasonHintWithPath(it.Name, it.Path); ok && sh != season {
								continue
							}
						}
						for _, matchedEp := range extractEntryEpisodes(s, it.Name) {
							if matchedEp == ep {
								landedPath = it.Path
								landedFID = it.FileID
								landedSize = it.SizeByte
								break
							}
						}
						if landedPath != "" {
							break
						}
					}
				}
				// Priority 2: any matching video in target directory, preferring non-old path on upgrades.
				if landedPath == "" {
					for _, it := range dirEntries {
						if !isSingleVideoMediaType(s.MediaType) {
							if sh, ok := seasonHintWithPath(it.Name, it.Path); ok && sh != season {
								continue
							}
						}
						hitEp := false
						for _, matchedEp := range extractEntryEpisodes(s, it.Name) {
							if matchedEp == ep {
								hitEp = true
								break
							}
						}
						if !hitEp {
							continue
						}
						if hasPrev && prev.TargetStorageID == j.StorageID && it.Path == prev.LandedPath {
							if landedPath == "" && !s.AllowUpgrade {
								landedPath = it.Path
								landedFID = it.FileID
								landedSize = it.SizeByte
							}
							continue
						}
						landedPath = it.Path
						landedFID = it.FileID
						landedSize = it.SizeByte
						break
					}
				}
				if landedPath == "" || landedPath == j.TargetDir {
					continue
				}
				if hasPrev && !canUpgradeEpisode(s.AllowUpgrade, candPrio, qr, hasZh, prev) {
					continue
				}
				offUpgradedSet[ep] = true
				offVerifiedEps = append(offVerifiedEps, ep)
				offVerified = append(offVerified, offLandedInfo{ep: ep, path: landedPath, fid: landedFID, size: landedSize, prev: prev, hasPrv: hasPrev})
			}
			if len(offVerified) == 0 {
				const gracePrefix = "等待目录对账|"
				if strings.HasPrefix(j.LastError, gracePrefix) {
					if sinceT, perr := time.Parse(time.RFC3339, strings.TrimPrefix(j.LastError, gracePrefix)); perr == nil && time.Since(sinceT) > 10*time.Minute {
						return handleOfflineFail("离线完成但超过 10 分钟未在目标目录发现匹配视频文件", "《%s》离线完成但未找到视频文件，已退回待追更")
					}
					return nil
				}
				_ = e.db.UpdateOfflineJob(j.ID, "running", 99, gracePrefix+time.Now().UTC().Format(time.RFC3339))
				return nil
			}
			queuedOffOld := make(map[string]bool)
			for _, item := range offVerified {
				if item.hasPrv && item.prev.Status == "verified" && s.AllowUpgrade && item.prev.LandedPath != "" && item.prev.LandedPath != j.TargetDir && (item.prev.TargetStorageID != j.StorageID || item.prev.LandedPath != item.path) {
					oldKey := item.prev.TargetStorageID + "|" + item.prev.LandedPath
					if !queuedOffOld[oldKey] && !isSharedOldFile(prevEps, offUpgradedSet, item.prev.TargetStorageID, item.prev.LandedPath) {
						queuedOffOld[oldKey] = true
						_ = e.db.EnqueueUpgradeDeletionItem(s.ID, s.Title, item.prev.TargetStorageID, item.prev.LandedPath, j.StorageID, item.path, "订阅离线洗版替换旧版本（延迟保护）", item.size, 72)
					}
				}
				_ = e.db.MarkEpisodeVerifiedWithPriority(s.ID, season, item.ep, j.StorageID, item.path, item.fid, item.size, qr, hasZh, candPrio, "offline")
			}
			if s.AllowUpgrade && s.BestVersionFull && coversFullTargetRange(s, offVerifiedEps) && candPrio > s.CurrentPriority {
				_ = e.db.UpdateSubscriptionProgress(s.ID, 0, candPrio, s.TotalEpisode, false)
				s.CurrentPriority = candPrio
			}
			_ = e.db.UpdateOfflineJob(j.ID, "archived", 100, "")
			// Release any unlanded episodes from this job back to missing unless covered by another active offline job.
			if len(targetEps) > len(offUpgradedSet) {
				otherCovered := make(map[int]bool)
				if siblings, serr := e.db.ListOfflineJobsBySubscription(s.ID, 100); serr == nil {
					for _, sib := range siblings {
						if sib.ID != j.ID && (sib.Status == "pending" || sib.Status == "running") {
							for _, sep := range normalizeCandidateEpisodes(s, sib.Episodes) {
								otherCovered[sep] = true
							}
						}
					}
				}
				for _, epNum := range targetEps {
					if offUpgradedSet[epNum] || otherCovered[epNum] {
						continue
					}
					if prev, ok := prevEps[epNum]; !ok || prev.Status == "offline_pending" {
						_ = e.db.SetEpisodeStatus(s.ID, season, epNum, "missing")
					}
				}
			}
			ov, _ := ParseScheduleOverride(s.ScheduleOverrideJSON)
			e.refreshSubscriptionStateLocked(s.ID, time.Now().UTC(), ov, false, "")
			if s.LinkedPipelineID != "" && e.runner != nil {
				subpath := e.computePipelineSubpath(s.LinkedPipelineID, j.TargetDir)
				e.scheduleCascade(s.LinkedPipelineID, subpath)
			}
			pendingNotify = append(pendingNotify, notify.Event{
				Type:  "new_episodes",
				Title: fmt.Sprintf("《%s》离线任务已完成", s.Title),
				Items: []string{fmt.Sprintf("集数：%v", offVerifiedEps)},
			})
			return pendingNotify
		}()
		for _, ev := range pendingNotify {
			e.notifyFn(ctx, ev)
		}
	}
}

// IngestTGMessage handles push notifications from Tencent Cloud tg-search-bridge watcher.
func (e *Engine) IngestTGMessage(ctx context.Context, chatRef, msgID, text string) ([]string, error) {
	opCtx, done, ok := e.trackOp(ctx)
	if !ok {
		return nil, nil
	}
	defer done()
	ctx = opCtx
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
		if s.Status != "airing" || !AllowProvider(s.SourceSites, "tg") {
			continue
		}
		trimTitle := strings.TrimSpace(s.Title)
		hit := len([]rune(trimTitle)) >= 2 && strings.Contains(lowText, strings.ToLower(trimTitle))
		if !hit {
			for _, al := range s.Aliases {
				if t := strings.TrimSpace(al); len([]rune(t)) >= 2 && strings.Contains(lowText, strings.ToLower(t)) {
					hit = true
					break
				}
			}
		}
		if !hit {
			continue
		}
		matched = append(matched, s.ID)
		// Directly persist matched parsed candidates and feed them into checkOneWithSeeds for full policy evaluation.
		subCopy := s
		ruleSet, ruleErr := e.effectiveRuleSetStrict(subCopy)
		if ruleErr != nil {
			log.Printf("IngestTGMessage skipped (%s): %v", subCopy.ID, ruleErr)
			continue
		}
		var seedCands []Candidate
		for _, cand := range cands {
			cCopy := cand
			cCopy.SubscriptionID = subCopy.ID
			ranked := ScoreAndRankCandidatesWithRules(subCopy, nil, []Candidate{cCopy}, ruleSet, subCopy.OriginalLang)
			if len(ranked) == 0 {
				continue
			}
			seedCands = append(seedCands, ranked[0])
		}
		if len(seedCands) == 0 {
			continue
		}
		sid := s.ID
		seeds := seedCands
		e.stopMu.RLock()
		if e.stopped {
			e.stopMu.RUnlock()
			continue
		}
		e.ingestMu.Lock()
		if e.ingestActive == nil {
			e.ingestActive = make(map[string]uint64)
		}
		if e.ingestSeeds == nil {
			e.ingestSeeds = make(map[string][]Candidate)
		}
		if len(seeds) > 0 {
			buf := append(e.ingestSeeds[sid], seeds...)
			if len(buf) > 64 {
				buf = append([]Candidate(nil), buf[len(buf)-64:]...)
			}
			e.ingestSeeds[sid] = buf
		}
		if e.ingestActive[sid] == 0 {
			e.ingestGen++
			gen := e.ingestGen
			e.ingestActive[sid] = gen
			e.wg.Add(1)
			bCtx := e.baseCtx
			e.ingestMu.Unlock()
			e.stopMu.RUnlock()
			go func() {
				defer e.wg.Done()
				if bCtx == nil {
					bCtx = context.Background()
				}
				select {
				case e.ingestSem <- struct{}{}:
				case <-bCtx.Done():
					e.ingestMu.Lock()
					if e.ingestActive[sid] == gen {
						delete(e.ingestActive, sid)
						delete(e.ingestSeeds, sid)
					}
					e.ingestMu.Unlock()
					return
				}
				defer func() { <-e.ingestSem }()
				for {
					e.ingestMu.Lock()
					batch := e.ingestSeeds[sid]
					delete(e.ingestSeeds, sid)
					e.ingestMu.Unlock()

					bgCtx, cancel := context.WithTimeout(bCtx, 60*time.Second)
					_, _ = e.checkOneWithSeeds(bgCtx, sid, "tg_push", batch)
					cancel()

					e.ingestMu.Lock()
					if len(e.ingestSeeds[sid]) == 0 || bCtx.Err() != nil {
						if e.ingestActive[sid] == gen {
							delete(e.ingestActive, sid)
							delete(e.ingestSeeds, sid)
						}
						e.ingestMu.Unlock()
						return
					}
					e.ingestMu.Unlock()
				}
			}()
		} else {
			e.ingestMu.Unlock()
			e.stopMu.RUnlock()
		}
	}
	return matched, nil
}

// RunDueChecks runs CheckOne for all due airing subscriptions with bounded concurrency (2).
func (e *Engine) RunDueChecks(ctx context.Context) {
	opCtx, done, ok := e.trackOp(ctx)
	if !ok {
		return
	}
	defer done()
	ctx = opCtx
	due, err := e.db.ListDueSubscriptions(time.Now().UTC().Format(time.RFC3339))
	if err != nil || len(due) == 0 {
		return
	}
	sem := make(chan struct{}, 2)
	var wg sync.WaitGroup
loop:
	for _, s := range due {
		select {
		case <-ctx.Done():
			break loop
		case sem <- struct{}{}:
		}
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
	opCtx, done, ok := e.trackOp(ctx)
	if !ok {
		return
	}
	defer done()
	subs, err := e.db.ListSubscriptions()
	if err != nil {
		return
	}
	for _, s := range subs {
		if opCtx.Err() != nil {
			return
		}
		if s.Status == "airing" {
			_, _ = SyncSubscriptionSchedule(opCtx, e.db, s)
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
		if p.Name() == "gying" {
			// Keep legacy "hgeme" key pointing to gying status for backwards compatibility.
			res["hgeme"] = h
		}
	}
	res["providers"] = out
	return res
}

// RunHealthAudit probes discovery providers and enabled cloud storages, alerting on unhealthy channels.
func (e *Engine) RunHealthAudit(ctx context.Context) {
	opCtx, done, ok := e.trackOp(ctx)
	if !ok {
		return
	}
	defer done()
	ctx = opCtx
	var warns []string
	for _, p := range e.providers {
		h := p.Health(ctx)
		if !h.Healthy && h.Detail != "" && !strings.Contains(h.Detail, "未配置") {
			warns = append(warns, fmt.Sprintf("%s：%s", h.Name, store.SanitizeURLSecrets(h.Detail)))
		}
	}
	if sts, err := e.db.ListStorages(true); err == nil {
		for _, st := range sts {
			if !st.Enabled || (st.DriverType != "guangya" && st.DriverType != "pan123" && st.DriverType != "pan123_oauth") {
				continue
			}
			drv, oerr := e.driverOpener(st)
			if oerr != nil {
				warns = append(warns, fmt.Sprintf("存储「%s」：%s", st.Name, engine.SanitizeErrForLog(oerr)))
				continue
			}
			pctx, cancel := context.WithTimeout(ctx, 8*time.Second)
			_, perr := drv.Ping(pctx)
			cancel()
			if perr != nil {
				warns = append(warns, fmt.Sprintf("存储「%s」：%s", st.Name, engine.SanitizeErrForLog(perr)))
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

// ProviderSearchEvent reports one discovery site's incremental result during a streaming resource search.
type ProviderSearchEvent struct {
	ProviderID    string      `json:"providerId"`
	ProviderName  string      `json:"providerName"`
	DoneCount     int         `json:"doneCount"`
	Total         int         `json:"total"`
	ElapsedMs     int64       `json:"elapsedMs"`
	Candidates    []Candidate `json:"candidates"`
	FilteredCount int         `json:"filteredCount,omitempty"`
	Error         string      `json:"error,omitempty"`
}

// SearchSourcesStreamFiltered runs concurrent provider search, per-provider relevance filtering,
// 4-level magnet seed/activity enrichment, and final score-based secondary filtering & ranking.
func (e *Engine) SearchSourcesStreamFiltered(
	ctx context.Context,
	q SearchQuery,
	sites []string,
	onStart func([]ProviderDescriptor),
	onEvent func(ProviderSearchEvent),
) ([]Candidate, []ProviderSearchEvent, int) {
	statuses := e.ListProviders(ctx)
	type activeItem struct {
		desc ProviderDescriptor
		prov SearchProvider
	}
	provByID := make(map[string]SearchProvider, len(e.providers))
	for _, p := range e.providers {
		provByID[strings.ToLower(strings.TrimSpace(p.Name()))] = p
	}
	var active []activeItem
	descs := make([]ProviderDescriptor, 0)
	for _, st := range statuses {
		if !st.Enabled {
			continue
		}
		if !AllowProvider(sites, st.Descriptor.ID) {
			continue
		}
		p, ok := provByID[strings.ToLower(strings.TrimSpace(st.Descriptor.ID))]
		if !ok {
			continue
		}
		active = append(active, activeItem{desc: st.Descriptor, prov: p})
		descs = append(descs, st.Descriptor)
	}
	if onStart != nil {
		onStart(descs)
	}
	if len(active) == 0 {
		return []Candidate{}, []ProviderSearchEvent{}, 0
	}

	searchedSites := make(map[string]bool, len(active))
	for _, ai := range active {
		searchedSites[strings.ToLower(strings.TrimSpace(ai.desc.ID))] = true
	}

	total := len(active)
	seenIdx := make(map[string]int)
	var (
		mu        sync.Mutex
		emitMu    sync.Mutex
		all       = make([]Candidate, 0)
		events    = make([]ProviderSearchEvent, 0, len(active))
		doneCount int
		wg        sync.WaitGroup
	)
	dedupKey := func(c Candidate) string {
		if k := CanonicalResourceKey(c); k != "" {
			return k
		}
		if fp := strings.TrimSpace(c.Fingerprint); fp != "" {
			return fp
		}
		return strings.ToLower(strings.TrimSpace(c.Kind)) + "|" + strings.TrimSpace(c.URL)
	}

	for _, item := range active {
		wg.Add(1)
		go func(ai activeItem) {
			defer wg.Done()
			pStart := time.Now()
			pCtx, pCancel := context.WithTimeout(ctx, 10*time.Second)
			defer pCancel()

			ev := ProviderSearchEvent{
				ProviderID:   ai.desc.ID,
				ProviderName: ai.desc.Name,
				Total:        total,
				Candidates:   []Candidate{},
			}
			var res []Candidate
			var err error
			if e.registry != nil {
				if ok, until := e.registry.Acquire(pCtx, ai.prov.Name()); !ok {
					if until != "" {
						ev.Error = "冷却中至 " + until
					} else if pCtx.Err() != nil {
						ev.Error = "已取消或超时"
					}
					ev.ElapsedMs = time.Since(pStart).Milliseconds()
					if onEvent != nil {
						emitMu.Lock()
						mu.Lock()
						doneCount++
						ev.DoneCount = doneCount
						events = append(events, ev)
						mu.Unlock()
						onEvent(ev)
						emitMu.Unlock()
					} else {
						mu.Lock()
						doneCount++
						ev.DoneCount = doneCount
						events = append(events, ev)
						mu.Unlock()
					}
					return
				}
			}
			pq := q
			pq.DirectTest = false
			res, err = ai.prov.Search(pCtx, pq)
			ev.ElapsedMs = time.Since(pStart).Milliseconds()
			if e.registry != nil && e.registry.budget != nil {
				if err != nil {
					if !errors.Is(err, context.Canceled) && ctx.Err() == nil {
						e.registry.budget.RecordFailure(ai.prov.Name(), time.Now().UTC())
					}
				} else {
					e.registry.budget.RecordSuccess(ai.prov.Name())
				}
			}
			if err != nil {
				ev.Error = engine.SanitizeErrForLog(err)
			}

			mu.Lock()
			rawFresh := make([]Candidate, 0, len(res))
			for _, c := range res {
				if c.Origin == "" {
					c.Origin = ai.desc.ID
				}
				recordCandidateOrigin(&c, c.Origin)
				k := dedupKey(c)
				if k != "|" {
					if idx, exists := seenIdx[k]; exists {
						var target *Candidate
						if idx < len(all) {
							target = &all[idx]
						} else {
							target = &rawFresh[idx-len(all)]
						}
						recordCandidateOrigin(target, c.Origin)
						if target.PassCode == "" && c.PassCode != "" {
							target.PassCode = c.PassCode
						}
						if target.SizeBytes == 0 && c.SizeBytes > 0 {
							target.SizeBytes = c.SizeBytes
						}
						if c.Seeds > target.Seeds {
							src := c.Origin
							if c.RawMeta != nil {
								if s, ok := c.RawMeta["activitySource"].(string); ok && s != "" {
									src = s
								}
							}
							setCandidateSeeds(target, c.Seeds, src)
						}
						continue
					}
					seenIdx[k] = len(all) + len(rawFresh)
				}
				rawFresh = append(rawFresh, c)
			}
			filteredFresh, freshFilteredOut := FilterAndScoreSearchCandidates(q, rawFresh)
			ev.Candidates = cloneCandidates(filteredFresh)
			ev.FilteredCount = freshFilteredOut
			all = append(all, rawFresh...)
			doneCount++
			ev.DoneCount = doneCount
			events = append(events, ev)
			mu.Unlock()

			if onEvent != nil {
				emitMu.Lock()
				onEvent(ev)
				emitMu.Unlock()
			}
		}(item)
	}
	wg.Wait()

	all = dedupeCandidates(all)
	all = e.EnrichMagnetActivity(ctx, q, all, searchedSites)
	finalKept, filteredOut := FilterAndScoreSearchCandidates(q, all)
	return finalKept, events, filteredOut
}

// trackOp guards a synchronous engine operation against Stop/PauseAndDrain and links its ctx to baseCtx.
func (e *Engine) trackOp(ctx context.Context) (context.Context, func(), bool) {
	e.stopMu.RLock()
	if e.stopped || e.permanentlyStopped {
		e.stopMu.RUnlock()
		return ctx, func() {}, false
	}
	bCtx := e.baseCtx
	e.wg.Add(1)
	e.stopMu.RUnlock()
	opCtx := ctx
	var cancel context.CancelFunc = func() {}
	if bCtx != nil {
		if ctx == nil {
			opCtx, cancel = context.WithCancel(bCtx)
		} else {
			opCtx, cancel = context.WithCancel(ctx)
			stopLink := context.AfterFunc(bCtx, cancel)
			origCancel := cancel
			cancel = func() {
				stopLink()
				origCancel()
			}
		}
	}
	return opCtx, func() {
		cancel()
		e.wg.Done()
	}, true
}

// ScheduleAsyncSync runs a background schedule sync managed by the engine's WaitGroup and ingest semaphore.
func (e *Engine) ScheduleAsyncSync(subSnap store.Subscription, onUpdated func(store.Subscription)) {
	e.stopMu.RLock()
	if e.stopped || e.permanentlyStopped {
		e.stopMu.RUnlock()
		return
	}
	bCtx := e.baseCtx
	e.wg.Add(1)
	e.stopMu.RUnlock()
	go func() {
		defer e.wg.Done()
		if bCtx == nil {
			bCtx = context.Background()
		}
		select {
		case e.ingestSem <- struct{}{}:
			defer func() { <-e.ingestSem }()
		case <-bCtx.Done():
			return
		}
		bgCtx, bgCancel := context.WithTimeout(bCtx, 15*time.Second)
		defer bgCancel()
		if _, err := SyncSubscriptionSchedule(bgCtx, e.db, subSnap); err == nil && onUpdated != nil {
			if updated, uerr := e.db.GetSubscription(subSnap.ID); uerr == nil {
				onUpdated(updated)
			}
		}
	}()
}

// SearchAllSources performs an immediate cross-source search across all registered providers.
func (e *Engine) SearchAllSources(ctx context.Context, q SearchQuery) ([]Candidate, []string) {
	return e.SearchSourcesForSites(ctx, q, nil)
}

// SearchSourcesForSites performs a bounded-timeout cross-source search restricted to sites whitelist (nil = all).
func (e *Engine) SearchSourcesForSites(ctx context.Context, q SearchQuery, sites []string) ([]Candidate, []string) {
	var mu sync.Mutex
	var all []Candidate
	var errs []string
	var wg sync.WaitGroup
	for _, p := range e.providers {
		if !AllowProvider(sites, p.Name()) {
			continue
		}
		wg.Add(1)
		go func(prov SearchProvider) {
			defer wg.Done()
			if e.registry != nil {
				if ok, until := e.registry.Acquire(ctx, prov.Name()); !ok {
					if until != "" {
						mu.Lock()
						errs = append(errs, prov.Name()+": 冷却中至 "+until)
						mu.Unlock()
					}
					return
				}
			}
			pCtx, pCancel := context.WithTimeout(ctx, 12*time.Second)
			res, err := prov.Search(pCtx, q)
			pCancel()
			if e.registry != nil && e.registry.budget != nil {
				if err != nil {
					if !errors.Is(err, context.Canceled) && ctx.Err() == nil {
						e.registry.budget.RecordFailure(prov.Name(), time.Now().UTC())
					}
				} else {
					e.registry.budget.RecordSuccess(prov.Name())
				}
			}
			mu.Lock()
			if err != nil {
				errs = append(errs, prov.Name()+": "+engine.SanitizeErrForLog(err))
			}
			all = append(all, res...)
			mu.Unlock()
		}(p)
	}
	wg.Wait()
	return dedupeCandidates(all), errs
}
