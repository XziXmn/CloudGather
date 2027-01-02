package engine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const defaultProtectionStateFile = "strm_protection_state.json"

type protectionState struct {
	Protected      map[string]int `json:"protected"`
	Threshold      int            `json:"threshold"`
	GraceScans     int            `json:"grace_scans"`
	MaxDeleteRatio float64        `json:"max_delete_ratio"`
}

// StrmProtectionManager implements the 5-fold anti-accidental-deletion state machine
// ported 1:1 from CloudGather V1 core/strm_protection.py.
type StrmProtectionManager struct {
	TargetDir      string
	StateFile      string
	Threshold      int
	MinFileCount   int
	GraceScans     int
	MaxDeleteRatio float64
	Protected      map[string]int
}

func (m *StrmProtectionManager) SetMinFileCount(n int) {
	if n < 0 {
		n = 0
	}
	m.MinFileCount = n
}

func NewStrmProtectionManager(targetDir string, threshold, graceScans int, maxDeleteRatio float64) *StrmProtectionManager {
	return NewStrmProtectionManagerForPipeline(targetDir, "", threshold, graceScans, maxDeleteRatio)
}

func NewStrmProtectionManagerForPipeline(targetDir, pipelineID string, threshold, graceScans int, maxDeleteRatio float64) *StrmProtectionManager {
	if threshold < 0 {
		threshold = 0
	}
	if graceScans < 1 {
		graceScans = 3
	}
	if maxDeleteRatio < 0 {
		maxDeleteRatio = 0.3
	} else if maxDeleteRatio > 1.0 {
		maxDeleteRatio = 1.0
	}
	stateName := defaultProtectionStateFile
	if safeID := strings.TrimSpace(pipelineID); safeID != "" {
		var b strings.Builder
		for _, r := range safeID {
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
				b.WriteRune(r)
			} else {
				b.WriteByte('_')
			}
		}
		stateName = ".cirro_protect_" + b.String() + ".json"
	}
	m := &StrmProtectionManager{
		TargetDir:      targetDir,
		StateFile:      filepath.Join(targetDir, stateName),
		Threshold:      threshold,
		GraceScans:     graceScans,
		MaxDeleteRatio: maxDeleteRatio,
		Protected:      make(map[string]int),
	}
	m.load()
	return m
}

func (m *StrmProtectionManager) load() {
	raw, err := os.ReadFile(m.StateFile)
	if err != nil {
		return
	}
	var st protectionState
	if err := json.Unmarshal(raw, &st); err != nil {
		return
	}
	if st.Protected != nil {
		m.Protected = st.Protected
	}
}

func (m *StrmProtectionManager) save() error {
	return m.saveWithMap(m.Protected)
}

