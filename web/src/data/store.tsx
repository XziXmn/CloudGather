import React, { createContext, useContext, useEffect, useState } from 'react'
import { toast } from 'sonner'
import { api, type LibraryAuditStats, type MediaAssetRow, type MediaWarpConfig, type MediaWarpStats } from '@/lib/api'

export type PaletteId = 'sky' | 'morandi' | 'chinese' | 'dark'
export type RouteId = 'tasks' | 'files' | 'plugins' | 'logs' | 'settings'
export type TaskStep = 'backup' | 'strm' | 'metadata' | 'refresh'
export type TaskStatus = 'running' | 'idle' | 'queued' | 'offline' | 'error' | 'paused'
export type ScheduleMode = 'interval' | 'cron' | 'watch' | 'webhook'

export const TASK_STEP_ORDER: TaskStep[] = ['backup', 'strm', 'metadata', 'refresh']

export const TASK_STEPS: Record<TaskStep, { label: string; short: string; desc: string }> = {
  backup: { label: '备份', short: '备份', desc: '将源文件同步或归档到目标存储' },
  strm: { label: 'STRM 生成', short: 'STRM', desc: '生成免下载直链播放文件' },
  metadata: { label: '元数据更新', short: '元数据', desc: '识别影片并写入 NFO 与封面' },
  refresh: { label: '影库刷新', short: '刷新', desc: '通知影院服务器增量扫描' },
}

export function sortSteps(steps: TaskStep[]): TaskStep[] {
  return TASK_STEP_ORDER.filter(s => steps.includes(s))
}

export interface TaskItem {
  id: string
  name: string
  steps: TaskStep[]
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
    overwrite: boolean
    sub: boolean
    img: boolean
    nfo: boolean
    other: boolean
    keepLocal: boolean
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
  fields: Array<{ k: string; label: string; type?: 'bool' | 'text'; val: string | boolean }>
}

export interface RunRecord {
  id: string
  taskId: string
  taskName: string
  status: 'running' | 'ok' | 'error'
  start: string
  duration: string
  bytes: string
  ok: number
  skip: number
  fail: number
  empty: boolean
  detail: string
}

export interface LiveLogLine {
  t: string
  lvl: 'info' | 'ok' | 'warn' | 'err'
  task: string
  msg: string
}

export interface CleanupItem {
  id: number
  file: string
  task: string
  size: string
  due: string
  status: 'ready' | 'blocked'
  reason: string
}

export interface AuditEntry {
  id: string
  actor: string
  kind: 'human' | 'ai'
  time: string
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
  autoRefresh: boolean
  status: 'online' | 'idle'
}

export interface BackupSnapshot {
  id: string
  time: string
  ver: string
  size: string
  note: string
  verified: boolean
}

export const STORAGE_DRIVERS = [
  { id: 'local', name: '本地 / 挂载', sub: '含防脱盘保护', auth: 'form' as const },
  { id: 'openlist', name: 'OpenList', sub: '万能聚合网关', auth: 'form' as const },
  { id: 'webdav', name: 'WebDAV', sub: '标准协议', auth: 'form' as const },
  { id: 'pan123', name: '123 云盘', sub: '开放授权 / 账号', auth: 'oauth' as const },
  { id: 'guangya', name: '光鸭云盘', sub: '开放平台授权', auth: 'oauth' as const },
  { id: 'quark', name: '夸克网盘', sub: '含 TV 端扫码', auth: 'qr' as const },
  { id: 'pan115', name: '115 网盘', sub: 'App 扫码接入', auth: 'qr' as const },
  { id: 'cloud189', name: '天翼云盘', sub: '账号或扫码', auth: 'qr' as const },
  { id: 'cmcc', name: '移动云盘', sub: '账号授权', auth: 'form' as const },
  { id: 'xunlei', name: '迅雷网盘', sub: '扫码接入', auth: 'qr' as const },
  { id: 'ani', name: '番剧直链源', sub: 'ANi 类扩展', auth: 'form' as const },
  { id: 'custom_slot', name: '动态扩展插槽', sub: '按驱动描述渲染', auth: 'form' as const },
]

export const PALETTES: Array<{ id: PaletteId; label: string; desc: string; swatch: string }> = [
  { id: 'sky', label: '晴空', desc: '清澈浅蓝', swatch: '#55B7F5' },
  { id: 'morandi', label: '莫兰迪', desc: '雾杉暖灰', swatch: '#5D7E92' },
  { id: 'chinese', label: '天青', desc: '中式月白', swatch: '#408095' },
  { id: 'dark', label: '墨砚', desc: '深空暗色', swatch: '#1E293B' },
]

