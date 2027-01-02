package engine

import (
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// MediaParsedInfo holds structured metadata parsed from a media filename.
type MediaParsedInfo struct {
	Title             string
	Year              string
	Season            int
	Episode           int
	EpisodeEnd        int
	HasExplicitSeason bool
	Quality           string
	PartTag           string
	VarietyPart       string // "上" | "中" | "下"
	AirDate           string // "YYYY-MM-DD"
	IsSpecial         bool
}

var (
	magicVarRe           = regexp.MustCompile(`\{([^}]*)\}`)
	strongEpRe           = regexp.MustCompile(`(?i)(?:S(\d{1,4})E(\d{1,4})(?:[-_]?[Ee](\d{1,4})|-(\d{2,4})(?:$|[\s._\-\)\]]))?|(?:^|[\s._\-\(\[])(\d{1,2})x(\d{2,4})(?:-(\d{2,4}))?(?:$|[\s._\-\)\]])|第\s*(\d{1,4})\s*[集话話期](?:\s*[\(（\[]?\s*(上|中|下)\s*[\)）\]]?)?|(?:^|[\s._\-\(\[【]|\p{Han})(?:E[Pp][\s._-]?(\d{1,4})|E(\d{2,4}))(?:$|[\s._\-\)\]】]))`)
	weakDashEpRe         = regexp.MustCompile(`(?i)\s+-\s*(\d{1,4})(?:v\d)?(?:\s*(?:END|FIN|完结|最终话|最終話))?(?:$|[\s._\-\(\[【])`)
	multiContEpRe        = regexp.MustCompile(`(?i)^(?:[\s._-]*S0*(\d{1,4}))?[\s._-]*[Ee](\d{1,4})`)
	bracketEpRe          = regexp.MustCompile(`(?i)(?:\[|【)\s*(\d{2,4})(?:v\d)?(?:\s*(?:END|FIN|完结|完))?\s*(?:\]|】)`)
	spEpRe               = regexp.MustCompile(`(?i)(?:^|[\s._\-\(\[【]|\p{Han})(?:SP|OVA|OAD|特别篇|特別篇|番外)[\s._-]*(\d{1,3})(?:$|[\s._\-\)\]】])`)
	cnEpRe               = regexp.MustCompile(`第\s*([零一二三四五六七八九十百]+)\s*[集话話期](?:\s*[\(（\[]?\s*(上|中|下)\s*[\)）\]]?)?`)
	varietySpecialRe     = regexp.MustCompile(`(?i)(?:^|[\s._\-\(\[【:：]|\p{Han})(先导片|超前企划|加更版?|纯享版?|幕后花絮|花絮|彩蛋|特辑|发布会|衍生|番外)(?:$|[\s._\-\)\]】:：]|\p{Han})`)
	dateAirFullRe        = regexp.MustCompile(`(?:^|[^0-9])((?:19|20)\d{2})[-._](0[1-9]|1[0-2])[-._](0[1-9]|[12]\d|3[01])(?:$|[^0-9])`)
	dateAirCompactRe     = regexp.MustCompile(`(?:^|[^0-9])((?:19|20)\d{2})(0[1-9]|1[0-2])(0[1-9]|[12]\d|3[01])(?:$|[^0-9])`)
	seasonTagRe          = regexp.MustCompile(`(?i)(?:^|[\s._\-\(\[【]|\p{Han})(?:S(\d{1,2})|Season[\s._-]*(\d{1,2})|第\s*(\d{1,2})\s*季|第\s*([零一二三四五六七八九十]+)\s*季|(\d{1,2})(?:st|nd|rd|th)\s+Season)(?:$|[\s._\-\)\]】])`)
	dateYMDRe            = regexp.MustCompile(`(?:19|20)\d{2}-\d{2}-\d{2}`)
	partTagRe            = regexp.MustCompile(`(?i)(?:^|[\s._\-\(\[])(CD|Disc|Part)[\s._-]*(\d{1,2})(?:$|[\s._\-\)\]])`)
	yearDigitsRe         = regexp.MustCompile(`(?:19|20)\d{2}`)
	qualityRe            = regexp.MustCompile(`(?i)(?:^|[\s._\-\(\[【])(2160p|4K|1080p|720p|480p|REMUX)(?:$|[\s._\-\)\]】])`)
	noisePrefixRe        = regexp.MustCompile(`^(?:\[[^\]]*\]|【[^】]*】)\s*`)
	techNoiseRe          = regexp.MustCompile(`(?i)(?:^|[\s._\-\(\[【])(?:S\d{1,4}E\d{1,4}(?:[-_]?[Ee]\d{1,4})?|\d{1,2}x\d{2,4}|第\s*\d{1,4}\s*[集话話期]|WEB[- .]?DL|WEB[- .]?Rip|Blu[- .]?Ray|BD[- .]?Rip|BDRemux|HDTV|DVD[- .]?Rip|CAMRip|HDTS|HDR10\+?|HDR10Plus|HDR10P|HDR|DoVi|DV|Dolby(?:[\s._-]*(?:Vision|Atmos))?|Atmos|TrueHD|DTS(?:[\s._-]*HD)?(?:[\s._-]*(?:MA|HR))?|LPCM|AAC(?:\d\.\d)?|DDP(?:\d(?:\.\d)?)?|DD\+|DD\d\.\d|EAC3|AC3|FLAC|Opus|H\.?26[45]|x26[45]|HEVC|AVC|AV1|10bit|8bit|2160p|1080[pi]|720p|576p|480p|4K|UHD|SDR|REMUX|国语|粤语|中字|双语|简繁|内封|内嵌|特效字幕)(?:$|[\s._\-\)\]】])`)
	editionNoiseRe       = regexp.MustCompile(`(?i)(?:[\s._\-\(\[【])(?:PROPER|REPACK|INTERNAL|EXTENDED|UNRATED|UNCUT|THEATRICAL|DIRECTOR'?S?[\s._-]*CUT|REMASTERED|IMAX|HYBRID|MULTI|DUAL|COMPLETE|NF|AMZN|DSNP|ATVP|HMAX|HULU|PMTP|WEBMux)(?:$|[\s._\-\)\]】])`)
	protectedLatinTailRe = regexp.MustCompile(`(?i)^(?:I|II|III|IV|V|VI|VII|VIII|IX|X|Zero|OVA|OAD|SP|Final|Plus|EX|DX|GT|Z|S|Part\s*\d+|Season\s*\d+|Vol\.?\s*\d+)$`)
	pureLatinAliasRe     = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9\s:：.\-_'’&!]*$`)
)

var knownMediaFileExts = map[string]bool{
	".strm": true, ".mkv": true, ".mp4": true, ".avi": true, ".mov": true, ".wmv": true, ".flv": true,
	".ts": true, ".m2ts": true, ".iso": true, ".rmvb": true, ".webm": true, ".mpg": true, ".mpeg": true,
	".m4v": true, ".vob": true, ".bdmv": true, ".srt": true, ".ass": true, ".ssa": true, ".sup": true,
	".sub": true, ".idx": true, ".vtt": true, ".nfo": true, ".jpg": true, ".jpeg": true, ".png": true,
	".webp": true, ".tbn": true, ".gif": true, ".svg": true, ".xml": true, ".json": true, ".txt": true,
	".lrc": true, ".zip": true, ".rar": true, ".7z": true, ".cas": true,
	".flac": true, ".mp3": true, ".mka": true, ".mks": true, ".f4v": true, ".m2t": true, ".rm": true,
	".ogm": true, ".divx": true, ".3gp": true, ".wav": true, ".aac": true, ".ogg": true, ".opus": true,
	".m4a": true, ".alac": true, ".ape": true, ".pdf": true, ".epub": true,
}

func skipLeadingHanPrefix(s string, pos int, keepPrefixes []string) int {
	if pos < 0 || pos >= len(s) {
		return pos
	}
	sub := s[pos:]
	for _, kp := range keepPrefixes {
		if strings.HasPrefix(sub, kp) {
			return pos
		}
	}
	r, sz := utf8.DecodeRuneInString(sub)
	if r != utf8.RuneError && unicode.Is(unicode.Han, r) {
		return pos + sz
	}
	return pos
}

// StripMediaCompoundExt splits compound .<video>.strm suffixes cleanly from stem,
// ignoring dot-separated title/episode tokens (e.g. "三体.S01E01", "Dr.Strange").
func StripMediaCompoundExt(name string) (stem, ext string) {
	low := strings.ToLower(name)
	for _, compound := range []string{".iso.strm", ".mkv.strm", ".mp4.strm", ".avi.strm", ".mov.strm", ".ts.strm", ".m2ts.strm"} {
		if strings.HasSuffix(low, compound) {
			return name[:len(name)-len(compound)], name[len(name)-len(compound):]
		}
	}
	ext = filepath.Ext(name)
	if ext != "" && !knownMediaFileExts[strings.ToLower(ext)] {
		return name, ""
	}
	return strings.TrimSuffix(name, ext), ext
}

// FormatSeasonEpisode renders canonical SxxExx (or SxxExx-Eyy for multi-episode files).
func FormatSeasonEpisode(info MediaParsedInfo) (se, seasonStr, epStr string) {
	if info.Episode <= 0 {
		return "", "", ""
	}
	s := info.Season
	if !info.HasExplicitSeason && s <= 0 {
		s = 1
	}
	if s < 0 {
		s = 0
	}
	seasonStr = fmt.Sprintf("%02d", s)
	epStr = fmt.Sprintf("%02d", info.Episode)
	if info.EpisodeEnd > info.Episode {
		se = fmt.Sprintf("S%sE%s-E%02d", seasonStr, epStr, info.EpisodeEnd)
	} else {
		se = fmt.Sprintf("S%sE%s", seasonStr, epStr)
	}
	return se, seasonStr, epStr
}

func isTokenDelim(b byte) bool {
	if b >= 0x80 {
		return true
	}
	switch b {
	case ' ', '\t', '.', '_', '-', '(', ')', '[', ']', '/':
		return true
	default:
		return false
	}
}

func trimLeftBracketBefore(s string, pos int) int {
	cut := pos
	for cut > 0 {
		b := s[cut-1]
		if b == ' ' || b == '\t' || b == '.' || b == '_' || b == '-' || b == '(' || b == '[' {
			cut--
			continue
		}
		if strings.HasSuffix(s[:cut], "【") {
			cut -= len("【")
			continue
		}
		break
	}
	return cut
}

func findReleaseYear(s string, maxEnd int) (year string, cutPos int) {
	cutPos = -1
	locs := yearDigitsRe.FindAllStringIndex(s, -1)
	if len(locs) == 0 {
		return "", -1
	}
	var fallbackYear string
	for _, loc := range locs {
		start, end := loc[0], loc[1]
		if start > 0 && !isTokenDelim(s[start-1]) {
			continue
		}
		if end < len(s) && !isTokenDelim(s[end]) {
			continue
		}
		yStr := s[start:end]
		y, err := strconv.Atoi(yStr)
		if err != nil || y < 1900 || y > 2030 {
			continue
		}
		if start > 0 {
			if fallbackYear == "" {
				fallbackYear = yStr
			}
			if end <= maxEnd {
				year = yStr
				cutPos = trimLeftBracketBefore(s, start)
			}
		}
	}
	if year == "" {
		year = fallbackYear
	}
	return year, cutPos
}

func parseSeasonTagMatch(sm []string) (int, bool) {
	if len(sm) < 6 {
		return 0, false
	}
	if sm[1] != "" {
		if n, err := strconv.Atoi(sm[1]); err == nil && n >= 0 && n <= 99 {
			return n, true
		}
	}
	if sm[2] != "" {
		if n, err := strconv.Atoi(sm[2]); err == nil && n >= 0 && n <= 99 {
			return n, true
		}
	}
	if sm[3] != "" {
		if n, err := strconv.Atoi(sm[3]); err == nil && n >= 0 && n <= 99 {
			return n, true
		}
	}
	if sm[4] != "" {
		if n := chineseNumToInt(sm[4]); n >= 0 && n <= 99 {
			return n, true
		}
	}
	if sm[5] != "" {
		if n, err := strconv.Atoi(sm[5]); err == nil && n >= 0 && n <= 99 {
			return n, true
		}
	}
	return 0, false
}

func isYearOrResolutionNum(n int) bool {
	if n >= 1900 && n <= 2099 {
		return true
	}
	switch n {
	case 480, 576, 720, 1080, 2160, 4320:
		return true
	}
	return false
}

func extractCleanTitleAndYear(rawStem string) (info MediaParsedInfo) {
	origStem := strings.TrimSpace(rawStem)
	stem := origStem
	preSeason := -1
	// Remove leading release group tags like [Nekomoe] or 【压制组】, capturing any leading season tag like [字幕组][S02].
	for {
		loc := noisePrefixRe.FindStringIndex(stem)
		if loc == nil {
			break
		}
		prefixChunk := strings.TrimSpace(stem[loc[0]:loc[1]])
		if preSeason < 0 {
			if sm := seasonTagRe.FindStringSubmatch(prefixChunk); len(sm) > 0 {
				if sn, ok := parseSeasonTagMatch(sm); ok {
					preSeason = sn
				}
			}
		}
		stem = stem[loc[1]:]
	}
	if preSeason < 0 {
		if sloc := seasonTagRe.FindStringSubmatchIndex(stem); len(sloc) > 0 && sloc[0] == 0 {
			if sn, ok := parseSeasonTagMatch(seasonTagRe.FindStringSubmatch(stem)); ok {
				preSeason = sn
			}
		}
	}
	if m := qualityRe.FindStringSubmatch(stem); len(m) > 1 {
		q := strings.ToLower(m[1])
		if q == "4k" {
			q = "2160p"
		}
		info.Quality = q
	}
	if pm := partTagRe.FindStringSubmatch(stem); len(pm) > 2 {
		info.PartTag = strings.ToUpper(pm[1]) + pm[2]
	}
	if m := dateAirFullRe.FindStringSubmatch(stem); len(m) == 4 {
		info.AirDate = m[1] + "-" + m[2] + "-" + m[3]
	} else if m := dateAirCompactRe.FindStringSubmatch(stem); len(m) == 4 {
		info.AirDate = m[1] + "-" + m[2] + "-" + m[3]
	}
	epPos := -1
	// Tier 1: High-confidence explicit season/episode patterns (SxxExx, 1x02, 第x集/期, EPx).
	for off := 0; off < len(stem); {
		rel := strongEpRe.FindStringSubmatchIndex(stem[off:])
		if rel == nil {
			break
		}
		loc := []int{off + rel[0], off + rel[1]}
		sub := stem[loc[0]:loc[1]]
		m := strongEpRe.FindStringSubmatch(sub)
		if len(m) == 0 {
			off = loc[0] + 1
			continue
		}
		switch {
		case m[1] != "" && m[2] != "":
			epPos = loc[0]
			info.Season, _ = strconv.Atoi(m[1])
			info.Episode, _ = strconv.Atoi(m[2])
			info.HasExplicitSeason = true
			endStr := m[3]
			if endStr == "" {
				endStr = m[4]
			}
			if endStr != "" {
				if epEnd, err := strconv.Atoi(endStr); err == nil && epEnd > info.Episode && epEnd-info.Episode <= 12 {
					info.EpisodeEnd = epEnd
				}
			}
			// Greedily consume chained episodes like S01E01E02E03 or S01E01.S01E02.S01E03.
			tail := stem[loc[1]:]
			maxEp := info.Episode
			if info.EpisodeEnd > maxEp {
				maxEp = info.EpisodeEnd
			}
			for {
				cl := multiContEpRe.FindStringSubmatchIndex(tail)
				if cl == nil {
					break
				}
				if cl[2] >= 0 && cl[3] > cl[2] {
					nextSeason, serr := strconv.Atoi(tail[cl[2]:cl[3]])
					if serr != nil || nextSeason != info.Season {
						break
					}
				}
				nextNum, nerr := strconv.Atoi(tail[cl[4]:cl[5]])
				if nerr != nil || nextNum <= maxEp || nextNum-info.Episode > 12 {
					break
				}
				maxEp = nextNum
				info.EpisodeEnd = nextNum
				tail = tail[cl[1]:]
			}
		case m[5] != "" && m[6] != "":
			epPos = loc[0]
			info.Season, _ = strconv.Atoi(m[5])
			info.Episode, _ = strconv.Atoi(m[6])
			info.HasExplicitSeason = true
			if m[7] != "" {
				if epEnd, err := strconv.Atoi(m[7]); err == nil && epEnd > info.Episode && epEnd-info.Episode <= 6 {
					info.EpisodeEnd = epEnd
				}
			}
		case m[8] != "":
			if n, err := strconv.Atoi(m[8]); err == nil && n > 0 {
				epPos = loc[0]
				info.Season = 1
				info.Episode = n
				if len(m) > 9 && m[9] != "" {
					info.VarietyPart = m[9]
				}
			}
		case m[10] != "":
			if n, err := strconv.Atoi(m[10]); err == nil && n > 0 && !isYearOrResolutionNum(n) {
				epPos = skipLeadingHanPrefix(stem, loc[0], nil)
				info.Season = 1
				info.Episode = n
			}
		case m[11] != "":
			if n, err := strconv.Atoi(m[11]); err == nil && n > 0 && !isYearOrResolutionNum(n) {
				epPos = skipLeadingHanPrefix(stem, loc[0], nil)
				info.Season = 1
				info.Episode = n
			}
		}
		if info.Episode > 0 {
			break
		}
		nextOff := loc[1] - 1
		if nextOff <= loc[0] {
			nextOff = loc[0] + 1
		}
		off = nextOff
	}
	// Tier 2: Explicit specials (SP/OVA/OAD/特别篇) and Chinese numeral episodes/periods.
	if info.Episode == 0 {
		if loc := spEpRe.FindStringSubmatchIndex(stem); len(loc) > 0 {
			m := spEpRe.FindStringSubmatch(stem)
			if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
				epPos = skipLeadingHanPrefix(stem, loc[0], []string{"特别篇", "特別篇", "番外"})
				info.Season = 0
				info.Episode = n
				info.HasExplicitSeason = true
				info.IsSpecial = true
			}
		}
	}
	if info.Episode == 0 {
		if loc := cnEpRe.FindStringSubmatchIndex(stem); len(loc) > 0 {
			m := cnEpRe.FindStringSubmatch(stem)
			if n := chineseNumToInt(m[1]); n > 0 {
				epPos = loc[0]
				info.Season = 1
				info.Episode = n
				if len(m) > 2 && m[2] != "" {
					info.VarietyPart = m[2]
				}
			}
		}
	}
	if info.Episode == 0 && !info.IsSpecial {
		if varietySpecialRe.MatchString(stem) {
			info.IsSpecial = true
			info.Season = 0
			info.HasExplicitSeason = true
		}
	}
	// Tier 3: Weak dash-episode patterns ("- 05"), iterating all matches so dates/channels/sequels don't short-circuit real episodes.
	if info.Episode == 0 {
		dateLocs := dateYMDRe.FindAllStringIndex(stem, -1)
		for _, loc := range weakDashEpRe.FindAllStringSubmatchIndex(stem, -1) {
			epStr := stem[loc[2]:loc[3]]
			epNum, perr := strconv.Atoi(epStr)
			if perr != nil || epNum <= 0 || isYearOrResolutionNum(epNum) {
				continue
			}
			inDate := false
			for _, dloc := range dateLocs {
				if loc[0] >= dloc[0] && loc[0] < dloc[1] {
					inDate = true
					break
				}
			}
			if inDate {
				continue
			}
			epEnd := loc[3]
			// Guard against audio channels / version decimals like "- 5.1" or "- 7.1.2024".
			if epEnd+1 < len(stem) && stem[epEnd] == '.' && stem[epEnd+1] >= '0' && stem[epEnd+1] <= '9' {
				continue
			}
			// Guard against movie sequel numbering like "Dune - 2 (2024)" or "Spider-Man - 2 [2004]".
			if len(epStr) == 1 && epNum >= 1 && epNum <= 9 {
				matchedLow := strings.ToLower(stem[loc[2]:loc[1]])
				hasEpMarker := strings.Contains(matchedLow, "v") ||
					strings.Contains(matchedLow, "end") ||
					strings.Contains(matchedLow, "fin") ||
					strings.Contains(matchedLow, "完结") ||
					strings.Contains(matchedLow, "最终话") ||
					strings.Contains(matchedLow, "最終話")
				if !hasEpMarker {
					after := strings.TrimLeft(stem[epEnd:], " \t._-([【")
					if len(after) >= 4 {
						if y, yerr := strconv.Atoi(after[:4]); yerr == nil && y >= 1900 && y <= 2030 {
							if len(after) == 4 || isTokenDelim(after[4]) {
								continue
							}
						}
					}
				}
			}
			epPos = loc[0]
			info.Season = 1
			info.Episode = epNum
			break
		}
	}
	// Tier 4: Bracketed episode numbers like [05].
	if info.Episode == 0 {
		for _, loc := range bracketEpRe.FindAllStringSubmatchIndex(stem, -1) {
			if loc[0] <= 0 || strings.Trim(stem[:loc[0]], " \t._-([{【") == "" {
				continue
			}
			n, err := strconv.Atoi(stem[loc[2]:loc[3]])
			if err != nil || n < 1 || n > 2000 || isYearOrResolutionNum(n) {
				continue
			}
			epPos = loc[0]
			info.Season = 1
			info.Episode = n
			break
		}
	}
	if info.Episode > 0 && !info.HasExplicitSeason {
		if preSeason >= 0 {
			info.Season = preSeason
			info.HasExplicitSeason = true
		} else if epPos > 0 {
			if sloc := seasonTagRe.FindStringSubmatchIndex(stem[:epPos]); len(sloc) > 0 {
				if sNum, ok := parseSeasonTagMatch(seasonTagRe.FindStringSubmatch(stem[:epPos])); ok {
					info.Season = sNum
					info.HasExplicitSeason = true
					// Also pull cutPos earlier if season tag is leading prefix like [S02] Show - 05 or Show 第二季 第05集
					sPos := skipLeadingHanPrefix(stem, sloc[0], []string{"第"})
					if sPos < epPos && strings.Trim(stem[:sPos], " \t._-([{【") != "" {
						epPos = sPos
					}
				}
			}
		}
	}
	preNoiseEnd := len(stem)
	if epPos >= 0 && epPos < preNoiseEnd {
		preNoiseEnd = epPos
	}
	if loc := techNoiseRe.FindStringIndex(stem); len(loc) > 0 && loc[0] < preNoiseEnd {
		preNoiseEnd = loc[0]
	}
	year, yearCutPos := findReleaseYear(stem, preNoiseEnd)
	info.Year = year
	cutPos := preNoiseEnd
	if yearCutPos >= 0 && yearCutPos < cutPos {
		cutPos = yearCutPos
	}
	if cutPos > 0 && year == "" {
		if loc := editionNoiseRe.FindStringIndex(stem[:cutPos]); len(loc) > 0 {
			prefix := strings.Trim(stem[:loc[0]], " \t._-([{【")
			if prefix != "" {
				cutPos = loc[0]
			}
		}
	}
	clean := stem[:cutPos]
	clean = strings.ReplaceAll(strings.ReplaceAll(clean, ".", " "), "_", " ")
	clean = strings.Join(strings.Fields(clean), " ")
	clean = strings.Trim(clean, " .-_·:：([{【")
	info.Title = clean
	return info
}

