package engine

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

var (
	tmdbAPIBase   = "https://api.themoviedb.org"
	tmdbImgBase   = "https://image.tmdb.org/t/p"
	bgmAPIBase    = "https://api.bgm.tv"
	fanartAPIBase = "https://webservice.fanart.tv"

	tmdbLimiter   = newMetaRateLimiter(20, 20)
	bgmLimiter    = newMetaRateLimiter(8, 8)
	fanartLimiter = newMetaRateLimiter(10, 10)
)

const (
	metaUserAgent   = "Cirro/2.0 (https://github.com/XziXmn/CloudGather)"
	maxArtworkBytes = 25 << 20
)

type metaRateLimiter struct {
	mu         sync.Mutex
	rate       float64 // tokens per second
	burst      float64
	tokens     float64
	lastTime   time.Time
	pauseUntil time.Time
}

func newMetaRateLimiter(rps, burst float64) *metaRateLimiter {
	return &metaRateLimiter{rate: rps, burst: burst, tokens: burst, lastTime: time.Now()}
}

func (l *metaRateLimiter) PauseFor(d time.Duration) {
	if l == nil || d <= 0 {
		return
	}
	l.mu.Lock()
	until := time.Now().Add(d)
	if until.After(l.pauseUntil) {
		l.pauseUntil = until
	}
	l.mu.Unlock()
}

