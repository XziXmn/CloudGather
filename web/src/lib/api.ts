/* Cirro V2 REST & SSE Client (gracefully optional when running frontend standalone) */

export interface MediaWarpLogEntry {
  id: number
  time: string
  ts?: number
  level: 'info' | 'ok' | 'warn' | 'err'
  kind: '302' | 'proxy' | 'image' | 'subtitle' | 'blocked' | 'system'
  instance: string
  method: string
  path: string
  client?: string
  status: number
  cache?: string
  durationMs: number
  detail?: string
}

export interface ProxyInstance {
  id: string
  name: string
  enabled: boolean
  bind?: string
  port: number
  mediaServerId?: string
  upstream: string
  serverType?: string
}

interface ProxyInstanceStatus {
  id: string
  name: string
  listenAddr: string
  upstream: string
  serverType?: string
  running: boolean
  error?: string
}

export interface MediaWarpConfig {
  enabled: boolean
  signEnabled: boolean
  ttl: string
  lanBypass: boolean
  linkMode: string
  baseUrl: string
  baseUrlAuto?: boolean
  proxyEnabled: boolean
  proxyBind?: string
  proxyPort: number
  proxyUpstream: string
  proxyInstances?: ProxyInstance[]
  disableTranscode: boolean
  forceDirectPlay: boolean
  prewarm: boolean
  infuseIsoFix: boolean
  pathMappings: Array<{ serverPrefix: string; storageId: string; storagePrefix: string }>
  clientFilterMode: 'off' | 'whitelist' | 'blacklist'
  clientFilterList: string[]
  imageCacheEnabled: boolean
  imageCacheTtl: string
  imageMemMaxMb: number
  imageDiskEnabled: boolean
  imageDiskMaxMb: number
  imageOriginal?: boolean
  strmFinalUrl?: boolean
  cacheDir?: string
  subtitleCacheEnabled: boolean
  subtitleCacheTtl: string
  subtitleMemMaxMb: number
  subtitleDiskEnabled: boolean
  subtitleDiskMaxMb: number
  subtitleTranscodeEnabled: boolean
  subtitleSrt2Ass: boolean
  subtitleVtt2Ass: boolean
  subtitleRewritePlaybackInfo: boolean
  subtitleAssStyle: string[]
}

export interface MediaWarpStats {
  totalRequests: number
  cacheHits: number
  cacheMisses: number
  cacheHitRate: string
  redirected302: number
  blockedClients: number
  proxyRunning: boolean
  proxyListenAddr: string
  proxyUpstream: string
  proxyInstances?: ProxyInstanceStatus[]
  savedApiCalls: number
  imageMemHits: number
  imageDiskHits: number
  imageMisses: number
  imageHitRate: string
  imageMemBytes: number
  imageDiskBytes: number
  imageEntries: number
  subtitleMemHits: number
  subtitleDiskHits: number
  subtitleMisses: number
  subtitleHitRate: string
  subtitleTranscoded: number
  subtitleMemBytes: number
  subtitleDiskBytes: number
  subtitleEntries: number
}

export interface LibraryAuditStats {
  total: number
  ok: number
  duplicate: number
  deadLink: number
  unmatched: number
  missing: number
}

interface AIModelPreset {
  id: string
  name: string
  context?: number
  reasoning?: boolean
  releaseDate?: string
}

export interface AIProviderPreset {
  id: string
  name: string
  baseUrl: string
  defaultModel: string
  featured?: boolean
  models: AIModelPreset[]
}

export interface AIPresetCatalog {
  source: 'models.dev' | 'cache' | 'fallback' | string
  upstream: string
  updatedAt: string
  stale?: boolean
  error?: string
  providers: AIProviderPreset[]
}

export interface MediaIdentifyResult {
  provider: string
  tmdbId?: number
  bangumiId?: number
  doubanId?: string
  mediaType: string
  subType?: string
  title: string
  originalTitle: string
  subtitle?: string
  aliases?: string[]
  year: string
  rating: string
  episodesCount?: number
  seasonNum?: number
  overview: string
  posterUrl: string
  backdropUrl?: string
}

export interface StorageShareEntry {
  fileId: string
  parentId?: string
  name: string
  relPath: string
  isDir: boolean
  sizeBytes: number
  mtime?: string
}

interface StorageShareListResult {
  entries: StorageShareEntry[]
  nextCursor?: string
  truncated?: boolean
}

export interface CloudPostStep {
  key: string
  label: string
  status: 'pending' | 'active' | 'done' | 'skipped' | 'error' | string
  detail?: string
}

export interface CloudPostProgress {
  id: string
  kind: 'share_save' | 'offline' | string
  origin?: 'manual_share' | 'manual_offline' | 'subscription' | string
  storageId: string
  storageName?: string
  title: string
  targetDir: string
  scopeDir?: string
  finalDir?: string
  identifiedTitle?: string
  category?: string
  scrapeTarget?: 'local_strm' | 'cloud' | 'none' | string
  status: 'pending' | 'downloading' | 'saving' | 'identifying' | 'organizing' | 'scraping' | 'refreshing' | 'completed' | 'failed' | string
  stage: string
  progress: number
  downloadProgress?: number
  savedCount?: number
  movedCount?: number
  renamedCount?: number
  scrapedCount?: number
  triggeredPipelines?: string[]
  steps: CloudPostStep[]
  logs?: string[]
  summary?: string
  error?: string
  createdAt?: string
  updatedAt?: string
}

interface StorageShareSaveResult {
  taskId?: string
  savedCount: number
  renamedMap?: Record<string, string>
  completed: boolean
  dstDir?: string
  postJobId?: string
  postProcessQueued?: boolean
  postProcessNote?: string
}

export interface StorageOfflineTask {
  taskId: string
  name: string
  url?: string
  status: string
  progress: number
  fileId?: string
  parentId?: string
  errorMsg?: string
  updatedAt?: string
}

export interface RapidUploadLocalResult {
  rapidHit: boolean
  uploaded?: boolean
  fileId?: string
  md5?: string
  gcid?: string
  message?: string
}

export interface MediaAssetRow {
  id: string
  mediaType: string
  title: string
  year?: number
  seasonNum?: number
  episodeNum?: number
  quality?: string
  localPath: string
  strmTarget?: string
  state: 'OK' | 'UNMATCHED' | 'DUPLICATE' | 'DEAD_LINK' | 'MISSING'
  detail?: string
}

export interface StorageCapabilities {
  canWrite: boolean
  canShare: boolean
  canOffline: boolean
  canQuota: boolean
  canRapidUpload: boolean
  mode?: string
}

