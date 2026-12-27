package engine

import (
	"context"
	"fmt"
	"math/rand"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/robfig/cron/v3"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

// Scheduler manages Cron schedules and debounced fsnotify local folder watchers.
type Scheduler struct {
	db           *store.DB
	runner       *Runner
	mu           sync.Mutex
	cron         *cron.Cron
	watchCancel  context.CancelFunc
	ctx          context.Context
	cancel       context.CancelFunc
}

func NewScheduler(db *store.DB, runner *Runner) *Scheduler {
	return &Scheduler{db: db, runner: runner}
}

// Start launches the scheduler using current DB pipelines and system toggle.
func (s *Scheduler) Start(parent context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel != nil {
		s.cancel()
	}
	s.ctx, s.cancel = context.WithCancel(parent)
	s.cron = cron.New()
	if err := s.reloadLocked(); err != nil {
		return err
	}
	s.cron.Start()
	return nil
}

// Reload refreshes all active Cron jobs and watchers.
func (s *Scheduler) Reload() error {
	s.mu.Lock()
	defer s.mu.Unlock()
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
	s.watchCancel = wCancel
	for _, p := range pipelines {
		if !p.Enabled {
			continue
		}
		if p.ScheduleMode == "cron" && p.CronExpr != "" {
			pid := p.ID
			_, _ = s.cron.AddFunc(p.CronExpr, func() {
				_, _ = s.runner.Run(s.ctx, pid, "cron", "", false, false)
			})
		} else if p.ScheduleMode == "interval" && p.CronExpr != "" {
			pid := p.ID
			_, _ = s.cron.AddFunc(p.CronExpr, func() {
				_, _ = s.runner.Run(s.ctx, pid, "interval", "", false, false)
			})
		} else if p.ScheduleMode == "watch" {
			if st, err := s.db.GetStorage(p.SrcStorage, false); err == nil && st.DriverType == "local" {
				if dir, serr := storage.SafeJoin(st.Config.RootPath, p.SrcPath); serr == nil {
					pid := p.ID
					_ = StartWatchPath(wCtx, dir, func() {
						_, _ = s.runner.Run(s.ctx, pid, "watch", "", false, false)
					})
				}
			}
		}
	}
	return nil
}

// Stop halts cron jobs and watchers cleanly.
func (s *Scheduler) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.watchCancel != nil {
		s.watchCancel()
		s.watchCancel = nil
	}
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	if s.cron != nil {
		s.cron.Stop()
	}
}

// RandomOffPeakCron returns a randomized 01:00-04:59 daily cron expression and display text.
func RandomOffPeakCron() (expr, text string) {
	h := 1 + rand.Intn(4)
	m := rand.Intn(60)
	return fmt.Sprintf("%d %d * * *", m, h), fmt.Sprintf("每天 %02d:%02d", h, m)
}

// StartWatchPath watches dir with a 5-second debounce before calling onChange.
func StartWatchPath(ctx context.Context, dir string, onChange func()) error {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}
	if err := w.Add(dir); err != nil {
		_ = w.Close()
		return err
	}
	go func() {
		defer w.Close()
		var timer *time.Timer
		for {
			select {
			case <-ctx.Done():
				if timer != nil {
					timer.Stop()
				}
				return
			case _, ok := <-w.Events:
				if !ok {
					return
				}
				if timer != nil {
					timer.Stop()
				}
				timer = time.AfterFunc(5*time.Second, onChange)
			case <-w.Errors:
			}
		}
	}()
	return nil
}
