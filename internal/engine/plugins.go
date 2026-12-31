package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

// ResolvedPlugin holds merged global + per-task override configuration for one plugin.
type ResolvedPlugin struct {
	ID      string
	Enabled bool
	Config  map[string]any
}

// EffectivePlugins merges global plugins with optional task-level plugin overrides.
func EffectivePlugins(global []store.PluginItem, overrides map[string]map[string]any) map[string]ResolvedPlugin {
	out := make(map[string]ResolvedPlugin, len(global))
	for _, p := range global {
		cfg := make(map[string]any, len(p.Config))
		for k, v := range p.Config {
			cfg[k] = v
		}
		enabled := p.Enabled
		if overrides != nil {
			if ov, ok := overrides[p.ID]; ok {
				if en, ok := ov["enabled"].(bool); ok {
					enabled = en
				}
				for k, v := range ov {
					if k == "enabled" {
						continue
					}
					cfg[k] = v
				}
			}
		}
		out[p.ID] = ResolvedPlugin{ID: p.ID, Enabled: enabled, Config: cfg}
	}
	// Preserve task-level overrides for plugin IDs missing from global table.
	for pid, ov := range overrides {
		if _, exists := out[pid]; exists {
			continue
		}
		cfg := make(map[string]any, len(ov))
		enabled := true
		if en, ok := ov["enabled"].(bool); ok {
			enabled = en
		}
		for k, v := range ov {
			if k == "enabled" {
				continue
			}
			cfg[k] = v
		}
		out[pid] = ResolvedPlugin{ID: pid, Enabled: enabled, Config: cfg}
	}
	return out
}

func isBlockedWebhookOverrideKey(k string) bool {
	lk := strings.ToLower(strings.TrimSpace(k))
	if lk == "" {
		return true
	}
	for _, sub := range []string{"host", "url", "proxy", "endpoint", "token", "key", "secret", "password", "auth"} {
		if strings.Contains(lk, sub) {
			return true
		}
	}
	return false
}

// Blocked webhook plugin IDs cannot be modified (enabled flag or config) by external webhook callers.
var blockedWebhookPluginIDs = map[string]bool{
	"ext_rewrite":      true,
	"ext_clean":        true,
	"ext_fnos":         true,
	"ext_thumb":        true,
	"ext_zh":           true,
	"ext_scrape":       true,
	"ext_complete":     true,
	"ext_meta_tmdb":    true,
	"ext_meta_bangumi": true,
	"ext_meta_douban":  true,
	"ext_meta_fanart":  true,
	"ext_skip":         true,
	"ext_scan":         true,
	"ext_name":         true,
}

func hasWebhookFilterOverride(ov *RunOverrides) bool {
	if ov == nil {
		return false
	}
	if len(ov.MediaExts) > 0 || ov.MediaSizeMB != nil {
		return true
	}
	for k := range ov.Plugins {
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "ext_skip", "ext_scan", "ext_name", "ext_iso":
			return true
		}
	}
	return false
}

func clampDelayOverrideVal(v any) (int, bool) {
	switch tv := v.(type) {
	case int:
		return clampInt(tv, 0, 5000), true
	case int64:
		return clampInt(int(tv), 0, 5000), true
	case float64:
		return clampInt(int(tv), 0, 5000), true
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(tv))
		if err != nil {
			return 0, false
		}
		return clampInt(n, 0, 5000), true
	}
	return 0, false
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// ApplyWebhookPluginOverrides merges external webhook plugin overrides safely:
// denies high-risk plugin IDs outright, blocks all credential/URL/proxy/host keys,
// clamps ext_delay bounds, never enables globally disabled plugins, and ignores unknown plugin IDs.
func ApplyWebhookPluginOverrides(base map[string]ResolvedPlugin, ov map[string]map[string]any) map[string]ResolvedPlugin {
	if len(ov) == 0 {
		return base
	}
	out := clonePlugins(base)
	for k, v := range ov {
		if blockedWebhookPluginIDs[strings.ToLower(strings.TrimSpace(k))] {
			continue
		}
		cur, exists := out[k]
		if !exists {
			continue
		}
		merged := make(map[string]any, len(cur.Config)+len(v))
		for ck, cv := range cur.Config {
			merged[ck] = cv
		}
		en := cur.Enabled
		for ck, cv := range v {
			if strings.EqualFold(ck, "enabled") {
				if b, ok := cv.(bool); ok && (!b || cur.Enabled) {
					en = b
				}
				continue
			}
			if isBlockedWebhookOverrideKey(ck) {
				continue
			}
			if strings.EqualFold(k, "ext_delay") && (strings.EqualFold(ck, "minMs") || strings.EqualFold(ck, "maxMs")) {
				if clamped, ok := clampDelayOverrideVal(cv); ok {
					merged[ck] = clamped
				}
				continue
			}
			merged[ck] = cv
		}
		if strings.EqualFold(k, "ext_delay") {
			minMs, _ := clampDelayOverrideVal(merged["minMs"])
			maxMs, _ := clampDelayOverrideVal(merged["maxMs"])
			if maxMs < minMs {
				maxMs = minMs
			}
			if _, ok := merged["minMs"]; ok {
				merged["minMs"] = minMs
			}
			if _, ok := merged["maxMs"]; ok {
				merged["maxMs"] = maxMs
			}
		}
		out[k] = ResolvedPlugin{ID: cur.ID, Enabled: en, Config: merged}
	}
	return out
}

func cfgStr(cfg map[string]any, key, def string) string {
	if cfg == nil {
		return def
	}
	if s, ok := cfg[key].(string); ok {
		return s
	}
	if v, ok := cfg[key]; ok && v != nil {
		return fmt.Sprint(v)
	}
	return def
}

func cfgNonEmptyStr(cfg map[string]any, key, def string) string {
	if s := strings.TrimSpace(cfgStr(cfg, key, "")); s != "" {
		return s
	}
	return def
}

func cfgBool(cfg map[string]any, key string, def bool) bool {
	if cfg == nil {
		return def
	}
	if b, ok := cfg[key].(bool); ok {
		return b
	}
	return def
}

func cfgInt(cfg map[string]any, key string, def int) int {
	if cfg == nil {
		return def
	}
	switch v := cfg[key].(type) {
	case int:
		return v
	case float64:
		return int(v)
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			return n
		}
	}
	return def
}

func splitCSV(raw string) []string {
	parts := strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == '，' || r == ';' || r == '；' })
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	return out
}

var (
	reIllegalFilenameChars = regexp.MustCompile(`[<>:"/\\|?*\x00-\x1f]`)
	kwRegexCacheMu         sync.RWMutex
	kwRegexCache           = make(map[string]*regexp.Regexp)
)

const maxKwRegexCacheEntries = 512

