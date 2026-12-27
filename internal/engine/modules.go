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

// ModuleCatalog returns all built-in task modules aligned with SmartStrm + CloudGather V1.
func ModuleCatalog() []ModuleDescriptor {
	return []ModuleDescriptor{
		{
			Type:          "file_sync",
			Name:          "文件备份同步",
			Short:         "备份同步",
			Category:      "core",
			CategoryLabel: "核心处理",
			Desc:          "将来源存储中的文件同步到目标存储，支持复制、硬链接、软链接与校验续传",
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
			CategoryLabel: "核心处理",
			Desc:          "扫描视频文件并生成轻量 .strm 播放链接，支持目录时间检查、BDMV 合并与五重防误删",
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
			Name:          "字幕与刮削文件复制",
			Short:         "伴随文件",
			Category:      "media",
			CategoryLabel: "媒体加工",
			Desc:          "复制同目录下的字幕、海报封面与 NFO 文件，多版本同名时自动防冲突命名",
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
			Name:          "影视识别与刮削",
			Short:         "影视刮削",
			Category:      "media",
			CategoryLabel: "媒体加工",
			Desc:          "对接 TMDB / Bangumi 自动识别影片，写入标准 NFO 并下载海报封面",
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
			Type:          "cover_extract",
			Name:          "提取视频封面",
			Short:         "提取封面",
			Category:      "media",
			CategoryLabel: "媒体加工",
			Desc:          "优先获取网盘缩略图，无预览图时调用 ffmpeg 截取视频帧作为封面",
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
			Type:          "filename_fix",
			Name:          "非法文件名修正",
			Short:         "名称修正",
			Category:      "media",
			CategoryLabel: "媒体加工",
			Desc:          "自动修正不兼容字符，支持 230 字节兼容性截断并保留海报与字幕后缀",
			Icon:          "TextAa",
			DefaultConfig: map[string]any{
				"replace":        "_",
				"trim":           true,
				"compatTruncate": true,
			},
		},
		{
			Type:          "media_refresh",
			Name:          "媒体服务器刷新",
			Short:         "刷新影库",
			Category:      "notify",
			CategoryLabel: "后置联动",
			Desc:          "任务完成后自动通知飞牛影视 / Emby / Jellyfin / Plex 定向刷新媒体库",
			Icon:          "ArrowsClockwise",
			DefaultConfig: map[string]any{
				"mode":    "targeted",
				"servers": []string{"飞牛影视"},
			},
		},
		{
			Type:          "source_cleanup",
			Name:          "延迟清理源文件",
			Short:         "延迟清理",
			Category:      "cleanup",
			CategoryLabel: "清理维护",
			Desc:          "将已确认同步完成的本地源文件加入待清理队列，到期并双重校验无误后安全删除并清理空目录",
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
