package sub

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

var (
	reRelNoiseTags = regexp.MustCompile(`(?i)(?:^|[\s._\-\(\[【（/+])(?:2160p|1080[pi]|720p|480p|4k|8k|uhd|hdr10\+?|hdr|dovi|dv|remux|bluray|blu-ray|bdrip|web[-_.]?dl|webrip|hdtv|x26[45]|h\.?26[45]|hevc|avc|10bit|8bit|aac|ac3|eac3|ddp\d*(?:\.\d)?|atmos|truehd|dts(?:-hd)?|flac|opus|中字|简中|繁中|双字|双语|简体|繁体|中英|中文|简繁|特效字幕|国语|粤语|国粤|官中|汉化|完整版|未删减|高码率?|杜比|资源|网盘|磁力|分享|合集)(?:$|[\s._\-\)\]】）/+])`)
	reGenericOnly  = regexp.MustCompile(`^(?:磁力下载|网盘资源|资源下载|立即下载|高清版|高清资源|种子文件|下载链接|在线观看|电影下载|剧集下载|电视剧下载|动漫下载|最新资源|百度网盘|夸克网盘|123网盘|123云盘|光鸭云盘|阿里网盘|阿里云盘|点击下载|免费下载|完整合集|资源分享|磁力链接)+$`)
	reRecNoise     = regexp.MustCompile(`(?:猜你喜欢|热播榜|相关推荐|大家都在看|热门推荐|排行榜|合集推荐|本周热播|点击查看更多)`)
	reEmojiPrefix  = regexp.MustCompile(`^[\p{So}\p{Sk}\x{2580}-\x{25FF}\x{FE0F}\s]+`)
	reCloudNoiseWM = regexp.MustCompile(`(?:库库光影|纯净分享|无水印|频道独家资源|已刮削|最优版本|纯净无广)`)
	reObfMidDot    = regexp.MustCompile(`([A-Za-z])·([A-Za-z])`)
	reRelHanSeg    = regexp.MustCompile(`[\p{Han}]+`)
	reRelASCIIWord = regexp.MustCompile(`[A-Za-z0-9]+`)
	reTrailingNum  = regexp.MustCompile(`^(.*?)[\s._\-]*(?:([2-9]|1[0-9])|([二三四五六七八九十])|第([一二三四五六七八九十\d]+)[部季辑])$`)
	reSequelAfter  = regexp.MustCompile(`^(?:([1-9]|1[0-9])(?:$|[^0-9a-z])|第([一二三四五六七八九十\d]+)[部季辑]|([一二三四五六七八九十])(?:$|[\s._\-\(\[【（]))`)
)

func isShortASCII(s string) bool {
	if s == "" {
		return false
	}
	rLen := 0
	for _, r := range s {
		if r > 0x7F {
			return false
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			rLen++
		}
	}
	return rLen > 0 && rLen <= 5
}

func parseCNDigitSimple(s string) int {
	switch strings.TrimSpace(s) {
	case "一", "1":
		return 1
	case "二", "两", "2":
		return 2
	case "三", "3":
		return 3
	case "四", "4":
		return 4
	case "五", "5":
		return 5
	case "六", "6":
		return 6
	case "七", "7":
		return 7
	case "八", "8":
		return 8
	case "九", "9":
		return 9
	case "十", "10":
		return 10
	default:
		if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil {
			return n
		}
		return 0
	}
}

func stripQueryNoise(raw string) (core string, year int, season int) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", 0, 0
	}
	if ys := extractTitleYears(s); len(ys) > 0 {
		year = ys[0]
	}
	if sh, ok := ExtractSeasonHintExplicit(s); ok {
		season = sh
	}
	// Iteratively strip trailing/embedded technical tags
	cleaned := reRelNoiseTags.ReplaceAllString(s, " ")
	cleaned = reTitleYearToken.ReplaceAllString(cleaned, " ")
	cleaned = reSeasonHint.ReplaceAllString(cleaned, " ")
	cleaned = strings.TrimSpace(strings.Trim(cleaned, "._-()[]【】（）/"))
	cleaned = strings.Join(strings.Fields(cleaned), " ")
	if cleaned == "" {
		return s, year, season
	}
	return cleaned, year, season
}

func isGenericEmptyTitle(title string) bool {
	s := strings.TrimSpace(title)
	if s == "" {
		return true
	}
	stripped := reRelNoiseTags.ReplaceAllString(s, "")
	stripped = reTitleYearToken.ReplaceAllString(stripped, "")
	stripped = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) {
			return -1
		}
		return r
	}, stripped))
	if stripped == "" {
		return true
	}
	return reGenericOnly.MatchString(stripped)
}

