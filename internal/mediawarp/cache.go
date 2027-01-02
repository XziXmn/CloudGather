package mediawarp

import (
	"bytes"
	"container/list"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	diskCacheMagic        = "CMW1"
	diskCacheExt          = ".mwcache"
	defaultMaxItemBytes   = 16 << 20 // 16 MiB per cached image/subtitle
	diskMetaMaxBytes      = 1 << 20  // 1 MiB header metadata guard
	cacheEvictTargetRatio = 85       // evict down to 85% of maxDiskBytes
)

var cacheKeyIgnoreQuery = map[string]bool{
	"api_key":               true,
	"token":                 true,
	"x-emby-token":          true,
	"starttimeticks":        true,
	"x-playback-session-id": true,
	"playsessionid":         true,
	"x-plex-token":          true,
	"tag":                   true,
}

var hopByHopHeaders = map[string]bool{
	"Connection":          true,
	"Keep-Alive":          true,
	"Proxy-Authenticate":  true,
	"Proxy-Authorization": true,
	"Te":                  true,
	"Trailers":            true,
	"Transfer-Encoding":   true,
	"Upgrade":             true,
	"Set-Cookie":          true,
	"Content-Length":      true,
}

// ParseCacheDuration parses durations including day suffix (e.g. "7d") and Go standard syntax ("72h", "30m").
func ParseCacheDuration(raw string, fallback time.Duration) time.Duration {
	s := strings.TrimSpace(strings.ToLower(raw))
	if s == "" {
		return fallback
	}
	if strings.HasSuffix(s, "d") {
		numStr := strings.TrimSpace(strings.TrimSuffix(s, "d"))
		if days, err := strconv.ParseFloat(numStr, 64); err == nil && days >= 0 {
			return time.Duration(days * float64(24*time.Hour))
		}
		return fallback
	}
	d, err := time.ParseDuration(s)
	if err != nil || d < 0 {
		return fallback
	}
	return d
}

// BuildMediaCacheKey reproduces upstream MediaWarp cache key normalization,
// stripping ephemeral/auth query params (api_key, x-emby-token, tag, playsessionid, etc.)
// and sorting remaining query values deterministically.
func BuildMediaCacheKey(u *url.URL, variant string) string {
	if u == nil {
		if variant != "" {
			return "|v=" + variant
		}
		return ""
	}
	q := u.Query()
	filtered := make(url.Values)
	for k, vals := range q {
		lk := strings.ToLower(k)
		if cacheKeyIgnoreQuery[lk] {
			continue
		}
		cp := make([]string, len(vals))
		copy(cp, vals)
		filtered[lk] = append(filtered[lk], cp...)
	}
	for lk := range filtered {
		sort.Strings(filtered[lk])
	}
	encoded := filtered.Encode()
	base := u.Path
	if base != "" {
		normPath := path.Clean("/" + strings.TrimPrefix(strings.ReplaceAll(base, "\\", "/"), "/"))
		if !strings.HasPrefix(strings.ToLower(normPath), "/v/api/") {
			normPath = strings.ToLower(normPath)
		}
		base = normPath
	}
	if encoded != "" {
		base += "?" + encoded
	}
	if variant != "" {
		base += "|v=" + variant
	}
	return base
}

// CachedResponse stores an HTTP response payload ready for memory and binary disk persistence.
type CachedResponse struct {
	StatusCode  int
	Header      http.Header
	ETag        string
	Body        []byte
	RequireAuth bool
	StoredAt    time.Time
	ExpiresAt   time.Time
}

type diskCacheMeta struct {
	StatusCode  int         `json:"statusCode"`
	Header      http.Header `json:"header"`
	ETag        string      `json:"etag"`
	RequireAuth bool        `json:"requireAuth,omitempty"`
	StoredAt    int64       `json:"storedAt"`
	ExpiresAt   int64       `json:"expiresAt"`
}

