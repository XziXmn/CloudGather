import React from 'react'
import {
  IconCheck,
  IconEdit,
  IconPlus,
  IconRadar,
  IconRefresh,
  IconSearch,
} from '@/components/icons/AppIcons'
import { KButton, KProgress } from '@/components/kit/KitPrimitives'
import type { MediaIdentifyResult, SubscriptionItem } from '@/lib/api'
import { MEDIA_TYPE_LABEL, posterProxyUrl } from './constants'

const META_SOURCE_LABEL: Record<string, string> = {
  douban: '豆瓣',
  tmdb: 'TMDB',
  bangumi: 'Bangumi',
}

export function resolveSubType(item: MediaIdentifyResult): 'tv' | 'anime' | 'variety' | 'movie' {
  const st = (item.subType || '').toLowerCase()
  if (st === 'movie' || st === 'anime' || st === 'variety' || st === 'tv') return st
  if (item.mediaType === 'movie') return 'movie'
  if (item.provider === 'bangumi') return 'anime'
  return 'tv'
}

export function SubMetaSearchPanel({
  source,
  activeKw,
  metaSearching,
  metaSearched,
  metaElapsedMs,
  metaResults,
  metaError,
  busyKey,
  failedImgs,
  itemKey,
  findExisting,
  onMarkImgFailed,
  onSearchResourcesForTitle,
  onOpenExisting,
  onQuickSub,
  onConfigure,
}: {
  source: 'all' | 'douban' | 'tmdb' | 'bangumi'
  activeKw: string
  metaSearching: boolean
  metaSearched: boolean
  metaElapsedMs: number
  metaResults: MediaIdentifyResult[]
  metaError: string
  busyKey: string | null
  failedImgs: Set<string>
  itemKey: (it: MediaIdentifyResult, idx: number) => string
  findExisting: (it: MediaIdentifyResult) => SubscriptionItem | undefined
  onMarkImgFailed: (key: string) => void
  onSearchResourcesForTitle: (title: string) => void
  onOpenExisting: (sub: SubscriptionItem) => void
  onQuickSub: (item: MediaIdentifyResult, key: string) => void
  onConfigure: (item: MediaIdentifyResult, key: string) => void
}) {
  return (
    <>
      {metaSearching && (
        <div className="soft-card space-y-3 p-4">
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div className="flex items-center gap-3">
              <div className="flex h-10 w-10 items-center justify-center rounded-full bg-primary-soft">
                <IconRefresh className="h-5 w-5 animate-spin primary-text" />
              </div>
              <div className="space-y-1">
                <div className="text-[14px] font-medium text-foreground">
                  正在检索{source === 'all' ? '豆瓣 / TMDB / Bangumi' : META_SOURCE_LABEL[source]}元数据...
                </div>
                {activeKw && (
                  <span className="inline-flex items-center rounded-md bg-subtle px-2 py-0.5 text-[11.5px] text-muted-foreground">
                    关键词：{activeKw}
                  </span>
                )}
              </div>
            </div>
            <span className="text-[18px] font-semibold primary-text num">
              {(metaElapsedMs / 1000).toFixed(1)}s
            </span>
          </div>
          <KProgress value={40} indeterminate />
        </div>
      )}

      {metaError && (
        <div className="rounded-xl border border-[hsl(var(--destructive)/0.3)] bg-[hsl(var(--destructive-soft))] px-4 py-3 text-[13px] destructive-text">
          {metaError}
        </div>
      )}

      {metaSearching && (
        <div className="grid grid-cols-2 gap-4 sm:grid-cols-3 md:grid-cols-4 lg:grid-cols-5">
          {Array.from({ length: 6 }).map((_, i) => (
            <div key={i} className="overflow-hidden rounded-xl border border-border bg-card">
              <div className="aspect-[2/3] animate-pulse bg-muted/60" />
              <div className="space-y-2 p-3">
                <div className="h-3.5 w-3/4 animate-pulse rounded bg-muted/70" />
                <div className="h-3 w-1/2 animate-pulse rounded bg-muted/50" />
              </div>
            </div>
          ))}
        </div>
      )}

      {!metaSearching && !metaSearched && metaResults.length === 0 && !metaError && (
        <div className="soft-card flex flex-col items-center justify-center gap-2 px-6 py-20 text-center">
          <IconRadar className="h-9 w-9 text-muted-foreground/45" />
          <div className="text-[15px] font-medium text-foreground">输入片名开始检索影视元数据</div>
          <p className="text-[13px] text-muted-foreground">支持豆瓣免密钥直搜、TMDB 与 Bangumi 聚合，找到即可一键订阅或直搜资源</p>
        </div>
      )}

      {!metaSearching && metaSearched && metaResults.length === 0 && !metaError && (
        <div className="soft-card flex flex-col items-center justify-center gap-3 px-6 py-20 text-center">
          <div className="text-[15px] font-medium text-foreground">未找到匹配的影视条目</div>
          <p className="text-[13px] text-muted-foreground">可切换数据源、尝试更简短片名，或直接搜索网盘资源</p>
          {activeKw && (
            <KButton variant="primary" size="sm" onClick={() => onSearchResourcesForTitle(activeKw)}>
              <IconSearch className="h-3.5 w-3.5" /> 直接搜「{activeKw}」资源
            </KButton>
          )}
        </div>
      )}

      {!metaSearching && metaResults.length > 0 && (
        <div className="grid grid-cols-2 gap-4 sm:grid-cols-3 md:grid-cols-4 lg:grid-cols-5">
          {metaResults.map((item, idx) => {
            const k = itemKey(item, idx)
            const existing = findExisting(item)
            const subType = resolveSubType(item)
            const proxySrc = posterProxyUrl(item.posterUrl)
            const showImg = Boolean(proxySrc) && !failedImgs.has(k)
            const isBusy = busyKey === k
            return (
              <article
                key={k}
                className="group flex flex-col overflow-hidden rounded-xl border border-border bg-card transition-all hover:border-primary/45 hover:shadow-md"
              >
                <div className="relative aspect-[2/3] overflow-hidden bg-subtle">
                  {showImg ? (
                    <img
                      src={proxySrc}
                      alt={item.title}
                      loading="lazy"
                      onError={() => onMarkImgFailed(k)}
                      className="h-full w-full object-cover transition-transform duration-300 group-hover:scale-[1.04]"
                    />
                  ) : (
                    <div className="flex h-full w-full items-center justify-center px-3 text-center text-[12px] text-muted-foreground">
                      {item.title}
                    </div>
                  )}

                  <span className="pointer-events-none absolute left-2 top-2 rounded-md bg-black/65 px-1.5 py-0.5 text-[10.5px] font-semibold text-white backdrop-blur-sm">
                    {MEDIA_TYPE_LABEL[subType] || '剧集'}
                  </span>
                  {item.rating && (
                    <span className="pointer-events-none absolute right-2 top-2 rounded-md bg-black/70 px-1.5 py-0.5 text-[11px] font-semibold text-white num backdrop-blur-sm">
                      {item.rating}
                    </span>
                  )}
                  {existing && (
                    <span className="pointer-events-none absolute bottom-2 left-2 inline-flex items-center gap-1 rounded-md bg-[hsl(var(--success-soft))] px-2 py-0.5 text-[10.5px] font-medium success-text shadow-sm transition-opacity duration-150 group-hover:opacity-0 group-focus-within:opacity-0">
                      <IconCheck className="h-3 w-3" /> 已订阅
                    </span>
                  )}
                  <span className="pointer-events-none absolute bottom-2 right-2 rounded-md bg-black/65 px-1.5 py-0.5 text-[10.5px] font-medium text-white/95 backdrop-blur-sm transition-opacity duration-150 group-hover:opacity-0 group-focus-within:opacity-0">
                    {META_SOURCE_LABEL[item.provider] || item.provider}
                  </span>

                  <div className="absolute inset-0 hidden flex-col justify-end bg-gradient-to-t from-black/90 via-black/65 to-black/10 p-3 text-white opacity-0 transition-opacity duration-200 group-hover:opacity-100 group-focus-within:opacity-100 [@media(hover:hover)_and_(pointer:fine)]:flex">
                    {(item.overview || item.subtitle) && (
                      <p className="line-clamp-3 text-[11.5px] leading-relaxed text-white/85">
                        {item.overview || item.subtitle}
                      </p>
                    )}
                    <div className="mt-2.5 flex items-center gap-1.5">
                      <button
                        type="button"
                        aria-label={`搜资源 ${item.title}`}
                        title="搜索该片网盘与磁力资源"
                        onClick={() => onSearchResourcesForTitle(item.title)}
                        className="inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-[8px] bg-white/15 text-white transition-colors hover:bg-white/30"
                      >
                        <IconSearch className="h-3.5 w-3.5" />
                      </button>
                      {!existing && (
                        <button
                          type="button"
                          disabled={Boolean(busyKey)}
                          aria-label={`配置 ${item.title}`}
                          title="调整保存网盘与规则后订阅"
                          onClick={() => onConfigure(item, k)}
                          className="inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-[8px] bg-white/15 text-white transition-colors hover:bg-white/30 disabled:opacity-50"
                        >
                          <IconEdit className="h-3.5 w-3.5" />
                        </button>
                      )}
                      {existing ? (
                        <button
                          type="button"
                          onClick={() => onOpenExisting(existing)}
                          className="inline-flex h-8 min-w-0 flex-1 items-center justify-center whitespace-nowrap rounded-[8px] bg-card/95 px-2.5 text-[12px] font-semibold text-foreground transition-colors hover:bg-card"
                        >
                          查看
                        </button>
                      ) : (
                        <button
                          type="button"
                          disabled={Boolean(busyKey)}
                          onClick={() => onQuickSub(item, k)}
                          className="inline-flex h-8 min-w-0 flex-1 items-center justify-center gap-1 whitespace-nowrap rounded-[8px] bg-primary px-2.5 text-[12px] font-semibold text-primary-foreground transition-opacity hover:opacity-90 disabled:opacity-55"
                        >
                          {isBusy ? <IconRefresh className="h-3 w-3 animate-spin" /> : <IconPlus className="h-3 w-3" />}
                          {isBusy ? '处理中' : '订阅'}
                        </button>
                      )}
                    </div>
                  </div>
                </div>

                <div className="flex flex-1 flex-col gap-2 p-2.5">
                  <div className="min-w-0 flex-1">
                    <div className="truncate text-[13px] font-semibold text-foreground" title={item.title}>
                      {item.title}
                    </div>
                    <div className="mt-0.5 flex items-center justify-between gap-1 text-[11.5px] text-muted-foreground num">
                      <span className="truncate">{[item.year, item.episodesCount ? `${item.episodesCount}集` : ''].filter(Boolean).join(' · ') || (META_SOURCE_LABEL[item.provider] || item.provider)}</span>
                    </div>
                  </div>
                  <div className="flex items-center gap-1 [@media(hover:hover)_and_(pointer:fine)]:hidden">
                    <KButton
                      variant="outline"
                      size="sm"
                      aria-label={`搜资源 ${item.title}`}
                      className="h-7 rounded-lg px-2"
                      onClick={() => onSearchResourcesForTitle(item.title)}
                    >
                      <IconSearch className="h-3 w-3" />
                    </KButton>
                    {existing ? (
                      <KButton variant="outline" size="sm" className="h-7 flex-1 rounded-lg text-[11.5px]" onClick={() => onOpenExisting(existing)}>
                        查看
                      </KButton>
                    ) : (
                      <>
                        <KButton variant="primary" size="sm" disabled={Boolean(busyKey)} className="h-7 flex-1 rounded-lg px-2 text-[11.5px]" onClick={() => onQuickSub(item, k)}>
                          {isBusy ? '处理中' : '订阅'}
                        </KButton>
                        <KButton variant="outline" size="sm" disabled={Boolean(busyKey)} aria-label={`配置 ${item.title}`} className="h-7 rounded-lg px-2" onClick={() => onConfigure(item, k)}>
                          <IconEdit className="h-3 w-3" />
                        </KButton>
                      </>
                    )}
                  </div>
                </div>
              </article>
            )
          })}
        </div>
      )}
    </>
  )
}
