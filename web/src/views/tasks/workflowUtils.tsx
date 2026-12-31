import {
  IconCleanup,
  IconComplete,
  IconCover,
  IconDisc,
  IconFileSync,
  IconFilenameFix,
  IconFilter,
  IconPlus,
  IconRateLimit,
  IconRefresh,
  IconRewrite,
  IconScrape,
  IconSidecar,
  IconStrm,
  IconStrmRename,
  IconTranslate,
} from '@/components/icons/AppIcons'
import type {
  ScheduleMode,
  TaskItem,
  TaskModuleType,
  WorkflowEndpoint,
  WorkflowNode,
} from '@/data/store'

export type Selection =
  | { kind: 'trigger' }
  | { kind: 'node'; nodeId: string }
  | { kind: 'mod'; nodeId: string; modId: string }

export const INTERVAL_CRON: Record<string, string> = {
  '每 15 分钟': '*/15 * * * *',
  '每 30 分钟': '*/30 * * * *',
  '每 2 小时': '0 */2 * * *',
  '每 6 小时': '0 */6 * * *',
}

export function isPlainObject(v: unknown): v is Record<string, any> {
  return Boolean(v) && typeof v === 'object' && !Array.isArray(v)
}

export function normalizeStringList(v: unknown): string[] {
  if (!Array.isArray(v)) return []
  return v.map(x => String(x).trim()).filter(Boolean)
}

export function parseStandardCron(expr: string): { ok: boolean; day: string; time: string } {
  const m = (expr || '').trim().match(/^(\d{1,2})\s+(\d{1,2})\s+\*\s+\*\s+(\*|1|5)$/)
  if (!m) return { ok: false, day: '每天', time: '03:17' }
  const mm = Number(m[1])
  const hh = Number(m[2])
  if (mm < 0 || mm > 59 || hh < 0 || hh > 23) return { ok: false, day: '每天', time: '03:17' }
  const day = m[3] === '1' ? '每周一' : m[3] === '5' ? '每周五' : '每天'
  return { ok: true, day, time: `${String(hh).padStart(2, '0')}:${String(mm).padStart(2, '0')}` }
}

export function buildCronFromSimple(day: string, time: string): { ok: boolean; normTime: string; cronExpr: string; scheduleText: string } {
  const m = time.trim().match(/^(\d{1,2}):(\d{2})$/)
  if (!m) return { ok: false, normTime: time, cronExpr: '', scheduleText: '' }
  const hh = Number(m[1])
  const mm = Number(m[2])
  if (!Number.isFinite(hh) || !Number.isFinite(mm) || hh < 0 || hh > 23 || mm < 0 || mm > 59) {
    return { ok: false, normTime: time, cronExpr: '', scheduleText: '' }
  }
  const normTime = `${String(hh).padStart(2, '0')}:${String(mm).padStart(2, '0')}`
  const dow = day === '每周一' ? '1' : day === '每周五' ? '5' : '*'
  return { ok: true, normTime, cronExpr: `${mm} ${hh} * * ${dow}`, scheduleText: `${day} ${normTime}` }
}

export function deriveScheduleText(mode: ScheduleMode, cronExpr: string): string {
  if (mode === 'watch') return '实时监听'
  if (mode === 'webhook') return 'Webhook'
  const expr = (cronExpr || '').trim()
  if (mode === 'interval') {
    const matched = Object.entries(INTERVAL_CRON).find(([, c]) => c === expr)
    return matched ? matched[0] : (expr ? `Cron: ${expr}` : '每 30 分钟')
  }
  const parsed = parseStandardCron(expr)
  if (parsed.ok) return `${parsed.day} ${parsed.time}`
  return expr ? `Cron: ${expr}` : '定时计划'
}

export function isValidCron5(expr: string): boolean {
  const parts = (expr || '').trim().split(/\s+/)
  if (parts.length !== 5) return false
  const ranges: Array<[number, number]> = [[0, 59], [0, 23], [1, 31], [1, 12], [0, 7]]
  return parts.every((field, idx) => {
    const [min, max] = ranges[idx]
    return field.split(',').every(seg => {
      if (!seg) return false
      const [rangePart, stepPart] = seg.split('/')
      if (seg.split('/').length > 2) return false
      if (stepPart !== undefined && (!/^\d+$/.test(stepPart) || Number(stepPart) <= 0)) return false
      if (rangePart === '*') return true
      if (rangePart.includes('-')) {
        const bounds = rangePart.split('-')
        if (bounds.length !== 2 || !/^\d+$/.test(bounds[0]) || !/^\d+$/.test(bounds[1])) return false
        const lo = Number(bounds[0])
        const hi = Number(bounds[1])
        return lo >= min && hi <= max && lo <= hi
      }
      if (!/^\d+$/.test(rangePart)) return false
      const n = Number(rangePart)
      return n >= min && n <= max
    })
  })
}