func encodeDiskCache(resp *CachedResponse) ([]byte, error) {
	meta := diskCacheMeta{
		StatusCode:  resp.StatusCode,
		Header:      resp.Header,
		ETag:        resp.ETag,
		RequireAuth: resp.RequireAuth,
		StoredAt:    resp.StoredAt.UnixNano(),
		ExpiresAt:   resp.ExpiresAt.UnixNano(),
	}
	metaBytes, err := json.Marshal(meta)
	if err != nil {
		return nil, err
	}
	if len(metaBytes) == 0 || len(metaBytes) > diskMetaMaxBytes {
		return nil, fmt.Errorf("cache metadata size out of bounds: %d", len(metaBytes))
	}
	var buf bytes.Buffer
	buf.Grow(8 + len(metaBytes) + len(resp.Body))
	buf.WriteString(diskCacheMagic)
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(metaBytes)))
	buf.Write(lenBuf[:])
	buf.Write(metaBytes)
	buf.Write(resp.Body)
	return buf.Bytes(), nil
}

func decodeDiskCache(raw []byte) (*CachedResponse, error) {
	if len(raw) < 8 || string(raw[:4]) != diskCacheMagic {
		return nil, fmt.Errorf("invalid cache magic")
	}
	metaLen := binary.BigEndian.Uint32(raw[4:8])
	if metaLen == 0 || metaLen > diskMetaMaxBytes || int64(8)+int64(metaLen) > int64(len(raw)) {
		return nil, fmt.Errorf("invalid cache metadata length")
	}
	var meta diskCacheMeta
	if err := json.Unmarshal(raw[8:8+metaLen], &meta); err != nil {
		return nil, err
	}
	if meta.StatusCode < 100 || meta.StatusCode > 599 {
		return nil, fmt.Errorf("invalid cached status code: %d", meta.StatusCode)
	}
	if meta.Header == nil {
		meta.Header = make(http.Header)
	}
	body := make([]byte, len(raw)-int(8+metaLen))
	copy(body, raw[8+metaLen:])
	return &CachedResponse{
		StatusCode:  meta.StatusCode,
		Header:      meta.Header,
		ETag:        meta.ETag,
		Body:        body,
		RequireAuth: meta.RequireAuth,
		StoredAt:    time.Unix(0, meta.StoredAt),
		ExpiresAt:   time.Unix(0, meta.ExpiresAt),
	}, nil
}

func cloneCleanHeader(h http.Header) http.Header {
	out := make(http.Header)
	for k, vals := range h {
		canon := http.CanonicalHeaderKey(k)
		if hopByHopHeaders[canon] || isCORSHeader(canon) {
			continue
		}
		cp := make([]string, len(vals))
		copy(cp, vals)
		out[canon] = cp
	}
	return out
}

func makeBodyETag(body []byte) string {
	sum := sha256.Sum256(body)
	return fmt.Sprintf(`"mw-%s"`, hex.EncodeToString(sum[:8]))
}

// CacheBucketStats summarizes hit/miss counts and resource usage for a TieredCache.
type CacheBucketStats struct {
	MemHits   int64  `json:"memHits"`
	DiskHits  int64  `json:"diskHits"`
	Misses    int64  `json:"misses"`
	HitRate   string `json:"hitRate"`
	MemBytes  int64  `json:"memBytes"`
	DiskBytes int64  `json:"diskBytes"`
	Entries   int64  `json:"entries"`
}

type lruEntry struct {
	key  string
	resp *CachedResponse
	size int64
}

// TieredCache implements a thread-safe L1 LRU memory cache backed by an L2 sharded disk store.
type TieredCache struct {
	name string

	mu           sync.Mutex
	lru          *list.List
	items        map[string]*list.Element
	memBytes     int64
	maxMemBytes  int64
	diskEnabled  bool
	diskDir      string
	maxDiskBytes int64
	maxItemBytes int64

	diskMu           sync.Mutex
	writeSeq         atomic.Uint64
	diskBytes        atomic.Int64
	diskEntries      atomic.Int64
	memHits          atomic.Int64
	diskHits         atomic.Int64
	misses           atomic.Int64
	epoch            atomic.Uint64
	evicting         atomic.Bool
	needReEvict      atomic.Bool
	reEvictScheduled atomic.Bool
	lastEvictNano    atomic.Int64
}

func NewTieredCache(name string, maxMemMB int, diskEnabled bool, diskDir string, maxDiskMB int) *TieredCache {
	c := &TieredCache{
		name:         name,
		lru:          list.New(),
		items:        make(map[string]*list.Element),
		maxItemBytes: defaultMaxItemBytes,
	}
	c.Configure(maxMemMB, diskEnabled, diskDir, maxDiskMB)
	return c
}

