import React, { useEffect, useRef, useState } from 'react'
import { toast } from 'sonner'
import { IconSliders, IconSearch, IconRefresh, IconPlus, IconTrash } from '@/components/icons/AppIcons'
import { ConfirmModal, KButton, KCheckbox, KDialog, KInput, KPathInput, KSelect, KTabs, KTextarea } from '@/components/kit/KitPrimitives'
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
  BUILTIN_MEDIA_TYPES,
  EFFECT_OPTIONS,
  MEDIA_TYPE_LABEL,
  QUALITY_OPTIONS,
  RESOLUTION_OPTIONS,
  applyDefaultConfigToForm,
  getCloudStorages,
  getMediaTypeLabel,
  getMediaTypeOptions,
  isBuiltinMediaType,
  isSingleVideoMediaType,
  makeCustomMediaTypeKey,
  makeEmptySubForm,
  type SubFormState,
} from './constants'
import {
  DOT_DOT_SEG_RE,
  FIELD_CLS,
  MAX_CUSTOM_MEDIA_TYPES,
  extractCustomTypes,
  formToDefaultConfig,
  mergeTemplateForType,
  withFallbackOption,
  type CustomMediaTypeEntry,
} from './subEditHelpers'
import { ChipOption, FormField, FormToggle } from './SubEditPrimitives'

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
  saving,
  onSave,
  onOpenRuleGroups,
  defaultStorageId,
  defaultConfigs,
  defaultConfigsLoaded = false,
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
  saving: boolean
  onSave: () => Promise<void>
  onOpenRuleGroups: () => void
  defaultStorageId: string
  defaultConfigs: Record<string, DefaultSubscribeConfig>
  defaultConfigsLoaded?: boolean
  onSaveDefaults?: (cfgs: Record<string, DefaultSubscribeConfig>) => Promise<void>
  onGoAddStorage?: () => void
}) {
  const cloudStorages = getCloudStorages(storages)
  const hasPrimaryCloud = cloudStorages.some(st => st.id === form.primaryStorageId)
  const hasSecondaryCloud = cloudStorages.some(st => st.id === form.secondaryStorageId && st.id !== form.primaryStorageId)
  const [tab, setTab] = useState<'basic' | 'filter'>('basic')
  const [identifyBusy, setIdentifyBusy] = useState(false)
  const [identifyResults, setIdentifyResults] = useState<MediaIdentifyResult[]>([])
  const [epGroups, setEpGroups] = useState<TMDBEpisodeGroupItem[]>([])
  const [defType, setDefType] = useState<string>('tv')
  const [customTypes, setCustomTypes] = useState<CustomMediaTypeEntry[]>([])
  const [addingCustomType, setAddingCustomType] = useState(false)
  const [newCustomLabel, setNewCustomLabel] = useState('')
  const [pendingDelCustomKey, setPendingDelCustomKey] = useState<string | null>(null)
  const [savingDef, setSavingDef] = useState(false)
  const saveSubBusyRef = useRef(false)
  const saveDefBusyRef = useRef(false)
  const [siteQuery, setSiteQuery] = useState('')
  const identifyReqRef = useRef(0)
  const sessionKeyRef = useRef(0)
  const formRef = useRef(form)
  formRef.current = form
  const defaultInitKeyRef = useRef('')
  const defaultLoadedInitRef = useRef(false)
  const defDraftsRef = useRef<Partial<Record<string, SubFormState>>>({})
  const deletedCustomKeysRef = useRef<Set<string>>(new Set())
  const prevTemplateRef = useRef<SubFormState | null>(null)

  const resolveTypeLabel = (mt: string): string => {
    if (MEDIA_TYPE_LABEL[mt]) return MEDIA_TYPE_LABEL[mt]
    const hit = customTypes.find(x => x.key === mt)
    if (hit?.label) return hit.label
    return getMediaTypeLabel(mt, defaultConfigs)
  }

  const buildDefaultForm = (mt: string): SubFormState => {
    const existingCfg = defaultConfigs[mt]
    const customLabel = customTypes.find(x => x.key === mt)?.label
    const mergedCfg = existingCfg || customLabel ? { ...existingCfg, ...(customLabel ? { label: customLabel } : {}) } : undefined
    return applyDefaultConfigToForm(makeEmptySubForm(defaultStorageId), mergedCfg, mt)
  }

  useEffect(() => {
    sessionKeyRef.current += 1
  }, [open, mode, form.id])

  useEffect(() => {
    if (!open) {
      identifyReqRef.current += 1
      defaultInitKeyRef.current = ''
      defaultLoadedInitRef.current = false
      defDraftsRef.current = {}
      deletedCustomKeysRef.current = new Set()
      prevTemplateRef.current = null
      setIdentifyBusy(false)
      setAddingCustomType(false)
      setNewCustomLabel('')
      return
    }
    setTab('basic')
    setSiteQuery('')
    setIdentifyResults([])
    if (mode === 'default') {
      defDraftsRef.current = {}
      deletedCustomKeysRef.current = new Set()
      defaultInitKeyRef.current = 'default:tv'
      defaultLoadedInitRef.current = defaultConfigsLoaded
      setCustomTypes(extractCustomTypes(defaultConfigs))
      setAddingCustomType(false)
      setNewCustomLabel('')
      setDefType('tv')
      setForm(applyDefaultConfigToForm(makeEmptySubForm(defaultStorageId), defaultConfigs['tv'], 'tv'))
    } else if (!form.id) {
      const mt = form.mediaType || 'tv'
      prevTemplateRef.current = applyDefaultConfigToForm(makeEmptySubForm(defaultStorageId), defaultConfigs[mt], mt)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, mode])

  useEffect(() => {
    if (!open || mode !== 'default' || !defaultConfigsLoaded || defaultLoadedInitRef.current) return
    defaultLoadedInitRef.current = true
    setCustomTypes(extractCustomTypes(defaultConfigs))
    if (Object.keys(defDraftsRef.current).length === 0) {
      setForm(applyDefaultConfigToForm(makeEmptySubForm(defaultStorageId), defaultConfigs[defType], defType))
    }
  }, [open, mode, defaultConfigsLoaded, defaultConfigs, defaultStorageId, defType, setForm])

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
    for (const k of Object.keys(defDraftsRef.current)) {
      const draft = defDraftsRef.current[k]
      if (!draft) continue
      const filtered = draft.filterGroupIds.filter(id => validIds.has(id))
      if (filtered.length !== draft.filterGroupIds.length) {
        defDraftsRef.current[k] = { ...draft, filterGroupIds: filtered }
      }
    }
    setForm(f => {
      const filtered = f.filterGroupIds.filter(id => validIds.has(id))
      return filtered.length === f.filterGroupIds.length ? f : { ...f, filterGroupIds: filtered }
    })
  }, [open, mode, ruleGroups, setForm])

  useEffect(() => {
    const tid = Number(form.tmdbId)
    if (!open || mode !== 'subscription' || !tid || tid <= 0) {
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
  }, [open, mode, form.tmdbId])

  const handleIdentify = async () => {
    if (!form.title.trim()) {
      toast.error('请先输入剧名或片名再识别')
      return
    }
    const reqId = ++identifyReqRef.current
    setIdentifyBusy(true)
    try {
      const res = await api.identifyMedia({
        source: 'all',
        mediaType: isSingleVideoMediaType(form.mediaType) ? 'movie' : 'tv',
        query: form.title.trim(),
        year: form.year.trim(),
      })
      if (identifyReqRef.current !== reqId) return
      if (res?.missingKey) {
        toast.warning('尚未配置 TMDB API 密钥，请先在「插件 → TMDB」配置')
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

  const switchDefType = (nextType: string) => {
    if (nextType === defType) return
    const baseline = buildDefaultForm(defType)
    if (JSON.stringify(form) !== JSON.stringify(baseline)) {
      defDraftsRef.current[defType] = form
    } else {
      delete defDraftsRef.current[defType]
    }
    setDefType(nextType)
  }

  const handleAddCustomType = () => {
    const label = newCustomLabel.trim()
    if (!label) {
      toast.error('请输入自定义分类名称')
      return
    }
    if ([...label].length > 24) {
      toast.error('分类名称不能超过 24 个字符')
      return
    }
    if (customTypes.length >= MAX_CUSTOM_MEDIA_TYPES) {
      toast.error(`自定义分类最多支持 ${MAX_CUSTOM_MEDIA_TYPES} 个`)
      return
    }
    const existingLabels = new Set([
      ...BUILTIN_MEDIA_TYPES.map(k => MEDIA_TYPE_LABEL[k]),
      ...customTypes.map(x => x.label.trim()),
    ])
    if (existingLabels.has(label)) {
      toast.error(`已存在同名分类「${label}」`)
      return
    }
    const key = makeCustomMediaTypeKey([
      ...BUILTIN_MEDIA_TYPES,
      ...Object.keys(defaultConfigs || {}),
      ...customTypes.map(x => x.key),
    ])
    defDraftsRef.current[defType] = form
    const safeDirLabel = label.replace(/[/\\]+/g, ' ').replace(/\.\./g, '').trim() || '自定义'
    const initForm = applyDefaultConfigToForm(
      makeEmptySubForm(defaultStorageId),
      { label, primaryDstPath: `/${safeDirLabel}` },
      key,
    )
    defDraftsRef.current[key] = initForm
    setCustomTypes(prev => [...prev, { key, label }])
    setNewCustomLabel('')
    setAddingCustomType(false)
    setTab('basic')
    setDefType(key)
  }

  const handleDeleteCustomType = (key: string) => {
    setPendingDelCustomKey(key)
  }

  const confirmDeleteCustomType = () => {
    if (!pendingDelCustomKey) return
    const key = pendingDelCustomKey
    deletedCustomKeysRef.current.add(key)
    setCustomTypes(prev => prev.filter(x => x.key !== key))
    delete defDraftsRef.current[key]
    if (defType === key) {
      defaultInitKeyRef.current = ''
      setDefType('tv')
    }
    setPendingDelCustomKey(null)
  }

  const focusDefaultError = (
    mt: string,
    targetTab: 'basic' | 'filter',
    message: string,
  ) => {
    defDraftsRef.current[defType] = form
    if (mt !== defType) setDefType(mt)
    setTab(targetTab)
    toast.error(message)
  }

  const handleConfirmDefault = async () => {
    const allKeys: string[] = [...BUILTIN_MEDIA_TYPES, ...customTypes.map(x => x.key)]
    const allForms: Record<string, SubFormState> = {}
    for (const mt of allKeys) {
      allForms[mt] = mt === defType ? form : (defDraftsRef.current[mt] ?? buildDefaultForm(mt))
    }

    const seenLabels = new Map<string, string>()
    for (const b of BUILTIN_MEDIA_TYPES) {
      seenLabels.set(resolveTypeLabel(b).trim().toLowerCase(), b)
    }
    for (const mt of allKeys) {
      const cur = allForms[mt]
      const label = resolveTypeLabel(mt)
      if (!isBuiltinMediaType(mt)) {
        const customLabel = (customTypes.find(x => x.key === mt)?.label || '').trim()
        if (!customLabel) {
          focusDefaultError(mt, 'basic', '自定义分类名称不能为空')
          return
        }
        if ([...customLabel].length > 24) {
          focusDefaultError(mt, 'basic', `自定义分类「${customLabel}」名称不能超过 24 个字符`)
          return
        }
        const normLabel = customLabel.toLowerCase()
        if (seenLabels.has(normLabel)) {
          focusDefaultError(mt, 'basic', `分类名称「${customLabel}」与现有分类重复`)
          return
        }
        seenLabels.set(normLabel, mt)
      }
      const inc = cur.includeRegex.trim()
      const exc = cur.excludeRegex.trim()
      if (inc) {
        try {
          new RegExp(inc)
        } catch {
          focusDefaultError(mt, 'filter', `${label}的包含正则表达式语法有误`)
          return
        }
      }
      if (exc) {
        try {
          new RegExp(exc)
        } catch {
          focusDefaultError(mt, 'filter', `${label}的排除正则表达式语法有误`)
          return
        }
      }
      const interval = Number(cur.searchIntervalHours)
      if (!Number.isFinite(interval) || interval < 0 || interval > 8760) {
        focusDefaultError(mt, 'basic', `${label}的检查周期须为 0–8760 小时`)
        return
      }
      if (DOT_DOT_SEG_RE.test(cur.primaryDstPath.trim())) {
        focusDefaultError(mt, 'basic', `${label}的保存路径不能包含 ..`)
        return
      }
      if (DOT_DOT_SEG_RE.test(cur.secondaryDstPath.trim())) {
        focusDefaultError(mt, 'filter', `${label}的保存路径不能包含 ..`)
        return
      }
    }

    if (!defaultConfigsLoaded) {
      toast.warning('默认规则尚未加载完成，请稍后再保存')
      return
    }
    const payload: Record<string, DefaultSubscribeConfig> = {}
    // Preserve unmanaged keys from backend defaultConfigs unless explicitly deleted by the user.
    for (const [k, v] of Object.entries(defaultConfigs || {})) {
      if (!deletedCustomKeysRef.current.has(k) && v) {
        payload[k] = v
      }
    }
    for (const mt of allKeys) {
      payload[mt] = formToDefaultConfig(mt, allForms[mt], cloudStorages, customTypes)
    }

    if (saveDefBusyRef.current) return
    saveDefBusyRef.current = true
    setSavingDef(true)
    try {
      await onSaveDefaults?.(payload)
      defDraftsRef.current = {}
      deletedCustomKeysRef.current = new Set()
      onOpenChange(false)
    } catch {
      /* toasted in parent */
    } finally {
      saveDefBusyRef.current = false
      setSavingDef(false)
    }
  }

  const isDefault = mode === 'default'
  const dialogSubtitle = isDefault
    ? '新建对应类型订阅时自动应用以下配置，支持新增自定义分类'
    : form.id && form.title
      ? `${form.title}${!isSingleVideoMediaType(form.mediaType) && form.seasonNum ? ` S${String(form.seasonNum).padStart(2, '0')}` : ''}`
      : undefined
  const activeCustomEntry = isDefault && !isBuiltinMediaType(defType)
    ? customTypes.find(x => x.key === defType)
    : undefined
  const subTypeOptions = withFallbackOption(getMediaTypeOptions(defaultConfigs), form.mediaType)

  const handleMediaTypeChange = (v: string) => {
    if (mode === 'subscription' && !form.id) {
      setForm(f => mergeTemplateForType(f, v, prevTemplateRef.current, defaultConfigs, defaultStorageId))
    } else {
      setForm(f => ({ ...f, mediaType: v }))
    }
  }

  return (
    <>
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
          <span />
          <div className="flex items-center gap-2.5">
            <KButton variant="outline" className="h-9 rounded-xl px-4" disabled={saving || savingDef} onClick={() => onOpenChange(false)}>取消</KButton>
            {isDefault ? (
              <KButton variant="primary" className="h-9 rounded-xl px-5" disabled={savingDef || !defaultConfigsLoaded} onClick={() => void handleConfirmDefault()}>
                {savingDef ? '保存中...' : !defaultConfigsLoaded ? '加载中...' : '保存全部规则'}
              </KButton>
            ) : (
              <KButton variant="primary" className="h-9 rounded-xl px-5" disabled={saving} onClick={() => { if (!saveSubBusyRef.current) { saveSubBusyRef.current = true; void onSave().finally(() => { saveSubBusyRef.current = false }) } }}>
                {saving ? '保存中...' : '保存订阅'}
              </KButton>
            )}
          </div>
        </>
      }
    >
      <div className="min-h-0 flex-1 overflow-y-auto px-6 py-5 [scrollbar-gutter:stable]">
        {isDefault && (
          <div className="mb-5 space-y-2.5">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex flex-wrap items-center gap-1.5" role="tablist" aria-label="默认模板类型">
                {[
                  ...BUILTIN_MEDIA_TYPES.map(mt => ({ key: mt, label: MEDIA_TYPE_LABEL[mt] })),
                  ...customTypes.map(ct => ({ key: ct.key, label: ct.label || ct.key })),
                ].map(item => {
                  const active = defType === item.key
                  return (
                    <button
                      key={item.key}
                      type="button"
                      role="tab"
                      aria-selected={active}
                      onClick={() => switchDefType(item.key)}
                      className={cn(
                        'pressable rounded-lg border px-2.5 py-1.5 text-[12.5px] font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/45',
                        active
                          ? 'border-primary/65 bg-primary-soft primary-text'
                          : 'border-border bg-card text-foreground/80 hover:border-foreground/20 hover:bg-subtle',
                      )}
                    >
                      {item.label}
                    </button>
                  )
                })}
              </div>
              {!addingCustomType && (
                <KButton
                  variant="outline"
                  size="sm"
                  className="h-8 shrink-0 rounded-lg px-2.5 text-[12px]"
                  onClick={() => setAddingCustomType(true)}
                >
                  <IconPlus className="h-3.5 w-3.5" /> 新增分类
                </KButton>
              )}
            </div>
            {addingCustomType && (
              <form
                className="flex flex-wrap items-center gap-2 rounded-xl border border-border bg-subtle/40 p-2.5"
                onSubmit={e => {
                  e.preventDefault()
                  handleAddCustomType()
                }}
              >
                <KInput
                  aria-label="新分类名称"
                  className="h-9 min-w-[160px] flex-1 rounded-lg"
                  value={newCustomLabel}
                  onChange={e => setNewCustomLabel(e.target.value)}
                  placeholder="输入分类名称（如：纪录片 / 短剧）"
                  maxLength={24}
                  autoFocus
                />
                <KButton type="submit" variant="primary" size="sm" className="h-9 rounded-lg px-3.5">
                  添加
                </KButton>
                <KButton
                  type="button"
                  variant="ghost"
                  size="sm"
                  className="h-9 rounded-lg px-3"
                  onClick={() => {
                    setAddingCustomType(false)
                    setNewCustomLabel('')
                  }}
                >
                  取消
                </KButton>
              </form>
            )}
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
            {activeCustomEntry && (
              <div className="flex flex-wrap items-end gap-3 rounded-xl border border-border/80 bg-subtle/35 p-3.5">
                <FormField label="分类名称" className="min-w-[180px] flex-1">
                  <KInput
                    aria-label="分类名称"
                    className={FIELD_CLS}
                    value={activeCustomEntry.label}
                    maxLength={24}
                    onChange={e => {
                      const val = e.target.value
                      setCustomTypes(prev => prev.map(x => (x.key === activeCustomEntry.key ? { ...x, label: val } : x)))
                    }}
                    placeholder="例如：纪录片 / 短剧"
                  />
                </FormField>
                <KButton
                  variant="dangerSoft"
                  size="sm"
                  className="h-10 shrink-0 rounded-xl px-3.5"
                  onClick={() => handleDeleteCustomType(activeCustomEntry.key)}
                >
                  <IconTrash className="h-3.5 w-3.5" /> 删除分类
                </KButton>
              </div>
            )}

            {!isDefault && (
              <>
                <FormField label="片名">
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
                            const curForm = formRef.current
                            const curSession = sessionKeyRef.current
                            const baseSnap: Partial<Record<'doubanId' | 'tmdbId' | 'bgmId' | 'totalEpisode' | 'seasonNum' | 'aliasesText' | 'posterUrl' | 'backdropUrl' | 'voteAverage' | 'overview', string>> = {
                              doubanId: r.doubanId || curForm.doubanId,
                              tmdbId: r.tmdbId ? String(r.tmdbId) : curForm.tmdbId,
                              bgmId: r.bangumiId ? String(r.bangumiId) : curForm.bgmId,
                              totalEpisode: r.episodesCount && r.episodesCount > 0 ? String(r.episodesCount) : curForm.totalEpisode,
                              seasonNum: r.seasonNum && r.seasonNum > 0 ? String(r.seasonNum) : curForm.seasonNum,
                              aliasesText: r.aliases && r.aliases.length > 0 ? r.aliases.join(', ') : curForm.aliasesText,
                              posterUrl: r.posterUrl || curForm.posterUrl,
                              backdropUrl: r.backdropUrl || curForm.backdropUrl,
                              voteAverage: r.rating || curForm.voteAverage,
                              overview: r.overview || curForm.overview,
                            }
                            setForm(f => {
                              const nextType = !f.id && (r.subType === 'movie' || r.subType === 'tv' || r.subType === 'anime' || r.subType === 'variety')
                                ? r.subType
                                : f.mediaType
                              const base = !f.id && nextType !== f.mediaType
                                ? mergeTemplateForType(f, nextType, prevTemplateRef.current, defaultConfigs, defaultStorageId)
                                : f
                              return {
                                ...base,
                                title: r.title || f.title,
                                mediaType: nextType,
                                year: r.year || f.year,
                                seasonNum: r.seasonNum && r.seasonNum > 0 ? String(r.seasonNum) : f.seasonNum,
                                totalEpisode: r.episodesCount && r.episodesCount > 0 ? String(r.episodesCount) : f.totalEpisode,
                                manualTotalEpisode: r.episodesCount && r.episodesCount > 0 ? false : f.manualTotalEpisode,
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
                            {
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
                                if (sessionKeyRef.current !== curSession || identifyReqRef.current !== detailReqId) return
                                const d = detailRes?.result
                                if (!d) return
                                setForm(f => {
                                  if (f.title !== (r.title || f.title)) return f
                                  // Field-level dirty check: never overwrite values edited by the user while detail request was in flight.
                                  return {
                                    ...f,
                                    doubanId: f.doubanId === baseSnap.doubanId && d.doubanId ? d.doubanId : f.doubanId,
                                    tmdbId: f.tmdbId === baseSnap.tmdbId && d.tmdbId ? String(d.tmdbId) : f.tmdbId,
                                    bgmId: f.bgmId === baseSnap.bgmId && d.bangumiId ? String(d.bangumiId) : f.bgmId,
                                    totalEpisode: f.totalEpisode === baseSnap.totalEpisode && d.episodesCount && d.episodesCount > 0 ? String(d.episodesCount) : f.totalEpisode,
                                    manualTotalEpisode: f.totalEpisode === baseSnap.totalEpisode && d.episodesCount && d.episodesCount > 0 ? false : f.manualTotalEpisode,
                                    seasonNum: f.seasonNum === baseSnap.seasonNum && d.seasonNum && d.seasonNum > 0 ? String(d.seasonNum) : f.seasonNum,
                                    aliasesText: f.aliasesText === baseSnap.aliasesText && d.aliases && d.aliases.length > 0 ? d.aliases.join(', ') : f.aliasesText,
                                    posterUrl: f.posterUrl === baseSnap.posterUrl && d.posterUrl ? d.posterUrl : f.posterUrl,
                                    backdropUrl: f.backdropUrl === baseSnap.backdropUrl && d.backdropUrl ? d.backdropUrl : f.backdropUrl,
                                    voteAverage: f.voteAverage === baseSnap.voteAverage && d.rating ? d.rating : f.voteAverage,
                                    overview: f.overview === baseSnap.overview && d.overview ? d.overview : f.overview,
                                  }
                                })
                              }).catch(err => {
                                console.warn('[SubEditDialog] identifyMediaDetail failed:', err)
                              })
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

                {!isSingleVideoMediaType(form.mediaType) ? (
                  <div className="grid grid-cols-1 gap-x-4 gap-y-5 sm:grid-cols-3">
                    <FormField label="类型">
                      <KSelect
                        aria-label="类型"
                        className={FIELD_CLS}
                        value={form.mediaType}
                        onValueChange={handleMediaTypeChange}
                        options={subTypeOptions}
                      />
                    </FormField>
                    <FormField label="季数">
                      <KInput type="number" className={cn(FIELD_CLS, 'num')} value={form.seasonNum} onChange={e => setForm(f => ({ ...f, seasonNum: e.target.value }))} />
                    </FormField>
                    <FormField label="年份">
                      <KInput type="number" className={cn(FIELD_CLS, 'num')} value={form.year} onChange={e => setForm(f => ({ ...f, year: e.target.value }))} placeholder="可选" />
                    </FormField>
                    <FormField label="搜索词">
                      <KInput className={FIELD_CLS} value={form.keyword} onChange={e => setForm(f => ({ ...f, keyword: e.target.value }))} placeholder="留空使用片名" />
                    </FormField>
                    <FormField
                      label="总集数 (0 为自动)"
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
                    <FormField label="开始集数">
                      <KInput type="number" min={1} className={cn(FIELD_CLS, 'num')} value={form.startEpisode} onChange={e => setForm(f => ({ ...f, startEpisode: e.target.value }))} />
                    </FormField>
                  </div>
                ) : (
                  <div className="grid grid-cols-1 gap-x-4 gap-y-5 sm:grid-cols-3">
                    <FormField label="类型">
                      <KSelect
                        aria-label="类型"
                        className={FIELD_CLS}
                        value={form.mediaType}
                        onValueChange={handleMediaTypeChange}
                        options={subTypeOptions}
                      />
                    </FormField>
                    <FormField label="年份">
                      <KInput type="number" className={cn(FIELD_CLS, 'num')} value={form.year} onChange={e => setForm(f => ({ ...f, year: e.target.value }))} placeholder="可选" />
                    </FormField>
                    <FormField label="搜索词">
                      <KInput className={FIELD_CLS} value={form.keyword} onChange={e => setForm(f => ({ ...f, keyword: e.target.value }))} placeholder="留空使用片名" />
                    </FormField>
                  </div>
                )}
              </>
            )}

            <div className="grid grid-cols-1 gap-x-4 gap-y-5 sm:grid-cols-3">
              <FormField label="质量">
                <KSelect
                  aria-label="质量"
                  className={FIELD_CLS}
                  value={form.quality || '__all__'}
                  onValueChange={v => setForm(f => ({ ...f, quality: v === '__all__' ? '' : v }))}
                  options={withFallbackOption(QUALITY_OPTIONS, form.quality)}
                />
              </FormField>
              <FormField label="分辨率">
                <KSelect
                  aria-label="分辨率"
                  className={FIELD_CLS}
                  value={form.resolution || '__all__'}
                  onValueChange={v => setForm(f => ({ ...f, resolution: v === '__all__' ? '' : v }))}
                  options={withFallbackOption(RESOLUTION_OPTIONS, form.resolution)}
                />
              </FormField>
              <FormField label="特效">
                <KSelect
                  aria-label="特效"
                  className={FIELD_CLS}
                  value={form.effect || '__all__'}
                  onValueChange={v => setForm(f => ({ ...f, effect: v === '__all__' ? '' : v }))}
                  options={withFallbackOption(EFFECT_OPTIONS, form.effect)}
                />
              </FormField>
            </div>

            <div className="grid grid-cols-1 gap-x-4 gap-y-5 sm:grid-cols-2">
              <FormField
                label="目标云盘"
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
                  onValueChange={v => {
                    const nextId = v === '__none__' ? '' : v
                    setForm(f => ({
                      ...f,
                      primaryStorageId: nextId,
                      secondaryStorageId: f.secondaryStorageId === nextId ? '' : f.secondaryStorageId,
                    }))
                  }}
                  options={
                    cloudStorages.length > 0
                      ? cloudStorages.map(st => ({ value: st.id, label: st.name }))
                      : [{ value: '__none__', label: '暂无可用网盘，请先添加' }]
                  }
                />
              </FormField>
              <FormField label="保存路径">
                <KPathInput
                  aria-label="保存路径"
                  className={cn(FIELD_CLS, 'font-mono text-[13px]')}
                  value={form.primaryDstPath}
                  onChange={v => setForm(f => ({ ...f, primaryDstPath: v }))}
                  storageId={hasPrimaryCloud ? form.primaryStorageId : ''}
                  scene="subscription"
                  mediaContext={{
                    mediaType: isDefault ? defType : form.mediaType,
                    mediaLabel: resolveTypeLabel(isDefault ? defType : form.mediaType),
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
              <FormField label="检查周期 (小时，0 为按播出日历)">
                <KInput type="number" min={0} max={8760} className={cn(FIELD_CLS, 'num')} value={form.searchIntervalHours} onChange={e => setForm(f => ({ ...f, searchIntervalHours: e.target.value }))} placeholder="0" />
              </FormField>
              <FormField label="入库任务">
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
              {form.allowUpgrade && !isSingleVideoMediaType(form.mediaType) && (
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
              <FormField label="包含规则 (支持正则)">
                <KInput className={cn(FIELD_CLS, 'font-mono text-[13px]')} value={form.includeRegex} onChange={e => setForm(f => ({ ...f, includeRegex: e.target.value }))} placeholder="例如：CNSUB|特效" />
              </FormField>
              <FormField label="排除规则 (支持正则)">
                <KInput className={cn(FIELD_CLS, 'font-mono text-[13px]')} value={form.excludeRegex} onChange={e => setForm(f => ({ ...f, excludeRegex: e.target.value }))} placeholder="例如：预告|TC|CAM" />
              </FormField>
            </div>

            <FormField
              label="优先级规则组"
              action={
                <button type="button" onClick={onOpenRuleGroups} className="inline-flex items-center gap-1 text-[12px] primary-text hover:underline">
                  <IconSliders className="h-3 w-3" /> 管理规则组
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

            <FormField label="搜索站点（不选则使用全部已启用来源）">
              <div className="space-y-2 pt-0.5">
                {providers.length + tgChannels.length > 8 && (
                  <KInput
                    className="h-9 rounded-xl text-[12.5px]"
                    value={siteQuery}
                    onChange={e => setSiteQuery(e.target.value)}
                    placeholder="筛选站点或 TG 频道..."
                  />
                )}
                <div className="flex max-h-[240px] flex-wrap gap-2 overflow-y-auto rounded-xl border border-border/60 bg-subtle/25 p-2.5">
                  {providers
                    .filter(p => !siteQuery.trim() || p.descriptor.name.toLowerCase().includes(siteQuery.trim().toLowerCase()))
                    .map(p => (
                      <ChipOption
                        key={p.descriptor.id}
                        active={form.sourceSites.includes(p.descriptor.id)}
                        label={p.descriptor.name}
                        badge={p.enabled === false ? '已停用' : undefined}
                        onClick={() => toggleSite(p.descriptor.id)}
                      />
                    ))}
                  {tgChannels
                    .filter(ch => !siteQuery.trim() || `${ch.title || ''} ${ch.chatRef}`.toLowerCase().includes(siteQuery.trim().toLowerCase()))
                    .map(ch => {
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
              </div>
            </FormField>

            <div className="grid grid-cols-1 gap-x-4 gap-y-5 sm:grid-cols-2">
              <FormField label="最低清晰度">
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
              <FormField label="最低做种数 (0 不限)">
                <KInput type="number" min={0} className={cn(FIELD_CLS, 'num')} value={form.minSeeds} onChange={e => setForm(f => ({ ...f, minSeeds: e.target.value }))} />
              </FormField>
              <FormField label="备选云盘">
                <KSelect
                  aria-label="备选云盘"
                  className={FIELD_CLS}
                  value={hasSecondaryCloud ? form.secondaryStorageId : '__none__'}
                  onValueChange={v => setForm(f => ({ ...f, secondaryStorageId: v === '__none__' ? '' : v }))}
                  options={[
                    { value: '__none__', label: '不配置备选云盘' },
                    ...cloudStorages
                      .filter(st => st.id !== form.primaryStorageId)
                      .map(st => ({ value: st.id, label: st.name })),
                  ]}
                />
              </FormField>
              <FormField label="备选路径">
                <KPathInput
                  aria-label="备选路径"
                  disabled={!hasSecondaryCloud}
                  className={cn(FIELD_CLS, 'font-mono text-[13px]')}
                  value={form.secondaryDstPath}
                  onChange={v => setForm(f => ({ ...f, secondaryDstPath: v }))}
                  storageId={hasSecondaryCloud ? form.secondaryStorageId : ''}
                  extraHints={form.secondaryDstPath ? [form.secondaryDstPath] : undefined}
                  scene="subscription"
                  mediaContext={{
                    mediaType: isDefault ? defType : form.mediaType,
                    mediaLabel: resolveTypeLabel(isDefault ? defType : form.mediaType),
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
                <FormField label="指定剧集组">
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
                <FormField label="豆瓣 ID">
                  <KInput aria-label="豆瓣 ID" className={cn(FIELD_CLS, 'num')} placeholder="可选" value={form.doubanId} onChange={e => setForm(f => ({ ...f, doubanId: e.target.value }))} />
                </FormField>
                <FormField label="TMDB ID">
                  <KInput type="number" aria-label="TMDB ID" className={cn(FIELD_CLS, 'num')} value={form.tmdbId} onChange={e => setForm(f => ({ ...f, tmdbId: e.target.value }))} />
                </FormField>
                <FormField label="Bangumi ID">
                  <KInput type="number" aria-label="Bangumi ID" className={cn(FIELD_CLS, 'num')} placeholder="可选" value={form.bgmId} onChange={e => setForm(f => ({ ...f, bgmId: e.target.value }))} />
                </FormField>
                <FormField label="别名 (逗号分隔)">
                  <KInput className={FIELD_CLS} value={form.aliasesText} onChange={e => setForm(f => ({ ...f, aliasesText: e.target.value }))} placeholder="英文名, 简称" />
                </FormField>
              </div>
            )}

            <FormField label="自定义识别词" hint="每行一条：屏蔽词、原词 => 替换词，或 正则 <> 集数偏移">
              <KTextarea
                value={form.customWords}
                onChange={e => setForm(f => ({ ...f, customWords: e.target.value }))}
                rows={4}
                placeholder={'混乱字幕组\n2nd Season => S02\nS02 <> EP-12'}
                className="font-mono text-[12.5px] leading-relaxed"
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

    <ConfirmModal
      open={Boolean(pendingDelCustomKey)}
      title="删除自定义分类"
      desc={`确定删除分类「${pendingDelCustomKey ? resolveTypeLabel(pendingDelCustomKey) : ''}」吗？保存全部规则后生效。`}
      confirmText="确认删除"
      danger
      onCancel={() => setPendingDelCustomKey(null)}
      onConfirm={confirmDeleteCustomType}
    />
    </>
  )
}
