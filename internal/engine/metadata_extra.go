package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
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
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

var maxMetadataRetryAfter = 60 * time.Second

func parseRetryAfterHeader(raw string, now time.Time) (time.Duration, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false
	}
	if secs, err := strconv.Atoi(s); err == nil && secs >= 0 {
		d := time.Duration(secs) * time.Second
		if d > maxMetadataRetryAfter {
			d = maxMetadataRetryAfter
		}
		return d, true
	}
	if when, err := http.ParseTime(s); err == nil {
		d := when.Sub(now)
		if d < 0 {
			d = 0
		}
		if d > maxMetadataRetryAfter {
			d = maxMetadataRetryAfter
		}
		return d, true
	}
	return 0, false
}

func pauseLimiterForHost(host string, wait time.Duration) {
	if wait <= 0 {
		return
	}
	lh := strings.ToLower(strings.TrimSpace(host))
	switch {
	case strings.Contains(lh, "themoviedb.org") || strings.Contains(lh, "tmdb"):
		tmdbLimiter.PauseFor(wait)
	case strings.Contains(lh, "bgm.tv") || strings.Contains(lh, "bangumi"):
		bgmLimiter.PauseFor(wait)
	case strings.Contains(lh, "fanart.tv"):
		fanartLimiter.PauseFor(wait)
	}
}

func doMetadataHTTPWithRetry(ctx context.Context, client *http.Client, req *http.Request) (*http.Response, error) {
	backoffs := []time.Duration{500 * time.Millisecond, 1500 * time.Millisecond, 3 * time.Second}
	var lastResp *http.Response
	var lastErr error
	for attempt := 0; attempt <= len(backoffs); attempt++ {
		if attempt > 0 {
			wait := backoffs[attempt-1]
			if lastResp != nil {
				if raWait, ok := parseRetryAfterHeader(lastResp.Header.Get("Retry-After"), time.Now()); ok {
					wait = raWait
				}
				if lastResp.StatusCode == http.StatusTooManyRequests && req.URL != nil {
					pauseLimiterForHost(req.URL.Host, wait)
				}
				_, _ = io.Copy(io.Discard, io.LimitReader(lastResp.Body, 4096))
				_ = lastResp.Body.Close()
				lastResp = nil
			}
			if wait > 0 {
				timer := time.NewTimer(wait)
				select {
				case <-ctx.Done():
					timer.Stop()
					return nil, ctx.Err()
				case <-timer.C:
				}
			}
		}
		cloned := req.Clone(ctx)
		if attempt > 0 && req.GetBody != nil {
			if nb, gerr := req.GetBody(); gerr == nil {
				cloned.Body = nb
			}
		}
		resp, err := client.Do(cloned)
		if err != nil {
			lastErr = err
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if attempt < len(backoffs) {
				continue
			}
			return nil, fmt.Errorf("%s", SanitizeErrForLog(err))
		}
		if (resp.StatusCode == http.StatusTooManyRequests ||
			resp.StatusCode == http.StatusBadGateway ||
			resp.StatusCode == http.StatusServiceUnavailable ||
			resp.StatusCode == http.StatusGatewayTimeout) && attempt < len(backoffs) {
			lastResp = resp
			continue
		}
		return resp, nil
	}
	if lastResp != nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(lastResp.Body, 4096))
		_ = lastResp.Body.Close()
	}
	if lastErr != nil {
		return nil, fmt.Errorf("%s", SanitizeErrForLog(lastErr))
	}
	return nil, fmt.Errorf("TMDB 请求重试耗尽")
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
	u := fmt.Sprintf("%s/3/%s/%d?api_key=%s&language=%s",
		effectiveTMDBAPIBase(ctx), ep, tmdbID, url.QueryEscape(apiKey), url.QueryEscape(lang))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return MediaIdentifyResult{}, fmt.Errorf("%s", SanitizeErrForLog(err))
	}
	resp, err := doMetadataHTTPWithRetry(ctx, metadataHTTPClient(proxyURL), req)
	if err != nil {
		return MediaIdentifyResult{}, fmt.Errorf("%s", SanitizeErrForLog(err))
	}
	defer drainAndClose(resp.Body)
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
	imgRoot := effectiveTMDBImgBase(ctx)
	if payload.PosterPath != "" {
		res.PosterURL = imgRoot + "/w500" + payload.PosterPath
	}
	if payload.BackdropPath != "" {
		res.BackdropURL = imgRoot + "/w1280" + payload.BackdropPath
	}
	return res, nil
}

