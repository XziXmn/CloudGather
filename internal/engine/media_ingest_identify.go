package engine

import (
	"context"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

// IngestIdentifyHints provides all clues available before organizing/renaming a landed work.
type IngestIdentifyHints struct {
	TitleHint         string
	FolderName        string
	VideoRelPaths     []string
	ExplicitMediaType string // movie | tv | anime | variety | adult
	ExplicitTMDBID    int
	ExplicitSeason    int
}

// IngestIdentity is the canonical classification & metadata identity resolved before moving files.
type IngestIdentity struct {
	Identified     bool
	Category       string // movie | tv | anime | variety | adult
	MediaType      string // movie | tv
	CanonicalTitle string
	OriginalTitle  string
	Year           string
	TMDBID         int
	BangumiID      int
	SeasonHint     int
	SeasonEpisodes map[int]RichEpisodeMeta
	Provider       string
	Note           string
}

var (
	reIngestSeasonCN     = regexp.MustCompile(`(?i)\s*(?:第\s*([零一二三四五六七八九十两\d]+)\s*[季部]|Season\s*0*(\d{1,2})|S0*(\d{1,2}))\s*$`)
	reIngestTrailDigit   = regexp.MustCompile(`^([\p{Han}A-Za-z·:：\s]{2,}?)\s*([2-9]|[1-9]\d)$`)
	reIngestHintBook     = regexp.MustCompile(`《([^》]{1,80})》`)
	reIngestHintYearPar  = regexp.MustCompile(`[（(\[【]\s*((?:19|20)\d{2})\s*[）)\]】]`)
	reIngestHintYearAny  = regexp.MustCompile(`(?:^|[^0-9])((?:19|20)\d{2})(?:$|[^0-9])`)
	reIngestHintBrackets = regexp.MustCompile(`【[^】]*】`)
	reIngestNoiseTail    = regexp.MustCompile(`(?i)\s*(?:4k|2160p|1080[pi]|720p|60fps|120fps|web-?dl|webrip|remux|hdr\d*\+?|sdr|dv|hevc|h\.?26[45]|aac|ddp|atmos|中字|简中|繁中|国语|粤语|双语|双字|内嵌|内封|外挂|无水印|超高清|高码|附前\d+季|更新?至.*|更至.*|全\d+[集期话]).*$`)
	reIngestAdultHint    = regexp.MustCompile(`(?i)\b(?:jav|fc2|ppv|uncensored|censored|1pondo|caribbean|ssni|ipx|midv|stars-\d+|abw-\d+)\b`)
	reIngestVarietyHint  = regexp.MustCompile(`真人秀|脱口秀|综艺|第\s*\d+\s*期|先导片|纯享|加更`)
)

func stripIngestDecorations(raw string) string {
	var b strings.Builder
	for _, r := range raw {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsSpace(r) {
			b.WriteRune(r)
			continue
		}
		switch r {
		case '(', ')', '（', '）', '[', ']', '【', '】', '《', '》', '-', '_', '.', '·', ':', '：', '!', '！', '?', '？', '/', '&', '+':
			b.WriteRune(r)
		default:
			b.WriteByte(' ')
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

func isIngestPromoBracket(inner string) bool {
	low := strings.ToLower(strings.TrimSpace(inner))
	if low == "" {
		return true
	}
	for _, tok := range []string{
		"更新", "更至", "首更", "全", "4k", "2160", "1080", "720", "fps", "hdr", "sdr",
		"中字", "字幕", "简中", "繁中", "国语", "粤语", "双语", "无水印", "超高清", "高码",
		"类型", "附前", "完结", "连载", "web", "remux", "bluray", "蓝光", "原盘",
	} {
		if strings.Contains(low, tok) {
			return true
		}
	}
	return false
}

// ParseIngestTitleClue cleans noisy site titles and extracts base title, optional year, and season hint.
func ParseIngestTitleClue(raw string) (title, year string, seasonHint int) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", "", 0
	}
	if m := reIngestHintYearPar.FindStringSubmatch(s); len(m) == 2 {
		year = m[1]
	} else if m := reIngestHintYearAny.FindStringSubmatch(s); len(m) == 2 {
		year = m[1]
	}
	extracted := ""
	if m := reIngestHintBook.FindStringSubmatch(s); len(m) == 2 {
		extracted = stripIngestDecorations(m[1])
		extracted = strings.TrimSpace(reIngestHintYearPar.ReplaceAllString(extracted, ""))
	}
	if extracted == "" {
		for _, seg := range reIngestHintBrackets.FindAllString(s, -1) {
			inner := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(seg, "【"), "】"))
			if isIngestPromoBracket(inner) {
				continue
			}
			c := stripIngestDecorations(inner)
			c = strings.TrimSpace(reIngestHintYearPar.ReplaceAllString(c, ""))
			c = strings.TrimSpace(reIngestNoiseTail.ReplaceAllString(c, ""))
			if c != "" {
				extracted = c
				break
			}
		}
	}
	if extracted == "" {
		c := stripIngestDecorations(s)
		c = reIngestHintBrackets.ReplaceAllString(c, " ")
		c = reIngestHintYearPar.ReplaceAllString(c, " ")
		c = reIngestNoiseTail.ReplaceAllString(c, " ")
		c = strings.TrimSpace(strings.Join(strings.Fields(c), " "))
		if c != "" {
			info := ParseMediaInfoFull(c)
			if strings.TrimSpace(info.Title) != "" {
				extracted = info.Title
			} else {
				extracted = c
			}
			if year == "" {
				year = strings.TrimSpace(info.Year)
			}
			if info.HasExplicitSeason && info.Season > 0 {
				seasonHint = info.Season
			}
		}
	}
	extracted = strings.Trim(extracted, " -_.·:：")
	if m := reIngestSeasonCN.FindStringSubmatch(extracted); len(m) >= 4 {
		sn := 0
		if m[1] != "" {
			if n, err := strconv.Atoi(m[1]); err == nil {
				sn = n
			} else {
				sn = chineseNumToInt(m[1])
			}
		} else if m[2] != "" {
			sn, _ = strconv.Atoi(m[2])
		} else if m[3] != "" {
			sn, _ = strconv.Atoi(m[3])
		}
		if sn > 0 && sn <= 99 {
			seasonHint = sn
			base := strings.Trim(strings.TrimSpace(reIngestSeasonCN.ReplaceAllString(extracted, "")), " -_.·:：")
			if base != "" {
				extracted = base
			}
		}
	}
	return extracted, year, seasonHint
}