func (l *metaRateLimiter) wait(ctx context.Context) error {
	for {
		l.mu.Lock()
		now := time.Now()
		if now.Before(l.pauseUntil) {
			waitDur := l.pauseUntil.Sub(now)
			l.mu.Unlock()
			timer := time.NewTimer(waitDur)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
			continue
		}
		elapsed := now.Sub(l.lastTime).Seconds()
		l.lastTime = now
		l.tokens += elapsed * l.rate
		if l.tokens > l.burst {
			l.tokens = l.burst
		}
		if l.tokens >= 1.0 {
			l.tokens -= 1.0
			l.mu.Unlock()
			return nil
		}
		waitDur := time.Duration((1.0 - l.tokens) / l.rate * float64(time.Second))
		if waitDur < 5*time.Millisecond {
			waitDur = 5 * time.Millisecond
		}
		l.mu.Unlock()

		timer := time.NewTimer(waitDur)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func dynamicMetaTTL(yearOrDate string) time.Duration {
	s := strings.TrimSpace(yearOrDate)
	if len(s) >= 4 {
		if y, err := strconv.Atoi(s[:4]); err == nil && y > 1800 {
			nowY := time.Now().Year()
			if nowY-y >= 2 {
				return 30 * 24 * time.Hour
			}
			if nowY-y == 1 {
				return 7 * 24 * time.Hour
			}
		}
	}
	return 3 * 24 * time.Hour
}

func tmdbImageSize(kind, quality string) string {
	balanced := strings.EqualFold(strings.TrimSpace(quality), "balanced")
	switch kind {
	case "poster":
		if balanced {
			return "w780"
		}
		return "original"
	case "fanart", "backdrop":
		if balanced {
			return "w1280"
		}
		return "original"
	case "logo":
		return "original"
	case "still":
		if balanced {
			return "w780"
		}
		return "original"
	case "profile":
		return "w500"
	default:
		return "original"
	}
}

func primaryLangCode(lang string) string {
	s := strings.ToLower(strings.TrimSpace(lang))
	if idx := strings.IndexAny(s, "-_"); idx > 0 {
		return s[:idx]
	}
	return s
}

func effectiveTMDBAPIBase(ctx context.Context) string {
	if opts := MetaRuntimeFromCtx(ctx); opts.TMDBAPIBase != "" {
		return strings.TrimRight(opts.TMDBAPIBase, "/")
	}
	return strings.TrimRight(tmdbAPIBase, "/")
}

func effectiveTMDBImgBase(ctx context.Context) string {
	if opts := MetaRuntimeFromCtx(ctx); opts.TMDBImgBase != "" {
		return strings.TrimRight(opts.TMDBImgBase, "/")
	}
	return strings.TrimRight(tmdbImgBase, "/")
}

func metaBaseCacheSuffix(ctx context.Context) string {
	opts := MetaRuntimeFromCtx(ctx)
	if opts.TMDBAPIBase == "" && opts.TMDBImgBase == "" && !opts.PreferOriginalPoster {
		return ""
	}
	sum := sha256.Sum256([]byte(opts.TMDBAPIBase + "\x00" + opts.TMDBImgBase))
	return fmt.Sprintf(":alt=%x:%d", sum[:4], boolToInt(opts.PreferOriginalPoster))
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func pickTMDBImage(items []tmdbImageItem, prefLang, origLang string, preferTextless bool) string {
	return pickTMDBImageWithMode(items, prefLang, origLang, preferTextless, false)
}

func pickTMDBImageWithMode(items []tmdbImageItem, prefLang, origLang string, preferTextless, preferOriginal bool) string {
	if len(items) == 0 {
		return ""
	}
	pref := strings.ToLower(strings.TrimSpace(prefLang))
	prefMain := primaryLangCode(pref)
	origMain := primaryLangCode(origLang)

	langRank := func(iso string) int {
		li := strings.ToLower(strings.TrimSpace(iso))
		if preferTextless {
			if li == "" {
				return 3
			}
			if prefMain != "" && li == prefMain {
				return 2
			}
			if li == "en" {
				return 1
			}
			return 0
		}
		if preferOriginal && origMain != "" {
			if li == origMain {
				return 5
			}
			if pref != "" && li == pref {
				return 4
			}
			if prefMain != "" && li == prefMain {
				return 3
			}
			if li == "" {
				return 2
			}
			if li == "en" {
				return 1
			}
			return 0
		}
		if pref != "" && li == pref {
			return 4
		}
		if prefMain != "" && li == prefMain {
			return 3
		}
		if origMain != "" && li == origMain {
			return 2
		}
		if li == "en" || li == "" {
			return 1
		}
		return 0
	}

	best := items[0]
	bestRank := langRank(best.ISO6391)
	for _, it := range items[1:] {
		r := langRank(it.ISO6391)
		if r > bestRank ||
			(r == bestRank && it.VoteAverage > best.VoteAverage) ||
			(r == bestRank && it.VoteAverage == best.VoteAverage && it.VoteCount > best.VoteCount) {
			best = it
			bestRank = r
		}
	}
	return best.FilePath
}

type tmdbImageItem struct {
	FilePath    string  `json:"file_path"`
	ISO6391     string  `json:"iso_639_1"`
	VoteAverage float64 `json:"vote_average"`
	VoteCount   int     `json:"vote_count"`
}

type tmdbImagesGroup struct {
	Posters   []tmdbImageItem `json:"posters"`
	Backdrops []tmdbImageItem `json:"backdrops"`
	Logos     []tmdbImageItem `json:"logos"`
}

type tmdbTranslation struct {
	ISO31661 string `json:"iso_3166_1"`
	ISO6391  string `json:"iso_639_1"`
	Data     struct {
		Title    string `json:"title"`
		Name     string `json:"name"`
		Overview string `json:"overview"`
		Tagline  string `json:"tagline"`
	} `json:"data"`
}

func chineseRegionPriority(targetLang string) []string {
	low := strings.ToLower(strings.TrimSpace(targetLang))
	base := []string{"CN", "SG", "TW", "HK"}
	switch {
	case strings.Contains(low, "tw"):
		base = []string{"TW", "HK", "CN", "SG"}
	case strings.Contains(low, "hk"):
		base = []string{"HK", "TW", "CN", "SG"}
	case strings.Contains(low, "sg"):
		base = []string{"SG", "CN", "TW", "HK"}
	}
	return base
}

func applyChineseTranslationFallback(m *RichMediaMeta, list []tmdbTranslation, targetLang string) {
	applyTranslationFallbackWithOpts(m, list, targetLang, DefaultMetaRuntimeOptions())
}

func applyTranslationFallbackWithOpts(m *RichMediaMeta, list []tmdbTranslation, targetLang string, opts MetaRuntimeOptions) {
	wantZh := strings.HasPrefix(strings.ToLower(targetLang), "zh")
	needTitle := wantZh && (!IsChineseText(m.Title) || NeedsChineseLocalization(m.Title))
	needPlot := wantZh && (!IsUsefulPlot(m.Plot) || NeedsChineseLocalization(m.Plot))
	needTag := wantZh && (strings.TrimSpace(m.Tagline) == "" || NeedsChineseLocalization(m.Tagline))
	if !needTitle && !needPlot && !needTag {
		if opts.ConvertToSimplified && (strings.HasPrefix(strings.ToLower(targetLang), "zh-cn") || strings.HasPrefix(strings.ToLower(targetLang), "zh-sg") || strings.EqualFold(targetLang, "zh")) {
			m.Title = ConvertTraditionalToSimplified(m.Title)
			m.Plot = ConvertTraditionalToSimplified(m.Plot)
			m.Tagline = ConvertTraditionalToSimplified(m.Tagline)
		}
		if opts.BlockNonFallbackOverview && !IsOverviewAllowedByFallback(m.Plot, opts.FallbackLanguages) {
			m.Plot = ""
		}
		return
	}
	chain := opts.FallbackLanguages
	if len(chain) == 0 {
		for _, reg := range chineseRegionPriority(targetLang) {
			chain = append(chain, "zh-"+reg)
		}
	}
	byLangRegion := make(map[string]tmdbTranslation, len(list))
	byLang := make(map[string]tmdbTranslation, len(list))
	for _, tr := range list {
		lg := strings.ToLower(strings.TrimSpace(tr.ISO6391))
		rg := strings.ToUpper(strings.TrimSpace(tr.ISO31661))
		if lg == "" {
			continue
		}
		if rg != "" {
			byLangRegion[lg+"-"+rg] = tr
		}
		if _, exists := byLang[lg]; !exists {
			byLang[lg] = tr
		}
	}
	for _, entry := range chain {
		eLow := strings.ToLower(strings.TrimSpace(entry))
		if eLow == "" {
			continue
		}
		var tr tmdbTranslation
		var ok bool
		if idx := strings.IndexAny(eLow, "-_"); idx > 0 {
			key := eLow[:idx] + "-" + strings.ToUpper(eLow[idx+1:])
			tr, ok = byLangRegion[key]
		}
		if !ok {
			tr, ok = byLang[primaryLangCode(eLow)]
		}
		if !ok {
			continue
		}
		isZhEntry := primaryLangCode(eLow) == "zh"
		candTitle := strings.TrimSpace(tr.Data.Title)
		if candTitle == "" {
			candTitle = strings.TrimSpace(tr.Data.Name)
		}
		if needTitle && candTitle != "" {
			if isZhEntry && IsChineseText(candTitle) && !NeedsChineseLocalization(candTitle) {
				m.Title = candTitle
				needTitle = false
			} else if !isZhEntry && m.Title == "" {
				m.Title = candTitle
				needTitle = false
			}
		}
		if needPlot && IsUsefulPlot(tr.Data.Overview) {
			if isZhEntry && !NeedsChineseLocalization(tr.Data.Overview) {
				m.Plot = strings.TrimSpace(tr.Data.Overview)
				needPlot = false
			} else if !isZhEntry && !IsUsefulPlot(m.Plot) {
				m.Plot = strings.TrimSpace(tr.Data.Overview)
				needPlot = false
			}
		}
		if needTag && strings.TrimSpace(tr.Data.Tagline) != "" {
			if isZhEntry && !NeedsChineseLocalization(tr.Data.Tagline) {
				m.Tagline = strings.TrimSpace(tr.Data.Tagline)
				needTag = false
			} else if !isZhEntry && strings.TrimSpace(m.Tagline) == "" {
				m.Tagline = strings.TrimSpace(tr.Data.Tagline)
				needTag = false
			}
		}
		if !needTitle && !needPlot && !needTag {
			break
		}
	}
	if opts.ConvertToSimplified && (strings.HasPrefix(strings.ToLower(targetLang), "zh-cn") || strings.HasPrefix(strings.ToLower(targetLang), "zh-sg") || strings.EqualFold(targetLang, "zh")) {
		m.Title = ConvertTraditionalToSimplified(m.Title)
		m.Plot = ConvertTraditionalToSimplified(m.Plot)
		m.Tagline = ConvertTraditionalToSimplified(m.Tagline)
	}
	if opts.BlockNonFallbackOverview && !IsOverviewAllowedByFallback(m.Plot, opts.FallbackLanguages) {
		m.Plot = ""
	}
}

func buildImageLangParam(prefLang, origLang string) string {
	seen := make(map[string]bool)
	var parts []string
	add := func(s string) {
		c := strings.ToLower(strings.TrimSpace(s))
		if c == "" || seen[c] {
			return
		}
		seen[c] = true
		parts = append(parts, c)
	}
	add(primaryLangCode(prefLang))
	add("zh")
	add(primaryLangCode(origLang))
	add("en")
	add("null")
	return strings.Join(parts, ",")
}

const maxCachedActors = 50

func applyMaxActors(meta *RichMediaMeta, maxActors int) {
	if maxActors == 0 {
		meta.Actors = nil
		return
	}
	if maxActors > 0 && len(meta.Actors) > maxActors {
		cp := make([]RichActor, maxActors)
		copy(cp, meta.Actors[:maxActors])
		meta.Actors = cp
	}
}

// FetchTMDBMovieFull retrieves complete movie metadata in ONE HTTP call using append_to_response + SQLite cache.
func FetchTMDBMovieFull(ctx context.Context, db *store.DB, apiKey, lang, proxyURL, imgQuality string, tmdbID, maxActors int) (RichMediaMeta, error) {
	if strings.TrimSpace(apiKey) == "" || tmdbID <= 0 {
		return RichMediaMeta{}, fmt.Errorf("missing TMDB movie key or id")
	}
	if lang == "" {
		lang = "zh-CN"
	}
	opts := MetaRuntimeFromCtx(ctx)
	cacheKey := fmt.Sprintf("tmdb:movie:%d:%s:%s%s", tmdbID, strings.ToLower(lang), strings.ToLower(imgQuality), metaBaseCacheSuffix(ctx))
	if cached, ok := db.GetMetadataCache(cacheKey); ok {
		var m RichMediaMeta
		if json.Unmarshal([]byte(cached), &m) == nil && m.TMDBID > 0 {
			finalizeRichMeta(ctx, db, apiKey, proxyURL, lang, &m, opts, maxActors)
			return m, nil
		}
	}
	if err := tmdbLimiter.wait(ctx); err != nil {
		return RichMediaMeta{}, err
	}
	imgLang := buildImageLangParam(lang, "")
	u := fmt.Sprintf("%s/3/movie/%d?api_key=%s&language=%s&append_to_response=credits,release_dates,images,external_ids,translations&include_image_language=%s",
		effectiveTMDBAPIBase(ctx), tmdbID, url.QueryEscape(apiKey), url.QueryEscape(lang), url.QueryEscape(imgLang))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return RichMediaMeta{}, fmt.Errorf("%s", SanitizeErrForLog(err))
	}
	resp, err := doMetadataHTTPWithRetry(ctx, metadataLongHTTPClient(proxyURL), req)
	if err != nil {
		return RichMediaMeta{}, fmt.Errorf("%s", SanitizeErrForLog(err))
	}
	defer drainAndClose(resp.Body)
	if resp.StatusCode >= 400 {
		return RichMediaMeta{}, fmt.Errorf("TMDB 电影详情失败（HTTP %d）", resp.StatusCode)
	}
	var p struct {
		ID                  int     `json:"id"`
		Title               string  `json:"title"`
		OriginalTitle       string  `json:"original_title"`
		OriginalLanguage    string  `json:"original_language"`
		Tagline             string  `json:"tagline"`
		Overview            string  `json:"overview"`
		ReleaseDate         string  `json:"release_date"`
		Runtime             int     `json:"runtime"`
		Status              string  `json:"status"`
		VoteAverage         float64 `json:"vote_average"`
		VoteCount           int     `json:"vote_count"`
		PosterPath          string  `json:"poster_path"`
		BackdropPath        string  `json:"backdrop_path"`
		IMDBID              string  `json:"imdb_id"`
		BelongsToCollection *struct {
			Name string `json:"name"`
		} `json:"belongs_to_collection"`
		Genres []struct {
			Name string `json:"name"`
		} `json:"genres"`
		ProductionCompanies []struct {
			Name string `json:"name"`
		} `json:"production_companies"`
		ProductionCountries []struct {
			Name string `json:"name"`
		} `json:"production_countries"`
		ExternalIDs struct {
			IMDBID string `json:"imdb_id"`
		} `json:"external_ids"`
		Credits struct {
			Cast []struct {
				ID          int    `json:"id"`
				Name        string `json:"name"`
				Character   string `json:"character"`
				Order       int    `json:"order"`
				ProfilePath string `json:"profile_path"`
				Department  string `json:"known_for_department"`
			} `json:"cast"`
			Crew []struct {
				Name string `json:"name"`
				Job  string `json:"job"`
			} `json:"crew"`
		} `json:"credits"`
		ReleaseDates struct {
			Results []struct {
				ISO31661     string `json:"iso_3166_1"`
				ReleaseDates []struct {
					Certification string `json:"certification"`
					Type          int    `json:"type"`
				} `json:"release_dates"`
			} `json:"results"`
		} `json:"release_dates"`
		Images       tmdbImagesGroup `json:"images"`
		Translations struct {
			Translations []tmdbTranslation `json:"translations"`
		} `json:"translations"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&p); err != nil {
		return RichMediaMeta{}, err
	}
	year := ""
	if len(p.ReleaseDate) >= 4 {
		year = p.ReleaseDate[:4]
	}
	imdb := p.IMDBID
	if imdb == "" {
		imdb = p.ExternalIDs.IMDBID
	}
	meta := RichMediaMeta{
		Provider:      "tmdb",
		MediaType:     "movie",
		TMDBID:        p.ID,
		IMDBID:        imdb,
		Title:         p.Title,
		OriginalTitle: p.OriginalTitle,
		OriginalLang:  p.OriginalLanguage,
		Tagline:       p.Tagline,
		Plot:          p.Overview,
		Year:          year,
		Premiered:     p.ReleaseDate,
		Status:        p.Status,
		Runtime:       p.Runtime,
		Votes:         p.VoteCount,
	}
	if p.VoteAverage > 0 {
		meta.Rating = fmt.Sprintf("%.1f", p.VoteAverage)
	}
	if p.BelongsToCollection != nil {
		meta.SetName = p.BelongsToCollection.Name
	}
	for _, g := range p.Genres {
		meta.Genres = append(meta.Genres, g.Name)
	}
	for _, c := range p.ProductionCompanies {
		meta.Studios = append(meta.Studios, c.Name)
	}
	for _, c := range p.ProductionCountries {
		meta.Countries = append(meta.Countries, c.Name)
	}
	for _, cr := range p.Credits.Crew {
		switch cr.Job {
		case "Director":
			meta.Directors = append(meta.Directors, cr.Name)
		case "Writer", "Screenplay", "Story":
			meta.Credits = append(meta.Credits, cr.Name)
		}
	}
	for _, a := range p.Credits.Cast {
		if len(meta.Actors) >= maxCachedActors {
			break
		}
		if a.Department != "" && !strings.EqualFold(a.Department, "Acting") {
			continue
		}
		thumb := ""
		if a.ProfilePath != "" {
			thumb = effectiveTMDBImgBase(ctx) + "/" + tmdbImageSize("profile", imgQuality) + a.ProfilePath
		}
		meta.Actors = append(meta.Actors, RichActor{
			Name:   CleanPersonName(a.Name),
			Role:   a.Character,
			Thumb:  thumb,
			TMDBID: a.ID,
			Order:  a.Order,
		})
	}
	// MPAA certification (prefer US theatrical Type=3, fallback any non-empty).
	for _, r := range p.ReleaseDates.Results {
		if r.ISO31661 == "US" {
			for _, rd := range r.ReleaseDates {
				if rd.Type == 3 && strings.TrimSpace(rd.Certification) != "" {
					meta.MPAA = strings.TrimSpace(rd.Certification)
					break
				}
			}
			if meta.MPAA == "" {
				for _, rd := range r.ReleaseDates {
					if strings.TrimSpace(rd.Certification) != "" {
						meta.MPAA = strings.TrimSpace(rd.Certification)
						break
					}
				}
			}
		}
	}
	// Zero-extra-request multi-region fallback.
	applyTranslationFallbackWithOpts(&meta, p.Translations.Translations, lang, opts)

	imgRoot := effectiveTMDBImgBase(ctx)
	if pp := pickTMDBImageWithMode(p.Images.Posters, lang, p.OriginalLanguage, false, opts.PreferOriginalPoster); pp != "" {
		meta.PosterURL = imgRoot + "/" + tmdbImageSize("poster", imgQuality) + pp
	} else if p.PosterPath != "" {
		meta.PosterURL = imgRoot + "/" + tmdbImageSize("poster", imgQuality) + p.PosterPath
	}
	if bp := pickTMDBImage(p.Images.Backdrops, lang, p.OriginalLanguage, true); bp != "" {
		meta.FanartURL = imgRoot + "/" + tmdbImageSize("fanart", imgQuality) + bp
	} else if p.BackdropPath != "" {
		meta.FanartURL = imgRoot + "/" + tmdbImageSize("fanart", imgQuality) + p.BackdropPath
	}
	if lp := pickTMDBImage(p.Images.Logos, lang, p.OriginalLanguage, false); lp != "" {
		meta.ClearLogoURL = imgRoot + "/" + tmdbImageSize("logo", imgQuality) + lp
	}

	if raw, err := json.Marshal(meta); err == nil {
		_ = db.SetMetadataCache(cacheKey, "tmdb", string(raw), dynamicMetaTTL(meta.Premiered))
	}
	finalizeRichMeta(ctx, db, apiKey, proxyURL, lang, &meta, opts, maxActors)
	return meta, nil
}

// FetchTMDBTVFull retrieves complete TV show metadata in ONE HTTP call using aggregate_credits + SQLite cache.
func FetchTMDBTVFull(ctx context.Context, db *store.DB, apiKey, lang, proxyURL, imgQuality string, tmdbID, maxActors int) (RichMediaMeta, error) {
	if strings.TrimSpace(apiKey) == "" || tmdbID <= 0 {
		return RichMediaMeta{}, fmt.Errorf("missing TMDB tv key or id")
	}
	if lang == "" {
		lang = "zh-CN"
	}
	opts := MetaRuntimeFromCtx(ctx)
	cacheKey := fmt.Sprintf("tmdb:tv:%d:%s:%s%s", tmdbID, strings.ToLower(lang), strings.ToLower(imgQuality), metaBaseCacheSuffix(ctx))
	if cached, ok := db.GetMetadataCache(cacheKey); ok {
		var m RichMediaMeta
		if json.Unmarshal([]byte(cached), &m) == nil && m.TMDBID > 0 {
			finalizeRichMeta(ctx, db, apiKey, proxyURL, lang, &m, opts, maxActors)
			return m, nil
		}
	}
	if err := tmdbLimiter.wait(ctx); err != nil {
		return RichMediaMeta{}, err
	}
	imgLang := buildImageLangParam(lang, "")
	u := fmt.Sprintf("%s/3/tv/%d?api_key=%s&language=%s&append_to_response=aggregate_credits,content_ratings,images,external_ids,translations&include_image_language=%s",
		effectiveTMDBAPIBase(ctx), tmdbID, url.QueryEscape(apiKey), url.QueryEscape(lang), url.QueryEscape(imgLang))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return RichMediaMeta{}, fmt.Errorf("%s", SanitizeErrForLog(err))
	}
	resp, err := doMetadataHTTPWithRetry(ctx, metadataLongHTTPClient(proxyURL), req)
	if err != nil {
		return RichMediaMeta{}, fmt.Errorf("%s", SanitizeErrForLog(err))
	}
	defer drainAndClose(resp.Body)
	if resp.StatusCode >= 400 {
		return RichMediaMeta{}, fmt.Errorf("TMDB 剧集详情失败（HTTP %d）", resp.StatusCode)
	}
	var p struct {
		ID               int      `json:"id"`
		Name             string   `json:"name"`
		OriginalName     string   `json:"original_name"`
		OriginalLanguage string   `json:"original_language"`
		Tagline          string   `json:"tagline"`
		Overview         string   `json:"overview"`
		FirstAirDate     string   `json:"first_air_date"`
		Status           string   `json:"status"`
		VoteAverage      float64  `json:"vote_average"`
		VoteCount        int      `json:"vote_count"`
		NumberOfSeasons  int      `json:"number_of_seasons"`
		NumberOfEpisodes int      `json:"number_of_episodes"`
		EpisodeRunTime   []int    `json:"episode_run_time"`
		PosterPath       string   `json:"poster_path"`
		BackdropPath     string   `json:"backdrop_path"`
		OriginCountry    []string `json:"origin_country"`
		CreatedBy        []struct {
			Name string `json:"name"`
		} `json:"created_by"`
		Genres []struct {
			Name string `json:"name"`
		} `json:"genres"`
		Networks []struct {
			Name string `json:"name"`
		} `json:"networks"`
		Seasons []struct {
			SeasonNumber int    `json:"season_number"`
			Name         string `json:"name"`
			PosterPath   string `json:"poster_path"`
		} `json:"seasons"`
		ExternalIDs struct {
			IMDBID string `json:"imdb_id"`
			TVDBID int    `json:"tvdb_id"`
		} `json:"external_ids"`
		ContentRatings struct {
			Results []struct {
				ISO31661 string `json:"iso_3166_1"`
				Rating   string `json:"rating"`
			} `json:"results"`
		} `json:"content_ratings"`
		AggregateCredits struct {
			Cast []struct {
				ID          int    `json:"id"`
				Name        string `json:"name"`
				Order       int    `json:"order"`
				ProfilePath string `json:"profile_path"`
				Roles       []struct {
					Character string `json:"character"`
				} `json:"roles"`
			} `json:"cast"`
			Crew []struct {
				Name string `json:"name"`
				Jobs []struct {
					Job string `json:"job"`
				} `json:"jobs"`
			} `json:"crew"`
		} `json:"aggregate_credits"`
		Images       tmdbImagesGroup `json:"images"`
		Translations struct {
			Translations []tmdbTranslation `json:"translations"`
		} `json:"translations"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 10<<20)).Decode(&p); err != nil {
		return RichMediaMeta{}, err
	}
	year := ""
	if len(p.FirstAirDate) >= 4 {
		year = p.FirstAirDate[:4]
	}
	tvdb := ""
	if p.ExternalIDs.TVDBID > 0 {
		tvdb = strconv.Itoa(p.ExternalIDs.TVDBID)
	}
	runtime := 0
	if len(p.EpisodeRunTime) > 0 {
		runtime = p.EpisodeRunTime[0]
	}
	meta := RichMediaMeta{
		Provider:      "tmdb",
		MediaType:     "tv",
		TMDBID:        p.ID,
		IMDBID:        p.ExternalIDs.IMDBID,
		TVDBID:        tvdb,
		Title:         p.Name,
		OriginalTitle: p.OriginalName,
		OriginalLang:  p.OriginalLanguage,
		Tagline:       p.Tagline,
		Plot:          p.Overview,
		Year:          year,
		Premiered:     p.FirstAirDate,
		Aired:         p.FirstAirDate,
		Status:        p.Status,
		Runtime:       runtime,
		Votes:         p.VoteCount,
		Countries:     p.OriginCountry,
		TotalSeasons:  p.NumberOfSeasons,
		TotalEpisodes: p.NumberOfEpisodes,
		SeasonPosters: make(map[int]string),
		NamedSeasons:  make(map[int]string),
	}
	if p.VoteAverage > 0 {
		meta.Rating = fmt.Sprintf("%.1f", p.VoteAverage)
	}
	for _, g := range p.Genres {
		meta.Genres = append(meta.Genres, g.Name)
	}
	for _, nw := range p.Networks {
		meta.Studios = append(meta.Studios, nw.Name)
	}
	for _, cb := range p.CreatedBy {
		meta.Directors = append(meta.Directors, cb.Name)
	}
	for _, cr := range p.AggregateCredits.Crew {
		for _, j := range cr.Jobs {
			if j.Job == "Director" {
				meta.Directors = append(meta.Directors, cr.Name)
			} else if j.Job == "Writer" || j.Job == "Screenplay" || j.Job == "Series Composition" {
				meta.Credits = append(meta.Credits, cr.Name)
			}
		}
	}
	for _, a := range p.AggregateCredits.Cast {
		if len(meta.Actors) >= maxCachedActors {
			break
		}
		role := ""
		if len(a.Roles) > 0 {
			role = a.Roles[0].Character
		}
		thumb := ""
		if a.ProfilePath != "" {
			thumb = effectiveTMDBImgBase(ctx) + "/" + tmdbImageSize("profile", imgQuality) + a.ProfilePath
		}
		meta.Actors = append(meta.Actors, RichActor{
			Name:   CleanPersonName(a.Name),
			Role:   role,
			Thumb:  thumb,
			TMDBID: a.ID,
			Order:  a.Order,
		})
	}
	for _, r := range p.ContentRatings.Results {
		if r.ISO31661 == "US" && strings.TrimSpace(r.Rating) != "" {
			meta.MPAA = strings.TrimSpace(r.Rating)
			break
		}
	}
	if meta.MPAA == "" && len(p.ContentRatings.Results) > 0 {
		meta.MPAA = strings.TrimSpace(p.ContentRatings.Results[0].Rating)
	}
	applyTranslationFallbackWithOpts(&meta, p.Translations.Translations, lang, opts)

	imgRoot := effectiveTMDBImgBase(ctx)
	if pp := pickTMDBImageWithMode(p.Images.Posters, lang, p.OriginalLanguage, false, opts.PreferOriginalPoster); pp != "" {
		meta.PosterURL = imgRoot + "/" + tmdbImageSize("poster", imgQuality) + pp
	} else if p.PosterPath != "" {
		meta.PosterURL = imgRoot + "/" + tmdbImageSize("poster", imgQuality) + p.PosterPath
	}
	if bp := pickTMDBImage(p.Images.Backdrops, lang, p.OriginalLanguage, true); bp != "" {
		meta.FanartURL = imgRoot + "/" + tmdbImageSize("fanart", imgQuality) + bp
	} else if p.BackdropPath != "" {
		meta.FanartURL = imgRoot + "/" + tmdbImageSize("fanart", imgQuality) + p.BackdropPath
	}
	if lp := pickTMDBImage(p.Images.Logos, lang, p.OriginalLanguage, false); lp != "" {
		meta.ClearLogoURL = imgRoot + "/" + tmdbImageSize("logo", imgQuality) + lp
	}
	for _, s := range p.Seasons {
		if s.Name != "" {
			meta.NamedSeasons[s.SeasonNumber] = s.Name
		}
		if s.PosterPath != "" {
			meta.SeasonPosters[s.SeasonNumber] = imgRoot + "/" + tmdbImageSize("poster", imgQuality) + s.PosterPath
		}
	}

	if raw, err := json.Marshal(meta); err == nil {
		_ = db.SetMetadataCache(cacheKey, "tmdb", string(raw), dynamicMetaTTL(meta.Premiered))
	}
	finalizeRichMeta(ctx, db, apiKey, proxyURL, lang, &meta, opts, maxActors)
	return meta, nil
}

// FetchTMDBSeasonFull loads an entire season once (cached in SQLite) to avoid N+1 episode requests.
// When targeting Chinese, falls back to zh-TW / zh-HK for any episode missing Chinese title or overview.
func FetchTMDBSeasonFull(ctx context.Context, db *store.DB, apiKey, lang, proxyURL, imgQuality string, showID, seasonNum int) (RichSeasonMeta, error) {
	if strings.TrimSpace(apiKey) == "" || showID <= 0 || seasonNum < 0 {
		return RichSeasonMeta{}, fmt.Errorf("missing TMDB season params")
	}
	if lang == "" {
		lang = "zh-CN"
	}
	cacheKey := fmt.Sprintf("tmdb:season:%d:%d:%s:%s%s", showID, seasonNum, strings.ToLower(lang), strings.ToLower(imgQuality), metaBaseCacheSuffix(ctx))
	if cached, ok := db.GetMetadataCache(cacheKey); ok {
		var s RichSeasonMeta
		if json.Unmarshal([]byte(cached), &s) == nil && s.Episodes != nil {
			return s, nil
		}
	}
	season, err := fetchTMDBSeasonRaw(ctx, apiKey, lang, proxyURL, imgQuality, showID, seasonNum)
	if err != nil {
		return RichSeasonMeta{}, err
	}
	// Multi-region Chinese fallback for missing/generic/Japanese season or episode titles and overviews.
	fallbackErr := false
	if strings.HasPrefix(strings.ToLower(lang), "zh") {
		needsFallback := !containsHan(season.Title) || NeedsChineseLocalization(season.Title) ||
			!IsUsefulPlot(season.Plot) || NeedsChineseLocalization(season.Plot)
		if !needsFallback {
			for _, ep := range season.Episodes {
				if IsGenericEpisodeTitle(ep.Title, "") || !containsHan(ep.Title) || NeedsChineseLocalization(ep.Title) || !IsUsefulPlot(ep.Plot) || NeedsChineseLocalization(ep.Plot) {
					needsFallback = true
					break
				}
			}
		}
		if needsFallback {
			for _, region := range chineseRegionPriority(lang) {
				fbLang := "zh-" + region
				if strings.EqualFold(fbLang, lang) {
					continue
				}
				fb, ferr := fetchTMDBSeasonRaw(ctx, apiKey, fbLang, proxyURL, imgQuality, showID, seasonNum)
				if ferr != nil {
					fallbackErr = true
					continue
				}
				if (!containsHan(season.Title) || NeedsChineseLocalization(season.Title)) && containsHan(fb.Title) && !NeedsChineseLocalization(fb.Title) {
					season.Title = fb.Title
				}
				if (!IsUsefulPlot(season.Plot) || NeedsChineseLocalization(season.Plot)) && IsUsefulPlot(fb.Plot) && !NeedsChineseLocalization(fb.Plot) {
					season.Plot = fb.Plot
				}
				for epNum, ep := range season.Episodes {
					fbEp, ok := fb.Episodes[epNum]
					if !ok {
						continue
					}
					changed := false
					if (IsGenericEpisodeTitle(ep.Title, "") || !containsHan(ep.Title) || NeedsChineseLocalization(ep.Title)) && !IsGenericEpisodeTitle(fbEp.Title, "") && containsHan(fbEp.Title) && !NeedsChineseLocalization(fbEp.Title) {
						ep.Title = fbEp.Title
						changed = true
					}
					if (!IsUsefulPlot(ep.Plot) || NeedsChineseLocalization(ep.Plot)) && IsUsefulPlot(fbEp.Plot) && !NeedsChineseLocalization(fbEp.Plot) {
						ep.Plot = fbEp.Plot
						changed = true
					}
					if changed {
						season.Episodes[epNum] = ep
					}
				}
			}
		}
	}
	if raw, err := json.Marshal(season); err == nil {
		ttl := dynamicMetaTTL(season.Premiered)
		if fallbackErr && ttl > 30*time.Minute {
			ttl = 30 * time.Minute
		}
		_ = db.SetMetadataCache(cacheKey, "tmdb", string(raw), ttl)
	}
	return season, nil
}

func fetchTMDBSeasonRaw(ctx context.Context, apiKey, lang, proxyURL, imgQuality string, showID, seasonNum int) (RichSeasonMeta, error) {
	if err := tmdbLimiter.wait(ctx); err != nil {
		return RichSeasonMeta{}, err
	}
	u := fmt.Sprintf("%s/3/tv/%d/season/%d?api_key=%s&language=%s&append_to_response=credits",
		effectiveTMDBAPIBase(ctx), showID, seasonNum, url.QueryEscape(apiKey), url.QueryEscape(lang))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return RichSeasonMeta{}, fmt.Errorf("%s", SanitizeErrForLog(err))
	}
	resp, err := doMetadataHTTPWithRetry(ctx, metadataLongHTTPClient(proxyURL), req)
	if err != nil {
		return RichSeasonMeta{}, fmt.Errorf("%s", SanitizeErrForLog(err))
	}
	defer drainAndClose(resp.Body)
	if resp.StatusCode >= 400 {
		return RichSeasonMeta{}, fmt.Errorf("TMDB 季详情失败（HTTP %d）", resp.StatusCode)
	}
	var p struct {
		ID           int    `json:"id"`
		Name         string `json:"name"`
		Overview     string `json:"overview"`
		AirDate      string `json:"air_date"`
		SeasonNumber int    `json:"season_number"`
		PosterPath   string `json:"poster_path"`
		Credits      struct {
			Cast []struct {
				ID          int    `json:"id"`
				Name        string `json:"name"`
				Character   string `json:"character"`
				Order       int    `json:"order"`
				ProfilePath string `json:"profile_path"`
			} `json:"cast"`
		} `json:"credits"`
		Episodes []struct {
			ID            int     `json:"id"`
			EpisodeNumber int     `json:"episode_number"`
			SeasonNumber  int     `json:"season_number"`
			Name          string  `json:"name"`
			Overview      string  `json:"overview"`
			AirDate       string  `json:"air_date"`
			Runtime       int     `json:"runtime"`
			VoteAverage   float64 `json:"vote_average"`
			VoteCount     int     `json:"vote_count"`
			StillPath     string  `json:"still_path"`
			Crew          []struct {
				Name string `json:"name"`
				Job  string `json:"job"`
			} `json:"crew"`
			GuestStars []struct {
				ID          int    `json:"id"`
				Name        string `json:"name"`
				Character   string `json:"character"`
				Order       int    `json:"order"`
				ProfilePath string `json:"profile_path"`
			} `json:"guest_stars"`
		} `json:"episodes"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&p); err != nil {
		return RichSeasonMeta{}, err
	}
	year := ""
	if len(p.AirDate) >= 4 {
		year = p.AirDate[:4]
	}
	imgRoot := effectiveTMDBImgBase(ctx)
	sm := RichSeasonMeta{
		TMDBID:       p.ID,
		SeasonNumber: p.SeasonNumber,
		Title:        p.Name,
		Plot:         p.Overview,
		Premiered:    p.AirDate,
		Year:         year,
		Episodes:     make(map[int]RichEpisodeMeta, len(p.Episodes)),
	}
	if p.PosterPath != "" {
		sm.PosterURL = imgRoot + "/" + tmdbImageSize("poster", imgQuality) + p.PosterPath
	}
	for i, c := range p.Credits.Cast {
		if i >= 30 {
			break
		}
		thumb := ""
		if c.ProfilePath != "" {
			thumb = imgRoot + "/" + tmdbImageSize("profile", imgQuality) + c.ProfilePath
		}
		sm.Actors = append(sm.Actors, RichActor{
			Name:   CleanPersonName(c.Name),
			Role:   c.Character,
			Thumb:  thumb,
			TMDBID: c.ID,
			Order:  c.Order,
		})
	}
	for _, ep := range p.Episodes {
		epYear := ""
		if len(ep.AirDate) >= 4 {
			epYear = ep.AirDate[:4]
		}
		em := RichEpisodeMeta{
			EpisodeTMDBID: ep.ID,
			ShowTMDBID:    showID,
			Season:        ep.SeasonNumber,
			Episode:       ep.EpisodeNumber,
			Title:         ep.Name,
			Plot:          ep.Overview,
			Aired:         ep.AirDate,
			Year:          epYear,
			Runtime:       ep.Runtime,
			Votes:         ep.VoteCount,
		}
		if ep.VoteAverage > 0 {
			em.Rating = fmt.Sprintf("%.1f", ep.VoteAverage)
		}
		if ep.StillPath != "" {
			em.StillURL = imgRoot + "/" + tmdbImageSize("still", imgQuality) + ep.StillPath
		}
		for _, cr := range ep.Crew {
			if cr.Job == "Director" {
				em.Directors = append(em.Directors, cr.Name)
			} else if cr.Job == "Writer" || cr.Job == "Screenplay" {
				em.Credits = append(em.Credits, cr.Name)
			}
		}
		for i, gs := range ep.GuestStars {
			if i >= 10 {
				break
			}
			thumb := ""
			if gs.ProfilePath != "" {
				thumb = imgRoot + "/" + tmdbImageSize("profile", imgQuality) + gs.ProfilePath
			}
			em.Actors = append(em.Actors, RichActor{
				Name:   gs.Name,
				Role:   gs.Character,
				Thumb:  thumb,
				TMDBID: gs.ID,
				Order:  gs.Order,
			})
		}
		sm.Episodes[ep.EpisodeNumber] = em
	}
	return sm, nil
}

// FindTMDBByExternalID resolves an IMDb (imdb_id) or TVDB (tvdb_id) identifier to TMDB mediaType & ID via /3/find,
// with positive (30d) and negative (7d) caching in SQLite metadata_cache.
func FindTMDBByExternalID(ctx context.Context, db *store.DB, apiKey, lang, proxyURL, externalSource, externalID string) (string, int, error) {
	src := strings.ToLower(strings.TrimSpace(externalSource))
	id := strings.TrimSpace(externalID)
	if src == "imdb_id" {
		id = strings.ToLower(id)
		if !strings.HasPrefix(id, "tt") {
			return "", 0, fmt.Errorf("invalid imdb lookup params")
		}
	} else if src == "tvdb_id" {
		if id == "" {
			return "", 0, fmt.Errorf("invalid tvdb lookup params")
		}
	} else {
		return "", 0, fmt.Errorf("unsupported external_source: %s", externalSource)
	}
	if strings.TrimSpace(apiKey) == "" {
		return "", 0, fmt.Errorf("missing tmdb api key")
	}
	if strings.TrimSpace(lang) == "" {
		lang = "zh-CN"
	}
	cacheKey := "tmdb:ext:" + src + ":" + id + metaBaseCacheSuffix(ctx)
	if db != nil {
		if cached, ok := db.GetMetadataCache(cacheKey); ok {
			var pair struct {
				Type string `json:"type"`
				ID   int    `json:"id"`
				Miss bool   `json:"miss"`
			}
			if json.Unmarshal([]byte(cached), &pair) == nil {
				if pair.Miss {
					return "", 0, fmt.Errorf("缓存命中：未找到外部 ID %s (%s) 对应的 TMDB 条目", id, src)
				}
				if pair.ID > 0 {
					return pair.Type, pair.ID, nil
				}
			}
		}
	}
	if err := tmdbLimiter.wait(ctx); err != nil {
		return "", 0, err
	}
	u := fmt.Sprintf("%s/3/find/%s?api_key=%s&external_source=%s&language=%s",
		effectiveTMDBAPIBase(ctx), url.PathEscape(id), url.QueryEscape(apiKey), url.QueryEscape(src), url.QueryEscape(lang))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", 0, fmt.Errorf("%s", SanitizeErrForLog(err))
	}
	resp, err := doMetadataHTTPWithRetry(ctx, metadataLongHTTPClient(proxyURL), req)
	if err != nil {
		return "", 0, fmt.Errorf("%s", SanitizeErrForLog(err))
	}
	defer drainAndClose(resp.Body)
	if resp.StatusCode >= 400 {
		return "", 0, fmt.Errorf("TMDB find 失败（HTTP %d）", resp.StatusCode)
	}
	var p struct {
		MovieResults []struct {
			ID int `json:"id"`
		} `json:"movie_results"`
		TVResults []struct {
			ID int `json:"id"`
		} `json:"tv_results"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&p); err != nil {
		return "", 0, err
	}
	mt, tid := "", 0
	if len(p.MovieResults) > 0 {
		mt, tid = "movie", p.MovieResults[0].ID
	} else if len(p.TVResults) > 0 {
		mt, tid = "tv", p.TVResults[0].ID
	}
	if tid == 0 {
		if db != nil {
			negRaw, _ := json.Marshal(map[string]any{"miss": true})
			_ = db.SetMetadataCache(cacheKey, "tmdb", string(negRaw), 7*24*time.Hour)
		}
		return "", 0, fmt.Errorf("未找到外部 ID %s (%s) 对应的 TMDB 条目", id, src)
	}
	if db != nil {
		raw, _ := json.Marshal(map[string]any{"type": mt, "id": tid})
		_ = db.SetMetadataCache(cacheKey, "tmdb", string(raw), 30*24*time.Hour)
	}
	return mt, tid, nil
}

