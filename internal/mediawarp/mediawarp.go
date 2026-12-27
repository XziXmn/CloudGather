package mediawarp

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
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

// Stats captures live 302 gateway and MediaWarp reverse proxy metrics.
type Stats struct {
	TotalRequests    int64  `json:"totalRequests"`
	CacheHits        int64  `json:"cacheHits"`
	CacheMisses      int64  `json:"cacheMisses"`
	CacheHitRate     string `json:"cacheHitRate"`
	Redirected302    int64  `json:"redirected302"`
	BlockedClients   int64  `json:"blockedClients"`
	ProxyRunning     bool   `json:"proxyRunning"`
	ProxyListenAddr  string `json:"proxyListenAddr"`
	ProxyUpstream    string `json:"proxyUpstream"`
	SavedAPICalls    int64  `json:"savedApiCalls"`
}

// Service unifies the 302 direct-link gateway and the full MediaWarp reverse proxy.
type Service struct {
	db      *store.DB
	sf      singleflight.Group
	cacheMu sync.RWMutex
	cache   map[string]cacheItem

	msMu    sync.RWMutex
	msPaths map[string]string // itemID|sourceID or sourceID -> MediaSource.Path

	totalReqs     atomic.Int64
	cacheHits     atomic.Int64
	cacheMisses   atomic.Int64
	redirected302 atomic.Int64
	blocked       atomic.Int64

	proxyMu     sync.Mutex
	proxyServer *http.Server
	proxyAddr   string
}

func NewService(db *store.DB) *Service {
	return &Service{
		db:      db,
		cache:   make(map[string]cacheItem),
		msPaths: make(map[string]string),
	}
}

func (s *Service) rememberMediaSource(sourceID, mediaPath string) {
	if sourceID == "" || mediaPath == "" {
		return
	}
	s.msMu.Lock()
	if len(s.msPaths) > 4096 {
		s.msPaths = make(map[string]string)
	}
	s.msPaths[sourceID] = mediaPath
	s.msMu.Unlock()
}

func (s *Service) lookupMediaSource(keys ...string) string {
	s.msMu.RLock()
	defer s.msMu.RUnlock()
	for _, k := range keys {
		if k != "" {
			if p, ok := s.msPaths[k]; ok {
				return p
			}
		}
	}
	return ""
}

