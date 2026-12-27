import React, { useEffect, useState } from 'react'
import {
  ArrowDown,
  ArrowLeft,
  ArrowRight,
  ArrowUp,
  ArrowsClockwise,
  ArrowsLeftRight,
  BracketsCurly,
  Broom,
  CaretDown,
  CloudArrowUp,
  Copy,
  CopySimple,
  DiceFive,
  Disc,
  FileCode,
  FilePlus,
  FilmStrip,
  FlagCheckered,
  FolderSimple,
  Funnel,
  Image as ImageIcon,
  Info,
  Plus,
  Sparkle,
  TextAa,
  Timer,
  Translate,
  Trash,
} from '@phosphor-icons/react'
import { toast } from 'sonner'
import {
  MODULE_CATALOG,
  STRM_MODE_INFO,
  makeDefaultTask,
  normalizePipeline,
  useApp,
  type ModuleDef,
  type ScheduleMode,
  type TaskItem,
  type TaskModule,
  type TaskModuleType,
  type TaskStep,
} from '@/data/store'
import { api } from '@/lib/api'
import {
  KButton,
  KCheckbox,
  KDialog,
  KInput,
  KSelect,
  KSwitch,
  KTabs,
  SwitchRow,
} from '@/components/kit/KitPrimitives'
import { cn, copyText } from '@/lib/utils'

const SERVER_OPTIONS = ['飞牛影视', 'Emby', 'Jellyfin', 'Plex']

const ACTION_MODULE_TYPES = new Set<TaskModuleType>([
  'file_sync',
  'strm_gen',
  'metadata_scrape',
  'metadata_complete',
  'metadata_zh',
  'media_refresh',
])

const SOURCE_REQUIRED_MODULES = new Set<TaskModuleType>([
  'file_sync',
  'strm_gen',
  'metadata_scrape',
])

const MODULE_DEP_HINT: Partial<Record<TaskModuleType, { need: TaskModuleType; label: string }>> = {
  source_cleanup: { need: 'file_sync', label: '文件同步' },
  sidecar_sync: { need: 'strm_gen', label: 'STRM 生成' },
  cover_extract: { need: 'strm_gen', label: 'STRM 生成' },
  strm_rename: { need: 'strm_gen', label: 'STRM 生成' },
  strm_rewrite: { need: 'strm_gen', label: 'STRM 生成' },
  iso_compat: { need: 'strm_gen', label: 'STRM 生成' },
}

const CATEGORY_ORDER = [
  { id: 'core', label: '核心同步' },
  { id: 'media', label: '元数据' },
  { id: 'rules', label: '命名与规则' },
  { id: 'notify', label: '后置与清理' },
]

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
  return parts.length === 5 && parts.every(p => /^[0-9*/,\-]+$/.test(p))
}

function ModuleIcon({ type, className }: { type: TaskModuleType; className?: string }) {
  switch (type) {
    case 'file_sync': return <CloudArrowUp className={className} weight="duotone" />
    case 'strm_gen': return <FilmStrip className={className} weight="duotone" />
    case 'sidecar_sync': return <CopySimple className={className} weight="duotone" />
    case 'metadata_scrape': return <Sparkle className={className} weight="duotone" />
    case 'metadata_complete': return <FilePlus className={className} weight="duotone" />
    case 'metadata_zh': return <Translate className={className} weight="duotone" />
    case 'cover_extract': return <ImageIcon className={className} weight="duotone" />
    case 'strm_rename': return <FileCode className={className} weight="duotone" />
    case 'strm_rewrite': return <ArrowsLeftRight className={className} weight="duotone" />
    case 'iso_compat': return <Disc className={className} weight="duotone" />
    case 'filename_fix': return <TextAa className={className} weight="duotone" />
    case 'keyword_filter': return <Funnel className={className} weight="duotone" />
    case 'rate_limit': return <Timer className={className} weight="duotone" />
    case 'media_refresh': return <ArrowsClockwise className={className} weight="duotone" />
    case 'source_cleanup': return <Broom className={className} weight="duotone" />
    default: return <Plus className={className} />
  }
}

const INTERVAL_CRON: Record<string, string> = {
  '每 15 分钟': '*/15 * * * *',
  '每 30 分钟': '*/30 * * * *',
  '每 2 小时': '0 */2 * * *',
  '每 6 小时': '0 */6 * * *',
}

type ActiveNode = 'basic' | 'add' | string

