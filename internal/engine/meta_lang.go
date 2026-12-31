package engine

import (
	"bytes"
	"context"
	"io"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/XziXmn/CloudGather/v2/internal/store"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"
)

// DefaultFallbackLanguages defines the default fallback language priority chain.
var DefaultFallbackLanguages = []string{"zh-CN", "zh-SG", "zh-HK", "zh-TW", "ja-JP"}

// MetaRuntimeOptions carries per-run metadata enhancement settings and independent data source
// toggles/proxies via context so concurrent tasks and unit tests never mutate package globals.
type MetaRuntimeOptions struct {
	TMDBAPIBase              string
	TMDBImgBase              string
	FallbackLanguages        []string
	ConvertToSimplified      bool
	BlockNonFallbackOverview bool
	PreferOriginalPoster     bool
	PinyinSortTitle          bool
	CleanCollectionSuffix    bool
	EnhancePerson            bool
	MergeSeasonCast          bool
	HideNoImageActors        bool
	DoubanFallback           bool
	EnableEpisodeGroup       bool
	LocalEpisodeGroup        bool
	CleanEpisodeName         bool

	// Independent metadata source plugin states (ext_meta_*).
	MetaSourcesApplied bool
	TMDBEnabled        bool
	BangumiEnabled     bool
	DoubanEnabled      bool
	FanartEnabled      bool
	TMDBProxyURL       string
	BangumiProxyURL    string
	DoubanProxyURL     string
	FanartProxyURL     string

	// Centralized AI settings for translation & scrape fallback (Settings -> AI).
	AIScrapeEnabled    bool
	AITranslateEnabled bool
	AIBaseURL          string
	AIAPIKey           string
	AIModel            string
	AIProxyURL         string
	AITimeoutSec       int
	AIScrapeFailCount  *atomic.Int32
}

type metaRuntimeCtxKey struct{}

// DefaultMetaRuntimeOptions returns safe backward-compatible defaults.
func DefaultMetaRuntimeOptions() MetaRuntimeOptions {
	return MetaRuntimeOptions{
		FallbackLanguages:     append([]string(nil), DefaultFallbackLanguages...),
		ConvertToSimplified:   true,
		CleanCollectionSuffix: true,
		DoubanFallback:        true,
		CleanEpisodeName:      true,
		TMDBEnabled:           true,
		BangumiEnabled:        true,
		DoubanEnabled:         true,
		FanartEnabled:         true,
	}
}

// WithMetaRuntimeOptions attaches runtime metadata enhancement options to ctx.
func WithMetaRuntimeOptions(ctx context.Context, opts MetaRuntimeOptions) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, metaRuntimeCtxKey{}, opts)
}

// MetaRuntimeFromCtx extracts runtime options from ctx or returns defaults.
func MetaRuntimeFromCtx(ctx context.Context) MetaRuntimeOptions {
	if ctx != nil {
		if opts, ok := ctx.Value(metaRuntimeCtxKey{}).(MetaRuntimeOptions); ok {
			if len(opts.FallbackLanguages) == 0 {
				opts.FallbackLanguages = append([]string(nil), DefaultFallbackLanguages...)
			}
			return opts
		}
	}
	return DefaultMetaRuntimeOptions()
}

