import React, { useEffect, useState } from 'react'
import * as DialogPrimitive from '@radix-ui/react-dialog'
import { IconArrowLeft, IconBraces, IconClose } from '@/components/icons/AppIcons'
import { toast } from 'sonner'
import {
  MODULE_CATALOG,
  makeDefaultTask,
  mergeRuntimeTaskStats,
  normalizePipeline,
  normalizeWorkflowFromTask,
  projectTaskFromWorkflow,
  useApp,
  type ModuleDef,
  type TaskItem,
  type TaskModuleType,
  type WorkflowEndpoint,
  type WorkflowModifier,
  type WorkflowNode,
  type WorkflowSpec,
} from '@/data/store'
import { api } from '@/lib/api'
import { ConfirmModal, KButton, KSwitch, SwitchRow } from '@/components/kit/KitPrimitives'
import { splitRegexTerms } from '@/lib/utils'
import {
  buildCronFromSimple,
  hasUpstreamOutput,
  isValidCron5,
  makeModId,
  makeNodeId,
  parseStandardCron,
  resolveEffectiveOutput,
  type Selection,
} from './tasks/workflowUtils'
import { TriggerInspector } from './tasks/TriggerInspector'
import { ModifierInspector } from './tasks/ModifierInspector'
import { ActionNodeInspector } from './tasks/ActionNodeInspector'
import { WorkflowCanvas } from './tasks/WorkflowCanvas'
import { WorkflowPickerDialogs } from './tasks/WorkflowPickerDialogs'
import { WorkflowJsonDialog } from './tasks/WorkflowJsonDialog'

