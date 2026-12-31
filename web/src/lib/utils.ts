import { clsx, type ClassValue } from 'clsx'
import { twMerge } from 'tailwind-merge'
import { toast } from 'sonner'

export function cn(...inputs: ClassValue[]) {
  return twMerge(clsx(inputs))
}

export async function copyText(text: string, okMsg = '已复制到剪贴板') {
  try {
    let copied = false
    if (navigator.clipboard?.writeText) {
      try {
        await navigator.clipboard.writeText(text)
        copied = true
      } catch {
        copied = false
      }
    }
    if (!copied) {
      const ta = document.createElement('textarea')
      ta.value = text
      ta.readOnly = true
      ta.setAttribute('aria-hidden', 'true')
      ta.style.position = 'fixed'
      ta.style.opacity = '0'
      const activeEl = document.activeElement as HTMLElement | null
      const container = activeEl?.closest('[role="dialog"]') || document.body
      container.appendChild(ta)
      try {
        ta.focus()
        ta.select()
        copied = document.execCommand('copy')
      } finally {
        container.removeChild(ta)
      }
    }
    if (!copied) {
      throw new Error('copy failed')
    }
    toast.success(okMsg)
    return true
  } catch {
    toast.error('复制失败，请手动选中复制')
    return false
  }
}

export function splitRegexTerms(raw: string): string[] {
  const out: string[] = []
  let buf = ''
  let brace = 0
  let bracket = 0
  let esc = false
  for (const ch of raw) {
    if (esc) {
      buf += ch
      esc = false
      continue
    }
    if (ch === '\\') {
      buf += ch
      esc = true
      continue
    }
    if (ch === '[') bracket++
    else if (ch === ']' && bracket > 0) bracket--
    else if (bracket === 0 && ch === '{') brace++
    else if (bracket === 0 && ch === '}' && brace > 0) brace--
    if ((ch === ',' || ch === '，') && brace === 0 && bracket === 0) {
      const t = buf.trim()
      if (t) out.push(t)
      buf = ''
      continue
    }
    buf += ch
  }
  const tail = buf.trim()
  if (tail) out.push(tail)
  return out
}

export function normalizeBaseUrl(raw: string): string {
  const trimmed = (raw || '').trim().replace(/\/+$/, '')
  if (!trimmed) return ''
  try {
    const u = new URL(trimmed)
    const p = u.pathname.replace(/\/+$/, '')
    return `${u.protocol}//${u.host}${p}`.toLowerCase()
  } catch {
    return trimmed.toLowerCase()
  }
}

export function maskUrlCredentials(raw: string): string {
  const trimmed = (raw || '').trim()
  if (!trimmed) return ''
  try {
    const u = new URL(trimmed)
    const changed = Boolean(u.username || u.password || u.search || u.hash)
    if (changed) {
      if (u.username || u.password) {
        u.username = '<redacted>'
        u.password = ''
      }
      if (u.search) u.search = '?<redacted>'
      if (u.hash) u.hash = '#<redacted>'
      const out = u.toString()
      // Avoid adding a trailing slash when the original URL had no explicit path.
      if (!u.pathname || u.pathname === '/') {
        const hasTrailSlash = /^https?:\/\/[^/?#]+\//.test(trimmed)
        if (!hasTrailSlash) return out.replace(/\/([?#]|$)/, '$1')
      }
      return out
    }
    return trimmed
  } catch {
    return trimmed.replace(/(:\/\/)[^/@\s]+@/g, '$1<redacted>@')
  }
}

export function hasRedactedValue(val: unknown): boolean {
  return /<redacted>|%3credacted%3e|\[redacted|•{4,}|\*{4,}/i.test(String(val ?? ''))
}

export function isVideoFilename(name: string): boolean {
  return /\.(mkv|mp4|mov|avi|ts|m2ts|iso|flv|wmv|webm|rmvb)$/i.test(name)
}

export function triggerTextFileDownload(filename: string, content: string, mime = 'application/json;charset=utf-8'): void {
  const blob = new Blob([content], { type: mime })
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = filename
  document.body.appendChild(a)
  a.click()
  a.remove()
  window.setTimeout(() => URL.revokeObjectURL(url), 1000)
}

export function storageTileClass(driverType: string): string {
  const t = (driverType || '').toLowerCase()
  if (t.startsWith('local')) {
    return 'bg-foreground/90 text-background'
  }
  if (t.includes('123')) {
    return 'bg-primary-soft primary-text'
  }
  if (t.includes('guangya')) {
    return 'bg-[hsl(var(--warning-soft))] warning-text'
  }
  return 'bg-[hsl(var(--success-soft))] success-text'
}
