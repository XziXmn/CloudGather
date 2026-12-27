import React, { useState } from 'react'
import { ArrowCounterClockwise, MagnifyingGlass } from '@phosphor-icons/react'
import { toast } from 'sonner'
import { useApp } from '@/data/store'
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

export function LogsView() {
  const {
    logTab,
    setLogTab,
    tasks,
    runs,
    setRuns,
    liveLogs,
    setLiveLogs,
    cleanupQueue,
    setCleanupQueue,
    auditLog,
    addAudit,
    undoAudit,
    backendOnline,
  } = useApp()

  const [runTaskFilter, setRunTaskFilter] = useState('all')
  const [runStatusFilter, setRunStatusFilter] = useState('all')
  const [foldEmpty, setFoldEmpty] = useState(true)
  const [expandedRunId, setExpandedRunId] = useState<string | null>(null)
  const [liveFilter, setLiveFilter] = useState('all')
  const [liveSearch, setLiveSearch] = useState('')
  const [autoScroll, setAutoScroll] = useState(true)
  const [cleanSel, setCleanSel] = useState<Set<number>>(new Set())
  const [cleanConfirm, setCleanConfirm] = useState(false)
  const logBoxRef = React.useRef<HTMLDivElement | null>(null)

  React.useEffect(() => {
    if (autoScroll && logTab === 'live' && logBoxRef.current) {
      logBoxRef.current.scrollTop = 0
    }
  }, [liveLogs.length, autoScroll, logTab])

  const [clearLogsConfirm, setClearLogsConfirm] = useState(false)

  React.useEffect(() => {
    if (!backendOnline) return
    if (logTab === 'runs') {
      api.listRuns().then(r => Array.isArray(r) && setRuns(r)).catch(() => {})
    } else if (logTab === 'cleanup') {
      api.listCleanup().then(c => Array.isArray(c) && setCleanupQueue(c)).catch(() => {})
    } else if (logTab === 'audit') {
      api.listAudit().then(a => { if (Array.isArray(a)) { /* refresh handled via reload if needed */ } }).catch(() => {})
    }
  }, [logTab, backendOnline])

  const readyClean = cleanupQueue.filter(c => c.status === 'ready').length

  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-end justify-between gap-4 pt-2">
        <div>
          <h1 className="text-[22px] font-semibold tracking-tight text-foreground">日志</h1>
          <p className="mt-0.5 text-[13px] text-muted-foreground">运行记录、实时日志、延迟清理复核与操作记录</p>
        </div>
        <div className="overflow-x-auto pb-0.5">
          <KTabs
            value={logTab}
            onValueChange={setLogTab}
            items={[
              { value: 'runs', label: '运行记录' },
              { value: 'live', label: '实时日志' },
              { value: 'cleanup', label: '待清理源文件', count: readyClean },
              { value: 'audit', label: '操作记录' },
            ]}
          />
        </div>
      </div>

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
                    { value: 'cancelled', label: '已取消' },
                  ]}
                />
              </div>
            </div>
            <label className="flex h-9 cursor-pointer items-center gap-2 rounded-lg border border-border bg-card px-3 text-[13px]">
              <KCheckbox checked={foldEmpty} onCheckedChange={setFoldEmpty} />
              <span>隐藏无变更记录</span>
            </label>
          </div>
          <div className="soft-card divide-y divide-border/75 overflow-hidden">
            {(() => {
              const visibleRuns = runs.filter(r => {
                if (foldEmpty && r.empty) return false
                if (runTaskFilter !== 'all' && r.taskId !== runTaskFilter) return false
                if (runStatusFilter !== 'all' && r.status !== runStatusFilter) return false
                return true
              })
              if (visibleRuns.length === 0) {
                return (
                  <div className="flex flex-col items-center gap-2 py-12 text-center text-[13px] text-muted-foreground">
                    <span>暂无符合条件的运行记录</span>
                    {foldEmpty && (
                      <KButton variant="outline" size="sm" onClick={() => setFoldEmpty(false)}>
                        显示无变更记录
                      </KButton>
                    )}
                  </div>
                )
              }
              return visibleRuns.map(r => (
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
                    <div className="flex items-center gap-4 text-[12.5px] text-muted-foreground num">
                      <span>{r.start}</span>
                      <span>{r.duration}</span>
                      <span>{r.bytes}</span>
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
                            onClick={async () => {
                              if (backendOnline) {
                                try { await api.stopPipeline(r.taskId) } catch (e: any) { toast.error(e.message); return }
                              }
                              setRuns(prev => prev.map(x => (x.id === r.id ? { ...x, status: 'cancelled', duration: '已取消' } : x)))
                              toast.success('已终止本次运行')
                            }}
                          >
                            终止运行
                          </KButton>
                        )}
                      </div>
                      <p className="mt-2 text-foreground/85">{r.detail}</p>
                    </div>
                  )}
                </div>
              ))
            })()}
          </div>
        </div>
      )}

      {logTab === 'live' && (
        <div className="space-y-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex flex-wrap items-center gap-2">
              <div className="w-44">
                <KSelect
                  value={liveFilter}
                  onValueChange={setLiveFilter}
                  options={[
                    { value: 'all', label: '全局实时日志' },
                    ...tasks.map(t => ({ value: t.name, label: t.name })),
                    { value: 'MCP', label: 'MCP 调用' },
                  ]}
                />
              </div>
              <div className="relative w-48">
                <MagnifyingGlass className="pointer-events-none absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-muted-foreground/70" />
                <KInput value={liveSearch} onChange={e => setLiveSearch(e.target.value)} placeholder="过滤关键词..." className="pl-9" />
              </div>
            </div>
            <div className="flex items-center gap-2">
              <label className="flex h-9 cursor-pointer items-center gap-2 rounded-lg border border-border bg-card px-3 text-[13px]">
                <KCheckbox checked={autoScroll} onCheckedChange={setAutoScroll} />
                <span>自动滚动</span>
              </label>
              <KButton variant="ghost" size="sm" onClick={() => setClearLogsConfirm(true)}>
                清空日志
              </KButton>
            </div>
          </div>
          <div className="soft-card p-4">
            <div ref={logBoxRef} className="max-h-[420px] space-y-1 overflow-y-auto font-mono text-[12px] leading-relaxed">
              {(() => {
                const visibleLogs = liveLogs.filter(
                  l => (liveFilter === 'all' || l.task === liveFilter) && (!liveSearch.trim() || l.msg.toLowerCase().includes(liveSearch.trim().toLowerCase())),
                )
                if (visibleLogs.length === 0) {
                  return <div className="py-10 text-center font-sans text-[13px] text-muted-foreground">暂无匹配的实时日志</div>
                }
                return visibleLogs.map((l, i) => (
                  <div key={(l as any).id || `${l.t}-${l.task}-${i}`} className="flex gap-3 rounded px-1.5 py-0.5 hover:bg-subtle">
                    <span className="shrink-0 text-muted-foreground num">{l.t}</span>
                    <span
                      className={cn(
                        'w-9 shrink-0 font-medium',
                        l.lvl === 'ok' ? 'success-text' : l.lvl === 'warn' ? 'warning-text' : l.lvl === 'err' ? 'destructive-text' : 'primary-text',
                      )}
                    >
                      {l.lvl === 'ok' ? '完成' : l.lvl === 'warn' ? '提醒' : l.lvl === 'err' ? '异常' : '信息'}
                    </span>
                    <span className="shrink-0 text-muted-foreground">[{l.task}]</span>
                    <span className="min-w-0 break-words text-foreground">{l.msg}</span>
                  </div>
                ))
              })()}
              {liveLogs.length === 0 && (
                <div className="py-10 text-center font-sans text-[13px] text-muted-foreground">暂无实时日志显示</div>
              )}
            </div>
          </div>
        </div>
      )}

      {logTab === 'cleanup' && (
        <div className="space-y-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="text-[13px] text-muted-foreground">执行删除前会再次核验远端文件存在性与大小一致性，避免误删唯一副本。</span>
            <KButton variant="primary" size="sm" disabled={cleanSel.size === 0} onClick={() => setCleanConfirm(true)}>
              校验并清理 ({cleanSel.size})
            </KButton>
          </div>
          <div className="soft-card divide-y divide-border/75 overflow-hidden">
            {cleanupQueue.length === 0 ? (
              <div className="space-y-1 py-12 text-center text-[13px] text-muted-foreground">
                <div className="text-[13.5px] font-medium text-foreground/80">当前没有待清理源文件</div>
                <div>在任务中启用「延迟清理源文件」模块后，到期文件将在此展示供安全复核。</div>
              </div>
            ) : (
              cleanupQueue.map(c => (
                <div key={c.id} className="flex items-start justify-between gap-4 px-5 py-3.5">
                  <div className="flex min-w-0 flex-1 items-start gap-3">
                    <div className="pt-1">
                      <KCheckbox
                        checked={cleanSel.has(c.id)}
                        disabled={c.status !== 'ready'}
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
                        <span className="truncate font-mono text-[13px] font-medium text-foreground">{c.file}</span>
                        {c.status === 'ready' ? <StatusText tone="success">可清理</StatusText> : <StatusText tone="warning">已拦截</StatusText>}
                      </div>
                      <div className="mt-0.5 text-[12.5px] text-muted-foreground num">{c.task} · {c.size} · {c.due}</div>
                      <div className={cn('mt-0.5 text-[12.5px]', c.status === 'blocked' ? 'warning-text' : 'text-muted-foreground')}>
                        {c.reason}
                      </div>
                    </div>
                  </div>
                  <KButton
                    variant="ghost"
                    size="sm"
                    onClick={async () => {
                      if (backendOnline) {
                        try { await api.dismissCleanup(c.id) } catch (e: any) { toast.error(e.message); return }
                      }
                      setCleanupQueue(p => p.filter(x => x.id !== c.id))
                      setCleanSel(p => { const n = new Set(p); n.delete(c.id); return n })
                      toast('已忽略该待清理项')
                    }}
                  >
                    忽略
                  </KButton>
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
              <div key={au.id} className="flex items-center justify-between gap-4 px-5 py-3.5">
                <div className="min-w-0 flex-1">
                  <div className="flex flex-wrap items-center gap-2">
                    <span className={cn('text-[12.5px] font-medium', au.kind === 'ai' ? 'primary-text' : 'text-muted-foreground')}>
                      {au.actor}
                    </span>
                    <span className={cn('text-[13.5px]', au.undone ? 'text-muted-foreground line-through' : 'text-foreground')}>
                      {au.action}
                    </span>
                  </div>
                  <div className="mt-0.5 text-[12px] text-muted-foreground num">{au.time} · {au.scope}</div>
                </div>
                {au.reversible && !au.undone ? (
                  <KButton
                    variant="outline"
                    size="sm"
                    onClick={async () => {
                      if (backendOnline) {
                        try {
                          await api.undoAudit(au.id)
                          undoAudit(au.id)
                        } catch (e: any) {
                          toast.error(`撤销失败：${e.message}`)
                        }
                        return
                      }
                      undoAudit(au.id)
                    }}
                  >
                    <ArrowCounterClockwise className="h-3.5 w-3.5" /> 撤销
                  </KButton>
                ) : (
                  <span className="text-[12px] text-muted-foreground">{au.undone ? '已撤销' : '不可撤销'}</span>
                )}
              </div>
            ))
            )}
          </div>
        </div>
      )}

      <ConfirmModal
        open={clearLogsConfirm}
        title="清空实时日志"
        desc="将清空全部实时日志记录（运行记录与操作记录不受影响），确定继续吗？"
        confirmText="确认清空"
        danger
        onCancel={() => setClearLogsConfirm(false)}
        onConfirm={async () => {
          if (backendOnline) {
            try { await api.clearLogs() } catch (e: any) { toast.error(e.message); return }
          }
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
          const ids = [...cleanSel]
          if (backendOnline) {
            try {
              const res = await api.executeCleanup(ids)
              setCleanupQueue(p => p.filter(c => !cleanSel.has(c.id)))
              setCleanSel(new Set())
              setCleanConfirm(false)
              toast.success(`已清理 ${res.deleted ?? 0} 个文件${res.blocked ? `，拦截 ${res.blocked} 个` : ''}`)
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
