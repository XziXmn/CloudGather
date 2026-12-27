package engine

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

var (
	magicVarRe      = regexp.MustCompile(`\{([^}]*)\}`)
	epRe            = regexp.MustCompile(`(?i)(?:S(\d{1,2})E(\d{1,3})|第\s*(\d{1,3})\s*[集话話]|(?:^|[\s._\-\(\[])E[Pp]?(\d{2,3})(?:$|[\s._\-\)\]])|-\s*(\d{2,3})\s*(?:[\-_\(\[]|\s+(?:1080p|2160p|720p|4K|REMUX|x264|x265|HEVC)))`)
	yearDigitsRe    = regexp.MustCompile(`(?:19|20)\d{2}`)
	qualityRe       = regexp.MustCompile(`(?i)(?:^|[\s._\-\(\[【])(2160p|4K|1080p|720p|480p|REMUX)(?:$|[\s._\-\)\]】])`)
	noisePrefixRe   = regexp.MustCompile(`^(?:\[[^\]]*\]|【[^】]*】)\s*`)
	techNoiseRe     = regexp.MustCompile(`(?i)(?:^|[\s._\-\(\[【])(?:S\d{1,2}E\d{1,3}|第\s*\d{1,3}\s*[集话話]|WEB[- .]?DL|WEB[- .]?Rip|Blu[- .]?Ray|BD[- .]?Rip|BDRemux|HDTV|DVD[- .]?Rip|CAMRip|HDTS|HDR10\+?|HDR10Plus|HDR|DoVi|DV|Dolby(?:[\s._-]*(?:Vision|Atmos))?|Atmos|TrueHD|DTS(?:[\s._-]*HD)?(?:[\s._-]*(?:MA|HR))?|LPCM|AAC(?:\d\.\d)?|DDP(?:\d(?:\.\d)?)?|DD\+|DD\d\.\d|EAC3|AC3|FLAC|Opus|H\.?26[45]|x26[45]|HEVC|AVC|AV1|10bit|8bit|2160p|1080[pi]|720p|576p|480p|4K|UHD|SDR|REMUX|国语|粤语|中字|双语|简繁|内封|内嵌|特效字幕)(?:$|[\s._\-\)\]】])`)
	editionNoiseRe  = regexp.MustCompile(`(?i)(?:[\s._\-\(\[【])(?:PROPER|REPACK|INTERNAL|EXTENDED|UNRATED|UNCUT|THEATRICAL|DIRECTOR'?S?[\s._-]*CUT|REMASTERED|IMAX|HYBRID|MULTI|DUAL|COMPLETE|NF|AMZN|DSNP|ATVP|HMAX|HULU|PMTP|WEBMux)(?:$|[\s._\-\)\]】])`)
	cjkLatinSplitRe = regexp.MustCompile(`^([\p{Han}][\p{Han}0-9\s:：·\-—]*?)\s+[A-Za-z][A-Za-z0-9\s:：.\-_'’&!]*$`)
)

func isTokenDelim(b byte) bool {
	if b >= 0x80 {
		return true
	}
	switch b {
	case ' ', '\t', '.', '_', '-', '(', ')', '[', ']', '/':
		return true
	default:
		return false
	}
}

func trimLeftBracketBefore(s string, pos int) int {
	cut := pos
	for cut > 0 {
		b := s[cut-1]
		if b == ' ' || b == '\t' || b == '.' || b == '_' || b == '-' || b == '(' || b == '[' {
			cut--
			continue
		}
		if strings.HasSuffix(s[:cut], "【") {
			cut -= len("【")
			continue
		}
		break
	}
	return cut
}

