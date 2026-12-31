package engine

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

const sampleModelsDevJSON = `{
  "openai": {
    "id": "openai",
    "name": "OpenAI",
    "npm": "@ai-sdk/openai",
    "api": "",
    "models": {
      "gpt-4o-mini": {
        "id": "gpt-4o-mini",
        "name": "GPT-4o mini",
        "release_date": "2024-07-18",
        "last_updated": "2025-01-01",
        "modalities": {"output": ["text"]},
        "limit": {"context": 128000}
      },
      "gpt-5-pro": {
        "id": "gpt-5-pro",
        "name": "GPT-5 Pro",
        "release_date": "2026-06-01",
        "reasoning": true,
        "modalities": {"output": ["text"]},
        "limit": {"context": 400000}
      },
      "text-embedding-3-small": {
        "id": "text-embedding-3-small",
        "name": "Embedding 3 Small",
        "type": "embedding",
        "modalities": {"output": ["text"]}
      },
      "whisper-1": {
        "id": "whisper-1",
        "name": "Whisper 1",
        "modalities": {"output": ["text"]}
      },
      "gpt-3.5-old": {
        "id": "gpt-3.5-old",
        "name": "Old GPT",
        "status": "deprecated",
        "modalities": {"output": ["text"]}
      }
    }
  },
  "alibaba-cn": {
    "id": "alibaba-cn",
    "name": "Alibaba (China)",
    "npm": "@ai-sdk/openai-compatible",
    "api": "https://dashscope-intl.aliyuncs.com/compatible-mode/v1",
    "models": {
      "qwen-plus": {
        "id": "qwen-plus",
        "name": "Qwen Plus",
        "release_date": "2025-05-01",
        "modalities": {"output": ["text"]}
      }
    }
  },
  "anthropic": {
    "id": "anthropic",
    "name": "Anthropic",
    "npm": "@ai-sdk/anthropic",
    "api": "",
    "models": {
      "claude-sonnet": {
        "id": "claude-sonnet",
        "name": "Claude Sonnet",
        "modalities": {"output": ["text"]}
      }
    }
  },
  "minimax-cn": {
    "id": "minimax-cn",
    "name": "MiniMax Anthropic",
    "npm": "@ai-sdk/anthropic",
    "api": "https://api.minimax.cn/anthropic/v1",
    "models": {
      "minimax-m1": {
        "id": "minimax-m1",
        "name": "MiniMax M1",
        "modalities": {"output": ["text"]}
      }
    }
  },
  "acme-compat": {
    "id": "acme-compat",
    "name": "Acme Compat",
    "npm": "@ai-sdk/openai-compatible",
    "api": "https://api.acme.example/v1",
    "models": {
      "acme-chat": {
        "id": "acme-chat",
        "name": "Acme Chat",
        "release_date": "2026-01-01",
        "modalities": {"output": ["text"]}
      },
      "~experimental/alias": {
        "id": "~experimental/alias",
        "name": "Experimental",
        "modalities": {"output": ["text"]}
      },
      "acme-image": {
        "id": "acme-image",
        "name": "Acme Image",
        "modalities": {"output": ["image"]}
      }
    }
  },
  "templated-host": {
    "id": "templated-host",
    "name": "Templated",
    "npm": "@ai-sdk/openai-compatible",
    "api": "https://{region}.api.example.com/v1",
    "models": {
      "m1": {"id": "m1", "name": "M1", "modalities": {"output": ["text"]}}
    }
  }
}`

