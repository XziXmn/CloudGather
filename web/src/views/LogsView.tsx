import React, { useMemo, useRef, useState } from 'react'
import { IconChevronDown, IconClose, IconRefresh, IconSearch, IconUndo } from '@/components/icons/AppIcons'
import { toast } from 'sonner'
import {
  hydrateTasksFromRuns,
  mergeRuntimeTaskStats,
  normalizePipeline,
  useApp,
  type AuditEntry,
  type CleanupItem,
  type LiveLogLine,
  type RunRecord,
} from '@/data/store'
import { api, type MediaWarpLogEntry } from '@/lib/api'
import {
  ConfirmModal,
  KButton,
  KCheckbox,
  KInput,
  KSelect,
} from '@/components/kit/KitPrimitives'
import { cn } from '@/lib/utils'

type LogCategory = 'all' | 'runs' | 'live' | 'proxy' | '302' | 'audit' | 'cleanup'
type RowCategory = 'run' | 'live' | 'proxy' | '302' | 'audit' | 'cleanup'
type ToneLevel = 'ok' | 'info' | 'warn' | 'err'

interface UnifiedLogRow {
  key: string
  ts: number
  time: string
  category: RowCategory
  badge: string
  tone: ToneLevel
  statusText: string
  source: string
  summary: string
  duration?: string
  cache?: string
  searchText: string
  isEmptyRun?: boolean
  details: Array<{ label: string; value: string; mono?: boolean }>
  run?: RunRecord
  audit?: AuditEntry
  cleanup?: CleanupItem
  cleanupDue?: boolean
}

const BADGE_STYLE: Record<RowCategory, string> = {
  run: 'bg-primary-soft primary-text',
  live: 'bg-muted text-muted-foreground',
  proxy: 'bg-primary-soft primary-text',
  '302': 'bg-[hsl(var(--success-soft))] success-text',
  audit: 'bg-[hsl(var(--warning-soft))] warning-text',
  cleanup: 'bg-[hsl(var(--destructive-soft))] destructive-text',
}

const STATUS_STYLE: Record<ToneLevel, string> = {
  ok: 'success-text',
  info: 'primary-text',
  warn: 'warning-text',
  err: 'destructive-text',
}

const STATUS_DOT: Record<ToneLevel, string> = {
  ok: 'bg-[hsl(var(--success))]',
  info: 'bg-[hsl(var(--primary))]',
  warn: 'bg-[hsl(var(--warning))]',
  err: 'bg-[hsl(var(--destructive))]',
}

function formatCleanupDue(due: string, dueAtIso?: string): string {
  if (!dueAtIso) return due
  const dt = new Date(dueAtIso)
  if (Number.isNaN(dt.getTime())) return due
  const now = new Date()
  if (dt.getTime() <= now.getTime()) return '已到期'
  const hhmm = `${String(dt.getHours()).padStart(2, '0')}:${String(dt.getMinutes()).padStart(2, '0')}`
  const sameDay = (a: Date, b: Date) =>
    a.getFullYear() === b.getFullYear() && a.getMonth() === b.getMonth() && a.getDate() === b.getDate()
  const mm = String(dt.getMonth() + 1).padStart(2, '0')
  const dd = String(dt.getDate()).padStart(2, '0')
  if (sameDay(dt, now)) return `今天 ${hhmm}`
  const tmr = new Date(now.getTime() + 86400000)
  if (sameDay(dt, tmr)) return `明天 ${hhmm}`
  return `${mm}-${dd} ${hhmm}`
}

function parseClockOffset(base: Date, hhmmss: string): number {
  const m = hhmmss.match(/(\d{1,2}):(\d{2})(?::(\d{2}))?/)
  if (!m) return 0
  const d = new Date(base.getTime())
  d.setHours(Number(m[1]), Number(m[2]), m[3] ? Number(m[3]) : 0, 0)
  return d.getTime()
}

function resolveLogTimestamp(ts?: number, text?: string, fallbackFull?: string): number {
  if (typeof ts === 'number' && Number.isFinite(ts) && ts > 0) return ts
  if (fallbackFull) {
    const p = Date.parse(fallbackFull)
    if (!Number.isNaN(p)) return p
  }
  const s = String(text || '').trim()
  if (!s) return 0
  const now = new Date()
  if (s === '刚刚') return now.getTime()
  if (s.startsWith('今天')) return parseClockOffset(now, s)
  if (s.startsWith('昨天')) {
    const y = new Date(now.getTime() - 86400000)
    return parseClockOffset(y, s)
  }
  if (/^\d{1,2}:\d{2}(?::\d{2})?$/.test(s)) {
    const t = parseClockOffset(now, s)
    return t > now.getTime() + 300000 ? t - 86400000 : t
  }
  const parsed = Date.parse(s)
  return Number.isNaN(parsed) ? 0 : parsed
}

