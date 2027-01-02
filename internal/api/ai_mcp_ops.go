package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path"
	"strings"

	"github.com/XziXmn/CloudGather/v2/internal/bus"
	"github.com/XziXmn/CloudGather/v2/internal/engine"
	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

var allowedNFOPatchFields = map[string]bool{
	"title":         true,
	"originaltitle": true,
	"sorttitle":     true,
	"tagline":       true,
	"plot":          true,
	"outline":       true,
	"year":          true,
	"tmdbid":        true,
	"imdbid":        true,
	"tvdbid":        true,
	"bangumiid":     true,
}

func validateSafeNFOPath(raw string) (string, error) {
	p := strings.ReplaceAll(strings.TrimSpace(raw), `\`, "/")
	if p == "" {
		return "", fmt.Errorf("NFO 文件路径不能为空")
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return "", fmt.Errorf("路径不允许包含 ..")
		}
	}
	clean := path.Clean("/" + strings.TrimPrefix(p, "/"))
	if !strings.EqualFold(path.Ext(clean), ".nfo") {
		return "", fmt.Errorf("仅允许操作 .nfo 文件")
	}
	return clean, nil
}

func clonePluginConfig(src map[string]any) map[string]any {
	out := make(map[string]any, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

func (s *Server) openStorageDriverByID(storageID string) (storage.Driver, store.Storage, error) {
	id := strings.TrimSpace(storageID)
	if id == "" {
		return nil, store.Storage{}, fmt.Errorf("storageId 不能为空")
	}
	st, err := s.DB.GetStorage(id, true)
	if err != nil {
		return nil, store.Storage{}, fmt.Errorf("未找到存储连接：%s", id)
	}
	drv, err := storage.OpenDriverWithDB(s.DB, st)
	if err != nil {
		return nil, store.Storage{}, err
	}
	return drv, st, nil
}

func (s *Server) findGlobalPlugin(pluginID string) (store.PluginItem, bool) {
	list, err := s.DB.ListPlugins()
	if err != nil {
		return store.PluginItem{}, false
	}
	for _, pl := range list {
		if pl.ID == pluginID {
			return pl, true
		}
	}
	return store.PluginItem{}, false
}

type nfoPatchUndoPayload struct {
	StorageID       string `json:"storageId"`
	Path            string `json:"path"`
	OriginalContent string `json:"originalContent"`
}

func (s *Server) registerAIMetadataBusOps() {
	s.Bus.Register(bus.Operation{
		ID:      "ai.status",
		Domain:  "ai",
		Summary: "查询内置 AI 服务状态（脱敏）、模型与已对接场景开关",
		Perm:    bus.PermRead,
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			sys, err := s.DB.GetSystemSettings()
			if err != nil {
				return nil, err
			}
			strmRenameAI := false
			if namePlug, ok := s.findGlobalPlugin("ext_name"); ok && namePlug.Enabled {
				if v, ok2 := namePlug.Config["useAi"].(bool); ok2 {
					strmRenameAI = v
				}
			}
			base := strings.TrimSpace(sys.MetaAIBaseURL)
			hasKey := strings.TrimSpace(sys.MetaAIAPIKey) != ""
			model := strings.TrimSpace(sys.MetaAIModel)
			if model == "" {
				model = "gpt-4o-mini"
			}
			return map[string]any{
				"configured": base != "" && hasKey,
				"hasApiKey":  hasKey,
				"baseUrl":    store.SanitizeURLSecrets(base),
				"model":      model,
				"timeoutSec": int(engine.ResolveAITimeout(sys).Seconds()),
				"useProxy":   sys.MetaAIUseProxy,
				"proxyUrl":   store.SanitizeURLSecrets(sys.MetaAIProxyURL),
				"scenarios": map[string]bool{
					"translate":  sys.MetaAITranslateEnabled,
					"scrape":     sys.MetaAIScrapeEnabled,
					"subReview":  sys.MetaAISubReviewEnabled,
					"strmRename": strmRenameAI,
				},
			}, nil
		},
	})

	s.Bus.Register(bus.Operation{
		ID:          "ai.identify_media",
		Domain:      "ai",
		Summary:     "调用内置 AI 从乱名路径/文件名提取标准片名、年份、类型与季集",
		Perm:        bus.PermRun,
		InputSchema: json.RawMessage(`{"type":"object","properties":{"rawPath":{"type":"string"},"title":{"type":"string"},"mediaType":{"type":"string","enum":["movie","tv",""]}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				RawPath   string `json:"rawPath"`
				Title     string `json:"title"`
				MediaType string `json:"mediaType"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			if strings.TrimSpace(in.RawPath) == "" && strings.TrimSpace(in.Title) == "" {
				return nil, fmt.Errorf("rawPath 与 title 至少提供一项")
			}
			sys, err := s.DB.GetSystemSettings()
			if err != nil {
				return nil, err
			}
			if strings.TrimSpace(sys.MetaAIBaseURL) == "" || strings.TrimSpace(sys.MetaAIAPIKey) == "" {
				return nil, fmt.Errorf("未配置内置 AI 服务（可在「设置 → AI 设置」配置；MCP AI 也可自行识别后调用 fs.identify / metadata.nfo_patch）")
			}
			hint, ok := engine.IdentifyMediaWithAIForced(ctx, s.DB, sys, in.RawPath, in.Title, in.MediaType)
			return map[string]any{"ok": ok, "hint": hint}, nil
		},
	})

	s.Bus.Register(bus.Operation{
		ID:          "ai.translate",
		Domain:      "ai",
		Summary:     "调用内置 AI 将外文影视标题、简介或标语翻译为简体中文",
		Perm:        bus.PermRun,
		InputSchema: json.RawMessage(`{"type":"object","required":["text"],"properties":{"text":{"type":"string"},"kind":{"type":"string","enum":["title","plot","tagline"]}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				Text string `json:"text"`
				Kind string `json:"kind"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			text := strings.TrimSpace(in.Text)
			if text == "" {
				return nil, fmt.Errorf("待翻译文本不能为空")
			}
			if len([]rune(text)) > 8000 {
				return nil, fmt.Errorf("待翻译文本长度不能超过 8000 字符")
			}
			kind := strings.ToLower(strings.TrimSpace(in.Kind))
			if kind != "title" && kind != "tagline" {
				kind = "plot"
			}
			sys, err := s.DB.GetSystemSettings()
			if err != nil {
				return nil, err
			}
			if strings.TrimSpace(sys.MetaAIBaseURL) == "" || strings.TrimSpace(sys.MetaAIAPIKey) == "" {
				return nil, fmt.Errorf("未配置内置 AI 服务（请前往「设置 → AI 设置」配置；MCP AI 也可自行翻译后调用 metadata.nfo_patch 写回）")
			}
			model := strings.TrimSpace(sys.MetaAIModel)
			if model == "" {
				model = "gpt-4o-mini"
			}
			translated, err := engine.TranslateViaOpenAIWithCache(
				ctx,
				s.DB,
				sys.MetaAIBaseURL,
				sys.MetaAIAPIKey,
				model,
				engine.ResolveAIProxyURL(sys),
				engine.ResolveAITimeout(sys),
				text,
				kind,
			)
			if err != nil {
				return nil, err
			}
			return map[string]any{"translated": translated, "model": model}, nil
		},
	})

	s.Bus.Register(bus.Operation{
		ID:          "ai.review_candidate",
		Domain:      "ai",
		Summary:     "调用内置 AI 裁决订阅灰区候选资源（可选直接应用通过/拒绝）",
		Perm:        bus.PermRun,
		InputSchema: json.RawMessage(`{"type":"object","required":["candidateId"],"properties":{"candidateId":{"type":"string"},"apply":{"type":"boolean"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				CandidateID string `json:"candidateId"`
				Apply       bool   `json:"apply"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			if strings.TrimSpace(in.CandidateID) == "" {
				return nil, fmt.Errorf("candidateId 不能为空")
			}
			cand, err := s.DB.GetSubscriptionCandidate(in.CandidateID)
			if err != nil {
				return nil, fmt.Errorf("未找到订阅候选：%s", in.CandidateID)
			}
			subItem, err := s.DB.GetSubscription(cand.SubscriptionID)
			if err != nil {
				return nil, fmt.Errorf("未找到所属订阅：%s", cand.SubscriptionID)
			}
			sys, err := s.DB.GetSystemSettings()
			if err != nil {
				return nil, err
			}
			season := subItem.SeasonNum
			if season <= 0 {
				season = 1
			}
			ruleSummary := fmt.Sprintf("分辨率=%s 画质=%s 特效=%s 仅中文=%t 最低画质=%s",
				subItem.Resolution, subItem.Quality, subItem.Effect, subItem.ZhOnly, subItem.MinQuality)
			res, err := engine.ReviewSubscriptionCandidateWithAI(
				ctx, s.DB, sys, subItem.Title, season, subItem.MediaType,
				ruleSummary, cand.Title, cand.Kind, cand.Origin, cand.Episodes,
			)
			if err != nil {
				return nil, err
			}
			applied := false
			if in.Apply && s.SubEngine != nil {
				switch res.Decision {
				case "approve":
					if err := s.SubEngine.ApproveCandidate(ctx, cand.ID, "AI 裁决通过："+res.Reason); err != nil {
						return nil, err
					}
					applied = true
				case "reject":
					if err := s.SubEngine.RejectCandidate(cand.ID, "AI 裁决拒绝："+res.Reason); err != nil {
						return nil, err
					}
					applied = true
				}
				if applied {
					_, _ = s.DB.RecordAuditAndUndo(p.Name, p.Kind, "订阅引擎", fmt.Sprintf("AI 裁决候选「%s」：%s", cand.Title, res.Decision), "ai.review_candidate", nil)
				}
			}
			return map[string]any{
				"candidateId": cand.ID,
				"decision":    res.Decision,
				"confidence":  res.Confidence,
				"reason":      res.Reason,
				"applied":     applied,
			}, nil
		},
	})

	s.Bus.Register(bus.Operation{
		ID:          "metadata.scrape",
		Domain:      "media",
		Summary:     "对指定存储目录执行完整影视元数据刮削（四层 NFO + 海报/背景/Logo/剧照，支持内置 AI 兜底）",
		Perm:        bus.PermClean,
		InputSchema: json.RawMessage(`{"type":"object","required":["storageId","path"],"properties":{"storageId":{"type":"string"},"path":{"type":"string"},"outStorageId":{"type":"string"},"outPath":{"type":"string"},"source":{"type":"string","enum":["tmdb","bangumi","douban","hybrid"]},"lang":{"type":"string"},"keepExisting":{"type":"boolean"},"useAi":{"type":"boolean"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				StorageID    string `json:"storageId"`
				Path         string `json:"path"`
				OutStorageID string `json:"outStorageId"`
				OutPath      string `json:"outPath"`
				Source       string `json:"source"`
				Lang         string `json:"lang"`
				KeepExisting *bool  `json:"keepExisting"`
				UseAI        *bool  `json:"useAi"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			inPath, perr := storage.ValidateRemotePath(in.Path, true)
			if perr != nil {
				return nil, fmt.Errorf("path 非法：%w", perr)
			}
			in.Path = inPath
			srcDrv, _, err := s.openStorageDriverByID(in.StorageID)
			if err != nil {
				return nil, err
			}
			dstDrv := srcDrv
			outPath := strings.TrimSpace(in.OutPath)
			if outPath == "" {
				outPath = strings.TrimSpace(in.Path)
			} else {
				op, operr := storage.ValidateRemotePath(outPath, true)
				if operr != nil {
					return nil, fmt.Errorf("outPath 非法：%w", operr)
				}
				outPath = op
			}
			if strings.TrimSpace(in.OutStorageID) != "" && strings.TrimSpace(in.OutStorageID) != strings.TrimSpace(in.StorageID) {
				d, _, derr := s.openStorageDriverByID(in.OutStorageID)
				if derr != nil {
					return nil, derr
				}
				dstDrv = d
			}
			scrapePlug, hasPlug := s.findGlobalPlugin("ext_scrape")
			if hasPlug && !scrapePlug.Enabled {
				return nil, fmt.Errorf("「元数据管理」已停用，请先在「设置 → 元数据」或插件页启用")
			}
			cfg := clonePluginConfig(scrapePlug.Config)
			if s := strings.TrimSpace(in.Source); s != "" {
				cfg["source"] = s
			}
			if l := strings.TrimSpace(in.Lang); l != "" {
				cfg["lang"] = l
			}
			if in.KeepExisting != nil {
				cfg["keepExisting"] = *in.KeepExisting
			}
			if in.UseAI != nil {
				cfg["aiScrape"] = *in.UseAI
			}
			sys, _ := s.DB.GetSystemSettings()
			okCnt, skipCnt, failCnt := engine.RunMetadataScrape(ctx, s.DB, srcDrv, in.Path, dstDrv, outPath, sys, cfg, store.FilterOptions{}, engine.ResolvedPlugin{}, nil)
			if outSID := strings.TrimSpace(in.OutStorageID); outSID != "" {
				s.invalidateFSListCache(outSID)
			} else {
				s.invalidateFSListCache(in.StorageID)
			}
			_, _ = s.DB.RecordAuditAndUndo(p.Name, p.Kind, "元数据管理", fmt.Sprintf("执行元数据刮削「%s」（成功 %d / 跳过 %d / 失败 %d）", in.Path, okCnt, skipCnt, failCnt), "metadata.scrape", nil)
			return map[string]any{"scraped": okCnt, "skipped": skipCnt, "failed": failCnt}, nil
		},
	})

	s.Bus.Register(bus.Operation{
		ID:          "strm.generate",
		Domain:      "media",
		Summary:     "独立单次将云盘目录生成为本地 .strm 文件（不创建临时工作流，可选顺手本地刮削与刷新媒体库）",
		Perm:        bus.PermRun,
		InputSchema: json.RawMessage(`{"type":"object","required":["storageId","path","outStorageId","outPath"],"properties":{"storageId":{"type":"string"},"path":{"type":"string"},"outStorageId":{"type":"string"},"outPath":{"type":"string"},"format":{"type":"string","enum":["fileid","path","direct","custom"]},"overwrite":{"type":"boolean"},"scrapeLocal":{"type":"boolean"},"refreshMedia":{"type":"boolean"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				StorageID    string `json:"storageId"`
				Path         string `json:"path"`
				OutStorageID string `json:"outStorageId"`
				OutPath      string `json:"outPath"`
				Format       string `json:"format"`
				Overwrite    bool   `json:"overwrite"`
				ScrapeLocal  bool   `json:"scrapeLocal"`
				RefreshMedia bool   `json:"refreshMedia"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			inPath, perr := storage.ValidateRemotePath(in.Path, true)
			if perr != nil {
				return nil, fmt.Errorf("path 非法：%w", perr)
			}
			outPath, oerr := storage.ValidateRemotePath(in.OutPath, true)
			if oerr != nil {
				return nil, fmt.Errorf("outPath 非法：%w", oerr)
			}
			srcSt, err := s.DB.GetStorage(strings.TrimSpace(in.StorageID), false)
			if err != nil {
				return nil, fmt.Errorf("源存储不存在：%s", in.StorageID)
			}
			dstSt, err := s.DB.GetStorage(strings.TrimSpace(in.OutStorageID), false)
			if err != nil {
				return nil, fmt.Errorf("目标存储不存在：%s", in.OutStorageID)
			}
			srcDrv, _, err := s.openStorageDriverByID(srcSt.ID)
			if err != nil {
				return nil, err
			}
			dstDrv, _, err := s.openStorageDriverByID(dstSt.ID)
			if err != nil {
				return nil, err
			}
			if s.Runner == nil {
				return nil, fmt.Errorf("STRM 执行引擎未初始化")
			}
			stats := s.Runner.GenerateStrmOneShot(ctx, srcSt, srcDrv, inPath, dstSt, dstDrv, outPath, in.Format, in.Overwrite)
			scrapedCnt := 0
			if in.ScrapeLocal && storage.CapabilitiesOf(dstDrv).CanWrite {
				if scrapeEnabled, scrapeCfg := s.getScrapePluginConfig(); scrapeEnabled {
					sys, _ := s.DB.GetSystemSettings()
					parentDir := normalizeVirtualDir(path.Dir(outPath))
					okCnt, _, _ := engine.RunMetadataScrapeScoped(ctx, s.DB, dstDrv, outPath, parentDir, dstDrv, parentDir, sys, scrapeCfg, store.FilterOptions{}, engine.ResolvedPlugin{}, nil)
					scrapedCnt = okCnt
				}
			}
			refreshed := 0
			if in.RefreshMedia {
				if servers, serr := s.DB.ListMediaServers(); serr == nil {
					for _, ms := range servers {
						if !ms.AutoRefresh || strings.TrimSpace(ms.Host) == "" {
							continue
						}
						if rerr := engine.TriggerMediaServerRefresh(ctx, ms, outPath); rerr == nil {
							refreshed++
						}
					}
				}
			}
			s.invalidateFSListCache(dstSt.ID)
			_, _ = s.DB.RecordAuditAndUndo(p.Name, p.Kind, "STRM 生成", fmt.Sprintf("单次生成 STRM「%s → %s」（成功 %d / 跳过 %d / 失败 %d）", inPath, outPath, stats.Created, stats.Skipped, stats.Failed), "strm.generate", nil)
			return map[string]any{
				"created":          stats.Created,
				"skipped":          stats.Skipped,
				"failed":           stats.Failed,
				"scraped":          scrapedCnt,
				"refreshedServers": refreshed,
				"outPath":          outPath,
			}, nil
		},
	})

	s.Bus.Register(bus.Operation{
		ID:          "metadata.complete",
		Domain:      "media",
		Summary:     "对指定存储目录执行刮削补全（补缺 NFO/海报/Logo/剧照及外文分集翻译兜底）",
		Perm:        bus.PermClean,
		InputSchema: json.RawMessage(`{"type":"object","required":["storageId","path"],"properties":{"storageId":{"type":"string"},"path":{"type":"string"},"source":{"type":"string","enum":["tmdb","bangumi","douban","hybrid"]},"lang":{"type":"string"},"fillNfo":{"type":"boolean"},"fillPoster":{"type":"boolean"},"fillMissingFields":{"type":"boolean"},"useAi":{"type":"boolean"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				StorageID         string `json:"storageId"`
				Path              string `json:"path"`
				Source            string `json:"source"`
				Lang              string `json:"lang"`
				FillNFO           *bool  `json:"fillNfo"`
				FillPoster        *bool  `json:"fillPoster"`
				FillMissingFields *bool  `json:"fillMissingFields"`
				UseAI             *bool  `json:"useAi"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			inPath, perr := storage.ValidateRemotePath(in.Path, true)
			if perr != nil {
				return nil, fmt.Errorf("path 非法：%w", perr)
			}
			in.Path = inPath
			drv, _, err := s.openStorageDriverByID(in.StorageID)
			if err != nil {
				return nil, err
			}
			compPlug, hasComp := s.findGlobalPlugin("ext_complete")
			if hasComp && !compPlug.Enabled {
				return nil, fmt.Errorf("「刮削补全」已停用，请先启用")
			}
			scrapePlug, _ := s.findGlobalPlugin("ext_scrape")
			cfg := clonePluginConfig(scrapePlug.Config)
			for k, v := range compPlug.Config {
				cfg[k] = v
			}
			if s := strings.TrimSpace(in.Source); s != "" {
				cfg["source"] = s
			}
			if l := strings.TrimSpace(in.Lang); l != "" {
				cfg["lang"] = l
			}
			if in.FillNFO != nil {
				cfg["fillNfo"] = *in.FillNFO
			}
			if in.FillPoster != nil {
				cfg["fillPoster"] = *in.FillPoster
			}
			if in.FillMissingFields != nil {
				cfg["fillMissingFields"] = *in.FillMissingFields
			}
			if in.UseAI != nil {
				cfg["aiFallback"] = *in.UseAI
				cfg["aiScrape"] = *in.UseAI
			}
			sys, _ := s.DB.GetSystemSettings()
			filled, skipped, failed := engine.RunMetadataCompleteWithFilter(ctx, s.DB, drv, in.Path, sys, cfg, store.FilterOptions{}, engine.ResolvedPlugin{}, nil)
			s.invalidateFSListCache(in.StorageID)
			_, _ = s.DB.RecordAuditAndUndo(p.Name, p.Kind, "元数据管理", fmt.Sprintf("执行刮削补全「%s」（补全 %d / 跳过 %d / 失败 %d）", in.Path, filled, skipped, failed), "metadata.complete", nil)
			return map[string]any{"filled": filled, "skipped": skipped, "failed": failed}, nil
		},
	})

	s.Bus.Register(bus.Operation{
		ID:          "metadata.zh",
		Domain:      "media",
		Summary:     "对指定存储目录执行元数据汉化（多级中文回退 + 繁转简 + Bangumi/豆瓣 + 内置 AI 翻译）",
		Perm:        bus.PermClean,
		InputSchema: json.RawMessage(`{"type":"object","required":["storageId","path"],"properties":{"storageId":{"type":"string"},"path":{"type":"string"},"lang":{"type":"string"},"translateTitle":{"type":"boolean"},"translatePlot":{"type":"boolean"},"translateGenre":{"type":"boolean"},"translateTagline":{"type":"boolean"},"onlyNonChinese":{"type":"boolean"},"fallbackBangumi":{"type":"boolean"},"useAi":{"type":"boolean"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				StorageID       string `json:"storageId"`
				Path            string `json:"path"`
				Lang            string `json:"lang"`
				TranslateTitle  *bool  `json:"translateTitle"`
				TranslatePlot   *bool  `json:"translatePlot"`
				TranslateGenre  *bool  `json:"translateGenre"`
				TranslateTag    *bool  `json:"translateTagline"`
				OnlyNonChinese  *bool  `json:"onlyNonChinese"`
				FallbackBangumi *bool  `json:"fallbackBangumi"`
				UseAI           *bool  `json:"useAi"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			inPath, perr := storage.ValidateRemotePath(in.Path, true)
			if perr != nil {
				return nil, fmt.Errorf("path 非法：%w", perr)
			}
			in.Path = inPath
			drv, _, err := s.openStorageDriverByID(in.StorageID)
			if err != nil {
				return nil, err
			}
			zhPlug, hasZh := s.findGlobalPlugin("ext_zh")
			if hasZh && !zhPlug.Enabled {
				return nil, fmt.Errorf("「元数据汉化」已停用，请先启用")
			}
			scrapePlug, _ := s.findGlobalPlugin("ext_scrape")
			cfg := clonePluginConfig(scrapePlug.Config)
			for k, v := range zhPlug.Config {
				cfg[k] = v
			}
			if l := strings.TrimSpace(in.Lang); l != "" {
				cfg["lang"] = l
			}
			if in.TranslateTitle != nil {
				cfg["translateTitle"] = *in.TranslateTitle
			}
			if in.TranslatePlot != nil {
				cfg["translatePlot"] = *in.TranslatePlot
			}
			if in.TranslateGenre != nil {
				cfg["translateGenre"] = *in.TranslateGenre
			}
			if in.TranslateTag != nil {
				cfg["translateTagline"] = *in.TranslateTag
			}
			if in.OnlyNonChinese != nil {
				cfg["onlyNonChinese"] = *in.OnlyNonChinese
			}
			if in.FallbackBangumi != nil {
				cfg["fallbackBangumi"] = *in.FallbackBangumi
			}
			if in.UseAI != nil {
				cfg["aiFallback"] = *in.UseAI
			}
			sys, _ := s.DB.GetSystemSettings()
			updated, skipped, failed := engine.RunMetadataZhWithDBFiltered(ctx, s.DB, drv, in.Path, sys, cfg, store.FilterOptions{}, engine.ResolvedPlugin{}, nil)
			s.invalidateFSListCache(in.StorageID)
			_, _ = s.DB.RecordAuditAndUndo(p.Name, p.Kind, "元数据管理", fmt.Sprintf("执行元数据汉化「%s」（更新 %d / 跳过 %d / 失败 %d）", in.Path, updated, skipped, failed), "metadata.zh", nil)
			return map[string]any{"updated": updated, "skipped": skipped, "failed": failed}, nil
		},
	})

	s.Bus.Register(bus.Operation{
		ID:          "metadata.nfo_read",
		Domain:      "media",
		Summary:     "安全读取并解析指定 .nfo 文件的结构化元数据（含锁定状态与 ID）",
		Perm:        bus.PermRead,
		InputSchema: json.RawMessage(`{"type":"object","required":["storageId","path"],"properties":{"storageId":{"type":"string"},"path":{"type":"string"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				StorageID string `json:"storageId"`
				Path      string `json:"path"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			cleanPath, perr := validateSafeNFOPath(in.Path)
			if perr != nil {
				return nil, perr
			}
			drv, _, err := s.openStorageDriverByID(in.StorageID)
			if err != nil {
				return nil, err
			}
			rc, _, err := drv.OpenRead(ctx, cleanPath)
			if err != nil {
				return nil, err
			}
			data, rerr := io.ReadAll(io.LimitReader(rc, (2<<20)+1))
			_ = rc.Close()
			if rerr != nil {
				return nil, rerr
			}
			if len(data) > 2<<20 {
				return nil, fmt.Errorf("NFO 文件超过 2MB 安全上限")
			}
			parsed := engine.ParseNFOExtended(data)
			return map[string]any{
				"path":          cleanPath,
				"rootTag":       parsed.RootTag,
				"title":         parsed.Title,
				"originalTitle": parsed.OriginalTitle,
				"tagline":       parsed.Tagline,
				"plot":          parsed.Plot,
				"outline":       parsed.Outline,
				"year":          parsed.Year,
				"aired":         parsed.Aired,
				"tmdbId":        parsed.TMDBID,
				"imdbId":        parsed.IMDBID,
				"tvdbId":        parsed.TVDBID,
				"bangumiId":     parsed.BangumiID,
				"season":        parsed.Season,
				"episode":       parsed.Episode,
				"genres":        parsed.Genres,
				"locked":        parsed.Locked,
				"lockedFields":  parsed.LockedFields,
				"unsafeXml":     parsed.UnsafeXML,
			}, nil
		},
	})

	s.Bus.Register(bus.Operation{
		ID:          "metadata.nfo_patch",
		Domain:      "media",
		Summary:     "安全局部修改 .nfo 文件白名单字段与类型汉化（默认尊重锁定标记，支持一键撤销）",
		Perm:        bus.PermClean,
		InputSchema: json.RawMessage(`{"type":"object","required":["storageId","path"],"properties":{"storageId":{"type":"string"},"path":{"type":"string"},"fields":{"type":"object","additionalProperties":{"type":"string"}},"translateGenres":{"type":"boolean"},"respectLocks":{"type":"boolean"}}}`),
		Handler: func(ctx context.Context, p bus.Principal, raw json.RawMessage) (any, error) {
			var in struct {
				StorageID       string            `json:"storageId"`
				Path            string            `json:"path"`
				Fields          map[string]string `json:"fields"`
				TranslateGenres bool              `json:"translateGenres"`
				RespectLocks    *bool             `json:"respectLocks"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			cleanPath, perr := validateSafeNFOPath(in.Path)
			if perr != nil {
				return nil, perr
			}
			patches := make(map[string]string, len(in.Fields))
			for k, v := range in.Fields {
				lk := strings.ToLower(strings.TrimSpace(k))
				if !allowedNFOPatchFields[lk] {
					return nil, fmt.Errorf("不允许修改的 NFO 字段：%s", k)
				}
				patches[lk] = v
			}
			if len(patches) == 0 && !in.TranslateGenres {
				return nil, fmt.Errorf("请至少提供一个待修改字段或开启 translateGenres")
			}
			drv, _, err := s.openStorageDriverByID(in.StorageID)
			if err != nil {
				return nil, err
			}
			rc, _, err := drv.OpenRead(ctx, cleanPath)
			if err != nil {
				return nil, err
			}
			orig, rerr := io.ReadAll(io.LimitReader(rc, (2<<20)+1))
			_ = rc.Close()
			if rerr != nil {
				return nil, rerr
			}
			if len(orig) > 2<<20 {
				return nil, fmt.Errorf("NFO 文件超过 2MB 安全上限")
			}
			parsed := engine.ParseNFOExtended(orig)
			if parsed.UnsafeXML {
				return nil, fmt.Errorf("安全保护：拒绝修改包含异常 XML 声明的 NFO 文件")
			}
			respectLocks := true
			if p.Kind == "human" && in.RespectLocks != nil {
				respectLocks = *in.RespectLocks
			}
			if respectLocks {
				if parsed.Locked {
					return nil, fmt.Errorf("该 NFO 已设置 <lockdata> 锁定，已跳过修改")
				}
				if strings.TrimSpace(parsed.LockedFields) != "" {
					for k := range patches {
						if engine.IsNFOFieldLocked(parsed.LockedFields, k) {
							delete(patches, k)
						}
					}
					if in.TranslateGenres && engine.IsNFOFieldLocked(parsed.LockedFields, "genres") {
						in.TranslateGenres = false
					}
				}
			}
			updatedBytes, changed := engine.PatchNFOFields(orig, patches, in.TranslateGenres)
			if !changed {
				return map[string]any{"updated": false, "path": cleanPath}, nil
			}
			if _, err := drv.WriteStream(ctx, cleanPath, int64(len(updatedBytes)), bytes.NewReader(updatedBytes), true); err != nil {
				return nil, err
			}
			s.invalidateFSListCache(in.StorageID)
			undoPayload := nfoPatchUndoPayload{
				StorageID:       in.StorageID,
				Path:            cleanPath,
				OriginalContent: string(orig),
			}
			auditID, _ := s.DB.RecordAuditAndUndo(p.Name, p.Kind, "元数据管理", fmt.Sprintf("局部更新了 NFO「%s」", cleanPath), "metadata.nfo_patch", undoPayload)
			return map[string]any{"updated": true, "path": cleanPath, "auditId": auditID}, nil
		},
	})

	s.Bus.RegisterRollback("metadata.nfo_patch", func(ctx context.Context, p bus.Principal, entry store.UndoEntry) error {
		var payload nfoPatchUndoPayload
		if err := json.Unmarshal([]byte(entry.PayloadJSON), &payload); err != nil {
			return err
		}
		cleanPath, perr := validateSafeNFOPath(payload.Path)
		if perr != nil {
			return perr
		}
		drv, _, err := s.openStorageDriverByID(payload.StorageID)
		if err != nil {
			return err
		}
		orig := []byte(payload.OriginalContent)
		_, err = drv.WriteStream(ctx, cleanPath, int64(len(orig)), bytes.NewReader(orig), true)
		if err == nil {
			s.invalidateFSListCache(payload.StorageID)
		}
		return err
	})
}
