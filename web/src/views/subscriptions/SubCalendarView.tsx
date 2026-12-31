import React, { useEffect, useMemo, useState } from 'react'
import { IconArrowLeft, IconArrowRight, IconCalendar } from '@/components/icons/AppIcons'
import { KButton, KTabs, StatusText } from '@/components/kit/KitPrimitives'
import type { DefaultSubscribeConfig, SubscriptionItem } from '@/lib/api'
import { cn } from '@/lib/utils'
import { fmtShortTime, getMediaTypeLabel, getMediaTypeOptions, isSingleVideoMediaType, parseLocalDateSafe } from './constants'

const WEEKDAYS = ['一', '二', '三', '四', '五', '六', '日']

function dateKey(d: Date): string {
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
}

function renderSmallStatus(s: SubscriptionItem) {
  if (s.status === 'paused') return <StatusText tone="muted">已暂停</StatusText>
  if (s.windowState === 'MISSING_ALERT') return <StatusText tone="danger" pulse>缺集告警</StatusText>
  if (s.windowState === 'WINDOW_ACTIVE') return <StatusText tone="primary" pulse>追更窗口中</StatusText>
  if (s.windowState === 'CAUGHT_UP') return <StatusText tone="success">已追平</StatusText>
  return <StatusText tone="muted">等待开播</StatusText>
}

