package mediawarp

import (
	"strings"
	"testing"

	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	"golang.org/x/text/transform"
)

func TestWaveM2B_SubtitleDecodeCJKNotHijackedByWin1252(t *testing.T) {
	mustEncode := func(name string, tr transform.Transformer, s string) []byte {
		t.Helper()
		b, _, err := transform.Bytes(tr, []byte(s))
		if err != nil {
			t.Fatalf("encode %s failed: %v", name, err)
		}
		return b
	}

	// Shift-JIS short subtitle with kanji containing 0x91-0x97 lead bytes and 0x40-0x7E trail bytes
	sjisText := "1\n00:00:01,000 --> 00:00:04,000\n全国大会\n\n2\n00:00:05,000 --> 00:00:08,000\n全開テスト\n"
	sjisBytes := mustEncode("sjis", japanese.ShiftJIS.NewEncoder(), sjisText)
	if got := string(DecodeSubtitleUTF8(sjisBytes)); !strings.Contains(got, "全国大会") || !strings.Contains(got, "全開テスト") {
		t.Fatalf("Shift-JIS subtitle misdecoded: %q", got)
	}

	// Short Big5 subtitle
	big5Text := "1\n00:00:01,000 --> 00:00:03,000\n繁體字幕測試\n"
	big5Bytes := mustEncode("big5", traditionalchinese.Big5.NewEncoder(), big5Text)
	if got := string(DecodeSubtitleUTF8(big5Bytes)); !strings.Contains(got, "繁體字幕測試") {
		t.Fatalf("Big5 subtitle misdecoded: %q", got)
	}

	// Short GB18030 subtitle
	gbText := "1\n00:00:01,000 --> 00:00:03,000\n简体中文字幕测试\n"
	gbBytes := mustEncode("gb18030", simplifiedchinese.GB18030.NewEncoder(), gbText)
	if got := string(DecodeSubtitleUTF8(gbBytes)); !strings.Contains(got, "简体中文字幕测试") {
		t.Fatalf("GB18030 subtitle misdecoded: %q", got)
	}

	// Genuine Western European Windows-1252 subtitle
	winText := "1\n00:00:01,000 --> 00:00:03,000\n“Hello” Café — It’s fine\n"
	winBytes := mustEncode("win1252", charmap.Windows1252.NewEncoder(), winText)
	if got := string(DecodeSubtitleUTF8(winBytes)); !strings.Contains(got, "“Hello” Café") || !strings.Contains(got, "It’s fine") {
		t.Fatalf("Windows-1252 subtitle misdecoded: %q", got)
	}
}
