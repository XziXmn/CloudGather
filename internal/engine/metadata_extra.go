package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

var (
	reNFOTmdbID = regexp.MustCompile(`(?i)<tmdbid>\s*(\d+)\s*</tmdbid>`)
	reNFOUnique = regexp.MustCompile(`(?i)<uniqueid[^>]*type\s*=\s*["']tmdb["'][^>]*>\s*(\d+)\s*</uniqueid>`)
	reNFOTitle  = regexp.MustCompile(`(?is)(<title>)(.*?)(</title>)`)
	reNFOOrig   = regexp.MustCompile(`(?is)<originaltitle>(.*?)</originaltitle>`)
	reNFOYear   = regexp.MustCompile(`(?is)<year>\s*(\d{4})\s*</year>`)
	reNFOPlot   = regexp.MustCompile(`(?is)(<plot>)(.*?)(</plot>)`)
	reNFORootTV = regexp.MustCompile(`(?i)<(tvshow|episodedetails)\b`)
)

func containsHan(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

func escapeXMLText(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	return r.Replace(s)
}

func fetchTMDBByID(ctx context.Context, apiKey, lang, proxyURL, mediaType string, tmdbID int) (MediaIdentifyResult, error) {
	if strings.TrimSpace(apiKey) == "" || tmdbID <= 0 {
		return MediaIdentifyResult{}, fmt.Errorf("missing TMDB key or id")
	}
	if lang == "" {
		lang = "zh-CN"
	}
	ep := "movie"
	if mediaType == "tv" {
		ep = "tv"
	}
	u := fmt.Sprintf("https://api.themoviedb.org/3/%s/%d?api_key=%s&language=%s",
		ep, tmdbID, url.QueryEscape(apiKey), url.QueryEscape(lang))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return MediaIdentifyResult{}, err
	}
	resp, err := metadataHTTPClient(proxyURL).Do(req)
	if err != nil {
		return MediaIdentifyResult{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return MediaIdentifyResult{}, fmt.Errorf("TMDB 请求失败（HTTP %d）", resp.StatusCode)
	}
	var payload struct {
		ID            int     `json:"id"`
		Title         string  `json:"title"`
		Name          string  `json:"name"`
		OriginalTitle string  `json:"original_title"`
		OriginalName  string  `json:"original_name"`
		ReleaseDate   string  `json:"release_date"`
		FirstAirDate  string  `json:"first_air_date"`
		VoteAverage   float64 `json:"vote_average"`
		Overview      string  `json:"overview"`
		PosterPath    string  `json:"poster_path"`
		BackdropPath  string  `json:"backdrop_path"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&payload); err != nil {
		return MediaIdentifyResult{}, err
	}
	title := payload.Title
	if title == "" {
		title = payload.Name
	}
	orig := payload.OriginalTitle
	if orig == "" {
		orig = payload.OriginalName
	}
	date := payload.ReleaseDate
	if date == "" {
		date = payload.FirstAirDate
	}
	year := ""
	if len(date) >= 4 {
		year = date[:4]
	}
	res := MediaIdentifyResult{
		Provider:      "tmdb",
		TMDBID:        payload.ID,
		MediaType:     ep,
		Title:         title,
		OriginalTitle: orig,
		Year:          year,
		Rating:        fmt.Sprintf("%.1f", payload.VoteAverage),
		Overview:      payload.Overview,
	}
	if payload.PosterPath != "" {
		res.PosterURL = "https://image.tmdb.org/t/p/w500" + payload.PosterPath
	}
	if payload.BackdropPath != "" {
		res.BackdropURL = "https://image.tmdb.org/t/p/w1280" + payload.BackdropPath
	}
	return res, nil
}

// LocalizeNFOContent replaces <title> and/or <plot> in raw XML while preserving all other tags & formatting.
func LocalizeNFOContent(xmlBytes []byte, zhTitle, zhPlot string, translateTitle, translatePlot bool) ([]byte, bool) {
	out := string(xmlBytes)
	changed := false
	if translateTitle && strings.TrimSpace(zhTitle) != "" {
		next := reNFOTitle.ReplaceAllString(out, "${1}"+escapeXMLText(zhTitle)+"${3}")
		if next != out {
			out = next
			changed = true
		}
	}
	if translatePlot && strings.TrimSpace(zhPlot) != "" {
		next := reNFOPlot.ReplaceAllString(out, "${1}"+escapeXMLText(zhPlot)+"${3}")
		if next != out {
			out = next
			changed = true
		}
	}
	return []byte(out), changed
}

// RunMetadataComplete scans targetRoot and fills ONLY missing .nfo / poster / fanart files (never overwrites).
func RunMetadataComplete(
	ctx context.Context,
	dstDrv storage.Driver,
	targetRoot string,
	sys store.SystemSettings,
	cfg map[string]any,
	lookupFn func(ctx context.Context, mediaType, title, year string) (MediaIdentifyResult, bool),
) (filled, skipped, failed int) {
	source := cfgStr(cfg, "source", "tmdb")
	lang := cfgStr(cfg, "lang", sys.TmdbLang)
	if lang == "" {
		lang = "zh-CN"
	}
	fillNfo := cfgBool(cfg, "fillNfo", true)
	fillPoster := cfgBool(cfg, "fillPoster", true)
	fillFanart := cfgBool(cfg, "fillFanart", false)
	if !fillNfo && !fillPoster && !fillFanart {
		return 0, 0, 0
	}
	files, err := walkStorage(ctx, dstDrv, targetRoot)
	if err != nil {
		return 0, 0, 1
	}
	for _, f := range files {
		if ctx.Err() != nil {
			break
		}
		if f.IsDir {
			continue
		}
		ext := strings.ToLower(filepath.Ext(f.Name))
		if f.Kind != "video" && ext != ".strm" {
			continue
		}
		stemRel := strings.TrimSuffix(f.Path, filepath.Ext(f.Name))
		nfoPath := stemRel + ".nfo"
		posterPath := stemRel + "-poster.jpg"
		fanartPath := stemRel + "-fanart.jpg"

		needNfo := false
		if fillNfo {
			if _, err := dstDrv.Stat(ctx, nfoPath); err != nil {
				needNfo = true
			}
		}
		needPoster := false
		if fillPoster {
			if _, err := dstDrv.Stat(ctx, posterPath); err != nil {
				needPoster = true
			}
		}
		needFanart := false
		if fillFanart {
			if _, err := dstDrv.Stat(ctx, fanartPath); err != nil {
				needFanart = true
			}
		}
		if !needNfo && !needPoster && !needFanart {
			skipped++
			continue
		}

		title, year, season, ep, _ := ParseMediaInfo(f.Name)
		mediaType := "movie"
		if ep > 0 {
			mediaType = "tv"
		}
		meta := MediaIdentifyResult{Title: title, Year: year, MediaType: mediaType}
		if lookupFn != nil {
			if m, ok := lookupFn(ctx, mediaType, title, year); ok {
				meta = m
			}
		} else if source == "tmdb" && sys.TmdbAPIKey != "" {
			if res, err := IdentifyTMDB(ctx, sys.TmdbAPIKey, lang, sys.ProxyURL, mediaType, title, year); err == nil && len(res) > 0 {
				meta = res[0]
			}
		} else if source == "bangumi" {
			if res, err := IdentifyBangumi(ctx, sys.BangumiToken, sys.ProxyURL, title); err == nil && len(res) > 0 {
				meta = res[0]
			}
		}

		didFill := false
		if needNfo {
			nfo := FormatStandardNFO(meta, season, ep)
			if _, werr := dstDrv.WriteStream(ctx, nfoPath, int64(len(nfo)), strings.NewReader(nfo), false); werr != nil {
				failed++
			} else {
				didFill = true
			}
		}
		if needPoster && meta.PosterURL != "" {
			if img, derr := DownloadPosterImage(ctx, meta.PosterURL, sys.ProxyURL); derr == nil && len(img) > 0 {
				if _, werr := dstDrv.WriteStream(ctx, posterPath, int64(len(img)), bytes.NewReader(img), false); werr != nil {
					failed++
				} else {
					didFill = true
				}
			}
		}
		if needFanart && meta.BackdropURL != "" {
			if img, derr := DownloadPosterImage(ctx, meta.BackdropURL, sys.ProxyURL); derr == nil && len(img) > 0 {
				if _, werr := dstDrv.WriteStream(ctx, fanartPath, int64(len(img)), bytes.NewReader(img), false); werr != nil {
					failed++
				} else {
					didFill = true
				}
			}
		}
		if didFill {
			filled++
		} else {
			skipped++
		}
	}
	return filled, skipped, failed
}

// RunMetadataZh scans .nfo files under targetRoot and translates non-Chinese titles/plots to Chinese.
func RunMetadataZh(
	ctx context.Context,
	dstDrv storage.Driver,
	targetRoot string,
	sys store.SystemSettings,
	cfg map[string]any,
	lookupFn func(ctx context.Context, mediaType string, tmdbID int, query, year string) (MediaIdentifyResult, bool),
) (updated, skipped, failed int) {
	lang := cfgStr(cfg, "lang", sys.TmdbLang)
	if lang == "" {
		lang = "zh-CN"
	}
	translateTitle := cfgBool(cfg, "translateTitle", true)
	translatePlot := cfgBool(cfg, "translatePlot", true)
	onlyNonChinese := cfgBool(cfg, "onlyNonChinese", true)
	if !translateTitle && !translatePlot {
		return 0, 0, 0
	}
	files, err := walkStorage(ctx, dstDrv, targetRoot)
	if err != nil {
		return 0, 0, 1
	}
	for _, f := range files {
		if ctx.Err() != nil {
			break
		}
		if f.IsDir || !strings.EqualFold(filepath.Ext(f.Name), ".nfo") {
			continue
		}
		rc, _, err := dstDrv.OpenRead(ctx, f.Path)
		if err != nil {
			failed++
			continue
		}
		raw, rerr := io.ReadAll(io.LimitReader(rc, 2<<20))
		_ = rc.Close()
		if rerr != nil || len(raw) == 0 {
			failed++
			continue
		}
		text := string(raw)
		curTitle := ""
		if m := reNFOTitle.FindStringSubmatch(text); len(m) >= 3 {
			curTitle = strings.TrimSpace(m[2])
		}
		curPlot := ""
		if m := reNFOPlot.FindStringSubmatch(text); len(m) >= 3 {
			curPlot = strings.TrimSpace(m[2])
		}
		if onlyNonChinese {
			titleOK := !translateTitle || curTitle == "" || containsHan(curTitle)
			plotOK := !translatePlot || curPlot == "" || containsHan(curPlot)
			if titleOK && plotOK {
				skipped++
				continue
			}
		}

		mediaType := "movie"
		if reNFORootTV.MatchString(text) {
			mediaType = "tv"
		}
		tmdbID := 0
		if m := reNFOTmdbID.FindStringSubmatch(text); len(m) >= 2 {
			tmdbID, _ = strconv.Atoi(m[1])
		} else if m := reNFOUnique.FindStringSubmatch(text); len(m) >= 2 {
			tmdbID, _ = strconv.Atoi(m[1])
		}
		query := curTitle
		if m := reNFOOrig.FindStringSubmatch(text); len(m) >= 2 && strings.TrimSpace(m[1]) != "" {
			query = strings.TrimSpace(m[1])
		}
		year := ""
		if m := reNFOYear.FindStringSubmatch(text); len(m) >= 2 {
			year = m[1]
		}

		var zhMeta MediaIdentifyResult
		var ok bool
		if lookupFn != nil {
			zhMeta, ok = lookupFn(ctx, mediaType, tmdbID, query, year)
		} else if sys.TmdbAPIKey != "" {
			if tmdbID > 0 {
				if m, ferr := fetchTMDBByID(ctx, sys.TmdbAPIKey, lang, sys.ProxyURL, mediaType, tmdbID); ferr == nil {
					zhMeta, ok = m, true
				}
			}
			if !ok && query != "" {
				if res, serr := IdentifyTMDB(ctx, sys.TmdbAPIKey, lang, sys.ProxyURL, mediaType, query, year); serr == nil && len(res) > 0 {
					zhMeta, ok = res[0], true
				}
			}
		}
		if !ok {
			skipped++
			continue
		}
		outBytes, changed := LocalizeNFOContent(raw, zhMeta.Title, zhMeta.Overview, translateTitle, translatePlot)
		if !changed {
			skipped++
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
