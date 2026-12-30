import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  IconBolt,
  IconCheck,
  IconClose,
  IconCloudDownload,
  IconEdit,
  IconLink,
  IconPause,
  IconPlay,
  IconRadar,
  IconRefresh,
  IconSearch,
  IconSettings,
  IconShare,
  IconTasks,
  IconTrash,
  IconTrigger,
  IconWarning,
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
  type SubscriptionSourceItem,
  type TGSourceChannelItem,
} from '@/lib/api'
import {
  ConfirmModal,
  KButton,
  KCheckbox,
  KDialog,
  KInput,
  KProgress,
  KSelect,
  KTabs,
  StatusText,
} from '@/components/kit/KitPrimitives'
import { cn, copyText } from '@/lib/utils'
import {
  CAND_STATUS_LABEL,
  EP_STATUS_STYLE,
  KIND_LABEL,
  MEDIA_TYPE_LABEL,
  ORIGIN_LABEL,
  PROVIDER_LABEL,
  QUALITY_RANK_LABEL,
  SOURCE_STATUS_LABEL,
  SOURCE_TYPE_LABEL,
  WINDOW_STATE_LABEL,
  applyDefaultConfigToForm,
  fmtShortTime,
  getCloudStorages,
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

const SORT_STORAGE_KEY = 'cirro_sub_sort'
const RECENT_SEARCH_KEY = 'cirro_sub_recent_searches'
const MAX_RECENT_SEARCHES = 5

export function SubscriptionsView() {
  const { subscriptions, setSubscriptions, storages, tasks, storageName, backendOnline, setRoute, setSettingsTab } = useApp()

  const [subTab, setSubTab] = useState<'list' | 'calendar' | 'offline'>('list')
  const [statusFilter, setStatusFilter] = useState<'all' | 'airing' | 'paused' | 'completed'>('all')
  const [typeFilter, setTypeFilter] = useState<'all' | 'tv' | 'anime' | 'variety' | 'movie'>('all')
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
  const [providers, setProviders] = useState<DiscoveryProviderStatus[]>([])
  const [rulesOpen, setRulesOpen] = useState(false)
  const [historyOpen, setHistoryOpen] = useState(false)

  const [checkingSubIds, setCheckingSubIds] = useState<Set<string>>(new Set())
  const [pausingSubIds, setPausingSubIds] = useState<Set<string>>(new Set())

  // Offline jobs aggregated across subscriptions
  const [allOfflineJobs, setAllOfflineJobs] = useState<Array<SubscriptionOfflineJobItem & { subTitle: string }>>([])
  const [loadingOffline, setLoadingOffline] = useState(false)
  const offlineLoadedRef = useRef(false)
  const [retryingJobId, setRetryingJobId] = useState<string | null>(null)
  const [submittingCandKey, setSubmittingCandKey] = useState<string | null>(null)
  const [unbindingSrcId, setUnbindingSrcId] = useState<string | null>(null)
  const detailReqRef = useRef(0)
  const detailSessionRef = useRef(0)
  const subTitleMap = useMemo(() => new Map(subscriptions.map(s => [s.id, s.title])), [subscriptions])
  const cloudStorages = useMemo(() => getCloudStorages(storages), [storages])
  const defaultStorageId = useMemo(
    () => pickDefaultCloudStorageId(storages),
    [storages],
  )

  // Create/Edit & Default Template modal
  const [editMode, setEditMode] = useState<'subscription' | 'default'>('subscription')
  const [formOpen, setFormOpen] = useState(false)
  const [form, setForm] = useState<SubFormState>(() => makeEmptySubForm(pickDefaultCloudStorageId(storages)))
  const [savingForm, setSavingForm] = useState(false)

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
    const onKeyDown = (e: KeyboardEvent) => {
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'k') {
        e.preventDefault()
        searchInputRef.current?.focus()
        setSuggestOpen(true)
      } else if (e.key === 'Escape' && suggestOpen) {
        setSuggestOpen(false)
        searchInputRef.current?.blur()
      }
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [suggestOpen])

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
  const [refreshingSchedule, setRefreshingSchedule] = useState(false)
  const [searchingSources, setSearchingSources] = useState(false)
  const [liveCandidates, setLiveCandidates] = useState<SubscriptionCandidateItem[]>([])
  const [executedLiveKeys, setExecutedLiveKeys] = useState<Set<string>>(new Set())
  const [busyCandIds, setBusyCandIds] = useState<Set<string>>(new Set())
  const prevSubIdsRef = useRef<Set<string>>(new Set())

  // Bind source mini-form inside detail modal
  const [bindType, setBindType] = useState('share_123')
  const [bindUrl, setBindUrl] = useState('')
  const [bindPass, setBindPass] = useState('')
  const [bindLabel, setBindLabel] = useState('')
  const [bindingSrc, setBindingSrc] = useState(false)

  // TG channels list (read-only here for SubEditDialog source site chips)
  const [tgChannels, setTgChannels] = useState<TGSourceChannelItem[]>([])

  const [confirmState, setConfirmState] = useState<null | {
    title: string
    desc: string
    confirmText: string
    action: () => void | boolean | Promise<void | boolean>
  }>(null)

  useEffect(() => {
    try { localStorage.setItem(SORT_STORAGE_KEY, sortBy) } catch { /* ignore */ }
  }, [sortBy])

  const reloadSubscriptions = useCallback(async () => {
    if (!backendOnline) return
    try {
      setSubscriptions(await api.listSubscriptions())
    } catch { /* ignore */ }
  }, [backendOnline, setSubscriptions])

  const loadOfflineOverview = useCallback(async () => {
    if (!backendOnline) {
      setAllOfflineJobs([])
      offlineLoadedRef.current = true
      return
    }
    setLoadingOffline(true)
    try {
      const jobs = await api.listAllSubscriptionOfflineJobs()
      const merged = (jobs || []).map(j => ({ ...j, subTitle: j.subscriptionId }))
      merged.sort((a, b) => (b.updatedAt || '').localeCompare(a.updatedAt || ''))
      setAllOfflineJobs(merged)
      offlineLoadedRef.current = true
    } catch { /* ignore */ } finally {
      setLoadingOffline(false)
    }
  }, [backendOnline])

  const loadTGChannels = useCallback(async () => {
    if (!backendOnline) return
    try {
      setTgChannels(await api.listTGChannels(false))
    } catch (e: any) {
      toast.error(`读取 TG 频道池失败：${e.message}`)
    }
  }, [backendOnline])

  const loadSharedMeta = useCallback(async () => {
    if (!backendOnline) return
    void api.listFilterRuleGroups().then(r => setRuleGroups(r.groups || [])).catch(() => {})
    void api.getDefaultSubscribeConfigs().then(c => setDefaultConfigs(c || {})).catch(() => {})
    void api.listDiscoveryProviders().then(p => setProviders(p || [])).catch(() => {})
  }, [backendOnline])

  useEffect(() => {
    void loadTGChannels()
    void loadSharedMeta()
  }, [loadTGChannels, loadSharedMeta])

  useEffect(() => {
    if (!offlineLoadedRef.current || subTab === 'offline') {
      void loadOfflineOverview()
    }
  }, [subTab, backendOnline, loadOfflineOverview])

  const closeDetail = useCallback(() => {
    detailSessionRef.current += 1
    detailReqRef.current += 1
    setDetailOpen(false)
    setDetailLoading(false)
    setSearchingSources(false)
    setRefreshingSchedule(false)
    setBusyCandIds(new Set())
    setSubmittingCandKey(null)
    setBindingSrc(false)
    setUnbindingSrcId(null)
  }, [])

  const refreshDetail = useCallback(async (subId: string, opts?: { keepLive?: boolean }) => {
    if (!backendOnline) return
    const reqId = ++detailReqRef.current
    setDetailLoading(true)
    try {
      const res = await api.getSubscription(subId)
      if (detailReqRef.current !== reqId) return
      setDetailData(res)
      if (!opts?.keepLive) {
        setLiveCandidates([])
        setExecutedLiveKeys(new Set())
      }
    } catch (e: any) {
      if (detailReqRef.current !== reqId) return
      toast.error(`加载订阅详情失败：${e.message}`)
    } finally {
      if (detailReqRef.current === reqId) setDetailLoading(false)
    }
  }, [backendOnline])

  const hasActiveAllOffline = useMemo(
    () => allOfflineJobs.some(j => j.status !== 'completed' && j.status !== 'archived' && j.status !== 'failed'),
    [allOfflineJobs],
  )
  useEffect(() => {
    if (!backendOnline || subTab !== 'offline' || !hasActiveAllOffline) return
    let alive = true
    const timer = window.setInterval(() => {
      void api.listAllSubscriptionOfflineJobs()
        .then(jobs => {
          if (!alive) return
          const merged = (jobs || []).map(j => ({ ...j, subTitle: j.subscriptionId }))
          merged.sort((a, b) => (b.updatedAt || '').localeCompare(a.updatedAt || ''))
          setAllOfflineJobs(merged)
        })
        .catch(() => {})
    }, 5000)
    return () => {
      alive = false
      window.clearInterval(timer)
    }
  }, [backendOnline, subTab, hasActiveAllOffline])

  const detailSubId = detailData?.subscription?.id || ''
  const hasActiveDetailOffline = useMemo(
    () => Boolean(detailData?.offlineJobs?.some(j => j.status !== 'completed' && j.status !== 'archived' && j.status !== 'failed')),
    [detailData],
  )
  useEffect(() => {
    if (!backendOnline || !detailOpen || detailTab !== 'offline' || !detailSubId || !hasActiveDetailOffline) return
    let alive = true
    const timer = window.setInterval(() => {
      const reqId = detailReqRef.current
      void api.getSubscription(detailSubId)
        .then(res => {
          if (!alive || detailReqRef.current !== reqId) return
          setDetailData(res)
        })
        .catch(() => {})
    }, 5000)
    return () => {
      alive = false
      window.clearInterval(timer)
    }
  }, [backendOnline, detailOpen, detailTab, detailSubId, hasActiveDetailOffline])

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
            found.lastError === cur.lastError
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
    setSearchingSources(false)
    setRefreshingSchedule(false)
    setBusyCandIds(new Set())
    setSubmittingCandKey(null)
    setBindingSrc(false)
    setUnbindingSrcId(null)
    setDetailTab(tab)
    setDetailOpen(true)
    setDetailData({ subscription: s, sources: [], episodes: [], candidates: [], offlineJobs: [] })
    setLiveCandidates([])
    setExecutedLiveKeys(new Set())
    setBindUrl('')
    setBindPass('')
    setBindLabel('')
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
    window.setTimeout(() => searchInputRef.current?.focus(), 60)
  }

  const openEdit = (s: SubscriptionItem) => {
    setEditMode('subscription')
    setForm(subToForm(s))
    setFormOpen(true)
  }

  const handleSaveForm = async () => {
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
    const incRx = form.includeRegex.trim()
    const excRx = form.excludeRegex.trim()
    if (incRx) {
      try { new RegExp(incRx) } catch { toast.error('包含正则表达式语法有误'); return }
    }
    if (excRx) {
      try { new RegExp(excRx) } catch { toast.error('排除正则表达式语法有误'); return }
    }
    const payload: Partial<SubscriptionItem> & { syncSchedule?: boolean } = {
      ...(form.id ? { id: form.id } : {}),
      title: form.title.trim(),
      aliases: form.aliasesText.split(/[,，]/).map(x => x.trim()).filter(Boolean),
      mediaType: form.mediaType,
      year: Number(form.year) || 0,
      seasonNum: Number(form.seasonNum) || 1,
      tmdbId: Number(form.tmdbId) || 0,
      bgmId: Number(form.bgmId) || 0,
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
      startEpisode: Math.max(1, Number(form.startEpisode) || 1),
      totalEpisode: Math.max(0, Number(form.totalEpisode) || 0),
      manualTotalEpisode: form.manualTotalEpisode,
      episodeGroup: form.episodeGroup,
      searchIntervalHours: Math.max(0, Math.min(8760, Number(form.searchIntervalHours) || 0)),
      primaryStorageId: form.primaryStorageId,
      primaryDstPath: form.primaryDstPath.trim(),
      secondaryStorageId: cloudStorages.some(st => st.id === form.secondaryStorageId) ? form.secondaryStorageId : '',
      secondaryDstPath: form.secondaryDstPath.trim(),
      routingPolicy: form.routingPolicy,
      linkedPipelineId: form.linkedPipelineId,
      autoMode: form.autoMode,
      zhOnly: form.zhOnly,
      minQuality: form.minQuality,
      minSeeds: Math.max(0, Number(form.minSeeds) || 0),
      allowUpgrade: form.allowUpgrade,
      bestVersionFull: form.bestVersionFull,
      scheduleOverrideJson: form.scheduleOverrideJson.trim() || '{}',
      syncSchedule: !form.id && form.syncSchedule,
    }
    if (!backendOnline) {
      const now = new Date().toISOString()
      const fake: SubscriptionItem = {
        ...(payload as any),
        id: form.id || 'sub_demo_' + Date.now(),
        imdbId: '',
        status: 'airing',
        windowState: 'UPCOMING',
        windowRetryCount: 0,
        lastCheckAt: '',
        nextCheckAt: '',
        lastError: '',
        createdAt: now,
        updatedAt: now,
      }
      setSubscriptions(prev => (form.id ? prev.map(x => (x.id === form.id ? fake : x)) : [fake, ...prev]))
      setFormOpen(false)
      if (!form.id) setSearchActive(false)
      toast.success(form.id ? '已保存订阅修改' : '已创建订阅（离线演示）')
      return
    }
    setSavingForm(true)
    try {
      if (form.id) {
        const res = await api.updateSubscription(form.id, payload)
        setSubscriptions(prev => prev.map(x => (x.id === form.id ? res.subscription : x)))
        toast.success(`已保存「${res.subscription.title}」`)
      } else {
        const res = await api.createSubscription(payload)
        setSubscriptions(prev => (prev.some(x => x.id === res.subscription.id) ? prev : [res.subscription, ...prev]))
        setSearchActive(false)
        toast.success(`已创建订阅「${res.subscription.title}」`)
      }
      setFormOpen(false)
    } catch (e: any) {
      toast.error(e.message)
    } finally {
      setSavingForm(false)
    }
  }

  const handleSaveDefaults = async (mt: string, cfg: DefaultSubscribeConfig) => {
    if (!backendOnline) {
      const next = { ...defaultConfigs, [mt]: cfg }
      setDefaultConfigs(next)
      toast.success('已更新默认规则（离线演示）')
      return
    }
    try {
      const saved = await api.saveDefaultSubscribeConfigs({ [mt]: cfg })
      setDefaultConfigs(prev => ({ ...prev, ...(saved || {}), [mt]: (saved && saved[mt]) || cfg }))
      toast.success(`已保存${MEDIA_TYPE_LABEL[mt] || mt}默认规则`)
    } catch (e: any) {
      toast.error(e.message)
      throw e
    }
  }

  const handleCheckNow = async (s: SubscriptionItem) => {
    if (!backendOnline) {
      toast.info('离线演示模式下跳过实盘对账')
      return
    }
    setCheckingSubIds(prev => new Set(prev).add(s.id))
    const reqId = detailReqRef.current
    try {
      const sum = await api.checkSubscriptionNow(s.id)
      await reloadSubscriptions()
      toast.success(`「${s.title}」检查完成：对账 ${sum.reconciled} · 候选 ${sum.newCandidates} · 自动 ${sum.autoExecuted}`)
      if (detailOpen && detailReqRef.current === reqId && detailData?.subscription.id === s.id) {
        await refreshDetail(s.id)
      }
    } catch (e: any) {
      toast.error(`检查失败：${e.message}`)
    } finally {
      setCheckingSubIds(prev => {
        const next = new Set(prev)
        next.delete(s.id)
        return next
      })
    }
  }

  const handleTogglePause = async (s: SubscriptionItem) => {
    if (pausingSubIds.has(s.id)) return
    if (!backendOnline) {
      setSubscriptions(prev => prev.map(x => (x.id === s.id ? { ...x, status: x.status === 'paused' ? 'airing' : 'paused' } : x)))
      return
    }
    setPausingSubIds(prev => new Set(prev).add(s.id))
    try {
      const updated = s.status === 'paused' ? await api.resumeSubscription(s.id) : await api.pauseSubscription(s.id)
      setSubscriptions(prev => prev.map(x => (x.id === s.id ? updated : x)))
      toast.success(updated.status === 'paused' ? `已暂停「${s.title}」` : `已恢复「${s.title}」`)
    } catch (e: any) {
      toast.error(e.message)
    } finally {
      setPausingSubIds(prev => {
        const next = new Set(prev)
        next.delete(s.id)
        return next
      })
    }
  }

  const handleResetSub = (s: SubscriptionItem) => {
    setConfirmState({
      title: `重置订阅「${s.title}」进度`,
      desc: '将清空分集落盘状态与洗版优先级并重新按最新规则追更，保留所有筛选规则、规则组与已绑定老源。',
      confirmText: '确认重置',
      action: async () => {
        if (!backendOnline) { toast.info('离线演示模式跳过重置'); return }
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
        if (!backendOnline) { toast.info('离线演示模式跳过归档'); return }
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
        if (!backendOnline) {
          setSubscriptions(prev => prev.filter(x => x.id !== s.id))
          toast.success('已删除订阅')
          return
        }
        await api.deleteSubscription(s.id)
        setSubscriptions(prev => prev.filter(x => x.id !== s.id))
        toast.success(`已删除订阅「${s.title}」`)
      },
    })
  }

  const handleBatchAction = async (action: 'pause' | 'resume' | 'delete' | 'check') => {
    const ids = Array.from(selectedIds)
    if (ids.length === 0) return
    if (!backendOnline) {
      toast.info('离线演示模式跳过批量操作')
      return
    }
    const exec = async (): Promise<boolean> => {
      setBatchBusy(true)
      try {
        const res = await api.batchSubscriptions(ids, action)
        await reloadSubscriptions()
        setSelectedIds(new Set())
        setBatchMode(false)
        toast.success(`批量操作完成：成功 ${res.ok}${res.failed > 0 ? ` · 失败 ${res.failed}` : ''}`)
        return true
      } catch (e: any) {
        toast.error(e.message)
        return false
      } finally {
        setBatchBusy(false)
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
    if (!backendOnline) return
    setRetryingJobId(jobId)
    try {
      await api.retryOfflineJob(jobId)
      toast.success('已重新提交云盘离线任务')
      await loadOfflineOverview()
      if (detailOpen && detailData) await refreshDetail(detailData.subscription.id)
    } catch (e: any) {
      toast.error(`重试失败：${e.message}`)
    } finally {
      setRetryingJobId(null)
    }
  }

  const stats = useMemo(() => {
    let airing = 0
    let alert = 0
    let completed = 0
    for (const s of subscriptions) {
      if (s.status === 'completed' || s.windowState === 'COMPLETED') completed++
      else if (s.status === 'airing') {
        airing++
        if (s.windowState === 'MISSING_ALERT') alert++
      }
    }
    return { airing, alert, completed }
  }, [subscriptions])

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
      {/* Minimal Header */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h1 className="text-[20px] font-semibold tracking-[-0.015em] text-foreground">订阅</h1>
        <div className="flex w-full flex-wrap items-center gap-2 sm:w-auto">
          <div ref={searchBoxRef} className="relative w-full min-w-0 sm:w-auto sm:flex-none">
            <form
              className="flex h-9 w-full items-center overflow-hidden rounded-[10px] border border-input bg-card shadow-[0_1px_2px_rgba(15,23,42,0.03)] transition-[border-color,box-shadow] focus-within:border-primary focus-within:ring-2 focus-within:ring-ring/25 sm:w-auto"
              onSubmit={e => {
                e.preventDefault()
                executeSearch(quickSearchText, quickSearchMode)
              }}
            >
              <KSelect
                aria-label="搜索模式"
                value={quickSearchMode}
                onValueChange={v => {
                  const nextMode = v as SearchMode
                  setQuickSearchMode(nextMode)
                  if (searchActive && quickSearchText.trim()) {
                    executeSearch(quickSearchText, nextMode)
                  }
                }}
                className="h-9 w-[74px] shrink-0 rounded-none border-0 border-r border-border bg-subtle/50 px-2 text-[12.5px] font-medium hover:border-border focus:ring-0 sm:w-[88px] sm:px-2.5"
                options={[
                  { value: 'meta', label: '元数据' },
                  { value: 'resource', label: '资源' },
                ]}
              />
              <div className="relative flex min-w-0 flex-1 items-center sm:flex-none">
                <input
                  ref={searchInputRef}
                  type="text"
                  aria-label="搜索影视剧或资源"
                  className="h-9 w-full min-w-[120px] bg-transparent px-3 pr-9 text-[13px] text-foreground placeholder:text-muted-foreground/80 focus:outline-none sm:w-52 sm:pr-12"
                  placeholder={quickSearchMode === 'meta' ? '搜片名订阅...' : '搜网盘或磁力资源...'}
                  value={quickSearchText}
                  onFocus={() => setSuggestOpen(true)}
                  onChange={e => {
                    setQuickSearchText(e.target.value)
                    setSuggestOpen(true)
                  }}
                />
                {quickSearchText ? (
                  <button
                    type="button"
                    aria-label="清空搜索词"
                    onClick={() => {
                      setQuickSearchText('')
                      searchInputRef.current?.focus()
                    }}
                    className="absolute right-2 flex h-5 w-5 items-center justify-center rounded-md text-muted-foreground hover:bg-subtle hover:text-foreground"
                  >
                    <IconClose className="h-3 w-3" />
                  </button>
                ) : (
                  <kbd className="pointer-events-none absolute right-2 hidden rounded border border-border bg-subtle px-1.5 py-0.5 text-[10px] font-medium text-muted-foreground sm:inline-block">
                    Ctrl K
                  </kbd>
                )}
              </div>
              <button
                type="submit"
                aria-label="搜索入库"
                className="flex h-full shrink-0 items-center gap-1 bg-primary px-3 text-[12.5px] font-medium text-primary-foreground transition-opacity hover:opacity-90"
              >
                <IconSearch className="h-3.5 w-3.5" />
                <span>搜索</span>
              </button>
            </form>

            {/* Anchored suggestion dropdown (recent searches & local matched subscriptions only) */}
            {showSuggestMenu && (
              <div className="anim-popover absolute right-0 top-[calc(100%+6px)] z-50 w-[min(360px,calc(100vw-32px))] overflow-hidden rounded-xl border border-border bg-popover p-1.5 text-popover-foreground shadow-lg">
                {!quickSearchText.trim() ? (
                  <div className="space-y-1">
                    <div className="flex items-center justify-between px-2.5 py-1">
                      <span className="text-[11.5px] font-medium text-muted-foreground">近期搜索</span>
                      <button
                        type="button"
                        onClick={clearRecentSearches}
                        className="text-[11.5px] text-muted-foreground hover:text-foreground"
                      >
                        清空
                      </button>
                    </div>
                    {recentSearches.map(term => (
                      <div key={term} className="group flex items-center gap-1 rounded-lg px-2 py-1.5 transition-colors hover:bg-subtle">
                        <button
                          type="button"
                          onClick={() => executeSearch(term, quickSearchMode)}
                          className="flex min-w-0 flex-1 items-center gap-2 text-left text-[13px] text-foreground"
                        >
                          <IconTrigger className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
                          <span className="truncate">{term}</span>
                        </button>
                        <button
                          type="button"
                          aria-label={`移除搜索记录 ${term}`}
                          onClick={e => {
                            e.stopPropagation()
                            removeRecentSearch(term)
                          }}
                          className="flex h-6 w-6 shrink-0 items-center justify-center rounded-md text-muted-foreground opacity-60 hover:bg-card hover:text-foreground hover:opacity-100"
                        >
                          <IconClose className="h-3 w-3" />
                        </button>
                      </div>
                    ))}
                  </div>
                ) : (
                  <div className="space-y-1">
                    <div className="px-2.5 py-1 text-[11.5px] font-medium text-muted-foreground">已订阅匹配</div>
                    {matchedSubSuggestions.map(sub => (
                      <button
                        key={sub.id}
                        type="button"
                        onClick={() => {
                          setSuggestOpen(false)
                          openDetail(sub, 'episodes')
                        }}
                        className="flex w-full items-center justify-between gap-2 rounded-lg px-2.5 py-1.5 text-left transition-colors hover:bg-subtle"
                      >
                        <span className="truncate text-[13px] font-medium text-foreground">{sub.title}</span>
                        <span className="shrink-0 text-[11px] text-muted-foreground">
                          {MEDIA_TYPE_LABEL[sub.mediaType] || sub.mediaType}
                        </span>
                      </button>
                    ))}
                  </div>
                )}
              </div>
            )}
          </div>
          {!searchActive && subTab === 'list' && subscriptions.length > 0 && (
            <KButton
              variant={batchMode ? 'primary' : 'outline'}
              size="sm"
              onClick={() => {
                setBatchMode(v => !v)
                setSelectedIds(new Set())
              }}
            >
              <IconTasks className="h-3.5 w-3.5" /> {batchMode ? '退出批量' : '批量管理'}
            </KButton>
          )}
          <KButton variant="ghost" size="sm" onClick={() => setHistoryOpen(true)}>
            <IconTrigger className="h-3.5 w-3.5" /> 历史
          </KButton>
          <KButton
            variant="ghost"
            size="icon"
            title="订阅与搜索设置"
            aria-label="订阅设置"
            onClick={() => { setRoute('settings'); setSettingsTab('subscription') }}
          >
            <IconSettings className="h-4 w-4" />
          </KButton>
        </div>
      </div>

      {searchActive ? (
        <SubSearchWorkspace
          query={searchTrigger.query}
          mode={searchTrigger.mode}
          triggerSeq={searchTrigger.seq}
          existingSubs={subscriptions}
          cloudStorages={cloudStorages}
          defaultStorageId={defaultStorageId}
          defaultConfigs={defaultConfigs}
          backendOnline={backendOnline}
          onBack={() => setSearchActive(false)}
          onSearchResourcesForTitle={title => executeSearch(title, 'resource')}
          onQuickSubscribed={async sub => {
            setSubscriptions(prev => (prev.some(x => x.id === sub.id) ? prev : [sub, ...prev]))
            await reloadSubscriptions()
            setSearchActive(false)
          }}
          onOpenConfigure={pf => {
            setEditMode('subscription')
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
          <div className="grid w-full grid-cols-2 gap-2 pb-1 sm:flex sm:w-auto sm:flex-wrap sm:items-center">
            <div className="sm:w-28">
              <KSelect
                aria-label="按类型筛选"
                value={typeFilter}
                onValueChange={v => setTypeFilter(v as typeof typeFilter)}
                options={[
                  { value: 'all', label: '全部类型' },
                  { value: 'tv', label: '剧集' },
                  { value: 'anime', label: '番剧' },
                  { value: 'variety', label: '综艺' },
                  { value: 'movie', label: '电影' },
                ]}
              />
            </div>
            <div className="sm:w-28">
              <KSelect
                aria-label="按状态筛选"
                value={statusFilter}
                onValueChange={v => setStatusFilter(v as typeof statusFilter)}
                options={[
                  { value: 'all', label: '全部状态' },
                  { value: 'airing', label: '追更中' },
                  { value: 'paused', label: '已暂停' },
                  { value: 'completed', label: '已完结' },
                ]}
              />
            </div>
            <div className="sm:w-28">
              <KSelect
                aria-label="排序方式"
                value={sortBy}
                onValueChange={v => setSortBy(v as typeof sortBy)}
                options={[
                  { value: 'updated', label: '最近更新' },
                  { value: 'lack', label: '缺失集数' },
                  { value: 'title', label: '按名称' },
                  { value: 'created', label: '添加时间' },
                ]}
              />
            </div>
            <div className="relative col-span-2 sm:w-44">
              <IconSearch className="pointer-events-none absolute left-3 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" />
              <KInput className="pl-8" placeholder="筛选已订阅..." value={keyword} onChange={e => setKeyword(e.target.value)} />
            </div>
          </div>
        )}
      </div>

      {/* Batch Action Bar */}
      {subTab === 'list' && batchMode && (
        <div className="soft-card flex flex-wrap items-center justify-between gap-2 border-primary/40 bg-primary-soft/35 px-4 py-2.5">
          <div className="flex items-center gap-3 text-[13px]">
            <label className="flex cursor-pointer items-center gap-2 font-medium text-foreground">
              <KCheckbox
                checked={filteredSubs.length > 0 && filteredSubs.every(s => selectedIds.has(s.id))}
                onCheckedChange={checked => {
                  if (checked) setSelectedIds(new Set(filteredSubs.map(s => s.id)))
                  else setSelectedIds(new Set())
                }}
              />
              <span className="num">已选 {selectedIds.size} / {filteredSubs.length}</span>
            </label>
          </div>
          <div className="flex flex-wrap items-center gap-1.5">
            <KButton variant="outline" size="sm" disabled={batchBusy || selectedIds.size === 0} onClick={() => void handleBatchAction('check')}>
              <IconRadar className="h-3.5 w-3.5" /> 批量检查
            </KButton>
            <KButton variant="outline" size="sm" disabled={batchBusy || selectedIds.size === 0} onClick={() => void handleBatchAction('resume')}>
              <IconPlay className="h-3.5 w-3.5" /> 批量恢复
            </KButton>
            <KButton variant="outline" size="sm" disabled={batchBusy || selectedIds.size === 0} onClick={() => void handleBatchAction('pause')}>
              <IconPause className="h-3.5 w-3.5" /> 批量暂停
            </KButton>
            <KButton variant="dangerSoft" size="sm" disabled={batchBusy || selectedIds.size === 0} onClick={() => void handleBatchAction('delete')}>
              <IconTrash className="h-3.5 w-3.5" /> 批量删除
            </KButton>
          </div>
        </div>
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
            <KButton variant="primary" size="sm" className="mt-1" onClick={() => openCreate('meta')}>
              <IconSearch className="h-3.5 w-3.5" /> 搜索入库
            </KButton>
          </div>
        ) : (
          <div className="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-3">
            {filteredSubs.map(s => (
              <SubCard
                key={s.id}
                item={s}
                storageName={storageName}
                backendOnline={backendOnline}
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
          storageName={storageName}
          onOpenDetail={(s, tab) => openDetail(s, tab)}
        />
      )}

      {/* Tab 3: Offline Jobs */}
      {subTab === 'offline' && (
        <div className="space-y-3">
          <div className="flex justify-end">
            <KButton variant="ghost" size="icon" disabled={loadingOffline} title="刷新列表" aria-label="刷新列表" onClick={() => void loadOfflineOverview()}>
              <IconRefresh className={cn('h-4 w-4', loadingOffline && 'animate-spin')} />
            </KButton>
          </div>
          <div className="soft-card divide-y divide-border/75 overflow-hidden">
            {allOfflineJobs.length === 0 ? (
              <div className="px-5 py-12 text-center text-[13px] text-muted-foreground">暂无离线任务</div>
            ) : (
              allOfflineJobs.map(j => (
                <div key={j.id} className="space-y-2 px-5 py-4">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="min-w-0">
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="font-medium text-[14px] text-foreground">{subTitleMap.get(j.subscriptionId) || (j.subTitle && j.subTitle !== j.subscriptionId ? j.subTitle : '已归档/已删除订阅')}</span>
                        <span className="rounded bg-subtle px-1.5 py-0.5 text-[11px] text-muted-foreground">{PROVIDER_LABEL[j.provider] || j.provider}</span>
                        {j.status === 'completed' || j.status === 'archived' ? (
                          <StatusText tone="success">{j.status === 'archived' ? '已归档' : '已完成'}</StatusText>
                        ) : j.status === 'failed' ? (
                          <StatusText tone="danger">失败</StatusText>
                        ) : (
                          <StatusText tone="primary" pulse>下载中 {j.progress}%</StatusText>
                        )}
                      </div>
                      <div className="mt-0.5 truncate font-mono text-[11.5px] text-muted-foreground">{j.targetDir} · 集数 {(j.episodes || []).join(', ') || '合集'}</div>
                    </div>
                    {j.status === 'failed' && (
                      <KButton variant="outline" size="sm" disabled={retryingJobId === j.id} onClick={() => void handleRetryJob(j.id)}>
                        {retryingJobId === j.id ? '重试中...' : '重试'}
                      </KButton>
                    )}
                  </div>
                  <KProgress value={j.progress} tone={j.status === 'failed' ? 'danger' : j.status === 'completed' || j.status === 'archived' ? 'success' : 'primary'} />
                  {j.lastError && <div className="text-[12px] destructive-text">{j.lastError}</div>}
                </div>
              ))
            )}
          </div>
        </div>
      )}
        </>
      )}

      {/* Create / Edit Dialog */}
      <SubEditDialog
        open={formOpen}
        onOpenChange={setFormOpen}
        mode={editMode}
        form={form}
        setForm={setForm}
        storages={cloudStorages}
        tasks={tasks}
        ruleGroups={ruleGroups}
        providers={providers}
        tgChannels={tgChannels}
        backendOnline={backendOnline}
        saving={savingForm}
        onSave={handleSaveForm}
        onOpenRuleGroups={() => setRulesOpen(true)}
        defaultStorageId={defaultStorageId}
        defaultConfigs={defaultConfigs}
        onSaveDefaults={handleSaveDefaults}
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
        backendOnline={backendOnline}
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
        backendOnline={backendOnline}
        onResubscribed={reloadSubscriptions}
      />

      {/* Subscription Detail Dialog */}
      <KDialog
        open={detailOpen}
        onOpenChange={v => {
          if (!v) closeDetail()
        }}
        title={detailData?.subscription.title || '订阅详情'}
        subtitle={
          detailData
            ? `${MEDIA_TYPE_LABEL[detailData.subscription.mediaType] || detailData.subscription.mediaType} · S${String(detailData.subscription.seasonNum || 1).padStart(2, '0')} · ${storageName(detailData.subscription.primaryStorageId)} ${detailData.subscription.primaryDstPath}`
            : undefined
        }
        className="!w-[min(820px,calc(100vw-24px))] sm:h-[min(680px,calc(100vh-44px))]"
        footer={
          detailData ? (
            <>
              <div className="flex flex-wrap items-center gap-2">
                <KButton variant="outline" size="sm" onClick={() => { const cur = detailData.subscription; closeDetail(); openEdit(cur) }}>
                  <IconEdit className="h-3.5 w-3.5" /> 编辑规则
                </KButton>
                <KButton
                  variant="outline"
                  size="sm"
                  disabled={checkingSubIds.has(detailData.subscription.id)}
                  onClick={() => void handleCheckNow(detailData.subscription)}
                >
                  <IconRadar className="h-3.5 w-3.5" /> {checkingSubIds.has(detailData.subscription.id) ? '检查中...' : '立即检查'}
                </KButton>
              </div>
              <KButton variant="primary" onClick={closeDetail}>关闭</KButton>
            </>
          ) : undefined
        }
      >
        {detailData && (
          <div className="min-h-0 flex-1 space-y-5 overflow-y-auto px-6 py-5 [scrollbar-gutter:stable]">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="min-w-0 max-w-full overflow-x-auto pb-0.5">
                <KTabs
                  variant="underline"
                  value={detailTab}
                  onValueChange={v => setDetailTab(v as 'episodes' | 'candidates' | 'sources' | 'offline')}
                  layoutId="sub-detail-tabs"
                  items={[
                    { value: 'episodes', label: '分集进度', count: detailData.episodes.length },
                    { value: 'candidates', label: '候选资源', count: mergedCandidates.length },
                    { value: 'sources', label: '已绑定老源', count: detailData.sources.length },
                    { value: 'offline', label: '关联离线', count: detailData.offlineJobs.length },
                  ]}
                />
              </div>
              <span className="shrink-0 rounded-md bg-subtle px-2 py-0.5 text-[11.5px] font-medium text-muted-foreground">
                {WINDOW_STATE_LABEL[detailData.subscription.windowState] || detailData.subscription.windowState}
              </span>
            </div>

            {detailLoading && <div className="text-center text-[12.5px] text-muted-foreground">正在同步最新数据...</div>}

            {detailTab === 'episodes' && (
              <div className="space-y-3">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="text-[12.5px] text-muted-foreground num">
                    目标范围：E{detailData.subscription.startEpisode || 1}–{(detailData.subscription.totalEpisode || 0) > 0 ? `E${detailData.subscription.totalEpisode}` : '自动'} · 缺 {detailData.subscription.lackEpisode || 0} 集
                    {detailData.subscription.allowUpgrade && ` · 洗版优先级 ${detailData.subscription.currentPriority || 0}%`}
                  </div>
                  <KButton
                    variant="outline"
                    size="sm"
                    disabled={refreshingSchedule}
                    onClick={async () => {
                      if (!backendOnline) { toast.info('离线演示模式下跳过刷新'); return }
                      const session = detailSessionRef.current
                      const subId = detailData.subscription.id
                      setRefreshingSchedule(true)
                      try {
                        const res = await api.refreshSubscriptionSchedule(subId)
                        if (detailSessionRef.current !== session) return
                        toast.success(`已刷新排期（共 ${res.episodeCount} 集）`)
                        if (res.warning) toast.warning(res.warning)
                        await refreshDetail(subId)
                        await reloadSubscriptions()
                      } catch (e: any) {
                        if (detailSessionRef.current === session) toast.error(e.message)
                      } finally {
                        if (detailSessionRef.current === session) setRefreshingSchedule(false)
                      }
                    }}
                  >
                    <IconRefresh className={cn('h-3.5 w-3.5', refreshingSchedule && 'animate-spin')} /> 刷新播出日历
                  </KButton>
                </div>
                {detailData.episodes.length === 0 ? (
                  <div className="rounded-xl border border-border bg-subtle/40 px-4 py-8 text-center text-[13px] text-muted-foreground">
                    暂无分集排期记录，点击上方「刷新播出日历」同步 TMDB / Bangumi。
                  </div>
                ) : (
                  <div className="grid grid-cols-3 gap-2 sm:grid-cols-6">
                    {detailData.episodes.map(ep => {
                      const st = EP_STATUS_STYLE[ep.status] || EP_STATUS_STYLE.upcoming
                      return (
                        <div key={ep.id} className={cn('rounded-lg border px-2.5 py-2 text-center', st.cls)} title={`${ep.title || ''} ${ep.airDate || ''}`}>
                          <div className="text-[12.5px] font-semibold num">E{String(ep.episodeNum).padStart(2, '0')}</div>
                          <div className="mt-0.5 text-[10.5px]">
                            {st.label}
                            {ep.status === 'verified' && ep.priority && ep.priority > 0 ? ` · ${ep.priority}` : ''}
                          </div>
                        </div>
                      )
                    })}
                  </div>
                )}
              </div>
            )}

            {detailTab === 'candidates' && (
              <div className="space-y-3">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="text-[12.5px] text-muted-foreground">支持云盘分享转存、零流量秒传与磁力离线（按规则组优先级排序）。</div>
                  <KButton
                    variant="outline"
                    size="sm"
                    disabled={searchingSources}
                    onClick={async () => {
                      if (!backendOnline) { toast.info('离线演示模式下跳过搜索'); return }
                      const session = detailSessionRef.current
                      const subId = detailData.subscription.id
                      setSearchingSources(true)
                      setExecutedLiveKeys(new Set())
                      try {
                        const res = await api.searchSubscriptionSources(subId, '', 15)
                        if (detailSessionRef.current !== session) return
                        setLiveCandidates(res.candidates || [])
                        setExecutedLiveKeys(new Set())
                        toast.success(`检索完成，命中 ${res.candidates.length} 条符合规则的候选`)
                        if (res.errors && res.errors.length > 0) toast.warning(res.errors.join('；'))
                      } catch (e: any) {
                        if (detailSessionRef.current === session) toast.error(e.message)
                      } finally {
                        if (detailSessionRef.current === session) setSearchingSources(false)
                      }
                    }}
                  >
                    <IconSearch className="h-3.5 w-3.5" /> {searchingSources ? '检索中...' : '即时跨源搜新'}
                  </KButton>
                </div>

                {mergedCandidates.length === 0 ? (
                  <div className="rounded-xl border border-border bg-subtle/40 px-4 py-8 text-center text-[13px] text-muted-foreground">暂无候选资源。</div>
                ) : (
                  <div className="space-y-2.5">
                    {mergedCandidates.map((c, idx) => {
                      const meta = CAND_STATUS_LABEL[c.status] || { label: c.status, tone: 'muted' as const }
                      const isLive = Boolean(c.__isLive)
                      const isShare = c.kind === 'share_123' || c.kind === 'share_guangya'
                      const isMagnet = c.kind === 'magnet'
                      const isRapid = c.kind === 'rapid'
                      const actionKey = c.id || c.url
                      const prio = (c.rulePriority && c.rulePriority > 0) ? c.rulePriority : Number(c.rawMeta?.rulePriority || 0)
                      return (
                        <div key={c.id || `live-${idx}`} className="rounded-xl border border-border bg-card p-3.5 space-y-2">
                          <div className="flex flex-wrap items-start justify-between gap-2">
                            <div className="min-w-0 flex-1">
                              <div className="flex flex-wrap items-center gap-1.5">
                                <span className="text-[13.5px] font-medium text-foreground break-words">{c.title}</span>
                                {prio > 0 ? (
                                  <span className="rounded bg-primary-soft px-1.5 py-0.5 text-[10.5px] font-semibold primary-text num">
                                    P={prio}
                                  </span>
                                ) : null}
                                {isRapid && (
                                  <span className="rounded bg-[hsl(var(--success-soft))] px-1.5 py-0.5 text-[10.5px] font-medium success-text">
                                    零流量秒传
                                  </span>
                                )}
                                <StatusText tone={meta.tone}>{isLive ? '即时搜索' : meta.label}</StatusText>
                              </div>
                              <div className="mt-1 flex flex-wrap gap-x-3 gap-y-0.5 text-[11.5px] text-muted-foreground num">
                                <span>{ORIGIN_LABEL[c.origin] || c.origin}</span>
                                <span>{KIND_LABEL[c.kind] || c.kind}</span>
                                <span>{QUALITY_RANK_LABEL[c.qualityRank] || '其他'}</span>
                                {(c.hasZhSub || c.hasChineseSub) && <span className="success-text">中字</span>}
                                {c.confidence > 0 && <span>置信度 {Math.round(c.confidence * 100)}%</span>}
                              </div>
                            </div>
                            <KButton variant="ghost" size="sm" onClick={() => void copyText(c.url, '已复制链接')}>复制链接</KButton>
                          </div>
                          <div className="flex flex-wrap justify-end gap-2">
                            {!isLive && (c.status === 'pending_approval' || c.status === 'needs_ai_review') && (
                              <>
                                <KButton
                                  variant="ghost"
                                  size="sm"
                                  disabled={busyCandIds.has(c.id)}
                                  onClick={async () => {
                                    const session = detailSessionRef.current
                                    const subId = detailData.subscription.id
                                    setBusyCandIds(prev => new Set(prev).add(c.id))
                                    try {
                                      await api.rejectSubscriptionCandidate(subId, c.id, '人工忽略')
                                      if (detailSessionRef.current !== session) return
                                      toast.success('已忽略该候选')
                                      await refreshDetail(subId)
                                    } catch (e: any) {
                                      if (detailSessionRef.current === session) toast.error(e.message)
                                    } finally {
                                      if (detailSessionRef.current === session) {
                                        setBusyCandIds(prev => {
                                          if (!prev.has(c.id)) return prev
                                          const next = new Set(prev)
                                          next.delete(c.id)
                                          return next
                                        })
                                      }
                                    }
                                  }}
                                >
                                  忽略
                                </KButton>
                                <KButton
                                  variant="primary"
                                  size="sm"
                                  disabled={busyCandIds.has(c.id)}
                                  onClick={async () => {
                                    const session = detailSessionRef.current
                                    const subId = detailData.subscription.id
                                    setBusyCandIds(prev => new Set(prev).add(c.id))
                                    try {
                                      await api.approveSubscriptionCandidate(subId, c.id, '人工批准执行')
                                      if (detailSessionRef.current !== session) return
                                      toast.success('已执行该候选')
                                      await refreshDetail(subId)
                                      await reloadSubscriptions()
                                    } catch (e: any) {
                                      if (detailSessionRef.current === session) toast.error(e.message)
                                    } finally {
                                      if (detailSessionRef.current === session) {
                                        setBusyCandIds(prev => {
                                          if (!prev.has(c.id)) return prev
                                          const next = new Set(prev)
                                          next.delete(c.id)
                                          return next
                                        })
                                      }
                                    }
                                  }}
                                >
                                  <IconCheck className="h-3.5 w-3.5" /> {isRapid ? '一键秒传' : isMagnet ? '批准离线' : '一键转存'}
                                </KButton>
                              </>
                            )}
                            {isLive && isMagnet && (
                              <KButton
                                variant="primary"
                                size="sm"
                                disabled={!detailData.subscription.primaryStorageId || submittingCandKey === actionKey || executedLiveKeys.has(actionKey)}
                                onClick={async () => {
                                  if (!backendOnline) return
                                  const session = detailSessionRef.current
                                  const subId = detailData.subscription.id
                                  setSubmittingCandKey(actionKey)
                                  try {
                                    const safeName = (c.title || '')
                                      .replace(/[<>:"/\\|?*\x00-\x1f]+/g, ' ')
                                      .replace(/\s+/g, ' ')
                                      .trim()
                                      .slice(0, 180)
                                    await api.addStorageOffline(detailData.subscription.primaryStorageId, {
                                      url: c.url,
                                      dstDirRel: detailData.subscription.primaryDstPath || '/',
                                      newName: !safeName || safeName === '.' || safeName === '..' ? undefined : safeName,
                                    })
                                    if (detailSessionRef.current !== session) return
                                    setExecutedLiveKeys(prev => new Set(prev).add(actionKey))
                                    toast.success('已投递至云盘离线队列，可在「文件 → 离线下载」查看进度')
                                    await refreshDetail(subId, { keepLive: true })
                                  } catch (e: any) {
                                    if (detailSessionRef.current === session) toast.error(`投递失败：${e.message}`)
                                  } finally {
                                    if (detailSessionRef.current === session) setSubmittingCandKey(null)
                                  }
                                }}
                              >
                                <IconCloudDownload className="h-3.5 w-3.5" /> {executedLiveKeys.has(actionKey) ? '已投递' : submittingCandKey === actionKey ? '投递中...' : '投递离线'}
                              </KButton>
                            )}
                            {isLive && isRapid && (
                              <KButton
                                variant="primary"
                                size="sm"
                                disabled={!detailData.subscription.primaryStorageId || submittingCandKey === actionKey || executedLiveKeys.has(actionKey)}
                                onClick={async () => {
                                  if (!backendOnline) return
                                  const session = detailSessionRef.current
                                  setSubmittingCandKey(actionKey)
                                  try {
                                    const res = await api.importRapidFiles(detailData.subscription.primaryStorageId, {
                                      dstDirRel: detailData.subscription.primaryDstPath || '/',
                                      manifest: c.url,
                                    })
                                    if (detailSessionRef.current !== session) return
                                    if (res.matched > 0 || (res.skipped ?? 0) > 0) {
                                      setExecutedLiveKeys(prev => new Set(prev).add(actionKey))
                                      toast.success(`秒传完成：命中 ${res.matched} · 跳过 ${res.skipped ?? 0} · 未命中 ${res.missed}`)
                                    } else {
                                      toast.warning(`秒传未命中，未写入文件（未命中 ${res.missed}）`)
                                    }
                                  } catch (e: any) {
                                    if (detailSessionRef.current === session) toast.error(`秒传失败：${e.message}`)
                                  } finally {
                                    if (detailSessionRef.current === session) setSubmittingCandKey(null)
                                  }
                                }}
                              >
                                <IconBolt className="h-3.5 w-3.5" /> {executedLiveKeys.has(actionKey) ? '已秒传' : submittingCandKey === actionKey ? '秒传中...' : '一键秒传'}
                              </KButton>
                            )}
                            {isLive && isShare && (
                              <span className="inline-flex items-center gap-1 text-[11.5px] text-muted-foreground">
                                <IconWarning className="h-3 w-3" /> 复制链接或点「立即检查」由引擎自动转存
                              </span>
                            )}
                          </div>
                        </div>
                      )
                    })}
                  </div>
                )}
              </div>
            )}

            {detailTab === 'sources' && (
              <div className="space-y-3">
                <div className="rounded-xl border border-border bg-subtle/40 p-3.5 space-y-2.5">
                  <div className="flex items-center gap-1.5 text-[13px] font-medium text-foreground">
                    <IconShare className="h-3.5 w-3.5 primary-text" /> 绑定老源（优先做增量 diff 转存）
                  </div>
                  <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-[150px_minmax(0,1fr)]">
                    <KSelect
                      value={bindType}
                      onValueChange={setBindType}
                      options={[
                        { value: 'share_123', label: '123 分享' },
                        { value: 'share_guangya', label: '光鸭分享' },
                      ]}
                    />
                    <KInput className="font-mono text-[12px]" value={bindUrl} onChange={e => setBindUrl(e.target.value)} placeholder="https://www.123pan.cn/s/..." />
                  </div>
                  <div className="flex flex-wrap gap-2">
                    <KInput className="w-36" value={bindPass} onChange={e => setBindPass(e.target.value)} placeholder="提取码（可选）" />
                    <KInput className="min-w-[160px] flex-1" value={bindLabel} onChange={e => setBindLabel(e.target.value)} placeholder="来源备注（可选）" />
                    <KButton
                      variant="primary"
                      size="sm"
                      disabled={bindingSrc}
                      onClick={async () => {
                        if (!backendOnline) { toast.info('离线演示模式下跳过绑定老源'); return }
                        if (!bindUrl.trim()) { toast.error('请填写分享链接'); return }
                        const session = detailSessionRef.current
                        const subId = detailData.subscription.id
                        setBindingSrc(true)
                        try {
                          await api.bindSubscriptionSource(subId, {
                            sourceType: bindType,
                            sourceUrl: bindUrl.trim(),
                            passCode: bindPass.trim(),
                            label: bindLabel.trim(),
                          })
                          if (detailSessionRef.current !== session) return
                          setBindUrl('')
                          setBindPass('')
                          setBindLabel('')
                          toast.success('已绑定老源')
                          await refreshDetail(subId)
                        } catch (e: any) {
                          if (detailSessionRef.current === session) toast.error(e.message)
                        } finally {
                          if (detailSessionRef.current === session) setBindingSrc(false)
                        }
                      }}
                      className="h-9 rounded-[10px]"
                    >
                      <IconLink className="h-3.5 w-3.5" /> 绑定
                    </KButton>
                  </div>
                </div>

                {detailData.sources.length === 0 ? (
                  <div className="rounded-xl border border-border bg-subtle/40 px-4 py-8 text-center text-[13px] text-muted-foreground">暂未绑定老源。</div>
                ) : (
                  <div className="divide-y divide-border/75 rounded-xl border border-border overflow-hidden">
                    {detailData.sources.map((src: SubscriptionSourceItem) => (
                      <div key={src.id} className="flex items-center justify-between gap-3 px-4 py-3 text-[12.5px]">
                        <div className="min-w-0 flex-1">
                          <div className="flex flex-wrap items-center gap-2">
                            <span className="font-medium text-foreground">{src.label || SOURCE_TYPE_LABEL[src.sourceType] || src.sourceType}</span>
                            <span className="text-[11px] text-muted-foreground">· {SOURCE_STATUS_LABEL[src.status] || src.status}</span>
                            {src.failCount > 0 && <span className="text-[11px] warning-text num">失败 {src.failCount}</span>}
                          </div>
                          <div className="mt-0.5 truncate font-mono text-[11px] text-muted-foreground">{src.sourceUrl}</div>
                        </div>
                        <KButton
                          variant="ghost"
                          size="sm"
                          className="shrink-0 destructive-text"
                          disabled={unbindingSrcId === src.id}
                          onClick={async () => {
                            if (unbindingSrcId === src.id) return
                            const session = detailSessionRef.current
                            const subId = detailData.subscription.id
                            setUnbindingSrcId(src.id)
                            try {
                              await api.unbindSubscriptionSource(subId, src.id)
                              if (detailSessionRef.current !== session) return
                              toast.success('已解绑老源')
                              await refreshDetail(subId)
                            } catch (e: any) {
                              if (detailSessionRef.current === session) toast.error(e.message)
                            } finally {
                              if (detailSessionRef.current === session) setUnbindingSrcId(null)
                            }
                          }}
                        >
                          {unbindingSrcId === src.id ? '解绑中...' : '解绑'}
                        </KButton>
                      </div>
                    ))}
                  </div>
                )}
              </div>
            )}

            {detailTab === 'offline' && (
              detailData.offlineJobs.length === 0 ? (
                <div className="rounded-xl border border-border bg-subtle/40 px-4 py-8 text-center text-[13px] text-muted-foreground">当前订阅暂无关联离线任务。</div>
              ) : (
                <div className="space-y-2.5">
                  {detailData.offlineJobs.map(j => (
                    <div key={j.id} className="space-y-2 rounded-xl border border-border/80 bg-card p-3.5 shadow-[0_1px_2px_rgba(15,23,42,0.02)]">
                      <div className="flex items-center justify-between gap-2 text-[13px]">
                        <span className="min-w-0 flex-1 truncate font-mono text-[12px] text-muted-foreground">{j.targetDir} · {PROVIDER_LABEL[j.provider] || j.provider}</span>
                        <div className="flex shrink-0 items-center gap-2">
                          <span className="min-w-[38px] text-right font-medium num">{j.progress}%</span>
                          {j.status === 'failed' && (
                            <KButton variant="outline" size="sm" disabled={retryingJobId === j.id} onClick={() => void handleRetryJob(j.id)}>
                              {retryingJobId === j.id ? '重试中...' : '重试'}
                            </KButton>
                          )}
                        </div>
                      </div>
                      <KProgress value={j.progress} tone={j.status === 'failed' ? 'danger' : 'primary'} />
                      {j.lastError && <div className="text-[12px] destructive-text">{j.lastError}</div>}
                    </div>
                  ))}
                </div>
              )
            )}
          </div>
        )}
      </KDialog>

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
