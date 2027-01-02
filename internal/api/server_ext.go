package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/bus"
	"github.com/XziXmn/CloudGather/v2/internal/engine"
	"github.com/XziXmn/CloudGather/v2/internal/mcp"
	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

const sessionCookieName = "cirro_session"

func (s *Server) createSession() string {
	b := make([]byte, 24)
	_, _ = randRead(b)
	sid := hexEncode(b)
	now := time.Now()
	s.sessMu.Lock()
	for k, exp := range s.sessions {
		if now.After(exp) {
			delete(s.sessions, k)
		}
	}
	if len(s.sessions) >= 256 {
		// Evict earliest expiring session to keep memory bounded.
		var oldestKey string
		var oldestExp time.Time
		for k, exp := range s.sessions {
			if oldestKey == "" || exp.Before(oldestExp) {
				oldestKey, oldestExp = k, exp
			}
		}
		if oldestKey != "" {
			delete(s.sessions, oldestKey)
		}
	}
	s.sessions[sid] = now.Add(7 * 24 * time.Hour)
	s.sessMu.Unlock()
	return sid
}

func (s *Server) clearSessions() {
	s.sessMu.Lock()
	s.sessions = make(map[string]time.Time)
	s.sessMu.Unlock()
	s.kickSSEAll()
}

func extractSessionID(r *http.Request) string {
	if r == nil {
		return ""
	}
	if c, err := r.Cookie(sessionCookieName); err == nil && c.Value != "" {
		return c.Value
	}
	if auth := strings.TrimSpace(r.Header.Get("Authorization")); len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	return ""
}

func (s *Server) validSession(r *http.Request) bool {
	sid := extractSessionID(r)
	if sid == "" {
		return false
	}
	s.sessMu.Lock()
	exp, ok := s.sessions[sid]
	if ok && time.Now().After(exp) {
		delete(s.sessions, sid)
		ok = false
	}
	s.sessMu.Unlock()
	return ok
}

func (s *Server) withAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if s.restoring.Load() && (strings.HasPrefix(p, "/api/v2/") || strings.HasPrefix(p, "/webhook/") || p == "/mcp") {
			isWriteMethod := r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions
			isWriteSideEffectGET := p == "/api/v2/backups/verify" || p == "/api/v2/mediawarp" || p == "/api/v2/bootstrap"
			if isWriteMethod || isWriteSideEffectGET || p == "/mcp" || p == "/api/v2/subscriptions/ingest/tg" || strings.HasPrefix(p, "/api/v2/webhook") || strings.HasPrefix(p, "/webhook/") {
				writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "系统正在恢复备份快照，请稍后重试"})
				return
			}
		}
		isPublicSkillGET := (r.Method == http.MethodGet || r.Method == http.MethodHead) &&
			(p == "/api/v2/mcp/skill" || strings.HasPrefix(p, "/api/v2/mcp/skill/"))
		if !strings.HasPrefix(p, "/api/v2/") || strings.HasPrefix(p, "/api/v2/auth/") || p == "/api/v2/health" || p == "/api/v2/subscriptions/ingest/tg" || isPublicSkillGET {
			next.ServeHTTP(w, r)
			return
		}
		sys, err := s.DB.GetSystemSettings()
		if err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "读取安全配置失败，请稍后重试"})
			return
		}
		if !sys.AuthEnabled || sys.AdminPassword == "" {
			next.ServeHTTP(w, r)
			return
		}
		if s.validSession(r) {
			next.ServeHTTP(w, r)
			return
		}
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "请先登录管理端", "authRequired": true})
	})
}

func isTrustedProxyIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	trustedRaw := strings.TrimSpace(os.Getenv("CIRRO_TRUSTED_PROXIES"))
	if trustedRaw == "" {
		return false
	}
	for _, tok := range strings.Split(trustedRaw, ",") {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		if _, ipNet, err := net.ParseCIDR(tok); err == nil && ipNet.Contains(ip) {
			return true
		}
		if tip := net.ParseIP(tok); tip != nil && tip.Equal(ip) {
			return true
		}
	}
	return false
}

func isTrustedProxyRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	remoteHost := r.RemoteAddr
	if host, _, err := net.SplitHostPort(remoteHost); err == nil && host != "" {
		remoteHost = host
	}
	return isTrustedProxyIP(net.ParseIP(strings.Trim(remoteHost, "[]")))
}

func isRequestHTTPS(r *http.Request) bool {
	if r == nil {
		return false
	}
	if r.TLS != nil {
		return true
	}
	if !isTrustedProxyRequest(r) {
		return false
	}
	xfp := strings.TrimSpace(r.Header.Get("X-Forwarded-Proto"))
	if xfp == "" {
		return false
	}
	parts := strings.Split(xfp, ",")
	for i := len(parts) - 1; i >= 0; i-- {
		if tok := strings.TrimSpace(parts[i]); tok != "" {
			return strings.EqualFold(tok, "https")
		}
	}
	return false
}

func normalizeRateLimitIP(raw string) string {
	trimmed := strings.Trim(strings.TrimSpace(raw), "[]")
	if trimmed == "" {
		return ""
	}
	addr, err := netip.ParseAddr(trimmed)
	if err != nil {
		return trimmed
	}
	addr = addr.Unmap()
	if addr.Is6() {
		return netip.PrefixFrom(addr, 64).Masked().String()
	}
	return addr.String()
}

func resolveLoginClientIP(r *http.Request) string {
	remoteHost := r.RemoteAddr
	if host, _, err := net.SplitHostPort(remoteHost); err == nil && host != "" {
		remoteHost = host
	}
	if !isTrustedProxyRequest(r) {
		return normalizeRateLimitIP(remoteHost)
	}
	xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For"))
	if xff == "" {
		return normalizeRateLimitIP(remoteHost)
	}
	parts := strings.Split(xff, ",")
	for i := len(parts) - 1; i >= 0; i-- {
		cand := strings.Trim(strings.TrimSpace(parts[i]), "[]")
		if cand == "" {
			continue
		}
		ip := net.ParseIP(cand)
		if ip == nil {
			// Malformed entry injected from the right-most untrusted edge -> fall back safely.
			return normalizeRateLimitIP(remoteHost)
		}
		if isTrustedProxyIP(ip) {
			continue
		}
		return normalizeRateLimitIP(cand)
	}
	return normalizeRateLimitIP(remoteHost)
}

func (s *Server) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var in struct {
		Password string `json:"password"`
	}
	if err := readJSON(r, &in); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "请求体超过 4MB 上限"})
			return
		}
		writeJSON(w, 400, map[string]string{"error": "无效请求"})
		return
	}
	sys, err := s.DB.GetSystemSettings()
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "读取安全配置失败"})
		return
	}
	if !sys.AuthEnabled || sys.AdminPassword == "" {
		writeJSON(w, 200, map[string]any{"ok": true, "authRequired": false})
		return
	}
	if len(in.Password) > 256 {
		writeJSON(w, 400, map[string]string{"error": "密码长度超出限制"})
		return
	}
	clientIP := resolveLoginClientIP(r)
	now := time.Now()
	s.loginMu.Lock()
	if st, ok := s.loginFails[clientIP]; ok {
		if now.Before(st.lockedUntil) {
			s.loginMu.Unlock()
			writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "尝试次数过多，请 5 分钟后再试"})
			return
		}
		if st.inflight == 0 && !st.lastFailAt.IsZero() && now.Sub(st.lastFailAt) > 15*time.Minute {
			delete(s.loginFails, clientIP)
		}
	}
	if len(s.loginFails) >= 4096 {
		var oldestIP string
		var oldestAt time.Time
		for ip, fst := range s.loginFails {
			if fst.inflight > 0 || now.Before(fst.lockedUntil) {
				continue
			}
			if !fst.lastFailAt.IsZero() && now.Sub(fst.lastFailAt) > 15*time.Minute {
				delete(s.loginFails, ip)
				continue
			}
			if oldestIP == "" || fst.lastFailAt.Before(oldestAt) {
				oldestIP = ip
				oldestAt = fst.lastFailAt
			}
		}
		if len(s.loginFails) >= 4096 && oldestIP != "" {
			delete(s.loginFails, oldestIP)
		}
		// Hard cap: if all 4096 slots are locked/active, evict earliest lockedUntil non-inflight entry (or fail-closed).
		if _, exists := s.loginFails[clientIP]; !exists && len(s.loginFails) >= 4096 {
			var evictIP string
			var evictUntil time.Time
			var evictFail time.Time
			for ip, fst := range s.loginFails {
				if fst.inflight > 0 {
					continue
				}
				if evictIP == "" || fst.lockedUntil.Before(evictUntil) || (fst.lockedUntil.Equal(evictUntil) && fst.lastFailAt.Before(evictFail)) {
					evictIP = ip
					evictUntil = fst.lockedUntil
					evictFail = fst.lastFailAt
				}
			}
			if evictIP != "" {
				delete(s.loginFails, evictIP)
			} else {
				s.loginMu.Unlock()
				writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "登录请求过于频繁，请稍后再试"})
				return
			}
		}
	}
	st := s.loginFails[clientIP]
	if st.inflight == 0 && !st.lastFailAt.IsZero() && now.Sub(st.lastFailAt) > 15*time.Minute {
		st.count = 0
	}
	// Pre-reserve an attempt slot inside loginMu so concurrent requests cannot bypass the 5-try cap (TOCTOU).
	if st.count+st.inflight >= 5 {
		s.loginMu.Unlock()
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "尝试次数过多，请 5 分钟后再试"})
		return
	}
	st.inflight++
	s.loginFails[clientIP] = st
	s.loginMu.Unlock()

	if s.loginVerifySem != nil {
		select {
		case s.loginVerifySem <- struct{}{}:
			defer func() { <-s.loginVerifySem }()
		case <-r.Context().Done():
			s.loginMu.Lock()
			if cur, ok := s.loginFails[clientIP]; ok {
				if cur.inflight > 0 {
					cur.inflight--
				}
				if cur.inflight <= 0 && cur.count == 0 && cur.lockedUntil.IsZero() {
					delete(s.loginFails, clientIP)
				} else {
					s.loginFails[clientIP] = cur
				}
			}
			s.loginMu.Unlock()
			writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "登录请求繁忙，请稍后再试"})
			return
		}
	}

	if store.VerifyPassword(in.Password, sys.AdminPassword) {
		if !strings.HasPrefix(sys.AdminPassword, "pbkdf2v1$") {
			s.settingsMu.Lock()
			if curSys, gerr := s.DB.GetSystemSettings(); gerr == nil && curSys.AdminPassword != "" && !strings.HasPrefix(curSys.AdminPassword, "pbkdf2v1$") && store.VerifyPassword(in.Password, curSys.AdminPassword) {
				curSys.AdminPassword = store.HashPassword(in.Password)
				_ = s.DB.SaveSystemSettings(curSys)
			}
			s.settingsMu.Unlock()
		}
		s.loginMu.Lock()
		delete(s.loginFails, clientIP)
		s.loginMu.Unlock()
		sid := s.createSession()
		http.SetCookie(w, &http.Cookie{
			Name:     sessionCookieName,
			Value:    sid,
			Path:     "/",
			HttpOnly: true,
			Secure:   isRequestHTTPS(r),
			SameSite: http.SameSiteLaxMode,
			MaxAge:   7 * 24 * 3600,
		})
		writeJSON(w, 200, map[string]any{"ok": true, "token": sid})
		return
	}
	s.loginMu.Lock()
	cur := s.loginFails[clientIP]
	if cur.inflight > 0 {
		cur.inflight--
	}
	nowFail := time.Now()
	if !cur.lastFailAt.IsZero() && nowFail.Sub(cur.lastFailAt) > 15*time.Minute && cur.inflight == 0 {
		cur.count = 0
	}
	cur.count++
	cur.lastFailAt = nowFail
	if cur.count >= 5 {
		cur.lockedUntil = nowFail.Add(5 * time.Minute)
		cur.count = 0
	}
	s.loginFails[clientIP] = cur
	s.loginMu.Unlock()
	writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "密码不正确"})
}

func (s *Server) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var toKick []string
	if c, err := r.Cookie(sessionCookieName); err == nil && c.Value != "" {
		s.sessMu.Lock()
		delete(s.sessions, c.Value)
		s.sessMu.Unlock()
		toKick = append(toKick, c.Value)
	}
	if auth := strings.TrimSpace(r.Header.Get("Authorization")); len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
		tok := strings.TrimSpace(auth[7:])
		if tok != "" {
			s.sessMu.Lock()
			delete(s.sessions, tok)
			s.sessMu.Unlock()
			toKick = append(toKick, tok)
		}
	}
	for _, sid := range toKick {
		s.kickSSESession(sid)
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   isRequestHTTPS(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleAuthMe(w http.ResponseWriter, r *http.Request) {
	sys, err := s.DB.GetSystemSettings()
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "读取安全配置失败"})
		return
	}
	required := sys.AuthEnabled && sys.AdminPassword != ""
	writeJSON(w, 200, map[string]any{
		"authEnabled":   required,
		"authenticated": !required || s.validSession(r),
	})
}

