package engine

import (
	"context"
	"fmt"
	"log"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/robfig/cron/v3"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

// SubscriptionHooks allows internal/sub to attach periodic tasks without import cycles.
type SubscriptionHooks struct {
	CheckDue      func(context.Context)
	PollOffline   func(context.Context)
	SyncSchedules func(context.Context)
	HealthAudit   func(context.Context)
}

// Scheduler manages Cron schedules, periodic due cleanups, offline storage recovery probes,
// subscription hooks, and recursive debounced fsnotify local folder watchers.
type Scheduler struct {
	db          *store.DB
	runner      *Runner
	reloadMu    sync.Mutex
	mu          sync.Mutex
	started     bool
	stopped     bool
	cron        *cron.Cron
	watchCancel context.CancelFunc
	watchWG     *sync.WaitGroup
	ctx         context.Context
	cancel      context.CancelFunc
	subHooks    *SubscriptionHooks
}

// SetSubscriptionHooks registers subscription scheduler callbacks and must be followed by Reload/Start.
func (s *Scheduler) SetSubscriptionHooks(h SubscriptionHooks) {
	s.mu.Lock()
	cp := h
	s.subHooks = &cp
	s.mu.Unlock()
}

func NewScheduler(db *store.DB, runner *Runner) *Scheduler {
	return &Scheduler{db: db, runner: runner}
}

// Start launches the scheduler using current DB pipelines and system toggle.
func (s *Scheduler) Start(parent context.Context) error {
	s.reloadMu.Lock()
	defer s.reloadMu.Unlock()

	s.mu.Lock()
	oldCancel := s.watchCancel
	oldWG := s.watchWG
	s.watchCancel = nil
	s.watchWG = nil
	if s.cancel != nil {
		s.cancel()
	}
	oldCron := s.cron
	s.cron = nil
	s.mu.Unlock()

	if oldCancel != nil {
		oldCancel()
	}
	if oldCron != nil {
		<-oldCron.Stop().Done()
	}
	if oldWG != nil {
		oldWG.Wait()
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopped = false
	s.started = true
	s.ctx, s.cancel = context.WithCancel(parent)
	s.cron = cron.New()
	if err := s.reloadLocked(); err != nil {
		return err
	}
	s.cron.Start()
	return nil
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
	oldCancel := s.watchCancel
	oldWG := s.watchWG
	s.watchCancel = nil
	s.watchWG = nil
	s.mu.Unlock()

	if oldCancel != nil {
		oldCancel()
	}
	// Wait for the previous watcher generation outside s.mu using its own WaitGroup (no reuse race).
	if oldWG != nil {
		oldWG.Wait()
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.started || s.stopped {
		return nil
	}
	if s.ctx == nil {
		s.ctx, s.cancel = context.WithCancel(context.Background())
	}
	if s.cron == nil {
		s.cron = cron.New()
		s.cron.Start()
	}
	for _, entry := range s.cron.Entries() {
		s.cron.Remove(entry.ID)
	}
	return s.reloadLocked()
}

func (s *Scheduler) reloadLocked() error {
	if s.watchCancel != nil {
		s.watchCancel()
		s.watchCancel = nil
	}
	sys, err := s.db.GetSystemSettings()
	if err != nil || !sys.SchedulerRunning {
		return err
	}
	pipelines, err := s.db.ListPipelines()
	if err != nil {
		return err
	}
	wCtx, wCancel := context.WithCancel(s.ctx)
	runCtx := s.ctx
	wg := &sync.WaitGroup{}
	s.watchCancel = wCancel
	s.watchWG = wg
	for _, p := range pipelines {
		if !p.Enabled {
			continue
		}
		if (p.ScheduleMode == "cron" || p.ScheduleMode == "interval") && p.CronExpr != "" {
			pid := p.ID
			pName := p.Name
			mode := p.ScheduleMode
			if _, err := s.cron.AddFunc(p.CronExpr, func() {
				_, _ = s.runner.Run(runCtx, pid, mode, "", false, false)
			}); err != nil {
				_, _ = s.db.AppendLog("", pid, pName, "warn", "定时表达式无效，已跳过调度："+p.CronExpr+" ("+err.Error()+")")
			}
		} else if p.ScheduleMode == "watch" {
			if st, err := s.db.GetStorage(p.SrcStorage, false); err == nil && st.DriverType == "local" {
				if dir, serr := storage.SafeJoin(st.Config.RootPath, p.SrcPath); serr == nil {
					pid := p.ID
					pName := p.Name
					wg.Add(1)
					go func() {
						defer wg.Done()
						warned := false
						for {
							if wCtx.Err() != nil {
								return
							}
							if err := StartWatchPath(wCtx, dir, func() {
								_, _ = s.runner.Run(wCtx, pid, "watch", "", false, false)
							}); err != nil {
								if !warned {
									warned = true
									_, _ = s.db.AppendLog("", pid, pName, "warn", "实时目录监听暂不可用，将每 15 秒重试："+err.Error())
								}
								t := time.NewTimer(15 * time.Second)
								select {
								case <-wCtx.Done():
									t.Stop()
									return
								case <-t.C:
								}
								continue
							}
							return
						}
					}()
				}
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
				_, _ = VerifyAndDeleteCleanup(s.db, dueIDs)
			}
		})
	}

	// Daily SQLite table pruning to keep DB & hot backups bounded.
	_, _ = s.cron.AddFunc("17 4 * * *", func() {
		s.db.PruneOldRecords()
	})

	// Subscription engine periodic hooks (respects global SchedulerRunning toggle)
	if h := s.subHooks; h != nil {
		if h.CheckDue != nil {
			fn := h.CheckDue
			_, _ = s.cron.AddFunc("*/10 * * * *", func() { fn(runCtx) })
		}
		if h.PollOffline != nil {
			fn := h.PollOffline
			_, _ = s.cron.AddFunc("*/3 * * * *", func() { fn(runCtx) })
		}
		if h.SyncSchedules != nil {
			fn := h.SyncSchedules
			_, _ = s.cron.AddFunc("30 4 * * *", func() { fn(runCtx) })
		}
		if h.HealthAudit != nil {
			fn := h.HealthAudit
			_, _ = s.cron.AddFunc("0 */6 * * *", func() { fn(runCtx) })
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
				probeCtx, cancel := context.WithTimeout(runCtx, 8*time.Second)
				ms, perr := drv.Ping(probeCtx)
				cancel()
				if perr == nil {
					_ = s.db.UpdateStorageHealth(st.ID, "online", ms, "")
				}
			}
		}
	})
	return nil
}

