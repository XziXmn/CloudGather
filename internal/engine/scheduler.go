package engine

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/robfig/cron/v3"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

// SubscriptionHooks allows internal/sub to attach periodic tasks without import cycles.
type SubscriptionHooks struct {
	CheckDue       func(context.Context)
	PollOffline    func(context.Context)
	SyncSchedules  func(context.Context)
	HealthAudit    func(context.Context)
	PollTGChannels func(context.Context)
	AutoCheckin    func(context.Context)
}

// Scheduler manages Cron schedules, periodic due cleanups, offline storage recovery probes,
// subscription hooks, and recursive debounced fsnotify local folder watchers.
type Scheduler struct {
	db               *store.DB
	runner           *Runner
	reloadMu         sync.Mutex
	mu               sync.Mutex
	started          bool
	stopped          bool
	paused           bool
	pauseGen         uint64
	cron             *cron.Cron
	cronCtx          context.Context
	cronCancel       context.CancelFunc
	watchCancel      context.CancelFunc
	watchWG          *sync.WaitGroup
	drainingCronDone <-chan struct{}
	drainingWG       <-chan struct{}
	ctx              context.Context
	cancel           context.CancelFunc
	subHooks         *SubscriptionHooks
}

// SetSubscriptionHooks registers subscription scheduler callbacks and must be followed by Reload/Start.
func (s *Scheduler) SetSubscriptionHooks(h SubscriptionHooks) {
	s.mu.Lock()
	cp := h
	s.subHooks = &cp
	s.mu.Unlock()
}

func newSchedulerCron() *cron.Cron {
	return cron.New(cron.WithChain(
		cron.Recover(cron.DefaultLogger),
		cron.SkipIfStillRunning(cron.DefaultLogger),
	))
}

type schedWarn struct {
	pipelineID   string
	pipelineName string
	msg          string
}

func (s *Scheduler) flushSchedWarns(warns []schedWarn) {
	for _, w := range warns {
		_, _ = s.db.AppendLog("", w.pipelineID, w.pipelineName, "warn", w.msg)
	}
}

func NewScheduler(db *store.DB, runner *Runner) *Scheduler {
	return &Scheduler{db: db, runner: runner}
}

// Start launches the scheduler using current DB pipelines and system toggle.
func (s *Scheduler) Start(parent context.Context) error {
	s.reloadMu.Lock()
	defer s.reloadMu.Unlock()

	s.mu.Lock()
	s.pauseGen++
	s.paused = false
	oldCancel := s.watchCancel
	oldWG := s.watchWG
	oldCronCancel := s.cronCancel
	s.watchCancel = nil
	s.watchWG = nil
	s.cronCtx = nil
	s.cronCancel = nil
	s.drainingCronDone = nil
	s.drainingWG = nil
	if s.cancel != nil {
		s.cancel()
	}
	oldCron := s.cron
	s.cron = nil
	s.mu.Unlock()

	if oldCancel != nil {
		oldCancel()
	}
	if oldCronCancel != nil {
		oldCronCancel()
	}
	if oldCron != nil {
		cronDone := oldCron.Stop().Done()
		t := time.NewTimer(3 * time.Second)
		select {
		case <-cronDone:
			t.Stop()
		case <-t.C:
			t.Stop()
			s.mu.Lock()
			s.started = false
			s.drainingCronDone = cronDone
			if oldWG != nil {
				wgDone := make(chan struct{})
				go func() {
					oldWG.Wait()
					close(wgDone)
				}()
				s.drainingWG = wgDone
			}
			s.mu.Unlock()
			return errors.New("旧调度器尚未排空，启动已中止")
		}
	}
	if oldWG != nil {
		wgDone := make(chan struct{})
		go func() {
			oldWG.Wait()
			close(wgDone)
		}()
		t := time.NewTimer(3 * time.Second)
		select {
		case <-wgDone:
			t.Stop()
		case <-t.C:
			t.Stop()
			s.mu.Lock()
			s.started = false
			s.drainingWG = wgDone
			s.mu.Unlock()
			return errors.New("旧监听协程尚未排空，启动已中止")
		}
	}

	s.mu.Lock()
	s.stopped = false
	s.started = true
	s.ctx, s.cancel = context.WithCancel(parent)
	s.cron = newSchedulerCron()
	warns, err := s.reloadLocked()
	if err != nil {
		if s.cancel != nil {
			s.cancel()
		}
		s.cancel = nil
		s.ctx = nil
		s.cron = nil
		s.started = false
		s.mu.Unlock()
		s.flushSchedWarns(warns)
		return err
	}
	s.cron.Start()
	s.mu.Unlock()
	s.flushSchedWarns(warns)
	return nil
}