func getCachedKeywordRegex(pattern string) (*regexp.Regexp, error) {
	return getCachedRegex("(?i)" + pattern)
}

func getCachedExactRegex(pattern string) (*regexp.Regexp, error) {
	return getCachedRegex(pattern)
}

func getCachedRegex(expr string) (*regexp.Regexp, error) {
	key := "exact:" + expr
	kwRegexCacheMu.RLock()
	re, ok := kwRegexCache[key]
	kwRegexCacheMu.RUnlock()
	if ok {
		return re, nil
	}
	compiled, err := regexp.Compile(expr)
	if err != nil {
		return nil, err
	}
	kwRegexCacheMu.Lock()
	if len(kwRegexCache) >= maxKwRegexCacheEntries {
		kwRegexCache = make(map[string]*regexp.Regexp)
	}
	kwRegexCache[key] = compiled
	kwRegexCacheMu.Unlock()
	return compiled, nil
}

// ApplyDelay pauses for a randomized duration configured by ext_delay (or task filter delay).
func ApplyDelay(ctx context.Context, delayPlugin ResolvedPlugin, fallbackMs int, jitter bool) {
	minMs := 0
	maxMs := 0
	if delayPlugin.Enabled {
		minMs = cfgInt(delayPlugin.Config, "minMs", 180)
		maxMs = cfgInt(delayPlugin.Config, "maxMs", 420)
	} else if fallbackMs > 0 {
		if jitter {
			minMs = fallbackMs / 2
			maxMs = fallbackMs
		} else {
			minMs = fallbackMs
			maxMs = fallbackMs
		}
	}
	if minMs < 0 {
		minMs = 0
	}
	if minMs > 600000 {
		minMs = 600000
	}
	if maxMs > 600000 {
		maxMs = 600000
	}
	if maxMs <= 0 {
		return
	}
	if maxMs < minMs {
		maxMs = minMs
	}
	wait := minMs
	if maxMs > minMs {
		wait = minMs + rand.Intn(maxMs-minMs+1)
	}
	if wait <= 0 {
		return
	}
	t := time.NewTimer(time.Duration(wait) * time.Millisecond)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

// splitRegexTerms splits comma/semicolon-separated regex terms without breaking
// quantifiers like \d{1,3}, character classes like [a,b], or escaped commas.
func splitRegexTerms(raw string) []string {
	var out []string
	var buf strings.Builder
	braceDepth := 0
	bracketDepth := 0
	escaped := false
	for _, r := range raw {
		if escaped {
			buf.WriteRune(r)
			escaped = false
			continue
		}
		if r == '\\' {
			buf.WriteRune(r)
			escaped = true
			continue
		}
		switch r {
		case '[':
			bracketDepth++
			buf.WriteRune(r)
		case ']':
			if bracketDepth > 0 {
				bracketDepth--
			}
			buf.WriteRune(r)
		case '{':
			if bracketDepth == 0 {
				braceDepth++
			}
			buf.WriteRune(r)
		case '}':
			if bracketDepth == 0 && braceDepth > 0 {
				braceDepth--
			}
			buf.WriteRune(r)
		case ',', '，', ';', '；':
			if braceDepth == 0 && bracketDepth == 0 {
				if t := strings.TrimSpace(buf.String()); t != "" {
					out = append(out, t)
				}
				buf.Reset()
				continue
			}
			buf.WriteRune(r)
		default:
			buf.WriteRune(r)
		}
	}
	if t := strings.TrimSpace(buf.String()); t != "" {
		out = append(out, t)
	}
	return out
}

// ShouldKeepByKeywordFilter evaluates task exclude keywords first, then ext_skip (exclude or include mode, optional regex).
func ShouldKeepByKeywordFilter(name string, skipPlugin ResolvedPlugin, taskKeywords []string) bool {
	low := strings.ToLower(name)
	// Task-level SkipKeywords are ALWAYS an exclude blacklist.
	for _, kw := range taskKeywords {
		t := strings.TrimSpace(kw)
		if t != "" && strings.Contains(low, strings.ToLower(t)) {
			return false
		}
	}
	if !skipPlugin.Enabled {
		return true
	}
	mode := "exclude"
	if m := strings.ToLower(strings.TrimSpace(cfgStr(skipPlugin.Config, "mode", "exclude"))); m == "include" {
		mode = "include"
	}
	useRegex := cfgBool(skipPlugin.Config, "useRegex", false)
	var words []string
	if useRegex {
		words = splitRegexTerms(cfgStr(skipPlugin.Config, "words", ""))
	} else {
		words = splitCSV(cfgStr(skipPlugin.Config, "words", ""))
	}
	if len(words) == 0 {
		return true
	}
	matched := false
	for _, w := range words {
		if useRegex {
			if re, err := getCachedKeywordRegex(w); err == nil && re.MatchString(name) {
				matched = true
				break
			}
		} else if strings.Contains(low, strings.ToLower(w)) {
			matched = true
			break
		}
	}
	if mode == "include" {
		return matched
	}
	return !matched
}

// SanitizeFilenameText removes illegal characters (replace="" removes them cleanly) and applies SmartStrm's 230-byte
// compatibility truncation (preserving compound .iso.strm and chained -poster/-thumb/-fanart/.zh-CN/.forced suffixes).
func guardWindowsReservedName(stem string) string {
	trimmed := strings.TrimSpace(stem)
	if trimmed == "" || trimmed == "." || trimmed == ".." {
		return "unnamed"
	}
	head, rest, hasDot := strings.Cut(stem, ".")
	switch strings.ToUpper(strings.TrimSpace(head)) {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		if hasDot {
			return head + "_." + rest
		}
		return head + "_"
	}
	return stem
}

func SanitizeFilenameText(name, replace string, trim, compatTruncate bool) string {
	safeRep := reIllegalFilenameChars.ReplaceAllString(replace, "")
	clean := reIllegalFilenameChars.ReplaceAllString(name, safeRep)
	if trim {
		clean = strings.TrimSpace(clean)
	}
	if clean == "" || clean == "." || clean == ".." {
		return "unnamed"
	}
	stem, ext := StripMediaCompoundExt(clean)
	if trim {
		stem = strings.TrimRight(stem, ". ")
	}
	stem = guardWindowsReservedName(stem)
	clean = stem + ext
	limit := 255
	if compatTruncate {
		limit = 230
	}
	if len(clean) <= limit {
		return clean
	}

	preservedSuffix := ""
	if compatTruncate {
		knownSuffixes := []string{
			"-landscape", "-clearlogo", "-clearart", "-backdrop", "-poster", "-fanart", "-banner", "-thumb", "-disc",
			".zh-hans", ".zh-hant", ".zh-cn", ".zh-tw", ".zh-hk", ".bilingual", ".dual",
			".forced", ".default", ".sdh", ".chs", ".cht", ".chi", ".zho", ".eng", ".jpn", ".zh", ".en", ".ja", ".ko", ".sc", ".tc", ".cc", ".hi",
			"(123pan)", "(光鸭)", "(guangya)", "(openlist)",
		}
		if m := reTrailingCloudTag.FindString(stem); m != "" && len(m) <= 40 {
			preservedSuffix = m + preservedSuffix
			stem = stem[:len(stem)-len(m)]
		}
		for {
			lowStem := strings.ToLower(stem)
			matched := false
			for _, sfx := range knownSuffixes {
				if strings.HasSuffix(lowStem, sfx) {
					preservedSuffix = stem[len(stem)-len(sfx):] + preservedSuffix
					stem = stem[:len(stem)-len(sfx)]
					matched = true
					break
				}
			}
			if !matched {
				break
			}
		}
	}

	allowed := limit - len(preservedSuffix) - len(ext)
	if allowed <= 0 {
		trimmedExt := truncateUTF8Bytes(ext, max(0, limit-len("unnamed")))
		if len("unnamed")+len(trimmedExt) <= limit {
			return "unnamed" + trimmedExt
		}
		return truncateUTF8Bytes(clean, limit)
	}
	stem = truncateUTF8Bytes(stem, allowed)
	if trim {
		stem = strings.TrimRight(strings.TrimSpace(stem), ". ")
	}
	stem = guardWindowsReservedName(stem)
	if len(stem) > allowed {
		stem = truncateUTF8Bytes(stem, allowed)
		if trim {
			stem = strings.TrimRight(strings.TrimSpace(stem), ". ")
		}
		if guarded := guardWindowsReservedName(stem); guarded != stem && allowed > 1 {
			base := truncateUTF8Bytes(stem, allowed-1)
			stem = guardWindowsReservedName(base)
		}
	}
	out := stem + preservedSuffix + ext
	if len(out) > limit {
		cut := truncateUTF8Bytes(stem, max(0, limit-len(ext)))
		if trim {
			cut = strings.TrimRight(strings.TrimSpace(cut), ". ")
		}
		cut = guardWindowsReservedName(cut)
		if cut == "" {
			cut = "unnamed"
		}
		if len(cut)+len(ext) > limit {
			cut = truncateUTF8Bytes(cut, max(0, limit-len(ext)))
		}
		out = cut + ext
	}
	return out
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// SanitizeRemoteFilename renames illegal remote filenames when the driver supports write ops.
func SanitizeRemoteFilename(ctx context.Context, drv storage.Driver, entry storage.Entry, cleanPlugin ResolvedPlugin) (storage.Entry, bool, error) {
	if !cleanPlugin.Enabled || entry.IsDir {
		return entry, false, nil
	}
	if !storage.CapabilitiesOf(drv).CanWrite {
		return entry, false, nil
	}
	fixed := SanitizeFilenameText(
		entry.Name,
		cfgStr(cleanPlugin.Config, "replace", "_"),
		cfgBool(cleanPlugin.Config, "trim", true),
		cfgBool(cleanPlugin.Config, "compatTruncate", true),
	)
	if fixed == entry.Name || fixed == "" {
		return entry, false, nil
	}
	if err := drv.Rename(ctx, entry.Path, fixed); err != nil {
		return entry, false, err
	}
	entry.Name = fixed
	entry.Path = path.Clean(path.Join(path.Dir(entry.Path), fixed))
	return entry, true, nil
}

// StrmNameContext supplies source storage metadata & relative path for smart STRM renaming.
type StrmNameContext struct {
	StorageName string
	DriverType  string
	RelPath     string
}

var seasonDirRe = regexp.MustCompile(`(?i)^(?:season\s*\d+|s\d{1,2}|第\s*[0-9一二三四五六七八九十]+\s*季|specials?)$`)
var pureEpTitleRe = regexp.MustCompile(`(?i)^(?:s\d{1,4}e\d{1,4}|e[p]?\d{1,4}|\d{1,4}|第\s*\d{1,4}\s*[集话話])$`)

var pureNumStemRe = regexp.MustCompile(`^[0-9]{1,4}$`)

func resolveCloudLabel(ctx StrmNameContext, custom string) string {
	clean := func(s string) string {
		s = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(s, "\\", "_"), "/", "_"))
		return s
	}
	if c := clean(custom); c != "" {
		return c
	}
	switch strings.ToLower(strings.TrimSpace(ctx.DriverType)) {
	case "pan123", "pan123_oauth":
		return "123pan"
	case "guangya":
		return "光鸭"
	case "openlist":
		if sn := clean(ctx.StorageName); sn != "" {
			return sn
		}
		return "openlist"
	case "webdav":
		if sn := clean(ctx.StorageName); sn != "" {
			return sn
		}
		return "webdav"
	case "local":
		if sn := clean(ctx.StorageName); sn != "" {
			return sn
		}
		return "local"
	default:
		return clean(ctx.StorageName)
	}
}

