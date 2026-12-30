package sub

import "testing"

func TestTGShareURLCleaningAndDedupe(t *testing.T) {
	msg := "名称：测试剧 第二季\n" +
		"https://www.123pan.com/s/oec7Vv-BRpWh?提取码：iBBN\n" +
		"https://www.123pan.com/s/oec7Vv-BRpWh?%E6%8F%90%E5%8F%96%E7%A0%81%EF%BC%9AiBBN\n" +
		"https://www.123684.com/s/RWJUVv-SUIq?pwd=ZY4K#"
	cands := ParseTGMessage("@wp123zy", "1610", msg)
	if len(cands) != 2 {
		t.Fatalf("expected 2 deduped candidates, got %d: %+v", len(cands), cands)
	}
	if cands[0].URL != "https://www.123pan.com/s/oec7Vv-BRpWh" || cands[0].PassCode != "iBBN" {
		t.Fatalf("expected clean URL & passCode iBBN, got url=%q pass=%q", cands[0].URL, cands[0].PassCode)
	}
	if cands[1].URL != "https://www.123684.com/s/RWJUVv-SUIq?pwd=ZY4K" || cands[1].PassCode != "ZY4K" {
		t.Fatalf("expected stripped trailing #, got url=%q pass=%q", cands[1].URL, cands[1].PassCode)
	}
}