// Pause temporarily stops active Cron jobs (waiting up to 3s for in-flight callbacks)
// and stops watchers during maintenance/restore without marking the Scheduler permanently stopped,
// returning an error if in-flight work has not drained so callers never overwrite SQLite concurrently.
func (s *Scheduler) Pause() error {
	s.reloadMu.Lock()
	defer s.reloadMu.Unlock()

	s.mu.Lock()
	if !s.started || s.stopped {
		s.mu.Unlock()
		return nil
	}
	s.pauseGen++
	s.paused = true
	oldCancel := s.watchCancel
	oldWG := s.watchWG
	oldCronCancel := s.cronCancel
	oldCron := s.cron
	prevCronDone := s.drainingCronDone
	prevWGDone := s.drainingWG
	s.watchCancel = nil
	s.watchWG = nil
	s.cronCtx = nil
	s.cronCancel = nil
	s.cron = nil
	s.mu.Unlock()

	if oldCancel != nil {
		oldCancel()
	}
	if oldCronCancel != nil {
		oldCronCancel()
	}

	var cronDone <-chan struct{}
	if oldCron != nil {
		cronDone = oldCron.Stop().Done()
	} else {
		cronDone = prevCronDone
	}
	var wgDone <-chan struct{}
	if oldWG != nil {
		ch := make(chan struct{})
		go func() {
			oldWG.Wait()
			close(ch)
		}()
		wgDone = ch
	} else {
		wgDone = prevWGDone
	}

	cronTimedOut := false
	if cronDone != nil {
		t := time.NewTimer(3 * time.Second)
		select {
		case <-cronDone:
			cronDone = nil
		case <-t.C:
			cronTimedOut = true
		}
		t.Stop()
	}
	wgTimedOut := false
	if wgDone != nil {
		t := time.NewTimer(3 * time.Second)
		select {
		case <-wgDone:
			wgDone = nil
		case <-t.C:
			wgTimedOut = true
		}
		t.Stop()
	}

	s.mu.Lock()
	s.drainingCronDone = cronDone
	s.drainingWG = wgDone
	s.mu.Unlock()

	if cronTimedOut || wgTimedOut {
		return errors.New("调度器仍有在途任务未排空，已中止恢复以防并发写库")
	}
	return nil
}

// ScheduleResumeAfterDrain waits asynchronously for draining jobs from a timed-out Pause
// and resumes only if no newer Pause/Reload/Start/Stop superseded this generation.
func (s *Scheduler) ScheduleResumeAfterDrain() {
	s.mu.Lock()
	cd := s.drainingCronDone
	wd := s.drainingWG
	gen := s.pauseGen
	s.mu.Unlock()
	go func() {
		if cd != nil {
			<-cd
		}
		if wd != nil {
			<-wd
		}
		s.reloadMu.Lock()
		defer s.reloadMu.Unlock()
		s.mu.Lock()
		if s.pauseGen != gen || !s.paused || !s.started || s.stopped {
			s.mu.Unlock()
			return
		}
		if s.drainingCronDone == cd {
			s.drainingCronDone = nil
		}
		if s.drainingWG == wd {
			s.drainingWG = nil
		}
		s.paused = false
		s.pauseGen++
		if s.ctx == nil {
			s.ctx, s.cancel = context.WithCancel(context.Background())
		}
		if s.cron == nil {
			s.cron = newSchedulerCron()
			s.cron.Start()
		}
		for _, entry := range s.cron.Entries() {
			s.cron.Remove(entry.ID)
		}
		warns, _ := s.reloadLocked()
		s.mu.Unlock()
		s.flushSchedWarns(warns)
	}()
}