func (s *Service) Stats() Stats {
	s.proxyMu.Lock()
	running := s.proxyServer != nil
	addr := s.proxyAddr
	s.proxyMu.Unlock()
	mw, _ := s.db.GetMediaWarpSettings()

	hits := s.cacheHits.Load()
	misses := s.cacheMisses.Load()
	rate := "0.0%"
	if hits+misses > 0 {
		rate = fmt.Sprintf("%.1f%%", float64(hits)*100/float64(hits+misses))
	}
	return Stats{
		TotalRequests:   s.totalReqs.Load(),
		CacheHits:       hits,
		CacheMisses:     misses,
		CacheHitRate:    rate,
		Redirected302:   s.redirected302.Load(),
		BlockedClients:  s.blocked.Load(),
		ProxyRunning:    running,
		ProxyListenAddr: addr,
		ProxyUpstream:   mw.ProxyUpstream,
		SavedAPICalls:   hits,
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
	route := "/play/id/123_89421740"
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

func (s *Service) verifySignature(r *http.Request, mw store.MediaWarpSettings, route string) bool {
	if !mw.SignEnabled {
		return true
	}
	if mw.LanBypass && isPrivateIP(r.RemoteAddr) {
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

// HandlePlay serves /play/id/{storageID}/{fileID} and /play/path/{storageID}/{rel...}.
func (s *Service) HandlePlay(w http.ResponseWriter, r *http.Request) {
	s.totalReqs.Add(1)
	mw, _ := s.db.GetMediaWarpSettings()
	if !mw.Enabled {
		http.Error(w, "302 direct-link gateway disabled", http.StatusServiceUnavailable)
		return
	}
	if !s.verifySignature(r, mw, r.URL.Path) {
		http.Error(w, "invalid or expired play signature", http.StatusForbidden)
		return
	}

	var storageID, relPath, fileID string
	switch {
	case strings.HasPrefix(r.URL.Path, "/play/id/"):
		rest := strings.TrimPrefix(r.URL.Path, "/play/id/")
		parts := strings.SplitN(rest, "/", 2)
		if len(parts) < 2 {
			http.Error(w, "invalid play/id path", http.StatusBadRequest)
			return
		}
		storageID, fileID = parts[0], parts[1]
	case strings.HasPrefix(r.URL.Path, "/play/path/"):
		rest := strings.TrimPrefix(r.URL.Path, "/play/path/")
		parts := strings.SplitN(rest, "/", 2)
		if len(parts) < 2 {
			http.Error(w, "invalid play/path path", http.StatusBadRequest)
			return
		}
		storageID, relPath = parts[0], "/"+parts[1]
	default:
		http.NotFound(w, r)
		return
	}

	target, driverType, rootPath, err := s.resolveCachedURLWithMeta(r.Context(), storageID, relPath, fileID)
	if err != nil {
		http.Error(w, "resolve failed: "+err.Error(), http.StatusBadGateway)
		return
	}
	if strings.HasPrefix(target, "file://") {
		if driverType != "local" {
			http.Error(w, "remote driver returned disallowed local file scheme", http.StatusBadGateway)
			return
		}
		lp := strings.TrimPrefix(target, "file://")
		safe, err := storage.SafeJoin(rootPath, strings.TrimPrefix(lp, rootPath))
		if err != nil {
			http.Error(w, "invalid local play target", http.StatusForbidden)
			return
		}
		http.ServeFile(w, r, safe)
		return
	}
	if !strings.HasPrefix(target, "http://") && !strings.HasPrefix(target, "https://") {
		http.Error(w, "unsupported redirect scheme", http.StatusBadGateway)
		return
	}
	s.redirected302.Add(1)
	http.Redirect(w, r, target, http.StatusFound)
}

// InvalidateStorage clears cached direct links belonging to a storage ID.
func (s *Service) InvalidateStorage(storageID string) {
	prefix := storageID + "|"
	s.cacheMu.Lock()
	for k := range s.cache {
		if strings.HasPrefix(k, prefix) {
			delete(s.cache, k)
		}
	}
	s.cacheMu.Unlock()
}

func (s *Service) resolveCachedURLWithMeta(ctx context.Context, storageID, relPath, fileID string) (string, string, string, error) {
	st, err := s.db.GetStorage(storageID, false)
	if err != nil {
		return "", "", "", err
	}
	u, err := s.resolveCachedURL(ctx, storageID, relPath, fileID)
	return u, st.DriverType, st.Config.RootPath, err
}

func (s *Service) resolveCachedURL(ctx context.Context, storageID, relPath, fileID string) (string, error) {
	key := storageID + "|" + fileID + "|" + relPath
	s.cacheMu.RLock()
	if item, ok := s.cache[key]; ok && time.Now().Before(item.expiresAt) {
		s.cacheMu.RUnlock()
		s.cacheHits.Add(1)
		return item.url, nil
	}
	s.cacheMu.RUnlock()

	val, err, shared := s.sf.Do(key, func() (any, error) {
		bgCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		st, err := s.db.GetStorage(storageID, true)
		if err != nil {
			return "", err
		}
		drv, err := storage.OpenDriver(st)
		if err != nil {
			return "", err
		}
		directURL, ttl, err := drv.ResolveDirectURL(bgCtx, relPath, fileID)
		if err != nil {
			return "", err
		}
		cacheTTL := time.Duration(float64(ttl) * 0.7)
		if cacheTTL <= 0 {
			cacheTTL = 3 * time.Minute
		}
		if cacheTTL > 15*time.Minute {
			cacheTTL = 15 * time.Minute
		}
		s.cacheMu.Lock()
		if len(s.cache) > 4096 {
			now := time.Now()
			for k, v := range s.cache {
				if now.After(v.expiresAt) {
					delete(s.cache, k)
				}
			}
		}
		s.cache[key] = cacheItem{url: directURL, expiresAt: time.Now().Add(cacheTTL)}
		s.cacheMu.Unlock()
		return directURL, nil
	})
	if err != nil {
		return "", err
	}
	if shared {
		s.cacheHits.Add(1)
	} else {
		s.cacheMisses.Add(1)
	}
	return val.(string), nil
}

/* ---------------- MediaWarp Reverse Proxy ---------------- */

// SyncProxy starts, stops, or restarts the MediaWarp reverse proxy to match settings.
func (s *Service) SyncProxy() error {
	mw, err := s.db.GetMediaWarpSettings()
	if err != nil {
		return err
	}
	if !mw.ProxyEnabled {
		s.StopProxy()
		return nil
	}
	return s.StartProxy(mw)
}

func (s *Service) StartProxy(mw store.MediaWarpSettings) error {
	s.proxyMu.Lock()
	defer s.proxyMu.Unlock()
	if s.proxyServer != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = s.proxyServer.Shutdown(ctx)
		cancel()
		s.proxyServer = nil
		s.proxyAddr = ""
	}
	target, err := url.Parse(mw.ProxyUpstream)
	if err != nil || (target.Scheme != "http" && target.Scheme != "https") || target.Host == "" {
		return fmt.Errorf("无效的上游影院地址: %s", mw.ProxyUpstream)
	}
	addr := fmt.Sprintf("127.0.0.1:%d", mw.ProxyPort)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("监听端口 %s 失败: %w", addr, err)
	}
	srv := &http.Server{Handler: s.NewProxyHandler(target, mw)}
	s.proxyServer = srv
	s.proxyAddr = ln.Addr().String()
	go func() { _ = srv.Serve(ln) }()
	return nil
}

func (s *Service) StopProxy() {
	s.proxyMu.Lock()
	srv := s.proxyServer
	s.proxyServer = nil
	s.proxyAddr = ""
	s.proxyMu.Unlock()
	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}
}

// ClientAllowed evaluates MediaWarp's whitelist/blacklist client filter.
func ClientAllowed(ua, clientHeader, mode string, list []string) bool {
	if mode == "" || mode == "off" || len(list) == 0 {
		return true
	}
	hay := strings.ToLower(ua + " " + clientHeader)
	matched := false
	for _, pat := range list {
		t := strings.ToLower(strings.TrimSpace(pat))
		if t != "" && strings.Contains(hay, t) {
			matched = true
			break
		}
	}
	if mode == "whitelist" {
		return matched
	}
	return !matched
}

// NewProxyHandler returns the full MediaWarp HTTP handler (testable with httptest).
func (s *Service) NewProxyHandler(target *url.URL, mw store.MediaWarpSettings) http.Handler {
	rp := httputil.NewSingleHostReverseProxy(target)
	rp.ModifyResponse = func(resp *http.Response) error {
		ct := strings.ToLower(resp.Header.Get("Content-Type"))
		// 1. Rewrite PlaybackInfo JSON (all media versions) & populate 302 path cache
		if strings.Contains(ct, "application/json") && strings.Contains(strings.ToLower(resp.Request.URL.Path), "playbackinfo") {
			return s.rewritePlaybackInfo(resp, mw)
		}
		// 2. Inject Web enhancement CSS/JS modules into HTML UI responses
		if mw.WebEnhanceEnabled && strings.Contains(ct, "text/html") {
			return injectWebEnhancements(resp, mw)
		}
		return nil
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.totalReqs.Add(1)
		if !ClientAllowed(r.UserAgent(), r.Header.Get("X-Emby-Client"), mw.ClientFilterMode, mw.ClientFilterList) {
			s.blocked.Add(1)
			http.Error(w, "client blocked by MediaWarp policy", http.StatusForbidden)
			return
		}
		// 302 hijack for Emby/Jellyfin/fnOS stream endpoints; real local files pass through untouched (SmartStrm v0.5.3).
		lowPath := strings.ToLower(r.URL.Path)
		isStreamReq := (strings.Contains(lowPath, "/videos/") && (strings.Contains(lowPath, "/stream") || strings.Contains(lowPath, "/original"))) ||
			(strings.Contains(lowPath, "/items/") && strings.Contains(lowPath, "/download"))
		if isStreamReq {
			candidate := r.URL.Query().Get("mediaPath")
			if candidate == "" {
				msID := r.URL.Query().Get("MediaSourceId")
				itemID := extractVideoItemID(r.URL.Path)
				candidate = s.lookupMediaSource(itemID+"|"+msID, msID, itemID)
			}
			if candidate != "" && !strings.Contains(candidate, "..") {
				if u, ok := s.resolveStreamRedirect(r.Context(), candidate, mw); ok {
					s.redirected302.Add(1)
					http.Redirect(w, r, u, http.StatusFound)
					return
				}
			}
		}
		r.Host = target.Host
		rp.ServeHTTP(w, r)
	})
}

