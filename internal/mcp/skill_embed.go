package mcp

import (
	"archive/zip"
	"bytes"
	"embed"
	"fmt"
	"io/fs"
	"strings"
)

//go:embed skilldata/cirro-mcp/SKILL.md skilldata/cirro-mcp/references/*.md
var skillFS embed.FS

// SkillFileSpec describes one embedded markdown document inside the cirro-mcp skill bundle.
type SkillFileSpec struct {
	RelPath     string `json:"relPath"`
	ResourceURI string `json:"resourceUri"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

const (
	SkillName       = "cirro-mcp"
	SkillRootURI    = "cirro://skills/cirro-mcp"
	skillEmbedRoot  = "skilldata/cirro-mcp"
	SkillHTTPPrefix = "/api/v2/mcp/skill"
)

var skillFiles = []SkillFileSpec{
	{
		RelPath:     "SKILL.md",
		ResourceURI: "cirro://skills/cirro-mcp",
		Name:        "Cirro MCP Skill 入口",
		Description: "核心架构心智模型、先读再动协议、六条操作铁律（含光鸭 1TB/月上传额度说明）与参考路由",
	},
	{
		RelPath:     "references/media-and-strm.md",
		ResourceURI: "cirro://skills/cirro-mcp/media-and-strm",
		Name:        "影视入库、元数据与 302 播放指南",
		Description: "入库闭环、批量重命名事务、刮削/补全/汉化工具差异、NFO 白名单与 MediaWarp 诊断",
	},
	{
		RelPath:     "references/cloud-and-workflows.md",
		ResourceURI: "cirro://skills/cirro-mcp/cloud-and-workflows",
		Name:        "云盘三通道与 Workflow v2 编排指南",
		Description: "存储能力与光鸭额度限制、转存/离线/秒传规范、Workflow v2 节点挂件与异步排障闭环",
	},
	{
		RelPath:     "references/subscriptions-and-ops.md",
		ResourceURI: "cirro://skills/cirro-mcp/subscriptions-and-ops",
		Name:        "订阅追更、TG 搜索与撤销排障指南",
		Description: "云盘三通道订阅、灰区候选裁决、TG/站点搜索、媒体库巡检、撤销清单与 HumanOnly 边界",
	},
}

// SkillFiles returns a copy of the embedded skill document registry.
func SkillFiles() []SkillFileSpec {
	out := make([]SkillFileSpec, len(skillFiles))
	copy(out, skillFiles)
	return out
}

// SkillFile returns raw UTF-8 markdown bytes for a whitelisted relative path (e.g. "SKILL.md" or "references/media-and-strm.md").
func SkillFile(rel string) ([]byte, error) {
	norm := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(rel), `\`, "/"), "/")
	for _, spec := range skillFiles {
		if norm == spec.RelPath {
			return fs.ReadFile(skillFS, skillEmbedRoot+"/"+spec.RelPath)
		}
	}
	return nil, fmt.Errorf("unknown skill file: %s", rel)
}

// SkillByURI returns raw UTF-8 markdown bytes for a whitelisted cirro://skills/cirro-mcp URI.
func SkillByURI(uri string) ([]byte, bool, error) {
	trimmed := strings.TrimSpace(uri)
	for _, spec := range skillFiles {
		if trimmed == spec.ResourceURI {
			b, err := fs.ReadFile(skillFS, skillEmbedRoot+"/"+spec.RelPath)
			return b, true, err
		}
	}
	return nil, false, nil
}

// SkillBundleZip builds an in-memory zip archive structured as cirro-mcp/... ready to extract into a client skills folder.
func SkillBundleZip() ([]byte, error) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, spec := range skillFiles {
		data, err := fs.ReadFile(skillFS, skillEmbedRoot+"/"+spec.RelPath)
		if err != nil {
			_ = zw.Close()
			return nil, err
		}
		w, err := zw.Create(SkillName + "/" + spec.RelPath)
		if err != nil {
			_ = zw.Close()
			return nil, err
		}
		if _, err := w.Write(data); err != nil {
			_ = zw.Close()
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// SkillManifest returns a machine-readable discovery payload for HTTP clients and LLM agents.
func SkillManifest(baseURL string) map[string]any {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	files := make([]map[string]string, 0, len(skillFiles))
	for _, spec := range skillFiles {
		httpURL := SkillHTTPPrefix
		if spec.RelPath != "SKILL.md" {
			httpURL = SkillHTTPPrefix + "/" + spec.RelPath
		}
		if base != "" {
			httpURL = base + httpURL
		}
		files = append(files, map[string]string{
			"relPath":     spec.RelPath,
			"name":        spec.Name,
			"description": spec.Description,
			"resourceUri": spec.ResourceURI,
			"httpUrl":     httpURL,
		})
	}
	skillURL := SkillHTTPPrefix
	bundleURL := SkillHTTPPrefix + "/bundle.zip"
	if base != "" {
		skillURL = base + skillURL
		bundleURL = base + bundleURL
	}
	return map[string]any{
		"name":           SkillName,
		"version":        DefaultServerVersion,
		"skillUrl":       skillURL,
		"bundleZipUrl":   bundleURL,
		"mcpResourceUri": SkillRootURI,
		"files":          files,
	}
}
