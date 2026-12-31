package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

const (
	doubanMobileUA = "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Mobile/15E148 MicroMessenger/8.0.42"
	doubanPCUA     = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	doubanCacheTTL = 24 * time.Hour
)

// Package-level overridable bases for offline unit tests.
var (
	doubanRexxarBase  = "https://m.douban.com"
	doubanSuggestBase = "https://movie.douban.com"
)

const (
	identifyCacheTTL    = 5 * time.Minute
	identifyCacheMaxCap = 256
)

type identifyCacheEntry struct {
	expiresAt time.Time
	items     []MediaIdentifyResult
}

var (
	identifyCacheMu sync.Mutex
	identifyCache   = make(map[string]identifyCacheEntry)
)

// ClearIdentifyCache clears the in-memory short-term metadata identify cache.
func ClearIdentifyCache() {
	identifyCacheMu.Lock()
	identifyCache = make(map[string]identifyCacheEntry)
	identifyCacheMu.Unlock()
}

func isDefaultDoubanBase() bool {
	return doubanRexxarBase == "https://m.douban.com" && doubanSuggestBase == "https://movie.douban.com"
}

func getIdentifyCache(key string) ([]MediaIdentifyResult, bool) {
	if !isDefaultDoubanBase() {
		return nil, false
	}
	now := time.Now()
	identifyCacheMu.Lock()
	ent, ok := identifyCache[key]
	if ok && now.After(ent.expiresAt) {
		delete(identifyCache, key)
		ok = false
	}
	identifyCacheMu.Unlock()
	if !ok {
		return nil, false
	}
	cp := make([]MediaIdentifyResult, len(ent.items))
	copy(cp, ent.items)
	return cp, true
}

func setIdentifyCache(key string, items []MediaIdentifyResult) {
	if !isDefaultDoubanBase() || len(items) == 0 {
		return
	}
	now := time.Now()
	cp := make([]MediaIdentifyResult, len(items))
	copy(cp, items)
	identifyCacheMu.Lock()
	if len(identifyCache) >= identifyCacheMaxCap {
		for k, v := range identifyCache {
			if now.After(v.expiresAt) {
				delete(identifyCache, k)
			}
		}
		if len(identifyCache) >= identifyCacheMaxCap {
			identifyCache = make(map[string]identifyCacheEntry)
		}
	}
	identifyCache[key] = identifyCacheEntry{expiresAt: now.Add(identifyCacheTTL), items: cp}
	identifyCacheMu.Unlock()
}

var (
	reDoubanPosterFile = regexp.MustCompile(`/public/(p\d+\.(?:jpg|jpeg|png|webp))`)
	reDoubanSeasonCN   = regexp.MustCompile(`第\s*([一二三四五六七八九十百零\d]+)\s*季`)
	reDoubanSeasonEN   = regexp.MustCompile(`(?i)(?:^|[\s._-])(?:S(\d{1,2})|Season\s*(\d{1,2}))(?:$|[\s._-])`)
	reDoubanYear       = regexp.MustCompile(`\b((?:19|20)\d{2})\b`)
	reNormalizeTitle   = regexp.MustCompile(`[\s\-_:：·・,，.。!！?？()（）\[\]【】]+`)
)

func normalizeDoubanPoster(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if m := reDoubanPosterFile.FindStringSubmatch(s); len(m) == 2 {
		return "https://img3.doubanio.com/view/photo/m_ratio_poster/public/" + m[1]
	}
	if strings.HasPrefix(s, "http://") {
		s = "https://" + strings.TrimPrefix(s, "http://")
	}
	return s
}

func parseChineseNum(s string) int {
	if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil {
		return n
	}
	digits := map[rune]int{
		'零': 0, '一': 1, '二': 2, '两': 2, '三': 3, '四': 4,
		'五': 5, '六': 6, '七': 7, '八': 8, '九': 9,
	}
	rs := []rune(strings.TrimSpace(s))
	total := 0
	cur := 0
	for _, r := range rs {
		switch r {
		case '十':
			if cur == 0 {
				cur = 1
			}
			total += cur * 10
			cur = 0
		case '百':
			if cur == 0 {
				cur = 1
			}
			total += cur * 100
			cur = 0
		default:
			if v, ok := digits[r]; ok {
				cur = v
			}
		}
	}
	return total + cur
}