// SearchTMDBMultiStepErr distinguishes genuine empty misses from network/provider errors
// so callers never write negative cache entries during transient outages.
func SearchTMDBMultiStepErr(ctx context.Context, apiKey, lang, proxyURL, mediaType, chsTitle, engTitle, year string) (MediaIdentifyResult, bool, error) {
	type step struct{ q, y string }
	var steps []step
	add := func(q, y string) {
		q = strings.TrimSpace(q)
		if q == "" {
			return
		}
		for _, s := range steps {
			if strings.EqualFold(s.q, q) && s.y == y {
				return
			}
		}
		steps = append(steps, step{q: q, y: y})
	}
	if year != "" {
		add(chsTitle, year)
	}
	add(chsTitle, "")
	if year != "" {
		add(engTitle, year)
	}
	add(engTitle, "")

	var lastErr error
	for _, st := range steps {
		if ctx.Err() != nil {
			return MediaIdentifyResult{}, false, ctx.Err()
		}
		res, err := IdentifyTMDB(ctx, apiKey, lang, proxyURL, mediaType, st.q, st.y)
		if err != nil {
			lastErr = err
			continue
		}
		if len(res) == 0 {
			continue
		}
		if best, ok := SelectBestCandidate(res, chsTitle, engTitle, year); ok {
			return best, true, nil
		}
	}
	if lastErr != nil {
		return MediaIdentifyResult{}, false, lastErr
	}
	return MediaIdentifyResult{}, false, nil
}