func extractVideoItemID(urlPath string) string {
	low := strings.ToLower(urlPath)
	for _, marker := range []string{"/videos/", "/items/"} {
		if idx := strings.Index(low, marker); idx >= 0 {
			rest := urlPath[idx+len(marker):]
			if slash := strings.Index(rest, "/"); slash > 0 {
				return rest[:slash]
			}
		}
	}
	return ""
}

// resolveStreamRedirect turns a .strm path (or mapped cloud path) into a final 302 URL.
// Returns ("", false) for normal local media files so they proxy through untouched.
func (s *Service) resolveStreamRedirect(ctx context.Context, mediaPath string, mw store.MediaWarpSettings) (string, bool) {
	if strings.HasSuffix(strings.ToLower(mediaPath), ".strm") {
		if raw, err := os.ReadFile(mediaPath); err == nil {
			line := strings.TrimSpace(string(raw))
			if strings.HasPrefix(line, "http://") || strings.HasPrefix(line, "https://") {
				// If it points to our own /play/ gateway, resolve directly to avoid extra hop.
				if u, err := url.Parse(line); err == nil && (strings.HasPrefix(u.Path, "/play/id/") || strings.HasPrefix(u.Path, "/play/path/")) {
					if strings.HasPrefix(u.Path, "/play/id/") {
						parts := strings.SplitN(strings.TrimPrefix(u.Path, "/play/id/"), "/", 2)
						if len(parts) == 2 {
							if target, err := s.resolveCachedURL(ctx, parts[0], "", parts[1]); err == nil && (strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://")) {
								return target, true
							}
						}
					} else {
						parts := strings.SplitN(strings.TrimPrefix(u.Path, "/play/path/"), "/", 2)
						if len(parts) == 2 {
							if target, err := s.resolveCachedURL(ctx, parts[0], "/"+parts[1], ""); err == nil && (strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://")) {
								return target, true
							}
						}
					}
				}
				return line, true
			}
		}
	}
	// Try configured PathMappings for cloud-mapped paths.
	for _, m := range mw.PathMappings {
		if m.ServerPrefix != "" && strings.HasPrefix(mediaPath, m.ServerPrefix) {
			rel := m.StoragePrefix + strings.TrimPrefix(mediaPath, m.ServerPrefix)
			if u, err := s.resolveCachedURL(ctx, m.StorageID, rel, ""); err == nil && (strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://")) {
				return u, true
			}
		}
	}
	return "", false
}

