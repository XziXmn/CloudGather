import { useEffect, useRef, useState } from 'react'
import { toast } from 'sonner'
import {
  IconBolt,
  IconCheck,
  IconCloudDownload,
  IconEdit,
  IconLink,
  IconRadar,
  IconRefresh,
  IconSearch,
  IconShare,
  IconWarning,
} from '@/components/icons/AppIcons'
import {
  api,
  type DefaultSubscribeConfig,
  type SubscriptionCandidateItem,
  type SubscriptionDetailResponse,
  type SubscriptionItem,
  type SubscriptionSourceItem,
} from '@/lib/api'
import { KButton, KDialog, KInput, KProgress, KSelect, KTabs, StatusText } from '@/components/kit/KitPrimitives'
import { cn, copyText } from '@/lib/utils'
import {
  CAND_STATUS_LABEL,
  EP_STATUS_STYLE,
  KIND_LABEL,
  ORIGIN_LABEL,
  PROVIDER_LABEL,
  QUALITY_RANK_LABEL,
  SOURCE_STATUS_LABEL,
  SOURCE_TYPE_LABEL,
  WINDOW_STATE_LABEL,
  getCandidateSharer,
  getMediaTypeLabel,
  isSingleVideoMediaType,
  parseLockedPointsMeta,
} from './constants'

type MergedCandidate = SubscriptionCandidateItem & { __isLive?: boolean }

interface SubDetailDialogProps {
  open: boolean
  detailData: SubscriptionDetailResponse | null
  detailTab: 'episodes' | 'candidates' | 'sources' | 'offline'
  setDetailTab: (t: 'episodes' | 'candidates' | 'sources' | 'offline') => void
  detailLoading: boolean
  mergedCandidates: MergedCandidate[]
  defaultConfigs: Record<string, DefaultSubscribeConfig>
  storageName: (id: string) => string
  checking: boolean
  retryingJobId: string | null
  sessionRef: React.MutableRefObject<number>
  onClose: () => void
  onEdit: (s: SubscriptionItem) => void
  onCheckNow: (s: SubscriptionItem) => void
  onRetryJob: (id: string) => void
  onRefreshDetail: (subId: string, opts?: { keepLive?: boolean }) => Promise<void>
  onReloadSubs: () => Promise<void>
  onLiveCandidatesChange: (list: SubscriptionCandidateItem[]) => void
}

