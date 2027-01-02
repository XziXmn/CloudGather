package sub

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

// ProviderDescriptor describes one pluggable resource discovery site (e.g. tg, gying, aipan, etc.).
type ProviderDescriptor struct {
	ID              string   `json:"id"`
	PluginID        string   `json:"pluginId,omitempty"`
	Name            string   `json:"name"`
	Kinds           []string `json:"kinds"` // share_guangya|share_123|rapid|magnet
	SupportsSubs    bool     `json:"supportsSubs"`
	SupportsCheckin bool     `json:"supportsCheckin,omitempty"`
	MinIntervalS    int      `json:"minIntervalS"`
}

// ProviderStatus reports runtime descriptor + enabled flag + health + budget cooldown for one provider.
type ProviderStatus struct {
	Descriptor      ProviderDescriptor `json:"descriptor"`
	Enabled         bool               `json:"enabled"`
	Healthy         bool               `json:"healthy"`
	Detail          string             `json:"detail,omitempty"`
	CooldownUntil   string             `json:"cooldownUntil,omitempty"`
	LastCheckinDate string             `json:"lastCheckinDate,omitempty"`
	LastCheckinMsg  string             `json:"lastCheckinMsg,omitempty"`
}

type providerEntry struct {
	desc     ProviderDescriptor
	provider SearchProvider
}

// ProviderBudget enforces per-site rate limiting and failure cooldowns so one flaky site never stalls others.
type ProviderBudget struct {
	mu       sync.Mutex
	lastCall map[string]time.Time
	cooldown map[string]time.Time
	fails    map[string]int
}

func NewProviderBudget() *ProviderBudget {
	return &ProviderBudget{
		lastCall: make(map[string]time.Time),
		cooldown: make(map[string]time.Time),
		fails:    make(map[string]int),
	}
}

// Reset clears all tracked rate-limit timestamps, failure counters, and cooldown windows.
func (b *ProviderBudget) Reset() {
	b.mu.Lock()
	b.lastCall = make(map[string]time.Time)
	b.cooldown = make(map[string]time.Time)
	b.fails = make(map[string]int)
	b.mu.Unlock()
}

// Reserve atomically books the next rate-limit slot for provider id without skipping concurrent callers.
// When cooldown is active, allowed is false and cooldownUntil is non-empty.
func (b *ProviderBudget) Reserve(id string, minInterval time.Duration, now time.Time) (bool, time.Duration, string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if until, ok := b.cooldown[id]; ok && now.Before(until) {
		return false, 0, until.UTC().Format(time.RFC3339)
	}
	var wait time.Duration
	if minInterval > 0 {
		if last, ok := b.lastCall[id]; ok {
			nextSlot := last.Add(minInterval)
			if now.Before(nextSlot) {
				wait = nextSlot.Sub(now)
				b.lastCall[id] = nextSlot
				return true, wait, ""
			}
		}
	}
	b.lastCall[id] = now
	return true, 0, ""
}

// Acquire waits until provider id's rate-limit slot opens without reserving future slots ahead of time.
// Canceled or deadline-exceeded callers never starve subsequent requests, and cooldown is re-checked on wake.
func (b *ProviderBudget) Acquire(ctx context.Context, id string, minInterval time.Duration) (bool, string) {
	for {
		if ctx.Err() != nil {
			return false, ""
		}
		now := time.Now().UTC()
		b.mu.Lock()
		if until, ok := b.cooldown[id]; ok && now.Before(until) {
			b.mu.Unlock()
			return false, until.UTC().Format(time.RFC3339)
		}
		var wait time.Duration
		if minInterval > 0 {
			if last, ok := b.lastCall[id]; ok {
				nextSlot := last.Add(minInterval)
				if now.Before(nextSlot) {
					wait = nextSlot.Sub(now)
				}
			}
		}
		if wait <= 0 {
			b.lastCall[id] = now
			b.mu.Unlock()
			return true, ""
		}
		b.mu.Unlock()
		if dl, ok := ctx.Deadline(); ok && now.Add(wait).After(dl) {
			return false, ""
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return false, ""
		case <-t.C:
		}
	}
}

