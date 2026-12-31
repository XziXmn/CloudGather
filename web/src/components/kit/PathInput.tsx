import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import * as PopoverPrimitive from '@radix-ui/react-popover'
import { toast } from 'sonner'
import {
  IconArrowLeft,
  IconCheck,
  IconChevronDown,
  IconFileText,
  IconFolderFilled,
  IconPlus,
  IconRefresh,
  IconSparkles,
} from '@/components/icons/AppIcons'
import { api } from '@/lib/api'
import {
  buildPathPredictions,
  getRecentPaths,
  invalidateDirCache,
  joinSlashPath,
  normalizeSlashPath,
  recordRecentPath,
  resolveNearestExistingDir,
  splitBrowseTarget,
  stripRelativePrefix,
  type PathDirEntry,
  type PathMediaContext,
  type PathScene,
} from '@/lib/pathPredict'
import { cn } from '@/lib/utils'

interface KPathInputProps {
  id?: string
  value: string
  onChange: (nextPath: string) => void
  onBlur?: (currentValue: string) => void
  onCommit?: (committedValue: string) => void
  storageId?: string
  mode?: 'dir' | 'file'
  relativeTo?: string
  scene?: PathScene
  mediaContext?: PathMediaContext
  extraHints?: string[]
  allowCreateDir?: boolean
  placeholder?: string
  disabled?: boolean
  className?: string
  autoFocus?: boolean
  'aria-label'?: string
}

