package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWaveISchedulerReloadBeforeStartIsNoop(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	r := NewRunner(db, nil)
	s := NewScheduler(db, r)
	if err := s.Reload(); err != nil {
		t.Fatalf("Reload before Start failed: %v", err)
	}
	s.Stop()
}

func TestWaveIVerifyCleanupStrictEpisodeMatch(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	mediaRoot := filepath.Join(dir, "media")
	if err := os.MkdirAll(filepath.Join(mediaRoot, "Show", "Season 1"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	oldFile := filepath.Join(mediaRoot, "Show", "Season 1", "Show.S01E01.720p.mkv")
	otherEp := filepath.Join(mediaRoot, "Show", "Season 1", "Show.S01E02.1080p.mkv")
	if err := os.WriteFile(oldFile, []byte("old-ep1"), 0o644); err != nil {
		t.Fatalf("write oldFile: %v", err)
	}
	if err := os.WriteFile(otherEp, []byte("new-ep2-data"), 0o644); err != nil {
		t.Fatalf("write otherEp: %v", err)
	}

	_, err = db.SaveStorage(store.Storage{
		ID:         "local_test",
		Name:       "local",
		DriverType: "local",
		Config:     store.StorageConfig{RootPath: mediaRoot},
	})
	if err != nil {
		t.Fatalf("save storage: %v", err)
	}

	subObj, err := db.SaveSubscription(store.Subscription{
		ID:               "sub1",
		Title:            "Show",
		MediaType:        "tv",
		SeasonNum:        1,
		PrimaryStorageID: "local_test",
		PrimaryDstPath:   "/Show",
		Status:           "airing",
	})
	if err != nil {
		t.Fatalf("save sub: %v", err)
	}
	if err := db.UpsertSubscriptionEpisode(store.SubscriptionEpisode{
		SubscriptionID:  subObj.ID,
		SeasonNum:       1,
		EpisodeNum:      2,
		Status:          "verified",
		TargetStorageID: "local_test",
		LandedPath:      "/Show/Season 1/Show.S01E02.1080p.mkv",
	}); err != nil {
		t.Fatalf("upsert ep2: %v", err)
	}

	delID, err := db.EnqueueCleanup(store.CleanupItem{
		Origin:       "sub_upgrade",
		TaskID:       subObj.ID,
		Task:         subObj.Title,
		File:         "local_test:/Show/Season 1/Show.S01E01.720p.mkv",
		TargetRef:    "local_test:/Show/Season 1/Show.S01E01.missing.mkv",
		ExpectedSize: 4,
		Due:          time.Now().Add(-time.Minute).UTC().Format(time.RFC3339),
	})
	if err != nil {
		t.Fatalf("enqueue deletion: %v", err)
	}

	deleted, deferred := verifyOneCleanupItem(db, delID, time.Now())
	if deleted || !deferred {
		t.Fatalf("expected cleanup to defer when only S01E02 is verified, got deleted=%v deferred=%v", deleted, deferred)
	}
	if _, err := os.Stat(oldFile); err != nil {
		t.Fatalf("old S01E01 must remain untouched, stat err: %v", err)
	}

	// Now land the matching S01E01 replacement.
	sameEp := filepath.Join(mediaRoot, "Show", "Season 1", "Show.S01E01.1080p.mkv")
	if err := os.WriteFile(sameEp, []byte("new-ep1-verified"), 0o644); err != nil {
		t.Fatalf("write sameEp: %v", err)
	}
	if err := db.UpsertSubscriptionEpisode(store.SubscriptionEpisode{
		SubscriptionID:  subObj.ID,
		SeasonNum:       1,
		EpisodeNum:      1,
		Status:          "verified",
		TargetStorageID: "local_test",
		LandedPath:      "/Show/Season 1/Show.S01E01.1080p.mkv",
	}); err != nil {
		t.Fatalf("upsert ep1: %v", err)
	}

	if err := db.UpdateCleanupStatus(delID, "ready", "retry after matching S01E01 landed"); err != nil {
		t.Fatalf("reset cleanup status: %v", err)
	}
	deleted, _ = verifyOneCleanupItem(db, delID, time.Now())
	if !deleted {
		t.Fatal("expected cleanup to proceed once matching S01E01 replacement is verified")
	}
}

func TestWaveIWriteFileAtomicPreservesMode(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "sample.txt")
	if err := os.WriteFile(p, []byte("v1"), 0o640); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := writeFileAtomic(p, []byte("v2")); err != nil {
		t.Fatalf("writeFileAtomic: %v", err)
	}
	info, err := os.Stat(p)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if got := info.Mode().Perm(); got == 0o600 {
		t.Fatalf("writeFileAtomic must not leave temp file mode 0600, got %o", got)
	}
}

func TestWaveIExportDiagnosticsRedactsPII(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	_, _ = db.SaveStorage(store.Storage{
		ID:         "s1",
		Name:       "dav",
		DriverType: "webdav",
		Config:     store.StorageConfig{Host: "https://dav.example", Username: "alice-secret-user"},
	})
	sys, _ := db.GetSystemSettings()
	sys.NotifyTGChatID = "9876543210"
	sys.NotifyMuseChatID = "muse-chat-secret"
	_ = db.SaveSystemSettings(sys)
	mw, _ := db.GetMediaWarpSettings()
	mw.BaseURL = "https://user:pass@mw.example.com?token=mwsecret"
	_ = db.SaveMediaWarpSettings(mw)

	raw, err := ExportDiagnostics(db, "v2-test", dir)
	if err != nil {
		t.Fatalf("ExportDiagnostics: %v", err)
	}
	text := string(raw)
	for _, leak := range []string{"alice-secret-user", "9876543210", "muse-chat-secret", "mwsecret"} {
		if strings.Contains(text, leak) {
			t.Fatalf("ExportDiagnostics leaked sensitive value %q", leak)
		}
	}
}