func fetchTMDBEpisodeByID(ctx context.Context, apiKey, lang, proxyURL string, showID, season, episode int) (MediaIdentifyResult, error) {
	if strings.TrimSpace(apiKey) == "" || showID <= 0 || season < 0 || episode <= 0 {
		return MediaIdentifyResult{}, fmt.Errorf("missing TMDB episode params")
	}
	if lang == "" {
		lang = "zh-CN"
	}
	u := fmt.Sprintf("%s/3/tv/%d/season/%d/episode/%d?api_key=%s&language=%s",
		effectiveTMDBAPIBase(ctx), showID, season, episode, url.QueryEscape(apiKey), url.QueryEscape(lang))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return MediaIdentifyResult{}, fmt.Errorf("%s", SanitizeErrForLog(err))
	}
	resp, err := doMetadataHTTPWithRetry(ctx, metadataHTTPClient(proxyURL), req)
	if err != nil {
		return MediaIdentifyResult{}, fmt.Errorf("%s", SanitizeErrForLog(err))
	}
	defer drainAndClose(resp.Body)
	if resp.StatusCode >= 400 {
		return MediaIdentifyResult{}, fmt.Errorf("TMDB 单集请求失败（HTTP %d）", resp.StatusCode)
	}
	var payload struct {
		ID       int    `json:"id"`
		Name     string `json:"name"`
		Overview string `json:"overview"`
		AirDate  string `json:"air_date"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil {
		return MediaIdentifyResult{}, err
	}
	year := ""
	if len(payload.AirDate) >= 4 {
		year = payload.AirDate[:4]
	}
	return MediaIdentifyResult{
		Provider:  "tmdb",
		TMDBID:    showID,
		MediaType: "tv",
		Title:     payload.Name,
		Year:      year,
		Overview:  payload.Overview,
	}, nil
}

type parsedNFO struct {
	RootTag       string
	Title         string
	OriginalTitle string
	Plot          string
	Year          string
	TMDBID        int
	Season        int
	HasSeason     bool
	Episode       int
}

// parseNFODirectFields reads only direct child elements of the XML root (depth == 2),
// safely ignoring BOM, comments, nested <actor><tmdbid>, and decoding CDATA/entities.
func parseNFODirectFields(raw []byte) parsedNFO {
	var out parsedNFO
	trimmed := bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	dec := xml.NewDecoder(bytes.NewReader(trimmed))
	dec.Strict = false
	depth := 0
	var curTag string
	var curIsTMDBUnique bool
	var buf strings.Builder
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			name := strings.ToLower(t.Name.Local)
			if depth == 1 && out.RootTag == "" {
				out.RootTag = name
			} else if depth == 2 {
				curTag = name
				curIsTMDBUnique = false
				buf.Reset()
				if name == "uniqueid" {
					for _, a := range t.Attr {
						if strings.EqualFold(a.Name.Local, "type") && strings.EqualFold(strings.TrimSpace(a.Value), "tmdb") {
							curIsTMDBUnique = true
						}
					}
				}
			}
		case xml.CharData:
			if depth == 2 && curTag != "" {
				buf.Write(t)
			}
		case xml.EndElement:
			if depth == 2 && curTag != "" {
				val := strings.TrimSpace(buf.String())
				switch curTag {
				case "title":
					if out.Title == "" {
						out.Title = val
					}
				case "originaltitle":
					if out.OriginalTitle == "" {
						out.OriginalTitle = val
					}
				case "plot":
					if out.Plot == "" {
						out.Plot = val
					}
				case "year":
					if out.Year == "" && len(val) >= 4 {
						out.Year = val[:4]
					}
				case "tmdbid":
					if out.TMDBID == 0 {
						if n, err := strconv.Atoi(val); err == nil && n > 0 {
							out.TMDBID = n
						}
					}
				case "uniqueid":
					if curIsTMDBUnique && out.TMDBID == 0 {
						if n, err := strconv.Atoi(val); err == nil && n > 0 {
							out.TMDBID = n
						}
					}
				case "season":
					if n, err := strconv.Atoi(val); err == nil && n >= 0 {
						out.Season = n
						out.HasSeason = true
					}
				case "episode":
					if n, err := strconv.Atoi(val); err == nil && n > 0 {
						out.Episode = n
					}
				}
				curTag = ""
				curIsTMDBUnique = false
				buf.Reset()
			}
			if depth > 0 {
				depth--
			}
		}
	}
	return out
}

func extractOpenQName(src []byte, startPos, endPos int64) string {
	if startPos < 0 || endPos <= startPos+1 || int(endPos) > len(src) || src[startPos] != '<' {
		return ""
	}
	i := int(startPos) + 1
	for i < int(endPos) {
		ch := src[i]
		if ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n' || ch == '/' || ch == '>' {
			break
		}
		i++
	}
	if i <= int(startPos)+1 {
		return ""
	}
	return string(src[int(startPos)+1 : i])
}

func findLastClosingTagStart(src []byte, from, to int64, qname string) int64 {
	if qname == "" || from < 0 || to > int64(len(src)) || to <= from {
		return -1
	}
	pat := regexp.MustCompile(`(?i)</` + regexp.QuoteMeta(qname) + `\s*>`)
	locs := pat.FindAllIndex(src[from:to], -1)
	if len(locs) == 0 {
		return -1
	}
	return from + int64(locs[len(locs)-1][0])
}

// replaceDirectXMLTag replaces the inner text of direct child element <tag> (depth == 2)
// without regex $ backreference expansion and without touching comments or nested tags.
// Guards against encoding/xml Strict=false synthetic EndElements caused by unclosed HTML tags (e.g. <br>).
func replaceDirectXMLTag(raw []byte, targetTag, newVal string) ([]byte, bool) {
	hasBOM := bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	src := raw
	if hasBOM {
		src = raw[3:]
	}
	dec := xml.NewDecoder(bytes.NewReader(src))
	dec.Strict = false
	depth := 0
	var matchOpenEnd, matchCloseStart int64 = -1, -1
	var targetQName string
	inTarget := false
	for {
		before := dec.InputOffset()
		tok, err := dec.Token()
		after := dec.InputOffset()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			if depth == 2 && strings.EqualFold(t.Name.Local, targetTag) && matchOpenEnd < 0 {
				inQuote := byte(0)
				openEnd := -1
				for i := int(before); i < len(src); i++ {
					ch := src[i]
					if inQuote != 0 {
						if ch == inQuote {
							inQuote = 0
						}
						continue
					}
					if ch == '"' || ch == '\'' {
						inQuote = ch
						continue
					}
					if ch == '>' {
						openEnd = i - int(before)
						break
					}
				}
				if openEnd >= 0 {
					endPos := before + int64(openEnd) + 1
					qname := extractOpenQName(src, before, endPos)
					if qname == "" {
						qname = t.Name.Local
					}
					if endPos >= 2 && src[endPos-2] == '/' {
						// Expand self-closing tag like <ns:plot/> preserving original prefix and casing.
						escVal := escapeXMLText(newVal)
						out := make([]byte, 0, len(raw)+len(escVal)+len(qname)+4)
						if hasBOM {
							out = append(out, raw[:3]...)
						}
						out = append(out, src[:endPos-2]...)
						out = append(out, '>')
						out = append(out, escVal...)
						out = append(out, "</"...)
						out = append(out, qname...)
						out = append(out, '>')
						out = append(out, src[endPos:]...)
						return out, true
					}
					matchOpenEnd = endPos
					targetQName = qname
					inTarget = true
				}
			}
		case xml.EndElement:
			if inTarget && depth == 2 && strings.EqualFold(t.Name.Local, targetTag) {
				isRealClose := after > before && before >= 0 && int(before)+2 <= len(src) && bytes.HasPrefix(src[before:after], []byte("</"))
				if isRealClose {
					matchCloseStart = before
				} else {
					// Synthetic close produced by Strict=false after consuming the real closing tag.
					matchCloseStart = findLastClosingTagStart(src, matchOpenEnd, before, targetQName)
				}
				inTarget = false
				if depth > 0 {
					depth--
				}
				break
			}
			if depth > 0 {
				depth--
			}
		}
		if matchOpenEnd >= 0 && matchCloseStart >= matchOpenEnd {
			break
		}
	}
	if matchOpenEnd < 0 || matchCloseStart < matchOpenEnd {
		return raw, false
	}
	escaped := escapeXMLText(newVal)
	oldInner := string(src[matchOpenEnd:matchCloseStart])
	if oldInner == escaped {
		return raw, false
	}
	var out bytes.Buffer
	if hasBOM {
		out.Write([]byte{0xEF, 0xBB, 0xBF})
	}
	out.Write(src[:matchOpenEnd])
	out.WriteString(escaped)
	out.Write(src[matchCloseStart:])
	return out.Bytes(), true
}

// LocalizeNFOContent replaces direct-child <title> and/or <plot> in raw XML safely,
// preserving BOM, XML comments, CDATA outside replaced nodes, attributes, and literal '$' characters.
func LocalizeNFOContent(xmlBytes []byte, zhTitle, zhPlot string, translateTitle, translatePlot bool) ([]byte, bool) {
	out := xmlBytes
	changed := false
	if translateTitle && strings.TrimSpace(zhTitle) != "" {
		if next, c := replaceDirectXMLTag(out, "title", zhTitle); c {
			out = next
			changed = true
		}
	}
	if translatePlot && strings.TrimSpace(zhPlot) != "" {
		if next, c := replaceDirectXMLTag(out, "plot", zhPlot); c {
			out = next
			changed = true
		}
	}
	return out, changed
}

var (
	reTrailingParenTag  = regexp.MustCompile(`^(.*?)\s*[\(（]([^()（）]{1,24})[\)）]$`)
	reTrailingDashTag   = regexp.MustCompile(`(?i)^(.+)-(123pan|123云盘|123盘|光鸭|光鸭云盘|guangya|openlist|webdav|local|本地存储|alist|115|quark|夸克|aliyun|阿里云盘|baidu|百度网盘|uc|pikpak)$`)
	reProtectedParenTag = regexp.MustCompile(`(?i)^(?:剧场版|劇場版|特别篇|特別篇|番外|无删减|無刪減|导演剪辑版|重制版|TV版|OVA|OAD|The\s+Movie|Part\s*\d+|第.{1,4}季)$`)
	reRegionCodeTag     = regexp.MustCompile(`(?i)^(?:US|UK|GB|JP|KR|CN|AU|CA|FR|DE|HK|TW|ES|IT)$`)
	reSmallDisambigNum  = regexp.MustCompile(`^\d{1,2}$`)
)

func normalizeMediaFilenameForParse(name string) string {
	isStrm := strings.HasSuffix(strings.ToLower(name), ".strm")
	stem, ext := StripMediaCompoundExt(name)
	if isStrm {
		for i := 0; i < 3; i++ {
			trimmed := strings.TrimSpace(stem)
			changed := false
			if m := reTrailingParenTag.FindStringSubmatch(trimmed); len(m) == 3 {
				prefix := strings.TrimSpace(m[1])
				tag := strings.TrimSpace(m[2])
				if prefix != "" && tag != "" {
					isYear := false
					if isFourDigitYear(tag) {
						if y, err := strconv.Atoi(tag); err == nil && y >= 1900 && y <= 2030 {
							isYear = true
						}
					}
					if reSmallDisambigNum.MatchString(tag) || (!isYear && !reRegionCodeTag.MatchString(tag) && !reProtectedParenTag.MatchString(tag)) {
						stem = prefix
						changed = true
					}
				}
			}
			if !changed {
				if m := reTrailingDashTag.FindStringSubmatch(trimmed); len(m) == 3 {
					prefix := strings.TrimSpace(m[1])
					if prefix != "" {
						stem = prefix
						changed = true
					}
				}
			}
			if !changed {
				break
			}
		}
		if strings.HasSuffix(strings.ToLower(ext), ".strm") && !strings.EqualFold(ext, ".strm") {
			innerExt := ext[:len(ext)-len(".strm")]
			return stem + innerExt
		}
		return stem + ".strm"
	}
	return name
}

// RunMetadataComplete scans targetRoot and fills ONLY missing .nfo / poster / fanart files (never overwrites).
// Never writes empty stub NFO files when API key is missing or lookup fails.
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
	if lookupFn == nil && source == "tmdb" && strings.TrimSpace(sys.TmdbAPIKey) == "" {
		return 0, 0, 1
	}
	files, err := walkStorage(ctx, dstDrv, targetRoot)
	if err != nil {
		return 0, 0, 1
	}
	statExists := func(p string) bool {
		_, serr := dstDrv.Stat(ctx, p)
		return serr == nil
	}
	lookupCache := make(map[string]struct {
		meta MediaIdentifyResult
		ok   bool
	})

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
		cleanName := normalizeMediaFilenameForParse(f.Name)
		stemBase, _ := StripMediaCompoundExt(f.Name)
		dirRel := path.Dir(f.Path)
		stemRel := path.Join(dirRel, stemBase)
		nfoPath := stemRel + ".nfo"
		posterPath := stemRel + "-poster.jpg"
		fanartPath := stemRel + "-fanart.jpg"

		title, year, season, ep, _ := ParseMediaInfo(cleanName)
		mediaType := "movie"
		if ep > 0 {
			mediaType = "tv"
		}

		needNfo := false
		if fillNfo {
			dirNfoExists := false
			if mediaType == "movie" {
				dirNfoExists = statExists(path.Join(dirRel, "movie.nfo"))
			} else {
				dirNfoExists = statExists(path.Join(dirRel, "tvshow.nfo")) && statExists(nfoPath)
			}
			if !statExists(nfoPath) && !dirNfoExists {
				needNfo = true
			}
		}
		needPoster := false
		if fillPoster {
			if !statExists(posterPath) && !statExists(path.Join(dirRel, "poster.jpg")) && !statExists(path.Join(dirRel, "poster.png")) {
				needPoster = true
			}
		}
		needFanart := false
		if fillFanart {
			if !statExists(fanartPath) && !statExists(path.Join(dirRel, "fanart.jpg")) && !statExists(path.Join(dirRel, "fanart.png")) {
				needFanart = true
			}
		}
		if !needNfo && !needPoster && !needFanart {
			skipped++
			continue
		}

		cacheKey := mediaType + "|" + strings.ToLower(strings.TrimSpace(title)) + "|" + year
		cached, hasCache := lookupCache[cacheKey]
		var meta MediaIdentifyResult
		var matched bool
		if hasCache {
			meta, matched = cached.meta, cached.ok
		} else {
			if lookupFn != nil {
				meta, matched = lookupFn(ctx, mediaType, title, year)
			} else if source == "tmdb" && sys.TmdbAPIKey != "" {
				if res, serr := IdentifyTMDB(ctx, sys.TmdbAPIKey, lang, sys.ProxyURL, mediaType, title, year); serr == nil && len(res) > 0 {
					meta, matched = res[0], true
				}
			} else if source == "bangumi" {
				if res, serr := IdentifyBangumi(ctx, sys.BangumiToken, sys.ProxyURL, title); serr == nil && len(res) > 0 {
					meta, matched = res[0], true
				}
			}
			lookupCache[cacheKey] = struct {
				meta MediaIdentifyResult
				ok   bool
			}{meta: meta, ok: matched}
		}
		if !matched {
			failed++
			continue
		}

		didFill := false
		if needNfo {
			nfo := FormatStandardNFO(meta, season, ep)
			if _, werr := dstDrv.WriteStream(ctx, nfoPath, int64(len(nfo)), strings.NewReader(nfo), false); werr == nil {
				didFill = true
			} else if !errors.Is(werr, storage.ErrAlreadyExists) {
				failed++
			}
		}
		if needPoster && meta.PosterURL != "" {
			if img, derr := DownloadPosterImage(ctx, meta.PosterURL, sys.ProxyURL); derr != nil || len(img) == 0 {
				failed++
			} else if _, werr := dstDrv.WriteStream(ctx, posterPath, int64(len(img)), bytes.NewReader(img), false); werr == nil {
				didFill = true
			} else if !errors.Is(werr, storage.ErrAlreadyExists) {
				failed++
			}
		}
		if needFanart && meta.BackdropURL != "" {
			if img, derr := DownloadPosterImage(ctx, meta.BackdropURL, sys.ProxyURL); derr != nil || len(img) == 0 {
				failed++
			} else if _, werr := dstDrv.WriteStream(ctx, fanartPath, int64(len(img)), bytes.NewReader(img), false); werr == nil {
				didFill = true
			} else if !errors.Is(werr, storage.ErrAlreadyExists) {
				failed++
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

func readShowTMDBIDFromAncestors(ctx context.Context, dstDrv storage.Driver, nfoPath string) int {
	cur := path.Dir(nfoPath)
	for i := 0; i < 3; i++ {
		cand := path.Join(cur, "tvshow.nfo")
		if rc, _, err := dstDrv.OpenRead(ctx, cand); err == nil {
			raw, rerr := io.ReadAll(io.LimitReader(rc, 512<<10))
			_ = rc.Close()
			if rerr == nil && len(raw) > 0 {
				if parsed := parseNFODirectFields(raw); parsed.TMDBID > 0 {
					return parsed.TMDBID
				}
			}
		}
		parent := path.Dir(cur)
		if parent == cur || parent == "." || parent == "" {
			break
		}
		cur = parent
	}
	return 0
}

func readShowBangumiIDFromAncestors(ctx context.Context, dstDrv storage.Driver, nfoPath string) int {
	cur := path.Dir(nfoPath)
	for i := 0; i < 3; i++ {
		cand := path.Join(cur, "tvshow.nfo")
		if rc, _, err := dstDrv.OpenRead(ctx, cand); err == nil {
			raw, rerr := io.ReadAll(io.LimitReader(rc, 512<<10))
			_ = rc.Close()
			if rerr == nil && len(raw) > 0 {
				if parsed := ParseNFOExtended(raw); parsed.BangumiID > 0 {
					return parsed.BangumiID
				}
			}
		}
		parent := path.Dir(cur)
		if parent == cur || parent == "." || parent == "" {
			break
		}
		cur = parent
	}
	return 0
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
	wantHan := strings.HasPrefix(strings.ToLower(lang), "zh")
	translateTitle := cfgBool(cfg, "translateTitle", true)
	translatePlot := cfgBool(cfg, "translatePlot", true)
	onlyNonChinese := cfgBool(cfg, "onlyNonChinese", true)
	if !translateTitle && !translatePlot {
		return 0, 0, 0
	}
	if lookupFn == nil && strings.TrimSpace(sys.TmdbAPIKey) == "" {
		return 0, 0, 1
	}
	if lookupFn == nil && !wantHan {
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
		raw, rerr := io.ReadAll(io.LimitReader(rc, (2<<20)+1))
		_ = rc.Close()
		if rerr != nil || len(raw) == 0 {
			failed++
			continue
		}
		parsed := ParseNFOExtended(raw)
		if parsed.UnsafeXML || parsed.Locked || parsed.RootTag == "season" {
			skipped++
			continue
		}
		if bytes.Count(bytes.ToLower(raw), []byte("<episodedetails")) > 1 {
			skipped++
			continue
		}
		needTitle := translateTitle && !isFieldLocked(parsed.LockedFields, "title") && (!onlyNonChinese || parsed.Title == "" || !containsHan(parsed.Title))
		needPlot := translatePlot && !isFieldLocked(parsed.LockedFields, "plot") && (!onlyNonChinese || parsed.Plot == "" || !containsHan(parsed.Plot))
		if !needTitle && !needPlot {
			skipped++
			continue
		}

		mediaType := "movie"
		if parsed.RootTag == "tvshow" || parsed.RootTag == "episodedetails" {
			mediaType = "tv"
		}
		query := parsed.Title
		if parsed.OriginalTitle != "" {
			query = parsed.OriginalTitle
		}

		var zhMeta MediaIdentifyResult
		var ok bool
		var apiErr error
		if lookupFn != nil {
			zhMeta, ok = lookupFn(ctx, mediaType, parsed.TMDBID, query, parsed.Year)
		} else if sys.TmdbAPIKey != "" {
			if parsed.RootTag == "episodedetails" && parsed.Episode > 0 {
				if !parsed.HasSeason {
					skipped++
					continue
				}
				showID := readShowTMDBIDFromAncestors(ctx, dstDrv, f.Path)
				if showID > 0 {
					if m, ferr := fetchTMDBEpisodeByID(ctx, sys.TmdbAPIKey, lang, sys.ProxyURL, showID, parsed.Season, parsed.Episode); ferr == nil {
						zhMeta, ok = m, true
					} else {
						apiErr = ferr
					}
				}
			} else if parsed.TMDBID > 0 {
				if m, ferr := fetchTMDBByID(ctx, sys.TmdbAPIKey, lang, sys.ProxyURL, mediaType, parsed.TMDBID); ferr == nil {
					zhMeta, ok = m, true
				} else {
					apiErr = ferr
				}
			}
			if !ok && parsed.RootTag != "episodedetails" && query != "" && apiErr == nil {
				if res, serr := IdentifyTMDB(ctx, sys.TmdbAPIKey, lang, sys.ProxyURL, mediaType, query, parsed.Year); serr == nil && len(res) > 0 {
					zhMeta, ok = res[0], true
				} else if serr != nil {
					apiErr = serr
				}
			}
		}
		if apiErr != nil {
			failed++
			continue
		}
		if !ok {
			skipped++
			continue
		}
		// Never overwrite an English field with another non-Chinese fallback when targeting Chinese.
		applyTitle := needTitle && strings.TrimSpace(zhMeta.Title) != "" && (!wantHan || containsHan(zhMeta.Title))
		applyPlot := needPlot && strings.TrimSpace(zhMeta.Overview) != "" && (!wantHan || containsHan(zhMeta.Overview))
		if !applyTitle && !applyPlot {
			skipped++
			continue
		}
		outBytes, changed := LocalizeNFOContent(raw, zhMeta.Title, zhMeta.Overview, applyTitle, applyPlot)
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