// ClassifyMediaCategory maps metadata and hints onto one of the 5 media library buckets.
func ClassifyMediaCategory(explicitType, rawHint string, meta RichMediaMeta, hasVarietyPeriod bool) string {
	switch strings.ToLower(strings.TrimSpace(explicitType)) {
	case "adult":
		return "adult"
	case "variety":
		return "variety"
	case "anime":
		return "anime"
	case "tv", "series", "show":
		return "tv"
	case "movie", "film":
		return "movie"
	}
	if reIngestAdultHint.MatchString(rawHint) || reIngestAdultHint.MatchString(meta.OriginalTitle) {
		return "adult"
	}
	if strings.EqualFold(meta.MediaType, "movie") {
		return "movie"
	}
	genreJoined := strings.ToLower(strings.Join(meta.Genres, " "))
	isVarietyGenre := strings.Contains(genreJoined, "reality") ||
		strings.Contains(genreJoined, "talk") ||
		strings.Contains(genreJoined, "真人秀") ||
		strings.Contains(genreJoined, "脱口秀") ||
		strings.Contains(genreJoined, "综艺")
	if isVarietyGenre || hasVarietyPeriod || reIngestVarietyHint.MatchString(rawHint) {
		return "variety"
	}
	isAnim := strings.Contains(genreJoined, "animation") || strings.Contains(genreJoined, "动画") || meta.BangumiID > 0
	if isAnim {
		return "anime"
	}
	if strings.EqualFold(meta.MediaType, "tv") {
		return "tv"
	}
	return "movie"
}