export function SubCalendarView({
  subscriptions,
  defaultConfigs,
  storageName,
  onOpenDetail,
}: {
  subscriptions: SubscriptionItem[]
  defaultConfigs?: Record<string, DefaultSubscribeConfig>
  storageName: (id: string) => string
  onOpenDetail: (s: SubscriptionItem, tab: 'episodes') => void
}) {
  const [mode, setMode] = useState<'month' | 'list'>('month')
  const [cursor, setCursor] = useState(() => {
    const now = new Date()
    return new Date(now.getFullYear(), now.getMonth(), 1)
  })
  const [typeFilter, setTypeFilter] = useState('all')
  const [expandedDays, setExpandedDays] = useState<Set<string>>(new Set())
  const [selectedMobileDay, setSelectedMobileDay] = useState<string>('')
  const typeOptions = useMemo(() => getMediaTypeOptions(defaultConfigs, { value: 'all', label: '全部' }), [defaultConfigs])
  useEffect(() => {
    if (typeFilter !== 'all' && !typeOptions.some(opt => opt.value === typeFilter)) {
      setTypeFilter('all')
    }
  }, [typeFilter, typeOptions])

  const airing = useMemo(
    () =>
      subscriptions
        .filter(s => s.status === 'airing' && (typeFilter === 'all' || s.mediaType === typeFilter))
        .slice()
        .sort((a, b) => {
          const ta = parseLocalDateSafe(a.nextCheckAt)?.getTime() ?? Number.POSITIVE_INFINITY
          const tb = parseLocalDateSafe(b.nextCheckAt)?.getTime() ?? Number.POSITIVE_INFINITY
          return ta - tb
        }),
    [subscriptions, typeFilter],
  )

  const byDay = useMemo(() => {
    const m = new Map<string, SubscriptionItem[]>()
    for (const s of airing) {
      const dt = parseLocalDateSafe(s.nextCheckAt)
      if (!dt) continue
      const k = dateKey(dt)
      const arr = m.get(k) || []
      arr.push(s)
      m.set(k, arr)
    }
    return m
  }, [airing])

  const unscheduled = useMemo(
    () => airing.filter(s => !parseLocalDateSafe(s.nextCheckAt)),
    [airing],
  )

  const mobileList = useMemo(() => {
    if (!selectedMobileDay) return airing
    return byDay.get(selectedMobileDay) || []
  }, [airing, byDay, selectedMobileDay])

  const toggleExpandedDay = (key: string) => {
    setExpandedDays(prev => {
      const next = new Set(prev)
      if (next.has(key)) next.delete(key)
      else next.add(key)
      return next
    })
  }

  const cells = useMemo(() => {
    const y = cursor.getFullYear()
    const m = cursor.getMonth()
    const first = new Date(y, m, 1)
    const startOffset = (first.getDay() + 6) % 7 // Monday-first
    const gridStart = new Date(y, m, 1 - startOffset)
    const list: Array<{ date: Date; key: string; inMonth: boolean; isToday: boolean }> = []
    const todayKey = dateKey(new Date())
    for (let i = 0; i < 42; i++) {
      const d = new Date(gridStart.getFullYear(), gridStart.getMonth(), gridStart.getDate() + i)
      const k = dateKey(d)
      list.push({ date: d, key: k, inMonth: d.getMonth() === m, isToday: k === todayKey })
    }
    return list
  }, [cursor])

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex max-w-full items-center gap-2 overflow-x-auto pb-0.5">
          <KTabs
            value={typeFilter}
            onValueChange={setTypeFilter}
            layoutId="sub-cal-type"
            items={typeOptions}
          />
        </div>
        <div className="flex flex-wrap items-center gap-2">
          {mode === 'month' && (
            <div className="flex items-center gap-1">
              <KButton variant="outline" size="icon" className="h-8 w-8" aria-label="上个月" onClick={() => { setCursor(new Date(cursor.getFullYear(), cursor.getMonth() - 1, 1)); setSelectedMobileDay('') }}>
                <IconArrowLeft className="h-3.5 w-3.5" />
              </KButton>
              <span className="min-w-[88px] text-center text-[13px] font-medium num sm:min-w-[96px]">
                {cursor.getFullYear()} 年 {cursor.getMonth() + 1} 月
              </span>
              <KButton variant="outline" size="icon" className="h-8 w-8" aria-label="下个月" onClick={() => { setCursor(new Date(cursor.getFullYear(), cursor.getMonth() + 1, 1)); setSelectedMobileDay('') }}>
                <IconArrowRight className="h-3.5 w-3.5" />
              </KButton>
              <KButton
                variant="ghost"
                size="sm"
                onClick={() => {
                  const n = new Date()
                  setCursor(new Date(n.getFullYear(), n.getMonth(), 1))
                  setSelectedMobileDay('')
                }}
              >
                今天
              </KButton>
            </div>
          )}
          <KTabs
            value={mode}
            onValueChange={v => setMode(v as 'month' | 'list')}
            layoutId="sub-cal-mode"
            items={[
              { value: 'month', label: '月历' },
              { value: 'list', label: '列表' },
            ]}
          />
        </div>
      </div>

      {/* Desktop Month Grid */}
      {mode === 'month' ? (
        <>
          <div className="soft-card hidden overflow-hidden sm:block">
            <div className="grid grid-cols-7 border-b border-border bg-subtle/60">
              {WEEKDAYS.map(w => (
                <div key={w} className="px-2 py-2 text-center text-[12px] font-medium text-muted-foreground">周{w}</div>
              ))}
            </div>
            <div className="grid grid-cols-7">
              {cells.map(c => {
                const items = byDay.get(c.key) || []
                const expanded = expandedDays.has(c.key)
                const shown = expanded ? items : items.slice(0, 3)
                return (
                  <div
                    key={c.key}
                    className={cn(
                      'min-h-[92px] border-b border-r border-border/65 p-1.5 [&:nth-child(7n)]:border-r-0 [&:nth-last-child(-n+7)]:border-b-0',
                      !c.inMonth && 'bg-subtle/45',
                    )}
                  >
                    <div className="mb-1 flex items-center justify-between px-1">
                      <span
                        className={cn(
                          'inline-flex h-5 w-5 items-center justify-center rounded-full text-[11.5px] num',
                          c.isToday
                            ? 'bg-primary font-semibold text-primary-foreground'
                            : c.inMonth
                              ? 'text-foreground/85'
                              : 'text-muted-foreground/70',
                        )}
                      >
                        {c.date.getDate()}
                      </span>
                      {items.length > 0 && <span className="text-[10.5px] text-muted-foreground num">{items.length}</span>}
                    </div>
                    <div className="space-y-1">
                      {shown.map(s => (
                        <button
                          key={s.id}
                          type="button"
                          onClick={() => onOpenDetail(s, 'episodes')}
                          className={cn(
                            'flex w-full items-center gap-1 rounded-md border px-1.5 py-0.5 text-left text-[11px] transition-colors hover:border-primary/50',
                            s.windowState === 'MISSING_ALERT'
                              ? 'border-[hsl(var(--destructive)/0.35)] bg-[hsl(var(--destructive-soft))] destructive-text'
                              : s.windowState === 'WINDOW_ACTIVE'
                                ? 'border-primary/35 bg-primary-soft primary-text'
                                : 'border-border bg-card text-foreground',
                          )}
                        >
                          <span className="truncate font-medium">{s.title}</span>
                          {!isSingleVideoMediaType(s.mediaType) && (
                            <span className="shrink-0 opacity-75 num">S{String(s.seasonNum || 1).padStart(2, '0')}</span>
                          )}
                        </button>
                      ))}
                      {items.length > 3 && (
                        <button
                          type="button"
                          onClick={() => toggleExpandedDay(c.key)}
                          className="w-full rounded px-1 py-0.5 text-left text-[10.5px] font-medium primary-text hover:bg-primary-soft/60 num"
                        >
                          {expanded ? '收起' : `+${items.length - 3} 部`}
                        </button>
                      )}
                    </div>
                  </div>
                )
              })}
            </div>
          </div>

          {unscheduled.length > 0 && (
            <div className="soft-card hidden space-y-2.5 p-4 sm:block">
              <div className="text-[12.5px] font-medium text-muted-foreground num">
                待排期（{unscheduled.length} 部）
              </div>
              <div className="flex flex-wrap gap-2">
                {unscheduled.map(s => (
                  <button
                    key={s.id}
                    type="button"
                    onClick={() => onOpenDetail(s, 'episodes')}
                    className="inline-flex max-w-[240px] items-center gap-1.5 rounded-lg border border-border bg-subtle/55 px-2.5 py-1.5 text-[12px] text-foreground transition-colors hover:border-primary/50 hover:bg-primary-soft/50"
                  >
                    <span className="truncate font-medium">{s.title}</span>
                    {!isSingleVideoMediaType(s.mediaType) && (
                      <span className="shrink-0 text-[11px] text-muted-foreground num">
                        S{String(s.seasonNum || 1).padStart(2, '0')}
                      </span>
                    )}
                  </button>
                ))}
              </div>
            </div>
          )}

          {/* Mobile compact mini-calendar + filtered list */}
          <div className="space-y-2.5 sm:hidden">
            <div className="soft-card overflow-hidden">
              <div className="grid grid-cols-7 border-b border-border bg-subtle/60">
                {WEEKDAYS.map(w => (
                  <div key={w} className="py-1.5 text-center text-[11px] font-medium text-muted-foreground">{w}</div>
                ))}
              </div>
              <div className="grid grid-cols-7 gap-y-0.5 p-1.5">
                {cells.map(c => {
                  const items = byDay.get(c.key) || []
                  const active = selectedMobileDay === c.key
                  return (
                    <button
                      key={c.key}
                      type="button"
                      aria-label={`${c.date.getMonth() + 1}月${c.date.getDate()}日${items.length > 0 ? `，${items.length} 条播出` : ''}`}
                      aria-pressed={active}
                      onClick={() => setSelectedMobileDay(prev => (prev === c.key ? '' : c.key))}
                      className={cn(
                        'relative flex h-9 flex-col items-center justify-center rounded-lg text-[12px] num transition-colors',
                        active
                          ? 'bg-primary font-semibold text-primary-foreground'
                          : c.isToday
                            ? 'bg-primary-soft font-semibold primary-text'
                            : c.inMonth
                              ? 'text-foreground hover:bg-subtle'
                              : 'text-muted-foreground/60 hover:bg-subtle/60',
                      )}
                    >
                      <span>{c.date.getDate()}</span>
                      {items.length > 0 && (
                        <span
                          className={cn(
                            'mt-0.5 h-1 w-1 rounded-full',
                            active
                              ? 'bg-primary-foreground'
                              : items.some(x => x.windowState === 'MISSING_ALERT')
                                ? 'bg-destructive'
                                : 'bg-primary',
                          )}
                        />
                      )}
                    </button>
                  )
                })}
              </div>
            </div>

            {selectedMobileDay && (
              <div className="flex items-center justify-between px-1 text-[12px] text-muted-foreground">
                <span className="num">已筛选：{selectedMobileDay}（{mobileList.length} 部）</span>
                <button type="button" onClick={() => setSelectedMobileDay('')} className="font-medium primary-text hover:underline">
                  查看全部
                </button>
              </div>
            )}

            <div className="soft-card divide-y divide-border/75 overflow-hidden">
              {mobileList.length === 0 ? (
                <div className="flex flex-col items-center gap-1.5 px-5 py-10 text-center text-[13px] text-muted-foreground">
                  <IconCalendar className="h-6 w-6 opacity-50" />
                  <span>{selectedMobileDay ? '该日期暂无追更计划' : '暂无追更中剧集'}</span>
                </div>
              ) : (
                mobileList.map(s => (
                  <div
                    key={s.id}
                    role="button"
                    tabIndex={0}
                    onClick={() => onOpenDetail(s, 'episodes')}
                    onKeyDown={e => {
                      if (e.key === 'Enter' || e.key === ' ') {
                        e.preventDefault()
                        onOpenDetail(s, 'episodes')
                      }
                    }}
                    className="flex cursor-pointer items-center justify-between gap-2 px-4 py-3 hover:bg-subtle/60 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring/45"
                  >
                    <div className="min-w-0">
                      <div className="truncate text-[14px] font-medium text-foreground">{s.title}</div>
                      <div className="text-[11.5px] text-muted-foreground num">{fmtShortTime(s.nextCheckAt)} · {getMediaTypeLabel(s.mediaType, defaultConfigs)}</div>
                    </div>
                    {renderSmallStatus(s)}
                  </div>
                ))
              )}
            </div>
          </div>
        </>
      ) : (
        <div className="soft-card divide-y divide-border/75 overflow-hidden">
          {airing.length === 0 ? (
            <div className="px-5 py-12 text-center text-[13px] text-muted-foreground">暂无活跃追更排期。</div>
          ) : (
            airing.map(s => (
              <div
                key={s.id}
                role="button"
                tabIndex={0}
                onClick={() => onOpenDetail(s, 'episodes')}
                onKeyDown={e => {
                  if (e.key === 'Enter' || e.key === ' ') {
                    e.preventDefault()
                    onOpenDetail(s, 'episodes')
                  }
                }}
                className="flex cursor-pointer flex-wrap items-center justify-between gap-3 px-5 py-3.5 transition-colors hover:bg-subtle/60 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring/45"
              >
                <div className="min-w-0">
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="truncate text-[14.5px] font-medium text-foreground">{s.title}</span>
                    {!isSingleVideoMediaType(s.mediaType) && (
                      <span className="text-[12px] text-muted-foreground num">S{String(s.seasonNum || 1).padStart(2, '0')}</span>
                    )}
                    <span className="rounded bg-subtle px-1.5 py-0.5 text-[11px] text-muted-foreground">{getMediaTypeLabel(s.mediaType, defaultConfigs)}</span>
                  </div>
                  <div className="mt-0.5 text-[12px] text-muted-foreground num">
                    下次检查：{fmtShortTime(s.nextCheckAt)} · {storageName(s.primaryStorageId)} {s.primaryDstPath}
                  </div>
                </div>
                {renderSmallStatus(s)}
              </div>
            ))
          )}
        </div>
      )}
    </div>
  )
}
