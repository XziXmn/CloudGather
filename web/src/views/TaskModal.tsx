import React, { useEffect, useState } from 'react'
import * as DialogPrimitive from '@radix-ui/react-dialog'
import {
  IconArrowDown,
  IconArrowLeft,
  IconArrowRight,
  IconArrowUp,
  IconBraces,
  IconChevronDown,
  IconCleanup,
  IconClose,
  IconComplete,
  IconCopy,
  IconCover,
  IconDice,
  IconDisc,
  IconFileSync,
  IconFilenameFix,
  IconFiles,
  IconFilter,
  IconInfo,
  IconPlus,
  IconRateLimit,
  IconRefresh,
  IconRewrite,
  IconScrape,
  IconSidecar,
  IconStrm,
  IconStrmRename,
  IconTranslate,
  IconTrash,
  IconTrigger,
} from '@/components/icons/AppIcons'
import { toast } from 'sonner'
import {
  ACTION_NODE_TYPES,
  MODIFIERS_BY_NODE,
  MODULE_CATALOG,
  STRM_MODE_INFO,
  STRM_RENAME_PRESETS,
  makeDefaultTask,
  mergeRuntimeTaskStats,
  normalizePipeline,
  normalizeWorkflowFromTask,
  previewStrmRename,
  projectTaskFromWorkflow,
  useApp,
  type ModuleDef,
  type ScheduleMode,
  type TaskItem,
  type TaskModuleType,
  type WorkflowEndpoint,
  type WorkflowModifier,
  type WorkflowNode,
  type WorkflowSpec,
} from '@/data/store'
import { api } from '@/lib/api'
import {
  ConfirmModal,
  KButton,
  KCheckbox,
  KDialog,
  KInput,
  KPathInput,
  KSelect,
  KSwitch,
  KTabs,
  SwitchRow,
} from '@/components/kit/KitPrimitives'
import { cn, copyText, splitRegexTerms } from '@/lib/utils'

const SERVER_OPTIONS = ['飞牛影视', 'Emby', 'Jellyfin', 'Plex']

const INTERVAL_CRON: Record<string, string> = {
  '每 15 分钟': '*/15 * * * *',
  '每 30 分钟': '*/30 * * * *',
  '每 2 小时': '0 */2 * * *',
  '每 6 小时': '0 */6 * * *',
}

function isPlainObject(v: unknown): v is Record<string, any> {
  return Boolean(v) && typeof v === 'object' && !Array.isArray(v)
}

