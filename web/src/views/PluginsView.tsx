import React, { useState } from 'react'
import {
  IconArrowLeft,
  IconAudit,
  IconBolt,
  IconChevronRight,
  IconCompass,
  IconComplete,
  IconCover,
  IconDisc,
  IconFilenameFix,
  IconFilter,
  IconMagnet,
  IconPlug,
  IconRateLimit,
  IconRefresh,
  IconRewrite,
  IconScrape,
  IconSearch,
  IconSliders,
  IconSparkles,
  IconStrmRename,
  IconTelegram,
  IconTranslate,
  IconTv,
  IconVideoFile,
  IconWorldSearch,
  type AppIconComponent,
} from '@/components/icons/AppIcons'
import { toast } from 'sonner'
import { DEFAULT_GLOBAL_PROXY_URL, STRM_RENAME_PRESETS, previewStrmRename, useApp } from '@/data/store'
import { api } from '@/lib/api'
import { cn, splitRegexTerms } from '@/lib/utils'
import {
  KButton,
  KDialog,
  KInput,
  KPathInput,
  KSelect,
  KSwitch,
  KTabs,
  StatusText,
  SwitchRow,
} from '@/components/kit/KitPrimitives'
import { TgChannelPluginDialog } from './plugins/TgChannelPluginDialog'
import { SiteSourcePluginDialog } from './plugins/SiteSourcePluginDialog'

const SOURCE_PLUGIN_ORDER = [
  'ext_src_tg',
  'ext_src_gying',
  'ext_src_aipan',
  'ext_src_jikepan',
  'ext_src_pansearch',
  'ext_src_hunhepan',
  'ext_src_btbtlb',
  'ext_src_seedhub',
  'ext_src_erxiao',
  'ext_src_nyaa',
]
const SOURCE_PLUGIN_IDS = new Set(SOURCE_PLUGIN_ORDER)
const SOURCE_PLUGIN_TAGS: Record<string, string[]> = {
  ext_src_tg: ['光鸭', '123盘', '磁力', '秒传'],
  ext_src_gying: ['123盘', '光鸭', '磁力'],
  ext_src_aipan: ['123盘', '光鸭', '磁力'],
  ext_src_jikepan: ['123盘', '磁力'],
  ext_src_pansearch: ['123盘', '光鸭', '磁力'],
  ext_src_hunhepan: ['123盘'],
  ext_src_btbtlb: ['123盘', '磁力'],
  ext_src_seedhub: ['磁力', '123盘', '光鸭'],
  ext_src_erxiao: ['123盘', '磁力'],
  ext_src_nyaa: ['磁力'],
}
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
    case 'ext_src_tg': return IconTelegram
    case 'ext_src_gying': return IconVideoFile
    case 'ext_src_aipan': return IconSparkles
    case 'ext_src_jikepan': return IconBolt
    case 'ext_src_pansearch': return IconWorldSearch
    case 'ext_src_hunhepan': return IconCompass
    case 'ext_src_btbtlb': return IconMagnet
    case 'ext_src_seedhub': return IconWorldSearch
    case 'ext_src_erxiao': return IconSearch
    case 'ext_src_nyaa': return IconMagnet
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

