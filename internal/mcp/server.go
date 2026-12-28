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
	"net/url"
	"os"
	"strings"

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
}

func NewServer(reg *bus.Registry, db *store.DB) *Server {
	return &Server{bus: reg, db: db, version: "2.0.0"}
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
	ID      any             `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type rpcResp struct {
	JSONRPC string    `json:"jsonrpc"`
	ID      any       `json:"id"`
	Result  any       `json:"result,omitempty"`
	Error   *rpcError `json:"error,omitempty"`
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

func (s *Server) HandleRPC(ctx context.Context, p bus.Principal, raw []byte) []byte {
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err != nil {
		out, _ := json.Marshal(rpcResp{JSONRPC: "2.0", Error: &rpcError{Code: -32700, Message: "parse error"}})
		return out
	}
	_, hasID := probe["id"]
	var req rpcReq
	if err := json.Unmarshal(raw, &req); err != nil {
		out, _ := json.Marshal(rpcResp{JSONRPC: "2.0", Error: &rpcError{Code: -32700, Message: "parse error"}})
		return out
	}
	if req.JSONRPC != "2.0" {
		out, _ := json.Marshal(rpcResp{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32600, Message: "invalid jsonrpc version"}})
		return out
	}
	if strings.TrimSpace(req.Method) == "" {
		out, _ := json.Marshal(rpcResp{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32600, Message: "empty method"}})
		return out
	}
	// JSON-RPC 2.0 notifications (absent "id" member) must not emit a response payload.
	if !hasID {
		return nil
	}
	res, err := s.dispatch(ctx, p, req)
	resp := rpcResp{JSONRPC: "2.0", ID: req.ID}
	if err != nil {
		code := -32000
		if se, ok := err.(*rpcStatusError); ok {
			code = se.code
		}
		resp.Error = &rpcError{Code: code, Message: err.Error()}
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
			return nil, fmt.Errorf("unknown prompt: %s", params.Name)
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
		return s.db.ListMediaAssets("", "")
	case "cirro://mediawarp/stats":
		mw, err := s.db.GetMediaWarpSettings()
		if err != nil {
			return nil, err
		}
		mw.SignSecret = ""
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
				"lastError":           sub.LastError,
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

func isAllowedMCPOrigin(origin, reqHost string) bool {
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
	return normHost(u.Host, u.Scheme) == normHost(reqHost, u.Scheme)
}

// ServeStdio runs the MCP server over stdin/stdout JSON-RPC lines.
func (s *Server) ServeStdio(ctx context.Context, r io.Reader, w io.Writer) error {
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
				errResp, _ := json.Marshal(rpcResp{JSONRPC: "2.0", Error: &rpcError{Code: -32700, Message: "request line exceeds 4MB limit"}})
				if _, werr := fmt.Fprintf(w, "%s\n", errResp); werr != nil {
					return werr
				}
				continue
			}
			trimmed := bytes.TrimSpace(msg.line)
			if len(trimmed) == 0 {
				continue
			}
			resp := s.HandleRPC(ctx, bus.AdminPrincipal(), trimmed)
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
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		if !isAllowedMCPOrigin(origin, r.Host) {
			http.Error(w, "forbidden origin", http.StatusForbidden)
			return
		}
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
		http.Error(w, "unauthorized MCP token", http.StatusUnauthorized)
		return
	}
	token := strings.TrimSpace(authHeader[7:])
	if token == "" {
		http.Error(w, "unauthorized MCP token", http.StatusUnauthorized)
		return
	}
	client, ok := s.db.AuthenticateMcpToken(token)
	if !ok {
		http.Error(w, "unauthorized MCP token", http.StatusUnauthorized)
		return
	}
	p := bus.Principal{ID: client.ID, Name: client.Name, Kind: "ai", Perms: client.Perms}
	if r.ContentLength > 4<<20 {
		http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4<<20)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "read error", http.StatusBadRequest)
		return
	}
	resp := s.HandleRPC(r.Context(), p, body)
	if len(resp) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(resp)
}
