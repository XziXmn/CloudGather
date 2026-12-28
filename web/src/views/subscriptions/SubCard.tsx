import React, { useEffect, useState } from 'react'
import {
  IconArchive,
  IconBolt,
  IconEdit,
  IconVideoFile,
  IconPause,
  IconPlay,
  IconRadar,
  IconTrash,
  IconUndo,
} from '@/components/icons/AppIcons'
import { KButton, KCheckbox, KProgress, StatusText } from '@/components/kit/KitPrimitives'
import type { SubscriptionItem } from '@/lib/api'
import { cn } from '@/lib/utils'
import { MEDIA_TYPE_LABEL, ROUTING_LABEL, computeSubProgress, fmtShortTime, posterProxyUrl } from './constants'

function renderWindowStatus(s: SubscriptionItem) {
  if (s.status === 'paused') return <StatusText tone="muted">已暂停</StatusText>
  if (s.status === 'completed' || s.windowState === 'COMPLETED') return <StatusText tone="success">已完结</StatusText>
  if (s.windowState === 'MISSING_ALERT') return <StatusText tone="danger" pulse>缺集告警</StatusText>
  if (s.windowState === 'WINDOW_ACTIVE') return <StatusText tone="primary" pulse>追更窗口中</StatusText>
  if (s.windowState === 'CAUGHT_UP') return <StatusText tone="success">已追平</StatusText>
  return <StatusText tone="muted">等待开播</StatusText>
}

