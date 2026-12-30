import React, { useMemo, useRef, useState } from 'react'
import { IconClose, IconRefresh, IconSearch, IconUndo } from '@/components/icons/AppIcons'
import { toast } from 'sonner'
import { hydrateTasksFromRuns, mergeRuntimeTaskStats, normalizePipeline, useApp } from '@/data/store'
import { api } from '@/lib/api'
import {
  ConfirmModal,
  KButton,
  KCheckbox,
  KInput,
  KSelect,
  KTabs,
  StatusText,
} from '@/components/kit/KitPrimitives'
import { cn } from '@/lib/utils'

function formatCleanupDue(due: string, dueAtIso?: string): string {
  if (!dueAtIso) return due
  const dt = new Date(dueAtIso)
  if (Number.isNaN(dt.getTime())) return due
  const now = new Date()
  if (dt.getTime() <= now.getTime()) return '已到期'
  const hhmm = `${String(dt.getHours()).padStart(2, '0')}:${String(dt.getMinutes()).padStart(2, '0')}`
  const sameDay = (a: Date, b: Date) => a.getFullYear() === b.getFullYear() && a.getMonth() === b.getMonth() && a.getDate() === b.getDate()
  if (sameDay(dt, now)) return `今天 ${hhmm} 到期`
  const tmr = new Date(now.getTime() + 86400000)
  if (sameDay(dt, tmr)) return `明天 ${hhmm} 到期`
  return `将于 ${dt.getFullYear()}-${String(dt.getMonth() + 1).padStart(2, '0')}-${String(dt.getDate()).padStart(2, '0')} ${hhmm} 到期`
}

