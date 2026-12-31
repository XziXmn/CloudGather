import React, { useEffect, useRef, useState } from 'react'
import { toast } from 'sonner'
import { IconChevronRight } from '@/components/icons/AppIcons'
import { useApp, type ExtensionItem } from '@/data/store'
import { api } from '@/lib/api'
import { cn } from '@/lib/utils'
import { KButton, KCombobox, KInput, KSelect, KTabs, SwitchRow } from '@/components/kit/KitPrimitives'
import { SettingsCard, SettingsField, SettingsPageHeader } from './SettingsPrimitives'

const FALLBACK_LANG_COMBO_OPTIONS = [
  { value: 'zh-CN,zh-SG,zh-HK,zh-TW,ja-JP', label: '中文优先 + 日文（推荐）', desc: 'zh-CN,zh-SG,zh-HK,zh-TW,ja-JP' },
  { value: 'zh-CN,zh-TW,zh-HK', label: '仅中文（简→繁）', desc: 'zh-CN,zh-TW,zh-HK' },
  { value: 'zh-TW,zh-HK,zh-CN', label: '仅中文（繁→简）', desc: 'zh-TW,zh-HK,zh-CN' },
  { value: 'zh-CN,en-US', label: '简体中文 + 英文', desc: 'zh-CN,en-US' },
  { value: 'ja-JP,en-US', label: '日文 + 英文', desc: 'ja-JP,en-US' },
]

const REFRESH_SCOPE_PRESETS = [
  { key: 'NoOverview', label: '无简介' },
  { key: 'NoImage', label: '无图' },
  { key: 'NonChineseOverview', label: '非中文简介' },
  { key: 'DefaultEpisodeName', label: '默认集标题' },
]

function fieldsToMap(ext?: ExtensionItem): Record<string, any> {
  if (!ext) return {}
  return Object.fromEntries(ext.fields.map(f => [f.k, f.val]))
}

function parseListCSV(raw: string): string[] {
  return String(raw || '')
    .replace(/[，；;]/g, ',')
    .split(',')
    .map(s => s.trim())
    .filter(Boolean)
}

function ChipToggle({
  active,
  label,
  onClick,
}: {
  active: boolean
  label: string
  onClick: () => void
}) {
  return (
    <button
      type="button"
      aria-pressed={active}
      onClick={onClick}
      className={cn(
        'pressable inline-flex items-center rounded-lg border px-2.5 py-1.5 text-[12px] font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/45',
        active
          ? 'border-primary/65 bg-primary-soft primary-text'
          : 'border-border bg-card text-foreground/80 hover:border-foreground/20 hover:bg-subtle',
      )}
    >
      {label}
    </button>
  )
}

