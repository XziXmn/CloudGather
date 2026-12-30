package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/bus"
	"github.com/XziXmn/CloudGather/v2/internal/engine"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

// Server exposes the unified capability bus over MCP JSON-RPC 2.0 (stdio & Streamable HTTP).
type Server struct {
	bus           *bus.Registry
	db            *store.DB
	statsProvider func() any
	version       string
	httpSem       chan struct{}
	authFailMu    sync.Mutex
	authFails     map[string][]time.Time
	rpcTimeout    time.Duration
}

const (
	defaultMCPHTTPConcurrency = 16
	defaultMCPAuthFailWindow  = time.Minute
	defaultMCPAuthFailMax     = 20
	defaultMCPAuthFailMaxIPs  = 2048
	defaultMCPRPCTimeout      = 60 * time.Second
)

func NewServer(reg *bus.Registry, db *store.DB) *Server {
	return &Server{
		bus:        reg,
		db:         db,
		version:    "2.0.0",
		httpSem:    make(chan struct{}, defaultMCPHTTPConcurrency),
		authFails:  make(map[string][]time.Time),
		rpcTimeout: defaultMCPRPCTimeout,
	}
}

func (s *Server) pruneAuthFailsLocked(ip string, now time.Time) []time.Time {
	cutoff := now.Add(-defaultMCPAuthFailWindow)
	arr := s.authFails[ip]
	if len(arr) == 0 {
		return nil
	}
	keep := arr[:0]
	for _, ts := range arr {
		if ts.After(cutoff) {
			keep = append(keep, ts)
		}
	}
	if len(keep) == 0 {
		delete(s.authFails, ip)
		return nil
	}
	s.authFails[ip] = keep
	return keep
}

func (s *Server) isAuthRateLimited(ip string, now time.Time) bool {
	s.authFailMu.Lock()
	defer s.authFailMu.Unlock()
	if s.authFails == nil {
		return false
	}
	return len(s.pruneAuthFailsLocked(ip, now)) >= defaultMCPAuthFailMax
}

func (s *Server) recordAuthFailure(ip string, now time.Time) {
	s.authFailMu.Lock()
	defer s.authFailMu.Unlock()
	if s.authFails == nil {
		s.authFails = make(map[string][]time.Time)
	}
	if len(s.authFails) >= defaultMCPAuthFailMaxIPs {
		for k := range s.authFails {
			s.pruneAuthFailsLocked(k, now)
		}
		if len(s.authFails) >= defaultMCPAuthFailMaxIPs {
			// Prefer evicting unbanned entries so attackers cannot flush banned IPs by rotating addresses.
			var evictKey string
			var oldestTS time.Time
			var fallbackKey string
			var fallbackTS time.Time
			for k, arr := range s.authFails {
				ts := time.Time{}
				if len(arr) > 0 {
					ts = arr[len(arr)-1]
				}
				if fallbackKey == "" || ts.Before(fallbackTS) {
					fallbackKey, fallbackTS = k, ts
				}
				if len(arr) < defaultMCPAuthFailMax && (evictKey == "" || ts.Before(oldestTS)) {
					evictKey, oldestTS = k, ts
				}
			}
			if evictKey != "" {
				delete(s.authFails, evictKey)
			} else if fallbackKey != "" {
				delete(s.authFails, fallbackKey)
			}
		}
	}
	cur := s.pruneAuthFailsLocked(ip, now)
	s.authFails[ip] = append(cur, now)
}

func (s *Server) clearAuthFailure(ip string) {
	s.authFailMu.Lock()
	delete(s.authFails, ip)
	s.authFailMu.Unlock()
}

// ResetAuthFails clears all tracked MCP authentication failure buckets (e.g. after backup restore).
func (s *Server) ResetAuthFails() {
	s.authFailMu.Lock()
	s.authFails = make(map[string][]time.Time)
	s.authFailMu.Unlock()
}

