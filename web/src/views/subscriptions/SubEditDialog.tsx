import React, { useEffect, useRef, useState } from 'react'
import { toast } from 'sonner'
import { IconSliders, IconSearch } from '@/components/icons/AppIcons'
import { KButton, KCheckbox, KDialog, KInput, KSelect, KTabs, SwitchRow } from '@/components/kit/KitPrimitives'
import {
  api,
  type DefaultSubscribeConfig,
  type DiscoveryProviderStatus,
  type FilterRuleGroupItem,
  type MediaIdentifyResult,
  type TGSourceChannelItem,
  type TMDBEpisodeGroupItem,
} from '@/lib/api'
import type { StorageConn, TaskItem } from '@/data/store'
import {
  EFFECT_OPTIONS,
  MEDIA_TYPE_LABEL,
  QUALITY_OPTIONS,
  RESOLUTION_OPTIONS,
  applyDefaultConfigToForm,
  makeEmptySubForm,
  type SubFormState,
} from './constants'

export function SubEditDialog({
  open,
  onOpenChange,
  mode,
  form,
  setForm,
  storages,
  tasks,
  ruleGroups,
  providers,
  tgChannels,
  backendOnline,
  saving,
  onSave,
  onOpenRuleGroups,
  defaultStorageId,
  defaultConfigs,
  onSaveDefaults,
}: {
  open: boolean
  onOpenChange: (v: boolean) => void
  mode: 'subscription' | 'default'
  form: SubFormState
  setForm: React.Dispatch<React.SetStateAction<SubFormState>>
  storages: StorageConn[]
  tasks: TaskItem[]
  ruleGroups: FilterRuleGroupItem[]
  providers: DiscoveryProviderStatus[]
  tgChannels: TGSourceChannelItem[]
  backendOnline: boolean
  saving: boolean
  onSave: () => Promise<void>
  onOpenRuleGroups: () => void
  defaultStorageId: string
  defaultConfigs: Record<string, DefaultSubscribeConfig>
  onSaveDefaults: (mt: string, cfg: DefaultSubscribeConfig) => Promise<void>
}) {
  const [tab, setTab] = useState<'basic' | 'filter'>('basic')
  const [identifyBusy, setIdentifyBusy] = useState(false)
  const [identifyResults, setIdentifyResults] = useState<MediaIdentifyResult[]>([])
  const [epGroups, setEpGroups] = useState<TMDBEpisodeGroupItem[]>([])
  const [defType, setDefType] = useState<'tv' | 'anime' | 'variety' | 'movie'>('tv')
  const [savingDef, setSavingDef] = useState(false)
  const identifyReqRef = useRef(0)
  const defaultInitKeyRef = useRef('')
  const prevTemplateRef = useRef<SubFormState | null>(null)

  useEffect(() => {
    if (!open) {
      identifyReqRef.current += 1
      defaultInitKeyRef.current = ''
      prevTemplateRef.current = null
      setIdentifyBusy(false)
      return
    }
    setTab('basic')
    setIdentifyResults([])
    if (mode === 'default') {
      defaultInitKeyRef.current = 'default:tv'
      setDefType('tv')
      setForm(applyDefaultConfigToForm(makeEmptySubForm(defaultStorageId), defaultConfigs['tv'], 'tv'))
    } else if (!form.id) {
      const mt = form.mediaType || 'tv'
      prevTemplateRef.current = applyDefaultConfigToForm(makeEmptySubForm(defaultStorageId), defaultConfigs[mt], mt)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, mode])

  useEffect(() => {
    if (!open || mode !== 'default') return
    const key = `${mode}:${defType}`
    if (defaultInitKeyRef.current === key) return
    defaultInitKeyRef.current = key
    setForm(applyDefaultConfigToForm(makeEmptySubForm(defaultStorageId), defaultConfigs[defType], defType))
  }, [open, mode, defType, defaultConfigs, defaultStorageId, setForm])

  useEffect(() => {
    const tid = Number(form.tmdbId)
    if (!open || mode !== 'subscription' || !backendOnline || !tid || tid <= 0) {
      setEpGroups([])
      return
    }
    let cancelled = false
    api.listTMDBEpisodeGroups(tid)
      .then(res => {
        if (!cancelled) setEpGroups(res || [])
      })
      .catch(() => {
        if (!cancelled) setEpGroups([])
      })
    return () => {
      cancelled = true
    }
  }, [open, mode, backendOnline, form.tmdbId])

  const handleIdentify = async () => {
    if (!form.title.trim()) {
      toast.error('请先输入剧名或片名再识别')
      return
    }
    if (!backendOnline) {
      toast.info('离线演示模式下无法调用 TMDB/Bangumi 识别')
      return
    }
    const reqId = ++identifyReqRef.current
    setIdentifyBusy(true)
    try {
      const source = form.mediaType === 'anime' ? 'bangumi' : 'tmdb'
      const res = await api.identifyMedia({
        source,
        mediaType: form.mediaType === 'movie' ? 'movie' : 'tv',
        query: form.title.trim(),
        year: form.year.trim(),
      })
      if (identifyReqRef.current !== reqId) return
      if (res?.missingKey) {
        toast.warning('尚未配置 TMDB API 密钥，请先在「插件 → 媒体刮削」配置')
        setIdentifyResults([])
        return
      }
      if (res?.error && (res.results || []).length === 0) {
        toast.warning(String(res.error))
        setIdentifyResults([])
        return
      }
      setIdentifyResults(res.results || [])
      if ((res.results || []).length === 0) toast.info('未找到匹配条目，可手动填写 TMDB / Bangumi ID')
    } catch (e: any) {
      if (identifyReqRef.current !== reqId) return
      toast.error(`识别失败：${e.message}`)
    } finally {
      if (identifyReqRef.current === reqId) setIdentifyBusy(false)
    }
  }

  const toggleGroup = (id: string) => {
    setForm(f => ({
      ...f,
      filterGroupIds: f.filterGroupIds.includes(id)
        ? f.filterGroupIds.filter(x => x !== id)
        : [...f.filterGroupIds, id],
    }))
  }

  const toggleSite = (siteKey: string) => {
    setForm(f => ({
      ...f,
      sourceSites: f.sourceSites.includes(siteKey)
        ? f.sourceSites.filter(x => x !== siteKey)
        : [...f.sourceSites, siteKey],
    }))
  }

  const handleConfirmDefault = async () => {
    const inc = form.includeRegex.trim()
    const exc = form.excludeRegex.trim()
    if (inc) {
      try { new RegExp(inc) } catch { toast.error('包含正则表达式语法有误'); return }
    }
    if (exc) {
      try { new RegExp(exc) } catch { toast.error('排除正则表达式语法有误'); return }
    }
    setSavingDef(true)
    try {
      await onSaveDefaults(defType, {
        primaryStorageId: form.primaryStorageId,
        primaryDstPath: form.primaryDstPath.trim(),
        secondaryStorageId: form.secondaryStorageId,
        secondaryDstPath: form.secondaryDstPath.trim(),
        routingPolicy: form.routingPolicy,
        linkedPipelineId: form.linkedPipelineId,
        autoMode: form.autoMode,
        zhOnly: form.zhOnly,
        minQuality: form.minQuality,
        minSeeds: Number(form.minSeeds) || 0,
        quality: form.quality,
        resolution: form.resolution,
        effect: form.effect,
        includeRegex: form.includeRegex.trim(),
        excludeRegex: form.excludeRegex.trim(),
        filterGroupIds: form.filterGroupIds,
        customWords: form.customWords,
        sourceSites: form.sourceSites,
        searchIntervalHours: Math.max(0, Number(form.searchIntervalHours) || 0),
        allowUpgrade: form.allowUpgrade,
        bestVersionFull: form.bestVersionFull,
      })
      onOpenChange(false)
    } catch {
      /* toasted in parent */
    } finally {
      setSavingDef(false)
    }
  }

  const isDefault = mode === 'default'

  return (
    <KDialog
      open={open}
      onOpenChange={v => {
        if (!v && (saving || savingDef)) return
        onOpenChange(v)
      }}
      title={isDefault ? '默认订阅规则模板' : form.id ? '编辑连载订阅' : '新建连载订阅'}
      className="!w-[min(700px,calc(100vw-24px))] sm:h-[min(720px,calc(100vh-44px))]"
      footer={
        <>
          <KButton variant="outline" size="sm" onClick={onOpenRuleGroups}>
            <IconSliders className="h-3.5 w-3.5" /> 管理规则组
          </KButton>
          <div className="flex gap-2">
            <KButton variant="outline" disabled={saving || savingDef} onClick={() => onOpenChange(false)}>取消</KButton>
            {isDefault ? (
              <KButton variant="primary" disabled={savingDef} onClick={() => void handleConfirmDefault()}>
                {savingDef ? '保存中...' : `保存${MEDIA_TYPE_LABEL[defType]}默认规则`}
              </KButton>
            ) : (
              <KButton variant="primary" disabled={saving} onClick={() => void onSave()}>
                {saving ? '保存中...' : '保存订阅'}
              </KButton>
            )}
          </div>
        </>
      }
    >
      <div className="min-h-0 flex-1 space-y-4 overflow-y-auto px-5 py-4 [scrollbar-gutter:stable]">
        {isDefault && (
          <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-border bg-subtle/40 px-3.5 py-2.5">
            <span className="text-[12.5px] text-muted-foreground">新建该类型订阅时自动应用以下默认值（仅限云盘转存/离线/秒传）</span>
            <KTabs
              value={defType}
              onValueChange={v => setDefType(v as 'tv' | 'anime' | 'variety' | 'movie')}
              layoutId="sub-def-type"
              items={[
                { value: 'tv', label: '剧集' },
                { value: 'anime', label: '番剧' },
                { value: 'variety', label: '综艺' },
                { value: 'movie', label: '电影' },
              ]}
            />
          </div>
        )}

        <KTabs
          value={tab}
          onValueChange={v => setTab(v as 'basic' | 'filter')}
          layoutId="sub-edit-tabs"
          fullWidth
          items={[
            { value: 'basic', label: '基础与云盘路由' },
            { value: 'filter', label: '筛选、规则组与站点' },
          ]}
        />

        {tab === 'basic' && (
          <div className="space-y-4">
            {!isDefault && (
              <>
                <div className="flex flex-wrap items-end gap-2">
                  <div className="min-w-[200px] flex-1 space-y-1">
                    <label className="text-[12px] font-medium text-muted-foreground">剧名 / 片名 *</label>
                    <KInput value={form.title} onChange={e => setForm(f => ({ ...f, title: e.target.value }))} placeholder="例如：葬送的芙莉莲 / 庆余年" />
                  </div>
                  <KButton variant="outline" size="sm" disabled={identifyBusy} onClick={() => void handleIdentify()}>
                    <IconSearch className="h-3.5 w-3.5" /> {identifyBusy ? '识别中...' : '匹配 TMDB/BGM'}
                  </KButton>
                </div>

                {identifyResults.length > 0 && (
                  <div className="max-h-40 divide-y divide-border overflow-y-auto rounded-lg border border-border bg-subtle/40 text-[12px]">
                    {identifyResults.slice(0, 5).map((r, i) => (
                      <button
                        key={i}
                        type="button"
                        onClick={() => {
                          setForm(f => ({
                            ...f,
                            title: r.title || f.title,
                            year: r.year || f.year,
                            tmdbId: r.tmdbId ? String(r.tmdbId) : (r.bangumiId ? '' : f.tmdbId),
                            bgmId: r.bangumiId ? String(r.bangumiId) : (r.tmdbId ? '' : f.bgmId),
                            posterUrl: r.posterUrl || f.posterUrl,
                            backdropUrl: r.backdropUrl || f.backdropUrl,
                            voteAverage: r.rating || f.voteAverage,
                            overview: r.overview || f.overview,
                          }))
                          setIdentifyResults([])
                        }}
                        className="flex w-full items-center justify-between gap-2 px-3 py-2 text-left hover:bg-card"
                      >
                        <span className="truncate font-medium text-foreground">{r.title}</span>
                        <span className="shrink-0 text-muted-foreground num">{r.year} · {r.rating || r.provider}</span>
                      </button>
                    ))}
                  </div>
                )}

                <div className="grid grid-cols-2 gap-2.5 sm:grid-cols-4">
                  <div className="space-y-1">
                    <label className="text-[12px] font-medium text-muted-foreground">类型</label>
                    <KSelect
                      aria-label="类型"
                      value={form.mediaType}
                      onValueChange={v => {
                        if (mode === 'subscription' && !form.id) {
                          setForm(f => {
                            const prevTpl = prevTemplateRef.current || applyDefaultConfigToForm(makeEmptySubForm(defaultStorageId), defaultConfigs[f.mediaType], f.mediaType)
                            const nextTpl = applyDefaultConfigToForm(makeEmptySubForm(defaultStorageId), defaultConfigs[v], v)
                            const tplKeys: Array<keyof SubFormState> = [
                              'primaryStorageId',
                              'primaryDstPath',
                              'secondaryStorageId',
                              'secondaryDstPath',
                              'routingPolicy',
                              'linkedPipelineId',
                              'autoMode',
                              'zhOnly',
                              'minQuality',
                              'minSeeds',
                              'quality',
                              'resolution',
                              'effect',
                              'includeRegex',
                              'excludeRegex',
                              'filterGroupIds',
                              'customWords',
                              'sourceSites',
                              'searchIntervalHours',
                              'allowUpgrade',
                              'bestVersionFull',
                            ]
                            const patched: SubFormState = { ...f, mediaType: v }
                            for (const k of tplKeys) {
                              if (JSON.stringify(f[k]) === JSON.stringify(prevTpl[k])) {
                                ;(patched as any)[k] = nextTpl[k]
                              }
                            }
                            prevTemplateRef.current = nextTpl
                            return patched
                          })
                        } else {
                          setForm(f => ({ ...f, mediaType: v }))
                        }
                      }}
                      options={[
                        { value: 'tv', label: '剧集' },
                        { value: 'anime', label: '番剧' },
                        { value: 'variety', label: '综艺' },
                        { value: 'movie', label: '电影' },
                      ]}
                    />
                  </div>
                  <div className="space-y-1">
                    <label className="text-[12px] font-medium text-muted-foreground">季数</label>
                    <KInput type="number" className="num" value={form.seasonNum} onChange={e => setForm(f => ({ ...f, seasonNum: e.target.value }))} />
                  </div>
                  <div className="space-y-1">
                    <label className="text-[12px] font-medium text-muted-foreground">年份</label>
                    <KInput type="number" className="num" value={form.year} onChange={e => setForm(f => ({ ...f, year: e.target.value }))} />
                  </div>
                  <div className="space-y-1">
                    <label className="text-[12px] font-medium text-muted-foreground">TMDB ID</label>
                    <KInput type="number" className="num" value={form.tmdbId} onChange={e => setForm(f => ({ ...f, tmdbId: e.target.value }))} />
                  </div>
                </div>

                <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-3">
                  <div className="space-y-1">
                    <label className="text-[12px] font-medium text-muted-foreground">Bangumi ID</label>
                    <KInput type="number" className="num" aria-label="Bangumi ID" placeholder="可选" value={form.bgmId} onChange={e => setForm(f => ({ ...f, bgmId: e.target.value }))} />
                  </div>
                  <div className="space-y-1">
                    <label className="text-[12px] font-medium text-muted-foreground">自定义搜索词（留空用剧名）</label>
                    <KInput value={form.keyword} onChange={e => setForm(f => ({ ...f, keyword: e.target.value }))} placeholder="可选：精准搜索别名" />
                  </div>
                  <div className="space-y-1">
                    <label className="text-[12px] font-medium text-muted-foreground">别名（逗号分隔）</label>
                    <KInput value={form.aliasesText} onChange={e => setForm(f => ({ ...f, aliasesText: e.target.value }))} placeholder="英文名, 简称" />
                  </div>
                </div>

                {form.mediaType !== 'movie' && (
                  <div className="grid grid-cols-2 gap-2.5 sm:grid-cols-3">
                    <div className="space-y-1">
                      <label className="text-[12px] font-medium text-muted-foreground">起始集数</label>
                      <KInput type="number" min={1} className="num" value={form.startEpisode} onChange={e => setForm(f => ({ ...f, startEpisode: e.target.value }))} />
                    </div>
                    <div className="space-y-1">
                      <label className="text-[12px] font-medium text-muted-foreground">总集数（0 自动）</label>
                      <KInput
                        type="number"
                        min={0}
                        className="num"
                        value={form.totalEpisode}
                        onChange={e => {
                          const raw = e.target.value
                          const trimmed = raw.trim()
                          const n = Number(trimmed)
                          setForm(f => ({
                            ...f,
                            totalEpisode: raw,
                            manualTotalEpisode: trimmed !== '' && Number.isFinite(n) && n > 0,
                          }))
                        }}
                      />
                    </div>
                    <div className="flex items-end pb-1">
                      <label className="flex cursor-pointer items-center gap-2 text-[12px] text-muted-foreground">
                        <KCheckbox checked={form.manualTotalEpisode} onCheckedChange={v => setForm(f => ({ ...f, manualTotalEpisode: v }))} />
                        <span>锁定总集数</span>
                      </label>
                    </div>
                  </div>
                )}
              </>
            )}

            <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
              <div className="space-y-1">
                <label className="text-[12px] font-medium text-muted-foreground">主目标云盘</label>
                <KSelect
                  aria-label="主目标云盘"
                  value={form.primaryStorageId || '__none__'}
                  onValueChange={v => setForm(f => ({ ...f, primaryStorageId: v === '__none__' ? '' : v }))}
                  options={
                    storages.length > 0
                      ? storages.map(st => ({ value: st.id, label: st.name }))
                      : [{ value: '__none__', label: '请先添加存储' }]
                  }
                />
              </div>
              <div className="space-y-1">
                <label className="text-[12px] font-medium text-muted-foreground">主目标目录</label>
                <KInput className="font-mono text-[12px]" value={form.primaryDstPath} onChange={e => setForm(f => ({ ...f, primaryDstPath: e.target.value }))} placeholder="/nas/剧集/剧名 (2026)/Season 01" />
              </div>
              <div className="space-y-1">
                <label className="text-[12px] font-medium text-muted-foreground">备选云盘（可选）</label>
                <KSelect
                  aria-label="备选云盘"
                  value={form.secondaryStorageId || '__none__'}
                  onValueChange={v => setForm(f => ({ ...f, secondaryStorageId: v === '__none__' ? '' : v }))}
                  options={[{ value: '__none__', label: '不配置备选存储' }, ...storages.map(st => ({ value: st.id, label: st.name }))]}
                />
              </div>
              <div className="space-y-1">
                <label className="text-[12px] font-medium text-muted-foreground">备选目录（可选）</label>
                <KInput className="font-mono text-[12px]" value={form.secondaryDstPath} onChange={e => setForm(f => ({ ...f, secondaryDstPath: e.target.value }))} placeholder="/nas/备份/..." />
              </div>
            </div>

            <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-3">
              <div className="space-y-1">
                <label className="text-[12px] font-medium text-muted-foreground">路由策略</label>
                <KSelect
                  aria-label="路由策略"
                  value={form.routingPolicy}
                  onValueChange={v => setForm(f => ({ ...f, routingPolicy: v }))}
                  options={[
                    { value: 'prefer_primary', label: '主存储优先' },
                    { value: 'match_source_drive', label: '同源网盘路由' },
                    { value: 'mirror_both', label: '双盘镜像' },
                  ]}
                />
              </div>
              <div className="space-y-1">
                <label className="text-[12px] font-medium text-muted-foreground">级联入库任务</label>
                <KSelect
                  aria-label="级联入库任务"
                  value={form.linkedPipelineId || '__none__'}
                  onValueChange={v => setForm(f => ({ ...f, linkedPipelineId: v === '__none__' ? '' : v }))}
                  options={[{ value: '__none__', label: '不自动级联任务' }, ...tasks.map(t => ({ value: t.id, label: t.name }))]}
                />
              </div>
              <div className="space-y-1">
                <label className="text-[12px] font-medium text-muted-foreground">检查周期（0=日历窗口）</label>
                <KInput type="number" min={0} max={8760} className="num" value={form.searchIntervalHours} onChange={e => setForm(f => ({ ...f, searchIntervalHours: e.target.value }))} placeholder="小时" />
              </div>
            </div>

            <div className="rounded-xl border border-border bg-card px-3.5 py-1">
              <SwitchRow
                title="自动执行（高置信度直走转存 / 离线 / 秒传）"
                desc="关闭则仅写入候选队列等待人工确认"
                checked={form.autoMode === 'auto'}
                onCheckedChange={v => setForm(f => ({ ...f, autoMode: v ? 'auto' : 'ask_first' }))}
              />
              <SwitchRow
                title="启用洗版升级（allowUpgrade）"
                desc="新版本落盘验真达更高优先级后，旧版才写入延迟防误删队列"
                checked={form.allowUpgrade}
                onCheckedChange={v => setForm(f => ({ ...f, allowUpgrade: v }))}
              />
              {form.allowUpgrade && form.mediaType !== 'movie' && (
                <SwitchRow
                  title="全集洗版模式（bestVersionFull）"
                  desc="要求整包覆盖 [起始集, 总集数] 全部集数且优先级严格更高"
                  checked={form.bestVersionFull}
                  onCheckedChange={v => setForm(f => ({ ...f, bestVersionFull: v }))}
                />
              )}
              {!isDefault && !form.id && (
                <SwitchRow
                  title="保存后立即同步播出日历"
                  checked={form.syncSchedule}
                  onCheckedChange={v => setForm(f => ({ ...f, syncSchedule: v }))}
                />
              )}
            </div>
          </div>
        )}

        {tab === 'filter' && (
          <div className="space-y-4">
            <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-3">
              <div className="space-y-1">
                <label className="text-[12px] font-medium text-muted-foreground">质量筛选</label>
                <KSelect
                  aria-label="质量筛选"
                  value={form.quality || '__all__'}
                  onValueChange={v => setForm(f => ({ ...f, quality: v === '__all__' ? '' : v }))}
                  options={QUALITY_OPTIONS.map(o => ({ value: o.value || '__all__', label: o.label }))}
                />
              </div>
              <div className="space-y-1">
                <label className="text-[12px] font-medium text-muted-foreground">分辨率筛选</label>
                <KSelect
                  aria-label="分辨率筛选"
                  value={form.resolution || '__all__'}
                  onValueChange={v => setForm(f => ({ ...f, resolution: v === '__all__' ? '' : v }))}
                  options={RESOLUTION_OPTIONS.map(o => ({ value: o.value || '__all__', label: o.label }))}
                />
              </div>
              <div className="space-y-1">
                <label className="text-[12px] font-medium text-muted-foreground">特效筛选</label>
                <KSelect
                  aria-label="特效筛选"
                  value={form.effect || '__all__'}
                  onValueChange={v => setForm(f => ({ ...f, effect: v === '__all__' ? '' : v }))}
                  options={EFFECT_OPTIONS.map(o => ({ value: o.value || '__all__', label: o.label }))}
                />
              </div>
            </div>

            <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
              <div className="space-y-1">
                <label className="text-[12px] font-medium text-muted-foreground">最低清晰度兜底</label>
                <KSelect
                  aria-label="最低清晰度兜底"
                  value={form.minQuality}
                  onValueChange={v => setForm(f => ({ ...f, minQuality: v }))}
                  options={[
                    { value: 'all', label: '不限' },
                    { value: '4k', label: '仅 4K' },
                    { value: '1080p', label: '1080P 及以上' },
                    { value: '720p', label: '720P 及以上' },
                  ]}
                />
              </div>
              <div className="space-y-1">
                <label className="text-[12px] font-medium text-muted-foreground">磁力离线最低做种数</label>
                <KInput type="number" min={0} className="num" value={form.minSeeds} onChange={e => setForm(f => ({ ...f, minSeeds: e.target.value }))} />
              </div>
            </div>

            <div className="rounded-xl border border-border bg-card px-3.5 py-1">
              <SwitchRow title="仅匹配中文字幕 / 国粤语" checked={form.zhOnly} onCheckedChange={v => setForm(f => ({ ...f, zhOnly: v }))} />
            </div>

            {/* Priority Rule Groups multi-select */}
            <div className="space-y-1.5">
              <div className="flex items-center justify-between">
                <label className="text-[12px] font-medium text-muted-foreground">优先级规则组（不勾选则沿用全局默认）</label>
                <button type="button" onClick={onOpenRuleGroups} className="text-[11.5px] primary-text hover:underline">编辑规则组</button>
              </div>
              <div className="flex flex-wrap gap-2 rounded-xl border border-border bg-subtle/30 p-3">
                {ruleGroups.length === 0 ? (
                  <span className="text-[12px] text-muted-foreground">暂无规则组</span>
                ) : (
                  ruleGroups.map(g => (
                    <label key={g.id} className="inline-flex cursor-pointer items-center gap-1.5 rounded-lg border border-border bg-card px-2.5 py-1.5 text-[12px]">
                      <KCheckbox checked={form.filterGroupIds.includes(g.id)} onCheckedChange={() => toggleGroup(g.id)} />
                      <span>{g.name}</span>
                      {g.isDefaultSub && <span className="text-[10px] primary-text">默认</span>}
                      {g.isDefaultUpgrade && <span className="text-[10px] success-text">洗版</span>}
                    </label>
                  ))
                )}
              </div>
            </div>

            <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
              <div className="space-y-1">
                <label className="text-[12px] font-medium text-muted-foreground">包含正则（必须命中）</label>
                <KInput className="font-mono text-[12px]" value={form.includeRegex} onChange={e => setForm(f => ({ ...f, includeRegex: e.target.value }))} placeholder="例如：CNSUB|特效" />
              </div>
              <div className="space-y-1">
                <label className="text-[12px] font-medium text-muted-foreground">排除正则（命中即淘汰）</label>
                <KInput className="font-mono text-[12px]" value={form.excludeRegex} onChange={e => setForm(f => ({ ...f, excludeRegex: e.target.value }))} placeholder="例如：预告|TC|CAM" />
              </div>
            </div>

            <div className="space-y-1">
              <label className="text-[12px] font-medium text-muted-foreground">自定义识别词（每行一条：屏蔽词 / 原词 =&gt; 替换词 / 正则 &lt;&gt; EP-12）</label>
              <textarea
                value={form.customWords}
                onChange={e => setForm(f => ({ ...f, customWords: e.target.value }))}
                rows={3}
                placeholder={'混乱字幕组\n2nd Season => S02\nS02 <> EP-12'}
                className="w-full rounded-lg border border-input bg-card p-2.5 font-mono text-[12px] focus:border-primary focus:outline-none focus-visible:ring-2 focus-visible:ring-ring/25"
              />
            </div>

            {/* Source Sites / TG Channels whitelist */}
            <div className="space-y-1.5">
              <label className="text-[12px] font-medium text-muted-foreground">限定数据源站点（不勾选=全部已启用源）</label>
              <div className="flex flex-wrap gap-2 rounded-xl border border-border bg-subtle/30 p-3">
                {providers.map(p => (
                  <label key={p.descriptor.id} className="inline-flex cursor-pointer items-center gap-1.5 rounded-lg border border-border bg-card px-2.5 py-1 text-[12px]">
                    <KCheckbox checked={form.sourceSites.includes(p.descriptor.id)} onCheckedChange={() => toggleSite(p.descriptor.id)} />
                    <span>{p.descriptor.name}</span>
                  </label>
                ))}
                {tgChannels.map(ch => {
                  const key = `tg:${ch.chatRef}`
                  return (
                    <label key={key} className="inline-flex cursor-pointer items-center gap-1.5 rounded-lg border border-border bg-card px-2.5 py-1 text-[12px]">
                      <KCheckbox checked={form.sourceSites.includes(key)} onCheckedChange={() => toggleSite(key)} />
                      <span>TG: {ch.title || ch.chatRef}</span>
                    </label>
                  )
                })}
                {providers.length === 0 && tgChannels.length === 0 && (
                  <span className="text-[12px] text-muted-foreground">默认启用所有已配置源（tg / hgeme）</span>
                )}
              </div>
            </div>

            {!isDefault && epGroups.length > 0 && (
              <div className="space-y-1">
                <label className="text-[12px] font-medium text-muted-foreground">TMDB 剧集组（可选，用于绝对集数/DVD 排序）</label>
                <KSelect
                  aria-label="TMDB 剧集组"
                  value={form.episodeGroup || '__default__'}
                  onValueChange={v => setForm(f => ({ ...f, episodeGroup: v === '__default__' ? '' : v }))}
                  options={[
                    { value: '__default__', label: '默认播出顺序' },
                    ...epGroups.map(g => ({ value: g.id, label: `${g.name}（${g.episodeCount} 集）` })),
                  ]}
                />
              </div>
            )}
          </div>
        )}
      </div>
    </KDialog>
  )
}