// BuildMetaRuntimeOptions merges SystemSettings and plugin config map into MetaRuntimeOptions.
func BuildMetaRuntimeOptions(sys store.SystemSettings, cfg map[string]any) MetaRuntimeOptions {
	opts := DefaultMetaRuntimeOptions()
	rawAPI := strings.TrimSpace(sys.TmdbAPIBaseURL)
	if v := cfgNonEmptyStr(cfg, "tmdbApiBaseUrl", ""); v != "" {
		rawAPI = v
	}
	if norm, err := NormalizeTMDBAPIBase(rawAPI); err == nil {
		opts.TMDBAPIBase = norm
	}

	rawImg := strings.TrimSpace(sys.TmdbImgBaseURL)
	if v := cfgNonEmptyStr(cfg, "tmdbImgBaseUrl", ""); v != "" {
		rawImg = v
	}
	if norm, err := NormalizeTMDBImgBase(rawImg); err == nil {
		opts.TMDBImgBase = norm
	}

	if cfg != nil {
		if rawFB := cfgNonEmptyStr(cfg, "fallbackLanguages", ""); rawFB != "" {
			if parsed := ParseFallbackLanguages(rawFB); len(parsed) > 0 {
				opts.FallbackLanguages = parsed
			}
		} else if arr, ok := cfg["fallbackLanguages"].([]string); ok && len(arr) > 0 {
			opts.FallbackLanguages = ParseFallbackLanguages(strings.Join(arr, ","))
		} else if arrAny, ok := cfg["fallbackLanguages"].([]any); ok && len(arrAny) > 0 {
			var parts []string
			for _, it := range arrAny {
				if s, ok := it.(string); ok {
					parts = append(parts, s)
				}
			}
			if parsed := ParseFallbackLanguages(strings.Join(parts, ",")); len(parsed) > 0 {
				opts.FallbackLanguages = parsed
			}
		}
		opts.ConvertToSimplified = cfgBool(cfg, "convertToSimplified", opts.ConvertToSimplified)
		opts.BlockNonFallbackOverview = cfgBool(cfg, "blockNonFallbackOverview", opts.BlockNonFallbackOverview)
		opts.PreferOriginalPoster = cfgBool(cfg, "preferOriginalPoster", opts.PreferOriginalPoster)
		opts.PinyinSortTitle = cfgBool(cfg, "pinyinSortTitle", opts.PinyinSortTitle)
		opts.CleanCollectionSuffix = cfgBool(cfg, "cleanCollectionSuffix", opts.CleanCollectionSuffix)
		opts.EnhancePerson = cfgBool(cfg, "enhancePerson", opts.EnhancePerson)
		opts.MergeSeasonCast = cfgBool(cfg, "mergeSeasonCast", opts.MergeSeasonCast)
		opts.HideNoImageActors = cfgBool(cfg, "hideNoImageActors", opts.HideNoImageActors)
		opts.DoubanFallback = cfgBool(cfg, "doubanFallback", opts.DoubanFallback)
		opts.EnableEpisodeGroup = cfgBool(cfg, "enableEpisodeGroup", opts.EnableEpisodeGroup)
		opts.LocalEpisodeGroup = cfgBool(cfg, "localEpisodeGroup", opts.LocalEpisodeGroup)
		opts.CleanEpisodeName = cfgBool(cfg, "cleanEpisodeName", opts.CleanEpisodeName)
	}
	opts.AIScrapeEnabled = cfgBool(cfg, "aiScrape", sys.MetaAIScrapeEnabled)
	opts.AITranslateEnabled = cfgBool(cfg, "aiFallback", sys.MetaAITranslateEnabled)
	opts.AIBaseURL = strings.TrimSpace(sys.MetaAIBaseURL)
	opts.AIAPIKey = strings.TrimSpace(sys.MetaAIAPIKey)
	opts.AIModel = strings.TrimSpace(sys.MetaAIModel)
	opts.AIProxyURL = ResolveAIProxyURL(sys)
	opts.AITimeoutSec = int(ResolveAITimeout(sys) / time.Second)
	opts.AIScrapeFailCount = new(atomic.Int32)
	return opts
}

func validateTMDBAltURL(raw string) (*url.URL, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, nil
	}
	u, err := url.Parse(s)
	if err != nil {
		return nil, err
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, errInvalidTMDBURL("仅支持 http/https 协议")
	}
	if u.User != nil {
		return nil, errInvalidTMDBURL("禁止包含用户名或密码凭据")
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" {
		return nil, errInvalidTMDBURL("缺少主机名")
	}
	if isCloudMetadataHost(host) {
		return nil, errInvalidTMDBURL("禁止指向云元数据地址")
	}
	u.RawQuery = ""
	u.Fragment = ""
	return u, nil
}

type invalidTMDBURLError string

func (e invalidTMDBURLError) Error() string { return "替代 TMDB 地址无效：" + string(e) }
func errInvalidTMDBURL(msg string) error    { return invalidTMDBURLError(msg) }

// NormalizeTMDBAPIBase validates and normalizes an alternative TMDB API root URL (without trailing / or /3).
func NormalizeTMDBAPIBase(raw string) (string, error) {
	u, err := validateTMDBAltURL(raw)
	if err != nil || u == nil {
		return "", err
	}
	p := strings.TrimRight(u.Path, "/")
	p = strings.TrimSuffix(p, "/3")
	u.Path = strings.TrimRight(p, "/")
	return strings.TrimRight(u.String(), "/"), nil
}

// NormalizeTMDBImgBase validates and normalizes an alternative TMDB image base URL (ending with /t/p).
func NormalizeTMDBImgBase(raw string) (string, error) {
	u, err := validateTMDBAltURL(raw)
	if err != nil || u == nil {
		return "", err
	}
	p := strings.TrimRight(u.Path, "/")
	if !strings.HasSuffix(p, "/t/p") {
		p = p + "/t/p"
	}
	u.Path = p
	return strings.TrimRight(u.String(), "/"), nil
}

// ParseFallbackLanguages splits a comma/semicolon-separated language list while preserving order.
func ParseFallbackLanguages(raw string) []string {
	s := strings.ReplaceAll(raw, "；", ",")
	s = strings.ReplaceAll(s, ";", ",")
	s = strings.ReplaceAll(s, "，", ",")
	seen := make(map[string]bool)
	var out []string
	for _, part := range strings.Split(s, ",") {
		p := strings.TrimSpace(part)
		if p == "" {
			continue
		}
		key := strings.ToLower(p)
		if seen[key] {
			continue
		}
		seen[key] = true
		// Canonicalize xx-YY casing when standard two-part tag.
		if idx := strings.IndexAny(p, "-_"); idx > 0 && idx < len(p)-1 {
			p = strings.ToLower(p[:idx]) + "-" + strings.ToUpper(p[idx+1:])
		} else {
			p = strings.ToLower(p)
		}
		out = append(out, p)
	}
	return out
}

