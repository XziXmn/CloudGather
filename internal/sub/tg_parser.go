package sub

import (
	"net/url"
	"regexp"
	"strings"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

var (
	reTGGuangyaURL = regexp.MustCompile(`(?i)https?://(?:www\.)?guangyapan\.com/s/[A-Za-z0-9_-]+(?:\?[^\s"'<>()\[\]{}【】（）]*)?`)
	reTG123URL     = regexp.MustCompile(`(?i)https?://(?:(?:[a-z0-9-]+\.)?(?:123pan\.(?:com|cn)|123684\.com|123685\.com|123865\.com|123912\.com|123592\.com|123panfx\.com)/s/[A-Za-z0-9_-]+|[a-z0-9-]+\.share\.123pan\.(?:cn|com)/123pan/[A-Za-z0-9_-]+)(?:\?[^\s"'<>()\[\]{}【】（）]*)?`)
	reTGMagnetURL  = regexp.MustCompile(`(?i)magnet:\?xt=urn:btih:[A-Za-z0-9]{32,40}[^\s"'<>()\[\]{}【】（）]*`)
	reTGRapidURL   = regexp.MustCompile(`(?i)(?:123fastlink://[^\s"'<>]+|(?:123|pan123)://[^\s"'<>]+\|\d+\|[0-9a-f]{32}(?:\?[^\s"'<>]*)?)`)
	reTGRapidLine  = regexp.MustCompile(`(?m)^([0-9a-fA-F]{32,40}#\d+#[^\r\n]+)$`)
	reTGPassCode   = regexp.MustCompile(`(?i)(?:(?:提取码|访问码|密码)\s*[:：=]?\s*|(?:^|[^A-Za-z0-9])(?:pwd|code)\s*[:：=]\s*)([A-Za-z0-9]{4,8})`)
	reTGPassPrefix = regexp.MustCompile(`^[A-Za-z0-9]{4,8}`)
	reTGEncPass    = regexp.MustCompile(`(?i)(?:%E6%8F%90%E5%8F%96%E7%A0%81|提取码)[:：=]\s*([A-Za-z0-9]{4,8})`)
	reTGNextLink   = regexp.MustCompile(`(?i)(?:https?://|magnet:|123fastlink://|(?:123|pan123)://|[0-9a-f]{32,40}#\d+#)`)
)

func extractPassCodeNear(rawURL, text string, startIdx, endIdx int) string {
	_ = startIdx
	if u, err := url.Parse(rawURL); err == nil {
		q := u.Query()
		if c := strings.TrimSpace(q.Get("code")); c != "" {
			if m := reTGPassPrefix.FindString(c); m != "" {
				return m
			}
		}
		if p := strings.TrimSpace(q.Get("pwd")); p != "" {
			if m := reTGPassPrefix.FindString(p); m != "" {
				return m
			}
		}
	}
	if m := reTGEncPass.FindStringSubmatch(rawURL); len(m) == 2 {
		return m[1]
	}
	// Search same line and immediately following line strictly after the URL, stopping before the next link.
	windowEnd := endIdx
	newlines := 0
	for windowEnd < len(text) && windowEnd-endIdx < 160 {
		if text[windowEnd] == '\n' {
			newlines++
			if newlines >= 2 {
				break
			}
		}
		windowEnd++
	}
	if endIdx < windowEnd {
		if loc := reTGNextLink.FindStringIndex(text[endIdx:windowEnd]); loc != nil {
			windowEnd = endIdx + loc[0]
		}
		snippet := text[endIdx:windowEnd]
		if m := reTGPassCode.FindStringSubmatch(snippet); len(m) == 2 {
			return m[1]
		}
	}
	return ""
}

func cleanShareURLAndPass(rawURL, kind, passCode string) string {
	rawURL = strings.TrimRight(strings.TrimSpace(rawURL), ".,;)>]】）#?")
	if kind == "magnet" {
		return rawURL
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	u.Fragment = ""
	if u.RawQuery != "" {
		decQ, derr := url.QueryUnescape(u.RawQuery)
		if derr != nil {
			decQ = u.RawQuery
		}
		if strings.Contains(decQ, "提取码") || strings.Contains(decQ, "访问码") || strings.Contains(decQ, "密码") {
			u.RawQuery = ""
		} else {
			q := u.Query()
			// Preserve only standard pwd/code parameters if present, drop stray trailing punctuation.
			cleanQ := url.Values{}
			for _, k := range []string{"pwd", "code"} {
				if v := strings.TrimRight(strings.TrimSpace(q.Get(k)), "#.,;"); v != "" {
					cleanQ.Set(k, v)
				}
			}
			u.RawQuery = cleanQ.Encode()
		}
	}
	_ = passCode
	return u.String()
}

// ParseTGMessage extracts all Guangya share, 123 share, and magnet links with passcodes,
// episode ranges, quality/subtitle tags, and idempotent fingerprints from a single TG post.
func ParseTGMessage(chatRef, msgID, text string) []Candidate {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	eps := ExtractEpisodes(text)
	seasonHint, hasSeasonHint := ExtractSeasonHintExplicit(text)
	hasZh := DetectChineseSub(text)
	qr := DetectQualityRank(text)
	title := firstNonEmptyLine(text)
	originRef := "tg:" + chatRef + ":" + msgID

	seenURL := make(map[string]bool)
	seenShareBase := make(map[string]int)
	var out []Candidate
	addMatches := func(re *regexp.Regexp, kind string) {
		idxs := re.FindAllStringIndex(text, -1)
		for _, loc := range idxs {
			rawURL := strings.TrimRight(text[loc[0]:loc[1]], ".,;)>]】）#")
			passCode := ""
			infoHash := ""
			if kind == "magnet" {
				infoHash = ExtractInfoHash(rawURL)
			} else {
				passCode = extractPassCodeNear(rawURL, text, loc[0], loc[1])
			}
			cleanedURL := cleanShareURLAndPass(rawURL, kind, passCode)
			if kind != "magnet" {
				dedupeKey := cleanedURL
				if u, uerr := url.Parse(cleanedURL); uerr == nil && u.Host != "" {
					dedupeKey = strings.ToLower(u.Host) + u.Path
				}
				if prevIdx, exists := seenShareBase[dedupeKey]; exists {
					if out[prevIdx].PassCode == "" && passCode != "" {
						out[prevIdx].PassCode = passCode
					}
					continue
				}
				seenShareBase[dedupeKey] = len(out)
			}
			if seenURL[cleanedURL] {
				continue
			}
			seenURL[cleanedURL] = true
			fp := "tg:" + chatRef + ":" + msgID + ":" + ShortHash8(cleanedURL)
			seeds := -1
			actLabel := ActivityLabel(-1)
			var rawMeta map[string]any
			if kind == "magnet" {
				sStart := loc[0] - 80
				if sStart < 0 {
					sStart = 0
				}
				sEnd := loc[1] + 120
				if sEnd > len(text) {
					sEnd = len(text)
				}
				for sStart > 0 && sStart < loc[0] && (text[sStart]&0xC0) == 0x80 {
					sStart++
				}
				for sEnd < len(text) && (text[sEnd]&0xC0) == 0x80 {
					sEnd--
				}
				if s, ok := ExtractSeedsFromContext(text[sStart:sEnd]); ok {
					seeds = s
					actLabel = ActivityLabel(s)
					rawMeta = map[string]any{"activitySource": "page_text"}
				}
			}
			out = append(out, Candidate{
				Fingerprint:   fp,
				Origin:        "tg",
				OriginRef:     originRef,
				Kind:          kind,
				Title:         title,
				URL:           cleanedURL,
				PassCode:      passCode,
				InfoHash:      infoHash,
				Episodes:      eps,
				SeasonHint:    seasonHint,
				HasSeasonHint: hasSeasonHint,
				HasChineseSub: hasZh,
				QualityRank:   qr,
				Seeds:         seeds,
				ActivityLabel: actLabel,
				RawMeta:       rawMeta,
			})
		}
	}
	addMatches(reTGGuangyaURL, "share_guangya")
	addMatches(reTG123URL, "share_123")
	addMatches(reTGMagnetURL, "magnet")
	addRapid := func(raw string) {
		raw = strings.TrimRight(strings.TrimSpace(raw), ".,;)>]】）")
		if raw == "" || seenURL[raw] {
			return
		}
		entries, err := storage.ParseRapidManifest(raw)
		if err != nil || len(entries) == 0 {
			return
		}
		seenURL[raw] = true
		fp := "tg:" + chatRef + ":" + msgID + ":" + ShortHash8(raw)
		rawMeta := map[string]any{"rapidCount": len(entries)}
		out = append(out, Candidate{
			Fingerprint:   fp,
			Origin:        "tg",
			OriginRef:     originRef,
			Kind:          "rapid",
			Title:         title,
			URL:           raw,
			Episodes:      eps,
			SeasonHint:    seasonHint,
			HasSeasonHint: hasSeasonHint,
			HasChineseSub: hasZh,
			QualityRank:   qr,
			Seeds:         -1,
			ActivityLabel: "秒传直落盘",
			RawMeta:       rawMeta,
		})
	}
	for _, loc := range reTGRapidURL.FindAllStringIndex(text, -1) {
		addRapid(text[loc[0]:loc[1]])
	}
	for _, m := range reTGRapidLine.FindAllStringSubmatch(text, -1) {
		if len(m) == 2 {
			addRapid(m[1])
		}
	}
	return out
}

func firstNonEmptyLine(text string) string {
	for _, ln := range strings.Split(text, "\n") {
		t := strings.TrimSpace(ln)
		if t != "" {
			if len([]rune(t)) > 160 {
				return string([]rune(t)[:160])
			}
			return t
		}
	}
	return ""
}
