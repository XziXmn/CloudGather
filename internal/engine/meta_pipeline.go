package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func isNegCacheHit(db *store.DB, key string) bool {
	if db == nil || key == "" {
		return false
	}
	raw, ok := db.GetMetadataCache(key)
	if !ok || raw == "" {
		return false
	}
	var payload struct {
		Miss bool `json:"miss"`
	}
	return json.Unmarshal([]byte(raw), &payload) == nil && payload.Miss
}

func setNegCache(db *store.DB, key, provider string, ttl time.Duration) {
	if db == nil || key == "" {
		return
	}
	_ = db.SetMetadataCache(key, provider, `{"miss":true}`, ttl)
}

func placeSpecialEpisode(em *RichEpisodeMeta, regularSeasons []int, seasonCache map[int]RichSeasonMeta, fallbackPremiered string) {
	if em == nil || em.Season != 0 || strings.TrimSpace(em.Aired) == "" {
		return
	}
	aired := strings.TrimSpace(em.Aired)
	if len(regularSeasons) == 0 {
		if fallbackPremiered != "" {
			if aired < fallbackPremiered {
				em.AirsBeforeSeason = 1
			} else {
				em.AirsAfterSeason = 1
			}
		}
		return
	}
	type sSpan struct {
		num   int
		first string
		last  string
		eps   []RichEpisodeMeta
	}
	spans := make([]sSpan, 0, len(regularSeasons))
	for _, sNum := range regularSeasons {
		sm := seasonCache[sNum]
		epNums := make([]int, 0, len(sm.Episodes))
		for eNum := range sm.Episodes {
			epNums = append(epNums, eNum)
		}
		sort.Ints(epNums)
		var ordered []RichEpisodeMeta
		first, last := strings.TrimSpace(sm.Premiered), ""
		for _, eNum := range epNums {
			ep := sm.Episodes[eNum]
			if d := strings.TrimSpace(ep.Aired); d != "" {
				ordered = append(ordered, ep)
				if first == "" || d < first {
					first = d
				}
				if last == "" || d > last {
					last = d
				}
			}
		}
		if first == "" && last == "" {
			continue
		}
		if last == "" {
			last = first
		}
		spans = append(spans, sSpan{num: sNum, first: first, last: last, eps: ordered})
	}
	if len(spans) == 0 {
		if fallbackPremiered != "" {
			if aired < fallbackPremiered {
				em.AirsBeforeSeason = 1
			} else {
				em.AirsAfterSeason = 1
			}
		}
		return
	}
	if aired < spans[0].first {
		em.AirsBeforeSeason = spans[0].num
		return
	}
	for i, sp := range spans {
		if aired >= sp.first && aired <= sp.last {
			for _, ep := range sp.eps {
				if aired < strings.TrimSpace(ep.Aired) {
					em.AirsBeforeSeason = sp.num
					em.AirsBeforeEpisode = ep.Episode
					return
				}
			}
			em.AirsAfterSeason = sp.num
			return
		}
		if i+1 < len(spans) && aired > sp.last && aired < spans[i+1].first {
			em.AirsBeforeSeason = spans[i+1].num
			return
		}
	}
	em.AirsAfterSeason = spans[len(spans)-1].num
}

func clampMetaConc(cfg map[string]any) int {
	c := cfgInt(cfg, "concurrency", 4)
	if c < 1 {
		return 1
	}
	if c > 8 {
		return 8
	}
	return c
}

// artworkAliasExists checks whether any alias/extension for an artwork stem already exists in dir.
func artworkAliasExists(ctx context.Context, drv storage.Driver, dir string, aliases []string, cache map[string]map[string]bool, mu *sync.Mutex) bool {
	mu.Lock()
	_, ok := cache[dir]
	mu.Unlock()
	if !ok {
		entries, err := drv.List(ctx, dir)
		if err != nil {
			return false
		}
		fetched := make(map[string]bool)
		for _, e := range entries {
			if !e.IsDir {
				fetched[strings.ToLower(e.Name)] = true
			}
		}
		mu.Lock()
		existing, exists := cache[dir]
		if !exists {
			cache[dir] = fetched
		} else {
			for k, v := range fetched {
				if v {
					existing[k] = true
				}
			}
		}
		mu.Unlock()
	}
	exts := []string{".jpg", ".jpeg", ".png", ".webp"}
	mu.Lock()
	defer mu.Unlock()
	listing := cache[dir]
	for _, stem := range aliases {
		ls := strings.ToLower(stem)
		for _, ext := range exts {
			if listing[ls+ext] {
				return true
			}
		}
	}
	return false
}

func markDirListing(cache map[string]map[string]bool, mu *sync.Mutex, filePath string) {
	dir := path.Dir(filePath)
	name := strings.ToLower(path.Base(filePath))
	mu.Lock()
	if m, ok := cache[dir]; ok {
		m[name] = true
	}
	mu.Unlock()
}

func seasonPosterRootName(seasonNum int) string {
	if seasonNum == 0 {
		return "season-specials-poster"
	}
	return fmt.Sprintf("season%02d-poster", seasonNum)
}

func readExistingNFO(ctx context.Context, drv storage.Driver, nfoPath string) (ParsedNFOEx, bool) {
	rc, _, err := drv.OpenRead(ctx, nfoPath)
	if err != nil {
		return ParsedNFOEx{}, false
	}
	raw, rerr := io.ReadAll(io.LimitReader(rc, (2<<20)+1))
	_ = rc.Close()
	if rerr != nil || len(raw) == 0 || len(raw) > (2<<20) {
		return ParsedNFOEx{}, false
	}
	return ParseNFOExtended(raw), true
}

func resolveFullMovieMeta(
	ctx context.Context,
	db *store.DB,
	source, lang, tmdbKey, bgmTok, fanartKey, proxyURL, imgQuality string,
	maxActors int,
	mctx MediaPathContext,
	existing ParsedNFOEx,
) (RichMediaMeta, error) {
	tmdbID := existing.TMDBID
	if tmdbID == 0 {
		tmdbID = mctx.IDs.TMDBID
	}
	bgmID := existing.BangumiID
	if bgmID == 0 {
		bgmID = mctx.IDs.BangumiID
	}
	imdbID := existing.IMDBID
	if imdbID == "" {
		imdbID = mctx.IDs.IMDBID
	}
	tvdbID := existing.TVDBID
	if tvdbID == "" {
		tvdbID = mctx.IDs.TVDBID
	}
	hasExplicitID := tmdbID > 0 || bgmID > 0 || imdbID != "" || tvdbID != ""
	rtOpts := MetaRuntimeFromCtx(ctx)
	aiScrapeActive := rtOpts.AIScrapeEnabled && strings.TrimSpace(rtOpts.AIBaseURL) != "" && strings.TrimSpace(rtOpts.AIAPIKey) != ""
	negKey := ""
	if !hasExplicitID {
		negKey = fmt.Sprintf("neg:meta:movie:%s:%s:%s:%s%s", source, normalizeCompareTitle(mctx.Title), mctx.Year, strings.ToLower(lang), metaBaseCacheSuffix(ctx))
		if aiScrapeActive {
			negKey += ":ai1"
		}
		if isNegCacheHit(db, negKey) {
			return RichMediaMeta{}, fmt.Errorf("未匹配到电影「%s」（负缓存命中）", mctx.Title)
		}
	}
	if source == "bangumi" {
		if bgmID == 0 {
			best, ok, berr := SearchBangumiMultiStepErr(ctx, bgmTok, proxyURL, mctx.ChsTitle, mctx.EngTitle, mctx.Title, mctx.Year)
			if !ok && aiScrapeActive && berr == nil {
				if hint, hok := IdentifyMediaWithAI(ctx, db, rtOpts, mctx.RawRelPath, mctx.Title, "movie"); hok {
					aiChs, aiEng := SplitChsEngTitles(hint.Title)
					if aiEng == "" && hint.OriginalTitle != "" {
						aiEng = hint.OriginalTitle
					}
					aiYear := hint.Year
					if aiYear == "" {
						aiYear = mctx.Year
					}
					if b2, ok2, _ := SearchBangumiMultiStepErr(ctx, bgmTok, proxyURL, aiChs, aiEng, hint.Title, aiYear); ok2 {
						best, ok = b2, true
					} else if aiYear != "" {
						if b3, ok3, _ := SearchBangumiMultiStepErr(ctx, bgmTok, proxyURL, aiChs, aiEng, hint.Title, ""); ok3 {
							best, ok = b3, true
						}
					}
				}
			}
			if !ok {
				if berr == nil && negKey != "" {
					setNegCache(db, negKey, "bangumi", 12*time.Hour)
				}
				return RichMediaMeta{}, fmt.Errorf("Bangumi 未匹配到「%s」", mctx.Title)
			}
			bgmID = best.BangumiID
		}
		meta, err := FetchBangumiSubjectFull(ctx, db, bgmTok, proxyURL, bgmID)
		if err != nil {
			return RichMediaMeta{}, err
		}
		applyMaxActors(&meta, maxActors)
		meta.MediaType = "movie"
		return meta, nil
	}
	var lookupErr error
	if tmdbID == 0 && imdbID != "" && tmdbKey != "" {
		if mType, tid, err := FindTMDBByExternalID(ctx, db, tmdbKey, lang, proxyURL, "imdb_id", imdbID); err == nil && (mType == "" || mType == "movie") {
			tmdbID = tid
		} else if err != nil {
			lookupErr = err
		}
	}
	if tmdbID == 0 && tvdbID != "" && tmdbKey != "" {
		if mType, tid, err := FindTMDBByExternalID(ctx, db, tmdbKey, lang, proxyURL, "tvdb_id", tvdbID); err == nil && (mType == "" || mType == "movie") {
			tmdbID = tid
		} else if err != nil {
			lookupErr = err
		}
	}
	if tmdbID == 0 && tmdbKey != "" {
		best, ok, serr := SearchTMDBMultiStepErr(ctx, tmdbKey, lang, proxyURL, "movie", mctx.ChsTitle, mctx.EngTitle, mctx.Year)
		if ok {
			tmdbID = best.TMDBID
		} else if serr != nil {
			lookupErr = serr
		}
		if tmdbID == 0 && aiScrapeActive && lookupErr == nil {
			if hint, hok := IdentifyMediaWithAI(ctx, db, rtOpts, mctx.RawRelPath, mctx.Title, "movie"); hok {
				aiChs, aiEng := SplitChsEngTitles(hint.Title)
				if aiEng == "" && hint.OriginalTitle != "" {
					aiEng = hint.OriginalTitle
				}
				aiYear := hint.Year
				if aiYear == "" {
					aiYear = mctx.Year
				}
				if b2, ok2, _ := SearchTMDBMultiStepErr(ctx, tmdbKey, lang, proxyURL, "movie", aiChs, aiEng, aiYear); ok2 {
					tmdbID = b2.TMDBID
				} else if aiYear != "" {
					if b3, ok3, _ := SearchTMDBMultiStepErr(ctx, tmdbKey, lang, proxyURL, "movie", aiChs, aiEng, ""); ok3 {
						tmdbID = b3.TMDBID
					}
				}
			}
		}
	}
	if tmdbID == 0 {
		if lookupErr == nil && negKey != "" {
			setNegCache(db, negKey, "tmdb", 12*time.Hour)
		}
		return RichMediaMeta{}, fmt.Errorf("未匹配到电影「%s」", mctx.Title)
	}
	meta, err := FetchTMDBMovieFull(ctx, db, tmdbKey, lang, proxyURL, imgQuality, tmdbID, maxActors)
	if err != nil {
		return RichMediaMeta{}, err
	}
	if source == "hybrid" {
		if opts := MetaRuntimeFromCtx(ctx); !opts.MetaSourcesApplied || opts.BangumiEnabled {
			bgmProxy := proxyURL
			if opts.MetaSourcesApplied {
				bgmProxy = opts.BangumiProxyURL
			}
			if bgmID == 0 && containsHan(mctx.ChsTitle) {
				if res, berr := IdentifyBangumi(ctx, bgmTok, bgmProxy, mctx.ChsTitle); berr == nil && len(res) > 0 {
					if best, ok := SelectBestCandidate(res, mctx.ChsTitle, mctx.EngTitle, meta.Year); ok {
						bgmID = best.BangumiID
					} else if best, ok := SelectBestCandidate(res, meta.Title, meta.OriginalTitle, meta.Year); ok {
						bgmID = best.BangumiID
					}
				}
			}
			if bgmID > 0 {
				if bm, berr := FetchBangumiSubjectFull(ctx, db, bgmTok, bgmProxy, bgmID); berr == nil {
					meta.BangumiID = bm.BangumiID
					if (!containsHan(meta.Title) || NeedsChineseLocalization(meta.Title)) && containsHan(bm.Title) && !NeedsChineseLocalization(bm.Title) {
						meta.Title = bm.Title
					}
					if (!IsUsefulPlot(meta.Plot) || NeedsChineseLocalization(meta.Plot)) && IsUsefulPlot(bm.Plot) {
						meta.Plot = bm.Plot
					}
				}
			}
		}
	}
	opts := MetaRuntimeFromCtx(ctx)
	fanartProxy := proxyURL
	if opts.MetaSourcesApplied {
		fanartProxy = opts.FanartProxyURL
	}
	if !opts.MetaSourcesApplied || opts.FanartEnabled {
		EnrichWithFanart(ctx, db, fanartKey, fanartProxy, lang, &meta)
	}
	if opts.DoubanFallback && (!opts.MetaSourcesApplied || opts.DoubanEnabled) && strings.HasPrefix(strings.ToLower(lang), "zh") && strings.TrimRight(effectiveTMDBAPIBase(ctx), "/") == "https://api.themoviedb.org" {
		q := mctx.ChsTitle
		if q == "" {
			q = meta.Title
		}
		mt := meta.MediaType
		if mt == "" {
			mt = "movie"
		}
		doubanProxy := proxyURL
		if opts.MetaSourcesApplied {
			doubanProxy = opts.DoubanProxyURL
		}
		applyDoubanMetaFallback(ctx, db, doubanProxy, mt, q, meta.Year, &meta, opts.ConvertToSimplified)
	}
	return meta, nil
}

