package mediawarp

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

type cacheItem struct {
	url       string
	expiresAt time.Time
}

// ProxyInstanceStatus exposes live listening state of one playback reverse-proxy instance.
type ProxyInstanceStatus struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	ListenAddr string `json:"listenAddr"`
	Upstream   string `json:"upstream"`
	ServerType string `json:"serverType,omitempty"`
	Running    bool   `json:"running"`
	Error      string `json:"error,omitempty"`
}

// Stats captures live STRM proxy, multi-port playback reverse proxy, image cache, and subtitle metrics.
type Stats struct {
	TotalRequests      int64                 `json:"totalRequests"`
	CacheHits          int64                 `json:"cacheHits"`
	CacheMisses        int64                 `json:"cacheMisses"`
	CacheHitRate       string                `json:"cacheHitRate"`
	Redirected302      int64                 `json:"redirected302"`
	BlockedClients     int64                 `json:"blockedClients"`
	ProxyRunning       bool                  `json:"proxyRunning"`
	ProxyListenAddr    string                `json:"proxyListenAddr"`
	ProxyUpstream      string                `json:"proxyUpstream"`
	ProxyInstances     []ProxyInstanceStatus `json:"proxyInstances"`
	SavedAPICalls      int64                 `json:"savedApiCalls"`
	ImageMemHits       int64                 `json:"imageMemHits"`
	ImageDiskHits      int64                 `json:"imageDiskHits"`
	ImageMisses        int64                 `json:"imageMisses"`
	ImageHitRate       string                `json:"imageHitRate"`
	ImageMemBytes      int64                 `json:"imageMemBytes"`
	ImageDiskBytes     int64                 `json:"imageDiskBytes"`
	ImageEntries       int64                 `json:"imageEntries"`
	SubtitleMemHits    int64                 `json:"subtitleMemHits"`
	SubtitleDiskHits   int64                 `json:"subtitleDiskHits"`
	SubtitleMisses     int64                 `json:"subtitleMisses"`
	SubtitleHitRate    string                `json:"subtitleHitRate"`
	SubtitleTranscoded int64                 `json:"subtitleTranscoded"`
	SubtitleMemBytes   int64                 `json:"subtitleMemBytes"`
	SubtitleDiskBytes  int64                 `json:"subtitleDiskBytes"`
	SubtitleEntries    int64                 `json:"subtitleEntries"`
}

type msPathEntry struct {
	path      string
	expiresAt time.Time
}

type credCacheItem struct {
	valid     bool
	expiresAt time.Time
}

const (
	msPathTTL        = 6 * time.Hour
	credValidTTL     = 60 * time.Second
	credRejectTTL    = 10 * time.Second
	finalRedirectTTL = 60 * time.Second
)

// Service unifies the 302 direct-link gateway and the MediaWarp reverse proxy with tiered caches.
type Service struct {
	db      *store.DB
	sf      singleflight.Group
	cacheSF singleflight.Group
	redirSF singleflight.Group
	cacheMu sync.RWMutex
	cache   map[string]cacheItem

	redirMu    sync.RWMutex
	redirCache map[string]cacheItem

	credMu    sync.RWMutex
	credCache map[string]credCacheItem

	globalEpoch   atomic.Uint64
	epochMu       sync.RWMutex
	storageEpochs map[string]uint64
	redirEpoch    atomic.Uint64
	credEpoch     atomic.Uint64
	sfKeysMu      sync.Mutex
	activeSFKeys  map[string]int
	activeRedir   map[string]int
	activeCacheSF map[string]int

	defaultCacheDir string
	imageCache      *TieredCache
	subtitleCache   *TieredCache
	upstreamClient  *http.Client

	msMu       sync.RWMutex
	msPaths    map[string]msPathEntry // itemID|sourceID or sourceID -> MediaSource.Path (with TTL)
	msOrder    []string
	subMu      sync.RWMutex
	subPathMap map[string]string // rewritten /Stream.ass -> original /Stream.srt|.vtt
	subOrder   []string

	totalReqs     atomic.Int64
	cacheHits     atomic.Int64
	cacheMisses   atomic.Int64
	redirected302 atomic.Int64
	blocked       atomic.Int64
	subTranscoded atomic.Int64

	proxyLifeMu    sync.Mutex
	proxyMu        sync.Mutex
	baseCtx        context.Context
	baseCancel     context.CancelFunc
	bgWG           sync.WaitGroup
	proxyServers   map[string]*http.Server
	proxyTrackers  map[string]*proxyConnTracker
	proxyAddrs     map[string]string
	proxyStatus    map[string]ProxyInstanceStatus
	proxyConfigSig map[string]string
	redirectClient *http.Client
	subTransSem    chan struct{}
	prewarmSem     chan struct{}
	upstreamSem    chan struct{}

	logMu            sync.RWMutex
	logs             []ProxyLogEntry
	logSeq           uint64
	logWorkerMu      sync.Mutex
	logCh            chan store.ProxyLogRecord
	logFlushCh       chan chan struct{}
	logStopCh        chan struct{}
	logWorkerRunning bool
	logWorkerDone    chan struct{}
}

type proxyConnTracker struct {
	cancel context.CancelFunc
	mu     sync.Mutex
	conns  map[net.Conn]struct{}
}

func (t *proxyConnTracker) closeAll() {
	if t == nil {
		return
	}
	if t.cancel != nil {
		t.cancel()
	}
	t.mu.Lock()
	list := make([]net.Conn, 0, len(t.conns))
	for c := range t.conns {
		list = append(list, c)
	}
	t.conns = make(map[net.Conn]struct{})
	t.mu.Unlock()
	for _, c := range list {
		_ = c.Close()
	}
}

type serverStopPair struct {
	srv     *http.Server
	tracker *proxyConnTracker
}

var (
	mediaWarpURLQueryRe = regexp.MustCompile(`https?://[^\s"']+`)
	mediaWarpUserInfoRe = regexp.MustCompile(`://[^/@\s]+@`)
)

func redactSensitiveURL(raw string) string {
	out := mediaWarpURLQueryRe.ReplaceAllStringFunc(raw, func(s string) string {
		if u, err := url.Parse(s); err == nil {
			changed := false
			if u.User != nil {
				u.User = url.User("<redacted>")
				changed = true
			}
			hadQuery := u.RawQuery != ""
			if hadQuery {
				u.RawQuery = ""
				changed = true
			}
			if u.Fragment != "" {
				u.Fragment = ""
				changed = true
			}
			if changed {
				res := u.String()
				if hadQuery {
					res += "?<redacted>"
				}
				return res
			}
		}
		res := mediaWarpUserInfoRe.ReplaceAllString(s, "://<redacted>@")
		if idx := strings.IndexByte(res, '#'); idx >= 0 {
			res = res[:idx]
		}
		if idx := strings.IndexByte(res, '?'); idx >= 0 {
			res = res[:idx] + "?<redacted>"
		}
		return res
	})
	return mediaWarpUserInfoRe.ReplaceAllString(out, "://<redacted>@")
}

var blockedSSRFPrefixes = func() []netip.Prefix {
	cidrs := []string{
		"0.0.0.0/8",
		"10.0.0.0/8",
		"100.64.0.0/10",
		"127.0.0.0/8",
		"169.254.0.0/16",
		"172.16.0.0/12",
		"192.0.0.0/24",
		"192.0.2.0/24",
		"192.168.0.0/16",
		"198.18.0.0/15",
		"198.51.100.0/24",
		"203.0.113.0/24",
		"224.0.0.0/4",
		"240.0.0.0/4",
		"::/96",
		"::/128",
		"::1/128",
		"64:ff9b::/96",
		"64:ff9b:1::/48",
		"100::/64",
		"2001::/32",
		"2002::/16",
		"fc00::/7",
		"fe80::/10",
		"fec0::/10",
		"ff00::/8",
	}
	out := make([]netip.Prefix, 0, len(cidrs))
	for _, c := range cidrs {
		out = append(out, netip.MustParsePrefix(c))
	}
	return out
}()

func isBlockedSSRFIp(ip net.IP) bool {
	if ip == nil {
		return true
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	addr = addr.Unmap()
	for _, p := range blockedSSRFPrefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified()
}

func newSSRFSafeRedirectClient() *http.Client {
	dialer := &net.Dialer{Timeout: 4 * time.Second}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil || len(ips) == 0 {
			return nil, fmt.Errorf("DNS lookup failed")
		}
		for _, ip := range ips {
			if isBlockedSSRFIp(ip.IP) {
				return nil, fmt.Errorf("blocked private or local redirect target")
			}
		}
		var lastErr error
		for _, ip := range ips {
			hostIP := ip.IP.String()
			if ip.Zone != "" {
				hostIP += "%" + ip.Zone
			}
			conn, derr := dialer.DialContext(ctx, network, net.JoinHostPort(hostIP, port))
			if derr == nil {
				return conn, nil
			}
			lastErr = derr
		}
		return nil, lastErr
	}
	return &http.Client{
		Timeout:   6 * time.Second,
		Transport: tr,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func NewService(db *store.DB) *Service {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.ResponseHeaderTimeout = 30 * time.Second
	tr.MaxIdleConns = 128
	tr.MaxIdleConnsPerHost = 32
	dialer := &net.Dialer{Timeout: 8 * time.Second, KeepAlive: 30 * time.Second}
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		if store.IsBlockedProxyHost(host) {
			return nil, fmt.Errorf("出于安全限制，反代上游禁止连接云元数据或保留地址：%s", host)
		}
		ips, lerr := net.DefaultResolver.LookupIPAddr(ctx, host)
		if lerr != nil || len(ips) == 0 {
			return nil, fmt.Errorf("无法解析反代上游地址：%s", host)
		}
		for _, ip := range ips {
			if a, ok := netip.AddrFromSlice(ip.IP); ok && store.IsBlockedProxyHost(a.Unmap().String()) {
				return nil, fmt.Errorf("出于安全限制，反代上游禁止解析到云元数据或保留地址：%s", ip.IP.String())
			}
		}
		var lastErr error
		for _, ip := range ips {
			hostIP := ip.IP.String()
			if ip.Zone != "" {
				hostIP += "%" + ip.Zone
			}
			conn, derr := dialer.DialContext(ctx, network, net.JoinHostPort(hostIP, port))
			if derr == nil {
				return conn, nil
			}
			lastErr = derr
		}
		return nil, lastErr
	}
	baseCtx, baseCancel := context.WithCancel(context.Background())
	s := &Service{
		db:             db,
		baseCtx:        baseCtx,
		baseCancel:     baseCancel,
		cache:          make(map[string]cacheItem),
		redirCache:     make(map[string]cacheItem),
		credCache:      make(map[string]credCacheItem),
		msPaths:        make(map[string]msPathEntry),
		subPathMap:     make(map[string]string),
		proxyServers:   make(map[string]*http.Server),
		proxyTrackers:  make(map[string]*proxyConnTracker),
		proxyAddrs:     make(map[string]string),
		proxyStatus:    make(map[string]ProxyInstanceStatus),
		proxyConfigSig: make(map[string]string),
		imageCache:     NewTieredCache("image", 64, false, "", 512),
		subtitleCache:  NewTieredCache("subtitle", 16, false, "", 128),
		upstreamClient: &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		redirectClient: newSSRFSafeRedirectClient(),
		subTransSem:    make(chan struct{}, 8),
		prewarmSem:     make(chan struct{}, 12),
		upstreamSem:    make(chan struct{}, 32),
	}
	if db != nil {
		storage.RegisterDBPersistHook(db, fmt.Sprintf("mediawarp:%p", s), s.InvalidateStorage)
	}
	return s
}

// SetCacheDir sets the default root directory for L2 disk caches (<cacheDir>/images & /subtitles).
func (s *Service) SetCacheDir(dir string) {
	s.proxyMu.Lock()
	s.defaultCacheDir = strings.TrimSpace(dir)
	s.proxyMu.Unlock()
}

func (s *Service) resolveCacheRoot(mw store.MediaWarpSettings) string {
	if d := strings.TrimSpace(mw.CacheDir); d != "" {
		return d
	}
	s.proxyMu.Lock()
	def := s.defaultCacheDir
	s.proxyMu.Unlock()
	return def
}

// ConfigureCaches applies live memory/disk cache limits and directories from settings.
func (s *Service) ConfigureCaches(mw store.MediaWarpSettings) {
	root := s.resolveCacheRoot(mw)
	imgDir, subDir := "", ""
	if root != "" {
		imgDir = filepath.Join(root, "images")
		subDir = filepath.Join(root, "subtitles")
	}
	s.imageCache.Configure(mw.ImageMemMaxMB, mw.ImageDiskEnabled, imgDir, mw.ImageDiskMaxMB)
	s.subtitleCache.Configure(mw.SubtitleMemMaxMB, mw.SubtitleDiskEnabled, subDir, mw.SubtitleDiskMaxMB)
	s.forgetActiveCacheSF("")
}

// ClearCache wipes image, subtitle, or all cached L1/L2 entries.
func (s *Service) ClearCache(scope string) error {
	switch strings.ToLower(strings.TrimSpace(scope)) {
	case "image", "images":
		err := s.imageCache.Clear()
		s.forgetActiveCacheSF("img|")
		return err
	case "subtitle", "subtitles", "sub":
		err := s.subtitleCache.Clear()
		s.forgetActiveCacheSF("sub|")
		return err
	case "", "all":
		err1 := s.imageCache.Clear()
		err2 := s.subtitleCache.Clear()
		s.forgetActiveCacheSF("")
		if err1 != nil {
			return err1
		}
		return err2
	default:
		return fmt.Errorf("无效的缓存清理范围: %s", scope)
	}
}

const maxTrackedEntries = 4096

func (s *Service) rememberMediaSource(sourceID, mediaPath string) {
	if sourceID == "" || mediaPath == "" {
		return
	}
	now := time.Now()
	put := func(key string) {
		_, exists := s.msPaths[key]
		s.msPaths[key] = msPathEntry{path: mediaPath, expiresAt: now.Add(msPathTTL)}
		if exists {
			return
		}
		s.msOrder = append(s.msOrder, key)
		if len(s.msOrder) > maxTrackedEntries {
			// First prune expired entries across the queue before dropping live oldest ones.
			kept := s.msOrder[:0]
			for _, k := range s.msOrder {
				ent, ok := s.msPaths[k]
				if !ok || now.After(ent.expiresAt) {
					delete(s.msPaths, k)
					continue
				}
				kept = append(kept, k)
			}
			s.msOrder = append([]string(nil), kept...)
			if len(s.msOrder) > maxTrackedEntries {
				drop := len(s.msOrder) - (maxTrackedEntries * 3 / 4)
				if drop < 1 {
					drop = maxTrackedEntries / 4
				}
				for _, old := range s.msOrder[:drop] {
					delete(s.msPaths, old)
				}
				s.msOrder = append([]string(nil), s.msOrder[drop:]...)
			}
		}
	}
	s.msMu.Lock()
	put(sourceID)
	// Index normalized Emby 4.9 mediasource_ stripped alias under the same bounded queue.
	if parts := strings.Split(sourceID, "|"); len(parts) >= 2 {
		last := parts[len(parts)-1]
		if strings.HasPrefix(strings.ToLower(last), "mediasource_") {
			parts[len(parts)-1] = last[len("mediasource_"):]
			aliasKey := strings.Join(parts, "|")
			if aliasKey != sourceID {
				put(aliasKey)
			}
		}
	}
	s.msMu.Unlock()
}

func normalizeSubtitleMapKey(raw string) string {
	ns, p, ok := strings.Cut(raw, "|")
	if !ok {
		return strings.ToLower(path.Clean(raw))
	}
	return strings.ToLower(strings.TrimSpace(ns)) + "|" + strings.ToLower(path.Clean("/"+strings.TrimPrefix(p, "/")))
}

func (s *Service) rememberSubtitleOrigPath(rewrittenPath, origPath string) {
	if rewrittenPath == "" || origPath == "" {
		return
	}
	key := normalizeSubtitleMapKey(rewrittenPath)
	s.subMu.Lock()
	if _, exists := s.subPathMap[key]; !exists {
		s.subOrder = append(s.subOrder, key)
		if len(s.subOrder) > maxTrackedEntries {
			drop := maxTrackedEntries / 4
			for _, old := range s.subOrder[:drop] {
				delete(s.subPathMap, old)
			}
			s.subOrder = append([]string(nil), s.subOrder[drop:]...)
		}
	}
	s.subPathMap[key] = origPath
	s.subMu.Unlock()
}

func (s *Service) lookupSubtitleOrigPath(rewrittenPath string) string {
	key := normalizeSubtitleMapKey(rewrittenPath)
	s.subMu.RLock()
	v := s.subPathMap[key]
	s.subMu.RUnlock()
	return v
}

func (s *Service) lookupMediaSource(keys ...string) string {
	now := time.Now()
	s.msMu.RLock()
	defer s.msMu.RUnlock()
	for _, k := range keys {
		if k == "" {
			continue
		}
		if e, ok := s.msPaths[k]; ok && now.Before(e.expiresAt) {
			return e.path
		}
		if parts := strings.Split(k, "|"); len(parts) >= 2 {
			last := parts[len(parts)-1]
			if strings.HasPrefix(strings.ToLower(last), "mediasource_") {
				parts[len(parts)-1] = last[len("mediasource_"):]
				if e, ok := s.msPaths[strings.Join(parts, "|")]; ok && now.Before(e.expiresAt) {
					return e.path
				}
			}
		}
	}
	return ""
}

func (s *Service) Stats() Stats {
	s.proxyMu.Lock()
	anyRunning := len(s.proxyServers) > 0
	addrs := make([]string, 0, len(s.proxyAddrs))
	addrIDs := make([]string, 0, len(s.proxyAddrs))
	for id, a := range s.proxyAddrs {
		if a != "" {
			addrIDs = append(addrIDs, id)
		}
	}
	sort.Strings(addrIDs)
	for _, id := range addrIDs {
		addrs = append(addrs, s.proxyAddrs[id])
	}
	instStatuses := make([]ProxyInstanceStatus, 0, len(s.proxyStatus))
	for _, st := range s.proxyStatus {
		instStatuses = append(instStatuses, st)
	}
	sort.Slice(instStatuses, func(i, j int) bool {
		return instStatuses[i].ID < instStatuses[j].ID
	})
	s.proxyMu.Unlock()
	mw, _ := s.db.GetMediaWarpSettings()

	hits := s.cacheHits.Load()
	misses := s.cacheMisses.Load()
	rate := "0.0%"
	if hits+misses > 0 {
		rate = fmt.Sprintf("%.1f%%", float64(hits)*100/float64(hits+misses))
	}
	imgStats := s.imageCache.Stats()
	subStats := s.subtitleCache.Stats()
	return Stats{
		TotalRequests:      s.totalReqs.Load(),
		CacheHits:          hits,
		CacheMisses:        misses,
		CacheHitRate:       rate,
		Redirected302:      s.redirected302.Load(),
		BlockedClients:     s.blocked.Load(),
		ProxyRunning:       anyRunning,
		ProxyListenAddr:    strings.Join(addrs, ", "),
		ProxyUpstream:      redactSensitiveURL(mw.ProxyUpstream),
		ProxyInstances:     instStatuses,
		SavedAPICalls:      hits,
		ImageMemHits:       imgStats.MemHits,
		ImageDiskHits:      imgStats.DiskHits,
		ImageMisses:        imgStats.Misses,
		ImageHitRate:       imgStats.HitRate,
		ImageMemBytes:      imgStats.MemBytes,
		ImageDiskBytes:     imgStats.DiskBytes,
		ImageEntries:       imgStats.Entries,
		SubtitleMemHits:    subStats.MemHits,
		SubtitleDiskHits:   subStats.DiskHits,
		SubtitleMisses:     subStats.Misses,
		SubtitleHitRate:    subStats.HitRate,
		SubtitleTranscoded: s.subTranscoded.Load(),
		SubtitleMemBytes:   subStats.MemBytes,
		SubtitleDiskBytes:  subStats.DiskBytes,
		SubtitleEntries:    subStats.Entries,
	}
}

/* ---------------- Signing & TTL ---------------- */

func ParseTTL(ttl string) time.Duration {
	switch ttl {
	case "1h":
		return time.Hour
	case "24h":
		return 24 * time.Hour
	case "7d":
		return 7 * 24 * time.Hour
	default:
		return 6 * time.Hour
	}
}

// SignPlayPath produces a 32-char HMAC-SHA256 signature query value.
func SignPlayPath(secret, routePath string, expUnix int64) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(fmt.Sprintf("%s|%d", routePath, expUnix)))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))[:32]
}

