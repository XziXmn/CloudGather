export type PaletteId = 'sky' | 'morandi' | 'chinese' | 'dark'
export type RouteId = 'tasks' | 'subscriptions' | 'files' | 'plugins' | 'logs' | 'settings'
export type TaskStep = 'backup' | 'strm' | 'metadata' | 'refresh'
export type TaskModuleType =
  | 'file_sync'
  | 'strm_gen'
  | 'sidecar_sync'
  | 'metadata_scrape'
  | 'metadata_complete'
  | 'metadata_zh'
  | 'cover_extract'
  | 'strm_rename'
  | 'strm_rewrite'
  | 'iso_compat'
  | 'filename_fix'
  | 'keyword_filter'
  | 'rate_limit'
  | 'media_refresh'
  | 'source_cleanup'

export interface TaskModule {
  id: string
  type: TaskModuleType
  enabled: boolean
  order: number
  config: Record<string, any>
}

export interface WorkflowEndpoint {
  mode: 'explicit' | 'prev'
  storageId?: string
  path?: string
}

export interface WorkflowModifier {
  id: string
  type: TaskModuleType
  enabled: boolean
  config: Record<string, any>
}

export interface WorkflowNode {
  id: string
  type: TaskModuleType
  enabled: boolean
  input?: WorkflowEndpoint
  output?: WorkflowEndpoint
  config: Record<string, any>
  modifiers?: WorkflowModifier[]
}

export interface WorkflowSpec {
  version: 2
  nodes: WorkflowNode[]
}

export interface ModuleDef {
  type: TaskModuleType
  name: string
  short: string
  category: 'core' | 'media' | 'rules' | 'notify' | 'cleanup'
  categoryLabel: string
  desc: string
  defaultConfig: Record<string, any>
}

export type TaskStatus = 'running' | 'idle' | 'queued' | 'offline' | 'error' | 'paused'
export type ScheduleMode = 'interval' | 'cron' | 'watch' | 'webhook'

export interface TaskItem {
  id: string
  name: string
  steps: TaskStep[]
  modules: TaskModule[]
  workflow?: WorkflowSpec
  pluginOverrides?: Record<string, Record<string, any>>
  activeStep?: TaskStep
  enabled: boolean
  status: TaskStatus
  scheduleMode: ScheduleMode
  scheduleText: string
  cronExpr: string
  srcStorage: string
  srcPath: string
  midStorage: string
  midPath: string
  dstStorage: string
  dstPath: string
  mediaServer: string
  progress: number
  done: number
  total: number
  ok: number
  skip: number
  fail: number
  speed: string
  currentFile: string
  lastRun: string
  nextRun: string
  mountCheck: boolean
  mountFile: string
  backup: {
    writeMode: 'copy' | 'hardlink' | 'symlink'
    ifMissing: boolean
    ifSizeDiff: boolean
    ifNewer: boolean
    forceOverwrite: boolean
    slowMode: boolean
    threads: number
    cleanEnabled: boolean
    cleanDays: number
    cleanBase: 'synced' | 'created'
    removeEmptyParent: boolean
    maxParentDepth: number
    forceRemoveNonEmpty: boolean
  }
  strm: {
    overrideServer: string
    format: 'fileid' | 'path' | 'direct' | 'custom'
    customBase: string
    structure: 'tree' | 'flat'
    updateMode: 'incremental' | 'sync'
    dirTimeCheck: boolean
    urlEncode: boolean
    bdmvMerge: boolean
    overwrite: boolean
    compareContent?: boolean
    preserveMtime?: boolean
    sub: boolean
    img: boolean
    nfo: boolean
    other: boolean
    keepLocal: boolean
    keepLocalAsset: boolean
    syncDeleteCloud: boolean
    syncDeleteLocal: boolean
  }
  metadata: {
    source: 'tmdb' | 'bangumi'
    lang: string
    writeNfo: boolean
    downloadPoster: boolean
    keepExisting: boolean
  }
  refresh: {
    servers: string[]
    mode: 'targeted' | 'library'
  }
  filter: {
    override?: boolean
    minSize: string
    minUnit: 'KB' | 'MB' | 'GB'
    maxSize: string
    maxUnit: 'MB' | 'GB'
    extMode: 'all' | 'include' | 'exclude'
    exts: string[]
    ignoreRegex: string
    skipKeywords: string[]
    scanConc: number
    subConc: number
    delayMs: number
    jitter: boolean
  }
  safety: {
    override?: boolean
    blockOnError: boolean
    blockFlatConflict: boolean
    maxDeletePct: number
    minFileCount: number
    graceRuns: number
  }
}

export interface StorageConn {
  id: string
  name: string
  type: string
  typeLabel: string
  status: 'online' | 'limited' | 'offline'
  latency: string
  usedPct: number
  usedLabel: string
  mountGuard: boolean
  rootPath: string
  host: string
  enabled?: boolean
  lastError?: string
  latencyMs?: number
  updatedAt?: string
  config?: {
    root_path?: string
    host?: string
    username?: string
    mount_file?: string
    public_url?: string
    extra?: Record<string, any>
  }
}

export interface FileEntry {
  id: string
  name: string
  path?: string
  fileId?: string
  isDir: boolean
  size: string
  sizeBytes?: number
  mtime: string
  mtimeNs?: number
  thumbUrl?: string
  kind: 'folder' | 'video' | 'sub' | 'other'
  ep?: number
  title?: string
  year?: string
  epTitle?: string
  quality?: string
}

export interface ExtensionItem {
  id: string
  name: string
  desc: string
  enabled: boolean
  config?: Record<string, any>
  fields: Array<{ k: string; label: string; type?: 'bool' | 'text'; val: string | boolean }>
}

export interface RunRecord {
  id: string
  taskId: string
  taskName: string
  status: 'running' | 'queued' | 'ok' | 'error' | 'offline' | 'cancelled'
  start: string
  ts?: number
  duration: string
  bytes: string
  ok: number
  skip: number
  fail: number
  empty: boolean
  detail: string
}

export interface LiveLogLine {
  id?: number
  _seq?: number
  runId?: string
  t: string
  fullTime?: string
  ts?: number
  lvl: 'info' | 'ok' | 'warn' | 'err'
  task: string
  taskId?: string
  msg: string
}

export interface CleanupItem {
  id: number
  file: string
  task: string
  size: string
  due: string
  dueAtIso?: string
  status: 'ready' | 'verifying' | 'deleting' | 'blocked'
  reason: string
}

export interface AuditEntry {
  id: string
  actor: string
  kind: 'human' | 'ai' | 'system'
  time: string
  ts?: number
  action: string
  scope: string
  reversible: boolean
  undone: boolean
  undoFn?: () => void
}

export interface McpClient {
  id: string
  name: string
  mask: string
  perms: Array<'read' | 'run' | 'config' | 'clean'>
  lastUsed: string
  calls: number
}

export interface MediaServer {
  id: string
  name: string
  type: string
  host: string
  apiKey?: string
  hasApiKey?: boolean
  autoRefresh: boolean
  status: 'online' | 'idle' | 'error'
}

export interface BackupSnapshot {
  id: string
  time: string
  ver: string
  size: string
  note: string
  verified: boolean
}