func resolveFullTVMeta(
	ctx context.Context,
	db *store.DB,
	source, lang, tmdbKey, bgmTok, fanartKey, proxyURL, imgQuality string,
	maxActors int,
	mctx MediaPathContext,
	existing ParsedNFOEx,
) (RichMediaMeta, error) {
	tmdbID := existing.TMDBID
	if tmdbID == 0 {
		tmdbID = mctx.IDs.TMDBID
	}
	bgmID := existing.BangumiID
	if bgmID == 0 {
		bgmID = mctx.IDs.BangumiID
	}
	imdbID := existing.IMDBID
	if imdbID == "" {
		imdbID = mctx.IDs.IMDBID
	}
	tvdbID := existing.TVDBID
	if tvdbID == "" {
		tvdbID = mctx.IDs.TVDBID
	}
	hasExplicitID := tmdbID > 0 || bgmID > 0 || imdbID != "" || tvdbID != ""
	rtOpts := MetaRuntimeFromCtx(ctx)
	aiScrapeActive := rtOpts.AIScrapeEnabled && strings.TrimSpace(rtOpts.AIBaseURL) != "" && strings.TrimSpace(rtOpts.AIAPIKey) != ""
	negKey := ""
	if !hasExplicitID {
		negKey = fmt.Sprintf("neg:meta:tv:%s:%s:%s:%s%s", source, normalizeCompareTitle(mctx.Title), mctx.Year, strings.ToLower(lang), metaBaseCacheSuffix(ctx))
		if aiScrapeActive {
			negKey += ":ai1"
		}
		if isNegCacheHit(db, negKey) {
			return RichMediaMeta{}, fmt.Errorf("未匹配到剧集「%s」（负缓存命中）", mctx.Title)
		}
	}
	if source == "bangumi" {
		if bgmID == 0 {
			best, ok, berr := SearchBangumiMultiStepErr(ctx, bgmTok, proxyURL, mctx.ChsTitle, mctx.EngTitle, mctx.Title, mctx.Year)
			if !ok && aiScrapeActive && berr == nil {
				if hint, hok := IdentifyMediaWithAI(ctx, db, rtOpts, mctx.RawRelPath, mctx.Title, "tv"); hok {
					aiChs, aiEng := SplitChsEngTitles(hint.Title)
					if aiEng == "" && hint.OriginalTitle != "" {
						aiEng = hint.OriginalTitle
					}
					aiYear := hint.Year
					if aiYear == "" {
						aiYear = mctx.Year
					}
					if b2, ok2, _ := SearchBangumiMultiStepErr(ctx, bgmTok, proxyURL, aiChs, aiEng, hint.Title, aiYear); ok2 {
						best, ok = b2, true
					} else if aiYear != "" {
						if b3, ok3, _ := SearchBangumiMultiStepErr(ctx, bgmTok, proxyURL, aiChs, aiEng, hint.Title, ""); ok3 {
							best, ok = b3, true
						}
					}
				}
			}
			if !ok {
				if berr == nil && negKey != "" {
					setNegCache(db, negKey, "bangumi", 12*time.Hour)
				}
				return RichMediaMeta{}, fmt.Errorf("Bangumi 未匹配到剧集「%s」", mctx.Title)
			}
			bgmID = best.BangumiID
		}
		meta, err := FetchBangumiSubjectFull(ctx, db, bgmTok, proxyURL, bgmID)
		if err != nil {
			return RichMediaMeta{}, err
		}
		applyMaxActors(&meta, maxActors)
		meta.MediaType = "tv"
		return meta, nil
	}
	var tvLookupErr error
	if tmdbID == 0 && imdbID != "" && tmdbKey != "" {
		if mType, tid, err := FindTMDBByExternalID(ctx, db, tmdbKey, lang, proxyURL, "imdb_id", imdbID); err == nil && (mType == "" || mType == "tv") {
			tmdbID = tid
		} else if err != nil {
			tvLookupErr = err
		}
	}
	if tmdbID == 0 && tvdbID != "" && tmdbKey != "" {
		if mType, tid, err := FindTMDBByExternalID(ctx, db, tmdbKey, lang, proxyURL, "tvdb_id", tvdbID); err == nil && (mType == "" || mType == "tv") {
			tmdbID = tid
		} else if err != nil {
			tvLookupErr = err
		}
	}
	if tmdbID == 0 && tmdbKey != "" {
		best, ok, serr := SearchTMDBMultiStepErr(ctx, tmdbKey, lang, proxyURL, "tv", mctx.ChsTitle, mctx.EngTitle, mctx.Year)
		if ok {
			tmdbID = best.TMDBID
		} else if serr != nil {
			tvLookupErr = serr
		}
		// Fallback for multi-season show: drop year (TMDB stores first-season air year only).
		if tmdbID == 0 && mctx.Year != "" {
			best2, ok2, serr2 := SearchTMDBMultiStepErr(ctx, tmdbKey, lang, proxyURL, "tv", mctx.ChsTitle, mctx.EngTitle, "")
			if ok2 {
				tmdbID = best2.TMDBID
			} else if serr2 != nil {
				tvLookupErr = serr2
			}
		}
		if tmdbID == 0 && aiScrapeActive && tvLookupErr == nil {
			if hint, hok := IdentifyMediaWithAI(ctx, db, rtOpts, mctx.RawRelPath, mctx.Title, "tv"); hok {
				aiChs, aiEng := SplitChsEngTitles(hint.Title)
				if aiEng == "" && hint.OriginalTitle != "" {
					aiEng = hint.OriginalTitle
				}
				aiYear := hint.Year
				if aiYear == "" {
					aiYear = mctx.Year
				}
				if b2, ok2, _ := SearchTMDBMultiStepErr(ctx, tmdbKey, lang, proxyURL, "tv", aiChs, aiEng, aiYear); ok2 {
					tmdbID = b2.TMDBID
				} else if aiYear != "" {
					if b3, ok3, _ := SearchTMDBMultiStepErr(ctx, tmdbKey, lang, proxyURL, "tv", aiChs, aiEng, ""); ok3 {
						tmdbID = b3.TMDBID
					}
				}
			}
		}
	}
	if tmdbID == 0 {
		if tvLookupErr == nil && negKey != "" {
			setNegCache(db, negKey, "tmdb", 12*time.Hour)
		}
		return RichMediaMeta{}, fmt.Errorf("未匹配到剧集「%s」", mctx.Title)
	}
	meta, err := FetchTMDBTVFull(ctx, db, tmdbKey, lang, proxyURL, imgQuality, tmdbID, maxActors)
	if err != nil {
		return RichMediaMeta{}, err
	}
	opts := MetaRuntimeFromCtx(ctx)
	if source == "hybrid" && (!opts.MetaSourcesApplied || opts.BangumiEnabled) {
		bgmProxy := proxyURL
		if opts.MetaSourcesApplied {
			bgmProxy = opts.BangumiProxyURL
		}
		if bgmID == 0 {
			q := mctx.ChsTitle
			if q == "" {
				q = meta.Title
			}
			if res, berr := IdentifyBangumi(ctx, bgmTok, bgmProxy, q); berr == nil && len(res) > 0 {
				if best, ok := SelectBestCandidate(res, mctx.ChsTitle, mctx.EngTitle, meta.Year); ok {
					bgmID = best.BangumiID
				} else if best, ok := SelectBestCandidate(res, meta.Title, meta.OriginalTitle, meta.Year); ok {
					bgmID = best.BangumiID
				}
			}
		}
		if bgmID > 0 {
			if bm, berr := FetchBangumiSubjectFull(ctx, db, bgmTok, bgmProxy, bgmID); berr == nil {
				meta.BangumiID = bm.BangumiID
				meta.Provider = "hybrid"
				if (!containsHan(meta.Title) || NeedsChineseLocalization(meta.Title)) && containsHan(bm.Title) && !NeedsChineseLocalization(bm.Title) {
					meta.Title = bm.Title
				}
				if (!IsUsefulPlot(meta.Plot) || NeedsChineseLocalization(meta.Plot)) && IsUsefulPlot(bm.Plot) {
					meta.Plot = bm.Plot
				}
				if len(meta.Actors) == 0 && len(bm.Actors) > 0 {
					meta.Actors = bm.Actors
				}
			}
		}
	}
	fanartProxy := proxyURL
	if opts.MetaSourcesApplied {
		fanartProxy = opts.FanartProxyURL
	}
	if !opts.MetaSourcesApplied || opts.FanartEnabled {
		EnrichWithFanart(ctx, db, fanartKey, fanartProxy, lang, &meta)
	}
	if opts.DoubanFallback && (!opts.MetaSourcesApplied || opts.DoubanEnabled) && strings.HasPrefix(strings.ToLower(lang), "zh") && strings.TrimRight(effectiveTMDBAPIBase(ctx), "/") == "https://api.themoviedb.org" {
		q := mctx.ChsTitle
		if q == "" {
			q = meta.Title
		}
		mt := meta.MediaType
		if mt == "" {
			mt = "tv"
		}
		doubanProxy := proxyURL
		if opts.MetaSourcesApplied {
			doubanProxy = opts.DoubanProxyURL
		}
		applyDoubanMetaFallback(ctx, db, doubanProxy, mt, q, meta.Year, &meta, opts.ConvertToSimplified)
	}
	return meta, nil
}

func saveArtworkToTargets(
	ctx context.Context,
	drv storage.Driver,
	imageURL, proxyURL string,
	targets []string, // full paths without extension
	overwrite bool,
	cache map[string]map[string]bool,
	mu *sync.Mutex,
) (saved int, err error) {
	if imageURL == "" || len(targets) == 0 {
		return 0, nil
	}
	data, ext, err := DownloadArtworkChecked(ctx, imageURL, proxyURL)
	if err != nil {
		return 0, err
	}
	for _, base := range targets {
		dst := base + ext
		if _, werr := drv.WriteStream(ctx, dst, int64(len(data)), bytes.NewReader(data), overwrite); werr != nil {
			if !overwrite && errors.Is(werr, storage.ErrAlreadyExists) {
				markDirListing(cache, mu, dst)
				continue
			}
			return saved, werr
		}
		markDirListing(cache, mu, dst)
		saved++
	}
	return saved, nil
}

// RunMetadataScrape executes professional 3-tier TV (tvshow/season/episode) & full-field Movie scraping.
type absEpTarget struct {
	Season  int
	Episode int
}

func buildAbsoluteEpisodeMap(
	maxReg int,
	seasonCache map[int]RichSeasonMeta,
	fetchSeason func(sn int) (RichSeasonMeta, error),
	logFn func(level, msg string),
	showTitle string,
) map[int]absEpTarget {
	absMap := make(map[int]absEpTarget)
	absIdx := 0
	for sn := 1; sn <= maxReg; sn++ {
		sm, ok := seasonCache[sn]
		if !ok {
			fetched, ferr := fetchSeason(sn)
			if ferr != nil {
				if logFn != nil {
					logFn("warn", fmt.Sprintf("绝对集数映射中止（%s）：拉取第 %d 季元数据失败（%s），保留后续集数原样以防跨季错位", showTitle, sn, SanitizeErrForLog(ferr)))
				}
				break
			}
			seasonCache[sn] = fetched
			sm = fetched
		}
		epNums := make([]int, 0, len(sm.Episodes))
		for en := range sm.Episodes {
			if en > 0 {
				epNums = append(epNums, en)
			}
		}
		if len(epNums) == 0 {
			if logFn != nil {
				logFn("warn", fmt.Sprintf("绝对集数映射中止（%s）：第 %d 季集数为空，保留后续集数原样以防跨季错位", showTitle, sn))
			}
			break
		}
		sort.Ints(epNums)
		for _, en := range epNums {
			absIdx++
			absMap[absIdx] = absEpTarget{Season: sn, Episode: en}
		}
	}
	return absMap
}