/* ---------------- Fanart.tv Client ---------------- */

type fanartImageEntry struct {
	URL   string `json:"url"`
	Lang  string `json:"lang"`
	Likes string `json:"likes"`
}

func pickFanartImageWithMode(list []fanartImageEntry, prefLang, origLang string, preferOriginal bool) string {
	if len(list) == 0 {
		return ""
	}
	prefMain := primaryLangCode(prefLang)
	origMain := primaryLangCode(origLang)
	rank := func(l string) int {
		ll := strings.ToLower(strings.TrimSpace(l))
		if preferOriginal && origMain != "" {
			if ll == origMain {
				return 5
			}
			if prefMain != "" && ll == prefMain {
				return 4
			}
			if ll == "zh" {
				return 3
			}
			if ll == "en" {
				return 1
			}
			return 0
		}
		if prefMain != "" && ll == prefMain {
			return 4
		}
		if ll == "zh" {
			return 3
		}
		if origMain != "" && ll == origMain {
			return 2
		}
		if ll == "en" {
			return 1
		}
		return 0
	}
	best := list[0]
	bestRank := rank(best.Lang)
	bestLikes, _ := strconv.Atoi(best.Likes)
	for _, it := range list[1:] {
		r := rank(it.Lang)
		lk, _ := strconv.Atoi(it.Likes)
		if r > bestRank || (r == bestRank && lk > bestLikes) {
			best = it
			bestRank = r
			bestLikes = lk
		}
	}
	return best.URL
}

