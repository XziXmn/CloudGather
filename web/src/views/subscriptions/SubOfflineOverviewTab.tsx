import { IconRefresh } from '@/components/icons/AppIcons'
import type { SubscriptionOfflineJobItem } from '@/lib/api'
import { KButton, KProgress, StatusText } from '@/components/kit/KitPrimitives'
import { cn } from '@/lib/utils'
import { PROVIDER_LABEL } from './constants'

export function SubOfflineOverviewTab({
  jobs,
  loading,
  subTitleMap,
  retryingJobId,
  onRefresh,
  onRetry,
}: {
  jobs: SubscriptionOfflineJobItem[]
  loading: boolean
  subTitleMap: Map<string, string>
  retryingJobId: string | null
  onRefresh: () => void
  onRetry: (id: string) => void
}) {
  return (
    <div className="space-y-3">
      <div className="flex justify-end">
        <KButton variant="ghost" size="icon" disabled={loading} title="刷新列表" aria-label="刷新列表" onClick={onRefresh}>
          <IconRefresh className={cn('h-4 w-4', loading && 'animate-spin')} />
        </KButton>
      </div>
      <div className="soft-card max-h-[calc(100vh-260px)] divide-y divide-border/75 overflow-y-auto">
        {jobs.length === 0 ? (
          <div className="px-5 py-12 text-center text-[13px] text-muted-foreground">暂无离线任务</div>
        ) : (
          jobs.map(j => (
            <div key={j.id} className="space-y-2 px-5 py-4">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="min-w-0 flex-1">
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="text-[14px] font-medium text-foreground">
                      {subTitleMap.get(j.subscriptionId) || '已归档/已删除订阅'}
                    </span>
                    <span className="rounded bg-subtle px-1.5 py-0.5 text-[11px] text-muted-foreground">{PROVIDER_LABEL[j.provider] || j.provider}</span>
                    {j.status === 'completed' || j.status === 'archived' ? (
                      <StatusText tone="success">{j.status === 'archived' ? '已归档' : '已完成'}</StatusText>
                    ) : j.status === 'failed' ? (
                      <StatusText tone="danger">失败</StatusText>
                    ) : (
                      <StatusText tone="primary" pulse>下载中 {j.progress}%</StatusText>
                    )}
                  </div>
                  <div className="mt-0.5 truncate font-mono text-[11.5px] text-muted-foreground">{j.targetDir} · 集数 {(j.episodes || []).join(', ') || '合集'}</div>
                </div>
                {j.status === 'failed' && (
                  <KButton variant="outline" size="sm" disabled={Boolean(retryingJobId)} onClick={() => onRetry(j.id)}>
                    {retryingJobId === j.id ? '重试中...' : '重试'}
                  </KButton>
                )}
              </div>
              <KProgress value={j.progress} tone={j.status === 'failed' ? 'danger' : j.status === 'completed' || j.status === 'archived' ? 'success' : 'primary'} />
              {j.lastError && <div className="text-[12px] destructive-text">{j.lastError}</div>}
            </div>
          ))
        )}
      </div>
    </div>
  )
}