// BuildSampleURL generates a live preview URL based on current MediaWarp settings.
func (s *Service) BuildSampleURL(mw store.MediaWarpSettings) string {
	base := strings.TrimRight(mw.BaseURL, "/")
	if base == "" {
		base = "http://127.0.0.1:8086"
	}
	route := "/play/id/pan123/89421740"
	if mw.LinkMode == "path" {
		route = "/play/path/openlist/movies/Dune.Part.Two.mkv"
	}
	if !mw.SignEnabled {
		return base + route
	}
	exp := time.Now().Add(ParseTTL(mw.TTL)).Unix()
	sig := SignPlayPath(mw.SignSecret, route, exp)
	return fmt.Sprintf("%s%s?exp=%d&sig=%s", base, route, exp, sig)
}

func isPrivateIP(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	return ip.IsLoopback() || ip.IsPrivate()
}

func isTrustedDirectLAN(r *http.Request) bool {
	if r == nil {
		return false
	}
	for _, h := range []string{
		"X-Forwarded-For", "X-Real-IP", "Forwarded",
		"CF-Connecting-IP", "True-Client-IP", "X-Client-IP",
		"X-Forwarded-Host", "X-Forwarded-Proto", "Via",
	} {
		if r.Header.Get(h) != "" {
			return false
		}
	}
	return isPrivateIP(r.RemoteAddr)
}

func (s *Service) verifySignature(r *http.Request, mw store.MediaWarpSettings, route string) bool {
	if !mw.SignEnabled {
		return true
	}
	if mw.LanBypass && isTrustedDirectLAN(r) {
		return true
	}
	expStr := r.URL.Query().Get("exp")
	sig := r.URL.Query().Get("sig")
	if expStr == "" || sig == "" {
		return false
	}
	exp, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || time.Now().Unix() > exp {
		return false
	}
	expected := SignPlayPath(mw.SignSecret, route, exp)
	return hmac.Equal([]byte(sig), []byte(expected))
}

/* ---------------- 302 Direct-Link Gateway ---------------- */

// HandlePlay serves:
//   - /play/id/{storageID}/{fileID}
//   - /play/path/{storageID}/{rel...}
//   - /play/s/{exp}/{sig}/id/{storageID}/{fileID}[/{name.iso}]
//   - /play/s/{exp}/{sig}/path/{storageID}/{rel...}
func (s *Service) HandlePlay(w http.ResponseWriter, r *http.Request) {
	t0 := time.Now()
	clientLabel := summarizeClientUA(r.UserAgent())
	s.totalReqs.Add(1)
	mw, dbErr := s.db.GetMediaWarpSettings()
	if dbErr != nil {
		s.RecordLog(ProxyLogEntry{Level: "err", Kind: "302", Instance: "STRM 代理", Method: r.Method, Path: r.URL.RequestURI(), Client: clientLabel, Status: http.StatusServiceUnavailable, DurationMs: time.Since(t0).Milliseconds(), Detail: "读取设置失败"})
		http.Error(w, "service unavailable", http.StatusServiceUnavailable)
		return
	}
	if !mw.Enabled {
		s.RecordLog(ProxyLogEntry{Level: "warn", Kind: "302", Instance: "STRM 代理", Method: r.Method, Path: r.URL.RequestURI(), Client: clientLabel, Status: http.StatusServiceUnavailable, DurationMs: time.Since(t0).Milliseconds(), Detail: "302 网关已停用"})
		http.Error(w, "302 direct-link gateway disabled", http.StatusServiceUnavailable)
		return
	}
	if mw.SignEnabled && strings.TrimSpace(mw.SignSecret) == "" {
		s.RecordLog(ProxyLogEntry{Level: "err", Kind: "302", Instance: "STRM 代理", Method: r.Method, Path: r.URL.RequestURI(), Client: clientLabel, Status: http.StatusServiceUnavailable, DurationMs: time.Since(t0).Milliseconds(), Detail: "签名密钥未配置"})
		http.Error(w, "play signing secret not configured", http.StatusServiceUnavailable)
		return
	}
	if !ClientAllowed(r.UserAgent(), collectClientHeaderText(r), mw.ClientFilterMode, mw.ClientFilterList) {
		s.blocked.Add(1)
		s.RecordLog(ProxyLogEntry{Level: "warn", Kind: "blocked", Instance: "STRM 代理", Method: r.Method, Path: r.URL.RequestURI(), Client: clientLabel, Status: http.StatusForbidden, DurationMs: time.Since(t0).Milliseconds(), Detail: "客户端被过滤策略拦截"})
		http.Error(w, "client blocked by MediaWarp policy", http.StatusForbidden)
		return
	}

	effPath := r.URL.Path
	pathSigned := false
	if strings.HasPrefix(r.URL.Path, "/play/s/") {
		segs := strings.SplitN(strings.TrimPrefix(r.URL.Path, "/play/s/"), "/", 4)
		if len(segs) < 4 {
			s.RecordLog(ProxyLogEntry{Level: "warn", Kind: "302", Instance: "STRM 代理", Method: r.Method, Path: r.URL.RequestURI(), Client: clientLabel, Status: http.StatusBadRequest, DurationMs: time.Since(t0).Milliseconds(), Detail: "签名路径格式无效"})
			http.Error(w, "invalid signed play path", http.StatusBadRequest)
			return
		}
		expStr, sig, kind, rest := segs[0], segs[1], segs[2], segs[3]
		if (kind != "id" && kind != "path") || strings.Contains(rest, "\\") {
			s.RecordLog(ProxyLogEntry{Level: "warn", Kind: "302", Instance: "STRM 代理", Method: r.Method, Path: r.URL.RequestURI(), Client: clientLabel, Status: http.StatusBadRequest, DurationMs: time.Since(t0).Milliseconds(), Detail: "签名路径类型无效"})
			http.Error(w, "invalid signed play kind", http.StatusBadRequest)
			return
		}
		for _, seg := range strings.Split(rest, "/") {
			if seg == ".." {
				s.RecordLog(ProxyLogEntry{Level: "warn", Kind: "302", Instance: "STRM 代理", Method: r.Method, Path: r.URL.RequestURI(), Client: clientLabel, Status: http.StatusBadRequest, DurationMs: time.Since(t0).Milliseconds(), Detail: "签名路径包含非法片段"})
				http.Error(w, "invalid signed play path", http.StatusBadRequest)
				return
			}
		}
		innerPath := "/play/" + kind + "/" + rest
		// For ISO path-signed /play/s/.../id/{sid}/{fid}/{filename.iso}, drop trailing filename for canonical check.
		if kind == "id" {
			parts := strings.SplitN(rest, "/", 3)
			if len(parts) >= 2 {
				innerPath = "/play/id/" + parts[0] + "/" + parts[1]
			}
		}
		canonical := path.Clean(innerPath)
		if !strings.HasPrefix(canonical, "/play/"+kind+"/") {
			s.RecordLog(ProxyLogEntry{Level: "warn", Kind: "302", Instance: "STRM 代理", Method: r.Method, Path: r.URL.RequestURI(), Client: clientLabel, Status: http.StatusBadRequest, DurationMs: time.Since(t0).Milliseconds(), Detail: "签名规范路径无效"})
			http.Error(w, "invalid signed play canonical path", http.StatusBadRequest)
			return
		}
		if mw.SignEnabled && !(mw.LanBypass && isTrustedDirectLAN(r)) {
			exp, err := strconv.ParseInt(expStr, 10, 64)
			if err != nil || time.Now().Unix() > exp {
				s.RecordLog(ProxyLogEntry{Level: "warn", Kind: "302", Instance: "STRM 代理", Method: r.Method, Path: r.URL.RequestURI(), Client: clientLabel, Status: http.StatusForbidden, DurationMs: time.Since(t0).Milliseconds(), Detail: "签名已过期"})
				http.Error(w, "expired play signature", http.StatusForbidden)
				return
			}
			expected := SignPlayPath(mw.SignSecret, canonical, exp)
			if !hmac.Equal([]byte(sig), []byte(expected)) {
				s.RecordLog(ProxyLogEntry{Level: "warn", Kind: "302", Instance: "STRM 代理", Method: r.Method, Path: r.URL.RequestURI(), Client: clientLabel, Status: http.StatusForbidden, DurationMs: time.Since(t0).Milliseconds(), Detail: "签名无效"})
				http.Error(w, "invalid play signature", http.StatusForbidden)
				return
			}
		}
		effPath = canonical
		pathSigned = true
	}

	if !pathSigned {
		if strings.Contains(effPath, "\\") || hasDotDotSegment(effPath) {
			s.RecordLog(ProxyLogEntry{Level: "warn", Kind: "302", Instance: "STRM 代理", Method: r.Method, Path: r.URL.RequestURI(), Client: clientLabel, Status: http.StatusBadRequest, DurationMs: time.Since(t0).Milliseconds(), Detail: "播放路径格式非法"})
			http.Error(w, "invalid play path", http.StatusBadRequest)
			return
		}
		effPath = path.Clean(effPath)
		if !s.verifySignature(r, mw, effPath) {
			s.RecordLog(ProxyLogEntry{Level: "warn", Kind: "302", Instance: "STRM 代理", Method: r.Method, Path: r.URL.RequestURI(), Client: clientLabel, Status: http.StatusForbidden, DurationMs: time.Since(t0).Milliseconds(), Detail: "签名无效或已过期"})
			http.Error(w, "invalid or expired play signature", http.StatusForbidden)
			return
		}
	}

	var storageID, relPath, fileID string
	switch {
	case strings.HasPrefix(effPath, "/play/id/"):
		rest := strings.TrimPrefix(effPath, "/play/id/")
		parts := strings.SplitN(rest, "/", 2)
		if len(parts) < 2 {
			s.RecordLog(ProxyLogEntry{Level: "warn", Kind: "302", Instance: "STRM 代理", Method: r.Method, Path: effPath, Client: clientLabel, Status: http.StatusBadRequest, DurationMs: time.Since(t0).Milliseconds(), Detail: "play/id 参数缺失"})
			http.Error(w, "invalid play/id path", http.StatusBadRequest)
			return
		}
		storageID, fileID = parts[0], parts[1]
	case strings.HasPrefix(effPath, "/play/path/"):
		rest := strings.TrimPrefix(effPath, "/play/path/")
		parts := strings.SplitN(rest, "/", 2)
		if len(parts) < 2 {
			s.RecordLog(ProxyLogEntry{Level: "warn", Kind: "302", Instance: "STRM 代理", Method: r.Method, Path: effPath, Client: clientLabel, Status: http.StatusBadRequest, DurationMs: time.Since(t0).Milliseconds(), Detail: "play/path 参数缺失"})
			http.Error(w, "invalid play/path path", http.StatusBadRequest)
			return
		}
		storageID, relPath = parts[0], path.Clean("/"+parts[1])
	default:
		s.RecordLog(ProxyLogEntry{Level: "warn", Kind: "302", Instance: "STRM 代理", Method: r.Method, Path: effPath, Client: clientLabel, Status: http.StatusNotFound, DurationMs: time.Since(t0).Milliseconds(), Detail: "未知播放路由"})
		http.NotFound(w, r)
		return
	}

	target, driverType, rootPath, cacheHit, err := s.resolveCachedURLWithMeta(r.Context(), storageID, relPath, fileID)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, sql.ErrNoRows) {
			detail := "文件不存在"
			msg := "media file not found"
			if errors.Is(err, sql.ErrNoRows) {
				detail = "存储不存在或已移除"
				msg = "storage not found"
			}
			s.RecordLog(ProxyLogEntry{Level: "warn", Kind: "302", Instance: "STRM 代理", Method: r.Method, Path: effPath, Client: clientLabel, Status: http.StatusNotFound, DurationMs: time.Since(t0).Milliseconds(), Detail: detail})
			http.Error(w, msg, http.StatusNotFound)
			return
		}
		s.RecordLog(ProxyLogEntry{Level: "err", Kind: "302", Instance: "STRM 代理", Method: r.Method, Path: effPath, Client: clientLabel, Status: http.StatusBadGateway, DurationMs: time.Since(t0).Milliseconds(), Detail: redactSensitiveURL(err.Error())})
		http.Error(w, "resolve failed", http.StatusBadGateway)
		return
	}
	if strings.HasPrefix(target, "file://") {
		if driverType != "local" {
			s.RecordLog(ProxyLogEntry{Level: "err", Kind: "302", Instance: "STRM 代理", Method: r.Method, Path: effPath, Client: clientLabel, Status: http.StatusBadGateway, DurationMs: time.Since(t0).Milliseconds(), Detail: "远端驱动返回了非法的本地 file:// 协议"})
			http.Error(w, "remote driver returned disallowed local file scheme", http.StatusBadGateway)
			return
		}
		if strings.TrimSpace(rootPath) == "" {
			s.RecordLog(ProxyLogEntry{Level: "warn", Kind: "302", Instance: "STRM 代理", Method: r.Method, Path: effPath, Client: clientLabel, Status: http.StatusForbidden, DurationMs: time.Since(t0).Milliseconds(), Detail: "本地存储根目录为空"})
			http.Error(w, "local storage root path is empty", http.StatusForbidden)
			return
		}
		lp, ok := storage.ParseLocalFileURL(target)
		if !ok {
			s.RecordLog(ProxyLogEntry{Level: "warn", Kind: "302", Instance: "STRM 代理", Method: r.Method, Path: effPath, Client: clientLabel, Status: http.StatusForbidden, DurationMs: time.Since(t0).Milliseconds(), Detail: "无效的本地文件地址"})
			http.Error(w, "invalid local file url", http.StatusForbidden)
			return
		}
		absRoot, aerr := filepath.Abs(rootPath)
		if aerr != nil {
			absRoot = filepath.Clean(rootPath)
		}
		relLocal, rerr := filepath.Rel(absRoot, lp)
		if rerr != nil || relLocal == ".." || strings.HasPrefix(relLocal, ".."+string(filepath.Separator)) {
			s.RecordLog(ProxyLogEntry{Level: "warn", Kind: "302", Instance: "STRM 代理", Method: r.Method, Path: effPath, Client: clientLabel, Status: http.StatusForbidden, DurationMs: time.Since(t0).Milliseconds(), Detail: "本地文件越出根目录已被拦截"})
			http.Error(w, "invalid local play target", http.StatusForbidden)
			return
		}
		safe, err := storage.SafeJoin(absRoot, filepath.ToSlash(relLocal))
		if err != nil {
			s.RecordLog(ProxyLogEntry{Level: "warn", Kind: "302", Instance: "STRM 代理", Method: r.Method, Path: effPath, Client: clientLabel, Status: http.StatusForbidden, DurationMs: time.Since(t0).Milliseconds(), Detail: "本地文件路径校验失败"})
			http.Error(w, "invalid local play target", http.StatusForbidden)
			return
		}
		info, serr := os.Stat(safe)
		if serr != nil || info.IsDir() {
			s.RecordLog(ProxyLogEntry{Level: "warn", Kind: "302", Instance: "STRM 代理", Method: r.Method, Path: effPath, Client: clientLabel, Status: http.StatusForbidden, DurationMs: time.Since(t0).Milliseconds(), Detail: "本地目标不存在或为目录"})
			http.Error(w, "local play target is not a file", http.StatusForbidden)
			return
		}
		ext := strings.ToLower(filepath.Ext(safe))
		switch ext {
		case ".html", ".htm", ".xhtml", ".svg", ".svgz", ".xml", ".js", ".mjs", ".css", ".swf":
			s.RecordLog(ProxyLogEntry{Level: "warn", Kind: "302", Instance: "STRM 代理", Method: r.Method, Path: effPath, Client: clientLabel, Status: http.StatusForbidden, DurationMs: time.Since(t0).Milliseconds(), Detail: "禁止直出的活跃文件类型: " + ext})
			http.Error(w, "disallowed active content type", http.StatusForbidden)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
		switch ext {
		case ".mp4", ".mkv", ".avi", ".mov", ".wmv", ".flv", ".webm", ".m4v", ".ts", ".m2ts", ".mpg", ".mpeg", ".iso",
			".mp3", ".flac", ".aac", ".m4a", ".wav", ".ogg", ".opus",
			".srt", ".ass", ".ssa", ".vtt", ".sub", ".idx", ".sup",
			".jpg", ".jpeg", ".png", ".webp", ".gif", ".bmp", ".avif":
			// safe media/subtitle/raster image types
		default:
			s.RecordLog(ProxyLogEntry{Level: "warn", Kind: "302", Instance: "STRM 代理", Method: r.Method, Path: effPath, Client: clientLabel, Status: http.StatusForbidden, DurationMs: time.Since(t0).Milliseconds(), Detail: "不支持的本地文件类型: " + ext})
			http.Error(w, "disallowed local file type", http.StatusForbidden)
			return
		}
		s.RecordLog(ProxyLogEntry{Level: "ok", Kind: "302", Instance: "STRM 代理", Method: r.Method, Path: effPath, Client: clientLabel, Status: http.StatusOK, Cache: "LOCAL", DurationMs: time.Since(t0).Milliseconds(), Detail: storageID + " · 本地文件直出"})
		http.ServeFile(w, r, safe)
		return
	}
	parsedTarget, perr := url.Parse(target)
	if perr != nil || (parsedTarget.Scheme != "http" && parsedTarget.Scheme != "https") || parsedTarget.Host == "" || strings.ContainsAny(target, "\r\n") {
		s.RecordLog(ProxyLogEntry{Level: "err", Kind: "302", Instance: "STRM 代理", Method: r.Method, Path: effPath, Client: clientLabel, Status: http.StatusBadGateway, DurationMs: time.Since(t0).Milliseconds(), Detail: "上游返回了无效的重定向目标"})
		http.Error(w, "unsupported redirect target", http.StatusBadGateway)
		return
	}
	finalTarget := parsedTarget.String()
	followedFinal := false
	if mw.StrmFinalURL {
		followed, stale := s.followFinalRedirectWithUA(r.Context(), finalTarget, strings.TrimSpace(r.UserAgent()))
		if stale {
			s.cacheMu.Lock()
			delete(s.cache, directLinkCacheKey(storageID, relPath, fileID))
			s.cacheMu.Unlock()
			if u2, err2 := s.resolveCachedURL(r.Context(), storageID, relPath, fileID); err2 == nil && u2 != "" {
				followed, _ = s.followFinalRedirectWithUA(r.Context(), u2, strings.TrimSpace(r.UserAgent()))
			}
		}
		if fu, ferr := url.Parse(followed); ferr == nil && (fu.Scheme == "http" || fu.Scheme == "https") && fu.Host != "" && !strings.ContainsAny(followed, "\r\n") {
			finalTarget = fu.String()
			followedFinal = finalTarget != parsedTarget.String()
		}
	}
	finalHost := parsedTarget.Host
	if fu, ferr := url.Parse(finalTarget); ferr == nil && fu.Host != "" {
		finalHost = fu.Host
	}
	cacheLabel := "MISS"
	detailParts := []string{storageID, "实时解析"}
	if cacheHit {
		cacheLabel = "HIT"
		detailParts[1] = "缓存命中"
	}
	if followedFinal {
		detailParts = append(detailParts, "已预跟随最终直链")
	}
	detailText := strings.Join(detailParts, " · ") + " → " + finalHost
	s.redirected302.Add(1)
	s.RecordLog(ProxyLogEntry{
		Level:      "ok",
		Kind:       "302",
		Instance:   "STRM 代理",
		Method:     r.Method,
		Path:       effPath,
		Client:     clientLabel,
		Status:     http.StatusFound,
		Cache:      cacheLabel,
		DurationMs: time.Since(t0).Milliseconds(),
		Detail:     detailText,
	})
	http.Redirect(w, r, finalTarget, http.StatusFound)
}

