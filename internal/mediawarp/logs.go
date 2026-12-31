package mediawarp

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

const (
	maxProxyLogs    = 500
	maxProxyDBLimit = 1000
)

// ProxyLogEntry captures one sanitized STRM 302 / playback reverse-proxy / cache event.
type ProxyLogEntry struct {
	ID         uint64 `json:"id"`
	Time       string `json:"time"`
	Timestamp  int64  `json:"ts,omitempty"`
	Level      string `json:"level"` // info | ok | warn | err
	Kind       string `json:"kind"`  // 302 | proxy | image | subtitle | blocked | system
	Instance   string `json:"instance"`
	Method     string `json:"method"`
	Path       string `json:"path"`
	Client     string `json:"client,omitempty"`
	Status     int    `json:"status"`
	Cache      string `json:"cache,omitempty"` // HIT | MISS | HIT-MEM | HIT-DISK | 302 | LOCAL | BYPASS | MISS+ASS
	DurationMs int64  `json:"durationMs"`
	Detail     string `json:"detail,omitempty"`
}

func (s *Service) RecordLog(entry ProxyLogEntry) {
	if s == nil {
		return
	}
	now := time.Now()
	if entry.Time == "" {
		entry.Time = now.Format("15:04:05")
	}
	if entry.Timestamp == 0 {
		entry.Timestamp = now.UnixMilli()
	}
	if entry.Level == "" {
		entry.Level = "info"
	}
	if entry.Kind == "" {
		entry.Kind = "proxy"
	}
	if entry.Instance == "" {
		entry.Instance = "STRM 代理"
	}
	entry.Path = sanitizeLogPath(entry.Path)
	if len(entry.Detail) > 512 {
		entry.Detail = entry.Detail[:512]
	}

	if s.db != nil {
		s.enqueueProxyLog(store.ProxyLogRecord{
			Timestamp:  entry.Timestamp,
			Time:       entry.Time,
			Level:      entry.Level,
			Kind:       entry.Kind,
			Instance:   entry.Instance,
			Method:     entry.Method,
			Path:       entry.Path,
			Client:     entry.Client,
			Status:     entry.Status,
			Cache:      entry.Cache,
			DurationMs: entry.DurationMs,
			Detail:     entry.Detail,
		})
	}

	s.logMu.Lock()
	s.logSeq++
	entry.ID = s.logSeq
	if len(s.logs) >= maxProxyLogs {
		copy(s.logs, s.logs[1:])
		s.logs[len(s.logs)-1] = entry
	} else {
		s.logs = append(s.logs, entry)
	}
	s.logMu.Unlock()
}

// ListLogs returns sanitized proxy logs newest-first, filtered by optional kind/level/query.
// Prefers SQLite persistence when DB is attached so logs survive container restarts.
func (s *Service) ListLogs(kind, level, query string, limit int) []ProxyLogEntry {
	if s == nil {
		return []ProxyLogEntry{}
	}
	if limit <= 0 {
		limit = 300
	}
	if limit > maxProxyDBLimit {
		limit = maxProxyDBLimit
	}
	if s.db != nil {
		s.flushLogs()
		if rows, err := s.db.ListProxyLogs(kind, level, query, limit); err == nil {
			out := make([]ProxyLogEntry, 0, len(rows))
			for _, r := range rows {
				out = append(out, ProxyLogEntry{
					ID:         uint64(r.ID),
					Time:       r.Time,
					Timestamp:  r.Timestamp,
					Level:      r.Level,
					Kind:       r.Kind,
					Instance:   r.Instance,
					Method:     r.Method,
					Path:       r.Path,
					Client:     r.Client,
					Status:     r.Status,
					Cache:      r.Cache,
					DurationMs: r.DurationMs,
					Detail:     r.Detail,
				})
			}
			return out
		}
	}
	if limit > maxProxyLogs {
		limit = maxProxyLogs
	}
	k := strings.ToLower(strings.TrimSpace(kind))
	lv := strings.ToLower(strings.TrimSpace(level))
	q := strings.ToLower(strings.TrimSpace(query))

	s.logMu.RLock()
	out := make([]ProxyLogEntry, 0, min(limit, len(s.logs)))
	for i := len(s.logs) - 1; i >= 0; i-- {
		e := s.logs[i]
		if k != "" && k != "all" {
			switch k {
			case "alert":
				if e.Kind != "blocked" && e.Kind != "system" {
					continue
				}
			case "302":
				if !strings.EqualFold(e.Kind, "302") && !strings.EqualFold(e.Cache, "302") {
					continue
				}
			default:
				if !strings.EqualFold(e.Kind, k) {
					continue
				}
			}
		}
		if lv != "" && lv != "all" && !strings.EqualFold(e.Level, lv) {
			continue
		}
		if q != "" {
			hay := strings.ToLower(e.Path + " " + e.Instance + " " + e.Client + " " + e.Detail + " " + e.Cache + " " + fmt.Sprint(e.Status))
			if !strings.Contains(hay, q) {
				continue
			}
		}
		out = append(out, e)
		if len(out) >= limit {
			break
		}
	}
	s.logMu.RUnlock()
	return out
}

