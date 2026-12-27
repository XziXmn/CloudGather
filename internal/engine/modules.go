package engine

import (
	"fmt"
	"sort"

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
				"keepLocalAsset": true,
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
			Desc:          "识别影片信息，写入标准 NFO 并下载海报封面",
			Icon:          "Sparkle",
			DefaultConfig: map[string]any{
				"source":         "tmdb",
				"lang":           "zh-CN",
				"writeNfo":       true,
				"downloadPoster": true,
				"keepExisting":   true,
			},
		},
		{
			Type:          "metadata_complete",
			Name:          "刮削补全",
			Short:         "刮削补全",
			Category:      "media",
			CategoryLabel: "元数据",
			Desc:          "仅补齐缺失的 NFO、海报或背景图，绝不覆盖已有文件",
			Icon:          "FilePlus",
			DefaultConfig: map[string]any{
				"source":     "tmdb",
				"lang":       "zh-CN",
				"fillNfo":    true,
				"fillPoster": true,
				"fillFanart": false,
			},
		},
		{
			Type:          "metadata_zh",
			Name:          "元数据汉化",
			Short:         "元数据汉化",
			Category:      "media",
			CategoryLabel: "元数据",
			Desc:          "将已有英文 NFO 中的标题与简介替换为中文",
			Icon:          "Translate",
			DefaultConfig: map[string]any{
				"lang":           "zh-CN",
				"translateTitle": true,
				"translatePlot":  true,
				"onlyNonChinese": true,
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
			Name:          "STRM 命名",
			Short:         "STRM 命名",
			Category:      "rules",
			CategoryLabel: "命名与规则",
			Desc:          "自定义输出的 STRM 文件名格式（如 {stem}.strm）",
			Icon:          "FileCode",
			DefaultConfig: map[string]any{
				"pattern": "{stem}.strm",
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
				"mode":    "targeted",
				"servers": []string{"飞牛影视"},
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
