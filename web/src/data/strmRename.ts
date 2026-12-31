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