// resolveMetaSourceProxy picks an independent per-source proxy, falling back to globalProxy when useProxy is enabled.
func resolveMetaSourceProxy(globalProxy string, cfg map[string]any, defaultUseProxy bool) string {
	if custom := cfgNonEmptyStr(cfg, "proxyUrl", ""); custom != "" {
		return custom
	}
	if cfgBool(cfg, "useProxy", defaultUseProxy) {
		return strings.TrimSpace(globalProxy)
	}
	return ""
}

// ApplyMetaSourcePlugins applies independent metadata source plugin flags (ext_meta_*) onto opts.
func ApplyMetaSourcePlugins(opts *MetaRuntimeOptions, sys store.SystemSettings, plugins []store.PluginItem) {
	if opts == nil || len(plugins) == 0 {
		return
	}
	foundAny := false
	for _, pl := range plugins {
		switch pl.ID {
		case "ext_meta_tmdb":
			foundAny = true
			opts.TMDBEnabled = pl.Enabled
			opts.TMDBProxyURL = resolveMetaSourceProxy(sys.ProxyURL, pl.Config, true)
			if opts.TMDBAPIBase == "" {
				if raw := cfgNonEmptyStr(pl.Config, "tmdbApiBaseUrl", ""); raw != "" {
					if norm, err := NormalizeTMDBAPIBase(raw); err == nil {
						opts.TMDBAPIBase = norm
					}
				}
			}
			if opts.TMDBImgBase == "" {
				if raw := cfgNonEmptyStr(pl.Config, "tmdbImgBaseUrl", ""); raw != "" {
					if norm, err := NormalizeTMDBImgBase(raw); err == nil {
						opts.TMDBImgBase = norm
					}
				}
			}
		case "ext_meta_bangumi":
			foundAny = true
			opts.BangumiEnabled = pl.Enabled
			opts.BangumiProxyURL = resolveMetaSourceProxy(sys.ProxyURL, pl.Config, true)
		case "ext_meta_douban":
			foundAny = true
			opts.DoubanEnabled = pl.Enabled
			opts.DoubanProxyURL = resolveMetaSourceProxy(sys.ProxyURL, pl.Config, false)
			if !pl.Enabled || !cfgBool(pl.Config, "fallbackOnMissingZh", true) {
				opts.DoubanFallback = false
			}
		case "ext_meta_fanart":
			foundAny = true
			opts.FanartEnabled = pl.Enabled
			opts.FanartProxyURL = resolveMetaSourceProxy(sys.ProxyURL, pl.Config, true)
		}
	}
	if foundAny {
		opts.MetaSourcesApplied = true
	}
}

// BuildMetaRuntimeOptionsWithPlugins builds runtime metadata options enriched with ext_meta_* plugin states.
func BuildMetaRuntimeOptionsWithPlugins(sys store.SystemSettings, scrapeCfg map[string]any, plugins []store.PluginItem) MetaRuntimeOptions {
	opts := BuildMetaRuntimeOptions(sys, scrapeCfg)
	ApplyMetaSourcePlugins(&opts, sys, plugins)
	return opts
}

// MetaSourceProxy resolves the effective proxy URL for a given metadata provider from ctx.
func MetaSourceProxy(ctx context.Context, provider, fallbackProxy string) string {
	opts := MetaRuntimeFromCtx(ctx)
	if !opts.MetaSourcesApplied {
		return fallbackProxy
	}
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "tmdb":
		return opts.TMDBProxyURL
	case "bangumi":
		return opts.BangumiProxyURL
	case "douban":
		return opts.DoubanProxyURL
	case "fanart":
		return opts.FanartProxyURL
	default:
		return fallbackProxy
	}
}

// ParseEpisodeRefreshScope parses comma-separated EpisodeRefreshScope flags.
func ParseEpisodeRefreshScope(raw string) map[string]bool {
	out := make(map[string]bool)
	s := strings.ReplaceAll(raw, "，", ",")
	s = strings.ReplaceAll(s, ";", ",")
	for _, part := range strings.Split(s, ",") {
		k := strings.ToLower(strings.TrimSpace(part))
		if k != "" {
			out[k] = true
		}
	}
	if len(out) == 0 && strings.TrimSpace(raw) == "" {
		out["nooverview"] = true
		out["noimage"] = true
	}
	return out
}

/* ---------------- Language utility ---------------- */

var (
	reLangEnglish          = regexp.MustCompile(`^[\x00-\x7F]+$`)
	reLangChinese          = regexp.MustCompile(`[\x{4E00}-\x{9FFF}]`)
	reLangJapanese         = regexp.MustCompile(`[\x{3040}-\x{30FF}]`)
	reLangKorean           = regexp.MustCompile(`[\x{AC00}-\x{D7A3}]`)
	reDefaultEnEpisode     = regexp.MustCompile(`(?i)^Episode\s*\d+$`)
	reDefaultEpShort       = regexp.MustCompile(`(?i)^EP?\s*\d+$`)
	reDefaultZhEpisode     = regexp.MustCompile(`^第\s*\d+\s*集$`)
	reDefaultJaEpisode     = regexp.MustCompile(`^第\s*\d+\s*話$`)
	reDefaultColSuffix     = regexp.MustCompile(`(?:\s*[（(]系列[）)])+$`)
	reCleanPersonSpaces    = regexp.MustCompile(`\s+`)
	reCleanEpisodePolluted = regexp.MustCompile(`(\.)(?:[sS][0-9]+[eE][0-9]+|[sS][0-9]+[xX][0-9]+|[sS][0-9]+[-_][0-9]+|第[0-9一二三四五六七八九十百]+集)(?:\s*|$)`)
)

