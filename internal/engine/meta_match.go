package engine

import (
	"math"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// ExplicitIDs holds external database IDs parsed directly from folder/file tags.
type ExplicitIDs struct {
	TMDBID    int
	IMDBID    string
	TVDBID    string
	BangumiID int
}

var (
	reExplicitTMDB    = regexp.MustCompile(`(?i)[\[{【(]tmdb(?:id)?[=_\-\s:]+(\d+)[\]}】)]`)
	reExplicitIMDB    = regexp.MustCompile(`(?i)[\[{【(]imdb(?:id)?[=_\-\s:]+(tt\d{6,10})[\]}】)]`)
	reExplicitTVDB    = regexp.MustCompile(`(?i)[\[{【(]tvdb(?:id)?[=_\-\s:]+(\d+)[\]}】)]`)
	reExplicitBangumi = regexp.MustCompile(`(?i)[\[{【(](?:bangumi|bgm)(?:id)?[=_\-\s:]+(\d+)[\]}】)]`)
	reBareIMDB        = regexp.MustCompile(`(?i)\b(tt\d{7,9})\b`)

	reSeasonDirNum     = regexp.MustCompile(`(?i)^(?:season|s|第)\s*0*(\d{1,4})\s*(?:季|部)?$`)
	reReleaseDirSeason = regexp.MustCompile(`(?i)(?:^|[\s._\-\(\[【])S0*(\d{1,2})(?:$|[\s._\-\)\]】])`)
	reVersionGroupDir  = regexp.MustCompile(`(?i)^(?:国配|粤配|国粤|双语|原盘|蓝光|蓝光\s*remux|dvd[-_\s]*remux|remux|dv双语|dv|hdr|sdr|4k|2160p|1080p|720p|普通版.*)$`)
	reSeasonDirChinese = regexp.MustCompile(`^第\s*([零一二三四五六七八九十]+)\s*[季部]$`)
	reSeasonDirSpecial = regexp.MustCompile(`(?i)^(?:specials?|sps?|ova|oad|特典|特别篇|特別篇|番外)$`)
	reHasExplicitSE    = regexp.MustCompile(`(?i)(?:S\d{1,4}E\d{1,4}|(?:^|[\s._\-\(\[])\d{1,2}x\d{2,4})`)
	reSeasonDirRoman   = regexp.MustCompile(`(?i)^(?:part\s*)?(iv|iii|ii|i|4th|3rd|2nd|1st)$`)
	reExcludedMetaDir  = regexp.MustCompile(`(?i)^(?:\.trickplay|@eadir|extras?|featurettes?|bonus|menu|pv|cm|ncop|nced|trailers?|samples?|花絮|预告片?)$`)
	reGenericEpTitle   = regexp.MustCompile(`(?i)^(?:第\s*\d+\s*[集话話期]|(?:episode|ep|e|s\d+e)?\s*\d+|#\d+)$`)
	rePureSEFileTitle  = regexp.MustCompile(`(?i)^(?:s\d{1,4}\s*e\d{1,4}(?:[-_]?e?\d{1,4})?|\d{1,2}x\d{2,4}|e[p]?\s*\d{1,4}|第\s*\d+\s*[集话話期])$`)
	reJunkPlot         = regexp.MustCompile(`暂无.{0,10}简介|尚无简介|帮助我们完善|暂无剧情|暂无介绍`)
	reChsTitleSplit    = regexp.MustCompile(`[\p{Han}]`)
	reEngTitleSeg      = regexp.MustCompile(`[A-Za-z]`)
	reNormStrip        = regexp.MustCompile(`[\p{P}\p{S}]+`)
	reMultiWS          = regexp.MustCompile(`\s+`)
)

// ExtractExplicitIDs scans full relative path & filename for explicit TMDB/IMDb/Bangumi ID tags.
func ExtractExplicitIDs(fullPath string) ExplicitIDs {
	var ids ExplicitIDs
	if m := reExplicitTMDB.FindStringSubmatch(fullPath); len(m) == 2 {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
			ids.TMDBID = n
		}
	}
	if m := reExplicitIMDB.FindStringSubmatch(fullPath); len(m) == 2 {
		ids.IMDBID = strings.ToLower(m[1])
	} else if m := reBareIMDB.FindStringSubmatch(fullPath); len(m) == 2 {
		ids.IMDBID = strings.ToLower(m[1])
	}
	if m := reExplicitTVDB.FindStringSubmatch(fullPath); len(m) == 2 {
		ids.TVDBID = m[1]
	}
	if m := reExplicitBangumi.FindStringSubmatch(fullPath); len(m) == 2 {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
			ids.BangumiID = n
		}
	}
	return ids
}

