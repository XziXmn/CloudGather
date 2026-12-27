package mediawarp

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"html"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

const (
	ASSHeader1 = `[Script Info]
; This is an Advanced Sub Station Alpha v4+ script.
Title:
ScriptType: v4.00+
Collisions: Normal
PlayDepth: 0

[V4+ Styles]`
	ASSHeader2 = `[Events]
Format: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text`
)

var (
	reSRTDetect     = regexp.MustCompile(`(?m)^(?:\d+\s*\n)?-?\d{1,2}:\d{2}:\d{2},\d{1,3}\s*-->\s*-?\d{1,2}:\d{2}:\d{2},\d{1,3}`)
	reVTTTimeDetect = regexp.MustCompile(`(?m)^(?:\d{1,2}:)?\d{2}:\d{2}\.\d{1,3}\s*-->\s*(?:\d{1,2}:)?\d{2}:\d{2}\.\d{1,3}`)
	reCueTimeRange  = regexp.MustCompile(`(-?\d{1,2}:)?(\d{2}:\d{2})[,.](\d{1,3})\s*-->\s*(-?\d{1,2}:)?(\d{2}:\d{2})[,.](\d{1,3})`)
	reStyleTagStart = regexp.MustCompile(`(?i)<([ubis])>`)
	reStyleTagEnd   = regexp.MustCompile(`(?i)</([ubis])>`)
	reFontColor8    = regexp.MustCompile(`(?i)<font\s+[^>]*color\s*=\s*["']?#?[\da-f]{2}([\da-f]{2})([\da-f]{2})([\da-f]{2})["']?[^>]*>`)
	reFontColor6    = regexp.MustCompile(`(?i)<font\s+[^>]*color\s*=\s*["']?#?([\da-f]{2})([\da-f]{2})([\da-f]{2})["']?[^>]*>`)
	reFontTagEnd    = regexp.MustCompile(`(?i)</font>`)
	reBRTag         = regexp.MustCompile(`(?i)<br\s*/?>`)
	reResidualVTT   = regexp.MustCompile(`(?i)</?(?:c(?:\.[^>\s]+)?|v(?:\s+[^>]*)?|lang(?:\s+[^>]*)?|font[^>]*)>|<\d{2}:\d{2}(?::\d{2})?\.\d{1,3}>`)
)

// detectUTF16NoBOM guesses UTF-16LE / UTF-16BE when NUL bytes dominate one parity position.
func detectUTF16NoBOM(raw []byte) (unicode.Endianness, bool) {
	sample := raw
	if len(sample) > 512 {
		sample = sample[:512]
	}
	if len(sample) < 4 {
		return unicode.LittleEndian, false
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
		return unicode.LittleEndian, true
	}
	if evenNul > totalPairs/4 && oddNul < totalPairs/16 {
		return unicode.BigEndian, true
	}
	return unicode.LittleEndian, false
}

// DecodeSubtitleUTF8 decodes UTF-8 BOM, UTF-16LE/BE (with or without BOM), or GB18030/GBK legacy subtitles.
func DecodeSubtitleUTF8(raw []byte) []byte {
	if len(raw) == 0 {
		return raw
	}
	if len(raw) >= 3 && raw[0] == 0xEF && raw[1] == 0xBB && raw[2] == 0xBF {
		return raw[3:]
	}
	if len(raw) >= 2 {
		if raw[0] == 0xFF && raw[1] == 0xFE {
			dec := unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewDecoder()
			if out, _, err := transform.Bytes(dec, raw); err == nil {
				return out
			}
		}
		if raw[0] == 0xFE && raw[1] == 0xFF {
			dec := unicode.UTF16(unicode.BigEndian, unicode.UseBOM).NewDecoder()
			if out, _, err := transform.Bytes(dec, raw); err == nil {
				return out
			}
		}
	}
	if endian, ok := detectUTF16NoBOM(raw); ok {
		dec := unicode.UTF16(endian, unicode.IgnoreBOM).NewDecoder()
		if out, _, err := transform.Bytes(dec, raw); err == nil {
			return out
		}
	}
	if !utf8.Valid(raw) {
		if out, _, err := transform.Bytes(simplifiedchinese.GB18030.NewDecoder(), raw); err == nil {
			return out
		}
	}
	return raw
}