function isCleanupDue(c: { status: string; dueAtIso?: string }): boolean {
  if (c.status !== 'ready') return false
  if (!c.dueAtIso) return true
  const ts = Date.parse(c.dueAtIso)
  return Number.isNaN(ts) || ts <= Date.now()
}

function runTone(status: RunRecord['status']): ToneLevel {
  if (status === 'ok') return 'ok'
  if (status === 'error') return 'err'
  if (status === 'offline' || status === 'queued') return 'warn'
  return 'info'
}

function runLabel(status: RunRecord['status']): string {
  switch (status) {
    case 'ok': return '成功'
    case 'error': return '失败'
    case 'offline': return '离线'
    case 'queued': return '排队'
    case 'cancelled': return '取消'
    default: return '运行'
  }
}

function levelLabel(lvl: ToneLevel): string {
  switch (lvl) {
    case 'ok': return '成功'
    case 'warn': return '提醒'
    case 'err': return '异常'
    default: return '信息'
  }
}

function auditKindLabel(kind: AuditEntry['kind']): string {
  if (kind === 'ai') return 'AI'
  if (kind === 'system') return '系统'
  return '人工'
}

function proxyKindName(kind: MediaWarpLogEntry['kind']): string {
  switch (kind) {
    case '302': return '302 网关'
    case 'image': return '图片缓存'
    case 'subtitle': return '字幕缓存'
    case 'blocked': return '客户端拦截'
    case 'system': return '系统事件'
    default: return '播放反代'
  }
}