export interface SubscriptionItem {
  id: string
  title: string
  aliases: string[]
  mediaType: 'tv' | 'anime' | 'variety' | 'movie' | string
  year: number
  seasonNum: number
  tmdbId: number
  bgmId: number
  doubanId?: string
  imdbId: string
  primaryStorageId: string
  primaryDstPath: string
  secondaryStorageId: string
  secondaryDstPath: string
  routingPolicy: 'prefer_primary' | 'match_source_drive' | 'mirror_both' | string
  linkedPipelineId: string
  autoMode: 'auto' | 'ask_first' | string
  zhOnly: boolean
  minQuality: 'all' | '4k' | '1080p' | '720p' | string
  minSeeds: number
  allowUpgrade: boolean
  scheduleOverrideJson: string
  posterUrl?: string
  backdropUrl?: string
  voteAverage?: number
  overview?: string
  keyword?: string
  quality?: string
  resolution?: string
  effect?: string
  includeRegex?: string
  excludeRegex?: string
  filterGroupIds?: string[]
  customWords?: string
  sourceSites?: string[]
  startEpisode?: number
  totalEpisode?: number
  manualTotalEpisode?: boolean
  lackEpisode?: number
  episodeGroup?: string
  searchIntervalHours?: number
  bestVersionFull?: boolean
  currentPriority?: number
  status: 'airing' | 'completed' | 'paused' | string
  windowState: 'UPCOMING' | 'WINDOW_ACTIVE' | 'CAUGHT_UP' | 'MISSING_ALERT' | 'COMPLETED' | string
  windowRetryCount: number
  lastCheckAt: string
  nextCheckAt: string
  lastError: string
  lastMirrorStatus?: string
  lastMirrorNote?: string
  lastMirrorAt?: string
  createdAt: string
  updatedAt: string
}

export interface SubscriptionSourceItem {
  id: string
  subscriptionId: string
  sourceType: 'share_guangya' | 'share_123' | 'hgeme_detail' | 'magnet_set' | string
  sourceUrl: string
  passCode: string
  label: string
  snapshotJson: string
  status: 'active' | 'expired' | 'disabled_self_share' | 'manual_disabled' | string
  failCount: number
  lastCheckedAt: string
  lastNewItemAt: string
  lastError: string
  createdAt: string
  updatedAt: string
}

interface SubscriptionEpisodeItem {
  id: string
  subscriptionId: string
  seasonNum: number
  episodeNum: number
  title: string
  airDate: string
  status: 'upcoming' | 'missing' | 'offline_pending' | 'saved' | 'verified' | string
  targetStorageId: string
  landedPath: string
  landedFileId: string
  landedSize: number
  qualityRank: number
  hasZhSub: boolean
  priority?: number
  sourceOrigin: string
  updatedAt: string
}

export interface FilterRuleGroupItem {
  id: string
  name: string
  mediaType: string
  category: string
  ruleString: string
  isDefaultSub: boolean
  isDefaultUpgrade: boolean
  sortOrder: number
  createdAt?: string
  updatedAt?: string
}

export interface BuiltinRuleSpecItem {
  name: string
  label: string
  category: string
  description: string
}

export interface SubscriptionHistoryItem {
  id: string
  originalSubId: string
  title: string
  aliases: string[]
  mediaType: string
  year: number
  seasonNum: number
  tmdbId: number
  bgmId: number
  doubanId?: string
  imdbId: string
  posterUrl: string
  backdropUrl: string
  voteAverage: number
  overview: string
  episodeGroup: string
  startEpisode: number
  totalEpisode: number
  primaryStorageId: string
  primaryDstPath: string
  secondaryStorageId: string
  secondaryDstPath: string
  routingPolicy: string
  linkedPipelineId: string
  allowUpgrade: boolean
  bestVersionFull: boolean
  finalPriority: number
  filterSnapshot: Record<string, any>
  archiveReason: string
  completedAt: string
}

export interface DefaultSubscribeConfig {
  label?: string
  primaryStorageId?: string
  primaryDstPath?: string
  secondaryStorageId?: string
  secondaryDstPath?: string
  routingPolicy?: string
  linkedPipelineId?: string
  autoMode?: string
  zhOnly?: boolean
  minQuality?: string
  minSeeds?: number
  quality?: string
  resolution?: string
  effect?: string
  includeRegex?: string
  excludeRegex?: string
  filterGroupIds?: string[]
  customWords?: string
  sourceSites?: string[]
  searchIntervalHours?: number
  allowUpgrade?: boolean
  bestVersionFull?: boolean
}

export interface DiscoveryProviderStatus {
  descriptor: {
    id: string
    pluginId?: string
    name: string
    kinds: string[]
    supportsSubs: boolean
    supportsCheckin?: boolean
    minIntervalS: number
  }
  enabled?: boolean
  healthy: boolean
  detail?: string
  cooldownUntil?: string
  lastCheckinDate?: string
  lastCheckinMsg?: string
}

export interface ProviderCheckinResult {
  providerId: string
  pluginId?: string
  siteName?: string
  ok: boolean
  already?: boolean
  points?: number
  streak?: number
  totalPoints?: number
  message: string
  checkedAt: string
  durationMs?: number
}

export interface Zy4kUnlockResult {
  panId: string
  url: string
  passCode?: string
  points?: number
  balance?: number
  message: string
}

export interface TGChannelPresetItem {
  chatRef: string
  title: string
  driveTags: string[]
  priority: number
  source: string
  added?: boolean
}

export interface TMDBEpisodeGroupItem {
  id: string
  name: string
  description: string
  type: number
  episodeCount: number
  groupCount: number
}

export interface SubscriptionCandidateItem {
  id: string
  subscriptionId: string
  fingerprint: string
  origin: 'old_share' | 'old_detail' | 'tg' | 'hgeme' | string
  originRef: string
  sharer?: string
  kind: 'share_guangya' | 'share_123' | 'rapid' | 'magnet' | string
  title: string
  url: string
  passCode: string
  infoHash: string
  shareFileIds?: string[]
  episodes?: number[]
  hasZhSub?: boolean
  hasChineseSub?: boolean
  qualityRank: number
  sizeBytes: number
  seeds: number
  activityLabel: string
  confidence: number
  score: number
  rulePriority?: number
  matchedTier?: number
  status: 'pending_approval' | 'needs_ai_review' | 'approved' | 'executed' | 'rejected' | 'failed' | string
  decisionNote: string
  rawMeta?: Record<string, any>
  createdAt?: string
  updatedAt?: string
}

