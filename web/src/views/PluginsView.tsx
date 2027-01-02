import React, { useState } from 'react'
import {
  IconChevronRight,
  IconCover,
  IconDisc,
  IconFilenameFix,
  IconFilter,
  IconGlobe,
  IconMagnet,
  IconPlug,
  IconRewrite,
  IconRss,
  IconSearch,
  IconStrmRename,
  IconTelegram,
  IconTv,
  IconVideoFile,
  IconWorldSearch,
  type AppIconComponent,
} from '@/components/icons/AppIcons'
import { toast } from 'sonner'
import { DEFAULT_GLOBAL_PROXY_URL, STRM_RENAME_PRESETS, useApp } from '@/data/store'
import { api } from '@/lib/api'
import { cn, hasRedactedValue, splitRegexTerms } from '@/lib/utils'
import {
  KButton,
  KCombobox,
  KDialog,
  KInput,
  KSelect,
  KSwitch,
  KTabs,
  SwitchRow,
} from '@/components/kit/KitPrimitives'
import { TgChannelPluginDialog } from './plugins/TgChannelPluginDialog'
import { SiteSourcePluginDialog } from './plugins/SiteSourcePluginDialog'
import { MetadataSourceDialog } from './plugins/MetadataSourceDialog'
import { StrmRenamePreviewBox } from './tasks/ModifierInspector'

const SOURCE_PLUGIN_ORDER = [
  'ext_src_tg',
  'ext_src_gying',
  'ext_src_zy4k',
  'ext_src_seedhub',
  'ext_src_aipan',
  'ext_src_btbtlb',
  'ext_src_nyaa',
]
const SOURCE_PLUGIN_IDS = new Set(SOURCE_PLUGIN_ORDER)
const LOGIN_SITE_IDS = new Set(['ext_src_gying', 'ext_src_zy4k'])
const SOURCE_PLUGIN_TAGS: Record<string, string[]> = {
  ext_src_tg: ['光鸭', '123盘', '磁力', '秒传'],
  ext_src_gying: ['123盘', '光鸭', '磁力'],
  ext_src_zy4k: ['光鸭', '123盘', '自动签到'],
  ext_src_seedhub: ['磁力', '123盘', '光鸭'],
  ext_src_aipan: ['磁力', '光鸭', '123盘'],
  ext_src_btbtlb: ['123盘', '磁力'],
  ext_src_nyaa: ['磁力'],
}

const META_SOURCE_ORDER = [
  'ext_meta_tmdb',
  'ext_meta_bangumi',
  'ext_meta_douban',
  'ext_meta_fanart',
]
const META_SOURCE_IDS = new Set(META_SOURCE_ORDER)

const EXT_PROCESSOR_ORDER = [
  'ext_name',
  'ext_rewrite',
  'ext_clean',
  'ext_iso',
  'ext_skip',
  'ext_thumb',
]

const PLUGIN_FOOTER_LABEL: Record<string, string> = {
  ext_meta_tmdb: '电影 · 剧集 · 演职员',
  ext_meta_bangumi: '番剧 · 动画',
  ext_meta_douban: '中文识别 · 补充',
  ext_meta_fanart: 'ClearLogo · 艺术图',
  ext_rewrite: '链接改写',
  ext_clean: '命名清洗',
  ext_iso: '原盘兼容',
  ext_skip: '关键词规则',
  ext_name: '文件名模板',
  ext_thumb: '封面抽帧',
}

function PluginIcon(id: string): AppIconComponent {
  switch (id) {
    case 'ext_src_tg': return IconTelegram
    case 'ext_src_gying': return IconVideoFile
    case 'ext_src_zy4k': return IconVideoFile
    case 'ext_src_btbtlb': return IconMagnet
    case 'ext_src_seedhub': return IconWorldSearch
    case 'ext_src_aipan': return IconSearch
    case 'ext_src_nyaa': return IconRss
    case 'ext_meta_tmdb': return IconVideoFile
    case 'ext_meta_bangumi': return IconTv
    case 'ext_meta_douban': return IconGlobe
    case 'ext_meta_fanart': return IconCover
    case 'ext_rewrite': return IconRewrite
    case 'ext_clean': return IconFilenameFix
    case 'ext_iso': return IconDisc
    case 'ext_skip': return IconFilter
    case 'ext_name': return IconStrmRename
    case 'ext_thumb': return IconCover
    default: return IconPlug
  }
}

