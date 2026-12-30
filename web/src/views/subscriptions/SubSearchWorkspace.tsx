import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { toast } from 'sonner'
import {
  IconArrowLeft,
  IconBolt,
  IconCheck,
  IconCloudDownload,
  IconCopy,
  IconEdit,
  IconLayoutGrid,
  IconList,
  IconPlus,
  IconRadar,
  IconRefresh,
  IconSearch,
  IconShare,
  IconWarning,
} from '@/components/icons/AppIcons'
import {
  KButton,
  KPathInput,
  KProgress,
  KSelect,
  KTabs,
} from '@/components/kit/KitPrimitives'
import {
  api,
  type DefaultSubscribeConfig,
  type MediaIdentifyResult,
  type SubscriptionCandidateItem,
  type SubscriptionItem,
} from '@/lib/api'
import { useApp, type StorageConn } from '@/data/store'
import { cn, copyText } from '@/lib/utils'
import {
  KIND_LABEL,
  MEDIA_TYPE_LABEL,
  ORIGIN_LABEL,
  QUALITY_RANK_LABEL,
  applyDefaultConfigToForm,
  makeEmptySubForm,
  posterProxyUrl,
  type SubFormState,
} from './constants'

export type SearchMode = 'meta' | 'resource'
type ResourceKindFilter = 'all' | 'share_123' | 'share_guangya' | 'rapid' | 'magnet'
type ResourceQualityFilter = 'all' | '0' | '1' | '2'
type ResourceSort = 'default' | 'quality' | 'seeds'
type ResourceView = 'card' | 'row'

const SOURCE_LABEL: Record<string, string> = {
  douban: '豆瓣',
  tmdb: 'TMDB',
  bangumi: 'Bangumi',
}

interface ProviderProgressItem {
  id: string
  name: string
  status: 'pending' | 'done' | 'error'
  count: number
  elapsedMs: number
  error?: string
}