// Reload refreshes all active Cron jobs and watchers (no-op before Start or after Stop).
func (s *Scheduler) Reload() error {
	s.reloadMu.Lock()
	defer s.reloadMu.Unlock()

	s.mu.Lock()
	if !s.started || s.stopped {
		s.mu.Unlock()
		return nil
	}
	drainCron := s.drainingCronDone
	drainWG := s.drainingWG
	s.mu.Unlock()

	// Never start a second cron generation (or cancel ScheduleResumeAfterDrain) while a paused generation is still draining.
	if drainCron != nil {
		t := time.NewTimer(3 * time.Second)
		select {
		case <-drainCron:
			s.mu.Lock()
			if s.drainingCronDone == drainCron {
				s.drainingCronDone = nil
			}
			s.mu.Unlock()
		case <-t.C:
			t.Stop()
			return errors.New("旧调度周期尚未排空，暂缓重启新调度实例")
		}
		t.Stop()
	}
	if drainWG != nil {
		t := time.NewTimer(3 * time.Second)
		select {
		case <-drainWG:
			s.mu.Lock()
			if s.drainingWG == drainWG {
				s.drainingWG = nil
			}
			s.mu.Unlock()
		case <-t.C:
			t.Stop()
			return errors.New("旧监听协程尚未排空，暂缓重启新调度实例")
		}
		t.Stop()
	}

	s.mu.Lock()
	if !s.started || s.stopped {
		s.mu.Unlock()
		return nil
	}
	s.pauseGen++
	gen := s.pauseGen
	oldCancel := s.watchCancel
	oldWG := s.watchWG
	s.watchCancel = nil
	s.watchWG = nil
	s.mu.Unlock()

	// Stop old watchers first; keep current cron context alive until old watchers drain
	// so a timed-out Reload never silently kills active scheduled jobs or loses cronCancel.
	if oldCancel != nil {
		oldCancel()
	}
	if oldWG != nil {
		wgDone := make(chan struct{})
		go func() {
			oldWG.Wait()
			close(wgDone)
		}()
		t := time.NewTimer(3 * time.Second)
		select {
		case <-wgDone:
			t.Stop()
		case <-t.C:
			t.Stop()
			s.mu.Lock()
			s.drainingWG = wgDone
			s.mu.Unlock()
			go func() {
				<-wgDone
				s.reloadMu.Lock()
				defer s.reloadMu.Unlock()
				s.mu.Lock()
				if s.pauseGen != gen || !s.started || s.stopped || s.paused {
					s.mu.Unlock()
					return
				}
				if s.drainingWG == wgDone {
					s.drainingWG = nil
				}
				if s.cronCancel != nil {
					s.cronCancel()
					s.cronCtx = nil
					s.cronCancel = nil
				}
				if s.ctx == nil {
					s.ctx, s.cancel = context.WithCancel(context.Background())
				}
				if s.cron == nil {
					s.cron = newSchedulerCron()
					s.cron.Start()
				}
				for _, entry := range s.cron.Entries() {
					s.cron.Remove(entry.ID)
				}
				warns, _ := s.reloadLocked()
				s.mu.Unlock()
				s.flushSchedWarns(warns)
			}()
			return errors.New("旧监听协程尚未排空，暂缓重启新监听实例（排空后自动重载）")
		}
	}

	s.mu.Lock()
	if !s.started || s.stopped {
		if s.cronCancel != nil {
			s.cronCancel()
			s.cronCtx = nil
			s.cronCancel = nil
		}
		s.mu.Unlock()
		return nil
	}
	if sys, serr := s.db.GetSystemSettings(); serr == nil && !sys.SchedulerRunning {
		if s.cronCancel != nil {
			s.cronCancel()
			s.cronCtx = nil
			s.cronCancel = nil
		}
	}
	s.paused = false
	if s.ctx == nil {
		s.ctx, s.cancel = context.WithCancel(context.Background())
	}
	if s.cron == nil {
		s.cron = newSchedulerCron()
		s.cron.Start()
	}
	for _, entry := range s.cron.Entries() {
		s.cron.Remove(entry.ID)
	}
	warns, err := s.reloadLocked()
	s.mu.Unlock()
	s.flushSchedWarns(warns)
	return err
}

