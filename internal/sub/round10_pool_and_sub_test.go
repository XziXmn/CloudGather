package sub

import (
	"testing"
)

func TestRound10SharedTransportAndParserFixes(t *testing.T) {
	// 1. Same proxy URL must reuse the exact same *http.Transport instance with H2 and >=16 idle conns per host.
	tr1, err := getSharedSiteTransport("")
	if err != nil {
		t.Fatal(err)
	}
	tr2, err := getSharedSiteTransport("")
	if err != nil {
		t.Fatal(err)
	}
	if tr1 != tr2 {
		t.Fatalf("expected shared transport reuse for direct mode")
	}
	if !tr1.ForceAttemptHTTP2 || tr1.MaxIdleConnsPerHost < 16 {
		t.Fatalf("unexpected transport config: h2=%v idlePerHost=%d", tr1.ForceAttemptHTTP2, tr1.MaxIdleConnsPerHost)
	}

	// 2. extractPassCodeNear with endIdx=0 parses passCode from title/text.
	if got := extractPassCodeNear("https://www.123pan.com/s/abc", "资源标题 提取码: xy12", 0, 0); got != "xy12" {
		t.Fatalf("expected passCode=xy12, got %q", got)
	}

	// 3. DTS2.0 must NOT be misparsed as Season 2.
	if sh, ok := ExtractSeasonHintExplicit("Show.2024.E05.1080p.DTS2.0.mkv"); ok {
		t.Fatalf("DTS2.0 must not trigger season hint, got S%d", sh)
	}

	// 4. CanonicalResourceKey strips .html on share_123.
	k1 := CanonicalResourceKey(Candidate{Kind: "share_123", URL: "https://www.123pan.com/s/AbCdEf.html"})
	k2 := CanonicalResourceKey(Candidate{Kind: "share_123", URL: "https://www.123pan.com/s/AbCdEf"})
	if k1 != k2 || k1 != "share_123|AbCdEf" {
		t.Fatalf("expected identical canonical keys share_123|AbCdEf, got %q vs %q", k1, k2)
	}

	// 5. extractSiteCandidatesFromText ignores distant sidebar season/zh noise.
	rawText := "https://www.123pan.com/s/CleanLink123 " +
		string(make([]byte, 260)) + " 热门推荐：别的剧 第二季 中字 4K"
	cands := extractSiteCandidatesFromText("s1", "seedhub", "ref1", "测试剧 EP01", rawText, nil)
	if len(cands) != 1 {
		t.Fatalf("expected 1 candidate, got %d", len(cands))
	}
	if cands[0].HasSeasonHint && cands[0].SeasonHint == 2 {
		t.Fatalf("distant sidebar polluted SeasonHint=2: %+v", cands[0])
	}
	if cands[0].HasChineseSub {
		t.Fatalf("distant sidebar polluted HasChineseSub=true: %+v", cands[0])
	}

	// 6. Uppercase HTTPS / urn:BTIH parsing.
	tg := ParseTGMessage("@demo", "1", "HTTPS://www.123pan.com/s/UpperCase1\nmagnet:?xt=urn:BTIH:0123456789abcdef0123456789abcdef01234567")
	if len(tg) != 2 {
		t.Fatalf("expected 2 uppercase tg links parsed, got %d (%+v)", len(tg), tg)
	}
}
