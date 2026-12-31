package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

const (
	defaultAIPresetsUpstreamURL = "https://models.dev/api.json"
	aiPresetsCacheKey           = "ai:presets:models_dev:v1"
	aiPresetsCacheTTL           = 24 * time.Hour
	aiPresetsFetchTimeout       = 15 * time.Second
	aiPresetsMaxBodyBytes       = 24 << 20
	aiPresetsMaxModelsPerProv   = 40
)

// aiPresetsUpstreamURL is mutable for unit tests using httptest.Server.
var aiPresetsUpstreamURL = defaultAIPresetsUpstreamURL

// AIModelPreset represents a selectable chat model entry in a provider preset.
type AIModelPreset struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Context     int    `json:"context,omitempty"`
	Reasoning   bool   `json:"reasoning,omitempty"`
	ReleaseDate string `json:"releaseDate,omitempty"`
}

// AIProviderPreset represents an OpenAI-compatible AI provider preset.
type AIProviderPreset struct {
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	BaseURL      string          `json:"baseUrl"`
	DefaultModel string          `json:"defaultModel"`
	Featured     bool            `json:"featured,omitempty"`
	Models       []AIModelPreset `json:"models"`
}

// AIPresetCatalog is the response envelope for provider/model presets.
type AIPresetCatalog struct {
	Source    string             `json:"source"` // "models.dev" | "cache" | "fallback"
	Upstream  string             `json:"upstream"`
	UpdatedAt string             `json:"updatedAt"`
	Stale     bool               `json:"stale,omitempty"`
	Error     string             `json:"error,omitempty"`
	Providers []AIProviderPreset `json:"providers"`
}

type aiPresetCachePayload struct {
	Upstream  string             `json:"upstream"`
	UpdatedAt string             `json:"updatedAt"`
	Providers []AIProviderPreset `json:"providers"`
}

var (
	aiPresetsMemMu      sync.RWMutex
	aiPresetsMemPayload *aiPresetCachePayload
	aiPresetsMemExp     time.Time
)

func resetAIPresetsMemCacheForTest() {
	aiPresetsMemMu.Lock()
	aiPresetsMemPayload = nil
	aiPresetsMemExp = time.Time{}
	aiPresetsMemMu.Unlock()
}

type modelsDevProviderRaw struct {
	ID     string                       `json:"id"`
	Name   string                       `json:"name"`
	NPM    string                       `json:"npm"`
	API    string                       `json:"api"`
	Models map[string]modelsDevModelRaw `json:"models"`
}

type modelsDevModelRaw struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Type        string `json:"type"`
	Status      string `json:"status"`
	ReleaseDate string `json:"release_date"`
	LastUpdated string `json:"last_updated"`
	Reasoning   bool   `json:"reasoning"`
	Modalities  struct {
		Output []string `json:"output"`
	} `json:"modalities"`
	Limit struct {
		Context int `json:"context"`
	} `json:"limit"`
}

type knownProviderMeta struct {
	Name            string
	BaseURL         string
	ForceBaseURL    bool
	PreferredModels []string
}