export function SubCard({
  item,
  storageName,
  backendOnline,
  batchMode,
  selected,
  checking,
  pausing = false,
  onToggleSelect,
  onOpenDetail,
  onCheckNow,
  onTogglePause,
  onEdit,
  onReset,
  onArchive,
  onDelete,
}: {
  item: SubscriptionItem
  storageName: (id: string) => string
  backendOnline: boolean
  batchMode: boolean
  selected: boolean
  checking: boolean
  pausing?: boolean
  onToggleSelect: () => void
  onOpenDetail: () => void
  onCheckNow: () => void
  onTogglePause: () => void
  onEdit: () => void
  onReset: () => void
  onArchive: () => void
  onDelete: () => void
}) {
  const [imgErr, setImgErr] = useState(false)
  useEffect(() => {
    setImgErr(false)
  }, [item.posterUrl])
  const posterSrc = imgErr ? '' : posterProxyUrl(item.posterUrl, backendOnline)
  const prog = computeSubProgress(item)
  const upgPct = Math.max(0, Math.min(100, item.currentPriority || 0))

  const handleCardActivate = () => {
    if (batchMode) {
      onToggleSelect()
    } else {
      onOpenDetail()
    }
  }

  return (
    <article
      className={cn(
        'soft-card group relative flex flex-col overflow-hidden transition-all',
        selected && 'border-primary ring-2 ring-ring/35',
        !selected && 'hover:border-primary/40',
      )}
    >
      {/* Batch checkbox as sibling (avoids nested interactive element inside role="button") */}
      {batchMode && (
        <div className="absolute left-5 top-5 z-10 rounded bg-card/90 p-0.5 shadow-sm">
          <KCheckbox checked={selected} onCheckedChange={() => onToggleSelect()} aria-label={`选择 ${item.title}`} />
        </div>
      )}

      {/* Top clickable body: poster + metadata */}
      <div
        role="button"
        tabIndex={0}
        onClick={handleCardActivate}
        onKeyDown={e => {
          if (e.target !== e.currentTarget) return
          if (e.key === 'Enter' || e.key === ' ') {
            e.preventDefault()
            handleCardActivate()
          }
        }}
        className="flex flex-1 cursor-pointer gap-3.5 p-3.5 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring/45"
      >
        {/* 2:3 Poster */}
        <div className="relative h-[126px] w-[86px] shrink-0 overflow-hidden rounded-lg border border-border/70 bg-subtle">
          {posterSrc ? (
            <img
              src={posterSrc}
              alt={item.title}
              loading="lazy"
              onError={() => setImgErr(true)}
              className="h-full w-full object-cover transition-transform duration-300 group-hover:scale-[1.03]"
            />
          ) : (
            <div className="flex h-full w-full flex-col items-center justify-center gap-1 text-muted-foreground/60">
              <IconVideoFile className="h-7 w-7" />
              <span className="text-[10.5px] font-medium">{MEDIA_TYPE_LABEL[item.mediaType] || item.mediaType}</span>
            </div>
          )}
          {!batchMode && item.voteAverage && item.voteAverage > 0 ? (
            <span className="absolute right-1 top-1 rounded bg-slate-950/75 px-1.5 py-0.5 text-[10.5px] font-semibold text-white num">
              {item.voteAverage.toFixed(1)}
            </span>
          ) : null}
        </div>

        {/* Info Column */}
        <div className="flex min-w-0 flex-1 flex-col justify-between gap-1.5">
          <div className="space-y-1">
            <div className="flex items-start justify-between gap-2">
              <h3 className="line-clamp-2 text-[14.5px] font-semibold leading-snug text-foreground">{item.title}</h3>
              {item.allowUpgrade && (
                <span className="shrink-0 rounded bg-primary-soft px-1.5 py-0.5 text-[10.5px] font-medium primary-text">
                  {item.bestVersionFull ? '全集洗版' : '洗版'}
                </span>
              )}
            </div>
            <div className="flex flex-wrap items-center gap-1.5 text-[11.5px] text-muted-foreground num">
              <span>{MEDIA_TYPE_LABEL[item.mediaType] || item.mediaType}</span>
              {item.mediaType !== 'movie' && <span>S{String(item.seasonNum || 1).padStart(2, '0')}</span>}
              {item.year > 0 && <span>{item.year}</span>}
              <span>· {item.autoMode === 'auto' ? '自动执行' : '先询问'}</span>
            </div>
            <div className="truncate text-[11.5px] text-muted-foreground" title={`${storageName(item.primaryStorageId)} ${item.primaryDstPath}`}>
              {storageName(item.primaryStorageId)} · {ROUTING_LABEL[item.routingPolicy] || item.routingPolicy}
            </div>
          </div>

          <div className="space-y-1.5">
            {prog.hasRange ? (
              <div className="space-y-1">
                <div className="flex items-center justify-between text-[11.5px] text-muted-foreground num">
                  <span>入库 {prog.done}/{prog.total}{prog.lack > 0 ? ` · 缺 ${prog.lack}` : ''}</span>
                  {item.allowUpgrade && <span className="primary-text">洗版 {upgPct}%</span>}
                </div>
                <KProgress value={prog.pct} tone={prog.lack === 0 ? 'success' : 'primary'} />
              </div>
            ) : (
              <div className="flex items-center justify-between text-[11.5px] text-muted-foreground num">
                <span>{(item.lackEpisode || 0) > 0 ? `缺 ${item.lackEpisode} 集` : '进度待同步'}</span>
                {item.searchIntervalHours ? <span>每 {item.searchIntervalHours}h</span> : <span>日历窗口</span>}
              </div>
            )}
            <div className="flex flex-wrap items-center justify-between gap-2 pt-0.5 text-[11.5px]">
              {renderWindowStatus(item)}
              <span className="text-muted-foreground num">下次 {fmtShortTime(item.nextCheckAt)}</span>
            </div>
          </div>
        </div>
      </div>

      {/* Bottom Action Footer */}
      {!batchMode && (
        <div className="flex flex-wrap items-center justify-between gap-x-1 gap-y-1.5 border-t border-border/70 bg-subtle/35 px-3 py-1.5">
          <div className="flex flex-wrap items-center gap-1">
            <KButton
              variant="ghost"
              size="sm"
              onClick={onOpenDetail}
              className="h-7 px-2 text-[12px]"
            >
              详情与候选
            </KButton>
            <KButton
              variant="ghost"
              size="sm"
              disabled={checking || item.status === 'paused'}
              onClick={onCheckNow}
              className="h-7 px-2 text-[12px]"
            >
              <IconRadar className={cn('h-3.5 w-3.5', checking && 'animate-spin')} />
              {checking ? '检查中' : '立即检查'}
            </KButton>
            <KButton
              variant="ghost"
              size="sm"
              disabled={pausing}
              onClick={onTogglePause}
              className="h-7 px-2 text-[12px]"
            >
              {item.status === 'paused' ? <IconPlay className="h-3.5 w-3.5" /> : <IconPause className="h-3.5 w-3.5" />}
              {item.status === 'paused' ? '恢复' : '暂停'}
            </KButton>
          </div>
          <div className="flex shrink-0 items-center gap-0.5">
            <KButton variant="ghost" size="icon" className="h-7 w-7" title="编辑订阅" aria-label={`编辑 ${item.title}`} onClick={onEdit}>
              <IconEdit className="h-3.5 w-3.5" />
            </KButton>
            <KButton variant="ghost" size="icon" className="h-7 w-7" title="重置进度" aria-label={`重置 ${item.title}`} onClick={onReset}>
              <IconUndo className="h-3.5 w-3.5" />
            </KButton>
            <KButton variant="ghost" size="icon" className="h-7 w-7" title="归档到历史" aria-label={`归档 ${item.title}`} onClick={onArchive}>
              <IconArchive className="h-3.5 w-3.5" />
            </KButton>
            <KButton variant="ghost" size="icon" className="h-7 w-7 destructive-text" title="删除订阅" aria-label={`删除订阅 ${item.title}`} onClick={onDelete}>
              <IconTrash className="h-3.5 w-3.5" />
            </KButton>
          </div>
        </div>
      )}

      {item.lastError && !batchMode && (
        <div className="flex items-center gap-1.5 border-t border-[hsl(var(--warning)/0.3)] bg-[hsl(var(--warning-soft))] px-3 py-1 text-[11px] warning-text">
          <IconBolt className="h-3 w-3 shrink-0" />
          <span className="truncate" title={item.lastError}>{item.lastError}</span>
        </div>
      )}
    </article>
  )
}