func RunMetadataScrape(
	ctx context.Context,
	db *store.DB,
	srcDrv storage.Driver,
	inPath string,
	dstDrv storage.Driver,
	outPath string,
	sys store.SystemSettings,
	cfg map[string]any,
	filter store.FilterOptions,
	skipPlug ResolvedPlugin,
	logFn func(level, msg string),
) (okCnt, skipCnt, failCnt int) {
	return RunMetadataScrapeScoped(ctx, db, srcDrv, inPath, inPath, dstDrv, outPath, sys, cfg, filter, skipPlug, logFn)
}

// RunMetadataScrapeScoped scans only scanPath while computing relative paths and outputs
// against relRootPath/outRootPath so single-work folders preserve their outer show/movie name.
func RunMetadataScrapeScoped(
	ctx context.Context,
	db *store.DB,
	srcDrv storage.Driver,
	scanPath string,
	relRootPath string,
	dstDrv storage.Driver,
	outRootPath string,
	sys store.SystemSettings,
	cfg map[string]any,
	filter store.FilterOptions,
	skipPlug ResolvedPlugin,
	logFn func(level, msg string),
) (okCnt, skipCnt, failCnt int) {
	inPath := relRootPath
	outPath := outRootPath
	source := strings.ToLower(cfgNonEmptyStr(cfg, "source", "tmdb"))
	lang := cfgNonEmptyStr(cfg, "lang", sys.TmdbLang)
	if lang == "" {
		lang = "zh-CN"
	}
	var opts MetaRuntimeOptions
	if db != nil {
		if plugs, perr := db.ListPlugins(); perr == nil {
			opts = BuildMetaRuntimeOptionsWithPlugins(sys, cfg, plugs)
		} else {
			opts = BuildMetaRuntimeOptions(sys, cfg)
		}
	} else {
		opts = BuildMetaRuntimeOptions(sys, cfg)
	}
	tmdbKey := cfgNonEmptyStr(cfg, "tmdbApiKey", "")
	bgmTok := cfgNonEmptyStr(cfg, "bangumiToken", "")
	fanartKey := cfgNonEmptyStr(cfg, "fanartApiKey", "")
	rawProxyOverride, hasProxyOverride := cfg["proxyUrl"]
	proxyOverride := strings.TrimSpace(fmt.Sprint(rawProxyOverride))
	if !hasProxyOverride || rawProxyOverride == nil {
		proxyOverride = ""
	}
	normProxy := func(u string) string {
		return strings.TrimRight(strings.ToLower(strings.TrimSpace(u)), "/")
	}
	// Isolate system scraper keys whenever a node/plugin proxy overrides the system proxy (including direct -> proxy).
	proxyChanged := proxyOverride != "" && normProxy(proxyOverride) != normProxy(sys.ProxyURL)
	proxyURL := sys.ProxyURL
	if proxyOverride != "" {
		proxyURL = proxyOverride
		// Explicit task/node proxy overrides per-source proxies.
		opts.TMDBProxyURL = proxyOverride
		opts.BangumiProxyURL = proxyOverride
		opts.DoubanProxyURL = proxyOverride
		opts.FanartProxyURL = proxyOverride
	}
	ctx = WithMetaRuntimeOptions(ctx, opts)
	if !proxyChanged {
		if tmdbKey == "" {
			tmdbKey = sys.TmdbAPIKey
		}
		if bgmTok == "" {
			bgmTok = sys.BangumiToken
		}
		if fanartKey == "" {
			fanartKey = sys.FanartAPIKey
		}
	}
	if opts.MetaSourcesApplied {
		if !opts.TMDBEnabled {
			tmdbKey = ""
		}
		if !opts.FanartEnabled {
			fanartKey = ""
		}
		if !opts.BangumiEnabled && source == "bangumi" {
			if logFn != nil {
				logFn("warn", "「Bangumi」数据源插件已停用，跳过自动刮削")
			}
			return 0, 0, 0
		}
	}
	if source == "douban" {
		if strings.TrimSpace(tmdbKey) != "" {
			source = "hybrid"
			if logFn != nil {
				logFn("warn", "豆瓣数据源暂用于元数据搜索与订阅识别，自动刮削已切换为 hybrid 模式")
			}
		} else {
			if logFn != nil {
				logFn("warn", "豆瓣数据源暂用于元数据搜索与订阅识别，NFO 刮削请改用 hybrid / tmdb / bangumi")
			}
			return 0, 0, 0
		}
	}
	imgQuality := cfgNonEmptyStr(cfg, "imageQuality", "original")
	writeNfo := cfgBool(cfg, "writeNfo", true)
	dlPoster := cfgBool(cfg, "downloadPoster", true)
	dlFanart := cfgBool(cfg, "downloadFanart", true)
	dlLogo := cfgBool(cfg, "downloadClearlogo", true)
	dlSeasonPoster := cfgBool(cfg, "downloadSeasonPoster", true)
	dlEpThumb := cfgBool(cfg, "downloadEpisodeThumb", true)
	keepExisting := cfgBool(cfg, "keepExisting", true)
	maxActors := cfgInt(cfg, "maxActors", 15)
	conc := clampMetaConc(cfg)

	if !writeNfo && !dlPoster && !dlFanart && !dlLogo && !dlSeasonPoster && !dlEpThumb {
		return 0, 0, 0
	}
	if (source == "tmdb" || source == "hybrid") && strings.TrimSpace(tmdbKey) == "" {
		if source == "hybrid" && (!opts.MetaSourcesApplied || opts.BangumiEnabled) {
			source = "bangumi"
			if logFn != nil {
				logFn("warn", "未配置 TMDB API 密钥或已停用，hybrid 自动降级为 Bangumi 刮削")
			}
		} else {
			if logFn != nil {
				logFn("warn", "「TMDB」数据源已停用或未配置密钥（请在「插件 → TMDB」配置），跳过自动刮削")
			}
			return 0, 0, 0
		}
	}
	if !proxyChanged && opts.MetaSourcesApplied && (source == "tmdb" || source == "hybrid") {
		proxyURL = opts.TMDBProxyURL
	} else if !proxyChanged && opts.MetaSourcesApplied && source == "bangumi" {
		proxyURL = opts.BangumiProxyURL
	}

	files, err := walkStorage(ctx, srcDrv, scanPath)
	if err != nil {
		if logFn != nil {
			logFn("err", "扫描刮削输入目录失败："+SanitizeErrForLog(err))
		}
		return 0, 0, 1
	}
	filtered := filterMetaEntries(files, filter, skipPlug)

	type scrapeItem struct {
		entry storage.Entry
		rel   string
		mctx  MediaPathContext
	}
	var movies []scrapeItem
	showGroups := make(map[string][]scrapeItem)
	movieDirCount := make(map[string]int)
	seenBDMV := make(map[string]bool)

	for _, f := range filtered {
		if f.IsDir {
			continue
		}
		if f.Kind != "video" && !strings.EqualFold(filepath.Ext(f.Name), ".strm") {
			continue
		}
		rel := relUnderRoot(f.Path, inPath, f.Name)
		mctx := AnalyzeMediaPath(rel)
		if mctx.Skip {
			if mctx.IsBDMV {
				// Aggregate BDMV disc files once under the movie root (parent of BDMV).
				segs := strings.Split(mctx.FileDirRel, "/")
				bdmvIdx := -1
				for i, seg := range segs {
					if strings.EqualFold(seg, "BDMV") {
						bdmvIdx = i
						break
					}
				}
				if bdmvIdx > 0 {
					movieRootRel := strings.Join(segs[:bdmvIdx], "/")
					if !seenBDMV[movieRootRel] {
						seenBDMV[movieRootRel] = true
						bdmvName := path.Base(movieRootRel)
						bmctx := AnalyzeMediaPath(movieRootRel + "/" + bdmvName + ".mkv")
						bmctx.FileDirRel = movieRootRel
						bmctx.IsEpisode = false
						bmctx.IsBDMV = true
						movies = append(movies, scrapeItem{
							entry: storage.Entry{Name: "movie", Path: cleanSlashPath(path.Join(inPath, movieRootRel, "movie.mkv"))},
							rel:   movieRootRel + "/movie.mkv",
							mctx:  bmctx,
						})
						movieDirCount[movieRootRel]++
						continue
					}
				}
			}
			skipCnt++
			continue
		}
		if mctx.IsEpisode {
			key := mctx.ShowRootRel
			if key == "" {
				key = "flat:" + normalizeCompareTitle(mctx.Title) + "|" + mctx.Year
			}
			showGroups[key] = append(showGroups[key], scrapeItem{entry: f, rel: rel, mctx: mctx})
		} else {
			movies = append(movies, scrapeItem{entry: f, rel: rel, mctx: mctx})
			movieDirCount[mctx.FileDirRel]++
		}
	}

	// Never feed ambiguous/bonus videos sitting inside a TV/variety show directory to the movie scraper.
	if len(movies) > 0 && len(showGroups) > 0 {
		showDirs := make(map[string]bool, len(showGroups)*2)
		for k, eps := range showGroups {
			if !strings.HasPrefix(k, "flat:") && k != "" {
				showDirs[k] = true
			}
			for _, ep := range eps {
				if ep.mctx.FileDirRel != "" {
					showDirs[ep.mctx.FileDirRel] = true
				}
				if ep.mctx.ShowRootRel != "" {
					showDirs[ep.mctx.ShowRootRel] = true
				}
			}
		}
		keptMovies := make([]scrapeItem, 0, len(movies))
		for _, mv := range movies {
			dir := mv.mctx.FileDirRel
			parent := path.Dir(dir)
			if parent == "." {
				parent = ""
			}
			inShow := showDirs[dir] || (parent != "" && showDirs[parent])
			if inShow {
				skipCnt++
				if logFn != nil {
					logFn("info", fmt.Sprintf("跳过剧集目录内无集号衍生视频：%s", mv.rel))
				}
				continue
			}
			keptMovies = append(keptMovies, mv)
		}
		movies = keptMovies
	}

	dirCache := make(map[string]map[string]bool)
	var dirMu sync.Mutex

	// 1. Movies (bounded concurrent pool)
	if len(movies) > 0 {
		var mOkA, mSkipA, mFailA int64
		mCh := make(chan scrapeItem, len(movies))
		for _, it := range movies {
			mCh <- it
		}
		close(mCh)
		mWorkers := conc
		if mWorkers > len(movies) {
			mWorkers = len(movies)
		}
		var mwg sync.WaitGroup
		for w := 0; w < mWorkers; w++ {
			mwg.Add(1)
			go func() {
				defer mwg.Done()
				for it := range mCh {
					if ctx.Err() != nil {
						return
					}
					relDir := it.mctx.FileDirRel
					outDir := cleanSlashPath(path.Join(outPath, relDir))
					stemBase, _ := StripMediaCompoundExt(path.Base(it.rel))
					safeMovieNFOStem := truncateFilenameStem(stemBase, ".nfo", 240)
					nfoPath := cleanSlashPath(path.Join(outDir, safeMovieNFOStem+".nfo"))
					standaloneDir := relDir != "" && movieDirCount[relDir] == 1

					var existing ParsedNFOEx
					nfoExists := false
					if ex, ok := readExistingNFO(ctx, dstDrv, nfoPath); ok {
						existing = ex
						nfoExists = true
					} else if standaloneDir {
						if ex, ok := readExistingNFO(ctx, dstDrv, cleanSlashPath(path.Join(outDir, "movie.nfo"))); ok {
							existing = ex
							nfoExists = true
						}
					}
					if existing.Locked || existing.UnsafeXML {
						atomic.AddInt64(&mSkipA, 1)
						continue
					}

					needNfo := writeNfo && (!keepExisting || !nfoExists)
					posterStem := "poster"
					fanartStem := "fanart"
					logoStem := "clearlogo"
					if !standaloneDir {
						posterStem = truncateFilenameStem(stemBase, "-poster", 240) + "-poster"
						fanartStem = truncateFilenameStem(stemBase, "-fanart", 240) + "-fanart"
						logoStem = truncateFilenameStem(stemBase, "-clearlogo", 240) + "-clearlogo"
					}
					posterAliases := []string{posterStem}
					fanartAliases := []string{fanartStem}
					logoAliases := []string{logoStem}
					if standaloneDir {
						fanartAliases = append(fanartAliases, "backdrop")
						logoAliases = append(logoAliases, "logo")
					}
					needPoster := dlPoster && (!keepExisting || !artworkAliasExists(ctx, dstDrv, outDir, posterAliases, dirCache, &dirMu))
					needFanart := dlFanart && (!keepExisting || !artworkAliasExists(ctx, dstDrv, outDir, fanartAliases, dirCache, &dirMu))
					needLogo := dlLogo && (!keepExisting || !artworkAliasExists(ctx, dstDrv, outDir, logoAliases, dirCache, &dirMu))
					if !needNfo && !needPoster && !needFanart && !needLogo {
						atomic.AddInt64(&mSkipA, 1)
						continue
					}

					meta, merr := resolveFullMovieMeta(ctx, db, source, lang, tmdbKey, bgmTok, fanartKey, proxyURL, imgQuality, maxActors, it.mctx, existing)
					if merr != nil {
						atomic.AddInt64(&mFailA, 1)
						if logFn != nil {
							logFn("warn", fmt.Sprintf("电影刮削未命中「%s」：%v", it.mctx.Title, merr))
						}
						continue
					}
					didOK := false
					if needNfo {
						xmlBytes, xerr := MarshalMovieNFO(meta)
						if xerr != nil {
							atomic.AddInt64(&mFailA, 1)
						} else if _, werr := dstDrv.WriteStream(ctx, nfoPath, int64(len(xmlBytes)), bytes.NewReader(xmlBytes), !keepExisting); werr != nil && !(keepExisting && errors.Is(werr, storage.ErrAlreadyExists)) {
							atomic.AddInt64(&mFailA, 1)
						} else if werr == nil {
							markDirListing(dirCache, &dirMu, nfoPath)
							didOK = true
						} else {
							markDirListing(dirCache, &dirMu, nfoPath)
						}
					}
					if needPoster && meta.PosterURL != "" {
						if n, aerr := saveArtworkToTargets(ctx, dstDrv, meta.PosterURL, proxyURL, []string{cleanSlashPath(path.Join(outDir, posterStem))}, !keepExisting, dirCache, &dirMu); aerr != nil {
							atomic.AddInt64(&mFailA, 1)
						} else if n > 0 {
							didOK = true
						}
					}
					if needFanart && meta.FanartURL != "" {
						if n, aerr := saveArtworkToTargets(ctx, dstDrv, meta.FanartURL, proxyURL, []string{cleanSlashPath(path.Join(outDir, fanartStem))}, !keepExisting, dirCache, &dirMu); aerr != nil {
							atomic.AddInt64(&mFailA, 1)
						} else if n > 0 {
							didOK = true
						}
					}
					if needLogo && meta.ClearLogoURL != "" {
						if n, aerr := saveArtworkToTargets(ctx, dstDrv, meta.ClearLogoURL, proxyURL, []string{cleanSlashPath(path.Join(outDir, logoStem))}, !keepExisting, dirCache, &dirMu); aerr != nil {
							atomic.AddInt64(&mFailA, 1)
						} else if n > 0 {
							didOK = true
						}
					}
					if didOK {
						atomic.AddInt64(&mOkA, 1)
					} else {
						atomic.AddInt64(&mSkipA, 1)
					}
				}
			}()
		}
		mwg.Wait()
		okCnt += int(mOkA)
		skipCnt += int(mSkipA)
		failCnt += int(mFailA)
	}

	// 2. TV Shows: Phase 1 (series + season metadata serial per show), Phase 2 (episodes bounded parallel)
	for groupKey, eps := range showGroups {
		if ctx.Err() != nil {
			break
		}
		if len(eps) == 0 {
			continue
		}
		isFlat := strings.HasPrefix(groupKey, "flat:")
		showRootRel := groupKey
		if isFlat {
			showRootRel = ""
		}
		showOutDir := cleanSlashPath(path.Join(outPath, showRootRel))
		tvshowNFOPath := cleanSlashPath(path.Join(showOutDir, "tvshow.nfo"))
		var existingShow ParsedNFOEx
		showNFOExists := false
		if !isFlat {
			if ex, ok := readExistingNFO(ctx, dstDrv, tvshowNFOPath); ok {
				existingShow = ex
				showNFOExists = true
			}
		}
		// Pick best representative: explicit ID > non-Specials season > first item.
		repCtx := eps[0].mctx
		bestRepScore := -1
		for _, ep := range eps {
			score := 0
			if ep.mctx.IDs.TMDBID > 0 || ep.mctx.IDs.IMDBID != "" || ep.mctx.IDs.TVDBID != "" || ep.mctx.IDs.BangumiID > 0 {
				score += 4
			}
			if ep.mctx.Season > 0 {
				score += 2
			}
			if ep.mctx.Year != "" {
				score += 1
			}
			if score > bestRepScore {
				bestRepScore = score
				repCtx = ep.mctx
			}
		}
		// When tvshow.nfo is locked or unsafe XML, preserve tvshow.nfo & show-level artwork while still scraping new seasons/episodes.
		skipShowWrite := existingShow.Locked || existingShow.UnsafeXML
		showMeta, serr := resolveFullTVMeta(ctx, db, source, lang, tmdbKey, bgmTok, fanartKey, proxyURL, imgQuality, maxActors, repCtx, existingShow)
		if serr != nil {
			failCnt += len(eps)
			if logFn != nil {
				logFn("warn", fmt.Sprintf("剧集刮削未命中「%s」：%v", repCtx.Title, serr))
			}
			continue
		}

		// L1: tvshow.nfo + poster/fanart/clearlogo at show root (skipped for flat root or locked show)
		if !isFlat && !skipShowWrite {
			if writeNfo && (!keepExisting || !showNFOExists) {
				if raw, xerr := MarshalTVShowNFO(showMeta); xerr == nil {
					if _, werr := dstDrv.WriteStream(ctx, tvshowNFOPath, int64(len(raw)), bytes.NewReader(raw), !keepExisting); werr == nil {
						markDirListing(dirCache, &dirMu, tvshowNFOPath)
						okCnt++
					} else if keepExisting && errors.Is(werr, storage.ErrAlreadyExists) {
						markDirListing(dirCache, &dirMu, tvshowNFOPath)
					} else {
						failCnt++
					}
				}
			}
			if dlPoster && showMeta.PosterURL != "" && (!keepExisting || !artworkAliasExists(ctx, dstDrv, showOutDir, []string{"poster"}, dirCache, &dirMu)) {
				if _, aerr := saveArtworkToTargets(ctx, dstDrv, showMeta.PosterURL, proxyURL, []string{cleanSlashPath(path.Join(showOutDir, "poster"))}, !keepExisting, dirCache, &dirMu); aerr != nil {
					failCnt++
					if logFn != nil {
						logFn("warn", fmt.Sprintf("剧集海报写入失败「%s」：%s", showMeta.Title, SanitizeErrForLog(aerr)))
					}
				}
			}
			if dlFanart && showMeta.FanartURL != "" && (!keepExisting || !artworkAliasExists(ctx, dstDrv, showOutDir, []string{"fanart", "backdrop"}, dirCache, &dirMu)) {
				if _, aerr := saveArtworkToTargets(ctx, dstDrv, showMeta.FanartURL, proxyURL, []string{cleanSlashPath(path.Join(showOutDir, "fanart"))}, !keepExisting, dirCache, &dirMu); aerr != nil {
					failCnt++
					if logFn != nil {
						logFn("warn", fmt.Sprintf("剧集背景图写入失败「%s」：%s", showMeta.Title, SanitizeErrForLog(aerr)))
					}
				}
			}
			if dlLogo && showMeta.ClearLogoURL != "" && (!keepExisting || !artworkAliasExists(ctx, dstDrv, showOutDir, []string{"clearlogo", "logo"}, dirCache, &dirMu)) {
				if _, aerr := saveArtworkToTargets(ctx, dstDrv, showMeta.ClearLogoURL, proxyURL, []string{cleanSlashPath(path.Join(showOutDir, "clearlogo"))}, !keepExisting, dirCache, &dirMu); aerr != nil {
					failCnt++
					if logFn != nil {
						logFn("warn", fmt.Sprintf("剧集 ClearLogo 写入失败「%s」：%s", showMeta.Title, SanitizeErrForLog(aerr)))
					}
				}
			}
		}

		// L2: Season metadata cached per season (optionally loaded from TMDB episode group or local episodegroup.json)
		seasonCache := make(map[int]RichSeasonMeta)
		seasonDirs := make(map[int]string)
		for _, ep := range eps {
			if ep.mctx.SeasonDirRel != "" {
				seasonDirs[ep.mctx.Season] = ep.mctx.SeasonDirRel
			}
		}
		if opts.EnableEpisodeGroup && !isFlat {
			egJSONPath := cleanSlashPath(path.Join(showOutDir, "episodegroup.json"))
			egTXTPath := cleanSlashPath(path.Join(showOutDir, "episodegroup.txt"))
			loadedFromLocal := false
			if opts.LocalEpisodeGroup {
				if rc, _, rerr := dstDrv.OpenRead(ctx, egJSONPath); rerr == nil {
					rawEG, _ := io.ReadAll(io.LimitReader(rc, 2<<20))
					_ = rc.Close()
					var egFile LocalEpisodeGroupFile
					if json.Unmarshal(rawEG, &egFile) == nil && len(egFile.Seasons) > 0 {
						for sn, sm := range egFile.Seasons {
							seasonCache[sn] = sm
						}
						loadedFromLocal = true
						if logFn != nil {
							logFn("info", fmt.Sprintf("已从本地 episodegroup.json 加载剧集组映射：%s（%d 季）", showMeta.Title, len(egFile.Seasons)))
						}
					}
				}
			}
			if !loadedFromLocal && showMeta.TMDBID > 0 && tmdbKey != "" {
				gid := ""
				if rc, _, rerr := dstDrv.OpenRead(ctx, egTXTPath); rerr == nil {
					rawID, _ := io.ReadAll(io.LimitReader(rc, 256))
					_ = rc.Close()
					gid = strings.TrimSpace(string(rawID))
				}
				if gid != "" {
					if egFile, gerr := FetchTMDBEpisodeGroupDetail(ctx, db, tmdbKey, lang, proxyURL, imgQuality, showMeta.TMDBID, gid); gerr == nil && len(egFile.Seasons) > 0 {
						for sn, sm := range egFile.Seasons {
							seasonCache[sn] = sm
						}
						if opts.LocalEpisodeGroup {
							if raw, merr := json.MarshalIndent(egFile, "", "  "); merr == nil {
								_, _ = dstDrv.WriteStream(ctx, egJSONPath, int64(len(raw)), bytes.NewReader(raw), true)
								markDirListing(dirCache, &dirMu, egJSONPath)
							}
						}
						if logFn != nil {
							logFn("info", fmt.Sprintf("已应用 TMDB 剧集组映射：%s（%s）", showMeta.Title, gid))
						}
					}
				}
			}
		}
		var bgmNorm, bgmSpec map[int]RichEpisodeMeta
		var bgmEpErr error
		if showMeta.BangumiID > 0 && (source == "bangumi" || source == "hybrid") && (!opts.MetaSourcesApplied || opts.BangumiEnabled) {
			bgmEpProxy := proxyURL
			if opts.MetaSourcesApplied {
				bgmEpProxy = opts.BangumiProxyURL
			}
			bgmNorm, bgmSpec, bgmEpErr = FetchBangumiEpisodes(ctx, db, bgmTok, bgmEpProxy, showMeta.BangumiID)
			if bgmEpErr != nil && logFn != nil {
				logFn("warn", fmt.Sprintf("拉取 Bangumi 剧集列表失败：%s：%v", showMeta.Title, bgmEpErr))
			}
		}

		seasonsSeen := make(map[int]bool)
		seasonFetchFailed := make(map[int]bool)
		var seasonActorLists [][]RichActor
		for _, ep := range eps {
			sNum := ep.mctx.Season
			if seasonsSeen[sNum] {
				continue
			}
			seasonsSeen[sNum] = true
			sm, preloaded := seasonCache[sNum]
			tmdbSeasonErr := false
			if !preloaded && showMeta.TMDBID > 0 && tmdbKey != "" {
				if fetched, ferr := FetchTMDBSeasonFull(ctx, db, tmdbKey, lang, proxyURL, imgQuality, showMeta.TMDBID, sNum); ferr == nil {
					sm = fetched
				} else {
					tmdbSeasonErr = true
					if logFn != nil {
						logFn("warn", fmt.Sprintf("拉取 TMDB 剧集季元数据失败：%s S%02d：%v", showMeta.Title, sNum, ferr))
					}
				}
			}
			if len(sm.Actors) > 0 {
				seasonActorLists = append(seasonActorLists, sm.Actors)
			}
			if sm.Episodes == nil {
				sm.SeasonNumber = sNum
				sm.Episodes = make(map[int]RichEpisodeMeta)
			}
			if sm.PosterURL == "" && showMeta.SeasonPosters != nil {
				sm.PosterURL = showMeta.SeasonPosters[sNum]
			}
			// Merge Bangumi episodes (in hybrid mode with TMDB ID, only merge bgmNorm for Season 1 so later seasons aren't overwritten).
			if showMeta.BangumiID > 0 {
				var bgmMap map[int]RichEpisodeMeta
				if sNum == 0 {
					bgmMap = bgmSpec
					if len(bgmMap) == 0 && (source == "bangumi" || showMeta.TMDBID == 0) {
						bgmMap = bgmNorm
					}
				} else if source == "hybrid" && showMeta.TMDBID > 0 && sNum > 1 {
					bgmMap = nil
				} else {
					bgmMap = bgmNorm
				}
				for eNum, bep := range bgmMap {
					cur, exists := sm.Episodes[eNum]
					if !exists {
						bep.Season = sNum
						bep.ShowTitle = showMeta.Title
						sm.Episodes[eNum] = bep
					} else {
						cur.BangumiEpID = bep.BangumiEpID
						if (IsGenericEpisodeTitle(cur.Title, "") || !containsHan(cur.Title) || NeedsChineseLocalization(cur.Title)) && containsHan(bep.Title) && !NeedsChineseLocalization(bep.Title) {
							cur.Title = bep.Title
						}
						if (!IsUsefulPlot(cur.Plot) || NeedsChineseLocalization(cur.Plot)) && IsUsefulPlot(bep.Plot) {
							cur.Plot = bep.Plot
						}
						sm.Episodes[eNum] = cur
					}
				}
			}
			if (tmdbSeasonErr || (showMeta.TMDBID == 0 && bgmEpErr != nil)) && len(sm.Episodes) == 0 {
				seasonFetchFailed[sNum] = true
			}
			seasonCache[sNum] = sm

			// Write season.nfo + seasonXX-poster at show root + poster inside season dir (skip shared root when flat).
			if !isFlat {
				sDirRel := seasonDirs[sNum]
				if sDirRel != "" && writeNfo && !seasonFetchFailed[sNum] {
					sOutDir := cleanSlashPath(path.Join(outPath, sDirRel))
					sNFOPath := cleanSlashPath(path.Join(sOutDir, "season.nfo"))
					existingSeason, hasSeasonNFO := readExistingNFO(ctx, dstDrv, sNFOPath)
					if !(hasSeasonNFO && (existingSeason.Locked || existingSeason.UnsafeXML)) && (!keepExisting || !hasSeasonNFO) {
						if raw, xerr := MarshalSeasonNFO(sm); xerr == nil {
							_, _ = dstDrv.WriteStream(ctx, sNFOPath, int64(len(raw)), bytes.NewReader(raw), !keepExisting)
							markDirListing(dirCache, &dirMu, sNFOPath)
						}
					}
				}
				if dlSeasonPoster && sm.PosterURL != "" {
					var targets []string
					rootStem := seasonPosterRootName(sNum)
					if !keepExisting || !artworkAliasExists(ctx, dstDrv, showOutDir, []string{rootStem}, dirCache, &dirMu) {
						targets = append(targets, cleanSlashPath(path.Join(showOutDir, rootStem)))
					}
					if sDirRel != "" {
						sOutDir := cleanSlashPath(path.Join(outPath, sDirRel))
						if !keepExisting || !artworkAliasExists(ctx, dstDrv, sOutDir, []string{"poster"}, dirCache, &dirMu) {
							targets = append(targets, cleanSlashPath(path.Join(sOutDir, "poster")))
						}
					}
					if len(targets) > 0 {
						_, _ = saveArtworkToTargets(ctx, dstDrv, sm.PosterURL, proxyURL, targets, !keepExisting, dirCache, &dirMu)
					}
				}
			}
		}

		// Ensure all regular seasons aired dates are known when placing S00 specials.
		hasSpecials := false
		for _, ep := range eps {
			if ep.mctx.Season == 0 {
				hasSpecials = true
				break
			}
		}
		if hasSpecials && showMeta.TMDBID > 0 && tmdbKey != "" {
			maxReg := showMeta.TotalSeasons
			if maxReg <= 0 {
				maxReg = 1
			}
			for sn := 1; sn <= maxReg && sn <= 10; sn++ {
				if _, ok := seasonCache[sn]; !ok {
					if fetched, ferr := FetchTMDBSeasonFull(ctx, db, tmdbKey, lang, proxyURL, imgQuality, showMeta.TMDBID, sn); ferr == nil {
						seasonCache[sn] = fetched
					}
				}
			}
		}
		var regularSeasons []int
		for sn := range seasonCache {
			if sn > 0 {
				regularSeasons = append(regularSeasons, sn)
			}
		}
		sort.Ints(regularSeasons)

		// Build absolute-episode map (e.g. Ep 26 -> S02E01) when implicit-season episodes exceed Season 1.
		needAbsMap := false
		for _, ep := range eps {
			if !ep.mctx.HasSeasonDir && ep.mctx.Season == 1 && !reHasExplicitSE.MatchString(path.Base(ep.rel)) {
				if sm1, ok := seasonCache[1]; ok {
					if _, hit := sm1.Episodes[ep.mctx.Episode]; !hit {
						needAbsMap = true
						break
					}
				}
			}
		}
		absMap := make(map[int]absEpTarget)
		if needAbsMap && showMeta.TMDBID > 0 && showMeta.TotalSeasons > 1 && tmdbKey != "" {
			maxReg := showMeta.TotalSeasons
			if maxReg > 10 {
				maxReg = 10
			}
			absMap = buildAbsoluteEpisodeMap(maxReg, seasonCache, func(sn int) (RichSeasonMeta, error) {
				return FetchTMDBSeasonFull(ctx, db, tmdbKey, lang, proxyURL, imgQuality, showMeta.TMDBID, sn)
			}, logFn, showMeta.Title)
		}

		// L3: Bounded concurrent episode writer pool
		var okA, skipA, failA int64
		epCh := make(chan scrapeItem, len(eps))
		for _, ep := range eps {
			epCh <- ep
		}
		close(epCh)
		workers := conc
		if workers > len(eps) {
			workers = len(eps)
		}
		var wg sync.WaitGroup
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for ep := range epCh {
					if ctx.Err() != nil {
						return
					}
					epOutDir := cleanSlashPath(path.Join(outPath, ep.mctx.FileDirRel))
					stemBase, _ := StripMediaCompoundExt(path.Base(ep.rel))
					epNFO := cleanSlashPath(path.Join(epOutDir, truncateFilenameStem(stemBase, ".nfo", 240)+".nfo"))
					thumbStem := truncateFilenameStem(stemBase, "-thumb.jpg", 240) + "-thumb"
					var existingEp ParsedNFOEx
					hasEpNFO := false
					needNfo := false
					if writeNfo {
						existingEp, hasEpNFO = readExistingNFO(ctx, dstDrv, epNFO)
						if hasEpNFO && (existingEp.Locked || existingEp.UnsafeXML) {
							needNfo = false
						} else {
							needNfo = !keepExisting || !hasEpNFO
						}
					}
					needThumb := dlEpThumb && (!keepExisting || !artworkAliasExists(ctx, dstDrv, epOutDir, []string{thumbStem}, dirCache, &dirMu))
					if !needNfo && !needThumb {
						atomic.AddInt64(&skipA, 1)
						continue
					}
					sm := seasonCache[ep.mctx.Season]
					em, found := sm.Episodes[ep.mctx.Episode]
					if !found && !ep.mctx.HasSeasonDir && ep.mctx.Season == 1 && !reHasExplicitSE.MatchString(path.Base(ep.rel)) {
						if mapped, ok := absMap[ep.mctx.Episode]; ok {
							if msm, ok2 := seasonCache[mapped.Season]; ok2 {
								if mem, ok3 := msm.Episodes[mapped.Episode]; ok3 {
									em = mem
									em.Season = mapped.Season
									em.Episode = mapped.Episode
									found = true
								}
							}
						}
					}
					if !found {
						if seasonFetchFailed[ep.mctx.Season] {
							atomic.AddInt64(&failA, 1)
							continue
						}
						if logFn != nil {
							logFn("warn", fmt.Sprintf("未命中剧集单集元数据：%s S%02dE%02d（%s）", showMeta.Title, ep.mctx.Season, ep.mctx.Episode, path.Base(ep.rel)))
						}
						em = RichEpisodeMeta{
							Season:    ep.mctx.Season,
							Episode:   ep.mctx.Episode,
							Title:     fmt.Sprintf("第 %d 集", ep.mctx.Episode),
							ShowTitle: showMeta.Title,
						}
					} else {
						em.ShowTitle = showMeta.Title
						if opts.CleanEpisodeName && em.Title != "" {
							em.Title = CleanEpisodeName(em.Title)
						}
						if em.Title == "" {
							em.Title = fmt.Sprintf("第 %d 集", ep.mctx.Episode)
						}
						if ep.mctx.Season == 0 {
							placeSpecialEpisode(&em, regularSeasons, seasonCache, showMeta.Premiered)
						}
					}
					didOK := false
					if needNfo {
						var raw []byte
						var xerr error
						if ep.mctx.EpisodeEnd > ep.mctx.Episode && ep.mctx.EpisodeEnd-ep.mctx.Episode <= 12 {
							multi := make([]RichEpisodeMeta, 0, ep.mctx.EpisodeEnd-ep.mctx.Episode+1)
							for en := ep.mctx.Episode; en <= ep.mctx.EpisodeEnd; en++ {
								item, ok := sm.Episodes[en]
								if !ok && !ep.mctx.HasSeasonDir && ep.mctx.Season == 1 && !reHasExplicitSE.MatchString(path.Base(ep.rel)) {
									if mapped, mok := absMap[en]; mok {
										if msm, ok2 := seasonCache[mapped.Season]; ok2 {
											if mem, ok3 := msm.Episodes[mapped.Episode]; ok3 {
												item = mem
												item.Season = mapped.Season
												item.Episode = mapped.Episode
												ok = true
											}
										}
									}
								}
								if !ok {
									item = RichEpisodeMeta{
										Season:    ep.mctx.Season,
										Episode:   en,
										Title:     fmt.Sprintf("第 %d 集", en),
										ShowTitle: showMeta.Title,
									}
								} else {
									item.ShowTitle = showMeta.Title
									if item.Title == "" {
										item.Title = fmt.Sprintf("第 %d 集", en)
									}
									if ep.mctx.Season == 0 {
										placeSpecialEpisode(&item, regularSeasons, seasonCache, showMeta.Premiered)
									}
								}
								multi = append(multi, item)
							}
							raw, xerr = MarshalMultiEpisodeNFO(multi)
						} else {
							raw, xerr = MarshalEpisodeNFO(em)
						}
						if xerr == nil {
							if !keepExisting && hasEpNFO && !existingEp.Locked && existingEp.LockedFields != "" && bytes.Count(bytes.ToLower(raw), []byte("<episodedetails")) <= 1 {
								if isFieldLocked(existingEp.LockedFields, "title") && existingEp.Title != "" {
									if next, c := replaceDirectXMLTag(raw, "title", existingEp.Title); c {
										raw = next
									}
								}
								if isFieldLocked(existingEp.LockedFields, "plot") && existingEp.Plot != "" {
									if next, c := replaceDirectXMLTag(raw, "plot", existingEp.Plot); c {
										raw = next
									}
								}
								if isFieldLocked(existingEp.LockedFields, "outline") && existingEp.Outline != "" {
									if next, c := replaceDirectXMLTag(raw, "outline", existingEp.Outline); c {
										raw = next
									}
								}
							}
							if _, werr := dstDrv.WriteStream(ctx, epNFO, int64(len(raw)), bytes.NewReader(raw), !keepExisting); werr == nil {
								markDirListing(dirCache, &dirMu, epNFO)
								didOK = true
							} else if keepExisting && errors.Is(werr, storage.ErrAlreadyExists) {
								markDirListing(dirCache, &dirMu, epNFO)
							} else {
								atomic.AddInt64(&failA, 1)
							}
						}
					}
					if needThumb && em.StillURL != "" {
						if n, aerr := saveArtworkToTargets(ctx, dstDrv, em.StillURL, proxyURL, []string{cleanSlashPath(path.Join(epOutDir, thumbStem))}, !keepExisting, dirCache, &dirMu); aerr != nil {
							atomic.AddInt64(&failA, 1)
						} else if n > 0 {
							didOK = true
						}
					}
					if didOK {
						atomic.AddInt64(&okA, 1)
					} else {
						atomic.AddInt64(&skipA, 1)
					}
				}
			}()
		}
		wg.Wait()
		if opts.MergeSeasonCast && !isFlat && !skipShowWrite && writeNfo && len(seasonActorLists) > 0 && (!keepExisting || !showNFOExists) {
			mergedActors := MergeSeriesSeasonActors(showMeta.Actors, seasonActorLists)
			if len(mergedActors) > 0 {
				showMeta.Actors = EnrichActorsList(ctx, db, tmdbKey, proxyURL, mergedActors, opts, maxActors)
				if raw, xerr := MarshalTVShowNFO(showMeta); xerr == nil {
					_, _ = dstDrv.WriteStream(ctx, tvshowNFOPath, int64(len(raw)), bytes.NewReader(raw), true)
					markDirListing(dirCache, &dirMu, tvshowNFOPath)
				}
			}
		}
		okCnt += int(okA)
		skipCnt += int(skipA)
		failCnt += int(failA)
	}
	return okCnt, skipCnt, failCnt
}

