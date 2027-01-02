import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  IconCloudDownload,
  IconRadar,
  IconSearch,
} from '@/components/icons/AppIcons'
import { toast } from 'sonner'
import { useApp } from '@/data/store'
import {
  api,
  type DefaultSubscribeConfig,
  type DiscoveryProviderStatus,
  type FilterRuleGroupItem,
  type SubscriptionCandidateItem,
  type SubscriptionDetailResponse,
  type SubscriptionItem,
  type SubscriptionOfflineJobItem,
  type TGSourceChannelItem,
} from '@/lib/api'
import {
  ConfirmModal,
  KButton,
  KTabs,
} from '@/components/kit/KitPrimitives'
import {
  getCloudStorages,
  isSingleVideoMediaType,
  makeEmptySubForm,
  pickDefaultCloudStorageId,
  subToForm,
  type SubFormState,
} from './subscriptions/constants'
import { SubCard } from './subscriptions/SubCard'
import { SubCalendarView } from './subscriptions/SubCalendarView'
import { SubEditDialog } from './subscriptions/SubEditDialog'
import { SubSearchWorkspace, type SearchMode } from './subscriptions/SubSearchWorkspace'
import { RuleGroupDialog } from './subscriptions/RuleGroupDialog'
import { SubHistoryDialog } from './subscriptions/SubHistoryDialog'
import { SubSearchHeaderBar } from './subscriptions/SubSearchHeaderBar'
import { SubBatchBar, SubListToolbar } from './subscriptions/SubListControls'
import { SubOfflineOverviewTab } from './subscriptions/SubOfflineOverviewTab'
import { SubDetailDialog } from './subscriptions/SubDetailDialog'

const SORT_STORAGE_KEY = 'cirro_sub_sort'
const RECENT_SEARCH_KEY = 'cirro_sub_recent_searches'
const MAX_RECENT_SEARCHES = 5

