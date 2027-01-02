package api

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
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
	"candidates":       true,
	"offline-jobs":     true,
	"search":           true,
	"search-resources": true,
	"ingest":           true,
	"batch":            true,
	"history":          true,
	"defaults":         true,
	"rule-groups":      true,
	"providers":        true,
	"tmdb":             true,
	"poster-proxy":     true,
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
	if mt := strings.ToLower(strings.TrimSpace(in.MediaType)); mt != "" {
		if !isValidMediaTypeKey(mt) {
			return fmt.Errorf("订阅媒体类型无效：%s（支持 tv/anime/variety/movie/adult/other 或 custom_* 自定义分类）", mt)
		}
		in.MediaType = mt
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
		st, gerr := s.DB.GetStorage(in.PrimaryStorageID, false)
		if gerr != nil {
			return fmt.Errorf("主目标存储不存在：%s", in.PrimaryStorageID)
		}
		if strings.EqualFold(st.DriverType, "local") {
			return fmt.Errorf("订阅主目标仅支持云盘存储（如 123 云盘、光鸭云盘），不支持本地存储")
		}
	}
	if strings.TrimSpace(in.SecondaryStorageID) != "" {
		if strings.TrimSpace(in.SecondaryStorageID) == strings.TrimSpace(in.PrimaryStorageID) {
			return fmt.Errorf("备选云盘不能与主目标云盘相同")
		}
		st, gerr := s.DB.GetStorage(in.SecondaryStorageID, false)
		if gerr != nil {
			return fmt.Errorf("备用目标存储不存在：%s", in.SecondaryStorageID)
		}
		if strings.EqualFold(st.DriverType, "local") {
			return fmt.Errorf("订阅备选目标仅支持云盘存储，不支持本地存储")
		}
	}
	if in.RoutingPolicy == "mirror_both" && (strings.TrimSpace(in.SecondaryStorageID) == "" || strings.TrimSpace(in.SecondaryDstPath) == "") {
		return fmt.Errorf("选择「双盘镜像」时必须同时配置备选云盘与备选路径")
	}
	return nil
}

