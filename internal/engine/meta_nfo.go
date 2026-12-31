package engine

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"html"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const nfoXMLHeader = "<?xml version=\"1.0\" encoding=\"UTF-8\" standalone=\"yes\"?>\n"

// RichActor represents one cast member cleanly separated from crew.
type RichActor struct {
	Name      string
	Role      string
	Thumb     string
	TMDBID    int
	BangumiID int
	Order     int
}

// RichImage represents an artwork candidate with ranking metadata.
type RichImage struct {
	URL         string
	Lang        string
	Aspect      string
	VoteAverage float64
	VoteCount   int
	Likes       int
	Season      int
}

// RichEpisodeMeta holds complete episode-level metadata.
// EpisodeTMDBID MUST be the episode's own TMDB ID, never the parent show ID.
type RichEpisodeMeta struct {
	EpisodeTMDBID     int
	ShowTMDBID        int
	BangumiEpID       int
	Season            int
	Episode           int
	Title             string
	OriginalTitle     string
	ShowTitle         string
	Plot              string
	Aired             string
	Year              string
	Runtime           int
	Rating            string
	Votes             int
	StillURL          string
	Directors         []string
	Credits           []string
	Actors            []RichActor
	AirsBeforeSeason  int
	AirsAfterSeason   int
	AirsBeforeEpisode int
}

// RichSeasonMeta holds season-level metadata and its episode dictionary.
type RichSeasonMeta struct {
	TMDBID       int
	SeasonNumber int
	Title        string
	Plot         string
	Premiered    string
	Year         string
	PosterURL    string
	Actors       []RichActor
	Episodes     map[int]RichEpisodeMeta
}

// RichMediaMeta holds full movie or TV show metadata compatible with Emby/Jellyfin/Kodi/Infuse.
type RichMediaMeta struct {
	Provider      string // tmdb|bangumi|hybrid
	MediaType     string // movie|tv
	TMDBID        int
	IMDBID        string
	TVDBID        string
	BangumiID     int
	Title         string
	OriginalTitle string
	SortTitle     string
	Tagline       string
	Plot          string
	Outline       string
	Year          string
	Premiered     string
	Aired         string
	Status        string
	Runtime       int
	MPAA          string
	Rating        string
	Votes         int
	OriginalLang  string
	Genres        []string
	Tags          []string
	Countries     []string
	Studios       []string
	SetName       string
	SetOverview   string
	Directors     []string
	Credits       []string
	Actors        []RichActor
	PosterURL     string
	FanartURL     string
	ClearLogoURL  string
	BannerURL     string
	ClearArtURL   string
	DiscURL       string
	SeasonPosters map[int]string
	NamedSeasons  map[int]string
	TotalSeasons  int
	TotalEpisodes int
}

type xmlUniqueID struct {
	Type    string `xml:"type,attr"`
	Default bool   `xml:"default,attr,omitempty"`
	Value   string `xml:",chardata"`
}

type xmlRating struct {
	Name    string  `xml:"name,attr"`
	Max     int     `xml:"max,attr"`
	Default bool    `xml:"default,attr,omitempty"`
	Value   float64 `xml:"value"`
	Votes   int     `xml:"votes,omitempty"`
}

type xmlRatings struct {
	Rating []xmlRating `xml:"rating"`
}

type xmlActor struct {
	Name      string `xml:"name"`
	Role      string `xml:"role,omitempty"`
	Order     int    `xml:"order"`
	Type      string `xml:"type,omitempty"`
	Thumb     string `xml:"thumb,omitempty"`
	TMDBID    int    `xml:"tmdbid,omitempty"`
	BangumiID int    `xml:"bangumiid,omitempty"`
}

type xmlSet struct {
	Name     string `xml:"name"`
	Overview string `xml:"overview,omitempty"`
}

type xmlThumb struct {
	Aspect  string `xml:"aspect,attr,omitempty"`
	Preview string `xml:"preview,attr,omitempty"`
	URL     string `xml:",chardata"`
}

type xmlFanart struct {
	Thumb []xmlThumb `xml:"thumb"`
}

type xmlNamedSeason struct {
	Number int    `xml:"number,attr"`
	Name   string `xml:",chardata"`
}

