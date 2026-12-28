import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  IconBolt,
  IconCalendar,
  IconCheck,
  IconCloudDownload,
  IconEdit,
  IconLink,
  IconPause,
  IconPlay,
  IconPlus,
  IconRadar,
  IconRefresh,
  IconSearch,
  IconShare,
  IconTelegram,
  IconTrash,
  IconWarning,
} from '@/components/icons/AppIcons'
import { toast } from 'sonner'
import { useApp } from '@/data/store'
import {
  api,
  type DiscoveryHealthResponse,
  type MediaIdentifyResult,
  type SubscriptionCandidateItem,
  type SubscriptionDetailResponse,
  type SubscriptionEpisodeItem,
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
  SwitchRow,
} from '@/components/kit/KitPrimitives'
import { cn, copyText } from '@/lib/utils'

const MEDIA_TYPE_LABEL: Record<string, string> = {
  tv: '剧集',
  anime: '番剧',
  variety: '综艺',
  movie: '电影',
}

const ROUTING_LABEL: Record<string, string> = {
  prefer_primary: '主存储优先',
  match_source_drive: '同源网盘路由',
  mirror_both: '双盘镜像',
}

const SOURCE_TYPE_LABEL: Record<string, string> = {
  share_guangya: '光鸭分享',
  share_123: '123 分享',
  hgeme_detail: '磁力详情页',
  magnet_set: '磁链集合',
}

const WINDOW_STATE_LABEL: Record<string, string> = {
  UPCOMING: '待开播',
  WINDOW_ACTIVE: '追更窗口中',
  CAUGHT_UP: '已追平',
  MISSING_ALERT: '缺集告警',
  COMPLETED: '已完结',
}

const ORIGIN_LABEL: Record<string, string> = {
  old_share: '老源分享',
  old_detail: '详情页追踪',
  tg: 'Telegram',
  hgeme: '磁力站',
}

const KIND_LABEL: Record<string, string> = {
  share_guangya: '光鸭分享',
  share_123: '123 分享',
  magnet: '磁力链接',
}

const SOURCE_STATUS_LABEL: Record<string, string> = {
  active: '正常追踪',
  expired: '链接已失效',
  disabled_self_share: '自己的分享（已停用）',
  manual_disabled: '已手动停用',
}

const PROVIDER_LABEL: Record<string, string> = {
  pan123: '123 云盘',
  guangya: '光鸭云盘',
  magnet: '磁力离线',
}

const QUALITY_RANK_LABEL: Record<number, string> = {
  0: '4K',
  1: '1080P',
  2: '720P',
  3: '标清/其他',
  9: '未知',
}

const CAND_STATUS_LABEL: Record<string, { label: string; tone: 'primary' | 'success' | 'warning' | 'danger' | 'muted' }> = {
  pending_approval: { label: '待确认', tone: 'warning' },
  needs_ai_review: { label: '待 AI 裁决', tone: 'primary' },
  approved: { label: '已批准', tone: 'primary' },
  executed: { label: '已执行', tone: 'success' },
  rejected: { label: '已忽略', tone: 'muted' },
  failed: { label: '执行失败', tone: 'danger' },
}

const EP_STATUS_STYLE: Record<string, { label: string; cls: string }> = {
  verified: { label: '已验真', cls: 'border-[hsl(var(--success)/0.45)] bg-[hsl(var(--success-soft))] success-text' },
  saved: { label: '已转存', cls: 'border-[hsl(var(--success)/0.35)] bg-[hsl(var(--success-soft))] success-text' },
  offline_pending: { label: '离线中', cls: 'border-primary/40 bg-primary-soft primary-text' },
  missing: { label: '缺集', cls: 'border-[hsl(var(--warning)/0.45)] bg-[hsl(var(--warning-soft))] warning-text' },
  upcoming: { label: '未播', cls: 'border-border bg-subtle text-muted-foreground' },
}

function fmtShortTime(iso?: string): string {
  if (!iso) return '—'
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return iso
  const mm = String(d.getMonth() + 1).padStart(2, '0')
  const dd = String(d.getDate()).padStart(2, '0')
  const hh = String(d.getHours()).padStart(2, '0')
  const mi = String(d.getMinutes()).padStart(2, '0')
  return `${mm}-${dd} ${hh}:${mi}`
}

function renderSubWindowStatus(s: SubscriptionItem) {
  if (s.status === 'paused') return <StatusText tone="muted">已暂停</StatusText>
  if (s.status === 'completed' || s.windowState === 'COMPLETED') return <StatusText tone="success">已完结</StatusText>
  if (s.windowState === 'MISSING_ALERT') return <StatusText tone="danger" pulse>缺集告警</StatusText>
  if (s.windowState === 'WINDOW_ACTIVE') return <StatusText tone="primary" pulse>追更窗口中</StatusText>
  if (s.windowState === 'CAUGHT_UP') return <StatusText tone="success">已追平</StatusText>
  return <StatusText tone="muted">等待开播</StatusText>
}

interface SubFormState {
  id: string
  title: string
  aliasesText: string
  mediaType: string
  year: string
  seasonNum: string
  tmdbId: string
  bgmId: string
  primaryStorageId: string
  primaryDstPath: string
  secondaryStorageId: string
  secondaryDstPath: string
  routingPolicy: string
  linkedPipelineId: string
  autoMode: 'auto' | 'ask_first'
  zhOnly: boolean
  minQuality: string
  minSeeds: string
  allowUpgrade: boolean
  scheduleOverrideJson: string
  syncSchedule: boolean
}

function makeEmptyForm(defaultStorageId: string): SubFormState {
  return {
    id: '',
    title: '',
    aliasesText: '',
    mediaType: 'tv',
    year: '',
    seasonNum: '1',
    tmdbId: '',
    bgmId: '',
    primaryStorageId: defaultStorageId,
    primaryDstPath: '/电视剧',
    secondaryStorageId: '',
    secondaryDstPath: '',
    routingPolicy: 'prefer_primary',
    linkedPipelineId: '',
    autoMode: 'auto',
    zhOnly: true,
    minQuality: '1080p',
    minSeeds: '5',
    allowUpgrade: false,
    scheduleOverrideJson: '',
    syncSchedule: true,
  }
}

