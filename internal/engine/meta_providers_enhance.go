package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

// LocalEpisodeGroupFile defines the JSON format stored as episodegroup.json in a TV show folder.
type LocalEpisodeGroupFile struct {
	GroupID string                 `json:"groupId"`
	Name    string                 `json:"name,omitempty"`
	Seasons map[int]RichSeasonMeta `json:"seasons"`
}

// finalizeRichMeta applies post-processing (simplified Chinese, collection cleanup,
// overview language blocking, pinyin sort title, actor cleaning/filtering/Chinese alias enhancement).
func finalizeRichMeta(
	ctx context.Context,
	db *store.DB,
	apiKey, proxyURL, lang string,
	meta *RichMediaMeta,
	opts MetaRuntimeOptions,
	maxActors int,
) {
	if meta == nil {
		return
	}
	wantSimp := opts.ConvertToSimplified &&
		(strings.HasPrefix(strings.ToLower(lang), "zh-cn") ||
			strings.HasPrefix(strings.ToLower(lang), "zh-sg") ||
			strings.EqualFold(lang, "zh") ||
			lang == "")
	if wantSimp {
		meta.Title = ConvertTraditionalToSimplified(meta.Title)
		meta.Plot = ConvertTraditionalToSimplified(meta.Plot)
		meta.Tagline = ConvertTraditionalToSimplified(meta.Tagline)
		meta.SetName = ConvertTraditionalToSimplified(meta.SetName)
		for sn, name := range meta.NamedSeasons {
			meta.NamedSeasons[sn] = ConvertTraditionalToSimplified(name)
		}
	}
	if opts.CleanCollectionSuffix && meta.SetName != "" {
		meta.SetName = RemoveDefaultCollectionSuffix(meta.SetName)
	}
	if opts.BlockNonFallbackOverview && !IsOverviewAllowedByFallback(meta.Plot, opts.FallbackLanguages) {
		meta.Plot = ""
	}
	if opts.PinyinSortTitle {
		if st := BuildPinyinSortTitle(meta.Title); st != "" {
			meta.SortTitle = st
		}
	}
	meta.Actors = EnrichActorsList(ctx, db, apiKey, proxyURL, meta.Actors, opts, maxActors)
}

// FetchTMDBPersonChineseName fetches /3/person/{id} also_known_as to find a Chinese display name.
func FetchTMDBPersonChineseName(
	ctx context.Context,
	db *store.DB,
	apiKey, proxyURL string,
	personID int,
	origName string,
	toSimplified bool,
) string {
	origClean := CleanPersonName(origName)
	if personID <= 0 || strings.TrimSpace(apiKey) == "" || IsChineseText(origClean) {
		return origClean
	}
	cacheKey := fmt.Sprintf("tmdb:person_aka:%d%s", personID, metaBaseCacheSuffix(ctx))
	var aliases []string
	hitCache := false
	if db != nil {
		if cached, ok := db.GetMetadataCache(cacheKey); ok {
			if json.Unmarshal([]byte(cached), &aliases) == nil {
				hitCache = true
			}
		}
	}
	if !hitCache {
		if err := tmdbLimiter.wait(ctx); err != nil {
			return origClean
		}
		u := fmt.Sprintf("%s/3/person/%d?api_key=%s", effectiveTMDBAPIBase(ctx), personID, url.QueryEscape(apiKey))
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return origClean
		}
		resp, err := doMetadataHTTPWithRetry(ctx, metadataHTTPClient(proxyURL), req)
		if err != nil {
			return origClean
		}
		defer drainAndClose(resp.Body)
		if resp.StatusCode >= 400 {
			return origClean
		}
		var payload struct {
			AlsoKnownAs []string `json:"also_known_as"`
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil {
			return origClean
		}
		aliases = payload.AlsoKnownAs
		if db != nil {
			if raw, err := json.Marshal(aliases); err == nil {
				_ = db.SetMetadataCache(cacheKey, "tmdb", string(raw), 30*24*time.Hour)
			}
		}
	}
	for _, aka := range aliases {
		a := strings.TrimSpace(aka)
		if !IsChineseText(a) {
			continue
		}
		if toSimplified {
			a = ConvertTraditionalToSimplified(a)
		}
		return CleanPersonName(a)
	}
	return origClean
}

