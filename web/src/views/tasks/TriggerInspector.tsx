import React from 'react'
import { toast } from 'sonner'
import { IconChevronDown, IconDice, IconInfo, IconTrigger } from '@/components/icons/AppIcons'
import type { ScheduleMode, TaskItem } from '@/data/store'
import { KButton, KInput, KSelect, KTabs, SwitchRow } from '@/components/kit/KitPrimitives'
import { cn } from '@/lib/utils'
import {
  INTERVAL_CRON,
  buildCronFromSimple,
  deriveScheduleText,
  isValidCron5,
  parseStandardCron,
} from './workflowUtils'

export interface TriggerInspectorProps {
  draft: TaskItem
  setDraft: React.Dispatch<React.SetStateAction<TaskItem>>
  systemSettings: Record<string, any>
  advOverrideOpen: boolean
  setAdvOverrideOpen: React.Dispatch<React.SetStateAction<boolean>>
  advCron: boolean
  setAdvCron: React.Dispatch<React.SetStateAction<boolean>>
  cronDay: string
  setCronDay: React.Dispatch<React.SetStateAction<string>>
  cronTime: string
  setCronTime: React.Dispatch<React.SetStateAction<string>>
}

export function TriggerInspector({
  draft,
  setDraft,
  systemSettings,
  advOverrideOpen,
  setAdvOverrideOpen,
  advCron,
  setAdvCron,
  cronDay,
  setCronDay,
  cronTime,
  setCronTime,
}: TriggerInspectorProps) {
  const ovFilter = Boolean(draft.filter.override)
  const ovSafety = Boolean(draft.safety.override)
  const [delayDraft, setDelayDraft] = React.useState<string | null>(null)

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
          <div className="space-y-2 pt-0.5">
            {!advCron ? (
              <div className="flex flex-wrap items-center gap-2">
                <div className="w-28">
                  <KSelect
                    aria-label="定时执行频率"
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
            ) : (
              <KInput
                aria-label="Cron 表达式"
                className="font-mono text-[12px]"
                placeholder="例如：0 4 * * 1-5"
                value={draft.cronExpr}
                onChange={e => setDraft(d => ({ ...d, cronExpr: e.target.value, scheduleText: e.target.value.trim() ? `Cron: ${e.target.value.trim()}` : '定时计划' }))}
              />
            )}
            <div className="flex justify-end">
              <button
                type="button"
                onClick={() => {
                  if (advCron) {
                    const expr = draft.cronExpr.trim()
                    if (expr) {
                      const parsed = parseStandardCron(expr)
                      if (parsed.ok) {
                        setCronDay(parsed.day)
                        setCronTime(parsed.time)
                        setAdvCron(false)
                        return
                      }
                    }
                    const built = buildCronFromSimple(cronDay, cronTime || '03:17')
                    if (built.ok) {
                      setCronTime(built.normTime)
                      setDraft(d => ({ ...d, scheduleText: built.scheduleText, cronExpr: built.cronExpr }))
                    }
                    setAdvCron(false)
                    return
                  }
                  setAdvCron(true)
                }}
                className="text-[12px] primary-text hover:underline"
              >
                {advCron ? '切回简单定时' : '高级 Cron 表达式'}
              </button>
            </div>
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
                    <KInput type="number" min={0} max={16} className="num" value={draft.filter.scanConc || ''} placeholder="全局" onChange={e => setDraft(d => ({ ...d, filter: { ...d.filter, scanConc: Math.max(0, Number(e.target.value) || 0) } }))} />
                  </div>
                  <div className="space-y-1">
                    <label className="text-[11.5px] text-muted-foreground">请求延时 ms</label>
                    <KInput
                      type="number"
                      min={0}
                      max={10000}
                      className="num"
                      aria-label="请求延时毫秒"
                      value={delayDraft !== null ? delayDraft : (draft.filter.delayMs === 0 ? 0 : (draft.filter.delayMs || ''))}
                      onChange={e => {
                        const raw = e.target.value
                        setDelayDraft(raw)
                        if (raw === '') return
                        const n = Number(raw)
                        if (Number.isFinite(n) && n >= 0) {
                          setDraft(d => ({ ...d, filter: { ...d.filter, delayMs: Math.min(10000, Math.round(n)) } }))
                        }
                      }}
                      onBlur={() => {
                        if (delayDraft !== null) {
                          const raw = delayDraft.trim()
                          const n = raw === '' ? 0 : Number(raw)
                          setDraft(d => ({ ...d, filter: { ...d.filter, delayMs: Number.isFinite(n) && n >= 0 ? Math.min(10000, Math.round(n)) : 0 } }))
                          setDelayDraft(null)
                        }
                      }}
                    />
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
                    <KInput type="number" min={0} max={100} className="num" value={draft.safety.maxDeletePct ?? ''} onChange={e => setDraft(d => ({ ...d, safety: { ...d.safety, maxDeletePct: e.target.value === '' ? 0 : Math.max(0, Math.min(100, Number(e.target.value) || 0)) } }))} />
                  </div>
                  <div className="space-y-1">
                    <label className="text-[11px] text-muted-foreground">起算文件数</label>
                    <KInput type="number" min={0} className="num" value={draft.safety.minFileCount || ''} onChange={e => setDraft(d => ({ ...d, safety: { ...d.safety, minFileCount: Math.max(0, Number(e.target.value) || 0) } }))} />
                  </div>
                  <div className="space-y-1">
                    <label className="text-[11px] text-muted-foreground">确认次数</label>
                    <KInput type="number" min={0} max={20} className="num" value={draft.safety.graceRuns || ''} onChange={e => setDraft(d => ({ ...d, safety: { ...d.safety, graceRuns: Math.max(0, Number(e.target.value) || 0) } }))} />
                  </div>
                </div>
                <SwitchRow title="扫描异常时禁止删除" checked={Boolean(draft.safety.blockOnError ?? true)} onCheckedChange={v => setDraft(d => ({ ...d, safety: { ...d.safety, blockOnError: v } }))} />
                <SwitchRow title="平铺重名冲突时禁止删除" checked={Boolean(draft.safety.blockFlatConflict ?? true)} onCheckedChange={v => setDraft(d => ({ ...d, safety: { ...d.safety, blockFlatConflict: v } }))} />
              </div>
            )}
          </div>
        )}
      </div>
    </div>
  )
}