const initialTasks: TaskItem[] = [
  {
    id: 't1',
    name: '4K 电影全流程归档',
    steps: ['backup', 'strm', 'metadata', 'refresh'],
    activeStep: 'strm',
    enabled: true,
    status: 'running',
    scheduleMode: 'cron',
    scheduleText: '每 6 小时',
    cronExpr: '0 */6 * * *',
    srcStorage: 'st_local',
    srcPath: '/媒体下载/电影',
    midStorage: 'st_123',
    midPath: '/影视库/4K电影',
    dstStorage: 'st_local',
    dstPath: '/影院链接/电影',
    mediaServer: '飞牛影视',
    progress: 64,
    done: 18,
    total: 28,
    ok: 16,
    skip: 2,
    fail: 0,
    speed: '42.6 MB/s',
    currentFile: 'Dune.Part.Two.2024.2160p.REMUX.mkv',
    lastRun: '正在运行',
    nextRun: '完成后 6 小时',
    mountCheck: true,
    mountFile: '.mount_ok',
    backup: { writeMode: 'copy', ifMissing: true, ifSizeDiff: true, ifNewer: true, forceOverwrite: false, slowMode: false, threads: 3, cleanEnabled: true, cleanDays: 7, cleanBase: 'synced', removeEmptyParent: true, maxParentDepth: 2, forceRemoveNonEmpty: false },
    strm: { overrideServer: '', format: 'fileid', customBase: '', structure: 'tree', overwrite: false, sub: true, img: true, nfo: true, other: false, keepLocal: true, syncDeleteCloud: true, syncDeleteLocal: false },
    metadata: { source: 'tmdb', lang: 'zh-CN', writeNfo: true, downloadPoster: true, keepExisting: true },
    refresh: { servers: ['飞牛影视', 'Emby'], mode: 'targeted' },
    filter: { minSize: '50', minUnit: 'MB', maxSize: '', maxUnit: 'GB', extMode: 'include', exts: ['mkv', 'mp4', 'iso'], ignoreRegex: 'Sample|Extras', skipKeywords: ['预告片', '花絮'], scanConc: 4, subConc: 2, delayMs: 250, jitter: true },
    safety: { blockOnError: true, blockFlatConflict: true, maxDeletePct: 30, minFileCount: 100, graceRuns: 3 },
  },
  {
    id: 't2',
    name: '新番每日同步',
    steps: ['strm', 'metadata', 'refresh'],
    enabled: true,
    status: 'idle',
    scheduleMode: 'interval',
    scheduleText: '每 30 分钟',
    cronExpr: '*/30 * * * *',
    srcStorage: 'st_quark',
    srcPath: '/追番/2026冬季',
    midStorage: 'st_123',
    midPath: '',
    dstStorage: 'st_local',
    dstPath: '/影院链接/番剧',
    mediaServer: 'Emby',
    progress: 100,
    done: 36,
    total: 36,
    ok: 36,
    skip: 0,
    fail: 0,
    speed: '',
    currentFile: '',
    lastRun: '12 分钟前',
    nextRun: '18 分钟后',
    mountCheck: false,
    mountFile: '',
    backup: { writeMode: 'copy', ifMissing: true, ifSizeDiff: false, ifNewer: true, forceOverwrite: false, slowMode: false, threads: 2, cleanEnabled: false, cleanDays: 0, cleanBase: 'synced', removeEmptyParent: false, maxParentDepth: 1, forceRemoveNonEmpty: false },
    strm: { overrideServer: '', format: 'path', customBase: '', structure: 'tree', overwrite: false, sub: true, img: true, nfo: true, other: false, keepLocal: true, syncDeleteCloud: true, syncDeleteLocal: false },
    metadata: { source: 'bangumi', lang: 'zh-CN', writeNfo: true, downloadPoster: true, keepExisting: true },
    refresh: { servers: ['Emby'], mode: 'targeted' },
    filter: { minSize: '10', minUnit: 'MB', maxSize: '', maxUnit: 'GB', extMode: 'all', exts: [], ignoreRegex: '', skipKeywords: ['PV'], scanConc: 3, subConc: 2, delayMs: 400, jitter: true },
    safety: { blockOnError: true, blockFlatConflict: true, maxDeletePct: 25, minFileCount: 80, graceRuns: 3 },
  },
  {
    id: 't3',
    name: '纪录片归档到光鸭',
    steps: ['backup'],
    enabled: true,
    status: 'queued',
    scheduleMode: 'watch',
    scheduleText: '实时监听',
    cronExpr: '',
    srcStorage: 'st_local',
    srcPath: '/媒体下载/纪录片',
    midStorage: 'st_123',
    midPath: '',
    dstStorage: 'st_guangya',
    dstPath: '/归档/纪录片',
    mediaServer: '',
    progress: 0,
    done: 0,
    total: 4,
    ok: 0,
    skip: 0,
    fail: 0,
    speed: '',
    currentFile: '等待前序通道释放',
    lastRun: '2 小时前',
    nextRun: '排队中',
    mountCheck: true,
    mountFile: '.disk_id',
    backup: { writeMode: 'hardlink', ifMissing: true, ifSizeDiff: true, ifNewer: false, forceOverwrite: false, slowMode: true, threads: 1, cleanEnabled: false, cleanDays: 14, cleanBase: 'created', removeEmptyParent: true, maxParentDepth: 2, forceRemoveNonEmpty: false },
    strm: { overrideServer: '', format: 'fileid', customBase: '', structure: 'tree', overwrite: false, sub: true, img: true, nfo: true, other: false, keepLocal: true, syncDeleteCloud: false, syncDeleteLocal: false },
    metadata: { source: 'tmdb', lang: 'zh-CN', writeNfo: false, downloadPoster: false, keepExisting: true },
    refresh: { servers: [], mode: 'targeted' },
    filter: { minSize: '', minUnit: 'MB', maxSize: '', maxUnit: 'GB', extMode: 'exclude', exts: ['part', 'tmp'], ignoreRegex: '', skipKeywords: [], scanConc: 2, subConc: 1, delayMs: 600, jitter: true },
    safety: { blockOnError: true, blockFlatConflict: true, maxDeletePct: 30, minFileCount: 100, graceRuns: 3 },
  },
  {
    id: 't4',
    name: '经典合集同步（115）',
    steps: ['strm', 'refresh'],
    enabled: true,
    status: 'offline',
    scheduleMode: 'cron',
    scheduleText: '每天 03:17',
    cronExpr: '17 3 * * *',
    srcStorage: 'st_115',
    srcPath: '/影视收藏/经典',
    midStorage: 'st_123',
    midPath: '',
    dstStorage: 'st_local',
    dstPath: '/影院链接/经典',
    mediaServer: '飞牛影视',
    progress: 0,
    done: 0,
    total: 0,
    ok: 0,
    skip: 0,
    fail: 0,
    speed: '',
    currentFile: '存储「115 网盘」离线，已自动暂停防写穿',
    lastRun: '昨天 03:17',
    nextRun: '等待存储恢复',
    mountCheck: true,
    mountFile: '.115_mount',
    backup: { writeMode: 'copy', ifMissing: true, ifSizeDiff: true, ifNewer: true, forceOverwrite: false, slowMode: false, threads: 2, cleanEnabled: false, cleanDays: 0, cleanBase: 'synced', removeEmptyParent: false, maxParentDepth: 1, forceRemoveNonEmpty: false },
    strm: { overrideServer: '', format: 'fileid', customBase: '', structure: 'tree', overwrite: false, sub: true, img: true, nfo: true, other: false, keepLocal: true, syncDeleteCloud: true, syncDeleteLocal: false },
    metadata: { source: 'tmdb', lang: 'zh-CN', writeNfo: true, downloadPoster: true, keepExisting: true },
    refresh: { servers: ['飞牛影视'], mode: 'targeted' },
    filter: { minSize: '', minUnit: 'MB', maxSize: '', maxUnit: 'GB', extMode: 'all', exts: [], ignoreRegex: '', skipKeywords: [], scanConc: 2, subConc: 2, delayMs: 800, jitter: true },
    safety: { blockOnError: true, blockFlatConflict: true, maxDeletePct: 20, minFileCount: 50, graceRuns: 3 },
  },
  {
    id: 't5',
    name: '家庭录像异地冷备',
    steps: ['backup'],
    enabled: true,
    status: 'error',
    scheduleMode: 'cron',
    scheduleText: '每天 04:23',
    cronExpr: '23 4 * * *',
    srcStorage: 'st_local',
    srcPath: '/家庭相册/录像',
    midStorage: 'st_123',
    midPath: '',
    dstStorage: 'st_webdav',
    dstPath: '/Backup/Family',
    mediaServer: '',
    progress: 78,
    done: 14,
    total: 18,
    ok: 12,
    skip: 0,
    fail: 2,
    speed: '',
    currentFile: '2 个文件上传超时，14 分钟后自动重试',
    lastRun: '今天 04:31',
    nextRun: '14 分钟后重试',
    mountCheck: false,
    mountFile: '',
    backup: { writeMode: 'copy', ifMissing: true, ifSizeDiff: true, ifNewer: true, forceOverwrite: false, slowMode: true, threads: 1, cleanEnabled: false, cleanDays: 0, cleanBase: 'synced', removeEmptyParent: false, maxParentDepth: 1, forceRemoveNonEmpty: false },
    strm: { overrideServer: '', format: 'path', customBase: '', structure: 'tree', overwrite: false, sub: false, img: false, nfo: false, other: false, keepLocal: true, syncDeleteCloud: false, syncDeleteLocal: false },
    metadata: { source: 'tmdb', lang: 'zh-CN', writeNfo: false, downloadPoster: false, keepExisting: true },
    refresh: { servers: [], mode: 'targeted' },
    filter: { minSize: '', minUnit: 'MB', maxSize: '', maxUnit: 'GB', extMode: 'all', exts: [], ignoreRegex: '', skipKeywords: [], scanConc: 2, subConc: 1, delayMs: 300, jitter: false },
    safety: { blockOnError: true, blockFlatConflict: true, maxDeletePct: 30, minFileCount: 100, graceRuns: 3 },
  },
  {
    id: 't6',
    name: '综艺外部回调更新',
    steps: ['strm', 'metadata', 'refresh'],
    enabled: false,
    status: 'paused',
    scheduleMode: 'webhook',
    scheduleText: '外部回调',
    cronExpr: '',
    srcStorage: 'st_123',
    srcPath: '/影视库/综艺',
    midStorage: 'st_123',
    midPath: '',
    dstStorage: 'st_local',
    dstPath: '/影院链接/综艺',
    mediaServer: 'Jellyfin',
    progress: 0,
    done: 0,
    total: 0,
    ok: 0,
    skip: 0,
    fail: 0,
    speed: '',
    currentFile: '',
    lastRun: '3 天前',
    nextRun: '已暂停',
    mountCheck: false,
    mountFile: '',
    backup: { writeMode: 'copy', ifMissing: true, ifSizeDiff: true, ifNewer: true, forceOverwrite: false, slowMode: false, threads: 2, cleanEnabled: false, cleanDays: 0, cleanBase: 'synced', removeEmptyParent: false, maxParentDepth: 1, forceRemoveNonEmpty: false },
    strm: { overrideServer: '', format: 'direct', customBase: '', structure: 'flat', overwrite: false, sub: true, img: true, nfo: false, other: false, keepLocal: true, syncDeleteCloud: false, syncDeleteLocal: false },
    metadata: { source: 'tmdb', lang: 'zh-CN', writeNfo: true, downloadPoster: true, keepExisting: true },
    refresh: { servers: ['Jellyfin'], mode: 'targeted' },
    filter: { minSize: '', minUnit: 'MB', maxSize: '', maxUnit: 'GB', extMode: 'all', exts: [], ignoreRegex: '', skipKeywords: [], scanConc: 3, subConc: 2, delayMs: 200, jitter: true },
    safety: { blockOnError: true, blockFlatConflict: true, maxDeletePct: 30, minFileCount: 100, graceRuns: 3 },
  },
]