func (s *Service) currentStorageEpoch(storageID string) uint64 {
	s.epochMu.RLock()
	ep := s.storageEpochs[storageID]
	s.epochMu.RUnlock()
	return ep
}

func (s *Service) trackSFKey(key string) func() {
	s.sfKeysMu.Lock()
	if s.activeSFKeys == nil {
		s.activeSFKeys = make(map[string]int)
	}
	s.activeSFKeys[key]++
	s.sfKeysMu.Unlock()
	return func() {
		s.sfKeysMu.Lock()
		if s.activeSFKeys[key] <= 1 {
			delete(s.activeSFKeys, key)
		} else {
			s.activeSFKeys[key]--
		}
		s.sfKeysMu.Unlock()
	}
}

func (s *Service) trackRedirKey(key string) func() {
	s.sfKeysMu.Lock()
	if s.activeRedir == nil {
		s.activeRedir = make(map[string]int)
	}
	s.activeRedir[key]++
	s.sfKeysMu.Unlock()
	return func() {
		s.sfKeysMu.Lock()
		if s.activeRedir[key] <= 1 {
			delete(s.activeRedir, key)
		} else {
			s.activeRedir[key]--
		}
		s.sfKeysMu.Unlock()
	}
}

func (s *Service) trackCacheSFKey(key string) func() {
	s.sfKeysMu.Lock()
	if s.activeCacheSF == nil {
		s.activeCacheSF = make(map[string]int)
	}
	s.activeCacheSF[key]++
	s.sfKeysMu.Unlock()
	return func() {
		s.sfKeysMu.Lock()
		if s.activeCacheSF[key] <= 1 {
			delete(s.activeCacheSF, key)
		} else {
			s.activeCacheSF[key]--
		}
		s.sfKeysMu.Unlock()
	}
}

func (s *Service) forgetActiveCacheSF(prefix string) {
	s.sfKeysMu.Lock()
	for k := range s.activeCacheSF {
		if prefix == "" || strings.HasPrefix(k, prefix) {
			s.cacheSF.Forget(k)
		}
	}
	s.sfKeysMu.Unlock()
}

// InvalidateStorage clears cached direct links and final redirect cache belonging to a storage ID.
// When storageID is empty, all direct links, final redirects, and upstream credential caches are cleared.
func (s *Service) InvalidateStorage(storageID string) {
	if storageID == "" {
		s.globalEpoch.Add(1)
		s.redirEpoch.Add(1)
		s.credEpoch.Add(1)
		s.sfKeysMu.Lock()
		for k := range s.activeSFKeys {
			s.sf.Forget(k)
		}
		for k := range s.activeRedir {
			s.redirSF.Forget(k)
		}
		s.sfKeysMu.Unlock()
		s.cacheMu.Lock()
		s.cache = make(map[string]cacheItem)
		s.cacheMu.Unlock()
		s.redirMu.Lock()
		s.redirCache = make(map[string]cacheItem)
		s.redirMu.Unlock()
		s.credMu.Lock()
		s.credCache = make(map[string]credCacheItem)
		s.credMu.Unlock()
		s.msMu.Lock()
		s.msPaths = make(map[string]msPathEntry)
		s.msOrder = nil
		s.msMu.Unlock()
		s.subMu.Lock()
		s.subPathMap = make(map[string]string)
		s.subOrder = nil
		s.subMu.Unlock()
		return
	}
	prefix := storageID + "\x00"
	s.epochMu.Lock()
	if s.storageEpochs == nil {
		s.storageEpochs = make(map[string]uint64)
	}
	s.storageEpochs[storageID]++
	s.epochMu.Unlock()
	s.redirEpoch.Add(1)
	s.sfKeysMu.Lock()
	for k := range s.activeSFKeys {
		if strings.HasPrefix(k, prefix) {
			s.sf.Forget(k)
		}
	}
	for k := range s.activeRedir {
		s.redirSF.Forget(k)
	}
	s.sfKeysMu.Unlock()
	s.cacheMu.Lock()
	for k := range s.cache {
		if strings.HasPrefix(k, prefix) {
			delete(s.cache, k)
		}
	}
	s.cacheMu.Unlock()
	s.redirMu.Lock()
	s.redirCache = make(map[string]cacheItem)
	s.redirMu.Unlock()
}

func directLinkCacheKey(storageID, relPath, fileID string) string {
	return storageID + "\x00" + fileID + "\x00" + path.Clean("/"+strings.TrimPrefix(relPath, "/"))
}

func (s *Service) resolveCachedURLWithMeta(ctx context.Context, storageID, relPath, fileID string) (string, string, string, bool, error) {
	st, err := s.db.GetStorage(storageID, false)
	if err != nil {
		return "", "", "", false, err
	}
	u, hit, err := s.resolveCachedURLHit(ctx, storageID, relPath, fileID)
	return u, st.DriverType, st.Config.RootPath, hit, err
}

func (s *Service) resolveCachedURL(ctx context.Context, storageID, relPath, fileID string) (string, error) {
	u, _, err := s.resolveCachedURLHit(ctx, storageID, relPath, fileID)
	return u, err
}

func (s *Service) resolveCachedURLHit(ctx context.Context, storageID, relPath, fileID string) (string, bool, error) {
	key := directLinkCacheKey(storageID, relPath, fileID)
	s.cacheMu.RLock()
	if item, ok := s.cache[key]; ok && time.Now().Before(item.expiresAt) {
		s.cacheMu.RUnlock()
		s.cacheHits.Add(1)
		return item.url, true, nil
	}
	s.cacheMu.RUnlock()

	startGlobalEpoch := s.globalEpoch.Load()
	startStorageEpoch := s.currentStorageEpoch(storageID)
	untrack := s.trackSFKey(key)
	defer untrack()
	val, err, shared := s.sf.Do(key, func() (any, error) {
		bgCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		st, err := s.db.GetStorage(storageID, true)
		if err != nil {
			return "", err
		}
		if !st.Enabled {
			return "", fmt.Errorf("storage is disabled")
		}
		drv, err := storage.OpenDriverWithDB(s.db, st)
		if err != nil {
			return "", err
		}
		directURL, ttl, err := drv.ResolveDirectURL(bgCtx, relPath, fileID)
		if err != nil {
			return "", err
		}
		if ttl < 0 {
			// Driver explicitly marked this signed URL as expired/imminent and non-cacheable.
			return directURL, nil
		}
		cacheTTL := time.Duration(float64(ttl) * 0.7)
		if cacheTTL <= 0 {
			cacheTTL = 3 * time.Minute
		}
		if cacheTTL > 15*time.Minute {
			cacheTTL = 15 * time.Minute
		}
		s.cacheMu.Lock()
		if s.globalEpoch.Load() == startGlobalEpoch && s.currentStorageEpoch(storageID) == startStorageEpoch {
			if len(s.cache) >= 4096 {
				now := time.Now()
				for k, v := range s.cache {
					if now.After(v.expiresAt) {
						delete(s.cache, k)
					}
				}
				// Hard cap even if all entries are unexpired to prevent unbounded memory growth.
				if len(s.cache) >= 4096 {
					removed := 0
					for k := range s.cache {
						delete(s.cache, k)
						removed++
						if removed >= 512 {
							break
						}
					}
				}
			}
			s.cache[key] = cacheItem{url: directURL, expiresAt: time.Now().Add(cacheTTL)}
		}
		s.cacheMu.Unlock()
		return directURL, nil
	})
	if err != nil {
		return "", false, err
	}
	if shared {
		s.cacheHits.Add(1)
	} else {
		s.cacheMisses.Add(1)
	}
	return val.(string), shared, nil
}

/* ---------------- MediaWarp Reverse Proxy ---------------- */

// SyncProxy starts, stops, or restarts all configured playback reverse-proxy instances.
// Holds proxyLifeMu across DB read and lifecycle transition so concurrent reloads never TOCTOU race.
func (s *Service) SyncProxy() error {
	s.proxyLifeMu.Lock()
	defer s.proxyLifeMu.Unlock()
	mw, err := s.db.GetMediaWarpSettings()
	if err != nil {
		return err
	}
	if len(mw.ProxyInstances) > 0 {
		anyEnabled := false
		for _, inst := range mw.ProxyInstances {
			if inst.Enabled {
				anyEnabled = true
				break
			}
		}
		if !anyEnabled {
			s.stopProxyLocked()
			return nil
		}
		return s.startProxyLocked(mw)
	}
	if !mw.ProxyEnabled {
		s.stopProxyLocked()
		return nil
	}
	return s.startProxyLocked(mw)
}

func (s *Service) resolveProxyInstances(mw store.MediaWarpSettings) []store.ProxyInstance {
	if len(mw.ProxyInstances) > 0 {
		servers, _ := s.db.ListMediaServers()
		srvMap := make(map[string]store.MediaServer, len(servers))
		for _, srv := range servers {
			srvMap[srv.ID] = srv
		}
		out := make([]store.ProxyInstance, 0, len(mw.ProxyInstances))
		for i, inst := range mw.ProxyInstances {
			if inst.ID == "" {
				inst.ID = fmt.Sprintf("px_%d", i+1)
			}
			if inst.MediaServerID != "" {
				if srv, ok := srvMap[inst.MediaServerID]; ok {
					if strings.TrimSpace(inst.Upstream) == "" {
						inst.Upstream = srv.Host
					}
					if inst.Name == "" {
						inst.Name = srv.Name
					}
					if inst.ServerType == "" {
						inst.ServerType = srv.Type
					}
				}
			}
			if inst.Bind == "" {
				inst.Bind = strings.TrimSpace(mw.ProxyBind)
			}
			if inst.Bind == "" {
				inst.Bind = "0.0.0.0"
			}
			if inst.Name == "" {
				inst.Name = fmt.Sprintf("反代实例 %d", i+1)
			}
			out = append(out, inst)
		}
		return out
	}
	// Legacy single-instance fallback.
	if mw.ProxyPort > 0 && strings.TrimSpace(mw.ProxyUpstream) != "" {
		bind := strings.TrimSpace(mw.ProxyBind)
		if bind == "" {
			bind = "0.0.0.0"
		}
		return []store.ProxyInstance{{
			ID:       "default",
			Name:     "默认播放反代",
			Enabled:  true,
			Bind:     bind,
			Port:     mw.ProxyPort,
			Upstream: mw.ProxyUpstream,
		}}
	}
	return nil
}

func proxyInstanceSig(inst store.ProxyInstance, mw store.MediaWarpSettings) string {
	secretSum := sha256.Sum256([]byte(mw.SignSecret))
	raw, _ := json.Marshal(struct {
		Bind             string
		Port             int
		Upstream         string
		ServerType       string
		Enabled          bool
		MWEnabled        bool
		BaseURL          string
		TTL              string
		LinkMode         string
		SignSecretHash   string
		LanBypass        bool
		SignEnabled      bool
		StrmFinalURL     bool
		DisableTranscode bool
		ForceDirectPlay  bool
		Prewarm          bool
		InfuseIsoFix     bool
		ClientFilterMode string
		ClientFilterList []string
		ImageCache       bool
		ImageOriginal    bool
		ImageTTL         string
		SubCache         bool
		SubTrans         bool
		SubSRT           bool
		SubVTT           bool
		SubRewrite       bool
		SubTTL           string
		SubStyle         []string
		Mappings         []store.PathMapping
	}{
		inst.Bind, inst.Port, strings.TrimSpace(inst.Upstream), inst.ServerType, inst.Enabled, mw.Enabled,
		strings.TrimSpace(mw.BaseURL), strings.TrimSpace(mw.TTL), strings.TrimSpace(mw.LinkMode),
		base64.RawURLEncoding.EncodeToString(secretSum[:8]),
		mw.LanBypass, mw.SignEnabled, mw.StrmFinalURL, mw.DisableTranscode, mw.ForceDirectPlay,
		mw.Prewarm, mw.InfuseIsoFix, mw.ClientFilterMode, mw.ClientFilterList,
		mw.ImageCacheEnabled, mw.ImageOriginal, mw.ImageCacheTTL,
		mw.SubtitleCacheEnabled, mw.SubtitleTranscodeEnabled, mw.SubtitleSRT2ASS, mw.SubtitleVTT2ASS,
		mw.SubtitleRewritePlaybackInfo, mw.SubtitleCacheTTL, mw.SubtitleASSStyle, mw.PathMappings,
	})
	sum := sha256.Sum256(raw)
	return base64.RawURLEncoding.EncodeToString(sum[:12])
}

func shutdownServersParallel(pairs []serverStopPair) {
	if len(pairs) == 0 {
		return
	}
	var wg sync.WaitGroup
	for _, pair := range pairs {
		if pair.srv == nil && pair.tracker == nil {
			continue
		}
		wg.Add(1)
		go func(p serverStopPair) {
			defer wg.Done()
			if p.srv != nil {
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				if err := p.srv.Shutdown(ctx); err != nil {
					_ = p.srv.Close()
				}
				cancel()
			}
			p.tracker.closeAll()
		}(pair)
	}
	wg.Wait()
}