function buildPayloads(
  scrape: Record<string, any>,
  complete: Record<string, any>,
  zh: Record<string, any>,
): {
  ok: true
  nextScrapeCfg: Record<string, any>
  nextCompleteCfg: Record<string, any>
  nextZhCfg: Record<string, any>
  snap: string
} | { ok: false; err: string; tab: 'scrape' | 'person' | 'lang' } {
  const concRaw = String(scrape.concurrency ?? '').trim()
  if (concRaw === '') {
    return { ok: false, err: '并发线程数不能为空', tab: 'scrape' }
  }
  const conc = Number(concRaw)
  if (!Number.isFinite(conc) || !Number.isInteger(conc) || conc < 1 || conc > 8) {
    return { ok: false, err: '并发线程数须为 1–8 的整数', tab: 'scrape' }
  }
  const maxActRaw = String(scrape.maxActors ?? '').trim()
  if (maxActRaw === '') {
    return { ok: false, err: '演员表最大数量不能为空', tab: 'person' }
  }
  const maxAct = Number(maxActRaw)
  if (!Number.isFinite(maxAct) || !Number.isInteger(maxAct) || maxAct < 0 || maxAct > 50) {
    return { ok: false, err: '演员表最大数量须为 0–50 的整数', tab: 'person' }
  }
  const lookbackRaw = String(complete.episodeRefreshLookbackDays ?? '').trim()
  if (lookbackRaw === '') {
    return { ok: false, err: '剧集刷新回溯天数不能为空', tab: 'person' }
  }
  const lookback = Number(lookbackRaw)
  if (!Number.isFinite(lookback) || !Number.isInteger(lookback) || lookback < 0 || lookback > 3650) {
    return { ok: false, err: '剧集刷新回溯天数须为 0–3650 的整数', tab: 'person' }
  }

  // Never include credentials, mirror URLs, proxyUrl, or AI settings — those belong to ext_meta_* plugins & Settings -> General / AI.
  const nextScrapeCfg: Record<string, any> = {
    source: String(scrape.source || 'tmdb'),
    lang: String(scrape.lang || 'zh-CN'),
    imageQuality: String(scrape.imageQuality || 'original'),
    writeNfo: Boolean(scrape.writeNfo),
    downloadPoster: Boolean(scrape.downloadPoster),
    downloadFanart: Boolean(scrape.downloadFanart),
    downloadClearlogo: Boolean(scrape.downloadClearlogo),
    downloadSeasonPoster: Boolean(scrape.downloadSeasonPoster),
    downloadEpisodeThumb: Boolean(scrape.downloadEpisodeThumb),
    keepExisting: Boolean(scrape.keepExisting),
    maxActors: String(maxAct),
    concurrency: String(conc),
    fallbackLanguages: String(scrape.fallbackLanguages || '').trim(),
    convertToSimplified: Boolean(scrape.convertToSimplified),
    blockNonFallbackOverview: Boolean(scrape.blockNonFallbackOverview),
    preferOriginalPoster: Boolean(scrape.preferOriginalPoster),
    pinyinSortTitle: Boolean(scrape.pinyinSortTitle),
    cleanCollectionSuffix: Boolean(scrape.cleanCollectionSuffix),
    enhancePerson: Boolean(scrape.enhancePerson),
    mergeSeasonCast: Boolean(scrape.mergeSeasonCast),
    hideNoImageActors: Boolean(scrape.hideNoImageActors),
    doubanFallback: Boolean(scrape.doubanFallback),
    enableEpisodeGroup: Boolean(scrape.enableEpisodeGroup),
    localEpisodeGroup: Boolean(scrape.localEpisodeGroup),
    cleanEpisodeName: Boolean(scrape.cleanEpisodeName),
  }
  const nextCompleteCfg: Record<string, any> = {
    ...complete,
    source: nextScrapeCfg.source,
    lang: nextScrapeCfg.lang,
    concurrency: nextScrapeCfg.concurrency,
    episodeRefreshLookbackDays: String(lookback),
    cleanEpisodeName: Boolean(nextScrapeCfg.cleanEpisodeName),
  }
  const nextZhCfg: Record<string, any> = { ...zh }
  delete nextZhCfg.aiBaseUrl
  delete nextZhCfg.aiModel
  delete nextZhCfg.aiApiKey
  delete nextZhCfg.aiFallback
  nextZhCfg.lang = String(zh.lang || nextScrapeCfg.lang || 'zh-CN')
  nextZhCfg.convertToSimplified = Boolean(nextScrapeCfg.convertToSimplified)
  nextZhCfg.blockNonFallbackOverview = Boolean(nextScrapeCfg.blockNonFallbackOverview)
  nextZhCfg.doubanFallback = Boolean(nextScrapeCfg.doubanFallback)
  const snap = JSON.stringify({ s: nextScrapeCfg, c: nextCompleteCfg, z: nextZhCfg })
  return { ok: true, nextScrapeCfg, nextCompleteCfg, nextZhCfg, snap }
}

