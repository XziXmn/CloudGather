package sub

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

// Candidate represents one discovered resource normalized across all discovery providers.
type Candidate struct {
	ID             string         `json:"id,omitempty"`
	SubscriptionID string         `json:"subscriptionId,omitempty"`
	Fingerprint    string         `json:"fingerprint"`
	Origin         string         `json:"origin"` // old_share|old_detail|tg|hgeme
	OriginRef      string         `json:"originRef"`
	Kind           string         `json:"kind"` // share_guangya|share_123|magnet
	Title          string         `json:"title"`
	URL            string         `json:"url"`
	PassCode       string         `json:"passCode,omitempty"`
	InfoHash       string         `json:"infoHash,omitempty"`
	ShareFileIDs   []string       `json:"shareFileIds,omitempty"`
	Episodes       []int          `json:"episodes,omitempty"`
	SeasonHint     int            `json:"seasonHint,omitempty"`
	HasSeasonHint  bool           `json:"hasSeasonHint,omitempty"`
	HasChineseSub  bool           `json:"hasChineseSub"`
	QualityRank    int            `json:"qualityRank"` // 0=4K 1=1080P/高码/蓝光 2=720P 3=其他
	SizeBytes      int64          `json:"sizeBytes,omitempty"`
	Seeds          int            `json:"seeds"` // -1 = unknown
	ActivityLabel  string         `json:"activityLabel,omitempty"`
	Confidence     float64        `json:"confidence"`
	Score          float64        `json:"score"`
	RulePriority   int            `json:"rulePriority,omitempty"`
	MatchedTier    int            `json:"matchedTier,omitempty"`
	RawMeta        map[string]any `json:"rawMeta,omitempty"`
	DiscoveredAt   string         `json:"discoveredAt,omitempty"`
}

// SearchQuery describes a cross-source discovery request.
type SearchQuery struct {
	SubscriptionID string
	Keyword        string
	Aliases        []string
	MediaType      string // tv|anime|variety|movie
	SeasonNum      int
	Year           int
	AfterISO       string
	Limit          int
	DirectTest     bool
}

// ProviderHealth summarizes the live availability of a discovery source.
type ProviderHealth struct {
	Name    string `json:"name"`
	Healthy bool   `json:"healthy"`
	Detail  string `json:"detail,omitempty"`
}

// SearchProvider is the pluggable discovery slot implemented by TGSearchProvider and HgemeProvider.
type SearchProvider interface {
	Name() string
	Search(ctx context.Context, q SearchQuery) ([]Candidate, error)
	Health(ctx context.Context) ProviderHealth
}