function resolveSubType(item: MediaIdentifyResult): 'tv' | 'anime' | 'variety' | 'movie' {
  const st = (item.subType || '').toLowerCase()
  if (st === 'movie' || st === 'anime' || st === 'variety' || st === 'tv') return st
  if (item.mediaType === 'movie') return 'movie'
  if (item.provider === 'bangumi') return 'anime'
  return 'tv'
}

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
  backendOnline,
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
  backendOnline: boolean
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
  const [resDoneCount, setResDoneCount] = useState(0)
  const [resTotalProviders, setResTotalProviders] = useState(0)
  const [resProviders, setResProviders] = useState<ProviderProgressItem[]>([])
  const [resCandidates, setResCandidates] = useState<SubscriptionCandidateItem[]>([])
  const [resError, setResError] = useState('')
  const [resActiveKw, setResActiveKw] = useState('')
  const [kindFilter, setKindFilter] = useState<ResourceKindFilter>('all')
  const [qualityFilter, setQualityFilter] = useState<ResourceQualityFilter>('all')
  const [originFilter, setOriginFilter] = useState('all')
  const [zhOnlyFilter, setZhOnlyFilter] = useState(false)
  const [sortOrder, setSortOrder] = useState<ResourceSort>('default')
  const [viewMode, setViewMode] = useState<ResourceView>('card')
  const [targetStorageId, setTargetStorageId] = useState(defaultStorageId)
  const [targetDstPath, setTargetDstPath] = useState(
    defaultConfigs['movie']?.primaryDstPath || defaultConfigs['tv']?.primaryDstPath || '/电影/',
  )
  const [actingResKey, setActingResKey] = useState<string | null>(null)
  const [doneResKeys, setDoneResKeys] = useState<Set<string>>(new Set())
  const resAbortRef = useRef<AbortController | null>(null)
  const resSeqRef = useRef(0)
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
    return () => {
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
      if (!backendOnline) {
        toast.info('离线演示模式无法检索在线元数据')
        return
      }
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
    [mediaFilter, source, backendOnline],
  )

  const runResourceSearch = useCallback(
    async (kwRaw: string) => {
      const kw = kwRaw.trim()
      if (!kw) return
      if (!backendOnline) {
        toast.info('离线演示模式无法实时搜索资源站点')
        return
      }
      abortResourceSearch()
      const ctrl = new AbortController()
      resAbortRef.current = ctrl
      const seq = ++resSeqRef.current
      const startedAt = performance.now()
      setResActiveKw(kw)
      setResSearching(true)
      setResSearched(true)
      setResError('')
      setResCandidates([])
      setResProviders([])
      setResDoneCount(0)
      setResTotalProviders(0)
      setDoneResKeys(new Set())
      setKindFilter('all')
      setQualityFilter('all')
      setOriginFilter('all')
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
                    if (a.qualityRank !== b.qualityRank) return a.qualityRank - b.qualityRank
                    if (Boolean(a.hasChineseSub) !== Boolean(b.hasChineseSub)) return a.hasChineseSub ? -1 : 1
                    return (b.seeds || 0) - (a.seeds || 0)
                  })
                  return next
                })
              }
            },
            onDone: data => {
              if (resSeqRef.current !== seq) return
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
    [backendOnline, abortResourceSearch],
  )

  // Trigger search whenever header submits or mode changes with a keyword
  useEffect(() => {
    const kw = query.trim()
    const sig = `${triggerSeq}:${mode}:${kw}`
    if (lastHandledTriggerRef.current === sig) return
    lastHandledTriggerRef.current = sig
    if (!kw || mode === 'meta') {
      abortResourceSearch()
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
    if (!backendOnline) return item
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
    const defaultDirMap: Record<string, string> = {
      movie: '/电影/',
      anime: '/番剧/',
      variety: '/综艺/',
      tv: '/剧集/',
    }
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
    if (busyKey) return
    if (!hasCloudStorage) {
      toast.warning('订阅需保存至云盘，请先在「设置 → 存储管理」添加 123 云盘或光鸭云盘')
      return
    }
    setBusyKey(key)
    try {
      const full = await enrichDetail(item)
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
      const saved = res.subscription
      toast.success(`已订阅「${saved.title}」`)
      await onQuickSubscribed(saved)
    } catch (e: any) {
      toast.error(`订阅失败：${e?.message || '未知错误'}`)
    } finally {
      setBusyKey(null)
    }
  }

  const handleConfigure = async (item: MediaIdentifyResult, key: string) => {
    if (busyKey) return
    setBusyKey(key)
    try {
      const full = await enrichDetail(item)
      onOpenConfigure(buildPrefilledForm(full))
    } finally {
      setBusyKey(null)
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

  const handleResourceAction = async (c: SubscriptionCandidateItem, key: string) => {
    const targetInfo = resolveCandidateStorage(c)
    const sid = targetInfo.storage?.id || ''
    const dst = targetDstPath.trim() || '/'
    const doneKey = `${sid}:${dst}:${key}`
    if (actingResKey || doneResKeys.has(doneKey)) return
    if (!targetInfo.storage) {
      toast.warning(
        targetInfo.requiredLabel
          ? `该资源需保存至「${targetInfo.requiredLabel}」，请先在「设置 → 存储管理」添加`
          : '请先在「设置 → 存储管理」添加云盘存储',
      )
      return
    }
    setActingResKey(key)
    try {
      if (c.kind === 'share_123' || c.kind === 'share_guangya') {
        const res = await api.quickSaveShare(sid, { url: c.url, passCode: c.passCode, dstDirRel: dst })
        setDoneResKeys(prev => new Set(prev).add(doneKey))
        toast.success(`已转存 ${res.savedCount} 个文件至 ${res.dstDir}`)
      } else if (c.kind === 'rapid') {
        const res = await api.importRapidFiles(sid, { dstDirRel: dst, manifest: c.url })
        if (res.matched > 0 || (res.skipped ?? 0) > 0) {
          setDoneResKeys(prev => new Set(prev).add(doneKey))
          toast.success(`秒传完成：命中 ${res.matched} · 跳过 ${res.skipped ?? 0} · 未命中 ${res.missed}`)
        } else {
          toast.warning(`秒传未命中，未写入文件（未命中 ${res.missed}）`)
        }
      } else if (c.kind === 'magnet') {
        const safeName = (c.title || '')
          .replace(/[<>:"/\\|?*\x00-\x1f]+/g, ' ')
          .replace(/\s+/g, ' ')
          .trim()
          .slice(0, 180)
        await api.addStorageOffline(sid, {
          url: c.url,
          dstDirRel: dst,
          newName: !safeName || safeName === '.' || safeName === '..' ? undefined : safeName,
        })
        setDoneResKeys(prev => new Set(prev).add(doneKey))
        toast.success('已投递至云盘离线队列')
      }
    } catch (e: any) {
      toast.error(`操作失败：${e?.message || '未知错误'}`)
    } finally {
      setActingResKey(null)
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
    kindFilter !== 'all' || qualityFilter !== 'all' || originFilter !== 'all' || zhOnlyFilter || sortOrder !== 'default'

  const filteredCandidates = useMemo(() => {
    const list = resCandidates.filter(c => {
      if (kindFilter !== 'all' && c.kind !== kindFilter) return false
      if (qualityFilter !== 'all' && String(c.qualityRank) !== qualityFilter) return false
      if (originFilter !== 'all' && c.origin !== originFilter) return false
      if (zhOnlyFilter && !(c.hasZhSub || c.hasChineseSub)) return false
      return true
    })
    if (sortOrder === 'quality') {
      return list.slice().sort((a, b) => a.qualityRank - b.qualityRank || (b.seeds || 0) - (a.seeds || 0))
    }
    if (sortOrder === 'seeds') {
      return list.slice().sort((a, b) => (b.seeds || 0) - (a.seeds || 0) || a.qualityRank - b.qualityRank)
    }
    return list
  }, [resCandidates, kindFilter, qualityFilter, originFilter, zhOnlyFilter, sortOrder])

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
                  共 {resCandidates.length} 条 · {(resElapsedMs / 1000).toFixed(2)}s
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

      {/* ---------------- METADATA MODE (MoviePilot MediaCard Grid) ---------------- */}
      {mode === 'meta' && (
        <>
          {metaSearching && (
            <div className="soft-card space-y-3 p-4">
              <div className="flex flex-wrap items-center justify-between gap-3">
                <div className="flex items-center gap-3">
                  <div className="flex h-10 w-10 items-center justify-center rounded-full bg-primary-soft">
                    <IconRefresh className="h-5 w-5 animate-spin primary-text" />
                  </div>
                  <div className="space-y-1">
                    <div className="text-[14px] font-medium text-foreground">
                      正在检索{source === 'all' ? '豆瓣 / TMDB / Bangumi' : SOURCE_LABEL[source]}元数据...
                    </div>
                    {activeKw && (
                      <span className="inline-flex items-center rounded-md bg-subtle px-2 py-0.5 text-[11.5px] text-muted-foreground">
                        关键词：{activeKw}
                      </span>
                    )}
                  </div>
                </div>
                <span className="text-[18px] font-semibold primary-text num">
                  {(metaElapsedMs / 1000).toFixed(1)}s
                </span>
              </div>
              <KProgress value={40} indeterminate />
            </div>
          )}

          {metaError && (
            <div className="rounded-xl border border-[hsl(var(--destructive)/0.3)] bg-[hsl(var(--destructive-soft))] px-4 py-3 text-[13px] destructive-text">
              {metaError}
            </div>
          )}

          {metaSearching && (
            <div className="grid grid-cols-2 gap-4 sm:grid-cols-3 md:grid-cols-4 lg:grid-cols-5 xl:grid-cols-6">
              {Array.from({ length: 6 }).map((_, i) => (
                <div key={i} className="overflow-hidden rounded-xl border border-border bg-card">
                  <div className="aspect-[2/3] animate-pulse bg-muted/60" />
                  <div className="space-y-2 p-3">
                    <div className="h-3.5 w-3/4 animate-pulse rounded bg-muted/70" />
                    <div className="h-3 w-1/2 animate-pulse rounded bg-muted/50" />
                  </div>
                </div>
              ))}
            </div>
          )}

          {!metaSearching && !metaSearched && metaResults.length === 0 && !metaError && (
            <div className="soft-card flex flex-col items-center justify-center gap-2 px-6 py-20 text-center">
              <IconRadar className="h-9 w-9 text-muted-foreground/45" />
              <div className="text-[15px] font-medium text-foreground">输入片名开始检索影视元数据</div>
              <p className="text-[13px] text-muted-foreground">支持豆瓣免密钥直搜、TMDB 与 Bangumi 聚合，找到即可一键订阅或直搜资源</p>
            </div>
          )}

          {!metaSearching && metaSearched && metaResults.length === 0 && !metaError && (
            <div className="soft-card flex flex-col items-center justify-center gap-3 px-6 py-20 text-center">
              <div className="text-[15px] font-medium text-foreground">未找到匹配的影视条目</div>
              <p className="text-[13px] text-muted-foreground">可切换数据源、尝试更简短片名，或直接搜索网盘资源</p>
              {activeKw && (
                <KButton variant="primary" size="sm" onClick={() => onSearchResourcesForTitle(activeKw)}>
                  <IconSearch className="h-3.5 w-3.5" /> 直接搜「{activeKw}」资源
                </KButton>
              )}
            </div>
          )}

          {!metaSearching && metaResults.length > 0 && (
            <div className="grid grid-cols-2 gap-4 sm:grid-cols-3 md:grid-cols-4 lg:grid-cols-5 xl:grid-cols-6">
              {metaResults.map((item, idx) => {
                const k = itemKey(item, idx)
                const existing = findExisting(item)
                const subType = resolveSubType(item)
                const proxySrc = posterProxyUrl(item.posterUrl, backendOnline)
                const showImg = Boolean(proxySrc) && !failedImgs.has(k)
                const isBusy = busyKey === k
                return (
                  <article
                    key={k}
                    className="group flex flex-col overflow-hidden rounded-xl border border-border bg-card transition-all hover:border-primary/45 hover:shadow-md"
                  >
                    {/* MoviePilot 2:3 Poster Card with Corner Badges & Hover Overlay */}
                    <div className="relative aspect-[2/3] overflow-hidden bg-subtle">
                      {showImg ? (
                        <img
                          src={proxySrc}
                          alt={item.title}
                          loading="lazy"
                          onError={() => setFailedImgs(prev => new Set(prev).add(k))}
                          className="h-full w-full object-cover transition-transform duration-300 group-hover:scale-[1.04]"
                        />
                      ) : (
                        <div className="flex h-full w-full items-center justify-center px-3 text-center text-[12px] text-muted-foreground">
                          {item.title}
                        </div>
                      )}

                      {/* Corner Badges */}
                      <span className="pointer-events-none absolute left-2 top-2 rounded-md bg-black/65 px-1.5 py-0.5 text-[10.5px] font-semibold text-white backdrop-blur-sm">
                        {MEDIA_TYPE_LABEL[subType] || '剧集'}
                      </span>
                      {item.rating && (
                        <span className="pointer-events-none absolute right-2 top-2 rounded-md bg-black/70 px-1.5 py-0.5 text-[11px] font-semibold text-amber-300 num backdrop-blur-sm">
                          {item.rating}
                        </span>
                      )}
                      {existing && (
                        <span className="pointer-events-none absolute bottom-2 left-2 inline-flex items-center gap-1 rounded-md bg-[hsl(var(--success-soft))] px-2 py-0.5 text-[10.5px] font-medium success-text shadow-sm">
                          <IconCheck className="h-3 w-3" /> 已订阅
                        </span>
                      )}
                      <span className="pointer-events-none absolute bottom-2 right-2 rounded-md bg-black/65 px-1.5 py-0.5 text-[10.5px] font-medium text-white/95 backdrop-blur-sm">
                        {SOURCE_LABEL[item.provider] || item.provider}
                      </span>

                      {/* Hover / Focus Gradient Action Overlay (Desktop pointer-fine devices only) */}
                      <div className="absolute inset-0 hidden flex-col justify-end bg-gradient-to-t from-slate-950/90 via-slate-900/50 to-transparent p-3 text-white opacity-0 transition-opacity duration-200 group-hover:opacity-100 group-focus-within:opacity-100 [@media(hover:hover)_and_(pointer:fine)]:flex">
                        <div className="text-[11px] font-medium text-white/80 num">
                          {[item.year, item.episodesCount ? `${item.episodesCount} 集` : ''].filter(Boolean).join(' · ')}
                        </div>
                        <h3 className="mt-0.5 line-clamp-2 text-[14px] font-semibold leading-snug">{item.title}</h3>
                        {(item.overview || item.subtitle) && (
                          <p className="mt-1 line-clamp-2 text-[11px] leading-relaxed text-white/75">
                            {item.overview || item.subtitle}
                          </p>
                        )}
                        <div className="mt-2.5 flex items-center justify-between gap-1.5">
                          <button
                            type="button"
                            aria-label={`搜资源 ${item.title}`}
                            title="搜索该片网盘与磁力资源"
                            onClick={() => onSearchResourcesForTitle(item.title)}
                            className="inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-lg bg-white/15 text-white transition-colors hover:bg-white/30"
                          >
                            <IconSearch className="h-3.5 w-3.5" />
                          </button>
                          <div className="flex items-center gap-1.5">
                            {!existing && (
                              <button
                                type="button"
                                disabled={Boolean(busyKey)}
                                aria-label={`配置 ${item.title}`}
                                title="调整保存网盘与规则后订阅"
                                onClick={() => void handleConfigure(item, k)}
                                className="inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-lg bg-white/15 text-white transition-colors hover:bg-white/30 disabled:opacity-50"
                              >
                                <IconEdit className="h-3.5 w-3.5" />
                              </button>
                            )}
                            {existing ? (
                              <button
                                type="button"
                                onClick={() => onOpenExisting(existing)}
                                className="inline-flex h-8 items-center rounded-lg bg-white/90 px-2.5 text-[11.5px] font-semibold text-slate-900 transition-colors hover:bg-white"
                              >
                                查看订阅
                              </button>
                            ) : (
                              <button
                                type="button"
                                disabled={Boolean(busyKey)}
                                onClick={() => void handleQuickSub(item, k)}
                                className="inline-flex h-8 items-center gap-1 rounded-lg bg-primary px-2.5 text-[11.5px] font-semibold text-primary-foreground transition-opacity hover:opacity-90 disabled:opacity-55"
                              >
                                {isBusy ? <IconRefresh className="h-3 w-3 animate-spin" /> : <IconPlus className="h-3 w-3" />}
                                {isBusy ? '处理中' : '一键订阅'}
                              </button>
                            )}
                          </div>
                        </div>
                      </div>
                    </div>

                    {/* Minimal Caption + Touch-friendly Action Bar */}
                    <div className="flex flex-1 flex-col gap-2 p-2.5">
                      <div className="min-w-0 flex-1">
                        <div className="truncate text-[13px] font-semibold text-foreground" title={item.title}>
                          {item.title}
                        </div>
                        <div className="mt-0.5 flex items-center justify-between gap-1 text-[11.5px] text-muted-foreground num">
                          <span className="truncate">{[item.year, item.episodesCount ? `${item.episodesCount}集` : ''].filter(Boolean).join(' · ') || (SOURCE_LABEL[item.provider] || item.provider)}</span>
                        </div>
                      </div>
                      <div className="flex items-center gap-1 [@media(hover:hover)_and_(pointer:fine)]:hidden">
                        <KButton
                          variant="outline"
                          size="sm"
                          aria-label={`移动端搜资源 ${item.title}`}
                          className="h-7 rounded-lg px-2"
                          onClick={() => onSearchResourcesForTitle(item.title)}
                        >
                          <IconSearch className="h-3 w-3" />
                        </KButton>
                        {existing ? (
                          <KButton variant="outline" size="sm" className="h-7 flex-1 rounded-lg text-[11.5px]" onClick={() => onOpenExisting(existing)}>
                            查看
                          </KButton>
                        ) : (
                          <>
                            <KButton variant="primary" size="sm" disabled={Boolean(busyKey)} className="h-7 flex-1 rounded-lg px-2 text-[11.5px]" onClick={() => void handleQuickSub(item, k)}>
                              {isBusy ? '处理中' : '订阅'}
                            </KButton>
                            <KButton variant="outline" size="sm" disabled={Boolean(busyKey)} aria-label={`配置 ${item.title}`} className="h-7 rounded-lg px-2" onClick={() => void handleConfigure(item, k)}>
                              <IconEdit className="h-3 w-3" />
                            </KButton>
                          </>
                        )}
                      </div>
                    </div>
                  </article>
                )
              })}
            </div>
          )}
        </>
      )}

      {/* ---------------- RESOURCE MODE (MoviePilot resource.vue + TorrentFilterBar) ---------------- */}
      {mode === 'resource' && (
        <>
          {/* Compact Target Cloud Storage Bar */}
          <div className="soft-card grid grid-cols-1 gap-2.5 p-3 sm:grid-cols-[220px_minmax(0,1fr)]">
            <KSelect
              aria-label="转存目标网盘"
              className="h-9 rounded-lg"
              value={cloudStorages.some(s => s.id === targetStorageId) ? targetStorageId : '__none__'}
              onValueChange={v => setTargetStorageId(v === '__none__' ? '' : v)}
              options={
                hasCloudStorage
                  ? cloudStorages.map(s => ({ value: s.id, label: s.name }))
                  : [{ value: '__none__', label: '暂无可用网盘' }]
              }
            />
            <KPathInput
              aria-label="资源保存目录"
              className="h-9 rounded-lg font-mono text-[12.5px]"
              value={targetDstPath}
              onChange={setTargetDstPath}
              storageId={cloudStorages.some(s => s.id === targetStorageId) ? targetStorageId : ''}
              scene="subscription"
              placeholder="/电影/"
            />
          </div>

          {/* MoviePilot Signature Streaming Progress Card */}
          {(resSearching || resSearched) && (
            <div className="soft-card space-y-3 p-4">
              <div className="flex flex-wrap items-center justify-between gap-3">
                <div className="flex min-w-0 items-center gap-3">
                  <div
                    className={cn(
                      'flex h-10 w-10 shrink-0 items-center justify-center rounded-full',
                      resSearching ? 'bg-primary-soft' : resCandidates.length > 0 ? 'bg-[hsl(var(--success-soft))]' : 'bg-subtle',
                    )}
                  >
                    {resSearching ? (
                      <IconRefresh className="h-5 w-5 animate-spin primary-text" />
                    ) : (
                      <IconCheck className={cn('h-5 w-5', resCandidates.length > 0 ? 'success-text' : 'text-muted-foreground')} />
                    )}
                  </div>
                  <div className="min-w-0 space-y-1">
                    <div className="text-[14px] font-medium text-foreground num">
                      {resSearching
                        ? `正在搜索资源站点 ${resDoneCount} / ${resTotalProviders || '…'} · 已命中 ${resCandidates.length} 条`
                        : `已完成 ${resDoneCount}/${resTotalProviders} 个站点 · 命中 ${resCandidates.length} 条`}
                    </div>
                    <div className="flex flex-wrap items-center gap-1.5">
                      {activeKw && (
                        <span className="rounded-md bg-subtle px-2 py-0.5 text-[11.5px] text-muted-foreground">
                          关键词：{activeKw}
                        </span>
                      )}
                      {resProviders.map(p => (
                        <span
                          key={p.id}
                          title={p.error || `${p.name} · ${p.elapsedMs}ms`}
                          className={cn(
                            'inline-flex items-center gap-1 rounded-md border px-2 py-0.5 text-[11px] num',
                            p.status === 'pending' && 'border-border bg-card text-muted-foreground',
                            p.status === 'done' && p.count > 0 && 'border-[hsl(var(--success)/0.35)] bg-[hsl(var(--success-soft))] success-text',
                            p.status === 'done' && p.count === 0 && 'border-border bg-subtle text-muted-foreground',
                            p.status === 'error' && 'border-[hsl(var(--warning)/0.35)] bg-[hsl(var(--warning-soft))] warning-text',
                          )}
                        >
                          {p.status === 'pending' && <IconRefresh className="h-3 w-3 animate-spin" />}
                          <span>{p.name}</span>
                          {p.status === 'done' && <span>{p.count}</span>}
                          {p.status === 'error' && <span>异常</span>}
                        </span>
                      ))}
                    </div>
                  </div>
                </div>
                <div className="shrink-0 text-right num">
                  <div className={cn('text-[18px] font-semibold', resSearching ? 'primary-text' : resCandidates.length > 0 ? 'success-text' : 'text-muted-foreground')}>
                    {resTotalProviders > 0 ? `${resPct}%` : resSearching ? '…' : '100%'}
                  </div>
                  <div className="text-[11.5px] text-muted-foreground">{(resElapsedMs / 1000).toFixed(resSearching ? 1 : 2)}s</div>
                </div>
              </div>
              <KProgress
                value={resTotalProviders > 0 ? resPct : 35}
                indeterminate={resSearching && resTotalProviders === 0}
                tone={!resSearching && resCandidates.length > 0 ? 'success' : 'primary'}
              />
            </div>
          )}

          {resError && (
            <div className="rounded-xl border border-[hsl(var(--destructive)/0.3)] bg-[hsl(var(--destructive-soft))] px-4 py-3 text-[13px] destructive-text">
              {resError}
            </div>
          )}

          {/* MoviePilot TorrentFilterBar-style Multi-Dimension Filter Toolbar */}
          {(resSearched || resCandidates.length > 0) && (
            <div className="soft-card flex flex-col gap-3 p-3 lg:flex-row lg:items-center lg:justify-between">
              <div className="flex flex-wrap items-center gap-1.5">
                {([
                  ['all', '全部'],
                  ['share_123', '123分享'],
                  ['share_guangya', '光鸭分享'],
                  ['rapid', '零流量秒传'],
                  ['magnet', '磁力'],
                ] as const).map(([val, lbl]) => (
                  <button
                    key={val}
                    type="button"
                    onClick={() => setKindFilter(val)}
                    className={cn(
                      'pressable inline-flex items-center gap-1 rounded-lg border px-2.5 py-1 text-[12px] font-medium transition-colors num',
                      kindFilter === val
                        ? 'border-primary/60 bg-primary-soft primary-text'
                        : 'border-border bg-card text-muted-foreground hover:text-foreground',
                    )}
                  >
                    <span>{lbl}</span>
                    <span className="opacity-75">{kindCounts[val]}</span>
                  </button>
                ))}
              </div>
              <div className="flex flex-wrap items-center gap-2">
                <div className="w-28">
                  <KSelect
                    aria-label="清晰度筛选"
                    className="h-8 rounded-lg text-[12px]"
                    value={qualityFilter}
                    onValueChange={v => setQualityFilter(v as ResourceQualityFilter)}
                    options={[
                      { value: 'all', label: '全部清晰度' },
                      { value: '0', label: '仅 4K' },
                      { value: '1', label: '1080P' },
                      { value: '2', label: '720P' },
                    ]}
                  />
                </div>
                <div className="w-32">
                  <KSelect
                    aria-label="来源站点筛选"
                    className="h-8 rounded-lg text-[12px]"
                    value={originFilter}
                    onValueChange={setOriginFilter}
                    options={originOptions}
                  />
                </div>
                <div className="w-28">
                  <KSelect
                    aria-label="结果排序"
                    className="h-8 rounded-lg text-[12px]"
                    value={sortOrder}
                    onValueChange={v => setSortOrder(v as ResourceSort)}
                    options={[
                      { value: 'default', label: '默认排序' },
                      { value: 'quality', label: '画质优先' },
                      { value: 'seeds', label: '做种最多' },
                    ]}
                  />
                </div>
                <button
                  type="button"
                  aria-pressed={zhOnlyFilter}
                  onClick={() => setZhOnlyFilter(v => !v)}
                  className={cn(
                    'pressable h-8 rounded-lg border px-2.5 text-[12px] font-medium transition-colors',
                    zhOnlyFilter
                      ? 'border-primary/60 bg-primary-soft primary-text'
                      : 'border-border bg-card text-muted-foreground hover:text-foreground',
                  )}
                >
                  仅中字
                </button>
                {hasActiveResFilter && (
                  <button
                    type="button"
                    onClick={() => {
                      setKindFilter('all')
                      setQualityFilter('all')
                      setOriginFilter('all')
                      setZhOnlyFilter(false)
                      setSortOrder('default')
                    }}
                    className="text-[12px] primary-text hover:underline"
                  >
                    清除筛选
                  </button>
                )}
                <span className="text-[11.5px] text-muted-foreground num">
                  显示 {filteredCandidates.length} / {resCandidates.length}
                </span>
              </div>
            </div>
          )}

          {/* Skeletons while empty & streaming */}
          {resSearching && resCandidates.length === 0 && (
            <div className={cn(viewMode === 'card' ? 'grid grid-cols-1 gap-3 md:grid-cols-2' : 'space-y-2')}>
              {Array.from({ length: 6 }).map((_, i) => (
                <div key={i} className="soft-card space-y-2.5 p-4">
                  <div className="h-4 w-4/5 animate-pulse rounded bg-muted/70" />
                  <div className="flex gap-2">
                    <div className="h-3.5 w-16 animate-pulse rounded bg-muted/50" />
                    <div className="h-3.5 w-12 animate-pulse rounded bg-muted/50" />
                  </div>
                </div>
              ))}
            </div>
          )}

          {!resSearching && !resSearched && resCandidates.length === 0 && (
            <div className="soft-card flex flex-col items-center justify-center gap-2 px-6 py-20 text-center">
              <IconShare className="h-9 w-9 text-muted-foreground/45" />
              <div className="text-[15px] font-medium text-foreground">输入片名或关键词直接搜索资源</div>
              <p className="text-[13px] text-muted-foreground">按站点流式实时返回结果，支持多维筛选、一键转存、秒传或投递云盘离线</p>
            </div>
          )}

          {!resSearching && resSearched && filteredCandidates.length === 0 && !resError && (
            <div className="soft-card flex flex-col items-center justify-center gap-3 px-6 py-16 text-center">
              <div className="text-[15px] font-medium text-foreground">
                {resCandidates.length > 0 ? '当前筛选条件下暂无资源' : '未搜到匹配资源'}
              </div>
              {hasActiveResFilter ? (
                <KButton
                  variant="outline"
                  size="sm"
                  onClick={() => {
                    setKindFilter('all')
                    setQualityFilter('all')
                    setOriginFilter('all')
                    setZhOnlyFilter(false)
                    setSortOrder('default')
                  }}
                >
                  清除筛选条件
                </KButton>
              ) : (
                activeKw && (
                  <KButton variant="outline" size="sm" onClick={() => void runResourceSearch(activeKw)}>
                    <IconRefresh className="h-3.5 w-3.5" /> 重新搜索
                  </KButton>
                )
              )}
            </div>
          )}

          {/* Streamed Results: Card or List view */}
          {filteredCandidates.length > 0 && (
            <div className={cn(viewMode === 'card' ? 'grid grid-cols-1 gap-3 md:grid-cols-2' : 'space-y-2')}>
              {filteredCandidates.map(c => {
                const key = candidateKey(c)
                const isShare = c.kind === 'share_123' || c.kind === 'share_guangya'
                const isRapid = c.kind === 'rapid'
                const isMagnet = c.kind === 'magnet'
                const isActing = actingResKey === key
                const targetInfo = resolveCandidateStorage(c)
                const matchedStorageId = targetInfo.storage?.id || ''
                const isDone = doneResKeys.has(`${matchedStorageId}:${targetDstPath.trim() || '/'}:${key}`)
                const actionTitle = targetInfo.mismatch && targetInfo.requiredLabel
                  ? `需先添加${targetInfo.requiredLabel}`
                  : targetInfo.autoSwitched && targetInfo.storage
                    ? `将自动路由至「${targetInfo.storage.name}」`
                    : targetInfo.storage
                      ? `目标网盘：${targetInfo.storage.name}`
                      : undefined
                return (
                  <div
                    key={key}
                    className={cn(
                      'soft-card anim-acc flex gap-3 p-3.5 transition-colors hover:border-primary/40',
                      viewMode === 'card' ? 'flex-col justify-between' : 'flex-col sm:flex-row sm:items-center sm:justify-between',
                    )}
                  >
                    <div className="min-w-0 flex-1 space-y-1.5">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <span className="break-words text-[13.5px] font-medium leading-snug text-foreground">{c.title}</span>
                        {isRapid && (
                          <span className="rounded bg-[hsl(var(--success-soft))] px-1.5 py-0.5 text-[10.5px] font-medium success-text">
                            零流量秒传
                          </span>
                        )}
                      </div>
                      <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1 text-[11.5px] text-muted-foreground num">
                        <span className="rounded bg-subtle px-1.5 py-0.5 text-foreground/80">{ORIGIN_LABEL[c.origin] || c.origin}</span>
                        <span>{KIND_LABEL[c.kind] || c.kind}</span>
                        <span>{QUALITY_RANK_LABEL[c.qualityRank] || '其他'}</span>
                        {(c.hasZhSub || c.hasChineseSub) && <span className="font-medium success-text">中字</span>}
                        {c.passCode && <span>提取码 {c.passCode}</span>}
                        {c.seeds > 0 && <span>做种 {c.seeds}</span>}
                      </div>
                    </div>
                    <div className={cn('flex shrink-0 flex-wrap items-center gap-1.5', viewMode === 'card' && 'justify-end pt-1')}>
                      <KButton
                        variant="ghost"
                        size="sm"
                        className="h-8 rounded-lg px-2.5 text-[12px]"
                        onClick={() => void copyText(c.url, '已复制资源链接')}
                      >
                        <IconCopy className="h-3.5 w-3.5" /> 复制
                      </KButton>
                      {(isShare || isRapid || isMagnet) && (
                        <KButton
                          variant={isDone ? 'outline' : 'primary'}
                          size="sm"
                          title={actionTitle}
                          disabled={!matchedStorageId || Boolean(actingResKey) || isDone}
                          className="h-8 rounded-lg px-3 text-[12px]"
                          onClick={() => void handleResourceAction(c, key)}
                        >
                          {isActing ? (
                            <IconRefresh className="h-3.5 w-3.5 animate-spin" />
                          ) : isDone ? (
                            <IconCheck className="h-3.5 w-3.5" />
                          ) : isRapid ? (
                            <IconBolt className="h-3.5 w-3.5" />
                          ) : isMagnet ? (
                            <IconCloudDownload className="h-3.5 w-3.5" />
                          ) : (
                            <IconShare className="h-3.5 w-3.5" />
                          )}
                          {isDone
                            ? isRapid
                              ? '已秒传'
                              : isMagnet
                                ? '已投递'
                                : '已转存'
                            : isActing
                              ? '处理中'
                              : targetInfo.mismatch && targetInfo.requiredLabel
                                ? `需添加${targetInfo.requiredLabel}`
                                : isRapid
                                  ? '一键秒传'
                                  : isMagnet
                                    ? '投递离线'
                                    : targetInfo.autoSwitched && targetInfo.storage
                                      ? `转存至 ${targetInfo.storage.name}`
                                      : '一键转存'}
                        </KButton>
                      )}
                    </div>
                  </div>
                )
              })}
            </div>
          )}
        </>
      )}
    </div>
  )
}