// IsEnglishText reports whether input is strictly ASCII text.
func IsEnglishText(input string) bool {
	return input != "" && reLangEnglish.MatchString(input)
}

// IsChineseText reports whether input contains Han characters and no Japanese kana (excluding middle dot ・).
func IsChineseText(input string) bool {
	if input == "" {
		return false
	}
	cleaned := strings.ReplaceAll(input, "\u30FB", "")
	return reLangChinese.MatchString(input) && !reLangJapanese.MatchString(cleaned)
}

// IsJapaneseText reports whether input contains Japanese hiragana/katakana (excluding middle dot ・).
func IsJapaneseText(input string) bool {
	if input == "" {
		return false
	}
	cleaned := strings.ReplaceAll(input, "\u30FB", "")
	return reLangJapanese.MatchString(cleaned)
}

// IsChineseJapaneseText reports whether input contains Han or Japanese kana.
func IsChineseJapaneseText(input string) bool {
	if input == "" {
		return false
	}
	cleaned := strings.ReplaceAll(input, "\u30FB", "")
	return reLangChinese.MatchString(input) || reLangJapanese.MatchString(cleaned)
}

// IsKoreanText reports whether input contains Hangul syllables.
func IsKoreanText(input string) bool {
	return input != "" && reLangKorean.MatchString(input)
}

// GetLanguageByTitle detects primary text language in order: ja -> ko -> zh -> en.
func GetLanguageByTitle(input string) string {
	s := strings.TrimSpace(input)
	if s == "" {
		return ""
	}
	switch {
	case IsJapaneseText(s):
		return "ja"
	case IsKoreanText(s):
		return "ko"
	case IsChineseText(s):
		return "zh"
	default:
		return "en"
	}
}

// IsDefaultEpisodeTitle matches placeholder titles like "Episode 12", "EP05", "第 12 集", "第 12 話".
func IsDefaultEpisodeTitle(input string) bool {
	s := strings.TrimSpace(input)
	if s == "" {
		return true
	}
	return reDefaultEnEpisode.MatchString(s) ||
		reDefaultZhEpisode.MatchString(s) ||
		reDefaultJaEpisode.MatchString(s) ||
		reDefaultEpShort.MatchString(s)
}

// CleanPersonName strips spaces inside CJK/Korean names while preserving ASCII names cleanly.
func CleanPersonName(input string) string {
	s := strings.TrimSpace(input)
	if s == "" {
		return ""
	}
	if IsChineseJapaneseText(s) || IsKoreanText(s) {
		return reCleanPersonSpaces.ReplaceAllString(s, "")
	}
	return s
}

// CleanEpisodeName strips polluted ".S01E01" / ".1x01" / ".第01集" fragments from episode titles.
func CleanEpisodeName(input string) string {
	s := strings.TrimSpace(input)
	if s == "" {
		return ""
	}
	cleaned := strings.TrimSpace(reCleanEpisodePolluted.ReplaceAllString(s, ""))
	if cleaned == "" {
		return s
	}
	return cleaned
}

// RemoveDefaultCollectionSuffix removes trailing "（系列）" / "(系列)" from TMDB collection names.
func RemoveDefaultCollectionSuffix(input string) string {
	s := strings.TrimSpace(input)
	if s == "" {
		return ""
	}
	return strings.TrimSpace(reDefaultColSuffix.ReplaceAllString(s, ""))
}

// IsOverviewAllowedByFallback checks whether overview language falls within fallbackLangs primary codes.
func IsOverviewAllowedByFallback(overview string, fallbackLangs []string) bool {
	s := strings.TrimSpace(overview)
	if s == "" {
		return true
	}
	if len(fallbackLangs) == 0 {
		fallbackLangs = DefaultFallbackLanguages
	}
	detected := GetLanguageByTitle(s)
	if detected == "" {
		return true
	}
	for _, lang := range fallbackLangs {
		if primaryLangCode(lang) == detected {
			return true
		}
	}
	return false
}

/* ---------------- Traditional -> Simplified Chinese (pure Go) ---------------- */

