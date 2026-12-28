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
	maxSubtitleTranscodeBytes = 8 << 20
	maxSubtitleCues           = 20000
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
	reSRTDetect     = regexp.MustCompile(`(?m)^\s*(?:\d+\s*\n\s*)?-?\d{1,2}:\d{2}:\d{2},\d{1,3}\s*-->\s*-?\d{1,2}:\d{2}:\d{2},\d{1,3}`)
	reVTTTimeDetect = regexp.MustCompile(`(?m)^\s*(?:\d{1,2}:)?\d{2}:\d{2}\.\d{1,3}\s*-->\s*(?:\d{1,2}:)?\d{2}:\d{2}\.\d{1,3}`)
	reCueTimeRange  = regexp.MustCompile(`^\s*(-?\d{1,2}:)?(\d{2}:\d{2})[,.](\d{1,3})\s*-->\s*(-?\d{1,2}:)?(\d{2}:\d{2})[,.](\d{1,3})`)
	reStyleTagStart = regexp.MustCompile(`(?i)<([ubis])>`)
	reStyleTagEnd   = regexp.MustCompile(`(?i)</([ubis])>`)
	reFontColor8    = regexp.MustCompile(`(?i)<font\s+[^>]*color\s*=\s*["']?#?[\da-f]{2}([\da-f]{2})([\da-f]{2})([\da-f]{2})["']?[^>]*>`)
	reFontColor6    = regexp.MustCompile(`(?i)<font\s+[^>]*color\s*=\s*["']?#?([\da-f]{2})([\da-f]{2})([\da-f]{2})["']?[^>]*>`)
	reFontTagEnd    = regexp.MustCompile(`(?i)</font>`)
	reBRTag         = regexp.MustCompile(`(?i)<br\s*/?>`)
	reResidualVTT   = regexp.MustCompile(`(?i)</?(?:c(?:\.[^>\s]+)?|v(?:\s+[^>]*)?|lang(?:\s+[^>]*)?|font[^>]*)>|<\d{2}:\d{2}(?::\d{2})?\.\d{1,3}>`)
)

// detectUTF16NoBOM guesses UTF-16LE / UTF-16BE via parity NUL ratio or UTF-16 cue arrow signatures
// (so CJK-dense BOM-less UTF-16 subtitles still decode accurately instead of falling back to GB18030).
func detectUTF16NoBOM(raw []byte) (unicode.Endianness, bool) {
	sample := raw
	if len(sample) > 1024 {
		sample = sample[:1024]
	}
	if len(sample) < 4 {
		return unicode.LittleEndian, false
	}
	// Strong signature: UTF-16 encoded "-->" cue arrow in subtitle timestamps.
	if bytes.Contains(sample, []byte{'-', 0, '-', 0, '>', 0}) {
		return unicode.LittleEndian, true
	}
	if bytes.Contains(sample, []byte{0, '-', 0, '-', 0, '>'}) {
		return unicode.BigEndian, true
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
	if len(raw) >= 4 {
		// Exclude UTF-32 BOM before checking UTF-16 BOM.
		if (raw[0] == 0xFF && raw[1] == 0xFE && raw[2] == 0x00 && raw[3] == 0x00) ||
			(raw[0] == 0x00 && raw[1] == 0x00 && raw[2] == 0xFE && raw[3] == 0xFF) {
			return raw
		}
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
		aligned := raw
		if len(aligned)%2 != 0 {
			aligned = aligned[:len(aligned)-1]
		}
		dec := unicode.UTF16(endian, unicode.IgnoreBOM).NewDecoder()
		if out, _, err := transform.Bytes(dec, aligned); err == nil {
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
	text = reFontColor8.ReplaceAllStringFunc(text, func(m string) string {
		sm := reFontColor8.FindStringSubmatch(m)
		if len(sm) == 4 {
			return stash(`{\c&H` + sm[3] + sm[2] + sm[1] + `&}`)
		}
		return m
	})
	text = reFontColor6.ReplaceAllStringFunc(text, func(m string) string {
		sm := reFontColor6.FindStringSubmatch(m)
		if len(sm) == 4 {
			return stash(`{\c&H` + sm[3] + sm[2] + sm[1] + `&}`)
		}
		return m
	})
	text = reFontTagEnd.ReplaceAllStringFunc(text, func(string) string { return stash(`{\c}`) })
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
	m := reCueTimeRange.FindStringSubmatch(line)
	if m == nil {
		return "", "", false
	}
	sCS, sStr, ok1 := parseASSTimeToCS(m[1], m[2], m[3])
	eCS, eStr, ok2 := parseASSTimeToCS(m[4], m[5], m[6])
	if !ok1 || !ok2 || eCS <= sCS {
		return "", "", false
	}
	return sStr, eStr, true
}

func srt2ASSFromNorm(norm string, style []string) ([]byte, int) {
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
		if ok && startIdx+1 < len(block) && len(dialogues) < maxSubtitleCues {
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
	var curStart, curEnd string
	var curText []string
	skipBlock := false

	flush := func() {
		if curStart != "" && len(curText) > 0 && len(dialogues) < maxSubtitleCues {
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
			if isVTTHeaderBlock(ln) {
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
	if !mw.SubtitleTranscodeEnabled || len(raw) == 0 || len(raw) > maxSubtitleTranscodeBytes {
		return raw, "", false
	}
	norm := normalizeNewlines(raw)
	if isASSNorm(norm) {
		return raw, "", false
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