func normalizeMCPRateLimitIP(raw string) string {
	s := strings.Trim(strings.TrimSpace(raw), "[]")
	if addr, err := netip.ParseAddr(s); err == nil {
		addr = addr.Unmap()
		if addr.Is6() {
			if p, perr := addr.Prefix(64); perr == nil {
				return p.String()
			}
		}
		return addr.String()
	}
	return s
}

func mcpClientIP(r *http.Request) string {
	remoteHost := r.RemoteAddr
	if host, _, serr := net.SplitHostPort(r.RemoteAddr); serr == nil && host != "" {
		remoteHost = host
	}
	trimmed := strings.Trim(remoteHost, "[]")
	if isMCPTrustedProxyIP(net.ParseIP(trimmed)) {
		if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
			parts := strings.Split(xff, ",")
			for i := len(parts) - 1; i >= 0; i-- {
				cand := strings.Trim(strings.TrimSpace(parts[i]), "[]")
				if cand == "" {
					continue
				}
				if ip := net.ParseIP(cand); ip == nil {
					return normalizeMCPRateLimitIP(remoteHost)
				} else if !isMCPTrustedProxyIP(ip) {
					return normalizeMCPRateLimitIP(cand)
				}
			}
		}
	}
	return normalizeMCPRateLimitIP(remoteHost)
}

// SetVersion injects the host application version reported in MCP initialize.
func (s *Server) SetVersion(v string) {
	if strings.TrimSpace(v) != "" {
		s.version = strings.TrimSpace(v)
	}
}

// SetMediaWarpStatsProvider attaches a live runtime stats provider for cirro://mediawarp/stats.
func (s *Server) SetMediaWarpStatsProvider(fn func() any) {
	s.statsProvider = fn
}

type rpcReq struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type rpcResp struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcStatusError struct {
	code int
	msg  string
}

func (e *rpcStatusError) Error() string { return e.msg }

const maxMCPBatchSize = 32

func isValidRPCID(raw json.RawMessage) bool {
	t := bytes.TrimSpace(raw)
	if len(t) == 0 || !json.Valid(t) {
		return false
	}
	if bytes.Equal(t, []byte("null")) {
		return true
	}
	switch t[0] {
	case '"', '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		return true
	default:
		return false
	}
}

func marshalRPCError(id json.RawMessage, code int, msg string) []byte {
	safeID := json.RawMessage("null")
	if isValidRPCID(id) {
		safeID = bytes.TrimSpace(id)
	}
	out, _ := json.Marshal(rpcResp{JSONRPC: "2.0", ID: safeID, Error: &rpcError{Code: code, Message: msg}})
	return out
}

func (s *Server) HandleRPC(ctx context.Context, p bus.Principal, raw []byte) []byte {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > 0 && trimmed[0] == '[' {
		var batch []json.RawMessage
		if err := json.Unmarshal(trimmed, &batch); err != nil {
			return marshalRPCError(nil, -32700, "parse error")
		}
		if len(batch) == 0 {
			return marshalRPCError(nil, -32600, "empty batch")
		}
		if len(batch) > maxMCPBatchSize {
			return marshalRPCError(nil, -32600, fmt.Sprintf("batch size exceeds limit (%d)", maxMCPBatchSize))
		}
		resps := make([]json.RawMessage, 0, len(batch))
		for _, item := range batch {
			if ctx.Err() != nil {
				resps = append(resps, marshalRPCError(nil, -32000, "request timeout or cancelled"))
				break
			}
			if out := s.handleSingleRPC(ctx, p, item); len(out) > 0 {
				resps = append(resps, out)
			}
		}
		if len(resps) == 0 {
			return nil
		}
		out, _ := json.Marshal(resps)
		return out
	}
	return s.handleSingleRPC(ctx, p, trimmed)
}

