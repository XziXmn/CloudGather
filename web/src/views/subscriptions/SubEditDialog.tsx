import React, { useEffect, useRef, useState } from 'react'
import { toast } from 'sonner'
import { IconSliders, IconSearch, IconRefresh } from '@/components/icons/AppIcons'
import { KButton, KCheckbox, KDialog, KInput, KPathInput, KSelect, KSwitch, KTabs } from '@/components/kit/KitPrimitives'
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
import { cn } from '@/lib/utils'
import {
  EFFECT_OPTIONS,
  MEDIA_TYPE_LABEL,
  QUALITY_OPTIONS,
  RESOLUTION_OPTIONS,
  applyDefaultConfigToForm,
  getCloudStorages,
  makeEmptySubForm,
  type SubFormState,
} from './constants'

const FIELD_CLS = 'h-10 rounded-xl'

function FormField({
  label,
  hint,
  action,
  className,
  children,
}: {
  label: string
  hint?: string
  action?: React.ReactNode
  className?: string
  children: React.ReactNode
}) {
  return (
    <div className={cn('min-w-0 space-y-1.5', className)}>
      <div className="flex items-center justify-between gap-2">
        <label className="text-[12.5px] font-medium text-foreground/80">{label}</label>
        {action}
      </div>
      {children}
      {hint && <p className="text-[11.5px] leading-relaxed text-muted-foreground/75">{hint}</p>}
    </div>
  )
}

function FormToggle({
  title,
  desc,
  checked,
  onCheckedChange,
}: {
  title: string
  desc?: string
  checked: boolean
  onCheckedChange: (v: boolean) => void
}) {
  return (
    <div className="flex items-start gap-3 py-0.5">
      <div className="shrink-0 pt-0.5">
        <KSwitch checked={checked} onCheckedChange={onCheckedChange} aria-label={title} />
      </div>
      <div className="min-w-0">
        <div className="text-[13.5px] font-medium leading-snug text-foreground">{title}</div>
        {desc && <p className="mt-0.5 text-[11.5px] leading-relaxed text-muted-foreground/75">{desc}</p>}
      </div>
    </div>
  )
}