// EnrichWithFanart augments ClearLogo/Banner/ClearArt/Disc/Fanart/Poster from Fanart.tv (optional API key).
func EnrichWithFanart(ctx context.Context, db *store.DB, apiKey, proxyURL, lang string, m *RichMediaMeta) {
	if m == nil || strings.TrimSpace(apiKey) == "" {
		return
	}
	var endpoint, cacheKey string
	if m.MediaType == "movie" && m.TMDBID > 0 {
		endpoint = fmt.Sprintf("%s/v3/movies/%d?api_key=%s", strings.TrimRight(fanartAPIBase, "/"), m.TMDBID, url.QueryEscape(apiKey))
		cacheKey = fmt.Sprintf("fanart:movie:%d", m.TMDBID)
	} else if m.MediaType == "tv" && m.TVDBID != "" {
		endpoint = fmt.Sprintf("%s/v3/tv/%s?api_key=%s", strings.TrimRight(fanartAPIBase, "/"), url.PathEscape(m.TVDBID), url.QueryEscape(apiKey))
		cacheKey = "fanart:tv:" + m.TVDBID
	} else {
		return
	}
	var body []byte
	negKey := "neg:" + cacheKey
	if isNegCacheHit(db, negKey) {
		return
	}
	if cached, ok := db.GetMetadataCache(cacheKey); ok {
		body = []byte(cached)
	} else {
		if err := fanartLimiter.wait(ctx); err != nil {
			return
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return
		}
		resp, err := doMetadataHTTPWithRetry(ctx, metadataLongHTTPClient(proxyURL), req)
		if err != nil {
			return
		}
		defer drainAndClose(resp.Body)
		if resp.StatusCode == http.StatusNotFound {
			setNegCache(db, negKey, "fanart", 7*24*time.Hour)
			return
		}
		if resp.StatusCode >= 400 {
			return
		}
		var rerr error
		body, rerr = io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		if rerr != nil || len(body) == 0 {
			return
		}
		_ = db.SetMetadataCache(cacheKey, "fanart", string(body), 14*24*time.Hour)
	}
	var data map[string][]fanartImageEntry
	if json.Unmarshal(body, &data) != nil {
		return
	}
	opts := MetaRuntimeFromCtx(ctx)
	pickFirst := func(preferOrig bool, keys ...string) string {
		for _, k := range keys {
			if u := pickFanartImageWithMode(data[k], lang, m.OriginalLang, preferOrig); u != "" {
				return u
			}
		}
		return ""
	}
	// Fanart ClearLogo takes priority over TMDB (per MoviePilot module priority).
	if m.MediaType == "movie" {
		if u := pickFirst(false, "hdmovielogo", "movielogo", "clearlogo"); u != "" {
			m.ClearLogoURL = u
		}
		if m.BannerURL == "" {
			m.BannerURL = pickFirst(false, "moviebanner")
		}
		if m.ClearArtURL == "" {
			m.ClearArtURL = pickFirst(false, "hdmovieclearart", "movieart")
		}
		if m.DiscURL == "" {
			m.DiscURL = pickFirst(false, "moviedisc")
		}
		if m.FanartURL == "" {
			m.FanartURL = pickFirst(false, "moviebackground")
		}
		if m.PosterURL == "" {
			m.PosterURL = pickFirst(opts.PreferOriginalPoster, "movieposter")
		}
	} else {
		if u := pickFirst(false, "hdtvlogo", "clearlogo"); u != "" {
			m.ClearLogoURL = u
		}
		if m.BannerURL == "" {
			m.BannerURL = pickFirst(false, "tvbanner")
		}
		if m.ClearArtURL == "" {
			m.ClearArtURL = pickFirst(false, "hdclearart", "clearart")
		}
		if m.FanartURL == "" {
			m.FanartURL = pickFirst(false, "showbackground")
		}
		if m.PosterURL == "" {
			m.PosterURL = pickFirst(opts.PreferOriginalPoster, "tvposter")
		}
	}
}

