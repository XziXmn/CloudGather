import React, { createContext, useContext, useEffect, useState } from 'react'
import { api, type LibraryAuditStats, type MediaAssetRow, type MediaWarpConfig, type MediaWarpStats, type StorageCapabilities, type SubscriptionItem } from '@/lib/api'
import { hasRedactedValue } from '@/lib/utils'
import { DEFAULT_GLOBAL_PROXY_URL, MODULE_CATALOG, initialExtensions } from './moduleCatalog'
import { buildNavHash, parseNavHash, readInitialNavState, type NavState } from './navState'
import type {
  AuditEntry,
  BackupSnapshot,
  CleanupItem,
  ExtensionItem,
  LiveLogLine,
  McpClient,
  MediaServer,
  ModuleDef,
  PaletteId,
  RouteId,
  RunRecord,
  StorageConn,
  TaskItem,
} from './types'
import { hydrateTasksFromRuns, mergeRuntimeTaskStats, normalizePipeline, sortStoragesLocalFirst } from './workflowHelpers'

export * from './types'
export { STRM_RENAME_PRESETS, previewStrmRename } from './strmRename'
export {
  ACTION_NODE_TYPES,
  DEFAULT_GLOBAL_PROXY_URL,
  MODIFIERS_BY_NODE,
  MODULE_CATALOG,
  PALETTES,
  STORAGE_DRIVERS,
  STRM_MODE_INFO,
  TASK_STEPS,
} from './moduleCatalog'
export {
  hydrateTasksFromRuns,
  makeDefaultTask,
  mergeRuntimeTaskStats,
  normalizePipeline,
  normalizeWorkflowFromTask,
  projectTaskFromWorkflow,
  sortStoragesLocalFirst,
} from './workflowHelpers'

interface AppContextValue {
  palette: PaletteId
  setPalette: (p: PaletteId) => void
  route: RouteId
  setRoute: (r: RouteId) => void
  compact: boolean
  setCompact: (v: boolean) => void
  schedulerRunning: boolean
  setSchedulerRunning: (v: boolean) => void

  tasks: TaskItem[]
  setTasks: React.Dispatch<React.SetStateAction<TaskItem[]>>
  storages: StorageConn[]
  setStorages: React.Dispatch<React.SetStateAction<StorageConn[]>>
  storageCapabilities: Record<string, StorageCapabilities>
  setStorageCapabilities: React.Dispatch<React.SetStateAction<Record<string, StorageCapabilities>>>
  subscriptions: SubscriptionItem[]
  setSubscriptions: React.Dispatch<React.SetStateAction<SubscriptionItem[]>>
  storageName: (id: string) => string
  flowText: (storageId: string, path: string) => string

  extensions: ExtensionItem[]
  setExtensions: React.Dispatch<React.SetStateAction<ExtensionItem[]>>
  webhookToken: string
  setWebhookToken: (t: string) => void

  runs: RunRecord[]
  setRuns: React.Dispatch<React.SetStateAction<RunRecord[]>>
  liveLogs: LiveLogLine[]
  setLiveLogs: React.Dispatch<React.SetStateAction<LiveLogLine[]>>
  cleanupQueue: CleanupItem[]
  setCleanupQueue: React.Dispatch<React.SetStateAction<CleanupItem[]>>
  auditLog: AuditEntry[]
  setAuditLog: React.Dispatch<React.SetStateAction<AuditEntry[]>>

  mediaWarp: MediaWarpConfig
  setMediaWarp: React.Dispatch<React.SetStateAction<MediaWarpConfig>>
  mediaWarpStats: MediaWarpStats
  setMediaWarpStats: React.Dispatch<React.SetStateAction<MediaWarpStats>>
  hasAdminPass: boolean
  setHasAdminPass: (v: boolean) => void
  hasTmdbKey: boolean
  setHasTmdbKey: (v: boolean) => void
  hasBangumiToken: boolean
  setHasBangumiToken: (v: boolean) => void
  hasFanartKey: boolean
  setHasFanartKey: (v: boolean) => void
  hasMetaAiKey: boolean
  setHasMetaAiKey: (v: boolean) => void
  hasTgBridgeToken: boolean
  setHasTgBridgeToken: (v: boolean) => void
  hasTgIngestSecret: boolean
  setHasTgIngestSecret: (v: boolean) => void
  hasNotifyTgToken: boolean
  setHasNotifyTgToken: (v: boolean) => void
  metadataCacheCount: number
  setMetadataCacheCount: (v: number) => void
  mediaAssets: MediaAssetRow[]
  setMediaAssets: React.Dispatch<React.SetStateAction<MediaAssetRow[]>>
  auditStats: LibraryAuditStats
  setAuditStats: React.Dispatch<React.SetStateAction<LibraryAuditStats>>
  backendOnline: boolean
  bootstrapped: boolean
  refreshBootstrap: () => Promise<boolean>
  appVersion: string
  configPath: string
  capabilitiesCount: number
  moduleCatalog: ModuleDef[]
  sampleUrl: string
  setSampleUrl: React.Dispatch<React.SetStateAction<string>>
  systemSettings: Record<string, any>
  setSystemSettings: React.Dispatch<React.SetStateAction<Record<string, any>>>
  mediaServers: MediaServer[]
  setMediaServers: React.Dispatch<React.SetStateAction<MediaServer[]>>
  mcpEnabled: boolean
  setMcpEnabled: (v: boolean) => void
  mcpClients: McpClient[]
  setMcpClients: React.Dispatch<React.SetStateAction<McpClient[]>>
  backups: BackupSnapshot[]
  setBackups: React.Dispatch<React.SetStateAction<BackupSnapshot[]>>

