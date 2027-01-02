package api

import (
	"container/list"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/XziXmn/CloudGather/v2/internal/bus"
	"github.com/XziXmn/CloudGather/v2/internal/engine"
	"github.com/XziXmn/CloudGather/v2/internal/store"
	"github.com/XziXmn/CloudGather/v2/internal/sub"
)

func (s *Server) applyDefaultSubscribeConfig(target *store.Subscription, raw json.RawMessage) {
	if target == nil {
		return
	}
	cfgs, err := s.DB.GetDefaultSubscribeConfigs()
	if err != nil || len(cfgs) == 0 {
		return
	}
	mt := strings.ToLower(strings.TrimSpace(target.MediaType))
	if mt == "" {
		mt = "tv"
	}
	def, ok := cfgs[mt]
	if !ok {
		return
	}
	present := map[string]bool{}
	if len(raw) > 0 {
		var m map[string]json.RawMessage
		if json.Unmarshal(raw, &m) == nil {
			for k := range m {
				present[strings.ToLower(k)] = true
			}
		}
	}
	if !present["primarystorageid"] && target.PrimaryStorageID == "" {
		target.PrimaryStorageID = def.PrimaryStorageID
	}
	if !present["primarydstpath"] && target.PrimaryDstPath == "" {
		target.PrimaryDstPath = def.PrimaryDstPath
	}
	if !present["secondarystorageid"] && target.SecondaryStorageID == "" {
		target.SecondaryStorageID = def.SecondaryStorageID
	}
	if !present["secondarydstpath"] && target.SecondaryDstPath == "" {
		target.SecondaryDstPath = def.SecondaryDstPath
	}
	if !present["routingpolicy"] && target.RoutingPolicy == "" && def.RoutingPolicy != "" {
		target.RoutingPolicy = def.RoutingPolicy
	}
	if !present["linkedpipelineid"] && target.LinkedPipelineID == "" {
		target.LinkedPipelineID = def.LinkedPipelineID
	}
	if !present["automode"] && target.AutoMode == "" && def.AutoMode != "" {
		target.AutoMode = def.AutoMode
	}
	if !present["zhonly"] {
		target.ZhOnly = def.ZhOnly
	}
	if !present["minquality"] && target.MinQuality == "" && def.MinQuality != "" {
		target.MinQuality = def.MinQuality
	}
	if !present["minseeds"] && target.MinSeeds == 0 && def.MinSeeds > 0 {
		target.MinSeeds = def.MinSeeds
	}
	if !present["quality"] && target.Quality == "" {
		target.Quality = def.Quality
	}
	if !present["resolution"] && target.Resolution == "" {
		target.Resolution = def.Resolution
	}
	if !present["effect"] && target.Effect == "" {
		target.Effect = def.Effect
	}
	if !present["includeregex"] && target.IncludeRegex == "" {
		target.IncludeRegex = def.IncludeRegex
	}
	if !present["excluderegex"] && target.ExcludeRegex == "" {
		target.ExcludeRegex = def.ExcludeRegex
	}
	if !present["filtergroupids"] && len(target.FilterGroupIDs) == 0 && len(def.FilterGroupIDs) > 0 {
		target.FilterGroupIDs = append([]string(nil), def.FilterGroupIDs...)
	}
	if !present["customwords"] && target.CustomWords == "" {
		target.CustomWords = def.CustomWords
	}
	if !present["sourcesites"] && len(target.SourceSites) == 0 && len(def.SourceSites) > 0 {
		target.SourceSites = append([]string(nil), def.SourceSites...)
	}
	if !present["searchintervalhours"] && target.SearchIntervalHours == 0 && def.SearchIntervalHours > 0 {
		target.SearchIntervalHours = def.SearchIntervalHours
	}
	if !present["allowupgrade"] {
		target.AllowUpgrade = def.AllowUpgrade
	}
	if !present["bestversionfull"] {
		target.BestVersionFull = def.BestVersionFull
	}
}