func (s *Scheduler) reloadLocked() ([]schedWarn, error) {
	if s.watchCancel != nil {
		s.watchCancel()
		s.watchCancel = nil
	}
	// Daily SQLite table pruning always stays active even when user task scheduling is paused.
	_, _ = s.cron.AddFunc("17 4 * * *", func() {
		s.db.PruneOldRecords()
	})
	sys, err := s.db.GetSystemSettings()
	if err != nil || !sys.SchedulerRunning {
		return nil, err
	}
	pipelines, err := s.db.ListPipelines()
	if err != nil {
		return nil, err
	}
	wCtx, wCancel := context.WithCancel(s.ctx)
	if s.cronCancel == nil || s.cronCtx == nil {
		s.cronCtx, s.cronCancel = context.WithCancel(s.ctx)
	}
	cronCtx := s.cronCtx
	wg := &sync.WaitGroup{}
	s.watchCancel = wCancel
	s.watchWG = wg
	var warns []schedWarn
	for _, p := range pipelines {
		if !p.Enabled {
			continue
		}
		if (p.ScheduleMode == "cron" || p.ScheduleMode == "interval") && p.CronExpr != "" {
			pid := p.ID
			pName := p.Name
			mode := p.ScheduleMode
			if _, err := s.cron.AddFunc(p.CronExpr, func() {
				if curSys, serr := s.db.GetSystemSettings(); serr != nil || !curSys.SchedulerRunning {
					return
				}
				if curP, gerr := s.db.GetPipeline(pid); gerr != nil || !curP.Enabled {
					return
				}
				_, _ = s.runner.Run(context.Background(), pid, mode, "", false, false)
			}); err != nil {
				warns = append(warns, schedWarn{
					pipelineID:   pid,
					pipelineName: pName,
					msg:          "定时表达式无效，已跳过调度：" + p.CronExpr + " (" + err.Error() + ")",
				})
			}
		} else if p.ScheduleMode == "watch" {
			if st, err := s.db.GetStorage(p.SrcStorage, false); err == nil && st.DriverType == "local" {
				pid := p.ID
				pName := p.Name
				srcStorageID := p.SrcStorage
				srcPath := p.SrcPath
				wg.Add(1)
				go func() {
					defer wg.Done()
					warned := false
					for {
						if wCtx.Err() != nil {
							return
						}
						curSt, gerr := s.db.GetStorage(srcStorageID, true)
						if gerr != nil || !curSt.Enabled || curSt.DriverType != "local" {
							if !warned {
								warned = true
								_, _ = s.db.AppendLog("", pid, pName, "warn", "实时目录监听源存储不可用或已停用，将每 15 秒重试")
							}
						} else {
							drv, derr := storage.OpenDriverWithDB(s.db, curSt)
							var pingErr error
							if derr == nil {
								_, pingErr = drv.Ping(wCtx)
							} else {
								pingErr = derr
							}
							if pingErr != nil {
								if !warned {
									warned = true
									_, _ = s.db.AppendLog("", pid, pName, "warn", "实时目录监听存储未就绪（防掉盘校验未通过），将每 15 秒重试："+pingErr.Error())
								}
							} else if dir, serr := storage.SafeJoin(curSt.Config.RootPath, srcPath); serr != nil {
								if !warned {
									warned = true
									_, _ = s.db.AppendLog("", pid, pName, "warn", "实时目录监听路径无效，将每 15 秒重试："+serr.Error())
								}
							} else if werr := StartWatchPath(wCtx, dir, func() {
								if curSys, serr := s.db.GetSystemSettings(); serr != nil || !curSys.SchedulerRunning {
									return
								}
								if curP, gerr := s.db.GetPipeline(pid); gerr != nil || !curP.Enabled {
									return
								}
								_, _ = s.runner.Run(context.Background(), pid, "watch", "", false, false)
							}); werr != nil {
								if !warned {
									warned = true
									_, _ = s.db.AppendLog("", pid, pName, "warn", "实时目录监听暂不可用，将每 15 秒重试："+werr.Error())
								}
							} else {
								return
							}
						}
						t := time.NewTimer(15 * time.Second)
						select {
						case <-wCtx.Done():
							t.Stop()
							return
						case <-t.C:
						}
					}
				}()
			}
		}
	}

	// Background periodic due cleanup (respects GlobalCleanup toggle)
	if sys.GlobalCleanup {
		_, _ = s.cron.AddFunc("*/30 * * * *", func() {
			items, err := s.db.ListCleanupQueue()
			if err != nil {
				return
			}
			now := time.Now()
			var dueIDs []int64
			for _, it := range items {
				if it.Status == "ready" && it.DueAtISO != "" {
					if dt, err := time.Parse(time.RFC3339, it.DueAtISO); err == nil && !now.Before(dt) {
						dueIDs = append(dueIDs, it.ID)
					}
				}
			}
			if len(dueIDs) > 0 {
				_, _ = VerifyAndDeleteCleanupContext(cronCtx, s.db, dueIDs)
			}
		})
	}

	// Subscription engine periodic hooks (respects global SchedulerRunning toggle)
	if h := s.subHooks; h != nil {
		if h.CheckDue != nil {
			fn := h.CheckDue
			_, _ = s.cron.AddFunc("*/10 * * * *", func() { fn(cronCtx) })
		}
		if h.PollOffline != nil {
			fn := h.PollOffline
			_, _ = s.cron.AddFunc("*/3 * * * *", func() { fn(cronCtx) })
		}
		if h.SyncSchedules != nil {
			fn := h.SyncSchedules
			_, _ = s.cron.AddFunc("30 4 * * *", func() { fn(cronCtx) })
		}
		if h.HealthAudit != nil {
			fn := h.HealthAudit
			_, _ = s.cron.AddFunc("0 */6 * * *", func() { fn(cronCtx) })
		}
		if h.AutoCheckin != nil {
			fn := h.AutoCheckin
			_, _ = s.cron.AddFunc("*/15 * * * *", func() { fn(cronCtx) })
		}
		if h.PollTGChannels != nil {
			intervalMin := 15
			monitorEnabled := true
			if plugs, perr := s.db.ListPlugins(); perr == nil {
				for _, pl := range plugs {
					if pl.ID != "ext_src_tg" {
						continue
					}
					if !pl.Enabled {
						monitorEnabled = false
						break
					}
					if pl.Config != nil {
						if b, ok := pl.Config["monitorEnabled"].(bool); ok {
							monitorEnabled = b
						}
						if raw := strings.TrimSpace(fmt.Sprint(pl.Config["monitorIntervalMin"])); raw != "" {
							var parsed int
							if _, serr := fmt.Sscanf(raw, "%d", &parsed); serr == nil && parsed >= 5 && parsed <= 180 {
								intervalMin = parsed
							}
						}
					}
					break
				}
			}
			if monitorEnabled {
				fn := h.PollTGChannels
				if intervalMin < 5 {
					intervalMin = 5
				}
				if intervalMin > 180 {
					intervalMin = 180
				}
				spec := fmt.Sprintf("@every %dm", intervalMin)
				_, _ = s.cron.AddFunc(spec, func() { fn(cronCtx) })
			}
		}
	}

	// Background offline storage health recovery probe
	_, _ = s.cron.AddFunc("*/5 * * * *", func() {
		storages, err := s.db.ListStorages(true)
		if err != nil {
			return
		}
		for _, st := range storages {
			if st.Status != "offline" {
				continue
			}
			if drv, err := storage.OpenDriverWithDB(s.db, st); err == nil {
				probeCtx, cancel := context.WithTimeout(cronCtx, 8*time.Second)
				ms, perr := drv.Ping(probeCtx)
				cancel()
				if perr == nil {
					_ = s.db.UpdateStorageHealth(st.ID, "online", ms, "")
				}
			}
		}
	})
	return warns, nil
}

