import React, { useCallback, useEffect, useRef, useState } from 'react'
import { toast } from 'sonner'
import { IconVideoFile, IconRefresh, IconSearch, IconTrash } from '@/components/icons/AppIcons'
import { ConfirmModal, KButton, KDialog, KInput, KTabs } from '@/components/kit/KitPrimitives'
import { api, type DefaultSubscribeConfig, type SubscriptionHistoryItem } from '@/lib/api'
import { fmtShortTime, getMediaTypeLabel, getMediaTypeOptions, isSingleVideoMediaType, posterProxyUrl } from './constants'

export function SubHistoryDialog({
  open,
  onOpenChange,
  defaultConfigs,
  onResubscribed,
}: {
  open: boolean
  onOpenChange: (v: boolean) => void
  defaultConfigs?: Record<string, DefaultSubscribeConfig>
  onResubscribed: () => Promise<void> | void
}) {
  const [mediaType, setMediaType] = useState('all')
  const [q, setQ] = useState('')
  const [debouncedQ, setDebouncedQ] = useState('')
  const [items, setItems] = useState<SubscriptionHistoryItem[]>([])
  const [loading, setLoading] = useState(false)
  const [busyIds, setBusyIds] = useState<Set<string>>(new Set())
  const [brokenIds, setBrokenIds] = useState<Set<string>>(new Set())
  const [deleteTarget, setDeleteTarget] = useState<SubscriptionHistoryItem | null>(null)
  const reqRef = useRef(0)
  const busyIdsRef = useRef<Set<string>>(new Set())
  const mountedRef = useRef(true)

  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
      reqRef.current += 1
    }
  }, [])

  const addBusy = (id: string) => { busyIdsRef.current.add(id); setBusyIds(prev => new Set(prev).add(id)) }
  const delBusy = (id: string) => { busyIdsRef.current.delete(id); if (mountedRef.current) setBusyIds(prev => { const n = new Set(prev); n.delete(id); return n }) }
  const anyBusy = busyIds.size > 0

  useEffect(() => {
    const timer = window.setTimeout(() => setDebouncedQ(q.trim()), 250)
    return () => window.clearTimeout(timer)
  }, [q])

  useEffect(() => {
    if (!open) {
      reqRef.current += 1
      setLoading(false)
      setDeleteTarget(null)
      setQ('')
      setDebouncedQ('')
      setMediaType('all')
      setBrokenIds(new Set())
    }
  }, [open])

  const load = useCallback(async () => {
    const reqId = ++reqRef.current
    setLoading(true)
    try {
      const res = await api.listSubscriptionHistory(mediaType, debouncedQ, 60, 0)
      if (!mountedRef.current || reqRef.current !== reqId) return
      setItems(res)
    } catch (e: any) {
      if (!mountedRef.current || reqRef.current !== reqId) return
      toast.error(`读取订阅历史失败：${e.message}`)
    } finally {
      if (mountedRef.current && reqRef.current === reqId) setLoading(false)
    }
  }, [mediaType, debouncedQ])

  useEffect(() => {
    if (open) void load()
  }, [open, load])

  return (
    <>
      <KDialog
        open={open}
        onOpenChange={v => { if (!v && anyBusy) return; onOpenChange(v) }}
        title="订阅历史归档"
        className="!w-[min(780px,calc(100vw-24px))] sm:h-[min(640px,calc(100vh-48px))]"
        footer={
          <>
            <span className="text-[12px] text-muted-foreground num">{items.length >= 60 ? '最近 60 条记录' : `共 ${items.length} 条记录`}</span>
            <KButton variant="primary" disabled={anyBusy} onClick={() => onOpenChange(false)}>关闭</KButton>
          </>
        }
      >
        <div className="flex min-h-0 flex-1 flex-col gap-3 overflow-hidden px-5 py-4">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="max-w-full overflow-x-auto pb-0.5">
              <KTabs
                value={mediaType}
                onValueChange={v => { if (!anyBusy) setMediaType(v) }}
                layoutId="sub-hist-type"
                items={getMediaTypeOptions(defaultConfigs, { value: 'all', label: '全部' })}
              />
            </div>
            <div className="relative w-full sm:w-52">
              <IconSearch className="pointer-events-none absolute left-3 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" />
              <KInput aria-label="搜索历史剧名" disabled={anyBusy} className="pl-8" placeholder="搜索剧名..." value={q} onChange={e => setQ(e.target.value)} />
            </div>
          </div>

          <div className="min-h-0 flex-1 space-y-2 overflow-y-auto pr-1 [scrollbar-gutter:stable]">
            {loading ? (
              <div className="py-12 text-center text-[13px] text-muted-foreground">加载中...</div>
            ) : items.length === 0 ? (
              <div className="rounded-xl border border-border bg-subtle/40 py-12 text-center text-[13px] text-muted-foreground">
                暂无已归档的订阅历史快照。
              </div>
            ) : (
              items.map(h => {
                const pUrl = brokenIds.has(h.id) ? '' : posterProxyUrl(h.posterUrl)
                return (
                  <div key={h.id} className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-border bg-card p-3">
                    <div className="flex min-w-0 flex-1 items-center gap-3">
                      <div className="grid h-14 w-10 shrink-0 place-items-center overflow-hidden rounded-md border border-border/70 bg-subtle text-muted-foreground/60">
                        {pUrl ? (
                          <img
                            src={pUrl}
                            alt={h.title}
                            onError={() => setBrokenIds(prev => new Set(prev).add(h.id))}
                            className="h-full w-full object-cover"
                          />
                        ) : (
                          <IconVideoFile className="h-4 w-4" />
                        )}
                      </div>
                      <div className="min-w-0">
                        <div className="flex flex-wrap items-center gap-1.5">
                          <span className="truncate text-[14px] font-medium text-foreground">{h.title}</span>
                          {!isSingleVideoMediaType(h.mediaType) && <span className="text-[11.5px] text-muted-foreground num">S{String(h.seasonNum || 1).padStart(2, '0')}</span>}
                          <span className="rounded bg-subtle px-1.5 py-0.5 text-[11px] text-muted-foreground">{getMediaTypeLabel(h.mediaType, defaultConfigs)}</span>
                          {h.allowUpgrade && (
                            <span className="rounded bg-primary-soft px-1.5 py-0.5 text-[11px] primary-text num">优先级 {h.finalPriority}</span>
                          )}
                        </div>
                        <div className="mt-0.5 text-[11.5px] text-muted-foreground num">
                          完成时间：{fmtShortTime(h.completedAt)} · {h.totalEpisode > 0 ? `共 ${h.totalEpisode} 集` : '全集'} · {h.archiveReason === 'manual' ? '手动归档' : '自动完结'}
                        </div>
                      </div>
                    </div>
                    <div className="flex shrink-0 items-center gap-1.5">
                      <KButton
                        variant="outline"
                        size="sm"
                        disabled={busyIds.has(h.id)}
                        onClick={async () => {
                          if (busyIdsRef.current.has(h.id)) return
                          addBusy(h.id)
                          try {
                            await api.resubscribeFromHistory(h.id)
                            if (!mountedRef.current) return
                            toast.success(`已重新订阅「${h.title}」`)
                            await onResubscribed()
                          } catch (e: any) {
                            if (mountedRef.current) toast.error(e.message)
                          } finally {
                            delBusy(h.id)
                          }
                        }}
                      >
                        <IconRefresh className="h-3.5 w-3.5" /> 重新订阅
                      </KButton>
                      <KButton
                        variant="ghost"
                        size="icon"
                        className="destructive-text"
                        aria-label={`删除历史 ${h.title}`}
                        disabled={busyIds.has(h.id)}
                        onClick={() => setDeleteTarget(h)}
                      >
                        <IconTrash className="h-3.5 w-3.5" />
                      </KButton>
                    </div>
                  </div>
                )
              })
            )}
          </div>
        </div>
      </KDialog>

      <ConfirmModal
        open={Boolean(deleteTarget)}
        title={`删除历史「${deleteTarget?.title || ''}」`}
        desc="将永久删除该条历史归档快照，不会影响云盘内已落盘文件。"
        confirmText="确认删除"
        danger
        onCancel={() => { if (!deleteTarget || !busyIds.has(deleteTarget.id)) setDeleteTarget(null) }}
        onConfirm={async () => {
          if (!deleteTarget || busyIdsRef.current.has(deleteTarget.id)) return
          const targetId = deleteTarget.id
          addBusy(targetId)
          try {
            await api.deleteSubscriptionHistory(targetId)
            if (!mountedRef.current) return
            setItems(prev => prev.filter(x => x.id !== targetId))
            setDeleteTarget(null)
            toast.success('已删除历史记录')
          } catch (e: any) {
            if (mountedRef.current) toast.error(e.message)
          } finally {
            delBusy(targetId)
          }
        }}
      />
    </>
  )
}
