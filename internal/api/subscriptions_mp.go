package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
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
		ID: "sub.complete", Domain: "subscription", Summary: "手动完成或归档订阅到历史快照表", Perm: bus.PermRun,
		InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"string"},"archiveRemove":{"type":"boolean"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				ID            string `json:"id"`
				ArchiveRemove bool   `json:"archiveRemove"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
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
		InputSchema: json.RawMessage(`{"type":"object"}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var cfgs map[string]store.DefaultSubscribeConfig
			if err := json.Unmarshal(raw, &cfgs); err != nil {
				return nil, err
			}
			if err := s.DB.SaveDefaultSubscribeConfigs(cfgs); err != nil {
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
		ID: "sub.rules.delete", Domain: "subscription", Summary: "删除指定优先级过滤规则组", Perm: bus.PermConfig,
		InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct{ ID string `json:"id"` }
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			if err := s.DB.DeleteFilterRuleGroup(in.ID); err != nil {
				return nil, err
			}
			return map[string]any{"deleted": in.ID}, nil
		},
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
		s.Broadcast("subscription", map[string]any{"id": id, "deleted": true})
	} else if cur, gerr := s.DB.GetSubscription(id); gerr == nil {
		s.Broadcast("subscription", cur)
	}
	_, _ = s.DB.RecordAuditAndUndo(actor, actorKind, "连载订阅", "归档了订阅「"+hist.Title+"」", "sub.complete", nil)
	return map[string]any{"history": hist, "removed": removeActive}, nil
}

func (s *Server) batchSubscriptions(ctx context.Context, actor, actorKind string, ids []string, action string) (map[string]any, error) {
	if len(ids) == 0 {
		return nil, errors.New("未选中任何订阅")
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
			errs = append(errs, id+": "+err.Error())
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

func (s *Server) handlePosterProxy(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	raw := strings.TrimSpace(r.URL.Query().Get("url"))
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || !allowedPosterHosts[strings.ToLower(u.Hostname())] {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "仅允许代理白名单 HTTPS 海报域名"})
		return
	}
	sys, _ := s.DB.GetSystemSettings()
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if px := strings.TrimSpace(sys.ProxyURL); px != "" {
		if pu, perr := url.Parse(px); perr == nil {
			tr.Proxy = http.ProxyURL(pu)
		}
	}
	client := &http.Client{
		Timeout:   10 * time.Second,
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 || req.URL.Scheme != "https" || !allowedPosterHosts[strings.ToLower(req.URL.Hostname())] {
				return errors.New("blocked redirect")
			}
			return nil
		},
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, u.String(), nil)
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
	ct := resp.Header.Get("Content-Type")
	if !strings.HasPrefix(strings.ToLower(ct), "image/") {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = io.Copy(w, io.LimitReader(resp.Body, 2<<20))
}

// handleSubscriptionMPRoute handles new MoviePilot-style sub routes; returns true if handled.
func (s *Server) handleSubscriptionMPRoute(w http.ResponseWriter, r *http.Request, parts []string) bool {
	switch parts[0] {
	case "batch":
		if len(parts) != 1 || r.Method != http.MethodPost {
			return false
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
		if len(parts) == 1 && r.Method == http.MethodGet {
			q := r.URL.Query()
			limit, _ := strconv.Atoi(q.Get("limit"))
			offset, _ := strconv.Atoi(q.Get("offset"))
			res, err := s.DB.ListSubscriptionHistory(q.Get("mediaType"), q.Get("q"), limit, offset)
			writeResult(w, res, err)
			return true
		}
		if len(parts) == 2 && r.Method == http.MethodDelete {
			err := s.DB.DeleteSubscriptionHistory(parts[1])
			writeResult(w, map[string]any{"deleted": parts[1]}, err)
			return true
		}
		if len(parts) == 3 && parts[2] == "resubscribe" && r.Method == http.MethodPost {
			res, err := s.resubscribeFromHistory(r.Context(), "我", "human", parts[1])
			writeResult(w, res, err)
			return true
		}
		return false

	case "defaults":
		if len(parts) != 1 {
			return false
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
			err := s.DB.SaveDefaultSubscribeConfigs(cfgs)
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
				writeResult(w, saved, err)
			default:
				w.WriteHeader(http.StatusMethodNotAllowed)
			}
			return true
		}
		if len(parts) == 2 && parts[1] == "test" && r.Method == http.MethodPost {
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
		if len(parts) == 2 && r.Method == http.MethodDelete {
			err := s.DB.DeleteFilterRuleGroup(parts[1])
			writeResult(w, map[string]any{"deleted": parts[1]}, err)
			return true
		}
		return false

	case "providers":
		if len(parts) == 1 && r.Method == http.MethodGet {
			writeJSON(w, 200, s.SubEngine.ListProviders(r.Context()))
			return true
		}
		return false

	case "tmdb":
		if len(parts) == 3 && parts[2] == "episode-groups" && r.Method == http.MethodGet {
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
		return false

	case "poster-proxy":
		if len(parts) == 1 {
			s.handlePosterProxy(w, r)
			return true
		}
		return false
	}
	return false
}