// Stop halts cron jobs and watchers cleanly and waits for in-flight cron callbacks.
func (s *Scheduler) Stop() {
	s.reloadMu.Lock()
	defer s.reloadMu.Unlock()

	s.mu.Lock()
	s.stopped = true
	s.started = false
	s.paused = false
	s.pauseGen++
	oldCancel := s.watchCancel
	oldWG := s.watchWG
	oldCronCancel := s.cronCancel
	drainCron := s.drainingCronDone
	drainWG := s.drainingWG
	s.watchCancel = nil
	s.watchWG = nil
	s.cronCtx = nil
	s.cronCancel = nil
	s.drainingCronDone = nil
	s.drainingWG = nil
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	c := s.cron
	s.cron = nil
	s.mu.Unlock()
	if oldCancel != nil {
		oldCancel()
	}
	if oldCronCancel != nil {
		oldCronCancel()
	}
	if c != nil {
		done := c.Stop()
		select {
		case <-done.Done():
		case <-time.After(3 * time.Second):
		}
	} else if drainCron != nil {
		select {
		case <-drainCron:
		case <-time.After(3 * time.Second):
		}
	}
	if oldWG != nil {
		wgDone := make(chan struct{})
		go func() {
			oldWG.Wait()
			close(wgDone)
		}()
		select {
		case <-wgDone:
		case <-time.After(3 * time.Second):
		}
	} else if drainWG != nil {
		select {
		case <-drainWG:
		case <-time.After(3 * time.Second):
		}
	}
}