// ParseSeasonDirName recognizes Season 01 / 第1季 / 第一季 / Specials / SPs / Roman IV (fixing MetaShark's IV=3 bug).
func ParseSeasonDirName(dirName string) (seasonNum int, ok bool) {
	name := strings.TrimSpace(dirName)
	if name == "" {
		return 0, false
	}
	if reSeasonDirSpecial.MatchString(name) {
		return 0, true
	}
	if m := reSeasonDirNum.FindStringSubmatch(name); len(m) == 2 {
		if n, err := strconv.Atoi(m[1]); err == nil && ((n >= 0 && n <= 99) || (n >= 1900 && n <= 2099)) {
			return n, true
		}
	}
	if m := reSeasonDirChinese.FindStringSubmatch(name); len(m) == 2 {
		if n := chineseNumToInt(m[1]); n > 0 {
			return n, true
		}
	}
	if m := reSeasonDirRoman.FindStringSubmatch(name); len(m) == 2 {
		switch strings.ToLower(m[1]) {
		case "i", "1st":
			return 1, true
		case "ii", "2nd":
			return 2, true
		case "iii", "3rd":
			return 3, true
		case "iv", "4th":
			return 4, true
		}
	}
	return 0, false
}

// ExtractSeasonFromReleaseDir pulls season number from release-group season folders (e.g. "D.P.S02.2160p.NF.WEB-DL").
func ExtractSeasonFromReleaseDir(dirName string) (int, bool) {
	name := strings.TrimSpace(dirName)
	if name == "" {
		return 0, false
	}
	if n, ok := ParseSeasonDirName(name); ok {
		return n, true
	}
	// Require a release-style token alongside Sxx to avoid treating show titles like "Show S2" as pure group dirs unnecessarily.
	if strings.ContainsAny(name, "._-") && reReleaseDirSeason.MatchString(name) {
		if m := reReleaseDirSeason.FindStringSubmatch(name); len(m) == 2 {
			if n, err := strconv.Atoi(m[1]); err == nil && n >= 0 && n <= 99 {
				return n, true
			}
		}
	}
	return 0, false
}

// IsVersionGroupDir reports whether dirName is a quality/audio grouping subfolder (e.g. "国配", "蓝光REMUX", "DV双语").
func IsVersionGroupDir(dirName string) bool {
	return reVersionGroupDir.MatchString(strings.TrimSpace(dirName))
}

func chineseNumToInt(s string) int {
	digits := map[rune]int{'零': 0, '一': 1, '二': 2, '两': 2, '三': 3, '四': 4, '五': 5, '六': 6, '七': 7, '八': 8, '九': 9}
	rs := []rune(strings.TrimSpace(s))
	if len(rs) == 0 {
		return 0
	}
	if len(rs) == 1 {
		if rs[0] == '十' {
			return 10
		}
		if rs[0] == '百' {
			return 100
		}
		return digits[rs[0]]
	}
	total := 0
	cur := 0
	for _, r := range rs {
		switch r {
		case '百':
			if cur == 0 {
				cur = 1
			}
			total += cur * 100
			cur = 0
		case '十':
			if cur == 0 {
				cur = 1
			}
			total += cur * 10
			cur = 0
		case '零':
			cur = 0
		default:
			if d, ok := digits[r]; ok {
				cur = d
			} else {
				return 0
			}
		}
	}
	return total + cur
}

// IsExcludedMetaDir reports whether a directory segment should be skipped from scraping.
func IsExcludedMetaDir(dirName string) bool {
	return reExcludedMetaDir.MatchString(strings.TrimSpace(dirName))
}

// MediaPathContext holds title/year/season/episode/IDs resolved from both file name and parent directory context.
type MediaPathContext struct {
	Skip         bool
	IsBDMV       bool
	IsEpisode    bool
	Title        string
	ChsTitle     string
	EngTitle     string
	Year         string
	Season       int
	Episode      int
	EpisodeEnd   int
	HasSeasonDir bool
	ShowRootRel  string // relative directory path for tvshow.nfo (empty if flat root)
	SeasonDirRel string // relative directory path for season.nfo (empty if no season dir)
	FileDirRel   string
	RawRelPath   string
	IDs          ExplicitIDs
}