var reTrailingCloudTag = regexp.MustCompile(`\([A-Za-z0-9._\-\p{Han}]{1,32}\)$`)

func isGenericMediaCategoryDir(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "电影", "剧集", "电视剧", "番剧", "动漫", "综艺", "纪录片", "影视", "网盘", "媒体库", "动画", "短剧",
		"movie", "movies", "film", "films", "tv", "tv show", "tv shows", "tvshow", "tvshows",
		"series", "anime", "video", "videos", "media", "strm", "incoming", "library",
		"123pan", "guangya", "123云盘", "光鸭云盘":
		return true
	default:
		return false
	}
}

type errRoundTripper struct{ err error }

func (e errRoundTripper) RoundTrip(*http.Request) (*http.Response, error) { return nil, e.err }

func stripExplicitIDTags(s string) string {
	out := reExplicitTMDB.ReplaceAllString(s, "")
	out = reExplicitIMDB.ReplaceAllString(out, "")
	out = reExplicitTVDB.ReplaceAllString(out, "")
	out = reExplicitBangumi.ReplaceAllString(out, "")
	return strings.TrimSpace(out)
}

func inferTitleFromRelPath(relPath string) string {
	dir := path.Dir(strings.ReplaceAll(relPath, "\\", "/"))
	sawSeasonDir := false
	for i := 0; i < 4; i++ {
		if dir == "" || dir == "." || dir == "/" {
			return ""
		}
		base := strings.TrimSpace(path.Base(dir))
		if base != "" && base != "." && base != "/" {
			if seasonDirRe.MatchString(base) || isSpecialSeasonDir(base) {
				sawSeasonDir = true
			} else {
				cleaned := stripExplicitIDTags(base)
				parent := path.Dir(dir)
				hasMoreParent := parent != dir && parent != "" && parent != "." && parent != "/"
				// Skip generic category dirs only when a season subdir is involved AND an outer non-generic parent exists,
				// preserving direct fallback like "剧集/第二季/E05.mkv" -> "剧集".
				if sawSeasonDir && hasMoreParent && isGenericMediaCategoryDir(cleaned) {
					dir = parent
					continue
				}
				if cleaned != "" {
					return cleaned
				}
			}
		}
		parent := path.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return ""
}

func endsWithLatinOrDigit(s string) bool {
	if s == "" {
		return false
	}
	r, _ := utf8.DecodeLastRuneInString(s)
	return r != utf8.RuneError && (unicode.Is(unicode.Latin, r) || unicode.IsDigit(r))
}

// BuildStrmFilename formats the output .strm filename respecting ext_name and ext_iso.
func BuildStrmFilename(videoName string, namePlugin, isoPlugin ResolvedPlugin) string {
	return BuildStrmFilenameWithContext(videoName, StrmNameContext{}, namePlugin, isoPlugin)
}

func isSpecialSeasonDir(base string) bool {
	if _, ok := ParseSeasonDirName(base); ok {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(base)) {
	case "ova", "oad", "sp", "sps", "special", "specials", "extra", "extras", "特别篇", "番外", "番外篇":
		return true
	}
	return false
}

// BuildStrmFilenameWithContext formats output .strm filename with smart shortening,
// cloud drive tag variables ({cloud}/{storage}/{driver}), and conditional magic templates.
func BuildStrmFilenameWithContext(videoName string, ctx StrmNameContext, namePlugin, isoPlugin ResolvedPlugin) string {
	stem, ext := StripMediaCompoundExt(videoName)
	extNoDot := strings.TrimPrefix(strings.ToLower(ext), ".")
	stem = strings.TrimSpace(stem)
	isISO := extNoDot == "iso"

	sanitizeOut := func(raw string) string {
		pre := strings.TrimSpace(reIllegalFilenameChars.ReplaceAllString(raw, "_"))
		if pre == "" || pre == "." || pre == ".." {
			pre = strings.TrimSpace(reIllegalFilenameChars.ReplaceAllString(stem, "_"))
			if pre == "" || pre == "." || pre == ".." {
				return "unnamed.strm"
			}
			return SanitizeFilenameText(pre+".strm", "_", true, false)
		}
		s := filepath.Base(SanitizeFilenameText(pre, "_", true, false))
		if s == "" || s == "." || s == ".." {
			return "unnamed.strm"
		}
		return SanitizeFilenameText(s, "_", true, false)
	}

	isoSuffix := ".iso.strm"
	if isoPlugin.Enabled {
		sfx := strings.TrimSpace(cfgStr(isoPlugin.Config, "suffix", ".iso.strm"))
		if sfx != "" {
			if !strings.HasPrefix(sfx, ".") {
				sfx = "." + sfx
			}
			isoSuffix = sfx
		}
	}

	if isISO && isoPlugin.Enabled && !namePlugin.Enabled {
		return sanitizeOut(stem + isoSuffix)
	}

	if namePlugin.Enabled {
		pattern := strings.TrimSpace(cfgStr(namePlugin.Config, "pattern", "{short}{(,cloud,)}.strm"))
		if pattern != "" {
			stripEn := cfgBool(namePlugin.Config, "stripEnglishAlias", true)
			maxLen := cfgInt(namePlugin.Config, "maxTitleLen", 24)
			if maxLen < 0 {
				maxLen = 0
			}
			var info MediaParsedInfo
			if strings.TrimSpace(ctx.RelPath) != "" {
				relDir := path.Dir(strings.ReplaceAll(strings.TrimSpace(ctx.RelPath), "\\", "/"))
				if relDir == "." || relDir == "/" {
					relDir = ""
				}
				info = ParseMediaInfoWithDir(videoName, relDir)
			} else {
				info = ParseMediaInfoFull(videoName)
			}
			if info.Episode == 0 && info.HasExplicitSeason {
				for _, cand := range []string{strings.TrimSpace(info.Title), strings.TrimSpace(stem)} {
					if cand != "" && pureNumStemRe.MatchString(cand) {
						if n, err := strconv.Atoi(cand); err == nil && n >= 1 && n <= 1999 && !isYearOrResolutionNum(n) {
							info.Episode = n
							break
						}
					}
				}
			}
			rawTitle := info.Title
			year := info.Year
			quality := info.Quality
			trimmedRaw := strings.TrimSpace(rawTitle)
			cleanedCandidate := ShortenMediaTitle(rawTitle, stripEn, 0)
			rawNum, _ := strconv.Atoi(trimmedRaw)
			isPureEpFallback := (info.HasExplicitSeason || info.Episode > 0) && pureEpTitleRe.MatchString(trimmedRaw) && !isYearOrResolutionNum(rawNum)
			if trimmedRaw == "" || cleanedCandidate == "" || isPureEpFallback || (pureEpTitleRe.MatchString(cleanedCandidate) && (info.HasExplicitSeason || info.Episode > 0)) {
				if fallbackDir := inferTitleFromRelPath(ctx.RelPath); fallbackDir != "" {
					dirInfo := ParseMediaInfoFull(fallbackDir + ".mkv")
					if dirInfo.Title != "" {
						rawTitle = dirInfo.Title
						if year == "" {
							year = dirInfo.Year
						}
					} else {
						rawTitle = fallbackDir
					}
				}
			}
			shortTitle := ShortenParsedMediaTitle(rawTitle, stripEn, maxLen)
			se, seasonStr, epStr := FormatSeasonEpisode(info)
			if shortTitle == "" && se == "" {
				shortTitle = stem
			}
			shortName := shortTitle
			if shortTitle == "" {
				shortName = se
			} else if se != "" {
				if endsWithLatinOrDigit(shortTitle) {
					shortName = shortTitle + " " + se
				} else {
					shortName = shortTitle + se
				}
			}
			cloud := resolveCloudLabel(ctx, cfgStr(namePlugin.Config, "cloudLabel", ""))
			vars := map[string]string{
				"stem":    stem,
				"name":    strings.TrimSpace(videoName),
				"ext":     extNoDot,
				"title":   shortTitle,
				"short":   shortName,
				"se":      se,
				"season":  seasonStr,
				"episode": epStr,
				"year":    year,
				"quality": quality,
				"cloud":   cloud,
				"storage": strings.TrimSpace(ctx.StorageName),
				"driver":  strings.TrimSpace(ctx.DriverType),
			}
			out := RenderMagicTemplate(pattern, vars)
			out = sanitizeOut(out)
			if isISO && isoPlugin.Enabled {
				low := strings.ToLower(out)
				if strings.HasSuffix(low, ".strm") {
					out = out[:len(out)-len(".strm")]
				}
				low = strings.ToLower(out)
				if strings.HasSuffix(low, ".iso") {
					out = out[:len(out)-len(".iso")]
				}
				out = sanitizeOut(out + isoSuffix)
			} else if !strings.HasSuffix(strings.ToLower(out), ".strm") {
				out = sanitizeOut(out + ".strm")
			}
			return out
		}
	}
	if isISO && isoPlugin.Enabled {
		return sanitizeOut(stem + isoSuffix)
	}
	return sanitizeOut(stem + ".strm")
}

// ApplyContentRewrite applies ext_rewrite before HMAC signing so signatures stay valid.
func ApplyContentRewrite(rawURL string, rewritePlugin ResolvedPlugin) string {
	if !rewritePlugin.Enabled {
		return rawURL
	}
	from := cfgStr(rewritePlugin.Config, "from", "")
	to := cfgStr(rewritePlugin.Config, "to", "")
	if from == "" {
		return rawURL
	}
	if cfgBool(rewritePlugin.Config, "regex", false) {
		if re, err := getCachedExactRegex(from); err == nil {
			return re.ReplaceAllString(rawURL, to)
		}
		return rawURL
	}
	return strings.ReplaceAll(rawURL, from, to)
}

func detectStrictImageMagic(data []byte) string {
	if len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF {
		return ".jpg"
	}
	if len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}) {
		return ".png"
	}
	if len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")) {
		return ".webp"
	}
	return ""
}

