package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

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
		fetched := make(map[string]bool)
		if err == nil {
			for _, e := range entries {
				if !e.IsDir {
					fetched[strings.ToLower(e.Name)] = true
				}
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
	if rerr != nil || len(raw) == 0 {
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
	negKey := ""
	if !hasExplicitID {
		negKey = fmt.Sprintf("neg:meta:movie:%s:%s:%s", source, normalizeCompareTitle(mctx.Title), mctx.Year)
		if isNegCacheHit(db, negKey) {
			return RichMediaMeta{}, fmt.Errorf("未匹配到电影「%s」（负缓存命中）", mctx.Title)
		}
	}
	if source == "bangumi" {
		if bgmID == 0 {
			best, ok, berr := SearchBangumiMultiStepErr(ctx, bgmTok, proxyURL, mctx.ChsTitle, mctx.EngTitle, mctx.Title, mctx.Year)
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
		if bgmID == 0 && containsHan(mctx.ChsTitle) {
			if res, berr := IdentifyBangumi(ctx, bgmTok, proxyURL, mctx.ChsTitle); berr == nil && len(res) > 0 {
				if best, ok := SelectBestCandidate(res, mctx.ChsTitle, mctx.EngTitle, meta.Year); ok {
					bgmID = best.BangumiID
				} else if best, ok := SelectBestCandidate(res, meta.Title, meta.OriginalTitle, meta.Year); ok {
					bgmID = best.BangumiID
				}
			}
		}
		if bgmID > 0 {
			if bm, berr := FetchBangumiSubjectFull(ctx, db, bgmTok, proxyURL, bgmID); berr == nil {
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
	EnrichWithFanart(ctx, db, fanartKey, proxyURL, lang, &meta)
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
	negKey := ""
	if !hasExplicitID {
		negKey = fmt.Sprintf("neg:meta:tv:%s:%s:%s", source, normalizeCompareTitle(mctx.Title), mctx.Year)
		if isNegCacheHit(db, negKey) {
			return RichMediaMeta{}, fmt.Errorf("未匹配到剧集「%s」（负缓存命中）", mctx.Title)
		}
	}
	if source == "bangumi" {
		if bgmID == 0 {
			best, ok, berr := SearchBangumiMultiStepErr(ctx, bgmTok, proxyURL, mctx.ChsTitle, mctx.EngTitle, mctx.Title, mctx.Year)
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
	if source == "hybrid" {
		if bgmID == 0 {
			q := mctx.ChsTitle
			if q == "" {
				q = meta.Title
			}
			if res, berr := IdentifyBangumi(ctx, bgmTok, proxyURL, q); berr == nil && len(res) > 0 {
				if best, ok := SelectBestCandidate(res, mctx.ChsTitle, mctx.EngTitle, meta.Year); ok {
					bgmID = best.BangumiID
				} else if best, ok := SelectBestCandidate(res, meta.Title, meta.OriginalTitle, meta.Year); ok {
					bgmID = best.BangumiID
				}
			}
		}
		if bgmID > 0 {
			if bm, berr := FetchBangumiSubjectFull(ctx, db, bgmTok, proxyURL, bgmID); berr == nil {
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
	EnrichWithFanart(ctx, db, fanartKey, proxyURL, lang, &meta)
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
	source := strings.ToLower(cfgNonEmptyStr(cfg, "source", "tmdb"))
	lang := cfgNonEmptyStr(cfg, "lang", sys.TmdbLang)
	if lang == "" {
		lang = "zh-CN"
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
	}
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
		if source == "hybrid" {
			source = "bangumi"
			if logFn != nil {
				logFn("warn", "未配置 TMDB API 密钥，hybrid 自动降级为 Bangumi 刮削")
			}
		} else {
			if logFn != nil {
				logFn("warn", "未配置 TMDB API 密钥（请在「插件 → 媒体刮削」配置），跳过自动刮削")
			}
			return 0, 0, 0
		}
	}

	files, err := walkStorage(ctx, srcDrv, inPath)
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
					stemRel := cleanSlashPath(path.Join(outDir, stemBase))
					nfoPath := stemRel + ".nfo"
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
						posterStem = stemBase + "-poster"
						fanartStem = stemBase + "-fanart"
						logoStem = stemBase + "-clearlogo"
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
						} else if _, werr := dstDrv.WriteStream(ctx, nfoPath, int64(len(xmlBytes)), bytes.NewReader(xmlBytes), !keepExisting); werr != nil {
							atomic.AddInt64(&mFailA, 1)
						} else {
							markDirListing(dirCache, &dirMu, nfoPath)
							didOK = true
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
					} else {
						failCnt++
					}
				}
			}
			if dlPoster && showMeta.PosterURL != "" && (!keepExisting || !artworkAliasExists(ctx, dstDrv, showOutDir, []string{"poster"}, dirCache, &dirMu)) {
				_, _ = saveArtworkToTargets(ctx, dstDrv, showMeta.PosterURL, proxyURL, []string{cleanSlashPath(path.Join(showOutDir, "poster"))}, !keepExisting, dirCache, &dirMu)
			}
			if dlFanart && showMeta.FanartURL != "" && (!keepExisting || !artworkAliasExists(ctx, dstDrv, showOutDir, []string{"fanart", "backdrop"}, dirCache, &dirMu)) {
				_, _ = saveArtworkToTargets(ctx, dstDrv, showMeta.FanartURL, proxyURL, []string{cleanSlashPath(path.Join(showOutDir, "fanart"))}, !keepExisting, dirCache, &dirMu)
			}
			if dlLogo && showMeta.ClearLogoURL != "" && (!keepExisting || !artworkAliasExists(ctx, dstDrv, showOutDir, []string{"clearlogo", "logo"}, dirCache, &dirMu)) {
				_, _ = saveArtworkToTargets(ctx, dstDrv, showMeta.ClearLogoURL, proxyURL, []string{cleanSlashPath(path.Join(showOutDir, "clearlogo"))}, !keepExisting, dirCache, &dirMu)
			}
		}

		// L2: Season metadata cached per season
		seasonCache := make(map[int]RichSeasonMeta)
		seasonDirs := make(map[int]string)
		for _, ep := range eps {
			if ep.mctx.SeasonDirRel != "" {
				seasonDirs[ep.mctx.Season] = ep.mctx.SeasonDirRel
			}
		}
		var bgmNorm, bgmSpec map[int]RichEpisodeMeta
		var bgmEpErr error
		if showMeta.BangumiID > 0 && (source == "bangumi" || source == "hybrid") {
			bgmNorm, bgmSpec, bgmEpErr = FetchBangumiEpisodes(ctx, db, bgmTok, proxyURL, showMeta.BangumiID)
			if bgmEpErr != nil && logFn != nil {
				logFn("warn", fmt.Sprintf("拉取 Bangumi 剧集列表失败：%s：%v", showMeta.Title, bgmEpErr))
			}
		}

		seasonsSeen := make(map[int]bool)
		seasonFetchFailed := make(map[int]bool)
		for _, ep := range eps {
			sNum := ep.mctx.Season
			if seasonsSeen[sNum] {
				continue
			}
			seasonsSeen[sNum] = true
			var sm RichSeasonMeta
			tmdbSeasonErr := false
			if showMeta.TMDBID > 0 && tmdbKey != "" {
				if fetched, ferr := FetchTMDBSeasonFull(ctx, db, tmdbKey, lang, proxyURL, imgQuality, showMeta.TMDBID, sNum); ferr == nil {
					sm = fetched
				} else {
					tmdbSeasonErr = true
					if logFn != nil {
						logFn("warn", fmt.Sprintf("拉取 TMDB 剧集季元数据失败：%s S%02d：%v", showMeta.Title, sNum, ferr))
					}
				}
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
					epNFO := cleanSlashPath(path.Join(epOutDir, stemBase+".nfo"))
					thumbStem := stemBase + "-thumb"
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
		okCnt += int(okA)
		skipCnt += int(skipA)
		failCnt += int(failA)
	}
	return okCnt, skipCnt, failCnt
}

func fileExistsByStat(ctx context.Context, drv storage.Driver, p string) bool {
	_, err := drv.Stat(ctx, p)
	return err == nil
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
	}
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
	if source == "douban" {
		if strings.TrimSpace(tmdbKey) != "" {
			source = "hybrid"
		} else {
			return 0, 0, 0
		}
	}
	if (source == "tmdb" || source == "hybrid") && strings.TrimSpace(tmdbKey) == "" {
		if source == "hybrid" {
			source = "bangumi"
		} else {
			return 0, 0, 0
		}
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
	if fillMissingFields && (strings.TrimSpace(tmdbKey) != "" || source == "bangumi" || source == "hybrid") {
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
						rc, _, rerr := dstDrv.OpenRead(ctx, f.Path)
						if rerr != nil {
							continue
						}
						raw, _ := io.ReadAll(io.LimitReader(rc, (2<<20)+1))
						_ = rc.Close()
						parsed := ParseNFOExtended(raw)
						if parsed.UnsafeXML || parsed.Locked || parsed.RootTag != "episodedetails" || parsed.Episode <= 0 || !parsed.HasSeason {
							continue
						}
						lockTitle := isFieldLocked(parsed.LockedFields, "title")
						lockPlot := isFieldLocked(parsed.LockedFields, "plot")
						lockAired := isFieldLocked(parsed.LockedFields, "aired")
						stem, _ := StripMediaCompoundExt(f.Name)
						needTitle := !lockTitle && IsGenericEpisodeTitle(parsed.Title, stem)
						needPlot := !lockPlot && !IsUsefulPlot(parsed.Plot)
						if !needTitle && !needPlot {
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
						if !found && parsed.Season <= 1 {
							if bgmID := getAncBGM(f.Path); bgmID > 0 {
								if norm, spec, eerr := FetchBangumiEpisodes(ctx, db, bgmTok, proxyURL, bgmID); eerr == nil {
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
						if !found {
							continue
						}
						patches := make(map[string]string)
						if needTitle && !IsGenericEpisodeTitle(em.Title, "") {
							patches["title"] = em.Title
						}
						if needPlot && IsUsefulPlot(em.Plot) {
							patches["plot"] = em.Plot
							patches["outline"] = em.Plot
						}
						if parsed.Aired == "" && !lockAired && em.Aired != "" {
							patches["aired"] = em.Aired
						}
						if len(patches) == 0 {
							continue
						}
						outBytes, changed := PatchNFOFields(raw, patches, false)
						if changed {
							if _, werr := dstDrv.WriteStream(ctx, f.Path, int64(len(outBytes)), bytes.NewReader(outBytes), true); werr == nil {
								mu.Lock()
								filled++
								mu.Unlock()
							} else {
								mu.Lock()
								failed++
								mu.Unlock()
							}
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
	wantHan := strings.HasPrefix(strings.ToLower(lang), "zh")
	translateTitle := cfgBool(cfg, "translateTitle", true)
	translatePlot := cfgBool(cfg, "translatePlot", true)
	translateGenre := cfgBool(cfg, "translateGenre", true)
	translateTagline := cfgBool(cfg, "translateTagline", true)
	onlyNonChinese := cfgBool(cfg, "onlyNonChinese", true)
	fallbackBangumi := cfgBool(cfg, "fallbackBangumi", true)
	aiFallback := cfgBool(cfg, "aiFallback", false)
	aiBaseOverride := strings.TrimSpace(cfgNonEmptyStr(cfg, "aiBaseUrl", ""))
	aiBaseChanged := aiBaseOverride != "" && strings.TrimRight(strings.ToLower(aiBaseOverride), "/") != strings.TrimRight(strings.ToLower(strings.TrimSpace(sys.MetaAIBaseURL)), "/")
	aiBase := sys.MetaAIBaseURL
	if aiBaseOverride != "" {
		aiBase = aiBaseOverride
	}
	aiKey := cfgNonEmptyStr(cfg, "aiApiKey", "")
	if aiKey == "" && !aiBaseChanged {
		aiKey = sys.MetaAIAPIKey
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
	zhProxyURL := sys.ProxyURL
	if proxyOverride != "" {
		zhProxyURL = proxyOverride
	}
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
		if rerr != nil || len(raw) == 0 {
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
		policyFP := fmt.Sprintf("t%d_p%d_l%d_g%d_b%d_a%d_o%d_tk%d_ak%d_m%s", b2i(translateTitle), b2i(translatePlot), b2i(translateTagline), b2i(translateGenre), b2i(fallbackBangumi), b2i(aiFallback), b2i(onlyNonChinese), b2i(hasTMDB), b2i(hasAI), aiModel)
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
					if res, berr := IdentifyBangumi(ctx, zhBGMTok, zhProxyURL, query); berr != nil {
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
					if norm, spec, eerr := FetchBangumiEpisodes(ctx, db, zhBGMTok, zhProxyURL, bgmID); eerr != nil {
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
				} else if bm, berr := FetchBangumiSubjectFull(ctx, db, zhBGMTok, zhProxyURL, bgmID); berr != nil {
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

		// 3. Optional OpenAI-compatible AI translation fallback (circuit-breaker after 3 consecutive failures)
		if aiFallback && aiBase != "" && aiKey != "" && wantHan && !aiTripped {
			callAI := func(text, field string) (string, bool) {
				if aiTripped {
					return "", false
				}
				if zh, terr := TranslateViaOpenAI(ctx, aiBase, aiKey, aiModel, zhProxyURL, text, field); terr != nil {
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
