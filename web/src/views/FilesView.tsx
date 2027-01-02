import React, { useState } from 'react'
import * as DropdownMenu from '@radix-ui/react-dropdown-menu'
import { AnimatePresence, motion } from 'framer-motion'
import {
  IconArrowDown,
  IconArrowUp,
  IconAudit,
  IconChevronDown,
  IconClose,
  IconCloudDownload,
  IconCopy,
  IconEdit,
  IconFileText,
  IconFolderFilled,
  IconHomeFilled,
  IconLayoutGrid,
  IconLink,
  IconList,
  IconPlus,
  IconRefresh,
  IconRename,
  IconSearch,
  IconSettings,
  IconShare,
  IconSubtitle,
  IconTrash,
  IconVideoFile,
} from '@/components/icons/AppIcons'
import { toast } from 'sonner'
import { useApp, type FileEntry, type StorageConn } from '@/data/store'
import { resolveWorkflowEndpoints } from './tasks/workflowUtils'
import { api } from '@/lib/api'
import { invalidateDirCache } from '@/lib/pathPredict'
import { copyText, storageTileClass } from '@/lib/utils'
import {
  ConfirmModal,
  KButton,
  KCheckbox,
  KDialog,
  KInput,
  KPathInput,
  KSelect,
} from '@/components/kit/KitPrimitives'
import { LibraryAuditPanel } from './files/LibraryAuditPanel'
import { ShareTransferDialog } from './files/ShareTransferDialog'
import { OfflineDownloadDialog } from './files/OfflineDownloadDialog'
import { CloudPostProgressDialog, type ActiveCloudPostJob } from '@/components/CloudPostProgressDialog'
import { RapidToolDialog } from './files/RapidToolDialog'
import { BatchRenameDialog } from './files/BatchRenameDialog'
import { cn } from '@/lib/utils'

const pad2 = (n: number) => String(n).padStart(2, '0')

function fmtDateObj(d: Date): string {
  return `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())} ${pad2(d.getHours())}:${pad2(d.getMinutes())}:${pad2(d.getSeconds())}`
}

function formatFileTime(raw?: string, mtimeNs?: number): string {
  const s = (raw || '').trim()
  if (s && /^\d{4}-\d{2}-\d{2}[T ]/.test(s)) {
    const d = new Date(s)
    if (!Number.isNaN(d.getTime())) return fmtDateObj(d)
  }
  if (mtimeNs && mtimeNs > 0) {
    const d = new Date(Math.floor(mtimeNs / 1e6))
    if (!Number.isNaN(d.getTime())) return fmtDateObj(d)
  }
  return s || '-'
}

function formatEntrySize(f: FileEntry): string {
  if (f.isDir && (!f.sizeBytes || f.sizeBytes === 0) && (!f.size || f.size === '0 B' || f.size === '0 项')) {
    return '-'
  }
  return f.size || '-'
}

function hasQuotaBar(s: StorageConn): boolean {
  return Boolean(s.usedLabel && s.usedLabel.includes('/'))
}

function compareFileEntries(a: FileEntry, b: FileEntry, sortBy: string, dirMul: number): number {
  if (sortBy === 'size') return ((a.sizeBytes ?? 0) - (b.sizeBytes ?? 0)) * dirMul
  if (sortBy === 'mtime') return (((a.mtimeNs ?? 0) - (b.mtimeNs ?? 0)) || a.mtime.localeCompare(b.mtime)) * dirMul
  return a.name.localeCompare(b.name) * dirMul
}

