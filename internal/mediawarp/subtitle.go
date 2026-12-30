package mediawarp

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"html"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	txunicode "golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

const (
	maxSubtitleTranscodeBytes = 8 << 20
	maxSubtitleCues           = 20000
	maxSubtitleCueTextBytes   = 16384
	ASSHeader1                = `[Script Info]
; This is an Advanced Sub Station Alpha v4+ script.
Title:
ScriptType: v4.00+
Collisions: Normal
PlayResX: 1920
PlayResY: 1080
ScaledBorderAndShadow: yes
PlayDepth: 0

[V4+ Styles]`
	ASSHeader2 = `[Events]
Format: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text`
)

var (
	reASSInfoHead   = regexp.MustCompile(`(?im)^\[script info\]`)
	reASSEventsHead = regexp.MustCompile(`(?im)^\[events\]`)
	reSRTDetect     = regexp.MustCompile(`(?m)^\s*(?:\d+\s*\n\s*)?-?\d{1,2}:\d{2}:\d{2}[,.]\d{1,3}\s*-->\s*-?\d{1,2}:\d{2}:\d{2}[,.]\d{1,3}`)
	reVTTTimeDetect = regexp.MustCompile(`(?m)^\s*(?:\d{1,2}:)?\d{2}:\d{2}\.\d{1,3}\s*-->\s*(?:\d{1,2}:)?\d{2}:\d{2}\.\d{1,3}`)
	reCueTimeRange  = regexp.MustCompile(`^\s*(-?\d{1,2}:)?(\d{2}:\d{2})[,.](\d{1,3})\s*-->\s*(-?\d{1,2}:)?(\d{2}:\d{2})[,.](\d{1,3})(.*)$`)
	reVTTLinePct    = regexp.MustCompile(`(?i)(?:^|\s)line:(\d+(?:\.\d+)?)(%)?(?:\s|$|,)`)
	reASSTagKeep    = regexp.MustCompile(`\{\\(?:an[1-9]|a\d+|pos\([^}]*\)|move\([^}]*\)|fn[^\\}]*|fs\d+(?:\.\d+)?|b[01]|i[01]|u[01]|s[01]|[1-4]?c&H[0-9A-Fa-f]+&|[1-4]?alpha&H[0-9A-Fa-f]+&|fad\([^}]*\)|fade\([^}]*\)|fsp-?\d+(?:\.\d+)?|fsc[xy]\d+(?:\.\d+)?|bord\d+(?:\.\d+)?|shad\d+(?:\.\d+)?|blur\d+(?:\.\d+)?|be\d+|r[^\\}]*)[^}]*\}`)
	reStyleTagStart = regexp.MustCompile(`(?i)<([ubis])(?:\s+[^>]*)?>`)
	reStyleTagEnd   = regexp.MustCompile(`(?i)</([ubis])\s*>`)
	reFontColor8    = regexp.MustCompile(`(?i)<font\s+[^>]*color\s*=\s*["']?#?([\da-f]{2})([\da-f]{2})([\da-f]{2})([\da-f]{2})["']?[^>]*>`)
	reFontColor6    = regexp.MustCompile(`(?i)<font\s+[^>]*color\s*=\s*["']?#?([\da-f]{2})([\da-f]{2})([\da-f]{2})["']?[^>]*>`)
	reFontColor3    = regexp.MustCompile(`(?i)<font\s+[^>]*color\s*=\s*["']?#([\da-f])([\da-f])([\da-f])["']?[^>]*>`)
	reFontColorName = regexp.MustCompile(`(?i)<font\s+[^>]*color\s*=\s*["']?([a-z]+)["']?[^>]*>`)
	reFontAnyTag    = regexp.MustCompile(`(?i)<font\b[^>]*>|</font\s*>`)
	reBRTag         = regexp.MustCompile(`(?i)<br\s*/?>`)
	reResidualVTT   = regexp.MustCompile(`(?i)</?(?:c(?:\.[^>\s]+)?|v(?:\.[^>\s]+)*(?:\s+[^>]*)?|lang(?:\s+[^>]*)?|ruby|rt|rp|span(?:\s+[^>]*)?|p(?:\s+[^>]*)?|font[^>]*)>|<\d{2}:\d{2}(?::\d{2})?\.\d{1,3}>`)
)

var cssNamedColorsBGR = map[string]string{
	"white": "FFFFFF", "black": "000000", "red": "0000FF", "lime": "00FF00",
	"green": "008000", "blue": "FF0000", "yellow": "00FFFF", "cyan": "FFFF00",
	"aqua": "FFFF00", "magenta": "FF00FF", "fuchsia": "FF00FF", "orange": "00A5FF",
	"gold": "00D7FF", "pink": "CBC0FF", "purple": "800080", "silver": "C0C0C0",
	"gray": "808080", "grey": "808080", "lightgray": "D3D3D3", "lightgrey": "D3D3D3",
	"darkgray": "A9A9A9", "darkgrey": "A9A9A9", "skyblue": "EBCE87", "navy": "800000",
}

