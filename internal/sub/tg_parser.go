package sub

import (
	"net/url"
	"regexp"
	"strings"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

var (
	reTGGuangyaURL = regexp.MustCompile(`https?://(?:www\.)?guangyapan\.com/s/[A-Za-z0-9_-]+(?:\?[^\s"'<>]*)?`)
	reTG123URL     = regexp.MustCompile(`https?://(?:[a-z0-9-]+\.)?(?:123pan\.(?:com|cn)|123684\.com|123865\.com|123912\.com)/s/[A-Za-z0-9_-]+(?:\?[^\s"'<>]*)?`)
	reTGMagnetURL  = regexp.MustCompile(`magnet:\?xt=urn:btih:[A-Za-z0-9]{32,40}[^\s"'<>]*`)
	reTGRapidURL   = regexp.MustCompile(`(?i)(?:123fastlink://[^\s"'<>]+|(?:123|pan123)://[^\s"'<>]+\|\d+\|[0-9a-f]{32}(?:\?[^\s"'<>]*)?)`)
	reTGRapidLine  = regexp.MustCompile(`(?m)^([0-9a-fA-F]{32,40}#\d+#[^\r\n]+)$`)
	reTGPassCode   = regexp.MustCompile(`(?i)(?:提取码|访问码|密码|pwd|code)\s*[:：=]?\s*([A-Za-z0-9]{4,8})`)
	reTGNextLink   = regexp.MustCompile(`(?i)(?:https?://|magnet:|123fastlink://|(?:123|pan123)://|[0-9a-f]{32,40}#\d+#)`)
)

func extractPassCodeNear(rawURL, text string, startIdx, endIdx int) string {
	if u, err := url.Parse(rawURL); err == nil {
		q := u.Query()
		if c := strings.TrimSpace(q.Get("code")); c != "" {
			return c
		}
		if p := strings.TrimSpace(q.Get("pwd")); p != "" {
			return p
		}
	}
	// Search same line and immediately following line, stopping before the next link.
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
	}
	snippet := text[startIdx:windowEnd]
	if m := reTGPassCode.FindStringSubmatch(snippet); len(m) == 2 {
		return m[1]
	}
	return ""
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
	var out []Candidate
	addMatches := func(re *regexp.Regexp, kind string) {
		idxs := re.FindAllStringIndex(text, -1)
		for _, loc := range idxs {
			rawURL := strings.TrimRight(text[loc[0]:loc[1]], ".,;)>]】）")
			if seenURL[rawURL] {
				continue
			}
			seenURL[rawURL] = true
			passCode := ""
			infoHash := ""
			if kind == "magnet" {
				infoHash = ExtractInfoHash(rawURL)
			} else {
				passCode = extractPassCodeNear(rawURL, text, loc[0], loc[1])
			}
			fp := "tg:" + chatRef + ":" + msgID + ":" + ShortHash8(rawURL)
			out = append(out, Candidate{
				Fingerprint:   fp,
				Origin:        "tg",
				OriginRef:     originRef,
				Kind:          kind,
				Title:         title,
				URL:           rawURL,
				PassCode:      passCode,
				InfoHash:      infoHash,
				Episodes:      eps,
				SeasonHint:    seasonHint,
				HasSeasonHint: hasSeasonHint,
				HasChineseSub: hasZh,
				QualityRank:   qr,
				Seeds:         -1,
				ActivityLabel: ActivityLabel(-1),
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
