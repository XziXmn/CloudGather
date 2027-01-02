package sub

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

// BuiltinRuleSpec describes one MoviePilot-compatible media filter rule token.
type BuiltinRuleSpec struct {
	Name        string `json:"name"`
	Label       string `json:"label"`
	Category    string `json:"category"` // resolution|source|codec|effect|subtitle|audio
	Description string `json:"description"`
	include     *regexp.Regexp
	exclude     *regexp.Regexp
	checkZhLang bool
}

// BuiltinRuleSpecs holds the 21 film/TV rule tokens (excluding PT-only FREE/GZ).
var BuiltinRuleSpecs = []BuiltinRuleSpec{
	{Name: "4K", Label: "4K", Category: "resolution", Description: "4K / 2160P / HD4K / UHD", include: regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9])(?:4k|2160p|hd4k|x2160|uhd|ultrahd)(?:$|[^A-Za-z0-9])`)},
	{Name: "1080P", Label: "1080P", Category: "resolution", Description: "1080P / 1080i / FHD / x1080", include: regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9])(?:1080[pi]|fhd|hd1080|x1080)(?:$|[^A-Za-z0-9])`)},
	{Name: "720P", Label: "720P", Category: "resolution", Description: "720P / 720i / x720", include: regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9])(?:720[pi]|x720)(?:$|[^A-Za-z0-9])`)},
	{
		Name: "BLU", Label: "蓝光原盘", Category: "source", Description: "BluRay 原盘 / 4K原盘 / BDMV / ISO（排除 REMUX/WEB/ENCODE）",
		include: regexp.MustCompile(`(?i)(\b(?:BD25|BD50|BD66|BD100|BDMV|MiniBD)\b|\bBlu-?Ray\b.*\b(?:VC-?1|AVC|MPEG-?2)\b|\b(?:UHD|4K|2160p)\b.*\bBlu-?Ray\b.*\b(?:HEVC|H\.?265)\b|\bBlu-?Ray\b.*\b(?:UHD|4K|2160p)\b.*\b(?:HEVC|H\.?265)\b|\b(?:COMPLETE|FULL)\b.*\b(?:(?:UHD|4K|2160p)\b.*)?Blu-?Ray\b)`),
		exclude: regexp.MustCompile(`(?i)(?:\bWEB-?DL\b|\bWEB-?RIP\b|\bHDTV(?:RIP)?\b|\bREMUX\b|\bBDRip\b|\bBRRip\b|\bHDRip\b|\bENCODE\b)`),
	},
	{Name: "REMUX", Label: "REMUX", Category: "source", Description: "无损封装 REMUX", include: regexp.MustCompile(`(?i)\bREMUX\b`)},
	{Name: "BLURAY", Label: "BluRay", Category: "source", Description: "BluRay / 蓝光 压制或原盘", include: regexp.MustCompile(`(?i)(?:Blu-?Ray|蓝光)`)},
	{Name: "UHD", Label: "UHD", Category: "source", Description: "UHD / UltraHD", include: regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9])(?:UHD|UltraHD)(?:$|[^A-Za-z0-9])`)},
	{Name: "WEBDL", Label: "WEB-DL", Category: "source", Description: "WEB-DL / WEB-RIP / WEB-4K / WEB", include: regexp.MustCompile(`(?i)(?:WEB-?DL|WEB-?RIP|WEB-?4K|4K-?WEB|(?:^|[\s._\-\(\[【])WEB(?:$|[\s._\-\)\]】]))`)},
	{Name: "HDTV", Label: "HDTV", Category: "source", Description: "HDTV 电视录制", include: regexp.MustCompile(`(?i)\bHDTV\b`)},
	{Name: "H265", Label: "H.265", Category: "codec", Description: "H.265 / x265 / HEVC", include: regexp.MustCompile(`(?i)(?:[Hx]\.?265|HEVC)`)},
	{Name: "H264", Label: "H.264", Category: "codec", Description: "H.264 / x264 / AVC", include: regexp.MustCompile(`(?i)(?:[Hx]\.?264|AVC)`)},
	{Name: "AV1", Label: "AV1", Category: "codec", Description: "AV1 编码", include: regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9])AV1(?:$|[^A-Za-z0-9])`)},
	{Name: "DOLBY", Label: "杜比视界", Category: "effect", Description: "Dolby Vision / DoVi / DV / 杜比视界", include: regexp.MustCompile(`(?i)(?:Dolby[\s._-]+Vision|DOVI|(?:^|[\s._\-\(\[【&+]|\p{Han})DV(?:$|[\s._\-\)\]】&+.])|杜比视界)`)},
	{Name: "ATMOS", Label: "全景声", Category: "effect", Description: "Dolby Atmos / 全景声", include: regexp.MustCompile(`(?i)(?:Dolby[\s._+-]+Atmos|\bAtmos\b|(?:杜比)?全景[声聲])`)},
	{Name: "HDR", Label: "HDR", Category: "effect", Description: "HDR / HDR10 / HDR10+ / HDRVivid / 菁彩 / 臻彩 / EDR / HLG", include: regexp.MustCompile(`(?i)(?:(?:^|[\s._\-\(\[【&+.]|\p{Han})(?:HDR|EDR|HLG)(?:$|[\s._\-\)\]】&+.])|HDR10\+?|HDRVivid|菁彩|臻彩)`)},
	{Name: "SDR", Label: "SDR", Category: "effect", Description: "标准动态范围 SDR", include: regexp.MustCompile(`(?i)(?:^|[\s._\-\(\[【&+.]|\p{Han})SDR(?:$|[\s._\-\)\]】&+.])`)},
	{Name: "60FPS", Label: "60FPS", Category: "effect", Description: "60fps / 60帧 / 120fps / 120帧", include: regexp.MustCompile(`(?i)(?:60\s*fps|60\s*帧(?:率)?|120\s*fps|120\s*帧(?:率)?)`)},
	{Name: "3D", Label: "3D", Category: "effect", Description: "3D 立体片源", include: regexp.MustCompile(`(?i)(?:^|[\s._\-\(\[【])3D(?:$|[\s._\-\)\]】])`)},
	{Name: "CNSUB", Label: "中字", Category: "subtitle", Description: "中字 / 简繁 / 简英 / 简日 / 双语 / CHS / CHT（排除无字与 2.4GB）", checkZhLang: true},
	{Name: "SPECSUB", Label: "特效字幕", Category: "subtitle", Description: "特效字幕 / 特效", include: regexp.MustCompile(`特效`)},
	{Name: "CNVOI", Label: "国语", Category: "audio", Description: "国语 / 国配 / 国粤 / 国英 / 国日 / 国韩 / 普通话 / 台配", include: regexp.MustCompile(`(?:[国國][语語](?:配音|音轨)?|[国國]配|国粤|国英|国日|国韩|国台|普通话|台配|沪语)`)},
	{Name: "HKVOI", Label: "粤语", Category: "audio", Description: "粤语 / 粤配 / 国粤 / 粤英", include: regexp.MustCompile(`(?:粤语(?:配音|音轨)?|粤配|国粤|粤英)`)},
}

var builtinRuleMap = func() map[string]BuiltinRuleSpec {
	m := make(map[string]BuiltinRuleSpec, len(BuiltinRuleSpecs))
	for _, s := range BuiltinRuleSpecs {
		m[strings.ToUpper(s.Name)] = s
	}
	return m
}()

var (
	reStrongBLU       = regexp.MustCompile(`(?i)\b(?:BD25|BD50|BD66|BD100|BDMV|MiniBD)\b`)
	reCNBluDisc       = regexp.MustCompile(`(?i)(?:蓝光原盘|4K原盘|UHD原盘|(?:Blu-?Ray|UHD|UltraHD|2160p|1080p|原盘).*\.iso\b)`)
	reMarketingBluCmp = regexp.MustCompile(`比.{0,12}(?:蓝光|原盘)`)
	reBLUNonDisc      = regexp.MustCompile(`(?i)(?:\b[XH]\.?264\b|\b[XH]\.?265\b)`)
)

func matchBuiltin(spec BuiltinRuleSpec, title, origLang string) bool {
	if spec.checkZhLang {
		if HasExplicitNoSub(title) {
			return false
		}
		if DetectChineseSub(title) {
			return true
		}
		ol := strings.ToLower(strings.TrimSpace(origLang))
		return ol == "zh" || ol == "cn" || strings.HasPrefix(ol, "zh-")
	}
	if spec.Name == "BLU" {
		cleaned := reMarketingBluCmp.ReplaceAllString(title, " ")
		if reStrongBLU.MatchString(cleaned) || reCNBluDisc.MatchString(cleaned) {
			return spec.exclude == nil || !spec.exclude.MatchString(cleaned)
		}
		if spec.include != nil && !spec.include.MatchString(cleaned) {
			return false
		}
		if spec.exclude != nil && spec.exclude.MatchString(cleaned) {
			return false
		}
		return !reBLUNonDisc.MatchString(cleaned)
	}
	if spec.Name == "BLURAY" {
		cleaned := reMarketingBluCmp.ReplaceAllString(title, " ")
		return spec.include != nil && spec.include.MatchString(cleaned)
	}
	if spec.include != nil && !spec.include.MatchString(title) {
		return false
	}
	if spec.exclude != nil && spec.exclude.MatchString(title) {
		return false
	}
	return true
}

// FallbackPriority computes a deterministic 0..100 baseline priority when no rule group applies.
func FallbackPriority(qr int, hasZh bool) int {
	switch qr {
	case 0:
		if hasZh {
			return 100
		}
		return 80
	case 1:
		if hasZh {
			return 70
		}
		return 55
	case 2:
		if hasZh {
			return 40
		}
		return 30
	default:
		if hasZh {
			return 20
		}
		return 15
	}
}

/* ---------------- Recursive-descent Boolean Rule Parser ---------------- */

type ruleExpr interface {
	eval(title, origLang string) bool
}

type ruleAtom struct {
	spec BuiltinRuleSpec
	re   *regexp.Regexp
}

func (a ruleAtom) eval(title, origLang string) bool {
	if a.re != nil {
		return a.re.MatchString(title)
	}
	return matchBuiltin(a.spec, title, origLang)
}

type ruleNot struct{ x ruleExpr }

func (n ruleNot) eval(title, origLang string) bool { return !n.x.eval(title, origLang) }

type ruleAnd struct{ l, r ruleExpr }

func (a ruleAnd) eval(title, origLang string) bool {
	return a.l.eval(title, origLang) && a.r.eval(title, origLang)
}

type ruleOr struct{ l, r ruleExpr }

func (o ruleOr) eval(title, origLang string) bool {
	return o.l.eval(title, origLang) || o.r.eval(title, origLang)
}

type ruleToken struct {
	kind string // ATOM|AND|OR|NOT|LP|RP|EOF
	val  string
}

const (
	maxRuleStringLen  = 4096
	maxRuleLayers     = 32
	maxRuleParseDepth = 32
	maxRuleRegexLen   = 512
)

// splitRuleLayers splits a priority rule expression by top-level '>' while ignoring '>'
// inside custom "re:..." atoms (including backslash escapes, character classes, and groups).
func splitRuleLayers(src string) []string {
	var parts []string
	start := 0
	i := 0
	inRegex := false
	inCharClass := false
	groupDepth := 0
	for i < len(src) {
		if inRegex {
			c := src[i]
			if c == '\\' {
				i += 2
				continue
			}
			if inCharClass {
				if c == ']' {
					inCharClass = false
				}
				i++
				continue
			}
			if c == '[' {
				inCharClass = true
			} else if c == '(' {
				groupDepth++
			} else if c == ')' {
				if groupDepth > 0 {
					groupDepth--
				} else {
					inRegex = false
				}
			} else if groupDepth == 0 && (c == '&' || c == '|') {
				inRegex = false
			} else if groupDepth == 0 && c == '>' {
				parts = append(parts, src[start:i])
				start = i + 1
				inRegex = false
			}
			i++
			continue
		}
		if strings.HasPrefix(strings.ToLower(src[i:]), "re:") {
			inRegex = true
			inCharClass = false
			groupDepth = 0
			i += 3
			continue
		}
		if src[i] == '>' {
			parts = append(parts, src[start:i])
			start = i + 1
		}
		i++
	}
	parts = append(parts, src[start:])
	return parts
}

func tokenizeRuleLayer(src string) ([]ruleToken, error) {
	var toks []ruleToken
	i := 0
	for i < len(src) {
		ch := src[i]
		if ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n' {
			i++
			continue
		}
		switch ch {
		case '&':
			toks = append(toks, ruleToken{kind: "AND", val: "&"})
			i++
		case '|':
			toks = append(toks, ruleToken{kind: "OR", val: "|"})
			i++
		case '!':
			toks = append(toks, ruleToken{kind: "NOT", val: "!"})
			i++
		case '(':
			toks = append(toks, ruleToken{kind: "LP", val: "("})
			i++
		case ')':
			toks = append(toks, ruleToken{kind: "RP", val: ")"})
			i++
		default:
			start := i
			if strings.HasPrefix(strings.ToLower(src[i:]), "re:") {
				i += 3
				depth := 0
				inClass := false
				for i < len(src) {
					c := src[i]
					if c == '\\' {
						if i+1 < len(src) {
							i += 2
						} else {
							i++
						}
						continue
					}
					if inClass {
						if c == ']' {
							inClass = false
						}
						i++
						continue
					}
					if c == '[' {
						inClass = true
					} else if c == '(' {
						depth++
					} else if c == ')' {
						if depth == 0 {
							break
						}
						depth--
					} else if depth == 0 && (c == '&' || c == '|') {
						break
					}
					i++
				}
				raw := strings.TrimSpace(src[start:i])
				if len(raw) <= 3 {
					return nil, fmt.Errorf("自定义正则原子不能为空")
				}
				if len(raw)-3 > maxRuleRegexLen {
					return nil, fmt.Errorf("自定义正则长度超过上限 %d 字节", maxRuleRegexLen)
				}
				toks = append(toks, ruleToken{kind: "ATOM", val: raw})
				continue
			}
			for i < len(src) && !strings.ContainsRune(" \t\r\n&|!()", rune(src[i])) {
				i++
			}
			toks = append(toks, ruleToken{kind: "ATOM", val: src[start:i]})
		}
	}
	toks = append(toks, ruleToken{kind: "EOF"})
	return toks, nil
}

type ruleParser struct {
	toks  []ruleToken
	pos   int
	depth int
}

func (p *ruleParser) peek() ruleToken { return p.toks[p.pos] }
func (p *ruleParser) next() ruleToken { t := p.toks[p.pos]; p.pos++; return t }

func (p *ruleParser) parseOr() (ruleExpr, error) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == "OR" {
		p.next()
		right, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		left = ruleOr{l: left, r: right}
	}
	return left, nil
}

func (p *ruleParser) parseAnd() (ruleExpr, error) {
	left, err := p.parseNot()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == "AND" {
		p.next()
		right, err := p.parseNot()
		if err != nil {
			return nil, err
		}
		left = ruleAnd{l: left, r: right}
	}
	return left, nil
}

func (p *ruleParser) parseNot() (ruleExpr, error) {
	if p.peek().kind == "NOT" {
		if p.depth >= maxRuleParseDepth {
			return nil, fmt.Errorf("规则嵌套深度超过上限 %d", maxRuleParseDepth)
		}
		p.depth++
		defer func() { p.depth-- }()
		p.next()
		inner, err := p.parseNot()
		if err != nil {
			return nil, err
		}
		return ruleNot{x: inner}, nil
	}
	return p.parsePrimary()
}

func (p *ruleParser) parsePrimary() (ruleExpr, error) {
	t := p.peek()
	if t.kind == "LP" {
		if p.depth >= maxRuleParseDepth {
			return nil, fmt.Errorf("规则嵌套深度超过上限 %d", maxRuleParseDepth)
		}
		p.depth++
		defer func() { p.depth-- }()
		p.next()
		inner, err := p.parseOr()
		if err != nil {
			return nil, err
		}
		if p.peek().kind != "RP" {
			return nil, fmt.Errorf("规则括号未闭合")
		}
		p.next()
		return inner, nil
	}
	if t.kind == "ATOM" {
		p.next()
		if strings.HasPrefix(strings.ToLower(t.val), "re:") {
			pat := strings.TrimSpace(t.val[3:])
			re, err := regexp.Compile("(?i)" + pat)
			if err != nil {
				return nil, fmt.Errorf("自定义正则「%s」无效: %w", pat, err)
			}
			return ruleAtom{re: re}, nil
		}
		spec, ok := builtinRuleMap[strings.ToUpper(t.val)]
		if !ok {
			return nil, fmt.Errorf("未知内置规则「%s」", t.val)
		}
		return ruleAtom{spec: spec}, nil
	}
	return nil, fmt.Errorf("规则表达式语法错误，意外符号：%s", t.val)
}

func compileLayer(raw string) (ruleExpr, error) {
	toks, err := tokenizeRuleLayer(raw)
	if err != nil {
		return nil, err
	}
	if len(toks) == 1 && toks[0].kind == "EOF" {
		return nil, fmt.Errorf("存在空的规则优先级层级")
	}
	p := &ruleParser{toks: toks}
	expr, err := p.parseOr()
	if err != nil {
		return nil, err
	}
	if p.peek().kind != "EOF" {
		return nil, fmt.Errorf("规则表达式多余符号：%s", p.peek().val)
	}
	return expr, nil
}

// CompiledRuleSet represents an ordered sequence of priority tiers (index 0 = highest = 100).
type CompiledRuleSet struct {
	layers    []ruleExpr
	rawLayers []string
}

// ValidateRuleString checks whether a MoviePilot-style rule expression compiles cleanly.
func ValidateRuleString(ruleStr string) error {
	trimmed := strings.TrimSpace(ruleStr)
	if trimmed == "" {
		return fmt.Errorf("规则串不能为空")
	}
	if len(trimmed) > maxRuleStringLen {
		return fmt.Errorf("规则串长度超过上限 %d 字节", maxRuleStringLen)
	}
	parts := splitRuleLayers(trimmed)
	if len(parts) > maxRuleLayers {
		return fmt.Errorf("规则层级数超过上限 %d", maxRuleLayers)
	}
	for idx, raw := range parts {
		if _, err := compileLayer(raw); err != nil {
			return fmt.Errorf("第 %d 层（%s）：%w", idx+1, strings.TrimSpace(raw), err)
		}
	}
	return nil
}

// CompileRuleString compiles a single rule expression string.
func CompileRuleString(ruleStr string) (*CompiledRuleSet, error) {
	trimmed := strings.TrimSpace(ruleStr)
	if trimmed == "" {
		return nil, nil
	}
	if len(trimmed) > maxRuleStringLen {
		return nil, fmt.Errorf("规则串长度超过上限 %d 字节", maxRuleStringLen)
	}
	parts := splitRuleLayers(trimmed)
	if len(parts) > maxRuleLayers {
		return nil, fmt.Errorf("规则层级数超过上限 %d", maxRuleLayers)
	}
	cs := &CompiledRuleSet{}
	for idx, raw := range parts {
		r := strings.TrimSpace(raw)
		expr, err := compileLayer(r)
		if err != nil {
			return nil, fmt.Errorf("第 %d 层（%s）：%w", idx+1, r, err)
		}
		cs.layers = append(cs.layers, expr)
		cs.rawLayers = append(cs.rawLayers, r)
	}
	return cs, nil
}

// CompileRuleLayers concatenates multiple rule groups in order into one priority ladder.
func CompileRuleLayers(groups []store.FilterRuleGroup) (*CompiledRuleSet, error) {
	cs := &CompiledRuleSet{}
	for _, g := range groups {
		trimmed := strings.TrimSpace(g.RuleString)
		if trimmed == "" {
			continue
		}
		if len(trimmed) > maxRuleStringLen {
			return nil, fmt.Errorf("规则组「%s」长度超过上限 %d 字节", g.Name, maxRuleStringLen)
		}
		parts := splitRuleLayers(trimmed)
		for idx, raw := range parts {
			if len(cs.layers) >= maxRuleLayers {
				return nil, fmt.Errorf("合并规则层级数超过上限 %d", maxRuleLayers)
			}
			r := strings.TrimSpace(raw)
			expr, err := compileLayer(r)
			if err != nil {
				return nil, fmt.Errorf("规则组「%s」第 %d 层无效: %w", g.Name, idx+1, err)
			}
			cs.layers = append(cs.layers, expr)
			cs.rawLayers = append(cs.rawLayers, r)
		}
	}
	if len(cs.layers) == 0 {
		return nil, nil
	}
	return cs, nil
}

// Empty reports whether this rule set contains any compiled tiers.
func (c *CompiledRuleSet) Empty() bool { return c == nil || len(c.layers) == 0 }

// Evaluate tests title against ordered tiers, returning matched, 1-based tierIndex, totalTiers, and 0..100 priority.
func (c *CompiledRuleSet) Evaluate(title, origLang string) (matched bool, tierIndex int, totalTiers int, priority int) {
	if c == nil || len(c.layers) == 0 {
		return true, 0, 0, 0
	}
	k := len(c.layers)
	for i, expr := range c.layers {
		if expr.eval(title, origLang) {
			if k == 1 || i == 0 {
				return true, 1, k, 100
			}
			p := 100 - ((i * 90) / (k - 1))
			if p < 1 {
				p = 1
			}
			return true, i + 1, k, p
		}
	}
	return false, 0, k, 0
}

// LayerStrings returns normalized raw layer expressions.
func (c *CompiledRuleSet) LayerStrings() []string {
	if c == nil {
		return nil
	}
	return append([]string(nil), c.rawLayers...)
}

/* ---------------- Custom Recognition Words & Hard Filters ---------------- */

var reEpOffset = regexp.MustCompile(`(?i)^EP([+-]\d+)$`)

// ApplyCustomWords applies MoviePilot-compatible per-line rules to normalize noisy titles before episode parsing:
//   - "屏蔽词"              -> remove literal substring
//   - "原词 => 替换词"      -> literal replacement
//   - "正则 <> EP+N / EP-N" -> episode offset applied when regex matches
func ApplyCustomWords(rawTitle, customWords string) (cleanedTitle string, epOffset int) {
	out := rawTitle
	if strings.TrimSpace(customWords) == "" {
		return out, 0
	}
	for _, line := range strings.Split(customWords, "\n") {
		ln := strings.TrimSpace(line)
		if ln == "" || strings.HasPrefix(ln, "#") {
			continue
		}
		if parts := strings.SplitN(ln, "<>", 2); len(parts) == 2 {
			pat := strings.TrimSpace(parts[0])
			act := strings.TrimSpace(parts[1])
			if m := reEpOffset.FindStringSubmatch(act); len(m) == 2 {
				if re, err := regexp.Compile("(?i)" + pat); err == nil && re.MatchString(out) {
					if n, err := strconv.Atoi(m[1]); err == nil {
						epOffset += n
					}
				}
			}
			continue
		}
		if parts := strings.SplitN(ln, "=>", 2); len(parts) == 2 {
			src := strings.TrimSpace(parts[0])
			dst := strings.TrimSpace(parts[1])
			if src != "" {
				out = strings.ReplaceAll(out, src, dst)
			}
			continue
		}
		out = strings.ReplaceAll(out, ln, " ")
	}
	return strings.TrimSpace(out), epOffset
}

// ValidateHardFilters validates include/exclude regex patterns before persisting subscriptions or defaults.
func ValidateHardFilters(includeRegex, excludeRegex string) error {
	for _, pair := range []struct{ label, pat string }{
		{"包含正则", includeRegex},
		{"排除正则", excludeRegex},
	} {
		p := strings.TrimSpace(pair.pat)
		if p == "" {
			continue
		}
		if len(p) > maxRuleRegexLen {
			return fmt.Errorf("%s长度超过上限 %d 字节", pair.label, maxRuleRegexLen)
		}
		if _, err := regexp.Compile("(?i)" + p); err != nil {
			return fmt.Errorf("%s语法无效: %w", pair.label, err)
		}
	}
	return nil
}

func safeRegexMatch(pattern, text string) bool {
	p := strings.TrimSpace(pattern)
	if p == "" {
		return true
	}
	re, err := regexp.Compile("(?i)" + p)
	if err != nil {
		return false
	}
	return re.MatchString(text)
}

func resolveBuiltinAlias(raw string) (BuiltinRuleSpec, bool) {
	key := strings.ToUpper(strings.TrimSpace(raw))
	if key == "" {
		return BuiltinRuleSpec{}, false
	}
	switch key {
	case "WEB-DL", "WEBRIP":
		key = "WEBDL"
	case "HDR10+", "HDR10", "HDRVIVID":
		key = "HDR"
	case "杜比视界", "DOVI", "DV":
		key = "DOLBY"
	case "全景声", "杜比全景声":
		key = "ATMOS"
	case "蓝光原盘":
		key = "BLU"
	case "蓝光", "BLU-RAY":
		key = "BLURAY"
	case "中字":
		key = "CNSUB"
	case "2160P":
		key = "4K"
	}
	spec, ok := builtinRuleMap[key]
	return spec, ok
}

func matchHardFilterToken(raw, title, origLang string) bool {
	if strings.TrimSpace(raw) == "" {
		return true
	}
	if spec, ok := resolveBuiltinAlias(raw); ok {
		return matchBuiltin(spec, title, origLang)
	}
	return safeRegexMatch(raw, title)
}

// MatchHardFilters enforces quality, resolution, effect, includeRegex, and excludeRegex on candidate titles.
func MatchHardFilters(s store.Subscription, title string) bool {
	return MatchHardFiltersWithSharer(s, title, "")
}

// MatchHardFiltersWithSharer applies quality/resolution/effect filters solely against title,
// while allowing include/exclude regexes to also match the candidate sharer name when present.
func MatchHardFiltersWithSharer(s store.Subscription, title, sharer string) bool {
	if s.Quality != "" && !matchHardFilterToken(s.Quality, title, s.OriginalLang) {
		return false
	}
	if s.Resolution != "" && !matchHardFilterToken(s.Resolution, title, s.OriginalLang) {
		return false
	}
	if s.Effect != "" && !matchHardFilterToken(s.Effect, title, s.OriginalLang) {
		return false
	}
	sh := strings.TrimSpace(sharer)
	if strings.TrimSpace(s.IncludeRegex) != "" {
		if !safeRegexMatch(s.IncludeRegex, title) && (sh == "" || !safeRegexMatch(s.IncludeRegex, sh)) {
			return false
		}
	}
	if strings.TrimSpace(s.ExcludeRegex) != "" {
		re, err := regexp.Compile("(?i)" + strings.TrimSpace(s.ExcludeRegex))
		if err != nil || re.MatchString(title) || (sh != "" && re.MatchString(sh)) {
			return false
		}
	}
	return true
}

// ResolveEffectiveRuleGroups picks subscription-bound groups, or falls back to global default sub/upgrade groups.
func ResolveEffectiveRuleGroups(all []store.FilterRuleGroup, s store.Subscription) []store.FilterRuleGroup {
	if len(s.FilterGroupIDs) > 0 {
		byID := make(map[string]store.FilterRuleGroup, len(all))
		for _, g := range all {
			byID[g.ID] = g
		}
		var out []store.FilterRuleGroup
		for _, id := range s.FilterGroupIDs {
			if g, ok := byID[id]; ok {
				out = append(out, g)
			}
		}
		return out
	}
	var out []store.FilterRuleGroup
	for _, g := range all {
		if g.MediaType != "" && !strings.EqualFold(g.MediaType, s.MediaType) {
			continue
		}
		if s.AllowUpgrade {
			if g.IsDefaultUpgrade {
				out = append(out, g)
			}
		} else if g.IsDefaultSub {
			out = append(out, g)
		}
	}
	if len(out) == 0 && s.AllowUpgrade {
		for _, g := range all {
			if g.MediaType != "" && !strings.EqualFold(g.MediaType, s.MediaType) {
				continue
			}
			if g.IsDefaultSub {
				out = append(out, g)
			}
		}
	}
	return out
}
