package sub

import (
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestFilterRuleGroupParserAndEvaluator(t *testing.T) {
	ruleStr := "(4K & CNSUB & !BLU) > (4K & !BLU) > (1080P & (REMUX | WEBDL) & CNSUB) > 720P"
	if err := ValidateRuleString(ruleStr); err != nil {
		t.Fatalf("expected valid rule string, got %v", err)
	}
	if err := ValidateRuleString("UNKNOWN_TOKEN & 4K"); err == nil {
		t.Fatalf("expected error on unknown rule token")
	}
	if err := ValidateRuleString("(4K & CNSUB"); err == nil {
		t.Fatalf("expected error on unclosed parenthesis")
	}
	if err := ValidateRuleString("4K > "); err == nil {
		t.Fatalf("expected error on empty priority layer")
	}

	cs, err := CompileRuleString(ruleStr)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		title    string
		origLang string
		wantHit  bool
		wantTier int
		wantPrio int
	}{
		{"Dune.2024.2160p.WEB-DL.HDR.DDP5.1.中字.mkv", "en", true, 1, 100},
		{"Dune.2024.2160p.WEB-DL.10GB.mkv", "en", true, 2, 70}, // 10GB must NOT match CNSUB
		{"国产剧.2024.4K.WEB-DL.mkv", "zh", true, 1, 100},         // origLang=zh triggers CNSUB
		{"Show.2024.1080p.REMUX.CHS.mkv", "en", true, 3, 40},
		{"Show.2024.720p.WEB-DL.mkv", "en", true, 4, 10},
		{"Show.2024.480p.HDTV.mkv", "en", false, 0, 0},
		{"Dune.2024.UHD.BluRay.2160p.BDMV.CHS", "en", false, 0, 0}, // BLU excluded in tier 1 & 2
	}
	for _, tc := range cases {
		hit, tier, _, prio := cs.Evaluate(tc.title, tc.origLang)
		if hit != tc.wantHit || tier != tc.wantTier || prio != tc.wantPrio {
			t.Fatalf("Evaluate(%q, %q) = (hit=%v tier=%d prio=%d), want (%v %d %d)",
				tc.title, tc.origLang, hit, tier, prio, tc.wantHit, tc.wantTier, tc.wantPrio)
		}
	}

	// Custom regex atom
	reCS, err := CompileRuleString("4K & re:(FRDS|Wiki) > 1080P")
	if err != nil {
		t.Fatal(err)
	}
	if hit, tier, _, prio := reCS.Evaluate("Movie.2024.2160p.FRDS.mkv", "en"); !hit || tier != 1 || prio != 100 {
		t.Fatalf("expected custom regex atom hit tier 1, got hit=%v tier=%d prio=%d", hit, tier, prio)
	}
}

func TestCustomWordsAndHardFiltersAndScoring(t *testing.T) {
	cleaned, off := ApplyCustomWords("[混乱组] 某老番 2nd Season - 14 1080p 中字", "混乱组\n2nd Season => S02\nS02 <> EP-12")
	if cleaned == "" || off != -12 {
		t.Fatalf("ApplyCustomWords got cleaned=%q off=%d", cleaned, off)
	}
	subItem := store.Subscription{
		ID:           "s1",
		Title:        "某老番",
		SeasonNum:    2,
		ZhOnly:       true,
		MinQuality:   "1080p",
		Quality:      "WEB-?DL",
		IncludeRegex: "中字|CHS",
		ExcludeRegex: "预告",
		SourceSites:  []string{"tg:@duck_pan"},
		CustomWords:  "混乱组\n2nd Season => S02\nS02 <> EP-12",
	}
	rules, _ := CompileRuleString("4K & CNSUB > 1080P & CNSUB")
	cands := []Candidate{
		{Origin: "tg", OriginRef: "tg:@duck_pan:1", Kind: "share_123", Title: "[混乱组] 某老番 2nd Season E14 1080p WEB-DL 中字", HasChineseSub: true, QualityRank: 1},
		{Origin: "tg", OriginRef: "tg:@duck_pan:2", Kind: "rapid", Title: "[混乱组] 某老番 2nd Season E14 1080p WEB-DL 中字", HasChineseSub: true, QualityRank: 1},
		{Origin: "tg", OriginRef: "tg:@other:3", Kind: "share_123", Title: "某老番 S02E02 4K WEB-DL 中字", HasChineseSub: true, QualityRank: 0},       // filtered by source_sites
		{Origin: "tg", OriginRef: "tg:@duck_pan:4", Kind: "share_123", Title: "某老番 S02E02 4K WEB-DL 中字 预告", HasChineseSub: true, QualityRank: 0}, // filtered by excludeRegex
	}
	ranked := ScoreAndRankCandidatesWithRules(subItem, []int{2}, cands, rules, "ja")
	if len(ranked) != 2 {
		t.Fatalf("expected 2 ranked candidates, got %d: %+v", len(ranked), ranked)
	}
	// Rapid (zero-traffic, +32) must outrank regular new cloud share (+25) at same rule priority.
	if ranked[0].Kind != "rapid" {
		t.Fatalf("expected rapid candidate ranked first, got %+v", ranked[0])
	}
	if len(ranked[0].Episodes) != 1 || ranked[0].Episodes[0] != 2 {
		t.Fatalf("expected episode adjusted 14-12=2, got %v", ranked[0].Episodes)
	}
}

func TestParseTGMessageExtractsRapidLinks(t *testing.T) {
	msg := "测试剧 S01E05 4K 中字\n123://Test.S01E05.4K.mkv|1048576|5d41402abc4b2a76b9719d911017c592\nhttps://www.123pan.com/s/xyz-123 提取码: abcd\n5d41402abc4b2a76b9719d911017c592#2048#Demo.mkv"
	cands := ParseTGMessage("@duck_pan", "m99", msg)
	kinds := map[string]int{}
	for _, c := range cands {
		kinds[c.Kind]++
	}
	if kinds["rapid"] < 2 || kinds["share_123"] != 1 {
		t.Fatalf("expected >=2 rapid and 1 share_123 candidates, got %+v (%+v)", kinds, cands)
	}
}

func TestMatchHardFiltersWithSharer(t *testing.T) {
	subInc := store.Subscription{IncludeRegex: "Qige|优质组"}
	if !MatchHardFiltersWithSharer(subInc, "测试剧 S01E01 1080P", "Qige") {
		t.Fatal("expected IncludeRegex to match sharer")
	}
	if MatchHardFiltersWithSharer(subInc, "测试剧 S01E01 1080P", "广告号") {
		t.Fatal("expected IncludeRegex to reject non-matching sharer and title")
	}
	subExc := store.Subscription{ExcludeRegex: "广告号"}
	if MatchHardFiltersWithSharer(subExc, "测试剧 S01E01 1080P", "广告号") {
		t.Fatal("expected ExcludeRegex to reject matching sharer")
	}
	subRes := store.Subscription{Resolution: "4K"}
	if MatchHardFiltersWithSharer(subRes, "测试剧 S01E01 1080P", "某4K大神") {
		t.Fatal("resolution filter must NOT match sharer nickname")
	}
}