// IdentifyWorkForIngest resolves canonical metadata, category, and optional season episode table
// BEFORE the ingest pipeline archives or renames landed files.
func IdentifyWorkForIngest(
	ctx context.Context,
	db *store.DB,
	sys store.SystemSettings,
	scrapeCfg map[string]any,
	hints IngestIdentifyHints,
) IngestIdentity {
	out := IngestIdentity{
		SeasonHint: hints.ExplicitSeason,
	}
	var plugs []store.PluginItem
	if db != nil {
		plugs, _ = db.ListPlugins()
	}
	prevOpts := MetaRuntimeFromCtx(ctx)
	opts := BuildMetaRuntimeOptionsWithPlugins(sys, scrapeCfg, plugs)
	if opts.TMDBAPIBase == "" && prevOpts.TMDBAPIBase != "" {
		opts.TMDBAPIBase = prevOpts.TMDBAPIBase
	}
	if opts.TMDBImgBase == "" && prevOpts.TMDBImgBase != "" {
		opts.TMDBImgBase = prevOpts.TMDBImgBase
	}
	ctx = WithMetaRuntimeOptions(ctx, opts)

	lang := cfgNonEmptyStr(scrapeCfg, "lang", sys.TmdbLang)
	if lang == "" {
		lang = "zh-CN"
	}
	tmdbKey := cfgNonEmptyStr(scrapeCfg, "tmdbApiKey", "")
	if tmdbKey == "" {
		tmdbKey = sys.TmdbAPIKey
	}
	bgmTok := cfgNonEmptyStr(scrapeCfg, "bangumiToken", "")
	if bgmTok == "" {
		bgmTok = sys.BangumiToken
	}
	proxyURL := sys.ProxyURL
	if opts.MetaSourcesApplied {
		if !opts.TMDBEnabled {
			tmdbKey = ""
		}
		if opts.TMDBProxyURL != "" {
			proxyURL = opts.TMDBProxyURL
		}
	}
	if ov := cfgNonEmptyStr(scrapeCfg, "proxyUrl", ""); ov != "" {
		proxyURL = ov
	}

	// Aggregate video evidence (episodic markers, season dirs, variety period tokens).
	hasEpisodeCue := hints.ExplicitSeason > 0 || len(hints.VideoRelPaths) > 1
	hasVarietyCue := reIngestVarietyHint.MatchString(hints.TitleHint)
	detectedSeason := hints.ExplicitSeason
	var firstVideoName string
	for _, vp := range hints.VideoRelPaths {
		bn := path.Base(vp)
		if firstVideoName == "" {
			firstVideoName = bn
		}
		p := ParseMediaInfoFull(bn)
		if p.Episode > 0 || p.IsSpecial || p.AirDate != "" {
			hasEpisodeCue = true
		}
		if p.HasExplicitSeason && p.Season > 0 && detectedSeason == 0 {
			detectedSeason = p.Season
		}
		if strings.Contains(bn, "期") || p.VarietyPart != "" {
			hasVarietyCue = true
		}
		if p.AirDate != "" && len(hints.VideoRelPaths) > 1 {
			hasVarietyCue = true
		}
		if !hasEpisodeCue {
			dir := path.Base(path.Dir(vp))
			if sn, ok := ParseSeasonDirName(dir); ok {
				hasEpisodeCue = true
				if detectedSeason == 0 && sn > 0 {
					detectedSeason = sn
				}
			}
		}
	}

	titleRaw := strings.TrimSpace(hints.TitleHint)
	if titleRaw == "" {
		titleRaw = strings.TrimSpace(hints.FolderName)
	}
	if titleRaw == "" {
		titleRaw = firstVideoName
	}
	baseTitle, year, hintSeason := ParseIngestTitleClue(titleRaw)
	if hintSeason > 0 && detectedSeason == 0 {
		detectedSeason = hintSeason
	}
	if baseTitle == "" && hints.FolderName != "" {
		baseTitle, year, hintSeason = ParseIngestTitleClue(hints.FolderName)
		if hintSeason > 0 && detectedSeason == 0 {
			detectedSeason = hintSeason
		}
	}
	chsTitle, engTitle := SplitChsEngTitles(baseTitle)
	out.CanonicalTitle = baseTitle
	out.Year = year
	out.SeasonHint = detectedSeason

	// Decide search media-type order.
	preferTV := hasEpisodeCue
	switch strings.ToLower(strings.TrimSpace(hints.ExplicitMediaType)) {
	case "movie", "film":
		preferTV = false
	case "tv", "series", "show", "anime", "variety":
		preferTV = true
	}
	order := []string{"movie", "tv"}
	if preferTV {
		order = []string{"tv", "movie"}
	}

	var meta RichMediaMeta
	matched := false
	matchedProvider := ""

	// 1. Explicit TMDB ID fast path.
	if hints.ExplicitTMDBID > 0 && tmdbKey != "" {
		for _, mt := range order {
			var m RichMediaMeta
			var err error
			if mt == "tv" {
				m, err = FetchTMDBTVFull(ctx, db, tmdbKey, lang, proxyURL, "original", hints.ExplicitTMDBID, 5)
			} else {
				m, err = FetchTMDBMovieFull(ctx, db, tmdbKey, lang, proxyURL, "original", hints.ExplicitTMDBID, 5)
			}
			if err == nil && m.TMDBID > 0 {
				meta = m
				matched = true
				matchedProvider = "tmdb"
				break
			}
		}
	}

	// 2. TMDB multi-step search (including trailing sequel digit -> season fallback for Chinese shows like "喜人奇妙夜3").
	tryTMDBSearch := func(cTitle, eTitle, y string, mt string) (int, bool) {
		if tmdbKey == "" {
			return 0, false
		}
		best, ok, _ := SearchTMDBMultiStepErr(ctx, tmdbKey, lang, proxyURL, mt, cTitle, eTitle, y)
		if ok && best.TMDBID > 0 {
			return best.TMDBID, true
		}
		if y != "" && mt == "tv" {
			if best2, ok2, _ := SearchTMDBMultiStepErr(ctx, tmdbKey, lang, proxyURL, mt, cTitle, eTitle, ""); ok2 && best2.TMDBID > 0 {
				return best2.TMDBID, true
			}
		}
		return 0, false
	}

	if !matched && tmdbKey != "" && baseTitle != "" {
		for _, mt := range order {
			if tid, ok := tryTMDBSearch(chsTitle, engTitle, year, mt); ok {
				var err error
				if mt == "tv" {
					meta, err = FetchTMDBTVFull(ctx, db, tmdbKey, lang, proxyURL, "original", tid, 5)
				} else {
					meta, err = FetchTMDBMovieFull(ctx, db, tmdbKey, lang, proxyURL, "original", tid, 5)
				}
				if err == nil && meta.TMDBID > 0 {
					matched = true
					matchedProvider = "tmdb"
					break
				}
			}
			// Trailing digit fallback for TV/variety: e.g. "喜人奇妙夜3" -> search "喜人奇妙夜" as Season 3.
			if mt == "tv" {
				if dm := reIngestTrailDigit.FindStringSubmatch(baseTitle); len(dm) == 3 {
					rootT := strings.TrimSpace(dm[1])
					if sn, serr := strconv.Atoi(dm[2]); serr == nil && sn >= 2 && sn <= 30 && rootT != "" {
						rc, re := SplitChsEngTitles(rootT)
						if tid, ok := tryTMDBSearch(rc, re, "", "tv"); ok {
							if m, err := FetchTMDBTVFull(ctx, db, tmdbKey, lang, proxyURL, "original", tid, 5); err == nil && m.TMDBID > 0 {
								meta = m
								matched = true
								matchedProvider = "tmdb"
								if out.SeasonHint == 0 {
									out.SeasonHint = sn
								}
								break
							}
						}
					}
				}
			}
		}
	}

	// 3. Bangumi fallback for anime or when TMDB key is missing/unmatched.
	// Guard with high title similarity so unrelated movie/variety names never misroute into /nas/番剧.
	if !matched && (!opts.MetaSourcesApplied || opts.BangumiEnabled) && baseTitle != "" {
		bgmProxy := proxyURL
		if opts.MetaSourcesApplied && opts.BangumiProxyURL != "" {
			bgmProxy = opts.BangumiProxyURL
		}
		if best, ok, _ := SearchBangumiMultiStepErr(ctx, bgmTok, bgmProxy, chsTitle, engTitle, baseTitle, year); ok && best.BangumiID > 0 {
			sim, exact := bestTitleSimilarity(best, chsTitle, engTitle)
			if exact || sim >= 0.85 {
				if bm, berr := FetchBangumiSubjectFull(ctx, db, bgmTok, bgmProxy, best.BangumiID); berr == nil {
					meta = bm
					if preferTV {
						meta.MediaType = "tv"
					} else if meta.MediaType == "" {
						meta.MediaType = "movie"
					}
					matched = true
					matchedProvider = "bangumi"
				}
			}
		}
	}

	// 4. Optional built-in AI fallback when enabled and regular sources missed.
	if !matched && opts.AIScrapeEnabled && strings.TrimSpace(opts.AIBaseURL) != "" && strings.TrimSpace(opts.AIAPIKey) != "" {
		hintType := "movie"
		if preferTV {
			hintType = "tv"
		}
		if aiHint, ok := IdentifyMediaWithAI(ctx, db, opts, strings.Join(hints.VideoRelPaths, "/"), titleRaw, hintType); ok {
			aiChs, aiEng := SplitChsEngTitles(aiHint.Title)
			if aiEng == "" && aiHint.OriginalTitle != "" {
				aiEng = aiHint.OriginalTitle
			}
			aiYear := aiHint.Year
			if aiYear == "" {
				aiYear = year
			}
			mt := hintType
			if aiHint.MediaType == "movie" || aiHint.MediaType == "tv" {
				mt = aiHint.MediaType
			}
			if tid, tok := tryTMDBSearch(aiChs, aiEng, aiYear, mt); tok {
				var err error
				if mt == "tv" {
					meta, err = FetchTMDBTVFull(ctx, db, tmdbKey, lang, proxyURL, "original", tid, 5)
				} else {
					meta, err = FetchTMDBMovieFull(ctx, db, tmdbKey, lang, proxyURL, "original", tid, 5)
				}
				if err == nil && meta.TMDBID > 0 {
					matched = true
					matchedProvider = "tmdb+ai"
				}
			}
		}
	}

	if !matched {
		out.Category = ClassifyMediaCategory(hints.ExplicitMediaType, titleRaw+" "+firstVideoName, RichMediaMeta{
			MediaType: map[bool]string{true: "tv", false: "movie"}[preferTV],
		}, hasVarietyCue)
		out.MediaType = map[bool]string{true: "tv", false: "movie"}[preferTV]
		out.Note = "未匹配到元数据"
		return out
	}

	out.Identified = true
	out.Provider = matchedProvider
	out.TMDBID = meta.TMDBID
	out.BangumiID = meta.BangumiID
	out.MediaType = meta.MediaType
	if out.MediaType == "" {
		out.MediaType = map[bool]string{true: "tv", false: "movie"}[preferTV]
	}
	if strings.TrimSpace(meta.Title) != "" {
		out.CanonicalTitle = strings.TrimSpace(meta.Title)
	}
	out.OriginalTitle = strings.TrimSpace(meta.OriginalTitle)
	if strings.TrimSpace(meta.Year) != "" {
		out.Year = strings.TrimSpace(meta.Year)
	}
	out.Category = ClassifyMediaCategory(hints.ExplicitMediaType, titleRaw+" "+firstVideoName, meta, hasVarietyCue)
	if out.MediaType == "tv" && out.SeasonHint <= 0 {
		out.SeasonHint = 1
	}

	// Preload season episode table for TV/variety so dated episodes and subtitles can resolve exact SxxExx.
	if out.MediaType == "tv" && out.TMDBID > 0 && tmdbKey != "" && out.SeasonHint > 0 {
		if sm, serr := FetchTMDBSeasonFull(ctx, db, tmdbKey, lang, proxyURL, "original", out.TMDBID, out.SeasonHint); serr == nil && len(sm.Episodes) > 0 {
			out.SeasonEpisodes = sm.Episodes
		}
	}
	return out
}