export function PluginsView() {
  const {
    extensions,
    setExtensions,
    storages,
    systemSettings,
    tasks,
    setAuditLog,
    backendOnline,
    setSystemSettings,
    hasTmdbKey,
    setHasTmdbKey,
    hasBangumiToken,
    setHasBangumiToken,
    hasFanartKey,
    setHasFanartKey,
    hasMetaAiKey,
    setHasMetaAiKey,
    hasTgBridgeToken,
    setHasTgBridgeToken,
    hasTgIngestSecret,
    setHasTgIngestSecret,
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

  const tab = pluginsTab === 'audit' ? 'audit' : 'ext'
  const setTab = setPluginsTab

  const [activeExtDraft, setActiveExtDraft] = useState<typeof extensions[0] | null>(null)
  const [activeTgPlugin, setActiveTgPlugin] = useState<typeof extensions[0] | null>(null)
  const [activeSitePlugin, setActiveSitePlugin] = useState<typeof extensions[0] | null>(null)
  const [category, setCategory] = useState<'all' | 'source' | 'media' | 'strm'>('all')
  const [tgEnabledCount, setTgEnabledCount] = useState<number | null>(null)
  const [savingPluginId, setSavingPluginId] = useState<string | null>(null)
  const [clearingMetaCache, setClearingMetaCache] = useState(false)

  React.useEffect(() => {
    if (!backendOnline) return
    void api.listTGChannels(true).then(list => setTgEnabledCount(list.length)).catch(() => {})
  }, [backendOnline])

  // Batch STRM replace tool inside ext_rewrite plugin modal
  const [replaceTaskId, setReplaceTaskId] = useState('')
  const [replaceFind, setReplaceFind] = useState('')
  const [replaceTo, setReplaceTo] = useState('')
  const [replacingStrm, setReplacingStrm] = useState(false)

  // Health Audit workbench state
  const localStorages = React.useMemo(() => storages.filter(s => s.type === 'local'), [storages])
  const defaultAuditStorageId = React.useMemo(() => {
    if (localStorages.some(s => s.id === 'local-default')) return 'local-default'
    return localStorages[0]?.id || 'local-default'
  }, [localStorages])
  const [auditStorageId, setAuditStorageId] = useState(defaultAuditStorageId)
  React.useEffect(() => {
    if (localStorages.length > 0 && !localStorages.some(s => s.id === auditStorageId)) {
      setAuditStorageId(defaultAuditStorageId)
    }
  }, [localStorages, auditStorageId, defaultAuditStorageId])
  const auditDefaultDir = String(extensions.find(e => e.id === 'ext_audit')?.fields.find(f => f.k === 'auditDir')?.val || '')
  const [auditSubDir, setAuditSubDir] = useState(auditDefaultDir)
  const [auditingLib, setAuditingLib] = useState(false)
  const [auditTruncated, setAuditTruncated] = useState(false)
  const [assetFilter, setAssetFilter] = useState('ALL')
  const [customRenameSample, setCustomRenameSample] = useState('')

  React.useEffect(() => {
    setAuditSubDir(auditDefaultDir)
  }, [auditDefaultDir])

  React.useEffect(() => {
    if (activeExtDraft?.id === 'ext_rewrite') {
      const strmTask = tasks.find(t => t.steps.includes('strm')) || tasks[0]
      setReplaceTaskId(prev => (prev && tasks.some(t => t.id === prev) ? prev : (strmTask?.id || '')))
    }
  }, [activeExtDraft?.id, tasks])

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
      if (found.id === 'ext_src_tg') {
        setActiveTgPlugin(found)
      } else if (SOURCE_PLUGIN_IDS.has(found.id)) {
        setActiveSitePlugin(found)
      } else {
        setActiveExtDraft(JSON.parse(JSON.stringify(found)))
      }
      setOpenPluginId(null)
    }
  }, [openPluginId, extensions, setOpenPluginId, setTab])

  const sourcePlugins = SOURCE_PLUGIN_ORDER
    .map(id => extensions.find(e => e.id === id))
    .filter((e): e is typeof extensions[0] => Boolean(e))
  const mediaPlugins = extensions.filter(e => MEDIA_PLUGIN_IDS.has(e.id))
  const rulePlugins = extensions.filter(e => !MEDIA_PLUGIN_IDS.has(e.id) && !SOURCE_PLUGIN_IDS.has(e.id))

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

  const pluginIconStyle = (id: string, enabled: boolean): string => {
    if (!enabled) return 'bg-muted text-muted-foreground'
    if (id === 'ext_src_tg') return 'bg-sky-500 text-white shadow-[0_1px_2px_rgba(14,165,233,0.3)]'
    if (SOURCE_PLUGIN_IDS.has(id)) return 'bg-primary-soft primary-text'
    if (MEDIA_PLUGIN_IDS.has(id)) return 'bg-amber-500/12 text-amber-700 dark:bg-amber-400/15 dark:text-amber-300'
    return 'bg-emerald-500/10 text-emerald-700 dark:bg-emerald-400/15 dark:text-emerald-300'
  }

  const renderPluginCard = (ext: typeof extensions[0]) => {
    const Icon = PluginIcon(ext.id)
    const isAudit = ext.id === 'ext_audit'
    const isScrape = ext.id === 'ext_scrape'
    const isSource = SOURCE_PLUGIN_IDS.has(ext.id)
    const srcTags = SOURCE_PLUGIN_TAGS[ext.id] || []
    const footerLabel = srcTags.length > 0
      ? srcTags.join(' · ')
      : MEDIA_PLUGIN_IDS.has(ext.id)
        ? '媒体刮削'
        : 'STRM 与同步'
    return (
      <div
        key={ext.id}
        className={cn(
          'task-card group relative flex flex-col justify-between gap-3.5 p-4',
          !ext.enabled && 'bg-card/75 opacity-80 hover:opacity-100',
        )}
      >
        <button
          type="button"
          aria-label={`配置插件 ${ext.name}`}
          onClick={() => {
            if (isAudit) setTab('audit')
            else if (ext.id === 'ext_src_tg') setActiveTgPlugin(ext)
            else if (isSource) setActiveSitePlugin(ext)
            else setActiveExtDraft(JSON.parse(JSON.stringify(ext)))
          }}
          className="absolute inset-0 z-0 rounded-[inherit] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/45"
        />
        <div className="pointer-events-none relative z-10 space-y-2.5">
          <div className="flex items-center justify-between gap-3">
            <div className="flex min-w-0 items-center gap-2.5">
              <div
                className={cn(
                  'grid h-9 w-9 shrink-0 place-items-center rounded-[10px] transition-colors',
                  pluginIconStyle(ext.id, ext.enabled),
                )}
              >
                <Icon className="h-[18px] w-[18px]" />
              </div>
              <div className="flex min-w-0 flex-wrap items-center gap-1.5">
                <span className="truncate text-[14.5px] font-semibold text-foreground">{ext.name}</span>
                {isScrape && (hasTmdbKey || hasBangumiToken || hasFanartKey) && (
                  <span className="shrink-0 rounded-md bg-[hsl(var(--success-soft))] px-1.5 py-0.5 text-[10.5px] font-medium success-text">
                    已配密钥
                  </span>
                )}
                {ext.id === 'ext_zh' && hasMetaAiKey && (
                  <span className="shrink-0 rounded-md bg-[hsl(var(--success-soft))] px-1.5 py-0.5 text-[10.5px] font-medium success-text">
                    已配密钥
                  </span>
                )}
                {ext.id === 'ext_src_tg' && tgEnabledCount !== null && (
                  <span className={cn(
                    'shrink-0 rounded-md px-1.5 py-0.5 text-[10.5px] font-medium num',
                    tgEnabledCount > 0 ? 'bg-primary-soft primary-text' : 'bg-muted text-muted-foreground',
                  )}>
                    {tgEnabledCount} 频道
                  </span>
                )}
              </div>
            </div>
            <div className="pointer-events-auto shrink-0">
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
          <p className="line-clamp-2 text-[12.5px] leading-[1.55] text-muted-foreground">
            {ext.desc.replace(/-poster\/-thumb\/\.zh-CN/g, '\u2011poster/\u2011thumb/.zh\u2011CN')}
          </p>
        </div>
        <div className="pointer-events-none relative z-10 flex items-center justify-between gap-2 border-t border-border/55 pt-2.5 text-[12px]">
          <span className="truncate text-muted-foreground/85">{footerLabel}</span>
          <span className="inline-flex shrink-0 items-center gap-0.5 text-muted-foreground transition-colors group-hover:primary-text">
            <span>{isAudit ? '打开巡检' : '配置'}</span>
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
        const normDir = auditSubDir.trim().replace(/^\/+/, '')
        const res = await api.runLibraryAudit(normDir, auditStorageId)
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
      <div className="flex flex-wrap items-center justify-between gap-3">
        {tab === 'audit' ? (
          <div className="flex items-center gap-2.5">
            <KButton variant="ghost" size="sm" onClick={() => setTab('ext')}>
              <IconArrowLeft className="h-4 w-4" /> 返回插件
            </KButton>
            <h1 className="text-[20px] font-semibold tracking-[-0.015em] text-foreground">健康巡检</h1>
          </div>
        ) : (
          <h1 className="text-[20px] font-semibold tracking-[-0.015em] text-foreground">插件</h1>
        )}
      </div>

      {tab === 'ext' && (
        <div className="space-y-5">
          <div className="overflow-x-auto pb-0.5">
            <KTabs
              variant="underline"
              value={category}
              onValueChange={v => setCategory(v as 'all' | 'source' | 'media' | 'strm')}
              layoutId="plugin-category-tabs"
              items={[
                { value: 'all', label: '全部', count: extensions.length },
                { value: 'source', label: '资源搜索', count: sourcePlugins.length },
                { value: 'media', label: '媒体刮削', count: mediaPlugins.length },
                { value: 'strm', label: 'STRM 与同步', count: rulePlugins.length },
              ]}
            />
          </div>

          {category === 'all' && (
            <div className="space-y-6">
              {sourcePlugins.length > 0 && (
                <section className="space-y-3">
                  <div className="flex items-center justify-between">
                    <h2 className="text-[13px] font-medium text-muted-foreground">资源搜索</h2>
                    <span className="text-[12px] text-muted-foreground/75 num">{sourcePlugins.length}</span>
                  </div>
                  <div className="grid grid-cols-1 gap-3.5 sm:grid-cols-2 lg:grid-cols-3">
                    {sourcePlugins.map(renderPluginCard)}
                  </div>
                </section>
              )}

              <section className="space-y-3">
                <div className="flex items-center justify-between">
                  <h2 className="text-[13px] font-medium text-muted-foreground">媒体刮削</h2>
                  <span className="text-[12px] text-muted-foreground/75 num">{mediaPlugins.length}</span>
                </div>
                <div className="grid grid-cols-1 gap-3.5 sm:grid-cols-2 lg:grid-cols-4">
                  {mediaPlugins.map(renderPluginCard)}
                </div>
              </section>

              <section className="space-y-3">
                <div className="flex items-center justify-between">
                  <h2 className="text-[13px] font-medium text-muted-foreground">STRM 与同步</h2>
                  <span className="text-[12px] text-muted-foreground/75 num">{rulePlugins.length}</span>
                </div>
                <div className="grid grid-cols-1 gap-3.5 sm:grid-cols-2 lg:grid-cols-3">
                  {rulePlugins.map(renderPluginCard)}
                </div>
              </section>
            </div>
          )}

          {category === 'source' && (
            <div className="grid grid-cols-1 gap-3.5 sm:grid-cols-2 lg:grid-cols-3">
              {sourcePlugins.map(renderPluginCard)}
            </div>
          )}

          {category === 'media' && (
            <div className="grid grid-cols-1 gap-3.5 sm:grid-cols-2 lg:grid-cols-4">
              {mediaPlugins.map(renderPluginCard)}
            </div>
          )}

          {category === 'strm' && (
            <div className="grid grid-cols-1 gap-3.5 sm:grid-cols-2 lg:grid-cols-3">
              {rulePlugins.map(renderPluginCard)}
            </div>
          )}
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
              {localStorages.length > 1 && (
                <div className="w-full space-y-1 sm:w-[180px]">
                  <label className="text-[12.5px] font-medium text-muted-foreground">本地存储</label>
                  <KSelect
                    aria-label="巡检目标本地存储"
                    value={auditStorageId}
                    onValueChange={setAuditStorageId}
                    options={localStorages.map(s => ({ value: s.id, label: s.name || s.id }))}
                  />
                </div>
              )}
              <div className="min-w-[220px] flex-1 space-y-1">
                <label className="text-[12.5px] font-medium text-muted-foreground">巡检目标目录（留空则扫描默认媒体目录）</label>
                <KPathInput
                  className="font-mono text-[12.5px]"
                  value={auditSubDir}
                  onChange={setAuditSubDir}
                  storageId={auditStorageId}
                  relativeTo="/"
                  scene="audit"
                  allowCreateDir={false}
                  placeholder="例如：电影 或 番剧"
                />
              </div>
              <div className="flex flex-wrap gap-2">
                <KButton
                  variant="outline"
                  disabled={savingPluginId === 'ext_audit'}
                  onClick={async () => {
                    const nextDir = auditSubDir.trim().replace(/^\/+/, '')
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

            <div className="surface-tray mt-4 grid grid-cols-2 gap-1.5 sm:grid-cols-5">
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
                    'pressable rounded-[12px] border bg-card px-3 py-3 text-center shadow-[0_1px_2px_rgba(15,23,42,0.025)] transition-colors',
                    idx === 4 && 'col-span-2 sm:col-span-1',
                    assetFilter === key ? 'border-primary ring-1 ring-primary/30' : 'border-border/75 hover:border-primary/40',
                  )}
                >
                  <div className="text-[12px] text-muted-foreground">{lbl as string}</div>
                  <div className={cn('mt-1 text-[22px] font-semibold leading-none num', cls as string)}>{val as number}</div>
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

      <KDialog
        open={Boolean(activeExtDraft)}
        onOpenChange={v => {
          if (!v && (savingPluginId === activeExtDraft?.id || replacingStrm)) return
          if (!v) setActiveExtDraft(null)
        }}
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
                        proxyUrl: redactUrlCreds(String(cfg.proxyUrl || '')),
                      }))
                    } else if (activeExtDraft.id === 'ext_zh') {
                      const aKey = String(cfg.aiApiKey || '').trim()
                      if (aKey) setHasMetaAiKey(true)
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
                                  ? DEFAULT_GLOBAL_PROXY_URL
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

            {activeExtDraft.id === 'ext_rewrite' && (
              <div className="space-y-3 border-t border-border/75 pt-4">
                <div>
                  <div className="text-[13.5px] font-semibold text-foreground">批量替换已有 STRM</div>
                  <p className="mt-0.5 text-[12px] text-muted-foreground">扫描目标任务输出目录下的 .strm 文件并替换匹配内容，执行后支持一键撤销</p>
                </div>
                <div className="space-y-1.5">
                  <label className="text-[12.5px] font-medium text-muted-foreground">目标任务</label>
                  <KSelect
                    aria-label="目标任务"
                    value={replaceTaskId || '__none__'}
                    onValueChange={v => setReplaceTaskId(v === '__none__' ? '' : v)}
                    options={
                      tasks.length > 0
                        ? tasks.map(t => ({ value: t.id, label: t.name }))
                        : [{ value: '__none__', label: '暂无可选任务' }]
                    }
                  />
                </div>
                <div className="space-y-1.5">
                  <label className="text-[12.5px] font-medium text-muted-foreground">查找旧地址</label>
                  <KInput
                    className="font-mono text-[12.5px]"
                    placeholder="例如：http://192.168.1.10:8086"
                    value={replaceFind}
                    onChange={e => setReplaceFind(e.target.value)}
                  />
                </div>
                <div className="space-y-1.5">
                  <label className="text-[12.5px] font-medium text-muted-foreground">替换为新地址</label>
                  <KInput
                    className="font-mono text-[12.5px]"
                    placeholder="例如：https://media.example.com"
                    value={replaceTo}
                    onChange={e => setReplaceTo(e.target.value)}
                  />
                </div>
                <div className="flex justify-end">
                  <KButton
                    variant="outline"
                    size="sm"
                    disabled={replacingStrm || !replaceTaskId}
                    onClick={async () => {
                      if (replacingStrm || !replaceTaskId) return
                      if (!replaceFind.trim()) { toast.error('请填写需要查找的旧内容'); return }
                      if (!backendOnline) {
                        setReplaceFind('')
                        setReplaceTo('')
                        toast.success('已替换 36 个 STRM 链接内容（离线预览）')
                        return
                      }
                      setReplacingStrm(true)
                      try {
                        const res = await api.replaceStrm(replaceTaskId, replaceFind, replaceTo)
                        const auditId = res?.auditId || ''
                        setReplaceFind('')
                        setReplaceTo('')
                        toast.success(`已替换 ${res.replaced ?? 0} 个 STRM 链接内容`, {
                          action: auditId
                            ? {
                                label: '一键撤销',
                                onClick: () => {
                                  void (async () => {
                                    try {
                                      await api.undoAudit(auditId)
                                      const boot = await api.bootstrap().catch(() => null)
                                      if (boot && Array.isArray(boot.audit)) setAuditLog(boot.audit)
                                      toast.success('已撤销 STRM 内容替换')
                                    } catch (e: any) { toast.error(`撤销失败：${e.message}`) }
                                  })()
                                },
                              }
                            : undefined,
                        })
                      } catch (e: any) {
                        toast.error(e.message)
                      } finally {
                        setReplacingStrm(false)
                      }
                    }}
                  >
                    {replacingStrm ? '替换中...' : '立即替换'}
                  </KButton>
                </div>
              </div>
            )}
          </div>
        )}
      </KDialog>

      <TgChannelPluginDialog
        open={Boolean(activeTgPlugin)}
        onOpenChange={v => !v && setActiveTgPlugin(null)}
        plugin={activeTgPlugin}
        backendOnline={backendOnline}
        hasTgBridgeToken={hasTgBridgeToken}
        hasTgIngestSecret={hasTgIngestSecret}
        onChannelsChange={setTgEnabledCount}
        onSaved={(nextEnabled, cleanedFields, bridgeChanged) => {
          if (bridgeChanged.tok) setHasTgBridgeToken(true)
          if (bridgeChanged.sec) setHasTgIngestSecret(true)
          setExtensions(prev =>
            prev.map(x => (x.id === 'ext_src_tg' ? { ...x, enabled: nextEnabled, fields: cleanedFields } : x)),
          )
        }}
      />

      <SiteSourcePluginDialog
        open={Boolean(activeSitePlugin)}
        onOpenChange={v => !v && setActiveSitePlugin(null)}
        plugin={activeSitePlugin}
        backendOnline={backendOnline}
        onSaved={(nextEnabled, cleanedFields, secretHints) => {
          const targetId = activeSitePlugin?.id
          if (!targetId) return
          setExtensions(prev =>
            prev.map(x =>
              x.id === targetId
                ? {
                    ...x,
                    enabled: nextEnabled,
                    fields: cleanedFields,
                    config: secretHints ? { ...(x.config || {}), ...secretHints } : x.config,
                  }
                : x,
            ),
          )
        }}
      />
    </div>
  )
}