type xmlMovieNFO struct {
	XMLName       xml.Name      `xml:"movie"`
	Title         string        `xml:"title"`
	OriginalTitle string        `xml:"originaltitle,omitempty"`
	SortTitle     string        `xml:"sorttitle,omitempty"`
	Tagline       string        `xml:"tagline,omitempty"`
	Plot          string        `xml:"plot,omitempty"`
	Outline       string        `xml:"outline,omitempty"`
	Runtime       int           `xml:"runtime,omitempty"`
	Year          string        `xml:"year,omitempty"`
	Premiered     string        `xml:"premiered,omitempty"`
	ReleaseDate   string        `xml:"releasedate,omitempty"`
	Status        string        `xml:"status,omitempty"`
	MPAA          string        `xml:"mpaa,omitempty"`
	Rating        string        `xml:"rating,omitempty"`
	Ratings       *xmlRatings   `xml:"ratings,omitempty"`
	TMDBID        int           `xml:"tmdbid,omitempty"`
	IMDBID        string        `xml:"imdbid,omitempty"`
	UniqueIDs     []xmlUniqueID `xml:"uniqueid,omitempty"`
	Set           *xmlSet       `xml:"set,omitempty"`
	Genres        []string      `xml:"genre,omitempty"`
	Tags          []string      `xml:"tag,omitempty"`
	Countries     []string      `xml:"country,omitempty"`
	Studios       []string      `xml:"studio,omitempty"`
	Directors     []string      `xml:"director,omitempty"`
	Credits       []string      `xml:"credits,omitempty"`
	Actors        []xmlActor    `xml:"actor,omitempty"`
	Thumbs        []xmlThumb    `xml:"thumb,omitempty"`
	Fanart        *xmlFanart    `xml:"fanart,omitempty"`
}

type xmlTVShowNFO struct {
	XMLName       xml.Name         `xml:"tvshow"`
	Title         string           `xml:"title"`
	OriginalTitle string           `xml:"originaltitle,omitempty"`
	ShowTitle     string           `xml:"showtitle,omitempty"`
	SortTitle     string           `xml:"sorttitle,omitempty"`
	Tagline       string           `xml:"tagline,omitempty"`
	Plot          string           `xml:"plot,omitempty"`
	Outline       string           `xml:"outline,omitempty"`
	Runtime       int              `xml:"runtime,omitempty"`
	Year          string           `xml:"year,omitempty"`
	Premiered     string           `xml:"premiered,omitempty"`
	Aired         string           `xml:"aired,omitempty"`
	Status        string           `xml:"status,omitempty"`
	MPAA          string           `xml:"mpaa,omitempty"`
	Rating        string           `xml:"rating,omitempty"`
	Ratings       *xmlRatings      `xml:"ratings,omitempty"`
	Season        int              `xml:"season,omitempty"`
	Episode       int              `xml:"episode,omitempty"`
	TMDBID        int              `xml:"tmdbid,omitempty"`
	IMDBID        string           `xml:"imdbid,omitempty"`
	TVDBID        string           `xml:"tvdbid,omitempty"`
	EpisodeGuide  string           `xml:"episodeguide,omitempty"`
	UniqueIDs     []xmlUniqueID    `xml:"uniqueid,omitempty"`
	NamedSeasons  []xmlNamedSeason `xml:"namedseason,omitempty"`
	Genres        []string         `xml:"genre,omitempty"`
	Tags          []string         `xml:"tag,omitempty"`
	Countries     []string         `xml:"country,omitempty"`
	Studios       []string         `xml:"studio,omitempty"`
	Directors     []string         `xml:"director,omitempty"`
	Credits       []string         `xml:"credits,omitempty"`
	Actors        []xmlActor       `xml:"actor,omitempty"`
	Thumbs        []xmlThumb       `xml:"thumb,omitempty"`
	Fanart        *xmlFanart       `xml:"fanart,omitempty"`
}

type xmlSeasonNFO struct {
	XMLName       xml.Name      `xml:"season"`
	Title         string        `xml:"title"`
	OriginalTitle string        `xml:"originaltitle,omitempty"`
	Plot          string        `xml:"plot,omitempty"`
	Outline       string        `xml:"outline,omitempty"`
	SeasonNumber  int           `xml:"seasonnumber"` // MUST NOT use omitempty (S00!)
	Year          string        `xml:"year,omitempty"`
	Premiered     string        `xml:"premiered,omitempty"`
	ReleaseDate   string        `xml:"releasedate,omitempty"`
	TMDBID        int           `xml:"tmdbid,omitempty"`
	UniqueIDs     []xmlUniqueID `xml:"uniqueid,omitempty"`
}

type xmlEpisodeNFO struct {
	XMLName           xml.Name      `xml:"episodedetails"`
	Title             string        `xml:"title"`
	OriginalTitle     string        `xml:"originaltitle,omitempty"`
	ShowTitle         string        `xml:"showtitle,omitempty"`
	Plot              string        `xml:"plot,omitempty"`
	Outline           string        `xml:"outline,omitempty"`
	Season            int           `xml:"season"`  // MUST NOT use omitempty (S00!)
	Episode           int           `xml:"episode"` // MUST NOT use omitempty
	AirsBeforeSeason  int           `xml:"airsbefore_season,omitempty"`
	AirsAfterSeason   int           `xml:"airsafter_season,omitempty"`
	AirsBeforeEpisode int           `xml:"airsbefore_episode,omitempty"`
	DisplaySeason     int           `xml:"displayseason,omitempty"`
	DisplayEpisode    int           `xml:"displayepisode,omitempty"`
	Aired             string        `xml:"aired,omitempty"`
	Premiered         string        `xml:"premiered,omitempty"`
	Year              string        `xml:"year,omitempty"`
	Runtime           int           `xml:"runtime,omitempty"`
	Rating            string        `xml:"rating,omitempty"`
	Ratings           *xmlRatings   `xml:"ratings,omitempty"`
	TMDBID            int           `xml:"tmdbid,omitempty"`
	UniqueIDs         []xmlUniqueID `xml:"uniqueid,omitempty"`
	Directors         []string      `xml:"director,omitempty"`
	Credits           []string      `xml:"credits,omitempty"`
	Actors            []xmlActor    `xml:"actor,omitempty"`
	Thumbs            []xmlThumb    `xml:"thumb,omitempty"`
}

