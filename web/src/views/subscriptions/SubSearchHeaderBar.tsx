import React from 'react'
import { IconClose, IconSearch, IconSettings, IconTasks, IconTrigger } from '@/components/icons/AppIcons'
import type { DefaultSubscribeConfig, SubscriptionItem } from '@/lib/api'
import { KButton, KSelect } from '@/components/kit/KitPrimitives'
import { getMediaTypeLabel } from './constants'
import type { SearchMode } from './SubSearchWorkspace'

interface SubSearchHeaderBarProps {
  searchBoxRef: React.RefObject<HTMLDivElement>
  searchInputRef: React.RefObject<HTMLInputElement>
  quickSearchMode: SearchMode
  setQuickSearchMode: (m: SearchMode) => void
  quickSearchText: string
  setQuickSearchText: (v: string) => void
  searchActive: boolean
  subTab: 'list' | 'calendar' | 'offline'
  hasSubs: boolean
  batchMode: boolean
  showSuggestMenu: boolean
  setSuggestOpen: (v: boolean) => void
  recentSearches: string[]
  matchedSubSuggestions: SubscriptionItem[]
  defaultConfigs: Record<string, DefaultSubscribeConfig>
  onExecuteSearch: (q: string, mode: SearchMode) => void
  onRemoveRecent: (term: string) => void
  onClearRecent: () => void
  onOpenDetail: (s: SubscriptionItem, tab: 'episodes') => void
  onToggleBatch: () => void
  onOpenHistory: () => void
  onOpenSettings: () => void
}