  taskModal: { open: boolean; editing: TaskItem | null; preset?: { name: string; srcStorage: string; srcPath: string } }
  openNewTask: (preset?: { name: string; srcStorage: string; srcPath: string }) => void
  openEditTask: (task: TaskItem) => void
  closeTaskModal: () => void

  storageModal: { open: boolean; editing: StorageConn | null }
  openNewStorage: () => void
  openEditStorage: (s: StorageConn) => void
  closeStorageModal: () => void

  settingsTab: string
  setSettingsTab: (t: string) => void
  playbackSub: 'gateway' | 'proxy' | 'cache'
  setPlaybackSub: (s: 'gateway' | 'proxy' | 'cache') => void
  pluginCategory: 'all' | 'source' | 'metaSource' | 'processor'
  setPluginCategory: (c: 'all' | 'source' | 'metaSource' | 'processor') => void
  filesMode: 'browse' | 'audit'
  setFilesMode: (m: 'browse' | 'audit') => void
  openPluginId: string | null
  setOpenPluginId: (id: string | null) => void
  logTab: string
  setLogTab: (t: string) => void
}

const AppContext = createContext<AppContextValue | null>(null)

export function AppProvider({ children }: { children: React.ReactNode }) {
  const initialNav = React.useMemo(() => readInitialNavState(), [])
  const [palette, setPaletteState] = useState<PaletteId>(() => {
    try {
      const saved = localStorage.getItem('cirro_palette') as PaletteId | null
      if (saved && ['sky', 'morandi', 'chinese', 'dark'].includes(saved)) return saved
    } catch { /* ignore */ }
    return 'sky'
  })
  const [route, setRoute] = useState<RouteId>(initialNav.route)
  const [compact, setCompactState] = useState(() => {
    try { return localStorage.getItem('cirro_compact') === 'true' } catch { return false }
  })
  const [schedulerRunning, setSchedulerRunning] = useState(true)

  const [tasks, setTasks] = useState<TaskItem[]>([])
  const [storages, setStorages] = useState<StorageConn[]>([])
  const [storageCapabilities, setStorageCapabilities] = useState<Record<string, StorageCapabilities>>({})
  const [subscriptions, setSubscriptions] = useState<SubscriptionItem[]>([])
  const [extensions, setExtensions] = useState<ExtensionItem[]>(initialExtensions)
  const [webhookToken, setWebhookToken] = useState('')

  const [runs, setRunsState] = useState<RunRecord[]>([])
  const runsRef = React.useRef<RunRecord[]>([])
  const setRuns = React.useCallback<React.Dispatch<React.SetStateAction<RunRecord[]>>>(action => {
    const next = typeof action === 'function' ? action(runsRef.current) : action
    runsRef.current = next
    setRunsState(next)
  }, [])
  const [liveLogs, setLiveLogs] = useState<LiveLogLine[]>([])
  const [cleanupQueue, setCleanupQueue] = useState<CleanupItem[]>([])
  const [auditLog, setAuditLog] = useState<AuditEntry[]>([])
  const [mediaWarp, setMediaWarp] = useState<MediaWarpConfig>({
    enabled: true,
    signEnabled: true,
    ttl: '6h',
    lanBypass: true,
    linkMode: 'fileid',
    baseUrl: typeof window !== 'undefined' && /^https?:\/\//i.test(window.location.origin) ? window.location.origin : 'http://127.0.0.1:8086',
    baseUrlAuto: true,
    proxyEnabled: false,
    proxyBind: '0.0.0.0',
    proxyPort: 8097,
    proxyUpstream: 'http://127.0.0.1:8096',
    proxyInstances: [],
    disableTranscode: true,
    forceDirectPlay: true,
    prewarm: true,
    infuseIsoFix: true,
    pathMappings: [{ serverPrefix: '/media', storageId: 'local-default', storagePrefix: '/' }],
    clientFilterMode: 'off',
    clientFilterList: ['Infuse', 'VidHub', 'SenPlayer', 'Fileball', 'PotPlayer'],
    imageCacheEnabled: true,
    imageCacheTtl: '72h',
    imageMemMaxMb: 64,
    imageDiskEnabled: true,
    imageDiskMaxMb: 512,
    imageOriginal: false,
    strmFinalUrl: false,
    subtitleCacheEnabled: true,
    subtitleCacheTtl: '2h',
    subtitleMemMaxMb: 16,
    subtitleDiskEnabled: true,
    subtitleDiskMaxMb: 128,
    subtitleTranscodeEnabled: true,
    subtitleSrt2Ass: true,
    subtitleVtt2Ass: true,
    subtitleRewritePlaybackInfo: true,
    subtitleAssStyle: [
      'Format: Name, Fontname, Fontsize, PrimaryColour, SecondaryColour, OutlineColour, BackColour, Bold, Italic, Underline, StrikeOut, ScaleX, ScaleY, Spacing, Angle, BorderStyle, Outline, Shadow, Alignment, MarginL, MarginR, MarginV, Encoding',
      'Style: Default,楷体,20,&H03FFFFFF,&H00FFFFFF,&H00000000,&H02000000,-1,0,0,0,100,100,0,0,1,1.5,0.5,2,10,10,12,1',
    ],
  })
  const [mediaWarpStats, setMediaWarpStats] = useState<MediaWarpStats>({
    totalRequests: 0,
    cacheHits: 0,
    cacheMisses: 0,
    cacheHitRate: '0.0%',
    redirected302: 0,
    blockedClients: 0,
    proxyRunning: false,
    proxyListenAddr: '',
    proxyUpstream: 'http://127.0.0.1:8096',
    savedApiCalls: 0,
    imageMemHits: 0,
    imageDiskHits: 0,
    imageMisses: 0,
    imageHitRate: '0.0%',
    imageMemBytes: 0,
    imageDiskBytes: 0,
    imageEntries: 0,
    subtitleMemHits: 0,
    subtitleDiskHits: 0,
    subtitleMisses: 0,
    subtitleHitRate: '0.0%',
    subtitleTranscoded: 0,
    subtitleMemBytes: 0,
    subtitleDiskBytes: 0,
    subtitleEntries: 0,
  })
  const [mediaAssets, setMediaAssets] = useState<MediaAssetRow[]>([])
  const [auditStats, setAuditStats] = useState<LibraryAuditStats>({ total: 0, ok: 0, duplicate: 0, deadLink: 0, unmatched: 0, missing: 0 })
  const [backendOnline, setBackendOnline] = useState(false)
  const [bootstrapped, setBootstrapped] = useState(false)
  const [appVersion, setAppVersion] = useState('v2.0.0-beta.5')
  const [configPath, setConfigPath] = useState('v2-data')
  const [capabilitiesCount, setCapabilitiesCount] = useState(46)
  const [hasAdminPass, setHasAdminPass] = useState(false)
  const [hasTmdbKey, setHasTmdbKey] = useState(false)
  const [hasBangumiToken, setHasBangumiToken] = useState(false)
  const [hasFanartKey, setHasFanartKey] = useState(false)
  const [hasMetaAiKey, setHasMetaAiKey] = useState(false)
  const [hasTgBridgeToken, setHasTgBridgeToken] = useState(false)
  const [hasTgIngestSecret, setHasTgIngestSecret] = useState(false)
  const [hasNotifyTgToken, setHasNotifyTgToken] = useState(false)
  const [metadataCacheCount, setMetadataCacheCount] = useState(0)
  const [moduleCatalog, setModuleCatalog] = useState<ModuleDef[]>(MODULE_CATALOG)
  const [sampleUrl, setSampleUrl] = useState('')
  const [systemSettings, setSystemSettings] = useState<Record<string, any>>({
    schedulerRunning: true,
    maxRetries: 3,
    maxStorages: 2,
    maxTasks: 4,
    heartbeatGuard: true,
    globalCleanup: true,
    proxyUrl: DEFAULT_GLOBAL_PROXY_URL,
    strmRootDir: '/strm',
    mediaExts: ['mkv', 'mp4', 'mov', 'avi', 'ts', 'm2ts', 'iso', 'flv', 'wmv', 'webm', 'rmvb'],
    mediaMinSizeMb: 0,
    copyExts: ['srt', 'ass', 'ssa', 'vtt', 'jpg', 'jpeg', 'png', 'webp', 'nfo'],
    urlEncode: true,
    tmdbApiKey: '',
    tmdbLang: 'zh-CN',
    bangumiToken: '',
    metaAiBaseUrl: '',
    metaAiModel: '',
    metaAiTranslateEnabled: false,
    metaAiScrapeEnabled: false,
    metaAiSubReviewEnabled: false,
    metaAiUseProxy: true,
    metaAiProxyUrl: '',
    metaAiTimeoutSec: 30,
    authEnabled: false,
    mcpEnabled: true,
    webhookToken: '',
    webhookDebounceSec: 2,
    webhookDelaySec: 0,
    embyStrmPrefix: '/strm',
    cd2Enabled: false,
    cd2Mappings: [],
    mpEnabled: false,
    mpMappings: [],
    embyDeleteSync: false,
    defaultScanConc: 3,
    defaultSubConc: 2,
    defaultDelayMs: 300,
    defaultJitter: true,
    defaultIgnoreRegex: '(^|/)@eaDir($|/)',
    defaultBlockOnError: true,
    defaultBlockFlatConflict: true,
    defaultMaxDeletePct: 30,
    defaultMinFileCount: 100,
    defaultGraceRuns: 3,
  })

  const syncSeqRef = React.useRef(0)
  const logSeqRef = React.useRef(1)
  const resyncTimerRef = React.useRef<number | null>(null)
  const refreshBootstrapRef = React.useRef<() => Promise<boolean>>(async () => false)

  const attachLogSeq = (line: LiveLogLine): LiveLogLine =>
    line.id != null || line._seq != null ? line : { ...line, _seq: logSeqRef.current++ }

  const refreshBootstrap = React.useCallback(() => refreshBootstrapRef.current(), [])

  useEffect(() => {
    let active = true
    let es: EventSource | null = null
    let hasConnectedOnce = false
    let unauthStopped = false
    let bootstrapFailCount = 0
    let retryTimer: number | null = null
    let retryAttempt = 0
    const RETRY_DELAYS_MS = [2000, 5000, 10000, 20000]
    let sseReconnectTimer: number | null = null
    let unauthRecheckTimer: number | null = null
    let sseRetryAttempt = 0
    let sseErrCount = 0
    const SSE_RETRY_DELAYS_MS = [2000, 5000, 10000, 20000]

    const onUnauth = () => {
      unauthStopped = true
      if (retryTimer != null) {
        window.clearTimeout(retryTimer)
        retryTimer = null
      }
      if (sseReconnectTimer != null) {
        window.clearTimeout(sseReconnectTimer)
        sseReconnectTimer = null
      }
      if (unauthRecheckTimer != null) {
        window.clearTimeout(unauthRecheckTimer)
        unauthRecheckTimer = null
      }
      if (resyncTimerRef.current != null) {
        window.clearTimeout(resyncTimerRef.current)
        resyncTimerRef.current = null
      }
      es?.close()
      es = null
    }
    window.addEventListener('cirro:unauthorized', onUnauth)

    const applyBootstrapSnapshot = (data: Record<string, any>) => {
      if (data.version) setAppVersion(String(data.version))
      if (data.configPath) setConfigPath(String(data.configPath))
      if (typeof data.capabilities === 'number') setCapabilitiesCount(data.capabilities)
      if (Array.isArray(data.modules) && data.modules.length > 0) setModuleCatalog(data.modules)
      if (data.sampleUrl) setSampleUrl(String(data.sampleUrl))
      if (Array.isArray(data.storages)) setStorages(sortStoragesLocalFirst(data.storages))
      if (data.storageCapabilities && typeof data.storageCapabilities === 'object') {
        setStorageCapabilities(data.storageCapabilities as Record<string, StorageCapabilities>)
      }
      if (Array.isArray(data.subscriptions)) setSubscriptions(data.subscriptions)
      if (Array.isArray(data.pipelines)) {
        const nextTasks = data.pipelines.map(normalizePipeline)
        const nextRuns = Array.isArray(data.runs) ? data.runs : []
        setTasks(prev => {
          const hydrated = hydrateTasksFromRuns(nextTasks, nextRuns)
          const prevMap = new Map(prev.map(t => [t.id, t]))
          return hydrated.map(t => mergeRuntimeTaskStats(t, prevMap.get(t.id)))
        })
      }
      if (Array.isArray(data.plugins)) setExtensions(data.plugins)
      if (Array.isArray(data.runs)) setRuns(data.runs)
      if (Array.isArray(data.logs)) setLiveLogs((data.logs as LiveLogLine[]).map(attachLogSeq))
      if (Array.isArray(data.cleanup)) setCleanupQueue(data.cleanup)
      if (Array.isArray(data.audit)) setAuditLog(data.audit)
      if (Array.isArray(data.mcpClients)) setMcpClients(data.mcpClients)
      if (Array.isArray(data.backups)) setBackups(data.backups)
      if (Array.isArray(data.mediaServers)) setMediaServers(data.mediaServers)
      if (data.settings) {
        // Deep-compare so SSE reconnects never replace object identity and clobber unsaved form drafts.
        const nextSettingsJson = JSON.stringify(data.settings)
        setSystemSettings((prev: Record<string, any>) => (JSON.stringify(prev) === nextSettingsJson ? prev : data.settings))
        if (typeof data.settings.schedulerRunning === 'boolean') setSchedulerRunning(data.settings.schedulerRunning)
        if (typeof data.settings.mcpEnabled === 'boolean') setMcpEnabled(data.settings.mcpEnabled)
      }
      const rawWhTok = typeof data.webhookToken === 'string' ? data.webhookToken : data.settings?.webhookToken
      if (rawWhTok && !hasRedactedValue(rawWhTok)) {
        setWebhookToken(String(rawWhTok))
      }
      if (data.mediawarp) {
        const nextMwJson = JSON.stringify(data.mediawarp)
        setMediaWarp(prev => (JSON.stringify(prev) === nextMwJson ? prev : data.mediawarp))
      }
      if (data.mediawarpStats) setMediaWarpStats(data.mediawarpStats)
      if (typeof data.hasAdminPass === 'boolean') setHasAdminPass(data.hasAdminPass)
      if (typeof data.hasTmdbKey === 'boolean') setHasTmdbKey(data.hasTmdbKey)
      if (typeof data.hasBangumiToken === 'boolean') setHasBangumiToken(data.hasBangumiToken)
      if (typeof data.hasFanartKey === 'boolean') setHasFanartKey(data.hasFanartKey)
      if (typeof data.hasMetaAiKey === 'boolean') setHasMetaAiKey(data.hasMetaAiKey)
      if (typeof data.hasTgBridgeToken === 'boolean') setHasTgBridgeToken(data.hasTgBridgeToken)
      if (typeof data.hasTgIngestSecret === 'boolean') setHasTgIngestSecret(data.hasTgIngestSecret)
      if (typeof data.hasNotifyTgToken === 'boolean') setHasNotifyTgToken(data.hasNotifyTgToken)
      if (typeof data.metadataCacheCount === 'number') setMetadataCacheCount(data.metadataCacheCount)
      if (Array.isArray(data.assets)) {
        setMediaAssets(data.assets)
      }
      if (data.auditStats && typeof data.auditStats === 'object') {
        setAuditStats(data.auditStats as LibraryAuditStats)
      } else if (Array.isArray(data.assets)) {
        const st: LibraryAuditStats = { total: data.assets.length, ok: 0, duplicate: 0, deadLink: 0, unmatched: 0, missing: 0 }
        for (const a of data.assets as MediaAssetRow[]) {
          if (a.state === 'OK') st.ok++
          else if (a.state === 'DUPLICATE') st.duplicate++
          else if (a.state === 'DEAD_LINK') st.deadLink++
          else if (a.state === 'UNMATCHED') st.unmatched++
          else if (a.state === 'MISSING') st.missing++
        }
        setAuditStats(st)
      }
    }

    let inflightBootstrap: Promise<boolean> | null = null
    const doRefreshBootstrap = (): Promise<boolean> => {
      if (inflightBootstrap) return inflightBootstrap
      const seq = ++syncSeqRef.current
      inflightBootstrap = (async () => {
        try {
          const fresh = await api.bootstrap()
          if (!active || seq !== syncSeqRef.current) return false
          unauthStopped = false
          bootstrapFailCount = 0
          sseRetryAttempt = 0
          setBackendOnline(true)
          applyBootstrapSnapshot(fresh)
          setBootstrapped(true)
          return true
        } catch (err: any) {
          if (err?.status === 401) {
            onUnauth()
          } else {
            bootstrapFailCount += 1
            if (bootstrapFailCount >= 2) setBackendOnline(false)
          }
          return false
        } finally {
          inflightBootstrap = null
        }
      })()
      return inflightBootstrap
    }

    const scheduleReconnectSync = () => {
      if (resyncTimerRef.current != null) window.clearTimeout(resyncTimerRef.current)
      resyncTimerRef.current = window.setTimeout(() => {
        resyncTimerRef.current = null
        if (!active) return
        void doRefreshBootstrap()
      }, 1500)
    }

    const ensureSSE = () => {
      if (!active || es || unauthStopped) return
      sseErrCount = 0
      if (sseReconnectTimer != null) {
        window.clearTimeout(sseReconnectTimer)
        sseReconnectTimer = null
      }
      try {
        const curEs = new EventSource('/api/v2/events')
        es = curEs
        const scheduleSSEReconnect = () => {
          if (!active || unauthStopped || sseReconnectTimer != null) return
          const delay = SSE_RETRY_DELAYS_MS[Math.min(sseRetryAttempt++, SSE_RETRY_DELAYS_MS.length - 1)]
          sseReconnectTimer = window.setTimeout(() => {
            sseReconnectTimer = null
            if (!active || unauthStopped) return
            ensureSSE()
          }, delay)
        }
        curEs.onerror = () => {
          if (!active || unauthStopped || es !== curEs) return
          sseErrCount += 1
          if (curEs.readyState === EventSource.CLOSED || sseErrCount >= 2) {
            curEs.close()
            es = null
            if (sseReconnectTimer != null) return
            void api.authMe()
              .then(me => {
                if (!active || unauthStopped) return
                if (me?.authEnabled && !me?.authenticated) {
                  // Short grace re-check prevents kicking the admin tab during PUT /settings Set-Cookie race.
                  if (unauthRecheckTimer != null) window.clearTimeout(unauthRecheckTimer)
                  unauthRecheckTimer = window.setTimeout(() => {
                    unauthRecheckTimer = null
                    if (!active || unauthStopped) return
                    void api.authMe()
                      .then(me2 => {
                        if (!active || unauthStopped) return
                        if (me2?.authEnabled && !me2?.authenticated) {
                          window.dispatchEvent(new CustomEvent('cirro:unauthorized'))
                        } else {
                          scheduleSSEReconnect()
                        }
                      })
                      .catch(() => {
                        if (!active || unauthStopped) return
                        scheduleSSEReconnect()
                      })
                  }, 350)
                  return
                }
                scheduleSSEReconnect()
              })
              .catch(() => {
                if (!active || unauthStopped) return
                if (sseRetryAttempt >= 2) setBackendOnline(false)
                scheduleSSEReconnect()
              })
          }
        }
        curEs.addEventListener('ready', () => {
          sseRetryAttempt = 0
          sseErrCount = 0
          setBackendOnline(true)
          if (hasConnectedOnce) {
            scheduleReconnectSync()
          }
          hasConnectedOnce = true
        })
        curEs.addEventListener('resync', () => {
          scheduleReconnectSync()
        })
        curEs.addEventListener('log', evt => {
          try {
            const parsed = JSON.parse((evt as MessageEvent).data)
            const line = parsed?.data as LiveLogLine | undefined
            if (line) {
              const withSeq = attachLogSeq(line)
              setLiveLogs(prev => {
                if (withSeq.id && prev.some(x => x.id === withSeq.id)) return prev
                return [withSeq, ...prev].slice(0, 200)
              })
            }
          } catch { /* ignore */ }
        })
        curEs.addEventListener('subscription', evt => {
          try {
            const parsed = JSON.parse((evt as MessageEvent).data)
            const subItem = parsed?.data
            if (!subItem?.id) return
            if (subItem.deleted) {
              setSubscriptions(prev => prev.filter(x => x.id !== subItem.id))
            } else {
              setSubscriptions(prev =>
                prev.some(x => x.id === subItem.id)
                  ? prev.map(x => (x.id === subItem.id ? { ...x, ...subItem } : x))
                  : [subItem as SubscriptionItem, ...prev],
              )
            }
          } catch { /* ignore */ }
        })
        curEs.addEventListener('pipeline', evt => {
          try {
            const parsed = JSON.parse((evt as MessageEvent).data)
            const p = parsed?.data
            if (p?.id) {
              if (p.deleted) {
                setTasks(prev => prev.filter(t => t.id !== p.id))
                return
              }
              setTasks(prev => {
                const exists = prev.some(t => t.id === p.id)
                if (!exists) {
                  return p.name ? [normalizePipeline(p), ...prev] : prev
                }
                return prev.map(t => {
                  if (t.id !== p.id) return t
                  const becameRunning = t.status !== 'running' && p.status === 'running'
                  return normalizePipeline({
                    ...t,
                    ...p,
                    ...(becameRunning
                      ? {
                          progress: p.progress ?? 0,
                          done: p.done ?? 0,
                          total: p.total ?? 0,
                          ok: p.ok ?? 0,
                          skip: p.skip ?? 0,
                          fail: p.fail ?? 0,
                          speed: p.speed ?? '',
                          currentFile: p.currentFile ?? '',
                        }
                      : {}),
                  })
                })
              })
            }
          } catch { /* ignore */ }
        })
        curEs.addEventListener('run', evt => {
          try {
            const parsed = JSON.parse((evt as MessageEvent).data)
            const r = parsed?.data
            if (r?.id) {
              const prevRuns = runsRef.current
              const idx = prevRuns.findIndex(x => x.id === r.id)
              const prevRow = idx >= 0 ? prevRuns[idx] : undefined
              const nextRuns = idx >= 0
                ? prevRuns.map((x, i) => (i === idx ? { ...x, ...r } : x))
                : [r, ...prevRuns].slice(0, 100)
              let skipTaskUpdate = false
              if (r.taskId && r.status && r.status !== 'running' && r.status !== 'queued') {
                const hasOtherRunning = nextRuns.some(x => x.id !== r.id && x.taskId === r.taskId && x.status === 'running')
                const wasQueuedCancel = r.status === 'cancelled' && (r.duration === '排队中' || prevRow?.status === 'queued')
                if (hasOtherRunning || wasQueuedCancel) {
                  skipTaskUpdate = true
                }
              }
              runsRef.current = nextRuns
              setRunsState(nextRuns)
              if (r.taskId && r.status && r.status !== 'running' && r.status !== 'queued' && !skipTaskUpdate) {
                setTasks(prev =>
                  prev.map(t => {
                    if (t.id !== r.taskId) return t
                    if (r.status === 'cancelled' && r.duration === '排队中' && t.status === 'running') return t
                    const ok = r.ok ?? t.ok
                    const skip = r.skip ?? t.skip
                    const fail = r.fail ?? t.fail
                    const sum = ok + skip + fail
                    return {
                      ...t,
                      status:
                        r.status === 'ok'
                          ? (t.enabled ? 'idle' : 'paused')
                          : r.status === 'error'
                            ? 'error'
                            : r.status === 'offline'
                              ? 'offline'
                              : r.status === 'cancelled'
                                ? (t.enabled ? 'idle' : 'paused')
                                : t.status,
                      ok,
                      skip,
                      fail,
                      done: sum,
                      total: sum,
                      progress: sum > 0 ? 100 : (r.status === 'ok' ? 100 : 0),
                      lastRun: r.start || t.lastRun,
                      currentFile: '',
                      speed: '',
                      activeStep: undefined,
                    }
                  }),
                )
              }
            }
          } catch { /* ignore */ }
        })
      } catch { /* ignore */ }
    }

    refreshBootstrapRef.current = async () => {
      const ok = await doRefreshBootstrap()
      if (ok) ensureSSE()
      return ok
    }

    const initialLoad = () => {
      if (!active) return
      void doRefreshBootstrap().then(ok => {
        if (!active) return
        if (ok) {
          ensureSSE()
          return
        }
        if (unauthStopped) return
        const delay = RETRY_DELAYS_MS[Math.min(retryAttempt++, RETRY_DELAYS_MS.length - 1)]
        retryTimer = window.setTimeout(initialLoad, delay)
      })
    }

    initialLoad()

    return () => {
      active = false
      if (retryTimer != null) window.clearTimeout(retryTimer)
      if (sseReconnectTimer != null) {
        window.clearTimeout(sseReconnectTimer)
        sseReconnectTimer = null
      }
      if (unauthRecheckTimer != null) {
        window.clearTimeout(unauthRecheckTimer)
        unauthRecheckTimer = null
      }
      if (resyncTimerRef.current != null) {
        window.clearTimeout(resyncTimerRef.current)
        resyncTimerRef.current = null
      }
      window.removeEventListener('cirro:unauthorized', onUnauth)
      es?.close()
    }
  }, [])
  const [mediaServers, setMediaServers] = useState<MediaServer[]>([])
  const [mcpEnabled, setMcpEnabled] = useState(true)
  const [mcpClients, setMcpClients] = useState<McpClient[]>([])
  const [backups, setBackups] = useState<BackupSnapshot[]>([])

  const [taskModal, setTaskModal] = useState<AppContextValue['taskModal']>({ open: false, editing: null })
  const [storageModal, setStorageModal] = useState<AppContextValue['storageModal']>({ open: false, editing: null })
  const [settingsTab, setSettingsTab] = useState(initialNav.settingsTab)
  const [playbackSub, setPlaybackSub] = useState<NavState['playbackSub']>(initialNav.playbackSub)
  React.useEffect(() => {
    try { sessionStorage.removeItem('cirro_restore_return') } catch { /* ignore */ }
  }, [])
  const [pluginCategory, setPluginCategory] = useState<NavState['pluginCategory']>(initialNav.pluginCategory)
  const [filesMode, setFilesMode] = useState<'browse' | 'audit'>('browse')
  const [openPluginId, setOpenPluginId] = useState<string | null>(null)
  const [logTab, setLogTab] = useState(initialNav.logTab)

  // Persist current page & sub-tab (excluding filesMode/path so Files always refreshes back to root).
  React.useEffect(() => {
    const nav: NavState = { route, settingsTab, playbackSub, pluginCategory, logTab }
    try { localStorage.setItem('cirro_nav_state', JSON.stringify(nav)) } catch { /* ignore */ }
    const nextHash = buildNavHash(nav)
    if (typeof window !== 'undefined' && window.location.hash !== nextHash) {
      try { window.history.replaceState(null, '', nextHash) } catch { /* ignore */ }
    }
  }, [route, settingsTab, playbackSub, pluginCategory, logTab])

  React.useEffect(() => {
    const onHashChange = () => {
      const parsed = parseNavHash(window.location.hash)
      if (parsed.route) setRoute(parsed.route)
      if (parsed.route === 'settings') {
        if (parsed.settingsTab) setSettingsTab(parsed.settingsTab)
        if (parsed.settingsTab === 'playback') setPlaybackSub(parsed.playbackSub || 'gateway')
      }
      if (parsed.route === 'plugins') {
        setPluginCategory(parsed.pluginCategory || 'all')
      }
      if (parsed.route === 'logs') {
        setLogTab(parsed.logTab || 'all')
      }
    }
    window.addEventListener('hashchange', onHashChange)
    return () => window.removeEventListener('hashchange', onHashChange)
  }, [])

  const setPalette = (p: PaletteId) => {
    setPaletteState(p)
    try { localStorage.setItem('cirro_palette', p) } catch { /* ignore */ }
    document.documentElement.dataset.palette = p
    document.documentElement.dataset.theme = p === 'dark' ? 'dark' : 'light'
    document.documentElement.classList.toggle('dark', p === 'dark')
  }

  const setCompact = (v: boolean) => {
    setCompactState(v)
    try { localStorage.setItem('cirro_compact', v ? 'true' : 'false') } catch { /* ignore */ }
    document.documentElement.dataset.compact = v ? 'true' : 'false'
  }

  useEffect(() => {
    document.documentElement.dataset.palette = palette
    document.documentElement.dataset.theme = palette === 'dark' ? 'dark' : 'light'
    document.documentElement.classList.toggle('dark', palette === 'dark')
    document.documentElement.dataset.compact = compact ? 'true' : 'false'
  }, [])

  const storageName = (id: string) => storages.find(s => s.id === id)?.name || '未指定'
  const flowText = (storageId: string, path: string) => {
    const segs = (path || '').split('/').filter(Boolean)
    return segs.length ? `${storageName(storageId)} / ${segs.join(' / ')}` : storageName(storageId)
  }

  return (
    <AppContext.Provider
      value={{
        palette, setPalette,
        route, setRoute,
        compact, setCompact,
        schedulerRunning, setSchedulerRunning,
        tasks, setTasks,
        storages, setStorages,
        storageCapabilities, setStorageCapabilities,
        subscriptions, setSubscriptions,
        storageName, flowText,
        extensions, setExtensions,
        webhookToken, setWebhookToken,
        runs, setRuns,
        liveLogs, setLiveLogs,
        cleanupQueue, setCleanupQueue,
        auditLog, setAuditLog,
        mediaWarp, setMediaWarp,
        mediaWarpStats, setMediaWarpStats,
        hasAdminPass, setHasAdminPass,
        hasTmdbKey, setHasTmdbKey,
        hasBangumiToken, setHasBangumiToken,
        hasFanartKey, setHasFanartKey,
        hasMetaAiKey, setHasMetaAiKey,
        hasTgBridgeToken, setHasTgBridgeToken,
        hasTgIngestSecret, setHasTgIngestSecret,
        hasNotifyTgToken, setHasNotifyTgToken,
        metadataCacheCount, setMetadataCacheCount,
        mediaAssets, setMediaAssets,
        auditStats, setAuditStats,
        backendOnline,
        bootstrapped,
        refreshBootstrap,
        appVersion,
        configPath,
        capabilitiesCount,
        moduleCatalog,
        sampleUrl,
        setSampleUrl,
        systemSettings,
        setSystemSettings,
        mediaServers, setMediaServers,
        mcpEnabled, setMcpEnabled,
        mcpClients, setMcpClients,
        backups, setBackups,
        taskModal,
        openNewTask: (preset) => setTaskModal({ open: true, editing: null, preset }),
        openEditTask: (editing) => setTaskModal({ open: true, editing }),
        closeTaskModal: () => setTaskModal({ open: false, editing: null }),
        storageModal,
        openNewStorage: () => setStorageModal({ open: true, editing: null }),
        openEditStorage: (editing) => setStorageModal({ open: true, editing }),
        closeStorageModal: () => setStorageModal({ open: false, editing: null }),
        settingsTab, setSettingsTab,
        playbackSub, setPlaybackSub,
        pluginCategory, setPluginCategory,
        filesMode, setFilesMode,
        openPluginId, setOpenPluginId,
        logTab, setLogTab,
      }}
    >
      {children}
    </AppContext.Provider>
  )
}

export function useApp() {
  const ctx = useContext(AppContext)
  if (!ctx) throw new Error('useApp must be used inside AppProvider')
  return ctx
}