func findReleaseYear(s string, maxEnd int) (year string, cutPos int) {
	cutPos = -1
	locs := yearDigitsRe.FindAllStringIndex(s, -1)
	if len(locs) == 0 {
		return "", -1
	}
	var fallbackYear string
	for _, loc := range locs {
		start, end := loc[0], loc[1]
		if start > 0 && !isTokenDelim(s[start-1]) {
			continue
		}
		if end < len(s) && !isTokenDelim(s[end]) {
			continue
		}
		yStr := s[start:end]
		y, err := strconv.Atoi(yStr)
		if err != nil || y < 1900 || y > 2030 {
			continue
		}
		if start > 0 {
			if fallbackYear == "" {
				fallbackYear = yStr
			}
			if end <= maxEnd {
				year = yStr
				cutPos = trimLeftBracketBefore(s, start)
			}
		}
	}
	if year == "" {
		year = fallbackYear
	}
	return year, cutPos
}

func extractCleanTitleAndYear(rawStem string) (clean, year string, season, episode int, quality string) {
	stem := strings.TrimSpace(rawStem)
	// Remove leading release group tags like [Nekomoe] or 【压制组】
	for {
		next := noisePrefixRe.ReplaceAllString(stem, "")
		if next == stem {
			break
		}
		stem = next
	}
	if m := qualityRe.FindStringSubmatch(stem); len(m) > 1 {
		quality = strings.ToLower(m[1])
		if quality == "4k" {
			quality = "2160p"
		}
	}
	epPos := -1
	if loc := epRe.FindStringSubmatchIndex(stem); len(loc) > 0 {
		epPos = loc[0]
		m := epRe.FindStringSubmatch(stem)
		if m[1] != "" && m[2] != "" {
			season, _ = strconv.Atoi(m[1])
			episode, _ = strconv.Atoi(m[2])
		} else if m[3] != "" {
			season = 1
			episode, _ = strconv.Atoi(m[3])
		} else if m[4] != "" {
			season = 1
			episode, _ = strconv.Atoi(m[4])
		} else if m[5] != "" {
			season = 1
			episode, _ = strconv.Atoi(m[5])
		}
	}
	preNoiseEnd := len(stem)
	if epPos >= 0 && epPos < preNoiseEnd {
		preNoiseEnd = epPos
	}
	if loc := techNoiseRe.FindStringIndex(stem); len(loc) > 0 && loc[0] < preNoiseEnd {
		preNoiseEnd = loc[0]
	}
	year, yearCutPos := findReleaseYear(stem, preNoiseEnd)
	cutPos := preNoiseEnd
	if yearCutPos >= 0 && yearCutPos < cutPos {
		cutPos = yearCutPos
	}
	if cutPos > 0 {
		if loc := editionNoiseRe.FindStringIndex(stem[:cutPos]); len(loc) > 0 {
			prefix := strings.Trim(stem[:loc[0]], " \t._-([{【")
			if prefix != "" {
				cutPos = loc[0]
			}
		}
	}
	clean = stem[:cutPos]
	clean = strings.ReplaceAll(strings.ReplaceAll(clean, ".", " "), "_", " ")
	clean = strings.Join(strings.Fields(clean), " ")
	clean = strings.Trim(clean, " .-_·:：([{【")
	return clean, year, season, episode, quality
}

// RenderMagicTemplate expands {prefix,var:pad,suffix} expressions cleanly.
func RenderMagicTemplate(tpl string, vars map[string]string) string {
	return magicVarRe.ReplaceAllStringFunc(tpl, func(token string) string {
		inner := strings.TrimSuffix(strings.TrimPrefix(token, "{"), "}")
		var prefix, body, suffix string
		parts := strings.Split(inner, ",")
		switch len(parts) {
		case 1:
			body = strings.TrimSpace(parts[0])
		case 2:
			prefix = parts[0]
			body = strings.TrimSpace(parts[1])
		default:
			prefix = parts[0]
			body = strings.TrimSpace(parts[1])
			suffix = strings.Join(parts[2:], ",")
		}
		pad := 0
		name := body
		if idx := strings.Index(body, ":"); idx >= 0 {
			name = strings.TrimSpace(body[:idx])
			if n, err := strconv.Atoi(strings.TrimSpace(body[idx+1:])); err == nil && n > 0 {
				pad = n
			}
		}
		val := strings.TrimSpace(vars[name])
		if val == "" {
			return ""
		}
		if pad > 0 && len(val) < pad {
			if _, err := strconv.Atoi(val); err == nil {
				val = strings.Repeat("0", pad-len(val)) + val
			}
		}
		return prefix + val + suffix
	})
}

