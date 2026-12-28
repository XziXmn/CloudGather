package api

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWaveO1PosterCacheLRUAndNoSelfEvict(t *testing.T) {
	s := &Server{}
	// Repeatedly overwrite the same key beyond maxPosterCacheItems and verify list length stays bounded.
	for i := 0; i < maxPosterCacheItems+50; i++ {
		s.putCachedPoster("k_hot", posterCacheEntry{
			data:        []byte{byte(i)},
			contentType: "image/jpeg",
			expiresAt:   time.Now().Add(10 * time.Minute),
		})
	}
	if s.posterCacheList.Len() != 1 || len(s.posterCache) != 1 {
		t.Fatalf("expected single entry after overwrites, got list=%d map=%d", s.posterCacheList.Len(), len(s.posterCache))
	}

	// Fill cache to capacity with fresh entries, refresh k_0, then add one more to confirm k_0 survives.
	for i := 0; i < maxPosterCacheItems; i++ {
		s.putCachedPoster(fmt.Sprintf("k_%d", i), posterCacheEntry{
			data:        []byte("img"),
			contentType: "image/jpeg",
			expiresAt:   time.Now().Add(10 * time.Minute),
		})
	}
	if _, ok := s.getCachedPoster("k_0"); !ok {
		t.Fatal("expected k_0 to hit cache before eviction")
	}
	s.putCachedPoster("k_new", posterCacheEntry{
		data:        []byte("img"),
		contentType: "image/jpeg",
		expiresAt:   time.Now().Add(10 * time.Minute),
	})
	if _, ok := s.getCachedPoster("k_0"); !ok {
		t.Fatal("expected refreshed k_0 to survive LRU eviction")
	}
	if _, ok := s.getCachedPoster("k_1"); ok {
		t.Fatal("expected oldest untouched k_1 to be evicted")
	}
}

func TestWaveO1AIGuardBlocksCrossNodeRewriteClone(t *testing.T) {
	prev := &store.Pipeline{
		ID: "p1",
		Workflow: &store.WorkflowSpec{
			Version: 2,
			Nodes: []store.WorkflowNode{
				{
					ID:   "n_a",
					Type: "strm_gen",
					Modifiers: []store.WorkflowModifier{
						{
							ID:      "mod_rw",
							Type:    "strm_rewrite",
							Enabled: true,
							Config:  map[string]any{"from": "http://a", "to": "http://b"},
						},
					},
				},
				{
					ID:   "n_b",
					Type: "strm_gen",
				},
			},
		},
	}
	cloned := store.Pipeline{
		ID: "p1",
		Workflow: &store.WorkflowSpec{
			Version: 2,
			Nodes: []store.WorkflowNode{
				prev.Workflow.Nodes[0],
				{
					ID:   "n_b",
					Type: "strm_gen",
					Modifiers: []store.WorkflowModifier{
						{
							ID:      "mod_rw",
							Type:    "strm_rewrite",
							Enabled: true,
							Config:  map[string]any{"from": "http://a", "to": "http://b"},
						},
					},
				},
			},
		},
	}
	if err := (&Server{}).validatePipelineOutboundForAI(cloned, prev, store.SystemSettings{}); err == nil {
		t.Fatal("expected AI guard to block cloning enabled strm_rewrite modifier onto another node")
	}
}

func TestWaveO1StripSignedPrefixAndSafeStrmRead(t *testing.T) {
	in := "http://127.0.0.1:8086/play/s/1999999999/deadbeef/id/st1/12345"
	got := stripSignedPlayPrefix(in)
	want := "http://127.0.0.1:8086/play/id/st1/12345"
	if got != want {
		t.Fatalf("stripSignedPlayPrefix got %q want %q", got, want)
	}

	dir := t.TempDir()
	f := filepath.Join(dir, "a.strm")
	if err := os.WriteFile(f, []byte("\n"+in+"\nsecond line\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	line, ok := readSafeFirstLineLimited(f, 64<<10)
	if !ok || line != in {
		t.Fatalf("readSafeFirstLineLimited got (%q,%v)", line, ok)
	}

	big := filepath.Join(dir, "big.strm")
	if err := os.WriteFile(big, make([]byte, (64<<10)+10), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := readSafeFirstLineLimited(big, 64<<10); ok {
		t.Fatal("expected oversized strm file to be rejected")
	}
}

func TestWaveO1NodeIDDoubleColonRejected(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.SavePipeline(store.Pipeline{
		ID:   "p_bad",
		Name: "bad",
		Workflow: &store.WorkflowSpec{
			Version: 2,
			Nodes:   []store.WorkflowNode{{ID: "n::1", Type: "strm_gen"}},
		},
	})
	if err == nil {
		t.Fatal("expected SavePipeline to reject node ID containing ::")
	}
}
