import React, { useEffect, useState } from 'react'
import {
  ArrowDown,
  ArrowLeft,
  ArrowRight,
  ArrowUp,
  ArrowsClockwise,
  Broom,
  CaretDown,
  CaretRight,
  CloudArrowUp,
  CopySimple,
  DiceFive,
  FilmStrip,
  FolderSimple,
  Image as ImageIcon,
  Info,
  Plus,
  Sparkle,
  TextAa,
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
import { cn } from '@/lib/utils'

const SECTIONS = [
  { id: 'basic', label: '基本设置' },
  { id: 'modules', label: '执行模块' },
  { id: 'filter', label: '扫描与过滤' },
  { id: 'safety', label: '安全与保护' },
]

const SERVER_OPTIONS = ['飞牛影视', 'Emby', 'Jellyfin', 'Plex']

function ModuleIcon({ type, className }: { type: TaskModuleType; className?: string }) {
  switch (type) {
    case 'file_sync': return <CloudArrowUp className={className} weight="duotone" />
    case 'strm_gen': return <FilmStrip className={className} weight="duotone" />
    case 'sidecar_sync': return <CopySimple className={className} weight="duotone" />
    case 'metadata_scrape': return <Sparkle className={className} weight="duotone" />
    case 'cover_extract': return <ImageIcon className={className} weight="duotone" />
    case 'filename_fix': return <TextAa className={className} weight="duotone" />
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
    extensions,
    mediaWarp,
  } = useApp()

  const serverNames = mediaServers.length > 0 ? mediaServers.map(s => s.name) : SERVER_OPTIONS

  const catalog: ModuleDef[] = moduleCatalog?.length ? moduleCatalog : MODULE_CATALOG

  const [tab, setTab] = useState('modules')
  const [draft, setDraft] = useState<TaskItem>(() => makeDefaultTask())
  const [expandedModId, setExpandedModId] = useState<string | null>(null)
  const [addMenuOpen, setAddMenuOpen] = useState(false)
  const [pluginOvOpen, setPluginOvOpen] = useState(false)
  const [advCron, setAdvCron] = useState(false)
  const [cronDay, setCronDay] = useState('每天')
  const [picker, setPicker] = useState<null | { field: 'src' | 'mid' | 'dst'; storageId: string; path: string }>(null)
  const [pickerDirs, setPickerDirs] = useState<Record<string, string[]>>({})
  const [newDirName, setNewDirName] = useState('')
  const [saving, setSaving] = useState(false)

  useEffect(() => {
    if (taskModal.open) {
      setTab('basic')
      setAdvCron(false)
      setAddMenuOpen(false)
      setPluginOvOpen(false)
      setPicker(null)
      const defId = storages[0]?.id
      const next = taskModal.editing
        ? normalizePipeline(JSON.parse(JSON.stringify(taskModal.editing)))
        : makeDefaultTask(taskModal.preset, defId)
      setDraft(next)
      setExpandedModId(next.modules.find(m => m.type === 'strm_gen')?.id || next.modules[0]?.id || null)
      if (next.scheduleText.startsWith('每周一')) setCronDay('每周一')
      else if (next.scheduleText.startsWith('每周五')) setCronDay('每周五')
      else setCronDay('每天')
    }
  }, [taskModal.open, taskModal.editing, taskModal.preset])

  useEffect(() => {
    if (!picker || !backendOnline) return
    api
      .listFiles(picker.storageId, picker.path)
      .then(items => {
        const dirs = items.filter(x => x.isDir).map(x => x.name)
        setPickerDirs(prev => ({ ...prev, [`${picker.storageId}:${picker.path}`]: dirs }))
      })
      .catch(() => {})
  }, [picker?.storageId, picker?.path, backendOnline])

  const hasBackup = draft.modules.some(m => m.enabled && m.type === 'file_sync')
  const hasStrm = draft.modules.some(m => m.enabled && m.type === 'strm_gen')
  const storageOpts = storages.map(s => ({ value: s.id, label: s.name }))

  const addModule = (def: ModuleDef) => {
    const id = `mod_${def.type}_${Date.now().toString(36)}`
    const nextMod: TaskModule = {
      id,
      type: def.type,
      enabled: true,
      order: draft.modules.length,
      config: JSON.parse(JSON.stringify(def.defaultConfig || {})),
    }
    setDraft(d => ({ ...d, modules: [...d.modules, nextMod] }))
    setExpandedModId(id)
    setAddMenuOpen(false)
    toast.success(`已添加模块「${def.name}」`)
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
    if (expandedModId === id) setExpandedModId(null)
  }

  const moveModule = (index: number, delta: -1 | 1) => {
    const target = index + delta
    if (target < 0 || target >= draft.modules.length) return
    setDraft(d => {
      const list = [...d.modules]
      const [item] = list.splice(index, 1)
      list.splice(target, 0, item)
      return { ...d, modules: list.map((m, i) => ({ ...m, order: i })) }
    })
  }

  const updateModuleConfig = (id: string, patch: Record<string, any>) => {
    setDraft(d => ({
      ...d,
      modules: d.modules.map(m => (m.id === id ? { ...m, config: { ...m.config, ...patch } } : m)),
    }))
  }

  const applyPreset = (types: TaskModuleType[]) => {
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
    setDraft(d => ({ ...d, modules: nextMods }))
    setExpandedModId(nextMods.find(m => m.type === 'strm_gen')?.id || nextMods[0]?.id || null)
  }

  const syncDraftForSave = (d: TaskItem): TaskItem => {
    const stepsSet = new Set<TaskStep>()
    // Reset derived flags before applying currently enabled modules so removed/disabled modules don't leave stale flags.
    let nextBackup = { ...d.backup, cleanEnabled: false }
    let nextStrm = { ...d.strm, sub: false, img: false, nfo: false, other: false, syncDeleteCloud: false, updateMode: 'incremental' as 'incremental' | 'sync' }
    let nextMeta = { ...d.metadata }
    let nextRefresh = { ...d.refresh, servers: [] as string[] }
    for (const m of d.modules) {
      if (!m.enabled) continue
      if (m.type === 'file_sync') {
        stepsSet.add('backup')
        nextBackup = { ...nextBackup, ...m.config }
      } else if (m.type === 'strm_gen') {
        stepsSet.add('strm')
        const um = m.config.updateMode || 'incremental'
        nextStrm = {
          ...nextStrm,
          format: m.config.format || nextStrm.format,
          customBase: m.config.customBase ?? nextStrm.customBase,
          overrideServer: m.config.overrideServer ?? nextStrm.overrideServer,
          structure: m.config.structure || nextStrm.structure,
          updateMode: um,
          dirTimeCheck: Boolean(m.config.dirTimeCheck),
          urlEncode: Boolean(m.config.urlEncode),
          bdmvMerge: Boolean(m.config.bdmvMerge),
          overwrite: Boolean(m.config.overwrite),
          keepLocalAsset: Boolean(m.config.keepLocalAsset),
          keepLocal: Boolean(m.config.keepLocalAsset),
          syncDeleteCloud: um === 'sync',
        }
      } else if (m.type === 'sidecar_sync') {
        nextStrm = {
          ...nextStrm,
          sub: Boolean(m.config.sub),
          img: Boolean(m.config.img),
          nfo: Boolean(m.config.nfo),
          other: Boolean(m.config.other),
        }
      } else if (m.type === 'metadata_scrape') {
        stepsSet.add('metadata')
        nextMeta = { ...nextMeta, ...m.config }
      } else if (m.type === 'media_refresh') {
        stepsSet.add('refresh')
        nextRefresh = { ...nextRefresh, ...m.config }
      } else if (m.type === 'source_cleanup') {
        nextBackup = {
          ...nextBackup,
          cleanEnabled: true,
          cleanDays: Number(m.config.cleanDays ?? 7),
          cleanBase: m.config.cleanBase || 'synced',
          removeEmptyParent: Boolean(m.config.removeEmptyParent),
          maxParentDepth: Number(m.config.maxParentDepth ?? 2),
          forceRemoveNonEmpty: Boolean(m.config.forceRemoveNonEmpty),
        }
      }
    }
    const steps: TaskStep[] = (['backup', 'strm', 'metadata', 'refresh'] as TaskStep[]).filter(s => stepsSet.has(s))
    return {
      ...d,
      steps: steps.length ? steps : ['strm'],
      backup: nextBackup,
      strm: nextStrm,
      metadata: nextMeta,
      refresh: nextRefresh,
      mediaServer: stepsSet.has('refresh') ? nextRefresh.servers[0] || '' : '',
    }
  }

  const save = async () => {
    const finalName = draft.name.trim()
    if (!draft.modules.some(m => m.enabled)) {
      toast.error('请至少启用一个执行模块')
      setTab('modules')
      return
    }
    if (!finalName) {
      setTab('basic')
      toast.error('请填写任务名称')
      return
    }
    if (draft.filter.ignoreRegex.trim()) {
      try { new RegExp(draft.filter.ignoreRegex) } catch {
        setTab('filter')
        toast.error('排除路径规则（正则）格式有误，请检查括号或转义符')
        return
      }
    }
    const nextTask = syncDraftForSave({ ...draft, name: finalName })
    if (backendOnline) {
      setSaving(true)
      try {
        const saved = normalizePipeline(await api.savePipeline(nextTask))
        setTasks(prev => (taskModal.editing ? prev.map(t => (t.id === saved.id ? saved : t)) : [saved, ...prev]))
        toast.success(`已保存任务「${saved.name}」`)
        setRoute('tasks')
        closeTaskModal()
      } catch (e: any) {
        toast.error(`保存失败：${e.message}`)
      } finally {
        setSaving(false)
      }
      return
    }
    if (taskModal.editing) {
      setTasks(prev => prev.map(t => (t.id === nextTask.id ? nextTask : t)))
      addAudit(`更新了任务「${finalName}」`, '任务管理')
    } else {
      setTasks(prev => [nextTask, ...prev])
      addAudit(`创建了任务「${finalName}」`, '任务管理')
    }
    toast.success(`已保存任务「${finalName}」`)
    setRoute('tasks')
    closeTaskModal()
  }

  const renderStrmPreview = (cfg: Record<string, any>) => {
    const base = (String(cfg.overrideServer || '').trim() || mediaWarp.baseUrl || 'http://127.0.0.1:8086').replace(/\/$/, '')
    const fmt = (cfg.format || 'fileid') as 'fileid' | 'path' | 'direct' | 'custom'
    if (fmt === 'fileid') return `${base}/play/id/pan123/89421740?exp=1770000000&sig=9a7e`
    if (fmt === 'path') return `${base}/play/path/pan123/电影/沙丘2.mkv?exp=1770000000&sig=9a7e`
    if (fmt === 'direct') return 'http://openlist:5244/d/电影/沙丘2.mkv'
    return `${(cfg.customBase || 'https://media.yourdomain.com').replace(/\/$/, '')}/电影/沙丘2.mkv`
  }

  const groupedCatalog = ['core', 'media', 'notify', 'cleanup'].map(cat => ({
    cat,
    label: catalog.find(c => c.category === cat)?.categoryLabel || cat,
    items: catalog.filter(c => c.category === cat),
  }))

  return (
    <KDialog
      open={taskModal.open}
      onOpenChange={v => !v && closeTaskModal()}
      title={taskModal.editing ? '编辑任务' : '新建任务'}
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
          </div>
          <div className="flex items-center gap-2">
            <KButton variant="outline" onClick={closeTaskModal}>取消</KButton>
            <KButton variant="primary" disabled={saving} onClick={save}>
              {saving ? '保存中...' : '保存任务'}
            </KButton>
          </div>
        </>
      }
    >
      <div className="grid min-h-0 flex-1 grid-cols-1 sm:grid-cols-[148px_minmax(0,1fr)]">
        {/* Left 4-item navigation */}
        <nav className="flex gap-1 overflow-x-auto border-b border-border bg-subtle p-2.5 sm:flex-col sm:border-b-0 sm:border-r">
          {SECTIONS.map(sec => {
            const active = tab === sec.id && !picker
            return (
              <button
                key={sec.id}
                type="button"
                onClick={() => { setPicker(null); setTab(sec.id) }}
                className={cn(
                  'flex h-9 shrink-0 items-center justify-between rounded-lg px-3 text-left text-[13px] font-medium transition-colors',
                  active
                    ? 'bg-primary-soft primary-text'
                    : 'text-muted-foreground hover:bg-muted hover:text-foreground',
                )}
              >
                <span>{sec.label}</span>
                {sec.id === 'modules' && (
                  <span className="ml-1.5 rounded-full bg-card/80 px-1.5 py-0.5 text-[11px] num text-muted-foreground">
                    {draft.modules.filter(m => m.enabled).length}
                  </span>
                )}
              </button>
            )
          })}
        </nav>

        {/* Right scrolling body */}
        <div className="min-h-0 flex-1 overflow-y-auto px-5 py-4 [scrollbar-gutter:stable]">
          {picker ? (
            <div className="space-y-3">
              <div className="flex items-center justify-between gap-2">
                <KButton variant="outline" size="sm" onClick={() => setPicker(null)}>
                  <ArrowLeft className="h-3.5 w-3.5" /> 返回设置
                </KButton>
                <span className="truncate text-[12.5px] text-muted-foreground">
                  {storages.find(s => s.id === picker.storageId)?.name} / {picker.path.split('/').filter(Boolean).join(' / ') || '根目录'}
                </span>
              </div>
              <div className="max-h-[300px] overflow-y-auto rounded-xl border border-border">
                {picker.path !== '/' && (
                  <button
                    type="button"
                    onClick={() => {
                      const segs = picker.path.split('/').filter(Boolean)
                      segs.pop()
                      setPicker({ ...picker, path: '/' + segs.join('/') })
                    }}
                    className="flex h-9 w-full items-center gap-2 border-b border-border/70 px-3 text-[13px] text-muted-foreground hover:bg-subtle"
                  >
                    <ArrowLeft className="h-3.5 w-3.5" /> 返回上一级
                  </button>
                )}
                {(pickerDirs[`${picker.storageId}:${picker.path}`] || (backendOnline ? [] : ['电影', '剧集', '番剧', '纪录片', '综艺'])).map(name => (
                  <button
                    key={name}
                    type="button"
                    onClick={() => setPicker({ ...picker, path: (picker.path === '/' ? '' : picker.path) + '/' + name })}
                    className="flex h-9 w-full items-center justify-between border-b border-border/70 px-3 text-[13px] last:border-b-0 hover:bg-subtle"
                  >
                    <span className="flex items-center gap-2">
                      <FolderSimple className="h-4 w-4 primary-text" weight="duotone" />
                      {name}
                    </span>
                    <CaretRight className="h-3.5 w-3.5 text-muted-foreground" />
                  </button>
                ))}
                {backendOnline && (pickerDirs[`${picker.storageId}:${picker.path}`] || []).length === 0 && (
                  <div className="py-8 text-center text-[12.5px] text-muted-foreground">当前目录下暂无子文件夹</div>
                )}
              </div>
              <div className="flex gap-2">
                <KInput value={newDirName} onChange={e => setNewDirName(e.target.value)} placeholder="在此处新建文件夹..." />
                <KButton
                  variant="outline"
                  onClick={async () => {
                    const v = newDirName.trim()
                    if (!v) return
                    const full = (picker.path === '/' ? '' : picker.path) + '/' + v
                    if (backendOnline) {
                      try { await api.mkdir(picker.storageId, full) } catch (e: any) { toast.error(`新建失败：${e.message}`); return }
                    }
                    setPickerDirs(prev => ({ ...prev, [picker.path]: [v, ...(prev[picker.path] || [])] }))
                    setNewDirName('')
                    toast.success(`已新建文件夹「${v}」`)
                  }}
                >
                  新建
                </KButton>
              </div>
              <div className="flex justify-end">
                <KButton
                  variant="primary"
                  onClick={() => {
                    if (picker.field === 'src') setDraft(d => ({ ...d, srcPath: picker.path }))
                    else if (picker.field === 'mid') setDraft(d => ({ ...d, midPath: picker.path }))
                    else setDraft(d => ({ ...d, dstPath: picker.path }))
                    setPicker(null)
                  }}
                >
                  选定当前目录
                </KButton>
              </div>
            </div>
          ) : tab === 'basic' ? (
            <div className="space-y-3">
              <div className="space-y-1">
                <label className="text-[12.5px] font-medium text-muted-foreground">任务名称</label>
                <KInput
                  value={draft.name}
                  onChange={e => setDraft(d => ({ ...d, name: e.target.value }))}
                  placeholder="例如：movie 或 4K 电影归档"
                />
              </div>

              <div className="space-y-2">
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">扫描路径（来源存储与目录）</label>
                  <div className="grid grid-cols-1 gap-2 sm:grid-cols-[140px_minmax(0,1fr)_auto]">
                    <KSelect value={draft.srcStorage} onValueChange={v => setDraft(d => ({ ...d, srcStorage: v }))} options={storageOpts} />
                    <KInput className="font-mono text-[12px]" value={draft.srcPath} onChange={e => setDraft(d => ({ ...d, srcPath: e.target.value }))} />
                    <KButton variant="outline" onClick={() => setPicker({ field: 'src', storageId: draft.srcStorage, path: draft.srcPath || '/' })}>浏览</KButton>
                  </div>
                </div>

                {hasBackup && hasStrm && (
                  <div className="space-y-1">
                    <label className="text-[12.5px] font-medium text-muted-foreground">备份中转云盘目录</label>
                    <div className="grid grid-cols-1 gap-2 sm:grid-cols-[140px_minmax(0,1fr)_auto]">
                      <KSelect value={draft.midStorage} onValueChange={v => setDraft(d => ({ ...d, midStorage: v }))} options={storageOpts} />
                      <KInput className="font-mono text-[12px]" value={draft.midPath} onChange={e => setDraft(d => ({ ...d, midPath: e.target.value }))} />
                      <KButton variant="outline" onClick={() => setPicker({ field: 'mid', storageId: draft.midStorage, path: draft.midPath || '/' })}>浏览</KButton>
                    </div>
                  </div>
                )}

                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">
                    {hasStrm ? 'STRM 输出目录' : '目标同步目录'}
                  </label>
                  <div className="grid grid-cols-1 gap-2 sm:grid-cols-[140px_minmax(0,1fr)_auto]">
                    <KSelect value={draft.dstStorage} onValueChange={v => setDraft(d => ({ ...d, dstStorage: v }))} options={storageOpts} />
                    <KInput className="font-mono text-[12px]" value={draft.dstPath} onChange={e => setDraft(d => ({ ...d, dstPath: e.target.value }))} />
                    <KButton variant="outline" onClick={() => setPicker({ field: 'dst', storageId: draft.dstStorage, path: draft.dstPath || '/' })}>浏览</KButton>
                  </div>
                </div>
              </div>

              <div className="space-y-2 pt-1">
                <label className="text-[12.5px] font-medium text-muted-foreground">执行时间</label>
                <KTabs
                  layoutId="tm-sched-thumb"
                  fullWidth
                  value={draft.scheduleMode}
                  onValueChange={v => {
                    const sm = v as ScheduleMode
                    setDraft(d => ({
                      ...d,
                      scheduleMode: sm,
                      scheduleText: sm === 'interval' ? '每 30 分钟' : sm === 'cron' ? '每天 03:17' : sm === 'watch' ? '实时监听' : 'Webhook 触发',
                      cronExpr: sm === 'interval' ? INTERVAL_CRON['每 30 分钟'] : sm === 'cron' ? (d.cronExpr || '17 3 * * *') : '',
                    }))
                  }}
                  items={[
                    { value: 'interval', label: '固定间隔' },
                    { value: 'cron', label: '定时计划' },
                    { value: 'watch', label: '实时监听' },
                    { value: 'webhook', label: 'Webhook' },
                  ]}
                />
                {draft.scheduleMode === 'interval' && (
                  <div className="w-52">
                    <KSelect
                      value={draft.scheduleText}
                      onValueChange={v => setDraft(d => ({ ...d, scheduleText: v, cronExpr: INTERVAL_CRON[v] || '*/30 * * * *' }))}
                      options={[
                        { value: '每 15 分钟', label: '每 15 分钟' },
                        { value: '每 30 分钟', label: '每 30 分钟' },
                        { value: '每 2 小时', label: '每 2 小时' },
                        { value: '每 6 小时', label: '每 6 小时' },
                      ]}
                    />
                  </div>
                )}
                {draft.scheduleMode === 'cron' && (
                  <div className="flex flex-wrap items-center gap-2">
                    <div className="w-32">
                      <KSelect
                        value={cronDay}
                        onValueChange={day => {
                          setCronDay(day)
                          const timePart = (draft.scheduleText.match(/\d{2}:\d{2}/) || ['03:17'])[0]
                          const [hh, mm] = timePart.split(':').map(Number)
                          const dow = day === '每周一' ? '1' : day === '每周五' ? '5' : '*'
                          setDraft(d => ({ ...d, scheduleText: `${day} ${timePart}`, cronExpr: `${mm || 0} ${hh || 3} * * ${dow}` }))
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
                      value={(draft.scheduleText.match(/\d{2}:\d{2}/) || ['03:17'])[0]}
                      onChange={e => {
                        const val = e.target.value
                        const m = val.match(/^(\d{1,2}):(\d{1,2})$/)
                        const dow = cronDay === '每周一' ? '1' : cronDay === '每周五' ? '5' : '*'
                        setDraft(d => ({
                          ...d,
                          scheduleText: `${cronDay} ${val}`,
                          cronExpr: m ? `${Number(m[2]) % 60} ${Number(m[1]) % 24} * * ${dow}` : d.cronExpr,
                        }))
                      }}
                    />
                    <KButton
                      variant="outline"
                      onClick={() => {
                        const h = String(Math.floor(Math.random() * 4) + 1).padStart(2, '0')
                        const m = String(Math.floor(Math.random() * 59)).padStart(2, '0')
                        setCronDay('每天')
                        setDraft(d => ({ ...d, scheduleText: `每天 ${h}:${m}`, cronExpr: `${Number(m)} ${Number(h)} * * *` }))
                        toast.success(`已生成错峰随机时间 ${h}:${m}`)
                      }}
                    >
                      <DiceFive className="h-3.5 w-3.5" /> 随机时间
                    </KButton>
                    <button type="button" onClick={() => setAdvCron(v => !v)} className="ml-auto text-[12px] primary-text hover:underline">
                      {advCron ? '收起 Cron' : '高级定时表达式（Cron）'}
                    </button>
                    {advCron && (
                      <KInput className="mt-1 font-mono text-[12.5px]" value={draft.cronExpr} onChange={e => setDraft(d => ({ ...d, cronExpr: e.target.value }))} />
                    )}
                  </div>
                )}
                {(draft.scheduleMode === 'watch' || draft.scheduleMode === 'webhook') && (
                  <div className="flex items-center gap-2 rounded-lg border border-border bg-subtle px-3 py-2 text-[12.5px] text-muted-foreground">
                    <Info className="h-4 w-4 shrink-0 primary-text" />
                    <span>
                      {draft.scheduleMode === 'watch'
                        ? '实时监测本地目录变化，等待 5 秒文件稳定后自动增量处理。'
                        : '配合 Quark-Auto-Save (QAS)、CloudSaver、CloudDrive2、MoviePilot 或油猴脚本，转存即自动触发。'}
                    </span>
                  </div>
                )}
              </div>

              {/* Quick flow summary */}
              <div className="rounded-xl border border-border bg-subtle px-3.5 py-2.5">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="flex flex-wrap items-center gap-1.5 text-[12px] text-muted-foreground">
                    <span>已选模块：</span>
                    {draft.modules.filter(m => m.enabled).map((m, idx, arr) => {
                      const def = catalog.find(c => c.type === m.type)
                      return (
                        <React.Fragment key={m.id}>
                          <span className="font-medium text-foreground">{def?.short || m.type}</span>
                          {idx < arr.length - 1 && <ArrowRight className="h-3 w-3 opacity-50" />}
                        </React.Fragment>
                      )
                    })}
                  </div>
                  <button type="button" onClick={() => setTab('modules')} className="text-[12px] font-medium primary-text hover:underline">
                    去调整模块 →
                  </button>
                </div>
              </div>
            </div>
          ) : tab === 'modules' ? (
            <div className="space-y-3">
              {/* Quick presets */}
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="text-[12.5px] text-muted-foreground">按顺序依次执行，点击模块标题展开配置</span>
                <div className="flex flex-wrap items-center gap-1.5 text-[11.5px]">
                  <button type="button" onClick={() => applyPreset(['strm_gen'])} className="rounded-md border border-border bg-card px-2 py-1 text-muted-foreground hover:bg-muted hover:text-foreground">仅生成 STRM</button>
                  <button type="button" onClick={() => applyPreset(['strm_gen', 'sidecar_sync', 'media_refresh'])} className="rounded-md border border-border bg-card px-2 py-1 text-muted-foreground hover:bg-muted hover:text-foreground">STRM + 刷新</button>
                  <button type="button" onClick={() => applyPreset(['file_sync', 'strm_gen', 'sidecar_sync', 'metadata_scrape', 'media_refresh'])} className="rounded-md border border-primary/40 bg-primary-soft px-2 py-1 primary-text">全流程归档</button>
                </div>
              </div>

              {/* Ordered module cards */}
              <div className="space-y-2">
                {draft.modules.map((mod, idx) => {
                  const def = catalog.find(c => c.type === mod.type)
                  const isOpen = expandedModId === mod.id
                  return (
                    <div
                      key={mod.id}
                      className={cn(
                        'overflow-hidden rounded-xl border transition-colors',
                        mod.enabled ? 'border-border bg-card' : 'border-border/60 bg-subtle/50 opacity-75',
                      )}
                    >
                      <div className="flex items-center gap-2 px-3 py-2.5">
                        <span className="grid h-6 w-6 shrink-0 place-items-center rounded-md bg-subtle text-[11.5px] font-semibold num text-muted-foreground">
                          {idx + 1}
                        </span>
                        <button
                          type="button"
                          onClick={() => setExpandedModId(isOpen ? null : mod.id)}
                          className="flex min-w-0 flex-1 items-center gap-2.5 text-left"
                        >
                          <ModuleIcon type={mod.type} className="h-4 w-4 shrink-0 primary-text" />
                          <div className="min-w-0 flex-1">
                            <div className="truncate text-[13.5px] font-medium text-foreground">{def?.name || mod.type}</div>
                            <div className="truncate text-[11.5px] text-muted-foreground">{def?.desc}</div>
                          </div>
                        </button>
                        <div className="flex shrink-0 items-center gap-0.5">
                          <button type="button" title="上移" disabled={idx === 0} onClick={() => moveModule(idx, -1)} className="grid h-7 w-7 place-items-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-30">
                            <ArrowUp className="h-3.5 w-3.5" />
                          </button>
                          <button type="button" title="下移" disabled={idx === draft.modules.length - 1} onClick={() => moveModule(idx, 1)} className="grid h-7 w-7 place-items-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-30">
                            <ArrowDown className="h-3.5 w-3.5" />
                          </button>
                          <KSwitch
                            checked={mod.enabled}
                            onCheckedChange={v => setDraft(d => ({ ...d, modules: d.modules.map(m => (m.id === mod.id ? { ...m, enabled: v } : m)) }))}
                          />
                          <button type="button" title="移除模块" onClick={() => removeModule(mod.id)} className="ml-0.5 grid h-7 w-7 place-items-center rounded-md text-muted-foreground hover:bg-[hsl(var(--destructive-soft))] hover:text-[hsl(var(--destructive))]">
                            <Trash className="h-3.5 w-3.5" />
                          </button>
                          <button type="button" title={isOpen ? '收起' : '展开配置'} onClick={() => setExpandedModId(isOpen ? null : mod.id)} className="grid h-7 w-7 place-items-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground">
                            <CaretDown className={cn('h-3.5 w-3.5 transition-transform duration-150', isOpen && 'rotate-180')} />
                          </button>
                        </div>
                      </div>

                      {isOpen && (
                        <div className="anim-acc border-t border-border/70 bg-subtle/40 px-4 py-3.5">
                          {mod.type === 'strm_gen' && (
                            <div className="space-y-3">
                              <div className="space-y-1.5">
                                <label className="text-[12.5px] font-medium text-muted-foreground">STRM 生成模式（决定 .strm 文件里写什么地址）</label>
                                <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                                  {(['fileid', 'path', 'direct', 'custom'] as const).map(fmt => {
                                    const active = (mod.config.format || 'fileid') === fmt
                                    const info = STRM_MODE_INFO[fmt]
                                    return (
                                      <button
                                        key={fmt}
                                        type="button"
                                        onClick={() => updateModuleConfig(mod.id, { format: fmt })}
                                        className={cn(
                                          'rounded-lg border p-2.5 text-left transition-colors',
                                          active ? 'border-primary bg-primary-soft/65' : 'border-border bg-card hover:bg-subtle',
                                        )}
                                      >
                                        <div className="text-[12.5px] font-semibold text-foreground">{info.label}</div>
                                        <div className="mt-0.5 text-[11px] leading-relaxed text-muted-foreground">{info.desc}</div>
                                      </button>
                                    )
                                  })}
                                </div>
                              </div>

                              {(mod.config.format || 'fileid') === 'custom' && (
                                <KInput
                                  className="font-mono text-[12px]"
                                  placeholder="例如：https://media.yourdomain.com 或 /mnt/cloud"
                                  value={mod.config.customBase || ''}
                                  onChange={e => updateModuleConfig(mod.id, { customBase: e.target.value })}
                                />
                              )}

                              <div className="space-y-1">
                                <label className="text-[11.5px] text-muted-foreground">覆盖默认服务地址（可选，留空继承全局基础地址）</label>
                                <KInput
                                  className="font-mono text-[12px]"
                                  placeholder="留空继承全局基础地址"
                                  value={mod.config.overrideServer || ''}
                                  onChange={e => updateModuleConfig(mod.id, { overrideServer: e.target.value })}
                                />
                              </div>

                              <div className="space-y-1">
                                <div className="text-[11.5px] text-muted-foreground">文件内容预览</div>
                                <div className="truncate rounded-lg border border-border bg-card px-3 py-1.5 font-mono text-[11.5px] text-foreground/85">
                                  {renderStrmPreview(mod.config)}
                                </div>
                              </div>

                              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                                <div className="space-y-1">
                                  <label className="text-[12px] font-medium text-muted-foreground">更新方式</label>
                                  <KTabs
                                    fullWidth
                                    value={mod.config.updateMode || 'incremental'}
                                    onValueChange={v => updateModuleConfig(mod.id, { updateMode: v })}
                                    items={[
                                      { value: 'incremental', label: '增量生成' },
                                      { value: 'sync', label: '同步生成' },
                                    ]}
                                  />
                                  <p className="text-[11px] text-muted-foreground">
                                    {(mod.config.updateMode || 'incremental') === 'incremental'
                                      ? '仅新增文件，不删除远端已不存在的 .strm。'
                                      : '跟随远端清理失效 .strm（受五重防误删保护）。'}
                                  </p>
                                </div>
                                <div className="space-y-1">
                                  <label className="text-[12px] font-medium text-muted-foreground">目录结构</label>
                                  <KTabs
                                    fullWidth
                                    value={mod.config.structure || 'tree'}
                                    onValueChange={v => updateModuleConfig(mod.id, { structure: v })}
                                    items={[
                                      { value: 'tree', label: '保持原目录' },
                                      { value: 'flat', label: '平铺根目录' },
                                    ]}
                                  />
                                </div>
                              </div>

                              <div className="grid grid-cols-1 gap-x-4 sm:grid-cols-2">
                                <SwitchRow title="目录时间检查" desc="跳过未变动目录，大幅提速" checked={mod.config.dirTimeCheck !== false} onCheckedChange={v => updateModuleConfig(mod.id, { dirTimeCheck: v })} />
                                <SwitchRow title="URL 编码" desc="兼容中文、# 与 % 等特殊符号" checked={mod.config.urlEncode !== false} onCheckedChange={v => updateModuleConfig(mod.id, { urlEncode: v })} />
                                <SwitchRow title="BDMV 蓝光原盘合并" desc="自动选取最大 .m2ts 生成主文件" checked={mod.config.bdmvMerge !== false} onCheckedChange={v => updateModuleConfig(mod.id, { bdmvMerge: v })} />
                                <SwitchRow title="覆盖已有 STRM" checked={Boolean(mod.config.overwrite)} onCheckedChange={v => updateModuleConfig(mod.id, { overwrite: v })} />
                                {(mod.config.updateMode || 'incremental') === 'sync' && (
                                  <SwitchRow title="保留本地刮削的文件" desc="避免误删 Emby/Kodi 生成的海报与 NFO" checked={mod.config.keepLocalAsset !== false} onCheckedChange={v => updateModuleConfig(mod.id, { keepLocalAsset: v })} />
                                )}
                              </div>

                              {/* Optional per-task plugin overrides */}
                              <div className="rounded-lg border border-border bg-card">
                                <button
                                  type="button"
                                  onClick={() => setPluginOvOpen(v => !v)}
                                  className="flex w-full items-center justify-between px-3 py-2 text-left text-[12.5px] font-medium text-foreground"
                                >
                                  <span>任务级插件覆盖（可选，默认继承全局插件设置）</span>
                                  <CaretDown className={cn('h-3.5 w-3.5 text-muted-foreground transition-transform', pluginOvOpen && 'rotate-180')} />
                                </button>
                                {pluginOvOpen && (
                                  <div className="grid grid-cols-1 gap-1.5 border-t border-border/70 p-3 sm:grid-cols-2">
                                    {extensions.map(ext => {
                                      const ov = draft.pluginOverrides?.[ext.id]
                                      const enabled = ov && typeof ov.enabled === 'boolean' ? ov.enabled : ext.enabled
                                      return (
                                        <div key={ext.id} className="flex items-center justify-between rounded-md bg-subtle px-2.5 py-1.5 text-[12px]">
                                          <span className="truncate">{ext.name}</span>
                                          <KSwitch
                                            checked={enabled}
                                            onCheckedChange={v =>
                                              setDraft(d => ({
                                                ...d,
                                                pluginOverrides: {
                                                  ...(d.pluginOverrides || {}),
                                                  [ext.id]: { ...(d.pluginOverrides?.[ext.id] || {}), enabled: v },
                                                },
                                              }))
                                            }
                                          />
                                        </div>
                                      )
                                    })}
                                  </div>
                                )}
                              </div>
                            </div>
                          )}

                          {mod.type === 'file_sync' && (
                            <div className="space-y-3">
                              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                                <div className="space-y-1">
                                  <label className="text-[12px] font-medium text-muted-foreground">写入方式</label>
                                  <KSelect
                                    value={mod.config.writeMode || 'copy'}
                                    onValueChange={v => updateModuleConfig(mod.id, { writeMode: v })}
                                    options={[
                                      { value: 'copy', label: '常规复制' },
                                      { value: 'hardlink', label: '硬链接（省空间）' },
                                      { value: 'symlink', label: '软链接' },
                                    ]}
                                  />
                                </div>
                                <div className="space-y-1">
                                  <label className="text-[12px] font-medium text-muted-foreground">并发线程数</label>
                                  <KInput type="number" min={1} max={8} className="num" value={mod.config.threads ?? 2} onChange={e => updateModuleConfig(mod.id, { threads: Number(e.target.value) })} />
                                </div>
                              </div>
                              <div className="grid grid-cols-2 gap-2">
                                {([
                                  ['ifMissing', '目标不存在时同步'],
                                  ['ifSizeDiff', '文件大小不同时同步'],
                                  ['ifNewer', '源文件更新时同步'],
                                  ['forceOverwrite', '强制覆盖已有文件'],
                                ] as const).map(([k, lbl]) => (
                                  <label key={k} className="flex h-9 cursor-pointer items-center gap-2 rounded-lg border border-border bg-card px-3 text-[12px]">
                                    <KCheckbox checked={Boolean(mod.config[k])} onCheckedChange={v => updateModuleConfig(mod.id, { [k]: v })} />
                                    <span className="truncate">{lbl}</span>
                                  </label>
                                ))}
                              </div>
                              <SwitchRow title="慢速存储兼容模式" desc="拉长单文件超时并建议并发为 1" checked={Boolean(mod.config.slowMode)} onCheckedChange={v => updateModuleConfig(mod.id, { slowMode: v })} />
                            </div>
                          )}

                          {mod.type === 'sidecar_sync' && (
                            <div className="space-y-2.5">
                              <div className="grid grid-cols-2 gap-2 sm:grid-cols-4">
                                {([
                                  ['sub', '字幕 (.srt/.ass)'],
                                  ['img', '图片 (.jpg/.png)'],
                                  ['nfo', 'NFO 信息'],
                                  ['other', '其他自定义后缀'],
                                ] as const).map(([k, lbl]) => (
                                  <label key={k} className="flex h-9 cursor-pointer items-center gap-2 rounded-lg border border-border bg-card px-3 text-[12px]">
                                    <KCheckbox checked={Boolean(mod.config[k])} onCheckedChange={v => updateModuleConfig(mod.id, { [k]: v })} />
                                    <span className="truncate">{lbl}</span>
                                  </label>
                                ))}
                              </div>
                              <SwitchRow title="覆盖本地已有同名附属文件" checked={Boolean(mod.config.overwrite)} onCheckedChange={v => updateModuleConfig(mod.id, { overwrite: v })} />
                            </div>
                          )}

                          {mod.type === 'metadata_scrape' && (
                            <div className="space-y-2.5">
                              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                                <div className="space-y-1">
                                  <label className="text-[12px] font-medium text-muted-foreground">识别来源</label>
                                  <KSelect
                                    value={mod.config.source || 'tmdb'}
                                    onValueChange={v => updateModuleConfig(mod.id, { source: v })}
                                    options={[
                                      { value: 'tmdb', label: 'TMDB 影视库' },
                                      { value: 'bangumi', label: 'Bangumi 番剧库' },
                                    ]}
                                  />
                                </div>
                                <div className="space-y-1">
                                  <label className="text-[12px] font-medium text-muted-foreground">优先语言</label>
                                  <KSelect
                                    value={mod.config.lang || 'zh-CN'}
                                    onValueChange={v => updateModuleConfig(mod.id, { lang: v })}
                                    options={[
                                      { value: 'zh-CN', label: '简体中文' },
                                      { value: 'zh-TW', label: '繁体中文' },
                                      { value: 'ja-JP', label: '日文原名' },
                                    ]}
                                  />
                                </div>
                              </div>
                              <SwitchRow title="写入标准 NFO 文件" checked={mod.config.writeNfo !== false} onCheckedChange={v => updateModuleConfig(mod.id, { writeNfo: v })} />
                              <SwitchRow title="下载海报与背景图" checked={mod.config.downloadPoster !== false} onCheckedChange={v => updateModuleConfig(mod.id, { downloadPoster: v })} />
                              <SwitchRow title="保留本地已有刮削文件不覆盖" checked={mod.config.keepExisting !== false} onCheckedChange={v => updateModuleConfig(mod.id, { keepExisting: v })} />
                            </div>
                          )}

                          {mod.type === 'cover_extract' && (
                            <div className="space-y-2.5">
                              <SwitchRow title="优先使用网盘缩略图" desc="支持光鸭云盘等带预览图的驱动" checked={mod.config.preferCloudThumb !== false} onCheckedChange={v => updateModuleConfig(mod.id, { preferCloudThumb: v })} />
                              <SwitchRow title="无缩略图时自动截取视频画面" desc="需系统已安装 ffmpeg" checked={mod.config.ffmpegFallback !== false} onCheckedChange={v => updateModuleConfig(mod.id, { ffmpegFallback: v })} />
                              <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-3">
                                <div className="space-y-1">
                                  <label className="text-[12px] text-muted-foreground">截取秒数</label>
                                  <KInput value={mod.config.sec || '12'} onChange={e => updateModuleConfig(mod.id, { sec: e.target.value })} />
                                </div>
                                <div className="space-y-1">
                                  <label className="text-[12px] text-muted-foreground">宽度 (px)</label>
                                  <KInput value={mod.config.width || '640'} onChange={e => updateModuleConfig(mod.id, { width: e.target.value })} />
                                </div>
                                <div className="space-y-1">
                                  <label className="text-[12px] text-muted-foreground">封面文件名模板</label>
                                  <KInput className="font-mono text-[12px]" value={mod.config.template || '{name}.jpg'} onChange={e => updateModuleConfig(mod.id, { template: e.target.value })} />
                                </div>
                              </div>
                            </div>
                          )}

                          {mod.type === 'filename_fix' && (
                            <div className="space-y-2.5">
                              <div className="space-y-1">
                                <label className="text-[12px] text-muted-foreground">非法字符替换为</label>
                                <KInput className="w-32" value={mod.config.replace || '_'} onChange={e => updateModuleConfig(mod.id, { replace: e.target.value })} />
                              </div>
                              <SwitchRow title="自动去除首尾空格" checked={mod.config.trim !== false} onCheckedChange={v => updateModuleConfig(mod.id, { trim: v })} />
                              <SwitchRow title="超长文件名自动截断（230 字节内）" desc="自动缩短过长文件名，保留海报（-poster）与字幕语言（.zh-CN）后缀" checked={mod.config.compatTruncate !== false} onCheckedChange={v => updateModuleConfig(mod.id, { compatTruncate: v })} />
                            </div>
                          )}

                          {mod.type === 'media_refresh' && (
                            <div className="space-y-3">
                              <div className="grid grid-cols-2 gap-2 sm:grid-cols-4">
                                {serverNames.map(srv => {
                                  const list: string[] = Array.isArray(mod.config.servers) ? mod.config.servers : []
                                  const checked = list.includes(srv)
                                  return (
                                    <label key={srv} className="flex h-9 cursor-pointer items-center gap-2 rounded-lg border border-border bg-card px-3 text-[12px]">
                                      <KCheckbox
                                        checked={checked}
                                        onCheckedChange={() =>
                                          updateModuleConfig(mod.id, {
                                            servers: checked ? list.filter(x => x !== srv) : [...list, srv],
                                          })
                                        }
                                      />
                                      <span>{srv}</span>
                                    </label>
                                  )
                                })}
                              </div>
                              <KTabs
                                fullWidth
                                value={mod.config.mode || 'targeted'}
                                onValueChange={v => updateModuleConfig(mod.id, { mode: v })}
                                items={[
                                  { value: 'targeted', label: '仅刷新变动目录' },
                                  { value: 'library', label: '刷新整个媒体库' },
                                ]}
                              />
                            </div>
                          )}

                          {mod.type === 'source_cleanup' && (
                            <div className="space-y-3">
                              {(!hasBackup || storages.find(s => s.id === draft.srcStorage)?.type !== 'local') && (
                                <div className="rounded-lg border border-[hsl(var(--warning)/0.45)] bg-[hsl(var(--warning-soft))] px-3 py-2 text-[12px] warning-text">
                                  提示：仅当任务同时启用「文件备份同步」且来源存储为「本地存储」时，源文件才会进入复核清理队列。
                                </div>
                              )}
                              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                                <div className="space-y-1">
                                  <label className="text-[12px] text-muted-foreground">延迟天数（0 为立即进入复核）</label>
                                  <KInput type="number" min={0} className="num" value={mod.config.cleanDays ?? 7} onChange={e => updateModuleConfig(mod.id, { cleanDays: Number(e.target.value) })} />
                                </div>
                                <div className="space-y-1">
                                  <label className="text-[12px] text-muted-foreground">计时基准</label>
                                  <KSelect
                                    value={mod.config.cleanBase || 'synced'}
                                    onValueChange={v => updateModuleConfig(mod.id, { cleanBase: v })}
                                    options={[
                                      { value: 'synced', label: '按同步完成时间' },
                                      { value: 'created', label: '按文件创建时间' },
                                    ]}
                                  />
                                </div>
                              </div>
                              <SwitchRow title="清理空上级目录（最多向上 2 层）" checked={mod.config.removeEmptyParent !== false} onCheckedChange={v => updateModuleConfig(mod.id, { removeEmptyParent: v })} />
                              <SwitchRow title="强制删除非空上级目录" desc="高风险：可能误删同目录字幕或海报" danger checked={Boolean(mod.config.forceRemoveNonEmpty)} onCheckedChange={v => updateModuleConfig(mod.id, { forceRemoveNonEmpty: v })} />
                            </div>
                          )}
                        </div>
                      )}
                    </div>
                  )
                })}
              </div>

              {/* Extensible "+ Add Module" picker */}
              {!addMenuOpen ? (
                <button
                  type="button"
                  onClick={() => setAddMenuOpen(true)}
                  className="pressable flex w-full items-center justify-center gap-2 rounded-xl border border-dashed border-primary/50 bg-primary-soft/35 py-2.5 text-[13px] font-medium primary-text hover:bg-primary-soft/65"
                >
                  <Plus className="h-4 w-4" weight="bold" />
                  <span>添加模块</span>
                </button>
              ) : (
                <div className="anim-acc space-y-3 rounded-xl border border-primary/40 bg-subtle/60 p-3.5">
                  <div className="flex items-center justify-between">
                    <span className="text-[13px] font-semibold text-foreground">选择要添加的执行模块</span>
                    <button type="button" onClick={() => setAddMenuOpen(false)} className="text-[12px] text-muted-foreground hover:text-foreground">
                      收起
                    </button>
                  </div>
                  {groupedCatalog.map(grp => (
                    <div key={grp.cat} className="space-y-1.5">
                      <div className="text-[11.5px] font-medium text-muted-foreground">{grp.label}</div>
                      <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                        {grp.items.map(item => {
                          const exists = draft.modules.some(m => m.type === item.type)
                          return (
                            <button
                              key={item.type}
                              type="button"
                              disabled={exists}
                              onClick={() => addModule(item)}
                              className="pressable flex items-start gap-2.5 rounded-lg border border-border bg-card p-2.5 text-left hover:border-primary/60 hover:bg-primary-soft/35 disabled:cursor-not-allowed disabled:opacity-45"
                            >
                              <ModuleIcon type={item.type} className="mt-0.5 h-4 w-4 shrink-0 primary-text" />
                              <div className="min-w-0">
                                <div className="flex items-center gap-1.5 text-[12.5px] font-medium text-foreground">
                                  <span>{item.name}</span>
                                  {exists && <span className="rounded bg-muted px-1 py-0.5 text-[10px] text-muted-foreground">已添加</span>}
                                </div>
                                <div className="line-clamp-2 text-[11px] text-muted-foreground">{item.desc}</div>
                              </div>
                            </button>
                          )
                        })}
                      </div>
                    </div>
                  ))}
                </div>
              )}
            </div>
          ) : tab === 'filter' ? (
            <div className="space-y-3">
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">媒体文件最小体积</label>
                  <div className="grid grid-cols-[1fr_76px] gap-1.5">
                    <KInput className="num" placeholder="不限" value={draft.filter.minSize} onChange={e => setDraft(d => ({ ...d, filter: { ...d.filter, minSize: e.target.value } }))} />
                    <KSelect value={draft.filter.minUnit} onValueChange={v => setDraft(d => ({ ...d, filter: { ...d.filter, minUnit: v as 'KB' | 'MB' | 'GB' } }))} options={[{ value: 'KB', label: 'KB' }, { value: 'MB', label: 'MB' }, { value: 'GB', label: 'GB' }]} />
                  </div>
                </div>
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">媒体文件最大体积</label>
                  <div className="grid grid-cols-[1fr_76px] gap-1.5">
                    <KInput className="num" placeholder="不限" value={draft.filter.maxSize} onChange={e => setDraft(d => ({ ...d, filter: { ...d.filter, maxSize: e.target.value } }))} />
                    <KSelect value={draft.filter.maxUnit} onValueChange={v => setDraft(d => ({ ...d, filter: { ...d.filter, maxUnit: v as 'MB' | 'GB' } }))} options={[{ value: 'MB', label: 'MB' }, { value: 'GB', label: 'GB' }]} />
                  </div>
                </div>
              </div>
              <div className="space-y-1.5">
                <label className="text-[12.5px] font-medium text-muted-foreground">文件后缀过滤</label>
                <KTabs
                  layoutId="tm-ext-thumb"
                  fullWidth
                  value={draft.filter.extMode}
                  onValueChange={v => setDraft(d => ({ ...d, filter: { ...d.filter, extMode: v as 'all' | 'include' | 'exclude' } }))}
                  items={[
                    { value: 'all', label: '继承全局' },
                    { value: 'include', label: '仅包含' },
                    { value: 'exclude', label: '排除' },
                  ]}
                />
                {draft.filter.extMode !== 'all' && (
                  <KInput
                    className="font-mono text-[12.5px]"
                    placeholder="例如：mkv, mp4, iso, cas"
                    value={draft.filter.exts.join(', ')}
                    onChange={e => setDraft(d => ({ ...d, filter: { ...d.filter, exts: e.target.value.split(/[,，]/).map(s => s.trim()).filter(Boolean) } }))}
                  />
                )}
              </div>
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">排除路径正则</label>
                  <KInput className="font-mono text-[12.5px]" placeholder="Sample|Extras|@eaDir" value={draft.filter.ignoreRegex} onChange={e => setDraft(d => ({ ...d, filter: { ...d.filter, ignoreRegex: e.target.value } }))} />
                </div>
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">文件名跳过关键词</label>
                  <KInput placeholder="预告片, 花絮, 广告" value={draft.filter.skipKeywords.join(', ')} onChange={e => setDraft(d => ({ ...d, filter: { ...d.filter, skipKeywords: e.target.value.split(/[,，]/).map(s => s.trim()).filter(Boolean) } }))} />
                </div>
              </div>
              <div className="grid grid-cols-1 gap-2.5 pt-1 sm:grid-cols-3">
                <div className="space-y-1">
                  <label className="text-[12px] font-medium text-muted-foreground">扫描并发</label>
                  <KInput type="number" min={1} max={16} className="num" value={draft.filter.scanConc} onChange={e => setDraft(d => ({ ...d, filter: { ...d.filter, scanConc: Math.max(1, Math.min(16, Number(e.target.value) || 1)) } }))} />
                </div>
                <div className="space-y-1">
                  <label className="text-[12px] font-medium text-muted-foreground">伴随文件并发</label>
                  <KInput type="number" min={1} max={16} className="num" value={draft.filter.subConc} onChange={e => setDraft(d => ({ ...d, filter: { ...d.filter, subConc: Math.max(1, Math.min(16, Number(e.target.value) || 1)) } }))} />
                </div>
                <div className="space-y-1">
                  <label className="text-[12px] font-medium text-muted-foreground">请求延时 (ms)</label>
                  <KInput type="number" min={0} max={10000} className="num" value={draft.filter.delayMs} onChange={e => setDraft(d => ({ ...d, filter: { ...d.filter, delayMs: Math.max(0, Math.min(10000, Number(e.target.value) || 0)) } }))} />
                </div>
              </div>
              <SwitchRow title="启用随机延时防风控" checked={draft.filter.jitter} onCheckedChange={v => setDraft(d => ({ ...d, filter: { ...d.filter, jitter: v } }))} />
            </div>
          ) : (
            <div className="space-y-3">
              <SwitchRow
                title="防掉盘保护"
                desc="本地挂载丢失标识文件时自动暂停任务，防止误删或误写入本地空目录"
                checked={draft.mountCheck}
                onCheckedChange={v => setDraft(d => ({ ...d, mountCheck: v }))}
              />
              {draft.mountCheck && (
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">挂载标识文件</label>
                  <KInput className="font-mono text-[12.5px]" value={draft.mountFile} placeholder=".mount_ok" onChange={e => setDraft(d => ({ ...d, mountFile: e.target.value }))} />
                </div>
              )}
              <div className="h-px bg-border" />
              <SwitchRow title="扫描不完整或部分失败时跳过删除" checked={draft.safety.blockOnError} onCheckedChange={v => setDraft(d => ({ ...d, safety: { ...d.safety, blockOnError: v } }))} />
              <SwitchRow title="平铺目录重名冲突时跳过删除" checked={draft.safety.blockFlatConflict} onCheckedChange={v => setDraft(d => ({ ...d, safety: { ...d.safety, blockFlatConflict: v } }))} />
              <div className="grid grid-cols-1 gap-2.5 pt-1 sm:grid-cols-3">
                <div className="space-y-1">
                  <label className="text-[12px] font-medium text-muted-foreground">单次最大删除比例 (%)</label>
                  <KInput type="number" min={1} max={100} className="num" value={draft.safety.maxDeletePct} onChange={e => setDraft(d => ({ ...d, safety: { ...d.safety, maxDeletePct: Math.max(1, Math.min(100, Number(e.target.value) || 30)) } }))} />
                </div>
                <div className="space-y-1">
                  <label className="text-[12px] font-medium text-muted-foreground">触发保护的文件总数</label>
                  <KInput type="number" min={1} max={100000} className="num" value={draft.safety.minFileCount} onChange={e => setDraft(d => ({ ...d, safety: { ...d.safety, minFileCount: Math.max(1, Number(e.target.value) || 100) } }))} />
                </div>
                <div className="space-y-1">
                  <label className="text-[12px] font-medium text-muted-foreground">连续缺失确认次数</label>
                  <KInput type="number" min={1} max={20} className="num" value={draft.safety.graceRuns} onChange={e => setDraft(d => ({ ...d, safety: { ...d.safety, graceRuns: Math.max(1, Math.min(20, Number(e.target.value) || 3)) } }))} />
                </div>
              </div>
            </div>
          )}
        </div>
      </div>
    </KDialog>
  )
}