// Configure dynamically updates memory/disk limits and directory, trimming L1 and rescanning L2.
func (c *TieredCache) Configure(maxMemMB int, diskEnabled bool, diskDir string, maxDiskMB int) {
	if maxMemMB < 0 {
		maxMemMB = 0
	}
	if maxDiskMB < 0 {
		maxDiskMB = 0
	}
	cleanDir := strings.TrimSpace(diskDir)
	wantMemBytes := int64(maxMemMB) << 20
	wantDiskEnabled := diskEnabled && cleanDir != "" && maxDiskMB > 0
	wantDiskBytes := int64(maxDiskMB) << 20

	c.mu.Lock()
	if c.maxMemBytes == wantMemBytes && c.diskEnabled == wantDiskEnabled && c.diskDir == cleanDir && c.maxDiskBytes == wantDiskBytes {
		c.mu.Unlock()
		return
	}
	newEpoch := c.epoch.Add(1)
	c.maxMemBytes = wantMemBytes
	c.diskEnabled = wantDiskEnabled
	c.diskDir = cleanDir
	c.maxDiskBytes = wantDiskBytes
	maxDisk := c.maxDiskBytes
	c.evictMemLocked()
	enabled := c.diskEnabled
	dir := c.diskDir
	c.mu.Unlock()

	if enabled && dir != "" {
		_ = os.MkdirAll(dir, 0o700)
		c.scanDiskStats(dir, newEpoch)
		if maxDisk > 0 && c.diskBytes.Load() > maxDisk {
			go c.evictDiskIfNeeded()
		}
	} else {
		c.diskMu.Lock()
		if c.epoch.Load() == newEpoch {
			c.diskBytes.Store(0)
			c.diskEntries.Store(0)
		}
		c.diskMu.Unlock()
	}
}

func (c *TieredCache) scanDiskStats(dir string, startEpoch uint64) {
	var totalBytes, totalCount int64
	c.diskMu.Lock()
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(d.Name(), diskCacheExt) {
			return nil
		}
		if info, serr := d.Info(); serr == nil {
			totalBytes += info.Size()
			totalCount++
		}
		return nil
	})
	if c.epoch.Load() == startEpoch {
		c.diskBytes.Store(totalBytes)
		c.diskEntries.Store(totalCount)
	}
	c.diskMu.Unlock()
}

func (c *TieredCache) diskPathFor(dir, key string) string {
	sum := sha256.Sum256([]byte(key))
	h := hex.EncodeToString(sum[:])
	return filepath.Join(dir, h[:2], h[2:4], h+diskCacheExt)
}

func (c *TieredCache) evictMemLocked() {
	for c.memBytes > c.maxMemBytes && c.lru.Len() > 0 {
		back := c.lru.Back()
		if back == nil {
			break
		}
		c.removeElemLocked(back)
	}
}

func (c *TieredCache) removeElemLocked(el *list.Element) {
	ent := el.Value.(*lruEntry)
	c.lru.Remove(el)
	delete(c.items, ent.key)
	c.memBytes -= ent.size
	if c.memBytes < 0 {
		c.memBytes = 0
	}
}

func (c *TieredCache) putMemLocked(key string, resp *CachedResponse) {
	if c.maxMemBytes <= 0 {
		return
	}
	sz := int64(len(resp.Body)) + 256
	if sz > c.maxMemBytes {
		return
	}
	if el, exists := c.items[key]; exists {
		c.removeElemLocked(el)
	}
	el := c.lru.PushFront(&lruEntry{key: key, resp: resp, size: sz})
	c.items[key] = el
	c.memBytes += sz
	c.evictMemLocked()
}