func buildQueryTargets(q SearchQuery) ([]string, int, int) {
	seen := make(map[string]bool)
	var targets []string
	add := func(raw string) {
		t := strings.TrimSpace(raw)
		if t == "" {
			return
		}
		key := strings.ToLower(normalizeMatchText(t))
		if key == "" || seen[key] {
			return
		}
		if len([]rune(key)) < 2 {
			return
		}
		seen[key] = true
		targets = append(targets, t)
	}
	qYear := q.Year
	qSeason := q.SeasonNum
	rawList := append([]string{q.Keyword}, q.Aliases...)
	for _, r := range rawList {
		trimmed := strings.TrimSpace(r)
		if trimmed == "" {
			continue
		}
		core, cy, cs := stripQueryNoise(trimmed)
		if qYear == 0 && cy > 0 {
			qYear = cy
		}
		if qSeason == 0 && cs > 0 {
			qSeason = cs
		}
		add(core)
		// Split mixed Chinese + English query (e.g. "沙丘 Dune"), ignoring pure sequel digits like "沙丘2"
		hanSegs := reRelHanSeg.FindAllString(core, -1)
		engSegs := reRelASCIIWord.FindAllString(core, -1)
		hasAlpha := false
		for _, es := range engSegs {
			for _, r := range es {
				if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
					hasAlpha = true
					break
				}
			}
			if hasAlpha {
				break
			}
		}
		if len(hanSegs) > 0 && hasAlpha {
			add(strings.Join(hanSegs, ""))
			if joinedEng := strings.Join(engSegs, " "); len([]rune(joinedEng)) >= 2 {
				add(joinedEng)
			}
		}
	}
	return targets, qYear, qSeason
}

func extractRelevanceTokens(s string) []string {
	seen := make(map[string]bool)
	var out []string
	add := func(tok string) {
		t := strings.ToLower(strings.TrimSpace(tok))
		if t == "" || seen[t] {
			return
		}
		seen[t] = true
		out = append(out, t)
	}
	for _, seg := range reRelHanSeg.FindAllString(s, -1) {
		rs := []rune(seg)
		if len(rs) <= 2 {
			if len(rs) >= 2 {
				add(seg)
			}
			continue
		}
		for i := 0; i < len(rs)-1; i++ {
			add(string(rs[i : i+2]))
		}
	}
	stopWords := map[string]bool{"the": true, "of": true, "and": true, "a": true, "an": true, "in": true, "to": true, "on": true}
	for _, w := range reRelASCIIWord.FindAllString(s, -1) {
		lw := strings.ToLower(w)
		if len(lw) < 2 || stopWords[lw] {
			continue
		}
		add(lw)
	}
	return out
}

func extractSequelNumberFromTarget(target string) (base string, num int) {
	t := strings.TrimSpace(target)
	if t == "" {
		return "", 0
	}
	m := reTrailingNum.FindStringSubmatch(t)
	if len(m) < 5 {
		return t, 0
	}
	basePart := strings.TrimSpace(m[1])
	if len([]rune(normalizeMatchText(basePart))) < 2 {
		return t, 0
	}
	if m[2] != "" {
		n, _ := strconv.Atoi(m[2])
		return basePart, n
	}
	if m[3] != "" {
		return basePart, parseCNDigitSimple(m[3])
	}
	if m[4] != "" {
		return basePart, parseCNDigitSimple(m[4])
	}
	return t, 0
}

func hasConflictingSequel(title, target string) bool {
	base, targetNum := extractSequelNumberFromTarget(target)
	if targetNum <= 0 || base == "" {
		return false
	}
	rawLow := strings.ToLower(strings.TrimSpace(title))
	baseLow := strings.ToLower(strings.TrimSpace(base))
	idx := strings.Index(rawLow, baseLow)
	if idx < 0 {
		return false
	}
	rest := strings.TrimLeft(rawLow[idx+len(baseLow):], " \t._-()[]【】（）:：")
	if rest == "" {
		return false
	}
	// Match explicit trailing sequel number right after the base title
	if reTitleYearPrefix.MatchString(rest) || reTitleTechPrefix.MatchString(rest) {
		return false
	}
	if m := reSequelAfter.FindStringSubmatch(rest); len(m) >= 4 {
		found := 0
		if m[1] != "" {
			found, _ = strconv.Atoi(m[1])
		} else if m[2] != "" {
			found = parseCNDigitSimple(m[2])
		} else if m[3] != "" {
			found = parseCNDigitSimple(m[3])
		}
		if found > 0 && found != targetNum {
			return true
		}
	}
	return false
}