// RenderMagicTemplate expands {prefix,var:pad,suffix} expressions cleanly.
func RenderMagicTemplate(tpl string, vars map[string]string) string {
	return magicVarRe.ReplaceAllStringFunc(tpl, func(token string) string {
		inner := strings.TrimSuffix(strings.TrimPrefix(token, "{"), "}")
		var prefix, body, suffix string
		parts := strings.Split(inner, ",")
		switch len(parts) {
		case 1:
			body = strings.TrimSpace(parts[0])
		case 2:
			prefix = parts[0]
			body = strings.TrimSpace(parts[1])
		default:
			prefix = parts[0]
			body = strings.TrimSpace(parts[1])
			suffix = strings.Join(parts[2:], ",")
		}
		pad := 0
		name := body
		if idx := strings.Index(body, ":"); idx >= 0 {
			name = strings.TrimSpace(body[:idx])
			if n, err := strconv.Atoi(strings.TrimSpace(body[idx+1:])); err == nil && n > 0 {
				if n > 16 {
					n = 16
				}
				pad = n
			}
		}
		val := strings.TrimSpace(vars[name])
		if val == "" {
			return ""
		}
		if pad > 0 && len(val) < pad {
			if n, err := strconv.Atoi(val); err == nil && n >= 0 {
				val = strings.Repeat("0", pad-len(val)) + val
			}
		}
		return prefix + val + suffix
	})
}