// RandomOffPeakCron returns a randomized 01:00-04:59 daily cron expression and display text.
func RandomOffPeakCron() (expr, text string) {
	h := 1 + rand.Intn(4)
	m := rand.Intn(60)
	return fmt.Sprintf("%d %d * * *", m, h), fmt.Sprintf("每天 %02d:%02d", h, m)
}

func shouldIgnoreWatchDir(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case ".git", "@eadir", "#recycle", "$recycle.bin", "system volume information":
		return true
	}
	return false
}

func shouldIgnoreWatchEvent(ev fsnotify.Event) bool {
	if ev.Op == fsnotify.Chmod {
		return true
	}
	base := strings.ToLower(filepath.Base(ev.Name))
	if strings.HasPrefix(base, ".cirro-") || strings.HasPrefix(base, ".cirro_protect_") ||
		base == "strm_protection_state.json" ||
		strings.HasSuffix(base, ".tmp") ||
		strings.HasSuffix(base, ".part") || strings.HasSuffix(base, ".db-wal") ||
		strings.HasSuffix(base, ".db-shm") || strings.HasSuffix(base, ".strm_state") {
		return true
	}
	return false
}

var watchHealthInterval = 20 * time.Second

// StartWatchPath watches dir recursively with a 5-second debounce and dynamically watches new subdirs.
func StartWatchPath(ctx context.Context, dir string, onChange func()) error {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}
	addTree := func(opCtx context.Context, root string) {
		warned := 0
		_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if opCtx.Err() != nil {
				return opCtx.Err()
			}
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if shouldIgnoreWatchDir(d.Name()) {
					return filepath.SkipDir
				}
				if werr := w.Add(p); werr != nil && warned < 3 {
					warned++
					log.Printf("fsnotify add watch failed (%s): %v", p, werr)
				}
			}
			return nil
		})
	}
	rootInfo, err := os.Stat(dir)
	if err != nil {
		_ = w.Close()
		return err
	}
	cleanRoot := filepath.Clean(dir)
	addTree(ctx, dir)
	type watchOp struct {
		add  bool
		path string
	}
	opCtx, opCancel := context.WithCancel(ctx)
	opCh := make(chan watchOp, 256)
	rescanCh := make(chan struct{}, 1)
	var needRescan atomic.Bool
	triggerRescan := func() {
		needRescan.Store(true)
		select {
		case rescanCh <- struct{}{}:
		default:
		}
	}
	opDone := make(chan struct{})
	go func() {
		defer close(opDone)
		for {
			select {
			case <-opCtx.Done():
				return
			case op := <-opCh:
				if op.add {
					addTree(opCtx, op.path)
				} else {
					_ = w.Remove(op.path)
				}
			case <-rescanCh:
				if needRescan.Swap(false) {
					addTree(opCtx, dir)
				}
			}
		}
	}()
	defer func() {
		opCancel()
		_ = w.Close()
		<-opDone
	}()
	healthTicker := time.NewTicker(watchHealthInterval)
	defer healthTicker.Stop()
	var (
		timerMu sync.Mutex
		timer   *time.Timer
		closed  bool
		cbWG    sync.WaitGroup
	)
	stopTimerAndWait := func() {
		timerMu.Lock()
		closed = true
		if timer != nil {
			timer.Stop()
			timer = nil
		}
		timerMu.Unlock()
		cbWG.Wait()
	}
	defer stopTimerAndWait()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-healthTicker.C:
			f, oerr := os.Open(dir)
			if oerr != nil {
				return fmt.Errorf("监听根目录不可访问或已删除：%s (%w)", dir, oerr)
			}
			curInfo, serr := f.Stat()
			_ = f.Close()
			if serr != nil || !os.SameFile(rootInfo, curInfo) {
				return fmt.Errorf("监听根目录不可访问或挂载已变更：%s", dir)
			}
		case ev, ok := <-w.Events:
			if !ok {
				return errors.New("fsnotify watcher 事件通道意外关闭")
			}
			if ev.Has(fsnotify.Remove) || ev.Has(fsnotify.Rename) {
				if filepath.Clean(ev.Name) == cleanRoot {
					return fmt.Errorf("监听根目录已删除或重命名：%s", dir)
				}
				select {
				case opCh <- watchOp{add: false, path: ev.Name}:
				default:
					triggerRescan()
				}
			}
			if shouldIgnoreWatchEvent(ev) {
				continue
			}
			if ev.Has(fsnotify.Create) {
				if info, serr := os.Lstat(ev.Name); serr == nil && info.Mode()&os.ModeSymlink == 0 && info.IsDir() && !shouldIgnoreWatchDir(info.Name()) {
					select {
					case opCh <- watchOp{add: true, path: ev.Name}:
					default:
						triggerRescan()
					}
				}
			}
			timerMu.Lock()
			if closed {
				timerMu.Unlock()
				return nil
			}
			if timer != nil {
				timer.Stop()
			}
			timer = time.AfterFunc(5*time.Second, func() {
				timerMu.Lock()
				if closed || ctx.Err() != nil {
					timerMu.Unlock()
					return
				}
				cbWG.Add(1)
				timerMu.Unlock()
				defer cbWG.Done()
				onChange()
			})
			timerMu.Unlock()
		case werr, ok := <-w.Errors:
			if !ok {
				return errors.New("fsnotify watcher 错误通道意外关闭")
			}
			log.Printf("fsnotify watch error (%s): %v", dir, werr)
		}
	}
}