func (m *StrmProtectionManager) saveWithMap(prot map[string]int) error {
	if err := os.MkdirAll(filepath.Dir(m.StateFile), 0o755); err != nil {
		return err
	}
	payload, err := json.MarshalIndent(protectionState{
		Protected:      prot,
		Threshold:      m.Threshold,
		GraceScans:     m.GraceScans,
		MaxDeleteRatio: m.MaxDeleteRatio,
	}, "", "  ")
	if err != nil {
		return err
	}
	tmpF, err := os.CreateTemp(filepath.Dir(m.StateFile), ".cirro-protect-*.tmp")
	if err != nil {
		return err
	}
	tmp := tmpF.Name()
	if _, err := tmpF.Write(payload); err != nil {
		_ = tmpF.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := tmpF.Sync(); err != nil {
		_ = tmpF.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := tmpF.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	_ = os.Chmod(tmp, 0o644)
	if err := os.Rename(tmp, m.StateFile); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func (m *StrmProtectionManager) toRel(p string) string {
	rel, err := filepath.Rel(m.TargetDir, p)
	if err != nil {
		return filepath.ToSlash(p)
	}
	return filepath.ToSlash(rel)
}

func (m *StrmProtectionManager) toAbs(rel string) string {
	return filepath.Join(m.TargetDir, filepath.FromSlash(rel))
}

// Process evaluates candidate deletions against threshold, delete ratio, grace scans,
// regression recovery, and scan completeness.
func (m *StrmProtectionManager) Process(toDelete, present []string, totalExisting int, scanComplete bool) (approved []string, protectedCount int, returnedCount int) {
	return m.ProcessScoped(toDelete, present, totalExisting, scanComplete, "")
}

// ProcessScoped evaluates candidate deletions scoped to scopePrefix so partial subpath runs
// never purge or release grace-run counters belonging to unrelated sibling directories.
func (m *StrmProtectionManager) ProcessScoped(toDelete, present []string, totalExisting int, scanComplete bool, scopePrefix string) (approved []string, protectedCount int, returnedCount int) {
	if !scanComplete {
		return nil, len(m.Protected), 0
	}

	scope := strings.Trim(filepath.ToSlash(strings.TrimSpace(scopePrefix)), "/")
	if scope == "." {
		scope = ""
	}
	inScope := func(rel string) bool {
		if scope == "" {
			return true
		}
		cleanRel := strings.Trim(filepath.ToSlash(rel), "/")
		cmpScope, cmpRel := scope, cleanRel
		if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
			cmpScope = strings.ToLower(cmpScope)
			cmpRel = strings.ToLower(cmpRel)
		}
		return cmpRel == cmpScope || strings.HasPrefix(cmpRel, cmpScope+"/")
	}

	presentSet := make(map[string]bool, len(present))
	for _, p := range present {
		presentSet[m.toRel(p)] = true
	}

	// 1. Regression detection: files that reappeared reset their deletion counter,
	// and ghost entries strictly inside scopePrefix that are neither present nor pending deletion are purged.
	toDeleteSet := make(map[string]bool, len(toDelete))
	for _, p := range toDelete {
		toDeleteSet[m.toRel(p)] = true
	}
	dirty := false
	for rel := range m.Protected {
		if presentSet[rel] {
			delete(m.Protected, rel)
			returnedCount++
			dirty = true
		} else if !toDeleteSet[rel] && inScope(rel) {
			delete(m.Protected, rel)
			dirty = true
		}
	}
	if dirty {
		_ = m.save()
	}

	if len(toDelete) == 0 {
		return nil, len(m.Protected), returnedCount
	}

	// 2. Evaluate ratio and threshold triggers.
	baseTotal := totalExisting
	if baseTotal <= 0 {
		baseTotal = len(toDelete) + len(present)
	}
	ratio := 0.0
	if baseTotal > 0 {
		ratio = float64(len(toDelete)) / float64(baseTotal)
	}
	// If MinFileCount is explicitly configured, skip ratio protection only for tiny FULL-library
	// deletions (<=2 items or within MaxDeleteRatio), never allowing partial subpath wipes or 100%/large wipes.
	if scope == "" && m.MinFileCount > 0 && baseTotal < m.MinFileCount && len(toDelete) < baseTotal && (len(toDelete) <= 2 || (m.MaxDeleteRatio > 0 && ratio <= m.MaxDeleteRatio)) {
		released := false
		for _, p := range toDelete {
			rel := m.toRel(p)
			if _, ok := m.Protected[rel]; ok {
				delete(m.Protected, rel)
				released = true
			}
		}
		if released {
			_ = m.save()
		}
		return append([]string{}, toDelete...), len(m.Protected), returnedCount
	}

	overThreshold := len(toDelete) >= m.Threshold && m.Threshold > 0
	overRatio := m.MaxDeleteRatio > 0 && baseTotal > 0 && ratio > m.MaxDeleteRatio
	fullWipe := baseTotal > 0 && len(toDelete) >= baseTotal

	if !overThreshold && !overRatio && !fullWipe {
		released := false
		for _, p := range toDelete {
			rel := m.toRel(p)
			if _, ok := m.Protected[rel]; ok {
				delete(m.Protected, rel)
				released = true
			}
		}
		if released {
			_ = m.save()
		}
		return append([]string{}, toDelete...), len(m.Protected), returnedCount
	}

	// 3. Protection engaged: mutate a clone and persist atomically before committing in-memory state.
	nextProtected := make(map[string]int, len(m.Protected)+len(toDelete))
	for k, v := range m.Protected {
		nextProtected[k] = v
	}
	for _, p := range toDelete {
		rel := m.toRel(p)
		nextProtected[rel]++
	}
	approved = make([]string, 0)
	for rel, cnt := range nextProtected {
		if cnt >= m.GraceScans && inScope(rel) {
			approved = append(approved, m.toAbs(rel))
			delete(nextProtected, rel)
		}
	}
	if err := m.saveWithMap(nextProtected); err != nil {
		// Fail-closed: if grace-run counters cannot be persisted, do not release deletions or mutate memory.
		return nil, len(m.Protected), returnedCount
	}
	m.Protected = nextProtected
	return approved, len(m.Protected), returnedCount
}

// Reset clears all persisted protection counters.
func (m *StrmProtectionManager) Reset() {
	m.Protected = make(map[string]int)
	_ = m.save()
}

// IsLocalScrapedAsset returns true for common Emby/Kodi/Jellyfin local metadata artifacts
// that should be preserved when "keep_local_asset" is enabled in sync mode.
func IsLocalScrapedAsset(name string) bool {
	low := strings.ToLower(strings.TrimSpace(name))
	if low == "" {
		return false
	}
	exact := map[string]bool{
		"tvshow.nfo": true, "season.nfo": true, "movie.nfo": true,
		"poster.jpg": true, "poster.png": true, "poster.webp": true,
		"fanart.jpg": true, "fanart.png": true, "fanart.webp": true,
		"banner.jpg": true, "banner.png": true,
		"clearlogo.png": true, "clearart.png": true, "landscape.jpg": true,
		"thumb.jpg": true, "thumb.png": true, "folder.jpg": true, "folder.png": true,
		"backdrop.jpg": true, "disc.png": true,
	}
	if exact[low] {
		return true
	}
	ext := strings.ToLower(filepath.Ext(low))
	stem := strings.TrimSuffix(low, ext)
	switch ext {
	case ".nfo", ".srt", ".ass", ".ssa", ".vtt", ".sup":
		return true
	case ".jpg", ".jpeg", ".png", ".webp":
		for _, sfx := range []string{"-poster", "-fanart", "-thumb", "-banner", "-clearlogo", "-clearart", "-logo", "-landscape", "-backdrop", "-disc"} {
			if strings.HasSuffix(stem, sfx) {
				return true
			}
		}
	}
	return false
}
