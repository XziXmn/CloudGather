import React, { useEffect, useMemo, useState } from 'react'
import {
  IconArrowLeft,
  IconArrowRight,
  IconCheck,
  IconChevronDown,
  IconCleanup,
  IconComplete,
  IconCover,
  IconDisc,
  IconEdit,
  IconFileSync,
  IconFilenameFix,
  IconFilter,
  IconPlay,
  IconPlus,
  IconRateLimit,
  IconRefresh,
  IconRewrite,
  IconScrape,
  IconSearch,
  IconShield,
  IconSidecar,
  IconStop,
  IconStorage,
  IconStrm,
  IconStrmRename,
  IconTranslate,
  IconTrash,
  IconTv,
  IconWarning,
  type AppIconComponent,
} from '@/components/icons/AppIcons'
import { AnimatePresence, motion } from 'framer-motion'
import { toast } from 'sonner'
import { MODULE_CATALOG, TASK_STEPS, hydrateTasksFromRuns, mergeRuntimeTaskStats, normalizePipeline, useApp, type TaskItem, type TaskModule, type TaskModuleType, type TaskStep, type WorkflowNode } from '@/data/store'
import { api } from '@/lib/api'
import {
  ConfirmModal,
  KButton,
  KDialog,
  KInput,
  KPathInput,
  KProgress,
  KSwitch,
  KTabs,
  StatusText,
} from '@/components/kit/KitPrimitives'
import { cn } from '@/lib/utils'

const STEP_ICON: Record<TaskStep, AppIconComponent> = {
  backup: IconFileSync,
  strm: IconStrm,
  metadata: IconScrape,
  refresh: IconRefresh,
}

const MOD_ICON: Record<TaskModuleType, AppIconComponent> = {
  file_sync: IconFileSync,
  strm_gen: IconStrm,
  sidecar_sync: IconSidecar,
  metadata_scrape: IconScrape,
  metadata_complete: IconComplete,
  metadata_zh: IconTranslate,
  cover_extract: IconCover,
  strm_rename: IconStrmRename,
  strm_rewrite: IconRewrite,
  iso_compat: IconDisc,
  filename_fix: IconFilenameFix,
  keyword_filter: IconFilter,
  rate_limit: IconRateLimit,
  media_refresh: IconRefresh,
  source_cleanup: IconCleanup,
}

const MOD_TO_STEP: Partial<Record<TaskModuleType, TaskStep>> = {
  file_sync: 'backup',
  strm_gen: 'strm',
  sidecar_sync: 'strm',
  cover_extract: 'strm',
  strm_rename: 'strm',
  strm_rewrite: 'strm',
  iso_compat: 'strm',
  filename_fix: 'strm',
  keyword_filter: 'strm',
  rate_limit: 'strm',
  metadata_scrape: 'metadata',
  metadata_complete: 'metadata',
  metadata_zh: 'metadata',
  media_refresh: 'refresh',
  source_cleanup: 'backup',
}

function renderStatus(t: TaskItem) {
  if (t.status === 'running') return <StatusText tone="primary" pulse>运行中</StatusText>
  if (t.status === 'idle') return <StatusText tone="success">空闲就绪</StatusText>
  if (t.status === 'queued') return <StatusText tone="primary">排队中</StatusText>
  if (t.status === 'offline') return <StatusText tone="warning">等待恢复</StatusText>
  if (t.status === 'error') return <StatusText tone="danger">部分失败</StatusText>
  return <StatusText tone="muted">已暂停</StatusText>
}

function shortFolder(path: string) {
  const segs = (path || '').split('/').filter(Boolean)
  return segs.length ? segs[segs.length - 1] : '根目录'
}

/* Compute balanced asymmetric 12-col spans:
   - Running tasks always lead as full-width (12 cols) spotlight cards
   - Remaining tasks pair cleanly per row as 7+5 / 5+7 based on step count
   - Any lone trailing card expands to 12 cols so there are never ragged holes */
function computeBentoSpans(items: TaskItem[]): Map<string, number> {
  const spans = new Map<string, number>()
  const running = items.filter(t => t.status === 'running')
  const rest = items.filter(t => t.status !== 'running')

  running.forEach(t => spans.set(t.id, 12))

  let rowIdx = 0
  for (let i = 0; i < rest.length; i += 2) {
    const a = rest[i]
    const b = rest[i + 1]
    if (!b) {
      spans.set(a.id, 12)
      break
    }
    const aCount = a.modules?.filter(m => m.enabled).length || a.steps.length
    const bCount = b.modules?.filter(m => m.enabled).length || b.steps.length
    const aComplex = aCount >= bCount
    if (aCount === bCount) {
      // Alternate subtle asymmetry so the grid never looks like a rigid 2xN table
      const [sa, sb] = rowIdx % 2 === 0 ? [7, 5] : [5, 7]
      spans.set(a.id, sa)
      spans.set(b.id, sb)
    } else if (aComplex) {
      spans.set(a.id, 7)
      spans.set(b.id, 5)
    } else {
      spans.set(a.id, 5)
      spans.set(b.id, 7)
    }
    rowIdx++
  }
  return spans
}

function resolveWorkflowEndpoints(t: TaskItem): { srcStorage: string; srcPath: string; dstStorage: string; dstPath: string } {
  const nodes = (t.workflow?.nodes || []).filter(n => n.enabled !== false)
  if (nodes.length === 0) {
    return { srcStorage: t.srcStorage, srcPath: t.srcPath, dstStorage: t.dstStorage, dstPath: t.dstPath }
  }
  const firstIO = nodes.find(n => n.input?.mode === 'explicit' && (n.input.storageId || n.input.path))
  const lastOut = [...nodes].reverse().find(n => n.output?.mode !== 'prev' && (n.output?.storageId || n.output?.path))
  const srcStorage = firstIO?.input?.storageId || t.srcStorage
  const srcPath = firstIO?.input?.path || t.srcPath
  const dstStorage = lastOut?.output?.storageId || firstIO?.input?.storageId || t.dstStorage
  const dstPath = lastOut?.output?.path || firstIO?.input?.path || t.dstPath
  return { srcStorage, srcPath, dstStorage, dstPath }
}