func normalizeNewlines(b []byte) string {
	s := strings.ReplaceAll(string(DecodeSubtitleUTF8(b)), "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}

// IsASS reports whether content already appears to be an ASS/SSA script.
func IsASS(content []byte) bool {
	low := strings.ToLower(normalizeNewlines(content))
	return strings.Contains(low, "[script info]") && strings.Contains(low, "[events]")
}

// IsSRT reports whether content matches standard or unnumbered SubRip cue structure.
func IsSRT(content []byte) bool {
	if len(content) == 0 || IsASS(content) {
		return false
	}
	norm := normalizeNewlines(content)
	if strings.HasPrefix(strings.TrimSpace(norm), "WEBVTT") {
		return false
	}
	return reSRTDetect.MatchString(norm)
}

// IsVTT reports whether content matches WebVTT structure.
func IsVTT(content []byte) bool {
	if len(content) == 0 || IsASS(content) {
		return false
	}
	norm := strings.TrimSpace(normalizeNewlines(content))
	if strings.HasPrefix(norm, "WEBVTT") {
		return true
	}
	return reVTTTimeDetect.MatchString(norm)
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

func formatASSTime(hourPart, mmss, millis string) string {
	h := 0
	if hourPart != "" {
		hp := strings.TrimSuffix(hourPart, ":")
		if n, err := strconv.Atoi(hp); err == nil && n > 0 {
			h = n
		}
	}
	// Pad 1-2 digit milliseconds on the right so ".5" -> ".50", ".259" -> ".25".
	padded := millis + "000"
	cs := padded[:2]
	return strconv.Itoa(h) + ":" + mmss + "." + cs
}

func convertSubtitleTextToASS(text string) string {
	text = reBRTag.ReplaceAllString(text, `\N`)
	text = reStyleTagStart.ReplaceAllStringFunc(text, func(m string) string {
		if len(m) < 3 {
			return m
		}
		return `{\` + strings.ToLower(m[1:2]) + `1}`
	})
	text = reStyleTagEnd.ReplaceAllStringFunc(text, func(m string) string {
		if len(m) < 4 {
			return m
		}
		return `{\` + strings.ToLower(m[2:3]) + `0}`
	})
	text = reFontColor8.ReplaceAllString(text, `{\c&H$3$2$1&}`)
	text = reFontColor6.ReplaceAllString(text, `{\c&H$3$2$1&}`)
	// Reset color back to style default so color doesn't bleed across remaining text.
	text = reFontTagEnd.ReplaceAllString(text, `{\c}`)
	// Strip remaining WebVTT / unknown font tags cleanly.
	text = reResidualVTT.ReplaceAllString(text, "")
	// Decode HTML entities (&amp;, &lt;, &gt;, &quot;, &#39;, &nbsp;).
	text = html.UnescapeString(text)
	text = strings.ReplaceAll(text, "\u00a0", " ")
	return text
}

func buildASSDocument(dialogues [][3]string, style []string) []byte {
	if len(style) == 0 {
		style = store.DefaultSubtitleASSStyle()
	}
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
	m := reCueTimeRange.FindStringSubmatch(line)
	if m == nil {
		return "", "", false
	}
	return formatASSTime(m[1], m[2], m[3]), formatASSTime(m[4], m[5], m[6]), true
}

// SRT2ASS converts SubRip subtitles to ASS with upstream MediaWarp default styling.
// It splits cues cleanly on blank lines so numeric dialogue lines are preserved,
// handles unnumbered SRT, trailing orphan sequence numbers, 1-3 digit millis,
// negative timestamps, HTML entities, and legacy encodings (GB18030 / UTF-16).
func SRT2ASS(srtText []byte, style []string) []byte {
	norm := normalizeNewlines(srtText)
	rawLines := strings.Split(norm, "\n")

	var dialogues [][3]string
	var block []string
	flushBlock := func() {
		if len(block) == 0 {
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
			joined := convertSubtitleTextToASS(strings.Join(block[startIdx+1:], `\N`))
			dialogues = append(dialogues, [3]string{s, e, joined})
		}
		block = block[:0]
	}

	for _, raw := range rawLines {
		ln := strings.TrimSpace(raw)
		if ln == "" {
			flushBlock()
			continue
		}
		// Handle compact SRT cues missing blank lines between entries when an index+timestamp starts.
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
	flushBlock()
	return buildASSDocument(dialogues, style)
}

// VTT2ASS converts WebVTT subtitles to ASS, stripping WEBVTT headers, NOTE/STYLE/REGION blocks,
// inline VTT cue tags, and cue positioning settings while normalizing MM:SS.mmm timestamps.
func VTT2ASS(vttText []byte, style []string) []byte {
	norm := normalizeNewlines(vttText)
	rawLines := strings.Split(norm, "\n")

	var dialogues [][3]string
	var curStart, curEnd string
	var curText []string
	skipBlock := false

	flush := func() {
		if curStart != "" && len(curText) > 0 {
			joined := convertSubtitleTextToASS(strings.Join(curText, `\N`))
			dialogues = append(dialogues, [3]string{curStart, curEnd, joined})
		}
		curStart, curEnd = "", ""
		curText = curText[:0]
	}

	for _, raw := range rawLines {
		ln := strings.TrimSpace(raw)
		if ln == "" {
			skipBlock = false
			flush()
			continue
		}
		if skipBlock {
			continue
		}
		if curStart == "" {
			if strings.HasPrefix(ln, "WEBVTT") || strings.HasPrefix(ln, "NOTE") || strings.HasPrefix(ln, "STYLE") || strings.HasPrefix(ln, "REGION") {
				skipBlock = true
				continue
			}
			if s, e, ok := parseCueLine(ln); ok {
				curStart, curEnd = s, e
				continue
			}
			continue
		}
		if s, e, ok := parseCueLine(ln); ok {
			flush()
			curStart, curEnd = s, e
			continue
		}
		curText = append(curText, ln)
	}
	flush()
	return buildASSDocument(dialogues, style)
}

// TranscodeSubtitleToASS converts SRT/VTT payloads to ASS when enabled by settings.
// Returns (output, "srt2ass"|"vtt2ass"|"", changed).
func TranscodeSubtitleToASS(raw []byte, mw store.MediaWarpSettings) ([]byte, string, bool) {
	if !mw.SubtitleTranscodeEnabled || len(raw) == 0 || IsASS(raw) {
		return raw, "", false
	}
	if mw.SubtitleSRT2ASS && IsSRT(raw) {
		return SRT2ASS(raw, mw.SubtitleASSStyle), "srt2ass", true
	}
	if mw.SubtitleVTT2ASS && IsVTT(raw) {
		return VTT2ASS(raw, mw.SubtitleASSStyle), "vtt2ass", true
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