const initialStorages: StorageConn[] = [
  { id: 'st_local', name: '本地存储', type: 'local', typeLabel: '本地 / 挂载', status: 'online', latency: '1 ms', usedPct: 46, usedLabel: '6.4 TB / 14 TB', mountGuard: true, rootPath: '/vol1', host: '本地目录' },
  { id: 'st_123', name: '123 云盘', type: 'pan123', typeLabel: '123 云盘', status: 'online', latency: '68 ms', usedPct: 31, usedLabel: '6.2 TB / 20 TB', mountGuard: false, rootPath: '/影视库', host: '官方开放授权' },
  { id: 'st_guangya', name: '光鸭云盘', type: 'guangya', typeLabel: '光鸭云盘', status: 'online', latency: '92 ms', usedPct: 18, usedLabel: '1.8 TB / 10 TB', mountGuard: false, rootPath: '/归档', host: '官方开放授权' },
  { id: 'st_quark', name: '夸克网盘', type: 'quark', typeLabel: '夸克网盘', status: 'limited', latency: '184 ms', usedPct: 72, usedLabel: '4.3 TB / 6 TB', mountGuard: false, rootPath: '/追番', host: 'TV 扫码已授权' },
  { id: 'st_115', name: '115 网盘', type: 'pan115', typeLabel: '115 网盘', status: 'offline', latency: '超时', usedPct: 58, usedLabel: '29 TB / 50 TB', mountGuard: true, rootPath: '/影视收藏', host: '等待挂载恢复' },
  { id: 'st_webdav', name: '家宽 WebDAV', type: 'webdav', typeLabel: 'WebDAV', status: 'online', latency: '39 ms', usedPct: 54, usedLabel: '2.2 TB / 4 TB', mountGuard: false, rootPath: '/Backup', host: 'https://dav.home.lan' },
]

