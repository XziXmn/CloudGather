import { api } from '@/lib/api'

export interface PathDirEntry {
  name: string
  path: string
  isDir: boolean
  size?: number
}

export type PathScene =
  | 'subscription'
  | 'task_src'
  | 'task_dst'
  | 'subdir'
  | 'audit'
  | 'move'
  | 'rapid_file'
  | 'strm_root'
  | 'cache_dir'
  | 'mapping_server'
  | 'mapping_storage'

export interface PathMediaContext {
  mediaType?: string
  title?: string
  year?: string
  seasonNum?: string
  tmdbId?: string
  isDefault?: boolean
}

export interface PathPrediction {
  path: string
  label?: string
  tag: '智能预测' | '常用' | '推荐'
}

const DIR_CACHE_TTL_MS = 30_000
const RECENT_STORAGE_KEY = 'cirro:recent-paths:v1'
const MAX_RECENT_PER_STORAGE = 8

interface CacheItem {
  ts: number
  entries: PathDirEntry[]
}

const dirCache = new Map<string, CacheItem>()
const inflight = new Map<string, Promise<PathDirEntry[]>>()

export function normalizeSlashPath(raw: string): string {
  const s = (raw || '').trim().replace(/\\/g, '/')
  if (!s) return '/'
  if (/^\.\//.test(s)) {
    const rest = s.slice(2).replace(/\/+/g, '/').replace(/\/+$/, '')
    return rest ? `./${rest}` : '.'
  }
  const hasLead = s.startsWith('/')
  const cleaned = s.replace(/\/+/g, '/').replace(/\/+$/, '')
  if (!cleaned) return '/'
  return hasLead ? cleaned : `/${cleaned}`
}

export function joinSlashPath(base: string, seg: string): string {
  const b = (base || '').trim().replace(/\\/g, '/').replace(/\/+$/, '')
  const s = (seg || '').trim().replace(/\\/g, '/').replace(/^\/+/, '').replace(/\/+$/, '')
  if (!b || b === '/') return s ? `/${s}` : '/'
  if (!s) return b
  return `${b}/${s}`
}