func (s *Server) registerSubscriptionBusOps() {
	/* ---------------- Subscriptions (19 ops) ---------------- */

	s.Bus.Register(bus.Operation{
		ID: "sub.list", Domain: "subscription", Summary: "列出全部 AI 连载订阅及运行状态", Perm: bus.PermRead,
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			list, err := s.DB.ListSubscriptions()
			if err != nil {
				return nil, err
			}
			if p.Kind != "human" {
				for i := range list {
					list[i].LastError = engine.SanitizeErrForLog(errors.New(list[i].LastError))
					if list[i].LastError == "" {
						continue
					}
					list[i].LastError = store.SanitizeURLSecrets(list[i].LastError)
				}
			}
			return list, nil
		},
	})

	s.Bus.Register(bus.Operation{
		ID: "sub.get", Domain: "subscription", Summary: "查看单个订阅详情、绑定老源与分集进度", Perm: bus.PermRead,
		InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			detail, err := s.getSubscriptionDetail(in.ID)
			if err != nil {
				return nil, err
			}
			if p.Kind != "human" {
				sanitizeSubscriptionDetailForAI(detail)
			}
			return detail, nil
		},
	})

	s.Bus.Register(bus.Operation{
		ID: "sub.create", Domain: "subscription", Summary: "创建一条 AI 连载订阅（支持自动继承默认规则与 checkNow 一步筛选入库，支持一键撤销）", Perm: bus.PermConfig,
		InputSchema: json.RawMessage(`{"type":"object","required":["title"],"properties":{"id":{"type":"string"},"title":{"type":"string"},"aliases":{"type":"array","items":{"type":"string"}},"keyword":{"type":"string"},"mediaType":{"type":"string","description":"媒体类型：tv/anime/variety/movie/adult/other 或自定义分类 key（custom_*）"},"year":{"type":"integer"},"seasonNum":{"type":"integer"},"tmdbId":{"type":"integer"},"bgmId":{"type":"integer"},"doubanId":{"type":"string"},"imdbId":{"type":"string"},"posterUrl":{"type":"string"},"backdropUrl":{"type":"string"},"voteAverage":{"type":"number"},"overview":{"type":"string"},"episodeGroup":{"type":"string"},"startEpisode":{"type":"integer"},"totalEpisode":{"type":"integer"},"manualTotalEpisode":{"type":"boolean"},"primaryStorageId":{"type":"string"},"primaryDstPath":{"type":"string"},"secondaryStorageId":{"type":"string"},"secondaryDstPath":{"type":"string"},"routingPolicy":{"type":"string","enum":["prefer_primary","match_source_drive","mirror_both"]},"linkedPipelineId":{"type":"string"},"autoMode":{"type":"string","enum":["auto","ask_first"]},"zhOnly":{"type":"boolean"},"minQuality":{"type":"string","enum":["all","4k","1080p","720p"]},"minSeeds":{"type":"integer"},"quality":{"type":"string"},"resolution":{"type":"string"},"effect":{"type":"string"},"includeRegex":{"type":"string"},"excludeRegex":{"type":"string"},"filterGroupIds":{"type":"array","items":{"type":"string"}},"customWords":{"type":"string"},"sourceSites":{"type":"array","items":{"type":"string"}},"searchIntervalHours":{"type":"integer"},"allowUpgrade":{"type":"boolean"},"bestVersionFull":{"type":"boolean"},"scheduleOverrideJson":{"type":"string"},"syncSchedule":{"type":"boolean"},"checkNow":{"type":"boolean","description":"创建完成后立即同步播出日历并执行首轮搜源筛选与统一入库"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				store.Subscription
				SyncSchedule bool `json:"syncSchedule"`
				CheckNow     bool `json:"checkNow"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			s.applyDefaultSubscribeConfig(&in.Subscription, raw)
			if err := s.validateSubscriptionInput(&in.Subscription); err != nil {
				return nil, err
			}
			var prevPtr *store.Subscription
			var saved store.Subscription
			doSave := func() error {
				if in.ID != "" {
					if prev, err := s.DB.GetSubscription(in.ID); err == nil {
						if p.Kind != "human" && p.Kind != "user" && p.Kind != "system" {
							return fmt.Errorf("安全保护：订阅已存在，请使用 sub.update 修改既有订阅")
						}
						cp := prev
						prevPtr = &cp
					}
				}
				sanitizeCreateSubscriptionRuntime(&in.Subscription, prevPtr)
				var serr error
				saved, serr = s.DB.SaveSubscription(in.Subscription)
				return serr
			}
			var err error
			if in.ID != "" && s.SubEngine != nil {
				err = s.SubEngine.WithSubLock(in.ID, doSave)
			} else {
				err = doSave()
			}
			if err != nil {
				return nil, err
			}
			if in.SyncSchedule || in.CheckNow {
				_, _ = sub.SyncSubscriptionSchedule(ctx, s.DB, saved)
				if refreshed, rerr := s.DB.GetSubscription(saved.ID); rerr == nil {
					saved = refreshed
				}
			}
			var checkSummary any
			var checkErrStr string
			if in.CheckNow && s.SubEngine != nil {
				sum, cerr := s.SubEngine.CheckOne(ctx, saved.ID, "create")
				if cerr != nil {
					checkErrStr = store.SanitizeURLSecrets(cerr.Error())
				} else {
					checkSummary = sum
				}
				if refreshed, rerr := s.DB.GetSubscription(saved.ID); rerr == nil {
					saved = refreshed
				}
			}
			s.Broadcast("subscription", saved)
			aid, _ := s.DB.RecordAuditAndUndo(p.Name, p.Kind, "连载订阅", "创建了订阅「"+saved.Title+"」", "sub.create", map[string]any{
				"id":   saved.ID,
				"prev": prevPtr,
			})
			resp := map[string]any{"subscription": saved, "id": saved.ID, "auditId": aid}
			if checkSummary != nil {
				resp["checkSummary"] = checkSummary
			}
			if checkErrStr != "" {
				resp["checkError"] = checkErrStr
			}
			return resp, nil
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
		subID := payload.ID
		if subID == "" && payload.Prev != nil {
			subID = payload.Prev.ID
		}
		runLocked := func(fn func() error) error {
			if s.SubEngine != nil && subID != "" {
				return s.SubEngine.WithSubLock(subID, fn)
			}
			return fn()
		}
		if payload.Prev != nil {
			var saved store.Subscription
			err := runLocked(func() error {
				var serr error
				saved, serr = s.DB.SaveSubscription(*payload.Prev)
				return serr
			})
			if err == nil {
				s.Broadcast("subscription", saved)
			}
			return err
		}
		if payload.ID != "" {
			if err := runLocked(func() error { return s.DB.DeleteSubscription(payload.ID) }); err != nil {
				return err
			}
			s.Broadcast("subscription", map[string]any{"id": payload.ID, "deleted": true})
		}
		return nil
	})

	s.Bus.Register(bus.Operation{
		ID: "sub.update", Domain: "subscription", Summary: "局部更新连载订阅配置（支持一键撤销，暂停/恢复请用 sub.pause/sub.resume）", Perm: bus.PermConfig,
		InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"string"},"title":{"type":"string"},"aliases":{"type":"array","items":{"type":"string"}},"keyword":{"type":"string"},"mediaType":{"type":"string","description":"媒体类型：tv/anime/variety/movie/adult/other 或自定义分类 key（custom_*）"},"year":{"type":"integer"},"seasonNum":{"type":"integer"},"tmdbId":{"type":"integer"},"bgmId":{"type":"integer"},"doubanId":{"type":"string"},"imdbId":{"type":"string"},"posterUrl":{"type":"string"},"backdropUrl":{"type":"string"},"voteAverage":{"type":"number"},"overview":{"type":"string"},"episodeGroup":{"type":"string"},"startEpisode":{"type":"integer"},"totalEpisode":{"type":"integer"},"manualTotalEpisode":{"type":"boolean"},"primaryStorageId":{"type":"string"},"primaryDstPath":{"type":"string"},"secondaryStorageId":{"type":"string"},"secondaryDstPath":{"type":"string"},"routingPolicy":{"type":"string"},"linkedPipelineId":{"type":"string"},"autoMode":{"type":"string","enum":["auto","ask_first"]},"zhOnly":{"type":"boolean"},"minQuality":{"type":"string"},"minSeeds":{"type":"integer"},"quality":{"type":"string"},"resolution":{"type":"string"},"effect":{"type":"string"},"includeRegex":{"type":"string"},"excludeRegex":{"type":"string"},"filterGroupIds":{"type":"array","items":{"type":"string"}},"customWords":{"type":"string"},"sourceSites":{"type":"array","items":{"type":"string"}},"searchIntervalHours":{"type":"integer"},"allowUpgrade":{"type":"boolean"},"bestVersionFull":{"type":"boolean"},"scheduleOverrideJson":{"type":"string"}}}`),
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
		var saved store.Subscription
		saveFn := func() error {
			var serr error
			saved, serr = s.DB.SaveSubscription(prev)
			return serr
		}
		var err error
		if s.SubEngine != nil && prev.ID != "" {
			err = s.SubEngine.WithSubLock(prev.ID, saveFn)
		} else {
			err = saveFn()
		}
		if err == nil {
			s.Broadcast("subscription", saved)
		}
		return err
	})

	s.Bus.Register(bus.Operation{
		ID: "sub.delete", Domain: "subscription", Summary: "删除连载订阅记录（保留云盘文件，支持一键撤销）", Perm: bus.PermConfig,
		InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				ID string `json:"id"`
			}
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
		var saved store.Subscription
		restoreFn := func() error {
			var rerr error
			saved, rerr = s.DB.RestoreDeletedSubscription(snap.Subscription, snap.Sources, snap.Episodes)
			return rerr
		}
		var err error
		if s.SubEngine != nil && snap.Subscription.ID != "" {
			err = s.SubEngine.WithSubLock(snap.Subscription.ID, restoreFn)
		} else {
			err = restoreFn()
		}
		if err != nil {
			return err
		}
		s.Broadcast("subscription", saved)
		return nil
	})

	s.Bus.Register(bus.Operation{
		ID: "sub.pause", Domain: "subscription", Summary: "暂停指定订阅的自动追更", Perm: bus.PermRun,
		InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				ID string `json:"id"`
			}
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
			var in struct {
				ID string `json:"id"`
			}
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
			var in struct {
				ID string `json:"id"`
			}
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
			var in struct {
				ID string `json:"id"`
			}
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
			var in struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			list, err := s.DB.ListSubscriptionSources(in.ID)
			if err != nil {
				return nil, err
			}
			if p.Kind != "human" {
				sanitizeSubSourcesForAI(list)
			}
			return list, nil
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
		ID: "sub.check_now", Domain: "subscription", Summary: "立即执行 7 步追更检查闭环（对账→判缺→老源→搜索→打分→执行/入队→推进窗口）", Perm: bus.PermRun,
		InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			if s.SubEngine == nil {
				return nil, fmt.Errorf("订阅引擎尚未就绪")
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
			list, err := s.DB.ListSubscriptionCandidates(in.ID, in.Status)
			if err != nil {
				return nil, err
			}
			if p.Kind != "human" {
				sanitizeSubCandidatesForAI(list)
			}
			return list, nil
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
			if s.SubEngine == nil {
				return nil, fmt.Errorf("订阅引擎尚未就绪")
			}
			if p.Kind != "human" {
				if sc, gerr := s.DB.GetSubscriptionCandidate(in.CandidateID); gerr == nil {
					if _, pts, locked := sub.ParseZy4kLockedURL(sc.URL); locked && !s.SubEngine.CanAutoUnlockZy4k(pts) {
						return nil, fmt.Errorf("安全保护：该候选需消耗 %d 积分解锁且未开启对应自动解锁授权，请由管理员在 Web 界面人工确认", pts)
					}
				}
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
			if s.SubEngine == nil {
				return nil, fmt.Errorf("订阅引擎尚未就绪")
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
			res, err := s.searchSubscriptionSources(ctx, in.ID, in.Keyword, in.Limit)
			if err != nil {
				return nil, err
			}
			if p.Kind != "human" {
				if cands, ok := res["candidates"].([]sub.Candidate); ok {
					sanitizeProviderCandidatesForAI(cands)
					res["candidates"] = cands
				}
			}
			return res, nil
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
			list, err := s.listOfflineJobsFiltered(in.SubscriptionID, in.Limit)
			if err != nil {
				return nil, err
			}
			if p.Kind != "human" {
				sanitizeOfflineJobsForAI(list)
			}
			return list, nil
		},
	})

	s.Bus.Register(bus.Operation{
		ID: "sub.retry_offline", Domain: "subscription", Summary: "重新投递失败的云盘离线下载任务", Perm: bus.PermRun,
		InputSchema: json.RawMessage(`{"type":"object","required":["jobId"],"properties":{"jobId":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				JobID string `json:"jobId"`
			}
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
			var in struct {
				OnlyEnabled bool `json:"onlyEnabled"`
			}
			_ = json.Unmarshal(raw, &in)
			list, err := s.DB.ListTGSourceChannels(in.OnlyEnabled)
			if err != nil {
				return nil, err
			}
			if p.Kind != "human" {
				for i := range list {
					if list[i].LastError != "" {
						list[i].LastError = store.SanitizeURLSecrets(engine.SanitizeErrForLog(errors.New(list[i].LastError)))
					}
				}
			}
			return list, nil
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
			var in struct {
				ID string `json:"id"`
			}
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
		ID: "tg.channels.presets", Domain: "tg", Summary: "列出参考项目整合的公开 Telegram 频道推荐清单", Perm: bus.PermRead,
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			return s.listTGChannelPresets(), nil
		},
	})

	s.Bus.Register(bus.Operation{
		ID: "tg.channels.import_presets", Domain: "tg", Summary: "一键导入精选公开 Telegram 资源频道到频道池", Perm: bus.PermConfig,
		InputSchema: json.RawMessage(`{"type":"object","properties":{"chatRefs":{"type":"array","items":{"type":"string"}}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				ChatRefs []string `json:"chatRefs"`
			}
			_ = json.Unmarshal(raw, &in)
			return s.importTGChannelPresets(p.Name, p.Kind, in.ChatRefs)
		},
	})

	s.Bus.Register(bus.Operation{
		ID: "tg.search", Domain: "tg", Summary: "即时检索公开 Telegram 频道（或外置桥接）分享与磁链", Perm: bus.PermRead,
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
			res, err := s.searchTGDirect(ctx, in.Keyword, in.After, in.Limit)
			if err != nil {
				return nil, err
			}
			if p.Kind != "human" {
				if cands, ok := res["candidates"].([]sub.Candidate); ok {
					sanitizeProviderCandidatesForAI(cands)
					res["candidates"] = cands
				}
			}
			return res, nil
		},
	})

	s.Bus.Register(bus.Operation{
		ID: "sub.test_provider", Domain: "subscription", Summary: "对单个内置资源搜索站点插件执行实时检索测试", Perm: bus.PermRead,
		InputSchema: json.RawMessage(`{"type":"object","required":["providerId","keyword"],"properties":{"providerId":{"type":"string"},"keyword":{"type":"string"},"limit":{"type":"integer"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				ProviderID string `json:"providerId"`
				Keyword    string `json:"keyword"`
				Limit      int    `json:"limit"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			if s.SubEngine == nil {
				return nil, fmt.Errorf("订阅引擎尚未就绪")
			}
			cands, durMs, err := s.SubEngine.TestProvider(ctx, in.ProviderID, in.Keyword, in.Limit)
			if err != nil {
				return nil, err
			}
			if p.Kind != "human" {
				sanitizeProviderCandidatesForAI(cands)
			}
			return map[string]any{"provider": in.ProviderID, "candidates": cands, "count": len(cands), "durationMs": durMs}, nil
		},
	})

	s.Bus.Register(bus.Operation{
		ID: "tg.health", Domain: "tg", Summary: "探测 Telegram频道 与全部内置资源搜索站点插件健康状态", Perm: bus.PermRead,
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
				_, _ = s.DB.RecordAuditAndUndo(p.Name, p.Kind, "云盘转存", fmt.Sprintf("定向转存了 %d 个分享文件至「%s」", res.SavedCount, res.DstDir), "storage.share_save", nil)
			}
			return res, err
		},
	})

	s.Bus.Register(bus.Operation{
		ID: "storage.share_quick_save", Domain: "storage", Summary: "解析并一键转存分享链接中的视频/字幕文件到目标网盘目录", Perm: bus.PermRun,
		InputSchema: json.RawMessage(`{"type":"object","required":["storageId","url","dstDirRel"],"properties":{"storageId":{"type":"string"},"url":{"type":"string"},"passCode":{"type":"string"},"dstDirRel":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in shareQuickSaveReq
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			res, err := s.execStorageShareQuickSave(ctx, in)
			if err == nil {
				_, _ = s.DB.RecordAuditAndUndo(p.Name, p.Kind, "云盘转存", fmt.Sprintf("一键转存了 %d 个分享文件至「%s」", res.SavedCount, res.DstDir), "storage.share_quick_save", nil)
			}
			return res, err
		},
	})

	s.Bus.Register(bus.Operation{
		ID: "sub.search_resources", Domain: "subscription", Summary: "跨全部已启用资源搜索站点并发检索网盘分享/秒传/磁力", Perm: bus.PermRead,
		InputSchema: json.RawMessage(`{"type":"object","required":["keyword"],"properties":{"keyword":{"type":"string"},"sites":{"type":"array","items":{"type":"string"}},"kind":{"type":"string"},"limit":{"type":"integer"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				Keyword string   `json:"keyword"`
				Sites   []string `json:"sites"`
				Kind    string   `json:"kind"`
				Limit   int      `json:"limit"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			kw := strings.TrimSpace(in.Keyword)
			if kw == "" {
				return nil, fmt.Errorf("搜索关键词 keyword 不能为空")
			}
			limit := in.Limit
			if limit <= 0 || limit > 50 {
				limit = 20
			}
			if s.SubEngine == nil {
				return nil, fmt.Errorf("订阅引擎尚未就绪")
			}
			start := time.Now()
			all, stats, filteredOut := s.SubEngine.SearchSourcesStreamFiltered(ctx, sub.SearchQuery{Keyword: kw, Limit: limit}, in.Sites, nil, nil)
			if kind := strings.ToLower(strings.TrimSpace(in.Kind)); kind != "" && kind != "all" {
				filtered := make([]sub.Candidate, 0, len(all))
				for _, c := range all {
					if strings.EqualFold(c.Kind, kind) {
						filtered = append(filtered, c)
					}
				}
				all = filtered
			}
			if p.Kind != "human" {
				sanitizeProviderCandidatesForAI(all)
			}
			return map[string]any{
				"candidates":     all,
				"providerStats":  stats,
				"totalProviders": len(stats),
				"filteredOut":    filteredOut,
				"elapsedMs":      time.Since(start).Milliseconds(),
			}, nil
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
		"tmdbId": true, "bgmId": true, "doubanId": true, "imdbId": true,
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
	var saved store.Subscription
	doUpdate := func() error {
		var gerr error
		prev, gerr = s.DB.GetSubscription(id)
		if gerr != nil {
			return gerr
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
			return err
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
			return err
		}
		// Reset full-season upgrade baseline when the target episode range expands.
		if next.BestVersionFull && (next.StartEpisode < prev.StartEpisode || (next.TotalEpisode > prev.TotalEpisode && prev.TotalEpisode > 0)) {
			next.CurrentPriority = 0
		}
		var serr error
		saved, serr = s.DB.SaveSubscription(next)
		return serr
	}
	if s.SubEngine != nil {
		err = s.SubEngine.WithSubLock(id, doUpdate)
	} else {
		err = doUpdate()
	}
	if err != nil {
		return store.Subscription{}, "", err
	}
	s.Broadcast("subscription", saved)
	aid, _ := s.DB.RecordAuditAndUndo(actor, actorKind, "连载订阅", "更新了订阅「"+saved.Title+"」", "sub.update", prev)
	return saved, aid, nil
}

func (s *Server) deleteSubscriptionWithUndo(actor, actorKind, id string) (map[string]any, error) {
	var prev store.Subscription
	var sources []store.SubscriptionSource
	var episodes []store.SubscriptionEpisode
	doDelete := func() error {
		var err error
		prev, err = s.DB.GetSubscription(id)
		if err != nil {
			return err
		}
		sources, _ = s.DB.ListSubscriptionSources(id)
		episodes, _ = s.DB.ListSubscriptionEpisodes(id)
		return s.DB.DeleteSubscription(id)
	}
	var err error
	if s.SubEngine != nil {
		err = s.SubEngine.WithSubLock(id, doDelete)
	} else {
		err = doDelete()
	}
	if err != nil {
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
	var saved store.Subscription
	doSet := func() error {
		cur, err := s.DB.GetSubscription(id)
		if err != nil {
			return err
		}
		cur.Status = status
		var serr error
		saved, serr = s.DB.SaveSubscription(cur)
		return serr
	}
	var err error
	if s.SubEngine != nil {
		err = s.SubEngine.WithSubLock(id, doSet)
	} else {
		err = doSet()
	}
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
	var res map[string]any
	doRefresh := func() error {
		item, err := s.DB.GetSubscription(id)
		if err != nil {
			return err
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
		res = map[string]any{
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
		return nil
	}
	var err error
	if s.SubEngine != nil {
		err = s.SubEngine.WithSubLock(id, doRefresh)
	} else {
		err = doRefresh()
	}
	if err != nil {
		return nil, err
	}
	return res, nil
}

func (s *Server) bindSubscriptionSource(actor, actorKind string, in store.SubscriptionSource) (map[string]any, error) {
	if strings.TrimSpace(in.SubscriptionID) == "" || strings.TrimSpace(in.SourceURL) == "" {
		return nil, fmt.Errorf("subscriptionId 和 sourceUrl 不能为空")
	}
	su, serr := url.Parse(strings.TrimSpace(in.SourceURL))
	if serr != nil || (!strings.EqualFold(su.Scheme, "http") && !strings.EqualFold(su.Scheme, "https")) || su.Hostname() == "" {
		return nil, fmt.Errorf("sourceUrl 必须为合法的 http/https 链接")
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
	if s.SubEngine == nil {
		return nil, fmt.Errorf("订阅引擎尚未就绪")
	}
	all, errs := s.SubEngine.SearchSourcesForSites(ctx, sub.SearchQuery{
		SubscriptionID: item.ID,
		Keyword:        kw,
		Aliases:        item.Aliases,
		MediaType:      item.MediaType,
		SeasonNum:      item.SeasonNum,
		Year:           item.Year,
		Limit:          limit,
	}, item.SourceSites)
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

func sanitizeSubSourcesForAI(list []store.SubscriptionSource) {
	for i := range list {
		list[i].SourceURL = store.SanitizeURLSecrets(list[i].SourceURL)
		if list[i].PassCode != "" {
			list[i].PassCode = "***"
		}
		if list[i].LastError != "" {
			list[i].LastError = store.SanitizeURLSecrets(engine.SanitizeErrForLog(errors.New(list[i].LastError)))
		}
	}
}

func sanitizeProviderCandidatesForAI(list []sub.Candidate) {
	for i := range list {
		list[i].URL = store.SanitizeURLSecrets(list[i].URL)
		if list[i].PassCode != "" {
			list[i].PassCode = "***"
		}
	}
}

func sanitizeSubCandidatesForAI(list []store.SubscriptionCandidate) {
	for i := range list {
		list[i].URL = store.SanitizeURLSecrets(list[i].URL)
		if list[i].PassCode != "" {
			list[i].PassCode = "***"
		}
	}
}

func sanitizeOfflineJobsForAI(list []store.SubscriptionOfflineJob) {
	for i := range list {
		list[i].MagnetURL = store.SanitizeURLSecrets(list[i].MagnetURL)
		if list[i].LastError != "" {
			list[i].LastError = store.SanitizeURLSecrets(engine.SanitizeErrForLog(errors.New(list[i].LastError)))
		}
	}
}

func sanitizeSubscriptionDetailForAI(detail map[string]any) {
	if sObj, ok := detail["subscription"].(store.Subscription); ok && sObj.LastError != "" {
		sObj.LastError = store.SanitizeURLSecrets(engine.SanitizeErrForLog(errors.New(sObj.LastError)))
		detail["subscription"] = sObj
	}
	if srcs, ok := detail["sources"].([]store.SubscriptionSource); ok {
		sanitizeSubSourcesForAI(srcs)
		detail["sources"] = srcs
	}
	if cands, ok := detail["candidates"].([]store.SubscriptionCandidate); ok {
		sanitizeSubCandidatesForAI(cands)
		detail["candidates"] = cands
	}
	if jobs, ok := detail["offlineJobs"].([]store.SubscriptionOfflineJob); ok {
		sanitizeOfflineJobsForAI(jobs)
		detail["offlineJobs"] = jobs
	}
}

func (s *Server) listOfflineJobsFiltered(subID string, limit int) ([]store.SubscriptionOfflineJob, error) {
	return s.DB.ListOfflineJobsBySubscription(subID, limit)
}

func (s *Server) retryOfflineJob(ctx context.Context, actor, actorKind, jobID string) (store.SubscriptionOfflineJob, error) {
	if s.SubEngine == nil {
		return store.SubscriptionOfflineJob{}, fmt.Errorf("订阅引擎尚未就绪")
	}
	created, err := s.SubEngine.RetryOfflineJob(ctx, jobID)
	if err == nil {
		_, _ = s.DB.RecordAuditAndUndo(actor, actorKind, "云盘离线", "重试了离线任务「"+jobID+"」", "sub.retry_offline", nil)
	}
	return created, err
}

func (s *Server) upsertTGChannelWithUndo(actor, actorKind string, in store.TGSourceChannel, hasEnabled bool) (map[string]any, error) {
	if slug := sub.NormalizeTGChannelSlug(in.ChatRef); slug != "" {
		in.ChatRef = "@" + slug
	} else {
		in.ChatRef = strings.TrimSpace(in.ChatRef)
	}
	inSlug := sub.NormalizeTGChannelSlug(in.ChatRef)
	existing, _ := s.DB.ListTGSourceChannels(false)
	var prevPtr *store.TGSourceChannel
	for i := range existing {
		exSlug := sub.NormalizeTGChannelSlug(existing[i].ChatRef)
		if (in.ID != "" && existing[i].ID == in.ID) ||
			strings.EqualFold(existing[i].ChatRef, in.ChatRef) ||
			(inSlug != "" && exSlug != "" && strings.EqualFold(exSlug, inSlug)) {
			cp := existing[i]
			prevPtr = &cp
			break
		}
	}
	if prevPtr != nil {
		if !hasEnabled {
			in.Enabled = prevPtr.Enabled
		}
		if strings.TrimSpace(in.Title) == "" {
			in.Title = prevPtr.Title
		}
		if in.Priority == 0 {
			in.Priority = prevPtr.Priority
		}
		if len(in.DriveTags) == 0 {
			in.DriveTags = prevPtr.DriveTags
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
	StorageID    string   `json:"storageId"`
	URL          string   `json:"url"`
	PassCode     string   `json:"passCode"`
	FileIDs      []string `json:"fileIds"`
	DstDirRel    string   `json:"dstDirRel"`
	Title        string   `json:"title,omitempty"`
	AutoOrganize *bool    `json:"autoOrganize,omitempty"`
	AutoScrape   *bool    `json:"autoScrape,omitempty"`
}

type shareSaveResult struct {
	storage.ShareSaveResult
	DstDir            string `json:"dstDir"`
	PostJobID         string `json:"postJobId,omitempty"`
	PostProcessQueued bool   `json:"postProcessQueued,omitempty"`
	PostProcessNote   string `json:"postProcessNote,omitempty"`
}

func (s *Server) execStorageShareSave(ctx context.Context, req shareSaveReq) (shareSaveResult, error) {
	if strings.TrimSpace(req.StorageID) == "" || strings.TrimSpace(req.URL) == "" {
		return shareSaveResult{}, fmt.Errorf("storageId 和 url 不能为空")
	}
	if len(req.FileIDs) == 0 {
		return shareSaveResult{}, fmt.Errorf("fileIds 不能为空")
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
		return shareSaveResult{}, fmt.Errorf("fileIds 不能为空")
	}
	if len(dedup) > 500 {
		return shareSaveResult{}, fmt.Errorf("单次批量转存最多支持 500 个文件（当前 %d 个）", len(dedup))
	}
	req.FileIDs = dedup
	if hasDotDotSegment(req.DstDirRel) {
		return shareSaveResult{}, fmt.Errorf("目标目录不能包含非法穿越段（..）")
	}
	baseDst := resolveManualCloudDstDir(req.DstDirRel)
	autoArchive := isRelayCloudDstDir(req.DstDirRel)
	dst := baseDst
	preScoped := false
	if autoArchive {
		dst = allocateCloudRelayWorkspace(req.Title, "share")
		preScoped = true
	}
	drv, err := s.openDriverByID(req.StorageID)
	if err != nil {
		return shareSaveResult{}, err
	}
	sd, ok := drv.(storage.ShareDriver)
	if !ok {
		return shareSaveResult{}, storage.ErrNotSupported
	}
	if !storage.CapabilitiesOf(drv).CanShare {
		return shareSaveResult{}, storage.ErrShareChannelNotConfigured
	}
	ref, err := sd.ParseShareURL(req.URL, req.PassCode)
	if err != nil {
		return shareSaveResult{}, err
	}
	if storage.CapabilitiesOf(drv).CanWrite {
		_ = drv.Mkdir(ctx, dst)
	}
	preSnap := s.snapshotDirChildNames(ctx, drv, dst)
	res, err := sd.SaveShare(ctx, ref, req.FileIDs, dst)
	if err != nil {
		return shareSaveResult{}, err
	}
	s.invalidateFSListCache(req.StorageID)
	savedCount := res.SavedCount
	if savedCount <= 0 {
		savedCount = len(req.FileIDs)
	}
	out := shareSaveResult{
		ShareSaveResult: res,
		DstDir:          dst,
	}
	autoOrg := true
	if req.AutoOrganize != nil {
		autoOrg = *req.AutoOrganize
	}
	autoScrape := true
	if req.AutoScrape != nil {
		autoScrape = *req.AutoScrape
	}
	if autoOrg || autoScrape {
		if st, serr := s.DB.GetStorage(req.StorageID, false); serr == nil && !strings.EqualFold(st.DriverType, "local") {
			out.PostJobID = s.startTrackedSharePostProcess(CloudLandingRequest{
				StorageID:    req.StorageID,
				TargetDir:    dst,
				TitleHint:    strings.TrimSpace(req.Title),
				PreSnapshot:  preSnap,
				PreScopedDir: preScoped,
				AutoArchive:  autoArchive,
				Origin:       "manual_share",
				SourceKind:   "share_save",
				AutoOrganize: autoOrg,
				AutoScrape:   autoScrape,
			}, savedCount)
			out.PostProcessQueued = true
			out.PostProcessNote = "已联动后台整理与刮削"
		}
	}
	return out, nil
}

type shareQuickSaveReq struct {
	StorageID    string `json:"storageId"`
	URL          string `json:"url"`
	PassCode     string `json:"passCode"`
	DstDirRel    string `json:"dstDirRel"`
	Title        string `json:"title,omitempty"`
	AutoOrganize *bool  `json:"autoOrganize,omitempty"`
	AutoScrape   *bool  `json:"autoScrape,omitempty"`
}

type shareQuickSaveResult struct {
	SavedCount        int    `json:"savedCount"`
	TotalFound        int    `json:"totalFound"`
	DstDir            string `json:"dstDir"`
	PostJobID         string `json:"postJobId,omitempty"`
	PostProcessQueued bool   `json:"postProcessQueued,omitempty"`
	PostProcessNote   string `json:"postProcessNote,omitempty"`
}

var quickSaveSubtitleExts = map[string]bool{
	".srt": true, ".ass": true, ".ssa": true, ".vtt": true, ".sub": true,
}

func (s *Server) execStorageShareQuickSave(ctx context.Context, req shareQuickSaveReq) (shareQuickSaveResult, error) {
	sid := strings.TrimSpace(req.StorageID)
	rawURL := strings.TrimSpace(req.URL)
	if sid == "" || rawURL == "" {
		return shareQuickSaveResult{}, fmt.Errorf("storageId 和 url 不能为空")
	}
	if hasDotDotSegment(req.DstDirRel) {
		return shareQuickSaveResult{}, fmt.Errorf("目标目录不能包含非法穿越段（..）")
	}
	autoArchive := isRelayCloudDstDir(req.DstDirRel)
	baseDst := resolveManualCloudDstDir(req.DstDirRel)
	saveDst := baseDst
	preScoped := false
	if autoArchive {
		saveDst = allocateCloudRelayWorkspace(req.Title, "share")
		preScoped = true
	} else if folder := deriveOrganizeFolderName(req.Title, ""); folder != "" && !strings.EqualFold(path.Base(baseDst), folder) {
		saveDst = normalizeVirtualDir(path.Join(baseDst, folder))
		preScoped = true
	}
	st, err := s.DB.GetStorage(sid, false)
	if err != nil {
		return shareQuickSaveResult{}, fmt.Errorf("目标存储不存在：%s", sid)
	}
	if strings.EqualFold(st.DriverType, "local") {
		return shareQuickSaveResult{}, fmt.Errorf("一键转存仅支持云盘存储，不支持本地存储")
	}
	drv, err := s.openDriverByID(sid)
	if err != nil {
		return shareQuickSaveResult{}, err
	}
	sd, ok := drv.(storage.ShareDriver)
	if !ok {
		return shareQuickSaveResult{}, storage.ErrNotSupported
	}
	if !storage.CapabilitiesOf(drv).CanShare {
		return shareQuickSaveResult{}, storage.ErrShareChannelNotConfigured
	}
	ref, err := sd.ParseShareURL(rawURL, req.PassCode)
	if err != nil {
		return shareQuickSaveResult{}, err
	}
	// Use MaxDepth: 0 so providers return strictly direct children of the current level,
	// preventing parent-folder + nested-file duplicate SaveShare submissions.
	listRes, err := sd.ListShare(ctx, ref, storage.ShareListOptions{MaxDepth: 0, MaxItems: 500})
	if err != nil {
		return shareQuickSaveResult{}, err
	}
	pickTopLevel := func(entries []storage.ShareEntry, expectedParentID string) (dirs, media, fallback []storage.ShareEntry) {
		seen := make(map[string]bool, len(entries))
		for _, f := range entries {
			fid := strings.TrimSpace(f.FileID)
			if fid == "" || seen[fid] || sub.IsJunkMediaName(f.Name) {
				continue
			}
			if !isDirectShareChild(f, expectedParentID) {
				continue
			}
			seen[fid] = true
			if f.IsDir {
				dirs = append(dirs, f)
				continue
			}
			fallback = append(fallback, f)
			ext := strings.ToLower(path.Ext(strings.TrimSpace(f.Name)))
			if sub.IsVideoFileName(f.Name) || quickSaveSubtitleExts[ext] {
				media = append(media, f)
			}
		}
		return
	}
	topDirs, topMedia, topFallback := pickTopLevel(listRes.Entries, "")
	var picked []string
	// If share root wraps everything inside a single folder, unwrap one level to avoid double nesting.
	if len(topDirs) == 1 && len(topMedia) == 0 && len(topFallback) == 0 {
		if innerRes, ierr := sd.ListShare(ctx, ref, storage.ShareListOptions{ParentID: topDirs[0].FileID, MaxDepth: 0, MaxItems: 500}); ierr == nil {
			inDirs, inMedia, inFallback := pickTopLevel(innerRes.Entries, topDirs[0].FileID)
			if len(inDirs) > 0 || len(inMedia) > 0 {
				for _, d := range inDirs {
					picked = append(picked, d.FileID)
				}
				for _, m := range inMedia {
					picked = append(picked, m.FileID)
				}
			} else if len(inFallback) > 0 {
				for _, f := range inFallback {
					picked = append(picked, f.FileID)
				}
			}
		}
		if len(picked) == 0 {
			picked = append(picked, topDirs[0].FileID)
		}
	} else if len(topDirs) > 0 || len(topMedia) > 0 {
		for _, d := range topDirs {
			picked = append(picked, d.FileID)
		}
		for _, m := range topMedia {
			picked = append(picked, m.FileID)
		}
	} else {
		// Fallback recursive scan for deeply nested or unconventional shares.
		deepRes, derr := sd.ListShare(ctx, ref, storage.ShareListOptions{MaxDepth: 5, MaxItems: 500})
		if derr == nil {
			var dMedia, dFallback []storage.ShareEntry
			for _, f := range deepRes.Entries {
				if f.IsDir || strings.TrimSpace(f.FileID) == "" || sub.IsJunkMediaName(f.Name) {
					continue
				}
				dFallback = append(dFallback, f)
				ext := strings.ToLower(path.Ext(strings.TrimSpace(f.Name)))
				if sub.IsVideoFileName(f.Name) || quickSaveSubtitleExts[ext] {
					dMedia = append(dMedia, f)
				}
			}
			if len(dMedia) > 0 {
				for _, m := range dMedia {
					picked = append(picked, m.FileID)
				}
			} else {
				for _, f := range dFallback {
					picked = append(picked, f.FileID)
				}
			}
		} else {
			for _, f := range topFallback {
				picked = append(picked, f.FileID)
			}
		}
	}
	if len(picked) > 200 {
		picked = picked[:200]
	}
	if len(picked) == 0 {
		return shareQuickSaveResult{}, fmt.Errorf("该分享链接中未找到可转存的有效文件")
	}
	if storage.CapabilitiesOf(drv).CanWrite {
		_ = drv.Mkdir(ctx, saveDst)
	}
	preSnap := s.snapshotDirChildNames(ctx, drv, saveDst)
	saveRes, err := sd.SaveShare(ctx, ref, picked, saveDst)
	if err != nil {
		return shareQuickSaveResult{}, err
	}
	s.invalidateFSListCache(sid)
	savedCount := saveRes.SavedCount
	if savedCount <= 0 {
		savedCount = len(picked)
	}
	autoOrg := true
	if req.AutoOrganize != nil {
		autoOrg = *req.AutoOrganize
	}
	autoScrape := true
	if req.AutoScrape != nil {
		autoScrape = *req.AutoScrape
	}
	out := shareQuickSaveResult{
		SavedCount: savedCount,
		TotalFound: len(listRes.Entries),
		DstDir:     saveDst,
	}
	if autoOrg || autoScrape {
		out.PostJobID = s.startTrackedSharePostProcess(CloudLandingRequest{
			StorageID:    sid,
			TargetDir:    saveDst,
			TitleHint:    strings.TrimSpace(req.Title),
			PreSnapshot:  preSnap,
			PreScopedDir: preScoped,
			AutoArchive:  autoArchive,
			Origin:       "manual_share",
			SourceKind:   "share_save",
			AutoOrganize: autoOrg,
			AutoScrape:   autoScrape,
		}, savedCount)
		out.PostProcessQueued = true
		out.PostProcessNote = "已联动后台整理与刮削"
	}
	return out, nil
}

type offlineAddReq struct {
	StorageID    string `json:"storageId"`
	URL          string `json:"url"`
	DstDirRel    string `json:"dstDirRel"`
	NewName      string `json:"newName"`
	FileIndexes  []int  `json:"fileIndexes"`
	Title        string `json:"title,omitempty"`
	AutoOrganize *bool  `json:"autoOrganize,omitempty"`
	AutoScrape   *bool  `json:"autoScrape,omitempty"`
}

type offlineAddResult struct {
	storage.OfflineTask
	DstDir          string `json:"dstDir,omitempty"`
	PostJobID       string `json:"postJobId,omitempty"`
	AutoPostProcess bool   `json:"autoPostProcess,omitempty"`
	PostProcessNote string `json:"postProcessNote,omitempty"`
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

func (s *Server) execStorageOfflineAdd(ctx context.Context, req offlineAddReq) (offlineAddResult, error) {
	if strings.TrimSpace(req.StorageID) == "" || strings.TrimSpace(req.URL) == "" {
		return offlineAddResult{}, fmt.Errorf("storageId 和 url 不能为空")
	}
	if !isAllowedOfflineURL(req.URL) {
		return offlineAddResult{}, fmt.Errorf("不支持的离线任务链接协议（仅支持 magnet/http/https/ed2k/ftp 或 40 位 InfoHash）")
	}
	if hasDotDotSegment(req.DstDirRel) {
		return offlineAddResult{}, fmt.Errorf("目标目录不能包含非法穿越段（..）")
	}
	autoArchive := isRelayCloudDstDir(req.DstDirRel)
	dst := resolveManualCloudDstDir(req.DstDirRel)
	if autoArchive {
		titleHint := strings.TrimSpace(req.Title)
		if titleHint == "" {
			titleHint = strings.TrimSpace(req.NewName)
		}
		dst = allocateCloudRelayWorkspace(titleHint, "off")
	}
	if strings.TrimSpace(req.NewName) != "" {
		if err := storage.ValidateSafeFilename(req.NewName); err != nil {
			return offlineAddResult{}, err
		}
	}
	if len(req.FileIndexes) > 500 {
		return offlineAddResult{}, fmt.Errorf("单次离线任务最多选择 500 个子文件（当前 %d 个）", len(req.FileIndexes))
	}
	for _, idx := range req.FileIndexes {
		if idx < 0 {
			return offlineAddResult{}, fmt.Errorf("离线子文件索引不能为负数：%d", idx)
		}
	}
	drv, err := s.openDriverByID(req.StorageID)
	if err != nil {
		return offlineAddResult{}, err
	}
	od, ok := drv.(storage.OfflineDriver)
	if !ok || !storage.CapabilitiesOf(drv).CanOffline {
		return offlineAddResult{}, storage.ErrNotSupported
	}
	if storage.CapabilitiesOf(drv).CanWrite {
		_ = drv.Mkdir(ctx, dst)
	}
	preSnap := s.snapshotDirChildNames(ctx, drv, dst)
	task, err := od.CreateOfflineTask(ctx, storage.OfflineCreateRequest{
		URL:         req.URL,
		DstDirRel:   dst,
		NewName:     req.NewName,
		FileIndexes: req.FileIndexes,
	})
	if err != nil {
		return offlineAddResult{}, err
	}
	s.invalidateFSListCache(req.StorageID)
	out := offlineAddResult{OfflineTask: task, DstDir: dst}
	autoOrg := true
	if req.AutoOrganize != nil {
		autoOrg = *req.AutoOrganize
	}
	autoScrape := true
	if req.AutoScrape != nil {
		autoScrape = *req.AutoScrape
	}
	if (autoOrg || autoScrape) && strings.TrimSpace(task.TaskID) != "" && s.DB != nil {
		titleHint := strings.TrimSpace(req.Title)
		if titleHint == "" {
			titleHint = strings.TrimSpace(req.NewName)
		}
		if titleHint == "" {
			titleHint = strings.TrimSpace(task.Name)
		}
		if postJob, perr := s.DB.CreateCloudOfflinePostJob(store.CloudOfflinePostJob{
			StorageID:    req.StorageID,
			RemoteTaskID: task.TaskID,
			Title:        titleHint,
			SourceURL:    store.SanitizeURLSecrets(req.URL),
			TargetDir:    dst,
			PreFiles:     preSnap,
			AutoOrganize: autoOrg,
			AutoScrape:   autoScrape,
			Status:       "pending",
			Progress:     5,
		}); perr == nil {
			s.initCloudPostTracker(buildCloudPostProgressFromDB(postJob, s.storageNameByID(req.StorageID)))
			out.PostJobID = postJob.ID
			out.AutoPostProcess = true
			out.PostProcessNote = "下载完成后将自动在网盘整理与刮削"
		}
	}
	return out, nil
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
			CheckNow     bool `json:"checkNow"`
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
		var saved store.Subscription
		doSave := func() error {
			if in.ID != "" {
				if prev, err := s.DB.GetSubscription(in.ID); err == nil {
					cp := prev
					prevPtr = &cp
				}
			}
			sanitizeCreateSubscriptionRuntime(&in.Subscription, prevPtr)
			var serr error
			saved, serr = s.DB.SaveSubscription(in.Subscription)
			return serr
		}
		var saveErr error
		if in.ID != "" && s.SubEngine != nil {
			saveErr = s.SubEngine.WithSubLock(in.ID, doSave)
		} else {
			saveErr = doSave()
		}
		if saveErr != nil {
			writeResult(w, nil, saveErr)
			return
		}
		if in.SyncSchedule || in.CheckNow {
			syncCtx, syncCancel := context.WithTimeout(r.Context(), 3*time.Second)
			_, syncErr := sub.SyncSubscriptionSchedule(syncCtx, s.DB, saved)
			syncCancel()
			if refreshed, rerr := s.DB.GetSubscription(saved.ID); rerr == nil {
				saved = refreshed
			}
			if syncErr != nil && r.Context().Err() == nil && s.SubEngine != nil {
				s.SubEngine.ScheduleAsyncSync(saved, func(updated store.Subscription) {
					s.Broadcast("subscription", updated)
				})
			}
		}
		var checkSummary any
		var checkErrStr string
		if in.CheckNow && s.SubEngine != nil {
			sum, cerr := s.SubEngine.CheckOne(r.Context(), saved.ID, "create")
			if cerr != nil {
				checkErrStr = store.SanitizeURLSecrets(cerr.Error())
			} else {
				checkSummary = sum
			}
			if refreshed, rerr := s.DB.GetSubscription(saved.ID); rerr == nil {
				saved = refreshed
			}
		}
		s.Broadcast("subscription", saved)
		aid, _ := s.DB.RecordAuditAndUndo("我", "human", "连载订阅", "创建了订阅「"+saved.Title+"」", "sub.create", map[string]any{
			"id":   saved.ID,
			"prev": prevPtr,
		})
		resp := map[string]any{"subscription": saved, "id": saved.ID, "auditId": aid}
		if checkSummary != nil {
			resp["checkSummary"] = checkSummary
		}
		if checkErrStr != "" {
			resp["checkError"] = checkErrStr
		}
		writeJSON(w, 200, resp)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleSubscriptionIngestTG(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	now := time.Now()
	clientIP := resolveLoginClientIP(r)
	if s.isWebhookAuthRateLimited(clientIP, now) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "尝试过于频繁，请稍后再试"})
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
	gotSum := sha256.Sum256([]byte(provided))
	wantSum := sha256.Sum256([]byte(secret))
	if subtle.ConstantTimeCompare(gotSum[:], wantSum[:]) != 1 {
		s.recordWebhookAuthFail(clientIP, now)
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "TG 推送密钥无效"})
		return
	}
	s.clearWebhookAuthFail(clientIP)
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(15 * time.Second))
	var in struct {
		ChatRef string `json:"chatRef"`
		MsgID   string `json:"msgId"`
		Text    string `json:"text"`
	}
	readErr := readJSON(r, &in)
	_ = rc.SetReadDeadline(time.Time{})
	if readErr != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求体 JSON 无效"})
		return
	}
	if len(in.Text) > 64*1024 {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "消息正文超过 64KB 上限"})
		return
	}
	if s.SubEngine == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "订阅引擎尚未就绪"})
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
		if !requireMethod(w, r, http.MethodGet) {
			return
		}
		res, err := s.listOfflineJobsFiltered(r.URL.Query().Get("subscriptionId"), 100)
		writeResult(w, res, err)
		return
	}

	// POST /api/v2/subscriptions/search
	if len(parts) == 1 && parts[0] == "search" {
		if !requireMethod(w, r, http.MethodPost) {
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
		var in struct {
			Note string `json:"note"`
		}
		if err := readJSONOptional(r, &in); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求参数 JSON 格式无效"})
			return
		}
		if s.SubEngine == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "订阅引擎尚未就绪"})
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
		if !requireMethod(w, r, http.MethodPost) {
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
			if !decodeJSON(w, r, &rawMap) {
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
			if !requireMethod(w, r, http.MethodPost) {
				return
			}
			res, err := s.setSubscriptionStatus("我", "human", id, "paused")
			writeResult(w, res, err)
		case "resume":
			if !requireMethod(w, r, http.MethodPost) {
				return
			}
			res, err := s.setSubscriptionStatus("我", "human", id, "airing")
			writeResult(w, res, err)
		case "episodes":
			if !requireMethod(w, r, http.MethodGet) {
				return
			}
			res, err := s.DB.ListSubscriptionEpisodes(id)
			writeResult(w, res, err)
		case "refresh-schedule":
			if !requireMethod(w, r, http.MethodPost) {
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
				if !decodeJSON(w, r, &in) {
					return
				}
				in.SubscriptionID = id
				res, err := s.bindSubscriptionSource("我", "human", in)
				writeResult(w, res, err)
			default:
				w.WriteHeader(http.StatusMethodNotAllowed)
			}
		case "check":
			if !requireMethod(w, r, http.MethodPost) {
				return
			}
			if s.SubEngine == nil {
				writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "订阅引擎尚未就绪"})
				return
			}
			res, err := s.SubEngine.CheckOne(r.Context(), id, "manual")
			writeResult(w, res, err)
		case "candidates":
			if !requireMethod(w, r, http.MethodGet) {
				return
			}
			res, err := s.DB.ListSubscriptionCandidates(id, r.URL.Query().Get("status"))
			writeResult(w, res, err)
		case "search":
			if !requireMethod(w, r, http.MethodPost) {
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
			if !requireMethod(w, r, http.MethodGet) {
				return
			}
			res, err := s.listOfflineJobsFiltered(id, 100)
			writeResult(w, res, err)
		case "reset":
			if !requireMethod(w, r, http.MethodPost) {
				return
			}
			res, err := s.resetSubscription(id, "我", "human")
			writeResult(w, res, err)
		case "complete":
			if !requireMethod(w, r, http.MethodPost) {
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
		var in struct {
			Note string `json:"note"`
		}
		if err := readJSONOptional(r, &in); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求参数 JSON 格式无效"})
			return
		}
		if s.SubEngine == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "订阅引擎尚未就绪"})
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
		if !decodeJSON(w, r, &in) {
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

func (s *Server) listTGChannelPresets() []sub.PresetTGChannel {
	presets := sub.DefaultPresetTGChannels()
	existing, _ := s.DB.ListTGSourceChannels(false)
	have := make(map[string]bool, len(existing))
	for _, ch := range existing {
		have[strings.ToLower(sub.NormalizeTGChannelSlug(ch.ChatRef))] = true
	}
	for i := range presets {
		presets[i].Added = have[strings.ToLower(sub.NormalizeTGChannelSlug(presets[i].ChatRef))]
	}
	return presets
}

func (s *Server) importTGChannelPresets(actor, actorKind string, chatRefs []string) (map[string]any, error) {
	want := make(map[string]bool, len(chatRefs))
	for _, r := range chatRefs {
		if slug := strings.ToLower(sub.NormalizeTGChannelSlug(r)); slug != "" {
			want[slug] = true
		}
	}
	existing, err := s.DB.ListTGSourceChannels(false)
	if err != nil {
		return nil, err
	}
	have := make(map[string]bool, len(existing))
	for _, ch := range existing {
		have[strings.ToLower(sub.NormalizeTGChannelSlug(ch.ChatRef))] = true
	}
	imported := 0
	skipped := 0
	for _, p := range sub.DefaultPresetTGChannels() {
		slug := strings.ToLower(sub.NormalizeTGChannelSlug(p.ChatRef))
		if len(want) > 0 && !want[slug] {
			continue
		}
		if have[slug] {
			skipped++
			continue
		}
		if _, err := s.DB.UpsertTGSourceChannel(store.TGSourceChannel{
			ChatRef:   p.ChatRef,
			Title:     p.Title,
			DriveTags: p.DriveTags,
			Priority:  p.Priority,
			Enabled:   true,
		}); err != nil {
			return nil, err
		}
		have[slug] = true
		imported++
	}
	if imported > 0 {
		if s.SubEngine != nil {
			s.SubEngine.ResetProviderStates()
		}
		_, _ = s.DB.RecordAuditAndUndo(actor, actorKind, "TG 频道池", fmt.Sprintf("导入了 %d 个推荐公开频道（跳过 %d 个已存在）", imported, skipped), "tg.channels.import_presets", nil)
	}
	return map[string]any{"imported": imported, "skipped": skipped}, nil
}

func (s *Server) handleTGChannelPresets(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	writeJSON(w, 200, s.listTGChannelPresets())
}

func (s *Server) handleTGChannelImportPresets(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var in struct {
		ChatRefs []string `json:"chatRefs"`
	}
	if err := readJSONOptional(r, &in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求参数 JSON 格式无效"})
		return
	}
	res, err := s.importTGChannelPresets("我", "human", in.ChatRefs)
	writeResult(w, res, err)
}

func (s *Server) handleTGPollNow(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	if s.SubEngine == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "订阅引擎尚未就绪"})
		return
	}
	polled, newPosts, err := s.SubEngine.PollTGPublicChannelsWithStats(r.Context())
	if err != nil {
		writeResult(w, nil, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "polled": polled, "newPosts": newPosts})
}

func (s *Server) handleTGHealth(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	writeJSON(w, 200, s.discoveryHealth(r.Context()))
}

func (s *Server) handleStorageShareList(w http.ResponseWriter, r *http.Request, storageID string) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req shareListReq
	if !decodeJSON(w, r, &req) {
		return
	}
	req.StorageID = storageID
	res, err := s.execStorageShareList(r.Context(), req)
	writeResult(w, res, err)
}

func (s *Server) handleStorageShareSave(w http.ResponseWriter, r *http.Request, storageID string) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req shareSaveReq
	if !decodeJSON(w, r, &req) {
		return
	}
	req.StorageID = storageID
	res, err := s.execStorageShareSave(r.Context(), req)
	if err == nil {
		_, _ = s.DB.RecordAuditAndUndo("我", "human", "云盘转存", fmt.Sprintf("定向转存了 %d 个分享文件至「%s」", res.SavedCount, res.DstDir), "storage.share_save", nil)
	}
	writeResult(w, res, err)
}

func (s *Server) handleStorageShareQuickSave(w http.ResponseWriter, r *http.Request, storageID string) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req shareQuickSaveReq
	if !decodeJSON(w, r, &req) {
		return
	}
	req.StorageID = storageID
	res, err := s.execStorageShareQuickSave(r.Context(), req)
	if err == nil {
		_, _ = s.DB.RecordAuditAndUndo("我", "human", "云盘转存", fmt.Sprintf("一键转存了 %d 个分享文件至「%s」", res.SavedCount, res.DstDir), "storage.share_quick_save", nil)
	}
	writeResult(w, res, err)
}

func (s *Server) handleStorageOfflineAdd(w http.ResponseWriter, r *http.Request, storageID string) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req offlineAddReq
	if !decodeJSON(w, r, &req) {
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
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	pageSize, _ := strconv.Atoi(r.URL.Query().Get("pageSize"))
	res, err := s.execStorageOfflineTasks(r.Context(), storageID, page, pageSize)
	writeResult(w, res, err)
}
