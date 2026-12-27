package engine

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

var (
	magicVarRe = regexp.MustCompile(`\{([^}]*)\}`)
	epRe       = regexp.MustCompile(`(?i)(?:S(\d{1,2})E(\d{1,3})|(?:^|[\s\-_\[\(])E[Pp]?(\d{1,3})(?:$|[\s\-_\]\)])|[\s\-_]\s*(\d{1,2})\s*[\s\-_](?:1080p|2160p|720p|4K|REMUX|x264|x265|HEVC))`)
	yearRe     = regexp.MustCompile(`(?:^|[^\d])((?:19|20)\d{2})(?:[^\d]|$)`)
	qualityRe  = regexp.MustCompile(`(?i)(2160p|4K|1080p|720p|480p|REMUX)`)
)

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
	// Remove leading release group tags like [Nekomoe]
	stem = regexp.MustCompile(`^\[[^\]]+\]\s*`).ReplaceAllString(stem, "")
	if m := qualityRe.FindStringSubmatch(stem); len(m) > 1 {
		quality = strings.ToLower(m[1])
		if quality == "4k" {
			quality = "2160p"
		}
	}
	if m := yearRe.FindStringSubmatch(stem); len(m) > 1 {
		year = m[1]
	}
	if m := epRe.FindStringSubmatch(stem); len(m) > 0 {
		if m[1] != "" && m[2] != "" {
			season, _ = strconv.Atoi(m[1])
			episode, _ = strconv.Atoi(m[2])
		} else if m[3] != "" {
			season = 1
			episode, _ = strconv.Atoi(m[3])
		} else if m[4] != "" {
			season = 1
			episode, _ = strconv.Atoi(m[4])
		}
	}
	clean := regexp.MustCompile(`(?i)[\.\s_-]*(S\d{1,2}E\d{1,3}|2160p|1080p|720p|480p|REMUX|x264|x265|HEVC|19\d{2}|20\d{2}).*`).ReplaceAllString(stem, "")
	clean = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(clean, ".", " "), "_", " "))
	if clean == "" {
		clean = stem
	}
	return clean, year, season, episode, quality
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
