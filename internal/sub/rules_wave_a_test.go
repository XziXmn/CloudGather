package sub

import (
	"strings"
	"testing"
)

func TestWaveARuleParserDoSBLUAndRegexEscapes(t *testing.T) {
	// 1. Deep nesting must fail cleanly instead of stack overflow.
	deepParens := strings.Repeat("(", 60) + "4K" + strings.Repeat(")", 60)
	if err := ValidateRuleString(deepParens); err == nil {
		t.Fatal("expected deep paren nesting to be rejected")
	}
	deepNot := strings.Repeat("!", 60) + "4K"
	if err := ValidateRuleString(deepNot); err == nil {
		t.Fatal("expected deep ! nesting to be rejected")
	}
	if err := ValidateRuleString(strings.Repeat("4K & ", 1000) + "4K"); err == nil {
		t.Fatal("expected oversized rule string to be rejected")
	}

	// 2. BLU rule accuracy: ordinary 2160p HEVC != BLU, BDMV with H.265 == BLU.
	cs, err := CompileRuleString("4K & CNSUB & !BLU")
	if err != nil {
		t.Fatalf("compile failed: %v", err)
	}
	ok, _, _, prio := cs.Evaluate("庆余年 S02E01 2160p HEVC 中字.mkv", "")
	if !ok || prio != 100 {
		t.Fatalf("ordinary 2160p HEVC with Chinese sub should pass !BLU, got ok=%v prio=%d", ok, prio)
	}
	bluSpec := builtinRuleMap["BLU"]
	if matchBuiltin(bluSpec, "庆余年 S02E01 2160p HEVC 中字.mkv", "") {
		t.Fatal("ordinary 2160p HEVC must not match BLU")
	}
	if !matchBuiltin(bluSpec, "Dune.2024.2160p.UHD.BluRay.H.265.BDMV", "") {
		t.Fatal("real UHD BluRay BDMV with H.265 must match BLU")
	}

	// 3. Regex atoms with escaped parens and '>' inside group name should compile & evaluate cleanly.
	cs2, err := CompileRuleString(`4K & re:\(FRDS\) > 1080P & re:(?<g>Wiki)`)
	if err != nil {
		t.Fatalf("expected escaped regex & '>' inside re: to compile, got %v", err)
	}
	if ok, tier, total, _ := cs2.Evaluate("Show.2160p.(FRDS).mkv", ""); !ok || tier != 1 || total != 2 {
		t.Fatalf("tier 1 mismatch: ok=%v tier=%d total=%d", ok, tier, total)
	}
	if ok, tier, total, _ := cs2.Evaluate("Show.1080p.Wiki.mkv", ""); !ok || tier != 2 || total != 2 {
		t.Fatalf("tier 2 mismatch: ok=%v tier=%d total=%d", ok, tier, total)
	}
	if err := ValidateHardFilters("[bad", ""); err == nil {
		t.Fatal("expected invalid includeRegex to be rejected")
	}
}
