import type { BuiltinRuleSpecItem, DefaultSubscribeConfig, SubscriptionItem } from '@/lib/api'

export const BUILTIN_MEDIA_TYPES = ['tv', 'anime', 'variety', 'movie', 'adult', 'other'] as const
type BuiltinMediaType = (typeof BUILTIN_MEDIA_TYPES)[number]

export const MEDIA_TYPE_LABEL: Record<string, string> = {
  tv: '剧集',
  anime: '番剧',
  variety: '综艺',
  movie: '电影',
  adult: '成人影片',
  other: '其他',
}

export function isBuiltinMediaType(mt: string): mt is BuiltinMediaType {
  return (BUILTIN_MEDIA_TYPES as readonly string[]).includes(mt)
}

export function isSingleVideoMediaType(mt: string): boolean {
  const k = (mt || '').trim().toLowerCase()
  return k === 'movie' || k === 'adult'
}

export function getMediaTypeLabel(
  mt: string,
  defaultConfigs?: Record<string, DefaultSubscribeConfig>,
): string {
  const k = (mt || '').trim().toLowerCase()
  if (MEDIA_TYPE_LABEL[k]) return MEDIA_TYPE_LABEL[k]
  const customLabel = defaultConfigs?.[k]?.label?.trim()
  if (customLabel) return customLabel
  return mt || '剧集'
}

export function getMediaTypeOptions(
  defaultConfigs?: Record<string, DefaultSubscribeConfig>,
  includeAll?: { value: string; label: string },
): Array<{ value: string; label: string }> {
  const opts: Array<{ value: string; label: string }> = includeAll ? [includeAll] : []
  for (const mt of BUILTIN_MEDIA_TYPES) {
    opts.push({ value: mt, label: MEDIA_TYPE_LABEL[mt] })
  }
  if (defaultConfigs) {
    const customKeys = Object.keys(defaultConfigs)
      .filter(k => !isBuiltinMediaType(k) && /^custom_[a-z0-9][a-z0-9_-]{0,39}$/.test(k))
      .sort()
    for (const k of customKeys) {
      opts.push({ value: k, label: defaultConfigs[k]?.label?.trim() || k })
    }
  }
  return opts
}

export function makeCustomMediaTypeKey(existingKeys: Iterable<string>): string {
  const taken = new Set(existingKeys)
  const base = `custom_${Date.now().toString(36)}`
  if (!taken.has(base)) return base
  let i = 1
  while (taken.has(`${base}_${i}`)) i++
  return `${base}_${i}`
}

export const ROUTING_LABEL: Record<string, string> = {
  prefer_primary: '主存储优先',
  match_source_drive: '同源网盘路由',
  mirror_both: '双盘镜像',
}

export const SOURCE_TYPE_LABEL: Record<string, string> = {
  share_guangya: '光鸭分享',
  share_123: '123 分享',
  hgeme_detail: '磁力详情页',
  magnet_set: '磁链集合',
}

export const WINDOW_STATE_LABEL: Record<string, string> = {
  UPCOMING: '待开播',
  WINDOW_ACTIVE: '追更窗口中',
  CAUGHT_UP: '已追平',
  MISSING_ALERT: '缺集告警',
  COMPLETED: '已完结',
}

export const ORIGIN_LABEL: Record<string, string> = {
  old_share: '老源分享',
  old_detail: '详情页追踪',
  tg: 'Telegram频道',
  gying: '观影',
  hgeme: '观影',
  zy4k: '臻影4K',
  btbtlb: '两个BT',
  seedhub: 'SeedHub',
  aipan: '爱盘',
  nyaa: 'Nyaa 动漫',
}

export function getCandidateSharer(c?: { sharer?: string; rawMeta?: Record<string, any> }): string {
  if (!c) return ''
  const direct = typeof c.sharer === 'string' ? c.sharer.trim() : ''
  if (direct) return direct
  const meta = typeof c.rawMeta?.sharer === 'string' ? c.rawMeta.sharer.trim() : ''
  return meta
}