const initialFilesTree: Record<string, FileEntry[]> = {
  'st_quark:/': [
    { id: 'f_dir1', name: '追番', isDir: true, size: '18 项', mtime: '今天 02:14', kind: 'folder' },
    { id: 'f_dir2', name: '电影收藏', isDir: true, size: '42 项', mtime: '昨天 19:08', kind: 'folder' },
  ],
  'st_quark:/追番': [
    { id: 'f_dir3', name: '2026冬季', isDir: true, size: '6 项', mtime: '今天 02:14', kind: 'folder' },
    { id: 'f_dir4', name: '经典完结', isDir: true, size: '12 项', mtime: '04-12', kind: 'folder' },
  ],
  'st_quark:/追番/2026冬季': [
    { id: 'f1', name: '[Nekomoe] Frieren - 01 [1080p].mkv', isDir: false, size: '1.42 GB', mtime: '昨天 21:30', kind: 'video', ep: 1, title: '葬送的芙莉莲', year: '2023', epTitle: '冒险的终点', quality: '1080p' },
    { id: 'f2', name: '[Nekomoe] Frieren - 02 [1080p].mkv', isDir: false, size: '1.38 GB', mtime: '昨天 21:32', kind: 'video', ep: 2, title: '葬送的芙莉莲', year: '2023', epTitle: '没必要是魔法', quality: '1080p' },
    { id: 'f3', name: '[Nekomoe] Frieren - 03 [1080p].mkv', isDir: false, size: '1.51 GB', mtime: '今天 01:08', kind: 'video', ep: 3, title: '葬送的芙莉莲', year: '2023', epTitle: '杀人魔法', quality: '1080p' },
    { id: 'f4', name: '[Nekomoe] Frieren - 03_v2 [1080p].mkv', isDir: false, size: '1.53 GB', mtime: '今天 01:12', kind: 'video', ep: 3, title: '葬送的芙莉莲', year: '2023', epTitle: '杀人魔法', quality: '1080p' },
    { id: 'f5', name: 'Frieren.S01E01.zh-Hans.ass', isDir: false, size: '128 KB', mtime: '今天 02:10', kind: 'sub' },
    { id: 'f6', name: '花絮与访谈', isDir: true, size: '3 项', mtime: '昨天 18:20', kind: 'folder' },
  ],
}

const initialExtensions: ExtensionItem[] = [
  { id: 'ext_name', name: '自定义链接命名规则', desc: '按影视模板或规则重写生成的播放链接文件名', enabled: true, fields: [{ k: 'pattern', label: '命名表达式', val: '{stem}' }] },
  { id: 'ext_clean', name: '文件名异常字符清洗', desc: '自动替换或移除不兼容各系统的特殊字符与多余空格', enabled: true, fields: [{ k: 'replace', label: '替代字符', val: '_' }, { k: 'trim', label: '移除首尾空格', type: 'bool', val: true }] },
  { id: 'ext_thumb', name: '视频封面缩略图抽取', desc: '调用系统音视频组件自动抓取封面图', enabled: false, fields: [{ k: 'sec', label: '截取时间点（秒）', val: '12' }, { k: 'width', label: '输出宽度', val: '640' }] },
  { id: 'ext_skip', name: '跳过关键词过滤', desc: '匹配指定关键词的文件或目录直接略过处理', enabled: true, fields: [{ k: 'words', label: '关键词列表', val: '预告片, 花絮, Sample' }] },
  { id: 'ext_scan', name: '高级扫描过滤规则', desc: '组合路径正则与大小范围跳过无需扫描的子树', enabled: false, fields: [{ k: 'regex', label: '忽略路径规则', val: '(^|/)@eaDir($|/)' }] },
  { id: 'ext_rewrite', name: '链接内容正则替换', desc: '批量替换生成链接中的旧域名或历史目录前缀', enabled: false, fields: [{ k: 'from', label: '查找内容', val: 'old.nas.local' }, { k: 'to', label: '替换为', val: 'media.home.lan' }] },
  { id: 'ext_iso', name: 'Infuse 原盘 ISO 兼容修复', desc: '优化蓝光原盘镜像在 Infuse 下的识别与起播体验', enabled: true, fields: [{ k: 'mode', label: '处理方式', val: '保留目录结构并补充标头' }] },
  { id: 'ext_delay', name: '列举防风控延时', desc: '在目录请求间加入随机微停顿，降低网盘限流概率', enabled: true, fields: [{ k: 'minMs', label: '最小间隔（毫秒）', val: '180' }, { k: 'maxMs', label: '最大间隔（毫秒）', val: '420' }] },
  { id: 'ext_fnos', name: '飞牛影视自动刷新通知', desc: '任务完成后自动向飞牛影视发送增量刷新', enabled: true, fields: [{ k: 'debounce', label: '合并等待（秒）', val: '8' }] },
]