func extractSeasonNum(title string) int {
	if m := reDoubanSeasonCN.FindStringSubmatch(title); len(m) == 2 {
		if n := parseChineseNum(m[1]); n > 0 && n <= 99 {
			return n
		}
	}
	if m := reDoubanSeasonEN.FindStringSubmatch(title); len(m) >= 3 {
		s := m[1]
		if s == "" {
			s = m[2]
		}
		if n, err := strconv.Atoi(s); err == nil && n > 0 && n <= 99 {
			return n
		}
	}
	return 1
}

func inferDoubanSubType(mediaType, subtitle string, genres []string) string {
	if mediaType == "movie" {
		return "movie"
	}
	combined := subtitle + " " + strings.Join(genres, " ")
	if strings.Contains(combined, "动画") || strings.Contains(combined, "动漫") || strings.Contains(combined, "番剧") {
		return "anime"
	}
	if strings.Contains(combined, "真人秀") || strings.Contains(combined, "脱口秀") || strings.Contains(combined, "综艺") {
		return "variety"
	}
	return "tv"
}

// doubanGET tries direct connection first (fast in CN, 2.5s timeout), falling back to proxyURL (3.5s) if provided and direct fails.
func doubanGET(ctx context.Context, proxyURL, targetURL, ua, referer string) ([]byte, int, error) {
	doOne := func(px string, timeout time.Duration) ([]byte, int, error) {
		rctx, rcancel := context.WithTimeout(ctx, timeout)
		defer rcancel()
		req, err := http.NewRequestWithContext(rctx, http.MethodGet, targetURL, nil)
		if err != nil {
			return nil, 0, err
		}
		req.Header.Set("User-Agent", ua)
		req.Header.Set("Accept", "application/json, text/plain, */*")
		req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")
		if referer != "" {
			req.Header.Set("Referer", referer)
		}
		client := metadataHTTPClient(px)
		resp, err := client.Do(req)
		if err != nil {
			return nil, 0, err
		}
		defer drainAndClose(resp.Body)
		body, rerr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		return body, resp.StatusCode, rerr
	}

	body, status, err := doOne("", 2500*time.Millisecond)
	if err == nil && status < 500 && status != http.StatusForbidden && status != http.StatusTooManyRequests && status != http.StatusTeapot {
		return body, status, nil
	}
	px := strings.TrimSpace(proxyURL)
	if px != "" && ctx.Err() == nil {
		if pBody, pStatus, pErr := doOne(px, 3500*time.Millisecond); pErr == nil && (pStatus == http.StatusOK || status == 0 || status >= 500) {
			return pBody, pStatus, nil
		}
	}
	return body, status, err
}

func matchesFilterType(wantType, gotType string) bool {
	wt := strings.ToLower(strings.TrimSpace(wantType))
	if wt == "" || wt == "all" {
		return true
	}
	if wt == "movie" {
		return gotType == "movie"
	}
	// tv / anime / variety all map to tv mediaType
	return gotType != "movie"
}