func buildUniqueIDs(tmdbID int, imdbID, tvdbID string, bangumiID int) []xmlUniqueID {
	var ids []xmlUniqueID
	if tmdbID > 0 {
		ids = append(ids, xmlUniqueID{Type: "tmdb", Value: strconv.Itoa(tmdbID)})
	}
	if s := strings.TrimSpace(imdbID); s != "" && !isDirtyID(s) {
		ids = append(ids, xmlUniqueID{Type: "imdb", Value: s})
	}
	if s := strings.TrimSpace(tvdbID); s != "" && !isDirtyID(s) {
		ids = append(ids, xmlUniqueID{Type: "tvdb", Value: s})
	}
	if bangumiID > 0 {
		ids = append(ids, xmlUniqueID{Type: "bangumi", Value: strconv.Itoa(bangumiID)})
	}
	if len(ids) > 0 {
		ids[0].Default = true
	}
	return ids
}

func buildRatings(provider, ratingStr string, votes int) *xmlRatings {
	v, err := strconv.ParseFloat(strings.TrimSpace(ratingStr), 64)
	if err != nil || v <= 0 {
		return nil
	}
	name := "tmdb"
	if provider == "bangumi" {
		name = "bangumi"
	}
	return &xmlRatings{
		Rating: []xmlRating{{
			Name:    name,
			Max:     10,
			Default: true,
			Value:   v,
			Votes:   votes,
		}},
	}
}

func buildXMLActors(actors []RichActor) []xmlActor {
	if len(actors) == 0 {
		return nil
	}
	out := make([]xmlActor, 0, len(actors))
	for i, a := range actors {
		if strings.TrimSpace(a.Name) == "" {
			continue
		}
		order := a.Order
		if order == 0 && i > 0 {
			order = i
		}
		xa := xmlActor{
			Name:      strings.TrimSpace(a.Name),
			Role:      strings.TrimSpace(a.Role),
			Order:     order,
			Type:      "Actor",
			Thumb:     strings.TrimSpace(a.Thumb),
			TMDBID:    a.TMDBID,
			BangumiID: a.BangumiID,
		}
		out = append(out, xa)
	}
	return out
}

func marshalNFOXML(v any) ([]byte, error) {
	body, err := xml.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	buf.WriteString(nfoXMLHeader)
	buf.Write(body)
	buf.WriteByte('\n')
	return buf.Bytes(), nil
}

// MarshalMovieNFO serializes a full Emby/Jellyfin/Kodi/Infuse-compatible movie NFO without CDATA.
func MarshalMovieNFO(m RichMediaMeta) ([]byte, error) {
	var set *xmlSet
	if strings.TrimSpace(m.SetName) != "" {
		set = &xmlSet{Name: m.SetName, Overview: m.SetOverview}
	}
	var thumbs []xmlThumb
	if m.PosterURL != "" {
		thumbs = append(thumbs, xmlThumb{Aspect: "poster", Preview: m.PosterURL, URL: m.PosterURL})
	}
	if m.ClearLogoURL != "" {
		thumbs = append(thumbs, xmlThumb{Aspect: "clearlogo", Preview: m.ClearLogoURL, URL: m.ClearLogoURL})
	}
	if m.BannerURL != "" {
		thumbs = append(thumbs, xmlThumb{Aspect: "banner", Preview: m.BannerURL, URL: m.BannerURL})
	}
	var fanart *xmlFanart
	if m.FanartURL != "" {
		fanart = &xmlFanart{Thumb: []xmlThumb{{Preview: m.FanartURL, URL: m.FanartURL}}}
	}
	imdbID := ""
	if !isDirtyID(m.IMDBID) {
		imdbID = m.IMDBID
	}
	n := xmlMovieNFO{
		Title:         m.Title,
		OriginalTitle: m.OriginalTitle,
		SortTitle:     m.SortTitle,
		Tagline:       m.Tagline,
		Plot:          m.Plot,
		Outline:       m.Plot,
		Runtime:       m.Runtime,
		Year:          m.Year,
		Premiered:     m.Premiered,
		ReleaseDate:   m.Premiered,
		Status:        m.Status,
		MPAA:          m.MPAA,
		Rating:        nonZeroRating(m.Rating),
		Ratings:       buildRatings(m.Provider, m.Rating, m.Votes),
		TMDBID:        m.TMDBID,
		IMDBID:        imdbID,
		UniqueIDs:     buildUniqueIDs(m.TMDBID, m.IMDBID, m.TVDBID, m.BangumiID),
		Set:           set,
		Genres:        dedupStrings(m.Genres),
		Tags:          dedupStrings(m.Tags),
		Countries:     dedupStrings(m.Countries),
		Studios:       dedupStrings(m.Studios),
		Directors:     dedupStrings(m.Directors),
		Credits:       dedupStrings(m.Credits),
		Actors:        buildXMLActors(m.Actors),
		Thumbs:        thumbs,
		Fanart:        fanart,
	}
	return marshalNFOXML(n)
}