interface AppContextValue {
  palette: PaletteId
  setPalette: (p: PaletteId) => void
  route: RouteId
  setRoute: (r: RouteId) => void
  compact: boolean
  setCompact: (v: boolean) => void
  schedulerRunning: boolean
  setSchedulerRunning: (v: boolean) => void
  emptyDemo: boolean
  setEmptyDemo: (v: boolean) => void

  tasks: TaskItem[]
  setTasks: React.Dispatch<React.SetStateAction<TaskItem[]>>
  storages: StorageConn[]
  setStorages: React.Dispatch<React.SetStateAction<StorageConn[]>>
  storageName: (id: string) => string
  flowText: (storageId: string, path: string) => string

  filesTree: Record<string, FileEntry[]>
  setFilesTree: React.Dispatch<React.SetStateAction<Record<string, FileEntry[]>>>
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
  addAudit: (action: string, scope: string, reversible?: boolean, undoFn?: () => void) => void
  undoAudit: (id: string) => void

  playback: {
    enabled: boolean
    signEnabled: boolean
    ttl: string
    lanBypass: boolean
    linkMode: string
    cacheHit: string
    baseUrl: string
    proxyEnabled: boolean
    proxyPort: string
    proxyUpstream: string
    prewarm: boolean
    extPlayer: boolean
    hideTips: boolean
    infuseIso: boolean
  }
  setPlayback: React.Dispatch<React.SetStateAction<AppContextValue['playback']>>
  mediaWarp: MediaWarpConfig
  setMediaWarp: React.Dispatch<React.SetStateAction<MediaWarpConfig>>
  mediaWarpStats: MediaWarpStats
  setMediaWarpStats: React.Dispatch<React.SetStateAction<MediaWarpStats>>
  mediaAssets: MediaAssetRow[]
  setMediaAssets: React.Dispatch<React.SetStateAction<MediaAssetRow[]>>
  auditStats: LibraryAuditStats
  setAuditStats: React.Dispatch<React.SetStateAction<LibraryAuditStats>>
  backendOnline: boolean
  appVersion: string
  configPath: string
  capabilitiesCount: number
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
  logTab: string
  setLogTab: (t: string) => void
}

const AppContext = createContext<AppContextValue | null>(null)