function StepChain({
  steps,
  modules,
  workflowNodes,
  activeStep,
  isRunning,
  compact,
}: {
  steps: TaskStep[]
  modules?: TaskModule[]
  workflowNodes?: WorkflowNode[]
  activeStep?: TaskStep
  isRunning?: boolean
  compact?: boolean
}) {
  const wfNodes = (workflowNodes || []).filter(n => n.enabled !== false)
  if (wfNodes.length > 0) {
    const stepIdx = activeStep ? steps.indexOf(activeStep) : -1
    const maxShow = compact ? 4 : wfNodes.length
    const visibleNodes = wfNodes.slice(0, maxShow)
    const hiddenCount = wfNodes.length - visibleNodes.length
    const fullTitle = wfNodes.map(n => {
      const def = MODULE_CATALOG.find(c => c.type === n.type)
      const modCount = (n.modifiers || []).filter(m => m.enabled !== false).length
      return (def?.name || n.type) + (modCount > 0 ? ` (+${modCount}挂件)` : '')
    }).join(' → ')
    return (
      <div className="flex flex-wrap items-center gap-1.5" title={hiddenCount > 0 ? fullTitle : undefined}>
        {visibleNodes.map((node, idx) => {
          const Icon = MOD_ICON[node.type] || IconStrm
          const def = MODULE_CATALOG.find(c => c.type === node.type)
          const modStep = MOD_TO_STEP[node.type]
          const modStepIdx = modStep ? steps.indexOf(modStep) : -1
          const current = Boolean(isRunning && activeStep && modStep === activeStep)
          const done = Boolean(isRunning && stepIdx >= 0 && modStepIdx >= 0 && modStepIdx < stepIdx)
          const modCount = (node.modifiers || []).filter(m => m.enabled !== false).length
          return (
            <span key={node.id} className="inline-flex items-center gap-1.5 whitespace-nowrap">
              {idx > 0 && (
                <IconArrowRight className="h-3 w-3 shrink-0 text-muted-foreground/55" />
              )}
              <span
                className={cn(
                  'inline-flex items-center gap-1 rounded-md px-2 py-0.5 text-[12px] font-medium transition-colors',
                  current
                    ? 'bg-primary-soft primary-text'
                    : done
                      ? 'bg-[hsl(var(--success-soft))] success-text'
                      : 'bg-muted/80 text-muted-foreground',
                )}
              >
                {done ? (
                  <IconCheck className="h-3 w-3 shrink-0" />
                ) : (
                  <Icon className="h-3 w-3 shrink-0" />
                )}
                <span>{compact ? (def?.short || node.type) : (def?.name || node.type)}</span>
                {modCount > 0 && (
                  <span className="ml-0.5 rounded bg-card px-1 text-[10px] font-semibold text-foreground/85 num">
                    +{modCount}
                  </span>
                )}
              </span>
            </span>
          )
        })}
        {hiddenCount > 0 && (
          <span
            className="inline-flex items-center rounded-md bg-muted px-1.5 py-0.5 text-[11.5px] font-medium text-muted-foreground num"
            title={fullTitle}
          >
            +{hiddenCount}
          </span>
        )}
      </div>
    )
  }

  const activeMods = (modules || []).filter(m => m.enabled)
  if (activeMods.length > 0) {
    const stepIdx = activeStep ? steps.indexOf(activeStep) : -1
    const maxShow = compact ? 4 : activeMods.length
    const visibleMods = activeMods.slice(0, maxShow)
    const hiddenCount = activeMods.length - visibleMods.length
    const fullTitle = activeMods.map(m => MODULE_CATALOG.find(c => c.type === m.type)?.name || m.type).join(' → ')
    return (
      <div className="flex flex-wrap items-center gap-1.5" title={hiddenCount > 0 ? fullTitle : undefined}>
        {visibleMods.map((mod, idx) => {
          const Icon = MOD_ICON[mod.type] || IconStrm
          const def = MODULE_CATALOG.find(c => c.type === mod.type)
          const modStep = MOD_TO_STEP[mod.type]
          const modStepIdx = modStep ? steps.indexOf(modStep) : -1
          const current = Boolean(isRunning && activeStep && modStep === activeStep)
          const done = Boolean(isRunning && stepIdx >= 0 && modStepIdx >= 0 && modStepIdx < stepIdx)
          return (
            <span key={mod.id} className="inline-flex items-center gap-1.5 whitespace-nowrap">
              {idx > 0 && (
                <IconArrowRight className="h-3 w-3 shrink-0 text-muted-foreground/55" />
              )}
              <span
                className={cn(
                  'inline-flex items-center gap-1 rounded-md px-2 py-0.5 text-[12px] font-medium transition-colors',
                  current
                    ? 'bg-primary-soft primary-text'
                    : done
                      ? 'bg-[hsl(var(--success-soft))] success-text'
                      : 'bg-muted/80 text-muted-foreground',
                )}
              >
                {done ? (
                  <IconCheck className="h-3 w-3 shrink-0" />
                ) : (
                  <Icon className="h-3 w-3 shrink-0" />
                )}
                <span>{compact ? (def?.short || mod.type) : (def?.name || mod.type)}</span>
              </span>
            </span>
          )
        })}
        {hiddenCount > 0 && (
          <span
            className="inline-flex items-center rounded-md bg-muted px-1.5 py-0.5 text-[11.5px] font-medium text-muted-foreground num"
            title={fullTitle}
          >
            +{hiddenCount}
          </span>
        )}
      </div>
    )
  }

  const activeIdx = activeStep ? steps.indexOf(activeStep) : -1
  return (
    <div className="flex flex-wrap items-center gap-1.5">
      {steps.map((step, idx) => {
        const Icon = STEP_ICON[step]
        const done = isRunning && activeIdx > idx
        const current = isRunning && activeIdx === idx
        return (
          <React.Fragment key={step}>
            <span
              className={cn(
                'inline-flex items-center gap-1 rounded-md px-2 py-0.5 text-[12px] font-medium transition-colors',
                current
                  ? 'bg-primary-soft primary-text'
                  : done
                    ? 'bg-[hsl(var(--success-soft))] success-text'
                    : 'bg-muted/80 text-muted-foreground',
              )}
            >
              {done ? (
                <IconCheck className="h-3 w-3 shrink-0" />
              ) : (
                <Icon className="h-3 w-3 shrink-0" />
              )}
              <span>{compact ? TASK_STEPS[step].short : TASK_STEPS[step].label}</span>
            </span>
            {idx < steps.length - 1 && (
              <IconArrowRight className="h-3 w-3 shrink-0 text-muted-foreground/45" />
            )}
          </React.Fragment>
        )
      })}
    </div>
  )
}