func (s *Service) StartProxy(mw store.MediaWarpSettings) error {
	s.proxyLifeMu.Lock()
	defer s.proxyLifeMu.Unlock()
	return s.startProxyLocked(mw)
}

func (s *Service) startProxyLocked(mw store.MediaWarpSettings) error {
	s.ConfigureCaches(mw)
	instances := s.resolveProxyInstances(mw)

	desired := make(map[string]store.ProxyInstance, len(instances))
	desiredSigs := make(map[string]string, len(instances))
	for _, inst := range instances {
		if _, dup := desired[inst.ID]; !dup {
			desired[inst.ID] = inst
			desiredSigs[inst.ID] = proxyInstanceSig(inst, mw)
		}
	}

	s.proxyMu.Lock()
	if s.proxyServers == nil {
		s.proxyServers = make(map[string]*http.Server)
	}
	if s.proxyTrackers == nil {
		s.proxyTrackers = make(map[string]*proxyConnTracker)
	}
	if s.proxyAddrs == nil {
		s.proxyAddrs = make(map[string]string)
	}
	if s.proxyStatus == nil {
		s.proxyStatus = make(map[string]ProxyInstanceStatus)
	}
	if s.proxyConfigSig == nil {
		s.proxyConfigSig = make(map[string]string)
	}
	var toStop []serverStopPair
	keepIDs := make(map[string]bool)
	for id, srv := range s.proxyServers {
		dInst, stillExists := desired[id]
		if !stillExists || !dInst.Enabled || s.proxyConfigSig[id] != desiredSigs[id] {
			toStop = append(toStop, serverStopPair{srv: srv, tracker: s.proxyTrackers[id]})
			delete(s.proxyServers, id)
			delete(s.proxyTrackers, id)
			delete(s.proxyAddrs, id)
			delete(s.proxyConfigSig, id)
		} else {
			keepIDs[id] = true
			if curSt, ok := s.proxyStatus[id]; ok && curSt.Name != dInst.Name {
				curSt.Name = dInst.Name
				s.proxyStatus[id] = curSt
			}
		}
	}
	for id := range s.proxyStatus {
		if _, ok := desired[id]; !ok {
			delete(s.proxyStatus, id)
		}
	}
	s.proxyMu.Unlock()

	shutdownServersParallel(toStop)

	if len(instances) == 0 {
		return fmt.Errorf("未配置有效的播放反代实例")
	}

	type bindPortEntry struct {
		bind string
		name string
	}
	normalizeBind := func(b string) string {
		t := strings.Trim(strings.TrimSpace(b), "[]")
		if t == "" {
			return ""
		}
		if addr, err := netip.ParseAddr(t); err == nil {
			u := addr.Unmap()
			if u.IsUnspecified() {
				return ""
			}
			return u.String()
		}
		return strings.ToLower(t)
	}
	usedBindPorts := make(map[int][]bindPortEntry)
	findPortConflict := func(bind string, port int) (string, bool) {
		nb := normalizeBind(bind)
		for _, ex := range usedBindPorts[port] {
			if ex.bind == nb || nb == "" || ex.bind == "" {
				return ex.name, true
			}
		}
		return "", false
	}
	for id := range keepIDs {
		if inst, ok := desired[id]; ok {
			usedBindPorts[inst.Port] = append(usedBindPorts[inst.Port], bindPortEntry{bind: normalizeBind(inst.Bind), name: inst.Name})
		}
	}
	usedIDs := make(map[string]bool)
	var errs []string
	for _, inst := range instances {
		if usedIDs[inst.ID] {
			errs = append(errs, fmt.Sprintf("[%s] 实例 ID %s 重复，已跳过", inst.Name, inst.ID))
			continue
		}
		usedIDs[inst.ID] = true
		if keepIDs[inst.ID] {
			continue
		}
		st := ProxyInstanceStatus{
			ID:         inst.ID,
			Name:       inst.Name,
			Upstream:   redactSensitiveURL(inst.Upstream),
			ServerType: inst.ServerType,
			Running:    false,
		}
		if !inst.Enabled {
			s.proxyMu.Lock()
			s.proxyStatus[inst.ID] = st
			s.proxyMu.Unlock()
			continue
		}
		target, err := url.Parse(strings.TrimSpace(inst.Upstream))
		if err != nil || (target.Scheme != "http" && target.Scheme != "https") || target.Host == "" {
			st.Error = fmt.Sprintf("无效的上游地址: %s", redactSensitiveURL(inst.Upstream))
			errs = append(errs, fmt.Sprintf("[%s] %s", inst.Name, st.Error))
			s.proxyMu.Lock()
			s.proxyStatus[inst.ID] = st
			s.proxyMu.Unlock()
			continue
		}
		if store.IsBlockedProxyHost(target.Hostname()) {
			st.Error = fmt.Sprintf("出于安全限制，反代上游禁止指向云元数据或保留地址: %s", target.Hostname())
			errs = append(errs, fmt.Sprintf("[%s] %s", inst.Name, st.Error))
			s.proxyMu.Lock()
			s.proxyStatus[inst.ID] = st
			s.proxyMu.Unlock()
			continue
		}
		if inst.Port < 1 || inst.Port > 65535 {
			st.Error = fmt.Sprintf("无效端口: %d", inst.Port)
			errs = append(errs, fmt.Sprintf("[%s] %s", inst.Name, st.Error))
			s.proxyMu.Lock()
			s.proxyStatus[inst.ID] = st
			s.proxyMu.Unlock()
			continue
		}
		addr := net.JoinHostPort(inst.Bind, strconv.Itoa(inst.Port))
		if prevName, dup := findPortConflict(inst.Bind, inst.Port); dup {
			st.Error = fmt.Sprintf("端口 %d 与「%s」冲突", inst.Port, prevName)
			errs = append(errs, fmt.Sprintf("[%s] %s", inst.Name, st.Error))
			s.RecordLog(ProxyLogEntry{Level: "err", Kind: "system", Instance: inst.Name, Method: "START", Path: addr, Status: 0, Detail: st.Error})
			s.proxyMu.Lock()
			s.proxyStatus[inst.ID] = st
			s.proxyMu.Unlock()
			continue
		}
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			st.Error = fmt.Sprintf("监听 %s 失败: %v", addr, err)
			errs = append(errs, fmt.Sprintf("[%s] %s", inst.Name, st.Error))
			s.RecordLog(ProxyLogEntry{Level: "err", Kind: "system", Instance: inst.Name, Method: "START", Path: addr, Status: 0, Detail: st.Error})
			s.proxyMu.Lock()
			s.proxyStatus[inst.ID] = st
			s.proxyMu.Unlock()
			continue
		}
		usedBindPorts[inst.Port] = append(usedBindPorts[inst.Port], bindPortEntry{bind: normalizeBind(inst.Bind), name: inst.Name})
		instCtx, instCancel := context.WithCancel(context.Background())
		tracker := &proxyConnTracker{
			cancel: instCancel,
			conns:  make(map[net.Conn]struct{}),
		}
		srv := &http.Server{
			Handler:           s.newProxyHandlerNamed(inst.Name, target, mw),
			ReadHeaderTimeout: 10 * time.Second,
			IdleTimeout:       90 * time.Second,
			MaxHeaderBytes:    1 << 20,
			BaseContext:       func(net.Listener) context.Context { return instCtx },
			ConnState: func(c net.Conn, state http.ConnState) {
				tracker.mu.Lock()
				switch state {
				case http.StateNew, http.StateActive:
					tracker.conns[c] = struct{}{}
				case http.StateClosed, http.StateHijacked:
					// StateHijacked is terminal in net/http (e.g. WebSocket upgrade); remove to avoid leaking net.Conn refs.
					delete(tracker.conns, c)
				}
				tracker.mu.Unlock()
			},
		}
		actualAddr := ln.Addr().String()
		st.ListenAddr = actualAddr
		st.Running = true
		s.proxyMu.Lock()
		s.proxyServers[inst.ID] = srv
		s.proxyTrackers[inst.ID] = tracker
		s.proxyAddrs[inst.ID] = actualAddr
		s.proxyStatus[inst.ID] = st
		s.proxyConfigSig[inst.ID] = desiredSigs[inst.ID]
		s.proxyMu.Unlock()
		s.RecordLog(ProxyLogEntry{Level: "ok", Kind: "system", Instance: inst.Name, Method: "START", Path: actualAddr, Detail: "上游 " + target.Host})
		instID := inst.ID
		go func() {
			serveErr := srv.Serve(ln)
			s.proxyMu.Lock()
			if s.proxyServers[instID] == srv {
				delete(s.proxyServers, instID)
				delete(s.proxyTrackers, instID)
				delete(s.proxyAddrs, instID)
				delete(s.proxyConfigSig, instID)
				if cur, ok := s.proxyStatus[instID]; ok {
					cur.Running = false
					if serveErr != nil && serveErr != http.ErrServerClosed {
						cur.Error = serveErr.Error()
					}
					s.proxyStatus[instID] = cur
				}
			}
			s.proxyMu.Unlock()
			tracker.closeAll()
		}()
	}
	if len(errs) > 0 {
		return fmt.Errorf("%s", strings.Join(errs, "；"))
	}
	return nil
}

func (s *Service) StopProxy() {
	s.proxyLifeMu.Lock()
	defer s.proxyLifeMu.Unlock()
	s.stopProxyLocked()
}

// Shutdown stops all proxy listeners, cancels background prewarm tasks, and waits for them
// to exit (bounded by ctx). Do not call baseCancel from StopProxy because hot reloads call it.
func (s *Service) Shutdown(ctx context.Context) {
	s.StopProxy()
	if s.baseCancel != nil {
		s.baseCancel()
	}
	done := make(chan struct{})
	go func() {
		s.bgWG.Wait()
		close(done)
	}()
	if ctx == nil {
		<-done
	} else {
		select {
		case <-done:
		case <-ctx.Done():
		}
	}
	s.shutdownLogWriter(ctx)
}

func (s *Service) stopProxyLocked() {
	s.proxyMu.Lock()
	oldPairs := make([]serverStopPair, 0, len(s.proxyServers))
	stoppedCount := len(s.proxyServers)
	for id, srv := range s.proxyServers {
		oldPairs = append(oldPairs, serverStopPair{srv: srv, tracker: s.proxyTrackers[id]})
	}
	s.proxyServers = make(map[string]*http.Server)
	s.proxyTrackers = make(map[string]*proxyConnTracker)
	s.proxyAddrs = make(map[string]string)
	s.proxyStatus = make(map[string]ProxyInstanceStatus)
	s.proxyConfigSig = make(map[string]string)
	s.proxyMu.Unlock()
	if stoppedCount > 0 {
		s.RecordLog(ProxyLogEntry{Level: "info", Kind: "system", Instance: "播放反代", Method: "STOP", Path: fmt.Sprintf("%d 个实例", stoppedCount), Detail: "已停止反代监听"})
	}
	shutdownServersParallel(oldPairs)
	if s.upstreamClient != nil {
		s.upstreamClient.CloseIdleConnections()
	}
	if s.redirectClient != nil {
		s.redirectClient.CloseIdleConnections()
	}
}

// ClientAllowed evaluates MediaWarp's whitelist/blacklist client filter.
func ClientAllowed(ua, clientHeader, mode string, list []string) bool {
	m := strings.ToLower(strings.TrimSpace(mode))
	if m == "" || m == "off" {
		return true
	}
	if m != "whitelist" && m != "blacklist" {
		// Fail-closed for unknown filter mode.
		return false
	}
	cleanList := make([]string, 0, len(list))
	for _, pat := range list {
		if t := strings.ToLower(strings.TrimSpace(pat)); t != "" {
			cleanList = append(cleanList, t)
		}
	}
	if len(cleanList) == 0 {
		// Fail-closed for empty whitelist; allow all for empty blacklist.
		return m != "whitelist"
	}
	hay := strings.ToLower(ua + " " + clientHeader)
	matched := false
	for _, t := range cleanList {
		if strings.Contains(hay, t) {
			matched = true
			break
		}
	}
	if m == "whitelist" {
		return matched
	}
	return !matched
}

var (
	reEmbyPlaybackInfo   = regexp.MustCompile(`(?i)^(/emby)?/Items/[\w-]+/PlaybackInfo$`)
	reEmbyUserItemDetail = regexp.MustCompile(`(?i)^(/emby)?/Users/[\w-]+/Items/[\w-]+$`)
	reEmbyEpisodesList   = regexp.MustCompile(`(?i)^(/emby)?/Shows/[\w-]+/Episodes$`)
	reEmbyStream         = regexp.MustCompile(`(?i)^(/emby)?/(Videos|Audio)/[\w-]+/(stream|original|universal)(\.\w+|/[^/?]+)?$`)
	reEmbyDownload       = regexp.MustCompile(`(?i)^(/emby)?/Items/[\w-]+/Download$`)
	reEmbyBaseHTMLPlayer = regexp.MustCompile(`(?i)^(/emby)?/web/modules/htmlvideoplayer/(basehtmlplayer|plugin)\.js$`)
	reFNTVStream         = regexp.MustCompile(`^/v/api/v1/stream$`)

	reEmbyImage    = regexp.MustCompile(`(?i)^(/emby)?/(Items|Users|Persons|Genres|MusicGenres|Studios|Artists|Years)/[^/]+/Images(/.*)?$`)
	reFNTVImage    = regexp.MustCompile(`^/v/api/v1/sys/img/[\w-]{2}/[\w-]{2}/[\w-]+\.[\w]+$`)
	reEmbySubtitle = regexp.MustCompile(`(?i)^(/emby)?/Videos/[\w-]+(?:/[\w-]+)?/Subtitles/\d+(?:/\d+)?/Stream(\.(ass|ssa|srt|vtt))?$`)
	reFNTVSubtitle = regexp.MustCompile(`^/v/api/v1/subtitle/dl/[\w-]+$`)
)

const mwSrcExtQuery = "_mw_src_ext"

var imageResizeParams = map[string]bool{
	"maxwidth": true, "maxheight": true, "fillwidth": true, "fillheight": true,
	"width": true, "height": true, "quality": true, "percentplayed": true,
}

func queryParamFold(q url.Values, key string) string {
	if v := q.Get(key); v != "" {
		return v
	}
	low := strings.ToLower(key)
	for k, vs := range q {
		if strings.ToLower(k) == low && len(vs) > 0 && vs[0] != "" {
			return vs[0]
		}
	}
	return ""
}

func stripTargetPath(fullPath, targetPath string) string {
	tp := strings.TrimRight(targetPath, "/")
	if tp == "" || tp == "/" {
		return fullPath
	}
	if strings.EqualFold(fullPath, tp) {
		return "/"
	}
	if strings.HasPrefix(strings.ToLower(fullPath), strings.ToLower(tp)+"/") {
		return fullPath[len(tp):]
	}
	return fullPath
}

func hasMediaServerCredential(r *http.Request) bool {
	q := r.URL.Query()
	for _, k := range []string{"api_key", "X-Emby-Token", "X-Plex-Token", "token"} {
		if strings.TrimSpace(queryParamFold(q, k)) != "" {
			return true
		}
	}
	for _, h := range []string{"X-Emby-Token", "X-Emby-Authorization", "Authorization", "X-Plex-Token", "Cookie", "token", "authx"} {
		if strings.TrimSpace(r.Header.Get(h)) != "" {
			return true
		}
	}
	return false
}

func mediaWarpNamespace(target *url.URL) string {
	return strings.ToLower(target.Scheme+"://"+target.Host) + strings.TrimRight(target.Path, "/")
}

func collectClientHeaderText(r *http.Request) string {
	var parts []string
	for _, h := range []string{"X-Emby-Client", "X-Plex-Product", "X-Emby-Authorization", "Authorization"} {
		parts = append(parts, r.Header.Values(h)...)
	}
	if q := r.URL.Query().Get("X-Emby-Client"); q != "" {
		parts = append(parts, q)
	}
	return strings.Join(parts, " ")
}

var (
	credQueryNames  = []string{"api_key", "x-emby-token", "x-plex-token", "token"}
	credHeaderNames = []string{"X-Emby-Token", "X-Emby-Authorization", "Authorization", "X-Plex-Token", "Cookie", "token", "authx"}
)