export function TaskModal() {
  const {
    taskModal,
    closeTaskModal,
    storages,
    tasks,
    mediaServers,
    setTasks,
    setRoute,
    setSettingsTab,
    moduleCatalog,
    mediaWarp,
    systemSettings,
    storageName,
  } = useApp()

  const serverNames = mediaServers.map(s => s.name)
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
  const [saving, setSaving] = useState(false)
  const savingRef = React.useRef(false)
  const mountedRef = React.useRef(true)
  const draftRef = React.useRef<TaskItem>(draft)
  const wfRef = React.useRef<WorkflowSpec>(wf)
  draftRef.current = draft
  wfRef.current = wf
  const initialSnapRef = React.useRef('')
  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
    }
  }, [])
  const [discardConfirmOpen, setDiscardConfirmOpen] = useState(false)
  const [pendingNavRoute, setPendingNavRoute] = useState<{ route: 'settings'; settingsTab?: string } | null>(null)
  const mobileDrawerRef = React.useRef<HTMLDivElement | null>(null)
  const [jsonOpen, setJsonOpen] = useState(false)
  const [jsonText, setJsonText] = useState('')
  const [customRenameSample, setCustomRenameSample] = useState('')
  const selModKey = sel.kind === 'mod' ? `${sel.nodeId}:${sel.modId}` : sel.kind
  useEffect(() => {
    setCustomRenameSample('')
  }, [selModKey])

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
  const defStorageIdRef = React.useRef(defStorageId)
  defStorageIdRef.current = defStorageId
  const editingRef = React.useRef(taskModal.editing)
  const presetRef = React.useRef(taskModal.preset)
  editingRef.current = taskModal.editing
  presetRef.current = taskModal.preset
  const editingKey = taskModal.editing?.id ?? ''
  const presetKey = taskModal.preset ? `${taskModal.preset.srcStorage}|${taskModal.preset.srcPath}` : ''

  useEffect(() => {
    if (!taskModal.open) {
      initialSnapRef.current = ''
      setPendingNavRoute(null)
      setDiscardConfirmOpen(false)
      return
    }
    setInsertAt(null)
    setAttachModNodeId(null)
    setAdvOverrideOpen(false)
    setMobileInspectorOpen(false)
    setJsonOpen(false)
    setJsonText('')
    setCustomRenameSample('')
    setDiscardConfirmOpen(false)
    setPendingNavRoute(null)

    const curEditing = editingRef.current
    const curPreset = presetRef.current
    const curDefStorageId = defStorageIdRef.current

    if (curEditing) {
      const next = normalizePipeline(JSON.parse(JSON.stringify(curEditing)))
      const rawWf = normalizeWorkflowFromTask(next)
      const nextWf = { ...rawWf, nodes: normalizeHeadNode(rawWf.nodes).nodes }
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
      draftRef.current = next
      wfRef.current = nextWf
      setDraft(next)
      setWf(nextWf)
      setSel(nextWf.nodes.length > 0 ? { kind: 'node', nodeId: nextWf.nodes[0].id } : { kind: 'trigger' })
      setCronDay(initDay)
      setCronTime(initTime)
      setAdvCron(initAdv)
      initialSnapRef.current = buildTaskDirtySig(next, nextWf, initDay, initTime, initAdv)
    } else {
      const next = makeDefaultTask(curPreset, curDefStorageId)
      draftRef.current = next
      setDraft(next)
      let nextWf: WorkflowSpec
      if (curPreset) {
        const strmNode: WorkflowNode = {
          id: makeNodeId('strm_gen'),
          type: 'strm_gen',
          enabled: true,
          input: { mode: 'explicit', storageId: curPreset.srcStorage, path: curPreset.srcPath },
          output: { mode: 'explicit', storageId: curDefStorageId, path: String(systemSettings.strmRootDir || '/strm') },
          config: { ...defOf('strm_gen').defaultConfig },
          modifiers: [
            { id: makeModId('sidecar_sync'), type: 'sidecar_sync', enabled: true, config: { ...defOf('sidecar_sync').defaultConfig } },
          ],
        }
        nextWf = { version: 2, nodes: [strmNode] }
        wfRef.current = nextWf
        setWf(nextWf)
        setSel({ kind: 'node', nodeId: strmNode.id })
      } else {
        nextWf = { version: 2, nodes: [] }
        wfRef.current = nextWf
        setWf(nextWf)
        setSel({ kind: 'trigger' })
      }
      setCronDay('每天')
      setCronTime('03:17')
      setAdvCron(false)
      initialSnapRef.current = buildTaskDirtySig(next, nextWf, '每天', '03:17', false)
    }
  }, [taskModal.open, editingKey, presetKey])

  const prevStoragesLenRef = React.useRef(storages.length)

  useEffect(() => {
    const prevLen = prevStoragesLenRef.current
    prevStoragesLenRef.current = storages.length
    if (prevLen !== 0 || storages.length === 0 || !taskModal.open || editingRef.current) return
    const firstId = storages[0].id
    if (firstId === 'local-default') return
    const curDraft = draftRef.current
    const curWf = wfRef.current
    const hasPlaceholder =
      curDraft.srcStorage === 'local-default' ||
      curDraft.dstStorage === 'local-default' ||
      curWf.nodes.some(n => n.input?.storageId === 'local-default' || n.output?.storageId === 'local-default')
    if (!hasPlaceholder) return
    const wasClean = initialSnapRef.current !== '' && buildTaskDirtySig(curDraft, curWf, cronDay, cronTime, advCron) === initialSnapRef.current
    const nextDraft: TaskItem = {
      ...curDraft,
      srcStorage: curDraft.srcStorage === 'local-default' ? firstId : curDraft.srcStorage,
      dstStorage: curDraft.dstStorage === 'local-default' ? firstId : curDraft.dstStorage,
    }
    const nextWf: WorkflowSpec = {
      ...curWf,
      nodes: curWf.nodes.map(n => ({
        ...n,
        ...(n.input?.storageId === 'local-default' ? { input: { ...n.input, storageId: firstId } } : {}),
        ...(n.output?.storageId === 'local-default' ? { output: { ...n.output, storageId: firstId } } : {}),
      })),
    }
    draftRef.current = nextDraft
    wfRef.current = nextWf
    setDraft(nextDraft)
    setWf(nextWf)
    if (wasClean) {
      initialSnapRef.current = buildTaskDirtySig(nextDraft, nextWf, cronDay, cronTime, advCron)
    }
  }, [storages])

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
    const baseStrmRoot = String(systemSettings.strmRootDir || '/strm').replace(/\/+$/, '') || '/strm'
    const base: WorkflowNode = {
      id: makeNodeId(type),
      type,
      enabled: true,
      config: JSON.parse(JSON.stringify(def.defaultConfig || {})),
      modifiers: [],
    }
    if (type === 'file_sync') {
      base.input = canPrev ? { mode: 'prev' } : { mode: 'explicit', storageId: defStorageId, path: '/媒体下载/新片' }
      base.output = { mode: 'explicit', storageId: defStorageId, path: '/影视归档' }
    } else if (type === 'strm_gen') {
      base.input = canPrev ? { mode: 'prev' } : { mode: 'explicit', storageId: defStorageId, path: '/电影' }
      base.output = { mode: 'explicit', storageId: defStorageId, path: `${baseStrmRoot}/电影` }
    } else if (type === 'metadata_scrape') {
      base.input = canPrev ? { mode: 'prev' } : { mode: 'explicit', storageId: defStorageId, path: '/电影' }
      base.output = canPrev ? { mode: 'prev' } : { mode: 'explicit', storageId: defStorageId, path: `${baseStrmRoot}/电影` }
    } else if (type === 'metadata_complete' || type === 'metadata_zh') {
      base.input = canPrev ? { mode: 'prev' } : { mode: 'explicit', storageId: defStorageId, path: `${baseStrmRoot}/电影` }
      base.output = { mode: 'prev' }
    } else if (type === 'media_refresh') {
      base.input = { mode: 'prev' }
      base.config.servers = mediaServers.length > 0 ? [mediaServers[0].name] : []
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
    setSel({ kind: 'node', nodeId: node.id })
    setMobileInspectorOpen(true)
    toast.success(`已插入「${defOf(type).name}」步骤`)
  }

  const applyTemplate = (kind: 'strm' | 'sync_scrape' | 'complete_zh') => {
    let nodes: WorkflowNode[] = []
    const baseStrmRoot = String(systemSettings.strmRootDir || '/strm').replace(/\/+$/, '') || '/strm'
    if (kind === 'strm') {
      nodes = [
        {
          id: makeNodeId('strm_gen'),
          type: 'strm_gen',
          enabled: true,
          input: { mode: 'explicit', storageId: defStorageId, path: '/电影' },
          output: { mode: 'explicit', storageId: defStorageId, path: `${baseStrmRoot}/电影` },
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
          config: { mode: 'targeted', servers: mediaServers.length > 0 ? [mediaServers[0].name] : [] },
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
          output: { mode: 'explicit', storageId: defStorageId, path: `${baseStrmRoot}/电影` },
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
          input: { mode: 'explicit', storageId: defStorageId, path: `${baseStrmRoot}/电影` },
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
          config: { mode: 'targeted', servers: mediaServers.length > 0 ? [mediaServers[0].name] : [] },
          modifiers: [],
        },
      ]
    }
    setWf({ version: 2, nodes })
    setSel({ kind: 'node', nodeId: nodes[0].id })
    toast.success('已展开场景工作流，点击任意步骤即可调参')
  }

  const normalizeHeadNode = (nodes: WorkflowNode[], inheritedOut?: WorkflowEndpoint | null): { nodes: WorkflowNode[]; changed: boolean; notified: 'inherited' | 'cleared' | null } => {
    if (nodes.length === 0) return { nodes, changed: false, notified: null }
    let notified: 'inherited' | 'cleared' | null = null
    let changed = false
    const next = nodes.map((n, i) => {
      if (n.type === 'media_refresh') return n
      if (hasUpstreamOutput(nodes, i)) return n
      const needExplicitIn = n.input?.mode === 'prev'
      const needExplicitOut = n.type === 'metadata_scrape' && n.output?.mode === 'prev'
      if (!needExplicitIn && !needExplicitOut) return n
      changed = true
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
    return { nodes: next, changed, notified }
  }

  const moveNode = (idx: number, delta: -1 | 1) => {
    const t = idx + delta
    if (t < 0 || t >= wf.nodes.length) return
    const next = [...wf.nodes]
    const [item] = next.splice(idx, 1)
    next.splice(t, 0, item)
    const { nodes: patched, notified } = normalizeHeadNode(next)
    setWf({ version: 2, nodes: patched })
    if (notified === 'cleared') toast.info('已调整步骤顺序，请为首个步骤指定输入目录')
  }

  const removeNode = (nodeId: string) => {
    const idx = wf.nodes.findIndex(n => n.id === nodeId)
    if (idx < 0) return
    const inheritedOut = resolveEffectiveOutput(wf.nodes, idx)
    const remaining = wf.nodes.filter(n => n.id !== nodeId)
    const { nodes: patched, notified } = normalizeHeadNode(remaining, inheritedOut)
    setWf({ version: 2, nodes: patched })
    if (notified === 'inherited') toast.info('已删除步骤，后续已自动承接上一步目录，请核对')
    else if (notified === 'cleared') toast.info('已删除首个步骤，请手动为后续步骤指定输入目录')
    if (sel.kind !== 'trigger' && sel.nodeId === nodeId) setSel({ kind: 'trigger' })
  }

  const updateNode = (nodeId: string, fn: (n: WorkflowNode) => WorkflowNode) => {
    setWf(prev => ({ version: 2, nodes: prev.nodes.map(n => (n.id === nodeId ? fn(n) : n)) }))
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
    if (sel.kind === 'mod' && sel.modId === modId) setSel({ kind: 'node', nodeId })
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
    return `${storageName(ep.storageId || '')} ${ep.path || '/'}`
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
      failWith('请至少添加并启用一个工作流步骤')
      return
    }
    let nextDraftSched = { scheduleText: draft.scheduleText, cronExpr: draft.cronExpr }
    if (draft.scheduleMode === 'cron') {
      if (advCron) {
        if (!isValidCron5(draft.cronExpr)) {
          failWith('Cron 表达式格式有误（需为合法的 5 段表达式）', { kind: 'trigger' })
          return
        }
      } else {
        const built = buildCronFromSimple(cronDay, cronTime)
        if (!built.ok) {
          failWith('定时执行时间格式有误，请输入 HH:MM（如 03:17）', { kind: 'trigger' })
          return
        }
        nextDraftSched = { scheduleText: built.scheduleText, cronExpr: built.cronExpr }
        setCronTime(built.normTime)
        setDraft(d => ({ ...d, ...nextDraftSched }))
      }
    }
    if (draft.filter.override && draft.filter.ignoreRegex.trim()) {
      try { new RegExp(draft.filter.ignoreRegex.trim()) } catch {
        failWith('排除路径正则表达式语法有误', { kind: 'trigger' }, true)
        return
      }
    }
    for (let i = 0; i < wf.nodes.length; i++) {
      const n = wf.nodes[i]
      if (!n.enabled) continue
      const def = defOf(n.type)
      if (n.type !== 'media_refresh') {
        if (n.input?.mode === 'prev' && !hasUpstreamOutput(wf.nodes, i)) {
          failWith(`步骤「${def.name}」前置暂无有效输出，请改为「指定目录」`, { kind: 'node', nodeId: n.id })
          return
        }
        if (n.input?.mode !== 'prev' && (!n.input?.storageId || !(n.input?.path || '').trim())) {
          failWith(`请为步骤「${def.name}」选择输入存储与目录`, { kind: 'node', nodeId: n.id })
          return
        }
      }
      if ((n.type === 'file_sync' || n.type === 'strm_gen') && (!n.output?.storageId || !(n.output?.path || '').trim())) {
        failWith(`请为步骤「${def.name}」选择输出存储与目录`, { kind: 'node', nodeId: n.id })
        return
      }
      if (n.type === 'metadata_scrape') {
        if (n.output?.mode === 'prev' && !hasUpstreamOutput(wf.nodes, i)) {
          failWith(`步骤「${def.name}」前置暂无有效输出，请改为「指定目录」`, { kind: 'node', nodeId: n.id })
          return
        }
        if (n.output?.mode !== 'prev' && (!n.output?.storageId || !(n.output?.path || '').trim())) {
          failWith(`请为步骤「${def.name}」选择输出存储与目录`, { kind: 'node', nodeId: n.id })
          return
        }
      }
      if (n.type === 'media_refresh') {
        if (!Array.isArray(n.config.servers) || n.config.servers.length === 0) {
          failWith('请至少选择一个媒体服务器', { kind: 'node', nodeId: n.id })
          return
        }
      }
      if (n.type === 'strm_gen') {
        const customBase = String(n.config.customBase || '').trim()
        if (n.config.format === 'custom' && !/^https?:\/\/\S+$/i.test(customBase)) {
          failWith('自定义 STRM 前缀地址须以 http:// 或 https:// 开头', { kind: 'node', nodeId: n.id })
          return
        }
        const overrideServer = String(n.config.overrideServer || '').trim()
        if (overrideServer && !/^https?:\/\/\S+$/i.test(overrideServer)) {
          failWith('覆盖服务地址须以 http:// 或 https:// 开头', { kind: 'node', nodeId: n.id })
          return
        }
      }
      for (const m of n.modifiers || []) {
        if (!m.enabled) continue
        if (m.type === 'cover_extract' && m.config.ffmpegFallback !== false) {
          const secRaw = String(m.config.sec ?? '12').trim()
          const widthRaw = String(m.config.width ?? '640').trim()
          const sec = secRaw === '' ? NaN : Number(secRaw)
          const width = widthRaw === '' ? NaN : Number(widthRaw)
          if (!Number.isFinite(sec) || sec < 0 || sec > 86400) {
            failWith('封面截取秒数需在 0–86400 之间', { kind: 'mod', nodeId: n.id, modId: m.id })
            return
          }
          if (!Number.isFinite(width) || (width !== 0 && (width < 160 || width > 3840))) {
            failWith('封面输出宽度需为 0 或 160–3840 px', { kind: 'mod', nodeId: n.id, modId: m.id })
            return
          }
        }
        if (m.type === 'strm_rename') {
          if (!String(m.config.pattern ?? '').trim()) {
            failWith('请填写 STRM 重命名文件名模板', { kind: 'mod', nodeId: n.id, modId: m.id })
            return
          }
          const maxLenRaw = String(m.config.maxTitleLen ?? '24').trim()
          const maxLen = maxLenRaw === '' ? NaN : Number(maxLenRaw)
          if (!Number.isFinite(maxLen) || !Number.isInteger(maxLen) || maxLen < 0 || maxLen > 80) {
            failWith('片名最大字数须为 0–80 的整数', { kind: 'mod', nodeId: n.id, modId: m.id })
            return
          }
        }
        if (m.type === 'keyword_filter' && m.config.useRegex && String(m.config.words || '').trim()) {
          for (const pat of splitRegexTerms(String(m.config.words))) {
            try { new RegExp(pat) } catch {
              failWith(`挂件「关键词过滤」正则有误：${pat}`, { kind: 'mod', nodeId: n.id, modId: m.id })
              return
            }
          }
        }
        if (m.type === 'strm_rewrite' && m.config.regex && String(m.config.from || '').trim()) {
          try { new RegExp(String(m.config.from)) } catch {
            failWith('挂件「STRM 重写」查找正则语法有误', { kind: 'mod', nodeId: n.id, modId: m.id })
            return
          }
        }
        if (m.type === 'rate_limit') {
          const mnRaw = String(m.config.minMs ?? '180').trim()
          const mxRaw = String(m.config.maxMs ?? '420').trim()
          const mn = mnRaw === '' ? NaN : Number(mnRaw)
          const mx = mxRaw === '' ? NaN : Number(mxRaw)
          if (!Number.isFinite(mn) || !Number.isFinite(mx) || mn < 0 || mx < mn) {
            failWith('限速延时须满足 0 ≤ 最小延时 ≤ 最大延时', { kind: 'mod', nodeId: n.id, modId: m.id })
            return
          }
        }
        if (m.type === 'source_cleanup') {
          const daysRaw = String(m.config.cleanDays ?? 7).trim()
          const depthRaw = String(m.config.maxParentDepth ?? 2).trim()
          const days = daysRaw === '' ? NaN : Number(daysRaw)
          const depth = depthRaw === '' ? NaN : Number(depthRaw)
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
    const projected = projectTaskFromWorkflow({ ...draft, ...nextDraftSched, name: finalName, status: nextStatus }, normalizedWf)
    savingRef.current = true
    setSaving(true)
    try {
      const { activeStep: _as, currentFile: _cf, speed: _sp, lastRun: _lr, ...savePayload } = projected
      const saved = normalizePipeline(await api.savePipeline(savePayload))
      setTasks(prev => (prev.some(x => x.id === saved.id) ? prev.map(x => (x.id === saved.id ? mergeRuntimeTaskStats(saved, x) : x)) : [saved, ...prev]))
      toast.success(taskModal.editing ? `已保存工作流「${saved.name}」` : `已创建工作流「${saved.name}」`)
      if (mountedRef.current) closeTaskModal()
    } catch (e: any) {
      toast.error(`保存失败：${e.message}`)
    } finally {
      savingRef.current = false
      if (mountedRef.current) setSaving(false)
    }
  }

  const activeNodeObj = sel.kind !== 'trigger' ? wf.nodes.find(n => n.id === sel.nodeId) || null : null
  const activeNodeIdx = activeNodeObj ? wf.nodes.findIndex(n => n.id === activeNodeObj.id) : -1
  const activeModObj = sel.kind === 'mod' && activeNodeObj ? (activeNodeObj.modifiers || []).find(m => m.id === sel.modId) || null : null
  const totalModifiers = wf.nodes.reduce((acc, n) => acc + (n.modifiers?.filter(m => m.enabled).length || 0), 0)

  const goSettingsSafely = (tab?: string) => {
    if (savingRef.current) return
    if (isDirty) {
      setPendingNavRoute({ route: 'settings', settingsTab: tab })
      setDiscardConfirmOpen(true)
      return
    }
    closeTaskModal()
    if (tab) setSettingsTab(tab)
    setRoute('settings')
  }

  const renderInspectorContent = () => {
    if (sel.kind === 'trigger' || !activeNodeObj) {
      return (
        <TriggerInspector
          draft={draft}
          setDraft={setDraft}
          systemSettings={systemSettings}
          advOverrideOpen={advOverrideOpen}
          setAdvOverrideOpen={setAdvOverrideOpen}
          advCron={advCron}
          setAdvCron={setAdvCron}
          cronDay={cronDay}
          setCronDay={setCronDay}
          cronTime={cronTime}
          setCronTime={setCronTime}
        />
      )
    }
    if (sel.kind === 'mod' && activeModObj) {
      return (
        <ModifierInspector
          node={activeNodeObj}
          mod={activeModObj}
          wfNodes={wf.nodes}
          storages={storages}
          customRenameSample={customRenameSample}
          setCustomRenameSample={setCustomRenameSample}
          defOf={defOf}
          onBackToNode={() => setSel({ kind: 'node', nodeId: activeNodeObj.id })}
          onToggleEnabled={v =>
            updateNode(activeNodeObj.id, n => ({
              ...n,
              modifiers: (n.modifiers || []).map(m => (m.id === activeModObj.id ? { ...m, enabled: v } : m)),
            }))
          }
          onRemove={() => removeModifier(activeNodeObj.id, activeModObj.id)}
          onUpdateConfig={patch => updateModifierConfig(activeNodeObj.id, activeModObj.id, patch)}
        />
      )
    }
    return (
      <ActionNodeInspector
        node={activeNodeObj}
        nodeIdx={activeNodeIdx}
        wfNodes={wf.nodes}
        storageOpts={storageOpts}
        tasks={tasks}
        serverNames={serverNames}
        defStorageId={defStorageId}
        defOf={defOf}
        buildStrmPreview={buildStrmPreview}
        onUpdateNode={updateNode}
        onRemoveNode={removeNode}
        onGoSettings={goSettingsSafely}
      />
    )
  }

  return (
    <DialogPrimitive.Root open={taskModal.open} onOpenChange={v => { if (!v && !savingRef.current) requestCloseTaskModal() }}>
      <DialogPrimitive.Portal>
        <DialogPrimitive.Overlay className="fixed inset-0 z-[90] bg-foreground/20 backdrop-blur-[2px] dark:bg-black/55" />
        <DialogPrimitive.Content
          aria-describedby={undefined}
          onPointerDownOutside={e => e.preventDefault()}
          onEscapeKeyDown={e => {
            if (savingRef.current) { e.preventDefault(); return }
            if (discardConfirmOpen) { e.preventDefault(); setDiscardConfirmOpen(false); setPendingNavRoute(null); return }
            if (document.querySelector('[data-state="open"][role="listbox"], [data-radix-popper-content-wrapper]')) { e.preventDefault(); return }
            if (insertAt !== null || attachModNodeId !== null || jsonOpen) { e.preventDefault(); return }
            if (mobileInspectorOpen) { e.preventDefault(); setMobileInspectorOpen(false); return }
            if (isDirty) { e.preventDefault(); requestCloseTaskModal() }
          }}
          className="fixed inset-0 z-[91] flex items-center justify-center p-2 focus:outline-none sm:p-5"
        >
          <DialogPrimitive.Title className="sr-only">工作流任务编辑器</DialogPrimitive.Title>
          <div className="flex h-full w-full max-w-[1320px] flex-col overflow-hidden rounded-2xl border border-border bg-card shadow-2xl">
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
                  {wf.nodes.length} 步骤 · {totalModifiers} 挂件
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

            <div className="grid min-h-0 flex-1 grid-cols-1 lg:grid-cols-[minmax(0,1fr)_380px]">
              <WorkflowCanvas
                draft={draft}
                wf={wf}
                sel={sel}
                defOf={defOf}
                describeEndpoint={describeEndpoint}
                onSelect={nextSel => { setSel(nextSel); setMobileInspectorOpen(true) }}
                onInsertAt={setInsertAt}
                onApplyTemplate={applyTemplate}
                onMoveNode={moveNode}
                onToggleNode={(nodeId, enabled) => updateNode(nodeId, n => ({ ...n, enabled }))}
                onAttachMod={setAttachModNodeId}
              />

              <aside className="hidden min-h-0 overflow-y-auto border-l border-border bg-card p-5 lg:block">
                {renderInspectorContent()}
              </aside>
            </div>

            {mobileInspectorOpen && (
              <div
                className="fixed inset-0 z-[95] flex flex-col justify-end bg-foreground/25 dark:bg-black/60 lg:hidden"
                onClick={() => setMobileInspectorOpen(false)}
              >
                <div
                  ref={mobileDrawerRef}
                  tabIndex={-1}
                  role="dialog"
                  aria-modal="true"
                  aria-label="步骤参数配置"
                  className="max-h-[82dvh] overflow-y-auto rounded-t-2xl border-t border-border bg-card p-5 shadow-2xl focus:outline-none"
                  onClick={e => e.stopPropagation()}
                >
                  <div className="mb-3 flex items-center justify-between">
                    <span className="text-[13px] font-semibold text-muted-foreground">步骤参数配置</span>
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

          <WorkflowPickerDialogs
            insertAt={insertAt}
            attachModNodeId={attachModNodeId}
            wfNodes={wf.nodes}
            defOf={defOf}
            onCloseInsert={() => setInsertAt(null)}
            onInsertNode={insertNode}
            onCloseAttach={() => setAttachModNodeId(null)}
            onAttachModifier={attachModifier}
          />

          <WorkflowJsonDialog
            open={jsonOpen}
            onOpenChange={setJsonOpen}
            jsonText={jsonText}
            setJsonText={setJsonText}
            draft={draft}
            normalizeHeadNode={normalizeHeadNode}
            onApply={({ nextWfNodes, draftPatch, cronUi }) => {
              if (nextWfNodes !== null) {
                setWf({ version: 2, nodes: nextWfNodes })
                setSel(nextWfNodes[0] ? { kind: 'node', nodeId: nextWfNodes[0].id } : { kind: 'trigger' })
              }
              setDraft(d => ({ ...d, ...draftPatch }))
              if (draftPatch.scheduleMode === 'cron') {
                if (cronUi.day) setCronDay(cronUi.day)
                if (cronUi.time) setCronTime(cronUi.time)
                setAdvCron(cronUi.adv)
              } else {
                setAdvCron(false)
              }
            }}
          />

          <ConfirmModal
            open={discardConfirmOpen}
            title="放弃未保存的修改？"
            desc="当前工作流存在未保存的更改，确定放弃并关闭吗？"
            confirmText="放弃并关闭"
            danger
            onCancel={() => { setDiscardConfirmOpen(false); setPendingNavRoute(null) }}
            onConfirm={() => {
              const nextNav = pendingNavRoute
              setDiscardConfirmOpen(false)
              setPendingNavRoute(null)
              closeTaskModal()
              if (nextNav) {
                if (nextNav.settingsTab) setSettingsTab(nextNav.settingsTab)
                setRoute(nextNav.route)
              }
            }}
          />
        </DialogPrimitive.Content>
      </DialogPrimitive.Portal>
    </DialogPrimitive.Root>
  )
}
