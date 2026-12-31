package api

import (
	"context"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

const (
	fsListCacheTTL     = 2500 * time.Millisecond
	fsListCacheMaxEnts = 512
)

type fsListCacheEntry struct {
	entries     []storage.Entry
	expiresAt   time.Time
	epoch       uint64
	globalEpoch uint64
}

type fsListCall struct {
	done    chan struct{}
	entries []storage.Entry
	err     error
}

// invalidateFSListCache bumps the per-storage write epoch and drops cached directory listings
// so subsequent reads immediately reflect mutations without ABA stale writes.
// Passing an empty storageID clears all storages.
func (s *Server) invalidateFSListCache(storageID string) {
	s.fsListMu.Lock()
	defer s.fsListMu.Unlock()
	if s.fsListEpoch == nil {
		s.fsListEpoch = make(map[string]uint64)
	}
	if storageID == "" {
		s.fsListGlobalEpoch++
		for id := range s.fsListEpoch {
			s.fsListEpoch[id]++
		}
		s.fsListCache = make(map[string]fsListCacheEntry)
		return
	}
	s.fsListEpoch[storageID]++
	if len(s.fsListCache) == 0 {
		return
	}
	prefix := storageID + "\x00"
	for k := range s.fsListCache {
		if strings.HasPrefix(k, prefix) {
			delete(s.fsListCache, k)
		}
	}
}

func cloneEntries(in []storage.Entry) []storage.Entry {
	if len(in) == 0 {
		return []storage.Entry{}
	}
	out := make([]storage.Entry, len(in))
	copy(out, in)
	return out
}

// listDirCached merges concurrent directory listings (singleflight) and caches remote listings
// for 2.5s with epoch-guarded anti-ABA writeback. Local storage always reads fresh from disk.
func (s *Server) listDirCached(ctx context.Context, storageID, rawPath string, forceRefresh bool) ([]storage.Entry, error) {
	if strings.TrimSpace(rawPath) == "" {
		rawPath = "/"
	}
	if hasDotDotSegment(rawPath) {
		return nil, fmt.Errorf("目录路径不能包含非法穿越段（..）")
	}
	cleanPath := path.Clean("/" + strings.TrimPrefix(strings.ReplaceAll(rawPath, "\\", "/"), "/"))

	st, err := s.DB.GetStorage(storageID, true)
	if err != nil {
		return nil, err
	}
	drv, err := storage.OpenDriverWithDB(s.DB, st)
	if err != nil {
		return nil, err
	}
	if st.DriverType == "local" {
		items, lerr := drv.List(ctx, cleanPath)
		if lerr != nil {
			return nil, lerr
		}
		return cloneEntries(items), nil
	}

	cacheKey := storageID + "\x00" + cleanPath
	now := time.Now()

	s.fsListMu.Lock()
	if s.fsListEpoch == nil {
		s.fsListEpoch = make(map[string]uint64)
	}
	if s.fsListCache == nil {
		s.fsListCache = make(map[string]fsListCacheEntry)
	}
	if s.fsListInflight == nil {
		s.fsListInflight = make(map[string]*fsListCall)
	}
	startGlobal := s.fsListGlobalEpoch
	startEpoch := s.fsListEpoch[storageID]
	if !forceRefresh {
		if ent, ok := s.fsListCache[cacheKey]; ok && ent.globalEpoch == startGlobal && ent.epoch == startEpoch && now.Before(ent.expiresAt) {
			s.fsListMu.Unlock()
			return cloneEntries(ent.entries), nil
		}
	}
	sfKey := fmt.Sprintf("%s\x00%d\x00%d", cacheKey, startGlobal, startEpoch)
	if forceRefresh {
		sfKey = "force\x00" + sfKey
	}
	if inflight, ok := s.fsListInflight[sfKey]; ok {
		s.fsListMu.Unlock()
		select {
		case <-inflight.done:
			if inflight.err != nil {
				return nil, inflight.err
			}
			return cloneEntries(inflight.entries), nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	call := &fsListCall{done: make(chan struct{})}
	s.fsListInflight[sfKey] = call
	s.fsListMu.Unlock()

	go func() {
		var (
			items     []storage.Entry
			normItems []storage.Entry
			lerr      error
		)
		defer func() {
			if rec := recover(); rec != nil {
				lerr = fmt.Errorf("internal panic during dir listing: %v", rec)
			}
			normItems = cloneEntries(items)
			call.entries = normItems
			call.err = lerr

			s.fsListMu.Lock()
			if s.fsListInflight[sfKey] == call {
				delete(s.fsListInflight, sfKey)
			}
			if lerr == nil && s.fsListGlobalEpoch == startGlobal && s.fsListEpoch[storageID] == startEpoch {
				if len(s.fsListCache) >= fsListCacheMaxEnts {
					nowClear := time.Now()
					for k, v := range s.fsListCache {
						if nowClear.After(v.expiresAt) {
							delete(s.fsListCache, k)
						}
					}
					if len(s.fsListCache) >= fsListCacheMaxEnts {
						s.fsListCache = make(map[string]fsListCacheEntry)
					}
				}
				s.fsListCache[cacheKey] = fsListCacheEntry{
					entries:     normItems,
					expiresAt:   time.Now().Add(fsListCacheTTL),
					epoch:       startEpoch,
					globalEpoch: startGlobal,
				}
			}
			s.fsListMu.Unlock()
			close(call.done)
		}()
		bgCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		items, lerr = drv.List(bgCtx, cleanPath)
	}()

	select {
	case <-call.done:
		if call.err != nil {
			return nil, call.err
		}
		return cloneEntries(call.entries), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