// IdentifyDouban searches Douban public APIs (Rexxar mobile primary, web subject_suggest fallback).
func IdentifyDouban(ctx context.Context, proxyURL, mediaType, query, year string) ([]MediaIdentifyResult, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, nil
	}
	wantYear := strings.TrimSpace(year)
	cacheKey := fmt.Sprintf("douban|%s|%s|%s", strings.ToLower(strings.TrimSpace(mediaType)), strings.ToLower(q), wantYear)
	if cached, ok := getIdentifyCache(cacheKey); ok {
		return cached, nil
	}

	// 1. Primary: Rexxar search API (returns rich poster, rating, target_type, subtitle)
	rexxarURL := fmt.Sprintf("%s/rexxar/api/v2/search/subjects?type=movie&q=%s&start=0&count=15",
		strings.TrimRight(doubanRexxarBase, "/"), url.QueryEscape(q))
	if body, status, err := doubanGET(ctx, proxyURL, rexxarURL, doubanMobileUA, "https://m.douban.com/"); err == nil && status == http.StatusOK {
		var resp struct {
			Subjects struct {
				Items []struct {
					Layout     string `json:"layout"`
					TargetID   string `json:"target_id"`
					TargetType string `json:"target_type"`
					TypeName   string `json:"type_name"`
					Target     struct {
						ID           string `json:"id"`
						Title        string `json:"title"`
						Year         string `json:"year"`
						CardSubtitle string `json:"card_subtitle"`
						CoverURL     string `json:"cover_url"`
						Rating       struct {
							Value float64 `json:"value"`
						} `json:"rating"`
					} `json:"target"`
				} `json:"items"`
			} `json:"subjects"`
		}
		if json.Unmarshal(body, &resp) == nil {
			var out []MediaIdentifyResult
			for _, it := range resp.Subjects.Items {
				if it.Layout != "" && it.Layout != "subject" {
					continue
				}
				tt := strings.ToLower(strings.TrimSpace(it.TargetType))
				if tt != "movie" && tt != "tv" {
					continue
				}
				if !matchesFilterType(mediaType, tt) {
					continue
				}
				did := strings.TrimSpace(it.Target.ID)
				if did == "" {
					did = strings.TrimSpace(it.TargetID)
				}
				title := strings.TrimSpace(it.Target.Title)
				if did == "" || title == "" {
					continue
				}
				yr := strings.TrimSpace(it.Target.Year)
				if yr == "" {
					if ym := reDoubanYear.FindStringSubmatch(it.Target.CardSubtitle); len(ym) == 2 {
						yr = ym[1]
					}
				}
				if wantYear != "" && yr != "" && yr != wantYear {
					continue
				}
				ratingStr := ""
				if it.Target.Rating.Value > 0 {
					ratingStr = fmt.Sprintf("%.1f", it.Target.Rating.Value)
				}
				subType := inferDoubanSubType(tt, it.Target.CardSubtitle, nil)
				seasonNum := 0
				if tt == "tv" {
					seasonNum = extractSeasonNum(title)
				}
				out = append(out, MediaIdentifyResult{
					Provider:  "douban",
					DoubanID:  did,
					MediaType: tt,
					SubType:   subType,
					Title:     title,
					Subtitle:  strings.TrimSpace(it.Target.CardSubtitle),
					Year:      yr,
					Rating:    ratingStr,
					SeasonNum: seasonNum,
					PosterURL: normalizeDoubanPoster(it.Target.CoverURL),
				})
			}
			if len(out) > 0 {
				setIdentifyCache(cacheKey, out)
				return out, nil
			}
		}
	}

	// 2. Fallback: web subject_suggest API
	sugURL := fmt.Sprintf("%s/j/subject_suggest?q=%s",
		strings.TrimRight(doubanSuggestBase, "/"), url.QueryEscape(q))
	body, status, err := doubanGET(ctx, proxyURL, sugURL, doubanPCUA, "https://movie.douban.com/")
	if err != nil {
		return nil, fmt.Errorf("豆瓣搜索请求失败：%s", SanitizeErrForLog(err))
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("豆瓣搜索返回 HTTP %d", status)
	}
	var items []struct {
		ID       string `json:"id"`
		Title    string `json:"title"`
		SubTitle string `json:"sub_title"`
		Year     string `json:"year"`
		Episode  string `json:"episode"`
		Type     string `json:"type"`
		Img      string `json:"img"`
	}
	if err := json.Unmarshal(body, &items); err != nil {
		return nil, fmt.Errorf("豆瓣搜索响应解析失败")
	}
	var out []MediaIdentifyResult
	for _, it := range items {
		did := strings.TrimSpace(it.ID)
		title := strings.TrimSpace(it.Title)
		if did == "" || title == "" {
			continue
		}
		epCnt, _ := strconv.Atoi(strings.TrimSpace(it.Episode))
		mt := "movie"
		if epCnt > 0 || strings.EqualFold(it.Type, "tv") || reDoubanSeasonCN.MatchString(title) {
			mt = "tv"
		}
		if !matchesFilterType(mediaType, mt) {
			continue
		}
		yr := strings.TrimSpace(it.Year)
		if wantYear != "" && yr != "" && yr != wantYear {
			continue
		}
		var aliases []string
		if st := strings.TrimSpace(it.SubTitle); st != "" && !strings.EqualFold(st, title) {
			aliases = append(aliases, st)
		}
		subType := inferDoubanSubType(mt, it.SubTitle, nil)
		seasonNum := 0
		if mt == "tv" {
			seasonNum = extractSeasonNum(title)
		}
		out = append(out, MediaIdentifyResult{
			Provider:      "douban",
			DoubanID:      did,
			MediaType:     mt,
			SubType:       subType,
			Title:         title,
			OriginalTitle: strings.TrimSpace(it.SubTitle),
			Aliases:       aliases,
			Year:          yr,
			EpisodesCount: epCnt,
			SeasonNum:     seasonNum,
			PosterURL:     normalizeDoubanPoster(it.Img),
		})
	}
	if len(out) > 0 {
		setIdentifyCache(cacheKey, out)
	}
	return out, nil
}

