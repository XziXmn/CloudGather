package engine

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWaveQ1SchedulerPauseCancelsCronAndTemplateRegressions(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "wave_q1_eng.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// 1. Scheduler.Pause() cancels cronCtx immediately so blocking callbacks exit promptly.
	sched := NewScheduler(db, nil)
	cronCtx, cronCancel := context.WithCancel(context.Background())
	c := cron.New()
	started := make(chan struct{})
	if _, err := c.AddFunc("@every 1s", func() {
		select {
		case <-started:
		default:
			close(started)
		}
		<-cronCtx.Done()
	}); err != nil {
		t.Fatal(err)
	}
	c.Start()
	sched.mu.Lock()
	sched.started = true
	sched.cron = c
	sched.cronCancel = cronCancel
	sched.ctx, sched.cancel = context.WithCancel(context.Background())
	sched.mu.Unlock()

	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("cron job did not start in time")
	}
	if err := sched.Pause(); err != nil {
		t.Fatalf("expected Pause to succeed promptly after cancelling cronCtx, got %v", err)
	}
	sched.Stop()

	// 2. strongEpRe continues past filtered E2024/E1080/EP00 to find real S01E05/EP03/S01E01.
	cases := []struct {
		name   string
		season int
		ep     int
	}{
		{"Show.E2024.S01E05.mkv", 1, 5},
		{"Model.E1080.EP03.mkv", 1, 3},
		{"Title.EP00.S01E01.mkv", 1, 1},
	}
	for _, tc := range cases {
		info := ParseMediaInfoFull(tc.name)
		if info.Season != tc.season || info.Episode != tc.ep {
			t.Fatalf("ParseMediaInfoFull(%q) = S%02dE%02d, want S%02dE%02d", tc.name, info.Season, info.Episode, tc.season, tc.ep)
		}
	}

	// 3. BuildStrmFilenameWithContext falls back to original stem.strm when template renders empty.
	emptyTpl := ResolvedPlugin{ID: "ext_name", Enabled: true, Config: map[string]any{"pattern": "{year}"}}
	if got := BuildStrmFilenameWithContext("NoYearFilm.mkv", StrmNameContext{}, emptyTpl, ResolvedPlugin{}); got != "NoYearFilm.strm" {
		t.Fatalf("expected empty template fallback to NoYearFilm.strm, got %q", got)
	}

	// 4. ResetCleanupInFlight clears stuck entries.
	cleanupInFlight.Store(int64(999), struct{}{})
	ResetCleanupInFlight()
	if _, ok := cleanupInFlight.Load(int64(999)); ok {
		t.Fatal("expected cleanupInFlight cleared by ResetCleanupInFlight")
	}
}