// stripCloudDecorations removes emoji banners, sharing-channel watermarks, and ASCII anti-censorship middle dots.
func stripCloudDecorations(raw string) string {
	s := reEmojiPrefix.ReplaceAllString(strings.TrimSpace(raw), "")
	s = reCloudNoiseWM.ReplaceAllString(s, " ")
	s = reObfMidDot.ReplaceAllString(s, "$1$2")
	return strings.TrimSpace(s)
}

// ComputeTitleRelevance estimates [0..1] title relevance between a search query and a candidate title.
func ComputeTitleRelevance(q SearchQuery, title string) (float64, bool) {
	cleanedTitle := stripCloudDecorations(title)
	if IsJunkMediaName(cleanedTitle) || isGenericEmptyTitle(cleanedTitle) {
		return 0, false
	}
	title = cleanedTitle
	targets, qYear, qSeason := buildQueryTargets(q)
	if len(targets) == 0 {
		return 0.5, true
	}

	normTitle := strings.ToLower(normalizeMatchText(title))
	bestRel := 0.0
	matched := false
	matchedTarget := ""

	for _, tg := range targets {
		normTg := strings.ToLower(normalizeMatchText(tg))
		if normTg == "" {
			continue
		}
		if isShortASCII(tg) {
			if matchTitleBoundary(title, tg) {
				rel := 0.90
				if idx := strings.Index(normTitle, normTg); idx >= 0 && len([]rune(normTitle[:idx])) <= 6 {
					rel = 1.0
				}
				if rel > bestRel {
					bestRel = rel
					matched = true
					matchedTarget = tg
				}
			}
			continue
		}
		if idx := strings.Index(normTitle, normTg); idx >= 0 {
			rel := 0.90
			if len([]rune(normTitle[:idx])) <= 6 {
				rel = 1.0
			}
			if rel > bestRel {
				bestRel = rel
				matched = true
				matchedTarget = tg
			}
			continue
		}
		toks := extractRelevanceTokens(tg)
		if len(toks) == 0 {
			continue
		}
		hits := 0
		for _, tok := range toks {
			if isShortASCII(tok) {
				if matchTitleBoundary(title, tok) {
					hits++
				}
			} else if strings.Contains(normTitle, tok) {
				hits++
			}
		}
		cov := float64(hits) / float64(len(toks))
		if cov >= 0.60 {
			rel := 0.50 + 0.35*cov
			if rel > bestRel {
				bestRel = rel
				matched = true
				matchedTarget = tg
			}
		}
	}

	if !matched {
		// Check sequel conflict when query had e.g. "沙丘2" and title only had "沙丘3"
		for _, tg := range targets {
			if hasConflictingSequel(title, tg) {
				return 0.20, false
			}
		}
		return 0.15, false
	}

	// Conflicting explicit sequel number check (e.g. searching "沙丘2" vs candidate "沙丘3")
	for _, tg := range targets {
		if hasConflictingSequel(title, tg) {
			return 0.20, false
		}
	}

	// Year consistency guard
	if qYear > 0 {
		years := extractTitleYears(title)
		if len(years) > 0 {
			okYear := false
			for _, y := range years {
				diff := y - qYear
				if diff < 0 {
					diff = -diff
				}
				if diff <= 1 {
					okYear = true
					break
				}
			}
			if !okYear {
				return 0.25, false
			}
		}
	}

	// Season consistency guard (multi-season collections covering qSeason pass).
	if qSeason > 0 {
		if ok, hasS := SeasonCovers(title, qSeason); hasS && !ok {
			return 0.30, false
		}
	}

	// Long recommendation/aggregation title noise penalty
	tRunes := len([]rune(strings.TrimSpace(title)))
	qRunes := len([]rune(normalizeMatchText(matchedTarget)))
	if tRunes > 80 && qRunes > 0 && float64(qRunes)/float64(tRunes) < 0.08 && reRecNoise.MatchString(title) {
		bestRel -= 0.30
	}

	if bestRel < 0 {
		bestRel = 0
	} else if bestRel > 1 {
		bestRel = 1
	}
	if bestRel < 0.45 {
		return bestRel, false
	}
	return bestRel, true
}

