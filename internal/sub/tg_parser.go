package sub

import (
	"net/url"
	"regexp"
	"strings"
)

var (
	reTGGuangyaURL = regexp.MustCompile(`https?://(?:www\.)?guangyapan\.com/s/[A-Za-z0-9_-]+(?:\?[^\s"'<>]*)?`)
	reTG123URL     = regexp.MustCompile(`https?://(?:[a-z0-9-]+\.)?(?:123pan\.(?:com|cn)|123684\.com|123865\.com|123912\.com)/s/[A-Za-z0-9_-]+(?:\?[^\s"'<>]*)?`)
	reTGMagnetURL  = regexp.MustCompile(`magnet:\?xt=urn:btih:[A-Za-z0-9]{32,40}[^\s"'<>]*`)
	reTGPassCode   = regexp.MustCompile(`(?i)(?:提取码|访问码|密码|pwd|code)\s*[:：=]?\s*([A-Za-z0-9]{4,8})`)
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
	// Search same line and immediately following line.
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
	seasonHint := ExtractSeasonHint(text)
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