export function SubSearchHeaderBar({
  searchBoxRef,
  searchInputRef,
  quickSearchMode,
  setQuickSearchMode,
  quickSearchText,
  setQuickSearchText,
  searchActive,
  subTab,
  hasSubs,
  batchMode,
  showSuggestMenu,
  setSuggestOpen,
  recentSearches,
  matchedSubSuggestions,
  defaultConfigs,
  onExecuteSearch,
  onRemoveRecent,
  onClearRecent,
  onOpenDetail,
  onToggleBatch,
  onOpenHistory,
  onOpenSettings,
}: SubSearchHeaderBarProps) {
  return (
    <div className="flex flex-wrap items-center justify-between gap-3">
      <h1 className="text-[20px] font-semibold tracking-[-0.015em] text-foreground">订阅</h1>
      <div className="flex w-full flex-wrap items-center gap-2 sm:w-auto">
        <div ref={searchBoxRef} className="relative w-full min-w-0 sm:w-auto sm:flex-none">
          <form
            className="flex h-9 w-full items-center overflow-hidden rounded-[10px] border border-input bg-card shadow-[0_1px_2px_rgba(15,23,42,0.03)] transition-[border-color,box-shadow] focus-within:border-primary focus-within:ring-2 focus-within:ring-ring/25 sm:w-auto"
            onSubmit={e => {
              e.preventDefault()
              onExecuteSearch(quickSearchText, quickSearchMode)
            }}
          >
            <div className="shrink-0" onPointerDown={() => setSuggestOpen(false)}>
              <KSelect
                aria-label="搜索模式"
                value={quickSearchMode}
                onValueChange={v => {
                  setSuggestOpen(false)
                  const nextMode = v as SearchMode
                  setQuickSearchMode(nextMode)
                  if (searchActive && quickSearchText.trim()) {
                    onExecuteSearch(quickSearchText, nextMode)
                  }
                }}
                className="h-9 w-[88px] shrink-0 rounded-none border-0 border-r border-border bg-subtle/50 px-2.5 text-[12.5px] font-medium hover:border-border focus:ring-0 sm:w-[92px]"
                options={[
                  { value: 'meta', label: '元数据' },
                  { value: 'resource', label: '资源' },
                ]}
              />
            </div>
            <div className="relative flex min-w-0 flex-1 items-center sm:flex-none">
              <input
                ref={searchInputRef}
                type="text"
                aria-label="搜索影视剧或资源"
                className="h-9 w-full min-w-[120px] bg-transparent px-3 pr-9 text-[13px] text-foreground placeholder:text-muted-foreground/80 focus:outline-none sm:w-52 sm:pr-12"
                placeholder={quickSearchMode === 'meta' ? '搜片名订阅...' : '搜网盘或磁力资源...'}
                value={quickSearchText}
                onFocus={() => setSuggestOpen(true)}
                onChange={e => {
                  setQuickSearchText(e.target.value)
                  setSuggestOpen(true)
                }}
              />
              {quickSearchText ? (
                <button
                  type="button"
                  aria-label="清空搜索词"
                  onClick={() => {
                    setQuickSearchText('')
                    searchInputRef.current?.focus()
                  }}
                  className="absolute right-2 flex h-5 w-5 items-center justify-center rounded-md text-muted-foreground hover:bg-subtle hover:text-foreground"
                >
                  <IconClose className="h-3 w-3" />
                </button>
              ) : (
                <kbd className="pointer-events-none absolute right-2 hidden rounded border border-border bg-subtle px-1.5 py-0.5 text-[10px] font-medium text-muted-foreground sm:inline-block">
                  Ctrl K
                </kbd>
              )}
            </div>
            <button
              type="submit"
              className="flex h-full shrink-0 items-center gap-1 bg-primary px-3 text-[12.5px] font-medium text-primary-foreground transition-opacity hover:opacity-90"
            >
              <IconSearch className="h-3.5 w-3.5" />
              <span>搜索</span>
            </button>
          </form>

          {showSuggestMenu && (
            <div className="anim-popover absolute right-0 top-[calc(100%+6px)] z-50 w-[min(360px,calc(100vw-32px))] overflow-hidden rounded-xl border border-border bg-popover p-1.5 text-popover-foreground shadow-lg">
              {!quickSearchText.trim() ? (
                <div className="space-y-1">
                  <div className="flex items-center justify-between px-2.5 py-1">
                    <span className="text-[11.5px] font-medium text-muted-foreground">近期搜索</span>
                    <button
                      type="button"
                      onClick={onClearRecent}
                      className="text-[11.5px] text-muted-foreground hover:text-foreground"
                    >
                      清空
                    </button>
                  </div>
                  {recentSearches.map(term => (
                    <div key={term} className="group flex items-center gap-1 rounded-lg px-2 py-1.5 transition-colors hover:bg-subtle">
                      <button
                        type="button"
                        onClick={() => onExecuteSearch(term, quickSearchMode)}
                        className="flex min-w-0 flex-1 items-center gap-2 text-left text-[13px] text-foreground"
                      >
                        <IconTrigger className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
                        <span className="truncate">{term}</span>
                      </button>
                      <button
                        type="button"
                        aria-label={`移除搜索记录 ${term}`}
                        onClick={e => {
                          e.stopPropagation()
                          onRemoveRecent(term)
                        }}
                        className="flex h-6 w-6 shrink-0 items-center justify-center rounded-md text-muted-foreground opacity-60 hover:bg-card hover:text-foreground hover:opacity-100"
                      >
                        <IconClose className="h-3 w-3" />
                      </button>
                    </div>
                  ))}
                </div>
              ) : (
                <div className="space-y-1">
                  <div className="px-2.5 py-1 text-[11.5px] font-medium text-muted-foreground">已订阅匹配</div>
                  {matchedSubSuggestions.map(sub => (
                    <button
                      key={sub.id}
                      type="button"
                      onClick={() => {
                        setSuggestOpen(false)
                        onOpenDetail(sub, 'episodes')
                      }}
                      className="flex w-full items-center justify-between gap-2 rounded-lg px-2.5 py-1.5 text-left transition-colors hover:bg-subtle"
                    >
                      <span className="truncate text-[13px] font-medium text-foreground">{sub.title}</span>
                      <span className="shrink-0 text-[11px] text-muted-foreground">
                        {getMediaTypeLabel(sub.mediaType, defaultConfigs)}
                      </span>
                    </button>
                  ))}
                </div>
              )}
            </div>
          )}
        </div>
        {!searchActive && subTab === 'list' && hasSubs && (
          <KButton variant={batchMode ? 'primary' : 'outline'} size="sm" onClick={onToggleBatch}>
            <IconTasks className="h-3.5 w-3.5" /> {batchMode ? '退出批量' : '批量管理'}
          </KButton>
        )}
        <KButton variant="ghost" size="sm" onClick={onOpenHistory}>
          <IconTrigger className="h-3.5 w-3.5" /> 历史
        </KButton>
        <KButton variant="ghost" size="icon" title="订阅与搜索设置" aria-label="订阅设置" onClick={onOpenSettings}>
          <IconSettings className="h-4 w-4" />
        </KButton>
      </div>
    </div>
  )
}
