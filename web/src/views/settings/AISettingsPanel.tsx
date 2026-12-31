import React, { useEffect, useMemo, useRef, useState } from 'react'
import { toast } from 'sonner'
import { IconRefresh } from '@/components/icons/AppIcons'
import { useApp } from '@/data/store'
import { api, type AIPresetCatalog, type AIProviderPreset } from '@/lib/api'
import { cn, hasRedactedValue as containsRedacted } from '@/lib/utils'
import { KButton, KCombobox, KInput, KSearchSelect, SwitchRow } from '@/components/kit/KitPrimitives'
import { SettingsCard, SettingsField, SettingsPageHeader } from './SettingsPrimitives'

const FALLBACK_AI_PRESETS: AIProviderPreset[] = [
  {
    id: 'openai',
    name: 'OpenAI',
    baseUrl: 'https://api.openai.com/v1',
    defaultModel: 'gpt-4o-mini',
    featured: true,
    models: [
      { id: 'gpt-4o-mini', name: 'GPT-4o mini' },
      { id: 'gpt-4.1-mini', name: 'GPT-4.1 mini' },
      { id: 'gpt-4o', name: 'GPT-4o' },
    ],
  },
  {
    id: 'deepseek',
    name: 'DeepSeek',
    baseUrl: 'https://api.deepseek.com/v1',
    defaultModel: 'deepseek-chat',
    featured: true,
    models: [
      { id: 'deepseek-chat', name: 'DeepSeek Chat' },
      { id: 'deepseek-reasoner', name: 'DeepSeek Reasoner', reasoning: true },
    ],
  },
  {
    id: 'siliconflow-cn',
    name: '硅基流动（国内）',
    baseUrl: 'https://api.siliconflow.cn/v1',
    defaultModel: 'Qwen/Qwen2.5-7B-Instruct',
    featured: true,
    models: [
      { id: 'Qwen/Qwen2.5-7B-Instruct', name: 'Qwen2.5 7B Instruct' },
      { id: 'Qwen/Qwen3-8B', name: 'Qwen3 8B' },
      { id: 'zai-org/GLM-4.5-Air', name: 'GLM 4.5 Air' },
    ],
  },
  {
    id: 'zhipuai',
    name: '智谱 GLM',
    baseUrl: 'https://open.bigmodel.cn/api/paas/v4',
    defaultModel: 'glm-4-flash',
    featured: true,
    models: [
      { id: 'glm-4-flash', name: 'GLM-4-Flash' },
      { id: 'glm-4.5-air', name: 'GLM-4.5-Air' },
      { id: 'glm-4-plus', name: 'GLM-4-Plus' },
    ],
  },
  {
    id: 'alibaba-cn',
    name: '阿里云百炼（国内）',
    baseUrl: 'https://dashscope.aliyuncs.com/compatible-mode/v1',
    defaultModel: 'qwen-plus',
    featured: true,
    models: [
      { id: 'qwen-plus', name: 'Qwen Plus' },
      { id: 'qwen-turbo', name: 'Qwen Turbo' },
      { id: 'qwen-max', name: 'Qwen Max' },
    ],
  },
  {
    id: 'openrouter',
    name: 'OpenRouter',
    baseUrl: 'https://openrouter.ai/api/v1',
    defaultModel: 'openai/gpt-4o-mini',
    featured: true,
    models: [
      { id: 'openai/gpt-4o-mini', name: 'OpenAI GPT-4o mini' },
      { id: 'deepseek/deepseek-chat', name: 'DeepSeek Chat' },
      { id: 'google/gemini-2.5-flash', name: 'Gemini 2.5 Flash' },
    ],
  },
  {
    id: 'ollama',
    name: 'Ollama 本地',
    baseUrl: 'http://127.0.0.1:11434/v1',
    defaultModel: 'qwen2.5:7b',
    featured: true,
    models: [
      { id: 'qwen2.5:7b', name: 'Qwen2.5 7B' },
      { id: 'qwen3:8b', name: 'Qwen3 8B' },
      { id: 'deepseek-r1:8b', name: 'DeepSeek R1 8B', reasoning: true },
      { id: 'llama3.1:8b', name: 'Llama 3.1 8B' },
    ],
  },
]