func isMultiSourceCandidate(c Candidate) bool {
	if c.RawMeta == nil {
		return false
	}
	if origins, ok := c.RawMeta["origins"].([]string); ok && len(origins) >= 2 {
		return true
	}
	if origins, ok := c.RawMeta["origins"].([]any); ok && len(origins) >= 2 {
		return true
	}
	if src, ok := c.RawMeta["activitySource"].(string); ok && src == "multi_source" {
		return true
	}
	return false
}

// FilterAndScoreSearchCandidates enforces secondary relevance filtering, computes unified
// delivery Score, removes low-score / tail-noise candidates, and sorts deterministically.
func FilterAndScoreSearchCandidates(q SearchQuery, cands []Candidate) ([]Candidate, int) {
	if len(cands) == 0 {
		return []Candidate{}, 0
	}
	kept := make([]Candidate, 0, len(cands))
	filteredOut := 0
	maxScore := 0.0

	for _, c := range cands {
		rel, matched := ComputeTitleRelevance(q, c.Title)
		if !matched || rel < 0.45 {
			filteredOut++
			continue
		}
		if c.QualityRank == 0 && !reQuality4K.MatchString(c.Title) {
			c.QualityRank = DetectQualityRank(c.Title)
		}
		if c.ActivityLabel == "" {
			if c.Kind == "rapid" {
				c.ActivityLabel = "秒传直落盘"
			} else {
				c.ActivityLabel = ActivityLabel(c.Seeds)
			}
		}

		channelBonus := 8.0
		switch {
		case c.Origin == "old_share":
			channelBonus = 26.0
		case c.Kind == "rapid":
			channelBonus = 24.0
		case c.Kind == "share_123" || c.Kind == "share_guangya":
			channelBonus = 18.0
		}

		qualityBonus := 2.0
		switch c.QualityRank {
		case 0:
			qualityBonus = 16.0
		case 1:
			qualityBonus = 12.0
		case 2:
			qualityBonus = 6.0
		}

		zhBonus := 0.0
		if c.HasChineseSub {
			zhBonus = 8.0
		}

		activityBonus := 0.0
		if c.Kind == "magnet" {
			switch {
			case c.Seeds >= 100:
				activityBonus = 12.0
			case c.Seeds >= 20:
				activityBonus = 9.0
			case c.Seeds >= 5:
				activityBonus = 6.0
			case c.Seeds >= 1:
				activityBonus = 3.0
			case c.Seeds == 0:
				activityBonus = -10.0
			default:
				if isMultiSourceCandidate(c) {
					activityBonus = 2.0
				}
			}
		}

		c.Confidence = rel
		c.Score = rel*60.0 + channelBonus + qualityBonus + zhBonus + activityBonus
		if c.Score < 35.0 {
			filteredOut++
			continue
		}
		if locked, pts := CandidateLockedPoints(c); locked {
			penalty := 18.0 + float64(min(pts, 20))*0.5
			if c.Score-penalty < 35.0 {
				c.Score = 35.0
			} else {
				c.Score -= penalty
			}
		} else if c.Score > maxScore {
			maxScore = c.Score
		}
		kept = append(kept, c)
	}

	// Dynamic tail-noise cutoff when strong free hits exist (never drop relevant locked point backups).
	if maxScore >= 75.0 && len(kept) > 1 {
		final := make([]Candidate, 0, len(kept))
		floor := maxScore * 0.42
		for _, c := range kept {
			if locked, _ := CandidateLockedPoints(c); !locked && c.Score < floor && c.Confidence < 0.65 {
				filteredOut++
				continue
			}
			final = append(final, c)
		}
		kept = final
	}

	sort.SliceStable(kept, func(i, j int) bool {
		li, pi := CandidateLockedPoints(kept[i])
		lj, pj := CandidateLockedPoints(kept[j])
		if li != lj {
			return !li
		}
		if kept[i].Score != kept[j].Score {
			return kept[i].Score > kept[j].Score
		}
		if li && lj && pi != pj {
			return pi < pj
		}
		if kept[i].Confidence != kept[j].Confidence {
			return kept[i].Confidence > kept[j].Confidence
		}
		if kept[i].QualityRank != kept[j].QualityRank {
			return kept[i].QualityRank < kept[j].QualityRank
		}
		if kept[i].HasChineseSub != kept[j].HasChineseSub {
			return kept[i].HasChineseSub
		}
		return kept[i].Seeds > kept[j].Seeds
	})
	return kept, filteredOut
}
