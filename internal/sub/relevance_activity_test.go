package sub

import (
	"context"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

type stubActivityProvider struct {
	name   string
	items  []Candidate
	health ProviderHealth
}

func (p *stubActivityProvider) Name() string                            { return p.name }
func (p *stubActivityProvider) Health(_ context.Context) ProviderHealth { return p.health }
func (p *stubActivityProvider) Search(_ context.Context, _ SearchQuery) ([]Candidate, error) {
	cp := make([]Candidate, len(p.items))
	copy(cp, p.items)
	return cp, nil
}

func TestSearchRelevanceFilteringAndShortASCIIBoundary(t *testing.T) {
	q := SearchQuery{Keyword: "庆余年", Year: 2019}
	cands := []Candidate{
		{Fingerprint: "ok1", Origin: "tg", Kind: "share_123", Title: "庆余年.S01E01.2019.2160p.中字", URL: "https://www.123pan.com/s/ok1", QualityRank: 0, HasChineseSub: true},
		{Fingerprint: "ok2", Origin: "gying", Kind: "magnet", Title: "庆余年 1080p", URL: "magnet:?xt=urn:btih:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", InfoHash: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", QualityRank: 1, Seeds: 42},
		{Fingerprint: "junk1", Origin: "tg", Kind: "magnet", Title: "流浪地球2.2023.4K.中字", URL: "magnet:?xt=urn:btih:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", QualityRank: 0, HasChineseSub: true},
		{Fingerprint: "junk2", Origin: "tg", Kind: "magnet", Title: "高清磁力下载", URL: "magnet:?xt=urn:btih:cccccccccccccccccccccccccccccccccccccccc", QualityRank: 1},
		{Fingerprint: "junk3", Origin: "tg", Kind: "share_123", Title: "庆余年.2024.S02E01.预告片.1080p", URL: "https://www.123pan.com/s/j3", QualityRank: 1},
		{Fingerprint: "junk4", Origin: "tg", Kind: "share_123", Title: "庆余年.2024.1080p", URL: "https://www.123pan.com/s/j4", QualityRank: 1},
	}

	kept, filteredOut := FilterAndScoreSearchCandidates(q, cands)
	if len(kept) != 2 || filteredOut != 4 {
		t.Fatalf("expected 2 kept and 4 filteredOut, got kept=%d filtered=%d list=%+v", len(kept), filteredOut, kept)
	}
	if kept[0].Fingerprint != "ok1" || kept[0].Score <= kept[1].Score {
		t.Fatalf("expected ok1 ranked highest with higher score, got %+v", kept)
	}

	// Short ASCII word boundary check: "It" must NOT match "Limited.Edition.4K"
	relBad, okBad := ComputeTitleRelevance(SearchQuery{Keyword: "It"}, "Limited.Edition.2023.4K.BluRay")
	if okBad || relBad >= 0.45 {
		t.Fatalf("expected short ASCII 'It' rejected against 'Limited.Edition', got rel=%v ok=%v", relBad, okBad)
	}
	relGood, okGood := ComputeTitleRelevance(SearchQuery{Keyword: "It"}, "It.2017.2160p.BluRay")
	if !okGood || relGood < 0.85 {
		t.Fatalf("expected short ASCII 'It' matched against 'It.2017', got rel=%v ok=%v", relGood, okGood)
	}

	// Sequel conflict check: "沙丘2" must reject "沙丘3"
	if _, ok := ComputeTitleRelevance(SearchQuery{Keyword: "沙丘2"}, "沙丘3.2160p.4K"); ok {
		t.Fatal("expected sequel conflict between '沙丘2' and '沙丘3'")
	}
}

func TestParseSeedsAnyAndExtractSeedsFromContext(t *testing.T) {
	cases := []struct {
		in   any
		want int
	}{
		{"120+", 120},
		{"1,234", 1234},
		{"1.2k", 1200},
		{"1.5万", 15000},
		{"45/12", 45},
		{"做种: 42", 42},
		{"未知", -1},
		{float64(88), 88},
	}
	for _, tc := range cases {
		if got := parseSeedsAny(tc.in); got != tc.want {
			t.Fatalf("parseSeedsAny(%v) = %d, want %d", tc.in, got, tc.want)
		}
	}

	if s, ok := ExtractSeedsFromContext("做种: 56 下载: 3"); !ok || s != 56 {
		t.Fatalf("expected 56, got %d %v", s, ok)
	}
	if s, ok := ExtractSeedsFromContext("Seeders: 32 | Leechers: 5"); !ok || s != 32 {
		t.Fatalf("expected 32, got %d %v", s, ok)
	}
	if s, ok := ExtractSeedsFromContext("S:18 / L:4"); !ok || s != 18 {
		t.Fatalf("expected 18, got %d %v", s, ok)
	}
	if s, ok := ExtractSeedsFromContext("沙丘2.2024.1080p.WEB-DL.x265"); ok {
		t.Fatalf("must not extract resolution/year as seeds, got %d", s)
	}
}

func TestDedupeCandidatesUpdatesActivityLabelAndOrigins(t *testing.T) {
	hash := "1111111111111111111111111111111111111111"
	in := []Candidate{
		{Fingerprint: "a", Origin: "tg", Kind: "magnet", Title: "沙丘", URL: "magnet:?xt=urn:btih:" + hash, InfoHash: hash, Seeds: -1, ActivityLabel: "活跃度未知"},
		{Fingerprint: "b", Origin: "gying", Kind: "magnet", Title: "沙丘", URL: "magnet:?xt=urn:btih:" + hash, InfoHash: hash, Seeds: 35, SizeBytes: 4096, ActivityLabel: "高活跃"},
	}
	out := dedupeCandidates(in)
	if len(out) != 1 {
		t.Fatalf("expected 1 deduped candidate, got %d", len(out))
	}
	if out[0].Seeds != 35 || out[0].ActivityLabel != "高活跃" || out[0].SizeBytes != 4096 {
		t.Fatalf("expected updated seeds/label/size, got %+v", out[0])
	}
	if countCandidateOrigins(out[0]) != 2 {
		t.Fatalf("expected 2 origins recorded, got %+v", out[0].RawMeta)
	}
}

func TestParseTrackerScrapeResponse(t *testing.T) {
	hashHex := "2222222222222222222222222222222222222222"
	hashBytes, _ := hex.DecodeString(hashHex)
	// Bencode: d5:filesd20:<rawHash>d8:completei77e10:incompletei12eeee
	var b strings.Builder
	b.WriteString("d5:filesd20:")
	b.Write(hashBytes)
	b.WriteString("d8:completei77e10:incompletei12eeee")
	seeds, leechers, ok := ParseTrackerScrapeResponse([]byte(b.String()), hashBytes)
	if !ok || seeds != 77 || leechers != 12 {
		t.Fatalf("expected (77, 12, true), got (%d, %d, %v)", seeds, leechers, ok)
	}
}

func TestEnrichMagnetActivityFourLevelsAndSearchStream(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "rel_act.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	hashCross := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	hashGying := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	hashScrape := "cccccccccccccccccccccccccccccccccccccccc"
	hashMulti := "dddddddddddddddddddddddddddddddddddddddd"
	hashUnknown := "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"

	eng := NewEngine(db, nil, nil)
	gyingStub := &stubActivityProvider{
		name:   "gying",
		health: ProviderHealth{Name: "gying", Healthy: true},
		items: []Candidate{
			{Fingerprint: "gy1", Origin: "gying", Kind: "magnet", Title: "沙丘2 4K", URL: "magnet:?xt=urn:btih:" + hashGying, InfoHash: hashGying, Seeds: 64, ActivityLabel: "高活跃"},
		},
	}
	eng.SetProviders(gyingStub)
	var probeCalls atomic.Int32
	eng.SetMagnetProbeFn(func(_ context.Context, infoHash, _ string) (MagnetScrapeResult, bool) {
		probeCalls.Add(1)
		if infoHash == hashScrape {
			return MagnetScrapeResult{Seeds: 120, Leechers: 8, Source: "tracker_scrape"}, true
		}
		return MagnetScrapeResult{}, false
	})

	cands := []Candidate{
		{Fingerprint: "c1", Origin: "seedhub", Kind: "magnet", Title: "沙丘2 4K", URL: "magnet:?xt=urn:btih:" + hashCross, InfoHash: hashCross, Seeds: -1},
		{Fingerprint: "c2", Origin: "tg", Kind: "magnet", Title: "沙丘2 4K", URL: "magnet:?xt=urn:btih:" + hashCross, InfoHash: hashCross, Seeds: 15},
		{Fingerprint: "c3", Origin: "seedhub", Kind: "magnet", Title: "沙丘2 1080p", URL: "magnet:?xt=urn:btih:" + hashGying, InfoHash: hashGying, Seeds: -1},
		{Fingerprint: "c4", Origin: "tg", Kind: "magnet", Title: "沙丘2 1080p", URL: "magnet:?xt=urn:btih:" + hashScrape, InfoHash: hashScrape, Seeds: -1},
		{Fingerprint: "c5", Origin: "aipan", Kind: "magnet", Title: "沙丘2 720p", URL: "magnet:?xt=urn:btih:" + hashMulti, InfoHash: hashMulti, Seeds: -1, RawMeta: map[string]any{"origins": []string{"aipan", "seedhub"}}},
		{Fingerprint: "c6", Origin: "tg", Kind: "magnet", Title: "沙丘2 720p", URL: "magnet:?xt=urn:btih:" + hashUnknown, InfoHash: hashUnknown, Seeds: -1},
	}

	out := eng.EnrichMagnetActivity(context.Background(), SearchQuery{Keyword: "沙丘2"}, cands, map[string]bool{"seedhub": true, "tg": true})
	byHash := make(map[string]Candidate)
	for _, c := range out {
		if _, ok := byHash[c.InfoHash]; !ok {
			byHash[c.InfoHash] = c
		}
	}
	if byHash[hashCross].Seeds != 15 || byHash[hashCross].ActivityLabel != "中活跃" {
		t.Fatalf("L1 cross-site enrichment failed: %+v", byHash[hashCross])
	}
	if byHash[hashGying].Seeds != 64 || byHash[hashGying].ActivityLabel != "高活跃" {
		t.Fatalf("L2 gying enrichment failed: %+v", byHash[hashGying])
	}
	if byHash[hashScrape].Seeds != 120 || byHash[hashScrape].ActivityLabel != "极活跃" {
		t.Fatalf("L3 tracker scrape enrichment failed: %+v", byHash[hashScrape])
	}
	if byHash[hashMulti].Seeds != -1 || byHash[hashMulti].ActivityLabel != "多源收录" {
		t.Fatalf("L4 multi-source label failed: %+v", byHash[hashMulti])
	}
	if byHash[hashUnknown].Seeds != -1 || byHash[hashUnknown].ActivityLabel != "活跃度未知" {
		t.Fatalf("L4 unknown label failed: %+v", byHash[hashUnknown])
	}

	// Second call hits 30m cache for hashScrape
	prevCalls := probeCalls.Load()
	_ = eng.EnrichMagnetActivity(context.Background(), SearchQuery{Keyword: "沙丘2"}, []Candidate{
		{Fingerprint: "c4b", Origin: "tg", Kind: "magnet", Title: "沙丘2 1080p", URL: "magnet:?xt=urn:btih:" + hashScrape, InfoHash: hashScrape, Seeds: -1},
	}, map[string]bool{"gying": true})
	if probeCalls.Load() != prevCalls {
		t.Fatalf("expected scrape cache hit for %s, got prev=%d now=%d", hashScrape, prevCalls, probeCalls.Load())
	}

	// End-to-end SearchSourcesStreamFiltered removes irrelevant candidates and orders by Score DESC
	eng2 := NewEngine(db, nil, nil)
	eng2.SetProviders(
		&stubActivityProvider{
			name:   "seedhub",
			health: ProviderHealth{Name: "seedhub", Healthy: true},
			items: []Candidate{
				{Fingerprint: "s_bad", Origin: "seedhub", Kind: "magnet", Title: "无关电影 2025 4K", URL: "magnet:?xt=urn:btih:ffffffffffffffffffffffffffffffffffffffff", QualityRank: 0},
				{Fingerprint: "s_ok", Origin: "seedhub", Kind: "magnet", Title: "庆余年 S01E01 2160p 中字", URL: "magnet:?xt=urn:btih:1234567890abcdef1234567890abcdef12345678", InfoHash: "1234567890abcdef1234567890abcdef12345678", QualityRank: 0, HasChineseSub: true, Seeds: -1},
			},
		},
		&stubActivityProvider{
			name:   "gying",
			health: ProviderHealth{Name: "gying", Healthy: true},
			items: []Candidate{
				{Fingerprint: "g_ok", Origin: "gying", Kind: "magnet", Title: "庆余年 S01E01 2160p 中字", URL: "magnet:?xt=urn:btih:1234567890abcdef1234567890abcdef12345678", InfoHash: "1234567890abcdef1234567890abcdef12345678", QualityRank: 0, HasChineseSub: true, Seeds: 90, ActivityLabel: "高活跃"},
			},
		},
	)
	_ = db.SavePlugin("ext_src_seedhub", true, map[string]any{})
	_ = db.SavePlugin("ext_src_gying", true, map[string]any{})
	final, _, filtered := eng2.SearchSourcesStreamFiltered(context.Background(), SearchQuery{Keyword: "庆余年"}, []string{"seedhub", "gying"}, nil, nil)
	if len(final) != 1 || filtered != 1 {
		t.Fatalf("expected 1 kept and 1 filtered, got len=%d filtered=%d final=%+v", len(final), filtered, final)
	}
	if final[0].Seeds != 90 || final[0].ActivityLabel != "高活跃" || final[0].Score <= 0 {
		t.Fatalf("expected enriched high-score candidate, got %+v", final[0])
	}
	_ = fmt.Sprint(final[0].RawMeta)
}
