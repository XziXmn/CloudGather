package sub

import (
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWaveBParsingAndCustomWords(t *testing.T) {
	if eps := ExtractEpisodes("The 05-12 4K.mkv"); len(eps) != 0 {
		t.Fatalf("expected no false episodes for 'The 05-12 4K.mkv', got %v", eps)
	}
	if eps := ExtractEpisodes("Movie 全3D 全60fps 全10bit.mkv"); len(eps) != 0 {
		t.Fatalf("expected no false episodes for technical tags, got %v", eps)
	}
	if eps := ExtractEpisodes("动漫【E05】1080p.mkv"); len(eps) != 1 || eps[0] != 5 {
		t.Fatalf("expected [5] for '动漫【E05】1080p.mkv', got %v", eps)
	}

	s := store.Subscription{
		Title:       "测试剧",
		MediaType:   "tv",
		SeasonNum:   1,
		ZhOnly:      true,
		MinQuality:  "4k",
		CustomWords: "超高清 => 2160p\n官译 => 中字",
	}
	ranked := ScoreAndRankCandidatesWithRules(s, []int{1}, []Candidate{{
		Fingerprint: "cw:1", Origin: "tg", Kind: "share_123",
		Title: "测试剧 S01E01 超高清 官译", URL: "https://www.123pan.cn/s/cw1",
		Episodes: []int{1}, QualityRank: 3, HasChineseSub: false,
	}}, nil, "")
	if len(ranked) != 1 || ranked[0].QualityRank != 0 || !ranked[0].HasChineseSub {
		t.Fatalf("expected CustomWords to recompute QR=0 and HasChineseSub=true, got %+v", ranked)
	}

	gcid := "0123456789abcdef0123456789abcdef01234567"
	msg := "测试剧 S01E01 2160p 中字\n" + gcid + "#12345#测试剧S01E01.mkv\nhttps://www.123pan.cn/s/nopass\nhttps://www.guangyapan.com/s/haspass 提取码: Ab12"
	cands := ParseTGMessage("@ch", "99", msg)
	foundGCID := false
	for _, c := range cands {
		if c.Kind == "rapid" {
			foundGCID = true
		}
		if c.Kind == "share_123" && c.PassCode != "" {
			t.Fatalf("nopass 123 link bled passcode from next link: %q", c.PassCode)
		}
		if c.Kind == "share_guangya" && c.PassCode != "Ab12" {
			t.Fatalf("expected guangya link passcode Ab12, got %q", c.PassCode)
		}
	}
	if !foundGCID {
		t.Fatalf("expected 40-char GCID rapid link parsed, got %+v", cands)
	}
}

type failProvider struct {
	name  string
	calls atomic.Int32
}

func (f *failProvider) Name() string                         { return f.name }
func (f *failProvider) Health(context.Context) ProviderHealth { return ProviderHealth{Name: f.name, Healthy: true} }
func (f *failProvider) Search(context.Context, SearchQuery) ([]Candidate, error) {
	f.calls.Add(1)
	return nil, errors.New("upstream boom")
}

func TestWaveBProviderBudgetAllowAndScheduleRange(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "wave_b_budget.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	eng := NewEngine(db, nil, nil)
	fp := &failProvider{name: "flaky"}
	eng.SetProviders(fp)
	for i := 0; i < 4; i++ {
		_, errs := eng.SearchAllSources(context.Background(), SearchQuery{Keyword: "test"})
		if i == 3 && len(errs) == 0 {
			t.Fatal("expected cooldown notice on 4th call")
		}
	}
	if fp.calls.Load() != 3 {
		t.Fatalf("expected 4th call short-circuited by ProviderBudget.Allow, got %d calls", fp.calls.Load())
	}

	s := store.Subscription{
		StartEpisode: 13, TotalEpisode: 14, AllowUpgrade: true, CurrentPriority: 40,
		WindowRetryCount: 10, WindowState: "WINDOW_ACTIVE",
	}
	eps := []store.SubscriptionEpisode{
		{SeasonNum: 1, EpisodeNum: 1, Status: "missing"},
		{SeasonNum: 1, EpisodeNum: 12, Status: "missing"},
		{SeasonNum: 1, EpisodeNum: 13, Status: "verified"},
		{SeasonNum: 1, EpisodeNum: 14, Status: "verified"},
	}
	ws, _, _, alert := ComputeNextCheck(s, eps, time.Now().UTC(), true)
	if ws == "MISSING_ALERT" || alert {
		t.Fatalf("E01..E12 must not trigger MISSING_ALERT when startEpisode=13, got ws=%s alert=%v", ws, alert)
	}
	if ws == "COMPLETED" {
		t.Fatalf("showEnded with AllowUpgrade=true and priority=40 must NOT prematurely complete, got ws=%s", ws)
	}
	s.CurrentPriority = 100
	wsDone, _, _, _ := ComputeNextCheck(s, eps, time.Now().UTC(), true)
	if wsDone != "COMPLETED" {
		t.Fatalf("expected COMPLETED once priority hits 100, got %s", wsDone)
	}
}
