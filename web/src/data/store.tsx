import React, { createContext, useContext, useEffect, useState } from 'react'
import { toast } from 'sonner'
import { api, type LibraryAuditStats, type MediaAssetRow, type MediaWarpConfig, type MediaWarpStats, type StorageCapabilities, type SubscriptionItem } from '@/lib/api'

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

export const ACTION_NODE_TYPES: TaskModuleType[] = [
  'file_sync',
  'strm_gen',
  'metadata_scrape',
  'metadata_complete',
  'metadata_zh',
  'media_refresh',
]

export const MODIFIERS_BY_NODE: Partial<Record<TaskModuleType, TaskModuleType[]>> = {
  file_sync: ['source_cleanup', 'filename_fix', 'keyword_filter', 'rate_limit'],
  strm_gen: ['sidecar_sync', 'cover_extract', 'strm_rename', 'strm_rewrite', 'iso_compat', 'filename_fix', 'keyword_filter', 'rate_limit'],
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

export const MODULE_CATALOG: ModuleDef[] = [
  { type: 'file_sync', name: '文件同步', short: '文件同步', category: 'core', categoryLabel: '核心同步', desc: '将源文件同步到目标存储，支持复制、硬链接与软链接', defaultConfig: { writeMode: 'copy', ifMissing: true, ifSizeDiff: true, ifNewer: true, forceOverwrite: false, slowMode: false, threads: 2 } },
  { type: 'strm_gen', name: 'STRM 生成', short: 'STRM', category: 'core', categoryLabel: '核心同步', desc: '扫描视频生成 .strm 播放文件，支持目录时间检查与 BDMV 合并', defaultConfig: { format: 'fileid', structure: 'tree', updateMode: 'incremental', dirTimeCheck: true, urlEncode: true, bdmvMerge: true, overwrite: false, keepLocalAsset: true, compareContent: false, preserveMtime: false } },
  { type: 'sidecar_sync', name: '元数据下载', short: '元数据下载', category: 'media', categoryLabel: '元数据', desc: '同步同目录的字幕、海报与 NFO 文件', defaultConfig: { sub: true, img: true, nfo: true, other: false, overwrite: false } },
  { type: 'metadata_scrape', name: '自动刮削', short: '自动刮削', category: 'media', categoryLabel: '元数据', desc: '完整四层 NFO（movie/tvshow/season/episode）与高清海报、背景、ClearLogo、季海报、单集剧照刮削', defaultConfig: { source: 'tmdb', lang: 'zh-CN', imageQuality: 'original', writeNfo: true, downloadPoster: true, downloadFanart: true, downloadClearlogo: true, downloadSeasonPoster: true, downloadEpisodeThumb: true, keepExisting: true, maxActors: '15', concurrency: '4' } },
  { type: 'metadata_complete', name: '刮削补全', short: '刮削补全', category: 'media', categoryLabel: '元数据', desc: '复用已有 NFO ID 精准补缺三层 NFO、海报、Logo、剧照与占位标题/空简介', defaultConfig: { source: 'tmdb', lang: 'zh-CN', fillNfo: true, fillPoster: true, fillFanart: false, fillClearlogo: true, fillSeasonPoster: true, fillEpisodeThumb: true, fillMissingFields: true, concurrency: '4' } },
  { type: 'metadata_zh', name: '元数据汉化', short: '元数据汉化', category: 'media', categoryLabel: '元数据', desc: '多级中文回退 + 日文假名检测 + 类型词典 + Bangumi 补全 + 可选 AI 翻译兜底', defaultConfig: { lang: 'zh-CN', translateTitle: true, translatePlot: true, translateGenre: true, translateTagline: true, onlyNonChinese: true, fallbackBangumi: true, aiFallback: false } },
  { type: 'cover_extract', name: '封面提取', short: '封面提取', category: 'media', categoryLabel: '元数据', desc: '优先获取网盘缩略图，无图时调用 ffmpeg 截帧生成', defaultConfig: { preferCloudThumb: true, ffmpegFallback: true, sec: '12', width: '640', template: '{name}.jpg' } },
  { type: 'strm_rename', name: 'STRM 重命名', short: 'STRM 重命名', category: 'rules', categoryLabel: '命名与规则', desc: '缩短冗长影视文件名并在末尾追加网盘名称（如 龙门镖局S01E01(123pan).strm）', defaultConfig: { pattern: '{short}{(,cloud,)}.strm', cloudLabel: '', maxTitleLen: '24', stripEnglishAlias: true } },
  { type: 'strm_rewrite', name: '链接替换', short: '链接替换', category: 'rules', categoryLabel: '命名与规则', desc: '签名前替换 STRM 中的域名或路径片段，支持正则', defaultConfig: { from: '', to: '', regex: false } },
  { type: 'iso_compat', name: 'ISO 兼容', short: 'ISO 兼容', category: 'rules', categoryLabel: '命名与规则', desc: '蓝光原盘输出 .iso.strm 并避开查询参数干扰 Infuse', defaultConfig: { suffix: '.iso.strm', stripSignQuery: true } },
  { type: 'filename_fix', name: '文件名修正', short: '文件名修正', category: 'rules', categoryLabel: '命名与规则', desc: '清理非法字符并支持 230 字节超长截断', defaultConfig: { replace: '_', trim: true, compatTruncate: true } },
  { type: 'keyword_filter', name: '关键词过滤', short: '关键词过滤', category: 'rules', categoryLabel: '命名与规则', desc: '按关键词或正则排除或仅保留匹配的文件和目录', defaultConfig: { mode: 'exclude', words: '预告片, 花絮, Sample, 广告', useRegex: false } },
  { type: 'rate_limit', name: '请求限速', short: '请求限速', category: 'rules', categoryLabel: '命名与规则', desc: '扫描与下载间加入随机延时，降低网盘风控', defaultConfig: { minMs: '180', maxMs: '420' } },
  { type: 'media_refresh', name: '自动刷新', short: '自动刷新', category: 'notify', categoryLabel: '后置与清理', desc: '完成后通知飞牛影视 / Emby / Jellyfin / Plex 刷新', defaultConfig: { mode: 'targeted', servers: ['飞牛影视'], onlyOnChange: true } },
  { type: 'source_cleanup', name: '延迟清理', short: '延迟清理', category: 'notify', categoryLabel: '后置与清理', desc: '同步确认后将源文件加入待清理队列，到期双重校验删除', defaultConfig: { cleanDays: 7, cleanBase: 'synced', removeEmptyParent: true, maxParentDepth: 2, forceRemoveNonEmpty: false } },
]

export const STRM_RENAME_PRESETS: Array<{ label: string; pattern: string }> = [
  { label: '括号网盘', pattern: '{short}{(,cloud,)}.strm' },
  { label: '横杠网盘', pattern: '{short}{-,cloud}.strm' },
  { label: '含年份', pattern: '{title}{(,year,)}{ ,se}{-,cloud}.strm' },
  { label: '仅加后缀', pattern: '{stem}{-,cloud}.strm' },
  { label: '保持原名', pattern: '{stem}.strm' },
]

export function previewStrmRename(
  sampleFile: string,
  cfg: { pattern?: string; cloudLabel?: string; maxTitleLen?: string | number; stripEnglishAlias?: boolean },
  fallbackCloud = '123pan',
): string {
  const dot = sampleFile.lastIndexOf('.')
  const ext = dot >= 0 ? sampleFile.slice(dot + 1).toLowerCase() : ''
  const rawStem = dot >= 0 ? sampleFile.slice(0, dot) : sampleFile
  const noisePrefix = /^(?:\[[^\]]*\]|【[^】]*】)\s*/
  const dateYMDRe = /(?:19|20)\d{2}-\d{2}-\d{2}/g
  const spEpRe = /(?:^|[\s._\-\(\[【])(?:SP|OVA|OAD|特别篇|特別篇|番外)[\s._-]*(\d{1,3})(?:$|[\s._\-\)\]】])/i
  const cnEpRe = /第\s*([零一二三四五六七八九十百]+)\s*[集话話]/
  const seasonTagRe = /(?:^|[\s._\-\(\[【])(?:S(\d{1,2})|Season[\s._-]*(\d{1,2})|第\s*(\d{1,2})\s*季)(?:$|[\s._\-\)\]】])/i
  const protectedLatinTailRe = /^(?:I|II|III|IV|V|VI|VII|VIII|IX|X|Zero|OVA|OAD|SP|Final|Plus|EX|DX|GT|Z|S|Part\s*\d+|Season\s*\d+|Vol\.?\s*\d+)$/i
  const pureLatinAliasRe = /^[A-Za-z][A-Za-z0-9\s:：.\-_'’&!]*$/
  const parseCnNum = (raw: string): number => {
    const map: Record<string, number> = { 零: 0, 一: 1, 二: 2, 两: 2, 三: 3, 四: 4, 五: 5, 六: 6, 七: 7, 八: 8, 九: 9 }
    let total = 0
    let cur = 0
    for (const ch of raw) {
      if (ch === '百') {
        total += (cur || 1) * 100
        cur = 0
      } else if (ch === '十') {
        total += (cur || 1) * 10
        cur = 0
      } else if (ch in map) {
        cur = map[ch]
      }
    }
    return total + cur
  }
  const epRe = /(?:S(\d{1,4})E(\d{1,4})(?:[-_]?[Ee](\d{1,4})|-(\d{2,4})(?:$|[\s._\-\)\]]))?|(?:^|[\s._\-\(\[])(\d{1,2})x(\d{2,4})(?:-(\d{2,4}))?(?:$|[\s._\-\)\]])|第\s*(\d{1,4})\s*[集话話]|(?:^|[\s._\-\(\[【])(?:E[Pp][\s._-]?(\d{1,4})|E(\d{2,4}))(?:$|[\s._\-\)\]】])|-\s*(\d{2,4})\s*(?:[\-_\(\[]|\s+(?:1080p|2160p|720p|4K|REMUX|x264|x265|HEVC)))/i
  const qualityRe = /(?:^|[\s._\-\(\[【])(2160p|4K|1080p|720p|480p|REMUX)(?:$|[\s._\-\)\]】])/i
  const techNoise = /(?:^|[\s._\-\(\[【])(?:S\d{1,4}E\d{1,4}(?:[-_]?[Ee]\d{1,4})?|\d{1,2}x\d{2,4}|第\s*\d{1,4}\s*[集话話]|WEB[- .]?DL|WEB[- .]?Rip|Blu[- .]?Ray|BD[- .]?Rip|BDRemux|HDTV|DVD[- .]?Rip|CAMRip|HDTS|HDR10\+?|HDR10Plus|HDR10P|HDR|DoVi|DV|Dolby(?:[\s._-]*(?:Vision|Atmos))?|Atmos|TrueHD|DTS(?:[\s._-]*HD)?(?:[\s._-]*(?:MA|HR))?|LPCM|AAC(?:\d\.\d)?|DDP(?:\d(?:\.\d)?)?|DD\+|DD\d\.\d|EAC3|AC3|FLAC|Opus|H\.?26[45]|x26[45]|HEVC|AVC|AV1|10bit|8bit|2160p|1080[pi]|720p|576p|480p|4K|UHD|SDR|REMUX|国语|粤语|中字|双语|简繁|内封|内嵌|特效字幕)(?:$|[\s._\-\)\]】])/i
  const editionNoise = /(?:[\s._\-\(\[【])(?:PROPER|REPACK|INTERNAL|EXTENDED|UNRATED|UNCUT|THEATRICAL|DIRECTOR'?S?[\s._-]*CUT|REMASTERED|IMAX|HYBRID|MULTI|DUAL|COMPLETE|NF|AMZN|DSNP|ATVP|HMAX|HULU|PMTP|WEBMux)(?:$|[\s._\-\)\]】])/i
  const isDelim = (ch: string) => ch.charCodeAt(0) >= 0x80 || ' \t._-()[]/'.includes(ch)
  const trimLeftBracket = (str: string, pos: number) => {
    let cut = pos
    while (cut > 0) {
      const ch = str[cut - 1]
      if (' \t._-([【'.includes(ch)) cut--
      else break
    }
    return cut
  }

  let s = rawStem.trim()
  while (noisePrefix.test(s)) s = s.replace(noisePrefix, '')
  const qm = s.match(qualityRe)
  const quality = qm ? (qm[1].toLowerCase() === '4k' ? '2160p' : qm[1].toLowerCase()) : ''
  // Mask YYYY-MM-DD dates so "-05-" inside a date never false-matches as an episode number.
  const sForEp = s.replace(dateYMDRe, m => ' '.repeat(m.length))
  const em = epRe.exec(sForEp)
  let seasonNum = 0
  let episodeNum = 0
  let episodeEnd = 0
  let hasExplicitSeason = false
  let preNoiseEnd = s.length
  if (em) {
    preNoiseEnd = Math.min(preNoiseEnd, em.index)
    if (em[1] && em[2]) {
      seasonNum = Number(em[1])
      episodeNum = Number(em[2])
      hasExplicitSeason = true
      const endStr = em[3] || em[4]
      if (endStr) {
        const endNum = Number(endStr)
        if (endNum > episodeNum && endNum - episodeNum <= 6) episodeEnd = endNum
      }
    } else if (em[5] && em[6]) {
      seasonNum = Number(em[5])
      episodeNum = Number(em[6])
      hasExplicitSeason = true
      if (em[7]) {
        const endNum = Number(em[7])
        if (endNum > episodeNum && endNum - episodeNum <= 6) episodeEnd = endNum
      }
    } else if (em[8]) {
      seasonNum = 1
      episodeNum = Number(em[8])
    } else if (em[9]) {
      seasonNum = 1
      episodeNum = Number(em[9])
    } else if (em[10]) {
      seasonNum = 1
      episodeNum = Number(em[10])
    } else if (em[11]) {
      seasonNum = 1
      episodeNum = Number(em[11])
    }
  } else {
    const spm = spEpRe.exec(sForEp)
    if (spm) {
      preNoiseEnd = Math.min(preNoiseEnd, spm.index)
      seasonNum = 0
      episodeNum = Number(spm[1])
      hasExplicitSeason = true
    } else {
      const cnm = cnEpRe.exec(sForEp)
      if (cnm) {
        const parsed = parseCnNum(cnm[1])
        if (parsed > 0 && parsed <= 999) {
          preNoiseEnd = Math.min(preNoiseEnd, cnm.index)
          seasonNum = 1
          episodeNum = parsed
        }
      }
    }
  }
  if (!hasExplicitSeason && episodeNum > 0) {
    const sm = seasonTagRe.exec(sForEp)
    if (sm) {
      const sVal = Number(sm[1] || sm[2] || sm[3])
      if (sVal >= 0 && sVal <= 99) {
        seasonNum = sVal
        hasExplicitSeason = true
      }
    }
  }
  const tm = techNoise.exec(s)
  if (tm && tm.index < preNoiseEnd) preNoiseEnd = tm.index

  let year = ''
  let fallbackYear = ''
  let yearCutPos = -1
  const yearRe = /(?:19|20)\d{2}/g
  let ym: RegExpExecArray | null
  while ((ym = yearRe.exec(s)) !== null) {
    const start = ym.index
    const end = start + 4
    if (start > 0 && !isDelim(s[start - 1])) continue
    if (end < s.length && !isDelim(s[end])) continue
    const yVal = Number(ym[0])
    if (yVal < 1900 || yVal > 2030) continue
    if (start > 0) {
      if (!fallbackYear) fallbackYear = ym[0]
      if (end <= preNoiseEnd) {
        year = ym[0]
        yearCutPos = trimLeftBracket(s, start)
      }
    }
  }
  if (!year) year = fallbackYear

  let cutPos = preNoiseEnd
  if (yearCutPos >= 0 && yearCutPos < cutPos) cutPos = yearCutPos
  if (cutPos > 0) {
    const edm = editionNoise.exec(s.slice(0, cutPos))
    if (edm) {
      const prefix = s.slice(0, edm.index).replace(/^[\s._\-([{【]+|[\s._\-([{【]+$/g, '')
      if (prefix) cutPos = edm.index
    }
  }

  let title = s.slice(0, cutPos).replace(/[._]+/g, ' ').replace(/\s+/g, ' ').replace(/^[\s.\-_·:：([{【]+|[\s.\-_·:：([{【]+$/g, '')
  const hasHan = (str: string) => /[\u4e00-\u9fa5]/.test(str)
  const stripEn = cfg.stripEnglishAlias !== false
  if (stripEn && hasHan(title)) {
    const chars = Array.from(title)
    let lastHan = -1
    for (let i = chars.length - 1; i >= 0; i--) {
      if (/[\u4e00-\u9fa5]/.test(chars[i])) {
        lastHan = i
        break
      }
    }
    if (lastHan >= 0 && lastHan + 1 < chars.length) {
      const after = chars.slice(lastHan + 1).join('')
      const spIdx = after.search(/[ \t]/)
      if (spIdx >= 0) {
        const prefix = (chars.slice(0, lastHan + 1).join('') + after.slice(0, spIdx)).trim().replace(/^[\s.\-_·:：—]+|[\s.\-_·:：—]+$/g, '')
        const tail = after.slice(spIdx).trim()
        if (prefix && tail && pureLatinAliasRe.test(tail) && !protectedLatinTailRe.test(tail)) {
          title = prefix
        }
      }
    }
  }
  title = title.replace(/^[\s.\-_·:：]+|[\s.\-_·:：&]+$/g, '')
  const maxLenRaw = String(cfg.maxTitleLen ?? '').trim()
  const maxLen = maxLenRaw === '' ? 24 : Math.max(0, Number(maxLenRaw) || 0)
  if (maxLen > 0) {
    const chars = Array.from(title)
    if (chars.length > maxLen) {
      if (!hasHan(title)) {
        if (chars[maxLen] === ' ') {
          title = chars.slice(0, maxLen).join('')
        } else {
          const head = chars.slice(0, maxLen)
          const lastSp = head.lastIndexOf(' ')
          if (lastSp >= Math.floor(maxLen / 3) && lastSp > 0) {
            title = head.slice(0, lastSp).join('')
          } else {
            title = head.join('')
          }
        }
      } else {
        title = chars.slice(0, maxLen).join('')
      }
      title = title.replace(/[\s.\-_·:：&]+$/g, '').trim()
    }
  }

  const resolvedSeason = !hasExplicitSeason && seasonNum <= 0 ? 1 : Math.max(0, seasonNum)
  const season = episodeNum > 0 ? String(resolvedSeason).padStart(2, '0') : ''
  const episode = episodeNum > 0 ? String(episodeNum).padStart(2, '0') : ''
  const se = episode ? (episodeEnd > episodeNum ? `S${season}E${episode}-E${String(episodeEnd).padStart(2, '0')}` : `S${season}E${episode}`) : ''
  if (!title && !se) title = rawStem
  const short = !title ? se : se ? (/[\p{Script=Latin}0-9]$/u.test(title) ? `${title} ${se}` : `${title}${se}`) : title
  const cloud = String(cfg.cloudLabel || '').trim() || fallbackCloud
  const vars: Record<string, string> = { stem: rawStem, name: sampleFile, ext, title, short, se, season, episode, year, quality, cloud, storage: cloud, driver: 'pan123' }
  const tpl = String(cfg.pattern ?? '').trim() || '{stem}.strm'
  let out = tpl.replace(/\{([^}]*)\}/g, (_m, inner: string) => {
    const parts = inner.split(',')
    let prefix = '', body = '', suffix = ''
    if (parts.length === 1) body = parts[0].trim()
    else if (parts.length === 2) { prefix = parts[0]; body = parts[1].trim() }
    else { prefix = parts[0]; body = parts[1].trim(); suffix = parts.slice(2).join(',') }
    let pad = 0
    const ci = body.indexOf(':')
    if (ci >= 0) {
      const p = Number(body.slice(ci + 1).trim())
      if (Number.isFinite(p) && p > 0) pad = Math.floor(p)
      body = body.slice(0, ci).trim()
    }
    let val = (vars[body] || '').trim()
    if (!val) return ''
    if (pad > 0 && val.length < pad && /^\d+$/.test(val)) val = val.padStart(pad, '0')
    return `${prefix}${val}${suffix}`
  }).replace(/[\\/]/g, '_').trim()
  if (!out || out === '.' || out === '..') out = `${rawStem}.strm`
  if (!out.toLowerCase().endsWith('.strm')) out += '.strm'
  return out
}

export const STRM_MODE_INFO: Record<'fileid' | 'path' | 'direct' | 'custom', { label: string; short: string; desc: string; example: string }> = {
  fileid: {
    label: '文件编号模式（推荐）',
    short: '文件编号',
    desc: '写入网盘内部唯一文件 ID，播放时只需 1 次请求、起播最快，且改名或移动目录不易失效。',
    example: 'http://cirro.home.lan:8086/play/id/123云盘/89421740?exp=...&sig=...',
  },
  path: {
    label: '路径兼容模式',
    short: '路径兼容',
    desc: '写入文件在网盘中的完整路径，打开文件一眼看懂片名，各类存储通用，部分网盘多一次查询。',
    example: 'http://cirro.home.lan:8086/play/path/123云盘/电影/沙丘2.mkv?exp=...&sig=...',
  },
  direct: {
    label: '原始直链模式',
    short: '原始直链',
    desc: '直接写入 OpenList / WebDAV 的原始地址，不经过本程序转发，适合地址长期固定不变的源。',
    example: 'http://openlist:5244/d/电影/沙丘2.mkv',
  },
  custom: {
    label: '自定义地址前缀',
    short: '自定义前缀',
    desc: '由你自己填写反代域名或本地挂载路径前缀，程序把相对路径直接拼在后面。',
    example: 'https://media.yourdomain.com/电影/沙丘2.mkv',
  },
}

export type TaskStatus = 'running' | 'idle' | 'queued' | 'offline' | 'error' | 'paused'
export type ScheduleMode = 'interval' | 'cron' | 'watch' | 'webhook'

export const TASK_STEP_ORDER: TaskStep[] = ['backup', 'strm', 'metadata', 'refresh']

export const TASK_STEPS: Record<TaskStep, { label: string; short: string; desc: string }> = {
  backup: { label: '文件备份同步', short: '备份', desc: '将源文件同步到目标存储' },
  strm: { label: 'STRM 生成', short: 'STRM', desc: '生成免下载直链播放文件' },
  metadata: { label: '影视识别与刮削', short: '刮削', desc: '识别影片并写入 NFO 与封面' },
  refresh: { label: '媒体服务器刷新', short: '刷新', desc: '通知媒体服务器增量扫描' },
}

export function sortSteps(steps: TaskStep[]): TaskStep[] {
  return TASK_STEP_ORDER.filter(s => steps.includes(s))
}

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
  status: 'ready' | 'blocked'
  reason: string
}

export interface AuditEntry {
  id: string
  actor: string
  kind: 'human' | 'ai' | 'system'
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

export const STORAGE_DRIVERS = [
  { id: 'local', name: '本地存储', sub: '支持实时监听与防掉盘保护', auth: 'form' as const },
  { id: 'openlist', name: 'OpenList', sub: '账密自动登录与令牌，转接各类网盘', auth: 'form' as const },
  { id: 'webdav', name: 'WebDAV', sub: '支持代理解析 / 直链模式', auth: 'form' as const },
  { id: 'pan123', name: '123 云盘', sub: '账号密码 / 扫码登录，支持离线与秒传', auth: 'oauth' as const },
  { id: 'guangya', name: '光鸭云盘', sub: '扫码 / 验证码登录，支持分享、离线与秒传', auth: 'oauth' as const },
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
    modules: [
      { id: 'm1_1', type: 'file_sync', enabled: true, order: 0, config: { writeMode: 'copy', ifMissing: true, ifSizeDiff: true, ifNewer: true, forceOverwrite: false, slowMode: false, threads: 3 } },
      { id: 'm1_2', type: 'strm_gen', enabled: true, order: 1, config: { format: 'fileid', structure: 'tree', updateMode: 'sync', dirTimeCheck: true, urlEncode: true, bdmvMerge: true, overwrite: false, keepLocalAsset: true } },
      { id: 'm1_3', type: 'sidecar_sync', enabled: true, order: 2, config: { sub: true, img: true, nfo: true, other: false, overwrite: false } },
      { id: 'm1_4', type: 'metadata_scrape', enabled: true, order: 3, config: { source: 'tmdb', lang: 'zh-CN', writeNfo: true, downloadPoster: true, keepExisting: true } },
      { id: 'm1_5', type: 'media_refresh', enabled: true, order: 4, config: { mode: 'targeted', servers: ['飞牛影视', 'Emby'] } },
      { id: 'm1_6', type: 'source_cleanup', enabled: true, order: 5, config: { cleanDays: 7, cleanBase: 'synced', removeEmptyParent: true, maxParentDepth: 2, forceRemoveNonEmpty: false } },
    ],
    activeStep: 'strm',
    enabled: true,
    status: 'running',
    scheduleMode: 'interval',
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
    strm: { overrideServer: '', format: 'fileid', customBase: '', structure: 'tree', updateMode: 'sync', dirTimeCheck: true, urlEncode: true, bdmvMerge: true, overwrite: false, sub: true, img: true, nfo: true, other: false, keepLocal: true, keepLocalAsset: true, syncDeleteCloud: true, syncDeleteLocal: false },
    metadata: { source: 'tmdb', lang: 'zh-CN', writeNfo: true, downloadPoster: true, keepExisting: true },
    refresh: { servers: ['飞牛影视', 'Emby'], mode: 'targeted' },
    filter: { minSize: '50', minUnit: 'MB', maxSize: '', maxUnit: 'GB', extMode: 'include', exts: ['mkv', 'mp4', 'iso'], ignoreRegex: 'Sample|Extras', skipKeywords: ['预告片', '花絮'], scanConc: 4, subConc: 2, delayMs: 250, jitter: true },
    safety: { blockOnError: true, blockFlatConflict: true, maxDeletePct: 30, minFileCount: 100, graceRuns: 3 },
  },
  {
    id: 't2',
    name: '新番每日同步',
    steps: ['strm', 'metadata', 'refresh'],
    modules: [
      { id: 'm2_1', type: 'strm_gen', enabled: true, order: 0, config: { format: 'path', structure: 'tree', updateMode: 'sync', dirTimeCheck: true, urlEncode: true, bdmvMerge: true, overwrite: false, keepLocalAsset: true } },
      { id: 'm2_2', type: 'sidecar_sync', enabled: true, order: 1, config: { sub: true, img: true, nfo: true, other: false, overwrite: false } },
      { id: 'm2_3', type: 'metadata_scrape', enabled: true, order: 2, config: { source: 'bangumi', lang: 'zh-CN', writeNfo: true, downloadPoster: true, keepExisting: true } },
      { id: 'm2_4', type: 'media_refresh', enabled: true, order: 3, config: { mode: 'targeted', servers: ['Emby'] } },
    ],
    enabled: true,
    status: 'idle',
    scheduleMode: 'interval',
    scheduleText: '每 30 分钟',
    cronExpr: '*/30 * * * *',
    srcStorage: 'st_guangya',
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
    strm: { overrideServer: '', format: 'path', customBase: '', structure: 'tree', updateMode: 'sync', dirTimeCheck: true, urlEncode: true, bdmvMerge: true, overwrite: false, sub: true, img: true, nfo: true, other: false, keepLocal: true, keepLocalAsset: true, syncDeleteCloud: true, syncDeleteLocal: false },
    metadata: { source: 'bangumi', lang: 'zh-CN', writeNfo: true, downloadPoster: true, keepExisting: true },
    refresh: { servers: ['Emby'], mode: 'targeted' },
    filter: { minSize: '10', minUnit: 'MB', maxSize: '', maxUnit: 'GB', extMode: 'all', exts: [], ignoreRegex: '', skipKeywords: ['PV'], scanConc: 3, subConc: 2, delayMs: 400, jitter: true },
    safety: { blockOnError: true, blockFlatConflict: true, maxDeletePct: 25, minFileCount: 80, graceRuns: 3 },
  },
  {
    id: 't3',
    name: '纪录片归档到光鸭',
    steps: ['backup'],
    modules: [
      { id: 'm3_1', type: 'file_sync', enabled: true, order: 0, config: { writeMode: 'hardlink', ifMissing: true, ifSizeDiff: true, ifNewer: false, forceOverwrite: false, slowMode: true, threads: 1 } },
    ],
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
    strm: { overrideServer: '', format: 'fileid', customBase: '', structure: 'tree', updateMode: 'incremental', dirTimeCheck: true, urlEncode: true, bdmvMerge: true, overwrite: false, compareContent: false, preserveMtime: false, sub: true, img: true, nfo: true, other: false, keepLocal: true, keepLocalAsset: true, syncDeleteCloud: false, syncDeleteLocal: false },
    metadata: { source: 'tmdb', lang: 'zh-CN', writeNfo: false, downloadPoster: false, keepExisting: true },
    refresh: { servers: [], mode: 'targeted' },
    filter: { minSize: '', minUnit: 'MB', maxSize: '', maxUnit: 'GB', extMode: 'exclude', exts: ['part', 'tmp'], ignoreRegex: '', skipKeywords: [], scanConc: 2, subConc: 1, delayMs: 600, jitter: true },
    safety: { blockOnError: true, blockFlatConflict: true, maxDeletePct: 30, minFileCount: 100, graceRuns: 3 },
  },
  {
    id: 't4',
    name: '经典合集同步（OpenList）',
    steps: ['strm', 'refresh'],
    modules: [
      { id: 'm4_1', type: 'strm_gen', enabled: true, order: 0, config: { format: 'fileid', structure: 'tree', updateMode: 'sync', dirTimeCheck: true, urlEncode: true, bdmvMerge: true, overwrite: false, keepLocalAsset: true } },
      { id: 'm4_2', type: 'media_refresh', enabled: true, order: 1, config: { mode: 'targeted', servers: ['飞牛影视'] } },
    ],
    enabled: true,
    status: 'offline',
    scheduleMode: 'cron',
    scheduleText: '每天 03:17',
    cronExpr: '17 3 * * *',
    srcStorage: 'st_openlist',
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
    currentFile: '存储离线，已自动暂停，防止误写入空目录',
    lastRun: '昨天 03:17',
    nextRun: '等待存储恢复',
    mountCheck: true,
    mountFile: '.mount_ok',
    backup: { writeMode: 'copy', ifMissing: true, ifSizeDiff: true, ifNewer: true, forceOverwrite: false, slowMode: false, threads: 2, cleanEnabled: false, cleanDays: 0, cleanBase: 'synced', removeEmptyParent: false, maxParentDepth: 1, forceRemoveNonEmpty: false },
    strm: { overrideServer: '', format: 'fileid', customBase: '', structure: 'tree', updateMode: 'sync', dirTimeCheck: true, urlEncode: true, bdmvMerge: true, overwrite: false, sub: true, img: true, nfo: true, other: false, keepLocal: true, keepLocalAsset: true, syncDeleteCloud: true, syncDeleteLocal: false },
    metadata: { source: 'tmdb', lang: 'zh-CN', writeNfo: true, downloadPoster: true, keepExisting: true },
    refresh: { servers: ['飞牛影视'], mode: 'targeted' },
    filter: { minSize: '', minUnit: 'MB', maxSize: '', maxUnit: 'GB', extMode: 'all', exts: [], ignoreRegex: '', skipKeywords: [], scanConc: 2, subConc: 2, delayMs: 800, jitter: true },
    safety: { blockOnError: true, blockFlatConflict: true, maxDeletePct: 20, minFileCount: 50, graceRuns: 3 },
  },
  {
    id: 't5',
    name: '家庭录像异地冷备',
    steps: ['backup'],
    modules: [
      { id: 'm5_1', type: 'file_sync', enabled: true, order: 0, config: { writeMode: 'copy', ifMissing: true, ifSizeDiff: true, ifNewer: true, forceOverwrite: false, slowMode: true, threads: 1 } },
    ],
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
    strm: { overrideServer: '', format: 'path', customBase: '', structure: 'tree', updateMode: 'incremental', dirTimeCheck: true, urlEncode: true, bdmvMerge: true, overwrite: false, sub: false, img: false, nfo: false, other: false, keepLocal: true, keepLocalAsset: true, syncDeleteCloud: false, syncDeleteLocal: false },
    metadata: { source: 'tmdb', lang: 'zh-CN', writeNfo: false, downloadPoster: false, keepExisting: true },
    refresh: { servers: [], mode: 'targeted' },
    filter: { minSize: '', minUnit: 'MB', maxSize: '', maxUnit: 'GB', extMode: 'all', exts: [], ignoreRegex: '', skipKeywords: [], scanConc: 2, subConc: 1, delayMs: 300, jitter: false },
    safety: { blockOnError: true, blockFlatConflict: true, maxDeletePct: 30, minFileCount: 100, graceRuns: 3 },
  },
  {
    id: 't6',
    name: '综艺外部回调更新',
    steps: ['strm', 'metadata', 'refresh'],
    modules: [
      { id: 'm6_1', type: 'strm_gen', enabled: true, order: 0, config: { format: 'direct', structure: 'flat', updateMode: 'incremental', dirTimeCheck: true, urlEncode: true, bdmvMerge: true, overwrite: false, keepLocalAsset: true } },
      { id: 'm6_2', type: 'metadata_scrape', enabled: true, order: 1, config: { source: 'tmdb', lang: 'zh-CN', writeNfo: true, downloadPoster: true, keepExisting: true } },
      { id: 'm6_3', type: 'media_refresh', enabled: true, order: 2, config: { mode: 'targeted', servers: ['Jellyfin'] } },
    ],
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
    strm: { overrideServer: '', format: 'direct', customBase: '', structure: 'flat', updateMode: 'incremental', dirTimeCheck: true, urlEncode: true, bdmvMerge: true, overwrite: false, sub: true, img: true, nfo: false, other: false, keepLocal: true, keepLocalAsset: true, syncDeleteCloud: false, syncDeleteLocal: false },
    metadata: { source: 'tmdb', lang: 'zh-CN', writeNfo: true, downloadPoster: true, keepExisting: true },
    refresh: { servers: ['Jellyfin'], mode: 'targeted' },
    filter: { minSize: '', minUnit: 'MB', maxSize: '', maxUnit: 'GB', extMode: 'all', exts: [], ignoreRegex: '', skipKeywords: [], scanConc: 3, subConc: 2, delayMs: 200, jitter: true },
    safety: { blockOnError: true, blockFlatConflict: true, maxDeletePct: 30, minFileCount: 100, graceRuns: 3 },
  },
]

const initialStorages: StorageConn[] = [
  { id: 'st_local', name: '本地存储', type: 'local', typeLabel: '本地存储', status: 'online', latency: '1 ms', usedPct: 46, usedLabel: '6.4 TB / 14 TB', mountGuard: true, rootPath: '/vol1', host: '本地目录' },
  { id: 'st_openlist', name: 'OpenList', type: 'openlist', typeLabel: 'OpenList', status: 'online', latency: '12 ms', usedPct: 31, usedLabel: '已连接', mountGuard: false, rootPath: '/', host: 'http://192.168.31.160:5244' },
  { id: 'st_123', name: '123 云盘', type: 'pan123', typeLabel: '123 云盘', status: 'online', latency: '68 ms', usedPct: 31, usedLabel: '6.2 TB / 20 TB', mountGuard: false, rootPath: '/', host: 'https://yun.123pan.com' },
  { id: 'st_guangya', name: '光鸭云盘', type: 'guangya', typeLabel: '光鸭云盘', status: 'online', latency: '92 ms', usedPct: 18, usedLabel: '1.8 TB / 10 TB', mountGuard: false, rootPath: '/', host: 'https://api.guangyapan.com' },
  { id: 'st_webdav', name: '家宽 WebDAV', type: 'webdav', typeLabel: 'WebDAV', status: 'online', latency: '39 ms', usedPct: 54, usedLabel: '2.2 TB / 4 TB', mountGuard: false, rootPath: '/Backup', host: 'https://dav.home.lan' },
]

const initialFilesTree: Record<string, FileEntry[]> = {
  'st_123:/': [
    { id: 'f_dir_123_1', name: '追番', isDir: true, size: '18 项', mtime: '今天 02:14', kind: 'folder' },
    { id: 'f_dir_123_2', name: '电影收藏', isDir: true, size: '42 项', mtime: '昨天 19:08', kind: 'folder' },
  ],
  'st_123:/追番': [
    { id: 'f_dir_123_3', name: '2026冬季', isDir: true, size: '6 项', mtime: '今天 02:14', kind: 'folder' },
    { id: 'f_dir_123_4', name: '经典完结', isDir: true, size: '12 项', mtime: '04-12', kind: 'folder' },
  ],
  'st_123:/追番/2026冬季': [
    { id: 'f1', name: '[Nekomoe] Frieren - 01 [1080p].mkv', isDir: false, size: '1.42 GB', mtime: '昨天 21:30', kind: 'video', ep: 1, title: '葬送的芙莉莲', year: '2023', epTitle: '冒险的终点', quality: '1080p' },
    { id: 'f2', name: '[Nekomoe] Frieren - 02 [1080p].mkv', isDir: false, size: '1.38 GB', mtime: '昨天 21:32', kind: 'video', ep: 2, title: '葬送的芙莉莲', year: '2023', epTitle: '没必要是魔法', quality: '1080p' },
    { id: 'f3', name: '[Nekomoe] Frieren - 03 [1080p].mkv', isDir: false, size: '1.51 GB', mtime: '今天 01:08', kind: 'video', ep: 3, title: '葬送的芙莉莲', year: '2023', epTitle: '杀人魔法', quality: '1080p' },
    { id: 'f4', name: '[Nekomoe] Frieren - 03_v2 [1080p].mkv', isDir: false, size: '1.53 GB', mtime: '今天 01:12', kind: 'video', ep: 3, title: '葬送的芙莉莲', year: '2023', epTitle: '杀人魔法', quality: '1080p' },
    { id: 'f5', name: 'Frieren.S01E01.zh-Hans.ass', isDir: false, size: '128 KB', mtime: '今天 02:10', kind: 'sub' },
    { id: 'f6', name: '花絮与访谈', isDir: true, size: '3 项', mtime: '昨天 18:20', kind: 'folder' },
  ],
  'st_guangya:/': [
    { id: 'f_dir1', name: '电视剧', isDir: true, size: '12 项', mtime: '昨天 19:08', kind: 'folder' },
  ],
}

export const DEFAULT_GLOBAL_PROXY_URL = 'http://192.168.31.233:7890'

const initialExtensions: ExtensionItem[] = [
  { id: 'ext_audit', name: '健康巡检', desc: '一键排查本地媒体库缺集、1080p/4K 重片、失效 STRM 链接与未识别文件', enabled: true, fields: [{ k: 'auditDir', label: '默认巡检子目录（留空扫根目录）', val: '' }] },
  { id: 'ext_scrape', name: '媒体刮削', desc: '统一配置 TMDB / Bangumi 识别密钥、语言、代理与默认刮削规则', enabled: true, fields: [{ k: 'source', label: '默认识别源（tmdb / bangumi）', val: 'tmdb' }, { k: 'lang', label: '默认匹配语言', val: 'zh-CN' }, { k: 'tmdbApiKey', label: 'TMDB API 密钥', val: '' }, { k: 'bangumiToken', label: 'Bangumi 访问令牌（可选）', val: '' }, { k: 'proxyUrl', label: '全局网络代理地址（与设置 → 常规同步）', val: DEFAULT_GLOBAL_PROXY_URL }, { k: 'writeNfo', label: '默认写入标准 NFO 文件', type: 'bool', val: true }, { k: 'downloadPoster', label: '默认下载海报封面', type: 'bool', val: true }, { k: 'keepExisting', label: '保留已有刮削不覆盖', type: 'bool', val: true }] },
  { id: 'ext_complete', name: '刮削补全', desc: '仅补齐缺失的 NFO、海报或背景图，绝不覆盖已有刮削文件', enabled: true, fields: [{ k: 'source', label: '默认补全源（tmdb / bangumi）', val: 'tmdb' }, { k: 'lang', label: '默认匹配语言', val: 'zh-CN' }, { k: 'fillNfo', label: '仅补缺 NFO 文件', type: 'bool', val: true }, { k: 'fillPoster', label: '仅补缺海报（poster.jpg）', type: 'bool', val: true }, { k: 'fillFanart', label: '仅补缺背景图（fanart.jpg）', type: 'bool', val: false }] },
  { id: 'ext_zh', name: '元数据汉化', desc: '将已有英文 NFO 的标题与剧情简介替换为中文，保留原有评分与结构', enabled: true, fields: [{ k: 'lang', label: '目标中文区域（zh-CN / zh-TW）', val: 'zh-CN' }, { k: 'translateTitle', label: '汉化影片标题（title）', type: 'bool', val: true }, { k: 'translatePlot', label: '汉化剧情简介（plot）', type: 'bool', val: true }, { k: 'onlyNonChinese', label: '仅处理非中文条目', type: 'bool', val: true }] },
  { id: 'ext_rewrite', name: 'STRM 内容替换', desc: '生成 STRM 时在签名前替换 URL 或路径内容，支持普通/正则替换', enabled: false, fields: [{ k: 'from', label: '查找内容', val: '' }, { k: 'to', label: '替换为', val: '' }, { k: 'regex', label: '启用正则表达式', type: 'bool', val: false }] },
  { id: 'ext_clean', name: '非法文件名修正', desc: '去除非法字符，支持 230 字节超长截断并保留海报与字幕后缀', enabled: false, fields: [{ k: 'replace', label: '非法字符替换为', val: '_' }, { k: 'trim', label: '自动去除首尾空格', type: 'bool', val: true }, { k: 'compatTruncate', label: '超长文件名自动截断（230 字节内）', type: 'bool', val: true }] },
  { id: 'ext_fnos', name: '飞牛影视刷新', desc: '任务完成后通知飞牛影视增量扫描指定媒体库目录', enabled: true, fields: [{ k: 'debounce', label: '重复通知合并等待（秒）', val: '8' }, { k: 'host', label: '飞牛影视地址（可选）', val: '' }, { k: 'token', label: '访问令牌（可选）', val: '' }] },
  { id: 'ext_iso', name: 'Infuse ISO 兼容', desc: '将蓝光原盘镜像输出为 .iso.strm，避免签名参数干扰 Infuse 识别', enabled: true, fields: [{ k: 'suffix', label: 'ISO 输出后缀', val: '.iso.strm' }, { k: 'stripSignQuery', label: '避开签名参数干扰', type: 'bool', val: true }] },
  { id: 'ext_skip', name: '文件名关键词过滤', desc: '支持排除或仅保留双模式与正则匹配，作用于目录、视频和伴随文件', enabled: true, fields: [{ k: 'mode', label: '匹配模式（exclude 为排除 / include 为仅保留）', val: 'exclude' }, { k: 'words', label: '关键词列表', val: '预告片, 花絮, Sample, 广告, QQ群' }, { k: 'useRegex', label: '启用正则', type: 'bool', val: false }] },
  { id: 'ext_name', name: 'STRM 重命名', desc: '缩短冗长影视文件名并在末尾追加网盘名称（如 龙门镖局S01E01(123pan).strm），支持自定义模板', enabled: false, fields: [{ k: 'pattern', label: '文件名模板（例如 {short}{(,cloud,)}.strm 或 {short}{-,cloud}.strm）', val: '{stem}.strm' }, { k: 'cloudLabel', label: '自定义网盘标签（留空自动识别来源存储，如 123pan / 光鸭）', val: '' }, { k: 'maxTitleLen', label: '片名最大字数（0 不截断）', val: '24' }, { k: 'stripEnglishAlias', label: '缩短中文片名时去除附带英文译名', type: 'bool', val: true }] },
  { id: 'ext_delay', name: '任务请求延时', desc: '在列举目录与复制文件后加入随机延时（失败同样延时），降低网盘风控', enabled: true, fields: [{ k: 'minMs', label: '最小延时（毫秒）', val: '180' }, { k: 'maxMs', label: '最大延时（毫秒）', val: '420' }] },
  { id: 'ext_scan', name: '高级扫描过滤设置', desc: '覆盖全局视频后缀、伴随文件后缀与大小上下限（.cas 秒传文件不受限制）', enabled: false, fields: [{ k: 'mediaExts', label: '视频文件后缀', val: '' }, { k: 'copyExts', label: '伴随文件后缀', val: '' }, { k: 'minSizeMB', label: '最小体积（MB）', val: '0' }, { k: 'maxSizeMB', label: '最大体积（MB）', val: '0' }, { k: 'ignoreRegex', label: '排除路径正则', val: '(^|/)@eaDir($|/)' }] },
  { id: 'ext_thumb', name: '提取视频封面', desc: '优先下载网盘缩略图，无图时调用 ffmpeg 截取视频画面作封面', enabled: false, fields: [{ k: 'preferCloudThumb', label: '优先使用网盘缩略图', type: 'bool', val: true }, { k: 'ffmpegFallback', label: '无缩略图时调用 ffmpeg 抽帧', type: 'bool', val: true }, { k: 'sec', label: '截取时间点（秒）', val: '12' }, { k: 'width', label: '输出宽度', val: '640' }, { k: 'template', label: '封面文件名模板', val: '{name}.jpg' }] },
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
  storageCapabilities: Record<string, StorageCapabilities>
  setStorageCapabilities: React.Dispatch<React.SetStateAction<Record<string, StorageCapabilities>>>
  subscriptions: SubscriptionItem[]
  setSubscriptions: React.Dispatch<React.SetStateAction<SubscriptionItem[]>>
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
  setAuditLog: React.Dispatch<React.SetStateAction<AuditEntry[]>>
  addAudit: (action: string, scope: string, reversible?: boolean, undoFn?: () => void) => void
  undoAudit: (id: string) => void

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
  pluginsTab: string
  setPluginsTab: (t: string) => void
  openPluginId: string | null
  setOpenPluginId: (id: string | null) => void
  logTab: string
  setLogTab: (t: string) => void
}

const AppContext = createContext<AppContextValue | null>(null)

export function AppProvider({ children }: { children: React.ReactNode }) {
  const [palette, setPaletteState] = useState<PaletteId>(() => {
    try {
      const saved = localStorage.getItem('cirro_palette') as PaletteId | null
      if (saved && ['sky', 'morandi', 'chinese', 'dark'].includes(saved)) return saved
    } catch { /* ignore */ }
    return 'sky'
  })
  const [route, setRoute] = useState<RouteId>(() => {
    try {
      const raw = sessionStorage.getItem('cirro_restore_return')
      if (raw) {
        const parsed = JSON.parse(raw)
        if (parsed?.route && ['tasks', 'subscriptions', 'files', 'plugins', 'logs', 'settings'].includes(parsed.route)) {
          return parsed.route as RouteId
        }
      }
    } catch { /* ignore */ }
    return 'tasks'
  })
  const [compact, setCompactState] = useState(() => {
    try { return localStorage.getItem('cirro_compact') === 'true' } catch { return false }
  })
  const [schedulerRunning, setSchedulerRunning] = useState(true)
  const [emptyDemo, setEmptyDemo] = useState(false)

  const [tasks, setTasks] = useState<TaskItem[]>(initialTasks)
  const [storages, setStorages] = useState<StorageConn[]>(initialStorages)
  const [storageCapabilities, setStorageCapabilities] = useState<Record<string, StorageCapabilities>>({
    st_local: { canWrite: true, canShare: false, canOffline: false, canQuota: false, canRapidUpload: false },
    st_123: { canWrite: true, canShare: false, canOffline: true, canQuota: true, canRapidUpload: true, mode: 'openapi_only' },
    st_guangya: { canWrite: false, canShare: false, canOffline: false, canQuota: false, canRapidUpload: false, mode: 'openapi_readonly' },
  })
  const [subscriptions, setSubscriptions] = useState<SubscriptionItem[]>([
    {
      id: 'sub_demo_1',
      title: '葬送的芙莉莲',
      aliases: ['Frieren'],
      mediaType: 'anime',
      year: 2023,
      seasonNum: 1,
      tmdbId: 209867,
      bgmId: 400602,
      imdbId: '',
      primaryStorageId: 'st_123',
      primaryDstPath: '/追番/葬送的芙莉莲/Season 01',
      secondaryStorageId: '',
      secondaryDstPath: '',
      routingPolicy: 'prefer_primary',
      linkedPipelineId: 't2',
      autoMode: 'auto',
      zhOnly: true,
      minQuality: '1080p',
      minSeeds: 5,
      allowUpgrade: false,
      scheduleOverrideJson: '{}',
      status: 'airing',
      windowState: 'UPCOMING',
      windowRetryCount: 0,
      lastCheckAt: '',
      nextCheckAt: '',
      lastError: '',
      createdAt: '',
      updatedAt: '',
    },
  ])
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
    { t: '14:13:45', lvl: 'warn', task: '123 云盘', msg: '检测到响应略慢（184 ms），已自动启用请求微延时保护' },
    { t: '14:14:02', lvl: 'err', task: '家庭录像异地冷备', msg: '远端写入超时：2026_spring_04.mp4，等待 14 分钟后自动重试' },
    { t: '14:14:11', lvl: 'info', task: 'MCP', msg: '外部客户端「Claude Desktop」查询了任务运行状态与待清理列表' },
  ])
  const [cleanupQueue, setCleanupQueue] = useState<CleanupItem[]>([
    { id: 1, file: 'Interstellar.2014.2160p.REMUX.mkv', task: '4K 电影全流程归档', size: '54.2 GB', due: '已到期（第 8 天）', status: 'ready', reason: '远端文件存在且大小一致，可复核清理' },
    { id: 2, file: 'Blade.Runner.2049.2160p.mkv', task: '4K 电影全流程归档', size: '38.7 GB', due: '明天到期', status: 'ready', reason: '远端已核验，到期后可执行清理' },
    { id: 3, file: '2026_spring_04.mp4', task: '家庭录像异地冷备', size: '1.9 GB', due: '已暂停', status: 'blocked', reason: '远端尚未确认完整同步，安全策略已拦截删除' },
  ])
  const [auditLog, setAuditLog] = useState<AuditEntry[]>([
    { id: 'au1', actor: 'Claude Desktop', kind: 'ai', time: '今天 14:08', action: '创建了任务「新番每日同步」', scope: '任务管理', reversible: true, undone: false },
    { id: 'au2', actor: '我', kind: 'human', time: '今天 11:24', action: '修改了直链防盗链有效期为 6 小时', scope: 'STRM 与反代', reversible: true, undone: false },
    { id: 'au3', actor: '我', kind: 'human', time: '昨天 22:15', action: '批量重命名「经典完结」目录（12 项）', scope: '123 云盘', reversible: true, undone: false },
  ])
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
    authEnabled: false,
    mcpEnabled: true,
    webhookToken: 'wh_9f3c2a7d1e5b8840',
    webhookDebounceSec: 2,
    webhookDelaySec: 0,
    embyStrmPrefix: '/strm',
    cd2Enabled: false,
    cd2Mappings: [],
    mpEnabled: false,
    mpMappings: [],
    embyDeleteSync: false,
    embyDeletePrefix: '/strm/',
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
    let retryTimer: number | null = null
    let retryAttempt = 0
    const RETRY_DELAYS_MS = [2000, 5000, 10000]
    let sseReconnectTimer: number | null = null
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
      if (Array.isArray(data.storages)) setStorages(data.storages)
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
      if (rawWhTok && rawWhTok !== '[REDACTED]' && !String(rawWhTok).toLowerCase().includes('<redacted>')) {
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

    const doRefreshBootstrap = async (): Promise<boolean> => {
      const seq = ++syncSeqRef.current
      try {
        const fresh = await api.bootstrap()
        if (!active || seq !== syncSeqRef.current) return false
        unauthStopped = false
        sseRetryAttempt = 0
        setBackendOnline(true)
        applyBootstrapSnapshot(fresh)
        return true
      } catch (err: any) {
        if (err?.status === 401) {
          unauthStopped = true
        }
        return false
      }
    }

    const scheduleReconnectSync = () => {
      if (resyncTimerRef.current != null) window.clearTimeout(resyncTimerRef.current)
      resyncTimerRef.current = window.setTimeout(() => {
        resyncTimerRef.current = null
        if (!active) return
        void doRefreshBootstrap()
        void api.getMediaWarp().then(res => { if (active && res?.stats) setMediaWarpStats(res.stats) }).catch(() => {})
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
                  window.setTimeout(() => {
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
              setRuns(prev => {
                const idx = prev.findIndex(x => x.id === r.id)
                if (idx >= 0) {
                  const next = prev.slice()
                  next[idx] = { ...next[idx], ...r }
                  return next
                }
                return [r, ...prev].slice(0, 100)
              })
              if (r.taskId && r.status && r.status !== 'running' && r.status !== 'queued') {
                setTasks(prev =>
                  prev.map(t => {
                    if (t.id !== r.taskId) return t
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
        if (retryAttempt < RETRY_DELAYS_MS.length) {
          const delay = RETRY_DELAYS_MS[retryAttempt++]
          retryTimer = window.setTimeout(initialLoad, delay)
        }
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
  const [settingsTab, setSettingsTab] = useState(() => {
    try {
      const raw = sessionStorage.getItem('cirro_restore_return')
      if (raw) {
        const parsed = JSON.parse(raw)
        if (typeof parsed?.settingsTab === 'string' && parsed.settingsTab) {
          return parsed.settingsTab
        }
      }
    } catch { /* ignore */ }
    return 'storage'
  })
  React.useEffect(() => {
    try { sessionStorage.removeItem('cirro_restore_return') } catch { /* ignore */ }
  }, [])
  const [pluginsTab, setPluginsTab] = useState('ext')
  const [openPluginId, setOpenPluginId] = useState<string | null>(null)
  const [logTab, setLogTab] = useState('runs')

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
        storageCapabilities, setStorageCapabilities,
        subscriptions, setSubscriptions,
        storageName, flowText,
        filesTree, setFilesTree,
        extensions, setExtensions,
        webhookToken, setWebhookToken,
        runs, setRuns,
        liveLogs, setLiveLogs,
        cleanupQueue, setCleanupQueue,
        auditLog, setAuditLog, addAudit, undoAudit,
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
        pluginsTab, setPluginsTab,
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

export function synthesizeModulesFromLegacy(steps: TaskStep[], backup: any, strm: any, metadata: any, refresh: any): TaskModule[] {
  const mods: TaskModule[] = []
  const push = (type: TaskModuleType, config: Record<string, any>) => {
    mods.push({ id: `mod_${type}_${mods.length + 1}`, type, enabled: true, order: mods.length, config })
  }
  if (steps.includes('backup')) push('file_sync', { ...backup })
  if (steps.includes('strm')) {
    push('strm_gen', {
      format: strm.format || 'fileid',
      customBase: strm.customBase || '',
      overrideServer: strm.overrideServer || '',
      structure: strm.structure || 'tree',
      updateMode: strm.updateMode || (strm.syncDeleteCloud ? 'sync' : 'incremental'),
      dirTimeCheck: strm.dirTimeCheck !== false,
      urlEncode: strm.urlEncode !== false,
      bdmvMerge: strm.bdmvMerge !== false,
      overwrite: Boolean(strm.overwrite),
      keepLocalAsset: Boolean(strm.keepLocalAsset ?? strm.keepLocal ?? true),
      compareContent: Boolean(strm.compareContent),
      preserveMtime: Boolean(strm.preserveMtime),
    })
    if (strm.sub || strm.img || strm.nfo || strm.other) {
      push('sidecar_sync', { sub: Boolean(strm.sub), img: Boolean(strm.img), nfo: Boolean(strm.nfo), other: Boolean(strm.other), overwrite: Boolean(strm.overwrite) })
    }
  }
  if (steps.includes('metadata')) push('metadata_scrape', { ...metadata })
  if (steps.includes('refresh')) push('media_refresh', { ...refresh })
  if (steps.includes('backup') && backup?.cleanEnabled) {
    push('source_cleanup', {
      cleanDays: backup.cleanDays ?? 7,
      cleanBase: backup.cleanBase || 'synced',
      removeEmptyParent: backup.removeEmptyParent !== false,
      maxParentDepth: backup.maxParentDepth ?? 2,
      forceRemoveNonEmpty: Boolean(backup.forceRemoveNonEmpty),
    })
  }
  return mods
}

export function normalizeWorkflowFromTask(raw: Partial<TaskItem>): WorkflowSpec {
  if (raw.workflow && Array.isArray(raw.workflow.nodes) && raw.workflow.nodes.length > 0) {
    const seenNodeIds = new Set<string>()
    for (const n of raw.workflow.nodes) {
      if (typeof n.id === 'string' && n.id.trim()) seenNodeIds.add(n.id.trim())
    }
    const allocUniqueId = (base: string, pool: Set<string>) => {
      let cand = base
      let suffix = 2
      while (pool.has(cand)) cand = `${base}_${suffix++}`
      pool.add(cand)
      return cand
    }
    const usedNodeIds = new Set<string>()
    return {
      version: 2,
      nodes: raw.workflow.nodes.map((n, i) => {
        const def = MODULE_CATALOG.find(c => c.type === n.type)
        const rawNid = typeof n.id === 'string' ? n.id.trim() : ''
        const nid = rawNid && !usedNodeIds.has(rawNid)
          ? (usedNodeIds.add(rawNid), rawNid)
          : allocUniqueId(`node_${n.type}_${i + 1}`, new Set([...seenNodeIds, ...usedNodeIds]))
        usedNodeIds.add(nid)
        const seenModIds = new Set<string>()
        if (Array.isArray(n.modifiers)) {
          for (const m of n.modifiers) {
            if (typeof m.id === 'string' && m.id.trim()) seenModIds.add(m.id.trim())
          }
        }
        const usedModIds = new Set<string>()
        return {
          id: nid,
          type: n.type,
          enabled: n.enabled !== false,
          input: n.input ? { ...n.input } : undefined,
          output: n.output ? { ...n.output } : undefined,
          config: { ...(def?.defaultConfig || {}), ...(n.config || {}) },
          modifiers: Array.isArray(n.modifiers)
            ? n.modifiers.map((m, j) => {
                const mdef = MODULE_CATALOG.find(c => c.type === m.type)
                const rawMid = typeof m.id === 'string' ? m.id.trim() : ''
                const mid = rawMid && !usedModIds.has(rawMid)
                  ? (usedModIds.add(rawMid), rawMid)
                  : allocUniqueId(`mod_${m.type}_${i + 1}_${j + 1}`, new Set([...seenModIds, ...usedModIds]))
                usedModIds.add(mid)
                return {
                  id: mid,
                  type: m.type,
                  enabled: m.enabled !== false,
                  config: { ...(mdef?.defaultConfig || {}), ...(m.config || {}) },
                }
              })
            : [],
        }
      }),
    }
  }
  const mods = Array.isArray(raw.modules) ? raw.modules : []
  const actions = mods.filter(m => ACTION_NODE_TYPES.includes(m.type))
  const extras = mods.filter(m => !ACTION_NODE_TYPES.includes(m.type))
  const hasBackup = actions.some(a => a.enabled && a.type === 'file_sync')
  const hasStrm = actions.some(a => a.enabled && a.type === 'strm_gen')
  const nodes: WorkflowNode[] = []
  let firstSync = -1
  let firstStrm = -1
  actions.forEach((a, i) => {
    const def = MODULE_CATALOG.find(c => c.type === a.type)
    const node: WorkflowNode = {
      id: a.id || `node_${a.type}_${i + 1}`,
      type: a.type,
      enabled: a.enabled !== false,
      config: { ...(def?.defaultConfig || {}), ...(a.config || {}) },
      modifiers: [],
    }
    if (a.type === 'file_sync') {
      node.input = { mode: 'explicit', storageId: raw.srcStorage || 'local-default', path: raw.srcPath || '/' }
      node.output = hasStrm && raw.midStorage
        ? { mode: 'explicit', storageId: raw.midStorage, path: raw.midPath || '/' }
        : { mode: 'explicit', storageId: raw.dstStorage || 'local-default', path: raw.dstPath || '/' }
      if (firstSync < 0) firstSync = nodes.length
    } else if (a.type === 'strm_gen') {
      node.input = hasBackup && firstSync >= 0
        ? { mode: 'prev' }
        : { mode: 'explicit', storageId: raw.srcStorage || 'local-default', path: raw.srcPath || '/' }
      node.output = { mode: 'explicit', storageId: raw.dstStorage || 'local-default', path: raw.dstPath || '/' }
      if (firstStrm < 0) firstStrm = nodes.length
    } else if (a.type === 'metadata_scrape') {
      node.input = nodes.length > 0 ? { mode: 'prev' } : { mode: 'explicit', storageId: raw.srcStorage || 'local-default', path: raw.srcPath || '/' }
      node.output = { mode: 'explicit', storageId: raw.dstStorage || 'local-default', path: raw.dstPath || '/' }
    } else if (a.type === 'metadata_complete' || a.type === 'metadata_zh') {
      node.input = nodes.length > 0 ? { mode: 'prev' } : { mode: 'explicit', storageId: raw.dstStorage || 'local-default', path: raw.dstPath || '/' }
      node.output = { mode: 'prev' }
    } else if (a.type === 'media_refresh') {
      node.input = { mode: 'prev' }
    }
    nodes.push(node)
  })
  extras.forEach((ex, j) => {
    const mdef = MODULE_CATALOG.find(c => c.type === ex.type)
    const mod: WorkflowModifier = {
      id: ex.id || `mod_${ex.type}_${j + 1}`,
      type: ex.type,
      enabled: ex.enabled !== false,
      config: { ...(mdef?.defaultConfig || {}), ...(ex.config || {}) },
    }
    if (ex.type === 'source_cleanup' && firstSync >= 0) nodes[firstSync].modifiers!.push(mod)
    else if (['sidecar_sync', 'cover_extract', 'strm_rename', 'strm_rewrite', 'iso_compat'].includes(ex.type) && firstStrm >= 0) nodes[firstStrm].modifiers!.push(mod)
    else if (firstStrm >= 0) nodes[firstStrm].modifiers!.push(mod)
    else if (firstSync >= 0) nodes[firstSync].modifiers!.push(mod)
  })
  return { version: 2, nodes }
}

export function projectTaskFromWorkflow(base: TaskItem, wf: WorkflowSpec): TaskItem {
  const flatMods: TaskModule[] = []
  const stepsSet = new Set<TaskStep>()
  let firstIn: WorkflowEndpoint | undefined
  let lastOut: WorkflowEndpoint | undefined
  let midOut: WorkflowEndpoint | undefined
  const hasBackup = wf.nodes.some(n => n.enabled && n.type === 'file_sync')
  const hasStrm = wf.nodes.some(n => n.enabled && n.type === 'strm_gen')
  let nextBackup = { ...base.backup }
  let nextStrm = { ...base.strm }
  let nextMetadata = { ...base.metadata }
  let nextRefresh = { ...base.refresh }
  for (const n of wf.nodes) {
    if (n.enabled) {
      if (!firstIn && n.input?.mode === 'explicit' && n.input.storageId) firstIn = n.input
      if (n.output?.mode === 'explicit' && n.output.storageId) {
        lastOut = n.output
        if (hasBackup && hasStrm && n.type === 'file_sync' && !midOut) midOut = n.output
      }
      if (n.type === 'file_sync') {
        stepsSet.add('backup')
        nextBackup = { ...nextBackup, ...(n.config || {}) }
      } else if (n.type === 'strm_gen') {
        stepsSet.add('strm')
        nextStrm = { ...nextStrm, ...(n.config || {}) }
      } else if (n.type === 'metadata_scrape' || n.type === 'metadata_complete' || n.type === 'metadata_zh') {
        stepsSet.add('metadata')
        if (n.type === 'metadata_scrape') {
          nextMetadata = { ...nextMetadata, ...(n.config || {}) }
        }
      } else if (n.type === 'media_refresh') {
        stepsSet.add('refresh')
        nextRefresh = { ...nextRefresh, mode: n.config.mode || 'targeted', servers: Array.isArray(n.config.servers) ? n.config.servers : [] }
      }
    }
    flatMods.push({ id: n.id, type: n.type, enabled: n.enabled, order: flatMods.length, config: { ...n.config } })
    for (const m of n.modifiers || []) {
      flatMods.push({ id: m.id, type: m.type, enabled: m.enabled, order: flatMods.length, config: { ...m.config } })
    }
  }
  const steps: TaskStep[] = (['backup', 'strm', 'metadata', 'refresh'] as TaskStep[]).filter(s => stepsSet.has(s))
  return {
    ...base,
    workflow: { version: 2, nodes: wf.nodes },
    modules: flatMods,
    steps: steps.length ? steps : ['strm'],
    srcStorage: firstIn?.storageId || base.srcStorage,
    srcPath: firstIn?.path ?? base.srcPath,
    midStorage: midOut?.storageId || '',
    midPath: midOut?.path || '',
    dstStorage: lastOut?.storageId || firstIn?.storageId || base.dstStorage,
    dstPath: lastOut?.path ?? firstIn?.path ?? base.dstPath,
    backup: nextBackup,
    strm: nextStrm,
    metadata: nextMetadata,
    refresh: nextRefresh,
    mediaServer: stepsSet.has('refresh') ? (nextRefresh.servers[0] || '') : '',
  }
}

export function hydrateTasksFromRuns(tasks: TaskItem[], runs: RunRecord[]): TaskItem[] {
  if (!runs.length) return tasks
  const latestByTask = new Map<string, RunRecord>()
  for (const r of runs) {
    if (!r?.taskId || r.status === 'running' || r.status === 'queued') continue
    if (!latestByTask.has(r.taskId)) {
      latestByTask.set(r.taskId, r)
    }
  }
  return tasks.map(t => {
    if (t.status === 'running' || t.status === 'queued') return t
    if (t.done !== 0 || t.total !== 0) return t
    const latest = latestByTask.get(t.id)
    if (!latest) return t
    const ok = latest.ok ?? 0
    const skip = latest.skip ?? 0
    const fail = latest.fail ?? 0
    const sum = ok + skip + fail
    return {
      ...t,
      ok,
      skip,
      fail,
      done: sum,
      total: sum,
      progress: sum > 0 ? 100 : (t.status === 'idle' ? 100 : t.progress),
    }
  })
}

export function mergeRuntimeTaskStats(fresh: TaskItem, prev?: TaskItem): TaskItem {
  if (!prev) return fresh
  if (
    fresh.status === 'running' &&
    prev.status === 'running' &&
    fresh.done === 0 &&
    fresh.total === 0 &&
    fresh.ok === 0 &&
    fresh.skip === 0 &&
    fresh.fail === 0 &&
    (!fresh.lastRun || fresh.lastRun === prev.lastRun)
  ) {
    return {
      ...fresh,
      progress: prev.progress,
      done: prev.done,
      total: prev.total,
      ok: prev.ok,
      skip: prev.skip,
      fail: prev.fail,
      speed: prev.speed,
      currentFile: prev.currentFile,
      activeStep: prev.activeStep,
    }
  }
  if (
    fresh.status !== 'running' &&
    fresh.ok === 0 &&
    fresh.skip === 0 &&
    fresh.fail === 0 &&
    (prev.ok > 0 || prev.skip > 0 || prev.fail > 0) &&
    Boolean(fresh.lastRun) &&
    fresh.lastRun === prev.lastRun
  ) {
    const sum = prev.ok + prev.skip + prev.fail
    return {
      ...fresh,
      ok: prev.ok,
      skip: prev.skip,
      fail: prev.fail,
      done: sum,
      total: sum,
      progress: sum > 0 ? 100 : fresh.progress,
      lastRun: fresh.lastRun || prev.lastRun,
      ...(fresh.enabled === false ? { activeStep: undefined, speed: '' } : {}),
    }
  }
  return fresh.enabled === false ? { ...fresh, activeStep: undefined, speed: '' } : fresh
}

export function normalizePipeline(raw: any): TaskItem {
  const def = makeDefaultTask()
  const mergedStrm = { ...def.strm, ...(raw?.strm || {}) }
  if (!mergedStrm.updateMode) {
    mergedStrm.updateMode = mergedStrm.syncDeleteCloud ? 'sync' : 'incremental'
  }
  const mergedBackup = { ...def.backup, ...(raw?.backup || {}) }
  const mergedMeta = { ...def.metadata, ...(raw?.metadata || {}) }
  const mergedRefresh = { ...def.refresh, ...(raw?.refresh || {}), servers: Array.isArray(raw?.refresh?.servers) ? raw.refresh.servers : [] }
  const steps: TaskStep[] = Array.isArray(raw?.steps) && raw.steps.length ? raw.steps : def.steps
  const modules: TaskModule[] = Array.isArray(raw?.modules) && raw.modules.length
    ? [...raw.modules]
        .sort((a: any, b: any) => (a.order ?? 0) - (b.order ?? 0))
        .map((m: any, i: number) => {
          const defMod = MODULE_CATALOG.find(c => c.type === m.type)
          return {
            id: m.id || `mod_${m.type}_${i + 1}`,
            type: m.type,
            enabled: m.enabled !== false,
            order: i,
            config: { ...(defMod?.defaultConfig || {}), ...(m.config || {}) },
          }
        })
    : synthesizeModulesFromLegacy(steps, mergedBackup, mergedStrm, mergedMeta, mergedRefresh)

  const wf = normalizeWorkflowFromTask({ ...raw, modules, steps, srcStorage: raw?.srcStorage || def.srcStorage, srcPath: raw?.srcPath ?? def.srcPath, midStorage: raw?.midStorage || '', midPath: raw?.midPath || '', dstStorage: raw?.dstStorage || def.dstStorage, dstPath: raw?.dstPath ?? def.dstPath })

  return {
    ...def,
    ...raw,
    steps,
    modules,
    workflow: wf,
    pluginOverrides: raw?.pluginOverrides || {},
    progress: typeof raw?.progress === 'number' ? raw.progress : raw?.status === 'idle' ? 100 : 0,
    done: typeof raw?.done === 'number' ? raw.done : 0,
    total: typeof raw?.total === 'number' ? raw.total : 0,
    ok: typeof raw?.ok === 'number' ? raw.ok : 0,
    skip: typeof raw?.skip === 'number' ? raw.skip : 0,
    fail: typeof raw?.fail === 'number' ? raw.fail : 0,
    speed: raw?.speed || '',
    currentFile: raw?.currentFile || '',
    backup: mergedBackup,
    strm: mergedStrm,
    metadata: mergedMeta,
    refresh: mergedRefresh,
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
    steps: ['strm', 'refresh'],
    modules: [
      { id: 'mod_strm_gen_1', type: 'strm_gen', enabled: true, order: 0, config: { format: 'fileid', structure: 'tree', updateMode: 'incremental', dirTimeCheck: true, urlEncode: true, bdmvMerge: true, overwrite: false, keepLocalAsset: true, compareContent: false, preserveMtime: false } },
      { id: 'mod_sidecar_sync_2', type: 'sidecar_sync', enabled: true, order: 1, config: { sub: true, img: true, nfo: true, other: false, overwrite: false } },
      { id: 'mod_media_refresh_3', type: 'media_refresh', enabled: true, order: 2, config: { mode: 'targeted', servers: ['飞牛影视'], onlyOnChange: true } },
    ],
    pluginOverrides: {},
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
    dstPath: '/strm/新片',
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
    strm: { overrideServer: '', format: 'fileid', customBase: '', structure: 'tree', updateMode: 'incremental', dirTimeCheck: true, urlEncode: true, bdmvMerge: true, overwrite: false, compareContent: false, preserveMtime: false, sub: true, img: true, nfo: true, other: false, keepLocal: true, keepLocalAsset: true, syncDeleteCloud: false, syncDeleteLocal: false },
    metadata: { source: 'tmdb', lang: 'zh-CN', writeNfo: true, downloadPoster: true, keepExisting: true },
    refresh: { servers: ['飞牛影视'], mode: 'targeted' },
    filter: { override: false, minSize: '', minUnit: 'MB', maxSize: '', maxUnit: 'GB', extMode: 'all', exts: [], ignoreRegex: '', skipKeywords: [], scanConc: 0, subConc: 0, delayMs: 0, jitter: true },
    safety: { override: false, blockOnError: true, blockFlatConflict: true, maxDeletePct: 0, minFileCount: 0, graceRuns: 0 },
  }
}