export function parseLockedPointsMeta(c: { url?: string; rawMeta?: Record<string, any> }): {
  locked: boolean
  panId: string
  points: number
} {
  const url = String(c.url || '').trim()
  if (url.startsWith('zy4k-locked://')) {
    const rest = url.slice('zy4k-locked://'.length)
    const [hostPart, queryPart] = rest.split('?')
    const panId = (hostPart || '').replace(/^\/+|\/+$/g, '').trim()
    let points = 0
    if (queryPart) {
      const m = queryPart.match(/(?:^|&)points=(\d+)/)
      if (m) points = Number(m[1]) || 0
    }
    if (points === 0 && typeof c.rawMeta?.points === 'number') {
      points = c.rawMeta.points
    }
    return { locked: Boolean(panId), panId, points }
  }
  if (c.rawMeta?.locked === true && c.rawMeta?.panId) {
    return {
      locked: true,
      panId: String(c.rawMeta.panId).trim(),
      points: Number(c.rawMeta.points) || 0,
    }
  }
  return { locked: false, panId: '', points: 0 }
}

export const KIND_LABEL: Record<string, string> = {
  share_guangya: '光鸭分享',
  share_123: '123 分享',
  rapid: '云盘秒传',
  magnet: '云盘离线',
}

export const SOURCE_STATUS_LABEL: Record<string, string> = {
  active: '正常追踪',
  expired: '链接已失效',
  disabled_self_share: '自己的分享（已停用）',
  manual_disabled: '已手动停用',
}

export const PROVIDER_LABEL: Record<string, string> = {
  pan123: '123 云盘',
  guangya: '光鸭云盘',
  magnet: '磁力离线',
}

export const QUALITY_RANK_LABEL: Record<number, string> = {
  0: '4K',
  1: '1080P',
  2: '720P',
  3: '标清/其他',
  9: '未知',
}

export const CAND_STATUS_LABEL: Record<string, { label: string; tone: 'primary' | 'success' | 'warning' | 'danger' | 'muted' }> = {
  pending_approval: { label: '待确认', tone: 'warning' },
  needs_ai_review: { label: '待 AI 裁决', tone: 'primary' },
  approved: { label: '已批准', tone: 'primary' },
  executed: { label: '已执行', tone: 'success' },
  rejected: { label: '已忽略', tone: 'muted' },
  failed: { label: '执行失败', tone: 'danger' },
}

export const EP_STATUS_STYLE: Record<string, { label: string; cls: string }> = {
  verified: { label: '已验真', cls: 'border-[hsl(var(--success)/0.45)] bg-[hsl(var(--success-soft))] success-text' },
  saved: { label: '已转存', cls: 'border-[hsl(var(--success)/0.35)] bg-[hsl(var(--success-soft))] success-text' },
  offline_pending: { label: '离线中', cls: 'border-primary/40 bg-primary-soft primary-text' },
  missing: { label: '缺集', cls: 'border-[hsl(var(--warning)/0.45)] bg-[hsl(var(--warning-soft))] warning-text' },
  upcoming: { label: '未播', cls: 'border-border bg-subtle text-muted-foreground' },
}

export const QUALITY_OPTIONS: Array<{ value: string; label: string }> = [
  { value: '', label: '全部质量' },
  { value: 'Blu-?Ray.+VC-?1|Blu-?Ray.+AVC|UHD.+blu-?ray.+HEVC|MiniBD', label: '蓝光原盘' },
  { value: 'Remux', label: 'REMUX' },
  { value: 'Blu-?Ray', label: '蓝光' },
  { value: 'UHD|UltraHD', label: 'UHD' },
  { value: 'WEB-?DL|WEB-?RIP', label: 'WEB-DL' },
  { value: 'HDTV', label: 'HDTV' },
  { value: '[Hx].?265|HEVC', label: 'H.265 / HEVC' },
  { value: '[Hx].?264|AVC', label: 'H.264 / AVC' },
]

export const RESOLUTION_OPTIONS: Array<{ value: string; label: string }> = [
  { value: '', label: '全部分辨率' },
  { value: '4k|2160p|x2160', label: '4K / 2160P' },
  { value: '1080[pi]|x1080', label: '1080P' },
  { value: '720[pi]|x720', label: '720P' },
]