// ParseMediaInfoFull extracts structured title, year, season/episode (including S00 specials,
// multi-episode ranges, 1x01), quality, and disc/part tag from a media filename.
func ParseMediaInfoFull(filename string) MediaParsedInfo {
	stem, _ := StripMediaCompoundExt(filename)
	info := extractCleanTitleAndYear(stem)
	if info.Title == "" {
		info.Title = stem
	}
	return info
}

// ParseMediaInfo extracts best-effort title, year, season, episode, quality from filename.
func ParseMediaInfo(filename string) (title, year string, season, episode int, quality string) {
	info := ParseMediaInfoFull(filename)
	return info.Title, info.Year, info.Season, info.Episode, info.Quality
}

// ShortenMediaTitle trims release noise, optional trailing English subtitle after a Chinese main title
// (while preserving Roman numerals / OVA / SP / Part suffixes), and enforces a safe rune-level max length.
func ShortenMediaTitle(rawTitle string, stripEnglishAlias bool, maxRunes int) string {
	return ShortenParsedMediaTitle(extractCleanTitleAndYear(rawTitle).Title, stripEnglishAlias, maxRunes)
}

// ShortenParsedMediaTitle applies optional English-alias stripping and max-rune truncation to an already-parsed title
// without re-running extractCleanTitleAndYear (preventing sequel digits like "Wonder Woman 1984" or "Spider-Man - 2" from being stripped).
func ShortenParsedMediaTitle(parsedTitle string, stripEnglishAlias bool, maxRunes int) string {
	s := parsedTitle
	if stripEnglishAlias && hasHanRune(s) {
		rs := []rune(s)
		lastHan := -1
		for i := len(rs) - 1; i >= 0; i-- {
			if unicode.Is(unicode.Han, rs[i]) {
				lastHan = i
				break
			}
		}
		if lastHan >= 0 && lastHan+1 < len(rs) {
			after := string(rs[lastHan+1:])
			if spIdx := strings.IndexAny(after, " \t"); spIdx >= 0 {
				prefix := strings.Trim(strings.TrimSpace(string(rs[:lastHan+1])+after[:spIdx]), " .-_·:：—")
				tail := strings.TrimSpace(after[spIdx:])
				if prefix != "" && tail != "" && pureLatinAliasRe.MatchString(tail) && !protectedLatinTailRe.MatchString(tail) {
					s = prefix
				}
			}
		}
	}
	s = strings.Trim(s, " .-_·:：&")
	if maxRunes > 0 {
		rs := []rune(s)
		if len(rs) > maxRunes {
			if !hasHanRune(s) {
				if rs[maxRunes] == ' ' {
					s = string(rs[:maxRunes])
				} else {
					lastSp := -1
					for i := maxRunes - 1; i >= 0; i-- {
						if rs[i] == ' ' {
							lastSp = i
							break
						}
					}
					if lastSp >= maxRunes/3 && lastSp > 0 {
						s = string(rs[:lastSp])
					} else {
						s = string(rs[:maxRunes])
					}
				}
			} else {
				s = string(rs[:maxRunes])
			}
			s = strings.TrimSpace(strings.Trim(s, " .-_·:：&"))
		}
	}
	return strings.TrimSpace(s)
}