export function SubscriptionsView() {
  const { subscriptions, setSubscriptions, storages, tasks, storageName, backendOnline } = useApp()

  const [subTab, setSubTab] = useState<'list' | 'calendar' | 'offline' | 'tg'>('list')
  const [statusFilter, setStatusFilter] = useState<'all' | 'airing' | 'paused' | 'completed'>('all')
  const [keyword, setKeyword] = useState('')

  const [health, setHealth] = useState<DiscoveryHealthResponse | null>(null)
  const [checkingHealth, setCheckingHealth] = useState(false)
  const [checkingSubId, setCheckingSubId] = useState<string | null>(null)

  // Offline jobs aggregated across subscriptions
  const [allOfflineJobs, setAllOfflineJobs] = useState<Array<SubscriptionOfflineJobItem & { subTitle: string }>>([])
  const [retryingJobId, setRetryingJobId] = useState<string | null>(null)
  const [submittingCandKey, setSubmittingCandKey] = useState<string | null>(null)
  const [unbindingSrcId, setUnbindingSrcId] = useState<string | null>(null)
  const detailReqRef = useRef(0)
  const subTitleMap = useMemo(() => new Map(subscriptions.map(s => [s.id, s.title])), [subscriptions])

  // Create/Edit modal
  const [formOpen, setFormOpen] = useState(false)
  const [form, setForm] = useState<SubFormState>(() => makeEmptyForm(storages[0]?.id || 'local-default'))
  const [savingForm, setSavingForm] = useState(false)
  const [identifyBusy, setIdentifyBusy] = useState(false)
  const [identifyResults, setIdentifyResults] = useState<MediaIdentifyResult[]>([])

  // Detail modal
  const [detailOpen, setDetailOpen] = useState(false)
  const [detailTab, setDetailTab] = useState<'episodes' | 'candidates' | 'sources' | 'offline'>('episodes')
  const [detailLoading, setDetailLoading] = useState(false)
  const [detailData, setDetailData] = useState<SubscriptionDetailResponse | null>(null)
  const [refreshingSchedule, setRefreshingSchedule] = useState(false)
  const [searchingSources, setSearchingSources] = useState(false)
  const [liveCandidates, setLiveCandidates] = useState<SubscriptionCandidateItem[]>([])
  const [busyCandId, setBusyCandId] = useState<string | null>(null)

  // Bind source mini-form inside detail modal
  const [bindType, setBindType] = useState('share_123')
  const [bindUrl, setBindUrl] = useState('')
  const [bindPass, setBindPass] = useState('')
  const [bindLabel, setBindLabel] = useState('')
  const [bindingSrc, setBindingSrc] = useState(false)

  // TG channel pool
  const [tgChannels, setTgChannels] = useState<TGSourceChannelItem[]>([])
  const [tgChatRef, setTgChatRef] = useState('')
  const [tgEditingId, setTgEditingId] = useState<string | null>(null)
  const [tgTitle, setTgTitle] = useState('')
  const [tgPriority, setTgPriority] = useState('100')
  const [tgTags, setTgTags] = useState<Set<string>>(new Set(['guangya', '123', 'magnet']))
  const [tgEnabled, setTgEnabled] = useState(true)
  const [savingTg, setSavingTg] = useState(false)
  const [togglingTgId, setTogglingTgId] = useState<string | null>(null)
  const [tgSearchKw, setTgSearchKw] = useState('')
  const [tgSearchBusy, setTgSearchBusy] = useState(false)
  const [tgSearchRes, setTgSearchRes] = useState<SubscriptionCandidateItem[]>([])

  // Confirm modal
  const [confirmState, setConfirmState] = useState<null | {
    title: string
    desc: string
    confirmText: string
    action: () => Promise<void> | void
  }>(null)

  const checkChannelsHealth = useCallback(async () => {
    if (!backendOnline) {
      setHealth({
        tg: { name: 'tg', healthy: false, detail: '离线演示模式' },
        hgeme: { name: 'hgeme', healthy: false, detail: '离线演示模式' },
        providers: [],
      })
      return
    }
    setCheckingHealth(true)
    try {
      const res = await api.getTGHealth()
      setHealth(res)
    } catch (e: any) {
      toast.error(`探测通道失败：${e.message}`)
    } finally {
      setCheckingHealth(false)
    }
  }, [backendOnline])

  const loadOfflineOverview = useCallback(async () => {
    if (!backendOnline || subscriptions.length === 0) {
      setAllOfflineJobs([])
      return
    }
    try {
      const jobs = await api.listAllSubscriptionOfflineJobs()
      const merged = (jobs || []).map(j => ({ ...j, subTitle: j.subscriptionId }))
      merged.sort((a, b) => (b.updatedAt || '').localeCompare(a.updatedAt || ''))
      setAllOfflineJobs(merged)
    } catch { /* ignore */ }
  }, [backendOnline])

  const loadTGChannels = useCallback(async () => {
    if (!backendOnline) return
    try {
      setTgChannels(await api.listTGChannels(false))
    } catch (e: any) {
      toast.error(`读取 TG 频道池失败：${e.message}`)
    }
  }, [backendOnline])

  useEffect(() => {
    void checkChannelsHealth()
    void loadTGChannels()
  }, [checkChannelsHealth, loadTGChannels])

  useEffect(() => {
    if (subTab === 'offline' || allOfflineJobs.length === 0) {
      void loadOfflineOverview()
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [subTab, backendOnline, loadOfflineOverview])

  const refreshDetail = useCallback(async (subId: string) => {
    if (!backendOnline) return
    const reqId = ++detailReqRef.current
    setDetailLoading(true)
    try {
      const res = await api.getSubscription(subId)
      if (detailReqRef.current !== reqId) return
      setDetailData(res)
      setLiveCandidates([])
    } catch (e: any) {
      if (detailReqRef.current !== reqId) return
      toast.error(`加载订阅详情失败：${e.message}`)
    } finally {
      if (detailReqRef.current === reqId) setDetailLoading(false)
    }
  }, [backendOnline])

  const openDetail = (s: SubscriptionItem, tab: 'episodes' | 'candidates' | 'sources' | 'offline' = 'episodes') => {
    setDetailTab(tab)
    setDetailOpen(true)
    setDetailData({
      subscription: s,
      sources: [],
      episodes: [],
      candidates: [],
      offlineJobs: [],
    })
    setLiveCandidates([])
    setBindUrl('')
    setBindPass('')
    setBindLabel('')
    void refreshDetail(s.id)
  }

  const openCreate = () => {
    const defSt = storages.find(x => x.type === 'pan123' || x.type === 'guangya')?.id || storages[0]?.id || 'local-default'
    setForm(makeEmptyForm(defSt))
    setIdentifyResults([])
    setFormOpen(true)
  }

  const openEdit = (s: SubscriptionItem) => {
    setForm({
      id: s.id,
      title: s.title,
      aliasesText: (s.aliases || []).join(', '),
      mediaType: s.mediaType || 'tv',
      year: s.year ? String(s.year) : '',
      seasonNum: String(s.seasonNum ?? 1),
      tmdbId: s.tmdbId ? String(s.tmdbId) : '',
      bgmId: s.bgmId ? String(s.bgmId) : '',
      primaryStorageId: s.primaryStorageId,
      primaryDstPath: s.primaryDstPath,
      secondaryStorageId: s.secondaryStorageId || '',
      secondaryDstPath: s.secondaryDstPath || '',
      routingPolicy: s.routingPolicy || 'prefer_primary',
      linkedPipelineId: s.linkedPipelineId || '',
      autoMode: s.autoMode === 'ask_first' ? 'ask_first' : 'auto',
      zhOnly: Boolean(s.zhOnly),
      minQuality: s.minQuality || '1080p',
      minSeeds: String(s.minSeeds ?? 5),
      allowUpgrade: Boolean(s.allowUpgrade),
      scheduleOverrideJson: s.scheduleOverrideJson && s.scheduleOverrideJson !== '{}' ? s.scheduleOverrideJson : '',
      syncSchedule: false,
    })
    setIdentifyResults([])
    setFormOpen(true)
  }

  const runIdentify = async () => {
    const q = form.title.trim()
    if (!q) {
      toast.error('请先填写剧名再识别')
      return
    }
    if (!backendOnline) {
      toast.warning('离线演示模式下无法调用识别接口')
      return
    }
    setIdentifyBusy(true)
    try {
      const source = form.mediaType === 'anime' ? 'bangumi' : 'tmdb'
      const res = await api.identifyMedia({
        source,
        mediaType: form.mediaType === 'movie' ? 'movie' : 'tv',
        query: q,
        year: form.year.trim(),
      })
      if (res.missingKey) {
        toast.warning(res.error || '未配置 TMDB API Key，请先在插件 → 媒体刮削配置')
      }
      setIdentifyResults(res.results || [])
      if ((res.results || []).length === 0 && !res.missingKey) {
        toast.info('未检索到匹配条目，可尝试简化关键词')
      }
    } catch (e: any) {
      toast.error(`识别失败：${e.message}`)
    } finally {
      setIdentifyBusy(false)
    }
  }

  const saveForm = async () => {
    if (!form.title.trim()) {
      toast.error('订阅剧名不能为空')
      return
    }
    if (!form.primaryStorageId || !form.primaryDstPath.trim()) {
      toast.error('请选择主存储并填写目标目录')
      return
    }
    const ovRaw = form.scheduleOverrideJson.trim() || '{}'
    try {
      JSON.parse(ovRaw)
    } catch {
      toast.error('排期覆写 JSON 格式无效，请检查引号与逗号')
      return
    }
    const payload: Partial<SubscriptionItem> & { syncSchedule?: boolean } = {
      id: form.id || undefined,
      title: form.title.trim(),
      aliases: form.aliasesText.split(/[,，]/).map(s => s.trim()).filter(Boolean),
      mediaType: form.mediaType,
      year: Math.max(0, Number(form.year) || 0),
      seasonNum: Math.max(0, Number(form.seasonNum) || 0),
      tmdbId: Math.max(0, Number(form.tmdbId) || 0),
      bgmId: Math.max(0, Number(form.bgmId) || 0),
      primaryStorageId: form.primaryStorageId,
      primaryDstPath: form.primaryDstPath.trim(),
      secondaryStorageId: form.secondaryStorageId,
      secondaryDstPath: form.secondaryStorageId ? form.secondaryDstPath.trim() : '',
      routingPolicy: form.routingPolicy,
      linkedPipelineId: form.linkedPipelineId,
      autoMode: form.autoMode,
      zhOnly: form.zhOnly,
      minQuality: form.minQuality,
      minSeeds: Math.max(0, Number(form.minSeeds) || 0),
      allowUpgrade: form.allowUpgrade,
      scheduleOverrideJson: ovRaw,
      syncSchedule: !form.id && form.syncSchedule,
    }
    if (!backendOnline) {
      const localItem: SubscriptionItem = {
        id: form.id || 'sub_' + Date.now(),
        title: payload.title!,
        aliases: payload.aliases || [],
        mediaType: payload.mediaType || 'tv',
        year: payload.year || 0,
        seasonNum: payload.seasonNum ?? 1,
        tmdbId: payload.tmdbId || 0,
        bgmId: payload.bgmId || 0,
        imdbId: '',
        primaryStorageId: payload.primaryStorageId!,
        primaryDstPath: payload.primaryDstPath!,
        secondaryStorageId: payload.secondaryStorageId || '',
        secondaryDstPath: payload.secondaryDstPath || '',
        routingPolicy: payload.routingPolicy || 'prefer_primary',
        linkedPipelineId: payload.linkedPipelineId || '',
        autoMode: payload.autoMode || 'auto',
        zhOnly: Boolean(payload.zhOnly),
        minQuality: payload.minQuality || '1080p',
        minSeeds: payload.minSeeds ?? 5,
        allowUpgrade: Boolean(payload.allowUpgrade),
        scheduleOverrideJson: ovRaw,
        status: 'airing',
        windowState: 'UPCOMING',
        windowRetryCount: 0,
        lastCheckAt: '',
        nextCheckAt: '',
        lastError: '',
        createdAt: new Date().toISOString(),
        updatedAt: new Date().toISOString(),
      }
      setSubscriptions(prev =>
        form.id ? prev.map(x => (x.id === form.id ? { ...x, ...localItem } : x)) : [localItem, ...prev],
      )
      toast.success(form.id ? '订阅已更新（演示模式）' : '订阅已创建（演示模式）')
      setFormOpen(false)
      return
    }
    setSavingForm(true)
    try {
      if (form.id) {
        const res = await api.updateSubscription(form.id, payload)
        setSubscriptions(prev => prev.map(x => (x.id === res.subscription.id ? res.subscription : x)))
        toast.success('订阅配置已更新')
      } else {
        const res = await api.createSubscription(payload)
        setSubscriptions(prev => [res.subscription, ...prev.filter(x => x.id !== res.subscription.id)])
        toast.success('订阅已创建')
      }
      setFormOpen(false)
    } catch (e: any) {
      toast.error(`保存失败：${e.message}`)
    } finally {
      setSavingForm(false)
    }
  }

  const handleCheckNow = async (s: SubscriptionItem) => {
    if (!backendOnline) {
      toast.info('离线演示模式下跳过实盘追更检查')
      return
    }
    setCheckingSubId(s.id)
    try {
      const res = await api.checkSubscriptionNow(s.id)
      const msg = `检查完成：对账 ${res.reconciled} 集 · 老源命中 ${res.oldShareHits} · 新候选 ${res.newCandidates} · 自动执行 ${res.autoExecuted}`
      if (res.errors && res.errors.length > 0) {
        toast.warning(`${msg}（${res.errors.length} 条提示）`)
      } else {
        toast.success(msg)
      }
      const latest = await api.listSubscriptions()
      setSubscriptions(latest)
      if (detailOpen && detailData?.subscription.id === s.id) {
        await refreshDetail(s.id)
      }
      void loadOfflineOverview()
    } catch (e: any) {
      toast.error(`检查失败：${e.message}`)
    } finally {
      setCheckingSubId(null)
    }
  }

  const handleTogglePause = async (s: SubscriptionItem) => {
    if (!backendOnline) {
      setSubscriptions(prev =>
        prev.map(x => (x.id === s.id ? { ...x, status: x.status === 'paused' ? 'airing' : 'paused' } : x)),
      )
      return
    }
    try {
      const updated = s.status === 'paused' ? await api.resumeSubscription(s.id) : await api.pauseSubscription(s.id)
      setSubscriptions(prev => prev.map(x => (x.id === updated.id ? updated : x)))
      toast.success(updated.status === 'paused' ? '已暂停自动追更' : '已恢复自动追更')
    } catch (e: any) {
      toast.error(e.message)
    }
  }

  const handleRetryJob = async (jobId: string) => {
    setRetryingJobId(jobId)
    try {
      await api.retryOfflineJob(jobId)
      toast.success('已重新投递离线下载任务')
      await loadOfflineOverview()
      if (detailOpen && detailData?.subscription.id) {
        await refreshDetail(detailData.subscription.id)
      }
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
    return subscriptions.filter(s => {
      if (statusFilter !== 'all' && s.status !== statusFilter) return false
      if (!kw) return true
      if (s.title.toLowerCase().includes(kw)) return true
      return (s.aliases || []).some(a => a.toLowerCase().includes(kw))
    })
  }, [subscriptions, statusFilter, keyword])

  const activeOfflineJobs = useMemo(
    () => allOfflineJobs.filter(j => j.status === 'pending' || j.status === 'running'),
    [allOfflineJobs],
  )

  const calendarItems = useMemo(() => {
    return subscriptions
      .filter(s => s.status === 'airing')
      .slice()
      .sort((a, b) => (a.nextCheckAt || '9999').localeCompare(b.nextCheckAt || '9999'))
  }, [subscriptions])

  const NONE_SELECT = '__none__'
  const storageOpts = useMemo(
    () => storages.map(s => ({ value: s.id, label: `${s.name}（${s.typeLabel}）` })),
    [storages],
  )
  const optionalStorageOpts = useMemo(
    () => [{ value: NONE_SELECT, label: '不配置备选存储' }, ...storageOpts],
    [storageOpts],
  )
  const pipelineOpts = useMemo(
    () => [{ value: NONE_SELECT, label: '不自动级联任务' }, ...tasks.map(t => ({ value: t.id, label: t.name }))],
    [tasks],
  )

  return (
    <div className="space-y-5">
      {/* Header & Health Indicators */}
      <div className="flex flex-wrap items-end justify-between gap-4 pt-2">
        <div>
          <h1 className="text-[22px] font-semibold tracking-tight text-foreground">订阅</h1>
          <p className="mt-1 text-[13px] text-muted-foreground num">
            追更中 {stats.airing} · 缺集告警 {stats.alert} · 已完结 {stats.completed}
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <div className="flex items-center gap-3 rounded-lg border border-border bg-card px-3 py-1.5 text-[12px]">
            <span className="inline-flex items-center gap-1.5">
              <span className={cn('h-2 w-2 rounded-full', health?.tg?.healthy ? 'bg-[hsl(var(--success))]' : 'bg-muted-foreground/45')} />
              <span className="text-muted-foreground">TG</span>
            </span>
            <span className="inline-flex items-center gap-1.5">
              <span className={cn('h-2 w-2 rounded-full', health?.hgeme?.healthy ? 'bg-[hsl(var(--success))]' : 'bg-muted-foreground/45')} />
              <span className="text-muted-foreground">磁力站</span>
            </span>
            <button
              type="button"
              disabled={checkingHealth}
              onClick={() => void checkChannelsHealth()}
              className="inline-flex items-center gap-1 text-[12px] font-medium primary-text hover:underline disabled:opacity-50"
            >
              <IconRadar className={cn('h-3.5 w-3.5', checkingHealth && 'animate-spin')} />
              检测通道
            </button>
          </div>
          <KButton variant="primary" size="sm" onClick={openCreate}>
            <IconPlus className="h-3.5 w-3.5" /> 新建订阅
          </KButton>
        </div>
      </div>

      {/* Active Offline Banner */}
      {activeOfflineJobs.length > 0 && (
        <button
          type="button"
          onClick={() => setSubTab('offline')}
          className="flex w-full items-center justify-between gap-4 rounded-xl border border-primary/30 bg-primary-soft px-4 py-2.5 text-left transition-colors hover:bg-primary-soft/80"
        >
          <div className="flex min-w-0 items-center gap-2.5">
            <IconCloudDownload className="h-4 w-4 shrink-0 primary-text" />
            <span className="truncate text-[13px] font-medium primary-text">
              {activeOfflineJobs.length} 个云盘离线任务进行中（最新：{activeOfflineJobs[0].subTitle} · {activeOfflineJobs[0].progress}%）
            </span>
          </div>
          <div className="hidden w-32 shrink-0 sm:block">
            <KProgress value={activeOfflineJobs[0].progress} tone="primary" />
          </div>
        </button>
      )}

      {/* Sub-navigation Tabs */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="max-w-full overflow-x-auto pb-0.5">
          <KTabs
            value={subTab}
            onValueChange={v => setSubTab(v as 'list' | 'calendar' | 'offline' | 'tg')}
            layoutId="sub-main-tabs"
            items={[
              { value: 'list', label: '追更列表', count: subscriptions.length },
              { value: 'calendar', label: '播出日历', count: calendarItems.length },
              { value: 'offline', label: '离线任务', count: allOfflineJobs.length },
              { value: 'tg', label: 'TG 频道池', count: tgChannels.length },
            ]}
          />
        </div>
        {subTab === 'list' && (
          <div className="flex flex-wrap items-center gap-2">
            <div className="w-32">
              <KSelect
                value={statusFilter}
                onValueChange={v => setStatusFilter(v as 'all' | 'airing' | 'paused' | 'completed')}
                options={[
                  { value: 'all', label: '全部状态' },
                  { value: 'airing', label: '追更中' },
                  { value: 'paused', label: '已暂停' },
                  { value: 'completed', label: '已完结' },
                ]}
              />
            </div>
            <div className="relative w-52">
              <IconSearch className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" />
              <KInput
                className="h-9 pl-8 text-[13px]"
                placeholder="搜索剧名或别名..."
                value={keyword}
                onChange={e => setKeyword(e.target.value)}
              />
            </div>
          </div>
        )}
      </div>

      {/* Tab 1: Subscriptions List */}
      {subTab === 'list' && (
        filteredSubs.length === 0 ? (
          <div className="soft-card flex flex-col items-center justify-center gap-3 px-6 py-14 text-center">
            <IconCalendar className="h-8 w-8 text-muted-foreground/50" />
            <div className="text-[14px] font-medium text-foreground">暂无匹配的连载订阅</div>
            <p className="max-w-sm text-[12.5px] text-muted-foreground">
              新建订阅后可绑定老分享源或自动跨 TG / hgeme 寻源，支持高置信度自动转存与下游 STRM 级联。
            </p>
            <KButton variant="primary" size="sm" onClick={openCreate}>
              <IconPlus className="h-3.5 w-3.5" /> 创建首个订阅
            </KButton>
          </div>
        ) : (
          <div className="grid grid-cols-1 gap-3.5 lg:grid-cols-2">
            {filteredSubs.map(s => (
              <div key={s.id} className="task-card flex flex-col gap-3 p-4">
                <div className="flex items-start justify-between gap-3">
                  <div className="min-w-0">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="truncate text-[15px] font-semibold text-foreground">{s.title}</span>
                      <span className="rounded-md border border-border bg-subtle px-1.5 py-0.5 text-[11px] font-medium text-muted-foreground num">
                        S{String(s.seasonNum || 1).padStart(2, '0')}
                      </span>
                      <span className="rounded-md border border-border bg-subtle px-1.5 py-0.5 text-[11px] text-muted-foreground">
                        {MEDIA_TYPE_LABEL[s.mediaType] || s.mediaType}
                      </span>
                      {s.year > 0 && <span className="text-[12px] text-muted-foreground num">{s.year}</span>}
                    </div>
                    <div className="mt-1 truncate text-[12.5px] text-muted-foreground">
                      {storageName(s.primaryStorageId)} · <span className="font-mono text-[11.5px]">{s.primaryDstPath}</span>
                    </div>
                  </div>
                  <div className="shrink-0">{renderSubWindowStatus(s)}</div>
                </div>

                <div className="flex flex-wrap items-center gap-1.5 text-[11.5px]">
                  <span className={cn(
                    'inline-flex items-center gap-1 rounded-md border px-1.5 py-0.5 font-medium',
                    s.autoMode === 'auto'
                      ? 'border-primary/30 bg-primary-soft primary-text'
                      : 'border-border bg-subtle text-muted-foreground',
                  )}>
                    <IconBolt className="h-3 w-3" />
                    {s.autoMode === 'auto' ? '自动入库' : '先询再存'}
                  </span>
                  <span className="rounded-md border border-border bg-subtle px-1.5 py-0.5 text-muted-foreground">
                    {ROUTING_LABEL[s.routingPolicy] || s.routingPolicy}
                  </span>
                  <span className="rounded-md border border-border bg-subtle px-1.5 py-0.5 text-muted-foreground uppercase">
                    ≥{s.minQuality || '1080p'}
                  </span>
                  {s.zhOnly && (
                    <span className="rounded-md border border-border bg-subtle px-1.5 py-0.5 text-muted-foreground">仅中字</span>
                  )}
                  {s.allowUpgrade && (
                    <span className="rounded-md border border-border bg-subtle px-1.5 py-0.5 text-muted-foreground">允许洗版</span>
                  )}
                </div>

                {s.lastError && (
                  <div className="flex items-center gap-1.5 rounded-lg border border-[hsl(var(--warning)/0.4)] bg-[hsl(var(--warning-soft))] px-2.5 py-1.5 text-[12px] warning-text">
                    <IconWarning className="h-3.5 w-3.5 shrink-0" />
                    <span className="truncate">{s.lastError}</span>
                  </div>
                )}

                <div className="flex flex-wrap items-center justify-between gap-2 border-t border-border/70 pt-2.5 text-[12px] text-muted-foreground">
                  <div className="num">
                    上次 {fmtShortTime(s.lastCheckAt)} · 下次 {fmtShortTime(s.nextCheckAt)}
                  </div>
                  <div className="flex flex-wrap items-center gap-1">
                    <KButton variant="outline" size="sm" disabled={checkingSubId === s.id} onClick={() => void handleCheckNow(s)}>
                      <IconRefresh className={cn('h-3.5 w-3.5', checkingSubId === s.id && 'animate-spin')} />
                      {checkingSubId === s.id ? '检查中' : '立即检查'}
                    </KButton>
                    <KButton variant="outline" size="sm" onClick={() => openDetail(s, 'episodes')}>
                      详情与候选
                    </KButton>
                    <KButton
                      variant="ghost"
                      size="icon"
                      title={s.status === 'paused' ? '恢复追更' : '暂停追更'}
                      aria-label={s.status === 'paused' ? '恢复追更' : '暂停追更'}
                      onClick={() => void handleTogglePause(s)}
                    >
                      {s.status === 'paused' ? <IconPlay className="h-3.5 w-3.5" /> : <IconPause className="h-3.5 w-3.5" />}
                    </KButton>
                    <KButton variant="ghost" size="icon" title="编辑订阅" aria-label="编辑订阅" onClick={() => openEdit(s)}>
                      <IconEdit className="h-3.5 w-3.5" />
                    </KButton>
                    <KButton
                      variant="ghost"
                      size="icon"
                      title="删除订阅"
                      aria-label="删除订阅"
                      className="destructive-text"
                      onClick={() =>
                        setConfirmState({
                          title: `删除订阅「${s.title}」`,
                          desc: '仅移除订阅跟踪记录，绝不会删除网盘中已落盘的视频文件。可在操作账本中一键撤销。',
                          confirmText: '确认删除',
                          action: async () => {
                            if (backendOnline) {
                              await api.deleteSubscription(s.id)
                            }
                            setSubscriptions(prev => prev.filter(x => x.id !== s.id))
                            toast.success('已删除订阅记录')
                          },
                        })
                      }
                    >
                      <IconTrash className="h-3.5 w-3.5" />
                    </KButton>
                  </div>
                </div>
              </div>
            ))}
          </div>
        )
      )}

      {/* Tab 2: Broadcast Calendar */}
      {subTab === 'calendar' && (
        <div className="soft-card divide-y divide-border/75 overflow-hidden">
          {calendarItems.length === 0 ? (
            <div className="px-5 py-12 text-center text-[13px] text-muted-foreground">当前没有处于追更中的订阅。</div>
          ) : (
            calendarItems.map(s => (
              <div
                key={s.id}
                role="button"
                tabIndex={0}
                onClick={() => openDetail(s, 'episodes')}
                onKeyDown={e => {
                  if (e.key === 'Enter' || e.key === ' ') {
                    e.preventDefault()
                    openDetail(s, 'episodes')
                  }
                }}
                className="flex cursor-pointer flex-wrap items-center justify-between gap-3 px-5 py-3.5 transition-colors hover:bg-subtle/60 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring/45"
              >
                <div className="min-w-0">
                  <div className="flex items-center gap-2">
                    <span className="truncate text-[14.5px] font-medium text-foreground">{s.title}</span>
                    <span className="text-[12px] text-muted-foreground num">S{String(s.seasonNum || 1).padStart(2, '0')}</span>
                    <span className="rounded bg-subtle px-1.5 py-0.5 text-[11px] text-muted-foreground">{MEDIA_TYPE_LABEL[s.mediaType] || s.mediaType}</span>
                  </div>
                  <div className="mt-0.5 text-[12px] text-muted-foreground num">
                    下次检查：{fmtShortTime(s.nextCheckAt)} · {storageName(s.primaryStorageId)} {s.primaryDstPath}
                  </div>
                </div>
                {renderSubWindowStatus(s)}
              </div>
            ))
          )}
        </div>
      )}

      {/* Tab 3: Offline Jobs */}
      {subTab === 'offline' && (
        <div className="space-y-3">
          <div className="flex items-center justify-between">
            <p className="text-[12.5px] text-muted-foreground">汇总所有订阅自动或人工投递的云盘磁力离线任务进度。</p>
            <KButton variant="outline" size="sm" onClick={() => void loadOfflineOverview()}>
              <IconRefresh className="h-3.5 w-3.5" /> 刷新列表
            </KButton>
          </div>
          <div className="soft-card divide-y divide-border/75 overflow-hidden">
            {allOfflineJobs.length === 0 ? (
              <div className="px-5 py-12 text-center text-[13px] text-muted-foreground">暂无云盘离线任务记录。</div>
            ) : (
              allOfflineJobs.map(j => (
                <div key={j.id} className="space-y-2 px-5 py-3.5">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="min-w-0">
                      <div className="flex items-center gap-2">
                        <span className="font-medium text-[14px] text-foreground">{subTitleMap.get(j.subscriptionId) || j.subTitle}</span>
                        <span className="rounded bg-subtle px-1.5 py-0.5 text-[11px] text-muted-foreground">{PROVIDER_LABEL[j.provider] || j.provider}</span>
                        {j.episodes && j.episodes.length > 0 && (
                          <span className="text-[12px] text-muted-foreground num">EP {j.episodes.join(',')}</span>
                        )}
                      </div>
                      <div className="mt-0.5 truncate font-mono text-[11.5px] text-muted-foreground">
                        {j.targetDir} · {j.magnetUrl}
                      </div>
                    </div>
                    <div className="flex items-center gap-2">
                      <StatusText tone={j.status === 'completed' || j.status === 'archived' ? 'success' : j.status === 'failed' ? 'danger' : 'primary'}>
                        {j.status === 'completed' || j.status === 'archived' ? '已完成' : j.status === 'failed' ? '失败' : `${j.progress}%`}
                      </StatusText>
                      {j.status === 'failed' && (
                        <KButton variant="outline" size="sm" disabled={retryingJobId === j.id} onClick={() => void handleRetryJob(j.id)}>
                          {retryingJobId === j.id ? '重试中...' : '重试'}
                        </KButton>
                      )}
                    </div>
                  </div>
                  <KProgress value={j.progress} tone={j.status === 'failed' ? 'danger' : j.status === 'completed' || j.status === 'archived' ? 'success' : 'primary'} />
                  {j.lastError && <div className="text-[12px] destructive-text">{j.lastError}</div>}
                </div>
              ))
            )}
          </div>
        </div>
      )}

      {/* Tab 4: TG Channel Pool */}
      {subTab === 'tg' && (
        <div className="space-y-4">
          <div className="soft-card space-y-3 p-5">
            <div>
              <h2 className="flex items-center gap-2 text-[15.5px] font-semibold text-foreground">
                <IconTelegram className="h-[18px] w-[18px] primary-text" /> 新增或更新 TG 资源频道
              </h2>
              <p className="mt-0.5 text-[12.5px] text-muted-foreground">填入频道用户名（如 @duck_pan）或数字 ID（如 -100xxxx），供 Telegram 检索服务按优先级并行搜索。</p>
            </div>
            <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
              <div className="space-y-1">
                <label className="text-[12px] font-medium text-muted-foreground">频道用户名或 ID</label>
                <KInput className="font-mono text-[12px]" value={tgChatRef} onChange={e => setTgChatRef(e.target.value)} placeholder="@duck_pan" />
              </div>
              <div className="space-y-1">
                <label className="text-[12px] font-medium text-muted-foreground">备注名称</label>
                <KInput value={tgTitle} onChange={e => setTgTitle(e.target.value)} placeholder="鸭鸭资源频道" />
              </div>
              <div className="space-y-1">
                <label className="text-[12px] font-medium text-muted-foreground">优先级（越小越靠前）</label>
                <KInput type="number" className="num" value={tgPriority} onChange={e => setTgPriority(e.target.value)} />
              </div>
            </div>
            <div className="flex flex-wrap items-center justify-between gap-3 pt-1">
              <div className="flex flex-wrap items-center gap-4 text-[12.5px]">
                {(['guangya', '123', 'magnet'] as const).map(tag => (
                  <label key={tag} className="inline-flex cursor-pointer items-center gap-1.5 text-muted-foreground">
                    <KCheckbox
                      checked={tgTags.has(tag)}
                      onCheckedChange={checked => {
                        setTgTags(prev => {
                          const next = new Set(prev)
                          if (checked) next.add(tag)
                          else next.delete(tag)
                          return next
                        })
                      }}
                    />
                    <span>{tag === 'guangya' ? '光鸭' : tag === '123' ? '123盘' : '磁力'}</span>
                  </label>
                ))}
                <label className="inline-flex cursor-pointer items-center gap-1.5 text-muted-foreground">
                  <KCheckbox checked={tgEnabled} onCheckedChange={setTgEnabled} />
                  <span>启用</span>
                </label>
              </div>
              <div className="flex items-center gap-2">
                {tgEditingId && (
                  <KButton
                    variant="outline"
                    size="sm"
                    onClick={() => {
                      setTgEditingId(null)
                      setTgChatRef('')
                      setTgTitle('')
                      setTgPriority('100')
                      setTgTags(new Set(['guangya', '123', 'magnet']))
                      setTgEnabled(true)
                    }}
                  >
                    取消编辑
                  </KButton>
                )}
                <KButton
                  variant="primary"
                  size="sm"
                  disabled={savingTg}
                  onClick={async () => {
                    if (!tgChatRef.trim()) {
                      toast.error('请填写频道用户名或 ID')
                      return
                    }
                    if (!backendOnline) {
                      toast.info('离线演示模式下跳过保存')
                      return
                    }
                    const prioVal = tgPriority.trim() === '' ? 100 : Math.max(0, Number(tgPriority))
                    if (!Number.isFinite(prioVal)) {
                      toast.error('优先级需为非负数字')
                      return
                    }
                    setSavingTg(true)
                    try {
                      await api.upsertTGChannel({
                        ...(tgEditingId ? { id: tgEditingId } : {}),
                        chatRef: tgChatRef.trim(),
                        title: tgTitle.trim(),
                        driveTags: Array.from(tgTags),
                        priority: prioVal,
                        enabled: tgEnabled,
                      })
                      setTgEditingId(null)
                      setTgChatRef('')
                      setTgTitle('')
                      setTgPriority('100')
                      await loadTGChannels()
                      toast.success('TG 频道已保存')
                    } catch (e: any) {
                      toast.error(e.message)
                    } finally {
                      setSavingTg(false)
                    }
                  }}
                >
                  <IconPlus className="h-3.5 w-3.5" /> {savingTg ? '保存中...' : tgEditingId ? '保存修改' : '加入频道池'}
                </KButton>
              </div>
            </div>
          </div>

          <div className="soft-card divide-y divide-border/75 overflow-hidden">
            {tgChannels.length === 0 ? (
              <div className="px-5 py-10 text-center text-[13px] text-muted-foreground">暂未配置 TG 资源频道。</div>
            ) : (
              tgChannels.map(ch => (
                <div key={ch.id} className="flex flex-wrap items-center justify-between gap-3 px-5 py-3.5">
                  <div className="min-w-0">
                    <div className="flex items-center gap-2">
                      <span className="font-medium text-[14px] text-foreground">{ch.title || ch.chatRef}</span>
                      <code className="font-mono text-[12px] text-muted-foreground">{ch.chatRef}</code>
                      <span className="rounded bg-subtle px-1.5 py-0.5 text-[11px] text-muted-foreground num">P{ch.priority}</span>
                    </div>
                    <div className="mt-0.5 flex flex-wrap items-center gap-2 text-[11.5px] text-muted-foreground">
                      <span>{(ch.driveTags || []).join(' / ')}</span>
                      {ch.lastError && <span className="destructive-text">{ch.lastError}</span>}
                    </div>
                  </div>
                  <div className="flex items-center gap-2">
                    <KButton
                      variant="ghost"
                      size="icon"
                      title="编辑频道"
                      aria-label={`编辑频道 ${ch.chatRef}`}
                      onClick={() => {
                        setTgEditingId(ch.id)
                        setTgChatRef(ch.chatRef)
                        setTgTitle(ch.title || '')
                        setTgPriority(String(ch.priority ?? 100))
                        setTgTags(new Set(ch.driveTags && ch.driveTags.length > 0 ? ch.driveTags : ['guangya', '123', 'magnet']))
                        setTgEnabled(Boolean(ch.enabled))
                        toast.info(`已载入「${ch.title || ch.chatRef}」到上方表单`)
                      }}
                    >
                      <IconEdit className="h-3.5 w-3.5" />
                    </KButton>
                    <KButton
                      variant="outline"
                      size="sm"
                      disabled={togglingTgId === ch.id}
                      onClick={async () => {
                        if (!backendOnline) { toast.info('离线演示模式下跳过修改'); return }
                        setTogglingTgId(ch.id)
                        try {
                          await api.upsertTGChannel({ ...ch, enabled: !ch.enabled })
                          await loadTGChannels()
                        } catch (e: any) {
                          toast.error(e.message)
                        } finally {
                          setTogglingTgId(null)
                        }
                      }}
                    >
                      {ch.enabled ? '已启用' : '已停用'}
                    </KButton>
                    <KButton
                      variant="ghost"
                      size="icon"
                      className="destructive-text"
                      aria-label="删除频道"
                      onClick={() =>
                        setConfirmState({
                          title: `移除频道「${ch.chatRef}」`,
                          desc: '仅从检索池移除，不影响 Telegram 账号自身关注关系。',
                          confirmText: '确认移除',
                          action: async () => {
                            await api.deleteTGChannel(ch.id)
                            await loadTGChannels()
                            toast.success('已移除 TG 频道')
                          },
                        })
                      }
                    >
                      <IconTrash className="h-3.5 w-3.5" />
                    </KButton>
                  </div>
                </div>
              ))
            )}
          </div>

          <div className="soft-card space-y-3 p-5">
            <div className="text-[14.5px] font-semibold text-foreground">即时 TG 检索测试</div>
            <div className="flex flex-wrap gap-2">
              <KInput
                className="min-w-[200px] flex-1"
                placeholder="输入片名关键词测试资源解析..."
                value={tgSearchKw}
                onChange={e => setTgSearchKw(e.target.value)}
              />
              <KButton
                variant="primary"
                size="sm"
                disabled={tgSearchBusy}
                onClick={async () => {
                  if (!tgSearchKw.trim()) {
                    toast.error('请输入关键词')
                    return
                  }
                  if (!backendOnline) {
                    toast.info('离线演示模式下跳过检索')
                    return
                  }
                  setTgSearchBusy(true)
                  try {
                    const res = await api.searchTG(tgSearchKw.trim())
                    setTgSearchRes(res.candidates || [])
                    toast.success(`解析到 ${res.count || 0} 条候选资源`)
                  } catch (e: any) {
                    toast.error(`检索失败：${e.message}`)
                  } finally {
                    setTgSearchBusy(false)
                  }
                }}
              >
                <IconSearch className="h-3.5 w-3.5" /> {tgSearchBusy ? '检索中...' : '即时检索'}
              </KButton>
            </div>
            {tgSearchRes.length > 0 && (
              <div className="divide-y divide-border/70 rounded-lg border border-border bg-subtle/40">
                {tgSearchRes.slice(0, 10).map((c, idx) => (
                  <div key={c.fingerprint || idx} className="flex items-start justify-between gap-2 px-3 py-2 text-[12px]">
                    <div className="min-w-0 flex-1 space-y-0.5">
                      <div className="flex items-center gap-2">
                        <span className="truncate font-medium text-foreground">{c.title}</span>
                        <span className="shrink-0 rounded bg-card px-1.5 py-0.5 text-[11px] text-muted-foreground">{KIND_LABEL[c.kind] || c.kind}</span>
                      </div>
                      <div className="truncate font-mono text-[11px] text-muted-foreground">{c.url}</div>
                    </div>
                    <KButton
                      variant="ghost"
                      size="sm"
                      className="shrink-0"
                      onClick={() => void copyText(c.url, '已复制资源链接')}
                    >
                      复制链接
                    </KButton>
                  </div>
                ))}
              </div>
            )}
          </div>
        </div>
      )}

      {/* Create / Edit Subscription Modal */}
      <KDialog
        open={formOpen}
        onOpenChange={v => !v && setFormOpen(false)}
        title={form.id ? '编辑连载订阅' : '新建连载订阅'}
        className="!w-[min(700px,calc(100vw-24px))]"
        footer={
          <>
            <span className="text-[12px] text-muted-foreground">高置信度候选按策略自动入库，灰区自动进入 AI 裁决队列</span>
            <div className="flex items-center gap-2">
              <KButton variant="outline" onClick={() => setFormOpen(false)}>取消</KButton>
              <KButton variant="primary" disabled={savingForm} onClick={() => void saveForm()}>
                {savingForm ? '保存中...' : '保存订阅'}
              </KButton>
            </div>
          </>
        }
      >
        <div className="min-h-0 flex-1 space-y-4 overflow-y-auto px-5 py-4 [scrollbar-gutter:stable]">
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-[minmax(0,1fr)_auto]">
            <div className="space-y-1">
              <label className="text-[12px] font-medium text-muted-foreground">剧名</label>
              <KInput value={form.title} onChange={e => setForm(p => ({ ...p, title: e.target.value }))} placeholder="例如：葬送的芙莉莲" />
            </div>
            <div className="flex items-end">
              <KButton variant="outline" disabled={identifyBusy} onClick={() => void runIdentify()}>
                <IconSearch className="h-3.5 w-3.5" /> {identifyBusy ? '识别中...' : 'TMDB/Bangumi 识别'}
              </KButton>
            </div>
          </div>

          {identifyResults.length > 0 && (
            <div className="max-h-40 divide-y divide-border/70 overflow-y-auto rounded-lg border border-border bg-subtle/60">
              {identifyResults.slice(0, 6).map((item, idx) => (
                <button
                  key={`${item.provider}_${item.tmdbId || item.bangumiId || idx}`}
                  type="button"
                  onClick={() => {
                    setForm(p => ({
                      ...p,
                      title: item.title || p.title,
                      year: item.year ? String(item.year) : p.year,
                      tmdbId: item.provider === 'tmdb' && item.tmdbId ? String(item.tmdbId) : p.tmdbId,
                      bgmId: item.provider === 'bangumi' && (item.bangumiId || item.tmdbId) ? String(item.bangumiId || item.tmdbId) : p.bgmId,
                    }))
                    setIdentifyResults([])
                    toast.success(`已填入「${item.title}」`)
                  }}
                  className="flex w-full items-center justify-between gap-2 px-3 py-2 text-left text-[12.5px] hover:bg-muted/70"
                >
                  <span className="truncate font-medium text-foreground">{item.title} {item.year ? `(${item.year})` : ''}</span>
                  <span className="shrink-0 text-[11px] text-muted-foreground">
                    {item.provider === 'bangumi' ? 'Bangumi' : 'TMDB'} #{item.provider === 'bangumi' ? (item.bangumiId || item.tmdbId || '') : (item.tmdbId || '')}
                  </span>
                </button>
              ))}
            </div>
          )}

          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <div className="space-y-1">
              <label className="text-[12px] font-medium text-muted-foreground">别名（逗号分隔，提升检索命中）</label>
              <KInput value={form.aliasesText} onChange={e => setForm(p => ({ ...p, aliasesText: e.target.value }))} placeholder="Frieren, フリーレン" />
            </div>
            <div className="space-y-1">
              <label className="text-[12px] font-medium text-muted-foreground">媒体类型</label>
              <KSelect
                value={form.mediaType}
                onValueChange={v => setForm(p => ({ ...p, mediaType: v }))}
                options={[
                  { value: 'tv', label: '电视剧' },
                  { value: 'anime', label: '番剧动画' },
                  { value: 'variety', label: '综艺节目' },
                  { value: 'movie', label: '电影' },
                ]}
              />
            </div>
          </div>

          <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
            <div className="space-y-1">
              <label className="text-[12px] font-medium text-muted-foreground">季号</label>
              <KInput type="number" min={0} className="num" value={form.seasonNum} onChange={e => setForm(p => ({ ...p, seasonNum: e.target.value }))} />
            </div>
            <div className="space-y-1">
              <label className="text-[12px] font-medium text-muted-foreground">年份</label>
              <KInput type="number" min={0} className="num" value={form.year} onChange={e => setForm(p => ({ ...p, year: e.target.value }))} placeholder="2026" />
            </div>
            <div className="space-y-1">
              <label className="text-[12px] font-medium text-muted-foreground">TMDB ID</label>
              <KInput type="number" className="num" value={form.tmdbId} onChange={e => setForm(p => ({ ...p, tmdbId: e.target.value }))} />
            </div>
            <div className="space-y-1">
              <label className="text-[12px] font-medium text-muted-foreground">Bangumi ID</label>
              <KInput type="number" className="num" value={form.bgmId} onChange={e => setForm(p => ({ ...p, bgmId: e.target.value }))} />
            </div>
          </div>

          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <div className="space-y-1">
              <label className="text-[12px] font-medium text-muted-foreground">主存储</label>
              <KSelect value={form.primaryStorageId} onValueChange={v => setForm(p => ({ ...p, primaryStorageId: v }))} options={storageOpts} />
            </div>
            <div className="space-y-1">
              <label className="text-[12px] font-medium text-muted-foreground">主目标目录</label>
              <KInput className="font-mono text-[12px]" value={form.primaryDstPath} onChange={e => setForm(p => ({ ...p, primaryDstPath: e.target.value }))} placeholder="/电视剧/剧名/Season 01" />
            </div>
            <div className="space-y-1">
              <label className="text-[12px] font-medium text-muted-foreground">备选存储（可选）</label>
              <KSelect
                value={form.secondaryStorageId || NONE_SELECT}
                onValueChange={v => setForm(p => ({ ...p, secondaryStorageId: v === NONE_SELECT ? '' : v }))}
                options={optionalStorageOpts}
              />
            </div>
            <div className="space-y-1">
              <label className="text-[12px] font-medium text-muted-foreground">备选目标目录</label>
              <KInput className="font-mono text-[12px]" disabled={!form.secondaryStorageId} value={form.secondaryDstPath} onChange={e => setForm(p => ({ ...p, secondaryDstPath: e.target.value }))} placeholder="/电视剧/剧名/Season 01" />
            </div>
          </div>

          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <div className="space-y-1">
              <label className="text-[12px] font-medium text-muted-foreground">路由策略</label>
              <KSelect
                value={form.routingPolicy}
                onValueChange={v => setForm(p => ({ ...p, routingPolicy: v }))}
                options={[
                  { value: 'prefer_primary', label: '主存储优先' },
                  { value: 'match_source_drive', label: '同源网盘路由（光鸭→光鸭 / 123→123）' },
                  { value: 'mirror_both', label: '双盘镜像' },
                ]}
              />
            </div>
            <div className="space-y-1">
              <label className="text-[12px] font-medium text-muted-foreground">级联下游任务（转存后自动触发）</label>
              <KSelect
                value={form.linkedPipelineId || NONE_SELECT}
                onValueChange={v => setForm(p => ({ ...p, linkedPipelineId: v === NONE_SELECT ? '' : v }))}
                options={pipelineOpts}
              />
            </div>
          </div>

          <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
            <div className="space-y-1 sm:col-span-1">
              <label className="text-[12px] font-medium text-muted-foreground">最低画质</label>
              <KSelect
                value={form.minQuality}
                onValueChange={v => setForm(p => ({ ...p, minQuality: v }))}
                options={[
                  { value: '4k', label: '仅 4K' },
                  { value: '1080p', label: '≥ 1080P' },
                  { value: '720p', label: '≥ 720P' },
                  { value: 'all', label: '不限画质' },
                ]}
              />
            </div>
            <div className="space-y-1 sm:col-span-1">
              <label className="text-[12px] font-medium text-muted-foreground">最低做种数（磁力）</label>
              <KInput type="number" min={0} className="num" value={form.minSeeds} onChange={e => setForm(p => ({ ...p, minSeeds: e.target.value }))} />
            </div>
            <div className="space-y-1 sm:col-span-1">
              <label className="text-[12px] font-medium text-muted-foreground">入库模式</label>
              <KTabs
                fullWidth
                value={form.autoMode}
                onValueChange={v => setForm(p => ({ ...p, autoMode: v as 'auto' | 'ask_first' }))}
                items={[
                  { value: 'auto', label: '自动入库' },
                  { value: 'ask_first', label: '人工确认' },
                ]}
              />
            </div>
          </div>

          <div className="rounded-xl border border-border bg-subtle/40 px-4">
            <SwitchRow title="仅匹配中字 / 国语资源" checked={form.zhOnly} onCheckedChange={v => setForm(p => ({ ...p, zhOnly: v }))} />
            <SwitchRow title="允许高质量洗版（旧文件延迟进清理队列）" checked={form.allowUpgrade} onCheckedChange={v => setForm(p => ({ ...p, allowUpgrade: v }))} />
            {!form.id && (
              <SwitchRow title="保存后立即同步播出排期" checked={form.syncSchedule} onCheckedChange={v => setForm(p => ({ ...p, syncSchedule: v }))} />
            )}
          </div>

          <div className="space-y-1">
            <label className="text-[12px] font-medium text-muted-foreground">排期覆写 JSON（可选，覆盖 TMDB 延误）</label>
            <KInput
              className="font-mono text-[12px]"
              value={form.scheduleOverrideJson}
              onChange={e => setForm(p => ({ ...p, scheduleOverrideJson: e.target.value }))}
              placeholder='{"days":[5],"time":"12:00","delay_min":30}'
            />
          </div>
        </div>
      </KDialog>

      {/* Detail & Candidates Modal */}
      <KDialog
        open={detailOpen}
        onOpenChange={v => {
          if (!v) {
            detailReqRef.current += 1
            setDetailOpen(false)
          }
        }}
        title={detailData ? `订阅详情 · ${detailData.subscription.title}` : '订阅详情'}
        className="!w-[min(780px,calc(100vw-24px))] sm:h-[min(680px,calc(100vh-48px))]"
        footer={
          detailData ? (
            <>
              <span className="text-[12px] text-muted-foreground num">
                上次检查 {fmtShortTime(detailData.subscription.lastCheckAt)} · {WINDOW_STATE_LABEL[detailData.subscription.windowState] || detailData.subscription.windowState}
              </span>
              <div className="flex flex-wrap items-center gap-2">
                <KButton
                  variant="outline"
                  onClick={() => {
                    const target = detailData.subscription
                    setDetailOpen(false)
                    openEdit(target)
                  }}
                >
                  <IconEdit className="h-3.5 w-3.5" /> 编辑订阅
                </KButton>
                <KButton
                  variant="outline"
                  disabled={checkingSubId === detailData.subscription.id}
                  onClick={() => void handleCheckNow(detailData.subscription)}
                >
                  <IconRefresh className={cn('h-3.5 w-3.5', checkingSubId === detailData.subscription.id && 'animate-spin')} />
                  {checkingSubId === detailData.subscription.id ? '检查中' : '立即检查'}
                </KButton>
                <KButton variant="primary" onClick={() => { detailReqRef.current += 1; setDetailOpen(false) }}>关闭</KButton>
              </div>
            </>
          ) : undefined
        }
      >
        {detailData && (
          <div className="min-h-0 flex-1 space-y-4 overflow-y-auto px-5 py-4 [scrollbar-gutter:stable]">
            <div className="overflow-x-auto pb-0.5">
              <KTabs
                value={detailTab}
                onValueChange={v => setDetailTab(v as 'episodes' | 'candidates' | 'sources' | 'offline')}
                items={[
                  { value: 'episodes', label: '分集进度', count: detailData.episodes.length },
                  {
                    value: 'candidates',
                    label: '候选资源',
                    count: (() => {
                      const seen = new Set(detailData.candidates.map(x => x.fingerprint || x.url))
                      const extra = liveCandidates.filter(x => !seen.has(x.fingerprint || x.url))
                      return detailData.candidates.length + extra.length
                    })(),
                  },
                  { value: 'sources', label: '已绑定老源', count: detailData.sources.length },
                  { value: 'offline', label: '关联离线', count: detailData.offlineJobs.length },
                ]}
              />
            </div>

            {detailLoading && (
              <div className="py-4 text-center text-[12.5px] text-muted-foreground">正在加载最新数据...</div>
            )}

            {detailTab === 'episodes' && (
              <div className="space-y-3">
                <div className="flex items-center justify-between">
                  <div className="text-[12.5px] text-muted-foreground">绿=已验真 · 蓝=离线中 · 橙=缺集 · 灰=未播</div>
                  <KButton
                    variant="outline"
                    size="sm"
                    disabled={refreshingSchedule}
                    onClick={async () => {
                      if (!backendOnline) { toast.info('离线演示模式下跳过刷新排期'); return }
                      setRefreshingSchedule(true)
                      try {
                        const res = await api.refreshSubscriptionSchedule(detailData.subscription.id)
                        toast.success(`排期已刷新，共 ${res.episodeCount} 集`)
                        await refreshDetail(detailData.subscription.id)
                      } catch (e: any) {
                        toast.error(e.message)
                      } finally {
                        setRefreshingSchedule(false)
                      }
                    }}
                  >
                    <IconRefresh className={cn('h-3.5 w-3.5', refreshingSchedule && 'animate-spin')} /> 刷新排期
                  </KButton>
                </div>
                {detailData.episodes.length === 0 ? (
                  <div className="rounded-xl border border-border bg-subtle/40 px-4 py-8 text-center text-[13px] text-muted-foreground">
                    暂无分集排期记录，点击上方「刷新排期」同步 TMDB / Bangumi 播出日历。
                  </div>
                ) : (
                  <div className="grid grid-cols-4 gap-2 sm:grid-cols-6 md:grid-cols-8">
                    {detailData.episodes.map((ep: SubscriptionEpisodeItem) => {
                      const st = EP_STATUS_STYLE[ep.status] || EP_STATUS_STYLE.upcoming
                      return (
                        <div
                          key={ep.id}
                          title={`S${String(ep.seasonNum).padStart(2, '0')}E${String(ep.episodeNum).padStart(2, '0')} ${ep.title || ''} (${st.label}) ${ep.airDate || ''}`}
                          className={cn('flex flex-col items-center rounded-lg border px-2 py-2 text-center num', st.cls)}
                        >
                          <span className="text-[13px] font-semibold">E{String(ep.episodeNum).padStart(2, '0')}</span>
                          <span className="text-[10.5px]">{st.label}</span>
                        </div>
                      )
                    })}
                  </div>
                )}
              </div>
            )}

            {detailTab === 'candidates' && (
              <div className="space-y-3">
                <div className="flex items-center justify-between">
                  <div className="text-[12.5px] text-muted-foreground">按综合得分降序展示，高置信度候选可自动或一键执行转存。</div>
                  <KButton
                    variant="outline"
                    size="sm"
                    disabled={searchingSources}
                    onClick={async () => {
                      if (!backendOnline) { toast.info('离线演示模式下跳过跨源搜新'); return }
                      setSearchingSources(true)
                      try {
                        const res = await api.searchSubscriptionSources(detailData.subscription.id)
                        setLiveCandidates(res.candidates || [])
                        toast.success(`跨源搜新完成：命中 ${res.candidates?.length || 0} 条`)
                      } catch (e: any) {
                        toast.error(e.message)
                      } finally {
                        setSearchingSources(false)
                      }
                    }}
                  >
                    <IconSearch className={cn('h-3.5 w-3.5', searchingSources && 'animate-pulse')} /> 跨源搜新
                  </KButton>
                </div>

                {(() => {
                  const seen = new Set<string>()
                  const merged: SubscriptionCandidateItem[] = []
                  for (const item of [...detailData.candidates, ...liveCandidates]) {
                    const key = item.fingerprint || item.url
                    if (key && seen.has(key)) continue
                    if (key) seen.add(key)
                    merged.push(item)
                  }
                  if (merged.length === 0) {
                    return (
                      <div className="rounded-xl border border-border bg-subtle/40 px-4 py-8 text-center text-[13px] text-muted-foreground">
                        暂无候选资源，可点击「跨源搜新」或「立即检查」。
                      </div>
                    )
                  }
                  return (
                    <div className="space-y-2.5">
                      {merged.map((c, idx) => {
                        const stInfo = CAND_STATUS_LABEL[c.status] || { label: c.status || '即时搜得', tone: 'primary' as const }
                        const zh = Boolean(c.hasZhSub || c.hasChineseSub)
                        const isShare = c.kind === 'share_123' || c.kind === 'share_guangya'
                        const isMagnet = c.kind === 'magnet'
                        return (
                          <div key={c.id || c.fingerprint || idx} className="rounded-xl border border-border bg-card p-3.5 space-y-2">
                            <div className="flex items-start justify-between gap-2">
                              <div className="min-w-0">
                                <div className="text-[13.5px] font-medium text-foreground">{c.title}</div>
                                <div className="mt-1 flex flex-wrap items-center gap-1.5 text-[11px] text-muted-foreground">
                                  <span className="rounded bg-subtle px-1.5 py-0.5">{ORIGIN_LABEL[c.origin] || c.origin}</span>
                                  <span className="rounded bg-subtle px-1.5 py-0.5">{KIND_LABEL[c.kind] || c.kind}</span>
                                  <span className="rounded bg-subtle px-1.5 py-0.5">{QUALITY_RANK_LABEL[c.qualityRank] || '其他'}</span>
                                  {c.episodes && c.episodes.length > 0 && (
                                    <span className="rounded bg-subtle px-1.5 py-0.5 num">E{c.episodes.join(',')}</span>
                                  )}
                                  {c.sizeBytes > 0 && (
                                    <span className="rounded bg-subtle px-1.5 py-0.5 num">{(c.sizeBytes / 1073741824).toFixed(2)} GB</span>
                                  )}
                                  {c.seeds > 0 && (
                                    <span className="rounded bg-subtle px-1.5 py-0.5 num">做种 {c.seeds}</span>
                                  )}
                                  {zh && <span className="rounded bg-primary-soft px-1.5 py-0.5 primary-text">中字</span>}
                                  {c.activityLabel && <span className="rounded bg-subtle px-1.5 py-0.5">{c.activityLabel}</span>}
                                  <span className="num">置信 {((c.confidence || 0) * 100).toFixed(0)}%</span>
                                </div>
                              </div>
                              <StatusText tone={stInfo.tone}>{stInfo.label}</StatusText>
                            </div>
                            <div className="truncate font-mono text-[11px] text-muted-foreground">{c.url}</div>
                            {c.decisionNote && (
                              <div className="text-[11.5px] text-muted-foreground">备注：{c.decisionNote}</div>
                            )}
                            {c.id && (c.status === 'pending_approval' || c.status === 'needs_ai_review' || c.status === 'failed') ? (
                              <div className="flex flex-wrap items-center justify-end gap-2 pt-1">
                                <KButton
                                  variant="ghost"
                                  size="sm"
                                  disabled={busyCandId === c.id}
                                  onClick={async () => {
                                    if (!backendOnline) { toast.info('离线演示模式下跳过操作'); return }
                                    setBusyCandId(c.id)
                                    try {
                                      await api.rejectSubscriptionCandidate(detailData.subscription.id, c.id, '人工忽略')
                                      toast.success('已忽略该候选')
                                      await refreshDetail(detailData.subscription.id)
                                    } catch (e: any) {
                                      toast.error(e.message)
                                    } finally {
                                      setBusyCandId(null)
                                    }
                                  }}
                                >
                                  忽略
                                </KButton>
                                <KButton
                                  variant="primary"
                                  size="sm"
                                  disabled={busyCandId === c.id}
                                  onClick={async () => {
                                    if (!backendOnline) { toast.info('离线演示模式下跳过操作'); return }
                                    setBusyCandId(c.id)
                                    try {
                                      await api.approveSubscriptionCandidate(detailData.subscription.id, c.id, '人工批准执行')
                                      toast.success('已批准并执行转存/离线')
                                      await refreshDetail(detailData.subscription.id)
                                    } catch (e: any) {
                                      toast.error(e.message)
                                    } finally {
                                      setBusyCandId(null)
                                    }
                                  }}
                                >
                                  <IconCheck className="h-3.5 w-3.5" /> 批准转存/离线
                                </KButton>
                              </div>
                            ) : !c.id && (
                              <div className="flex flex-wrap items-center justify-end gap-2 pt-1">
                                <KButton variant="ghost" size="sm" onClick={() => void copyText(c.url, '已复制资源链接')}>
                                  复制链接
                                </KButton>
                                {isShare && (
                                  <>
                                    <KButton
                                      variant="outline"
                                      size="sm"
                                      disabled={bindingSrc}
                                      onClick={async () => {
                                        if (!backendOnline) { toast.info('离线演示模式下跳过绑定'); return }
                                        setBindingSrc(true)
                                        try {
                                          await api.bindSubscriptionSource(detailData.subscription.id, {
                                            sourceType: c.kind,
                                            sourceUrl: c.url,
                                            passCode: c.passCode || '',
                                            label: c.title,
                                          })
                                          toast.success('已绑定为老源')
                                          await refreshDetail(detailData.subscription.id)
                                        } catch (e: any) {
                                          toast.error(e.message)
                                        } finally {
                                          setBindingSrc(false)
                                        }
                                      }}
                                    >
                                      <IconLink className="h-3.5 w-3.5" /> 绑定为老源
                                    </KButton>
                                    <KButton
                                      variant="primary"
                                      size="sm"
                                      disabled={bindingSrc || checkingSubId === detailData.subscription.id}
                                      onClick={async () => {
                                        if (!backendOnline) { toast.info('离线演示模式下跳过转存'); return }
                                        setBindingSrc(true)
                                        try {
                                          if (c.shareFileIds && c.shareFileIds.length > 0 && detailData.subscription.primaryStorageId) {
                                            const res = await api.saveStorageShare(detailData.subscription.primaryStorageId, {
                                              url: c.url,
                                              passCode: c.passCode || undefined,
                                              fileIds: c.shareFileIds,
                                              dstDirRel: detailData.subscription.primaryDstPath || '/',
                                            })
                                            toast.success(`已转存 ${res.savedCount ?? c.shareFileIds.length} 项`)
                                            await refreshDetail(detailData.subscription.id)
                                          } else {
                                            await api.bindSubscriptionSource(detailData.subscription.id, {
                                              sourceType: c.kind,
                                              sourceUrl: c.url,
                                              passCode: c.passCode || '',
                                              label: c.title,
                                            })
                                            await handleCheckNow(detailData.subscription)
                                          }
                                        } catch (e: any) {
                                          toast.error(`转存失败：${e.message}`)
                                        } finally {
                                          setBindingSrc(false)
                                        }
                                      }}
                                    >
                                      <IconCheck className="h-3.5 w-3.5" /> 一键转存
                                    </KButton>
                                  </>
                                )}
                                {isMagnet && (
                                  <KButton
                                    variant="primary"
                                    size="sm"
                                    disabled={!detailData.subscription.primaryStorageId || submittingCandKey === (c.id || c.url)}
                                    onClick={async () => {
                                      if (!backendOnline) { toast.info('离线演示模式下跳过投递'); return }
                                      const key = c.id || c.url
                                      if (submittingCandKey === key) return
                                      setSubmittingCandKey(key)
                                      try {
                                        await api.addStorageOffline(detailData.subscription.primaryStorageId, {
                                          url: c.url,
                                          dstDirRel: detailData.subscription.primaryDstPath || '/',
                                          newName: c.title,
                                        })
                                        toast.success('已投递至云盘离线队列')
                                        await refreshDetail(detailData.subscription.id)
                                      } catch (e: any) {
                                        toast.error(`投递失败：${e.message}`)
                                      } finally {
                                        setSubmittingCandKey(null)
                                      }
                                    }}
                                  >
                                    <IconCloudDownload className="h-3.5 w-3.5" /> {submittingCandKey === (c.id || c.url) ? '投递中...' : '投递离线'}
                                  </KButton>
                                )}
                              </div>
                            )}
                          </div>
                        )
                      })}
                    </div>
                  )
                })()}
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
                        { value: 'hgeme_detail', label: '磁力详情页' },
                        { value: 'magnet_set', label: '磁链集合' },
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
                        if (!bindUrl.trim()) {
                          toast.error('请填写分享或详情页链接')
                          return
                        }
                        setBindingSrc(true)
                        try {
                          await api.bindSubscriptionSource(detailData.subscription.id, {
                            sourceType: bindType,
                            sourceUrl: bindUrl.trim(),
                            passCode: bindPass.trim(),
                            label: bindLabel.trim(),
                          })
                          setBindUrl('')
                          setBindPass('')
                          setBindLabel('')
                          toast.success('已绑定老源')
                          await refreshDetail(detailData.subscription.id)
                        } catch (e: any) {
                          toast.error(e.message)
                        } finally {
                          setBindingSrc(false)
                        }
                      }}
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
                      <div key={src.id} className="flex flex-wrap items-center justify-between gap-2 px-4 py-3 text-[12.5px]">
                        <div className="min-w-0">
                          <div className="flex items-center gap-2">
                            <span className="font-medium text-foreground">{src.label || SOURCE_TYPE_LABEL[src.sourceType] || src.sourceType}</span>
                            <span className="rounded bg-subtle px-1.5 py-0.5 text-[11px] text-muted-foreground">{SOURCE_STATUS_LABEL[src.status] || src.status}</span>
                            {src.failCount > 0 && <span className="text-[11px] warning-text num">失败 {src.failCount}</span>}
                          </div>
                          <div className="mt-0.5 truncate font-mono text-[11px] text-muted-foreground">{src.sourceUrl}</div>
                        </div>
                        <KButton
                          variant="ghost"
                          size="sm"
                          className="destructive-text"
                          disabled={unbindingSrcId === src.id}
                          onClick={async () => {
                            if (unbindingSrcId === src.id) return
                            setUnbindingSrcId(src.id)
                            try {
                              await api.unbindSubscriptionSource(detailData.subscription.id, src.id)
                              toast.success('已解绑老源')
                              await refreshDetail(detailData.subscription.id)
                            } catch (e: any) {
                              toast.error(e.message)
                            } finally {
                              setUnbindingSrcId(null)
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
                    <div key={j.id} className="rounded-xl border border-border p-3.5 space-y-2">
                      <div className="flex items-center justify-between gap-2 text-[13px]">
                        <span className="font-mono text-[12px] text-muted-foreground truncate">{j.targetDir} · {PROVIDER_LABEL[j.provider] || j.provider}</span>
                        <div className="flex items-center gap-2">
                          <span className="num font-medium">{j.progress}%</span>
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
              await fn()
            } catch (e: any) {
              toast.error(e.message)
            }
          }
          setConfirmState(null)
        }}
      />
    </div>
  )
}