// MarshalTVShowNFO serializes a full tvshow.nfo without CDATA.
func MarshalTVShowNFO(m RichMediaMeta) ([]byte, error) {
	var thumbs []xmlThumb
	if m.PosterURL != "" {
		thumbs = append(thumbs, xmlThumb{Aspect: "poster", Preview: m.PosterURL, URL: m.PosterURL})
	}
	if m.ClearLogoURL != "" {
		thumbs = append(thumbs, xmlThumb{Aspect: "clearlogo", Preview: m.ClearLogoURL, URL: m.ClearLogoURL})
	}
	if m.BannerURL != "" {
		thumbs = append(thumbs, xmlThumb{Aspect: "banner", Preview: m.BannerURL, URL: m.BannerURL})
	}
	var fanart *xmlFanart
	if m.FanartURL != "" {
		fanart = &xmlFanart{Thumb: []xmlThumb{{Preview: m.FanartURL, URL: m.FanartURL}}}
	}
	var named []xmlNamedSeason
	if len(m.NamedSeasons) > 0 {
		keys := make([]int, 0, len(m.NamedSeasons))
		for num := range m.NamedSeasons {
			keys = append(keys, num)
		}
		sort.Ints(keys)
		for _, num := range keys {
			label := m.NamedSeasons[num]
			if strings.TrimSpace(label) != "" {
				named = append(named, xmlNamedSeason{Number: num, Name: label})
			}
		}
	}
	premiered := m.Premiered
	if premiered == "" {
		premiered = m.Aired
	}
	var epGuide string
	if m.TMDBID > 0 {
		epGuide = fmt.Sprintf(`{"tmdb": "%d"}`, m.TMDBID)
	}
	tvIMDB := ""
	if !isDirtyID(m.IMDBID) {
		tvIMDB = m.IMDBID
	}
	tvTVDB := ""
	if !isDirtyID(m.TVDBID) {
		tvTVDB = m.TVDBID
	}
	n := xmlTVShowNFO{
		Title:         m.Title,
		OriginalTitle: m.OriginalTitle,
		ShowTitle:     m.Title,
		SortTitle:     m.SortTitle,
		Tagline:       m.Tagline,
		Plot:          m.Plot,
		Outline:       m.Plot,
		Runtime:       m.Runtime,
		Year:          m.Year,
		Premiered:     premiered,
		Aired:         premiered,
		Status:        m.Status,
		MPAA:          m.MPAA,
		Rating:        nonZeroRating(m.Rating),
		Ratings:       buildRatings(m.Provider, m.Rating, m.Votes),
		Season:        m.TotalSeasons,
		Episode:       m.TotalEpisodes,
		TMDBID:        m.TMDBID,
		IMDBID:        tvIMDB,
		TVDBID:        tvTVDB,
		EpisodeGuide:  epGuide,
		UniqueIDs:     buildUniqueIDs(m.TMDBID, m.IMDBID, m.TVDBID, m.BangumiID),
		NamedSeasons:  named,
		Genres:        dedupStrings(m.Genres),
		Tags:          dedupStrings(m.Tags),
		Countries:     dedupStrings(m.Countries),
		Studios:       dedupStrings(m.Studios),
		Directors:     dedupStrings(m.Directors),
		Credits:       dedupStrings(m.Credits),
		Actors:        buildXMLActors(m.Actors),
		Thumbs:        thumbs,
		Fanart:        fanart,
	}
	return marshalNFOXML(n)
}

// MarshalSeasonNFO serializes a standard season.nfo preserving <seasonnumber>0</seasonnumber>.
func MarshalSeasonNFO(s RichSeasonMeta) ([]byte, error) {
	title := strings.TrimSpace(s.Title)
	if title == "" {
		if s.SeasonNumber == 0 {
			title = "特别篇"
		} else {
			title = fmt.Sprintf("第 %d 季", s.SeasonNumber)
		}
	}
	n := xmlSeasonNFO{
		Title:        title,
		Plot:         s.Plot,
		Outline:      s.Plot,
		SeasonNumber: s.SeasonNumber,
		Year:         s.Year,
		Premiered:    s.Premiered,
		ReleaseDate:  s.Premiered,
		TMDBID:       s.TMDBID,
		UniqueIDs:    buildUniqueIDs(s.TMDBID, "", "", 0),
	}
	return marshalNFOXML(n)
}