// AnalyzeMediaPath resolves full context for a video or .strm relative path (relative to task root).
func AnalyzeMediaPath(relPath string) MediaPathContext {
	clean := strings.TrimPrefix(path.Clean("/"+strings.ReplaceAll(relPath, "\\", "/")), "/")
	fileName := path.Base(clean)
	fileDir := path.Dir(clean)
	if fileDir == "." {
		fileDir = ""
	}
	var dirSegs []string
	if fileDir != "" {
		dirSegs = strings.Split(fileDir, "/")
	}
	for _, seg := range dirSegs {
		if IsExcludedMetaDir(seg) {
			return MediaPathContext{Skip: true, FileDirRel: fileDir}
		}
		if strings.EqualFold(seg, "BDMV") || strings.EqualFold(seg, "STREAM") {
			// Skip internal BDMV stream files; BDMV root handled by STRM merge or folder level.
			return MediaPathContext{Skip: true, IsBDMV: true, FileDirRel: fileDir}
		}
	}

	ctx := MediaPathContext{
		FileDirRel: fileDir,
		RawRelPath: relPath,
		IDs:        ExtractExplicitIDs(clean),
	}

	cleanName := normalizeMediaFilenameForParse(fileName)
	parsed := ParseMediaInfoFull(cleanName)
	fTitle, fYear, fSeason, fEp := parsed.Title, parsed.Year, parsed.Season, parsed.Episode
	hasExplicitSE := parsed.HasExplicitSeason || reHasExplicitSE.MatchString(cleanName)
	if !hasExplicitSE && fSeason == 0 {
		fSeason = 1
	}

	// Detect season directory (innermost parent matching Season 01 / 第1季 / Specials).
	seasonIdx := -1
	if len(dirSegs) > 0 {
		if sNum, ok := ParseSeasonDirName(dirSegs[len(dirSegs)-1]); ok {
			seasonIdx = len(dirSegs) - 1
			ctx.HasSeasonDir = true
			ctx.Season = sNum
			ctx.SeasonDirRel = strings.Join(dirSegs, "/")
			if seasonIdx > 0 {
				ctx.ShowRootRel = strings.Join(dirSegs[:seasonIdx], "/")
			}
		}
	}

	// Detect episode if file name has episode marker, special marker, dated variety episode under a show folder,
	// OR sits under a Season folder with numeric stem.
	if fEp > 0 {
		ctx.IsEpisode = true
		ctx.Episode = fEp
		if parsed.EpisodeEnd > fEp {
			ctx.EpisodeEnd = parsed.EpisodeEnd
		}
		if ctx.HasSeasonDir {
			// Keep file's explicit SxxEyy (including S00!) if present; otherwise trust season dir.
			if hasExplicitSE {
				ctx.Season = fSeason
			}
		} else {
			ctx.Season = fSeason
		}
	} else if parsed.IsSpecial {
		ctx.IsEpisode = true
		ctx.Season = 0
	} else if ctx.HasSeasonDir {
		stem, _ := StripMediaCompoundExt(cleanName)
		for _, cand := range []string{strings.TrimSpace(parsed.Title), strings.TrimSpace(stem)} {
			if n, err := strconv.Atoi(cand); err == nil && n > 0 && n < 2000 && !isYearOrResolutionNum(n) {
				ctx.IsEpisode = true
				ctx.Episode = n
				break
			}
		}
		if !ctx.IsEpisode && parsed.AirDate != "" {
			ctx.IsEpisode = true
		}
	}

	// If episode sits directly under ShowName/ (no Season dir), ShowRootRel = fileDir.
	if ctx.IsEpisode && !ctx.HasSeasonDir && fileDir != "" {
		ctx.ShowRootRel = fileDir
	}

	// Pull fallback title/year from parent folder (skipping season folder).
	parentSeg := ""
	if seasonIdx > 0 {
		parentSeg = dirSegs[seasonIdx-1]
	} else if seasonIdx < 0 && len(dirSegs) > 0 {
		parentSeg = dirSegs[len(dirSegs)-1]
	}
	var pTitle, pYear string
	if parentSeg != "" {
		// Clean explicit ID tags from parent folder before parsing title/year.
		cleanParent := reExplicitTMDB.ReplaceAllString(parentSeg, "")
		cleanParent = reExplicitIMDB.ReplaceAllString(cleanParent, "")
		cleanParent = reExplicitTVDB.ReplaceAllString(cleanParent, "")
		cleanParent = reExplicitBangumi.ReplaceAllString(cleanParent, "")
		pTitle, pYear, _, _, _ = ParseMediaInfo(strings.TrimSpace(cleanParent) + ".mkv")
	}

	fTitleClean := strings.TrimSpace(reExplicitTMDB.ReplaceAllString(fTitle, ""))
	fTitleClean = strings.TrimSpace(reExplicitIMDB.ReplaceAllString(fTitleClean, ""))
	fTitleClean = strings.TrimSpace(reExplicitTVDB.ReplaceAllString(fTitleClean, ""))
	fTitleClean = strings.TrimSpace(reExplicitBangumi.ReplaceAllString(fTitleClean, ""))
	_, isPureDigits := parseIntSafe(fTitleClean)

	parentIsGeneric := isGenericMediaCategoryDir(pTitle)
	// Prefer parent folder title when file name is just "01", "S01E01", "EP01", or empty (never overwrite numeric movie titles with generic folders).
	if ctx.IsEpisode && (fTitleClean == "" || isPureDigits || rePureSEFileTitle.MatchString(fTitleClean)) && pTitle != "" && !parentIsGeneric {
		ctx.Title = pTitle
	} else if !ctx.IsEpisode && fTitleClean == "" && pTitle != "" && !parentIsGeneric {
		ctx.Title = pTitle
	} else if fTitleClean != "" {
		ctx.Title = fTitleClean
	} else if !parentIsGeneric {
		ctx.Title = pTitle
	}
	if ctx.Title == "" && !parentIsGeneric {
		ctx.Title = pTitle
	}

	if fYear != "" {
		ctx.Year = fYear
	} else {
		ctx.Year = pYear
	}
	ctx.ChsTitle, ctx.EngTitle = SplitChsEngTitles(ctx.Title)
	return ctx
}

