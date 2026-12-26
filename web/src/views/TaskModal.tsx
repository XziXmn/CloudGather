import React, { useEffect, useState } from 'react'
import {
  ArrowLeft,
  ArrowRight,
  ArrowsClockwise,
  CaretRight,
  Check,
  CloudArrowUp,
  DiceFive,
  FilmStrip,
  FolderSimple,
  Info,
  Sparkle,
} from '@phosphor-icons/react'
import { toast } from 'sonner'
import {
  makeDefaultTask,
  normalizePipeline,
  sortSteps,
  TASK_STEPS,
  useApp,
  type ScheduleMode,
  type TaskItem,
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

const STEP_META: Array<{ id: TaskStep; Icon: typeof CloudArrowUp }> = [
  { id: 'backup', Icon: CloudArrowUp },
  { id: 'strm', Icon: FilmStrip },
  { id: 'metadata', Icon: Sparkle },
  { id: 'refresh', Icon: ArrowsClockwise },
]

const SECTIONS = [
  { id: 'basic', label: '基础' },
  { id: 'backup', label: '备份' },
  { id: 'strm', label: 'STRM' },
  { id: 'meta', label: '元数据与影库' },
  { id: 'filter', label: '过滤' },
  { id: 'safety', label: '安全' },
]

const SERVER_OPTIONS = ['飞牛影视', 'Emby', 'Jellyfin', 'Plex']

export function TaskModal() {
  const { taskModal, closeTaskModal, storages, setTasks, addAudit, setRoute, backendOnline } = useApp()
  const [tab, setTab] = useState('basic')
  const [draft, setDraft] = useState<TaskItem>(() => makeDefaultTask())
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
      setPicker(null)
      const defId = storages[0]?.id
      const next = taskModal.editing
        ? normalizePipeline(JSON.parse(JSON.stringify(taskModal.editing)))
        : makeDefaultTask(taskModal.preset, defId)
      setDraft(next)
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
        setPickerDirs(prev => ({ ...prev, [picker.path]: dirs }))
      })
      .catch(() => {})
  }, [picker?.storageId, picker?.path, backendOnline])

  const hasBackup = draft.steps.includes('backup')
  const hasStrm = draft.steps.includes('strm')
  const hasMeta = draft.steps.includes('metadata')
  const hasRefresh = draft.steps.includes('refresh')

  const toggleStep = (step: TaskStep) => {
    setDraft(d => {
      const exists = d.steps.includes(step)
      if (exists && d.steps.length === 1) {
        toast.warning('至少保留一个执行步骤')
        return d
      }
      const nextSteps = sortSteps(exists ? d.steps.filter(s => s !== step) : [...d.steps, step])
      return { ...d, steps: nextSteps }
    })
  }

  const applyPreset = (steps: TaskStep[]) => {
    setDraft(d => ({ ...d, steps: sortSteps(steps) }))
  }

  const storageOpts = storages.map(s => ({ value: s.id, label: s.name }))
  const strmPreview =
    draft.strm.format === 'fileid'
      ? 'http://cirro.home.lan:8086/play/id/123_89421740?sig=9a7e'
      : draft.strm.format === 'path'
        ? 'http://cirro.home.lan:8086/play/123云盘/影视库/电影/Dune.mkv'
        : draft.strm.format === 'direct'
          ? 'https://cdn.123pan.cn/v1/direct/89421740?auth=71c9'
          : `${draft.strm.customBase || 'https://media.yourdomain.com'}/play/Dune.mkv`

  const save = async () => {
    const finalName = draft.name.trim()
    if (!finalName) {
      setTab('basic')
      toast.error('请填写任务名称')
      return
    }
    if (draft.filter.ignoreRegex.trim()) {
      try { new RegExp(draft.filter.ignoreRegex) } catch {
        setTab('filter')
        toast.error('忽略路径规则格式有误，请检查括号或特殊字符')
        return
      }
    }
    const nextTask: TaskItem = {
      ...draft,
      name: finalName,
      mediaServer: hasRefresh ? draft.refresh.servers[0] || '' : '',
    }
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
      addAudit(`更新了任务「${finalName}」`, '任务调度')
    } else {
      setTasks(prev => [nextTask, ...prev])
      addAudit(`创建了任务「${finalName}」`, '任务调度')
    }
    toast.success(`已保存任务「${finalName}」`)
    setRoute('tasks')
    closeTaskModal()
  }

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
      <div className="grid min-h-0 flex-1 grid-cols-1 sm:grid-cols-[152px_minmax(0,1fr)]">
        {/* Left section nav */}
        <nav className="flex gap-1 overflow-x-auto border-b border-border bg-subtle p-2.5 sm:flex-col sm:border-b-0 sm:border-r">
          {SECTIONS.map(sec => {
            const disabled =
              (sec.id === 'backup' && !hasBackup) ||
              (sec.id === 'strm' && !hasStrm) ||
              (sec.id === 'meta' && !hasMeta && !hasRefresh)
            const active = tab === sec.id && !picker
            return (
              <button
                key={sec.id}
                type="button"
                disabled={disabled}
                onClick={() => { setPicker(null); setTab(sec.id) }}
                className={cn(
                  'h-9 shrink-0 rounded-lg px-3 text-left text-[13px] font-medium transition-colors disabled:cursor-not-allowed disabled:opacity-35',
                  active
                    ? 'bg-primary-soft primary-text'
                    : 'text-muted-foreground hover:bg-muted hover:text-foreground',
                )}
              >
                {sec.label}
              </button>
            )
          })}
        </nav>

        {/* Right scrolling content (fixed outer modal dimensions, 0px resize) */}
        <div className="min-h-0 flex-1 overflow-y-auto px-5 py-4 [scrollbar-gutter:stable]">
          {picker ? (
            <div className="space-y-3">
              <div className="flex items-center justify-between gap-2">
                <KButton variant="outline" size="sm" onClick={() => setPicker(null)}>
                  <ArrowLeft className="h-3.5 w-3.5" /> 返回配置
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
                {(pickerDirs[picker.path] || ['电影', '剧集', '番剧', '纪录片', '综艺']).map(name => (
                  <button
                    key={name}
                    type="button"
                    onClick={() =>
                      setPicker({
                        ...picker,
                        path: (picker.path === '/' ? '' : picker.path) + '/' + name,
                      })
                    }
                    className="flex h-9 w-full items-center justify-between border-b border-border/70 px-3 text-[13px] last:border-b-0 hover:bg-subtle"
                  >
                    <span className="flex items-center gap-2">
                      <FolderSimple className="h-4 w-4 primary-text" weight="duotone" />
                      {name}
                    </span>
                    <CaretRight className="h-3.5 w-3.5 text-muted-foreground" />
                  </button>
                ))}
              </div>
              <div className="flex gap-2">
                <KInput
                  value={newDirName}
                  onChange={e => setNewDirName(e.target.value)}
                  placeholder="在此处新建文件夹名称..."
                />
                <KButton
                  variant="outline"
                  onClick={async () => {
                    const v = newDirName.trim()
                    if (!v) return
                    const full = (picker.path === '/' ? '' : picker.path) + '/' + v
                    if (backendOnline) {
                      try {
                        await api.mkdir(picker.storageId, full)
                      } catch (e: any) {
                        toast.error(`新建失败：${e.message}`)
                        return
                      }
                    }
                    setPickerDirs(prev => ({
                      ...prev,
                      [picker.path]: [v, ...(prev[picker.path] || (backendOnline ? [] : ['电影', '剧集', '番剧', '纪录片', '综艺']))],
                    }))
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
            <div className="space-y-2.5">
              <div className="space-y-1">
                <label className="text-[12.5px] font-medium text-muted-foreground">任务名称</label>
                <KInput
                  value={draft.name}
                  onChange={e => setDraft(d => ({ ...d, name: e.target.value }))}
                  placeholder="例如：4K 电影全流程归档"
                />
              </div>

              {/* Composable Building-Block Steps */}
              <div className="space-y-1.5">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <label className="text-[12.5px] font-medium text-muted-foreground">组合步骤（按顺序串联执行）</label>
                  <div className="flex items-center gap-1.5 text-[11.5px]">
                    <button type="button" onClick={() => applyPreset(['backup'])} className="rounded px-1.5 py-0.5 text-muted-foreground hover:bg-muted hover:text-foreground">仅备份</button>
                    <button type="button" onClick={() => applyPreset(['strm', 'refresh'])} className="rounded px-1.5 py-0.5 text-muted-foreground hover:bg-muted hover:text-foreground">STRM + 刷新</button>
                    <button type="button" onClick={() => applyPreset(['backup', 'strm', 'metadata', 'refresh'])} className="rounded px-1.5 py-0.5 primary-text hover:bg-primary-soft">全流程</button>
                  </div>
                </div>
                <div className="grid grid-cols-2 gap-2">
                  {STEP_META.map(({ id, Icon }) => {
                    const checked = draft.steps.includes(id)
                    return (
                      <button
                        key={id}
                        type="button"
                        onClick={() => toggleStep(id)}
                        className={cn(
                          'pressable flex items-start gap-2 rounded-xl border px-2.5 py-2 text-left',
                          checked
                            ? 'border-primary/65 bg-primary-soft/65'
                            : 'border-border bg-card hover:bg-subtle',
                        )}
                      >
                        <span
                          className={cn(
                            'mt-0.5 grid h-4 w-4 shrink-0 place-items-center rounded-[5px] border transition-colors',
                            checked ? 'border-primary bg-primary text-primary-foreground' : 'border-input bg-card',
                          )}
                        >
                          {checked && <Check className="h-3 w-3" weight="bold" />}
                        </span>
                        <div className="min-w-0 flex-1">
                          <div className="flex items-center gap-1.5 text-[13px] font-medium text-foreground">
                            <Icon className="h-3.5 w-3.5 primary-text" weight={checked ? 'fill' : 'regular'} />
                            <span>{TASK_STEPS[id].label}</span>
                          </div>
                          <div className="truncate text-[11px] text-muted-foreground">
                            {TASK_STEPS[id].desc}
                          </div>
                        </div>
                      </button>
                    )
                  })}
                </div>
                <div className="flex flex-wrap items-center gap-1.5 rounded-lg bg-subtle px-3 py-1 text-[12px] text-muted-foreground">
                  <span>执行顺序：</span>
                  {draft.steps.map((s, i) => (
                    <React.Fragment key={s}>
                      <span className="font-medium text-foreground">{TASK_STEPS[s].label}</span>
                      {i < draft.steps.length - 1 && <ArrowRight className="h-3 w-3 opacity-50" />}
                    </React.Fragment>
                  ))}
                </div>
              </div>

              {/* Dynamic Paths based on composed steps */}
              <div className="space-y-2">
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">来源目录</label>
                  <div className="grid grid-cols-1 gap-2 sm:grid-cols-[126px_minmax(0,1fr)_auto]">
                    <KSelect value={draft.srcStorage} onValueChange={v => setDraft(d => ({ ...d, srcStorage: v }))} options={storageOpts} />
                    <KInput className="font-mono text-[12px]" value={draft.srcPath} onChange={e => setDraft(d => ({ ...d, srcPath: e.target.value }))} />
                    <KButton variant="outline" onClick={() => setPicker({ field: 'src', storageId: draft.srcStorage, path: draft.srcPath || '/' })}>浏览</KButton>
                  </div>
                </div>
                {hasBackup && hasStrm && (
                  <div className="space-y-1">
                    <label className="text-[12.5px] font-medium text-muted-foreground">备份云盘目录</label>
                    <div className="grid grid-cols-1 gap-2 sm:grid-cols-[126px_minmax(0,1fr)_auto]">
                      <KSelect value={draft.midStorage} onValueChange={v => setDraft(d => ({ ...d, midStorage: v }))} options={storageOpts} />
                      <KInput className="font-mono text-[12px]" value={draft.midPath} onChange={e => setDraft(d => ({ ...d, midPath: e.target.value }))} />
                      <KButton variant="outline" onClick={() => setPicker({ field: 'mid', storageId: draft.midStorage, path: draft.midPath || '/' })}>浏览</KButton>
                    </div>
                  </div>
                )}
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">
                    {hasStrm ? 'STRM 输出目录' : '目标备份目录'}
                  </label>
                  <div className="grid grid-cols-1 gap-2 sm:grid-cols-[126px_minmax(0,1fr)_auto]">
                    <KSelect value={draft.dstStorage} onValueChange={v => setDraft(d => ({ ...d, dstStorage: v }))} options={storageOpts} />
                    <KInput className="font-mono text-[12px]" value={draft.dstPath} onChange={e => setDraft(d => ({ ...d, dstPath: e.target.value }))} />
                    <KButton variant="outline" onClick={() => setPicker({ field: 'dst', storageId: draft.dstStorage, path: draft.dstPath || '/' })}>浏览</KButton>
                  </div>
                </div>
              </div>

              {/* Schedule */}
              <div className="space-y-2">
                <label className="text-[12.5px] font-medium text-muted-foreground">运行方式</label>
                <KTabs
                  layoutId="tm-sched-thumb"
                  fullWidth
                  value={draft.scheduleMode}
                  onValueChange={v => {
                    const sm = v as ScheduleMode
                    setDraft(d => ({
                      ...d,
                      scheduleMode: sm,
                      scheduleText: sm === 'interval' ? '每 30 分钟' : sm === 'cron' ? '每天 03:17' : sm === 'watch' ? '实时监听' : '外部回调',
                    }))
                  }}
                  items={[
                    { value: 'interval', label: '固定间隔' },
                    { value: 'cron', label: '定时计划' },
                    { value: 'watch', label: '实时监听' },
                    { value: 'webhook', label: '外部回调' },
                  ]}
                />
                {draft.scheduleMode === 'interval' && (
                  <div className="w-52">
                    <KSelect
                      value={draft.scheduleText}
                      onValueChange={v => setDraft(d => ({ ...d, scheduleText: v }))}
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
                          setDraft(d => ({
                            ...d,
                            scheduleText: `${day} ${timePart}`,
                            cronExpr: `${mm || 0} ${hh || 3} * * ${dow}`,
                          }))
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
                      onChange={e => setDraft(d => ({ ...d, scheduleText: `${cronDay} ${e.target.value}` }))}
                    />
                    <KButton
                      variant="outline"
                      onClick={() => {
                        const h = String(Math.floor(Math.random() * 4) + 1).padStart(2, '0')
                        const m = String(Math.floor(Math.random() * 59)).padStart(2, '0')
                        setDraft(d => ({ ...d, scheduleText: `每天 ${h}:${m}`, cronExpr: `${Number(m)} ${Number(h)} * * *` }))
                        toast.success(`已生成错峰时间 ${h}:${m}`)
                      }}
                    >
                      <DiceFive className="h-3.5 w-3.5" /> 错峰随机
                    </KButton>
                    <button
                      type="button"
                      onClick={() => setAdvCron(v => !v)}
                      className="ml-auto text-[12px] primary-text hover:underline"
                    >
                      {advCron ? '收起高级表达式' : '高级表达式'}
                    </button>
                    {advCron && (
                      <KInput
                        className="mt-1 font-mono text-[12.5px]"
                        value={draft.cronExpr}
                        onChange={e => setDraft(d => ({ ...d, cronExpr: e.target.value }))}
                      />
                    )}
                  </div>
                )}
                {(draft.scheduleMode === 'watch' || draft.scheduleMode === 'webhook') && (
                  <div className="flex items-center gap-2 rounded-lg border border-border bg-subtle px-3 py-2 text-[12.5px] text-muted-foreground">
                    <Info className="h-4 w-4 shrink-0 primary-text" />
                    <span>
                      {draft.scheduleMode === 'watch'
                        ? '自动等待文件写入稳定 5 秒后再触发，防止处理半截下载文件。'
                        : '仅在外部工具推送变更通知时，增量处理发生变动的子文件夹。'}
                    </span>
                  </div>
                )}
              </div>
            </div>
          ) : tab === 'backup' ? (
            <div className="space-y-3">
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">写入方式</label>
                  <KSelect
                    value={draft.backup.writeMode}
                    onValueChange={v => setDraft(d => ({ ...d, backup: { ...d.backup, writeMode: v as 'copy' | 'hardlink' | 'symlink' } }))}
                    options={[
                      { value: 'copy', label: '常规复制' },
                      { value: 'hardlink', label: '硬链接（省空间）' },
                      { value: 'symlink', label: '软链接' },
                    ]}
                  />
                </div>
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">并发线程数</label>
                  <KInput
                    type="number"
                    min={1}
                    max={8}
                    className="num"
                    value={draft.backup.threads}
                    onChange={e => setDraft(d => ({ ...d, backup: { ...d.backup, threads: Number(e.target.value) } }))}
                  />
                </div>
              </div>
              <div className="space-y-1.5">
                <label className="text-[12.5px] font-medium text-muted-foreground">增量判断规则</label>
                <div className="grid grid-cols-2 gap-2">
                  {([
                    ['ifMissing', '目标不存在时同步'],
                    ['ifSizeDiff', '文件大小不一致时同步'],
                    ['ifNewer', '源文件更新时同步'],
                    ['forceOverwrite', '强制覆盖已存在文件'],
                  ] as const).map(([k, lbl]) => (
                    <label
                      key={k}
                      className="flex h-9 cursor-pointer items-center gap-2 rounded-lg border border-border bg-subtle px-3 text-[12.5px]"
                    >
                      <KCheckbox
                        checked={draft.backup[k]}
                        onCheckedChange={v => setDraft(d => ({ ...d, backup: { ...d.backup, [k]: v } }))}
                      />
                      <span className="truncate">{lbl}</span>
                    </label>
                  ))}
                </div>
              </div>
              <SwitchRow
                title="慢速存储兼容模式"
                desc="拉长单文件超时并建议并发不超过 1"
                checked={draft.backup.slowMode}
                onCheckedChange={v => setDraft(d => ({ ...d, backup: { ...d.backup, slowMode: v } }))}
              />
              <SwitchRow
                title="同步成功后延迟清理源文件"
                desc="经远端存在性与大小复核后才会执行"
                checked={draft.backup.cleanEnabled}
                onCheckedChange={v => setDraft(d => ({ ...d, backup: { ...d.backup, cleanEnabled: v } }))}
              />
              {draft.backup.cleanEnabled && (
                <div className="space-y-3 rounded-xl border border-border bg-subtle p-3.5">
                  <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                    <div className="space-y-1">
                      <label className="text-[12px] font-medium text-muted-foreground">延迟天数（0 为立即）</label>
                      <KInput
                        type="number"
                        min={0}
                        className="num"
                        value={draft.backup.cleanDays}
                        onChange={e => setDraft(d => ({ ...d, backup: { ...d.backup, cleanDays: Number(e.target.value) } }))}
                      />
                    </div>
                    <div className="space-y-1">
                      <label className="text-[12px] font-medium text-muted-foreground">计时基准</label>
                      <KSelect
                        value={draft.backup.cleanBase}
                        onValueChange={v => setDraft(d => ({ ...d, backup: { ...d.backup, cleanBase: v as 'synced' | 'created' } }))}
                        options={[
                          { value: 'synced', label: '按同步完成时间' },
                          { value: 'created', label: '按文件创建时间' },
                        ]}
                      />
                    </div>
                  </div>
                  <SwitchRow
                    title="清理空上级目录（最多向上 2 层）"
                    checked={draft.backup.removeEmptyParent}
                    onCheckedChange={v => setDraft(d => ({ ...d, backup: { ...d.backup, removeEmptyParent: v } }))}
                  />
                  <SwitchRow
                    title="强制删除非空上级目录"
                    desc="高风险：可能误清同目录字幕或海报"
                    danger
                    checked={draft.backup.forceRemoveNonEmpty}
                    onCheckedChange={v => setDraft(d => ({ ...d, backup: { ...d.backup, forceRemoveNonEmpty: v } }))}
                  />
                </div>
              )}
            </div>
          ) : tab === 'strm' ? (
            <div className="space-y-3">
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">覆盖默认服务（留空继承）</label>
                  <KInput
                    className="font-mono text-[12px]"
                    placeholder="继承全局默认"
                    value={draft.strm.overrideServer}
                    onChange={e => setDraft(d => ({ ...d, strm: { ...d.strm, overrideServer: e.target.value } }))}
                  />
                </div>
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">链接格式</label>
                  <KSelect
                    value={draft.strm.format}
                    onValueChange={v => setDraft(d => ({ ...d, strm: { ...d.strm, format: v as TaskItem['strm']['format'] } }))}
                    options={[
                      { value: 'fileid', label: '文件唯一编号（防改名失效）' },
                      { value: 'path', label: '目录路径模式' },
                      { value: 'direct', label: '原始真实直链' },
                      { value: 'custom', label: '自定义外部地址' },
                    ]}
                  />
                </div>
              </div>
              {draft.strm.format === 'custom' && (
                <KInput
                  className="font-mono text-[12px]"
                  placeholder="https://media.yourdomain.com"
                  value={draft.strm.customBase}
                  onChange={e => setDraft(d => ({ ...d, strm: { ...d.strm, customBase: e.target.value } }))}
                />
              )}
              <div className="truncate rounded-lg border border-border bg-subtle px-3 py-2 font-mono text-[12px] text-muted-foreground">
                {strmPreview}
              </div>
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">输出目录结构</label>
                  <KTabs
                    layoutId="tm-struct-thumb"
                    fullWidth
                    value={draft.strm.structure}
                    onValueChange={v => setDraft(d => ({ ...d, strm: { ...d.strm, structure: v as 'tree' | 'flat' } }))}
                    items={[
                      { value: 'tree', label: '保持层级' },
                      { value: 'flat', label: '扁平铺平' },
                    ]}
                  />
                </div>
                <div className="flex items-end pb-1">
                  <div className="flex w-full items-center justify-between">
                    <span className="text-[13px]">覆盖已有链接</span>
                    <KSwitch
                      checked={draft.strm.overwrite}
                      onCheckedChange={v => setDraft(d => ({ ...d, strm: { ...d.strm, overwrite: v } }))}
                    />
                  </div>
                </div>
              </div>
              <div className="space-y-1.5">
                <label className="text-[12.5px] font-medium text-muted-foreground">同目录附属文件同步</label>
                <div className="grid grid-cols-2 gap-2">
                  {([
                    ['sub', '外挂字幕'],
                    ['img', '海报封面图'],
                    ['nfo', 'NFO 信息文件'],
                    ['other', '其他自定义后缀'],
                  ] as const).map(([k, lbl]) => (
                    <label
                      key={k}
                      className="flex h-9 cursor-pointer items-center gap-2 rounded-lg border border-border bg-subtle px-3 text-[12.5px]"
                    >
                      <KCheckbox
                        checked={draft.strm[k]}
                        onCheckedChange={v => setDraft(d => ({ ...d, strm: { ...d.strm, [k]: v } }))}
                      />
                      <span>{lbl}</span>
                    </label>
                  ))}
                </div>
              </div>
              <SwitchRow
                title="云端删除后清理本地失效 STRM"
                checked={draft.strm.syncDeleteCloud}
                onCheckedChange={v => setDraft(d => ({ ...d, strm: { ...d.strm, syncDeleteCloud: v } }))}
              />
              <SwitchRow
                title="本地删除后反向删除云端文件"
                checked={draft.strm.syncDeleteLocal}
                onCheckedChange={v => setDraft(d => ({ ...d, strm: { ...d.strm, syncDeleteLocal: v } }))}
              />
            </div>
          ) : tab === 'meta' ? (
            <div className="space-y-4">
              {hasMeta && (
                <div className="space-y-3 rounded-xl border border-border bg-subtle p-4">
                  <div className="text-[13.5px] font-semibold text-foreground">元数据更新</div>
                  <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                    <div className="space-y-1">
                      <label className="text-[12px] font-medium text-muted-foreground">刮削来源</label>
                      <KSelect
                        value={draft.metadata.source}
                        onValueChange={v => setDraft(d => ({ ...d, metadata: { ...d.metadata, source: v as 'tmdb' | 'bangumi' } }))}
                        options={[
                          { value: 'tmdb', label: 'TMDB 影视库' },
                          { value: 'bangumi', label: 'Bangumi 番剧库' },
                        ]}
                      />
                    </div>
                    <div className="space-y-1">
                      <label className="text-[12px] font-medium text-muted-foreground">优先语言</label>
                      <KSelect
                        value={draft.metadata.lang}
                        onValueChange={v => setDraft(d => ({ ...d, metadata: { ...d.metadata, lang: v } }))}
                        options={[
                          { value: 'zh-CN', label: '简体中文' },
                          { value: 'zh-TW', label: '繁体中文' },
                          { value: 'ja-JP', label: '日文原名' },
                        ]}
                      />
                    </div>
                  </div>
                  <div>
                    <SwitchRow title="写入 NFO 信息文件" checked={draft.metadata.writeNfo} onCheckedChange={v => setDraft(d => ({ ...d, metadata: { ...d.metadata, writeNfo: v } }))} />
                    <SwitchRow title="下载海报与剧照封面" checked={draft.metadata.downloadPoster} onCheckedChange={v => setDraft(d => ({ ...d, metadata: { ...d.metadata, downloadPoster: v } }))} />
                    <SwitchRow title="保留本地已有刮削产物不覆盖" checked={draft.metadata.keepExisting} onCheckedChange={v => setDraft(d => ({ ...d, metadata: { ...d.metadata, keepExisting: v } }))} />
                  </div>
                </div>
              )}
              {hasRefresh && (
                <div className="space-y-3 rounded-xl border border-border bg-subtle p-4">
                  <div className="text-[13.5px] font-semibold text-foreground">影库刷新</div>
                  <div className="grid grid-cols-2 gap-2">
                    {SERVER_OPTIONS.map(srv => {
                      const checked = draft.refresh.servers.includes(srv)
                      return (
                        <label key={srv} className="flex h-9 cursor-pointer items-center gap-2 rounded-lg border border-border bg-card px-3 text-[12.5px]">
                          <KCheckbox
                            checked={checked}
                            onCheckedChange={() =>
                              setDraft(d => ({
                                ...d,
                                refresh: {
                                  ...d.refresh,
                                  servers: checked
                                    ? d.refresh.servers.filter(x => x !== srv)
                                    : [...d.refresh.servers, srv],
                                },
                              }))
                            }
                          />
                          <span>{srv}</span>
                        </label>
                      )
                    })}
                  </div>
                  <KTabs
                    layoutId="tm-ref-thumb"
                    fullWidth
                    value={draft.refresh.mode}
                    onValueChange={v => setDraft(d => ({ ...d, refresh: { ...d.refresh, mode: v as 'targeted' | 'library' } }))}
                    items={[
                      { value: 'targeted', label: '仅刷新变动目录' },
                      { value: 'library', label: '刷新整个媒体库' },
                    ]}
                  />
                </div>
              )}
            </div>
          ) : tab === 'filter' ? (
            <div className="space-y-3">
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">最小文件大小</label>
                  <div className="grid grid-cols-[1fr_76px] gap-1.5">
                    <KInput
                      className="num"
                      placeholder="不限"
                      value={draft.filter.minSize}
                      onChange={e => setDraft(d => ({ ...d, filter: { ...d.filter, minSize: e.target.value } }))}
                    />
                    <KSelect
                      value={draft.filter.minUnit}
                      onValueChange={v => setDraft(d => ({ ...d, filter: { ...d.filter, minUnit: v as 'KB' | 'MB' | 'GB' } }))}
                      options={[
                        { value: 'KB', label: 'KB' },
                        { value: 'MB', label: 'MB' },
                        { value: 'GB', label: 'GB' },
                      ]}
                    />
                  </div>
                </div>
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">最大文件大小</label>
                  <div className="grid grid-cols-[1fr_76px] gap-1.5">
                    <KInput
                      className="num"
                      placeholder="不限"
                      value={draft.filter.maxSize}
                      onChange={e => setDraft(d => ({ ...d, filter: { ...d.filter, maxSize: e.target.value } }))}
                    />
                    <KSelect
                      value={draft.filter.maxUnit}
                      onValueChange={v => setDraft(d => ({ ...d, filter: { ...d.filter, maxUnit: v as 'MB' | 'GB' } }))}
                      options={[
                        { value: 'MB', label: 'MB' },
                        { value: 'GB', label: 'GB' },
                      ]}
                    />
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
                    { value: 'all', label: '不限制' },
                    { value: 'include', label: '仅包含' },
                    { value: 'exclude', label: '排除' },
                  ]}
                />
                {draft.filter.extMode !== 'all' && (
                  <KInput
                    className="font-mono text-[12.5px]"
                    placeholder="例如：mkv, mp4, iso"
                    value={draft.filter.exts.join(', ')}
                    onChange={e => setDraft(d => ({ ...d, filter: { ...d.filter, exts: e.target.value.split(/[,，]/).map(s => s.trim()).filter(Boolean) } }))}
                  />
                )}
              </div>
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">忽略路径规则</label>
                  <KInput
                    className="font-mono text-[12.5px]"
                    placeholder="Sample|Extras"
                    value={draft.filter.ignoreRegex}
                    onChange={e => setDraft(d => ({ ...d, filter: { ...d.filter, ignoreRegex: e.target.value } }))}
                  />
                </div>
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">跳过关键词</label>
                  <KInput
                    placeholder="预告片, 花絮"
                    value={draft.filter.skipKeywords.join(', ')}
                    onChange={e => setDraft(d => ({ ...d, filter: { ...d.filter, skipKeywords: e.target.value.split(/[,，]/).map(s => s.trim()).filter(Boolean) } }))}
                  />
                </div>
              </div>
              <div className="grid grid-cols-1 gap-2.5 pt-1 sm:grid-cols-3">
                <div className="space-y-1">
                  <label className="text-[12px] font-medium text-muted-foreground">扫描并发</label>
                  <KInput type="number" className="num" value={draft.filter.scanConc} onChange={e => setDraft(d => ({ ...d, filter: { ...d.filter, scanConc: Number(e.target.value) } }))} />
                </div>
                <div className="space-y-1">
                  <label className="text-[12px] font-medium text-muted-foreground">附属并发</label>
                  <KInput type="number" className="num" value={draft.filter.subConc} onChange={e => setDraft(d => ({ ...d, filter: { ...d.filter, subConc: Number(e.target.value) } }))} />
                </div>
                <div className="space-y-1">
                  <label className="text-[12px] font-medium text-muted-foreground">请求间隔 (ms)</label>
                  <KInput type="number" className="num" value={draft.filter.delayMs} onChange={e => setDraft(d => ({ ...d, filter: { ...d.filter, delayMs: Number(e.target.value) } }))} />
                </div>
              </div>
              <SwitchRow
                title="启用随机微延时防风控"
                checked={draft.filter.jitter}
                onCheckedChange={v => setDraft(d => ({ ...d, filter: { ...d.filter, jitter: v } }))}
              />
            </div>
          ) : (
            <div className="space-y-3">
              <SwitchRow
                title="挂载身份防脱盘保护"
                desc="检测到掉盘自动暂停任务，避免写穿本地空目录"
                checked={draft.mountCheck}
                onCheckedChange={v => setDraft(d => ({ ...d, mountCheck: v }))}
              />
              {draft.mountCheck && (
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">预期挂载标识文件</label>
                  <KInput
                    className="font-mono text-[12.5px]"
                    value={draft.mountFile}
                    placeholder=".mount_ok"
                    onChange={e => setDraft(d => ({ ...d, mountFile: e.target.value }))}
                  />
                </div>
              )}
              <div className="h-px bg-border" />
              <SwitchRow
                title="扫描异常或部分失败后拦截删除"
                checked={draft.safety.blockOnError}
                onCheckedChange={v => setDraft(d => ({ ...d, safety: { ...d.safety, blockOnError: v } }))}
              />
              <SwitchRow
                title="拦截扁平化同名覆盖冲突"
                checked={draft.safety.blockFlatConflict}
                onCheckedChange={v => setDraft(d => ({ ...d, safety: { ...d.safety, blockFlatConflict: v } }))}
              />
              <div className="grid grid-cols-1 gap-2.5 pt-1 sm:grid-cols-3">
                <div className="space-y-1">
                  <label className="text-[12px] font-medium text-muted-foreground">删比例上限 (%)</label>
                  <KInput type="number" className="num" value={draft.safety.maxDeletePct} onChange={e => setDraft(d => ({ ...d, safety: { ...d.safety, maxDeletePct: Number(e.target.value) } }))} />
                </div>
                <div className="space-y-1">
                  <label className="text-[12px] font-medium text-muted-foreground">最小文件阈值</label>
                  <KInput type="number" className="num" value={draft.safety.minFileCount} onChange={e => setDraft(d => ({ ...d, safety: { ...d.safety, minFileCount: Number(e.target.value) } }))} />
                </div>
                <div className="space-y-1">
                  <label className="text-[12px] font-medium text-muted-foreground">宽限次数</label>
                  <KInput type="number" className="num" value={draft.safety.graceRuns} onChange={e => setDraft(d => ({ ...d, safety: { ...d.safety, graceRuns: Number(e.target.value) } }))} />
                </div>
              </div>
            </div>
          )}
        </div>
      </div>
    </KDialog>
  )
}