func toXMLEpisodeNFO(e RichEpisodeMeta) xmlEpisodeNFO {
	var thumbs []xmlThumb
	if e.StillURL != "" {
		thumbs = append(thumbs, xmlThumb{Aspect: "thumb", Preview: e.StillURL, URL: e.StillURL})
	}
	dispSeason := e.AirsBeforeSeason
	dispEpisode := 0
	if e.AirsBeforeSeason > 0 {
		dispEpisode = e.AirsBeforeEpisode
	}
	prov := "tmdb"
	if e.EpisodeTMDBID == 0 && e.BangumiEpID > 0 {
		prov = "bangumi"
	}
	return xmlEpisodeNFO{
		Title:             e.Title,
		OriginalTitle:     e.OriginalTitle,
		ShowTitle:         e.ShowTitle,
		Plot:              e.Plot,
		Outline:           e.Plot,
		Season:            e.Season,
		Episode:           e.Episode,
		AirsBeforeSeason:  e.AirsBeforeSeason,
		AirsAfterSeason:   e.AirsAfterSeason,
		AirsBeforeEpisode: e.AirsBeforeEpisode,
		DisplaySeason:     dispSeason,
		DisplayEpisode:    dispEpisode,
		Aired:             e.Aired,
		Premiered:         e.Aired,
		Year:              e.Year,
		Runtime:           e.Runtime,
		Rating:            nonZeroRating(e.Rating),
		Ratings:           buildRatings(prov, e.Rating, e.Votes),
		TMDBID:            e.EpisodeTMDBID,
		UniqueIDs:         buildUniqueIDs(e.EpisodeTMDBID, "", "", e.BangumiEpID),
		Directors:         dedupStrings(e.Directors),
		Credits:           dedupStrings(e.Credits),
		Actors:            buildXMLActors(e.Actors),
		Thumbs:            thumbs,
	}
}

// MarshalEpisodeNFO serializes an episodedetails NFO.
// IMPORTANT: <tmdbid> and <uniqueid type="tmdb"> use EpisodeTMDBID ONLY (never ShowTMDBID).
func MarshalEpisodeNFO(e RichEpisodeMeta) ([]byte, error) {
	return marshalNFOXML(toXMLEpisodeNFO(e))
}

// MarshalMultiEpisodeNFO serializes multiple consecutive episodedetails blocks under a single XML header
// conforming to Kodi/Emby/Jellyfin multi-episode NFO specs.
func MarshalMultiEpisodeNFO(eps []RichEpisodeMeta) ([]byte, error) {
	if len(eps) == 0 {
		return nil, fmt.Errorf("empty episodes slice")
	}
	if len(eps) == 1 {
		return MarshalEpisodeNFO(eps[0])
	}
	var buf bytes.Buffer
	buf.WriteString(nfoXMLHeader)
	for _, ep := range eps {
		body, err := xml.MarshalIndent(toXMLEpisodeNFO(ep), "", "  ")
		if err != nil {
			return nil, err
		}
		buf.Write(body)
		buf.WriteByte('\n')
	}
	return buf.Bytes(), nil
}

func nonZeroRating(r string) string {
	v, err := strconv.ParseFloat(strings.TrimSpace(r), 64)
	if err != nil || v <= 0 {
		return ""
	}
	return strings.TrimSpace(r)
}

func isDirtyID(v string) bool {
	lv := strings.ToLower(strings.TrimSpace(v))
	return lv == "" || lv == "0" || lv == "none" || lv == "null" || lv == "nil" || lv == "undefined" || lv == "nan"
}

func dedupStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		t := strings.TrimSpace(s)
		if t == "" || seen[strings.ToLower(t)] {
			continue
		}
		seen[strings.ToLower(t)] = true
		out = append(out, t)
	}
	return out
}

// ParsedNFOEx holds rich fields parsed safely from existing movie/tvshow/season/episode NFO files.
type ParsedNFOEx struct {
	RootTag       string
	Title         string
	OriginalTitle string
	Tagline       string
	Plot          string
	Outline       string
	Year          string
	Premiered     string
	Aired         string
	TMDBID        int
	IMDBID        string
	TVDBID        string
	BangumiID     int
	Season        int
	HasSeason     bool
	Episode       int
	Locked        bool
	LockedFields  string
	Genres        []string
	HasActors     bool
	UnsafeXML     bool
}