var knownOpenAIProviders = map[string]knownProviderMeta{
	"openai": {
		Name:            "OpenAI",
		BaseURL:         "https://api.openai.com/v1",
		ForceBaseURL:    true,
		PreferredModels: []string{"gpt-4o-mini", "gpt-5-mini", "gpt-4.1-mini", "gpt-4o"},
	},
	"deepseek": {
		Name:            "DeepSeek",
		BaseURL:         "https://api.deepseek.com/v1",
		ForceBaseURL:    true,
		PreferredModels: []string{"deepseek-chat", "deepseek-flash", "deepseek-v4-flash"},
	},
	"siliconflow-cn": {
		Name:            "硅基流动（国内）",
		BaseURL:         "https://api.siliconflow.cn/v1",
		ForceBaseURL:    true,
		PreferredModels: []string{"Qwen/Qwen2.5-7B-Instruct", "Qwen/Qwen3-8B", "zai-org/GLM-4.5-Air"},
	},
	"siliconflow": {
		Name:            "硅基流动（国际）",
		BaseURL:         "https://api.siliconflow.com/v1",
		ForceBaseURL:    true,
		PreferredModels: []string{"Qwen/Qwen2.5-7B-Instruct", "Qwen/Qwen3-8B"},
	},
	"zhipuai": {
		Name:            "智谱 GLM",
		BaseURL:         "https://open.bigmodel.cn/api/paas/v4",
		ForceBaseURL:    true,
		PreferredModels: []string{"glm-4-flash", "glm-4.5-air", "glm-4.5-flash", "glm-4-air"},
	},
	"alibaba-cn": {
		Name:            "阿里云百炼（国内）",
		BaseURL:         "https://dashscope.aliyuncs.com/compatible-mode/v1",
		ForceBaseURL:    true,
		PreferredModels: []string{"qwen-plus", "qwen-turbo", "qwen3.5-flash", "qwen2.5-7b-instruct"},
	},
	"alibaba": {
		Name:            "阿里云百炼（国际）",
		BaseURL:         "https://dashscope-intl.aliyuncs.com/compatible-mode/v1",
		ForceBaseURL:    true,
		PreferredModels: []string{"qwen-plus", "qwen-turbo", "qwen3.5-flash"},
	},
	"moonshotai-cn": {
		Name:            "月之暗面 Kimi（国内）",
		BaseURL:         "https://api.moonshot.cn/v1",
		ForceBaseURL:    true,
		PreferredModels: []string{"moonshot-v1-8k", "kimi-k2.6", "kimi-k3.2-flash"},
	},
	"moonshotai": {
		Name:            "月之暗面 Kimi（国际）",
		BaseURL:         "https://api.moonshot.ai/v1",
		ForceBaseURL:    true,
		PreferredModels: []string{"moonshot-v1-8k", "kimi-k2.6", "kimi-k3.2-flash"},
	},
	"volcengine": {
		Name:            "火山方舟",
		BaseURL:         "https://ark.cn-beijing.volces.com/api/v3",
		ForceBaseURL:    false,
		PreferredModels: []string{"doubao-1-5-lite-32k", "doubao-1-5-pro-32k"},
	},
	"modelscope": {
		Name:            "魔搭 ModelScope",
		BaseURL:         "https://api-inference.modelscope.cn/v1",
		ForceBaseURL:    true,
		PreferredModels: []string{"Qwen/Qwen2.5-7B-Instruct", "Qwen/Qwen3-8B"},
	},
	"openrouter": {
		Name:            "OpenRouter",
		BaseURL:         "https://openrouter.ai/api/v1",
		ForceBaseURL:    true,
		PreferredModels: []string{"openai/gpt-4o-mini", "deepseek/deepseek-chat", "google/gemini-2.5-flash"},
	},
	"google": {
		Name:            "Google Gemini",
		BaseURL:         "https://generativelanguage.googleapis.com/v1beta/openai",
		ForceBaseURL:    true,
		PreferredModels: []string{"gemini-2.5-flash", "gemini-2.0-flash", "gemini-3-flash-preview"},
	},
	"groq": {
		Name:            "Groq",
		BaseURL:         "https://api.groq.com/openai/v1",
		ForceBaseURL:    true,
		PreferredModels: []string{"llama-3.3-70b-versatile", "llama-3.1-8b-instant"},
	},
	"xai": {
		Name:            "xAI Grok",
		BaseURL:         "https://api.x.ai/v1",
		ForceBaseURL:    true,
		PreferredModels: []string{"grok-3-mini", "grok-2-latest"},
	},
	"mistral": {
		Name:            "Mistral",
		BaseURL:         "https://api.mistral.ai/v1",
		ForceBaseURL:    true,
		PreferredModels: []string{"mistral-small-latest", "ministral-8b-latest"},
	},
	"nvidia": {
		Name:            "NVIDIA NIM",
		BaseURL:         "https://integrate.api.nvidia.com/v1",
		ForceBaseURL:    true,
		PreferredModels: []string{"meta/llama-3.1-8b-instruct", "deepseek-ai/deepseek-r1"},
	},
	"togetherai": {
		Name:            "Together AI",
		BaseURL:         "https://api.together.xyz/v1",
		ForceBaseURL:    true,
		PreferredModels: []string{"meta-llama/Llama-3.3-70B-Instruct-Turbo"},
	},
	"cerebras": {
		Name:            "Cerebras",
		BaseURL:         "https://api.cerebras.ai/v1",
		ForceBaseURL:    true,
		PreferredModels: []string{"llama-3.3-70b", "llama3.1-8b"},
	},
	"perplexity": {
		Name:            "Perplexity",
		BaseURL:         "https://api.perplexity.ai",
		ForceBaseURL:    true,
		PreferredModels: []string{"sonar", "sonar-pro"},
	},
}