// Stop halts cron jobs and watchers cleanly and waits for in-flight cron callbacks.
func (s *Scheduler) Stop() {
	s.reloadMu.Lock()
	defer s.reloadMu.Unlock()

	s.mu.Lock()
	s.stopped = true
	s.started = false
	oldCancel := s.watchCancel
	oldWG := s.watchWG
	s.watchCancel = nil
	s.watchWG = nil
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
	if c != nil {
		done := c.Stop()
		select {
		case <-done.Done():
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

// StartWatchPath watches dir recursively with a 5-second debounce and dynamically watches new subdirs.
func StartWatchPath(ctx context.Context, dir string, onChange func()) error {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}
	addTree := func(root string) {
		warned := 0
		_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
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
	if _, err := os.Stat(dir); err != nil {
		_ = w.Close()
		return err
	}
	addTree(dir)
	defer w.Close()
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
		case ev, ok := <-w.Events:
			if !ok {
				return nil
			}
			if shouldIgnoreWatchEvent(ev) {
				continue
			}
			if ev.Has(fsnotify.Create) {
				if info, serr := os.Stat(ev.Name); serr == nil && info.IsDir() && !shouldIgnoreWatchDir(info.Name()) {
					addTree(ev.Name)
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
				return nil
			}
			log.Printf("fsnotify watch error (%s): %v", dir, werr)
		}
	}
}