func extractMediaServerCredParts(r *http.Request) []string {
	if r == nil || r.URL == nil {
		return nil
	}
	var parts []string
	q := r.URL.Query()
	for k, vals := range q {
		lk := strings.ToLower(k)
		matched := false
		for _, ck := range credQueryNames {
			if lk == ck {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		for _, v := range vals {
			if tv := strings.TrimSpace(v); tv != "" {
				parts = append(parts, "q:"+lk+"="+tv)
			}
		}
	}
	for _, h := range credHeaderNames {
		for _, v := range r.Header.Values(h) {
			if tv := strings.TrimSpace(v); tv != "" {
				parts = append(parts, "h:"+strings.ToLower(h)+"="+tv)
			}
		}
	}
	sort.Strings(parts)
	return parts
}

func mediaWarpCredResourceKey(rawPath string) string {
	p := strings.TrimSpace(strings.ReplaceAll(rawPath, "\\", "/"))
	if p == "" {
		return "/"
	}
	return strings.ToLower(path.Clean("/" + p))
}

func (s *Service) verifyUpstreamCred(ctx context.Context, target *url.URL, orig *http.Request) bool {
	return s.verifyUpstreamCredFor(ctx, target, orig, orig.URL.Path, orig.URL.RawQuery)
}

func stripCredQueryParams(rawQuery string) string {
	if rawQuery == "" {
		return ""
	}
	q, err := url.ParseQuery(rawQuery)
	if err != nil {
		return rawQuery
	}
	for k := range q {
		lk := strings.ToLower(k)
		if lk == strings.ToLower(mwSrcExtQuery) {
			q.Del(k)
			continue
		}
		for _, ck := range credQueryNames {
			if lk == ck {
				q.Del(k)
				break
			}
		}
	}
	return q.Encode()
}

func (s *Service) verifyUpstreamCredFor(ctx context.Context, target *url.URL, orig *http.Request, probePath, probeQuery string) bool {
	// Hash normalized credentials + resource path + non-cred query per namespace so one item's 404/deny never poisons or grants another item.
	credParts := extractMediaServerCredParts(orig)
	// Fail-closed: never cache or accept empty credential sets (prevents cross-request key collision).
	if len(credParts) == 0 {
		return false
	}
	if probePath == "" {
		probePath = orig.URL.Path
	}
	ns := mediaWarpNamespace(target)
	resKey := mediaWarpCredResourceKey(stripTargetPath(probePath, target.Path))
	normQuery := stripCredQueryParams(probeQuery)
	sum := sha256.Sum256([]byte(strings.Join(credParts, "\n")))
	cacheKey := ns + "|" + resKey + "|" + normQuery + "|" + base64.RawURLEncoding.EncodeToString(sum[:16])
	now := time.Now()
	s.credMu.RLock()
	if item, ok := s.credCache[cacheKey]; ok && now.Before(item.expiresAt) {
		s.credMu.RUnlock()
		return item.valid
	}
	s.credMu.RUnlock()

	startCredEpoch := s.credEpoch.Load()
	probeURL := *target
	probeURL.Path = joinUpstreamPath(target.Path, probePath)
	probeURL.RawQuery = probeQuery
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, probeURL.String(), nil)
	if err != nil {
		return false
	}
	for _, h := range credHeaderNames {
		for _, v := range orig.Header.Values(h) {
			req.Header.Add(h, v)
		}
	}
	c := &http.Client{
		Timeout:       3 * time.Second,
		Transport:     s.upstreamClient.Transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := c.Do(req)
	if err != nil {
		return false
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	statusCode := resp.StatusCode
	// Fallback to ranged GET when upstream does not support HEAD for media/subtitle endpoints.
	if statusCode == http.StatusMethodNotAllowed || statusCode == http.StatusNotImplemented {
		getReq, gerr := http.NewRequestWithContext(ctx, http.MethodGet, probeURL.String(), nil)
		if gerr != nil {
			return false
		}
		for _, h := range credHeaderNames {
			for _, v := range orig.Header.Values(h) {
				getReq.Header.Add(h, v)
			}
		}
		getReq.Header.Set("Range", "bytes=0-0")
		resp2, err2 := c.Do(getReq)
		if err2 != nil {
			return false
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp2.Body, 4096))
		_ = resp2.Body.Close()
		statusCode = resp2.StatusCode
	}
	// Fail-closed: only accept explicit 2xx or 304; never treat 301/302/307/308 login redirects as valid auth.
	valid := (statusCode >= 200 && statusCode < 300) || statusCode == http.StatusNotModified
	ttl := credRejectTTL
	if valid {
		ttl = credValidTTL
	}
	s.credMu.Lock()
	if s.credEpoch.Load() == startCredEpoch {
		if len(s.credCache) >= 2048 {
			for k, v := range s.credCache {
				if now.After(v.expiresAt) {
					delete(s.credCache, k)
				}
			}
			if len(s.credCache) >= 2048 {
				evicted := 0
				for k := range s.credCache {
					delete(s.credCache, k)
					evicted++
					if evicted >= 256 {
						break
					}
				}
			}
		}
		s.credCache[cacheKey] = credCacheItem{valid: valid, expiresAt: now.Add(ttl)}
	}
	s.credMu.Unlock()
	return valid
}

type directLANCtxKey struct{}

type proxyInstCtxKey struct{}

// NewProxyHandler returns the full MediaWarp-compatible HTTP handler (Emby / Jellyfin / FNTV / Plex)
// with 302 hijacking, L1/L2 image & subtitle caches, and dynamic SRT/VTT -> ASS subtitle transcoding.
func (s *Service) NewProxyHandler(target *url.URL, mw store.MediaWarpSettings) http.Handler {
	return s.newProxyHandlerNamed("播放反代", target, mw)
}

func (s *Service) newProxyHandlerNamed(instanceName string, target *url.URL, mw store.MediaWarpSettings) http.Handler {
	if strings.TrimSpace(instanceName) == "" {
		instanceName = "播放反代"
	}
	s.ConfigureCaches(mw)
	ns := mediaWarpNamespace(target)
	rp := httputil.NewSingleHostReverseProxy(target)
	if s.upstreamClient != nil && s.upstreamClient.Transport != nil {
		rp.Transport = s.upstreamClient.Transport
	}
	origDirector := rp.Director
	rp.Director = func(outReq *http.Request) {
		outReq.URL.Path = stripTargetPath(outReq.URL.Path, target.Path)
		if outReq.URL.RawPath != "" {
			outReq.URL.RawPath = stripTargetPath(outReq.URL.RawPath, target.Path)
		}
		origDirector(outReq)
		relPath := stripTargetPath(outReq.URL.Path, target.Path)
		// Narrow Accept-Encoding on paths modified by ModifyResponse so upstream never sends
		// brotli/zstd/deflate payloads that readBody cannot decode for JSON/JS rewriting.
		if needsResponseRewrite(relPath, mw) {
			if ae := outReq.Header.Get("Accept-Encoding"); ae != "" {
				outReq.Header.Set("Accept-Encoding", normalizeRewriteAcceptEncoding(ae))
			}
		}
		if mw.ForceDirectPlay && reEmbyBaseHTMLPlayer.MatchString(relPath) {
			outReq.Header.Del("If-None-Match")
			outReq.Header.Del("If-Modified-Since")
		}
	}
	rp.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		if fl, ok := r.Context().Value(proxyLogFlagKey{}).(*proxyLogFlag); ok && fl != nil {
			fl.logged = true
		}
		s.RecordLog(ProxyLogEntry{
			Level:    "err",
			Kind:     "proxy",
			Instance: instanceName,
			Method:   r.Method,
			Path:     r.URL.RequestURI(),
			Client:   summarizeClientUA(r.UserAgent()),
			Status:   http.StatusBadGateway,
			Detail:   "上游不可达：" + redactSensitiveURL(err.Error()),
		})
		http.Error(w, "upstream unavailable", http.StatusBadGateway)
	}
	rp.ModifyResponse = func(resp *http.Response) error {
		resp.Header.Del("Referrer-Policy")
		if resp.StatusCode != http.StatusOK {
			return nil
		}
		ct := strings.ToLower(resp.Header.Get("Content-Type"))
		reqPath := stripTargetPath(resp.Request.URL.Path, target.Path)
		markLogged := func() {
			if fl, ok := resp.Request.Context().Value(proxyLogFlagKey{}).(*proxyLogFlag); ok && fl != nil {
				fl.logged = true
			}
		}
		// 1. Rewrite Emby/Jellyfin PlaybackInfo JSON (direct play, disable transcode, optional subtitle ASS rewrite)
		if strings.Contains(ct, "application/json") && reEmbyPlaybackInfo.MatchString(reqPath) {
			err := s.rewritePlaybackInfo(resp, mw, ns, reqPath)
			if err == nil {
				markLogged()
				s.RecordLog(ProxyLogEntry{Level: "info", Kind: "proxy", Instance: instanceName, Method: resp.Request.Method, Path: reqPath, Client: summarizeClientUA(resp.Request.UserAgent()), Status: resp.StatusCode, Detail: "已改写 PlaybackInfo"})
			}
			return err
		}
		// 1b. Read-only detail/episodes peek to populate msPaths & trigger prewarm earlier
		if strings.Contains(ct, "application/json") && (reEmbyUserItemDetail.MatchString(reqPath) || reEmbyEpisodesList.MatchString(reqPath)) {
			return s.inspectItemsForPrewarm(resp, mw, ns)
		}
		// 2. Rewrite FNTV (飞牛影视) ^/v/api/v1/stream$ JSON response (direct_link_qualities.0.url)
		if strings.Contains(ct, "application/json") && reFNTVStream.MatchString(reqPath) {
			trustedLAN, _ := resp.Request.Context().Value(directLANCtxKey{}).(bool)
			if hasMediaServerCredential(resp.Request) || (mw.LanBypass && trustedLAN) {
				err := s.rewriteFNTVStream(resp, mw)
				if err == nil {
					markLogged()
					s.RecordLog(ProxyLogEntry{Level: "info", Kind: "proxy", Instance: instanceName, Method: resp.Request.Method, Path: reqPath, Client: summarizeClientUA(resp.Request.UserAgent()), Status: resp.StatusCode, Detail: "已改写飞牛直链"})
				}
				return err
			}
			return nil
		}
		// 3. Patch Emby Web basehtmlplayer.js & plugin.js to allow cross-origin 302 direct-link playback
		if mw.ForceDirectPlay && strings.Contains(ct, "javascript") && reEmbyBaseHTMLPlayer.MatchString(reqPath) {
			err := rewriteBaseHTMLPlayer(resp)
			if err == nil {
				markLogged()
				s.RecordLog(ProxyLogEntry{Level: "info", Kind: "proxy", Instance: instanceName, Method: resp.Request.Method, Path: reqPath, Client: summarizeClientUA(resp.Request.UserAgent()), Status: resp.StatusCode, Detail: "已注入 Web 直链兼容补丁"})
			}
			return err
		}
		return nil
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t0 := time.Now()
		s.totalReqs.Add(1)
		w.Header().Set("Referrer-Policy", "same-origin")
		// Record direct-LAN status BEFORE ReverseProxy appends X-Forwarded-For to the outbound request.
		directLAN := isTrustedDirectLAN(r)
		logFlag := &proxyLogFlag{}
		ctx := context.WithValue(r.Context(), directLANCtxKey{}, directLAN)
		ctx = context.WithValue(ctx, proxyInstCtxKey{}, instanceName)
		ctx = context.WithValue(ctx, proxyLogFlagKey{}, logFlag)
		r = r.WithContext(ctx)
		ua := strings.Join(r.Header.Values("User-Agent"), " ")
		if !ClientAllowed(ua, collectClientHeaderText(r), mw.ClientFilterMode, mw.ClientFilterList) {
			s.blocked.Add(1)
			s.RecordLog(ProxyLogEntry{Level: "warn", Kind: "blocked", Instance: instanceName, Method: r.Method, Path: r.URL.RequestURI(), Client: summarizeClientUA(ua), Status: http.StatusForbidden, DurationMs: time.Since(t0).Milliseconds(), Detail: "客户端被过滤策略拦截"})
			http.Error(w, "client blocked by MediaWarp policy", http.StatusForbidden)
			return
		}
		isReadMethod := r.Method == http.MethodGet || r.Method == http.MethodHead
		reqPath := stripTargetPath(r.URL.Path, target.Path)
		// 1. Poster / image L1+L2 cache (Emby, Jellyfin, FNTV)
		if isReadMethod && mw.ImageCacheEnabled && !hasDotDotSegment(reqPath) && (reEmbyImage.MatchString(reqPath) || reFNTVImage.MatchString(reqPath)) {
			s.handleCachedImage(w, r, target, rp, mw)
			return
		}
		// 2. Subtitle cache & dynamic SRT/VTT -> ASS transcoding (Emby, Jellyfin, FNTV)
		// Note: subtitle listing endpoint (/subtitles) is NOT cached so newly added subtitles appear immediately.
		if isReadMethod && (reEmbySubtitle.MatchString(reqPath) || reFNTVSubtitle.MatchString(reqPath)) {
			if mw.SubtitleCacheEnabled || mw.SubtitleTranscodeEnabled {
				s.handleSubtitle(w, r, target, rp, mw)
				return
			}
		}
		// 3. 302 hijack ONLY for GET (never HEAD) with verified media server credentials or trusted direct LAN bypass.
		// If a client explicitly presents credentials, they MUST pass verification even on direct LAN.
		isStreamReq := r.Method == http.MethodGet && (reEmbyStream.MatchString(reqPath) || reEmbyDownload.MatchString(reqPath) || strings.Contains(strings.ToLower(reqPath), "/library/parts/"))
		hasCred := hasMediaServerCredential(r)
		lanOK := mw.LanBypass && directLAN && !hasCred
		credOK := false
		if isStreamReq && hasCred {
			credOK = s.verifyUpstreamCred(r.Context(), target, r)
		}
		streamPassReason := ""
		if isStreamReq {
			if lanOK || credOK {
				msID := queryParamFold(r.URL.Query(), "MediaSourceId")
				itemID := extractVideoItemID(reqPath)
				var candidate string
				if msID != "" {
					candidate = s.lookupMediaSource(ns+"|"+itemID+"|"+msID, ns+"|"+msID)
				} else if itemID != "" {
					candidate = s.lookupMediaSource(ns + "|" + itemID)
				}
				if candidate == "" && itemID != "" {
					candidate = s.fetchMediaSourceFromUpstream(r.Context(), target, r, ns, itemID, msID)
				}
				if candidate != "" && !hasDotDotSegment(strings.ReplaceAll(candidate, "\\", "/")) {
					if u, ok := s.resolveStreamRedirectWithUA(r.Context(), candidate, mw, strings.TrimSpace(ua)); ok {
						s.redirected302.Add(1)
						targetHost := ""
						if pu, perr := url.Parse(u); perr == nil {
							targetHost = pu.Host
						}
						detail := "劫持直链跳转"
						if targetHost != "" {
							detail = "劫持直链跳转 → " + targetHost
						}
						s.RecordLog(ProxyLogEntry{
							Level:      "ok",
							Kind:       "proxy",
							Instance:   instanceName,
							Method:     r.Method,
							Path:       reqPath,
							Client:     summarizeClientUA(ua),
							Status:     http.StatusFound,
							Cache:      "302",
							DurationMs: time.Since(t0).Milliseconds(),
							Detail:     detail,
						})
						http.Redirect(w, r, u, http.StatusFound)
						return
					}
					streamPassReason = "非直链资源或解析未命中，已透传上游"
				} else {
					streamPassReason = "未命中媒体源路径，已透传上游"
				}
			} else {
				streamPassReason = "未携带认证且非内网免签，已透传上游"
			}
		}
		cw := &statusCaptureResponseWriter{ResponseWriter: w}
		r.Host = target.Host
		rp.ServeHTTP(cw, r)
		if !logFlag.logged {
			statusCode := cw.StatusCode()
			isErr := statusCode >= 400
			if isStreamReq || isErr || !isStaticProxyAsset(reqPath) {
				lvl := "info"
				if statusCode >= 500 {
					lvl = "err"
				} else if statusCode >= 400 {
					lvl = "warn"
				} else if isStreamReq {
					lvl = "info"
				}
				detail := streamPassReason
				if detail == "" {
					if statusCode >= 400 {
						detail = fmt.Sprintf("上游返回 %d", statusCode)
					} else {
						detail = "透传上游"
					}
				}
				s.RecordLog(ProxyLogEntry{
					Level:      lvl,
					Kind:       "proxy",
					Instance:   instanceName,
					Method:     r.Method,
					Path:       r.URL.RequestURI(),
					Client:     summarizeClientUA(ua),
					Status:     statusCode,
					DurationMs: time.Since(t0).Milliseconds(),
					Detail:     detail,
				})
			}
		}
	})
}

func matchIfNoneMatch(headerVal, etag string) bool {
	h := strings.TrimSpace(headerVal)
	e := strings.TrimSpace(etag)
	if h == "" || e == "" {
		return false
	}
	if h == "*" {
		return true
	}
	stripWeak := func(s string) string {
		s = strings.TrimSpace(s)
		if strings.HasPrefix(s, "W/") || strings.HasPrefix(s, "w/") {
			s = strings.TrimSpace(s[2:])
		}
		return s
	}
	targetTag := stripWeak(e)
	for _, part := range strings.Split(h, ",") {
		if stripWeak(part) == targetTag {
			return true
		}
	}
	return false
}

func writeCachedHTTPResponse(w http.ResponseWriter, r *http.Request, resp *CachedResponse, cacheHeader string) {
	if resp.ETag != "" && matchIfNoneMatch(r.Header.Get("If-None-Match"), resp.ETag) {
		w.Header().Set("ETag", resp.ETag)
		if cc := resp.Header.Get("Cache-Control"); cc != "" {
			w.Header().Set("Cache-Control", cc)
		}
		if vary := resp.Header.Get("Vary"); vary != "" {
			w.Header().Set("Vary", vary)
		}
		if cacheHeader != "" {
			w.Header().Set("X-Cirro-Cache", cacheHeader)
		}
		w.WriteHeader(http.StatusNotModified)
		return
	}
	for k, vals := range resp.Header {
		if strings.EqualFold(k, "Referrer-Policy") || isCORSHeader(k) {
			continue
		}
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}
	if resp.ETag != "" && w.Header().Get("ETag") == "" {
		w.Header().Set("ETag", resp.ETag)
	}
	if cacheHeader != "" {
		w.Header().Set("X-Cirro-Cache", cacheHeader)
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	ct := strings.ToLower(w.Header().Get("Content-Type"))
	if strings.Contains(ct, "svg") || strings.Contains(ct, "html") {
		w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	}
	if resp.StatusCode == http.StatusOK && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		var modTime time.Time
		if lm := strings.TrimSpace(resp.Header.Get("Last-Modified")); lm != "" {
			if t, err := http.ParseTime(lm); err == nil {
				modTime = t
			}
		}
		w.Header().Del("Content-Length")
		http.ServeContent(w, r, "", modTime, bytes.NewReader(resp.Body))
		return
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(resp.Body)))
	w.WriteHeader(resp.StatusCode)
	if r.Method != http.MethodHead {
		_, _ = w.Write(resp.Body)
	}
}

