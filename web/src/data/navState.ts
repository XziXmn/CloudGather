import type { RouteId } from './types'

const VALID_ROUTES = ['tasks', 'subscriptions', 'files', 'plugins', 'logs', 'settings'] as const
const VALID_SETTINGS_TABS = ['storage', 'strm', 'metadata', 'playback', 'servers', 'ai', 'subscription', 'webhook', 'mcp', 'general', 'notify', 'backup'] as const
const VALID_PLUGIN_CATS = ['all', 'source', 'metaSource', 'processor'] as const
const VALID_LOG_TABS = ['all', 'runs', 'live', 'proxy', '302', 'audit', 'cleanup'] as const
const VALID_PLAYBACK_SUBS = ['gateway', 'proxy', 'cache'] as const

export type NavState = {
  route: RouteId
  settingsTab: string
  playbackSub: 'gateway' | 'proxy' | 'cache'
  pluginCategory: 'all' | 'source' | 'metaSource' | 'processor'
  logTab: string
}

export function parseNavHash(hash: string): Partial<NavState> {
  const clean = (hash || '').replace(/^#\/?/, '').trim()
  if (!clean) return {}
  const segs = clean.split('/').filter(Boolean)
  const out: Partial<NavState> = {}
  const r = segs[0] as RouteId
  if ((VALID_ROUTES as readonly string[]).includes(r)) {
    out.route = r
    if (r === 'settings' && segs[1] && (VALID_SETTINGS_TABS as readonly string[]).includes(segs[1])) {
      out.settingsTab = segs[1]
      if (segs[1] === 'playback' && segs[2] && (VALID_PLAYBACK_SUBS as readonly string[]).includes(segs[2])) {
        out.playbackSub = segs[2] as NavState['playbackSub']
      }
    } else if (r === 'plugins' && segs[1] && (VALID_PLUGIN_CATS as readonly string[]).includes(segs[1])) {
      out.pluginCategory = segs[1] as NavState['pluginCategory']
    } else if (r === 'logs' && segs[1] && (VALID_LOG_TABS as readonly string[]).includes(segs[1])) {
      out.logTab = segs[1]
    }
  }
  return out
}

export function buildNavHash(nav: NavState): string {
  if (nav.route === 'settings') {
    if (nav.settingsTab === 'playback' && nav.playbackSub !== 'gateway') {
      return `#/settings/playback/${nav.playbackSub}`
    }
    return `#/settings/${nav.settingsTab}`
  }
  if (nav.route === 'plugins' && nav.pluginCategory !== 'all') {
    return `#/plugins/${nav.pluginCategory}`
  }
  if (nav.route === 'logs' && nav.logTab !== 'all') {
    return `#/logs/${nav.logTab}`
  }
  return `#/${nav.route}`
}

export function readInitialNavState(): NavState {
  const base: NavState = {
    route: 'tasks',
    settingsTab: 'storage',
    playbackSub: 'gateway',
    pluginCategory: 'all',
    logTab: 'all',
  }
  try {
    const raw = localStorage.getItem('cirro_nav_state')
    if (raw) {
      const p = JSON.parse(raw)
      if ((VALID_ROUTES as readonly string[]).includes(p?.route)) base.route = p.route
      if ((VALID_SETTINGS_TABS as readonly string[]).includes(p?.settingsTab)) base.settingsTab = p.settingsTab
      if ((VALID_PLAYBACK_SUBS as readonly string[]).includes(p?.playbackSub)) base.playbackSub = p.playbackSub
      if ((VALID_PLUGIN_CATS as readonly string[]).includes(p?.pluginCategory)) base.pluginCategory = p.pluginCategory
      if ((VALID_LOG_TABS as readonly string[]).includes(p?.logTab)) base.logTab = p.logTab
    }
  } catch { /* ignore */ }
  const fromHash = parseNavHash(typeof window !== 'undefined' ? window.location.hash : '')
  if (fromHash.route) base.route = fromHash.route
  if (fromHash.settingsTab) base.settingsTab = fromHash.settingsTab
  if (fromHash.playbackSub) base.playbackSub = fromHash.playbackSub
  if (fromHash.pluginCategory) base.pluginCategory = fromHash.pluginCategory
  if (fromHash.logTab) base.logTab = fromHash.logTab
  try {
    const rawRestore = sessionStorage.getItem('cirro_restore_return')
    if (rawRestore) {
      const parsed = JSON.parse(rawRestore)
      if ((VALID_ROUTES as readonly string[]).includes(parsed?.route)) base.route = parsed.route
      if ((VALID_SETTINGS_TABS as readonly string[]).includes(parsed?.settingsTab)) base.settingsTab = parsed.settingsTab
    }
  } catch { /* ignore */ }
  return base
}