func validateCoverRemoteURL(ctx context.Context, rawURL string) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return fmt.Errorf("无效的封面地址")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("不支持的封面协议：%s", scheme)
	}
	if u.User != nil {
		return fmt.Errorf("封面地址不允许包含用户凭据")
	}
	host := u.Hostname()
	if host == "" || store.IsBlockedProxyHost(host) {
		return fmt.Errorf("禁止访问云元数据或保留地址：%s", host)
	}
	if ip := net.ParseIP(host); ip != nil {
		if a, ok := netip.AddrFromSlice(ip); ok && store.IsBlockedProxyHost(a.Unmap().String()) {
			return fmt.Errorf("禁止访问云元数据或保留地址：%s", host)
		}
		return nil
	}
	if pu, perr := http.ProxyFromEnvironment(&http.Request{URL: u}); perr == nil && pu != nil {
		ph := strings.ToLower(strings.Trim(strings.TrimSpace(strings.TrimSuffix(pu.Hostname(), ".")), "[]"))
		if ph != "" && !store.IsBlockedProxyHost(ph) {
			return nil
		}
	}
	ips, lerr := net.DefaultResolver.LookupIPAddr(ctx, host)
	if lerr != nil || len(ips) == 0 {
		return fmt.Errorf("无法解析封面地址主机：%s", host)
	}
	for _, ip := range ips {
		if a, ok := netip.AddrFromSlice(ip.IP); ok && store.IsBlockedProxyHost(a.Unmap().String()) {
			return fmt.Errorf("禁止访问云元数据或保留地址：%s", ip.IP.String())
		}
	}
	return nil
}