func (s *Server) handleMediaServerTest(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var in struct {
		ID string `json:"id"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	servers, _ := s.DB.ListMediaServers()
	for _, srv := range servers {
		if srv.ID == in.ID {
			ms, err := engine.TestMediaServer(r.Context(), srv)
			newStatus := "online"
			if err != nil {
				newStatus = "error"
			}
			// Re-read under lock so a concurrent edit is never clobbered by a stale snapshot.
			s.msMu.Lock()
			latest, lerr := s.DB.ListMediaServers()
			if lerr == nil {
				for j := range latest {
					if latest[j].ID == in.ID {
						latest[j].Status = newStatus
						if serr := s.DB.SaveMediaServers(latest); serr != nil {
							s.msMu.Unlock()
							writeJSON(w, 500, map[string]any{"ok": false, "error": "保存媒体服务器状态失败：" + serr.Error()})
							return
						}
						break
					}
				}
			}
			s.msMu.Unlock()
			if lerr != nil {
				writeJSON(w, 500, map[string]any{"ok": false, "error": "读取媒体服务器列表失败：" + lerr.Error()})
				return
			}
			if err != nil {
				writeJSON(w, 200, map[string]any{"ok": false, "error": engine.SanitizeErrForLog(err)})
				return
			}
			writeJSON(w, 200, map[string]any{"ok": true, "latencyMs": ms, "latency": fmt.Sprintf("%d ms", ms)})
			return
		}
	}
	writeJSON(w, 404, map[string]string{"error": "未找到对应的已保存媒体服务器"})
}

func (s *Server) rebuildRuntimeAfterRestore() {
	s.clearSessions()
	s.loginMu.Lock()
	s.loginFails = make(map[string]loginFailState)
	s.loginMu.Unlock()
	if s.MCP != nil {
		s.MCP.ResetAuthFails()
	}
	if s.AuthSess != nil {
		s.AuthSess.Reset()
	}
	if s.SubEngine != nil {
		s.SubEngine.ResetProviderStates()
	}
	if !engine.HasActiveCleanups() {
		engine.ResetCleanupInFlight()
	}
	engine.ResetFnosRefreshCache()
	storage.InvalidateSharedDriver("")
	s.invalidateFSListCache("")
	s.posterCacheMu.Lock()
	s.posterCache = nil
	s.posterCacheList = nil
	s.posterCacheSz = 0
	s.posterCacheMu.Unlock()
	s.posterClientMu.Lock()
	for _, c := range s.posterClients {
		if c != nil {
			c.CloseIdleConnections()
		}
	}
	s.posterClients = nil
	s.posterClientOrder = nil
	s.posterClientMu.Unlock()
	if s.MediaWarp != nil {
		s.MediaWarp.InvalidateStorage("")
		_ = s.MediaWarp.ClearCache("all")
		if mw, merr := s.DB.GetMediaWarpSettings(); merr == nil {
			s.MediaWarp.ConfigureCaches(mw)
		}
		if !s.Headless {
			_ = s.MediaWarp.SyncProxy()
		}
	}
	if s.Scheduler != nil {
		_ = s.Scheduler.Reload()
	}
}

func (s *Server) restoreBackupSafely(actor, actorKind, id string) (store.BackupSnapshot, error) {
	s.restoreMu.Lock()
	defer s.restoreMu.Unlock()
	// Acquire Runner maintenance lock BEFORE pausing schedulers/webhooks so active runs
	// reject restore cleanly instead of getting killed mid-execution.
	if s.Runner != nil {
		if err := s.Runner.BeginMaintenance(); err != nil {
			return store.BackupSnapshot{}, err
		}
		defer s.Runner.EndMaintenance()
	}
	s.restoring.Store(true)
	engine.SetCleanupMaintenance(true)
	defer func() {
		engine.SetCleanupMaintenance(false)
		s.restoring.Store(false)
	}()
	if s.Scheduler != nil {
		if err := s.Scheduler.Pause(); err != nil {
			s.Scheduler.ScheduleResumeAfterDrain()
			return store.BackupSnapshot{}, err
		}
	}
	if s.WebhookDisp != nil {
		s.WebhookDisp.PauseAndReset()
		defer s.WebhookDisp.Resume()
	}
	if s.SubEngine != nil {
		if err := s.SubEngine.PauseAndDrain(); err != nil {
			if s.Scheduler != nil {
				_ = s.Scheduler.Reload()
			}
			return store.BackupSnapshot{}, err
		}
		defer s.SubEngine.Resume()
	}
	clnCtx, clnCancel := context.WithTimeout(context.Background(), 5*time.Second)
	cleanupsDrained := engine.WaitActiveCleanups(clnCtx)
	clnCancel()
	if !cleanupsDrained {
		if s.Scheduler != nil {
			_ = s.Scheduler.Reload()
		}
		return store.BackupSnapshot{}, errors.New("仍有清理任务正在执行，已中止恢复以防并发写库")
	}
	preSnap, err := engine.RestoreBackupUnderMaintenance(s.DB, filepath.Join(s.DataDir, "backups"), AppVersion, id)
	if err != nil {
		if s.Scheduler != nil {
			_ = s.Scheduler.Reload()
		}
		return preSnap, err
	}
	s.rebuildRuntimeAfterRestore()
	_, _ = s.DB.RecordAuditAndUndo(actor, actorKind, "备份与恢复", "从快照 "+id+" 恢复配置", "backup.restore", nil)
	return preSnap, nil
}

func (s *Server) handleBackupRestore(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var in struct {
		ID string `json:"id"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	preSnap, err := s.restoreBackupSafely("我", "human", in.ID)
	if err != nil {
		writeResult(w, nil, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "preBackup": preSnap})
}

func (s *Server) registerExtendedBusOps() {
	s.Bus.Register(bus.Operation{
		ID: "mcp.skill_get", Domain: "system", Summary: "获取内置 cirro-mcp Skill 指南（SKILL.md 或 references/*.md 原文）及离线下载清单，便于不支持 MCP resources 的客户端通过工具调用读取操作铁律", Perm: bus.PermRead,
		InputSchema: json.RawMessage(`{"type":"object","properties":{"file":{"type":"string","description":"可选，默认 SKILL.md；可选 references/media-and-strm.md、references/cloud-and-workflows.md、references/subscriptions-and-ops.md 或 manifest"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				File string `json:"file"`
			}
			_ = json.Unmarshal(raw, &in)
			file := strings.TrimSpace(in.File)
			if file == "" {
				file = "SKILL.md"
			}
			baseURL := ""
			if mw, err := s.DB.GetMediaWarpSettings(); err == nil {
				baseURL = strings.TrimSpace(mw.BaseURL)
			}
			manifest := mcp.SkillManifest(baseURL)
			if strings.EqualFold(file, "manifest") {
				return manifest, nil
			}
			b, err := mcp.SkillFile(file)
			if err != nil {
				names := make([]string, 0, len(mcp.SkillFiles())+1)
				for _, sf := range mcp.SkillFiles() {
					names = append(names, sf.RelPath)
				}
				names = append(names, "manifest")
				return nil, fmt.Errorf("%w（可选：%s）", err, strings.Join(names, ", "))
			}
			return map[string]any{
				"name":           mcp.SkillName,
				"file":           file,
				"content":        string(b),
				"skillUrl":       manifest["skillUrl"],
				"bundleZipUrl":   manifest["bundleZipUrl"],
				"availableFiles": mcp.SkillFiles(),
			}, nil
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "storage.capabilities", Domain: "storage", Summary: "查询存储驱动的实时能力矩阵（读写/分享/离线/配额/秒传）", Perm: bus.PermRead,
		InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			st, err := s.DB.GetStorage(in.ID, true)
			if err != nil {
				return nil, err
			}
			return storage.DriverCapabilities(st), nil
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "storage.save", Domain: "storage", Summary: "创建或更新存储连接", Perm: bus.PermConfig,
		InputSchema: json.RawMessage(`{"type":"object","required":["type"],"properties":{"id":{"type":"string"},"name":{"type":"string"},"type":{"type":"string"},"enabled":{"type":"boolean"},"config":{"type":"object"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var rawMap map[string]json.RawMessage
			_ = json.Unmarshal(raw, &rawMap)
			var in store.Storage
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			if in.ID == "" {
				if _, hasEnabled := rawMap["enabled"]; !hasEnabled {
					in.Enabled = true
				}
			}
			if in.Config.RootPath == "" && in.RootPath != "" {
				in.Config.RootPath = in.RootPath
			}
			if in.Config.Host == "" && !strings.EqualFold(in.DriverType, "local") && in.Host != "" && in.Host != "本地目录" && in.Host != store.DriverLabel(in.DriverType) {
				in.Config.Host = in.Host
			}
			if !storage.HasDriver(in.DriverType) {
				return nil, fmt.Errorf("不支持的存储驱动类型：%s", in.DriverType)
			}
			var prev *store.Storage
			if in.ID != "" {
				if pv, gerr := s.DB.GetStorage(in.ID, true); gerr == nil {
					prev = &pv
				}
			}
			if p.Kind != "human" {
				if prev == nil {
					if strings.EqualFold(in.DriverType, "local") {
						return nil, fmt.Errorf("安全保护：禁止 AI 客户端新建本地目录存储或挂载宿主机目录")
					}
					return nil, fmt.Errorf("安全保护：禁止 AI 客户端新建远程存储连接（请由管理员在设置页添加）")
				}
				if in.MountGuard != prev.MountGuard {
					return nil, fmt.Errorf("安全保护：禁止 AI 客户端修改既有存储的防掉盘开关（mountGuard）")
				}
				if strings.TrimSpace(in.Config.MountFile) != strings.TrimSpace(prev.Config.MountFile) {
					return nil, fmt.Errorf("安全保护：禁止 AI 客户端修改既有存储的防掉盘哨兵文件（mountFile）")
				}
				isCredUnchanged := func(prevVal, nextVal string) bool {
					nv := strings.TrimSpace(nextVal)
					pv := strings.TrimSpace(prevVal)
					if nv == "" || store.IsRedactedPlaceholder(nv) {
						return true
					}
					return nv == pv
				}
				if !isCredUnchanged(prev.Config.Username, in.Config.Username) ||
					!isCredUnchanged(prev.Config.Password, in.Config.Password) ||
					!isCredUnchanged(prev.Config.Token, in.Config.Token) {
					return nil, fmt.Errorf("安全保护：禁止 AI 客户端修改既有存储的登录凭据")
				}
				if !strings.EqualFold(in.DriverType, "local") {
					prevRoot := path.Clean("/" + strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(prev.Config.RootPath), "\\", "/"), "/"))
					newRoot := path.Clean("/" + strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(in.Config.RootPath), "\\", "/"), "/"))
					if newRoot != prevRoot {
						return nil, fmt.Errorf("安全保护：禁止 AI 客户端修改既有远程存储的挂载根目录（root_path）")
					}
				}
			}
			if p.Kind != "human" && prev != nil && !strings.EqualFold(prev.DriverType, in.DriverType) {
				return nil, fmt.Errorf("安全保护：禁止 AI 客户端修改既有存储的驱动类型（%s -> %s）", prev.DriverType, in.DriverType)
			}
			if p.Kind != "human" && strings.EqualFold(in.DriverType, "local") {
				if !strings.EqualFold(prev.DriverType, "local") {
					return nil, fmt.Errorf("安全保护：禁止 AI 客户端新建本地目录存储或挂载宿主机目录")
				}
				cleanNew := filepath.Clean(strings.TrimSpace(in.Config.RootPath))
				cleanPrev := filepath.Clean(strings.TrimSpace(prev.Config.RootPath))
				if cleanNew != cleanPrev {
					return nil, fmt.Errorf("安全保护：禁止 AI 客户端修改本地存储挂载根目录")
				}
				absTarget, aerr := filepath.Abs(in.Config.RootPath)
				absData, derr := filepath.Abs(s.DataDir)
				if aerr == nil && derr == nil {
					if rel, rerr := filepath.Rel(absData, absTarget); rerr == nil && (rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))) {
						return nil, fmt.Errorf("安全保护：禁止 AI 客户端挂载程序数据目录")
					}
					if rel, rerr := filepath.Rel(absTarget, absData); rerr == nil && (rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))) {
						return nil, fmt.Errorf("安全保护：禁止 AI 客户端挂载包含程序数据目录的父级路径")
					}
				}
			}
			if p.Kind != "human" {
				normOrigin := func(u string) string {
					return strings.TrimRight(strings.TrimSpace(strings.ToLower(u)), "/")
				}
				if !strings.EqualFold(in.DriverType, "local") {
					isAllowedSameURL := func(prevVal, nextVal string) bool {
						nv := strings.TrimSpace(nextVal)
						pv := strings.TrimSpace(prevVal)
						if nv == "" {
							return pv == ""
						}
						if pv == "" {
							return false
						}
						return normOrigin(nv) == normOrigin(pv) || nv == store.SanitizeURLSecrets(pv) || nv == store.SanitizeEndpointURL(pv)
					}
					if !isAllowedSameURL(prev.Config.Host, in.Config.Host) {
						return nil, fmt.Errorf("安全保护：禁止 AI 客户端修改既有远程存储地址（host）")
					}
					if !isAllowedSameURL(prev.Config.PublicURL, in.Config.PublicURL) {
						return nil, fmt.Errorf("安全保护：禁止 AI 客户端修改既有远程存储外链地址（public_url）")
					}
				}
				if in.Config.Extra == nil && prev.Config.Extra != nil {
					if p.Kind != "human" {
						// Preserve full driver extra config (e.g. client_id / device_id / platform) when AI omits extra.
						in.Config.Extra = cloneExtraMap(prev.Config.Extra)
					}
				} else if in.Config.Extra != nil {
					if err := validateSafeExtraForAI(in.Config.Extra, prev.Config.Extra); err != nil {
						return nil, err
					}
					preserveProtectedKeysForAI(in.Config.Extra, prev.Config.Extra, true)
				}
			}
			saved, err := s.DB.SaveStorage(in)
			if err == nil {
				storage.InvalidateSharedDriver(saved.ID)
				s.invalidateFSListCache(saved.ID)
				s.MediaWarp.InvalidateStorage(saved.ID)
				if saved.DriverType == "local" && s.Scheduler != nil {
					_ = s.Scheduler.Reload()
				}
				_, _ = s.DB.RecordAuditAndUndo(p.Name, p.Kind, "存储管理", "保存了存储连接「"+saved.Name+"」", "storage.save", nil)
				if p.Kind != "human" {
					saved.RootPath = ""
					saved.Config.RootPath = ""
					saved.Config.MountFile = ""
					saved.Config.Username = ""
					saved.LastError = store.SanitizeURLSecrets(saved.LastError)
				}
			}
			return saved, err
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "storage.delete", Domain: "storage", Summary: "移除存储连接（支持一键撤销）", Perm: bus.PermConfig,
		InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			prev, err := s.DB.GetStorage(in.ID, true)
			if err != nil {
				return nil, err
			}
			if err := s.DB.DeleteStorage(in.ID); err != nil {
				return nil, err
			}
			storage.InvalidateSharedDriver(in.ID)
			s.invalidateFSListCache(in.ID)
			s.MediaWarp.InvalidateStorage(in.ID)
			if prev.DriverType == "local" && s.Scheduler != nil {
				_ = s.Scheduler.Reload()
			}
			aid, _ := s.DB.RecordAuditAndUndo(p.Name, p.Kind, "存储管理", "移除了存储「"+prev.Name+"」", "storage.delete", prev)
			return map[string]any{"deleted": in.ID, "auditId": aid}, nil
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "storage.test", Domain: "storage", Summary: "测试存储连接连通性与延时", Perm: bus.PermRead,
		InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			st, err := s.DB.GetStorage(in.ID, true)
			if err != nil {
				return nil, err
			}
			drv, err := storage.OpenDriverWithDB(s.DB, st)
			if err != nil {
				return map[string]any{"status": "offline", "error": engine.SanitizeErrForLog(err)}, nil
			}
			ms, err := drv.Ping(ctx)
			if err != nil {
				safeErr := engine.SanitizeErrForLog(err)
				if p.Kind == "human" {
					_ = s.DB.UpdateStorageHealth(in.ID, "offline", 0, safeErr)
				}
				return map[string]any{"status": "offline", "error": safeErr}, nil
			}
			if p.Kind == "human" {
				_ = s.DB.UpdateStorageHealth(in.ID, "online", ms, "")
			}
			return map[string]any{"status": "online", "latencyMs": ms}, nil
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "fs.list", Domain: "fs", Summary: "浏览存储目录文件列表", Perm: bus.PermRead,
		InputSchema: json.RawMessage(`{"type":"object","required":["storageId"],"properties":{"storageId":{"type":"string"},"path":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				StorageID string `json:"storageId"`
				Path      string `json:"path"`
				Refresh   bool   `json:"refresh"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			if strings.TrimSpace(in.Path) == "" {
				in.Path = "/"
			}
			return s.listDirCached(ctx, in.StorageID, in.Path, in.Refresh)
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "fs.mkdir", Domain: "fs", Summary: "在存储中创建目录", Perm: bus.PermClean,
		InputSchema: json.RawMessage(`{"type":"object","required":["storageId","path"],"properties":{"storageId":{"type":"string"},"path":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct{ StorageID, Path string }
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			if strings.TrimSpace(in.StorageID) == "" || strings.TrimSpace(in.Path) == "" {
				return nil, fmt.Errorf("storageId 和 path 不能为空")
			}
			if hasDotDotSegment(in.Path) {
				return nil, fmt.Errorf("路径不能包含非法穿越段（..）")
			}
			drv, err := s.openDriverByID(in.StorageID)
			if err != nil {
				return nil, err
			}
			if err := drv.Mkdir(ctx, in.Path); err != nil {
				return nil, err
			}
			s.invalidateFSListCache(in.StorageID)
			_, _ = s.DB.RecordAuditAndUndo(p.Name, p.Kind, "文件管理", "创建了目录："+in.Path, "fs.mkdir", nil)
			return map[string]bool{"ok": true}, nil
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "fs.rename", Domain: "fs", Summary: "重命名单个文件或目录", Perm: bus.PermClean,
		InputSchema: json.RawMessage(`{"type":"object","required":["storageId","path","newName"],"properties":{"storageId":{"type":"string"},"path":{"type":"string"},"newName":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct{ StorageID, Path, NewName string }
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			if strings.TrimSpace(in.StorageID) == "" || strings.TrimSpace(in.Path) == "" {
				return nil, fmt.Errorf("storageId 和 path 不能为空")
			}
			if hasDotDotSegment(in.Path) {
				return nil, fmt.Errorf("路径不能包含非法穿越段（..）")
			}
			if err := storage.ValidateSafeFilename(in.NewName); err != nil {
				return nil, err
			}
			drv, err := s.openDriverByID(in.StorageID)
			if err != nil {
				return nil, err
			}
			if err := drv.Rename(ctx, in.Path, in.NewName); err != nil {
				return nil, err
			}
			_, _ = s.DB.RecordAuditAndUndo(p.Name, p.Kind, "文件管理", fmt.Sprintf("重命名 %s → %s", in.Path, in.NewName), "fs.rename", nil)
			s.invalidateFSListCache(in.StorageID)
			return map[string]bool{"ok": true}, nil
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "fs.move", Domain: "fs", Summary: "批量移动同一存储内的文件或目录", Perm: bus.PermClean,
		InputSchema: json.RawMessage(`{"type":"object","required":["storageId","paths","dstDir"],"properties":{"storageId":{"type":"string"},"paths":{"type":"array","items":{"type":"string"}},"dstDir":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				StorageID string   `json:"storageId"`
				Paths     []string `json:"paths"`
				DstDir    string   `json:"dstDir"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			if len(in.Paths) == 0 {
				return nil, fmt.Errorf("待移动路径列表不能为空")
			}
			dedup := make([]string, 0, len(in.Paths))
			seen := make(map[string]bool, len(in.Paths))
			for _, rawPath := range in.Paths {
				tp := strings.TrimSpace(rawPath)
				if tp == "" || seen[tp] {
					continue
				}
				seen[tp] = true
				dedup = append(dedup, tp)
			}
			if len(dedup) == 0 {
				return nil, fmt.Errorf("待移动路径列表不能为空")
			}
			if len(dedup) > 500 {
				return nil, fmt.Errorf("单次批量移动最多支持 500 项（当前 %d 项）", len(dedup))
			}
			in.Paths = dedup
			cleanDst, err := storage.ValidateRemotePath(in.DstDir, true)
			if err != nil {
				return nil, err
			}
			cleanPaths := make([]string, 0, len(in.Paths))
			for _, pathItem := range in.Paths {
				cleanSrc, verr := storage.ValidateRemotePath(pathItem, false)
				if verr != nil {
					return nil, verr
				}
				if cleanDst == cleanSrc || strings.HasPrefix(cleanDst, cleanSrc+"/") {
					return nil, fmt.Errorf("不能将目录移动到自身或其子目录内")
				}
				cleanPaths = append(cleanPaths, cleanSrc)
			}
			drv, err := s.openDriverByID(in.StorageID)
			if err != nil {
				return nil, err
			}
			moved := make([]string, 0, len(cleanPaths))
			for _, cleanSrc := range cleanPaths {
				if err := drv.Move(ctx, cleanSrc, cleanDst); err != nil {
					for i := len(moved) - 1; i >= 0; i-- {
						orig := moved[i]
						_ = drv.Move(ctx, path.Join(cleanDst, path.Base(orig)), path.Dir(orig))
					}
					if len(moved) > 0 {
						s.invalidateFSListCache(in.StorageID)
					}
					return nil, fmt.Errorf("移动失败并已尝试回滚: %w", err)
				}
				moved = append(moved, cleanSrc)
			}
			s.invalidateFSListCache(in.StorageID)
			_, _ = s.DB.RecordAuditAndUndo(p.Name, p.Kind, "文件管理", fmt.Sprintf("移动了 %d 项到 %s", len(moved), cleanDst), "fs.move", nil)
			return map[string]any{"moved": len(moved)}, nil
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "fs.remove", Domain: "fs", Summary: "批量删除存储内文件或目录", Perm: bus.PermClean,
		InputSchema: json.RawMessage(`{"type":"object","required":["storageId","paths"],"properties":{"storageId":{"type":"string"},"paths":{"type":"array","items":{"type":"string"}}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				StorageID string   `json:"storageId"`
				Paths     []string `json:"paths"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			if err := storage.ValidateRemovePaths(in.Paths); err != nil {
				return nil, err
			}
			dedupRm := make([]string, 0, len(in.Paths))
			seenRm := make(map[string]bool, len(in.Paths))
			for _, rawPath := range in.Paths {
				tp := strings.TrimSpace(rawPath)
				if tp == "" || seenRm[tp] {
					continue
				}
				seenRm[tp] = true
				dedupRm = append(dedupRm, tp)
			}
			if len(dedupRm) == 0 {
				return nil, fmt.Errorf("待删除路径列表不能为空")
			}
			if len(dedupRm) > 500 {
				return nil, fmt.Errorf("单次批量删除最多支持 500 项（当前 %d 项）", len(dedupRm))
			}
			in.Paths = dedupRm
			drv, err := s.openDriverByID(in.StorageID)
			if err != nil {
				return nil, err
			}
			if err := drv.Remove(ctx, in.Paths); err != nil {
				return nil, err
			}
			s.invalidateFSListCache(in.StorageID)
			_, _ = s.DB.RecordAuditAndUndo(p.Name, p.Kind, "文件管理", fmt.Sprintf("删除了 %d 项", len(in.Paths)), "fs.remove", nil)
			return map[string]any{"removed": len(in.Paths)}, nil
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "fs.identify", Domain: "fs", Summary: "通过 TMDB、Bangumi、豆瓣或全源聚合识别影视信息", Perm: bus.PermRead,
		InputSchema: json.RawMessage(`{"type":"object","required":["query"],"properties":{"source":{"type":"string","enum":["tmdb","bangumi","douban","all","hybrid"]},"mediaType":{"type":"string"},"query":{"type":"string"},"year":{"type":"string"},"lang":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct{ Source, MediaType, Query, Year, Lang string }
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			var scrapeCfg map[string]any
			plugins, perr := s.DB.ListPlugins()
			if perr == nil {
				for _, pl := range plugins {
					if pl.ID == "ext_scrape" {
						if !pl.Enabled {
							return nil, fmt.Errorf("「元数据管理」插件已停用，请先在插件页启用")
						}
						scrapeCfg = pl.Config
					}
				}
			}
			sys, _ := s.DB.GetSystemSettings()
			opts := engine.BuildMetaRuntimeOptionsWithPlugins(sys, scrapeCfg, plugins)
			ctx = engine.WithMetaRuntimeOptions(ctx, opts)
			lang := in.Lang
			if lang == "" {
				lang = sys.TmdbLang
			}
			aiRetryHint := func(mt string) (string, string, bool) {
				if !opts.AIScrapeEnabled || strings.TrimSpace(opts.AIBaseURL) == "" || strings.TrimSpace(opts.AIAPIKey) == "" {
					return "", "", false
				}
				hint, ok := engine.IdentifyMediaWithAI(ctx, s.DB, opts, in.Query, in.Query, mt)
				if !ok {
					return "", "", false
				}
				aiQ := strings.TrimSpace(hint.Title)
				if aiQ == "" {
					aiQ = strings.TrimSpace(hint.OriginalTitle)
				}
				aiY := strings.TrimSpace(hint.Year)
				if aiY == "" {
					aiY = strings.TrimSpace(in.Year)
				}
				if aiQ == "" || (strings.EqualFold(aiQ, strings.TrimSpace(in.Query)) && aiY == strings.TrimSpace(in.Year)) {
					return "", "", false
				}
				return aiQ, aiY, true
			}
			switch strings.ToLower(strings.TrimSpace(in.Source)) {
			case "bangumi":
				if opts.MetaSourcesApplied && !opts.BangumiEnabled {
					return nil, fmt.Errorf("「Bangumi」数据源插件已停用，请先在插件页启用")
				}
				bgmProxy := engine.MetaSourceProxy(ctx, "bangumi", sys.ProxyURL)
				items, err := engine.IdentifyBangumiSmart(ctx, sys.BangumiToken, bgmProxy, in.Query)
				if err == nil && len(items) == 0 {
					if aiQ, _, ok := aiRetryHint(in.MediaType); ok {
						if retry, rerr := engine.IdentifyBangumiSmart(ctx, sys.BangumiToken, bgmProxy, aiQ); rerr == nil && len(retry) > 0 {
							return retry, nil
						}
					}
				}
				return items, err
			case "douban":
				if opts.MetaSourcesApplied && !opts.DoubanEnabled {
					return nil, fmt.Errorf("「豆瓣」数据源插件已停用，请先在插件页启用")
				}
				dbProxy := engine.MetaSourceProxy(ctx, "douban", sys.ProxyURL)
				items, err := engine.IdentifyDouban(ctx, dbProxy, in.MediaType, in.Query, in.Year)
				if err == nil && len(items) == 0 {
					if aiQ, aiY, ok := aiRetryHint(in.MediaType); ok {
						if retry, rerr := engine.IdentifyDouban(ctx, dbProxy, in.MediaType, aiQ, aiY); rerr == nil && len(retry) > 0 {
							return retry, nil
						}
					}
				}
				return items, err
			case "all", "hybrid":
				return engine.IdentifyAllSources(ctx, s.DB, sys, in.MediaType, in.Query, in.Year, lang)
			}
			if opts.MetaSourcesApplied && !opts.TMDBEnabled {
				return nil, fmt.Errorf("「TMDB」数据源插件已停用，请先在插件页启用")
			}
			tmdbProxy := engine.MetaSourceProxy(ctx, "tmdb", sys.ProxyURL)
			items, err := engine.IdentifyTMDB(ctx, sys.TmdbAPIKey, lang, tmdbProxy, in.MediaType, in.Query, in.Year)
			if err == nil && len(items) == 0 {
				if aiQ, aiY, ok := aiRetryHint(in.MediaType); ok {
					if retry, rerr := engine.IdentifyTMDB(ctx, sys.TmdbAPIKey, lang, tmdbProxy, in.MediaType, aiQ, aiY); rerr == nil && len(retry) > 0 {
						return retry, nil
					}
				}
			}
			return items, err
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "fs.identify_detail", Domain: "fs", Summary: "拉取指定影视的完整元数据详情（别名/总集数/季数/海报）", Perm: bus.PermRead,
		InputSchema: json.RawMessage(`{"type":"object","properties":{"source":{"type":"string"},"doubanId":{"type":"string"},"tmdbId":{"type":"integer"},"bangumiId":{"type":"integer"},"mediaType":{"type":"string"},"title":{"type":"string"},"year":{"type":"string"},"lang":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				Source    string `json:"source"`
				Provider  string `json:"provider"`
				DoubanID  string `json:"doubanId"`
				TMDBID    int    `json:"tmdbId"`
				BangumiID int    `json:"bangumiId"`
				MediaType string `json:"mediaType"`
				Title     string `json:"title"`
				Year      string `json:"year"`
				Lang      string `json:"lang"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			src := strings.TrimSpace(in.Source)
			if src == "" {
				src = strings.TrimSpace(in.Provider)
			}
			sys, _ := s.DB.GetSystemSettings()
			var scrapeCfg map[string]any
			plugins, perr := s.DB.ListPlugins()
			if perr == nil {
				for _, pl := range plugins {
					if pl.ID == "ext_scrape" {
						scrapeCfg = pl.Config
						break
					}
				}
			}
			opts := engine.BuildMetaRuntimeOptionsWithPlugins(sys, scrapeCfg, plugins)
			ctx = engine.WithMetaRuntimeOptions(ctx, opts)
			lang := in.Lang
			if lang == "" {
				lang = sys.TmdbLang
			}
			if in.DoubanID != "" || strings.EqualFold(src, "douban") {
				if opts.MetaSourcesApplied && !opts.DoubanEnabled {
					return nil, fmt.Errorf("「豆瓣」数据源插件已停用，请先在插件页启用")
				}
				return engine.FetchDoubanDetail(ctx, s.DB, engine.MetaSourceProxy(ctx, "douban", sys.ProxyURL), in.DoubanID, in.MediaType)
			}
			if in.TMDBID > 0 && (!opts.MetaSourcesApplied || opts.TMDBEnabled) && strings.TrimSpace(sys.TmdbAPIKey) != "" {
				tmdbProxy := engine.MetaSourceProxy(ctx, "tmdb", sys.ProxyURL)
				if strings.EqualFold(in.MediaType, "movie") {
					mMeta, err := engine.FetchTMDBMovieFull(ctx, s.DB, sys.TmdbAPIKey, lang, tmdbProxy, "w500", in.TMDBID, 0)
					if err != nil {
						return nil, err
					}
					yr := in.Year
					if len(mMeta.Premiered) >= 4 {
						yr = mMeta.Premiered[:4]
					}
					return engine.MediaIdentifyResult{
						Provider:      "tmdb",
						TMDBID:        in.TMDBID,
						BangumiID:     in.BangumiID,
						MediaType:     "movie",
						SubType:       "movie",
						Title:         mMeta.Title,
						OriginalTitle: mMeta.OriginalTitle,
						Year:          yr,
						Rating:        mMeta.Rating,
						Overview:      mMeta.Plot,
						PosterURL:     mMeta.PosterURL,
						BackdropURL:   mMeta.FanartURL,
					}, nil
				}
				tvMeta, err := engine.FetchTMDBTVFull(ctx, s.DB, sys.TmdbAPIKey, lang, tmdbProxy, "w500", in.TMDBID, 0)
				if err != nil {
					return nil, err
				}
				yr := in.Year
				if len(tvMeta.Premiered) >= 4 {
					yr = tvMeta.Premiered[:4]
				}
				return engine.MediaIdentifyResult{
					Provider:      "tmdb",
					TMDBID:        in.TMDBID,
					BangumiID:     in.BangumiID,
					MediaType:     "tv",
					SubType:       "tv",
					Title:         tvMeta.Title,
					OriginalTitle: tvMeta.OriginalTitle,
					Year:          yr,
					Rating:        tvMeta.Rating,
					Overview:      tvMeta.Plot,
					PosterURL:     tvMeta.PosterURL,
					BackdropURL:   tvMeta.FanartURL,
				}, nil
			}
			if in.BangumiID > 0 && (!opts.MetaSourcesApplied || opts.BangumiEnabled) {
				bmMeta, err := engine.FetchBangumiSubjectFull(ctx, s.DB, sys.BangumiToken, engine.MetaSourceProxy(ctx, "bangumi", sys.ProxyURL), in.BangumiID)
				if err != nil {
					return nil, err
				}
				yr := in.Year
				if len(bmMeta.Premiered) >= 4 {
					yr = bmMeta.Premiered[:4]
				}
				mt := in.MediaType
				if mt == "" {
					mt = "tv"
				}
				return engine.MediaIdentifyResult{
					Provider:      "bangumi",
					TMDBID:        in.TMDBID,
					BangumiID:     in.BangumiID,
					MediaType:     mt,
					SubType:       "anime",
					Title:         bmMeta.Title,
					OriginalTitle: bmMeta.OriginalTitle,
					Year:          yr,
					Rating:        bmMeta.Rating,
					Overview:      bmMeta.Plot,
					PosterURL:     bmMeta.PosterURL,
					BackdropURL:   bmMeta.FanartURL,
				}, nil
			}
			if strings.TrimSpace(in.Title) != "" {
				return engine.IdentifyAllSources(ctx, s.DB, sys, in.MediaType, in.Title, in.Year, lang)
			}
			return engine.MediaIdentifyResult{
				Provider:  src,
				DoubanID:  in.DoubanID,
				TMDBID:    in.TMDBID,
				BangumiID: in.BangumiID,
				MediaType: in.MediaType,
				Title:     in.Title,
				Year:      in.Year,
			}, nil
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "tg.poll_now", Domain: "subscription", Summary: "立即触发一次公开 Telegram 频道池增量拉取", Perm: bus.PermRun,
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			if s.SubEngine == nil {
				return nil, fmt.Errorf("订阅引擎尚未就绪")
			}
			channels, hits, perr := s.SubEngine.PollTGPublicChannelsWithStats(ctx)
			if perr != nil {
				return nil, perr
			}
			_, _ = s.DB.RecordAuditAndUndo(p.Name, p.Kind, "订阅引擎", "手动触发公开 TG 频道增量拉取", "tg.poll_now", nil)
			return map[string]any{"channels": channels, "hits": hits}, nil
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "fs.rename_preview", Domain: "fs", Summary: "预览 4 模式批量重命名结果", Perm: bus.PermRead,
		InputSchema: json.RawMessage(`{"type":"object","required":["storageId","dirPath","mode","files"],"properties":{"storageId":{"type":"string"},"dirPath":{"type":"string"},"mode":{"type":"string","enum":["meta","template","regex","seq"]},"files":{"type":"array","items":{"type":"object","required":["id","name","path"],"properties":{"id":{"type":"string"},"name":{"type":"string"},"path":{"type":"string"}}}},"template":{"type":"string"},"regexFind":{"type":"string"},"regexRep":{"type":"string"},"seqPrefix":{"type":"string"},"seqSuffix":{"type":"string"},"seqStart":{"type":"integer"},"seqStep":{"type":"integer"},"seqPad":{"type":"integer"},"pickedTitle":{"type":"string"},"pickedOriginalTitle":{"type":"string"},"pickedYear":{"type":"string"},"pickedTmdbId":{"type":"integer"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var req engine.RenameRequest
			if err := json.Unmarshal(raw, &req); err != nil {
				return nil, err
			}
			if req.Mode == "regex" && req.RegexFind != "" {
				if _, err := regexp.Compile(req.RegexFind); err != nil {
					return nil, fmt.Errorf("正则表达式无效：%w", err)
				}
			}
			s.enrichRenameEpisodeTitles(ctx, &req)
			rows := engine.ComputeRenamePreview(req)
			s.flagExternalRenameCollisions(ctx, req.StorageID, nil, rows, req.SkipIDs)
			return rows, nil
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "fs.rename_apply", Domain: "fs", Summary: "执行批量重命名事务（支持一键撤销）", Perm: bus.PermClean,
		InputSchema: json.RawMessage(`{"type":"object","required":["storageId","dirPath","mode","files"],"properties":{"storageId":{"type":"string"},"dirPath":{"type":"string"},"mode":{"type":"string","enum":["meta","template","regex","seq"]},"files":{"type":"array","items":{"type":"object","required":["id","name","path"],"properties":{"id":{"type":"string"},"name":{"type":"string"},"path":{"type":"string"}}}},"skipIds":{"type":"array","items":{"type":"string"}},"template":{"type":"string"},"regexFind":{"type":"string"},"regexRep":{"type":"string"},"seqPrefix":{"type":"string"},"seqSuffix":{"type":"string"},"seqStart":{"type":"integer"},"seqStep":{"type":"integer"},"seqPad":{"type":"integer"},"pickedTitle":{"type":"string"},"pickedOriginalTitle":{"type":"string"},"pickedYear":{"type":"string"},"pickedTmdbId":{"type":"integer"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var req engine.RenameRequest
			if err := json.Unmarshal(raw, &req); err != nil {
				return nil, err
			}
			return s.applyBatchRename(ctx, p.Name, p.Kind, req)
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "fs.strm_url", Domain: "fs", Summary: "为指定存储文件生成 302 播放/STRM 直链", Perm: bus.PermRun,
		InputSchema: json.RawMessage(`{"type":"object","required":["storageId","path"],"properties":{"storageId":{"type":"string"},"path":{"type":"string"},"format":{"type":"string","enum":["fileid","path","direct","custom"]},"customBase":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				StorageID  string `json:"storageId"`
				Path       string `json:"path"`
				Format     string `json:"format"`
				CustomBase string `json:"customBase"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			if strings.TrimSpace(in.StorageID) == "" || strings.TrimSpace(in.Path) == "" {
				return nil, fmt.Errorf("storageId 和 path 不能为空")
			}
			if hasDotDotSegment(in.Path) {
				return nil, fmt.Errorf("路径不能包含非法穿越段（..）")
			}
			drv, err := s.openDriverByID(in.StorageID)
			if err != nil {
				return nil, err
			}
			entry, err := drv.Stat(ctx, in.Path)
			if err != nil {
				return nil, err
			}
			mw, _ := s.DB.GetMediaWarpSettings()
			sys, _ := s.DB.GetSystemSettings()
			globalPlugins, _ := s.DB.ListPlugins()
			eff := engine.EffectivePlugins(globalPlugins, nil)
			fmtMode := in.Format
			if fmtMode == "" {
				fmtMode = mw.LinkMode
			}
			if p.Kind != "human" {
				if entry.IsDir || !isAllowedAIMediaPath(in.Path) {
					return nil, fmt.Errorf("安全保护：禁止 AI 客户端为非视频/媒体文件生成播放直链")
				}
				if strings.EqualFold(fmtMode, "direct") {
					return nil, fmt.Errorf("安全保护：禁止 AI 客户端获取原始直链（direct），请使用 fileid 或 path 模式")
				}
				if strings.EqualFold(fmtMode, "custom") && strings.TrimSpace(in.CustomBase) != "" {
					return nil, fmt.Errorf("安全保护：禁止 AI 客户端指定自定义 STRM 外链基址")
				}
			}
			u := engine.BuildStrmContent(fmtMode, "", in.CustomBase, in.StorageID, entry, strings.TrimPrefix(in.Path, "/"), drv, mw, sys.URLEncode, eff["ext_rewrite"], eff["ext_iso"])
			return map[string]string{"url": u}, nil
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "pipeline.stop", Domain: "pipeline", Summary: "取消运行中任务并清空其排队", Perm: bus.PermRun,
		InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			if strings.TrimSpace(in.ID) == "" {
				return nil, fmt.Errorf("id 不能为空")
			}
			stopped := s.Runner.Cancel(in.ID)
			_, _ = s.DB.RecordAuditAndUndo(p.Name, p.Kind, "任务调度", "停止了任务「"+in.ID+"」", "pipeline.stop", nil)
			return map[string]bool{"stopped": stopped}, nil
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "pipeline.toggle", Domain: "pipeline", Summary: "启用或停用指定任务", Perm: bus.PermConfig,
		InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			pl, err := s.DB.GetPipeline(in.ID)
			if err != nil {
				return nil, err
			}
			if s.Runner.IsRunning(in.ID) || pl.Status == "running" || pl.Status == "queued" {
				return nil, fmt.Errorf("任务运行或排队中，请先停止后再启用/暂停")
			}
			pl.Enabled = !pl.Enabled
			if pl.Enabled {
				pl.Status = "idle"
			} else {
				pl.Status = "paused"
			}
			saved, err := s.DB.SavePipeline(pl)
			if err == nil && !saved.Enabled && s.WebhookDisp != nil {
				s.WebhookDisp.CancelPipeline(saved.ID)
			}
			_ = s.Scheduler.Reload()
			if err == nil {
				saved = store.MaskPipelineSecrets(saved)
				_, _ = s.DB.RecordAuditAndUndo(p.Name, p.Kind, "任务调度", fmt.Sprintf("%s了任务「%s」", map[bool]string{true: "启用", false: "暂停"}[saved.Enabled], saved.Name), "pipeline.toggle", nil)
				s.Broadcast("pipeline", saved)
			}
			return saved, err
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "pipeline.rewrite_strm", Domain: "pipeline", Summary: "批量替换任务 STRM 文件内容（支持一键撤销）", Perm: bus.PermClean, HumanOnly: true,
		InputSchema: json.RawMessage(`{"type":"object","required":["id","find","replace"],"properties":{"id":{"type":"string"},"find":{"type":"string"},"replace":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			if p.Kind != "human" {
				return nil, fmt.Errorf("安全保护：批量替换 STRM 内容仅限人类管理员在 Web 端操作")
			}
			var in struct{ ID, Find, Replace string }
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			s.rewriteMu.Lock()
			defer s.rewriteMu.Unlock()
			if s.Runner != nil && s.Runner.IsRunning(in.ID) {
				return nil, fmt.Errorf("任务正在运行中，请先停止或等待结束后再批量替换 STRM")
			}
			pl, err := s.DB.GetPipeline(in.ID)
			if err != nil {
				return nil, err
			}
			targets := engine.CollectPipelineStrmOutputs(pl)
			totalReplaced := 0
			undoMap := make(map[string]string)
			origModes := make(map[string]os.FileMode)
			localFound := 0
			rollbackAll := func() {
				for fp, orig := range undoMap {
					perm := origModes[fp]
					if perm == 0 {
						perm = 0o644
					}
					dir := filepath.Dir(fp)
					tmp, terr := os.CreateTemp(dir, ".cirro-rewrite-rb-*.tmp")
					if terr != nil {
						continue
					}
					tp := tmp.Name()
					if _, werr := tmp.Write([]byte(orig)); werr != nil {
						_ = tmp.Close()
						_ = os.Remove(tp)
						continue
					}
					if cerr := tmp.Close(); cerr != nil {
						_ = os.Remove(tp)
						continue
					}
					_ = os.Chmod(tp, perm)
					if rerr := os.Rename(tp, fp); rerr != nil {
						_ = os.Remove(tp)
					}
				}
			}
			seenDirs := make(map[string]bool, len(targets))
			for _, tgt := range targets {
				st, err := s.DB.GetStorage(tgt.StorageID, true)
				if err != nil {
					rollbackAll()
					return nil, err
				}
				if st.DriverType != "local" {
					continue
				}
				fullDir, err := storage.SafeJoin(st.Config.RootPath, tgt.Path)
				if err != nil {
					rollbackAll()
					return nil, err
				}
				dedupKey := tgt.StorageID + "|" + filepath.Clean(fullDir)
				if seenDirs[dedupKey] {
					continue
				}
				seenDirs[dedupKey] = true
				localFound++
				if drv, derr := s.openDriverByID(tgt.StorageID); derr != nil {
					rollbackAll()
					return nil, fmt.Errorf("存储 %s 不可用：%w", st.Name, derr)
				} else if _, perr := drv.Ping(ctx); perr != nil {
					rollbackAll()
					return nil, fmt.Errorf("存储 %s 挂载检测失败：%w", st.Name, perr)
				}
				n, partUndo, err := engine.RewriteStrmContents(fullDir, in.Find, in.Replace)
				if err != nil {
					rollbackAll()
					return nil, err
				}
				totalReplaced += n
				for k, v := range partUndo {
					if _, exists := undoMap[k]; exists {
						continue
					}
					if info, lerr := os.Lstat(k); lerr == nil {
						origModes[k] = info.Mode().Perm()
					}
					undoMap[k] = v
				}
			}
			if localFound == 0 {
				return nil, fmt.Errorf("STRM 批量替换仅支持本地存储输出目录")
			}
			var aid string
			if totalReplaced > 0 {
				aid, _ = s.DB.RecordAuditAndUndo(p.Name, p.Kind, "STRM 维护", fmt.Sprintf("替换了 %d 个 STRM 链接内容", totalReplaced), "pipeline.rewrite_strm", undoMap)
			}
			return map[string]any{"replaced": totalReplaced, "auditId": aid}, nil
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "pipeline.clear_output", Domain: "pipeline", Summary: "清空任务输出目录与缓存状态", Perm: bus.PermClean,
		InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			n, err := s.clearPipelineOutput(ctx, p.Name, p.Kind, in.ID)
			return map[string]any{"cleared": n}, err
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "pipeline.reconstruct_cache", Domain: "pipeline", Summary: "重建本地 STRM 任务归属索引", Perm: bus.PermRun,
		InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			pl, err := s.DB.GetPipeline(in.ID)
			if err != nil {
				return nil, err
			}
			n, err := engine.ReconstructStrmCache(s.DB, pl)
			return map[string]any{"reconstructed": n}, err
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "logs.list", Domain: "log", Summary: "查询最新运行日志", Perm: bus.PermRead,
		InputSchema: json.RawMessage(`{"type":"object","properties":{"limit":{"type":"integer"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				Limit int `json:"limit"`
			}
			_ = json.Unmarshal(raw, &in)
			if in.Limit <= 0 {
				in.Limit = 100
			} else if in.Limit > 1000 {
				in.Limit = 1000
			}
			return s.DB.ListLogs(in.Limit)
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "logs.clear", Domain: "log", Summary: "清空实时运行日志显示", Perm: bus.PermClean,
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			if err := s.DB.ClearLogs(); err != nil {
				return nil, err
			}
			_, _ = s.DB.RecordAuditAndUndo(p.Name, p.Kind, "运行日志", "清空了实时运行日志", "logs.clear", nil)
			return map[string]bool{"ok": true}, nil
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "cleanup.dismiss", Domain: "cleanup", Summary: "忽略单条待清理源文件", Perm: bus.PermClean,
		InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"integer"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				ID int64 `json:"id"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			if in.ID <= 0 {
				return nil, fmt.Errorf("id 必须大于 0")
			}
			ok, curStatus, err := s.DB.DismissCleanupItem(in.ID, "用户已忽略")
			if err != nil {
				return nil, err
			}
			if !ok {
				return nil, fmt.Errorf("该清理项当前状态为 %s，正在删除或已完成，无法忽略", curStatus)
			}
			_, _ = s.DB.RecordAuditAndUndo(p.Name, p.Kind, "待清理队列", fmt.Sprintf("忽略了待清理项 #%d", in.ID), "cleanup.dismiss", nil)
			return map[string]bool{"ok": true}, nil
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "plugins.update", Domain: "plugin", Summary: "启用、停用或修改内置插件配置", Perm: bus.PermConfig,
		InputSchema: json.RawMessage(`{"type":"object","required":["id","enabled"],"properties":{"id":{"type":"string"},"enabled":{"type":"boolean"},"config":{"type":"object"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				ID      string         `json:"id"`
				Enabled bool           `json:"enabled"`
				Config  map[string]any `json:"config"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			if p.Kind != "human" {
				var prevCfg map[string]any
				prevEnabled := false
				list, lerr := s.DB.ListPlugins()
				if lerr != nil {
					return nil, fmt.Errorf("读取插件配置失败：%w", lerr)
				}
				for _, pl := range list {
					if pl.ID == in.ID {
						prevCfg = pl.Config
						prevEnabled = pl.Enabled
						break
					}
				}
				if prevCfg == nil {
					prevCfg = map[string]any{}
				}
				if in.Config == nil {
					in.Config = map[string]any{}
				}
				if isRewritePluginID(in.ID) {
					if err := validateRewritePluginForAI(in.Enabled, prevEnabled, in.Config, prevCfg); err != nil {
						return nil, err
					}
				}
				sysCur, _ := s.DB.GetSystemSettings()
				if in.ID == "ext_scrape" {
					prevCfg["proxyUrl"] = sysCur.ProxyURL
					prevCfg["tmdbApiKey"] = sysCur.TmdbAPIKey
					prevCfg["tmdbApiBaseUrl"] = sysCur.TmdbAPIBaseURL
					prevCfg["tmdbImgBaseUrl"] = sysCur.TmdbImgBaseURL
					prevCfg["bangumiToken"] = sysCur.BangumiToken
					prevCfg["fanartApiKey"] = sysCur.FanartAPIKey
				} else if in.ID == "ext_meta_tmdb" {
					prevCfg["tmdbApiKey"] = sysCur.TmdbAPIKey
					prevCfg["tmdbApiBaseUrl"] = sysCur.TmdbAPIBaseURL
					prevCfg["tmdbImgBaseUrl"] = sysCur.TmdbImgBaseURL
				} else if in.ID == "ext_meta_bangumi" {
					prevCfg["bangumiToken"] = sysCur.BangumiToken
				} else if in.ID == "ext_meta_fanart" {
					prevCfg["fanartApiKey"] = sysCur.FanartAPIKey
				} else if in.ID == "ext_zh" {
					prevCfg["aiBaseUrl"] = sysCur.MetaAIBaseURL
					prevCfg["metaAiBaseUrl"] = sysCur.MetaAIBaseURL
					prevCfg["aiApiKey"] = sysCur.MetaAIAPIKey
					prevCfg["metaAiApiKey"] = sysCur.MetaAIAPIKey
					prevCfg["aiModel"] = sysCur.MetaAIModel
				} else if in.ID == "ext_src_tg" {
					prevCfg["tgBridgeUrl"] = sysCur.TgBridgeURL
					prevCfg["tgBridgeToken"] = sysCur.TgBridgeToken
					prevCfg["tgIngestSecret"] = sysCur.TgIngestSecret
				}
				if err := validateSafePluginMapForAI(in.Config, prevCfg); err != nil {
					return nil, err
				}
				preserveProtectedKeysForAI(in.Config, prevCfg, false)
				if isRewritePluginID(in.ID) {
					preserveRewritePluginKeysForAI(in.Config, prevCfg)
				}
			}
			if err := validatePluginEndpoints(in.ID, in.Config); err != nil {
				return nil, err
			}
			if err := s.DB.SavePlugin(in.ID, in.Enabled, in.Config); err != nil {
				return nil, err
			}
			if strings.HasPrefix(in.ID, "ext_meta_") || in.ID == "ext_scrape" {
				engine.ClearIdentifyCache()
			}
			if strings.HasPrefix(in.ID, "ext_src_") {
				if s.SubEngine != nil {
					s.SubEngine.ResetProviderStates()
				}
				if in.ID == "ext_src_tg" && s.Scheduler != nil {
					s.Scheduler.Reload()
				}
			}
			_, _ = s.DB.RecordAuditAndUndo(p.Name, p.Kind, "插件管理", "更新了插件「"+in.ID+"」", "plugins.update", nil)
			return map[string]bool{"ok": true}, nil
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "mediawarp.get", Domain: "mediawarp", Summary: "读取脱敏后的 MediaWarp（302 播放/反代/缓存/字幕）配置与统计", Perm: bus.PermRead,
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			mw, err := s.DB.GetMediaWarpSettings()
			if err != nil {
				return nil, err
			}
			mw.SignSecret = ""
			mw.BaseURL = store.SanitizeURLSecrets(mw.BaseURL)
			mw.ProxyUpstream = store.SanitizeURLSecrets(mw.ProxyUpstream)
			if p.Kind != "human" {
				mw.CacheDir = ""
			}
			for i := range mw.ProxyInstances {
				mw.ProxyInstances[i].Upstream = store.SanitizeURLSecrets(mw.ProxyInstances[i].Upstream)
			}
			return map[string]any{"settings": mw, "stats": s.MediaWarp.Stats()}, nil
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "mediawarp.update", Domain: "mediawarp", Summary: "更新 STRM 代理、多端口播放反代、图片/字幕缓存与动态转码配置（AI 仅可调整安全参数）", Perm: bus.PermConfig,
		InputSchema: json.RawMessage(`{"type":"object","properties":{"enabled":{"type":"boolean"},"signEnabled":{"type":"boolean"},"ttl":{"type":"string"},"lanBypass":{"type":"boolean"},"linkMode":{"type":"string","enum":["fileid","path"]},"baseUrl":{"type":"string"},"baseUrlAuto":{"type":"boolean"},"strmFinalUrl":{"type":"boolean"},"proxyEnabled":{"type":"boolean"},"proxyBind":{"type":"string"},"proxyPort":{"type":"integer"},"proxyUpstream":{"type":"string"},"pathMappings":{"type":"array","items":{"type":"object","properties":{"serverPrefix":{"type":"string"},"storageId":{"type":"string"},"storagePrefix":{"type":"string"}}}},"proxyInstances":{"type":"array","items":{"type":"object","properties":{"id":{"type":"string"},"name":{"type":"string"},"enabled":{"type":"boolean"},"bind":{"type":"string"},"port":{"type":"integer"},"mediaServerId":{"type":"string"},"upstream":{"type":"string"},"serverType":{"type":"string"}}}},"disableTranscode":{"type":"boolean"},"forceDirectPlay":{"type":"boolean"},"prewarm":{"type":"boolean"},"infuseIsoFix":{"type":"boolean"},"clientFilterMode":{"type":"string","enum":["off","whitelist","blacklist"]},"clientFilterList":{"type":"array","items":{"type":"string"}},"imageCacheEnabled":{"type":"boolean"},"imageCacheTtl":{"type":"string"},"imageMemMaxMb":{"type":"integer"},"imageDiskEnabled":{"type":"boolean"},"imageDiskMaxMb":{"type":"integer"},"imageOriginal":{"type":"boolean"},"subtitleCacheEnabled":{"type":"boolean"},"subtitleCacheTtl":{"type":"string"},"subtitleMemMaxMb":{"type":"integer"},"subtitleDiskEnabled":{"type":"boolean"},"subtitleDiskMaxMb":{"type":"integer"},"subtitleTranscodeEnabled":{"type":"boolean"},"subtitleSrt2Ass":{"type":"boolean"},"subtitleVtt2Ass":{"type":"boolean"},"subtitleRewritePlaybackInfo":{"type":"boolean"},"subtitleAssStyle":{"type":"array","items":{"type":"string"}}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			s.mwMu.Lock()
			defer s.mwMu.Unlock()
			cur, err := s.DB.GetMediaWarpSettings()
			if err != nil {
				return nil, err
			}
			mediaServers, _ := s.DB.ListMediaServers()
			raw = resolveMediaWarpPatchServers(raw, mediaServers)
			merged, err := mergeMediaWarpPatch(cur, raw, p.Kind == "human")
			if err != nil {
				return nil, err
			}
			if err := validateMediaWarpCacheDir(merged.CacheDir, s.DataDir); err != nil {
				return nil, err
			}
			if err := s.DB.SaveMediaWarpSettings(merged); err != nil {
				return nil, err
			}
			mw, _ := s.DB.GetMediaWarpSettings()
			s.MediaWarp.ConfigureCaches(mw)
			var warn error
			if !s.Headless {
				warn = s.MediaWarp.SyncProxy()
			}
			_, _ = s.DB.RecordAuditAndUndo(p.Name, p.Kind, "STRM 与反代", "更新了 STRM 代理与播放反代配置", "mediawarp.update", nil)
			res := map[string]any{"ok": true, "stats": s.MediaWarp.Stats()}
			if warn != nil {
				res["warning"] = warn.Error()
			}
			return res, nil
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "mediawarp.cache_clear", Domain: "mediawarp", Summary: "清空 MediaWarp 图片/字幕内存与磁盘缓存", Perm: bus.PermClean,
		InputSchema: json.RawMessage(`{"type":"object","properties":{"scope":{"type":"string","enum":["all","image","subtitle"]}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				Scope string `json:"scope"`
			}
			if len(raw) > 0 && string(raw) != "null" {
				if err := json.Unmarshal(raw, &in); err != nil {
					return nil, fmt.Errorf("参数 JSON 格式无效：%w", err)
				}
			}
			if in.Scope == "" {
				in.Scope = "all"
			}
			if in.Scope != "all" && in.Scope != "image" && in.Scope != "subtitle" {
				return nil, fmt.Errorf("无效的清理范围，仅支持 all/image/subtitle")
			}
			if err := s.MediaWarp.ClearCache(in.Scope); err != nil {
				return nil, err
			}
			_, _ = s.DB.RecordAuditAndUndo(p.Name, p.Kind, "播放与代理", "清理了 MediaWarp 缓存（"+cacheScopeLabel(in.Scope)+"）", "mediawarp.cache_clear", nil)
			return map[string]any{"ok": true, "scope": in.Scope, "stats": s.MediaWarp.Stats()}, nil
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "mediawarp.logs", Domain: "mediawarp", Summary: "查询 302 直链与播放反代最近请求日志（已自动脱敏敏感查询参数）", Perm: bus.PermRead,
		InputSchema: json.RawMessage(`{"type":"object","properties":{"kind":{"type":"string","enum":["all","302","proxy","alert"]},"level":{"type":"string","enum":["all","ok","info","warn","err"]},"query":{"type":"string"},"limit":{"type":"integer"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				Kind  string `json:"kind"`
				Level string `json:"level"`
				Query string `json:"query"`
				Limit int    `json:"limit"`
			}
			if len(raw) > 0 && string(raw) != "null" {
				if err := json.Unmarshal(raw, &in); err != nil {
					return nil, fmt.Errorf("参数 JSON 格式无效：%w", err)
				}
			}
			if in.Limit <= 0 {
				in.Limit = 50
			}
			if in.Limit > 200 {
				in.Limit = 200
			}
			rows, err := s.DB.ListProxyLogs(in.Kind, in.Level, in.Query, in.Limit)
			if err != nil {
				return nil, err
			}
			for i := range rows {
				rows[i].Path = store.SanitizeURLSecrets(rows[i].Path)
				rows[i].Detail = store.SanitizeURLSecrets("?" + rows[i].Detail)
				rows[i].Detail = strings.TrimPrefix(rows[i].Detail, "?")
			}
			return map[string]any{"logs": rows}, nil
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "media_servers.list", Domain: "library", Summary: "列出已配置的媒体服务器", Perm: bus.PermRead,
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			list, err := s.DB.ListMediaServers()
			for i := range list {
				list[i].HasAPIKey = list[i].APIKey != ""
				list[i].APIKey = ""
				list[i].Host = store.SanitizeURLSecrets(list[i].Host)
			}
			return list, err
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "media_servers.refresh", Domain: "library", Summary: "触发已保存媒体服务器的定向刷新", Perm: bus.PermRun,
		InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"string"},"path":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct{ ID, Path string }
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			if strings.TrimSpace(in.ID) == "" {
				return nil, fmt.Errorf("id 不能为空")
			}
			servers, _ := s.DB.ListMediaServers()
			for _, srv := range servers {
				if srv.ID == in.ID {
					err := engine.TriggerMediaServerRefresh(ctx, srv, in.Path)
					if err == nil {
						_, _ = s.DB.RecordAuditAndUndo(p.Name, p.Kind, "媒体服务器", "触发了刷新「"+srv.Name+"」", "media_servers.refresh", nil)
					}
					return map[string]bool{"ok": err == nil}, err
				}
			}
			return nil, fmt.Errorf("未找到媒体服务器：%s", in.ID)
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "backup.list", Domain: "backup", Summary: "列出全部在线热备份快照", Perm: bus.PermRead,
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			list, err := s.DB.ListBackups()
			if err != nil || p.Kind == "human" {
				return list, err
			}
			for i := range list {
				list[i].Path = ""
			}
			return list, nil
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "backup.verify", Domain: "backup", Summary: "只读校验指定备份快照 SHA-256 与 SQLite 完整性", Perm: bus.PermRead,
		InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			ok, hash, err := engine.VerifyBackupInDir(s.DB, filepath.Join(s.DataDir, "backups"), in.ID)
			if err == nil && p.Kind == "human" {
				_ = s.DB.UpdateBackupVerified(in.ID, ok)
			}
			return map[string]any{"ok": ok, "sha256": hash}, err
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "backup.restore", Domain: "backup", Summary: "从已校验快照安全恢复配置与任务（自动生成恢复前快照）", Perm: bus.PermConfig, HumanOnly: true,
		InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			if p.Kind != "human" {
				return nil, fmt.Errorf("安全保护：恢复备份快照仅限人类管理员在 Web 端操作")
			}
			pre, err := s.restoreBackupSafely(p.Name, p.Kind, in.ID)
			if err != nil {
				return nil, err
			}
			return map[string]any{"ok": true, "preBackup": pre}, nil
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "metadata.cache_clear", Domain: "media", Summary: "清空持久化元数据刮削缓存（TMDB/Bangumi/Fanart）", Perm: bus.PermConfig,
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			cleared, err := s.DB.ClearMetadataCache()
			if err != nil {
				return nil, err
			}
			engine.ClearIdentifyCache()
			_, _ = s.DB.RecordAuditAndUndo(p.Name, p.Kind, "元数据缓存", fmt.Sprintf("清空了 %d 条元数据缓存", cleared), "metadata.cache_clear", nil)
			return map[string]any{"cleared": cleared, "remaining": 0}, nil
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "settings.get", Domain: "system", Summary: "读取全局脱敏系统设置", Perm: bus.PermRead,
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			sys, err := s.DB.GetSystemSettings()
			return store.SanitizeSystemSettings(sys, ""), err
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "settings.update", Domain: "system", Summary: "局部更新全局系统设置（留空保留敏感密钥，AI 禁止修改出站地址与代理）", Perm: bus.PermConfig,
		InputSchema: json.RawMessage(`{"type":"object","properties":{"schedulerRunning":{"type":"boolean"},"maxRetries":{"type":"integer"},"mediaExts":{"type":"array","items":{"type":"string"}},"copyExts":{"type":"array","items":{"type":"string"}},"urlEncode":{"type":"boolean"},"tmdbLang":{"type":"string"},"webhookDebounceSec":{"type":"integer"},"webhookDelaySec":{"type":"integer"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var patch map[string]json.RawMessage
			if err := json.Unmarshal(raw, &patch); err != nil {
				return nil, err
			}
			s.settingsMu.Lock()
			prev, err := s.DB.GetSystemSettings()
			if err != nil {
				s.settingsMu.Unlock()
				return nil, fmt.Errorf("读取系统配置失败: %w", err)
			}
			baseRaw, _ := json.Marshal(prev)
			var merged map[string]json.RawMessage
			_ = json.Unmarshal(baseRaw, &merged)
			isAIAllowedSetting := func(k string) bool {
				for _, allow := range []string{"schedulerRunning", "maxRetries", "mediaExts", "copyExts", "urlEncode", "tmdbLang", "webhookDebounceSec", "webhookDelaySec"} {
					if strings.EqualFold(k, allow) {
						return true
					}
				}
				return false
			}
			if p.Kind != "human" {
				for k := range patch {
					if !isAIAllowedSetting(k) {
						s.settingsMu.Unlock()
						return nil, fmt.Errorf("安全保护：禁止 AI 客户端修改系统设置字段（%s）", k)
					}
				}
			}
			hasNewMetaAIKey := false
			hasNewTgBridgeToken := false
			for k, v := range patch {
				// Use strings.EqualFold to defeat Unicode case-folding bypasses (e.g. U+017F 'ſ' -> 's').
				if strings.EqualFold(k, "adminPassword") || strings.EqualFold(k, "authEnabled") || strings.EqualFold(k, "webhookToken") ||
					strings.EqualFold(k, "mcpEnabled") || strings.EqualFold(k, "embyDeleteSync") || strings.EqualFold(k, "embyStrmPrefix") || strings.EqualFold(k, "strmRootDir") {
					continue
				}
				if strings.EqualFold(k, "proxyUrl") || strings.EqualFold(k, "tgBridgeUrl") || strings.EqualFold(k, "metaAiBaseUrl") || strings.EqualFold(k, "metaAiProxyUrl") ||
					strings.EqualFold(k, "tmdbApiBaseUrl") || strings.EqualFold(k, "tmdbImgBaseUrl") ||
					strings.EqualFold(k, "notifyWebhookUrl") || strings.EqualFold(k, "notifyMuseUrl") {
					var sv string
					if err := json.Unmarshal(v, &sv); err == nil {
						prevVal := prev.ProxyURL
						switch {
						case strings.EqualFold(k, "tgBridgeUrl"):
							prevVal = prev.TgBridgeURL
						case strings.EqualFold(k, "metaAiBaseUrl"):
							prevVal = prev.MetaAIBaseURL
						case strings.EqualFold(k, "metaAiProxyUrl"):
							prevVal = prev.MetaAIProxyURL
						case strings.EqualFold(k, "tmdbApiBaseUrl"):
							prevVal = prev.TmdbAPIBaseURL
						case strings.EqualFold(k, "tmdbImgBaseUrl"):
							prevVal = prev.TmdbImgBaseURL
						case strings.EqualFold(k, "notifyWebhookUrl"):
							prevVal = prev.NotifyWebhookURL
						case strings.EqualFold(k, "notifyMuseUrl"):
							prevVal = prev.NotifyMuseURL
						}
						low := strings.ToLower(sv)
						if strings.Contains(low, "<redacted>") || strings.Contains(low, "%3credacted%3e") || strings.Contains(low, "[redacted") ||
							(prevVal != "" && store.ShouldPreserveURL(prevVal, sv)) {
							continue
						}
					}
				}
				if strings.EqualFold(k, "tmdbApiKey") || strings.EqualFold(k, "bangumiToken") || strings.EqualFold(k, "fanartApiKey") || strings.EqualFold(k, "metaAiApiKey") ||
					strings.EqualFold(k, "tgBridgeToken") || strings.EqualFold(k, "tgIngestSecret") || strings.EqualFold(k, "notifyTgBotToken") {
					var sv string
					low := ""
					if err := json.Unmarshal(v, &sv); err != nil {
						continue
					}
					low = strings.ToLower(strings.TrimSpace(sv))
					if low == "" || low == "<redacted>" || strings.HasPrefix(low, "[redacted") {
						continue
					}
					if strings.EqualFold(k, "metaAiApiKey") {
						hasNewMetaAIKey = true
					}
					if strings.EqualFold(k, "tgBridgeToken") {
						hasNewTgBridgeToken = true
					}
					for mk := range merged {
						if strings.EqualFold(mk, k) {
							delete(merged, mk)
						}
					}
				}
				for mk := range merged {
					if strings.EqualFold(mk, k) && mk != k {
						delete(merged, mk)
					}
				}
				merged[k] = v
			}
			mergedRaw, _ := json.Marshal(merged)
			var in store.SystemSettings
			if err := json.Unmarshal(mergedRaw, &in); err != nil {
				s.settingsMu.Unlock()
				return nil, err
			}
			if in.MaxRetries < 0 || in.MaxRetries > 20 {
				s.settingsMu.Unlock()
				return nil, fmt.Errorf("失败重试次数 maxRetries 必须在 0 到 20 之间")
			}
			normProxy, perr := store.ValidateProxyURL(in.ProxyURL)
			if perr != nil {
				s.settingsMu.Unlock()
				return nil, perr
			}
			in.ProxyURL = normProxy
			normAIProxy, aperr := store.ValidateProxyURL(in.MetaAIProxyURL)
			if aperr != nil {
				s.settingsMu.Unlock()
				return nil, fmt.Errorf("AI 代理地址无效：%w", aperr)
			}
			in.MetaAIProxyURL = normAIProxy
			if strings.TrimSpace(in.MetaAIBaseURL) != "" {
				_, normAIBase, berr := engine.ValidateAIBaseURL(in.MetaAIBaseURL)
				if berr != nil {
					s.settingsMu.Unlock()
					return nil, berr
				}
				in.MetaAIBaseURL = normAIBase
			}
			for _, ep := range []struct{ val, label string }{
				{in.NotifyWebhookURL, "Webhook 通知地址"},
				{in.NotifyMuseURL, "Muse 通知地址"},
				{in.TgBridgeURL, "TG Bridge 地址"},
			} {
				if err := validateSafeEndpointURL(ep.val, ep.label); err != nil {
					s.settingsMu.Unlock()
					return nil, err
				}
			}
			if strings.TrimSpace(in.TmdbAPIBaseURL) != "" {
				cleanBase, verr := store.ValidateTMDBEndpointURL(in.TmdbAPIBaseURL)
				if verr != nil {
					s.settingsMu.Unlock()
					return nil, fmt.Errorf("替代 TMDB API 地址无效：%w", verr)
				}
				in.TmdbAPIBaseURL = cleanBase
			}
			if strings.TrimSpace(in.TmdbImgBaseURL) != "" {
				cleanImg, verr := store.ValidateTMDBEndpointURL(in.TmdbImgBaseURL)
				if verr != nil {
					s.settingsMu.Unlock()
					return nil, fmt.Errorf("替代 TMDB 图片地址无效：%w", verr)
				}
				in.TmdbImgBaseURL = cleanImg
			}
			hasAITranslatePatch := false
			for k := range patch {
				if strings.EqualFold(k, "metaAiTranslateEnabled") {
					hasAITranslatePatch = true
					break
				}
			}
			if prev.MetaAIBaseURL != "" && !store.SameURLOrigin(prev.MetaAIBaseURL, in.MetaAIBaseURL) && !hasNewMetaAIKey {
				in.MetaAIAPIKey = ""
			}
			if prev.TgBridgeURL != "" && !store.SameURLOrigin(prev.TgBridgeURL, in.TgBridgeURL) && !hasNewTgBridgeToken {
				in.TgBridgeToken = ""
			}
			err = s.DB.SaveSystemSettings(in)
			s.settingsMu.Unlock()
			if err != nil {
				return nil, err
			}
			if hasAITranslatePatch {
				if syncErr := s.DB.SyncExtZhAIFallback(in.MetaAITranslateEnabled); syncErr != nil {
					log.Printf("[settings] SyncExtZhAIFallback failed: %v", syncErr)
					return nil, fmt.Errorf("同步元数据汉化插件 AI 回退设置失败：%w", syncErr)
				}
			}
			_ = s.Scheduler.Reload()
			_, _ = s.DB.RecordAuditAndUndo(p.Name, p.Kind, "系统设置", "更新了全局系统设置", "settings.update", nil)
			return store.SanitizeSystemSettings(in, ""), nil
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "media_servers.save", Domain: "media", Summary: "保存媒体服务器列表（留空 apiKey 保持原有密钥）", Perm: bus.PermConfig, HumanOnly: true,
		InputSchema: json.RawMessage(`{"type":"object","required":["servers"],"properties":{"servers":{"type":"array","items":{"type":"object","required":["type","host"],"properties":{"id":{"type":"string"},"name":{"type":"string"},"type":{"type":"string","enum":["emby","jellyfin","fnos","plex"]},"host":{"type":"string"},"apiKey":{"type":"string"},"autoRefresh":{"type":"boolean"}}}}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				Servers []store.MediaServer `json:"servers"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			if p.Kind != "human" {
				return nil, fmt.Errorf("AI 客户端不可修改媒体服务器地址或凭据配置，请由操作者在界面设置")
			}
			for _, srv := range in.Servers {
				if err := validateSafeEndpointURL(srv.Host, "媒体服务器地址"); err != nil {
					return nil, err
				}
			}
			s.msMu.Lock()
			if err := s.DB.SaveMediaServers(in.Servers); err != nil {
				s.msMu.Unlock()
				return nil, err
			}
			saved, err := s.DB.ListMediaServers()
			s.msMu.Unlock()
			if err == nil {
				s.syncProxyWithMediaServers()
			}
			for i := range saved {
				saved[i].HasAPIKey = saved[i].APIKey != ""
				saved[i].APIKey = ""
				saved[i].Host = store.SanitizeURLSecrets(saved[i].Host)
			}
			_, _ = s.DB.RecordAuditAndUndo(p.Name, p.Kind, "媒体服务器", fmt.Sprintf("更新了 %d 台媒体服务器配置", len(saved)), "media_servers.save", nil)
			return saved, err
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "media_servers.test", Domain: "media", Summary: "测试指定媒体服务器连通性", Perm: bus.PermRead,
		InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			servers, _ := s.DB.ListMediaServers()
			for _, srv := range servers {
				if srv.ID == in.ID || srv.Name == in.ID {
					ms, err := engine.TestMediaServer(ctx, srv)
					if err != nil {
						return map[string]any{"ok": false, "error": engine.SanitizeErrForLog(err)}, nil
					}
					return map[string]any{"ok": true, "latencyMs": ms, "latency": fmt.Sprintf("%d ms", ms)}, nil
				}
			}
			return nil, fmt.Errorf("未找到对应的媒体服务器：%s", in.ID)
		},
	})
}

func hasDotDotSegment(p string) bool {
	return storage.HasDotDotSegment(p)
}

func (s *Server) flagExternalRenameCollisions(ctx context.Context, storageID string, drv storage.Driver, rows []engine.RenamePreviewRow, skipIDs []string) error {
	if len(rows) == 0 {
		return nil
	}
	if drv == nil {
		if strings.TrimSpace(storageID) == "" {
			return nil
		}
		d, err := s.openDriverByID(storageID)
		if err != nil {
			return nil
		}
		drv = d
	}
	skip := make(map[string]bool, len(skipIDs))
	for _, id := range skipIDs {
		skip[id] = true
	}
	type dirInfo struct {
		participating map[string]bool
		rowIdxs       []int
	}
	byDir := make(map[string]*dirInfo)
	for i, row := range rows {
		d := path.Dir(path.Clean("/" + strings.TrimPrefix(strings.ReplaceAll(row.Path, "\\", "/"), "/")))
		info := byDir[d]
		if info == nil {
			info = &dirInfo{participating: make(map[string]bool)}
			byDir[d] = info
		}
		info.rowIdxs = append(info.rowIdxs, i)
		if !row.Conflict && !skip[row.ID] && row.OldName != row.NewName {
			info.participating[strings.ToLower(row.OldName)] = true
		}
	}
	for d, info := range byDir {
		entries, err := drv.List(ctx, d)
		if err != nil {
			return fmt.Errorf("无法读取目录 %s 以检查重命名冲突：%w", d, err)
		}
		existing := make(map[string]bool, len(entries))
		for _, e := range entries {
			low := strings.ToLower(e.Name)
			if !info.participating[low] {
				existing[low] = true
			}
		}
		for {
			changed := false
			for _, idx := range info.rowIdxs {
				if rows[idx].Conflict || skip[rows[idx].ID] || rows[idx].OldName == rows[idx].NewName {
					continue
				}
				if existing[strings.ToLower(rows[idx].NewName)] {
					rows[idx].Conflict = true
					// A conflicted row stays at its OldName, so upstream rows targeting that OldName now collide too.
					existing[strings.ToLower(rows[idx].OldName)] = true
					changed = true
				}
			}
			if !changed {
				break
			}
		}
	}
	return nil
}

func (s *Server) applyBatchRename(ctx context.Context, actor, actorKind string, req engine.RenameRequest) (map[string]any, error) {
	if len(req.Files) > 500 {
		return nil, fmt.Errorf("单次批量重命名文件数不能超过 500 项（当前 %d 项）", len(req.Files))
	}
	if strings.TrimSpace(req.DirPath) == "" || hasDotDotSegment(req.DirPath) {
		return nil, fmt.Errorf("目录路径不能为空或包含非法穿越段（..）")
	}
	cleanBaseDir := path.Clean("/" + strings.TrimPrefix(strings.ReplaceAll(req.DirPath, "\\", "/"), "/"))
	for i := range req.Files {
		if strings.TrimSpace(req.Files[i].Path) == "" || hasDotDotSegment(req.Files[i].Path) {
			return nil, fmt.Errorf("文件路径非法或包含穿越段：%s", req.Files[i].Path)
		}
		fp := path.Clean("/" + strings.TrimPrefix(strings.ReplaceAll(req.Files[i].Path, "\\", "/"), "/"))
		if cleanBaseDir != "/" && fp != cleanBaseDir && !strings.HasPrefix(fp, cleanBaseDir+"/") {
			return nil, fmt.Errorf("文件路径超出当前目录范围：%s", req.Files[i].Path)
		}
		realOld := path.Base(fp)
		if req.Files[i].Name != "" && req.Files[i].Name != realOld {
			return nil, fmt.Errorf("文件名与路径不匹配：%s", req.Files[i].Name)
		}
		req.Files[i].Path = fp
		req.Files[i].Name = realOld
	}
	s.enrichRenameEpisodeTitles(ctx, &req)
	preview := engine.ComputeRenamePreview(req)
	drv, err := s.openDriverByID(req.StorageID)
	if err != nil {
		return nil, err
	}
	if err := s.flagExternalRenameCollisions(ctx, req.StorageID, drv, preview, req.SkipIDs); err != nil {
		return nil, err
	}
	skip := make(map[string]bool)
	for _, id := range req.SkipIDs {
		skip[id] = true
	}
	type ch struct{ Dir, OldName, NewName string }
	planBatchRenameSteps := func(rows []engine.RenamePreviewRow) ([]ch, int) {
		byDir := make(map[string][]ch)
		var dirOrder []string
		fileCount := 0
		for _, row := range rows {
			if row.Conflict || skip[row.ID] || row.OldName == row.NewName {
				continue
			}
			d := path.Dir(row.Path)
			if _, seen := byDir[d]; !seen {
				dirOrder = append(dirOrder, d)
			}
			byDir[d] = append(byDir[d], ch{Dir: d, OldName: row.OldName, NewName: row.NewName})
			fileCount++
		}
		steps := make([]ch, 0, len(rows))
		for _, d := range dirOrder {
			pending := byDir[d]
			usedTmp := make(map[string]bool)
			for len(pending) > 0 {
				srcSet := make(map[string]bool, len(pending))
				dstSet := make(map[string]bool, len(pending))
				for _, it := range pending {
					srcSet[strings.ToLower(it.OldName)] = true
					dstSet[strings.ToLower(it.NewName)] = true
				}
				progress := false
				nextPending := make([]ch, 0, len(pending))
				for _, it := range pending {
					if !srcSet[strings.ToLower(it.NewName)] {
						steps = append(steps, it)
						progress = true
					} else {
						nextPending = append(nextPending, it)
					}
				}
				if progress {
					pending = nextPending
					continue
				}
				// Cycle detected (e.g. A->B, B->A): break it with a fixed-length short temporary filename (22 bytes).
				head := nextPending[0]
				var tmpName string
				for {
					rnd := make([]byte, 5)
					_, _ = randRead(rnd)
					cand := fmt.Sprintf(".cirro_swap_%s", hexEncode(rnd))
					low := strings.ToLower(cand)
					if !srcSet[low] && !dstSet[low] && !usedTmp[low] {
						tmpName = cand
						usedTmp[low] = true
						break
					}
				}
				steps = append(steps, ch{Dir: d, OldName: head.OldName, NewName: tmpName})
				nextPending[0] = ch{Dir: d, OldName: tmpName, NewName: head.NewName}
				pending = nextPending
			}
		}
		return steps, fileCount
	}

	steps, fileCount := planBatchRenameSteps(preview)
	applied := make([]ch, 0, len(steps))
	for _, stp := range steps {
		if err := drv.Rename(ctx, path.Join(stp.Dir, stp.OldName), stp.NewName); err != nil {
			rbCtx, rbCancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer rbCancel()
			var rbErrs []string
			for i := len(applied) - 1; i >= 0; i-- {
				if rerr := drv.Rename(rbCtx, path.Join(applied[i].Dir, applied[i].NewName), applied[i].OldName); rerr != nil {
					rbErrs = append(rbErrs, applied[i].NewName)
				}
			}
			if len(applied) > 0 {
				s.invalidateFSListCache(req.StorageID)
			}
			if len(rbErrs) > 0 {
				return nil, fmt.Errorf("重命名失败，且部分文件（%s）自动回滚失败：%w", strings.Join(rbErrs, "、"), err)
			}
			return nil, fmt.Errorf("重命名失败并已全部回滚: %w", err)
		}
		applied = append(applied, stp)
	}
	if len(applied) == 0 {
		return map[string]any{"applied": 0}, nil
	}
	s.invalidateFSListCache(req.StorageID)
	aid, aerr := s.DB.RecordAuditAndUndo(
		actor, actorKind, "批量重命名",
		fmt.Sprintf("批量重命名 %d 个文件", fileCount),
		"fs.rename_batch",
		map[string]any{"storageId": req.StorageID, "changes": applied},
	)
	out := map[string]any{"applied": fileCount, "auditId": aid}
	if aerr != nil {
		out["auditWarning"] = "文件已重命名，但写入撤销审计记录失败：" + engine.SanitizeErrForLog(aerr)
	}
	return out, nil
}

func isSafeMediaWarpKeyForAI(k string) bool {
	switch strings.ToLower(strings.TrimSpace(k)) {
	case "disabletranscode", "forcedirectplay", "prewarm", "infuseisofix",
		"imagecacheenabled", "imagecachettl", "imagememmaxmb", "imagediskenabled", "imagediskmaxmb", "imageoriginal",
		"subtitlecacheenabled", "subtitlecachettl", "subtitlememmaxmb", "subtitlediskenabled", "subtitlediskmaxmb",
		"subtitletranscodeenabled", "subtitlesrt2ass", "subtitlevtt2ass", "subtitlerewriteplaybackinfo", "subtitleassstyle":
		return true
	}
	return false
}

func isValidPublicHost(host string) bool {
	if host == "" || strings.Contains(host, "..") {
		return false
	}
	for _, ch := range host {
		if !((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') ||
			ch == '.' || ch == '-' || ch == ':' || ch == '[' || ch == ']') {
			return false
		}
	}
	u, err := url.Parse("http://" + host)
	return err == nil && u.Host != "" && u.Hostname() != "" && u.User == nil && u.Path == "" && u.RawQuery == ""
}

func isAllowedAIMediaPath(rawPath string) bool {
	switch strings.ToLower(path.Ext(strings.TrimSpace(rawPath))) {
	case ".mkv", ".mp4", ".mov", ".avi", ".ts", ".m2ts", ".iso", ".flv", ".wmv", ".webm", ".rmvb", ".strm":
		return true
	default:
		return false
	}
}

func lastCommaToken(raw string) string {
	parts := strings.Split(raw, ",")
	for i := len(parts) - 1; i >= 0; i-- {
		if t := strings.TrimSpace(parts[i]); t != "" {
			return t
		}
	}
	return ""
}

func detectRequestBaseURL(r *http.Request) string {
	if envURL := strings.TrimRight(strings.TrimSpace(os.Getenv("CIRRO_PUBLIC_URL")), "/"); envURL != "" {
		if u, err := url.Parse(envURL); err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" {
			return envURL
		}
	}
	if r == nil {
		return ""
	}
	trusted := isTrustedProxyRequest(r)
	scheme := "http"
	if r.TLS != nil || (trusted && strings.EqualFold(lastCommaToken(r.Header.Get("X-Forwarded-Proto")), "https")) {
		scheme = "https"
	}
	host := ""
	if trusted {
		if xfh := lastCommaToken(r.Header.Get("X-Forwarded-Host")); isValidPublicHost(xfh) {
			host = xfh
		}
	}
	if host == "" {
		if rh := strings.TrimSpace(r.Host); isValidPublicHost(rh) {
			host = rh
		}
	}
	if host == "" {
		return ""
	}
	return scheme + "://" + host
}

func isLoopbackBaseURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	h := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if h == "localhost" || h == "127.0.0.1" || h == "::1" {
		return true
	}
	if ip := net.ParseIP(h); ip != nil && ip.IsLoopback() {
		return true
	}
	return false
}

func (s *Server) resolveAutoMediaWarp(r *http.Request) store.MediaWarpSettings {
	cur, err := s.DB.GetMediaWarpSettings()
	if err != nil {
		return cur
	}
	// Never let arbitrary GET requests overwrite an already-initialized non-loopback BaseURL.
	if strings.TrimSpace(cur.BaseURL) != "" && (!cur.BaseURLAuto || !isLoopbackBaseURL(cur.BaseURL)) {
		return cur
	}
	detected := detectRequestBaseURL(r)
	if detected == "" {
		return cur
	}
	if isLoopbackBaseURL(detected) && strings.TrimSpace(cur.BaseURL) != "" && !isLoopbackBaseURL(cur.BaseURL) {
		return cur
	}
	if strings.TrimRight(cur.BaseURL, "/") == detected {
		return cur
	}
	s.mwMu.Lock()
	defer s.mwMu.Unlock()
	latest, err := s.DB.GetMediaWarpSettings()
	if err != nil {
		return cur
	}
	if strings.TrimSpace(latest.BaseURL) != "" && (!latest.BaseURLAuto || !isLoopbackBaseURL(latest.BaseURL)) {
		return latest
	}
	if isLoopbackBaseURL(detected) && strings.TrimSpace(latest.BaseURL) != "" && !isLoopbackBaseURL(latest.BaseURL) {
		return latest
	}
	if s.restoring.Load() {
		return cur
	}
	if strings.TrimRight(latest.BaseURL, "/") != detected {
		latest.BaseURL = detected
		_ = s.DB.SaveMediaWarpSettings(latest)
	}
	return latest
}

func resolveMediaWarpPatchServers(patchRaw json.RawMessage, servers []store.MediaServer) json.RawMessage {
	if len(servers) == 0 || len(patchRaw) == 0 {
		return patchRaw
	}
	var patch map[string]json.RawMessage
	if err := json.Unmarshal(patchRaw, &patch); err != nil {
		return patchRaw
	}
	rawInsts, ok := patch["proxyInstances"]
	if !ok {
		return patchRaw
	}
	var insts []store.ProxyInstance
	if err := json.Unmarshal(rawInsts, &insts); err != nil || len(insts) == 0 {
		return patchRaw
	}
	byID := make(map[string]store.MediaServer, len(servers))
	for _, ms := range servers {
		if ms.ID != "" {
			byID[ms.ID] = ms
		}
	}
	changed := false
	for i := range insts {
		msID := strings.TrimSpace(insts[i].MediaServerID)
		if msID == "" {
			continue
		}
		ms, ok := byID[msID]
		if !ok || strings.TrimSpace(ms.Host) == "" {
			continue
		}
		up := strings.TrimSpace(insts[i].Upstream)
		if up == "" || store.ShouldPreserveURL(ms.Host, up) {
			insts[i].Upstream = ms.Host
			changed = true
		}
	}
	if !changed {
		return patchRaw
	}
	if newRaw, err := json.Marshal(insts); err == nil {
		patch["proxyInstances"] = newRaw
		if out, merr := json.Marshal(patch); merr == nil {
			return out
		}
	}
	return patchRaw
}

func mergeMediaWarpPatch(cur store.MediaWarpSettings, patchRaw json.RawMessage, allowPrivileged bool) (store.MediaWarpSettings, error) {
	baseJSON, err := json.Marshal(cur)
	if err != nil {
		return cur, err
	}
	var merged map[string]any
	if err := json.Unmarshal(baseJSON, &merged); err != nil {
		return cur, err
	}
	var patch map[string]any
	if err := json.Unmarshal(patchRaw, &patch); err != nil {
		return cur, fmt.Errorf("无效的 MediaWarp 配置参数：%w", err)
	}
	hasBaseURL := false
	hasBaseURLAuto := false
	for k, v := range patch {
		// Never allow clients/AI to overwrite the internal HMAC signSecret via partial patch.
		if strings.EqualFold(k, "signSecret") {
			continue
		}
		if !allowPrivileged && !isSafeMediaWarpKeyForAI(k) {
			return cur, fmt.Errorf("安全保护：禁止 AI 客户端修改 MediaWarp 特权字段（%s）", k)
		}
		if strings.EqualFold(k, "baseUrl") {
			hasBaseURL = true
		}
		if strings.EqualFold(k, "baseUrlAuto") {
			hasBaseURLAuto = true
		}
		for mk := range merged {
			if strings.EqualFold(mk, k) && mk != k {
				delete(merged, mk)
			}
		}
		merged[k] = v
	}
	outJSON, err := json.Marshal(merged)
	if err != nil {
		return cur, err
	}
	var out store.MediaWarpSettings
	if err := json.Unmarshal(outJSON, &out); err != nil {
		return cur, err
	}
	if store.ShouldPreserveURL(cur.ProxyUpstream, out.ProxyUpstream) {
		out.ProxyUpstream = cur.ProxyUpstream
	}
	if len(cur.ProxyInstances) > 0 && len(out.ProxyInstances) > 0 {
		prevByID := make(map[string]store.ProxyInstance, len(cur.ProxyInstances))
		for _, pi := range cur.ProxyInstances {
			if pi.ID != "" {
				prevByID[pi.ID] = pi
			}
		}
		for i := range out.ProxyInstances {
			if ppi, ok := prevByID[out.ProxyInstances[i].ID]; ok {
				if store.ShouldPreserveURL(ppi.Upstream, out.ProxyInstances[i].Upstream) {
					out.ProxyInstances[i].Upstream = ppi.Upstream
				}
			}
		}
	}
	if store.ShouldPreserveURL(cur.BaseURL, out.BaseURL) {
		out.BaseURL = cur.BaseURL
	}
	if hasBaseURL {
		trimVal := strings.TrimRight(strings.TrimSpace(out.BaseURL), "/")
		if trimVal == "" {
			out.BaseURL = ""
			out.BaseURLAuto = true
		} else {
			u, uerr := url.Parse(trimVal)
			if uerr != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				return cur, fmt.Errorf("对外服务地址必须以 http:// 或 https:// 开头且格式合法")
			}
			out.BaseURL = trimVal
			if !hasBaseURLAuto && trimVal != strings.TrimRight(strings.TrimSpace(cur.BaseURL), "/") {
				out.BaseURLAuto = false
			}
		}
	}
	if out.ImageMemMaxMB < 0 || out.ImageMemMaxMB > 1024 {
		return cur, fmt.Errorf("图片内存缓存上限须在 0–1024 MB 之间")
	}
	if out.SubtitleMemMaxMB < 0 || out.SubtitleMemMaxMB > 1024 {
		return cur, fmt.Errorf("字幕内存缓存上限须在 0–1024 MB 之间")
	}
	if out.ImageDiskMaxMB < 0 || out.ImageDiskMaxMB > 20480 {
		return cur, fmt.Errorf("图片磁盘缓存上限须在 0–20480 MB 之间")
	}
	if out.SubtitleDiskMaxMB < 0 || out.SubtitleDiskMaxMB > 20480 {
		return cur, fmt.Errorf("字幕磁盘缓存上限须在 0–20480 MB 之间")
	}
	if strings.TrimSpace(out.ProxyUpstream) != "" {
		if store.ContainsRedactedURLMarker(out.ProxyUpstream) {
			return cur, fmt.Errorf("播放反代上游地址包含无效脱敏占位符，请重新填写完整地址")
		}
		if err := validateSafeEndpointURL(out.ProxyUpstream, "播放反代上游地址"); err != nil {
			return cur, err
		}
	}
	for i, inst := range out.ProxyInstances {
		if strings.TrimSpace(inst.Upstream) != "" {
			if store.ContainsRedactedURLMarker(inst.Upstream) {
				return cur, fmt.Errorf("反代实例 #%d 上游地址包含无效脱敏占位符，请重新填写完整地址", i+1)
			}
			if err := validateSafeEndpointURL(inst.Upstream, fmt.Sprintf("反代实例 #%d 上游地址", i+1)); err != nil {
				return cur, err
			}
		}
	}
	out.SignSecret = cur.SignSecret
	return out, nil
}

func cloneExtraMap(src map[string]any) map[string]any {
	if src == nil {
		return nil
	}
	raw, err := json.Marshal(src)
	if err != nil {
		out := make(map[string]any, len(src))
		for k, v := range src {
			out[k] = v
		}
		return out
	}
	var dst map[string]any
	if json.Unmarshal(raw, &dst) != nil {
		out := make(map[string]any, len(src))
		for k, v := range src {
			out[k] = v
		}
		return out
	}
	return dst
}

func validatePluginEndpoints(id string, cfg map[string]any) error {
	if len(cfg) == 0 {
		return nil
	}
	strVals := func(keys ...string) []string {
		var out []string
		for _, want := range keys {
			for k, v := range cfg {
				if strings.EqualFold(k, want) {
					if s, ok := v.(string); ok {
						if t := strings.TrimSpace(s); t != "" {
							out = append(out, t)
						}
					}
				}
			}
		}
		return out
	}
	if id == "ext_zh" {
		for _, u := range strVals("aiBaseUrl", "ai_base_url", "metaAiBaseUrl", "meta_ai_base_url") {
			if !store.ContainsRedactedURLMarker(u) {
				if _, _, err := engine.ValidateAIBaseURL(u); err != nil {
					return err
				}
			}
		}
	}
	if id == "ext_src_tg" {
		for _, u := range strVals("tgBridgeUrl", "tg_bridge_url") {
			if !store.ContainsRedactedURLMarker(u) {
				if err := validateSafeEndpointURL(u, "Telegram Bridge 地址"); err != nil {
					return err
				}
			}
		}
	}
	if id == "ext_fnos" {
		for _, u := range strVals("host") {
			if !store.ContainsRedactedURLMarker(u) {
				if err := validateSafeEndpointURL(u, "飞牛影视地址"); err != nil {
					return err
				}
			}
		}
	}
	if strings.HasPrefix(id, "ext_src_") {
		for _, u := range strVals("baseUrl", "base_url") {
			if !store.ContainsRedactedURLMarker(u) {
				if err := validateSafeEndpointURL(u, "站点地址"); err != nil {
					return err
				}
			}
		}
		for _, u := range strVals("cfSolverUrl", "cf_solver_url") {
			if !store.ContainsRedactedURLMarker(u) {
				if err := validateSafeEndpointURL(u, "过盾服务地址"); err != nil {
					return err
				}
			}
		}
	}
	if strings.HasPrefix(id, "ext_src_") || strings.HasPrefix(id, "ext_meta_") || id == "ext_scrape" {
		for _, u := range strVals("proxyUrl", "proxy_url") {
			if !store.ContainsRedactedURLMarker(u) {
				if _, err := store.ValidateProxyURL(u); err != nil {
					return fmt.Errorf("插件代理地址无效：%w", err)
				}
			}
		}
	}
	if id == "ext_meta_tmdb" || id == "ext_scrape" {
		for _, u := range strVals("tmdbApiBaseUrl", "tmdb_api_base_url", "apiBaseUrl") {
			if !store.ContainsRedactedURLMarker(u) {
				if _, err := store.ValidateTMDBEndpointURL(u); err != nil {
					return err
				}
			}
		}
		for _, u := range strVals("tmdbImgBaseUrl", "tmdb_img_base_url", "imgBaseUrl") {
			if !store.ContainsRedactedURLMarker(u) {
				if _, err := store.ValidateTMDBEndpointURL(u); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func validateMediaWarpCacheDir(cacheDir, dataDir string) error {
	raw := strings.TrimSpace(cacheDir)
	if raw == "" {
		return nil
	}
	normSlash := strings.ReplaceAll(raw, "\\", "/")
	for _, seg := range strings.Split(normSlash, "/") {
		if seg == ".." {
			return fmt.Errorf("缓存目录不能包含非法路径穿越段（..）")
		}
	}
	clean := filepath.Clean(raw)
	if abs, err := filepath.Abs(clean); err == nil {
		clean = abs
	}
	realCache := resolvePathForContainment(clean)
	if realCache == string(filepath.Separator) || (len(realCache) <= 3 && strings.HasSuffix(realCache, ":\\")) {
		return fmt.Errorf("缓存目录不能设为系统根目录")
	}
	if strings.TrimSpace(dataDir) != "" {
		absData := resolvePathForContainment(dataDir)
		if realCache == absData {
			return fmt.Errorf("缓存目录不能直接指向数据根目录，请使用子目录")
		}
		if rel, rerr := filepath.Rel(realCache, absData); rerr == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return fmt.Errorf("缓存目录不能设为数据目录的上级目录")
		}
		backupsDir := filepath.Join(absData, "backups")
		if rel, rerr := filepath.Rel(backupsDir, realCache); rerr == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return fmt.Errorf("缓存目录不能指向备份目录")
		}
	}
	slashLow := strings.ToLower(filepath.ToSlash(realCache))
	for _, bad := range []string{"/etc", "/proc", "/sys", "/root", "/bin", "/sbin", "/usr", "/var/run", "/boot", "/dev"} {
		if slashLow == bad || strings.HasPrefix(slashLow, bad+"/") {
			return fmt.Errorf("缓存目录不能指向系统敏感目录：%s", bad)
		}
	}
	return nil
}

func cacheScopeLabel(scope string) string {
	switch strings.ToLower(strings.TrimSpace(scope)) {
	case "image", "images":
		return "图片"
	case "subtitle", "subtitles", "sub":
		return "字幕"
	default:
		return "全部"
	}
}

func resolvePathForContainment(p string) string {
	clean := filepath.Clean(p)
	if abs, err := filepath.Abs(clean); err == nil {
		clean = abs
	}
	if realPath, err := filepath.EvalSymlinks(clean); err == nil {
		return filepath.Clean(realPath)
	}
	var suffix []string
	cur := clean
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return clean
		}
		suffix = append(suffix, filepath.Base(cur))
		if realParent, err := filepath.EvalSymlinks(parent); err == nil {
			out := realParent
			for i := len(suffix) - 1; i >= 0; i-- {
				out = filepath.Join(out, suffix[i])
			}
			return filepath.Clean(out)
		}
		cur = parent
	}
}

func isStrictSubdir(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func (s *Server) clearPipelineOutput(ctx context.Context, actor, actorKind, id string) (int, error) {
	p, err := s.DB.GetPipeline(id)
	if err != nil {
		return 0, err
	}
	if !engine.PipelineHasEnabledStrm(p) {
		return 0, fmt.Errorf("安全保护：仅包含启用 STRM 生成模块的任务允许清空输出目录")
	}
	if s.Runner != nil && s.Runner.IsRunning(id) {
		return 0, fmt.Errorf("任务正在运行中，请先停止后再清空输出目录")
	}
	rawTargets := engine.CollectPipelineStrmOutputs(p)
	seenTargetDir := make(map[string]bool, len(rawTargets))
	targets := make([]engine.StrmOutputTarget, 0, len(rawTargets))
	for _, tgt := range rawTargets {
		dk := tgt.StorageID + "|" + tgt.Path
		if seenTargetDir[dk] {
			continue
		}
		seenTargetDir[dk] = true
		targets = append(targets, tgt)
	}
	if len(targets) == 0 {
		return 0, fmt.Errorf("安全保护：未找到可清空的 STRM 输出目录")
	}
	// Fail-closed preflight: never wipe a storage root directory or DataDir.
	absDataDir, _ := filepath.Abs(s.DataDir)
	for _, tgt := range targets {
		if hasDotDotSegment(tgt.Path) {
			return 0, fmt.Errorf("安全保护：输出目录包含非法穿越段（%s）", tgt.Path)
		}
		cleanP := path.Clean("/" + strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(tgt.Path), "\\", "/"), "/"))
		if cleanP == "/" || cleanP == "." || cleanP == "" {
			return 0, fmt.Errorf("安全保护：禁止清空存储根目录（storage=%s）", tgt.StorageID)
		}
		if st, serr := s.DB.GetStorage(tgt.StorageID, true); serr == nil && st.DriverType == "local" {
			absRoot, aerr := filepath.Abs(st.Config.RootPath)
			localDir, jerr := storage.SafeJoin(st.Config.RootPath, cleanP)
			if aerr != nil || jerr != nil {
				return 0, fmt.Errorf("安全保护：无法解析本地输出目录（%s）", cleanP)
			}
			absLocal, _ := filepath.Abs(localDir)
			if absLocal == absRoot {
				return 0, fmt.Errorf("安全保护：禁止清空本地存储根目录")
			}
			if absDataDir != "" {
				realDataDir := resolvePathForContainment(absDataDir)
				realMediaDir := resolvePathForContainment(filepath.Join(absDataDir, "media"))
				realLocal := resolvePathForContainment(absLocal)
				if rel1, rerr := filepath.Rel(absLocal, absDataDir); rerr == nil && (rel1 == "." || (rel1 != ".." && !strings.HasPrefix(rel1, ".."+string(filepath.Separator)))) {
					return 0, fmt.Errorf("安全保护：禁止清空包含程序数据目录的路径")
				}
				if rel1r, rerr := filepath.Rel(realLocal, realDataDir); rerr == nil && (rel1r == "." || (rel1r != ".." && !strings.HasPrefix(rel1r, ".."+string(filepath.Separator)))) {
					return 0, fmt.Errorf("安全保护：禁止清空包含程序数据目录的路径")
				}
				inDataDir := false
				if rel2, rerr := filepath.Rel(absDataDir, absLocal); rerr == nil && (rel2 == "." || (rel2 != ".." && !strings.HasPrefix(rel2, ".."+string(filepath.Separator)))) {
					inDataDir = true
				}
				if rel2r, rerr := filepath.Rel(realDataDir, realLocal); rerr == nil && (rel2r == "." || (rel2r != ".." && !strings.HasPrefix(rel2r, ".."+string(filepath.Separator)))) {
					inDataDir = true
				}
				if inDataDir {
					if realLocal == realDataDir || !isStrictSubdir(realMediaDir, realLocal) {
						return 0, fmt.Errorf("安全保护：禁止清空程序数据目录")
					}
				}
			}
		}
	}
	totalRemoved := 0
	safeID := strings.NewReplacer("/", "_", "\\", "_", "..", "_").Replace(id)
	for _, tgt := range targets {
		st, err := s.DB.GetStorage(tgt.StorageID, true)
		if err != nil {
			return totalRemoved, err
		}
		drv, err := storage.OpenDriverWithDB(s.DB, st)
		if err != nil {
			return totalRemoved, err
		}
		items, err := drv.List(ctx, tgt.Path)
		if err != nil {
			return totalRemoved, err
		}
		paths := make([]string, 0, len(items))
		for _, it := range items {
			paths = append(paths, it.Path)
		}
		if len(paths) > 0 {
			if err := drv.Remove(ctx, paths); err != nil {
				return totalRemoved, err
			}
			s.invalidateFSListCache(tgt.StorageID)
			totalRemoved += len(paths)
		}
		if st.DriverType == "local" {
			if localDir, serr := storage.SafeJoin(st.Config.RootPath, tgt.Path); serr == nil {
				_ = os.Remove(filepath.Join(localDir, "strm_protection_state.json"))
				_ = os.Remove(filepath.Join(localDir, ".cirro_protect_"+safeID+".json"))
				if matches, gerr := filepath.Glob(filepath.Join(localDir, ".cirro_protect_"+safeID+"_*.json")); gerr == nil {
					for _, mf := range matches {
						_ = os.Remove(mf)
					}
				}
			}
		}
	}
	_ = s.DB.ClearPipelineFileStates(id)
	if actor == "" {
		actor, actorKind = "我", "human"
	}
	_, _ = s.DB.RecordAuditAndUndo(actor, actorKind, "任务管理", fmt.Sprintf("清空了「%s」输出目录（%d 项）", p.Name, totalRemoved), "pipeline.clear_output", nil)
	return totalRemoved, nil
}
