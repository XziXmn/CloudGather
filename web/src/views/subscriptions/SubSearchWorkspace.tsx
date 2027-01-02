import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { toast } from 'sonner'
import {
  IconArrowLeft,
  IconLayoutGrid,
  IconList,
  IconRefresh,
  IconWarning,
} from '@/components/icons/AppIcons'
import { KButton, KTabs } from '@/components/kit/KitPrimitives'
import { CloudPostProgressDialog, type ActiveCloudPostJob } from '@/components/CloudPostProgressDialog'
import {
  api,
  type DefaultSubscribeConfig,
  type MediaIdentifyResult,
  type SubscriptionCandidateItem,
  type SubscriptionItem,
} from '@/lib/api'
import { useApp, type StorageConn } from '@/data/store'
import { cn } from '@/lib/utils'
import {
  DEFAULT_DST_PATH_BY_TYPE,
  ORIGIN_LABEL,
  applyDefaultConfigToForm,
  getCandidateSharer,
  makeEmptySubForm,
  parseLockedPointsMeta,
  type SubFormState,
} from './constants'
import { SubMetaSearchPanel, resolveSubType } from './SubMetaSearchPanel'
import {
  SubResourceSearchPanel,
  type ProviderProgressItem,
  type ResourceKindFilter,
  type ResourceQualityFilter,
  type ResourceSort,
  type ResourceView,
} from './SubResourceSearchPanel'

export type SearchMode = 'meta' | 'resource'

function candidateKey(c: SubscriptionCandidateItem): string {
  return c.fingerprint || `${c.origin}:${c.kind}:${c.url}:${c.passCode || ''}:${c.title || ''}`
}