export const EFFECT_OPTIONS: Array<{ value: string; label: string }> = [
  { value: '', label: '全部特效' },
  { value: 'Dolby[\\s._-]+Vision|DOVI|杜比视界', label: '杜比视界' },
  { value: 'Atmos|杜比全景[声聲]', label: '杜比全景声' },
  { value: 'HDR10\\+?|HDRVivid|\\bHDR\\b', label: 'HDR / HDR10+' },
  { value: '\\bSDR\\b', label: 'SDR' },
  { value: '60\\s*fps|60\\s*帧', label: '60FPS' },
  { value: '\\b3D\\b', label: '3D' },
]

export const FALLBACK_BUILTINS: BuiltinRuleSpecItem[] = [
  { name: '4K', label: '4K', category: 'resolution', description: '4K / 2160P' },
  { name: '1080P', label: '1080P', category: 'resolution', description: '1080P' },
  { name: '720P', label: '720P', category: 'resolution', description: '720P' },
  { name: 'BLU', label: '蓝光原盘', category: 'source', description: 'BluRay 原盘' },
  { name: 'REMUX', label: 'REMUX', category: 'source', description: '无损 REMUX' },
  { name: 'BLURAY', label: 'BluRay', category: 'source', description: 'BluRay' },
  { name: 'UHD', label: 'UHD', category: 'source', description: 'UHD' },
  { name: 'WEBDL', label: 'WEB-DL', category: 'source', description: 'WEB-DL' },
  { name: 'HDTV', label: 'HDTV', category: 'source', description: 'HDTV' },
  { name: 'H265', label: 'H.265', category: 'codec', description: 'HEVC / x265' },
  { name: 'H264', label: 'H.264', category: 'codec', description: 'AVC / x264' },
  { name: 'DOLBY', label: '杜比视界', category: 'effect', description: 'Dolby Vision' },
  { name: 'ATMOS', label: '全景声', category: 'effect', description: 'Dolby Atmos' },
  { name: 'HDR', label: 'HDR', category: 'effect', description: 'HDR / HDR10+' },
  { name: 'SDR', label: 'SDR', category: 'effect', description: 'SDR' },
  { name: '60FPS', label: '60FPS', category: 'effect', description: '60帧' },
  { name: '3D', label: '3D', category: 'effect', description: '3D' },
  { name: 'CNSUB', label: '中字', category: 'subtitle', description: '中文字幕' },
  { name: 'SPECSUB', label: '特效字幕', category: 'subtitle', description: '特效字幕' },
  { name: 'CNVOI', label: '国语', category: 'audio', description: '国语配音' },
  { name: 'HKVOI', label: '粤语', category: 'audio', description: '粤语配音' },
]

export function fmtShortTime(iso?: string): string {
  if (!iso) return '—'
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return iso
  const mm = String(d.getMonth() + 1).padStart(2, '0')
  const dd = String(d.getDate()).padStart(2, '0')
  const hh = String(d.getHours()).padStart(2, '0')
  const mi = String(d.getMinutes()).padStart(2, '0')
  return `${mm}-${dd} ${hh}:${mi}`
}

export function parseLocalDateSafe(raw?: string): Date | null {
  if (!raw) return null
  const s = raw.trim()
  if (!s) return null
  const m = s.match(/^(\d{4})-(\d{2})-(\d{2})$/)
  if (m) {
    const d = new Date(Number(m[1]), Number(m[2]) - 1, Number(m[3]))
    return Number.isNaN(d.getTime()) ? null : d
  }
  const d = new Date(s)
  return Number.isNaN(d.getTime()) ? null : d
}

export function posterProxyUrl(raw?: string): string {
  const s = (raw || '').trim()
  if (!s) return ''
  try {
    const u = new URL(s)
    const host = u.hostname.toLowerCase()
    if (
      u.protocol === 'https:' &&
      (['image.tmdb.org', 'lain.bgm.tv', 'bgm.tv', 'assets.fanart.tv'].includes(host) ||
        /^(?:img[1-9]|qnmob3(?:-sign)?)\.doubanio\.com$/.test(host))
    ) {
      return `/api/v2/subscriptions/poster-proxy?url=${encodeURIComponent(s)}`
    }
  } catch {
    return ''
  }
  return ''
}