func readBody(resp *http.Response) ([]byte, bool, error) {
	enc := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding")))
	if enc != "" && enc != "gzip" && enc != "identity" {
		// Leave unsupported encodings (br/zstd/deflate) untouched.
		return nil, false, nil
	}
	defer resp.Body.Close()
	var reader io.Reader = resp.Body
	if enc == "gzip" {
		gr, err := gzip.NewReader(resp.Body)
		if err != nil {
			return nil, false, err
		}
		defer gr.Close()
		reader = gr
	}
	const maxBuf = 8 << 20
	b, err := io.ReadAll(io.LimitReader(reader, maxBuf+1))
	if err != nil || len(b) > maxBuf {
		return nil, false, fmt.Errorf("response body too large or unreadable")
	}
	return b, true, nil
}

func writeBody(resp *http.Response, body []byte) {
	resp.Header.Del("Content-Encoding")
	resp.Header.Del("ETag")
	resp.Header.Set("Content-Length", strconv.Itoa(len(body)))
	resp.ContentLength = int64(len(body))
	resp.Body = io.NopCloser(bytes.NewReader(body))
}

func (s *Service) rewritePlaybackInfo(resp *http.Response, mw store.MediaWarpSettings) error {
	raw, modifiable, err := readBody(resp)
	if err != nil || !modifiable {
		return nil
	}
	var payload map[string]any
	if json.Unmarshal(raw, &payload) != nil {
		writeBody(resp, raw)
		return nil
	}
	itemID := extractVideoItemID(resp.Request.URL.Path)
	if sources, ok := payload["MediaSources"].([]any); ok {
		for _, item := range sources {
			ms, ok := item.(map[string]any)
			if !ok {
				continue
			}
			msID, _ := ms["Id"].(string)
			msPath, _ := ms["Path"].(string)
			if msPath != "" {
				if itemID != "" && msID != "" {
					s.rememberMediaSource(itemID+"|"+msID, msPath)
				}
				if msID != "" {
					s.rememberMediaSource(msID, msPath)
				}
				if itemID != "" {
					s.rememberMediaSource(itemID, msPath)
				}
				// Async prewarm caches direct URL WITHOUT sending playback progress (SmartStrm v0.4.9).
				if mw.Prewarm && strings.HasSuffix(strings.ToLower(msPath), ".strm") {
					go func(mp string) {
						bgCtx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
						defer cancel()
						_, _ = s.resolveStreamRedirect(bgCtx, mp, mw)
					}(msPath)
				}
			}
			if mw.DisableTranscode {
				ms["SupportsTranscoding"] = false
			}
			if mw.ForceDirectPlay {
				ms["SupportsDirectPlay"] = true
				ms["SupportsDirectStream"] = true
			}
			if mw.InfuseIsoFix {
				lowP := strings.ToLower(msPath)
				if strings.HasSuffix(lowP, ".iso") || strings.HasSuffix(lowP, ".iso.strm") {
					ms["Container"] = "iso"
					ms["IsRemote"] = true
				}
			}
		}
	}
	updated, _ := json.Marshal(payload)
	writeBody(resp, updated)
	return nil
}