// Allow reports whether provider id may be queried right now and records lastCall when allowed.
func (b *ProviderBudget) Allow(id string, minInterval time.Duration, now time.Time) (bool, string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if until, ok := b.cooldown[id]; ok && now.Before(until) {
		return false, until.UTC().Format(time.RFC3339)
	}
	if minInterval > 0 {
		if last, ok := b.lastCall[id]; ok && now.Sub(last) < minInterval {
			return false, ""
		}
	}
	b.lastCall[id] = now
	return true, ""
}

func (b *ProviderBudget) RecordSuccess(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.fails[id] = 0
	delete(b.cooldown, id)
}

func (b *ProviderBudget) RecordFailure(id string, now time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := b.fails[id] + 1
	b.fails[id] = n
	if n >= 3 {
		cool := 5 * time.Minute
		if n >= 5 {
			cool = 30 * time.Minute
		}
		b.cooldown[id] = now.Add(cool)
	}
}

func (b *ProviderBudget) CooldownUntil(id string, now time.Time) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if until, ok := b.cooldown[id]; ok && now.Before(until) {
		return until.UTC().Format(time.RFC3339)
	}
	return ""
}

// ProviderRegistry stores pluggable discovery sites with independent budgets.
type ProviderRegistry struct {
	mu      sync.RWMutex
	entries map[string]providerEntry
	budget  *ProviderBudget
	db      *store.DB
}

func NewProviderRegistry() *ProviderRegistry {
	return &ProviderRegistry{
		entries: make(map[string]providerEntry),
		budget:  NewProviderBudget(),
	}
}

func (r *ProviderRegistry) SetDB(db *store.DB) {
	r.mu.Lock()
	r.db = db
	r.mu.Unlock()
}

func (r *ProviderRegistry) effectiveMinInterval(ent providerEntry) time.Duration {
	sec := ent.desc.MinIntervalS
	r.mu.RLock()
	db := r.db
	r.mu.RUnlock()
	if db != nil && ent.desc.PluginID != "" {
		if plugins, err := db.ListPlugins(); err == nil {
			for _, pl := range plugins {
				if pl.ID != ent.desc.PluginID || pl.Config == nil {
					continue
				}
				if raw, ok := pl.Config["minIntervalSec"]; ok && raw != nil {
					switch v := raw.(type) {
					case float64:
						n := int(v)
						if n >= 0 && n <= 300 {
							sec = n
						}
					case int:
						if v >= 0 && v <= 300 {
							sec = v
						}
					case string:
						if n, perr := strconv.Atoi(strings.TrimSpace(v)); perr == nil && n >= 0 && n <= 300 {
							sec = n
						}
					}
				}
				break
			}
		}
	}
	if sec <= 0 {
		return 0
	}
	return time.Duration(sec) * time.Second
}

func (r *ProviderRegistry) Register(desc ProviderDescriptor, p SearchProvider) {
	if p == nil {
		return
	}
	id := strings.ToLower(strings.TrimSpace(desc.ID))
	if id == "" {
		id = strings.ToLower(strings.TrimSpace(p.Name()))
	}
	desc.ID = id
	r.mu.Lock()
	defer r.mu.Unlock()
	r.entries[id] = providerEntry{desc: desc, provider: p}
}

func (r *ProviderRegistry) List() []ProviderDescriptor {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]ProviderDescriptor, 0, len(r.entries))
	for _, e := range r.entries {
		out = append(out, e.desc)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (r *ProviderRegistry) Providers() []SearchProvider {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]SearchProvider, 0, len(r.entries))
	for _, e := range r.entries {
		out = append(out, e.provider)
	}
	return out
}