var tradToSimpReplacer = strings.NewReplacer(
	// Multi-character media/common phrases first to avoid mis-conversion.
	"臺灣", "台湾",
	"台灣", "台湾",
	"紀錄", "纪录",
	"計畫", "计划",
	"發佈", "发布",
	"預告", "预告",
	"動畫", "动画",
	"影集", "剧集",
	"電影", "电影",
	"電視", "电视",
	"連續劇", "连续剧",
	"綜藝", "综艺",
	"製作", "制作",
	"導演", "导演",
	"編劇", "编剧",
	"演員", "演员",
	"字幕組", "字幕组",
	"雙語", "双语",
	"國語", "国语",
	"粵語", "粤语",
	"繁體", "繁体",
	"簡體", "简体",
	"藍光", "蓝光",
	"高清畫質", "高清画质",
	"杜比視界", "杜比视界",
	"全景聲", "全景声",
	"特別篇", "特别篇",
	"最終季", "最终季",
	"慶餘年", "庆余年",
	"龍門鏢局", "龙门镖局",
	"裏世界", "里世界",
	"皇后", "皇后",
	"以後", "以后",
	"之後", "之后",
	"背後", "背后",
	"然後", "然后",
	"最後", "最后",
	"發現", "发现",
	"發展", "发展",
	"頭髮", "头发",
	"白髮", "白发",
	"黑髮", "黑发",
	"長髮", "长发",
	"短髮", "短发",
	"乾燥", "干燥",
	"乾淨", "干净",
	"聯繫", "联系",
	"關係", "关系",
	"系列", "系列",
	"複雜", "复杂",
	"複製", "复制",
	"回復", "回复",
	"恢復", "恢复",
	"重複", "重复",
)

