import { IconPause, IconPlay, IconRadar, IconSearch, IconTrash } from '@/components/icons/AppIcons'
import type { DefaultSubscribeConfig } from '@/lib/api'
import { KButton, KCheckbox, KInput, KSelect } from '@/components/kit/KitPrimitives'
import { getMediaTypeOptions } from './constants'

export function SubListToolbar({
  typeFilter,
  setTypeFilter,
  statusFilter,
  setStatusFilter,
  sortBy,
  setSortBy,
  keyword,
  setKeyword,
  defaultConfigs,
}: {
  typeFilter: string
  setTypeFilter: (v: string) => void
  statusFilter: 'all' | 'airing' | 'paused' | 'completed'
  setStatusFilter: (v: 'all' | 'airing' | 'paused' | 'completed') => void
  sortBy: 'updated' | 'title' | 'lack' | 'created'
  setSortBy: (v: 'updated' | 'title' | 'lack' | 'created') => void
  keyword: string
  setKeyword: (v: string) => void
  defaultConfigs: Record<string, DefaultSubscribeConfig>
}) {
  return (
    <div className="grid w-full grid-cols-3 gap-2 pb-1 sm:flex sm:w-auto sm:flex-wrap sm:items-center">
      <div className="sm:w-28">
        <KSelect
          aria-label="按类型筛选"
          value={typeFilter}
          onValueChange={setTypeFilter}
          options={getMediaTypeOptions(defaultConfigs, { value: 'all', label: '全部类型' })}
        />
      </div>
      <div className="sm:w-28">
        <KSelect
          aria-label="按状态筛选"
          value={statusFilter}
          onValueChange={v => setStatusFilter(v as 'all' | 'airing' | 'paused' | 'completed')}
          options={[
            { value: 'all', label: '全部状态' },
            { value: 'airing', label: '追更中' },
            { value: 'paused', label: '已暂停' },
            { value: 'completed', label: '已完结' },
          ]}
        />
      </div>
      <div className="sm:w-28">
        <KSelect
          aria-label="排序方式"
          value={sortBy}
          onValueChange={v => setSortBy(v as 'updated' | 'title' | 'lack' | 'created')}
          options={[
            { value: 'updated', label: '最近更新' },
            { value: 'lack', label: '缺失集数' },
            { value: 'title', label: '按名称' },
            { value: 'created', label: '添加时间' },
          ]}
        />
      </div>
      <div className="relative col-span-3 sm:w-44">
        <IconSearch className="pointer-events-none absolute left-3 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" />
        <KInput aria-label="筛选已订阅" className="pl-8" placeholder="筛选已订阅..." value={keyword} onChange={e => setKeyword(e.target.value)} />
      </div>
    </div>
  )
}

export function SubBatchBar({
  selectedCount,
  totalCount,
  allSelected,
  busy,
  onToggleAll,
  onBatchAction,
}: {
  selectedCount: number
  totalCount: number
  allSelected: boolean
  busy: boolean
  onToggleAll: (checked: boolean) => void
  onBatchAction: (action: 'check' | 'resume' | 'pause' | 'delete') => void
}) {
  return (
    <div className="soft-card flex flex-wrap items-center justify-between gap-2 border-primary/40 bg-primary-soft/35 px-4 py-2.5">
      <div className="flex items-center gap-3 text-[13px]">
        <label className="flex cursor-pointer items-center gap-2 font-medium text-foreground">
          <KCheckbox checked={allSelected} onCheckedChange={onToggleAll} />
          <span className="num">已选 {selectedCount} / {totalCount}</span>
        </label>
      </div>
      <div className="flex flex-wrap items-center gap-1.5">
        <KButton variant="outline" size="sm" disabled={busy || selectedCount === 0} onClick={() => onBatchAction('check')}>
          <IconRadar className="h-3.5 w-3.5" /> 批量检查
        </KButton>
        <KButton variant="outline" size="sm" disabled={busy || selectedCount === 0} onClick={() => onBatchAction('resume')}>
          <IconPlay className="h-3.5 w-3.5" /> 批量恢复
        </KButton>
        <KButton variant="outline" size="sm" disabled={busy || selectedCount === 0} onClick={() => onBatchAction('pause')}>
          <IconPause className="h-3.5 w-3.5" /> 批量暂停
        </KButton>
        <KButton variant="dangerSoft" size="sm" disabled={busy || selectedCount === 0} onClick={() => onBatchAction('delete')}>
          <IconTrash className="h-3.5 w-3.5" /> 批量删除
        </KButton>
      </div>
    </div>
  )
}