export function hasUpstreamOutput(nodes: WorkflowNode[], idx: number): boolean {
  for (let i = idx - 1; i >= 0; i--) {
    const n = nodes[i]
    if (n.enabled && n.type !== 'media_refresh') return true
  }
  return false
}

export function resolveEffectiveOutput(nodes: WorkflowNode[], idx: number): WorkflowEndpoint | null {
  for (let i = idx; i >= 0; i--) {
    const n = nodes[i]
    if (!n.enabled || n.type === 'media_refresh') continue
    if (n.output?.mode === 'explicit' && n.output.storageId && (n.output.path || '').trim()) {
      return { mode: 'explicit', storageId: n.output.storageId, path: n.output.path }
    }
    if (n.type === 'metadata_complete' || n.type === 'metadata_zh') {
      if (n.input?.mode === 'explicit' && n.input.storageId && (n.input.path || '').trim()) {
        return { mode: 'explicit', storageId: n.input.storageId, path: n.input.path }
      }
      continue
    }
    if (n.output?.mode === 'prev') continue
    if (n.input?.mode === 'explicit' && n.input.storageId && (n.input.path || '').trim()) {
      return { mode: 'explicit', storageId: n.input.storageId, path: n.input.path }
    }
  }
  return null
}

export function resolveNodeSourceStorageId(nodes: WorkflowNode[], nodeId: string): string {
  const idx = nodes.findIndex(n => n.id === nodeId)
  if (idx < 0) return ''
  const cur = nodes[idx]
  if (cur.input?.mode === 'explicit' && cur.input.storageId) return cur.input.storageId
  for (let i = idx - 1; i >= 0; i--) {
    const prev = nodes[i]
    if (!prev.enabled) continue
    if (prev.output?.mode === 'explicit' && prev.output.storageId) return prev.output.storageId
    if (prev.input?.mode === 'explicit' && prev.input.storageId) return prev.input.storageId
  }
  return ''
}

export function makeNodeId(type: string) {
  return `n_${type}_${Date.now().toString(36)}_${Math.random().toString(36).slice(2, 5)}`
}

export function makeModId(type: string) {
  return `m_${type}_${Date.now().toString(36)}_${Math.random().toString(36).slice(2, 5)}`
}

export function NodeIcon({ type, className }: { type: TaskModuleType; className?: string }) {
  switch (type) {
    case 'file_sync': return <IconFileSync className={className} />
    case 'strm_gen': return <IconStrm className={className} />
    case 'sidecar_sync': return <IconSidecar className={className} />
    case 'metadata_scrape': return <IconScrape className={className} />
    case 'metadata_complete': return <IconComplete className={className} />
    case 'metadata_zh': return <IconTranslate className={className} />
    case 'cover_extract': return <IconCover className={className} />
    case 'strm_rename': return <IconStrmRename className={className} />
    case 'strm_rewrite': return <IconRewrite className={className} />
    case 'iso_compat': return <IconDisc className={className} />
    case 'filename_fix': return <IconFilenameFix className={className} />
    case 'keyword_filter': return <IconFilter className={className} />
    case 'rate_limit': return <IconRateLimit className={className} />
    case 'media_refresh': return <IconRefresh className={className} />
    case 'source_cleanup': return <IconCleanup className={className} />
    default: return <IconPlus className={className} />
  }
}

export function resolveWorkflowEndpoints(t: TaskItem): { srcStorage: string; srcPath: string; dstStorage: string; dstPath: string } {
  const nodes = (t.workflow?.nodes || []).filter(n => n.enabled !== false)
  if (nodes.length === 0) {
    return { srcStorage: t.srcStorage, srcPath: t.srcPath, dstStorage: t.dstStorage, dstPath: t.dstPath }
  }
  const firstIO = nodes.find(n => n.input?.mode === 'explicit' && Boolean(n.input.storageId))
  const lastOut = [...nodes].reverse().find(n => n.output?.mode === 'explicit' && Boolean(n.output.storageId))
  const srcStorage = firstIO?.input?.storageId || t.srcStorage
  const srcPath = firstIO?.input?.path ?? t.srcPath
  const dstStorage = lastOut?.output?.storageId || firstIO?.input?.storageId || t.dstStorage
  const dstPath = lastOut?.output?.path ?? firstIO?.input?.path ?? t.dstPath
  return { srcStorage, srcPath, dstStorage, dstPath }
}