export interface SubscriptionOfflineJobItem {
  id: string
  subscriptionId: string
  candidateId: string
  storageId: string
  provider: string
  remoteTaskId: string
  magnetUrl: string
  targetDir: string
  episodes?: number[]
  status: 'pending' | 'running' | 'completed' | 'failed' | 'archived' | string
  progress: number
  lastError: string
  createdAt: string
  updatedAt: string
}

export interface TGSourceChannelItem {
  id: string
  chatRef: string
  title: string
  driveTags: string[]
  priority: number
  enabled: boolean
  lastCursorIso: string
  lastCheckedAt: string
  lastError: string
  updatedAt: string
}

export interface SubscriptionDetailResponse {
  subscription: SubscriptionItem
  sources: SubscriptionSourceItem[]
  episodes: SubscriptionEpisodeItem[]
  candidates: SubscriptionCandidateItem[]
  offlineJobs: SubscriptionOfflineJobItem[]
}

type ApiRequestInit = RequestInit & { timeoutMs?: number }

async function reqWithBody<T>(
  url: string,
  init: ApiRequestInit | undefined,
  parseBody: (resp: Response) => Promise<T>,
): Promise<T> {
  const { timeoutMs = 30000, signal: extSignal, ...fetchInit } = init || {}
  const controller = new AbortController()
  let timedOut = false
  let onExtAbort: (() => void) | null = null
  if (extSignal) {
    if (extSignal.aborted) {
      controller.abort()
    } else {
      onExtAbort = () => controller.abort()
      extSignal.addEventListener('abort', onExtAbort, { once: true })
    }
  }
  const timer =
    timeoutMs > 0
      ? setTimeout(() => {
          timedOut = true
          controller.abort()
        }, timeoutMs)
      : null
  try {
    let resp: Response
    try {
      resp = await fetch(url, {
        ...fetchInit,
        signal: controller.signal,
      })
    } catch (e: any) {
      if (timedOut) {
        throw new Error('请求超时，请检查网络连接或稍后重试')
      }
      if (extSignal?.aborted) {
        throw e
      }
      throw new Error('无法连接到 Cirro 后台服务，请确认程序是否正在运行')
    }
    if (resp.status === 401 && !url.includes('/api/v2/auth/')) {
      if (typeof window !== 'undefined') {
        window.dispatchEvent(new CustomEvent('cirro:unauthorized'))
      }
    }
    if (!resp.ok) {
      let msg =
        resp.status === 401
          ? '登录状态已过期，请重新登录'
          : resp.status === 403
            ? '权限不足，拒绝执行该操作'
            : resp.status >= 500
              ? `服务处理异常（HTTP ${resp.status}），请查看日志或稍后重试`
              : `请求失败（HTTP ${resp.status}）`
      try {
        const rawText = await resp.text()
        if (rawText.trim()) {
          try {
            const err = JSON.parse(rawText)
            if (err?.error) msg = String(err.error)
          } catch {
            const low = rawText.trim().toLowerCase()
            if (!low.startsWith('<!doctype') && !low.startsWith('<html')) {
              msg = rawText.trim().slice(0, 200)
            }
          }
        }
      } catch {
        if (timedOut) {
          throw new Error('请求超时，请检查网络连接或稍后重试')
        }
      }
      throw Object.assign(new Error(msg), { status: resp.status })
    }
    try {
      return await parseBody(resp)
    } catch (e: any) {
      if (timedOut) {
        throw new Error('请求超时，请检查网络连接或稍后重试')
      }
      if (extSignal?.aborted) {
        throw e
      }
      throw e
    }
  } finally {
    if (timer) clearTimeout(timer)
    if (extSignal && onExtAbort) extSignal.removeEventListener('abort', onExtAbort)
  }
}

async function reqJSON<T>(url: string, init?: ApiRequestInit): Promise<T> {
  return reqWithBody<T>(
    url,
    {
      ...init,
      headers: { 'Content-Type': 'application/json', ...(init?.headers || {}) },
    },
    resp => resp.json() as Promise<T>,
  )
}

async function fetchBlob(url: string, init?: ApiRequestInit): Promise<Blob> {
  return reqWithBody<Blob>(url, init, resp => resp.blob())
}

async function fetchText(url: string, init?: ApiRequestInit): Promise<string> {
  return reqWithBody<string>(url, init, resp => resp.text())
}