func (s *Server) registerSubscriptionMPBusOps() {
	s.Bus.Register(bus.Operation{
		ID: "sub.reset", Domain: "subscription", Summary: "重置指定订阅的分集落盘进度与洗版优先级（保留规则与老源）", Perm: bus.PermRun,
		InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			return s.resetSubscription(in.ID, p.Name, p.Kind)
		},
	})

	s.Bus.Register(bus.Operation{
		ID: "sub.complete", Domain: "subscription", Summary: "手动完成或归档订阅到历史快照表（archiveRemove=true 需 config 权限）", Perm: bus.PermRun,
		InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"string"},"archiveRemove":{"type":"boolean"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				ID            string `json:"id"`
				ArchiveRemove bool   `json:"archiveRemove"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			if in.ArchiveRemove && !p.HasPerm(bus.PermConfig) {
				return nil, errors.New("permission denied: archiveRemove requires config permission")
			}
			return s.completeSubscription(in.ID, in.ArchiveRemove, p.Name, p.Kind)
		},
	})

	s.Bus.Register(bus.Operation{
		ID: "sub.batch", Domain: "subscription", Summary: "批量启用、暂停、检查或删除订阅", Perm: bus.PermRun,
		InputSchema: json.RawMessage(`{"type":"object","required":["ids","action"],"properties":{"ids":{"type":"array","items":{"type":"string"}},"action":{"type":"string","enum":["pause","resume","delete","check"]}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				IDs    []string `json:"ids"`
				Action string   `json:"action"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			switch strings.ToLower(strings.TrimSpace(in.Action)) {
			case "check", "pause", "resume":
				if !p.HasPerm(bus.PermRun) {
					return nil, errors.New("permission denied: sub.batch action requires run permission")
				}
			case "delete":
				if !p.HasPerm(bus.PermConfig) {
					return nil, errors.New("permission denied: sub.batch delete requires config permission")
				}
			default:
				if !p.HasPerm(bus.PermConfig) {
					return nil, errors.New("permission denied: sub.batch requires config permission")
				}
			}
			return s.batchSubscriptions(ctx, p.Name, p.Kind, in.IDs, in.Action)
		},
	})

	s.Bus.Register(bus.Operation{
		ID: "sub.history.list", Domain: "subscription", Summary: "查询已完结/已归档的订阅历史快照", Perm: bus.PermRead,
		InputSchema: json.RawMessage(`{"type":"object","properties":{"mediaType":{"type":"string"},"q":{"type":"string"},"limit":{"type":"integer"},"offset":{"type":"integer"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				MediaType string `json:"mediaType"`
				Q         string `json:"q"`
				Limit     int    `json:"limit"`
				Offset    int    `json:"offset"`
			}
			_ = json.Unmarshal(raw, &in)
			return s.DB.ListSubscriptionHistory(in.MediaType, in.Q, in.Limit, in.Offset)
		},
	})

	s.Bus.Register(bus.Operation{
		ID: "sub.history.delete", Domain: "subscription", Summary: "删除一条订阅历史记录", Perm: bus.PermConfig,
		InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			err := s.DB.DeleteSubscriptionHistory(in.ID)
			if errors.Is(err, sql.ErrNoRows) {
				return nil, fmt.Errorf("未找到该订阅历史记录")
			}
			if err != nil {
				return nil, err
			}
			_, _ = s.DB.RecordAuditAndUndo(p.Name, p.Kind, "订阅历史", "删除了历史快照「"+in.ID+"」", "sub.history.delete", nil)
			return map[string]any{"deleted": in.ID}, nil
		},
	})

	s.Bus.Register(bus.Operation{
		ID: "sub.history.resubscribe", Domain: "subscription", Summary: "根据历史快照一键重新创建订阅", Perm: bus.PermConfig,
		InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			return s.resubscribeFromHistory(ctx, p.Name, p.Kind, in.ID)
		},
	})

	s.Bus.Register(bus.Operation{
		ID: "sub.defaults.get", Domain: "subscription", Summary: "读取按媒体类型分类的默认订阅规则模板", Perm: bus.PermRead,
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			return s.DB.GetDefaultSubscribeConfigs()
		},
	})

	s.Bus.Register(bus.Operation{
		ID: "sub.defaults.save", Domain: "subscription", Summary: "保存按媒体类型分类的默认订阅规则模板", Perm: bus.PermConfig,
		InputSchema: json.RawMessage(`{"type":"object","additionalProperties":{"type":"object","properties":{"primaryStorageId":{"type":"string"},"primaryDstPath":{"type":"string"},"secondaryStorageId":{"type":"string"},"secondaryDstPath":{"type":"string"},"routingPolicy":{"type":"string","enum":["prefer_primary","match_source_drive","mirror_both"]},"linkedPipelineId":{"type":"string"},"autoMode":{"type":"string","enum":["auto","ask_first"]},"zhOnly":{"type":"boolean"},"minQuality":{"type":"string"},"minSeeds":{"type":"integer"},"quality":{"type":"string"},"resolution":{"type":"string"},"effect":{"type":"string"},"includeRegex":{"type":"string"},"excludeRegex":{"type":"string"},"filterGroupIds":{"type":"array","items":{"type":"string"}},"customWords":{"type":"string"},"sourceSites":{"type":"array","items":{"type":"string"}},"searchIntervalHours":{"type":"integer"},"allowUpgrade":{"type":"boolean"},"bestVersionFull":{"type":"boolean"}}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var cfgs map[string]store.DefaultSubscribeConfig
			if err := json.Unmarshal(raw, &cfgs); err != nil {
				return nil, err
			}
			merged, err := s.saveDefaultSubscribeConfigs(cfgs, p.Name, p.Kind)
			if err != nil {
				return nil, err
			}
			return merged, nil
		},
	})

	s.Bus.Register(bus.Operation{
		ID: "sub.rules.list", Domain: "subscription", Summary: "列出所有优先级过滤规则组（含内置规则词表）", Perm: bus.PermRead,
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			groups, err := s.DB.ListFilterRuleGroups()
			if err != nil {
				return nil, err
			}
			return map[string]any{"groups": groups, "builtins": sub.BuiltinRuleSpecs}, nil
		},
	})

	s.Bus.Register(bus.Operation{
		ID: "sub.rules.save", Domain: "subscription", Summary: "创建或更新优先级过滤规则组", Perm: bus.PermConfig,
		InputSchema: json.RawMessage(`{"type":"object","required":["name","ruleString"],"properties":{"id":{"type":"string"},"name":{"type":"string"},"mediaType":{"type":"string"},"category":{"type":"string"},"ruleString":{"type":"string"},"isDefaultSub":{"type":"boolean"},"isDefaultUpgrade":{"type":"boolean"},"sortOrder":{"type":"integer"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in store.FilterRuleGroup
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			if err := validateRuleGroupID(in.ID); err != nil {
				return nil, err
			}
			if err := sub.ValidateRuleString(in.RuleString); err != nil {
				return nil, err
			}
			saved, err := s.DB.SaveFilterRuleGroup(in)
			if err != nil {
				return nil, err
			}
			_, _ = s.DB.RecordAuditAndUndo(p.Name, p.Kind, "订阅规则组", "保存了规则组「"+saved.Name+"」", "sub.rules.save", nil)
			return saved, nil
		},
	})

	s.Bus.Register(bus.Operation{
		ID: "sub.rules.delete", Domain: "subscription", Summary: "删除指定优先级过滤规则组（支持一键撤销）", Perm: bus.PermConfig,
		InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			aid, err := s.deleteFilterRuleGroupWithUndo(in.ID, p.Name, p.Kind)
			if err != nil {
				return nil, err
			}
			return map[string]any{"deleted": in.ID, "auditId": aid}, nil
		},
	})
	s.Bus.RegisterRollback("sub.rules.delete", func(ctx context.Context, p bus.Principal, entry store.UndoEntry) error {
		var prev store.FilterRuleGroup
		if err := json.Unmarshal([]byte(entry.PayloadJSON), &prev); err != nil {
			return err
		}
		_, err := s.DB.SaveFilterRuleGroup(prev)
		return err
	})

	s.Bus.Register(bus.Operation{
		ID: "sub.rules.test", Domain: "subscription", Summary: "对样本标题试算优先级规则组（返回命中层与 0–100 分）", Perm: bus.PermRead,
		InputSchema: json.RawMessage(`{"type":"object","required":["title"],"properties":{"title":{"type":"string"},"ruleString":{"type":"string"},"groupIds":{"type":"array","items":{"type":"string"}},"origLang":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				Title      string   `json:"title"`
				RuleString string   `json:"ruleString"`
				GroupIDs   []string `json:"groupIds"`
				OrigLang   string   `json:"origLang"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			return s.testFilterRules(in.Title, in.RuleString, in.GroupIDs, in.OrigLang)
		},
	})

	s.Bus.Register(bus.Operation{
		ID: "sub.providers.list", Domain: "subscription", Summary: "列出已注册的资源发现站点及其健康与冷却状态", Perm: bus.PermRead,
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			if s.SubEngine == nil {
				return nil, fmt.Errorf("订阅引擎尚未就绪")
			}
			return s.SubEngine.ListProviders(ctx), nil
		},
	})

	s.Bus.Register(bus.Operation{
		ID: "sub.checkin_provider", Domain: "subscription", Summary: "对指定支持签到的资源站点执行一次每日签到（如 zy4k），幂等安全，当日已签到不会报错", Perm: bus.PermRun,
		InputSchema: json.RawMessage(`{"type":"object","required":["providerId"],"properties":{"providerId":{"type":"string","description":"资源站点标识，如 zy4k"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				ProviderID string `json:"providerId"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			if strings.TrimSpace(in.ProviderID) == "" {
				return nil, fmt.Errorf("providerId 不能为空")
			}
			if s.SubEngine == nil {
				return nil, fmt.Errorf("订阅引擎尚未就绪")
			}
			res, err := s.SubEngine.CheckinProvider(ctx, in.ProviderID)
			if err != nil {
				return nil, err
			}
			_, _ = s.DB.RecordAuditAndUndo(p.Name, p.Kind, "站点签到", fmt.Sprintf("执行了「%s」每日签到：%s", in.ProviderID, res.Message), "sub.checkin_provider", nil)
			return res, nil
		},
	})

	s.Bus.Register(bus.Operation{
		ID: "sub.tmdb.episode_groups", Domain: "subscription", Summary: "查询指定 TMDB 剧集的可选剧集组清单", Perm: bus.PermRead,
		InputSchema: json.RawMessage(`{"type":"object","required":["tmdbId"],"properties":{"tmdbId":{"type":"integer"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				TMDBID int `json:"tmdbId"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			if in.TMDBID <= 0 {
				return nil, fmt.Errorf("tmdbId 必须大于 0")
			}
			return s.fetchTMDBEpisodeGroups(ctx, in.TMDBID)
		},
	})
}