export function computeSubProgress(s: SubscriptionItem): {
  total: number
  done: number
  lack: number
  pct: number
  hasRange: boolean
} {
  const start = Math.max(1, s.startEpisode || 1)
  const rawTotal = s.totalEpisode || 0
  if (isSingleVideoMediaType(s.mediaType)) {
    const done = s.status === 'completed' || s.windowState === 'COMPLETED' || (s.currentPriority || 0) > 0 ? 1 : 0
    return { total: 1, done, lack: 1 - done, pct: done * 100, hasRange: true }
  }
  if (rawTotal <= 0 || rawTotal < start) {
    return { total: 0, done: 0, lack: s.lackEpisode || 0, pct: 0, hasRange: false }
  }
  const total = rawTotal - start + 1
  if (s.status !== 'completed' && s.windowState === 'UPCOMING' && !s.lastCheckAt && (s.lackEpisode || 0) === 0) {
    return { total, done: 0, lack: total, pct: 0, hasRange: true }
  }
  const lack = Math.max(0, Math.min(total, s.lackEpisode || 0))
  const done = Math.max(0, total - lack)
  return { total, done, lack, pct: Math.round((done / total) * 100), hasRange: true }
}

export interface SubFormState {
  id: string
  title: string
  aliasesText: string
  mediaType: string
  year: string
  seasonNum: string
  tmdbId: string
  bgmId: string
  doubanId: string
  posterUrl: string
  backdropUrl: string
  voteAverage: string
  overview: string
  keyword: string
  quality: string
  resolution: string
  effect: string
  includeRegex: string
  excludeRegex: string
  filterGroupIds: string[]
  customWords: string
  sourceSites: string[]
  startEpisode: string
  totalEpisode: string
  manualTotalEpisode: boolean
  episodeGroup: string
  searchIntervalHours: string
  primaryStorageId: string
  primaryDstPath: string
  secondaryStorageId: string
  secondaryDstPath: string
  routingPolicy: string
  linkedPipelineId: string
  autoMode: 'auto' | 'ask_first'
  zhOnly: boolean
  minQuality: string
  minSeeds: string
  allowUpgrade: boolean
  bestVersionFull: boolean
  scheduleOverrideJson: string
  syncSchedule: boolean
}

export function makeEmptySubForm(defaultStorageId: string): SubFormState {
  return {
    id: '',
    title: '',
    aliasesText: '',
    mediaType: 'tv',
    year: '',
    seasonNum: '1',
    tmdbId: '',
    bgmId: '',
    doubanId: '',
    posterUrl: '',
    backdropUrl: '',
    voteAverage: '',
    overview: '',
    keyword: '',
    quality: '',
    resolution: '',
    effect: '',
    includeRegex: '',
    excludeRegex: '',
    filterGroupIds: [],
    customWords: '',
    sourceSites: [],
    startEpisode: '1',
    totalEpisode: '',
    manualTotalEpisode: false,
    episodeGroup: '',
    searchIntervalHours: '0',
    primaryStorageId: defaultStorageId,
    primaryDstPath: '/nas/剧集/',
    secondaryStorageId: '',
    secondaryDstPath: '',
    routingPolicy: 'prefer_primary',
    linkedPipelineId: '',
    autoMode: 'auto',
    zhOnly: true,
    minQuality: '1080p',
    minSeeds: '5',
    allowUpgrade: false,
    bestVersionFull: false,
    scheduleOverrideJson: '{}',
    syncSchedule: true,
  }
}

export const DEFAULT_DST_PATH_BY_TYPE: Record<string, string> = {
  tv: '/nas/剧集',
  anime: '/nas/番剧',
  variety: '/nas/综艺',
  movie: '/nas/电影',
  adult: '/nas/成人影片',
  other: '/nas/其他',
}

