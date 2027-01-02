package api

import (
	"bytes"
	"container/list"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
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

	"github.com/XziXmn/CloudGather/v2/internal/bus"
	"github.com/XziXmn/CloudGather/v2/internal/engine"
	"github.com/XziXmn/CloudGather/v2/internal/mcp"
	"github.com/XziXmn/CloudGather/v2/internal/mediawarp"
	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	_ "github.com/XziXmn/CloudGather/v2/internal/slots/storage/providers/all"
	"github.com/XziXmn/CloudGather/v2/internal/store"
	"github.com/XziXmn/CloudGather/v2/internal/sub"
	"golang.org/x/net/proxy"
)

var AppVersion = "v0.1.0"

type sseSubscriber struct {
	ch           chan string
	sid          string
	kick         chan struct{}
	kicked       bool
	dropped      atomic.Bool
	droppedCount atomic.Int32
}

func (s *Server) kickSSEAll() {
	s.sseMu.Lock()
	defer s.sseMu.Unlock()
	for sub := range s.sseSubs {
		if sub.kick != nil && !sub.kicked {
			sub.kicked = true
			close(sub.kick)
		}
	}
}

func (s *Server) withShutdownCtx(parent context.Context) (context.Context, context.CancelFunc) {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	if s.shutdownCh == nil {
		return ctx, cancel
	}
	go func() {
		select {
		case <-s.shutdownCh:
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, cancel
}

func (s *Server) kickSSESession(sid string) {
	if sid == "" {
		return
	}
	s.sseMu.Lock()
	defer s.sseMu.Unlock()
	for sub := range s.sseSubs {
		if sub.sid == sid && sub.kick != nil && !sub.kicked {
			sub.kicked = true
			close(sub.kick)
		}
	}
}

func isCriticalSSEEvent(eventType string) bool {
	return eventType == "pipeline" || eventType == "run" || eventType == "subscription"
}

type loginFailState struct {
	count       int
	inflight    int
	lockedUntil time.Time
	lastFailAt  time.Time
}

// Server coordinates DB, Bus, Runner, Scheduler, MediaWarp, MCP and embedded Web UI.
type Server struct {
	DB          *store.DB
	Bus         *bus.Registry
	Runner      *engine.Runner
	Scheduler   *engine.Scheduler
	SubEngine   *sub.Engine
	MediaWarp   *mediawarp.Service
	MCP         *mcp.Server
	WebhookDisp *WebhookDispatcher
	AuthSess    *storage.AuthSessionManager
	DataDir     string
	WebFS       fs.FS
	Headless    bool

	sseMu        sync.Mutex
	sseSubs      map[*sseSubscriber]struct{}
	shutdownCh     chan struct{}
	shutdownOnce   sync.Once
	postProcWG     sync.WaitGroup
	postTrackMu    sync.RWMutex
	postTrackers   map[string]*CloudPostProgress
	postTrackOrder []string
	postRefreshAt  map[string]time.Time

	sessMu         sync.Mutex
	sessions       map[string]time.Time
	loginMu        sync.Mutex
	loginFails     map[string]loginFailState
	loginVerifySem chan struct{}
	whFailMu       sync.Mutex
	whFails        map[string][]time.Time
	backupRateMu   sync.Mutex
	lastAIBackupAt time.Time

	mwMu              sync.Mutex
	settingsMu        sync.Mutex
	msMu              sync.Mutex
	rewriteMu         sync.Mutex
	restoreMu         sync.Mutex
	restoring         atomic.Bool
	posterClientMu    sync.Mutex
	posterClients     map[string]*http.Client
	posterClientOrder []string
	posterCacheMu     sync.Mutex
	posterCache       map[string]*list.Element
	posterCacheList   *list.List
	posterCacheSz     int
	posterFlightMu    sync.Mutex
	posterFlight      map[string]*posterFlightCall

	fsListMu          sync.RWMutex
	fsListGlobalEpoch uint64
	fsListEpoch       map[string]uint64
	fsListCache       map[string]fsListCacheEntry
	fsListInflight    map[string]*fsListCall
}

type posterCacheNode struct {
	key   string
	entry posterCacheEntry
}

type posterCacheEntry struct {
	data        []byte
	contentType string
	expiresAt   time.Time
}

// SetHeadless disables listening socket side effects (for cli/mcp companion processes).
func (s *Server) SetHeadless(v bool) { s.Headless = v }

// BeginShutdown closes shutdownCh so active SSE streams disconnect immediately on shutdown.
func (s *Server) BeginShutdown() {
	s.shutdownOnce.Do(func() { close(s.shutdownCh) })
}

// NewServer wires every subsystem together cleanly.
func NewServer(db *store.DB, dataDir string, webFS fs.FS) *Server {
	return NewServerWithOptions(db, dataDir, webFS, false)
}

// NewServerWithOptions wires every subsystem; headless=true skips MediaWarp cache side effects
// for CLI, doctor, and MCP stdio companion processes.
func NewServerWithOptions(db *store.DB, dataDir string, webFS fs.FS, headless bool) *Server {
	s := &Server{
		DB:             db,
		Bus:            bus.NewRegistry(db),
		MediaWarp:      mediawarp.NewService(db),
		AuthSess:       storage.NewAuthSessionManager(),
		DataDir:        dataDir,
		WebFS:          webFS,
		Headless:       headless,
		sseSubs:        make(map[*sseSubscriber]struct{}),
		shutdownCh:     make(chan struct{}),
		sessions:       make(map[string]time.Time),
		loginFails:     make(map[string]loginFailState),
		whFails:        make(map[string][]time.Time),
		loginVerifySem: make(chan struct{}, 4),
	}
	s.MediaWarp.SetCacheDir(filepath.Join(dataDir, "mediawarp-cache"))
	if !headless {
		if mw, err := db.GetMediaWarpSettings(); err == nil {
			s.MediaWarp.ConfigureCaches(mw)
		}
	}
	s.Runner = engine.NewRunner(db, s.Broadcast)
	s.Scheduler = engine.NewScheduler(db, s.Runner)
	s.SubEngine = sub.NewEngine(db, s.Runner, func(st store.Storage) (storage.Driver, error) {
		return storage.OpenDriverWithDB(db, st)
	})
	s.SubEngine.SetPostIngestCallback(s.handleSubPostIngest)
	s.Scheduler.SetSubscriptionHooks(engine.SubscriptionHooks{
		CheckDue: s.SubEngine.RunDueChecks,
		PollOffline: func(ctx context.Context) {
			s.SubEngine.PollOfflineJobs(ctx)
			s.PollCloudOfflinePostJobs(ctx)
		},
		SyncSchedules:  s.SubEngine.SyncAllSchedules,
		HealthAudit:    s.SubEngine.RunHealthAudit,
		PollTGChannels: s.SubEngine.PollTGPublicChannels,
		AutoCheckin:    s.SubEngine.RunScheduledCheckins,
	})
	s.WebhookDisp = NewWebhookDispatcher(s.Runner)
	s.WebhookDisp.SetDB(s.DB)
	s.MCP = mcp.NewServer(s.Bus, db)
	s.MCP.SetVersion(AppVersion)
	s.MCP.SetMediaWarpStatsProvider(func() any { return s.MediaWarp.Stats() })
	s.registerBusOps()
	return s
}

// Broadcast pushes an SSE JSON event to all connected browsers.
// Critical lifecycle events evict one oldest buffered message on backpressure and flag resync.
func (s *Server) Broadcast(eventType string, payload any) {
	raw, err := json.Marshal(map[string]any{"type": eventType, "data": payload, "ts": time.Now().Unix()})
	if err != nil {
		return
	}
	msg := fmt.Sprintf("event: %s\ndata: %s\n\n", eventType, raw)
	critical := isCriticalSSEEvent(eventType)
	s.sseMu.Lock()
	defer s.sseMu.Unlock()
	for sub := range s.sseSubs {
		select {
		case sub.ch <- msg:
		default:
			if critical {
				select {
				case <-sub.ch:
				default:
				}
				select {
				case sub.ch <- msg:
					sub.dropped.Store(true)
					sub.droppedCount.Add(1)
				default:
					sub.dropped.Store(true)
					sub.droppedCount.Add(1)
				}
			} else {
				sub.dropped.Store(true)
				sub.droppedCount.Add(1)
			}
		}
	}
}

func (s *Server) registerBusOps() {
	// Register core operations exposed identically to MCP & REST/CLI.
	s.Bus.Register(bus.Operation{
		ID: "system.health", Domain: "system", Summary: "查看服务健康状态、任务数与 MediaWarp 统计", Perm: bus.PermRead,
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			ps, _ := s.DB.ListPipelines()
			st, _ := s.DB.ListStorages(false)
			sys, _ := s.DB.GetSystemSettings()
			return map[string]any{
				"version": AppVersion, "tasks": len(ps), "storages": len(st),
				"schedulerRunning": sys.SchedulerRunning, "mediawarp": s.MediaWarp.Stats(),
			}, nil
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "storage.list", Domain: "storage", Summary: "列出已配置的存储连接", Perm: bus.PermRead,
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			list, err := s.DB.ListStorages(false)
			if err != nil || p.Kind == "human" {
				return list, err
			}
			for i := range list {
				list[i].RootPath = ""
				list[i].Config.RootPath = ""
				list[i].Config.MountFile = ""
				list[i].Config.Username = ""
				list[i].LastError = store.SanitizeURLSecrets(list[i].LastError)
			}
			return list, nil
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "storage.drivers", Domain: "storage", Summary: "列出全部已支持的存储驱动与表单定义", Perm: bus.PermRead,
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			return storage.ListDrivers(), nil
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "modules.list", Domain: "pipeline", Summary: "列出全部可扩展任务执行模块目录", Perm: bus.PermRead,
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			return engine.ModuleCatalog(), nil
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "webhook.test", Domain: "webhook", Summary: "模拟测试外部 Webhook 通知内容与任务匹配结果（不实际执行任务）", Perm: bus.PermRead,
		InputSchema: json.RawMessage(`{"type":"object","properties":{"event":{"type":"string"},"path":{"type":"string"},"subpath":{"type":"string"},"pipelineId":{"type":"string"},"storageId":{"type":"string"},"name":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var wp WebhookPayload
			if err := json.Unmarshal(raw, &wp); err != nil {
				return nil, err
			}
			evLow := strings.ToLower(wp.Event + " " + wp.EventName + " " + wp.EventCategory)
			if p.Kind != "human" && strings.Contains(evLow, "delete") {
				return nil, fmt.Errorf("安全保护：非人类主体禁止模拟删除类 Webhook 事件（防探测本地 STRM 与远端路径）")
			}
			sys, _ := s.DB.GetSystemSettings()
			res := s.processWebhookPayload(ctx, sys, "", wp, true)
			if p.Kind != "human" {
				delete(res, "deletedTargets")
				delete(res, "failedTargets")
			}
			res["dryRun"] = true
			return res, nil
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "pipeline.list", Domain: "pipeline", Summary: "列出全部积木组合任务", Perm: bus.PermRead,
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			list, err := s.DB.ListPipelines()
			if err != nil {
				return nil, err
			}
			for i := range list {
				list[i] = store.MaskPipelineSecrets(list[i])
			}
			return list, nil
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "pipeline.run", Domain: "pipeline", Summary: "手动触发任务运行（支持指定子目录 subpath）", Perm: bus.PermRun,
		InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"string"},"subpath":{"type":"string"},"forceOverwrite":{"type":"boolean"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				ID             string `json:"id"`
				Subpath        string `json:"subpath"`
				ForceOverwrite bool   `json:"forceOverwrite"`
				Sync           bool   `json:"sync"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			if p.Kind != "human" {
				in.Sync = false
			}
			runCtx := context.Background()
			if in.Sync {
				runCtx = ctx
			}
			return s.Runner.Run(runCtx, in.ID, p.Kind, in.Subpath, in.ForceOverwrite, in.Sync)
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "workflow.schema", Domain: "pipeline", Summary: "获取 Workflow JSON v2 契约、节点挂件映射与标准示例（供 AI 编排）", Perm: bus.PermRead,
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			return engine.WorkflowSchemaSpec(), nil
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "pipeline.create", Domain: "pipeline", Summary: "创建或更新一条工作流任务（原生支持 Workflow v2 节点 I/O 与挂件）", Perm: bus.PermConfig,
		InputSchema: json.RawMessage(`{"type":"object","required":["name"],"properties":{"id":{"type":"string"},"name":{"type":"string"},"enabled":{"type":"boolean"},"scheduleMode":{"type":"string","enum":["interval","cron","watch","webhook"]},"cronExpr":{"type":"string"},"srcStorage":{"type":"string"},"srcPath":{"type":"string"},"dstStorage":{"type":"string"},"dstPath":{"type":"string"},"steps":{"type":"array","items":{"type":"string"}},"modules":{"type":"array","items":{"type":"object"}},"backup":{"type":"object"},"strm":{"type":"object"},"metadata":{"type":"object"},"refresh":{"type":"object"},"filter":{"type":"object"},"safety":{"type":"object"},"pluginOverrides":{"type":"object"},"workflow":{"type":"object","properties":{"version":{"type":"integer","enum":[2]},"nodes":{"type":"array","items":{"type":"object","required":["type"],"properties":{"id":{"type":"string"},"type":{"type":"string","enum":["file_sync","strm_gen","metadata_scrape","metadata_complete","metadata_zh","media_refresh"]},"enabled":{"type":"boolean"},"input":{"type":"object","properties":{"mode":{"type":"string","enum":["explicit","prev"]},"storageId":{"type":"string"},"path":{"type":"string"}}},"output":{"type":"object","properties":{"mode":{"type":"string","enum":["explicit","prev"]},"storageId":{"type":"string"},"path":{"type":"string"}}},"config":{"type":"object"},"modifiers":{"type":"array","items":{"type":"object","required":["type"],"properties":{"id":{"type":"string"},"type":{"type":"string","enum":["sidecar_sync","cover_extract","strm_rename","strm_rewrite","iso_compat","filename_fix","keyword_filter","rate_limit","source_cleanup"]},"enabled":{"type":"boolean"},"config":{"type":"object"}}}}}}}}}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in store.Pipeline
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			if strings.TrimSpace(in.Name) == "" {
				return nil, fmt.Errorf("任务名称不能为空")
			}
			if in.Workflow != nil {
				for i, n := range in.Workflow.Nodes {
					switch n.Type {
					case "file_sync", "strm_gen", "metadata_scrape", "metadata_complete", "metadata_zh", "media_refresh":
					default:
						return nil, fmt.Errorf("节点 #%d 类型非法：%s", i+1, n.Type)
					}
				}
			}
			var rawFields map[string]json.RawMessage
			_ = json.Unmarshal(raw, &rawFields)
			hasEnabled := false
			for k := range rawFields {
				if strings.EqualFold(k, "enabled") {
					hasEnabled = true
					break
				}
			}
			var prev *store.Pipeline
			if in.ID != "" {
				if pv, gerr := s.DB.GetPipeline(in.ID); gerr == nil {
					prev = &pv
				}
			}
			if prev == nil && !hasEnabled {
				in.Enabled = true
			}
			if p.Kind != "human" {
				sysCur, _ := s.DB.GetSystemSettings()
				if err := s.validatePipelineOutboundForAI(in, prev, sysCur); err != nil {
					return nil, err
				}
				if err := validatePipelineSafetyAndCleanForAI(in, prev, sysCur, principalHasPerm(p, bus.PermClean)); err != nil {
					return nil, err
				}
			}
			engine.SyncLegacyFieldsFromWorkflow(&in)
			saved, err := s.DB.SavePipeline(in)
			if err != nil {
				return nil, err
			}
			if !saved.Enabled && s.WebhookDisp != nil {
				s.WebhookDisp.CancelPipeline(saved.ID)
			}
			_ = s.Scheduler.Reload()
			masked := store.MaskPipelineSecrets(saved)
			s.Broadcast("pipeline", masked)
			_, _ = s.DB.RecordAuditAndUndo(p.Name, p.Kind, "任务调度", "保存了工作流「"+masked.Name+"」", "pipeline.create", nil)
			return masked, nil
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "pipeline.delete", Domain: "pipeline", Summary: "删除任务配置（保留已同步文件，支持一键撤销）", Perm: bus.PermConfig,
		InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			prev, err := s.DB.GetPipeline(in.ID)
			if err != nil {
				return nil, err
			}
			_ = s.Runner.Cancel(in.ID)
			if s.WebhookDisp != nil {
				s.WebhookDisp.CancelPipeline(in.ID)
			}
			if err := s.DB.DeletePipeline(in.ID); err != nil {
				return nil, err
			}
			_ = s.Scheduler.Reload()
			s.Broadcast("pipeline", map[string]any{"id": in.ID, "deleted": true})
			aid, _ := s.DB.RecordAuditAndUndo(p.Name, p.Kind, "任务调度", "删除了任务「"+prev.Name+"」", "pipeline.delete", prev)
			return map[string]any{"deleted": in.ID, "auditId": aid}, nil
		},
	})
	s.Bus.RegisterRollback("pipeline.delete", func(ctx context.Context, p bus.Principal, entry store.UndoEntry) error {
		var prev store.Pipeline
		if err := json.Unmarshal([]byte(entry.PayloadJSON), &prev); err != nil {
			return err
		}
		if p.Kind != "human" && p.Kind != "system" {
			sys, _ := s.DB.GetSystemSettings()
			if err := s.validatePipelineOutboundForAI(prev, nil, sys); err != nil {
				return fmt.Errorf("安全保护：禁止 AI 客户端撤销复活包含受保护出站配置的任务：%w", err)
			}
		}
		saved, err := s.DB.SavePipeline(prev)
		if err == nil {
			s.Broadcast("pipeline", store.MaskPipelineSecrets(saved))
		}
		_ = s.Scheduler.Reload()
		return err
	})
	s.Bus.RegisterRollback("storage.delete", func(ctx context.Context, p bus.Principal, entry store.UndoEntry) error {
		if p.Kind != "human" && p.Kind != "system" {
			return fmt.Errorf("安全保护：禁止 AI 客户端撤销恢复已删除的存储连接")
		}
		var prev store.Storage
		if err := json.Unmarshal([]byte(entry.PayloadJSON), &prev); err != nil {
			return err
		}
		_, err := s.DB.SaveStorage(prev)
		if err == nil {
			storage.InvalidateSharedDriver(prev.ID)
			s.invalidateFSListCache(prev.ID)
			if s.MediaWarp != nil {
				s.MediaWarp.InvalidateStorage(prev.ID)
			}
		}
		return err
	})
	s.Bus.RegisterRollback("fs.rename_batch", func(ctx context.Context, p bus.Principal, entry store.UndoEntry) error {
		type renameChange struct{ Dir, OldName, NewName string }
		var payload struct {
			StorageID string         `json:"storageId"`
			Changes   []renameChange `json:"changes"`
		}
		if err := json.Unmarshal([]byte(entry.PayloadJSON), &payload); err != nil {
			return err
		}
		st, err := s.DB.GetStorage(payload.StorageID, true)
		if err != nil {
			return err
		}
		drv, err := storage.OpenDriverWithDB(s.DB, st)
		if err != nil {
			return err
		}
		undone := make([]renameChange, 0, len(payload.Changes))
		for i := len(payload.Changes) - 1; i >= 0; i-- {
			ch := payload.Changes[i]
			rel := path.Clean(path.Join("/", ch.Dir, ch.NewName))
			if rerr := drv.Rename(ctx, rel, ch.OldName); rerr != nil {
				rbCtx, rbCancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
				defer rbCancel()
				var rbErrs []string
				for j := len(undone) - 1; j >= 0; j-- {
					u := undone[j]
					origRel := path.Clean(path.Join("/", u.Dir, u.OldName))
					if berr := drv.Rename(rbCtx, origRel, u.NewName); berr != nil {
						rbErrs = append(rbErrs, fmt.Sprintf("%s→%s (%s)", u.OldName, u.NewName, engine.SanitizeErrForLog(berr)))
					}
				}
				if len(undone) > 0 {
					s.invalidateFSListCache(payload.StorageID)
				}
				if len(rbErrs) > 0 {
					return fmt.Errorf("撤销重命名失败于 %s→%s (%s)，且回滚前 %d 步时部分失败：%s", ch.NewName, ch.OldName, engine.SanitizeErrForLog(rerr), len(undone), strings.Join(rbErrs, "；"))
				}
				return fmt.Errorf("撤销重命名失败于 %s→%s (%s)，已尝试回滚前 %d 步", ch.NewName, ch.OldName, engine.SanitizeErrForLog(rerr), len(undone))
			}
			undone = append(undone, ch)
		}
		s.invalidateFSListCache(payload.StorageID)
		return nil
	})
	s.Bus.RegisterRollback("pipeline.rewrite_strm", func(ctx context.Context, p bus.Principal, entry store.UndoEntry) error {
		var undoMap map[string]string
		if err := json.Unmarshal([]byte(entry.PayloadJSON), &undoMap); err != nil {
			return err
		}
		storages, _ := s.DB.ListStorages(false)
		var allowedRoots []string
		for _, st := range storages {
			if st.DriverType != "local" || strings.TrimSpace(st.Config.RootPath) == "" {
				continue
			}
			allowedRoots = append(allowedRoots, resolvePathForContainment(st.Config.RootPath))
		}
		isUnderAllowedRoot := func(fp string) bool {
			if strings.ToLower(filepath.Ext(fp)) != ".strm" {
				return false
			}
			realParent := resolvePathForContainment(filepath.Dir(fp))
			for _, root := range allowedRoots {
				rel, rerr := filepath.Rel(root, realParent)
				if rerr == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
					return true
				}
			}
			return false
		}
		var errs []string
		for fp, content := range undoMap {
			if !isUnderAllowedRoot(fp) {
				errs = append(errs, filepath.Base(fp)+"（越界或非 STRM 文件已跳过）")
				continue
			}
			perm := os.FileMode(0o644)
			if info, lerr := os.Lstat(fp); lerr == nil {
				if info.Mode()&os.ModeSymlink != 0 {
					errs = append(errs, filepath.Base(fp)+"（软链接已跳过）")
					continue
				}
				perm = info.Mode().Perm()
			}
			dir := filepath.Dir(fp)
			tmp, terr := os.CreateTemp(dir, ".cirro-undo-*.tmp")
			if terr != nil {
				errs = append(errs, filepath.Base(fp))
				continue
			}
			tmpPath := tmp.Name()
			if _, werr := tmp.Write([]byte(content)); werr != nil {
				_ = tmp.Close()
				_ = os.Remove(tmpPath)
				errs = append(errs, filepath.Base(fp))
				continue
			}
			if cerr := tmp.Close(); cerr != nil {
				_ = os.Remove(tmpPath)
				errs = append(errs, filepath.Base(fp))
				continue
			}
			_ = os.Chmod(tmpPath, perm)
			if rerr := os.Rename(tmpPath, fp); rerr != nil {
				_ = os.Remove(tmpPath)
				errs = append(errs, filepath.Base(fp))
			}
		}
		if len(errs) > 0 {
			return fmt.Errorf("部分 STRM 文件恢复失败（%d 项）：%s", len(errs), strings.Join(errs, "、"))
		}
		return nil
	})
	s.Bus.Register(bus.Operation{
		ID: "runs.list", Domain: "run", Summary: "查看历史运行记录", Perm: bus.PermRead,
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			return s.DB.ListRuns(100)
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "cleanup.list", Domain: "cleanup", Summary: "查看待复核延迟清源队列", Perm: bus.PermRead,
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			list, err := s.DB.ListCleanupQueue()
			if err != nil || p.Kind == "human" {
				return list, err
			}
			for i := range list {
				list[i].File = filepath.Base(list[i].File)
			}
			return list, nil
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "cleanup.execute", Domain: "cleanup", Summary: "校验并执行选定的本地源文件清理", Perm: bus.PermClean,
		InputSchema: json.RawMessage(`{"type":"object","required":["ids"],"properties":{"ids":{"type":"array","items":{"type":"integer"}}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				IDs []int64 `json:"ids"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, fmt.Errorf("参数格式无效：%w", err)
			}
			if len(in.IDs) == 0 {
				return nil, fmt.Errorf("ids 不能为空")
			}
			if len(in.IDs) > 200 {
				return nil, fmt.Errorf("单次最多复核清理 200 项（当前 %d 项）", len(in.IDs))
			}
			opCtx, cancel := s.withShutdownCtx(ctx)
			defer cancel()
			del, blk := engine.VerifyAndDeleteCleanupContext(opCtx, s.DB, in.IDs)
			_, _ = s.DB.RecordAuditAndUndo(p.Name, p.Kind, "安全清源", fmt.Sprintf("复核清理 %d 项（拦截 %d 项）", del, blk), "cleanup.execute", nil)
			return map[string]int{"deleted": del, "blocked": blk}, nil
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "mediawarp.stats", Domain: "mediawarp", Summary: "查询 302 直链命中率、图片/字幕缓存与反代状态", Perm: bus.PermRead,
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			mw, _ := s.DB.GetMediaWarpSettings()
			return map[string]any{"stats": s.MediaWarp.Stats(), "sampleUrl": s.MediaWarp.BuildSampleURL(mw)}, nil
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "library.audit", Domain: "library", Summary: "检查本地或云盘媒体库（缺集/重片/死链 STRM/未识别）", Perm: bus.PermRun,
		InputSchema: json.RawMessage(`{"type":"object","properties":{"storageId":{"type":"string","description":"可选，本地或云盘存储 ID（默认 local-default）"},"dir":{"type":"string","description":"相对于所选存储根目录的子目录；显式传 / 强制扫描根目录，不传时使用插件默认目录"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				StorageID string  `json:"storageId"`
				Dir       *string `json:"dir"`
			}
			if trimmed := bytes.TrimSpace(raw); len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
				if err := json.Unmarshal(trimmed, &in); err != nil {
					return nil, fmt.Errorf("参数格式无效：%w", err)
				}
			}
			dir := ""
			dirProvided := in.Dir != nil
			if dirProvided {
				dir = strings.TrimSpace(*in.Dir)
			}
			if plugins, perr := s.DB.ListPlugins(); perr == nil {
				for _, pl := range plugins {
					if pl.ID == "ext_audit" {
						if !pl.Enabled {
							return nil, fmt.Errorf("「媒体库检查」插件已停用，请先在插件页启用")
						}
						if !dirProvided {
							if defDir, ok := pl.Config["auditDir"].(string); ok && strings.TrimSpace(defDir) != "" {
								dir = strings.TrimSpace(defDir)
							}
						}
						break
					}
				}
			}
			out, err := s.runUnifiedLibraryAuditDetailed(ctx, in.StorageID, dir)
			if err != nil {
				return nil, err
			}
			capped := capAuditAssets(out.Assets, 200)
			for i := range capped {
				capped[i].StrmTarget = store.SanitizeURLSecrets(capped[i].StrmTarget)
				if p.Kind != "human" && capped[i].LocalPath != "" {
					capped[i].LocalPath = filepath.Base(capped[i].LocalPath)
				}
			}
			scannedRoot := out.ScannedRoot
			failedDirs := out.FailedDirs
			if p.Kind != "human" {
				if scannedRoot != "" {
					scannedRoot = sanitizeMCPAuditPath(scannedRoot)
				}
				if len(failedDirs) > 0 {
					redacted := make([]string, 0, len(failedDirs))
					for _, fd := range failedDirs {
						redacted = append(redacted, sanitizeMCPAuditPath(fd))
					}
					failedDirs = redacted
				}
			}
			return map[string]any{
				"stats":            out.Stats,
				"assets":           capped,
				"truncated":        len(out.Assets) > len(capped),
				"scanIncomplete":   out.ScanIncomplete,
				"incompleteReason": out.IncompleteReason,
				"failedDirs":       failedDirs,
				"scannedRoot":      scannedRoot,
			}, nil
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "backup.delete", Domain: "system", Summary: "删除指定备份快照（仅限人类管理员操作）", Perm: bus.PermConfig, HumanOnly: true,
		InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			deleted, err := s.deleteBackupByID(p.Name, p.Kind, in.ID)
			if err != nil {
				return nil, err
			}
			return map[string]any{"ok": true, "deleted": deleted.ID}, nil
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "plugins.list", Domain: "plugin", Summary: "列出全部内置插件及其当前配置", Perm: bus.PermRead,
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			list, err := s.DB.ListPlugins()
			sys, _ := s.DB.GetSystemSettings()
			for i := range list {
				maskPluginItemWithSys(&list[i], sys)
			}
			return list, err
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "audit.list", Domain: "audit", Summary: "查询操作账本", Perm: bus.PermRead,
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			return s.DB.ListAuditLogs(100)
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "audit.undo", Domain: "audit", Summary: "按操作账本 ID 一键撤销变更（按原操作权限校验）", Perm: bus.PermRead,
		InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			if !p.HasPerm(bus.PermRun) && !p.HasPerm(bus.PermConfig) && !p.HasPerm(bus.PermClean) {
				return nil, fmt.Errorf("当前密钥权限不足，撤销操作至少需要 run / config / clean 之一")
			}
			var in struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			return map[string]bool{"ok": true}, s.Bus.Undo(ctx, p, in.ID)
		},
	})
	s.Bus.Register(bus.Operation{
		ID: "backup.create", Domain: "backup", Summary: "创建在线 SQLite 热备份快照", Perm: bus.PermConfig,
		InputSchema: json.RawMessage(`{"type":"object","properties":{"note":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				Note string `json:"note"`
			}
			if len(bytes.TrimSpace(raw)) > 0 {
				if err := json.Unmarshal(raw, &in); err != nil {
					return nil, err
				}
			}
			if p.Kind != "human" {
				s.backupRateMu.Lock()
				if !s.lastAIBackupAt.IsZero() && time.Since(s.lastAIBackupAt) < 60*time.Second {
					s.backupRateMu.Unlock()
					return nil, fmt.Errorf("安全限流：非人类主体创建备份快照需间隔至少 60 秒")
				}
				s.lastAIBackupAt = time.Now()
				s.backupRateMu.Unlock()
			}
			prefix := "bk_"
			if p.Kind != "human" {
				prefix = "ai-"
			}
			snap, err := engine.CreateBackupWithPrefix(s.DB, filepath.Join(s.DataDir, "backups"), AppVersion, in.Note, prefix)
			if err == nil {
				if prefix == "ai-" {
					s.DB.PruneAIBackups()
				}
				_, _ = s.DB.RecordAuditAndUndo(p.Name, p.Kind, "安全与备份", "创建了热备份快照「"+snap.ID+"」", "backup.create", nil)
				if p.Kind != "human" {
					snap.Path = ""
				}
			}
			return snap, err
		},
	})
	s.registerExtendedBusOps()
	s.registerSubscriptionBusOps()
	s.registerCloudOpsBusOps()
	s.registerAIMetadataBusOps()
}

// Handler builds the complete HTTP router for Cirro V2.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// Auth endpoints
	mux.HandleFunc("/api/v2/auth/login", s.handleAuthLogin)
	mux.HandleFunc("/api/v2/auth/logout", s.handleAuthLogout)
	mux.HandleFunc("/api/v2/auth/me", s.handleAuthMe)

	// MCP Streamable HTTP endpoint
	mux.Handle("/mcp", s.MCP)

	// 302 Direct-link streaming gateway
	mux.HandleFunc("/play/", s.MediaWarp.HandlePlay)

	// Unified external Webhook endpoint
	mux.HandleFunc("/webhook/", s.handleWebhook)

	// Real-time SSE events
	mux.HandleFunc("/api/v2/events", s.handleSSE)

	// Bootstrap snapshot for instant frontend load
	mux.HandleFunc("/api/v2/bootstrap", s.handleBootstrap)
	mux.HandleFunc("/api/v2/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"ok": true, "version": AppVersion})
	})

	// Storages & QR Auth Sessions
	mux.HandleFunc("/api/v2/storages/drivers", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, storage.ListDrivers())
	})
	mux.HandleFunc("/api/v2/storages/auth/qr", s.handleAuthQRStart)
	mux.HandleFunc("/api/v2/storages/auth/qr/", s.handleAuthQRPoll)
	mux.HandleFunc("/api/v2/storages/auth/pan123/password", s.handleAuthPan123Password)
	mux.HandleFunc("/api/v2/storages/auth/guangya/sms/send", s.handleAuthGuangyaSMSSend)
	mux.HandleFunc("/api/v2/storages/auth/guangya/sms/verify", s.handleAuthGuangyaSMSVerify)
	mux.HandleFunc("/api/v2/storages", s.handleStorages)
	mux.HandleFunc("/api/v2/storages/", s.handleStorageByID)

	// Extensible Task Module Catalog
	mux.HandleFunc("/api/v2/modules", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, engine.ModuleCatalog())
	})
	mux.HandleFunc("/api/v2/workflow/schema", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, engine.WorkflowSchemaSpec())
	})

	// Files, Identification, STRM URL & Batch Rename
	mux.HandleFunc("/api/v2/fs/list", s.handleFSList)
	mux.HandleFunc("/api/v2/fs/mkdir", s.handleFSMkdir)
	mux.HandleFunc("/api/v2/fs/rename", s.handleFSRename)
	mux.HandleFunc("/api/v2/fs/move", s.handleFSMove)
	mux.HandleFunc("/api/v2/fs/remove", s.handleFSRemove)
	mux.HandleFunc("/api/v2/fs/strm-url", s.handleFSStrmURL)
	mux.HandleFunc("/api/v2/fs/identify", s.handleFSIdentify)
	mux.HandleFunc("/api/v2/fs/identify/detail", s.handleFSIdentifyDetail)
	mux.HandleFunc("/api/v2/fs/rename-preview", s.handleRenamePreview)
	mux.HandleFunc("/api/v2/fs/rename-apply", s.handleRenameApply)

	// Pipelines
	mux.HandleFunc("/api/v2/pipelines", s.handlePipelines)
	mux.HandleFunc("/api/v2/pipelines/", s.handlePipelineByID)

	// AI-native subscriptions & TG discovery pool
	mux.HandleFunc("/api/v2/subscriptions", s.handleSubscriptions)
	mux.HandleFunc("/api/v2/subscriptions/", s.handleSubscriptionByID)
	mux.HandleFunc("/api/v2/tg/channels", s.handleTGChannels)
	mux.HandleFunc("/api/v2/tg/channels/presets", s.handleTGChannelPresets)
	mux.HandleFunc("/api/v2/tg/channels/import-presets", s.handleTGChannelImportPresets)
	mux.HandleFunc("/api/v2/tg/channels/", s.handleTGChannelByID)
	mux.HandleFunc("/api/v2/tg/poll-now", s.handleTGPollNow)
	mux.HandleFunc("/api/v2/tg/search", s.handleTGSearch)
	mux.HandleFunc("/api/v2/tg/health", s.handleTGHealth)

	// Runs & Logs & Cleanup & Audit
	mux.HandleFunc("/api/v2/runs", func(w http.ResponseWriter, r *http.Request) {
		list, err := s.DB.ListRuns(100)
		writeResult(w, list, err)
	})
	mux.HandleFunc("/api/v2/logs", s.handleLogs)
	mux.HandleFunc("/api/v2/cleanup", func(w http.ResponseWriter, r *http.Request) {
		list, err := s.DB.ListCleanupQueue()
		writeResult(w, list, err)
	})
	mux.HandleFunc("/api/v2/cleanup/dismiss", s.handleCleanupDismiss)
	mux.HandleFunc("/api/v2/cleanup/execute", s.handleCleanupExecute)
	mux.HandleFunc("/api/v2/audit", func(w http.ResponseWriter, r *http.Request) {
		list, err := s.DB.ListAuditLogs(100)
		writeResult(w, list, err)
	})
	mux.HandleFunc("/api/v2/audit/undo", s.handleAuditUndo)

	// Plugins
	mux.HandleFunc("/api/v2/plugins", func(w http.ResponseWriter, r *http.Request) {
		list, err := s.DB.ListPlugins()
		sys, _ := s.DB.GetSystemSettings()
		for i := range list {
			maskPluginItemWithSys(&list[i], sys)
		}
		writeResult(w, list, err)
	})
	mux.HandleFunc("/api/v2/plugins/", s.handlePluginUpdate)

	// Playback / MediaWarp / Media Servers / Library Audit
	mux.HandleFunc("/api/v2/mediawarp", s.handleMediaWarp)
	mux.HandleFunc("/api/v2/mediawarp/cache/clear", s.handleMediaWarpCacheClear)
	mux.HandleFunc("/api/v2/mediawarp/logs", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			q := r.URL.Query()
			limit := 300
			if v, err := strconv.Atoi(q.Get("limit")); err == nil && v > 0 {
				limit = v
			}
			writeJSON(w, 200, s.MediaWarp.ListLogs(q.Get("kind"), q.Get("level"), q.Get("q"), limit))
		case http.MethodDelete:
			s.MediaWarp.ClearLogs()
			writeJSON(w, 200, map[string]any{"ok": true})
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	})
	mux.HandleFunc("/api/v2/media-servers", s.handleMediaServers)
	mux.HandleFunc("/api/v2/media-servers/upsert", s.handleMediaServerUpsert)
	mux.HandleFunc("/api/v2/media-servers/refresh", s.handleMediaServerRefresh)
	mux.HandleFunc("/api/v2/media-servers/test", s.handleMediaServerTest)
	mux.HandleFunc("/api/v2/media-servers/", s.handleMediaServerDelete)
	mux.HandleFunc("/api/v2/library/audit", s.handleLibraryAudit)
	mux.HandleFunc("/api/v2/library/assets", s.handleLibraryAssets)

	// MCP management
	mux.HandleFunc("/api/v2/mcp/clients", s.handleMcpClients)
	mux.HandleFunc("/api/v2/mcp/clients/", s.handleMcpClientDelete)
	mux.HandleFunc("/api/v2/mcp/capabilities", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, s.Bus.List())
	})
	mux.HandleFunc("/api/v2/mcp/skill", s.handleMcpSkill)
	mux.HandleFunc("/api/v2/mcp/skill/", s.handleMcpSkillSub)

	// System settings, webhooks, backups, migration & diagnostics
	mux.HandleFunc("/api/v2/settings", s.handleSettings)
	mux.HandleFunc("/api/v2/settings/test-proxy", s.handleSettingsTestProxy)
	mux.HandleFunc("/api/v2/settings/ai/test", s.handleSettingsTestAI)
	mux.HandleFunc("/api/v2/settings/ai/presets", s.handleSettingsAIPresets)
	mux.HandleFunc("/api/v2/metadata/cache/clear", func(w http.ResponseWriter, r *http.Request) {
		if !requireMethod(w, r, http.MethodPost) {
			return
		}
		cleared, err := s.DB.ClearMetadataCache()
		if err != nil {
			writeResult(w, nil, err)
			return
		}
		engine.ClearIdentifyCache()
		_, _ = s.DB.RecordAuditAndUndo("我", "human", "元数据缓存", fmt.Sprintf("清空了 %d 条元数据缓存", cleared), "metadata.cache_clear", nil)
		writeJSON(w, 200, map[string]any{"cleared": cleared, "remaining": 0})
	})
	mux.HandleFunc("/api/v2/webhook/reset", s.handleWebhookReset)
	mux.HandleFunc("/api/v2/webhook/test", s.handleWebhookTest)
	mux.HandleFunc("/api/v2/webhook/userscript.user.js", s.handleUserscript)
	mux.HandleFunc("/api/v2/backups", s.handleBackups)
	mux.HandleFunc("/api/v2/backups/verify", s.handleBackupVerify)
	mux.HandleFunc("/api/v2/backups/restore", s.handleBackupRestore)
	mux.HandleFunc("/api/v2/backups/", s.handleBackupByID)
	mux.HandleFunc("/api/v2/migrate/preview", s.handleMigratePreview)
	mux.HandleFunc("/api/v2/migrate/apply", s.handleMigrateApply)
	mux.HandleFunc("/api/v2/diagnostics", s.handleDiagnostics)

	// Embedded Web SPA fallback
	if s.WebFS != nil {
		fileSrv := http.FileServer(http.FS(s.WebFS))
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/api/") {
				writeJSON(w, 404, map[string]string{"error": "请求的接口不存在"})
				return
			}
			clean := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(r.URL.Path)), "/")
			if clean == "" {
				clean = "index.html"
			}
			if _, err := fs.Stat(s.WebFS, clean); err != nil {
				r.URL.Path = "/"
				clean = "index.html"
			}
			if strings.HasPrefix(clean, "assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			} else {
				w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
				w.Header().Set("Pragma", "no-cache")
			}
			fileSrv.ServeHTTP(w, r)
		})
	}

	return withSecurityHeaders(withCORS(withBodyLimit(s.withAuth(mux))))
}

func withSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "SAMEORIGIN")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		next.ServeHTTP(w, r)
	})
}

func sameOriginHost(origin, reqHost string, reqIsHTTPS bool) bool {
	u, err := url.Parse(strings.TrimSpace(origin))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return false
	}
	reqScheme := "http"
	if reqIsHTTPS {
		reqScheme = "https"
	}
	norm := func(h, scheme string) string {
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
	return u.Scheme == reqScheme && norm(u.Host, u.Scheme) == norm(reqHost, reqScheme)
}

func isAllowedOrigin(origin, reqHost string, reqIsHTTPS bool) bool {
	if extra := strings.TrimSpace(os.Getenv("CIRRO_CORS_ORIGINS")); extra != "" {
		normO := strings.TrimRight(strings.ToLower(strings.TrimSpace(origin)), "/")
		for _, item := range strings.Split(extra, ",") {
			if strings.TrimRight(strings.ToLower(strings.TrimSpace(item)), "/") == normO {
				return true
			}
		}
	}
	return sameOriginHost(origin, reqHost, reqIsHTTPS)
}

func withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := strings.TrimSpace(r.Header.Get("Origin"))
		isAPI := strings.HasPrefix(r.URL.Path, "/api/v2/")
		isMCP := strings.HasPrefix(r.URL.Path, "/mcp")
		isMutating := r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch || r.Method == http.MethodDelete
		reqHTTPS := isRequestHTTPS(r)
		if origin != "" && !strings.HasPrefix(r.URL.Path, "/webhook/") {
			w.Header().Add("Vary", "Origin")
			allowed := isAllowedOrigin(origin, r.Host, reqHTTPS)
			if allowed {
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Set("Access-Control-Allow-Credentials", "true")
				w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, Mcp-Session-Id")
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
			} else if isAPI && isMutating && !isMCP {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "禁止跨站请求"})
				return
			}
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		// Reject cross-site simple-request CSRF (e.g. text/plain form POST with Origin header).
		if isAPI && isMutating && origin != "" && (r.ContentLength > 0 || r.Header.Get("Transfer-Encoding") != "") {
			ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
			if ct != "" && !strings.HasPrefix(ct, "application/json") && !strings.HasPrefix(ct, "multipart/form-data") {
				writeJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": "仅支持 application/json 或 multipart/form-data 请求体"})
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func randRead(b []byte) (int, error) { return rand.Read(b) }
func hexEncode(b []byte) string      { return hex.EncodeToString(b) }

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func withBodyLimit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil && (r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch || r.Method == http.MethodDelete) {
			var limit int64
			if strings.HasPrefix(r.URL.Path, "/api/v2/") {
				limit = 4 << 20
			} else if strings.HasPrefix(r.URL.Path, "/webhook/") {
				limit = 2 << 20
			}
			if limit > 0 {
				if r.ContentLength > limit {
					writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": fmt.Sprintf("请求体超过 %dMB 上限", limit>>20)})
					return
				}
				r.Body = http.MaxBytesReader(w, r.Body, limit)
			}
		}
		next.ServeHTTP(w, r)
	})
}

func writeResult(w http.ResponseWriter, v any, err error) {
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "请求体超过 4MB 上限"})
			return
		}
		writeJSON(w, 400, map[string]string{"error": engine.SanitizeErrForLog(err)})
		return
	}
	writeJSON(w, 200, v)
}

func readJSON(r *http.Request, dst any) error {
	defer r.Body.Close()
	return json.NewDecoder(r.Body).Decode(dst)
}

func readJSONOptional(r *http.Request, dst any) error {
	defer r.Body.Close()
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	return json.Unmarshal(raw, dst)
}

func (s *Server) handleSSE(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	sub := &sseSubscriber{
		ch:   make(chan string, 32),
		sid:  extractSessionID(r),
		kick: make(chan struct{}),
	}
	s.sseMu.Lock()
	if len(s.sseSubs) >= 128 {
		s.sseMu.Unlock()
		http.Error(w, "too many SSE connections", http.StatusTooManyRequests)
		return
	}
	s.sseSubs[sub] = struct{}{}
	s.sseMu.Unlock()
	defer func() {
		s.sseMu.Lock()
		delete(s.sseSubs, sub)
		s.sseMu.Unlock()
	}()
	// Re-check session right after registering into sseSubs to close the TOCTOU window
	// where logout/clearSessions/first-enable auth ran between withAuth and sseSubs insert.
	if sys, err := s.DB.GetSystemSettings(); err != nil || (sys.AuthEnabled && sys.AdminPassword != "" && !s.validSession(r)) {
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if _, err := fmt.Fprintf(w, "event: ready\ndata: {\"ok\":true}\n\n"); err != nil {
		return
	}
	fl.Flush()
	flushResync := func() bool {
		if !sub.dropped.Swap(false) {
			return true
		}
		if sub.droppedCount.Swap(0) >= 256 {
			return false
		}
		_ = rc.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if _, err := fmt.Fprintf(w, "event: resync\ndata: {\"type\":\"resync\"}\n\n"); err != nil {
			return false
		}
		fl.Flush()
		return true
	}
	ping := time.NewTicker(20 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.shutdownCh:
			return
		case <-sub.kick:
			return
		case msg := <-sub.ch:
			_ = rc.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if _, err := w.Write([]byte(msg)); err != nil {
				return
			}
			fl.Flush()
			if !flushResync() {
				return
			}
		case <-ping.C:
			_ = rc.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if _, err := w.Write([]byte(": ping\n\n")); err != nil {
				return
			}
			fl.Flush()
			if !flushResync() {
				return
			}
		}
	}
}

func (s *Server) handleBootstrap(w http.ResponseWriter, r *http.Request) {
	storages, _ := s.DB.ListStorages(false)
	pipelines, _ := s.DB.ListPipelines()
	for i := range pipelines {
		pipelines[i] = store.MaskPipelineSecrets(pipelines[i])
	}
	plugins, _ := s.DB.ListPlugins()
	runs, _ := s.DB.ListRuns(60)
	logs, _ := s.DB.ListLogs(120)
	cleanup, _ := s.DB.ListCleanupQueue()
	audit, _ := s.DB.ListAuditLogs(80)
	mcpClients, _ := s.DB.ListMcpClients()
	backups, _ := s.DB.ListBackups()
	servers, _ := s.DB.ListMediaServers()
	sys, _ := s.DB.GetSystemSettings()
	hasTmdbKey := sys.TmdbAPIKey != ""
	hasBangumiToken := sys.BangumiToken != ""
	hasFanartKey := sys.FanartAPIKey != ""
	hasMetaAiKey := sys.MetaAIAPIKey != ""
	hasTgBridgeToken := sys.TgBridgeToken != ""
	hasTgIngestSecret := sys.TgIngestSecret != ""
	hasNotifyTgToken := sys.NotifyTGBotToken != ""
	hasAdminPass := sys.AdminPassword != ""
	realWebhookToken := sys.WebhookToken
	sys = store.SanitizeSystemSettings(sys, "")
	mw := s.resolveAutoMediaWarp(r)
	mwPublic := sanitizeMediaWarpPublic(mw)
	assets, _ := s.DB.ListMediaAssets("", "")
	for i := range assets {
		assets[i].StrmTarget = store.SanitizeURLSecrets(assets[i].StrmTarget)
	}
	auditStats, _ := s.DB.GetMediaAssetStats()
	for i := range servers {
		servers[i].HasAPIKey = servers[i].APIKey != ""
		servers[i].APIKey = ""
		servers[i].Host = store.SanitizeURLSecrets(servers[i].Host)
	}
	for i := range plugins {
		maskPluginItemWithSys(&plugins[i], store.SystemSettings{
			TmdbAPIKey:   map[bool]string{true: "set"}[hasTmdbKey],
			BangumiToken: map[bool]string{true: "set"}[hasBangumiToken],
			FanartAPIKey: map[bool]string{true: "set"}[hasFanartKey],
		})
	}

	storagesFull, _ := s.DB.ListStorages(true)
	storageCaps := make(map[string]storage.Capabilities, len(storagesFull))
	for _, st := range storagesFull {
		storageCaps[st.ID] = storage.DriverCapabilities(st)
	}
	subscriptions, _ := s.DB.ListSubscriptions()
	writeJSON(w, 200, map[string]any{
		"version":             AppVersion,
		"configPath":          s.DataDir,
		"storages":            storages,
		"storageCapabilities": storageCaps,
		"subscriptions":       subscriptions,
		"pipelines":           pipelines,
		"plugins":             plugins,
		"runs":                runs,
		"logs":                logs,
		"cleanup":             cleanup,
		"audit":               audit,
		"mcpClients":          mcpClients,
		"backups":             backups,
		"mediaServers":        servers,
		"settings":            sys,
		"webhookToken":        realWebhookToken,
		"hasTmdbKey":          hasTmdbKey,
		"hasBangumiToken":     hasBangumiToken,
		"hasFanartKey":        hasFanartKey,
		"hasMetaAiKey":        hasMetaAiKey,
		"hasTgBridgeToken":    hasTgBridgeToken,
		"hasTgIngestSecret":   hasTgIngestSecret,
		"hasNotifyTgToken":    hasNotifyTgToken,
		"metadataCacheCount":  s.DB.CountMetadataCache(),
		"hasAdminPass":        hasAdminPass,
		"mediawarp":           mwPublic,
		"mediawarpStats":      s.MediaWarp.Stats(),
		"sampleUrl":           s.MediaWarp.BuildSampleURL(mw),
		"drivers":             storage.ListDrivers(),
		"modules":             engine.ModuleCatalog(),
		"capabilities":        len(s.Bus.List()),
		"assets":              assets,
		"auditStats":          auditStats,
	})
}

func (s *Server) handleStorages(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		list, err := s.DB.ListStorages(false)
		writeResult(w, list, err)
	case http.MethodPost, http.MethodPut:
		var in store.Storage
		if !decodeJSON(w, r, &in) {
			return
		}
		if in.Config.RootPath == "" && in.RootPath != "" {
			in.Config.RootPath = in.RootPath
		}
		if in.Config.Host == "" && !strings.EqualFold(in.DriverType, "local") && in.Host != "" && in.Host != "本地目录" && in.Host != store.DriverLabel(in.DriverType) {
			in.Config.Host = in.Host
		}
		saved, err := s.DB.SaveStorage(in)
		if err == nil {
			storage.InvalidateSharedDriver(saved.ID)
			s.invalidateFSListCache(saved.ID)
			s.MediaWarp.InvalidateStorage(saved.ID)
			if saved.DriverType == "local" && s.Scheduler != nil {
				_ = s.Scheduler.Reload()
			}
			if pct, label, ok := s.refreshStorageQuota(r.Context(), saved.ID); ok {
				saved.UsedPct = pct
				saved.UsedLabel = label
			}
			_, _ = s.DB.RecordAuditAndUndo("我", "human", "存储连接", "保存了存储「"+saved.Name+"」", "storage.save", nil)
		}
		writeResult(w, saved, err)
	default:
		w.WriteHeader(405)
	}
}

func (s *Server) handleStorageByID(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/v2/storages/")
	parts := strings.Split(rest, "/")
	id := parts[0]
	if len(parts) == 2 && parts[1] == "capabilities" && r.Method == http.MethodGet {
		st, err := s.DB.GetStorage(id, true)
		if err != nil {
			writeResult(w, nil, err)
			return
		}
		writeJSON(w, 200, storage.DriverCapabilities(st))
		return
	}
	if len(parts) == 3 && parts[1] == "share" && parts[2] == "list" {
		s.handleStorageShareList(w, r, id)
		return
	}
	if len(parts) == 3 && parts[1] == "share" && parts[2] == "save" {
		s.handleStorageShareSave(w, r, id)
		return
	}
	if len(parts) == 3 && parts[1] == "share" && parts[2] == "quick-save" {
		s.handleStorageShareQuickSave(w, r, id)
		return
	}
	if len(parts) == 3 && parts[1] == "offline" && parts[2] == "add" {
		s.handleStorageOfflineAdd(w, r, id)
		return
	}
	if len(parts) == 3 && parts[1] == "offline" && parts[2] == "tasks" {
		if r.Method == http.MethodDelete {
			s.handleStorageOfflineDelete(w, r, id)
			return
		}
		s.handleStorageOfflineTasks(w, r, id)
		return
	}
	if len(parts) == 3 && parts[1] == "offline" && parts[2] == "resolve" {
		s.handleStorageOfflineResolve(w, r, id)
		return
	}
	if len(parts) == 3 && parts[1] == "offline" && parts[2] == "post-jobs" {
		s.handleStorageOfflinePostJobs(w, r, id)
		return
	}
	if len(parts) == 2 && parts[1] == "post-jobs" {
		s.handleStoragePostJobsList(w, r, id)
		return
	}
	if len(parts) == 3 && parts[1] == "post-jobs" {
		s.handleStoragePostJobDetail(w, r, id, parts[2])
		return
	}
	if len(parts) == 3 && parts[1] == "rapid" && parts[2] == "import" {
		s.handleStorageRapidImport(w, r, id)
		return
	}
	if len(parts) == 3 && parts[1] == "rapid" && parts[2] == "export" {
		s.handleStorageRapidExport(w, r, id)
		return
	}
	if len(parts) == 3 && parts[1] == "rapid" && parts[2] == "upload-local" {
		s.handleStorageRapidUploadLocal(w, r, id)
		return
	}
	if len(parts) == 2 && parts[1] == "test" && r.Method == http.MethodPost {
		if _, err := s.DB.GetStorage(id, true); err != nil {
			writeResult(w, nil, err)
			return
		}
		drv, err := s.openDriverByID(id)
		if err != nil {
			safeErr := engine.SanitizeErrForLog(err)
			_ = s.DB.UpdateStorageHealth(id, "offline", 0, safeErr)
			writeJSON(w, 200, map[string]any{"status": "offline", "latencyMs": 0, "error": safeErr})
			return
		}
		ms, err := drv.Ping(r.Context())
		if err != nil {
			safeErr := engine.SanitizeErrForLog(err)
			_ = s.DB.UpdateStorageHealth(id, "offline", 0, safeErr)
			writeJSON(w, 200, map[string]any{"status": "offline", "latencyMs": 0, "error": safeErr})
			return
		}
		_ = s.DB.UpdateStorageHealth(id, "online", ms, "")
		s.MediaWarp.InvalidateStorage(id)
		resp := map[string]any{"status": "online", "latencyMs": ms, "latency": fmt.Sprintf("%d ms", ms)}
		if pct, label, ok := s.refreshStorageQuota(r.Context(), id); ok {
			resp["usedPct"] = pct
			resp["usedLabel"] = label
		}
		writeJSON(w, 200, resp)
		return
	}
	if r.Method == http.MethodDelete && len(parts) == 1 && id != "" {
		prev, err := s.DB.GetStorage(id, true)
		if err != nil {
			writeResult(w, nil, err)
			return
		}
		if err := s.DB.DeleteStorage(id); err != nil {
			writeResult(w, nil, err)
			return
		}
		storage.InvalidateSharedDriver(id)
		s.invalidateFSListCache(id)
		s.MediaWarp.InvalidateStorage(id)
		if prev.DriverType == "local" && s.Scheduler != nil {
			_ = s.Scheduler.Reload()
		}
		aid, _ := s.DB.RecordAuditAndUndo("我", "human", "存储连接", "移除了存储「"+prev.Name+"」", "storage.delete", prev)
		writeJSON(w, 200, map[string]any{"deleted": id, "auditId": aid})
		return
	}
	w.WriteHeader(405)
}

func (s *Server) refreshStorageQuota(ctx context.Context, storageID string) (int, string, bool) {
	qctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	drv, err := s.openDriverByID(storageID)
	if err != nil {
		return 0, "", false
	}
	qd, ok := drv.(storage.QuotaDriver)
	if !ok {
		return 0, "", false
	}
	q, err := qd.GetQuota(qctx)
	if err != nil || q.TotalBytes <= 0 {
		return 0, "", false
	}
	pct := int((q.UsedBytes * 100) / q.TotalBytes)
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	label := fmt.Sprintf("%s / %s", storage.FormatBytes(q.UsedBytes), storage.FormatBytes(q.TotalBytes))
	_ = s.DB.UpdateStorageQuota(storageID, pct, label)
	return pct, label, true
}

func (s *Server) makeTokenPersistFunc(storageID string) storage.TokenPersistFunc {
	return func(accessToken, refreshToken string, extraPatch map[string]any) error {
		if err := s.DB.PatchStorageTokens(storageID, "", "", accessToken, refreshToken, extraPatch); err == nil {
			storage.InvalidateSharedDriver(storageID)
			if s.MediaWarp != nil {
				s.MediaWarp.InvalidateStorage(storageID)
			}
		} else {
			return err
		}
		return nil
	}
}

func (s *Server) openDriverByID(id string) (storage.Driver, error) {
	st, err := s.DB.GetStorage(id, true)
	if err != nil {
		return nil, err
	}
	return storage.OpenDriverWithDB(s.DB, st)
}

func (s *Server) handleFSList(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	sid := r.URL.Query().Get("storageId")
	p := r.URL.Query().Get("path")
	if p == "" {
		p = "/"
	}
	if hasDotDotSegment(p) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "目录路径不能包含非法穿越段（..）"})
		return
	}
	forceRefresh := r.URL.Query().Get("refresh") == "1" || strings.EqualFold(r.URL.Query().Get("refresh"), "true")
	items, err := s.listDirCached(r.Context(), sid, p, forceRefresh)
	writeResult(w, items, err)
}

func (s *Server) handleFSMkdir(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var in struct{ StorageID, Path string }
	if !decodeJSON(w, r, &in) {
		return
	}
	if hasDotDotSegment(in.Path) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "目录路径不能包含非法穿越段（..）"})
		return
	}
	drv, err := s.openDriverByID(in.StorageID)
	if err != nil {
		writeResult(w, nil, err)
		return
	}
	err = drv.Mkdir(r.Context(), in.Path)
	if err == nil {
		s.invalidateFSListCache(in.StorageID)
		_, _ = s.DB.RecordAuditAndUndo("我", "human", "文件管理", "新建目录 "+in.Path, "fs.mkdir", nil)
	}
	writeResult(w, map[string]bool{"ok": true}, err)
}

func (s *Server) handleFSRename(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var in struct{ StorageID, Path, NewName string }
	if !decodeJSON(w, r, &in) {
		return
	}
	if hasDotDotSegment(in.Path) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "文件路径不能包含非法穿越段（..）"})
		return
	}
	drv, err := s.openDriverByID(in.StorageID)
	if err != nil {
		writeResult(w, nil, err)
		return
	}
	err = drv.Rename(r.Context(), in.Path, in.NewName)
	if err == nil {
		s.invalidateFSListCache(in.StorageID)
		_, _ = s.DB.RecordAuditAndUndo("我", "human", "文件管理", fmt.Sprintf("重命名 %s → %s", in.Path, in.NewName), "fs.rename", nil)
	}
	writeResult(w, map[string]bool{"ok": true}, err)
}

func (s *Server) handleFSMove(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var in struct {
		StorageID string   `json:"storageId"`
		Paths     []string `json:"paths"`
		DstDir    string   `json:"dstDir"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if len(in.Paths) == 0 || strings.TrimSpace(in.DstDir) == "" {
		writeJSON(w, 400, map[string]string{"error": "待移动路径和目标目录不能为空"})
		return
	}
	if hasDotDotSegment(in.DstDir) {
		writeJSON(w, 400, map[string]string{"error": "目标目录不能包含非法穿越段（..）"})
		return
	}
	cleanDstDir := path.Clean("/" + strings.TrimPrefix(strings.ReplaceAll(in.DstDir, "\\", "/"), "/"))
	cleanPaths := make([]string, 0, len(in.Paths))
	for _, rawP := range in.Paths {
		if strings.TrimSpace(rawP) == "" || hasDotDotSegment(rawP) {
			writeJSON(w, 400, map[string]string{"error": "待移动路径包含非法穿越段或为空"})
			return
		}
		cp := path.Clean("/" + strings.TrimPrefix(strings.ReplaceAll(rawP, "\\", "/"), "/"))
		if cp == "/" {
			writeJSON(w, 400, map[string]string{"error": "禁止移动根目录"})
			return
		}
		if cleanDstDir == cp || strings.HasPrefix(cleanDstDir, cp+"/") {
			writeJSON(w, 400, map[string]string{"error": "不能将目录移动到自身或其子目录内"})
			return
		}
		cleanPaths = append(cleanPaths, cp)
	}
	drv, err := s.openDriverByID(in.StorageID)
	if err != nil {
		writeResult(w, nil, err)
		return
	}
	moved := make([]string, 0, len(cleanPaths))
	for _, p := range cleanPaths {
		if err := drv.Move(r.Context(), p, cleanDstDir); err != nil {
			// Best-effort rollback of already moved items back to original dirs.
			for i := len(moved) - 1; i >= 0; i-- {
				orig := moved[i]
				_ = drv.Move(r.Context(), path.Join(cleanDstDir, path.Base(orig)), path.Dir(orig))
			}
			if len(moved) > 0 {
				s.invalidateFSListCache(in.StorageID)
			}
			writeResult(w, nil, err)
			return
		}
		moved = append(moved, p)
	}
	s.invalidateFSListCache(in.StorageID)
	_, _ = s.DB.RecordAuditAndUndo("我", "human", "文件管理", fmt.Sprintf("移动了 %d 项到 %s", len(moved), cleanDstDir), "fs.move", nil)
	writeJSON(w, 200, map[string]any{"moved": len(moved)})
}

func (s *Server) handleFSRemove(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost, http.MethodDelete) {
		return
	}
	var in struct {
		StorageID string   `json:"storageId"`
		Paths     []string `json:"paths"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if err := storage.ValidateRemovePaths(in.Paths); err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	drv, err := s.openDriverByID(in.StorageID)
	if err != nil {
		writeResult(w, nil, err)
		return
	}
	if err := drv.Remove(r.Context(), in.Paths); err != nil {
		writeResult(w, nil, err)
		return
	}
	s.invalidateFSListCache(in.StorageID)
	_, _ = s.DB.RecordAuditAndUndo("我", "human", "文件管理", fmt.Sprintf("删除了 %d 项", len(in.Paths)), "fs.remove", nil)
	writeJSON(w, 200, map[string]any{"removed": len(in.Paths)})
}

func (s *Server) handleRenamePreview(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req engine.RenameRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Mode == "regex" && req.RegexFind != "" {
		if _, err := regexp.Compile(req.RegexFind); err != nil {
			writeJSON(w, 400, map[string]string{"error": "正则表达式语法无效：" + err.Error()})
			return
		}
	}
	s.enrichRenameEpisodeTitles(r.Context(), &req)
	rows := engine.ComputeRenamePreview(req)
	s.flagExternalRenameCollisions(r.Context(), req.StorageID, nil, rows, req.SkipIDs)
	writeJSON(w, 200, rows)
}

func (s *Server) enrichRenameEpisodeTitles(ctx context.Context, req *engine.RenameRequest) {
	if req == nil || req.Mode != "template" || req.PickedTMDBID <= 0 || len(req.EpisodeTitles) > 0 {
		return
	}
	tplLow := strings.ToLower(req.Template)
	if !strings.Contains(tplLow, "episode_name") && !strings.Contains(tplLow, "ep_title") {
		return
	}
	sys, _ := s.DB.GetSystemSettings()
	tmdbKey := strings.TrimSpace(sys.TmdbAPIKey)
	lang := strings.TrimSpace(req.Lang)
	if lang == "" {
		lang = strings.TrimSpace(sys.TmdbLang)
	}
	proxyURL := strings.TrimSpace(sys.ProxyURL)
	var scrapeCfg map[string]any
	plugs, perr := s.DB.ListPlugins()
	if perr == nil {
		for _, pl := range plugs {
			if pl.ID == "ext_scrape" && pl.Config != nil {
				scrapeCfg = pl.Config
				if tmdbKey == "" {
					if v, ok := pl.Config["tmdbApiKey"].(string); ok && strings.TrimSpace(v) != "" {
						tmdbKey = strings.TrimSpace(v)
					}
				}
				if lang == "" {
					if v, ok := pl.Config["lang"].(string); ok {
						lang = strings.TrimSpace(v)
					}
				}
				if proxyURL == "" {
					if v, ok := pl.Config["proxyUrl"].(string); ok {
						proxyURL = strings.TrimSpace(v)
					}
				}
			}
		}
	}
	opts := engine.BuildMetaRuntimeOptionsWithPlugins(sys, scrapeCfg, plugs)
	if opts.MetaSourcesApplied && !opts.TMDBEnabled {
		return
	}
	if opts.MetaSourcesApplied {
		proxyURL = opts.TMDBProxyURL
	}
	if tmdbKey == "" {
		return
	}
	if lang == "" {
		lang = "zh-CN"
	}
	seenSeasons := make(map[int]bool)
	seasons := make([]int, 0, 4)
	for _, f := range req.Files {
		info := engine.ParseMediaInfoFull(f.Name)
		if !info.HasExplicitSeason {
			parentCands := []string{}
			if fp := strings.ReplaceAll(strings.TrimSpace(f.Path), "\\", "/"); fp != "" {
				if pd := path.Base(path.Dir(fp)); pd != "" && pd != "." && pd != "/" {
					parentCands = append(parentCands, pd)
				}
			}
			if dp := strings.ReplaceAll(strings.TrimSpace(req.DirPath), "\\", "/"); dp != "" {
				if dd := path.Base(dp); dd != "" && dd != "." && dd != "/" {
					parentCands = append(parentCands, dd)
				}
			}
			for _, cand := range parentCands {
				if sn, ok := engine.ParseSeasonDirName(cand); ok {
					info.Season = sn
					info.HasExplicitSeason = true
					break
				}
			}
		}
		if info.Episode <= 0 {
			continue
		}
		sn := info.Season
		if !info.HasExplicitSeason && sn <= 0 {
			sn = 1
		}
		if !seenSeasons[sn] && len(seasons) < 5 {
			seenSeasons[sn] = true
			seasons = append(seasons, sn)
		}
	}
	if len(seasons) == 0 {
		return
	}
	fetchCtx, cancel := context.WithTimeout(engine.WithMetaRuntimeOptions(ctx, opts), 4*time.Second)
	defer cancel()
	titles := make(map[string]string)
	for _, sn := range seasons {
		sm, err := engine.FetchTMDBSeasonFull(fetchCtx, s.DB, tmdbKey, lang, proxyURL, "original", req.PickedTMDBID, sn)
		if err != nil {
			continue
		}
		for epNum, em := range sm.Episodes {
			if em.Title != "" && !engine.IsGenericEpisodeTitle(em.Title, "") {
				titles[fmt.Sprintf("S%02dE%02d", sn, epNum)] = em.Title
			}
		}
	}
	if len(titles) > 0 {
		req.EpisodeTitles = titles
	}
}

func (s *Server) handleRenameApply(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req engine.RenameRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	res, err := s.applyBatchRename(r.Context(), "我", "human", req)
	writeResult(w, res, err)
}

func (s *Server) handlePipelines(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		list, err := s.DB.ListPipelines()
		for i := range list {
			list[i] = store.MaskPipelineSecrets(list[i])
		}
		writeResult(w, list, err)
	case http.MethodPost, http.MethodPut:
		var in store.Pipeline
		if !decodeJSON(w, r, &in) {
			return
		}
		engine.SyncLegacyFieldsFromWorkflow(&in)
		saved, err := s.DB.SavePipeline(in)
		if err == nil {
			if !saved.Enabled && s.WebhookDisp != nil {
				s.WebhookDisp.CancelPipeline(saved.ID)
			}
			saved = store.MaskPipelineSecrets(saved)
			_ = s.Scheduler.Reload()
			_, _ = s.DB.RecordAuditAndUndo("我", "human", "任务调度", "保存了任务「"+saved.Name+"」", "pipeline.save", nil)
			s.Broadcast("pipeline", saved)
		}
		writeResult(w, saved, err)
	default:
		w.WriteHeader(405)
	}
}

func (s *Server) handlePipelineByID(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/v2/pipelines/")
	parts := strings.Split(rest, "/")
	id := parts[0]
	if len(parts) == 2 {
		if !requireMethod(w, r, http.MethodPost) {
			return
		}
		switch parts[1] {
		case "run":
			var in struct {
				Subpath        string `json:"subpath"`
				ForceOverwrite bool   `json:"forceOverwrite"`
			}
			if err := readJSONOptional(r, &in); err != nil {
				writeJSON(w, 400, map[string]string{"error": "请求参数 JSON 格式无效"})
				return
			}
			rec, err := s.Runner.Run(context.Background(), id, "manual", in.Subpath, in.ForceOverwrite, false)
			writeResult(w, rec, err)
			return
		case "stop":
			writeJSON(w, 200, map[string]bool{"stopped": s.Runner.Cancel(id)})
			return
		case "toggle":
			p, err := s.DB.GetPipeline(id)
			if err != nil {
				writeResult(w, nil, err)
				return
			}
			if s.Runner.IsRunning(id) || p.Status == "running" || p.Status == "queued" {
				writeJSON(w, http.StatusConflict, map[string]string{"error": "任务运行或排队中，请先停止后再启用/暂停"})
				return
			}
			p.Enabled = !p.Enabled
			if p.Enabled {
				p.Status = "idle"
			} else {
				p.Status = "paused"
			}
			saved, err := s.DB.SavePipeline(p)
			if err == nil && !saved.Enabled && s.WebhookDisp != nil {
				s.WebhookDisp.CancelPipeline(saved.ID)
			}
			_ = s.Scheduler.Reload()
			if err == nil {
				saved = store.MaskPipelineSecrets(saved)
				s.Broadcast("pipeline", saved)
			}
			writeResult(w, saved, err)
			return
		case "replace-strm":
			var in struct{ Find, Replace string }
			if !decodeJSON(w, r, &in) {
				return
			}
			payload, _ := json.Marshal(map[string]string{"id": id, "find": in.Find, "replace": in.Replace})
			res, err := s.Bus.Call(r.Context(), bus.AdminPrincipal(), "pipeline.rewrite_strm", payload)
			writeResult(w, res, err)
			return
		case "clear-output":
			n, err := s.clearPipelineOutput(r.Context(), "我", "human", id)
			writeResult(w, map[string]any{"cleared": n}, err)
			return
		case "reconstruct-cache":
			p, err := s.DB.GetPipeline(id)
			if err != nil {
				writeResult(w, nil, err)
				return
			}
			n, err := engine.ReconstructStrmCache(s.DB, p)
			writeResult(w, map[string]any{"reconstructed": n}, err)
			return
		}
	}
	if r.Method == http.MethodDelete && len(parts) == 1 && id != "" {
		prev, err := s.DB.GetPipeline(id)
		if err != nil {
			writeResult(w, nil, err)
			return
		}
		_ = s.Runner.Cancel(id)
		if s.WebhookDisp != nil {
			s.WebhookDisp.CancelPipeline(id)
		}
		if err := s.DB.DeletePipeline(id); err != nil {
			writeResult(w, nil, err)
			return
		}
		_ = s.Scheduler.Reload()
		s.Broadcast("pipeline", map[string]any{"id": id, "deleted": true})
		aid, _ := s.DB.RecordAuditAndUndo("我", "human", "任务调度", "删除了任务「"+prev.Name+"」", "pipeline.delete", prev)
		writeJSON(w, 200, map[string]any{"deleted": id, "auditId": aid})
		return
	}
	w.WriteHeader(405)
}

func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodDelete {
		writeResult(w, map[string]bool{"ok": true}, s.DB.ClearLogs())
		return
	}
	list, err := s.DB.ListLogs(200)
	writeResult(w, list, err)
}

func (s *Server) handleCleanupDismiss(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var in struct {
		ID int64 `json:"id"`
	}
	if err := readJSON(r, &in); err != nil {
		writeJSON(w, 400, map[string]string{"error": "请求参数 JSON 格式无效"})
		return
	}
	if in.ID <= 0 {
		writeJSON(w, 400, map[string]string{"error": "无效的待清理项 ID"})
		return
	}
	ok, curStatus, err := s.DB.DismissCleanupItem(in.ID, "用户已忽略")
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeJSON(w, 404, map[string]string{"error": "未找到对应的待清理项"})
			return
		}
		writeResult(w, nil, err)
		return
	}
	if !ok {
		writeJSON(w, 409, map[string]string{"error": fmt.Sprintf("该清理项当前状态为 %s，正在删除或已完成，无法忽略", curStatus)})
		return
	}
	_, _ = s.DB.RecordAuditAndUndo("我", "human", "延迟清理", fmt.Sprintf("忽略了待清理项 #%d", in.ID), "cleanup.dismiss", nil)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleCleanupExecute(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var in struct {
		IDs []int64 `json:"ids"`
	}
	if err := readJSON(r, &in); err != nil {
		writeJSON(w, 400, map[string]string{"error": "请求参数 JSON 格式无效"})
		return
	}
	if len(in.IDs) == 0 {
		writeJSON(w, 400, map[string]string{"error": "请选择至少一项待清理文件"})
		return
	}
	if len(in.IDs) > 200 {
		writeJSON(w, 400, map[string]string{"error": "单次最多清理 200 项文件，请分批提交"})
		return
	}
	opCtx, cancel := s.withShutdownCtx(r.Context())
	defer cancel()
	del, blk := engine.VerifyAndDeleteCleanupContext(opCtx, s.DB, in.IDs)
	_, _ = s.DB.RecordAuditAndUndo("我", "human", "延迟清理", fmt.Sprintf("复核清理 %d 项（拦截 %d 项）", del, blk), "cleanup.execute", nil)
	writeJSON(w, 200, map[string]int{"deleted": del, "blocked": blk})
}

func (s *Server) handleAuditUndo(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var in struct {
		ID string `json:"id"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if strings.TrimSpace(in.ID) == "" {
		writeJSON(w, 400, map[string]string{"error": "缺少待撤销的审计记录 ID"})
		return
	}
	writeResult(w, map[string]bool{"ok": true}, s.Bus.Undo(r.Context(), bus.AdminPrincipal(), in.ID))
}

func (s *Server) handlePluginUpdate(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/v2/plugins/")
	if strings.HasSuffix(rest, "/secret") {
		id := strings.TrimSuffix(rest, "/secret")
		s.handlePluginSecret(w, r, id)
		return
	}
	if !requireMethod(w, r, http.MethodPut, http.MethodPost) {
		return
	}
	id := rest
	var in struct {
		Enabled bool           `json:"enabled"`
		Config  map[string]any `json:"config"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if err := validatePluginEndpoints(id, in.Config); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := s.DB.SavePlugin(id, in.Enabled, in.Config); err != nil {
		writeResult(w, nil, err)
		return
	}
	if strings.HasPrefix(id, "ext_meta_") || id == "ext_scrape" {
		engine.ClearIdentifyCache()
	}
	if strings.HasPrefix(id, "ext_src_") || id == "ext_scrape" {
		if s.SubEngine != nil {
			s.SubEngine.ResetProviderStates()
		}
		if id == "ext_src_tg" && s.Scheduler != nil {
			_ = s.Scheduler.Reload()
		}
	}
	_, _ = s.DB.RecordAuditAndUndo("我", "human", "插件管理", "更新了插件「"+id+"」", "plugins.update", nil)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func sanitizeMediaWarpPublic(mw store.MediaWarpSettings) store.MediaWarpSettings {
	mw.SignSecret = ""
	mw.BaseURL = store.SanitizeURLSecrets(mw.BaseURL)
	mw.ProxyUpstream = store.SanitizeURLSecrets(mw.ProxyUpstream)
	if len(mw.ProxyInstances) > 0 {
		inst := make([]store.ProxyInstance, len(mw.ProxyInstances))
		copy(inst, mw.ProxyInstances)
		for i := range inst {
			inst[i].Upstream = store.SanitizeURLSecrets(inst[i].Upstream)
		}
		mw.ProxyInstances = inst
	}
	return mw
}

func (s *Server) handleMediaWarp(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		mw := s.resolveAutoMediaWarp(r)
		writeJSON(w, 200, map[string]any{"settings": sanitizeMediaWarpPublic(mw), "stats": s.MediaWarp.Stats(), "sampleUrl": s.MediaWarp.BuildSampleURL(mw)})
		return
	}
	if !requireMethod(w, r, http.MethodPut, http.MethodPost) {
		return
	}
	defer r.Body.Close()
	patchRaw, err := io.ReadAll(r.Body)
	if err != nil {
		writeResult(w, nil, err)
		return
	}
	s.mwMu.Lock()
	defer s.mwMu.Unlock()
	cur, err := s.DB.GetMediaWarpSettings()
	if err != nil {
		writeResult(w, nil, err)
		return
	}
	mediaServers, _ := s.DB.ListMediaServers()
	patchRaw = resolveMediaWarpPatchServers(patchRaw, mediaServers)
	merged, err := mergeMediaWarpPatch(cur, patchRaw, true)
	if err != nil {
		writeResult(w, nil, err)
		return
	}
	if err := validateMediaWarpCacheDir(merged.CacheDir, s.DataDir); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if merged.BaseURLAuto || strings.TrimSpace(merged.BaseURL) == "" {
		if detected := detectRequestBaseURL(r); detected != "" {
			if !(isLoopbackBaseURL(detected) && strings.TrimSpace(merged.BaseURL) != "" && !isLoopbackBaseURL(merged.BaseURL)) {
				merged.BaseURL = detected
			}
		} else if strings.TrimSpace(merged.BaseURL) == "" {
			if strings.TrimSpace(cur.BaseURL) != "" {
				merged.BaseURL = cur.BaseURL
			} else {
				merged.BaseURL = "http://127.0.0.1:8086"
			}
		}
	}
	if err := s.DB.SaveMediaWarpSettings(merged); err != nil {
		writeResult(w, nil, err)
		return
	}
	mw, _ := s.DB.GetMediaWarpSettings()
	s.MediaWarp.ConfigureCaches(mw)
	var proxyErr error
	if !s.Headless {
		proxyErr = s.MediaWarp.SyncProxy()
	}
	_, _ = s.DB.RecordAuditAndUndo("我", "human", "STRM 与反代", "更新了 STRM 代理与播放反代配置", "mediawarp.update", nil)
	res := map[string]any{"settings": sanitizeMediaWarpPublic(mw), "stats": s.MediaWarp.Stats(), "sampleUrl": s.MediaWarp.BuildSampleURL(mw)}
	if proxyErr != nil {
		res["warning"] = proxyErr.Error()
	}
	writeJSON(w, 200, res)
}

func (s *Server) handleMediaWarpCacheClear(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var in struct {
		Scope string `json:"scope"`
	}
	if err := readJSON(r, &in); err != nil && !errors.Is(err, io.EOF) {
		writeJSON(w, 400, map[string]string{"error": "请求参数 JSON 格式无效"})
		return
	}
	if in.Scope == "" {
		in.Scope = "all"
	}
	if in.Scope != "all" && in.Scope != "image" && in.Scope != "subtitle" {
		writeJSON(w, 400, map[string]string{"error": "无效的清理范围，仅支持 all/image/subtitle"})
		return
	}
	if err := s.MediaWarp.ClearCache(in.Scope); err != nil {
		writeResult(w, nil, err)
		return
	}
	_, _ = s.DB.RecordAuditAndUndo("我", "human", "播放与代理", "清理了 MediaWarp 缓存（"+cacheScopeLabel(in.Scope)+"）", "mediawarp.cache_clear", nil)
	writeJSON(w, 200, map[string]any{"ok": true, "scope": in.Scope, "stats": s.MediaWarp.Stats()})
}

func (s *Server) handleMediaServers(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		list, err := s.DB.ListMediaServers()
		for i := range list {
			list[i].HasAPIKey = list[i].APIKey != ""
			list[i].APIKey = ""
			list[i].Host = store.SanitizeURLSecrets(list[i].Host)
		}
		writeResult(w, list, err)
		return
	}
	if !requireMethod(w, r, http.MethodPut, http.MethodPost) {
		return
	}
	var list []store.MediaServer
	if !decodeJSON(w, r, &list) {
		return
	}
	for _, srv := range list {
		if err := validateSafeEndpointURL(srv.Host, "媒体服务器地址"); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
	}
	s.msMu.Lock()
	if err := s.DB.SaveMediaServers(list); err != nil {
		s.msMu.Unlock()
		writeResult(w, nil, err)
		return
	}
	saved, err := s.DB.ListMediaServers()
	s.msMu.Unlock()
	if err == nil {
		s.syncProxyWithMediaServers()
		_, _ = s.DB.RecordAuditAndUndo("我", "human", "媒体服务器", "更新了媒体服务器列表", "media_servers.save", nil)
	}
	for i := range saved {
		saved[i].HasAPIKey = saved[i].APIKey != ""
		saved[i].APIKey = ""
		saved[i].Host = store.SanitizeURLSecrets(saved[i].Host)
	}
	writeResult(w, saved, err)
}

func maskMediaServersPublic(list []store.MediaServer) []store.MediaServer {
	out := make([]store.MediaServer, len(list))
	copy(out, list)
	for i := range out {
		out[i].HasAPIKey = out[i].APIKey != ""
		out[i].APIKey = ""
		out[i].Host = store.SanitizeURLSecrets(out[i].Host)
	}
	return out
}

func (s *Server) handleMediaServerUpsert(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost, http.MethodPut) {
		return
	}
	var item store.MediaServer
	if !decodeJSON(w, r, &item) {
		return
	}
	item.Host = strings.TrimSpace(item.Host)
	if item.Host == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请填写服务器地址"})
		return
	}
	item.ID = strings.TrimSpace(item.ID)
	item.Type = strings.ToLower(strings.TrimSpace(item.Type))
	if item.Type == "" {
		item.Type = "emby"
	}
	item.Name = strings.TrimSpace(item.Name)
	if item.Name == "" {
		item.Name = strings.ToUpper(item.Type)
	}
	s.msMu.Lock()
	cur, err := s.DB.ListMediaServers()
	if err != nil {
		s.msMu.Unlock()
		writeResult(w, nil, err)
		return
	}
	matchedIdx := -1
	if item.ID != "" {
		for i := range cur {
			if cur[i].ID == item.ID {
				matchedIdx = i
				if strings.TrimSpace(item.APIKey) == "" && cur[i].APIKey != "" {
					item.APIKey = cur[i].APIKey
				}
				if store.ShouldPreserveURL(cur[i].Host, item.Host) {
					item.Host = cur[i].Host
				}
				break
			}
		}
	}
	if err := validateSafeEndpointURL(item.Host, "媒体服务器地址"); err != nil {
		s.msMu.Unlock()
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if item.ID == "" {
		item.ID = fmt.Sprintf("ms_%d", time.Now().UnixMilli())
	}
	if matchedIdx >= 0 {
		if item.Status == "" {
			item.Status = cur[matchedIdx].Status
		}
		cur[matchedIdx] = item
	} else {
		if item.Status == "" {
			item.Status = "idle"
		}
		cur = append(cur, item)
	}
	if err := s.DB.SaveMediaServers(cur); err != nil {
		s.msMu.Unlock()
		writeResult(w, nil, err)
		return
	}
	saved, err := s.DB.ListMediaServers()
	s.msMu.Unlock()
	if err == nil {
		s.syncProxyWithMediaServers()
		_, _ = s.DB.RecordAuditAndUndo("我", "human", "媒体服务器", "保存了媒体服务器「"+item.Name+"」", "media_servers.upsert", nil)
	}
	writeResult(w, maskMediaServersPublic(saved), err)
}

func (s *Server) handleMediaServerDelete(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodDelete) {
		return
	}
	id := strings.TrimSpace(strings.TrimPrefix(r.URL.Path, "/api/v2/media-servers/"))
	if id == "" || strings.Contains(id, "/") {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "缺少有效的媒体服务器 ID"})
		return
	}
	s.msMu.Lock()
	cur, err := s.DB.ListMediaServers()
	if err != nil {
		s.msMu.Unlock()
		writeResult(w, nil, err)
		return
	}
	removedName := id
	next := make([]store.MediaServer, 0, len(cur))
	for _, ms := range cur {
		if ms.ID == id {
			if ms.Name != "" {
				removedName = ms.Name
			}
			continue
		}
		next = append(next, ms)
	}
	if err := s.DB.SaveMediaServers(next); err != nil {
		s.msMu.Unlock()
		writeResult(w, nil, err)
		return
	}
	saved, err := s.DB.ListMediaServers()
	s.msMu.Unlock()
	if err == nil {
		s.syncProxyWithMediaServers()
		_, _ = s.DB.RecordAuditAndUndo("我", "human", "媒体服务器", "移除了媒体服务器「"+removedName+"」", "media_servers.delete", nil)
	}
	writeResult(w, maskMediaServersPublic(saved), err)
}

func (s *Server) syncProxyWithMediaServers() {
	s.mwMu.Lock()
	defer s.mwMu.Unlock()
	saved, err := s.DB.ListMediaServers()
	if err != nil {
		return
	}
	srvByID := make(map[string]store.MediaServer, len(saved))
	for _, ms := range saved {
		srvByID[ms.ID] = ms
	}
	if mw, merr := s.DB.GetMediaWarpSettings(); merr == nil && len(mw.ProxyInstances) > 0 {
		changed := false
		for i := range mw.ProxyInstances {
			msID := mw.ProxyInstances[i].MediaServerID
			if msID == "" {
				continue
			}
			if ms, ok := srvByID[msID]; ok {
				if mw.ProxyInstances[i].Upstream != ms.Host || mw.ProxyInstances[i].ServerType != ms.Type {
					mw.ProxyInstances[i].Upstream = ms.Host
					mw.ProxyInstances[i].ServerType = ms.Type
					changed = true
				}
			} else {
				mw.ProxyInstances[i].MediaServerID = ""
				mw.ProxyInstances[i].ServerType = "custom"
				changed = true
			}
		}
		if changed {
			_ = s.DB.SaveMediaWarpSettings(mw)
			if !s.Headless {
				_ = s.MediaWarp.SyncProxy()
			}
		}
	}
}

func (s *Server) handleMediaServerRefresh(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var in struct {
		ID   string `json:"id"`
		Path string `json:"path"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if in.ID == "" {
		writeJSON(w, 400, map[string]string{"error": "必须指定已保存的媒体服务器 ID"})
		return
	}
	servers, _ := s.DB.ListMediaServers()
	for _, srv := range servers {
		if srv.ID == in.ID {
			rerr := engine.TriggerMediaServerRefresh(r.Context(), srv, in.Path)
			if rerr != nil {
				rerr = errors.New(engine.SanitizeErrForLog(rerr))
			}
			writeResult(w, map[string]bool{"ok": true}, rerr)
			return
		}
	}
	writeJSON(w, 404, map[string]string{"error": "未找到对应的已保存媒体服务器"})
}

func auditStateRank(state string) int {
	switch state {
	case "DEAD_LINK":
		return 1
	case "MISSING":
		return 2
	case "DUPLICATE":
		return 3
	case "UNMATCHED":
		return 4
	default:
		return 5
	}
}

func capAuditAssets(assets []store.MediaAsset, limit int) []store.MediaAsset {
	if limit <= 0 || len(assets) == 0 {
		return []store.MediaAsset{}
	}
	cp := make([]store.MediaAsset, len(assets))
	copy(cp, assets)
	sort.SliceStable(cp, func(i, j int) bool {
		ri, rj := auditStateRank(cp[i].State), auditStateRank(cp[j].State)
		if ri != rj {
			return ri < rj
		}
		return strings.ToLower(cp[i].Title) < strings.ToLower(cp[j].Title)
	})
	if len(cp) > limit {
		return cp[:limit]
	}
	return cp
}

func (s *Server) handleLibraryAudit(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	dirProvided := r.URL.Query().Has("dir")
	dir := strings.TrimSpace(r.URL.Query().Get("dir"))
	if plugins, perr := s.DB.ListPlugins(); perr == nil {
		for _, pl := range plugins {
			if pl.ID == "ext_audit" {
				if !pl.Enabled {
					writeJSON(w, 403, map[string]string{"error": "「媒体库检查」插件已停用，请先在插件页启用"})
					return
				}
				if !dirProvided {
					if defDir, ok := pl.Config["auditDir"].(string); ok && strings.TrimSpace(defDir) != "" {
						dir = strings.TrimSpace(defDir)
					}
				}
				break
			}
		}
	}
	out, err := s.runUnifiedLibraryAuditDetailed(r.Context(), r.URL.Query().Get("storageId"), dir)
	if err != nil {
		if strings.Contains(err.Error(), "必须在本地存储根路径之内") {
			writeJSON(w, 403, map[string]string{"error": err.Error()})
			return
		}
		if strings.Contains(err.Error(), "非法路径") || strings.Contains(err.Error(), "未找到指定的") || strings.Contains(err.Error(), "已停用") {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		writeResult(w, nil, err)
		return
	}
	capped := capAuditAssets(out.Assets, 200)
	for i := range capped {
		capped[i].StrmTarget = store.SanitizeURLSecrets(capped[i].StrmTarget)
	}
	writeJSON(w, 200, map[string]any{
		"dir":              dir,
		"scannedRoot":      out.ScannedRoot,
		"stats":            out.Stats,
		"assets":           capped,
		"truncated":        len(out.Assets) > len(capped),
		"scanIncomplete":   out.ScanIncomplete,
		"incompleteReason": out.IncompleteReason,
		"failedDirs":       out.FailedDirs,
	})
}

func (s *Server) handleLibraryAssets(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	sid := strings.TrimSpace(r.URL.Query().Get("storageId"))
	stateFilter := strings.TrimSpace(r.URL.Query().Get("state"))
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	dbSID := sid
	if sid != "" {
		if st, serr := s.DB.GetStorage(sid, false); serr == nil && strings.EqualFold(st.DriverType, "local") {
			dbSID = "local"
		}
	}
	items, counts, truncated, err := s.DB.ListMediaAssetsByStorage(dbSID, stateFilter, q, 200)
	if err != nil {
		writeResult(w, nil, err)
		return
	}
	stats := map[string]int{
		"total":     counts["TOTAL"],
		"ok":        counts["OK"],
		"duplicate": counts["DUPLICATE"],
		"deadLink":  counts["DEAD_LINK"],
		"unmatched": counts["UNMATCHED"],
		"missing":   counts["MISSING"],
	}
	for i := range items {
		items[i].StrmTarget = store.SanitizeURLSecrets(items[i].StrmTarget)
	}
	writeJSON(w, 200, map[string]any{"stats": stats, "assets": items, "truncated": truncated})
}

func (s *Server) handleMcpClients(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		list, err := s.DB.ListMcpClients()
		writeResult(w, list, err)
		return
	}
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var in struct {
		Name  string   `json:"name"`
		Perms []string `json:"perms"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	allowed := map[string]bool{bus.PermRead: true, bus.PermRun: true, bus.PermConfig: true, bus.PermClean: true}
	filteredPerms := make([]string, 0, len(in.Perms))
	for _, perm := range in.Perms {
		if allowed[perm] {
			filteredPerms = append(filteredPerms, perm)
		}
	}
	if len(filteredPerms) == 0 {
		filteredPerms = []string{bus.PermRead}
	}
	c, rawKey, err := s.DB.CreateMcpClient(in.Name, filteredPerms)
	if err != nil {
		writeResult(w, nil, err)
		return
	}
	_, _ = s.DB.RecordAuditAndUndo("我", "human", "MCP", "签发了外部客户端密钥「"+c.Name+"」", "mcp.create", nil)
	writeJSON(w, 200, map[string]any{"client": c, "rawKey": rawKey})
}

func (s *Server) handleMcpClientDelete(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodDelete) {
		return
	}
	id := strings.TrimSpace(strings.TrimPrefix(r.URL.Path, "/api/v2/mcp/clients/"))
	if id == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "客户端 ID 不能为空"})
		return
	}
	if err := s.DB.RevokeMcpClient(id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "未找到对应的外部客户端密钥"})
			return
		}
		writeResult(w, nil, err)
		return
	}
	_, _ = s.DB.RecordAuditAndUndo("我", "human", "MCP", "吊销了外部客户端密钥 "+id, "mcp.revoke", nil)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) skillBaseURL(r *http.Request) string {
	if mw, err := s.DB.GetMediaWarpSettings(); err == nil && strings.TrimSpace(mw.BaseURL) != "" {
		return strings.TrimRight(strings.TrimSpace(mw.BaseURL), "/")
	}
	scheme := "http"
	if isRequestHTTPS(r) {
		scheme = "https"
	}
	if r.Host != "" {
		return scheme + "://" + r.Host
	}
	return ""
}

func (s *Server) writeSkillZip(w http.ResponseWriter, isHead bool) {
	zb, err := mcp.SkillBundleZip()
	if err != nil {
		writeResult(w, nil, err)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="cirro-mcp-skill.zip"`)
	w.Header().Set("Cache-Control", "public, max-age=300")
	w.Header().Set("Content-Length", strconv.Itoa(len(zb)))
	w.WriteHeader(http.StatusOK)
	if !isHead {
		_, _ = w.Write(zb)
	}
}

func (s *Server) handleMcpSkill(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	switch strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format"))) {
	case "json":
		raw, err := json.Marshal(mcp.SkillManifest(s.skillBaseURL(r)))
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "生成 Skill 清单失败"})
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=300")
		w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write(raw)
		}
		return
	case "zip":
		s.writeSkillZip(w, r.Method == http.MethodHead)
		return
	}
	b, err := mcp.SkillFile("SKILL.md")
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("X-Cirro-Skill-Bundle", mcp.SkillHTTPPrefix+"/bundle.zip")
	w.Header().Set("Cache-Control", "public, max-age=300")
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(b)
	}
}

func (s *Server) handleMcpSkillSub(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	sub := strings.TrimPrefix(r.URL.Path, "/api/v2/mcp/skill/")
	if sub == "bundle.zip" {
		s.writeSkillZip(w, r.Method == http.MethodHead)
		return
	}
	if !strings.HasPrefix(sub, "references/") || strings.Contains(sub, "..") || strings.Contains(sub, `\`) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	b, err := mcp.SkillFile(sub)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300")
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(b)
	}
}

type settingsResponse struct {
	store.SystemSettings
	HasMetaAIKey     bool `json:"hasMetaAiKey"`
	HasTgBridgeToken bool `json:"hasTgBridgeToken"`
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		sys, err := s.DB.GetSystemSettings()
		if err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "读取系统配置失败"})
			return
		}
		hasAI := strings.TrimSpace(sys.MetaAIAPIKey) != ""
		hasTG := strings.TrimSpace(sys.TgBridgeToken) != ""
		sys = store.SanitizeSystemSettings(sys, "")
		writeJSON(w, 200, settingsResponse{
			SystemSettings:   sys,
			HasMetaAIKey:     hasAI,
			HasTgBridgeToken: hasTG,
		})
		return
	}
	if !requireMethod(w, r, http.MethodPut, http.MethodPost) {
		return
	}
	var patch map[string]json.RawMessage
	if !decodeJSON(w, r, &patch) {
		return
	}
	s.settingsMu.Lock()
	prev, err := s.DB.GetSystemSettings()
	if err != nil {
		s.settingsMu.Unlock()
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "读取系统配置失败"})
		return
	}
	baseRaw, _ := json.Marshal(prev)
	var merged map[string]json.RawMessage
	_ = json.Unmarshal(baseRaw, &merged)
	hasNewMetaAIKey := false
	hasNewTgBridgeToken := false
	for k, v := range patch {
		// Use strings.EqualFold to defeat Unicode case-folding bypasses (e.g. U+017F 'ſ' -> 's').
		if strings.EqualFold(k, "adminPassword") || strings.EqualFold(k, "tmdbApiKey") || strings.EqualFold(k, "bangumiToken") ||
			strings.EqualFold(k, "fanartApiKey") || strings.EqualFold(k, "metaAiApiKey") ||
			strings.EqualFold(k, "tgBridgeToken") || strings.EqualFold(k, "tgIngestSecret") || strings.EqualFold(k, "notifyTgBotToken") {
			var strVal string
			if err := json.Unmarshal(v, &strVal); err != nil || store.IsRedactedPlaceholder(strVal) {
				continue
			}
			if strings.EqualFold(k, "metaAiApiKey") && strings.TrimSpace(strVal) != "" {
				hasNewMetaAIKey = true
			}
			if strings.EqualFold(k, "tgBridgeToken") && strings.TrimSpace(strVal) != "" {
				hasNewTgBridgeToken = true
			}
			for mk := range merged {
				if strings.EqualFold(mk, k) {
					delete(merged, mk)
				}
			}
		} else if strings.EqualFold(k, "proxyUrl") || strings.EqualFold(k, "tgBridgeUrl") || strings.EqualFold(k, "metaAiBaseUrl") || strings.EqualFold(k, "metaAiProxyUrl") ||
			strings.EqualFold(k, "tmdbApiBaseUrl") || strings.EqualFold(k, "tmdbImgBaseUrl") {
			var strVal string
			prevVal := prev.ProxyURL
			if strings.EqualFold(k, "tgBridgeUrl") {
				prevVal = prev.TgBridgeURL
			} else if strings.EqualFold(k, "metaAiBaseUrl") {
				prevVal = prev.MetaAIBaseURL
			} else if strings.EqualFold(k, "metaAiProxyUrl") {
				prevVal = prev.MetaAIProxyURL
			} else if strings.EqualFold(k, "tmdbApiBaseUrl") {
				prevVal = prev.TmdbAPIBaseURL
			} else if strings.EqualFold(k, "tmdbImgBaseUrl") {
				prevVal = prev.TmdbImgBaseURL
			}
			if err := json.Unmarshal(v, &strVal); err == nil {
				low := strings.ToLower(strVal)
				if strings.Contains(low, "<redacted>") || strings.Contains(low, "%3credacted%3e") || strings.Contains(low, "[redacted") ||
					(prevVal != "" && store.ShouldPreserveURL(prevVal, strVal)) {
					continue
				}
			}
			for mk := range merged {
				if strings.EqualFold(mk, k) && mk != k {
					delete(merged, mk)
				}
			}
		} else if strings.EqualFold(k, "webhookToken") {
			var strVal string
			if err := json.Unmarshal(v, &strVal); err != nil || store.IsRedactedPlaceholder(strVal) {
				continue
			}
			for mk := range merged {
				if strings.EqualFold(mk, k) && mk != k {
					delete(merged, mk)
				}
			}
		} else if strings.EqualFold(k, "notifyWebhookUrl") || strings.EqualFold(k, "notifyMuseUrl") {
			var strVal string
			prevVal := prev.NotifyWebhookURL
			if strings.EqualFold(k, "notifyMuseUrl") {
				prevVal = prev.NotifyMuseURL
			}
			if err := json.Unmarshal(v, &strVal); err == nil && prevVal != "" &&
				(strVal == store.SanitizeEndpointURL(prevVal) || store.ContainsRedactedURLMarker(strVal)) {
				continue
			}
			for mk := range merged {
				if strings.EqualFold(mk, k) && mk != k {
					delete(merged, mk)
				}
			}
		} else {
			for mk := range merged {
				if strings.EqualFold(mk, k) && mk != k {
					delete(merged, mk)
				}
			}
		}
		merged[k] = v
	}
	mergedRaw, _ := json.Marshal(merged)
	var in store.SystemSettings
	if err := json.Unmarshal(mergedRaw, &in); err != nil {
		s.settingsMu.Unlock()
		writeResult(w, nil, err)
		return
	}
	if in.MaxRetries < 0 || in.MaxRetries > 20 {
		s.settingsMu.Unlock()
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "失败重试次数 maxRetries 必须在 0 到 20 之间"})
		return
	}
	normProxy, perr := store.ValidateProxyURL(in.ProxyURL)
	if perr != nil {
		s.settingsMu.Unlock()
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": perr.Error()})
		return
	}
	in.ProxyURL = normProxy
	normAIProxy, aperr := store.ValidateProxyURL(in.MetaAIProxyURL)
	if aperr != nil {
		s.settingsMu.Unlock()
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "AI 代理地址无效：" + aperr.Error()})
		return
	}
	in.MetaAIProxyURL = normAIProxy
	if strings.TrimSpace(in.MetaAIBaseURL) != "" {
		_, normAIBase, berr := engine.ValidateAIBaseURL(in.MetaAIBaseURL)
		if berr != nil {
			s.settingsMu.Unlock()
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": berr.Error()})
			return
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
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
	}
	if strings.TrimSpace(in.TmdbAPIBaseURL) != "" {
		cleanBase, verr := store.ValidateTMDBEndpointURL(in.TmdbAPIBaseURL)
		if verr != nil {
			s.settingsMu.Unlock()
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "替代 TMDB API 地址无效：" + verr.Error()})
			return
		}
		in.TmdbAPIBaseURL = cleanBase
	}
	if strings.TrimSpace(in.TmdbImgBaseURL) != "" {
		cleanImg, verr := store.ValidateTMDBEndpointURL(in.TmdbImgBaseURL)
		if verr != nil {
			s.settingsMu.Unlock()
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "替代 TMDB 图片地址无效：" + verr.Error()})
			return
		}
		in.TmdbImgBaseURL = cleanImg
	}
	hasAITimeoutPatch := false
	hasAITranslatePatch := false
	for k := range patch {
		if strings.EqualFold(k, "metaAiTimeoutSec") {
			hasAITimeoutPatch = true
		} else if strings.EqualFold(k, "metaAiTranslateEnabled") {
			hasAITranslatePatch = true
		}
	}
	if hasAITimeoutPatch && in.MetaAITimeoutSec != 0 && (in.MetaAITimeoutSec < 5 || in.MetaAITimeoutSec > 120) {
		s.settingsMu.Unlock()
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "AI 请求超时时间必须在 5 到 120 秒之间"})
		return
	}
	if store.IsRedactedPlaceholder(in.AdminPassword) {
		in.AdminPassword = prev.AdminPassword
	} else if len(in.AdminPassword) > 256 {
		s.settingsMu.Unlock()
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "管理密码长度不能超过 256 字符"})
		return
	}
	pwChanged := in.AdminPassword != "" && in.AdminPassword != prev.AdminPassword
	if pwChanged || (in.AdminPassword != "" && !strings.HasPrefix(in.AdminPassword, "pbkdf2v1$")) {
		in.AdminPassword = store.HashPassword(in.AdminPassword)
	}
	if in.AuthEnabled && in.AdminPassword == "" {
		s.settingsMu.Unlock()
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "启用管理端登录保护前请先设置管理密码"})
		return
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
		writeResult(w, nil, err)
		return
	}
	if pwChanged || (in.AuthEnabled && !prev.AuthEnabled) {
		s.clearSessions()
	}
	if in.AuthEnabled && in.AdminPassword != "" && (pwChanged || !prev.AuthEnabled) {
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
	}
	if in.ProxyURL != prev.ProxyURL && s.SubEngine != nil {
		s.SubEngine.ResetProviderStates()
	}
	_ = s.Scheduler.Reload()
	if hasAITranslatePatch {
		if syncErr := s.DB.SyncExtZhAIFallback(in.MetaAITranslateEnabled); syncErr != nil {
			log.Printf("[settings] SyncExtZhAIFallback failed: %v", syncErr)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "同步元数据汉化插件 AI 回退设置失败：" + syncErr.Error()})
			return
		}
	}
	hasAI := strings.TrimSpace(in.MetaAIAPIKey) != ""
	hasTG := strings.TrimSpace(in.TgBridgeToken) != ""
	in = store.SanitizeSystemSettings(in, "")
	writeJSON(w, 200, settingsResponse{
		SystemSettings:   in,
		HasMetaAIKey:     hasAI,
		HasTgBridgeToken: hasTG,
	})
}

func sanitizeMCPAuditPath(rawP string) string {
	norm := strings.ReplaceAll(strings.TrimSpace(rawP), `\`, "/")
	if norm == "" {
		return ""
	}
	// Distinguish Windows drive paths (e.g. "C:/media/foo" or "C:/") from cloud virtual prefixes ("st_id:/foo").
	if len(norm) >= 2 && norm[1] == ':' &&
		((norm[0] >= 'a' && norm[0] <= 'z') || (norm[0] >= 'A' && norm[0] <= 'Z')) {
		rest := strings.TrimRight(norm[2:], "/")
		if rest == "" {
			return "/"
		}
		return path.Base(rest)
	}
	if idx := strings.IndexByte(norm, ':'); idx > 1 && !strings.Contains(norm[:idx], "/") &&
		(idx+1 < len(norm) && norm[idx+1] == '/') {
		rest := strings.TrimRight(norm[idx+1:], "/")
		if rest == "" {
			return norm[:idx+1] + "/"
		}
		return norm[:idx+1] + path.Base(rest)
	}
	if strings.TrimRight(norm, "/") == "" {
		return "/"
	}
	return path.Base(strings.TrimRight(norm, "/"))
}

func redactProxySecretInMsg(msg string, pu *url.URL) string {
	out := engine.SanitizeErrForLog(errors.New(msg))
	if pu != nil && pu.User != nil {
		if pwd, ok := pu.User.Password(); ok && pwd != "" {
			out = strings.ReplaceAll(out, pwd, "<redacted>")
		}
		if user := pu.User.Username(); user != "" {
			out = strings.ReplaceAll(out, user, "<redacted>")
		}
	}
	return out
}

func canonicalAIOrigin(u *url.URL) string {
	if u == nil {
		return ""
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	port := strings.TrimSpace(u.Port())
	if port == "" {
		if scheme == "https" {
			port = "443"
		} else if scheme == "http" {
			port = "80"
		}
	}
	return scheme + "://" + net.JoinHostPort(host, port)
}

func (s *Server) handleSettingsAIPresets(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	sys, _ := s.DB.GetSystemSettings()
	proxyURL := engine.ResolveAIProxyURL(sys)
	refreshRaw := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("refresh")))
	forceRefresh := refreshRaw == "1" || refreshRaw == "true"
	catalog := engine.GetAIPresetCatalog(r.Context(), s.DB, proxyURL, forceRefresh)
	writeJSON(w, 200, catalog)
}

func (s *Server) handleSettingsTestAI(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req struct {
		BaseURL       string `json:"baseUrl"`
		APIKey        string `json:"apiKey"`
		Model         string `json:"model"`
		UseProxy      *bool  `json:"useProxy"`
		ProxyURL      string `json:"proxyUrl"`
		UseSavedProxy bool   `json:"useSavedProxy"`
		TimeoutSec    int    `json:"timeoutSec"`
	}
	if err := readJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式无效"})
		return
	}
	sys, err := s.DB.GetSystemSettings()
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "读取系统配置失败"})
		return
	}
	rawBase := strings.TrimSpace(req.BaseURL)
	if rawBase == "" || store.ContainsRedactedURLMarker(rawBase) ||
		(sys.MetaAIBaseURL != "" && rawBase == store.SanitizeURLSecrets(sys.MetaAIBaseURL)) {
		rawBase = strings.TrimSpace(sys.MetaAIBaseURL)
	}
	parsedBase, normBase, verr := engine.ValidateAIBaseURL(rawBase)
	if verr != nil {
		writeJSON(w, 200, map[string]any{"ok": false, "error": verr.Error()})
		return
	}

	useProxy := sys.MetaAIUseProxy
	if req.UseProxy != nil {
		useProxy = *req.UseProxy
	}
	rawProxy := strings.TrimSpace(req.ProxyURL)
	if rawProxy == "" && req.UseSavedProxy {
		rawProxy = strings.TrimSpace(sys.MetaAIProxyURL)
	} else if rawProxy != "" {
		if store.ContainsRedactedURLMarker(rawProxy) ||
			(sys.MetaAIProxyURL != "" && rawProxy == store.SanitizeURLSecrets(sys.MetaAIProxyURL)) {
			rawProxy = strings.TrimSpace(sys.MetaAIProxyURL)
		}
	}
	effectiveProxy := ""
	if rawProxy != "" {
		normProxy, perr := store.ValidateProxyURL(rawProxy)
		if perr != nil {
			writeJSON(w, 200, map[string]any{"ok": false, "error": "AI 代理地址无效：" + perr.Error()})
			return
		}
		if pu, perr2 := url.Parse(normProxy); perr2 == nil && store.IsBlockedProxyHost(pu.Hostname()) {
			writeJSON(w, 200, map[string]any{"ok": false, "error": "出于安全限制，禁止将云元数据或保留地址作为代理服务器"})
			return
		}
		effectiveProxy = normProxy
	} else if useProxy {
		effectiveProxy = strings.TrimSpace(sys.ProxyURL)
	}

	apiKey := strings.TrimSpace(req.APIKey)
	if store.IsRedactedPlaceholder(apiKey) {
		prevBase := strings.TrimSpace(sys.MetaAIBaseURL)
		sameOrigin := false
		if prevBase != "" {
			if prevParsed, _, perr := engine.ValidateAIBaseURL(prevBase); perr == nil {
				sameOrigin = canonicalAIOrigin(parsedBase) == canonicalAIOrigin(prevParsed)
			}
		}
		normEffProxy := strings.TrimRight(strings.ToLower(strings.TrimSpace(effectiveProxy)), "/")
		normSavedProxy := strings.TrimRight(strings.ToLower(strings.TrimSpace(engine.ResolveAIProxyURL(sys))), "/")
		normGlobalProxy := strings.TrimRight(strings.ToLower(strings.TrimSpace(sys.ProxyURL)), "/")
		sameProxy := normEffProxy == normSavedProxy || normEffProxy == "" || (normGlobalProxy != "" && normEffProxy == normGlobalProxy)
		if sameOrigin && sameProxy && strings.TrimSpace(sys.MetaAIAPIKey) != "" {
			apiKey = strings.TrimSpace(sys.MetaAIAPIKey)
		} else if prevBase != "" && !sameOrigin {
			writeJSON(w, 200, map[string]any{"ok": false, "error": "修改接口地址后请填写新的 API 密钥再测试"})
			return
		} else if !sameProxy && strings.TrimSpace(sys.MetaAIAPIKey) != "" {
			writeJSON(w, 200, map[string]any{"ok": false, "error": "修改代理地址后请填写新的 API 密钥再测试"})
			return
		} else {
			writeJSON(w, 200, map[string]any{"ok": false, "error": "请先填写 API 密钥"})
			return
		}
	}

	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = strings.TrimSpace(sys.MetaAIModel)
	}

	timeout := engine.ResolveAITimeout(sys)
	if req.TimeoutSec > 0 {
		timeout = engine.ClampAITimeout(req.TimeoutSec)
	}
	res := engine.TestAIConnection(r.Context(), normBase, apiKey, model, effectiveProxy, timeout)
	writeJSON(w, 200, res)
}

func (s *Server) handleSettingsTestProxy(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req struct {
		ProxyURL string `json:"proxyUrl"`
	}
	if err := readJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式无效"})
		return
	}
	raw := strings.TrimSpace(req.ProxyURL)
	if raw != "" {
		if store.ContainsRedactedURLMarker(raw) {
			if sys, err := s.DB.GetSystemSettings(); err == nil && strings.TrimSpace(sys.ProxyURL) != "" {
				raw = strings.TrimSpace(sys.ProxyURL)
			}
		} else if sys, err := s.DB.GetSystemSettings(); err == nil && strings.TrimSpace(sys.ProxyURL) != "" && raw == store.SanitizeURLSecrets(sys.ProxyURL) {
			raw = strings.TrimSpace(sys.ProxyURL)
		}
	}
	if raw == "" {
		writeJSON(w, 200, map[string]any{"ok": false, "error": "请先填写代理地址"})
		return
	}
	norm, err := store.ValidateProxyURL(raw)
	if err != nil {
		writeJSON(w, 200, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	pu, err := url.Parse(norm)
	if err != nil {
		writeJSON(w, 200, map[string]any{"ok": false, "error": "代理地址解析失败"})
		return
	}
	host := pu.Hostname()
	if store.IsBlockedProxyHost(host) {
		writeJSON(w, 200, map[string]any{"ok": false, "tcpOk": false, "error": "出于安全限制，禁止将云元数据或保留地址作为代理服务器"})
		return
	}
	port := pu.Port()
	if port == "" {
		switch strings.ToLower(pu.Scheme) {
		case "https":
			port = "443"
		case "socks5", "socks5h":
			port = "1080"
		default:
			port = "80"
		}
	}
	addr := net.JoinHostPort(host, port)

	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	defer cancel()

	// Step 1: resolve and verify proxy host IPs before TCP dialing (blocks metadata/link-local/CGNAT rebinding).
	start := time.Now()
	ips, lerr := net.DefaultResolver.LookupIPAddr(ctx, host)
	if lerr != nil || len(ips) == 0 {
		writeJSON(w, 200, map[string]any{
			"ok":    false,
			"tcpOk": false,
			"error": fmt.Sprintf("无法解析代理服务器域名（%s）", host),
		})
		return
	}
	for _, ip := range ips {
		if a, ok := netip.AddrFromSlice(ip.IP); ok {
			if store.IsBlockedProxyHost(a.Unmap().String()) {
				writeJSON(w, 200, map[string]any{"ok": false, "tcpOk": false, "error": "出于安全限制，禁止将云元数据或保留地址作为代理服务器"})
				return
			}
		}
	}
	tcpDialer := &net.Dialer{Timeout: 3 * time.Second}
	var conn net.Conn
	var derr error
	var pinnedAddr string
	for _, ip := range ips {
		hostIP := ip.IP.String()
		if ip.Zone != "" {
			hostIP += "%" + ip.Zone
		}
		candidateAddr := net.JoinHostPort(hostIP, port)
		conn, derr = tcpDialer.DialContext(ctx, "tcp", candidateAddr)
		if derr == nil {
			pinnedAddr = candidateAddr
			break
		}
	}
	if derr != nil {
		writeJSON(w, 200, map[string]any{
			"ok":    false,
			"tcpOk": false,
			"error": fmt.Sprintf("无法连接代理服务器（%s）：%s", addr, redactProxySecretInMsg(derr.Error(), pu)),
		})
		return
	}
	_ = conn.Close()

	// Step 2: real outbound probe through the proxy using the pinned IP from Step 1 (prevents DNS rebinding TOCTOU).
	pinnedDialer := &net.Dialer{Timeout: 4 * time.Second}
	tr := &http.Transport{
		DialContext: func(dctx context.Context, network, _ string) (net.Conn, error) {
			return pinnedDialer.DialContext(dctx, network, pinnedAddr)
		},
		TLSHandshakeTimeout: 4 * time.Second,
		DisableKeepAlives:   true,
	}
	switch strings.ToLower(pu.Scheme) {
	case "http", "https":
		tr.Proxy = http.ProxyURL(pu)
	case "socks5", "socks5h":
		var auth *proxy.Auth
		if pu.User != nil {
			pwd, _ := pu.User.Password()
			auth = &proxy.Auth{User: pu.User.Username(), Password: pwd}
		}
		sd, serr := proxy.SOCKS5("tcp", pinnedAddr, auth, pinnedDialer)
		if serr != nil {
			writeJSON(w, 200, map[string]any{
				"ok":    false,
				"tcpOk": true,
				"error": fmt.Sprintf("SOCKS5 代理初始化失败：%s", redactProxySecretInMsg(serr.Error(), pu)),
			})
			return
		}
		if ctxDialer, ok := sd.(proxy.ContextDialer); ok {
			tr.DialContext = ctxDialer.DialContext
		} else {
			tr.DialContext = func(_ context.Context, network, target string) (net.Conn, error) {
				return sd.Dial(network, target)
			}
		}
	}
	defer tr.CloseIdleConnections()

	client := &http.Client{
		Transport: tr,
		Timeout:   5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	probeReq, rerr := http.NewRequestWithContext(ctx, http.MethodGet, "https://www.gstatic.com/generate_204", nil)
	if rerr != nil {
		writeJSON(w, 200, map[string]any{"ok": false, "tcpOk": true, "error": "创建探测请求失败"})
		return
	}
	resp, herr := client.Do(probeReq)
	latencyMs := time.Since(start).Milliseconds()
	if herr != nil {
		writeJSON(w, 200, map[string]any{
			"ok":        false,
			"tcpOk":     true,
			"latencyMs": latencyMs,
			"error":     fmt.Sprintf("代理端口可达，但外网转发失败：%s", redactProxySecretInMsg(herr.Error(), pu)),
		})
		return
	}
	_ = resp.Body.Close()
	if resp.StatusCode >= 400 {
		writeJSON(w, 200, map[string]any{
			"ok":        false,
			"tcpOk":     true,
			"latencyMs": latencyMs,
			"error":     fmt.Sprintf("代理端口可达，但探测返回异常状态 HTTP %d", resp.StatusCode),
		})
		return
	}
	writeJSON(w, 200, map[string]any{
		"ok":        true,
		"tcpOk":     true,
		"latencyMs": latencyMs,
		"latency":   fmt.Sprintf("%d ms", latencyMs),
		"detail":    "代理连接正常，外网访问畅通",
	})
}

func hasNonEmptyCI(cfg map[string]any, key string) bool {
	for k, v := range cfg {
		if strings.EqualFold(strings.TrimSpace(k), key) {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				return true
			}
		}
	}
	return false
}

func (s *Server) handlePluginSecret(w http.ResponseWriter, r *http.Request, id string) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	if !strings.HasPrefix(id, "ext_src_") {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "不支持查看该插件字段"})
		return
	}
	field := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("field")))
	if field != "password" && field != "cookie" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "仅支持查看 password 或 cookie 字段"})
		return
	}
	list, err := s.DB.ListPlugins()
	if err != nil {
		writeResult(w, nil, err)
		return
	}
	for _, pl := range list {
		if pl.ID != id {
			continue
		}
		val := ""
		if pl.Config != nil {
			for k, v := range pl.Config {
				if strings.EqualFold(strings.TrimSpace(k), field) {
					if sv, ok := v.(string); ok {
						val = sv
					}
					break
				}
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Pragma", "no-cache")
		writeJSON(w, http.StatusOK, map[string]any{
			"field":    field,
			"value":    val,
			"hasValue": strings.TrimSpace(val) != "",
		})
		return
	}
	writeJSON(w, http.StatusNotFound, map[string]string{"error": "内置插件不存在"})
}

func buildCookiePreview(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	count := 0
	firstKey := ""
	for _, part := range strings.Split(s, ";") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			continue
		}
		k := strings.TrimSpace(kv[0])
		if k == "" {
			continue
		}
		count++
		if firstKey == "" {
			rs := []rune(k)
			if len(rs) > 24 {
				k = string(rs[:24])
			}
			firstKey = k
		}
	}
	if count == 0 {
		return "••••••"
	}
	if firstKey != "" {
		return fmt.Sprintf("%s=••••••（共 %d 项）", firstKey, count)
	}
	return fmt.Sprintf("••••••（共 %d 项）", count)
}

func maskPluginItem(item *store.PluginItem) {
	maskPluginItemWithSys(item, store.SystemSettings{})
}

func maskPluginItemWithSys(item *store.PluginItem, sys store.SystemSettings) {
	var hasPassword, hasCookie, hasTgBridgeToken, hasTgIngestSecret bool
	var hasTmdbKey, hasBangumiToken, hasFanartKey bool
	var cookiePreview string
	if item.ID == "ext_meta_tmdb" && strings.TrimSpace(sys.TmdbAPIKey) != "" {
		hasTmdbKey = true
	} else if item.ID == "ext_meta_bangumi" && strings.TrimSpace(sys.BangumiToken) != "" {
		hasBangumiToken = true
	} else if item.ID == "ext_meta_fanart" && strings.TrimSpace(sys.FanartAPIKey) != "" {
		hasFanartKey = true
	}
	if item.Config != nil {
		// Capture boolean presence hints before masking clears secret values (note MaskExtra also strips "hasCookie").
		if item.ID == "ext_src_gying" || item.ID == "ext_src_zy4k" {
			hasPassword = hasNonEmptyCI(item.Config, "password")
			hasCookie = hasNonEmptyCI(item.Config, "cookie")
		} else if item.ID == "ext_src_seedhub" || item.ID == "ext_src_aipan" {
			hasCookie = hasNonEmptyCI(item.Config, "cookie")
		} else if item.ID == "ext_src_tg" {
			hasTgBridgeToken = hasNonEmptyCI(item.Config, "tgBridgeToken")
			hasTgIngestSecret = hasNonEmptyCI(item.Config, "tgIngestSecret")
		} else if item.ID == "ext_meta_tmdb" {
			hasTmdbKey = hasTmdbKey || hasNonEmptyCI(item.Config, "tmdbApiKey")
		} else if item.ID == "ext_meta_bangumi" {
			hasBangumiToken = hasBangumiToken || hasNonEmptyCI(item.Config, "bangumiToken")
		} else if item.ID == "ext_meta_fanart" {
			hasFanartKey = hasFanartKey || hasNonEmptyCI(item.Config, "fanartApiKey")
		}
		if hasCookie {
			for k, v := range item.Config {
				if strings.EqualFold(strings.TrimSpace(k), "cookie") {
					if sv, ok := v.(string); ok {
						cookiePreview = buildCookiePreview(sv)
					}
					break
				}
			}
		}
	}
	item.Config = store.MaskExtra(item.Config)
	if hasPassword || hasCookie || hasTgBridgeToken || hasTgIngestSecret || hasTmdbKey || hasBangumiToken || hasFanartKey {
		if item.Config == nil {
			item.Config = map[string]any{}
		}
		if hasPassword {
			item.Config["hasPassword"] = true
		}
		if hasCookie {
			item.Config["hasCookie"] = true
			if cookiePreview != "" {
				item.Config["cookiePreview"] = cookiePreview
			}
		}
		if hasTgBridgeToken {
			item.Config["hasTgBridgeToken"] = true
		}
		if hasTgIngestSecret {
			item.Config["hasTgIngestSecret"] = true
		}
		if hasTmdbKey {
			item.Config["hasTmdbKey"] = true
		}
		if hasBangumiToken {
			item.Config["hasBangumiToken"] = true
		}
		if hasFanartKey {
			item.Config["hasFanartKey"] = true
		}
	}
	for i := range item.Fields {
		k := strings.ToLower(strings.TrimSpace(item.Fields[i].Key))
		if strings.Contains(k, "token") || strings.Contains(k, "secret") || strings.Contains(k, "password") || strings.Contains(k, "apikey") || strings.Contains(k, "api_key") || strings.Contains(k, "cookie") || k == "passwd" || k == "passcode" {
			item.Fields[i].Val = ""
		} else if k == "proxyurl" || k == "proxy_url" || k == "aibaseurl" || k == "ai_base_url" || k == "cfsolverurl" || k == "cf_solver_url" || k == "tmdbapibaseurl" || k == "tmdb_api_base_url" || k == "tmdbimgbaseurl" || k == "tmdb_img_base_url" || k == "host" || k == "baseurl" || k == "base_url" || k == "tgbridgeurl" || k == "tg_bridge_url" || k == "endpoint" || k == "upstream" {
			if sv, ok := item.Fields[i].Val.(string); ok && sv != "" {
				item.Fields[i].Val = store.SanitizeURLSecrets(sv)
			}
		}
	}
}

func (s *Server) handleWebhookReset(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	s.settingsMu.Lock()
	sys, _ := s.DB.GetSystemSettings()
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	sys.WebhookToken = "wh_" + hex.EncodeToString(b)
	_ = s.DB.SaveSystemSettings(sys)
	s.settingsMu.Unlock()
	_, _ = s.DB.RecordAuditAndUndo("我", "human", "外部回调", "重置了回调安全密钥", "webhook.reset", nil)
	writeJSON(w, 200, map[string]string{"webhookToken": sys.WebhookToken})
}

func (s *Server) handleAuthQRStart(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var in struct {
		DriverType string            `json:"driverType"`
		Name       string            `json:"name"`
		Extra      map[string]string `json:"extra"`
	}
	if err := readJSONOptional(r, &in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求参数 JSON 格式无效"})
		return
	}
	if err := rejectAuthBaseOverride(in.Extra); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	sess, err := s.AuthSess.StartContext(r.Context(), in.DriverType, in.Name, in.Extra)
	if err != nil {
		writeResult(w, nil, err)
		return
	}
	writeJSON(w, 200, sess)
}

func (s *Server) handleAuthQRPoll(w http.ResponseWriter, r *http.Request) {
	sid := strings.TrimPrefix(r.URL.Path, "/api/v2/storages/auth/qr/")
	sess, ok := s.AuthSess.PollContext(r.Context(), sid)
	if !ok {
		writeJSON(w, 404, map[string]string{"error": "会话不存在或已过期"})
		return
	}
	writeJSON(w, 200, sess)
}

func (s *Server) handleFSStrmURL(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	sid := strings.TrimSpace(r.URL.Query().Get("storageId"))
	filePath := strings.TrimSpace(r.URL.Query().Get("path"))
	fileID := r.URL.Query().Get("fileId")
	format := r.URL.Query().Get("format")
	if sid == "" || filePath == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "storageId 和 path 不能为空"})
		return
	}
	if hasDotDotSegment(filePath) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "路径不能包含非法穿越段（..）"})
		return
	}
	if format == "" {
		format = "fileid"
	}
	st, err := s.DB.GetStorage(sid, true)
	if err != nil {
		writeResult(w, nil, err)
		return
	}
	drv, err := storage.OpenDriverWithDB(s.DB, st)
	if err != nil {
		writeResult(w, nil, err)
		return
	}
	mw, _ := s.DB.GetMediaWarpSettings()
	sys, _ := s.DB.GetSystemSettings()
	entry := storage.Entry{FileID: fileID, Path: filePath, Name: filepath.Base(filePath)}
	u := engine.BuildStrmContent(format, "", "", sid, entry, strings.TrimPrefix(filePath, "/"), drv, mw, sys.URLEncode, engine.ResolvedPlugin{}, engine.ResolvedPlugin{})
	writeJSON(w, 200, map[string]string{"url": u})
}

func (s *Server) handleFSIdentify(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var in struct {
		Source    string `json:"source"` // tmdb | bangumi
		MediaType string `json:"mediaType"`
		Query     string `json:"query"`
		Year      string `json:"year"`
		Lang      string `json:"lang"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if strings.TrimSpace(in.Query) == "" {
		writeJSON(w, 400, map[string]string{"error": "请输入要搜索的片名关键词"})
		return
	}
	var scrapeCfg map[string]any
	plugins, perr := s.DB.ListPlugins()
	if perr == nil {
		for _, pl := range plugins {
			if pl.ID == "ext_scrape" {
				if !pl.Enabled {
					writeJSON(w, 403, map[string]string{"error": "「元数据管理」插件已停用，请先在插件页启用"})
					return
				}
				scrapeCfg = pl.Config
			}
		}
	}
	start := time.Now()
	sys, _ := s.DB.GetSystemSettings()
	opts := engine.BuildMetaRuntimeOptionsWithPlugins(sys, scrapeCfg, plugins)
	idCtx := engine.WithMetaRuntimeOptions(r.Context(), opts)
	lang := in.Lang
	if lang == "" {
		lang = sys.TmdbLang
	}
	switch strings.ToLower(strings.TrimSpace(in.Source)) {
	case "bangumi":
		if opts.MetaSourcesApplied && !opts.BangumiEnabled {
			writeJSON(w, 403, map[string]string{"error": "「Bangumi」数据源插件已停用，请先在插件页启用"})
			return
		}
		bCtx, bCancel := context.WithTimeout(idCtx, 8*time.Second)
		res, err := engine.IdentifyBangumiSmart(bCtx, sys.BangumiToken, engine.MetaSourceProxy(idCtx, "bangumi", sys.ProxyURL), in.Query)
		bCancel()
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": engine.SanitizeErrForLog(err)})
			return
		}
		if res == nil {
			res = []engine.MediaIdentifyResult{}
		}
		writeJSON(w, 200, map[string]any{"results": res, "elapsedMs": time.Since(start).Milliseconds()})
		return
	case "douban":
		if opts.MetaSourcesApplied && !opts.DoubanEnabled {
			writeJSON(w, 403, map[string]string{"error": "「豆瓣」数据源插件已停用，请先在插件页启用"})
			return
		}
		res, err := engine.IdentifyDouban(idCtx, engine.MetaSourceProxy(idCtx, "douban", sys.ProxyURL), in.MediaType, in.Query, in.Year)
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": engine.SanitizeErrForLog(err)})
			return
		}
		if res == nil {
			res = []engine.MediaIdentifyResult{}
		}
		writeJSON(w, 200, map[string]any{"results": res, "elapsedMs": time.Since(start).Milliseconds()})
		return
	case "all", "hybrid":
		res, err := engine.IdentifyAllSources(idCtx, s.DB, sys, in.MediaType, in.Query, in.Year, lang)
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": engine.SanitizeErrForLog(err)})
			return
		}
		if res == nil {
			res = []engine.MediaIdentifyResult{}
		}
		writeJSON(w, 200, map[string]any{"results": res, "elapsedMs": time.Since(start).Milliseconds()})
		return
	}
	if opts.MetaSourcesApplied && !opts.TMDBEnabled {
		writeJSON(w, 403, map[string]string{"error": "「TMDB」数据源插件已停用，请先在插件页启用"})
		return
	}
	res, err := engine.IdentifyTMDB(idCtx, sys.TmdbAPIKey, lang, engine.MetaSourceProxy(idCtx, "tmdb", sys.ProxyURL), in.MediaType, in.Query, in.Year)
	if err != nil {
		if strings.Contains(err.Error(), "missing_tmdb_key") {
			writeJSON(w, 200, map[string]any{"missingKey": true, "error": err.Error(), "results": []any{}, "elapsedMs": time.Since(start).Milliseconds()})
			return
		}
		writeJSON(w, 500, map[string]string{"error": engine.SanitizeErrForLog(err)})
		return
	}
	writeJSON(w, 200, map[string]any{"results": res, "elapsedMs": time.Since(start).Milliseconds()})
}

func (s *Server) handleFSIdentifyDetail(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var in struct {
		Provider  string `json:"provider"`
		DoubanID  string `json:"doubanId"`
		TMDBID    int    `json:"tmdbId"`
		BangumiID int    `json:"bangumiId"`
		MediaType string `json:"mediaType"`
		Title     string `json:"title"`
		Year      string `json:"year"`
	}
	if !decodeJSON(w, r, &in) {
		return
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
	detailCtx := engine.WithMetaRuntimeOptions(r.Context(), opts)
	lang := sys.TmdbLang
	if lang == "" {
		lang = "zh-CN"
	}

	if strings.TrimSpace(in.DoubanID) != "" {
		if opts.MetaSourcesApplied && !opts.DoubanEnabled {
			writeJSON(w, 403, map[string]string{"error": "「豆瓣」数据源插件已停用，请先在插件页启用"})
			return
		}
		detail, err := engine.FetchDoubanDetail(detailCtx, s.DB, engine.MetaSourceProxy(detailCtx, "douban", sys.ProxyURL), in.DoubanID, in.MediaType)
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": engine.SanitizeErrForLog(err)})
			return
		}
		if in.TMDBID > 0 {
			detail.TMDBID = in.TMDBID
		} else if (!opts.MetaSourcesApplied || opts.TMDBEnabled) && strings.TrimSpace(sys.TmdbAPIKey) != "" && detail.Title != "" {
			if tRes, terr := engine.IdentifyTMDB(detailCtx, sys.TmdbAPIKey, lang, engine.MetaSourceProxy(detailCtx, "tmdb", sys.ProxyURL), detail.MediaType, detail.Title, detail.Year); terr == nil && len(tRes) > 0 {
				detail.TMDBID = tRes[0].TMDBID
				if detail.BackdropURL == "" {
					detail.BackdropURL = tRes[0].BackdropURL
				}
			}
		}
		if in.BangumiID > 0 {
			detail.BangumiID = in.BangumiID
		}
		writeJSON(w, 200, map[string]any{"result": detail})
		return
	}

	if in.TMDBID > 0 && (!opts.MetaSourcesApplied || opts.TMDBEnabled) && strings.TrimSpace(sys.TmdbAPIKey) != "" {
		tmdbProxy := engine.MetaSourceProxy(detailCtx, "tmdb", sys.ProxyURL)
		if strings.EqualFold(in.MediaType, "movie") {
			mMeta, err := engine.FetchTMDBMovieFull(detailCtx, s.DB, sys.TmdbAPIKey, lang, tmdbProxy, "w500", in.TMDBID, 0)
			if err != nil {
				writeJSON(w, 500, map[string]string{"error": engine.SanitizeErrForLog(err)})
				return
			}
			yr := in.Year
			if len(mMeta.Premiered) >= 4 {
				yr = mMeta.Premiered[:4]
			}
			writeJSON(w, 200, map[string]any{"result": engine.MediaIdentifyResult{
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
			}})
			return
		}
		tvMeta, err := engine.FetchTMDBTVFull(detailCtx, s.DB, sys.TmdbAPIKey, lang, tmdbProxy, "w500", in.TMDBID, 0)
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": engine.SanitizeErrForLog(err)})
			return
		}
		yr := in.Year
		if len(tvMeta.Premiered) >= 4 {
			yr = tvMeta.Premiered[:4]
		}
		writeJSON(w, 200, map[string]any{"result": engine.MediaIdentifyResult{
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
		}})
		return
	}

	writeJSON(w, 200, map[string]any{"result": engine.MediaIdentifyResult{
		Provider:  in.Provider,
		DoubanID:  in.DoubanID,
		TMDBID:    in.TMDBID,
		BangumiID: in.BangumiID,
		MediaType: in.MediaType,
		Title:     in.Title,
		Year:      in.Year,
	}})
}

func (s *Server) runUnifiedLibraryAudit(ctx context.Context, storageID, rawDir string) ([]store.MediaAsset, map[string]int, error) {
	out, err := s.runUnifiedLibraryAuditDetailed(ctx, storageID, rawDir)
	return out.Assets, out.Stats, err
}

func (s *Server) runUnifiedLibraryAuditDetailed(ctx context.Context, storageID, rawDir string) (engine.AuditOutcome, error) {
	sid := strings.TrimSpace(storageID)
	if sid == "" {
		sid = "local-default"
	}
	st, err := s.DB.GetStorage(sid, true)
	if err != nil {
		return engine.AuditOutcome{}, fmt.Errorf("未找到指定的存储：%s", sid)
	}
	if !st.Enabled {
		return engine.AuditOutcome{}, fmt.Errorf("目标存储「%s」已停用，拒绝执行媒体库检查", st.Name)
	}
	if strings.EqualFold(st.DriverType, "local") {
		targetDir, isSubDir, rerr := s.resolveAuditTarget(sid, rawDir)
		if rerr != nil {
			return engine.AuditOutcome{}, rerr
		}
		return engine.AuditLocalLibraryDetailed(ctx, s.DB, targetDir, isSubDir)
	}
	cleanDir := strings.TrimSpace(rawDir)
	if hasDotDotSegment(cleanDir) {
		return engine.AuditOutcome{}, fmt.Errorf("检查目录包含非法路径段（..）")
	}
	cleanDir = strings.Trim(strings.ReplaceAll(cleanDir, "\\", "/"), "/")
	return engine.AuditStorageLibraryDetailed(ctx, s.DB, st, cleanDir, cleanDir != "")
}

func (s *Server) resolveAuditTarget(storageID, rawDir string) (string, bool, error) {
	sid := strings.TrimSpace(storageID)
	if sid == "" {
		sid = "local-default"
	}
	localSt, err := s.DB.GetStorage(sid, true)
	if err != nil {
		return "", false, fmt.Errorf("未找到指定的本地存储：%s", sid)
	}
	if !strings.EqualFold(localSt.DriverType, "local") {
		return "", false, fmt.Errorf("媒体库检查仅支持 local 本地存储（当前：%s）", localSt.DriverType)
	}
	absRoot, err := filepath.Abs(localSt.Config.RootPath)
	if err != nil {
		return "", false, fmt.Errorf("本地存储根路径无效")
	}
	absRoot = filepath.Clean(absRoot)
	d := strings.TrimSpace(rawDir)
	if d == "" || d == "/" || d == "." {
		return absRoot, false, nil
	}
	rel := d
	if filepath.IsAbs(d) || strings.HasPrefix(d, "/") {
		cleaned := filepath.Clean(filepath.FromSlash(d))
		// Try interpreting as absolute filesystem path inside absRoot first.
		if absCand, aerr := filepath.Abs(cleaned); aerr == nil {
			if r, rerr := filepath.Rel(absRoot, absCand); rerr == nil && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator)) {
				rel = r
			} else if filepath.IsAbs(d) || strings.HasPrefix(d, "/") {
				// Reject explicit absolute paths outside root (Windows drive or Unix '/') instead of double-joining.
				return "", false, fmt.Errorf("检查目录必须在本地存储根路径之内")
			}
		} else {
			return "", false, fmt.Errorf("检查目录必须在本地存储根路径之内")
		}
	}
	if rel == "." || rel == "" {
		return absRoot, false, nil
	}
	safe, serr := storage.SafeJoin(absRoot, rel)
	if serr != nil {
		return "", false, fmt.Errorf("检查目录必须在本地存储根路径之内")
	}
	safeClean := filepath.Clean(safe)
	return safeClean, safeClean != absRoot, nil
}