export function SubscriptionsView() {
  const { subscriptions, setSubscriptions, storages, tasks, storageName, setRoute, setSettingsTab } = useApp()

  const [subTab, setSubTab] = useState<'list' | 'calendar' | 'offline'>('list')
  const [statusFilter, setStatusFilter] = useState<'all' | 'airing' | 'paused' | 'completed'>('all')
  const [typeFilter, setTypeFilter] = useState<string>('all')
  const [keyword, setKeyword] = useState('')
  const [sortBy, setSortBy] = useState<'updated' | 'title' | 'lack' | 'created'>(() => {
    try {
      const v = localStorage.getItem(SORT_STORAGE_KEY)
      if (v === 'updated' || v === 'title' || v === 'lack' || v === 'created') return v
    } catch { /* ignore */ }
    return 'updated'
  })

  // Batch mode
  const [batchMode, setBatchMode] = useState(false)
  const [selectedIds, setSelectedIds] = useState<Set<string>>(new Set())
  const [batchBusy, setBatchBusy] = useState(false)

  // Shared metadata (rule groups, defaults, pluggable providers)
  const [ruleGroups, setRuleGroups] = useState<FilterRuleGroupItem[]>([])
  const [defaultConfigs, setDefaultConfigs] = useState<Record<string, DefaultSubscribeConfig>>({})
  const [defaultConfigsLoaded, setDefaultConfigsLoaded] = useState(false)
  const [providers, setProviders] = useState<DiscoveryProviderStatus[]>([])
  const [rulesOpen, setRulesOpen] = useState(false)
  const [historyOpen, setHistoryOpen] = useState(false)

  const [checkingSubIds, setCheckingSubIds] = useState<Set<string>>(new Set())
  const [pausingSubIds, setPausingSubIds] = useState<Set<string>>(new Set())

  // Offline jobs aggregated across subscriptions
  const [allOfflineJobs, setAllOfflineJobs] = useState<SubscriptionOfflineJobItem[]>([])
  const [loadingOffline, setLoadingOffline] = useState(false)
  const offlineLoadedRef = useRef(false)
  const [retryingJobId, setRetryingJobId] = useState<string | null>(null)
  const detailReqRef = useRef(0)
  const detailSessionRef = useRef(0)
  const offlineReqRef = useRef(0)
  const subTitleMap = useMemo(() => new Map(subscriptions.map(s => [s.id, s.title])), [subscriptions])
  const cloudStorages = useMemo(() => getCloudStorages(storages), [storages])
  const defaultStorageId = useMemo(
    () => pickDefaultCloudStorageId(storages),
    [storages],
  )

  // Create/Edit & Default Template modal
  const [formOpen, setFormOpen] = useState(false)
  const [form, setForm] = useState<SubFormState>(() => makeEmptySubForm(pickDefaultCloudStorageId(storages)))
  const [savingForm, setSavingForm] = useState(false)
  const savingFormRef = useRef(false)

  // Inline full-width MoviePilot-style search workspace + anchored suggestion dropdown
  const [searchActive, setSearchActive] = useState(false)
  const [quickSearchMode, setQuickSearchMode] = useState<SearchMode>('meta')
  const [quickSearchText, setQuickSearchText] = useState('')
  const [searchTrigger, setSearchTrigger] = useState<{ query: string; mode: SearchMode; seq: number }>({
    query: '',
    mode: 'meta',
    seq: 0,
  })
  const [suggestOpen, setSuggestOpen] = useState(false)
  const [recentSearches, setRecentSearches] = useState<string[]>(() => {
    try {
      const raw = localStorage.getItem(RECENT_SEARCH_KEY)
      const parsed = raw ? JSON.parse(raw) : []
      return Array.isArray(parsed) ? parsed.filter((x): x is string => typeof x === 'string' && x.trim().length > 0).slice(0, MAX_RECENT_SEARCHES) : []
    } catch {
      return []
    }
  })
  const searchBoxRef = useRef<HTMLDivElement>(null)
  const searchInputRef = useRef<HTMLInputElement>(null)
  const focusTimerRef = useRef<number | null>(null)
  const mountedRef = useRef(true)
  const pausingSubIdsRef = useRef<Set<string>>(new Set())
  const batchBusyRef = useRef(false)
  const retryingJobRef = useRef(false)

  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
      if (focusTimerRef.current !== null) {
        window.clearTimeout(focusTimerRef.current)
        focusTimerRef.current = null
      }
    }
  }, [])

  const saveRecentSearch = useCallback((kw: string) => {
    const clean = kw.trim()
    if (!clean) return
    setRecentSearches(prev => {
      const next = [clean, ...prev.filter(x => x.toLowerCase() !== clean.toLowerCase())].slice(0, MAX_RECENT_SEARCHES)
      try { localStorage.setItem(RECENT_SEARCH_KEY, JSON.stringify(next)) } catch { /* ignore */ }
      return next
    })
  }, [])

  const removeRecentSearch = useCallback((kw: string) => {
    setRecentSearches(prev => {
      const next = prev.filter(x => x !== kw)
      try { localStorage.setItem(RECENT_SEARCH_KEY, JSON.stringify(next)) } catch { /* ignore */ }
      return next
    })
  }, [])

  const clearRecentSearches = useCallback(() => {
    setRecentSearches([])
    try { localStorage.removeItem(RECENT_SEARCH_KEY) } catch { /* ignore */ }
  }, [])

  useEffect(() => {
    if (!suggestOpen) return
    const onDocClick = (e: MouseEvent) => {
      if (searchBoxRef.current && !searchBoxRef.current.contains(e.target as Node)) {
        setSuggestOpen(false)
      }
    }
    document.addEventListener('mousedown', onDocClick)
    return () => document.removeEventListener('mousedown', onDocClick)
  }, [suggestOpen])

  const matchedSubSuggestions = useMemo(() => {
    const kw = quickSearchText.trim().toLowerCase()
    if (!kw) return []
    return subscriptions
      .filter(s => s.title.toLowerCase().includes(kw) || (s.aliases || []).some(a => a.toLowerCase().includes(kw)))
      .slice(0, 4)
  }, [subscriptions, quickSearchText])

  const showSuggestMenu =
    suggestOpen &&
    ((!quickSearchText.trim() && recentSearches.length > 0) ||
      (Boolean(quickSearchText.trim()) && matchedSubSuggestions.length > 0))

  // Detail modal
  const [detailOpen, setDetailOpen] = useState(false)
  const [detailTab, setDetailTab] = useState<'episodes' | 'candidates' | 'sources' | 'offline'>('episodes')
  const [detailLoading, setDetailLoading] = useState(false)
  const [detailData, setDetailData] = useState<SubscriptionDetailResponse | null>(null)
  const [liveCandidates, setLiveCandidates] = useState<SubscriptionCandidateItem[]>([])
  const prevSubIdsRef = useRef<Set<string>>(new Set())

  // TG channels list (read-only here for SubEditDialog source site chips)
  const [tgChannels, setTgChannels] = useState<TGSourceChannelItem[]>([])

  const [confirmState, setConfirmState] = useState<null | {
    title: string
    desc: string
    confirmText: string
    action: () => void | boolean | Promise<void | boolean>
  }>(null)

  useEffect(() => {
    const anyModalOpen = formOpen || detailOpen || rulesOpen || historyOpen || Boolean(confirmState)
    const onKeyDown = (e: KeyboardEvent) => {
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'k') {
        if (anyModalOpen) return
        e.preventDefault()
        searchInputRef.current?.focus()
        setSuggestOpen(true)
      } else if (e.key === 'Escape' && suggestOpen && !anyModalOpen) {
        setSuggestOpen(false)
        searchInputRef.current?.blur()
      }
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [suggestOpen, formOpen, detailOpen, rulesOpen, historyOpen, confirmState])

  useEffect(() => {
    try { localStorage.setItem(SORT_STORAGE_KEY, sortBy) } catch { /* ignore */ }
  }, [sortBy])

  const reloadSubscriptions = useCallback(async () => {
    try {
      setSubscriptions(await api.listSubscriptions())
    } catch { /* ignore */ }
  }, [setSubscriptions])

  const loadOfflineOverview = useCallback(async () => {
    const reqId = ++offlineReqRef.current
    setLoadingOffline(true)
    try {
      const jobs = await api.listAllSubscriptionOfflineJobs()
      if (offlineReqRef.current !== reqId) return
      const sorted = [...(jobs || [])].sort((a, b) => (b.updatedAt || '').localeCompare(a.updatedAt || ''))
      setAllOfflineJobs(sorted)
      offlineLoadedRef.current = true
    } catch { /* ignore */ } finally {
      if (offlineReqRef.current === reqId) setLoadingOffline(false)
    }
  }, [])

  const loadTGChannels = useCallback(async () => {
    try {
      setTgChannels(await api.listTGChannels(false))
    } catch (e: any) {
      toast.error(`读取 TG 频道池失败：${e.message}`)
    }
  }, [])

  const loadSharedMeta = useCallback(async () => {
    void api.listFilterRuleGroups().then(r => setRuleGroups(r.groups || [])).catch(() => {})
    void api.getDefaultSubscribeConfigs()
      .then(c => {
        setDefaultConfigs(c || {})
        setDefaultConfigsLoaded(true)
      })
      .catch(() => {})
    void api.listDiscoveryProviders().then(p => setProviders(p || [])).catch(() => {})
  }, [])

  useEffect(() => {
    void loadTGChannels()
    void loadSharedMeta()
  }, [loadTGChannels, loadSharedMeta])

  useEffect(() => {
    if (!offlineLoadedRef.current || subTab === 'offline') {
      void loadOfflineOverview()
    }
  }, [subTab, loadOfflineOverview])

  const closeDetail = useCallback(() => {
    detailSessionRef.current += 1
    detailReqRef.current += 1
    setDetailOpen(false)
    setDetailLoading(false)
  }, [])

  const refreshDetail = useCallback(async (subId: string, opts?: { keepLive?: boolean }) => {
    const reqId = ++detailReqRef.current
    setDetailLoading(true)
    try {
      const res = await api.getSubscription(subId)
      if (detailReqRef.current !== reqId) return
      setDetailData(res)
      if (!opts?.keepLive) {
        setLiveCandidates([])
      }
    } catch (e: any) {
      if (detailReqRef.current !== reqId) return
      toast.error(`加载订阅详情失败：${e.message}`)
    } finally {
      if (detailReqRef.current === reqId) setDetailLoading(false)
    }
  }, [])

  const hasActiveAllOffline = useMemo(
    () => allOfflineJobs.some(j => j.status !== 'completed' && j.status !== 'archived' && j.status !== 'failed'),
    [allOfflineJobs],
  )
  useEffect(() => {
    if (subTab !== 'offline' || !hasActiveAllOffline) return
    let alive = true
    const timer = window.setInterval(() => {
      const reqId = ++offlineReqRef.current
      void api.listAllSubscriptionOfflineJobs()
        .then(jobs => {
          if (!alive || offlineReqRef.current !== reqId) return
          const sorted = [...(jobs || [])].sort((a, b) => (b.updatedAt || '').localeCompare(a.updatedAt || ''))
          setAllOfflineJobs(sorted)
        })
        .catch(() => {})
    }, 5000)
    return () => {
      alive = false
      window.clearInterval(timer)
    }
  }, [subTab, hasActiveAllOffline])

  const detailSubId = detailData?.subscription?.id || ''
  const hasActiveDetailOffline = useMemo(
    () => Boolean(detailData?.offlineJobs?.some(j => j.status !== 'completed' && j.status !== 'archived' && j.status !== 'failed')),
    [detailData],
  )
  useEffect(() => {
    if (!detailOpen || detailTab !== 'offline' || !detailSubId || !hasActiveDetailOffline) return
    let alive = true
    let timer: number | null = null
    const schedule = () => {
      timer = window.setTimeout(() => {
        if (!alive) return
        const reqId = ++detailReqRef.current
        void api.getSubscription(detailSubId)
          .then(res => {
            if (!alive || !mountedRef.current || detailReqRef.current !== reqId) return
            setDetailData(res)
          })
          .catch(() => {})
          .finally(() => {
            if (alive && mountedRef.current) schedule()
          })
      }, 5000)
    }
    schedule()
    return () => {
      alive = false
      if (timer !== null) window.clearTimeout(timer)
    }
  }, [detailOpen, detailTab, detailSubId, hasActiveDetailOffline])

  useEffect(() => {
    const curIds = new Set(subscriptions.map(s => s.id))
    if (detailOpen && detailSubId) {
      const found = subscriptions.find(s => s.id === detailSubId)
      if (found) {
        setDetailData(prev => {
          if (!prev || prev.subscription.id !== found.id) return prev
          const cur = prev.subscription
          if (
            found.updatedAt === cur.updatedAt &&
            found.status === cur.status &&
            found.title === cur.title &&
            found.lastError === cur.lastError &&
            found.primaryStorageId === cur.primaryStorageId &&
            found.primaryDstPath === cur.primaryDstPath &&
            found.mediaType === cur.mediaType &&
            found.seasonNum === cur.seasonNum &&
            found.autoMode === cur.autoMode &&
            found.allowUpgrade === cur.allowUpgrade
          ) {
            return prev
          }
          return { ...prev, subscription: found }
        })
      } else if (prevSubIdsRef.current.has(detailSubId)) {
        closeDetail()
        toast.info('该订阅已移除')
      }
    }
    prevSubIdsRef.current = curIds
  }, [subscriptions, detailOpen, detailSubId, closeDetail])

  const openDetail = (s: SubscriptionItem, tab: 'episodes' | 'candidates' | 'sources' | 'offline' = 'episodes') => {
    detailSessionRef.current += 1
    setDetailTab(tab)
    setDetailOpen(true)
    setDetailData({ subscription: s, sources: [], episodes: [], candidates: [], offlineJobs: [] })
    setLiveCandidates([])
    void refreshDetail(s.id)
  }

  const executeSearch = (raw: string, mode: SearchMode = quickSearchMode) => {
    const kw = raw.trim()
    if (kw) saveRecentSearch(kw)
    setQuickSearchText(kw)
    setQuickSearchMode(mode)
    setSearchTrigger(prev => ({ query: kw, mode, seq: prev.seq + 1 }))
    setSearchActive(true)
    setSuggestOpen(false)
  }

  const openCreate = (mode: SearchMode = 'meta') => {
    executeSearch(quickSearchText, mode)
    if (focusTimerRef.current !== null) window.clearTimeout(focusTimerRef.current)
    focusTimerRef.current = window.setTimeout(() => {
      focusTimerRef.current = null
      searchInputRef.current?.focus()
    }, 60)
  }

  const openEdit = (s: SubscriptionItem) => {
    setForm(subToForm(s))
    setFormOpen(true)
  }

  const handleSaveForm = async () => {
    if (savingFormRef.current) return
    if (!form.title.trim()) {
      toast.error('请填写剧名 / 片名')
      return
    }
    if (!form.primaryStorageId || !cloudStorages.some(st => st.id === form.primaryStorageId)) {
      toast.error('请先添加并选择目标云盘（不支持本地存储）')
      return
    }
    if (!form.primaryDstPath.trim()) {
      toast.error('请填写目标云盘保存目录')
      return
    }
    if (form.secondaryStorageId && form.secondaryStorageId === form.primaryStorageId) {
      toast.error('备选云盘不能与目标云盘相同')
      return
    }
    if (form.routingPolicy === 'mirror_both') {
      if (!form.secondaryStorageId || !cloudStorages.some(st => st.id === form.secondaryStorageId)) {
        toast.error('双盘镜像模式必须选择有效的备选云盘')
        return
      }
      if (!form.secondaryDstPath.trim()) {
        toast.error('双盘镜像模式必须填写备选云盘保存路径')
        return
      }
    }
    const dotDotRe = /(^|[/\\])\.\.([/\\]|$)/
    if (dotDotRe.test(form.primaryDstPath.trim()) || dotDotRe.test(form.secondaryDstPath.trim())) {
      toast.error('保存路径不能包含 .. 上级目录引用')
      return
    }
    const incRx = form.includeRegex.trim()
    const excRx = form.excludeRegex.trim()
    if (incRx) {
      try { new RegExp(incRx) } catch { toast.error('包含正则表达式语法有误'); return }
    }
    if (excRx) {
      try { new RegExp(excRx) } catch { toast.error('排除正则表达式语法有误'); return }
    }
    const schedRaw = form.scheduleOverrideJson.trim() || '{}'
    try {
      JSON.parse(schedRaw)
    } catch {
      toast.error('排期覆写 JSON 格式无效')
      return
    }
    const isSingle = isSingleVideoMediaType(form.mediaType)
    const startEp = isSingle ? 1 : Math.max(1, Math.round(Number(form.startEpisode) || 1))
    const totalEp = isSingle ? 0 : Math.max(0, Math.round(Number(form.totalEpisode) || 0))
    if (!isSingle && totalEp > 0 && startEp > totalEp) {
      toast.error('起始集数不能大于总集数')
      return
    }
    const yearRaw = String(form.year || '').trim()
    const yearNum = yearRaw === '' ? 0 : Number(yearRaw)
    if (!Number.isFinite(yearNum) || !Number.isInteger(yearNum) || yearNum < 0) {
      toast.error('年份须为非负整数')
      return
    }
    const tmdbRaw = String(form.tmdbId || '').trim()
    const tmdbNum = tmdbRaw === '' ? 0 : Number(tmdbRaw)
    if (!Number.isFinite(tmdbNum) || !Number.isInteger(tmdbNum) || tmdbNum < 0) {
      toast.error('TMDB ID 须为非负整数')
      return
    }
    const bgmRaw = String(form.bgmId || '').trim()
    const bgmNum = bgmRaw === '' ? 0 : Number(bgmRaw)
    if (!Number.isFinite(bgmNum) || !Number.isInteger(bgmNum) || bgmNum < 0) {
      toast.error('Bangumi ID 须为非负整数')
      return
    }
    let seasonNum = 0
    if (!isSingle) {
      const sRaw = String(form.seasonNum ?? '').trim()
      const sParsed = sRaw === '' ? 1 : Number(sRaw)
      if (!Number.isFinite(sParsed) || !Number.isInteger(sParsed) || sParsed < 0) {
        toast.error('季数须为大于等于 0 的整数（S00 表示特别篇）')
        return
      }
      seasonNum = sParsed
    }
    const payload: Partial<SubscriptionItem> & { syncSchedule?: boolean } = {
      ...(form.id ? { id: form.id } : {}),
      title: form.title.trim(),
      aliases: form.aliasesText.split(/[,，]/).map(x => x.trim()).filter(Boolean),
      mediaType: form.mediaType,
      year: yearNum,
      seasonNum,
      tmdbId: tmdbNum,
      bgmId: bgmNum,
      doubanId: form.doubanId.trim(),
      posterUrl: form.posterUrl.trim(),
      backdropUrl: form.backdropUrl.trim(),
      voteAverage: Number(form.voteAverage) || 0,
      overview: form.overview.trim(),
      keyword: form.keyword.trim(),
      quality: form.quality,
      resolution: form.resolution,
      effect: form.effect,
      includeRegex: form.includeRegex.trim(),
      excludeRegex: form.excludeRegex.trim(),
      filterGroupIds: form.filterGroupIds,
      customWords: form.customWords,
      sourceSites: form.sourceSites,
      startEpisode: startEp,
      totalEpisode: totalEp,
      manualTotalEpisode: form.manualTotalEpisode,
      episodeGroup: form.episodeGroup,
      searchIntervalHours: Math.max(0, Math.min(8760, Math.round(Number(form.searchIntervalHours) || 0))),
      primaryStorageId: form.primaryStorageId,
      primaryDstPath: form.primaryDstPath.trim(),
      secondaryStorageId: cloudStorages.some(st => st.id === form.secondaryStorageId) ? form.secondaryStorageId : '',
      secondaryDstPath: form.secondaryDstPath.trim(),
      routingPolicy: form.routingPolicy,
      linkedPipelineId: form.linkedPipelineId,
      autoMode: form.autoMode,
      zhOnly: form.zhOnly,
      minQuality: form.minQuality,
      minSeeds: Math.max(0, Math.round(Number(form.minSeeds) || 0)),
      allowUpgrade: form.allowUpgrade,
      bestVersionFull: form.bestVersionFull,
      scheduleOverrideJson: schedRaw,
      syncSchedule: !form.id && form.syncSchedule,
    }
    savingFormRef.current = true
    setSavingForm(true)
    try {
      if (form.id) {
        const res = await api.updateSubscription(form.id, payload)
        if (!mountedRef.current) return
        setSubscriptions(prev => prev.map(x => (x.id === form.id ? res.subscription : x)))
        toast.success(`已保存「${res.subscription.title}」`)
      } else {
        const res = await api.createSubscription(payload)
        if (!mountedRef.current) return
        setSubscriptions(prev => (prev.some(x => x.id === res.subscription.id) ? prev : [res.subscription, ...prev]))
        setSearchActive(false)
        toast.success(`已创建订阅「${res.subscription.title}」`)
      }
      setFormOpen(false)
    } catch (e: any) {
      if (mountedRef.current) toast.error(e.message)
    } finally {
      savingFormRef.current = false
      if (mountedRef.current) setSavingForm(false)
    }
  }

  const detailOpenRef = useRef(detailOpen)
  const detailSubIdRef = useRef<string | undefined>(detailData?.subscription.id)
  const checkingSubIdsRef = useRef<Set<string>>(new Set())
  detailOpenRef.current = detailOpen
  detailSubIdRef.current = detailData?.subscription.id

  const handleCheckNow = async (s: SubscriptionItem) => {
    if (checkingSubIdsRef.current.has(s.id)) return
    checkingSubIdsRef.current.add(s.id)
    setCheckingSubIds(prev => new Set(prev).add(s.id))
    const session = detailSessionRef.current
    try {
      const sum = await api.checkSubscriptionNow(s.id)
      if (!mountedRef.current) return
      await reloadSubscriptions()
      if (!mountedRef.current) return
      toast.success(`「${s.title}」检查完成：对账 ${sum.reconciled} · 候选 ${sum.newCandidates} · 自动 ${sum.autoExecuted}`)
      if (detailOpenRef.current && detailSessionRef.current === session && detailSubIdRef.current === s.id) {
        await refreshDetail(s.id)
      }
    } catch (e: any) {
      if (mountedRef.current) toast.error(`检查失败：${e.message}`)
    } finally {
      checkingSubIdsRef.current.delete(s.id)
      if (mountedRef.current) {
        setCheckingSubIds(prev => {
          const next = new Set(prev)
          next.delete(s.id)
          return next
        })
      }
    }
  }

  const handleTogglePause = async (s: SubscriptionItem) => {
    if (pausingSubIdsRef.current.has(s.id)) return
    pausingSubIdsRef.current.add(s.id)
    setPausingSubIds(prev => new Set(prev).add(s.id))
    try {
      const updated = s.status === 'paused' ? await api.resumeSubscription(s.id) : await api.pauseSubscription(s.id)
      if (!mountedRef.current) return
      setSubscriptions(prev => prev.map(x => (x.id === s.id ? updated : x)))
      toast.success(updated.status === 'paused' ? `已暂停「${s.title}」` : `已恢复「${s.title}」`)
    } catch (e: any) {
      if (mountedRef.current) toast.error(e.message)
    } finally {
      pausingSubIdsRef.current.delete(s.id)
      if (mountedRef.current) {
        setPausingSubIds(prev => {
          const next = new Set(prev)
          next.delete(s.id)
          return next
        })
      }
    }
  }

  const handleResetSub = (s: SubscriptionItem) => {
    setConfirmState({
      title: `重置订阅「${s.title}」进度`,
      desc: '将清空分集落盘状态与洗版优先级并重新按最新规则追更，保留所有筛选规则、规则组与已绑定原来源。',
      confirmText: '确认重置',
      action: async () => {
        const updated = await api.resetSubscription(s.id)
        setSubscriptions(prev => prev.map(x => (x.id === s.id ? updated : x)))
        toast.success(`已重置「${s.title}」进度`)
      },
    })
  }

  const handleArchiveSub = (s: SubscriptionItem) => {
    setConfirmState({
      title: `归档订阅「${s.title}」至历史`,
      desc: '将把当前订阅与筛选快照存入「订阅历史」并从追更列表移出（不会删除云盘文件），随时可在历史中一键重新订阅。',
      confirmText: '确认归档',
      action: async () => {
        await api.completeSubscription(s.id, true)
        setSubscriptions(prev => prev.filter(x => x.id !== s.id))
        toast.success(`已归档「${s.title}」到历史记录`)
      },
    })
  }

  const handleDeleteSub = (s: SubscriptionItem) => {
    setConfirmState({
      title: `删除订阅「${s.title}」`,
      desc: '仅删除订阅记录，不会删除云盘内已转存/离线/秒传的影视文件。',
      confirmText: '确认删除',
      action: async () => {
        await api.deleteSubscription(s.id)
        setSubscriptions(prev => prev.filter(x => x.id !== s.id))
        toast.success(`已删除订阅「${s.title}」`)
      },
    })
  }

  const handleBatchAction = async (action: 'pause' | 'resume' | 'delete' | 'check') => {
    const ids = Array.from(selectedIds)
    if (ids.length === 0) return
    const exec = async (): Promise<boolean> => {
      if (batchBusyRef.current) return false
      batchBusyRef.current = true
      setBatchBusy(true)
      try {
        const res = await api.batchSubscriptions(ids, action)
        if (!mountedRef.current) return true
        await reloadSubscriptions()
        if (!mountedRef.current) return true
        setSelectedIds(new Set())
        setBatchMode(false)
        toast.success(`批量操作完成：成功 ${res.ok}${res.failed > 0 ? ` · 失败 ${res.failed}` : ''}`)
        return true
      } catch (e: any) {
        if (mountedRef.current) toast.error(e.message)
        return false
      } finally {
        batchBusyRef.current = false
        if (mountedRef.current) setBatchBusy(false)
      }
    }
    if (action === 'delete') {
      setConfirmState({
        title: `批量删除 ${ids.length} 条订阅`,
        desc: '仅删除订阅记录，不会影响云盘内已落盘的影视文件。',
        confirmText: '确认批量删除',
        action: exec,
      })
      return
    }
    await exec()
  }

  const handleRetryJob = async (jobId: string) => {
    if (retryingJobRef.current) return
    retryingJobRef.current = true
    const session = detailSessionRef.current
    const subId = detailSubIdRef.current
    setRetryingJobId(jobId)
    try {
      await api.retryOfflineJob(jobId)
      if (!mountedRef.current) return
      toast.success('已重新提交云盘离线任务')
      await loadOfflineOverview()
      if (mountedRef.current && detailOpenRef.current && detailSessionRef.current === session && subId) await refreshDetail(subId)
    } catch (e: any) {
      if (mountedRef.current) toast.error(`重试失败：${e.message}`)
    } finally {
      retryingJobRef.current = false
      if (mountedRef.current) setRetryingJobId(null)
    }
  }

  const filteredSubs = useMemo(() => {
    const kw = keyword.trim().toLowerCase()
    const list = subscriptions.filter(s => {
      if (statusFilter !== 'all' && s.status !== statusFilter) return false
      if (typeFilter !== 'all' && s.mediaType !== typeFilter) return false
      if (!kw) return true
      if (s.title.toLowerCase().includes(kw)) return true
      return (s.aliases || []).some(a => a.toLowerCase().includes(kw))
    })
    return list.slice().sort((a, b) => {
      if (sortBy === 'title') return a.title.localeCompare(b.title, 'zh-CN')
      if (sortBy === 'lack') return (b.lackEpisode || 0) - (a.lackEpisode || 0)
      if (sortBy === 'created') return (b.createdAt || '').localeCompare(a.createdAt || '')
      return (b.updatedAt || '').localeCompare(a.updatedAt || '')
    })
  }, [subscriptions, statusFilter, typeFilter, keyword, sortBy])

  useEffect(() => {
    const visible = new Set(filteredSubs.map(s => s.id))
    setSelectedIds(prev => {
      if (prev.size === 0) return prev
      let changed = false
      const next = new Set<string>()
      for (const id of prev) {
        if (visible.has(id)) next.add(id)
        else changed = true
      }
      return changed ? next : prev
    })
  }, [filteredSubs])

  const activeOfflineJobs = useMemo(
    () => allOfflineJobs.filter(j => j.status === 'pending' || j.status === 'running'),
    [allOfflineJobs],
  )

  const mergedCandidates = useMemo(() => {
    if (!detailData) return []
    const seen = new Set<string>()
    const out: Array<SubscriptionCandidateItem & { __isLive?: boolean }> = []
    for (const c of detailData.candidates) {
      const key = c.fingerprint || `${c.kind}:${c.url}`
      if (key) seen.add(key)
      out.push({ ...c, __isLive: false })
    }
    for (const c of liveCandidates) {
      const key = c.fingerprint || `${c.kind}:${c.url}`
      if (key && seen.has(key)) continue
      if (key) seen.add(key)
      out.push({ ...c, id: '', status: 'pending_approval', __isLive: true })
    }
    return out
  }, [detailData, liveCandidates])

  const toggleSelectId = (id: string) => {
    setSelectedIds(prev => {
      const next = new Set(prev)
      if (next.has(id)) next.delete(id)
      else next.add(id)
      return next
    })
  }

  return (
    <div className="space-y-5">
      <SubSearchHeaderBar
        searchBoxRef={searchBoxRef}
        searchInputRef={searchInputRef}
        quickSearchMode={quickSearchMode}
        setQuickSearchMode={setQuickSearchMode}
        quickSearchText={quickSearchText}
        setQuickSearchText={setQuickSearchText}
        searchActive={searchActive}
        subTab={subTab}
        hasSubs={subscriptions.length > 0}
        batchMode={batchMode}
        showSuggestMenu={showSuggestMenu}
        setSuggestOpen={setSuggestOpen}
        recentSearches={recentSearches}
        matchedSubSuggestions={matchedSubSuggestions}
        defaultConfigs={defaultConfigs}
        onExecuteSearch={executeSearch}
        onRemoveRecent={removeRecentSearch}
        onClearRecent={clearRecentSearches}
        onOpenDetail={openDetail}
        onToggleBatch={() => {
          setBatchMode(v => !v)
          setSelectedIds(new Set())
        }}
        onOpenHistory={() => setHistoryOpen(true)}
        onOpenSettings={() => { setRoute('settings'); setSettingsTab('subscription') }}
      />

      {searchActive ? (
        <SubSearchWorkspace
          query={searchTrigger.query}
          mode={searchTrigger.mode}
          triggerSeq={searchTrigger.seq}
          existingSubs={subscriptions}
          cloudStorages={cloudStorages}
          defaultStorageId={defaultStorageId}
          defaultConfigs={defaultConfigs}
          onBack={() => setSearchActive(false)}
          onSearchResourcesForTitle={title => executeSearch(title, 'resource')}
          onQuickSubscribed={async sub => {
            setSubscriptions(prev => (prev.some(x => x.id === sub.id) ? prev : [sub, ...prev]))
            await reloadSubscriptions()
            setSearchActive(false)
          }}
          onOpenConfigure={pf => {
            setForm(pf)
            setFormOpen(true)
          }}
          onOpenExisting={sub => openDetail(sub, 'episodes')}
          onGoAddStorage={() => {
            setRoute('settings')
            setSettingsTab('storage')
          }}
        />
      ) : (
        <>
      {activeOfflineJobs.length > 0 && subTab !== 'offline' && (
        <button
          type="button"
          onClick={() => setSubTab('offline')}
          className="soft-card flex w-full items-center justify-between gap-3 px-4 py-2.5 text-left transition-colors hover:bg-subtle/60"
        >
          <div className="flex items-center gap-2 text-[13px]">
            <IconCloudDownload className="h-4 w-4 primary-text" />
            <span className="font-medium text-foreground num">{activeOfflineJobs.length} 个离线任务进行中</span>
          </div>
          <span className="text-[12px] primary-text">查看 →</span>
        </button>
      )}

      {/* Minimal Underline Tabs & Filter Controls */}
      <div className="flex flex-wrap items-end justify-between gap-3">
        <KTabs
          variant="underline"
          value={subTab}
          onValueChange={v => {
            const next = v as 'list' | 'calendar' | 'offline'
            setSubTab(next)
            if (next !== 'list') {
              setBatchMode(false)
              setSelectedIds(new Set())
            }
          }}
          layoutId="sub-main-tabs"
          items={[
            { value: 'list', label: '追更', ...(subscriptions.length > 0 ? { count: subscriptions.length } : {}) },
            { value: 'calendar', label: '日历' },
            { value: 'offline', label: '离线', ...(allOfflineJobs.length > 0 ? { count: allOfflineJobs.length } : {}) },
          ]}
        />
        {subTab === 'list' && subscriptions.length > 0 && (
          <SubListToolbar
            typeFilter={typeFilter}
            setTypeFilter={setTypeFilter}
            statusFilter={statusFilter}
            setStatusFilter={setStatusFilter}
            sortBy={sortBy}
            setSortBy={setSortBy}
            keyword={keyword}
            setKeyword={setKeyword}
            defaultConfigs={defaultConfigs}
          />
        )}
      </div>

      {/* Batch Action Bar */}
      {subTab === 'list' && batchMode && (
        <SubBatchBar
          selectedCount={selectedIds.size}
          totalCount={filteredSubs.length}
          allSelected={filteredSubs.length > 0 && filteredSubs.every(s => selectedIds.has(s.id))}
          busy={batchBusy}
          onToggleAll={checked => {
            if (checked) setSelectedIds(new Set(filteredSubs.map(s => s.id)))
            else setSelectedIds(new Set())
          }}
          onBatchAction={action => void handleBatchAction(action)}
        />
      )}

      {/* Tab 1: Poster Cards Grid */}
      {subTab === 'list' && (
        filteredSubs.length === 0 ? (
          <div className="soft-card flex flex-col items-center justify-center gap-3 px-6 py-20 text-center">
            <div className="grid h-12 w-12 place-items-center rounded-2xl bg-primary-soft/80 primary-text">
              <IconRadar className="h-6 w-6" />
            </div>
            <div className="text-[15px] font-semibold text-foreground">暂无订阅</div>
            <p className="text-[13px] text-muted-foreground">默认按元数据搜索订阅，也可切换资源直接转存、秒传或离线</p>
            <KButton variant="outline" size="sm" className="mt-1" onClick={() => openCreate('meta')}>
              <IconSearch className="h-3.5 w-3.5" /> 搜索入库
            </KButton>
          </div>
        ) : (
          <div className="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-3">
            {filteredSubs.map(s => (
              <SubCard
                key={s.id}
                item={s}
                defaultConfigs={defaultConfigs}
                storageName={storageName}
                batchMode={batchMode}
                selected={selectedIds.has(s.id)}
                checking={checkingSubIds.has(s.id)}
                pausing={pausingSubIds.has(s.id)}
                onToggleSelect={() => toggleSelectId(s.id)}
                onOpenDetail={() => openDetail(s, 'episodes')}
                onCheckNow={() => void handleCheckNow(s)}
                onTogglePause={() => void handleTogglePause(s)}
                onEdit={() => openEdit(s)}
                onReset={() => handleResetSub(s)}
                onArchive={() => handleArchiveSub(s)}
                onDelete={() => handleDeleteSub(s)}
              />
            ))}
          </div>
        )
      )}

      {/* Tab 2: Calendar */}
      {subTab === 'calendar' && (
        <SubCalendarView
          subscriptions={subscriptions}
          defaultConfigs={defaultConfigs}
          storageName={storageName}
          onOpenDetail={(s, tab) => openDetail(s, tab)}
        />
      )}

      {/* Tab 3: Offline Jobs */}
      {subTab === 'offline' && (
        <SubOfflineOverviewTab
          jobs={allOfflineJobs}
          loading={loadingOffline}
          subTitleMap={subTitleMap}
          retryingJobId={retryingJobId}
          onRefresh={() => void loadOfflineOverview()}
          onRetry={id => void handleRetryJob(id)}
        />
      )}
        </>
      )}

      {/* Create / Edit Dialog */}
      <SubEditDialog
        open={formOpen}
        onOpenChange={setFormOpen}
        mode="subscription"
        form={form}
        setForm={setForm}
        storages={cloudStorages}
        tasks={tasks}
        ruleGroups={ruleGroups}
        providers={providers}
        tgChannels={tgChannels}
        saving={savingForm}
        onSave={handleSaveForm}
        onOpenRuleGroups={() => setRulesOpen(true)}
        defaultStorageId={defaultStorageId}
        defaultConfigs={defaultConfigs}
        defaultConfigsLoaded={defaultConfigsLoaded}
        onSaveDefaults={undefined}
        onGoAddStorage={() => {
          setFormOpen(false)
          setRoute('settings')
          setSettingsTab('storage')
        }}
      />

      {/* Visual Filter Rule Groups Manager */}
      <RuleGroupDialog
        open={rulesOpen}
        onOpenChange={setRulesOpen}
        defaultConfigs={defaultConfigs}
        onChanged={groups => {
          setRuleGroups(groups)
          const validIds = new Set(groups.map(g => g.id))
          setForm(prev => {
            if (!prev.filterGroupIds.some(id => !validIds.has(id))) return prev
            return { ...prev, filterGroupIds: prev.filterGroupIds.filter(id => validIds.has(id)) }
          })
        }}
      />

      {/* Subscription History Archive Dialog */}
      <SubHistoryDialog
        open={historyOpen}
        onOpenChange={setHistoryOpen}
        defaultConfigs={defaultConfigs}
        onResubscribed={reloadSubscriptions}
      />

      <SubDetailDialog
        open={detailOpen}
        detailData={detailData}
        detailTab={detailTab}
        setDetailTab={setDetailTab}
        detailLoading={detailLoading}
        mergedCandidates={mergedCandidates}
        defaultConfigs={defaultConfigs}
        storageName={storageName}
        checking={Boolean(detailData && checkingSubIds.has(detailData.subscription.id))}
        retryingJobId={retryingJobId}
        sessionRef={detailSessionRef}
        onClose={closeDetail}
        onEdit={openEdit}
        onCheckNow={s => void handleCheckNow(s)}
        onRetryJob={id => void handleRetryJob(id)}
        onRefreshDetail={refreshDetail}
        onReloadSubs={reloadSubscriptions}
        onLiveCandidatesChange={setLiveCandidates}
      />

      <ConfirmModal
        open={Boolean(confirmState)}
        title={confirmState?.title || ''}
        desc={confirmState?.desc || ''}
        confirmText={confirmState?.confirmText || '确认'}
        danger
        onCancel={() => setConfirmState(null)}
        onConfirm={async () => {
          const fn = confirmState?.action
          if (fn) {
            try {
              const res = await fn()
              if (res === false) return
            } catch (e: any) {
              toast.error(e.message)
              return
            }
          }
          setConfirmState(null)
        }}
      />
    </div>
  )
}