func hasHanRune(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

// RenamePreviewRow represents one file diff in the 4-mode batch renamer.
type RenamePreviewRow struct {
	ID       string `json:"id"`
	Path     string `json:"path"`
	OldName  string `json:"oldName"`
	NewName  string `json:"newName"`
	Conflict bool   `json:"conflict"`
}

// RenameRequest configures batch rename preview/apply.
type RenameRequest struct {
	StorageID           string            `json:"storageId"`
	DirPath             string            `json:"dirPath"`
	Mode                string            `json:"mode"` // meta|template|regex|seq
	Template            string            `json:"template"`
	RegexFind           string            `json:"regexFind"`
	RegexRep            string            `json:"regexRep"`
	SeqPrefix           string            `json:"seqPrefix"`
	SeqSuffix           string            `json:"seqSuffix"`
	SeqStart            int               `json:"seqStart"`
	SeqStep             int               `json:"seqStep"`
	SeqPad              int               `json:"seqPad"`
	PickedTitle         string            `json:"pickedTitle,omitempty"`
	PickedOriginalTitle string            `json:"pickedOriginalTitle,omitempty"`
	PickedYear          string            `json:"pickedYear,omitempty"`
	PickedTMDBID        int               `json:"pickedTmdbId,omitempty"`
	Lang                string            `json:"lang,omitempty"`
	EpisodeTitles       map[string]string `json:"episodeTitles,omitempty"`
	SkipIDs             []string          `json:"skipIds"`
	Files               []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		Path string `json:"path"`
	} `json:"files"`
}