export function TaskModal() {
  const {
    taskModal,
    closeTaskModal,
    storages,
    mediaServers,
    setTasks,
    addAudit,
    setRoute,
    backendOnline,
    moduleCatalog,
    mediaWarp,
    systemSettings,
  } = useApp()

  const serverNames = mediaServers.length > 0 ? mediaServers.map(s => s.name) : SERVER_OPTIONS
  const catalog: ModuleDef[] = moduleCatalog?.length ? moduleCatalog : MODULE_CATALOG

  const [activeNode, setActiveNode] = useState<ActiveNode>('basic')
  const [draft, setDraft] = useState<TaskItem>(() => makeDefaultTask())
  const [advOverrideOpen, setAdvOverrideOpen] = useState(false)
  const [showPresets, setShowPresets] = useState(true)
  const [advCron, setAdvCron] = useState(false)
  const [cronDay, setCronDay] = useState('每天')
  const [cronTime, setCronTime] = useState('03:17')
  const [picker, setPicker] = useState<null | { field: 'src' | 'mid' | 'dst'; storageId: string; path: string }>(null)
  const [pickerDirs, setPickerDirs] = useState<Record<string, string[]>>({})
  const [pickerLoading, setPickerLoading] = useState(false)
  const [pickerError, setPickerError] = useState('')
  const [pickerReloadTick, setPickerReloadTick] = useState(0)
  const [newDirName, setNewDirName] = useState('')
  const [saving, setSaving] = useState(false)
  const [jsonOpen, setJsonOpen] = useState(false)
  const [jsonText, setJsonText] = useState('')

  useEffect(() => {
    if (taskModal.open) {
      setActiveNode('basic')
      setAdvOverrideOpen(false)
      setShowPresets(!taskModal.editing)
      setPicker(null)
      setPickerError('')
      const defId = storages[0]?.id
      const next = taskModal.editing
        ? normalizePipeline(JSON.parse(JSON.stringify(taskModal.editing)))
        : makeDefaultTask(taskModal.preset, defId)
      setDraft(next)
      if (next.scheduleMode === 'cron') {
        const parsed = parseStandardCron(next.cronExpr)
        if (parsed.ok) {
          setCronDay(parsed.day)
          setCronTime(parsed.time)
          setAdvCron(false)
        } else {
          setCronDay('每天')
          setCronTime('03:17')
          setAdvCron(Boolean(next.cronExpr))
        }
      } else {
        setCronDay('每天')
        setCronTime('03:17')
        setAdvCron(false)
      }
    }
  }, [taskModal.open, taskModal.editing, taskModal.preset])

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
        const dirs = items.filter(x => x.isDir).map(x => x.name)
        setPickerDirs(prev => ({ ...prev, [key]: dirs }))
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

  const hasBackup = draft.modules.some(m => m.enabled && m.type === 'file_sync')
  const hasStrm = draft.modules.some(m => m.enabled && m.type === 'strm_gen')
  const needsSource = draft.modules.some(m => m.enabled && SOURCE_REQUIRED_MODULES.has(m.type))
  const srcStorageObj = storages.find(s => s.id === draft.srcStorage)
  const storageOpts = storages.map(s => ({ value: s.id, label: s.name }))

  const actionMods = draft.modules.filter(m => ACTION_MODULE_TYPES.has(m.type))
  const ruleMods = draft.modules.filter(m => !ACTION_MODULE_TYPES.has(m.type))

  const addModule = (def: ModuleDef) => {
    const id = `mod_${def.type}_${Date.now().toString(36)}`
    const nextMod: TaskModule = {
      id,
      type: def.type,
      enabled: true,
      order: draft.modules.length,
      config: JSON.parse(JSON.stringify(def.defaultConfig || {})),
    }
    setDraft(d => {
      const merged = [...d.modules, nextMod]
      const actions = merged.filter(m => ACTION_MODULE_TYPES.has(m.type))
      const rules = merged.filter(m => !ACTION_MODULE_TYPES.has(m.type))
      return { ...d, modules: [...actions, ...rules].map((m, i) => ({ ...m, order: i })) }
    })
    setActiveNode(id)
    setPicker(null)
    toast.success(`已添加「${def.name}」`)
  }

  const ensureDependency = (needType: TaskModuleType) => {
    const existing = draft.modules.find(m => m.type === needType)
    if (existing) {
      setDraft(d => ({
        ...d,
        modules: d.modules.map(m => (m.id === existing.id ? { ...m, enabled: true } : m)),
      }))
      toast.success(`已启用依赖模块「${catalog.find(c => c.type === needType)?.name || needType}」`)
      return
    }
    const def = catalog.find(c => c.type === needType)
    if (!def) return
    const id = `mod_${def.type}_${Date.now().toString(36)}`
    const nextMod: TaskModule = {
      id,
      type: def.type,
      enabled: true,
      order: 0,
      config: JSON.parse(JSON.stringify(def.defaultConfig || {})),
    }
    setDraft(d => {
      const actions = [nextMod, ...d.modules.filter(m => ACTION_MODULE_TYPES.has(m.type))]
      const rules = d.modules.filter(m => !ACTION_MODULE_TYPES.has(m.type))
      return { ...d, modules: [...actions, ...rules].map((m, i) => ({ ...m, order: i })) }
    })
    toast.success(`已补齐依赖模块「${def.name}」`)
  }

  const removeModule = (id: string) => {
    if (draft.modules.length <= 1) {
      toast.warning('任务至少需要保留一个执行模块')
      return
    }
    setDraft(d => ({
      ...d,
      modules: d.modules.filter(m => m.id !== id).map((m, i) => ({ ...m, order: i })),
    }))
    if (activeNode === id) setActiveNode('basic')
  }

  const moveActionModule = (actionIndex: number, delta: -1 | 1) => {
    const target = actionIndex + delta
    if (target < 0 || target >= actionMods.length) return
    setDraft(d => {
      const actions = d.modules.filter(m => ACTION_MODULE_TYPES.has(m.type))
      const rules = d.modules.filter(m => !ACTION_MODULE_TYPES.has(m.type))
      const [item] = actions.splice(actionIndex, 1)
      actions.splice(target, 0, item)
      return { ...d, modules: [...actions, ...rules].map((m, i) => ({ ...m, order: i })) }
    })
  }

  const updateModuleConfig = (id: string, patch: Record<string, any>) => {
    setDraft(d => ({
      ...d,
      modules: d.modules.map(m => (m.id === id ? { ...m, config: { ...m.config, ...patch } } : m)),
    }))
  }

  const applyPreset = (types: TaskModuleType[], label: string) => {
    const nextMods: TaskModule[] = types.map((t, idx) => {
      const def = catalog.find(c => c.type === t) || MODULE_CATALOG[0]
      return {
        id: `mod_${t}_${idx}_${Date.now().toString(36)}`,
        type: t,
        enabled: true,
        order: idx,
        config: JSON.parse(JSON.stringify(def.defaultConfig || {})),
      }
    })
    const actions = nextMods.filter(m => ACTION_MODULE_TYPES.has(m.type))
    const rules = nextMods.filter(m => !ACTION_MODULE_TYPES.has(m.type))
    setDraft(d => ({ ...d, modules: [...actions, ...rules].map((m, i) => ({ ...m, order: i })) }))
    setShowPresets(false)
    toast.success(`已应用「${label}」工作流模板`)
  }

  const syncDraftForSave = (d: TaskItem): TaskItem => {
    const stepsSet = new Set<TaskStep>()
    let nextBackup = { ...d.backup, cleanEnabled: false }
    let nextStrm = { ...d.strm, sub: false, img: false, nfo: false, other: false, syncDeleteCloud: false, updateMode: 'incremental' as 'incremental' | 'sync' }
    let nextMeta = { ...d.metadata }
    let nextRefresh = { ...d.refresh, servers: [] as string[] }
    const orderedMods = [
      ...d.modules.filter(m => ACTION_MODULE_TYPES.has(m.type)),
      ...d.modules.filter(m => !ACTION_MODULE_TYPES.has(m.type)),
    ].map((m, i) => ({ ...m, order: i }))

    for (const m of orderedMods) {
      if (!m.enabled) continue
      if (m.type === 'file_sync') {
        stepsSet.add('backup')
        const rawTh = Number(m.config.threads)
        nextBackup = {
          ...nextBackup,
          ...m.config,
          threads: Number.isFinite(rawTh) ? Math.max(1, Math.min(8, Math.round(rawTh))) : 2,
          ifMissing: m.config.ifMissing !== false,
          ifSizeDiff: Boolean(m.config.ifSizeDiff),
          ifNewer: m.config.ifNewer !== false,
          forceOverwrite: Boolean(m.config.forceOverwrite),
          slowMode: Boolean(m.config.slowMode),
        }
      } else if (m.type === 'strm_gen') {
        stepsSet.add('strm')
        const um = m.config.updateMode === 'sync' ? 'sync' : 'incremental'
        nextStrm = {
          ...nextStrm,
          format: m.config.format || nextStrm.format,
          customBase: m.config.customBase ?? nextStrm.customBase,
          overrideServer: m.config.overrideServer ?? nextStrm.overrideServer,
          structure: m.config.structure || nextStrm.structure,
          updateMode: um,
          dirTimeCheck: m.config.dirTimeCheck !== false,
          urlEncode: m.config.urlEncode !== false,
          bdmvMerge: m.config.bdmvMerge !== false,
          overwrite: Boolean(m.config.overwrite),
          keepLocalAsset: m.config.keepLocalAsset !== false,
          keepLocal: m.config.keepLocalAsset !== false,
          syncDeleteCloud: um === 'sync',
        }
      } else if (m.type === 'sidecar_sync') {
        nextStrm = {
          ...nextStrm,
          sub: m.config.sub !== false,
          img: m.config.img !== false,
          nfo: m.config.nfo !== false,
          other: Boolean(m.config.other),
        }
      } else if (m.type === 'metadata_scrape' || m.type === 'metadata_complete' || m.type === 'metadata_zh') {
        stepsSet.add('metadata')
        if (m.type === 'metadata_scrape') {
          nextMeta = {
            ...nextMeta,
            ...m.config,
            writeNfo: m.config.writeNfo !== false,
            downloadPoster: m.config.downloadPoster !== false,
            keepExisting: m.config.keepExisting !== false,
          }
        }
      } else if (m.type === 'media_refresh') {
        stepsSet.add('refresh')
        nextRefresh = { ...nextRefresh, ...m.config, servers: Array.isArray(m.config.servers) ? m.config.servers : [] }
      } else if (m.type === 'source_cleanup') {
        const days = Number(m.config.cleanDays)
        const depth = Number(m.config.maxParentDepth)
        nextBackup = {
          ...nextBackup,
          cleanEnabled: true,
          cleanDays: Number.isFinite(days) ? Math.max(0, Math.round(days)) : 7,
          cleanBase: m.config.cleanBase || 'synced',
          removeEmptyParent: m.config.removeEmptyParent !== false,
          maxParentDepth: Number.isFinite(depth) ? Math.max(0, Math.min(6, Math.round(depth))) : 2,
          forceRemoveNonEmpty: Boolean(m.config.forceRemoveNonEmpty),
        }
      }
    }
    const steps: TaskStep[] = (['backup', 'strm', 'metadata', 'refresh'] as TaskStep[]).filter(s => stepsSet.has(s))
    return {
      ...d,
      modules: orderedMods,
      steps: steps.length ? steps : [],
      backup: nextBackup,
      strm: nextStrm,
      metadata: nextMeta,
      refresh: nextRefresh,
      mediaServer: stepsSet.has('refresh') ? nextRefresh.servers[0] || '' : '',
    }
  }

  const save = async () => {
    const finalName = draft.name.trim()
    if (draft.modules.length === 0) {
      toast.error('请至少添加一个工作流模块')
      setActiveNode('add')
      return
    }
    if (!draft.modules.some(m => m.enabled)) {
      toast.error('请至少启用一个执行模块')
      setActiveNode(draft.modules[0].id)
      return
    }
    if (!finalName) {
      toast.error('请先填写任务名称')
      setActiveNode('basic')
      return
    }
    if (needsSource && (!draft.srcStorage || !draft.srcPath.trim())) {
      toast.error('请选择来源存储并填写来源目录路径')
      setActiveNode('basic')
      return
    }
    if (hasBackup && hasStrm && (!draft.midStorage || !draft.midPath.trim())) {
      toast.error('请选择中转网盘并填写中转目录路径')
      setActiveNode('basic')
      return
    }
    if (!draft.dstStorage || !draft.dstPath.trim()) {
      toast.error('请选择目标存储并填写输出目录路径')
      setActiveNode('basic')
      return
    }
    if (draft.scheduleMode === 'cron' && advCron && !isValidCron5(draft.cronExpr)) {
      toast.error('Cron 表达式需为标准 5 段格式（如 17 3 * * *）')
      setActiveNode('basic')
      return
    }
    if (draft.filter.override && draft.filter.ignoreRegex.trim()) {
      try {
        new RegExp(draft.filter.ignoreRegex.trim())
      } catch {
        toast.error('排除路径正则表达式语法有误')
        setActiveNode('basic')
        setAdvOverrideOpen(true)
        return
      }
    }
    for (const m of draft.modules) {
      if (!m.enabled) continue
      if (m.type === 'strm_gen' && (m.config.format || 'fileid') === 'custom' && !String(m.config.customBase || '').trim()) {
        toast.error('选择「自定义地址前缀」时请填写前缀地址')
        setActiveNode(m.id)
        return
      }
      if (m.type === 'strm_rewrite' && m.config.regex && String(m.config.from || '').trim()) {
        try {
          new RegExp(String(m.config.from))
        } catch {
          toast.error('链接替换正则表达式语法有误')
          setActiveNode(m.id)
          return
        }
      }
      if (m.type === 'keyword_filter' && m.config.useRegex && String(m.config.words || '').trim()) {
        const parts = String(m.config.words).split(/[,，]/).map(s => s.trim()).filter(Boolean)
        for (const w of parts) {
          try {
            new RegExp(w)
          } catch {
            toast.error(`关键词正则「${w}」语法有误`)
            setActiveNode(m.id)
            return
          }
        }
      }
      if (m.type === 'rate_limit') {
        const minV = Number(m.config.minMs ?? 180)
        const maxV = Number(m.config.maxMs ?? 420)
        if (!Number.isFinite(minV) || !Number.isFinite(maxV) || minV < 0 || maxV < minV) {
          toast.error('请求限速须满足 0 ≤ 最小延时 ≤ 最大延时')
          setActiveNode(m.id)
          return
        }
      }
      if (m.type === 'media_refresh') {
        const srvs = Array.isArray(m.config.servers) ? m.config.servers : []
        if (srvs.length === 0) {
          toast.error('「自动刷新」请至少勾选 1 台媒体服务器，或禁用该模块')
          setActiveNode(m.id)
          return
        }
      }
    }

    const nextStatus = !draft.enabled ? 'paused' : (draft.status === 'paused' ? 'idle' : (draft.status || 'idle'))
    const normalized = syncDraftForSave({ ...draft, name: finalName, status: nextStatus })
    setSaving(true)
    try {
      if (backendOnline) {
        const saved = normalizePipeline(await api.savePipeline(normalized))
        setTasks(prev => (taskModal.editing ? prev.map(x => (x.id === saved.id ? saved : x)) : [saved, ...prev]))
        toast.success(taskModal.editing ? `已保存「${saved.name}」` : `已创建「${saved.name}」`)
      } else {
        setTasks(prev => {
          const exists = prev.some(x => x.id === normalized.id)
          if (exists) return prev.map(x => (x.id === normalized.id ? normalized : x))
          return [normalized, ...prev]
        })
        addAudit(taskModal.editing ? `编辑了任务「${finalName}」` : `创建了任务「${finalName}」`, '任务管理', false)
        toast.success(taskModal.editing ? `已保存「${finalName}」` : `已创建「${finalName}」`)
      }
      closeTaskModal()
    } catch (e: any) {
      toast.error(`保存失败：${e.message}`)
    } finally {
      setSaving(false)
    }
  }

  const openPicker = (field: 'src' | 'mid' | 'dst') => {
    const storageId = field === 'src' ? draft.srcStorage : field === 'mid' ? draft.midStorage : draft.dstStorage
    const cur = field === 'src' ? draft.srcPath : field === 'mid' ? draft.midPath : draft.dstPath
    setPicker({ field, storageId, path: cur || '/' })
    setNewDirName('')
  }

  const selectPickerPath = (p: string) => {
    if (!picker) return
    if (picker.field === 'src') setDraft(d => ({ ...d, srcPath: p }))
    else if (picker.field === 'mid') setDraft(d => ({ ...d, midPath: p }))
    else setDraft(d => ({ ...d, dstPath: p }))
    setPicker(null)
  }

  const buildStrmPreview = (cfg: Record<string, any>) => {
    const fmt = (cfg.format || 'fileid') as 'fileid' | 'path' | 'direct' | 'custom'
    const base = (String(cfg.overrideServer || '').trim() || mediaWarp.baseUrl || 'http://127.0.0.1:8086').replace(/\/$/, '')
    if (fmt === 'fileid') return `${base}/play/id/pan123/89421740?exp=1770000000&sig=9a7e`
    if (fmt === 'path') return `${base}/play/path/openlist/movies/Dune.2024.mkv?exp=1770000000&sig=9a7e`
    if (fmt === 'direct') return `http://openlist:5244/d/movies/Dune.2024.mkv`
    const custom = String(cfg.customBase || '').trim() || 'https://media.example.com'
    return `${custom.replace(/\/$/, '')}/movies/Dune.2024.mkv`
  }

  const activeModIdx = draft.modules.findIndex(m => m.id === activeNode)
  const activeMod = activeModIdx >= 0 ? draft.modules[activeModIdx] : null
  const activeModDef = activeMod ? catalog.find(c => c.type === activeMod.type) : null
  const activeActionIdx = activeMod ? actionMods.findIndex(m => m.id === activeMod.id) : -1
  const activeDepHint = activeMod ? MODULE_DEP_HINT[activeMod.type] : undefined
  const activeDepSatisfied = !activeDepHint || draft.modules.some(m => m.enabled && m.type === activeDepHint.need)

  const renderPolicyOverrides = () => {
    const ovFilter = Boolean(draft.filter.override)
    const ovSafety = Boolean(draft.safety.override)
    return (
      <div className="mt-4 overflow-hidden rounded-xl border border-border bg-subtle/40">
        <button
          type="button"
          onClick={() => setAdvOverrideOpen(v => !v)}
          className="flex h-10 w-full items-center justify-between gap-2 px-3.5 text-left text-[12.5px] font-medium text-muted-foreground hover:bg-subtle hover:text-foreground"
        >
          <span>
            高级：自定义过滤与防误删策略
            <span className="ml-1.5 text-[11.5px] opacity-75">
              （{ovFilter || ovSafety ? '已开启任务级覆盖' : '继承全局默认策略'}）
            </span>
          </span>
          <CaretDown className={cn('h-3.5 w-3.5 shrink-0 transition-transform duration-150', advOverrideOpen && 'rotate-180')} />
        </button>
        {advOverrideOpen && (
          <div className="anim-acc space-y-3 border-t border-border/70 bg-card p-3.5">
            <SwitchRow
              title="覆盖全局扫描与过滤默认值"
              desc={`默认：扫描并发 ${systemSettings.defaultScanConc ?? 3} / 元数据并发 ${systemSettings.defaultSubConc ?? 2} / 延时 ${systemSettings.defaultDelayMs ?? 300}ms`}
              checked={ovFilter}
              onCheckedChange={v =>
                setDraft(d => ({
                  ...d,
                  filter: {
                    ...d.filter,
                    override: v,
                    ...(v
                      ? {
                          scanConc: d.filter.scanConc || Number(systemSettings.defaultScanConc ?? 3),
                          subConc: d.filter.subConc || Number(systemSettings.defaultSubConc ?? 2),
                          delayMs: d.filter.delayMs || Number(systemSettings.defaultDelayMs ?? 300),
                        }
                      : {}),
                  },
                }))
              }
            />
            {ovFilter && (
              <>
                <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-3">
                  <div className="space-y-1">
                    <label className="text-[11.5px] text-muted-foreground">扫描并发</label>
                    <KInput
                      type="number" min={0} max={16} className="num"
                      placeholder={`默认 ${systemSettings.defaultScanConc ?? 3}`}
                      value={draft.filter.scanConc === 0 ? '' : draft.filter.scanConc}
                      onChange={e => setDraft(d => ({ ...d, filter: { ...d.filter, scanConc: e.target.value === '' ? 0 : Math.max(0, Math.min(16, Number(e.target.value))) } }))}
                    />
                  </div>
                  <div className="space-y-1">
                    <label className="text-[11.5px] text-muted-foreground">元数据并发</label>
                    <KInput
                      type="number" min={0} max={16} className="num"
                      placeholder={`默认 ${systemSettings.defaultSubConc ?? 2}`}
                      value={draft.filter.subConc === 0 ? '' : draft.filter.subConc}
                      onChange={e => setDraft(d => ({ ...d, filter: { ...d.filter, subConc: e.target.value === '' ? 0 : Math.max(0, Math.min(16, Number(e.target.value))) } }))}
                    />
                  </div>
                  <div className="space-y-1">
                    <label className="text-[11.5px] text-muted-foreground">请求延时 (ms，0 关闭)</label>
                    <KInput
                      type="number" min={0} max={10000} className="num"
                      value={draft.filter.delayMs}
                      onChange={e => setDraft(d => ({ ...d, filter: { ...d.filter, delayMs: e.target.value === '' ? 0 : Math.max(0, Math.min(10000, Number(e.target.value))) } }))}
                    />
                  </div>
                </div>
                <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
                  <div className="space-y-1">
                    <label className="text-[11.5px] text-muted-foreground">排除路径正则</label>
                    <KInput className="font-mono text-[12px]" placeholder={systemSettings.defaultIgnoreRegex || '(^|/)@eaDir($|/)'} value={draft.filter.ignoreRegex} onChange={e => setDraft(d => ({ ...d, filter: { ...d.filter, ignoreRegex: e.target.value } }))} />
                  </div>
                  <div className="space-y-1">
                    <label className="text-[11.5px] text-muted-foreground">最小视频体积 (MB)</label>
                    <KInput type="number" min={0} className="num" value={draft.filter.minSize} placeholder="0 为不限制" onChange={e => setDraft(d => ({ ...d, filter: { ...d.filter, minSize: e.target.value, minUnit: 'MB' } }))} />
                  </div>
                </div>
                <SwitchRow
                  title="延时随机抖动"
                  desc="在请求延时基础上浮动，降低固定频率风控"
                  checked={draft.filter.jitter !== false}
                  onCheckedChange={v => setDraft(d => ({ ...d, filter: { ...d.filter, jitter: v } }))}
                />
              </>
            )}

            <div className="h-px bg-border/70" />
            <SwitchRow
              title="防掉盘保护"
              desc="本地挂载丢失标识文件时自动暂停"
              checked={draft.mountCheck}
              onCheckedChange={v => setDraft(d => ({ ...d, mountCheck: v }))}
            />
            {draft.mountCheck && (
              <div className="space-y-1">
                <label className="text-[11.5px] text-muted-foreground">挂载标识文件</label>
                <KInput className="font-mono text-[12px]" value={draft.mountFile} placeholder=".mount_ok" onChange={e => setDraft(d => ({ ...d, mountFile: e.target.value }))} />
              </div>
            )}

            <div className="h-px bg-border/70" />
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
                    ...(v
                      ? {
                          maxDeletePct: d.safety.maxDeletePct || Number(systemSettings.defaultMaxDeletePct ?? 30),
                          minFileCount: d.safety.minFileCount || Number(systemSettings.defaultMinFileCount ?? 100),
                          graceRuns: d.safety.graceRuns || Number(systemSettings.defaultGraceRuns ?? 3),
                        }
                      : {}),
                  },
                }))
              }
            />
            {ovSafety && (
              <>
                <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-3">
                  <div className="space-y-1">
                    <label className="text-[11.5px] text-muted-foreground">最大删除比例 (%)</label>
                    <KInput
                      type="number" min={0} max={100} className="num"
                      placeholder={`默认 ${systemSettings.defaultMaxDeletePct ?? 30}`}
                      value={draft.safety.maxDeletePct === 0 ? '' : draft.safety.maxDeletePct}
                      onChange={e => setDraft(d => ({ ...d, safety: { ...d.safety, maxDeletePct: e.target.value === '' ? 0 : Math.max(0, Math.min(100, Number(e.target.value))) } }))}
                    />
                  </div>
                  <div className="space-y-1">
                    <label className="text-[11.5px] text-muted-foreground">保护起算文件数</label>
                    <KInput
                      type="number" min={0} className="num"
                      placeholder={`默认 ${systemSettings.defaultMinFileCount ?? 100}`}
                      value={draft.safety.minFileCount === 0 ? '' : draft.safety.minFileCount}
                      onChange={e => setDraft(d => ({ ...d, safety: { ...d.safety, minFileCount: e.target.value === '' ? 0 : Math.max(0, Number(e.target.value)) } }))}
                    />
                  </div>
                  <div className="space-y-1">
                    <label className="text-[11.5px] text-muted-foreground">连续缺失确认次数</label>
                    <KInput
                      type="number" min={0} max={20} className="num"
                      placeholder={`默认 ${systemSettings.defaultGraceRuns ?? 3}`}
                      value={draft.safety.graceRuns === 0 ? '' : draft.safety.graceRuns}
                      onChange={e => setDraft(d => ({ ...d, safety: { ...d.safety, graceRuns: e.target.value === '' ? 0 : Math.max(0, Math.min(20, Number(e.target.value))) } }))}
                    />
                  </div>
                </div>
                <div className="grid grid-cols-1 gap-x-4 sm:grid-cols-2">
                  <SwitchRow title="扫描异常时禁止删除" checked={draft.safety.blockOnError !== false} onCheckedChange={v => setDraft(d => ({ ...d, safety: { ...d.safety, blockOnError: v } }))} />
                  <SwitchRow title="平铺重名时禁止删除" checked={draft.safety.blockFlatConflict !== false} onCheckedChange={v => setDraft(d => ({ ...d, safety: { ...d.safety, blockFlatConflict: v } }))} />
                </div>
              </>
            )}
          </div>
        )}
      </div>
    )
  }

  return (
    <KDialog
      open={taskModal.open}
      onOpenChange={v => !v && closeTaskModal()}
      title={taskModal.editing ? `编辑工作流 · ${draft.name || '未命名任务'}` : '新建工作流任务'}
      className="modal-task-frame"
      footer={
        <>
          <div className="flex items-center gap-2.5 text-[13px] text-foreground">
            <KSwitch
              checked={draft.enabled}
              onCheckedChange={v => setDraft(d => ({ ...d, enabled: v }))}
              aria-label="启用此任务"
            />
            <span>启用此任务</span>
            <span className="hidden text-[12px] text-muted-foreground sm:inline">
              · 共 {draft.modules.filter(m => m.enabled).length} 个生效模块
            </span>
          </div>
          <div className="flex items-center gap-2">
            <KButton
              variant="ghost"
              size="sm"
              title="查看、复制或导入工作流 JSON（方便 AI 编排）"
              onClick={() => {
                const payload = {
                  name: draft.name,
                  scheduleMode: draft.scheduleMode,
                  cronExpr: draft.cronExpr,
                  srcStorage: draft.srcStorage,
                  srcPath: draft.srcPath,
                  midStorage: draft.midStorage,
                  midPath: draft.midPath,
                  dstStorage: draft.dstStorage,
                  dstPath: draft.dstPath,
                  modules: draft.modules.map((m, i) => ({ type: m.type, enabled: m.enabled, order: i, config: m.config })),
                  filter: draft.filter,
                  safety: draft.safety,
                }
                setJsonText(JSON.stringify(payload, null, 2))
                setJsonOpen(true)
              }}
            >
              <BracketsCurly className="h-3.5 w-3.5" /> JSON
            </KButton>
            <KButton variant="outline" onClick={closeTaskModal}>取消</KButton>
            <KButton variant="primary" disabled={saving} onClick={save}>
              {saving ? '保存中...' : '保存任务'}
            </KButton>
          </div>
        </>
      }
    >
      <div className="flex min-h-0 flex-1 flex-col sm:grid sm:grid-cols-[232px_minmax(0,1fr)]">
        {/* Left: Visual Guided Workflow Rail */}
        <aside className="relative flex shrink-0 flex-col border-b border-border bg-subtle sm:min-h-0 sm:border-b-0 sm:border-r">
          <div className="flex items-center gap-1.5 overflow-x-auto p-3 pr-14 sm:flex-1 sm:flex-col sm:items-stretch sm:gap-0 sm:overflow-y-auto sm:pr-3">
            {/* Fixed start node */}
            <button
              type="button"
              onClick={() => { setPicker(null); setActiveNode('basic') }}
              className={cn(
                'flex shrink-0 items-center gap-2.5 rounded-xl border px-3 py-2 text-left transition-colors sm:w-full',
                activeNode === 'basic' && !picker
                  ? 'border-primary/45 bg-card text-foreground shadow-sm'
                  : 'border-transparent text-muted-foreground hover:bg-card/70 hover:text-foreground',
              )}
            >
              <span className={cn('grid h-6 w-6 shrink-0 place-items-center rounded-full', activeNode === 'basic' && !picker ? 'bg-primary-soft primary-text' : 'bg-muted text-muted-foreground')}>
                <FlagCheckered className="h-3.5 w-3.5" weight="bold" />
              </span>
              <div className="min-w-0 flex-1">
                <div className="truncate text-[13px] font-semibold">基础与触发</div>
                <div className="hidden truncate text-[11px] text-muted-foreground sm:block">
                  {draft.scheduleText || '手动 / 定时'}
                </div>
              </div>
            </button>

            {/* Ordered Action Modules */}
            {actionMods.length > 0 && (
              <div className="hidden px-2.5 pb-1 pt-3 text-[10.5px] font-semibold tracking-wide text-muted-foreground/75 sm:block">
                执行步骤（按序执行）
              </div>
            )}
            {actionMods.map((mod, idx) => {
              const def = catalog.find(c => c.type === mod.type)
              const active = activeNode === mod.id && !picker
              return (
                <React.Fragment key={mod.id}>
                  <div
                    onClick={() => { setPicker(null); setActiveNode(mod.id) }}
                    className={cn(
                      'group relative flex shrink-0 cursor-pointer items-center gap-2 rounded-xl border px-2.5 py-2 transition-colors sm:w-full',
                      active
                        ? 'border-primary/45 bg-card text-foreground shadow-sm'
                        : 'border-transparent text-muted-foreground hover:bg-card/70 hover:text-foreground',
                      !mod.enabled && 'opacity-50',
                    )}
                  >
                    <span
                      className={cn(
                        'grid h-5 w-5 shrink-0 place-items-center rounded-full text-[11px] font-semibold num',
                        active ? 'bg-primary text-primary-foreground' : 'bg-muted text-foreground/75 ring-1 ring-border',
                      )}
                    >
                      {idx + 1}
                    </span>
                    <ModuleIcon type={mod.type} className={cn('h-4 w-4 shrink-0', active ? 'primary-text' : 'text-muted-foreground')} />
                    <span className="flex-1 truncate text-[13px] font-medium">{def?.short || def?.name || mod.type}</span>
                    <div
                      className="pointer-events-none absolute right-1.5 top-1/2 hidden -translate-y-1/2 items-center gap-0.5 rounded-lg bg-card/95 pl-2 opacity-0 shadow-sm backdrop-blur-sm transition-opacity sm:flex sm:group-hover:pointer-events-auto sm:group-hover:opacity-100 sm:group-focus-within:pointer-events-auto sm:group-focus-within:opacity-100"
                      onClick={e => e.stopPropagation()}
                    >
                      <button
                        type="button"
                        disabled={idx === 0}
                        onClick={() => moveActionModule(idx, -1)}
                        className="grid h-5 w-5 place-items-center rounded text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-25"
                        title="上移"
                      >
                        <ArrowUp className="h-3 w-3" />
                      </button>
                      <button
                        type="button"
                        disabled={idx === actionMods.length - 1}
                        onClick={() => moveActionModule(idx, 1)}
                        className="grid h-5 w-5 place-items-center rounded text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-25"
                        title="下移"
                      >
                        <ArrowDown className="h-3 w-3" />
                      </button>
                    </div>
                  </div>
                  {idx < actionMods.length - 1 && (
                    <div className="hidden h-2 w-6 justify-center sm:flex">
                      <span className="h-full w-px bg-border" />
                    </div>
                  )}
                </React.Fragment>
              )
            })}

            {/* Rules & Extension Modules */}
            {ruleMods.length > 0 && (
              <div className="hidden px-2.5 pb-1 pt-3 text-[10.5px] font-semibold tracking-wide text-muted-foreground/75 sm:block">
                规则与扩展
              </div>
            )}
            <div className="flex shrink-0 gap-1.5 sm:flex-col sm:gap-1">
              {ruleMods.map(mod => {
                const def = catalog.find(c => c.type === mod.type)
                const active = activeNode === mod.id && !picker
                return (
                  <button
                    key={mod.id}
                    type="button"
                    onClick={() => { setPicker(null); setActiveNode(mod.id) }}
                    className={cn(
                      'flex shrink-0 items-center gap-2 rounded-xl border px-2.5 py-2 text-left transition-colors sm:w-full',
                      active
                        ? 'border-primary/45 bg-card text-foreground shadow-sm'
                        : 'border-transparent text-muted-foreground hover:bg-card/70 hover:text-foreground',
                      !mod.enabled && 'opacity-50',
                    )}
                  >
                    <ModuleIcon type={mod.type} className={cn('h-4 w-4 shrink-0', active ? 'primary-text' : 'text-muted-foreground')} />
                    <span className="flex-1 truncate text-[13px] font-medium">{def?.short || def?.name || mod.type}</span>
                  </button>
                )
              })}
            </div>

            {/* Add module node */}
            <button
              type="button"
              onClick={() => { setPicker(null); setActiveNode('add') }}
              className={cn(
                'mt-0 flex shrink-0 items-center justify-center gap-1.5 rounded-xl border border-dashed px-3 py-2 text-[12.5px] font-medium transition-colors sm:mt-3 sm:w-full',
                activeNode === 'add' && !picker
                  ? 'border-primary bg-primary-soft primary-text'
                  : 'border-border bg-card/60 text-muted-foreground hover:border-primary/50 hover:text-foreground',
              )}
            >
              <Plus className="h-3.5 w-3.5" weight="bold" />
              <span>添加模块</span>
            </button>
          </div>
          {/* Mobile pinned quick-add trigger with solid backing so scrolling pills never bleed through */}
          <div className="pointer-events-none absolute inset-y-0 right-0 flex items-center border-l border-border/60 bg-subtle px-2.5 sm:hidden">
            <button
              type="button"
              onClick={() => { setPicker(null); setActiveNode('add') }}
              title="添加模块"
              className={cn(
                'pointer-events-auto grid h-8 w-8 place-items-center rounded-lg border shadow-sm transition-colors',
                activeNode === 'add' && !picker
                  ? 'border-primary bg-primary-soft primary-text'
                  : 'border-border bg-card text-foreground',
              )}
            >
              <Plus className="h-4 w-4" weight="bold" />
            </button>
          </div>
        </aside>

        {/* Right: Focused Step Configuration Area */}
        <div className="min-h-0 flex-1 overflow-y-auto px-6 py-5 [scrollbar-gutter:stable]">
          {picker ? (
            <div className="space-y-4">
              <div className="flex items-center justify-between gap-2">
                <KButton variant="outline" size="sm" onClick={() => setPicker(null)}>
                  <ArrowLeft className="h-3.5 w-3.5" /> 返回配置
                </KButton>
                <span className="truncate font-mono text-[12px] text-muted-foreground">
                  {storages.find(s => s.id === picker.storageId)?.name} : {picker.path}
                </span>
              </div>
              <div className="divide-y divide-border/70 rounded-xl border border-border bg-card">
                {picker.path !== '/' && (
                  <button
                    type="button"
                    onClick={() => {
                      const parts = picker.path.split('/').filter(Boolean)
                      parts.pop()
                      setPicker(p => p ? { ...p, path: '/' + parts.join('/') } : null)
                    }}
                    className="flex h-10 w-full items-center gap-2.5 px-4 text-left text-[13px] text-muted-foreground hover:bg-subtle"
                  >
                    <ArrowLeft className="h-3.5 w-3.5" /> 返回上一级
                  </button>
                )}
                {backendOnline && pickerLoading && (
                  <div className="flex items-center justify-center gap-2 px-4 py-8 text-[12.5px] text-muted-foreground">
                    <ArrowsClockwise className="h-4 w-4 animate-spin primary-text" />
                    <span>正在读取目录列表...</span>
                  </div>
                )}
                {backendOnline && !pickerLoading && pickerError && (
                  <div className="flex flex-col items-center gap-2 px-4 py-6 text-center">
                    <p className="text-[12.5px] destructive-text">{pickerError}</p>
                    <KButton variant="outline" size="sm" onClick={() => setPickerReloadTick(t => t + 1)}>
                      重试读取
                    </KButton>
                  </div>
                )}
                {!pickerLoading && !pickerError && (pickerDirs[`${picker.storageId}:${picker.path}`] || (backendOnline ? [] : ['电影', '剧集', '番剧', '纪录片', '综艺'])).map(name => (
                  <button
                    key={name}
                    type="button"
                    onClick={() => {
                      const nextPath = picker.path === '/' ? `/${name}` : `${picker.path}/${name}`
                      setPicker(p => p ? { ...p, path: nextPath } : null)
                    }}
                    className="flex h-10 w-full items-center gap-2.5 px-4 text-left text-[13.5px] font-medium text-foreground hover:bg-subtle"
                  >
                    <FolderSimple className="h-4 w-4 primary-text" weight="duotone" />
                    <span>{name}</span>
                  </button>
                ))}
                {backendOnline && !pickerLoading && !pickerError && (pickerDirs[`${picker.storageId}:${picker.path}`] || []).length === 0 && (
                  <div className="px-4 py-6 text-center text-[12.5px] text-muted-foreground">该目录下暂无子文件夹</div>
                )}
              </div>
              <div className="flex flex-wrap items-center gap-2">
                <KInput
                  className="min-w-[160px] flex-1"
                  placeholder="输入名称并新建子目录"
                  value={newDirName}
                  onChange={e => setNewDirName(e.target.value)}
                />
                <KButton
                  variant="outline"
                  onClick={async () => {
                    const nm = newDirName.trim()
                    if (!nm) return
                    const parentKey = `${picker.storageId}:${picker.path}`
                    const np = picker.path === '/' ? `/${nm}` : `${picker.path}/${nm}`
                    if (backendOnline) {
                      try {
                        await api.mkdir(picker.storageId, np)
                        setPickerDirs(prev => {
                          const next = { ...prev }
                          delete next[parentKey]
                          return next
                        })
                        setPicker(p => p ? { ...p, path: np } : null)
                      } catch (e: any) { toast.error(e.message); return }
                    } else {
                      setPicker(p => p ? { ...p, path: np } : null)
                    }
                    setNewDirName('')
                    toast.success(`已创建目录 ${np}`)
                  }}
                >
                  新建
                </KButton>
                <KButton variant="primary" onClick={() => selectPickerPath(picker.path)}>
                  选择此目录
                </KButton>
              </div>
            </div>
          ) : activeNode === 'basic' ? (
            <div className="space-y-5">
              {/* Quick workflow presets (expanded for new task, collapsible when editing) */}
              {showPresets ? (
                <div className="space-y-2">
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-[12px] font-medium text-muted-foreground">快速套用工作流模板（可选）</span>
                    {taskModal.editing && (
                      <button type="button" onClick={() => setShowPresets(false)} className="text-[11.5px] text-muted-foreground hover:text-foreground">
                        收起
                      </button>
                    )}
                  </div>
                  <div className="grid grid-cols-1 gap-2 sm:grid-cols-3">
                    <button
                      type="button"
                      onClick={() => applyPreset(['strm_gen', 'sidecar_sync', 'media_refresh'], '网盘 STRM 入库')}
                      className="rounded-xl border border-border bg-subtle/60 px-3 py-2 text-left transition-colors hover:border-primary/50 hover:bg-primary-soft/50"
                    >
                      <div className="text-[12.5px] font-semibold text-foreground">网盘 STRM 入库</div>
                      <div className="mt-0.5 truncate text-[11px] text-muted-foreground">STRM → 元数据 → 刷新</div>
                    </button>
                    <button
                      type="button"
                      onClick={() => applyPreset(['file_sync', 'strm_gen', 'metadata_scrape', 'media_refresh'], '同步 + 刮削')}
                      className="rounded-xl border border-border bg-subtle/60 px-3 py-2 text-left transition-colors hover:border-primary/50 hover:bg-primary-soft/50"
                    >
                      <div className="text-[12.5px] font-semibold text-foreground">同步 + 刮削</div>
                      <div className="mt-0.5 truncate text-[11px] text-muted-foreground">同步 → STRM → 刮削</div>
                    </button>
                    <button
                      type="button"
                      onClick={() => applyPreset(['strm_gen', 'metadata_complete', 'metadata_zh', 'media_refresh'], '补全汉化')}
                      className="rounded-xl border border-border bg-subtle/60 px-3 py-2 text-left transition-colors hover:border-primary/50 hover:bg-primary-soft/50"
                    >
                      <div className="text-[12.5px] font-semibold text-foreground">补全 + 汉化</div>
                      <div className="mt-0.5 truncate text-[11px] text-muted-foreground">STRM → 补全 → 汉化</div>
                    </button>
                  </div>
                </div>
              ) : (
                <div className="flex items-center justify-between rounded-xl border border-dashed border-border bg-subtle/40 px-3.5 py-2">
                  <span className="text-[12px] text-muted-foreground">需要切换为预设模块组合？</span>
                  <button type="button" onClick={() => setShowPresets(true)} className="text-[12px] font-medium primary-text hover:underline">
                    展开套用模板
                  </button>
                </div>
              )}

              <div className="space-y-1.5">
                <label className="text-[12.5px] font-medium text-muted-foreground">任务名称</label>
                <KInput
                  value={draft.name}
                  onChange={e => setDraft(d => ({ ...d, name: e.target.value }))}
                  placeholder="例如：4K 电影自动入库"
                />
              </div>

              <div className="space-y-3">
                <div className="space-y-1.5">
                  <label className="text-[12.5px] font-medium text-muted-foreground">来源存储与目录</label>
                  <div className="grid grid-cols-1 gap-2 sm:grid-cols-[140px_minmax(0,1fr)_auto]">
                    <KSelect
                      value={draft.srcStorage}
                      onValueChange={v => setDraft(d => ({ ...d, srcStorage: v }))}
                      options={storageOpts}
                      footerAction={{ label: '+ 管理存储...', onClick: () => { closeTaskModal(); setRoute('settings') } }}
                    />
                    <KInput
                      className="font-mono text-[12.5px]"
                      value={draft.srcPath}
                      onChange={e => setDraft(d => ({ ...d, srcPath: e.target.value }))}
                      placeholder="/媒体下载/电影"
                    />
                    <KButton variant="outline" onClick={() => openPicker('src')}>浏览</KButton>
                  </div>
                </div>

                {hasBackup && hasStrm && (
                  <div className="space-y-1.5">
                    <label className="text-[12.5px] font-medium text-muted-foreground">中转网盘与目录（同步完成后再生成 STRM）</label>
                    <div className="grid grid-cols-1 gap-2 sm:grid-cols-[140px_minmax(0,1fr)_auto]">
                      <KSelect value={draft.midStorage} onValueChange={v => setDraft(d => ({ ...d, midStorage: v }))} options={storageOpts} />
                      <KInput className="font-mono text-[12.5px]" value={draft.midPath} onChange={e => setDraft(d => ({ ...d, midPath: e.target.value }))} placeholder="/影视归档" />
                      <KButton variant="outline" onClick={() => openPicker('mid')}>浏览</KButton>
                    </div>
                  </div>
                )}

                <div className="space-y-1.5">
                  <label className="text-[12.5px] font-medium text-muted-foreground">
                    {hasStrm ? '输出目录（STRM 与元数据位置）' : '目标存储与目录'}
                  </label>
                  <div className="grid grid-cols-1 gap-2 sm:grid-cols-[140px_minmax(0,1fr)_auto]">
                    <KSelect value={draft.dstStorage} onValueChange={v => setDraft(d => ({ ...d, dstStorage: v }))} options={storageOpts} />
                    <KInput className="font-mono text-[12.5px]" value={draft.dstPath} onChange={e => setDraft(d => ({ ...d, dstPath: e.target.value }))} placeholder="/strm/电影" />
                    <KButton variant="outline" onClick={() => openPicker('dst')}>浏览</KButton>
                  </div>
                </div>
              </div>

              <div className="space-y-2.5">
                <label className="text-[12.5px] font-medium text-muted-foreground">触发方式</label>
                <KTabs
                  fullWidth
                  layoutId="task-sched-tabs"
                  value={draft.scheduleMode}
                  onValueChange={v => {
                    const m = v as ScheduleMode
                    if (m === 'interval') setDraft(d => ({ ...d, scheduleMode: m, scheduleText: '每 30 分钟', cronExpr: '*/30 * * * *' }))
                    else if (m === 'cron') {
                      const [hh, mm] = (cronTime || '03:17').split(':').map(Number)
                      const dow = cronDay === '每周一' ? '1' : cronDay === '每周五' ? '5' : '*'
                      setDraft(d => ({ ...d, scheduleMode: m, scheduleText: `${cronDay} ${cronTime}`, cronExpr: `${mm || 17} ${hh || 3} * * ${dow}` }))
                    }
                    else if (m === 'watch') setDraft(d => ({ ...d, scheduleMode: m, scheduleText: '实时监听' }))
                    else setDraft(d => ({ ...d, scheduleMode: m, scheduleText: 'Webhook' }))
                  }}
                  items={[
                    { value: 'interval', label: '固定间隔' },
                    { value: 'cron', label: '定时计划' },
                    { value: 'watch', label: '实时监听' },
                    { value: 'webhook', label: 'Webhook' },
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
                  <div className="flex flex-wrap items-center gap-2 pt-0.5">
                    <div className="w-28">
                      <KSelect
                        value={cronDay}
                        onValueChange={v => {
                          setCronDay(v)
                          const timePart = /^\d{2}:\d{2}$/.test(cronTime) ? cronTime : '03:17'
                          const [hh, mm] = timePart.split(':').map(Number)
                          const dow = v === '每周一' ? '1' : v === '每周五' ? '5' : '*'
                          setDraft(d => ({ ...d, scheduleText: `${v} ${timePart}`, cronExpr: `${mm} ${hh} * * ${dow}` }))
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
                      placeholder="03:17"
                      value={cronTime}
                      onChange={e => {
                        const raw = e.target.value
                        setCronTime(raw)
                        const m = raw.match(/^(\d{1,2}):(\d{2})$/)
                        if (m) {
                          const hh = Math.min(23, Math.max(0, Number(m[1])))
                          const mm = Math.min(59, Math.max(0, Number(m[2])))
                          const norm = `${String(hh).padStart(2, '0')}:${String(mm).padStart(2, '0')}`
                          const dow = cronDay === '每周一' ? '1' : cronDay === '每周五' ? '5' : '*'
                          setDraft(d => ({ ...d, scheduleText: `${cronDay} ${norm}`, cronExpr: `${mm} ${hh} * * ${dow}` }))
                        }
                      }}
                      onBlur={() => {
                        const m = cronTime.match(/^(\d{1,2}):(\d{1,2})$/)
                        const hh = m ? Math.min(23, Math.max(0, Number(m[1]))) : 3
                        const mm = m ? Math.min(59, Math.max(0, Number(m[2]))) : 17
                        const norm = `${String(hh).padStart(2, '0')}:${String(mm).padStart(2, '0')}`
                        setCronTime(norm)
                        const dow = cronDay === '每周一' ? '1' : cronDay === '每周五' ? '5' : '*'
                        setDraft(d => ({ ...d, scheduleText: `${cronDay} ${norm}`, cronExpr: `${mm} ${hh} * * ${dow}` }))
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
                        toast.success(`已生成错峰时间 ${norm}`)
                      }}
                    >
                      <DiceFive className="h-3.5 w-3.5" /> 随机时间
                    </KButton>
                    <button type="button" onClick={() => setAdvCron(v => !v)} className="ml-auto text-[12px] primary-text hover:underline">
                      {advCron ? '收起表达式' : '高级 Cron'}
                    </button>
                    {advCron && (
                      <KInput
                        className="mt-1 font-mono text-[12.5px]"
                        placeholder="17 3 * * *"
                        value={draft.cronExpr}
                        onChange={e => {
                          const expr = e.target.value
                          setDraft(d => ({ ...d, cronExpr: expr, scheduleText: expr.trim() ? `Cron: ${expr.trim()}` : '定时计划' }))
                        }}
                      />
                    )}
                  </div>
                )}
                {draft.scheduleMode === 'watch' && srcStorageObj && srcStorageObj.type !== 'local' && (
                  <div
                    className="flex items-center gap-2 rounded-lg border px-3 py-2 text-[12.5px]"
                    style={{
                      background: 'hsl(var(--warning-soft))',
                      borderColor: 'hsl(var(--warning) / 0.28)',
                      color: 'var(--warning-text)',
                    }}
                  >
                    <Info className="h-4 w-4 shrink-0" />
                    <span>当前来源「{srcStorageObj.name}」为远程存储，实时监听仅支持本地存储，建议改为「固定间隔」或「Webhook」。</span>
                  </div>
                )}
                {(draft.scheduleMode === 'watch' || draft.scheduleMode === 'webhook') && (
                  <div className="flex items-center gap-2 rounded-lg border border-border bg-subtle px-3 py-2 text-[12.5px] text-muted-foreground">
                    <Info className="h-4 w-4 shrink-0 primary-text" />
                    <span>
                      {draft.scheduleMode === 'watch'
                        ? '实时监测本地目录变化，等待 5 秒文件稳定后自动增量处理。'
                        : '配合 Quark-Auto-Save (QAS)、CloudSaver、CloudDrive2、MoviePilot 或油猴脚本自动触发。'}
                    </span>
                  </div>
                )}
              </div>

              {renderPolicyOverrides()}

              <div className="flex items-center justify-between border-t border-border/70 pt-3">
                <span className="text-[12px] text-muted-foreground">左侧点击任意模块或「+ 添加模块」继续编排</span>
                {draft.modules.length > 0 && (
                  <KButton variant="outline" size="sm" onClick={() => setActiveNode(draft.modules[0].id)}>
                    配置步骤 1 <ArrowRight className="h-3.5 w-3.5" />
                  </KButton>
                )}
              </div>
            </div>
          ) : activeNode === 'add' ? (
            <div className="space-y-5">
              <div>
                <h3 className="text-[15.5px] font-semibold text-foreground">添加工作流模块</h3>
                <p className="mt-0.5 text-[12.5px] text-muted-foreground">点击任意模块立即添加到当前任务末尾并进入配置，每个规则均可独立编排。</p>
              </div>
              {CATEGORY_ORDER.map(cat => {
                const items = catalog.filter(c => c.category === cat.id || (cat.id === 'notify' && c.category === 'cleanup'))
                if (!items.length) return null
                return (
                  <div key={cat.id} className="space-y-2.5">
                    <div className="text-[12px] font-semibold text-muted-foreground">{cat.label}</div>
                    <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
                      {items.map(def => {
                        const existing = draft.modules.find(m => m.type === def.type)
                        return (
                          <button
                            key={def.type}
                            type="button"
                            onClick={() => existing ? setActiveNode(existing.id) : addModule(def)}
                            className={cn(
                              'flex items-start gap-3 rounded-xl border p-3 text-left transition-colors',
                              existing
                                ? 'border-primary/35 bg-primary-soft/35 hover:bg-primary-soft/55'
                                : 'border-border bg-card hover:border-primary/45 hover:bg-subtle',
                            )}
                          >
                            <span className={cn('mt-0.5 grid h-8 w-8 shrink-0 place-items-center rounded-lg', existing ? 'bg-primary-soft primary-text' : 'bg-muted text-foreground/75')}>
                              <ModuleIcon type={def.type} className="h-4 w-4" />
                            </span>
                            <div className="min-w-0 flex-1">
                              <div className="flex items-center justify-between gap-2">
                                <span className="text-[13.5px] font-semibold text-foreground">{def.name}</span>
                                <span className={cn('text-[11px] font-medium', existing ? 'primary-text' : 'text-muted-foreground')}>
                                  {existing ? '已添加' : '+ 添加'}
                                </span>
                              </div>
                              <p className="mt-0.5 text-[11.5px] leading-snug text-muted-foreground">{def.desc}</p>
                            </div>
                          </button>
                        )
                      })}
                    </div>
                  </div>
                )
              })}
            </div>
          ) : activeMod && activeModDef ? (
            <div className="space-y-4">
              {/* Step header */}
              <div className="flex flex-wrap items-start justify-between gap-3 border-b border-border/70 pb-3.5">
                <div className="flex items-start gap-3 min-w-0">
                  <span className="grid h-9 w-9 shrink-0 place-items-center rounded-xl bg-primary-soft primary-text">
                    <ModuleIcon type={activeMod.type} className="h-5 w-5" />
                  </span>
                  <div className="min-w-0">
                    <div className="flex items-center gap-2">
                      <span className="rounded bg-muted px-1.5 py-0.5 text-[11px] font-medium text-muted-foreground num">
                        {activeActionIdx >= 0 ? `步骤 ${activeActionIdx + 1}` : '规则与扩展'}
                      </span>
                      <h3 className="text-[15.5px] font-semibold text-foreground">{activeModDef.name}</h3>
                    </div>
                    <p className="mt-0.5 text-[12.5px] text-muted-foreground">{activeModDef.desc}</p>
                  </div>
                </div>
                <div className="flex items-center gap-1.5">
                  {activeActionIdx >= 0 && (
                    <>
                      <KButton
                        variant="ghost"
                        size="icon"
                        disabled={activeActionIdx === 0}
                        title="上移执行顺序"
                        onClick={() => moveActionModule(activeActionIdx, -1)}
                      >
                        <ArrowUp className="h-3.5 w-3.5" />
                      </KButton>
                      <KButton
                        variant="ghost"
                        size="icon"
                        disabled={activeActionIdx === actionMods.length - 1}
                        title="下移执行顺序"
                        onClick={() => moveActionModule(activeActionIdx, 1)}
                      >
                        <ArrowDown className="h-3.5 w-3.5" />
                      </KButton>
                    </>
                  )}
                  <KSwitch
                    checked={activeMod.enabled}
                    onCheckedChange={v => setDraft(d => ({ ...d, modules: d.modules.map(m => (m.id === activeMod.id ? { ...m, enabled: v } : m)) }))}
                    aria-label="启用此模块"
                  />
                  <KButton variant="ghost" size="icon" className="destructive-text" title="移除此模块" onClick={() => removeModule(activeMod.id)}>
                    <Trash className="h-4 w-4" />
                  </KButton>
                </div>
              </div>

              {!activeDepSatisfied && activeDepHint && (
                <div
                  className="flex flex-wrap items-center justify-between gap-2 rounded-xl border px-3.5 py-2.5 text-[12.5px]"
                  style={{
                    background: 'hsl(var(--warning-soft))',
                    borderColor: 'hsl(var(--warning) / 0.28)',
                    color: 'var(--warning-text)',
                  }}
                >
                  <span>该模块需要配合「{activeDepHint.label}」执行，否则运行时会被跳过。</span>
                  <KButton variant="outline" size="sm" onClick={() => ensureDependency(activeDepHint.need)}>
                    <Plus className="h-3.5 w-3.5" /> 一键添加/启用
                  </KButton>
                </div>
              )}

              {/* Module-specific focused config */}
              {activeMod.type === 'file_sync' && (
                <div className="space-y-3">
                  <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                    <div className="space-y-1.5">
                      <label className="text-[12.5px] font-medium text-muted-foreground">同步方式</label>
                      <KSelect
                        value={activeMod.config.writeMode || 'copy'}
                        onValueChange={v => updateModuleConfig(activeMod.id, { writeMode: v })}
                        options={[
                          { value: 'copy', label: '复制文件（通用）' },
                          { value: 'hardlink', label: '硬链接（省空间，同盘）' },
                          { value: 'symlink', label: '软链接' },
                        ]}
                      />
                    </div>
                    <div className="space-y-1.5">
                      <label className="text-[12.5px] font-medium text-muted-foreground">并发线程数（1–8）</label>
                      <KInput
                        type="number" min={1} max={8} className="num"
                        placeholder="2"
                        value={activeMod.config.threads ?? ''}
                        onChange={e => updateModuleConfig(activeMod.id, { threads: e.target.value })}
                        onBlur={() => {
                          const n = Number(activeMod.config.threads)
                          updateModuleConfig(activeMod.id, { threads: Number.isFinite(n) && n >= 1 ? Math.min(8, Math.round(n)) : 2 })
                        }}
                      />
                    </div>
                  </div>
                  <div className="rounded-xl border border-border bg-card px-3.5 py-1">
                    <SwitchRow title="目标缺失时同步" checked={activeMod.config.ifMissing !== false} onCheckedChange={v => updateModuleConfig(activeMod.id, { ifMissing: v })} />
                    <SwitchRow title="大小不同时覆盖" checked={Boolean(activeMod.config.ifSizeDiff)} onCheckedChange={v => updateModuleConfig(activeMod.id, { ifSizeDiff: v })} />
                    <SwitchRow title="源文件更新时覆盖" checked={activeMod.config.ifNewer !== false} onCheckedChange={v => updateModuleConfig(activeMod.id, { ifNewer: v })} />
                    <SwitchRow title="强制覆盖全部" checked={Boolean(activeMod.config.forceOverwrite)} onCheckedChange={v => updateModuleConfig(activeMod.id, { forceOverwrite: v })} />
                    <SwitchRow title="慢速限流保护" checked={Boolean(activeMod.config.slowMode)} onCheckedChange={v => updateModuleConfig(activeMod.id, { slowMode: v })} />
                  </div>
                </div>
              )}

              {activeMod.type === 'strm_gen' && (
                <div className="space-y-3.5">
                  <div className="space-y-2">
                    <label className="text-[12.5px] font-medium text-muted-foreground">STRM 生成模式</label>
                    <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                      {(['fileid', 'path', 'direct', 'custom'] as const).map(fk => {
                        const info = STRM_MODE_INFO[fk]
                        const selected = (activeMod.config.format || 'fileid') === fk
                        return (
                          <button
                            key={fk}
                            type="button"
                            onClick={() => updateModuleConfig(activeMod.id, { format: fk })}
                            className={cn(
                              'rounded-xl border p-3 text-left transition-colors',
                              selected ? 'border-primary bg-primary-soft/60' : 'border-border bg-card hover:bg-subtle',
                            )}
                          >
                            <div className={cn('text-[13px] font-semibold', selected ? 'primary-text' : 'text-foreground')}>{info.label}</div>
                            <p className="mt-0.5 text-[11.5px] leading-snug text-muted-foreground">{info.desc}</p>
                          </button>
                        )
                      })}
                    </div>
                  </div>
                  {(activeMod.config.format || 'fileid') === 'custom' && (
                    <div className="space-y-1">
                      <label className="text-[12.5px] font-medium text-muted-foreground">自定义地址前缀</label>
                      <KInput className="font-mono text-[12px]" placeholder="https://media.example.com" value={activeMod.config.customBase || ''} onChange={e => updateModuleConfig(activeMod.id, { customBase: e.target.value })} />
                    </div>
                  )}
                  {((activeMod.config.format || 'fileid') === 'fileid' || (activeMod.config.format || 'fileid') === 'path') && (
                    <div className="space-y-1">
                      <label className="text-[12.5px] font-medium text-muted-foreground">覆盖全局服务地址（可选，留空继承）</label>
                      <KInput className="font-mono text-[12px]" placeholder="留空继承「设置 → 播放与代理」中的基础地址" value={activeMod.config.overrideServer || ''} onChange={e => updateModuleConfig(activeMod.id, { overrideServer: e.target.value })} />
                    </div>
                  )}
                  <div className="rounded-lg border border-border bg-subtle px-3 py-2 font-mono text-[11.5px] text-foreground/80 break-all">
                    {buildStrmPreview(activeMod.config)}
                  </div>
                  <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                    <div className="space-y-1">
                      <label className="text-[12px] font-medium text-muted-foreground">更新方式</label>
                      <KTabs
                        fullWidth
                        layoutId={`strm-um-${activeMod.id}`}
                        value={activeMod.config.updateMode || 'incremental'}
                        onValueChange={v => updateModuleConfig(activeMod.id, { updateMode: v })}
                        items={[
                          { value: 'incremental', label: '增量生成' },
                          { value: 'sync', label: '同步生成' },
                        ]}
                      />
                    </div>
                    <div className="space-y-1">
                      <label className="text-[12px] font-medium text-muted-foreground">目录结构</label>
                      <KTabs
                        fullWidth
                        layoutId={`strm-st-${activeMod.id}`}
                        value={activeMod.config.structure || 'tree'}
                        onValueChange={v => updateModuleConfig(activeMod.id, { structure: v })}
                        items={[
                          { value: 'tree', label: '保持原目录' },
                          { value: 'flat', label: '平铺目录' },
                        ]}
                      />
                    </div>
                  </div>
                  <div className="rounded-xl border border-border bg-card px-3.5 py-1">
                    <SwitchRow title="目录时间检查" desc="跳过未修改目录，减少网盘 API 请求" checked={activeMod.config.dirTimeCheck !== false} onCheckedChange={v => updateModuleConfig(activeMod.id, { dirTimeCheck: v })} />
                    <SwitchRow title="URL 编码" desc="编码中文与 #/?/% 字符，提升播放器兼容性" checked={activeMod.config.urlEncode !== false} onCheckedChange={v => updateModuleConfig(activeMod.id, { urlEncode: v })} />
                    <SwitchRow title="BDMV 蓝光原盘合并" desc="自动选取最大主片生成单个 STRM" checked={activeMod.config.bdmvMerge !== false} onCheckedChange={v => updateModuleConfig(activeMod.id, { bdmvMerge: v })} />
                    <SwitchRow title="保留本地已有刮削资产" desc="同步删除时保护本地已有的 NFO 与海报" checked={activeMod.config.keepLocalAsset !== false} onCheckedChange={v => updateModuleConfig(activeMod.id, { keepLocalAsset: v })} />
                    <SwitchRow title="覆盖已存在的 STRM 文件" checked={Boolean(activeMod.config.overwrite)} onCheckedChange={v => updateModuleConfig(activeMod.id, { overwrite: v })} />
                  </div>
                </div>
              )}

              {activeMod.type === 'sidecar_sync' && (
                <div className="rounded-xl border border-border bg-card px-3.5 py-1">
                  <SwitchRow title="下载字幕文件" desc="srt / ass / ssa / vtt" checked={activeMod.config.sub !== false} onCheckedChange={v => updateModuleConfig(activeMod.id, { sub: v })} />
                  <SwitchRow title="下载海报与背景图" desc="jpg / png / webp" checked={activeMod.config.img !== false} onCheckedChange={v => updateModuleConfig(activeMod.id, { img: v })} />
                  <SwitchRow title="下载 NFO 信息文件" checked={activeMod.config.nfo !== false} onCheckedChange={v => updateModuleConfig(activeMod.id, { nfo: v })} />
                  <SwitchRow title="下载其他伴随文件" checked={Boolean(activeMod.config.other)} onCheckedChange={v => updateModuleConfig(activeMod.id, { other: v })} />
                  <SwitchRow title="覆盖本地已有文件" checked={Boolean(activeMod.config.overwrite)} onCheckedChange={v => updateModuleConfig(activeMod.id, { overwrite: v })} />
                </div>
              )}

              {activeMod.type === 'metadata_scrape' && (
                <div className="space-y-3">
                  <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                    <div className="space-y-1">
                      <label className="text-[12.5px] font-medium text-muted-foreground">识别数据源</label>
                      <KSelect value={activeMod.config.source || 'tmdb'} onValueChange={v => updateModuleConfig(activeMod.id, { source: v })} options={[{ value: 'tmdb', label: 'TMDB' }, { value: 'bangumi', label: 'Bangumi（番剧）' }]} />
                    </div>
                    <div className="space-y-1">
                      <label className="text-[12.5px] font-medium text-muted-foreground">语言</label>
                      <KSelect value={activeMod.config.lang || 'zh-CN'} onValueChange={v => updateModuleConfig(activeMod.id, { lang: v })} options={[{ value: 'zh-CN', label: '简体中文' }, { value: 'zh-TW', label: '繁体中文' }, { value: 'ja-JP', label: '日文原名' }]} />
                    </div>
                  </div>
                  <div className="rounded-xl border border-border bg-card px-3.5 py-1">
                    <SwitchRow title="写入标准 NFO 文件" checked={activeMod.config.writeNfo !== false} onCheckedChange={v => updateModuleConfig(activeMod.id, { writeNfo: v })} />
                    <SwitchRow title="下载海报封面" checked={activeMod.config.downloadPoster !== false} onCheckedChange={v => updateModuleConfig(activeMod.id, { downloadPoster: v })} />
                    <SwitchRow title="保留已有刮削不覆盖" checked={activeMod.config.keepExisting !== false} onCheckedChange={v => updateModuleConfig(activeMod.id, { keepExisting: v })} />
                  </div>
                </div>
              )}

              {activeMod.type === 'metadata_complete' && (
                <div className="space-y-3">
                  <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                    <div className="space-y-1">
                      <label className="text-[12.5px] font-medium text-muted-foreground">补全数据源</label>
                      <KSelect value={activeMod.config.source || 'tmdb'} onValueChange={v => updateModuleConfig(activeMod.id, { source: v })} options={[{ value: 'tmdb', label: 'TMDB' }, { value: 'bangumi', label: 'Bangumi（番剧）' }]} />
                    </div>
                    <div className="space-y-1">
                      <label className="text-[12.5px] font-medium text-muted-foreground">语言</label>
                      <KSelect value={activeMod.config.lang || 'zh-CN'} onValueChange={v => updateModuleConfig(activeMod.id, { lang: v })} options={[{ value: 'zh-CN', label: '简体中文' }, { value: 'zh-TW', label: '繁体中文' }]} />
                    </div>
                  </div>
                  <div className="rounded-xl border border-border bg-card px-3.5 py-1">
                    <SwitchRow title="仅补缺 NFO 文件" desc="已存在的 NFO 绝不修改" checked={activeMod.config.fillNfo !== false} onCheckedChange={v => updateModuleConfig(activeMod.id, { fillNfo: v })} />
                    <SwitchRow title="仅补缺海报（poster.jpg）" checked={activeMod.config.fillPoster !== false} onCheckedChange={v => updateModuleConfig(activeMod.id, { fillPoster: v })} />
                    <SwitchRow title="仅补缺背景图（fanart.jpg）" checked={Boolean(activeMod.config.fillFanart)} onCheckedChange={v => updateModuleConfig(activeMod.id, { fillFanart: v })} />
                  </div>
                </div>
              )}

              {activeMod.type === 'metadata_zh' && (
                <div className="space-y-3">
                  <div className="space-y-1 max-w-[220px]">
                    <label className="text-[12.5px] font-medium text-muted-foreground">目标中文区域</label>
                    <KSelect value={activeMod.config.lang || 'zh-CN'} onValueChange={v => updateModuleConfig(activeMod.id, { lang: v })} options={[{ value: 'zh-CN', label: '简体中文 (zh-CN)' }, { value: 'zh-TW', label: '繁体中文 (zh-TW)' }]} />
                  </div>
                  <div className="rounded-xl border border-border bg-card px-3.5 py-1">
                    <SwitchRow title="汉化影片标题（title）" desc="保留其余 XML 字段与评分信息不变" checked={activeMod.config.translateTitle !== false} onCheckedChange={v => updateModuleConfig(activeMod.id, { translateTitle: v })} />
                    <SwitchRow title="汉化剧情简介（plot）" checked={activeMod.config.translatePlot !== false} onCheckedChange={v => updateModuleConfig(activeMod.id, { translatePlot: v })} />
                    <SwitchRow title="仅处理非中文条目" desc="标题和简介均已含汉字时自动跳过" checked={activeMod.config.onlyNonChinese !== false} onCheckedChange={v => updateModuleConfig(activeMod.id, { onlyNonChinese: v })} />
                  </div>
                  <div className="rounded-lg border border-border bg-subtle px-3 py-2 text-[12px] text-muted-foreground">
                    需在「设置 → 影视识别」中配置 TMDB API 密钥，优先按 NFO 内置的 tmdbid 精准查询中文信息。
                  </div>
                </div>
              )}

              {activeMod.type === 'cover_extract' && (
                <div className="space-y-3">
                  <div className="rounded-xl border border-border bg-card px-3.5 py-1">
                    <SwitchRow title="优先使用网盘缩略图" desc="支持光鸭云盘等提供预览图的驱动" checked={activeMod.config.preferCloudThumb !== false} onCheckedChange={v => updateModuleConfig(activeMod.id, { preferCloudThumb: v })} />
                    <SwitchRow title="无缩略图时自动截取视频画面" desc="需系统已安装 ffmpeg" checked={activeMod.config.ffmpegFallback !== false} onCheckedChange={v => updateModuleConfig(activeMod.id, { ffmpegFallback: v })} />
                  </div>
                  <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                    <div className="space-y-1">
                      <label className="text-[12px] text-muted-foreground">截取秒数</label>
                      <KInput type="number" min={0} className="num" placeholder="12" value={activeMod.config.sec ?? '12'} onChange={e => updateModuleConfig(activeMod.id, { sec: e.target.value })} />
                    </div>
                    <div className="space-y-1">
                      <label className="text-[12px] text-muted-foreground">输出宽度 (px)</label>
                      <KInput type="number" min={160} className="num" placeholder="640" value={activeMod.config.width ?? '640'} onChange={e => updateModuleConfig(activeMod.id, { width: e.target.value })} />
                    </div>
                    <div className="space-y-1">
                      <label className="text-[12px] text-muted-foreground">文件名模板</label>
                      <KInput className="font-mono text-[12px]" placeholder="{name}.jpg" value={activeMod.config.template ?? '{name}.jpg'} onChange={e => updateModuleConfig(activeMod.id, { template: e.target.value })} />
                    </div>
                  </div>
                </div>
              )}

              {activeMod.type === 'strm_rename' && (
                <div className="space-y-3">
                  <div className="space-y-1.5">
                    <label className="text-[12.5px] font-medium text-muted-foreground">STRM 文件名模板</label>
                    <KInput className="font-mono text-[12.5px]" placeholder="{stem}.strm" value={activeMod.config.pattern ?? '{stem}.strm'} onChange={e => updateModuleConfig(activeMod.id, { pattern: e.target.value })} />
                  </div>
                  <div className="flex flex-wrap gap-2">
                    {['{stem}.strm', '{stem}.{ext}.strm', '{name}.strm'].map(pat => (
                      <KButton key={pat} variant="outline" size="sm" onClick={() => updateModuleConfig(activeMod.id, { pattern: pat })}>
                        <span className="font-mono">{pat}</span>
                      </KButton>
                    ))}
                  </div>
                  <div className="rounded-lg border border-border bg-subtle px-3 py-2 text-[12px] text-muted-foreground">
                    示例预览（原文件 <code className="font-mono">Dune.2024.mkv</code>）→{' '}
                    <code className="font-mono text-foreground">
                      {(() => {
                        const rawPat = String(activeMod.config.pattern ?? '').trim() || '{stem}.strm'
                        let out = rawPat.replaceAll('{stem}', 'Dune.2024').replaceAll('{ext}', 'mkv').replaceAll('{name}', 'Dune.2024.mkv').trim()
                        if (!out.toLowerCase().endsWith('.strm')) out += '.strm'
                        return out
                      })()}
                    </code>
                  </div>
                </div>
              )}

              {activeMod.type === 'strm_rewrite' && (
                <div className="space-y-3">
                  <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                    <div className="space-y-1">
                      <label className="text-[12.5px] font-medium text-muted-foreground">查找内容</label>
                      <KInput className="font-mono text-[12px]" value={activeMod.config.from || ''} onChange={e => updateModuleConfig(activeMod.id, { from: e.target.value })} placeholder="例如：http://127.0.0.1:8086" />
                    </div>
                    <div className="space-y-1">
                      <label className="text-[12.5px] font-medium text-muted-foreground">替换为</label>
                      <KInput className="font-mono text-[12px]" value={activeMod.config.to || ''} onChange={e => updateModuleConfig(activeMod.id, { to: e.target.value })} placeholder="例如：https://play.example.com" />
                    </div>
                  </div>
                  <div className="rounded-xl border border-border bg-card px-3.5 py-1">
                    <SwitchRow title="启用正则表达式" desc="在生成 HMAC 签名前替换，不会破坏防盗链校验" checked={Boolean(activeMod.config.regex)} onCheckedChange={v => updateModuleConfig(activeMod.id, { regex: v })} />
                  </div>
                </div>
              )}

              {activeMod.type === 'iso_compat' && (
                <div className="space-y-3">
                  <div className="space-y-1 max-w-[240px]">
                    <label className="text-[12.5px] font-medium text-muted-foreground">ISO 输出后缀</label>
                    <KInput className="font-mono text-[12.5px]" placeholder=".iso.strm" value={activeMod.config.suffix ?? '.iso.strm'} onChange={e => updateModuleConfig(activeMod.id, { suffix: e.target.value })} />
                  </div>
                  <div className="rounded-xl border border-border bg-card px-3.5 py-1">
                    <SwitchRow title="路径内嵌签名（避开 ? 参数干扰）" desc="生成以 .iso 结尾的无查询参数链接，兼容 Infuse 识别原盘" checked={activeMod.config.stripSignQuery !== false} onCheckedChange={v => updateModuleConfig(activeMod.id, { stripSignQuery: v })} />
                  </div>
                </div>
              )}

              {activeMod.type === 'filename_fix' && (
                <div className="space-y-3">
                  <div className="space-y-1 max-w-[200px]">
                    <label className="text-[12.5px] font-medium text-muted-foreground">非法字符替换为</label>
                    <KInput value={activeMod.config.replace ?? '_'} onChange={e => updateModuleConfig(activeMod.id, { replace: e.target.value })} />
                  </div>
                  <div className="rounded-xl border border-border bg-card px-3.5 py-1">
                    <SwitchRow title="自动去除首尾空格" checked={activeMod.config.trim !== false} onCheckedChange={v => updateModuleConfig(activeMod.id, { trim: v })} />
                    <SwitchRow title="超长文件名自动截断（230 字节内）" desc="保留海报（-poster）与字幕语言（.zh-CN）后缀" checked={activeMod.config.compatTruncate !== false} onCheckedChange={v => updateModuleConfig(activeMod.id, { compatTruncate: v })} />
                  </div>
                </div>
              )}

              {activeMod.type === 'keyword_filter' && (
                <div className="space-y-3">
                  <div className="space-y-1 max-w-[280px]">
                    <label className="text-[12.5px] font-medium text-muted-foreground">匹配模式</label>
                    <KTabs
                      fullWidth
                      layoutId={`kw-mode-${activeMod.id}`}
                      value={activeMod.config.mode || 'exclude'}
                      onValueChange={v => updateModuleConfig(activeMod.id, { mode: v })}
                      items={[
                        { value: 'exclude', label: '排除匹配项' },
                        { value: 'include', label: '仅保留匹配项' },
                      ]}
                    />
                  </div>
                  <div className="space-y-1">
                    <label className="text-[12.5px] font-medium text-muted-foreground">关键词列表（逗号分隔）</label>
                    <KInput value={activeMod.config.words || ''} onChange={e => updateModuleConfig(activeMod.id, { words: e.target.value })} placeholder="预告片, 花絮, Sample, 广告" />
                  </div>
                  <div className="rounded-xl border border-border bg-card px-3.5 py-1">
                    <SwitchRow title="启用正则匹配" checked={Boolean(activeMod.config.useRegex)} onCheckedChange={v => updateModuleConfig(activeMod.id, { useRegex: v })} />
                  </div>
                </div>
              )}

              {activeMod.type === 'rate_limit' && (
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                  <div className="space-y-1">
                    <label className="text-[12.5px] font-medium text-muted-foreground">最小延时（毫秒）</label>
                    <KInput type="number" min={0} max={10000} className="num" value={activeMod.config.minMs ?? '180'} onChange={e => updateModuleConfig(activeMod.id, { minMs: e.target.value })} />
                  </div>
                  <div className="space-y-1">
                    <label className="text-[12.5px] font-medium text-muted-foreground">最大延时（毫秒）</label>
                    <KInput type="number" min={0} max={10000} className="num" value={activeMod.config.maxMs ?? '420'} onChange={e => updateModuleConfig(activeMod.id, { maxMs: e.target.value })} />
                  </div>
                </div>
              )}

              {activeMod.type === 'media_refresh' && (
                <div className="space-y-3">
                  <div className="space-y-1.5">
                    <label className="text-[12.5px] font-medium text-muted-foreground">选择通知的媒体服务器</label>
                    <div className="grid grid-cols-2 gap-2 sm:grid-cols-4">
                      {Array.from(new Set([...serverNames, ...(Array.isArray(activeMod.config.servers) ? activeMod.config.servers : [])])).map(srv => {
                        const list: string[] = Array.isArray(activeMod.config.servers) ? activeMod.config.servers : []
                        const checked = list.includes(srv)
                        const removed = !serverNames.includes(srv)
                        return (
                          <label key={srv} className={cn('flex h-9 cursor-pointer items-center gap-2 rounded-lg border px-3 text-[12.5px]', removed ? 'border-[hsl(var(--warning)/0.45)] bg-[hsl(var(--warning-soft))]' : 'border-border bg-card')}>
                            <KCheckbox
                              checked={checked}
                              onCheckedChange={() =>
                                updateModuleConfig(activeMod.id, {
                                  servers: checked ? list.filter(x => x !== srv) : [...list, srv],
                                })
                              }
                            />
                            <span className="truncate">{srv}{removed ? ' (已移除)' : ''}</span>
                          </label>
                        )
                      })}
                    </div>
                  </div>
                  <div className="max-w-[260px] space-y-1">
                    <label className="text-[12.5px] font-medium text-muted-foreground">刷新范围</label>
                    <KTabs
                      fullWidth
                      layoutId={`ref-mode-${activeMod.id}`}
                      value={activeMod.config.mode || 'targeted'}
                      onValueChange={v => updateModuleConfig(activeMod.id, { mode: v })}
                      items={[
                        { value: 'targeted', label: '定向目录' },
                        { value: 'library', label: '刷新全库' },
                      ]}
                    />
                  </div>
                </div>
              )}

              {activeMod.type === 'source_cleanup' && (
                <div className="space-y-3">
                  <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                    <div className="space-y-1">
                      <label className="text-[12px] font-medium text-muted-foreground">等待天数</label>
                      <KInput
                        type="number" min={0} className="num"
                        placeholder="7"
                        value={activeMod.config.cleanDays ?? ''}
                        onChange={e => updateModuleConfig(activeMod.id, { cleanDays: e.target.value })}
                        onBlur={() => {
                          const n = Number(activeMod.config.cleanDays)
                          updateModuleConfig(activeMod.id, { cleanDays: Number.isFinite(n) && n >= 0 ? Math.round(n) : 7 })
                        }}
                      />
                    </div>
                    <div className="space-y-1">
                      <label className="text-[12px] font-medium text-muted-foreground">计时基准</label>
                      <KSelect value={activeMod.config.cleanBase || 'synced'} onValueChange={v => updateModuleConfig(activeMod.id, { cleanBase: v })} options={[{ value: 'synced', label: '同步完成时间' }, { value: 'created', label: '文件创建时间' }]} />
                    </div>
                    <div className="space-y-1">
                      <label className="text-[12px] font-medium text-muted-foreground">空目录清理深度</label>
                      <KInput
                        type="number" min={0} max={6} className="num"
                        placeholder="2"
                        value={activeMod.config.maxParentDepth ?? ''}
                        onChange={e => updateModuleConfig(activeMod.id, { maxParentDepth: e.target.value })}
                        onBlur={() => {
                          const n = Number(activeMod.config.maxParentDepth)
                          updateModuleConfig(activeMod.id, { maxParentDepth: Number.isFinite(n) && n >= 0 ? Math.min(6, Math.round(n)) : 2 })
                        }}
                      />
                    </div>
                  </div>
                  <div className="rounded-xl border border-border bg-card px-3.5 py-1">
                    <SwitchRow title="顺便删除已空的上级文件夹" checked={activeMod.config.removeEmptyParent !== false} onCheckedChange={v => updateModuleConfig(activeMod.id, { removeEmptyParent: v })} />
                    <SwitchRow title="允许删除仅含残留杂物的非空目录" danger checked={Boolean(activeMod.config.forceRemoveNonEmpty)} onCheckedChange={v => updateModuleConfig(activeMod.id, { forceRemoveNonEmpty: v })} />
                  </div>
                </div>
              )}

              {/* Guided next step button */}
              <div className="flex items-center justify-between border-t border-border/70 pt-3.5">
                <KButton
                  variant="ghost"
                  size="sm"
                  onClick={() => setActiveNode(activeModIdx > 0 ? draft.modules[activeModIdx - 1].id : 'basic')}
                >
                  <ArrowLeft className="h-3.5 w-3.5" /> 上一步
                </KButton>
                <div className="flex items-center gap-2">
                  <KButton variant="outline" size="sm" onClick={() => setActiveNode('add')}>
                    <Plus className="h-3.5 w-3.5" /> 继续添加模块
                  </KButton>
                  {activeModIdx < draft.modules.length - 1 && (
                    <KButton variant="primary" size="sm" onClick={() => setActiveNode(draft.modules[activeModIdx + 1].id)}>
                      下一步 <ArrowRight className="h-3.5 w-3.5" />
                    </KButton>
                  )}
                </div>
              </div>
            </div>
          ) : null}
        </div>
      </div>

      {/* Lightweight Workflow JSON Export / Import Dialog (AI & ComfyUI-style workflow friendly) */}
      <KDialog
        open={jsonOpen}
        onOpenChange={setJsonOpen}
        title="工作流 JSON（导出 / 导入）"
        className="!w-[min(560px,calc(100vw-24px))]"
        footer={
          <>
            <KButton variant="outline" size="sm" onClick={() => void copyText(jsonText, '已复制工作流 JSON')}>
              <Copy className="h-3.5 w-3.5" /> 复制 JSON
            </KButton>
            <div className="flex items-center gap-2">
              <KButton variant="outline" size="sm" onClick={() => setJsonOpen(false)}>关闭</KButton>
              <KButton
                variant="primary"
                size="sm"
                onClick={() => {
                  try {
                    const obj = JSON.parse(jsonText)
                    if (!obj || typeof obj !== 'object') throw new Error('顶层必须是 JSON 对象')
                    const validTypes = new Set(catalog.map(c => c.type))
                    let nextMods = draft.modules
                    if (Array.isArray(obj.modules)) {
                      const imported: TaskModule[] = []
                      for (let i = 0; i < obj.modules.length; i++) {
                        const raw = obj.modules[i]
                        if (!raw || !validTypes.has(raw.type)) {
                          throw new Error(`未知模块类型：${raw?.type ?? '(空)'}`)
                        }
                        const def = catalog.find(c => c.type === raw.type)
                        imported.push({
                          id: raw.id || `mod_${raw.type}_${i}_${Date.now().toString(36)}`,
                          type: raw.type,
                          enabled: raw.enabled !== false,
                          order: i,
                          config: { ...(def?.defaultConfig || {}), ...(raw.config || {}) },
                        })
                      }
                      const actions = imported.filter(m => ACTION_MODULE_TYPES.has(m.type))
                      const rules = imported.filter(m => !ACTION_MODULE_TYPES.has(m.type))
                      nextMods = [...actions, ...rules].map((m, i) => ({ ...m, order: i }))
                    }
                    setDraft(d => ({
                      ...d,
                      ...(typeof obj.name === 'string' ? { name: obj.name } : {}),
                      ...(obj.scheduleMode ? { scheduleMode: obj.scheduleMode } : {}),
                      ...(typeof obj.cronExpr === 'string' ? { cronExpr: obj.cronExpr } : {}),
                      ...(typeof obj.srcStorage === 'string' ? { srcStorage: obj.srcStorage } : {}),
                      ...(typeof obj.srcPath === 'string' ? { srcPath: obj.srcPath } : {}),
                      ...(typeof obj.midStorage === 'string' ? { midStorage: obj.midStorage } : {}),
                      ...(typeof obj.midPath === 'string' ? { midPath: obj.midPath } : {}),
                      ...(typeof obj.dstStorage === 'string' ? { dstStorage: obj.dstStorage } : {}),
                      ...(typeof obj.dstPath === 'string' ? { dstPath: obj.dstPath } : {}),
                      ...(obj.filter && typeof obj.filter === 'object' ? { filter: { ...d.filter, ...obj.filter } } : {}),
                      ...(obj.safety && typeof obj.safety === 'object' ? { safety: { ...d.safety, ...obj.safety } } : {}),
                      modules: nextMods,
                    }))
                    setJsonOpen(false)
                    toast.success('已导入工作流 JSON，确认无误后点击「保存任务」')
                  } catch (e: any) {
                    toast.error(`导入失败：${e.message}`)
                  }
                }}
              >
                应用到当前任务
              </KButton>
            </div>
          </>
        }
      >
        <div className="min-h-0 flex-1 space-y-2.5 overflow-y-auto p-5">
          <p className="text-[12.5px] text-muted-foreground">
            可直接复制给 AI（或与 MCP <code className="rounded bg-muted px-1 py-0.5 font-mono text-[11.5px] text-foreground">pipeline_create</code> 契约无缝互通），也可粘贴修改后的 JSON 校验并应用。
          </p>
          <textarea
            value={jsonText}
            onChange={e => setJsonText(e.target.value)}
            className="min-h-[280px] w-full rounded-xl border border-input bg-subtle p-3 font-mono text-[12px] leading-relaxed focus:border-primary focus:outline-none focus-visible:ring-2 focus-visible:ring-ring/25"
            spellCheck={false}
          />
        </div>
      </KDialog>
    </KDialog>
  )
}