func isCORSHeader(k string) bool {
	switch http.CanonicalHeaderKey(k) {
	case "Access-Control-Allow-Origin",
		"Access-Control-Allow-Credentials",
		"Access-Control-Expose-Headers",
		"Access-Control-Allow-Methods",
		"Access-Control-Allow-Headers":
		return true
	default:
		return false
	}
}

var errUpstreamTooLarge = fmt.Errorf("upstream response exceeds cache size limit")

func joinUpstreamPath(basePath, reqPath string) string {
	bp := strings.TrimSuffix(basePath, "/")
	if bp == "" || bp == "/" {
		return reqPath
	}
	if strings.HasPrefix(reqPath, bp+"/") || reqPath == bp {
		return reqPath
	}
	return bp + "/" + strings.TrimPrefix(reqPath, "/")
}

func (s *Service) fetchUpstream(ctx context.Context, target *url.URL, origReq *http.Request, overridePath string, overrideRawQuery string, forceIdentity bool) (*http.Response, []byte, error) {
	return s.fetchUpstreamWithLimit(ctx, target, origReq, overridePath, overrideRawQuery, forceIdentity, 16<<20)
}

func (s *Service) fetchUpstreamWithLimit(ctx context.Context, target *url.URL, origReq *http.Request, overridePath string, overrideRawQuery string, forceIdentity bool, maxBuf int64) (*http.Response, []byte, error) {
	if maxBuf <= 0 {
		maxBuf = 16 << 20
	}
	if s.upstreamSem != nil {
		select {
		case s.upstreamSem <- struct{}{}:
			defer func() { <-s.upstreamSem }()
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		}
	}
	u := *target
	if overridePath != "" {
		u.Path = joinUpstreamPath(target.Path, overridePath)
	} else {
		u.Path = joinUpstreamPath(target.Path, origReq.URL.Path)
	}
	u.RawQuery = overrideRawQuery
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, nil, err
	}
	for k, vals := range origReq.Header {
		canon := http.CanonicalHeaderKey(k)
		if hopByHopHeaders[canon] || canon == "Host" || canon == "Origin" || canon == "If-None-Match" || canon == "If-Modified-Since" ||
			canon == "Range" || canon == "If-Range" || canon == "If-Match" || canon == "If-Unmodified-Since" {
			continue
		}
		if forceIdentity && canon == "Accept-Encoding" {
			continue
		}
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}
	if forceIdentity {
		req.Header.Set("Accept-Encoding", "identity")
	}
	req.Host = target.Host
	resp, err := s.upstreamClient.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()

	var reader io.Reader = resp.Body
	enc := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding")))
	if forceIdentity && enc == "gzip" {
		gr, gerr := gzip.NewReader(resp.Body)
		if gerr != nil {
			return resp, nil, gerr
		}
		defer gr.Close()
		reader = gr
		resp.Header.Del("Content-Encoding")
		resp.Header.Del("ETag")
	}
	if resp.ContentLength > maxBuf {
		return resp, nil, errUpstreamTooLarge
	}
	body, rerr := io.ReadAll(io.LimitReader(reader, maxBuf+1))
	if rerr != nil {
		return resp, nil, rerr
	}
	if int64(len(body)) > maxBuf {
		return resp, nil, errUpstreamTooLarge
	}
	return resp, body, nil
}

func stripImageResizeQuery(rawQuery string) string {
	if rawQuery == "" {
		return ""
	}
	q, err := url.ParseQuery(rawQuery)
	if err != nil {
		return rawQuery
	}
	for k := range q {
		if imageResizeParams[strings.ToLower(k)] {
			q.Del(k)
		}
	}
	return q.Encode()
}

var reEmbyPrivateUserImage = regexp.MustCompile(`(?i)^(/emby)?/Users/[^/]+/Images(/.*)?$`)

func isPrivateImagePath(reqPath string) bool {
	return reEmbyPrivateUserImage.MatchString(reqPath) || reFNTVImage.MatchString(reqPath)
}

func hasAuthVaryHeader(h http.Header) bool {
	for _, raw := range h.Values("Vary") {
		for _, tok := range strings.Split(raw, ",") {
			switch strings.ToLower(strings.TrimSpace(tok)) {
			case "authorization", "cookie", "x-emby-token", "x-emby-authorization":
				return true
			}
		}
	}
	return false
}

func (s *Service) handleCachedImage(w http.ResponseWriter, r *http.Request, target *url.URL, rp *httputil.ReverseProxy, mw store.MediaWarpSettings) {
	t0 := time.Now()
	instName, _ := r.Context().Value(proxyInstCtxKey{}).(string)
	if instName == "" {
		instName = "播放反代"
	}
	clientLabel := summarizeClientUA(r.UserAgent())
	rawQuery := r.URL.RawQuery
	if mw.ImageOriginal {
		rawQuery = stripImageResizeQuery(rawQuery)
	}
	normURL := *r.URL
	normURL.RawQuery = rawQuery
	webpTag := "nowebp"
	if strings.Contains(strings.ToLower(r.Header.Get("Accept")), "image/webp") {
		webpTag = "webp"
	}
	cacheKey := BuildMediaCacheKey(&normURL, mediaWarpNamespace(target)+"|"+webpTag)
	if hit, status := s.imageCache.Get(cacheKey); hit != nil {
		if hit.RequireAuth {
			trustedLAN, _ := r.Context().Value(directLANCtxKey{}).(bool)
			lanOK := mw.LanBypass && trustedLAN && !hasMediaServerCredential(r)
			if !lanOK && (!hasMediaServerCredential(r) || !s.verifyUpstreamCredFor(r.Context(), target, r, r.URL.Path, rawQuery)) {
				r.Host = target.Host
				rp.ServeHTTP(w, r)
				return
			}
		}
		writeCachedHTTPResponse(w, r, hit, status)
		s.RecordLog(ProxyLogEntry{Level: "ok", Kind: "image", Instance: instName, Method: r.Method, Path: r.URL.Path, Client: clientLabel, Status: hit.StatusCode, Cache: status, DurationMs: time.Since(t0).Milliseconds()})
		return
	}
	ttl := ParseCacheDuration(mw.ImageCacheTTL, 72*time.Hour)
	credTag := credCacheTag(r)
	reqPath := stripTargetPath(r.URL.Path, target.Path)
	reqHasCred := hasMediaServerCredential(r)
	startImgEpoch := s.imageCache.Epoch()
	imgSFKey := "img|" + credTag + "|" + cacheKey
	doneImgSF := s.trackCacheSFKey(imgSFKey)
	defer doneImgSF()
	val, err, _ := s.cacheSF.Do(imgSFKey, func() (any, error) {
		bgCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		// Always request identity/decompressed bytes so br/gzip never poisons other clients.
		// Normalize Accept to match the cache bucket so AVIF never pollutes WebP/non-WebP keys.
		normReq := r.Clone(bgCtx)
		if webpTag == "webp" {
			normReq.Header.Set("Accept", "image/webp,*/*")
		} else {
			normReq.Header.Set("Accept", "*/*")
		}
		upResp, body, ferr := s.fetchUpstream(bgCtx, target, normReq, r.URL.Path, rawQuery, true)
		if ferr != nil {
			return nil, ferr
		}
		item := &CachedResponse{
			StatusCode:  upResp.StatusCode,
			Header:      cloneCleanHeader(upResp.Header),
			ETag:        strings.TrimSpace(upResp.Header.Get("ETag")),
			Body:        body,
			RequireAuth: hasAuthVaryHeader(upResp.Header) || (reqHasCred && isPrivateImagePath(reqPath)),
		}
		enc := strings.ToLower(strings.TrimSpace(item.Header.Get("Content-Encoding")))
		cc := strings.ToLower(item.Header.Get("Cache-Control"))
		noCache := strings.Contains(cc, "no-store") || strings.Contains(cc, "private")
		canCache := upResp.StatusCode == http.StatusOK && !noCache && len(body) > 0 && ttl > 0 && (enc == "" || enc == "identity")
		if canCache {
			if item.ETag == "" {
				item.ETag = makeBodyETag(body)
				item.Header.Set("ETag", item.ETag)
			}
			s.imageCache.SetIfEpoch(startImgEpoch, cacheKey, item, ttl)
		}
		return item, nil
	})
	if err != nil {
		if err == errUpstreamTooLarge {
			r.Host = target.Host
			rp.ServeHTTP(w, r)
			return
		}
		s.RecordLog(ProxyLogEntry{Level: "err", Kind: "image", Instance: instName, Method: r.Method, Path: r.URL.Path, Client: clientLabel, Status: http.StatusBadGateway, DurationMs: time.Since(t0).Milliseconds(), Detail: "图片上游失败：" + redactSensitiveURL(err.Error())})
		http.Error(w, "image upstream failed", http.StatusBadGateway)
		return
	}
	writeCachedHTTPResponse(w, r, val.(*CachedResponse), "MISS")
	s.RecordLog(ProxyLogEntry{Level: "info", Kind: "image", Instance: instName, Method: r.Method, Path: r.URL.Path, Client: clientLabel, Status: val.(*CachedResponse).StatusCode, Cache: "MISS", DurationMs: time.Since(t0).Milliseconds()})
}

func (s *Service) rewriteUpstreamSubtitleTarget(r *http.Request, ns string, mw store.MediaWarpSettings) (upPath string, upQuery string) {
	upPath = r.URL.Path
	q := r.URL.Query()
	srcExt := strings.ToLower(strings.TrimSpace(q.Get(mwSrcExtQuery)))
	if srcExt == "srt" || srcExt == "vtt" {
		if mw.SubtitleTranscodeEnabled && ((srcExt == "srt" && mw.SubtitleSRT2ASS) || (srcExt == "vtt" && mw.SubtitleVTT2ASS)) {
			low := strings.ToLower(upPath)
			if strings.HasSuffix(low, "/stream.ass") {
				upPath = upPath[:len(upPath)-len(".ass")] + "." + srcExt
			}
		}
		q.Del(mwSrcExtQuery)
		return upPath, q.Encode()
	}
	// Fallback lookup only while ASS transcoding is still enabled for that source format.
	if mw.SubtitleTranscodeEnabled {
		if orig := s.lookupSubtitleOrigPath(ns + "|" + upPath); orig != "" {
			lowOrig := strings.ToLower(orig)
			if (strings.HasSuffix(lowOrig, ".srt") && mw.SubtitleSRT2ASS) ||
				(strings.HasSuffix(lowOrig, ".vtt") && mw.SubtitleVTT2ASS) {
				return orig, q.Encode()
			}
		}
	}
	return upPath, q.Encode()
}

func (s *Service) handleSubtitle(w http.ResponseWriter, r *http.Request, target *url.URL, rp *httputil.ReverseProxy, mw store.MediaWarpSettings) {
	t0 := time.Now()
	instName, _ := r.Context().Value(proxyInstCtxKey{}).(string)
	if instName == "" {
		instName = "播放反代"
	}
	clientLabel := summarizeClientUA(r.UserAgent())
	origPath := r.URL.Path
	ns := mediaWarpNamespace(target)
	upPath, upQuery := s.rewriteUpstreamSubtitleTarget(r, ns, mw)
	normURL := *r.URL
	normURL.Path = upPath
	normURL.RawQuery = upQuery
	variant := ns + "|" + SubtitleStyleFingerprint(mw)
	cacheKey := BuildMediaCacheKey(&normURL, variant)

	if mw.SubtitleCacheEnabled {
		if hit, status := s.subtitleCache.Get(cacheKey); hit != nil {
			trustedLAN, _ := r.Context().Value(directLANCtxKey{}).(bool)
			lanOK := mw.LanBypass && trustedLAN && !hasMediaServerCredential(r)
			if !lanOK && (!hasMediaServerCredential(r) || !s.verifyUpstreamCredFor(r.Context(), target, r, upPath, upQuery)) {
				// Do not leak cached private subtitles to unauthenticated callers; forward real upstream subtitle path for auth.
				r.URL.Path = stripTargetPath(upPath, target.Path)
				r.URL.RawQuery = upQuery
				r.Host = target.Host
				rp.ServeHTTP(w, r)
				return
			}
			writeCachedHTTPResponse(w, r, hit, status)
			cacheTag := status
			if hit.Header != nil && hit.Header.Get("X-Cirro-Subtitle-Transcoded") != "" {
				cacheTag = status + "+ASS"
			}
			s.RecordLog(ProxyLogEntry{Level: "ok", Kind: "subtitle", Instance: instName, Method: r.Method, Path: origPath, Client: clientLabel, Status: hit.StatusCode, Cache: cacheTag, DurationMs: time.Since(t0).Milliseconds()})
			return
		}
	}

	ttl := ParseCacheDuration(mw.SubtitleCacheTTL, 2*time.Hour)
	credTag := credCacheTag(r)
	sfKey := "sub|" + credTag + "|" + cacheKey
	wantASS := strings.HasSuffix(strings.ToLower(r.URL.Path), ".ass")
	srcExt := strings.ToLower(strings.TrimSpace(r.URL.Query().Get(mwSrcExtQuery)))
	if srcExt == "" {
		srcExt = strings.TrimPrefix(strings.ToLower(path.Ext(upPath)), ".")
	}
	rewrittenForASS := wantASS && !strings.EqualFold(upPath, origPath)

	type subFetchResult struct {
		item             *CachedResponse
		transcodeSkipped bool
		transcodeChanged bool
		isPlain          bool
	}
	startSubEpoch := s.subtitleCache.Epoch()
	load := func() (*subFetchResult, error) {
		bgCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		upResp, body, ferr := s.fetchUpstreamWithLimit(bgCtx, target, r, upPath, upQuery, true, 8<<20)
		if ferr != nil {
			return nil, ferr
		}
		hdr := cloneCleanHeader(upResp.Header)
		etag := strings.TrimSpace(upResp.Header.Get("ETag"))
		enc := strings.ToLower(strings.TrimSpace(hdr.Get("Content-Encoding")))
		cc := strings.ToLower(hdr.Get("Cache-Control"))
		noCache := strings.Contains(cc, "no-store") || strings.Contains(cc, "private")
		isPlain := enc == "" || enc == "identity"
		transcodeSkipped := false
		transcodeChanged := false
		if isPlain && upResp.StatusCode == http.StatusOK && mw.SubtitleTranscodeEnabled {
			t := time.NewTimer(2 * time.Second)
			select {
			case s.subTransSem <- struct{}{}:
				t.Stop()
				if transcoded, kind, changed := TranscodeSubtitleToASSWithHint(body, mw, srcExt); changed {
					body = transcoded
					transcodeChanged = true
					hdr.Set("Content-Type", "text/x-ssa; charset=utf-8")
					hdr.Del("Content-Encoding")
					hdr.Del("ETag")
					hdr.Set("X-Cirro-Subtitle-Transcoded", kind)
					etag = makeBodyETag(body)
					hdr.Set("ETag", etag)
					s.subTranscoded.Add(1)
				}
				<-s.subTransSem
			case <-t.C:
				transcodeSkipped = true
				hdr.Set("X-Cirro-Cache", "BYPASS")
			case <-bgCtx.Done():
				t.Stop()
				transcodeSkipped = true
				hdr.Set("X-Cirro-Cache", "BYPASS")
			}
		}
		item := &CachedResponse{
			StatusCode: upResp.StatusCode,
			Header:     hdr,
			ETag:       etag,
			Body:       body,
		}
		if !transcodeSkipped && isPlain && !noCache && mw.SubtitleCacheEnabled && upResp.StatusCode == http.StatusOK && len(body) > 0 && ttl > 0 {
			if item.ETag == "" {
				item.ETag = makeBodyETag(body)
				item.Header.Set("ETag", item.ETag)
			}
			s.subtitleCache.SetIfEpoch(startSubEpoch, cacheKey, item, ttl)
		}
		return &subFetchResult{
			item:             item,
			transcodeSkipped: transcodeSkipped,
			transcodeChanged: transcodeChanged,
			isPlain:          isPlain,
		}, nil
	}

	var fetched *subFetchResult
	var item *CachedResponse
	var err error
	if sfKey != "" {
		doneSubSF := s.trackCacheSFKey(sfKey)
		defer doneSubSF()
		var val any
		val, err, _ = s.cacheSF.Do(sfKey, func() (any, error) { return load() })
		if err == nil {
			fetched = val.(*subFetchResult)
		}
	} else {
		fetched, err = load()
	}
	if err == nil && fetched != nil {
		item = fetched.item
		if fetched.transcodeSkipped && wantASS {
			err = errSubtitleTranscodeBusy
		} else {
			wantTranscode := (srcExt == "srt" && mw.SubtitleSRT2ASS) || (srcExt == "vtt" && mw.SubtitleVTT2ASS)
			if rewrittenForASS && fetched.isPlain && item.StatusCode == http.StatusOK && len(item.Body) > 0 && wantTranscode && !fetched.transcodeChanged && !IsASS(item.Body) {
				err = errSubtitleTranscodeFailed
			}
		}
	}
	if err != nil {
		if err == errSubtitleTranscodeBusy {
			s.RecordLog(ProxyLogEntry{Level: "warn", Kind: "subtitle", Instance: instName, Method: r.Method, Path: origPath, Client: clientLabel, Status: http.StatusServiceUnavailable, Cache: "BYPASS", DurationMs: time.Since(t0).Milliseconds(), Detail: "字幕转码繁忙"})
			w.Header().Set("X-Cirro-Cache", "BYPASS")
			w.Header().Set("Retry-After", "1")
			http.Error(w, "subtitle transcoder busy, retry shortly", http.StatusServiceUnavailable)
			return
		}
		if err == errSubtitleTranscodeFailed {
			s.RecordLog(ProxyLogEntry{Level: "warn", Kind: "subtitle", Instance: instName, Method: r.Method, Path: origPath, Client: clientLabel, Status: http.StatusUnsupportedMediaType, Cache: "BYPASS", DurationMs: time.Since(t0).Milliseconds(), Detail: "字幕转 ASS 失败"})
			w.Header().Set("X-Cirro-Cache", "BYPASS")
			http.Error(w, "subtitle could not be transcoded to ASS", http.StatusUnsupportedMediaType)
			return
		}
		if err == errUpstreamTooLarge {
			wantTranscode := (srcExt == "srt" && mw.SubtitleSRT2ASS) || (srcExt == "vtt" && mw.SubtitleVTT2ASS)
			if rewrittenForASS && mw.SubtitleTranscodeEnabled && wantTranscode {
				s.RecordLog(ProxyLogEntry{Level: "warn", Kind: "subtitle", Instance: instName, Method: r.Method, Path: origPath, Client: clientLabel, Status: http.StatusUnsupportedMediaType, Cache: "BYPASS", DurationMs: time.Since(t0).Milliseconds(), Detail: "字幕体积超过转码上限"})
				w.Header().Set("X-Cirro-Cache", "BYPASS")
				http.Error(w, "subtitle exceeds transcode limit", http.StatusUnsupportedMediaType)
				return
			}
			r.URL.Path = stripTargetPath(upPath, target.Path)
			r.URL.RawQuery = upQuery
			r.Host = target.Host
			rp.ServeHTTP(w, r)
			return
		}
		s.RecordLog(ProxyLogEntry{Level: "err", Kind: "subtitle", Instance: instName, Method: r.Method, Path: origPath, Client: clientLabel, Status: http.StatusBadGateway, DurationMs: time.Since(t0).Milliseconds(), Detail: "字幕上游失败：" + redactSensitiveURL(err.Error())})
		http.Error(w, "subtitle upstream failed", http.StatusBadGateway)
		return
	}
	hdrState := "BYPASS"
	if item.Header.Get("X-Cirro-Cache") == "BYPASS" {
		hdrState = "BYPASS"
	} else if mw.SubtitleCacheEnabled {
		hdrState = "MISS"
	}
	logCache := hdrState
	logLevel := "info"
	logDetail := ""
	if item.Header.Get("X-Cirro-Subtitle-Transcoded") != "" {
		logCache = hdrState + "+ASS"
		logLevel = "ok"
		logDetail = "已动态转码为 ASS"
	}
	s.RecordLog(ProxyLogEntry{Level: logLevel, Kind: "subtitle", Instance: instName, Method: r.Method, Path: origPath, Client: clientLabel, Status: item.StatusCode, Cache: logCache, DurationMs: time.Since(t0).Milliseconds(), Detail: logDetail})
	writeCachedHTTPResponse(w, r, item, hdrState)
}