export function SubSearchWorkspace({
  query,
  mode,
  triggerSeq,
  existingSubs,
  cloudStorages,
  defaultStorageId,
  defaultConfigs,
  onBack,
  onSearchResourcesForTitle,
  onQuickSubscribed,
  onOpenConfigure,
  onOpenExisting,
  onGoAddStorage,
}: {
  query: string
  mode: SearchMode
  triggerSeq: number
  existingSubs: SubscriptionItem[]
  cloudStorages: StorageConn[]
  defaultStorageId: string
  defaultConfigs: Record<string, DefaultSubscribeConfig>
  onBack: () => void
  onSearchResourcesForTitle: (title: string) => void
  onQuickSubscribed: (sub: SubscriptionItem) => Promise<void> | void
  onOpenConfigure: (form: SubFormState) => void
  onOpenExisting: (sub: SubscriptionItem) => void
  onGoAddStorage?: () => void
}) {
  const { storageCapabilities } = useApp()
  // Metadata state
  const [mediaFilter, setMediaFilter] = useState<'all' | 'tv' | 'movie'>('all')
  const [source, setSource] = useState<'all' | 'douban' | 'tmdb' | 'bangumi'>('all')
  const [metaSearching, setMetaSearching] = useState(false)
  const [metaSearched, setMetaSearched] = useState(false)
  const [metaElapsedMs, setMetaElapsedMs] = useState(0)
  const [metaResults, setMetaResults] = useState<MediaIdentifyResult[]>([])
  const [metaError, setMetaError] = useState('')
  const [metaActiveKw, setMetaActiveKw] = useState('')
  const [busyKey, setBusyKey] = useState<string | null>(null)
  const [failedImgs, setFailedImgs] = useState<Set<string>>(new Set())
  const metaSeqRef = useRef(0)

  // Resource streaming state
  const [resSearching, setResSearching] = useState(false)
  const [resSearched, setResSearched] = useState(false)
  const [resElapsedMs, setResElapsedMs] = useState(0)
  const [resFilteredOut, setResFilteredOut] = useState(0)
  const [resDoneCount, setResDoneCount] = useState(0)
  const [resTotalProviders, setResTotalProviders] = useState(0)
  const [resProviders, setResProviders] = useState<ProviderProgressItem[]>([])
  const [resCandidates, setResCandidates] = useState<SubscriptionCandidateItem[]>([])
  const [resError, setResError] = useState('')
  const [resActiveKw, setResActiveKw] = useState('')
  const [kindFilter, setKindFilter] = useState<ResourceKindFilter>('all')
  const [qualityFilter, setQualityFilter] = useState<ResourceQualityFilter>('all')
  const [originFilter, setOriginFilter] = useState('all')
  const [sharerFilter, setSharerFilter] = useState('')
  const [zhOnlyFilter, setZhOnlyFilter] = useState(false)
  const [sortOrder, setSortOrder] = useState<ResourceSort>('default')
  const [viewMode, setViewMode] = useState<ResourceView>('card')
  const [targetStorageId, setTargetStorageId] = useState(defaultStorageId)
  const [targetDstPath, setTargetDstPath] = useState('/分享')
  const [activePostJob, setActivePostJob] = useState<ActiveCloudPostJob | null>(null)
  const [postDialogOpen, setPostDialogOpen] = useState(false)
  const [actingResKey, setActingResKey] = useState<string | null>(null)
  const [doneResKeys, setDoneResKeys] = useState<Set<string>>(new Set())
  const resAbortRef = useRef<AbortController | null>(null)
  const resSeqRef = useRef(0)
  const mountedRef = useRef(true)
  const actionBusyRef = useRef(false)
  const resActionBusyRef = useRef(false)
  const lastHandledTriggerRef = useRef('')

  const hasCloudStorage = cloudStorages.length > 0

  useEffect(() => {
    if (!cloudStorages.some(s => s.id === targetStorageId)) {
      setTargetStorageId(defaultStorageId || cloudStorages[0]?.id || '')
    }
  }, [cloudStorages, defaultStorageId, targetStorageId])

  useEffect(() => {
    if (!metaSearching) return
    const startedAt = performance.now()
    setMetaElapsedMs(0)
    const timer = window.setInterval(() => {
      setMetaElapsedMs(Math.round(performance.now() - startedAt))
    }, 100)
    return () => window.clearInterval(timer)
  }, [metaSearching])

  useEffect(() => {
    if (!resSearching) return
    const startedAt = performance.now()
    setResElapsedMs(0)
    const timer = window.setInterval(() => {
      setResElapsedMs(Math.round(performance.now() - startedAt))
    }, 100)
    return () => window.clearInterval(timer)
  }, [resSearching])

  const abortResourceSearch = useCallback(() => {
    if (resAbortRef.current) {
      resAbortRef.current.abort()
      resAbortRef.current = null
    }
  }, [])

  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
      metaSeqRef.current++
      resSeqRef.current++
      abortResourceSearch()
    }
  }, [abortResourceSearch])

  const itemKey = (it: MediaIdentifyResult, idx: number) =>
    `${it.provider}:${it.doubanId || it.tmdbId || it.bangumiId || idx}`

  const findExisting = useCallback(
    (it: MediaIdentifyResult): SubscriptionItem | undefined => {
      const tNorm = it.title.trim().toLowerCase()
      return existingSubs.find(s => {
        if (it.doubanId && s.doubanId && s.doubanId === it.doubanId) return true
        if (it.tmdbId && s.tmdbId && s.tmdbId === it.tmdbId) return true
        if (it.bangumiId && s.bgmId && s.bgmId === it.bangumiId) return true
        return s.title.trim().toLowerCase() === tNorm && (!it.year || !s.year || String(s.year) === it.year)
      })
    },
    [existingSubs],
  )

  const runMetaSearch = useCallback(
    async (kwRaw: string, nextMedia?: 'all' | 'tv' | 'movie', nextSource?: 'all' | 'douban' | 'tmdb' | 'bangumi') => {
      const kw = kwRaw.trim()
      if (!kw) return
      const mt = nextMedia ?? mediaFilter
      const src = nextSource ?? source
      const seq = ++metaSeqRef.current
      const startedAt = performance.now()
      setMetaActiveKw(kw)
      setMetaSearching(true)
      setMetaSearched(true)
      setMetaError('')
      setFailedImgs(new Set())
      try {
        const res = await api.identifyMedia({
          source: src,
          mediaType: mt === 'all' ? '' : mt,
          query: kw,
        })
        if (metaSeqRef.current !== seq) return
        const took = typeof res?.elapsedMs === 'number' ? res.elapsedMs : Math.round(performance.now() - startedAt)
        setMetaElapsedMs(took)
        if (res?.missingKey) {
          setMetaResults([])
          setMetaError('尚未配置 TMDB API 密钥，可切换为「综合」或「豆瓣」直接搜索')
          return
        }
        if (res?.error && (!res.results || res.results.length === 0)) {
          setMetaResults([])
          setMetaError(String(res.error))
          return
        }
        setMetaResults(res.results || [])
      } catch (e: any) {
        if (metaSeqRef.current !== seq) return
        setMetaResults([])
        setMetaError(e?.message || '检索元数据失败')
        setMetaElapsedMs(Math.round(performance.now() - startedAt))
      } finally {
        if (metaSeqRef.current === seq) setMetaSearching(false)
      }
    },
    [mediaFilter, source],
  )

  const runResourceSearch = useCallback(
    async (kwRaw: string) => {
      const kw = kwRaw.trim()
      if (!kw) return
      abortResourceSearch()
      const ctrl = new AbortController()
      resAbortRef.current = ctrl
      const seq = ++resSeqRef.current
      const startedAt = performance.now()
      setResActiveKw(kw)
      setResSearching(true)
      setResSearched(true)
      setResError('')
      setResFilteredOut(0)
      setResCandidates([])
      setResProviders([])
      setResDoneCount(0)
      setResTotalProviders(0)
      setDoneResKeys(new Set())
      setKindFilter('all')
      setQualityFilter('all')
      setOriginFilter('all')
      setSharerFilter('')
      setZhOnlyFilter(false)
      setSortOrder('default')

      try {
        await api.searchResourcesStream(
          { keyword: kw, limit: 20 },
          {
            onStart: data => {
              if (resSeqRef.current !== seq) return
              setResTotalProviders(data.total || data.providers.length)
              setResProviders(
                (data.providers || []).map(p => ({
                  id: p.id,
                  name: p.name,
                  status: 'pending',
                  count: 0,
                  elapsedMs: 0,
                })),
              )
            },
            onProgress: ev => {
              if (resSeqRef.current !== seq) return
              setResDoneCount(ev.doneCount)
              setResTotalProviders(ev.total)
              setResProviders(prev =>
                prev.map(p =>
                  p.id === ev.providerId
                    ? {
                        ...p,
                        status: ev.error ? 'error' : 'done',
                        count: (ev.candidates || []).length,
                        elapsedMs: ev.elapsedMs,
                        error: ev.error,
                      }
                    : p,
                ),
              )
              if (ev.candidates && ev.candidates.length > 0) {
                setResCandidates(prev => {
                  const seen = new Set(prev.map(candidateKey))
                  const added = ev.candidates.filter(c => {
                    const k = candidateKey(c)
                    if (seen.has(k)) return false
                    seen.add(k)
                    return true
                  })
                  if (added.length === 0) return prev
                  const next = [...prev, ...added]
                  next.sort((a, b) => {
                    if ((b.score || 0) !== (a.score || 0)) return (b.score || 0) - (a.score || 0)
                    if (a.qualityRank !== b.qualityRank) return a.qualityRank - b.qualityRank
                    const aZh = Boolean(a.hasZhSub || a.hasChineseSub)
                    const bZh = Boolean(b.hasZhSub || b.hasChineseSub)
                    if (aZh !== bZh) return aZh ? -1 : 1
                    return (b.seeds || 0) - (a.seeds || 0)
                  })
                  return next
                })
              }
            },
            onDone: data => {
              if (resSeqRef.current !== seq) return
              if (Array.isArray(data.candidates)) {
                const seen = new Set<string>()
                const deduped = data.candidates.filter(c => {
                  const k = candidateKey(c)
                  if (seen.has(k)) return false
                  seen.add(k)
                  return true
                })
                setResCandidates(deduped)
              }
              if (typeof data.filteredOut === 'number') {
                setResFilteredOut(data.filteredOut)
              }
              setResElapsedMs(typeof data.elapsedMs === 'number' ? data.elapsedMs : Math.round(performance.now() - startedAt))
              setResSearching(false)
            },
            onError: err => {
              if (resSeqRef.current !== seq) return
              setResError(err.message || '资源搜索失败')
              setResSearching(false)
            },
          },
          ctrl.signal,
        )
      } catch (e: any) {
        if (resSeqRef.current !== seq || e?.name === 'AbortError') return
        setResError(e?.message || '资源搜索失败')
      } finally {
        if (resSeqRef.current === seq) {
          setResSearching(false)
          if (resAbortRef.current === ctrl) resAbortRef.current = null
        }
      }
    },
    [abortResourceSearch],
  )

  // Trigger search whenever header submits or mode changes with a keyword
  useEffect(() => {
    const kw = query.trim()
    const sig = `${triggerSeq}:${mode}:${kw}`
    if (lastHandledTriggerRef.current === sig) return
    lastHandledTriggerRef.current = sig
    if (!kw || mode === 'meta') {
      resSeqRef.current += 1
      abortResourceSearch()
      setResSearching(false)
    }
    if (!kw) return
    if (mode === 'meta') {
      void runMetaSearch(kw, mediaFilter, source)
    } else {
      void runResourceSearch(kw)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [query, mode, triggerSeq])

  const enrichDetail = async (item: MediaIdentifyResult): Promise<MediaIdentifyResult> => {
    try {
      const res = await api.identifyMediaDetail({
        provider: item.provider,
        doubanId: item.doubanId,
        tmdbId: item.tmdbId,
        bangumiId: item.bangumiId,
        mediaType: item.mediaType,
        title: item.title,
        year: item.year,
      })
      if (res?.result) {
        return {
          ...item,
          ...res.result,
          doubanId: res.result.doubanId || item.doubanId,
          tmdbId: res.result.tmdbId || item.tmdbId,
          bangumiId: res.result.bangumiId || item.bangumiId,
          posterUrl: res.result.posterUrl || item.posterUrl,
          backdropUrl: res.result.backdropUrl || item.backdropUrl,
          overview: res.result.overview || item.overview,
          rating: res.result.rating || item.rating,
          episodesCount: res.result.episodesCount || item.episodesCount,
          seasonNum: res.result.seasonNum || item.seasonNum,
          aliases: res.result.aliases?.length ? res.result.aliases : item.aliases,
        }
      }
    } catch {
      /* fall back to search card metadata */
    }
    return item
  }

  const buildPrefilledForm = (item: MediaIdentifyResult): SubFormState => {
    const subType = resolveSubType(item)
    const base = applyDefaultConfigToForm(
      makeEmptySubForm(defaultStorageId),
      defaultConfigs[subType],
      subType,
    )
    const validStorage = cloudStorages.some(s => s.id === base.primaryStorageId)
      ? base.primaryStorageId
      : (defaultStorageId || cloudStorages[0]?.id || '')
    const defaultDirMap = DEFAULT_DST_PATH_BY_TYPE
    return {
      ...base,
      primaryStorageId: validStorage,
      title: item.title,
      aliasesText: (item.aliases || []).join(', '),
      mediaType: subType,
      year: item.year || '',
      seasonNum: String(item.seasonNum && item.seasonNum > 0 ? item.seasonNum : 1),
      tmdbId: item.tmdbId ? String(item.tmdbId) : '',
      bgmId: item.bangumiId ? String(item.bangumiId) : '',
      doubanId: item.doubanId || '',
      totalEpisode: item.episodesCount && item.episodesCount > 0 ? String(item.episodesCount) : '',
      posterUrl: item.posterUrl || '',
      backdropUrl: item.backdropUrl || '',
      voteAverage: item.rating || '',
      overview: item.overview || '',
      primaryDstPath: defaultConfigs[subType]?.primaryDstPath || defaultDirMap[subType] || base.primaryDstPath,
    }
  }

  const handleQuickSub = async (item: MediaIdentifyResult, key: string) => {
    if (actionBusyRef.current || busyKey) return
    if (!hasCloudStorage) {
      toast.warning('订阅需保存至云盘，请先在「设置 → 存储管理」添加 123 云盘或光鸭云盘')
      return
    }
    actionBusyRef.current = true
    setBusyKey(key)
    try {
      const full = await enrichDetail(item)
      if (!mountedRef.current) return
      const pf = buildPrefilledForm(full)
      if (!pf.primaryStorageId) {
        toast.warning('未找到可用云盘存储，请先添加网盘')
        return
      }
      const payload: Partial<SubscriptionItem> & { syncSchedule?: boolean } = {
        title: pf.title.trim(),
        aliases: pf.aliasesText.split(/[,，]/).map(x => x.trim()).filter(Boolean),
        mediaType: pf.mediaType,
        year: Number(pf.year) || 0,
        seasonNum: Number(pf.seasonNum) || 1,
        tmdbId: Number(pf.tmdbId) || 0,
        bgmId: Number(pf.bgmId) || 0,
        doubanId: pf.doubanId.trim(),
        posterUrl: pf.posterUrl.trim(),
        backdropUrl: pf.backdropUrl.trim(),
        voteAverage: Number(pf.voteAverage) || 0,
        overview: pf.overview.trim(),
        keyword: pf.keyword.trim(),
        quality: pf.quality,
        resolution: pf.resolution,
        effect: pf.effect,
        includeRegex: pf.includeRegex.trim(),
        excludeRegex: pf.excludeRegex.trim(),
        filterGroupIds: pf.filterGroupIds,
        customWords: pf.customWords,
        sourceSites: pf.sourceSites,
        startEpisode: Math.max(1, Number(pf.startEpisode) || 1),
        totalEpisode: Math.max(0, Number(pf.totalEpisode) || 0),
        manualTotalEpisode: false,
        searchIntervalHours: Math.max(0, Number(pf.searchIntervalHours) || 0),
        primaryStorageId: pf.primaryStorageId,
        primaryDstPath: pf.primaryDstPath.trim(),
        secondaryStorageId: cloudStorages.some(s => s.id === pf.secondaryStorageId) ? pf.secondaryStorageId : '',
        secondaryDstPath: pf.secondaryDstPath.trim(),
        routingPolicy: pf.routingPolicy,
        linkedPipelineId: pf.linkedPipelineId,
        autoMode: pf.autoMode,
        zhOnly: pf.zhOnly,
        minQuality: pf.minQuality,
        minSeeds: Math.max(0, Number(pf.minSeeds) || 0),
        allowUpgrade: pf.allowUpgrade,
        bestVersionFull: pf.bestVersionFull,
        scheduleOverrideJson: '{}',
        syncSchedule: true,
      }
      const res = await api.createSubscription(payload)
      if (!mountedRef.current) return
      const saved = res.subscription
      toast.success(`已订阅「${saved.title}」`)
      await onQuickSubscribed(saved)
    } catch (e: any) {
      if (mountedRef.current) toast.error(`订阅失败：${e?.message || '未知错误'}`)
    } finally {
      actionBusyRef.current = false
      if (mountedRef.current) setBusyKey(null)
    }
  }

  const handleConfigure = async (item: MediaIdentifyResult, key: string) => {
    if (actionBusyRef.current || busyKey) return
    actionBusyRef.current = true
    setBusyKey(key)
    try {
      const full = await enrichDetail(item)
      if (!mountedRef.current) return
      onOpenConfigure(buildPrefilledForm(full))
    } finally {
      actionBusyRef.current = false
      if (mountedRef.current) setBusyKey(null)
    }
  }

  const isPan123Type = (s: StorageConn) => s.type === 'pan123' || s.type === 'pan123_oauth'

  const resolveCandidateStorage = (c: SubscriptionCandidateItem): {
    storage: StorageConn | null
    mismatch: boolean
    requiredLabel?: string
    autoSwitched: boolean
  } => {
    const selected = cloudStorages.find(s => s.id === targetStorageId) || null
    const canShare = (s: StorageConn) => {
      const cap = storageCapabilities[s.id]
      return cap ? Boolean(cap.canShare) : true
    }
    if (c.kind === 'share_123') {
      if (selected && isPan123Type(selected) && canShare(selected)) return { storage: selected, mismatch: false, autoSwitched: false }
      const alt = cloudStorages.find(s => isPan123Type(s) && canShare(s)) || null
      if (!alt) return { storage: null, mismatch: true, requiredLabel: '支持转存的 123 云盘', autoSwitched: false }
      return { storage: alt, mismatch: false, autoSwitched: Boolean(selected && selected.id !== alt.id) }
    }
    if (c.kind === 'share_guangya') {
      if (selected?.type === 'guangya' && canShare(selected)) return { storage: selected, mismatch: false, autoSwitched: false }
      const alt = cloudStorages.find(s => s.type === 'guangya' && canShare(s)) || null
      if (!alt) return { storage: null, mismatch: true, requiredLabel: '支持转存的光鸭云盘', autoSwitched: false }
      return { storage: alt, mismatch: false, autoSwitched: Boolean(selected && selected.id !== alt.id) }
    }
    if (c.kind === 'rapid') {
      const canRapid = (s: StorageConn) => {
        const cap = storageCapabilities[s.id]
        return cap ? Boolean(cap.canRapidUpload) : (isPan123Type(s) || s.type === 'guangya')
      }
      if (selected && canRapid(selected)) return { storage: selected, mismatch: false, autoSwitched: false }
      const alt = cloudStorages.find(canRapid) || null
      if (!alt) return { storage: null, mismatch: true, requiredLabel: '支持秒传的云盘', autoSwitched: false }
      return { storage: alt, mismatch: false, autoSwitched: Boolean(selected && selected.id !== alt.id) }
    }
    if (c.kind === 'magnet') {
      const canOff = (s: StorageConn) => {
        const cap = storageCapabilities[s.id]
        return cap ? Boolean(cap.canOffline) : (isPan123Type(s) || s.type === 'guangya')
      }
      if (selected && canOff(selected)) return { storage: selected, mismatch: false, autoSwitched: false }
      const alt = cloudStorages.find(canOff) || null
      if (!alt) return { storage: null, mismatch: true, requiredLabel: '支持离线的云盘', autoSwitched: false }
      return { storage: alt, mismatch: false, autoSwitched: Boolean(selected && selected.id !== alt.id) }
    }
    const fallback = selected || cloudStorages[0] || null
    return { storage: fallback, mismatch: !fallback, autoSwitched: false }
  }

  const normalizeDstPath = (p: string) => {
    const raw = p.trim().replace(/\\/g, '/') || '/'
    return ('/' + raw).replace(/\/+/g, '/').replace(/\/$/, '') || '/'
  }

  const unlockCandidateInPlace = async (c: SubscriptionCandidateItem, key: string): Promise<SubscriptionCandidateItem | null> => {
    const lockMeta = parseLockedPointsMeta(c)
    if (!lockMeta.locked) return c
    const res = await api.unlockZy4kResource(lockMeta.panId)
    const updated: SubscriptionCandidateItem = {
      ...c,
      url: res.url,
      passCode: res.passCode || c.passCode,
      rawMeta: { ...(c.rawMeta || {}), locked: false, unlockedPoints: res.points, balance: res.balance },
    }
    if (mountedRef.current) {
      setResCandidates(prev => prev.map(item => (candidateKey(item) === key ? updated : item)))
    }
    toast.success(res.message || '解锁成功')
    return updated
  }

  const handleUnlockOnly = async (c: SubscriptionCandidateItem, key: string) => {
    if (resActionBusyRef.current || actingResKey) return
    resActionBusyRef.current = true
    setActingResKey(key)
    try {
      await unlockCandidateInPlace(c, key)
    } catch (e: any) {
      if (mountedRef.current) toast.error(`解锁失败：${e?.message || '未知错误'}`)
    } finally {
      resActionBusyRef.current = false
      if (mountedRef.current) setActingResKey(null)
    }
  }

  const handleResourceAction = async (c: SubscriptionCandidateItem, key: string) => {
    if (/(^|[/\\])\.\.([/\\]|$)/.test(targetDstPath)) {
      toast.error('保存目录不能包含非法路径片段（..）')
      return
    }
    const targetInfo = resolveCandidateStorage(c)
    const sid = targetInfo.storage?.id || ''
    const dst = normalizeDstPath(targetDstPath)
    const doneKey = `${sid}:${dst}:${key}`
    if (resActionBusyRef.current || actingResKey || doneResKeys.has(doneKey)) return
    if (!targetInfo.storage) {
      toast.warning(
        targetInfo.requiredLabel
          ? `该资源需保存至「${targetInfo.requiredLabel}」，请先在「设置 → 存储管理」添加`
          : '请先在「设置 → 存储管理」添加云盘存储',
      )
      return
    }
    resActionBusyRef.current = true
    setActingResKey(key)
    try {
      let activeCand = c
      if (parseLockedPointsMeta(c).locked) {
        const unlocked = await unlockCandidateInPlace(c, key)
        if (!unlocked || !mountedRef.current) return
        activeCand = unlocked
      }
      if (activeCand.kind === 'share_123' || activeCand.kind === 'share_guangya') {
        const res = await api.quickSaveShare(sid, { url: activeCand.url, passCode: activeCand.passCode, dstDirRel: dst, title: activeCand.title })
        if (!mountedRef.current) return
        setDoneResKeys(prev => new Set(prev).add(doneKey))
        if (res.postJobId) {
          setActivePostJob({
            storageId: sid,
            storageName: targetInfo.storage.name,
            jobId: res.postJobId,
            kind: 'share_save',
            title: activeCand.title,
            targetDir: res.dstDir || dst,
          })
          setPostDialogOpen(true)
        } else {
          toast.success(`已转存 ${res.savedCount} 个文件至 ${res.dstDir}${res.postProcessQueued ? '，已联动后台整理刮削' : ''}`)
        }
      } else if (activeCand.kind === 'rapid') {
        const res = await api.importRapidFiles(sid, { dstDirRel: dst, manifest: activeCand.url })
        if (!mountedRef.current) return
        if (res.matched > 0 || (res.skipped ?? 0) > 0) {
          setDoneResKeys(prev => new Set(prev).add(doneKey))
          toast.success(`秒传完成：命中 ${res.matched} · 跳过 ${res.skipped ?? 0} · 未命中 ${res.missed}`)
        } else {
          toast.warning(`秒传未命中，未写入文件（未命中 ${res.missed}）`)
        }
      } else if (activeCand.kind === 'magnet') {
        const safeName = (activeCand.title || '')
          .replace(/[<>:"/\\|?*\x00-\x1f]+/g, ' ')
          .replace(/\s+/g, ' ')
          .trim()
          .slice(0, 180)
        const offRes = await api.addStorageOffline(sid, {
          url: activeCand.url,
          dstDirRel: dst,
          newName: !safeName || safeName === '.' || safeName === '..' ? undefined : safeName,
          title: activeCand.title,
        })
        if (!mountedRef.current) return
        setDoneResKeys(prev => new Set(prev).add(doneKey))
        if (offRes?.postJobId) {
          setActivePostJob({
            storageId: sid,
            storageName: targetInfo.storage.name,
            jobId: offRes.postJobId,
            kind: 'offline',
            title: activeCand.title,
            targetDir: offRes.dstDir || dst,
          })
          setPostDialogOpen(true)
        } else {
          toast.success('已投递至云盘离线，下载完成后将自动整理刮削')
        }
      }
    } catch (e: any) {
      if (mountedRef.current) toast.error(`操作失败：${e?.message || '未知错误'}`)
    } finally {
      resActionBusyRef.current = false
      if (mountedRef.current) setActingResKey(null)
    }
  }

  const kindCounts = useMemo(() => {
    const counts: Record<ResourceKindFilter, number> = {
      all: resCandidates.length,
      share_123: 0,
      share_guangya: 0,
      rapid: 0,
      magnet: 0,
    }
    for (const c of resCandidates) {
      if (c.kind === 'share_123') counts.share_123++
      else if (c.kind === 'share_guangya') counts.share_guangya++
      else if (c.kind === 'rapid') counts.rapid++
      else if (c.kind === 'magnet') counts.magnet++
    }
    return counts
  }, [resCandidates])

  const originOptions = useMemo(() => {
    const set = new Set<string>()
    for (const c of resCandidates) {
      if (c.origin) set.add(c.origin)
    }
    return [
      { value: 'all', label: '全部站点' },
      ...Array.from(set).map(o => ({ value: o, label: ORIGIN_LABEL[o] || o })),
    ]
  }, [resCandidates])

  const hasActiveResFilter =
    kindFilter !== 'all' || qualityFilter !== 'all' || originFilter !== 'all' || Boolean(sharerFilter) || zhOnlyFilter || sortOrder !== 'default'

  const filteredCandidates = useMemo(() => {
    const list = resCandidates.filter(c => {
      if (kindFilter !== 'all' && c.kind !== kindFilter) return false
      if (qualityFilter !== 'all' && String(c.qualityRank) !== qualityFilter) return false
      if (originFilter !== 'all' && c.origin !== originFilter) return false
      if (sharerFilter && getCandidateSharer(c) !== sharerFilter) return false
      if (zhOnlyFilter && !(c.hasZhSub || c.hasChineseSub)) return false
      return true
    })
    if (sortOrder === 'quality') {
      return list.slice().sort((a, b) => a.qualityRank - b.qualityRank || (b.score || 0) - (a.score || 0) || (b.seeds || 0) - (a.seeds || 0))
    }
    if (sortOrder === 'seeds') {
      return list.slice().sort((a, b) => (b.seeds || 0) - (a.seeds || 0) || (b.score || 0) - (a.score || 0) || a.qualityRank - b.qualityRank)
    }
    return list.slice().sort((a, b) => (b.score || 0) - (a.score || 0) || a.qualityRank - b.qualityRank || (b.seeds || 0) - (a.seeds || 0))
  }, [resCandidates, kindFilter, qualityFilter, originFilter, sharerFilter, zhOnlyFilter, sortOrder])

  const resPct = resTotalProviders > 0 ? Math.round((resDoneCount / resTotalProviders) * 100) : 0
  const activeKw = (mode === 'meta' ? metaActiveKw : resActiveKw) || query.trim()

  return (
    <div className="space-y-4">
      {/* Workspace Header Bar */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex min-w-0 items-center gap-2.5">
          <KButton variant="outline" size="sm" className="h-8 shrink-0 rounded-lg px-2.5" onClick={onBack}>
            <IconArrowLeft className="h-3.5 w-3.5" /> 返回订阅
          </KButton>
          <div className="min-w-0">
            <div className="flex flex-wrap items-center gap-2">
              <h2 className="text-[16px] font-semibold text-foreground">
                {mode === 'meta' ? '元数据搜索' : '资源搜索'}
              </h2>
              {activeKw && (
                <span className="truncate rounded-md bg-primary-soft px-2 py-0.5 text-[12px] font-medium primary-text">
                  {activeKw}
                </span>
              )}
              {mode === 'meta' && !metaSearching && metaSearched && !metaError && (
                <span className="text-[12px] text-muted-foreground num">
                  找到 {metaResults.length} 部作品 · {(metaElapsedMs / 1000).toFixed(2)}s
                </span>
              )}
              {mode === 'resource' && !resSearching && resSearched && !resError && (
                <span className="text-[12px] text-muted-foreground num">
                  共 {resCandidates.length} 条{resFilteredOut > 0 ? ` · 已过滤 ${resFilteredOut} 条低相关` : ''} · {(resElapsedMs / 1000).toFixed(2)}s
                </span>
              )}
            </div>
          </div>
        </div>

        {mode === 'meta' ? (
          <div className="flex flex-wrap items-center gap-3">
            <KTabs
              variant="underline"
              value={mediaFilter}
              onValueChange={v => {
                const nv = v as 'all' | 'tv' | 'movie'
                setMediaFilter(nv)
                if (activeKw) void runMetaSearch(activeKw, nv, source)
              }}
              layoutId="mp-search-media-tabs"
              items={[
                { value: 'all', label: '全部' },
                { value: 'tv', label: '剧集' },
                { value: 'movie', label: '电影' },
              ]}
            />
            <div className="flex flex-wrap items-center gap-1 pb-0.5">
              {([
                ['all', '综合'],
                ['douban', '豆瓣'],
                ['tmdb', 'TMDB'],
                ['bangumi', 'Bangumi'],
              ] as const).map(([val, lbl]) => (
                <button
                  key={val}
                  type="button"
                  aria-pressed={source === val}
                  onClick={() => {
                    setSource(val)
                    if (activeKw) void runMetaSearch(activeKw, mediaFilter, val)
                  }}
                  className={cn(
                    'pressable rounded-lg border px-2.5 py-1 text-[12px] font-medium transition-colors',
                    source === val
                      ? 'border-primary/60 bg-primary-soft primary-text'
                      : 'border-border bg-card text-muted-foreground hover:text-foreground',
                  )}
                >
                  {lbl}
                </button>
              ))}
            </div>
          </div>
        ) : (
          <div className="flex items-center gap-2">
            {activePostJob && !postDialogOpen && (
              <KButton
                variant="outline"
                size="sm"
                className="h-8 rounded-lg px-2.5"
                onClick={() => setPostDialogOpen(true)}
              >
                整理进度
              </KButton>
            )}
            <KButton
              variant="outline"
              size="sm"
              className="h-8 rounded-lg px-2.5"
              disabled={!activeKw || resSearching}
              onClick={() => void runResourceSearch(activeKw)}
            >
              <IconRefresh className={cn('h-3.5 w-3.5', resSearching && 'animate-spin')} /> 重新搜索
            </KButton>
            <div className="flex items-center rounded-lg border border-border bg-subtle/50 p-0.5">
              <button
                type="button"
                aria-label="卡片视图"
                aria-pressed={viewMode === 'card'}
                onClick={() => setViewMode('card')}
                className={cn(
                  'flex h-7 w-7 items-center justify-center rounded-md transition-colors',
                  viewMode === 'card' ? 'bg-card text-foreground shadow-sm' : 'text-muted-foreground hover:text-foreground',
                )}
              >
                <IconLayoutGrid className="h-3.5 w-3.5" />
              </button>
              <button
                type="button"
                aria-label="列表视图"
                aria-pressed={viewMode === 'row'}
                onClick={() => setViewMode('row')}
                className={cn(
                  'flex h-7 w-7 items-center justify-center rounded-md transition-colors',
                  viewMode === 'row' ? 'bg-card text-foreground shadow-sm' : 'text-muted-foreground hover:text-foreground',
                )}
              >
                <IconList className="h-3.5 w-3.5" />
              </button>
            </div>
          </div>
        )}
      </div>

      {/* Cloud-storage missing banner */}
      {!hasCloudStorage && (
        <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-[hsl(var(--warning)/0.35)] bg-[hsl(var(--warning-soft))] px-4 py-2.5 text-[12.5px] warning-text">
          <span className="inline-flex items-center gap-2">
            <IconWarning className="h-4 w-4 shrink-0" />
            订阅与转存仅支持云盘存储（如 123 云盘、光鸭云盘），暂未检测到可用网盘
          </span>
          {onGoAddStorage && (
            <KButton
              variant="outline"
              size="sm"
              className="h-7 shrink-0 rounded-lg border-[hsl(var(--warning)/0.45)] bg-card px-2.5 text-[12px]"
              onClick={onGoAddStorage}
            >
              去添加网盘
            </KButton>
          )}
        </div>
      )}

      {/* ---------------- METADATA MODE ---------------- */}
      {mode === 'meta' && (
        <SubMetaSearchPanel
          source={source}
          activeKw={activeKw}
          metaSearching={metaSearching}
          metaSearched={metaSearched}
          metaElapsedMs={metaElapsedMs}
          metaResults={metaResults}
          metaError={metaError}
          busyKey={busyKey}
          failedImgs={failedImgs}
          itemKey={itemKey}
          findExisting={findExisting}
          onMarkImgFailed={k => setFailedImgs(prev => new Set(prev).add(k))}
          onSearchResourcesForTitle={onSearchResourcesForTitle}
          onOpenExisting={onOpenExisting}
          onQuickSub={(item, k) => void handleQuickSub(item, k)}
          onConfigure={(item, k) => void handleConfigure(item, k)}
        />
      )}

      {/* ---------------- RESOURCE MODE ---------------- */}
      {mode === 'resource' && (
        <SubResourceSearchPanel
          cloudStorages={cloudStorages}
          hasCloudStorage={hasCloudStorage}
          targetStorageId={targetStorageId}
          setTargetStorageId={setTargetStorageId}
          targetDstPath={targetDstPath}
          onTargetDstPathChange={setTargetDstPath}
          activeKw={activeKw}
          resSearching={resSearching}
          resSearched={resSearched}
          resDoneCount={resDoneCount}
          resTotalProviders={resTotalProviders}
          resPct={resPct}
          resElapsedMs={resElapsedMs}
          resProviders={resProviders}
          resCandidates={resCandidates}
          filteredCandidates={filteredCandidates}
          resError={resError}
          kindFilter={kindFilter}
          setKindFilter={setKindFilter}
          kindCounts={kindCounts}
          qualityFilter={qualityFilter}
          setQualityFilter={setQualityFilter}
          originFilter={originFilter}
          setOriginFilter={setOriginFilter}
          originOptions={originOptions}
          sharerFilter={sharerFilter}
          onToggleSharerFilter={name => setSharerFilter(prev => (prev === name ? '' : name))}
          sortOrder={sortOrder}
          setSortOrder={setSortOrder}
          zhOnlyFilter={zhOnlyFilter}
          setZhOnlyFilter={setZhOnlyFilter}
          hasActiveResFilter={hasActiveResFilter}
          onResetFilters={() => {
            setKindFilter('all')
            setQualityFilter('all')
            setOriginFilter('all')
            setSharerFilter('')
            setZhOnlyFilter(false)
            setSortOrder('default')
          }}
          viewMode={viewMode}
          actingResKey={actingResKey}
          doneResKeys={doneResKeys}
          candidateKey={candidateKey}
          normalizeDstPath={normalizeDstPath}
          resolveCandidateStorage={resolveCandidateStorage}
          onRunResourceSearch={kw => void runResourceSearch(kw)}
          onResourceAction={(c, key) => void handleResourceAction(c, key)}
          onUnlockResource={(c, key) => void handleUnlockOnly(c, key)}
        />
      )}

      <CloudPostProgressDialog
        open={postDialogOpen}
        onOpenChange={setPostDialogOpen}
        job={activePostJob}
      />
    </div>
  )
}