func validateSafeEndpointURL(raw, label string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	u, err := url.Parse(trimmed)
	if err != nil || (!strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https")) || u.Hostname() == "" {
		return fmt.Errorf("%s必须为合法的 http:// 或 https:// 地址", label)
	}
	if store.IsBlockedProxyHost(u.Hostname()) {
		return fmt.Errorf("出于安全限制，%s禁止指向云元数据或保留地址", label)
	}
	return nil
}

func (s *Server) deleteBackupByID(actor, actorKind, id string) (store.BackupSnapshot, error) {
	id = strings.TrimSpace(id)
	if id == "" || strings.ContainsAny(id, `/\`) || strings.Contains(id, "..") {
		return store.BackupSnapshot{}, fmt.Errorf("备份快照 ID 非法")
	}
	b, err := s.DB.GetBackupByID(id)
	if err != nil {
		return store.BackupSnapshot{}, err
	}
	backupsDir, err := filepath.Abs(filepath.Join(s.DataDir, "backups"))
	if err != nil {
		return store.BackupSnapshot{}, err
	}
	if evalDir, e1 := filepath.EvalSymlinks(backupsDir); e1 == nil {
		backupsDir = evalDir
	}
	target := strings.TrimSpace(b.Path)
	if target != "" {
		if !filepath.IsAbs(target) {
			target = filepath.Join(backupsDir, filepath.Base(target))
		}
		absTarget, aerr := filepath.Abs(target)
		if aerr == nil {
			if fi, lerr := os.Lstat(absTarget); lerr == nil && fi.Mode()&os.ModeSymlink != 0 {
				return store.BackupSnapshot{}, fmt.Errorf("备份文件为符号链接，已拒绝删除")
			}
			if evalTarget, e2 := filepath.EvalSymlinks(absTarget); e2 == nil {
				absTarget = evalTarget
			}
			rel, rerr := filepath.Rel(backupsDir, absTarget)
			if rerr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || !strings.EqualFold(filepath.Ext(absTarget), ".db") {
				return store.BackupSnapshot{}, fmt.Errorf("备份文件路径越界，已拒绝删除")
			}
			if rmErr := os.Remove(absTarget); rmErr != nil && !os.IsNotExist(rmErr) {
				return store.BackupSnapshot{}, rmErr
			}
		}
	}
	deleted, err := s.DB.DeleteBackupByID(id)
	if err != nil {
		return store.BackupSnapshot{}, err
	}
	_, _ = s.DB.RecordAuditAndUndo(actor, actorKind, "备份与系统", "删除了备份快照「"+id+"」", "backup.delete", nil)
	return deleted, nil
}

func (s *Server) handleBackupByID(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/v2/backups/")
	if id == "" || strings.Contains(id, "/") {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "未找到备份快照路由"})
		return
	}
	if !requireMethod(w, r, http.MethodDelete) {
		return
	}
	deleted, err := s.deleteBackupByID("我", "human", id)
	if err != nil {
		if strings.Contains(err.Error(), "越界") || strings.Contains(err.Error(), "非法") {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeResult(w, nil, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": deleted.ID})
}

func (s *Server) handleBackups(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		list, err := s.DB.ListBackups()
		writeResult(w, list, err)
		return
	}
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var in struct {
		Note string `json:"note"`
	}
	if err := readJSONOptional(r, &in); err != nil {
		writeJSON(w, 400, map[string]string{"error": "请求参数 JSON 格式无效"})
		return
	}
	snap, err := engine.CreateBackup(s.DB, filepath.Join(s.DataDir, "backups"), AppVersion, in.Note)
	writeResult(w, snap, err)
}

func (s *Server) handleBackupVerify(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	id := r.URL.Query().Get("id")
	ok, hash, err := engine.VerifyBackupInDir(s.DB, filepath.Join(s.DataDir, "backups"), id)
	if err != nil {
		writeResult(w, nil, err)
		return
	}
	_ = s.DB.UpdateBackupVerified(id, ok)
	writeJSON(w, 200, map[string]any{"ok": ok, "sha256": hash})
}

func isSafeRelativeMigrateDir(from string) bool {
	trimmed := strings.TrimSpace(from)
	if trimmed == "" || strings.Contains(trimmed, "..") || filepath.IsAbs(trimmed) || filepath.VolumeName(trimmed) != "" || strings.HasPrefix(trimmed, "\\") || strings.HasPrefix(trimmed, "/") {
		return false
	}
	cwd, err := os.Getwd()
	if err != nil {
		return false
	}
	joined := filepath.Join(cwd, trimmed)
	realCwd := cwd
	if rc, e := filepath.EvalSymlinks(cwd); e == nil {
		realCwd = rc
	}
	if rj, e := filepath.EvalSymlinks(joined); e == nil {
		if rel, rerr := filepath.Rel(realCwd, rj); rerr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return false
		}
	}
	return true
}

func (s *Server) handleMigratePreview(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	from := r.URL.Query().Get("from")
	if from == "" {
		from = "config"
	}
	if !isSafeRelativeMigrateDir(from) {
		writeJSON(w, 400, map[string]string{"error": "仅允许从相对安全目录导入旧版配置（如 config）"})
		return
	}
	rep, err := s.DB.MigrateV1Config(from, true)
	writeResult(w, rep, err)
}

func (s *Server) handleMigrateApply(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var in struct {
		From string `json:"from"`
	}
	if err := readJSONOptional(r, &in); err != nil {
		writeJSON(w, 400, map[string]string{"error": "请求参数 JSON 格式无效"})
		return
	}
	if in.From == "" {
		in.From = "config"
	}
	if !isSafeRelativeMigrateDir(in.From) {
		writeJSON(w, 400, map[string]string{"error": "仅允许从相对安全目录导入旧版配置（如 config）"})
		return
	}
	rep, err := s.DB.MigrateV1Config(in.From, false)
	if err == nil {
		_ = s.Scheduler.Reload()
	}
	writeResult(w, rep, err)
}

func (s *Server) handleDiagnostics(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	raw, err := engine.ExportDiagnostics(s.DB, AppVersion, s.DataDir)
	if err != nil {
		writeResult(w, nil, err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="cirro-diagnostics.json"`)
	_, _ = w.Write(raw)
}

// unused guard helper
var _ = strconv.Itoa