// RunMetadataCompleteWithDB delegates to RunMetadataCompleteWithFilter with empty task filters.
func RunMetadataCompleteWithDB(
	ctx context.Context,
	db *store.DB,
	dstDrv storage.Driver,
	targetRoot string,
	sys store.SystemSettings,
	cfg map[string]any,
	lookupFn func(ctx context.Context, mediaType, title, year string) (MediaIdentifyResult, bool),
) (filled, skipped, failed int) {
	return RunMetadataCompleteWithFilter(ctx, db, dstDrv, targetRoot, sys, cfg, store.FilterOptions{}, ResolvedPlugin{}, lookupFn)
}

// RunMetadataCompleteWithFilter upgrades completion to reuse existing NFO TMDB/Bangumi IDs,
// apply task filters, cache ancestor show IDs, and patch placeholder titles/plots concurrently.
func RunMetadataCompleteWithFilter(
	ctx context.Context,
	db *store.DB,
	dstDrv storage.Driver,
	targetRoot string,
	sys store.SystemSettings,
	cfg map[string]any,
	filter store.FilterOptions,
	skipPlug ResolvedPlugin,
	lookupFn func(ctx context.Context, mediaType, title, year string) (MediaIdentifyResult, bool),
) (filled, skipped, failed int) {
	// Keep fast test-hook compatibility when lookupFn is explicitly injected.
	if lookupFn != nil {
		return RunMetadataComplete(ctx, dstDrv, targetRoot, sys, cfg, lookupFn)
	}
	source := strings.ToLower(cfgNonEmptyStr(cfg, "source", "tmdb"))
	lang := cfgNonEmptyStr(cfg, "lang", sys.TmdbLang)
	if lang == "" {
		lang = "zh-CN"
	}
	var opts MetaRuntimeOptions
	if db != nil {
		if plugs, perr := db.ListPlugins(); perr == nil {
			opts = BuildMetaRuntimeOptionsWithPlugins(sys, cfg, plugs)
		} else {
			opts = BuildMetaRuntimeOptions(sys, cfg)
		}
	} else {
		opts = BuildMetaRuntimeOptions(sys, cfg)
	}
	refreshScope := ParseEpisodeRefreshScope(cfgNonEmptyStr(cfg, "episodeRefreshScope", "NoOverview,NoImage"))
	lookbackDays := cfgInt(cfg, "episodeRefreshLookbackDays", 365)
	fillNfo := cfgBool(cfg, "fillNfo", true)
	fillPoster := cfgBool(cfg, "fillPoster", true)
	fillFanart := cfgBool(cfg, "fillFanart", false)
	fillLogo := cfgBool(cfg, "fillClearlogo", true)
	fillSeasonPoster := cfgBool(cfg, "fillSeasonPoster", true)
	fillEpThumb := cfgBool(cfg, "fillEpisodeThumb", true)
	fillMissingFields := cfgBool(cfg, "fillMissingFields", true)
	conc := clampMetaConc(cfg)
	if !fillNfo && !fillPoster && !fillFanart && !fillLogo && !fillSeasonPoster && !fillEpThumb && !fillMissingFields {
		return 0, 0, 0
	}
	rawProxyOverride, hasProxyOverride := cfg["proxyUrl"]
	proxyOverride := strings.TrimSpace(fmt.Sprint(rawProxyOverride))
	if !hasProxyOverride || rawProxyOverride == nil {
		proxyOverride = ""
	}
	normProxy := func(u string) string {
		return strings.TrimRight(strings.ToLower(strings.TrimSpace(u)), "/")
	}
	proxyChanged := proxyOverride != "" && normProxy(proxyOverride) != normProxy(sys.ProxyURL)
	proxyURL := sys.ProxyURL
	if proxyOverride != "" {
		proxyURL = proxyOverride
		opts.TMDBProxyURL = proxyOverride
		opts.BangumiProxyURL = proxyOverride
		opts.DoubanProxyURL = proxyOverride
		opts.FanartProxyURL = proxyOverride
	}
	ctx = WithMetaRuntimeOptions(ctx, opts)
	tmdbKey := cfgNonEmptyStr(cfg, "tmdbApiKey", "")
	bgmTok := cfgNonEmptyStr(cfg, "bangumiToken", "")
	if !proxyChanged {
		if tmdbKey == "" {
			tmdbKey = sys.TmdbAPIKey
		}
		if bgmTok == "" {
			bgmTok = sys.BangumiToken
		}
	}
	if opts.MetaSourcesApplied && !opts.TMDBEnabled {
		tmdbKey = ""
	}
	if opts.MetaSourcesApplied && !opts.BangumiEnabled && source == "bangumi" {
		return 0, 0, 0
	}
	if source == "douban" {
		if strings.TrimSpace(tmdbKey) != "" {
			source = "hybrid"
		} else {
			return 0, 0, 0
		}
	}
	wantHanComp := strings.HasPrefix(strings.ToLower(lang), "zh")
	aiCompActive := wantHanComp && opts.AITranslateEnabled && strings.TrimSpace(opts.AIBaseURL) != "" && strings.TrimSpace(opts.AIAPIKey) != ""
	if (source == "tmdb" || source == "hybrid") && strings.TrimSpace(tmdbKey) == "" {
		if source == "hybrid" && (!opts.MetaSourcesApplied || opts.BangumiEnabled) {
			source = "bangumi"
		} else if !aiCompActive {
			return 0, 0, 0
		}
	}
	if !proxyChanged && opts.MetaSourcesApplied && (source == "tmdb" || source == "hybrid") {
		proxyURL = opts.TMDBProxyURL
	} else if !proxyChanged && opts.MetaSourcesApplied && source == "bangumi" {
		proxyURL = opts.BangumiProxyURL
	}

	// First pass: run scrape with keepExisting=true (automatically reuses existing NFO IDs & fills missing layers/artwork).
	// Do NOT inject sys.TmdbAPIKey into scrapeCfg so RunMetadataScrape preserves its proxyChanged isolation guard.
	scrapeCfg := cloneMap(cfg)
	scrapeCfg["source"] = source
	scrapeCfg["lang"] = lang
	scrapeCfg["writeNfo"] = fillNfo
	scrapeCfg["downloadPoster"] = fillPoster
	scrapeCfg["downloadFanart"] = fillFanart
	scrapeCfg["downloadClearlogo"] = fillLogo
	scrapeCfg["downloadSeasonPoster"] = fillSeasonPoster
	scrapeCfg["downloadEpisodeThumb"] = fillEpThumb
	scrapeCfg["keepExisting"] = true
	filled, skipped, failed = RunMetadataScrape(ctx, db, dstDrv, targetRoot, dstDrv, targetRoot, sys, scrapeCfg, filter, skipPlug, nil)

	// Second pass: optionally patch placeholder titles ("第 1 集") and empty plots inside existing NFOs.
	var aiCompFails atomic.Int32
	if fillMissingFields && (strings.TrimSpace(tmdbKey) != "" || source == "bangumi" || source == "hybrid" || aiCompActive) {
		files, err := walkStorage(ctx, dstDrv, targetRoot)
		if err == nil {
			filtered := filterMetaEntries(files, filter, skipPlug)
			var nfos []storage.Entry
			for _, f := range filtered {
				if !f.IsDir && strings.EqualFold(filepath.Ext(f.Name), ".nfo") {
					nfos = append(nfos, f)
				}
			}
			var mu sync.Mutex
			dirCache := make(map[string]map[string]bool)
			ancTMDBCache := make(map[string]int)
			ancBGMCache := make(map[string]int)
			getAncTMDB := func(filePath string) int {
				dir := path.Dir(filePath)
				mu.Lock()
				if v, ok := ancTMDBCache[dir]; ok {
					mu.Unlock()
					return v
				}
				mu.Unlock()
				v := readShowTMDBIDFromAncestors(ctx, dstDrv, filePath)
				mu.Lock()
				ancTMDBCache[dir] = v
				mu.Unlock()
				return v
			}
			getAncBGM := func(filePath string) int {
				dir := path.Dir(filePath)
				mu.Lock()
				if v, ok := ancBGMCache[dir]; ok {
					mu.Unlock()
					return v
				}
				mu.Unlock()
				v := readShowBangumiIDFromAncestors(ctx, dstDrv, filePath)
				mu.Lock()
				ancBGMCache[dir] = v
				mu.Unlock()
				return v
			}
			ch := make(chan storage.Entry, len(nfos))
			for _, f := range nfos {
				ch <- f
			}
			close(ch)
			workers := conc
			if len(nfos) < workers {
				workers = len(nfos)
			}
			var wg sync.WaitGroup
			for w := 0; w < workers; w++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					for f := range ch {
						if ctx.Err() != nil {
							return
						}
						if lookbackDays > 0 && f.MtimeNs > 0 && time.Since(time.Unix(0, f.MtimeNs)) > time.Duration(lookbackDays)*24*time.Hour {
							continue
						}
						rc, _, rerr := dstDrv.OpenRead(ctx, f.Path)
						if rerr != nil {
							continue
						}
						raw, rerr2 := io.ReadAll(io.LimitReader(rc, (2<<20)+1))
						_ = rc.Close()
						if rerr2 != nil || len(raw) == 0 || len(raw) > (2<<20) {
							mu.Lock()
							failed++
							mu.Unlock()
							continue
						}
						parsed := ParseNFOExtended(raw)
						if parsed.UnsafeXML || parsed.Locked || parsed.RootTag != "episodedetails" || parsed.Episode <= 0 || !parsed.HasSeason {
							continue
						}
						lockTitle := isFieldLocked(parsed.LockedFields, "title")
						lockPlot := isFieldLocked(parsed.LockedFields, "plot")
						lockAired := isFieldLocked(parsed.LockedFields, "aired")
						stem, _ := StripMediaCompoundExt(f.Name)
						epDir := cleanSlashPath(path.Dir(f.Path))
						needTitle := !lockTitle && refreshScope["defaultepisodename"] && (IsGenericEpisodeTitle(parsed.Title, stem) || IsDefaultEpisodeTitle(parsed.Title))
						if !needTitle && !lockTitle && (refreshScope["nooverview"] || !refreshScope["nonchineseoverview"]) && IsGenericEpisodeTitle(parsed.Title, stem) {
							needTitle = true
						}
						needPlot := !lockPlot && ((refreshScope["nooverview"] && !IsUsefulPlot(parsed.Plot)) ||
							(refreshScope["nonchineseoverview"] && strings.TrimSpace(parsed.Plot) != "" && !IsChineseText(parsed.Plot)))
						safeThumbStem := truncateFilenameStem(stem, "-thumb.jpg", 240) + "-thumb"
						needThumb := fillEpThumb && refreshScope["noimage"] && !artworkAliasExists(ctx, dstDrv, epDir, []string{safeThumbStem}, dirCache, &mu)
						if !needTitle && !needPlot && !needThumb {
							continue
						}
						var em RichEpisodeMeta
						found := false
						if strings.TrimSpace(tmdbKey) != "" {
							if showID := getAncTMDB(f.Path); showID > 0 {
								if sm, serr := FetchTMDBSeasonFull(ctx, db, tmdbKey, lang, proxyURL, "original", showID, parsed.Season); serr == nil {
									if cand, ok := sm.Episodes[parsed.Episode]; ok {
										em, found = cand, true
									}
								} else {
									mu.Lock()
									failed++
									mu.Unlock()
								}
							}
						}
						if !found && parsed.Season <= 1 && (!opts.MetaSourcesApplied || opts.BangumiEnabled) {
							if bgmID := getAncBGM(f.Path); bgmID > 0 {
								bgmProxy := proxyURL
								if !proxyChanged && opts.MetaSourcesApplied {
									bgmProxy = opts.BangumiProxyURL
								}
								if norm, spec, eerr := FetchBangumiEpisodes(ctx, db, bgmTok, bgmProxy, bgmID); eerr == nil {
									mp := norm
									if parsed.Season == 0 {
										mp = spec
									}
									if cand, ok := mp[parsed.Episode]; ok {
										em, found = cand, true
									}
								} else {
									mu.Lock()
									failed++
									mu.Unlock()
								}
							}
						}
						if !found && !aiCompActive {
							continue
						}
						epChanged := false
						patches := make(map[string]string)
						wantSimp := opts.ConvertToSimplified && strings.HasPrefix(strings.ToLower(lang), "zh-cn")
						if needTitle {
							t := ""
							if found && !IsGenericEpisodeTitle(em.Title, "") && !IsDefaultEpisodeTitle(em.Title) {
								t = em.Title
								if opts.CleanEpisodeName {
									t = CleanEpisodeName(t)
								}
							} else if aiCompActive && strings.TrimSpace(parsed.Title) != "" && NeedsChineseLocalization(parsed.Title) {
								t = parsed.Title
							}
							if aiCompActive && t != "" && NeedsChineseLocalization(t) && aiCompFails.Load() < aiScrapeCircuitLimit {
								if zh, terr := TranslateViaOpenAIWithCache(ctx, db, opts.AIBaseURL, opts.AIAPIKey, opts.AIModel, opts.AIProxyURL, ClampAITimeout(opts.AITimeoutSec), t, "title"); terr == nil && zh != "" {
									aiCompFails.Store(0)
									t = zh
								} else if terr != nil {
									aiCompFails.Add(1)
								}
							}
							if wantSimp && t != "" {
								t = ConvertTraditionalToSimplified(t)
							}
							if t != "" && t != parsed.Title && (!wantHanComp || !NeedsChineseLocalization(t)) {
								patches["title"] = t
							}
						}
						if needPlot {
							p := ""
							if found && IsUsefulPlot(em.Plot) {
								p = em.Plot
							} else if aiCompActive && strings.TrimSpace(parsed.Plot) != "" && NeedsChineseLocalization(parsed.Plot) {
								p = parsed.Plot
							}
							if aiCompActive && p != "" && NeedsChineseLocalization(p) && aiCompFails.Load() < aiScrapeCircuitLimit {
								if zh, terr := TranslateViaOpenAIWithCache(ctx, db, opts.AIBaseURL, opts.AIAPIKey, opts.AIModel, opts.AIProxyURL, ClampAITimeout(opts.AITimeoutSec), p, "plot"); terr == nil && zh != "" {
									aiCompFails.Store(0)
									p = zh
								} else if terr != nil {
									aiCompFails.Add(1)
								}
							}
							if wantSimp && p != "" {
								p = ConvertTraditionalToSimplified(p)
							}
							if p != "" && (!opts.BlockNonFallbackOverview || IsOverviewAllowedByFallback(p, opts.FallbackLanguages)) {
								if p != parsed.Plot {
									patches["plot"] = p
									patches["outline"] = p
								}
							}
						}
						if parsed.Aired == "" && !lockAired && em.Aired != "" {
							patches["aired"] = em.Aired
						}
						if len(patches) > 0 {
							outBytes, changed := PatchNFOFields(raw, patches, false)
							if changed {
								if _, werr := dstDrv.WriteStream(ctx, f.Path, int64(len(outBytes)), bytes.NewReader(outBytes), true); werr == nil {
									epChanged = true
								} else {
									mu.Lock()
									failed++
									mu.Unlock()
								}
							}
						}
						if needThumb && em.StillURL != "" {
							if n, aerr := saveArtworkToTargets(ctx, dstDrv, em.StillURL, proxyURL, []string{cleanSlashPath(path.Join(epDir, safeThumbStem))}, false, dirCache, &mu); aerr == nil && n > 0 {
								epChanged = true
							} else if aerr != nil {
								mu.Lock()
								failed++
								mu.Unlock()
							}
						}
						if epChanged {
							mu.Lock()
							filled++
							mu.Unlock()
						}
					}
				}()
			}
			wg.Wait()
		}
	}
	return filled, skipped, failed
}