function isSensitiveKey(key: string): boolean {
  const k = key.toLowerCase()
  return k.includes('token') || k.includes('secret') || k.includes('password') || k.includes('apikey') || k.includes('api_key') || k.includes('cookie')
}

export function PluginsView() {
  const {
    extensions,
    setExtensions,
    systemSettings,
    bootstrapped,
    tasks,
    setAuditLog,
    hasTmdbKey,
    setHasTmdbKey,
    hasBangumiToken,
    setHasBangumiToken,
    hasFanartKey,
    setHasFanartKey,
    hasMetaAiKey,
    hasTgBridgeToken,
    setHasTgBridgeToken,
    hasTgIngestSecret,
    setHasTgIngestSecret,
    pluginCategory: category,
    setPluginCategory: setCategory,
    openPluginId,
    setOpenPluginId,
    setRoute,
    setSettingsTab,
    setFilesMode,
  } = useApp()

  const [activeExtDraft, setActiveExtDraft] = useState<typeof extensions[0] | null>(null)
  const [activeTgPlugin, setActiveTgPlugin] = useState<typeof extensions[0] | null>(null)
  const [activeSitePlugin, setActiveSitePlugin] = useState<typeof extensions[0] | null>(null)
  const [activeMetaSourcePlugin, setActiveMetaSourcePlugin] = useState<typeof extensions[0] | null>(null)
  const [tgEnabledCount, setTgEnabledCount] = useState<number | null>(null)
  const [savingPluginIds, setSavingPluginIds] = useState<Set<string>>(() => new Set())
  const markPluginSaving = (id: string, busy: boolean) => {
    setSavingPluginIds(prev => {
      const next = new Set(prev)
      if (busy) next.add(id)
      else next.delete(id)
      return next
    })
  }
  const sanitizeExtForDraft = (item: typeof extensions[0]) => ({
    ...item,
    fields: item.fields.map(f => (isSensitiveKey(f.k) ? { ...f, val: '' } : { ...f })),
  })

  React.useEffect(() => {
    if (!bootstrapped) return
    let cancelled = false
    void api.listTGChannels(true).then(list => {
      if (!cancelled) setTgEnabledCount(list.length)
    }).catch(() => {})
    return () => { cancelled = true }
  }, [bootstrapped])

  // Batch STRM replace tool inside ext_rewrite plugin modal
  const [replaceTaskId, setReplaceTaskId] = useState('')
  const [replaceFind, setReplaceFind] = useState('')
  const [replaceTo, setReplaceTo] = useState('')
  const [replacingStrm, setReplacingStrm] = useState(false)
  const [customRenameSample, setCustomRenameSample] = useState('')
  const mountedRef = React.useRef(true)
  const savingPluginRef = React.useRef<Set<string>>(new Set())
  const replacingStrmRef = React.useRef(false)
  React.useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
    }
  }, [])

  React.useEffect(() => {
    if (!activeExtDraft) {
      setReplaceFind('')
      setReplaceTo('')
      setCustomRenameSample('')
      return
    }
    if (activeExtDraft.id === 'ext_rewrite') {
      const strmTasks = tasks.filter(t => t.steps.includes('strm'))
      setReplaceTaskId(prev => (prev && strmTasks.some(t => t.id === prev) ? prev : (strmTasks[0]?.id || '')))
    }
  }, [activeExtDraft?.id, tasks])

  // Backward-compatible deep-link redirects for features moved out of Plugins.
  React.useEffect(() => {
    if (!openPluginId) return
    if (openPluginId === 'ext_audit') {
      setOpenPluginId(null)
      setFilesMode('audit')
      setRoute('files')
      return
    }
    if (openPluginId === 'ext_scrape' || openPluginId === 'ext_complete' || openPluginId === 'ext_zh') {
      setOpenPluginId(null)
      setSettingsTab('metadata')
      setRoute('settings')
      return
    }
    if (openPluginId === 'ext_scan' || openPluginId === 'ext_delay') {
      setOpenPluginId(null)
      setSettingsTab('strm')
      setRoute('settings')
      return
    }
    if (openPluginId === 'ext_fnos') {
      setOpenPluginId(null)
      setSettingsTab('servers')
      setRoute('settings')
      return
    }
    const found = extensions.find(x => x.id === openPluginId)
    if (found) {
      if (found.id === 'ext_src_tg') {
        setActiveTgPlugin(found)
      } else if (SOURCE_PLUGIN_IDS.has(found.id)) {
        setActiveSitePlugin(found)
      } else if (META_SOURCE_IDS.has(found.id)) {
        setActiveMetaSourcePlugin(found)
      } else {
        setActiveExtDraft(sanitizeExtForDraft(found))
      }
      setOpenPluginId(null)
    }
  }, [openPluginId, extensions, setOpenPluginId, setRoute, setSettingsTab, setFilesMode])

  const sourcePlugins = SOURCE_PLUGIN_ORDER
    .map(id => extensions.find(e => e.id === id))
    .filter((e): e is typeof extensions[0] => Boolean(e))
  const metaSourcePlugins = META_SOURCE_ORDER
    .map(id => extensions.find(e => e.id === id))
    .filter((e): e is typeof extensions[0] => Boolean(e))
  const processorPlugins = EXT_PROCESSOR_ORDER
    .map(id => extensions.find(e => e.id === id))
    .filter((e): e is typeof extensions[0] => Boolean(e))
  const totalCount = sourcePlugins.length + metaSourcePlugins.length + processorPlugins.length

  const validatePluginDraft = (draft: typeof extensions[0]): string => {
    const map = Object.fromEntries(draft.fields.map(f => [f.k, f.val]))
    if (draft.id === 'ext_rewrite' && Boolean(map.regex) && String(map.from || '').trim()) {
      try { new RegExp(String(map.from)) } catch { return '链接替换正则表达式语法有误' }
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
    return ''
  }

  const pluginIconStyle = (enabled: boolean): string => {
    if (!enabled) return 'bg-muted/80 text-muted-foreground ring-1 ring-inset ring-border/70'
    return 'bg-primary-soft/80 primary-text ring-1 ring-inset ring-primary/15'
  }

  const renderPluginCard = (ext: typeof extensions[0]) => {
    const Icon = PluginIcon(ext.id)
    const isSource = SOURCE_PLUGIN_IDS.has(ext.id)
    const isMetaSource = META_SOURCE_IDS.has(ext.id)
    const srcTags = SOURCE_PLUGIN_TAGS[ext.id] || []
    const footerLabel = srcTags.length > 0
      ? srcTags.join(' · ')
      : PLUGIN_FOOTER_LABEL[ext.id] || '处理扩展'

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
            if (ext.id === 'ext_src_tg') setActiveTgPlugin(ext)
            else if (isSource) setActiveSitePlugin(ext)
            else if (isMetaSource) setActiveMetaSourcePlugin(ext)
            else setActiveExtDraft(sanitizeExtForDraft(ext))
          }}
          className="absolute inset-0 z-0 rounded-[inherit] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/45"
        />
        <div className="pointer-events-none relative z-10 space-y-2.5">
          <div className="flex items-center justify-between gap-3">
            <div className="flex min-w-0 items-center gap-2.5">
              <div
                className={cn(
                  'grid h-9 w-9 shrink-0 place-items-center rounded-[10px] transition-colors',
                  pluginIconStyle(ext.enabled),
                )}
              >
                <Icon className="h-[18px] w-[18px]" />
              </div>
              <div className="flex min-w-0 flex-nowrap items-center gap-1.5">
                <span className="truncate text-[14.5px] font-semibold text-foreground">{ext.name}</span>
                {ext.id === 'ext_meta_tmdb' && hasTmdbKey && (
                  <span className="shrink-0 rounded-md bg-[hsl(var(--success-soft))] px-1.5 py-0.5 text-[10.5px] font-medium success-text">
                    已配密钥
                  </span>
                )}
                {ext.id === 'ext_meta_bangumi' && hasBangumiToken && (
                  <span className="shrink-0 rounded-md bg-[hsl(var(--success-soft))] px-1.5 py-0.5 text-[10.5px] font-medium success-text">
                    已配令牌
                  </span>
                )}
                {ext.id === 'ext_meta_fanart' && hasFanartKey && (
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
                {LOGIN_SITE_IDS.has(ext.id) && (
                  <span
                    className={cn(
                      'shrink-0 rounded-md px-1.5 py-0.5 text-[10.5px] font-medium',
                      ext.config?.hasCookie
                        ? 'bg-[hsl(var(--success-soft))] success-text'
                        : ext.enabled
                          ? 'bg-[hsl(var(--warning-soft))] warning-text'
                          : 'bg-muted text-muted-foreground',
                    )}
                  >
                    {ext.config?.hasCookie ? '已登录' : '未登录'}
                  </span>
                )}
              </div>
            </div>
            <div className="pointer-events-auto shrink-0">
              <KSwitch
                checked={ext.enabled}
                disabled={savingPluginIds.has(ext.id)}
                onCheckedChange={async v => {
                  if (savingPluginRef.current.has(ext.id)) return
                  const cfg: Record<string, any> = { ...(ext.config || {}) }
                  for (const k of Object.keys(cfg)) {
                    if (isSensitiveKey(k)) delete cfg[k]
                  }
                  for (const f of ext.fields) {
                    if (isSensitiveKey(f.k)) continue
                    cfg[f.k] = f.val
                  }
                  savingPluginRef.current.add(ext.id)
                  markPluginSaving(ext.id, true)
                  try {
                    await api.savePlugin(ext.id, v, cfg)
                    if (!mountedRef.current) return
                    setExtensions(prev => prev.map(x => (x.id === ext.id ? { ...x, enabled: v } : x)))
                    toast.success(`${v ? '已启用' : '已停用'}「${ext.name}」`)
                  } catch (e: any) {
                    if (mountedRef.current) toast.error(e.message)
                  } finally {
                    savingPluginRef.current.delete(ext.id)
                    if (mountedRef.current) markPluginSaving(ext.id, false)
                  }
                }}
                aria-label={`启用或停用 ${ext.name}`}
              />
            </div>
          </div>
          <p className="min-h-[39px] line-clamp-2 text-[12.5px] leading-[1.55] text-muted-foreground">
            {ext.desc.replace(/-poster\/-thumb\/\.zh-CN/g, '\u2011poster/\u2011thumb/.zh\u2011CN')}
          </p>
        </div>
        <div className="pointer-events-none relative z-10 flex items-center justify-between gap-2 border-t border-border/55 pt-2.5 text-[12px]">
          <span className="truncate text-muted-foreground/85">{footerLabel}</span>
          <span className="inline-flex shrink-0 items-center gap-0.5 text-muted-foreground transition-colors group-hover:primary-text">
            <span>配置</span>
            <IconChevronRight className="h-3.5 w-3.5" />
          </span>
        </div>
      </div>
    )
  }

  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h1 className="text-[20px] font-semibold tracking-[-0.015em] text-foreground">插件</h1>
      </div>

      <div className="space-y-5">
        <div className="overflow-x-auto pb-0.5">
          <KTabs
            variant="underline"
            value={category}
            onValueChange={v => setCategory(v as 'all' | 'source' | 'metaSource' | 'processor')}
            layoutId="plugin-category-tabs"
            items={[
              { value: 'all', label: '全部', count: totalCount },
              { value: 'source', label: '资源站点', count: sourcePlugins.length },
              { value: 'metaSource', label: '元数据站点', count: metaSourcePlugins.length },
              { value: 'processor', label: '处理扩展', count: processorPlugins.length },
            ]}
          />
        </div>

        {(() => {
          const sections = [
            { key: 'source', title: '资源站点', items: sourcePlugins },
            { key: 'metaSource', title: '元数据站点', items: metaSourcePlugins },
            { key: 'processor', title: '处理扩展', items: processorPlugins },
          ].filter(sec => (category === 'all' ? sec.items.length > 0 : sec.key === category))
          if (category === 'all') {
            return (
              <div className="space-y-6">
                {sections.map(sec => (
                  <section key={sec.key} className="space-y-3">
                    <div className="flex items-center justify-between">
                      <h2 className="text-[13px] font-medium text-muted-foreground">{sec.title}</h2>
                      <span className="text-[12px] text-muted-foreground/75 num">{sec.items.length}</span>
                    </div>
                    <div className="grid grid-cols-1 gap-3.5 sm:grid-cols-2 lg:grid-cols-3">
                      {sec.items.map(renderPluginCard)}
                    </div>
                  </section>
                ))}
              </div>
            )
          }
          const activeItems = sections[0]?.items || []
          return (
            <div className="grid grid-cols-1 gap-3.5 sm:grid-cols-2 lg:grid-cols-3">
              {activeItems.map(renderPluginCard)}
            </div>
          )
        })()}
      </div>

      <KDialog
        open={Boolean(activeExtDraft)}
        onOpenChange={v => {
          if (!v && ((activeExtDraft && savingPluginIds.has(activeExtDraft.id)) || replacingStrm)) return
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
                disabled={savingPluginIds.has(activeExtDraft.id)}
                onClick={async () => {
                  if (savingPluginRef.current.has(activeExtDraft.id)) return
                  const err = validatePluginDraft(activeExtDraft)
                  if (err) { toast.error(err); return }
                  const cfg: Record<string, any> = {}
                  const safeCfg: Record<string, any> = {}
                  for (const f of activeExtDraft.fields) {
                    if (isSensitiveKey(f.k) && !String(f.val ?? '').trim()) continue
                    if (isSensitiveKey(f.k) && hasRedactedValue(f.val)) continue
                    cfg[f.k] = f.val
                    if (!isSensitiveKey(f.k) && !hasRedactedValue(f.val)) safeCfg[f.k] = f.val
                  }
                  const targetId = activeExtDraft.id
                  savingPluginRef.current.add(targetId)
                  markPluginSaving(targetId, true)
                  try {
                    await api.savePlugin(targetId, activeExtDraft.enabled, cfg)
                    if (!mountedRef.current) return
                    const cleaned = {
                      ...activeExtDraft,
                      fields: activeExtDraft.fields.map(fd => (isSensitiveKey(fd.k) ? { ...fd, val: '' } : fd)),
                      config: { ...(activeExtDraft.config || {}), ...safeCfg },
                    }
                    setExtensions(prev => prev.map(x => (x.id === targetId ? cleaned : x)))
                    setActiveExtDraft(null)
                    toast.success('插件配置已保存')
                  } catch (e: any) {
                    if (mountedRef.current) toast.error(e.message)
                  } finally {
                    savingPluginRef.current.delete(targetId)
                    if (mountedRef.current) markPluginSaving(targetId, false)
                  }
                }}
              >
                {savingPluginIds.has(activeExtDraft.id) ? '保存中...' : '保存配置'}
              </KButton>
            </>
          ) : undefined
        }
      >
        {activeExtDraft && (
          <div className="min-h-0 flex-1 space-y-4 overflow-y-auto p-5">
            <p className="text-[12.5px] text-muted-foreground">{activeExtDraft.desc}</p>
            {activeExtDraft.id === 'ext_name' && (() => {
              const fm = Object.fromEntries(activeExtDraft.fields.map(f => [f.k, f.val]))
              const pvCfg = {
                pattern: String(fm.pattern ?? '{short}{(,cloud,)}.strm'),
                cloudLabel: String(fm.cloudLabel ?? ''),
                maxTitleLen: String(fm.maxTitleLen ?? '24'),
                stripEnglishAlias: Boolean(fm.stripEnglishAlias ?? true),
              }
              return (
                <div className="space-y-2 rounded-xl border border-border bg-subtle/60 p-3.5 text-[12px]">
                  <StrmRenamePreviewBox
                    pvCfg={pvCfg}
                    autoCloud="123pan"
                    customSample={customRenameSample}
                    onCustomSampleChange={setCustomRenameSample}
                    borderless
                  />
                  <div className="pt-1 text-[11px] leading-relaxed text-muted-foreground">
                    可用变量：<code className="font-mono">{'{short}'}</code> 缩短片名+集号 · <code className="font-mono">{'{title}'}</code> 片名 · <code className="font-mono">{'{se}'}</code> 季集 · <code className="font-mono">{'{year}'}</code> 年份 · <code className="font-mono">{'{cloud}'}</code> 网盘标签 · <code className="font-mono">{'{stem}'}</code> 原名。括号语法 <code className="font-mono">{'{(,cloud,)}'}</code> 仅在值非空时追加前后缀。
                  </div>
                </div>
              )
            })()}
            {activeExtDraft.id === 'ext_name' && Boolean(activeExtDraft.fields.find(f => f.k === 'useAi')?.val) && !(systemSettings.metaAiBaseUrl && hasMetaAiKey) && (
              <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-border/80 bg-subtle/40 px-3.5 py-2.5 text-[12px]">
                <span className="text-muted-foreground">需先在「设置 → AI 设置」配置模型接口与密钥后方可生效</span>
                <KButton
                  variant="ghost"
                  size="sm"
                  onClick={() => {
                    setActiveExtDraft(null)
                    setSettingsTab('ai')
                    setRoute('settings')
                  }}
                >
                  前往 AI 设置 <IconChevronRight className="h-3.5 w-3.5" />
                </KButton>
              </div>
            )}

            <div className="space-y-3">
              {activeExtDraft.fields.map((f, idx) =>
                f.type === 'bool' ? (
                  <SwitchRow
                    key={f.k}
                    borderless
                    title={f.label}
                    checked={Boolean(f.val)}
                    onCheckedChange={v =>
                      setActiveExtDraft(d =>
                        d ? { ...d, fields: d.fields.map((fd, i) => (i === idx ? { ...fd, val: v } : fd)) } : null,
                      )
                    }
                  />
                ) : activeExtDraft.id === 'ext_name' && f.k === 'pattern' ? (
                  <div key={f.k} className="space-y-1.5">
                    <label className="text-[12.5px] font-medium text-foreground/80">{f.label}</label>
                    <KCombobox
                      aria-label={f.label}
                      className="font-mono text-[12px]"
                      value={String(f.val ?? '')}
                      options={STRM_RENAME_PRESETS.map(p => ({ value: p.pattern, label: p.label, desc: p.pattern }))}
                      placeholder="{short}{(,cloud,)}.strm"
                      onChange={v =>
                        setActiveExtDraft(d =>
                          d ? { ...d, fields: d.fields.map((fd, i) => (i === idx ? { ...fd, val: v } : fd)) } : null,
                        )
                      }
                    />
                  </div>
                ) : activeExtDraft.id === 'ext_skip' && f.k === 'mode' ? (
                  <div key={f.k} className="space-y-1.5">
                    <label className="text-[12.5px] font-medium text-foreground/80">{f.label}</label>
                    <KSelect
                      aria-label={f.label}
                      value={String(f.val || 'exclude')}
                      onValueChange={v =>
                        setActiveExtDraft(d =>
                          d ? { ...d, fields: d.fields.map((fd, i) => (i === idx ? { ...fd, val: v } : fd)) } : null,
                        )
                      }
                      options={[
                        { value: 'exclude', label: '排除匹配项' },
                        { value: 'include', label: '仅保留匹配项' },
                      ]}
                    />
                  </div>
                ) : (
                  <div key={f.k} className="space-y-1.5">
                    <label className="text-[12.5px] font-medium text-foreground/80">{f.label}</label>
                    <KInput
                      aria-label={f.label}
                      type={isSensitiveKey(f.k) ? 'password' : 'text'}
                      className={isSensitiveKey(f.k) ? 'font-mono text-[12px]' : undefined}
                      placeholder={isSensitiveKey(f.k) ? '留空保持原有密钥不变' : undefined}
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
                  <label className="text-[12.5px] font-medium text-foreground/80">目标任务</label>
                  <KSelect
                    aria-label="目标任务"
                    value={replaceTaskId || '__none__'}
                    onValueChange={v => setReplaceTaskId(v === '__none__' ? '' : v)}
                    options={(() => {
                      const strmTasks = tasks.filter(t => t.steps.includes('strm'))
                      return strmTasks.length > 0
                        ? strmTasks.map(t => ({ value: t.id, label: t.name }))
                        : [{ value: '__none__', label: '暂无包含 STRM 的任务' }]
                    })()}
                  />
                </div>
                <div className="space-y-1.5">
                  <label className="text-[12.5px] font-medium text-foreground/80">查找旧地址</label>
                  <KInput
                    aria-label="查找旧地址"
                    className="font-mono text-[12.5px]"
                    placeholder="例如：http://192.168.1.10:8086"
                    value={replaceFind}
                    onChange={e => setReplaceFind(e.target.value)}
                  />
                </div>
                <div className="space-y-1.5">
                  <label className="text-[12.5px] font-medium text-foreground/80">替换为新地址</label>
                  <KInput
                    aria-label="替换为新地址"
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
                      if (replacingStrmRef.current || !replaceTaskId) return
                      if (!replaceFind.trim()) { toast.error('请填写需要查找的旧内容'); return }
                      replacingStrmRef.current = true
                      setReplacingStrm(true)
                      try {
                        const res = await api.replaceStrm(replaceTaskId, replaceFind, replaceTo)
                        if (!mountedRef.current) return
                        const auditId = res?.auditId || ''
                        setReplaceFind('')
                        setReplaceTo('')
                        toast.success(`已替换 ${res.replaced ?? 0} 个 STRM 链接内容`, {
                          action: auditId
                            ? {
                                label: '一键撤销',
                                onClick: (() => {
                                  let undoing = false
                                  return () => {
                                    if (undoing) return
                                    undoing = true
                                    void (async () => {
                                      try {
                                        await api.undoAudit(auditId)
                                        const boot = await api.bootstrap().catch(() => null)
                                        if (mountedRef.current && boot && Array.isArray(boot.audit)) setAuditLog(boot.audit)
                                        toast.success('已撤销 STRM 内容替换')
                                      } catch (e: any) { toast.error(`撤销失败：${e.message}`) }
                                      finally { undoing = false }
                                    })()
                                  }
                                })(),
                              }
                            : undefined,
                        })
                      } catch (e: any) {
                        if (mountedRef.current) toast.error(e.message)
                      } finally {
                        replacingStrmRef.current = false
                        if (mountedRef.current) setReplacingStrm(false)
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

      <MetadataSourceDialog
        open={Boolean(activeMetaSourcePlugin)}
        onOpenChange={v => !v && setActiveMetaSourcePlugin(null)}
        plugin={activeMetaSourcePlugin}
        defaultProxyUrl={bootstrapped ? String(systemSettings.proxyUrl ?? '') : DEFAULT_GLOBAL_PROXY_URL}
        hasTmdbKey={hasTmdbKey}
        hasBangumiToken={hasBangumiToken}
        hasFanartKey={hasFanartKey}
        onSaved={(pluginId, nextEnabled, nextCfg, secretUpdate) => {
          if (secretUpdate.tmdb) setHasTmdbKey(true)
          if (secretUpdate.bangumi) setHasBangumiToken(true)
          if (secretUpdate.fanart) setHasFanartKey(true)
          setExtensions(prev =>
            prev.map(x => {
              if (x.id !== pluginId) return x
              const seen = new Set<string>()
              const fields = x.fields.map(f => {
                seen.add(f.k)
                return Object.prototype.hasOwnProperty.call(nextCfg, f.k) ? { ...f, val: nextCfg[f.k] } : f
              })
              for (const [k, v] of Object.entries(nextCfg)) {
                if (!seen.has(k)) {
                  fields.push({ k, label: k, val: v, ...(typeof v === 'boolean' ? { type: 'bool' as const } : {}) })
                }
              }
              return { ...x, enabled: nextEnabled, fields, config: { ...(x.config || {}), ...nextCfg } }
            }),
          )
        }}
      />

      <TgChannelPluginDialog
        open={Boolean(activeTgPlugin)}
        onOpenChange={v => !v && setActiveTgPlugin(null)}
        plugin={activeTgPlugin}
        hasTgBridgeToken={hasTgBridgeToken}
        hasTgIngestSecret={hasTgIngestSecret}
        onChannelsChange={setTgEnabledCount}
        onSaved={(nextEnabled, cleanedFields, bridgeChanged) => {
          if (bridgeChanged.tok) setHasTgBridgeToken(true)
          else if (bridgeChanged.tokCleared) setHasTgBridgeToken(false)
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
