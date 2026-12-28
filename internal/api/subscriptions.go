package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/bus"
	"github.com/XziXmn/CloudGather/v2/internal/engine"
	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
	"github.com/XziXmn/CloudGather/v2/internal/sub"
)

var reservedSubIDs = map[string]bool{
	"candidates":   true,
	"offline-jobs": true,
	"search":       true,
	"ingest":       true,
	"batch":        true,
	"history":      true,
	"defaults":     true,
	"rule-groups":  true,
	"providers":    true,
	"tmdb":         true,
	"poster-proxy": true,
}

var reValidEpisodeGroup = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func sanitizeCreateSubscriptionRuntime(dst, prev *store.Subscription) {
	if prev != nil {
		dst.Status = prev.Status
		dst.WindowState = prev.WindowState
		dst.WindowRetryCount = prev.WindowRetryCount
		dst.LackEpisode = prev.LackEpisode
		dst.CurrentPriority = prev.CurrentPriority
		dst.LastCheckAt = prev.LastCheckAt
		dst.NextCheckAt = prev.NextCheckAt
		dst.LastError = prev.LastError
		dst.CreatedAt = prev.CreatedAt
		return
	}
	dst.Status = ""
	dst.WindowState = ""
	dst.WindowRetryCount = 0
	dst.LackEpisode = 0
	dst.CurrentPriority = 0
	dst.LastCheckAt = ""
	dst.NextCheckAt = ""
	dst.LastError = ""
	dst.CreatedAt = ""
	dst.UpdatedAt = ""
}

func (s *Server) validateSubscriptionInput(in *store.Subscription) error {
	if in.ID != "" {
		tid := strings.TrimSpace(in.ID)
		if reservedSubIDs[strings.ToLower(tid)] || strings.ContainsAny(tid, "/\\?# ") {
			return fmt.Errorf("订阅 ID 非法或与保留路由冲突：%s", tid)
		}
		in.ID = tid
	}
	if in.SeasonNum <= 0 {
		in.SeasonNum = 1
	}
	if in.StartEpisode <= 0 {
		in.StartEpisode = 1
	}
	if in.TotalEpisode < 0 {
		return fmt.Errorf("总集数不能为负数")
	}
	if in.SearchIntervalHours < 0 || in.SearchIntervalHours > 8760 {
		return fmt.Errorf("自定义检查周期须为 0（动态日历）或 1–8760 小时")
	}
	if eg := strings.TrimSpace(in.EpisodeGroup); eg != "" {
		if !reValidEpisodeGroup.MatchString(eg) {
			return fmt.Errorf("剧集组 ID 格式无效，仅允许字母、数字、下划线或连字符（最长 64 字符）")
		}
		in.EpisodeGroup = eg
	}
	for _, rx := range []struct{ label, pat string }{
		{"质量正则", in.Quality},
		{"分辨率正则", in.Resolution},
		{"特效正则", in.Effect},
	} {
		if p := strings.TrimSpace(rx.pat); p != "" {
			if _, err := regexp.Compile("(?i)" + p); err != nil {
				return fmt.Errorf("%s语法无效：%v", rx.label, err)
			}
		}
	}
	if err := sub.ValidateHardFilters(in.IncludeRegex, in.ExcludeRegex); err != nil {
		return err
	}
	if hasDotDotSegment(in.PrimaryDstPath) || hasDotDotSegment(in.SecondaryDstPath) {
		return fmt.Errorf("订阅目标目录不能包含非法路径穿越段（..）")
	}
	if in.PrimaryStorageID != "" {
		if _, gerr := s.DB.GetStorage(in.PrimaryStorageID, false); gerr != nil {
			return fmt.Errorf("主目标存储不存在：%s", in.PrimaryStorageID)
		}
	}
	if strings.TrimSpace(in.SecondaryStorageID) != "" {
		if _, gerr := s.DB.GetStorage(in.SecondaryStorageID, false); gerr != nil {
			return fmt.Errorf("备用目标存储不存在：%s", in.SecondaryStorageID)
		}
	}
	return nil
}

