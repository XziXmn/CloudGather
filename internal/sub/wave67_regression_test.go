package sub

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

type wave67DupProvider struct {
	name  string
	items []Candidate
}

func (p *wave67DupProvider) Name() string { return p.name }
func (p *wave67DupProvider) Search(_ context.Context, _ SearchQuery) ([]Candidate, error) {
	return p.items, nil
}
func (p *wave67DupProvider) Health(_ context.Context) ProviderHealth {
	return ProviderHealth{Name: p.name, Healthy: true}
}

func TestWave67StreamDuplicateCandidateNoPanicAndClone(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "sub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	eng := NewEngine(db, nil, nil)
	eng.SetProviders(&wave67DupProvider{
		name: "ext_src_demo",
		items: []Candidate{
			{
				Origin: "ext_src_demo",
				Kind:   "share_123",
				Title:  "庆余年 S01E01 4K",
				URL:    "https://www.123pan.com/s/SameKey123",
				Seeds:  1,
				RawMeta: map[string]any{
					"activitySource": "first",
					"nested":         map[string]any{"k": "v"},
				},
			},
			{
				Origin:    "ext_src_demo",
				Kind:      "share_123",
				Title:     "庆余年 S01E01 4K",
				URL:       "https://www.123pan.com/s/SameKey123",
				PassCode:  "ab12",
				SizeBytes: 2048,
				Seeds:     9,
				RawMeta:   map[string]any{"activitySource": "second"},
			},
		},
	})

	var gotEv []ProviderSearchEvent
	kept, _, _ := eng.SearchSourcesStreamFiltered(
		context.Background(),
		SearchQuery{Keyword: "庆余年"},
		[]string{"ext_src_demo"},
		nil,
		func(ev ProviderSearchEvent) {
			if len(ev.Candidates) > 0 && ev.Candidates[0].RawMeta != nil {
				ev.Candidates[0].RawMeta["mutated"] = true
			}
			gotEv = append(gotEv, ev)
		},
	)
	if len(gotEv) == 0 {
		t.Fatal("expected at least one provider event")
	}
	for _, c := range kept {
		if c.RawMeta != nil {
			if _, polluted := c.RawMeta["mutated"]; polluted {
				t.Fatal("callback mutation leaked into engine candidates")
			}
		}
		if c.PassCode != "ab12" || c.SizeBytes != 2048 || c.Seeds != 9 {
			t.Fatalf("duplicate candidate merge failed: %+v", c)
		}
	}

	// Verify siteResultCache deep-clones RawMeta
	cache := newSiteResultCache(0, 8)
	cache.set("k", []Candidate{{
		Title:   "A",
		RawMeta: map[string]any{"nested": map[string]any{"x": "1"}},
	}})
	got1, ok := cache.get("k")
	if !ok || len(got1) != 1 {
		t.Fatal("expected cache hit")
	}
	got1[0].RawMeta["nested"].(map[string]any)["x"] = "mutated"
	got2, ok := cache.get("k")
	if !ok || got2[0].RawMeta["nested"].(map[string]any)["x"] != "1" {
		t.Fatalf("cache RawMeta was mutated by caller: %+v", got2)
	}

	// Verify checkSafeSiteRedirect blocks https->http downgrade, metadata, .localhost, and strips creds cross-host.
	prevReq, _ := http.NewRequest(http.MethodGet, "https://a.example.com/1", nil)
	downReq, _ := http.NewRequest(http.MethodGet, "http://a.example.com/2", nil)
	if err := checkSafeSiteRedirect(downReq, []*http.Request{prevReq}, false); err == nil {
		t.Fatal("expected https->http downgrade redirect to be rejected")
	}
	crossReq, _ := http.NewRequest(http.MethodGet, "https://1.1.1.1/2", nil)
	crossReq.Header.Set("Authorization", "Bearer secret")
	crossReq.Header.Set("Cookie", "sid=1")
	if err := checkSafeSiteRedirect(crossReq, []*http.Request{prevReq}, true); err != nil {
		t.Fatalf("unexpected error for safe cross-host redirect: %v", err)
	}
	if crossReq.Header.Get("Authorization") != "" || crossReq.Header.Get("Cookie") != "" {
		t.Fatal("expected Authorization/Cookie to be stripped on cross-host redirect")
	}
	for _, badURL := range []string{
		"https://metadata.azure.com/metadata",
		"https://sub.localhost/test",
		"https://0177.0.0.1/test",
	} {
		req, _ := http.NewRequest(http.MethodGet, badURL, nil)
		if err := checkSafeSiteRedirect(req, []*http.Request{prevReq}, true); err == nil {
			t.Fatalf("expected redirect to %s to be rejected", badURL)
		}
	}
}

func TestWave67TrackerURLAndBencodeDepthLimit(t *testing.T) {
	blocked := []string{
		"https://0177.0.0.1/scrape",
		"https://metadata.azure.com./scrape",
		"https://foo.localhost/scrape",
		"https://[fe80::1%25eth0]/scrape",
		"https://192.168.1.1/scrape",
		"https://127.0.0.1/scrape",
	}
	for _, u := range blocked {
		if !isBlockedTrackerURL(u) {
			t.Errorf("expected isBlockedTrackerURL(%s) to be true", u)
		}
	}
	if isBlockedTrackerURL("https://tracker.opentrackr.org:1337/scrape") {
		t.Error("expected public tracker URL to be allowed")
	}
	if isPublicTrackerIP(net.ParseIP("127.0.0.1")) || isPublicTrackerIP(net.ParseIP("192.168.31.1")) || isPublicTrackerIP(net.ParseIP("169.254.169.254")) {
		t.Error("expected private/loopback/metadata IP to be rejected by isPublicTrackerIP")
	}
	if !isPublicTrackerIP(net.ParseIP("1.1.1.1")) {
		t.Error("expected 1.1.1.1 to be accepted by isPublicTrackerIP")
	}

	// Build deeply nested bencode payload under an unknown key (>32 levels) and verify rejection.
	var buf bytes.Buffer
	buf.WriteString("d1:x")
	buf.WriteString(strings.Repeat("l", 40))
	buf.WriteString("i1e")
	buf.WriteString(strings.Repeat("e", 40))
	buf.WriteString("e")
	target := make([]byte, 20)
	if _, _, ok := ParseTrackerScrapeResponse(buf.Bytes(), target); ok {
		t.Fatal("expected deeply nested bencode payload to be rejected")
	}
	_ = url.URL{}
}