// ParseMediaInfo extracts best-effort title, year, season, episode, quality from filename.
func ParseMediaInfo(filename string) (title, year string, season, episode int, quality string) {
	ext := filepath.Ext(filename)
	stem := strings.TrimSuffix(filename, ext)
	clean, year, season, episode, quality := extractCleanTitleAndYear(stem)
	if clean == "" {
		clean = stem
	}
	return clean, year, season, episode, quality
}

// ShortenMediaTitle trims release noise, optional trailing English subtitle after a Chinese main title,
// and enforces a safe rune-level max length (word-boundary aware for Latin titles).
func ShortenMediaTitle(rawTitle string, stripEnglishAlias bool, maxRunes int) string {
	s, _, _, _, _ := extractCleanTitleAndYear(rawTitle)
	if stripEnglishAlias && hasHanRune(s) {
		if m := cjkLatinSplitRe.FindStringSubmatch(s); len(m) > 1 {
			cand := strings.Trim(strings.TrimSpace(m[1]), " .-_·:：—")
			if cand != "" {
				s = cand
			}
		}
	}
	s = strings.Trim(s, " .-_·:：&")
	if maxRunes > 0 {
		rs := []rune(s)
		if len(rs) > maxRunes {
			if !hasHanRune(s) {
				if rs[maxRunes] == ' ' {
					s = string(rs[:maxRunes])
				} else {
					lastSp := -1
					for i := maxRunes - 1; i >= 0; i-- {
						if rs[i] == ' ' {
							lastSp = i
							break
						}
					}
					if lastSp >= maxRunes/3 && lastSp > 0 {
						s = string(rs[:lastSp])
					} else {
						s = string(rs[:maxRunes])
					}
				}
			} else {
				s = string(rs[:maxRunes])
			}
			s = strings.TrimSpace(strings.Trim(s, " .-_·:：&"))
		}
	}
	return strings.TrimSpace(s)
}

func hasHanRune(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

// RenamePreviewRow represents one file diff in the 4-mode batch renamer.
type RenamePreviewRow struct {
	ID       string `json:"id"`
	Path     string `json:"path"`
	OldName  string `json:"oldName"`
	NewName  string `json:"newName"`
	Conflict bool   `json:"conflict"`
}

// RenameRequest configures batch rename preview/apply.
type RenameRequest struct {
	StorageID           string   `json:"storageId"`
	DirPath             string   `json:"dirPath"`
	Mode                string   `json:"mode"` // meta|template|regex|seq
	Template            string   `json:"template"`
	RegexFind           string   `json:"regexFind"`
	RegexRep            string   `json:"regexRep"`
	SeqPrefix           string   `json:"seqPrefix"`
	SeqSuffix           string   `json:"seqSuffix"`
	SeqStart            int      `json:"seqStart"`
	SeqStep             int      `json:"seqStep"`
	SeqPad              int      `json:"seqPad"`
	PickedTitle         string   `json:"pickedTitle,omitempty"`
	PickedOriginalTitle string   `json:"pickedOriginalTitle,omitempty"`
	PickedYear          string   `json:"pickedYear,omitempty"`
	PickedTMDBID        int      `json:"pickedTmdbId,omitempty"`
	SkipIDs             []string `json:"skipIds"`
	Files               []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		Path string `json:"path"`
	} `json:"files"`
}