// RunMetadataZhWithDB upgrades localization with kana detection, multi-region TMDB fallback,
// English <genre> dictionary mapping, Bangumi anime fallback, and optional OpenAI-compatible translation.
func RunMetadataZhWithDB(
	ctx context.Context,
	db *store.DB,
	dstDrv storage.Driver,
	targetRoot string,
	sys store.SystemSettings,
	cfg map[string]any,
	lookupFn func(ctx context.Context, mediaType string, tmdbID int, query, year string) (MediaIdentifyResult, bool),
) (updated, skipped, failed int) {
	return RunMetadataZhWithDBFiltered(ctx, db, dstDrv, targetRoot, sys, cfg, store.FilterOptions{}, ResolvedPlugin{}, lookupFn)
}

// RunMetadataZhWithDBFiltered runs Chinese metadata localization while honoring task filters/ext_skip
// and caching ancestor show TMDB/Bangumi IDs to avoid N+1 remote directory reads.
func RunMetadataZhWithDBFiltered(
	ctx context.Context,
	db *store.DB,
	dstDrv storage.Driver,
	targetRoot string,
	sys store.SystemSettings,
	cfg map[string]any,
	filter store.FilterOptions,
	skipPlug ResolvedPlugin,
	lookupFn func(ctx context.Context, mediaType string, tmdbID int, query, year string) (MediaIdentifyResult, bool),
) (updated, skipped, failed int) {
	if lookupFn != nil {
		return RunMetadataZh(ctx, dstDrv, targetRoot, sys, cfg, lookupFn)
	}
	lang := cfgNonEmptyStr(cfg, "lang", sys.TmdbLang)
	if lang == "" {
		lang = "zh-CN"
	}
	var opts MetaRuntimeOptions
	if db != nil {
		if plugs, perr := db.ListPlugins(); perr == nil {
			opts = BuildMetaRuntimeOptionsWithPlugins(sys, cfg, plugs)
		} else {
			opts = BuildMetaRuntimeOptions(sys, cfg)
		}
	} else {
		opts = BuildMetaRuntimeOptions(sys, cfg)
	}
	wantHan := strings.HasPrefix(strings.ToLower(lang), "zh")
	translateTitle := cfgBool(cfg, "translateTitle", true)
	translatePlot := cfgBool(cfg, "translatePlot", true)
	translateGenre := cfgBool(cfg, "translateGenre", true)
	translateTagline := cfgBool(cfg, "translateTagline", true)
	onlyNonChinese := cfgBool(cfg, "onlyNonChinese", true)
	fallbackBangumi := cfgBool(cfg, "fallbackBangumi", true)
	aiFallback := cfgBool(cfg, "aiFallback", sys.MetaAITranslateEnabled)
	aiBaseOverride := strings.TrimSpace(cfgNonEmptyStr(cfg, "aiBaseUrl", ""))
	aiBaseChanged := aiBaseOverride != "" && strings.TrimRight(strings.ToLower(aiBaseOverride), "/") != strings.TrimRight(strings.ToLower(strings.TrimSpace(sys.MetaAIBaseURL)), "/")
	aiBase := sys.MetaAIBaseURL
	if aiBaseOverride != "" {
		aiBase = aiBaseOverride
	}
	aiModel := cfgNonEmptyStr(cfg, "aiModel", sys.MetaAIModel)
	rawProxyOverride, hasProxyOverride := cfg["proxyUrl"]
	proxyOverride := strings.TrimSpace(fmt.Sprint(rawProxyOverride))
	if !hasProxyOverride || rawProxyOverride == nil {
		proxyOverride = ""
	}
	normProxy := func(u string) string {
		return strings.TrimRight(strings.ToLower(strings.TrimSpace(u)), "/")
	}
	proxyChanged := proxyOverride != "" && normProxy(proxyOverride) != normProxy(sys.ProxyURL)
	aiProxyURL := ResolveAIProxyURL(sys)
	aiProxyChanged := proxyOverride != "" && normProxy(proxyOverride) != normProxy(aiProxyURL)
	aiKey := cfgNonEmptyStr(cfg, "aiApiKey", "")
	if aiKey == "" && !aiBaseChanged && !aiProxyChanged {
		aiKey = sys.MetaAIAPIKey
	}
	zhProxyURL := sys.ProxyURL
	aiTimeout := ResolveAITimeout(sys)
	if proxyOverride != "" {
		aiProxyURL = proxyOverride
		zhProxyURL = proxyOverride
		opts.TMDBProxyURL = proxyOverride
		opts.BangumiProxyURL = proxyOverride
		opts.DoubanProxyURL = proxyOverride
		opts.FanartProxyURL = proxyOverride
	}
	ctx = WithMetaRuntimeOptions(ctx, opts)
	zhTMDBKey := cfgNonEmptyStr(cfg, "tmdbApiKey", "")
	zhBGMTok := cfgNonEmptyStr(cfg, "bangumiToken", "")
	if !proxyChanged {
		if zhTMDBKey == "" {
			zhTMDBKey = sys.TmdbAPIKey
		}
		if zhBGMTok == "" {
			zhBGMTok = sys.BangumiToken
		}
	}
	if opts.MetaSourcesApplied {
		if !opts.TMDBEnabled {
			zhTMDBKey = ""
		}
		if !opts.BangumiEnabled {
			fallbackBangumi = false
		}
		if !proxyChanged {
			zhProxyURL = opts.TMDBProxyURL
		}
	}

	if !translateTitle && !translatePlot && !translateGenre && !translateTagline {
		return 0, 0, 0
	}
	if strings.TrimSpace(zhTMDBKey) == "" && !aiFallback && !translateGenre && !fallbackBangumi {
		return 0, 0, 1
	}

	files, err := walkStorage(ctx, dstDrv, targetRoot)
	if err != nil {
		return 0, 0, 1
	}
	files = filterMetaEntries(files, filter, skipPlug)
	ancTMDBCache := make(map[string]int)
	ancBGMCache := make(map[string]int)
	getAncTMDB := func(filePath string) int {
		dir := filepath.Dir(filePath)
		if v, ok := ancTMDBCache[dir]; ok {
			return v
		}
		v := readShowTMDBIDFromAncestors(ctx, dstDrv, filePath)
		ancTMDBCache[dir] = v
		return v
	}
	getAncBGM := func(filePath string) int {
		dir := filepath.Dir(filePath)
		if v, ok := ancBGMCache[dir]; ok {
			return v
		}
		v := readShowBangumiIDFromAncestors(ctx, dstDrv, filePath)
		ancBGMCache[dir] = v
		return v
	}
	aiConsecFails := 0
	aiTripped := false
	for _, f := range files {
		if ctx.Err() != nil {
			break
		}
		if f.IsDir || !strings.EqualFold(filepath.Ext(f.Name), ".nfo") {
			continue
		}
		rc, _, rerr := dstDrv.OpenRead(ctx, f.Path)
		if rerr != nil {
			failed++
			continue
		}
		raw, rerr := io.ReadAll(io.LimitReader(rc, (2<<20)+1))
		_ = rc.Close()
		if rerr != nil || len(raw) == 0 || len(raw) > (2<<20) {
			failed++
			continue
		}
		parsed := ParseNFOExtended(raw)
		if parsed.UnsafeXML || parsed.Locked {
			skipped++
			continue
		}
		b2i := func(b bool) int {
			if b {
				return 1
			}
			return 0
		}
		hasTMDB := strings.TrimSpace(zhTMDBKey) != ""
		hasAI := aiFallback && aiBase != "" && aiKey != ""
		hasAnyProvider := hasTMDB || fallbackBangumi || hasAI
		policyFP := fmt.Sprintf("t%d_p%d_l%d_g%d_b%d_a%d_o%d_tk%d_ak%d_d%d_s%d_bf%d_m%s", b2i(translateTitle), b2i(translatePlot), b2i(translateTagline), b2i(translateGenre), b2i(fallbackBangumi), b2i(aiFallback), b2i(onlyNonChinese), b2i(hasTMDB), b2i(hasAI), b2i(opts.DoubanFallback && (!opts.MetaSourcesApplied || opts.DoubanEnabled)), b2i(opts.ConvertToSimplified), b2i(opts.BlockNonFallbackOverview), aiModel)
		zhSkipKey := ""
		if parsed.RootTag == "episodedetails" || parsed.RootTag == "season" {
			ancT := getAncTMDB(f.Path)
			ancB := getAncBGM(f.Path)
			if parsed.TMDBID > 0 || parsed.BangumiID > 0 || ancT > 0 || ancB > 0 {
				zhSkipKey = fmt.Sprintf("neg:zh:%s:tmdb:%d:bgm:%d:ancT:%d:ancB:%d:s%d:e%d:%s:%s", parsed.RootTag, parsed.TMDBID, parsed.BangumiID, ancT, ancB, parsed.Season, parsed.Episode, lang, policyFP)
			}
		} else if parsed.TMDBID > 0 {
			zhSkipKey = fmt.Sprintf("neg:zh:%s:tmdb:%d:s%d:e%d:%s:%s", parsed.RootTag, parsed.TMDBID, parsed.Season, parsed.Episode, lang, policyFP)
		} else if parsed.BangumiID > 0 {
			zhSkipKey = fmt.Sprintf("neg:zh:%s:bgm:%d:s%d:e%d:%s:%s", parsed.RootTag, parsed.BangumiID, parsed.Season, parsed.Episode, lang, policyFP)
		}
		if zhSkipKey != "" && isNegCacheHit(db, zhSkipKey) {
			skipped++
			continue
		}
		hadProviderErr := false
		hadAIFail := false
		isMultiEp := bytes.Count(bytes.ToLower(raw), []byte("<episodedetails")) > 1
		lockTitle := isFieldLocked(parsed.LockedFields, "title")
		lockPlot := isFieldLocked(parsed.LockedFields, "plot")
		lockTagline := isFieldLocked(parsed.LockedFields, "tagline")
		lockGenre := isFieldLocked(parsed.LockedFields, "genre")
		doGenre := translateGenre && !lockGenre
		needTitle := !isMultiEp && translateTitle && !lockTitle && (!onlyNonChinese || parsed.Title == "" || NeedsChineseLocalization(parsed.Title))
		needPlot := !isMultiEp && translatePlot && !lockPlot && (!onlyNonChinese || parsed.Plot == "" || NeedsChineseLocalization(parsed.Plot))
		needTagline := !isMultiEp && translateTagline && !lockTagline && parsed.Tagline != "" && (!onlyNonChinese || NeedsChineseLocalization(parsed.Tagline))
		needGenre := doGenre && len(parsed.Genres) > 0
		if !needTitle && !needPlot && !needTagline && !needGenre {
			skipped++
			continue
		}

		patches := make(map[string]string)
		mediaType := "movie"
		if parsed.RootTag == "tvshow" || parsed.RootTag == "episodedetails" || parsed.RootTag == "season" {
			mediaType = "tv"
		}
		query := parsed.OriginalTitle
		if query == "" {
			query = parsed.Title
		}

		// 1. TMDB multi-region fallback (zero extra request for movie/tvshow via translations!)
		if (needTitle || needPlot || needTagline) && zhTMDBKey != "" {
			if parsed.RootTag == "episodedetails" && parsed.Episode > 0 && parsed.HasSeason {
				showID := getAncTMDB(f.Path)
				if showID > 0 {
					if sm, serr := FetchTMDBSeasonFull(ctx, db, zhTMDBKey, lang, zhProxyURL, "original", showID, parsed.Season); serr == nil {
						if em, ok := sm.Episodes[parsed.Episode]; ok {
							if needTitle && em.Title != "" && (!wantHan || !NeedsChineseLocalization(em.Title)) {
								patches["title"] = em.Title
								needTitle = false
							}
							if needPlot && em.Plot != "" && (!wantHan || !NeedsChineseLocalization(em.Plot)) {
								patches["plot"] = em.Plot
								needPlot = false
							}
						}
					} else {
						hadProviderErr = true
					}
				}
			} else if parsed.RootTag == "season" && parsed.HasSeason {
				showID := getAncTMDB(f.Path)
				if showID > 0 {
					if sm, serr := FetchTMDBSeasonFull(ctx, db, zhTMDBKey, lang, zhProxyURL, "original", showID, parsed.Season); serr == nil {
						if needTitle && sm.Title != "" && (!wantHan || !NeedsChineseLocalization(sm.Title)) {
							patches["title"] = sm.Title
							needTitle = false
						}
						if needPlot && sm.Plot != "" && (!wantHan || !NeedsChineseLocalization(sm.Plot)) {
							patches["plot"] = sm.Plot
							needPlot = false
						}
					} else {
						hadProviderErr = true
					}
				}
			} else {
				tid := parsed.TMDBID
				if tid == 0 && parsed.IMDBID != "" {
					if mType, foundID, err := FindTMDBByExternalID(ctx, db, zhTMDBKey, lang, zhProxyURL, "imdb_id", parsed.IMDBID); err == nil && (mType == "" || mType == mediaType) {
						tid = foundID
					} else if err != nil {
						hadProviderErr = true
					}
				}
				if tid == 0 && parsed.TVDBID != "" {
					if mType, foundID, err := FindTMDBByExternalID(ctx, db, zhTMDBKey, lang, zhProxyURL, "tvdb_id", parsed.TVDBID); err == nil && (mType == "" || mType == mediaType) {
						tid = foundID
					} else if err != nil {
						hadProviderErr = true
					}
				}
				if tid == 0 && query != "" {
					chs, eng := SplitChsEngTitles(query)
					if best, ok, serr := SearchTMDBMultiStepErr(ctx, zhTMDBKey, lang, zhProxyURL, mediaType, chs, eng, parsed.Year); ok {
						tid = best.TMDBID
					} else if serr != nil {
						hadProviderErr = true
					}
				}
				if tid > 0 {
					var m RichMediaMeta
					var merr error
					if mediaType == "tv" {
						m, merr = FetchTMDBTVFull(ctx, db, zhTMDBKey, lang, zhProxyURL, "original", tid, 0)
					} else {
						m, merr = FetchTMDBMovieFull(ctx, db, zhTMDBKey, lang, zhProxyURL, "original", tid, 0)
					}
					if merr == nil {
						if needTitle && m.Title != "" && (!wantHan || !NeedsChineseLocalization(m.Title)) {
							patches["title"] = m.Title
							needTitle = false
						}
						if needPlot && m.Plot != "" && (!wantHan || !NeedsChineseLocalization(m.Plot)) {
							patches["plot"] = m.Plot
							needPlot = false
						}
						if needTagline && m.Tagline != "" && (!wantHan || !NeedsChineseLocalization(m.Tagline)) {
							patches["tagline"] = m.Tagline
							needTagline = false
						}
					} else {
						hadProviderErr = true
					}
				}
			}
		}

		// 2. Bangumi fallback for anime if still missing Chinese
		if fallbackBangumi && (needTitle || needPlot) && (parsed.RootTag == "tvshow" || parsed.RootTag == "movie" || parsed.RootTag == "episodedetails") {
			zhBGMProxy := zhProxyURL
			if !proxyChanged && opts.MetaSourcesApplied {
				zhBGMProxy = opts.BangumiProxyURL
			}
			bgmID := 0
			if parsed.RootTag == "episodedetails" {
				// Episode NFO's own uniqueid[bangumi] is BangumiEpID, NOT the show SubjectID;
				// ancestor tvshow.nfo Bangumi ID applies only to Season 1 / specials.
				if parsed.HasSeason && parsed.Season <= 1 {
					bgmID = getAncBGM(f.Path)
				}
			} else {
				bgmID = parsed.BangumiID
				if bgmID == 0 && query != "" {
					if res, berr := IdentifyBangumi(ctx, zhBGMTok, zhBGMProxy, query); berr != nil {
						hadProviderErr = true
					} else if len(res) > 0 {
						chs, eng := SplitChsEngTitles(query)
						if best, ok := SelectBestCandidate(res, chs, eng, parsed.Year); ok {
							bgmID = best.BangumiID
						}
					}
				}
			}
			if bgmID > 0 {
				if parsed.RootTag == "episodedetails" && parsed.Episode > 0 {
					if norm, spec, eerr := FetchBangumiEpisodes(ctx, db, zhBGMTok, zhBGMProxy, bgmID); eerr != nil {
						hadProviderErr = true
					} else {
						mp := norm
						if parsed.Season == 0 {
							mp = spec
						}
						if em, ok := mp[parsed.Episode]; ok {
							if needTitle && containsHan(em.Title) && !NeedsChineseLocalization(em.Title) {
								patches["title"] = em.Title
								needTitle = false
							}
							if needPlot && IsUsefulPlot(em.Plot) && !NeedsChineseLocalization(em.Plot) {
								patches["plot"] = em.Plot
								needPlot = false
							}
						}
					}
				} else if bm, berr := FetchBangumiSubjectFull(ctx, db, zhBGMTok, zhBGMProxy, bgmID); berr != nil {
					hadProviderErr = true
				} else {
					if needTitle && containsHan(bm.Title) && !NeedsChineseLocalization(bm.Title) {
						patches["title"] = bm.Title
						needTitle = false
					}
					if needPlot && IsUsefulPlot(bm.Plot) && !NeedsChineseLocalization(bm.Plot) {
						patches["plot"] = bm.Plot
						needPlot = false
					}
				}
			}
		}

		// 2.5 Douban fallback for movie/tvshow when TMDB & Bangumi didn't supply Chinese
		if opts.DoubanFallback && (!opts.MetaSourcesApplied || opts.DoubanEnabled) && wantHan && (needTitle || needPlot) && (parsed.RootTag == "tvshow" || parsed.RootTag == "movie") && strings.TrimRight(effectiveTMDBAPIBase(ctx), "/") == "https://api.themoviedb.org" {
			tmpMeta := RichMediaMeta{Title: parsed.Title, OriginalTitle: parsed.OriginalTitle, Plot: parsed.Plot}
			doubanProxy := zhProxyURL
			if opts.MetaSourcesApplied {
				doubanProxy = opts.DoubanProxyURL
			}
			applyDoubanMetaFallback(ctx, db, doubanProxy, mediaType, query, parsed.Year, &tmpMeta, opts.ConvertToSimplified)
			if needTitle && IsChineseText(tmpMeta.Title) && !NeedsChineseLocalization(tmpMeta.Title) {
				patches["title"] = tmpMeta.Title
				needTitle = false
			}
			if needPlot && IsUsefulPlot(tmpMeta.Plot) && !NeedsChineseLocalization(tmpMeta.Plot) {
				patches["plot"] = tmpMeta.Plot
				needPlot = false
			}
		}

		// 3. Optional OpenAI-compatible AI translation fallback (circuit-breaker after 3 consecutive failures)
		if aiFallback && aiBase != "" && aiKey != "" && wantHan && !aiTripped {
			callAI := func(text, field string) (string, bool) {
				if aiTripped {
					return "", false
				}
				if zh, terr := TranslateViaOpenAIWithCache(ctx, db, aiBase, aiKey, aiModel, aiProxyURL, aiTimeout, text, field); terr != nil {
					hadProviderErr = true
					hadAIFail = true
					aiConsecFails++
					if aiConsecFails >= 3 {
						aiTripped = true
					}
					return "", false
				} else {
					aiConsecFails = 0
					return zh, true
				}
			}
			if needTitle && parsed.Title != "" && NeedsChineseLocalization(parsed.Title) {
				if zh, ok := callAI(parsed.Title, "title"); ok {
					patches["title"] = zh
				}
			}
			if needPlot && parsed.Plot != "" && NeedsChineseLocalization(parsed.Plot) {
				if zh, ok := callAI(parsed.Plot, "plot"); ok {
					patches["plot"] = zh
				}
			}
			if needTagline && parsed.Tagline != "" && NeedsChineseLocalization(parsed.Tagline) {
				if zh, ok := callAI(parsed.Tagline, "tagline"); ok {
					patches["tagline"] = zh
				}
			}
		}

		if opts.ConvertToSimplified && wantHan && (strings.HasPrefix(strings.ToLower(lang), "zh-cn") || strings.HasPrefix(strings.ToLower(lang), "zh-sg") || strings.EqualFold(lang, "zh")) {
			for _, k := range []string{"title", "plot", "tagline"} {
				if v, ok := patches[k]; ok {
					patches[k] = ConvertTraditionalToSimplified(v)
				}
			}
			if needTitle && parsed.Title != "" && patches["title"] == "" {
				if s := ConvertTraditionalToSimplified(parsed.Title); s != parsed.Title {
					patches["title"] = s
				}
			}
			if needPlot && parsed.Plot != "" && patches["plot"] == "" {
				if s := ConvertTraditionalToSimplified(parsed.Plot); s != parsed.Plot {
					patches["plot"] = s
				}
			}
		}
		if opts.BlockNonFallbackOverview && patches["plot"] != "" && !IsOverviewAllowedByFallback(patches["plot"], opts.FallbackLanguages) {
			delete(patches, "plot")
		}
		if opts.PinyinSortTitle && (parsed.RootTag == "tvshow" || parsed.RootTag == "movie") && !hasDirectXMLTag(raw, "sorttitle") {
			titleForSort := patches["title"]
			if titleForSort == "" {
				titleForSort = parsed.Title
			}
			if st := BuildPinyinSortTitle(titleForSort); st != "" {
				patches["sorttitle"] = st
			}
		}
		if p, ok := patches["plot"]; ok && strings.TrimSpace(p) != "" {
			if strings.TrimSpace(parsed.Outline) == "" || NeedsChineseLocalization(parsed.Outline) {
				patches["outline"] = p
			}
		}
		outBytes, changed := PatchNFOFields(raw, patches, doGenre)
		if !changed {
			if zhSkipKey != "" && hasAnyProvider && !isMultiEp && !hadProviderErr && !aiTripped && ctx.Err() == nil && (needTitle || needPlot || needTagline) {
				setNegCache(db, zhSkipKey, "zh", 24*time.Hour)
			}
			if hadAIFail {
				failed++
			} else {
				skipped++
			}
			continue
		}
		if _, werr := dstDrv.WriteStream(ctx, f.Path, int64(len(outBytes)), bytes.NewReader(outBytes), true); werr != nil {
			failed++
			continue
		}
		updated++
	}
	return updated, skipped, failed
}

// truncateFilenameStem keeps len(stem)+len(suffix) within maxBytes on valid UTF-8 rune boundaries
// so sidecar suffixes (-poster, -fanart, -clearlogo, -thumb) do not trigger ENAMETOOLONG.
func truncateFilenameStem(stem, suffix string, maxBytes int) string {
	budget := maxBytes - len(suffix)
	if budget <= 0 {
		return ""
	}
	if len(stem) <= budget {
		return stem
	}
	end := 0
	for i := range stem {
		if i > budget {
			break
		}
		end = i
	}
	if end == 0 && len(stem) > 0 {
		_, size := utf8.DecodeRuneInString(stem)
		if size <= budget {
			return stem[:size]
		}
		return ""
	}
	return stem[:end]
}
