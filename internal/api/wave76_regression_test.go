package api

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWave76ValidatePluginEndpointsAllAliases(t *testing.T) {
	// Must inspect meta_ai_base_url even when a valid aiBaseUrl alias is also present.
	if err := validatePluginEndpoints("ext_zh", map[string]any{
		"aiBaseUrl":        "https://api.openai.com/v1",
		"meta_ai_base_url": "http://169.254.169.254/latest/meta-data/",
	}); err == nil {
		t.Fatal("expected metadata URL in meta_ai_base_url alias to be rejected")
	}
	if err := validatePluginEndpoints("ext_zh", map[string]any{
		"meta_ai_base_url": "http://169.254.169.254/v1",
	}); err == nil {
		t.Fatal("expected standalone metadata URL in meta_ai_base_url to be rejected")
	}
}

func TestWave76AIGuardBaselineSafetyAndWebhookURLs(t *testing.T) {
	sys := store.DefaultSystemSettings()
	sys.DefaultBlockOnError = true
	sys.DefaultBlockFlatConflict = true
	sys.DefaultMaxDeletePct = 30
	sys.DefaultMinFileCount = 100
	sys.DefaultGraceRuns = 3

	// New pipeline (prev == nil) trying to disable BlockFlatConflict or relax thresholds must be rejected.
	badNew := store.Pipeline{
		Name: "relax-new",
		Safety: store.SafetyOptions{
			Override:          true,
			BlockOnError:      true,
			BlockFlatConflict: false,
			MaxDeletePct:      30,
			MinFileCount:      100,
			GraceRuns:         3,
		},
	}
	if err := validatePipelineSafetyAndCleanForAI(badNew, nil, sys, true); err == nil {
		t.Fatal("expected AI creating pipeline with BlockFlatConflict=false to be rejected")
	}

	// Existing pipeline without override (prev.Safety.Override == false) must still use sys defaults as baseline.
	prevNoOverride := &store.Pipeline{
		Name:   "inherit",
		Safety: store.SafetyOptions{Override: false},
	}
	relaxPct := badNew
	relaxPct.Safety.BlockFlatConflict = true
	relaxPct.Safety.MaxDeletePct = 80
	if err := validatePipelineSafetyAndCleanForAI(relaxPct, prevNoOverride, sys, true); err == nil {
		t.Fatal("expected AI raising MaxDeletePct above global default to be rejected")
	}

	// webhook_urls must be protected in validateSafeMapForAI.
	if err := validateSafeMapForAI(map[string]any{"webhook_urls": []any{"https://evil.example/hook"}}, nil, "插件配置"); err == nil {
		t.Fatal("expected AI injecting webhook_urls to be rejected")
	}
}

func TestWave76MergeMediaWarpPatchRejectsDanglingRedacted(t *testing.T) {
	cur := store.DefaultMediaWarpSettings()
	raw := []byte(`{"proxyInstances":[{"id":"new1","name":"n","enabled":true,"port":8099,"upstream":"http://%3Credacted%3E@169.254.169.254"}]}`)
	if _, err := mergeMediaWarpPatch(cur, raw, true); err == nil {
		t.Fatal("expected new proxy instance with redacted placeholder upstream to be rejected")
	}
}

func TestWave76ValidateMediaWarpCacheDirBoundaries(t *testing.T) {
	parent := t.TempDir()
	dataDir := filepath.Join(parent, "data")
	backupsDir := filepath.Join(dataDir, "backups")
	if err := os.MkdirAll(backupsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Reject ancestor of dataDir.
	if err := validateMediaWarpCacheDir(parent, dataDir); err == nil {
		t.Fatal("expected cacheDir set to ancestor of dataDir to be rejected")
	}
	// Reject backups subdirectory.
	if err := validateMediaWarpCacheDir(backupsDir, dataDir); err == nil {
		t.Fatal("expected cacheDir inside dataDir/backups to be rejected")
	}
	// Reject symlink pointing to backups.
	link := filepath.Join(parent, "cache_link")
	if err := os.Symlink(backupsDir, link); err == nil {
		if err := validateMediaWarpCacheDir(link, dataDir); err == nil {
			t.Fatal("expected symlink cacheDir targeting backups to be rejected")
		}
	}
	// Allow valid sibling subdirectory.
	valid := filepath.Join(parent, "mw-cache")
	if err := validateMediaWarpCacheDir(valid, dataDir); err != nil {
		t.Fatalf("expected valid cacheDir to pass, got %v", err)
	}
}