var featuredProviderOrder = []string{
	"openai",
	"deepseek",
	"siliconflow-cn",
	"zhipuai",
	"alibaba-cn",
	"moonshotai-cn",
	"volcengine",
	"modelscope",
	"openrouter",
	"google",
	"groq",
	"xai",
	"nvidia",
	"ollama",
}

var featuredProviderRank = func() map[string]int {
	m := make(map[string]int, len(featuredProviderOrder))
	for i, id := range featuredProviderOrder {
		m[id] = i
	}
	return m
}()

var nonChatModelTypes = map[string]bool{
	"image":      true,
	"audio":      true,
	"embedding":  true,
	"video":      true,
	"tts":        true,
	"stt":        true,
	"rerank":     true,
	"classifier": true,
	"decision":   true,
}

var nonChatModelSubstrings = []string{
	"whisper",
	"embedding",
	"embed",
	"tts",
	"dall-e",
	"imagen",
	"sora",
	"veo",
	"flux",
	"rerank",
	"moderation",
	"transcribe",
	"realtime",
	"prompt-guard",
	"safeguard",
	"lyria",
	"-ocr",
	"-healthcare",
	"live-translate",
	"deep-research",
	"ising-calibration",
	"riva-translate",
}

func isUsableProviderBaseURL(raw string) (string, bool) {
	uStr := strings.TrimRight(strings.TrimSpace(raw), "/")
	if uStr == "" {
		return "", false
	}
	if strings.ContainsAny(uStr, "{}$") {
		return "", false
	}
	u, err := url.Parse(uStr)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return "", false
	}
	if isCloudMetadataHost(u.Hostname()) {
		return "", false
	}
	if strings.Contains(strings.ToLower(u.Path), "/anthropic") {
		return "", false
	}
	return uStr, true
}

func isOpenAICompatibleNPM(npm string) bool {
	low := strings.ToLower(strings.TrimSpace(npm))
	if low == "@ai-sdk/openai-compatible" || low == "@ai-sdk/openai" || low == "@openrouter/ai-sdk-provider" {
		return true
	}
	if strings.Contains(low, "anthropic") ||
		strings.Contains(low, "bedrock") ||
		strings.Contains(low, "vertex") ||
		strings.Contains(low, "cohere") ||
		strings.Contains(low, "azure") ||
		strings.Contains(low, "google") {
		return false
	}
	return low == ""
}

func isTextChatModel(m modelsDevModelRaw, id string) bool {
	if id == "" || strings.HasPrefix(id, "~") {
		return false
	}
	t := strings.ToLower(strings.TrimSpace(m.Type))
	if t != "" && nonChatModelTypes[t] {
		return false
	}
	if len(m.Modalities.Output) > 0 {
		hasText := false
		for _, out := range m.Modalities.Output {
			if strings.EqualFold(strings.TrimSpace(out), "text") {
				hasText = true
				break
			}
		}
		if !hasText {
			return false
		}
	}
	lowID := strings.ToLower(id)
	for _, kw := range nonChatModelSubstrings {
		if strings.Contains(lowID, kw) {
			return false
		}
	}
	return true
}

