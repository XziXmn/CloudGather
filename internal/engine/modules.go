package engine

import (
	"fmt"
	"sort"
	"strings"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

// ModuleDescriptor defines one extensible execution module that users can add to a task.
type ModuleDescriptor struct {
	Type          string         `json:"type"`
	Name          string         `json:"name"`
	Short         string         `json:"short"`
	Category      string         `json:"category"` // core | media | notify | cleanup
	CategoryLabel string         `json:"categoryLabel"`
	Desc          string         `json:"desc"`
	Icon          string         `json:"icon"`
	Repeatable    bool           `json:"repeatable"`
	DefaultConfig map[string]any `json:"defaultConfig"`
}

// ModuleCatalog returns all 15 built-in workflow modules with concise labels.
func ModuleCatalog() []ModuleDescriptor {
	return []ModuleDescriptor{
		{
			Type:          "file_sync",
			Name:          "文件同步",
			Short:         "文件同步",
			Category:      "core",
			CategoryLabel: "核心同步",
			Desc:          "将源文件同步到目标存储，支持复制、硬链接与软链接",
			Icon:          "CloudArrowUp",
			DefaultConfig: map[string]any{
				"writeMode":      "copy",
				"ifMissing":      true,
				"ifSizeDiff":     true,
				"ifNewer":        true,
				"forceOverwrite": false,
				"slowMode":       false,
				"threads":        2,
			},
		},
		{
			Type:          "strm_gen",
			Name:          "STRM 生成",
			Short:         "STRM",
			Category:      "core",
			CategoryLabel: "核心同步",
			Desc:          "扫描视频生成 .strm 播放文件，支持目录时间检查与 BDMV 合并",
			Icon:          "FilmStrip",
			DefaultConfig: map[string]any{
				"format":         "fileid",
				"structure":      "tree",
				"updateMode":     "incremental",
				"dirTimeCheck":   true,
				"urlEncode":      true,
				"bdmvMerge":      true,
				"overwrite":      false,
				"compareContent": false,
				"preserveMtime":  false,
				"keepLocalAsset": true,
				"overrideServer": "",
				"customBase":     "",
			},
		},
		{
			Type:          "sidecar_sync",
			Name:          "元数据下载",
			Short:         "元数据下载",
			Category:      "media",
			CategoryLabel: "元数据",
			Desc:          "同步同目录的字幕、海报与 NFO 文件",
			Icon:          "CopySimple",
			DefaultConfig: map[string]any{
				"sub":       true,
				"img":       true,
				"nfo":       true,
				"other":     false,
				"overwrite": false,
			},
		},
		{
			Type:          "metadata_scrape",
			Name:          "自动刮削",
			Short:         "自动刮削",
			Category:      "media",
			CategoryLabel: "元数据",
			Desc:          "完整四层 NFO（movie/tvshow/season/episode）与高清海报、背景、ClearLogo、季海报、单集剧照刮削",
			Icon:          "Sparkle",
			DefaultConfig: map[string]any{
				"source":               "tmdb",
				"lang":                 "zh-CN",
				"imageQuality":         "original",
				"writeNfo":             true,
				"downloadPoster":       true,
				"downloadFanart":       true,
				"downloadClearlogo":    true,
				"downloadSeasonPoster": true,
				"downloadEpisodeThumb": true,
				"keepExisting":         true,
				"maxActors":            "15",
				"concurrency":          "4",
			},
		},
		{
			Type:          "metadata_complete",
			Name:          "刮削补全",
			Short:         "刮削补全",
			Category:      "media",
			CategoryLabel: "元数据",
			Desc:          "复用已有 NFO ID 精准补缺三层 NFO、海报、Logo、剧照与占位标题/空简介",
			Icon:          "FilePlus",
			DefaultConfig: map[string]any{
				"source":            "tmdb",
				"lang":              "zh-CN",
				"fillNfo":           true,
				"fillPoster":        true,
				"fillFanart":        false,
				"fillClearlogo":     true,
				"fillSeasonPoster":  true,
				"fillEpisodeThumb":  true,
				"fillMissingFields": true,
				"concurrency":       "4",
			},
		},
		{
			Type:          "metadata_zh",
			Name:          "元数据汉化",
			Short:         "元数据汉化",
			Category:      "media",
			CategoryLabel: "元数据",
			Desc:          "多级中文回退 + 日文假名检测 + 类型词典 + Bangumi 补全 + 可选 AI 翻译兜底",
			Icon:          "Translate",
			DefaultConfig: map[string]any{
				"lang":             "zh-CN",
				"translateTitle":   true,
				"translatePlot":    true,
				"translateGenre":   true,
				"translateTagline": true,
				"onlyNonChinese":   true,
				"fallbackBangumi":  true,
				"aiFallback":       false,
			},
		},
		{
			Type:          "cover_extract",
			Name:          "封面提取",
			Short:         "封面提取",
			Category:      "media",
			CategoryLabel: "元数据",
			Desc:          "优先获取网盘缩略图，无图时调用 ffmpeg 截帧生成",
			Icon:          "Image",
			DefaultConfig: map[string]any{
				"preferCloudThumb": true,
				"ffmpegFallback":   true,
				"sec":              "12",
				"width":            "640",
				"template":         "{name}.jpg",
			},
		},
		{
			Type:          "strm_rename",
			Name:          "STRM 重命名",
			Short:         "STRM 重命名",
			Category:      "rules",
			CategoryLabel: "命名与规则",
			Desc:          "缩短冗长影视文件名并在末尾追加网盘名称（如 龙门镖局S01E01(123pan).strm）",
			Icon:          "FileCode",
			DefaultConfig: map[string]any{
				"pattern":           "{short}{(,cloud,)}.strm",
				"cloudLabel":        "",
				"maxTitleLen":       "24",
				"stripEnglishAlias": true,
			},
		},
		{
			Type:          "strm_rewrite",
			Name:          "链接替换",
			Short:         "链接替换",
			Category:      "rules",
			CategoryLabel: "命名与规则",
			Desc:          "签名前替换 STRM 中的域名或路径片段，支持正则",
			Icon:          "ArrowsLeftRight",
			DefaultConfig: map[string]any{
				"from":  "",
				"to":    "",
				"regex": false,
			},
		},
		{
			Type:          "iso_compat",
			Name:          "ISO 兼容",
			Short:         "ISO 兼容",
			Category:      "rules",
			CategoryLabel: "命名与规则",
			Desc:          "蓝光原盘输出 .iso.strm 并避开查询参数干扰 Infuse",
			Icon:          "Disc",
			DefaultConfig: map[string]any{
				"suffix":         ".iso.strm",
				"stripSignQuery": true,
			},
		},
		{
			Type:          "filename_fix",
			Name:          "文件名修正",
			Short:         "文件名修正",
			Category:      "rules",
			CategoryLabel: "命名与规则",
			Desc:          "清理非法字符并支持 230 字节超长截断",
			Icon:          "TextAa",
			DefaultConfig: map[string]any{
				"replace":        "_",
				"trim":           true,
				"compatTruncate": true,
			},
		},
		{
			Type:          "keyword_filter",
			Name:          "关键词过滤",
			Short:         "关键词过滤",
			Category:      "rules",
			CategoryLabel: "命名与规则",
			Desc:          "按关键词或正则排除或仅保留匹配的文件和目录",
			Icon:          "Funnel",
			DefaultConfig: map[string]any{
				"mode":     "exclude",
				"words":    "预告片, 花絮, Sample, 广告",
				"useRegex": false,
			},
		},
		{
			Type:          "rate_limit",
			Name:          "请求限速",
			Short:         "请求限速",
			Category:      "rules",
			CategoryLabel: "命名与规则",
			Desc:          "扫描与下载间加入随机延时，降低网盘风控",
			Icon:          "Timer",
			DefaultConfig: map[string]any{
				"minMs": "180",
				"maxMs": "420",
			},
		},
		{
			Type:          "media_refresh",
			Name:          "自动刷新",
			Short:         "自动刷新",
			Category:      "notify",
			CategoryLabel: "后置与清理",
			Desc:          "完成后通知飞牛影视 / Emby / Jellyfin / Plex 刷新",
			Icon:          "ArrowsClockwise",
			DefaultConfig: map[string]any{
				"mode":         "targeted",
				"onlyOnChange": true,
				"servers":      []string{"飞牛影视"},
			},
		},
		{
			Type:          "source_cleanup",
			Name:          "延迟清理",
			Short:         "延迟清理",
			Category:      "notify",
			CategoryLabel: "后置与清理",
			Desc:          "同步确认后将源文件加入待清理队列，到期双重校验删除",
			Icon:          "Broom",
			DefaultConfig: map[string]any{
				"cleanDays":           7,
				"cleanBase":           "synced",
				"removeEmptyParent":   true,
				"maxParentDepth":      2,
				"forceRemoveNonEmpty": false,
			},
		},
	}
}

// NormalizePipelineModules returns a sorted list of TaskModules for a pipeline.
// If the pipeline was created with legacy Steps only, it synthesizes equivalent modules seamlessly.
func NormalizePipelineModules(p store.Pipeline) []store.TaskModule {
	if len(p.Modules) > 0 {
		out := make([]store.TaskModule, len(p.Modules))
		copy(out, p.Modules)
		sort.SliceStable(out, func(i, j int) bool { return out[i].Order < out[j].Order })
		for i := range out {
			out[i].Order = i
			if out[i].ID == "" {
				out[i].ID = fmt.Sprintf("mod_%s_%d", out[i].Type, i+1)
			}
			if out[i].Config == nil {
				out[i].Config = map[string]any{}
			}
		}
		return out
	}

	var mods []store.TaskModule
	add := func(mType string, cfg map[string]any) {
		mods = append(mods, store.TaskModule{
			ID:      fmt.Sprintf("mod_%s_%d", mType, len(mods)+1),
			Type:    mType,
			Enabled: true,
			Order:   len(mods),
			Config:  cfg,
		})
	}
	hasStep := func(s string) bool {
		for _, x := range p.Steps {
			if x == s {
				return true
			}
		}
		return false
	}
	if hasStep("backup") {
		add("file_sync", map[string]any{
			"writeMode":      p.Backup.WriteMode,
			"ifMissing":      p.Backup.IfMissing,
			"ifSizeDiff":     p.Backup.IfSizeDiff,
			"ifNewer":        p.Backup.IfNewer,
			"forceOverwrite": p.Backup.ForceOverwrite,
			"slowMode":       p.Backup.SlowMode,
			"threads":        p.Backup.Threads,
		})
	}
	if hasStep("strm") {
		updateMode := p.Strm.UpdateMode
		if updateMode == "" {
			if p.Strm.SyncDeleteCloud {
				updateMode = "sync"
			} else {
				updateMode = "incremental"
			}
		}
		add("strm_gen", map[string]any{
			"format":         p.Strm.Format,
			"customBase":     p.Strm.CustomBase,
			"overrideServer": p.Strm.OverrideServer,
			"structure":      p.Strm.Structure,
			"updateMode":     updateMode,
			"dirTimeCheck":   p.Strm.DirTimeCheck,
			"urlEncode":      p.Strm.URLEncode,
			"bdmvMerge":      p.Strm.BDMVMerge,
			"overwrite":      p.Strm.Overwrite,
			"keepLocalAsset": p.Strm.KeepLocalAsset || p.Strm.KeepLocal,
		})
		if p.Strm.Sub || p.Strm.Img || p.Strm.Nfo || p.Strm.Other {
			add("sidecar_sync", map[string]any{
				"sub":       p.Strm.Sub,
				"img":       p.Strm.Img,
				"nfo":       p.Strm.Nfo,
				"other":     p.Strm.Other,
				"overwrite": p.Strm.Overwrite,
			})
		}
	}
	if hasStep("metadata") {
		add("metadata_scrape", map[string]any{
			"source":         p.Metadata.Source,
			"lang":           p.Metadata.Lang,
			"writeNfo":       p.Metadata.WriteNfo,
			"downloadPoster": p.Metadata.DownloadPoster,
			"keepExisting":   p.Metadata.KeepExisting,
		})
	}
	if hasStep("refresh") {
		add("media_refresh", map[string]any{
			"mode":    p.Refresh.Mode,
			"servers": p.Refresh.Servers,
		})
	}
	if hasStep("backup") && p.Backup.CleanEnabled {
		add("source_cleanup", map[string]any{
			"cleanDays":           p.Backup.CleanDays,
			"cleanBase":           p.Backup.CleanBase,
			"removeEmptyParent":   p.Backup.RemoveEmptyParent,
			"maxParentDepth":      p.Backup.MaxParentDepth,
			"forceRemoveNonEmpty": p.Backup.ForceRemoveNonEmpty,
		})
	}
	if len(mods) == 0 {
		add("strm_gen", map[string]any{"format": "fileid", "structure": "tree", "updateMode": "incremental"})
	}
	return mods
}

// HasModule reports whether a normalized module list contains an enabled module of the given type.
func HasModule(mods []store.TaskModule, mType string) (store.TaskModule, bool) {
	for _, m := range mods {
		if m.Enabled && m.Type == mType {
			return m, true
		}
	}
	return store.TaskModule{}, false
}

var ActionNodeTypes = map[string]bool{
	"file_sync":         true,
	"strm_gen":          true,
	"metadata_scrape":   true,
	"metadata_complete": true,
	"metadata_zh":       true,
	"media_refresh":     true,
}

func cloneMap(src map[string]any) map[string]any {
	out := make(map[string]any, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

// NormalizePipelineWorkflow returns the canonical Workflow v2 spec for a pipeline.
// Legacy pipelines (Modules/Steps + Src/Mid/Dst) are projected losslessly into chained nodes & modifiers.
func NormalizePipelineWorkflow(p store.Pipeline) store.WorkflowSpec {
	if p.Workflow != nil && len(p.Workflow.Nodes) > 0 {
		nodes := make([]store.WorkflowNode, 0, len(p.Workflow.Nodes))
		for i, n := range p.Workflow.Nodes {
			if n.Type == "" {
				continue
			}
			if n.ID == "" {
				n.ID = fmt.Sprintf("node_%s_%d", n.Type, i+1)
			}
			if n.Config == nil {
				n.Config = map[string]any{}
			}
			for j := range n.Modifiers {
				if n.Modifiers[j].ID == "" {
					n.Modifiers[j].ID = fmt.Sprintf("mod_%s_%d_%d", n.Modifiers[j].Type, i+1, j+1)
				}
				if n.Modifiers[j].Config == nil {
					n.Modifiers[j].Config = map[string]any{}
				}
			}
			nodes = append(nodes, n)
		}
		if len(nodes) > 0 {
			return store.WorkflowSpec{Version: 2, Nodes: nodes}
		}
	}

	mods := NormalizePipelineModules(p)
	var actions []store.TaskModule
	var extras []store.TaskModule
	for _, m := range mods {
		if ActionNodeTypes[m.Type] {
			actions = append(actions, m)
		} else {
			extras = append(extras, m)
		}
	}

	hasBackup := false
	hasStrm := false
	for _, a := range actions {
		if a.Enabled && a.Type == "file_sync" {
			hasBackup = true
		}
		if a.Enabled && a.Type == "strm_gen" {
			hasStrm = true
		}
	}

	nodes := make([]store.WorkflowNode, 0, len(actions))
	firstSyncIdx := -1
	firstStrmIdx := -1
	for i, a := range actions {
		n := store.WorkflowNode{
			ID:      a.ID,
			Type:    a.Type,
			Enabled: a.Enabled,
			Config:  cloneMap(a.Config),
		}
		if n.ID == "" {
			n.ID = fmt.Sprintf("node_%s_%d", a.Type, i+1)
		}
		switch a.Type {
		case "file_sync":
			n.Input = &store.WorkflowEndpoint{Mode: "explicit", StorageID: p.SrcStorage, Path: p.SrcPath}
			if hasStrm && p.MidStorage != "" {
				n.Output = &store.WorkflowEndpoint{Mode: "explicit", StorageID: p.MidStorage, Path: p.MidPath}
			} else {
				n.Output = &store.WorkflowEndpoint{Mode: "explicit", StorageID: p.DstStorage, Path: p.DstPath}
			}
			if firstSyncIdx < 0 {
				firstSyncIdx = len(nodes)
			}
		case "strm_gen":
			if hasBackup && firstSyncIdx >= 0 && strings.TrimSpace(p.MidStorage) != "" {
				n.Input = &store.WorkflowEndpoint{Mode: "prev"}
			} else {
				n.Input = &store.WorkflowEndpoint{Mode: "explicit", StorageID: p.SrcStorage, Path: p.SrcPath}
			}
			n.Output = &store.WorkflowEndpoint{Mode: "explicit", StorageID: p.DstStorage, Path: p.DstPath}
			if firstStrmIdx < 0 {
				firstStrmIdx = len(nodes)
			}
		case "metadata_scrape":
			if len(nodes) > 0 {
				n.Input = &store.WorkflowEndpoint{Mode: "prev"}
			} else {
				n.Input = &store.WorkflowEndpoint{Mode: "explicit", StorageID: p.SrcStorage, Path: p.SrcPath}
			}
			n.Output = &store.WorkflowEndpoint{Mode: "explicit", StorageID: p.DstStorage, Path: p.DstPath}
		case "metadata_complete", "metadata_zh":
			if len(nodes) > 0 {
				n.Input = &store.WorkflowEndpoint{Mode: "prev"}
				n.Output = &store.WorkflowEndpoint{Mode: "prev"}
			} else {
				n.Input = &store.WorkflowEndpoint{Mode: "explicit", StorageID: p.DstStorage, Path: p.DstPath}
				n.Output = &store.WorkflowEndpoint{Mode: "explicit", StorageID: p.DstStorage, Path: p.DstPath}
			}
		case "media_refresh":
			n.Input = &store.WorkflowEndpoint{Mode: "prev"}
		}
		nodes = append(nodes, n)
	}

	// Attach rule/sidecar modifiers cleanly onto their owning action nodes.
	for _, ex := range extras {
		mod := store.WorkflowModifier{
			ID:      ex.ID,
			Type:    ex.Type,
			Enabled: ex.Enabled,
			Config:  cloneMap(ex.Config),
		}
		switch ex.Type {
		case "source_cleanup":
			if firstSyncIdx >= 0 {
				nodes[firstSyncIdx].Modifiers = append(nodes[firstSyncIdx].Modifiers, mod)
			}
		case "sidecar_sync", "cover_extract", "strm_rename", "strm_rewrite", "iso_compat":
			if firstStrmIdx >= 0 {
				nodes[firstStrmIdx].Modifiers = append(nodes[firstStrmIdx].Modifiers, mod)
			}
		default:
			// Shared rules (filename_fix / keyword_filter / rate_limit) apply to BOTH file_sync and strm_gen when present.
			if firstSyncIdx >= 0 {
				syncMod := mod
				syncMod.Config = cloneMap(ex.Config)
				nodes[firstSyncIdx].Modifiers = append(nodes[firstSyncIdx].Modifiers, syncMod)
			}
			if firstStrmIdx >= 0 {
				nodes[firstStrmIdx].Modifiers = append(nodes[firstStrmIdx].Modifiers, mod)
			}
		}
	}

	if len(nodes) == 0 {
		nodes = append(nodes, store.WorkflowNode{
			ID:      "node_strm_gen_1",
			Type:    "strm_gen",
			Enabled: true,
			Input:   &store.WorkflowEndpoint{Mode: "explicit", StorageID: p.SrcStorage, Path: p.SrcPath},
			Output:  &store.WorkflowEndpoint{Mode: "explicit", StorageID: p.DstStorage, Path: p.DstPath},
			Config:  map[string]any{"format": "fileid", "structure": "tree", "updateMode": "incremental"},
		})
	}
	return store.WorkflowSpec{Version: 2, Nodes: nodes}
}

// SyncLegacyFieldsFromWorkflow projects a v2 WorkflowSpec back onto Src/Mid/Dst, Modules, and Steps
// so task overview cards, webhooks, and legacy REST clients stay 100% consistent.
func SyncLegacyFieldsFromWorkflow(p *store.Pipeline) {
	if p.Workflow == nil || len(p.Workflow.Nodes) == 0 {
		return
	}
	wf := NormalizePipelineWorkflow(*p)
	p.Workflow = &wf

	mods := make([]store.TaskModule, 0)
	stepsSet := make(map[string]bool)
	var firstIn, lastOut, midOut *store.WorkflowEndpoint
	hasBackup, hasStrm := false, false
	for _, n := range wf.Nodes {
		if n.Enabled && n.Type == "file_sync" {
			hasBackup = true
		}
		if n.Enabled && n.Type == "strm_gen" {
			hasStrm = true
		}
	}

	for _, n := range wf.Nodes {
		if n.Enabled {
			if firstIn == nil && n.Input != nil && n.Input.Mode != "prev" && n.Input.StorageID != "" {
				cp := *n.Input
				firstIn = &cp
			}
			if n.Output != nil && n.Output.Mode != "prev" && n.Output.StorageID != "" {
				cp := *n.Output
				lastOut = &cp
				if hasBackup && hasStrm && n.Type == "file_sync" && midOut == nil {
					midOut = &cp
				}
			}
			switch n.Type {
			case "file_sync":
				stepsSet["backup"] = true
				if wm := cfgStr(n.Config, "writeMode", ""); wm != "" {
					p.Backup.WriteMode = wm
				}
				if _, ok := n.Config["ifMissing"]; ok {
					p.Backup.IfMissing = cfgBool(n.Config, "ifMissing", p.Backup.IfMissing)
				}
				if _, ok := n.Config["ifSizeDiff"]; ok {
					p.Backup.IfSizeDiff = cfgBool(n.Config, "ifSizeDiff", p.Backup.IfSizeDiff)
				}
				if _, ok := n.Config["ifNewer"]; ok {
					p.Backup.IfNewer = cfgBool(n.Config, "ifNewer", p.Backup.IfNewer)
				}
				if _, ok := n.Config["forceOverwrite"]; ok {
					p.Backup.ForceOverwrite = cfgBool(n.Config, "forceOverwrite", p.Backup.ForceOverwrite)
				}
				if _, ok := n.Config["slowMode"]; ok {
					p.Backup.SlowMode = cfgBool(n.Config, "slowMode", p.Backup.SlowMode)
				}
				if th := cfgInt(n.Config, "threads", 0); th > 0 {
					p.Backup.Threads = th
				}
			case "strm_gen":
				stepsSet["strm"] = true
				if f := cfgStr(n.Config, "format", ""); f != "" {
					p.Strm.Format = f
				}
				if cb, ok := n.Config["customBase"].(string); ok {
					p.Strm.CustomBase = cb
				}
				if osrv, ok := n.Config["overrideServer"].(string); ok {
					p.Strm.OverrideServer = osrv
				}
				if um := cfgStr(n.Config, "updateMode", ""); um != "" {
					p.Strm.UpdateMode = um
					p.Strm.SyncDeleteCloud = (um == "sync")
				}
				if st := cfgStr(n.Config, "structure", ""); st != "" {
					p.Strm.Structure = st
				}
				if _, ok := n.Config["dirTimeCheck"]; ok {
					p.Strm.DirTimeCheck = cfgBool(n.Config, "dirTimeCheck", p.Strm.DirTimeCheck)
				}
				if _, ok := n.Config["urlEncode"]; ok {
					p.Strm.URLEncode = cfgBool(n.Config, "urlEncode", p.Strm.URLEncode)
				}
				if _, ok := n.Config["bdmvMerge"]; ok {
					p.Strm.BDMVMerge = cfgBool(n.Config, "bdmvMerge", p.Strm.BDMVMerge)
				}
				if _, ok := n.Config["overwrite"]; ok {
					p.Strm.Overwrite = cfgBool(n.Config, "overwrite", p.Strm.Overwrite)
				}
				if _, ok := n.Config["compareContent"]; ok {
					p.Strm.CompareContent = cfgBool(n.Config, "compareContent", p.Strm.CompareContent)
				}
				if _, ok := n.Config["preserveMtime"]; ok {
					p.Strm.PreserveMtime = cfgBool(n.Config, "preserveMtime", p.Strm.PreserveMtime)
				}
				if _, ok := n.Config["keepLocalAsset"]; ok {
					p.Strm.KeepLocalAsset = cfgBool(n.Config, "keepLocalAsset", p.Strm.KeepLocalAsset)
					p.Strm.KeepLocal = p.Strm.KeepLocalAsset
				}
			case "metadata_scrape":
				stepsSet["metadata"] = true
				if src := cfgStr(n.Config, "source", ""); src != "" {
					p.Metadata.Source = src
				}
				if lang := cfgStr(n.Config, "lang", ""); lang != "" {
					p.Metadata.Lang = lang
				}
				if _, ok := n.Config["writeNfo"]; ok {
					p.Metadata.WriteNfo = cfgBool(n.Config, "writeNfo", p.Metadata.WriteNfo)
				}
				if _, ok := n.Config["downloadPoster"]; ok {
					p.Metadata.DownloadPoster = cfgBool(n.Config, "downloadPoster", p.Metadata.DownloadPoster)
				}
				if _, ok := n.Config["keepExisting"]; ok {
					p.Metadata.KeepExisting = cfgBool(n.Config, "keepExisting", p.Metadata.KeepExisting)
				}
			case "metadata_complete", "metadata_zh":
				stepsSet["metadata"] = true
			case "media_refresh":
				stepsSet["refresh"] = true
				var srvs []string
				hasSrvs := false
				switch rawSrv := n.Config["servers"].(type) {
				case []any:
					hasSrvs = true
					for _, x := range rawSrv {
						if s, ok := x.(string); ok && strings.TrimSpace(s) != "" {
							srvs = append(srvs, s)
						}
					}
				case []string:
					hasSrvs = true
					for _, s := range rawSrv {
						if strings.TrimSpace(s) != "" {
							srvs = append(srvs, s)
						}
					}
				}
				if hasSrvs {
					p.Refresh.Servers = srvs
					if len(srvs) > 0 {
						p.MediaServer = srvs[0]
					}
				}
				if m := cfgStr(n.Config, "mode", ""); m != "" {
					p.Refresh.Mode = m
				}
				if _, ok := n.Config["onlyOnChange"]; ok {
					// Preserved on node.Config & Modules[].Config for runtime execution.
				}
			}
		}
		mods = append(mods, store.TaskModule{
			ID:      n.ID,
			Type:    n.Type,
			Enabled: n.Enabled,
			Order:   len(mods),
			Config:  cloneMap(n.Config),
		})
		for _, m := range n.Modifiers {
			mods = append(mods, store.TaskModule{
				ID:      m.ID,
				Type:    m.Type,
				Enabled: m.Enabled,
				Order:   len(mods),
				Config:  cloneMap(m.Config),
			})
		}
	}

	if firstIn != nil {
		p.SrcStorage = firstIn.StorageID
		p.SrcPath = firstIn.Path
	}
	if lastOut != nil {
		p.DstStorage = lastOut.StorageID
		p.DstPath = lastOut.Path
	} else if firstIn != nil {
		p.DstStorage = firstIn.StorageID
		p.DstPath = firstIn.Path
	}
	if midOut != nil {
		p.MidStorage = midOut.StorageID
		p.MidPath = midOut.Path
	}
	if p.SrcStorage == "" && p.DstStorage != "" {
		p.SrcStorage = p.DstStorage
		p.SrcPath = p.DstPath
	}
	p.Modules = mods
	steps := make([]string, 0, 4)
	for _, s := range []string{"backup", "strm", "metadata", "refresh"} {
		if stepsSet[s] {
			steps = append(steps, s)
		}
	}
	if len(steps) == 0 {
		steps = []string{"strm"}
	}
	p.Steps = steps
}

// WorkflowSchemaSpec returns the self-describing Workflow JSON v2 schema for AI/MCP clients.
func WorkflowSchemaSpec() map[string]any {
	return map[string]any{
		"version":     2,
		"description": "Cirro Workflow JSON v2：每个动作节点自带 input/output（下游可设 mode='prev' 承接上一步输出），规则与附属能力作为节点 modifiers 挂载。",
		"actionNodes": []string{"file_sync", "strm_gen", "metadata_scrape", "metadata_complete", "metadata_zh", "media_refresh"},
		"modifiersByNode": map[string][]string{
			"file_sync":         {"source_cleanup", "filename_fix", "keyword_filter", "rate_limit"},
			"strm_gen":          {"sidecar_sync", "cover_extract", "strm_rename", "strm_rewrite", "iso_compat", "filename_fix", "keyword_filter", "rate_limit"},
			"metadata_scrape":   {},
			"metadata_complete": {},
			"metadata_zh":       {},
			"media_refresh":     {},
		},
		"endpointSchema": map[string]any{
			"mode":      "explicit | prev",
			"storageId": "存储连接 ID（mode=explicit 时必填）",
			"path":      "存储内路径（如 /电影 或 /strm/电影）",
		},
		"catalog": ModuleCatalog(),
		"examples": []map[string]any{
			{
				"name": "网盘 STRM 入库",
				"workflow": map[string]any{
					"version": 2,
					"nodes": []map[string]any{
						{
							"id": "n1", "type": "strm_gen", "enabled": true,
							"input":  map[string]any{"mode": "explicit", "storageId": "st_123", "path": "/电影"},
							"output": map[string]any{"mode": "explicit", "storageId": "local-default", "path": "/strm/电影"},
							"config": map[string]any{"format": "fileid", "structure": "tree", "updateMode": "incremental"},
							"modifiers": []map[string]any{
								{"id": "m1", "type": "sidecar_sync", "enabled": true, "config": map[string]any{"sub": true, "img": true, "nfo": true}},
							},
						},
						{
							"id": "n2", "type": "media_refresh", "enabled": true,
							"input":  map[string]any{"mode": "prev"},
							"config": map[string]any{"mode": "targeted", "servers": []string{"Emby"}},
						},
					},
				},
			},
			{
				"name": "本地库补全 + 汉化 + 刷新",
				"workflow": map[string]any{
					"version": 2,
					"nodes": []map[string]any{
						{
							"id": "n1", "type": "metadata_complete", "enabled": true,
							"input":  map[string]any{"mode": "explicit", "storageId": "local-default", "path": "/strm/电影"},
							"output": map[string]any{"mode": "prev"},
							"config": map[string]any{"source": "tmdb", "lang": "zh-CN", "fillNfo": true, "fillPoster": true},
						},
						{
							"id": "n2", "type": "metadata_zh", "enabled": true,
							"input":  map[string]any{"mode": "prev"},
							"output": map[string]any{"mode": "prev"},
							"config": map[string]any{"lang": "zh-CN", "translateTitle": true, "translatePlot": true, "onlyNonChinese": true},
						},
						{
							"id": "n3", "type": "media_refresh", "enabled": true,
							"input":  map[string]any{"mode": "prev"},
							"config": map[string]any{"mode": "targeted", "servers": []string{"飞牛影视"}},
						},
					},
				},
			},
		},
	}
}