export function applyDefaultConfigToForm(
  base: SubFormState,
  cfg?: DefaultSubscribeConfig,
  mediaType?: string,
): SubFormState {
  const customDir = cfg?.label?.trim() ? `/nas/${cfg.label.trim()}` : ''
  const fallbackDstPath = mediaType
    ? DEFAULT_DST_PATH_BY_TYPE[mediaType] || customDir || base.primaryDstPath
    : base.primaryDstPath
  return {
    ...base,
    ...(mediaType ? { mediaType } : {}),
    primaryStorageId: cfg?.primaryStorageId || base.primaryStorageId,
    primaryDstPath: cfg?.primaryDstPath || fallbackDstPath,
    secondaryStorageId: cfg?.secondaryStorageId || '',
    secondaryDstPath: cfg?.secondaryDstPath || '',
    routingPolicy: cfg?.routingPolicy || 'prefer_primary',
    linkedPipelineId: cfg?.linkedPipelineId || '',
    autoMode: cfg?.autoMode === 'ask_first' ? 'ask_first' : 'auto',
    zhOnly: cfg?.zhOnly !== false,
    minQuality: cfg?.minQuality || '1080p',
    minSeeds: String(cfg?.minSeeds ?? 5),
    quality: cfg?.quality || '',
    resolution: cfg?.resolution || '',
    effect: cfg?.effect || '',
    includeRegex: cfg?.includeRegex || '',
    excludeRegex: cfg?.excludeRegex || '',
    filterGroupIds: Array.isArray(cfg?.filterGroupIds) ? [...cfg.filterGroupIds] : [],
    customWords: cfg?.customWords || '',
    sourceSites: Array.isArray(cfg?.sourceSites) ? [...cfg.sourceSites] : [],
    searchIntervalHours: String(cfg?.searchIntervalHours || 0),
    allowUpgrade: Boolean(cfg?.allowUpgrade),
    bestVersionFull: Boolean(cfg?.bestVersionFull),
  }
}

function isCloudStorage(s: { type?: string }): boolean {
  const t = (s.type || '').trim().toLowerCase()
  return Boolean(t && !t.startsWith('local'))
}

export function getCloudStorages<T extends { type?: string }>(list: T[]): T[] {
  return list.filter(isCloudStorage)
}

export function pickDefaultCloudStorageId<T extends { id: string; type?: string }>(list: T[]): string {
  const clouds = getCloudStorages(list)
  return clouds.find(x => {
    const t = (x.type || '').toLowerCase()
    return t.includes('123') || t.includes('guangya')
  })?.id || clouds[0]?.id || ''
}

export function subToForm(s: SubscriptionItem): SubFormState {
  return {
    id: s.id,
    title: s.title,
    aliasesText: (s.aliases || []).join(', '),
    mediaType: s.mediaType || 'tv',
    year: s.year ? String(s.year) : '',
    seasonNum: String(s.seasonNum ?? 1),
    tmdbId: s.tmdbId ? String(s.tmdbId) : '',
    bgmId: s.bgmId ? String(s.bgmId) : '',
    doubanId: s.doubanId || '',
    posterUrl: s.posterUrl || '',
    backdropUrl: s.backdropUrl || '',
    voteAverage: s.voteAverage && s.voteAverage > 0 ? String(s.voteAverage) : '',
    overview: s.overview || '',
    keyword: s.keyword || '',
    quality: s.quality || '',
    resolution: s.resolution || '',
    effect: s.effect || '',
    includeRegex: s.includeRegex || '',
    excludeRegex: s.excludeRegex || '',
    filterGroupIds: Array.isArray(s.filterGroupIds) ? [...s.filterGroupIds] : [],
    customWords: s.customWords || '',
    sourceSites: Array.isArray(s.sourceSites) ? [...s.sourceSites] : [],
    startEpisode: String(s.startEpisode && s.startEpisode > 0 ? s.startEpisode : 1),
    totalEpisode: s.totalEpisode && s.totalEpisode > 0 ? String(s.totalEpisode) : '',
    manualTotalEpisode: Boolean(s.manualTotalEpisode),
    episodeGroup: s.episodeGroup || '',
    searchIntervalHours: String(s.searchIntervalHours || 0),
    primaryStorageId: s.primaryStorageId,
    primaryDstPath: s.primaryDstPath,
    secondaryStorageId: s.secondaryStorageId || '',
    secondaryDstPath: s.secondaryDstPath || '',
    routingPolicy: s.routingPolicy || 'prefer_primary',
    linkedPipelineId: s.linkedPipelineId || '',
    autoMode: s.autoMode === 'ask_first' ? 'ask_first' : 'auto',
    zhOnly: Boolean(s.zhOnly),
    minQuality: s.minQuality || '1080p',
    minSeeds: String(s.minSeeds ?? 5),
    allowUpgrade: Boolean(s.allowUpgrade),
    bestVersionFull: Boolean(s.bestVersionFull),
    scheduleOverrideJson: s.scheduleOverrideJson || '{}',
    syncSchedule: false,
  }
}