func (s *Server) registerSubscriptionBusOps() {
	/* ---------------- Subscriptions (19 ops) ---------------- */

	s.Bus.Register(bus.Operation{
		ID: "sub.list", Domain: "subscription", Summary: "列出全部 AI 连载订阅及运行状态", Perm: bus.PermRead,
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			return s.DB.ListSubscriptions()
		},
	})

	s.Bus.Register(bus.Operation{
		ID: "sub.get", Domain: "subscription", Summary: "查看单个订阅详情、绑定老源与分集进度", Perm: bus.PermRead,
		InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct{ ID string `json:"id"` }
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			return s.getSubscriptionDetail(in.ID)
		},
	})

	s.Bus.Register(bus.Operation{
		ID: "sub.create", Domain: "subscription", Summary: "创建一条 AI 连载订阅（支持一键撤销，仅云盘转存/离线/秒传）", Perm: bus.PermConfig,
		InputSchema: json.RawMessage(`{"type":"object","required":["title","primaryStorageId","primaryDstPath"],"properties":{"id":{"type":"string"},"title":{"type":"string"},"aliases":{"type":"array","items":{"type":"string"}},"keyword":{"type":"string"},"mediaType":{"type":"string","enum":["tv","anime","variety","movie"]},"year":{"type":"integer"},"seasonNum":{"type":"integer"},"tmdbId":{"type":"integer"},"bgmId":{"type":"integer"},"imdbId":{"type":"string"},"posterUrl":{"type":"string"},"backdropUrl":{"type":"string"},"voteAverage":{"type":"number"},"overview":{"type":"string"},"episodeGroup":{"type":"string"},"startEpisode":{"type":"integer"},"totalEpisode":{"type":"integer"},"manualTotalEpisode":{"type":"boolean"},"primaryStorageId":{"type":"string"},"primaryDstPath":{"type":"string"},"secondaryStorageId":{"type":"string"},"secondaryDstPath":{"type":"string"},"routingPolicy":{"type":"string","enum":["prefer_primary","match_source_drive","mirror_both"]},"linkedPipelineId":{"type":"string"},"autoMode":{"type":"string","enum":["auto","ask_first"]},"zhOnly":{"type":"boolean"},"minQuality":{"type":"string","enum":["all","4k","1080p","720p"]},"minSeeds":{"type":"integer"},"quality":{"type":"string"},"resolution":{"type":"string"},"effect":{"type":"string"},"includeRegex":{"type":"string"},"excludeRegex":{"type":"string"},"filterGroupIds":{"type":"array","items":{"type":"string"}},"customWords":{"type":"string"},"sourceSites":{"type":"array","items":{"type":"string"}},"searchIntervalHours":{"type":"integer"},"allowUpgrade":{"type":"boolean"},"bestVersionFull":{"type":"boolean"},"scheduleOverrideJson":{"type":"string"},"syncSchedule":{"type":"boolean"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				store.Subscription
				SyncSchedule bool `json:"syncSchedule"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			s.applyDefaultSubscribeConfig(&in.Subscription, raw)
			if err := s.validateSubscriptionInput(&in.Subscription); err != nil {
				return nil, err
			}
			var prevPtr *store.Subscription
			if in.ID != "" {
				if prev, err := s.DB.GetSubscription(in.ID); err == nil {
					if p.Kind == "ai" || p.Kind == "mcp" {
						return nil, fmt.Errorf("安全保护：订阅已存在，请使用 sub.update 修改既有订阅")
					}
					cp := prev
					prevPtr = &cp
				}
			}
			sanitizeCreateSubscriptionRuntime(&in.Subscription, prevPtr)
			saved, err := s.DB.SaveSubscription(in.Subscription)
			if err != nil {
				return nil, err
			}
			if in.SyncSchedule {
				_, _ = sub.SyncSubscriptionSchedule(ctx, s.DB, saved)
				if refreshed, rerr := s.DB.GetSubscription(saved.ID); rerr == nil {
					saved = refreshed
				}
			}
			s.Broadcast("subscription", saved)
			aid, _ := s.DB.RecordAuditAndUndo(p.Name, p.Kind, "连载订阅", "创建了订阅「"+saved.Title+"」", "sub.create", map[string]any{
				"id":   saved.ID,
				"prev": prevPtr,
			})
			return map[string]any{"subscription": saved, "id": saved.ID, "auditId": aid}, nil
		},
	})
	s.Bus.RegisterRollback("sub.create", func(ctx context.Context, p bus.Principal, entry store.UndoEntry) error {
		var payload struct {
			ID   string              `json:"id"`
			Prev *store.Subscription `json:"prev"`
		}
		if err := json.Unmarshal([]byte(entry.PayloadJSON), &payload); err != nil {
			return err
		}
		if payload.Prev != nil {
			saved, err := s.DB.SaveSubscription(*payload.Prev)
			if err == nil {
				s.Broadcast("subscription", saved)
			}
			return err
		}
		if payload.ID != "" {
			if err := s.DB.DeleteSubscription(payload.ID); err != nil {
				return err
			}
			s.Broadcast("subscription", map[string]any{"id": payload.ID, "deleted": true})
		}
		return nil
	})

	s.Bus.Register(bus.Operation{
		ID: "sub.update", Domain: "subscription", Summary: "局部更新连载订阅配置（支持一键撤销，暂停/恢复请用 sub.pause/sub.resume）", Perm: bus.PermConfig,
		InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"string"},"title":{"type":"string"},"aliases":{"type":"array","items":{"type":"string"}},"keyword":{"type":"string"},"mediaType":{"type":"string","enum":["tv","anime","variety","movie"]},"year":{"type":"integer"},"seasonNum":{"type":"integer"},"tmdbId":{"type":"integer"},"bgmId":{"type":"integer"},"imdbId":{"type":"string"},"posterUrl":{"type":"string"},"backdropUrl":{"type":"string"},"voteAverage":{"type":"number"},"overview":{"type":"string"},"episodeGroup":{"type":"string"},"startEpisode":{"type":"integer"},"totalEpisode":{"type":"integer"},"manualTotalEpisode":{"type":"boolean"},"primaryStorageId":{"type":"string"},"primaryDstPath":{"type":"string"},"secondaryStorageId":{"type":"string"},"secondaryDstPath":{"type":"string"},"routingPolicy":{"type":"string"},"linkedPipelineId":{"type":"string"},"autoMode":{"type":"string","enum":["auto","ask_first"]},"zhOnly":{"type":"boolean"},"minQuality":{"type":"string"},"minSeeds":{"type":"integer"},"quality":{"type":"string"},"resolution":{"type":"string"},"effect":{"type":"string"},"includeRegex":{"type":"string"},"excludeRegex":{"type":"string"},"filterGroupIds":{"type":"array","items":{"type":"string"}},"customWords":{"type":"string"},"sourceSites":{"type":"array","items":{"type":"string"}},"searchIntervalHours":{"type":"integer"},"allowUpgrade":{"type":"boolean"},"bestVersionFull":{"type":"boolean"},"scheduleOverrideJson":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			saved, aid, err := s.updateSubscriptionPatch(p.Name, p.Kind, raw)
			if err != nil {
				return nil, err
			}
			return map[string]any{"subscription": saved, "auditId": aid}, nil
		},
	})
	s.Bus.RegisterRollback("sub.update", func(ctx context.Context, p bus.Principal, entry store.UndoEntry) error {
		var prev store.Subscription
		if err := json.Unmarshal([]byte(entry.PayloadJSON), &prev); err != nil {
			return err
		}
		saved, err := s.DB.SaveSubscription(prev)
		if err == nil {
			s.Broadcast("subscription", saved)
		}
		return err
	})

	s.Bus.Register(bus.Operation{
		ID: "sub.delete", Domain: "subscription", Summary: "删除连载订阅记录（保留云盘文件，支持一键撤销）", Perm: bus.PermConfig,
		InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct{ ID string `json:"id"` }
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			return s.deleteSubscriptionWithUndo(p.Name, p.Kind, in.ID)
		},
	})
	s.Bus.RegisterRollback("sub.delete", func(ctx context.Context, p bus.Principal, entry store.UndoEntry) error {
		var snap struct {
			Subscription store.Subscription          `json:"subscription"`
			Sources      []store.SubscriptionSource  `json:"sources"`
			Episodes     []store.SubscriptionEpisode `json:"episodes"`
		}
		if err := json.Unmarshal([]byte(entry.PayloadJSON), &snap); err != nil {
			return err
		}
		saved, err := s.DB.SaveSubscription(snap.Subscription)
		if err != nil {
			return err
		}
		for _, src := range snap.Sources {
			_, _ = s.DB.UpsertSubscriptionSource(src)
		}
		for _, ep := range snap.Episodes {
			_ = s.DB.UpsertSubscriptionEpisode(ep)
		}
		s.Broadcast("subscription", saved)
		return nil
	})

	s.Bus.Register(bus.Operation{
		ID: "sub.pause", Domain: "subscription", Summary: "暂停指定订阅的自动追更", Perm: bus.PermRun,
		InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct{ ID string `json:"id"` }
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			return s.setSubscriptionStatus(p.Name, p.Kind, in.ID, "paused")
		},
	})

	s.Bus.Register(bus.Operation{
		ID: "sub.resume", Domain: "subscription", Summary: "恢复指定订阅的自动追更", Perm: bus.PermRun,
		InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct{ ID string `json:"id"` }
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			return s.setSubscriptionStatus(p.Name, p.Kind, in.ID, "airing")
		},
	})

	s.Bus.Register(bus.Operation{
		ID: "sub.episodes", Domain: "subscription", Summary: "查询指定订阅的分集排期与落盘状态", Perm: bus.PermRead,
		InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct{ ID string `json:"id"` }
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			return s.DB.ListSubscriptionEpisodes(in.ID)
		},
	})

	s.Bus.Register(bus.Operation{
		ID: "sub.refresh_schedule", Domain: "subscription", Summary: "从 TMDB/Bangumi 或手动覆盖规则刷新播出日历", Perm: bus.PermRun,
		InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct{ ID string `json:"id"` }
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			return s.refreshSubscriptionSchedule(ctx, in.ID)
		},
	})

	s.Bus.Register(bus.Operation{
		ID: "sub.sources", Domain: "subscription", Summary: "列出指定订阅绑定的老源（分享链接/详情页）", Perm: bus.PermRead,
		InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct{ ID string `json:"id"` }
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			return s.DB.ListSubscriptionSources(in.ID)
		},
	})

	s.Bus.Register(bus.Operation{
		ID: "sub.bind_source", Domain: "subscription", Summary: "为订阅绑定一个持续更新的云盘分享老源（支持一键撤销）", Perm: bus.PermConfig,
		InputSchema: json.RawMessage(`{"type":"object","required":["subscriptionId","sourceType","sourceUrl"],"properties":{"subscriptionId":{"type":"string"},"sourceType":{"type":"string","enum":["share_guangya","share_123"]},"sourceUrl":{"type":"string"},"passCode":{"type":"string"},"label":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in store.SubscriptionSource
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			return s.bindSubscriptionSource(p.Name, p.Kind, in)
		},
	})
	s.Bus.RegisterRollback("sub.bind_source", func(ctx context.Context, p bus.Principal, entry store.UndoEntry) error {
		var payload struct {
			ID   string                    `json:"id"`
			Prev *store.SubscriptionSource `json:"prev"`
		}
		if err := json.Unmarshal([]byte(entry.PayloadJSON), &payload); err != nil {
			return err
		}
		if payload.Prev != nil {
			_, err := s.DB.UpsertSubscriptionSource(*payload.Prev)
			return err
		}
		if payload.ID == "" {
			return nil
		}
		return s.DB.DeleteSubscriptionSource(payload.ID)
	})

	s.Bus.Register(bus.Operation{
		ID: "sub.unbind_source", Domain: "subscription", Summary: "解绑订阅的指定老源（支持一键撤销）", Perm: bus.PermConfig,
		InputSchema: json.RawMessage(`{"type":"object","required":["subscriptionId","sourceId"],"properties":{"subscriptionId":{"type":"string"},"sourceId":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				SubscriptionID string `json:"subscriptionId"`
				SourceID       string `json:"sourceId"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			return s.unbindSubscriptionSource(p.Name, p.Kind, in.SubscriptionID, in.SourceID)
		},
	})
	s.Bus.RegisterRollback("sub.unbind_source", func(ctx context.Context, p bus.Principal, entry store.UndoEntry) error {
		var prev store.SubscriptionSource
		if err := json.Unmarshal([]byte(entry.PayloadJSON), &prev); err != nil {
			return err
		}
		_, err := s.DB.UpsertSubscriptionSource(prev)
		return err
	})

	s.Bus.Register(bus.Operation{
		ID: "sub.check_now", Domain: "subscription", Summary: "立即执行 7 步追更检查闭环（对账→判缺→老源→寻源→打分→执行/入队→推进窗口）", Perm: bus.PermRun,
		InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct{ ID string `json:"id"` }
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			return s.SubEngine.CheckOne(ctx, in.ID, p.Kind)
		},
	})

	s.Bus.Register(bus.Operation{
		ID: "sub.candidates", Domain: "subscription", Summary: "查询订阅的候选资源队列（支持按 status 过滤）", Perm: bus.PermRead,
		InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"string"},"status":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				ID     string `json:"id"`
				Status string `json:"status"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			return s.DB.ListSubscriptionCandidates(in.ID, in.Status)
		},
	})

	s.Bus.Register(bus.Operation{
		ID: "sub.approve_candidate", Domain: "subscription", Summary: "批准并执行指定候选资源（转存或投递离线）", Perm: bus.PermRun,
		InputSchema: json.RawMessage(`{"type":"object","required":["candidateId"],"properties":{"candidateId":{"type":"string"},"note":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				CandidateID string `json:"candidateId"`
				Note        string `json:"note"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			if err := s.SubEngine.ApproveCandidate(ctx, in.CandidateID, in.Note); err != nil {
				return nil, err
			}
			_, _ = s.DB.RecordAuditAndUndo(p.Name, p.Kind, "连载订阅", "批准执行了候选「"+in.CandidateID+"」", "sub.approve_candidate", nil)
			return map[string]any{"ok": true, "candidateId": in.CandidateID}, nil
		},
	})

	s.Bus.Register(bus.Operation{
		ID: "sub.reject_candidate", Domain: "subscription", Summary: "拒绝指定候选资源", Perm: bus.PermRun,
		InputSchema: json.RawMessage(`{"type":"object","required":["candidateId"],"properties":{"candidateId":{"type":"string"},"note":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				CandidateID string `json:"candidateId"`
				Note        string `json:"note"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			if err := s.SubEngine.RejectCandidate(in.CandidateID, in.Note); err != nil {
				return nil, err
			}
			_, _ = s.DB.RecordAuditAndUndo(p.Name, p.Kind, "连载订阅", "拒绝了候选「"+in.CandidateID+"」", "sub.reject_candidate", nil)
			return map[string]any{"ok": true, "candidateId": in.CandidateID}, nil
		},
	})

	s.Bus.Register(bus.Operation{
		ID: "sub.search_sources", Domain: "subscription", Summary: "立即跨 TG 频道与 hgeme 并行搜索订阅候选资源", Perm: bus.PermRead,
		InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"string"},"keyword":{"type":"string"},"limit":{"type":"integer"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				ID      string `json:"id"`
				Keyword string `json:"keyword"`
				Limit   int    `json:"limit"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			return s.searchSubscriptionSources(ctx, in.ID, in.Keyword, in.Limit)
		},
	})

	s.Bus.Register(bus.Operation{
		ID: "sub.offline_jobs", Domain: "subscription", Summary: "查看云盘离线下载任务列表（可按 subscriptionId 过滤）", Perm: bus.PermRead,
		InputSchema: json.RawMessage(`{"type":"object","properties":{"subscriptionId":{"type":"string"},"limit":{"type":"integer"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				SubscriptionID string `json:"subscriptionId"`
				Limit          int    `json:"limit"`
			}
			_ = json.Unmarshal(raw, &in)
			return s.listOfflineJobsFiltered(in.SubscriptionID, in.Limit)
		},
	})

	s.Bus.Register(bus.Operation{
		ID: "sub.retry_offline", Domain: "subscription", Summary: "重新投递失败的云盘离线下载任务", Perm: bus.PermRun,
		InputSchema: json.RawMessage(`{"type":"object","required":["jobId"],"properties":{"jobId":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct{ JobID string `json:"jobId"` }
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			return s.retryOfflineJob(ctx, p.Name, p.Kind, in.JobID)
		},
	})

	/* ---------------- TG Discovery Pool (5 ops) ---------------- */

	s.Bus.Register(bus.Operation{
		ID: "tg.channels.list", Domain: "tg", Summary: "列出 TG 资源频道检索池", Perm: bus.PermRead,
		InputSchema: json.RawMessage(`{"type":"object","properties":{"onlyEnabled":{"type":"boolean"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct{ OnlyEnabled bool `json:"onlyEnabled"` }
			_ = json.Unmarshal(raw, &in)
			return s.DB.ListTGSourceChannels(in.OnlyEnabled)
		},
	})

	s.Bus.Register(bus.Operation{
		ID: "tg.channels.upsert", Domain: "tg", Summary: "新增或更新 TG 资源频道（支持一键撤销）", Perm: bus.PermConfig,
		InputSchema: json.RawMessage(`{"type":"object","required":["chatRef"],"properties":{"id":{"type":"string"},"chatRef":{"type":"string"},"title":{"type":"string"},"driveTags":{"type":"array","items":{"type":"string"}},"priority":{"type":"integer"},"enabled":{"type":"boolean"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in store.TGSourceChannel
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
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
			return s.upsertTGChannelWithUndo(p.Name, p.Kind, in, hasEnabled)
		},
	})
	s.Bus.RegisterRollback("tg.channels.upsert", func(ctx context.Context, p bus.Principal, entry store.UndoEntry) error {
		var payload struct {
			ID   string                 `json:"id"`
			Prev *store.TGSourceChannel `json:"prev"`
		}
		if err := json.Unmarshal([]byte(entry.PayloadJSON), &payload); err != nil {
			return err
		}
		if payload.Prev != nil {
			_, err := s.DB.UpsertTGSourceChannel(*payload.Prev)
			return err
		}
		if payload.ID != "" {
			return s.DB.DeleteTGSourceChannel(payload.ID)
		}
		return nil
	})

	s.Bus.Register(bus.Operation{
		ID: "tg.channels.delete", Domain: "tg", Summary: "删除 TG 资源频道（支持一键撤销）", Perm: bus.PermConfig,
		InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct{ ID string `json:"id"` }
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			return s.deleteTGChannelWithUndo(p.Name, p.Kind, in.ID)
		},
	})
	s.Bus.RegisterRollback("tg.channels.delete", func(ctx context.Context, p bus.Principal, entry store.UndoEntry) error {
		var prev store.TGSourceChannel
		if err := json.Unmarshal([]byte(entry.PayloadJSON), &prev); err != nil {
			return err
		}
		_, err := s.DB.UpsertTGSourceChannel(prev)
		return err
	})

	s.Bus.Register(bus.Operation{
		ID: "tg.search", Domain: "tg", Summary: "通过腾讯云 tg-search-bridge 即时检索 TG 频道分享与磁链", Perm: bus.PermRead,
		InputSchema: json.RawMessage(`{"type":"object","required":["keyword"],"properties":{"keyword":{"type":"string"},"after":{"type":"string"},"limit":{"type":"integer"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				Keyword string `json:"keyword"`
				After   string `json:"after"`
				Limit   int    `json:"limit"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			return s.searchTGDirect(ctx, in.Keyword, in.After, in.Limit)
		},
	})

	s.Bus.Register(bus.Operation{
		ID: "tg.health", Domain: "tg", Summary: "探测 TG 桥接与 hgeme 检索通道健康状态", Perm: bus.PermRead,
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			return s.discoveryHealth(ctx), nil
		},
	})

	/* ---------------- Cloud Share / Offline (4 ops) ---------------- */

	s.Bus.Register(bus.Operation{
		ID: "storage.share_list", Domain: "storage", Summary: "解析并列出光鸭/123 公开发布的分享内容", Perm: bus.PermRead,
		InputSchema: json.RawMessage(`{"type":"object","required":["storageId","url"],"properties":{"storageId":{"type":"string"},"url":{"type":"string"},"passCode":{"type":"string"},"parentId":{"type":"string"},"maxDepth":{"type":"integer"},"maxItems":{"type":"integer"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in shareListReq
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			return s.execStorageShareList(ctx, in)
		},
	})

	s.Bus.Register(bus.Operation{
		ID: "storage.share_save", Domain: "storage", Summary: "按文件 ID 定向转存分享资源到目标网盘目录", Perm: bus.PermRun,
		InputSchema: json.RawMessage(`{"type":"object","required":["storageId","url","fileIds","dstDirRel"],"properties":{"storageId":{"type":"string"},"url":{"type":"string"},"passCode":{"type":"string"},"fileIds":{"type":"array","items":{"type":"string"}},"dstDirRel":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in shareSaveReq
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			res, err := s.execStorageShareSave(ctx, in)
			if err == nil {
				_, _ = s.DB.RecordAuditAndUndo(p.Name, p.Kind, "云盘转存", fmt.Sprintf("定向转存了 %d 个分享文件至「%s」", res.SavedCount, in.DstDirRel), "storage.share_save", nil)
			}
			return res, err
		},
	})

	s.Bus.Register(bus.Operation{
		ID: "storage.offline_add", Domain: "storage", Summary: "向光鸭/123 云盘投递磁链或 HTTP 离线下载任务", Perm: bus.PermRun,
		InputSchema: json.RawMessage(`{"type":"object","required":["storageId","url","dstDirRel"],"properties":{"storageId":{"type":"string"},"url":{"type":"string"},"dstDirRel":{"type":"string"},"newName":{"type":"string"},"fileIndexes":{"type":"array","items":{"type":"integer"}}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in offlineAddReq
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			tk, err := s.execStorageOfflineAdd(ctx, in)
			if err == nil {
				_, _ = s.DB.RecordAuditAndUndo(p.Name, p.Kind, "云盘离线", "向存储「"+in.StorageID+"」投递了离线任务", "storage.offline_add", nil)
			}
			return tk, err
		},
	})

	s.Bus.Register(bus.Operation{
		ID: "storage.offline_tasks", Domain: "storage", Summary: "查询指定存储上的云盘离线下载任务进度", Perm: bus.PermRead,
		InputSchema: json.RawMessage(`{"type":"object","required":["storageId"],"properties":{"storageId":{"type":"string"},"page":{"type":"integer"},"pageSize":{"type":"integer"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				StorageID string `json:"storageId"`
				Page      int    `json:"page"`
				PageSize  int    `json:"pageSize"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			return s.execStorageOfflineTasks(ctx, in.StorageID, in.Page, in.PageSize)
		},
	})

	s.registerSubscriptionMPBusOps()
}

/* ---------------- Shared Helpers ---------------- */

func (s *Server) getSubscriptionDetail(id string) (map[string]any, error) {
	item, err := s.DB.GetSubscription(id)
	if err != nil {
		return nil, err
	}
	sources, _ := s.DB.ListSubscriptionSources(id)
	episodes, _ := s.DB.ListSubscriptionEpisodes(id)
	candidates, _ := s.DB.ListSubscriptionCandidates(id, "")
	jobs, _ := s.listOfflineJobsFiltered(id, 50)
	return map[string]any{
		"subscription": item,
		"sources":      sources,
		"episodes":     episodes,
		"candidates":   candidates,
		"offlineJobs":  jobs,
	}, nil
}

func (s *Server) updateSubscriptionPatch(actor, actorKind string, raw json.RawMessage) (store.Subscription, string, error) {
	var patch map[string]json.RawMessage
	if err := json.Unmarshal(raw, &patch); err != nil {
		return store.Subscription{}, "", err
	}
	var id string
	if v, ok := patch["id"]; ok {
		_ = json.Unmarshal(v, &id)
	}
	if strings.TrimSpace(id) == "" {
		return store.Subscription{}, "", fmt.Errorf("订阅 id 不能为空")
	}
	prev, err := s.DB.GetSubscription(id)
	if err != nil {
		return store.Subscription{}, "", err
	}
	allowedPatchFields := map[string]bool{
		"title": true, "aliases": true, "mediaType": true, "year": true, "seasonNum": true,
		"tmdbId": true, "bgmId": true, "imdbId": true,
		"posterUrl": true, "backdropUrl": true, "voteAverage": true, "overview": true,
		"keyword": true, "quality": true, "resolution": true, "effect": true,
		"includeRegex": true, "excludeRegex": true, "filterGroupIds": true,
		"customWords": true, "sourceSites": true,
		"startEpisode": true, "totalEpisode": true, "manualTotalEpisode": true,
		"episodeGroup": true, "searchIntervalHours": true, "bestVersionFull": true,
		"primaryStorageId": true, "primaryDstPath": true,
		"secondaryStorageId": true, "secondaryDstPath": true,
		"routingPolicy": true, "linkedPipelineId": true,
		"autoMode": true, "zhOnly": true, "minQuality": true, "minSeeds": true,
		"allowUpgrade": true, "scheduleOverrideJson": true,
	}
	baseRaw, _ := json.Marshal(prev)
	var merged map[string]json.RawMessage
	_ = json.Unmarshal(baseRaw, &merged)
	for k, v := range patch {
		canonical := ""
		for ak := range allowedPatchFields {
			if strings.EqualFold(ak, k) {
				canonical = ak
				break
			}
		}
		if canonical == "" {
			continue
		}
		merged[canonical] = v
	}
	mergedRaw, _ := json.Marshal(merged)
	var next store.Subscription
	if err := json.Unmarshal(mergedRaw, &next); err != nil {
		return store.Subscription{}, "", err
	}
	next.ID = prev.ID
	next.CreatedAt = prev.CreatedAt
	next.Status = prev.Status
	next.WindowState = prev.WindowState
	next.WindowRetryCount = prev.WindowRetryCount
	next.LastCheckAt = prev.LastCheckAt
	next.NextCheckAt = prev.NextCheckAt
	next.LastError = prev.LastError
	if err := s.validateSubscriptionInput(&next); err != nil {
		return store.Subscription{}, "", err
	}
	// Reset full-season upgrade baseline when the target episode range expands.
	if next.BestVersionFull && (next.StartEpisode < prev.StartEpisode || (next.TotalEpisode > prev.TotalEpisode && prev.TotalEpisode > 0)) {
		next.CurrentPriority = 0
	}
	saved, err := s.DB.SaveSubscription(next)
	if err != nil {
		return store.Subscription{}, "", err
	}
	s.Broadcast("subscription", saved)
	aid, _ := s.DB.RecordAuditAndUndo(actor, actorKind, "连载订阅", "更新了订阅「"+saved.Title+"」", "sub.update", prev)
	return saved, aid, nil
}

func (s *Server) deleteSubscriptionWithUndo(actor, actorKind, id string) (map[string]any, error) {
	prev, err := s.DB.GetSubscription(id)
	if err != nil {
		return nil, err
	}
	sources, _ := s.DB.ListSubscriptionSources(id)
	episodes, _ := s.DB.ListSubscriptionEpisodes(id)
	if err := s.DB.DeleteSubscription(id); err != nil {
		return nil, err
	}
	if s.SubEngine != nil {
		s.SubEngine.ReleaseSubLock(id)
	}
	s.Broadcast("subscription", map[string]any{"id": id, "deleted": true})
	aid, _ := s.DB.RecordAuditAndUndo(actor, actorKind, "连载订阅", "删除了订阅「"+prev.Title+"」", "sub.delete", map[string]any{
		"subscription": prev,
		"sources":      sources,
		"episodes":     episodes,
	})
	return map[string]any{"deleted": id, "auditId": aid}, nil
}

func (s *Server) setSubscriptionStatus(actor, actorKind, id, status string) (store.Subscription, error) {
	cur, err := s.DB.GetSubscription(id)
	if err != nil {
		return store.Subscription{}, err
	}
	cur.Status = status
	saved, err := s.DB.SaveSubscription(cur)
	if err != nil {
		return store.Subscription{}, err
	}
	s.Broadcast("subscription", saved)
	label := "恢复"
	op := "sub.resume"
	if status == "paused" {
		label = "暂停"
		op = "sub.pause"
	}
	_, _ = s.DB.RecordAuditAndUndo(actor, actorKind, "连载订阅", label+"了订阅「"+saved.Title+"」", op, nil)
	return saved, nil
}

func (s *Server) refreshSubscriptionSchedule(ctx context.Context, id string) (map[string]any, error) {
	item, err := s.DB.GetSubscription(id)
	if err != nil {
		return nil, err
	}
	info, serr := sub.SyncSubscriptionSchedule(ctx, s.DB, item)
	eps, _ := s.DB.ListSubscriptionEpisodes(id)
	ov, _ := sub.ParseScheduleOverride(item.ScheduleOverrideJSON)
	now := time.Now().UTC()
	ws, nr, nt, _ := sub.ComputeNextCheck(item, eps, now, sub.IsShowEndedStatus(info.Status) || ov.ShowEnded)
	nextCheckStr := ""
	if !nt.IsZero() {
		nextCheckStr = nt.UTC().Format(time.RFC3339)
	}
	nextStatus := ""
	if ws == "COMPLETED" {
		nextStatus = "completed"
	}
	_ = s.DB.UpdateSubscriptionRuntime(id, nextStatus, ws, nr, "", nextCheckStr, "")
	res := map[string]any{
		"subscriptionId": id,
		"episodeCount":   len(eps),
		"episodes":       eps,
		"schedule":       info,
		"windowState":    ws,
		"nextCheckAt":    nextCheckStr,
	}
	if serr != nil {
		res["warning"] = engine.SanitizeErrForLog(serr)
	}
	return res, nil
}

func (s *Server) bindSubscriptionSource(actor, actorKind string, in store.SubscriptionSource) (map[string]any, error) {
	if strings.TrimSpace(in.SubscriptionID) == "" || strings.TrimSpace(in.SourceURL) == "" {
		return nil, fmt.Errorf("subscriptionId 和 sourceUrl 不能为空")
	}
	if _, err := s.DB.GetSubscription(in.SubscriptionID); err != nil {
		return nil, err
	}
	if in.SourceType == "" {
		low := strings.ToLower(in.SourceURL)
		if strings.Contains(low, "123") {
			in.SourceType = "share_123"
		} else {
			in.SourceType = "share_guangya"
		}
	}
	if in.SourceType != "share_guangya" && in.SourceType != "share_123" {
		return nil, fmt.Errorf("不支持的老源类型：%s（仅支持 share_guangya 或 share_123）", in.SourceType)
	}
	var prevPtr *store.SubscriptionSource
	if existing, lerr := s.DB.ListSubscriptionSources(in.SubscriptionID); lerr == nil {
		for i := range existing {
			if (in.ID != "" && existing[i].ID == in.ID) ||
				(existing[i].SourceType == in.SourceType && existing[i].SourceURL == strings.TrimSpace(in.SourceURL)) {
				cp := existing[i]
				prevPtr = &cp
				break
			}
		}
	}
	saved, err := s.DB.UpsertSubscriptionSource(in)
	if err != nil {
		return nil, err
	}
	aid, _ := s.DB.RecordAuditAndUndo(actor, actorKind, "连载订阅", "绑定了老源（"+saved.SourceType+"）", "sub.bind_source", map[string]any{"id": saved.ID, "prev": prevPtr})
	return map[string]any{"source": saved, "id": saved.ID, "auditId": aid}, nil
}

func (s *Server) unbindSubscriptionSource(actor, actorKind, subID, sourceID string) (map[string]any, error) {
	list, err := s.DB.ListSubscriptionSources(subID)
	if err != nil {
		return nil, err
	}
	var target *store.SubscriptionSource
	for i := range list {
		if list[i].ID == sourceID {
			cp := list[i]
			target = &cp
			break
		}
	}
	if target == nil {
		return nil, fmt.Errorf("未找到指定的老源：%s", sourceID)
	}
	if err := s.DB.DeleteSubscriptionSource(sourceID); err != nil {
		return nil, err
	}
	aid, _ := s.DB.RecordAuditAndUndo(actor, actorKind, "连载订阅", "解绑了老源「"+sourceID+"」", "sub.unbind_source", *target)
	return map[string]any{"deleted": sourceID, "auditId": aid}, nil
}

func (s *Server) searchSubscriptionSources(ctx context.Context, subID, keyword string, limit int) (map[string]any, error) {
	item, err := s.DB.GetSubscription(subID)
	if err != nil {
		return nil, err
	}
	kw := strings.TrimSpace(keyword)
	if kw == "" {
		if strings.TrimSpace(item.Keyword) != "" {
			kw = strings.TrimSpace(item.Keyword)
		} else {
			kw = item.Title
		}
	}
	if limit <= 0 || limit > 50 {
		limit = 15
	}
	all, errs := s.SubEngine.SearchAllSources(ctx, sub.SearchQuery{
		SubscriptionID: item.ID,
		Keyword:        kw,
		Aliases:        item.Aliases,
		MediaType:      item.MediaType,
		SeasonNum:      item.SeasonNum,
		Year:           item.Year,
		Limit:          limit,
	})
	rankSub := item
	if strings.TrimSpace(keyword) != "" && !strings.EqualFold(kw, item.Title) {
		rankSub.Aliases = append(append([]string(nil), item.Aliases...), kw)
	}
	var ruleSet *sub.CompiledRuleSet
	if groups, gerr := s.DB.ListFilterRuleGroups(); gerr == nil && len(groups) > 0 {
		picked := sub.ResolveEffectiveRuleGroups(groups, rankSub)
		ruleSet, _ = sub.CompileRuleLayers(picked)
	}
	ranked := sub.ScoreAndRankCandidatesWithRules(rankSub, nil, all, ruleSet, item.OriginalLang)
	safeErrs := make([]string, 0, len(errs))
	for _, em := range errs {
		safeErrs = append(safeErrs, store.SanitizeURLSecrets(em))
	}
	return map[string]any{
		"candidates": ranked,
		"rawCount":   len(all),
		"errors":     safeErrs,
	}, nil
}

func (s *Server) listOfflineJobsFiltered(subID string, limit int) ([]store.SubscriptionOfflineJob, error) {
	return s.DB.ListOfflineJobsBySubscription(subID, limit)
}

func (s *Server) retryOfflineJob(ctx context.Context, actor, actorKind, jobID string) (store.SubscriptionOfflineJob, error) {
	created, err := s.SubEngine.RetryOfflineJob(ctx, jobID)
	if err == nil {
		_, _ = s.DB.RecordAuditAndUndo(actor, actorKind, "云盘离线", "重试了离线任务「"+jobID+"」", "sub.retry_offline", nil)
	}
	return created, err
}

func (s *Server) upsertTGChannelWithUndo(actor, actorKind string, in store.TGSourceChannel, hasEnabled bool) (map[string]any, error) {
	existing, _ := s.DB.ListTGSourceChannels(false)
	var prevPtr *store.TGSourceChannel
	for i := range existing {
		if (in.ID != "" && existing[i].ID == in.ID) || strings.EqualFold(existing[i].ChatRef, strings.TrimSpace(in.ChatRef)) {
			cp := existing[i]
			prevPtr = &cp
			break
		}
	}
	if prevPtr != nil {
		if !hasEnabled {
			in.Enabled = prevPtr.Enabled
		}
		in.ID = prevPtr.ID
		in.LastCursorISO = prevPtr.LastCursorISO
		in.LastCheckedAt = prevPtr.LastCheckedAt
		in.LastError = prevPtr.LastError
	} else {
		if !hasEnabled {
			in.Enabled = true
		}
		in.LastCursorISO = ""
		in.LastCheckedAt = ""
		in.LastError = ""
	}
	saved, err := s.DB.UpsertTGSourceChannel(in)
	if err != nil {
		return nil, err
	}
	aid, _ := s.DB.RecordAuditAndUndo(actor, actorKind, "TG 频道池", "保存了频道「"+saved.ChatRef+"」", "tg.channels.upsert", map[string]any{
		"id":   saved.ID,
		"prev": prevPtr,
	})
	return map[string]any{"channel": saved, "id": saved.ID, "auditId": aid}, nil
}

func (s *Server) deleteTGChannelWithUndo(actor, actorKind, id string) (map[string]any, error) {
	existing, _ := s.DB.ListTGSourceChannels(false)
	var prevPtr *store.TGSourceChannel
	for i := range existing {
		if existing[i].ID == id || existing[i].ChatRef == id {
			cp := existing[i]
			prevPtr = &cp
			break
		}
	}
	if prevPtr == nil {
		return nil, fmt.Errorf("未找到指定的 TG 频道：%s", id)
	}
	if err := s.DB.DeleteTGSourceChannel(id); err != nil {
		return nil, err
	}
	aid, _ := s.DB.RecordAuditAndUndo(actor, actorKind, "TG 频道池", "移除了频道「"+prevPtr.ChatRef+"」", "tg.channels.delete", *prevPtr)
	return map[string]any{"deleted": id, "auditId": aid}, nil
}

func (s *Server) searchTGDirect(ctx context.Context, keyword, afterISO string, limit int) (map[string]any, error) {
	kw := strings.TrimSpace(keyword)
	if kw == "" {
		return nil, fmt.Errorf("搜索关键词 keyword 不能为空")
	}
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	prov := sub.NewTGSearchProvider(s.DB)
	cands, err := prov.Search(ctx, sub.SearchQuery{
		Keyword:  kw,
		AfterISO: afterISO,
		Limit:    limit,
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"candidates": cands, "count": len(cands)}, nil
}

func (s *Server) discoveryHealth(ctx context.Context) map[string]any {
	if s.SubEngine != nil {
		return s.SubEngine.HealthStatus(ctx)
	}
	tg := sub.NewTGSearchProvider(s.DB).Health(ctx)
	hg := sub.NewHgemeProvider(s.DB, nil).Health(ctx)
	return map[string]any{
		"tg":        tg,
		"hgeme":     hg,
		"providers": []sub.ProviderHealth{tg, hg},
	}
}

type shareListReq struct {
	StorageID string `json:"storageId"`
	URL       string `json:"url"`
	PassCode  string `json:"passCode"`
	ParentID  string `json:"parentId"`
	MaxDepth  int    `json:"maxDepth"`
	MaxItems  int    `json:"maxItems"`
}

func (s *Server) execStorageShareList(ctx context.Context, req shareListReq) (storage.ShareListResult, error) {
	if strings.TrimSpace(req.StorageID) == "" || strings.TrimSpace(req.URL) == "" {
		return storage.ShareListResult{}, fmt.Errorf("storageId 和 url 不能为空")
	}
	drv, err := s.openDriverByID(req.StorageID)
	if err != nil {
		return storage.ShareListResult{}, err
	}
	sd, ok := drv.(storage.ShareDriver)
	if !ok {
		return storage.ShareListResult{}, storage.ErrNotSupported
	}
	ref, err := sd.ParseShareURL(req.URL, req.PassCode)
	if err != nil {
		return storage.ShareListResult{}, err
	}
	if req.MaxDepth <= 0 {
		req.MaxDepth = 5
	} else if req.MaxDepth > 10 {
		req.MaxDepth = 10
	}
	if req.MaxItems <= 0 {
		req.MaxItems = 1000
	} else if req.MaxItems > 2000 {
		req.MaxItems = 2000
	}
	return sd.ListShare(ctx, ref, storage.ShareListOptions{
		ParentID: req.ParentID,
		MaxDepth: req.MaxDepth,
		MaxItems: req.MaxItems,
	})
}

type shareSaveReq struct {
	StorageID string   `json:"storageId"`
	URL       string   `json:"url"`
	PassCode  string   `json:"passCode"`
	FileIDs   []string `json:"fileIds"`
	DstDirRel string   `json:"dstDirRel"`
}

func (s *Server) execStorageShareSave(ctx context.Context, req shareSaveReq) (storage.ShareSaveResult, error) {
	if strings.TrimSpace(req.StorageID) == "" || strings.TrimSpace(req.URL) == "" {
		return storage.ShareSaveResult{}, fmt.Errorf("storageId 和 url 不能为空")
	}
	if len(req.FileIDs) == 0 {
		return storage.ShareSaveResult{}, fmt.Errorf("fileIds 不能为空")
	}
	dedup := make([]string, 0, len(req.FileIDs))
	seen := make(map[string]bool, len(req.FileIDs))
	for _, fid := range req.FileIDs {
		fid = strings.TrimSpace(fid)
		if fid == "" || seen[fid] {
			continue
		}
		seen[fid] = true
		dedup = append(dedup, fid)
	}
	if len(dedup) == 0 {
		return storage.ShareSaveResult{}, fmt.Errorf("fileIds 不能为空")
	}
	if len(dedup) > 500 {
		return storage.ShareSaveResult{}, fmt.Errorf("单次批量转存最多支持 500 个文件（当前 %d 个）", len(dedup))
	}
	req.FileIDs = dedup
	if hasDotDotSegment(req.DstDirRel) {
		return storage.ShareSaveResult{}, fmt.Errorf("目标目录不能包含非法穿越段（..）")
	}
	drv, err := s.openDriverByID(req.StorageID)
	if err != nil {
		return storage.ShareSaveResult{}, err
	}
	sd, ok := drv.(storage.ShareDriver)
	if !ok {
		return storage.ShareSaveResult{}, storage.ErrNotSupported
	}
	if !storage.CapabilitiesOf(drv).CanShare {
		return storage.ShareSaveResult{}, storage.ErrShareChannelNotConfigured
	}
	ref, err := sd.ParseShareURL(req.URL, req.PassCode)
	if err != nil {
		return storage.ShareSaveResult{}, err
	}
	return sd.SaveShare(ctx, ref, req.FileIDs, req.DstDirRel)
}

type offlineAddReq struct {
	StorageID   string `json:"storageId"`
	URL         string `json:"url"`
	DstDirRel   string `json:"dstDirRel"`
	NewName     string `json:"newName"`
	FileIndexes []int  `json:"fileIndexes"`
}

func isAllowedOfflineURL(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return false
	}
	low := strings.ToLower(s)
	if strings.HasPrefix(low, "magnet:") || strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") ||
		strings.HasPrefix(low, "ed2k://") || strings.HasPrefix(low, "ftp://") {
		return true
	}
	if len(s) == 40 {
		for _, r := range s {
			if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
				return false
			}
		}
		return true
	}
	return false
}

func (s *Server) execStorageOfflineAdd(ctx context.Context, req offlineAddReq) (storage.OfflineTask, error) {
	if strings.TrimSpace(req.StorageID) == "" || strings.TrimSpace(req.URL) == "" {
		return storage.OfflineTask{}, fmt.Errorf("storageId 和 url 不能为空")
	}
	if !isAllowedOfflineURL(req.URL) {
		return storage.OfflineTask{}, fmt.Errorf("不支持的离线任务链接协议（仅支持 magnet/http/https/ed2k/ftp 或 40 位 InfoHash）")
	}
	if hasDotDotSegment(req.DstDirRel) {
		return storage.OfflineTask{}, fmt.Errorf("目标目录不能包含非法穿越段（..）")
	}
	if strings.TrimSpace(req.NewName) != "" {
		if err := storage.ValidateSafeFilename(req.NewName); err != nil {
			return storage.OfflineTask{}, err
		}
	}
	if len(req.FileIndexes) > 500 {
		return storage.OfflineTask{}, fmt.Errorf("单次离线任务最多选择 500 个子文件（当前 %d 个）", len(req.FileIndexes))
	}
	for _, idx := range req.FileIndexes {
		if idx < 0 {
			return storage.OfflineTask{}, fmt.Errorf("离线子文件索引不能为负数：%d", idx)
		}
	}
	drv, err := s.openDriverByID(req.StorageID)
	if err != nil {
		return storage.OfflineTask{}, err
	}
	od, ok := drv.(storage.OfflineDriver)
	if !ok || !storage.CapabilitiesOf(drv).CanOffline {
		return storage.OfflineTask{}, storage.ErrNotSupported
	}
	return od.CreateOfflineTask(ctx, storage.OfflineCreateRequest{
		URL:         req.URL,
		DstDirRel:   req.DstDirRel,
		NewName:     req.NewName,
		FileIndexes: req.FileIndexes,
	})
}

func (s *Server) execStorageOfflineTasks(ctx context.Context, storageID string, page, pageSize int) (map[string]any, error) {
	if strings.TrimSpace(storageID) == "" {
		return nil, fmt.Errorf("storageId 不能为空")
	}
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 || pageSize > 100 {
		pageSize = 50
	}
	drv, err := s.openDriverByID(storageID)
	if err != nil {
		return nil, err
	}
	od, ok := drv.(storage.OfflineDriver)
	if !ok || !storage.CapabilitiesOf(drv).CanOffline {
		return nil, storage.ErrNotSupported
	}
	items, hasMore, err := od.ListOfflineTasks(ctx, page, pageSize)
	if err != nil {
		return nil, err
	}
	return map[string]any{"tasks": items, "hasMore": hasMore, "page": page}, nil
}

/* ---------------- REST Handlers ---------------- */

func (s *Server) handleSubscriptions(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		list, err := s.DB.ListSubscriptions()
		writeResult(w, list, err)
	case http.MethodPost:
		r.Body = http.MaxBytesReader(w, r.Body, 4<<20)
		rawBody, err := io.ReadAll(r.Body)
		if err != nil {
			writeResult(w, nil, err)
			return
		}
		var in struct {
			store.Subscription
			SyncSchedule bool `json:"syncSchedule"`
		}
		if err := json.Unmarshal(rawBody, &in); err != nil {
			writeResult(w, nil, err)
			return
		}
		s.applyDefaultSubscribeConfig(&in.Subscription, rawBody)
		if err := s.validateSubscriptionInput(&in.Subscription); err != nil {
			writeResult(w, nil, err)
			return
		}
		var prevPtr *store.Subscription
		if in.ID != "" {
			if prev, err := s.DB.GetSubscription(in.ID); err == nil {
				cp := prev
				prevPtr = &cp
			}
		}
		sanitizeCreateSubscriptionRuntime(&in.Subscription, prevPtr)
		saved, err := s.DB.SaveSubscription(in.Subscription)
		if err != nil {
			writeResult(w, nil, err)
			return
		}
		if in.SyncSchedule {
			_, _ = sub.SyncSubscriptionSchedule(r.Context(), s.DB, saved)
			if refreshed, rerr := s.DB.GetSubscription(saved.ID); rerr == nil {
				saved = refreshed
			}
		}
		s.Broadcast("subscription", saved)
		aid, _ := s.DB.RecordAuditAndUndo("我", "human", "连载订阅", "创建了订阅「"+saved.Title+"」", "sub.create", map[string]any{
			"id":   saved.ID,
			"prev": prevPtr,
		})
		writeJSON(w, 200, map[string]any{"subscription": saved, "id": saved.ID, "auditId": aid})
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleSubscriptionIngestTG(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	sys, err := s.DB.GetSystemSettings()
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "读取安全配置失败"})
		return
	}
	secret := strings.TrimSpace(sys.TgIngestSecret)
	if secret == "" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "未配置 TG 推送密钥 tgIngestSecret"})
		return
	}
	provided := strings.TrimSpace(r.Header.Get("X-Ingest-Secret"))
	if len(provided) != len(secret) || subtle.ConstantTimeCompare([]byte(provided), []byte(secret)) != 1 {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "TG 推送密钥无效"})
		return
	}
	var in struct {
		ChatRef string `json:"chatRef"`
		MsgID   string `json:"msgId"`
		Text    string `json:"text"`
	}
	if err := readJSON(r, &in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求体 JSON 无效"})
		return
	}
	matched, err := s.SubEngine.IngestTGMessage(r.Context(), in.ChatRef, in.MsgID, in.Text)
	if err != nil {
		writeResult(w, nil, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "matched": matched})
}

func (s *Server) handleSubscriptionByID(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v2/subscriptions/"), "/")
	if rest == "ingest/tg" {
		s.handleSubscriptionIngestTG(w, r)
		return
	}
	parts := strings.Split(rest, "/")
	if len(parts) == 0 || parts[0] == "" {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "未找到订阅路径"})
		return
	}

	if s.handleSubscriptionMPRoute(w, r, parts) {
		return
	}

	// GET /api/v2/subscriptions/offline-jobs
	if len(parts) == 1 && parts[0] == "offline-jobs" {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		res, err := s.listOfflineJobsFiltered(r.URL.Query().Get("subscriptionId"), 100)
		writeResult(w, res, err)
		return
	}

	// POST /api/v2/subscriptions/search
	if len(parts) == 1 && parts[0] == "search" {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var in struct {
			SubscriptionID string `json:"subscriptionId"`
			Keyword        string `json:"keyword"`
			Limit          int    `json:"limit"`
		}
		if err := readJSONOptional(r, &in); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求参数 JSON 格式无效"})
			return
		}
		res, err := s.searchSubscriptionSources(r.Context(), in.SubscriptionID, in.Keyword, in.Limit)
		writeResult(w, res, err)
		return
	}

	// POST /api/v2/subscriptions/candidates/{cid}/approve|reject
	if len(parts) == 3 && parts[0] == "candidates" && r.Method == http.MethodPost {
		candID := parts[1]
		var in struct{ Note string `json:"note"` }
		if err := readJSONOptional(r, &in); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求参数 JSON 格式无效"})
			return
		}
		switch parts[2] {
		case "approve":
			if err := s.SubEngine.ApproveCandidate(r.Context(), candID, in.Note); err != nil {
				writeResult(w, nil, err)
				return
			}
			_, _ = s.DB.RecordAuditAndUndo("我", "human", "连载订阅", "批准执行了候选「"+candID+"」", "sub.approve_candidate", nil)
			writeJSON(w, 200, map[string]any{"ok": true, "candidateId": candID})
			return
		case "reject":
			if err := s.SubEngine.RejectCandidate(candID, in.Note); err != nil {
				writeResult(w, nil, err)
				return
			}
			_, _ = s.DB.RecordAuditAndUndo("我", "human", "连载订阅", "拒绝了候选「"+candID+"」", "sub.reject_candidate", nil)
			writeJSON(w, 200, map[string]any{"ok": true, "candidateId": candID})
			return
		}
	}

	// POST /api/v2/subscriptions/offline-jobs/{jobId}/retry
	if len(parts) == 3 && parts[0] == "offline-jobs" && parts[2] == "retry" {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		res, err := s.retryOfflineJob(r.Context(), "我", "human", parts[1])
		writeResult(w, res, err)
		return
	}

	id := parts[0]
	if len(parts) == 1 {
		switch r.Method {
		case http.MethodGet:
			res, err := s.getSubscriptionDetail(id)
			writeResult(w, res, err)
		case http.MethodPut, http.MethodPatch:
			var rawMap map[string]any
			if err := readJSON(r, &rawMap); err != nil {
				writeResult(w, nil, err)
				return
			}
			rawMap["id"] = id
			rawBytes, _ := json.Marshal(rawMap)
			saved, aid, err := s.updateSubscriptionPatch("我", "human", rawBytes)
			if err != nil {
				writeResult(w, nil, err)
				return
			}
			writeJSON(w, 200, map[string]any{"subscription": saved, "auditId": aid})
		case http.MethodDelete:
			res, err := s.deleteSubscriptionWithUndo("我", "human", id)
			writeResult(w, res, err)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
		return
	}

	if len(parts) == 2 {
		switch parts[1] {
		case "pause":
			if r.Method != http.MethodPost {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			res, err := s.setSubscriptionStatus("我", "human", id, "paused")
			writeResult(w, res, err)
		case "resume":
			if r.Method != http.MethodPost {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			res, err := s.setSubscriptionStatus("我", "human", id, "airing")
			writeResult(w, res, err)
		case "episodes":
			if r.Method != http.MethodGet {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			res, err := s.DB.ListSubscriptionEpisodes(id)
			writeResult(w, res, err)
		case "refresh-schedule":
			if r.Method != http.MethodPost {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			res, err := s.refreshSubscriptionSchedule(r.Context(), id)
			writeResult(w, res, err)
		case "sources":
			switch r.Method {
			case http.MethodGet:
				res, err := s.DB.ListSubscriptionSources(id)
				writeResult(w, res, err)
			case http.MethodPost:
				var in store.SubscriptionSource
				if err := readJSON(r, &in); err != nil {
					writeResult(w, nil, err)
					return
				}
				in.SubscriptionID = id
				res, err := s.bindSubscriptionSource("我", "human", in)
				writeResult(w, res, err)
			default:
				w.WriteHeader(http.StatusMethodNotAllowed)
			}
		case "check":
			if r.Method != http.MethodPost {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			res, err := s.SubEngine.CheckOne(r.Context(), id, "manual")
			writeResult(w, res, err)
		case "candidates":
			if r.Method != http.MethodGet {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			res, err := s.DB.ListSubscriptionCandidates(id, r.URL.Query().Get("status"))
			writeResult(w, res, err)
		case "search":
			if r.Method != http.MethodPost {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			var in struct {
				Keyword string `json:"keyword"`
				Limit   int    `json:"limit"`
			}
			if err := readJSONOptional(r, &in); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求参数 JSON 格式无效"})
				return
			}
			res, err := s.searchSubscriptionSources(r.Context(), id, in.Keyword, in.Limit)
			writeResult(w, res, err)
		case "offline-jobs":
			if r.Method != http.MethodGet {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			res, err := s.listOfflineJobsFiltered(id, 100)
			writeResult(w, res, err)
		case "reset":
			if r.Method != http.MethodPost {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			res, err := s.resetSubscription(id, "我", "human")
			writeResult(w, res, err)
		case "complete":
			if r.Method != http.MethodPost {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			var in struct {
				ArchiveRemove bool `json:"archiveRemove"`
			}
			if err := readJSONOptional(r, &in); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求参数 JSON 格式无效"})
				return
			}
			res, err := s.completeSubscription(id, in.ArchiveRemove, "我", "human")
			writeResult(w, res, err)
		default:
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "未知订阅接口"})
		}
		return
	}

	if len(parts) == 3 && parts[1] == "sources" && r.Method == http.MethodDelete {
		res, err := s.unbindSubscriptionSource("我", "human", id, parts[2])
		writeResult(w, res, err)
		return
	}

	if len(parts) == 4 && parts[1] == "candidates" && r.Method == http.MethodPost {
		candID := parts[2]
		if cand, cerr := s.DB.GetSubscriptionCandidate(candID); cerr != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "候选记录不存在"})
			return
		} else if cand.SubscriptionID != id {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "候选记录不属于当前订阅"})
			return
		}
		var in struct{ Note string `json:"note"` }
		if err := readJSONOptional(r, &in); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求参数 JSON 格式无效"})
			return
		}
		switch parts[3] {
		case "approve":
			if err := s.SubEngine.ApproveCandidate(r.Context(), candID, in.Note); err != nil {
				writeResult(w, nil, err)
				return
			}
			_, _ = s.DB.RecordAuditAndUndo("我", "human", "连载订阅", "批准执行了候选「"+candID+"」", "sub.approve_candidate", nil)
			writeJSON(w, 200, map[string]any{"ok": true, "candidateId": candID})
			return
		case "reject":
			if err := s.SubEngine.RejectCandidate(candID, in.Note); err != nil {
				writeResult(w, nil, err)
				return
			}
			_, _ = s.DB.RecordAuditAndUndo("我", "human", "连载订阅", "拒绝了候选「"+candID+"」", "sub.reject_candidate", nil)
			writeJSON(w, 200, map[string]any{"ok": true, "candidateId": candID})
			return
		}
	}

	w.WriteHeader(http.StatusMethodNotAllowed)
}

func (s *Server) handleTGChannels(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		onlyEnabled := r.URL.Query().Get("onlyEnabled") == "1" || r.URL.Query().Get("onlyEnabled") == "true"
		res, err := s.DB.ListTGSourceChannels(onlyEnabled)
		writeResult(w, res, err)
	case http.MethodPost, http.MethodPut:
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		rawBody, err := io.ReadAll(r.Body)
		if err != nil {
			writeResult(w, nil, err)
			return
		}
		var in store.TGSourceChannel
		if err := json.Unmarshal(rawBody, &in); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求参数 JSON 格式无效"})
			return
		}
		var rawFields map[string]json.RawMessage
		_ = json.Unmarshal(rawBody, &rawFields)
		hasEnabled := false
		for k := range rawFields {
			if strings.EqualFold(k, "enabled") {
				hasEnabled = true
				break
			}
		}
		res, err := s.upsertTGChannelWithUndo("我", "human", in, hasEnabled)
		writeResult(w, res, err)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleTGChannelByID(w http.ResponseWriter, r *http.Request) {
	id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v2/tg/channels/"), "/")
	if r.Method != http.MethodDelete || id == "" {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	res, err := s.deleteTGChannelWithUndo("我", "human", id)
	writeResult(w, res, err)
}

func (s *Server) handleTGSearch(w http.ResponseWriter, r *http.Request) {
	var keyword, after string
	var limit int
	switch r.Method {
	case http.MethodGet:
		keyword = r.URL.Query().Get("q")
		if keyword == "" {
			keyword = r.URL.Query().Get("keyword")
		}
		after = r.URL.Query().Get("after")
		if n, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil {
			limit = n
		}
	case http.MethodPost:
		var in struct {
			Keyword string `json:"keyword"`
			After   string `json:"after"`
			Limit   int    `json:"limit"`
		}
		if err := readJSON(r, &in); err != nil {
			writeResult(w, nil, err)
			return
		}
		keyword, after, limit = in.Keyword, in.After, in.Limit
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	res, err := s.searchTGDirect(r.Context(), keyword, after, limit)
	writeResult(w, res, err)
}

func (s *Server) handleTGHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, 200, s.discoveryHealth(r.Context()))
}

func (s *Server) handleStorageShareList(w http.ResponseWriter, r *http.Request, storageID string) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req shareListReq
	if err := readJSON(r, &req); err != nil {
		writeResult(w, nil, err)
		return
	}
	req.StorageID = storageID
	res, err := s.execStorageShareList(r.Context(), req)
	writeResult(w, res, err)
}

func (s *Server) handleStorageShareSave(w http.ResponseWriter, r *http.Request, storageID string) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req shareSaveReq
	if err := readJSON(r, &req); err != nil {
		writeResult(w, nil, err)
		return
	}
	req.StorageID = storageID
	res, err := s.execStorageShareSave(r.Context(), req)
	if err == nil {
		_, _ = s.DB.RecordAuditAndUndo("我", "human", "云盘转存", fmt.Sprintf("定向转存了 %d 个分享文件至「%s」", res.SavedCount, req.DstDirRel), "storage.share_save", nil)
	}
	writeResult(w, res, err)
}

func (s *Server) handleStorageOfflineAdd(w http.ResponseWriter, r *http.Request, storageID string) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req offlineAddReq
	if err := readJSON(r, &req); err != nil {
		writeResult(w, nil, err)
		return
	}
	req.StorageID = storageID
	res, err := s.execStorageOfflineAdd(r.Context(), req)
	if err == nil {
		_, _ = s.DB.RecordAuditAndUndo("我", "human", "云盘离线", "向存储「"+storageID+"」投递了离线任务", "storage.offline_add", nil)
	}
	writeResult(w, res, err)
}

func (s *Server) handleStorageOfflineTasks(w http.ResponseWriter, r *http.Request, storageID string) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	pageSize, _ := strconv.Atoi(r.URL.Query().Get("pageSize"))
	res, err := s.execStorageOfflineTasks(r.Context(), storageID, page, pageSize)
	writeResult(w, res, err)
}