// detectUTF16NoBOM guesses UTF-16LE / UTF-16BE via parity NUL ratio or UTF-16 cue arrow / timestamp signatures
// across a 16 KiB window (so CJK-dense headers/NOTE blocks still decode accurately).
func detectUTF16NoBOM(raw []byte) (txunicode.Endianness, bool) {
	sample := raw
	if len(sample) > 16384 {
		sample = sample[:16384]
	}
	if len(sample) < 4 {
		return txunicode.LittleEndian, false
	}
	if bytes.Contains(sample, []byte{'-', 0, '-', 0, '>', 0}) || bytes.Contains(sample, []byte{'0', 0, '0', 0, ':', 0}) {
		return txunicode.LittleEndian, true
	}
	if bytes.Contains(sample, []byte{0, '-', 0, '-', 0, '>'}) || bytes.Contains(sample, []byte{0, '0', 0, '0', 0, ':'}) {
		return txunicode.BigEndian, true
	}
	var evenNul, oddNul int
	for i, b := range sample {
		if b == 0 {
			if i%2 == 0 {
				evenNul++
			} else {
				oddNul++
			}
		}
	}
	totalPairs := len(sample) / 2
	if oddNul > totalPairs/4 && evenNul < totalPairs/16 {
		return txunicode.LittleEndian, true
	}
	if evenNul > totalPairs/4 && oddNul < totalPairs/16 {
		return txunicode.BigEndian, true
	}
	return txunicode.LittleEndian, false
}

func decodeUTF32(raw []byte, bigEndian bool) []byte {
	var out bytes.Buffer
	out.Grow(len(raw) / 2)
	for i := 0; i+4 <= len(raw); i += 4 {
		var cp uint32
		if bigEndian {
			cp = binary.BigEndian.Uint32(raw[i : i+4])
		} else {
			cp = binary.LittleEndian.Uint32(raw[i : i+4])
		}
		r := rune(cp)
		if !utf8.ValidRune(r) {
			r = utf8.RuneError
		}
		out.WriteRune(r)
	}
	return out.Bytes()
}

var (
	subCommonSimp = "的是在不了有和人这中大为上个国我以要他时来用们生到作地于出就分对成会可主发年动同工也能下过子说产种面而方后多定行学法所民得经十三之进着等部度家电力里如水化高自二理起小物现实加量都两体制机当使点从业本去把性好应开它合还因由其些然前外天政四日那社义事平形相全表间样与关各重新线内数正心反你明看原又么利比或但质气第向道命此变条只没结解问意建月公无系军很情者最立代想已通并提直题党程展五果料象员革位入常文总次品式活设及管特件长求老头基资边流路级少图山统接知较将组见计别她手角期根论运农指几九区强放决西被干做必战先回则任取据处队南给色光门即保治北造百规热领七海口东导器压志世金增争济阶油思术极交受联什认六共权收证改清己美再采转更单风切打白教速花带安场身车例真务具万每目至达走积示议声报斗完类八离华名确才科张信马节话米整空元况今集温传土许步群广石记需段研界拉林律叫且究观越织装影算低持音众书布复容儿须际商非验连断深难近矿千周委素技备半办青省列习响约支般史感劳便团往酸历市克何除消构府称太准精值号率族维划选标写存候毛亲快效斯院查江型眼王按格养易置派层片始却专状育厂京识适属圆包火住调满县局照参红细引听该铁价严简"
	subCommonTrad = "這為發時經們個來對說麼點過還會動沒現著實給體測字幕繁語國學電視機開關無數進後關於與間處導產種當從應業應當問題經曆實際連結變係統並設讓將組別論運區強戰據聲報離確節傳研界驗斷難技備辦習響歷稱準值劃寫親院適屬調滿縣引聽該鐵簡"
)

func isLikelyWin1252Byte(b byte) bool {
	return (b >= 0x80 && b <= 0x9F) || (b >= 0xC0 && b <= 0xFF)
}

