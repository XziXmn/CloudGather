import React, { useState } from 'react'
import {
  IconAudit,
  IconChevronDown,
  IconChevronRight,
  IconComplete,
  IconCopy,
  IconCover,
  IconDisc,
  IconDownload,
  IconFilenameFix,
  IconFilter,
  IconInfo,
  IconPlug,
  IconRateLimit,
  IconRefresh,
  IconRewrite,
  IconScrape,
  IconSliders,
  IconStrmRename,
  IconTranslate,
  IconTv,
  type AppIconComponent,
} from '@/components/icons/AppIcons'
import { toast } from 'sonner'
import { STRM_RENAME_PRESETS, previewStrmRename, useApp } from '@/data/store'
import { api } from '@/lib/api'
import { copyText, cn, splitRegexTerms } from '@/lib/utils'
import {
  ConfirmModal,
  KButton,
  KDialog,
  KInput,
  KSelect,
  KSwitch,
  KTabs,
  StatusText,
  SwitchRow,
} from '@/components/kit/KitPrimitives'

const MEDIA_PLUGIN_IDS = new Set(['ext_audit', 'ext_scrape', 'ext_complete', 'ext_zh'])

const ASSET_STATE_LABEL: Record<string, string> = {
  OK: '正常',
  DUPLICATE: '重复版本',
  DEAD_LINK: '失效链接',
  UNMATCHED: '未识别',
  MISSING: '疑似缺集',
}

function PluginIcon(id: string): AppIconComponent {
  switch (id) {
    case 'ext_audit': return IconAudit
    case 'ext_scrape': return IconScrape
    case 'ext_complete': return IconComplete
    case 'ext_zh': return IconTranslate
    case 'ext_rewrite': return IconRewrite
    case 'ext_clean': return IconFilenameFix
    case 'ext_fnos': return IconTv
    case 'ext_iso': return IconDisc
    case 'ext_skip': return IconFilter
    case 'ext_name': return IconStrmRename
    case 'ext_delay': return IconRateLimit
    case 'ext_scan': return IconSliders
    case 'ext_thumb': return IconCover
    default: return IconPlug
  }
}

function isSensitiveKey(key: string): boolean {
  const k = key.toLowerCase()
  return k.includes('token') || k.includes('secret') || k.includes('password') || k.includes('apikey')
}