type coverApprovedProxyCtxKey struct{}

type safeCoverRoundTripper struct {
	base *http.Transport
}

func (rt *safeCoverRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req != nil && req.URL != nil {
		approved := ""
		if pu, perr := http.ProxyFromEnvironment(req); perr == nil && pu != nil {
			ph := strings.ToLower(strings.Trim(strings.TrimSpace(strings.TrimSuffix(pu.Hostname(), ".")), "[]"))
			pp := pu.Port()
			if pp == "" {
				switch strings.ToLower(pu.Scheme) {
				case "https":
					pp = "443"
				case "socks5", "socks5h":
					pp = "1080"
				default:
					pp = "80"
				}
			}
			if ph != "" && pp != "" && !store.IsBlockedProxyHost(ph) {
				approved = net.JoinHostPort(ph, pp)
			}
		}
		req = req.Clone(context.WithValue(req.Context(), coverApprovedProxyCtxKey{}, approved))
	}
	return rt.base.RoundTrip(req)
}

func (rt *safeCoverRoundTripper) CloseIdleConnections() {
	rt.base.CloseIdleConnections()
}

var (
	sharedSafeCoverPubTrOnce sync.Once
	sharedSafeCoverPubTr     http.RoundTripper
	sharedSafeCoverLocTrOnce sync.Once
	sharedSafeCoverLocTr     http.RoundTripper
)

func isPublicCoverIP(ip net.IP) bool {
	a, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	a = a.Unmap()
	if !a.IsValid() || a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() || a.IsUnspecified() || a.IsMulticast() {
		return false
	}
	return !store.IsBlockedProxyHost(a.String())
}

func isSelfHostedDriverType(t string) bool {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "local", "webdav", "openlist", "alist":
		return true
	default:
		return false
	}
}

func buildSafeCoverTransport(allowLocal bool) http.RoundTripper {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.MaxIdleConns = 64
	tr.MaxIdleConnsPerHost = 16
	tr.IdleConnTimeout = 60 * time.Second
	tr.Proxy = func(req *http.Request) (*url.URL, error) {
		if req == nil || req.URL == nil {
			return nil, nil
		}
		sc := strings.ToLower(req.URL.Scheme)
		if sc != "http" && sc != "https" {
			return nil, fmt.Errorf("不支持的封面协议：%s", sc)
		}
		h := strings.ToLower(strings.Trim(strings.TrimSpace(strings.TrimSuffix(req.URL.Hostname(), ".")), "[]"))
		if h == "" || store.IsBlockedProxyHost(h) {
			return nil, fmt.Errorf("禁止访问云元数据或保留地址：%s", h)
		}
		if !allowLocal && (h == "localhost" || strings.HasSuffix(h, ".localhost")) {
			return nil, fmt.Errorf("禁止公网封面请求访问回环地址：%s", h)
		}
		if ip := net.ParseIP(h); ip != nil && !allowLocal && !isPublicCoverIP(ip) {
			return nil, fmt.Errorf("禁止公网封面请求访问内网或回环地址：%s", ip.String())
		}
		return http.ProxyFromEnvironment(req)
	}
	dialer := &net.Dialer{Timeout: 8 * time.Second, KeepAlive: 30 * time.Second}
	tr.DialContext = func(dctx context.Context, network, addr string) (net.Conn, error) {
		host, port, serr := net.SplitHostPort(addr)
		if serr != nil {
			return nil, serr
		}
		normHost := strings.ToLower(strings.Trim(strings.TrimSpace(strings.TrimSuffix(host, ".")), "[]"))
		if store.IsBlockedProxyHost(normHost) {
			return nil, fmt.Errorf("禁止连接云元数据或保留地址：%s", host)
		}
		approved, _ := dctx.Value(coverApprovedProxyCtxKey{}).(string)
		isEnvProxy := approved != "" && approved == net.JoinHostPort(normHost, port)
		ips, lerr := net.DefaultResolver.LookupIPAddr(dctx, normHost)
		if lerr != nil || len(ips) == 0 {
			return nil, fmt.Errorf("无法解析目标地址：%s", host)
		}
		for _, ip := range ips {
			a, ok := netip.AddrFromSlice(ip.IP)
			if !ok {
				return nil, fmt.Errorf("无效的目标地址：%s", ip.IP.String())
			}
			a = a.Unmap()
			if store.IsBlockedProxyHost(a.String()) {
				return nil, fmt.Errorf("禁止连接云元数据或保留地址：%s", ip.IP.String())
			}
			if !isEnvProxy && !allowLocal && !isPublicCoverIP(ip.IP) {
				return nil, fmt.Errorf("禁止公网封面请求解析到内网或回环地址：%s", ip.IP.String())
			}
		}
		var lastErr error
		for _, ip := range ips {
			hostIP := ip.IP.String()
			if ip.Zone != "" {
				hostIP += "%" + ip.Zone
			}
			conn, derr := dialer.DialContext(dctx, network, net.JoinHostPort(hostIP, port))
			if derr == nil {
				return conn, nil
			}
			lastErr = derr
		}
		return nil, lastErr
	}
	return &safeCoverRoundTripper{base: tr}
}