// EnrichActorsList cleans CJK names, optionally hides actors without avatars, truncates to maxActors,
// and optionally fills Chinese names via TMDB also_known_as (capped at 15 remote lookups per media).
func EnrichActorsList(
	ctx context.Context,
	db *store.DB,
	apiKey, proxyURL string,
	actors []RichActor,
	opts MetaRuntimeOptions,
	maxActors int,
) []RichActor {
	if maxActors == 0 || len(actors) == 0 {
		return nil
	}
	out := make([]RichActor, 0, len(actors))
	for _, a := range actors {
		if opts.HideNoImageActors && strings.TrimSpace(a.Thumb) == "" {
			continue
		}
		a.Name = CleanPersonName(a.Name)
		out = append(out, a)
	}
	if maxActors > 0 && len(out) > maxActors {
		out = out[:maxActors]
	}
	if !opts.EnhancePerson || strings.TrimSpace(apiKey) == "" || len(out) == 0 {
		return out
	}
	type idxJob struct {
		idx int
		id  int
		nm  string
	}
	var jobs []idxJob
	for i, a := range out {
		if a.TMDBID > 0 && !IsChineseText(a.Name) {
			jobs = append(jobs, idxJob{idx: i, id: a.TMDBID, nm: a.Name})
			if len(jobs) >= 15 {
				break
			}
		}
	}
	if len(jobs) == 0 {
		return out
	}
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	var mu sync.Mutex
	for _, j := range jobs {
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		go func(job idxJob) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			zhName := FetchTMDBPersonChineseName(ctx, db, apiKey, proxyURL, job.id, job.nm, opts.ConvertToSimplified)
			if zhName != "" && zhName != job.nm {
				mu.Lock()
				out[job.idx].Name = zhName
				mu.Unlock()
			}
		}(j)
	}
	wg.Wait()
	return out
}

// MergeSeriesSeasonActors interleaves actors across seasons and series base list position-by-position, deduplicating by cleaned name.
func MergeSeriesSeasonActors(seriesActors []RichActor, seasonActorsLists [][]RichActor) []RichActor {
	allLists := make([][]RichActor, 0, len(seasonActorsLists)+1)
	maxLen := len(seriesActors)
	for _, sl := range seasonActorsLists {
		if len(sl) > 0 {
			allLists = append(allLists, sl)
			if len(sl) > maxLen {
				maxLen = len(sl)
			}
		}
	}
	allLists = append(allLists, seriesActors)
	if maxLen == 0 {
		return nil
	}
	seen := make(map[string]bool)
	var combined []RichActor
	for i := 0; i < maxLen; i++ {
		for _, list := range allLists {
			if i >= len(list) {
				continue
			}
			a := list[i]
			a.Name = CleanPersonName(a.Name)
			key := strings.ToLower(a.Name)
			if key == "" || seen[key] {
				continue
			}
			seen[key] = true
			combined = append(combined, a)
		}
	}
	return combined
}

