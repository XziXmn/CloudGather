import { useRef } from 'react'
import type { StorageConn } from '@/data/store'
import { KButton, KPathInput, KSelect } from '@/components/kit/KitPrimitives'

export interface PathMappingRow {
  serverPrefix: string
  storageId: string
  storagePrefix: string
}

export function PathMappingsEditor({
  mappings,
  storages,
  serverPlaceholder,
  storagePlaceholder,
  emptyText = '留空时将直接按原路径匹配任务',
  disabled = false,
  onChange,
  onBlur,
  onCommit,
}: {
  mappings: PathMappingRow[]
  storages: StorageConn[]
  serverPlaceholder: string
  storagePlaceholder: string
  emptyText?: string
  disabled?: boolean
  onChange: (next: PathMappingRow[]) => void
  onBlur: () => void
  onCommit: (next: PathMappingRow[]) => void
}) {
  const rowKeysRef = useRef<WeakMap<object, number>>(new WeakMap())
  const nextKeyRef = useRef(1)
  const getRowKey = (row: PathMappingRow) => {
    let k = rowKeysRef.current.get(row)
    if (k === undefined) {
      k = nextKeyRef.current++
      rowKeysRef.current.set(row, k)
    }
    return k
  }

  const updateRow = (idx: number, patch: Partial<PathMappingRow>, commit = false) => {
    const next = mappings.map((x, i) => {
      if (i !== idx) return x
      const updated = { ...x, ...patch }
      rowKeysRef.current.set(updated, getRowKey(x))
      return updated
    })
    if (commit) onCommit(next)
    else onChange(next)
  }

  if (mappings.length === 0) {
    return (
      <div className="rounded-xl bg-subtle/60 px-4 py-4 text-center text-[12.5px] text-muted-foreground">
        {emptyText}
      </div>
    )
  }

  return (
    <div className="space-y-2">
      {mappings.map((m, idx) => (
        <div key={getRowKey(m)} className="grid grid-cols-1 gap-2 sm:grid-cols-[1fr_136px_1fr_auto]">
          <KPathInput
            className="rounded-[10px] font-mono text-[12px]"
            aria-label="服务器路径前缀"
            disabled={disabled}
            placeholder={serverPlaceholder}
            value={m.serverPrefix}
            onChange={v => updateRow(idx, { serverPrefix: v }, false)}
            onBlur={onBlur}
            onCommit={v => updateRow(idx, { serverPrefix: v }, true)}
            scene="mapping_server"
            allowCreateDir={false}
          />
          <KSelect
            aria-label="目标存储"
            disabled={disabled}
            value={m.storageId || '__any__'}
            onValueChange={v => updateRow(idx, { storageId: v === '__any__' ? '' : v }, Boolean(String(m.serverPrefix || '').trim()))}
            options={[{ value: '__any__', label: '不限存储' }, ...storages.map(s => ({ value: s.id, label: s.name }))]}
          />
          <KPathInput
            className="rounded-[10px] font-mono text-[12px]"
            aria-label="存储目标路径"
            disabled={disabled}
            placeholder={storagePlaceholder}
            value={m.storagePrefix}
            onChange={v => updateRow(idx, { storagePrefix: v }, false)}
            onBlur={onBlur}
            onCommit={v => updateRow(idx, { storagePrefix: v }, true)}
            storageId={m.storageId && m.storageId !== '__any__' ? m.storageId : undefined}
            scene="mapping_storage"
            allowCreateDir={false}
          />
          <KButton
            variant="ghost"
            className="h-9 rounded-[10px]"
            disabled={disabled}
            onClick={() => onCommit(mappings.filter((_, i) => i !== idx))}
          >
            删除
          </KButton>
        </div>
      ))}
    </div>
  )
}