// Get looks up key in L1 memory first, then L2 disk, returning (resp, "HIT-MEM"|"HIT-DISK") or (nil, "").
// The returned CachedResponse is read-only; callers must not mutate its Body slice.
func (c *TieredCache) Get(key string) (*CachedResponse, string) {
	now := time.Now()
	c.mu.Lock()
	if el, ok := c.items[key]; ok {
		ent := el.Value.(*lruEntry)
		if now.Before(ent.resp.ExpiresAt) {
			c.lru.MoveToFront(el)
			res := &CachedResponse{
				StatusCode:  ent.resp.StatusCode,
				Header:      cloneCleanHeader(ent.resp.Header),
				ETag:        ent.resp.ETag,
				Body:        ent.resp.Body,
				RequireAuth: ent.resp.RequireAuth,
				StoredAt:    ent.resp.StoredAt,
				ExpiresAt:   ent.resp.ExpiresAt,
			}
			c.mu.Unlock()
			c.memHits.Add(1)
			return res, "HIT-MEM"
		}
		c.removeElemLocked(el)
	}
	diskEnabled := c.diskEnabled
	diskDir := c.diskDir
	startEpoch := c.epoch.Load()
	c.mu.Unlock()

	if diskEnabled && diskDir != "" {
		fp := c.diskPathFor(diskDir, key)
		// L2 files are written via atomic rename, so ReadFile runs lock-free.
		raw, err := os.ReadFile(fp)
		if err == nil {
			resp, derr := decodeDiskCache(raw)
			if derr != nil || !now.Before(resp.ExpiresAt) {
				c.diskMu.Lock()
				if c.epoch.Load() == startEpoch {
					// Re-check expiration under lock so we never delete a freshly written replacement.
					if curRaw, rerr := os.ReadFile(fp); rerr == nil {
						curResp, cderr := decodeDiskCache(curRaw)
						if cderr != nil || !now.Before(curResp.ExpiresAt) {
							if info, serr := os.Stat(fp); serr == nil {
								if os.Remove(fp) == nil {
									c.addDiskDelta(-info.Size(), -1)
								}
							}
						}
					}
				}
				c.diskMu.Unlock()
			} else if c.epoch.Load() == startEpoch {
				if info, serr := os.Stat(fp); serr == nil && now.Sub(info.ModTime()) > time.Minute {
					_ = os.Chtimes(fp, now, now)
				}
				c.mu.Lock()
				if c.epoch.Load() == startEpoch {
					if curEl, exists := c.items[key]; !exists || !curEl.Value.(*lruEntry).resp.StoredAt.After(resp.StoredAt) {
						c.putMemLocked(key, resp)
					}
				}
				c.mu.Unlock()
				c.diskHits.Add(1)
				return &CachedResponse{
					StatusCode:  resp.StatusCode,
					Header:      cloneCleanHeader(resp.Header),
					ETag:        resp.ETag,
					Body:        resp.Body,
					RequireAuth: resp.RequireAuth,
					StoredAt:    resp.StoredAt,
					ExpiresAt:   resp.ExpiresAt,
				}, "HIT-DISK"
			}
		}
	}

	c.misses.Add(1)
	return nil, ""
}

func (c *TieredCache) addDiskDelta(bytesDelta, countDelta int64) {
	nb := c.diskBytes.Add(bytesDelta)
	if nb < 0 {
		c.diskBytes.Store(0)
	}
	nc := c.diskEntries.Add(countDelta)
	if nc < 0 {
		c.diskEntries.Store(0)
	}
}

// Epoch returns the current invalidation epoch for this cache bucket.
func (c *TieredCache) Epoch() uint64 {
	return c.epoch.Load()
}

// Set stores resp in L1 memory and atomically persists it to L2 disk if enabled.
func (c *TieredCache) Set(key string, resp *CachedResponse, ttl time.Duration) {
	c.setInternal(key, resp, ttl, false, 0)
}

// SetIfEpoch stores resp only if the cache epoch has not changed since expectedEpoch.
func (c *TieredCache) SetIfEpoch(expectedEpoch uint64, key string, resp *CachedResponse, ttl time.Duration) bool {
	return c.setInternal(key, resp, ttl, true, expectedEpoch)
}