// FetchTMDBEpisodeGroupDetail pulls /3/tv/episode_group/{id} and maps groups into season/episode metadata.
func FetchTMDBEpisodeGroupDetail(
	ctx context.Context,
	db *store.DB,
	apiKey, lang, proxyURL, imgQuality string,
	showID int,
	groupID string,
) (LocalEpisodeGroupFile, error) {
	gid := strings.TrimSpace(groupID)
	if strings.TrimSpace(apiKey) == "" || gid == "" {
		return LocalEpisodeGroupFile{}, fmt.Errorf("missing TMDB key or episode group id")
	}
	var grp struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Groups []struct {
			Order    int    `json:"order"`
			Name     string `json:"name"`
			Episodes []struct {
				ID            int     `json:"id"`
				Order         int     `json:"order"`
				EpisodeNumber int     `json:"episode_number"`
				SeasonNumber  int     `json:"season_number"`
				Name          string  `json:"name"`
				Overview      string  `json:"overview"`
				AirDate       string  `json:"air_date"`
				Runtime       int     `json:"runtime"`
				VoteAverage   float64 `json:"vote_average"`
				VoteCount     int     `json:"vote_count"`
				StillPath     string  `json:"still_path"`
			} `json:"episodes"`
		} `json:"groups"`
	}
	apiPath := fmt.Sprintf("/tv/episode_group/%s", url.PathEscape(gid))
	if err := tmdbFetchCachedJSON(ctx, db, apiKey, proxyURL, apiPath, map[string]string{"language": lang}, &grp, 24*time.Hour); err != nil {
		return LocalEpisodeGroupFile{}, err
	}
	opts := MetaRuntimeFromCtx(ctx)
	imgRoot := effectiveTMDBImgBase(ctx)
	out := LocalEpisodeGroupFile{
		GroupID: gid,
		Name:    grp.Name,
		Seasons: make(map[int]RichSeasonMeta, len(grp.Groups)),
	}
	wantSimp := opts.ConvertToSimplified &&
		(strings.HasPrefix(strings.ToLower(lang), "zh-cn") ||
			strings.HasPrefix(strings.ToLower(lang), "zh-sg") ||
			strings.EqualFold(lang, "zh") ||
			lang == "")
	for _, g := range grp.Groups {
		sn := g.Order
		if sn <= 0 {
			continue
		}
		sm, exists := out.Seasons[sn]
		if !exists {
			sTitle := g.Name
			if wantSimp {
				sTitle = ConvertTraditionalToSimplified(sTitle)
			}
			sm = RichSeasonMeta{
				SeasonNumber: sn,
				Title:        sTitle,
				Episodes:     make(map[int]RichEpisodeMeta, len(g.Episodes)),
			}
		} else if sm.Episodes == nil {
			sm.Episodes = make(map[int]RichEpisodeMeta, len(g.Episodes))
		}
		for _, ep := range g.Episodes {
			epNum := ep.Order + 1
			if epNum <= 0 {
				continue
			}
			if _, dup := sm.Episodes[epNum]; dup {
				continue
			}
			title := ep.Name
			plot := ep.Overview
			if opts.CleanEpisodeName {
				title = CleanEpisodeName(title)
			}
			if wantSimp {
				title = ConvertTraditionalToSimplified(title)
				plot = ConvertTraditionalToSimplified(plot)
			}
			if opts.BlockNonFallbackOverview && !IsOverviewAllowedByFallback(plot, opts.FallbackLanguages) {
				plot = ""
			}
			year := ""
			if len(ep.AirDate) >= 4 {
				year = ep.AirDate[:4]
			}
			em := RichEpisodeMeta{
				EpisodeTMDBID: ep.ID,
				ShowTMDBID:    showID,
				Season:        sn,
				Episode:       epNum,
				Title:         title,
				Plot:          plot,
				Aired:         ep.AirDate,
				Year:          year,
				Runtime:       ep.Runtime,
				Votes:         ep.VoteCount,
			}
			if ep.VoteAverage > 0 {
				em.Rating = fmt.Sprintf("%.1f", ep.VoteAverage)
			}
			if ep.StillPath != "" {
				em.StillURL = imgRoot + "/" + tmdbImageSize("still", imgQuality) + ep.StillPath
			}
			sm.Episodes[epNum] = em
		}
		out.Seasons[sn] = sm
	}
	return out, nil
}

// applyDoubanMetaFallback enriches missing Chinese title/overview/doubanId from Douban (with negative cache).
func applyDoubanMetaFallback(
	ctx context.Context,
	db *store.DB,
	proxyURL string,
	mediaType, query, year string,
	m *RichMediaMeta,
	toSimplified bool,
) {
	if m == nil {
		return
	}
	needTitle := !IsChineseText(m.Title) || NeedsChineseLocalization(m.Title)
	needPlot := !IsUsefulPlot(m.Plot) || NeedsChineseLocalization(m.Plot)
	if !needTitle && !needPlot {
		return
	}
	q := strings.TrimSpace(query)
	if q == "" {
		q = strings.TrimSpace(m.Title)
	}
	if q == "" {
		return
	}
	negKey := fmt.Sprintf("neg:douban_fb:%s:%s:%s", mediaType, normalizeCompareTitle(q), strings.TrimSpace(year))
	if isNegCacheHit(db, negKey) {
		return
	}
	res, err := IdentifyDouban(ctx, proxyURL, mediaType, q, year)
	if err != nil {
		return
	}
	best, ok := SelectBestCandidate(res, q, m.OriginalTitle, year)
	if !ok && len(res) > 0 && year != "" {
		best, ok = SelectBestCandidate(res, q, m.OriginalTitle, "")
	}
	if !ok || strings.TrimSpace(best.DoubanID) == "" {
		setNegCache(db, negKey, "douban", 24*time.Hour)
		return
	}
	detail, derr := FetchDoubanDetail(ctx, db, proxyURL, best.DoubanID, mediaType)
	if derr != nil {
		return
	}
	if needTitle && IsChineseText(detail.Title) {
		t := detail.Title
		if toSimplified {
			t = ConvertTraditionalToSimplified(t)
		}
		m.Title = t
	}
	if needPlot && IsUsefulPlot(detail.Overview) {
		p := detail.Overview
		if toSimplified {
			p = ConvertTraditionalToSimplified(p)
		}
		m.Plot = p
	}
}
