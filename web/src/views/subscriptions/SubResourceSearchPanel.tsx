import React from 'react'
import {
  IconBolt,
  IconCheck,
  IconCloudDownload,
  IconCopy,
  IconRefresh,
  IconShare,
} from '@/components/icons/AppIcons'
import {
  KButton,
  KPathInput,
  KProgress,
  KSelect,
} from '@/components/kit/KitPrimitives'
import type { SubscriptionCandidateItem } from '@/lib/api'
import type { StorageConn } from '@/data/store'
import { cn, copyText } from '@/lib/utils'
import { KIND_LABEL, ORIGIN_LABEL, QUALITY_RANK_LABEL, getCandidateSharer, parseLockedPointsMeta } from './constants'

export type ResourceKindFilter = 'all' | 'share_123' | 'share_guangya' | 'rapid' | 'magnet'
export type ResourceQualityFilter = 'all' | '0' | '1' | '2'
export type ResourceSort = 'default' | 'quality' | 'seeds'
export type ResourceView = 'card' | 'row'

export interface ProviderProgressItem {
  id: string
  name: string
  status: 'pending' | 'done' | 'error'
  count: number
  elapsedMs: number
  error?: string
}

export interface CandidateStorageInfo {
  storage: StorageConn | null
  mismatch: boolean
  autoSwitched: boolean
  requiredLabel?: string
}