var reDoubanNumericID = regexp.MustCompile(`^[0-9]{1,16}$`)

// FetchDoubanDetail retrieves full metadata for a Douban subject ID with SQLite metadata_cache (24h TTL).
func FetchDoubanDetail(ctx context.Context, db *store.DB, proxyURL, doubanID, mediaType string) (MediaIdentifyResult, error) {
	id := strings.TrimSpace(doubanID)
	if !reDoubanNumericID.MatchString(id) {
		return MediaIdentifyResult{}, fmt.Errorf("豆瓣 ID 格式无效（仅允许纯数字）")
	}
	cacheKey := "douban:detail:" + id
	if db != nil {
		if cached, ok := db.GetMetadataCache(cacheKey); ok {
			var res MediaIdentifyResult
			if json.Unmarshal([]byte(cached), &res) == nil && res.DoubanID != "" {
				return res, nil
			}
		}
	}

	typesToTry := []string{"tv", "movie"}
	if strings.EqualFold(mediaType, "movie") {
		typesToTry = []string{"movie", "tv"}
	}
	referer := fmt.Sprintf("https://m.douban.com/movie/subject/%s/", url.PathEscape(id))
	var rawBody []byte
	var lastStatus int
	var lastErr error
	for _, tp := range typesToTry {
		target := fmt.Sprintf("%s/rexxar/api/v2/%s/%s",
			strings.TrimRight(doubanRexxarBase, "/"), tp, url.PathEscape(id))
		b, st, err := doubanGET(ctx, proxyURL, target, doubanMobileUA, referer)
		if err != nil {
			lastErr = err
			continue
		}
		lastStatus = st
		if st == http.StatusOK {
			rawBody = b
			break
		}
	}
	if len(rawBody) == 0 {
		if lastErr != nil {
			return MediaIdentifyResult{}, fmt.Errorf("豆瓣详情请求失败：%s", SanitizeErrForLog(lastErr))
		}
		return MediaIdentifyResult{}, fmt.Errorf("豆瓣详情返回 HTTP %d", lastStatus)
	}

	var d struct {
		ID            string   `json:"id"`
		Title         string   `json:"title"`
		OriginalTitle string   `json:"original_title"`
		Aka           []string `json:"aka"`
		Year          string   `json:"year"`
		Type          string   `json:"type"`
		Subtype       string   `json:"subtype"`
		IsTV          bool     `json:"is_tv"`
		EpisodesCount int      `json:"episodes_count"`
		Genres        []string `json:"genres"`
		CardSubtitle  string   `json:"card_subtitle"`
		Intro         string   `json:"intro"`
		CoverURL      string   `json:"cover_url"`
		Pic           struct {
			Large  string `json:"large"`
			Normal string `json:"normal"`
		} `json:"pic"`
		Rating struct {
			Value float64 `json:"value"`
		} `json:"rating"`
	}
	if err := json.Unmarshal(rawBody, &d); err != nil {
		return MediaIdentifyResult{}, fmt.Errorf("豆瓣详情解析失败")
	}
	if strings.TrimSpace(d.Title) == "" && strings.TrimSpace(d.ID) == "" {
		return MediaIdentifyResult{}, fmt.Errorf("豆瓣未返回有效条目详情")
	}
	mt := "movie"
	if d.IsTV || strings.EqualFold(d.Type, "tv") || strings.EqualFold(d.Subtype, "tv") || d.EpisodesCount > 0 {
		mt = "tv"
	}
	poster := d.Pic.Large
	if poster == "" {
		poster = d.Pic.Normal
	}
	if poster == "" {
		poster = d.CoverURL
	}
	ratingStr := ""
	if d.Rating.Value > 0 {
		ratingStr = fmt.Sprintf("%.1f", d.Rating.Value)
	}
	var aliases []string
	seen := map[string]bool{strings.ToLower(strings.TrimSpace(d.Title)): true}
	addAlias := func(a string) {
		t := strings.TrimSpace(a)
		if t != "" && !seen[strings.ToLower(t)] {
			seen[strings.ToLower(t)] = true
			aliases = append(aliases, t)
		}
	}
	addAlias(d.OriginalTitle)
	for _, a := range d.Aka {
		addAlias(a)
	}
	subType := inferDoubanSubType(mt, d.CardSubtitle, d.Genres)
	seasonNum := 0
	if mt == "tv" {
		seasonNum = extractSeasonNum(d.Title)
	}
	res := MediaIdentifyResult{
		Provider:      "douban",
		DoubanID:      strings.TrimSpace(d.ID),
		MediaType:     mt,
		SubType:       subType,
		Title:         strings.TrimSpace(d.Title),
		OriginalTitle: strings.TrimSpace(d.OriginalTitle),
		Subtitle:      strings.TrimSpace(d.CardSubtitle),
		Aliases:       aliases,
		Year:          strings.TrimSpace(d.Year),
		Rating:        ratingStr,
		EpisodesCount: d.EpisodesCount,
		SeasonNum:     seasonNum,
		Overview:      strings.TrimSpace(d.Intro),
		PosterURL:     normalizeDoubanPoster(poster),
	}
	if res.DoubanID == "" {
		res.DoubanID = id
	}
	if db != nil {
		if encoded, merr := json.Marshal(res); merr == nil {
			_ = db.SetMetadataCache(cacheKey, "douban", string(encoded), doubanCacheTTL)
		}
	}
	return res, nil
}