func (s *Service) ClearLogs() {
	if s == nil {
		return
	}
	if s.db != nil {
		s.flushLogs()
		_ = s.db.ClearProxyLogs()
	}
	s.logMu.Lock()
	s.logs = nil
	s.logMu.Unlock()
}

func (s *Service) initLogChLocked() {
	if s.logCh == nil {
		s.logCh = make(chan store.ProxyLogRecord, 1024)
	}
	if s.logFlushCh == nil {
		s.logFlushCh = make(chan chan struct{}, 4)
	}
	if s.logStopCh == nil {
		s.logStopCh = make(chan struct{})
	}
}

func (s *Service) enqueueProxyLog(rec store.ProxyLogRecord) {
	s.logWorkerMu.Lock()
	s.initLogChLocked()
	ch := s.logCh
	if !s.logWorkerRunning {
		done := make(chan struct{})
		stopCh := s.logStopCh
		s.logWorkerRunning = true
		s.logWorkerDone = done
		go s.runLogWriter(done, stopCh)
	}
	select {
	case ch <- rec:
	default:
		// Drop log entry when queue is saturated rather than blocking hot playback/302 paths.
	}
	s.logWorkerMu.Unlock()
}

func (s *Service) shutdownLogWriter(ctx context.Context) {
	if s == nil || s.db == nil {
		return
	}
	s.logWorkerMu.Lock()
	if !s.logWorkerRunning {
		s.logWorkerMu.Unlock()
		s.flushLogs()
		return
	}
	stopCh := s.logStopCh
	done := s.logWorkerDone
	if stopCh != nil {
		close(stopCh)
		s.logStopCh = nil
	}
	s.logWorkerMu.Unlock()

	if ctx == nil {
		<-done
		return
	}
	select {
	case <-done:
	case <-ctx.Done():
	}
}

func (s *Service) flushLogs() {
	if s == nil || s.db == nil {
		return
	}
	s.logWorkerMu.Lock()
	if !s.logWorkerRunning {
		// Drain any leftover queued entries synchronously without starting a new worker.
		var batch []store.ProxyLogRecord
		if s.logCh != nil {
			for {
				select {
				case r := <-s.logCh:
					batch = append(batch, r)
				default:
					goto drained
				}
			}
		}
	drained:
		s.logWorkerMu.Unlock()
		if len(batch) > 0 {
			_ = s.db.AppendProxyLogsBatch(batch)
		}
		return
	}
	flushCh := s.logFlushCh
	done := s.logWorkerDone
	s.logWorkerMu.Unlock()

	ack := make(chan struct{})
	select {
	case flushCh <- ack:
		select {
		case <-ack:
		case <-done:
		}
	case <-done:
	}
}

func (s *Service) runLogWriter(done chan struct{}, stopCh chan struct{}) {
	const (
		maxBatch     = 50
		flushDelay   = 200 * time.Millisecond
		idleExitWait = 30 * time.Second
	)
	batch := make([]store.ProxyLogRecord, 0, maxBatch)
	flush := func() {
		if len(batch) == 0 {
			return
		}
		_ = s.db.AppendProxyLogsBatch(batch)
		batch = batch[:0]
	}
	drainQueued := func() {
		for {
			select {
			case r := <-s.logCh:
				batch = append(batch, r)
				if len(batch) >= maxBatch {
					flush()
				}
			default:
				return
			}
		}
	}
	drainFlushQueue := func() {
		for {
			select {
			case ack := <-s.logFlushCh:
				drainQueued()
				flush()
				close(ack)
			default:
				return
			}
		}
	}
	finishAndExit := func() bool {
		// Converge outside logWorkerMu so SQLite I/O never blocks enqueueProxyLog on the playback hot path.
		for {
			drainQueued()
			flush()
			drainFlushQueue()
			s.logWorkerMu.Lock()
			if len(s.logCh) == 0 && len(s.logFlushCh) == 0 {
				s.logWorkerRunning = false
				close(done)
				s.logWorkerMu.Unlock()
				return true
			}
			s.logWorkerMu.Unlock()
		}
	}
	defer func() {
		if r := recover(); r != nil {
			_ = finishAndExit()
			panic(r)
		}
	}()

	flushTimer := time.NewTimer(flushDelay)
	if !flushTimer.Stop() {
		<-flushTimer.C
	}
	defer flushTimer.Stop()
	flushPending := false

	idleTimer := time.NewTimer(idleExitWait)
	defer idleTimer.Stop()
	resetIdle := func() {
		if !idleTimer.Stop() {
			select {
			case <-idleTimer.C:
			default:
			}
		}
		idleTimer.Reset(idleExitWait)
	}

	for {
		select {
		case <-stopCh:
			_ = finishAndExit()
			return
		case r := <-s.logCh:
			resetIdle()
			batch = append(batch, r)
			if len(batch) >= maxBatch {
				flush()
				if flushPending {
					if !flushTimer.Stop() {
						select {
						case <-flushTimer.C:
						default:
						}
					}
					flushPending = false
				}
			} else if !flushPending {
				flushTimer.Reset(flushDelay)
				flushPending = true
			}
		case ack := <-s.logFlushCh:
			resetIdle()
			drainQueued()
			flush()
			if flushPending {
				if !flushTimer.Stop() {
					select {
					case <-flushTimer.C:
					default:
					}
				}
				flushPending = false
			}
			close(ack)
		case <-flushTimer.C:
			flushPending = false
			flush()
		case <-idleTimer.C:
			drainQueued()
			flush()
			s.logWorkerMu.Lock()
			idleEmpty := len(s.logCh) == 0 && len(s.logFlushCh) == 0
			s.logWorkerMu.Unlock()
			if idleEmpty {
				_ = finishAndExit()
				return
			}
			resetIdle()
		}
	}
}