function ChipOption({
  active,
  label,
  badge,
  badgeTone,
  onClick,
}: {
  active: boolean
  label: string
  badge?: string
  badgeTone?: 'primary' | 'success'
  onClick: () => void
}) {
  return (
    <button
      type="button"
      aria-pressed={active}
      onClick={onClick}
      className={cn(
        'pressable inline-flex items-center gap-1.5 rounded-lg border px-3 py-1.5 text-[12.5px] font-medium focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/45',
        active
          ? 'border-primary/65 bg-primary-soft primary-text'
          : 'border-border bg-card text-foreground/80 hover:border-foreground/20 hover:bg-subtle',
      )}
    >
      <span>{label}</span>
      {badge && (
        <span className={cn('text-[10.5px]', badgeTone === 'success' ? 'success-text' : 'primary-text opacity-85')}>
          {badge}
        </span>
      )}
    </button>
  )
}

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
  onGoAddStorage,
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
  onGoAddStorage?: () => void
}) {
  const cloudStorages = getCloudStorages(storages)
  const hasPrimaryCloud = cloudStorages.some(st => st.id === form.primaryStorageId)
  const hasSecondaryCloud = cloudStorages.some(st => st.id === form.secondaryStorageId)
  const [tab, setTab] = useState<'basic' | 'filter'>('basic')
  const [identifyBusy, setIdentifyBusy] = useState(false)
  const [identifyResults, setIdentifyResults] = useState<MediaIdentifyResult[]>([])
  const [epGroups, setEpGroups] = useState<TMDBEpisodeGroupItem[]>([])
  const [defType, setDefType] = useState<'tv' | 'anime' | 'variety' | 'movie'>('tv')
  const [savingDef, setSavingDef] = useState(false)
  const identifyReqRef = useRef(0)
  const defaultInitKeyRef = useRef('')
  const defDraftsRef = useRef<Partial<Record<'tv' | 'anime' | 'variety' | 'movie', SubFormState>>>({})
  const prevTemplateRef = useRef<SubFormState | null>(null)

  useEffect(() => {
    if (!open) {
      identifyReqRef.current += 1
      defaultInitKeyRef.current = ''
      defDraftsRef.current = {}
      prevTemplateRef.current = null
      setIdentifyBusy(false)
      return
    }
    setTab('basic')
    setIdentifyResults([])
    if (mode === 'default') {
      defDraftsRef.current = {}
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
    const cached = defDraftsRef.current[defType]
    setForm(cached ?? applyDefaultConfigToForm(makeEmptySubForm(defaultStorageId), defaultConfigs[defType], defType))
  }, [open, mode, defType, defaultConfigs, defaultStorageId, setForm])

  useEffect(() => {
    if (!open || mode !== 'subscription' || form.id) return
    const mt = form.mediaType || 'tv'
    prevTemplateRef.current = applyDefaultConfigToForm(makeEmptySubForm(defaultStorageId), defaultConfigs[mt], mt)
  }, [open, mode, form.id, form.mediaType, defaultStorageId, defaultConfigs])

  useEffect(() => {
    if (!open || mode !== 'default') return
    const validIds = new Set(ruleGroups.map(g => g.id))
    for (const k of Object.keys(defDraftsRef.current) as Array<'tv' | 'anime' | 'variety' | 'movie'>) {
      const draft = defDraftsRef.current[k]
      if (!draft) continue
      const filtered = draft.filterGroupIds.filter(id => validIds.has(id))
      if (filtered.length !== draft.filterGroupIds.length) {
        defDraftsRef.current[k] = { ...draft, filterGroupIds: filtered }
      }
    }
  }, [open, mode, ruleGroups])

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
      toast.info('离线演示模式下无法调用在线元数据识别')
      return
    }
    const reqId = ++identifyReqRef.current
    setIdentifyBusy(true)
    try {
      const res = await api.identifyMedia({
        source: 'all',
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
      if ((res.results || []).length === 0) toast.info('未找到匹配条目，可手动填写豆瓣 / TMDB / Bangumi ID')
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
      delete defDraftsRef.current[defType]
      const remainingTypes = Object.keys(defDraftsRef.current)
      if (remainingTypes.length > 0) {
        toast.info(`已保存「${MEDIA_TYPE_LABEL[defType]}」默认规则，还有其他类型的未保存草稿可继续保存`)
      } else {
        onOpenChange(false)
      }
    } catch {
      /* toasted in parent */
    } finally {
      setSavingDef(false)
    }
  }

  const isDefault = mode === 'default'
  const dialogSubtitle = isDefault
    ? '新建对应类型订阅时自动应用以下配置'
    : form.id && form.title
      ? `${form.title}${form.mediaType !== 'movie' && form.seasonNum ? ` S${String(form.seasonNum).padStart(2, '0')}` : ''}`
      : undefined

  const mergeTemplateForType = (f: SubFormState, nextType: string): SubFormState => {
    const prevTpl = prevTemplateRef.current || applyDefaultConfigToForm(makeEmptySubForm(defaultStorageId), defaultConfigs[f.mediaType], f.mediaType)
    const nextTpl = applyDefaultConfigToForm(makeEmptySubForm(defaultStorageId), defaultConfigs[nextType], nextType)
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
    const patched: SubFormState = { ...f, mediaType: nextType }
    for (const k of tplKeys) {
      if (JSON.stringify(f[k]) === JSON.stringify(prevTpl[k])) {
        ;(patched as any)[k] = nextTpl[k]
      }
    }
    return patched
  }

  const handleMediaTypeChange = (v: string) => {
    if (mode === 'subscription' && !form.id) {
      setForm(f => mergeTemplateForType(f, v))
    } else {
      setForm(f => ({ ...f, mediaType: v }))
    }
  }

  return (
    <KDialog
      open={open}
      onOpenChange={v => {
        if (!v && (saving || savingDef)) return
        onOpenChange(v)
      }}
      title={isDefault ? '默认订阅规则' : form.id ? '编辑订阅' : '新建订阅'}
      subtitle={dialogSubtitle}
      className="!w-[min(740px,calc(100vw-24px))] sm:h-[min(740px,calc(100vh-40px))]"
      footer={
        <>
          <KButton variant="ghost" size="sm" onClick={onOpenRuleGroups}>
            <IconSliders className="h-3.5 w-3.5" /> 管理规则组
          </KButton>
          <div className="flex items-center gap-2.5">
            <KButton variant="outline" className="h-9 rounded-xl px-4" disabled={saving || savingDef} onClick={() => onOpenChange(false)}>取消</KButton>
            {isDefault ? (
              <KButton variant="primary" className="h-9 rounded-xl px-5" disabled={savingDef} onClick={() => void handleConfirmDefault()}>
                {savingDef ? '保存中...' : `保存${MEDIA_TYPE_LABEL[defType]}默认规则`}
              </KButton>
            ) : (
              <KButton variant="primary" className="h-9 rounded-xl px-5" disabled={saving} onClick={() => void onSave()}>
                {saving ? '保存中...' : '保存订阅'}
              </KButton>
            )}
          </div>
        </>
      }
    >
      <div className="min-h-0 flex-1 overflow-y-auto px-6 py-5 [scrollbar-gutter:stable]">
        {isDefault && (
          <div className="mb-5 flex flex-wrap items-center justify-between gap-3">
            <span className="text-[12.5px] text-muted-foreground">选择默认模板类型</span>
            <KTabs
              value={defType}
              onValueChange={v => {
                const nextType = v as 'tv' | 'anime' | 'variety' | 'movie'
                if (nextType === defType) return
                const baseline = applyDefaultConfigToForm(makeEmptySubForm(defaultStorageId), defaultConfigs[defType], defType)
                if (JSON.stringify(form) !== JSON.stringify(baseline)) {
                  defDraftsRef.current[defType] = form
                } else {
                  delete defDraftsRef.current[defType]
                }
                setDefType(nextType)
              }}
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
          variant="underline"
          value={tab}
          onValueChange={v => setTab(v as 'basic' | 'filter')}
          layoutId="sub-edit-tabs"
          items={[
            { value: 'basic', label: '基础' },
            { value: 'filter', label: '进阶' },
          ]}
        />

        {tab === 'basic' && (
          <div className="mt-6 space-y-6">
            {!isDefault && (
              <>
                <FormField label="片名" hint="输入剧名或片名，可点击右侧匹配元数据（豆瓣 / TMDB / Bangumi）">
                  <div className="flex items-center gap-2.5">
                    <KInput
                      className={cn(FIELD_CLS, 'min-w-0 flex-1')}
                      value={form.title}
                      onChange={e => setForm(f => ({ ...f, title: e.target.value }))}
                      placeholder="例如：葬送的芙莉莲 / 庆余年 / 沙丘"
                    />
                    <KButton
                      variant="outline"
                      className="h-10 shrink-0 rounded-xl px-4"
                      aria-label="匹配元数据"
                      disabled={identifyBusy}
                      onClick={() => void handleIdentify()}
                    >
                      {identifyBusy ? <IconRefresh className="h-4 w-4 animate-spin" /> : <IconSearch className="h-4 w-4" />} {identifyBusy ? '匹配中...' : '匹配'}
                    </KButton>
                  </div>
                </FormField>

                {identifyResults.length > 0 && (
                  <div className="-mt-3 max-h-52 divide-y divide-border/70 overflow-y-auto rounded-xl border border-border bg-subtle/40 text-[12.5px]">
                    {identifyResults.slice(0, 8).map((r, i) => {
                      const srcLabel = r.provider === 'douban' ? '豆瓣' : r.provider === 'bangumi' ? 'Bangumi' : 'TMDB'
                      return (
                        <button
                          key={i}
                          type="button"
                          onClick={() => {
                            setForm(f => {
                              const nextType = !f.id && (r.subType === 'movie' || r.subType === 'tv' || r.subType === 'anime' || r.subType === 'variety')
                                ? r.subType
                                : f.mediaType
                              const base = !f.id && nextType !== f.mediaType ? mergeTemplateForType(f, nextType) : f
                              return {
                                ...base,
                                title: r.title || f.title,
                                mediaType: nextType,
                                year: r.year || f.year,
                                seasonNum: r.seasonNum && r.seasonNum > 0 ? String(r.seasonNum) : f.seasonNum,
                                totalEpisode: r.episodesCount && r.episodesCount > 0 ? String(r.episodesCount) : f.totalEpisode,
                                doubanId: r.doubanId || f.doubanId,
                                tmdbId: r.tmdbId ? String(r.tmdbId) : f.tmdbId,
                                bgmId: r.bangumiId ? String(r.bangumiId) : f.bgmId,
                                aliasesText: r.aliases && r.aliases.length > 0 ? r.aliases.join(', ') : f.aliasesText,
                                posterUrl: r.posterUrl || f.posterUrl,
                                backdropUrl: r.backdropUrl || f.backdropUrl,
                                voteAverage: r.rating || f.voteAverage,
                                overview: r.overview || f.overview,
                              }
                            })
                            setIdentifyResults([])
                            if (backendOnline) {
                              const detailReqId = ++identifyReqRef.current
                              void api.identifyMediaDetail({
                                provider: r.provider,
                                doubanId: r.doubanId,
                                tmdbId: r.tmdbId,
                                bangumiId: r.bangumiId,
                                mediaType: r.mediaType,
                                title: r.title,
                                year: r.year,
                              }).then(detailRes => {
                                if (identifyReqRef.current !== detailReqId) return
                                const d = detailRes?.result
                                if (!d) return
                                setForm(f => {
                                  if (f.title !== (r.title || f.title)) return f
                                  return {
                                    ...f,
                                    doubanId: d.doubanId || f.doubanId,
                                    tmdbId: d.tmdbId ? String(d.tmdbId) : f.tmdbId,
                                    bgmId: d.bangumiId ? String(d.bangumiId) : f.bgmId,
                                    totalEpisode: d.episodesCount && d.episodesCount > 0 ? String(d.episodesCount) : f.totalEpisode,
                                    seasonNum: d.seasonNum && d.seasonNum > 0 ? String(d.seasonNum) : f.seasonNum,
                                    aliasesText: d.aliases && d.aliases.length > 0 ? d.aliases.join(', ') : f.aliasesText,
                                    posterUrl: d.posterUrl || f.posterUrl,
                                    backdropUrl: d.backdropUrl || f.backdropUrl,
                                    voteAverage: d.rating || f.voteAverage,
                                    overview: d.overview || f.overview,
                                  }
                                })
                              }).catch(() => {})
                            }
                          }}
                          className="flex w-full items-center justify-between gap-3 px-4 py-2.5 text-left transition-colors hover:bg-card"
                        >
                          <div className="min-w-0 flex-1">
                            <div className="flex items-center gap-2">
                              <span className="truncate font-medium text-foreground">{r.title}</span>
                              <span className={cn(
                                'shrink-0 rounded px-1.5 py-0.5 text-[10.5px] font-medium',
                                r.provider === 'douban'
                                  ? 'bg-[hsl(var(--success-soft))] success-text'
                                  : 'bg-primary-soft primary-text',
                              )}>
                                {srcLabel}
                              </span>
                            </div>
                            {r.subtitle && <div className="mt-0.5 truncate text-[11px] text-muted-foreground">{r.subtitle}</div>}
                          </div>
                          <span className="shrink-0 text-muted-foreground num">{[r.year, r.rating].filter(Boolean).join(' · ') || srcLabel}</span>
                        </button>
                      )
                    })}
                  </div>
                )}

                {form.mediaType !== 'movie' ? (
                  <div className="grid grid-cols-1 gap-x-4 gap-y-5 sm:grid-cols-3">
                    <FormField label="类型" hint="媒体分类">
                      <KSelect
                        aria-label="类型"
                        className={FIELD_CLS}
                        value={form.mediaType}
                        onValueChange={handleMediaTypeChange}
                        options={[
                          { value: 'tv', label: '剧集' },
                          { value: 'anime', label: '番剧' },
                          { value: 'variety', label: '综艺' },
                          { value: 'movie', label: '电影' },
                        ]}
                      />
                    </FormField>
                    <FormField label="季数" hint="追更季号">
                      <KInput type="number" className={cn(FIELD_CLS, 'num')} value={form.seasonNum} onChange={e => setForm(f => ({ ...f, seasonNum: e.target.value }))} />
                    </FormField>
                    <FormField label="年份" hint="首播年份，可留空">
                      <KInput type="number" className={cn(FIELD_CLS, 'num')} value={form.year} onChange={e => setForm(f => ({ ...f, year: e.target.value }))} />
                    </FormField>
                    <FormField label="搜索词" hint="站点检索关键词">
                      <KInput className={FIELD_CLS} value={form.keyword} onChange={e => setForm(f => ({ ...f, keyword: e.target.value }))} placeholder="留空使用片名" />
                    </FormField>
                    <FormField
                      label="总集数"
                      hint="0 为自动同步总集数"
                      action={
                        <label className="inline-flex cursor-pointer items-center gap-1.5 text-[11.5px] text-muted-foreground hover:text-foreground">
                          <KCheckbox checked={form.manualTotalEpisode} onCheckedChange={v => setForm(f => ({ ...f, manualTotalEpisode: v }))} />
                          <span>锁定</span>
                        </label>
                      }
                    >
                      <KInput
                        type="number"
                        min={0}
                        className={cn(FIELD_CLS, 'num')}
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
                    </FormField>
                    <FormField label="开始集数" hint="从该集开始追踪">
                      <KInput type="number" min={1} className={cn(FIELD_CLS, 'num')} value={form.startEpisode} onChange={e => setForm(f => ({ ...f, startEpisode: e.target.value }))} />
                    </FormField>
                  </div>
                ) : (
                  <div className="grid grid-cols-1 gap-x-4 gap-y-5 sm:grid-cols-3">
                    <FormField label="类型" hint="媒体分类">
                      <KSelect
                        aria-label="类型"
                        className={FIELD_CLS}
                        value={form.mediaType}
                        onValueChange={handleMediaTypeChange}
                        options={[
                          { value: 'tv', label: '剧集' },
                          { value: 'anime', label: '番剧' },
                          { value: 'variety', label: '综艺' },
                          { value: 'movie', label: '电影' },
                        ]}
                      />
                    </FormField>
                    <FormField label="年份" hint="上映年份，可留空">
                      <KInput type="number" className={cn(FIELD_CLS, 'num')} value={form.year} onChange={e => setForm(f => ({ ...f, year: e.target.value }))} />
                    </FormField>
                    <FormField label="搜索词" hint="站点检索关键词">
                      <KInput className={FIELD_CLS} value={form.keyword} onChange={e => setForm(f => ({ ...f, keyword: e.target.value }))} placeholder="留空使用片名" />
                    </FormField>
                  </div>
                )}
              </>
            )}

            <div className="grid grid-cols-1 gap-x-4 gap-y-5 sm:grid-cols-3">
              <FormField label="质量" hint="订阅资源质量">
                <KSelect
                  aria-label="质量"
                  className={FIELD_CLS}
                  value={form.quality || '__all__'}
                  onValueChange={v => setForm(f => ({ ...f, quality: v === '__all__' ? '' : v }))}
                  options={QUALITY_OPTIONS.map(o => ({ value: o.value || '__all__', label: o.label }))}
                />
              </FormField>
              <FormField label="分辨率" hint="订阅资源分辨率">
                <KSelect
                  aria-label="分辨率"
                  className={FIELD_CLS}
                  value={form.resolution || '__all__'}
                  onValueChange={v => setForm(f => ({ ...f, resolution: v === '__all__' ? '' : v }))}
                  options={RESOLUTION_OPTIONS.map(o => ({ value: o.value || '__all__', label: o.label }))}
                />
              </FormField>
              <FormField label="特效" hint="HDR 与杜比视界等">
                <KSelect
                  aria-label="特效"
                  className={FIELD_CLS}
                  value={form.effect || '__all__'}
                  onValueChange={v => setForm(f => ({ ...f, effect: v === '__all__' ? '' : v }))}
                  options={EFFECT_OPTIONS.map(o => ({ value: o.value || '__all__', label: o.label }))}
                />
              </FormField>
            </div>

            <div className="grid grid-cols-1 gap-x-4 gap-y-5 sm:grid-cols-2">
              <FormField
                label="目标云盘"
                hint="仅面向网盘存储（不包含本地存储）"
                action={cloudStorages.length === 0 && onGoAddStorage ? (
                  <button type="button" onClick={onGoAddStorage} className="text-[12px] primary-text hover:underline">
                    去添加网盘
                  </button>
                ) : undefined}
              >
                <KSelect
                  aria-label="目标云盘"
                  className={FIELD_CLS}
                  value={hasPrimaryCloud ? form.primaryStorageId : '__none__'}
                  onValueChange={v => setForm(f => ({ ...f, primaryStorageId: v === '__none__' ? '' : v }))}
                  options={
                    cloudStorages.length > 0
                      ? cloudStorages.map(st => ({ value: st.id, label: st.name }))
                      : [{ value: '__none__', label: '暂无可用网盘，请先添加' }]
                  }
                />
              </FormField>
              <FormField label="保存路径" hint="点击直接展开目录树与智能预测路径">
                <KPathInput
                  aria-label="保存路径"
                  className={cn(FIELD_CLS, 'font-mono text-[13px]')}
                  value={form.primaryDstPath}
                  onChange={v => setForm(f => ({ ...f, primaryDstPath: v }))}
                  storageId={hasPrimaryCloud ? form.primaryStorageId : ''}
                  scene="subscription"
                  mediaContext={{
                    mediaType: isDefault ? defType : form.mediaType,
                    title: form.title,
                    year: form.year,
                    seasonNum: form.seasonNum,
                    tmdbId: form.tmdbId,
                    isDefault,
                  }}
                  extraHints={tasks
                    .filter(t => !form.primaryStorageId || t.srcStorage === form.primaryStorageId || t.dstStorage === form.primaryStorageId)
                    .flatMap(t => [t.srcPath, t.dstPath])
                    .filter(Boolean)}
                  placeholder="/剧集/片名 (2026)/Season 01"
                />
              </FormField>
              <FormField label="检查周期" hint="单位小时，0 为按播出日历自动追更">
                <KInput type="number" min={0} max={8760} className={cn(FIELD_CLS, 'num')} value={form.searchIntervalHours} onChange={e => setForm(f => ({ ...f, searchIntervalHours: e.target.value }))} placeholder="0" />
              </FormField>
              <FormField label="入库任务" hint="落盘后自动触发关联工作流">
                <KSelect
                  aria-label="入库任务"
                  className={FIELD_CLS}
                  value={form.linkedPipelineId || '__none__'}
                  onValueChange={v => setForm(f => ({ ...f, linkedPipelineId: v === '__none__' ? '' : v }))}
                  options={[{ value: '__none__', label: '不自动级联任务' }, ...tasks.map(t => ({ value: t.id, label: t.name }))]}
                />
              </FormField>
            </div>

            <div className="grid grid-cols-1 gap-x-8 gap-y-4 pt-1 sm:grid-cols-2">
              <FormToggle
                title="自动执行"
                desc="命中后自动转存、离线或秒传"
                checked={form.autoMode === 'auto'}
                onCheckedChange={v => setForm(f => ({ ...f, autoMode: v ? 'auto' : 'ask_first' }))}
              />
              <FormToggle
                title="允许洗版"
                desc="按优先级规则组自动升级画质"
                checked={form.allowUpgrade}
                onCheckedChange={v => setForm(f => ({ ...f, allowUpgrade: v }))}
              />
              {form.allowUpgrade && form.mediaType !== 'movie' && (
                <FormToggle
                  title="全集洗版"
                  desc="整包覆盖全部集数且优先级更高时触发"
                  checked={form.bestVersionFull}
                  onCheckedChange={v => setForm(f => ({ ...f, bestVersionFull: v }))}
                />
              )}
            </div>
          </div>
        )}

        {tab === 'filter' && (
          <div className="mt-6 space-y-6">
            <div className="grid grid-cols-1 gap-x-4 gap-y-5 sm:grid-cols-2">
              <FormField label="包含" hint="包含规则，支持正则表达式">
                <KInput className={cn(FIELD_CLS, 'font-mono text-[13px]')} value={form.includeRegex} onChange={e => setForm(f => ({ ...f, includeRegex: e.target.value }))} placeholder="例如：CNSUB|特效" />
              </FormField>
              <FormField label="排除" hint="排除规则，支持正则表达式">
                <KInput className={cn(FIELD_CLS, 'font-mono text-[13px]')} value={form.excludeRegex} onChange={e => setForm(f => ({ ...f, excludeRegex: e.target.value }))} placeholder="例如：预告|TC|CAM" />
              </FormField>
            </div>

            <FormField
              label="优先级规则组"
              hint="不选则沿用全局默认规则组"
              action={
                <button type="button" onClick={onOpenRuleGroups} className="text-[12px] primary-text hover:underline">
                  编辑规则组
                </button>
              }
            >
              <div className="flex flex-wrap gap-2 pt-0.5">
                {ruleGroups.length === 0 ? (
                  <span className="text-[12.5px] text-muted-foreground">暂无规则组</span>
                ) : (
                  ruleGroups.map(g => (
                    <ChipOption
                      key={g.id}
                      active={form.filterGroupIds.includes(g.id)}
                      label={g.name}
                      badge={g.isDefaultSub ? '默认' : g.isDefaultUpgrade ? '洗版' : undefined}
                      badgeTone={g.isDefaultUpgrade && !g.isDefaultSub ? 'success' : 'primary'}
                      onClick={() => toggleGroup(g.id)}
                    />
                  ))
                )}
              </div>
            </FormField>

            <FormField label="搜索站点" hint="不选则使用全部已启用源与频道">
              <div className="flex flex-wrap gap-2 pt-0.5">
                {providers.map(p => (
                  <ChipOption
                    key={p.descriptor.id}
                    active={form.sourceSites.includes(p.descriptor.id)}
                    label={p.descriptor.name}
                    badge={p.enabled === false ? '已停用' : undefined}
                    onClick={() => toggleSite(p.descriptor.id)}
                  />
                ))}
                {tgChannels.map(ch => {
                  const key = `tg:${ch.chatRef}`
                  return (
                    <ChipOption
                      key={key}
                      active={form.sourceSites.includes(key)}
                      label={`TG: ${ch.title || ch.chatRef}`}
                      onClick={() => toggleSite(key)}
                    />
                  )
                })}
                {providers.length === 0 && tgChannels.length === 0 && (
                  <span className="text-[12.5px] text-muted-foreground">默认使用所有已启用数据源</span>
                )}
              </div>
            </FormField>

            <div className="grid grid-cols-1 gap-x-4 gap-y-5 sm:grid-cols-2">
              <FormField label="最低清晰度" hint="规则组外兜底清晰度">
                <KSelect
                  aria-label="最低清晰度"
                  className={FIELD_CLS}
                  value={form.minQuality}
                  onValueChange={v => setForm(f => ({ ...f, minQuality: v }))}
                  options={[
                    { value: 'all', label: '不限' },
                    { value: '4k', label: '仅 4K' },
                    { value: '1080p', label: '1080P 及以上' },
                    { value: '720p', label: '720P 及以上' },
                  ]}
                />
              </FormField>
              <FormField label="最低做种数" hint="磁力离线最低做种数，0 不限">
                <KInput type="number" min={0} className={cn(FIELD_CLS, 'num')} value={form.minSeeds} onChange={e => setForm(f => ({ ...f, minSeeds: e.target.value }))} />
              </FormField>
              <FormField label="备选云盘" hint="主盘异常或双盘镜像时写入（仅网盘）">
                <KSelect
                  aria-label="备选云盘"
                  className={FIELD_CLS}
                  value={hasSecondaryCloud ? form.secondaryStorageId : '__none__'}
                  onValueChange={v => setForm(f => ({ ...f, secondaryStorageId: v === '__none__' ? '' : v }))}
                  options={[{ value: '__none__', label: '不配置备选云盘' }, ...cloudStorages.map(st => ({ value: st.id, label: st.name }))]}
                />
              </FormField>
              <FormField label="备选路径" hint="备选云盘目标目录">
                <KPathInput
                  aria-label="备选路径"
                  className={cn(FIELD_CLS, 'font-mono text-[13px]')}
                  value={form.secondaryDstPath}
                  onChange={v => setForm(f => ({ ...f, secondaryDstPath: v }))}
                  storageId={hasSecondaryCloud ? form.secondaryStorageId : ''}
                  scene="subscription"
                  mediaContext={{
                    mediaType: isDefault ? defType : form.mediaType,
                    title: form.title,
                    year: form.year,
                    seasonNum: form.seasonNum,
                    tmdbId: form.tmdbId,
                    isDefault,
                  }}
                  placeholder="/备份/..."
                />
              </FormField>
              <FormField
                label="路由策略"
                hint="多盘选择与镜像策略"
                className={!isDefault && epGroups.length > 0 ? undefined : 'sm:col-span-2'}
              >
                <KSelect
                  aria-label="路由策略"
                  className={FIELD_CLS}
                  value={form.routingPolicy}
                  onValueChange={v => setForm(f => ({ ...f, routingPolicy: v }))}
                  options={[
                    { value: 'prefer_primary', label: '主存储优先' },
                    { value: 'match_source_drive', label: '同源网盘路由' },
                    { value: 'mirror_both', label: '双盘镜像' },
                  ]}
                />
              </FormField>
              {!isDefault && epGroups.length > 0 && (
                <FormField label="指定剧集组" hint="按特定剧集组排序识别">
                  <KSelect
                    aria-label="TMDB 剧集组"
                    className={FIELD_CLS}
                    value={form.episodeGroup || '__default__'}
                    onValueChange={v => setForm(f => ({ ...f, episodeGroup: v === '__default__' ? '' : v }))}
                    options={[
                      { value: '__default__', label: '默认播出顺序' },
                      ...epGroups.map(g => ({ value: g.id, label: `${g.name}（${g.episodeCount} 集）` })),
                    ]}
                  />
                </FormField>
              )}
            </div>

            {!isDefault && (
              <div className="grid grid-cols-1 gap-x-4 gap-y-5 sm:grid-cols-2">
                <FormField label="豆瓣 ID" hint="免密钥元数据编号">
                  <KInput aria-label="豆瓣 ID" className={cn(FIELD_CLS, 'num')} placeholder="可选" value={form.doubanId} onChange={e => setForm(f => ({ ...f, doubanId: e.target.value }))} />
                </FormField>
                <FormField label="TMDB ID" hint="刮削与日历编号">
                  <KInput type="number" aria-label="TMDB ID" className={cn(FIELD_CLS, 'num')} value={form.tmdbId} onChange={e => setForm(f => ({ ...f, tmdbId: e.target.value }))} />
                </FormField>
                <FormField label="Bangumi ID" hint="番剧编号">
                  <KInput type="number" aria-label="Bangumi ID" className={cn(FIELD_CLS, 'num')} placeholder="可选" value={form.bgmId} onChange={e => setForm(f => ({ ...f, bgmId: e.target.value }))} />
                </FormField>
                <FormField label="别名" hint="多个别名用逗号分隔">
                  <KInput className={FIELD_CLS} value={form.aliasesText} onChange={e => setForm(f => ({ ...f, aliasesText: e.target.value }))} placeholder="英文名, 简称" />
                </FormField>
              </div>
            )}

            <FormField label="自定义识别词" hint="每行一条：屏蔽词、原词 => 替换词，或 正则 <> 集数偏移">
              <textarea
                value={form.customWords}
                onChange={e => setForm(f => ({ ...f, customWords: e.target.value }))}
                rows={4}
                placeholder={'混乱字幕组\n2nd Season => S02\nS02 <> EP-12'}
                className="w-full rounded-xl border border-input bg-card p-3 font-mono text-[12.5px] leading-relaxed text-foreground placeholder:text-muted-foreground/70 transition-[border-color,box-shadow] duration-150 hover:border-foreground/20 focus:border-primary focus:outline-none focus-visible:ring-2 focus-visible:ring-ring/25"
              />
            </FormField>

            <div className="grid grid-cols-1 gap-x-8 gap-y-4 pt-1 sm:grid-cols-2">
              <FormToggle
                title="仅中文字幕"
                desc="优先匹配中字或国粤语资源"
                checked={form.zhOnly}
                onCheckedChange={v => setForm(f => ({ ...f, zhOnly: v }))}
              />
              {!isDefault && !form.id && (
                <FormToggle
                  title="同步播出日历"
                  desc="保存后立即拉取分集排期"
                  checked={form.syncSchedule}
                  onCheckedChange={v => setForm(f => ({ ...f, syncSchedule: v }))}
                />
              )}
            </div>
          </div>
        )}
      </div>
    </KDialog>
  )
}
