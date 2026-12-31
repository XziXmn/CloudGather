import {
  ACTION_NODE_TYPES,
  MODIFIERS_BY_NODE,
  type ModuleDef,
  type TaskModuleType,
  type WorkflowNode,
} from '@/data/store'
import { KDialog } from '@/components/kit/KitPrimitives'
import { cn } from '@/lib/utils'
import { NodeIcon } from './workflowUtils'

export function WorkflowPickerDialogs({
  insertAt,
  attachModNodeId,
  wfNodes,
  defOf,
  onCloseInsert,
  onInsertNode,
  onCloseAttach,
  onAttachModifier,
}: {
  insertAt: number | null
  attachModNodeId: string | null
  wfNodes: WorkflowNode[]
  defOf: (type: TaskModuleType) => ModuleDef
  onCloseInsert: () => void
  onInsertNode: (type: TaskModuleType, at: number) => void
  onCloseAttach: () => void
  onAttachModifier: (nodeId: string, type: TaskModuleType) => void
}) {
  return (
    <>
      <KDialog
        open={insertAt !== null}
        onOpenChange={v => !v && onCloseInsert()}
        title="插入动作步骤"
        className="!w-[min(520px,calc(100vw-24px))]"
      >
        <div className="min-h-0 flex-1 overflow-y-auto p-5">
          <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
            {ACTION_NODE_TYPES.map(type => {
              const def = defOf(type)
              return (
                <button
                  key={type}
                  type="button"
                  onClick={() => insertAt !== null && onInsertNode(type, insertAt)}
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
        </div>
      </KDialog>

      <KDialog
        open={attachModNodeId !== null}
        onOpenChange={v => !v && onCloseAttach()}
        title="挂载规则与附属能力"
        className="!w-[min(520px,calc(100vw-24px))]"
      >
        <div className="min-h-0 flex-1 overflow-y-auto p-5">
          <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
            {(() => {
              const node = wfNodes.find(n => n.id === attachModNodeId)
              const list = node ? MODIFIERS_BY_NODE[node.type] || [] : []
              return list.map(type => {
                const def = defOf(type)
                const added = Boolean(node?.modifiers?.some(m => m.type === type))
                return (
                  <button
                    key={type}
                    type="button"
                    onClick={() => attachModNodeId && onAttachModifier(attachModNodeId, type)}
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
        </div>
      </KDialog>
    </>
  )
}