export function TasksView() {
  const {
    tasks,
    setTasks,
    storages,
    setStorages,
    setAuditLog,
    systemSettings,
    storageName,
    flowText,
    liveLogs,
    runs,
    setRuns,
    openNewTask,
    openEditTask,
    openNewStorage,
    emptyDemo,
    setEmptyDemo,
    backendOnline,
  } = useApp()

  const [filter, setFilter] = useState('all')
  const [search, setSearch] = useState('')
  const [rechecking, setRechecking] = useState(false)
  const [stoppingIds, setStoppingIds] = useState<string[]>([])
  const [togglingIds, setTogglingIds] = useState<string[]>([])
  const [startingIds, setStartingIds] = useState<string[]>([])
  const [maintBusy, setMaintBusy] = useState<'' | 'reconstruct' | 'subdir'>('')

  // Centered detail dialog (replaces right-side drawer)
  const [detailTaskId, setDetailTaskId] = useState<string | null>(null)
  const [detailTab, setDetailTab] = useState('live')
  const [moreMenuOpen, setMoreMenuOpen] = useState(false)
  const [runMenuOpen, setRunMenuOpen] = useState(false)
  const [subdirDialogOpen, setSubdirDialogOpen] = useState(false)

  useEffect(() => {
    if (!detailTaskId || (!moreMenuOpen && !runMenuOpen)) return
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.preventDefault()
        e.stopPropagation()
        setMoreMenuOpen(false)
        setRunMenuOpen(false)
      }
    }
    window.addEventListener('keydown', onKeyDown, true)
    return () => window.removeEventListener('keydown', onKeyDown, true)
  }, [detailTaskId, moreMenuOpen, runMenuOpen])
  const [subdirInput, setSubdirInput] = useState('')

  const [confirmState, setConfirmState] = useState<null | {
    title: string
    desc: string
    confirmText: string
    danger?: boolean
    action: () => void | boolean | Promise<void | boolean>
  }>(null)
  const runsRef = React.useRef(runs)
  runsRef.current = runs

  const detailTask = tasks.find(t => t.id === detailTaskId) || null
  const offlineStorage = storages.find(s => s.status === 'offline')

  const counts = {
    all: tasks.length,
    running: tasks.filter(t => t.status === 'running' || t.status === 'queued').length,
    error: tasks.filter(t => t.status === 'error' || t.status === 'offline').length,
    paused: tasks.filter(t => !t.enabled || t.status === 'paused').length,
  }

  const filtered = useMemo(() => {
    const list = tasks.filter(t => {
      if (filter === 'running' && !['running', 'queued'].includes(t.status)) return false
      if (filter === 'error' && !['error', 'offline'].includes(t.status)) return false
      if (filter === 'paused' && t.enabled && t.status !== 'paused') return false
      if (search.trim()) {
        const q = search.trim().toLowerCase()
        return (
          t.name.toLowerCase().includes(q) ||
          t.srcPath.toLowerCase().includes(q) ||
          t.dstPath.toLowerCase().includes(q) ||
          t.steps.some(s => TASK_STEPS[s].label.toLowerCase().includes(q)) ||
          (t.modules || []).some(m => {
            const def = MODULE_CATALOG.find(c => c.type === m.type)
            return Boolean(def && (def.name.toLowerCase().includes(q) || def.short.toLowerCase().includes(q)))
          }) ||
          (t.workflow?.nodes || []).some(n => {
            const def = MODULE_CATALOG.find(c => c.type === n.type)
            if (def && (def.name.toLowerCase().includes(q) || def.short.toLowerCase().includes(q))) return true
            if ((n.input?.path || '').toLowerCase().includes(q) || (n.output?.path || '').toLowerCase().includes(q)) return true
            return (n.modifiers || []).some(m => {
              const md = MODULE_CATALOG.find(c => c.type === m.type)
              return Boolean(md && (md.name.toLowerCase().includes(q) || md.short.toLowerCase().includes(q)))
            })
          })
        )
      }
      return true
    })
    // Keep running tasks first so the spotlight band anchors the page
    return [...list].sort((a, b) => (a.status === 'running' ? -1 : b.status === 'running' ? 1 : 0))
  }, [tasks, filter, search])

  const spans = useMemo(() => computeBentoSpans(filtered), [filtered])

  const openDetail = (id: string) => {
    setDetailTaskId(id)
    setDetailTab('live')
    setMoreMenuOpen(false)
    setRunMenuOpen(false)
    setSubdirDialogOpen(false)
    setSubdirInput('')
  }

  const toggleTask = async (id: string) => {
    if (togglingIds.includes(id)) return
    const target = tasks.find(t => t.id === id)
    if (backendOnline) {
      setTogglingIds(prev => [...prev, id])
      try {
        if (target && (target.status === 'running' || target.status === 'queued') && target.enabled) {
          await api.stopPipeline(id).catch(() => {})
        }
        const saved = normalizePipeline(await api.togglePipeline(id))
        setTasks(prev => prev.map(t => (t.id === id ? mergeRuntimeTaskStats(saved, t) : t)))
        toast.success(saved.enabled ? `已启用「${saved.name}」` : `已暂停「${saved.name}」`)
      } catch (e: any) { toast.error(`切换失败：${e.message}`) }
      finally { setTogglingIds(prev => prev.filter(x => x !== id)) }
      return
    }
    setTasks(prev =>
      prev.map(t => {
        if (t.id !== id) return t
        const next = !t.enabled
        toast.success(next ? `已启用「${t.name}」` : `已暂停「${t.name}」`)
        return { ...t, enabled: next, status: next ? 'idle' : 'paused', activeStep: undefined }
      }),
    )
  }

  const applyRunTriggerResult = (taskId: string, rec: any, runningLabel: string, setActiveStep = false) => {
    if (rec?.status && rec.status !== 'running' && rec.status !== 'queued') {
      return false
    }
    if (rec?.id) {
      const existing = runsRef.current.find(x => x.id === rec.id)
      if (existing && existing.status !== 'running' && existing.status !== 'queued') {
        return false
      }
    }
    const isQueued = rec?.status === 'queued'
    setTasks(prev =>
      prev.map(t => {
        if (t.id !== taskId) return t
        if (isQueued && t.status === 'running') return t
        return {
          ...t,
          status: isQueued ? 'queued' : 'running',
          ...(setActiveStep ? { activeStep: isQueued ? undefined : t.steps[0] } : {}),
          progress: 0,
          done: 0,
          total: 0,
          ok: 0,
          skip: 0,
          fail: 0,
          speed: '',
          currentFile: isQueued ? '正在排队等待运行槽位...' : runningLabel,
        }
      }),
    )
    return isQueued
  }

  const toggleRun = async (id: string) => {
    const target = tasks.find(t => t.id === id)
    if (!target) return
    if (backendOnline) {
      try {
        if (target.status === 'running' || target.status === 'queued') {
          if (stoppingIds.includes(id)) return
          setStoppingIds(prev => [...prev, id])
          try {
            await api.stopPipeline(id)
            toast(`已请求停止「${target.name}」`)
          } finally {
            setStoppingIds(prev => prev.filter(x => x !== id))
          }
        } else {
          if (startingIds.includes(id)) return
          setStartingIds(prev => [...prev, id])
          try {
            const rec = await api.runPipeline(id)
            const isQueued = applyRunTriggerResult(id, rec, '正在初始化扫描...', true)
            toast.success(isQueued ? `已加入运行队列「${target.name}」（等待并发槽位）` : `已开始运行「${target.name}」`)
          } finally {
            setStartingIds(prev => prev.filter(x => x !== id))
          }
        }
      } catch (e: any) { toast.error(`操作失败：${e.message}`) }
      return
    }
    setTasks(prev =>
      prev.map(t => {
        if (t.id !== id) return t
        if (t.status === 'running' || t.status === 'queued') {
          toast(`已停止「${t.name}」`)
          return { ...t, status: t.enabled ? 'idle' : 'paused', speed: '', activeStep: undefined }
        }
        toast.success(`已开始运行「${target.name}」`)
        return {
          ...t,
          enabled: true,
          status: 'running',
          activeStep: t.steps[0],
          progress: 32,
          done: 6,
          total: 18,
          speed: '28.4 MB/s',
          currentFile: 'Sample.2026.2160p.mkv',
        }
      }),
    )
  }

  if (emptyDemo || (tasks.length === 0 && !search.trim() && filter === 'all')) {
    return (
      <div className="soft-card mx-auto mt-6 max-w-2xl px-6 py-12 text-center sm:px-8">
        <div className="mx-auto mb-4 grid h-12 w-12 place-items-center rounded-2xl bg-primary-soft primary-text">
          <IconFileSync className="h-6 w-6" />
        </div>
        <h2 className="text-[18px] font-semibold tracking-tight text-foreground">开始你的第一条任务</h2>
        <p className="mx-auto mt-1.5 max-w-md text-[13.5px] text-muted-foreground">
          自由组合文件同步、STRM 生成与刮削刷新模块
        </p>
        <div className="surface-tray mt-7 grid gap-1.5 text-left sm:grid-cols-2">
          <div className="flex flex-col justify-between rounded-[12px] border border-border/75 bg-card p-5 shadow-[0_1px_2px_rgba(15,23,42,0.03)]">
            <div>
              <div className="flex items-center gap-2">
                <span className="grid h-5 w-5 shrink-0 place-items-center rounded-full bg-primary-soft text-[11px] font-semibold primary-text num">1</span>
                <span className="text-[14px] font-semibold text-foreground">连接存储</span>
              </div>
              <p className="mt-2 text-[12.5px] text-muted-foreground">接入本地目录或 123 / 光鸭等云盘</p>
            </div>
            <div className="mt-4">
              <KButton variant="primary" size="sm" onClick={openNewStorage}>
                <IconPlus className="h-3.5 w-3.5" /> 添加存储
              </KButton>
            </div>
          </div>
          <div className="flex flex-col justify-between rounded-[12px] border border-border/75 bg-card p-5 shadow-[0_1px_2px_rgba(15,23,42,0.03)]">
            <div>
              <div className="flex items-center gap-2">
                <span className="grid h-5 w-5 shrink-0 place-items-center rounded-full bg-muted text-[11px] font-semibold text-foreground/80 num">2</span>
                <span className="text-[14px] font-semibold text-foreground">编排工作流任务</span>
              </div>
              <p className="mt-2 text-[12.5px] text-muted-foreground">套用模板或按需组合模块</p>
            </div>
            <div className="mt-4">
              <KButton variant="outline" size="sm" onClick={() => openNewTask()}>
                <IconPlus className="h-3.5 w-3.5" /> 新建任务
              </KButton>
            </div>
          </div>
        </div>
        {emptyDemo && (
          <div className="mt-6">
            <KButton variant="ghost" size="sm" onClick={() => setEmptyDemo(false)}>返回示例任务</KButton>
          </div>
        )}
      </div>
    )
  }

  return (
    <div className="space-y-5">
      {/* Header */}
      <div className="flex flex-wrap items-center justify-between gap-4">
        <h1 className="text-[20px] font-semibold tracking-[-0.015em] text-foreground">任务</h1>
        <KButton variant="primary" onClick={() => openNewTask()}>
          <IconPlus className="h-4 w-4" /> 新建任务
        </KButton>
      </div>

      {/* Offline Mount Guard Alert */}
      {offlineStorage && (
        <motion.div
          initial={{ opacity: 0, y: -4 }}
          animate={{ opacity: 1, y: 0 }}
          transition={{ duration: 0.2, ease: [0.23, 1, 0.32, 1] }}
          className="flex flex-col gap-3 rounded-2xl border px-4 py-3 sm:flex-row sm:items-center sm:justify-between"
          style={{
            background: 'hsl(var(--warning-soft))',
            borderColor: 'hsl(var(--warning) / 0.28)',
            color: 'var(--warning-text)',
          }}
        >
          <div className="flex items-start gap-2.5 text-[13px] leading-relaxed sm:items-center">
            <IconWarning className="mt-0.5 h-4 w-4 shrink-0 sm:mt-0" />
            <span>
              存储「{offlineStorage.name}」离线，已暂停关联任务，防止把文件写穿到本地空目录。
            </span>
          </div>
          <div className="flex shrink-0 items-center gap-2">
            <KButton
              variant="outline"
              size="sm"
              disabled={rechecking}
              onClick={async () => {
                setRechecking(true)
                try {
                  if (backendOnline) {
                    const res = await api.testStorage(offlineStorage.id)
                    if (res.status === 'online') {
                      setStorages(prev => prev.map(s => (s.id === offlineStorage.id ? {
                        ...s,
                        status: 'online',
                        latency: res.latency || '1 ms',
                        lastError: '',
                        ...(typeof res.usedPct === 'number' ? { usedPct: res.usedPct } : {}),
                        ...(res.usedLabel ? { usedLabel: res.usedLabel } : {}),
                      } : s)))
                      toast.success(`「${offlineStorage.name}」已恢复连接`)
                    } else {
                      toast.warning(`「${offlineStorage.name}」仍未恢复挂载，继续保持保护暂停`)
                    }
                  } else {
                    await new Promise(r => setTimeout(r, 420))
                    toast.warning(`「${offlineStorage.name}」仍未恢复挂载，继续保持保护暂停`)
                  }
                } catch (e: any) { toast.error(e.message) }
                finally { setRechecking(false) }
              }}
            >
              <IconRefresh className={cn('h-3.5 w-3.5', rechecking && 'animate-spin')} />
              {rechecking ? '检测中' : '重新检测'}
            </KButton>
            <KButton variant="ghost" size="sm" onClick={() => setFilter('error')}>
              查看任务
            </KButton>
          </div>
        </motion.div>
      )}

      {/* Filter & Search */}
      <div className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
        <div className="overflow-x-auto pb-0.5">
          <KTabs
            variant="underline"
            layoutId="task-filter-thumb"
            value={filter}
            onValueChange={setFilter}
            items={[
              { value: 'all', label: '全部', count: counts.all },
              { value: 'running', label: '运行中', count: counts.running },
              { value: 'error', label: '异常', count: counts.error },
              { value: 'paused', label: '已暂停', count: counts.paused },
            ]}
          />
        </div>
        <div className="relative w-full sm:w-[236px]">
          <IconSearch className="pointer-events-none absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-muted-foreground/70" />
          <KInput
            value={search}
            onChange={e => setSearch(e.target.value)}
            placeholder="搜索任务、目录或模块..."
            className="pl-9"
          />
        </div>
      </div>

      {/* Asymmetric 12-Col Bento Task Grid (No bottom duplicate card, no ... button) */}
      {filtered.length === 0 ? (
        <div className="soft-card px-6 py-16 text-center">
          <p className="text-[15px] font-medium text-foreground">没有找到匹配的任务</p>
          <p className="mt-1 text-[13px] text-muted-foreground">尝试切换筛选或清空搜索词。</p>
          <div className="mt-4">
            <KButton variant="outline" size="sm" onClick={() => { setFilter('all'); setSearch('') }}>
              重置筛选
            </KButton>
          </div>
        </div>
      ) : (
        <motion.div layout className="grid grid-cols-1 gap-4 lg:grid-cols-12">
          <AnimatePresence mode="popLayout">
            {filtered.map((t, index) => {
              const span = spans.get(t.id) || 6
              const isSpotlight = span === 12 && t.status === 'running'
              const isRunning = t.status === 'running'
              const isWarn = t.status === 'offline'
              const isErr = t.status === 'error'
              const hasBackup = t.steps.includes('backup')
              const hasStrm = t.steps.includes('strm')
              const ep = resolveWorkflowEndpoints(t)
              const spanClass =
                span === 12 ? 'lg:col-span-12' : span === 7 ? 'lg:col-span-7' : span === 5 ? 'lg:col-span-5' : 'lg:col-span-6'

              return (
                <motion.article
                  key={t.id}
                  layout
                  initial={{ opacity: 0, y: 8, scale: 0.985 }}
                  animate={{ opacity: 1, y: 0, scale: 1 }}
                  exit={{ opacity: 0, scale: 0.97 }}
                  transition={{
                    duration: 0.24,
                    ease: [0.23, 1, 0.32, 1],
                    delay: Math.min(index * 0.032, 0.14),
                  }}
                  className={cn(
                    'task-card task-card-pad relative flex flex-col justify-between gap-4 p-5',
                    spanClass,
                  )}
                >
                  <button
                    type="button"
                    aria-label={`查看任务 ${t.name} 详情`}
                    onClick={() => openDetail(t.id)}
                    className="absolute inset-0 z-0 rounded-[inherit] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/45"
                  />
                  {isSpotlight ? (
                    /* Spotlight Full-Width Running Card */
                    <div className="pointer-events-none relative z-10 grid grid-cols-1 gap-5 lg:grid-cols-[minmax(0,1.2fr)_minmax(0,0.8fr)] lg:items-center">
                      <div className="min-w-0 space-y-3">
                        <div className="flex flex-wrap items-center gap-2.5">
                          {renderStatus(t)}
                          <span className="text-[12px] text-muted-foreground num">{t.scheduleText}</span>
                          {t.mountCheck && (
                            <span title="已启用防掉盘保护" className="inline-flex text-muted-foreground/75">
                              <IconShield className="h-[14px] w-[14px]" />
                            </span>
                          )}
                        </div>
                        <h3 className="truncate text-[18px] font-semibold tracking-[-0.02em] text-foreground">
                          {t.name}
                        </h3>
                        <StepChain steps={t.steps} modules={t.modules} workflowNodes={t.workflow?.nodes} activeStep={t.activeStep} isRunning />
                        <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-[12.5px] text-muted-foreground">
                          <span className="inline-flex items-center gap-1">
                            <IconStorage className="h-3.5 w-3.5" />
                            {storageName(ep.srcStorage)} / {shortFolder(ep.srcPath)}
                          </span>
                          <IconArrowRight className="h-3 w-3 opacity-50" />
                          {!t.workflow?.nodes?.length && hasBackup && hasStrm && (
                            <>
                              <span>{storageName(t.midStorage)} / {shortFolder(t.midPath)}</span>
                              <IconArrowRight className="h-3 w-3 opacity-50" />
                            </>
                          )}
                          <span className="inline-flex items-center gap-1 text-foreground/85">
                            {t.steps.includes('refresh') && t.mediaServer && <IconTv className="h-3.5 w-3.5" />}
                            {t.steps.includes('refresh') && t.mediaServer ? `${t.mediaServer}（${shortFolder(ep.dstPath)}）` : `${storageName(ep.dstStorage)} / ${shortFolder(ep.dstPath)}`}
                          </span>
                        </div>
                      </div>

                      {/* Right live execution telemetry */}
                      <div
                        className="flex flex-col gap-3 rounded-xl p-4"
                        style={{ background: 'var(--track-bg)' }}
                      >
                        <div className="flex items-center justify-between text-[12.5px] num">
                          <span className="font-medium primary-text">
                            当前步骤：{t.activeStep ? TASK_STEPS[t.activeStep].label : '执行中'}
                          </span>
                          <span className="font-semibold text-foreground">{t.total > 0 ? `${t.progress}%` : '准备中'}</span>
                        </div>
                        <KProgress value={t.progress} tone="primary" indeterminate={t.total === 0} />
                        <div className="flex items-center justify-between gap-2 text-[12px] text-muted-foreground num">
                          <span className="truncate">{t.currentFile || '正在扫描目录...'}</span>
                          <span className="shrink-0">
                            {t.total > 0 ? `${t.done}/${t.total}` : '扫描中'}{t.speed ? ` · ${t.speed}` : ''}
                          </span>
                        </div>
                        <div className="pointer-events-auto flex items-center justify-end gap-2 pt-0.5">
                          <KButton
                            variant="outline"
                            size="sm"
                            disabled={stoppingIds.includes(t.id)}
                            onClick={() => toggleRun(t.id)}
                            className="primary-text"
                          >
                            <IconStop className="h-3.5 w-3.5" /> {stoppingIds.includes(t.id) ? '停止中...' : '停止'}
                          </KButton>
                          <KSwitch
                            checked={t.enabled}
                            disabled={t.status === 'running' || t.status === 'queued' || togglingIds.includes(t.id)}
                            onCheckedChange={() => toggleTask(t.id)}
                            aria-label={`启用或暂停 ${t.name}`}
                          />
                        </div>
                      </div>
                    </div>
                  ) : (
                    /* Asymmetric Bento Regular Card */
                    <>
                      <div className="pointer-events-none relative z-10 space-y-2.5">
                        <div className="flex items-start justify-between gap-3">
                          <StepChain steps={t.steps} modules={t.modules} workflowNodes={t.workflow?.nodes} compact />
                          <div className="pointer-events-auto shrink-0 pt-0.5">
                            <KSwitch
                              checked={t.enabled}
                              disabled={t.status === 'running' || t.status === 'queued' || togglingIds.includes(t.id)}
                              onCheckedChange={() => toggleTask(t.id)}
                              aria-label={`启用或暂停 ${t.name}`}
                            />
                          </div>
                        </div>
                        <div className="flex items-center gap-2">
                          <h3 className="truncate text-[16px] font-semibold tracking-[-0.015em] text-foreground">
                            {t.name}
                          </h3>
                          {t.mountCheck && (
                            <span title="已启用防掉盘保护" className="inline-flex shrink-0 text-muted-foreground/75">
                              <IconShield className="h-[14px] w-[14px]" />
                            </span>
                          )}
                        </div>
                      </div>

                      {/* Clean compact path bar */}
                      <div
                        className="flex items-center justify-between gap-2 rounded-xl border border-border/60 px-3.5 py-2.5 text-[12.5px]"
                        style={{ background: 'var(--track-bg)' }}
                      >
                        <div className="min-w-0 truncate text-muted-foreground">
                          <span className="font-medium text-foreground">{storageName(ep.srcStorage)}</span>
                          <span> / {shortFolder(ep.srcPath)}</span>
                        </div>
                        <div className="flex w-7 shrink-0 items-center gap-0.5 sm:w-12">
                          <div className="flow-track flex-1 opacity-90">
                            {(isErr || isWarn) && (
                              <div
                                className="h-full w-full opacity-75"
                                style={{ background: isErr ? 'hsl(var(--destructive))' : 'hsl(var(--warning))' }}
                              />
                            )}
                          </div>
                          <IconArrowRight
                            className={cn(
                              'h-3 w-3 shrink-0',
                              isErr ? 'destructive-text' : isWarn ? 'warning-text' : 'text-muted-foreground/70',
                            )}
                          />
                        </div>
                        <div className="min-w-0 truncate text-right text-muted-foreground">
                          <span className="font-medium text-foreground">
                            {t.steps.includes('refresh') && t.mediaServer ? t.mediaServer : storageName(ep.dstStorage)}
                          </span>
                          <span> / {shortFolder(ep.dstPath)}</span>
                        </div>
                      </div>

                      {(isErr || isWarn) && (
                        <div className={cn('truncate text-[12.5px]', isErr ? 'destructive-text' : 'warning-text')}>
                          {t.currentFile}
                        </div>
                      )}

                      <div className="pointer-events-none relative z-10 flex items-center justify-between gap-3 pt-0.5">
                        <div className="flex min-w-0 items-center gap-2.5">
                          {renderStatus(t)}
                          <span className="truncate text-[12px] text-muted-foreground num">{t.scheduleText}</span>
                        </div>
                        <div className="pointer-events-auto flex shrink-0 items-center gap-1">
                          <KButton variant="ghost" size="sm" onClick={() => openEditTask(t)}>
                            <IconEdit className="h-3.5 w-3.5" /> 编辑
                          </KButton>
                          <KButton
                            variant="ghost"
                            size="sm"
                            disabled={stoppingIds.includes(t.id) || startingIds.includes(t.id)}
                            onClick={() => toggleRun(t.id)}
                          >
                            {t.status === 'queued' ? (
                              <>
                                <IconStop className="h-3.5 w-3.5" /> 取消排队
                              </>
                            ) : startingIds.includes(t.id) ? (
                              <>
                                <IconPlay className="h-3.5 w-3.5" /> 启动中...
                              </>
                            ) : (
                              <>
                                <IconPlay className="h-3.5 w-3.5" /> 运行
                              </>
                            )}
                          </KButton>
                        </div>
                      </div>
                    </>
                  )}
                </motion.article>
              )
            })}
          </AnimatePresence>
        </motion.div>
      )}

      {/* Centered Task Detail Dialog */}
      <KDialog
        open={Boolean(detailTask)}
        onOpenChange={v => {
          if (!v) {
            setDetailTaskId(null)
            setMoreMenuOpen(false)
            setRunMenuOpen(false)
            setSubdirDialogOpen(false)
          }
        }}
        title={detailTask?.name || ''}
        className="!w-[min(640px,calc(100vw-24px))] !h-[min(520px,calc(100dvh-32px))]"
        footer={
          detailTask ? (
            <>
              <div className="relative flex items-center gap-2">
                <KButton
                  variant="outline"
                  onClick={() => {
                    setMoreMenuOpen(false)
                    setRunMenuOpen(false)
                    const target = detailTask
                    setDetailTaskId(null)
                    openEditTask(target)
                  }}
                >
                  编辑配置
                </KButton>
                <KButton
                  variant="ghost"
                  aria-label="更多操作"
                  aria-expanded={moreMenuOpen}
                  onClick={e => {
                    e.stopPropagation()
                    setRunMenuOpen(false)
                    setMoreMenuOpen(v => !v)
                  }}
                >
                  更多 <IconChevronDown className="h-3.5 w-3.5 text-muted-foreground" />
                </KButton>
                {moreMenuOpen && (
                  <div
                    role="menu"
                    onClick={e => e.stopPropagation()}
                    className="anim-popover absolute bottom-full left-0 z-[120] mb-2 min-w-[180px] rounded-xl border border-border bg-popover p-1.5 shadow-lg"
                  >
                    {detailTask.steps.includes('strm') && (
                      <>
                        <button
                          type="button"
                          role="menuitem"
                          disabled={maintBusy === 'reconstruct'}
                          onClick={async () => {
                            setMoreMenuOpen(false)
                            if (maintBusy === 'reconstruct') return
                            if (backendOnline) {
                              setMaintBusy('reconstruct')
                              try {
                                const res = await api.reconstructCache(detailTask.id)
                                toast.success(`已重建 ${res.reconstructed ?? 0} 条 STRM 归属索引`)
                              } catch (e: any) { toast.error(e.message) }
                              finally { setMaintBusy('') }
                            } else {
                              toast.success('已模拟重建 36 条 STRM 归属索引')
                            }
                          }}
                          className="flex w-full items-center rounded-lg px-3 py-2 text-left text-[13px] text-foreground transition-colors hover:bg-muted disabled:opacity-50"
                        >
                          {maintBusy === 'reconstruct' ? '重建索引中...' : '重建 STRM 索引'}
                        </button>
                        <div className="my-1 h-px bg-border/75" />
                      </>
                    )}
                    <button
                      type="button"
                      role="menuitem"
                      onClick={() => {
                        setMoreMenuOpen(false)
                        setConfirmState({
                          title: '清空输出目录',
                          desc: '将移除该任务输出目录下的所有生成文件，源盘文件不会受到影响。',
                          confirmText: '确认清空',
                          danger: true,
                          action: async () => {
                            if (backendOnline) {
                              try {
                                const res = await api.clearOutput(detailTask.id)
                                toast.success(`已清空 ${res.cleared ?? 0} 项输出内容`)
                              } catch (e: any) { toast.error(e.message); return false }
                            } else {
                              toast.success('已清空任务输出目录')
                            }
                          },
                        })
                      }}
                      className="flex w-full items-center justify-between gap-2 rounded-lg px-3 py-2 text-left text-[13px] destructive-text transition-colors hover:bg-[hsl(var(--destructive-soft))]"
                    >
                      <span>清空输出目录</span>
                      <IconTrash className="h-3.5 w-3.5" />
                    </button>
                    <button
                      type="button"
                      role="menuitem"
                      onClick={() => {
                        setMoreMenuOpen(false)
                        setConfirmState({
                          title: `删除任务「${detailTask.name}」`,
                          desc: '仅删除任务配置，已同步的视频与 STRM 文件会安全保留。',
                          confirmText: '删除任务',
                          danger: true,
                          action: async () => {
                            let auditId = ''
                            if (backendOnline) {
                              try {
                                const res = await api.deletePipeline(detailTask.id)
                                auditId = res?.auditId || ''
                              } catch (e: any) { toast.error(e.message); return false }
                            }
                            setTasks(prev => prev.filter(x => x.id !== detailTask.id))
                            setDetailTaskId(null)
                            toast.success('已删除任务配置', {
                              action: auditId
                                ? {
                                    label: '一键撤销',
                                    onClick: () => {
                                      void (async () => {
                                        try {
                                          await api.undoAudit(auditId)
                                          const boot = await api.bootstrap().catch(() => null)
                                          if (boot && Array.isArray(boot.runs)) setRuns(boot.runs)
                                          if (boot && Array.isArray(boot.pipelines)) {
                                            const nextRuns = Array.isArray(boot.runs) ? boot.runs : runsRef.current
                                            setTasks(hydrateTasksFromRuns(boot.pipelines.map(normalizePipeline), nextRuns))
                                          }
                                          if (boot && Array.isArray(boot.audit)) setAuditLog(boot.audit)
                                          toast.success('已撤销任务删除')
                                        } catch (e: any) { toast.error(`撤销失败：${e.message}`) }
                                      })()
                                    },
                                  }
                                : undefined,
                            })
                          },
                        })
                      }}
                      className="flex w-full items-center justify-between gap-2 rounded-lg px-3 py-2 text-left text-[13px] destructive-text transition-colors hover:bg-[hsl(var(--destructive-soft))]"
                    >
                      <span>删除任务</span>
                      <IconTrash className="h-3.5 w-3.5" />
                    </button>
                  </div>
                )}
              </div>

              <div className="relative flex items-center gap-1.5">
                {detailTask.status === 'running' || detailTask.status === 'queued' ? (
                  <KButton variant="primary" disabled={stoppingIds.includes(detailTask.id)} onClick={() => toggleRun(detailTask.id)}>
                    <IconStop className="h-3.5 w-3.5" /> {detailTask.status === 'running' ? '停止运行' : '取消排队'}
                  </KButton>
                ) : (
                  <>
                    <KButton variant="primary" disabled={startingIds.includes(detailTask.id)} onClick={() => { setRunMenuOpen(false); toggleRun(detailTask.id) }}>
                      <IconPlay className="h-3.5 w-3.5" /> 立即运行
                    </KButton>
                    <KButton
                      variant="outline"
                      size="icon"
                      className="h-9 w-9"
                      aria-label="更多运行方式"
                      aria-expanded={runMenuOpen}
                      onClick={e => {
                        e.stopPropagation()
                        setMoreMenuOpen(false)
                        setRunMenuOpen(v => !v)
                      }}
                    >
                      <IconChevronDown className="h-4 w-4" />
                    </KButton>
                    {runMenuOpen && (
                      <div
                        role="menu"
                        onClick={e => e.stopPropagation()}
                        className="anim-popover absolute bottom-full right-0 z-[120] mb-2 min-w-[172px] rounded-xl border border-border bg-popover p-1.5 shadow-lg"
                      >
                        <button
                          type="button"
                          role="menuitem"
                          onClick={() => {
                            setRunMenuOpen(false)
                            setSubdirInput('')
                            setSubdirDialogOpen(true)
                          }}
                          className="flex w-full items-center rounded-lg px-3 py-2 text-left text-[13px] text-foreground transition-colors hover:bg-muted"
                        >
                          运行指定子目录
                        </button>
                        <button
                          type="button"
                          role="menuitem"
                          onClick={() => {
                            setRunMenuOpen(false)
                            setConfirmState({
                              title: '强制覆盖重新运行',
                              desc: `将忽略已有记录，重新处理并覆盖「${detailTask.name}」的全部目标文件，确定继续吗？`,
                              confirmText: '确认运行',
                              danger: true,
                              action: async () => {
                                if (backendOnline) {
                                  try {
                                    const rec = await api.runPipeline(detailTask.id, { forceOverwrite: true })
                                    const isQueued = applyRunTriggerResult(detailTask.id, rec, '正在强制覆盖扫描...')
                                    toast.success(isQueued ? `已加入排队队列「${detailTask.name}」（强制覆盖）` : `已触发「${detailTask.name}」强制覆盖重新运行`)
                                  } catch (e: any) { toast.error(e.message); return false }
                                } else {
                                  toast.success(`已触发「${detailTask.name}」强制覆盖重新运行`)
                                }
                              },
                            })
                          }}
                          className="flex w-full items-center rounded-lg px-3 py-2 text-left text-[13px] text-foreground transition-colors hover:bg-muted"
                        >
                          强制覆盖重新运行
                        </button>
                      </div>
                    )}
                  </>
                )}
              </div>
            </>
          ) : undefined
        }
      >
        {detailTask && (
          <div
            className="flex min-h-0 flex-1 flex-col"
            onClick={() => {
              if (moreMenuOpen) setMoreMenuOpen(false)
              if (runMenuOpen) setRunMenuOpen(false)
            }}
          >
            <div className="shrink-0 px-6 pt-4">
              <KTabs
                variant="underline"
                layoutId="detail-dlg-thumb"
                value={detailTab}
                onValueChange={v => {
                  setDetailTab(v)
                  setMoreMenuOpen(false)
                  setRunMenuOpen(false)
                }}
                items={[
                  { value: 'live', label: '动态' },
                  { value: 'overview', label: '配置' },
                ]}
              />
            </div>

            <div className="min-h-0 flex-1 space-y-4 overflow-y-auto px-6 py-5 [scrollbar-gutter:stable]">
              {detailTab === 'live' && (
                <>
                  <div className="space-y-3 rounded-2xl border border-border/70 bg-subtle/75 p-4">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <StepChain steps={detailTask.steps} modules={detailTask.modules} workflowNodes={detailTask.workflow?.nodes} activeStep={detailTask.activeStep} isRunning={detailTask.status === 'running'} />
                      {renderStatus(detailTask)}
                    </div>
                    <KProgress
                      value={detailTask.status === 'running' ? detailTask.progress : detailTask.total > 0 ? Math.round((detailTask.done / detailTask.total) * 100) : 0}
                      indeterminate={detailTask.status === 'running' && detailTask.total === 0}
                      tone={detailTask.status === 'error' ? 'danger' : detailTask.status === 'offline' ? 'warning' : 'primary'}
                    />
                    <div className="flex flex-wrap items-center justify-between gap-2 text-[12px] text-muted-foreground num">
                      <span>已处理 {detailTask.done}/{detailTask.total} · 成功 {detailTask.ok} · 跳过 {detailTask.skip} · 失败 {detailTask.fail}</span>
                      <span>{detailTask.status === 'running' ? detailTask.speed : `上次 ${detailTask.lastRun}`}</span>
                    </div>
                  </div>
                  <div className="space-y-1.5">
                    <div className="text-[12.5px] font-medium text-muted-foreground">最近执行动态</div>
                    <div className="rounded-xl border border-border/70 bg-subtle/60 p-3.5 font-mono text-[12px] leading-relaxed text-foreground/85">
                      {liveLogs.filter(l => (l.taskId ? l.taskId === detailTask.id : l.task === detailTask.name)).slice(0, 6).map((l, idx) => (
                        <div key={idx} className="flex gap-2.5 py-0.5">
                          <span className="shrink-0 text-muted-foreground num">{l.t}</span>
                          <span className="break-words">{l.msg}</span>
                        </div>
                      ))}
                      {liveLogs.filter(l => (l.taskId ? l.taskId === detailTask.id : l.task === detailTask.name)).length === 0 && (
                        <div className="py-3 text-center font-sans text-[12.5px] text-muted-foreground">暂无执行日志</div>
                      )}
                    </div>
                  </div>
                </>
              )}

              {detailTab === 'overview' && (
                <div className="space-y-3 text-[13px]">
                  <div className="space-y-2 rounded-2xl border border-border/70 bg-subtle/75 p-4">
                    <div className="text-[12px] font-medium text-muted-foreground">执行模块</div>
                    <StepChain steps={detailTask.steps} modules={detailTask.modules} workflowNodes={detailTask.workflow?.nodes} />
                  </div>
                  <div className="space-y-1.5 rounded-2xl border border-border/70 bg-subtle/75 p-4">
                    <div className="text-[12px] font-medium text-muted-foreground">目录路径</div>
                    {(() => {
                      const ep = resolveWorkflowEndpoints(detailTask)
                      return (
                        <>
                          <div className="break-all">来源：{flowText(ep.srcStorage, ep.srcPath)}</div>
                          {!detailTask.workflow?.nodes?.length && detailTask.steps.includes('backup') && detailTask.steps.includes('strm') && (
                            <div className="break-all">中转：{flowText(detailTask.midStorage, detailTask.midPath)}</div>
                          )}
                          <div className="break-all">目标：{flowText(ep.dstStorage, ep.dstPath)}</div>
                        </>
                      )
                    })()}
                    {detailTask.steps.includes('refresh') && (
                      <div>媒体服务器：{detailTask.refresh.servers.join('、') || detailTask.mediaServer || '未指定'}</div>
                    )}
                  </div>
                  <div className="surface-tray grid grid-cols-1 gap-1.5 sm:grid-cols-2">
                    <div className="rounded-[12px] border border-border/70 bg-card p-3.5 shadow-[0_1px_2px_rgba(15,23,42,0.025)]">
                      <div className="text-[12px] text-muted-foreground">执行时间</div>
                      <div className="mt-1 font-medium text-foreground">{detailTask.scheduleText}</div>
                    </div>
                    <div className="rounded-[12px] border border-border/70 bg-card p-3.5 shadow-[0_1px_2px_rgba(15,23,42,0.025)]">
                      <div className="text-[12px] text-muted-foreground">保护策略</div>
                      <div className="mt-1 font-medium text-foreground num">
                        {detailTask.mountCheck ? '防掉盘已开' : '防掉盘未开'} · 最大删比例{' '}
                        {detailTask.safety.override
                          ? `${detailTask.safety.maxDeletePct}%`
                          : `${systemSettings.defaultMaxDeletePct ?? 30}%`}
                      </div>
                    </div>
                  </div>
                </div>
              )}
            </div>
          </div>
        )}
      </KDialog>

      {/* Run Specific Subdirectory Dialog */}
      <KDialog
        open={subdirDialogOpen && Boolean(detailTask)}
        onOpenChange={v => { if (!v && maintBusy !== 'subdir') setSubdirDialogOpen(false) }}
        title="运行指定子目录"
        className="!w-[min(440px,calc(100vw-24px))]"
        footer={
          <>
            <span />
            <div className="flex gap-2">
              <KButton variant="outline" disabled={maintBusy === 'subdir'} onClick={() => setSubdirDialogOpen(false)}>取消</KButton>
              <KButton
                variant="primary"
                disabled={maintBusy === 'subdir'}
                onClick={async () => {
                  if (!detailTask || maintBusy === 'subdir') return
                  const sub = subdirInput.trim()
                  if (!sub) { toast.error('请先填写子目录路径'); return }
                  setMaintBusy('subdir')
                  try {
                    if (backendOnline) {
                      const rec = await api.runPipeline(detailTask.id, { subpath: sub })
                      const isQueued = applyRunTriggerResult(detailTask.id, rec, `正在扫描子目录 ${sub}...`)
                      toast.success(isQueued ? `已加入排队队列（子目录「${sub}」）` : `已针对子目录「${sub}」启动增量运行`)
                    } else {
                      toast.success(`已针对子目录「${sub}」启动增量运行`)
                    }
                    setSubdirDialogOpen(false)
                  } catch (e: any) { toast.error(e.message) }
                  finally { setMaintBusy('') }
                }}
              >
                {maintBusy === 'subdir' ? '启动中...' : '立即运行'}
              </KButton>
            </div>
          </>
        }
      >
        <div className="space-y-3 p-5">
          <p className="text-[13px] text-muted-foreground">只扫描指定文件夹，避免全盘遍历</p>
          <KPathInput
            className="h-10 rounded-xl font-mono text-[12.5px]"
            placeholder="例如：2026新番/葬送的芙莉莲"
            value={subdirInput}
            onChange={setSubdirInput}
            storageId={detailTask ? resolveWorkflowEndpoints(detailTask).srcStorage : undefined}
            relativeTo={detailTask ? resolveWorkflowEndpoints(detailTask).srcPath : undefined}
            scene="subdir"
            allowCreateDir={false}
          />
        </div>
      </KDialog>

      <ConfirmModal
        open={Boolean(confirmState)}
        title={confirmState?.title || ''}
        desc={confirmState?.desc || ''}
        confirmText={confirmState?.confirmText}
        danger={confirmState?.danger}
        onCancel={() => setConfirmState(null)}
        onConfirm={async () => {
          const res = await confirmState?.action()
          if (res !== false) setConfirmState(null)
        }}
      />
    </div>
  )
}