func getSharedSafeCoverPublicTransport() http.RoundTripper {
	sharedSafeCoverPubTrOnce.Do(func() {
		sharedSafeCoverPubTr = buildSafeCoverTransport(false)
	})
	return sharedSafeCoverPubTr
}

func getSharedSafeCoverLocalTransport() http.RoundTripper {
	sharedSafeCoverLocTrOnce.Do(func() {
		sharedSafeCoverLocTr = buildSafeCoverTransport(true)
	})
	return sharedSafeCoverLocTr
}

var (
	ffmpegMaxRedirMu    sync.Mutex
	ffmpegMaxRedirCache = map[string]bool{}
)

func ffmpegSupportsMaxRedirects(ffmpegBin string) bool {
	ffmpegMaxRedirMu.Lock()
	if ok, exists := ffmpegMaxRedirCache[ffmpegBin]; exists {
		ffmpegMaxRedirMu.Unlock()
		return ok
	}
	ffmpegMaxRedirMu.Unlock()

	cctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, ffmpegBin, "-h", "protocol=http").CombinedOutput()
	supported := strings.Contains(string(out), "max_redirects")
	var exitErr *exec.ExitError
	// Only cache definitive results; transient timeout or launch failure may retry later.
	if cctx.Err() == nil && (err == nil || errors.As(err, &exitErr)) {
		ffmpegMaxRedirMu.Lock()
		ffmpegMaxRedirCache[ffmpegBin] = supported
		ffmpegMaxRedirMu.Unlock()
	}
	return supported
}

func drainCoverPreflightResp(resp *http.Response) {
	if resp == nil || resp.Body == nil {
		return
	}
	if resp.ContentLength >= 0 && resp.ContentLength <= 4096 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	}
	_ = resp.Body.Close()
}

// resolveSafeCoverDirectURL follows redirects with SSRF validation (via safeCoverHTTPClientForOrigin)
// and returns the final safe direct URL so ffmpeg never follows untrusted redirects itself.
func resolveSafeCoverDirectURL(ctx context.Context, rawURL, ua string) (string, error) {
	return resolveSafeCoverDirectURLWithLocal(ctx, rawURL, ua, storage.IsLocalOrPrivateOrigin(rawURL))
}

func resolveSafeCoverDirectURLWithLocal(ctx context.Context, rawURL, ua string, allowLocal bool) (string, error) {
	if err := storage.ValidateDirectURL(ctx, rawURL, allowLocal); err != nil {
		return "", err
	}
	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cleanUA := strings.TrimSpace(strings.NewReplacer("\r", "", "\n", "", "\x00", "").Replace(ua))
	req, err := http.NewRequestWithContext(pctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Range", "bytes=0-0")
	if cleanUA != "" {
		req.Header.Set("User-Agent", cleanUA)
	}
	c := newSafeCoverHTTPClientWithLocal(allowLocal, 10*time.Second)
	resp, err := c.Do(req)
	if err != nil {
		return "", err
	}
	status := resp.StatusCode
	finalURL := rawURL
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL.String()
	}
	drainCoverPreflightResp(resp)
	// Fallback to HEAD when server rejects ranged GET without redirecting.
	if finalURL == rawURL && (status == http.StatusMethodNotAllowed || status == http.StatusRequestedRangeNotSatisfiable || status == http.StatusNotImplemented) {
		hreq, herr := http.NewRequestWithContext(pctx, http.MethodHead, rawURL, nil)
		if herr == nil {
			if cleanUA != "" {
				hreq.Header.Set("User-Agent", cleanUA)
			}
			hresp, hderr := c.Do(hreq)
			if hderr != nil {
				return "", hderr
			}
			if hresp.Request != nil && hresp.Request.URL != nil {
				finalURL = hresp.Request.URL.String()
			}
			drainCoverPreflightResp(hresp)
		}
	}
	if err := validateCoverRemoteURL(ctx, finalURL); err != nil {
		return "", err
	}
	if err := storage.ValidateDirectURL(ctx, finalURL, allowLocal); err != nil {
		return "", err
	}
	return finalURL, nil
}

func newSafeCoverHTTPClient(timeout time.Duration) *http.Client {
	return newSafeCoverHTTPClientForOrigin("", timeout)
}

func newSafeCoverHTTPClientForOrigin(origURL string, timeout time.Duration) *http.Client {
	return newSafeCoverHTTPClientWithLocal(storage.IsLocalOrPrivateOrigin(origURL), timeout)
}

func newSafeCoverHTTPClientWithLocal(allowLocal bool, timeout time.Duration) *http.Client {
	tr := getSharedSafeCoverPublicTransport()
	if allowLocal {
		tr = getSharedSafeCoverLocalTransport()
	}
	return &http.Client{
		Transport: tr,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return fmt.Errorf("重定向次数过多")
			}
			if len(via) > 0 && strings.EqualFold(via[len(via)-1].URL.Scheme, "https") && strings.EqualFold(req.URL.Scheme, "http") {
				return fmt.Errorf("安全保护：禁止从 HTTPS 降级重定向至 HTTP")
			}
			if err := validateCoverRemoteURL(req.Context(), req.URL.String()); err != nil {
				return err
			}
			if err := storage.ValidateDirectURL(req.Context(), req.URL.String(), allowLocal); err != nil {
				return err
			}
			if len(via) > 0 && !strings.EqualFold(req.URL.Host, via[len(via)-1].URL.Host) {
				req.Header.Del("Authorization")
				req.Header.Del("Cookie")
			}
			return nil
		},
	}
}