/* ---------------- Bangumi v0 Client ---------------- */

var bangumiGenreWhitelist = map[string]bool{
	"科幻": true, "奇幻": true, "冒险": true, "动作": true, "恋爱": true, "校园": true,
	"日常": true, "搞笑": true, "悬疑": true, "推理": true, "恐怖": true, "治愈": true,
	"催泪": true, "热血": true, "战斗": true, "机战": true, "运动": true, "音乐": true,
	"美食": true, "历史": true, "战争": true, "职场": true, "百合": true, "后宫": true,
	"异世界": true, "穿越": true, "青春": true, "剧情": true, "神魔": true, "智斗": true,
}

func bgmRequest(ctx context.Context, method, urlStr, token, proxyURL string, body io.Reader) (*http.Response, error) {
	if err := bgmLimiter.wait(ctx); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, urlStr, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", metaUserAgent)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if strings.TrimSpace(token) != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(token))
	}
	return doMetadataHTTPWithRetry(ctx, metadataHTTPClient(proxyURL), req)
}

func cleanBangumiImageURL(u string) string {
	s := strings.TrimSpace(u)
	if s == "" || strings.Contains(s, "no_icon") {
		return ""
	}
	return s
}

// FetchBangumiSubjectFull fetches subject details + characters (VA actors) + persons (directors/writers).
func FetchBangumiSubjectFull(ctx context.Context, db *store.DB, token, proxyURL string, subjectID int) (RichMediaMeta, error) {
	if subjectID <= 0 {
		return RichMediaMeta{}, fmt.Errorf("invalid bangumi subject id")
	}
	cacheKey := fmt.Sprintf("bgm:subject:%d", subjectID)
	if cached, ok := db.GetMetadataCache(cacheKey); ok {
		var m RichMediaMeta
		if json.Unmarshal([]byte(cached), &m) == nil && m.BangumiID > 0 {
			return m, nil
		}
	}
	base := strings.TrimRight(bgmAPIBase, "/")
	resp, err := bgmRequest(ctx, http.MethodGet, fmt.Sprintf("%s/v0/subjects/%d", base, subjectID), token, proxyURL, nil)
	if err != nil {
		return RichMediaMeta{}, fmt.Errorf("%s", SanitizeErrForLog(err))
	}
	defer drainAndClose(resp.Body)
	if resp.StatusCode >= 400 {
		return RichMediaMeta{}, fmt.Errorf("Bangumi 条目详情失败（HTTP %d）", resp.StatusCode)
	}
	var s struct {
		ID       int    `json:"id"`
		Name     string `json:"name"`
		NameCN   string `json:"name_cn"`
		Summary  string `json:"summary"`
		Date     string `json:"date"`
		Platform string `json:"platform"`
		Eps      int    `json:"eps"`
		Images   struct {
			Large  string `json:"large"`
			Common string `json:"common"`
		} `json:"images"`
		Rating struct {
			Score float64 `json:"score"`
			Total int     `json:"total"`
		} `json:"rating"`
		Tags []struct {
			Name  string `json:"name"`
			Count int    `json:"count"`
		} `json:"tags"`
		Infobox []struct {
			Key   string `json:"key"`
			Value any    `json:"value"`
		} `json:"infobox"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&s); err != nil {
		return RichMediaMeta{}, err
	}
	title := html.UnescapeString(strings.TrimSpace(s.NameCN))
	orig := html.UnescapeString(strings.TrimSpace(s.Name))
	if title == "" {
		title = orig
	}
	year := ""
	if len(s.Date) >= 4 {
		year = s.Date[:4]
	}
	mt := "tv"
	if strings.Contains(s.Platform, "剧场版") {
		mt = "movie"
	}
	poster := cleanBangumiImageURL(s.Images.Large)
	if poster == "" {
		poster = cleanBangumiImageURL(s.Images.Common)
	}
	meta := RichMediaMeta{
		Provider:      "bangumi",
		MediaType:     mt,
		BangumiID:     s.ID,
		Title:         title,
		OriginalTitle: orig,
		Plot:          strings.TrimSpace(s.Summary),
		Year:          year,
		Premiered:     s.Date,
		Aired:         s.Date,
		Votes:         s.Rating.Total,
		TotalEpisodes: s.Eps,
		PosterURL:     poster,
	}
	if s.Rating.Score > 0 {
		meta.Rating = fmt.Sprintf("%.1f", s.Rating.Score)
	}
	sort.Slice(s.Tags, func(i, j int) bool { return s.Tags[i].Count > s.Tags[j].Count })
	for _, tg := range s.Tags {
		if bangumiGenreWhitelist[tg.Name] && len(meta.Genres) < 4 {
			meta.Genres = append(meta.Genres, tg.Name)
		} else if len(meta.Tags) < 8 {
			meta.Tags = append(meta.Tags, tg.Name)
		}
	}

	// Best-effort characters (CV -> actor)
	partialErr := false
	if cr, cerr := bgmRequest(ctx, http.MethodGet, fmt.Sprintf("%s/v0/subjects/%d/characters", base, subjectID), token, proxyURL, nil); cerr == nil {
		if cr.StatusCode < 400 {
			var chars []struct {
				Name     string `json:"name"`
				Relation string `json:"relation"`
				Actors   []struct {
					ID     int    `json:"id"`
					Name   string `json:"name"`
					Images struct {
						Large string `json:"large"`
					} `json:"images"`
				} `json:"actors"`
			}
			if json.NewDecoder(io.LimitReader(cr.Body, 4<<20)).Decode(&chars) == nil {
				relRank := func(r string) int {
					switch r {
					case "主角":
						return 0
					case "配角":
						return 1
					case "客串":
						return 2
					default:
						return 3
					}
				}
				sort.SliceStable(chars, func(i, j int) bool { return relRank(chars[i].Relation) < relRank(chars[j].Relation) })
				seenActor := make(map[string]bool)
				for _, ch := range chars {
					for _, va := range ch.Actors {
						if len(meta.Actors) >= 25 {
							break
						}
						ak := strings.ToLower(strings.TrimSpace(va.Name) + "|" + strings.TrimSpace(ch.Name))
						if seenActor[ak] {
							continue
						}
						seenActor[ak] = true
						meta.Actors = append(meta.Actors, RichActor{
							Name:      va.Name,
							Role:      ch.Name,
							Thumb:     cleanBangumiImageURL(va.Images.Large),
							BangumiID: va.ID,
							Order:     len(meta.Actors),
						})
					}
				}
			} else {
				partialErr = true
			}
		} else {
			partialErr = true
		}
		drainAndClose(cr.Body)
	} else {
		partialErr = true
	}

	// Best-effort persons (director / writer / studio)
	if pr, perr := bgmRequest(ctx, http.MethodGet, fmt.Sprintf("%s/v0/subjects/%d/persons", base, subjectID), token, proxyURL, nil); perr == nil {
		if pr.StatusCode < 400 {
			var persons []struct {
				Name     string `json:"name"`
				Relation string `json:"relation"`
			}
			if json.NewDecoder(io.LimitReader(pr.Body, 2<<20)).Decode(&persons) == nil {
				for _, pn := range persons {
					rel := strings.TrimSpace(pn.Relation)
					switch {
					case strings.Contains(rel, "导演"), strings.Contains(rel, "監督"):
						meta.Directors = append(meta.Directors, pn.Name)
					case strings.Contains(rel, "脚本"), strings.Contains(rel, "原作"), strings.Contains(rel, "系列构成"):
						meta.Credits = append(meta.Credits, pn.Name)
					case rel == "动画制作" || rel == "制作会社":
						meta.Studios = append(meta.Studios, pn.Name)
					}
				}
			} else {
				partialErr = true
			}
		} else {
			partialErr = true
		}
		drainAndClose(pr.Body)
	} else {
		partialErr = true
	}
	// Infobox fallback for Studios ("动画制作")
	for _, info := range s.Infobox {
		if strings.TrimSpace(info.Key) != "动画制作" {
			continue
		}
		switch v := info.Value.(type) {
		case string:
			if tv := strings.TrimSpace(v); tv != "" {
				meta.Studios = append(meta.Studios, tv)
			}
		case []any:
			for _, item := range v {
				if mp, ok := item.(map[string]any); ok {
					if sv, ok := mp["v"].(string); ok && strings.TrimSpace(sv) != "" {
						meta.Studios = append(meta.Studios, strings.TrimSpace(sv))
					}
				}
			}
		}
	}
	meta.Directors = dedupStrings(meta.Directors)
	if len(meta.Directors) > 6 {
		meta.Directors = meta.Directors[:6]
	}
	meta.Credits = dedupStrings(meta.Credits)
	if len(meta.Credits) > 8 {
		meta.Credits = meta.Credits[:8]
	}
	meta.Studios = dedupStrings(meta.Studios)
	if len(meta.Studios) > 4 {
		meta.Studios = meta.Studios[:4]
	}

	if raw, err := json.Marshal(meta); err == nil {
		ttl := dynamicMetaTTL(meta.Premiered)
		if partialErr && ttl > 30*time.Minute {
			ttl = 30 * time.Minute
		}
		_ = db.SetMetadataCache(cacheKey, "bangumi", string(raw), ttl)
	}
	return meta, nil
}

// FetchBangumiEpisodes returns (normalEpisodes, specialEpisodes) keyed by integer sort number.
func FetchBangumiEpisodes(ctx context.Context, db *store.DB, token, proxyURL string, subjectID int) (map[int]RichEpisodeMeta, map[int]RichEpisodeMeta, error) {
	normal := make(map[int]RichEpisodeMeta)
	special := make(map[int]RichEpisodeMeta)
	if subjectID <= 0 {
		return normal, special, fmt.Errorf("invalid bangumi subject id")
	}
	cacheKey := fmt.Sprintf("bgm:eps:%d", subjectID)
	if cached, ok := db.GetMetadataCache(cacheKey); ok {
		var pack struct {
			Normal  map[int]RichEpisodeMeta `json:"normal"`
			Special map[int]RichEpisodeMeta `json:"special"`
		}
		if json.Unmarshal([]byte(cached), &pack) == nil && pack.Normal != nil {
			return pack.Normal, pack.Special, nil
		}
	}
	normal, special, err := fetchBangumiEpisodesRaw(ctx, token, proxyURL, subjectID)
	if err != nil {
		return normal, special, err
	}
	raw, _ := json.Marshal(map[string]any{"normal": normal, "special": special})
	_ = db.SetMetadataCache(cacheKey, "bangumi", string(raw), 7*24*time.Hour)
	return normal, special, nil
}

func fetchBangumiEpisodesRaw(ctx context.Context, token, proxyURL string, subjectID int) (map[int]RichEpisodeMeta, map[int]RichEpisodeMeta, error) {
	normal := make(map[int]RichEpisodeMeta)
	special := make(map[int]RichEpisodeMeta)
	base := strings.TrimRight(bgmAPIBase, "/")
	for offset := 0; offset < 5000; {
		resp, err := bgmRequest(ctx, http.MethodGet, fmt.Sprintf("%s/v0/episodes?subject_id=%d&limit=50&offset=%d", base, subjectID, offset), token, proxyURL, nil)
		if err != nil {
			return normal, special, err
		}
		if resp.StatusCode >= 400 {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			drainAndClose(resp.Body)
			return normal, special, fmt.Errorf("bangumi episodes HTTP %d", resp.StatusCode)
		}
		var page struct {
			Total int `json:"total"`
			Data  []struct {
				ID      int     `json:"id"`
				Type    int     `json:"type"`
				Name    string  `json:"name"`
				NameCN  string  `json:"name_cn"`
				Sort    float64 `json:"sort"`
				EP      int     `json:"ep"`
				AirDate string  `json:"airdate"`
				Desc    string  `json:"desc"`
			} `json:"data"`
		}
		derr := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&page)
		drainAndClose(resp.Body)
		if derr != nil {
			return normal, special, fmt.Errorf("bangumi episodes decode error: %w", derr)
		}
		if len(page.Data) == 0 {
			break
		}
		for _, ep := range page.Data {
			isFrac := math.Floor(ep.Sort) != ep.Sort
			// Never let fractional recap episodes (e.g. sort=12.5) overwrite regular episode 12.
			if ep.Type == 0 && isFrac {
				continue
			}
			num := int(ep.Sort)
			if ep.Type == 0 && ep.Sort == 0 && !isFrac {
				num = 0
			} else if num <= 0 {
				num = ep.EP
			}
			if num < 0 || (ep.Type != 0 && num == 0) {
				continue
			}
			t := html.UnescapeString(strings.TrimSpace(ep.NameCN))
			orig := html.UnescapeString(strings.TrimSpace(ep.Name))
			if t == "" {
				t = orig
			}
			yr := ""
			if len(ep.AirDate) >= 4 {
				yr = ep.AirDate[:4]
			}
			em := RichEpisodeMeta{
				BangumiEpID:   ep.ID,
				Episode:       num,
				Title:         t,
				OriginalTitle: orig,
				Plot:          strings.TrimSpace(ep.Desc),
				Aired:         ep.AirDate,
				Year:          yr,
			}
			if ep.Type == 0 {
				em.Season = 1
				normal[num] = em
				if ep.EP > 0 && ep.EP != num {
					if _, exists := normal[ep.EP]; !exists {
						dup := em
						dup.Episode = ep.EP
						normal[ep.EP] = dup
					}
				}
			} else if ep.Type == 1 || ep.Type == 6 {
				em.Season = 0
				special[num] = em
			}
		}
		offset += len(page.Data)
		if page.Total > 0 && offset >= page.Total {
			break
		}
	}
	return normal, special, nil
}

/* ---------------- Optional OpenAI-Compatible Translator ---------------- */

// TranslateViaOpenAI translates foreign plot/title/tagline to Simplified Chinese via an OpenAI-compatible API.
// Returns an error instead of echoing original foreign text on failure.
func isCloudMetadataHost(host string) bool {
	return store.IsBlockedProxyHost(host)
}

func TranslateViaOpenAI(ctx context.Context, baseURL, apiKey, model, proxyURL, text, kind string) (string, error) {
	return TranslateViaOpenAIWithTimeout(ctx, baseURL, apiKey, model, proxyURL, 30*time.Second, text, kind)
}

/* ---------------- Safe Artwork Downloader ---------------- */

// DownloadArtworkChecked downloads an artwork image with magic-byte verification and returns canonical extension.
func DownloadArtworkChecked(ctx context.Context, imageURL, proxyURL string) ([]byte, string, error) {
	u, uerr := url.Parse(strings.TrimSpace(imageURL))
	if uerr != nil || (!strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https")) || u.Hostname() == "" {
		return nil, "", fmt.Errorf("不支持的图片地址协议")
	}
	if isCloudMetadataHost(u.Hostname()) {
		return nil, "", fmt.Errorf("安全保护：禁止下载云元数据或保留地址图片")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, imageURL, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", metaUserAgent)
	req.Header.Set("Accept", "image/*,*/*;q=0.8")
	resp, err := doMetadataHTTPWithRetry(ctx, metadataLongHTTPClient(proxyURL), req)
	if err != nil {
		return nil, "", fmt.Errorf("%s", SanitizeErrForLog(err))
	}
	defer drainAndClose(resp.Body)
	if resp.StatusCode >= 400 {
		return nil, "", fmt.Errorf("下载图片失败（HTTP %d）", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxArtworkBytes+1))
	if err != nil {
		return nil, "", err
	}
	if len(data) == 0 || len(data) > maxArtworkBytes {
		return nil, "", fmt.Errorf("图片体积异常（%d bytes）", len(data))
	}
	ext := detectArtworkExt(data, resp.Header.Get("Content-Type"), imageURL)
	if ext == "" {
		return nil, "", fmt.Errorf("响应不是合法图片格式（已拒绝写入）")
	}
	return data, ext, nil
}

func detectArtworkExt(data []byte, contentType, rawURL string) string {
	_ = contentType
	_ = rawURL
	return detectStrictImageMagic(data)
}

// ScheduleEpisodeItem represents one episode's air date for subscription scheduling.
type ScheduleEpisodeItem struct {
	Season  int    `json:"season"`
	Episode int    `json:"episode"`
	Title   string `json:"title"`
	AirDate string `json:"airDate"`
}

// ShowScheduleInfo summarizes a show's airing status, metadata artwork, and episode release calendar.
type ShowScheduleInfo struct {
	Status        string                `json:"status"` // Returning Series|Ended|Canceled|airing|completed
	TotalEpisodes int                   `json:"totalEpisodes"`
	PosterURL     string                `json:"posterUrl,omitempty"`
	BackdropURL   string                `json:"backdropUrl,omitempty"`
	VoteAverage   float64               `json:"voteAverage,omitempty"`
	Overview      string                `json:"overview,omitempty"`
	OriginalLang  string                `json:"originalLang,omitempty"`
	NextAirDate   string                `json:"nextAirDate,omitempty"`
	NextSeason    int                   `json:"nextSeason,omitempty"`
	NextEpisode   int                   `json:"nextEpisode,omitempty"`
	Episodes      []ScheduleEpisodeItem `json:"episodes"`
}

// TMDBEpisodeGroup describes one alternate ordering (e.g. DVD / absolute order) from TMDB.
type TMDBEpisodeGroup struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Description  string `json:"description"`
	Type         int    `json:"type"`
	EpisodeCount int    `json:"episodeCount"`
	GroupCount   int    `json:"groupCount"`
}

func tmdbFetchCachedJSON(ctx context.Context, db *store.DB, apiKey, proxyURL, apiPath string, params map[string]string, out any, ttl time.Duration) error {
	q := url.Values{}
	q.Set("api_key", apiKey)
	for k, v := range params {
		if strings.TrimSpace(v) != "" {
			q.Set(k, v)
		}
	}
	cacheKey := "tmdb_eg:" + apiPath + ":" + params["language"] + metaBaseCacheSuffix(ctx)
	if db != nil {
		if raw, ok := db.GetMetadataCache(cacheKey); ok && json.Unmarshal([]byte(raw), out) == nil {
			return nil
		}
	}
	if err := tmdbLimiter.wait(ctx); err != nil {
		return err
	}
	u := fmt.Sprintf("%s/3%s?%s", effectiveTMDBAPIBase(ctx), apiPath, q.Encode())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return fmt.Errorf("%s", SanitizeErrForLog(err))
	}
	resp, err := doMetadataHTTPWithRetry(ctx, metadataLongHTTPClient(proxyURL), req)
	if err != nil {
		return fmt.Errorf("%s", SanitizeErrForLog(err))
	}
	defer drainAndClose(resp.Body)
	if resp.StatusCode >= 400 {
		return fmt.Errorf("TMDB 请求失败（HTTP %d）", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if err := json.Unmarshal(body, out); err != nil {
		return err
	}
	if db != nil && ttl > 0 {
		db.SetMetadataCache(cacheKey, "tmdb", string(body), ttl)
	}
	return nil
}

// FetchTMDBEpisodeGroups lists available episode groups for a TMDB TV series.
func FetchTMDBEpisodeGroups(ctx context.Context, db *store.DB, apiKey, lang, proxyURL string, tmdbID int) ([]TMDBEpisodeGroup, error) {
	if strings.TrimSpace(apiKey) == "" || tmdbID <= 0 {
		return nil, fmt.Errorf("missing TMDB key or id")
	}
	var resp struct {
		Results []struct {
			ID           string `json:"id"`
			Name         string `json:"name"`
			Description  string `json:"description"`
			Type         int    `json:"type"`
			EpisodeCount int    `json:"episode_count"`
			GroupCount   int    `json:"group_count"`
		} `json:"results"`
	}
	path := fmt.Sprintf("/tv/%d/episode_groups", tmdbID)
	if err := tmdbFetchCachedJSON(ctx, db, apiKey, proxyURL, path, map[string]string{"language": lang}, &resp, 24*time.Hour); err != nil {
		return nil, err
	}
	out := make([]TMDBEpisodeGroup, 0, len(resp.Results))
	for _, r := range resp.Results {
		if r.ID == "" {
			continue
		}
		out = append(out, TMDBEpisodeGroup{
			ID:           r.ID,
			Name:         r.Name,
			Description:  r.Description,
			Type:         r.Type,
			EpisodeCount: r.EpisodeCount,
			GroupCount:   r.GroupCount,
		})
	}
	return out, nil
}

// FetchTMDBEpisodeGroupSchedule pulls episode air dates mapped via a TMDB episode group.
func FetchTMDBEpisodeGroupSchedule(ctx context.Context, db *store.DB, apiKey, lang, proxyURL string, tmdbID int, groupID string, seasonOrder int) (ShowScheduleInfo, error) {
	if strings.TrimSpace(apiKey) == "" || strings.TrimSpace(groupID) == "" {
		return ShowScheduleInfo{}, fmt.Errorf("missing TMDB key or episode group id")
	}
	var tvStatus, posterURL, backdropURL, overview, origLang string
	var voteAvg float64
	if tmdbID > 0 {
		if tv, err := FetchTMDBTVFull(ctx, db, apiKey, lang, proxyURL, "balanced", tmdbID, 0); err == nil {
			tvStatus = tv.Status
			posterURL = tv.PosterURL
			backdropURL = tv.FanartURL
			overview = tv.Plot
			origLang = tv.OriginalLang
			if tv.Rating != "" {
				_, _ = fmt.Sscanf(tv.Rating, "%f", &voteAvg)
			}
		}
	}
	var grp struct {
		Groups []struct {
			Order    int    `json:"order"`
			Name     string `json:"name"`
			Episodes []struct {
				Order         int    `json:"order"`
				EpisodeNumber int    `json:"episode_number"`
				Name          string `json:"name"`
				AirDate       string `json:"air_date"`
			} `json:"episodes"`
		} `json:"groups"`
	}
	path := fmt.Sprintf("/tv/episode_group/%s", url.PathEscape(strings.TrimSpace(groupID)))
	if err := tmdbFetchCachedJSON(ctx, db, apiKey, proxyURL, path, map[string]string{"language": lang}, &grp, 6*time.Hour); err != nil {
		return ShowScheduleInfo{}, err
	}
	if seasonOrder <= 0 {
		seasonOrder = 1
	}
	info := ShowScheduleInfo{
		Status:       tvStatus,
		PosterURL:    posterURL,
		BackdropURL:  backdropURL,
		VoteAverage:  voteAvg,
		Overview:     overview,
		OriginalLang: origLang,
		Episodes:     make([]ScheduleEpisodeItem, 0),
	}
	today := time.Now().Format("2006-01-02")
	for _, g := range grp.Groups {
		if g.Order != seasonOrder && len(grp.Groups) > 1 {
			continue
		}
		type indexedEp struct {
			idx           int
			order         int
			episodeNumber int
			name          string
			airDate       string
		}
		sorted := make([]indexedEp, len(g.Episodes))
		for i, ep := range g.Episodes {
			sorted[i] = indexedEp{
				idx:           i,
				order:         ep.Order,
				episodeNumber: ep.EpisodeNumber,
				name:          ep.Name,
				airDate:       ep.AirDate,
			}
		}
		sort.SliceStable(sorted, func(i, j int) bool {
			if sorted[i].order != sorted[j].order {
				return sorted[i].order < sorted[j].order
			}
			if sorted[i].episodeNumber != sorted[j].episodeNumber {
				return sorted[i].episodeNumber < sorted[j].episodeNumber
			}
			return sorted[i].idx < sorted[j].idx
		})
		seen := make(map[int]bool, len(sorted))
		for i, ep := range sorted {
			epNum := ep.order + 1
			if epNum <= 0 {
				epNum = ep.episodeNumber
			}
			if epNum <= 0 || seen[epNum] {
				epNum = i + 1
				for seen[epNum] {
					epNum++
				}
			}
			seen[epNum] = true
			info.Episodes = append(info.Episodes, ScheduleEpisodeItem{
				Season:  seasonOrder,
				Episode: epNum,
				Title:   ep.name,
				AirDate: ep.airDate,
			})
			if info.NextAirDate == "" && ep.airDate != "" && ep.airDate >= today {
				info.NextAirDate = ep.airDate
				info.NextSeason = seasonOrder
				info.NextEpisode = epNum
			}
		}
	}
	info.TotalEpisodes = len(info.Episodes)
	return info, nil
}

// FetchTMDBShowSchedule retrieves TV status and season episode air dates with a short schedule cache
// (6h for ongoing shows, 24h for ended/canceled shows) so airing updates aren't pinned by 30-day metadata TTLs.
func FetchTMDBShowSchedule(ctx context.Context, db *store.DB, apiKey, lang, proxyURL string, tmdbID, seasonNum int) (ShowScheduleInfo, error) {
	if strings.TrimSpace(apiKey) == "" || tmdbID <= 0 {
		return ShowScheduleInfo{}, fmt.Errorf("missing TMDB key or id")
	}
	if seasonNum < 0 {
		seasonNum = 1
	}
	if lang == "" {
		lang = "zh-CN"
	}
	schedKey := fmt.Sprintf("schedule:tmdb:%d:s%d:%s%s", tmdbID, seasonNum, strings.ToLower(lang), metaBaseCacheSuffix(ctx))
	if cached, ok := db.GetMetadataCache(schedKey); ok {
		var info ShowScheduleInfo
		if json.Unmarshal([]byte(cached), &info) == nil {
			return info, nil
		}
	}
	var tvBrief struct {
		Status       string  `json:"status"`
		Overview     string  `json:"overview"`
		PosterPath   string  `json:"poster_path"`
		BackdropPath string  `json:"backdrop_path"`
		VoteAverage  float64 `json:"vote_average"`
		OriginalLang string  `json:"original_language"`
	}
	if err := tmdbFetchCachedJSON(ctx, db, apiKey, proxyURL, fmt.Sprintf("/tv/%d", tmdbID), map[string]string{"language": lang}, &tvBrief, 6*time.Hour); err != nil {
		return ShowScheduleInfo{}, err
	}
	sm, err := fetchTMDBSeasonRaw(ctx, apiKey, lang, proxyURL, "balanced", tmdbID, seasonNum)
	if err != nil {
		return ShowScheduleInfo{}, err
	}
	imgRoot := effectiveTMDBImgBase(ctx)
	posterURL := ""
	if tvBrief.PosterPath != "" {
		posterURL = imgRoot + "/" + tmdbImageSize("poster", "balanced") + tvBrief.PosterPath
	}
	if sm.PosterURL != "" {
		posterURL = sm.PosterURL
	}
	backdropURL := ""
	if tvBrief.BackdropPath != "" {
		backdropURL = imgRoot + "/" + tmdbImageSize("backdrop", "balanced") + tvBrief.BackdropPath
	}
	info := ShowScheduleInfo{
		Status:        tvBrief.Status,
		TotalEpisodes: len(sm.Episodes),
		PosterURL:     posterURL,
		BackdropURL:   backdropURL,
		VoteAverage:   tvBrief.VoteAverage,
		Overview:      tvBrief.Overview,
		OriginalLang:  tvBrief.OriginalLang,
		Episodes:      make([]ScheduleEpisodeItem, 0, len(sm.Episodes)),
	}
	epNums := make([]int, 0, len(sm.Episodes))
	for n := range sm.Episodes {
		epNums = append(epNums, n)
	}
	sort.Ints(epNums)
	today := time.Now().Format("2006-01-02")
	for _, n := range epNums {
		ep := sm.Episodes[n]
		info.Episodes = append(info.Episodes, ScheduleEpisodeItem{
			Season:  seasonNum,
			Episode: ep.Episode,
			Title:   ep.Title,
			AirDate: ep.Aired,
		})
		if info.NextAirDate == "" && ep.Aired != "" && ep.Aired >= today {
			info.NextAirDate = ep.Aired
			info.NextSeason = seasonNum
			info.NextEpisode = ep.Episode
		}
	}
	ttl := 6 * time.Hour
	lowStatus := strings.ToLower(strings.TrimSpace(tvBrief.Status))
	if lowStatus == "ended" || lowStatus == "canceled" || lowStatus == "cancelled" {
		ttl = 24 * time.Hour
	}
	if raw, merr := json.Marshal(info); merr == nil {
		_ = db.SetMetadataCache(schedKey, "tmdb", string(raw), ttl)
	}
	return info, nil
}

// FetchBangumiShowSchedule retrieves anime episode air dates via Bangumi v0 episodes API with a 6h schedule cache.
func FetchBangumiShowSchedule(ctx context.Context, db *store.DB, token, proxyURL string, subjectID int) (ShowScheduleInfo, error) {
	if subjectID <= 0 {
		return ShowScheduleInfo{}, fmt.Errorf("invalid bangumi subject id")
	}
	schedKey := fmt.Sprintf("schedule:bgm:%d", subjectID)
	if cached, ok := db.GetMetadataCache(schedKey); ok {
		var info ShowScheduleInfo
		if json.Unmarshal([]byte(cached), &info) == nil {
			return info, nil
		}
	}
	norm, _, err := fetchBangumiEpisodesRaw(ctx, token, proxyURL, subjectID)
	if err != nil {
		return ShowScheduleInfo{}, err
	}
	info := ShowScheduleInfo{
		Status:        "airing",
		TotalEpisodes: len(norm),
		Episodes:      make([]ScheduleEpisodeItem, 0, len(norm)),
	}
	epNums := make([]int, 0, len(norm))
	for n := range norm {
		epNums = append(epNums, n)
	}
	sort.Ints(epNums)
	today := time.Now().Format("2006-01-02")
	for _, n := range epNums {
		ep := norm[n]
		info.Episodes = append(info.Episodes, ScheduleEpisodeItem{
			Season:  ep.Season,
			Episode: ep.Episode,
			Title:   ep.Title,
			AirDate: ep.Aired,
		})
		if info.NextAirDate == "" && ep.Aired != "" && ep.Aired >= today {
			info.NextAirDate = ep.Aired
			info.NextSeason = ep.Season
			info.NextEpisode = ep.Episode
		}
	}
	if raw, merr := json.Marshal(info); merr == nil {
		_ = db.SetMetadataCache(schedKey, "bangumi", string(raw), 6*time.Hour)
	}
	return info, nil
}