var (
	reXXEGuard = regexp.MustCompile(`(?i)<!\s*(DOCTYPE|ENTITY)\b`)
	reXMLTag   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9._-]*$`)
	reYear4    = regexp.MustCompile(`^\d{4}`)
	reGenreTag = regexp.MustCompile(`(?is)^(<genre(?:\s[^>]*)?>)(?:<!\[CDATA\[(.*?)\]\]>|([^<]+))(</genre>)`)
)

// ParseNFOExtended parses an NFO file safely (XXE guard, BOM removal, CDATA support,
// case-insensitive uniqueid extraction, multi-episode wrapper fallback, lockdata check).
func ParseNFOExtended(raw []byte) ParsedNFOEx {
	var out ParsedNFOEx
	if len(raw) == 0 {
		return out
	}
	if len(raw) > 2<<20 {
		out.UnsafeXML = true
		return out
	}
	if bytes.HasPrefix(raw, []byte{0xFF, 0xFE}) || bytes.HasPrefix(raw, []byte{0xFE, 0xFF}) {
		out.UnsafeXML = true
		return out
	}
	if reXXEGuard.Match(raw) {
		out.UnsafeXML = true
		return out
	}
	trimmed := bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	dec := xml.NewDecoder(bytes.NewReader(trimmed))
	dec.Strict = false
	unsupportedCharset := false
	dec.CharsetReader = func(charset string, input io.Reader) (io.Reader, error) {
		switch strings.ToLower(strings.TrimSpace(charset)) {
		case "", "utf-8", "utf8", "us-ascii", "ascii":
			return input, nil
		default:
			unsupportedCharset = true
			return nil, fmt.Errorf("unsupported NFO charset: %s", charset)
		}
	}

	depth := 0
	var curTag, curUniqueType string
	var buf strings.Builder
	rootCount := 0
	for {
		tok, err := dec.Token()
		if err != nil {
			if unsupportedCharset {
				out.UnsafeXML = true
				return out
			}
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			name := strings.ToLower(t.Name.Local)
			if depth == 1 {
				rootCount++
				if out.RootTag == "" {
					out.RootTag = name
				}
			} else if depth == 2 && rootCount == 1 {
				curTag = name
				curUniqueType = ""
				buf.Reset()
				if name == "uniqueid" {
					for _, a := range t.Attr {
						if strings.EqualFold(a.Name.Local, "type") {
							curUniqueType = strings.ToLower(strings.TrimSpace(a.Value))
						}
					}
				} else if name == "actor" {
					out.HasActors = true
				}
			}
		case xml.CharData:
			if depth == 2 && rootCount == 1 && curTag != "" {
				buf.Write(t)
			}
		case xml.EndElement:
			if depth == 2 && rootCount == 1 && curTag != "" {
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
				case "tagline":
					if out.Tagline == "" {
						out.Tagline = val
					}
				case "plot":
					if out.Plot == "" {
						out.Plot = val
					}
				case "outline":
					if out.Outline == "" {
						out.Outline = val
					}
				case "year":
					if out.Year == "" {
						if y := reYear4.FindString(val); y != "" {
							out.Year = y
						}
					}
				case "premiered":
					if out.Premiered == "" && val != "" {
						out.Premiered = val
						if out.Year == "" {
							if y := reYear4.FindString(val); y != "" {
								out.Year = y
							}
						}
					}
				case "aired":
					if out.Aired == "" && val != "" {
						out.Aired = val
						if out.Year == "" {
							if y := reYear4.FindString(val); y != "" {
								out.Year = y
							}
						}
					}
				case "tmdbid":
					if out.TMDBID == 0 && !isDirtyID(val) {
						if n, err := strconv.Atoi(val); err == nil && n > 0 {
							out.TMDBID = n
						}
					}
				case "imdbid":
					if out.IMDBID == "" && !isDirtyID(val) && strings.HasPrefix(strings.ToLower(val), "tt") {
						out.IMDBID = val
					}
				case "tvdbid":
					if out.TVDBID == "" && !isDirtyID(val) {
						out.TVDBID = val
					}
				case "bangumiid":
					if out.BangumiID == 0 && !isDirtyID(val) {
						if n, err := strconv.Atoi(val); err == nil && n > 0 {
							out.BangumiID = n
						}
					}
				case "uniqueid":
					if !isDirtyID(val) {
						switch curUniqueType {
						case "tmdb":
							if out.TMDBID == 0 {
								if n, err := strconv.Atoi(val); err == nil && n > 0 {
									out.TMDBID = n
								}
							}
						case "imdb":
							if out.IMDBID == "" && strings.HasPrefix(strings.ToLower(val), "tt") {
								out.IMDBID = val
							}
						case "tvdb":
							if out.TVDBID == "" {
								out.TVDBID = val
							}
						case "bangumi", "bgm":
							if out.BangumiID == 0 {
								if n, err := strconv.Atoi(val); err == nil && n > 0 {
									out.BangumiID = n
								}
							}
						}
					}
				case "season", "seasonnumber":
					if !out.HasSeason {
						if n, err := strconv.Atoi(val); err == nil && n >= 0 {
							out.Season = n
							out.HasSeason = true
						}
					}
				case "episode":
					if out.Episode == 0 {
						if n, err := strconv.Atoi(val); err == nil && n > 0 {
							out.Episode = n
						}
					}
				case "lockdata":
					lv := strings.ToLower(val)
					if lv == "true" || lv == "1" || lv == "yes" {
						out.Locked = true
					}
				case "lockedfields":
					out.LockedFields = val
				case "genre":
					if val != "" {
						out.Genres = append(out.Genres, val)
					}
				}
				curTag = ""
				curUniqueType = ""
				buf.Reset()
			}
			if depth > 0 {
				depth--
			}
		}
	}
	return out
}

// englishGenreMap translates standard TMDB/TVDB English genres into Simplified Chinese.
var englishGenreMap = map[string]string{
	"action":             "动作",
	"adventure":          "冒险",
	"action & adventure": "动作冒险",
	"animation":          "动画",
	"anime":              "动画",
	"comedy":             "喜剧",
	"crime":              "犯罪",
	"documentary":        "纪录",
	"drama":              "剧情",
	"family":             "家庭",
	"fantasy":            "奇幻",
	"history":            "历史",
	"horror":             "恐怖",
	"kids":               "儿童",
	"music":              "音乐",
	"musical":            "歌舞",
	"mystery":            "悬疑",
	"news":               "新闻",
	"reality":            "真人秀",
	"romance":            "爱情",
	"science fiction":    "科幻",
	"sci-fi":             "科幻",
	"sci-fi & fantasy":   "科幻奇幻",
	"soap":               "肥皂剧",
	"talk":               "脱口秀",
	"tv movie":           "电视电影",
	"thriller":           "惊悚",
	"war":                "战争",
	"war & politics":     "战争政治",
	"western":            "西部",
	"biography":          "传记",
	"sport":              "运动",
	"short":              "短片",
	"film-noir":          "黑色电影",
	"suspense":           "悬疑",
	"mini-series":        "迷你剧",
}

// TranslateEnglishGenre maps a standard English genre name to Chinese when known.
func TranslateEnglishGenre(g string) (string, bool) {
	k := strings.ToLower(strings.TrimSpace(g))
	zh, ok := englishGenreMap[k]
	return zh, ok
}

func isStrictXMLValid(b []byte) bool {
	src := bytes.TrimPrefix(b, []byte{0xEF, 0xBB, 0xBF})
	dec := xml.NewDecoder(bytes.NewReader(src))
	dec.Strict = true
	for {
		_, err := dec.Token()
		if err == io.EOF {
			return true
		}
		if err != nil {
			return false
		}
	}
}

// PatchNFOFields safely updates/inserts direct-child text tags and optionally translates English <genre> tags
// without regex backreference hazards, preserving comments, BOM, actors, and custom tags.
// Refuses structural field patching on multi-episode NFOs (>1 <episodedetails> block) to avoid corrupting sibling blocks.
func countRootElement(raw []byte, tagName string) int {
	src := bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	dec := xml.NewDecoder(bytes.NewReader(src))
	dec.Strict = false
	depth := 0
	count := 0
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			if depth == 1 && strings.EqualFold(t.Name.Local, tagName) {
				count++
			}
		case xml.EndElement:
			if depth > 0 {
				depth--
			}
		}
	}
	return count
}

func PatchNFOFields(raw []byte, patches map[string]string, translateGenres bool) ([]byte, bool) {
	if len(raw) > 2<<20 {
		return raw, false
	}
	if bytes.HasPrefix(raw, []byte{0xFF, 0xFE}) || bytes.HasPrefix(raw, []byte{0xFE, 0xFF}) {
		return raw, false
	}
	if reXXEGuard.Match(raw) {
		return raw, false
	}
	isMultiEp := countRootElement(raw, "episodedetails") > 1
	out := raw
	changed := false
	if !isMultiEp {
		for tag, val := range patches {
			if strings.TrimSpace(val) == "" || !reXMLTag.MatchString(tag) {
				continue
			}
			if next, c := replaceDirectXMLTag(out, tag, val); c {
				out = next
				changed = true
			} else if !hasDirectXMLTag(out, tag) {
				if next, c := insertDirectXMLTag(out, tag, val); c {
					out = next
					changed = true
				}
			}
		}
	}
	if translateGenres {
		if next, c := localizeGenresInXML(out); c {
			out = next
			changed = true
		}
	}
	if !isMultiEp && changed && isStrictXMLValid(raw) && !isStrictXMLValid(out) {
		return raw, false
	}
	return out, changed
}

func hasDirectXMLTag(raw []byte, targetTag string) bool {
	src := bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	dec := xml.NewDecoder(bytes.NewReader(src))
	dec.Strict = false
	depth := 0
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			if depth == 2 && strings.EqualFold(t.Name.Local, targetTag) {
				return true
			}
		case xml.EndElement:
			if depth > 0 {
				depth--
			}
		}
	}
	return false
}

func insertDirectXMLTag(raw []byte, tag, val string) ([]byte, bool) {
	hasBOM := bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	src := raw
	if hasBOM {
		src = raw[3:]
	}
	dec := xml.NewDecoder(bytes.NewReader(src))
	dec.Strict = false
	depth := 0
	insertAt := int64(-1)
	var rootQName string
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
			if depth == 1 && rootQName == "" {
				qname := extractOpenQName(src, before, after)
				if qname == "" {
					qname = t.Name.Local
				}
				rootQName = qname
			}
		case xml.EndElement:
			if depth == 1 {
				isRealClose := after > before && before >= 0 && int(before)+2 <= len(src) && bytes.HasPrefix(src[before:after], []byte("</"))
				if isRealClose {
					insertAt = before
				} else {
					// Synthetic close produced by Strict=false after consuming the real root closing tag.
					insertAt = findLastClosingTagStart(src, 0, before, rootQName)
				}
			}
			if depth > 0 {
				depth--
			}
		}
		if insertAt >= 0 {
			break
		}
	}
	if insertAt < 0 {
		return raw, false
	}
	esc := escapeXMLText(val)
	var out bytes.Buffer
	if hasBOM {
		out.Write([]byte{0xEF, 0xBB, 0xBF})
	}
	out.Write(src[:insertAt])
	fmt.Fprintf(&out, "  <%s>%s</%s>\n", tag, esc, tag)
	out.Write(src[insertAt:])
	return out.Bytes(), true
}

// IsNFOFieldLocked reports whether the NFO's <lockedfields> prevents editing field.
func IsNFOFieldLocked(lockedFields string, field string) bool {
	return isFieldLocked(lockedFields, field)
}

func isFieldLocked(lockedFields string, field string) bool {
	if strings.TrimSpace(lockedFields) == "" {
		return false
	}
	target := strings.ToLower(strings.TrimSpace(field))
	fields := strings.FieldsFunc(lockedFields, func(r rune) bool {
		return r == '|' || r == ',' || r == ';'
	})
	for _, lf := range fields {
		tok := strings.ToLower(strings.TrimSpace(lf))
		switch tok {
		case "name", "title":
			if target == "title" {
				return true
			}
		case "originaltitle":
			if target == "originaltitle" {
				return true
			}
		case "overview", "plot", "outline":
			if target == "plot" || target == "outline" {
				return true
			}
		case "genres", "genre":
			if target == "genre" || target == "genres" {
				return true
			}
		case "tagline":
			if target == "tagline" {
				return true
			}
		case "aired", "premiered":
			if target == "aired" || target == "premiered" {
				return true
			}
		default:
			if tok == target {
				return true
			}
		}
	}
	return false
}

func localizeGenresInXML(raw []byte) ([]byte, bool) {
	hasBOM := bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	src := raw
	if hasBOM {
		src = raw[3:]
	}
	var out bytes.Buffer
	out.Grow(len(src))
	changed := false
	i := 0
	for i < len(src) {
		// Preserve XML comments verbatim.
		if bytes.HasPrefix(src[i:], []byte("<!--")) {
			end := bytes.Index(src[i+4:], []byte("-->"))
			if end < 0 {
				out.Write(src[i:])
				break
			}
			out.Write(src[i : i+4+end+3])
			i += 4 + end + 3
			continue
		}
		// Preserve CDATA sections verbatim.
		if bytes.HasPrefix(src[i:], []byte("<![CDATA[")) {
			end := bytes.Index(src[i+9:], []byte("]]>"))
			if end < 0 {
				out.Write(src[i:])
				break
			}
			out.Write(src[i : i+9+end+3])
			i += 9 + end + 3
			continue
		}
		if src[i] == '<' && len(src)-i >= 7 && strings.EqualFold(string(src[i:i+6]), "<genre") {
			endWin := i + 512
			if endWin > len(src) {
				endWin = len(src)
			}
			if sub := reGenreTag.FindSubmatch(src[i:endWin]); len(sub) == 5 {
				rawInner := sub[2]
				if len(rawInner) == 0 {
					rawInner = sub[3]
				}
				orig := strings.TrimSpace(html.UnescapeString(string(rawInner)))
				if zh, ok := TranslateEnglishGenre(orig); ok && zh != orig {
					changed = true
					out.Write(sub[1])
					out.WriteString(escapeXMLText(zh))
					out.Write(sub[4])
				} else {
					out.Write(sub[0])
				}
				i += len(sub[0])
				continue
			}
		}
		out.WriteByte(src[i])
		i++
	}
	if !changed {
		return raw, false
	}
	if hasBOM {
		return append([]byte{0xEF, 0xBB, 0xBF}, out.Bytes()...), true
	}
	return out.Bytes(), true
}