var tradToSimpRuneMap = map[rune]rune{
	'萬': '万', '與': '与', '專': '专', '業': '业', '叢': '丛', '東': '东', '絲': '丝', '丟': '丢',
	'兩': '两', '嚴': '严', '喪': '丧', '個': '个', '豐': '丰', '臨': '临', '為': '为', '麗': '丽',
	'舉': '举', '麼': '么', '義': '义', '烏': '乌', '樂': '乐', '喬': '乔', '習': '习', '鄉': '乡',
	'書': '书', '買': '买', '亂': '乱', '爭': '争', '於': '于', '虧': '亏', '雲': '云', '亞': '亚',
	'產': '产', '畝': '亩', '親': '亲', '億': '亿', '僅': '仅', '從': '从', '侖': '仑', '倉': '仓',
	'儀': '仪', '們': '们', '價': '价', '眾': '众', '優': '优', '夥': '伙', '會': '会', '傳': '传',
	'傷': '伤', '倫': '伦', '偽': '伪', '伯': '伯', '體': '体', '餘': '余', '傭': '佣', '俠': '侠',
	'偵': '侦', '側': '侧', '僑': '侨', '倆': '俩', '備': '备', '債': '债', '傾': '倾', '兒': '儿',
	'兌': '兑', '黨': '党', '蘭': '兰', '關': '关', '興': '兴', '養': '养', '獸': '兽', '內': '内',
	'冊': '册', '寫': '写', '軍': '军', '農': '农', '衝': '冲', '決': '决', '況': '况', '凍': '冻',
	'淨': '净', '準': '准', '涼': '凉', '減': '减', '幾': '几', '鳳': '凤', '憑': '凭', '凱': '凯',
	'擊': '击', '劃': '划', '劉': '刘', '則': '则', '剛': '刚', '創': '创', '刪': '删', '別': '别',
	'刮': '刮', '劑': '剂', '劇': '剧', '勸': '劝', '辦': '办', '務': '务', '動': '动', '勵': '励',
	'勁': '劲', '勞': '劳', '勢': '势', '勳': '勋', '區': '区', '醫': '医', '華': '华', '協': '协',
	'單': '单', '賣': '卖', '盧': '卢', '衛': '卫', '卻': '却', '廠': '厂', '廳': '厅', '歷': '历',
	'厲': '厉', '壓': '压', '厭': '厌', '廁': '厕', '縣': '县', '參': '参', '雙': '双', '發': '发',
	'變': '变', '敘': '叙', '疊': '叠', '葉': '叶', '號': '号', '嘆': '叹', '嗎': '吗', '聽': '听',
	'啟': '启', '吳': '吴', '吸': '吸', '員': '员', '嚇': '吓', '響': '响', '啞': '哑', '問': '问',
	'團': '团', '園': '园', '圍': '围', '國': '国', '圖': '图', '圓': '圆', '聖': '圣', '場': '场',
	'壞': '坏', '塊': '块', '堅': '坚', '壇': '坛', '壩': '坝', '墊': '垫', '壁': '壁', '壯': '壮',
	'聲': '声', '處': '处', '復': '复', '夠': '够', '頭': '头', '誇': '夸', '夾': '夹', '奪': '夺',
	'奮': '奋', '獎': '奖', '奧': '奥', '婦': '妇', '媽': '妈', '嬌': '娇', '娛': '娱', '嬰': '婴',
	'孫': '孙', '學': '学', '寧': '宁', '寶': '宝', '實': '实', '寵': '宠', '審': '审', '憲': '宪',
	'宮': '宫', '寬': '宽', '賓': '宾', '對': '对', '尋': '寻', '導': '导', '壽': '寿', '將': '将',
	'爾': '尔', '塵': '尘', '嘗': '尝', '堯': '尧', '尷': '尴', '屍': '尸', '盡': '尽', '層': '层',
	'屆': '届', '屬': '属', '崗': '岗', '島': '岛', '嶺': '岭', '嶽': '岳', '歲': '岁', '幣': '币',
	'帥': '帅', '師': '师', '帳': '帐', '帶': '带', '幀': '帧', '幫': '帮', '廢': '废', '廣': '广',
	'慶': '庆', '庫': '库', '應': '应', '廟': '庙', '龐': '庞', '開': '开', '異': '异', '棄': '弃',
	'張': '张', '彌': '弥', '彎': '弯', '彈': '弹', '強': '强', '歸': '归', '當': '当', '錄': '录',
	'彙': '汇', '影': '影', '徹': '彻', '徑': '径', '後': '后', '憶': '忆', '態': '态', '懷': '怀',
	'總': '总', '戀': '恋', '懇': '恳', '惡': '恶', '惱': '恼', '驚': '惊', '懼': '惧', '慘': '惨',
	'懲': '惩', '慣': '惯', '戲': '戏', '戰': '战', '戶': '户', '執': '执', '擴': '扩', '掃': '扫',
	'揚': '扬', '擾': '扰', '撫': '抚', '搶': '抢', '護': '护', '報': '报', '擔': '担', '擬': '拟',
	'擁': '拥', '擇': '择', '掛': '挂', '擋': '挡', '掙': '挣', '揮': '挥', '損': '损', '換': '换',
	'據': '据', '擺': '摆', '攤': '摊', '敵': '敌', '數': '数', '齋': '斋', '斬': '斩', '斷': '断',
	'舊': '旧', '時': '时', '曉': '晓', '暫': '暂', '術': '术', '機': '机', '殺': '杀', '雜': '杂',
	'權': '权', '來': '来', '楊': '杨', '極': '极', '構': '构', '標': '标', '樹': '树', '橋': '桥',
	'檢': '检', '檔': '档', '欄': '栏', '歡': '欢', '歐': '欧', '殲': '歼', '殘': '残', '毀': '毁',
	'畢': '毕', '氣': '气', '漢': '汉', '匯': '汇', '湯': '汤', '溝': '沟', '沒': '没', '潔': '洁',
	'潛': '潜', '漁': '渔', '溫': '温', '測': '测', '港': '港', '滿': '满', '演': '演', '滾': '滚',
	'滅': '灭', '燈': '灯', '靈': '灵', '災': '灾', '點': '点', '煉': '炼', '爛': '烂', '煩': '烦',
	'熱': '热', '愛': '爱', '爺': '爷', '牆': '墙', '牽': '牵', '犧': '牺', '獨': '独', '獄': '狱',
	'獵': '猎', '獻': '献', '瑪': '玛', '現': '现', '環': '环', '瓊': '琼', '電': '电', '畫': '画',
	'暢': '畅', '瘋': '疯', '癡': '痴', '證': '证', '癥': '症', '療': '疗', '監': '监', '盤': '盘',
	'睜': '睁', '碼': '码', '確': '确', '離': '离', '種': '种', '積': '积', '稱': '称', '穩': '稳',
	'窮': '穷', '窩': '窝', '競': '竞', '筆': '笔', '籌': '筹', '簡': '简', '簽': '签', '範': '范',
	'類': '类', '緊': '紧', '糾': '纠', '紅': '红', '約': '约', '級': '级', '紀': '纪', '純': '纯',
	'紙': '纸', '紋': '纹', '線': '线', '組': '组', '細': '细', '終': '终', '結': '结', '絕': '绝',
	'統': '统', '經': '经', '綜': '综', '綠': '绿', '維': '维', '綱': '纲', '網': '网', '羅': '罗',
	'罰': '罚', '罷': '罢', '聯': '联', '聰': '聪', '肅': '肃', '膽': '胆', '腳': '脚', '腦': '脑',
	'臉': '脸', '騰': '腾', '藝': '艺', '節': '节', '莊': '庄', '著': '著', '藍': '蓝', '藏': '藏',
	'虛': '虚', '蟲': '虫', '裝': '装', '裡': '里', '補': '补', '製': '制', '複': '复', '見': '见',
	'規': '规', '視': '视', '覺': '觉', '覽': '览', '觀': '观', '計': '计', '訊': '讯', '討': '讨',
	'訓': '训', '記': '记', '設': '设', '許': '许', '訴': '诉', '診': '诊', '評': '评', '詞': '词',
	'詢': '询', '試': '试', '詩': '诗', '話': '话', '該': '该', '詳': '详', '語': '语', '誤': '误',
	'說': '说', '讀': '读', '誰': '谁', '課': '课', '調': '调', '談': '谈', '請': '请', '論': '论',
	'謎': '谜', '謝': '谢', '謹': '谨', '讓': '让', '讚': '赞', '負': '负', '財': '财', '責': '责',
	'貨': '货', '質': '质', '販': '贩', '貧': '贫', '賞': '赏', '賠': '赔', '賦': '赋', '賭': '赌',
	'賴': '赖', '賺': '赚', '賽': '赛', '贏': '赢', '趕': '赶', '趙': '赵', '趨': '趋', '車': '车',
	'軌': '轨', '軒': '轩', '軟': '软', '較': '较', '載': '载', '輝': '辉', '輩': '辈', '輸': '输',
	'邊': '边', '過': '过', '達': '达', '違': '违', '遙': '遥', '遠': '远', '適': '适', '選': '选',
	'遺': '遗', '還': '还', '這': '这', '進': '进', '連': '连', '遲': '迟', '遷': '迁', '鄰': '邻',
	'鄭': '郑', '釋': '释', '野': '野', '鑑': '鉴', '針': '针', '釣': '钓', '鈴': '铃', '銀': '银',
	'鋪': '铺', '銷': '销', '鎖': '锁', '錶': '表', '鋼': '钢', '錯': '错', '錢': '钱', '錦': '锦',
	'鎮': '镇', '鏡': '镜', '鏢': '镖', '長': '长', '門': '门', '閃': '闪', '閉': '闭', '間': '间',
	'鬧': '闹', '聞': '闻', '閣': '阁', '閱': '阅', '陣': '阵', '陰': '阴', '陳': '陈', '陸': '陆',
	'際': '际', '險': '险', '隨': '随', '隱': '隐', '難': '难', '雞': '鸡', '霸': '霸', '靜': '静',
	'面': '面', '頁': '页', '項': '项', '順': '顺', '須': '须', '預': '预', '領': '领', '題': '题',
	'顏': '颜', '顧': '顾', '顯': '显', '風': '风', '飛': '飞', '飾': '饰', '館': '馆', '首': '首',
	'香': '香', '馬': '马', '馳': '驰', '驅': '驱', '驗': '验', '高': '高', '魚': '鱼', '鮮': '鲜',
	'鳥': '鸟', '鳴': '鸣', '鴻': '鸿', '麥': '麦', '黃': '黄', '黑': '黑', '齊': '齐', '齒': '齿',
	'龍': '龙', '龜': '龟', '臺': '台', '夢': '梦', '無': '无', '劍': '剑', '緣': '缘', '魂': '魂',
	'淚': '泪', '貓': '猫', '豬': '猪', '鷹': '鹰', '狼': '狼', '誌': '志', '蹤': '踪', '織': '织',
	'綁': '绑', '繩': '绳', '繼': '继', '續': '续', '纏': '缠', '罪': '罪', '置': '置', '藥': '药',
	'蘇': '苏', '營': '营', '獲': '获', '薦': '荐', '薩': '萨', '蓮': '莲', '葬': '葬', '蒙': '蒙',
	'蓋': '盖', '訪': '访', '識': '识', '譯': '译', '貴': '贵', '費': '费', '賀': '贺', '資': '资',
	'賜': '赐', '贊': '赞', '躍': '跃', '輯': '辑', '轉': '转', '輪': '轮', '輕': '轻', '辭': '辞',
	'辯': '辩', '鐵': '铁', '銅': '铜', '鑰': '钥', '鋒': '锋', '鍛': '锻', '鐘': '钟', '陽': '阳',
	'階': '阶', '霧': '雾', '露': '露', '頂': '顶', '顆': '颗', '願': '愿', '飯': '饭', '騙': '骗',
	'鬱': '郁', '灣': '湾', '濟': '济', '濱': '滨', '澤': '泽', '滬': '沪', '淺': '浅', '濁': '浊',
	'濃': '浓', '濕': '湿', '爐': '炉', '燦': '灿', '燭': '烛', '爆': '爆', '盜': '盗', '禮': '礼',
	'神': '神', '禱': '祷', '禍': '祸', '福': '福', '稅': '税', '築': '筑', '簾': '帘', '籃': '篮',
	'糧': '粮', '系': '系', '納': '纳', '絡': '络', '給': '给', '編': '编', '練': '练', '縮': '缩',
	'縫': '缝', '職': '职', '膚': '肤', '膠': '胶', '艙': '舱', '艦': '舰', '蠟': '蜡', '蝕': '蚀',
	'襲': '袭', '警': '警', '講': '讲', '贈': '赠', '邁': '迈', '鍾': '钟', '隊': '队', '麵': '面',
}