func validateRuleGroupID(id string) error {
	trimmed := strings.TrimSpace(id)
	if len(trimmed) > 128 {
		return fmt.Errorf("规则组 ID 长度不能超过 128 字符")
	}
	if strings.ContainsAny(trimmed, `/\`) {
		return fmt.Errorf("规则组 ID 不能包含斜杠")
	}
	return nil
}

func (s *Server) fetchTMDBEpisodeGroups(ctx context.Context, tmdbID int) ([]engine.TMDBEpisodeGroup, error) {
	sys, _ := s.DB.GetSystemSettings()
	plugins, _ := s.DB.ListPlugins()
	var scrapeCfg map[string]any
	for _, pl := range plugins {
		if pl.ID == "ext_scrape" {
			scrapeCfg = pl.Config
			break
		}
	}
	opts := engine.BuildMetaRuntimeOptionsWithPlugins(sys, scrapeCfg, plugins)
	if opts.MetaSourcesApplied && !opts.TMDBEnabled {
		return nil, fmt.Errorf("TMDB 元数据源已停用")
	}
	mCtx := engine.WithMetaRuntimeOptions(ctx, opts)
	tmdbProxy := engine.MetaSourceProxy(mCtx, "tmdb", sys.ProxyURL)
	return engine.FetchTMDBEpisodeGroups(mCtx, s.DB, sys.TmdbAPIKey, sys.TmdbLang, tmdbProxy, tmdbID)
}

func (s *Server) resetSubscription(id, actor, actorKind string) (store.Subscription, error) {
	var err error
	if s.SubEngine != nil {
		err = s.SubEngine.ResetSubscription(id)
	} else {
		err = s.DB.ResetSubscriptionProgress(id)
	}
	if err != nil {
		return store.Subscription{}, err
	}
	saved, err := s.DB.GetSubscription(id)
	if err != nil {
		return store.Subscription{}, err
	}
	s.Broadcast("subscription", saved)
	_, _ = s.DB.RecordAuditAndUndo(actor, actorKind, "连载订阅", "重置了订阅进度「"+saved.Title+"」", "sub.reset", nil)
	return saved, nil
}

func (s *Server) completeSubscription(id string, removeActive bool, actor, actorKind string) (map[string]any, error) {
	if s.SubEngine == nil {
		return nil, fmt.Errorf("订阅引擎尚未就绪")
	}
	hist, err := s.SubEngine.CompleteSubscription(id, "manual", removeActive)
	if err != nil {
		return nil, err
	}
	if removeActive {
		if s.SubEngine != nil {
			s.SubEngine.ReleaseSubLock(id)
		}
		s.Broadcast("subscription", map[string]any{"id": id, "deleted": true})
	} else if cur, gerr := s.DB.GetSubscription(id); gerr == nil {
		s.Broadcast("subscription", cur)
	}
	_, _ = s.DB.RecordAuditAndUndo(actor, actorKind, "连载订阅", "归档了订阅「"+hist.Title+"」", "sub.complete", nil)
	return map[string]any{"history": hist, "removed": removeActive}, nil
}

var reCustomMediaTypeKey = regexp.MustCompile(`^custom_[a-z0-9][a-z0-9_-]{0,39}$`)

const maxCustomMediaTypes = 20

func isBuiltinMediaType(mt string) bool {
	switch mt {
	case "tv", "movie", "anime", "variety", "adult", "other":
		return true
	default:
		return false
	}
}

func isValidMediaTypeKey(mt string) bool {
	return isBuiltinMediaType(mt) || reCustomMediaTypeKey.MatchString(mt)
}

func (s *Server) saveDefaultSubscribeConfigs(cfgs map[string]store.DefaultSubscribeConfig, actor, actorKind string) (map[string]store.DefaultSubscribeConfig, error) {
	return s.saveDefaultSubscribeConfigsWithMode(cfgs, false, actor, actorKind)
}

func (s *Server) saveDefaultSubscribeConfigsWithMode(cfgs map[string]store.DefaultSubscribeConfig, replaceCustom bool, actor, actorKind string) (map[string]store.DefaultSubscribeConfig, error) {
	normalized := make(map[string]store.DefaultSubscribeConfig, len(cfgs))
	for rawMT, def := range cfgs {
		mt := strings.ToLower(strings.TrimSpace(rawMT))
		if !isValidMediaTypeKey(mt) {
			return nil, fmt.Errorf("默认模板媒体类型无效：%s（支持 tv/anime/variety/movie/adult/other 或 custom_* 自定义分类）", rawMT)
		}
		if !isBuiltinMediaType(mt) {
			def.Label = strings.TrimSpace(def.Label)
			if def.Label == "" {
				return nil, fmt.Errorf("自定义分类「%s」必须填写分类名称", mt)
			}
			if utf8.RuneCountInString(def.Label) > 24 {
				return nil, fmt.Errorf("自定义分类「%s」名称不能超过 24 个字符", def.Label)
			}
		} else {
			def.Label = ""
		}
		if hasDotDotSegment(def.PrimaryDstPath) || hasDotDotSegment(def.SecondaryDstPath) {
			return nil, fmt.Errorf("默认模板「%s」目标目录包含非法路径穿越段（..）", mt)
		}
		if def.SearchIntervalHours < 0 || def.SearchIntervalHours > 8760 {
			return nil, fmt.Errorf("默认模板「%s」检查周期须为 0 或 1–8760 小时", mt)
		}
		for _, rx := range []struct{ label, pat string }{
			{"质量正则", def.Quality},
			{"分辨率正则", def.Resolution},
			{"特效正则", def.Effect},
		} {
			if p := strings.TrimSpace(rx.pat); p != "" {
				if _, err := regexp.Compile("(?i)" + p); err != nil {
					return nil, fmt.Errorf("默认模板「%s」%s语法无效：%v", mt, rx.label, err)
				}
			}
		}
		if err := sub.ValidateHardFilters(def.IncludeRegex, def.ExcludeRegex); err != nil {
			return nil, fmt.Errorf("默认模板「%s」%w", mt, err)
		}
		if sid := strings.TrimSpace(def.PrimaryStorageID); sid != "" {
			st, err := s.DB.GetStorage(sid, false)
			if err != nil {
				return nil, fmt.Errorf("默认模板「%s」主目标存储不存在：%s", mt, sid)
			}
			if strings.EqualFold(st.DriverType, "local") {
				return nil, fmt.Errorf("默认模板「%s」主目标仅支持云盘存储，不支持本地存储", mt)
			}
		}
		if sid := strings.TrimSpace(def.SecondaryStorageID); sid != "" {
			st, err := s.DB.GetStorage(sid, false)
			if err != nil {
				return nil, fmt.Errorf("默认模板「%s」备用目标存储不存在：%s", mt, sid)
			}
			if strings.EqualFold(st.DriverType, "local") {
				return nil, fmt.Errorf("默认模板「%s」备选目标仅支持云盘存储，不支持本地存储", mt)
			}
		}
		normalized[mt] = def
	}
	s.settingsMu.Lock()
	cur, gerr := s.DB.GetDefaultSubscribeConfigs()
	if gerr != nil {
		s.settingsMu.Unlock()
		return nil, gerr
	}
	merged := make(map[string]store.DefaultSubscribeConfig, len(cur)+len(normalized))
	for k, v := range cur {
		if replaceCustom && !isBuiltinMediaType(k) {
			if _, keep := normalized[k]; !keep {
				continue
			}
		}
		merged[k] = v
	}
	for k, v := range normalized {
		merged[k] = v
	}
	customCount := 0
	for k := range merged {
		if !isBuiltinMediaType(k) {
			customCount++
		}
	}
	if customCount > maxCustomMediaTypes {
		s.settingsMu.Unlock()
		return nil, fmt.Errorf("自定义分类模板最多支持 %d 个（当前 %d 个）", maxCustomMediaTypes, customCount)
	}
	err := s.DB.SaveDefaultSubscribeConfigs(merged)
	s.settingsMu.Unlock()
	if err != nil {
		return nil, err
	}
	_, _ = s.DB.RecordAuditAndUndo(actor, actorKind, "订阅默认模板", "更新了按媒体类型分类的默认订阅规则模板", "sub.defaults.save", nil)
	return merged, nil
}

func (s *Server) deleteFilterRuleGroupWithUndo(id, actor, actorKind string) (string, error) {
	all, err := s.DB.ListFilterRuleGroups()
	if err != nil {
		return "", err
	}
	var prev *store.FilterRuleGroup
	for _, g := range all {
		if g.ID == id {
			cp := g
			prev = &cp
			break
		}
	}
	if err := s.DB.DeleteFilterRuleGroup(id); err != nil {
		return "", err
	}
	var payload any
	if prev != nil {
		payload = *prev
	}
	name := id
	if prev != nil {
		name = prev.Name
	}
	aid, _ := s.DB.RecordAuditAndUndo(actor, actorKind, "订阅规则组", "删除了规则组「"+name+"」", "sub.rules.delete", payload)
	return aid, nil
}

func (s *Server) batchSubscriptions(ctx context.Context, actor, actorKind string, ids []string, action string) (map[string]any, error) {
	if len(ids) == 0 {
		return nil, errors.New("未选中任何订阅")
	}
	if len(ids) > 50 {
		return nil, fmt.Errorf("单次批量操作最多支持 50 条订阅（当前 %d 条）", len(ids))
	}
	okCount := 0
	var errs []string
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		var err error
		switch action {
		case "pause":
			_, err = s.setSubscriptionStatus(actor, actorKind, id, "paused")
		case "resume":
			_, err = s.setSubscriptionStatus(actor, actorKind, id, "airing")
		case "delete":
			_, err = s.deleteSubscriptionWithUndo(actor, actorKind, id)
		case "check":
			if s.SubEngine == nil {
				err = errors.New("订阅引擎未初始化")
			} else {
				_, err = s.SubEngine.CheckOne(ctx, id, "batch")
			}
		default:
			return nil, fmt.Errorf("不支持的批量操作：%s", action)
		}
		if err != nil {
			errs = append(errs, id+": "+engine.SanitizeErrForLog(err))
		} else {
			okCount++
		}
	}
	return map[string]any{"ok": okCount, "failed": len(errs), "errors": errs}, nil
}

func (s *Server) resubscribeFromHistory(ctx context.Context, actor, actorKind, histID string) (store.Subscription, error) {
	h, err := s.DB.GetSubscriptionHistory(histID)
	if err != nil {
		return store.Subscription{}, err
	}
	strOf := func(k string) string {
		if v, ok := h.FilterSnapshot[k]; ok && v != nil {
			return fmt.Sprint(v)
		}
		return ""
	}
	boolOf := func(k string, def bool) bool {
		if v, ok := h.FilterSnapshot[k].(bool); ok {
			return v
		}
		return def
	}
	sliceOf := func(k string) []string {
		arr, ok := h.FilterSnapshot[k].([]any)
		if !ok {
			return nil
		}
		out := make([]string, 0, len(arr))
		for _, it := range arr {
			if st, ok := it.(string); ok {
				if trimmed := strings.TrimSpace(st); trimmed != "" {
					out = append(out, trimmed)
				}
			}
		}
		return out
	}
	intOf := func(k string) int {
		if v, ok := h.FilterSnapshot[k].(float64); ok {
			return int(v)
		}
		return 0
	}
	next := store.Subscription{
		Title:                h.Title,
		Aliases:              h.Aliases,
		MediaType:            h.MediaType,
		Year:                 h.Year,
		SeasonNum:            h.SeasonNum,
		TMDBID:               h.TMDBID,
		BangumiID:            h.BangumiID,
		DoubanID:             h.DoubanID,
		IMDBID:               h.IMDBID,
		PosterURL:            h.PosterURL,
		BackdropURL:          h.BackdropURL,
		VoteAverage:          h.VoteAverage,
		Overview:             h.Overview,
		EpisodeGroup:         h.EpisodeGroup,
		StartEpisode:         h.StartEpisode,
		TotalEpisode:         h.TotalEpisode,
		PrimaryStorageID:     h.PrimaryStorageID,
		PrimaryDstPath:       h.PrimaryDstPath,
		SecondaryStorageID:   h.SecondaryStorageID,
		SecondaryDstPath:     h.SecondaryDstPath,
		RoutingPolicy:        h.RoutingPolicy,
		LinkedPipelineID:     h.LinkedPipelineID,
		AllowUpgrade:         h.AllowUpgrade,
		BestVersionFull:      h.BestVersionFull,
		Keyword:              strOf("keyword"),
		Quality:              strOf("quality"),
		Resolution:           strOf("resolution"),
		Effect:               strOf("effect"),
		IncludeRegex:         strOf("includeRegex"),
		ExcludeRegex:         strOf("excludeRegex"),
		FilterGroupIDs:       sliceOf("filterGroupIds"),
		CustomWords:          strOf("customWords"),
		SourceSites:          sliceOf("sourceSites"),
		AutoMode:             strOf("autoMode"),
		ZhOnly:               boolOf("zhOnly", true),
		MinQuality:           strOf("minQuality"),
		MinSeeds:             intOf("minSeeds"),
		SearchIntervalHours:  intOf("searchIntervalHours"),
		ScheduleOverrideJSON: strOf("scheduleOverride"),
		Status:               "airing",
		WindowState:          "UPCOMING",
	}
	if err := s.validateSubscriptionInput(&next); err != nil {
		return store.Subscription{}, err
	}
	saved, err := s.DB.SaveSubscription(next)
	if err != nil {
		return store.Subscription{}, err
	}
	_, _ = sub.SyncSubscriptionSchedule(ctx, s.DB, saved)
	if refreshed, rerr := s.DB.GetSubscription(saved.ID); rerr == nil {
		saved = refreshed
	}
	s.Broadcast("subscription", saved)
	_, _ = s.DB.RecordAuditAndUndo(actor, actorKind, "连载订阅", "从历史重新订阅「"+saved.Title+"」", "sub.history.resubscribe", nil)
	return saved, nil
}

func (s *Server) testFilterRules(title, ruleString string, groupIDs []string, origLang string) (map[string]any, error) {
	if strings.TrimSpace(title) == "" {
		return nil, errors.New("请输入待试算的资源标题")
	}
	var cs *sub.CompiledRuleSet
	var err error
	if strings.TrimSpace(ruleString) != "" {
		cs, err = sub.CompileRuleString(ruleString)
	} else if len(groupIDs) > 0 {
		all, lerr := s.DB.ListFilterRuleGroups()
		if lerr != nil {
			return nil, lerr
		}
		byID := make(map[string]store.FilterRuleGroup, len(all))
		for _, g := range all {
			byID[g.ID] = g
		}
		var picked []store.FilterRuleGroup
		for _, gid := range groupIDs {
			if g, ok := byID[gid]; ok {
				picked = append(picked, g)
			}
		}
		cs, err = sub.CompileRuleLayers(picked)
	} else {
		return nil, errors.New("请提供规则串或规则组 ID")
	}
	if err != nil {
		return nil, err
	}
	matched, tierIdx, total, prio := cs.Evaluate(title, origLang)
	matchedExpr := ""
	if matched && tierIdx > 0 {
		ls := cs.LayerStrings()
		if tierIdx-1 < len(ls) {
			matchedExpr = ls[tierIdx-1]
		}
	}
	return map[string]any{
		"matched":     matched,
		"tierIndex":   tierIdx,
		"totalTiers":  total,
		"priority":    prio,
		"matchedExpr": matchedExpr,
	}, nil
}

var allowedPosterHosts = map[string]bool{
	"image.tmdb.org":   true,
	"lain.bgm.tv":      true,
	"bgm.tv":           true,
	"assets.fanart.tv": true,
}

var allowedPosterMIME = map[string]bool{
	"image/jpeg": true,
	"image/png":  true,
	"image/webp": true,
	"image/gif":  true,
	"image/avif": true,
}

const (
	maxPosterBytes      = 2 << 20
	maxPosterCacheItems = 128
	maxPosterCacheBytes = 32 << 20
	posterCacheTTL      = 15 * time.Minute
)

var reDoubanPosterHost = regexp.MustCompile(`^(?:img[1-9]|qnmob3(?:-sign)?)\.doubanio\.com$`)

func isAllowedPosterURL(u *url.URL) bool {
	if u == nil || u.Scheme != "https" || u.User != nil {
		return false
	}
	if p := u.Port(); p != "" && p != "443" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return allowedPosterHosts[host] || reDoubanPosterHost.MatchString(host)
}

var (
	posterCGNATPrefix     = netip.MustParsePrefix("100.64.0.0/10")
	posterZeroNetPrefix    = netip.MustParsePrefix("0.0.0.0/8")
	posterNAT64Prefix      = netip.MustParsePrefix("64:ff9b::/96")
	posterNAT64LocalPrefix = netip.MustParsePrefix("64:ff9b:1::/48")
	posterBenchmarkPrefix  = netip.MustParsePrefix("198.18.0.0/15")
)

type posterFlightCall struct {
	done      chan struct{}
	data      []byte
	mediaType string
	err       error
}

func isPublicPosterIP(addr netip.Addr) bool {
	addr = addr.Unmap()
	return addr.IsGlobalUnicast() &&
		!addr.IsPrivate() &&
		!addr.IsLoopback() &&
		!addr.IsLinkLocalUnicast() &&
		!addr.IsLinkLocalMulticast() &&
		!addr.IsMulticast() &&
		!addr.IsUnspecified() &&
		!posterZeroNetPrefix.Contains(addr) &&
		!posterCGNATPrefix.Contains(addr) &&
		!posterNAT64Prefix.Contains(addr) &&
		!posterNAT64LocalPrefix.Contains(addr) &&
		!posterBenchmarkPrefix.Contains(addr)
}

func (s *Server) getPosterHTTPClient(proxyURL string) (*http.Client, error) {
	const maxPosterClients = 4
	px := strings.TrimSpace(proxyURL)
	s.posterClientMu.Lock()
	defer s.posterClientMu.Unlock()
	if s.posterClients == nil {
		s.posterClients = make(map[string]*http.Client)
	}
	if c, ok := s.posterClients[px]; ok {
		for i, k := range s.posterClientOrder {
			if k == px {
				s.posterClientOrder = append(append(s.posterClientOrder[:i], s.posterClientOrder[i+1:]...), px)
				break
			}
		}
		return c, nil
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.MaxIdleConns = 64
	tr.MaxIdleConnsPerHost = 16
	tr.IdleConnTimeout = 60 * time.Second
	applyPublicPosterDial := func(targetTr *http.Transport) {
		dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
		targetTr.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
			if err != nil {
				return nil, err
			}
			var targetIP netip.Addr
			for _, ip := range ips {
				if !isPublicPosterIP(ip) {
					return nil, fmt.Errorf("blocked non-public poster host IP: %s", ip)
				}
				if !targetIP.IsValid() {
					targetIP = ip
				}
			}
			if !targetIP.IsValid() {
				return nil, fmt.Errorf("no valid public IP for poster host")
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(targetIP.String(), port))
		}
	}
	if px != "" {
		if err := store.ApplyProxyToTransport(tr, px); err != nil {
			tr.CloseIdleConnections()
			return nil, fmt.Errorf("无效的海报代理地址：%w", err)
		}
	} else {
		applyPublicPosterDial(tr)
	}
	if len(s.posterClients) >= maxPosterClients && len(s.posterClientOrder) > 0 {
		oldest := s.posterClientOrder[0]
		s.posterClientOrder = s.posterClientOrder[1:]
		if oldClient, ok := s.posterClients[oldest]; ok {
			if oldTr, ok := oldClient.Transport.(*http.Transport); ok {
				oldTr.CloseIdleConnections()
			}
			delete(s.posterClients, oldest)
		}
	}
	posterRedirectCheck := func(req *http.Request, via []*http.Request) error {
		if len(via) >= 3 || !isAllowedPosterURL(req.URL) {
			return errors.New("blocked redirect")
		}
		return nil
	}
	c := &http.Client{
		Timeout:       10 * time.Second,
		Transport:     tr,
		CheckRedirect: posterRedirectCheck,
	}
	s.posterClients[px] = c
	s.posterClientOrder = append(s.posterClientOrder, px)
	return c, nil
}

func (s *Server) getCachedPoster(key string) (posterCacheEntry, bool) {
	now := time.Now()
	s.posterCacheMu.Lock()
	defer s.posterCacheMu.Unlock()
	if s.posterCache == nil || s.posterCacheList == nil {
		return posterCacheEntry{}, false
	}
	el, ok := s.posterCache[key]
	if !ok {
		return posterCacheEntry{}, false
	}
	node := el.Value.(*posterCacheNode)
	if now.After(node.entry.expiresAt) {
		s.posterCacheList.Remove(el)
		delete(s.posterCache, key)
		s.posterCacheSz -= len(node.entry.data)
		return posterCacheEntry{}, false
	}
	s.posterCacheList.MoveToFront(el)
	return node.entry, true
}

func (s *Server) putCachedPoster(key string, ent posterCacheEntry) {
	now := time.Now()
	s.posterCacheMu.Lock()
	defer s.posterCacheMu.Unlock()
	if s.posterCache == nil {
		s.posterCache = make(map[string]*list.Element)
	}
	if s.posterCacheList == nil {
		s.posterCacheList = list.New()
	}
	if oldEl, ok := s.posterCache[key]; ok {
		oldNode := oldEl.Value.(*posterCacheNode)
		s.posterCacheSz -= len(oldNode.entry.data)
		s.posterCacheList.Remove(oldEl)
		delete(s.posterCache, key)
	}
	// First sweep expired entries from the tail to avoid unnecessary evictions.
	for el := s.posterCacheList.Back(); el != nil; {
		prev := el.Prev()
		node := el.Value.(*posterCacheNode)
		if now.After(node.entry.expiresAt) {
			s.posterCacheSz -= len(node.entry.data)
			s.posterCacheList.Remove(el)
			delete(s.posterCache, node.key)
		}
		el = prev
	}
	for (len(s.posterCache) >= maxPosterCacheItems || s.posterCacheSz+len(ent.data) > maxPosterCacheBytes) && s.posterCacheList.Len() > 0 {
		back := s.posterCacheList.Back()
		node := back.Value.(*posterCacheNode)
		s.posterCacheSz -= len(node.entry.data)
		s.posterCacheList.Remove(back)
		delete(s.posterCache, node.key)
	}
	el := s.posterCacheList.PushFront(&posterCacheNode{key: key, entry: ent})
	s.posterCache[key] = el
	s.posterCacheSz += len(ent.data)
}

func (s *Server) handlePosterProxy(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	raw := strings.TrimSpace(r.URL.Query().Get("url"))
	if len(raw) > 2048 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "海报地址长度超过上限"})
		return
	}
	u, err := url.Parse(raw)
	if err != nil || !isAllowedPosterURL(u) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "仅允许代理白名单 HTTPS 443 端口海报域名"})
		return
	}
	u.Fragment = ""
	normURL := u.String()
	writePoster := func(data []byte, contentType string) {
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Cache-Control", "private, max-age=86400")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
		_, _ = w.Write(data)
	}
	if ent, ok := s.getCachedPoster(normURL); ok {
		writePoster(ent.data, ent.contentType)
		return
	}
	s.posterFlightMu.Lock()
	if s.posterFlight == nil {
		s.posterFlight = make(map[string]*posterFlightCall)
	}
	if call, inflight := s.posterFlight[normURL]; inflight {
		s.posterFlightMu.Unlock()
		select {
		case <-call.done:
			if call.err != nil {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			writePoster(call.data, call.mediaType)
		case <-r.Context().Done():
		}
		return
	}
	call := &posterFlightCall{
		done: make(chan struct{}),
		err:  errors.New("poster fetch aborted"),
	}
	s.posterFlight[normURL] = call
	s.posterFlightMu.Unlock()

	defer func() {
		s.posterFlightMu.Lock()
		delete(s.posterFlight, normURL)
		s.posterFlightMu.Unlock()
		close(call.done)
	}()

	isDouban := strings.HasSuffix(strings.ToLower(u.Hostname()), ".doubanio.com")
	fetchPoster := func(proxyURL string, timeout time.Duration) ([]byte, string, error) {
		pCtx, cancel := context.WithTimeout(context.Background(), timeout)
		if s.shutdownCh != nil {
			go func(ch <-chan struct{}, done <-chan struct{}, c context.CancelFunc) {
				select {
				case <-ch:
					c()
				case <-done:
				}
			}(s.shutdownCh, pCtx.Done(), cancel)
		}
		defer cancel()
		req, rerr := http.NewRequestWithContext(pCtx, http.MethodGet, normURL, nil)
		if rerr != nil {
			return nil, "", rerr
		}
		if isDouban {
			req.Header.Set("Referer", "https://movie.douban.com/")
			req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
		}
		client, cerr := s.getPosterHTTPClient(proxyURL)
		if cerr != nil {
			return nil, "", cerr
		}
		resp, derr := client.Do(req)
		if derr != nil {
			return nil, "", derr
		}
		defer func() {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
		}()
		if resp.StatusCode != http.StatusOK {
			return nil, "", fmt.Errorf("upstream status %d", resp.StatusCode)
		}
		mediaType, _, mErr := mime.ParseMediaType(resp.Header.Get("Content-Type"))
		if mErr != nil || !allowedPosterMIME[strings.ToLower(mediaType)] {
			return nil, "", fmt.Errorf("unsupported poster mime")
		}
		data, rerr := io.ReadAll(io.LimitReader(resp.Body, maxPosterBytes+1))
		if rerr != nil || len(data) == 0 || len(data) > maxPosterBytes {
			return nil, "", fmt.Errorf("invalid poster payload")
		}
		return data, mediaType, nil
	}
	sys, _ := s.DB.GetSystemSettings()
	var data []byte
	var mediaType string
	var ferr error
	if isDouban {
		data, mediaType, ferr = fetchPoster("", 3*time.Second)
		if ferr != nil && strings.TrimSpace(sys.ProxyURL) != "" {
			data, mediaType, ferr = fetchPoster(sys.ProxyURL, 5*time.Second)
		}
	} else {
		data, mediaType, ferr = fetchPoster(sys.ProxyURL, 6*time.Second)
	}
	call.data = data
	call.mediaType = mediaType
	call.err = ferr
	if ferr != nil {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	s.putCachedPoster(normURL, posterCacheEntry{
		data:        data,
		contentType: mediaType,
		expiresAt:   time.Now().Add(posterCacheTTL),
	})
	writePoster(data, mediaType)
}

// handleSubscriptionMPRoute handles new MoviePilot-style sub routes; returns true if handled.
func (s *Server) handleSubscriptionMPRoute(w http.ResponseWriter, r *http.Request, parts []string) bool {
	switch parts[0] {
	case "batch":
		if len(parts) != 1 {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "未找到订阅批处理接口"})
			return true
		}
		if !requireMethod(w, r, http.MethodPost) {
			return true
		}
		var in struct {
			IDs    []string `json:"ids"`
			Action string   `json:"action"`
		}
		if !decodeJSON(w, r, &in) {
			return true
		}
		res, err := s.batchSubscriptions(r.Context(), "我", "human", in.IDs, in.Action)
		writeResult(w, res, err)
		return true

	case "history":
		if len(parts) == 1 {
			if !requireMethod(w, r, http.MethodGet) {
				return true
			}
			q := r.URL.Query()
			limit, _ := strconv.Atoi(q.Get("limit"))
			offset, _ := strconv.Atoi(q.Get("offset"))
			res, err := s.DB.ListSubscriptionHistory(q.Get("mediaType"), q.Get("q"), limit, offset)
			writeResult(w, res, err)
			return true
		}
		if len(parts) == 2 {
			if !requireMethod(w, r, http.MethodDelete) {
				return true
			}
			err := s.DB.DeleteSubscriptionHistory(parts[1])
			if errors.Is(err, sql.ErrNoRows) {
				writeJSON(w, http.StatusNotFound, map[string]string{"error": "未找到该订阅历史记录"})
				return true
			}
			if err == nil {
				_, _ = s.DB.RecordAuditAndUndo("我", "human", "订阅历史", "删除了历史快照「"+parts[1]+"」", "sub.history.delete", nil)
			}
			writeResult(w, map[string]any{"deleted": parts[1]}, err)
			return true
		}
		if len(parts) == 3 && parts[2] == "resubscribe" {
			if !requireMethod(w, r, http.MethodPost) {
				return true
			}
			res, err := s.resubscribeFromHistory(r.Context(), "我", "human", parts[1])
			writeResult(w, res, err)
			return true
		}
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "未找到订阅历史接口"})
		return true

	case "defaults":
		if len(parts) != 1 {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "未找到订阅默认配置接口"})
			return true
		}
		switch r.Method {
		case http.MethodGet:
			res, err := s.DB.GetDefaultSubscribeConfigs()
			writeResult(w, res, err)
		case http.MethodPut, http.MethodPost:
			var cfgs map[string]store.DefaultSubscribeConfig
			if !decodeJSON(w, r, &cfgs) {
				return true
			}
			replace := r.URL.Query().Get("replace") == "1" || strings.EqualFold(r.URL.Query().Get("replace"), "true")
			merged, err := s.saveDefaultSubscribeConfigsWithMode(cfgs, replace, "我", "human")
			writeResult(w, merged, err)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
		return true

	case "rule-groups":
		if len(parts) == 1 {
			switch r.Method {
			case http.MethodGet:
				groups, err := s.DB.ListFilterRuleGroups()
				if err != nil {
					writeResult(w, nil, err)
					return true
				}
				writeJSON(w, 200, map[string]any{"groups": groups, "builtins": sub.BuiltinRuleSpecs})
			case http.MethodPost, http.MethodPut:
				var in store.FilterRuleGroup
				if !decodeJSON(w, r, &in) {
					return true
				}
				if err := validateRuleGroupID(in.ID); err != nil {
					writeResult(w, nil, err)
					return true
				}
				if err := sub.ValidateRuleString(in.RuleString); err != nil {
					writeResult(w, nil, err)
					return true
				}
				saved, err := s.DB.SaveFilterRuleGroup(in)
				if err == nil {
					_, _ = s.DB.RecordAuditAndUndo("我", "human", "订阅规则组", "保存了规则组「"+saved.Name+"」", "sub.rules.save", nil)
				}
				writeResult(w, saved, err)
			default:
				w.WriteHeader(http.StatusMethodNotAllowed)
			}
			return true
		}
		if len(parts) == 2 && parts[1] == "test" {
			if !requireMethod(w, r, http.MethodPost) {
				return true
			}
			var in struct {
				Title      string   `json:"title"`
				RuleString string   `json:"ruleString"`
				GroupIDs   []string `json:"groupIds"`
				OrigLang   string   `json:"origLang"`
			}
			if !decodeJSON(w, r, &in) {
				return true
			}
			res, err := s.testFilterRules(in.Title, in.RuleString, in.GroupIDs, in.OrigLang)
			writeResult(w, res, err)
			return true
		}
		if len(parts) == 2 {
			if !requireMethod(w, r, http.MethodDelete) {
				return true
			}
			aid, err := s.deleteFilterRuleGroupWithUndo(parts[1], "我", "human")
			if errors.Is(err, sql.ErrNoRows) {
				writeJSON(w, http.StatusNotFound, map[string]string{"error": "未找到该规则组"})
				return true
			}
			writeResult(w, map[string]any{"deleted": parts[1], "auditId": aid}, err)
			return true
		}
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "未找到规则组接口"})
		return true

	case "providers":
		if s.SubEngine == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "订阅引擎尚未就绪"})
			return true
		}
		if len(parts) == 1 {
			if !requireMethod(w, r, http.MethodGet) {
				return true
			}
			writeJSON(w, 200, s.SubEngine.ListProviders(r.Context()))
			return true
		}
		if len(parts) == 3 && parts[1] == "gying" && parts[2] == "login" {
			if !requireMethod(w, r, http.MethodPost) {
				return true
			}
			cookieCnt, durMs, err := s.SubEngine.LoginGying(r.Context())
			if err != nil {
				writeResult(w, nil, err)
				return true
			}
			writeJSON(w, 200, map[string]any{
				"ok":          true,
				"hasCookie":   true,
				"cookieCount": cookieCnt,
				"durationMs":  durMs,
				"message":     "观影登录成功，已保存登录 Cookie",
			})
			return true
		}
		if len(parts) == 3 && parts[1] == "zy4k" && parts[2] == "login" {
			if !requireMethod(w, r, http.MethodPost) {
				return true
			}
			cookieCnt, durMs, err := s.SubEngine.LoginZy4k(r.Context())
			if err != nil {
				writeResult(w, nil, err)
				return true
			}
			writeJSON(w, 200, map[string]any{
				"ok":          true,
				"hasCookie":   true,
				"cookieCount": cookieCnt,
				"durationMs":  durMs,
				"message":     "臻影4K登录成功，已保存登录 Cookie",
			})
			return true
		}
		if len(parts) == 3 && parts[1] == "zy4k" && parts[2] == "unlock" {
			if !requireMethod(w, r, http.MethodPost) {
				return true
			}
			var in struct {
				PanID string `json:"panId"`
			}
			if !decodeJSON(w, r, &in) {
				return true
			}
			res, err := s.SubEngine.UnlockZy4kPan(r.Context(), in.PanID)
			if err != nil {
				writeResult(w, nil, err)
				return true
			}
			_, _ = s.DB.RecordAuditAndUndo("我", "human", "站点解锁", fmt.Sprintf("解锁了臻影4K资源「%s」：%s", in.PanID, res.Message), "sub.zy4k_unlock", nil)
			writeJSON(w, 200, res)
			return true
		}
		if len(parts) == 3 && parts[2] == "checkin" {
			if !requireMethod(w, r, http.MethodPost) {
				return true
			}
			res, err := s.SubEngine.CheckinProvider(r.Context(), parts[1])
			if err != nil {
				writeResult(w, nil, err)
				return true
			}
			_, _ = s.DB.RecordAuditAndUndo("我", "human", "站点签到", fmt.Sprintf("执行了「%s」每日签到：%s", parts[1], res.Message), "sub.checkin_provider", nil)
			writeJSON(w, 200, res)
			return true
		}
		if len(parts) == 3 && parts[1] == "seedhub" && parts[2] == "solve-cf" {
			if !requireMethod(w, r, http.MethodPost) {
				return true
			}
			cookieCnt, hasClearance, durMs, err := s.SubEngine.SolveSeedHubCF(r.Context())
			if err != nil {
				writeResult(w, nil, err)
				return true
			}
			msg := "已通过无头浏览器获取并保存 Cookie"
			if hasClearance {
				msg = "已通过 Cloudflare 验证并保存 cf_clearance Cookie"
			}
			writeJSON(w, 200, map[string]any{
				"ok":           true,
				"hasCookie":    true,
				"hasClearance": hasClearance,
				"cookieCount":  cookieCnt,
				"durationMs":   durMs,
				"message":      msg,
			})
			return true
		}
		if len(parts) == 3 && parts[1] == "aipan" && parts[2] == "solve-cf" {
			if !requireMethod(w, r, http.MethodPost) {
				return true
			}
			cookieCnt, hasClearance, durMs, err := s.SubEngine.SolveAipanCF(r.Context())
			if err != nil {
				writeResult(w, nil, err)
				return true
			}
			msg := "已通过无头浏览器获取并保存 Cookie"
			if hasClearance {
				msg = "已通过 Cloudflare 验证并保存 cf_clearance Cookie"
			}
			writeJSON(w, 200, map[string]any{
				"ok":           true,
				"hasCookie":    true,
				"hasClearance": hasClearance,
				"cookieCount":  cookieCnt,
				"durationMs":   durMs,
				"message":      msg,
			})
			return true
		}
		if len(parts) == 3 && parts[2] == "test" {
			if !requireMethod(w, r, http.MethodPost) {
				return true
			}
			var in struct {
				Keyword string `json:"keyword"`
				Limit   int    `json:"limit"`
			}
			if !decodeJSON(w, r, &in) {
				return true
			}
			if len([]rune(strings.TrimSpace(in.Keyword))) > 256 {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "搜索关键词长度不能超过 256 字符"})
				return true
			}
			cands, durMs, err := s.SubEngine.TestProvider(r.Context(), parts[1], in.Keyword, in.Limit)
			if err != nil {
				writeResult(w, nil, err)
				return true
			}
			writeJSON(w, 200, map[string]any{
				"provider":   parts[1],
				"candidates": cands,
				"count":      len(cands),
				"durationMs": durMs,
			})
			return true
		}
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "未找到检索源接口"})
		return true

	case "tmdb":
		if len(parts) == 3 && parts[2] == "episode-groups" {
			if !requireMethod(w, r, http.MethodGet) {
				return true
			}
			tid, err := strconv.Atoi(parts[1])
			if err != nil || tid <= 0 {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "tmdbId 无效"})
				return true
			}
			res, err := s.fetchTMDBEpisodeGroups(r.Context(), tid)
			writeResult(w, res, err)
			return true
		}
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "未找到 TMDB 接口"})
		return true

	case "poster-proxy":
		if len(parts) != 1 {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "未找到海报代理接口"})
			return true
		}
		s.handlePosterProxy(w, r)
		return true

	case "search-resources":
		if !requireMethod(w, r, http.MethodPost) {
			return true
		}
		var in struct {
			Keyword string   `json:"keyword"`
			Sites   []string `json:"sites"`
			Kind    string   `json:"kind"`
			Limit   int      `json:"limit"`
		}
		if !decodeJSON(w, r, &in) {
			return true
		}
		kw := strings.TrimSpace(in.Keyword)
		if kw == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请输入搜索关键词"})
			return true
		}
		if len([]rune(kw)) > 256 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "搜索关键词长度不能超过 256 字符"})
			return true
		}
		limit := in.Limit
		if limit <= 0 || limit > 50 {
			limit = 20
		}
		kindFilter := strings.ToLower(strings.TrimSpace(in.Kind))
		filterByKind := func(list []sub.Candidate) []sub.Candidate {
			if kindFilter == "" || kindFilter == "all" {
				return list
			}
			out := make([]sub.Candidate, 0, len(list))
			for _, c := range list {
				if strings.EqualFold(c.Kind, kindFilter) {
					out = append(out, c)
				}
			}
			return out
		}
		if len(parts) == 1 {
			if s.SubEngine == nil {
				writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "订阅引擎尚未就绪"})
				return true
			}
			start := time.Now()
			all, stats, filteredOut := s.SubEngine.SearchSourcesStreamFiltered(r.Context(), sub.SearchQuery{Keyword: kw, Limit: limit}, in.Sites, nil, nil)
			all = filterByKind(all)
			writeJSON(w, 200, map[string]any{
				"candidates":     all,
				"providerStats":  stats,
				"totalProviders": len(stats),
				"filteredOut":    filteredOut,
				"elapsedMs":      time.Since(start).Milliseconds(),
			})
			return true
		}
		if len(parts) == 2 && parts[1] == "stream" {
			if s.SubEngine == nil {
				writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "订阅引擎尚未就绪"})
				return true
			}
			fl, ok := w.(http.Flusher)
			if !ok {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "当前连接不支持流式输出"})
				return true
			}
			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("Connection", "keep-alive")
			w.Header().Set("X-Accel-Buffering", "no")
			start := time.Now()
			searchCtx, cancel := context.WithCancel(r.Context())
			defer cancel()
			stopWatch := make(chan struct{})
			defer close(stopWatch)
			go func() {
				select {
				case <-s.shutdownCh:
					cancel()
				case <-searchCtx.Done():
				case <-stopWatch:
				}
			}()
			rc := http.NewResponseController(w)
			var writeMu sync.Mutex
			writeFailed := false
			emit := func(eventName string, payload any) {
				b, merr := json.Marshal(payload)
				if merr != nil {
					return
				}
				writeMu.Lock()
				if writeFailed {
					writeMu.Unlock()
					return
				}
				_ = rc.SetWriteDeadline(time.Now().Add(5 * time.Second))
				if _, werr := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", eventName, string(b)); werr != nil {
					writeFailed = true
					writeMu.Unlock()
					cancel()
					return
				}
				fl.Flush()
				writeMu.Unlock()
			}
			all, _, filteredOut := s.SubEngine.SearchSourcesStreamFiltered(
				searchCtx,
				sub.SearchQuery{Keyword: kw, Limit: limit},
				in.Sites,
				func(descs []sub.ProviderDescriptor) {
					emit("start", map[string]any{
						"providers": descs,
						"total":     len(descs),
					})
				},
				func(ev sub.ProviderSearchEvent) {
					ev.Candidates = filterByKind(ev.Candidates)
					emit("progress", ev)
				},
			)
			all = filterByKind(all)
			emit("done", map[string]any{
				"candidates":      all,
				"filteredOut":     filteredOut,
				"totalCandidates": len(all),
				"elapsedMs":       time.Since(start).Milliseconds(),
			})
			return true
		}
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "未找到资源搜索接口"})
		return true
	}
	return false
}
