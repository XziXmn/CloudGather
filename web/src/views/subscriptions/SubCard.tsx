import React, { useEffect, useState } from 'react'
import * as DropdownMenu from '@radix-ui/react-dropdown-menu'
import {
  IconArchive,
  IconBolt,
  IconChevronDown,
  IconEdit,
  IconVideoFile,
  IconPause,
  IconPlay,
  IconRadar,
  IconTrash,
  IconUndo,
} from '@/components/icons/AppIcons'
import { KButton, KCheckbox, KProgress, StatusText } from '@/components/kit/KitPrimitives'
import type { DefaultSubscribeConfig, SubscriptionItem } from '@/lib/api'
import { cn } from '@/lib/utils'
import { ROUTING_LABEL, computeSubProgress, fmtShortTime, getMediaTypeLabel, isSingleVideoMediaType, posterProxyUrl } from './constants'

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
  defaultConfigs,
  storageName,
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
  defaultConfigs?: Record<string, DefaultSubscribeConfig>
  storageName: (id: string) => string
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
  const posterSrc = imgErr ? '' : posterProxyUrl(item.posterUrl)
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
        aria-label={batchMode ? `选择 ${item.title}` : `查看 ${item.title} 详情`}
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
        <div className="relative h-[126px] w-[84px] shrink-0 overflow-hidden rounded-lg border border-border/70 bg-subtle">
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
              <span className="text-[10.5px] font-medium">{getMediaTypeLabel(item.mediaType, defaultConfigs)}</span>
            </div>
          )}
          {!batchMode && item.voteAverage && item.voteAverage > 0 ? (
            <span className="absolute right-1 top-1 rounded bg-black/70 px-1.5 py-0.5 text-[10.5px] font-semibold text-white num">
              {item.voteAverage.toFixed(1)}
            </span>
          ) : null}
        </div>

        {/* Info Column */}
        <div className="flex min-w-0 flex-1 flex-col justify-between gap-1.5">
          <div className="space-y-1">
          <div className="flex items-start justify-between gap-2">
            <h3 className="line-clamp-2 text-[15px] font-medium leading-snug text-foreground">{item.title}</h3>
          </div>
            <div className="flex flex-wrap items-center gap-1.5 text-[11.5px] text-muted-foreground num">
              <span>{getMediaTypeLabel(item.mediaType, defaultConfigs)}</span>
              {!isSingleVideoMediaType(item.mediaType) && <span>S{String(item.seasonNum || 1).padStart(2, '0')}</span>}
              {item.year > 0 && <span>{item.year}</span>}
              <span>· {item.autoMode === 'auto' ? '自动执行' : '先询问'}</span>
            </div>
            <div className="flex items-center gap-1.5 truncate text-[11.5px] text-muted-foreground" title={`${storageName(item.primaryStorageId)} ${item.primaryDstPath}${item.routingPolicy === 'mirror_both' && item.secondaryStorageId ? ` · 镜像 ${storageName(item.secondaryStorageId)} ${item.secondaryDstPath || ''}` : ''}`}>
              <span className="truncate">
                {storageName(item.primaryStorageId)}
                {item.routingPolicy === 'mirror_both' && item.secondaryStorageId ? ` + ${storageName(item.secondaryStorageId)}` : ''}
                {' · '}
                {ROUTING_LABEL[item.routingPolicy] || item.routingPolicy}
              </span>
              {item.routingPolicy === 'mirror_both' && item.lastMirrorStatus && (
                <span
                  className={
                    item.lastMirrorStatus === 'ok'
                      ? 'shrink-0 success-text'
                      : item.lastMirrorStatus === 'failed'
                        ? 'shrink-0 warning-text'
                        : 'shrink-0 text-muted-foreground'
                  }
                  title={item.lastMirrorNote || ''}
                >
                  {item.lastMirrorStatus === 'ok' ? '镜像正常' : item.lastMirrorStatus === 'failed' ? '镜像失败' : '镜像跳过'}
                </span>
              )}
            </div>
          </div>

          <div className="min-h-[30px] space-y-1.5">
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
            <div className="flex flex-nowrap items-center justify-between gap-2 pt-0.5 text-[11.5px]">
              {renderWindowStatus(item)}
              <span className="ml-auto shrink-0 whitespace-nowrap text-right text-muted-foreground num">下次 {fmtShortTime(item.nextCheckAt)}</span>
            </div>
          </div>
        </div>
      </div>

      {item.lastError && !batchMode && (
        <div className="flex items-center gap-1.5 border-t border-[hsl(var(--warning)/0.3)] bg-[hsl(var(--warning-soft))] px-3 py-1 text-[11px] warning-text">
          <IconBolt className="h-3 w-3 shrink-0" />
          <span className="truncate" title={item.lastError}>{item.lastError}</span>
        </div>
      )}

      {/* Bottom Action Footer (<= 4 single-line controls) */}
      {!batchMode && (
        <div className="mt-auto flex flex-nowrap items-center justify-between gap-1 border-t border-border/70 bg-subtle/35 px-3 py-1.5">
          <div className="flex shrink-0 items-center gap-1">
            <KButton
              variant="ghost"
              size="sm"
              disabled={checking || item.status === 'paused'}
              onClick={onCheckNow}
              className="h-7 whitespace-nowrap px-2 text-[12px]"
            >
              <IconRadar className={cn('h-3.5 w-3.5', checking && 'animate-spin')} />
              {checking ? '检查中' : '立即检查'}
            </KButton>
            <KButton
              variant="ghost"
              size="sm"
              disabled={pausing}
              onClick={onTogglePause}
              className="h-7 whitespace-nowrap px-2 text-[12px]"
            >
              {item.status === 'paused' ? <IconPlay className="h-3.5 w-3.5" /> : <IconPause className="h-3.5 w-3.5" />}
              {pausing ? '处理中' : (item.status === 'paused' ? '恢复' : '暂停')}
            </KButton>
          </div>
          <div className="flex shrink-0 items-center gap-0.5">
            <KButton variant="ghost" size="icon" className="h-7 w-7" title="编辑订阅" aria-label={`编辑 ${item.title}`} onClick={onEdit}>
              <IconEdit className="h-3.5 w-3.5" />
            </KButton>
            <DropdownMenu.Root>
              <DropdownMenu.Trigger asChild>
                <KButton variant="ghost" size="sm" className="h-7 whitespace-nowrap px-2 text-[12px]" aria-label={`更多操作 ${item.title}`}>
                  更多 <IconChevronDown className="h-3 w-3" />
                </KButton>
              </DropdownMenu.Trigger>
              <DropdownMenu.Portal>
                <DropdownMenu.Content
                  align="end"
                  sideOffset={4}
                  className="anim-popover z-[200] min-w-[140px] rounded-xl border border-border bg-popover p-1 text-popover-foreground shadow-lg"
                >
                  <DropdownMenu.Item
                    onSelect={onOpenDetail}
                    className="flex h-8 cursor-pointer items-center gap-2 rounded-md px-2.5 text-[12.5px] outline-none hover:bg-muted data-[highlighted]:bg-muted"
                  >
                    查看详情与候选
                  </DropdownMenu.Item>
                  <DropdownMenu.Item
                    disabled={checking || pausing}
                    onSelect={onReset}
                    className="flex h-8 cursor-pointer items-center gap-2 rounded-md px-2.5 text-[12.5px] outline-none hover:bg-muted data-[highlighted]:bg-muted data-[disabled]:pointer-events-none data-[disabled]:opacity-50"
                  >
                    <IconUndo className="h-3.5 w-3.5 text-muted-foreground" /> 重置进度
                  </DropdownMenu.Item>
                  <DropdownMenu.Item
                    disabled={checking || pausing}
                    onSelect={onArchive}
                    className="flex h-8 cursor-pointer items-center gap-2 rounded-md px-2.5 text-[12.5px] outline-none hover:bg-muted data-[highlighted]:bg-muted data-[disabled]:pointer-events-none data-[disabled]:opacity-50"
                  >
                    <IconArchive className="h-3.5 w-3.5 text-muted-foreground" /> 归档到历史
                  </DropdownMenu.Item>
                  <DropdownMenu.Separator className="my-1 h-px bg-border/70" />
                  <DropdownMenu.Item
                    disabled={checking || pausing}
                    onSelect={onDelete}
                    className="flex h-8 cursor-pointer items-center gap-2 rounded-md px-2.5 text-[12.5px] destructive-text outline-none hover:bg-[hsl(var(--destructive-soft))] data-[highlighted]:bg-[hsl(var(--destructive-soft))] data-[disabled]:pointer-events-none data-[disabled]:opacity-50"
                  >
                    <IconTrash className="h-3.5 w-3.5" /> 删除订阅
                  </DropdownMenu.Item>
                </DropdownMenu.Content>
              </DropdownMenu.Portal>
            </DropdownMenu.Root>
          </div>
        </div>
      )}
    </article>
  )
}