// ComputeRenamePreview evaluates all 4 rename modes and flags case-insensitive collisions.
func ComputeRenamePreview(req RenameRequest) []RenamePreviewRow {
	rows := make([]RenamePreviewRow, 0, len(req.Files))
	seen := make(map[string]int)
	seq := req.SeqStart
	if seq < 0 {
		seq = 0
	}
	step := req.SeqStep
	if step <= 0 {
		step = 1
	}
	pad := req.SeqPad
	if pad <= 0 {
		pad = 2
	}
	var compiled *regexp.Regexp
	if req.Mode == "regex" && req.RegexFind != "" {
		compiled, _ = regexp.Compile(req.RegexFind)
	}

	splitCompoundExt := func(name string) (stem, ext string) {
		low := strings.ToLower(name)
		for _, compound := range []string{".iso.strm", ".mkv.strm", ".mp4.strm"} {
			if strings.HasSuffix(low, compound) {
				return name[:len(name)-len(compound)], name[len(name)-len(compound):]
			}
		}
		ext = filepath.Ext(name)
		return strings.TrimSuffix(name, ext), ext
	}

	for _, f := range req.Files {
		stem, ext := splitCompoundExt(f.Name)
		title, year, season, ep, quality := ParseMediaInfo(stem + ext)
		hasEpisode := ep > 0
		hasSE := strings.Contains(strings.ToUpper(f.Name), "S00E") || (season > 0 && hasEpisode)
		if req.PickedTitle != "" {
			title = req.PickedTitle
		}
		origTitle := title
		if req.PickedOriginalTitle != "" {
			origTitle = req.PickedOriginalTitle
		}
		if req.PickedYear != "" {
			year = req.PickedYear
		}
		tmdbStr := ""
		if req.PickedTMDBID > 0 {
			tmdbStr = strconv.Itoa(req.PickedTMDBID)
		}
		// Preserve S00 specials; only default missing season to 1 when an episode exists.
		if !hasSE && hasEpisode {
			season = 1
		}
		next := f.Name
		switch req.Mode {
		case "meta":
			base := title
			if year != "" {
				base = fmt.Sprintf("%s (%s)", title, year)
			}
			if hasEpisode {
				base += fmt.Sprintf(" - S%02dE%02d", season, ep)
			}
			if quality != "" {
				base += fmt.Sprintf(" [%s]", quality)
			}
			next = base + ext
		case "template":
			tpl := req.Template
			if tpl == "" {
				if hasEpisode {
					tpl = "{title}{ (,year,)} - S{season:2}E{episode:2}"
				} else {
					tpl = "{title}{ (,year,)}"
				}
			}
			epStr := ""
			seasonStr := ""
			if hasEpisode {
				epStr = strconv.Itoa(ep)
				seasonStr = strconv.Itoa(season)
			}
			vars := map[string]string{
				"title":          title,
				"title_original": origTitle,
				"orig":           stem,
				"ext":            strings.TrimPrefix(ext, "."),
				"year":           year,
				"season":         seasonStr,
				"episode":        epStr,
				"quality":        quality,
				"episode_name":   "",
				"ep_title":       "",
				"tmdbid":         tmdbStr,
			}
			rendered := strings.TrimSpace(RenderMagicTemplate(tpl, vars))
			if rendered == "" {
				rendered = stem
			}
			next = rendered + ext
		case "regex":
			if compiled != nil {
				rep := strings.TrimSpace(compiled.ReplaceAllString(stem, req.RegexRep))
				if rep == "" {
					rep = stem
				}
				next = rep + ext
			}
		case "seq":
			n := seq
			seq += step
			next = fmt.Sprintf("%s%0*d%s%s", req.SeqPrefix, pad, n, req.SeqSuffix, ext)
		}
		next = SanitizeFilenameText(next, "_", true, false)
		if next == "" {
			next = f.Name
		}
		seen[strings.ToLower(next)]++
		rows = append(rows, RenamePreviewRow{ID: f.ID, Path: f.Path, OldName: f.Name, NewName: next})
	}
	for i := range rows {
		if seen[strings.ToLower(rows[i].NewName)] > 1 {
			rows[i].Conflict = true
		}
	}
	return rows
}