var (
	errSubtitleTranscodeBusy   = errors.New("subtitle transcode busy")
	errSubtitleTranscodeFailed = errors.New("subtitle transcode failed")
)

func credCacheTag(r *http.Request) string {
	parts := extractMediaServerCredParts(r)
	if len(parts) == 0 {
		return "anon"
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\n")))
	return "u_" + base64.RawURLEncoding.EncodeToString(sum[:8])
}

func hasDotDotSegment(urlPath string) bool {
	return strings.Contains(urlPath, "\\") || storage.HasDotDotSegment(urlPath)
}

func needsResponseRewrite(reqPath string, mw store.MediaWarpSettings) bool {
	if reEmbyPlaybackInfo.MatchString(reqPath) || reFNTVStream.MatchString(reqPath) ||
		reEmbyUserItemDetail.MatchString(reqPath) || reEmbyEpisodesList.MatchString(reqPath) {
		return true
	}
	return mw.ForceDirectPlay && reEmbyBaseHTMLPlayer.MatchString(reqPath)
}

func normalizeRewriteAcceptEncoding(raw string) string {
	low := strings.ToLower(raw)
	hasUnsupported := false
	acceptsGzip := false
	for _, part := range strings.Split(low, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		tok, params, hasSemi := strings.Cut(part, ";")
		tok = strings.TrimSpace(tok)
		zeroQ := false
		if hasSemi {
			for _, p := range strings.Split(params, ";") {
				pk, pv, ok := strings.Cut(strings.TrimSpace(p), "=")
				if ok && strings.TrimSpace(pk) == "q" {
					if qv, err := strconv.ParseFloat(strings.TrimSpace(pv), 64); err == nil && qv <= 0 {
						zeroQ = true
					}
				}
			}
		}
		switch tok {
		case "gzip":
			if !zeroQ {
				acceptsGzip = true
			}
		case "identity":
			// already decoded safely
		default:
			hasUnsupported = true
		}
	}
	if !hasUnsupported {
		return raw
	}
	if acceptsGzip {
		return "gzip"
	}
	return "identity"
}

var reEmbyCrossOriginMethod = regexp.MustCompile(`(getCrossOriginValue\s*=\s*function\s*\([^)]*\)\s*\{[^}]{0,160}?)"anonymous"`)

func rewriteBaseHTMLPlayer(resp *http.Response) error {
	raw, modifiable, err := readBody(resp)
	if err != nil || !modifiable {
		return nil
	}
	updated := bytes.ReplaceAll(raw, []byte(`mediaSource.IsRemote&&"DirectPlay"===playMethod?null:"anonymous"`), []byte("null"))
	updated = reEmbyCrossOriginMethod.ReplaceAll(updated, []byte("${1}null"))
	if bytes.Equal(updated, raw) && strings.Contains(strings.ToLower(resp.Request.URL.Path), "plugin.js") {
		patch := []byte("\n;(function(){try{var d=window.defined&&window.defined['modules/htmlvideoplayer/plugin.js'];if(d&&d.default&&d.default.prototype){d.default.prototype.getCrossOriginValue=function(){return null;};}}catch(e){}})();\n")
		updated = append(updated, patch...)
	}
	writeBody(resp, updated)
	return nil
}

// rewriteFNTVStream implements Wzq-MediaWarp's exact FNTV ^/v/api/v1/stream$ protocol.
func (s *Service) rewriteFNTVStream(resp *http.Response, mw store.MediaWarpSettings) error {
	raw, modifiable, err := readBody(resp)
	if err != nil || !modifiable {
		return nil
	}
	var payload map[string]any
	if json.Unmarshal(raw, &payload) != nil {
		writeBody(resp, raw)
		return nil
	}
	code, ok := payload["code"].(float64)
	if !ok || int(code) != 0 {
		writeBody(resp, raw)
		return nil
	}
	data, ok := payload["data"].(map[string]any)
	if !ok {
		writeBody(resp, raw)
		return nil
	}
	fsMap, _ := data["file_stream"].(map[string]any)
	filePath, _ := fsMap["path"].(string)
	if filePath == "" {
		writeBody(resp, raw)
		return nil
	}
	redirectURL, matched := s.resolveStreamRedirectWithUA(resp.Request.Context(), filePath, mw, strings.TrimSpace(resp.Request.UserAgent()))
	if !matched || redirectURL == "" {
		if qs, ok := data["direct_link_qualities"].([]any); ok && len(qs) > 0 {
			if q0, ok := qs[0].(map[string]any); ok {
				if uStr, _ := q0["url"].(string); strings.Contains(uStr, "/play/") {
					if finalU, ok := s.resolveOwnPlayURL(resp.Request.Context(), uStr, mw); ok {
						redirectURL, matched = finalU, true
					}
				}
			}
		}
	}
	if !matched || redirectURL == "" {
		writeBody(resp, raw)
		return nil
	}
	if qs, ok := data["direct_link_qualities"].([]any); ok && len(qs) > 0 {
		if q0, ok := qs[0].(map[string]any); ok {
			q0["url"] = redirectURL
			q0["resolution"] = "Cirro 直链 302"
			s.redirected302.Add(1)
		}
	}
	updated, _ := json.Marshal(payload)
	writeBody(resp, updated)
	return nil
}

func extractVideoItemID(urlPath string) string {
	low := strings.ToLower(urlPath)
	for _, marker := range []string{"/videos/", "/items/", "/library/parts/", "/audio/"} {
		if idx := strings.Index(low, marker); idx >= 0 {
			rest := urlPath[idx+len(marker):]
			if slash := strings.Index(rest, "/"); slash > 0 {
				return rest[:slash]
			}
		}
	}
	return ""
}

// InvalidateOwnPlayURLCache clears cached direct-link and redirect entries corresponding to a local /play/ URL.
func (s *Service) InvalidateOwnPlayURLCache(rawURL string, mw store.MediaWarpSettings) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return
	}
	effPath := u.Path
	if idx := strings.Index(effPath, "/play/"); idx >= 0 {
		effPath = effPath[idx:]
	}
	if strings.HasPrefix(effPath, "/play/s/") {
		segs := strings.SplitN(strings.TrimPrefix(effPath, "/play/s/"), "/", 4)
		if len(segs) == 4 && (segs[2] == "id" || segs[2] == "path") {
			effPath = "/play/" + segs[2] + "/" + segs[3]
			if segs[2] == "id" {
				if parts := strings.SplitN(segs[3], "/", 3); len(parts) >= 2 {
					effPath = "/play/id/" + parts[0] + "/" + parts[1]
				}
			}
		}
	}
	effPath = path.Clean(effPath)
	var key string
	if strings.HasPrefix(effPath, "/play/id/") {
		parts := strings.SplitN(strings.TrimPrefix(effPath, "/play/id/"), "/", 3)
		if len(parts) >= 2 {
			key = directLinkCacheKey(parts[0], "", parts[1])
		}
	} else if strings.HasPrefix(effPath, "/play/path/") {
		parts := strings.SplitN(strings.TrimPrefix(effPath, "/play/path/"), "/", 2)
		if len(parts) == 2 {
			key = directLinkCacheKey(parts[0], "/"+parts[1], "")
		}
	}
	if key != "" {
		s.cacheMu.Lock()
		delete(s.cache, key)
		s.cacheMu.Unlock()
	}
}

func (s *Service) resolveOwnPlayURL(ctx context.Context, rawURL string, mw store.MediaWarpSettings) (string, bool) {
	if !mw.Enabled {
		return "", false
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", false
	}
	// Require matching own BaseURL host (or relative path) so external domains cannot trigger local storage lookups.
	effPath := u.Path
	if u.Host != "" {
		baseU, berr := url.Parse(strings.TrimSpace(mw.BaseURL))
		if berr != nil || baseU.Host == "" || !strings.EqualFold(u.Host, baseU.Host) {
			return "", false
		}
		if basePrefix := strings.TrimRight(baseU.Path, "/"); basePrefix != "" {
			if !strings.HasPrefix(effPath, basePrefix+"/") {
				return "", false
			}
			effPath = strings.TrimPrefix(effPath, basePrefix)
		}
	}
	pathSigned := false
	if strings.HasPrefix(effPath, "/play/s/") {
		segs := strings.SplitN(strings.TrimPrefix(effPath, "/play/s/"), "/", 4)
		if len(segs) < 4 || (segs[2] != "id" && segs[2] != "path") || strings.Contains(segs[3], "\\") {
			return "", false
		}
		for _, seg := range strings.Split(segs[3], "/") {
			if seg == ".." {
				return "", false
			}
		}
		innerPath := "/play/" + segs[2] + "/" + segs[3]
		if segs[2] == "id" {
			parts := strings.SplitN(segs[3], "/", 3)
			if len(parts) >= 2 {
				innerPath = "/play/id/" + parts[0] + "/" + parts[1]
			}
		}
		canonical := path.Clean(innerPath)
		if !strings.HasPrefix(canonical, "/play/"+segs[2]+"/") {
			return "", false
		}
		if mw.SignEnabled {
			if strings.TrimSpace(mw.SignSecret) == "" {
				return "", false
			}
			exp, perr := strconv.ParseInt(segs[0], 10, 64)
			if perr != nil || time.Now().Unix() > exp {
				return "", false
			}
			if !hmac.Equal([]byte(segs[1]), []byte(SignPlayPath(mw.SignSecret, canonical, exp))) {
				return "", false
			}
		}
		effPath = canonical
		pathSigned = true
	}
	if !pathSigned && mw.SignEnabled {
		if strings.TrimSpace(mw.SignSecret) == "" || strings.Contains(effPath, "\\") {
			return "", false
		}
		for _, seg := range strings.Split(effPath, "/") {
			if seg == ".." {
				return "", false
			}
		}
		effPath = path.Clean(effPath)
		expStr := u.Query().Get("exp")
		sig := u.Query().Get("sig")
		exp, perr := strconv.ParseInt(expStr, 10, 64)
		if perr != nil || sig == "" || time.Now().Unix() > exp {
			return "", false
		}
		if !hmac.Equal([]byte(sig), []byte(SignPlayPath(mw.SignSecret, effPath, exp))) {
			return "", false
		}
	}
	if strings.Contains(effPath, "\\") {
		return "", false
	}
	effPath = path.Clean(effPath)
	if strings.HasPrefix(effPath, "/play/id/") {
		parts := strings.SplitN(strings.TrimPrefix(effPath, "/play/id/"), "/", 3)
		if len(parts) >= 2 {
			if target, err := s.resolveCachedURL(ctx, parts[0], "", parts[1]); err == nil && (strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://")) {
				return target, true
			}
		}
	} else if strings.HasPrefix(effPath, "/play/path/") {
		parts := strings.SplitN(strings.TrimPrefix(effPath, "/play/path/"), "/", 2)
		if len(parts) == 2 {
			if target, err := s.resolveCachedURL(ctx, parts[0], "/"+parts[1], ""); err == nil && (strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://")) {
				return target, true
			}
		}
	}
	return "", false
}

type finalRedirectResult struct {
	url   string
	stale bool
}

func (s *Service) followFinalRedirectWithUA(ctx context.Context, rawURL, clientUA string) (string, bool) {
	uaKey := strings.TrimSpace(clientUA)
	if len(uaKey) > 120 {
		uaKey = uaKey[:120]
	}
	cacheKey := rawURL + "\x00" + uaKey
	now := time.Now()
	s.redirMu.RLock()
	if item, ok := s.redirCache[cacheKey]; ok && now.Before(item.expiresAt) {
		s.redirMu.RUnlock()
		return item.url, false
	}
	s.redirMu.RUnlock()

	startRedirEpoch := s.redirEpoch.Load()
	untrackRedir := s.trackRedirKey(cacheKey)
	defer untrackRedir()
	ch := s.redirSF.DoChan(cacheKey, func() (any, error) {
		sfCtx, sfCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer sfCancel()
		localStale := false
		lastSafe := rawURL
		cur := rawURL
		visited := map[string]bool{cur: true}
		c := s.redirectClient
		if c == nil {
			c = newSSRFSafeRedirectClient()
		}
		for hop := 0; hop < 3; hop++ {
			curURL, err := url.Parse(cur)
			if err != nil || (curURL.Scheme != "http" && curURL.Scheme != "https") || curURL.User != nil {
				break
			}
			req, err := http.NewRequestWithContext(sfCtx, http.MethodGet, cur, nil)
			if err != nil {
				break
			}
			req.Header.Set("Range", "bytes=0-0")
			if uaKey != "" {
				req.Header.Set("User-Agent", uaKey)
			}
			resp, err := c.Do(req)
			if err != nil {
				// Target blocked by SSRF dialer or unreachable — return last verified safe URL, NOT cur.
				break
			}
			drainAndCloseBody(resp.Body)
			if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusGone {
				localStale = true
				break
			}
			lastSafe = cur
			if resp.StatusCode >= 300 && resp.StatusCode < 400 {
				loc := strings.TrimSpace(resp.Header.Get("Location"))
				if loc == "" {
					break
				}
				locURL, perr := url.Parse(loc)
				if perr != nil {
					break
				}
				nextURL := curURL.ResolveReference(locURL)
				if (nextURL.Scheme != "http" && nextURL.Scheme != "https") || nextURL.Host == "" || nextURL.User != nil {
					break
				}
				if ip := net.ParseIP(nextURL.Hostname()); ip != nil && isBlockedSSRFIp(ip) {
					break
				}
				nextStr := nextURL.String()
				if visited[nextStr] {
					break
				}
				visited[nextStr] = true
				cur = nextStr
				continue
			}
			break
		}
		if lastSafe != rawURL && !localStale {
			nowRedir := time.Now()
			s.redirMu.Lock()
			if s.redirEpoch.Load() == startRedirEpoch {
				if len(s.redirCache) >= 2048 {
					for k, v := range s.redirCache {
						if nowRedir.After(v.expiresAt) {
							delete(s.redirCache, k)
						}
					}
					if len(s.redirCache) >= 2048 {
						evicted := 0
						for k := range s.redirCache {
							delete(s.redirCache, k)
							evicted++
							if evicted >= 256 {
								break
							}
						}
					}
				}
				s.redirCache[cacheKey] = cacheItem{url: lastSafe, expiresAt: nowRedir.Add(finalRedirectTTL)}
			}
			s.redirMu.Unlock()
		}
		return finalRedirectResult{url: lastSafe, stale: localStale}, nil
	})
	select {
	case <-ctx.Done():
		return rawURL, false
	case resWrap := <-ch:
		if res, ok := resWrap.Val.(finalRedirectResult); ok {
			return res.url, res.stale
		}
		return rawURL, false
	}
}