func modelSortDate(m modelsDevModelRaw) string {
	if d := strings.TrimSpace(m.LastUpdated); d != "" {
		return d
	}
	return strings.TrimSpace(m.ReleaseDate)
}

func isSpecializedModelID(id string) bool {
	low := strings.ToLower(id)
	for _, kw := range []string{"-legal", "-character", "-code", ":tee", ":free", "multi-agent"} {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}

func pickDefaultModel(providerID string, models []AIModelPreset) string {
	if len(models) == 0 {
		return ""
	}
	if known, ok := knownOpenAIProviders[providerID]; ok {
		for _, pref := range known.PreferredModels {
			for _, m := range models {
				if strings.EqualFold(m.ID, pref) {
					return m.ID
				}
			}
		}
	}
	fastKeywords := []string{"mini", "flash", "lite", "air", "chat", "turbo", "nano"}
	for _, m := range models {
		if m.Reasoning || isSpecializedModelID(m.ID) {
			continue
		}
		low := strings.ToLower(m.ID)
		for _, kw := range fastKeywords {
			if strings.Contains(low, kw) {
				return m.ID
			}
		}
	}
	for _, m := range models {
		if isSpecializedModelID(m.ID) {
			continue
		}
		low := strings.ToLower(m.ID)
		for _, kw := range fastKeywords {
			if strings.Contains(low, kw) {
				return m.ID
			}
		}
	}
	for _, m := range models {
		if !m.Reasoning && !isSpecializedModelID(m.ID) {
			return m.ID
		}
	}
	for _, m := range models {
		if !m.Reasoning {
			return m.ID
		}
	}
	return models[0].ID
}

func builtinOllamaPreset() AIProviderPreset {
	return AIProviderPreset{
		ID:           "ollama",
		Name:         "Ollama 本地",
		BaseURL:      "http://127.0.0.1:11434/v1",
		DefaultModel: "qwen2.5:7b",
		Featured:     true,
		Models: []AIModelPreset{
			{ID: "qwen2.5:7b", Name: "Qwen2.5 7B"},
			{ID: "qwen3:8b", Name: "Qwen3 8B"},
			{ID: "deepseek-r1:8b", Name: "DeepSeek R1 8B", Reasoning: true},
			{ID: "llama3.1:8b", Name: "Llama 3.1 8B"},
		},
	}
}

// ParseModelsDevPresets parses a models.dev api.json payload into OpenAI-compatible provider presets.
func ParseModelsDevPresets(raw []byte) ([]AIProviderPreset, error) {
	var root map[string]modelsDevProviderRaw
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, fmt.Errorf("解析 models.dev 预设失败：%w", err)
	}
	presets := make([]AIProviderPreset, 0, len(knownOpenAIProviders)+32)
	seenOllama := false

	for key, prov := range root {
		id := strings.ToLower(strings.TrimSpace(key))
		if id == "" {
			id = strings.ToLower(strings.TrimSpace(prov.ID))
		}
		if id == "" || id == "ollama" {
			if id == "ollama" {
				seenOllama = true
			}
			continue
		}

		known, isKnown := knownOpenAIProviders[id]
		var baseURL string
		var displayName string

		if isKnown {
			displayName = known.Name
			if known.ForceBaseURL {
				baseURL = known.BaseURL
			} else if candidate, ok := isUsableProviderBaseURL(prov.API); ok {
				baseURL = candidate
			} else {
				baseURL = known.BaseURL
			}
		} else {
			if !isOpenAICompatibleNPM(prov.NPM) {
				continue
			}
			candidate, ok := isUsableProviderBaseURL(prov.API)
			if !ok {
				continue
			}
			baseURL = candidate
			displayName = strings.TrimSpace(prov.Name)
			if displayName == "" {
				displayName = id
			}
		}

		// Filter models: prefer non-deprecated first; if all are deprecated, relax status filter.
		type rankedModel struct {
			preset AIModelPreset
			date   string
		}
		activeList := make([]rankedModel, 0, len(prov.Models))
		allList := make([]rankedModel, 0, len(prov.Models))
		for mKey, m := range prov.Models {
			mID := strings.TrimSpace(m.ID)
			if mID == "" {
				mID = strings.TrimSpace(mKey)
			}
			if !isTextChatModel(m, mID) {
				continue
			}
			mName := strings.TrimSpace(m.Name)
			if mName == "" {
				mName = mID
			}
			rm := rankedModel{
				preset: AIModelPreset{
					ID:          mID,
					Name:        mName,
					Context:     m.Limit.Context,
					Reasoning:   m.Reasoning,
					ReleaseDate: strings.TrimSpace(m.ReleaseDate),
				},
				date: modelSortDate(m),
			}
			allList = append(allList, rm)
			if !strings.EqualFold(strings.TrimSpace(m.Status), "deprecated") {
				activeList = append(activeList, rm)
			}
		}
		chosen := activeList
		if len(chosen) == 0 {
			chosen = allList
		}
		if len(chosen) == 0 {
			continue
		}

		sort.Slice(chosen, func(i, j int) bool {
			if chosen[i].date != chosen[j].date {
				return chosen[i].date > chosen[j].date
			}
			return strings.ToLower(chosen[i].preset.ID) < strings.ToLower(chosen[j].preset.ID)
		})
		if len(chosen) > aiPresetsMaxModelsPerProv {
			chosen = chosen[:aiPresetsMaxModelsPerProv]
		}
		models := make([]AIModelPreset, len(chosen))
		for i, item := range chosen {
			models[i] = item.preset
		}

		_, featured := featuredProviderRank[id]
		presets = append(presets, AIProviderPreset{
			ID:           id,
			Name:         displayName,
			BaseURL:      baseURL,
			DefaultModel: pickDefaultModel(id, models),
			Featured:     featured,
			Models:       models,
		})
	}

	_ = seenOllama
	presets = append(presets, builtinOllamaPreset())

	if len(presets) <= 1 {
		return nil, errors.New("models.dev 未解析出有效的 OpenAI 兼容服务商")
	}

	sort.Slice(presets, func(i, j int) bool {
		ri, oki := featuredProviderRank[presets[i].ID]
		rj, okj := featuredProviderRank[presets[j].ID]
		if oki && okj {
			return ri < rj
		}
		if oki != okj {
			return oki
		}
		return strings.ToLower(presets[i].Name) < strings.ToLower(presets[j].Name)
	})

	return presets, nil
}