function escapeTomlString(s: string): string {
  return s.replace(/\\/g, '\\\\').replace(/"/g, '\\"')
}

export function PluginsView() {
  const {
    extensions,
    setExtensions,
    webhookToken,
    setWebhookToken,
    mediaWarp,
    addAudit,
    backendOnline,
    systemSettings,
    setSystemSettings,
    storages,
    hasTmdbKey,
    setHasTmdbKey,
    hasBangumiToken,
    setHasBangumiToken,
    hasFanartKey,
    setHasFanartKey,
    hasMetaAiKey,
    setHasMetaAiKey,
    metadataCacheCount,
    setMetadataCacheCount,
    mediaAssets,
    setMediaAssets,
    auditStats,
    setAuditStats,
    pluginsTab,
    setPluginsTab,
    openPluginId,
    setOpenPluginId,
  } = useApp()

  const tab = pluginsTab || 'ext'
  const setTab = setPluginsTab

  const [activeExtDraft, setActiveExtDraft] = useState<typeof extensions[0] | null>(null)
  const [savingPluginId, setSavingPluginId] = useState<string | null>(null)
  const [clearingMetaCache, setClearingMetaCache] = useState(false)
  const [userscriptBusy, setUserscriptBusy] = useState(false)

  // Health Audit workbench state
  const auditDefaultDir = String(extensions.find(e => e.id === 'ext_audit')?.fields.find(f => f.k === 'auditDir')?.val || '')
  const [auditSubDir, setAuditSubDir] = useState(auditDefaultDir)
  const [auditingLib, setAuditingLib] = useState(false)
  const [auditTruncated, setAuditTruncated] = useState(false)
  const [assetFilter, setAssetFilter] = useState('ALL')
  const [customRenameSample, setCustomRenameSample] = useState('')

  // Webhook state
  const [openAcc, setOpenAcc] = useState<Record<string, boolean>>({ cd2: true })
  const [cd2On, setCd2On] = useState(Boolean(systemSettings.cd2Enabled ?? false))
  const [cd2Mappings, setCd2Mappings] = useState<Array<{ serverPrefix: string; storageId: string; storagePrefix: string }>>(
    Array.isArray(systemSettings.cd2Mappings) ? systemSettings.cd2Mappings : [],
  )
  const [mpOn, setMpOn] = useState(Boolean(systemSettings.mpEnabled ?? false))
  const [mpMappings, setMpMappings] = useState<Array<{ serverPrefix: string; storageId: string; storagePrefix: string }>>(
    Array.isArray(systemSettings.mpMappings) ? systemSettings.mpMappings : [],
  )
  const [embyDelOn, setEmbyDelOn] = useState(Boolean(systemSettings.embyDeleteSync ?? false))
  const [embyDelConfirmOpen, setEmbyDelConfirmOpen] = useState(false)
  const [embyPrefix, setEmbyPrefix] = useState(String(systemSettings.embyStrmPrefix || '/strm'))
  const [whDebounce, setWhDebounce] = useState(String(systemSettings.webhookDebounceSec ?? 2))
  const [whDelay, setWhDelay] = useState(String(systemSettings.webhookDelaySec ?? 0))
  const [savingWh, setSavingWh] = useState(false)
  const [testingWh, setTestingWh] = useState(false)
  const [testPayload, setTestPayload] = useState('{"event":"a_task","task":{"name":"movie_task","storage_path":"/movie/Dune (2024)"}}')
  const [testResult, setTestResult] = useState('')
  const [resetConfirm, setResetConfirm] = useState(false)
  const [codeModal, setCodeModal] = useState<{ title: string; code: string } | null>(null)

  React.useEffect(() => {
    setAuditSubDir(auditDefaultDir)
  }, [auditDefaultDir])

  const lastSyncedWhRef = React.useRef<Record<string, any> | null>(null)
  const forceSyncWhKeysRef = React.useRef<Set<string>>(new Set())
  const whDraftsRef = React.useRef({ whDebounce, whDelay, cd2Mappings, mpMappings, embyPrefix })
  whDraftsRef.current = { whDebounce, whDelay, cd2Mappings, mpMappings, embyPrefix }

  React.useEffect(() => {
    const prev = lastSyncedWhRef.current
    const forced = forceSyncWhKeysRef.current
    forceSyncWhKeysRef.current = new Set()
    const debounceClean = forced.has('webhookDebounceSec') || !prev || (
      whDraftsRef.current.whDebounce === String(prev.webhookDebounceSec ?? 2)
    )
    const delayClean = forced.has('webhookDelaySec') || !prev || (
      whDraftsRef.current.whDelay === String(prev.webhookDelaySec ?? 0)
    )
    const cd2Clean = forced.has('cd2Mappings') || !prev || (
      JSON.stringify(whDraftsRef.current.cd2Mappings) === JSON.stringify(Array.isArray(prev.cd2Mappings) ? prev.cd2Mappings : [])
    )
    const mpClean = forced.has('mpMappings') || !prev || (
      JSON.stringify(whDraftsRef.current.mpMappings) === JSON.stringify(Array.isArray(prev.mpMappings) ? prev.mpMappings : [])
    )
    const embyPrefixClean = forced.has('embyStrmPrefix') || !prev || (
      whDraftsRef.current.embyPrefix === String(prev.embyStrmPrefix || '/strm')
    )
    setCd2On(Boolean(systemSettings.cd2Enabled ?? false))
    setMpOn(Boolean(systemSettings.mpEnabled ?? false))
    setEmbyDelOn(Boolean(systemSettings.embyDeleteSync ?? false))
    if (cd2Clean && Array.isArray(systemSettings.cd2Mappings)) setCd2Mappings(systemSettings.cd2Mappings)
    if (mpClean && Array.isArray(systemSettings.mpMappings)) setMpMappings(systemSettings.mpMappings)
    if (embyPrefixClean && systemSettings.embyStrmPrefix !== undefined) setEmbyPrefix(String(systemSettings.embyStrmPrefix || '/strm'))
    if (debounceClean) setWhDebounce(String(systemSettings.webhookDebounceSec ?? 2))
    if (delayClean) setWhDelay(String(systemSettings.webhookDelaySec ?? 0))
    const mergedPrev: Record<string, any> = prev ? { ...prev } : { ...systemSettings }
    mergedPrev.cd2Enabled = systemSettings.cd2Enabled
    mergedPrev.mpEnabled = systemSettings.mpEnabled
    mergedPrev.embyDeleteSync = systemSettings.embyDeleteSync
    if (cd2Clean) mergedPrev.cd2Mappings = systemSettings.cd2Mappings
    if (mpClean) mergedPrev.mpMappings = systemSettings.mpMappings
    if (embyPrefixClean) mergedPrev.embyStrmPrefix = systemSettings.embyStrmPrefix
    if (debounceClean) mergedPrev.webhookDebounceSec = systemSettings.webhookDebounceSec
    if (delayClean) mergedPrev.webhookDelaySec = systemSettings.webhookDelaySec
    lastSyncedWhRef.current = mergedPrev
  }, [systemSettings])

  // Auto-open a plugin config modal when navigated from Files / Settings deep link
  React.useEffect(() => {
    if (!openPluginId) return
    if (openPluginId === 'ext_audit') {
      setTab('audit')
      setOpenPluginId(null)
      return
    }
    const found = extensions.find(x => x.id === openPluginId)
    if (found) {
      setTab('ext')
      setActiveExtDraft(JSON.parse(JSON.stringify(found)))
      setOpenPluginId(null)
    }
  }, [openPluginId, extensions, setOpenPluginId, setTab])

  const mediaPlugins = extensions.filter(e => MEDIA_PLUGIN_IDS.has(e.id))
  const rulePlugins = extensions.filter(e => !MEDIA_PLUGIN_IDS.has(e.id))

  const saveWebhookPatch = async (patch: Record<string, any>) => {
    const nextPatch: Record<string, any> = { ...patch }
    const shouldValidatePrefix = patch.embyDeleteSync === true || ('embyStrmPrefix' in patch && embyDelOn)
    if (shouldValidatePrefix) {
      const targetPrefix = String(patch.embyStrmPrefix ?? embyPrefix).trim()
      if (!targetPrefix || targetPrefix === '/' || !targetPrefix.startsWith('/') || targetPrefix.includes('..')) {
        toast.error('Emby STRM 根路径必须以 / 开头，且不能为根目录 / 或包含 ..')
        return false
      }
      if (patch.embyDeleteSync === true) {
        nextPatch.embyStrmPrefix = targetPrefix
      }
    }
    setSavingWh(true)
    try {
      const saved = backendOnline
        ? await api.saveSettings(nextPatch)
        : { ...systemSettings, ...nextPatch }
      for (const k of Object.keys(nextPatch)) forceSyncWhKeysRef.current.add(k)
      setSystemSettings(saved)
      toast.success('Webhook 设置已保存')
      return true
    } catch (e: any) {
      toast.error(`保存失败：${e.message}`)
      return false
    } finally {
      setSavingWh(false)
    }
  }

  const resolvedBase = (mediaWarp.baseUrl || (typeof window !== 'undefined' ? window.location.origin : 'http://127.0.0.1:8086')).replace(/\/$/, '')
  const webhookUrl = `${resolvedBase}/webhook/${webhookToken}`

  const validatePluginDraft = (draft: typeof extensions[0]): string => {
    const map = Object.fromEntries(draft.fields.map(f => [f.k, f.val]))
    if (draft.id === 'ext_delay') {
      const mn = Number(map.minMs ?? 0)
      const mx = Number(map.maxMs ?? 0)
      if (!Number.isFinite(mn) || !Number.isFinite(mx) || mn < 0 || mx < mn) {
        return '请求限速须满足 0 ≤ 最小延时 ≤ 最大延时'
      }
    }
    if (draft.id === 'ext_scan' && String(map.ignoreRegex || '').trim()) {
      try { new RegExp(String(map.ignoreRegex).trim()) } catch { return '忽略路径正则表达式语法有误' }
    }
    if (draft.id === 'ext_rewrite' && Boolean(map.regex) && String(map.from || '').trim()) {
      try { new RegExp(String(map.from)) } catch { return '链接替换正则表达式语法有误' }
    }
    if (draft.id === 'ext_scrape' && String(map.proxyUrl || '').trim()) {
      const pu = String(map.proxyUrl).trim()
      if (!/^(https?|socks5h?):\/\/\S+$/i.test(pu)) {
        return '网络代理地址需以 http://、https:// 或 socks5:// 开头'
      }
    }
    if (draft.id === 'ext_thumb') {
      const sec = Number(map.sec ?? 0)
      const width = Number(map.width ?? 0)
      if (!Number.isFinite(sec) || sec < 0 || !Number.isFinite(width) || width < 0) {
        return '抽帧时间点与输出宽度必须为非负数字'
      }
    }
    if (draft.id === 'ext_skip' && Boolean(map.useRegex) && String(map.words || '').trim()) {
      for (const w of splitRegexTerms(String(map.words))) {
        try { new RegExp(w) } catch { return `过滤正则「${w}」语法有误` }
      }
    }
    if (draft.id === 'ext_name') {
      const mlRaw = String(map.maxTitleLen ?? '24').trim()
      const ml = mlRaw === '' ? 0 : Number(mlRaw)
      if (!Number.isFinite(ml) || !Number.isInteger(ml) || ml < 0 || ml > 200) {
        return '片名最大字数须为 0–200 的整数'
      }
    }
    if (draft.id === 'ext_fnos') {
      const dbRaw = String(map.debounce ?? '8').trim()
      const db = dbRaw === '' ? 0 : Number(dbRaw)
      if (!Number.isFinite(db) || db < 0 || db > 3600) {
        return '飞牛刷新合并等待时间须在 0–3600 秒之间'
      }
    }
    if (draft.id === 'ext_scan') {
      const mn = String(map.minSizeMB ?? '0').trim() === '' ? 0 : Number(map.minSizeMB)
      const mx = String(map.maxSizeMB ?? '0').trim() === '' ? 0 : Number(map.maxSizeMB)
      if (!Number.isFinite(mn) || !Number.isFinite(mx) || mn < 0 || mx < 0) {
        return '文件大小限制必须为非负数字'
      }
      if (mx > 0 && mx < mn) {
        return '最大体积不能小于最小体积（设为 0 表示不限）'
      }
    }
    if (draft.id === 'ext_scrape') {
      const maRaw = String(map.maxActors ?? '15').trim()
      const ma = maRaw === '' ? 0 : Number(maRaw)
      if (!Number.isFinite(ma) || !Number.isInteger(ma) || ma < 0 || ma > 100) {
        return '演员表最大数量须为 0–100 的整数'
      }
      const ccRaw = String(map.concurrency ?? '4').trim()
      const cc = ccRaw === '' ? 4 : Number(ccRaw)
      if (!Number.isFinite(cc) || !Number.isInteger(cc) || cc < 1 || cc > 8) {
        return '并发刮削线程数须为 1–8 的整数'
      }
    }
    if (draft.id === 'ext_complete') {
      const ccRaw = String(map.concurrency ?? '4').trim()
      const cc = ccRaw === '' ? 4 : Number(ccRaw)
      if (!Number.isFinite(cc) || !Number.isInteger(cc) || cc < 1 || cc > 8) {
        return '并发补全线程数须为 1–8 的整数'
      }
    }
    if (draft.id === 'ext_zh' && Boolean(map.aiFallback) && String(map.aiBaseUrl || '').trim()) {
      if (!/^https?:\/\/\S+$/i.test(String(map.aiBaseUrl).trim())) {
        return 'AI 接口地址须以 http:// 或 https:// 开头'
      }
    }
    return ''
  }

  const renderPluginCard = (ext: typeof extensions[0]) => {
    const Icon = PluginIcon(ext.id)
    const isAudit = ext.id === 'ext_audit'
    const isScrape = ext.id === 'ext_scrape'
    return (
      <div
        key={ext.id}
        className={cn(
          'task-card relative flex flex-col justify-between gap-3 p-4 transition-colors',
          !ext.enabled && 'border-dashed bg-subtle/40',
        )}
      >
        <button
          type="button"
          aria-label={`配置插件 ${ext.name}`}
          onClick={() => {
            if (isAudit) setTab('audit')
            else setActiveExtDraft(JSON.parse(JSON.stringify(ext)))
          }}
          className="absolute inset-0 z-0 rounded-[inherit] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/45"
        />
        <div className="pointer-events-none relative z-10 space-y-2.5">
          <div className="flex items-start justify-between gap-3">
            <div className="grid h-8 w-8 shrink-0 place-items-center rounded-lg border border-border bg-subtle text-foreground/80">
              <Icon className="h-4 w-4" />
            </div>
            <div className="pointer-events-auto">
              <KSwitch
                checked={ext.enabled}
                disabled={savingPluginId === ext.id}
                onCheckedChange={async v => {
                  const cfg = Object.fromEntries(ext.fields.map(f => [f.k, f.val]))
                  setSavingPluginId(ext.id)
                  try {
                    if (backendOnline) {
                      await api.savePlugin(ext.id, v, cfg)
                    }
                    setExtensions(prev => prev.map(x => (x.id === ext.id ? { ...x, enabled: v } : x)))
                    toast.success(`${v ? '已启用' : '已停用'}「${ext.name}」`)
                  } catch (e: any) {
                    toast.error(e.message)
                  } finally {
                    setSavingPluginId(null)
                  }
                }}
                aria-label={`启用或停用 ${ext.name}`}
              />
            </div>
          </div>
          <div>
            <div className="flex flex-wrap items-center gap-1.5">
              <span className="truncate text-[14.5px] font-semibold text-foreground">{ext.name}</span>
              {isScrape && (hasTmdbKey || hasBangumiToken || hasFanartKey) && (
                <span className="rounded bg-[hsl(var(--success-soft))] px-1.5 py-0.5 text-[10.5px] font-medium success-text">
                  已配密钥
                </span>
              )}
              {ext.id === 'ext_zh' && hasMetaAiKey && (
                <span className="rounded bg-[hsl(var(--success-soft))] px-1.5 py-0.5 text-[10.5px] font-medium success-text">
                  已配密钥
                </span>
              )}
            </div>
            <p className="mt-1 line-clamp-2 text-[12.5px] leading-relaxed text-muted-foreground">
              {ext.desc.replace(/-poster\/-thumb\/\.zh-CN/g, '\u2011poster/\u2011thumb/.zh\u2011CN')}
            </p>
          </div>
        </div>
        <div className="pointer-events-none relative z-10 flex items-center justify-between pt-0.5 text-[12px]">
          <StatusText tone={ext.enabled ? 'success' : 'muted'}>{ext.enabled ? '已启用' : '已停用'}</StatusText>
          <span className="inline-flex items-center gap-0.5 text-muted-foreground">
            <span>{isAudit ? '打开巡检' : '点击配置'}</span>
            <IconChevronRight className="h-3.5 w-3.5" />
          </span>
        </div>
      </div>
    )
  }

  const runHealthAudit = async () => {
    setAuditingLib(true)
    try {
      if (backendOnline) {
        const res = await api.runLibraryAudit(auditSubDir.trim())
        setAuditStats(res.stats)
        setMediaAssets(res.assets)
        setAuditTruncated(Boolean(res.truncated))
        toast.success(`巡检完成：共扫描 ${res.stats.total} 项`)
      } else {
        setAuditStats({ total: 128, ok: 123, duplicate: 2, deadLink: 1, unmatched: 1, missing: 1 })
        setMediaAssets([
          { id: 'd1', mediaType: 'movie', title: 'Dune 2024', localPath: '/movies/Dune.2024.1080p.mkv', state: 'DUPLICATE', detail: '存在 1080p 与 4K 双版本' },
          { id: 'd2', mediaType: 'strm', title: 'Broken Link', localPath: '/strm/Broken.strm', state: 'DEAD_LINK', detail: '目标地址为空或无效' },
          { id: 'd3', mediaType: 'episode', title: 'Frieren', localPath: '/strm/Frieren', state: 'MISSING', detail: '疑似缺失 S01E02' },
          { id: 'd4', mediaType: 'movie', title: 'Sample_Clip.mkv', localPath: '/movies/Sample_Clip.mkv', state: 'UNMATCHED', detail: '未能提取标准片名或年份' },
        ])
        toast.success('模拟巡检完成：发现 4 项待留意')
      }
    } catch (e: any) {
      toast.error(`巡检失败：${e.message}`)
    } finally {
      setAuditingLib(false)
    }
  }

  const filteredAssets = mediaAssets.filter(a => assetFilter === 'ALL' || a.state === assetFilter)

  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-end justify-between gap-4 pt-2">
        <div>
          <h1 className="text-[22px] font-semibold tracking-tight text-foreground">插件</h1>
          <p className="mt-0.5 text-[13px] text-muted-foreground">
            {tab === 'ext'
              ? `管理 ${extensions.length} 款内置插件（媒体识别增强 + STRM 与同步规则），工作流节点可随时挂载或覆盖`
              : tab === 'audit'
                ? '一键排查本地媒体库缺集、1080p/4K 重片、失效 STRM 链接与未识别文件'
                : '外部工具事件回调与目录映射'}
          </p>
        </div>
        <KTabs
          layoutId="plugins-main-tabs"
          value={tab}
          onValueChange={setTab}
          items={[
            { value: 'ext', label: '内置插件', count: extensions.length },
            { value: 'audit', label: '健康巡检' },
            { value: 'webhook', label: 'Webhook' },
          ]}
        />
      </div>

      {tab === 'ext' && (
        <div className="space-y-6">
          <div className="flex items-center gap-2 rounded-xl border border-border bg-subtle px-4 py-2.5 text-[12.5px] text-muted-foreground">
            <IconInfo className="h-4 w-4 shrink-0 text-muted-foreground" />
            <span>生效优先级：<strong className="text-foreground">全局插件默认</strong> ＜ <strong className="text-foreground">工作流节点 / 挂件覆盖</strong> ＜ <strong className="text-foreground">单次 Webhook 覆盖</strong>。</span>
          </div>

          <section className="space-y-3">
            <div className="flex items-baseline justify-between gap-2">
              <h2 className="text-[15px] font-semibold text-foreground">媒体识别与增强</h2>
              <span className="text-[12px] text-muted-foreground num">{mediaPlugins.length} 款 · 巡检与刮削识别统一插件化管理</span>
            </div>
            <div className="grid grid-cols-1 gap-3.5 sm:grid-cols-2 lg:grid-cols-4">
              {mediaPlugins.map(renderPluginCard)}
            </div>
          </section>

          <section className="space-y-3">
            <div className="flex items-baseline justify-between gap-2">
              <h2 className="text-[15px] font-semibold text-foreground">STRM 与同步规则</h2>
              <span className="text-[12px] text-muted-foreground num">{rulePlugins.length} 款 · 可直接作为节点挂件嵌入工作流</span>
            </div>
            <div className="grid grid-cols-1 gap-3.5 sm:grid-cols-2 lg:grid-cols-3">
              {rulePlugins.map(renderPluginCard)}
            </div>
          </section>
        </div>
      )}

      {tab === 'audit' && (() => {
        const auditPlugin = extensions.find(e => e.id === 'ext_audit')
        return (
        <div className="space-y-4">
          {auditPlugin && !auditPlugin.enabled && (
            <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-[hsl(var(--warning)/0.35)] bg-[hsl(var(--warning-soft))] px-4 py-3 text-[12.5px] warning-text">
              <span>「健康巡检」插件当前已停用，启用后可执行本地媒体库巡检与自动记录。</span>
              <KButton
                variant="outline"
                size="sm"
                disabled={savingPluginId === 'ext_audit'}
                onClick={async () => {
                  const cfg = Object.fromEntries(auditPlugin.fields.map(f => [f.k, f.val]))
                  setSavingPluginId('ext_audit')
                  try {
                    if (backendOnline) {
                      await api.savePlugin('ext_audit', true, cfg)
                    }
                    setExtensions(prev => prev.map(x => (x.id === 'ext_audit' ? { ...x, enabled: true } : x)))
                    toast.success('已启用「健康巡检」插件')
                  } catch (e: any) {
                    toast.error(e.message)
                  } finally {
                    setSavingPluginId(null)
                  }
                }}
              >
                {savingPluginId === 'ext_audit' ? '启用中...' : '一键启用'}
              </KButton>
            </div>
          )}
          <div className="soft-card p-5">
            <div className="flex flex-wrap items-end justify-between gap-3">
              <div className="min-w-[220px] flex-1 space-y-1">
                <label className="text-[12.5px] font-medium text-muted-foreground">巡检目标子目录（留空则扫描 STRM 根目录）</label>
                <KInput
                  className="font-mono text-[12.5px]"
                  value={auditSubDir}
                  onChange={e => setAuditSubDir(e.target.value)}
                  placeholder="例如：/电影 或 /番剧"
                />
              </div>
              <div className="flex flex-wrap gap-2">
                <KButton
                  variant="outline"
                  disabled={savingPluginId === 'ext_audit'}
                  onClick={async () => {
                    const nextDir = auditSubDir.trim()
                    setSavingPluginId('ext_audit')
                    try {
                      if (backendOnline) {
                        await api.savePlugin('ext_audit', true, { auditDir: nextDir })
                      }
                      setExtensions(prev => prev.map(x => x.id === 'ext_audit' ? { ...x, enabled: true, fields: x.fields.map(f => (f.k === 'auditDir' ? { ...f, val: nextDir } : f)) } : x))
                      toast.success(nextDir ? `已设为默认巡检目录：${nextDir}` : '已恢复默认扫描 STRM 根目录')
                    } catch (e: any) {
                      toast.error(e.message)
                    } finally {
                      setSavingPluginId(null)
                    }
                  }}
                >
                  设为默认
                </KButton>
                <KButton variant="primary" disabled={auditingLib} onClick={() => void runHealthAudit()}>
                  <IconRefresh className={cn('h-4 w-4', auditingLib && 'animate-spin')} />
                  {auditingLib ? '正在巡检...' : '开始健康巡检'}
                </KButton>
              </div>
            </div>

            <div className="mt-4 grid grid-cols-2 gap-2.5 sm:grid-cols-5">
              {[
                ['正常', auditStats.ok, 'success-text', 'OK'],
                ['重片', auditStats.duplicate, 'warning-text', 'DUPLICATE'],
                ['失效链接', auditStats.deadLink, 'destructive-text', 'DEAD_LINK'],
                ['缺集', auditStats.missing, 'warning-text', 'MISSING'],
                ['未识别', auditStats.unmatched, 'text-muted-foreground', 'UNMATCHED'],
              ].map(([lbl, val, cls, key], idx) => (
                <button
                  type="button"
                  key={lbl as string}
                  onClick={() => setAssetFilter(prev => (prev === key ? 'ALL' : (key as string)))}
                  className={cn(
                    'pressable rounded-xl border bg-subtle px-3 py-3 text-center transition-colors',
                    idx === 4 && 'col-span-2 sm:col-span-1',
                    assetFilter === key ? 'border-primary bg-primary-soft/60' : 'border-border hover:border-primary/40',
                  )}
                >
                  <div className="text-[12px] text-muted-foreground">{lbl as string}</div>
                  <div className={cn('mt-0.5 text-[20px] font-semibold num', cls as string)}>{val as number}</div>
                </button>
              ))}
            </div>
          </div>

          <div className="soft-card overflow-hidden">
            <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border/75 px-5 py-3">
              <span className="text-[14px] font-semibold text-foreground">
                巡检明细（{filteredAssets.length} 项{assetFilter !== 'ALL' ? ` · 筛选：${ASSET_STATE_LABEL[assetFilter] || assetFilter}` : ''}）
              </span>
              {assetFilter !== 'ALL' && (
                <KButton variant="ghost" size="sm" onClick={() => setAssetFilter('ALL')}>查看全部</KButton>
              )}
            </div>
            {(auditTruncated || (auditStats.total > mediaAssets.length && mediaAssets.length > 0)) && (
              <div className="border-b border-border/75 bg-[hsl(var(--warning-soft))] px-5 py-2 text-[12px] warning-text">
                仅展示前 {mediaAssets.length} 条明细（全库共 {auditStats.total} 项），可指定子目录缩小巡检范围
              </div>
            )}
            {filteredAssets.length === 0 ? (
              <div className="px-5 py-12 text-center text-[13px] text-muted-foreground">
                {mediaAssets.length === 0 ? '点击上方「开始健康巡检」扫描本地媒体库状态。' : '当前筛选下没有匹配项。'}
              </div>
            ) : (
              <div className="max-h-[420px] divide-y divide-border/70 overflow-y-auto">
                {filteredAssets.map(a => (
                  <div key={a.id} className="flex flex-wrap items-center justify-between gap-2 px-5 py-3 text-[12.5px]">
                    <div className="min-w-0 flex-1">
                      <div className="flex items-center gap-2">
                        <span className="truncate font-medium text-foreground">{a.title}</span>
                        <span className={cn(
                          'shrink-0 rounded px-1.5 py-0.5 text-[10.5px] font-medium',
                          a.state === 'OK' ? 'bg-[hsl(var(--success-soft))] success-text'
                            : a.state === 'DEAD_LINK' ? 'bg-[hsl(var(--destructive-soft))] destructive-text'
                              : a.state === 'DUPLICATE' || a.state === 'MISSING' ? 'bg-[hsl(var(--warning-soft))] warning-text'
                                : 'bg-muted text-muted-foreground',
                        )}>
                          {ASSET_STATE_LABEL[a.state] || a.state}
                        </span>
                      </div>
                      <div className="mt-0.5 break-all font-mono text-[11.5px] text-muted-foreground">{a.localPath}</div>
                    </div>
                    {a.detail && <span className="max-w-full break-words text-[12px] text-muted-foreground sm:shrink-0">{a.detail}</span>}
                  </div>
                ))}
              </div>
            )}
          </div>
        </div>
        )
      })()}

      {tab === 'webhook' && (
        <div className="space-y-4">
          <div className="soft-card p-5">
            <div className="flex flex-wrap items-start justify-between gap-3">
              <div>
                <h3 className="text-[15px] font-semibold text-foreground">Webhook 地址</h3>
                <p className="mt-0.5 text-[12.5px] text-muted-foreground">配合 Quark-Auto-Save (QAS)、CloudSaver、CloudDrive2、MoviePilot 与 Emby 实现转存即触发与删除同步。重置密钥后旧地址立即失效。</p>
              </div>
              <KButton variant="dangerSoft" size="sm" onClick={() => setResetConfirm(true)}>
                重置 Webhook 密钥
              </KButton>
            </div>
            <div className="mt-3 flex items-center justify-between gap-3 rounded-xl border border-border bg-subtle px-3.5 py-2">
              <code className="truncate font-mono text-[12.5px] text-foreground/85">{webhookUrl}</code>
              <KButton variant="outline" size="sm" onClick={() => void copyText(webhookUrl, '已复制 Webhook 地址')}>
                <IconCopy className="h-3.5 w-3.5" /> 复制
              </KButton>
            </div>
            <div className="mt-3 grid grid-cols-1 gap-3 sm:grid-cols-[1fr_1fr_auto] sm:items-end">
              <div className="space-y-1">
                <label className="text-[12px] font-medium text-muted-foreground">重复通知合并等待（秒）</label>
                <KInput type="number" min={0} max={3600} className="num" value={whDebounce} onChange={e => setWhDebounce(e.target.value)} />
              </div>
              <div className="space-y-1">
                <label className="text-[12px] font-medium text-muted-foreground">延迟执行（秒）</label>
                <KInput type="number" min={0} max={3600} className="num" value={whDelay} onChange={e => setWhDelay(e.target.value)} />
              </div>
              <KButton variant="primary" size="sm" disabled={savingWh} onClick={() => void saveWebhookPatch({
                webhookDebounceSec: Math.max(0, Math.min(3600, Number(whDebounce) || 0)),
                webhookDelaySec: Math.max(0, Math.min(3600, Number(whDelay) || 0)),
              })}>
                {savingWh ? '保存中...' : '保存 Webhook 设置'}
              </KButton>
            </div>
          </div>

          <div className="soft-card divide-y divide-border/75 overflow-hidden">
            {[
              {
                key: 'cd2',
                title: 'CloudDrive2 对接',
                status: cd2On ? <StatusText tone="success">已启用</StatusText> : <StatusText tone="muted">未启用</StatusText>,
                body: (
                  <div className="space-y-3">
                    <SwitchRow
                      title="启用事件接收"
                      desc="收到上传或移动通知后自动增量入库"
                      checked={cd2On}
                      onCheckedChange={async v => {
                        const prev = cd2On
                        setCd2On(v)
                        const ok = await saveWebhookPatch({ cd2Enabled: v })
                        if (!ok) setCd2On(prev)
                      }}
                    />
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <span className="text-[12.5px] font-medium text-muted-foreground">路径映射（CD2 前缀 → 限定存储 → 目标路径）</span>
                      <div className="flex gap-2">
                        <KButton variant="outline" size="sm" onClick={() => setCd2Mappings(p => [...p, { serverPrefix: '', storageId: '', storagePrefix: '/' }])}>
                          添加映射
                        </KButton>
                        <KButton
                          variant="outline"
                          size="sm"
                          onClick={() =>
                            setCodeModal({
                              title: 'CloudDrive2 回调配置代码',
                              code: `[global_params]
base_url = "${escapeTomlString(webhookUrl)}"
enabled = true

[global_params.default_headers]
content-type = "application/json"
user-agent = "clouddrive2/{version}"

[file_system_watcher]
url = "{base_url}/file_notify?device_name={device_name}&user_name={user_name}"
method = "POST"
enabled = true
body = '''
{
    "event_category": "{event_category}",
    "event_name": "{event_name}",
    "data": [{"action": "{action}", "is_dir": "{is_dir}", "source_file": "{source_file}", "destination_file": "{destination_file}"}]
}
'''`,
                            })
                          }
                        >
                          生成配置代码
                        </KButton>
                      </div>
                    </div>
                    {cd2Mappings.length === 0 ? (
                      <div className="rounded-xl border border-dashed border-border bg-card px-4 py-4 text-center text-[12.5px] text-muted-foreground">
                        尚未添加映射规则，留空时将直接按原路径匹配任务（点击「添加映射」新建）。
                      </div>
                    ) : (
                      <div className="space-y-2">
                        {cd2Mappings.map((m, idx) => (
                          <div key={idx} className="grid grid-cols-1 gap-2 sm:grid-cols-[1fr_136px_1fr_auto]">
                            <KInput className="font-mono text-[12px]" placeholder="CD2 路径前缀，如 /CloudNAS/123" value={m.serverPrefix} onChange={e => setCd2Mappings(p => p.map((x, i) => (i === idx ? { ...x, serverPrefix: e.target.value } : x)))} />
                            <KSelect
                              value={m.storageId || '__any__'}
                              onValueChange={v => setCd2Mappings(p => p.map((x, i) => (i === idx ? { ...x, storageId: v === '__any__' ? '' : v } : x)))}
                              options={[{ value: '__any__', label: '不限存储' }, ...storages.map(s => ({ value: s.id, label: s.name }))]}
                            />
                            <KInput className="font-mono text-[12px]" placeholder="映射目标路径，如 /影视库" value={m.storagePrefix} onChange={e => setCd2Mappings(p => p.map((x, i) => (i === idx ? { ...x, storagePrefix: e.target.value } : x)))} />
                            <KButton variant="ghost" size="sm" onClick={() => setCd2Mappings(p => p.filter((_, i) => i !== idx))}>删除</KButton>
                          </div>
                        ))}
                      </div>
                    )}
                    <div className="flex justify-end">
                      <KButton variant="primary" size="sm" disabled={savingWh} onClick={() => void saveWebhookPatch({ cd2Mappings })}>
                        保存 CloudDrive2 映射
                      </KButton>
                    </div>
                  </div>
                ),
              },
              {
                key: 'mp',
                title: 'MoviePilot 对接',
                status: mpOn ? <StatusText tone="success">已启用</StatusText> : <StatusText tone="muted">未启用</StatusText>,
                body: (
                  <div className="space-y-3">
                    <SwitchRow
                      title="接收整理完成回调"
                      checked={mpOn}
                      onCheckedChange={async v => {
                        const prev = mpOn
                        setMpOn(v)
                        const ok = await saveWebhookPatch({ mpEnabled: v })
                        if (!ok) setMpOn(prev)
                      }}
                    />
                    <div className="flex items-center justify-between gap-2">
                      <span className="text-[12.5px] font-medium text-muted-foreground">路径映射（MP 前缀 → 限定存储 → 目标路径）</span>
                      <KButton variant="outline" size="sm" onClick={() => setMpMappings(p => [...p, { serverPrefix: '', storageId: '', storagePrefix: '/' }])}>
                        添加映射
                      </KButton>
                    </div>
                    {mpMappings.length === 0 ? (
                      <div className="rounded-xl border border-dashed border-border bg-card px-4 py-4 text-center text-[12.5px] text-muted-foreground">
                        尚未添加映射规则，留空时将直接按原路径匹配任务（点击「添加映射」新建）。
                      </div>
                    ) : (
                      <div className="space-y-2">
                        {mpMappings.map((m, idx) => (
                          <div key={idx} className="grid grid-cols-1 gap-2 sm:grid-cols-[1fr_136px_1fr_auto]">
                            <KInput className="font-mono text-[12px]" placeholder="MP 路径前缀，如 /media/movie" value={m.serverPrefix} onChange={e => setMpMappings(p => p.map((x, i) => (i === idx ? { ...x, serverPrefix: e.target.value } : x)))} />
                            <KSelect
                              value={m.storageId || '__any__'}
                              onValueChange={v => setMpMappings(p => p.map((x, i) => (i === idx ? { ...x, storageId: v === '__any__' ? '' : v } : x)))}
                              options={[{ value: '__any__', label: '不限存储' }, ...storages.map(s => ({ value: s.id, label: s.name }))]}
                            />
                            <KInput className="font-mono text-[12px]" placeholder="映射目标路径，如 /movie" value={m.storagePrefix} onChange={e => setMpMappings(p => p.map((x, i) => (i === idx ? { ...x, storagePrefix: e.target.value } : x)))} />
                            <KButton variant="ghost" size="sm" onClick={() => setMpMappings(p => p.filter((_, i) => i !== idx))}>删除</KButton>
                          </div>
                        ))}
                      </div>
                    )}
                    <div className="flex justify-end">
                      <KButton variant="primary" size="sm" disabled={savingWh} onClick={() => void saveWebhookPatch({ mpMappings })}>
                        保存 MoviePilot 映射
                      </KButton>
                    </div>
                  </div>
                ),
              },
              {
                key: 'userscript',
                title: '转存工具联动（油猴脚本）',
                status: <span className="text-[12px] text-muted-foreground">Quark-Auto-Save / CloudSaver</span>,
                body: (
                  <div className="space-y-3">
                    <p className="text-[12.5px] text-muted-foreground">安装浏览器油猴脚本后，在网盘网页端（如通过 OpenList 挂载的夸克 / 115 / 天翼网盘）转存完成即可自动触发对应任务（已预填当前 Webhook 地址）。</p>
                    <div className="flex flex-wrap gap-2">
                      <KButton
                        variant="primary"
                        size="sm"
                        disabled={userscriptBusy}
                        onClick={async () => {
                          if (!backendOnline) {
                            toast.info('请先连接后端服务以生成含真实密钥的油猴脚本')
                            return
                          }
                          if (userscriptBusy) return
                          setUserscriptBusy(true)
                          try {
                            const blob = await api.fetchBlob('/api/v2/webhook/userscript.user.js', { credentials: 'include' })
                            const url = URL.createObjectURL(blob)
                            const a = document.createElement('a')
                            a.href = url
                            a.download = 'cirro-autosave-helper.user.js'
                            document.body.appendChild(a)
                            a.click()
                            a.remove()
                            URL.revokeObjectURL(url)
                            toast.success('已下载油猴脚本')
                          } catch (e: any) {
                            toast.error(`下载失败：${e.message}`)
                          } finally {
                            setUserscriptBusy(false)
                          }
                        }}
                      >
                        <IconDownload className="h-3.5 w-3.5" /> {userscriptBusy ? '处理中...' : '下载油猴脚本'}
                      </KButton>
                      <KButton
                        variant="outline"
                        size="sm"
                        disabled={userscriptBusy}
                        onClick={async () => {
                          if (!backendOnline) {
                            toast.info('离线演示模式无法读取实时脚本')
                            return
                          }
                          if (userscriptBusy) return
                          setUserscriptBusy(true)
                          try {
                            const text = await api.fetchText('/api/v2/webhook/userscript.user.js', { credentials: 'include' })
                            setCodeModal({ title: '油猴脚本预览', code: text })
                          } catch (e: any) {
                            toast.error(e.message)
                          } finally {
                            setUserscriptBusy(false)
                          }
                        }}
                      >
                        预览脚本
                      </KButton>
                    </div>
                  </div>
                ),
              },
              {
                key: 'embyDel',
                title: 'Emby 删除同步',
                status: embyDelOn ? <StatusText tone="warning">已启用</StatusText> : <StatusText tone="muted">已关闭</StatusText>,
                body: (
                  <div className="space-y-3">
                    <SwitchRow
                      title="启用 Emby 删除同步（高风险）"
                      desc="在 Emby 中删除影片后，同步删除网盘对应源文件与双方均已空的电影目录"
                      danger
                      checked={embyDelOn}
                      onCheckedChange={async v => {
                        if (v) setEmbyDelConfirmOpen(true)
                        else {
                          setEmbyDelOn(false)
                          const ok = await saveWebhookPatch({ embyDeleteSync: false })
                          if (!ok) setEmbyDelOn(true)
                        }
                      }}
                    />
                    <div className="space-y-1">
                      <label className="text-[12.5px] font-medium text-muted-foreground">Emby 容器内的 STRM 根路径</label>
                      <div className="flex gap-2">
                        <KInput className="min-w-0 flex-1 font-mono text-[12.5px]" value={embyPrefix} onChange={e => setEmbyPrefix(e.target.value)} placeholder="/strm" />
                        <KButton className="shrink-0" variant="outline" disabled={savingWh} onClick={() => void saveWebhookPatch({ embyStrmPrefix: embyPrefix.trim() })}>
                          保存路径
                        </KButton>
                      </div>
                    </div>
                  </div>
                ),
              },
              {
                key: 'playground',
                title: 'Webhook 在线测试（模拟验证）',
                status: <span className="text-[12px] text-muted-foreground">模拟验证匹配（不实际运行/不写日志）</span>,
                body: (
                  <div className="space-y-3">
                    <div className="flex flex-wrap gap-1.5 text-[11.5px]">
                      <button type="button" onClick={() => setTestPayload('{"event":"a_task","task":{"name":"movie_task","storage_path":"/movie/Dune (2024)"}}')} className="rounded border border-border bg-card px-2 py-1 hover:bg-muted">自定义任务 (a_task)</button>
                      <button type="button" onClick={() => setTestPayload('{"event":"qas_strm","strmtask":"movie_task","savepath":"/quark/movie/Avatar","xlist_path_fix":"/quark:/"}')} className="rounded border border-border bg-card px-2 py-1 hover:bg-muted">Quark-Auto-Save (QAS)</button>
                      <button type="button" onClick={() => setTestPayload('{"event_category":"file","data":[{"action":"create","is_dir":"false","destination_file":"/CloudNAS/123pan/movie/Dune.mkv"}]}')} className="rounded border border-border bg-card px-2 py-1 hover:bg-muted">CloudDrive2</button>
                      <button type="button" onClick={() => setTestPayload('{"data":{"transferinfo":{"target_path":"/media/movie/Oppenheimer"}}}')} className="rounded border border-border bg-card px-2 py-1 hover:bg-muted">MoviePilot</button>
                      <button type="button" onClick={() => setTestPayload('{"Event":"library.deleted","Item":{"Type":"Movie","Path":"/strm/movie/Dune.strm"}}')} className="rounded border border-border bg-card px-2 py-1 hover:bg-muted">Emby 删除</button>
                    </div>
                    <textarea
                      value={testPayload}
                      onChange={e => setTestPayload(e.target.value)}
                      className="min-h-[86px] w-full rounded-lg border border-input bg-card p-2.5 font-mono text-[12px] focus:border-primary focus:outline-none focus-visible:ring-2 focus-visible:ring-ring/25"
                    />
                    <div className="flex justify-end">
                      <KButton
                        variant="primary"
                        size="sm"
                        disabled={testingWh}
                        onClick={async () => {
                          let parsed: any
                          try { parsed = JSON.parse(testPayload) }
                          catch (e: any) { toast.error(`JSON 格式有误：${e.message}`); return }
                          setTestingWh(true)
                          try {
                            if (backendOnline) {
                              const res = await api.testWebhook(parsed)
                              setTestResult(JSON.stringify(res, null, 2))
                              if (res?.accepted) toast.success('模拟匹配成功')
                              else toast.warning(res?.reason || res?.error || '未匹配到启用任务')
                            } else {
                              setTestResult(JSON.stringify({ accepted: true, dryRun: true, preview: parsed }, null, 2))
                              toast.success('已完成模拟匹配测试（离线预览）')
                            }
                          } catch (e: any) {
                            toast.error(`测试失败：${e.message}`)
                          } finally {
                            setTestingWh(false)
                          }
                        }}
                      >
                        {testingWh ? '测试中...' : '运行在线测试'}
                      </KButton>
                    </div>
                    {testResult && (
                      <pre className="overflow-x-auto rounded-lg border border-border bg-card p-3 font-mono text-[11.5px] text-foreground/85">{testResult}</pre>
                    )}
                  </div>
                ),
              },
            ].map(item => {
              const isOpen = Boolean(openAcc[item.key])
              return (
                <div key={item.key}>
                  <button
                    type="button"
                    onClick={() => setOpenAcc(p => ({ ...p, [item.key]: !p[item.key] }))}
                    className="flex w-full items-center justify-between gap-4 px-5 py-4 text-left transition-colors hover:bg-subtle"
                  >
                    <div className="flex flex-wrap items-center gap-3">
                      <span className="text-[14px] font-medium text-foreground">{item.title}</span>
                      {item.status}
                    </div>
                    <IconChevronDown className={cn('h-4 w-4 text-muted-foreground transition-transform duration-150', isOpen && 'rotate-180')} />
                  </button>
                  {isOpen && <div className="anim-acc border-t border-border/60 bg-subtle/45 px-5 py-4">{item.body}</div>}
                </div>
              )
            })}
          </div>
        </div>
      )}

      <KDialog
        open={Boolean(activeExtDraft)}
        onOpenChange={v => !v && setActiveExtDraft(null)}
        title={activeExtDraft?.name || ''}
        className="!w-[min(480px,calc(100vw-24px))]"
        footer={
          activeExtDraft ? (
            <>
              <div className="flex items-center gap-2.5 text-[13px]">
                <KSwitch
                  checked={activeExtDraft.enabled}
                  aria-label={`启用或停用 ${activeExtDraft.name}`}
                  onCheckedChange={v => setActiveExtDraft(d => (d ? { ...d, enabled: v } : null))}
                />
                <span>{activeExtDraft.enabled ? '已启用' : '已停用'}</span>
              </div>
              <KButton
                variant="primary"
                disabled={savingPluginId === activeExtDraft.id}
                onClick={async () => {
                  const err = validatePluginDraft(activeExtDraft)
                  if (err) { toast.error(err); return }
                  const cfg = Object.fromEntries(activeExtDraft.fields.map(f => [f.k, f.val]))
                  setSavingPluginId(activeExtDraft.id)
                  try {
                    if (backendOnline) {
                      await api.savePlugin(activeExtDraft.id, activeExtDraft.enabled, cfg)
                    }
                    // Always redact sensitive secrets/tokens (including ext_fnos token) from in-memory state after save
                    if (activeExtDraft.id === 'ext_scrape') {
                      const tKey = String(cfg.tmdbApiKey || '').trim()
                      const bTok = String(cfg.bangumiToken || '').trim()
                      const fKey = String(cfg.fanartApiKey || '').trim()
                      if (tKey) setHasTmdbKey(true)
                      if (bTok) setHasBangumiToken(true)
                      if (fKey) setHasFanartKey(true)
                      setSystemSettings(prev => ({
                        ...prev,
                        ...(cfg.lang ? { tmdbLang: String(cfg.lang) } : {}),
                        proxyUrl: String(cfg.proxyUrl || '').trim().replace(/(\/\/)[^/@\s]+@/, '$1<redacted>@'),
                      }))
                    } else if (activeExtDraft.id === 'ext_zh') {
                      const aKey = String(cfg.aiApiKey || '').trim()
                      if (aKey) setHasMetaAiKey(true)
                    }
                    const redactUrlCreds = (raw: string): string => {
                      const s = raw.trim()
                      if (!s) return ''
                      try {
                        const u = new URL(s)
                        if (u.username) u.username = '<redacted>'
                        if (u.password) u.password = '<redacted>'
                        const q = u.search ? '?<redacted>' : ''
                        const h = u.hash ? '#<redacted>' : ''
                        const base = u.toString().split(/[?#]/)[0]
                        return `${base}${q}${h}`.replace(/%3Credacted%3E/gi, '<redacted>')
                      } catch {
                        return s
                          .replace(/(\/\/)[^/@\s]+@/g, '$1<redacted>@')
                          .replace(/\?[^#\s]*/, '?<redacted>')
                          .replace(/#[^\s]*/, '#<redacted>')
                      }
                    }
                    const cleaned = {
                      ...activeExtDraft,
                      fields: activeExtDraft.fields.map(fd => {
                        if (isSensitiveKey(fd.k)) return { ...fd, val: '' }
                        if ((fd.k === 'proxyUrl' || fd.k === 'aiBaseUrl' || fd.k === 'host') && typeof fd.val === 'string') {
                          return { ...fd, val: redactUrlCreds(fd.val.trim()) }
                        }
                        return fd
                      }),
                    }
                    setExtensions(prev => prev.map(x => (x.id === activeExtDraft.id ? cleaned : x)))
                    setActiveExtDraft(null)
                    toast.success('插件配置已保存')
                  } catch (e: any) {
                    toast.error(e.message)
                  } finally {
                    setSavingPluginId(null)
                  }
                }}
              >
                {savingPluginId === activeExtDraft.id ? '保存中...' : '保存配置'}
              </KButton>
            </>
          ) : undefined
        }
      >
        {activeExtDraft && (
          <div className="min-h-0 flex-1 space-y-4 overflow-y-auto p-5">
            <p className="text-[12.5px] text-muted-foreground">{activeExtDraft.desc}</p>
            {activeExtDraft.id === 'ext_scrape' && (
              <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-border bg-subtle/60 px-3.5 py-2.5 text-[12px]">
                <span className="text-muted-foreground num">
                  持久化元数据缓存：<strong className="text-foreground">{metadataCacheCount}</strong> 条（TMDB / Bangumi / Fanart.tv）
                </span>
                <KButton
                  variant="outline"
                  size="sm"
                  disabled={clearingMetaCache}
                  onClick={async () => {
                    if (clearingMetaCache) return
                    setClearingMetaCache(true)
                    try {
                      if (backendOnline) {
                        const res = await api.clearMetadataCache()
                        setMetadataCacheCount(res.remaining ?? 0)
                        toast.success(`已清空 ${res.cleared ?? 0} 条元数据缓存`)
                      } else {
                        setMetadataCacheCount(0)
                        toast.success('已清空元数据缓存（预览态）')
                      }
                    } catch (e: any) {
                      toast.error(e.message)
                    } finally {
                      setClearingMetaCache(false)
                    }
                  }}
                >
                  {clearingMetaCache ? '清空中...' : '清空元数据缓存'}
                </KButton>
              </div>
            )}
            {activeExtDraft.id === 'ext_name' && (() => {
              const fm = Object.fromEntries(activeExtDraft.fields.map(f => [f.k, f.val]))
              const setField = (key: string, val: any) =>
                setActiveExtDraft(d => d ? { ...d, fields: d.fields.map(fd => (fd.k === key ? { ...fd, val } : fd)) } : null)
              const tvSample = '[高清组] 龙门镖局.Longmen.Express.2013.S01E01.2160p.WEB-DL.H265.mkv'
              const mvSample = '沙丘2.Dune.Part.Two.2024.2160p.REMUX.mkv'
              const enTvSample = 'Breaking.Bad.S01E01.2160p.NF.WEB-DL.DDP5.1.H265.mkv'
              const enMvSample = 'The.Lord.of.the.Rings.The.Fellowship.of.the.Ring.2001.2160p.UHD.BluRay.mkv'
              const pvCfg = {
                pattern: String(fm.pattern ?? '{stem}.strm'),
                cloudLabel: String(fm.cloudLabel ?? ''),
                maxTitleLen: String(fm.maxTitleLen ?? '24'),
                stripEnglishAlias: Boolean(fm.stripEnglishAlias ?? true),
              }
              return (
                <div className="space-y-2.5 rounded-xl border border-border bg-subtle/60 p-3.5">
                  <div className="text-[12px] font-medium text-muted-foreground">一键预设模板</div>
                  <div className="flex flex-wrap gap-1.5">
                    {STRM_RENAME_PRESETS.map(p => (
                      <KButton
                        key={p.pattern}
                        variant={String(fm.pattern || '') === p.pattern ? 'primary' : 'outline'}
                        size="sm"
                        onClick={() => setField('pattern', p.pattern)}
                      >
                        {p.label}
                      </KButton>
                    ))}
                  </div>
                  <div className="space-y-1.5 border-t border-border/70 pt-2.5 text-[12px]">
                    <div className="flex items-start justify-between gap-2">
                      <span className="shrink-0 text-muted-foreground">中文剧集</span>
                      <code className="break-all text-right font-mono text-foreground">{previewStrmRename(tvSample, pvCfg, '123pan')}</code>
                    </div>
                    <div className="flex items-start justify-between gap-2">
                      <span className="shrink-0 text-muted-foreground">中文电影</span>
                      <code className="break-all text-right font-mono text-foreground">{previewStrmRename(mvSample, pvCfg, '123pan')}</code>
                    </div>
                    <div className="flex items-start justify-between gap-2">
                      <span className="shrink-0 text-muted-foreground">英文剧集</span>
                      <code className="break-all text-right font-mono text-foreground">{previewStrmRename(enTvSample, pvCfg, '123pan')}</code>
                    </div>
                    <div className="flex items-start justify-between gap-2">
                      <span className="shrink-0 text-muted-foreground">英文电影</span>
                      <code className="break-all text-right font-mono text-foreground">{previewStrmRename(enMvSample, pvCfg, '123pan')}</code>
                    </div>
                    <div className="space-y-1.5 border-t border-border/60 pt-2">
                      <KInput
                        className="h-8 font-mono text-[11.5px]"
                        value={customRenameSample}
                        onChange={e => setCustomRenameSample(e.target.value)}
                        placeholder="输入任意文件名试算，如 Friends.1x01.1080p.mkv 或 Breaking.Bad.S00E01.mkv"
                      />
                      {customRenameSample.trim() && (
                        <div className="flex items-start justify-between gap-2">
                          <span className="shrink-0 text-muted-foreground">试算结果</span>
                          <code className="break-all text-right font-mono primary-text">{previewStrmRename(customRenameSample.trim(), pvCfg, '123pan')}</code>
                        </div>
                      )}
                    </div>
                    <div className="pt-1 text-[11px] leading-relaxed text-muted-foreground">
                      可用变量：<code className="font-mono">{'{short}'}</code> 缩短片名+集号 · <code className="font-mono">{'{title}'}</code> 片名 · <code className="font-mono">{'{se}'}</code> 季集 · <code className="font-mono">{'{year}'}</code> 年份 · <code className="font-mono">{'{cloud}'}</code> 网盘标签 · <code className="font-mono">{'{stem}'}</code> 原名。括号语法 <code className="font-mono">{'{(,cloud,)}'}</code> 仅在值非空时追加前后缀。纯英文片名自动保留英文、按词边界缩短不切断单词，并在片名与季集间留空。
                    </div>
                  </div>
                </div>
              )
            })()}
            <div className="space-y-3">
              {activeExtDraft.fields.map((f, idx) =>
                f.type === 'bool' ? (
                  <SwitchRow
                    key={f.k}
                    title={f.label}
                    checked={Boolean(f.val)}
                    onCheckedChange={v =>
                      setActiveExtDraft(d =>
                        d ? { ...d, fields: d.fields.map((fd, i) => (i === idx ? { ...fd, val: v } : fd)) } : null,
                      )
                    }
                  />
                ) : activeExtDraft.id === 'ext_skip' && f.k === 'mode' ? (
                  <div key={f.k} className="space-y-1">
                    <label className="text-[12.5px] font-medium text-muted-foreground">{f.label}</label>
                    <KSelect
                      value={String(f.val || 'exclude')}
                      onValueChange={v =>
                        setActiveExtDraft(d =>
                          d ? { ...d, fields: d.fields.map((fd, i) => (i === idx ? { ...fd, val: v } : fd)) } : null,
                        )
                      }
                      options={[
                        { value: 'exclude', label: '排除匹配项 (exclude)' },
                        { value: 'include', label: '仅保留匹配项 (include)' },
                      ]}
                    />
                  </div>
                ) : (activeExtDraft.id === 'ext_scrape' || activeExtDraft.id === 'ext_complete') && f.k === 'source' ? (
                  <div key={f.k} className="space-y-1">
                    <label className="text-[12.5px] font-medium text-muted-foreground">{f.label}</label>
                    <KSelect
                      value={String(f.val || 'tmdb')}
                      onValueChange={v =>
                        setActiveExtDraft(d =>
                          d ? { ...d, fields: d.fields.map((fd, i) => (i === idx ? { ...fd, val: v } : fd)) } : null,
                        )
                      }
                      options={[
                        { value: 'tmdb', label: 'TMDB（电影 / 剧集通用）' },
                        { value: 'bangumi', label: 'Bangumi（番剧 / 动画）' },
                        { value: 'hybrid', label: 'TMDB + Bangumi 联合（推荐番剧与综合库）' },
                      ]}
                    />
                  </div>
                ) : activeExtDraft.id === 'ext_scrape' && f.k === 'imageQuality' ? (
                  <div key={f.k} className="space-y-1">
                    <label className="text-[12.5px] font-medium text-muted-foreground">{f.label}</label>
                    <KSelect
                      value={String(f.val || 'original')}
                      onValueChange={v =>
                        setActiveExtDraft(d =>
                          d ? { ...d, fields: d.fields.map((fd, i) => (i === idx ? { ...fd, val: v } : fd)) } : null,
                        )
                      }
                      options={[
                        { value: 'original', label: '原图画质 (original，推荐)' },
                        { value: 'balanced', label: '均衡省空间 (balanced)' },
                      ]}
                    />
                  </div>
                ) : (activeExtDraft.id === 'ext_scrape' || activeExtDraft.id === 'ext_complete' || activeExtDraft.id === 'ext_zh') && f.k === 'lang' ? (
                  <div key={f.k} className="space-y-1">
                    <label className="text-[12.5px] font-medium text-muted-foreground">{f.label}</label>
                    <KSelect
                      value={String(f.val || 'zh-CN')}
                      onValueChange={v =>
                        setActiveExtDraft(d =>
                          d ? { ...d, fields: d.fields.map((fd, i) => (i === idx ? { ...fd, val: v } : fd)) } : null,
                        )
                      }
                      options={[
                        { value: 'zh-CN', label: '简体中文 (zh-CN)' },
                        { value: 'zh-TW', label: '繁体中文 (zh-TW)' },
                        ...(activeExtDraft.id !== 'ext_zh' ? [
                          { value: 'ja-JP', label: '日文 (ja-JP)' },
                          { value: 'en-US', label: '英文 (en-US)' },
                        ] : []),
                      ]}
                    />
                  </div>
                ) : (
                  <div key={f.k} className="space-y-1">
                    <label className="text-[12.5px] font-medium text-muted-foreground">{f.label}</label>
                    <KInput
                      type={isSensitiveKey(f.k) ? 'password' : 'text'}
                      className={isSensitiveKey(f.k) || f.k === 'proxyUrl' ? 'font-mono text-[12px]' : undefined}
                      placeholder={
                        activeExtDraft.id === 'ext_scrape' && f.k === 'tmdbApiKey'
                          ? (hasTmdbKey ? '已配置，留空保持不变' : '在 themoviedb.org 设置页申请')
                          : activeExtDraft.id === 'ext_scrape' && f.k === 'bangumiToken'
                            ? (hasBangumiToken ? '已配置，留空保持不变' : '留空也可搜索公开条目')
                            : activeExtDraft.id === 'ext_scrape' && f.k === 'fanartApiKey'
                              ? (hasFanartKey ? '已配置，留空保持不变' : '在 fanart.tv 免费申请个人密钥')
                              : activeExtDraft.id === 'ext_zh' && f.k === 'aiApiKey'
                                ? (hasMetaAiKey ? '已配置，留空保持不变' : '兼容 OpenAI / DeepSeek / 硅基流动')
                                : activeExtDraft.id === 'ext_scrape' && f.k === 'proxyUrl'
                                  ? 'http://127.0.0.1:7890'
                                  : activeExtDraft.id === 'ext_zh' && f.k === 'aiBaseUrl'
                                    ? 'https://api.openai.com/v1'
                                    : isSensitiveKey(f.k)
                                      ? '留空保持原有密钥不变'
                                      : undefined
                      }
                      value={String(f.val)}
                      onChange={e =>
                        setActiveExtDraft(d =>
                          d ? { ...d, fields: d.fields.map((fd, i) => (i === idx ? { ...fd, val: e.target.value } : fd)) } : null,
                        )
                      }
                    />
                  </div>
                ),
              )}
            </div>
          </div>
        )}
      </KDialog>

      <ConfirmModal
        open={embyDelConfirmOpen}
        title="开启高风险「Emby 删除同步」？"
        desc="开启后，在 Emby 删除 STRM 影片将同步物理删除网盘上的对应源文件。请确保「Emby STRM 根路径」配置准确。"
        confirmText="确认开启"
        danger
        onCancel={() => setEmbyDelConfirmOpen(false)}
        onConfirm={async () => {
          const ok = await saveWebhookPatch({ embyDeleteSync: true })
          if (ok) {
            setEmbyDelOn(true)
            setEmbyDelConfirmOpen(false)
          }
        }}
      />

      <ConfirmModal
        open={resetConfirm}
        title="重置 Webhook 密钥"
        desc="重置后旧地址立即失效，CloudDrive2、MoviePilot 与油猴脚本需同步更新。"
        confirmText="确认重置"
        danger
        onCancel={() => setResetConfirm(false)}
        onConfirm={async () => {
          if (backendOnline) {
            try {
              const res = await api.resetWebhook()
              setWebhookToken(res.webhookToken)
            } catch (e: any) { toast.error(e.message); return }
          } else {
            const bytes = new Uint8Array(12)
            crypto.getRandomValues(bytes)
            setWebhookToken('wh_' + Array.from(bytes, b => b.toString(16).padStart(2, '0')).join(''))
            addAudit('重置了 Webhook 密钥', 'Webhook')
          }
          setResetConfirm(false)
          toast.success('已生成新的 Webhook 密钥')
        }}
      />

      <KDialog
        open={Boolean(codeModal)}
        onOpenChange={v => !v && setCodeModal(null)}
        title={codeModal?.title || '配置代码'}
        className="!w-[min(560px,calc(100vw-24px))]"
        footer={
          <>
            <span />
            <KButton
              variant="primary"
              onClick={() => void copyText(codeModal?.code || '', '已复制代码')}
            >
              <IconCopy className="h-3.5 w-3.5" /> 复制代码
            </KButton>
          </>
        }
      >
        <div className="min-h-0 flex-1 overflow-y-auto p-5">
          <pre className="overflow-x-auto rounded-xl border border-border bg-subtle p-4 font-mono text-[12px] leading-relaxed text-foreground/85">
            {codeModal?.code}
          </pre>
        </div>
      </KDialog>
    </div>
  )
}
