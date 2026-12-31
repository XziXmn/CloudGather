package sub

import (
	"testing"
	"time"
)

func TestWave72CFSessionStoreReset(t *testing.T) {
	var s cfSessionStore
	s.updateMemory("https://seedhub.example", "cf_old=1", "OldUA")
	ck, ua := s.current(SitePluginConfig{BaseURL: "https://seedhub.example", Raw: map[string]any{"cookie": "db=2"}})
	if ck != "cf_old=1" || ua != "OldUA" {
		t.Fatalf("expected memory session before reset, got ck=%q ua=%q", ck, ua)
	}
	s.reset()
	ck2, ua2 := s.current(SitePluginConfig{BaseURL: "https://seedhub.example", Raw: map[string]any{"cookie": "db=2", "userAgent": "DBUA"}})
	if ck2 != "db=2" || ua2 != "DBUA" {
		t.Fatalf("expected db values after reset, got ck=%q ua=%q", ck2, ua2)
	}
	if !s.lastSolveAt.Equal(time.Time{}) {
		t.Fatalf("expected lastSolveAt zeroed after reset, got %v", s.lastSolveAt)
	}
}

func TestWave72DedupeCandidatesMergesOrigins(t *testing.T) {
	c1 := Candidate{Kind: "magnet", URL: "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567", Origin: "nyaa"}
	c2 := Candidate{
		Kind:    "magnet",
		URL:     "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567",
		Origin:  "seedhub",
		RawMeta: map[string]any{"origins": []string{"seedhub", "aipan"}},
	}
	out := dedupeCandidates([]Candidate{c1, c2})
	if len(out) != 1 {
		t.Fatalf("expected 1 deduped candidate, got %d", len(out))
	}
	origins, _ := out[0].RawMeta["origins"].([]string)
	seen := map[string]bool{}
	for _, o := range origins {
		seen[o] = true
	}
	for _, want := range []string{"nyaa", "seedhub", "aipan"} {
		if !seen[want] {
			t.Fatalf("expected merged origins to include %q, got %v", want, origins)
		}
	}
}