export function FilesView() {
  const {
    storages,
    storageCapabilities,
    tasks,
    openNewTask,
    openEditStorage,
    refreshBootstrap,
    mediaWarp,
    setRoute,
    setSettingsTab,
    setOpenPluginId,
    filesMode,
    setFilesMode,
  } = useApp()

  const savedBrowse = (() => {
    try { return JSON.parse(localStorage.getItem('cirro_browser_state') || '{}') } catch { return {} }
  })()

  // Always land on virtual root on refresh; keep only sortBy & viewMode preferences.
  const [storageId, setStorageId] = useState<string>('')
  const [pathSegs, setPathSegs] = useState<string[]>([])
  const [liveEntries, setLiveEntries] = useState<FileEntry[] | null>(null)
  const [dirLoading, setDirLoading] = useState(false)
  const [dirError, setDirError] = useState('')
  const [homeRefreshing, setHomeRefreshing] = useState(false)
  const [search, setSearch] = useState('')
  const [sortBy, setSortBy] = useState<string>(savedBrowse.sortBy || 'name')
  const [sortDir, setSortDir] = useState<'asc' | 'desc'>('asc')
  const [typeFilter, setTypeFilter] = useState('all')
  const [viewMode, setViewMode] = useState<'list' | 'grid'>(savedBrowse.viewMode === 'grid' ? 'grid' : 'list')
  const [selected, setSelected] = useState<Set<string>>(new Set())
  const [brokenThumbs, setBrokenThumbs] = useState<Set<string>>(new Set())
  const [activePostJob, setActivePostJob] = useState<ActiveCloudPostJob | null>(null)
  const [postDialogOpen, setPostDialogOpen] = useState(false)
  const [mkdirOpen, setMkdirOpen] = useState(false)
  const [mkdirName, setMkdirName] = useState('')
  const [singleRenameTarget, setSingleRenameTarget] = useState<FileEntry | null>(null)
  const [singleRenameVal, setSingleRenameVal] = useState('')
  const [moveOpen, setMoveOpen] = useState(false)
  const [moveTargetPath, setMoveTargetPath] = useState('/')
  const [delConfirm, setDelConfirm] = useState(false)
  const [fsBusy, setFsBusy] = useState<'' | 'mkdir' | 'rename' | 'move' | 'delete'>('')
  const fsBusyRef = React.useRef<'' | 'mkdir' | 'rename' | 'move' | 'delete'>('')
  const fsOpSeqRef = React.useRef(0)
  const [runningDirBusy, setRunningDirBusy] = useState(false)
  const runningDirBusyRef = React.useRef(false)
  const mountedRef = React.useRef(true)

  // Cloud tool & rename dialogs
  const [offlineOpen, setOfflineOpen] = useState(false)
  const [shareOpen, setShareOpen] = useState(false)
  const [rapidOpen, setRapidOpen] = useState(false)
  const [renameOpen, setRenameOpen] = useState(false)

  // Single-row quick delete confirm
  const [singleDelTarget, setSingleDelTarget] = useState<FileEntry | null>(null)

  const isHome = !storageId
  const curStorageObj = storages.find(s => s.id === storageId)
  const curCaps = storageCapabilities[storageId]
  const canShareCur = Boolean(curCaps?.canShare)
  const canOfflineCur = Boolean(curCaps?.canOffline)
  const canRapidCur = Boolean(curCaps?.canRapidUpload || curStorageObj?.type === 'local')
  const localStorages = React.useMemo(() => storages.filter(s => s.type === 'local'), [storages])

  const listReqRef = React.useRef(0)

  React.useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
      listReqRef.current += 1
      curLocationRef.current = ''
    }
  }, [])

  // Persist only view/sort preferences (refresh always returns to root).
  React.useEffect(() => {
    try {
      localStorage.setItem('cirro_browser_state', JSON.stringify({ v: 3, sortBy, viewMode }))
    } catch { /* ignore */ }
  }, [sortBy, viewMode])

  // Return to Home if the active storage was removed
  React.useEffect(() => {
    if (storageId && storages.length > 0 && !storages.some(s => s.id === storageId)) {
      setStorageId('')
      setPathSegs([])
      setSearch('')
      setTypeFilter('all')
      setSelected(new Set())
    }
  }, [storages, storageId])

  React.useEffect(() => {
    setLiveEntries(null)
    setDirError('')
    setBrokenThumbs(new Set())
    runningDirBusyRef.current = false
    setRunningDirBusy(false)
    setOfflineOpen(false)
    setShareOpen(false)
    setRapidOpen(false)
    setRenameOpen(false)
    setMkdirOpen(false)
    setMkdirName('')
    setMoveOpen(false)
    setDelConfirm(false)
    setSingleDelTarget(null)
    setSingleRenameTarget(null)
  }, [storageId])

  const enterDir = React.useCallback((nextSegs: string[]) => {
    setPathSegs(nextSegs)
    setBrokenThumbs(new Set())
    setSelected(new Set())
  }, [])

  const enterStorage = React.useCallback((id: string) => {
    setStorageId(id)
    setPathSegs([])
    setSearch('')
    setTypeFilter('all')
    setSelected(new Set())
    setDirError('')
  }, [])

  const goHome = React.useCallback(() => {
    setStorageId('')
    setPathSegs([])
    setSearch('')
    setTypeFilter('all')
    setSelected(new Set())
    setDirError('')
  }, [])

  const hasCurStorage = Boolean(storageId) && storages.some(s => s.id === storageId)
  const reloadLiveDir = React.useCallback((force = false): Promise<void> => {
    if (!mountedRef.current) return Promise.resolve()
    if (!storageId) {
      listReqRef.current += 1
      setLiveEntries(null)
      setDirLoading(false)
      setDirError('')
      return Promise.resolve()
    }
    if (!hasCurStorage) return Promise.resolve()
    const reqId = ++listReqRef.current
    const p = '/' + pathSegs.join('/')
    setDirLoading(true)
    setDirError('')
    return api.listFiles(storageId, p, force)
      .then(list => {
        if (!mountedRef.current || listReqRef.current !== reqId) return
        const nextList = list || []
        setLiveEntries(nextList)
        setBrokenThumbs(new Set())
        const validIds = new Set(nextList.map(x => x.id))
        setSelected(prev => {
          const filtered = new Set([...prev].filter(id => validIds.has(id)))
          return filtered.size === prev.size ? prev : filtered
        })
      })
      .catch((e: any) => {
        if (!mountedRef.current || listReqRef.current !== reqId) return
        setLiveEntries([])
        setDirError(e?.message || '读取目录失败')
      })
      .finally(() => {
        if (mountedRef.current && listReqRef.current === reqId) setDirLoading(false)
      })
  }, [storageId, hasCurStorage, pathSegs])

  const reloadLiveDirRef = React.useRef(reloadLiveDir)
  reloadLiveDirRef.current = reloadLiveDir
  const curLocationRef = React.useRef(`${storageId}:${pathSegs.join('/')}`)
  curLocationRef.current = `${storageId}:${pathSegs.join('/')}`

  React.useEffect(() => {
    void reloadLiveDir()
  }, [reloadLiveDir])

  const openRenameWorkbench = () => {
    const allVideos = rawItems.filter(f => !f.isDir && f.kind === 'video')
    if (selected.size > 0 && !allVideos.some(f => selected.has(f.id))) {
      toast.warning('当前勾选项不包含视频文件，已为你切换至本目录全部视频')
    }
    setRenameOpen(true)
  }

  const rawItems: FileEntry[] = liveEntries || []

  const curStorageName = storages.find(s => s.id === storageId)?.name || '存储'

  const getRenameTargets = () => {
    const mul = sortDir === 'asc' ? 1 : -1
    const allVideos = rawItems
      .filter(f => !f.isDir && f.kind === 'video')
      .sort((a, b) => compareFileEntries(a, b, sortBy, mul))
    if (selected.size > 0) {
      const picked = allVideos.filter(f => selected.has(f.id))
      if (picked.length > 0) return picked
    }
    return allVideos
  }

  const rawSig = rawItems.map(f => `${f.id}:${f.name}:${f.path || ''}`).join('|')

  // Narrow selected IDs to currently visible rows whenever filter or directory contents change.
  React.useEffect(() => {
    const q = search.trim().toLowerCase()
    const visibleIds = new Set(
      rawItems
        .filter(i => (typeFilter === 'all' || (typeFilter === 'folder' ? i.isDir : i.kind === typeFilter)))
        .filter(i => !q || i.name.toLowerCase().includes(q))
        .map(i => i.id),
    )
    setSelected(prev => {
      if (prev.size === 0) return prev
      const next = new Set([...prev].filter(id => visibleIds.has(id)))
      return next.size === prev.size ? prev : next
    })
  }, [search, typeFilter, rawSig])

  if (renameOpen) {
    return (
      <BatchRenameDialog
        storageId={storageId}
        storageName={curStorageName}
        pathSegs={pathSegs}
        videos={getRenameTargets()}
        onClose={() => setRenameOpen(false)}
        onApplied={async () => {
          setSelected(new Set())
          invalidateDirCache(storageId)
          await reloadLiveDir(true)
        }}
        onUndoReload={async () => {
          invalidateDirCache(storageId)
          await reloadLiveDirRef.current(true)
        }}
        getCurrentLocation={() => curLocationRef.current}
        onGoMetaPlugin={pluginId => {
          setRenameOpen(false)
          setRoute('plugins')
          setOpenPluginId(pluginId)
        }}
      />
    )
  }

  let items = [...rawItems]
  if (typeFilter !== 'all') items = items.filter(i => (typeFilter === 'folder' ? i.isDir : i.kind === typeFilter))
  if (search.trim()) items = items.filter(i => i.name.toLowerCase().includes(search.trim().toLowerCase()))
  const dirMul = sortDir === 'asc' ? 1 : -1
  items.sort((a, b) => {
    if (a.isDir !== b.isDir) return a.isDir ? -1 : 1
    return compareFileEntries(a, b, sortBy, dirMul)
  })
  const allVisibleSelected = items.length > 0 && items.every(i => selected.has(i.id))
  const toggleSort = (col: string) => {
    if (sortBy === col) setSortDir(d => (d === 'asc' ? 'desc' : 'asc'))
    else { setSortBy(col); setSortDir('asc') }
  }

  const submitMkdir = async () => {
    if (fsBusyRef.current === 'mkdir') return
    const v = mkdirName.trim()
    if (!v) { toast.error('请输入文件夹名称'); return }
    if (v === '.' || v === '..' || /[<>:"/\\|?*\x00-\x1f]/.test(v)) {
      toast.error('文件夹名称不能包含非法字符或 ..')
      return
    }
    const actionLoc = curLocationRef.current
    const opTok = ++fsOpSeqRef.current
    fsBusyRef.current = 'mkdir'
    setFsBusy('mkdir')
    try {
      await api.mkdir(storageId, '/' + [...pathSegs, v].join('/'))
      invalidateDirCache(storageId)
      if (mountedRef.current && curLocationRef.current === actionLoc) {
        void reloadLiveDirRef.current(true)
        setMkdirName('')
        setMkdirOpen(false)
      }
      toast.success(`已创建「${v}」`)
    } catch (e: any) {
      if (mountedRef.current) toast.error(e.message)
    } finally {
      if (fsOpSeqRef.current === opTok) {
        fsBusyRef.current = ''
        if (mountedRef.current) setFsBusy('')
      }
    }
  }

  const submitSingleRename = async () => {
    if (!singleRenameTarget || fsBusyRef.current === 'rename') return
    const nextName = singleRenameVal.trim()
    if (!nextName || nextName === '.' || nextName === '..' || /[<>:"/\\|?*\x00-\x1f]/.test(nextName)) {
      toast.error('请输入合法的新名称（不能包含非法字符或 ..）')
      return
    }
    if (nextName === singleRenameTarget.name) {
      setSingleRenameTarget(null)
      return
    }
    const oldPath = singleRenameTarget.path || '/' + [...pathSegs, singleRenameTarget.name].join('/')
    const actionLoc = curLocationRef.current
    const opTok = ++fsOpSeqRef.current
    fsBusyRef.current = 'rename'
    setFsBusy('rename')
    try {
      await api.renameFile(storageId, oldPath, nextName)
      invalidateDirCache(storageId)
      if (mountedRef.current && curLocationRef.current === actionLoc) {
        void reloadLiveDirRef.current(true)
        setSelected(new Set())
        setSingleRenameTarget(null)
        setSingleRenameVal('')
      }
      toast.success(`已重命名为「${nextName}」`)
    } catch (e: any) {
      if (mountedRef.current) toast.error(`重命名失败：${e.message}`)
    } finally {
      if (fsOpSeqRef.current === opTok) {
        fsBusyRef.current = ''
        if (mountedRef.current) setFsBusy('')
      }
    }
  }

  const submitMove = async () => {
    if (fsBusyRef.current === 'move') return
    const chosen = items.filter(f => selected.has(f.id))
    if (chosen.length === 0) {
      toast.warning('当前没有可移动的可见选中项')
      return
    }
    const rawDst = moveTargetPath.trim().replace(/\\/g, '/')
    if (!rawDst) {
      toast.warning('请填写目标目录路径')
      return
    }
    if (rawDst.split('/').some(seg => seg === '..')) {
      toast.warning('目标目录路径不能包含 ..')
      return
    }
    const normDst = ('/' + rawDst).replace(/\/+/g, '/').replace(/\/$/, '') || '/'
    const curDir = ('/' + pathSegs.join('/')).replace(/\/+/g, '/').replace(/\/$/, '') || '/'
    if (normDst === curDir) {
      toast.warning('目标目录与当前所在目录相同，无需移动')
      return
    }
    for (const f of chosen) {
      if (!f.isDir) continue
      const itemPath = ('/' + (f.path || [...pathSegs, f.name].join('/'))).replace(/\/+/g, '/').replace(/\/$/, '') || '/'
      if (normDst === itemPath || normDst.startsWith(itemPath + '/')) {
        toast.warning(`不能将目录「${f.name}」移动到自身或其子目录下`)
        return
      }
    }
    const actionLoc = curLocationRef.current
    const opTok = ++fsOpSeqRef.current
    fsBusyRef.current = 'move'
    setFsBusy('move')
    try {
      const paths = chosen.map(f => f.path || '/' + [...pathSegs, f.name].join('/'))
      await api.moveFiles(storageId, paths, normDst)
      invalidateDirCache(storageId)
      if (mountedRef.current && curLocationRef.current === actionLoc) {
        void reloadLiveDirRef.current(true)
        setSelected(new Set())
        setMoveOpen(false)
      }
      toast.success(`已移动 ${paths.length} 项至 ${normDst}`)
    } catch (e: any) {
      if (mountedRef.current) toast.error(`移动失败：${e.message}`)
    } finally {
      if (fsOpSeqRef.current === opTok) {
        fsBusyRef.current = ''
        if (mountedRef.current) setFsBusy('')
      }
    }
  }

  const copyStrmUrl = async (f: FileEntry) => {
    const fullPath = f.path || '/' + [...pathSegs, f.name].join('/')
    try {
      const res = await api.getStrmUrl(storageId, fullPath, f.fileId, mediaWarp.linkMode || 'fileid')
      void copyText(res.url, '已复制 STRM 地址')
    } catch (e: any) {
      toast.error(`生成 STRM 地址失败：${e?.message || '请检查存储或签名配置'}`)
    }
  }

  const handleRefreshHome = async () => {
    if (homeRefreshing) return
    setHomeRefreshing(true)
    try {
      const ok = await refreshBootstrap()
      if (!mountedRef.current) return
      if (ok) toast.success('已刷新存储状态')
      else toast.error('刷新存储状态失败，请稍后重试')
    } finally {
      if (mountedRef.current) setHomeRefreshing(false)
    }
  }

  const sortedStorages = [...storages].sort((a, b) => {
    // Always keep local storages pinned at the top regardless of sort column or direction.
    const aLocal = a.type === 'local' ? 0 : 1
    const bLocal = b.type === 'local' ? 0 : 1
    if (aLocal !== bLocal) return aLocal - bLocal
    if (sortBy === 'size') {
      const ap = hasQuotaBar(a) ? a.usedPct : -1
      const bp = hasQuotaBar(b) ? b.usedPct : -1
      if (ap !== bp) return (ap - bp) * dirMul
      return a.name.localeCompare(b.name) * dirMul
    }
    if (sortBy === 'mtime') {
      const at = a.updatedAt ? new Date(a.updatedAt).getTime() : 0
      const bt = b.updatedAt ? new Date(b.updatedAt).getTime() : 0
      const av = Number.isNaN(at) ? 0 : at
      const bv = Number.isNaN(bt) ? 0 : bt
      if (av !== bv) return (av - bv) * dirMul
      return a.name.localeCompare(b.name) * dirMul
    }
    return a.name.localeCompare(b.name) * dirMul
  })

  const toggleViewMode = () => setViewMode(v => (v === 'list' ? 'grid' : 'list'))

  if (filesMode === 'audit') {
    return <LibraryAuditPanel onBack={() => setFilesMode('browse')} />
  }

  return (
    <div className="space-y-4">
      {/* OpenList-style Header & Breadcrumb */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <nav aria-label="文件路径" className="flex min-w-0 flex-1 flex-wrap items-center gap-1 text-[15px]">
          <button
            type="button"
            onClick={goHome}
            className={cn(
              'inline-flex shrink-0 items-center gap-1.5 whitespace-nowrap rounded-lg px-2 py-1 transition-colors hover:bg-subtle',
              isHome ? 'font-semibold text-foreground' : 'text-muted-foreground hover:text-foreground',
            )}
          >
            <IconHomeFilled className="h-[18px] w-[18px] shrink-0 primary-text" />
            <span>首页</span>
          </button>
          {!isHome && (
            <>
              <span className="select-none px-0.5 text-muted-foreground/45">/</span>
              <button
                type="button"
                onClick={() => enterDir([])}
                className={cn(
                  'min-w-0 break-all rounded-lg px-2 py-1 text-left transition-colors hover:bg-subtle',
                  pathSegs.length === 0 ? 'font-semibold text-foreground' : 'text-muted-foreground hover:text-foreground',
                )}
              >
                {curStorageName}
              </button>
              {pathSegs.map((seg, i) => (
                <React.Fragment key={seg + i}>
                  <span className="select-none px-0.5 text-muted-foreground/45">/</span>
                  <button
                    type="button"
                    onClick={() => enterDir(pathSegs.slice(0, i + 1))}
                    className={cn(
                      'min-w-0 break-all rounded-lg px-2 py-1 text-left transition-colors hover:bg-subtle',
                      i === pathSegs.length - 1 ? 'font-semibold text-foreground' : 'text-muted-foreground hover:text-foreground',
                    )}
                  >
                    {seg}
                  </button>
                </React.Fragment>
              ))}
            </>
          )}
        </nav>

        <div className="flex flex-wrap items-center gap-1.5">
          {isHome ? (
            <>
              <KButton
                variant="ghost"
                size="icon"
                disabled={homeRefreshing}
                title="刷新存储状态"
                aria-label="刷新存储状态"
                onClick={() => void handleRefreshHome()}
              >
                <IconRefresh className={cn('h-4 w-4', homeRefreshing && 'animate-spin')} />
              </KButton>
              <KButton
                variant="ghost"
                size="sm"
                onClick={() => setFilesMode('audit')}
              >
                <IconAudit className="h-3.5 w-3.5" /> 媒体库检查
              </KButton>
              <KButton
                variant="ghost"
                size="sm"
                onClick={() => { setRoute('settings'); setSettingsTab('storage') }}
              >
                <IconSettings className="h-3.5 w-3.5" /> 管理存储
              </KButton>
            </>
          ) : (
            <>
              {(() => {
                const curPath = '/' + pathSegs.join('/')
                const matched = tasks
                  .map(t => {
                    const ep = resolveWorkflowEndpoints(t)
                    const base = (ep.srcPath || '/').replace(/\/+$/, '') || '/'
                    return { task: t, ep, base }
                  })
                  .filter(({ ep, base }) => ep.srcStorage === storageId && (base === '/' || curPath === base || curPath.startsWith(base + '/')))
                  .sort((a, b) => {
                    if (a.task.enabled !== b.task.enabled) return a.task.enabled ? -1 : 1
                    return b.base.length - a.base.length
                  })[0]
                return matched ? (
                  <KButton
                    variant="outline"
                    size="sm"
                    disabled={runningDirBusy}
                    onClick={async () => {
                      if (runningDirBusyRef.current) return
                      const sub = curPath.replace((matched.ep.srcPath || '').replace(/\/+$/, ''), '').replace(/^\//, '')
                      runningDirBusyRef.current = true
                      setRunningDirBusy(true)
                      try {
                        const rec = await api.runPipeline(matched.task.id, { subpath: sub })
                        if (!mountedRef.current) return
                        toast.success(
                          rec?.status === 'queued'
                            ? `已将「${matched.task.name}」加入运行队列`
                            : `已运行「${matched.task.name}」当前目录`,
                        )
                      } catch (e: any) { if (mountedRef.current) toast.error(e.message) }
                      finally {
                        runningDirBusyRef.current = false
                        if (mountedRef.current) setRunningDirBusy(false)
                      }
                    }}
                  >
                    {runningDirBusy ? '启动中...' : '运行当前目录'}
                  </KButton>
                ) : null
              })()}
              {(canShareCur || canOfflineCur || canRapidCur) && (
                <DropdownMenu.Root>
                  <DropdownMenu.Trigger asChild>
                    <KButton variant="outline" size="sm">
                      云盘工具 <IconChevronDown className="h-3.5 w-3.5 text-muted-foreground" />
                    </KButton>
                  </DropdownMenu.Trigger>
                  <DropdownMenu.Portal>
                    <DropdownMenu.Content
                      align="end"
                      sideOffset={6}
                      className="anim-popover z-[200] min-w-[148px] rounded-xl border border-border bg-card p-1 text-card-foreground shadow-lg"
                    >
                      {canShareCur && (
                        <DropdownMenu.Item
                          onSelect={() => setShareOpen(true)}
                          className="flex cursor-pointer items-center gap-2 rounded-lg px-2.5 py-2 text-[13px] outline-none transition-colors hover:bg-muted data-[highlighted]:bg-muted"
                        >
                          <IconShare className="h-3.5 w-3.5 text-muted-foreground" /> 分享转存
                        </DropdownMenu.Item>
                      )}
                      {canOfflineCur && (
                        <DropdownMenu.Item
                          onSelect={() => setOfflineOpen(true)}
                          className="flex cursor-pointer items-center gap-2 rounded-lg px-2.5 py-2 text-[13px] outline-none transition-colors hover:bg-muted data-[highlighted]:bg-muted"
                        >
                          <IconCloudDownload className="h-3.5 w-3.5 text-muted-foreground" /> 离线下载
                        </DropdownMenu.Item>
                      )}
                      {canRapidCur && (
                        <DropdownMenu.Item
                          onSelect={() => setRapidOpen(true)}
                          className="flex cursor-pointer items-center gap-2 rounded-lg px-2.5 py-2 text-[13px] outline-none transition-colors hover:bg-muted data-[highlighted]:bg-muted"
                        >
                          <IconLink className="h-3.5 w-3.5 text-muted-foreground" /> 秒传工具
                        </DropdownMenu.Item>
                      )}
                    </DropdownMenu.Content>
                  </DropdownMenu.Portal>
                </DropdownMenu.Root>
              )}
              <KButton variant="outline" size="sm" onClick={() => { setMkdirName(''); setMkdirOpen(true) }}>
                <IconPlus className="h-3.5 w-3.5" /> 新建目录
              </KButton>
              <KButton variant="outline" size="sm" disabled={dirLoading || Boolean(dirError)} onClick={openRenameWorkbench}>
                <IconRename className="h-3.5 w-3.5" /> 批量重命名
              </KButton>
              <KButton
                variant="primary"
                size="sm"
                onClick={() =>
                  openNewTask({
                    name: `${pathSegs[pathSegs.length - 1] || curStorageName || '目录'} 入库`,
                    srcStorage: storageId,
                    srcPath: '/' + pathSegs.join('/'),
                  })
                }
              >
                以此新建任务
              </KButton>
              <KButton variant="ghost" size="icon" disabled={dirLoading} title="刷新" aria-label="刷新" onClick={() => { invalidateDirCache(storageId, '/' + pathSegs.join('/')); void reloadLiveDir(true) }}>
                <IconRefresh className={cn('h-4 w-4', dirLoading && 'animate-spin')} />
              </KButton>
              <KButton
                variant="ghost"
                size="icon"
                title="复制路径"
                aria-label="复制路径"
                onClick={() => void copyText('/' + pathSegs.join('/'), '已复制当前路径')}
              >
                <IconCopy className="h-4 w-4" />
              </KButton>
            </>
          )}
          <button
            type="button"
            onClick={toggleViewMode}
            title={viewMode === 'list' ? '切换到网格视图' : '切换到列表视图'}
            aria-label={viewMode === 'list' ? '切换到网格视图' : '切换到列表视图'}
            className="grid h-9 w-9 shrink-0 place-items-center rounded-[10px] bg-primary-soft primary-text transition-colors hover:bg-primary/20 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/45"
          >
            {viewMode === 'list' ? <IconList className="h-[18px] w-[18px]" /> : <IconLayoutGrid className="h-[18px] w-[18px]" />}
          </button>
        </div>
      </div>

      {/* Directory Filter Bar (shown only inside a storage) */}
      {!isHome && (
        <div className="flex flex-wrap items-center gap-2">
          <div className="relative min-w-[180px] flex-1 max-w-md">
            <IconSearch className="pointer-events-none absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-muted-foreground/70" />
            <KInput aria-label="筛选文件" value={search} onChange={e => setSearch(e.target.value)} placeholder="筛选文件..." className="pl-9" />
          </div>
          <div className="w-24">
            <KSelect
              aria-label="按文件类型筛选"
              value={typeFilter}
              onValueChange={setTypeFilter}
              options={[
                { value: 'all', label: '全部' },
                { value: 'folder', label: '文件夹' },
                { value: 'video', label: '视频' },
                { value: 'sub', label: '字幕' },
              ]}
            />
          </div>
          <span className="ml-auto text-[12.5px] text-muted-foreground num">
            共 {rawItems.length} 项{items.length !== rawItems.length ? ` · 筛选 ${items.length} 项` : ''}
          </span>
        </div>
      )}

      {/* Main Card: OpenList Home Storages or Storage Directory */}
      <div className="soft-card overflow-hidden">
        {isHome ? (
          sortedStorages.length === 0 ? (
            <div className="flex flex-col items-center gap-3 py-16 text-center text-[13.5px] text-muted-foreground">
              <IconFolderFilled className="h-11 w-11 text-[hsl(var(--primary)/0.45)]" />
              <span>暂未添加任何存储连接</span>
              <KButton variant="primary" size="sm" onClick={() => { setRoute('settings'); setSettingsTab('storage') }}>
                <IconPlus className="h-3.5 w-3.5" /> 添加存储连接
              </KButton>
            </div>
          ) : viewMode === 'list' ? (
            <div>
              <div className="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-3 border-b border-border/65 bg-subtle/60 px-4 py-2.5 text-[12.5px] font-medium text-muted-foreground sm:grid-cols-[minmax(0,1fr)_268px_190px_36px] sm:px-5">
                <button type="button" onClick={() => toggleSort('name')} className="inline-flex items-center gap-1 justify-self-start text-left transition-colors hover:text-foreground">
                  名称 {sortBy === 'name' ? (sortDir === 'asc' ? <IconArrowUp className="h-3 w-3" /> : <IconArrowDown className="h-3 w-3" />) : null}
                </button>
                <button type="button" onClick={() => toggleSort('size')} className="inline-flex items-center justify-end gap-1 justify-self-end text-right transition-colors hover:text-foreground">
                  大小 {sortBy === 'size' ? (sortDir === 'asc' ? <IconArrowUp className="h-3 w-3" /> : <IconArrowDown className="h-3 w-3" />) : null}
                </button>
                <button type="button" onClick={() => toggleSort('mtime')} className="hidden items-center justify-end gap-1 justify-self-end text-right transition-colors hover:text-foreground sm:inline-flex">
                  修改时间 {sortBy === 'mtime' ? (sortDir === 'asc' ? <IconArrowUp className="h-3 w-3" /> : <IconArrowDown className="h-3 w-3" />) : null}
                </button>
                <span className="hidden sm:block" />
              </div>
              <div className="divide-y divide-border/50">
                {sortedStorages.map(s => {
                  const pct = Math.max(s.usedPct > 0 ? 4 : 0, Math.min(100, s.usedPct || 0))
                  const showBar = hasQuotaBar(s)
                  return (
                    <div
                      key={s.id}
                      className="group relative grid grid-cols-[minmax(0,1fr)_auto] items-center gap-3 px-4 py-3.5 transition-colors hover:bg-primary-soft/30 sm:grid-cols-[minmax(0,1fr)_268px_190px_36px] sm:px-5"
                    >
                      <button
                        type="button"
                        aria-label={`打开存储 ${s.name}`}
                        onClick={() => enterStorage(s.id)}
                        className="absolute inset-0 z-0 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring/45"
                      />
                      <div className="pointer-events-none relative z-[1] flex min-w-0 items-center gap-3">
                        <span className={cn('grid h-7 w-7 shrink-0 place-items-center rounded-[8px] shadow-[0_1px_2px_rgba(15,23,42,0.12)]', storageTileClass(s.type))}>
                          <IconFolderFilled className="h-4 w-4" />
                        </span>
                        <span className="truncate text-[14.5px] font-medium text-foreground">{s.name}</span>
                        {s.status === 'offline' && (
                          <span className="shrink-0 rounded-full bg-destructive/10 px-1.5 py-0.5 text-[11px] font-medium destructive-text">离线</span>
                        )}
                        {s.status === 'limited' && (
                          <span className="shrink-0 rounded-full bg-warning/15 px-1.5 py-0.5 text-[11px] font-medium warning-text">限速</span>
                        )}
                      </div>
                      <div className="pointer-events-none relative z-[1] flex justify-end">
                        {showBar ? (
                          <div className="flex items-center justify-end gap-3 sm:w-full" title={s.usedLabel}>
                            <div
                              data-storage-quota-bar="true"
                              className="hidden h-[5px] w-24 shrink-0 overflow-hidden rounded-full bg-border/80 sm:block"
                            >
                              <div
                                className={cn(
                                  'h-full rounded-full transition-all duration-300',
                                  s.usedPct >= 90
                                    ? 'bg-destructive'
                                    : s.usedPct >= 80
                                      ? 'bg-[hsl(var(--warning))]'
                                      : 'bg-primary',
                                )}
                                style={{ width: `${pct}%` }}
                              />
                            </div>
                            <span
                              data-storage-quota-label="true"
                              className="whitespace-nowrap text-right text-[12.5px] font-medium text-foreground/85 tabular-nums num sm:w-[144px] sm:shrink-0"
                            >
                              {s.usedLabel}
                            </span>
                          </div>
                        ) : (
                          <span className="whitespace-nowrap text-right text-[12.5px] text-muted-foreground tabular-nums num sm:w-[144px] sm:shrink-0">
                            {s.usedLabel || '-'}
                          </span>
                        )}
                      </div>
                      <span className="pointer-events-none relative z-[1] hidden whitespace-nowrap text-right text-[13px] text-muted-foreground num sm:block">
                        {formatFileTime(s.updatedAt)}
                      </span>
                      <div className="relative z-10 hidden justify-end sm:flex">
                        <KButton
                          variant="ghost"
                          size="icon"
                          title={`编辑 ${s.name}`}
                          aria-label={`编辑存储 ${s.name}`}
                          className="h-7 w-7 opacity-0 transition-opacity group-hover:opacity-100 focus:opacity-100"
                          onClick={e => {
                            e.stopPropagation()
                            openEditStorage(s)
                          }}
                        >
                          <IconSettings className="h-3.5 w-3.5" />
                        </KButton>
                      </div>
                    </div>
                  )
                })}
              </div>
            </div>
          ) : (
            <div className="grid grid-cols-2 gap-3.5 p-5 sm:grid-cols-3 md:grid-cols-4">
              {sortedStorages.map(s => {
                const pct = Math.max(s.usedPct > 0 ? 4 : 0, Math.min(100, s.usedPct || 0))
                const showBar = hasQuotaBar(s)
                return (
                  <div
                    key={s.id}
                    className="group relative flex flex-col items-center gap-2 rounded-2xl border border-transparent p-4 text-center transition-colors hover:border-border/70 hover:bg-primary-soft/30"
                  >
                    <button
                      type="button"
                      aria-label={`打开存储 ${s.name}`}
                      onClick={() => enterStorage(s.id)}
                      className="absolute inset-0 z-0 rounded-2xl focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/45"
                    />
                    <span className={cn('pointer-events-none relative z-[1] grid h-11 w-11 place-items-center rounded-[13px] shadow-[0_2px_6px_rgba(15,23,42,0.12)]', storageTileClass(s.type))}>
                      <IconFolderFilled className="h-6 w-6" />
                    </span>
                    <div className="pointer-events-none relative z-[1] flex max-w-full items-center gap-1.5">
                      <span className="truncate text-[14px] font-medium text-foreground">{s.name}</span>
                      {s.status === 'offline' && (
                        <span className="shrink-0 rounded-full bg-destructive/10 px-1.5 py-0.5 text-[10.5px] font-medium destructive-text">离线</span>
                      )}
                      {s.status === 'limited' && (
                        <span className="shrink-0 rounded-full bg-[hsl(var(--warning-soft))] px-1.5 py-0.5 text-[10.5px] font-medium warning-text">限速</span>
                      )}
                    </div>
                    <div className="pointer-events-none relative z-[1] flex min-h-[34px] w-full flex-col items-center justify-center px-1">
                      {showBar ? (
                        <div className="w-full space-y-1.5" title={s.usedLabel}>
                          <span className="block truncate text-[11.5px] font-medium text-foreground/80 tabular-nums num">
                            {s.usedLabel}
                          </span>
                          <div className="h-[5px] w-full overflow-hidden rounded-full bg-border/80">
                            <div
                              className={cn(
                                'h-full rounded-full transition-all duration-300',
                                s.usedPct >= 90
                                  ? 'bg-destructive'
                                  : s.usedPct >= 80
                                    ? 'bg-[hsl(var(--warning))]'
                                    : 'bg-primary',
                              )}
                              style={{ width: `${pct}%` }}
                            />
                          </div>
                        </div>
                      ) : (
                        <span className="text-[12px] text-muted-foreground tabular-nums num">{s.usedLabel || '-'}</span>
                      )}
                    </div>
                    <span className="pointer-events-none relative z-[1] whitespace-nowrap text-[11.5px] text-muted-foreground num">
                      {formatFileTime(s.updatedAt)}
                    </span>
                  </div>
                )
              })}
            </div>
          )
        ) : dirLoading ? (
          <div className="py-14 text-center text-[13px] text-muted-foreground">正在读取目录...</div>
        ) : dirError ? (
          <div className="flex flex-col items-center gap-3 py-14 text-center">
            <div className="text-[13.5px] font-medium destructive-text">读取目录失败：{dirError}</div>
            <div className="flex flex-wrap justify-center gap-2">
              <KButton variant="outline" size="sm" onClick={() => { invalidateDirCache(storageId, '/' + pathSegs.join('/')); void reloadLiveDir(true) }}>重新加载</KButton>
              {pathSegs.length > 0 && (
                <KButton variant="outline" size="sm" onClick={() => enterDir([])}>返回根目录</KButton>
              )}
              <KButton
                variant="ghost"
                size="sm"
                onClick={() => {
                  if (curStorageObj) openEditStorage(curStorageObj)
                  else { setRoute('settings'); setSettingsTab('storage') }
                }}
              >
                编辑存储连接
              </KButton>
            </div>
          </div>
        ) : items.length === 0 ? (
          <div className="flex flex-col items-center gap-2 py-14 text-center text-[13px] text-muted-foreground">
            <IconFolderFilled className="h-9 w-9 text-[hsl(var(--primary)/0.45)]" />
            <span>{search.trim() || typeFilter !== 'all' ? '未找到匹配的文件或目录' : '该目录下暂无文件'}</span>
            {search.trim() || typeFilter !== 'all' ? (
              <KButton variant="outline" size="sm" onClick={() => { setSearch(''); setTypeFilter('all') }}>清空筛选</KButton>
            ) : (
              <KButton variant="outline" size="sm" onClick={() => { setMkdirName(''); setMkdirOpen(true) }}>新建文件夹</KButton>
            )}
          </div>
        ) : viewMode === 'list' ? (
          <div className="max-h-[calc(100vh-250px)] overflow-y-auto">
            <div className="sticky top-0 z-10 grid grid-cols-[24px_30px_minmax(0,1fr)_104px] items-center gap-2.5 border-b border-border/65 bg-subtle px-4 py-2.5 text-[12.5px] font-medium text-muted-foreground sm:grid-cols-[24px_30px_minmax(0,1fr)_96px_172px_104px] sm:gap-3 sm:px-5">
              <KCheckbox
                checked={allVisibleSelected}
                aria-label="全选或取消全选当前列表"
                onCheckedChange={() => {
                  if (allVisibleSelected) setSelected(new Set())
                  else setSelected(new Set(items.map(i => i.id)))
                }}
              />
              <span />
              <button type="button" onClick={() => toggleSort('name')} className="inline-flex items-center gap-1 justify-self-start text-left transition-colors hover:text-foreground">
                名称 {sortBy === 'name' ? (sortDir === 'asc' ? <IconArrowUp className="h-3 w-3" /> : <IconArrowDown className="h-3 w-3" />) : null}
              </button>
              <button type="button" onClick={() => toggleSort('size')} className="hidden items-center justify-end gap-1 justify-self-end text-right transition-colors hover:text-foreground sm:inline-flex">
                大小 {sortBy === 'size' ? (sortDir === 'asc' ? <IconArrowUp className="h-3 w-3" /> : <IconArrowDown className="h-3 w-3" />) : null}
              </button>
              <button type="button" onClick={() => toggleSort('mtime')} className="hidden items-center justify-end gap-1 justify-self-end text-right transition-colors hover:text-foreground sm:inline-flex">
                修改时间 {sortBy === 'mtime' ? (sortDir === 'asc' ? <IconArrowUp className="h-3 w-3" /> : <IconArrowDown className="h-3 w-3" />) : null}
              </button>
              <span />
            </div>
            <div className="divide-y divide-border/45">
              {items.map(f => {
                const checked = selected.has(f.id)
                const sizeText = formatEntrySize(f)
                const timeText = formatFileTime(f.mtime, f.mtimeNs)
                return (
                  <div
                    key={f.id}
                    className={cn(
                      'group grid grid-cols-[24px_30px_minmax(0,1fr)_104px] items-center gap-2.5 px-4 py-3 transition-colors hover:bg-primary-soft/30 sm:grid-cols-[24px_30px_minmax(0,1fr)_96px_172px_104px] sm:gap-3 sm:px-5',
                      checked && 'bg-primary-soft/45',
                    )}
                  >
                    <div className={cn('transition-opacity', !checked && 'opacity-55 group-hover:opacity-100 focus-within:opacity-100')}>
                      <KCheckbox
                        checked={checked}
                        aria-label={`选择 ${f.name}`}
                        onCheckedChange={() =>
                          setSelected(prev => {
                            const n = new Set(prev)
                            if (n.has(f.id)) n.delete(f.id)
                            else n.add(f.id)
                            return n
                          })
                        }
                      />
                    </div>
                    <div className="grid h-7 w-7 place-items-center">
                      {f.isDir ? (
                        <IconFolderFilled className="h-[22px] w-[22px] text-[hsl(var(--primary))]" />
                      ) : f.kind === 'video' ? (
                        <IconVideoFile className="h-[19px] w-[19px] primary-text" />
                      ) : f.kind === 'sub' ? (
                        <IconSubtitle className="h-[19px] w-[19px] text-foreground/70" />
                      ) : (
                        <IconFileText className="h-[19px] w-[19px] text-muted-foreground" />
                      )}
                    </div>
                    <button
                      type="button"
                      onClick={() => {
                        if (f.isDir) {
                          enterDir([...pathSegs, f.name])
                        } else {
                          setSelected(prev => {
                            const n = new Set(prev)
                            if (n.has(f.id)) n.delete(f.id)
                            else n.add(f.id)
                            return n
                          })
                        }
                      }}
                      className="min-w-0 text-left"
                    >
                      <div className={cn('truncate text-[14px] text-foreground', f.isDir ? 'font-medium group-hover:text-[var(--primary-text)]' : 'hover:text-[var(--primary-text)]')}>
                        {f.name}
                      </div>
                      <div className="truncate text-[11.5px] text-muted-foreground num sm:hidden">
                        {sizeText} · {timeText}
                      </div>
                    </button>
                    <span className="hidden whitespace-nowrap text-right text-[13px] text-muted-foreground num sm:block">{sizeText}</span>
                    <span className="hidden whitespace-nowrap text-right text-[13px] text-muted-foreground num sm:block">{timeText}</span>
                    <div className={cn('flex items-center justify-end gap-0.5 sm:opacity-45 sm:transition-opacity sm:group-hover:opacity-100 sm:focus-within:opacity-100', checked && 'invisible pointer-events-none')}>
                      {!f.isDir && (
                        <KButton
                          variant="ghost"
                          size="icon"
                          title="复制 STRM 地址"
                          aria-label={`复制 ${f.name} 的 STRM 地址`}
                          onClick={() => void copyStrmUrl(f)}
                        >
                          <IconLink className="h-3.5 w-3.5" />
                        </KButton>
                      )}
                      <KButton
                        variant="ghost"
                        size="icon"
                        title="重命名"
                        aria-label={`重命名 ${f.name}`}
                        onClick={() => {
                          setSingleRenameTarget(f)
                          setSingleRenameVal(f.name)
                        }}
                      >
                        <IconEdit className="h-3.5 w-3.5" />
                      </KButton>
                      <KButton
                        variant="ghost"
                        size="icon"
                        className="destructive-text"
                        title="删除"
                        aria-label={`删除 ${f.name}`}
                        onClick={() => setSingleDelTarget(f)}
                      >
                        <IconTrash className="h-3.5 w-3.5" />
                      </KButton>
                    </div>
                  </div>
                )
              })}
            </div>
          </div>
        ) : (
          <div className="grid grid-cols-2 gap-3.5 p-5 sm:grid-cols-4">
            {items.map(f => {
              const checked = selected.has(f.id)
              const sizeText = formatEntrySize(f)
              const timeText = formatFileTime(f.mtime, f.mtimeNs)
              return (
                <div
                  key={f.id}
                  className={cn(
                    'relative flex flex-col gap-2 rounded-2xl border bg-subtle/55 p-3 text-left transition-colors hover:border-primary/40 hover:bg-primary-soft/25',
                    checked ? 'border-primary bg-primary-soft/40' : 'border-border/75',
                  )}
                >
                  <button
                    type="button"
                    aria-label={f.isDir ? `打开文件夹 ${f.name}` : `选择文件 ${f.name}`}
                    onClick={() => f.isDir ? enterDir([...pathSegs, f.name]) : setSelected(prev => { const n = new Set(prev); if (n.has(f.id)) n.delete(f.id); else n.add(f.id); return n })}
                    className="absolute inset-0 z-0 rounded-2xl focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/45"
                  />
                  <div className="absolute left-2.5 top-2.5 z-10 rounded bg-card/85 p-0.5 backdrop-blur-sm">
                    <KCheckbox checked={checked} aria-label={`选择 ${f.name}`} onCheckedChange={() => setSelected(prev => { const n = new Set(prev); if (n.has(f.id)) n.delete(f.id); else n.add(f.id); return n })} />
                  </div>
                  <div className="pointer-events-none relative z-[1] grid h-20 place-items-center overflow-hidden rounded-xl bg-card text-muted-foreground">
                    {f.thumbUrl && !brokenThumbs.has(f.thumbUrl) ? (
                      <img
                        src={f.thumbUrl}
                        alt={f.name}
                        onError={() => setBrokenThumbs(prev => new Set(prev).add(f.thumbUrl!))}
                        className="h-full w-full object-cover"
                        loading="lazy"
                      />
                    ) : f.isDir ? (
                      <IconFolderFilled className="h-10 w-10 text-[hsl(var(--primary))]" />
                    ) : f.kind === 'video' ? (
                      <IconVideoFile className="h-7 w-7 primary-text" />
                    ) : f.kind === 'sub' ? (
                      <IconSubtitle className="h-7 w-7 text-foreground/70" />
                    ) : (
                      <IconFileText className="h-7 w-7 text-muted-foreground" />
                    )}
                  </div>
                  <span className="pointer-events-none relative z-[1] truncate text-[13.5px] font-medium text-foreground">{f.name}</span>
                  <span className="pointer-events-none relative z-[1] truncate whitespace-nowrap text-[11.5px] text-muted-foreground num">{sizeText} · {timeText}</span>
                </div>
              )
            })}
          </div>
        )}
      </div>

      {/* Bulk Action Bar with smooth entrance/exit */}
      <AnimatePresence>
        {selected.size > 0 && (
          <motion.div
            initial={{ opacity: 0, y: 12 }}
            animate={{ opacity: 1, y: 0 }}
            exit={{ opacity: 0, y: 12 }}
            transition={{ duration: 0.18, ease: [0.23, 1, 0.32, 1] }}
            className="fixed bottom-[calc(4.5rem+env(safe-area-inset-bottom))] left-1/2 z-40 flex max-w-[calc(100vw-24px)] -translate-x-1/2 flex-wrap items-center justify-center gap-1.5 rounded-2xl border border-border bg-card px-3.5 py-2 shadow-xl sm:flex-nowrap sm:gap-2 sm:rounded-full sm:px-4 sm:py-1.5 sm:whitespace-nowrap md:bottom-6"
          >
            <span className="text-[13px] font-medium primary-text num">已选 {selected.size} 项</span>
            {selected.size === 1 && (() => {
              const one = rawItems.find(f => selected.has(f.id))
              if (!one || one.isDir) return null
              return (
                <KButton
                  variant="ghost"
                  size="sm"
                  onClick={() => void copyStrmUrl(one)}
                >
                  复制 STRM
                </KButton>
              )
            })()}
            {selected.size === 1 && (
              <KButton
                variant="ghost"
                size="sm"
                onClick={() => {
                  const one = rawItems.find(f => selected.has(f.id))
                  if (one) {
                    setSingleRenameTarget(one)
                    setSingleRenameVal(one.name)
                  }
                }}
              >
                重命名
              </KButton>
            )}
            <KButton variant="ghost" size="sm" onClick={openRenameWorkbench}>批量重命名</KButton>
            <KButton
              variant="ghost"
              size="sm"
              onClick={() => {
                setMoveTargetPath('/' + pathSegs.join('/'))
                setMoveOpen(true)
              }}
            >
              移动到
            </KButton>
            <KButton variant="dangerSoft" size="sm" onClick={() => setDelConfirm(true)}>删除</KButton>
            <KButton variant="ghost" size="icon" title="取消全部选择" aria-label="取消全部选择" onClick={() => setSelected(new Set())}>
              <IconClose className="h-3.5 w-3.5" />
            </KButton>
          </motion.div>
        )}
      </AnimatePresence>

      {/* Move to Folder Dialog */}
      <KDialog
        open={moveOpen}
        onOpenChange={v => { if (fsBusy !== 'move') setMoveOpen(v) }}
        title={`移动 ${selected.size} 个项目`}
        className="!w-[min(440px,calc(100vw-24px))]"
        footer={
          <>
            <span />
            <div className="flex gap-2">
              <KButton variant="outline" disabled={fsBusy === 'move'} onClick={() => setMoveOpen(false)}>取消</KButton>
              <KButton variant="primary" disabled={fsBusy === 'move'} onClick={() => void submitMove()}>
                {fsBusy === 'move' ? '移动中...' : '确认移动'}
              </KButton>
            </div>
          </>
        }
      >
        <form
          onSubmit={e => { e.preventDefault(); void submitMove() }}
          className="space-y-3 p-5"
        >
          <div className="space-y-1">
            <label htmlFor="files-move-target" className="text-[12.5px] font-medium text-muted-foreground">
              目标目录路径（当前存储：{storages.find(s => s.id === storageId)?.name || storageId}）
            </label>
            <KPathInput
              id="files-move-target"
              className="font-mono text-[12.5px]"
              value={moveTargetPath}
              onChange={setMoveTargetPath}
              storageId={storageId}
              scene="move"
              extraHints={['/' + pathSegs.join('/')]}
              placeholder="/"
            />
          </div>
        </form>
      </KDialog>

      <KDialog
        open={mkdirOpen}
        onOpenChange={v => {
          if (fsBusy === 'mkdir') return
          setMkdirOpen(v)
          if (!v) setMkdirName('')
        }}
        title="新建文件夹"
        className="!w-[min(400px,calc(100vw-24px))]"
        footer={
          <>
            <span />
            <div className="flex gap-2">
              <KButton variant="outline" disabled={fsBusy === 'mkdir'} onClick={() => { setMkdirOpen(false); setMkdirName('') }}>取消</KButton>
              <KButton variant="primary" disabled={fsBusy === 'mkdir'} onClick={() => void submitMkdir()}>
                {fsBusy === 'mkdir' ? '创建中...' : '创建'}
              </KButton>
            </div>
          </>
        }
      >
        <form onSubmit={e => { e.preventDefault(); void submitMkdir() }} className="px-5 py-5">
          <KInput aria-label="文件夹名称" value={mkdirName} onChange={e => setMkdirName(e.target.value)} placeholder="输入文件夹名称（按回车创建）" autoFocus />
        </form>
      </KDialog>

      <KDialog
        open={Boolean(singleRenameTarget)}
        onOpenChange={v => {
          if (fsBusy === 'rename') return
          if (!v) {
            setSingleRenameTarget(null)
            setSingleRenameVal('')
          }
        }}
        title={singleRenameTarget?.isDir ? '重命名文件夹' : '重命名文件'}
        className="!w-[min(420px,calc(100vw-24px))]"
        footer={
          <>
            <span />
            <div className="flex gap-2">
              <KButton variant="outline" disabled={fsBusy === 'rename'} onClick={() => { setSingleRenameTarget(null); setSingleRenameVal('') }}>取消</KButton>
              <KButton variant="primary" disabled={fsBusy === 'rename'} onClick={() => void submitSingleRename()}>
                {fsBusy === 'rename' ? '保存中...' : '确认重命名'}
              </KButton>
            </div>
          </>
        }
      >
        <form onSubmit={e => { e.preventDefault(); void submitSingleRename() }} className="space-y-2 p-5">
          <div className="min-w-0 break-all font-mono text-[12px] text-muted-foreground">原名称：{singleRenameTarget?.name}</div>
          <KInput aria-label="新名称" value={singleRenameVal} onChange={e => setSingleRenameVal(e.target.value)} placeholder="输入新名称（按回车确认）" autoFocus />
        </form>
      </KDialog>

      <ShareTransferDialog
        open={shareOpen}
        onOpenChange={setShareOpen}
        storageId={storageId}
        storageName={curStorageObj?.name || ''}
        pathSegs={pathSegs}
        onTransferred={() => void reloadLiveDir()}
        onPostJobStarted={job => {
          setActivePostJob(job)
          setPostDialogOpen(true)
        }}
      />

      <OfflineDownloadDialog
        open={offlineOpen}
        onOpenChange={setOfflineOpen}
        storageId={storageId}
        storageName={curStorageObj?.name || ''}
        pathSegs={pathSegs}
        canOffline={canOfflineCur}
        onPostJobStarted={job => {
          setActivePostJob(job)
          setPostDialogOpen(true)
        }}
      />

      <CloudPostProgressDialog
        open={postDialogOpen}
        onOpenChange={setPostDialogOpen}
        job={activePostJob}
        onFinished={() => void reloadLiveDir()}
      />

      <RapidToolDialog
        open={rapidOpen}
        onOpenChange={setRapidOpen}
        storageId={storageId}
        storageName={curStorageObj?.name || ''}
        pathSegs={pathSegs}
        canRapidUpload={Boolean(curCaps?.canRapidUpload)}
        localStorages={localStorages}
        selectedPaths={items.filter(f => selected.has(f.id)).map(f => f.path || '/' + [...pathSegs, f.name].join('/'))}
        onChanged={() => void reloadLiveDir()}
      />

      <ConfirmModal
        open={Boolean(singleDelTarget)}
        title="确认删除"
        desc={`将删除「${singleDelTarget?.name || ''}」，请确认影响范围后再执行。`}
        confirmText="确认删除"
        danger
        onCancel={() => { if (fsBusy !== 'delete') setSingleDelTarget(null) }}
        onConfirm={async () => {
          if (!singleDelTarget || fsBusyRef.current === 'delete') return
          const actionLoc = curLocationRef.current
          const opTok = ++fsOpSeqRef.current
          fsBusyRef.current = 'delete'
          setFsBusy('delete')
          try {
            const targetPath = singleDelTarget.path || '/' + [...pathSegs, singleDelTarget.name].join('/')
            await api.removeFiles(storageId, [targetPath])
            invalidateDirCache(storageId)
            if (mountedRef.current && curLocationRef.current === actionLoc) {
              void reloadLiveDirRef.current(true)
              setSelected(prev => {
                const next = new Set(prev)
                next.delete(singleDelTarget.id)
                return next
              })
              setSingleDelTarget(null)
            }
            toast.success(`已删除「${singleDelTarget.name}」`)
          } catch (e: any) {
            if (mountedRef.current) toast.error(`删除失败：${e.message}`)
          } finally {
            if (fsOpSeqRef.current === opTok) {
              fsBusyRef.current = ''
              if (mountedRef.current) setFsBusy('')
            }
          }
        }}
      />

      <ConfirmModal
        open={delConfirm}
        title="确认安全删除"
        desc={`将删除选中的 ${selected.size} 个文件/文件夹。请确认影响范围后再执行。`}
        confirmText={`删除 ${selected.size} 项`}
        danger
        onCancel={() => { if (fsBusy !== 'delete') setDelConfirm(false) }}
        onConfirm={async () => {
          if (fsBusyRef.current === 'delete') return
          const chosen = items.filter(f => selected.has(f.id))
          if (chosen.length === 0) {
            setDelConfirm(false)
            return
          }
          const actionLoc = curLocationRef.current
          const opTok = ++fsOpSeqRef.current
          fsBusyRef.current = 'delete'
          setFsBusy('delete')
          try {
            const paths = chosen.map(f => f.path || '/' + [...pathSegs, f.name].join('/'))
            await api.removeFiles(storageId, paths)
            invalidateDirCache(storageId)
            if (mountedRef.current && curLocationRef.current === actionLoc) {
              void reloadLiveDirRef.current(true)
              setSelected(new Set())
              setDelConfirm(false)
            }
            toast.success(`已删除 ${paths.length} 项`)
          } catch (e: any) {
            if (mountedRef.current) toast.error(`删除失败：${e.message}`)
          } finally {
            if (fsOpSeqRef.current === opTok) {
              fsBusyRef.current = ''
              if (mountedRef.current) setFsBusy('')
            }
          }
        }}
      />
    </div>
  )
}
