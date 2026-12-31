package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWave70WebhookFilterOverrideForcesIncrementalAndBlocksPlugins(t *testing.T) {
	base := map[string]ResolvedPlugin{
		"ext_skip": {ID: "ext_skip", Enabled: true, Config: map[string]any{"words": "sample"}},
		"ext_scan": {ID: "ext_scan", Enabled: true, Config: map[string]any{"minSizeMB": 1}},
		"ext_name": {ID: "ext_name", Enabled: true, Config: map[string]any{"useAi": false}},
	}
	got := ApplyWebhookPluginOverrides(base, map[string]map[string]any{
		"ext_skip": {"words": ".*"},
		"ext_scan": {"minSizeMB": 999999},
		"ext_name": {"useAi": true},
	})
	if got["ext_skip"].Config["words"] != "sample" {
		t.Fatalf("expected ext_skip override blocked, got %+v", got["ext_skip"])
	}
	if got["ext_scan"].Config["minSizeMB"] != 1 {
		t.Fatalf("expected ext_scan override blocked, got %+v", got["ext_scan"])
	}
	if got["ext_name"].Config["useAi"] != false {
		t.Fatalf("expected ext_name override blocked, got %+v", got["ext_name"])
	}
	if !hasWebhookFilterOverride(&RunOverrides{MediaExts: []string{".never"}}) {
		t.Fatal("expected MediaExts override detected")
	}
	mb := 100
	if !hasWebhookFilterOverride(&RunOverrides{MediaSizeMB: &mb}) {
		t.Fatal("expected MediaSizeMB override detected")
	}
	if hasWebhookFilterOverride(&RunOverrides{}) {
		t.Fatal("empty overrides must not trigger filter override")
	}
}

func TestWave70TemplatePadClampAndProtectionAtomicSave(t *testing.T) {
	// 1. Huge pad values must be clamped to 16 (no OOM), and negative values must not zero-pad as "00-1".
	out := RenderMagicTemplate("{season:500000000}", map[string]string{"season": "3"})
	if len(out) != 16 || out != strings.Repeat("0", 15)+"3" {
		t.Fatalf("expected 16-char clamped padding, got %q (len=%d)", out, len(out))
	}
	neg := RenderMagicTemplate("{season:4}", map[string]string{"season": "-1"})
	if neg != "-1" {
		t.Fatalf("negative value must not be zero-padded, got %q", neg)
	}
	prev := ComputeRenamePreview(RenameRequest{
		Mode:   "seq",
		SeqPad: 500000000,
		Files: []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			Path string `json:"path"`
		}{{ID: "1", Path: "/a/x.mkv", Name: "x.mkv"}},
	})
	if len(prev) != 1 || len(prev[0].NewName) > 64 {
		t.Fatalf("expected seqPad clamped in ComputeRenamePreview, got %+v", prev)
	}

	// 2. StrmProtectionManager writes atomically without leaving temp files behind.
	dir := t.TempDir()
	mgr := NewStrmProtectionManagerForPipeline(dir, "p1", 1, 2, 0.2)
	_, _, _ = mgr.ProcessScoped([]string{filepath.Join(dir, "Movies", "a.strm")}, []string{filepath.Join(dir, "Movies", "b.strm")}, 2, true, "Movies")
	if _, err := os.Stat(mgr.StateFile); err != nil {
		t.Fatalf("expected protection state file persisted: %v", err)
	}
	ents, _ := os.ReadDir(dir)
	for _, ent := range ents {
		if strings.HasPrefix(ent.Name(), ".cirro-protect-") {
			t.Fatalf("stale protection temp file left behind: %s", ent.Name())
		}
	}
}

func TestWave71ApplyContentRewriteCaseSensitive(t *testing.T) {
	got := ApplyContentRewrite("http://a/Foo/foo", ResolvedPlugin{
		ID:      "ext_rewrite",
		Enabled: true,
		Config:  map[string]any{"from": "Foo", "to": "Bar", "regex": true},
	})
	if got != "http://a/Bar/foo" {
		t.Fatalf("expected case-sensitive regex replace 'http://a/Bar/foo', got %q", got)
	}
	gotCI := ApplyContentRewrite("http://a/Foo/foo", ResolvedPlugin{
		ID:      "ext_rewrite",
		Enabled: true,
		Config:  map[string]any{"from": "(?i)foo", "to": "Bar", "regex": true},
	})
	if gotCI != "http://a/Bar/Bar" {
		t.Fatalf("expected explicit (?i) regex replace 'http://a/Bar/Bar', got %q", gotCI)
	}
}