var sensitiveLogQueryKeys = map[string]bool{
	"api_key":       true,
	"x-emby-token":  true,
	"x-plex-token":  true,
	"token":         true,
	"access_token":  true,
	"authorization": true,
	"sig":           true,
	"exp":           true,
	"password":      true,
	"passcode":      true,
	"media_source":  false,
	"_mw_src_ext":   false,
}

func sanitizeLogPath(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	pathPart := s
	queryPart := ""
	if idx := strings.IndexByte(s, '?'); idx >= 0 {
		pathPart = s[:idx]
		queryPart = s[idx+1:]
	}
	// Redact /play/s/<exp>/<sig>/... signed segments.
	if strings.HasPrefix(pathPart, "/play/s/") {
		segs := strings.SplitN(strings.TrimPrefix(pathPart, "/play/s/"), "/", 4)
		if len(segs) >= 4 {
			pathPart = "/play/s/<exp>/<sig>/" + segs[2] + "/" + segs[3]
		} else {
			pathPart = "/play/s/<redacted>"
		}
	}
	pathPart = mediaWarpUserInfoRe.ReplaceAllString(pathPart, "://<redacted>@")
	if queryPart != "" {
		if q, err := url.ParseQuery(queryPart); err == nil {
			redacted := make([]string, 0, len(q))
			for key := range q {
				if sensitiveLogQueryKeys[strings.ToLower(key)] {
					redacted = append(redacted, key+"=***")
				} else {
					val := q.Get(key)
					if len(val) > 64 {
						val = val[:64] + "..."
					}
					redacted = append(redacted, key+"="+val)
				}
			}
			if len(redacted) > 0 {
				pathPart += "?" + strings.Join(redacted, "&")
			}
		} else {
			pathPart += "?<redacted>"
		}
	}
	if len(pathPart) > 512 {
		pathPart = pathPart[:512] + "..."
	}
	return pathPart
}

func summarizeClientUA(ua string) string {
	t := strings.TrimSpace(ua)
	if t == "" {
		return ""
	}
	low := strings.ToLower(t)
	known := []struct {
		match string
		label string
	}{
		{"infuse", "Infuse"},
		{"vidhub", "VidHub"},
		{"senplayer", "SenPlayer"},
		{"fileball", "Fileball"},
		{"potplayer", "PotPlayer"},
		{"mpv", "mpv"},
		{"vlc", "VLC"},
		{"iina", "IINA"},
		{"kodi", "Kodi"},
		{"emby", "Emby"},
		{"jellyfin", "Jellyfin"},
		{"plex", "Plex"},
		{"curl/", "curl"},
		{"mozilla/", "Browser"},
	}
	for _, k := range known {
		if strings.Contains(low, k.match) {
			return k.label
		}
	}
	if sp := strings.IndexByte(t, ' '); sp > 0 {
		t = t[:sp]
	}
	if len(t) > 24 {
		t = t[:24]
	}
	return t
}

func isStaticProxyAsset(reqPath string) bool {
	ext := strings.ToLower(path.Ext(reqPath))
	switch ext {
	case ".css", ".js", ".mjs", ".map", ".woff", ".woff2", ".ttf", ".otf", ".eot", ".ico", ".svg", ".png", ".jpg", ".jpeg", ".webp", ".gif", ".avif":
		return true
	default:
		return false
	}
}

type statusCaptureResponseWriter struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (w *statusCaptureResponseWriter) WriteHeader(code int) {
	if !w.wrote {
		w.status = code
		w.wrote = true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusCaptureResponseWriter) Write(p []byte) (int, error) {
	if !w.wrote {
		w.status = http.StatusOK
		w.wrote = true
	}
	return w.ResponseWriter.Write(p)
}

func (w *statusCaptureResponseWriter) StatusCode() int {
	if w.status == 0 {
		return http.StatusOK
	}
	return w.status
}

func (w *statusCaptureResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (w *statusCaptureResponseWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *statusCaptureResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, fmt.Errorf("upstream response writer does not support hijacking")
	}
	return h.Hijack()
}

type proxyLogFlag struct {
	logged bool
}

type proxyLogFlagKey struct{}