// ExtractVideoCoverWithStem saves a cover image using targetStem (when non-empty) so the cover
// filename aligns with renamed/disambiguated .strm outputs.
func ExtractVideoCoverWithStem(ctx context.Context, drv storage.Driver, entry storage.Entry, dstDir, targetStem string, thumbPlugin ResolvedPlugin) (string, bool, error) {
	if !thumbPlugin.Enabled {
		return "", false, nil
	}
	stem := strings.TrimSpace(targetStem)
	if stem == "" {
		stem = strings.TrimSuffix(entry.Name, filepath.Ext(entry.Name))
	}
	tpl := strings.TrimSpace(cfgStr(thumbPlugin.Config, "template", "{name}.jpg"))
	if tpl == "" {
		tpl = "{name}.jpg"
	}
	// Guard against path traversal in cover template.
	coverName := filepath.Base(strings.ReplaceAll(strings.ReplaceAll(tpl, "{name}", stem), "\\", "/"))
	if coverName == "" || coverName == "." || coverName == ".." {
		coverName = stem + ".jpg"
	}
	coverPath, err := storage.SafeJoin(dstDir, coverName)
	if err != nil {
		return "", false, fmt.Errorf("非法封面输出路径: %w", err)
	}
	if _, err := os.Stat(coverPath); err == nil {
		return coverPath, false, nil
	}
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return "", false, err
	}
	ua := strings.TrimSpace(cfgStr(thumbPlugin.Config, "userAgent", ""))
	driverAllowLocal := drv != nil && isSelfHostedDriverType(drv.Type())

	// 1. Prefer cloud preview thumbnail URL when available (atomic temp + strict magic-byte validation).
	if cfgBool(thumbPlugin.Config, "preferCloudThumb", true) && (strings.HasPrefix(entry.ThumbURL, "http://") || strings.HasPrefix(entry.ThumbURL, "https://")) {
		thumbAllowLocal := storage.IsLocalOrPrivateOrigin(entry.ThumbURL)
		if drv != nil {
			thumbAllowLocal = driverAllowLocal
		}
		if verr := validateCoverRemoteURL(ctx, entry.ThumbURL); verr == nil && storage.ValidateDirectURL(ctx, entry.ThumbURL, thumbAllowLocal) == nil {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, entry.ThumbURL, nil)
			if err == nil {
				if ua != "" {
					req.Header.Set("User-Agent", ua)
				}
				c := newSafeCoverHTTPClientWithLocal(thumbAllowLocal, 15*time.Second)
				if resp, err := c.Do(req); err == nil {
					func() {
						defer resp.Body.Close()
						if resp.StatusCode >= 400 {
							return
						}
						data, rerr := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
						if rerr != nil || len(data) == 0 {
							return
						}
						if detectStrictImageMagic(data) == "" {
							return
						}
						ext := filepath.Ext(coverPath)
						tmpF, terr := os.CreateTemp(dstDir, ".cirro-cover-*"+ext)
						if terr != nil {
							return
						}
						tmpPath := tmpF.Name()
						if _, werr := tmpF.Write(data); werr != nil {
							_ = tmpF.Close()
							_ = os.Remove(tmpPath)
							return
						}
						_ = tmpF.Sync()
						_ = tmpF.Close()
						_ = os.Chmod(tmpPath, 0o644)
						if rerr := os.Rename(tmpPath, coverPath); rerr != nil {
							_ = os.Remove(tmpPath)
						}
					}()
					if _, serr := os.Stat(coverPath); serr == nil {
						return coverPath, true, nil
					}
				}
			}
		}
	}

	// 2. Fallback to system ffmpeg frame extraction with User-Agent header (atomic temp file).
	if !cfgBool(thumbPlugin.Config, "ffmpegFallback", true) {
		return "", false, nil
	}
	ffmpegBin, err := exec.LookPath("ffmpeg")
	if err != nil {
		return "", false, fmt.Errorf("未检测到系统 ffmpeg，已跳过抽帧封面提取")
	}
	srcURL, _, err := drv.ResolveDirectURL(ctx, entry.Path, entry.FileID)
	if err != nil || srcURL == "" {
		return "", false, err
	}
	protoWhitelist := "http,https,tcp,tls"
	if strings.HasPrefix(srcURL, "file://") {
		if drv.Type() != "local" {
			return "", false, fmt.Errorf("安全保护：禁止远端驱动返回 file:// 协议提取封面")
		}
		lp, ok := storage.ParseLocalFileURL(srcURL)
		if !ok {
			return "", false, fmt.Errorf("无效的本地 file:// 源地址")
		}
		if rooted, okRoot := drv.(interface{ RootDir() string }); okRoot {
			absRoot, err1 := filepath.Abs(rooted.RootDir())
			absLP, err2 := filepath.Abs(lp)
			if err1 != nil || err2 != nil {
				return "", false, fmt.Errorf("安全保护：无法校验本地封面源路径边界")
			}
			realRoot, err1 := filepath.EvalSymlinks(absRoot)
			realLP, err2 := filepath.EvalSymlinks(absLP)
			if err1 != nil || err2 != nil {
				return "", false, fmt.Errorf("安全保护：无法解析本地封面源真实路径")
			}
			rel, rerr := filepath.Rel(realRoot, realLP)
			if rerr != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return "", false, fmt.Errorf("安全保护：本地封面源路径越出存储根目录")
			}
			lp = realLP
		}
		srcURL = lp
		protoWhitelist = "file"
	} else if !strings.HasPrefix(srcURL, "http://") && !strings.HasPrefix(srcURL, "https://") {
		return "", false, fmt.Errorf("不支持的封面提取源协议")
	} else if err := validateCoverRemoteURL(ctx, srcURL); err != nil {
		return "", false, fmt.Errorf("安全保护：拒绝访问不安全的封面提取源地址: %w", err)
	} else {
		srcAllowLocal := storage.IsLocalOrPrivateOrigin(srcURL)
		if drv != nil {
			srcAllowLocal = driverAllowLocal
		}
		resolvedURL, rerr := resolveSafeCoverDirectURLWithLocal(ctx, srcURL, ua, srcAllowLocal)
		if rerr != nil {
			return "", false, fmt.Errorf("安全保护：封面提取源地址预检失败: %w", rerr)
		}
		srcURL = resolvedURL
	}
	secInt := cfgInt(thumbPlugin.Config, "sec", 12)
	if secInt < 0 {
		secInt = 0
	} else if secInt > 3600 {
		secInt = 3600
	}
	ua = strings.NewReplacer("\r", "", "\n", "", "\x00", "").Replace(ua)
	widthInt := cfgInt(thumbPlugin.Config, "width", 640)
	if widthInt < 64 || widthInt > 3840 {
		widthInt = 640
	}
	ext := filepath.Ext(coverPath)
	if ext == "" {
		ext = ".jpg"
	}
	tmpF, terr := os.CreateTemp(dstDir, ".cirro-cover-*"+ext)
	if terr != nil {
		return "", false, terr
	}
	tmpPath := tmpF.Name()
	_ = tmpF.Close()
	defer func() {
		if tmpPath != "" {
			_ = os.Remove(tmpPath)
		}
	}()
	args := []string{"-y", "-protocol_whitelist", protoWhitelist}
	if (strings.HasPrefix(srcURL, "http://") || strings.HasPrefix(srcURL, "https://")) && ffmpegSupportsMaxRedirects(ffmpegBin) {
		args = append(args, "-max_redirects", "0")
	}
	args = append(args, "-ss", strconv.Itoa(secInt))
	if ua != "" && (strings.HasPrefix(srcURL, "http://") || strings.HasPrefix(srcURL, "https://")) {
		args = append(args, "-user_agent", ua)
	}
	args = append(args, "-i", srcURL, "-vframes", "1", "-vf", fmt.Sprintf("scale=%d:-1", widthInt), tmpPath)
	ffCtx, ffCancel := context.WithTimeout(ctx, 25*time.Second)
	defer ffCancel()
	cmd := exec.CommandContext(ffCtx, ffmpegBin, args...)
	cmd.Stderr = &limitedWriter{max: 8 << 10}
	if err := cmd.Run(); err != nil {
		return "", false, fmt.Errorf("ffmpeg 提取封面失败: %w", err)
	}
	info, serr := os.Lstat(tmpPath)
	if serr != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 8<<20 {
		return "", false, fmt.Errorf("ffmpeg 产出封面无效")
	}
	tf, oerr := os.Open(tmpPath)
	if oerr != nil {
		return "", false, fmt.Errorf("ffmpeg 产出封面无效")
	}
	hdr, rerr := io.ReadAll(io.LimitReader(tf, 32))
	_ = tf.Close()
	if rerr != nil || detectStrictImageMagic(hdr) == "" {
		return "", false, fmt.Errorf("ffmpeg 产出封面无效")
	}
	_ = os.Chmod(tmpPath, 0o644)
	if err := os.Rename(tmpPath, coverPath); err != nil {
		return "", false, err
	}
	tmpPath = ""
	return coverPath, true, nil
}