func parseIntSafe(s string) (int, bool) {
	if s == "" {
		return 0, false
	}
	n, err := strconv.Atoi(strings.TrimSpace(s))
	return n, err == nil
}

// SplitChsEngTitles extracts Chinese and English title variants from a mixed title string
// (supporting Chinese->English, English->Chinese, parenthesized aliases, '/' or '-' separators,
// and digit-leading English titles such as "三体 3 Body Problem").
func SplitChsEngTitles(raw string) (chs, eng string) {
	t := strings.TrimSpace(raw)
	if t == "" {
		return "", ""
	}
	hasChs := reChsTitleSplit.MatchString(t)
	hasEng := reEngTitleSeg.MatchString(t)
	if hasChs && !hasEng {
		return t, ""
	}
	if !hasChs && hasEng {
		return "", t
	}
	if !hasChs && !hasEng {
		return t, t
	}
	classifyPair := func(a, b string) (string, string, bool) {
		a = strings.TrimSpace(a)
		b = strings.TrimSpace(b)
		if a == "" || b == "" {
			return "", "", false
		}
		aChs, aEng := reChsTitleSplit.MatchString(a), reEngTitleSeg.MatchString(a)
		bChs, bEng := reChsTitleSplit.MatchString(b), reEngTitleSeg.MatchString(b)
		if aChs && !bChs && bEng && len(b) >= 2 {
			return a, b, true
		}
		if bChs && !aChs && aEng && len(a) >= 2 {
			return b, a, true
		}
		return "", "", false
	}

	// 1. Trailing parentheses e.g. "沙丘 (Dune)" or "Dune（沙丘）"
	if strings.HasSuffix(t, ")") || strings.HasSuffix(t, "）") {
		openIdx := strings.LastIndexAny(t, "(（")
		if openIdx > 0 {
			inner := t[openIdx+1 : len(t)-1]
			if strings.HasSuffix(t, "）") {
				inner = t[openIdx+len("(") : len(t)-len("）")]
				if t[openIdx:openIdx+1] != "(" {
					inner = t[openIdx+len("（") : len(t)-len("）")]
				}
			} else if strings.HasPrefix(t[openIdx:], "（") {
				inner = t[openIdx+len("（") : len(t)-1]
			}
			outer := t[:openIdx]
			if c, e, ok := classifyPair(outer, inner); ok {
				return c, e
			}
		}
	}

	// 2. Explicit '/' or '-' separators e.g. "沙丘/Dune", "沙丘 - Dune"
	for _, sep := range []string{"/", " - ", "-"} {
		if idx := strings.Index(t, sep); idx > 0 {
			left, right := t[:idx], t[idx+len(sep):]
			if c, e, ok := classifyPair(left, right); ok {
				return c, e
			}
		}
	}

	// 3. Space/dot/underscore boundary: Chinese -> English (allows digit-leading English like "3 Body Problem")
	rs := []rune(t)
	for i := 1; i < len(rs); i++ {
		if (rs[i-1] == ' ' || rs[i-1] == '.' || rs[i-1] == '_') && rs[i] < 128 && (unicode.IsLetter(rs[i]) || unicode.IsDigit(rs[i])) {
			left := strings.TrimSpace(string(rs[:i]))
			right := strings.TrimSpace(string(rs[i:]))
			if c, e, ok := classifyPair(left, right); ok {
				return c, e
			}
		}
	}

	// 4. English -> Chinese boundary e.g. "Dune 沙丘" or "Frieren 葬送的芙莉莲"
	for i := 1; i < len(rs); i++ {
		if unicode.Is(unicode.Han, rs[i]) && (rs[i-1] == ' ' || rs[i-1] == '.' || rs[i-1] == '_' || (rs[i-1] < 128 && (unicode.IsLetter(rs[i-1]) || unicode.IsDigit(rs[i-1])))) {
			left := strings.TrimSpace(string(rs[:i]))
			right := strings.TrimSpace(string(rs[i:]))
			if c, e, ok := classifyPair(left, right); ok {
				return c, e
			}
		}
	}
	return t, ""
}