func TestParseModelsDevPresets(t *testing.T) {
	providers, err := ParseModelsDevPresets([]byte(sampleModelsDevJSON))
	if err != nil {
		t.Fatalf("ParseModelsDevPresets failed: %v", err)
	}
	byID := make(map[string]AIProviderPreset, len(providers))
	for _, p := range providers {
		byID[p.ID] = p
	}

	// Featured order: openai -> alibaba-cn -> ollama -> acme-compat (non-featured).
	if providers[0].ID != "openai" || !providers[0].Featured {
		t.Fatalf("expected openai featured first, got %s (featured=%v)", providers[0].ID, providers[0].Featured)
	}
	if providers[1].ID != "alibaba-cn" {
		t.Fatalf("expected alibaba-cn second, got %s", providers[1].ID)
	}
	if providers[2].ID != "ollama" {
		t.Fatalf("expected ollama third, got %s", providers[2].ID)
	}
	if providers[3].ID != "acme-compat" || providers[3].Featured {
		t.Fatalf("expected acme-compat last and non-featured, got %s", providers[3].ID)
	}

	// Verify domestic endpoint override for alibaba-cn.
	if got := byID["alibaba-cn"].BaseURL; got != "https://dashscope.aliyuncs.com/compatible-mode/v1" {
		t.Fatalf("unexpected alibaba-cn baseURL: %s", got)
	}

	// Verify excluded providers.
	for _, bad := range []string{"anthropic", "minimax-cn", "templated-host"} {
		if _, exists := byID[bad]; exists {
			t.Fatalf("provider %s should be excluded", bad)
		}
	}

	// Verify OpenAI model filtering & default model pick.
	oa := byID["openai"]
	if oa.DefaultModel != "gpt-4o-mini" {
		t.Fatalf("expected openai defaultModel=gpt-4o-mini, got %s", oa.DefaultModel)
	}
	if len(oa.Models) != 2 {
		t.Fatalf("expected 2 filtered openai models, got %d: %+v", len(oa.Models), oa.Models)
	}

	// Verify acme-compat filtered ~ and image-only models.
	acme := byID["acme-compat"]
	if len(acme.Models) != 1 || acme.Models[0].ID != "acme-chat" {
		t.Fatalf("unexpected acme models: %+v", acme.Models)
	}
}

func TestGetAIPresetCatalogCachingAndFallback(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "presets.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	var hits atomic.Int32
	var failMode atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if failMode.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(sampleModelsDevJSON))
	}))
	defer srv.Close()

	oldURL := aiPresetsUpstreamURL
	aiPresetsUpstreamURL = srv.URL
	defer func() {
		aiPresetsUpstreamURL = oldURL
		resetAIPresetsMemCacheForTest()
	}()
	resetAIPresetsMemCacheForTest()

	// 1. First fetch hits upstream.
	c1 := GetAIPresetCatalog(context.Background(), db, "", false)
	if c1.Source != "models.dev" || c1.Stale {
		t.Fatalf("expected fresh models.dev source, got source=%s stale=%v err=%s", c1.Source, c1.Stale, c1.Error)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected 1 upstream hit, got %d", hits.Load())
	}

	// 2. Second fetch hits memory cache (no upstream request).
	c2 := GetAIPresetCatalog(context.Background(), db, "", false)
	if c2.Source != "cache" || c2.Stale {
		t.Fatalf("expected memory cache hit, got source=%s stale=%v", c2.Source, c2.Stale)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected still 1 upstream hit, got %d", hits.Load())
	}

	// 3. After clearing memory cache, hits SQLite cache (still no upstream request).
	resetAIPresetsMemCacheForTest()
	c3 := GetAIPresetCatalog(context.Background(), db, "", false)
	if c3.Source != "cache" || c3.Stale {
		t.Fatalf("expected sqlite cache hit, got source=%s stale=%v", c3.Source, c3.Stale)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected still 1 upstream hit after db cache, got %d", hits.Load())
	}

	// 4. Force refresh hits upstream again.
	c4 := GetAIPresetCatalog(context.Background(), db, "", true)
	if c4.Source != "models.dev" || c4.Stale {
		t.Fatalf("expected fresh force-refresh, got source=%s stale=%v", c4.Source, c4.Stale)
	}
	if hits.Load() != 2 {
		t.Fatalf("expected 2 upstream hits, got %d", hits.Load())
	}

	// 5. Force refresh when upstream fails degrades to stale cache.
	failMode.Store(true)
	c5 := GetAIPresetCatalog(context.Background(), db, "", true)
	if c5.Source != "cache" || !c5.Stale || c5.Error == "" {
		t.Fatalf("expected stale cache on upstream error, got source=%s stale=%v err=%q", c5.Source, c5.Stale, c5.Error)
	}

	// 6. Fresh DB with failing upstream returns builtin fallback.
	dbEmpty, err := store.Open(filepath.Join(t.TempDir(), "empty.db"))
	if err != nil {
		t.Fatalf("open empty db: %v", err)
	}
	defer dbEmpty.Close()
	resetAIPresetsMemCacheForTest()
	c6 := GetAIPresetCatalog(context.Background(), dbEmpty, "", false)
	if c6.Source != "fallback" || !c6.Stale || len(c6.Providers) < 10 {
		t.Fatalf("expected fallback with >=10 providers, got source=%s stale=%v count=%d", c6.Source, c6.Stale, len(c6.Providers))
	}
}