func (s *Server) handleSingleRPC(ctx context.Context, p bus.Principal, raw []byte) []byte {
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err != nil || probe == nil {
		return marshalRPCError(nil, -32700, "parse error")
	}
	rawID, hasID := probe["id"]
	if hasID && !isValidRPCID(rawID) {
		return marshalRPCError(nil, -32600, "invalid request id")
	}
	var req rpcReq
	if err := json.Unmarshal(raw, &req); err != nil {
		return marshalRPCError(nil, -32700, "parse error")
	}
	if req.JSONRPC != "2.0" {
		return marshalRPCError(req.ID, -32600, "invalid jsonrpc version")
	}
	if strings.TrimSpace(req.Method) == "" {
		return marshalRPCError(req.ID, -32600, "empty method")
	}
	// JSON-RPC 2.0 notifications (absent "id" member) must not emit a response payload.
	if !hasID {
		return nil
	}
	safeID := json.RawMessage(bytes.TrimSpace(rawID))
	res, err := s.dispatch(ctx, p, req)
	resp := rpcResp{JSONRPC: "2.0", ID: safeID}
	if err != nil {
		code := -32000
		if se, ok := err.(*rpcStatusError); ok {
			code = se.code
		}
		resp.Error = &rpcError{Code: code, Message: engine.SanitizeErrForLog(err)}
	} else {
		resp.Result = res
	}
	out, _ := json.Marshal(resp)
	return out
}