export const KPathInput = React.forwardRef<HTMLInputElement, KPathInputProps>(function KPathInput(
  {
    id,
    value,
    onChange,
    onBlur,
    onCommit,
    storageId,
    mode = 'dir',
    relativeTo,
    scene,
    mediaContext,
    extraHints,
    allowCreateDir,
    placeholder,
    disabled,
    className,
    autoFocus,
    'aria-label': ariaLabel,
  },
  forwardedRef,
) {
  const inputRef = useRef<HTMLInputElement | null>(null)
  const listboxId = React.useId()
  const setInputRefs = useCallback(
    (el: HTMLInputElement | null) => {
      inputRef.current = el
      if (typeof forwardedRef === 'function') forwardedRef(el)
      else if (forwardedRef) (forwardedRef as React.MutableRefObject<HTMLInputElement | null>).current = el
    },
    [forwardedRef],
  )
  const reqSeqRef = useRef(0)
  const mkdirBusyRef = useRef(false)
  const mountedRef = useRef(true)
  const storageIdRef = useRef(storageId)
  storageIdRef.current = storageId
  const valueRef = useRef(value)
  valueRef.current = value
  const wasOpenRef = useRef(false)

  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
      reqSeqRef.current += 1
    }
  }, [])

  const [open, setOpen] = useState(false)
  const [browseDir, setBrowseDir] = useState(() => (relativeTo ? normalizeSlashPath(relativeTo) : '/'))
  const [filterTerm, setFilterTerm] = useState('')
  const [entries, setEntries] = useState<PathDirEntry[]>([])
  const [rootDirs, setRootDirs] = useState<string[]>([])
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [activeIdx, setActiveIdx] = useState(-1)
  const [creating, setCreating] = useState(false)
  const [newDirName, setNewDirName] = useState('')
  const [mkdirBusy, setMkdirBusy] = useState(false)

  useEffect(() => {
    reqSeqRef.current += 1
    setEntries([])
    setRootDirs([])
    setError('')
    setLoading(false)
    setCreating(false)
    setNewDirName('')
  }, [storageId])

  const canBrowseStorage = Boolean(storageId && storageId.trim() && storageId !== '__none__' && storageId !== '__any__')
  const canCreate = allowCreateDir ?? (canBrowseStorage && mode === 'dir')
  const normBase = relativeTo && relativeTo.trim().startsWith('/') ? normalizeSlashPath(relativeTo) : ''

  const effectiveBase = useMemo(() => {
    if (!normBase || normBase === '/') return '/'
    const normBrowse = normalizeSlashPath(browseDir)
    return normBrowse === normBase || normBrowse.startsWith(normBase + '/') ? normBase : '/'
  }, [normBase, browseDir])

  const loadDirectory = useCallback(async (targetDir: string, force = false) => {
    if (!canBrowseStorage || !storageId) return
    const seq = ++reqSeqRef.current
    setLoading(true)
    setError('')
    try {
      const res = await resolveNearestExistingDir(storageId, targetDir, force)
      if (!mountedRef.current || reqSeqRef.current !== seq) return
      setBrowseDir(res.resolvedDir)
      setEntries(res.entries)
      setRootDirs(res.rootDirs)
    } catch (e: any) {
      if (!mountedRef.current || reqSeqRef.current !== seq) return
      const msg = String(e?.message || '')
      const isMissing = /not find|no such file|not exist|不存在|enoent/i.test(msg)
      const normTarget = normalizeSlashPath(targetDir)
      if (isMissing && normTarget !== '/') {
        invalidateDirCache(storageId)
        const segs = normTarget.split('/').filter(Boolean)
        segs.pop()
        const parent = segs.length > 0 ? '/' + segs.join('/') : '/'
        setBrowseDir(parent)
        void loadDirectory(parent, false)
        return
      }
      setEntries([])
      setError(msg || '读取目录失败')
    } finally {
      if (mountedRef.current && reqSeqRef.current === seq) setLoading(false)
    }
  }, [canBrowseStorage, storageId])

  // Resolve target path from '/' downward on open so smart predictions get real root prefixes without 400 probes
  useEffect(() => {
    if (!open || !canBrowseStorage || !storageId) return
    const { browseDir: nextDir, filterTerm: nextFilter } = splitBrowseTarget(value, relativeTo)
    setBrowseDir(nextDir)
    setFilterTerm(nextFilter)
    setActiveIdx(-1)
    setCreating(false)
    setNewDirName('')

    void loadDirectory(nextDir)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, storageId])

  const recentPaths = useMemo(
    () => (open ? getRecentPaths(storageId || '__global__') : []),
    [open, storageId, value],
  )

  const predictions = useMemo(
    () =>
      buildPathPredictions({
        scene,
        currentValue: value,
        rootDirs,
        recentPaths,
        extraHints,
        media: mediaContext,
        relativeTo,
      }),
    [scene, value, rootDirs, recentPaths, extraHints, mediaContext, relativeTo],
  )

  const filteredEntries = useMemo(() => {
    const q = filterTerm.trim().toLowerCase()
    const visible = mode === 'file' ? entries : entries.filter(e => e.isDir)
    if (!q) return visible
    return visible.filter(e => e.name.toLowerCase().includes(q))
  }, [entries, filterTerm, mode])

  const commitPath = useCallback(
    (nextVal: string, closeAfter = true) => {
      const cleaned = nextVal
      valueRef.current = cleaned
      onChange(cleaned)
      if (cleaned.trim()) {
        recordRecentPath(storageId || '__global__', cleaned)
      }
      if (closeAfter) {
        wasOpenRef.current = false
        setOpen(false)
        setActiveIdx(-1)
        onCommit?.(cleaned)
      }
    },
    [onChange, onCommit, storageId],
  )

  const drillInto = useCallback(
    (nextDir: string) => {
      const norm = normalizeSlashPath(nextDir)
      setBrowseDir(norm)
      setFilterTerm('')
      setActiveIdx(-1)
      setCreating(false)
      if (mode === 'dir') {
        onChange(relativeTo ? stripRelativePrefix(norm, relativeTo) : norm)
      }
      void loadDirectory(norm)
    },
    [mode, onChange, relativeTo, loadDirectory],
  )

  const goParent = useCallback(() => {
    if (normalizeSlashPath(browseDir) === effectiveBase) return
    const segs = browseDir.split('/').filter(Boolean)
    segs.pop()
    const parent = segs.length > 0 ? '/' + segs.join('/') : '/'
    if (effectiveBase !== '/' && parent.length < effectiveBase.length && effectiveBase.startsWith(parent)) {
      drillInto(effectiveBase)
      return
    }
    drillInto(parent)
  }, [browseDir, effectiveBase, drillInto])

  const handleInputChange = (e: React.ChangeEvent<HTMLInputElement>) => {
    const next = e.target.value
    onChange(next)
    if (!open && !disabled) setOpen(true)
    if (canBrowseStorage) {
      const { browseDir: nextDir, filterTerm: nextFilter } = splitBrowseTarget(next, relativeTo)
      setFilterTerm(nextFilter)
      if (normalizeSlashPath(nextDir) !== normalizeSlashPath(browseDir)) {
        setBrowseDir(nextDir)
        void loadDirectory(nextDir)
      }
    }
    setActiveIdx(-1)
  }

  const totalNavItems = predictions.length + filteredEntries.length

  const handleKeyDown = (e: React.KeyboardEvent<HTMLInputElement>) => {
    if (disabled) return
    if (e.key === 'Escape' && open) {
      e.preventDefault()
      e.stopPropagation()
      setOpen(false)
      setCreating(false)
      return
    }
    if (e.key === 'ArrowDown') {
      e.preventDefault()
      if (!open) { setOpen(true); return }
      if (totalNavItems > 0) setActiveIdx(prev => (prev + 1) % totalNavItems)
      return
    }
    if (e.key === 'ArrowUp' && open) {
      e.preventDefault()
      if (totalNavItems > 0) setActiveIdx(prev => (prev - 1 + totalNavItems) % totalNavItems)
      return
    }
    if (e.key === 'Tab' && open) {
      setOpen(false)
      setCreating(false)
      return
    }
    if (e.key === 'Enter' && open) {
      if (activeIdx >= 0 && activeIdx < predictions.length) {
        e.preventDefault()
        commitPath(predictions[activeIdx].path, true)
      } else if (activeIdx >= predictions.length && activeIdx < totalNavItems) {
        e.preventDefault()
        const ent = filteredEntries[activeIdx - predictions.length]
        if (ent.isDir) {
          drillInto(ent.path)
        } else {
          commitPath(relativeTo ? stripRelativePrefix(ent.path, relativeTo) : ent.path, true)
        }
      }
    }
  }

  const openRef = useRef(open)
  openRef.current = open
  const browseDirRef = useRef(browseDir)
  browseDirRef.current = browseDir

  const handleCreateDir = async () => {
    if (mkdirBusyRef.current) return
    const nm = newDirName.trim()
    const targetSid = storageId
    const parentDir = browseDir
    if (!nm || !targetSid) return
    if (nm === '.' || nm === '..' || /[<>:"/\\|?*\x00-\x1f]/.test(nm)) {
      toast.error('目录名称不能包含非法字符或 ..')
      return
    }
    const target = joinSlashPath(parentDir, nm)
    mkdirBusyRef.current = true
    setMkdirBusy(true)
    try {
      await api.mkdir(targetSid, target)
      invalidateDirCache(targetSid, parentDir)
      if (!mountedRef.current || storageIdRef.current !== targetSid) return
      setNewDirName('')
      setCreating(false)
      toast.success(`已创建目录 ${target}`)
      if (openRef.current && browseDirRef.current === parentDir) {
        drillInto(target)
      }
    } catch (e: any) {
      if (mountedRef.current && storageIdRef.current === targetSid) {
        toast.error(e?.message || '创建目录失败')
      }
    } finally {
      mkdirBusyRef.current = false
      if (mountedRef.current) setMkdirBusy(false)
    }
  }

  const hasContent = canBrowseStorage || predictions.length > 0

  const relSegs = useMemo(() => {
    if (effectiveBase === '/') return browseDir.split('/').filter(Boolean)
    if (browseDir === effectiveBase) return []
    const stripped = browseDir.startsWith(effectiveBase + '/') ? browseDir.slice(effectiveBase.length + 1) : browseDir
    return stripped.split('/').filter(Boolean)
  }, [browseDir, effectiveBase])

  const canGoUp = normalizeSlashPath(browseDir) !== effectiveBase

  useEffect(() => {
    wasOpenRef.current = open
  }, [open])

  return (
    <PopoverPrimitive.Root
      open={open && !disabled && hasContent}
      onOpenChange={v => {
        if (!v) {
          const prevOpen = wasOpenRef.current
          wasOpenRef.current = false
          setOpen(false)
          setCreating(false)
          setNewDirName('')
          if (prevOpen && document.activeElement !== inputRef.current) {
            onBlur?.(valueRef.current)
          }
        }
      }}
      modal={false}
    >
      <PopoverPrimitive.Anchor asChild>
        <div className="relative w-full">
          <input
            ref={setInputRefs}
            id={id}
            type="text"
            autoFocus={autoFocus}
            disabled={disabled}
            role="combobox"
            aria-expanded={open && !disabled && hasContent}
            aria-controls={listboxId}
            aria-autocomplete="list"
            aria-label={ariaLabel}
            autoComplete="off"
            value={value}
            placeholder={placeholder}
            onChange={handleInputChange}
            onClick={() => { if (!disabled) setOpen(true) }}
            onFocus={() => { if (!disabled) setOpen(true) }}
            onBlur={e => {
              const next = e.relatedTarget as Element | null
              if (next && (inputRef.current?.parentElement?.contains(next) || next.closest?.('[data-path-popover]'))) {
                return
              }
              wasOpenRef.current = false
              setOpen(false)
              setCreating(false)
              onBlur?.(e.currentTarget.value)
            }}
            onKeyDown={handleKeyDown}
            className={cn(
              'flex h-9 w-full rounded-[10px] border border-input bg-card pl-3 pr-8 text-[13.5px] text-foreground placeholder:text-muted-foreground/80 transition-[border-color,box-shadow] duration-150 hover:border-foreground/20 focus-visible:border-primary focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/25 disabled:cursor-not-allowed disabled:bg-muted disabled:opacity-60',
              className,
            )}
          />
          {hasContent && (
          <button
            type="button"
            tabIndex={-1}
            disabled={disabled}
            aria-label="展开路径选择"
            onMouseDown={e => e.preventDefault()}
            onClick={() => {
              if (disabled) return
              setOpen(v => !v)
              inputRef.current?.focus()
            }}
            className="absolute right-1 top-1/2 grid h-7 w-7 -translate-y-1/2 place-items-center rounded-md text-muted-foreground hover:bg-muted/80 hover:text-foreground disabled:pointer-events-none disabled:opacity-40"
          >
            <IconChevronDown className={cn('h-3.5 w-3.5 transition-transform duration-150', open && 'rotate-180 primary-text')} />
          </button>
          )}
        </div>
      </PopoverPrimitive.Anchor>

      <PopoverPrimitive.Portal>
        <PopoverPrimitive.Content
          id={listboxId}
          data-path-popover="true"
          align="start"
          sideOffset={6}
          collisionPadding={12}
          onMouseDown={e => {
            if (!(e.target as Element | null)?.closest?.('input,textarea')) {
              e.preventDefault()
            }
          }}
          onOpenAutoFocus={e => e.preventDefault()}
          onInteractOutside={e => {
            const target = e.target as Node | null
            if (target && inputRef.current?.parentElement?.contains(target)) {
              e.preventDefault()
            }
          }}
          onEscapeKeyDown={e => {
            e.preventDefault()
            e.stopPropagation()
            setOpen(false)
            setCreating(false)
          }}
          onWheel={e => e.stopPropagation()}
          className="pointer-events-auto z-[200] flex max-h-[min(380px,var(--radix-popover-content-available-height,380px))] w-[max(var(--radix-popover-trigger-width),420px)] max-w-[min(540px,calc(100vw-24px))] flex-col overflow-hidden rounded-xl border border-border bg-card text-card-foreground shadow-xl"
        >
          {/* Predictions section */}
          {predictions.length > 0 && (
            <div className="border-b border-border/70 bg-subtle/40 px-2 py-2">
              <div className="mb-1 flex items-center gap-1.5 px-2 text-[11px] font-medium text-muted-foreground">
                <IconSparkles className="h-3 w-3 primary-text" />
                <span>预测与常用路径</span>
              </div>
              <div className="space-y-0.5">
                {predictions.map((pred, idx) => (
                  <button
                    key={pred.path}
                    type="button"
                    onMouseDown={e => e.preventDefault()}
                    onClick={() => commitPath(pred.path, true)}
                    className={cn(
                      'flex w-full items-center justify-between gap-2 rounded-lg px-2 py-1.5 text-left text-[12px] transition-colors',
                      activeIdx === idx ? 'bg-primary-soft primary-text' : 'hover:bg-muted/80 text-foreground',
                    )}
                  >
                    <span className="min-w-0 truncate font-mono">{pred.path}</span>
                    <span className={cn(
                      'shrink-0 rounded px-1.5 py-0.5 text-[10px] font-medium',
                      pred.tag === '智能预测'
                        ? 'bg-primary-soft primary-text'
                        : 'bg-muted text-muted-foreground',
                    )}>
                      {pred.label || pred.tag}
                    </span>
                  </button>
                ))}
              </div>
            </div>
          )}

          {/* Directory Browser section */}
          {canBrowseStorage && (
            <>
              <div className="flex items-center justify-between gap-1.5 border-b border-border/60 px-2.5 py-1.5">
                <div className="flex min-w-0 flex-1 items-center gap-0.5 overflow-x-auto text-[11.5px]">
                  <button
                    type="button"
                    onMouseDown={e => e.preventDefault()}
                    onClick={() => drillInto(effectiveBase)}
                    className="shrink-0 rounded px-1.5 py-0.5 font-medium text-muted-foreground hover:bg-muted hover:text-foreground"
                  >
                    {effectiveBase !== '/' ? effectiveBase.split('/').filter(Boolean).pop() || '基准' : '根目录'}
                  </button>
                  {relSegs.map((seg, idx) => {
                    const segPath = joinSlashPath(effectiveBase, relSegs.slice(0, idx + 1).join('/'))
                    return (
                      <React.Fragment key={segPath}>
                        <span className="text-muted-foreground/50">/</span>
                        <button
                          type="button"
                          onMouseDown={e => e.preventDefault()}
                          onClick={() => drillInto(segPath)}
                          className="max-w-[120px] shrink-0 truncate rounded px-1 py-0.5 text-foreground/85 hover:bg-muted hover:text-foreground"
                        >
                          {seg}
                        </button>
                      </React.Fragment>
                    )
                  })}
                </div>
                <div className="flex shrink-0 items-center gap-0.5">
                  {canGoUp && (
                    <button
                      type="button"
                      title="返回上一级"
                      aria-label="返回上一级"
                      onMouseDown={e => e.preventDefault()}
                      onClick={goParent}
                      className="grid h-6 w-6 place-items-center rounded text-muted-foreground hover:bg-muted hover:text-foreground"
                    >
                      <IconArrowLeft className="h-3.5 w-3.5" />
                    </button>
                  )}
                  <button
                    type="button"
                    title="刷新目录"
                    aria-label="刷新目录"
                    onMouseDown={e => e.preventDefault()}
                    onClick={() => void loadDirectory(browseDir, true)}
                    className="grid h-6 w-6 place-items-center rounded text-muted-foreground hover:bg-muted hover:text-foreground"
                  >
                    <IconRefresh className={cn('h-3.5 w-3.5', loading && 'animate-spin')} />
                  </button>
                  {canCreate && (
                    <button
                      type="button"
                      title="新建子目录"
                      aria-label="新建子目录"
                      onMouseDown={e => e.preventDefault()}
                      onClick={() => setCreating(v => !v)}
                      className="grid h-6 w-6 place-items-center rounded text-muted-foreground hover:bg-muted hover:text-foreground"
                    >
                      <IconPlus className="h-3.5 w-3.5" />
                    </button>
                  )}
                </div>
              </div>

              {creating && (
                <div className="flex items-center gap-1.5 border-b border-border/60 bg-subtle/30 px-2.5 py-2">
                  <input
                    type="text"
                    autoFocus
                    aria-label="新子目录名称"
                    value={newDirName}
                    onChange={e => setNewDirName(e.target.value)}
                    onKeyDown={e => {
                      if (e.key === 'Enter') {
                        e.preventDefault()
                        e.stopPropagation()
                        void handleCreateDir()
                      } else if (e.key === 'Escape') {
                        e.preventDefault()
                        e.stopPropagation()
                        setCreating(false)
                      }
                    }}
                    placeholder="输入新子目录名..."
                    className="h-7 min-w-0 flex-1 rounded-md border border-input bg-card px-2 text-[12px] focus-visible:border-primary focus-visible:outline-none"
                  />
                  <button
                    type="button"
                    disabled={mkdirBusy || !newDirName.trim()}
                    onMouseDown={e => e.preventDefault()}
                    onClick={() => void handleCreateDir()}
                    className="h-7 shrink-0 rounded-md bg-primary px-2.5 text-[11.5px] font-medium text-primary-foreground disabled:opacity-50"
                  >
                    {mkdirBusy ? '...' : '创建'}
                  </button>
                </div>
              )}

              <div className="min-h-[84px] flex-1 overflow-y-auto p-1.5">
                {loading && (
                  <div className="flex items-center justify-center gap-2 py-6 text-[12px] text-muted-foreground">
                    <IconRefresh className="h-3.5 w-3.5 animate-spin" />
                    <span>正在读取目录...</span>
                  </div>
                )}
                {!loading && error && (
                  <div className="flex flex-col items-center gap-1.5 py-5 text-center">
                    <span className="text-[12px] destructive-text">{error}</span>
                    <button
                      type="button"
                      onMouseDown={e => e.preventDefault()}
                      onClick={() => void loadDirectory(browseDir, true)}
                      className="rounded-md border border-border px-2.5 py-1 text-[11.5px] text-foreground hover:bg-muted"
                    >
                      重试
                    </button>
                  </div>
                )}
                {!loading && !error && filteredEntries.length === 0 && (
                  <div className="py-5 text-center text-[12px] text-muted-foreground">
                    {filterTerm ? `未找到匹配「${filterTerm}」的项` : mode === 'file' ? '该目录下暂无文件' : '该目录下暂无子文件夹'}
                  </div>
                )}
                {!loading && !error && filteredEntries.map((ent, idx) => {
                  const listIdx = predictions.length + idx
                  const chosenPath = relativeTo ? stripRelativePrefix(ent.path, relativeTo) : ent.path
                  return (
                    <div
                      key={ent.path}
                      className={cn(
                        'group flex items-center justify-between gap-2 rounded-lg px-2 py-1.5 text-[12.5px] transition-colors',
                        activeIdx === listIdx ? 'bg-primary-soft primary-text' : 'hover:bg-muted/70 text-foreground',
                      )}
                    >
                      <button
                        type="button"
                        onMouseDown={e => e.preventDefault()}
                        onClick={() => {
                          if (ent.isDir) {
                            drillInto(ent.path)
                          } else {
                            commitPath(chosenPath, true)
                          }
                        }}
                        className="flex min-w-0 flex-1 items-center gap-2 text-left"
                      >
                        {ent.isDir ? (
                          <IconFolderFilled className="h-4 w-4 shrink-0 primary-text" />
                        ) : (
                          <IconFileText className="h-4 w-4 shrink-0 text-muted-foreground" />
                        )}
                        <span className="truncate">{ent.name}</span>
                      </button>
                      {ent.isDir && mode === 'dir' && (
                        <button
                          type="button"
                          onMouseDown={e => e.preventDefault()}
                          onClick={() => commitPath(chosenPath, true)}
                          className="shrink-0 rounded-md px-2 py-0.5 text-[11px] font-medium text-muted-foreground hover:bg-primary-soft hover:text-[var(--primary-text)]"
                        >
                          选定
                        </button>
                      )}
                    </div>
                  )
                })}
              </div>

              {mode === 'dir' && (
                <div className="flex items-center justify-between gap-2 border-t border-border/60 bg-subtle/30 px-2.5 py-1.5 text-[11.5px]">
                  <span className="min-w-0 truncate font-mono text-muted-foreground">
                    {relativeTo ? (stripRelativePrefix(browseDir, relativeTo) || '当前基准根目录') : browseDir}
                  </span>
                  <button
                    type="button"
                    onMouseDown={e => e.preventDefault()}
                    onClick={() => commitPath(relativeTo ? stripRelativePrefix(browseDir, relativeTo) : browseDir, true)}
                    className="inline-flex shrink-0 items-center gap-1 rounded-md bg-primary-soft px-2.5 py-1 text-[11.5px] font-medium primary-text hover:opacity-90"
                  >
                    <IconCheck className="h-3 w-3" /> 使用当前目录
                  </button>
                </div>
              )}
            </>
          )}
        </PopoverPrimitive.Content>
      </PopoverPrimitive.Portal>
    </PopoverPrimitive.Root>
  )
})
KPathInput.displayName = 'KPathInput'