export function SubDetailDialog({
  open,
  detailData,
  detailTab,
  setDetailTab,
  detailLoading,
  mergedCandidates,
  defaultConfigs,
  storageName,
  checking,
  retryingJobId,
  sessionRef,
  onClose,
  onEdit,
  onCheckNow,
  onRetryJob,
  onRefreshDetail,
  onReloadSubs,
  onLiveCandidatesChange,
}: SubDetailDialogProps) {
  const [refreshingSchedule, setRefreshingSchedule] = useState(false)
  const [searchingSources, setSearchingSources] = useState(false)
  const [executedLiveKeys, setExecutedLiveKeys] = useState<Set<string>>(new Set())
  const [busyCandIds, setBusyCandIds] = useState<Set<string>>(new Set())
  const [submittingCandKey, setSubmittingCandKey] = useState<string | null>(null)
  const [bindType, setBindType] = useState('share_123')
  const [bindUrl, setBindUrl] = useState('')
  const [bindPass, setBindPass] = useState('')
  const [bindLabel, setBindLabel] = useState('')
  const [bindingSrc, setBindingSrc] = useState(false)
  const [unbindingSrcIds, setUnbindingSrcIds] = useState<Set<string>>(new Set())
  const unbindingRef = useRef<Set<string>>(new Set())
  const candBusyRef = useRef<Set<string>>(new Set())
  const submitLiveRef = useRef<string | null>(null)
  const bindingSrcRef = useRef(false)
  const mountedRef = useRef(true)
  const refreshingRef = useRef(false)
  const searchingRef = useRef(false)
  const searchReqRef = useRef(0)

  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
      searchReqRef.current += 1
      sessionRef.current += 1
    }
  }, [sessionRef])

  const detailSubIdForReset = detailData?.subscription.id
  useEffect(() => {
    searchReqRef.current += 1
    searchingRef.current = false
    candBusyRef.current.clear()
    submitLiveRef.current = null
    bindingSrcRef.current = false
    setSearchingSources(false)
    setRefreshingSchedule(false)
    setExecutedLiveKeys(new Set())
    setBusyCandIds(new Set())
    setSubmittingCandKey(null)
    setBindingSrc(false)
    unbindingRef.current.clear()
    setUnbindingSrcIds(new Set())
    refreshingRef.current = false
    setBindType('share_123')
    setBindUrl('')
    setBindPass('')
    setBindLabel('')
  }, [open, detailSubIdForReset])

  return (
    <KDialog
      open={open}
      onOpenChange={v => {
        if (!v) onClose()
      }}
      title={detailData?.subscription.title || '订阅详情'}
      subtitle={
        detailData
          ? `${getMediaTypeLabel(detailData.subscription.mediaType, defaultConfigs)}${!isSingleVideoMediaType(detailData.subscription.mediaType) ? ` · S${String(detailData.subscription.seasonNum || 1).padStart(2, '0')}` : ''} · ${storageName(detailData.subscription.primaryStorageId)} ${detailData.subscription.primaryDstPath}${detailData.subscription.routingPolicy === 'mirror_both' && detailData.subscription.secondaryStorageId ? ` · 镜像至 ${storageName(detailData.subscription.secondaryStorageId)} ${detailData.subscription.secondaryDstPath || ''}` : ''}${detailData.subscription.routingPolicy === 'mirror_both' && detailData.subscription.lastMirrorStatus ? ` · ${detailData.subscription.lastMirrorStatus === 'ok' ? '镜像正常' : detailData.subscription.lastMirrorStatus === 'failed' ? '镜像失败' : '镜像跳过'}${detailData.subscription.lastMirrorNote ? `（${detailData.subscription.lastMirrorNote}）` : ''}` : ''}`
          : undefined
      }
      className="!w-[min(820px,calc(100vw-24px))] h-[min(90dvh,680px)] sm:h-[min(680px,calc(100dvh-44px))]"
      footer={
        detailData ? (
          <>
            <div className="flex flex-wrap items-center gap-2">
              <KButton variant="outline" size="sm" onClick={() => { const cur = detailData.subscription; onClose(); onEdit(cur) }}>
                <IconEdit className="h-3.5 w-3.5" /> 编辑规则
              </KButton>
              <KButton variant="outline" size="sm" disabled={checking} onClick={() => onCheckNow(detailData.subscription)}>
                <IconRadar className="h-3.5 w-3.5" /> {checking ? '检查中...' : '立即检查'}
              </KButton>
            </div>
            <KButton variant="primary" onClick={onClose}>关闭</KButton>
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
                  { value: 'sources', label: '已绑定来源', count: detailData.sources.length },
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
                    if (refreshingRef.current) return
                    refreshingRef.current = true
                    const session = sessionRef.current
                    const subId = detailData.subscription.id
                    setRefreshingSchedule(true)
                    try {
                      const res = await api.refreshSubscriptionSchedule(subId)
                      if (!mountedRef.current || sessionRef.current !== session) return
                      toast.success(`已刷新排期（共 ${res.episodeCount} 集）`)
                      if (res.warning) toast.warning(res.warning)
                      await onRefreshDetail(subId)
                      await onReloadSubs()
                    } catch (e: any) {
                      if (mountedRef.current && sessionRef.current === session) toast.error(e.message)
                    } finally {
                      if (sessionRef.current === session) {
                        refreshingRef.current = false
                        if (mountedRef.current) setRefreshingSchedule(false)
                      }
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
                    if (searchingRef.current) return
                    searchingRef.current = true
                    const session = sessionRef.current
                    const sReqId = ++searchReqRef.current
                    const subId = detailData.subscription.id
                    setSearchingSources(true)
                    setExecutedLiveKeys(new Set())
                    try {
                      const res = await api.searchSubscriptionSources(subId, '', 15)
                      if (!mountedRef.current || sessionRef.current !== session || searchReqRef.current !== sReqId) return
                      onLiveCandidatesChange(res.candidates || [])
                      setExecutedLiveKeys(new Set())
                      toast.success(`检索完成，命中 ${res.candidates.length} 条符合规则的候选`)
                      if (res.errors && res.errors.length > 0) toast.warning(res.errors.join('；'))
                    } catch (e: any) {
                      if (mountedRef.current && sessionRef.current === session && searchReqRef.current === sReqId) toast.error(e.message)
                    } finally {
                      if (searchReqRef.current === sReqId) searchingRef.current = false
                      if (mountedRef.current && sessionRef.current === session && searchReqRef.current === sReqId) setSearchingSources(false)
                    }
                  }}
                >
                  <IconSearch className="h-3.5 w-3.5" /> {searchingSources ? '检索中...' : '即时跨站重搜'}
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
                    const lockMeta = parseLockedPointsMeta(c)
                    const sharer = getCandidateSharer(c)
                    const actionKey = c.id || c.url
                    const prio = (c.rulePriority && c.rulePriority > 0) ? c.rulePriority : Number(c.rawMeta?.rulePriority || 0)
                    return (
                      <div key={c.id || `live-${idx}`} className="space-y-2 rounded-xl border border-border bg-card p-3.5">
                        <div className="flex flex-wrap items-start justify-between gap-2">
                          <div className="min-w-0 flex-1">
                            <div className="flex flex-wrap items-center gap-1.5">
                              <span className="break-words text-[13.5px] font-medium text-foreground">{c.title}</span>
                              {prio > 0 ? (
                                <span className="rounded bg-primary-soft px-1.5 py-0.5 text-[10.5px] font-semibold primary-text num">
                                  优先级 {prio}
                                </span>
                              ) : null}
                              {isRapid && (
                                <span className="rounded bg-[hsl(var(--success-soft))] px-1.5 py-0.5 text-[10.5px] font-medium success-text">
                                  零流量秒传
                                </span>
                              )}
                              {lockMeta.locked && (
                                <span className="rounded bg-[hsl(var(--warning-soft))] px-1.5 py-0.5 text-[10.5px] font-medium warning-text num">
                                  {lockMeta.points > 0 ? `需 ${lockMeta.points} 积分` : '需积分解锁'}
                                </span>
                              )}
                              <StatusText tone={meta.tone}>{isLive ? '即时搜索' : meta.label}</StatusText>
                            </div>
                            <div className="mt-1 flex flex-wrap gap-x-3 gap-y-0.5 text-[11.5px] text-muted-foreground num">
                              <span>{ORIGIN_LABEL[c.origin] || c.origin}</span>
                              {sharer && <span className="max-w-[160px] truncate" title={`分享人：${sharer}`}>分享人 {sharer}</span>}
                              <span>{KIND_LABEL[c.kind] || c.kind}</span>
                              <span>{QUALITY_RANK_LABEL[c.qualityRank] || '其他'}</span>
                              {(c.hasZhSub || c.hasChineseSub) && <span className="success-text">中字</span>}
                              {c.confidence > 0 && <span>置信度 {Math.round(c.confidence * 100)}%</span>}
                            </div>
                          </div>
                          {!lockMeta.locked && (
                            <KButton variant="ghost" size="sm" onClick={() => void copyText(c.url, '已复制链接')}>复制链接</KButton>
                          )}
                        </div>
                        <div className="flex flex-wrap justify-end gap-2">
                          {!isLive && (c.status === 'pending_approval' || c.status === 'needs_ai_review') && (
                            <>
                              <KButton
                                variant="ghost"
                                size="sm"
                                disabled={busyCandIds.has(c.id)}
                                onClick={async () => {
                                  if (candBusyRef.current.has(c.id)) return
                                  const session = sessionRef.current
                                  const subId = detailData.subscription.id
                                  candBusyRef.current.add(c.id)
                                  setBusyCandIds(prev => new Set(prev).add(c.id))
                                  try {
                                    await api.rejectSubscriptionCandidate(subId, c.id, '人工忽略')
                                    if (!mountedRef.current || sessionRef.current !== session) return
                                    toast.success('已忽略该候选')
                                    await onRefreshDetail(subId)
                                  } catch (e: any) {
                                    if (mountedRef.current && sessionRef.current === session) toast.error(e.message)
                                  } finally {
                                    if (sessionRef.current === session) {
                                      candBusyRef.current.delete(c.id)
                                      if (mountedRef.current) {
                                        setBusyCandIds(prev => {
                                          if (!prev.has(c.id)) return prev
                                          const next = new Set(prev)
                                          next.delete(c.id)
                                          return next
                                        })
                                      }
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
                                  if (candBusyRef.current.has(c.id)) return
                                  const session = sessionRef.current
                                  const subId = detailData.subscription.id
                                  candBusyRef.current.add(c.id)
                                  setBusyCandIds(prev => new Set(prev).add(c.id))
                                  try {
                                    await api.approveSubscriptionCandidate(subId, c.id, '人工批准执行')
                                    if (!mountedRef.current || sessionRef.current !== session) return
                                    toast.success('已执行该候选')
                                    await onRefreshDetail(subId)
                                    await onReloadSubs()
                                  } catch (e: any) {
                                    if (mountedRef.current && sessionRef.current === session) toast.error(e.message)
                                  } finally {
                                    if (sessionRef.current === session) {
                                      candBusyRef.current.delete(c.id)
                                      if (mountedRef.current) {
                                        setBusyCandIds(prev => {
                                          if (!prev.has(c.id)) return prev
                                          const next = new Set(prev)
                                          next.delete(c.id)
                                          return next
                                        })
                                      }
                                    }
                                  }
                                }}
                              >
                                <IconCheck className="h-3.5 w-3.5" /> {lockMeta.locked ? (lockMeta.points > 0 ? `解锁并执行 (${lockMeta.points} 积分)` : '解锁并执行') : isRapid ? '一键秒传' : isMagnet ? '批准离线' : '一键转存'}
                              </KButton>
                            </>
                          )}
                          {isLive && isMagnet && (
                            <KButton
                              variant="primary"
                              size="sm"
                              disabled={!detailData.subscription.primaryStorageId || Boolean(submittingCandKey) || executedLiveKeys.has(actionKey)}
                              onClick={async () => {
                                if (submitLiveRef.current !== null) return
                                const session = sessionRef.current
                                const subId = detailData.subscription.id
                                submitLiveRef.current = actionKey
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
                                  if (!mountedRef.current || sessionRef.current !== session) return
                                  setExecutedLiveKeys(prev => new Set(prev).add(actionKey))
                                  toast.success('已投递至云盘离线队列，可在「文件 → 离线下载」查看进度')
                                  await onRefreshDetail(subId, { keepLive: true })
                                } catch (e: any) {
                                  if (mountedRef.current && sessionRef.current === session) toast.error(`投递失败：${e.message}`)
                                } finally {
                                  if (sessionRef.current === session) {
                                    submitLiveRef.current = null
                                    if (mountedRef.current) setSubmittingCandKey(null)
                                  }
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
                              disabled={!detailData.subscription.primaryStorageId || Boolean(submittingCandKey) || executedLiveKeys.has(actionKey)}
                              onClick={async () => {
                                if (submitLiveRef.current !== null) return
                                const session = sessionRef.current
                                submitLiveRef.current = actionKey
                                setSubmittingCandKey(actionKey)
                                try {
                                  const res = await api.importRapidFiles(detailData.subscription.primaryStorageId, {
                                    dstDirRel: detailData.subscription.primaryDstPath || '/',
                                    manifest: c.url,
                                  })
                                  if (!mountedRef.current || sessionRef.current !== session) return
                                  if (res.matched > 0 || (res.skipped ?? 0) > 0) {
                                    setExecutedLiveKeys(prev => new Set(prev).add(actionKey))
                                    toast.success(`秒传完成：命中 ${res.matched} · 跳过 ${res.skipped ?? 0} · 未命中 ${res.missed}`)
                                  } else {
                                    toast.warning(`秒传未命中，未写入文件（未命中 ${res.missed}）`)
                                  }
                                } catch (e: any) {
                                  if (mountedRef.current && sessionRef.current === session) toast.error(`秒传失败：${e.message}`)
                                } finally {
                                  if (sessionRef.current === session) {
                                    submitLiveRef.current = null
                                    if (mountedRef.current) setSubmittingCandKey(null)
                                  }
                                }
                              }}
                            >
                              <IconBolt className="h-3.5 w-3.5" /> {executedLiveKeys.has(actionKey) ? '已秒传' : submittingCandKey === actionKey ? '秒传中...' : '一键秒传'}
                            </KButton>
                          )}
                          {isLive && isShare && (
                            <span className="inline-flex items-center gap-1 text-[11.5px] text-muted-foreground">
                              <IconWarning className="h-3 w-3" /> 复制链接或点「立即检查」命中后自动转存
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
              <div className="space-y-2.5 rounded-xl border border-border bg-subtle/40 p-3.5">
                <div className="flex items-center gap-1.5 text-[13px] font-medium text-foreground">
                  <IconShare className="h-3.5 w-3.5 primary-text" /> 绑定原来源（优先对比增量转存）
                </div>
                <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-[150px_minmax(0,1fr)]">
                  <KSelect
                    aria-label="分享来源类型"
                    value={bindType}
                    onValueChange={setBindType}
                    options={[
                      { value: 'share_123', label: '123 分享' },
                      { value: 'share_guangya', label: '光鸭分享' },
                    ]}
                  />
                  <KInput aria-label="分享链接" className="font-mono text-[12px]" value={bindUrl} onChange={e => setBindUrl(e.target.value)} placeholder={bindType === 'share_guangya' ? 'https://guangyapan.com/s/...' : 'https://www.123pan.cn/s/...'} />
                </div>
                <div className="flex flex-wrap gap-2">
                  <KInput aria-label="提取码" className="w-36" value={bindPass} onChange={e => setBindPass(e.target.value)} placeholder="提取码（可选）" />
                  <KInput aria-label="来源备注" className="min-w-[160px] flex-1" value={bindLabel} onChange={e => setBindLabel(e.target.value)} placeholder="来源备注（可选）" />
                  <KButton
                    variant="primary"
                    size="sm"
                    disabled={bindingSrc}
                    onClick={async () => {
                      if (bindingSrcRef.current) return
                      const trimmedUrl = bindUrl.trim()
                      if (!trimmedUrl) { toast.error('请填写分享链接'); return }
                      if (!/^https?:\/\/\S+$/i.test(trimmedUrl)) { toast.error('分享链接需以 http:// 或 https:// 开头'); return }
                      const session = sessionRef.current
                      const subId = detailData.subscription.id
                      bindingSrcRef.current = true
                      setBindingSrc(true)
                      try {
                        await api.bindSubscriptionSource(subId, {
                          sourceType: bindType,
                          sourceUrl: trimmedUrl,
                          passCode: bindPass.trim(),
                          label: bindLabel.trim(),
                        })
                        if (!mountedRef.current || sessionRef.current !== session) return
                        setBindUrl('')
                        setBindPass('')
                        setBindLabel('')
                        toast.success('已绑定来源')
                        await onRefreshDetail(subId)
                      } catch (e: any) {
                        if (mountedRef.current && sessionRef.current === session) toast.error(e.message)
                      } finally {
                        if (sessionRef.current === session) {
                          bindingSrcRef.current = false
                          if (mountedRef.current) setBindingSrc(false)
                        }
                      }
                    }}
                    className="h-9 rounded-[10px]"
                  >
                    <IconLink className="h-3.5 w-3.5" /> 绑定
                  </KButton>
                </div>
              </div>

              {detailData.sources.length === 0 ? (
                <div className="rounded-xl border border-border bg-subtle/40 px-4 py-8 text-center text-[13px] text-muted-foreground">暂未绑定来源。</div>
              ) : (
                <div className="divide-y divide-border/75 overflow-hidden rounded-xl border border-border">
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
                        disabled={unbindingSrcIds.has(src.id)}
                        onClick={async () => {
                          if (unbindingRef.current.has(src.id)) return
                          const session = sessionRef.current
                          const subId = detailData.subscription.id
                          unbindingRef.current.add(src.id)
                          setUnbindingSrcIds(prev => new Set(prev).add(src.id))
                          try {
                            await api.unbindSubscriptionSource(subId, src.id)
                            if (!mountedRef.current || sessionRef.current !== session) return
                            toast.success('已解绑来源')
                            await onRefreshDetail(subId)
                          } catch (e: any) {
                            if (mountedRef.current && sessionRef.current === session) toast.error(e.message)
                          } finally {
                            if (mountedRef.current && sessionRef.current === session) {
                              unbindingRef.current.delete(src.id)
                              setUnbindingSrcIds(prev => {
                                const next = new Set(prev)
                                next.delete(src.id)
                                return next
                              })
                            }
                          }
                        }}
                      >
                        {unbindingSrcIds.has(src.id) ? '解绑中...' : '解绑'}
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
                {detailData.offlineJobs.map(j => {
                  const isMirror = Boolean(
                    detailData.subscription.secondaryStorageId &&
                    j.storageId === detailData.subscription.secondaryStorageId &&
                    j.storageId !== detailData.subscription.primaryStorageId
                  )
                  const statusLabel = j.status === 'archived' ? '已归档' : j.status === 'failed' ? '失败' : j.status === 'completed' ? '已完成' : j.status === 'running' ? '进行中' : '等待中'
                  return (
                  <div key={j.id} className="space-y-2 rounded-xl border border-border/80 bg-card p-3.5 shadow-[0_1px_2px_rgba(15,23,42,0.02)]">
                    <div className="flex items-center justify-between gap-2 text-[13px]">
                      <div className="flex min-w-0 flex-1 items-center gap-2">
                        {isMirror && (
                          <span className="shrink-0 rounded bg-subtle px-1.5 py-0.5 text-[11px] font-medium text-muted-foreground">副盘镜像</span>
                        )}
                        <span className="min-w-0 flex-1 truncate font-mono text-[12px] text-muted-foreground">{j.targetDir} · {PROVIDER_LABEL[j.provider] || j.provider}</span>
                      </div>
                      <div className="flex shrink-0 items-center gap-2">
                        <span className="text-[11.5px] text-muted-foreground">{statusLabel}</span>
                        <span className="min-w-[44px] text-right font-medium num">{j.progress}%</span>
                        {j.status === 'failed' && (
                          <KButton variant="outline" size="sm" disabled={Boolean(retryingJobId)} onClick={() => onRetryJob(j.id)}>
                            {retryingJobId === j.id ? '重试中...' : '重试'}
                          </KButton>
                        )}
                      </div>
                    </div>
                    <KProgress value={j.progress} tone={j.status === 'failed' ? 'danger' : j.status === 'archived' ? 'success' : 'primary'} />
                    {j.lastError && <div className="text-[12px] destructive-text">{j.lastError}</div>}
                  </div>
                  )
                })}
              </div>
            )
          )}
        </div>
      )}
    </KDialog>
  )
}