func (c *TieredCache) setInternal(key string, resp *CachedResponse, ttl time.Duration, checkEpoch bool, expectedEpoch uint64) bool {
	if resp == nil || ttl <= 0 || len(resp.Body) == 0 || int64(len(resp.Body)) > c.maxItemBytes {
		return false
	}
	now := time.Now()
	clean := &CachedResponse{
		StatusCode:  resp.StatusCode,
		Header:      cloneCleanHeader(resp.Header),
		ETag:        strings.TrimSpace(resp.ETag),
		Body:        make([]byte, len(resp.Body)),
		RequireAuth: resp.RequireAuth,
		StoredAt:    now,
		ExpiresAt:   now.Add(ttl),
	}
	copy(clean.Body, resp.Body)
	if clean.ETag == "" {
		clean.ETag = strings.TrimSpace(clean.Header.Get("ETag"))
	}
	if clean.ETag == "" {
		clean.ETag = makeBodyETag(clean.Body)
		clean.Header.Set("ETag", clean.ETag)
	}

	c.mu.Lock()
	startEpoch := c.epoch.Load()
	if checkEpoch && startEpoch != expectedEpoch {
		c.mu.Unlock()
		return false
	}
	c.putMemLocked(key, clean)
	diskEnabled := c.diskEnabled
	diskDir := c.diskDir
	maxDiskBytes := c.maxDiskBytes
	c.mu.Unlock()

	if !diskEnabled || diskDir == "" || maxDiskBytes <= 0 {
		return true
	}
	encoded, err := encodeDiskCache(clean)
	if err != nil {
		return true
	}
	fp := c.diskPathFor(diskDir, key)
	parent := filepath.Dir(fp)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return true
	}
	// Create and write temp file outside diskMu to avoid stalling concurrent L2 commits.
	tmp, err := os.CreateTemp(parent, ".mw-*.tmp")
	if err != nil {
		return true
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(encoded); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return true
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return true
	}

	c.diskMu.Lock()
	if c.epoch.Load() != startEpoch {
		c.diskMu.Unlock()
		_ = os.Remove(tmpPath)
		return false
	}
	var oldSize int64
	existed := false
	if info, serr := os.Stat(fp); serr == nil {
		oldSize = info.Size()
		existed = true
	}
	if err := os.Rename(tmpPath, fp); err != nil {
		// Windows fallback: retry briefly before swapping via backup so an active reader never loses the good file.
		renamed := false
		for _, delay := range []time.Duration{2 * time.Millisecond, 5 * time.Millisecond, 10 * time.Millisecond} {
			time.Sleep(delay)
			if rerr := os.Rename(tmpPath, fp); rerr == nil {
				renamed = true
				break
			}
		}
		if !renamed {
			backupPath := fp + ".old"
			_ = os.Remove(backupPath)
			if berr := os.Rename(fp, backupPath); berr == nil {
				if rerr := os.Rename(tmpPath, fp); rerr != nil {
					// Restore the previous intact cache file without mutating disk counters.
					_ = os.Rename(backupPath, fp)
					c.diskMu.Unlock()
					_ = os.Remove(tmpPath)
					return true
				}
				_ = os.Remove(backupPath)
			} else {
				c.diskMu.Unlock()
				_ = os.Remove(tmpPath)
				return true
			}
		}
	}
	if existed {
		c.addDiskDelta(int64(len(encoded))-oldSize, 0)
	} else {
		c.addDiskDelta(int64(len(encoded)), 1)
	}
	c.writeSeq.Add(1)
	needEvict := c.diskBytes.Load() > maxDiskBytes
	c.diskMu.Unlock()

	if needEvict {
		if c.evicting.Load() {
			c.needReEvict.Store(true)
			c.scheduleReEvict(diskEvictMinInterval)
		} else {
			go c.evictDiskIfNeeded()
		}
	}
	return true
}