// ParseMediaInfoWithDir enriches parsed filename metadata with season context from filePath/dirPath.
func ParseMediaInfoWithDir(filePath, dirPath string) MediaParsedInfo {
	fp := strings.ReplaceAll(strings.TrimSpace(filePath), "\\", "/")
	dp := strings.ReplaceAll(strings.TrimSpace(dirPath), "\\", "/")
	base := path.Base(fp)
	if fp == "" || base == "." || base == "/" {
		base = ""
	}
	info := ParseMediaInfoFull(base)
	if !info.HasExplicitSeason {
		parentCandidates := []string{}
		if fp != "" {
			if pd := path.Base(path.Dir(fp)); pd != "" && pd != "." && pd != "/" {
				parentCandidates = append(parentCandidates, pd)
			}
		}
		if dp != "" {
			if dd := path.Base(dp); dd != "" && dd != "." && dd != "/" {
				parentCandidates = append(parentCandidates, dd)
			}
		}
		for _, cand := range parentCandidates {
			if sn, ok := ParseSeasonDirName(cand); ok {
				info.Season = sn
				info.HasExplicitSeason = true
				break
			}
		}
	}
	return info
}

// ComputeRenamePreview evaluates all 4 rename modes and flags per-directory case-insensitive collisions.
func ComputeRenamePreview(req RenameRequest) []RenamePreviewRow {
	rows := make([]RenamePreviewRow, 0, len(req.Files))
	seen := make(map[string]int)
	skipSet := make(map[string]bool, len(req.SkipIDs))
	for _, sid := range req.SkipIDs {
		skipSet[sid] = true
	}
	seq := req.SeqStart
	if seq < 0 {
		seq = 0
	}
	step := req.SeqStep
	if step <= 0 {
		step = 1
	}
	pad := req.SeqPad
	if pad <= 0 {
		pad = 2
	} else if pad > 16 {
		pad = 16
	}
	var compiled *regexp.Regexp
	if req.Mode == "regex" && req.RegexFind != "" {
		compiled, _ = regexp.Compile(req.RegexFind)
	}
	rowDirKey := func(filePath string) string {
		norm := strings.ReplaceAll(strings.TrimSpace(filePath), "\\", "/")
		if norm == "" {
			return ""
		}
		d := path.Dir(norm)
		if d == "." {
			return ""
		}
		return strings.ToLower(d)
	}

	for _, f := range req.Files {
		stem, ext := StripMediaCompoundExt(f.Name)
		if ext == "" {
			if rawExt := filepath.Ext(f.Name); len(rawExt) >= 2 && len(rawExt) <= 6 {
				lowExt := strings.ToLower(rawExt[1:])
				isAllDigit := true
				for i := 0; i < len(lowExt); i++ {
					if lowExt[i] < '0' || lowExt[i] > '9' {
						isAllDigit = false
						break
					}
				}
				isEpToken := len(lowExt) >= 2 && (lowExt[0] == 'e' || lowExt[0] == 's') && func() bool {
					rest := lowExt[1:]
					if lowExt[0] == 's' {
						if idx := strings.IndexByte(rest, 'e'); idx > 0 {
							sPart, ePart := rest[:idx], rest[idx+1:]
							for i := 0; i < len(sPart); i++ {
								if sPart[i] < '0' || sPart[i] > '9' {
									return false
								}
							}
							if len(ePart) == 0 {
								return false
							}
							for i := 0; i < len(ePart); i++ {
								if ePart[i] < '0' || ePart[i] > '9' {
									return false
								}
							}
							return true
						}
					}
					for i := 0; i < len(rest); i++ {
						if rest[i] < '0' || rest[i] > '9' {
							return false
						}
					}
					return true
				}()
				if !isAllDigit && !isEpToken && !strings.HasPrefix(lowExt, "s0") && lowExt != "strange" {
					ext = rawExt
					stem = strings.TrimSuffix(f.Name, rawExt)
				}
			}
		}
		parseFile := f.Name
		if strings.TrimSpace(parseFile) == "" {
			parseFile = f.Path
		}
		info := ParseMediaInfoFull(parseFile)
		if !info.HasExplicitSeason {
			parentCands := []string{}
			if fp := strings.ReplaceAll(strings.TrimSpace(f.Path), "\\", "/"); fp != "" {
				if pd := path.Base(path.Dir(fp)); pd != "" && pd != "." && pd != "/" {
					parentCands = append(parentCands, pd)
				}
			}
			if dp := strings.ReplaceAll(strings.TrimSpace(req.DirPath), "\\", "/"); dp != "" {
				if dd := path.Base(dp); dd != "" && dd != "." && dd != "/" {
					parentCands = append(parentCands, dd)
				}
			}
			for _, cand := range parentCands {
				if sn, ok := ParseSeasonDirName(cand); ok {
					info.Season = sn
					info.HasExplicitSeason = true
					break
				}
			}
		}
		title := info.Title
		year := info.Year
		quality := info.Quality
		hasEpisode := info.Episode > 0
		se, seasonStr, epStr := FormatSeasonEpisode(info)
		if req.PickedTitle != "" {
			title = req.PickedTitle
		}
		origTitle := title
		if req.PickedOriginalTitle != "" {
			origTitle = req.PickedOriginalTitle
		}
		if req.PickedYear != "" {
			year = req.PickedYear
		}
		tmdbStr := ""
		if req.PickedTMDBID > 0 {
			tmdbStr = strconv.Itoa(req.PickedTMDBID)
		}
		next := f.Name
		switch req.Mode {
		case "meta":
			base := title
			if year != "" {
				base = fmt.Sprintf("%s (%s)", title, year)
			}
			if hasEpisode {
				base += " - " + se
				if info.VarietyPart != "" && !strings.Contains(info.PartTag, info.VarietyPart) {
					base += " - " + info.VarietyPart
				}
			} else if info.AirDate != "" {
				base += " - " + info.AirDate
				if info.VarietyPart != "" {
					base += " - " + info.VarietyPart
				}
			}
			if info.PartTag != "" {
				base += " - " + info.PartTag
			}
			if quality != "" {
				base += fmt.Sprintf(" [%s]", quality)
			}
			next = base + ext
		case "template":
			tpl := req.Template
			if tpl == "" {
				if hasEpisode {
					tpl = "{title}{ (,year,)} - {se}"
				} else {
					tpl = "{title}{ (,year,)}"
				}
			}
			epTitle := ""
			if len(req.EpisodeTitles) > 0 && hasEpisode {
				if v := strings.TrimSpace(req.EpisodeTitles[se]); v != "" {
					epTitle = v
				} else if v := strings.TrimSpace(req.EpisodeTitles[fmt.Sprintf("S%sE%s", seasonStr, epStr)]); v != "" {
					epTitle = v
				}
			}
			vars := map[string]string{
				"title":          title,
				"title_original": origTitle,
				"orig":           stem,
				"ext":            strings.TrimPrefix(ext, "."),
				"year":           year,
				"se":             se,
				"season":         seasonStr,
				"episode":        epStr,
				"quality":        quality,
				"part":           info.PartTag,
				"episode_name":   epTitle,
				"ep_title":       epTitle,
				"tmdbid":         tmdbStr,
			}
			rendered := strings.TrimSpace(RenderMagicTemplate(tpl, vars))
			if rendered == "" {
				rendered = stem
			}
			// Avoid duplicating extension when user template includes {ext} or .{ext}.
			if ext != "" && strings.Contains(strings.ToLower(tpl), "{ext}") {
				rawExt := strings.TrimPrefix(ext, ".")
				lowR := strings.ToLower(rendered)
				if strings.HasSuffix(lowR, strings.ToLower(ext)) {
					rendered = rendered[:len(rendered)-len(ext)]
				} else if rawExt != "" && strings.HasSuffix(lowR, strings.ToLower(rawExt)) {
					rendered = strings.TrimRight(rendered[:len(rendered)-len(rawExt)], ".")
				}
			}
			next = rendered + ext
		case "regex":
			if compiled != nil {
				rep := strings.TrimSpace(compiled.ReplaceAllString(stem, req.RegexRep))
				if rep == "" {
					rep = stem
				}
				next = rep + ext
			}
		case "seq":
			if skipSet[f.ID] {
				next = f.Name
			} else {
				n := seq
				seq += step
				next = fmt.Sprintf("%s%0*d%s%s", req.SeqPrefix, pad, n, req.SeqSuffix, ext)
			}
		}
		next = SanitizeFilenameText(next, "_", true, false)
		if next == "" {
			next = f.Name
		}
		dk := rowDirKey(f.Path)
		if skipSet[f.ID] {
			seen[dk+"\x00"+strings.ToLower(f.Name)]++
		} else {
			seen[dk+"\x00"+strings.ToLower(next)]++
		}
		rows = append(rows, RenamePreviewRow{ID: f.ID, Path: f.Path, OldName: f.Name, NewName: next})
	}
	for i := range rows {
		if skipSet[rows[i].ID] {
			continue
		}
		dk := rowDirKey(rows[i].Path)
		if seen[dk+"\x00"+strings.ToLower(rows[i].NewName)] > 1 {
			rows[i].Conflict = true
		}
	}
	return rows
}