export function LogsView() {
  const {
    logTab,
    setLogTab,
    setTasks,
    runs,
    setRuns,
    liveLogs,
    setLiveLogs,
    cleanupQueue,
    setCleanupQueue,
    auditLog,
    setAuditLog,
    refreshBootstrap,
  } = useApp()

  const activeType: LogCategory = (
    ['all', 'runs', 'live', 'proxy', '302', 'audit', 'cleanup'].includes(logTab) ? logTab : 'all'
  ) as LogCategory

  const [levelFilter, setLevelFilter] = useState<'all' | ToneLevel>('all')
  const [search, setSearch] = useState('')
  const [foldEmpty, setFoldEmpty] = useState(true)
  const [expandedKey, setExpandedKey] = useState<string | null>(null)
  const [stoppingRunTasks, setStoppingRunTasks] = useState<Set<string>>(() => new Set())
  const [cleanSel, setCleanSel] = useState<Set<number>>(new Set())
  const [cleanConfirm, setCleanConfirm] = useState(false)
  const [cleaning, setCleaning] = useState(false)
  const [clearing, setClearing] = useState(false)
  const [dismissingIds, setDismissingIds] = useState<Set<number>>(new Set())
  const [undoingId, setUndoingId] = useState<string | null>(null)
  const [undoConfirmItem, setUndoConfirmItem] = useState<AuditEntry | null>(null)
  const [loading, setLoading] = useState(false)
  const [loadError, setLoadError] = useState('')
  const [proxyLogs, setProxyLogs] = useState<MediaWarpLogEntry[]>([])
  const [clearConfirmKind, setClearConfirmKind] = useState<null | 'live' | 'proxy'>(null)
  const reqRef = useRef(0)
  const mwPollReqRef = useRef(0)
  const localLogSeqRef = useRef(0)
  const mountedRef = useRef(true)
  const dismissingRef = useRef<Set<number>>(new Set())
  const stoppingRunTasksRef = useRef<Set<string>>(new Set())
  const undoingRef = useRef(false)
  React.useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
      reqRef.current += 1
      mwPollReqRef.current += 1
    }
  }, [])

  const syncCleanupQueue = React.useCallback((list: CleanupItem[]) => {
    setCleanupQueue(list)
    const selectableIds = new Set(list.filter(c => isCleanupDue(c)).map(c => c.id))
    setCleanSel(prev => new Set([...prev].filter(id => selectableIds.has(id))))
  }, [setCleanupQueue])

  const loadAll = React.useCallback(() => {
    const reqId = ++reqRef.current
    const pReq = ++mwPollReqRef.current
    setLoading(true)
    setLoadError('')
    Promise.allSettled([
      api.listRuns(),
      api.listLogs(),
      api.listMediaWarpLogs({ limit: 500 }),
      api.listAudit(),
      api.listCleanup(),
    ])
      .then(results => {
        if (reqRef.current !== reqId) return
        const [rRes, lRes, pRes, aRes, cRes] = results
        if (rRes.status === 'fulfilled' && Array.isArray(rRes.value)) setRuns(rRes.value)
        if (lRes.status === 'fulfilled' && Array.isArray(lRes.value)) {
          const normalized = lRes.value.map(item => (item.id || item._seq != null ? item : { ...item, _seq: ++localLogSeqRef.current }))
          setLiveLogs(prev => {
            if (!Array.isArray(prev) || prev.length === 0) return normalized.slice(0, 200)
            const seen = new Set<string>()
            const merged = []
            for (const row of [...normalized, ...prev]) {
              const key = row.id != null ? `id:${row.id}` : `${row.fullTime || row.t || ''}|${row.task || ''}|${row.msg || ''}`
              if (seen.has(key)) continue
              seen.add(key)
              merged.push(row)
            }
            merged.sort((a, b) => {
              const idDiff = (b.id ?? 0) - (a.id ?? 0)
              if (idDiff !== 0) return idDiff
              const tsDiff = (b.ts ?? 0) - (a.ts ?? 0)
              if (tsDiff !== 0) return tsDiff
              return (b._seq ?? 0) - (a._seq ?? 0)
            })
            return merged.slice(0, 200)
          })
        }
        if (mwPollReqRef.current === pReq && pRes.status === 'fulfilled' && Array.isArray(pRes.value)) setProxyLogs(pRes.value)
        if (aRes.status === 'fulfilled' && Array.isArray(aRes.value)) setAuditLog(aRes.value)
        if (cRes.status === 'fulfilled' && Array.isArray(cRes.value)) syncCleanupQueue(cRes.value)
        if (results.every(x => x.status === 'rejected')) {
          const first = results[0] as PromiseRejectedResult
          setLoadError(first.reason?.message || '加载失败，请重试')
        } else {
          const failedCount = results.filter(x => x.status === 'rejected').length
          if (failedCount > 0) {
            setLoadError(`有 ${failedCount} 类日志加载失败，已展示可用内容`)
          }
        }
      })
      .finally(() => {
        if (reqRef.current === reqId) setLoading(false)
      })
  }, [setRuns, setLiveLogs, setAuditLog, syncCleanupQueue])

  React.useEffect(() => {
    loadAll()
  }, [loadAll])

  // Keep proxy / 302 logs fresh in all, proxy, and 302 views without overlapping slow requests.
  React.useEffect(() => {
    if (activeType !== 'all' && activeType !== 'proxy' && activeType !== '302') return
    const intervalMs = activeType === 'all' ? 5000 : 3000
    let alive = true
    let timer: number | null = null
    const scheduleNext = () => {
      if (!alive) return
      timer = window.setTimeout(() => {
        const pReq = ++mwPollReqRef.current
        void api.listMediaWarpLogs({ limit: 500 })
          .then(list => {
            if (!alive || mwPollReqRef.current !== pReq) return
            if (Array.isArray(list)) setProxyLogs(list)
          })
          .catch(() => {})
          .finally(scheduleNext)
      }, intervalMs)
    }
    scheduleNext()
    return () => {
      alive = false
      if (timer != null) window.clearTimeout(timer)
    }
  }, [activeType])

  const readyItems = useMemo(() => cleanupQueue.filter(c => isCleanupDue(c)), [cleanupQueue])
  const readyClean = readyItems.length
  const allReadySelected = readyClean > 0 && readyItems.every(c => cleanSel.has(c.id))
  const undoBusy = undoingId !== null

  const allRows = useMemo<UnifiedLogRow[]>(() => {
    const out: UnifiedLogRow[] = []

    for (const r of runs) {
      const tone = runTone(r.status)
      const statusText = runLabel(r.status)
      const details: UnifiedLogRow['details'] = [
        { label: '任务', value: r.taskName },
        { label: '状态', value: `${statusText} · 成功 ${r.ok} / 跳过 ${r.skip} / 失败 ${r.fail}` },
        { label: '耗时', value: r.duration || '-' },
        { label: '流量', value: r.bytes || '0 B' },
      ]
      if (r.detail) details.push({ label: '说明', value: r.detail })
      out.push({
        key: `run-${r.id}`,
        ts: resolveLogTimestamp(r.ts, r.start),
        time: r.start,
        category: 'run',
        badge: '运行',
        tone,
        statusText,
        source: r.taskName,
        summary: r.empty ? '无变更' : (r.detail || `${r.bytes || '0 B'}`),
        duration: r.duration && r.duration !== '进行中' ? r.duration : undefined,
        isEmptyRun: r.empty,
        searchText: `${r.taskName} ${r.status} ${statusText} ${r.detail} ${r.bytes}`.toLowerCase(),
        details,
        run: r,
      })
    }

    for (const l of liveLogs as LiveLogLine[]) {
      const tone: ToneLevel = l.lvl === 'ok' || l.lvl === 'warn' || l.lvl === 'err' ? l.lvl : 'info'
      const details: UnifiedLogRow['details'] = [
        { label: '来源', value: l.task || '系统' },
        { label: '级别', value: levelLabel(tone) },
        { label: '时间', value: l.fullTime || l.t, mono: true },
        { label: '内容', value: l.msg, mono: true },
      ]
      out.push({
        key: l.id ? `live-${l.id}` : `live-seq-${l._seq ?? `${l.t}-${l.task}-${l.msg.slice(0, 16)}`}`,
        ts: resolveLogTimestamp(l.ts, l.t, l.fullTime),
        time: l.t,
        category: 'live',
        badge: '实时',
        tone,
        statusText: levelLabel(tone),
        source: l.task || '系统',
        summary: l.msg,
        searchText: `${l.task} ${l.lvl} ${l.msg}`.toLowerCase(),
        details,
      })
    }

    for (const p of proxyLogs) {
      const is302 = p.kind === '302' || String(p.cache || '').toUpperCase() === '302'
      const category: RowCategory = is302 ? '302' : 'proxy'
      const tone: ToneLevel = p.level === 'ok' || p.level === 'warn' || p.level === 'err' ? p.level : 'info'
      const statusText = p.status > 0 ? String(p.status) : levelLabel(tone)
      const summary = `${p.method} ${p.path}`
      const details: UnifiedLogRow['details'] = [
        { label: '类别', value: proxyKindName(p.kind) },
        { label: '实例', value: p.instance || '-' },
        { label: '请求', value: `${p.method} ${p.path}`, mono: true },
        { label: '状态', value: p.status > 0 ? `${p.status}` : levelLabel(tone) },
      ]
      if (p.cache) details.push({ label: '缓存', value: p.cache })
      if (p.durationMs > 0) details.push({ label: '耗时', value: `${p.durationMs} ms` })
      if (p.client) details.push({ label: '客户端', value: p.client })
      if (p.detail) details.push({ label: '说明', value: p.detail })

      out.push({
        key: `proxy-${p.id}`,
        ts: resolveLogTimestamp(p.ts, p.time),
        time: p.time,
        category,
        badge: is302 ? '302' : '反代',
        tone,
        statusText,
        source: p.instance || (is302 ? 'STRM 代理' : '播放反代'),
        summary: p.detail ? `${summary} · ${p.detail}` : summary,
        cache: p.cache || undefined,
        duration: p.durationMs > 0 ? `${p.durationMs}ms` : undefined,
        searchText: `${p.kind} ${p.instance} ${p.method} ${p.path} ${p.client || ''} ${p.status} ${p.cache || ''} ${p.detail || ''}`.toLowerCase(),
        details,
      })
    }

    for (const au of auditLog) {
      const details: UnifiedLogRow['details'] = [
        { label: '操作者', value: `${au.actor}（${auditKindLabel(au.kind)}）` },
        { label: '范围', value: au.scope },
        { label: '时间', value: au.time },
        { label: '操作', value: au.action },
      ]
      out.push({
        key: `audit-${au.id}`,
        ts: resolveLogTimestamp(au.ts, au.time),
        time: au.time,
        category: 'audit',
        badge: '操作',
        tone: au.undone ? 'warn' : 'info',
        statusText: au.undone ? '已撤销' : auditKindLabel(au.kind),
        source: au.actor,
        summary: `${au.action} · ${au.scope}`,
        searchText: `${au.actor} ${au.kind} ${au.action} ${au.scope}`.toLowerCase(),
        details,
        audit: au,
      })
    }

    for (const c of cleanupQueue) {
      const due = isCleanupDue(c)
      const tone: ToneLevel = c.status === 'verifying' ? 'info'
        : c.status === 'deleting' ? 'warn'
          : c.status === 'blocked' ? 'warn'
            : due ? 'ok' : 'info'
      const statusText = c.status === 'verifying' ? '核验中'
        : c.status === 'deleting' ? '删除中'
          : c.status === 'blocked' ? '已拦截'
            : due ? '可清理' : '待到期'
      const dueText = formatCleanupDue(c.due, c.dueAtIso)
      const details: UnifiedLogRow['details'] = [
        { label: '文件', value: c.file, mono: true },
        { label: '任务', value: c.task },
        { label: '体积', value: c.size },
        { label: '到期', value: dueText },
        { label: '说明', value: c.reason },
      ]
      out.push({
        key: `clean-${c.id}`,
        ts: resolveLogTimestamp(undefined, c.dueAtIso || c.due),
        time: dueText,
        category: 'cleanup',
        badge: '清理',
        tone,
        statusText,
        source: c.task,
        summary: c.file,
        searchText: `${c.file} ${c.task} ${c.reason} ${statusText}`.toLowerCase(),
        details,
        cleanup: c,
        cleanupDue: due,
      })
    }

    return out.sort((a, b) => b.ts - a.ts)
  }, [runs, liveLogs, proxyLogs, auditLog, cleanupQueue])

  const deferredSearch = React.useDeferredValue(search)
  const { visibleRows, totalMatchedCount } = useMemo(() => {
    const q = deferredSearch.trim().toLowerCase()
    const matched = allRows.filter(row => {
      if (activeType === 'all') {
        if (row.category === 'cleanup') return false
        if (foldEmpty && row.isEmptyRun) return false
      } else if (activeType === 'runs') {
        if (row.category !== 'run') return false
        if (foldEmpty && row.isEmptyRun) return false
      } else if (activeType === 'live') {
        if (row.category !== 'live') return false
      } else if (activeType === 'proxy') {
        if (row.category !== 'proxy' && row.category !== '302') return false
      } else if (activeType === '302') {
        if (row.category !== '302') return false
      } else if (activeType === 'audit') {
        if (row.category !== 'audit') return false
      } else if (activeType === 'cleanup') {
        if (row.category !== 'cleanup') return false
      }

      if (levelFilter !== 'all' && row.tone !== levelFilter) return false
      if (q && !row.searchText.includes(q)) return false
      return true
    })
    if (activeType === 'cleanup') {
      matched.sort((a, b) => {
        if (Boolean(a.cleanupDue) !== Boolean(b.cleanupDue)) return a.cleanupDue ? -1 : 1
        return a.ts - b.ts
      })
    }
    return {
      visibleRows: matched.slice(0, 400),
      totalMatchedCount: matched.length,
    }
  }, [allRows, activeType, levelFilter, foldEmpty, deferredSearch])

  const stopRunTask = async (taskId: string) => {
    if (stoppingRunTasksRef.current.has(taskId)) return
    stoppingRunTasksRef.current.add(taskId)
    setStoppingRunTasks(prev => new Set(prev).add(taskId))
    try {
      const res = await api.stopPipeline(taskId)
      const [freshRes, bootRes] = await Promise.allSettled([api.listRuns(), api.bootstrap()])
      if (!mountedRef.current) return
      const fresh = freshRes.status === 'fulfilled' ? freshRes.value : null
      const boot = bootRes.status === 'fulfilled' ? bootRes.value : null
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
    } catch (e: any) {
      if (mountedRef.current) toast.error(e.message)
    } finally {
      stoppingRunTasksRef.current.delete(taskId)
      if (mountedRef.current) {
        setStoppingRunTasks(prev => {
          const next = new Set(prev)
          next.delete(taskId)
          return next
        })
      }
    }
  }

  const canHideEmpty = activeType === 'all' || activeType === 'runs'
  const canClear = activeType === 'live' || activeType === 'proxy' || activeType === '302'

  return (
    <div className="space-y-4">
      <div className="flex items-center justify-between gap-4">
        <h1 className="text-[20px] font-semibold tracking-[-0.015em] text-foreground">日志</h1>
        <KButton variant="ghost" size="icon" disabled={loading} title="刷新" aria-label="刷新" onClick={loadAll} className="shrink-0">
          <IconRefresh className={cn('h-4 w-4', loading && 'animate-spin')} />
        </KButton>
      </div>

      {/* Fixed toolbar geometry: identical slots across every log category (0px shift) */}
      <div className="flex flex-col gap-2 md:flex-row md:items-center md:justify-between">
        <div className="grid grid-cols-2 gap-2 md:flex md:min-w-0 md:flex-1 md:items-center">
          <div className="w-full md:w-32 md:shrink-0">
            <KSelect
              aria-label="日志类型"
              value={activeType}
              onValueChange={v => {
                setLogTab(v)
                setExpandedKey(null)
              }}
              options={[
                { value: 'all', label: '全部日志' },
                { value: 'runs', label: '任务运行' },
                { value: 'live', label: '系统实时' },
                { value: 'proxy', label: '播放反代' },
                { value: '302', label: '302 直链' },
                { value: 'audit', label: '操作记录' },
                { value: 'cleanup', label: readyClean > 0 ? `待清理 (${readyClean})` : '待清理' },
              ]}
            />
          </div>
          <div className="w-full md:w-28 md:shrink-0">
            <KSelect
              aria-label="状态筛选"
              value={levelFilter}
              onValueChange={v => setLevelFilter(v as 'all' | ToneLevel)}
              options={[
                { value: 'all', label: '全部状态' },
                { value: 'ok', label: '成功' },
                { value: 'info', label: '信息' },
                { value: 'warn', label: '提醒' },
                { value: 'err', label: '异常' },
              ]}
            />
          </div>
          <div className="relative col-span-2 w-full md:min-w-[160px] md:max-w-[260px] md:flex-1">
            <IconSearch className="pointer-events-none absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-muted-foreground/70" />
            <KInput
              aria-label="搜索日志"
              value={search}
              onChange={e => setSearch(e.target.value)}
              placeholder="搜索关键词..."
              className="pl-9 pr-8"
            />
            {search && (
              <button
                type="button"
                onClick={() => setSearch('')}
                className="absolute right-2.5 top-1/2 -translate-y-1/2 text-muted-foreground hover:text-foreground"
                aria-label="清空搜索"
              >
                <IconClose className="h-3.5 w-3.5" />
              </button>
            )}
          </div>
        </div>

        <div className="flex h-9 shrink-0 items-center justify-end gap-2">
          <label
            aria-disabled={!canHideEmpty}
            className={cn(
              'flex h-9 items-center gap-2 rounded-[10px] border border-border/90 bg-card px-3 text-[13px] shadow-[0_1px_1.5px_rgba(15,23,42,0.03)] transition-opacity',
              canHideEmpty ? 'cursor-pointer' : 'pointer-events-none opacity-40',
            )}
          >
            <KCheckbox
              checked={foldEmpty}
              disabled={!canHideEmpty}
              aria-label="隐藏无变更记录"
              onCheckedChange={setFoldEmpty}
            />
            <span className="whitespace-nowrap">隐藏无变更</span>
          </label>
          <KButton
            variant="ghost"
            size="sm"
            disabled={!canClear}
            onClick={() => setClearConfirmKind(activeType === 'live' ? 'live' : 'proxy')}
            className={cn('h-9 whitespace-nowrap px-3', !canClear && 'opacity-40')}
          >
            清空
          </KButton>
        </div>
      </div>

      {loadError && (
        <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-[hsl(var(--destructive)/0.35)] bg-[hsl(var(--destructive-soft))] px-4 py-2.5 text-[12.5px] destructive-text">
          <span className="min-w-0 break-words">加载失败：{loadError}</span>
          <KButton variant="outline" size="sm" onClick={loadAll}>重新加载</KButton>
        </div>
      )}

      {/* Single unified list container across every category */}
      <div className="soft-card flex flex-col overflow-hidden">
        {activeType === 'cleanup' && cleanupQueue.length > 0 && (
          <div className="flex shrink-0 flex-wrap items-center justify-between gap-2 border-b border-border/75 bg-subtle/40 px-4 py-2.5">
            <label className="flex cursor-pointer items-center gap-2 text-[12.5px] text-foreground">
              <KCheckbox
                checked={allReadySelected}
                disabled={readyClean === 0}
                onCheckedChange={() => {
                  if (allReadySelected) setCleanSel(new Set())
                  else setCleanSel(new Set(readyItems.map(c => c.id)))
                }}
              />
              <span>全选可清理项 ({readyClean})</span>
            </label>
            <KButton variant="primary" size="sm" disabled={cleanSel.size === 0 || dismissingIds.size > 0} onClick={() => setCleanConfirm(true)}>
              校验并清理 ({cleanSel.size})
            </KButton>
          </div>
        )}

        {visibleRows.length === 0 ? (
          <div className="flex flex-col items-center gap-2 py-14 text-center text-[13px] text-muted-foreground">
            <span>暂无匹配的记录</span>
            {canHideEmpty && foldEmpty && runs.some(r => r.empty) && (
              <KButton variant="outline" size="sm" onClick={() => setFoldEmpty(false)}>
                显示无变更记录
              </KButton>
            )}
          </div>
        ) : (
          <div className="max-h-[calc(100vh-260px)] min-h-[280px] overflow-y-auto overscroll-contain divide-y divide-border/75 [scrollbar-gutter:stable] md:max-h-[calc(100vh-215px)]">
            {visibleRows.map(row => {
              const isExpanded = expandedKey === row.key
              return (
                <div key={row.key}>
                  <div className="flex items-center gap-2 px-4 py-2.5 transition-colors hover:bg-subtle">
                    {row.category === 'cleanup' && row.cleanup && (
                      <div className="shrink-0 pl-0.5 pr-1">
                        <KCheckbox
                          checked={cleanSel.has(row.cleanup.id)}
                          disabled={!row.cleanupDue}
                          aria-label={`选择 ${row.cleanup.file}`}
                          onCheckedChange={() =>
                            setCleanSel(prev => {
                              const n = new Set(prev)
                              if (n.has(row.cleanup!.id)) n.delete(row.cleanup!.id)
                              else n.add(row.cleanup!.id)
                              return n
                            })
                          }
                        />
                      </div>
                    )}
                    <button
                      type="button"
                      aria-expanded={isExpanded}
                      onClick={() => setExpandedKey(prev => (prev === row.key ? null : row.key))}
                      className="flex min-w-0 flex-1 flex-col gap-1 text-left sm:flex-row sm:items-center sm:justify-between sm:gap-3"
                    >
                      <div className="flex w-full min-w-0 items-center justify-between gap-2 sm:flex-1 sm:justify-start sm:gap-2.5">
                        <div className="flex min-w-0 items-center gap-2 sm:gap-2.5">
                          <span className={cn('inline-flex w-11 shrink-0 items-center justify-center rounded-md px-1.5 py-0.5 text-[10.5px] font-medium', BADGE_STYLE[row.category])}>
                            {row.badge}
                          </span>
                          <span className={cn('inline-flex w-16 shrink-0 items-center gap-1.5 text-[12px] font-medium num', STATUS_STYLE[row.tone])}>
                            <span className={cn('h-1.5 w-1.5 shrink-0 rounded-full', STATUS_DOT[row.tone])} />
                            <span className="truncate">{row.statusText}</span>
                          </span>
                          <span className="hidden max-w-[120px] shrink-0 truncate text-[12px] text-muted-foreground sm:inline" title={row.source}>
                            {row.source}
                          </span>
                        </div>
                        <span
                          className={cn(
                            'hidden min-w-0 flex-1 truncate text-[13px] sm:inline',
                            row.category === 'live' || row.category === 'proxy' || row.category === '302' || row.category === 'cleanup'
                              ? 'font-mono text-[12px]'
                              : 'font-medium',
                            row.audit?.undone ? 'text-muted-foreground line-through' : 'text-foreground',
                          )}
                        >
                          {row.summary}
                        </span>
                        <div className="flex shrink-0 items-center gap-2 text-[12px] text-muted-foreground num sm:hidden">
                          <span className="max-w-[96px] truncate text-right">{row.time}</span>
                          <IconChevronDown className={cn('h-3.5 w-3.5 shrink-0 text-muted-foreground/70 transition-transform duration-150', isExpanded && 'rotate-180')} />
                        </div>
                      </div>

                      <span
                        className={cn(
                          'w-full truncate text-[12.5px] sm:hidden',
                          row.category === 'live' || row.category === 'proxy' || row.category === '302' || row.category === 'cleanup'
                            ? 'font-mono text-[11.5px]'
                            : 'font-medium',
                          row.audit?.undone ? 'text-muted-foreground line-through' : 'text-foreground',
                        )}
                      >
                        {row.summary}
                      </span>

                      <div className="hidden shrink-0 items-center gap-2.5 text-[12px] text-muted-foreground num sm:flex">
                        {row.cache && (
                          <span className="hidden rounded bg-primary-soft/75 px-1.5 py-0.5 text-[10.5px] font-medium primary-text md:inline">
                            {row.cache}
                          </span>
                        )}
                        {row.duration && (
                          <span className="min-w-[46px] text-right">{row.duration}</span>
                        )}
                        <span className="w-[96px] shrink-0 truncate text-right">{row.time}</span>
                        <IconChevronDown className={cn('h-3.5 w-3.5 shrink-0 text-muted-foreground/70 transition-transform duration-150', isExpanded && 'rotate-180')} />
                      </div>
                    </button>
                  </div>

                  {isExpanded && (
                    <div className="border-t border-border/60 bg-subtle/45 px-5 py-3.5 text-[12.5px]">
                      <div className="grid grid-cols-1 gap-y-2 sm:grid-cols-[80px_minmax(0,1fr)] sm:gap-x-4">
                        {row.details.map(d => (
                          <React.Fragment key={d.label}>
                            <span className="text-muted-foreground">{d.label}</span>
                            <span className={cn('min-w-0 break-all text-foreground', d.mono && 'font-mono text-[12px]')}>
                              {d.value}
                            </span>
                          </React.Fragment>
                        ))}
                      </div>

                      {(row.run && (row.run.status === 'running' || row.run.status === 'queued')) && (
                        <div className="mt-3 flex justify-end">
                          <KButton
                            variant="dangerSoft"
                            size="sm"
                            disabled={stoppingRunTasks.has(row.run.taskId)}
                            onClick={() => void stopRunTask(row.run!.taskId)}
                          >
                            {stoppingRunTasks.has(row.run.taskId) ? '终止中...' : '终止任务并清空排队'}
                          </KButton>
                        </div>
                      )}

                      {row.audit && row.audit.reversible && !row.audit.undone && (
                        <div className="mt-3 flex justify-end">
                          <KButton variant="outline" size="sm" disabled={undoBusy} onClick={() => setUndoConfirmItem(row.audit!)}>
                            <IconUndo className="h-3.5 w-3.5" /> {undoingId === row.audit.id ? '撤销中...' : '撤销'}
                          </KButton>
                        </div>
                      )}

                      {row.cleanup && row.cleanup.status !== 'deleting' && (
                        <div className="mt-3 flex justify-end">
                          <KButton
                            variant="ghost"
                            size="sm"
                            disabled={dismissingIds.has(row.cleanup.id)}
                            onClick={async () => {
                              const cid = row.cleanup!.id
                              if (dismissingRef.current.has(cid)) return
                              dismissingRef.current.add(cid)
                              setDismissingIds(prev => new Set(prev).add(cid))
                              try {
                                await api.dismissCleanup(cid)
                                if (!mountedRef.current) return
                                setCleanupQueue(p => p.filter(x => x.id !== cid))
                                setCleanSel(p => { const n = new Set(p); n.delete(cid); return n })
                                setExpandedKey(prev => (prev === row.key ? null : prev))
                                toast(row.cleanup?.status === 'verifying' ? '已请求取消核验并忽略该项' : '已忽略该待清理项')
                              } catch (e: any) {
                                if (mountedRef.current) toast.error(e.message)
                              } finally {
                                dismissingRef.current.delete(cid)
                                if (mountedRef.current) {
                                  setDismissingIds(prev => { const n = new Set(prev); n.delete(cid); return n })
                                }
                              }
                            }}
                          >
                            {dismissingIds.has(row.cleanup.id) ? '处理中...' : row.cleanup.status === 'verifying' ? '取消并忽略' : '忽略'}
                          </KButton>
                        </div>
                      )}
                    </div>
                  )}
                </div>
              )
            })}
            {totalMatchedCount > 400 && (
              <div className="px-4 py-2.5 text-center text-[12px] text-muted-foreground">
                当前仅展示最近 400 条记录（共 {totalMatchedCount} 条），可使用筛选或搜索缩小范围
              </div>
            )}
          </div>
        )}
      </div>

      <ConfirmModal
        open={undoConfirmItem != null}
        title="撤销此操作"
        desc={undoConfirmItem ? `确定撤销「${undoConfirmItem.action}」吗？该操作将尝试回滚对应变更。` : ''}
        confirmText="确认撤销"
        danger
        onCancel={() => { if (!undoBusy) setUndoConfirmItem(null) }}
        onConfirm={async () => {
          const au = undoConfirmItem
          if (!au || undoBusy || undoingRef.current) return
          undoingRef.current = true
          setUndoingId(au.id)
          try {
            await api.undoAudit(au.id)
            const ok = await refreshBootstrap()
            if (!mountedRef.current) return
            if (ok) {
              toast.success(`已撤销：${au.action}`)
            } else {
              setAuditLog(prev => prev.map(x => (x.id === au.id ? { ...x, undone: true } : x)))
              toast.warning('已撤销，但刷新状态失败，请手动刷新')
            }
            setUndoConfirmItem(null)
          } catch (e: any) {
            if (mountedRef.current) toast.error(`撤销失败：${e.message}`)
          } finally {
            undoingRef.current = false
            if (mountedRef.current) setUndoingId(prev => (prev === au.id ? null : prev))
          }
        }}
      />

      <ConfirmModal
        open={clearConfirmKind != null}
        title={clearConfirmKind === 'live' ? '清空系统实时日志' : '清空反代与 302 日志'}
        desc={clearConfirmKind === 'live' ? '将清空全部系统实时日志（运行记录与操作记录不受影响）。' : '将清空全部已保存的反代与 302 直链日志（不影响统计计数）。'}
        confirmText={clearing ? '清空中...' : '确认清空'}
        danger
        onCancel={() => { if (!clearing) setClearConfirmKind(null) }}
        onConfirm={async () => {
          if (clearing) return
          setClearing(true)
          try {
            if (clearConfirmKind === 'live') {
              await api.clearLogs()
              if (mountedRef.current) setLiveLogs([])
              toast.success('已清空系统实时日志')
            } else {
              await api.clearMediaWarpLogs()
              mwPollReqRef.current += 1
              if (mountedRef.current) setProxyLogs([])
              toast.success('已清空反代与 302 日志')
            }
            if (mountedRef.current) {
              setExpandedKey(null)
              setClearConfirmKind(null)
            }
          } catch (e: any) {
            toast.error(`清空失败：${e.message}`)
          } finally {
            if (mountedRef.current) setClearing(false)
          }
        }}
      />

      <ConfirmModal
        open={cleanConfirm}
        title="复核并清理源文件"
        desc={`将对选中的 ${cleanSel.size} 个本地源文件再次执行内容与远端存在性核验，通过后安全删除。`}
        confirmText={cleaning ? '清理中...' : '复核并清理'}
        danger
        onCancel={() => { if (!cleaning) setCleanConfirm(false) }}
        onConfirm={async () => {
          if (cleaning) return
          const ids = [...cleanSel].filter(id => !dismissingIds.has(id))
          if (ids.length === 0) {
            setCleanConfirm(false)
            return
          }
          setCleaning(true)
          try {
            const res = await api.executeCleanup(ids)
            const fresh = await api.listCleanup().catch(() => null)
            if (mountedRef.current) {
              if (Array.isArray(fresh)) {
                syncCleanupQueue(fresh)
              } else if ((res.blocked ?? 0) === 0) {
                const doneSet = new Set(ids)
                setCleanupQueue(p => p.filter(x => !doneSet.has(x.id)))
                setCleanSel(new Set())
              } else {
                setCleanSel(new Set())
                toast.info('队列刷新失败，请手动刷新查看')
              }
              void api.listAudit().then(a => { if (mountedRef.current && Array.isArray(a)) setAuditLog(a) }).catch(() => {})
              setCleanConfirm(false)
            }
            if (res.blocked > 0) {
              toast.warning(`已清理 ${res.deleted ?? 0} 个文件，拦截 ${res.blocked} 个`)
            } else {
              toast.success(`已清理 ${res.deleted ?? 0} 个文件`)
            }
          } catch (e: any) {
            toast.error(`清理失败：${e.message}`)
          } finally {
            if (mountedRef.current) setCleaning(false)
          }
        }}
      />
    </div>
  )
}