export function LogsView() {
  const {
    logTab,
    setLogTab,
    tasks,
    setTasks,
    runs,
    setRuns,
    liveLogs,
    setLiveLogs,
    cleanupQueue,
    setCleanupQueue,
    auditLog,
    setAuditLog,
    addAudit,
    undoAudit,
    backendOnline,
    refreshBootstrap,
  } = useApp()

  const [runTaskFilter, setRunTaskFilter] = useState('all')
  const [runStatusFilter, setRunStatusFilter] = useState('all')
  const [foldEmpty, setFoldEmpty] = useState(true)
  const [expandedRunId, setExpandedRunId] = useState<string | null>(null)
  const [stoppingRunTask, setStoppingRunTask] = useState<string | null>(null)
  const [liveFilter, setLiveFilter] = useState('all')
  const [liveLevel, setLiveLevel] = useState('all')
  const [liveSearch, setLiveSearch] = useState('')
  const [autoScroll, setAutoScroll] = useState(true)
  const manualPausedRef = useRef(false)
  const [cleanSel, setCleanSel] = useState<Set<number>>(new Set())
  const [cleanConfirm, setCleanConfirm] = useState(false)
  const [dismissingIds, setDismissingIds] = useState<Set<number>>(new Set())
  const [undoingIds, setUndoingIds] = useState<Set<string>>(new Set())
  const [undoConfirmItem, setUndoConfirmItem] = useState<typeof auditLog[number] | null>(null)
  const undoBusy = undoingIds.size > 0
  const [tabLoading, setTabLoading] = useState(false)
  const [tabError, setTabError] = useState('')
  const logBoxRef = React.useRef<HTMLDivElement | null>(null)
  const tabReqRef = React.useRef(0)

  const [clearLogsConfirm, setClearLogsConfirm] = useState(false)

  const isCleanupDue = (c: { status: string; dueAtIso?: string }) => {
    if (c.status !== 'ready') return false
    if (!c.dueAtIso) return true
    const ts = Date.parse(c.dueAtIso)
    return Number.isNaN(ts) || ts <= Date.now()
  }

  const syncCleanupQueue = React.useCallback((list: any[]) => {
    setCleanupQueue(list)
    const selectableIds = new Set(list.filter(c => isCleanupDue(c)).map(c => c.id))
    setCleanSel(prev => new Set([...prev].filter(id => selectableIds.has(id))))
  }, [setCleanupQueue])

  const cancelTabReload = React.useCallback(() => {
    tabReqRef.current += 1
    setTabLoading(false)
  }, [])

  const reloadActiveTab = React.useCallback(() => {
    if (!backendOnline) {
      setTabLoading(false)
      setTabError('')
      return
    }
    const reqId = ++tabReqRef.current
    setTabLoading(true)
    setTabError('')
    const task =
      logTab === 'runs'
        ? api.listRuns().then(r => { if (tabReqRef.current === reqId && Array.isArray(r)) setRuns(r) })
        : logTab === 'live'
          ? api.listLogs().then(l => { if (tabReqRef.current === reqId && Array.isArray(l)) setLiveLogs(l) })
          : logTab === 'cleanup'
            ? api.listCleanup().then(c => { if (tabReqRef.current === reqId && Array.isArray(c)) syncCleanupQueue(c) })
            : api.listAudit().then(a => { if (tabReqRef.current === reqId && Array.isArray(a)) setAuditLog(a) })
    task
      .catch((e: any) => { if (tabReqRef.current === reqId) setTabError(e?.message || '加载失败，请重试') })
      .finally(() => { if (tabReqRef.current === reqId) setTabLoading(false) })
  }, [logTab, backendOnline, syncCleanupQueue, setAuditLog, setRuns, setLiveLogs])

  React.useEffect(() => {
    reloadActiveTab()
  }, [reloadActiveTab])

  const readyItems = useMemo(() => cleanupQueue.filter(c => isCleanupDue(c)), [cleanupQueue])
  const readyClean = readyItems.length
  const allReadySelected = readyClean > 0 && readyItems.every(c => cleanSel.has(c.id))

  const visibleRuns = useMemo(() => runs.filter(r => {
    if (foldEmpty && r.empty) return false
    if (runTaskFilter !== 'all' && r.taskId !== runTaskFilter) return false
    if (runStatusFilter !== 'all' && r.status !== runStatusFilter) return false
    return true
  }), [runs, foldEmpty, runTaskFilter, runStatusFilter])

  const deferredLiveSearch = React.useDeferredValue(liveSearch)
  const visibleLogs = useMemo(() => {
    const q = deferredLiveSearch.trim().toLowerCase()
    return liveLogs.filter(l => {
      if (liveLevel !== 'all' && l.lvl !== liveLevel) return false
      if (liveFilter !== 'all') {
        if (liveFilter === 'MCP') {
          if (l.task !== 'MCP') return false
        } else if (l.taskId ? l.taskId !== liveFilter : l.task !== tasks.find(t => t.id === liveFilter)?.name) {
          return false
        }
      }
      const msg = (l.msg ?? '').toLowerCase()
      const taskName = (l.task ?? '').toLowerCase()
      if (q && !msg.includes(q) && !taskName.includes(q)) return false
      return true
    })
  }, [liveLogs, liveLevel, liveFilter, deferredLiveSearch, tasks])

  const latestLogKey = visibleLogs[0]
    ? `${visibleLogs[0].id ?? visibleLogs[0]._seq ?? ''}-${visibleLogs[0].t}-${visibleLogs.length}`
    : '0'
  React.useEffect(() => {
    if (autoScroll && logTab === 'live' && logBoxRef.current) {
      logBoxRef.current.scrollTop = 0
    }
  }, [latestLogKey, autoScroll, logTab])

  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-end justify-between gap-4">
        <h1 className="text-[20px] font-semibold tracking-[-0.015em] text-foreground">日志</h1>
        <div className="flex max-w-full min-w-0 items-center gap-3 overflow-x-auto pb-0.5">
          <KTabs
            variant="underline"
            value={logTab}
            onValueChange={setLogTab}
            items={[
              { value: 'runs', label: '运行记录' },
              { value: 'live', label: '实时日志' },
              { value: 'cleanup', label: '待清理', count: readyClean },
              { value: 'audit', label: '操作记录' },
            ]}
          />
          {backendOnline && (
            <KButton variant="ghost" size="icon" disabled={tabLoading} title="刷新" aria-label="刷新" onClick={reloadActiveTab} className="shrink-0">
              <IconRefresh className={cn('h-4 w-4', tabLoading && 'animate-spin')} />
            </KButton>
          )}
        </div>
      </div>

      {tabError && (
        <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-[hsl(var(--destructive)/0.35)] bg-[hsl(var(--destructive-soft))] px-4 py-2.5 text-[12.5px] destructive-text">
          <span className="min-w-0 break-words">加载失败：{tabError}</span>
          <KButton variant="outline" size="sm" onClick={reloadActiveTab}>重新加载</KButton>
        </div>
      )}

      {logTab === 'runs' && (
        <div className="space-y-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex flex-wrap items-center gap-2">
              <div className="w-44">
                <KSelect
                  value={runTaskFilter}
                  onValueChange={setRunTaskFilter}
                  options={[{ value: 'all', label: '全部任务' }, ...tasks.map(t => ({ value: t.id, label: t.name }))]}
                />
              </div>
              <div className="w-28">
                <KSelect
                  value={runStatusFilter}
                  onValueChange={setRunStatusFilter}
                  options={[
                    { value: 'all', label: '全部状态' },
                    { value: 'running', label: '运行中' },
                    { value: 'queued', label: '排队中' },
                    { value: 'ok', label: '成功' },
                    { value: 'error', label: '失败' },
                    { value: 'offline', label: '存储离线' },
                    { value: 'cancelled', label: '已取消' },
                  ]}
                />
              </div>
            </div>
            <label className="flex h-9 cursor-pointer items-center gap-2 rounded-[10px] border border-border/90 bg-card px-3 text-[13px] shadow-[0_1px_1.5px_rgba(15,23,42,0.03)]">
              <KCheckbox checked={foldEmpty} aria-label="隐藏无变更记录" onCheckedChange={setFoldEmpty} />
              <span>隐藏无变更记录</span>
            </label>
          </div>
          <div className="soft-card divide-y divide-border/75 overflow-hidden">
            {visibleRuns.length === 0 ? (
              <div className="flex flex-col items-center gap-2 py-12 text-center text-[13px] text-muted-foreground">
                <span>暂无符合条件的运行记录</span>
                {foldEmpty && (
                  <KButton variant="outline" size="sm" onClick={() => setFoldEmpty(false)}>
                    显示无变更记录
                  </KButton>
                )}
              </div>
            ) : visibleRuns.map(r => (
              <div key={r.id}>
                <button
                  type="button"
                  onClick={() => setExpandedRunId(prev => (prev === r.id ? null : r.id))}
                  className="flex w-full flex-wrap items-center justify-between gap-3 px-5 py-3.5 text-left transition-colors hover:bg-subtle"
                >
                  <div className="flex min-w-0 items-center gap-3">
                    {r.status === 'ok' ? (
                      <StatusText tone="success">成功</StatusText>
                    ) : r.status === 'error' ? (
                      <StatusText tone="danger">失败</StatusText>
                    ) : r.status === 'offline' ? (
                      <StatusText tone="warning">存储离线</StatusText>
                    ) : r.status === 'queued' ? (
                      <StatusText tone="warning">排队中</StatusText>
                    ) : r.status === 'cancelled' ? (
                      <StatusText tone="muted">已取消</StatusText>
                    ) : (
                      <StatusText tone="primary" pulse>运行中</StatusText>
                    )}
                    <span className="truncate text-[14px] font-medium text-foreground">{r.taskName}</span>
                    {r.empty && <span className="text-[12px] text-muted-foreground">无变更</span>}
                  </div>
                  <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-[12.5px] text-muted-foreground num">
                    <span className="sm:min-w-[84px] sm:text-right">{r.start}</span>
                    <span className="sm:min-w-[54px] sm:text-right">{r.duration}</span>
                    <span className="sm:min-w-[54px] sm:text-right">{r.bytes}</span>
                  </div>
                </button>
                {expandedRunId === r.id && (
                  <div className="border-t border-border/60 bg-subtle/50 px-5 py-3.5 text-[13px]">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <span className="text-muted-foreground num">成功 {r.ok} · 跳过 {r.skip} · 失败 {r.fail}</span>
                      {(r.status === 'running' || r.status === 'queued') && (
                        <KButton
                          variant="dangerSoft"
                          size="sm"
                          disabled={stoppingRunTask === r.taskId}
                          onClick={async () => {
                            setStoppingRunTask(r.taskId)
                            try {
                              if (backendOnline) {
                                const res = await api.stopPipeline(r.taskId)
                                const fresh = await api.listRuns().catch(() => null)
                                const boot = await api.bootstrap().catch(() => null)
                                const nextRuns = Array.isArray(fresh) ? fresh : (Array.isArray(boot?.runs) ? boot.runs : runs)
                                if (Array.isArray(fresh)) setRuns(fresh)
                                else if (Array.isArray(boot?.runs)) setRuns(boot.runs)
                                if (boot && Array.isArray(boot.pipelines)) {
                                  setTasks(prev => {
                                    const hydrated = hydrateTasksFromRuns(boot.pipelines.map(normalizePipeline), nextRuns)
                                    const prevMap = new Map(prev.map(t => [t.id, t]))
                                    return hydrated.map(t => mergeRuntimeTaskStats(t, prevMap.get(t.id)))
                                  })
                                }
                                if (res?.stopped) toast.success('已请求终止该任务及排队运行')
                                else toast.info('该运行已结束，已刷新最新状态')
                              } else {
                                setRuns(prev => prev.map(x => (x.taskId === r.taskId && (x.status === 'running' || x.status === 'queued') ? { ...x, status: 'cancelled', duration: '已取消' } : x)))
                                toast.success('已终止本次运行')
                              }
                            } catch (e: any) { toast.error(e.message) }
                            finally { setStoppingRunTask(null) }
                          }}
                        >
                          {stoppingRunTask === r.taskId ? '终止中...' : '终止任务并清空排队'}
                        </KButton>
                      )}
                    </div>
                    <p className="mt-2 break-words text-foreground/85">{r.detail}</p>
                  </div>
                )}
              </div>
            ))}
          </div>
        </div>
      )}

      {logTab === 'live' && (
        <div className="space-y-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex flex-wrap items-center gap-2">
              <div className="w-40">
                <KSelect
                  value={liveFilter}
                  onValueChange={setLiveFilter}
                  options={[
                    { value: 'all', label: '全局实时日志' },
                    ...tasks.map(t => ({ value: t.id, label: t.name })),
                    { value: 'MCP', label: 'MCP 调用' },
                  ]}
                />
              </div>
              <div className="w-28">
                <KSelect
                  value={liveLevel}
                  onValueChange={setLiveLevel}
                  options={[
                    { value: 'all', label: '全部级别' },
                    { value: 'info', label: '信息' },
                    { value: 'ok', label: '完成' },
                    { value: 'warn', label: '提醒' },
                    { value: 'err', label: '异常' },
                  ]}
                />
              </div>
              <div className="relative min-w-[160px] flex-1 sm:w-48 sm:flex-none">
                <IconSearch className="pointer-events-none absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-muted-foreground/70" />
                <KInput value={liveSearch} onChange={e => setLiveSearch(e.target.value)} placeholder="过滤关键词..." className="pl-9 pr-8" />
                {liveSearch && (
                  <button
                    type="button"
                    onClick={() => setLiveSearch('')}
                    className="absolute right-2.5 top-1/2 -translate-y-1/2 text-muted-foreground hover:text-foreground"
                    aria-label="清空搜索"
                  >
                    <IconClose className="h-3.5 w-3.5" />
                  </button>
                )}
              </div>
            </div>
            <div className="flex flex-wrap items-center gap-2">
              <span className="text-[12px] text-muted-foreground num">共 {visibleLogs.length} 条</span>
              <label className="flex h-9 cursor-pointer items-center gap-2 rounded-[10px] border border-border/90 bg-card px-3 text-[13px] shadow-[0_1px_1.5px_rgba(15,23,42,0.03)]">
                <KCheckbox
                  checked={autoScroll}
                  aria-label="自动滚动实时日志"
                  onCheckedChange={v => {
                    manualPausedRef.current = !v
                    setAutoScroll(v)
                  }}
                />
                <span>自动滚动</span>
              </label>
              <KButton variant="ghost" size="sm" onClick={() => setClearLogsConfirm(true)}>
                清空日志
              </KButton>
            </div>
          </div>
          <div className="soft-card p-4">
            <div
              ref={logBoxRef}
              onScroll={e => {
                const st = e.currentTarget.scrollTop
                if (st > 24 && autoScroll) setAutoScroll(false)
                else if (!manualPausedRef.current && st <= 8 && !autoScroll) setAutoScroll(true)
              }}
              className="max-h-[420px] space-y-1 overflow-y-auto font-mono text-[12px] leading-relaxed"
            >
              {visibleLogs.length === 0 ? (
                <div className="py-10 text-center font-sans text-[13px] text-muted-foreground">
                  {liveLogs.length === 0 ? '暂无实时日志显示' : '暂无匹配的实时日志'}
                </div>
              ) : visibleLogs.map(l => (
                <div key={l.id ? `log-${l.id}` : `seq-${l._seq ?? `${l.t}-${l.task}-${l.msg.slice(0, 16)}`}`} className="flex flex-col gap-0.5 rounded px-1.5 py-1 hover:bg-subtle sm:flex-row sm:gap-3 sm:py-0.5">
                  <div className="flex shrink-0 items-center gap-2 sm:gap-3">
                    <span className="shrink-0 text-muted-foreground num">{l.t}</span>
                    <span
                      className={cn(
                        'w-9 shrink-0 font-medium',
                        l.lvl === 'ok' ? 'success-text' : l.lvl === 'warn' ? 'warning-text' : l.lvl === 'err' ? 'destructive-text' : 'primary-text',
                      )}
                    >
                      {l.lvl === 'ok' ? '完成' : l.lvl === 'warn' ? '提醒' : l.lvl === 'err' ? '异常' : '信息'}
                    </span>
                    <span className="max-w-[140px] shrink-0 truncate text-muted-foreground sm:max-w-[120px]" title={l.task}>[{l.task}]</span>
                  </div>
                  <span className="min-w-0 break-words text-foreground">{l.msg}</span>
                </div>
              ))}
            </div>
          </div>
        </div>
      )}

      {logTab === 'cleanup' && (
        <div className="space-y-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex flex-wrap items-center gap-3">
              {readyClean > 0 && (
                <label className="flex h-9 cursor-pointer items-center gap-2 rounded-[10px] border border-border/90 bg-card px-3 text-[12.5px] shadow-[0_1px_1.5px_rgba(15,23,42,0.03)]">
                  <KCheckbox
                    checked={allReadySelected}
                    onCheckedChange={() => {
                      if (allReadySelected) setCleanSel(new Set())
                      else setCleanSel(new Set(readyItems.map(c => c.id)))
                    }}
                  />
                  <span>全选可清理项 ({readyClean})</span>
                </label>
              )}
              <span className="text-[13px] text-muted-foreground">执行删除前会再次核验远端文件存在性与大小一致性，避免误删唯一副本。</span>
            </div>
            <KButton variant="primary" size="sm" disabled={cleanSel.size === 0 || dismissingIds.size > 0} onClick={() => setCleanConfirm(true)}>
              校验并清理 ({cleanSel.size})
            </KButton>
          </div>
          <div className="soft-card divide-y divide-border/75 overflow-hidden">
            {cleanupQueue.length === 0 ? (
              <div className="space-y-1 py-12 text-center text-[13px] text-muted-foreground">
                <div className="text-[13.5px] font-medium text-foreground/80">当前没有待清理源文件</div>
                <div>在任务中启用「延迟清理」模块后，到期文件将在此展示供安全复核。</div>
              </div>
            ) : (
              cleanupQueue.map(c => (
                <div key={c.id} className="flex flex-col gap-2 px-5 py-3.5 sm:flex-row sm:items-start sm:justify-between sm:gap-4">
                  <div className="flex min-w-0 flex-1 items-start gap-3">
                    <div className="pt-1" title={!isCleanupDue(c) && c.status === 'ready' ? '尚未到期，暂不可清理' : undefined}>
                      <KCheckbox
                        checked={cleanSel.has(c.id)}
                        disabled={!isCleanupDue(c)}
                        aria-label={`选择 ${c.file}`}
                        onCheckedChange={() =>
                          setCleanSel(prev => {
                            const n = new Set(prev)
                            if (n.has(c.id)) n.delete(c.id)
                            else n.add(c.id)
                            return n
                          })
                        }
                      />
                    </div>
                    <div className="min-w-0">
                      <div className="flex flex-wrap items-center gap-2.5">
                        <span className="break-all font-mono text-[13px] font-medium text-foreground">{c.file}</span>
                        {isCleanupDue(c) ? <StatusText tone="success">可清理</StatusText> : c.status === 'ready' ? <StatusText tone="muted">待到期</StatusText> : <StatusText tone="warning">已拦截</StatusText>}
                      </div>
                      <div className="mt-0.5 text-[12.5px] text-muted-foreground num">
                        {c.task} · {c.size} · {formatCleanupDue(c.due, c.dueAtIso)}
                      </div>
                      <div className={cn('mt-0.5 text-[12.5px]', c.status === 'blocked' ? 'warning-text' : 'text-muted-foreground')}>
                        {c.reason}
                      </div>
                    </div>
                  </div>
                  <div className="flex justify-end sm:shrink-0">
                    <KButton
                      variant="ghost"
                      size="sm"
                      disabled={dismissingIds.has(c.id)}
                      onClick={async () => {
                        setDismissingIds(prev => new Set(prev).add(c.id))
                        cancelTabReload()
                        try {
                          if (backendOnline) {
                            await api.dismissCleanup(c.id)
                          }
                          cancelTabReload()
                          setCleanupQueue(p => p.filter(x => x.id !== c.id))
                          setCleanSel(p => { const n = new Set(p); n.delete(c.id); return n })
                          toast('已忽略该待清理项')
                        } catch (e: any) { toast.error(e.message) }
                        finally {
                          setDismissingIds(prev => { const n = new Set(prev); n.delete(c.id); return n })
                        }
                      }}
                    >
                      {dismissingIds.has(c.id) ? '处理中...' : '忽略'}
                    </KButton>
                  </div>
                </div>
              ))
            )}
          </div>
        </div>
      )}

      {logTab === 'audit' && (
        <div className="space-y-3">
          <div className="text-[13px] text-muted-foreground">
            统一记录手动操作与外部 AI 助手（MCP）的关键变更，支持一键撤销。
          </div>
          <div className="soft-card divide-y divide-border/75 overflow-hidden">
            {auditLog.length === 0 ? (
              <div className="py-12 text-center text-[13px] text-muted-foreground">
                暂无操作记录，后续任务变更、批量重命名及 AI 助手操作都会记录在此。
              </div>
            ) : (
            auditLog.map(au => (
              <div key={au.id} className="flex flex-col gap-2 px-5 py-3.5 sm:flex-row sm:items-center sm:justify-between sm:gap-4">
                <div className="min-w-0 flex-1">
                  <div className="flex flex-wrap items-center gap-2">
                    <span
                      className={cn(
                        'inline-flex shrink-0 items-center rounded-md px-1.5 py-0.5 text-[10.5px] font-medium',
                        au.kind === 'ai'
                          ? 'bg-primary-soft primary-text'
                          : au.kind === 'system'
                            ? 'bg-amber-500/12 text-amber-700 dark:bg-amber-400/15 dark:text-amber-300'
                            : 'bg-muted text-muted-foreground',
                      )}
                    >
                      {au.kind === 'ai' ? 'AI' : au.kind === 'system' ? '系统' : '人工'}
                    </span>
                    <span className="text-[12.5px] font-medium text-muted-foreground">{au.actor}</span>
                    <span className={cn('min-w-0 break-words text-[13.5px]', au.undone ? 'text-muted-foreground line-through' : 'text-foreground')}>
                      {au.action}
                    </span>
                  </div>
                  <div className="mt-1 flex items-center gap-2 text-[12px] text-muted-foreground num">
                    <span>{au.time}</span>
                    <span className="text-border">·</span>
                    <span>{au.scope}</span>
                  </div>
                </div>
                <div className="flex justify-end sm:shrink-0">
                  {au.reversible && !au.undone ? (
                    <KButton
                      variant="outline"
                      size="sm"
                      disabled={undoBusy}
                      onClick={() => setUndoConfirmItem(au)}
                    >
                      <IconUndo className="h-3.5 w-3.5" /> {undoingIds.has(au.id) ? '撤销中...' : '撤销'}
                    </KButton>
                  ) : (
                    <span className="text-[12px] text-muted-foreground">{au.undone ? '已撤销' : '不可撤销'}</span>
                  )}
                </div>
              </div>
            ))
            )}
          </div>
        </div>
      )}

      <ConfirmModal
        open={undoConfirmItem != null}
        title="撤销此操作"
        desc={undoConfirmItem ? `确定撤销「${undoConfirmItem.action}」吗？该操作将尝试回滚对应变更，请确认当前状态。` : ''}
        confirmText="确认撤销"
        danger
        onCancel={() => { if (!undoBusy) setUndoConfirmItem(null) }}
        onConfirm={async () => {
          const au = undoConfirmItem
          if (!au || undoBusy) return
          setUndoingIds(prev => new Set(prev).add(au.id))
          cancelTabReload()
          try {
            if (backendOnline) {
              await api.undoAudit(au.id)
              cancelTabReload()
              const ok = await refreshBootstrap()
              if (ok) {
                toast.success(`已撤销：${au.action}`)
              } else {
                setAuditLog(prev => prev.map(x => (x.id === au.id ? { ...x, undone: true } : x)))
                toast.warning('已撤销，但刷新页面状态失败，请手动刷新')
              }
              setUndoConfirmItem(null)
              return
            }
            undoAudit(au.id)
            setUndoConfirmItem(null)
          } catch (e: any) {
            toast.error(`撤销失败：${e.message}`)
          } finally {
            setUndoingIds(prev => { const n = new Set(prev); n.delete(au.id); return n })
          }
        }}
      />

      <ConfirmModal
        open={clearLogsConfirm}
        title="清空实时日志"
        desc="将清空全部实时日志记录（运行记录与操作记录不受影响），确定继续吗？"
        confirmText="确认清空"
        danger
        onCancel={() => setClearLogsConfirm(false)}
        onConfirm={async () => {
          cancelTabReload()
          if (backendOnline) {
            try { await api.clearLogs() } catch (e: any) { toast.error(e.message); return }
          }
          cancelTabReload()
          setLiveLogs([])
          setClearLogsConfirm(false)
          toast.success('已清空全部实时日志')
        }}
      />

      <ConfirmModal
        open={cleanConfirm}
        title="复核并清理源文件"
        desc={`将对选中的 ${cleanSel.size} 个本地源文件再次执行内容与远端存在性核验，通过后安全删除。`}
        confirmText="复核并清理"
        danger
        onCancel={() => setCleanConfirm(false)}
        onConfirm={async () => {
          const ids = [...cleanSel].filter(id => !dismissingIds.has(id))
          if (ids.length === 0) {
            setCleanConfirm(false)
            return
          }
          cancelTabReload()
          if (backendOnline) {
            try {
              const res = await api.executeCleanup(ids)
              cancelTabReload()
              const fresh = await api.listCleanup().catch(() => null)
              if (Array.isArray(fresh)) {
                syncCleanupQueue(fresh)
              } else if ((res.blocked ?? 0) === 0) {
                const doneSet = new Set(ids)
                setCleanupQueue(p => p.filter(x => !doneSet.has(x.id)))
                setCleanSel(new Set())
              } else {
                setCleanSel(new Set())
                toast.info('队列刷新失败，请手动刷新页面查看被拦截项状态')
              }
              api.listAudit().then(a => Array.isArray(a) && setAuditLog(a)).catch(() => {})
              setCleanConfirm(false)
              if (res.blocked > 0) {
                toast.warning(`已清理 ${res.deleted ?? 0} 个文件，拦截 ${res.blocked} 个（请查看拦截原因）`)
              } else {
                toast.success(`已清理 ${res.deleted ?? 0} 个文件`)
              }
            } catch (e: any) {
              toast.error(`清理失败：${e.message}`)
            }
            return
          }
          const n = cleanSel.size
          setCleanupQueue(p => p.filter(c => !cleanSel.has(c.id)))
          setCleanSel(new Set())
          setCleanConfirm(false)
          addAudit(`复核并清理了 ${n} 个本地源文件`, '安全清源')
          toast.success(`已完成复核并清理 ${n} 个文件`)
        }}
      />
    </div>
  )
}