export const api = {
  fetchBlob,
  fetchText,
  bootstrap: () => reqJSON<Record<string, any>>('/api/v2/bootstrap'),
  savePipeline: (p: any) => reqJSON<any>('/api/v2/pipelines', { method: 'POST', body: JSON.stringify(p) }),
  deletePipeline: (id: string) => reqJSON<any>(`/api/v2/pipelines/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  runPipeline: (id: string, body?: { subpath?: string; forceOverwrite?: boolean }) =>
    reqJSON<any>(`/api/v2/pipelines/${encodeURIComponent(id)}/run`, { method: 'POST', body: JSON.stringify(body || {}) }),
  stopPipeline: (id: string) => reqJSON<any>(`/api/v2/pipelines/${encodeURIComponent(id)}/stop`, { method: 'POST' }),
  togglePipeline: (id: string) => reqJSON<any>(`/api/v2/pipelines/${encodeURIComponent(id)}/toggle`, { method: 'POST' }),
  replaceStrm: (id: string, find: string, replace: string) =>
    reqJSON<any>(`/api/v2/pipelines/${encodeURIComponent(id)}/replace-strm`, { method: 'POST', timeoutMs: 120000, body: JSON.stringify({ find, replace }) }),
  reconstructCache: (id: string) =>
    reqJSON<{ reconstructed: number }>(`/api/v2/pipelines/${encodeURIComponent(id)}/reconstruct-cache`, { method: 'POST', timeoutMs: 120000 }),
  clearOutput: (id: string) => reqJSON<any>(`/api/v2/pipelines/${encodeURIComponent(id)}/clear-output`, { method: 'POST', timeoutMs: 120000 }),

  saveStorage: (s: any) => reqJSON<any>('/api/v2/storages', { method: 'POST', body: JSON.stringify(s) }),
  deleteStorage: (id: string) => reqJSON<any>(`/api/v2/storages/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  testStorage: (id: string) => reqJSON<any>(`/api/v2/storages/${encodeURIComponent(id)}/test`, { method: 'POST', timeoutMs: 120000 }),
  getStorageCapabilities: (id: string) => reqJSON<StorageCapabilities>(`/api/v2/storages/${encodeURIComponent(id)}/capabilities`),
  listStorageShare: (id: string, body: { url: string; passCode?: string; parentId?: string; maxDepth?: number; maxItems?: number }) =>
    reqJSON<StorageShareListResult>(`/api/v2/storages/${encodeURIComponent(id)}/share/list`, { method: 'POST', timeoutMs: 120000, body: JSON.stringify(body) }),
  saveStorageShare: (id: string, body: { url: string; passCode?: string; fileIds: string[]; dstDirRel: string; title?: string; autoOrganize?: boolean; autoScrape?: boolean }) =>
    reqJSON<StorageShareSaveResult>(`/api/v2/storages/${encodeURIComponent(id)}/share/save`, { method: 'POST', timeoutMs: 120000, body: JSON.stringify(body) }),
  addStorageOffline: (id: string, body: { url: string; dstDirRel: string; newName?: string; fileIndexes?: number[]; title?: string; autoOrganize?: boolean; autoScrape?: boolean }) =>
    reqJSON<{ taskId?: string; name?: string; status?: string; progress?: number; dstDir?: string; postJobId?: string; autoPostProcess?: boolean; postProcessNote?: string }>(`/api/v2/storages/${encodeURIComponent(id)}/offline/add`, { method: 'POST', timeoutMs: 120000, body: JSON.stringify(body) }),
  getStoragePostJob: (id: string, jobId: string, refresh = false) =>
    reqJSON<CloudPostProgress>(`/api/v2/storages/${encodeURIComponent(id)}/post-jobs/${encodeURIComponent(jobId)}${refresh ? '?refresh=1' : ''}`),
  listStorageOfflineTasks: (id: string, page = 1, pageSize = 50) =>
    reqJSON<{ tasks: StorageOfflineTask[]; hasMore: boolean; page: number }>(`/api/v2/storages/${encodeURIComponent(id)}/offline/tasks?page=${page}&pageSize=${pageSize}`),
  resolveStorageOffline: (id: string, url: string) =>
    reqJSON<{ resolvedUrl: string; resType?: string; title?: string; files?: Array<{ index: number; name: string; sizeBytes: number }>; recommendIndexes?: number[] }>(
      `/api/v2/storages/${encodeURIComponent(id)}/offline/resolve`,
      { method: 'POST', timeoutMs: 120000, body: JSON.stringify({ url }) },
    ),
  deleteStorageOfflineTasks: (id: string, taskIds: string[], deleteFiles = false) =>
    reqJSON<{ ok: boolean; deleted: number }>(`/api/v2/storages/${encodeURIComponent(id)}/offline/tasks`, {
      method: 'DELETE',
      body: JSON.stringify({ taskIds, deleteFiles }),
    }),
  importRapidFiles: (id: string, body: { dstDirRel: string; manifest: string; conflictPolicy?: string }) =>
    reqJSON<{ total: number; matched: number; skipped?: number; missed: number; results: Array<{ name: string; dstDir: string; matched: boolean; skipped?: boolean; fileId?: string; error?: string }> }>(
      `/api/v2/storages/${encodeURIComponent(id)}/rapid/import`,
      { method: 'POST', timeoutMs: 120000, body: JSON.stringify(body) },
    ),
  exportRapidFiles: (id: string, body: { dirPath: string; paths?: string[]; recursive?: boolean }) =>
    reqJSON<{ count: number; entries: any[]; casJson: string; lines: string; hashBudgetExceeded?: boolean; truncated?: boolean }>(
      `/api/v2/storages/${encodeURIComponent(id)}/rapid/export`,
      { method: 'POST', timeoutMs: 120000, body: JSON.stringify(body) },
    ),
  rapidUploadLocal: (id: string, body: { srcStorageId: string; srcPath: string; dstDirRel: string; allowRealUpload?: boolean }) =>
    reqJSON<RapidUploadLocalResult>(
      `/api/v2/storages/${encodeURIComponent(id)}/rapid/upload-local`,
      { method: 'POST', timeoutMs: 120000, body: JSON.stringify(body) },
    ),
  startStorageQR: (driverType: string, name: string, extra?: Record<string, string>) =>
    reqJSON<{ id: string; status: string; message: string; qrContent: string; qrImage?: string; expiresAt: string }>('/api/v2/storages/auth/qr', {
      method: 'POST',
      body: JSON.stringify({ driverType, name, extra }),
    }),
  pollStorageQR: (sessionId: string) =>
    reqJSON<{ id: string; status: string; message: string; token?: string; refreshToken?: string; extra?: Record<string, any> }>(`/api/v2/storages/auth/qr/${encodeURIComponent(sessionId)}`),
  loginPan123Password: (username: string, password: string, storageId = '', extra?: Record<string, string>) =>
    reqJSON<{ token: string; message: string; extra?: Record<string, any> }>('/api/v2/storages/auth/pan123/password', {
      method: 'POST',
      body: JSON.stringify({ username, password, storageId, extra }),
    }),
  sendGuangyaSMS: (phone: string, extra?: Record<string, string>) =>
    reqJSON<{ verificationId?: string; captchaToken?: string; deviceId?: string; captchaUrl?: string; message?: string }>('/api/v2/storages/auth/guangya/sms/send', {
      method: 'POST',
      body: JSON.stringify({ phone, extra }),
    }),
  verifyGuangyaSMS: (payload: { phone: string; code: string; verificationId: string; captchaToken?: string; deviceId?: string; storageId?: string; extra?: Record<string, string> }) =>
    reqJSON<{ token: string; refreshToken?: string; message?: string; extra?: Record<string, any> }>('/api/v2/storages/auth/guangya/sms/verify', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),

  // AI-native subscriptions & TG discovery pool
  listSubscriptions: () => reqJSON<SubscriptionItem[]>('/api/v2/subscriptions'),
  getSubscription: (id: string) => reqJSON<SubscriptionDetailResponse>(`/api/v2/subscriptions/${encodeURIComponent(id)}`),
  createSubscription: (body: Partial<SubscriptionItem> & { syncSchedule?: boolean }) =>
    reqJSON<{ subscription: SubscriptionItem; id: string; auditId: string }>('/api/v2/subscriptions', { method: 'POST', body: JSON.stringify(body) }),
  updateSubscription: (id: string, patch: Partial<SubscriptionItem>) =>
    reqJSON<{ subscription: SubscriptionItem; auditId: string }>(`/api/v2/subscriptions/${encodeURIComponent(id)}`, { method: 'PUT', body: JSON.stringify(patch) }),
  deleteSubscription: (id: string) =>
    reqJSON<{ deleted: string; auditId: string }>(`/api/v2/subscriptions/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  pauseSubscription: (id: string) =>
    reqJSON<SubscriptionItem>(`/api/v2/subscriptions/${encodeURIComponent(id)}/pause`, { method: 'POST' }),
  resumeSubscription: (id: string) =>
    reqJSON<SubscriptionItem>(`/api/v2/subscriptions/${encodeURIComponent(id)}/resume`, { method: 'POST' }),
  refreshSubscriptionSchedule: (id: string) =>
    reqJSON<{ subscriptionId: string; episodeCount: number; episodes: SubscriptionEpisodeItem[]; warning?: string }>(`/api/v2/subscriptions/${encodeURIComponent(id)}/refresh-schedule`, { method: 'POST' }),
  bindSubscriptionSource: (id: string, body: { sourceType: string; sourceUrl: string; passCode?: string; label?: string }) =>
    reqJSON<{ source: SubscriptionSourceItem; id: string; auditId: string }>(`/api/v2/subscriptions/${encodeURIComponent(id)}/sources`, { method: 'POST', body: JSON.stringify(body) }),
  unbindSubscriptionSource: (id: string, sourceId: string) =>
    reqJSON<{ deleted: string; auditId: string }>(`/api/v2/subscriptions/${encodeURIComponent(id)}/sources/${encodeURIComponent(sourceId)}`, { method: 'DELETE' }),
  checkSubscriptionNow: (id: string) =>
    reqJSON<{ subscriptionId: string; reconciled: number; missingEps?: number[]; oldShareHits: number; newCandidates: number; autoExecuted: number; queuedReview: number; queuedApproval: number; windowState: string; nextCheckAt?: string; errors?: string[] }>(`/api/v2/subscriptions/${encodeURIComponent(id)}/check`, { method: 'POST', timeoutMs: 120000 }),
  approveSubscriptionCandidate: (subId: string, candId: string, note = '') =>
    reqJSON<{ ok: boolean; candidateId: string }>(`/api/v2/subscriptions/${encodeURIComponent(subId)}/candidates/${encodeURIComponent(candId)}/approve`, { method: 'POST', body: JSON.stringify({ note }) }),
  rejectSubscriptionCandidate: (subId: string, candId: string, note = '') =>
    reqJSON<{ ok: boolean; candidateId: string }>(`/api/v2/subscriptions/${encodeURIComponent(subId)}/candidates/${encodeURIComponent(candId)}/reject`, { method: 'POST', body: JSON.stringify({ note }) }),
  searchSubscriptionSources: (id: string, keyword = '', limit = 15) =>
    reqJSON<{ candidates: SubscriptionCandidateItem[]; rawCount: number; errors?: string[] }>(`/api/v2/subscriptions/${encodeURIComponent(id)}/search`, { method: 'POST', timeoutMs: 120000, body: JSON.stringify({ keyword, limit }) }),
  listAllSubscriptionOfflineJobs: () =>
    reqJSON<SubscriptionOfflineJobItem[]>('/api/v2/subscriptions/offline-jobs'),
  retryOfflineJob: (jobId: string) =>
    reqJSON<SubscriptionOfflineJobItem>(`/api/v2/subscriptions/offline-jobs/${encodeURIComponent(jobId)}/retry`, { method: 'POST' }),
  resetSubscription: (id: string) =>
    reqJSON<SubscriptionItem>(`/api/v2/subscriptions/${encodeURIComponent(id)}/reset`, { method: 'POST' }),
  completeSubscription: (id: string, archiveRemove = true) =>
    reqJSON<{ history: SubscriptionHistoryItem; removed: boolean }>(`/api/v2/subscriptions/${encodeURIComponent(id)}/complete`, { method: 'POST', body: JSON.stringify({ archiveRemove }) }),
  batchSubscriptions: (ids: string[], action: 'pause' | 'resume' | 'delete' | 'check') =>
    reqJSON<{ ok: number; failed: number; errors?: string[] }>('/api/v2/subscriptions/batch', { method: 'POST', timeoutMs: 120000, body: JSON.stringify({ ids, action }) }),
  listSubscriptionHistory: (mediaType = 'all', q = '', limit = 50, offset = 0) =>
    reqJSON<SubscriptionHistoryItem[]>(`/api/v2/subscriptions/history?mediaType=${encodeURIComponent(mediaType)}&q=${encodeURIComponent(q)}&limit=${limit}&offset=${offset}`),
  deleteSubscriptionHistory: (id: string) =>
    reqJSON<{ deleted: string }>(`/api/v2/subscriptions/history/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  resubscribeFromHistory: (id: string) =>
    reqJSON<SubscriptionItem>(`/api/v2/subscriptions/history/${encodeURIComponent(id)}/resubscribe`, { method: 'POST' }),
  getDefaultSubscribeConfigs: () =>
    reqJSON<Record<string, DefaultSubscribeConfig>>('/api/v2/subscriptions/defaults'),
  saveDefaultSubscribeConfigs: (cfgs: Record<string, DefaultSubscribeConfig>, replace = false) =>
    reqJSON<Record<string, DefaultSubscribeConfig>>(
      replace ? '/api/v2/subscriptions/defaults?replace=1' : '/api/v2/subscriptions/defaults',
      { method: 'PUT', body: JSON.stringify(cfgs) },
    ),
  listFilterRuleGroups: () =>
    reqJSON<{ groups: FilterRuleGroupItem[]; builtins: BuiltinRuleSpecItem[] }>('/api/v2/subscriptions/rule-groups'),
  saveFilterRuleGroup: (body: Partial<FilterRuleGroupItem> & { name: string; ruleString: string }) =>
    reqJSON<FilterRuleGroupItem>('/api/v2/subscriptions/rule-groups', { method: 'POST', body: JSON.stringify(body) }),
  deleteFilterRuleGroup: (id: string) =>
    reqJSON<{ deleted: string }>(`/api/v2/subscriptions/rule-groups/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  testFilterRuleGroup: (body: { title: string; ruleString?: string; groupIds?: string[]; origLang?: string }) =>
    reqJSON<{ matched: boolean; tierIndex: number; totalTiers: number; priority: number; matchedExpr: string }>('/api/v2/subscriptions/rule-groups/test', { method: 'POST', body: JSON.stringify(body) }),
  listDiscoveryProviders: () =>
    reqJSON<DiscoveryProviderStatus[]>('/api/v2/subscriptions/providers'),
  listTMDBEpisodeGroups: (tmdbId: number) =>
    reqJSON<TMDBEpisodeGroupItem[]>(`/api/v2/subscriptions/tmdb/${tmdbId}/episode-groups`),

  listTGChannels: (onlyEnabled = false) =>
    reqJSON<TGSourceChannelItem[]>(`/api/v2/tg/channels${onlyEnabled ? '?onlyEnabled=1' : ''}`),
  listTGChannelPresets: () =>
    reqJSON<TGChannelPresetItem[]>('/api/v2/tg/channels/presets'),
  importTGChannelPresets: (chatRefs?: string[]) =>
    reqJSON<{ imported: number; skipped: number }>('/api/v2/tg/channels/import-presets', {
      method: 'POST',
      body: JSON.stringify(chatRefs && chatRefs.length > 0 ? { chatRefs } : {}),
    }),
  pollTGChannelsNow: () =>
    reqJSON<{ ok: boolean; polled: number; newPosts: number }>('/api/v2/tg/poll-now', { method: 'POST', timeoutMs: 120000 }),
  testDiscoveryProvider: (providerId: string, keyword: string, limit = 15) =>
    reqJSON<{ provider: string; candidates: SubscriptionCandidateItem[]; count: number; durationMs: number }>(
      `/api/v2/subscriptions/providers/${encodeURIComponent(providerId)}/test`,
      { method: 'POST', timeoutMs: 120000, body: JSON.stringify({ keyword, limit }) },
    ),
  loginGyingProvider: () =>
    reqJSON<{ ok: boolean; hasCookie: boolean; cookieCount: number; durationMs: number; message: string }>(
      '/api/v2/subscriptions/providers/gying/login',
      { method: 'POST', timeoutMs: 60000 },
    ),
  loginZy4kProvider: () =>
    reqJSON<{ ok: boolean; hasCookie: boolean; cookieCount: number; durationMs: number; message: string }>(
      '/api/v2/subscriptions/providers/zy4k/login',
      { method: 'POST', timeoutMs: 60000 },
    ),
  unlockZy4kResource: (panId: string) =>
    reqJSON<Zy4kUnlockResult>(
      '/api/v2/subscriptions/providers/zy4k/unlock',
      { method: 'POST', timeoutMs: 60000, body: JSON.stringify({ panId }) },
    ),
  checkinDiscoveryProvider: (providerId: string) =>
    reqJSON<ProviderCheckinResult>(
      `/api/v2/subscriptions/providers/${encodeURIComponent(providerId)}/checkin`,
      { method: 'POST', timeoutMs: 60000 },
    ),
  getPluginSecret: (pluginId: string, field: 'password' | 'cookie') =>
    reqJSON<{ field: string; value: string; hasValue: boolean }>(
      `/api/v2/plugins/${encodeURIComponent(pluginId)}/secret?field=${encodeURIComponent(field)}`,
    ),
  solveProviderCF: (providerId: 'seedhub' | 'aipan') =>
    reqJSON<{ ok: boolean; hasCookie: boolean; hasClearance: boolean; cookieCount: number; durationMs: number; message: string }>(
      `/api/v2/subscriptions/providers/${encodeURIComponent(providerId)}/solve-cf`,
      { method: 'POST', timeoutMs: 90000 },
    ),
  upsertTGChannel: (body: Partial<TGSourceChannelItem> & { chatRef: string }) =>
    reqJSON<{ channel: TGSourceChannelItem; id: string; auditId: string }>('/api/v2/tg/channels', { method: 'POST', body: JSON.stringify(body) }),
  deleteTGChannel: (id: string) =>
    reqJSON<{ deleted: string; auditId: string }>(`/api/v2/tg/channels/${encodeURIComponent(id)}`, { method: 'DELETE' }),

  listFiles: (storageId: string, path: string, refresh = false) =>
    reqJSON<any[]>(`/api/v2/fs/list?storageId=${encodeURIComponent(storageId)}&path=${encodeURIComponent(path)}${refresh ? '&refresh=1' : ''}`),
  renameFile: (storageId: string, path: string, newName: string) =>
    reqJSON<any>('/api/v2/fs/rename', { method: 'POST', body: JSON.stringify({ storageId, path, newName }) }),
  getStrmUrl: (storageId: string, path: string, fileId?: string, format = 'fileid') =>
    reqJSON<{ url: string }>(`/api/v2/fs/strm-url?storageId=${encodeURIComponent(storageId)}&path=${encodeURIComponent(path)}&fileId=${encodeURIComponent(fileId || '')}&format=${encodeURIComponent(format)}`),
  identifyMedia: (payload: { source: string; mediaType?: string; query: string; year?: string; lang?: string }) =>
    reqJSON<{ missingKey?: boolean; error?: string; results: MediaIdentifyResult[]; elapsedMs?: number }>('/api/v2/fs/identify', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  searchResourcesStream: async (
    body: { keyword: string; sites?: string[]; kind?: string; limit?: number },
    handlers: {
      onStart?: (data: { providers: Array<{ id: string; name: string; kinds?: string[] }>; total: number }) => void
      onProgress?: (data: {
        providerId: string
        providerName: string
        doneCount: number
        total: number
        elapsedMs: number
        candidates: SubscriptionCandidateItem[]
        filteredCount?: number
        error?: string
      }) => void
      onDone?: (data: {
        candidates?: SubscriptionCandidateItem[]
        filteredOut?: number
        totalCandidates: number
        elapsedMs: number
      }) => void
      onError?: (err: Error) => void
    },
    signal?: AbortSignal,
  ) => {
    const mergedCtrl = new AbortController()
    let timedOut = false
    let idleTimer: number | null = null
    const resetIdleTimer = () => {
      if (idleTimer != null) window.clearTimeout(idleTimer)
      idleTimer = window.setTimeout(() => {
        timedOut = true
        mergedCtrl.abort()
      }, 60000)
    }
    const onExternalAbort = () => mergedCtrl.abort()
    if (signal) {
      if (signal.aborted) mergedCtrl.abort()
      else signal.addEventListener('abort', onExternalAbort, { once: true })
    }
    resetIdleTimer()
    let res: Response
    try {
      res = await fetch('/api/v2/subscriptions/search-resources/stream', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(body),
        signal: mergedCtrl.signal,
      })
    } catch (e: any) {
      if (idleTimer != null) window.clearTimeout(idleTimer)
      if (signal) signal.removeEventListener('abort', onExternalAbort)
      if (timedOut) {
        throw new Error('资源搜索超时，请稍后重试')
      }
      if (e?.name === 'AbortError') return
      throw e
    }
    if (!res.ok) {
      if (idleTimer != null) window.clearTimeout(idleTimer)
      if (signal) signal.removeEventListener('abort', onExternalAbort)
      if (res.status === 401) {
        try { window.dispatchEvent(new CustomEvent('cirro:unauthorized')) } catch { /* ignore */ }
      }
      let msg = `请求失败（HTTP ${res.status}）`
      try {
        const j = await res.json()
        if (j?.error) msg = String(j.error)
      } catch { /* ignore */ }
      throw new Error(msg)
    }
    const reader = res.body?.getReader()
    if (!reader) {
      if (idleTimer != null) window.clearTimeout(idleTimer)
      if (signal) signal.removeEventListener('abort', onExternalAbort)
      throw new Error('当前浏览器不支持流式读取')
    }
    const decoder = new TextDecoder('utf-8')
    let buf = ''
    let gotDone = false
    const processBlock = (rawBlock: string) => {
      let eventName = 'message'
      const dataLines: string[] = []
      for (const line of rawBlock.split('\n')) {
        const clean = line.replace(/\r$/, '')
        if (clean.startsWith('event:')) {
          eventName = clean.slice(6).trim()
        } else if (clean.startsWith('data:')) {
          dataLines.push(clean.slice(5).trim())
        }
      }
      if (dataLines.length === 0) return
      try {
        const parsed = JSON.parse(dataLines.join('\n'))
        if (eventName === 'start') handlers.onStart?.(parsed)
        else if (eventName === 'progress') handlers.onProgress?.(parsed)
        else if (eventName === 'done') { gotDone = true; handlers.onDone?.(parsed) }
        else if (eventName === 'error') {
          gotDone = true
          const msg = typeof parsed?.error === 'string' && parsed.error ? parsed.error : (typeof parsed?.message === 'string' ? parsed.message : '资源搜索失败')
          handlers.onError?.(new Error(msg))
        }
      } catch { /* skip malformed chunk */ }
    }
    try {
      while (true) {
        const { done, value } = await reader.read()
        if (done) break
        resetIdleTimer()
        buf = (buf + decoder.decode(value, { stream: true })).replace(/\r\n/g, '\n')
        let idx = buf.indexOf('\n\n')
        while (idx !== -1) {
          const rawBlock = buf.slice(0, idx)
          buf = buf.slice(idx + 2)
          idx = buf.indexOf('\n\n')
          processBlock(rawBlock)
        }
      }
      buf = (buf + decoder.decode()).replace(/\r\n/g, '\n')
      let tailIdx = buf.indexOf('\n\n')
      while (tailIdx !== -1) {
        const rawBlock = buf.slice(0, tailIdx)
        buf = buf.slice(tailIdx + 2)
        tailIdx = buf.indexOf('\n\n')
        processBlock(rawBlock)
      }
      if (buf.trim()) processBlock(buf)
      if (!gotDone && !mergedCtrl.signal.aborted) {
        throw new Error('资源搜索连接提前中断，请稍后重试')
      }
    } catch (e: any) {
      if (timedOut) {
        throw new Error('资源搜索超时，请稍后重试')
      }
      if (e?.name === 'AbortError') return
      throw e instanceof Error ? e : new Error(String(e))
    } finally {
      if (idleTimer != null) window.clearTimeout(idleTimer)
      if (signal) signal.removeEventListener('abort', onExternalAbort)
      try { reader.releaseLock() } catch { /* ignore */ }
    }
  },
  quickSaveShare: (storageId: string, body: { url: string; passCode?: string; dstDirRel: string; title?: string; autoOrganize?: boolean; autoScrape?: boolean }) =>
    reqJSON<{ savedCount: number; totalFound: number; dstDir: string; postJobId?: string; postProcessQueued?: boolean; postProcessNote?: string }>(
      `/api/v2/storages/${encodeURIComponent(storageId)}/share/quick-save`,
      { method: 'POST', timeoutMs: 120000, body: JSON.stringify(body) },
    ),
  identifyMediaDetail: (payload: {
    provider?: string
    doubanId?: string
    tmdbId?: number
    bangumiId?: number
    mediaType?: string
    title?: string
    year?: string
  }) =>
    reqJSON<{ result: MediaIdentifyResult }>('/api/v2/fs/identify/detail', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  mkdir: (storageId: string, path: string) =>
    reqJSON<any>('/api/v2/fs/mkdir', { method: 'POST', body: JSON.stringify({ storageId, path }) }),
  moveFiles: (storageId: string, paths: string[], dstDir: string) =>
    reqJSON<any>('/api/v2/fs/move', { method: 'POST', timeoutMs: 120000, body: JSON.stringify({ storageId, paths, dstDir }) }),
  removeFiles: (storageId: string, paths: string[]) =>
    reqJSON<any>('/api/v2/fs/remove', { method: 'POST', timeoutMs: 120000, body: JSON.stringify({ storageId, paths }) }),

  savePlugin: (id: string, enabled: boolean, config: Record<string, any>) =>
    reqJSON<any>(`/api/v2/plugins/${encodeURIComponent(id)}`, { method: 'PUT', body: JSON.stringify({ enabled, config }) }),

  getMediaWarp: () =>
    reqJSON<{ settings: MediaWarpConfig; stats: MediaWarpStats; sampleUrl: string }>('/api/v2/mediawarp'),
  saveMediaWarp: (cfg: Partial<MediaWarpConfig>) =>
    reqJSON<{ settings: MediaWarpConfig; stats: MediaWarpStats; sampleUrl: string; warning?: string }>('/api/v2/mediawarp', {
      method: 'PUT',
      body: JSON.stringify(cfg),
    }),
  clearMediaWarpCache: (scope: 'all' | 'image' | 'subtitle') =>
    reqJSON<{ ok: boolean; scope: string; stats: MediaWarpStats }>('/api/v2/mediawarp/cache/clear', {
      method: 'POST',
      body: JSON.stringify({ scope }),
    }),
  listMediaWarpLogs: (params?: { kind?: string; level?: string; q?: string; limit?: number }) => {
    const sp = new URLSearchParams()
    if (params?.kind && params.kind !== 'all') sp.set('kind', params.kind)
    if (params?.level && params.level !== 'all') sp.set('level', params.level)
    if (params?.q?.trim()) sp.set('q', params.q.trim())
    if (params?.limit) sp.set('limit', String(params.limit))
    const qs = sp.toString()
    return reqJSON<MediaWarpLogEntry[]>(`/api/v2/mediawarp/logs${qs ? `?${qs}` : ''}`)
  },
  clearMediaWarpLogs: () =>
    reqJSON<{ ok: boolean }>('/api/v2/mediawarp/logs', { method: 'DELETE' }),
  clearMetadataCache: () =>
    reqJSON<{ cleared: number; remaining: number }>('/api/v2/metadata/cache/clear', {
      method: 'POST',
    }),
  runLibraryAudit: (dir?: string, storageId?: string) => {
    const qs = new URLSearchParams()
    qs.set('dir', dir && dir.trim() ? dir.trim() : '/')
    if (storageId) qs.set('storageId', storageId)
    const q = qs.toString()
    return reqJSON<{
      dir: string
      scannedRoot?: string
      stats: LibraryAuditStats
      assets: MediaAssetRow[]
      truncated?: boolean
      scanIncomplete?: boolean
      incompleteReason?: string
      failedDirs?: string[]
    }>(
      `/api/v2/library/audit${q ? `?${q}` : ''}`,
      { method: 'POST', timeoutMs: 120000 },
    )
  },
  listLibraryAssets: (storageId?: string) => {
    const qs = storageId ? `?storageId=${encodeURIComponent(storageId)}` : ''
    return reqJSON<{ stats: LibraryAuditStats; assets: MediaAssetRow[]; truncated?: boolean }>(`/api/v2/library/assets${qs}`)
  },

  createMcpClient: (name: string, perms: string[]) =>
    reqJSON<{ client: any; rawKey: string }>('/api/v2/mcp/clients', { method: 'POST', body: JSON.stringify({ name, perms }) }),
  revokeMcpClient: (id: string) => reqJSON<any>(`/api/v2/mcp/clients/${encodeURIComponent(id)}`, { method: 'DELETE' }),

  undoAudit: (id: string) => reqJSON<any>('/api/v2/audit/undo', { method: 'POST', timeoutMs: 120000, body: JSON.stringify({ id }) }),
  executeCleanup: (ids: number[]) => reqJSON<any>('/api/v2/cleanup/execute', { method: 'POST', timeoutMs: 120000, body: JSON.stringify({ ids }) }),
  dismissCleanup: (id: number) => reqJSON<any>('/api/v2/cleanup/dismiss', { method: 'POST', body: JSON.stringify({ id }) }),
  clearLogs: () => reqJSON<any>('/api/v2/logs', { method: 'DELETE' }),

  createBackup: (note: string) => reqJSON<any>('/api/v2/backups', { method: 'POST', timeoutMs: 120000, body: JSON.stringify({ note }) }),
  verifyBackup: (id: string) => reqJSON<{ ok: boolean; sha256: string }>(`/api/v2/backups/verify?id=${encodeURIComponent(id)}`, { timeoutMs: 120000 }),
  restoreBackup: (id: string) => reqJSON<{ ok: boolean; preBackup: any }>('/api/v2/backups/restore', { method: 'POST', timeoutMs: 120000, body: JSON.stringify({ id }) }),
  deleteBackup: (id: string) => reqJSON<{ ok: boolean }>(`/api/v2/backups/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  listMcpCapabilities: () => reqJSON<Array<{ id: string; domain: string; summary: string; perm: string }>>('/api/v2/mcp/capabilities'),
  previewMigrate: (from = 'config') => reqJSON<any>(`/api/v2/migrate/preview?from=${encodeURIComponent(from)}`),
  applyMigrate: (from = 'config') => reqJSON<any>('/api/v2/migrate/apply', { method: 'POST', timeoutMs: 120000, body: JSON.stringify({ from }) }),
  resetWebhook: () => reqJSON<{ webhookToken: string }>('/api/v2/webhook/reset', { method: 'POST' }),
  testWebhook: (payload: any) => reqJSON<any>('/api/v2/webhook/test', { method: 'POST', body: JSON.stringify(payload) }),
  saveSettings: (s: any) => reqJSON<any>('/api/v2/settings', { method: 'PUT', body: JSON.stringify(s) }),
  testGlobalProxy: (proxyUrl: string) =>
    reqJSON<{ ok: boolean; tcpOk?: boolean; latencyMs?: number; latency?: string; detail?: string; error?: string }>(
      '/api/v2/settings/test-proxy',
      { method: 'POST', timeoutMs: 15000, body: JSON.stringify({ proxyUrl }) },
    ),
  testAI: (payload: {
    baseUrl: string
    apiKey?: string
    model: string
    useProxy: boolean
    proxyUrl?: string
    useSavedProxy?: boolean
    timeoutSec?: number
  }) =>
    reqJSON<{ ok: boolean; latencyMs?: number; model?: string; reply?: string; error?: string }>(
      '/api/v2/settings/ai/test',
      { method: 'POST', timeoutMs: 125000, body: JSON.stringify(payload) },
    ),
  getAIPresets: (refresh = false) =>
    reqJSON<AIPresetCatalog>(
      `/api/v2/settings/ai/presets${refresh ? '?refresh=1' : ''}`,
      { timeoutMs: 25000 },
    ),
  listMediaServers: () => reqJSON<any[]>('/api/v2/media-servers'),
  upsertMediaServer: (item: any) => reqJSON<any[]>('/api/v2/media-servers/upsert', { method: 'POST', body: JSON.stringify(item) }),
  deleteMediaServer: (id: string) => reqJSON<any[]>(`/api/v2/media-servers/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  testMediaServer: (id: string) => reqJSON<{ ok: boolean; latency?: string; error?: string }>('/api/v2/media-servers/test', { method: 'POST', body: JSON.stringify({ id }) }),
  refreshMediaServer: (id: string, path = '') => reqJSON<any>('/api/v2/media-servers/refresh', { method: 'POST', body: JSON.stringify({ id, path }) }),
  authMe: () => reqJSON<{ authEnabled: boolean; authenticated: boolean }>('/api/v2/auth/me'),
  login: (password: string) => reqJSON<{ ok: boolean; token: string }>('/api/v2/auth/login', { method: 'POST', body: JSON.stringify({ password }) }),
  logout: () => reqJSON<{ ok: boolean }>('/api/v2/auth/logout', { method: 'POST' }),
  listRuns: () => reqJSON<any[]>('/api/v2/runs'),
  listLogs: () => reqJSON<any[]>('/api/v2/logs'),
  listCleanup: () => reqJSON<any[]>('/api/v2/cleanup'),
  listAudit: () => reqJSON<any[]>('/api/v2/audit'),
  renamePreview: (req: any) => reqJSON<any[]>('/api/v2/fs/rename-preview', { method: 'POST', body: JSON.stringify(req) }),
  renameApply: (req: any) =>
    reqJSON<{ applied: number; auditId?: string; auditWarning?: string }>('/api/v2/fs/rename-apply', {
      method: 'POST',
      timeoutMs: 120000,
      body: JSON.stringify(req),
    }),
}