func injectWebEnhancements(resp *http.Response, mw store.MediaWarpSettings) error {
	raw, modifiable, err := readBody(resp)
	if err != nil || !modifiable {
		return nil
	}
	safeDanmaku := ""
	if strings.HasPrefix(mw.DanmakuURL, "http://") || strings.HasPrefix(mw.DanmakuURL, "https://") {
		safeDanmaku = mw.DanmakuURL
	}
	var buf strings.Builder
	buf.WriteString("\n<!-- Cirro MediaWarp Enhancements -->\n")
	if mw.BeautifyCSS || mw.HideTips {
		buf.WriteString("<style>")
		if mw.HideTips {
			buf.WriteString(".trialBanner,.premiereBtn,.emby-premiere-banner{display:none!important;}")
		}
		if mw.BeautifyCSS {
			buf.WriteString(":root{--theme-primary-color:#55B7F5;}")
		}
		buf.WriteString("</style>\n")
	}
	if mw.ExtPlayerScript || mw.ActorPlus || mw.FanartShow || (mw.DanmakuEnabled && safeDanmaku != "") {
		buf.WriteString("<script>window.__CIRRO_MEDIAWARP__=")
		meta, _ := json.Marshal(map[string]any{
			"extPlayer":  mw.ExtPlayerScript,
			"actorPlus":  mw.ActorPlus,
			"fanart":     mw.FanartShow,
			"danmaku":    mw.DanmakuEnabled && safeDanmaku != "",
			"danmakuUrl": safeDanmaku,
		})
		buf.Write(meta)
		buf.WriteString(";</script>\n")
	}
	html := string(raw)
	if idx := strings.LastIndex(strings.ToLower(html), "</head>"); idx >= 0 {
		html = html[:idx] + buf.String() + html[idx:]
	} else {
		html += buf.String()
	}
	writeBody(resp, []byte(html))
	return nil
}
