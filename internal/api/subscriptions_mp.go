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
	"time"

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
			var in struct{ ID string `json:"id"` }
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
		ID: "sub.batch", Domain: "subscription", Summary: "批量启用、暂停、检查或删除订阅", Perm: bus.PermConfig,
		InputSchema: json.RawMessage(`{"type":"object","required":["ids","action"],"properties":{"ids":{"type":"array","items":{"type":"string"}},"action":{"type":"string","enum":["pause","resume","delete","check"]}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				IDs    []string `json:"ids"`
				Action string   `json:"action"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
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
			var in struct{ ID string `json:"id"` }
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			if err := s.DB.DeleteSubscriptionHistory(in.ID); err != nil {
				return nil, err
			}
			return map[string]any{"deleted": in.ID}, nil
		},
	})

	s.Bus.Register(bus.Operation{
		ID: "sub.history.resubscribe", Domain: "subscription", Summary: "根据历史快照一键重新创建订阅", Perm: bus.PermConfig,
		InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct{ ID string `json:"id"` }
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
			if err := s.saveDefaultSubscribeConfigs(cfgs, p.Name, p.Kind); err != nil {
				return nil, err
			}
			return cfgs, nil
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
			var in struct{ ID string `json:"id"` }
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
			return s.SubEngine.ListProviders(ctx), nil
		},
	})

	s.Bus.Register(bus.Operation{
		ID: "sub.tmdb.episode_groups", Domain: "subscription", Summary: "查询指定 TMDB 剧集的可选剧集组清单", Perm: bus.PermRead,
		InputSchema: json.RawMessage(`{"type":"object","required":["tmdbId"],"properties":{"tmdbId":{"type":"integer"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct{ TMDBID int `json:"tmdbId"` }
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			if in.TMDBID <= 0 {
				return nil, fmt.Errorf("tmdbId 必须大于 0")
			}
			sys, _ := s.DB.GetSystemSettings()
			return engine.FetchTMDBEpisodeGroups(ctx, s.DB, sys.TmdbAPIKey, sys.TmdbLang, sys.ProxyURL, in.TMDBID)
		},
	})
}

func (s *Server) resetSubscription(id, actor, actorKind string) (store.Subscription, error) {
	if err := s.DB.ResetSubscriptionProgress(id); err != nil {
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

func (s *Server) saveDefaultSubscribeConfigs(cfgs map[string]store.DefaultSubscribeConfig, actor, actorKind string) error {
	for mt, def := range cfgs {
		switch mt {
		case "tv", "movie", "anime", "variety":
		default:
			return fmt.Errorf("默认模板媒体类型无效：%s（仅支持 tv/movie/anime/variety）", mt)
		}
		if hasDotDotSegment(def.PrimaryDstPath) || hasDotDotSegment(def.SecondaryDstPath) {
			return fmt.Errorf("默认模板「%s」目标目录包含非法路径穿越段（..）", mt)
		}
		if def.SearchIntervalHours < 0 || def.SearchIntervalHours > 8760 {
			return fmt.Errorf("默认模板「%s」检查周期须为 0 或 1–8760 小时", mt)
		}
		for _, rx := range []struct{ label, pat string }{
			{"质量正则", def.Quality},
			{"分辨率正则", def.Resolution},
			{"特效正则", def.Effect},
		} {
			if p := strings.TrimSpace(rx.pat); p != "" {
				if _, err := regexp.Compile("(?i)" + p); err != nil {
					return fmt.Errorf("默认模板「%s」%s语法无效：%v", mt, rx.label, err)
				}
			}
		}
		if err := sub.ValidateHardFilters(def.IncludeRegex, def.ExcludeRegex); err != nil {
			return fmt.Errorf("默认模板「%s」%w", mt, err)
		}
		if sid := strings.TrimSpace(def.PrimaryStorageID); sid != "" {
			if _, err := s.DB.GetStorage(sid, false); err != nil {
				return fmt.Errorf("默认模板「%s」主目标存储不存在：%s", mt, sid)
			}
		}
		if sid := strings.TrimSpace(def.SecondaryStorageID); sid != "" {
			if _, err := s.DB.GetStorage(sid, false); err != nil {
				return fmt.Errorf("默认模板「%s」备用目标存储不存在：%s", mt, sid)
			}
		}
	}
	s.settingsMu.Lock()
	toSave := cfgs
	if actorKind != "human" {
		cur, _ := s.DB.GetDefaultSubscribeConfigs()
		merged := make(map[string]store.DefaultSubscribeConfig, len(cur)+len(cfgs))
		for k, v := range cur {
			merged[k] = v
		}
		for k, v := range cfgs {
			merged[k] = v
		}
		toSave = merged
	}
	err := s.DB.SaveDefaultSubscribeConfigs(toSave)
	s.settingsMu.Unlock()
	if err != nil {
		return err
	}
	_, _ = s.DB.RecordAuditAndUndo(actor, actorKind, "订阅默认模板", "更新了按媒体类型分类的默认订阅规则模板", "sub.defaults.save", nil)
	return nil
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
			_, err = s.SubEngine.CheckOne(ctx, id, "batch")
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
			if st := strings.TrimSpace(fmt.Sprint(it)); st != "" {
				out = append(out, st)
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

func isAllowedPosterURL(u *url.URL) bool {
	if u == nil || u.Scheme != "https" || u.User != nil {
		return false
	}
	if p := u.Port(); p != "" && p != "443" {
		return false
	}
	return allowedPosterHosts[strings.ToLower(u.Hostname())]
}

func isPublicPosterIP(addr netip.Addr) bool {
	addr = addr.Unmap()
	return addr.IsGlobalUnicast() && !addr.IsPrivate() && !addr.IsLoopback() && !addr.IsLinkLocalUnicast() && !addr.IsLinkLocalMulticast() && !addr.IsMulticast() && !addr.IsUnspecified()
}

func (s *Server) getPosterHTTPClient(proxyURL string) *http.Client {
	px := strings.TrimSpace(proxyURL)
	s.posterClientMu.Lock()
	defer s.posterClientMu.Unlock()
	if s.posterClient != nil && s.posterProxyURL == px {
		return s.posterClient
	}
	if s.posterClient != nil {
		if tr, ok := s.posterClient.Transport.(*http.Transport); ok {
			tr.CloseIdleConnections()
		}
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if px != "" {
		if pu, perr := url.Parse(px); perr == nil {
			tr.Proxy = http.ProxyURL(pu)
		}
	} else {
		dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
		tr.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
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
	s.posterProxyURL = px
	s.posterClient = &http.Client{
		Timeout:   10 * time.Second,
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 || !isAllowedPosterURL(req.URL) {
				return errors.New("blocked redirect")
			}
			return nil
		},
	}
	return s.posterClient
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
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	raw := strings.TrimSpace(r.URL.Query().Get("url"))
	u, err := url.Parse(raw)
	if err != nil || !isAllowedPosterURL(u) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "仅允许代理白名单 HTTPS 443 端口海报域名"})
		return
	}
	normURL := u.String()
	if ent, ok := s.getCachedPoster(normURL); ok {
		w.Header().Set("Content-Type", ent.contentType)
		w.Header().Set("Cache-Control", "public, max-age=86400")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
		_, _ = w.Write(ent.data)
		return
	}
	sys, _ := s.DB.GetSystemSettings()
	client := s.getPosterHTTPClient(sys.ProxyURL)
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, normURL, nil)
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	resp, err := client.Do(req)
	if err != nil {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	mediaType, _, mErr := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if mErr != nil || !allowedPosterMIME[strings.ToLower(mediaType)] {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	data, rerr := io.ReadAll(io.LimitReader(resp.Body, maxPosterBytes+1))
	if rerr != nil || len(data) == 0 || len(data) > maxPosterBytes {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	s.putCachedPoster(normURL, posterCacheEntry{
		data:        data,
		contentType: mediaType,
		expiresAt:   time.Now().Add(posterCacheTTL),
	})
	w.Header().Set("Content-Type", mediaType)
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	_, _ = w.Write(data)
}

// handleSubscriptionMPRoute handles new MoviePilot-style sub routes; returns true if handled.
func (s *Server) handleSubscriptionMPRoute(w http.ResponseWriter, r *http.Request, parts []string) bool {
	switch parts[0] {
	case "batch":
		if len(parts) != 1 {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "未找到订阅批处理接口"})
			return true
		}
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return true
		}
		var in struct {
			IDs    []string `json:"ids"`
			Action string   `json:"action"`
		}
		if err := readJSON(r, &in); err != nil {
			writeResult(w, nil, err)
			return true
		}
		res, err := s.batchSubscriptions(r.Context(), "我", "human", in.IDs, in.Action)
		writeResult(w, res, err)
		return true

	case "history":
		if len(parts) == 1 {
			if r.Method != http.MethodGet {
				w.WriteHeader(http.StatusMethodNotAllowed)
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
			if r.Method != http.MethodDelete {
				w.WriteHeader(http.StatusMethodNotAllowed)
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
			if r.Method != http.MethodPost {
				w.WriteHeader(http.StatusMethodNotAllowed)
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
			if err := readJSON(r, &cfgs); err != nil {
				writeResult(w, nil, err)
				return true
			}
			err := s.saveDefaultSubscribeConfigs(cfgs, "我", "human")
			writeResult(w, cfgs, err)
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
				if err := readJSON(r, &in); err != nil {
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
			if r.Method != http.MethodPost {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return true
			}
			var in struct {
				Title      string   `json:"title"`
				RuleString string   `json:"ruleString"`
				GroupIDs   []string `json:"groupIds"`
				OrigLang   string   `json:"origLang"`
			}
			if err := readJSON(r, &in); err != nil {
				writeResult(w, nil, err)
				return true
			}
			res, err := s.testFilterRules(in.Title, in.RuleString, in.GroupIDs, in.OrigLang)
			writeResult(w, res, err)
			return true
		}
		if len(parts) == 2 {
			if r.Method != http.MethodDelete {
				w.WriteHeader(http.StatusMethodNotAllowed)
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
		if len(parts) != 1 {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "未找到检索源接口"})
			return true
		}
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return true
		}
		writeJSON(w, 200, s.SubEngine.ListProviders(r.Context()))
		return true

	case "tmdb":
		if len(parts) == 3 && parts[2] == "episode-groups" {
			if r.Method != http.MethodGet {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return true
			}
			tid, err := strconv.Atoi(parts[1])
			if err != nil || tid <= 0 {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "tmdbId 无效"})
				return true
			}
			sys, _ := s.DB.GetSystemSettings()
			res, err := engine.FetchTMDBEpisodeGroups(r.Context(), s.DB, sys.TmdbAPIKey, sys.TmdbLang, sys.ProxyURL, tid)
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
	}
	return false
}