// BuiltinAIPresetFallback returns a curated offline preset list used when upstream is unreachable.
func BuiltinAIPresetFallback() AIPresetCatalog {
	providers := []AIProviderPreset{
		{
			ID:           "openai",
			Name:         "OpenAI",
			BaseURL:      "https://api.openai.com/v1",
			DefaultModel: "gpt-4o-mini",
			Featured:     true,
			Models: []AIModelPreset{
				{ID: "gpt-4o-mini", Name: "GPT-4o mini"},
				{ID: "gpt-4.1-mini", Name: "GPT-4.1 mini"},
				{ID: "gpt-4o", Name: "GPT-4o"},
				{ID: "gpt-4.1", Name: "GPT-4.1"},
			},
		},
		{
			ID:           "deepseek",
			Name:         "DeepSeek",
			BaseURL:      "https://api.deepseek.com/v1",
			DefaultModel: "deepseek-chat",
			Featured:     true,
			Models: []AIModelPreset{
				{ID: "deepseek-chat", Name: "DeepSeek Chat"},
				{ID: "deepseek-reasoner", Name: "DeepSeek Reasoner", Reasoning: true},
			},
		},
		{
			ID:           "siliconflow-cn",
			Name:         "硅基流动（国内）",
			BaseURL:      "https://api.siliconflow.cn/v1",
			DefaultModel: "Qwen/Qwen2.5-7B-Instruct",
			Featured:     true,
			Models: []AIModelPreset{
				{ID: "Qwen/Qwen2.5-7B-Instruct", Name: "Qwen2.5 7B Instruct"},
				{ID: "Qwen/Qwen3-8B", Name: "Qwen3 8B"},
				{ID: "deepseek-ai/DeepSeek-V3", Name: "DeepSeek V3"},
				{ID: "zai-org/GLM-4.5-Air", Name: "GLM 4.5 Air"},
			},
		},
		{
			ID:           "zhipuai",
			Name:         "智谱 GLM",
			BaseURL:      "https://open.bigmodel.cn/api/paas/v4",
			DefaultModel: "glm-4-flash",
			Featured:     true,
			Models: []AIModelPreset{
				{ID: "glm-4-flash", Name: "GLM-4-Flash"},
				{ID: "glm-4.5-air", Name: "GLM-4.5-Air"},
				{ID: "glm-4-plus", Name: "GLM-4-Plus"},
			},
		},
		{
			ID:           "alibaba-cn",
			Name:         "阿里云百炼（国内）",
			BaseURL:      "https://dashscope.aliyuncs.com/compatible-mode/v1",
			DefaultModel: "qwen-plus",
			Featured:     true,
			Models: []AIModelPreset{
				{ID: "qwen-plus", Name: "Qwen Plus"},
				{ID: "qwen-turbo", Name: "Qwen Turbo"},
				{ID: "qwen-max", Name: "Qwen Max"},
			},
		},
		{
			ID:           "moonshotai-cn",
			Name:         "月之暗面 Kimi（国内）",
			BaseURL:      "https://api.moonshot.cn/v1",
			DefaultModel: "moonshot-v1-8k",
			Featured:     true,
			Models: []AIModelPreset{
				{ID: "moonshot-v1-8k", Name: "Moonshot v1 8K"},
				{ID: "moonshot-v1-32k", Name: "Moonshot v1 32K"},
				{ID: "kimi-k2-0905-preview", Name: "Kimi K2 Preview"},
			},
		},
		{
			ID:           "volcengine",
			Name:         "火山方舟",
			BaseURL:      "https://ark.cn-beijing.volces.com/api/v3",
			DefaultModel: "doubao-1-5-lite-32k",
			Featured:     true,
			Models: []AIModelPreset{
				{ID: "doubao-1-5-lite-32k", Name: "Doubao 1.5 Lite 32K"},
				{ID: "doubao-1-5-pro-32k", Name: "Doubao 1.5 Pro 32K"},
			},
		},
		{
			ID:           "modelscope",
			Name:         "魔搭 ModelScope",
			BaseURL:      "https://api-inference.modelscope.cn/v1",
			DefaultModel: "Qwen/Qwen2.5-7B-Instruct",
			Featured:     true,
			Models: []AIModelPreset{
				{ID: "Qwen/Qwen2.5-7B-Instruct", Name: "Qwen2.5 7B Instruct"},
				{ID: "Qwen/Qwen3-8B", Name: "Qwen3 8B"},
			},
		},
		{
			ID:           "openrouter",
			Name:         "OpenRouter",
			BaseURL:      "https://openrouter.ai/api/v1",
			DefaultModel: "openai/gpt-4o-mini",
			Featured:     true,
			Models: []AIModelPreset{
				{ID: "openai/gpt-4o-mini", Name: "OpenAI GPT-4o mini"},
				{ID: "deepseek/deepseek-chat", Name: "DeepSeek Chat"},
				{ID: "google/gemini-2.5-flash", Name: "Gemini 2.5 Flash"},
			},
		},
		{
			ID:           "google",
			Name:         "Google Gemini",
			BaseURL:      "https://generativelanguage.googleapis.com/v1beta/openai",
			DefaultModel: "gemini-2.5-flash",
			Featured:     true,
			Models: []AIModelPreset{
				{ID: "gemini-2.5-flash", Name: "Gemini 2.5 Flash"},
				{ID: "gemini-2.0-flash", Name: "Gemini 2.0 Flash"},
				{ID: "gemini-2.5-pro", Name: "Gemini 2.5 Pro", Reasoning: true},
			},
		},
		{
			ID:           "groq",
			Name:         "Groq",
			BaseURL:      "https://api.groq.com/openai/v1",
			DefaultModel: "llama-3.3-70b-versatile",
			Featured:     true,
			Models: []AIModelPreset{
				{ID: "llama-3.3-70b-versatile", Name: "Llama 3.3 70B"},
				{ID: "llama-3.1-8b-instant", Name: "Llama 3.1 8B Instant"},
			},
		},
		{
			ID:           "xai",
			Name:         "xAI Grok",
			BaseURL:      "https://api.x.ai/v1",
			DefaultModel: "grok-3-mini",
			Featured:     true,
			Models: []AIModelPreset{
				{ID: "grok-3-mini", Name: "Grok 3 mini"},
				{ID: "grok-2-latest", Name: "Grok 2 Latest"},
			},
		},
		{
			ID:           "nvidia",
			Name:         "NVIDIA NIM",
			BaseURL:      "https://integrate.api.nvidia.com/v1",
			DefaultModel: "meta/llama-3.1-8b-instruct",
			Featured:     true,
			Models: []AIModelPreset{
				{ID: "meta/llama-3.1-8b-instruct", Name: "Llama 3.1 8B Instruct"},
				{ID: "deepseek-ai/deepseek-r1", Name: "DeepSeek R1", Reasoning: true},
			},
		},
		builtinOllamaPreset(),
	}
	return AIPresetCatalog{
		Source:    "fallback",
		Upstream:  aiPresetsUpstreamURL,
		UpdatedAt: "",
		Providers: providers,
	}
}