func readDiskCacheMetaOnly(p string) (diskCacheMeta, bool) {
	f, err := os.Open(p)
	if err != nil {
		return diskCacheMeta{}, false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Size() < 8 {
		return diskCacheMeta{}, false
	}
	var hdr [8]byte
	if _, err := io.ReadFull(f, hdr[:]); err != nil || string(hdr[:4]) != diskCacheMagic {
		return diskCacheMeta{}, false
	}
	metaLen := binary.BigEndian.Uint32(hdr[4:8])
	if metaLen == 0 || metaLen > diskMetaMaxBytes || info.Size() < int64(8+metaLen) {
		return diskCacheMeta{}, false
	}
	metaBytes := make([]byte, metaLen)
	if _, err := io.ReadFull(f, metaBytes); err != nil {
		return diskCacheMeta{}, false
	}
	var meta diskCacheMeta
	if json.Unmarshal(metaBytes, &meta) != nil || meta.StatusCode < 100 || meta.StatusCode > 599 {
		return diskCacheMeta{}, false
	}
	return meta, true
}

const diskEvictMinInterval = 5 * time.Second

func (c *TieredCache) scheduleReEvict(delay time.Duration) {
	if delay < 50*time.Millisecond {
		delay = 50 * time.Millisecond
	}
	if !c.reEvictScheduled.CompareAndSwap(false, true) {
		return
	}
	time.AfterFunc(delay, func() {
		c.reEvictScheduled.Store(false)
		if c.needReEvict.Load() {
			c.evictDiskIfNeeded()
		}
	})
}

func (c *TieredCache) evictDiskIfNeeded() {
	now := time.Now()
	if prev := c.lastEvictNano.Load(); prev > 0 {
		if elapsed := now.Sub(time.Unix(0, prev)); elapsed < diskEvictMinInterval {
			c.needReEvict.Store(true)
			c.scheduleReEvict(diskEvictMinInterval - elapsed)
			return
		}
	}
	if !c.evicting.CompareAndSwap(false, true) {
		c.needReEvict.Store(true)
		c.scheduleReEvict(diskEvictMinInterval)
		return
	}
	c.lastEvictNano.Store(now.UnixNano())
	defer func() {
		c.evicting.Store(false)
		if c.needReEvict.Swap(false) {
			if elapsed := time.Since(time.Unix(0, c.lastEvictNano.Load())); elapsed >= diskEvictMinInterval {
				go c.evictDiskIfNeeded()
			} else {
				c.needReEvict.Store(true)
				c.scheduleReEvict(diskEvictMinInterval - elapsed)
			}
		}
	}()

	c.mu.Lock()
	dir := c.diskDir
	maxDiskBytes := c.maxDiskBytes
	enabled := c.diskEnabled
	startEpoch := c.epoch.Load()
	startWriteSeq := c.writeSeq.Load()
	c.mu.Unlock()
	if !enabled || dir == "" || maxDiskBytes <= 0 {
		return
	}

	target := maxDiskBytes * cacheEvictTargetRatio / 100
	type fileMeta struct {
		path    string
		size    int64
		modTime time.Time
	}

	// Phase 1: lock-free scan so large cache directories never stall concurrent L2 Get/Set calls.
	var expired []fileMeta
	var valid []fileMeta
	var totalBytes int64
	var totalCount int64

	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if c.epoch.Load() != startEpoch {
			return filepath.SkipAll
		}
		if err != nil || d.IsDir() {
			return nil
		}
		nm := d.Name()
		if strings.HasPrefix(nm, ".mw-") && strings.HasSuffix(nm, ".tmp") {
			if info, serr := d.Info(); serr == nil && now.Sub(info.ModTime()) > 5*time.Minute {
				_ = os.Remove(p)
			}
			return nil
		}
		if strings.HasSuffix(nm, diskCacheExt+".old") {
			if info, serr := d.Info(); serr == nil && now.Sub(info.ModTime()) > 5*time.Minute {
				_ = os.Remove(p)
			}
			return nil
		}
		if !strings.HasSuffix(nm, diskCacheExt) {
			return nil
		}
		info, serr := d.Info()
		if serr != nil {
			return nil
		}
		meta, ok := readDiskCacheMetaOnly(p)
		if !ok || !now.Before(time.Unix(0, meta.ExpiresAt)) {
			expired = append(expired, fileMeta{path: p, size: info.Size(), modTime: info.ModTime()})
			return nil
		}
		valid = append(valid, fileMeta{path: p, size: info.Size(), modTime: info.ModTime()})
		totalBytes += info.Size()
		totalCount++
		return nil
	})
	if c.epoch.Load() != startEpoch {
		return
	}

	// Determine LRU eviction candidates outside diskMu.
	var toEvict []fileMeta
	if totalBytes > target {
		sort.Slice(valid, func(i, j int) bool {
			return valid[i].modTime.Before(valid[j].modTime)
		})
		simBytes := totalBytes
		for _, f := range valid {
			if simBytes <= target {
				break
			}
			toEvict = append(toEvict, f)
			simBytes -= f.size
		}
	}

	// Phase 2: brief diskMu hold only to remove unchanged expired/LRU entries and apply delta.
	c.diskMu.Lock()
	defer c.diskMu.Unlock()
	if c.epoch.Load() != startEpoch {
		return
	}
	removeIfUnchanged := func(f fileMeta, isExpired bool) (int64, bool) {
		info, err := os.Stat(f.path)
		if err != nil {
			return 0, false
		}
		if isExpired {
			// Re-check metadata under diskMu so a concurrent rewrite of the same key is never deleted.
			if meta, ok := readDiskCacheMetaOnly(f.path); ok && time.Now().Before(time.Unix(0, meta.ExpiresAt)) {
				return 0, false
			}
		} else if info.Size() != f.size || info.ModTime().After(f.modTime) {
			// Skip files rewritten or refreshed after the lock-free scan phase.
			return 0, false
		}
		if os.Remove(f.path) == nil {
			return info.Size(), true
		}
		return 0, false
	}
	var expiredRemovedBytes, expiredRemovedCount int64
	for _, f := range expired {
		if actualSize, ok := removeIfUnchanged(f, true); ok {
			expiredRemovedBytes += actualSize
			expiredRemovedCount++
		}
	}
	var liveRemovedBytes, liveRemovedCount int64
	curBytes := totalBytes
	for _, f := range toEvict {
		if curBytes <= target {
			break
		}
		if actualSize, ok := removeIfUnchanged(f, false); ok {
			curBytes -= actualSize
			liveRemovedBytes += actualSize
			liveRemovedCount++
		}
	}
	totalRemovedBytes := expiredRemovedBytes + liveRemovedBytes
	totalRemovedCount := expiredRemovedCount + liveRemovedCount
	if c.writeSeq.Load() == startWriteSeq {
		// totalBytes/totalCount only count valid (non-expired) files scanned in Phase 1;
		// subtract only liveRemoved* so expired files are not double-deducted.
		if cur := totalBytes - liveRemovedBytes; cur >= 0 {
			c.diskBytes.Store(cur)
		} else {
			c.diskBytes.Store(0)
		}
		if curCnt := totalCount - liveRemovedCount; curCnt >= 0 {
			c.diskEntries.Store(curCnt)
		} else {
			c.diskEntries.Store(0)
		}
	} else if totalRemovedBytes > 0 || totalRemovedCount > 0 {
		c.addDiskDelta(-totalRemovedBytes, -totalRemovedCount)
	}
}