func normTitleKey(title, year, mediaType string) string {
	t := strings.ToLower(strings.TrimSpace(title))
	t = reNormalizeTitle.ReplaceAllString(t, "")
	return fmt.Sprintf("%s|%s|%s", mediaType, t, strings.TrimSpace(year))
}

// IdentifyAllSources concurrently queries Douban, TMDB (when key is configured), and Bangumi (for non-movie),
// returning fast once Douban or TMDB yields results (with a short 900ms grace window for extra enrichment).
func IdentifyAllSources(ctx context.Context, db *store.DB, sys store.SystemSettings, mediaType, query, year, lang string) ([]MediaIdentifyResult, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, nil
	}
	if lang == "" {
		lang = sys.TmdbLang
	}
	if lang == "" {
		lang = "zh-CN"
	}
	opts := MetaRuntimeFromCtx(ctx)
	doubanEnabled := true
	tmdbEnabled := true
	bangumiEnabled := true
	if opts.MetaSourcesApplied {
		doubanEnabled = opts.DoubanEnabled
		tmdbEnabled = opts.TMDBEnabled
		bangumiEnabled = opts.BangumiEnabled
	}
	hasTMDB := tmdbEnabled && strings.TrimSpace(sys.TmdbAPIKey) != ""
	wantBangumi := bangumiEnabled && !strings.EqualFold(mediaType, "movie")
	if !doubanEnabled && !hasTMDB && !wantBangumi {
		return []MediaIdentifyResult{}, nil
	}
	cacheKey := fmt.Sprintf(
		"all|%s|%s|%s|%s|%t|%t|%t|%t|%s",
		strings.ToLower(strings.TrimSpace(mediaType)),
		strings.ToLower(q),
		strings.TrimSpace(year),
		strings.ToLower(lang),
		hasTMDB,
		doubanEnabled,
		tmdbEnabled,
		bangumiEnabled,
		opts.TMDBAPIBase,
	)
	if cached, ok := getIdentifyCache(cacheKey); ok {
		return cached, nil
	}
	out, truncatedByGrace, err := identifyAllSourcesOnce(ctx, sys, opts, mediaType, q, year, lang)
	if err != nil {
		return nil, err
	}
	if len(out) == 0 && opts.AIScrapeEnabled && strings.TrimSpace(opts.AIBaseURL) != "" && strings.TrimSpace(opts.AIAPIKey) != "" {
		if hint, ok := IdentifyMediaWithAI(ctx, db, opts, q, q, mediaType); ok {
			aiQ := strings.TrimSpace(hint.Title)
			if aiQ == "" {
				aiQ = strings.TrimSpace(hint.OriginalTitle)
			}
			aiYear := strings.TrimSpace(hint.Year)
			if aiYear == "" {
				aiYear = strings.TrimSpace(year)
			}
			if aiQ != "" && (!strings.EqualFold(aiQ, q) || aiYear != strings.TrimSpace(year)) {
				if retryOut, retryTrunc, retryErr := identifyAllSourcesOnce(ctx, sys, opts, mediaType, aiQ, aiYear, lang); retryErr == nil && len(retryOut) > 0 {
					out = retryOut
					truncatedByGrace = retryTrunc
				} else if aiYear != "" {
					if retryOut2, retryTrunc2, retryErr2 := identifyAllSourcesOnce(ctx, sys, opts, mediaType, aiQ, "", lang); retryErr2 == nil && len(retryOut2) > 0 {
						out = retryOut2
						truncatedByGrace = retryTrunc2
					}
				}
			}
		}
	}
	if len(out) > 0 && !truncatedByGrace {
		setIdentifyCache(cacheKey, out)
	}
	return out, nil
}