// ConvertTraditionalToSimplified converts common Traditional Chinese media text into Simplified Chinese.
func ConvertTraditionalToSimplified(s string) string {
	if s == "" || !reLangChinese.MatchString(s) {
		return s
	}
	step1 := tradToSimpReplacer.Replace(s)
	var b strings.Builder
	b.Grow(len(step1))
	for _, r := range step1 {
		if sr, ok := tradToSimpRuneMap[r]; ok {
			b.WriteRune(sr)
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

/* ---------------- Pinyin Initials (GB2312 level-1 table + extra Han map) ---------------- */

var extraPinyinInitials = map[rune]byte{
	'慶': 'q', '餘': 'y', '龍': 'l', '門': 'm', '鏢': 'b', '風': 'f', '雲': 'y', '夢': 'm',
	'劍': 'j', '俠': 'x', '戰': 'z', '紀': 'j', '無': 'w', '極': 'j', '雙': 's', '語': 'y',
	'繁': 'f', '體': 't', '話': 'h', '導': 'd', '製': 'z', '畫': 'h', '質': 'z', '藍': 'l',
	'萬': 'w', '與': 'y', '為': 'w', '這': 'z', '個': 'g', '時': 's', '間': 'j', '機': 'j',
	'會': 'h', '開': 'k', '關': 'g', '發': 'f', '現': 'x', '實': 's', '際': 'j', '經': 'j',
	'歷': 'l', '點': 'd', '線': 'x', '類': 'l', '專': 'z', '題': 't', '總': 'z', '結': 'j',
	'劇': 'j', '電': 'd', '視': 's', '傳': 'c', '說': 's', '愛': 'a', '國': 'g', '臺': 't',
	'灣': 'w', '裡': 'l', '後': 'h', '書': 's', '髮': 'f', '蓮': 'l', '芙': 'f', '莉': 'l',
	'葬': 'z', '送': 's', '丘': 'q', '砂': 's', '花': 'h', '瑯': 'l', '琊': 'y', '甄': 'z',
	'嬛': 'h', '羋': 'm', '熹': 'x', '妃': 'f', '鶴': 'h', '唳': 'l', '華': 'h', '亭': 't',
	'長': 'c', '安': 'a', '十': 's', '二': 'e', '辰': 'c',
}

func gb2312Initial(r rune) byte {
	if ch, ok := extraPinyinInitials[r]; ok {
		return ch
	}
	sr := r
	if mapped, ok := tradToSimpRuneMap[r]; ok {
		sr = mapped
	}
	if ch, ok := extraPinyinInitials[sr]; ok {
		return ch
	}
	enc := transform.NewReader(bytes.NewReader([]byte(string(sr))), simplifiedchinese.GB18030.NewEncoder())
	out, err := io.ReadAll(enc)
	if err != nil || len(out) != 2 {
		return 0
	}
	code := int(out[0])*256 + int(out[1])
	switch {
	case code < 0xB0A1 || code > 0xD7F9:
		return 0
	case code <= 0xB0C4:
		return 'a'
	case code <= 0xB2C0:
		return 'b'
	case code <= 0xB4ED:
		return 'c'
	case code <= 0xB6E9:
		return 'd'
	case code <= 0xB7A1:
		return 'e'
	case code <= 0xB8C0:
		return 'f'
	case code <= 0xB9FD:
		return 'g'
	case code <= 0xBBF6:
		return 'h'
	case code <= 0xBFA5:
		return 'j'
	case code <= 0xC0AB:
		return 'k'
	case code <= 0xC2E7:
		return 'l'
	case code <= 0xC4C2:
		return 'm'
	case code <= 0xC5B5:
		return 'n'
	case code <= 0xC5BD:
		return 'o'
	case code <= 0xC6D9:
		return 'p'
	case code <= 0xC8BA:
		return 'q'
	case code <= 0xC8F5:
		return 'r'
	case code <= 0xCBF9:
		return 's'
	case code <= 0xCDD9:
		return 't'
	case code <= 0xCEF3:
		return 'w'
	case code <= 0xD1B8:
		return 'x'
	case code <= 0xD4D0:
		return 'y'
	default:
		return 'z'
	}
}

// ToPinyinInitials converts Han characters into lowercase pinyin initials while preserving ASCII alphanumerics.
func ToPinyinInitials(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
			continue
		}
		if r >= 'A' && r <= 'Z' {
			b.WriteRune(unicode.ToLower(r))
			continue
		}
		if unicode.Is(unicode.Han, r) {
			if ch := gb2312Initial(r); ch != 0 {
				b.WriteByte(ch)
			}
		}
	}
	return b.String()
}

// BuildPinyinSortTitle generates a pinyin-initial sort title ("qyn 庆余年") for titles containing Han characters.
func BuildPinyinSortTitle(title string) string {
	t := strings.TrimSpace(title)
	if t == "" || !reLangChinese.MatchString(t) {
		return ""
	}
	initials := ToPinyinInitials(t)
	if initials == "" {
		return ""
	}
	return initials + " " + t
}

var sharedMetaEnhanceKeys = []string{
	"tmdbApiBaseUrl",
	"tmdbImgBaseUrl",
	"fallbackLanguages",
	"convertToSimplified",
	"blockNonFallbackOverview",
	"preferOriginalPoster",
	"pinyinSortTitle",
	"cleanCollectionSuffix",
	"enhancePerson",
	"mergeSeasonCast",
	"hideNoImageActors",
	"doubanFallback",
	"enableEpisodeGroup",
	"localEpisodeGroup",
	"cleanEpisodeName",
}

// inheritMetaEnhanceConfig copies shared metadata enhancement flags from ext_scrape into
// ext_complete / ext_zh config maps when not explicitly overridden.
func inheritMetaEnhanceConfig(dst, src map[string]any) {
	if dst == nil || src == nil {
		return
	}
	for _, k := range sharedMetaEnhanceKeys {
		if _, exists := dst[k]; exists {
			continue
		}
		if v, ok := src[k]; ok {
			dst[k] = v
		}
	}
}
