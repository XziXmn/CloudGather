package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWaveP1SchedulerPauseDrainGuardAndCoverSymlink(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "wave_p1_eng.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	sched := NewScheduler(db, nil)
	c := cron.New()
	started := make(chan struct{})
	release := make(chan struct{})
	if _, err := c.AddFunc("@every 1s", func() {
		select {
		case <-started:
		default:
			close(started)
		}
		<-release
	}); err != nil {
		t.Fatal(err)
	}
	c.Start()

	sched.mu.Lock()
	sched.started = true
	sched.cron = c
	sched.mu.Unlock()

	select {
	case <-started:
	case <-time.After(3 * time.Second):
		close(release)
		t.Fatal("cron job did not start in time")
	}

	// Pause must return error because cron callback is still blocked past 3s.
	if err := sched.Pause(); err == nil {
		close(release)
		t.Fatal("expected Scheduler.Pause to return error when cron callback is blocked")
	}
	// Reload must refuse to spawn a concurrent generation while draining.
	if err := sched.Reload(); err == nil {
		close(release)
		t.Fatal("expected Scheduler.Reload to refuse spawning second generation while draining")
	}

	// Once drained, ScheduleResumeAfterDrain / Reload succeeds.
	close(release)
	sched.ScheduleResumeAfterDrain()
	deadline := time.Now().Add(3 * time.Second)
	resumed := false
	for time.Now().Before(deadline) {
		sched.mu.Lock()
		hasCron := sched.cron != nil && sched.drainingCronDone == nil
		sched.mu.Unlock()
		if hasCron {
			resumed = true
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !resumed {
		t.Fatal("expected scheduler to resume cleanly after drain finished")
	}
	sched.Stop()

	// ExtractVideoCoverWithStem rejects symlink escaping rootDir (if OS permits creating symlink).
	rootDir := filepath.Join(dir, "root")
	outsideDir := filepath.Join(dir, "outside")
	dstDir := filepath.Join(dir, "dst")
	_ = os.MkdirAll(rootDir, 0o755)
	_ = os.MkdirAll(outsideDir, 0o755)
	_ = os.MkdirAll(dstDir, 0o755)
	secretFile := filepath.Join(outsideDir, "secret.mkv")
	_ = os.WriteFile(secretFile, []byte("not-a-video"), 0o644)
	linkPath := filepath.Join(rootDir, "escape.mkv")
	if err := os.Symlink(secretFile, linkPath); err != nil {
		t.Skipf("symlinks unavailable on this OS/privilege level: %v", err)
	}
	drv := storage.NewLocalDriver(rootDir, false, "")
	_, _, coverErr := ExtractVideoCoverWithStem(
		context.Background(),
		drv,
		storage.Entry{Name: "escape.mkv", Path: "/escape.mkv"},
		dstDir,
		"escape",
		ResolvedPlugin{ID: "ext_thumb", Enabled: true, Config: map[string]any{"ffmpegFallback": true}},
	)
	if coverErr != nil && strings.Contains(coverErr.Error(), "未检测到系统 ffmpeg") {
		t.Skip("ffmpeg not installed; cannot hit symlink check after LookPath")
	}
	if coverErr == nil {
		t.Fatal("expected symlink escaping rootDir to be rejected")
	}
}