func identifyAllSourcesOnce(ctx context.Context, sys store.SystemSettings, opts MetaRuntimeOptions, mediaType, q, year, lang string) ([]MediaIdentifyResult, bool, error) {
	doubanEnabled := true
	tmdbEnabled := true
	bangumiEnabled := true
	doubanProxy := sys.ProxyURL
	tmdbProxy := sys.ProxyURL
	bangumiProxy := sys.ProxyURL
	if opts.MetaSourcesApplied {
		doubanEnabled = opts.DoubanEnabled
		tmdbEnabled = opts.TMDBEnabled
		bangumiEnabled = opts.BangumiEnabled
		doubanProxy = opts.DoubanProxyURL
		tmdbProxy = opts.TMDBProxyURL
		bangumiProxy = opts.BangumiProxyURL
	}
	hasTMDB := tmdbEnabled && strings.TrimSpace(sys.TmdbAPIKey) != ""
	wantBangumi := bangumiEnabled && !strings.EqualFold(mediaType, "movie")
	if !doubanEnabled && !hasTMDB && !wantBangumi {
		return []MediaIdentifyResult{}, false, nil
	}

	type srcResult struct {
		source string
		items  []MediaIdentifyResult
		err    error
	}

	subCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	total := 0
	if doubanEnabled {
		total++
	}
	if hasTMDB {
		total++
	}
	if wantBangumi {
		total++
	}
	ch := make(chan srcResult, total)

	if doubanEnabled {
		go func() {
			dCtx, dCancel := context.WithTimeout(subCtx, 4500*time.Millisecond)
			defer dCancel()
			items, err := IdentifyDouban(dCtx, doubanProxy, mediaType, q, year)
			ch <- srcResult{source: "douban", items: items, err: err}
		}()
	}

	if hasTMDB {
		go func() {
			tCtx, tCancel := context.WithTimeout(subCtx, 3500*time.Millisecond)
			defer tCancel()
			items, err := IdentifyTMDB(tCtx, sys.TmdbAPIKey, lang, tmdbProxy, mediaType, q, year)
			ch <- srcResult{source: "tmdb", items: items, err: err}
		}()
	}

	if wantBangumi {
		go func() {
			bCtx, bCancel := context.WithTimeout(subCtx, 2500*time.Millisecond)
			defer bCancel()
			items, err := IdentifyBangumiSmart(bCtx, sys.BangumiToken, bangumiProxy, q)
			ch <- srcResult{source: "bangumi", items: items, err: err}
		}()
	}

	var (
		doubanRes  []MediaIdentifyResult
		tmdbRes    []MediaIdentifyResult
		bangumiRes []MediaIdentifyResult
		doubanErr  error
		tmdbErr    error
		bangumiErr error
		received   int
		grace      *time.Timer
		graceCh    <-chan time.Time
	)
	defer func() {
		if grace != nil {
			grace.Stop()
		}
	}()

	truncatedByGrace := false
waitLoop:
	for received < total {
		select {
		case r := <-ch:
			received++
			switch r.source {
			case "douban":
				doubanRes, doubanErr = r.items, r.err
			case "tmdb":
				tmdbRes, tmdbErr = r.items, r.err
			case "bangumi":
				bangumiRes, bangumiErr = r.items, r.err
			}
			// Once a primary source (Douban or TMDB) returns hits, wait up to 1800ms for slower enrichment sources.
			if grace == nil && received < total && (r.source == "douban" || r.source == "tmdb") && len(r.items) > 0 {
				grace = time.NewTimer(1800 * time.Millisecond)
				graceCh = grace.C
			}
		case <-graceCh:
			truncatedByGrace = true
			cancel()
			break waitLoop
		case <-ctx.Done():
			truncatedByGrace = true
			cancel()
			break waitLoop
		}
	}

	// Merge order: Douban first (best Chinese UX & no key needed), then TMDB enrichment, then Bangumi.
	var out []MediaIdentifyResult
	idxByKey := make(map[string]int)
	appendOrMerge := func(items []MediaIdentifyResult) {
		for _, it := range items {
			if it.SubType == "" {
				it.SubType = inferDoubanSubType(it.MediaType, it.Subtitle+" "+it.Overview, nil)
			}
			key := normTitleKey(it.Title, it.Year, it.MediaType)
			if pos, exists := idxByKey[key]; exists {
				cur := &out[pos]
				if cur.DoubanID == "" && it.DoubanID != "" {
					cur.DoubanID = it.DoubanID
				}
				if cur.TMDBID == 0 && it.TMDBID > 0 {
					cur.TMDBID = it.TMDBID
				}
				if cur.BangumiID == 0 && it.BangumiID > 0 {
					cur.BangumiID = it.BangumiID
				}
				if cur.PosterURL == "" && it.PosterURL != "" {
					cur.PosterURL = it.PosterURL
				}
				if cur.BackdropURL == "" && it.BackdropURL != "" {
					cur.BackdropURL = it.BackdropURL
				}
				if cur.Overview == "" && it.Overview != "" {
					cur.Overview = it.Overview
				}
				if cur.Rating == "" && it.Rating != "" {
					cur.Rating = it.Rating
				}
				if cur.EpisodesCount == 0 && it.EpisodesCount > 0 {
					cur.EpisodesCount = it.EpisodesCount
				}
				if cur.SeasonNum == 0 && it.SeasonNum > 0 {
					cur.SeasonNum = it.SeasonNum
				}
				if cur.Subtitle == "" && it.Subtitle != "" {
					cur.Subtitle = it.Subtitle
				}
				if len(it.Aliases) > 0 {
					seen := make(map[string]bool)
					for _, a := range cur.Aliases {
						seen[strings.ToLower(a)] = true
					}
					for _, a := range it.Aliases {
						if !seen[strings.ToLower(a)] {
							seen[strings.ToLower(a)] = true
							cur.Aliases = append(cur.Aliases, a)
						}
					}
				}
				continue
			}
			idxByKey[key] = len(out)
			out = append(out, it)
		}
	}

	appendOrMerge(doubanRes)
	appendOrMerge(tmdbRes)
	appendOrMerge(bangumiRes)

	if len(out) == 0 {
		totalStarted := 0
		errCount := 0
		if doubanEnabled {
			totalStarted++
			if doubanErr != nil {
				errCount++
			}
		}
		if hasTMDB {
			totalStarted++
			if tmdbErr != nil {
				errCount++
			}
		}
		if wantBangumi {
			totalStarted++
			if bangumiErr != nil {
				errCount++
			}
		}
		if totalStarted > 0 && errCount == totalStarted {
			if doubanEnabled && doubanErr != nil {
				return nil, false, doubanErr
			}
			if hasTMDB && tmdbErr != nil {
				return nil, false, tmdbErr
			}
			if wantBangumi && bangumiErr != nil {
				return nil, false, bangumiErr
			}
		}
	}
	return out, truncatedByGrace, nil
}