func normalizeCompareTitle(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = reNormStrip.ReplaceAllString(s, " ")
	s = reMultiWS.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}

// JaroWinkler computes rune-safe Jaro-Winkler similarity strictly in [0, 1] for Chinese & Latin titles.
func JaroWinkler(a, b string) float64 {
	s1 := []rune(normalizeCompareTitle(a))
	s2 := []rune(normalizeCompareTitle(b))
	if len(s1) == 0 && len(s2) == 0 {
		return 1.0
	}
	if len(s1) == 0 || len(s2) == 0 {
		return 0.0
	}
	if string(s1) == string(s2) {
		return 1.0
	}
	maxLen := len(s1)
	if len(s2) > maxLen {
		maxLen = len(s2)
	}
	matchDist := maxLen/2 - 1
	if matchDist < 0 {
		matchDist = 0
	}
	s1Match := make([]bool, len(s1))
	s2Match := make([]bool, len(s2))
	matches := 0
	for i := 0; i < len(s1); i++ {
		start := i - matchDist
		if start < 0 {
			start = 0
		}
		end := i + matchDist + 1
		if end > len(s2) {
			end = len(s2)
		}
		for j := start; j < end; j++ {
			if s2Match[j] || s1[i] != s2[j] {
				continue
			}
			s1Match[i] = true
			s2Match[j] = true
			matches++
			break
		}
	}
	if matches == 0 {
		return 0.0
	}
	transpositions := 0
	k := 0
	for i := 0; i < len(s1); i++ {
		if !s1Match[i] {
			continue
		}
		for !s2Match[k] {
			k++
		}
		if s1[i] != s2[k] {
			transpositions++
		}
		k++
	}
	m := float64(matches)
	jaro := (m/float64(len(s1)) + m/float64(len(s2)) + (m-float64(transpositions)/2.0)/m) / 3.0
	prefix := 0
	maxPrefix := 4
	if len(s1) < maxPrefix {
		maxPrefix = len(s1)
	}
	if len(s2) < maxPrefix {
		maxPrefix = len(s2)
	}
	for i := 0; i < maxPrefix && s1[i] == s2[i]; i++ {
		prefix++
	}
	p := math.Min(0.1, 1.0/float64(maxLen))
	return jaro + float64(prefix)*p*(1.0-jaro)
}