func (r *ProviderRegistry) Statuses(ctx context.Context) []ProviderStatus {
	r.mu.RLock()
	db := r.db
	list := make([]providerEntry, 0, len(r.entries))
	for _, e := range r.entries {
		list = append(list, e)
	}
	r.mu.RUnlock()
	sort.Slice(list, func(i, j int) bool {
		return providerOrderRank(list[i].desc.ID) < providerOrderRank(list[j].desc.ID)
	})
	pluginCfgs := make(map[string]map[string]any)
	if db != nil {
		if plugs, err := db.ListPlugins(); err == nil {
			for _, pl := range plugs {
				pluginCfgs[pl.ID] = pl.Config
			}
		}
	}
	now := time.Now().UTC()
	out := make([]ProviderStatus, 0, len(list))
	for _, e := range list {
		h := e.provider.Health(ctx)
		enabled := !strings.Contains(h.Detail, "已在插件中停用")
		st := ProviderStatus{
			Descriptor:    e.desc,
			Enabled:       enabled,
			Healthy:       h.Healthy,
			Detail:        h.Detail,
			CooldownUntil: r.budget.CooldownUntil(e.desc.ID, now),
		}
		if e.desc.SupportsCheckin && e.desc.PluginID != "" {
			if cfg := pluginCfgs[e.desc.PluginID]; cfg != nil {
				st.LastCheckinDate = strings.TrimSpace(cfgString(cfg["lastCheckinDate"]))
				st.LastCheckinMsg = strings.TrimSpace(cfgString(cfg["lastCheckinMsg"]))
			}
		}
		out = append(out, st)
	}
	return out
}

func providerOrderRank(id string) string {
	switch id {
	case "tg":
		return "00_tg"
	case "gying":
		return "01_gying"
	case "zy4k":
		return "02_zy4k"
	case "seedhub":
		return "03_seedhub"
	case "btbtlb":
		return "04_btbtlb"
	case "nyaa":
		return "05_nyaa"
	default:
		return "99_" + id
	}
}

// Allow checks provider rate limiting and failure cooldown using its registered MinIntervalS.
func (r *ProviderRegistry) Allow(id string, now time.Time) (bool, string) {
	if r == nil || r.budget == nil {
		return true, ""
	}
	pid := strings.ToLower(strings.TrimSpace(id))
	r.mu.RLock()
	ent, ok := r.entries[pid]
	r.mu.RUnlock()
	var minInterval time.Duration
	if ok {
		minInterval = r.effectiveMinInterval(ent)
	}
	return r.budget.Allow(pid, minInterval, now)
}

// Acquire waits until provider id's rate-limit slot opens (respecting ctx and cooldown).
func (r *ProviderRegistry) Acquire(ctx context.Context, id string) (bool, string) {
	if r == nil || r.budget == nil {
		return true, ""
	}
	pid := strings.ToLower(strings.TrimSpace(id))
	r.mu.RLock()
	ent, ok := r.entries[pid]
	r.mu.RUnlock()
	var minInterval time.Duration
	if ok {
		minInterval = r.effectiveMinInterval(ent)
	}
	return r.budget.Acquire(ctx, pid, minInterval)
}

// AllowProvider checks whether provider id should run for this subscription's sourceSites whitelist.
// Legacy "hgeme" selections transparently match the built-in "gying" provider.
func AllowProvider(sourceSites []string, providerID string) bool {
	if len(sourceSites) == 0 {
		return true
	}
	pid := strings.ToLower(strings.TrimSpace(providerID))
	for _, raw := range sourceSites {
		tok := strings.ToLower(strings.TrimSpace(raw))
		if tok == pid || strings.HasPrefix(tok, pid+":") {
			return true
		}
		if pid == "gying" && (tok == "hgeme" || strings.HasPrefix(tok, "hgeme:")) {
			return true
		}
		if pid == "hgeme" && (tok == "gying" || strings.HasPrefix(tok, "gying:")) {
			return true
		}
	}
	return false
}
