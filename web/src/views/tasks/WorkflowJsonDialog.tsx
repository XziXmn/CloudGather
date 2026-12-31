import { toast } from 'sonner'
import { IconCopy } from '@/components/icons/AppIcons'
import {
  ACTION_NODE_TYPES,
  MODIFIERS_BY_NODE,
  normalizeWorkflowFromTask,
  type ScheduleMode,
  type TaskItem,
  type TaskModuleType,
  type WorkflowNode,
} from '@/data/store'
import { KButton, KDialog, KTextarea } from '@/components/kit/KitPrimitives'
import { copyText } from '@/lib/utils'
import {
  deriveScheduleText,
  isPlainObject,
  isValidCron5,
  normalizeStringList,
  parseStandardCron,
} from './workflowUtils'

export function WorkflowJsonDialog({
  open,
  onOpenChange,
  jsonText,
  setJsonText,
  draft,
  normalizeHeadNode,
  onApply,
}: {
  open: boolean
  onOpenChange: (v: boolean) => void
  jsonText: string
  setJsonText: (v: string) => void
  draft: TaskItem
  normalizeHeadNode: (nodes: WorkflowNode[]) => { nodes: WorkflowNode[]; changed: boolean }
  onApply: (res: {
    nextWfNodes: WorkflowNode[] | null
    draftPatch: Partial<TaskItem>
    cronUi: { day?: string; time?: string; adv: boolean }
  }) => void
}) {
  return (
    <KDialog
      open={open}
      onOpenChange={onOpenChange}
      title="Workflow JSON v2（导出 / 导入）"
      className="!w-[min(600px,calc(100vw-24px))]"
      footer={
        <>
          <KButton variant="outline" size="sm" onClick={() => void copyText(jsonText, '已复制 Workflow JSON v2')}>
            <IconCopy className="h-3.5 w-3.5" /> 复制 JSON
          </KButton>
          <div className="flex items-center gap-2">
            <KButton variant="outline" size="sm" onClick={() => onOpenChange(false)}>关闭</KButton>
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
                    const seenModIds = new Set<string>()
                    for (let i = 0; i < rawWf.nodes.length; i++) {
                      const n = rawWf.nodes[i]
                      if (!n || typeof n !== 'object' || Array.isArray(n)) throw new Error(`步骤 #${i + 1} 必须是对象`)
                      if (!ACTION_NODE_TYPES.includes(n.type)) throw new Error(`步骤 #${i + 1} 类型非法：${String(n.type)}`)
                      if (typeof n.id === 'string' && n.id.trim()) {
                        if (seenNodeIds.has(n.id)) throw new Error(`步骤 #${i + 1} 存在重复 id：${n.id}`)
                        seenNodeIds.add(n.id)
                      }
                      for (const key of ['input', 'output'] as const) {
                        if (n[key] !== undefined && n[key] !== null) {
                          if (typeof n[key] !== 'object' || Array.isArray(n[key])) {
                            throw new Error(`步骤 #${i + 1} 的 ${key} 必须是对象`)
                          }
                          const m = n[key].mode
                          if (m === undefined) {
                            if (n[key].storageId || n[key].path) {
                              n[key].mode = 'explicit'
                            } else {
                              throw new Error(`步骤 #${i + 1} 的 ${key} 缺少 mode 或路径`)
                            }
                          } else if (m !== 'explicit' && m !== 'prev') {
                            throw new Error(`步骤 #${i + 1} 的 ${key}.mode 非法：${String(m)}`)
                          }
                          if (key === 'output' && (n.type === 'file_sync' || n.type === 'strm_gen') && n[key].mode === 'prev') {
                            throw new Error(`步骤 #${i + 1}（${n.type}）的 output.mode 不能为 prev`)
                          }
                        }
                      }
                      if (n.enabled !== false) {
                        if (['file_sync', 'strm_gen', 'metadata_scrape', 'metadata_complete', 'metadata_zh'].includes(n.type) && n.input == null) {
                          throw new Error(`步骤 #${i + 1}（${n.type}）缺少 input 目录配置`)
                        }
                        if (['file_sync', 'strm_gen', 'metadata_scrape'].includes(n.type) && n.output == null) {
                          throw new Error(`步骤 #${i + 1}（${n.type}）缺少 output 目录配置`)
                        }
                      }
                      if (n.config !== undefined && !isPlainObject(n.config)) {
                        throw new Error(`步骤 #${i + 1}（${n.type}）的 config 必须是对象`)
                      }
                      if (n.modifiers !== undefined) {
                        if (!Array.isArray(n.modifiers)) throw new Error(`步骤 #${i + 1} 的 modifiers 必须是数组`)
                        const allowed = MODIFIERS_BY_NODE[n.type as TaskModuleType] || []
                        const seenModTypes = new Set<string>()
                        for (const mod of n.modifiers) {
                          if (!mod || typeof mod !== 'object' || !allowed.includes(mod.type)) {
                            throw new Error(`步骤 #${i + 1}（${n.type}）不支持挂件：${String(mod?.type)}`)
                          }
                          if (mod.config !== undefined && !isPlainObject(mod.config)) {
                            throw new Error(`步骤 #${i + 1}（${n.type}）的挂件 ${mod.type} config 必须是对象`)
                          }
                          if (typeof mod.id === 'string' && mod.id.trim()) {
                            if (seenModIds.has(mod.id)) {
                              throw new Error(`步骤 #${i + 1}（${n.type}）存在重复挂件 id：${mod.id}`)
                            }
                            seenModIds.add(mod.id)
                          }
                          if (seenModTypes.has(mod.type)) {
                            throw new Error(`步骤 #${i + 1}（${n.type}）存在重复挂件类型：${String(mod.type)}`)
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
                    : (typeof obj.cronExpr === 'string' && obj.cronExpr.trim() !== ''
                        ? obj.cronExpr
                        : (nextMode === 'cron'
                            ? draft.cronExpr
                            : (draft.scheduleMode === 'interval' && draft.cronExpr.trim() !== '' ? draft.cronExpr : '*/30 * * * *')))
                  if (nextMode === 'cron' && nextCron.trim() !== '' && !isValidCron5(nextCron)) {
                    throw new Error('Cron 表达式格式有误（需为合法的 5 段表达式）')
                  }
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
                  let nextPluginOverrides: Record<string, Record<string, unknown>> | undefined
                  if (Object.prototype.hasOwnProperty.call(obj, 'pluginOverrides')) {
                    if (!isPlainObject(obj.pluginOverrides)) {
                      throw new Error('pluginOverrides 必须为键值对对象')
                    }
                    const validated: Record<string, Record<string, unknown>> = {}
                    for (const [k, v] of Object.entries(obj.pluginOverrides)) {
                      if (k === '__proto__' || k === 'constructor' || k === 'prototype') {
                        throw new Error(`pluginOverrides 包含非法键名：${k}`)
                      }
                      if (!isPlainObject(v)) {
                        throw new Error(`pluginOverrides.${k} 必须为对象`)
                      }
                      validated[k] = v
                    }
                    nextPluginOverrides = validated
                  }
                  const draftPatch: Partial<TaskItem> = {
                    ...(typeof obj.name === 'string' ? { name: obj.name } : {}),
                    ...(typeof obj.enabled === 'boolean' ? { enabled: obj.enabled } : {}),
                    scheduleMode: nextMode,
                    scheduleText: nextSchedText,
                    cronExpr: nextCron,
                    ...(typeof obj.mountCheck === 'boolean' ? { mountCheck: obj.mountCheck } : {}),
                    ...(typeof obj.mountFile === 'string' ? { mountFile: obj.mountFile } : {}),
                    ...(safeFilter ? { filter: { ...draft.filter, ...safeFilter } } : {}),
                    ...(safeSafety ? { safety: { ...draft.safety, ...safeSafety } } : {}),
                    ...(nextPluginOverrides !== undefined ? { pluginOverrides: nextPluginOverrides } : {}),
                  }
                  let cronUi: { day?: string; time?: string; adv: boolean } = { adv: false }
                  if (nextMode === 'cron' && nextCron) {
                    const parsed = parseStandardCron(nextCron)
                    cronUi = parsed.ok ? { day: parsed.day, time: parsed.time, adv: false } : { adv: true }
                  }
                  onApply({ nextWfNodes, draftPatch, cronUi })
                  onOpenChange(false)
                  toast.success('已应用 Workflow JSON v2 到当前画布')
                } catch (e: unknown) {
                  toast.error(`导入失败：${e instanceof Error ? e.message : String(e)}`)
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
          可复制当前工作流配置进行备份或粘贴导入。
        </p>
        <KTextarea
          value={jsonText}
          onChange={e => setJsonText(e.target.value)}
          className="min-h-[300px] font-mono text-[12px] leading-relaxed"
          spellCheck={false}
        />
      </div>
    </KDialog>
  )
}
