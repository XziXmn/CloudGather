package sub

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestRound8R2SubRobustness(t *testing.T) {
	// 1. CanonicalResourceKey cross-site & 123 multi-domain normalization
	c1 := Candidate{Kind: "share_123", URL: "https://www.123pan.com/s/AbCdEf?pwd=1234", Origin: "tg"}
	c2 := Candidate{Kind: "share_123", URL: "https://www.123684.com/s/AbCdEf", Origin: "aipan", PassCode: "1234"}
	if CanonicalResourceKey(c1) != CanonicalResourceKey(c2) {
		t.Fatalf("expected same canonical key across 123 domains: %q vs %q", CanonicalResourceKey(c1), CanonicalResourceKey(c2))
	}
	deduped := dedupeCandidates([]Candidate{c1, c2})
	if len(deduped) != 1 {
		t.Fatalf("expected 1 deduped candidate across 123 domains, got %d", len(deduped))
	}
	m1 := Candidate{Kind: "magnet", InfoHash: "ABCDEF0123456789ABCDEF0123456789ABCDEF01", Origin: "aipan", Fingerprint: "aipan:mag:1"}
	m2 := Candidate{Kind: "magnet", InfoHash: "abcdef0123456789abcdef0123456789abcdef01", Origin: "gying", Fingerprint: "gying:mag:2"}
	if len(dedupeCandidates([]Candidate{m1, m2})) != 1 {
		t.Fatal("expected magnet deduplication across different origins")
	}

	// 2. MatchSourceSiteFilter gying <-> hgeme bidirectional alias
	if !MatchSourceSiteFilter([]string{"hgeme"}, Candidate{Origin: "gying"}) {
		t.Fatal("expected hgeme whitelist to allow gying candidate")
	}
	if !MatchSourceSiteFilter([]string{"gying"}, Candidate{Origin: "hgeme"}) {
		t.Fatal("expected gying whitelist to allow hgeme candidate")
	}

	// 3. extractPassCodeNear & classifySupportedLink hardening
	if pc := extractPassCodeNear("https://www.123pan.com/s/AbC?pwd=1234%EF%BC%884K%EF%BC%89", "https://www.123pan.com/s/AbC?pwd=1234（4K）", 0, 42); pc != "1234" {
		t.Fatalf("expected clean passcode 1234, got %q", pc)
	}
	txt := "SourceCode2011 Encode2025 https://www.123pan.com/s/AbC 无提取码"
	idx := strings.Index(txt, "https://")
	if pc := extractPassCodeNear("https://www.123pan.com/s/AbC", txt, idx, idx+28); pc != "" {
		t.Fatalf("expected no false passcode from title, got %q", pc)
	}
	if kind := classifySupportedLink("https://evil.example/go?url=https://www.123pan.com/s/abc"); kind != "" {
		t.Fatalf("expected redirect URL rejected, got %q", kind)
	}
	if kind := classifySupportedLink("https://www.123865.com/s/xyz"); kind != "share_123" {
		t.Fatalf("expected valid 123865 link accepted, got %q", kind)
	}

	// 4. Manual subscription with totalEpisode and no schedule source emits missing episodes
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "r8r2.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	eng := NewEngine(db, nil, nil)
	manualSub := store.Subscription{ID: "s_manual", Title: "手动剧", MediaType: "tv", Year: 2025, TotalEpisode: 3, StartEpisode: 1}
	lack, _, missing, _ := eng.computeLackAndPriority(manualSub, map[int]store.SubscriptionEpisode{}, time.Now().UTC(), ScheduleOverride{})
	if lack != 3 || len(missing) != 3 {
		t.Fatalf("expected 3 missing eps for manual sub, got lack=%d missing=%v", lack, missing)
	}

	// 5. ComputeNextCheck does not archive ongoing allowUpgrade show with totalEpisode=0 & showEnded=false
	ongoing := store.Subscription{ID: "s_up", MediaType: "tv", AllowUpgrade: true, TotalEpisode: 0, CurrentPriority: 100, SearchIntervalHours: 6}
	eps := []store.SubscriptionEpisode{{EpisodeNum: 1, Status: "verified", Priority: 100}}
	ws, _, _, _ := ComputeNextCheck(ongoing, eps, time.Now().UTC(), false)
	if ws == "COMPLETED" {
		t.Fatal("expected ongoing upgrade show with totalEpisode=0 not archived COMPLETED")
	}

	// 6. gying PoW respects cancelled context
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := computeGyingPow(cctx, &gyingChallengeData{N: "ff", X: "2", T: 10000}); err == nil {
		t.Fatal("expected computeGyingPow to abort on cancelled ctx")
	}

	// 7. TG public search keeps healthy channel candidates even when one channel fails (without polluting cache)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "bad_ch") {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte(`<div class="tgme_widget_message_wrap"><div class="tgme_widget_message" data-post="good_ch/101"><div class="tgme_widget_message_text">测试好剧 S01E01 https://www.123pan.com/s/good123 提取码: abcd</div><a class="tgme_widget_message_date"><time datetime="2026-12-29T00:00:00+00:00"></time></a></div></div>`))
	}))
	defer srv.Close()
	_, _ = db.UpsertTGSourceChannel(store.TGSourceChannel{ChatRef: "@good_ch", Enabled: true})
	_, _ = db.UpsertTGSourceChannel(store.TGSourceChannel{ChatRef: "@bad_ch", Enabled: true})
	_ = db.SavePlugin("ext_src_tg", true, map[string]any{"mode": "public_web", "baseUrl": srv.URL, "useProxy": false})
	tg := NewTGSearchProvider(db)
	cands, err := tg.Search(context.Background(), SearchQuery{Keyword: "测试好剧", Limit: 5})
	if err != nil || len(cands) == 0 {
		t.Fatalf("expected healthy TG channel result kept despite 1 failed channel, got len=%d err=%v", len(cands), err)
	}
}