func (s *Server) dispatch(ctx context.Context, p bus.Principal, req rpcReq) (any, error) {
	switch req.Method {
	case "initialize":
		return map[string]any{
			"protocolVersion": "2025-03-26",
			"serverInfo":      map[string]string{"name": "cirro", "version": s.version},
			"capabilities": map[string]any{
				"tools":     map[string]any{},
				"resources": map[string]any{},
				"prompts":   map[string]any{},
			},
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "notifications/initialized":
		return map[string]any{}, nil
	case "tools/list":
		ops := s.bus.List()
		tools := make([]map[string]any, 0, len(ops))
		for _, op := range ops {
			if !p.HasPerm(op.Perm) {
				continue
			}
			if op.HumanOnly && p.Kind != "human" && p.Kind != "system" {
				continue
			}
			if op.ID == "audit.undo" && !p.HasPerm(bus.PermRun) && !p.HasPerm(bus.PermConfig) && !p.HasPerm(bus.PermClean) {
				continue
			}
			tools = append(tools, map[string]any{
				"name":        strings.ReplaceAll(op.ID, ".", "_"),
				"description": fmt.Sprintf("[%s] %s", op.Perm, op.Summary),
				"inputSchema": op.InputSchema,
			})
		}
		return map[string]any{"tools": tools}, nil
	case "tools/call":
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return nil, &rpcStatusError{code: -32602, msg: "invalid tool call params: " + err.Error()}
		}
		opID := params.Name
		if _, ok := s.bus.Get(opID); !ok {
			found := false
			for _, op := range s.bus.List() {
				if strings.ReplaceAll(op.ID, ".", "_") == params.Name {
					opID = op.ID
					found = true
					break
				}
			}
			if !found {
				return nil, &rpcStatusError{code: -32602, msg: fmt.Sprintf("unknown tool: %s", params.Name)}
			}
		}
		data, err := s.bus.Call(ctx, p, opID, params.Arguments)
		if err != nil {
			return map[string]any{
				"isError": true,
				"content": []map[string]string{{"type": "text", "text": engine.SanitizeErrForLog(err)}},
			}, nil
		}
		txt, _ := json.MarshalIndent(data, "", "  ")
		return map[string]any{
			"content": []map[string]string{{"type": "text", "text": string(txt)}},
		}, nil
	case "resources/list":
		if !p.HasPerm(bus.PermRead) {
			return nil, fmt.Errorf("permission denied: requires read")
		}
		return map[string]any{
			"resources": []map[string]string{
				{"uri": "cirro://overview/pulse", "name": "运行概览", "description": "任务活跃数、存储健康与 MediaWarp 状态"},
				{"uri": "cirro://storages/pool", "name": "存储列表", "description": "已连接存储状态与延时"},
				{"uri": "cirro://pipelines/issues", "name": "异常任务", "description": "离线与失败任务摘要"},
				{"uri": "cirro://library/audit", "name": "媒体库巡检", "description": "缺集、重片与失效 STRM 链接摘要"},
				{"uri": "cirro://mediawarp/stats", "name": "MediaWarp 状态", "description": "302 缓存命中率、图片/字幕缓存与反代运行态"},
				{"uri": "cirro://subscriptions/active", "name": "活跃订阅摘要", "description": "当前追更中、缺集告警与洗版升级订阅摘要（仅云盘三通道）"},
				{"uri": "cirro://subscriptions/candidates", "name": "待裁决订阅候选", "description": "needs_ai_review / pending_approval 的待人工或 AI 裁决候选列表"},
			},
		}, nil
	case "resources/read":
		if !p.HasPerm(bus.PermRead) {
			return nil, fmt.Errorf("permission denied: requires read")
		}
		var params struct {
			URI string `json:"uri"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return nil, &rpcStatusError{code: -32602, msg: "invalid resource read params: " + err.Error()}
		}
		payload, err := s.readResource(params.URI)
		if err != nil {
			return nil, &rpcStatusError{code: -32002, msg: err.Error()}
		}
		txt, _ := json.Marshal(payload)
		return map[string]any{
			"contents": []map[string]string{{"uri": params.URI, "mimeType": "application/json", "text": string(txt)}},
		}, nil
	case "prompts/list":
		if !p.HasPerm(bus.PermRead) {
			return nil, fmt.Errorf("permission denied: requires read")
		}
		return map[string]any{
			"prompts": []map[string]string{
				{"name": "diagnose_failed_runs", "description": "分析失败或离线任务并给出修复建议"},
				{"name": "organize_messy_directory", "description": "识别乱名影视目录并预览批量重命名方案"},
				{"name": "audit_media_library", "description": "巡检本地媒体库缺集、重片与死链 STRM"},
				{"name": "review_subscription_candidates", "description": "依据规则组与云盘三通道（转存/离线/秒传）裁决待确认订阅候选"},
			},
		}, nil
	case "prompts/get":
		if !p.HasPerm(bus.PermRead) {
			return nil, fmt.Errorf("permission denied: requires read")
		}
		var params struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return nil, &rpcStatusError{code: -32602, msg: "invalid prompt params: " + err.Error()}
		}
		msg := ""
		switch params.Name {
		case "diagnose_failed_runs":
			msg = "请依次调用 runs_list、logs_list 和 storage_list，排查失败或离线任务的根因并给出最小修复方案。"
		case "organize_messy_directory":
			msg = "请先调用 fs_list 浏览目标目录，再调用 fs_identify 识别影片信息，最后调用 fs_rename_preview 展示前后对比，经确认后调用 fs_rename_apply。"
		case "audit_media_library":
			msg = "请调用 library_audit 扫描本地媒体库并汇总缺集、重片、失效 STRM 链接与未识别项的整理建议。"
		case "review_subscription_candidates":
			msg = "请先读取 cirro://subscriptions/active 与 cirro://subscriptions/candidates，并调用 sub_rules_list 核对生效规则组；严格限定云盘三通道（分享转存/磁力离线/秒传，秒传未命中绝不实传），对比画质/字幕/洗版优先级后给出批准或忽略建议。"
		default:
			return nil, &rpcStatusError{code: -32602, msg: fmt.Sprintf("unknown prompt: %s", params.Name)}
		}
		return map[string]any{
			"description": params.Name,
			"messages": []map[string]any{
				{"role": "user", "content": map[string]string{"type": "text", "text": msg}},
			},
		}, nil
	default:
		return nil, &rpcStatusError{code: -32601, msg: fmt.Sprintf("method not found: %s", req.Method)}
	}
}

func (s *Server) readResource(uri string) (any, error) {
	switch uri {
	case "cirro://overview/pulse":
		ps, _ := s.db.ListPipelines()
		st, _ := s.db.ListStorages(false)
		active := 0
		errored := 0
		for _, pl := range ps {
			if pl.Status == "running" {
				active++
			} else if pl.Status == "error" || pl.Status == "offline" {
				errored++
			}
		}
		onlineSt := 0
		for _, sg := range st {
			if sg.Status == "online" {
				onlineSt++
			}
		}
		res := map[string]any{
			"tasks":          len(ps),
			"activeTasks":    active,
			"erroredTasks":   errored,
			"storages":       len(st),
			"onlineStorages": onlineSt,
		}
		if s.statsProvider != nil {
			res["mediawarp"] = s.statsProvider()
		}
		return res, nil
	case "cirro://storages/pool":
		return s.db.ListStorages(false)
	case "cirro://pipelines/issues":
		ps, _ := s.db.ListPipelines()
		out := make([]store.Pipeline, 0)
		for _, p := range ps {
			if p.Status == "error" || p.Status == "offline" {
				out = append(out, store.MaskPipelineSecrets(p))
			}
		}
		return out, nil
	case "cirro://library/audit":
		assets, err := s.db.ListMediaAssets("", "")
		for i := range assets {
			assets[i].StrmTarget = store.SanitizeURLSecrets(assets[i].StrmTarget)
		}
		return assets, err
	case "cirro://mediawarp/stats":
		mw, err := s.db.GetMediaWarpSettings()
		if err != nil {
			return nil, err
		}
		mw.SignSecret = ""
		mw.BaseURL = store.SanitizeURLSecrets(mw.BaseURL)
		mw.ProxyUpstream = store.SanitizeURLSecrets(mw.ProxyUpstream)
		for i := range mw.ProxyInstances {
			mw.ProxyInstances[i].Upstream = store.SanitizeURLSecrets(mw.ProxyInstances[i].Upstream)
		}
		if s.statsProvider != nil {
			return map[string]any{"stats": s.statsProvider(), "settings": mw}, nil
		}
		return mw, nil
	case "cirro://subscriptions/active":
		subs, err := s.db.ListSubscriptions()
		if err != nil {
			return nil, err
		}
		out := make([]map[string]any, 0, len(subs))
		for _, sub := range subs {
			if sub.Status == "completed" {
				continue
			}
			out = append(out, map[string]any{
				"id":                  sub.ID,
				"title":               sub.Title,
				"mediaType":           sub.MediaType,
				"seasonNum":           sub.SeasonNum,
				"status":              sub.Status,
				"windowState":         sub.WindowState,
				"autoMode":            sub.AutoMode,
				"routingPolicy":       sub.RoutingPolicy,
				"startEpisode":        sub.StartEpisode,
				"totalEpisode":        sub.TotalEpisode,
				"lackEpisode":         sub.LackEpisode,
				"allowUpgrade":        sub.AllowUpgrade,
				"bestVersionFull":     sub.BestVersionFull,
				"currentPriority":     sub.CurrentPriority,
				"filterGroupIds":      sub.FilterGroupIDs,
				"sourceSites":         sub.SourceSites,
				"searchIntervalHours": sub.SearchIntervalHours,
				"nextCheckAt":         sub.NextCheckAt,
				"lastError":           store.SanitizeURLSecrets(sub.LastError),
			})
		}
		return out, nil
	case "cirro://subscriptions/candidates":
		subs, err := s.db.ListSubscriptions()
		if err != nil {
			return nil, err
		}
		out := make([]map[string]any, 0)
		for _, sub := range subs {
			cands, cerr := s.db.ListSubscriptionCandidates(sub.ID, "")
			if cerr != nil {
				continue
			}
			for _, c := range cands {
				if c.Status != "needs_ai_review" && c.Status != "pending_approval" {
					continue
				}
				out = append(out, map[string]any{
					"id":             c.ID,
					"subscriptionId": c.SubscriptionID,
					"subTitle":       sub.Title,
					"origin":         c.Origin,
					"kind":           c.Kind,
					"title":          c.Title,
					"url":            store.SanitizeURLSecrets(c.URL),
					"episodes":       c.Episodes,
					"qualityRank":    c.QualityRank,
					"hasZhSub":       c.HasZhSub,
					"confidence":     c.Confidence,
					"status":         c.Status,
					"decisionNote":   c.DecisionNote,
				})
			}
		}
		return out, nil
	default:
		return nil, fmt.Errorf("unknown resource: %s", uri)
	}
}

const maxMCPLineBytes = 4 * 1024 * 1024

type stdioLineMsg struct {
	line     []byte
	tooLarge bool
	err      error
}

func readBoundedLine(br *bufio.Reader, limit int) ([]byte, bool, error) {
	var buf bytes.Buffer
	tooLarge := false
	for {
		frag, err := br.ReadSlice('\n')
		if err == nil {
			if !tooLarge {
				if buf.Len()+len(frag) > limit {
					return nil, true, nil
				}
				buf.Write(frag)
			}
			return buf.Bytes(), tooLarge, nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			if !tooLarge {
				if buf.Len()+len(frag) > limit {
					tooLarge = true
					buf.Reset()
				} else {
					buf.Write(frag)
				}
			}
			continue
		}
		if !tooLarge && len(frag) > 0 {
			if buf.Len()+len(frag) > limit {
				tooLarge = true
				buf.Reset()
			} else {
				buf.Write(frag)
			}
		}
		if buf.Len() > 0 || tooLarge {
			if errors.Is(err, io.EOF) {
				return buf.Bytes(), tooLarge, nil
			}
		}
		return nil, false, err
	}
}

func isMCPTrustedProxyIP(ip net.IP) bool {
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

func isMCPRequestHTTPS(r *http.Request) bool {
	if r == nil {
		return false
	}
	if r.TLS != nil {
		return true
	}
	remoteHost := r.RemoteAddr
	if host, _, err := net.SplitHostPort(remoteHost); err == nil && host != "" {
		remoteHost = host
	}
	if !isMCPTrustedProxyIP(net.ParseIP(strings.Trim(remoteHost, "[]"))) {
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

func isAllowedMCPOrigin(origin, reqHost string, reqIsHTTPS bool) bool {
	u, err := url.Parse(strings.TrimSpace(origin))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return false
	}
	if extra := strings.TrimSpace(os.Getenv("CIRRO_CORS_ORIGINS")); extra != "" {
		normO := strings.TrimRight(strings.ToLower(strings.TrimSpace(origin)), "/")
		for _, item := range strings.Split(extra, ",") {
			if strings.TrimRight(strings.ToLower(strings.TrimSpace(item)), "/") == normO {
				return true
			}
		}
	}
	reqScheme := "http"
	if reqIsHTTPS {
		reqScheme = "https"
	}
	normHost := func(h, scheme string) string {
		host, port, err := net.SplitHostPort(h)
		if err != nil {
			host = strings.Trim(h, "[]")
			if scheme == "https" {
				port = "443"
			} else {
				port = "80"
			}
		}
		return strings.ToLower(strings.Trim(host, "[]")) + ":" + port
	}
	return u.Scheme == reqScheme && normHost(u.Host, u.Scheme) == normHost(reqHost, reqScheme)
}

// DefaultStdioPrincipal returns the default AI-scoped principal for stdio MCP sessions.
// Explicit human-only operations stay blocked unless the operator opts into AdminPrincipal.
func DefaultStdioPrincipal() bus.Principal {
	return bus.Principal{
		ID:    "stdio-mcp",
		Name:  "Stdio MCP",
		Kind:  "ai",
		Perms: []string{bus.PermRead, bus.PermRun, bus.PermConfig, bus.PermClean},
	}
}

// ServeStdio runs the MCP server over stdin/stdout JSON-RPC lines with default AI guardrails.
func (s *Server) ServeStdio(ctx context.Context, r io.Reader, w io.Writer) error {
	return s.ServeStdioWithPrincipal(ctx, DefaultStdioPrincipal(), r, w)
}

// ServeStdioWithPrincipal runs the MCP server over stdin/stdout JSON-RPC lines under principal p.
func (s *Server) ServeStdioWithPrincipal(ctx context.Context, p bus.Principal, r io.Reader, w io.Writer) error {
	ch := make(chan stdioLineMsg, 1)
	go func() {
		defer close(ch)
		br := bufio.NewReaderSize(r, 64*1024)
		for {
			line, tooLarge, err := readBoundedLine(br, maxMCPLineBytes)
			if err != nil && len(line) == 0 && !tooLarge {
				select {
				case ch <- stdioLineMsg{err: err}:
				case <-ctx.Done():
				}
				return
			}
			select {
			case ch <- stdioLineMsg{line: line, tooLarge: tooLarge, err: err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()

	for {
		select {
		case <-ctx.Done():
			return nil
		case msg, ok := <-ch:
			if !ok {
				return nil
			}
			if msg.err != nil && len(msg.line) == 0 && !msg.tooLarge {
				if errors.Is(msg.err, io.EOF) {
					return nil
				}
				return msg.err
			}
			if msg.tooLarge {
				errResp := marshalRPCError(nil, -32700, "request line exceeds 4MB limit")
				if _, werr := fmt.Fprintf(w, "%s\n", errResp); werr != nil {
					return werr
				}
				continue
			}
			trimmed := bytes.TrimSpace(msg.line)
			if len(trimmed) == 0 {
				continue
			}
			resp := s.HandleRPC(ctx, p, trimmed)
			if len(resp) == 0 {
				continue
			}
			if _, werr := fmt.Fprintf(w, "%s\n", resp); werr != nil {
				return werr
			}
			if msg.err != nil {
				if errors.Is(msg.err, io.EOF) {
					return nil
				}
				return msg.err
			}
		}
	}
}

// ServeHTTP exposes Streamable HTTP /mcp with Bearer token -> 4-level permission auth.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		if !isAllowedMCPOrigin(origin, r.Host, isMCPRequestHTTPS(r)) {
			http.Error(w, "forbidden origin", http.StatusForbidden)
			return
		}
	}
	clientIP := mcpClientIP(r)
	now := time.Now()
	if s.isAuthRateLimited(clientIP, now) {
		w.Header().Set("Retry-After", "60")
		http.Error(w, "too many authentication failures", http.StatusTooManyRequests)
		return
	}
	sys, err := s.db.GetSystemSettings()
	if err != nil {
		http.Error(w, "service unavailable", http.StatusServiceUnavailable)
		return
	}
	if !sys.McpEnabled {
		http.Error(w, "MCP service is disabled", http.StatusForbidden)
		return
	}
	authHeader := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(authHeader) < 7 || !strings.EqualFold(authHeader[:7], "Bearer ") {
		s.recordAuthFailure(clientIP, now)
		http.Error(w, "unauthorized MCP token", http.StatusUnauthorized)
		return
	}
	token := strings.TrimSpace(authHeader[7:])
	if token == "" {
		s.recordAuthFailure(clientIP, now)
		http.Error(w, "unauthorized MCP token", http.StatusUnauthorized)
		return
	}
	client, ok := s.db.AuthenticateMcpToken(token)
	if !ok {
		s.recordAuthFailure(clientIP, now)
		http.Error(w, "unauthorized MCP token", http.StatusUnauthorized)
		return
	}
	s.clearAuthFailure(clientIP)
	// Acquire concurrency slot only after auth succeeds so unauthenticated traffic cannot starve live clients.
	sem := s.httpSem
	if sem != nil {
		select {
		case sem <- struct{}{}:
			defer func() { <-sem }()
		default:
			http.Error(w, "too many concurrent MCP requests", http.StatusTooManyRequests)
			return
		}
	}
	p := bus.Principal{ID: client.ID, Name: client.Name, Kind: "ai", Perms: client.Perms}
	if r.ContentLength > 4<<20 {
		http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
		return
	}
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(15 * time.Second))
	r.Body = http.MaxBytesReader(w, r.Body, 4<<20)
	body, err := io.ReadAll(r.Body)
	_ = rc.SetReadDeadline(time.Time{})
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "read error", http.StatusBadRequest)
		return
	}
	timeout := s.rpcTimeout
	if timeout <= 0 {
		timeout = defaultMCPRPCTimeout
	}
	rpcCtx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	resp := s.HandleRPC(rpcCtx, p, body)
	if len(resp) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(resp)
}