type limitedWriter struct {
	buf bytes.Buffer
	max int
}

func (lw *limitedWriter) Write(p []byte) (int, error) {
	rem := lw.max - lw.buf.Len()
	if rem > 0 {
		if len(p) > rem {
			_, _ = lw.buf.Write(p[:rem])
		} else {
			_, _ = lw.buf.Write(p)
		}
	}
	return len(p), nil
}

var (
	fnosDebounceMu  sync.Mutex
	fnosLastRefresh = make(map[string]time.Time)
)

// ResetFnosRefreshCache clears the per-(host,path) fnOS refresh debounce cache.
func ResetFnosRefreshCache() {
	fnosDebounceMu.Lock()
	fnosLastRefresh = make(map[string]time.Time)
	fnosDebounceMu.Unlock()
}

// NotifyFnosRefresh calls fnOS media server refresh with optional per-(host,path) debounce
// and surfaces token expiration explicitly.
func NotifyFnosRefresh(ctx context.Context, fnosPlugin ResolvedPlugin, fallbackServer store.MediaServer, targetPath string) error {
	cfgHost := strings.TrimRight(cfgNonEmptyStr(fnosPlugin.Config, "host", ""), "/")
	fbHost := strings.TrimRight(strings.TrimSpace(fallbackServer.Host), "/")
	// Only fall back to ext_fnos.host when the target media server has no host of its own,
	// so multi-fnOS deployments never get hijacked by a single plugin host.
	host := fbHost
	if host == "" {
		host = cfgHost
	}
	if host == "" {
		return fmt.Errorf("未配置飞牛影视服务地址")
	}
	if _, err := validateMediaServerBaseURL(host); err != nil {
		return fmt.Errorf("飞牛影视服务地址不合法：%w", err)
	}
	hostChanged := fbHost == "" && cfgHost != ""
	debounceSec := cfgInt(fnosPlugin.Config, "debounce", 8)
	debKey := strings.ToLower(host) + "|" + targetPath
	if debounceSec > 0 {
		fnosDebounceMu.Lock()
		last, ok := fnosLastRefresh[debKey]
		fnosDebounceMu.Unlock()
		if ok && time.Since(last) < time.Duration(debounceSec)*time.Second {
			return nil
		}
	}
	var token string
	if fbHost != "" {
		token = strings.TrimSpace(fallbackServer.APIKey)
		if token == "" && (cfgHost == "" || strings.EqualFold(cfgHost, fbHost)) {
			token = cfgNonEmptyStr(fnosPlugin.Config, "token", "")
		}
	} else {
		token = cfgNonEmptyStr(fnosPlugin.Config, "token", "")
		if token == "" && !hostChanged {
			token = strings.TrimSpace(fallbackServer.APIKey)
		}
	}
	endpoint := host + "/api/v1/library/refresh"
	rawBody, merr := json.Marshal(map[string]string{"path": targetPath})
	if merr != nil {
		return merr
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawBody))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := mediaRefreshHTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("飞牛影视刷新失败：%s", SanitizeErrForLog(err))
	}
	drainAndClose(resp.Body)
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return fmt.Errorf("飞牛影视令牌已过期（HTTP %d），请在插件设置中更新", resp.StatusCode)
	}
	if resp.StatusCode >= 400 {
		return fmt.Errorf("飞牛影视刷新失败（HTTP %d）", resp.StatusCode)
	}
	if debounceSec > 0 {
		now := time.Now()
		expireBefore := now.Add(-max(time.Duration(debounceSec)*time.Second, 10*time.Minute))
		fnosDebounceMu.Lock()
		if len(fnosLastRefresh) > 1024 {
			for k, ts := range fnosLastRefresh {
				if ts.Before(expireBefore) {
					delete(fnosLastRefresh, k)
				}
			}
			if len(fnosLastRefresh) > 1024 {
				fnosLastRefresh = make(map[string]time.Time)
			}
		}
		fnosLastRefresh[debKey] = now
		fnosDebounceMu.Unlock()
	}
	return nil
}