interface AIDraft {
  metaAiBaseUrl: string
  metaAiModel: string
  metaAiApiKey: string
  metaAiTimeoutSec: string
  metaAiUseProxy: boolean
  metaAiProxyUrl: string
  metaAiTranslateEnabled: boolean
  metaAiScrapeEnabled: boolean
  metaAiSubReviewEnabled: boolean
}

function normalizeBase(raw: string): string {
  return raw.trim().replace(/\/+$/, '').toLowerCase()
}

function draftSnap(d: AIDraft): string {
  return JSON.stringify({
    metaAiBaseUrl: d.metaAiBaseUrl.trim(),
    metaAiModel: d.metaAiModel.trim(),
    metaAiApiKey: d.metaAiApiKey.trim(),
    metaAiTimeoutSec: d.metaAiTimeoutSec.trim(),
    metaAiUseProxy: d.metaAiUseProxy,
    metaAiProxyUrl: d.metaAiProxyUrl.trim(),
    metaAiTranslateEnabled: d.metaAiTranslateEnabled,
    metaAiScrapeEnabled: d.metaAiScrapeEnabled,
    metaAiSubReviewEnabled: d.metaAiSubReviewEnabled,
  })
}

export function AISettingsPanel() {
  const {
    systemSettings,
    setSystemSettings,
    setExtensions,
    bootstrapped,
    hasMetaAiKey,
    setHasMetaAiKey,
  } = useApp()

  const [draft, setDraft] = useState<AIDraft>({
    metaAiBaseUrl: '',
    metaAiModel: '',
    metaAiApiKey: '',
    metaAiTimeoutSec: '30',
    metaAiUseProxy: true,
    metaAiProxyUrl: '',
    metaAiTranslateEnabled: false,
    metaAiScrapeEnabled: false,
    metaAiSubReviewEnabled: false,
  })
  const [hasRedactedBase, setHasRedactedBase] = useState(false)
  const [hasRedactedProxy, setHasRedactedProxy] = useState(false)
  const hasRedactedBaseRef = useRef(false)
  const hasRedactedProxyRef = useRef(false)
  const commitAutoSaveRef = useRef<() => void>(() => {})
  const [presetCatalog, setPresetCatalog] = useState<AIPresetCatalog>({
    source: 'fallback',
    upstream: 'https://models.dev/api.json',
    updatedAt: '',
    providers: FALLBACK_AI_PRESETS,
  })
  const [presetsLoading, setPresetsLoading] = useState(false)
  const [testing, setTesting] = useState(false)
  const [testResult, setTestResult] = useState<{
    ok: boolean
    latencyMs?: number
    model?: string
    reply?: string
    error?: string
  } | null>(null)

  const initializedRef = useRef(false)
  const draftRef = useRef<AIDraft>(draft)
  const lastSavedSnapRef = useRef<string>('')
  const saveQueueRef = useRef<Promise<void>>(Promise.resolve())
  const mountedRef = useRef(true)
  const testReqSeqRef = useRef(0)
  const presetsReqSeqRef = useRef(0)
  const presetsBusyRef = useRef(false)

  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
    }
  }, [])

  useEffect(() => {
    if (initializedRef.current) return
    if (!bootstrapped) return
    const rawBase = String(systemSettings.metaAiBaseUrl || '')
    const rawProxy = String(systemSettings.metaAiProxyUrl || '')
    const next: AIDraft = {
      metaAiBaseUrl: containsRedacted(rawBase) ? '' : rawBase,
      metaAiModel: String(systemSettings.metaAiModel || ''),
      metaAiApiKey: '',
      metaAiTimeoutSec: String(systemSettings.metaAiTimeoutSec || 30),
      metaAiUseProxy: systemSettings.metaAiUseProxy !== false,
      metaAiProxyUrl: containsRedacted(rawProxy) ? '' : rawProxy,
      metaAiTranslateEnabled: Boolean(systemSettings.metaAiTranslateEnabled),
      metaAiScrapeEnabled: Boolean(systemSettings.metaAiScrapeEnabled),
      metaAiSubReviewEnabled: Boolean(systemSettings.metaAiSubReviewEnabled),
    }
    hasRedactedBaseRef.current = containsRedacted(rawBase)
    hasRedactedProxyRef.current = containsRedacted(rawProxy)
    setHasRedactedBase(hasRedactedBaseRef.current)
    setHasRedactedProxy(hasRedactedProxyRef.current)
    draftRef.current = next
    setDraft(next)
    lastSavedSnapRef.current = draftSnap(next)
    initializedRef.current = true
  }, [bootstrapped, systemSettings])

  useEffect(() => {
    let cancelled = false
    const seq = ++presetsReqSeqRef.current
    setPresetsLoading(true)
    api.getAIPresets(false)
      .then(res => {
        if (cancelled || !mountedRef.current || presetsReqSeqRef.current !== seq) return
        if (res && Array.isArray(res.providers) && res.providers.length > 0) {
          setPresetCatalog(res)
        }
      })
      .catch(() => { /* keep fallback presets quietly */ })
      .finally(() => {
        if (!cancelled && mountedRef.current && presetsReqSeqRef.current === seq) setPresetsLoading(false)
      })
    return () => {
      cancelled = true
    }
  }, [])

  const handleRefreshPresets = async () => {
    if (presetsBusyRef.current) return
    const seq = ++presetsReqSeqRef.current
    presetsBusyRef.current = true
    setPresetsLoading(true)
    try {
      const res = await api.getAIPresets(true)
      if (!mountedRef.current || presetsReqSeqRef.current !== seq) return
      if (res && Array.isArray(res.providers) && res.providers.length > 0) {
        setPresetCatalog(res)
        if (res.stale) {
          toast.warning('预设源暂不可达，已保留当前预设')
        } else {
          toast.success(`已同步 ${res.providers.length} 个服务商预设`)
        }
      }
    } catch (e: any) {
      if (mountedRef.current && presetsReqSeqRef.current === seq) {
        toast.warning(e?.message || '同步预设失败，已保留当前预设')
      }
    } finally {
      if (presetsReqSeqRef.current === seq) {
        presetsBusyRef.current = false
        if (mountedRef.current) setPresetsLoading(false)
      }
    }
  }

  const commitAutoSave = () => {
    const run = async () => {
      if (!initializedRef.current || !bootstrapped) return
      const cur = draftRef.current
      const base = cur.metaAiBaseUrl.trim()
      if (base && !containsRedacted(base) && !/^https?:\/\/\S+$/i.test(base)) {
        toast.error('AI 接口地址需以 http:// 或 https:// 开头', { id: 'settings-autosave-err' })
        return
      }
      const timeoutNum = Number(cur.metaAiTimeoutSec || 30)
      if (!Number.isFinite(timeoutNum) || !Number.isInteger(timeoutNum) || timeoutNum < 5 || timeoutNum > 120) {
        toast.error('请求超时须为 5–120 之间的整数（秒）', { id: 'settings-autosave-err' })
        return
      }
      const proxy = cur.metaAiProxyUrl.trim()
      if (proxy && !containsRedacted(proxy) && !/^(https?|socks5h?):\/\/\S+$/i.test(proxy)) {
        toast.error('独立代理地址需以 http://、https:// 或 socks5:// 开头', { id: 'settings-autosave-err' })
        return
      }
      const snap = draftSnap(cur)
      if (snap === lastSavedSnapRef.current) return

      const patch: Record<string, any> = {
        metaAiModel: cur.metaAiModel.trim(),
        metaAiTimeoutSec: timeoutNum,
        metaAiUseProxy: Boolean(cur.metaAiUseProxy),
        metaAiTranslateEnabled: Boolean(cur.metaAiTranslateEnabled),
        metaAiScrapeEnabled: Boolean(cur.metaAiScrapeEnabled),
        metaAiSubReviewEnabled: Boolean(cur.metaAiSubReviewEnabled),
      }
      // Never write back redacted placeholders; only send baseUrl/proxyUrl when the user actually provided a value (or cleared a non-redacted one).
      const sendBase = !containsRedacted(base) && (base !== '' || !hasRedactedBaseRef.current)
      if (sendBase) patch.metaAiBaseUrl = base
      const sendProxy = !containsRedacted(proxy) && (proxy !== '' || !hasRedactedProxyRef.current)
      if (sendProxy) patch.metaAiProxyUrl = proxy

      const keyVal = cur.metaAiApiKey.trim()
      if (keyVal && containsRedacted(keyVal)) {
        toast.error('API 密钥不能包含脱敏占位符，请留空保留或重新输入', { id: 'settings-autosave-err' })
        return
      }
      if (keyVal) patch.metaAiApiKey = keyVal

      try {
        const saved = await api.saveSettings(patch)
        if (mountedRef.current) {
          if (keyVal) setHasMetaAiKey(true)
          else if (saved && typeof saved.hasMetaAiKey === 'boolean') setHasMetaAiKey(saved.hasMetaAiKey)
        }

        const savedBaseStr = typeof saved?.metaAiBaseUrl === 'string' ? saved.metaAiBaseUrl : ''
        const savedProxyStr = typeof saved?.metaAiProxyUrl === 'string' ? saved.metaAiProxyUrl : ''
        const baseHasCred = sendBase && (containsRedacted(savedBaseStr) || /^https?:\/\/[^/@\s]+@|[?#]/i.test(base))
        const proxyHasCred = sendProxy && (containsRedacted(savedProxyStr) || /^(https?|socks5h?):\/\/[^/@\s]+@|[?#]/i.test(proxy))
        const nextRedactedBase = sendBase ? baseHasCred : hasRedactedBaseRef.current
        const nextRedactedProxy = sendProxy ? proxyHasCred : hasRedactedProxyRef.current
        hasRedactedBaseRef.current = nextRedactedBase
        hasRedactedProxyRef.current = nextRedactedProxy
        if (mountedRef.current) {
          setHasRedactedBase(nextRedactedBase)
          setHasRedactedProxy(nextRedactedProxy)
        }

        const savedCleared: AIDraft = {
          ...cur,
          metaAiBaseUrl: baseHasCred ? '' : base,
          metaAiModel: cur.metaAiModel.trim(),
          metaAiApiKey: '',
          metaAiTimeoutSec: String(timeoutNum),
          metaAiProxyUrl: proxyHasCred ? '' : proxy,
        }
        lastSavedSnapRef.current = draftSnap(savedCleared)

        const latest = draftRef.current
        const clearKey = Boolean(keyVal) && latest.metaAiApiKey.trim() === keyVal
        const clearBase = baseHasCred && latest.metaAiBaseUrl.trim() === base
        const clearProxy = proxyHasCred && latest.metaAiProxyUrl.trim() === proxy
        if (clearKey || clearBase || clearProxy) {
          const mergedLatest: AIDraft = {
            ...latest,
            ...(clearKey ? { metaAiApiKey: '' } : {}),
            ...(clearBase ? { metaAiBaseUrl: '' } : {}),
            ...(clearProxy ? { metaAiProxyUrl: '' } : {}),
          }
          draftRef.current = mergedLatest
          if (mountedRef.current) {
            setDraft(mergedLatest)
          }
        }
        setSystemSettings(prev => ({
          ...prev,
          ...(sendBase ? { metaAiBaseUrl: baseHasCred ? '<redacted>' : base } : {}),
          metaAiModel: cur.metaAiModel.trim(),
          metaAiTimeoutSec: timeoutNum,
          metaAiUseProxy: Boolean(cur.metaAiUseProxy),
          ...(sendProxy ? { metaAiProxyUrl: proxyHasCred ? '<redacted>' : proxy } : {}),
          metaAiTranslateEnabled: Boolean(cur.metaAiTranslateEnabled),
          metaAiScrapeEnabled: Boolean(cur.metaAiScrapeEnabled),
          metaAiSubReviewEnabled: Boolean(cur.metaAiSubReviewEnabled),
        }))
        setExtensions(prev =>
          prev.map(x => {
            if (x.id !== 'ext_zh') return x
            return {
              ...x,
              config: { ...(x.config || {}), aiFallback: Boolean(cur.metaAiTranslateEnabled) },
              fields: x.fields.map(f => (f.k === 'aiFallback' ? { ...f, val: Boolean(cur.metaAiTranslateEnabled) } : f)),
            }
          }),
        )
        const now = new Date()
        const hhmmss = `${String(now.getHours()).padStart(2, '0')}:${String(now.getMinutes()).padStart(2, '0')}:${String(now.getSeconds()).padStart(2, '0')}`
        toast.success(`已自动保存 · AI 设置 · ${hhmmss}`, { id: 'settings-autosave', duration: 2500 })
        if (mountedRef.current && draftSnap(draftRef.current) !== lastSavedSnapRef.current) {
          commitAutoSaveRef.current()
        }
      } catch (e: any) {
        toast.error(e.message || '保存失败', { id: 'settings-autosave-err' })
      }
    }
    saveQueueRef.current = saveQueueRef.current.then(run, run)
  }
  commitAutoSaveRef.current = commitAutoSave

  const updateField = <K extends keyof AIDraft>(key: K, val: AIDraft[K], saveNow = false) => {
    const next = { ...draftRef.current, [key]: val }
    draftRef.current = next
    setDraft(next)
    if (key === 'metaAiBaseUrl' || key === 'metaAiModel' || key === 'metaAiApiKey' || key === 'metaAiProxyUrl' || key === 'metaAiUseProxy') {
      setTestResult(null)
    }
    if (saveNow) commitAutoSave()
  }

  const clearRedactedAIField = (field: 'base' | 'proxy') => {
    const patchKey = field === 'base' ? 'metaAiBaseUrl' : 'metaAiProxyUrl'
    const label = field === 'base' ? 'AI 接口地址' : 'AI 独立代理'
    const run = async () => {
      if (!initializedRef.current || !bootstrapped) return
      try {
        const saved = await api.saveSettings({ [patchKey]: '' })
        if (field === 'base') {
          hasRedactedBaseRef.current = false
          if (mountedRef.current) {
            setHasRedactedBase(false)
            if (saved && typeof saved.hasMetaAiKey === 'boolean') setHasMetaAiKey(saved.hasMetaAiKey)
          }
        } else {
          hasRedactedProxyRef.current = false
          if (mountedRef.current) setHasRedactedProxy(false)
        }
        const nextDraft: AIDraft = { ...draftRef.current, [patchKey]: '' }
        draftRef.current = nextDraft
        if (mountedRef.current) {
          setDraft(nextDraft)
          setTestResult(null)
        }
        try {
          const prevSnapObj = JSON.parse(lastSavedSnapRef.current || '{}') as Record<string, unknown>
          prevSnapObj[patchKey] = ''
          lastSavedSnapRef.current = JSON.stringify(prevSnapObj)
        } catch {
          // Keep existing snapshot if corrupted; next blur will re-sync safely.
        }
        setSystemSettings(prev => ({ ...prev, [patchKey]: '' }))
        toast.success(`已清空${label}`, { id: 'settings-autosave', duration: 2500 })
      } catch (e: any) {
        toast.error(e?.message || `清空${label}失败`, { id: 'settings-autosave-err' })
      }
    }
    saveQueueRef.current = saveQueueRef.current.then(run, run)
  }

  const providers = presetCatalog.providers.length > 0 ? presetCatalog.providers : FALLBACK_AI_PRESETS

  const activeProvider = useMemo(() => {
    const curBase = normalizeBase(draft.metaAiBaseUrl)
    if (!curBase) return undefined
    return providers.find(p => normalizeBase(p.baseUrl) === curBase)
  }, [providers, draft.metaAiBaseUrl])

  const providerOptions = useMemo(
    () => providers.map(p => ({ value: p.id, label: p.name, keywords: p.id })),
    [providers],
  )

  const modelOptions = useMemo(
    () => (activeProvider?.models || []).map(m => ({ value: m.id, label: m.id, keywords: m.name || '' })),
    [activeProvider],
  )

  const handleSelectProvider = (providerId: string) => {
    const target = providers.find(p => p.id === providerId)
    if (!target) return
    const curModel = draftRef.current.metaAiModel.trim()
    const modelMatches = target.models.some(m => m.id === curModel)
    const nextModel = modelMatches ? curModel : (target.defaultModel || target.models[0]?.id || curModel)
    const next: AIDraft = {
      ...draftRef.current,
      metaAiBaseUrl: target.baseUrl,
      metaAiModel: nextModel,
    }
    draftRef.current = next
    setDraft(next)
    setTestResult(null)
    commitAutoSave()
  }

  const handleTest = async () => {
    const cur = draftRef.current
    const base = cur.metaAiBaseUrl.trim()
    if (!base && !hasRedactedBase) {
      setTestResult({ ok: false, error: '请先填写接口地址' })
      return
    }
    const seq = ++testReqSeqRef.current
    setTesting(true)
    setTestResult(null)
    try {
      const timeoutNum = Number(cur.metaAiTimeoutSec || 30)
      const trimmedProxy = cur.metaAiProxyUrl.trim()
      const useSavedProxy = !trimmedProxy && hasRedactedProxyRef.current
      const res = await api.testAI({
        baseUrl: base,
        apiKey: cur.metaAiApiKey.trim() || undefined,
        model: cur.metaAiModel.trim(),
        useProxy: Boolean(cur.metaAiUseProxy),
        proxyUrl: trimmedProxy || undefined,
        ...(useSavedProxy ? { useSavedProxy: true } : {}),
        timeoutSec: Number.isFinite(timeoutNum) && timeoutNum >= 5 && timeoutNum <= 120 ? Math.round(timeoutNum) : 30,
      })
      if (mountedRef.current && seq === testReqSeqRef.current) setTestResult(res)
    } catch (e: any) {
      if (mountedRef.current && seq === testReqSeqRef.current) {
        setTestResult({ ok: false, error: e.message || '测试请求失败' })
      }
    } finally {
      if (mountedRef.current && seq === testReqSeqRef.current) setTesting(false)
    }
  }

  const showCustomProxy = !draft.metaAiUseProxy || draft.metaAiProxyUrl.trim() !== '' || hasRedactedProxy

  return (
    <div className="space-y-4">
      <SettingsPageHeader
        title="AI 设置"
        desc="统一配置 OpenAI 兼容模型接口，供翻译、刮削与订阅筛选使用。"
      />

      <SettingsCard
        title="模型接口"
        action={
          <KButton variant="outline" size="sm" disabled={testing} onClick={() => void handleTest()}>
            {testing ? '测试中...' : '测试连通'}
          </KButton>
        }
      >
        <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
          <SettingsField
            label="服务商"
            action={
              <button
                type="button"
                disabled={presetsLoading}
                onClick={() => void handleRefreshPresets()}
                className="inline-flex items-center gap-1 rounded-md px-1 py-0.5 text-[11.5px] font-medium text-muted-foreground transition-colors hover:text-foreground disabled:opacity-50"
              >
                <IconRefresh className={cn('h-3 w-3', presetsLoading && 'animate-spin')} />
                {presetsLoading ? '同步中' : '同步预设'}
              </button>
            }
          >
            <KSearchSelect
              aria-label="AI 服务商"
              value={activeProvider?.id ?? ''}
              onValueChange={handleSelectProvider}
              options={providerOptions}
              placeholder="自定义接口"
              searchPlaceholder="搜索服务商..."
              emptyText="未找到匹配的服务商"
            />
          </SettingsField>

          <SettingsField label="模型">
            <KCombobox
              aria-label="AI 模型"
              value={draft.metaAiModel}
              options={modelOptions}
              placeholder="gpt-4o-mini / deepseek-chat"
              emptyText="无匹配预设，可直接使用自定义模型名"
              onChange={v => updateField('metaAiModel', v)}
              onSelect={modelId => updateField('metaAiModel', modelId, true)}
              onBlur={commitAutoSave}
            />
          </SettingsField>

          <SettingsField
            label="接口地址"
            action={hasRedactedBase ? (
              <button type="button" onClick={() => clearRedactedAIField('base')} className="text-[11.5px] text-muted-foreground hover:text-foreground">
                清空
              </button>
            ) : undefined}
          >
            <KInput
              aria-label="AI 接口地址"
              className="font-mono text-[12px]"
              placeholder={hasRedactedBase ? '已配置（含凭据），留空保持不变' : 'https://api.openai.com/v1'}
              value={draft.metaAiBaseUrl}
              onChange={e => updateField('metaAiBaseUrl', e.target.value)}
              onBlur={commitAutoSave}
            />
          </SettingsField>

          <SettingsField label="API 密钥">
            <KInput
              aria-label="AI API 密钥"
              type="password"
              className="font-mono text-[12px]"
              placeholder={hasMetaAiKey ? '已配置，留空保持不变' : '输入 API Key'}
              value={draft.metaAiApiKey}
              onChange={e => updateField('metaAiApiKey', e.target.value)}
              onBlur={commitAutoSave}
            />
          </SettingsField>
        </div>

        <div className="border-t border-border/70 pt-3">
          <SwitchRow
            borderless
            title="复用全局网络代理"
            desc="请求模型接口时走「设置 → 常规」中的全局代理"
            checked={draft.metaAiUseProxy}
            onCheckedChange={v => updateField('metaAiUseProxy', v, true)}
          />
          <div className="mt-3 grid grid-cols-1 gap-4 sm:grid-cols-2">
            <SettingsField label="请求超时 (5–120 秒)">
              <KInput
                aria-label="AI 请求超时"
                type="number"
                min={5}
                max={120}
                className="num"
                value={draft.metaAiTimeoutSec}
                onChange={e => updateField('metaAiTimeoutSec', e.target.value)}
                onBlur={commitAutoSave}
              />
            </SettingsField>
            {showCustomProxy && (
              <SettingsField
                label="独立代理地址（留空直连）"
                action={hasRedactedProxy ? (
                  <button type="button" onClick={() => clearRedactedAIField('proxy')} className="text-[11.5px] text-muted-foreground hover:text-foreground">
                    清空
                  </button>
                ) : undefined}
              >
                <KInput
                  aria-label="AI 独立代理地址"
                  className="font-mono text-[12px]"
                  placeholder={hasRedactedProxy ? '已配置（含凭据），留空保持不变' : 'http://127.0.0.1:7890'}
                  value={draft.metaAiProxyUrl}
                  onChange={e => updateField('metaAiProxyUrl', e.target.value)}
                  onBlur={commitAutoSave}
                />
              </SettingsField>
            )}
          </div>
        </div>

        {testResult && (
          <div
            className={cn(
              'rounded-xl border px-3.5 py-2.5 text-[12.5px] leading-relaxed',
              testResult.ok
                ? 'border-[hsl(var(--success)/0.35)] bg-[hsl(var(--success-soft))] success-text'
                : 'border-[hsl(var(--destructive)/0.35)] bg-[hsl(var(--destructive-soft))] destructive-text',
            )}
          >
            {testResult.ok ? (
              <span>
                连通成功
                {typeof testResult.latencyMs === 'number' ? ` · ${testResult.latencyMs} ms` : ''}
                {testResult.model ? ` · 模型 ${testResult.model}` : ''}
                {testResult.reply ? ` · 回复「${testResult.reply}」` : ''}
              </span>
            ) : (
              <span>{testResult.error || '连通测试失败'}</span>
            )}
          </div>
        )}
      </SettingsCard>

      <SettingsCard title="应用场景">
        <div>
          <SwitchRow
            title="用于元数据翻译"
            desc="常规来源缺少中文时，自动调用 AI 翻译标题、简介与标语。"
            checked={draft.metaAiTranslateEnabled}
            onCheckedChange={v => updateField('metaAiTranslateEnabled', v, true)}
          />
          <SwitchRow
            title="用于智能刮削"
            desc="文件名混乱或未命中时，先用 AI 提取片名、年份与类型再检索。"
            checked={draft.metaAiScrapeEnabled}
            onCheckedChange={v => updateField('metaAiScrapeEnabled', v, true)}
          />
          <SwitchRow
            title="用于订阅智能筛选"
            desc="候选资源难以按规则判断时，由 AI 结合规则组辅助筛选。"
            checked={draft.metaAiSubReviewEnabled}
            onCheckedChange={v => updateField('metaAiSubReviewEnabled', v, true)}
          />
        </div>
      </SettingsCard>
    </div>
  )
}