export function MetadataSettingsPanel() {
  const {
    extensions,
    setExtensions,
    bootstrapped,
    metadataCacheCount,
    setMetadataCacheCount,
    setSystemSettings,
    setRoute,
    setPluginCategory,
  } = useApp()

  const scrapePlugin = extensions.find(e => e.id === 'ext_scrape')
  const completePlugin = extensions.find(e => e.id === 'ext_complete')
  const zhPlugin = extensions.find(e => e.id === 'ext_zh')

  const [tab, setTab] = useState<'scrape' | 'person' | 'lang'>('scrape')
  const [clearingCache, setClearingCache] = useState(false)

  const [scrapeCfg, setScrapeCfg] = useState<Record<string, any>>({})
  const [completeCfg, setCompleteCfg] = useState<Record<string, any>>({})
  const [zhCfg, setZhCfg] = useState<Record<string, any>>({})

  const clearingCacheRef = useRef(false)
  const hydratedRef = useRef({ scrape: false, complete: false, zh: false })
  const lastExtSigRef = useRef({ scrape: '', complete: '', zh: '' })
  const dirtyRef = useRef({ scrape: false, complete: false, zh: false })
  const mountedRef = useRef(true)
  const extensionsRef = useRef(extensions)
  extensionsRef.current = extensions
  const scrapeRef = useRef<Record<string, any>>({})
  const completeRef = useRef<Record<string, any>>({})
  const zhRef = useRef<Record<string, any>>({})
  const lastSavedSnapRef = useRef({ scrape: '', complete: '', zh: '' })
  const saveQueueRef = useRef<Promise<void>>(Promise.resolve())

  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
    }
  }, [])

  useEffect(() => {
    if (!bootstrapped) return
    const sm = fieldsToMap(scrapePlugin)
    const cm = fieldsToMap(completePlugin)
    const zm = fieldsToMap(zhPlugin)

    let changedAny = false
    const smSig = scrapePlugin ? JSON.stringify(sm) : ''
    if (scrapePlugin && (!hydratedRef.current.scrape || smSig !== lastExtSigRef.current.scrape) && !dirtyRef.current.scrape) {
      const initS = {
        source: 'tmdb',
        lang: 'zh-CN',
        imageQuality: 'original',
        writeNfo: true,
        downloadPoster: true,
        downloadFanart: true,
        downloadClearlogo: true,
        downloadSeasonPoster: true,
        downloadEpisodeThumb: true,
        keepExisting: true,
        maxActors: '15',
        concurrency: '4',
        fallbackLanguages: 'zh-CN,zh-SG,zh-HK,zh-TW,ja-JP',
        convertToSimplified: true,
        blockNonFallbackOverview: false,
        preferOriginalPoster: false,
        pinyinSortTitle: false,
        cleanCollectionSuffix: true,
        enhancePerson: false,
        mergeSeasonCast: false,
        hideNoImageActors: false,
        doubanFallback: true,
        enableEpisodeGroup: false,
        localEpisodeGroup: false,
        cleanEpisodeName: true,
        ...sm,
      }
      hydratedRef.current.scrape = true
      lastExtSigRef.current.scrape = smSig
      scrapeRef.current = initS
      setScrapeCfg(initS)
      changedAny = true
    }
    const cmSig = completePlugin ? JSON.stringify(cm) : ''
    if (completePlugin && (!hydratedRef.current.complete || cmSig !== lastExtSigRef.current.complete) && !dirtyRef.current.complete) {
      const initC = {
        source: scrapeRef.current.source || sm.source || 'tmdb',
        lang: scrapeRef.current.lang || sm.lang || 'zh-CN',
        fillNfo: true,
        fillPoster: true,
        fillFanart: false,
        fillClearlogo: true,
        fillSeasonPoster: true,
        fillEpisodeThumb: true,
        fillMissingFields: true,
        episodeRefreshScope: 'NoOverview,NoImage',
        episodeRefreshLookbackDays: '365',
        cleanEpisodeName: true,
        concurrency: scrapeRef.current.concurrency || sm.concurrency || '4',
        ...cm,
      }
      hydratedRef.current.complete = true
      lastExtSigRef.current.complete = cmSig
      completeRef.current = initC
      setCompleteCfg(initC)
      changedAny = true
    }
    const zmSig = zhPlugin ? JSON.stringify(zm) : ''
    if (zhPlugin && (!hydratedRef.current.zh || zmSig !== lastExtSigRef.current.zh) && !dirtyRef.current.zh) {
      const initZ: Record<string, any> = {
        lang: scrapeRef.current.lang || sm.lang || 'zh-CN',
        translateTitle: true,
        translatePlot: true,
        translateGenre: true,
        translateTagline: true,
        onlyNonChinese: true,
        fallbackBangumi: true,
        convertToSimplified: true,
        blockNonFallbackOverview: false,
        doubanFallback: true,
        ...zm,
      }
      delete initZ.aiBaseUrl
      delete initZ.aiModel
      delete initZ.aiApiKey
      delete initZ.aiFallback
      hydratedRef.current.zh = true
      lastExtSigRef.current.zh = zmSig
      zhRef.current = initZ
      setZhCfg(initZ)
      changedAny = true
    }
    if (changedAny) {
      const built = buildPayloads(scrapeRef.current, completeRef.current, zhRef.current)
      if (built.ok) {
        if (scrapePlugin && !dirtyRef.current.scrape) lastSavedSnapRef.current.scrape = JSON.stringify(built.nextScrapeCfg)
        if (completePlugin && !dirtyRef.current.complete) lastSavedSnapRef.current.complete = JSON.stringify(built.nextCompleteCfg)
        if (zhPlugin && !dirtyRef.current.zh) lastSavedSnapRef.current.zh = JSON.stringify(built.nextZhCfg)
      }
    }
  }, [bootstrapped, scrapePlugin, completePlugin, zhPlugin])

  const patchExtItem = (item: ExtensionItem, nextCfg: Record<string, any>) => {
    const seen = new Set<string>()
    const fields = item.fields.map(f => {
      seen.add(f.k)
      return Object.prototype.hasOwnProperty.call(nextCfg, f.k) ? { ...f, val: nextCfg[f.k] } : f
    })
    for (const [k, v] of Object.entries(nextCfg)) {
      if (!seen.has(k)) {
        fields.push({ k, label: k, val: v, ...(typeof v === 'boolean' ? { type: 'bool' as const } : {}) })
      }
    }
    return { ...item, fields, config: { ...(item.config || {}), ...nextCfg } }
  }

  const commitAutoSave = () => {
    const run = async () => {
      if (!bootstrapped) return
      if (!hydratedRef.current.scrape && !hydratedRef.current.complete && !hydratedRef.current.zh) return
      const built = buildPayloads(scrapeRef.current, completeRef.current, zhRef.current)
      if (!built.ok) {
        if (mountedRef.current) setTab(built.tab)
        toast.error(built.err, { id: 'settings-autosave-err' })
        return
      }
      const curExts = extensionsRef.current
      const items: Array<{ key: 'scrape' | 'complete' | 'zh'; id: string; cfg: Record<string, any>; snap: string }> = [
        { key: 'scrape', id: 'ext_scrape', cfg: built.nextScrapeCfg, snap: JSON.stringify(built.nextScrapeCfg) },
        { key: 'complete', id: 'ext_complete', cfg: built.nextCompleteCfg, snap: JSON.stringify(built.nextCompleteCfg) },
        { key: 'zh', id: 'ext_zh', cfg: built.nextZhCfg, snap: JSON.stringify(built.nextZhCfg) },
      ]
      const pending = items.filter(it => hydratedRef.current[it.key] && it.snap !== lastSavedSnapRef.current[it.key])
      if (pending.length === 0) return

      let savedCount = 0
      try {
        for (const it of pending) {
          const curItem = curExts.find(x => x.id === it.id)
          const curEnabled = curItem ? Boolean(curItem.enabled) : true
          await api.savePlugin(it.id, curEnabled, it.cfg)
          lastSavedSnapRef.current[it.key] = it.snap
          // Only clear dirtyRef when the live draft still matches the snapshot we just saved.
          const afterBuilt = buildPayloads(scrapeRef.current, completeRef.current, zhRef.current)
          if (afterBuilt.ok) {
            const liveSnap = it.key === 'scrape'
              ? JSON.stringify(afterBuilt.nextScrapeCfg)
              : it.key === 'complete'
                ? JSON.stringify(afterBuilt.nextCompleteCfg)
                : JSON.stringify(afterBuilt.nextZhCfg)
            if (liveSnap === it.snap) dirtyRef.current[it.key] = false
          }
          savedCount++
          if (it.id === 'ext_scrape' && it.cfg.lang) {
            setSystemSettings(prev => ({ ...prev, tmdbLang: String(it.cfg.lang) }))
          }
          setExtensions(prev => prev.map(x => (x.id === it.id ? patchExtItem(x, it.cfg) : x)))
        }
        if (savedCount > 0) {
          const now = new Date()
          const hhmmss = `${String(now.getHours()).padStart(2, '0')}:${String(now.getMinutes()).padStart(2, '0')}:${String(now.getSeconds()).padStart(2, '0')}`
          toast.success(`已自动保存 · 元数据 · ${hhmmss}`, { id: 'settings-autosave', duration: 2500 })
        }
      } catch (e: any) {
        toast.error(e.message || '保存失败', { id: 'settings-autosave-err' })
      }
    }
    saveQueueRef.current = saveQueueRef.current.then(run, run)
  }

  const setS = (k: string, v: any, saveNow = false) => {
    dirtyRef.current.scrape = true
    const next = { ...scrapeRef.current, [k]: v }
    scrapeRef.current = next
    setScrapeCfg(next)
    if (saveNow) commitAutoSave()
  }
  const setC = (k: string, v: any, saveNow = false) => {
    dirtyRef.current.complete = true
    const next = { ...completeRef.current, [k]: v }
    completeRef.current = next
    setCompleteCfg(next)
    if (saveNow) commitAutoSave()
  }
  const setZ = (k: string, v: any, saveNow = false) => {
    dirtyRef.current.zh = true
    const next = { ...zhRef.current, [k]: v }
    zhRef.current = next
    setZhCfg(next)
    if (saveNow) commitAutoSave()
  }

  const scopeList = parseListCSV(String(completeCfg.episodeRefreshScope || ''))
  const toggleScope = (key: string) => {
    const exists = scopeList.some(x => x.toLowerCase() === key.toLowerCase())
    const next = exists
      ? scopeList.filter(x => x.toLowerCase() !== key.toLowerCase())
      : [...scopeList, key]
    setC('episodeRefreshScope', next.join(','), true)
  }

  return (
    <div className="space-y-4">
      <SettingsPageHeader
        title="元数据"
        desc="统一管理影视刮削、演职人员整理、剧集补全与语言汉化策略。"
        action={
          <div className="flex items-center gap-2">
            <span className="text-[12px] text-muted-foreground num">缓存 {metadataCacheCount} 条</span>
            <KButton
              variant="outline"
              size="sm"
              disabled={clearingCache}
              onClick={async () => {
                if (clearingCacheRef.current || clearingCache) return
                clearingCacheRef.current = true
                setClearingCache(true)
                try {
                  const res = await api.clearMetadataCache()
                  setMetadataCacheCount(res.remaining ?? 0)
                  toast.success(`已清空 ${res.cleared ?? 0} 条元数据缓存`)
                } catch (e: any) {
                  toast.error(e.message)
                } finally {
                  clearingCacheRef.current = false
                  if (mountedRef.current) setClearingCache(false)
                }
              }}
            >
              {clearingCache ? '清空中...' : '清空缓存'}
            </KButton>
            <KButton
              variant="ghost"
              size="sm"
              onClick={() => {
                setPluginCategory('metaSource')
                setRoute('plugins')
              }}
            >
              站点插件 <IconChevronRight className="h-3.5 w-3.5" />
            </KButton>
          </div>
        }
      />

      <SettingsCard>
        <div className="overflow-x-auto pb-0.5">
          <KTabs
            variant="underline"
            value={tab}
            onValueChange={v => setTab(v as typeof tab)}
            layoutId="settings-meta-tabs"
            items={[
              { value: 'scrape', label: '刮削与海报' },
              { value: 'person', label: '演员与剧集刷新' },
              { value: 'lang', label: '语言与汉化' },
            ]}
          />
        </div>

        {tab === 'scrape' && (
          <div className="space-y-4 pt-1">
            <div className="grid grid-cols-1 gap-4 sm:grid-cols-3">
              <SettingsField label="默认识别源">
                <KSelect
                  aria-label="默认识别源"
                  value={String(scrapeCfg.source || 'tmdb')}
                  onValueChange={v => setS('source', v, true)}
                  options={[
                    { value: 'tmdb', label: 'TMDB' },
                    { value: 'hybrid', label: 'TMDB + Bangumi 联合' },
                    { value: 'bangumi', label: 'Bangumi' },
                    { value: 'douban', label: '豆瓣（识别补充）' },
                  ]}
                />
              </SettingsField>
              <SettingsField label="并发线程数 (1–8)">
                <KInput
                  type="number"
                  min={1}
                  max={8}
                  className="num"
                  value={String(scrapeCfg.concurrency ?? '4')}
                  onChange={e => setS('concurrency', e.target.value)}
                  onBlur={commitAutoSave}
                />
              </SettingsField>
              <SettingsField label="图片清晰度">
                <KSelect
                  aria-label="图片清晰度"
                  value={String(scrapeCfg.imageQuality || 'original')}
                  onValueChange={v => setS('imageQuality', v, true)}
                  options={[
                    { value: 'original', label: '原图画质' },
                    { value: 'balanced', label: '均衡省空间' },
                  ]}
                />
              </SettingsField>
            </div>

            <div>
              <SwitchRow title="写入 NFO 文件" desc="兼容 Emby / Jellyfin / Infuse" checked={Boolean(scrapeCfg.writeNfo)} onCheckedChange={v => setS('writeNfo', v, true)} />
              <SwitchRow title="保留已有刮削不覆盖" desc="跳过已存在的 NFO 与图片文件" checked={Boolean(scrapeCfg.keepExisting)} onCheckedChange={v => setS('keepExisting', v, true)} />
              <SwitchRow title="下载海报" checked={Boolean(scrapeCfg.downloadPoster)} onCheckedChange={v => setS('downloadPoster', v, true)} />
              <SwitchRow title="下载背景图" checked={Boolean(scrapeCfg.downloadFanart)} onCheckedChange={v => setS('downloadFanart', v, true)} />
              <SwitchRow title="下载透明 Logo" checked={Boolean(scrapeCfg.downloadClearlogo)} onCheckedChange={v => setS('downloadClearlogo', v, true)} />
              <SwitchRow title="下载季海报" checked={Boolean(scrapeCfg.downloadSeasonPoster)} onCheckedChange={v => setS('downloadSeasonPoster', v, true)} />
              <SwitchRow title="下载单集剧照" checked={Boolean(scrapeCfg.downloadEpisodeThumb)} onCheckedChange={v => setS('downloadEpisodeThumb', v, true)} />
            </div>

            <div className="border-t border-border/70 pt-4">
              <div className="mb-1 text-[13px] font-semibold text-foreground/85">高级刮削策略</div>
              <div>
                <SwitchRow title="优先原语言海报" desc="按影视原始语言挑选海报" checked={Boolean(scrapeCfg.preferOriginalPoster)} onCheckedChange={v => setS('preferOriginalPoster', v, true)} />
                <SwitchRow title="拼音首字母排序标题" desc="方便华语库按首字母排序" checked={Boolean(scrapeCfg.pinyinSortTitle)} onCheckedChange={v => setS('pinyinSortTitle', v, true)} />
                <SwitchRow title="清理合集「（系列）」后缀" checked={Boolean(scrapeCfg.cleanCollectionSuffix)} onCheckedChange={v => setS('cleanCollectionSuffix', v, true)} />
                <SwitchRow title="支持 TMDB 剧集组刮削" desc="按目录下剧集组配置覆盖默认季集顺序" checked={Boolean(scrapeCfg.enableEpisodeGroup)} onCheckedChange={v => setS('enableEpisodeGroup', v, true)} />
                <SwitchRow title="启用本地剧集组缓存" checked={Boolean(scrapeCfg.localEpisodeGroup)} onCheckedChange={v => setS('localEpisodeGroup', v, true)} />
              </div>
            </div>
          </div>
        )}

        {tab === 'person' && (
          <div className="space-y-4 pt-1">
            <div>
              <div className="mb-3 text-[13px] font-semibold text-foreground/85">演职人员整理</div>
              <div className="mb-2 grid grid-cols-1 gap-4 sm:grid-cols-2">
                <SettingsField label="演员表上限 (0–50，0 不写入)">
                  <KInput
                    type="number"
                    min={0}
                    max={50}
                    className="num"
                    value={String(scrapeCfg.maxActors ?? '15')}
                    onChange={e => setS('maxActors', e.target.value)}
                    onBlur={commitAutoSave}
                  />
                </SettingsField>
              </div>
              <div>
                <SwitchRow title="演职人员中文别名增强" desc="自动提取中文译名并清理人名多余空格" checked={Boolean(scrapeCfg.enhancePerson)} onCheckedChange={v => setS('enhancePerson', v, true)} />
                <SwitchRow title="合并各季演员至剧集" desc="去重合并各季演职人员信息" checked={Boolean(scrapeCfg.mergeSeasonCast)} onCheckedChange={v => setS('mergeSeasonCast', v, true)} />
                <SwitchRow title="隐藏无头像演员" checked={Boolean(scrapeCfg.hideNoImageActors)} onCheckedChange={v => setS('hideNoImageActors', v, true)} />
              </div>
            </div>

            <div className="space-y-3 border-t border-border/70 pt-4">
              <div className="text-[13px] font-semibold text-foreground/85">剧集刷新与补全</div>

              <SettingsField label="刷新范围">
                <div className="flex flex-wrap gap-2 pt-0.5">
                  {REFRESH_SCOPE_PRESETS.map(item => (
                    <ChipToggle
                      key={item.key}
                      active={scopeList.some(x => x.toLowerCase() === item.key.toLowerCase())}
                      label={item.label}
                      onClick={() => toggleScope(item.key)}
                    />
                  ))}
                </div>
              </SettingsField>

              <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
                <SettingsField label="回溯天数 (0–3650，0 不限)">
                  <KInput
                    type="number"
                    min={0}
                    max={3650}
                    className="num"
                    value={String(completeCfg.episodeRefreshLookbackDays ?? '365')}
                    onChange={e => setC('episodeRefreshLookbackDays', e.target.value)}
                    onBlur={commitAutoSave}
                  />
                </SettingsField>
              </div>

              <div>
                <SwitchRow title="清理分集标题残留季集号" desc="自动移除标题末尾季集标记污染" checked={Boolean(scrapeCfg.cleanEpisodeName)} onCheckedChange={v => setS('cleanEpisodeName', v, true)} />
                <SwitchRow title="补齐占位标题与空简介" checked={Boolean(completeCfg.fillMissingFields)} onCheckedChange={v => setC('fillMissingFields', v, true)} />
                <SwitchRow title="补缺 NFO 文件" checked={Boolean(completeCfg.fillNfo)} onCheckedChange={v => setC('fillNfo', v, true)} />
                <SwitchRow title="补缺海报" checked={Boolean(completeCfg.fillPoster)} onCheckedChange={v => setC('fillPoster', v, true)} />
                <SwitchRow title="补缺背景图" checked={Boolean(completeCfg.fillFanart)} onCheckedChange={v => setC('fillFanart', v, true)} />
                <SwitchRow title="补缺透明 Logo" checked={Boolean(completeCfg.fillClearlogo)} onCheckedChange={v => setC('fillClearlogo', v, true)} />
                <SwitchRow title="补缺季海报" checked={Boolean(completeCfg.fillSeasonPoster)} onCheckedChange={v => setC('fillSeasonPoster', v, true)} />
                <SwitchRow title="补缺单集剧照" checked={Boolean(completeCfg.fillEpisodeThumb)} onCheckedChange={v => setC('fillEpisodeThumb', v, true)} />
              </div>
            </div>
          </div>
        )}

        {tab === 'lang' && (
          <div className="space-y-4 pt-1">
            <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
              <SettingsField label="首选匹配语言">
                <KSelect
                  aria-label="首选匹配语言"
                  value={String(scrapeCfg.lang || 'zh-CN')}
                  onValueChange={v => {
                    const nextS = { ...scrapeRef.current, lang: v }
                    scrapeRef.current = nextS
                    dirtyRef.current.scrape = true
                    setScrapeCfg(nextS)
                    if (v === 'zh-CN' || v === 'zh-TW') {
                      const nextZ = { ...zhRef.current, lang: v }
                      zhRef.current = nextZ
                      dirtyRef.current.zh = true
                      setZhCfg(nextZ)
                    }
                    commitAutoSave()
                  }}
                  options={[
                    { value: 'zh-CN', label: '简体中文' },
                    { value: 'zh-TW', label: '繁体中文' },
                    { value: 'ja-JP', label: '日文' },
                    { value: 'en-US', label: '英文' },
                  ]}
                />
              </SettingsField>

              <SettingsField label="备选语言链（逗号分隔）">
                <KCombobox
                  aria-label="备选语言链"
                  className="font-mono text-[12px]"
                  value={String(scrapeCfg.fallbackLanguages || '')}
                  options={FALLBACK_LANG_COMBO_OPTIONS}
                  placeholder="zh-CN,zh-SG,zh-HK,zh-TW,ja-JP"
                  onChange={v => setS('fallbackLanguages', v)}
                  onSelect={v => setS('fallbackLanguages', v, true)}
                  onBlur={commitAutoSave}
                />
              </SettingsField>
            </div>

            <div>
              <SwitchRow title="繁体中文自动转简体" desc="目标为简体中文时自动转换港台繁体译文" checked={Boolean(scrapeCfg.convertToSimplified)} onCheckedChange={v => setS('convertToSimplified', v, true)} />
              <SwitchRow title="屏蔽非备选语言简介" desc="语种不在备选链内时留空，避免混入英文简介" checked={Boolean(scrapeCfg.blockNonFallbackOverview)} onCheckedChange={v => setS('blockNonFallbackOverview', v, true)} />
              <SwitchRow title="汉化影片与单集标题" checked={Boolean(zhCfg.translateTitle)} onCheckedChange={v => setZ('translateTitle', v, true)} />
              <SwitchRow title="汉化剧情简介" checked={Boolean(zhCfg.translatePlot)} onCheckedChange={v => setZ('translatePlot', v, true)} />
              <SwitchRow title="汉化英文类型标签" checked={Boolean(zhCfg.translateGenre)} onCheckedChange={v => setZ('translateGenre', v, true)} />
              <SwitchRow title="汉化宣传标语" checked={Boolean(zhCfg.translateTagline)} onCheckedChange={v => setZ('translateTagline', v, true)} />
              <SwitchRow title="仅处理外文条目" desc="跳过已为中文的条目" checked={Boolean(zhCfg.onlyNonChinese)} onCheckedChange={v => setZ('onlyNonChinese', v, true)} />
              <SwitchRow title="番剧缺中文时使用 Bangumi 补充" checked={Boolean(zhCfg.fallbackBangumi)} onCheckedChange={v => setZ('fallbackBangumi', v, true)} />
              <SwitchRow title="缺中文时使用豆瓣补充" checked={Boolean(scrapeCfg.doubanFallback)} onCheckedChange={v => setS('doubanFallback', v, true)} />
            </div>
          </div>
        )}
      </SettingsCard>
    </div>
  )
}