func bestTitleSimilarity(cand MediaIdentifyResult, chs, eng string) (sim float64, exact bool) {
	queries := []string{chs, eng}
	names := []string{cand.Title, cand.OriginalTitle}
	for _, q := range queries {
		nq := normalizeCompareTitle(q)
		if nq == "" {
			continue
		}
		for _, n := range names {
			nn := normalizeCompareTitle(n)
			if nn == "" {
				continue
			}
			if nq == nn {
				return 1.0, true
			}
			if sc := JaroWinkler(nq, nn); sc > sim {
				sim = sc
			}
		}
	}
	return sim, false
}

// SelectBestCandidate ranks search candidates using tiered deterministic matching (MetaShark + kodi-metadata-tmdb-cli).
func SelectBestCandidate(cands []MediaIdentifyResult, chsTitle, engTitle, year string) (MediaIdentifyResult, bool) {
	if len(cands) == 0 {
		return MediaIdentifyResult{}, false
	}
	qYear, hasQYear := parseIntSafe(year)

	type scored struct {
		cand   MediaIdentifyResult
		tier   int // lower is better (1..4)
		score  float64
		sim    float64
		exact  bool
		origIx int
	}
	hasQuery := strings.TrimSpace(chsTitle) != "" || strings.TrimSpace(engTitle) != ""
	ranked := make([]scored, 0, len(cands))
	for i, c := range cands {
		sim, exact := bestTitleSimilarity(c, chsTitle, engTitle)
		// Drop low-relevance candidates before tiering so an unrelated same-year title can never displace a valid match.
		if hasQuery && !exact && sim < 0.55 {
			continue
		}
		cYear, hasCYear := parseIntSafe(c.Year)
		yDiff := 999
		if hasQYear && hasCYear {
			yDiff = cYear - qYear
			if yDiff < 0 {
				yDiff = -yDiff
			}
		}
		tier := 5
		if exact && yDiff == 0 {
			tier = 1
		} else if exact && yDiff <= 1 {
			tier = 2
		} else if exact {
			tier = 3
		} else if hasQYear && yDiff == 0 && sim >= 0.75 {
			tier = 4
		}
		rankW := math.Max(0, 1.0-float64(i)*0.12)
		vote := 0.0
		if v, err := strconv.ParseFloat(c.Rating, 64); err == nil && v > 0 {
			vote = math.Min(v/10.0, 1.0)
		}
		yBonus := 0.0
		if hasQYear && hasCYear {
			switch {
			case yDiff == 0:
				yBonus = 0.25
			case yDiff == 1:
				yBonus = 0.12
			case yDiff <= 2:
				yBonus = 0.05
			default:
				yBonus = -0.25
			}
		}
		score := 0.65*sim + 0.20*rankW + 0.15*vote + yBonus
		ranked = append(ranked, scored{cand: c, tier: tier, score: score, sim: sim, exact: exact, origIx: i})
	}
	if len(ranked) == 0 {
		return MediaIdentifyResult{}, false
	}
	best := ranked[0]
	for _, cur := range ranked[1:] {
		if cur.tier < best.tier || (cur.tier == best.tier && cur.score > best.score) {
			best = cur
		}
	}
	return best.cand, true
}

// NeedsChineseLocalization detects English or Japanese (kana >= 5%) text requiring Chinese translation.
func NeedsChineseLocalization(s string) bool {
	t := strings.TrimSpace(s)
	if t == "" {
		return false
	}
	total, han, kana := 0, 0, 0
	for _, r := range t {
		if unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsDigit(r) {
			continue
		}
		total++
		if unicode.Is(unicode.Han, r) {
			han++
		} else if unicode.In(r, unicode.Hiragana, unicode.Katakana) {
			kana++
		}
	}
	if total == 0 {
		return false
	}
	if float64(kana)/float64(total) >= 0.05 {
		return true
	}
	return float64(han)/float64(total) < 0.10
}

// IsGenericEpisodeTitle reports whether an episode title is a placeholder ("第 1 集", "Episode 1", etc.).
func IsGenericEpisodeTitle(title, videoStem string) bool {
	t := strings.TrimSpace(title)
	if t == "" {
		return true
	}
	if videoStem != "" && strings.EqualFold(t, strings.TrimSpace(videoStem)) {
		return true
	}
	return reGenericEpTitle.MatchString(t)
}

// IsUsefulPlot filters empty or placeholder summaries.
func IsUsefulPlot(plot string) bool {
	t := strings.TrimSpace(plot)
	if len([]rune(t)) < 6 {
		return false
	}
	return !reJunkPlot.MatchString(t)
}