function buildCronFromSimple(day: string, time: string): { ok: boolean; normTime: string; cronExpr: string; scheduleText: string } {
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

function deriveScheduleText(mode: ScheduleMode, cronExpr: string): string {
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

function hasUpstreamOutput(nodes: WorkflowNode[], idx: number): boolean {
  for (let i = idx - 1; i >= 0; i--) {
    const n = nodes[i]
    if (n.enabled && n.type !== 'media_refresh') return true
  }
  return false
}

function resolveEffectiveOutput(nodes: WorkflowNode[], idx: number): WorkflowEndpoint | null {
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

function normalizeStringList(v: unknown): string[] {
  if (!Array.isArray(v)) return []
  return v.map(x => String(x).trim()).filter(Boolean)
}

function NodeIcon({ type, className }: { type: TaskModuleType; className?: string }) {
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

function parseStandardCron(expr: string): { ok: boolean; day: string; time: string } {
  const m = (expr || '').trim().match(/^(\d{1,2})\s+(\d{1,2})\s+\*\s+\*\s+(\*|1|5)$/)
  if (!m) return { ok: false, day: '每天', time: '03:17' }
  const mm = Number(m[1])
  const hh = Number(m[2])
  if (mm < 0 || mm > 59 || hh < 0 || hh > 23) return { ok: false, day: '每天', time: '03:17' }
  const day = m[3] === '1' ? '每周一' : m[3] === '5' ? '每周五' : '每天'
  return { ok: true, day, time: `${String(hh).padStart(2, '0')}:${String(mm).padStart(2, '0')}` }
}

function isValidCron5(expr: string): boolean {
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

function resolveNodeSourceStorageId(nodes: WorkflowNode[], nodeId: string): string {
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

function makeNodeId(type: string) {
  return `n_${type}_${Date.now().toString(36)}_${Math.random().toString(36).slice(2, 5)}`
}

function makeModId(type: string) {
  return `m_${type}_${Date.now().toString(36)}_${Math.random().toString(36).slice(2, 5)}`
}

type Selection =
  | { kind: 'trigger' }
  | { kind: 'node'; nodeId: string }
  | { kind: 'mod'; nodeId: string; modId: string }

export function TaskModal() {
  const {
    taskModal,
    closeTaskModal,
    storages,
    tasks,
    mediaServers,
    setTasks,
    addAudit,
    setRoute,
    backendOnline,
    moduleCatalog,
    mediaWarp,
    systemSettings,
    storageName,
  } = useApp()

  const serverNames = mediaServers.length > 0 ? mediaServers.map(s => s.name) : SERVER_OPTIONS
  const catalog: ModuleDef[] = moduleCatalog?.length ? moduleCatalog : MODULE_CATALOG
  const defOf = (type: TaskModuleType) => catalog.find(c => c.type === type) || MODULE_CATALOG[0]

  const [draft, setDraft] = useState<TaskItem>(() => makeDefaultTask())
  const [wf, setWf] = useState<WorkflowSpec>({ version: 2, nodes: [] })
  const [sel, setSel] = useState<Selection>({ kind: 'trigger' })
  const [mobileInspectorOpen, setMobileInspectorOpen] = useState(false)
  const [insertAt, setInsertAt] = useState<number | null>(null)
  const [attachModNodeId, setAttachModNodeId] = useState<string | null>(null)
  const [advOverrideOpen, setAdvOverrideOpen] = useState(false)
  const [advCron, setAdvCron] = useState(false)
  const [cronDay, setCronDay] = useState('每天')
  const [cronTime, setCronTime] = useState('03:17')
  const [picker, setPicker] = useState<null | { nodeId: string; which: 'input' | 'output'; storageId: string; path: string }>(null)
  const [pickerDirs, setPickerDirs] = useState<Record<string, string[]>>({})
  const [pickerLoading, setPickerLoading] = useState(false)
  const [pickerError, setPickerError] = useState('')
  const [pickerReloadTick, setPickerReloadTick] = useState(0)
  const [newDirName, setNewDirName] = useState('')
  const [creatingDir, setCreatingDir] = useState(false)
  const [saving, setSaving] = useState(false)
  const savingRef = React.useRef(false)
  const initialSnapRef = React.useRef('')
  const [discardConfirmOpen, setDiscardConfirmOpen] = useState(false)
  const [pendingNavRoute, setPendingNavRoute] = useState<'settings' | null>(null)
  const mobileDrawerRef = React.useRef<HTMLDivElement | null>(null)
  const [jsonOpen, setJsonOpen] = useState(false)
  const [jsonText, setJsonText] = useState('')
  const [customRenameSample, setCustomRenameSample] = useState('')

  const buildTaskDirtySig = (d: TaskItem, w: WorkflowSpec, day: string, time: string, adv: boolean) => {
    let effectiveCron = d.cronExpr
    if (d.scheduleMode === 'cron' && !adv) {
      const built = buildCronFromSimple(day, time)
      effectiveCron = built.ok ? built.cronExpr : `${day}|${time}`
    }
    return JSON.stringify({
      name: d.name,
      enabled: d.enabled,
      scheduleMode: d.scheduleMode,
      scheduleText: d.scheduleText,
      effectiveCron,
      mountCheck: d.mountCheck,
      mountFile: d.mountFile,
      filter: d.filter,
      safety: d.safety,
      pluginOverrides: d.pluginOverrides || {},
      nodes: w.nodes,
    })
  }

  useEffect(() => {
    if (mobileInspectorOpen) {
      mobileDrawerRef.current?.focus()
    }
  }, [mobileInspectorOpen])

  const defStorageId = storages[0]?.id || 'local-default'

  useEffect(() => {
    if (!taskModal.open) {
      initialSnapRef.current = ''
      setPendingNavRoute(null)
      setDiscardConfirmOpen(false)
      return
    }
    setPicker(null)
    setPickerError('')
    setInsertAt(null)
    setAttachModNodeId(null)
    setAdvOverrideOpen(false)
    setMobileInspectorOpen(false)
    setJsonOpen(false)
    setJsonText('')
    setNewDirName('')
    setDiscardConfirmOpen(false)
    setPendingNavRoute(null)

    if (taskModal.editing) {
      const next = normalizePipeline(JSON.parse(JSON.stringify(taskModal.editing)))
      const nextWf = normalizeWorkflowFromTask(next)
      let initDay = '每天'
      let initTime = '03:17'
      let initAdv = false
      if (next.scheduleMode === 'cron') {
        const parsed = parseStandardCron(next.cronExpr)
        if (parsed.ok) {
          initDay = parsed.day
          initTime = parsed.time
          initAdv = false
        } else {
          initAdv = Boolean(next.cronExpr)
        }
      }
      setDraft(next)
      setWf(nextWf)
      setSel(nextWf.nodes.length > 0 ? { kind: 'node', nodeId: nextWf.nodes[0].id } : { kind: 'trigger' })
      setCronDay(initDay)
      setCronTime(initTime)
      setAdvCron(initAdv)
      initialSnapRef.current = buildTaskDirtySig(next, nextWf, initDay, initTime, initAdv)
    } else {
      const next = makeDefaultTask(taskModal.preset, defStorageId)
      setDraft(next)
      // Start fresh with empty node canvas if no preset path was provided (clean template picker in canvas)
      let nextWf: WorkflowSpec
      if (taskModal.preset) {
        const strmNode: WorkflowNode = {
          id: makeNodeId('strm_gen'),
          type: 'strm_gen',
          enabled: true,
          input: { mode: 'explicit', storageId: taskModal.preset.srcStorage, path: taskModal.preset.srcPath },
          output: { mode: 'explicit', storageId: defStorageId, path: String(systemSettings.strmRootDir || '/strm') },
          config: { ...defOf('strm_gen').defaultConfig },
          modifiers: [
            { id: makeModId('sidecar_sync'), type: 'sidecar_sync', enabled: true, config: { ...defOf('sidecar_sync').defaultConfig } },
          ],
        }
        nextWf = { version: 2, nodes: [strmNode] }
        setWf(nextWf)
        setSel({ kind: 'node', nodeId: strmNode.id })
      } else {
        nextWf = { version: 2, nodes: [] }
        setWf(nextWf)
        setSel({ kind: 'trigger' })
      }
      setCronDay('每天')
      setCronTime('03:17')
      setAdvCron(false)
      initialSnapRef.current = buildTaskDirtySig(next, nextWf, '每天', '03:17', false)
    }
  }, [taskModal.open, taskModal.editing, taskModal.preset])

  const prevStoragesLenRef = React.useRef(storages.length)

  useEffect(() => {
    const prevLen = prevStoragesLenRef.current
    prevStoragesLenRef.current = storages.length
    if (prevLen !== 0 || storages.length === 0 || !taskModal.open || taskModal.editing) return
    const firstId = storages[0].id
    const hasPlaceholder =
      draft.srcStorage === 'local-default' ||
      draft.dstStorage === 'local-default' ||
      wf.nodes.some(n => n.input?.storageId === 'local-default' || n.output?.storageId === 'local-default')
    if (!hasPlaceholder) return
    const wasClean = initialSnapRef.current !== '' && buildTaskDirtySig(draft, wf, cronDay, cronTime, advCron) === initialSnapRef.current
    const nextDraft: TaskItem = {
      ...draft,
      srcStorage: draft.srcStorage === 'local-default' ? firstId : draft.srcStorage,
      dstStorage: draft.dstStorage === 'local-default' ? firstId : draft.dstStorage,
    }
    const nextWf: WorkflowSpec = {
      ...wf,
      nodes: wf.nodes.map(n => ({
        ...n,
        ...(n.input?.storageId === 'local-default' ? { input: { ...n.input, storageId: firstId } } : {}),
        ...(n.output?.storageId === 'local-default' ? { output: { ...n.output, storageId: firstId } } : {}),
      })),
    }
    setDraft(nextDraft)
    setWf(nextWf)
    if (wasClean) {
      initialSnapRef.current = buildTaskDirtySig(nextDraft, nextWf, cronDay, cronTime, advCron)
    }
  }, [storages])

  useEffect(() => {
    if (!picker || !backendOnline) return
    let alive = true
    const key = `${picker.storageId}:${picker.path}`
    setPickerLoading(true)
    setPickerError('')
    api
      .listFiles(picker.storageId, picker.path)
      .then(items => {
        if (!alive) return
        setPickerDirs(prev => ({ ...prev, [key]: items.filter(x => x.isDir).map(x => x.name) }))
      })
      .catch((err: any) => {
        if (!alive) return
        setPickerError(err?.message || '读取目录失败，请检查存储连接')
      })
      .finally(() => {
        if (alive) setPickerLoading(false)
      })
    return () => { alive = false }
  }, [picker?.storageId, picker?.path, pickerReloadTick, backendOnline])

  if (!taskModal.open) return null

  const isDirty = initialSnapRef.current !== '' && buildTaskDirtySig(draft, wf, cronDay, cronTime, advCron) !== initialSnapRef.current
  const requestCloseTaskModal = () => {
    if (savingRef.current) return
    if (isDirty) {
      setDiscardConfirmOpen(true)
      return
    }
    closeTaskModal()
  }

  const storageOpts = storages.map(s => ({ value: s.id, label: s.name }))

  const makeDefaultNode = (type: TaskModuleType, index: number, curNodes: WorkflowNode[] = wf.nodes): WorkflowNode => {
    const def = defOf(type)
    const canPrev = hasUpstreamOutput(curNodes, index)
    const base: WorkflowNode = {
      id: makeNodeId(type),
      type,
      enabled: true,
      config: JSON.parse(JSON.stringify(def.defaultConfig || {})),
      modifiers: [],
    }
    if (type === 'file_sync') {
      base.input = canPrev
        ? { mode: 'prev' }
        : { mode: 'explicit', storageId: defStorageId, path: '/媒体下载/新片' }
      base.output = { mode: 'explicit', storageId: defStorageId, path: '/影视归档' }
    } else if (type === 'strm_gen') {
      base.input = canPrev
        ? { mode: 'prev' }
        : { mode: 'explicit', storageId: defStorageId, path: '/电影' }
      base.output = { mode: 'explicit', storageId: defStorageId, path: '/strm/电影' }
    } else if (type === 'metadata_scrape') {
      base.input = canPrev
        ? { mode: 'prev' }
        : { mode: 'explicit', storageId: defStorageId, path: '/电影' }
      base.output = canPrev
        ? { mode: 'prev' }
        : { mode: 'explicit', storageId: defStorageId, path: '/strm/电影' }
    } else if (type === 'metadata_complete' || type === 'metadata_zh') {
      base.input = canPrev
        ? { mode: 'prev' }
        : { mode: 'explicit', storageId: defStorageId, path: '/strm/电影' }
      base.output = { mode: 'prev' }
    } else if (type === 'media_refresh') {
      base.input = { mode: 'prev' }
      base.config.servers = mediaServers.length > 0 ? [mediaServers[0].name] : ['飞牛影视']
    }
    return base
  }

  const insertNode = (type: TaskModuleType, idx: number) => {
    const node = makeDefaultNode(type, idx, wf.nodes)
    setWf(prev => {
      const next = [...prev.nodes]
      next.splice(idx, 0, node)
      return { version: 2, nodes: next }
    })
    setInsertAt(null)
    setPicker(null)
    setSel({ kind: 'node', nodeId: node.id })
    setMobileInspectorOpen(true)
    toast.success(`已插入「${defOf(type).name}」节点`)
  }

  const applyTemplate = (kind: 'strm' | 'sync_scrape' | 'complete_zh') => {
    let nodes: WorkflowNode[] = []
    if (kind === 'strm') {
      nodes = [
        {
          id: makeNodeId('strm_gen'),
          type: 'strm_gen',
          enabled: true,
          input: { mode: 'explicit', storageId: defStorageId, path: '/电影' },
          output: { mode: 'explicit', storageId: defStorageId, path: '/strm/电影' },
          config: { ...defOf('strm_gen').defaultConfig },
          modifiers: [
            { id: makeModId('sidecar_sync'), type: 'sidecar_sync', enabled: true, config: { ...defOf('sidecar_sync').defaultConfig } },
          ],
        },
        {
          id: makeNodeId('media_refresh'),
          type: 'media_refresh',
          enabled: true,
          input: { mode: 'prev' },
          config: { mode: 'targeted', servers: mediaServers.length > 0 ? [mediaServers[0].name] : ['飞牛影视'] },
          modifiers: [],
        },
      ]
    } else if (kind === 'sync_scrape') {
      nodes = [
        {
          id: makeNodeId('file_sync'),
          type: 'file_sync',
          enabled: true,
          input: { mode: 'explicit', storageId: defStorageId, path: '/媒体下载/电影' },
          output: { mode: 'explicit', storageId: defStorageId, path: '/影视归档/电影' },
          config: { ...defOf('file_sync').defaultConfig },
          modifiers: [],
        },
        {
          id: makeNodeId('strm_gen'),
          type: 'strm_gen',
          enabled: true,
          input: { mode: 'prev' },
          output: { mode: 'explicit', storageId: defStorageId, path: '/strm/电影' },
          config: { ...defOf('strm_gen').defaultConfig },
          modifiers: [],
        },
        {
          id: makeNodeId('metadata_scrape'),
          type: 'metadata_scrape',
          enabled: true,
          input: { mode: 'prev' },
          output: { mode: 'prev' },
          config: { ...defOf('metadata_scrape').defaultConfig },
          modifiers: [],
        },
      ]
    } else {
      nodes = [
        {
          id: makeNodeId('metadata_complete'),
          type: 'metadata_complete',
          enabled: true,
          input: { mode: 'explicit', storageId: defStorageId, path: '/strm/电影' },
          output: { mode: 'prev' },
          config: { ...defOf('metadata_complete').defaultConfig },
          modifiers: [],
        },
        {
          id: makeNodeId('metadata_zh'),
          type: 'metadata_zh',
          enabled: true,
          input: { mode: 'prev' },
          output: { mode: 'prev' },
          config: { ...defOf('metadata_zh').defaultConfig },
          modifiers: [],
        },
        {
          id: makeNodeId('media_refresh'),
          type: 'media_refresh',
          enabled: true,
          input: { mode: 'prev' },
          config: { mode: 'targeted', servers: mediaServers.length > 0 ? [mediaServers[0].name] : ['飞牛影视'] },
          modifiers: [],
        },
      ]
    }
    setWf({ version: 2, nodes })
    setSel({ kind: 'node', nodeId: nodes[0].id })
    toast.success('已展开场景工作流，点击任意节点即可调参')
  }

  const normalizeHeadNode = (nodes: WorkflowNode[], inheritedOut?: WorkflowEndpoint | null): { nodes: WorkflowNode[]; notified: 'inherited' | 'cleared' | null } => {
    if (nodes.length === 0) return { nodes, notified: null }
    let notified: 'inherited' | 'cleared' | null = null
    const next = nodes.map((n, i) => {
      if (n.type === 'media_refresh') return n
      if (hasUpstreamOutput(nodes, i)) return n
      const needExplicitIn = n.input?.mode === 'prev'
      const needExplicitOut = n.type === 'metadata_scrape' && n.output?.mode === 'prev'
      if (!needExplicitIn && !needExplicitOut) return n
      const fallbackEp: WorkflowEndpoint = inheritedOut
        ? { ...inheritedOut }
        : { mode: 'explicit', storageId: defStorageId, path: '' }
      if (inheritedOut) notified = 'inherited'
      else if (notified !== 'inherited') notified = 'cleared'
      return {
        ...n,
        ...(needExplicitIn ? { input: fallbackEp } : {}),
        ...(needExplicitOut ? { output: fallbackEp } : {}),
      }
    })
    return { nodes: next, notified }
  }

  const moveNode = (idx: number, delta: -1 | 1) => {
    const t = idx + delta
    if (t < 0 || t >= wf.nodes.length) return
    const next = [...wf.nodes]
    const [item] = next.splice(idx, 1)
    next.splice(t, 0, item)
    const { nodes: patched, notified } = normalizeHeadNode(next)
    setWf({ version: 2, nodes: patched })
    if (notified === 'cleared') toast.info('已调整节点顺序，请为前置节点指定输入目录')
  }

  const removeNode = (nodeId: string) => {
    const idx = wf.nodes.findIndex(n => n.id === nodeId)
    if (idx < 0) return
    const inheritedOut = resolveEffectiveOutput(wf.nodes, idx)
    const remaining = wf.nodes.filter(n => n.id !== nodeId)
    const { nodes: patched, notified } = normalizeHeadNode(remaining, inheritedOut)
    setWf({ version: 2, nodes: patched })
    if (notified === 'inherited') {
      toast.info('已删除节点，下游已自动承接原上游目录，请核对')
    } else if (notified === 'cleared') {
      toast.info('已删除前置节点，请手动为下游节点指定输入目录')
    }
    if (sel.kind !== 'trigger' && sel.nodeId === nodeId) {
      setSel({ kind: 'trigger' })
      setPicker(null)
    }
  }

  const updateNode = (nodeId: string, fn: (n: WorkflowNode) => WorkflowNode) => {
    setWf(prev => ({
      version: 2,
      nodes: prev.nodes.map(n => (n.id === nodeId ? fn(n) : n)),
    }))
  }

  const attachModifier = (nodeId: string, modType: TaskModuleType) => {
    const target = wf.nodes.find(n => n.id === nodeId)
    if (!target) return
    const existing = (target.modifiers || []).find(m => m.type === modType)
    if (existing) {
      setAttachModNodeId(null)
      setSel({ kind: 'mod', nodeId, modId: existing.id })
      setMobileInspectorOpen(true)
      return
    }
    const m: WorkflowModifier = {
      id: makeModId(modType),
      type: modType,
      enabled: true,
      config: JSON.parse(JSON.stringify(defOf(modType).defaultConfig || {})),
    }
    updateNode(nodeId, n => ({ ...n, modifiers: [...(n.modifiers || []), m] }))
    setAttachModNodeId(null)
    setSel({ kind: 'mod', nodeId, modId: m.id })
    setMobileInspectorOpen(true)
    toast.success(`已挂载「${defOf(modType).name}」`)
  }

  const removeModifier = (nodeId: string, modId: string) => {
    updateNode(nodeId, n => ({ ...n, modifiers: (n.modifiers || []).filter(m => m.id !== modId) }))
    if (sel.kind === 'mod' && sel.modId === modId) {
      setSel({ kind: 'node', nodeId })
    }
  }

  const updateModifierConfig = (nodeId: string, modId: string, patch: Record<string, any>) => {
    updateNode(nodeId, n => ({
      ...n,
      modifiers: (n.modifiers || []).map(m => (m.id === modId ? { ...m, config: { ...m.config, ...patch } } : m)),
    }))
  }

  const describeEndpoint = (ep?: WorkflowEndpoint, emptyText = '未设置'): string => {
    if (!ep) return emptyText
    if (ep.mode === 'prev') return '承接上一步输出'
    const sn = storageName(ep.storageId || '')
    return `${sn} ${ep.path || '/'}`
  }

  const buildStrmPreview = (cfg: Record<string, any>) => {
    const fmt = (cfg.format || 'fileid') as 'fileid' | 'path' | 'direct' | 'custom'
    const fallbackOrigin = typeof window !== 'undefined' && /^https?:\/\//i.test(window.location.origin) ? window.location.origin : 'http://127.0.0.1:8086'
    const base = (String(cfg.overrideServer || '').trim() || mediaWarp.baseUrl || fallbackOrigin).replace(/\/$/, '')
    if (fmt === 'fileid') return `${base}/play/id/pan123/89421740?exp=1770000000&sig=9a7e`
    if (fmt === 'path') return `${base}/play/path/openlist/movies/Dune.2024.mkv?exp=1770000000&sig=9a7e`
    if (fmt === 'direct') return `http://openlist:5244/d/movies/Dune.2024.mkv`
    const custom = String(cfg.customBase || '').trim() || 'https://media.example.com'
    return `${custom.replace(/\/$/, '')}/movies/Dune.2024.mkv`
  }

  const failWith = (msg: string, nextSel?: Selection, openAdv = false) => {
    toast.error(msg)
    if (nextSel) setSel(nextSel)
    if (openAdv) setAdvOverrideOpen(true)
    setMobileInspectorOpen(true)
  }

  const save = async () => {
    if (savingRef.current) return
    if (storages.length === 0) {
      failWith('尚未配置任何存储连接，请先在「设置 → 存储管理」添加')
      return
    }
    const finalName = draft.name.trim()
    if (!finalName) {
      failWith('请先填写工作流任务名称', { kind: 'trigger' })
      return
    }
    if (wf.nodes.length === 0 || !wf.nodes.some(n => n.enabled)) {
      failWith('请至少添加并启用一个工作流节点')
      return
    }
    if (draft.scheduleMode === 'cron') {
      if (advCron) {
        if (!isValidCron5(draft.cronExpr)) {
          failWith('Cron 表达式需为合法 5 段格式（如 17 3 * * *）', { kind: 'trigger' })
          return
        }
      } else {
        const res = buildCronFromSimple(cronDay, cronTime)
        if (!res.ok) {
          failWith('执行时间格式应为 HH:MM（00:00–23:59）', { kind: 'trigger' })
          return
        }
      }
    }
    if (draft.mountCheck && !draft.mountFile.trim()) {
      failWith('启用防掉盘保护时请填写标识文件名（如 .mount_ok）', { kind: 'trigger' }, true)
      return
    }
    if (draft.filter.override && draft.filter.ignoreRegex.trim()) {
      try { new RegExp(draft.filter.ignoreRegex.trim()) } catch {
        failWith('排除路径正则表达式语法有误', { kind: 'trigger' }, true)
        return
      }
    }
    let hasPrevOutput = false
    for (let i = 0; i < wf.nodes.length; i++) {
      const n = wf.nodes[i]
      if (!n.enabled) continue
      if (n.type !== 'media_refresh' && n.input?.mode === 'prev' && !hasPrevOutput) {
        failWith(`节点 ${i + 1}「${defOf(n.type).name}」不能设为承接上一步，上游暂无可用输出目录`, { kind: 'node', nodeId: n.id })
        return
      }
      if (['file_sync', 'strm_gen', 'metadata_scrape', 'metadata_complete', 'metadata_zh'].includes(n.type)) {
        if (!n.input || (n.input.mode !== 'explicit' && n.input.mode !== 'prev')) {
          failWith(`节点 ${i + 1}「${defOf(n.type).name}」缺少输入目录配置`, { kind: 'node', nodeId: n.id })
          return
        }
        if (n.input.mode === 'explicit' && (!n.input.storageId || !(n.input.path || '').trim())) {
          failWith(`节点 ${i + 1}「${defOf(n.type).name}」请选择输入存储与目录`, { kind: 'node', nodeId: n.id })
          return
        }
        if (['file_sync', 'strm_gen', 'metadata_scrape'].includes(n.type)) {
          if (!n.output || (n.output.mode !== 'explicit' && n.output.mode !== 'prev')) {
            failWith(`节点 ${i + 1}「${defOf(n.type).name}」缺少输出目录配置`, { kind: 'node', nodeId: n.id })
            return
          }
          if ((n.type === 'file_sync' || n.type === 'strm_gen') && n.output.mode === 'prev') {
            failWith(`节点 ${i + 1}「${defOf(n.type).name}」的输出不能设为承接上一步`, { kind: 'node', nodeId: n.id })
            return
          }
        }
        if (n.output?.mode === 'explicit' && (!n.output.storageId || !(n.output.path || '').trim())) {
          failWith(`节点 ${i + 1}「${defOf(n.type).name}」请选择输出存储与目录`, { kind: 'node', nodeId: n.id })
          return
        }
        if (n.type === 'metadata_scrape' && n.output?.mode === 'prev' && !hasPrevOutput) {
          failWith(`节点 ${i + 1}「自动刮削」的输出不能设为承接上一步，上游暂无可用输出目录`, { kind: 'node', nodeId: n.id })
          return
        }
      }
      if (n.type !== 'media_refresh') {
        hasPrevOutput = true
      }
      if (n.type === 'strm_gen' && (n.config.format || 'fileid') === 'custom' && !String(n.config.customBase || '').trim()) {
        failWith('选择「自定义地址前缀」时请填写前缀地址', { kind: 'node', nodeId: n.id })
        return
      }
      if (n.type === 'media_refresh') {
        const srvs = Array.isArray(n.config.servers) ? n.config.servers : []
        if (srvs.length === 0) {
          failWith('「自动刷新」节点请至少勾选 1 台媒体服务器', { kind: 'node', nodeId: n.id })
          return
        }
      }
      for (const m of n.modifiers || []) {
        if (!m.enabled) continue
        if (m.type === 'strm_rewrite' && m.config.regex && String(m.config.from || '').trim()) {
          try { new RegExp(String(m.config.from)) } catch {
            failWith('链接替换正则表达式语法有误', { kind: 'mod', nodeId: n.id, modId: m.id })
            return
          }
        }
        if (m.type === 'keyword_filter' && m.config.useRegex && String(m.config.words || '').trim()) {
          for (const w of splitRegexTerms(String(m.config.words))) {
            try { new RegExp(w) } catch {
              failWith(`关键词正则「${w}」语法有误`, { kind: 'mod', nodeId: n.id, modId: m.id })
              return
            }
          }
        }
        if (m.type === 'rate_limit') {
          const minRaw = m.config.minMs
          const maxRaw = m.config.maxMs
          const minV = minRaw === '' || minRaw === undefined ? 180 : Number(minRaw)
          const maxV = maxRaw === '' || maxRaw === undefined ? 420 : Number(maxRaw)
          if (!Number.isFinite(minV) || !Number.isFinite(maxV) || minV < 0 || maxV < minV) {
            failWith('请求限速须满足 0 ≤ 最小延时 ≤ 最大延时', { kind: 'mod', nodeId: n.id, modId: m.id })
            return
          }
        }
        if (m.type === 'source_cleanup') {
          const days = Number(m.config.cleanDays ?? 7)
          const depth = Number(m.config.maxParentDepth ?? 2)
          if (!Number.isFinite(days) || days < 0 || days > 3650) {
            failWith('延迟清理天数需在 0–3650 之间', { kind: 'mod', nodeId: n.id, modId: m.id })
            return
          }
          if (!Number.isFinite(depth) || depth < 0 || depth > 6) {
            failWith('上级空目录清理深度需在 0–6 之间', { kind: 'mod', nodeId: n.id, modId: m.id })
            return
          }
        }
      }
    }

    const normalizedWf: WorkflowSpec = {
      ...wf,
      nodes: wf.nodes.map(n =>
        n.type === 'file_sync'
          ? { ...n, config: { ...n.config, threads: Math.max(1, Math.min(8, Math.round(Number(n.config.threads) || 2))) } }
          : n,
      ),
    }
    const nextStatus = !draft.enabled ? 'paused' : (draft.status === 'paused' ? 'idle' : (draft.status || 'idle'))
    const projected = projectTaskFromWorkflow({ ...draft, name: finalName, status: nextStatus }, normalizedWf)
    savingRef.current = true
    setSaving(true)
    try {
      if (backendOnline) {
        const { activeStep: _as, currentFile: _cf, speed: _sp, lastRun: _lr, ...savePayload } = projected
        const saved = normalizePipeline(await api.savePipeline(savePayload))
        setTasks(prev => (prev.some(x => x.id === saved.id) ? prev.map(x => (x.id === saved.id ? mergeRuntimeTaskStats(saved, x) : x)) : [saved, ...prev]))
        toast.success(taskModal.editing ? `已保存工作流「${saved.name}」` : `已创建工作流「${saved.name}」`)
      } else {
        setTasks(prev => {
          const exists = prev.some(x => x.id === projected.id)
          if (exists) return prev.map(x => (x.id === projected.id ? projected : x))
          return [projected, ...prev]
        })
        addAudit(taskModal.editing ? `编辑了工作流「${finalName}」` : `创建了工作流「${finalName}」`, '任务管理', false)
        toast.success(taskModal.editing ? `已保存工作流「${finalName}」` : `已创建工作流「${finalName}」`)
      }
      closeTaskModal()
    } catch (e: any) {
      toast.error(`保存失败：${e.message}`)
    } finally {
      savingRef.current = false
      setSaving(false)
    }
  }

  const activeNodeObj = sel.kind !== 'trigger' ? wf.nodes.find(n => n.id === sel.nodeId) || null : null
  const activeNodeIdx = activeNodeObj ? wf.nodes.findIndex(n => n.id === activeNodeObj.id) : -1
  const activeModObj = sel.kind === 'mod' && activeNodeObj ? (activeNodeObj.modifiers || []).find(m => m.id === sel.modId) || null : null
  const totalModifiers = wf.nodes.reduce((acc, n) => acc + (n.modifiers?.filter(m => m.enabled).length || 0), 0)

  const renderEndpointEditor = (node: WorkflowNode, which: 'input' | 'output', allowPrev: boolean, label: string) => {
    const ep: WorkflowEndpoint = (which === 'input' ? node.input : node.output) || {
      mode: allowPrev && activeNodeIdx > 0 ? 'prev' : 'explicit',
      storageId: defStorageId,
      path: '/',
    }
    const setEp = (next: WorkflowEndpoint) => updateNode(node.id, n => ({ ...n, [which]: next }))

    return (
      <div className="space-y-2 rounded-xl border border-border bg-subtle/45 p-3">
        <div className="flex items-center justify-between gap-2">
          <span className="text-[12px] font-semibold text-foreground">{label}</span>
          {allowPrev && activeNodeIdx > 0 && (
            <div className="flex rounded-lg border border-border bg-card p-0.5 text-[11.5px]">
              <button
                type="button"
                onClick={() => setEp({ mode: 'prev' })}
                className={cn('rounded-md px-2 py-0.5 font-medium transition-colors', ep.mode === 'prev' ? 'bg-primary-soft primary-text' : 'text-muted-foreground')}
              >
                承接上步
              </button>
              <button
                type="button"
                onClick={() => setEp({ mode: 'explicit', storageId: ep.storageId || defStorageId, path: ep.path || '/' })}
                className={cn('rounded-md px-2 py-0.5 font-medium transition-colors', ep.mode !== 'prev' ? 'bg-primary-soft primary-text' : 'text-muted-foreground')}
              >
                指定目录
              </button>
            </div>
          )}
        </div>
        {ep.mode === 'prev' && allowPrev && hasUpstreamOutput(wf.nodes, activeNodeIdx) ? (
          <div className="text-[12px] text-muted-foreground">
            {(() => {
              const prevActive = wf.nodes.slice(0, activeNodeIdx).reverse().find(n => n.enabled && n.type !== 'media_refresh')
              return prevActive
                ? `自动使用上一步「${defOf(prevActive.type).name}」的输出目录`
                : '前面暂无已启用且含输出的节点，请切换为「指定目录」'
            })()}
          </div>
        ) : ep.mode === 'prev' && allowPrev ? (
          <div className="rounded-lg border border-[hsl(var(--warning)/0.4)] bg-[hsl(var(--warning-soft))] px-2.5 py-2 text-[12px] warning-text">
            前面暂无已启用且含输出的节点，请切换为「指定目录」
          </div>
        ) : (
          <div className="space-y-2">
            <KSelect
              value={ep.storageId || defStorageId}
              onValueChange={v => setEp({ mode: 'explicit', storageId: v, path: ep.path || '/' })}
              options={storageOpts}
              footerAction={{
                label: '+ 管理存储...',
                onClick: () => {
                  if (savingRef.current) return
                  if (isDirty) {
                    setPendingNavRoute('settings')
                    setDiscardConfirmOpen(true)
                    return
                  }
                  closeTaskModal()
                  setRoute('settings')
                },
              }}
            />
            <div className="grid grid-cols-[minmax(0,1fr)_auto] gap-2">
              <KPathInput
                className="font-mono text-[12px]"
                value={ep.path || ''}
                onChange={v => setEp({ mode: 'explicit', storageId: ep.storageId || defStorageId, path: v })}
                storageId={ep.storageId || defStorageId}
                scene={which === 'input' ? 'task_src' : 'task_dst'}
                extraHints={tasks
                  .filter(t => t.srcStorage === (ep.storageId || defStorageId) || t.dstStorage === (ep.storageId || defStorageId))
                  .flatMap(t => (which === 'input' ? [t.srcPath] : [t.dstPath]))
                  .filter(Boolean)}
                placeholder="/目录路径"
              />
              <KButton
                variant="outline"
                onClick={() => {
                  setNewDirName('')
                  setPicker({ nodeId: node.id, which, storageId: ep.storageId || defStorageId, path: ep.path || '/' })
                }}
              >
                浏览
              </KButton>
            </div>
          </div>
        )}
      </div>
    )
  }

  const renderPolicyOverrides = () => {
    const ovFilter = Boolean(draft.filter.override)
    const ovSafety = Boolean(draft.safety.override)
    return (
      <div className="overflow-hidden rounded-xl border border-border bg-subtle/40">
        <button
          type="button"
          onClick={() => setAdvOverrideOpen(v => !v)}
          className="flex h-10 w-full items-center justify-between gap-2 px-3.5 text-left text-[12.5px] font-medium text-muted-foreground hover:bg-subtle hover:text-foreground"
        >
          <span>高级：过滤与防误删策略（{ovFilter || ovSafety ? '已覆盖' : '继承全局'}）</span>
          <IconChevronDown className={cn('h-3.5 w-3.5 shrink-0 transition-transform duration-150', advOverrideOpen && 'rotate-180')} />
        </button>
        {advOverrideOpen && (
          <div className="anim-acc space-y-3 border-t border-border/70 bg-card p-3.5">
            <SwitchRow
              title="覆盖全局扫描与过滤默认值"
              desc={`默认：并发 ${systemSettings.defaultScanConc ?? 3} / 延时 ${systemSettings.defaultDelayMs ?? 300}ms`}
              checked={ovFilter}
              onCheckedChange={v =>
                setDraft(d => ({
                  ...d,
                  filter: {
                    ...d.filter,
                    override: v,
                    ...(v ? { scanConc: d.filter.scanConc || Number(systemSettings.defaultScanConc ?? 3), subConc: d.filter.subConc || Number(systemSettings.defaultSubConc ?? 2), delayMs: d.filter.delayMs || Number(systemSettings.defaultDelayMs ?? 300) } : {}),
                  },
                }))
              }
            />
            {ovFilter && (
              <div className="space-y-2.5">
                <div className="grid grid-cols-2 gap-2">
                  <div className="space-y-1">
                    <label className="text-[11.5px] text-muted-foreground">扫描并发</label>
                    <KInput type="number" min={0} max={16} className="num" value={draft.filter.scanConc || ''} placeholder="全局" onChange={e => setDraft(d => ({ ...d, filter: { ...d.filter, scanConc: Number(e.target.value) || 0 } }))} />
                  </div>
                  <div className="space-y-1">
                    <label className="text-[11.5px] text-muted-foreground">请求延时 ms</label>
                    <KInput type="number" min={0} max={10000} className="num" value={draft.filter.delayMs} onChange={e => setDraft(d => ({ ...d, filter: { ...d.filter, delayMs: Number(e.target.value) || 0 } }))} />
                  </div>
                </div>
                <div className="space-y-1">
                  <label className="text-[11.5px] text-muted-foreground">排除路径正则</label>
                  <KInput className="font-mono text-[12px]" value={draft.filter.ignoreRegex} placeholder={systemSettings.defaultIgnoreRegex || '(^|/)@eaDir($|/)'} onChange={e => setDraft(d => ({ ...d, filter: { ...d.filter, ignoreRegex: e.target.value } }))} />
                </div>
                <SwitchRow title="随机延时防风控" checked={Boolean(draft.filter.jitter)} onCheckedChange={v => setDraft(d => ({ ...d, filter: { ...d.filter, jitter: v } }))} />
              </div>
            )}
            <SwitchRow title="防掉盘保护" desc="本地挂载丢失标识文件时自动暂停" checked={draft.mountCheck} onCheckedChange={v => setDraft(d => ({ ...d, mountCheck: v }))} />
            {draft.mountCheck && (
              <KInput className="font-mono text-[12px]" value={draft.mountFile} placeholder=".mount_ok" onChange={e => setDraft(d => ({ ...d, mountFile: e.target.value }))} />
            )}
            <SwitchRow
              title="覆盖全局防误删阈值"
              desc={`默认：最大删 ${systemSettings.defaultMaxDeletePct ?? 30}% / 起算 ${systemSettings.defaultMinFileCount ?? 100} 个 / 确认 ${systemSettings.defaultGraceRuns ?? 3} 次`}
              checked={ovSafety}
              onCheckedChange={v =>
                setDraft(d => ({
                  ...d,
                  safety: {
                    ...d.safety,
                    override: v,
                    ...(v ? { maxDeletePct: d.safety.maxDeletePct || Number(systemSettings.defaultMaxDeletePct ?? 30), minFileCount: d.safety.minFileCount || Number(systemSettings.defaultMinFileCount ?? 100), graceRuns: d.safety.graceRuns || Number(systemSettings.defaultGraceRuns ?? 3) } : {}),
                  },
                }))
              }
            />
            {ovSafety && (
              <div className="space-y-2.5">
                <div className="grid grid-cols-1 gap-2 sm:grid-cols-3">
                  <div className="space-y-1">
                    <label className="text-[11px] text-muted-foreground">最大比例 %</label>
                    <KInput type="number" min={0} max={100} className="num" value={draft.safety.maxDeletePct || ''} onChange={e => setDraft(d => ({ ...d, safety: { ...d.safety, maxDeletePct: Number(e.target.value) || 0 } }))} />
                  </div>
                  <div className="space-y-1">
                    <label className="text-[11px] text-muted-foreground">起算文件数</label>
                    <KInput type="number" min={0} className="num" value={draft.safety.minFileCount || ''} onChange={e => setDraft(d => ({ ...d, safety: { ...d.safety, minFileCount: Number(e.target.value) || 0 } }))} />
                  </div>
                  <div className="space-y-1">
                    <label className="text-[11px] text-muted-foreground">确认次数</label>
                    <KInput type="number" min={0} max={20} className="num" value={draft.safety.graceRuns || ''} onChange={e => setDraft(d => ({ ...d, safety: { ...d.safety, graceRuns: Number(e.target.value) || 0 } }))} />
                  </div>
                </div>
                <SwitchRow title="扫描异常时禁止删除" checked={Boolean(draft.safety.blockOnError ?? true)} onCheckedChange={v => setDraft(d => ({ ...d, safety: { ...d.safety, blockOnError: v } }))} />
                <SwitchRow title="平铺重名冲突时禁止删除" checked={Boolean(draft.safety.blockFlatConflict ?? true)} onCheckedChange={v => setDraft(d => ({ ...d, safety: { ...d.safety, blockFlatConflict: v } }))} />
              </div>
            )}
          </div>
        )}
      </div>
    )
  }

  const renderInspectorContent = () => {
    if (picker) {
      return (
        <div className="space-y-4">
          <div className="flex items-center justify-between gap-2">
            <KButton variant="outline" size="sm" onClick={() => setPicker(null)}>
              <IconArrowLeft className="h-3.5 w-3.5" /> 返回参数
            </KButton>
            <span className="truncate font-mono text-[12px] text-muted-foreground">
              {storageName(picker.storageId)} : {picker.path}
            </span>
          </div>
          <div className="divide-y divide-border/70 rounded-xl border border-border bg-card">
            {picker.path !== '/' && (
              <button
                type="button"
                onClick={() => {
                  const parts = picker.path.split('/').filter(Boolean)
                  parts.pop()
                  setPicker(p => (p ? { ...p, path: '/' + parts.join('/') } : null))
                }}
                className="flex h-10 w-full items-center gap-2.5 px-4 text-left text-[13px] text-muted-foreground hover:bg-subtle"
              >
                <IconArrowLeft className="h-3.5 w-3.5" /> 返回上一级
              </button>
            )}
            {backendOnline && pickerLoading && (
              <div className="flex items-center justify-center gap-2 px-4 py-8 text-[12.5px] text-muted-foreground">
                <IconRefresh className="h-4 w-4 animate-spin text-muted-foreground" />
                <span>正在读取目录列表...</span>
              </div>
            )}
            {backendOnline && !pickerLoading && pickerError && (
              <div className="flex flex-col items-center gap-2 px-4 py-6 text-center">
                <p className="text-[12.5px] destructive-text">{pickerError}</p>
                <KButton variant="outline" size="sm" onClick={() => setPickerReloadTick(t => t + 1)}>重试读取</KButton>
              </div>
            )}
            {!pickerLoading && !pickerError && (pickerDirs[`${picker.storageId}:${picker.path}`] || (backendOnline ? [] : ['电影', '剧集', '番剧', '纪录片'])).map(name => (
              <button
                key={name}
                type="button"
                onClick={() => {
                  const nextPath = picker.path === '/' ? `/${name}` : `${picker.path}/${name}`
                  setPicker(p => (p ? { ...p, path: nextPath } : null))
                }}
                className="flex h-10 w-full items-center gap-2.5 px-4 text-left text-[13.5px] font-medium text-foreground hover:bg-subtle"
              >
                <IconFiles className="h-4 w-4 text-foreground/75" />
                <span>{name}</span>
              </button>
            ))}
            {backendOnline && !pickerLoading && !pickerError && (pickerDirs[`${picker.storageId}:${picker.path}`] || []).length === 0 && (
              <div className="px-4 py-6 text-center text-[12.5px] text-muted-foreground">该目录下暂无子文件夹</div>
            )}
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <KInput className="min-w-[140px] flex-1" placeholder="新建子目录名" value={newDirName} onChange={e => setNewDirName(e.target.value)} />
            <KButton
              variant="outline"
              disabled={creatingDir}
              onClick={async () => {
                if (creatingDir) return
                const nm = newDirName.trim()
                if (!nm) return
                if (nm === '.' || nm === '..' || /[<>:"/\\|?*\x00-\x1f]/.test(nm)) {
                  toast.error('目录名称不能包含非法字符或 ..')
                  return
                }
                const parentKey = `${picker.storageId}:${picker.path}`
                const np = picker.path === '/' ? `/${nm}` : `${picker.path}/${nm}`
                setCreatingDir(true)
                try {
                  if (backendOnline) {
                    await api.mkdir(picker.storageId, np)
                    setPickerDirs(prev => { const next = { ...prev }; delete next[parentKey]; return next })
                  }
                  setPicker(p => (p ? { ...p, path: np } : null))
                  setNewDirName('')
                  toast.success(`已创建目录 ${np}`)
                } catch (e: any) {
                  toast.error(e.message)
                } finally {
                  setCreatingDir(false)
                }
              }}
            >
              {creatingDir ? '创建中...' : '新建'}
            </KButton>
            <KButton
              variant="primary"
              onClick={() => {
                updateNode(picker.nodeId, n => ({
                  ...n,
                  [picker.which]: { mode: 'explicit', storageId: picker.storageId, path: picker.path },
                }))
                setPicker(null)
              }}
            >
              选择此目录
            </KButton>
          </div>
        </div>
      )
    }

    if (sel.kind === 'trigger' || !activeNodeObj) {
      return (
        <div className="space-y-4">
          <div className="flex items-center gap-2.5 border-b border-border/70 pb-3">
            <span className="grid h-9 w-9 place-items-center rounded-lg border border-border bg-subtle text-foreground/80">
              <IconTrigger className="h-[18px] w-[18px]" />
            </span>
            <div>
              <div className="text-[14.5px] font-semibold text-foreground">触发器与全局策略</div>
              <div className="text-[12px] text-muted-foreground">设置工作流什么时候启动执行</div>
            </div>
          </div>

          <div className="space-y-2.5">
            <label className="text-[12px] font-medium text-muted-foreground">触发方式</label>
            <KTabs
              fullWidth
              layoutId="wf-sched-tabs"
              value={draft.scheduleMode}
              onValueChange={v => {
                const m = v as ScheduleMode
                if (m === 'interval') {
                  setAdvCron(false)
                  setDraft(d => ({ ...d, scheduleMode: m, scheduleText: '每 30 分钟', cronExpr: '*/30 * * * *' }))
                } else if (m === 'cron') {
                  if (advCron && isValidCron5(draft.cronExpr)) {
                    setDraft(d => ({ ...d, scheduleMode: m, scheduleText: deriveScheduleText('cron', d.cronExpr) }))
                  } else {
                    const built = buildCronFromSimple(cronDay, cronTime || '03:17')
                    if (built.ok) {
                      setCronTime(built.normTime)
                      setDraft(d => ({ ...d, scheduleMode: m, scheduleText: built.scheduleText, cronExpr: built.cronExpr }))
                    } else {
                      setDraft(d => ({ ...d, scheduleMode: m, scheduleText: `${cronDay} ${cronTime || '03:17'}` }))
                    }
                  }
                } else if (m === 'watch') {
                  setAdvCron(false)
                  setDraft(d => ({ ...d, scheduleMode: m, scheduleText: '实时监听', cronExpr: '' }))
                } else {
                  setAdvCron(false)
                  setDraft(d => ({ ...d, scheduleMode: m, scheduleText: 'Webhook', cronExpr: '' }))
                }
              }}
              items={[
                { value: 'interval', label: '间隔' },
                { value: 'cron', label: '定时' },
                { value: 'watch', label: '监听' },
                { value: 'webhook', label: '回调' },
              ]}
            />
            {draft.scheduleMode === 'interval' && (
              <div className="flex flex-wrap gap-2 pt-0.5">
                {Object.keys(INTERVAL_CRON).map(opt => (
                  <KButton
                    key={opt}
                    variant={draft.scheduleText === opt ? 'primary' : 'outline'}
                    size="sm"
                    onClick={() => setDraft(d => ({ ...d, scheduleText: opt, cronExpr: INTERVAL_CRON[opt] }))}
                  >
                    {opt}
                  </KButton>
                ))}
              </div>
            )}
            {draft.scheduleMode === 'cron' && (
              <div className="space-y-2 pt-0.5">
                <div className="flex flex-wrap items-center gap-2">
                  <div className="w-28">
                    <KSelect
                      value={cronDay}
                      onValueChange={v => {
                        setCronDay(v)
                        const built = buildCronFromSimple(v, cronTime || '03:17')
                        if (built.ok) {
                          setDraft(d => ({ ...d, scheduleText: built.scheduleText, cronExpr: built.cronExpr }))
                        }
                      }}
                      options={[
                        { value: '每天', label: '每天执行' },
                        { value: '每周一', label: '每周一' },
                        { value: '每周五', label: '每周五' },
                      ]}
                    />
                  </div>
                  <KInput
                    className="w-24 num"
                    aria-label="定时执行时间"
                    value={cronTime}
                    onChange={e => {
                      const raw = e.target.value
                      setCronTime(raw)
                      const built = buildCronFromSimple(cronDay, raw)
                      if (built.ok) {
                        setDraft(d => ({ ...d, scheduleText: built.scheduleText, cronExpr: built.cronExpr }))
                      }
                    }}
                    onBlur={() => {
                      const built = buildCronFromSimple(cronDay, cronTime)
                      if (built.ok) {
                        setCronTime(built.normTime)
                        setDraft(d => ({ ...d, scheduleText: built.scheduleText, cronExpr: built.cronExpr }))
                      }
                    }}
                  />
                  <KButton
                    variant="outline"
                    onClick={() => {
                      const h = String(Math.floor(Math.random() * 4) + 1).padStart(2, '0')
                      const m = String(Math.floor(Math.random() * 59)).padStart(2, '0')
                      const norm = `${h}:${m}`
                      setCronDay('每天')
                      setCronTime(norm)
                      setAdvCron(false)
                      setDraft(d => ({ ...d, scheduleText: `每天 ${norm}`, cronExpr: `${Number(m)} ${Number(h)} * * *` }))
                    }}
                  >
                    <IconDice className="h-3.5 w-3.5" /> 随机
                  </KButton>
                </div>
                <div className="flex justify-end">
                  <button
                    type="button"
                    onClick={() => {
                      const nextAdv = !advCron
                      if (!nextAdv) {
                        const built = buildCronFromSimple(cronDay, cronTime || '03:17')
                        if (built.ok) {
                          setCronTime(built.normTime)
                          setDraft(d => ({ ...d, scheduleText: built.scheduleText, cronExpr: built.cronExpr }))
                        }
                      }
                      setAdvCron(nextAdv)
                    }}
                    className="text-[12px] primary-text hover:underline"
                  >
                    {advCron ? '收起 Cron 表达式' : '高级 Cron 表达式'}
                  </button>
                </div>
                {advCron && (
                  <KInput
                    className="font-mono text-[12px]"
                    value={draft.cronExpr}
                    onChange={e => setDraft(d => ({ ...d, cronExpr: e.target.value, scheduleText: e.target.value.trim() ? `Cron: ${e.target.value.trim()}` : '定时计划' }))}
                  />
                )}
              </div>
            )}
            {(draft.scheduleMode === 'watch' || draft.scheduleMode === 'webhook') && (
              <div className="flex items-start gap-2 rounded-lg border border-border bg-subtle px-3 py-2 text-[12px] text-muted-foreground">
                <IconInfo className="mt-0.5 h-4 w-4 shrink-0 text-muted-foreground" />
                <span>
                  {draft.scheduleMode === 'watch'
                    ? '实时监听本地目录变化（远程网盘请改用固定间隔或 Webhook）。'
                    : '配合 QAS、CloudSaver、CloudDrive2、MoviePilot 或油猴脚本自动触发。'}
                </span>
              </div>
            )}
          </div>

          {renderPolicyOverrides()}
        </div>
      )
    }

    if (sel.kind === 'mod' && activeModObj) {
      const mDef = defOf(activeModObj.type)
      const updateModCfg = (patch: Record<string, any>) => updateModifierConfig(activeNodeObj.id, activeModObj.id, patch)
      return (
        <div className="space-y-4">
          <div className="flex items-start justify-between gap-2 border-b border-border/70 pb-3">
            <div className="min-w-0">
              <button
                type="button"
                onClick={() => setSel({ kind: 'node', nodeId: activeNodeObj.id })}
                className="mb-1 inline-flex items-center gap-1 text-[11.5px] text-muted-foreground hover:text-foreground"
              >
                <IconArrowLeft className="h-3 w-3" /> 所属：{defOf(activeNodeObj.type).name}
              </button>
              <div className="flex items-center gap-2">
                <NodeIcon type={activeModObj.type} className="h-[18px] w-[18px] primary-text" />
                <span className="text-[14.5px] font-semibold text-foreground">{mDef.name}</span>
              </div>
              <p className="mt-0.5 text-[12px] text-muted-foreground">{mDef.desc}</p>
            </div>
            <div className="flex items-center gap-1.5">
              <KSwitch
                aria-label={`启用或停用挂件 ${mDef.name}`}
                checked={activeModObj.enabled}
                onCheckedChange={v =>
                  updateNode(activeNodeObj.id, n => ({
                    ...n,
                    modifiers: (n.modifiers || []).map(m => (m.id === activeModObj.id ? { ...m, enabled: v } : m)),
                  }))
                }
              />
              <KButton variant="ghost" size="icon" aria-label={`移除挂件 ${mDef.name}`} className="destructive-text" onClick={() => removeModifier(activeNodeObj.id, activeModObj.id)}>
                <IconTrash className="h-4 w-4" />
              </KButton>
            </div>
          </div>

          {activeModObj.type === 'sidecar_sync' && (
            <div className="rounded-xl border border-border bg-card px-3.5 py-1">
              <SwitchRow title="下载字幕文件" desc="srt / ass / ssa / vtt" checked={activeModObj.config.sub !== false} onCheckedChange={v => updateModCfg({ sub: v })} />
              <SwitchRow title="下载海报与背景图" desc="jpg / png / webp" checked={activeModObj.config.img !== false} onCheckedChange={v => updateModCfg({ img: v })} />
              <SwitchRow title="下载 NFO 信息文件" checked={activeModObj.config.nfo !== false} onCheckedChange={v => updateModCfg({ nfo: v })} />
              <SwitchRow title="下载其他伴随文件" checked={Boolean(activeModObj.config.other)} onCheckedChange={v => updateModCfg({ other: v })} />
              <SwitchRow title="覆盖本地已有文件" checked={Boolean(activeModObj.config.overwrite)} onCheckedChange={v => updateModCfg({ overwrite: v })} />
            </div>
          )}

          {activeModObj.type === 'cover_extract' && (
            <div className="space-y-3">
              <div className="rounded-xl border border-border bg-card px-3.5 py-1">
                <SwitchRow title="优先使用网盘缩略图" checked={activeModObj.config.preferCloudThumb !== false} onCheckedChange={v => updateModCfg({ preferCloudThumb: v })} />
                <SwitchRow title="无缩略图时调用 ffmpeg 截帧" checked={activeModObj.config.ffmpegFallback !== false} onCheckedChange={v => updateModCfg({ ffmpegFallback: v })} />
              </div>
              <div className="grid grid-cols-2 gap-2.5">
                <div className="space-y-1">
                  <label className="text-[12px] text-muted-foreground">截取秒数</label>
                  <KInput type="number" className="num" value={activeModObj.config.sec ?? '12'} onChange={e => updateModCfg({ sec: e.target.value })} />
                </div>
                <div className="space-y-1">
                  <label className="text-[12px] text-muted-foreground">输出宽度 (px)</label>
                  <KInput type="number" className="num" value={activeModObj.config.width ?? '640'} onChange={e => updateModCfg({ width: e.target.value })} />
                </div>
              </div>
              <div className="space-y-1">
                <label className="text-[12px] text-muted-foreground">文件名模板</label>
                <KInput className="font-mono text-[12px]" value={activeModObj.config.template ?? '{name}.jpg'} onChange={e => updateModCfg({ template: e.target.value })} />
              </div>
              <div className="space-y-1">
                <label className="text-[12px] text-muted-foreground">自定义 User-Agent（可选，留空继承全局）</label>
                <KInput className="font-mono text-[12px]" value={activeModObj.config.userAgent ?? ''} placeholder="留空继承全局封面插件设置" onChange={e => updateModCfg({ userAgent: e.target.value })} />
              </div>
            </div>
          )}

          {activeModObj.type === 'strm_rename' && (() => {
            const ownerStId = activeNodeObj ? resolveNodeSourceStorageId(wf.nodes, activeNodeObj.id) : ''
            const ownerSt = storages.find(s => s.id === ownerStId)
            const ownerType = (ownerSt?.type || '').toLowerCase()
            const autoCloud = ownerType.includes('123') ? '123pan' : ownerType.includes('guangya') ? '光鸭' : (ownerSt?.name || '123pan')
            const pvCfg = {
              pattern: String(activeModObj.config.pattern ?? '{short}{(,cloud,)}.strm'),
              cloudLabel: String(activeModObj.config.cloudLabel ?? ''),
              maxTitleLen: activeModObj.config.maxTitleLen ?? '24',
              stripEnglishAlias: activeModObj.config.stripEnglishAlias !== false,
            }
            const tvSample = '[高清组] 龙门镖局.Longmen.Express.2013.S01E01.2160p.WEB-DL.H265.mkv'
            const mvSample = '沙丘2.Dune.Part.Two.2024.2160p.REMUX.mkv'
            const enTvSample = 'Breaking.Bad.S01E01.2160p.NF.WEB-DL.DDP5.1.H265.mkv'
            const enMvSample = 'The.Lord.of.the.Rings.The.Fellowship.of.the.Ring.2001.2160p.UHD.BluRay.mkv'
            return (
              <div className="space-y-3">
                <div className="flex flex-wrap gap-1.5">
                  {STRM_RENAME_PRESETS.map(p => (
                    <KButton
                      key={p.pattern}
                      variant={pvCfg.pattern === p.pattern ? 'primary' : 'outline'}
                      size="sm"
                      onClick={() => updateModCfg({ pattern: p.pattern })}
                    >
                      {p.label}
                    </KButton>
                  ))}
                </div>
                <div className="space-y-1">
                  <label className="text-[12px] text-muted-foreground">文件名模板</label>
                  <KInput className="font-mono text-[12px]" value={pvCfg.pattern} onChange={e => updateModCfg({ pattern: e.target.value })} />
                </div>
                <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                  <div className="space-y-1">
                    <label className="text-[12px] text-muted-foreground">网盘标签</label>
                    <KInput value={pvCfg.cloudLabel} placeholder={autoCloud} onChange={e => updateModCfg({ cloudLabel: e.target.value })} />
                  </div>
                  <div className="space-y-1">
                    <label className="text-[12px] text-muted-foreground">片名最大字数（0 不截断）</label>
                    <KInput type="number" min={0} max={80} className="num" value={String(pvCfg.maxTitleLen)} onChange={e => updateModCfg({ maxTitleLen: e.target.value })} />
                  </div>
                </div>
                <div className="rounded-xl border border-border bg-card px-3.5 py-1">
                  <SwitchRow title="中文片名去除附带英文译名（纯英文自动保留）" checked={pvCfg.stripEnglishAlias} onCheckedChange={v => updateModCfg({ stripEnglishAlias: v })} />
                </div>
                <div className="space-y-1.5 rounded-lg border border-border bg-subtle px-3 py-2.5 text-[12px]">
                  <div className="flex items-start justify-between gap-2">
                    <span className="shrink-0 text-muted-foreground">中文剧集</span>
                    <code className="break-all text-right font-mono text-foreground">{previewStrmRename(tvSample, pvCfg, autoCloud)}</code>
                  </div>
                  <div className="flex items-start justify-between gap-2">
                    <span className="shrink-0 text-muted-foreground">中文电影</span>
                    <code className="break-all text-right font-mono text-foreground">{previewStrmRename(mvSample, pvCfg, autoCloud)}</code>
                  </div>
                  <div className="flex items-start justify-between gap-2">
                    <span className="shrink-0 text-muted-foreground">英文剧集</span>
                    <code className="break-all text-right font-mono text-foreground">{previewStrmRename(enTvSample, pvCfg, autoCloud)}</code>
                  </div>
                  <div className="flex items-start justify-between gap-2">
                    <span className="shrink-0 text-muted-foreground">英文电影</span>
                    <code className="break-all text-right font-mono text-foreground">{previewStrmRename(enMvSample, pvCfg, autoCloud)}</code>
                  </div>
                  <div className="space-y-1.5 border-t border-border/60 pt-2">
                    <KInput
                      className="h-8 font-mono text-[11.5px]"
                      value={customRenameSample}
                      onChange={e => setCustomRenameSample(e.target.value)}
                      placeholder="输入任意文件名试算，如 Friends.1x01.1080p.mkv 或 Breaking.Bad.S00E01.mkv"
                    />
                    {customRenameSample.trim() && (
                      <div className="flex items-start justify-between gap-2">
                        <span className="shrink-0 text-muted-foreground">试算结果</span>
                        <code className="break-all text-right font-mono primary-text">{previewStrmRename(customRenameSample.trim(), pvCfg, autoCloud)}</code>
                      </div>
                    )}
                  </div>
                </div>
              </div>
            )
          })()}

          {activeModObj.type === 'strm_rewrite' && (
            <div className="space-y-3">
              <div className="space-y-1">
                <label className="text-[12px] text-muted-foreground">查找内容</label>
                <KInput className="font-mono text-[12px]" value={activeModObj.config.from || ''} placeholder="http://127.0.0.1:8086" onChange={e => updateModCfg({ from: e.target.value })} />
              </div>
              <div className="space-y-1">
                <label className="text-[12px] text-muted-foreground">替换为</label>
                <KInput className="font-mono text-[12px]" value={activeModObj.config.to || ''} placeholder="https://play.example.com" onChange={e => updateModCfg({ to: e.target.value })} />
              </div>
              <SwitchRow title="启用正则表达式" checked={Boolean(activeModObj.config.regex)} onCheckedChange={v => updateModCfg({ regex: v })} />
            </div>
          )}

          {activeModObj.type === 'iso_compat' && (
            <div className="space-y-3">
              <div className="space-y-1">
                <label className="text-[12px] text-muted-foreground">ISO 输出后缀</label>
                <KInput className="font-mono text-[12px]" value={activeModObj.config.suffix ?? '.iso.strm'} onChange={e => updateModCfg({ suffix: e.target.value })} />
              </div>
              <SwitchRow title="路径内嵌签名（兼容 Infuse）" checked={activeModObj.config.stripSignQuery !== false} onCheckedChange={v => updateModCfg({ stripSignQuery: v })} />
            </div>
          )}

          {activeModObj.type === 'filename_fix' && (
            <div className="space-y-3">
              <div className="space-y-1">
                <label className="text-[12px] text-muted-foreground">非法字符替换为（留空则直接移除）</label>
                <KInput placeholder="留空删除，例如：_" value={activeModObj.config.replace ?? '_'} onChange={e => updateModCfg({ replace: e.target.value })} />
              </div>
              <div className="rounded-xl border border-border bg-card px-3.5 py-1">
                <SwitchRow title="自动去除首尾空格" checked={activeModObj.config.trim !== false} onCheckedChange={v => updateModCfg({ trim: v })} />
                <SwitchRow title="超长文件名截断（230 字节内）" checked={activeModObj.config.compatTruncate !== false} onCheckedChange={v => updateModCfg({ compatTruncate: v })} />
              </div>
            </div>
          )}

          {activeModObj.type === 'keyword_filter' && (
            <div className="space-y-3">
              <KTabs
                fullWidth
                layoutId={`kw-${activeModObj.id}`}
                value={activeModObj.config.mode || 'exclude'}
                onValueChange={v => updateModCfg({ mode: v })}
                items={[
                  { value: 'exclude', label: '排除匹配项' },
                  { value: 'include', label: '仅保留匹配项' },
                ]}
              />
              <KInput value={activeModObj.config.words || ''} placeholder="预告片, 花絮, Sample" onChange={e => updateModCfg({ words: e.target.value })} />
              <SwitchRow title="启用正则匹配" checked={Boolean(activeModObj.config.useRegex)} onCheckedChange={v => updateModCfg({ useRegex: v })} />
            </div>
          )}

          {activeModObj.type === 'rate_limit' && (
            <div className="grid grid-cols-2 gap-2.5">
              <div className="space-y-1">
                <label className="text-[12px] text-muted-foreground">最小延时 ms</label>
                <KInput type="number" className="num" value={activeModObj.config.minMs ?? '180'} onChange={e => updateModCfg({ minMs: e.target.value })} />
              </div>
              <div className="space-y-1">
                <label className="text-[12px] text-muted-foreground">最大延时 ms</label>
                <KInput type="number" className="num" value={activeModObj.config.maxMs ?? '420'} onChange={e => updateModCfg({ maxMs: e.target.value })} />
              </div>
            </div>
          )}

          {activeModObj.type === 'source_cleanup' && (
            <div className="space-y-3">
              <div className="grid grid-cols-2 gap-2.5">
                <div className="space-y-1">
                  <label className="text-[12px] text-muted-foreground">等待天数</label>
                  <KInput type="number" min={0} className="num" value={activeModObj.config.cleanDays ?? 7} onChange={e => updateModCfg({ cleanDays: Number(e.target.value) || 0 })} />
                </div>
                <div className="space-y-1">
                  <label className="text-[12px] text-muted-foreground">空目录深度</label>
                  <KInput type="number" min={0} max={6} className="num" value={activeModObj.config.maxParentDepth ?? 2} onChange={e => updateModCfg({ maxParentDepth: Number(e.target.value) || 0 })} />
                </div>
              </div>
              <KSelect
                value={activeModObj.config.cleanBase || 'synced'}
                onValueChange={v => updateModCfg({ cleanBase: v })}
                options={[
                  { value: 'synced', label: '同步完成时间' },
                  { value: 'created', label: '文件创建时间' },
                ]}
              />
              <SwitchRow title="顺便删除已空的上级文件夹" checked={activeModObj.config.removeEmptyParent !== false} onCheckedChange={v => updateModCfg({ removeEmptyParent: v })} />
              <SwitchRow title="清理仅含附属文件的非空父目录（绝不删除含视频目录）" checked={Boolean(activeModObj.config.forceRemoveNonEmpty)} onCheckedChange={v => updateModCfg({ forceRemoveNonEmpty: v })} />
            </div>
          )}
        </div>
      )
    }

    // Active action node inspector
    const nDef = defOf(activeNodeObj.type)
    const updateCfg = (patch: Record<string, any>) =>
      updateNode(activeNodeObj.id, n => ({ ...n, config: { ...n.config, ...patch } }))

    return (
      <div className="space-y-4">
        <div className="flex items-start justify-between gap-2 border-b border-border/70 pb-3">
          <div className="flex items-start gap-2.5 min-w-0">
            <span className="grid h-9 w-9 shrink-0 place-items-center rounded-lg border border-border bg-subtle text-foreground/80">
              <NodeIcon type={activeNodeObj.type} className="h-5 w-5" />
            </span>
            <div className="min-w-0">
              <div className="flex items-center gap-2">
                <span className="rounded bg-muted px-1.5 py-0.5 text-[11px] font-medium text-muted-foreground num">节点 {activeNodeIdx + 1}</span>
                <span className="truncate text-[14.5px] font-semibold text-foreground">{nDef.name}</span>
              </div>
              <p className="mt-0.5 text-[12px] text-muted-foreground">{nDef.desc}</p>
            </div>
          </div>
          <div className="flex items-center gap-1">
            <KSwitch aria-label={`启用或停用节点 ${nDef.name}`} checked={activeNodeObj.enabled} onCheckedChange={v => updateNode(activeNodeObj.id, n => ({ ...n, enabled: v }))} />
            <KButton variant="ghost" size="icon" aria-label={`删除节点 ${nDef.name}`} className="destructive-text" title="删除节点" onClick={() => removeNode(activeNodeObj.id)}>
              <IconTrash className="h-4 w-4" />
            </KButton>
          </div>
        </div>

        {/* Per-node I/O section */}
        {activeNodeObj.type === 'file_sync' && (
          <>
            {renderEndpointEditor(activeNodeObj, 'input', true, '输入来源')}
            {renderEndpointEditor(activeNodeObj, 'output', false, '输出目标')}
          </>
        )}
        {activeNodeObj.type === 'strm_gen' && (
          <>
            {renderEndpointEditor(activeNodeObj, 'input', true, '扫描源目录')}
            {renderEndpointEditor(activeNodeObj, 'output', false, 'STRM 输出目录')}
          </>
        )}
        {activeNodeObj.type === 'metadata_scrape' && (
          <>
            {renderEndpointEditor(activeNodeObj, 'input', true, '识别目标目录')}
            {renderEndpointEditor(activeNodeObj, 'output', true, 'NFO 与海报保存位置')}
          </>
        )}
        {(activeNodeObj.type === 'metadata_complete' || activeNodeObj.type === 'metadata_zh') && (
          renderEndpointEditor(activeNodeObj, 'input', true, '处理目录（原地补全/汉化）')
        )}

        {/* Per-node configs */}
        {activeNodeObj.type === 'file_sync' && (
          <div className="space-y-3">
            <div className="grid grid-cols-2 gap-2.5">
              <div className="space-y-1">
                <label className="text-[12px] text-muted-foreground">同步方式</label>
                <KSelect
                  value={activeNodeObj.config.writeMode || 'copy'}
                  onValueChange={v => updateCfg({ writeMode: v })}
                  options={[
                    { value: 'copy', label: '复制文件' },
                    { value: 'hardlink', label: '硬链接' },
                    { value: 'symlink', label: '软链接' },
                  ]}
                />
              </div>
              <div className="space-y-1">
                <label className="text-[12px] text-muted-foreground">并发线程（1–8）</label>
                <KInput
                  type="number"
                  min={1}
                  max={8}
                  className="num"
                  value={activeNodeObj.config.threads ?? 2}
                  onChange={e => {
                    const raw = e.target.value
                    if (raw === '') {
                      updateCfg({ threads: '' })
                      return
                    }
                    const parsed = Number(raw)
                    updateCfg({ threads: Number.isFinite(parsed) ? parsed : '' })
                  }}
                  onBlur={() => {
                    const raw = activeNodeObj.config.threads
                    const clamped = raw === '' || raw === undefined ? 2 : Math.max(1, Math.min(8, Math.round(Number(raw) || 2)))
                    updateCfg({ threads: clamped })
                  }}
                />
              </div>
            </div>
            <div className="rounded-xl border border-border bg-card px-3.5 py-1">
              <SwitchRow title="目标缺失时同步" checked={activeNodeObj.config.ifMissing !== false} onCheckedChange={v => updateCfg({ ifMissing: v })} />
              <SwitchRow title="大小不同时覆盖" checked={Boolean(activeNodeObj.config.ifSizeDiff)} onCheckedChange={v => updateCfg({ ifSizeDiff: v })} />
              <SwitchRow title="源文件更新时覆盖" checked={activeNodeObj.config.ifNewer !== false} onCheckedChange={v => updateCfg({ ifNewer: v })} />
              <SwitchRow title="强制覆盖全部" checked={Boolean(activeNodeObj.config.forceOverwrite)} onCheckedChange={v => updateCfg({ forceOverwrite: v })} />
              <SwitchRow title="慢速单线程模式" desc="强制并发为 1，降低网盘风控" checked={Boolean(activeNodeObj.config.slowMode)} onCheckedChange={v => updateCfg({ slowMode: v })} />
            </div>
          </div>
        )}

        {activeNodeObj.type === 'strm_gen' && (
          <div className="space-y-3">
            <div className="grid grid-cols-2 gap-2">
              {(['fileid', 'path', 'direct', 'custom'] as const).map(fk => {
                const info = STRM_MODE_INFO[fk]
                const selected = (activeNodeObj.config.format || 'fileid') === fk
                return (
                  <button
                    key={fk}
                    type="button"
                    onClick={() => updateCfg({ format: fk })}
                    className={cn(
                      'rounded-xl border p-2.5 text-left transition-colors',
                      selected ? 'border-primary bg-primary-soft/60' : 'border-border bg-card hover:bg-subtle',
                    )}
                  >
                    <div className={cn('text-[12.5px] font-semibold', selected ? 'primary-text' : 'text-foreground')}>{info.short}</div>
                    <p className="mt-0.5 line-clamp-2 text-[11px] text-muted-foreground">{info.desc}</p>
                  </button>
                )
              })}
            </div>
            {(activeNodeObj.config.format || 'fileid') === 'custom' && (
              <KInput className="font-mono text-[12px]" placeholder="https://media.example.com" value={activeNodeObj.config.customBase || ''} onChange={e => updateCfg({ customBase: e.target.value })} />
            )}
            {((activeNodeObj.config.format || 'fileid') === 'fileid' || (activeNodeObj.config.format || 'fileid') === 'path') && (
              <KInput className="font-mono text-[12px]" placeholder="可选：覆盖 STRM 代理地址" value={activeNodeObj.config.overrideServer || ''} onChange={e => updateCfg({ overrideServer: e.target.value })} />
            )}
            <div className="rounded-lg border border-border bg-subtle px-3 py-2 font-mono text-[11px] text-foreground/80 break-all">
              {buildStrmPreview(activeNodeObj.config)}
            </div>
            <div className="grid grid-cols-2 gap-2">
              <KTabs
                fullWidth
                layoutId={`wfs-um-${activeNodeObj.id}`}
                value={activeNodeObj.config.updateMode || 'incremental'}
                onValueChange={v => updateCfg({ updateMode: v })}
                items={[
                  { value: 'incremental', label: '增量' },
                  { value: 'sync', label: '同步' },
                ]}
              />
              <KTabs
                fullWidth
                layoutId={`wfs-st-${activeNodeObj.id}`}
                value={activeNodeObj.config.structure || 'tree'}
                onValueChange={v => updateCfg({ structure: v })}
                items={[
                  { value: 'tree', label: '原目录' },
                  { value: 'flat', label: '平铺' },
                ]}
              />
            </div>
            <div className="rounded-xl border border-border bg-card px-3.5 py-1">
              <SwitchRow title="目录时间检查" checked={activeNodeObj.config.dirTimeCheck !== false} onCheckedChange={v => updateCfg({ dirTimeCheck: v })} />
              <SwitchRow title="URL 编码" checked={activeNodeObj.config.urlEncode !== false} onCheckedChange={v => updateCfg({ urlEncode: v })} />
              <SwitchRow title="BDMV 原盘合并" checked={activeNodeObj.config.bdmvMerge !== false} onCheckedChange={v => updateCfg({ bdmvMerge: v })} />
              <SwitchRow title="保留本地刮削资产" checked={activeNodeObj.config.keepLocalAsset !== false} onCheckedChange={v => updateCfg({ keepLocalAsset: v })} />
              <SwitchRow title="内容对比自愈" desc="域名或路径变动时自动更新已有 STRM" checked={Boolean(activeNodeObj.config.compareContent)} onCheckedChange={v => updateCfg({ compareContent: v })} />
              <SwitchRow title="保留源视频修改时间" desc="保持媒体库「最近添加」排序准确" checked={Boolean(activeNodeObj.config.preserveMtime)} onCheckedChange={v => updateCfg({ preserveMtime: v })} />
              <SwitchRow title="覆盖已有 STRM" checked={Boolean(activeNodeObj.config.overwrite)} onCheckedChange={v => updateCfg({ overwrite: v })} />
            </div>
          </div>
        )}

        {activeNodeObj.type === 'metadata_scrape' && (
          <div className="space-y-3">
            <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
              <KSelect
                value={activeNodeObj.config.source || 'tmdb'}
                onValueChange={v => updateCfg({ source: v })}
                options={[
                  { value: 'tmdb', label: 'TMDB' },
                  { value: 'bangumi', label: 'Bangumi' },
                  { value: 'hybrid', label: 'TMDB + Bangumi 联合' },
                ]}
              />
              <KSelect
                value={activeNodeObj.config.lang || 'zh-CN'}
                onValueChange={v => updateCfg({ lang: v })}
                options={[
                  { value: 'zh-CN', label: '简体中文' },
                  { value: 'zh-TW', label: '繁体中文' },
                  { value: 'ja-JP', label: '日文' },
                  { value: 'en-US', label: '英文' },
                ]}
              />
            </div>
            <KSelect
              value={activeNodeObj.config.imageQuality || 'original'}
              onValueChange={v => updateCfg({ imageQuality: v })}
              options={[
                { value: 'original', label: '图片画质：原图 (original)' },
                { value: 'balanced', label: '图片画质：均衡省空间 (balanced)' },
              ]}
            />
            <div className="rounded-xl border border-border bg-card px-3.5 py-1">
              <SwitchRow title="写入标准全字段 NFO（无 CDATA）" checked={activeNodeObj.config.writeNfo !== false} onCheckedChange={v => updateCfg({ writeNfo: v })} />
              <SwitchRow title="下载海报 (poster.jpg)" checked={activeNodeObj.config.downloadPoster !== false} onCheckedChange={v => updateCfg({ downloadPoster: v })} />
              <SwitchRow title="下载背景图 (fanart.jpg)" checked={activeNodeObj.config.downloadFanart !== false} onCheckedChange={v => updateCfg({ downloadFanart: v })} />
              <SwitchRow title="下载透明 Logo (clearlogo.png)" checked={activeNodeObj.config.downloadClearlogo !== false} onCheckedChange={v => updateCfg({ downloadClearlogo: v })} />
              <SwitchRow title="下载季海报 (seasonXX-poster.jpg)" checked={activeNodeObj.config.downloadSeasonPoster !== false} onCheckedChange={v => updateCfg({ downloadSeasonPoster: v })} />
              <SwitchRow title="下载单集剧照 (-thumb.jpg)" checked={activeNodeObj.config.downloadEpisodeThumb !== false} onCheckedChange={v => updateCfg({ downloadEpisodeThumb: v })} />
              <SwitchRow title="保留已有刮削不覆盖" checked={activeNodeObj.config.keepExisting !== false} onCheckedChange={v => updateCfg({ keepExisting: v })} />
            </div>
            <div className="rounded-lg border border-border bg-subtle px-3 py-2 text-[12px] text-muted-foreground">
              TMDB / Bangumi / Fanart.tv 密钥与代理请在「插件 → 媒体刮削」中统一管理。
            </div>
          </div>
        )}

        {activeNodeObj.type === 'metadata_complete' && (
          <div className="space-y-3">
            <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
              <KSelect
                value={activeNodeObj.config.source || 'tmdb'}
                onValueChange={v => updateCfg({ source: v })}
                options={[
                  { value: 'tmdb', label: 'TMDB' },
                  { value: 'bangumi', label: 'Bangumi' },
                  { value: 'hybrid', label: 'TMDB + Bangumi 联合' },
                ]}
              />
              <KSelect
                value={activeNodeObj.config.lang || 'zh-CN'}
                onValueChange={v => updateCfg({ lang: v })}
                options={[
                  { value: 'zh-CN', label: '简体中文' },
                  { value: 'zh-TW', label: '繁体中文' },
                  { value: 'ja-JP', label: '日文' },
                  { value: 'en-US', label: '英文' },
                ]}
              />
            </div>
            <div className="rounded-xl border border-border bg-card px-3.5 py-1">
              <SwitchRow title="仅补缺 NFO 文件" checked={activeNodeObj.config.fillNfo !== false} onCheckedChange={v => updateCfg({ fillNfo: v })} />
              <SwitchRow title="仅补缺海报 (poster.jpg)" checked={activeNodeObj.config.fillPoster !== false} onCheckedChange={v => updateCfg({ fillPoster: v })} />
              <SwitchRow title="仅补缺背景图 (fanart.jpg)" checked={Boolean(activeNodeObj.config.fillFanart)} onCheckedChange={v => updateCfg({ fillFanart: v })} />
              <SwitchRow title="仅补缺透明 Logo (clearlogo.png)" checked={activeNodeObj.config.fillClearlogo !== false} onCheckedChange={v => updateCfg({ fillClearlogo: v })} />
              <SwitchRow title="仅补缺季海报 (seasonXX-poster.jpg)" checked={activeNodeObj.config.fillSeasonPoster !== false} onCheckedChange={v => updateCfg({ fillSeasonPoster: v })} />
              <SwitchRow title="仅补缺单集剧照 (-thumb.jpg)" checked={activeNodeObj.config.fillEpisodeThumb !== false} onCheckedChange={v => updateCfg({ fillEpisodeThumb: v })} />
              <SwitchRow title="补齐已有 NFO 的占位标题与空简介" checked={activeNodeObj.config.fillMissingFields !== false} onCheckedChange={v => updateCfg({ fillMissingFields: v })} />
            </div>
          </div>
        )}

        {activeNodeObj.type === 'metadata_zh' && (
          <div className="space-y-3">
            <KSelect value={activeNodeObj.config.lang || 'zh-CN'} onValueChange={v => updateCfg({ lang: v })} options={[{ value: 'zh-CN', label: '简体中文 (zh-CN)' }, { value: 'zh-TW', label: '繁体中文 (zh-TW)' }]} />
            <div className="rounded-xl border border-border bg-card px-3.5 py-1">
              <SwitchRow title="汉化影片与单集标题（title）" checked={activeNodeObj.config.translateTitle !== false} onCheckedChange={v => updateCfg({ translateTitle: v })} />
              <SwitchRow title="汉化剧情简介（plot）" checked={activeNodeObj.config.translatePlot !== false} onCheckedChange={v => updateCfg({ translatePlot: v })} />
              <SwitchRow title="汉化英文类型标签（genre）" checked={activeNodeObj.config.translateGenre !== false} onCheckedChange={v => updateCfg({ translateGenre: v })} />
              <SwitchRow title="汉化宣传标语（tagline）" checked={activeNodeObj.config.translateTagline !== false} onCheckedChange={v => updateCfg({ translateTagline: v })} />
              <SwitchRow title="仅处理外文条目（含日文假名）" checked={activeNodeObj.config.onlyNonChinese !== false} onCheckedChange={v => updateCfg({ onlyNonChinese: v })} />
              <SwitchRow title="番剧缺中文时自动回退 Bangumi" checked={activeNodeObj.config.fallbackBangumi !== false} onCheckedChange={v => updateCfg({ fallbackBangumi: v })} />
              <SwitchRow title="启用 AI 翻译兜底（需在插件中配置密钥）" checked={Boolean(activeNodeObj.config.aiFallback)} onCheckedChange={v => updateCfg({ aiFallback: v })} />
            </div>
          </div>
        )}

        {activeNodeObj.type === 'media_refresh' && (
          <div className="space-y-3">
            <div className="grid grid-cols-2 gap-2">
              {Array.from(new Set([...serverNames, ...(Array.isArray(activeNodeObj.config.servers) ? activeNodeObj.config.servers : [])])).map(srv => {
                const list: string[] = Array.isArray(activeNodeObj.config.servers) ? activeNodeObj.config.servers : []
                const checked = list.includes(srv)
                return (
                  <label key={srv} className="flex h-9 cursor-pointer items-center gap-2 rounded-lg border border-border bg-card px-3 text-[12.5px]">
                    <KCheckbox
                      checked={checked}
                      onCheckedChange={() => updateCfg({ servers: checked ? list.filter(x => x !== srv) : [...list, srv] })}
                    />
                    <span className="truncate">{srv}</span>
                  </label>
                )
              })}
            </div>
            <KTabs
              fullWidth
              layoutId={`wfr-m-${activeNodeObj.id}`}
              value={activeNodeObj.config.mode || 'targeted'}
              onValueChange={v => updateCfg({ mode: v })}
              items={[
                { value: 'targeted', label: '定向目录' },
                { value: 'library', label: '刷新全库' },
              ]}
            />
            <div className="rounded-xl border border-border bg-card px-3.5 py-1">
              <SwitchRow
                title="仅在有变更时刷新"
                desc="本轮无新增、修改或删除时跳过空刷媒体库"
                checked={activeNodeObj.config.onlyOnChange !== false}
                onCheckedChange={v => updateCfg({ onlyOnChange: v })}
              />
            </div>
          </div>
        )}
      </div>
    )
  }

  return (
    <DialogPrimitive.Root open={taskModal.open} onOpenChange={v => { if (!v && !savingRef.current) requestCloseTaskModal() }}>
      <DialogPrimitive.Portal>
        <DialogPrimitive.Overlay className="fixed inset-0 z-[90] bg-slate-950/30 backdrop-blur-[2px] dark:bg-black/60" />
        <DialogPrimitive.Content
          aria-describedby={undefined}
          onPointerDownOutside={e => e.preventDefault()}
          onEscapeKeyDown={e => {
            if (savingRef.current) {
              e.preventDefault()
              return
            }
            if (discardConfirmOpen) {
              e.preventDefault()
              setDiscardConfirmOpen(false)
              setPendingNavRoute(null)
              return
            }
            if (document.querySelector('[data-state="open"][role="listbox"], [data-radix-popper-content-wrapper]')) {
              e.preventDefault()
              return
            }
            if (insertAt !== null || attachModNodeId !== null || jsonOpen) {
              e.preventDefault()
              return
            }
            if (picker) {
              e.preventDefault()
              setPicker(null)
              return
            }
            if (mobileInspectorOpen) {
              e.preventDefault()
              setMobileInspectorOpen(false)
              return
            }
            if (isDirty) {
              e.preventDefault()
              requestCloseTaskModal()
            }
          }}
          className="fixed inset-0 z-[91] flex items-center justify-center p-2 focus:outline-none sm:p-5"
        >
          <DialogPrimitive.Title className="sr-only">工作流任务编辑器</DialogPrimitive.Title>
          <div className="flex h-full w-full max-w-[1320px] flex-col overflow-hidden rounded-2xl border border-border bg-card shadow-2xl">
        {/* Top Bar */}
        <header className="flex h-14 shrink-0 items-center justify-between gap-3 border-b border-border bg-card px-3.5 sm:px-5">
          <div className="flex min-w-0 flex-1 items-center gap-2.5">
            <KButton variant="ghost" size="sm" onClick={requestCloseTaskModal}>
              <IconArrowLeft className="h-4 w-4" />
              <span className="hidden sm:inline">返回</span>
            </KButton>
            <div className="h-5 w-px bg-border" />
            <input
              value={draft.name}
              onChange={e => setDraft(d => ({ ...d, name: e.target.value }))}
              placeholder="输入工作流名称，例如：4K 电影自动入库"
              className="min-w-0 flex-1 rounded-lg bg-transparent px-2 py-1 text-[15px] font-semibold text-foreground placeholder:font-normal placeholder:text-muted-foreground/70 focus:bg-subtle focus:outline-none focus:ring-2 focus:ring-ring/30"
            />
            {isDirty && (
              <span className="shrink-0 rounded bg-[hsl(var(--warning-soft))] px-1.5 py-0.5 text-[11px] font-medium warning-text">
                未保存
              </span>
            )}
            <span className="hidden shrink-0 text-[12px] text-muted-foreground num lg:inline">
              {wf.nodes.length} 节点 · {totalModifiers} 挂件
            </span>
          </div>
          <div className="flex shrink-0 items-center gap-2">
            <div className="hidden items-center gap-1.5 sm:flex">
              <KSwitch checked={draft.enabled} onCheckedChange={v => setDraft(d => ({ ...d, enabled: v }))} aria-label="启用工作流" />
              <span className="text-[12.5px] text-muted-foreground">启用</span>
            </div>
            <KButton
              variant="outline"
              size="sm"
              onClick={() => {
                setJsonText(JSON.stringify({
                  name: draft.name,
                  enabled: draft.enabled,
                  scheduleMode: draft.scheduleMode,
                  scheduleText: draft.scheduleText,
                  cronExpr: draft.cronExpr,
                  mountCheck: draft.mountCheck,
                  mountFile: draft.mountFile,
                  workflow: wf,
                  filter: draft.filter,
                  safety: draft.safety,
                  ...(draft.pluginOverrides && Object.keys(draft.pluginOverrides).length > 0 ? { pluginOverrides: draft.pluginOverrides } : {}),
                }, null, 2))
                setJsonOpen(true)
              }}
            >
              <IconBraces className="h-3.5 w-3.5" />
              <span className="hidden sm:inline">JSON</span>
            </KButton>
            <KButton variant="primary" size="sm" disabled={saving} onClick={save}>
              {saving ? '保存中...' : '保存工作流'}
            </KButton>
          </div>
        </header>

        {/* Main Workspace: Vertical Pipeline Canvas + Focused Right Inspector */}
        <div className="grid min-h-0 flex-1 grid-cols-1 lg:grid-cols-[minmax(0,1fr)_380px]">
          {/* Vertical Dotted Canvas */}
          <div
            className="min-h-0 overflow-y-auto px-4 pt-6 pb-16 sm:px-8"
            style={{
              backgroundColor: 'hsl(var(--subtle))',
              backgroundImage: 'radial-gradient(hsl(var(--border)) 1px, transparent 1px)',
              backgroundSize: '20px 20px',
            }}
          >
            <div className="mx-auto flex max-w-[540px] flex-col items-center">
              {/* Trigger Node */}
              <button
                type="button"
                onClick={() => { setPicker(null); setSel({ kind: 'trigger' }); setMobileInspectorOpen(true) }}
                className={cn(
                  'flex w-full items-center gap-3.5 rounded-2xl border bg-card px-4 py-3.5 text-left shadow-sm transition-colors',
                  sel.kind === 'trigger'
                    ? 'border-primary ring-2 ring-primary/20'
                    : 'border-border hover:border-primary/45',
                )}
              >
                <span className={cn(
                  'grid h-9 w-9 shrink-0 place-items-center rounded-lg border transition-colors',
                  sel.kind === 'trigger'
                    ? 'border-primary/40 bg-primary-soft primary-text'
                    : 'border-border bg-subtle text-foreground/80',
                )}>
                  <IconTrigger className="h-[18px] w-[18px]" />
                </span>
                <div className="min-w-0 flex-1">
                  <div className="flex items-center gap-2">
                    <span className="text-[11px] font-semibold uppercase tracking-wide primary-text">触发起点</span>
                    <span className="text-[11.5px] text-muted-foreground">· {draft.scheduleMode === 'interval' ? '固定间隔' : draft.scheduleMode === 'cron' ? '定时计划' : draft.scheduleMode === 'watch' ? '实时监听' : 'Webhook'}</span>
                  </div>
                  <div className="mt-0.5 truncate text-[14.5px] font-semibold text-foreground">{draft.scheduleText || '点击设置触发时间'}</div>
                </div>
                <span className="shrink-0 text-[11.5px] text-muted-foreground">
                  {draft.filter.override || draft.safety.override ? '自定义策略' : '全局默认'}
                </span>
              </button>

              {/* First Connector + Insert Button */}
              <div className="flex flex-col items-center">
                <div className="h-4 w-px bg-border" />
                <button
                  type="button"
                  onClick={() => setInsertAt(0)}
                  title="在此处插入节点"
                  aria-label="在流程开头插入节点"
                  className="grid h-6 w-6 place-items-center rounded-full border border-border bg-card text-muted-foreground shadow-sm transition-colors hover:border-primary hover:bg-primary-soft hover:text-[var(--primary-text)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/45"
                >
                  <IconPlus className="h-3.5 w-3.5" />
                </button>
                <div className="h-4 w-px bg-border" />
              </div>

              {/* Empty Canvas Quick Templates */}
              {wf.nodes.length === 0 ? (
                <div className="soft-card w-full space-y-4 p-5 text-center">
                  <div>
                    <div className="text-[14.5px] font-semibold text-foreground">从场景模板快速开始，或点击上方 + 自由搭建</div>
                    <p className="mt-1 text-[12.5px] text-muted-foreground">每个节点自带输入/输出目录，下游默认承接上一步输出，规则直接挂载到节点下。</p>
                  </div>
                  <div className="surface-tray grid grid-cols-1 gap-1.5 text-left sm:grid-cols-3">
                    <button
                      type="button"
                      onClick={() => applyTemplate('strm')}
                      className="rounded-[12px] border border-border/75 bg-card p-3.5 shadow-[0_1px_2px_rgba(15,23,42,0.025)] transition-colors hover:border-primary/50 hover:bg-primary-soft/35"
                    >
                      <div className="text-[13px] font-semibold text-foreground">网盘 STRM 入库</div>
                      <div className="mt-1 text-[11.5px] text-muted-foreground">STRM (+元数据) → 刷新</div>
                    </button>
                    <button
                      type="button"
                      onClick={() => applyTemplate('sync_scrape')}
                      className="rounded-[12px] border border-border/75 bg-card p-3.5 shadow-[0_1px_2px_rgba(15,23,42,0.025)] transition-colors hover:border-primary/50 hover:bg-primary-soft/35"
                    >
                      <div className="text-[13px] font-semibold text-foreground">同步 + STRM + 刮削</div>
                      <div className="mt-1 text-[11.5px] text-muted-foreground">同步 → STRM → 刮削</div>
                    </button>
                    <button
                      type="button"
                      onClick={() => applyTemplate('complete_zh')}
                      className="rounded-[12px] border border-border/75 bg-card p-3.5 shadow-[0_1px_2px_rgba(15,23,42,0.025)] transition-colors hover:border-primary/50 hover:bg-primary-soft/35"
                    >
                      <div className="text-[13px] font-semibold text-foreground">补全 + 汉化</div>
                      <div className="mt-1 text-[11.5px] text-muted-foreground">补全 → 汉化 → 刷新</div>
                    </button>
                  </div>
                </div>
              ) : (
                wf.nodes.map((node, idx) => {
                  const def = defOf(node.type)
                  const isNodeSel = sel.kind === 'node' && sel.nodeId === node.id
                  const allowedMods = MODIFIERS_BY_NODE[node.type] || []
                  const brokenPrev = node.enabled && node.type !== 'media_refresh' && node.input?.mode === 'prev' && !hasUpstreamOutput(wf.nodes, idx)
                  return (
                    <React.Fragment key={node.id}>
                      <div
                        className={cn(
                          'relative w-full rounded-2xl border bg-card p-4 shadow-sm transition-colors',
                          isNodeSel
                            ? 'border-primary ring-2 ring-primary/20'
                            : brokenPrev
                              ? 'border-[hsl(var(--warning)/0.65)]'
                              : 'border-border hover:border-primary/45',
                          !node.enabled && 'opacity-60',
                        )}
                      >
                        <button
                          type="button"
                          aria-label={`选择节点 ${idx + 1}：${def.name}`}
                          aria-pressed={isNodeSel}
                          onClick={() => { setPicker(null); setSel({ kind: 'node', nodeId: node.id }); setMobileInspectorOpen(true) }}
                          className="absolute inset-0 z-0 rounded-2xl focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/45"
                        />
                        {/* Header */}
                        <div className="pointer-events-none relative z-10 flex items-center justify-between gap-2">
                          <div className="flex min-w-0 items-center gap-2.5">
                            <span className="grid h-5 w-5 shrink-0 place-items-center rounded-full bg-muted text-[11px] font-semibold text-foreground/80 ring-1 ring-border num">
                              {idx + 1}
                            </span>
                            <span className={cn(
                              'grid h-8 w-8 shrink-0 place-items-center rounded-lg border transition-colors',
                              isNodeSel
                                ? 'border-primary/40 bg-primary-soft primary-text'
                                : 'border-border bg-subtle text-foreground/80',
                            )}>
                              <NodeIcon type={node.type} className="h-[18px] w-[18px]" />
                            </span>
                            <span className="truncate text-[14.5px] font-semibold text-foreground">{def.name}</span>
                            {brokenPrev && (
                              <span className="shrink-0 rounded border border-[hsl(var(--warning)/0.45)] bg-[hsl(var(--warning-soft))] px-1.5 py-0.5 text-[10.5px] font-medium warning-text">
                                待设输入
                              </span>
                            )}
                          </div>
                          <div className="pointer-events-auto flex shrink-0 items-center gap-1">
                            <button
                              type="button"
                              disabled={idx === 0}
                              onClick={() => moveNode(idx, -1)}
                              className="grid h-6 w-6 place-items-center rounded text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-25"
                              title="上移"
                              aria-label={`上移节点 ${def.name}`}
                            >
                              <IconArrowUp className="h-3.5 w-3.5" />
                            </button>
                            <button
                              type="button"
                              disabled={idx === wf.nodes.length - 1}
                              onClick={() => moveNode(idx, 1)}
                              className="grid h-6 w-6 place-items-center rounded text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-25"
                              title="下移"
                              aria-label={`下移节点 ${def.name}`}
                            >
                              <IconArrowDown className="h-3.5 w-3.5" />
                            </button>
                            <KSwitch
                              aria-label={`启用或停用节点 ${def.name}`}
                              checked={node.enabled}
                              onCheckedChange={v => updateNode(node.id, n => ({ ...n, enabled: v }))}
                            />
                          </div>
                        </div>

                        {/* Flow I/O summary bar */}
                        <div className="pointer-events-none relative z-10 mt-3 flex flex-wrap items-center gap-1.5 rounded-xl bg-subtle px-3 py-2 text-[12px] text-muted-foreground">
                          {node.type === 'media_refresh' ? (
                            <span className="truncate">
                              通知：<strong className="font-medium text-foreground">{(Array.isArray(node.config.servers) && node.config.servers.length ? node.config.servers.join('、') : '未选择服务器')}</strong>（{node.config.mode === 'library' ? '刷新全库' : '定向目录'}）
                            </span>
                          ) : node.type === 'metadata_complete' || node.type === 'metadata_zh' ? (
                            <span className="truncate font-mono text-[11.5px] text-foreground/85">
                              {describeEndpoint(node.input, '未设置目录')}（原地处理）
                            </span>
                          ) : (
                            <>
                              <span className={cn('truncate font-mono text-[11.5px]', brokenPrev ? 'warning-text font-medium' : 'text-foreground/85')}>
                                {brokenPrev ? '上游缺失，请指定目录' : describeEndpoint(node.input)}
                              </span>
                              <IconArrowRight className="h-3 w-3 shrink-0 text-muted-foreground/80" />
                              <span className="truncate font-mono text-[11.5px] text-foreground/85">{describeEndpoint(node.output)}</span>
                            </>
                          )}
                        </div>

                        {/* Inline Modifiers (no more separate left group!) */}
                        {allowedMods.length > 0 && (
                          <div className="pointer-events-none relative z-10 mt-3 flex flex-wrap items-center gap-1.5 border-t border-border/60 pt-2.5">
                            {(node.modifiers || []).map(m => {
                              const mDef = defOf(m.type)
                              const isModSel = sel.kind === 'mod' && sel.modId === m.id
                              return (
                                <button
                                  key={m.id}
                                  type="button"
                                  onClick={() => { setPicker(null); setSel({ kind: 'mod', nodeId: node.id, modId: m.id }); setMobileInspectorOpen(true) }}
                                  className={cn(
                                    'pointer-events-auto inline-flex items-center gap-1 rounded-md border px-2 py-0.5 text-[11.5px] font-medium transition-colors',
                                    isModSel
                                      ? 'border-primary bg-primary-soft primary-text'
                                      : m.enabled
                                        ? 'border-border bg-subtle text-foreground/85 hover:border-primary/45'
                                        : 'border-border bg-muted/40 text-muted-foreground opacity-60 line-through',
                                  )}
                                >
                                  <NodeIcon type={m.type} className="h-3 w-3" />
                                  <span>{mDef.short}</span>
                                </button>
                              )
                            })}
                            <button
                              type="button"
                              onClick={() => setAttachModNodeId(node.id)}
                              className="pointer-events-auto inline-flex items-center gap-1 rounded-md border border-dashed border-border px-2 py-0.5 text-[11.5px] font-medium text-muted-foreground hover:border-primary/50 hover:text-foreground"
                            >
                              <IconPlus className="h-3 w-3" /> 挂载规则
                            </button>
                          </div>
                        )}
                      </div>

                      {/* Connector & Insert Button */}
                      <div className="flex flex-col items-center">
                        <div className="h-3.5 w-px bg-border" />
                        <button
                          type="button"
                          onClick={() => setInsertAt(idx + 1)}
                          title="在此处插入节点"
                          aria-label={`在节点 ${idx + 1} 之后插入节点`}
                          className="grid h-6 w-6 place-items-center rounded-full border border-border bg-card text-muted-foreground shadow-sm transition-colors hover:border-primary hover:bg-primary-soft hover:text-[var(--primary-text)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/45"
                        >
                          <IconPlus className="h-3.5 w-3.5" />
                        </button>
                        {idx < wf.nodes.length - 1 && <div className="h-3.5 w-px bg-border" />}
                      </div>
                    </React.Fragment>
                  )
                })
              )}

              {wf.nodes.length > 0 && (
                <div className="mt-2 text-[11.5px] text-muted-foreground">流程结束 · 点击任意节点或挂件在右侧调整参数</div>
              )}
            </div>
          </div>

          {/* Desktop Right Inspector */}
          <aside className="hidden min-h-0 overflow-y-auto border-l border-border bg-card p-5 lg:block">
            {renderInspectorContent()}
          </aside>
        </div>

        {/* Mobile Inspector Overlay Drawer */}
        {mobileInspectorOpen && (
          <div
            className="fixed inset-0 z-[105] flex flex-col justify-end bg-slate-950/35 dark:bg-black/60 lg:hidden"
            onClick={() => setMobileInspectorOpen(false)}
          >
            <div
              ref={mobileDrawerRef}
              tabIndex={-1}
              role="dialog"
              aria-modal="true"
              aria-label="节点参数配置"
              className="max-h-[82dvh] overflow-y-auto rounded-t-2xl border-t border-border bg-card p-5 shadow-2xl focus:outline-none"
              onClick={e => e.stopPropagation()}
            >
              <div className="mb-3 flex items-center justify-between">
                <span className="text-[13px] font-semibold text-muted-foreground">节点参数配置</span>
                <button
                  type="button"
                  aria-label="关闭参数面板"
                  onClick={() => setMobileInspectorOpen(false)}
                  className="grid h-7 w-7 place-items-center rounded-lg text-muted-foreground hover:bg-muted"
                >
                  <IconClose className="h-4 w-4" />
                </button>
              </div>
              <div className="mb-3 sm:hidden">
                <SwitchRow title="启用此工作流" checked={draft.enabled} onCheckedChange={v => setDraft(d => ({ ...d, enabled: v }))} />
              </div>
              {renderInspectorContent()}
            </div>
          </div>
        )}
      </div>

      {/* Insert Action Node Picker Dialog */}
      <KDialog
        open={insertAt !== null}
        onOpenChange={v => !v && setInsertAt(null)}
        title="插入动作节点"
        className="!w-[min(520px,calc(100vw-24px))]"
      >
        <div className="grid grid-cols-1 gap-2.5 p-5 sm:grid-cols-2">
          {ACTION_NODE_TYPES.map(type => {
            const def = defOf(type)
            return (
              <button
                key={type}
                type="button"
                onClick={() => insertAt !== null && insertNode(type, insertAt)}
                className="flex items-start gap-3 rounded-xl border border-border bg-card p-3 text-left transition-colors hover:border-primary/45 hover:bg-subtle"
              >
                <span className="grid h-8 w-8 shrink-0 place-items-center rounded-lg border border-border bg-subtle text-foreground/80">
                  <NodeIcon type={type} className="h-4 w-4" />
                </span>
                <div className="min-w-0">
                  <div className="text-[13.5px] font-semibold text-foreground">{def.name}</div>
                  <p className="mt-0.5 line-clamp-2 text-[11.5px] text-muted-foreground">{def.desc}</p>
                </div>
              </button>
            )
          })}
        </div>
      </KDialog>

      {/* Attach Modifier Picker Dialog */}
      <KDialog
        open={attachModNodeId !== null}
        onOpenChange={v => !v && setAttachModNodeId(null)}
        title="挂载规则与附属能力"
        className="!w-[min(520px,calc(100vw-24px))]"
      >
        <div className="grid grid-cols-1 gap-2.5 p-5 sm:grid-cols-2">
          {(() => {
            const node = wf.nodes.find(n => n.id === attachModNodeId)
            const list = node ? MODIFIERS_BY_NODE[node.type] || [] : []
            return list.map(type => {
              const def = defOf(type)
              const added = Boolean(node?.modifiers?.some(m => m.type === type))
              return (
                <button
                  key={type}
                  type="button"
                  onClick={() => attachModNodeId && attachModifier(attachModNodeId, type)}
                  className={cn(
                    'flex items-start gap-3 rounded-xl border p-3 text-left transition-colors',
                    added ? 'border-primary/40 bg-primary-soft/35' : 'border-border bg-card hover:border-primary/45 hover:bg-subtle',
                  )}
                >
                  <span className="grid h-8 w-8 shrink-0 place-items-center rounded-lg bg-muted text-foreground/80">
                    <NodeIcon type={type} className="h-4 w-4" />
                  </span>
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center justify-between gap-2">
                      <span className="text-[13px] font-semibold text-foreground">{def.name}</span>
                      <span className="text-[11px] primary-text">{added ? '已挂载' : '+ 挂载'}</span>
                    </div>
                    <p className="mt-0.5 line-clamp-2 text-[11.5px] text-muted-foreground">{def.desc}</p>
                  </div>
                </button>
              )
            })
          })()}
        </div>
      </KDialog>

      {/* Workflow JSON v2 Export / Import Dialog */}
      <KDialog
        open={jsonOpen}
        onOpenChange={setJsonOpen}
        title="Workflow JSON v2（导出 / 导入）"
        className="!w-[min(600px,calc(100vw-24px))]"
        footer={
          <>
            <KButton variant="outline" size="sm" onClick={() => void copyText(jsonText, '已复制 Workflow JSON v2')}>
              <IconCopy className="h-3.5 w-3.5" /> 复制 JSON
            </KButton>
            <div className="flex items-center gap-2">
              <KButton variant="outline" size="sm" onClick={() => setJsonOpen(false)}>关闭</KButton>
              <KButton
                variant="primary"
                size="sm"
                onClick={() => {
                  try {
                    const obj = JSON.parse(jsonText)
                    if (!obj || typeof obj !== 'object' || Array.isArray(obj)) throw new Error('顶层必须是 JSON 对象')
                    if (obj.scheduleMode !== undefined && !['interval', 'cron', 'watch', 'webhook'].includes(obj.scheduleMode)) {
                      throw new Error(`不支持的 scheduleMode：${String(obj.scheduleMode)}`)
                    }
                    let nextWfNodes: WorkflowNode[] | null = null
                    const rawWf = obj.workflow ?? (obj.nodes !== undefined ? { version: 2, nodes: obj.nodes } : undefined)
                    if (rawWf !== undefined) {
                      if (!rawWf || typeof rawWf !== 'object' || Array.isArray(rawWf)) throw new Error('workflow 字段必须是对象')
                      if (rawWf.version !== undefined && rawWf.version !== 2) throw new Error(`不支持的 workflow.version: ${rawWf.version}（仅支持 2）`)
                      if (!Array.isArray(rawWf.nodes)) throw new Error('workflow.nodes 必须是数组')
                      const seenNodeIds = new Set<string>()
                      for (let i = 0; i < rawWf.nodes.length; i++) {
                        const n = rawWf.nodes[i]
                        if (!n || typeof n !== 'object' || Array.isArray(n)) throw new Error(`节点 #${i + 1} 必须是对象`)
                        if (!ACTION_NODE_TYPES.includes(n.type)) throw new Error(`节点 #${i + 1} 类型非法：${String(n.type)}`)
                        if (typeof n.id === 'string' && n.id.trim()) {
                          if (seenNodeIds.has(n.id)) throw new Error(`节点 #${i + 1} 存在重复 id：${n.id}`)
                          seenNodeIds.add(n.id)
                        }
                        for (const key of ['input', 'output'] as const) {
                          if (n[key] !== undefined && n[key] !== null) {
                            if (typeof n[key] !== 'object' || Array.isArray(n[key])) {
                              throw new Error(`节点 #${i + 1} 的 ${key} 必须是对象`)
                            }
                            const m = n[key].mode
                            if (m === undefined) {
                              if (n[key].storageId || n[key].path) {
                                n[key].mode = 'explicit'
                              } else {
                                throw new Error(`节点 #${i + 1} 的 ${key} 缺少 mode 或路径`)
                              }
                            } else if (m !== 'explicit' && m !== 'prev') {
                              throw new Error(`节点 #${i + 1} 的 ${key}.mode 非法：${String(m)}`)
                            }
                            if (key === 'output' && (n.type === 'file_sync' || n.type === 'strm_gen') && n[key].mode === 'prev') {
                              throw new Error(`节点 #${i + 1}（${n.type}）的 output.mode 不能为 prev`)
                            }
                          }
                        }
                        if (n.enabled !== false) {
                          if (['file_sync', 'strm_gen', 'metadata_scrape', 'metadata_complete', 'metadata_zh'].includes(n.type) && n.input == null) {
                            throw new Error(`节点 #${i + 1}（${n.type}）缺少 input 目录配置`)
                          }
                          if (['file_sync', 'strm_gen', 'metadata_scrape'].includes(n.type) && n.output == null) {
                            throw new Error(`节点 #${i + 1}（${n.type}）缺少 output 目录配置`)
                          }
                        }
                        if (n.config !== undefined && !isPlainObject(n.config)) {
                          throw new Error(`节点 #${i + 1}（${n.type}）的 config 必须是对象`)
                        }
                        if (n.modifiers !== undefined) {
                          if (!Array.isArray(n.modifiers)) throw new Error(`节点 #${i + 1} 的 modifiers 必须是数组`)
                          const allowed = MODIFIERS_BY_NODE[n.type as TaskModuleType] || []
                          const seenModTypes = new Set<string>()
                          for (const mod of n.modifiers) {
                            if (!mod || typeof mod !== 'object' || !allowed.includes(mod.type)) {
                              throw new Error(`节点 #${i + 1}（${n.type}）不支持挂件：${String(mod?.type)}`)
                            }
                            if (mod.config !== undefined && !isPlainObject(mod.config)) {
                              throw new Error(`节点 #${i + 1}（${n.type}）的挂件 ${mod.type} config 必须是对象`)
                            }
                            if (seenModTypes.has(mod.type)) {
                              throw new Error(`节点 #${i + 1}（${n.type}）存在重复挂件类型：${String(mod.type)}`)
                            }
                            seenModTypes.add(mod.type)
                          }
                        }
                      }
                      nextWfNodes = normalizeHeadNode(normalizeWorkflowFromTask({ workflow: { version: 2, nodes: rawWf.nodes } }).nodes).nodes
                    }
                    const nextMode = (obj.scheduleMode || draft.scheduleMode) as ScheduleMode
                    const nextCron = nextMode === 'watch' || nextMode === 'webhook'
                      ? ''
                      : (typeof obj.cronExpr === 'string' ? obj.cronExpr : draft.cronExpr)
                    const schedChanged = nextMode !== draft.scheduleMode || nextCron !== draft.cronExpr
                    const rawSchedText = typeof obj.scheduleText === 'string' ? obj.scheduleText.trim() : ''
                    const nextSchedText =
                      nextMode === 'watch' || nextMode === 'webhook' || (schedChanged && (!rawSchedText || rawSchedText === draft.scheduleText))
                        ? deriveScheduleText(nextMode, nextCron)
                        : (rawSchedText || deriveScheduleText(nextMode, nextCron))
                    const safeFilter = isPlainObject(obj.filter)
                      ? {
                          ...obj.filter,
                          ...(obj.filter.exts !== undefined ? { exts: normalizeStringList(obj.filter.exts) } : {}),
                          ...(obj.filter.skipKeywords !== undefined ? { skipKeywords: normalizeStringList(obj.filter.skipKeywords) } : {}),
                        }
                      : null
                    const safeSafety = isPlainObject(obj.safety) ? obj.safety : null
                    const safePluginOverrides = isPlainObject(obj.pluginOverrides) ? obj.pluginOverrides : null
                    if (nextWfNodes !== null) {
                      setWf({ version: 2, nodes: nextWfNodes })
                      setSel(nextWfNodes[0] ? { kind: 'node', nodeId: nextWfNodes[0].id } : { kind: 'trigger' })
                    }
                    setDraft(d => ({
                      ...d,
                      ...(typeof obj.name === 'string' ? { name: obj.name } : {}),
                      ...(typeof obj.enabled === 'boolean' ? { enabled: obj.enabled } : {}),
                      scheduleMode: nextMode,
                      scheduleText: nextSchedText,
                      cronExpr: nextCron,
                      ...(typeof obj.mountCheck === 'boolean' ? { mountCheck: obj.mountCheck } : {}),
                      ...(typeof obj.mountFile === 'string' ? { mountFile: obj.mountFile } : {}),
                      ...(safeFilter ? { filter: { ...d.filter, ...safeFilter } } : {}),
                      ...(safeSafety ? { safety: { ...d.safety, ...safeSafety } } : {}),
                      ...(safePluginOverrides ? { pluginOverrides: safePluginOverrides } : {}),
                    }))
                    if (nextMode === 'cron' && nextCron) {
                      const parsed = parseStandardCron(nextCron)
                      if (parsed.ok) {
                        setCronDay(parsed.day)
                        setCronTime(parsed.time)
                        setAdvCron(false)
                      } else {
                        setAdvCron(true)
                      }
                    } else if (nextMode !== 'cron') {
                      setAdvCron(false)
                    }
                    setJsonOpen(false)
                    toast.success('已应用 Workflow JSON v2 到当前画布')
                  } catch (e: any) {
                    toast.error(`导入失败：${e.message}`)
                  }
                }}
              >
                应用到画布
              </KButton>
            </div>
          </>
        }
      >
        <div className="min-h-0 flex-1 space-y-2.5 overflow-y-auto p-5">
          <p className="text-[12.5px] text-muted-foreground">
            与 MCP <code className="rounded bg-muted px-1 py-0.5 font-mono text-[11.5px] text-foreground">pipeline_create</code> 及 <code className="rounded bg-muted px-1 py-0.5 font-mono text-[11.5px] text-foreground">workflow_schema</code> 1:1 同构，可复制给 AI 直接编排或粘贴导入。
          </p>
          <textarea
            value={jsonText}
            onChange={e => setJsonText(e.target.value)}
            className="min-h-[300px] w-full rounded-xl border border-input bg-subtle p-3 font-mono text-[12px] leading-relaxed focus:border-primary focus:outline-none focus-visible:ring-2 focus-visible:ring-ring/25"
            spellCheck={false}
          />
        </div>
      </KDialog>
      <ConfirmModal
        open={discardConfirmOpen}
        title="放弃未保存的修改？"
        desc="当前工作流存在未保存的更改，确定放弃并关闭吗？"
        confirmText="放弃并关闭"
        danger
        onCancel={() => { setDiscardConfirmOpen(false); setPendingNavRoute(null) }}
        onConfirm={() => {
          const nextRoute = pendingNavRoute
          setDiscardConfirmOpen(false)
          setPendingNavRoute(null)
          closeTaskModal()
          if (nextRoute) setRoute(nextRoute)
        }}
      />
        </DialogPrimitive.Content>
      </DialogPrimitive.Portal>
    </DialogPrimitive.Root>
  )
}