func readAIPresetsDBCache(db *store.DB) (*aiPresetCachePayload, bool) {
	if db == nil {
		return nil, false
	}
	raw, ok := db.GetMetadataCache(aiPresetsCacheKey)
	if !ok || strings.TrimSpace(raw) == "" {
		return nil, false
	}
	var payload aiPresetCachePayload
	if err := json.Unmarshal([]byte(raw), &payload); err != nil || len(payload.Providers) == 0 {
		return nil, false
	}
	return &payload, true
}

func fetchAIPresetsUpstream(ctx context.Context, upstreamURL, proxyURL string) ([]AIProviderPreset, error) {
	parsedUpstream, err := url.Parse(strings.TrimSpace(upstreamURL))
	if err != nil || (parsedUpstream.Scheme != "http" && parsedUpstream.Scheme != "https") || parsedUpstream.Host == "" {
		return nil, errors.New("预设上游地址无效")
	}
	if isCloudMetadataHost(parsedUpstream.Hostname()) {
		return nil, errors.New("安全保护：禁止预设请求访问云元数据地址")
	}

	tctx, cancel := context.WithTimeout(ctx, aiPresetsFetchTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(tctx, http.MethodGet, parsedUpstream.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "CloudGather/2.0")

	baseClient := metadataLongHTTPClient(proxyURL)
	client := *baseClient
	client.Timeout = aiPresetsFetchTimeout
	client.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if len(via) >= 3 {
			return errors.New("预设上游重定向次数过多")
		}
		if !strings.EqualFold(r.URL.Scheme, parsedUpstream.Scheme) || isCloudMetadataHost(r.URL.Hostname()) {
			return errors.New("安全保护：禁止预设请求重定向至不安全地址")
		}
		if baseClient.CheckRedirect != nil {
			if err := baseClient.CheckRedirect(r, via); err != nil {
				return err
			}
		}
		return nil
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New(SanitizeErrForLog(err))
	}
	defer drainAndClose(resp.Body)
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("上游预设接口返回 HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, aiPresetsMaxBodyBytes+1))
	if err != nil {
		return nil, errors.New(SanitizeErrForLog(err))
	}
	if len(body) > aiPresetsMaxBodyBytes {
		return nil, errors.New("上游预设响应体积超过限制")
	}
	return ParseModelsDevPresets(body)
}

// GetAIPresetCatalog returns the AI provider/model presets using memory cache -> SQLite cache -> models.dev upstream -> stale/fallback.
func GetAIPresetCatalog(ctx context.Context, db *store.DB, proxyURL string, forceRefresh bool) AIPresetCatalog {
	upstream := strings.TrimSpace(aiPresetsUpstreamURL)
	if upstream == "" {
		upstream = defaultAIPresetsUpstreamURL
	}

	var staleCache *aiPresetCachePayload
	now := time.Now().UTC()

	aiPresetsMemMu.RLock()
	memPayload := aiPresetsMemPayload
	memExp := aiPresetsMemExp
	aiPresetsMemMu.RUnlock()

	if memPayload != nil && len(memPayload.Providers) > 0 && memPayload.Upstream == upstream {
		staleCache = memPayload
		if !forceRefresh && now.Before(memExp) {
			return AIPresetCatalog{
				Source:    "cache",
				Upstream:  memPayload.Upstream,
				UpdatedAt: memPayload.UpdatedAt,
				Providers: memPayload.Providers,
			}
		}
	}

	if dbPayload, ok := readAIPresetsDBCache(db); ok && dbPayload.Upstream == upstream {
		if staleCache == nil || dbPayload.UpdatedAt > staleCache.UpdatedAt {
			staleCache = dbPayload
		}
		if !forceRefresh {
			aiPresetsMemMu.Lock()
			aiPresetsMemPayload = dbPayload
			aiPresetsMemExp = now.Add(aiPresetsCacheTTL)
			aiPresetsMemMu.Unlock()
			return AIPresetCatalog{
				Source:    "cache",
				Upstream:  dbPayload.Upstream,
				UpdatedAt: dbPayload.UpdatedAt,
				Providers: dbPayload.Providers,
			}
		}
	}

	providers, err := fetchAIPresetsUpstream(ctx, upstream, proxyURL)
	if err == nil && len(providers) > 0 {
		updatedAt := now.Format(time.RFC3339)
		payload := &aiPresetCachePayload{
			Upstream:  upstream,
			UpdatedAt: updatedAt,
			Providers: providers,
		}
		if encoded, merr := json.Marshal(payload); merr == nil && db != nil {
			_ = db.SetMetadataCache(aiPresetsCacheKey, "models.dev", string(encoded), aiPresetsCacheTTL)
		}
		aiPresetsMemMu.Lock()
		aiPresetsMemPayload = payload
		aiPresetsMemExp = now.Add(aiPresetsCacheTTL)
		aiPresetsMemMu.Unlock()
		return AIPresetCatalog{
			Source:    "models.dev",
			Upstream:  upstream,
			UpdatedAt: updatedAt,
			Providers: providers,
		}
	}

	errMsg := ""
	if err != nil {
		errMsg = err.Error()
	}
	if staleCache != nil && len(staleCache.Providers) > 0 {
		return AIPresetCatalog{
			Source:    "cache",
			Upstream:  staleCache.Upstream,
			UpdatedAt: staleCache.UpdatedAt,
			Stale:     true,
			Error:     errMsg,
			Providers: staleCache.Providers,
		}
	}

	fb := BuiltinAIPresetFallback()
	fb.Upstream = upstream
	fb.Stale = true
	fb.Error = errMsg
	return fb
}
