import React from 'react'
import { IconArrowDown, IconArrowRight, IconArrowUp, IconPlus, IconTrigger } from '@/components/icons/AppIcons'
import {
  MODIFIERS_BY_NODE,
  type ModuleDef,
  type TaskItem,
  type TaskModuleType,
  type WorkflowEndpoint,
  type WorkflowNode,
  type WorkflowSpec,
} from '@/data/store'
import { KSwitch } from '@/components/kit/KitPrimitives'
import { cn } from '@/lib/utils'
import { NodeIcon, hasUpstreamOutput, type Selection } from './workflowUtils'

export interface WorkflowCanvasProps {
  draft: TaskItem
  wf: WorkflowSpec
  sel: Selection
  defOf: (type: TaskModuleType) => ModuleDef
  describeEndpoint: (ep?: WorkflowEndpoint, fallback?: string) => string
  onSelect: (sel: Selection) => void
  onInsertAt: (idx: number) => void
  onApplyTemplate: (kind: 'strm' | 'sync_scrape' | 'complete_zh') => void
  onMoveNode: (idx: number, delta: -1 | 1) => void
  onToggleNode: (nodeId: string, enabled: boolean) => void
  onAttachMod: (nodeId: string) => void
}

export function WorkflowCanvas({
  draft,
  wf,
  sel,
  defOf,
  describeEndpoint,
  onSelect,
  onInsertAt,
  onApplyTemplate,
  onMoveNode,
  onToggleNode,
  onAttachMod,
}: WorkflowCanvasProps) {
  return (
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
          onClick={() => onSelect({ kind: 'trigger' })}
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
            onClick={() => onInsertAt(0)}
            title="在此处插入步骤"
            aria-label="在流程开头插入步骤"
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
              <p className="mt-1 text-[12.5px] text-muted-foreground">每个步骤自带输入/输出目录，后续默认承接上一步输出，规则直接挂载到步骤下。</p>
            </div>
            <div className="surface-tray grid grid-cols-1 gap-1.5 text-left sm:grid-cols-3">
              <button
                type="button"
                onClick={() => onApplyTemplate('strm')}
                className="rounded-[12px] border border-border/75 bg-card p-3.5 shadow-[0_1px_2px_rgba(15,23,42,0.025)] transition-colors hover:border-primary/50 hover:bg-primary-soft/35"
              >
                <div className="text-[13px] font-semibold text-foreground">网盘 STRM 入库</div>
                <div className="mt-1 text-[11.5px] text-muted-foreground">STRM → 刷新</div>
              </button>
              <button
                type="button"
                onClick={() => onApplyTemplate('sync_scrape')}
                className="rounded-[12px] border border-border/75 bg-card p-3.5 shadow-[0_1px_2px_rgba(15,23,42,0.025)] transition-colors hover:border-primary/50 hover:bg-primary-soft/35"
              >
                <div className="text-[13px] font-semibold text-foreground">同步 + STRM + 刮削</div>
                <div className="mt-1 text-[11.5px] text-muted-foreground">同步 → STRM → 刮削</div>
              </button>
              <button
                type="button"
                onClick={() => onApplyTemplate('complete_zh')}
                className="rounded-[12px] border border-border/75 bg-card p-3.5 shadow-[0_1px_2px_rgba(15,23,42,0.025)] transition-colors hover:border-primary/50 hover:bg-primary-soft/35"
              >
                <div className="text-[13px] font-semibold text-foreground">补全 + 汉化</div>
                <div className="mt-1 text-[11.5px] text-muted-foreground">补全 → 汉化 → 刷新</div>
              </button>
            </div>
          </div>
        ) : (
          wf.nodes.map((node: WorkflowNode, idx: number) => {
            const def = defOf(node.type)
            const isNodeSel = sel.kind === 'node' && sel.nodeId === node.id
            const allowedMods = MODIFIERS_BY_NODE[node.type] || []
            const brokenPrevInput = node.enabled && node.type !== 'media_refresh' && node.input?.mode === 'prev' && !hasUpstreamOutput(wf.nodes, idx)
            const brokenPrevOutput = node.enabled && node.type === 'metadata_scrape' && node.output?.mode === 'prev' && !hasUpstreamOutput(wf.nodes, idx)
            const brokenPrev = brokenPrevInput || brokenPrevOutput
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
                    aria-label={`选择步骤 ${idx + 1}：${def.name}`}
                    aria-pressed={isNodeSel}
                    onClick={() => onSelect({ kind: 'node', nodeId: node.id })}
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
                        onClick={() => onMoveNode(idx, -1)}
                        className="grid h-6 w-6 place-items-center rounded text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-25"
                        title="上移"
                        aria-label={`上移步骤 ${def.name}`}
                      >
                        <IconArrowUp className="h-3.5 w-3.5" />
                      </button>
                      <button
                        type="button"
                        disabled={idx === wf.nodes.length - 1}
                        onClick={() => onMoveNode(idx, 1)}
                        className="grid h-6 w-6 place-items-center rounded text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-25"
                        title="下移"
                        aria-label={`下移步骤 ${def.name}`}
                      >
                        <IconArrowDown className="h-3.5 w-3.5" />
                      </button>
                      <KSwitch
                        aria-label={`启用或停用步骤 ${def.name}`}
                        checked={node.enabled}
                        onCheckedChange={v => onToggleNode(node.id, v)}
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
                        <span className={cn('truncate font-mono text-[11.5px]', brokenPrevInput ? 'warning-text font-medium' : 'text-foreground/85')}>
                          {brokenPrevInput ? '上一步未完成，请指定目录' : describeEndpoint(node.input)}
                        </span>
                        <IconArrowRight className="h-3 w-3 shrink-0 text-muted-foreground/80" />
                        <span className={cn('truncate font-mono text-[11.5px]', brokenPrevOutput ? 'warning-text font-medium' : 'text-foreground/85')}>
                          {brokenPrevOutput ? '上一步未完成，请指定输出目录' : describeEndpoint(node.output)}
                        </span>
                      </>
                    )}
                  </div>

                  {/* Inline Modifiers */}
                  {allowedMods.length > 0 && (
                    <div className="pointer-events-none relative z-10 mt-3 flex flex-wrap items-center gap-1.5 border-t border-border/60 pt-2.5">
                      {(node.modifiers || []).map(m => {
                        const mDef = defOf(m.type)
                        const isModSel = sel.kind === 'mod' && sel.modId === m.id
                        return (
                          <button
                            key={m.id}
                            type="button"
                            onClick={() => onSelect({ kind: 'mod', nodeId: node.id, modId: m.id })}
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
                        onClick={() => onAttachMod(node.id)}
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
                    onClick={() => onInsertAt(idx + 1)}
                    title="在此处插入步骤"
                    aria-label={`在步骤 ${idx + 1} 之后插入步骤`}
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
          <div className="mt-2 text-[11.5px] text-muted-foreground">流程结束 · 点击任意步骤或挂件在右侧调整参数</div>
        )}
      </div>
    </div>
  )
}