var (
	reZhCNKeywords  = regexp.MustCompile(`(?:中字|简中|繁中|双字|双语|简体|繁体|中英|中文|简繁|特效字幕|内嵌中字|内封中字|国语|粤语|国粤|官中|汉化)`)
	// Exclude file-size tokens like "2.4GB" / "10GB" from matching "GB" (Chinese subtitle encoding).
	// Exclude standalone telecine "TC" release tags unless paired with subtitle markers.
	reZhENBoundary  = regexp.MustCompile(`(?i)(?:^|[\s._\-\(\[【/+])(?:chs|cht|chi|sc|zh[-_](?:cn|tw|hk|hans|hant)|chinese|big5|gb)(?:$|[\s._\-\)\]】/+])`)
	reZhTCMarker    = regexp.MustCompile(`(?i)(?:(?:sc|chs|cht|繁|简)[\s._\-&+/]*tc\b|\btc[\s._\-&+/]*(?:sc|chs|cht|sub|srt|ass)\b|(?:\.|\b)tc\.(?:srt|ass|ssa|vtt|sub)\b)`)
	reQuality4K     = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9])(?:2160p|4k|uhd)(?:$|[^A-Za-z0-9])`)
	reQuality1080P  = regexp.MustCompile(`(?i)(?:1080p|1080i|remux|bluray|blu-ray|bdrip|高码|hq)`)
	reQuality720P   = regexp.MustCompile(`(?i)(?:720p)`)
	reJunkName      = regexp.MustCompile(`(?i)(?:sample|trailer|preview|广告|福利|加群|公众号|二维码|关注|解压密码|安装|\.(?:txt|url|apk|exe|bat|cmd|scr|nfo|jpg|jpeg|png|webp|gif|zip|rar|7z|pdf|docx?|html?)$)`)
	reEpRange           = regexp.MustCompile(`(?i)(?:^|[\s._\-\(\[【（])(?:EP?|第)\s*0*(\d{1,4})\s*[-~至到]\s*(?:EP?|第)?\s*0*(\d{1,4})\s*([季部卷]?)(?:[集话話期])?`)
	reEpSE              = regexp.MustCompile(`(?i)S(\d{1,2})\s*E(\d{1,4})(?:\s*(?:[-~]\s*(?:E[Pp]?)?|E[Pp]?)\s*0*(\d{1,4}))?`)
	reEpX               = regexp.MustCompile(`(?i)(?:^|[\s._\-\(\[])(\d{1,2})x(\d{2,4})(?:[-~](\d{2,4}))?(?:$|[\s._\-\)\]])`)
	reEpUpdateTo        = regexp.MustCompile(`(?i)(?:更新?至|更至|全)\s*(?:第|E[Pp]?)?\s*0*(\d{1,4})\s*(?:(fps|bit|hz|gb|mb|kb|tb|k|p|d|x)\b|(秒|分|分钟|小时|时|天|年|月|日|周|版|声道|帧|位|兆|倍|季|部|卷)|([集话話期]?))`)
	reEpSingle          = regexp.MustCompile(`(?i)(?:第\s*0*(\d{1,4})\s*[集话話期]|(?:^|[\s._\-\(\[【（])E[Pp]?\s*0*(\d{1,4})(?:$|[\s._\-\)\]】）]))`)
	reSeasonHint        = regexp.MustCompile(`(?i)(?:(?:^|[\s._\-\(\[【（/\\])S(\d{1,2})(?:E\d|$|[\s._\-\)\]】）/\\])|第\s*([一二三四五六七八九十两\d]+)\s*[季部]|Season\s*0*(\d{1,2})|(?:^|[\s._\-\(\[【（/\\])(\d{1,2})x\d{2,4}(?:$|[\s._\-\)\]】）/\\]))`)
	reSpecialSeasonHint = regexp.MustCompile(`(?i)(?:^|[\s._\-\(\[【/\\])(?:Specials?|OVA|OAD|SP\d*)(?:$|[\s._\-\)\]】/\\])`)
	reFileSizeGB        = regexp.MustCompile(`(?i)\d+(?:\.\d+)?\s*gb\b`)
	reAudioChannels     = regexp.MustCompile(`(?i)(?:dts|ac3|eac3|ddp|ddplus|truehd|atmos|aac|flac)[.\s_-]*[257]\.[01]`)
	reTitleYearToken    = regexp.MustCompile(`(?:^|[^0-9])((?:19|20)\d{2})(?:[^0-9]|$)`)
	reSequelSuffix      = regexp.MustCompile(`(?i)^(?:(?:part|pt|vol|chapter)\.?\s*(?:\d+|[ivx]+)|(?:ii|iii|iv|v|vi|vii|viii|ix|x)(?:$|[\s._\-\(\[【（/\\])|第\s*[二三四五六七八九十2-9]\s*[部季辑]|前传|外传|番外|续集|(\d{1,3})(?:$|[\s._\-\(\[【（/\\]))`)
	reTargetHasNumEnd   = regexp.MustCompile(`(?i)(?:\d+|(?:ii|iii|iv|v|vi|vii|viii|ix|x)|part\s*\d+|第\s*[一二三四五六七八九十\d]+\s*[部季辑]|前传|外传|番外|续集)$`)
	reTitleYearPrefix   = regexp.MustCompile(`^(?:19|20)\d{2}(?:$|[\s._\-\(\[【（/\\])`)
	reTitleTechPrefix   = regexp.MustCompile(`(?i)^(?:2160p|1080p|1080i|720p|480p|4k|8k|60fps|120fps|10bit|8bit|x264|x265|h264|h265|hdr10\+?|hdr)(?:$|[\s._\-\(\[【（/\\])`)
	reVideoFileExts = map[string]bool{
		".mkv": true, ".mp4": true, ".mov": true, ".avi": true, ".ts": true,
		".m2ts": true, ".iso": true, ".flv": true, ".wmv": true, ".webm": true, ".rmvb": true,
	}
	reBTIH = regexp.MustCompile(`(?i)urn:btih:([A-Za-z0-9]{32,40})`)
)

// IsVideoFileName reports whether name carries a supported video extension.
func IsVideoFileName(name string) bool {
	ext := strings.ToLower(path.Ext(strings.TrimSpace(name)))
	return reVideoFileExts[ext]
}

// IsJunkMediaName filters promotional files, samples, installers, and non-video clutter.
func IsJunkMediaName(name string) bool {
	t := strings.TrimSpace(name)
	if t == "" {
		return true
	}
	return reJunkName.MatchString(t)
}

// DetectChineseSub checks Chinese subtitle/audio markers while ignoring file-size tokens like "2.4GB"
// and standalone telecine "TC" release tags.
func DetectChineseSub(text string) bool {
	if reZhCNKeywords.MatchString(text) {
		return true
	}
	cleaned := reFileSizeGB.ReplaceAllString(text, " ")
	if reZhENBoundary.MatchString(cleaned) {
		return true
	}
	return reZhTCMarker.MatchString(cleaned)
}

// DetectQualityRank maps resolution/source labels to 0=4K, 1=1080P/BluRay/HQ, 2=720P, 3=other.
func DetectQualityRank(text string) int {
	switch {
	case reQuality4K.MatchString(text):
		return 0
	case reQuality1080P.MatchString(text):
		return 1
	case reQuality720P.MatchString(text):
		return 2
	default:
		return 3
	}
}

// ActivityLabel converts magnet seed counts into human-readable tiers matching hgeme_search.py.
func ActivityLabel(seeds int) string {
	switch {
	case seeds >= 100:
		return "极活跃"
	case seeds >= 20:
		return "高活跃"
	case seeds >= 5:
		return "中活跃"
	case seeds >= 1:
		return "低活跃"
	case seeds == 0:
		return "无做种"
	default:
		return "活跃度未知"
	}
}

// ExtractInfoHash extracts a normalized lowercase BTIH hash from a magnet URL.
func ExtractInfoHash(magnetURL string) string {
	m := reBTIH.FindStringSubmatch(magnetURL)
	if len(m) == 2 {
		return strings.ToLower(m[1])
	}
	return ""
}

// ShortHash8 returns the first 8 hex chars of SHA-256 for deterministic fingerprints.
func ShortHash8(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:4])
}

func parseCNSeason(s string) int {
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	digit := func(r rune) int {
		switch r {
		case '一':
			return 1
		case '二', '两':
			return 2
		case '三':
			return 3
		case '四':
			return 4
		case '五':
			return 5
		case '六':
			return 6
		case '七':
			return 7
		case '八':
			return 8
		case '九':
			return 9
		default:
			return 0
		}
	}
	rs := []rune(strings.TrimSpace(s))
	if len(rs) == 1 {
		if rs[0] == '十' {
			return 10
		}
		return digit(rs[0])
	}
	if len(rs) == 2 && rs[0] == '十' {
		if d := digit(rs[1]); d > 0 {
			return 10 + d
		}
	}
	if len(rs) == 2 && rs[1] == '十' {
		if d := digit(rs[0]); d > 0 {
			return d * 10
		}
	}
	if len(rs) == 3 && rs[1] == '十' {
		if d1, d2 := digit(rs[0]), digit(rs[2]); d1 > 0 && d2 > 0 {
			return d1*10 + d2
		}
	}
	return 0
}

// ExtractSeasonHintExplicit parses a season number from text, distinguishing explicit S00/Specials (0, true)
// from unspecified season (0, false).
func ExtractSeasonHintExplicit(text string) (int, bool) {
	cleaned := reAudioChannels.ReplaceAllString(text, " ")
	m := reSeasonHint.FindStringSubmatch(cleaned)
	if len(m) > 0 {
		if m[1] != "" {
			if n, err := strconv.Atoi(m[1]); err == nil && n >= 0 && n <= 99 {
				return n, true
			}
		}
		if m[2] != "" {
			if n := parseCNSeason(m[2]); n >= 0 {
				if n == 0 && !strings.Contains(m[2], "0") {
					// Unknown CN numeral
				} else {
					return n, true
				}
			}
		}
		if m[3] != "" {
			if n, err := strconv.Atoi(m[3]); err == nil && n >= 0 && n <= 99 {
				return n, true
			}
		}
		if len(m) > 4 && m[4] != "" {
			if n, err := strconv.Atoi(m[4]); err == nil && n >= 0 && n <= 99 {
				return n, true
			}
		}
	}
	if reSpecialSeasonHint.MatchString(text) {
		return 0, true
	}
	return 0, false
}

// ExtractSeasonHint parses a season number from a post or filename, returning 0 when unspecified.
func ExtractSeasonHint(text string) int {
	n, _ := ExtractSeasonHintExplicit(text)
	return n
}

// ExtractEpisodes extracts deduplicated ascending episode numbers from filenames or TG post text.
func ExtractEpisodes(text string) []int {
	// Strip audio channel tags (e.g. DTS5.1 / DDP5.1) before parsing episode tokens.
	text = reAudioChannels.ReplaceAllString(text, " ")
	seen := make(map[int]bool)
	add := func(n int) {
		if n > 0 && n <= 2000 {
			seen[n] = true
		}
	}
	addRange := func(a, b int) {
		if a <= 0 || b < a || b-a > 200 {
			return
		}
		for i := a; i <= b; i++ {
			add(i)
		}
	}
	for _, m := range reEpSE.FindAllStringSubmatch(text, -1) {
		e1, _ := strconv.Atoi(m[2])
		if m[3] != "" {
			e2, _ := strconv.Atoi(m[3])
			addRange(e1, e2)
		} else {
			add(e1)
		}
	}
	for _, m := range reEpX.FindAllStringSubmatch(text, -1) {
		e1, _ := strconv.Atoi(m[2])
		if m[3] != "" {
			e2, _ := strconv.Atoi(m[3])
			addRange(e1, e2)
		} else {
			add(e1)
		}
	}
	for _, m := range reEpRange.FindAllStringSubmatch(text, -1) {
		if len(m) > 3 && m[3] != "" {
			continue
		}
		a, _ := strconv.Atoi(m[1])
		b, _ := strconv.Atoi(m[2])
		addRange(a, b)
	}
	for _, m := range reEpUpdateTo.FindAllStringSubmatch(text, -1) {
		// Ignore technical/duration labels like "全4K", "全1080P", "全3D", "全60fps", "全10bit", "全60帧", "全120分钟".
		if m[2] != "" || m[3] != "" {
			continue
		}
		if n, err := strconv.Atoi(m[1]); err == nil {
			if strings.Contains(m[0], "全") || strings.Contains(m[0], "更") {
				addRange(1, n)
			} else {
				add(n)
			}
		}
	}
	if len(seen) == 0 {
		for _, m := range reEpSingle.FindAllStringSubmatch(text, -1) {
			raw := m[1]
			if raw == "" {
				raw = m[2]
			}
			if n, err := strconv.Atoi(raw); err == nil {
				add(n)
			}
		}
	}
	if len(seen) == 0 {
		return nil
	}
	out := make([]int, 0, len(seen))
	for n := range seen {
		out = append(out, n)
	}
	sort.Ints(out)
	return out
}

func minQualityMaxRank(minQ string) int {
	switch strings.ToLower(strings.TrimSpace(minQ)) {
	case "4k", "2160p":
		return 0
	case "1080p", "1080":
		return 1
	case "720p", "720":
		return 2
	default:
		return 3
	}
}

func normalizeMatchText(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

func isASCIIAlphaNum(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

// extractTitleYears returns all standalone 1900..2099 years in text (excluding resolution tags like 2160p).
func extractTitleYears(text string) []int {
	matches := reTitleYearToken.FindAllStringSubmatchIndex(text, -1)
	if len(matches) == 0 {
		return nil
	}
	seen := make(map[int]bool, len(matches))
	var out []int
	for _, idx := range matches {
		s, e := idx[2], idx[3]
		if e < len(text) && (text[e] == 'p' || text[e] == 'P' || text[e] == 'i' || text[e] == 'I') {
			continue
		}
		y, err := strconv.Atoi(text[s:e])
		if err != nil || y < 1900 || y > 2099 || seen[y] {
			continue
		}
		seen[y] = true
		out = append(out, y)
	}
	return out
}

// matchTitleBoundary matches target inside haystack while rejecting sequel/prequel suffixes
// (e.g. "沙丘" must not match "沙丘2" or "复仇者联盟" must not match "复仇者联盟4").
func matchTitleBoundary(haystack, target string) bool {
	h := normalizeMatchText(haystack)
	t := normalizeMatchText(target)
	if h == "" || len([]rune(t)) < 2 {
		return false
	}
	tokens := strings.FieldsFunc(t, func(r rune) bool {
		return r == ' ' || r == '.' || r == '_' || r == '-' || r == '\t'
	})
	if len(tokens) == 0 {
		return false
	}
	parts := make([]string, len(tokens))
	for i, tok := range tokens {
		parts[i] = regexp.QuoteMeta(tok)
	}
	pat := "(?i)" + strings.Join(parts, `[\s._\-]*`)
	re, err := regexp.Compile(pat)
	if err != nil {
		return false
	}
	targetEndsWithNumOrSeq := reTargetHasNumEnd.MatchString(t)
	allLocs := re.FindAllStringIndex(h, -1)
	for _, loc := range allLocs {
		start, end := loc[0], loc[1]
		// Check left boundary for ASCII word starts.
		if start > 0 && isASCIIAlphaNum(h[start]) && isASCIIAlphaNum(h[start-1]) {
			continue
		}
		rest := h[end:]
		// If ASCII word continues directly with letters (e.g. "iron" -> "ironman"), reject.
		if len(rest) > 0 && isASCIIAlphaNum(h[end-1]) && ((rest[0] >= 'a' && rest[0] <= 'z') || (rest[0] >= 'A' && rest[0] <= 'Z')) {
			continue
		}
		trimmed := strings.TrimLeft(rest, " \t._-·:：")
		if trimmed == "" || reTitleYearPrefix.MatchString(trimmed) || reTitleTechPrefix.MatchString(trimmed) {
			return true
		}
		if !targetEndsWithNumOrSeq {
			// Directly glued digit (e.g. "沙丘2", "复仇者联盟4") or sequel marker after separator.
			if len(rest) > 0 && rest[0] >= '0' && rest[0] <= '9' {
				if reTitleYearPrefix.MatchString(rest) || reTitleTechPrefix.MatchString(rest) {
					return true
				}
				continue
			}
			if reSequelSuffix.MatchString(trimmed) {
				continue
			}
		}
		return true
	}
	return false
}

// ComputeConfidence estimates [0..1] title/year/season/episode match confidence for a candidate.
func ComputeConfidence(sub store.Subscription, missingEps []int, c Candidate) float64 {
	hay := normalizeMatchText(c.Title)
	titleHit := false
	isMovie := strings.EqualFold(sub.MediaType, "movie")
	matchTitle := func(target string) bool {
		if isMovie {
			return matchTitleBoundary(c.Title, target)
		}
		return strings.Contains(hay, normalizeMatchText(target))
	}
	if sub.Title != "" && matchTitle(sub.Title) {
		titleHit = true
	}
	if !titleHit {
		for _, al := range sub.Aliases {
			t := normalizeMatchText(al)
			// Skip overly short single-char aliases that would false-match unrelated titles.
			if len([]rune(t)) < 2 {
				continue
			}
			if matchTitle(al) {
				titleHit = true
				break
			}
		}
	}
	if !titleHit && c.Origin == "old_share" {
		// Already bound old share inherits strong title trust.
		titleHit = true
	}
	if !titleHit {
		return 0.25
	}
	conf := 0.72
	if sub.SeasonNum > 0 && (c.HasSeasonHint || c.SeasonHint > 0) {
		if c.SeasonHint == sub.SeasonNum {
			conf += 0.12
		} else {
			return 0.30
		}
	}
	if sub.Year > 0 {
		years := extractTitleYears(c.Title)
		if len(years) > 0 {
			matched := false
			for _, y := range years {
				diff := y - sub.Year
				if diff < 0 {
					diff = -diff
				}
				if diff <= 1 {
					matched = true
					break
				}
			}
			if !matched {
				return 0.25
			}
			conf += 0.05
		}
	}
	if len(missingEps) > 0 && len(c.Episodes) > 0 {
		missSet := make(map[int]bool, len(missingEps))
		for _, e := range missingEps {
			missSet[e] = true
		}
		hit := false
		for _, e := range c.Episodes {
			if missSet[e] {
				hit = true
				break
			}
		}
		if hit {
			conf += 0.10
		} else {
			conf -= 0.20
		}
	} else if c.Origin == "old_share" {
		conf += 0.14
	}
	if c.HasChineseSub {
		conf += 0.05
	}
	if conf > 1.0 {
		conf = 1.0
	}
	if conf < 0 {
		conf = 0
	}
	return conf
}

// MatchSourceSiteFilter checks whether a candidate satisfies subscription-level source_sites whitelist.
// Empty whitelist allows all sources; already-bound old shares are always exempted.
func MatchSourceSiteFilter(sourceSites []string, c Candidate) bool {
	if len(sourceSites) == 0 || c.Origin == "old_share" || c.Origin == "old_detail" {
		return true
	}
	originLow := strings.ToLower(strings.TrimSpace(c.Origin))
	refLow := strings.ToLower(strings.TrimSpace(c.OriginRef))
	for _, raw := range sourceSites {
		tok := strings.ToLower(strings.TrimSpace(raw))
		if tok == "" {
			continue
		}
		if tok == originLow {
			return true
		}
		if (originLow == "gying" && tok == "hgeme") || (originLow == "hgeme" && tok == "gying") {
			return true
		}
		// Match TG channel whitelist entries like "tg:@duck_pan" or "tg:duck_pan".
		if strings.HasPrefix(tok, "tg:") && originLow == "tg" {
			ch := strings.TrimPrefix(strings.TrimPrefix(tok, "tg:"), "@")
			refNorm := strings.TrimPrefix(refLow, "tg:")
			if strings.HasPrefix(refNorm, "@") {
				refNorm = strings.TrimPrefix(refNorm, "@")
			}
			if ch != "" && (strings.HasPrefix(refNorm, ch+":") || refNorm == ch) {
				return true
			}
		}
	}
	return false
}

// ScoreAndRankCandidates filters candidates against subscription preferences and sorts deterministically.
func ScoreAndRankCandidates(sub store.Subscription, missingEps []int, cands []Candidate) []Candidate {
	return ScoreAndRankCandidatesWithRules(sub, missingEps, cands, nil, "")
}

// ScoreAndRankCandidatesWithRules applies custom_words, source_sites, hard filters, and optional FilterRuleGroup scoring.
func ScoreAndRankCandidatesWithRules(sub store.Subscription, missingEps []int, cands []Candidate, rules *CompiledRuleSet, origLang string) []Candidate {
	maxQR := minQualityMaxRank(sub.MinQuality)
	missSet := make(map[int]bool, len(missingEps))
	for _, e := range missingEps {
		missSet[e] = true
	}
	out := make([]Candidate, 0, len(cands))
	for _, c := range cands {
		if IsJunkMediaName(c.Title) {
			continue
		}
		if !MatchSourceSiteFilter(sub.SourceSites, c) {
			continue
		}
		matchTitle := c.Title
		if strings.TrimSpace(sub.CustomWords) != "" {
			cleaned, epOff := ApplyCustomWords(c.Title, sub.CustomWords)
			if cleaned != "" && cleaned != c.Title {
				matchTitle = cleaned
				c.QualityRank = DetectQualityRank(matchTitle)
				c.HasChineseSub = DetectChineseSub(matchTitle)
				if sh, ok := ExtractSeasonHintExplicit(cleaned); ok {
					c.SeasonHint = sh
					c.HasSeasonHint = true
				}
				if parsed := ExtractEpisodes(cleaned); len(parsed) > 0 {
					c.Episodes = parsed
				}
			}
			if epOff != 0 && len(c.Episodes) > 0 {
				adj := make([]int, 0, len(c.Episodes))
				for _, ep := range c.Episodes {
					if ne := ep + epOff; ne > 0 && ne <= 2000 {
						adj = append(adj, ne)
					}
				}
				c.Episodes = adj
			}
		}
		if !MatchHardFilters(sub, matchTitle) {
			continue
		}
		if c.QualityRank == 0 && !reQuality4K.MatchString(matchTitle) {
			c.QualityRank = DetectQualityRank(matchTitle)
		}
		if c.ActivityLabel == "" {
			c.ActivityLabel = ActivityLabel(c.Seeds)
		}
		if sub.ZhOnly && !c.HasChineseSub && c.Origin != "old_share" {
			continue
		}
		if c.QualityRank > maxQR {
			continue
		}
		if c.Kind == "magnet" && sub.MinSeeds > 0 && c.Seeds >= 0 && c.Seeds < sub.MinSeeds {
			continue
		}
		evalCand := c
		evalCand.Title = matchTitle
		c.Confidence = ComputeConfidence(sub, missingEps, evalCand)
		if c.Confidence < 0.45 {
			continue
		}
		if rules != nil && !rules.Empty() {
			matched, tierIdx, _, prio := rules.Evaluate(matchTitle, origLang)
			if !matched {
				continue
			}
			c.RulePriority = prio
			c.MatchedTier = tierIdx
		} else {
			c.RulePriority = FallbackPriority(c.QualityRank, c.HasChineseSub)
		}
		// Channel cost bonus: old share > zero-traffic rapid > new cloud share > cloud magnet offline
		originScore := 0.0
		switch {
		case c.Origin == "old_share":
			originScore = 40.0
		case c.Kind == "rapid":
			originScore = 32.0
		case c.Kind == "share_guangya" || c.Kind == "share_123":
			originScore = 25.0
		default:
			originScore = 5.0
		}
		epHitCount := 0
		for _, e := range c.Episodes {
			if missSet[e] {
				epHitCount++
			}
		}
		zhBonus := 0.0
		if c.HasChineseSub {
			zhBonus = 20.0
		}
		seedScore := 0.0
		if c.Seeds > 0 {
			if c.Seeds > 100 {
				seedScore = 10.0
			} else {
				seedScore = float64(c.Seeds) / 10.0
			}
		}
		c.Score = float64(c.RulePriority)*2.0 + originScore + zhBonus + seedScore + float64(epHitCount)*5.0 + c.Confidence*10.0
		out = append(out, c)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		if out[i].RulePriority != out[j].RulePriority {
			return out[i].RulePriority > out[j].RulePriority
		}
		return out[i].QualityRank < out[j].QualityRank
	})
	return out
}