export function splitBrowseTarget(input: string, relativeTo?: string): { browseDir: string; filterTerm: string } {
  const raw = (input || '').trim().replace(/\\/g, '/')
  const base = relativeTo ? normalizeSlashPath(relativeTo) : ''
  if (!raw || raw === '/') {
    return { browseDir: base || '/', filterTerm: '' }
  }
  if (raw.startsWith('./') || raw === '.') {
    return { browseDir: base || '/', filterTerm: '' }
  }
  const endsWithSlash = raw.endsWith('/')
  const full = base ? joinSlashPath(base, raw.replace(/^\/+/, '')) : normalizeSlashPath(raw)
  if (endsWithSlash) {
    return { browseDir: full, filterTerm: '' }
  }
  const idx = full.lastIndexOf('/')
  if (idx <= 0) {
    return { browseDir: base || '/', filterTerm: full.replace(/^\//, '') }
  }
  const parent = full.slice(0, idx) || '/'
  if (base && parent.length < base.length && base.startsWith(parent)) {
    return { browseDir: base, filterTerm: full.slice(idx + 1) }
  }
  return { browseDir: parent, filterTerm: full.slice(idx + 1) }
}

export function stripRelativePrefix(absPath: string, relativeTo?: string): string {
  const full = normalizeSlashPath(absPath)
  if (!relativeTo) return full
  const base = normalizeSlashPath(relativeTo)
  if (base === '/') return full.replace(/^\/+/, '')
  if (full === base) return ''
  if (full.startsWith(base + '/')) {
    return full.slice(base.length + 1)
  }
  return full.replace(/^\/+/, '')
}

function cacheKey(storageId: string, dirPath: string): string {
  return `${storageId}::${normalizeSlashPath(dirPath)}`
}

export async function fetchDirEntriesCached(
  storageId: string,
  dirPath: string,
  force = false,
): Promise<PathDirEntry[]> {
  const sid = (storageId || '').trim()
  if (!sid) return []
  const norm = normalizeSlashPath(dirPath)
  const key = cacheKey(sid, norm)
  const now = Date.now()
  if (!force) {
    const hit = dirCache.get(key)
    if (hit && now - hit.ts < DIR_CACHE_TTL_MS) {
      return hit.entries
    }
    const pending = inflight.get(key)
    if (pending) return pending
  }
  const promise = api.listFiles(sid, norm, force)
    .then(list => {
      const entries: PathDirEntry[] = (Array.isArray(list) ? list : [])
        .filter((it: any) => it && typeof it.name === 'string' && it.name.trim())
        .map((it: any) => ({
          name: it.name,
          path: it.path ? normalizeSlashPath(String(it.path)) : joinSlashPath(norm, it.name),
          isDir: Boolean(it.isDir),
          size: typeof it.size === 'number' ? it.size : undefined,
        }))
        .sort((a, b) => {
          if (a.isDir !== b.isDir) return a.isDir ? -1 : 1
          return a.name.localeCompare(b.name, 'zh-CN')
        })
      dirCache.set(key, { ts: Date.now(), entries })
      return entries
    })
    .finally(() => {
      inflight.delete(key)
    })
  inflight.set(key, promise)
  return promise
}

export function invalidateDirCache(storageId: string, dirPath?: string) {
  const sid = (storageId || '').trim()
  if (!sid) return
  if (dirPath !== undefined) {
    dirCache.delete(cacheKey(sid, dirPath))
    return
  }
  const prefix = `${sid}::`
  for (const k of Array.from(dirCache.keys())) {
    if (k.startsWith(prefix)) dirCache.delete(k)
  }
}

export function getCachedRootDirs(storageId: string): string[] {
  const sid = (storageId || '').trim()
  if (!sid) return []
  const hit = dirCache.get(cacheKey(sid, '/'))
  if (!hit) return []
  return hit.entries.filter(e => e.isDir).map(e => e.name)
}

export interface ResolvedDirResult {
  resolvedDir: string
  entries: PathDirEntry[]
  rootDirs: string[]
}

export async function resolveNearestExistingDir(
  storageId: string,
  targetDir: string,
  forceLast = false,
): Promise<ResolvedDirResult> {
  const norm = normalizeSlashPath(targetDir)
  const segs = norm === '/' || norm.startsWith('./') || norm === '.'
    ? []
    : norm.split('/').filter(Boolean)

  // Always resolve '/' first (cached for 30s; refreshes when target is '/' and forceLast=true)
  let currentPath = '/'
  let currentEntries = await fetchDirEntriesCached(storageId, '/', segs.length === 0 && forceLast)
  const rootDirs = currentEntries.filter(e => e.isDir).map(e => e.name)

  for (let i = 0; i < segs.length; i++) {
    const seg = segs[i]
    const matched =
      currentEntries.find(e => e.isDir && e.name === seg) ||
      currentEntries.find(e => e.isDir && e.name.toLowerCase() === seg.toLowerCase())
    if (!matched) {
      break
    }
    const nextPath = joinSlashPath(currentPath, matched.name)
    const isLast = i === segs.length - 1
    currentEntries = await fetchDirEntriesCached(storageId, nextPath, isLast && forceLast)
    currentPath = nextPath
  }

  return { resolvedDir: currentPath, entries: currentEntries, rootDirs }
}

/* ---------------- Recent paths memory (localStorage) ---------------- */

function readRecentMap(): Record<string, string[]> {
  try {
    const raw = window.localStorage.getItem(RECENT_STORAGE_KEY)
    if (!raw) return {}
    const parsed = JSON.parse(raw)
    return parsed && typeof parsed === 'object' ? parsed : {}
  } catch {
    return {}
  }
}

function writeRecentMap(map: Record<string, string[]>) {
  try {
    window.localStorage.setItem(RECENT_STORAGE_KEY, JSON.stringify(map))
  } catch {
    // ignore storage quota errors
  }
}

export function getRecentPaths(storageId: string): string[] {
  const key = (storageId || '').trim() || '__global__'
  const map = readRecentMap()
  const list = map[key]
  return Array.isArray(list) ? list.filter(x => typeof x === 'string' && x.trim()) : []
}

export function recordRecentPath(storageId: string, pathVal: string) {
  const val = (pathVal || '').trim()
  if (!val) return
  const key = (storageId || '').trim() || '__global__'
  const map = readRecentMap()
  const prev = Array.isArray(map[key]) ? map[key] : []
  map[key] = [val, ...prev.filter(x => x !== val)].slice(0, MAX_RECENT_PER_STORAGE)
  writeRecentMap(map)
}

/* ---------------- Scene-based smart path predictions ---------------- */

const MEDIA_CAT_MAP: Record<string, string> = {
  tv: '剧集',
  anime: '番剧',
  variety: '综艺',
  movie: '电影',
}

function sanitizeFolderName(raw: string): string {
  return (raw || '')
    .trim()
    .replace(/[<>:"/\\|?*\x00-\x1f]/g, ' ')
    .replace(/\s+/g, ' ')
    .trim()
}

function detectBasePrefix(rootDirs: string[]): string {
  const candidates = ['nas', '影视库', '影视', 'media', '媒体', '媒体库']
  const lowerMap = new Map(rootDirs.map(d => [d.toLowerCase(), d]))
  for (const c of candidates) {
    const matched = lowerMap.get(c.toLowerCase())
    if (matched) return `/${matched}`
  }
  return ''
}

export function buildPathPredictions(opts: {
  scene?: PathScene
  currentValue?: string
  rootDirs?: string[]
  recentPaths?: string[]
  extraHints?: string[]
  media?: PathMediaContext
  relativeTo?: string
}): PathPrediction[] {
  const {
    scene = 'task_dst',
    currentValue = '',
    rootDirs = [],
    recentPaths = [],
    extraHints = [],
    media,
    relativeTo,
  } = opts

  const rawOut: PathPrediction[] = []
  const seen = new Set<string>()
  const push = (p: string, tag: PathPrediction['tag'], label?: string) => {
    const cleaned = (p || '').trim()
    if (!cleaned || seen.has(cleaned)) return
    seen.add(cleaned)
    rawOut.push({ path: cleaned, tag, label })
  }

  const basePrefix = detectBasePrefix(rootDirs)
  const rootLower = new Set(rootDirs.map(d => d.toLowerCase()))

  if (scene === 'subscription') {
    const mt = (media?.mediaType || 'tv').toLowerCase()
    const cat = MEDIA_CAT_MAP[mt] || '剧集'
    const title = sanitizeFolderName(media?.title || '')
    const year = (media?.year || '').trim().replace(/[^\d]/g, '').slice(0, 4)
    const tmdbId = (media?.tmdbId || '').trim().replace(/[^\d]/g, '')
    const seasonNum = Math.max(1, Number(media?.seasonNum) || 1)
    const seasonDir = `Season ${String(seasonNum).padStart(2, '0')}`
    const titleFolder = title ? (year ? `${title} (${year})` : title) : ''
    const titleWithTmdb = titleFolder && tmdbId ? `${titleFolder} [tmdbid=${tmdbId}]` : ''

    if (!media?.isDefault && titleFolder) {
      const catBase = basePrefix ? `${basePrefix}/${cat}` : `/${cat}`
      if (mt === 'movie') {
        if (titleWithTmdb) push(`${catBase}/${titleWithTmdb}`, '智能预测', '标准含 TMDB 编号')
        push(`${catBase}/${titleFolder}`, '智能预测', '按片名归档')
        if (basePrefix) push(`/${cat}/${titleFolder}`, '智能预测')
      } else {
        if (titleWithTmdb) push(`${catBase}/${titleWithTmdb}/${seasonDir}`, '智能预测', '标准季目录含 TMDB')
        push(`${catBase}/${titleFolder}/${seasonDir}`, '智能预测', '标准剧集季目录')
        if (basePrefix) push(`/${cat}/${titleFolder}/${seasonDir}`, '智能预测')
      }
      // Also derive from recent/existing category parents
      for (const h of [...recentPaths, ...extraHints]) {
        const norm = normalizeSlashPath(h)
        if (norm !== '/' && norm.includes(cat)) {
          const parent = norm.split('/').slice(0, 3).join('/')
          if (parent && parent !== '/') {
            push(mt === 'movie' ? `${parent}/${titleFolder}` : `${parent}/${titleFolder}/${seasonDir}`, '智能预测', '沿用已有目录结构')
            break
          }
        }
      }
    } else {
      if (basePrefix) push(`${basePrefix}/${cat}`, '智能预测', '已探测到的分类目录')
      push(`/${cat}`, '推荐')
      push(`/${cat === '剧集' ? '番剧' : '剧集'}`, '推荐')
      push('/电影', '推荐')
    }
  } else if (scene === 'subdir' || scene === 'audit') {
    for (const d of rootDirs.slice(0, 5)) {
      push(stripRelativePrefix(joinSlashPath(relativeTo || '/', d), relativeTo), '智能预测')
    }
    for (const r of recentPaths.slice(0, 3)) {
      push(stripRelativePrefix(r, relativeTo), '常用')
    }
    for (const def of ['电影', '剧集', '番剧', '综艺']) {
      push(def, '推荐')
    }
  } else if (scene === 'strm_root') {
    for (const r of recentPaths) push(r, '常用')
    push('/app/data/media', '推荐', '容器默认目录')
    push('/cirro-strm', '推荐')
    push('./v2-data/strm', '推荐', '默认数据目录')
    push('/strm', '推荐')
    push('/vol1/strm', '推荐')
    push('/media/strm', '推荐')
  } else if (scene === 'cache_dir') {
    for (const r of recentPaths) push(r, '常用')
    push('/app/data/mediawarp-cache', '推荐', '容器默认缓存')
    push('/data/mediawarp-cache', '推荐')
    push('./v2-data/mediawarp-cache', '推荐', '默认缓存目录')
    push('/tmp/cirro-cache', '推荐')
    push('/vol1/cache/cirro', '推荐')
  } else if (scene === 'mapping_server') {
    for (const r of recentPaths) push(r, '常用')
    push('/media', '推荐')
    push('/media/movie', '推荐')
    push('/media/tv', '推荐')
    push('/strm', '推荐')
    push('/CloudNAS/123', '推荐')
    push('/CloudNAS/光鸭', '推荐')
  } else if (scene === 'rapid_file') {
    for (const r of recentPaths) push(r, '常用')
  } else {
    // task_src / task_dst / move / mapping_storage
    for (const h of extraHints) {
      if (h && h.trim()) push(normalizeSlashPath(h), '常用', '已有配置')
    }
    for (const r of recentPaths) push(r, '常用')
    if (basePrefix) {
      push(`${basePrefix}/电影`, '智能预测')
      push(`${basePrefix}/剧集`, '智能预测')
      push(`${basePrefix}/番剧`, '智能预测')
    }
    for (const d of ['电影', '剧集', '番剧', 'strm', '影视库']) {
      if (rootLower.has(d.toLowerCase())) push(`/${d}`, '智能预测', '已存在目录')
    }
    if (scene === 'task_dst') {
      push('/strm', '推荐')
      push('/影院链接/电影', '推荐')
      push('/影院链接/剧集', '推荐')
    } else if (scene === 'move' || scene === 'mapping_storage') {
      push('/', '推荐', '根目录')
      push('/电影', '推荐')
      push('/剧集', '推荐')
      push('/番剧', '推荐')
    } else {
      push('/电影', '推荐')
      push('/剧集', '推荐')
      push('/番剧', '推荐')
      push('/', '推荐', '根目录')
    }
  }

  // Filter softly by current typed value so predictions stay relevant while typing
  const q = currentValue.trim().toLowerCase()
  if (!q || q === '/') {
    return rawOut.slice(0, 5)
  }
  const exactFiltered = rawOut.filter(it => it.path.toLowerCase().includes(q) && it.path.toLowerCase() !== q)
  if (exactFiltered.length > 0) {
    return exactFiltered.slice(0, 5)
  }
  // Keep smart predictions visible even if typed prefix is novel
  const smart = rawOut.filter(it => it.tag === '智能预测' && it.path.toLowerCase() !== q)
  return (smart.length > 0 ? smart : rawOut.filter(it => it.path.toLowerCase() !== q)).slice(0, 5)
}