func readSafeStrmFirstLine(mediaPath string) (string, bool) {
	if hasDotDotSegment(strings.ReplaceAll(mediaPath, "\\", "/")) {
		return "", false
	}
	info, err := os.Lstat(mediaPath)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 64<<10 {
		return "", false
	}
	f, err := os.Open(mediaPath)
	if err != nil {
		return "", false
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 64<<10))
	if err != nil {
		return "", false
	}
	raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	for _, line := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
		if idx := strings.IndexByte(line, '\r'); idx >= 0 {
			line = line[:idx]
		}
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.ContainsRune(line, '\x00') {
			return "", false
		}
		return line, true
	}
	return "", false
}

func (s *Service) resolveStreamRedirect(ctx context.Context, mediaPath string, mw store.MediaWarpSettings) (string, bool) {
	return s.resolveStreamRedirectWithUA(ctx, mediaPath, mw, "")
}

func (s *Service) resolveStreamRedirectWithUA(ctx context.Context, mediaPath string, mw store.MediaWarpSettings, clientUA string) (string, bool) {
	if strings.HasSuffix(strings.ToLower(mediaPath), ".strm") {
		if line, ok := readSafeStrmFirstLine(mediaPath); ok {
			if strings.HasPrefix(line, "http://") || strings.HasPrefix(line, "https://") {
				if strings.Contains(line, "/play/") {
					if target, ok := s.resolveOwnPlayURL(ctx, line, mw); ok {
						if mw.StrmFinalURL {
							u, stale := s.followFinalRedirectWithUA(ctx, target, clientUA)
							if stale {
								s.InvalidateOwnPlayURLCache(line, mw)
								if t2, ok2 := s.resolveOwnPlayURL(ctx, line, mw); ok2 {
									u, _ = s.followFinalRedirectWithUA(ctx, t2, clientUA)
								}
							}
							return u, true
						}
						return target, true
					}
					// If pointing to our own BaseURL /play/ and signature/target failed, reject instead of falling through.
					if baseU, berr := url.Parse(strings.TrimSpace(mw.BaseURL)); berr == nil && baseU.Host != "" {
						if lineU, lerr := url.Parse(line); lerr == nil && strings.EqualFold(lineU.Host, baseU.Host) {
							return "", false
						}
					}
				}
				if mw.StrmFinalURL {
					u, _ := s.followFinalRedirectWithUA(ctx, line, clientUA)
					return u, true
				}
				return line, true
			}
		}
	}
	// Boundary-aware longest-prefix matching for PathMappings with traversal guard.
	var best store.PathMapping
	bestLen := -1
	normMedia := path.Clean("/" + strings.TrimPrefix(strings.ReplaceAll(mediaPath, "\\", "/"), "/"))
	for _, m := range mw.PathMappings {
		rawSP := strings.TrimSpace(m.ServerPrefix)
		sp := path.Clean("/" + strings.TrimPrefix(strings.TrimSuffix(strings.ReplaceAll(rawSP, "\\", "/"), "/"), "/"))
		if (sp == "/" && rawSP == "") || m.StorageID == "" {
			continue
		}
		if sp == "/" || normMedia == sp || strings.HasPrefix(normMedia, sp+"/") {
			if len(sp) > bestLen {
				bestLen = len(sp)
				best = m
			}
		}
	}
	if bestLen >= 0 {
		sp := path.Clean("/" + strings.TrimPrefix(strings.TrimSuffix(strings.ReplaceAll(best.ServerPrefix, "\\", "/"), "/"), "/"))
		basePrefix := path.Clean("/" + strings.TrimPrefix(strings.TrimSuffix(strings.ReplaceAll(best.StoragePrefix, "\\", "/"), "/"), "/"))
		suffix := strings.TrimPrefix(strings.TrimPrefix(normMedia, sp), "/")
		rel := path.Clean(basePrefix + "/" + suffix)
		if basePrefix != "/" && rel != basePrefix && !strings.HasPrefix(rel, basePrefix+"/") {
			return "", false
		}
		if u, err := s.resolveCachedURL(ctx, best.StorageID, rel, ""); err == nil && (strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://")) {
			if mw.StrmFinalURL {
				finalU, stale := s.followFinalRedirectWithUA(ctx, u, clientUA)
				if stale {
					s.cacheMu.Lock()
					delete(s.cache, directLinkCacheKey(best.StorageID, rel, ""))
					s.cacheMu.Unlock()
					if u2, err2 := s.resolveCachedURL(ctx, best.StorageID, rel, ""); err2 == nil && u2 != "" {
						finalU, _ = s.followFinalRedirectWithUA(ctx, u2, clientUA)
					}
				}
				return finalU, true
			}
			return u, true
		}
	}
	return "", false
}

func (s *Service) isPrewarmTarget(msPath string, mw store.MediaWarpSettings) bool {
	if strings.HasSuffix(strings.ToLower(msPath), ".strm") {
		return true
	}
	normMedia := path.Clean("/" + strings.TrimPrefix(strings.ReplaceAll(msPath, "\\", "/"), "/"))
	for _, m := range mw.PathMappings {
		rawSP := strings.TrimSpace(m.ServerPrefix)
		sp := path.Clean("/" + strings.TrimPrefix(strings.TrimSuffix(strings.ReplaceAll(rawSP, "\\", "/"), "/"), "/"))
		if (sp == "/" && rawSP == "") || m.StorageID == "" {
			continue
		}
		if sp == "/" || normMedia == sp || strings.HasPrefix(normMedia, sp+"/") {
			return true
		}
	}
	return false
}

func (s *Service) rememberAndPrewarmSource(ns, itemID, msID, msPath string, mw store.MediaWarpSettings) {
	if msPath == "" {
		return
	}
	if itemID != "" && msID != "" {
		s.rememberMediaSource(ns+"|"+itemID+"|"+msID, msPath)
	}
	if msID != "" {
		s.rememberMediaSource(ns+"|"+msID, msPath)
	}
	if itemID != "" {
		s.rememberMediaSource(ns+"|"+itemID, msPath)
	}
	if mw.Prewarm && s.isPrewarmTarget(msPath, mw) {
		parentCtx := s.baseCtx
		if parentCtx == nil {
			parentCtx = context.Background()
		}
		if parentCtx.Err() != nil {
			return
		}
		select {
		case s.prewarmSem <- struct{}{}:
			s.bgWG.Add(1)
			go func(mp string) {
				defer s.bgWG.Done()
				defer func() { <-s.prewarmSem }()
				bgCtx, cancel := context.WithTimeout(parentCtx, 8*time.Second)
				defer cancel()
				_, _ = s.resolveStreamRedirect(bgCtx, mp, mw)
			}(msPath)
		default:
		}
	}
}

func (s *Service) inspectItemsForPrewarm(resp *http.Response, mw store.MediaWarpSettings, ns string) error {
	raw, modifiable, err := readBody(resp)
	if err != nil || !modifiable {
		return nil
	}
	defer writeBody(resp, raw)
	var payload map[string]any
	if json.Unmarshal(raw, &payload) != nil {
		return nil
	}
	recordObj := func(obj map[string]any) {
		itemID, _ := obj["Id"].(string)
		if srcs, ok := obj["MediaSources"].([]any); ok {
			for _, it := range srcs {
				if ms, ok := it.(map[string]any); ok {
					msID, _ := ms["Id"].(string)
					msPath, _ := ms["Path"].(string)
					s.rememberAndPrewarmSource(ns, itemID, msID, msPath, mw)
				}
			}
		} else if p, _ := obj["Path"].(string); p != "" && itemID != "" {
			s.rememberAndPrewarmSource(ns, itemID, "", p, mw)
		}
	}
	recordObj(payload)
	if items, ok := payload["Items"].([]any); ok {
		for _, it := range items {
			if m, ok := it.(map[string]any); ok {
				recordObj(m)
			}
		}
	}
	return nil
}

func (s *Service) fetchMediaSourceFromUpstream(ctx context.Context, target *url.URL, orig *http.Request, ns, itemID, msID string) string {
	sfKey := "mslookup|" + credCacheTag(orig) + "|" + ns + "|" + itemID + "|" + msID
	doneMSSF := s.trackCacheSFKey(sfKey)
	defer doneMSSF()
	val, _, _ := s.cacheSF.Do(sfKey, func() (any, error) {
		embyPrefix := ""
		if strings.HasPrefix(strings.ToLower(stripTargetPath(orig.URL.Path, target.Path)), "/emby/") {
			embyPrefix = "/emby"
		}
		pbURL := *target
		pbURL.Path = joinUpstreamPath(target.Path, fmt.Sprintf("%s/Items/%s/PlaybackInfo", embyPrefix, url.PathEscape(itemID)))
		q := url.Values{}
		q.Set("IsPlayback", "false")
		q.Set("AutoOpenLiveStream", "false")
		if ak := queryParamFold(orig.URL.Query(), "api_key"); ak != "" {
			q.Set("api_key", ak)
		}
		if xt := queryParamFold(orig.URL.Query(), "X-Emby-Token"); xt != "" {
			q.Set("X-Emby-Token", xt)
		}
		pbURL.RawQuery = q.Encode()

		cctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(cctx, http.MethodGet, pbURL.String(), nil)
		if err != nil {
			return "", nil
		}
		for _, h := range []string{"X-Emby-Token", "X-Emby-Authorization", "Authorization", "X-Plex-Token", "Cookie"} {
			for _, v := range orig.Header.Values(h) {
				req.Header.Add(h, v)
			}
		}
		resp, err := s.upstreamClient.Do(req)
		if err != nil {
			return "", nil
		}
		defer drainAndCloseBody(resp.Body)
		if resp.StatusCode != http.StatusOK {
			return "", nil
		}
		var pb struct {
			MediaSources []struct {
				ID   string `json:"Id"`
				Path string `json:"Path"`
			} `json:"MediaSources"`
		}
		if json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&pb) != nil {
			return "", nil
		}
		found := ""
		for _, ms := range pb.MediaSources {
			if ms.Path == "" {
				continue
			}
			s.rememberMediaSource(ns+"|"+itemID+"|"+ms.ID, ms.Path)
			s.rememberMediaSource(ns+"|"+ms.ID, ms.Path)
			s.rememberMediaSource(ns+"|"+itemID, ms.Path)
			if msID == "" {
				if found == "" {
					found = ms.Path
				}
				continue
			}
			normReq := strings.TrimPrefix(strings.ToLower(msID), "mediasource_")
			normCur := strings.TrimPrefix(strings.ToLower(ms.ID), "mediasource_")
			if strings.EqualFold(ms.ID, msID) || (normReq != "" && normReq == normCur) {
				found = ms.Path
			}
		}
		return found, nil
	})
	if str, ok := val.(string); ok {
		return str
	}
	return ""
}

func readBody(resp *http.Response) ([]byte, bool, error) {
	enc := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding")))
	if enc != "" && enc != "gzip" && enc != "identity" {
		return nil, false, nil
	}
	const maxBuf = 8 << 20
	if enc == "gzip" {
		rawAll, err := io.ReadAll(io.LimitReader(resp.Body, maxBuf+1))
		if err != nil {
			drainAndCloseBody(resp.Body)
			return nil, false, err
		}
		if len(rawAll) > maxBuf {
			// Restore original gzip stream intact so ReverseProxy forwards it cleanly.
			resp.Body = struct {
				io.Reader
				io.Closer
			}{io.MultiReader(bytes.NewReader(rawAll), resp.Body), resp.Body}
			return nil, false, nil
		}
		_ = resp.Body.Close()
		gr, err := gzip.NewReader(bytes.NewReader(rawAll))
		if err != nil {
			resp.Body = io.NopCloser(bytes.NewReader(rawAll))
			return nil, false, nil
		}
		defer gr.Close()
		b, err := io.ReadAll(io.LimitReader(gr, maxBuf+1))
		if err != nil || len(b) > maxBuf {
			resp.Body = io.NopCloser(bytes.NewReader(rawAll))
			return nil, false, nil
		}
		return b, true, nil
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBuf+1))
	if err != nil {
		_ = resp.Body.Close()
		return nil, false, err
	}
	if len(b) > maxBuf {
		// Restore full stream intact so ReverseProxy forwards oversized body cleanly.
		resp.Body = struct {
			io.Reader
			io.Closer
		}{io.MultiReader(bytes.NewReader(b), resp.Body), resp.Body}
		return nil, false, nil
	}
	_ = resp.Body.Close()
	return b, true, nil
}

func writeBody(resp *http.Response, body []byte) {
	resp.Header.Del("Content-Encoding")
	resp.Header.Del("ETag")
	resp.Header.Set("Content-Length", strconv.Itoa(len(body)))
	resp.ContentLength = int64(len(body))
	resp.Body = io.NopCloser(bytes.NewReader(body))
}

func (s *Service) rewritePlaybackInfo(resp *http.Response, mw store.MediaWarpSettings, ns, reqPath string) error {
	raw, modifiable, err := readBody(resp)
	if err != nil {
		return err
	}
	if !modifiable {
		return nil
	}
	var payload map[string]any
	if json.Unmarshal(raw, &payload) != nil {
		writeBody(resp, raw)
		return nil
	}
	pathForPrefix := reqPath
	if pathForPrefix == "" {
		pathForPrefix = resp.Request.URL.Path
	}
	itemID := extractVideoItemID(pathForPrefix)
	embyPrefix := ""
	lowReqPath := strings.ToLower(pathForPrefix)
	if idx := strings.Index(lowReqPath, "/items/"); idx > 0 {
		embyPrefix = strings.TrimRight(pathForPrefix[:idx], "/")
	} else if strings.HasPrefix(lowReqPath, "/emby/") {
		embyPrefix = "/emby"
	}
	if sources, ok := payload["MediaSources"].([]any); ok {
		for _, item := range sources {
			ms, ok := item.(map[string]any)
			if !ok {
				continue
			}
			msID, _ := ms["Id"].(string)
			msPath, _ := ms["Path"].(string)
			s.rememberAndPrewarmSource(ns, itemID, msID, msPath, mw)
			if isInf, _ := ms["IsInfiniteStream"].(bool); isInf {
				continue
			}
			lowP := strings.ToLower(msPath)
			isISO := mw.InfuseIsoFix && (strings.HasSuffix(lowP, ".iso") || strings.HasSuffix(lowP, ".iso.strm"))
			if mw.DisableTranscode {
				ms["SupportsTranscoding"] = false
				delete(ms, "TranscodingUrl")
				delete(ms, "TranscodingContainer")
				delete(ms, "TranscodingSubProtocol")
				delete(ms, "TrancodeLiveStartIndex")
			}
			if mw.ForceDirectPlay {
				ms["SupportsDirectPlay"] = true
				ms["SupportsDirectStream"] = true
				if itemID != "" && msID != "" {
					q := url.Values{}
					if origDirect, ok := ms["DirectStreamUrl"].(string); ok && origDirect != "" {
						if u, err := url.Parse(origDirect); err == nil {
							q = u.Query()
						}
					}
					if q.Get("api_key") == "" {
						if ak := queryParamFold(resp.Request.URL.Query(), "api_key"); ak != "" {
							q.Set("api_key", ak)
						}
					}
					if q.Get("X-Emby-Token") == "" {
						if tk := queryParamFold(resp.Request.URL.Query(), "X-Emby-Token"); tk != "" {
							q.Set("X-Emby-Token", tk)
						}
					}
					q.Set("MediaSourceId", msID)
					q.Set("Static", "true")
					streamName := "stream"
					if isISO {
						streamName = "stream.iso"
					}
					ms["DirectStreamUrl"] = fmt.Sprintf("%s/Videos/%s/%s?%s", embyPrefix, itemID, streamName, q.Encode())
				}
			}
			if isISO {
				ms["Container"] = "iso"
				ms["IsRemote"] = true
			}
			if mw.SubtitleTranscodeEnabled && mw.SubtitleRewritePlaybackInfo {
				s.rewriteSubtitleStreamsForASS(ms, mw, ns)
			}
		}
	}
	updated, _ := json.Marshal(payload)
	writeBody(resp, updated)
	return nil
}

func (s *Service) rewriteSubtitleStreamsForASS(ms map[string]any, mw store.MediaWarpSettings, ns string) {
	streams, ok := ms["MediaStreams"].([]any)
	if !ok {
		return
	}
	for _, st := range streams {
		m, ok := st.(map[string]any)
		if !ok {
			continue
		}
		t, _ := m["Type"].(string)
		isExt, _ := m["IsExternal"].(bool)
		deliveryMethod, _ := m["DeliveryMethod"].(string)
		delivery, _ := m["DeliveryUrl"].(string)
		if !strings.EqualFold(t, "Subtitle") || (!isExt && !strings.EqualFold(deliveryMethod, "External")) || delivery == "" {
			continue
		}
		codec := strings.ToLower(strings.TrimSpace(fmt.Sprint(m["Codec"])))
		u, err := url.Parse(delivery)
		if err != nil {
			continue
		}
		lowPath := strings.ToLower(u.Path)
		srcExt := ""
		switch {
		case mw.SubtitleSRT2ASS && (codec == "subrip" || codec == "srt") && strings.HasSuffix(lowPath, "/stream.srt"):
			srcExt = "srt"
		case mw.SubtitleVTT2ASS && (codec == "vtt" || codec == "webvtt") && strings.HasSuffix(lowPath, "/stream.vtt"):
			srcExt = "vtt"
		default:
			continue
		}
		origPath := u.Path
		newPath := u.Path[:len(u.Path)-len("."+srcExt)] + ".ass"
		s.rememberSubtitleOrigPath(ns+"|"+newPath, origPath)
		u.Path = newPath
		q := u.Query()
		q.Set(mwSrcExtQuery, srcExt)
		u.RawQuery = q.Encode()
		m["Codec"] = "ass"
		m["DeliveryUrl"] = u.String()
	}
}

func drainAndCloseBody(rc io.ReadCloser) {
	if rc == nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(rc, 64<<10))
	_ = rc.Close()
}