// Clear wipes both L1 memory and L2 disk entries (including orphaned .mw-*.tmp and *.mwcache.old files).
func (c *TieredCache) Clear() error {
	c.mu.Lock()
	c.epoch.Add(1)
	c.lru.Init()
	c.items = make(map[string]*list.Element)
	c.memBytes = 0
	dir := c.diskDir
	c.mu.Unlock()

	c.diskMu.Lock()
	if dir != "" {
		_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			nm := d.Name()
			if strings.HasSuffix(nm, diskCacheExt) || strings.HasSuffix(nm, diskCacheExt+".old") || (strings.HasPrefix(nm, ".mw-") && strings.HasSuffix(nm, ".tmp")) {
				_ = os.Remove(p)
			}
			return nil
		})
	}
	c.diskBytes.Store(0)
	c.diskEntries.Store(0)
	c.diskMu.Unlock()
	return nil
}

// Stats returns live hit/miss and usage counters.
func (c *TieredCache) Stats() CacheBucketStats {
	c.mu.Lock()
	memBytes := c.memBytes
	memLen := int64(len(c.items))
	c.mu.Unlock()

	mh := c.memHits.Load()
	dh := c.diskHits.Load()
	ms := c.misses.Load()
	total := mh + dh + ms
	rate := "0.0%"
	if total > 0 {
		rate = fmt.Sprintf("%.1f%%", float64(mh+dh)*100/float64(total))
	}
	diskEntries := c.diskEntries.Load()
	entries := diskEntries
	if memLen > entries {
		entries = memLen
	}
	return CacheBucketStats{
		MemHits:   mh,
		DiskHits:  dh,
		Misses:    ms,
		HitRate:   rate,
		MemBytes:  memBytes,
		DiskBytes: c.diskBytes.Load(),
		Entries:   entries,
	}
}
