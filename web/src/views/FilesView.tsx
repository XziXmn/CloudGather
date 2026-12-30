import React, { useState } from 'react'
import { AnimatePresence, motion } from 'framer-motion'
import {
  IconArrowDown,
  IconArrowLeft,
  IconArrowUp,
  IconChevronRight,
  IconClose,
  IconCloudDownload,
  IconCopy,
  IconCornerDownRight,
  IconEdit,
  IconFiles,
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
import {
  api,
  type MediaIdentifyResult,
  type RapidUploadLocalResult,
  type StorageOfflineTask,
  type StorageShareEntry,
} from '@/lib/api'
import { copyText, storageTileClass } from '@/lib/utils'
import {
  ConfirmModal,
  KButton,
  KCheckbox,
  KDialog,
  KInput,
  KPathInput,
  KProgress,
  KSelect,
  KSwitch,
  KTabs,
  StatusText,
  SwitchRow,
} from '@/components/kit/KitPrimitives'
import { posterProxyUrl } from './subscriptions/constants'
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

export function FilesView() {
  const {
    storages,
    storageCapabilities,
    tasks,
    filesTree,
    setFilesTree,
    addAudit,
    openNewTask,
    openEditStorage,
    refreshBootstrap,
    mediaWarp,
    backendOnline,
    setRoute,
    setSettingsTab,
    setPluginsTab,
    setOpenPluginId,
  } = useApp()

  const savedBrowse = (() => {
    try { return JSON.parse(localStorage.getItem('cirro_browser_state') || '{}') } catch { return {} }
  })()

  const initStorageId = savedBrowse.v === 2 && typeof savedBrowse.storageId === 'string' ? savedBrowse.storageId : ''
  const initPathSegs = savedBrowse.v === 2 && Array.isArray(savedBrowse.pathSegs) ? savedBrowse.pathSegs : []

  const [storageId, setStorageId] = useState<string>(initStorageId)
  const [pathSegs, setPathSegs] = useState<string[]>(initPathSegs)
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
  const [mkdirOpen, setMkdirOpen] = useState(false)
  const [mkdirName, setMkdirName] = useState('')
  const [singleRenameTarget, setSingleRenameTarget] = useState<FileEntry | null>(null)
  const [singleRenameVal, setSingleRenameVal] = useState('')
  const [moveOpen, setMoveOpen] = useState(false)
  const [moveTargetStorage, setMoveTargetStorage] = useState(initStorageId)
  const [moveTargetPath, setMoveTargetPath] = useState('/影视库/新归档')
  const [delConfirm, setDelConfirm] = useState(false)
  const [fsBusy, setFsBusy] = useState<'' | 'mkdir' | 'rename' | 'move' | 'delete'>('')
  const [runningDirBusy, setRunningDirBusy] = useState(false)

  // Cloud Offline Download Dialog
  const [offlineOpen, setOfflineOpen] = useState(false)
  const [offlineTab, setOfflineTab] = useState<'new' | 'list'>('new')
  const [offlineUrl, setOfflineUrl] = useState('')
  const [offlineResolvedUrl, setOfflineResolvedUrl] = useState('')
  const [offlineName, setOfflineName] = useState('')
  const [offlineResolved, setOfflineResolved] = useState<Array<{ index: number; name: string; sizeBytes: number }>>([])
  const [offlineSelectedIdx, setOfflineSelectedIdx] = useState<Set<number>>(new Set())
  const [offlineTasks, setOfflineTasks] = useState<StorageOfflineTask[]>([])
  const [offlinePage, setOfflinePage] = useState(1)
  const [offlineHasMore, setOfflineHasMore] = useState(false)
  const [offlineDeleteTarget, setOfflineDeleteTarget] = useState<StorageOfflineTask | null>(null)
  const [offlineDeleteFiles, setOfflineDeleteFiles] = useState(false)
  const [offlineBusy, setOfflineBusy] = useState(false)
  const [offlineListLoading, setOfflineListLoading] = useState(false)
  const [offlineWriting, setOfflineWriting] = useState(false)

  // Cloud Share Transfer Dialog
  const [shareOpen, setShareOpen] = useState(false)
  const [shareUrl, setShareUrl] = useState('')
  const [sharePassCode, setSharePassCode] = useState('')
  const [shareParsedUrl, setShareParsedUrl] = useState('')
  const [shareParsedPassCode, setShareParsedPassCode] = useState('')
  const [shareEntries, setShareEntries] = useState<StorageShareEntry[]>([])
  const [sharePathStack, setSharePathStack] = useState<Array<{ id: string; name: string }>>([])
  const [shareSelected, setShareSelected] = useState<Set<string>>(new Set())
  const [shareTruncated, setShareTruncated] = useState(false)
  const [shareBusy, setShareBusy] = useState(false)
  const [shareWriting, setShareWriting] = useState(false)

  // Single-row quick delete confirm
  const [singleDelTarget, setSingleDelTarget] = useState<FileEntry | null>(null)

  // Rapid Upload (.cas / Hash Link / Local Upload) Dialog
  const [rapidOpen, setRapidOpen] = useState(false)
  const [rapidTab, setRapidTab] = useState<'import' | 'export' | 'upload'>('import')
  const [rapidManifest, setRapidManifest] = useState('')
  const [rapidResults, setRapidResults] = useState<Array<{ name: string; dstDir: string; matched: boolean; skipped?: boolean; fileId?: string; error?: string }>>([])
  const [rapidExportCas, setRapidExportCas] = useState('')
  const [rapidExportLines, setRapidExportLines] = useState('')
  const [rapidExportTruncated, setRapidExportTruncated] = useState(false)
  const [rapidSrcStorageId, setRapidSrcStorageId] = useState('')
  const [rapidSrcPath, setRapidSrcPath] = useState('')
  const [rapidAllowRealUpload, setRapidAllowRealUpload] = useState(false)
  const [rapidUploadResult, setRapidUploadResult] = useState<RapidUploadLocalResult | null>(null)
  const [rapidBusy, setRapidBusy] = useState(false)
  const [rapidWriting, setRapidWriting] = useState(false)

  const isHome = !storageId
  const curStorageObj = storages.find(s => s.id === storageId)
  const curCaps = storageCapabilities[storageId]
  const canShareCur = Boolean(curCaps?.canShare)
  const canOfflineCur = Boolean(curCaps?.canOffline)
  const canRapidCur = Boolean(curCaps?.canRapidUpload || curStorageObj?.type === 'local')
  const localStorages = React.useMemo(() => storages.filter(s => s.type === 'local'), [storages])

  const isVideoName = (name: string) => /\.(mkv|mp4|mov|avi|ts|m2ts|iso|flv|wmv|webm|rmvb)$/i.test(name)

  const storageSeqRef = React.useRef(0)
  const offlineLenRef = React.useRef(0)
  offlineLenRef.current = offlineTasks.length
  const offlinePageRef = React.useRef(1)
  offlinePageRef.current = offlinePage
  const offlineOpenGenRef = React.useRef(0)
  const offlineActionReqRef = React.useRef(0)
  const offlineWriteCountRef = React.useRef(0)
  const shareWriteCountRef = React.useRef(0)
  const rapidReqRef = React.useRef(0)

  const beginOfflineWrite = React.useCallback(() => {
    offlineWriteCountRef.current += 1
    setOfflineWriting(true)
    setOfflineBusy(true)
  }, [])

  const endOfflineWrite = React.useCallback(() => {
    offlineWriteCountRef.current = Math.max(0, offlineWriteCountRef.current - 1)
    if (offlineWriteCountRef.current === 0) {
      setOfflineWriting(false)
      setOfflineBusy(false)
    }
  }, [])

  const refreshOfflineTasks = React.useCallback(async (page = 1, append = false, silent = false) => {
    if (!backendOnline || !canOfflineCur) return
    const PAGE_SIZE = 50
    const seq = storageSeqRef.current
    const openGen = offlineOpenGenRef.current
    const reqStorageId = storageId
    if (!silent) setOfflineListLoading(true)
    try {
      const res = await api.listStorageOfflineTasks(reqStorageId, page, PAGE_SIZE)
      if (storageSeqRef.current !== seq || offlineOpenGenRef.current !== openGen) return
      const incoming = res.tasks || []
      const keepPagination = silent && !append && (offlinePageRef.current > 1 || offlineLenRef.current > PAGE_SIZE)
      setOfflineTasks(prev => {
        if (!append && !keepPagination) return incoming
        if (!append) {
          // Keep tail pages and pagination state intact when polling page 1 after loading more.
          const map = new Map(incoming.map(x => [x.taskId, x]))
          const merged = prev.map(x => map.get(x.taskId) || x)
          const seen = new Set(merged.map(x => x.taskId))
          return [...incoming.filter(x => !seen.has(x.taskId)), ...merged]
        }
        const seen = new Set(prev.map(x => x.taskId))
        return [...prev, ...incoming.filter(x => !seen.has(x.taskId))]
      })
      if (!keepPagination) {
        setOfflinePage(res.page || page)
        setOfflineHasMore(Boolean(res.hasMore))
      }
    } catch (e: any) {
      if (storageSeqRef.current === seq && offlineOpenGenRef.current === openGen && !silent) toast.error(`读取离线任务失败：${e.message}`)
    } finally {
      if (storageSeqRef.current === seq && offlineOpenGenRef.current === openGen && !silent) {
        setOfflineListLoading(false)
      }
    }
  }, [backendOnline, canOfflineCur, storageId])

  const closeOfflineModal = (force = false) => {
    if (!force && offlineWriting) return
    offlineOpenGenRef.current += 1
    offlineActionReqRef.current += 1
    offlineWriteCountRef.current = 0
    setOfflineBusy(false)
    setOfflineListLoading(false)
    setOfflineWriting(false)
    setOfflineDeleteTarget(null)
    setOfflineOpen(false)
  }

  const closeRapidModal = (force = false) => {
    if (!force && rapidWriting) return
    rapidReqRef.current += 1
    setRapidBusy(false)
    setRapidWriting(false)
    setRapidOpen(false)
  }

  const resetShareParsed = () => {
    shareReqRef.current += 1
    setShareBusy(false)
    setShareEntries([])
    setSharePathStack([])
    setShareSelected(new Set())
    setShareTruncated(false)
    setShareParsedUrl('')
    setShareParsedPassCode('')
  }

  const closeShareModal = (force = false) => {
    if (!force && shareWriting) return
    shareReqRef.current += 1
    setShareBusy(false)
    setShareWriting(false)
    setShareOpen(false)
  }

  const loadShareDir = async (parentId = '', nextStack?: Array<{ id: string; name: string }>) => {
    const trimmedUrl = shareUrl.trim()
    const trimmedPass = sharePassCode.trim()
    if (!trimmedUrl) {
      toast.warning('请先填写分享链接')
      return
    }
    const seq = storageSeqRef.current
    const reqId = ++shareReqRef.current
    setShareBusy(true)
    try {
      const res = await api.listStorageShare(storageId, {
        url: trimmedUrl,
        passCode: trimmedPass || undefined,
        parentId: parentId || undefined,
        maxDepth: 1,
        maxItems: 200,
      })
      if (storageSeqRef.current !== seq || shareReqRef.current !== reqId) return
      setShareParsedUrl(trimmedUrl)
      setShareParsedPassCode(trimmedPass)
      setShareEntries(res.entries || [])
      setShareTruncated(Boolean(res.truncated))
      setShareSelected(new Set())
      if (nextStack !== undefined) setSharePathStack(nextStack)
    } catch (e: any) {
      if (storageSeqRef.current === seq && shareReqRef.current === reqId) toast.error(`解析分享失败：${e.message}`)
    } finally {
      if (storageSeqRef.current === seq && shareReqRef.current === reqId) setShareBusy(false)
    }
  }
  const listReqRef = React.useRef(0)
  const previewReqRef = React.useRef(0)
  const identifyReqRef = React.useRef(0)
  const shareReqRef = React.useRef(0)

  // Persist browser state across refreshes (OpenList virtual root v2)
  React.useEffect(() => {
    try {
      localStorage.setItem('cirro_browser_state', JSON.stringify({ v: 2, storageId, pathSegs, sortBy, viewMode }))
    } catch { /* ignore */ }
  }, [storageId, pathSegs, sortBy, viewMode])

  // Return to Home if the active storage was removed
  React.useEffect(() => {
    if (storageId && storages.length > 0 && !storages.some(s => s.id === storageId)) {
      setStorageId('')
      setPathSegs([])
      setSelected(new Set())
      setMoveTargetStorage('')
    }
  }, [storages, storageId])

  React.useEffect(() => {
    storageSeqRef.current += 1
    shareReqRef.current += 1
    offlineOpenGenRef.current += 1
    offlineActionReqRef.current += 1
    rapidReqRef.current += 1
    setMoveTargetStorage(storageId)
    setLiveEntries(null)
    setDirError('')
    shareWriteCountRef.current = 0
    offlineWriteCountRef.current = 0
    setOfflineOpen(false)
    setShareOpen(false)
    setRapidOpen(false)
    setRenameOpen(false)
    setMkdirOpen(false)
    setMoveOpen(false)
    setDelConfirm(false)
    setSingleDelTarget(null)
    setSingleRenameTarget(null)
    setShareBusy(false)
    setShareWriting(false)
    setOfflineBusy(false)
    setOfflineListLoading(false)
    setOfflineWriting(false)
    setRapidBusy(false)
    setRapidWriting(false)
    setOfflineDeleteTarget(null)
    // Clear stale cloud modal state whenever switching storage.
    setOfflineUrl('')
    setOfflineResolvedUrl('')
    setOfflineName('')
    setOfflineResolved([])
    setOfflineSelectedIdx(new Set())
    setOfflineTasks([])
    setOfflinePage(1)
    setOfflineHasMore(false)
    setShareUrl('')
    setSharePassCode('')
    setShareParsedUrl('')
    setShareParsedPassCode('')
    setShareEntries([])
    setSharePathStack([])
    setShareSelected(new Set())
    setShareTruncated(false)
    setRapidManifest('')
    setRapidResults([])
    setRapidExportCas('')
    setRapidExportLines('')
    setRapidExportTruncated(false)
    setRapidUploadResult(null)
  }, [storageId])

  React.useEffect(() => {
    setRapidExportCas('')
    setRapidExportLines('')
    setRapidExportTruncated(false)
  }, [pathSegs])

  React.useEffect(() => {
    if (localStorages.length > 0 && !localStorages.some(s => s.id === rapidSrcStorageId)) {
      setRapidSrcStorageId(localStorages[0].id)
    }
  }, [localStorages, rapidSrcStorageId])

  const hasActiveOffline = React.useMemo(
    () => offlineTasks.some(tk => tk.status === 'pending' || tk.status === 'running'),
    [offlineTasks],
  )
  const refreshOfflineRef = React.useRef(refreshOfflineTasks)
  refreshOfflineRef.current = refreshOfflineTasks

  // Auto-poll active offline download jobs every 5s while viewing the list tab.
  React.useEffect(() => {
    if (!offlineOpen || offlineTab !== 'list' || !backendOnline || !canOfflineCur || !hasActiveOffline) return
    const timer = window.setInterval(() => {
      void refreshOfflineRef.current(1, false, true)
    }, 5000)
    return () => window.clearInterval(timer)
  }, [offlineOpen, offlineTab, backendOnline, canOfflineCur, hasActiveOffline])

  const enterDir = React.useCallback((nextSegs: string[]) => {
    setPathSegs(nextSegs)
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

  const reloadLiveDir = React.useCallback((): Promise<void> => {
    if (!storageId) {
      listReqRef.current += 1
      setLiveEntries(null)
      setDirLoading(false)
      setDirError('')
      return Promise.resolve()
    }
    if (!backendOnline || !storages.some(s => s.id === storageId)) return Promise.resolve()
    const reqId = ++listReqRef.current
    const p = '/' + pathSegs.join('/')
    setDirLoading(true)
    setDirError('')
    return api.listFiles(storageId, p)
      .then(list => {
        if (listReqRef.current !== reqId) return
        const nextList = list || []
        setLiveEntries(nextList)
        const validIds = new Set(nextList.map(x => x.id))
        setSelected(prev => {
          const filtered = new Set([...prev].filter(id => validIds.has(id)))
          return filtered.size === prev.size ? prev : filtered
        })
      })
      .catch((e: any) => {
        if (listReqRef.current !== reqId) return
        setLiveEntries([])
        setDirError(e?.message || '读取目录失败')
      })
      .finally(() => {
        if (listReqRef.current === reqId) setDirLoading(false)
      })
  }, [backendOnline, storageId, storages, pathSegs])

  const reloadLiveDirRef = React.useRef(reloadLiveDir)
  reloadLiveDirRef.current = reloadLiveDir
  const curLocationRef = React.useRef(`${storageId}:${pathSegs.join('/')}`)
  curLocationRef.current = `${storageId}:${pathSegs.join('/')}`

  React.useEffect(() => {
    void reloadLiveDir()
  }, [reloadLiveDir])

  // Batch Rename Workbench
  const [renameOpen, setRenameOpen] = useState(false)
  const [rnMode, setRnMode] = useState('meta')
  const [rnSource, setRnSource] = useState('tmdb')
  const [rnLang, setRnLang] = useState('zh-CN')
  const [rnTemplate, setRnTemplate] = useState('{title}{ (,year,)} - S{season:2}E{episode:2}')
  const [rnRegexFind, setRnRegexFind] = useState('\\[.*?\\]\\s*')
  const [rnRegexRep, setRnRegexRep] = useState('')
  const [rnPrefix, setRnPrefix] = useState('')
  const [rnSeqSuffix, setRnSeqSuffix] = useState('')
  const [rnStart, setRnStart] = useState<number | ''>(1)
  const [rnStep, setRnStep] = useState<number | ''>(1)
  const [rnPad, setRnPad] = useState<number | ''>(2)
  const [rnSkipped, setRnSkipped] = useState<Set<string>>(new Set())
  const [idQuery, setIdQuery] = useState('')
  const [idYear, setIdYear] = useState('')
  const [idLoading, setIdLoading] = useState(false)
  const [idSearched, setIdSearched] = useState(false)
  const [idMissingKey, setIdMissingKey] = useState(false)
  const [idResults, setIdResults] = useState<MediaIdentifyResult[]>([])
  const [pickedMeta, setPickedMeta] = useState<MediaIdentifyResult | null>(null)
  const [serverPreview, setServerPreview] = useState<Array<{ id: string; path: string; oldName: string; newName: string; conflict: boolean }> | null>(null)
  const [previewPending, setPreviewPending] = useState(false)
  const [previewError, setPreviewError] = useState('')
  const [applyingRename, setApplyingRename] = useState(false)
  const renameSessionRef = React.useRef(0)

  const openRenameWorkbench = () => {
    renameSessionRef.current += 1
    identifyReqRef.current += 1
    previewReqRef.current += 1
    const allVideos = rawItems.filter(f => !f.isDir && f.kind === 'video')
    if (selected.size > 0 && !allVideos.some(f => selected.has(f.id))) {
      toast.warning('当前勾选项不包含视频文件，已为你切换至本目录全部视频')
    }
    setRnSkipped(new Set())
    setIdQuery('')
    setIdYear('')
    setPickedMeta(null)
    setIdResults([])
    setIdSearched(false)
    setIdMissingKey(false)
    setServerPreview(null)
    setPreviewPending(false)
    setPreviewError('')
    setApplyingRename(false)
    setRenameOpen(true)
  }

  const dirKey = `${storageId}:/${pathSegs.join('/')}`
  const rawItems: FileEntry[] = backendOnline
    ? (liveEntries || [])
    : filesTree[dirKey] || [
        { id: 'fx1', name: '示例影片.2025.2160p.mkv', isDir: false, size: '18.4 GB', mtime: '今天 10:12', kind: 'video' },
        { id: 'fx2', name: '示例影片.zh-Hans.srt', isDir: false, size: '94 KB', mtime: '今天 10:14', kind: 'sub' },
      ]

  const curStorageName = storages.find(s => s.id === storageId)?.name || '存储'

  let regexError = ''
  if (rnMode === 'regex' && rnRegexFind) {
    try { new RegExp(rnRegexFind, 'g') } catch { regexError = '查找规则格式有误，请检查括号或转义符' }
  }

  const getRenameTargets = () => {
    const mul = sortDir === 'asc' ? 1 : -1
    const allVideos = rawItems
      .filter(f => !f.isDir && f.kind === 'video')
      .sort((a, b) => {
        if (sortBy === 'size') return ((a.sizeBytes ?? 0) - (b.sizeBytes ?? 0)) * mul
        if (sortBy === 'mtime') return (((a.mtimeNs ?? 0) - (b.mtimeNs ?? 0)) || a.mtime.localeCompare(b.mtime)) * mul
        return a.name.localeCompare(b.name) * mul
      })
    if (selected.size > 0) {
      const picked = allVideos.filter(f => selected.has(f.id))
      if (picked.length > 0) return picked
    }
    return allVideos
  }

  const clampNum = (v: number | '', fallback: number, min: number, max: number) =>
    v === '' || !Number.isFinite(Number(v)) ? fallback : Math.max(min, Math.min(max, Math.round(Number(v))))

  const curRenamePayload = () => {
    const videos = getRenameTargets()
    return {
      storageId,
      dirPath: '/' + pathSegs.join('/'),
      mode: rnMode,
      template: rnTemplate,
      regexFind: rnRegexFind,
      regexRep: rnRegexRep,
      seqPrefix: rnPrefix,
      seqSuffix: rnSeqSuffix,
      seqStart: clampNum(rnStart, 1, 0, 99999),
      seqStep: clampNum(rnStep, 1, 1, 100),
      seqPad: clampNum(rnPad, 2, 1, 6),
      pickedTitle: pickedMeta?.title || '',
      pickedOriginalTitle: pickedMeta?.originalTitle || '',
      pickedYear: pickedMeta?.year || '',
      pickedTmdbId: pickedMeta?.tmdbId || 0,
      lang: rnLang,
      skipIds: [...rnSkipped],
      files: videos.map(v => ({ id: v.id, name: v.name, path: v.path || '/' + [...pathSegs, v.name].join('/') })),
    }
  }

  const selectedKey = [...selected].sort().join('|')
  const skipKey = [...rnSkipped].sort().join('|')
  const rawSig = rawItems.map(f => `${f.id}:${f.name}:${f.path || ''}`).join('|')

  React.useEffect(() => {
    if (!renameOpen || !backendOnline || regexError) {
      setServerPreview(null)
      setPreviewPending(false)
      setPreviewError('')
      return
    }
    const reqId = ++previewReqRef.current
    setPreviewPending(true)
    setPreviewError('')
    const timer = setTimeout(() => {
      api.renamePreview(curRenamePayload())
        .then(rows => {
          if (previewReqRef.current !== reqId) return
          setServerPreview(Array.isArray(rows) ? rows : [])
          setPreviewError('')
          setPreviewPending(false)
        })
        .catch((e: any) => {
          if (previewReqRef.current !== reqId) return
          setServerPreview(null)
          setPreviewError(e?.message || '预览计算失败，请检查规则')
          setPreviewPending(false)
        })
    }, 180)
    return () => clearTimeout(timer)
  }, [renameOpen, backendOnline, storageId, pathSegs, selectedKey, skipKey, rawSig, rnMode, rnTemplate, rnRegexFind, rnRegexRep, rnPrefix, rnSeqSuffix, rnStart, rnStep, rnPad, rnLang, pickedMeta, regexError])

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

  const computeRename = () => {
    if (backendOnline) {
      if (previewError || regexError) return []
      if (serverPreview !== null) return serverPreview
      return []
    }
    const videos = getRenameTargets()
    const seen = new Map<string, number>()
    let seq = clampNum(rnStart, 1, 0, 99999)
    const rows = videos.map(f => {
      const idx = f.name.lastIndexOf('.')
      const ext = idx > -1 ? f.name.slice(idx) : ''
      const stem = idx > -1 ? f.name.slice(0, idx) : f.name
      const title = pickedMeta?.title || f.title || stem
      const origTitle = pickedMeta?.originalTitle || title
      const year = pickedMeta?.year || f.year || ''
      const tmdbid = pickedMeta?.tmdbId ? String(pickedMeta.tmdbId) : ''
      const ep = f.ep || seq
      const epTitle = f.epTitle || ''
      const quality = f.quality || ''
      const seMatch = f.name.match(/S(\d{1,4})E\d{1,3}/i)
      const seasonNum = seMatch ? Number(seMatch[1]) : 1
      const seasonPadded = String(seasonNum).padStart(2, '0')
      let next = f.name
      if (rnMode === 'meta') {
        next = `${title}${year ? ` (${year})` : ''} - S${seasonPadded}E${String(ep).padStart(2, '0')}${epTitle ? ' - ' + epTitle : ''}${quality ? ` [${quality}]` : ''}${ext}`
      } else if (rnMode === 'template') {
        const rawExt = ext.replace(/^\./, '')
        const tplUsesExt = /\{ext\}/i.test(rnTemplate)
        const epPadded = String(ep).padStart(2, '0')
        const seToken = ep > 0 ? `S${seasonPadded}E${epPadded}` : ''
        const vars: Record<string, string> = {
          title,
          title_original: origTitle,
          orig: stem,
          ext: rawExt,
          year,
          tmdbid,
          se: seToken,
          season: seasonPadded,
          episode: epPadded,
          quality,
          ep_title: epTitle,
          episode_name: epTitle,
        }
        let rendered = rnTemplate
          .replace(/\{([^}]*)\}/g, (_, inner: string) => {
            const parts = inner.split(',')
            if (parts.length >= 2) {
              const pre = parts[0] || ''
              const expr = (parts[1] || '').trim()
              const suf = parts.slice(2).join(',')
              const [rawKey, padStr] = expr.split(':')
              const key = (rawKey || '').trim().toLowerCase()
              let val = vars[key] ?? ''
              if (padStr && val && /^\d+$/.test(val)) val = val.padStart(Number(padStr) || 0, '0')
              return val ? `${pre}${val}${suf}` : ''
            }
            const [rawKey, padStr] = inner.trim().split(':')
            const key = (rawKey || '').trim().toLowerCase()
            if (!(key in vars)) return ''
            let val = vars[key]
            if (padStr && val && /^\d+$/.test(val)) val = val.padStart(Number(padStr) || 0, '0')
            return val
          })
          .trim()
        if (ext && tplUsesExt) {
          const lowR = rendered.toLowerCase()
          if (lowR.endsWith(ext.toLowerCase())) {
            rendered = rendered.slice(0, rendered.length - ext.length)
          } else if (rawExt && lowR.endsWith(rawExt.toLowerCase())) {
            rendered = rendered.slice(0, rendered.length - rawExt.length).replace(/\.+$/, '')
          }
        }
        next = rendered + ext
      } else if (rnMode === 'regex') {
        if (!regexError && rnRegexFind) {
          next = stem.replace(new RegExp(rnRegexFind, 'g'), rnRegexRep).trim() + ext
        }
      } else {
        const cur = seq
        seq += clampNum(rnStep, 1, 1, 100)
        next = `${rnPrefix}${String(cur).padStart(clampNum(rnPad, 2, 1, 6), '0')}${rnSeqSuffix}${ext}`
      }
      if (rnSkipped.has(f.id)) {
        seen.set(f.name.toLowerCase(), (seen.get(f.name.toLowerCase()) || 0) + 1)
      } else {
        seen.set(next.toLowerCase(), (seen.get(next.toLowerCase()) || 0) + 1)
      }
      return { id: f.id, path: f.path || '/' + [...pathSegs, f.name].join('/'), oldName: f.name, newName: next }
    })
    return rows.map(r => ({
      ...r,
      conflict: !rnSkipped.has(r.id) && (seen.get(r.newName.toLowerCase()) || 0) > 1,
    }))
  }

  if (renameOpen) {
    const preview = computeRename()
    const conflicts = preview.filter(p => p.conflict).length
    const applyList = preview.filter(p => !p.conflict && !rnSkipped.has(p.id) && p.oldName !== p.newName)

    const applyRename = async () => {
      if (applyingRename || previewPending || previewError || regexError) return
      if (backendOnline) {
        const appliedLoc = `${storageId}:${pathSegs.join('/')}`
        const mySession = renameSessionRef.current
        setApplyingRename(true)
        try {
          const res = await api.renameApply(curRenamePayload())
          if (renameSessionRef.current !== mySession) return
          setSelected(new Set())
          await reloadLiveDir()
          if (renameSessionRef.current !== mySession) return
          setRenameOpen(false)
          const undo = async () => {
            if (!res?.auditId) return
            try {
              await api.undoAudit(res.auditId)
              if (curLocationRef.current === appliedLoc) {
                await reloadLiveDirRef.current()
              }
              toast.success('已撤销批量重命名')
            } catch (e: any) { toast.error(`撤销失败：${e.message}`) }
          }
          toast.success(`已重命名 ${res?.applied ?? applyList.length} 个文件`, {
            action: res?.auditId ? { label: '一键撤销', onClick: () => void undo() } : undefined,
          })
          if (res?.auditWarning) {
            toast.warning(res.auditWarning)
          }
        } catch (e: any) {
          toast.error(`重命名失败：${e.message}`)
        } finally {
          setApplyingRename(false)
        }
        return
      }
      const snap = rawItems.map(x => ({ ...x }))
      const map = new Map(applyList.map(p => [p.id, p.newName]))
      setFilesTree(prev => ({
        ...prev,
        [dirKey]: (prev[dirKey] || rawItems).map(f => (map.has(f.id) ? { ...f, name: map.get(f.id)! } : f)),
      }))
      const undo = () => {
        setFilesTree(prev => ({ ...prev, [dirKey]: snap }))
        toast.success('已撤销批量重命名')
      }
      addAudit(`批量重命名「${pathSegs[pathSegs.length - 1] || '当前目录'}」（${applyList.length} 项）`, curStorageName, true, undo)
      setSelected(new Set())
      setRenameOpen(false)
      toast.success(`已重命名 ${applyList.length} 个文件`, {
        action: { label: '一键撤销', onClick: undo },
      })
    }

    return (
      <div className="space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-3 pt-2">
          <div className="flex items-center gap-3 min-w-0 flex-1">
            <KButton variant="outline" size="sm" disabled={applyingRename} onClick={() => { renameSessionRef.current += 1; setRenameOpen(false) }}>
              <IconArrowLeft className="h-3.5 w-3.5" /> 返回文件
            </KButton>
            <h1 className="min-w-0 flex-1 truncate text-[17px] font-semibold text-foreground" title={`批量重命名 · ${curStorageName} / ${pathSegs.join(' / ') || '根目录'}`}>
              批量重命名 · {curStorageName} / {pathSegs.join(' / ') || '根目录'}
            </h1>
          </div>
          <div className="max-w-full overflow-x-auto pb-0.5">
            <KTabs
              value={rnMode}
              onValueChange={v => { if (!applyingRename) setRnMode(v) }}
              items={[
                { value: 'meta', label: '影片匹配' },
                { value: 'template', label: '模板命名' },
                { value: 'regex', label: '正则替换' },
                { value: 'seq', label: '顺序命名' },
              ]}
            />
          </div>
        </div>

        <div className="soft-card grid overflow-hidden md:grid-cols-[310px_minmax(0,1fr)]">
          <div className="min-w-0 space-y-4 border-b border-border bg-subtle p-5 md:border-b-0 md:border-r">
            {rnMode === 'meta' && (
              <>
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">识别来源</label>
                  <KSelect
                    value={rnSource}
                    onValueChange={v => {
                      identifyReqRef.current += 1
                      setIdLoading(false)
                      setRnSource(v)
                      setIdResults([])
                      setPickedMeta(null)
                      setIdMissingKey(false)
                      setIdSearched(false)
                    }}
                    options={[
                      { value: 'tmdb', label: 'TMDB 影视库' },
                      { value: 'bangumi', label: 'Bangumi 番剧库' },
                    ]}
                  />
                </div>
                <div className="grid grid-cols-[1fr_76px] gap-2">
                  <KInput value={idQuery} onChange={e => setIdQuery(e.target.value)} placeholder="输入片名关键词搜索..." />
                  <KInput value={idYear} onChange={e => setIdYear(e.target.value)} placeholder="年份" className="num" />
                </div>
                <KButton
                  variant="primary"
                  size="sm"
                  className="w-full"
                  disabled={idLoading}
                  onClick={async () => {
                    const q = idQuery.trim() || pathSegs[pathSegs.length - 1] || ''
                    if (!q) {
                      toast.warning('请先输入要搜索的片名关键词')
                      return
                    }
                    const reqId = ++identifyReqRef.current
                    setIdLoading(true)
                    setIdMissingKey(false)
                    setIdSearched(false)
                    try {
                      if (backendOnline) {
                        const res = await api.identifyMedia({ source: rnSource, query: q, year: idYear.trim(), lang: rnLang })
                        if (identifyReqRef.current !== reqId) return
                        setIdSearched(true)
                        if (res.missingKey) {
                          setIdMissingKey(true)
                          setIdResults([])
                          setPickedMeta(null)
                        } else {
                          const list = res.results || []
                          setIdResults(list)
                          setPickedMeta(list.length ? list[0] : null)
                        }
                      } else {
                        const demo: MediaIdentifyResult[] = [{ provider: rnSource, tmdbId: 209867, mediaType: 'tv', title: q, originalTitle: q, year: idYear || '2024', rating: '8.8', overview: '预览模式示例识别结果', posterUrl: '' }]
                        setIdSearched(true)
                        setIdResults(demo)
                        setPickedMeta(demo[0])
                      }
                    } catch (e: any) {
                      if (identifyReqRef.current !== reqId) return
                      const msg = String(e?.message || '')
                      if (msg.includes('已停用')) {
                        setIdMissingKey(true)
                      }
                      toast.error(`识别失败：${msg}`)
                    } finally {
                      if (identifyReqRef.current === reqId) setIdLoading(false)
                    }
                  }}
                >
                  {idLoading ? '识别中...' : '搜索识别'}
                </KButton>
                {idMissingKey && (
                  <div className="rounded-lg border border-[hsl(var(--warning)/0.4)] bg-[hsl(var(--warning-soft))] p-2.5 text-[12px] warning-text">
                    <div>「媒体刮削」插件未启用或未配置 TMDB API 密钥，无法在线识别。</div>
                    <button
                      type="button"
                      onClick={() => { setRenameOpen(false); setRoute('plugins'); setPluginsTab('ext'); setOpenPluginId('ext_scrape') }}
                      className="mt-1 inline-flex items-center gap-0.5 font-medium underline"
                    >
                      前往「插件 → 媒体刮削」启用或填写密钥
                      <IconChevronRight className="h-3.5 w-3.5" />
                    </button>
                  </div>
                )}
                {!idMissingKey && idSearched && idResults.length === 0 && (
                  <div className="rounded-lg border border-border bg-card px-3 py-3 text-center text-[12px] text-muted-foreground">
                    未找到匹配的影视条目，请尝试简化关键词或清空年份后重试。
                  </div>
                )}
                {idResults.length > 0 && (
                  <div className="max-h-40 space-y-1.5 overflow-y-auto">
                    {idResults.map(r => {
                      const itemKey = `${r.provider}_${r.tmdbId || r.bangumiId || r.title}`
                      const isPicked = pickedMeta !== null && `${pickedMeta.provider}_${pickedMeta.tmdbId || pickedMeta.bangumiId || pickedMeta.title}` === itemKey
                      const thumbSrc = posterProxyUrl(r.posterUrl, backendOnline)
                      return (
                        <button
                          key={itemKey}
                          type="button"
                          onClick={() => setPickedMeta(r)}
                          className={cn(
                            'flex w-full items-start gap-2.5 rounded-lg border p-2 text-left text-[12px]',
                            isPicked ? 'border-primary bg-primary-soft/60' : 'border-border bg-card hover:bg-subtle',
                          )}
                        >
                          {thumbSrc && !brokenThumbs.has(thumbSrc) ? (
                            <img
                              src={thumbSrc}
                              alt=""
                              onError={() => setBrokenThumbs(prev => new Set(prev).add(thumbSrc))}
                              className="h-12 w-8 shrink-0 rounded object-cover"
                            />
                          ) : (
                            <div className="grid h-12 w-8 shrink-0 place-items-center rounded bg-muted text-muted-foreground">
                              <IconVideoFile className="h-4 w-4" />
                            </div>
                          )}
                          <div className="min-w-0 flex-1">
                            <div className="truncate font-medium text-foreground">{r.title} {r.year ? `(${r.year})` : ''}</div>
                            <div className="text-[11px] text-muted-foreground num">评分 {r.rating || '-'}</div>
                          </div>
                        </button>
                      )
                    })}
                  </div>
                )}
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">匹配语言</label>
                  <KSelect
                    value={rnLang}
                    onValueChange={setRnLang}
                    options={[
                      { value: 'zh-CN', label: '简体中文' },
                      { value: 'zh-TW', label: '繁体中文' },
                      { value: 'ja-JP', label: '日文原名' },
                    ]}
                  />
                </div>
              </>
            )}
            {rnMode === 'template' && (
              <>
                {pickedMeta ? (
                  <div className="flex items-center justify-between gap-2 rounded-lg border border-border bg-subtle/60 px-2.5 py-1.5 text-[12px]">
                    <span className="truncate text-foreground">
                      已匹配：<span className="font-medium">{pickedMeta.title}</span>
                      {pickedMeta.year ? ` (${pickedMeta.year})` : ''}
                      {pickedMeta.tmdbId ? ` · TMDB ${pickedMeta.tmdbId}` : ''}
                    </span>
                    <button
                      type="button"
                      onClick={() => setPickedMeta(null)}
                      className="shrink-0 text-[11.5px] text-muted-foreground hover:text-foreground"
                    >
                      清除
                    </button>
                  </div>
                ) : (
                  <p className="text-[11.5px] text-muted-foreground">
                    提示：如需自动填入单集标题 <code className="rounded bg-subtle px-1 font-mono text-[11px]">{'{episode_name}'}</code>，请先在「影片匹配」选定 TMDB 条目。
                  </p>
                )}
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">命名模板</label>
                  <textarea
                    value={rnTemplate}
                    onChange={e => setRnTemplate(e.target.value)}
                    className="min-h-[84px] w-full rounded-lg border border-input bg-card p-2.5 font-mono text-[12px] focus:border-primary focus:outline-none focus-visible:ring-2 focus-visible:ring-ring/25"
                  />
                </div>
                <div className="flex flex-wrap gap-1.5">
                  {[
                    ['片名', '{title}'],
                    ['原名', '{title_original}'],
                    ['年份', '{year}'],
                    ['季集', '{se}'],
                    ['季号', '{season:2}'],
                    ['集号', '{episode:2}'],
                    ['单集名', '{ - ,episode_name}'],
                    ['画质', '{quality}'],
                    ['TMDB ID', '{tmdbid}'],
                  ].map(([lbl, tok]) => (
                    <button
                      key={lbl}
                      type="button"
                      onClick={() => setRnTemplate(t => t + tok)}
                      className="rounded-md border border-border bg-card px-2 py-1 text-[12px] text-muted-foreground hover:border-primary hover:text-foreground"
                    >
                      {lbl}
                    </button>
                  ))}
                </div>
                <div className="rounded-lg border border-border bg-card p-2.5 font-mono text-[12px] text-muted-foreground break-all">
                  {preview[0]?.newName || '无视频文件'}
                </div>
              </>
            )}
            {rnMode === 'regex' && (
              <>
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">查找表达式</label>
                  <KInput className="font-mono text-[12px]" value={rnRegexFind} onChange={e => setRnRegexFind(e.target.value)} />
                  {regexError && <p className="text-[12px] destructive-text">{regexError}</p>}
                </div>
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">替换为</label>
                  <KInput className="font-mono text-[12px]" placeholder="留空表示删除" value={rnRegexRep} onChange={e => setRnRegexRep(e.target.value)} />
                </div>
              </>
            )}
            {rnMode === 'seq' && (
              <>
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">前缀</label>
                  <KInput value={rnPrefix} onChange={e => setRnPrefix(e.target.value)} placeholder="例如：S01E" />
                </div>
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">后缀（可选，不含扩展名）</label>
                  <KInput value={rnSeqSuffix} onChange={e => setRnSeqSuffix(e.target.value)} placeholder="例如：.1080p" />
                </div>
                <div className="grid grid-cols-3 gap-2">
                  <div className="space-y-1">
                    <label className="text-[12px] text-muted-foreground">起始</label>
                    <KInput
                      type="number"
                      min={0}
                      max={99999}
                      className="num"
                      value={rnStart}
                      onChange={e => setRnStart(e.target.value === '' ? '' : Number(e.target.value))}
                      onBlur={() => setRnStart(rnStart === '' || !Number.isFinite(Number(rnStart)) ? 1 : Math.max(0, Math.min(99999, Math.round(Number(rnStart)))))}
                    />
                  </div>
                  <div className="space-y-1">
                    <label className="text-[12px] text-muted-foreground">步长</label>
                    <KInput
                      type="number"
                      min={1}
                      max={100}
                      className="num"
                      value={rnStep}
                      onChange={e => setRnStep(e.target.value === '' ? '' : Number(e.target.value))}
                      onBlur={() => setRnStep(rnStep === '' || !Number.isFinite(Number(rnStep)) ? 1 : Math.max(1, Math.min(100, Math.round(Number(rnStep)))))}
                    />
                  </div>
                  <div className="space-y-1">
                    <label className="text-[12px] text-muted-foreground">补零</label>
                    <KInput
                      type="number"
                      min={1}
                      max={6}
                      className="num"
                      value={rnPad}
                      onChange={e => setRnPad(e.target.value === '' ? '' : Number(e.target.value))}
                      onBlur={() => setRnPad(rnPad === '' || !Number.isFinite(Number(rnPad)) ? 2 : Math.max(1, Math.min(6, Math.round(Number(rnPad)))))}
                    />
                  </div>
                </div>
              </>
            )}
          </div>

          <div className="flex min-w-0 flex-col">
            <div className="flex items-center justify-between border-b border-border px-5 py-3 text-[13px]">
              <span className="font-medium text-foreground">
                {previewPending ? '预览计算中...' : `前后对比预览（${preview.length} 项）`}
              </span>
              <span className={cn('text-[12.5px] font-medium', previewError ? 'destructive-text' : previewPending ? 'text-muted-foreground' : conflicts ? 'warning-text' : 'success-text')}>
                {previewError ? '规则有误' : previewPending ? '正在请求后端' : conflicts ? `${conflicts} 处重名冲突` : '无冲突'}
              </span>
            </div>
            <div className={cn('max-h-[520px] flex-1 divide-y divide-border/70 overflow-y-auto transition-opacity', previewPending && preview.length > 0 && 'pointer-events-none opacity-65')}>
              {previewError ? (
                <div className="m-5 rounded-xl border border-[hsl(var(--destructive)/0.35)] bg-[hsl(var(--destructive-soft))] px-4 py-4 text-[13px] destructive-text break-words">
                  预览计算失败：{previewError}
                </div>
              ) : previewPending && preview.length === 0 ? (
                <div className="px-5 py-14 text-center text-[13px] text-muted-foreground">
                  正在根据当前规则计算重命名预览...
                </div>
              ) : preview.length === 0 ? (
                <div className="px-5 py-14 text-center text-[13px] text-muted-foreground">
                  当前范围暂无可重命名的视频文件
                </div>
              ) : preview.map(p => {
                const checked = !rnSkipped.has(p.id)
                return (
                  <div
                    key={p.id}
                    className={cn('flex items-start gap-3 px-5 py-3', p.conflict && 'bg-[hsl(var(--warning-soft))]')}
                  >
                    <div className="pt-1">
                      <KCheckbox
                        checked={checked}
                        aria-label={`包含 ${p.oldName}`}
                        onCheckedChange={() =>
                          setRnSkipped(prev => {
                            const n = new Set(prev)
                            if (n.has(p.id)) n.delete(p.id)
                            else n.add(p.id)
                            return n
                          })
                        }
                      />
                    </div>
                    <div className="min-w-0 flex-1">
                      <div className="truncate font-mono text-[12px] text-muted-foreground">{p.oldName}</div>
                      <div className={cn('mt-0.5 flex items-center gap-1 truncate font-mono text-[12.5px]', p.conflict ? 'warning-text' : 'text-foreground')}>
                        <IconCornerDownRight className="h-3.5 w-3.5 shrink-0 opacity-65" />
                        <span className="truncate">{p.newName}{p.conflict ? '（重名）' : ''}</span>
                      </div>
                    </div>
                  </div>
                )
              })}
            </div>
            <div className="flex flex-wrap items-center justify-between gap-3 border-t border-border px-5 py-3">
              <span className="text-[12px] text-muted-foreground">失败自动回滚 · 执行后支持一键撤销</span>
              <div className="flex items-center gap-2">
                <KButton variant="outline" disabled={applyingRename} onClick={() => { renameSessionRef.current += 1; setRenameOpen(false) }}>取消</KButton>
                <KButton variant="primary" disabled={applyList.length === 0 || Boolean(regexError) || previewPending || Boolean(previewError) || applyingRename} onClick={applyRename}>
                  {applyingRename ? '应用中...' : `应用重命名 (${applyList.length})`}
                </KButton>
              </div>
            </div>
          </div>
        </div>
      </div>
    )
  }

  let items = [...rawItems]
  if (typeFilter !== 'all') items = items.filter(i => (typeFilter === 'folder' ? i.isDir : i.kind === typeFilter))
  if (search.trim()) items = items.filter(i => i.name.toLowerCase().includes(search.trim().toLowerCase()))
  const dirMul = sortDir === 'asc' ? 1 : -1
  items.sort((a, b) => {
    if (a.isDir !== b.isDir) return a.isDir ? -1 : 1
    if (sortBy === 'size') return ((a.sizeBytes ?? 0) - (b.sizeBytes ?? 0)) * dirMul
    if (sortBy === 'mtime') return (((a.mtimeNs ?? 0) - (b.mtimeNs ?? 0)) || a.mtime.localeCompare(b.mtime)) * dirMul
    return a.name.localeCompare(b.name) * dirMul
  })
  const allVisibleSelected = items.length > 0 && items.every(i => selected.has(i.id))
  const toggleSort = (col: string) => {
    if (sortBy === col) setSortDir(d => (d === 'asc' ? 'desc' : 'asc'))
    else { setSortBy(col); setSortDir('asc') }
  }

  const submitMkdir = async () => {
    if (fsBusy === 'mkdir') return
    const v = mkdirName.trim()
    if (!v) { toast.error('请输入文件夹名称'); return }
    if (v === '.' || v === '..' || /[<>:"/\\|?*\x00-\x1f]/.test(v)) {
      toast.error('文件夹名称不能包含非法字符或 ..')
      return
    }
    setFsBusy('mkdir')
    try {
      if (backendOnline) {
        await api.mkdir(storageId, '/' + [...pathSegs, v].join('/'))
        reloadLiveDir()
      } else {
        setFilesTree(prev => ({
          ...prev,
          [dirKey]: [{ id: 'f_' + Date.now(), name: v, isDir: true, size: '0 项', mtime: '刚刚', kind: 'folder' }, ...(prev[dirKey] || rawItems)],
        }))
      }
      toast.success(`已创建「${v}」`)
      setMkdirName('')
      setMkdirOpen(false)
    } catch (e: any) {
      toast.error(e.message)
    } finally {
      setFsBusy('')
    }
  }

  const submitSingleRename = async () => {
    if (!singleRenameTarget || fsBusy === 'rename') return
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
    setFsBusy('rename')
    try {
      if (backendOnline) {
        await api.renameFile(storageId, oldPath, nextName)
        reloadLiveDir()
        setSelected(new Set())
      } else {
        setFilesTree(prev => ({
          ...prev,
          [dirKey]: (prev[dirKey] || rawItems).map(x => (x.id === singleRenameTarget.id ? { ...x, name: nextName } : x)),
        }))
      }
      toast.success(`已重命名为「${nextName}」`)
      setSingleRenameTarget(null)
      setSingleRenameVal('')
    } catch (e: any) {
      toast.error(`重命名失败：${e.message}`)
    } finally {
      setFsBusy('')
    }
  }

  const submitMove = async () => {
    if (fsBusy === 'move') return
    const chosen = items.filter(f => selected.has(f.id))
    if (chosen.length === 0) {
      toast.warning('当前没有可移动的可见选中项')
      return
    }
    if (backendOnline && moveTargetStorage !== storageId) {
      toast.warning('当前仅支持在同一存储内移动文件，请保持目标存储与当前存储一致')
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
    if (moveTargetStorage === storageId) {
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
    }
    setFsBusy('move')
    try {
      if (backendOnline) {
        const paths = chosen.map(f => f.path || '/' + [...pathSegs, f.name].join('/'))
        await api.moveFiles(storageId, paths, normDst)
        reloadLiveDir()
        setSelected(new Set())
        setMoveOpen(false)
        toast.success(`已移动 ${paths.length} 项至 ${normDst}`)
        return
      }
      const snap = [...rawItems]
      const movingCount = chosen.length
      const destName = storages.find(s => s.id === moveTargetStorage)?.name || '目标存储'
      setFilesTree(prev => ({
        ...prev,
        [dirKey]: (prev[dirKey] || rawItems).filter(f => !selected.has(f.id)),
      }))
      const undo = () => {
        setFilesTree(prev => ({ ...prev, [dirKey]: snap }))
        toast.success('已撤销文件移动')
      }
      addAudit(`移动了 ${movingCount} 项至 ${destName} ${moveTargetPath}`, curStorageName, true, undo)
      setSelected(new Set())
      setMoveOpen(false)
      toast.success(`已移动 ${movingCount} 项至 ${destName}`, {
        action: { label: '一键撤销', onClick: undo },
      })
    } catch (e: any) {
      toast.error(`移动失败：${e.message}`)
    } finally {
      setFsBusy('')
    }
  }

  const handleRefreshHome = async () => {
    if (homeRefreshing) return
    if (!backendOnline) {
      toast.success('已刷新存储列表')
      return
    }
    setHomeRefreshing(true)
    try {
      const ok = await refreshBootstrap()
      if (ok) toast.success('已刷新存储状态')
      else toast.error('刷新存储状态失败，请稍后重试')
    } finally {
      setHomeRefreshing(false)
    }
  }

  const sortedStorages = [...storages].sort((a, b) => {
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

  return (
    <div className="space-y-4">
      {/* OpenList-style Header & Breadcrumb */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <nav aria-label="文件路径" className="flex min-w-0 flex-1 flex-wrap items-center gap-1 text-[15px]">
          <button
            type="button"
            onClick={goHome}
            className={cn(
              'inline-flex items-center gap-1.5 rounded-lg px-2 py-1 transition-colors hover:bg-subtle',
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
                onClick={() => { setRoute('settings'); setSettingsTab('storage') }}
              >
                <IconSettings className="h-3.5 w-3.5" /> 管理存储
              </KButton>
            </>
          ) : (
            <>
              {(() => {
                const curPath = '/' + pathSegs.join('/')
                const matchedTask = tasks.find(t => {
                  if (t.srcStorage !== storageId) return false
                  const base = (t.srcPath || '/').replace(/\/+$/, '') || '/'
                  return base === '/' || curPath === base || curPath.startsWith(base + '/')
                })
                return matchedTask ? (
                  <KButton
                    variant="outline"
                    size="sm"
                    disabled={runningDirBusy}
                    onClick={async () => {
                      if (runningDirBusy) return
                      const sub = curPath.replace((matchedTask.srcPath || '').replace(/\/+$/, ''), '').replace(/^\//, '')
                      if (backendOnline) {
                        setRunningDirBusy(true)
                        try { await api.runPipeline(matchedTask.id, { subpath: sub }) }
                        catch (e: any) { toast.error(e.message); return }
                        finally { setRunningDirBusy(false) }
                      }
                      toast.success(`已运行「${matchedTask.name}」当前目录`)
                    }}
                  >
                    {runningDirBusy ? '启动中...' : '运行当前目录'}
                  </KButton>
                ) : null
              })()}
              {canShareCur && (
                <KButton
                  variant="outline"
                  size="sm"
                  onClick={() => {
                    setShareUrl('')
                    setSharePassCode('')
                    setShareParsedUrl('')
                    setShareParsedPassCode('')
                    setShareEntries([])
                    setSharePathStack([])
                    setShareSelected(new Set())
                    setShareTruncated(false)
                    setShareOpen(true)
                  }}
                >
                  <IconShare className="h-3.5 w-3.5" /> 分享转存
                </KButton>
              )}
              {canOfflineCur && (
                <KButton
                  variant="outline"
                  size="sm"
                  onClick={() => {
                    setOfflineUrl('')
                    setOfflineResolvedUrl('')
                    setOfflineName('')
                    setOfflineResolved([])
                    setOfflineSelectedIdx(new Set())
                    setOfflineTasks([])
                    setOfflinePage(1)
                    setOfflineHasMore(false)
                    setOfflineTab('new')
                    setOfflineOpen(true)
                    void refreshOfflineTasks(1, false, true)
                  }}
                >
                  <IconCloudDownload className="h-3.5 w-3.5" /> 离线下载
                </KButton>
              )}
              {canRapidCur && (
                <KButton
                  variant="outline"
                  size="sm"
                  onClick={() => {
                    setRapidResults([])
                    setRapidExportCas('')
                    setRapidExportLines('')
                    setRapidExportTruncated(false)
                    setRapidUploadResult(null)
                    setRapidTab(curCaps?.canRapidUpload ? 'import' : 'export')
                    setRapidOpen(true)
                  }}
                >
                  <IconShare className="h-3.5 w-3.5" /> 秒传
                </KButton>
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
              <KButton variant="ghost" size="icon" disabled={dirLoading} title="刷新" aria-label="刷新" onClick={reloadLiveDir}>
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
            <KInput value={search} onChange={e => setSearch(e.target.value)} placeholder="筛选文件..." className="pl-9" />
          </div>
          <div className="w-24">
            <KSelect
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
              <div className="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-3 border-b border-border/65 bg-subtle/60 px-4 py-2.5 text-[12.5px] font-medium text-muted-foreground sm:grid-cols-[minmax(0,1fr)_250px_190px_36px] sm:px-5">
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
                      className="group relative grid grid-cols-[minmax(0,1fr)_auto] items-center gap-3 px-4 py-3.5 transition-colors hover:bg-primary-soft/30 sm:grid-cols-[minmax(0,1fr)_250px_190px_36px] sm:px-5"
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
                          <div className="flex items-center justify-end gap-2.5" title={s.usedLabel}>
                            <div className="hidden h-[5px] w-24 overflow-hidden rounded-full bg-border/80 sm:block">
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
                            <span className="whitespace-nowrap text-[12.5px] font-medium text-foreground/85 num">
                              {s.usedLabel}
                            </span>
                          </div>
                        ) : (
                          <span className="whitespace-nowrap text-[12.5px] text-muted-foreground num">{s.usedLabel || '-'}</span>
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
                    </div>
                    {showBar ? (
                      <div className="pointer-events-none relative z-[1] w-full space-y-1.5 px-1" title={s.usedLabel}>
                        <span className="block truncate text-[11.5px] font-medium text-foreground/80 num">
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
                      <span className="pointer-events-none relative z-[1] text-[12px] text-muted-foreground num">{s.usedLabel || '-'}</span>
                    )}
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
              <KButton variant="outline" size="sm" onClick={reloadLiveDir}>重新加载</KButton>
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
              <KButton variant="outline" size="sm" onClick={() => setMkdirOpen(true)}>新建文件夹</KButton>
            )}
          </div>
        ) : viewMode === 'list' ? (
          <div>
            <div className="grid grid-cols-[24px_30px_minmax(0,1fr)_104px] items-center gap-2.5 border-b border-border/65 bg-subtle/60 px-4 py-2.5 text-[12.5px] font-medium text-muted-foreground sm:grid-cols-[24px_30px_minmax(0,1fr)_96px_172px_104px] sm:gap-3 sm:px-5">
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
                        <IconVideoFile className="h-[19px] w-[19px] text-sky-600/80 dark:text-sky-400/85" />
                      ) : f.kind === 'sub' ? (
                        <IconSubtitle className="h-[19px] w-[19px] text-indigo-500/80 dark:text-indigo-400/80" />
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
                    <div className="flex items-center justify-end gap-0.5 sm:opacity-45 sm:transition-opacity sm:group-hover:opacity-100 sm:focus-within:opacity-100">
                      {!f.isDir && (
                        <KButton
                          variant="ghost"
                          size="icon"
                          title="复制 STRM 地址"
                          aria-label={`复制 ${f.name} 的 STRM 地址`}
                          onClick={async () => {
                            const fullPath = f.path || '/' + [...pathSegs, f.name].join('/')
                            if (backendOnline) {
                              try {
                                const res = await api.getStrmUrl(storageId, fullPath, f.fileId, mediaWarp.linkMode || 'fileid')
                                void copyText(res.url, '已复制 STRM 地址')
                              } catch (e: any) {
                                toast.error(`生成 STRM 地址失败：${e?.message || '请检查存储或签名配置'}`)
                              }
                              return
                            }
                            const encPath = fullPath.split('/').map(s => encodeURIComponent(s)).join('/')
                            void copyText(`${mediaWarp.baseUrl.replace(/\/$/, '')}/play/path/${storageId}${encPath}`, '已复制 STRM 地址')
                          }}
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
                      <IconVideoFile className="h-7 w-7 text-sky-600/80 dark:text-sky-400/85" />
                    ) : f.kind === 'sub' ? (
                      <IconSubtitle className="h-7 w-7 text-indigo-500/80 dark:text-indigo-400/80" />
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
            className="fixed bottom-[calc(4.5rem+env(safe-area-inset-bottom))] left-1/2 z-40 flex max-w-[calc(100vw-24px)] -translate-x-1/2 flex-wrap items-center justify-center gap-1.5 rounded-2xl border border-border bg-card px-3.5 py-2 shadow-xl sm:bottom-6 sm:flex-nowrap sm:gap-2 sm:rounded-full sm:px-4 sm:py-1.5 sm:whitespace-nowrap"
          >
            <span className="text-[13px] font-medium primary-text num">已选 {selected.size} 项</span>
            {selected.size === 1 && (() => {
              const one = rawItems.find(f => selected.has(f.id))
              if (!one || one.isDir) return null
              return (
                <KButton
                  variant="ghost"
                  size="sm"
                  onClick={async () => {
                    const fullPath = one.path || '/' + [...pathSegs, one.name].join('/')
                    if (backendOnline) {
                      try {
                        const res = await api.getStrmUrl(storageId, fullPath, one.fileId, mediaWarp.linkMode || 'fileid')
                        void copyText(res.url, '已复制 STRM 地址')
                      } catch (e: any) {
                        toast.error(`生成 STRM 地址失败：${e?.message || '请检查存储或签名配置'}`)
                      }
                      return
                    }
                    const encPath = fullPath.split('/').map(s => encodeURIComponent(s)).join('/')
                    void copyText(`${mediaWarp.baseUrl.replace(/\/$/, '')}/play/path/${storageId}${encPath}`, '已复制 STRM 地址')
                  }}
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
            <label className="text-[12.5px] font-medium text-muted-foreground">目标存储（当前仅支持在同一存储内移动）</label>
            <KSelect
              disabled={backendOnline || fsBusy === 'move'}
              value={moveTargetStorage}
              onValueChange={setMoveTargetStorage}
              options={storages.map(s => ({ value: s.id, label: s.name }))}
            />
          </div>
          <div className="space-y-1">
            <label className="text-[12.5px] font-medium text-muted-foreground">目标目录路径</label>
            <KPathInput
              className="font-mono text-[12.5px]"
              value={moveTargetPath}
              onChange={setMoveTargetPath}
              storageId={moveTargetStorage}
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
          <KInput value={mkdirName} onChange={e => setMkdirName(e.target.value)} placeholder="输入文件夹名称（按回车创建）" autoFocus />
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
          <KInput value={singleRenameVal} onChange={e => setSingleRenameVal(e.target.value)} placeholder="输入新名称（按回车确认）" autoFocus />
        </form>
      </KDialog>

      {/* Cloud Share Transfer Modal */}
      <KDialog
        open={shareOpen}
        onOpenChange={v => { if (!v) closeShareModal() }}
        title={`分享转存 · ${curStorageObj?.name || ''}`}
        className="!w-[min(680px,calc(100vw-24px))]"
        footer={
          <>
            <span className="min-w-0 max-w-full truncate text-[12px] text-muted-foreground">转存至当前目录：/{pathSegs.join('/')}</span>
            <div className="flex items-center gap-2">
              <KButton variant="outline" disabled={shareWriting} onClick={() => closeShareModal()}>关闭</KButton>
              <KButton
                variant="primary"
                disabled={
                  shareBusy ||
                  shareSelected.size === 0 ||
                  !shareParsedUrl ||
                  shareParsedUrl !== shareUrl.trim() ||
                  shareParsedPassCode !== sharePassCode.trim()
                }
                onClick={async () => {
                  const seq = storageSeqRef.current
                  const reqId = ++shareReqRef.current
                  shareWriteCountRef.current += 1
                  setShareBusy(true)
                  setShareWriting(true)
                  try {
                    const res = await api.saveStorageShare(storageId, {
                      url: shareParsedUrl,
                      passCode: shareParsedPassCode || undefined,
                      fileIds: [...shareSelected],
                      dstDirRel: '/' + pathSegs.join('/'),
                    })
                    if (storageSeqRef.current !== seq || shareReqRef.current !== reqId) return
                    toast.success(`已转存 ${res.savedCount ?? shareSelected.size} 项至当前目录`)
                    setShareSelected(new Set())
                    closeShareModal(true)
                    reloadLiveDir()
                  } catch (e: any) {
                    if (storageSeqRef.current === seq && shareReqRef.current === reqId) toast.error(`转存失败：${e.message}`)
                  } finally {
                    shareWriteCountRef.current = Math.max(0, shareWriteCountRef.current - 1)
                    if (shareWriteCountRef.current === 0) setShareWriting(false)
                    if (storageSeqRef.current === seq && shareReqRef.current === reqId) {
                      setShareBusy(false)
                    }
                  }
                }}
              >
                {shareBusy ? '转存中...' : `转存已选 (${shareSelected.size})`}
              </KButton>
            </div>
          </>
        }
      >
        <div className="min-h-0 flex-1 space-y-3 overflow-y-auto px-5 py-4 [scrollbar-gutter:stable]">
          <div className="grid grid-cols-1 gap-2 sm:grid-cols-[minmax(0,1fr)_120px_auto]">
            <KInput
              className="font-mono text-[12px]"
              disabled={shareWriting}
              value={shareUrl}
              onChange={e => {
                setShareUrl(e.target.value)
                resetShareParsed()
              }}
              placeholder="粘贴网盘分享链接..."
            />
            <KInput
              disabled={shareWriting}
              value={sharePassCode}
              onChange={e => {
                setSharePassCode(e.target.value)
                resetShareParsed()
              }}
              placeholder="提取码（可选）"
            />
            <KButton
              variant="primary"
              disabled={shareBusy || !shareUrl.trim()}
              onClick={() => void loadShareDir('', [])}
            >
              {shareBusy ? '解析中...' : '解析分享'}
            </KButton>
          </div>
          {sharePathStack.length > 0 && (
            <div className="flex flex-wrap items-center gap-1 text-[12px] text-muted-foreground">
              <button
                type="button"
                disabled={shareBusy}
                className="hover:text-foreground disabled:opacity-50"
                onClick={() => void loadShareDir('', [])}
              >
                分享根目录
              </button>
              {sharePathStack.map((seg, i) => (
                <React.Fragment key={seg.id + i}>
                  <span className="opacity-50">/</span>
                  <button
                    type="button"
                    disabled={shareBusy}
                    className={cn(i === sharePathStack.length - 1 ? 'font-medium text-foreground' : 'hover:text-foreground', 'disabled:opacity-50')}
                    onClick={() => void loadShareDir(seg.id, sharePathStack.slice(0, i + 1))}
                  >
                    {seg.name}
                  </button>
                </React.Fragment>
              ))}
            </div>
          )}
          {shareEntries.length > 0 ? (
            <div className="space-y-2">
              <div className="flex flex-wrap items-center justify-between gap-2 text-[12px]">
                <span className="text-muted-foreground num">
                  共 {shareEntries.length} 项 · 已选 {shareSelected.size} 项
                  {shareTruncated ? '（已达单页上限）' : ''}
                </span>
                <div className="flex items-center gap-1.5">
                  <KButton variant="ghost" size="sm" onClick={() => setShareSelected(new Set(shareEntries.map(e => e.fileId)))}>全选</KButton>
                  <KButton variant="ghost" size="sm" onClick={() => setShareSelected(new Set(shareEntries.filter(e => !e.isDir && isVideoName(e.name)).map(e => e.fileId)))}>仅选视频</KButton>
                  <KButton variant="ghost" size="sm" onClick={() => setShareSelected(new Set())}>清空</KButton>
                </div>
              </div>
              <div className="max-h-72 divide-y divide-border/70 overflow-y-auto rounded-lg border border-border bg-subtle/35 text-[12.5px]">
                {shareEntries.map(e => {
                  const isChecked = shareSelected.has(e.fileId)
                  return (
                    <div key={e.fileId} className="flex items-center gap-2.5 px-3 py-2 hover:bg-subtle">
                      <KCheckbox
                        checked={isChecked}
                        aria-label={`选择 ${e.name}`}
                        onCheckedChange={() =>
                          setShareSelected(prev => {
                            const next = new Set(prev)
                            if (next.has(e.fileId)) next.delete(e.fileId)
                            else next.add(e.fileId)
                            return next
                          })
                        }
                      />
                      <button
                        type="button"
                        disabled={shareBusy}
                        className={cn('min-w-0 flex-1 truncate text-left disabled:opacity-60', e.isDir ? 'font-medium text-foreground hover:underline' : 'text-foreground')}
                        onClick={() => {
                          if (e.isDir) {
                            void loadShareDir(e.fileId, [...sharePathStack, { id: e.fileId, name: e.name }])
                          } else {
                            setShareSelected(prev => {
                              const next = new Set(prev)
                              if (next.has(e.fileId)) next.delete(e.fileId)
                              else next.add(e.fileId)
                              return next
                            })
                          }
                        }}
                      >
                        {e.name}
                      </button>
                      <span className="shrink-0 text-[11.5px] text-muted-foreground num">
                        {e.isDir ? '目录' : `${(e.sizeBytes / 1024 / 1024).toFixed(1)} MB`}
                      </span>
                    </div>
                  )
                })}
              </div>
            </div>
          ) : (
            <div className="rounded-xl border border-border bg-subtle/35 py-10 text-center text-[13px] text-muted-foreground">
              输入分享链接后点击「解析分享」，选择要转存的文件或目录。
            </div>
          )}
        </div>
      </KDialog>

      {/* Cloud Offline Download Modal */}
      <KDialog
        open={offlineOpen}
        onOpenChange={v => { if (!v) closeOfflineModal() }}
        title={`离线下载 · ${curStorageObj?.name || ''}`}
        className="!w-[min(640px,calc(100vw-24px))] sm:h-[min(580px,calc(100vh-48px))]"
        footer={
          <>
            <span className="min-w-0 max-w-full truncate text-[12px] text-muted-foreground">目标目录：/{pathSegs.join('/')}</span>
            <KButton variant="primary" disabled={offlineWriting} onClick={() => closeOfflineModal()}>关闭</KButton>
          </>
        }
      >
        <div className="min-h-0 flex-1 space-y-4 overflow-y-auto px-5 py-4 [scrollbar-gutter:stable]">
          <KTabs
            value={offlineTab}
            onValueChange={v => {
              const nv = v as 'new' | 'list'
              setOfflineTab(nv)
              if (nv === 'list') void refreshOfflineTasks(1, false, false)
            }}
            items={[
              { value: 'new', label: '新建离线' },
              { value: 'list', label: '任务列表', count: offlineTasks.length },
            ]}
          />
          {offlineTab === 'new' ? (
            <div className="space-y-3">
              <div className="space-y-1">
                <label className="text-[12.5px] font-medium text-muted-foreground">磁力 / HTTP / HTTPS 链接</label>
                <KInput
                  className="font-mono text-[12px]"
                  disabled={offlineWriting}
                  value={offlineUrl}
                  onChange={e => {
                    offlineActionReqRef.current += 1
                    setOfflineBusy(false)
                    setOfflineUrl(e.target.value)
                    setOfflineResolvedUrl('')
                    setOfflineResolved([])
                    setOfflineSelectedIdx(new Set())
                  }}
                  placeholder="magnet:?xt=urn:btih:... 或 https://..."
                />
              </div>
              <div className="space-y-1">
                <label className="text-[12.5px] font-medium text-muted-foreground">自定义名称（可选）</label>
                <KInput value={offlineName} onChange={e => setOfflineName(e.target.value)} placeholder="留空自动识别" />
              </div>
              <div className="flex flex-wrap items-center gap-2">
                <KButton
                  variant="outline"
                  size="sm"
                  disabled={offlineBusy || offlineWriting || !offlineUrl.trim()}
                  onClick={async () => {
                    const seq = storageSeqRef.current
                    const openGen = offlineOpenGenRef.current
                    const reqId = ++offlineActionReqRef.current
                    setOfflineBusy(true)
                    try {
                      const res = await api.resolveStorageOffline(storageId, offlineUrl.trim())
                      if (storageSeqRef.current !== seq || offlineOpenGenRef.current !== openGen || offlineActionReqRef.current !== reqId) return
                      const files = res.files || []
                      setOfflineResolved(files)
                      setOfflineResolvedUrl(res.resolvedUrl || '')
                      const defaults = res.recommendIndexes && res.recommendIndexes.length > 0
                        ? res.recommendIndexes
                        : files.map(f => f.index)
                      setOfflineSelectedIdx(new Set(defaults))
                      if (res.title && !offlineName) setOfflineName(res.title)
                      toast.success(`解析完成：${files.length} 个文件`)
                    } catch (e: any) {
                      if (storageSeqRef.current === seq && offlineOpenGenRef.current === openGen && offlineActionReqRef.current === reqId) toast.error(`解析失败：${e.message}`)
                    } finally {
                      if (storageSeqRef.current === seq && offlineOpenGenRef.current === openGen && offlineActionReqRef.current === reqId) setOfflineBusy(false)
                    }
                  }}
                >
                  解析文件
                </KButton>
                <KButton
                  variant="primary"
                  size="sm"
                  disabled={offlineBusy || offlineWriting || !offlineUrl.trim()}
                  onClick={async () => {
                    if (offlineResolved.length > 0 && offlineSelectedIdx.size === 0) {
                      toast.warning('请至少勾选 1 个要离线下载的文件')
                      return
                    }
                    const seq = storageSeqRef.current
                    const openGen = offlineOpenGenRef.current
                    const reqId = ++offlineActionReqRef.current
                    beginOfflineWrite()
                    try {
                      await api.addStorageOffline(storageId, {
                        url: offlineResolvedUrl || offlineUrl.trim(),
                        dstDirRel: '/' + pathSegs.join('/'),
                        newName: offlineName.trim() || undefined,
                        fileIndexes: offlineResolved.length > 0 ? [...offlineSelectedIdx] : undefined,
                      })
                      if (storageSeqRef.current !== seq || offlineOpenGenRef.current !== openGen || offlineActionReqRef.current !== reqId) return
                      toast.success('离线任务已提交')
                      setOfflineUrl('')
                      setOfflineResolvedUrl('')
                      setOfflineName('')
                      setOfflineResolved([])
                      setOfflineSelectedIdx(new Set())
                      setOfflineTab('list')
                      await refreshOfflineTasks(1, false, false)
                    } catch (e: any) {
                      if (storageSeqRef.current === seq && offlineOpenGenRef.current === openGen && offlineActionReqRef.current === reqId) toast.error(`投递失败：${e.message}`)
                    } finally {
                      endOfflineWrite()
                    }
                  }}
                >
                  <IconCloudDownload className="h-3.5 w-3.5" /> 投递至当前目录
                </KButton>
              </div>
              {offlineResolved.length > 0 && (
                <div className="space-y-2">
                  <div className="flex flex-wrap items-center justify-between gap-2 text-[12px]">
                    <span className="text-muted-foreground num">已选 {offlineSelectedIdx.size} / {offlineResolved.length} 个文件</span>
                    <div className="flex items-center gap-1.5">
                      <KButton variant="ghost" size="sm" onClick={() => setOfflineSelectedIdx(new Set(offlineResolved.map(f => f.index)))}>全选</KButton>
                      <KButton variant="ghost" size="sm" onClick={() => setOfflineSelectedIdx(new Set(offlineResolved.filter(f => isVideoName(f.name)).map(f => f.index)))}>仅选视频</KButton>
                      <KButton variant="ghost" size="sm" onClick={() => setOfflineSelectedIdx(new Set())}>清空</KButton>
                    </div>
                  </div>
                  <div className="max-h-48 divide-y divide-border/70 overflow-y-auto rounded-lg border border-border bg-subtle/40 text-[12px]">
                    {offlineResolved.map(f => {
                      const isChecked = offlineSelectedIdx.has(f.index)
                      return (
                        <div key={f.index} className="flex items-center gap-2.5 px-3 py-2">
                          <KCheckbox
                            checked={isChecked}
                            aria-label={`选择 ${f.name}`}
                            onCheckedChange={() =>
                              setOfflineSelectedIdx(prev => {
                                const next = new Set(prev)
                                if (next.has(f.index)) next.delete(f.index)
                                else next.add(f.index)
                                return next
                              })
                            }
                          />
                          <span className="min-w-0 flex-1 truncate text-foreground">{f.name}</span>
                          <span className="shrink-0 text-muted-foreground num">{(f.sizeBytes / 1024 / 1024).toFixed(1)} MB</span>
                        </div>
                      )
                    })}
                  </div>
                </div>
              )}
            </div>
          ) : (
            <div className="space-y-3">
              <div className="flex items-center justify-between gap-2">
                <span className="text-[12px] text-muted-foreground">
                  {offlineTasks.some(tk => tk.status === 'pending' || tk.status === 'running') ? '存在进行中任务，每 5 秒自动刷新' : '已显示最新进度'}
                </span>
                <KButton variant="outline" size="sm" disabled={offlineListLoading} onClick={() => void refreshOfflineTasks(1, false, false)}>
                  <IconRefresh className={cn('h-3.5 w-3.5', offlineListLoading && 'animate-spin')} /> 刷新进度
                </KButton>
              </div>
              {offlineTasks.length === 0 ? (
                <div className="rounded-xl border border-border bg-subtle/40 py-8 text-center text-[13px] text-muted-foreground">
                  暂无云端离线任务或当前模式不支持列任务。
                </div>
              ) : (
                <div className="space-y-2.5">
                  {offlineTasks.map(tk => (
                    <div key={tk.taskId} className="space-y-1.5 rounded-xl border border-border bg-card p-3">
                      <div className="flex items-center justify-between gap-2 text-[13px]">
                        <span className="min-w-0 flex-1 truncate font-medium text-foreground">{tk.name || tk.taskId}</span>
                        <div className="flex shrink-0 items-center gap-1.5">
                          <StatusText tone={tk.status === 'completed' ? 'success' : tk.status === 'failed' ? 'danger' : 'primary'}>
                            {tk.status === 'completed' ? '已完成' : tk.status === 'failed' ? '失败' : `${tk.progress}%`}
                          </StatusText>
                          {tk.status === 'failed' && tk.url && (
                            <KButton
                              variant="outline"
                              size="sm"
                              disabled={offlineBusy || offlineWriting}
                              onClick={async () => {
                                const seq = storageSeqRef.current
                                const openGen = offlineOpenGenRef.current
                                const reqId = ++offlineActionReqRef.current
                                const rawRetryName = (tk.name || '').trim()
                                const safeRetryName =
                                  rawRetryName && rawRetryName !== '.' && rawRetryName !== '..' && rawRetryName.length <= 200 && !/[<>:"/\\|?*\x00-\x1f]/.test(rawRetryName)
                                    ? rawRetryName
                                    : undefined
                                beginOfflineWrite()
                                try {
                                  await api.addStorageOffline(storageId, {
                                    url: tk.url!,
                                    dstDirRel: '/' + pathSegs.join('/'),
                                    newName: safeRetryName,
                                  })
                                  if (storageSeqRef.current !== seq || offlineOpenGenRef.current !== openGen || offlineActionReqRef.current !== reqId) return
                                  toast.success('已重新提交离线任务')
                                  await refreshOfflineTasks(1, false, false)
                                } catch (e: any) {
                                  if (storageSeqRef.current === seq && offlineOpenGenRef.current === openGen && offlineActionReqRef.current === reqId) toast.error(`重试失败：${e.message}`)
                                } finally {
                                  endOfflineWrite()
                                }
                              }}
                            >
                              重试
                            </KButton>
                          )}
                          <KButton
                            variant="ghost"
                            size="icon"
                            className="destructive-text"
                            aria-label="删除离线任务"
                            disabled={offlineBusy || offlineWriting}
                            onClick={() => {
                              setOfflineDeleteFiles(false)
                              setOfflineDeleteTarget(tk)
                            }}
                          >
                            <IconTrash className="h-3.5 w-3.5" />
                          </KButton>
                        </div>
                      </div>
                      <KProgress value={tk.progress} tone={tk.status === 'failed' ? 'danger' : tk.status === 'completed' ? 'success' : 'primary'} />
                      {tk.errorMsg && (
                        <div className="break-all text-[11.5px] destructive-text">{tk.errorMsg}</div>
                      )}
                    </div>
                  ))}
                  {offlineHasMore && (
                    <div className="flex justify-center pt-1">
                      <KButton
                        variant="outline"
                        size="sm"
                        disabled={offlineListLoading}
                        onClick={() => void refreshOfflineTasks(offlinePage + 1, true, false)}
                      >
                        加载更多
                      </KButton>
                    </div>
                  )}
                </div>
              )}
            </div>
          )}
        </div>
      </KDialog>

      {/* Delete Offline Task Confirm */}
      <KDialog
        open={Boolean(offlineDeleteTarget)}
        onOpenChange={v => { if (!v && !offlineBusy && !offlineWriting) setOfflineDeleteTarget(null) }}
        title="删除离线任务"
        className="!w-[min(420px,calc(100vw-24px))]"
        footer={
          <>
            <span />
            <div className="flex gap-2">
              <KButton variant="outline" disabled={offlineBusy || offlineWriting} onClick={() => setOfflineDeleteTarget(null)}>取消</KButton>
              <KButton
                variant="dangerSoft"
                disabled={offlineBusy || offlineWriting}
                onClick={async () => {
                  if (!offlineDeleteTarget) return
                  const targetId = offlineDeleteTarget.taskId
                  const seq = storageSeqRef.current
                  const openGen = offlineOpenGenRef.current
                  const reqId = ++offlineActionReqRef.current
                  beginOfflineWrite()
                  try {
                    await api.deleteStorageOfflineTasks(storageId, [targetId], offlineDeleteFiles)
                    if (storageSeqRef.current !== seq || offlineOpenGenRef.current !== openGen || offlineActionReqRef.current !== reqId) return
                    toast.success('已删除离线任务')
                    setOfflineTasks(prev => prev.filter(x => x.taskId !== targetId))
                    setOfflineDeleteTarget(null)
                    await refreshOfflineTasks(1, false, false)
                  } catch (e: any) {
                    if (storageSeqRef.current === seq && offlineOpenGenRef.current === openGen && offlineActionReqRef.current === reqId) toast.error(e.message)
                  } finally {
                    endOfflineWrite()
                  }
                }}
              >
                确认删除
              </KButton>
            </div>
          </>
        }
      >
        <div className="space-y-3 p-5">
          <div className="break-all text-[13px] text-foreground">
            确定删除离线任务「{offlineDeleteTarget?.name || offlineDeleteTarget?.taskId}」？
          </div>
          <SwitchRow
            title="同时删除云盘已下载文件"
            desc="开启后将同步清理该任务关联的远端文件"
            checked={offlineDeleteFiles}
            onCheckedChange={setOfflineDeleteFiles}
          />
        </div>
      </KDialog>

      {/* Rapid Upload (.cas / Hash Link / Local Upload) Modal */}
      <KDialog
        open={rapidOpen}
        onOpenChange={v => { if (!v) closeRapidModal() }}
        title={`秒传文件工具 · ${curStorageObj?.name || ''}`}
        className="!w-[min(660px,calc(100vw-24px))] sm:h-[min(580px,calc(100vh-48px))]"
        footer={
          <>
            <span className="text-[12px] text-muted-foreground">零流量哈希秒传，支持 .cas JSON、哈希清单与本地秒传上传</span>
            <KButton variant="primary" disabled={rapidWriting} onClick={() => closeRapidModal()}>关闭</KButton>
          </>
        }
      >
        <div className="min-h-0 flex-1 space-y-4 overflow-y-auto px-5 py-4 [scrollbar-gutter:stable]">
          <KTabs
            value={rapidTab}
            onValueChange={v => setRapidTab(v as 'import' | 'export' | 'upload')}
            items={[
              { value: 'import', label: '导入秒传 / .cas' },
              { value: 'export', label: '导出秒传清单' },
              { value: 'upload', label: '本地秒传上传' },
            ]}
          />
          {rapidTab === 'import' ? (
            <div className="space-y-3">
              {!curCaps?.canRapidUpload && (
                <div className="rounded-lg border border-[hsl(var(--warning)/0.45)] bg-[hsl(var(--warning-soft))] px-3 py-2 text-[12px] warning-text">
                  当前存储不支持秒传导入；请切换到已登录的 123 云盘或光鸭全能模式存储。
                </div>
              )}
              <textarea
                className="min-h-[140px] w-full rounded-lg border border-border bg-card p-3 font-mono text-[12px] text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/45"
                placeholder={'粘贴 .cas JSON、123FastLink 或哈希行，例如：\n5d41402abc4b2a76b9719d911017c592#4096#Demo.mkv'}
                value={rapidManifest}
                onChange={e => setRapidManifest(e.target.value)}
              />
              <div className="flex flex-wrap items-center justify-between gap-2">
                <label className="cursor-pointer rounded-lg border border-border bg-card px-3 py-1.5 text-[12.5px] font-medium text-foreground hover:bg-subtle">
                  选择本地 .cas 文件
                  <input
                    type="file"
                    accept=".cas,.json,.txt"
                    className="hidden"
                    onChange={async e => {
                      const file = e.target.files?.[0]
                      if (!file) return
                      const text = await file.text()
                      setRapidManifest(text)
                      e.target.value = ''
                    }}
                  />
                </label>
                <KButton
                  variant="primary"
                  size="sm"
                  disabled={rapidBusy || !rapidManifest.trim() || !curCaps?.canRapidUpload}
                  onClick={async () => {
                    const seq = storageSeqRef.current
                    const reqId = ++rapidReqRef.current
                    setRapidBusy(true)
                    setRapidWriting(true)
                    try {
                      const res = await api.importRapidFiles(storageId, {
                        dstDirRel: '/' + pathSegs.join('/'),
                        manifest: rapidManifest.trim(),
                      })
                      if (storageSeqRef.current !== seq || rapidReqRef.current !== reqId) return
                      setRapidResults(res.results || [])
                      toast.success(`秒传完成：命中 ${res.matched} · 跳过 ${res.skipped ?? 0} · 未命中 ${res.missed}`)
                      if (res.matched > 0) reloadLiveDir()
                    } catch (e: any) {
                      if (storageSeqRef.current === seq && rapidReqRef.current === reqId) toast.error(`导入失败：${e.message}`)
                    } finally {
                      if (storageSeqRef.current === seq && rapidReqRef.current === reqId) {
                        setRapidBusy(false)
                        setRapidWriting(false)
                      }
                    }
                  }}
                >
                  {rapidBusy ? '秒传中...' : '开始秒传导入'}
                </KButton>
              </div>
              {rapidResults.length > 0 && (
                <div className="max-h-48 divide-y divide-border/70 overflow-y-auto rounded-lg border border-border bg-subtle/40 text-[12px]">
                  {rapidResults.map((r, i) => (
                    <div key={r.name + i} className="flex items-center justify-between gap-2 px-3 py-2">
                      <span className="truncate text-foreground">{r.name}</span>
                      <span className={cn('shrink-0 font-medium', r.skipped ? 'text-muted-foreground' : r.matched ? 'success-text' : 'warning-text')}>
                        {r.skipped ? '已存在（跳过）' : r.matched ? '秒传成功' : r.error || '未命中'}
                      </span>
                    </div>
                  ))}
                </div>
              )}
            </div>
          ) : rapidTab === 'export' ? (
            <div className="space-y-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="text-[12.5px] text-muted-foreground">
                  {selected.size > 0 ? `将导出已选中的 ${selected.size} 项` : `将扫描当前目录（/${pathSegs.join('/')}）`}
                </span>
                <KButton
                  variant="primary"
                  size="sm"
                  disabled={rapidBusy}
                  onClick={async () => {
                    const seq = storageSeqRef.current
                    const reqId = ++rapidReqRef.current
                    setRapidBusy(true)
                    try {
                      const chosenPaths = items.filter(f => selected.has(f.id)).map(f => f.path || '/' + [...pathSegs, f.name].join('/'))
                      const res = await api.exportRapidFiles(storageId, {
                        dirPath: '/' + pathSegs.join('/'),
                        paths: chosenPaths.length > 0 ? chosenPaths : undefined,
                        recursive: true,
                      })
                      if (storageSeqRef.current !== seq || rapidReqRef.current !== reqId) return
                      setRapidExportCas(res.casJson || '')
                      setRapidExportLines(res.lines || '')
                      setRapidExportTruncated(Boolean(res.truncated))
                      if (res.count === 0) {
                        toast.info('当前范围未找到可导出的文件')
                      } else if (res.truncated) {
                        toast.warning(`已导出 ${res.count} 条秒传哈希（已达单次 500 项上限，结果已截断）`)
                      } else if (res.hashBudgetExceeded) {
                        toast.warning(`已导出 ${res.count} 条秒传哈希，部分大文件因超出 8 GB 哈希预算已跳过`)
                      } else {
                        toast.success(`已导出 ${res.count} 条秒传哈希`)
                      }
                    } catch (e: any) {
                      if (storageSeqRef.current === seq && rapidReqRef.current === reqId) toast.error(`导出失败：${e.message}`)
                    } finally {
                      if (storageSeqRef.current === seq && rapidReqRef.current === reqId) setRapidBusy(false)
                    }
                  }}
                >
                  {rapidBusy ? '计算哈希中...' : '生成秒传清单'}
                </KButton>
              </div>
              {rapidExportCas && (
                <div className="space-y-2.5">
                  {rapidExportTruncated && (
                    <div className="rounded-lg border border-[hsl(var(--warning)/0.45)] bg-[hsl(var(--warning-soft))] px-3 py-2 text-[12px] warning-text">
                      已达到单次 500 项导出上限，其余文件未包含。建议缩小至子目录或分批勾选导出。
                    </div>
                  )}
                  <textarea
                    readOnly
                    className="min-h-[120px] w-full rounded-lg border border-border bg-subtle/50 p-3 font-mono text-[11.5px] text-foreground"
                    value={rapidExportCas}
                  />
                  <div className="flex flex-wrap items-center justify-end gap-2">
                    <KButton variant="outline" size="sm" disabled={!rapidExportLines.trim()} onClick={() => void copyText(rapidExportLines, '已复制哈希文本清单')}>
                      复制文本行
                    </KButton>
                    <KButton variant="outline" size="sm" disabled={!rapidExportCas.trim()} onClick={() => void copyText(rapidExportCas, '已复制 .cas JSON')}>
                      复制 .cas
                    </KButton>
                    <KButton
                      variant="primary"
                      size="sm"
                      onClick={() => {
                        const blob = new Blob([rapidExportCas], { type: 'application/json;charset=utf-8' })
                        const url = URL.createObjectURL(blob)
                        const a = document.createElement('a')
                        a.href = url
                        a.download = `${pathSegs[pathSegs.length - 1] || 'cirro'}.cas`
                        a.click()
                        window.setTimeout(() => URL.revokeObjectURL(url), 1000)
                      }}
                    >
                      下载 .cas 文件
                    </KButton>
                  </div>
                </div>
              )}
            </div>
          ) : (
            <div className="space-y-3">
              {!curCaps?.canRapidUpload && (
                <div className="rounded-lg border border-[hsl(var(--warning)/0.45)] bg-[hsl(var(--warning-soft))] px-3 py-2 text-[12px] warning-text">
                  当前目标存储不支持秒传上传；请切换到已登录的 123 云盘或光鸭全能模式存储。
                </div>
              )}
              {localStorages.length === 0 ? (
                <div className="rounded-lg border border-border bg-subtle/40 px-3 py-4 text-center text-[12.5px] text-muted-foreground">
                  暂无本地存储，请先在「设置 → 存储连接」中添加本地存储。
                </div>
              ) : (
                <>
                  <div className="space-y-1">
                    <label className="text-[12.5px] font-medium text-muted-foreground">本地来源存储</label>
                    <KSelect
                      value={rapidSrcStorageId || localStorages[0].id}
                      onValueChange={setRapidSrcStorageId}
                      options={localStorages.map(s => ({ value: s.id, label: s.name }))}
                    />
                  </div>
                  <div className="space-y-1">
                    <label className="text-[12.5px] font-medium text-muted-foreground">本地文件相对路径</label>
                    <KPathInput
                      className="font-mono text-[12px]"
                      value={rapidSrcPath}
                      onChange={setRapidSrcPath}
                      storageId={rapidSrcStorageId || localStorages[0]?.id}
                      mode="file"
                      scene="rapid_file"
                      allowCreateDir={false}
                      placeholder="/电影/Demo.mkv"
                    />
                  </div>
                  <SwitchRow
                    title="未命中时允许实际上传"
                    desc="关闭时仅计算 MD5/GCID 尝试零流量秒传，未命中不消耗上行带宽"
                    checked={rapidAllowRealUpload}
                    onCheckedChange={setRapidAllowRealUpload}
                  />
                  <div className="flex items-center justify-between gap-2">
                    <span className="truncate text-[12px] text-muted-foreground">目标目录：/{pathSegs.join('/')}</span>
                    <KButton
                      variant="primary"
                      size="sm"
                      disabled={rapidBusy || !rapidSrcPath.trim() || !curCaps?.canRapidUpload}
                      onClick={async () => {
                        const seq = storageSeqRef.current
                        const reqId = ++rapidReqRef.current
                        setRapidBusy(true)
                        setRapidWriting(true)
                        setRapidUploadResult(null)
                        try {
                          const res = await api.rapidUploadLocal(storageId, {
                            srcStorageId: rapidSrcStorageId || localStorages[0].id,
                            srcPath: rapidSrcPath.trim(),
                            dstDirRel: '/' + pathSegs.join('/'),
                            allowRealUpload: rapidAllowRealUpload,
                          })
                          if (storageSeqRef.current !== seq || rapidReqRef.current !== reqId) return
                          setRapidUploadResult(res)
                          if (res.rapidHit) {
                            toast.success('秒传命中，已完成零流量入盘')
                            reloadLiveDir()
                          } else if (res.uploaded) {
                            toast.success('已完成实传上传')
                            reloadLiveDir()
                          } else {
                            toast.info(res.message || '秒传未命中（未开启允许实传）')
                          }
                        } catch (e: any) {
                          if (storageSeqRef.current === seq && rapidReqRef.current === reqId) toast.error(`上传失败：${e.message}`)
                        } finally {
                          if (storageSeqRef.current === seq && rapidReqRef.current === reqId) {
                            setRapidBusy(false)
                            setRapidWriting(false)
                          }
                        }
                      }}
                    >
                      {rapidBusy ? '处理中...' : rapidAllowRealUpload ? '秒传或实传上传' : '仅尝试秒传'}
                    </KButton>
                  </div>
                  {rapidUploadResult && (
                    <div className="space-y-1.5 rounded-lg border border-border bg-subtle/50 p-3 text-[12px]">
                      <div className={cn('font-medium', rapidUploadResult.rapidHit || rapidUploadResult.uploaded ? 'success-text' : 'warning-text')}>
                        {rapidUploadResult.rapidHit
                          ? '秒传命中（零流量）'
                          : rapidUploadResult.uploaded
                            ? '实传上传完成'
                            : rapidUploadResult.message || '秒传未命中，已保护流量'}
                      </div>
                      {rapidUploadResult.md5 && (
                        <div className="break-all font-mono text-[11px] text-muted-foreground">MD5: {rapidUploadResult.md5}</div>
                      )}
                      {rapidUploadResult.gcid && (
                        <div className="break-all font-mono text-[11px] text-muted-foreground">GCID: {rapidUploadResult.gcid}</div>
                      )}
                    </div>
                  )}
                </>
              )}
            </div>
          )}
        </div>
      </KDialog>

      <ConfirmModal
        open={Boolean(singleDelTarget)}
        title="确认删除"
        desc={`将删除「${singleDelTarget?.name || ''}」，请确认影响范围后再执行。`}
        confirmText={fsBusy === 'delete' ? '删除中...' : '确认删除'}
        danger
        onCancel={() => { if (fsBusy !== 'delete') setSingleDelTarget(null) }}
        onConfirm={async () => {
          if (!singleDelTarget || fsBusy === 'delete') return
          setFsBusy('delete')
          try {
            if (backendOnline) {
              const targetPath = singleDelTarget.path || '/' + [...pathSegs, singleDelTarget.name].join('/')
              await api.removeFiles(storageId, [targetPath])
              reloadLiveDir()
              setSelected(prev => {
                const next = new Set(prev)
                next.delete(singleDelTarget.id)
                return next
              })
            } else {
              setFilesTree(prev => ({
                ...prev,
                [dirKey]: (prev[dirKey] || rawItems).filter(f => f.id !== singleDelTarget.id),
              }))
              addAudit(`删除了「${singleDelTarget.name}」`, curStorageName)
            }
            toast.success(`已删除「${singleDelTarget.name}」`)
            setSingleDelTarget(null)
          } catch (e: any) {
            toast.error(`删除失败：${e.message}`)
          } finally {
            setFsBusy('')
          }
        }}
      />

      <ConfirmModal
        open={delConfirm}
        title="确认安全删除"
        desc={`将删除选中的 ${selected.size} 个文件/文件夹。请确认影响范围后再执行。`}
        confirmText={fsBusy === 'delete' ? '删除中...' : `删除 ${selected.size} 项`}
        danger
        onCancel={() => { if (fsBusy !== 'delete') setDelConfirm(false) }}
        onConfirm={async () => {
          if (fsBusy === 'delete') return
          const chosen = items.filter(f => selected.has(f.id))
          if (chosen.length === 0) {
            setDelConfirm(false)
            return
          }
          setFsBusy('delete')
          try {
            if (backendOnline) {
              const paths = chosen.map(f => f.path || '/' + [...pathSegs, f.name].join('/'))
              await api.removeFiles(storageId, paths)
              reloadLiveDir()
              setSelected(new Set())
              setDelConfirm(false)
              toast.success(`已删除 ${paths.length} 项`)
              return
            }
            const n = chosen.length
            setFilesTree(prev => ({
              ...prev,
              [dirKey]: (prev[dirKey] || rawItems).filter(f => !selected.has(f.id)),
            }))
            setSelected(new Set())
            setDelConfirm(false)
            addAudit(`删除了 ${n} 个文件项`, curStorageName)
            toast.success(`已删除 ${n} 项`)
          } catch (e: any) {
            toast.error(`删除失败：${e.message}`)
          } finally {
            setFsBusy('')
          }
        }}
      />
    </div>
  )
}