export function AppProvider({ children }: { children: React.ReactNode }) {
  const [palette, setPaletteState] = useState<PaletteId>('sky')
  const [route, setRoute] = useState<RouteId>('tasks')
  const [compact, setCompactState] = useState(false)
  const [schedulerRunning, setSchedulerRunning] = useState(true)
  const [emptyDemo, setEmptyDemo] = useState(false)

  const [tasks, setTasks] = useState<TaskItem[]>(initialTasks)
  const [storages, setStorages] = useState<StorageConn[]>(initialStorages)
  const [filesTree, setFilesTree] = useState<Record<string, FileEntry[]>>(initialFilesTree)
  const [extensions, setExtensions] = useState<ExtensionItem[]>(initialExtensions)
  const [webhookToken, setWebhookToken] = useState('wh_9f3c2a7d1e5b8840')

  const [runs, setRuns] = useState<RunRecord[]>([
    { id: 'r1', taskId: 't1', taskName: '4K 电影全流程归档', status: 'running', start: '今天 14:12', duration: '进行中', bytes: '14.8 GB', ok: 16, skip: 2, fail: 0, empty: false, detail: '已完成前 16 部电影备份，正在执行 STRM 生成与元数据更新。' },
    { id: 'r2', taskId: 't2', taskName: '新番每日同步', status: 'ok', start: '今天 14:00', duration: '6 秒', bytes: '0 B', ok: 0, skip: 36, fail: 0, empty: true, detail: '未检测到目录变化，已快速跳过。' },
    { id: 'r3', taskId: 't2', taskName: '新番每日同步', status: 'ok', start: '今天 13:30', duration: '11 秒', bytes: '2.1 MB', ok: 2, skip: 34, fail: 0, empty: false, detail: '新增 2 个 STRM 文件与字幕，已刷新 Emby。' },
    { id: 'r4', taskId: 't5', taskName: '家庭录像异地冷备', status: 'error', start: '今天 04:23', duration: '8 分 14 秒', bytes: '3.2 GB', ok: 12, skip: 0, fail: 2, empty: false, detail: '远端写入连接中断（2026_spring_04.mp4, 2026_spring_05.mp4），已加入自动重试队列。' },
    { id: 'r5', taskId: 't3', taskName: '纪录片归档到光鸭', status: 'ok', start: '昨天 22:00', duration: '4 秒', bytes: '0 B', ok: 0, skip: 18, fail: 0, empty: true, detail: '全部文件与云端一致，无变动。' },
  ])
  const [liveLogs, setLiveLogs] = useState<LiveLogLine[]>([
    { t: '14:12:04', lvl: 'info', task: '4K 电影全流程归档', msg: '开始步骤 [备份]：本地存储 / 媒体下载 / 电影' },
    { t: '14:12:06', lvl: 'info', task: '4K 电影全流程归档', msg: '自动跳过 2 个未改动目录，节省 14 次远端请求' },
    { t: '14:13:18', lvl: 'ok', task: '4K 电影全流程归档', msg: '备份校验完成：Oppenheimer.2023.2160p.mkv（62.4 GB）' },
    { t: '14:13:19', lvl: 'ok', task: '4K 电影全流程归档', msg: '开始步骤 [STRM 生成] → [元数据更新] → [影库刷新]' },
    { t: '14:13:45', lvl: 'warn', task: '夸克网盘', msg: '检测到响应略慢（184 ms），已自动启用请求微延时保护' },
    { t: '14:14:02', lvl: 'err', task: '家庭录像异地冷备', msg: '远端写入超时：2026_spring_04.mp4，等待 14 分钟后自动重试' },
    { t: '14:14:11', lvl: 'info', task: 'MCP', msg: '外部客户端「Claude Desktop」查询了任务运行状态与待清理列表' },
  ])
  const [cleanupQueue, setCleanupQueue] = useState<CleanupItem[]>([
    { id: 1, file: 'Interstellar.2014.2160p.REMUX.mkv', task: '4K 电影全流程归档', size: '54.2 GB', due: '已到期（第 8 天）', status: 'ready', reason: '远端文件存在且大小一致，可复核清理' },
    { id: 2, file: 'Blade.Runner.2049.2160p.mkv', task: '4K 电影全流程归档', size: '38.7 GB', due: '明天到期', status: 'ready', reason: '远端已核验，到期后可执行清理' },
    { id: 3, file: '2026_spring_04.mp4', task: '家庭录像异地冷备', size: '1.9 GB', due: '已暂停', status: 'blocked', reason: '远端尚未确认完整落盘，安全策略已拦截删除' },
  ])
  const [auditLog, setAuditLog] = useState<AuditEntry[]>([
    { id: 'au1', actor: 'Claude Desktop', kind: 'ai', time: '今天 14:08', action: '创建了任务「新番每日同步」', scope: '任务调度', reversible: true, undone: false },
    { id: 'au2', actor: '我', kind: 'human', time: '今天 11:24', action: '修改了直链防盗链有效期为 6 小时', scope: '播放网关', reversible: true, undone: false },
    { id: 'au3', actor: '我', kind: 'human', time: '昨天 22:15', action: '批量重命名「经典完结」目录（12 项）', scope: '夸克网盘', reversible: true, undone: false },
  ])
  const [playback, setPlayback] = useState({
    enabled: true,
    signEnabled: true,
    ttl: '6h',
    lanBypass: true,
    linkMode: 'fileid',
    cacheHit: '96.4%',
    baseUrl: 'http://cirro.home.lan:8086',
    proxyEnabled: true,
    proxyPort: '8097',
    proxyUpstream: 'http://127.0.0.1:8096',
    prewarm: true,
    extPlayer: true,
    hideTips: true,
    infuseIso: true,
  })
  const [mediaWarp, setMediaWarp] = useState<MediaWarpConfig>({
    enabled: true,
    signEnabled: true,
    ttl: '6h',
    lanBypass: true,
    linkMode: 'fileid',
    baseUrl: 'http://127.0.0.1:8086',
    proxyEnabled: false,
    proxyPort: 8097,
    proxyUpstream: 'http://127.0.0.1:8096',
    disableTranscode: true,
    forceDirectPlay: true,
    prewarm: true,
    infuseIsoFix: true,
    pathMappings: [{ serverPrefix: '/media', storageId: 'local-default', storagePrefix: '/' }],
    clientFilterMode: 'off',
    clientFilterList: ['Infuse', 'VidHub', 'SenPlayer', 'Fileball', 'PotPlayer'],
    webEnhanceEnabled: true,
    extPlayerScript: true,
    actorPlus: true,
    fanartShow: false,
    beautifyCss: true,
    hideTips: true,
    danmakuEnabled: false,
    danmakuUrl: '',
  })
  const [mediaWarpStats, setMediaWarpStats] = useState<MediaWarpStats>({
    totalRequests: 0,
    cacheHits: 0,
    cacheMisses: 0,
    cacheHitRate: '96.4%',
    redirected302: 0,
    blockedClients: 0,
    proxyRunning: false,
    proxyListenAddr: '',
    proxyUpstream: 'http://127.0.0.1:8096',
    savedApiCalls: 0,
  })
  const [mediaAssets, setMediaAssets] = useState<MediaAssetRow[]>([])
  const [auditStats, setAuditStats] = useState<LibraryAuditStats>({ total: 0, ok: 0, duplicate: 0, deadLink: 0, unmatched: 0, missing: 0 })
  const [backendOnline, setBackendOnline] = useState(false)
  const [appVersion, setAppVersion] = useState('v2.0.0-beta.5')
  const [configPath, setConfigPath] = useState('v2-data')
  const [capabilitiesCount, setCapabilitiesCount] = useState(16)
  const [sampleUrl, setSampleUrl] = useState('')
  const [systemSettings, setSystemSettings] = useState<Record<string, any>>({
    schedulerRunning: true,
    maxRetries: 3,
    maxStorages: 2,
    maxTasks: 4,
    heartbeatGuard: true,
    globalCleanup: true,
    proxyUrl: '',
    authEnabled: false,
    mcpEnabled: true,
    webhookToken: 'wh_9f3c2a7d1e5b8840',
    cd2Enabled: false,
    cd2Mappings: [],
    mpEnabled: false,
    mpMappings: [],
    embyDeleteSync: false,
    embyDeletePrefix: '/影院链接/',
  })

  useEffect(() => {
    let active = true
    let es: EventSource | null = null
    api
      .bootstrap()
      .then(data => {
        if (!active) return
        setBackendOnline(true)
        if (data.version) setAppVersion(String(data.version))
        if (data.configPath) setConfigPath(String(data.configPath))
        if (typeof data.capabilities === 'number') setCapabilitiesCount(data.capabilities)
        if (data.sampleUrl) setSampleUrl(String(data.sampleUrl))
        if (Array.isArray(data.storages)) setStorages(data.storages)
        if (Array.isArray(data.pipelines)) setTasks(data.pipelines.map(normalizePipeline))
        if (Array.isArray(data.plugins)) setExtensions(data.plugins)
        if (Array.isArray(data.runs)) setRuns(data.runs)
        if (Array.isArray(data.logs)) setLiveLogs(data.logs)
        if (Array.isArray(data.cleanup)) setCleanupQueue(data.cleanup)
        if (Array.isArray(data.audit)) setAuditLog(data.audit)
        if (Array.isArray(data.mcpClients)) setMcpClients(data.mcpClients)
        if (Array.isArray(data.backups)) setBackups(data.backups)
        if (Array.isArray(data.mediaServers)) setMediaServers(data.mediaServers)
        if (data.settings) {
          setSystemSettings(data.settings)
          if (typeof data.settings.schedulerRunning === 'boolean') setSchedulerRunning(data.settings.schedulerRunning)
          if (typeof data.settings.mcpEnabled === 'boolean') setMcpEnabled(data.settings.mcpEnabled)
          if (data.settings.webhookToken) setWebhookToken(data.settings.webhookToken)
        }
        if (data.mediawarp) setMediaWarp(data.mediawarp)
        if (data.mediawarpStats) setMediaWarpStats(data.mediawarpStats)
        if (Array.isArray(data.assets)) setMediaAssets(data.assets)
        try {
          es = new EventSource('/api/v2/events')
          es.addEventListener('log', evt => {
            try {
              const parsed = JSON.parse((evt as MessageEvent).data)
              if (parsed?.data) setLiveLogs(prev => [parsed.data, ...prev].slice(0, 200))
            } catch { /* ignore */ }
          })
          es.addEventListener('pipeline', evt => {
            try {
              const parsed = JSON.parse((evt as MessageEvent).data)
              const p = parsed?.data
              if (p?.id) {
                setTasks(prev =>
                  prev.map(t => (t.id === p.id ? normalizePipeline({ ...t, ...p }) : t)),
                )
              }
            } catch { /* ignore */ }
          })
        } catch { /* ignore */ }
      })
      .catch(() => {
        /* Standalone frontend preview mode — keeps rich demo dataset */
      })
    return () => {
      active = false
      es?.close()
    }
  }, [])
  const [mediaServers, setMediaServers] = useState<MediaServer[]>([
    { id: 'ms1', name: '飞牛影视', type: 'fnos', host: 'http://127.0.0.1:5666', autoRefresh: true, status: 'online' },
    { id: 'ms2', name: 'Emby', type: 'emby', host: 'http://192.168.1.20:8096', autoRefresh: true, status: 'online' },
    { id: 'ms3', name: 'Jellyfin', type: 'jellyfin', host: 'http://192.168.1.21:8096', autoRefresh: false, status: 'idle' },
    { id: 'ms4', name: 'Plex', type: 'plex', host: 'http://192.168.1.22:32400', autoRefresh: false, status: 'idle' },
  ])
  const [mcpEnabled, setMcpEnabled] = useState(true)
  const [mcpClients, setMcpClients] = useState<McpClient[]>([
    { id: 'mc1', name: 'Claude Desktop', mask: 'mcp_ck_8f4a••••••91e2', perms: ['read', 'run', 'config'], lastUsed: '6 分钟前', calls: 142 },
    { id: 'mc2', name: 'Cursor 助手', mask: 'mcp_ck_3b19••••••c407', perms: ['read', 'run', 'config', 'clean'], lastUsed: '2 小时前', calls: 38 },
  ])
  const [backups, setBackups] = useState<BackupSnapshot[]>([
    { id: 'bk1', time: '今天 03:00', ver: 'v2.0.0-beta', size: '4.2 MB', note: '每日自动快照', verified: true },
    { id: 'bk2', time: '昨天 18:40', ver: 'v2.0.0-beta', size: '4.0 MB', note: '迁移旧版配置前备份', verified: true },
  ])

  const [taskModal, setTaskModal] = useState<AppContextValue['taskModal']>({ open: false, editing: null })
  const [storageModal, setStorageModal] = useState<AppContextValue['storageModal']>({ open: false, editing: null })
  const [settingsTab, setSettingsTab] = useState('storage')
  const [logTab, setLogTab] = useState('runs')

  const setPalette = (p: PaletteId) => {
    setPaletteState(p)
    document.documentElement.dataset.palette = p
    document.documentElement.dataset.theme = p === 'dark' ? 'dark' : 'light'
    document.documentElement.classList.toggle('dark', p === 'dark')
  }

  const setCompact = (v: boolean) => {
    setCompactState(v)
    document.documentElement.dataset.compact = v ? 'true' : 'false'
  }

  const storageName = (id: string) => storages.find(s => s.id === id)?.name || '未指定'
  const flowText = (storageId: string, path: string) => {
    const segs = (path || '').split('/').filter(Boolean)
    return segs.length ? `${storageName(storageId)} / ${segs.join(' / ')}` : storageName(storageId)
  }

  const addAudit = (action: string, scope: string, reversible = false, undoFn?: () => void) => {
    setAuditLog(prev => [
      { id: 'au_' + Date.now() + Math.random().toString(36).slice(2, 5), actor: '我', kind: 'human', time: '刚刚', action, scope, reversible, undone: false, undoFn },
      ...prev,
    ])
  }

  const undoAudit = (id: string) => {
    setAuditLog(prev => prev.map(a => {
      if (a.id !== id || a.undone) return a
      if (a.undoFn) a.undoFn()
      else toast.success(`已撤销：${a.action}`)
      return { ...a, undone: true }
    }))
  }

  return (
    <AppContext.Provider
      value={{
        palette, setPalette,
        route, setRoute,
        compact, setCompact,
        schedulerRunning, setSchedulerRunning,
        emptyDemo, setEmptyDemo,
        tasks, setTasks,
        storages, setStorages,
        storageName, flowText,
        filesTree, setFilesTree,
        extensions, setExtensions,
        webhookToken, setWebhookToken,
        runs, setRuns,
        liveLogs, setLiveLogs,
        cleanupQueue, setCleanupQueue,
        auditLog, addAudit, undoAudit,
        playback, setPlayback,
        mediaWarp, setMediaWarp,
        mediaWarpStats, setMediaWarpStats,
        mediaAssets, setMediaAssets,
        auditStats, setAuditStats,
        backendOnline,
        appVersion,
        configPath,
        capabilitiesCount,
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

export function normalizePipeline(raw: any): TaskItem {
  const def = makeDefaultTask()
  return {
    ...def,
    ...raw,
    steps: Array.isArray(raw?.steps) && raw.steps.length ? raw.steps : def.steps,
    progress: typeof raw?.progress === 'number' ? raw.progress : raw?.status === 'idle' ? 100 : 0,
    done: typeof raw?.done === 'number' ? raw.done : 0,
    total: typeof raw?.total === 'number' ? raw.total : 0,
    ok: typeof raw?.ok === 'number' ? raw.ok : 0,
    skip: typeof raw?.skip === 'number' ? raw.skip : 0,
    fail: typeof raw?.fail === 'number' ? raw.fail : 0,
    speed: raw?.speed || '',
    currentFile: raw?.currentFile || '',
    backup: { ...def.backup, ...(raw?.backup || {}) },
    strm: { ...def.strm, ...(raw?.strm || {}) },
    metadata: { ...def.metadata, ...(raw?.metadata || {}) },
    refresh: { ...def.refresh, ...(raw?.refresh || {}), servers: Array.isArray(raw?.refresh?.servers) ? raw.refresh.servers : [] },
    filter: {
      ...def.filter,
      ...(raw?.filter || {}),
      exts: Array.isArray(raw?.filter?.exts) ? raw.filter.exts : [],
      skipKeywords: Array.isArray(raw?.filter?.skipKeywords) ? raw.filter.skipKeywords : [],
    },
    safety: { ...def.safety, ...(raw?.safety || {}) },
  }
}

export function makeDefaultTask(preset?: { name: string; srcStorage: string; srcPath: string }, defaultStorageId?: string): TaskItem {
  const baseSt = preset?.srcStorage || defaultStorageId || 'st_local'
  const dstSt = defaultStorageId || 'st_local'
  return {
    id: 't_' + Date.now(),
    name: preset?.name || '',
    steps: ['backup', 'strm', 'refresh'],
    enabled: true,
    status: 'idle',
    scheduleMode: 'cron',
    scheduleText: '每天 03:17',
    cronExpr: '17 3 * * *',
    srcStorage: baseSt,
    srcPath: preset?.srcPath || '/媒体下载/新片',
    midStorage: dstSt,
    midPath: '/影视库/新片',
    dstStorage: dstSt,
    dstPath: '/影院链接/新片',
    mediaServer: '飞牛影视',
    progress: 0,
    done: 0,
    total: 0,
    ok: 0,
    skip: 0,
    fail: 0,
    speed: '',
    currentFile: '',
    lastRun: '从未运行',
    nextRun: '明天 03:17',
    mountCheck: true,
    mountFile: '.mount_ok',
    backup: { writeMode: 'copy', ifMissing: true, ifSizeDiff: true, ifNewer: true, forceOverwrite: false, slowMode: false, threads: 2, cleanEnabled: false, cleanDays: 7, cleanBase: 'synced', removeEmptyParent: true, maxParentDepth: 2, forceRemoveNonEmpty: false },
    strm: { overrideServer: '', format: 'fileid', customBase: '', structure: 'tree', overwrite: false, sub: true, img: true, nfo: true, other: false, keepLocal: true, syncDeleteCloud: true, syncDeleteLocal: false },
    metadata: { source: 'tmdb', lang: 'zh-CN', writeNfo: true, downloadPoster: true, keepExisting: true },
    refresh: { servers: ['飞牛影视'], mode: 'targeted' },
    filter: { minSize: '', minUnit: 'MB', maxSize: '', maxUnit: 'GB', extMode: 'all', exts: [], ignoreRegex: '', skipKeywords: [], scanConc: 3, subConc: 2, delayMs: 250, jitter: true },
    safety: { blockOnError: true, blockFlatConflict: true, maxDeletePct: 30, minFileCount: 100, graceRuns: 3 },
  }
}