func looksLikeWindows1252(sample []byte) bool {
	if len(sample) == 0 {
		return false
	}
	highCount := 0
	isolatedHigh := 0
	winPunct := 0
	cjkTrail := func(b byte) bool {
		return (b >= 0x40 && b <= 0x7E) || (b >= 0x80 && b <= 0xFE)
	}
	for i := 0; i < len(sample); i++ {
		b := sample[i]
		if b < 0x80 {
			continue
		}
		highCount++
		if b >= 0x81 && b <= 0xFE && i+1 < len(sample) && cjkTrail(sample[i+1]) {
			// Skip probable CJK double-byte pair so trail bytes 0x40-0x7E aren't misread as isolated ASCII neighbors.
			highCount++
			i++
			continue
		}
		prevASCII := i == 0 || sample[i-1] < 0x80
		nextASCII := i+1 >= len(sample) || sample[i+1] < 0x80
		if b >= 0x91 && b <= 0x97 && (prevASCII || nextASCII) {
			winPunct++
		} else if isLikelyWin1252Byte(b) && prevASCII && nextASCII {
			isolatedHigh++
		}
	}
	if highCount == 0 {
		return false
	}
	ratio := float64(highCount) / float64(len(sample))
	return ratio < 0.20 && (isolatedHigh >= 1 || winPunct >= 1) && (isolatedHigh+winPunct)*2 >= highCount
}

func isWin1252Latin(r rune) bool {
	if r >= 0x00C0 && r <= 0x00FF && r != 0x00D7 && r != 0x00F7 {
		return true
	}
	switch r {
	case 'Œ', 'œ', 'Š', 'š', 'Ÿ', 'Ž', 'ž':
		return true
	}
	return false
}

func isWin1252Punct(r rune) bool {
	return strings.ContainsRune("“”‘’–—…€", r)
}

func scoreDecodedSubtitle(text string, kind string) int {
	score := 0
	var kana, simp, trad int
	var winPunct, winLatin, winJunk, adjNonASCII int
	var lSQuote, rSQuote, lDQuote, rDQuote int
	var prevR rune
	for _, r := range text {
		switch {
		case r == utf8.RuneError:
			score -= 25
		case r < 0x20 && r != '\n' && r != '\r' && r != '\t':
			score -= 15
		case (r >= 0x3040 && r <= 0x309F) || (r >= 0x30A0 && r <= 0x30FF):
			kana++
		case r >= 0xFF61 && r <= 0xFF9F:
			// Half-width katakana commonly appears as mojibake when Big5/GBK bytes are misread as Shift-JIS.
			score -= 6
		case strings.ContainsRune("，。！？；：“”‘’（）【】《》—…、", r):
			score += 3
		case strings.ContainsRune(subCommonTrad, r):
			trad++
		case strings.ContainsRune(subCommonSimp, r):
			simp++
		case unicode.Is(unicode.Han, r):
			// Slight bonus for valid CJK ideographs; common/trad/simp sets differentiate GB vs Big5.
			score += 1
		}
		if kind == "win1252" {
			if r >= 0x80 {
				if isWin1252Punct(r) {
					winPunct++
					switch r {
					case '‘':
						lSQuote++
					case '’':
						rSQuote++
					case '“':
						lDQuote++
					case '”':
						rDQuote++
					}
				} else if isWin1252Latin(r) {
					winLatin++
				} else {
					winJunk++
				}
				if prevR >= 0x80 && !(isWin1252Latin(prevR) && isWin1252Latin(r)) {
					adjNonASCII++
				}
			}
		}
		prevR = r
	}
	switch kind {
	case "sjis":
		score += kana*8 + (simp+trad)*4
	case "big5":
		score += trad*6 + simp - kana*2
	case "gb18030":
		score += simp*5 - trad*3 - kana*2
	case "win1252":
		if kana == 0 && simp == 0 && trad == 0 && (winLatin > 0 || winPunct > 0) {
			score += 4 + winLatin*4 + winPunct*3 - winJunk*5 - adjNonASCII*6
			if winLatin == 0 && winPunct > 0 && ((lSQuote >= 2 && rSQuote == 0) || (lDQuote >= 2 && rDQuote == 0)) {
				score -= winPunct * 4
			}
		}
	}
	return score
}