export function SubResourceSearchPanel({
  cloudStorages,
  hasCloudStorage,
  targetStorageId,
  setTargetStorageId,
  targetDstPath,
  onTargetDstPathChange,
  activeKw,
  resSearching,
  resSearched,
  resDoneCount,
  resTotalProviders,
  resPct,
  resElapsedMs,
  resProviders,
  resCandidates,
  filteredCandidates,
  resError,
  kindFilter,
  setKindFilter,
  kindCounts,
  qualityFilter,
  setQualityFilter,
  originFilter,
  setOriginFilter,
  originOptions,
  sharerFilter,
  onToggleSharerFilter,
  sortOrder,
  setSortOrder,
  zhOnlyFilter,
  setZhOnlyFilter,
  hasActiveResFilter,
  onResetFilters,
  viewMode,
  actingResKey,
  doneResKeys,
  candidateKey,
  normalizeDstPath,
  resolveCandidateStorage,
  onRunResourceSearch,
  onResourceAction,
  onUnlockResource,
}: {
  cloudStorages: StorageConn[]
  hasCloudStorage: boolean
  targetStorageId: string
  setTargetStorageId: (id: string) => void
  targetDstPath: string
  onTargetDstPathChange: (v: string) => void
  activeKw: string
  resSearching: boolean
  resSearched: boolean
  resDoneCount: number
  resTotalProviders: number
  resPct: number
  resElapsedMs: number
  resProviders: ProviderProgressItem[]
  resCandidates: SubscriptionCandidateItem[]
  filteredCandidates: SubscriptionCandidateItem[]
  resError: string
  kindFilter: ResourceKindFilter
  setKindFilter: (v: ResourceKindFilter) => void
  kindCounts: Record<ResourceKindFilter, number>
  qualityFilter: ResourceQualityFilter
  setQualityFilter: (v: ResourceQualityFilter) => void
  originFilter: string
  setOriginFilter: (v: string) => void
  originOptions: Array<{ value: string; label: string }>
  sharerFilter: string
  onToggleSharerFilter: (name: string) => void
  sortOrder: ResourceSort
  setSortOrder: (v: ResourceSort) => void
  zhOnlyFilter: boolean
  setZhOnlyFilter: React.Dispatch<React.SetStateAction<boolean>>
  hasActiveResFilter: boolean
  onResetFilters: () => void
  viewMode: ResourceView
  actingResKey: string | null
  doneResKeys: Set<string>
  candidateKey: (c: SubscriptionCandidateItem) => string
  normalizeDstPath: (p: string) => string
  resolveCandidateStorage: (c: SubscriptionCandidateItem) => CandidateStorageInfo
  onRunResourceSearch: (kw: string) => void
  onResourceAction: (c: SubscriptionCandidateItem, key: string) => void
  onUnlockResource?: (c: SubscriptionCandidateItem, key: string) => void
}) {
  return (
    <>
      <div className="soft-card grid grid-cols-1 gap-2.5 p-3 sm:grid-cols-[220px_minmax(0,1fr)]">
        <KSelect
          aria-label="转存目标网盘"
          className="h-9 rounded-lg"
          value={cloudStorages.some(s => s.id === targetStorageId) ? targetStorageId : '__none__'}
          onValueChange={v => setTargetStorageId(v === '__none__' ? '' : v)}
          options={
            hasCloudStorage
              ? cloudStorages.map(s => ({ value: s.id, label: s.name }))
              : [{ value: '__none__', label: '暂无可用网盘' }]
          }
        />
        <KPathInput
          aria-label="资源保存目录"
          className="h-9 rounded-lg font-mono text-[12.5px]"
          value={targetDstPath}
          onChange={onTargetDstPathChange}
          storageId={cloudStorages.some(s => s.id === targetStorageId) ? targetStorageId : ''}
          scene="subscription"
          placeholder="/电影/"
        />
      </div>

      {(resSearching || resSearched) && (
        <div className="soft-card space-y-3 p-4">
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div className="flex min-w-0 items-center gap-3">
              <div
                className={cn(
                  'flex h-10 w-10 shrink-0 items-center justify-center rounded-full',
                  resSearching ? 'bg-primary-soft' : resCandidates.length > 0 ? 'bg-[hsl(var(--success-soft))]' : 'bg-subtle',
                )}
              >
                {resSearching ? (
                  <IconRefresh className="h-5 w-5 animate-spin primary-text" />
                ) : (
                  <IconCheck className={cn('h-5 w-5', resCandidates.length > 0 ? 'success-text' : 'text-muted-foreground')} />
                )}
              </div>
              <div className="min-w-0 space-y-1">
                <div className="text-[14px] font-medium text-foreground num">
                  {resSearching
                    ? `正在搜索资源站点 ${resDoneCount} / ${resTotalProviders || '…'} · 已命中 ${resCandidates.length} 条`
                    : `已完成 ${resDoneCount}/${resTotalProviders} 个站点 · 命中 ${resCandidates.length} 条`}
                </div>
                <div className="flex flex-wrap items-center gap-1.5">
                  {activeKw && (
                    <span className="rounded-md bg-subtle px-2 py-0.5 text-[11.5px] text-muted-foreground">
                      关键词：{activeKw}
                    </span>
                  )}
                  {resProviders.map(p => (
                    <span
                      key={p.id}
                      title={p.error || `${p.name} · ${p.elapsedMs}ms`}
                      className={cn(
                        'inline-flex items-center gap-1 rounded-md border px-2 py-0.5 text-[11px] num',
                        p.status === 'pending' && 'border-border bg-card text-muted-foreground',
                        p.status === 'done' && p.count > 0 && 'border-[hsl(var(--success)/0.35)] bg-[hsl(var(--success-soft))] success-text',
                        p.status === 'done' && p.count === 0 && 'border-border bg-subtle text-muted-foreground',
                        p.status === 'error' && 'border-[hsl(var(--warning)/0.35)] bg-[hsl(var(--warning-soft))] warning-text',
                      )}
                    >
                      {p.status === 'pending' && <IconRefresh className="h-3 w-3 animate-spin" />}
                      <span>{p.name}</span>
                      {p.status === 'done' && <span>{p.count}</span>}
                      {p.status === 'error' && <span>异常</span>}
                    </span>
                  ))}
                </div>
              </div>
            </div>
            <div className="shrink-0 text-right num">
              <div className={cn('text-[18px] font-semibold', resSearching ? 'primary-text' : resCandidates.length > 0 ? 'success-text' : 'text-muted-foreground')}>
                {resTotalProviders > 0 ? `${resPct}%` : resSearching ? '…' : '100%'}
              </div>
              <div className="text-[11.5px] text-muted-foreground">{(resElapsedMs / 1000).toFixed(resSearching ? 1 : 2)}s</div>
            </div>
          </div>
          <KProgress
            value={resTotalProviders > 0 ? resPct : 35}
            indeterminate={resSearching && resTotalProviders === 0}
            tone={!resSearching && resCandidates.length > 0 ? 'success' : 'primary'}
          />
        </div>
      )}

      {resError && (
        <div className="rounded-xl border border-[hsl(var(--destructive)/0.3)] bg-[hsl(var(--destructive-soft))] px-4 py-3 text-[13px] destructive-text">
          {resError}
        </div>
      )}

      {(resSearched || resCandidates.length > 0) && (
        <div className="soft-card flex flex-col gap-3 p-3 lg:flex-row lg:items-center lg:justify-between">
          <div className="flex flex-wrap items-center gap-1.5">
            {([
              ['all', '全部'],
              ['share_123', '123分享'],
              ['share_guangya', '光鸭分享'],
              ['rapid', '零流量秒传'],
              ['magnet', '磁力'],
            ] as const).map(([val, lbl]) => (
              <button
                key={val}
                type="button"
                aria-pressed={kindFilter === val}
                onClick={() => setKindFilter(val)}
                className={cn(
                  'pressable inline-flex items-center gap-1 rounded-lg border px-2.5 py-1 text-[12px] font-medium transition-colors num',
                  kindFilter === val
                    ? 'border-primary/60 bg-primary-soft primary-text'
                    : 'border-border bg-card text-muted-foreground hover:text-foreground',
                )}
              >
                <span>{lbl}</span>
                <span className="opacity-75">{kindCounts[val]}</span>
              </button>
            ))}
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <div className="w-28">
              <KSelect
                aria-label="清晰度筛选"
                className="h-8 rounded-lg text-[12px]"
                value={qualityFilter}
                onValueChange={v => setQualityFilter(v as ResourceQualityFilter)}
                options={[
                  { value: 'all', label: '全部清晰度' },
                  { value: '0', label: '仅 4K' },
                  { value: '1', label: '1080P' },
                  { value: '2', label: '720P' },
                ]}
              />
            </div>
            <div className="w-32">
              <KSelect
                aria-label="来源站点筛选"
                className="h-8 rounded-lg text-[12px]"
                value={originFilter}
                onValueChange={setOriginFilter}
                options={originOptions}
              />
            </div>
            <div className="w-28">
              <KSelect
                aria-label="结果排序"
                className="h-8 rounded-lg text-[12px]"
                value={sortOrder}
                onValueChange={v => setSortOrder(v as ResourceSort)}
                options={[
                  { value: 'default', label: '默认排序' },
                  { value: 'quality', label: '画质优先' },
                  { value: 'seeds', label: '做种最多' },
                ]}
              />
            </div>
            <button
              type="button"
              aria-pressed={zhOnlyFilter}
              onClick={() => setZhOnlyFilter(v => !v)}
              className={cn(
                'pressable h-8 rounded-lg border px-2.5 text-[12px] font-medium transition-colors',
                zhOnlyFilter
                  ? 'border-primary/60 bg-primary-soft primary-text'
                  : 'border-border bg-card text-muted-foreground hover:text-foreground',
              )}
            >
              仅中字
            </button>
            {sharerFilter && (
              <button
                type="button"
                title="点击取消按分享人筛选"
                onClick={() => onToggleSharerFilter(sharerFilter)}
                className="pressable inline-flex h-8 max-w-[180px] items-center gap-1 rounded-lg border border-primary/60 bg-primary-soft px-2.5 text-[12px] font-medium primary-text transition-colors"
              >
                <span className="truncate">分享人：{sharerFilter}</span>
                <span aria-hidden="true">×</span>
              </button>
            )}
            {hasActiveResFilter && (
              <button
                type="button"
                onClick={onResetFilters}
                className="text-[12px] primary-text hover:underline"
              >
                清除筛选
              </button>
            )}
            <span className="text-[11.5px] text-muted-foreground num">
              显示 {filteredCandidates.length} / {resCandidates.length}
            </span>
          </div>
        </div>
      )}

      {resSearching && resCandidates.length === 0 && (
        <div className={cn(viewMode === 'card' ? 'grid grid-cols-1 gap-3 md:grid-cols-2' : 'space-y-2')}>
          {Array.from({ length: 6 }).map((_, i) => (
            <div key={i} className="soft-card space-y-2.5 p-4">
              <div className="h-4 w-4/5 animate-pulse rounded bg-muted/70" />
              <div className="flex gap-2">
                <div className="h-3.5 w-16 animate-pulse rounded bg-muted/50" />
                <div className="h-3.5 w-12 animate-pulse rounded bg-muted/50" />
              </div>
            </div>
          ))}
        </div>
      )}

      {!resSearching && !resSearched && resCandidates.length === 0 && (
        <div className="soft-card flex flex-col items-center justify-center gap-2 px-6 py-20 text-center">
          <IconShare className="h-9 w-9 text-muted-foreground/45" />
          <div className="text-[15px] font-medium text-foreground">输入片名或关键词直接搜索资源</div>
          <p className="text-[13px] text-muted-foreground">按站点流式实时返回结果，支持多维筛选、一键转存、秒传或投递云盘离线</p>
        </div>
      )}

      {!resSearching && resSearched && filteredCandidates.length === 0 && !resError && (
        <div className="soft-card flex flex-col items-center justify-center gap-3 px-6 py-16 text-center">
          <div className="text-[15px] font-medium text-foreground">
            {resCandidates.length > 0 ? '当前筛选条件下暂无资源' : '未搜到匹配资源'}
          </div>
          {hasActiveResFilter ? (
            <KButton variant="outline" size="sm" onClick={onResetFilters}>
              清除筛选条件
            </KButton>
          ) : (
            activeKw && (
              <KButton variant="outline" size="sm" onClick={() => onRunResourceSearch(activeKw)}>
                <IconRefresh className="h-3.5 w-3.5" /> 重新搜索
              </KButton>
            )
          )}
        </div>
      )}

      {filteredCandidates.length > 0 && (
        <div className={cn(viewMode === 'card' ? 'grid grid-cols-1 gap-3 md:grid-cols-2' : 'space-y-2')}>
          {filteredCandidates.map(c => {
            const key = candidateKey(c)
            const isShare = c.kind === 'share_123' || c.kind === 'share_guangya'
            const isRapid = c.kind === 'rapid'
            const isMagnet = c.kind === 'magnet'
            const lockMeta = parseLockedPointsMeta(c)
            const sharer = getCandidateSharer(c)
            const isSharerSelected = Boolean(sharer) && sharerFilter === sharer
            const isActing = actingResKey === key
            const targetInfo = resolveCandidateStorage(c)
            const matchedStorageId = targetInfo.storage?.id || ''
            const isDone = !lockMeta.locked && doneResKeys.has(`${matchedStorageId}:${normalizeDstPath(targetDstPath)}:${key}`)
            const actionTitle = targetInfo.mismatch && targetInfo.requiredLabel
              ? `需先添加${targetInfo.requiredLabel}`
              : targetInfo.autoSwitched && targetInfo.storage
                ? `将自动路由至「${targetInfo.storage.name}」`
                : targetInfo.storage
                  ? `目标网盘：${targetInfo.storage.name}`
                  : undefined
            return (
              <div
                key={key}
                className={cn(
                  'soft-card flex gap-3 p-3.5 transition-colors hover:border-primary/40',
                  viewMode === 'card' ? 'flex-col justify-between' : 'flex-col sm:flex-row sm:items-center sm:justify-between',
                )}
              >
                <div className="min-w-0 flex-1 space-y-1.5">
                  <div className="flex flex-wrap items-center gap-1.5">
                    <span className="min-w-0 max-w-full break-words [overflow-wrap:anywhere] text-[13.5px] font-medium leading-snug text-foreground">{c.title}</span>
                    {isRapid && (
                      <span className="rounded bg-[hsl(var(--success-soft))] px-1.5 py-0.5 text-[10.5px] font-medium success-text">
                        零流量秒传
                      </span>
                    )}
                    {lockMeta.locked && (
                      <span className="rounded bg-[hsl(var(--warning-soft))] px-1.5 py-0.5 text-[10.5px] font-medium warning-text num">
                        {lockMeta.points > 0 ? `需 ${lockMeta.points} 积分` : '需积分解锁'}
                      </span>
                    )}
                  </div>
                  <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1 text-[11.5px] text-muted-foreground num">
                    <span className="rounded bg-subtle px-1.5 py-0.5 text-foreground/80">{ORIGIN_LABEL[c.origin] || c.origin}</span>
                    {sharer && (
                      <button
                        type="button"
                        title={isSharerSelected ? '点击取消筛选该分享人' : `点击筛选分享人：${sharer}`}
                        aria-pressed={isSharerSelected}
                        onClick={() => onToggleSharerFilter(sharer)}
                        className={cn(
                          'max-w-[140px] truncate rounded px-1.5 py-0.5 transition-colors',
                          isSharerSelected
                            ? 'bg-primary-soft font-medium primary-text'
                            : 'bg-subtle text-foreground/80 hover:bg-primary-soft hover:text-primary',
                        )}
                      >
                        分享人 {sharer}
                      </button>
                    )}
                    <span>{KIND_LABEL[c.kind] || c.kind}</span>
                    <span>{QUALITY_RANK_LABEL[c.qualityRank] || '其他'}</span>
                    {(c.hasZhSub || c.hasChineseSub) && <span className="font-medium success-text">中字</span>}
                    {c.passCode && <span>提取码 {c.passCode}</span>}
                    {isMagnet && (
                      c.seeds > 0 ? (
                        <span className={c.seeds >= 20 ? 'font-medium success-text' : 'text-foreground/80'}>
                          做种 {c.seeds}{c.activityLabel ? ` · ${c.activityLabel}` : ''}
                        </span>
                      ) : c.seeds === 0 ? (
                        <span className="destructive-text opacity-90">无做种</span>
                      ) : (
                        <span className="text-muted-foreground/85">{c.activityLabel || '活跃度未知'}</span>
                      )
                    )}
                  </div>
                </div>
                <div className={cn('flex shrink-0 flex-wrap items-center gap-1.5', viewMode === 'card' && 'justify-end pt-1')}>
                  {lockMeta.locked ? (
                    <KButton
                      variant="ghost"
                      size="sm"
                      disabled={Boolean(actingResKey)}
                      className="h-8 rounded-lg px-2.5 text-[12px]"
                      onClick={() => onUnlockResource?.(c, key)}
                    >
                      解锁
                    </KButton>
                  ) : (
                    <KButton
                      variant="ghost"
                      size="sm"
                      className="h-8 rounded-lg px-2.5 text-[12px]"
                      onClick={() => void copyText(c.url, '已复制资源链接')}
                    >
                      <IconCopy className="h-3.5 w-3.5" /> 复制
                    </KButton>
                  )}
                  {(isShare || isRapid || isMagnet) && (
                    <KButton
                      variant={isDone ? 'outline' : 'primary'}
                      size="sm"
                      title={actionTitle}
                      disabled={!matchedStorageId || Boolean(actingResKey) || isDone}
                      className="h-8 max-w-full rounded-lg px-3 text-[12px]"
                      onClick={() => onResourceAction(c, key)}
                    >
                      {isActing ? (
                        <IconRefresh className="h-3.5 w-3.5 animate-spin" />
                      ) : isDone ? (
                        <IconCheck className="h-3.5 w-3.5" />
                      ) : isRapid ? (
                        <IconBolt className="h-3.5 w-3.5" />
                      ) : isMagnet ? (
                        <IconCloudDownload className="h-3.5 w-3.5" />
                      ) : (
                        <IconShare className="h-3.5 w-3.5" />
                      )}
                      <span className="max-w-[160px] truncate">
                        {isDone
                          ? isRapid
                            ? '已秒传'
                            : isMagnet
                              ? '已投递'
                              : '已转存'
                          : isActing
                            ? '处理中'
                            : targetInfo.mismatch && targetInfo.requiredLabel
                              ? `需添加${targetInfo.requiredLabel}`
                              : lockMeta.locked
                                ? (isMagnet ? '解锁并离线' : '解锁并转存')
                                : isRapid
                                  ? '一键秒传'
                                  : isMagnet
                                    ? '投递离线'
                                    : targetInfo.autoSwitched && targetInfo.storage
                                      ? `转存至 ${targetInfo.storage.name}`
                                      : '一键转存'}
                      </span>
                    </KButton>
                  )}
                </div>
              </div>
            )
          })}
        </div>
      )}
    </>
  )
}