func decodeLegacySubtitleBytes(raw []byte) []byte {
	sample := raw
	firstNonASCII := -1
	for i, b := range raw {
		if b >= 0x80 {
			firstNonASCII = i
			break
		}
	}
	if firstNonASCII > 0 {
		end := firstNonASCII + 16384
		if end > len(raw) {
			end = len(raw)
		}
		sample = raw[firstNonASCII:end]
	} else if len(sample) > 16384 {
		sample = sample[:16384]
	}
	type candidate struct {
		kind string
		dec  func([]byte) ([]byte, error)
	}
	cands := []candidate{
		{
			kind: "gb18030",
			dec: func(b []byte) ([]byte, error) {
				out, _, err := transform.Bytes(simplifiedchinese.GB18030.NewDecoder(), b)
				return out, err
			},
		},
		{
			kind: "big5",
			dec: func(b []byte) ([]byte, error) {
				out, _, err := transform.Bytes(traditionalchinese.Big5.NewDecoder(), b)
				return out, err
			},
		},
		{
			kind: "sjis",
			dec: func(b []byte) ([]byte, error) {
				out, _, err := transform.Bytes(japanese.ShiftJIS.NewDecoder(), b)
				return out, err
			},
		},
		{
			kind: "win1252",
			dec: func(b []byte) ([]byte, error) {
				out, _, err := transform.Bytes(charmap.Windows1252.NewDecoder(), b)
				return out, err
			},
		},
	}
	bestKind := ""
	bestScore := -1 << 30
	for _, c := range cands {
		decoded, err := c.dec(sample)
		if err != nil {
			continue
		}
		sc := scoreDecodedSubtitle(string(decoded), c.kind)
		if sc > bestScore {
			bestScore = sc
			bestKind = c.kind
		}
	}
	switch bestKind {
	case "big5":
		if out, _, err := transform.Bytes(traditionalchinese.Big5.NewDecoder(), raw); err == nil {
			return out
		}
	case "sjis":
		if out, _, err := transform.Bytes(japanese.ShiftJIS.NewDecoder(), raw); err == nil {
			return out
		}
	case "win1252":
		if out, _, err := transform.Bytes(charmap.Windows1252.NewDecoder(), raw); err == nil {
			return out
		}
	case "gb18030":
		if out, _, err := transform.Bytes(simplifiedchinese.GB18030.NewDecoder(), raw); err == nil {
			return out
		}
	}
	if out, _, err := transform.Bytes(simplifiedchinese.GB18030.NewDecoder(), raw); err == nil {
		return out
	}
	return raw
}

// DecodeSubtitleUTF8 decodes UTF-8 BOM, UTF-32LE/BE BOM, UTF-16LE/BE (with or without BOM),
// Windows-1252, Big5, Shift-JIS, or GB18030 legacy subtitles.
func DecodeSubtitleUTF8(raw []byte) []byte {
	if len(raw) == 0 {
		return raw
	}
	if len(raw) >= 3 && raw[0] == 0xEF && raw[1] == 0xBB && raw[2] == 0xBF {
		raw = raw[3:]
	}
	if bytes.Contains(raw, []byte{0xEF, 0xBB, 0xBF}) {
		raw = bytes.ReplaceAll(raw, []byte{0xEF, 0xBB, 0xBF}, nil)
	}
	if len(raw) >= 4 {
		if raw[0] == 0xFF && raw[1] == 0xFE && raw[2] == 0x00 && raw[3] == 0x00 {
			return decodeUTF32(raw[4:], false)
		}
		if raw[0] == 0x00 && raw[1] == 0x00 && raw[2] == 0xFE && raw[3] == 0xFF {
			return decodeUTF32(raw[4:], true)
		}
	}
	if len(raw) >= 2 {
		if raw[0] == 0xFF && raw[1] == 0xFE {
			dec := txunicode.UTF16(txunicode.LittleEndian, txunicode.UseBOM).NewDecoder()
			if out, _, err := transform.Bytes(dec, raw); err == nil {
				return out
			}
		}
		if raw[0] == 0xFE && raw[1] == 0xFF {
			dec := txunicode.UTF16(txunicode.BigEndian, txunicode.UseBOM).NewDecoder()
			if out, _, err := transform.Bytes(dec, raw); err == nil {
				return out
			}
		}
	}
	if endian, ok := detectUTF16NoBOM(raw); ok {
		aligned := raw
		if len(aligned)%2 != 0 {
			aligned = aligned[:len(aligned)-1]
		}
		dec := txunicode.UTF16(endian, txunicode.IgnoreBOM).NewDecoder()
		if out, _, err := transform.Bytes(dec, aligned); err == nil {
			return out
		}
	}
	if !utf8.Valid(raw) {
		return decodeLegacySubtitleBytes(raw)
	}
	return raw
}

func normalizeNewlines(b []byte) string {
	s := strings.ReplaceAll(string(DecodeSubtitleUTF8(b)), "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}

func isASSNorm(norm string) bool {
	head := norm
	if len(head) > 4096 {
		head = head[:4096]
	}
	return reASSInfoHead.MatchString(head) && reASSEventsHead.MatchString(norm)
}

// IsASS reports whether content already appears to be an ASS/SSA script.
func IsASS(content []byte) bool {
	return isASSNorm(normalizeNewlines(content))
}

func isSRTNorm(norm string) bool {
	if norm == "" || isASSNorm(norm) {
		return false
	}
	if strings.HasPrefix(strings.TrimSpace(norm), "WEBVTT") {
		return false
	}
	return reSRTDetect.MatchString(norm)
}

// IsSRT reports whether content matches standard or unnumbered SubRip cue structure.
func IsSRT(content []byte) bool {
	if len(content) == 0 {
		return false
	}
	return isSRTNorm(normalizeNewlines(content))
}

func isVTTNorm(norm string) bool {
	if norm == "" || isASSNorm(norm) {
		return false
	}
	trimmed := strings.TrimSpace(norm)
	if strings.HasPrefix(trimmed, "WEBVTT") {
		return true
	}
	return reVTTTimeDetect.MatchString(trimmed)
}

// IsVTT reports whether content matches WebVTT structure.
func IsVTT(content []byte) bool {
	if len(content) == 0 {
		return false
	}
	return isVTTNorm(normalizeNewlines(content))
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func parseASSTimeToCS(hourPart, mmss, millis string) (csTotal int, formatted string, ok bool) {
	negative := strings.HasPrefix(hourPart, "-")
	h := 0
	if hourPart != "" {
		hp := strings.TrimPrefix(strings.TrimSuffix(hourPart, ":"), "-")
		if n, err := strconv.Atoi(hp); err == nil {
			h = n
		}
	}
	parts := strings.Split(mmss, ":")
	if len(parts) != 2 {
		return 0, "", false
	}
	mm, err1 := strconv.Atoi(parts[0])
	ss, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || mm < 0 || mm >= 60 || ss < 0 || ss >= 60 {
		return 0, "", false
	}
	if negative {
		return 0, "0:00:00.00", true
	}
	padded := millis + "000"
	cs, _ := strconv.Atoi(padded[:2])
	total := ((h*60+mm)*60+ss)*100 + cs
	return total, strconv.Itoa(h) + ":" + mmss + "." + padded[:2], true
}

func convertSubtitleTextToASS(text string) string {
	// Protect genuine HTML/VTT styling tags BEFORE html.UnescapeString so escaped literals
	// like &lt;b&gt;text&lt;/b&gt; are preserved as visible text instead of becoming ASS tags.
	// Strip control delimiters first and decode/escape ONLY literal text segments so decoded
	// entities like &#1;0&#2; can never collide with internal ASS tag placeholders.
	text = strings.ReplaceAll(text, "\x00", "")
	text = strings.ReplaceAll(text, "\x01", "")
	text = strings.ReplaceAll(text, "\x02", "")
	var tokens []string
	stash := func(ass string) string {
		ph := "\x01" + strconv.Itoa(len(tokens)) + "\x02"
		tokens = append(tokens, ass)
		return ph
	}
	text = reASSTagKeep.ReplaceAllStringFunc(text, func(m string) string { return stash(m) })
	text = reBRTag.ReplaceAllStringFunc(text, func(string) string { return stash(`\N`) })
	text = reStyleTagStart.ReplaceAllStringFunc(text, func(m string) string {
		if len(m) < 3 {
			return m
		}
		return stash(`{\` + strings.ToLower(m[1:2]) + `1}`)
	})
	text = reStyleTagEnd.ReplaceAllStringFunc(text, func(m string) string {
		if len(m) < 4 {
			return m
		}
		return stash(`{\` + strings.ToLower(m[2:3]) + `0}`)
	})
	type fontFrame struct {
		hasColor bool
		hasAlpha bool
	}
	var fontStack []fontFrame
	text = reFontAnyTag.ReplaceAllStringFunc(text, func(m string) string {
		if strings.HasPrefix(strings.ToLower(m), "</font") {
			if len(fontStack) == 0 {
				return ""
			}
			top := fontStack[len(fontStack)-1]
			fontStack = fontStack[:len(fontStack)-1]
			if top.hasColor && top.hasAlpha {
				return stash(`{\c}{\alpha}`)
			}
			if top.hasColor {
				return stash(`{\c}`)
			}
			return ""
		}
		if sm := reFontColor8.FindStringSubmatch(m); len(sm) == 5 {
			tag := `{\c&H` + strings.ToUpper(sm[3]+sm[2]+sm[1]) + `&}`
			hasAlpha := false
			if aa, err := strconv.ParseUint(sm[4], 16, 8); err == nil && aa < 0xFF {
				assAlpha := 0xFF - byte(aa)
				hexAlpha := strings.ToUpper(strconv.FormatUint(uint64(assAlpha), 16))
				if len(hexAlpha) == 1 {
					hexAlpha = "0" + hexAlpha
				}
				tag += `{\alpha&H` + hexAlpha + `&}`
				hasAlpha = true
			}
			fontStack = append(fontStack, fontFrame{hasColor: true, hasAlpha: hasAlpha})
			return stash(tag)
		}
		if sm := reFontColor6.FindStringSubmatch(m); len(sm) == 4 {
			fontStack = append(fontStack, fontFrame{hasColor: true})
			return stash(`{\c&H` + strings.ToUpper(sm[3]+sm[2]+sm[1]) + `&}`)
		}
		if sm := reFontColor3.FindStringSubmatch(m); len(sm) == 4 {
			rr := strings.ToUpper(sm[1] + sm[1])
			gg := strings.ToUpper(sm[2] + sm[2])
			bb := strings.ToUpper(sm[3] + sm[3])
			fontStack = append(fontStack, fontFrame{hasColor: true})
			return stash(`{\c&H` + bb + gg + rr + `&}`)
		}
		if sm := reFontColorName.FindStringSubmatch(m); len(sm) == 2 {
			if bgr, ok := cssNamedColorsBGR[strings.ToLower(sm[1])]; ok {
				fontStack = append(fontStack, fontFrame{hasColor: true})
				return stash(`{\c&H` + bgr + `&}`)
			}
		}
		fontStack = append(fontStack, fontFrame{})
		return ""
	})
	text = reResidualVTT.ReplaceAllString(text, "")

	sanitizeLiteral := func(seg string) string {
		seg = html.UnescapeString(seg)
		seg = strings.ReplaceAll(seg, "\u00a0", " ")
		seg = strings.ReplaceAll(seg, "\x00", "")
		seg = strings.ReplaceAll(seg, "{", "｛")
		seg = strings.ReplaceAll(seg, "}", "｝")
		seg = strings.ReplaceAll(seg, "\r\n", `\N`)
		seg = strings.ReplaceAll(seg, "\n", `\N`)
		seg = strings.ReplaceAll(seg, "\r", `\N`)
		return seg
	}

	var out strings.Builder
	out.Grow(len(text) + len(tokens)*4)
	pos := 0
	for pos < len(text) {
		start := strings.IndexByte(text[pos:], '\x01')
		if start < 0 {
			out.WriteString(sanitizeLiteral(text[pos:]))
			break
		}
		start += pos
		end := strings.IndexByte(text[start+1:], '\x02')
		if end < 0 {
			out.WriteString(sanitizeLiteral(text[pos:]))
			break
		}
		end += start + 1
		if start > pos {
			out.WriteString(sanitizeLiteral(text[pos:start]))
		}
		idxStr := text[start+1 : end]
		if idx, err := strconv.Atoi(idxStr); err == nil && idx >= 0 && idx < len(tokens) {
			out.WriteString(tokens[idx])
		} else {
			out.WriteString(sanitizeLiteral(text[start : end+1]))
		}
		pos = end + 1
	}
	return out.String()
}

func sanitizeASSStyleLines(style []string) []string {
	if len(style) == 0 {
		return store.DefaultSubtitleASSStyle()
	}
	safe := make([]string, 0, len(style))
	hasFormat := false
	hasDefault := false
	for _, raw := range style {
		ln := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(raw, "\r", ""), "\n", ""))
		if ln == "" || strings.Contains(ln, "[") {
			continue
		}
		low := strings.ToLower(ln)
		if strings.HasPrefix(low, "format:") {
			hasFormat = true
			safe = append(safe, ln)
		} else if strings.HasPrefix(low, "style:") {
			if strings.HasPrefix(low, "style: default,") || strings.HasPrefix(low, "style:default,") {
				hasDefault = true
			}
			safe = append(safe, ln)
		} else if strings.HasPrefix(ln, ";") {
			safe = append(safe, ln)
		}
	}
	if len(safe) == 0 || !hasFormat || !hasDefault {
		return store.DefaultSubtitleASSStyle()
	}
	return safe
}

func buildASSDocument(dialogues [][3]string, style []string) []byte {
	style = sanitizeASSStyleLines(style)
	var out bytes.Buffer
	out.Grow(16 * 1024)
	out.WriteString(ASSHeader1)
	out.WriteString("\n\n")
	out.WriteString(strings.Join(style, "\n"))
	out.WriteString("\n\n")
	out.WriteString(ASSHeader2)
	out.WriteString("\n\n")
	for _, d := range dialogues {
		out.WriteString("Dialogue: 0,")
		out.WriteString(d[0])
		out.WriteByte(',')
		out.WriteString(d[1])
		out.WriteString(",Default,,0,0,0,,")
		out.WriteString(d[2])
		out.WriteByte('\n')
	}
	return out.Bytes()
}

func parseCueLine(line string) (startASS, endASS string, ok bool) {
	s, e, _, ok := parseCueLineWithSettings(line)
	return s, e, ok
}

func parseCueLineWithSettings(line string) (startASS, endASS, posTag string, ok bool) {
	m := reCueTimeRange.FindStringSubmatch(line)
	if m == nil {
		return "", "", "", false
	}
	sCS, sStr, ok1 := parseASSTimeToCS(m[1], m[2], m[3])
	eCS, eStr, ok2 := parseASSTimeToCS(m[4], m[5], m[6])
	if !ok1 || !ok2 || eCS <= sCS {
		return "", "", "", false
	}
	settings := m[7]
	if lm := reVTTLinePct.FindStringSubmatch(settings); len(lm) == 3 {
		if val, err := strconv.ParseFloat(lm[1], 64); err == nil {
			if (lm[2] == "%" && val >= 0 && val <= 25) || (lm[2] == "" && val >= 0 && val <= 3) {
				posTag = `{\an8}`
			}
		}
	}
	return sStr, eStr, posTag, true
}

func capCueText(s string) string {
	if len(s) <= maxSubtitleCueTextBytes {
		return s
	}
	cut := maxSubtitleCueTextBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

func srt2ASSFromNorm(norm string, style []string) ([]byte, int) {
	rawLines := strings.Split(norm, "\n")

	var dialogues [][3]string
	var block []string
	flushBlock := func() {
		if len(block) == 0 {
			return
		}
		if len(dialogues) >= maxSubtitleCues {
			block = block[:0]
			return
		}
		startIdx := 0
		if isAllDigits(block[0]) && len(block) > 1 {
			if _, _, ok := parseCueLine(block[1]); ok {
				startIdx = 1
			}
		}
		if startIdx >= len(block) {
			block = block[:0]
			return
		}
		s, e, ok := parseCueLine(block[startIdx])
		if ok && startIdx+1 < len(block) {
			joined := convertSubtitleTextToASS(capCueText(strings.Join(block[startIdx+1:], `\N`)))
			dialogues = append(dialogues, [3]string{s, e, joined})
		}
		block = block[:0]
	}

	for _, raw := range rawLines {
		if len(dialogues) >= maxSubtitleCues {
			break
		}
		ln := strings.TrimSpace(raw)
		if ln == "" {
			flushBlock()
			continue
		}
		if isAllDigits(ln) && len(block) > 0 {
			block = append(block, ln)
			continue
		}
		if _, _, ok := parseCueLine(ln); ok && len(block) > 0 {
			if len(block) >= 2 && isAllDigits(block[len(block)-1]) {
				seq := block[len(block)-1]
				block = block[:len(block)-1]
				flushBlock()
				block = append(block, seq, ln)
				continue
			}
			if !(len(block) == 1 && isAllDigits(block[0])) {
				flushBlock()
			}
		}
		block = append(block, ln)
	}
	if len(dialogues) < maxSubtitleCues {
		flushBlock()
	}
	return buildASSDocument(dialogues, style), len(dialogues)
}

// SRT2ASS converts SubRip subtitles to ASS with upstream MediaWarp default styling.
func SRT2ASS(srtText []byte, style []string) []byte {
	out, _ := srt2ASSFromNorm(normalizeNewlines(srtText), style)
	return out
}

func isVTTHeaderBlock(ln string) bool {
	for _, kw := range []string{"WEBVTT", "NOTE", "STYLE", "REGION"} {
		if ln == kw || strings.HasPrefix(ln, kw+" ") || strings.HasPrefix(ln, kw+"\t") {
			return true
		}
	}
	return false
}

func vtt2ASSFromNorm(norm string, style []string) ([]byte, int) {
	rawLines := strings.Split(norm, "\n")

	var dialogues [][3]string
	var curStart, curEnd, curPosTag string
	var curText []string
	skipBlock := false
	inWebVTTHead := false

	flush := func() {
		if curStart != "" && len(curText) > 0 && len(dialogues) < maxSubtitleCues {
			joined := convertSubtitleTextToASS(capCueText(strings.Join(curText, `\N`)))
			if curPosTag != "" && !strings.Contains(joined, `{\an`) && !strings.Contains(joined, `{\pos`) {
				joined = curPosTag + joined
			}
			dialogues = append(dialogues, [3]string{curStart, curEnd, joined})
		}
		curStart, curEnd, curPosTag = "", "", ""
		curText = curText[:0]
	}

	for i, raw := range rawLines {
		if len(dialogues) >= maxSubtitleCues {
			break
		}
		ln := strings.TrimSpace(raw)
		if ln == "" {
			skipBlock = false
			inWebVTTHead = false
			flush()
			continue
		}
		if skipBlock {
			if inWebVTTHead {
				if s, e, pt, ok := parseCueLineWithSettings(ln); ok {
					skipBlock = false
					inWebVTTHead = false
					curStart, curEnd, curPosTag = s, e, pt
					continue
				}
			}
			continue
		}
		if curStart == "" {
			if ln == "WEBVTT" || strings.HasPrefix(ln, "WEBVTT ") || strings.HasPrefix(ln, "WEBVTT\t") {
				skipBlock = true
				inWebVTTHead = true
				continue
			}
			if isVTTHeaderBlock(ln) {
				// Look ahead one line: if immediately followed by a cue timing line, this is a Cue Identifier (e.g. "NOTE 1").
				if i+1 < len(rawLines) {
					if _, _, ok := parseCueLine(strings.TrimSpace(rawLines[i+1])); ok {
						continue
					}
				}
				skipBlock = true
				continue
			}
			if s, e, pt, ok := parseCueLineWithSettings(ln); ok {
				curStart, curEnd, curPosTag = s, e, pt
				continue
			}
			continue
		}
		if s, e, pt, ok := parseCueLineWithSettings(ln); ok {
			// If previous cue lacked a blank line and the trailing line looks like the next cue's ID, drop it from previous text.
			if len(curText) >= 2 {
				last := curText[len(curText)-1]
				if len(last) > 0 && len(last) <= 32 && !strings.ContainsAny(last, " \t") && !strings.ContainsAny(last, "。！？，,.!?") {
					curText = curText[:len(curText)-1]
				}
			}
			flush()
			curStart, curEnd, curPosTag = s, e, pt
			continue
		}
		curText = append(curText, ln)
	}
	if len(dialogues) < maxSubtitleCues {
		flush()
	}
	return buildASSDocument(dialogues, style), len(dialogues)
}

// VTT2ASS converts WebVTT subtitles to ASS, stripping WEBVTT headers, NOTE/STYLE/REGION blocks,
// inline VTT cue tags, and cue positioning settings while normalizing MM:SS.mmm timestamps.
func VTT2ASS(vttText []byte, style []string) []byte {
	out, _ := vtt2ASSFromNorm(normalizeNewlines(vttText), style)
	return out
}

// TranscodeSubtitleToASS converts SRT/VTT payloads to ASS when enabled by settings.
// Returns (output, "srt2ass"|"vtt2ass"|"", changed).
func TranscodeSubtitleToASS(raw []byte, mw store.MediaWarpSettings) ([]byte, string, bool) {
	return TranscodeSubtitleToASSWithHint(raw, mw, "")
}

// TranscodeSubtitleToASSWithHint converts SRT/VTT payloads to ASS using an optional source extension hint
// ("srt" or "vtt") so dot-millisecond SRT subtitles route cleanly to SRT2ASS instead of VTT2ASS.
func TranscodeSubtitleToASSWithHint(raw []byte, mw store.MediaWarpSettings, srcExtHint string) ([]byte, string, bool) {
	if !mw.SubtitleTranscodeEnabled || len(raw) == 0 || len(raw) > maxSubtitleTranscodeBytes {
		return raw, "", false
	}
	norm := normalizeNewlines(raw)
	if isASSNorm(norm) {
		return raw, "", false
	}
	hasWebVTTHead := strings.HasPrefix(strings.TrimSpace(norm), "WEBVTT")
	hint := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(srcExtHint), "."))
	if hint == "srt" && !hasWebVTTHead && mw.SubtitleSRT2ASS && reSRTDetect.MatchString(norm) {
		out, n := srt2ASSFromNorm(norm, mw.SubtitleASSStyle)
		if n == 0 {
			return raw, "", false
		}
		return out, "srt2ass", true
	}
	if hint == "vtt" {
		if !mw.SubtitleVTT2ASS {
			return raw, "", false
		}
		out, n := vtt2ASSFromNorm(norm, mw.SubtitleASSStyle)
		if n == 0 {
			return raw, "", false
		}
		return out, "vtt2ass", true
	}
	if mw.SubtitleSRT2ASS && !hasWebVTTHead && reSRTDetect.MatchString(norm) && !strings.Contains(norm, "WEBVTT") {
		if !mw.SubtitleVTT2ASS || strings.Contains(norm, ",") || hint == "srt" {
			out, n := srt2ASSFromNorm(norm, mw.SubtitleASSStyle)
			if n == 0 {
				return raw, "", false
			}
			return out, "srt2ass", true
		}
	}
	if mw.SubtitleSRT2ASS && isSRTNorm(norm) {
		out, n := srt2ASSFromNorm(norm, mw.SubtitleASSStyle)
		if n == 0 {
			return raw, "", false
		}
		return out, "srt2ass", true
	}
	if mw.SubtitleVTT2ASS && isVTTNorm(norm) {
		out, n := vtt2ASSFromNorm(norm, mw.SubtitleASSStyle)
		if n == 0 {
			return raw, "", false
		}
		return out, "vtt2ass", true
	}
	return raw, "", false
}

// SubtitleStyleFingerprint produces a short SHA-256 hash of subtitle transcode settings
// so modifying ASS styles or toggles automatically invalidates stale cached entries.
func SubtitleStyleFingerprint(mw store.MediaWarpSettings) string {
	var b strings.Builder
	b.WriteString(strconv.FormatBool(mw.SubtitleTranscodeEnabled))
	b.WriteByte('|')
	b.WriteString(strconv.FormatBool(mw.SubtitleSRT2ASS))
	b.WriteByte('|')
	b.WriteString(strconv.FormatBool(mw.SubtitleVTT2ASS))
	b.WriteByte('|')
	b.WriteString(strings.Join(mw.SubtitleASSStyle, "\n"))
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:6])
}
