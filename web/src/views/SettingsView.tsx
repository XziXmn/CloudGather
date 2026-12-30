import React, { useRef, useState } from 'react'
import {
  IconArchive,
  IconCopy,
  IconDownload,
  IconLink,
  IconMonitorPlay,
  IconPlug,
  IconPlus,
  IconProxy,
  IconRadar,
  IconRefresh,
  IconShield,
  IconSliders,
  IconStorage,
  IconStrm,
  IconTrash,
  IconTv,
} from '@/components/icons/AppIcons'
import { toast } from 'sonner'
import { DEFAULT_GLOBAL_PROXY_URL, PALETTES, useApp } from '@/data/store'
import { api, type ProxyInstance } from '@/lib/api'
import { copyText, cn, normalizeBaseUrl, storageTileClass } from '@/lib/utils'
import {
  ConfirmModal,
  KButton,
  KCheckbox,
  KDialog,
  KInput,
  KPathInput,
  KProgress,
  KSelect,
  KSwitch,
  KTabs,
  StatusText,
  SwitchRow,
} from '@/components/kit/KitPrimitives'
import { SubSettingsPanel } from './subscriptions/SubSettingsPanel'
import { WebhookSettingsPanel } from './settings/WebhookSettingsPanel'

const SUB_TAB_GROUPS = [
  {
    label: '媒体与存储',
    items: [
      { id: 'storage', label: '存储管理', Icon: IconStorage },
      { id: 'strm', label: '默认策略', Icon: IconStrm },
      { id: 'playback', label: 'STRM 与反代', Icon: IconProxy },
      { id: 'servers', label: '媒体服务器', Icon: IconMonitorPlay },
    ],
  },
  {
    label: '自动化',
    items: [
      { id: 'subscription', label: '订阅与搜索', Icon: IconRadar },
      { id: 'webhook', label: 'Webhook', Icon: IconLink },
      { id: 'mcp', label: 'MCP', Icon: IconPlug },
    ],
  },
  {
    label: '系统',
    items: [
      { id: 'general', label: '常规', Icon: IconSliders },
      { id: 'backup', label: '备份与系统', Icon: IconArchive },
    ],
  },
]

const SUB_TABS = SUB_TAB_GROUPS.flatMap(g => g.items)

const DEFAULT_MS_HOST: Record<string, string> = {
  emby: 'http://127.0.0.1:8096',
  jellyfin: 'http://127.0.0.1:8096',
  fnos: 'http://127.0.0.1:5666',
  plex: 'http://127.0.0.1:32400',
}

const MS_TYPE_LABEL: Record<string, string> = {
  emby: 'Emby',
  jellyfin: 'Jellyfin',
  fnos: '飞牛影视',
  plex: 'Plex',
}

const MS_TYPE_HINT: Record<string, string> = {
  emby: '控制台 → 高级 → API 密钥创建密钥（常用端口 8096）。',
  jellyfin: '控制台 → API 密钥创建密钥（常用端口 8096）。',
  fnos: '填写飞牛影视地址（常用端口 5666 / 8005）与 Bearer 令牌。',
  plex: '填写 Plex 地址（常用端口 32400）与 X-Plex-Token。',
}

const DEFAULT_ASS_STYLE_LINES = [
  'Format: Name, Fontname, Fontsize, PrimaryColour, SecondaryColour, OutlineColour, BackColour, Bold, Italic, Underline, StrikeOut, ScaleX, ScaleY, Spacing, Angle, BorderStyle, Outline, Shadow, Alignment, MarginL, MarginR, MarginV, Encoding',
  'Style: Default,楷体,20,&H03FFFFFF,&H00FFFFFF,&H00000000,&H02000000,-1,0,0,0,100,100,0,0,1,1.5,0.5,2,10,10,12,1',
]

function parseAssColorToRgba(assColor?: string, fallback = 'rgba(255,255,255,1)'): string {
  if (!assColor) return fallback
  const m = assColor.trim().match(/&H([0-9a-f]{2})?([0-9a-f]{2})([0-9a-f]{2})([0-9a-f]{2})/i)
  if (!m) return fallback
  const [, aaHex, bbHex, ggHex, rrHex] = m
  const rr = parseInt(rrHex, 16)
  const gg = parseInt(ggHex, 16)
  const bb = parseInt(bbHex, 16)
  // ASS alpha: 00 is fully opaque, FF is fully transparent
  const aa = aaHex ? parseInt(aaHex, 16) : 0
  const opacity = Math.max(0, Math.min(1, 1 - aa / 255))
  return `rgba(${rr}, ${gg}, ${bb}, ${opacity.toFixed(2)})`
}

interface AssPreviewStyle {
  fontFamily: string
  fontSize: number
  color: string
  outlineColor: string
  backColor: string
  bold: boolean
  italic: boolean
  underline: boolean
  strikeOut: boolean
  letterSpacing: number
  borderStyle: number
  outline: number
  shadow: number
  alignment: number
  marginL: number
  marginR: number
  marginV: number
}

function parseAssPreviewStyle(text: string): AssPreviewStyle {
  const def: AssPreviewStyle = {
    fontFamily: '楷体, "Microsoft YaHei", sans-serif',
    fontSize: 18,
    color: 'rgba(255,255,255,1)',
    outlineColor: 'rgba(0,0,0,1)',
    backColor: 'rgba(0,0,0,0.65)',
    bold: true,
    italic: false,
    underline: false,
    strikeOut: false,
    letterSpacing: 0,
    borderStyle: 1,
    outline: 1.5,
    shadow: 0.5,
    alignment: 2,
    marginL: 10,
    marginR: 10,
    marginV: 12,
  }
  const lines = text.split(/\r?\n/).map(l => l.trim()).filter(Boolean)
  const formatLine = lines.find(l => /^Format:/i.test(l))
  const styleLine = lines.find(l => /^Style:\s*Default\s*,/i.test(l))
  if (!styleLine) return def
  const cols = formatLine
    ? formatLine.replace(/^Format:\s*/i, '').split(',').map(s => s.trim().toLowerCase())
    : ['name', 'fontname', 'fontsize', 'primarycolour', 'secondarycolour', 'outlinecolour', 'backcolour', 'bold', 'italic', 'underline', 'strikeout', 'scalex', 'scaley', 'spacing', 'angle', 'borderstyle', 'outline', 'shadow', 'alignment', 'marginl', 'marginr', 'marginv', 'encoding']
  const vals = styleLine.replace(/^Style:\s*/i, '').split(',').map(s => s.trim())
  const get = (col: string) => {
    const idx = cols.indexOf(col)
    return idx >= 0 && idx < vals.length ? vals[idx] : ''
  }
  const font = get('fontname') || '楷体'
  const rawSize = Number(get('fontsize'))
  const rawOutline = Number(get('outline'))
  const rawShadow = Number(get('shadow'))
  const rawSpacing = Number(get('spacing'))
  const rawAlign = Number(get('alignment'))
  const rawBorder = Number(get('borderstyle'))
  const rawML = Number(get('marginl'))
  const rawMR = Number(get('marginr'))
  const rawMV = Number(get('marginv'))
  const isTrue = (v: string) => v === '-1' || v === '1'
  return {
    fontFamily: `${font}, "Microsoft YaHei", sans-serif`,
    fontSize: Number.isFinite(rawSize) && rawSize > 0 ? Math.min(30, Math.max(12, Math.round(rawSize * 0.9))) : 18,
    color: parseAssColorToRgba(get('primarycolour'), def.color),
    outlineColor: parseAssColorToRgba(get('outlinecolour'), def.outlineColor),
    backColor: parseAssColorToRgba(get('backcolour'), def.backColor),
    bold: isTrue(get('bold')),
    italic: isTrue(get('italic')),
    underline: isTrue(get('underline')),
    strikeOut: isTrue(get('strikeout')),
    letterSpacing: Number.isFinite(rawSpacing) ? Math.max(-2, Math.min(8, rawSpacing)) : 0,
    borderStyle: rawBorder === 3 ? 3 : 1,
    outline: Number.isFinite(rawOutline) ? Math.max(0, Math.min(5, rawOutline)) : 1.5,
    shadow: Number.isFinite(rawShadow) ? Math.max(0, Math.min(6, rawShadow)) : 0.5,
    alignment: rawAlign >= 1 && rawAlign <= 9 ? rawAlign : 2,
    marginL: Number.isFinite(rawML) ? Math.max(0, Math.min(48, rawML)) : 10,
    marginR: Number.isFinite(rawMR) ? Math.max(0, Math.min(48, rawMR)) : 10,
    marginV: Number.isFinite(rawMV) ? Math.max(0, Math.min(48, rawMV)) : 12,
  }
}

const PERM_LABEL: Record<string, string> = {
  read: '仅查询',
  run: '允许运行',
  config: '允许修改',
  clean: '整理清理',
}

export function SettingsView() {
  const {
    settingsTab,
    setSettingsTab,
    storages,
    setStorages,
    storageCapabilities,
    setStorageCapabilities,
    tasks,
    openNewStorage,
    openEditStorage,
    addAudit,
    mediaWarp,
    setMediaWarp,
    mediaWarpStats,
    setMediaWarpStats,
    hasAdminPass,
    setHasAdminPass,
    hasTgBridgeToken,
    setHasTgBridgeToken,
    hasTgIngestSecret,
    setHasTgIngestSecret,
    hasNotifyTgToken,
    setHasNotifyTgToken,
    backendOnline,
    appVersion,
    configPath,
    capabilitiesCount,
    sampleUrl: serverSampleUrl,
    setSampleUrl: setServerSampleUrl,
    systemSettings,
    setSystemSettings,
    mediaServers,
    setMediaServers,
    mcpEnabled,
    setMcpEnabled,
    mcpClients,
    setMcpClients,
    schedulerRunning,
    setSchedulerRunning,
    compact,
    setCompact,
    palette,
    setPalette,
    backups,
    setBackups,
    setRoute,
    setExtensions,
    setPluginsTab,
    setOpenPluginId,
    setLogTab,
  } = useApp()

  const [playbackSub, setPlaybackSub] = useState<'gateway' | 'proxy' | 'cache'>('gateway')
  const [showCaps, setShowCaps] = useState(false)
  const [defScanConc, setDefScanConc] = useState(String(systemSettings.defaultScanConc ?? 3))
  const [defSubConc, setDefSubConc] = useState(String(systemSettings.defaultSubConc ?? 2))
  const [defDelayMs, setDefDelayMs] = useState(String(systemSettings.defaultDelayMs ?? 300))
  const [defJitter, setDefJitter] = useState(Boolean(systemSettings.defaultJitter ?? true))
  const [defIgnoreRegex, setDefIgnoreRegex] = useState(String(systemSettings.defaultIgnoreRegex ?? '(^|/)@eaDir($|/)'))
  const [defBlockOnError, setDefBlockOnError] = useState(Boolean(systemSettings.defaultBlockOnError ?? true))
  const [defBlockFlatConflict, setDefBlockFlatConflict] = useState(Boolean(systemSettings.defaultBlockFlatConflict ?? true))
  const [defMaxDeletePct, setDefMaxDeletePct] = useState(String(systemSettings.defaultMaxDeletePct ?? 30))
  const [defMinFileCount, setDefMinFileCount] = useState(String(systemSettings.defaultMinFileCount ?? 100))
  const [defGraceRuns, setDefGraceRuns] = useState(String(systemSettings.defaultGraceRuns ?? 3))
  const [mcpMode, setMcpMode] = useState('stdio')
  const [mcpAddOpen, setMcpAddOpen] = useState(false)
  const [newMcpName, setNewMcpName] = useState('')
  const [newMcpPerms, setNewMcpPerms] = useState<Set<'read' | 'run' | 'config' | 'clean'>>(new Set(['read', 'run']))
  const [oneTimeKey, setOneTimeKey] = useState<{ name: string; key: string } | null>(null)
  const [migrateOpen, setMigrateOpen] = useState(false)
  const [confirmState, setConfirmState] = useState<null | {
    title: string
    desc: string
    confirmText: string
    action: () => void | boolean | Promise<void | boolean>
  }>(null)

  const [globalCleanup, setGlobalCleanup] = useState(Boolean(systemSettings.globalCleanup ?? true))
  const [authEnabled, setAuthEnabled] = useState(Boolean(systemSettings.authEnabled))
  const [pingingId, setPingingId] = useState<string | null>(null)
  const [savingMw, setSavingMw] = useState(false)
  const [savingSection, setSavingSection] = useState<string | null>(null)
  const [exportingDiag, setExportingDiag] = useState(false)
  const [refreshingStats, setRefreshingStats] = useState(false)
  const [clearingScope, setClearingScope] = useState<'image' | 'subtitle' | null>(null)
  const [testingMsId, setTestingMsId] = useState<string | null>(null)
  const [refreshingMsId, setRefreshingMsId] = useState<string | null>(null)
  const [testingInstanceId, setTestingInstanceId] = useState<string | null>(null)
  const [verifyingBackupId, setVerifyingBackupId] = useState<string | null>(null)
  const [deletingBackupId, setDeletingBackupId] = useState<string | null>(null)
  const [msEditingOrigHost, setMsEditingOrigHost] = useState('')
  const [togglingMsIds, setTogglingMsIds] = useState<string[]>([])
  const [togglingMcp, setTogglingMcp] = useState(false)
  const [togglingSched, setTogglingSched] = useState(false)
  const [togglingCleanup, setTogglingCleanup] = useState(false)
  const [migratingLegacy, setMigratingLegacy] = useState(false)
  const normalizeProxyInstances = (cfg: typeof mediaWarp): ProxyInstance[] => {
    if (Array.isArray(cfg.proxyInstances) && cfg.proxyInstances.length > 0) {
      return cfg.proxyInstances.map((pi, idx) => ({
        ...pi,
        id: pi.id || `pi_${idx + 1}`,
        bind: pi.bind || '0.0.0.0',
        port: Number(pi.port) || (8097 + idx),
      }))
    }
    if (cfg.proxyEnabled && cfg.proxyUpstream) {
      return [{
        id: 'pi_default',
        name: '默认反代实例',
        enabled: true,
        bind: cfg.proxyBind || '0.0.0.0',
        port: Number(cfg.proxyPort) || 8097,
        mediaServerId: '',
        upstream: cfg.proxyUpstream,
        serverType: 'custom',
      }]
    }
    return []
  }
  const [mwDraft, setMwDraft] = useState(() => ({ ...mediaWarp, proxyInstances: normalizeProxyInstances(mediaWarp) }))
  const [clientFilterText, setClientFilterText] = useState((mediaWarp.clientFilterList || []).join(', '))
  const [imgMemDraft, setImgMemDraft] = useState(String(mediaWarp.imageMemMaxMb ?? 64))
  const [imgDiskDraft, setImgDiskDraft] = useState(String(mediaWarp.imageDiskMaxMb ?? 512))
  const [subMemDraft, setSubMemDraft] = useState(String(mediaWarp.subtitleMemMaxMb ?? 16))
  const [subDiskDraft, setSubDiskDraft] = useState(String(mediaWarp.subtitleDiskMaxMb ?? 128))
  const [assStyleText, setAssStyleText] = useState((mediaWarp.subtitleAssStyle?.length ? mediaWarp.subtitleAssStyle : DEFAULT_ASS_STYLE_LINES).join('\n'))
  const [migratePreview, setMigratePreview] = useState<null | { importedStorages: number; importedTasks: number; frozenCleanups: number; skippedExisting?: number; warnings?: string[] }>(null)
  const [migrateErr, setMigrateErr] = useState('')
  const migrateReqRef = useRef(0)
  const [mcpCaps, setMcpCaps] = useState<Array<{ id: string; domain: string; summary: string; perm: string }>>([])
  const [capsLoading, setCapsLoading] = useState(false)
  const [capsError, setCapsError] = useState('')
  const loadMcpCaps = React.useCallback(() => {
    if (!backendOnline) return
    setCapsLoading(true)
    setCapsError('')
    api.listMcpCapabilities()
      .then(list => {
        if (Array.isArray(list)) setMcpCaps(list)
        setCapsError('')
      })
      .catch((e: any) => {
        setCapsError(e?.message || '读取能力清单失败')
      })
      .finally(() => setCapsLoading(false))
  }, [backendOnline])
  const [msAddOpen, setMsAddOpen] = useState(false)
  const [msEditingId, setMsEditingId] = useState<string | null>(null)
  const [msEditingHasKey, setMsEditingHasKey] = useState(false)
  const [msDraft, setMsDraft] = useState({ name: '', type: 'emby', host: 'http://127.0.0.1:8096', apiKey: '', autoRefresh: true })
  const [adminPassDraft, setAdminPassDraft] = useState('')
  const [maxRetries, setMaxRetries] = useState(String(systemSettings.maxRetries ?? 3))
  const [maxStorages, setMaxStorages] = useState(String(systemSettings.maxStorages ?? 2))
  const [maxTasks, setMaxTasks] = useState(String(systemSettings.maxTasks ?? 4))
  const [proxyEnabled, setProxyEnabled] = useState(Boolean(String(systemSettings.proxyUrl ?? '').trim()))
  const [proxyUrlDraft, setProxyUrlDraft] = useState(String(systemSettings.proxyUrl ?? ''))
  const [testingProxy, setTestingProxy] = useState(false)
  const [proxyTestRes, setProxyTestRes] = useState<null | { ok: boolean; tcpOk?: boolean; text: string }>(null)
  const [strmRootDir, setStrmRootDir] = useState(String(systemSettings.strmRootDir ?? '/strm'))
  const [mediaExtsText, setMediaExtsText] = useState((systemSettings.mediaExts || ['mkv', 'mp4', 'mov', 'avi', 'ts', 'm2ts', 'iso']).join(', '))
  const [mediaMinSizeMb, setMediaMinSizeMb] = useState(String(systemSettings.mediaMinSizeMb ?? 0))
  const [copyExtsText, setCopyExtsText] = useState((systemSettings.copyExts || ['srt', 'ass', 'ssa', 'vtt', 'jpg', 'jpeg', 'png', 'webp', 'nfo']).join(', '))
  const [urlEncodeGlobal, setUrlEncodeGlobal] = useState(Boolean(systemSettings.urlEncode ?? true))
  const [notifyWebhookUrl, setNotifyWebhookUrl] = useState(String(systemSettings.notifyWebhookUrl ?? ''))
  const [notifyMuseUrl, setNotifyMuseUrl] = useState(String(systemSettings.notifyMuseUrl ?? ''))
  const [notifyMuseChatId, setNotifyMuseChatId] = useState(String(systemSettings.notifyMuseChatId ?? ''))
  const [notifyTgBotTokenDraft, setNotifyTgBotTokenDraft] = useState('')
  const [notifyTgChatId, setNotifyTgChatId] = useState(String(systemSettings.notifyTgChatId ?? ''))

  const lastSyncedSysRef = React.useRef<Record<string, any> | null>(null)
  const forceSyncSysSegRef = React.useRef<Set<'general' | 'proxy' | 'policy' | 'sub_notify' | 'auth' | 'cleanup'>>(new Set())
  const authDraftRef = React.useRef({ authEnabled, globalCleanup })
  authDraftRef.current = { authEnabled, globalCleanup }
  const mediaServersRef = React.useRef(mediaServers)
  mediaServersRef.current = mediaServers
  const msQueueRef = React.useRef<Promise<unknown>>(Promise.resolve())

  const enqueueMediaServersOp = (
    op: () => Promise<typeof mediaServers>,
    opts?: { syncMediaWarp?: boolean },
  ): Promise<boolean> => {
    const run = async (): Promise<boolean> => {
      try {
        const saved = await op()
        mediaServersRef.current = saved
        setMediaServers(saved)
        if (opts?.syncMediaWarp) {
          api.getMediaWarp().then(r => { if (r?.settings) setMediaWarp(r.settings); if (r?.stats) setMediaWarpStats(r.stats) }).catch(() => {})
        }
        return true
      } catch (e: any) {
        try {
          const fresh = await api.listMediaServers()
          if (Array.isArray(fresh)) {
            mediaServersRef.current = fresh
            setMediaServers(fresh)
          }
        } catch { /* keep existing */ }
        toast.error(e?.message || '保存媒体服务器失败')
        return false
      }
    }
    const chained = msQueueRef.current.then(run, run)
    msQueueRef.current = chained.then(() => undefined, () => undefined)
    return chained
  }

  const generalDraftRef = React.useRef({ maxRetries, maxStorages, maxTasks })
  generalDraftRef.current = { maxRetries, maxStorages, maxTasks }
  const proxyDraftRef = React.useRef({ proxyEnabled, proxyUrlDraft })
  proxyDraftRef.current = { proxyEnabled, proxyUrlDraft }
  const policyDraftRef = React.useRef({
    strmRootDir, mediaExtsText, mediaMinSizeMb, copyExtsText, urlEncodeGlobal,
    defScanConc, defSubConc, defDelayMs, defJitter, defIgnoreRegex,
    defBlockOnError, defBlockFlatConflict, defMaxDeletePct, defMinFileCount, defGraceRuns,
  })
  policyDraftRef.current = {
    strmRootDir, mediaExtsText, mediaMinSizeMb, copyExtsText, urlEncodeGlobal,
    defScanConc, defSubConc, defDelayMs, defJitter, defIgnoreRegex,
    defBlockOnError, defBlockFlatConflict, defMaxDeletePct, defMinFileCount, defGraceRuns,
  }
  const subNotifyDraftRef = React.useRef({ notifyWebhookUrl, notifyMuseUrl, notifyMuseChatId, notifyTgChatId })
  subNotifyDraftRef.current = { notifyWebhookUrl, notifyMuseUrl, notifyMuseChatId, notifyTgChatId }

  // Gracefully redirect legacy 'metadata' settings tab now moved to Plugins
  React.useEffect(() => {
    if (settingsTab === 'metadata') {
      setSettingsTab('strm')
    }
  }, [settingsTab, setSettingsTab])

  React.useEffect(() => {
    const prev = lastSyncedSysRef.current
    const forceSegs = new Set(forceSyncSysSegRef.current)
    forceSyncSysSegRef.current.clear()
    const generalClean = forceSegs.has('general') || !prev || (
      generalDraftRef.current.maxRetries === String(prev.maxRetries ?? 3) &&
      generalDraftRef.current.maxStorages === String(prev.maxStorages ?? 2) &&
      generalDraftRef.current.maxTasks === String(prev.maxTasks ?? 4)
    )
    const proxyClean = forceSegs.has('proxy') || !prev || (
      proxyDraftRef.current.proxyEnabled === Boolean(String(prev.proxyUrl ?? '').trim()) &&
      proxyDraftRef.current.proxyUrlDraft === String(prev.proxyUrl ?? '')
    )
    const cleanupClean = forceSegs.has('cleanup') || !prev || (
      authDraftRef.current.globalCleanup === Boolean(prev.globalCleanup ?? true)
    )
    const policyClean = forceSegs.has('policy') || !prev || (
      policyDraftRef.current.strmRootDir === String(prev.strmRootDir ?? '/strm') &&
      policyDraftRef.current.mediaExtsText === (Array.isArray(prev.mediaExts) ? prev.mediaExts.join(', ') : policyDraftRef.current.mediaExtsText) &&
      policyDraftRef.current.mediaMinSizeMb === String(prev.mediaMinSizeMb ?? 0) &&
      policyDraftRef.current.copyExtsText === (Array.isArray(prev.copyExts) ? prev.copyExts.join(', ') : policyDraftRef.current.copyExtsText) &&
      policyDraftRef.current.urlEncodeGlobal === Boolean(prev.urlEncode ?? true) &&
      policyDraftRef.current.defScanConc === String(prev.defaultScanConc ?? 3) &&
      policyDraftRef.current.defSubConc === String(prev.defaultSubConc ?? 2) &&
      policyDraftRef.current.defDelayMs === String(prev.defaultDelayMs ?? 300) &&
      policyDraftRef.current.defJitter === Boolean(prev.defaultJitter ?? true) &&
      policyDraftRef.current.defIgnoreRegex === String(prev.defaultIgnoreRegex ?? '(^|/)@eaDir($|/)') &&
      policyDraftRef.current.defBlockOnError === Boolean(prev.defaultBlockOnError ?? true) &&
      policyDraftRef.current.defBlockFlatConflict === Boolean(prev.defaultBlockFlatConflict ?? true) &&
      policyDraftRef.current.defMaxDeletePct === String(prev.defaultMaxDeletePct ?? 30) &&
      policyDraftRef.current.defMinFileCount === String(prev.defaultMinFileCount ?? 100) &&
      policyDraftRef.current.defGraceRuns === String(prev.defaultGraceRuns ?? 3)
    )
    const subNotifyClean = forceSegs.has('sub_notify') || !prev || (
      subNotifyDraftRef.current.notifyWebhookUrl === String(prev.notifyWebhookUrl ?? '') &&
      subNotifyDraftRef.current.notifyMuseUrl === String(prev.notifyMuseUrl ?? '') &&
      subNotifyDraftRef.current.notifyMuseChatId === String(prev.notifyMuseChatId ?? '') &&
      subNotifyDraftRef.current.notifyTgChatId === String(prev.notifyTgChatId ?? '')
    )
    const authClean = forceSegs.has('auth') || !prev || (
      authDraftRef.current.authEnabled === Boolean(prev.authEnabled ?? false)
    )

    if (generalClean) {
      setMaxRetries(String(systemSettings.maxRetries ?? 3))
      setMaxStorages(String(systemSettings.maxStorages ?? 2))
      setMaxTasks(String(systemSettings.maxTasks ?? 4))
    }
    if (proxyClean) {
      const nextProxy = String(systemSettings.proxyUrl ?? '')
      setProxyEnabled(Boolean(nextProxy.trim()))
      setProxyUrlDraft(nextProxy)
    }
    if (cleanupClean) {
      setGlobalCleanup(Boolean(systemSettings.globalCleanup ?? true))
    }
    if (policyClean) {
      setStrmRootDir(String(systemSettings.strmRootDir ?? '/strm'))
      if (Array.isArray(systemSettings.mediaExts)) setMediaExtsText(systemSettings.mediaExts.join(', '))
      setMediaMinSizeMb(String(systemSettings.mediaMinSizeMb ?? 0))
      if (Array.isArray(systemSettings.copyExts)) setCopyExtsText(systemSettings.copyExts.join(', '))
      setUrlEncodeGlobal(Boolean(systemSettings.urlEncode ?? true))
      setDefScanConc(String(systemSettings.defaultScanConc ?? 3))
      setDefSubConc(String(systemSettings.defaultSubConc ?? 2))
      setDefDelayMs(String(systemSettings.defaultDelayMs ?? 300))
      setDefJitter(Boolean(systemSettings.defaultJitter ?? true))
      setDefIgnoreRegex(String(systemSettings.defaultIgnoreRegex ?? '(^|/)@eaDir($|/)'))
      setDefBlockOnError(Boolean(systemSettings.defaultBlockOnError ?? true))
      setDefBlockFlatConflict(Boolean(systemSettings.defaultBlockFlatConflict ?? true))
      setDefMaxDeletePct(String(systemSettings.defaultMaxDeletePct ?? 30))
      setDefMinFileCount(String(systemSettings.defaultMinFileCount ?? 100))
      setDefGraceRuns(String(systemSettings.defaultGraceRuns ?? 3))
    }
    if (subNotifyClean) {
      setNotifyWebhookUrl(String(systemSettings.notifyWebhookUrl ?? ''))
      setNotifyMuseUrl(String(systemSettings.notifyMuseUrl ?? ''))
      setNotifyMuseChatId(String(systemSettings.notifyMuseChatId ?? ''))
      setNotifyTgChatId(String(systemSettings.notifyTgChatId ?? ''))
    }
    if (authClean) {
      setAuthEnabled(Boolean(systemSettings.authEnabled ?? false))
    }
    const mergedPrev: Record<string, any> = prev ? { ...prev } : { ...systemSettings }
    if (generalClean) {
      mergedPrev.maxRetries = systemSettings.maxRetries
      mergedPrev.maxStorages = systemSettings.maxStorages
      mergedPrev.maxTasks = systemSettings.maxTasks
    }
    if (proxyClean) {
      mergedPrev.proxyUrl = systemSettings.proxyUrl
    }
    if (cleanupClean) {
      mergedPrev.globalCleanup = systemSettings.globalCleanup
    }
    if (policyClean) {
      mergedPrev.strmRootDir = systemSettings.strmRootDir
      mergedPrev.mediaExts = systemSettings.mediaExts
      mergedPrev.mediaMinSizeMb = systemSettings.mediaMinSizeMb
      mergedPrev.copyExts = systemSettings.copyExts
      mergedPrev.urlEncode = systemSettings.urlEncode
      mergedPrev.defaultScanConc = systemSettings.defaultScanConc
      mergedPrev.defaultSubConc = systemSettings.defaultSubConc
      mergedPrev.defaultDelayMs = systemSettings.defaultDelayMs
      mergedPrev.defaultJitter = systemSettings.defaultJitter
      mergedPrev.defaultIgnoreRegex = systemSettings.defaultIgnoreRegex
      mergedPrev.defaultBlockOnError = systemSettings.defaultBlockOnError
      mergedPrev.defaultBlockFlatConflict = systemSettings.defaultBlockFlatConflict
      mergedPrev.defaultMaxDeletePct = systemSettings.defaultMaxDeletePct
      mergedPrev.defaultMinFileCount = systemSettings.defaultMinFileCount
      mergedPrev.defaultGraceRuns = systemSettings.defaultGraceRuns
    }
    if (subNotifyClean) {
      mergedPrev.notifyWebhookUrl = systemSettings.notifyWebhookUrl
      mergedPrev.notifyMuseUrl = systemSettings.notifyMuseUrl
      mergedPrev.notifyMuseChatId = systemSettings.notifyMuseChatId
      mergedPrev.notifyTgChatId = systemSettings.notifyTgChatId
    }
    if (authClean) {
      mergedPrev.authEnabled = systemSettings.authEnabled
    }
    lastSyncedSysRef.current = mergedPrev
  }, [systemSettings])

  const detectedOrigin =
    typeof window !== 'undefined' && /^https?:\/\//i.test(window.location.origin)
      ? window.location.origin.replace(/\/$/, '')
      : 'http://127.0.0.1:8086'

  const gatewayDirty =
    mwDraft.enabled !== mediaWarp.enabled ||
    mwDraft.signEnabled !== mediaWarp.signEnabled ||
    mwDraft.lanBypass !== mediaWarp.lanBypass ||
    Boolean(mwDraft.strmFinalUrl) !== Boolean(mediaWarp.strmFinalUrl) ||
    mwDraft.baseUrl !== mediaWarp.baseUrl ||
    (mwDraft.baseUrlAuto !== false) !== (mediaWarp.baseUrlAuto !== false) ||
    mwDraft.linkMode !== mediaWarp.linkMode ||
    mwDraft.ttl !== mediaWarp.ttl

  const savedInstancesNorm = React.useMemo(() => normalizeProxyInstances(mediaWarp), [mediaWarp])
  const proxyDirty =
    JSON.stringify({
      proxyInstances: mwDraft.proxyInstances || [],
      disableTranscode: mwDraft.disableTranscode,
      forceDirectPlay: mwDraft.forceDirectPlay,
      prewarm: mwDraft.prewarm,
      infuseIsoFix: mwDraft.infuseIsoFix,
      pathMappings: mwDraft.pathMappings || [],
      clientFilterMode: mwDraft.clientFilterMode,
      clientFilterList: clientFilterText.split(/[,，]/).map(s => s.trim()).filter(Boolean),
    }) !==
    JSON.stringify({
      proxyInstances: savedInstancesNorm,
      disableTranscode: mediaWarp.disableTranscode,
      forceDirectPlay: mediaWarp.forceDirectPlay,
      prewarm: mediaWarp.prewarm,
      infuseIsoFix: mediaWarp.infuseIsoFix,
      pathMappings: mediaWarp.pathMappings || [],
      clientFilterMode: mediaWarp.clientFilterMode,
      clientFilterList: (mediaWarp.clientFilterList || []).map(s => s.trim()).filter(Boolean),
    })

  const cacheDirty =
    (mwDraft.cacheDir || '') !== (mediaWarp.cacheDir || '') ||
    mwDraft.imageCacheEnabled !== mediaWarp.imageCacheEnabled ||
    (mwDraft.imageCacheTtl || '72h') !== (mediaWarp.imageCacheTtl || '72h') ||
    imgMemDraft !== String(mediaWarp.imageMemMaxMb ?? 64) ||
    imgDiskDraft !== String(mediaWarp.imageDiskMaxMb ?? 512) ||
    mwDraft.imageDiskEnabled !== mediaWarp.imageDiskEnabled ||
    Boolean(mwDraft.imageOriginal) !== Boolean(mediaWarp.imageOriginal) ||
    mwDraft.subtitleCacheEnabled !== mediaWarp.subtitleCacheEnabled ||
    (mwDraft.subtitleCacheTtl || '2h') !== (mediaWarp.subtitleCacheTtl || '2h') ||
    subMemDraft !== String(mediaWarp.subtitleMemMaxMb ?? 16) ||
    subDiskDraft !== String(mediaWarp.subtitleDiskMaxMb ?? 128) ||
    mwDraft.subtitleDiskEnabled !== mediaWarp.subtitleDiskEnabled ||
    mwDraft.subtitleTranscodeEnabled !== mediaWarp.subtitleTranscodeEnabled ||
    mwDraft.subtitleSrt2Ass !== mediaWarp.subtitleSrt2Ass ||
    mwDraft.subtitleVtt2Ass !== mediaWarp.subtitleVtt2Ass ||
    mwDraft.subtitleRewritePlaybackInfo !== mediaWarp.subtitleRewritePlaybackInfo ||
    assStyleText !== (mediaWarp.subtitleAssStyle?.length ? mediaWarp.subtitleAssStyle : DEFAULT_ASS_STYLE_LINES).join('\n')

  const mwDirtyRef = React.useRef({ gateway: false, proxy: false, cache: false })
  mwDirtyRef.current = { gateway: gatewayDirty, proxy: proxyDirty, cache: cacheDirty }
  const forceSyncSegRef = React.useRef<'gateway' | 'proxy' | 'cache' | null>(null)
  const mwLiveDraftRef = React.useRef({ mwDraft, clientFilterText, imgMemDraft, imgDiskDraft, subMemDraft, subDiskDraft, assStyleText })
  mwLiveDraftRef.current = { mwDraft, clientFilterText, imgMemDraft, imgDiskDraft, subMemDraft, subDiskDraft, assStyleText }

  const getMwSegmentSnap = (segment: 'gateway' | 'proxy' | 'cache') => {
    const live = mwLiveDraftRef.current
    if (segment === 'gateway') {
      return JSON.stringify({
        enabled: live.mwDraft.enabled,
        signEnabled: live.mwDraft.signEnabled,
        lanBypass: live.mwDraft.lanBypass,
        strmFinalUrl: Boolean(live.mwDraft.strmFinalUrl),
        baseUrl: live.mwDraft.baseUrl,
        baseUrlAuto: live.mwDraft.baseUrlAuto !== false,
        linkMode: live.mwDraft.linkMode,
        ttl: live.mwDraft.ttl,
      })
    }
    if (segment === 'proxy') {
      return JSON.stringify({
        proxyInstances: live.mwDraft.proxyInstances || [],
        disableTranscode: live.mwDraft.disableTranscode,
        forceDirectPlay: live.mwDraft.forceDirectPlay,
        prewarm: live.mwDraft.prewarm,
        infuseIsoFix: live.mwDraft.infuseIsoFix,
        pathMappings: live.mwDraft.pathMappings || [],
        clientFilterMode: live.mwDraft.clientFilterMode,
        clientFilterText: live.clientFilterText,
      })
    }
    return JSON.stringify({
      cacheDir: live.mwDraft.cacheDir || '',
      imageCacheEnabled: live.mwDraft.imageCacheEnabled,
      imageCacheTtl: live.mwDraft.imageCacheTtl || '72h',
      imgMemDraft: live.imgMemDraft,
      imgDiskDraft: live.imgDiskDraft,
      imageDiskEnabled: live.mwDraft.imageDiskEnabled,
      imageOriginal: Boolean(live.mwDraft.imageOriginal),
      subtitleCacheEnabled: live.mwDraft.subtitleCacheEnabled,
      subtitleCacheTtl: live.mwDraft.subtitleCacheTtl || '2h',
      subMemDraft: live.subMemDraft,
      subDiskDraft: live.subDiskDraft,
      subtitleDiskEnabled: live.mwDraft.subtitleDiskEnabled,
      subtitleTranscodeEnabled: live.mwDraft.subtitleTranscodeEnabled,
      subtitleSrt2Ass: live.mwDraft.subtitleSrt2Ass,
      subtitleVtt2Ass: live.mwDraft.subtitleVtt2Ass,
      subtitleRewritePlaybackInfo: live.mwDraft.subtitleRewritePlaybackInfo,
      assStyleText: live.assStyleText,
    })
  }

  const prevMediaWarpRef = React.useRef(mediaWarp)
  React.useEffect(() => {
    if (prevMediaWarpRef.current === mediaWarp) return
    prevMediaWarpRef.current = mediaWarp
    const dirty = mwDirtyRef.current
    const forceSeg = forceSyncSegRef.current
    forceSyncSegRef.current = null
    const syncGateway = !dirty.gateway || forceSeg === 'gateway'
    const syncProxy = !dirty.proxy || forceSeg === 'proxy'
    const syncCache = !dirty.cache || forceSeg === 'cache'
    setMwDraft(prev => ({
      ...prev,
      ...(syncGateway
        ? {
            enabled: mediaWarp.enabled,
            signEnabled: mediaWarp.signEnabled,
            lanBypass: mediaWarp.lanBypass,
            strmFinalUrl: mediaWarp.strmFinalUrl,
            baseUrl: mediaWarp.baseUrl,
            baseUrlAuto: mediaWarp.baseUrlAuto !== false,
            linkMode: mediaWarp.linkMode,
            ttl: mediaWarp.ttl,
          }
        : {}),
      ...(syncProxy
        ? {
            proxyEnabled: mediaWarp.proxyEnabled,
            proxyBind: mediaWarp.proxyBind,
            proxyPort: mediaWarp.proxyPort,
            proxyUpstream: mediaWarp.proxyUpstream,
            proxyInstances: normalizeProxyInstances(mediaWarp),
            disableTranscode: mediaWarp.disableTranscode,
            forceDirectPlay: mediaWarp.forceDirectPlay,
            prewarm: mediaWarp.prewarm,
            infuseIsoFix: mediaWarp.infuseIsoFix,
            pathMappings: mediaWarp.pathMappings,
            clientFilterMode: mediaWarp.clientFilterMode,
            clientFilterList: mediaWarp.clientFilterList,
          }
        : {}),
      ...(syncCache
        ? {
            cacheDir: mediaWarp.cacheDir,
            imageCacheEnabled: mediaWarp.imageCacheEnabled,
            imageCacheTtl: mediaWarp.imageCacheTtl,
            imageMemMaxMb: mediaWarp.imageMemMaxMb,
            imageDiskEnabled: mediaWarp.imageDiskEnabled,
            imageDiskMaxMb: mediaWarp.imageDiskMaxMb,
            imageOriginal: mediaWarp.imageOriginal,
            subtitleCacheEnabled: mediaWarp.subtitleCacheEnabled,
            subtitleCacheTtl: mediaWarp.subtitleCacheTtl,
            subtitleMemMaxMb: mediaWarp.subtitleMemMaxMb,
            subtitleDiskEnabled: mediaWarp.subtitleDiskEnabled,
            subtitleDiskMaxMb: mediaWarp.subtitleDiskMaxMb,
            subtitleTranscodeEnabled: mediaWarp.subtitleTranscodeEnabled,
            subtitleSrt2Ass: mediaWarp.subtitleSrt2Ass,
            subtitleVtt2Ass: mediaWarp.subtitleVtt2Ass,
            subtitleRewritePlaybackInfo: mediaWarp.subtitleRewritePlaybackInfo,
            subtitleAssStyle: mediaWarp.subtitleAssStyle,
          }
        : {}),
    }))
    if (syncProxy) {
      setClientFilterText((mediaWarp.clientFilterList || []).join(', '))
    }
    if (syncCache) {
      setImgMemDraft(String(mediaWarp.imageMemMaxMb ?? 64))
      setImgDiskDraft(String(mediaWarp.imageDiskMaxMb ?? 512))
      setSubMemDraft(String(mediaWarp.subtitleMemMaxMb ?? 16))
      setSubDiskDraft(String(mediaWarp.subtitleDiskMaxMb ?? 128))
      setAssStyleText((mediaWarp.subtitleAssStyle?.length ? mediaWarp.subtitleAssStyle : DEFAULT_ASS_STYLE_LINES).join('\n'))
    }
  }, [mediaWarp])

  const sampleUrl = (() => {
    if (backendOnline && serverSampleUrl && !gatewayDirty && !savingMw) return serverSampleUrl
    const base = (mwDraft.baseUrl.trim() || detectedOrigin).replace(/\/$/, '')
    const path = mwDraft.linkMode === 'fileid' ? '/play/id/pan123/89421740' : '/play/path/openlist/movies/Dune.Part.Two.mkv'
    if (!mwDraft.signEnabled) return base + path
    const expSecMap: Record<string, number> = { '1h': 3600, '6h': 21600, '24h': 86400, '7d': 604800 }
    const expUnix = Math.floor(Date.now() / 1000) + (expSecMap[mwDraft.ttl] || 21600)
    return `${base}${path}?exp=${expUnix}&sig=保存后生成`
  })()

  const refreshMediaWarpStats = async () => {
    if (!backendOnline) { toast.info('当前为离线演示模式'); return }
    setRefreshingStats(true)
    try {
      const res = await api.getMediaWarp()
      if (res?.stats) setMediaWarpStats(res.stats)
      if (res?.sampleUrl) setServerSampleUrl(res.sampleUrl)
      toast.success('已刷新 STRM 代理与播放反代统计')
    } catch (e: any) {
      toast.error(e.message || '刷新失败')
    } finally {
      setRefreshingStats(false)
    }
  }

  const persistMediaWarpSegment = async (segment: 'gateway' | 'proxy' | 'cache') => {
    let patch: Record<string, any> = {}
    if (segment === 'gateway') {
      const rawBase = mwDraft.baseUrl.trim()
      if (rawBase !== '' && !/^https?:\/\/\S+$/i.test(rawBase)) {
        toast.error('对外服务地址必须以 http:// 或 https:// 开头')
        return
      }
      const normRaw = rawBase.replace(/\/$/, '')
      const savedNorm = (mediaWarp.baseUrl || '').trim().replace(/\/$/, '')
      const nextAuto =
        rawBase === ''
          ? true
          : mwDraft.baseUrlAuto !== false && (normRaw === detectedOrigin || (savedNorm !== '' && normRaw === savedNorm))
      patch = {
        enabled: mwDraft.enabled,
        signEnabled: mwDraft.signEnabled,
        lanBypass: mwDraft.lanBypass,
        strmFinalUrl: Boolean(mwDraft.strmFinalUrl),
        baseUrl: rawBase === '' ? '' : normRaw,
        baseUrlAuto: nextAuto,
        linkMode: mwDraft.linkMode,
        ttl: mwDraft.ttl,
      }
    } else if (segment === 'proxy') {
      const instances = (mwDraft.proxyInstances || []).map(pi => ({
        ...pi,
        name: (pi.name || '').trim() || '播放反代',
        bind: pi.bind || '0.0.0.0',
        port: Number(pi.port),
        upstream: (pi.upstream || '').trim(),
      }))
      const usedPorts = new Set<number>()
      for (const pi of instances) {
        if (!pi.enabled && (!Number.isFinite(pi.port) || pi.port === 0)) {
          continue
        }
        if (!Number.isInteger(pi.port) || pi.port < 1 || pi.port > 65535) {
          toast.error(`反代实例「${pi.name}」的监听端口必须在 1–65535 之间`)
          return
        }
        if (pi.enabled) {
          if (usedPorts.has(pi.port)) {
            toast.error(`端口 ${pi.port} 存在冲突，请为不同播放器反代分配独立端口`)
            return
          }
          usedPorts.add(pi.port)
          if (!pi.upstream || !/^https?:\/\/\S+$/i.test(pi.upstream)) {
            toast.error(`请为启用的反代实例「${pi.name}」填写合法的 http:// 或 https:// 上游地址`)
            return
          }
        }
      }
      const anyEnabled = instances.some(pi => pi.enabled)
      const cleanedFilterList = clientFilterText.split(/[,，]/).map(s => s.trim()).filter(Boolean)
      if (anyEnabled) {
        const validStorageIds = new Set(storages.map(s => s.id))
        for (const pm of mwDraft.pathMappings || []) {
          if (!String(pm.serverPrefix || '').trim()) {
            toast.error('路径映射的「服务器路径前缀」不能为空')
            return
          }
          if (!pm.storageId || !validStorageIds.has(pm.storageId)) {
            toast.error(`路径映射「${pm.serverPrefix}」请选择有效的目标存储`)
            return
          }
        }
        if (mwDraft.clientFilterMode === 'whitelist' && cleanedFilterList.length === 0) {
          toast.error('「仅白名单」模式下请至少填写 1 个允许的播放器标识')
          return
        }
      }
      const firstActive = instances.find(pi => pi.enabled) || instances[0]
      patch = {
        proxyInstances: instances,
        proxyEnabled: anyEnabled,
        proxyBind: firstActive?.bind || '0.0.0.0',
        proxyPort: firstActive?.port || 8097,
        proxyUpstream: firstActive?.upstream || '',
        disableTranscode: mwDraft.disableTranscode,
        forceDirectPlay: mwDraft.forceDirectPlay,
        prewarm: mwDraft.prewarm,
        infuseIsoFix: mwDraft.infuseIsoFix,
        pathMappings: mwDraft.pathMappings || [],
        clientFilterMode: mwDraft.clientFilterMode,
        clientFilterList: cleanedFilterList,
      }
    } else {
      const imgMem = Math.max(0, Math.min(1024, Number(imgMemDraft) || 0))
      const imgDisk = Math.max(0, Math.min(20480, Number(imgDiskDraft) || 0))
      const subMem = Math.max(0, Math.min(1024, Number(subMemDraft) || 0))
      const subDisk = Math.max(0, Math.min(20480, Number(subDiskDraft) || 0))
      const styleLines = assStyleText.split(/\r?\n/).map(s => s.trim()).filter(Boolean)
      if (mwDraft.subtitleTranscodeEnabled) {
        const hasFormat = styleLines.some(l => /^Format:/i.test(l))
        const hasDefault = styleLines.some(l => /^Style:\s*Default\s*,/i.test(l))
        if (!hasFormat || !hasDefault) {
          toast.error('ASS 样式至少需要包含 Format: 行和 Style: Default, 行（可点「恢复默认样式」）')
          return
        }
      }
      patch = {
        cacheDir: (mwDraft.cacheDir || '').trim(),
        imageCacheEnabled: mwDraft.imageCacheEnabled,
        imageCacheTtl: mwDraft.imageCacheTtl || '72h',
        imageMemMaxMb: imgMem,
        imageDiskMaxMb: imgDisk,
        imageDiskEnabled: mwDraft.imageDiskEnabled,
        imageOriginal: Boolean(mwDraft.imageOriginal),
        subtitleCacheEnabled: mwDraft.subtitleCacheEnabled,
        subtitleCacheTtl: mwDraft.subtitleCacheTtl || '2h',
        subtitleMemMaxMb: subMem,
        subtitleDiskMaxMb: subDisk,
        subtitleDiskEnabled: mwDraft.subtitleDiskEnabled,
        subtitleTranscodeEnabled: mwDraft.subtitleTranscodeEnabled,
        subtitleSrt2Ass: mwDraft.subtitleSrt2Ass,
        subtitleVtt2Ass: mwDraft.subtitleVtt2Ass,
        subtitleRewritePlaybackInfo: mwDraft.subtitleRewritePlaybackInfo,
        subtitleAssStyle: styleLines.length > 0 ? styleLines : DEFAULT_ASS_STYLE_LINES,
      }
    }
    if (!backendOnline) {
      forceSyncSegRef.current = segment
      setMediaWarp(prev => ({ ...prev, ...patch }))
      toast.success('离线演示模式下已更新本地设置')
      return
    }
    const sentSnap = getMwSegmentSnap(segment)
    setSavingMw(true)
    try {
      const res = await api.saveMediaWarp(patch)
      const draftUnchangedDuringSave = getMwSegmentSnap(segment) === sentSnap
      if (draftUnchangedDuringSave) {
        // Force-sync the just-saved segment inside useEffect([mediaWarp]) so server-normalized values clear dirty state.
        forceSyncSegRef.current = segment
        if (segment === 'proxy' && Array.isArray(res.settings?.clientFilterList)) {
          setClientFilterText(res.settings.clientFilterList.join(', '))
        }
        if (segment === 'cache') {
          setImgMemDraft(String(res.settings?.imageMemMaxMb ?? 64))
          setImgDiskDraft(String(res.settings?.imageDiskMaxMb ?? 512))
          setSubMemDraft(String(res.settings?.subtitleMemMaxMb ?? 16))
          setSubDiskDraft(String(res.settings?.subtitleDiskMaxMb ?? 128))
          setAssStyleText((res.settings?.subtitleAssStyle?.length ? res.settings.subtitleAssStyle : DEFAULT_ASS_STYLE_LINES).join('\n'))
        }
      }
      setMediaWarp(res.settings)
      setMediaWarpStats(res.stats)
      setServerSampleUrl(res.sampleUrl)
      if (res.warning) toast.warning(`配置已保存，但部分反代启动告警：${res.warning}`)
      else toast.success('当前分段设置已保存并生效')
    } catch (e: any) {
      toast.error(`保存失败：${e.message}`)
    } finally {
      setSavingMw(false)
    }
  }

  const mcpHttpUrl = (() => {
    const base = (mediaWarp.baseUrl || (typeof window !== 'undefined' ? window.location.origin : 'http://127.0.0.1:8086')).replace(/\/$/, '')
    return `${base}/mcp`
  })()

  const mcpSnippet =
    mcpMode === 'stdio'
      ? JSON.stringify({ mcpServers: { cirro: { command: '/usr/local/bin/cirro', args: ['mcp'] } } }, null, 2)
      : JSON.stringify({ mcpServers: { cirro: { url: mcpHttpUrl, headers: { Authorization: 'Bearer <你的访问密钥>' } } } }, null, 2)

  return (
    <div className="space-y-5">
      <h1 className="text-[20px] font-semibold tracking-[-0.015em] text-foreground">设置</h1>

      <div className="grid grid-cols-1 gap-6 md:grid-cols-[180px_minmax(0,1fr)]">
        <div className="relative md:static">
          {/* Mobile horizontal pill bar */}
          <nav className="flex gap-1 overflow-x-auto pb-1 pr-6 md:hidden">
            {SUB_TABS.map(({ id, label, Icon }) => {
              const active = settingsTab === id
              return (
                <button
                  key={id}
                  type="button"
                  onClick={() => setSettingsTab(id)}
                  className={cn(
                    'flex h-9 shrink-0 items-center gap-2 rounded-[10px] px-3 text-[13px] font-medium transition-colors',
                    active
                      ? 'bg-card text-foreground shadow-[0_1px_2px_rgba(15,23,42,0.06)] ring-1 ring-border/75'
                      : 'text-muted-foreground hover:bg-card/60 hover:text-foreground',
                  )}
                >
                  <Icon className={cn('h-4 w-4 shrink-0', active && 'primary-text')} />
                  <span>{label}</span>
                </button>
              )
            })}
          </nav>
          {/* Desktop grouped vertical nav */}
          <nav className="hidden space-y-5 md:sticky md:top-20 md:block md:self-start">
            {SUB_TAB_GROUPS.map(group => (
              <div key={group.label} className="space-y-1">
                <div className="px-2.5 pb-1 text-[12px] font-medium text-muted-foreground/75">{group.label}</div>
                <div className="space-y-0.5">
                  {group.items.map(({ id, label, Icon }) => {
                    const active = settingsTab === id
                    return (
                      <button
                        key={id}
                        type="button"
                        onClick={() => setSettingsTab(id)}
                        className={cn(
                          'flex h-9 w-full items-center gap-2.5 rounded-[10px] px-2.5 text-[13.5px] font-medium transition-all',
                          active
                            ? 'bg-card text-foreground shadow-[0_1px_2px_rgba(15,23,42,0.06)] ring-1 ring-border/75'
                            : 'text-muted-foreground hover:bg-card/60 hover:text-foreground',
                        )}
                      >
                        <Icon className={cn('h-4 w-4 shrink-0', active && 'primary-text')} />
                        <span className="truncate">{label}</span>
                      </button>
                    )
                  })}
                </div>
              </div>
            ))}
          </nav>
          <div className="pointer-events-none absolute inset-y-0 right-0 w-8 bg-gradient-to-l from-[hsl(var(--background))] to-transparent md:hidden" />
        </div>

        <div className="min-w-0">
          {settingsTab === 'storage' && (
            <div className="space-y-4">
              <div className="flex flex-wrap items-center justify-between gap-3">
                <div>
                  <h2 className="text-[16px] font-semibold text-foreground">存储管理</h2>
                  <p className="text-[12.5px] text-muted-foreground">管理已连接的本地目录、OpenList、WebDAV、123 云盘与光鸭云盘；其他网盘推荐通过 OpenList 挂载。</p>
                </div>
                <KButton variant="primary" size="sm" onClick={openNewStorage}>
                  <IconPlus className="h-3.5 w-3.5" /> 添加存储
                </KButton>
              </div>
              <div className="grid grid-cols-1 gap-3.5 sm:grid-cols-2">
                {storages.map(s => (
                  <div
                    key={s.id}
                    className={cn(
                      'task-card relative flex flex-col gap-3 p-4',
                      s.status === 'offline' && 'border-[hsl(var(--warning)/0.45)]',
                    )}
                  >
                    <button
                      type="button"
                      aria-label={`编辑存储连接 ${s.name}`}
                      onClick={() => openEditStorage(s)}
                      className="absolute inset-0 z-0 rounded-[inherit] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/45"
                    />
                    <div className="pointer-events-none relative z-10 flex items-start justify-between gap-3">
                      <div className="flex min-w-0 items-center gap-3">
                        <div className={cn('grid h-9 w-9 shrink-0 place-items-center rounded-[10px] shadow-[0_1px_2px_rgba(15,23,42,0.12)]', storageTileClass(s.type))}>
                          <IconStorage className="h-[18px] w-[18px]" />
                        </div>
                        <div className="min-w-0">
                          <div className="flex items-center gap-1.5">
                            <span className="truncate text-[14.5px] font-semibold text-foreground">{s.name}</span>
                            {s.mountGuard && (
                              <span title="防掉盘保护" className="text-muted-foreground/75">
                                <IconShield className="h-3.5 w-3.5" />
                              </span>
                            )}
                          </div>
                          <div className="truncate text-[12px] text-muted-foreground">{s.typeLabel} · {s.host}</div>
                        </div>
                      </div>
                      {s.status === 'online' ? (
                        <StatusText tone="success">正常</StatusText>
                      ) : s.status === 'limited' ? (
                        <StatusText tone="warning">限流保护</StatusText>
                      ) : (
                        <StatusText tone="danger">离线</StatusText>
                      )}
                    </div>
                    <div className="space-y-1.5">
                      <div className="flex justify-between text-[12px] text-muted-foreground num">
                        <span>{s.usedLabel || '空间待刷新'}</span>
                        <span>延时 {s.latency}</span>
                      </div>
                      <KProgress value={s.usedPct} tone={s.status === 'offline' || s.usedPct > 70 ? 'warning' : 'primary'} />
                    </div>
                    {s.status === 'offline' && s.lastError && (
                      <div className="line-clamp-2 rounded-md border border-[hsl(var(--destructive)/0.25)] bg-[hsl(var(--destructive-soft))] px-2 py-1 text-[11.5px] destructive-text" title={s.lastError}>
                        {s.lastError}
                      </div>
                    )}
                    <div className="pointer-events-none relative z-10 flex items-center justify-between gap-2 border-t border-border/60 pt-3">
                      <div className="flex min-w-0 flex-wrap items-center gap-1">
                        {(() => {
                          const caps = storageCapabilities[s.id]
                          if (!caps) return null
                          const badges: Array<{ label: string; highlight?: boolean }> = []
                          if (caps.canWrite) badges.push({ label: '读写' })
                          if (caps.canShare) badges.push({ label: '分享转存', highlight: true })
                          if (caps.canOffline) badges.push({ label: '磁力离线', highlight: true })
                          if (caps.canRapidUpload) badges.push({ label: '秒传' })
                          if (badges.length === 0) badges.push({ label: '只读' })
                          return badges.map(b => (
                            <span
                              key={b.label}
                              className={cn(
                                'rounded-md px-1.5 py-0.5 text-[11px] font-medium',
                                b.highlight
                                  ? 'bg-primary-soft primary-text'
                                  : 'bg-subtle text-muted-foreground',
                              )}
                            >
                              {b.label}
                            </span>
                          ))
                        })()}
                      </div>
                      <div className="flex shrink-0 items-center gap-1.5">
                      <KButton
                        variant="outline"
                        size="sm"
                        className="pointer-events-auto"
                        disabled={pingingId === s.id}
                        onClick={async () => {
                          setPingingId(s.id)
                          try {
                            if (backendOnline) {
                              const res = await api.testStorage(s.id)
                              setStorages(prev => prev.map(x => (x.id === s.id ? {
                                ...x,
                                status: res.status === 'online' ? 'online' : 'offline',
                                latency: res.latency || '超时',
                                lastError: res.status === 'online' ? '' : (res.error || '连接失败'),
                                ...(typeof res.usedPct === 'number' ? { usedPct: res.usedPct } : {}),
                                ...(res.usedLabel ? { usedLabel: res.usedLabel } : {}),
                              } : x)))
                              void api.getStorageCapabilities(s.id)
                                .then(caps => setStorageCapabilities(prev => ({ ...prev, [s.id]: caps })))
                                .catch(() => { /* ignore */ })
                              if (res.status === 'online') toast.success(`「${s.name}」连通正常，延时 ${res.latency}`)
                              else toast.warning(`「${s.name}」连接失败：${res.error || '请检查配置'}`)
                            } else {
                              await new Promise(r => setTimeout(r, 400))
                              if (s.status === 'offline') toast.warning(`「${s.name}」连接超时，请检查挂载状态`)
                              else toast.success(`「${s.name}」连通正常，延时 ${s.latency}`)
                            }
                          } catch (e: any) { toast.error(e.message) }
                          finally { setPingingId(null) }
                        }}
                      >
                        <IconRefresh className={cn('h-3.5 w-3.5', pingingId === s.id && 'animate-spin')} />
                        {pingingId === s.id ? '测速中' : '测速'}
                      </KButton>
                      <KButton
                        variant="ghost"
                        size="sm"
                        className="pointer-events-auto destructive-text"
                        onClick={() => {
                          const refs = tasks.filter(t => t.srcStorage === s.id || t.dstStorage === s.id || t.midStorage === s.id).length
                          setConfirmState({
                            title: `移除存储「${s.name}」`,
                            desc: refs > 0 ? `当前有 ${refs} 条任务正在引用该存储，移除后相关任务将自动暂停。` : '移除后可在操作账本中撤销恢复配置。',
                            confirmText: '确认移除',
                            action: async () => {
                              if (backendOnline) {
                                let res: any
                                try { res = await api.deleteStorage(s.id) } catch (e: any) { toast.error(e.message); return false }
                                const snap = { ...s }
                                setStorages(p => p.filter(x => x.id !== s.id))
                                const undo = async () => {
                                  if (res?.auditId) {
                                    try {
                                      await api.undoAudit(res.auditId)
                                      const boot = await api.bootstrap()
                                      if (Array.isArray(boot?.storages)) setStorages(boot.storages)
                                      toast.success(`已从后端恢复「${snap.name}」`)
                                    } catch (err: any) {
                                      toast.error(`撤销恢复失败：${err.message}`)
                                    }
                                  } else {
                                    setStorages(p => [...p, snap])
                                    toast.success(`已恢复「${snap.name}」`)
                                  }
                                }
                                toast.success(`已移除「${s.name}」`, { action: { label: '一键撤销', onClick: () => void undo() } })
                                return
                              }
                              const snap = { ...s }
                              setStorages(p => p.filter(x => x.id !== s.id))
                              const undo = () => { setStorages(p => [...p, snap]); toast.success(`已恢复「${snap.name}」`) }
                              addAudit(`移除了存储「${s.name}」`, '存储连接', true, undo)
                              toast.success(`已移除「${s.name}」`, { action: { label: '一键撤销', onClick: undo } })
                            },
                          })
                        }}
                      >
                        移除
                      </KButton>
                      </div>
                    </div>
                  </div>
                ))}
              </div>
            </div>
          )}

          {settingsTab === 'strm' && (
            <div className="space-y-4">
              <div className="soft-card space-y-4 p-5">
                <div>
                  <h2 className="text-[15.5px] font-semibold text-foreground">STRM 默认设置</h2>
                  <p className="mt-0.5 text-[12.5px] text-muted-foreground">所有新建任务默认继承以下设置，单个任务内可按需覆盖。</p>
                </div>
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                  <div className="space-y-1">
                    <label className="text-[12.5px] font-medium text-muted-foreground">视频文件后缀（逗号分隔）</label>
                    <KInput className="font-mono text-[12px]" value={mediaExtsText} onChange={e => setMediaExtsText(e.target.value)} />
                  </div>
                  <div className="space-y-1">
                    <label className="text-[12.5px] font-medium text-muted-foreground">最小视频体积（MB，0 不限制）</label>
                    <KInput type="number" min={0} className="num" value={mediaMinSizeMb} onChange={e => setMediaMinSizeMb(e.target.value)} />
                  </div>
                </div>
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">伴随文件后缀（字幕 / 海报 / NFO）</label>
                  <KInput className="font-mono text-[12px]" value={copyExtsText} onChange={e => setCopyExtsText(e.target.value)} />
                </div>
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                  <div className="space-y-1">
                    <label className="text-[12.5px] font-medium text-muted-foreground">STRM 生成根目录</label>
                    <KPathInput
                      className="font-mono text-[12px]"
                      value={strmRootDir}
                      onChange={setStrmRootDir}
                      scene="strm_root"
                      placeholder="./v2-data/strm"
                    />
                  </div>
                  <div className="flex items-end">
                    <button
                      type="button"
                      onClick={() => { setSettingsTab('playback'); setPlaybackSub('gateway') }}
                      className="flex h-9 w-full items-center justify-between rounded-lg border border-border bg-subtle px-3 text-[12.5px] text-muted-foreground hover:border-primary/45 hover:text-foreground"
                    >
                      <span>对外服务地址请在「STRM 与反代 → STRM 代理」配置</span>
                      <span className="primary-text">前往</span>
                    </button>
                  </div>
                </div>
                <SwitchRow title="URL 编码" desc="对中文、#、% 等特殊字符编码，提升播放器兼容性" checked={urlEncodeGlobal} onCheckedChange={setUrlEncodeGlobal} />
              </div>

              <div className="soft-card space-y-4 p-5">
                <div>
                  <h3 className="text-[15px] font-semibold text-foreground">默认扫描过滤与限速</h3>
                  <p className="mt-0.5 text-[12.5px] text-muted-foreground">统一管理新建任务的并发数、防风控延时与默认忽略路径。</p>
                </div>
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                  <div className="space-y-1">
                    <label className="text-[12.5px] font-medium text-muted-foreground">默认扫描并发</label>
                    <KInput type="number" min={1} max={16} className="num" value={defScanConc} onChange={e => setDefScanConc(e.target.value)} />
                  </div>
                  <div className="space-y-1">
                    <label className="text-[12.5px] font-medium text-muted-foreground">默认伴随并发</label>
                    <KInput type="number" min={1} max={16} className="num" value={defSubConc} onChange={e => setDefSubConc(e.target.value)} />
                  </div>
                  <div className="space-y-1">
                    <label className="text-[12.5px] font-medium text-muted-foreground">请求延时（毫秒）</label>
                    <KInput type="number" min={0} max={10000} className="num" value={defDelayMs} onChange={e => setDefDelayMs(e.target.value)} />
                  </div>
                </div>
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">默认排除路径正则</label>
                  <KInput className="font-mono text-[12px]" value={defIgnoreRegex} onChange={e => setDefIgnoreRegex(e.target.value)} placeholder="(^|/)@eaDir($|/)" />
                </div>
                <SwitchRow title="默认启用随机延时防风控" checked={defJitter} onCheckedChange={setDefJitter} />
              </div>

              <div className="soft-card space-y-4 p-5">
                <div>
                  <h3 className="text-[15px] font-semibold text-foreground">默认五重防误删保护</h3>
                  <p className="mt-0.5 text-[12.5px] text-muted-foreground">在网盘接口异常或大量文件变动时自动拦截误删，任务内可单独调整。</p>
                </div>
                <div className="rounded-xl border border-border bg-subtle/40 px-3.5 py-1">
                  <SwitchRow title="扫描异常或部分失败时禁止删除" checked={defBlockOnError} onCheckedChange={setDefBlockOnError} />
                  <SwitchRow title="平铺目录重名冲突时禁止删除" checked={defBlockFlatConflict} onCheckedChange={setDefBlockFlatConflict} />
                </div>
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                  <div className="space-y-1">
                    <label className="text-[12.5px] font-medium text-muted-foreground">单次最大删除比例 (%)</label>
                    <KInput type="number" min={1} max={100} className="num" value={defMaxDeletePct} onChange={e => setDefMaxDeletePct(e.target.value)} />
                  </div>
                  <div className="space-y-1">
                    <label className="text-[12.5px] font-medium text-muted-foreground">保护起算文件数</label>
                    <KInput type="number" min={1} className="num" value={defMinFileCount} onChange={e => setDefMinFileCount(e.target.value)} />
                  </div>
                  <div className="space-y-1">
                    <label className="text-[12.5px] font-medium text-muted-foreground">连续缺失确认次数</label>
                    <KInput type="number" min={1} max={20} className="num" value={defGraceRuns} onChange={e => setDefGraceRuns(e.target.value)} />
                  </div>
                </div>
                <div className="flex justify-end pt-1">
                  <KButton
                    variant="primary"
                    size="sm"
                    disabled={savingSection === 'strm'}
                    onClick={async () => {
                      const parseCSV = (s: string) => s.split(/[,，]/).map(x => x.trim().replace(/^\./, '')).filter(Boolean)
                      const rx = defIgnoreRegex.trim()
                      if (rx) {
                        try { new RegExp(rx) } catch { toast.error('默认排除路径正则表达式语法有误'); return }
                      }
                      const patch = {
                        strmRootDir: strmRootDir.trim() || '/strm',
                        mediaExts: parseCSV(mediaExtsText),
                        mediaMinSizeMb: Math.max(0, Number(mediaMinSizeMb) || 0),
                        copyExts: parseCSV(copyExtsText),
                        urlEncode: urlEncodeGlobal,
                        defaultScanConc: Math.max(1, Math.min(16, Number(defScanConc) || 3)),
                        defaultSubConc: Math.max(1, Math.min(16, Number(defSubConc) || 2)),
                        defaultDelayMs: Math.max(0, Math.min(10000, Number(defDelayMs) || 0)),
                        defaultJitter: defJitter,
                        defaultIgnoreRegex: rx,
                        defaultBlockOnError: defBlockOnError,
                        defaultBlockFlatConflict: defBlockFlatConflict,
                        defaultMaxDeletePct: Math.max(1, Math.min(100, Number(defMaxDeletePct) || 30)),
                        defaultMinFileCount: Math.max(1, Number(defMinFileCount) || 100),
                        defaultGraceRuns: Math.max(1, Math.min(20, Number(defGraceRuns) || 3)),
                      }
                      const sentPolicySnap = JSON.stringify(policyDraftRef.current)
                      setSavingSection('strm')
                      try {
                        if (backendOnline) {
                          const saved = await api.saveSettings(patch)
                          if (JSON.stringify(policyDraftRef.current) === sentPolicySnap) {
                            forceSyncSysSegRef.current.add('policy')
                          }
                          setSystemSettings(saved)
                        } else {
                          const merged = { ...systemSettings, ...patch }
                          forceSyncSysSegRef.current.add('policy')
                          setSystemSettings(merged)
                        }
                        toast.success('全局默认策略已保存')
                      } catch (e: any) {
                        toast.error(e.message)
                      } finally {
                        setSavingSection(null)
                      }
                    }}
                  >
                    {savingSection === 'strm' ? '保存中...' : '保存全部默认策略'}
                  </KButton>
                </div>
              </div>
            </div>
          )}

          {settingsTab === 'playback' && (
            <div className="space-y-4">
              <div className="flex flex-wrap items-center justify-between gap-3">
                <KTabs
                  layoutId="playback-sub-tabs"
                  value={playbackSub}
                  onValueChange={v => setPlaybackSub(v as 'gateway' | 'proxy' | 'cache')}
                  items={[
                    { value: 'gateway', label: gatewayDirty ? 'STRM 代理 ·' : 'STRM 代理' },
                    { value: 'proxy', label: proxyDirty ? '播放反代 ·' : '播放反代' },
                    { value: 'cache', label: cacheDirty ? '图片与字幕缓存 ·' : '图片与字幕缓存' },
                  ]}
                />
                <div className="flex items-center gap-2.5">
                  {(() => {
                    const liveList = mediaWarpStats.proxyInstances || []
                    const runningCount = liveList.length > 0
                      ? liveList.filter(x => x.running).length
                      : (mediaWarpStats.proxyRunning ? 1 : 0)
                    const failedCount = liveList.filter(x => !x.running && Boolean(x.error)).length
                    const enabledCount = (mwDraft.proxyInstances || []).filter(x => x.enabled).length
                    const tone = failedCount > 0 ? (runningCount > 0 ? 'warning' : 'danger') : runningCount > 0 ? 'success' : enabledCount > 0 ? 'warning' : 'muted'
                    const text = failedCount > 0 && runningCount > 0
                      ? `${runningCount} 运行中 · ${failedCount} 异常`
                      : failedCount > 0
                        ? `${failedCount} 个反代异常`
                        : runningCount > 0
                          ? `${runningCount} 个反代运行中`
                          : enabledCount > 0
                            ? '反代待启动'
                            : '反代未启用'
                    return <StatusText tone={tone}>{text}</StatusText>
                  })()}
                  <KButton variant="outline" size="sm" disabled={refreshingStats} onClick={() => void refreshMediaWarpStats()}>
                    <IconRefresh className={cn('h-3.5 w-3.5', refreshingStats && 'animate-spin')} />
                    {refreshingStats ? '刷新中' : '刷新统计'}
                  </KButton>
                </div>
              </div>

              {playbackSub === 'gateway' && (
                <div className="soft-card p-5">
                  <div className="mb-3 flex items-start justify-between gap-4">
                    <div>
                      <h2 className="text-[15.5px] font-semibold text-foreground">STRM 代理（302 解析服务）</h2>
                      <p className="text-[12.5px] text-muted-foreground num">
                        为 .strm 播放链接提供直链解析、加密防盗链与预跟随跳转 · {mwDraft.enabled ? `缓存命中率 ${mediaWarpStats.cacheHitRate} · 已解析 ${mediaWarpStats.redirected302} 次` : '已停用'}
                      </p>
                    </div>
                    <KSwitch aria-label="启用或停用 STRM 代理（302 解析服务）" checked={mwDraft.enabled} onCheckedChange={v => setMwDraft(p => ({ ...p, enabled: v }))} />
                  </div>
                  <div className="space-y-1">
                    <SwitchRow disabled={!mwDraft.enabled} title="安全签名" desc="为播放链接附加加密签名，防止外链盗刷与路径猜解" checked={mwDraft.signEnabled} onCheckedChange={v => setMwDraft(p => ({ ...p, signEnabled: v }))} />
                    <SwitchRow disabled={!mwDraft.enabled} title="局域网免签放行" desc="内网 IP 访问时跳过签名校验（若经 Nginx 反代请关闭此项）" checked={mwDraft.lanBypass} onCheckedChange={v => setMwDraft(p => ({ ...p, lanBypass: v }))} />
                    <SwitchRow disabled={!mwDraft.enabled} title="预跟随最终直链" desc="自动追踪网盘中间跳转，直接返回最终 CDN 地址减少起播延迟" checked={Boolean(mwDraft.strmFinalUrl)} onCheckedChange={v => setMwDraft(p => ({ ...p, strmFinalUrl: v }))} />
                  </div>
                  <div className="mt-4 grid grid-cols-1 gap-3 sm:grid-cols-3">
                    <div className="space-y-1 sm:col-span-3">
                      <div className="flex items-center justify-between gap-2">
                        <div className="flex items-center gap-2">
                          <label className="text-[12.5px] font-medium text-muted-foreground">对外服务地址（写入 .strm 的地址前缀）</label>
                          <span className={cn('rounded-md px-1.5 py-0.5 text-[10.5px] font-medium', mwDraft.baseUrlAuto !== false ? 'bg-[hsl(var(--primary-soft))] primary-text' : 'bg-subtle text-muted-foreground')}>
                            {mwDraft.baseUrlAuto !== false ? '自动读取' : '手动指定'}
                          </span>
                        </div>
                        {(mwDraft.baseUrlAuto === false || (!/^https?:\/\/(127\.0\.0\.1|localhost|\[::1\])(?::\d+)?$/i.test(detectedOrigin) && mwDraft.baseUrl.trim().replace(/\/$/, '') !== detectedOrigin)) && (
                          <button
                            type="button"
                            disabled={!mwDraft.enabled}
                            onClick={() => {
                              const loopback = /^https?:\/\/(127\.0\.0\.1|localhost|\[::1\])(?::\d+)?$/i.test(detectedOrigin)
                              setMwDraft(p => ({ ...p, baseUrl: loopback ? '' : detectedOrigin, baseUrlAuto: true }))
                            }}
                            className="text-[11.5px] font-medium primary-text transition-opacity hover:opacity-80 disabled:opacity-40"
                          >
                            恢复自动读取
                          </button>
                        )}
                      </div>
                      <KInput
                        disabled={!mwDraft.enabled}
                        className="font-mono text-[12px]"
                        value={mwDraft.baseUrl}
                        placeholder={`留空自动读取：${detectedOrigin}`}
                        onChange={e => {
                          const val = e.target.value
                          const norm = val.trim().replace(/\/$/, '')
                          setMwDraft(p => ({
                            ...p,
                            baseUrl: val,
                            baseUrlAuto: norm === '' ? true : norm === detectedOrigin ? p.baseUrlAuto !== false : false,
                          }))
                        }}
                      />
                    </div>
                    <div className="space-y-1 sm:col-span-2">
                      <label className="text-[12.5px] font-medium text-muted-foreground">默认云盘 STRM 模式</label>
                      <KSelect
                        disabled={!mwDraft.enabled}
                        value={mwDraft.linkMode}
                        onValueChange={v => setMwDraft(p => ({ ...p, linkMode: v }))}
                        options={[
                          { value: 'fileid', label: '文件编号模式（推荐，请求少起播快）' },
                          { value: 'path', label: '路径兼容模式（直观通用）' },
                        ]}
                      />
                    </div>
                    <div className="space-y-1">
                      <label className="text-[12.5px] font-medium text-muted-foreground">签名有效期</label>
                      <KSelect
                        disabled={!mwDraft.enabled || !mwDraft.signEnabled}
                        value={mwDraft.ttl}
                        onValueChange={v => setMwDraft(p => ({ ...p, ttl: v }))}
                        options={[
                          { value: '1h', label: '1 小时' },
                          { value: '6h', label: '6 小时' },
                          { value: '24h', label: '24 小时' },
                          { value: '7d', label: '7 天' },
                        ]}
                      />
                    </div>
                  </div>
                  <div className="mt-3 flex items-center justify-between gap-3 rounded-xl border border-border bg-subtle px-3.5 py-2">
                    <div className="flex min-w-0 items-center gap-2">
                      {gatewayDirty && <span className="shrink-0 rounded bg-[hsl(var(--warning-soft))] px-1.5 py-0.5 text-[10.5px] font-medium warning-text">未保存预览</span>}
                      <code className="truncate font-mono text-[12px] text-foreground/85">{sampleUrl}</code>
                    </div>
                    <KButton variant="outline" size="sm" onClick={() => void copyText(sampleUrl, '已复制播放链接样例')}>复制</KButton>
                  </div>
                  <div className="mt-4 flex justify-end">
                    <KButton variant="primary" size="sm" disabled={savingMw} onClick={() => void persistMediaWarpSegment('gateway')}>
                      {savingMw ? '保存中...' : '保存 STRM 代理设置'}
                    </KButton>
                  </div>
                </div>
              )}

              {playbackSub === 'proxy' && (() => {
                const instances = mwDraft.proxyInstances || []
                const anyProxyEnabled = instances.some(pi => pi.enabled)
                const pickNextPort = () => {
                  const used = new Set(instances.map(pi => Number(pi.port)))
                  let port = 8097
                  while (used.has(port) && port < 65535) port++
                  return port
                }
                const addInstance = () => {
                  const usedMs = new Set(instances.map(pi => pi.mediaServerId).filter(Boolean))
                  const freeMs = mediaServers.find(ms => !usedMs.has(ms.id))
                  const nextInst: ProxyInstance = {
                    id: `pi_${Date.now().toString(36)}_${Math.random().toString(36).slice(2, 6)}`,
                    name: freeMs ? `${freeMs.name} 反代` : `反代实例 ${instances.length + 1}`,
                    enabled: true,
                    bind: '0.0.0.0',
                    port: pickNextPort(),
                    mediaServerId: freeMs?.id || '',
                    upstream: freeMs?.host || 'http://127.0.0.1:8096',
                    serverType: freeMs?.type || 'custom',
                  }
                  setMwDraft(p => ({ ...p, proxyInstances: [...(p.proxyInstances || []), nextInst] }))
                }
                const updateInst = (id: string, patch: Partial<ProxyInstance>) => {
                  setMwDraft(p => ({
                    ...p,
                    proxyInstances: (p.proxyInstances || []).map(x => (x.id === id ? { ...x, ...patch } : x)),
                  }))
                }
                const removeInst = (id: string) => {
                  setMwDraft(p => ({
                    ...p,
                    proxyInstances: (p.proxyInstances || []).filter(x => x.id !== id),
                  }))
                }
                return (
                  <div className="space-y-4">
                    <div className="soft-card space-y-4 p-5">
                      <div className="flex flex-wrap items-start justify-between gap-3">
                        <div>
                          <h2 className="text-[15.5px] font-semibold text-foreground">多端口播放反代（MediaWarp）</h2>
                          <p className="mt-0.5 text-[12.5px] text-muted-foreground">
                            同时为多台 Emby / Jellyfin / 飞牛影视分配独立反代端口；共享海报缓存与字幕转 ASS 引擎，修改后保存自动热重启。
                          </p>
                        </div>
                        <div className="flex flex-wrap items-center gap-2">
                          <KButton
                            variant={proxyDirty ? 'primary' : 'outline'}
                            size="sm"
                            disabled={savingMw}
                            onClick={() => void persistMediaWarpSegment('proxy')}
                          >
                            {savingMw ? '应用中...' : '保存并应用'}
                          </KButton>
                          <KButton variant="primary" size="sm" onClick={addInstance}>
                            <IconPlus className="h-3.5 w-3.5" /> 添加反代实例
                          </KButton>
                        </div>
                      </div>
                      {proxyDirty && (
                        <div className="rounded-lg bg-[hsl(var(--warning-soft))] px-3 py-1.5 text-[12px] font-medium warning-text">
                          反代配置有未保存更改，请点击「保存并应用」使其持久化并生效
                        </div>
                      )}

                      {instances.length === 0 ? (
                        <div className="rounded-xl bg-subtle/65 px-4 py-8 text-center">
                          <div className="text-[13.5px] font-medium text-foreground">尚未添加播放反代实例</div>
                          <p className="mt-1 text-[12.5px] text-muted-foreground">
                            {mediaServers.length > 0
                              ? '点击上方「添加反代实例」，可直接选择已配置的媒体服务器自动填入地址。'
                              : '添加实例后即可为 Emby / Jellyfin / 飞牛影视开启多端口 302 直连反代。'}
                          </p>
                        </div>
                      ) : (
                        <div className="surface-tray space-y-2">
                          {instances.map(inst => {
                            const live = (mediaWarpStats.proxyInstances || []).find(s => s.id === inst.id)
                            const selectedUpstreamKey = inst.mediaServerId && mediaServers.some(ms => ms.id === inst.mediaServerId)
                              ? inst.mediaServerId
                              : '__custom__'
                            return (
                              <div
                                key={inst.id}
                                className={cn(
                                  'rounded-[12px] border border-border/80 bg-card p-4 shadow-[0_1px_2px_rgba(15,23,42,0.025)] transition-opacity',
                                  !inst.enabled && 'opacity-70',
                                )}
                              >
                                <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
                                  <div className="flex min-w-0 flex-1 flex-wrap items-center gap-2">
                                    <KInput
                                      value={inst.name}
                                      onChange={e => updateInst(inst.id, { name: e.target.value })}
                                      placeholder="实例名称，如：客厅 Emby 反代"
                                      className="h-8 max-w-[200px] bg-card text-[13px] font-medium"
                                    />
                                    {live?.running ? (
                                      <StatusText tone="success">运行中 {live.listenAddr}</StatusText>
                                    ) : live?.error ? (
                                      <span className="max-w-[260px] truncate rounded-md bg-[hsl(var(--destructive-soft))] px-2 py-0.5 text-[12px] font-medium destructive-text" title={live.error}>
                                        {live.error}
                                      </span>
                                    ) : inst.enabled ? (
                                      <StatusText tone="warning">{inst.port > 0 ? `待启动 :${inst.port}` : '待填端口'}</StatusText>
                                    ) : (
                                      <StatusText tone="muted">已停用</StatusText>
                                    )}
                                  </div>
                                  <div className="flex items-center gap-2">
                                    <KSwitch
                                      checked={inst.enabled}
                                      onCheckedChange={v => updateInst(inst.id, { enabled: v })}
                                      aria-label={`启用或停用 ${inst.name}`}
                                    />
                                    <KButton
                                      variant="ghost"
                                      size="sm"
                                      className="destructive-text"
                                      onClick={() => removeInst(inst.id)}
                                      aria-label={`删除 ${inst.name}`}
                                    >
                                      <IconTrash className="h-3.5 w-3.5" />
                                    </KButton>
                                  </div>
                                </div>

                                <div className="grid grid-cols-1 gap-3 sm:grid-cols-12">
                                  <div className="space-y-1 sm:col-span-6">
                                    <label className="text-[12px] font-medium text-muted-foreground">关联上游</label>
                                    <KSelect
                                      value={selectedUpstreamKey}
                                      onValueChange={v => {
                                        if (v === '__custom__') {
                                          updateInst(inst.id, { mediaServerId: '', serverType: 'custom' })
                                        } else {
                                          const ms = mediaServers.find(x => x.id === v)
                                          if (ms) {
                                            updateInst(inst.id, {
                                              mediaServerId: ms.id,
                                              name: inst.name && !inst.name.startsWith('反代实例') ? inst.name : `${ms.name} 反代`,
                                              upstream: ms.host,
                                              serverType: ms.type,
                                            })
                                          }
                                        }
                                      }}
                                      options={[
                                        ...mediaServers.map(ms => ({
                                          value: ms.id,
                                          label: `${ms.name}（${MS_TYPE_LABEL[ms.type] || ms.type}）`,
                                        })),
                                        { value: '__custom__', label: '自定义上游地址' },
                                      ]}
                                    />
                                  </div>
                                  <div className="space-y-1 sm:col-span-3">
                                    <label className="text-[12px] font-medium text-muted-foreground">监听范围</label>
                                    <KSelect
                                      value={inst.bind || '0.0.0.0'}
                                      onValueChange={v => updateInst(inst.id, { bind: v })}
                                      options={[
                                        { value: '0.0.0.0', label: '局域网 (0.0.0.0)' },
                                        { value: '127.0.0.1', label: '仅本机 (127.0.0.1)' },
                                      ]}
                                    />
                                  </div>
                                  <div className="space-y-1 sm:col-span-3">
                                    <label className="text-[12px] font-medium text-muted-foreground">监听端口</label>
                                    <KInput
                                      type="number"
                                      min={1}
                                      max={65535}
                                      className="num bg-card"
                                      value={String(inst.port || '')}
                                      onChange={e => updateInst(inst.id, { port: Number(e.target.value) || 0 })}
                                    />
                                  </div>
                                  <div className="space-y-1 sm:col-span-12">
                                    <label className="text-[12px] font-medium text-muted-foreground">上游地址</label>
                                    <div className="flex gap-2">
                                      <KInput
                                        className="min-w-0 flex-1 bg-card font-mono text-[12px]"
                                        value={inst.upstream}
                                        onChange={e => {
                                          const nextUrl = e.target.value
                                          const boundMs = inst.mediaServerId ? mediaServers.find(ms => ms.id === inst.mediaServerId) : undefined
                                          if (boundMs && normalizeBaseUrl(nextUrl) !== normalizeBaseUrl(boundMs.host)) {
                                            updateInst(inst.id, { upstream: nextUrl, mediaServerId: '', serverType: 'custom' })
                                          } else {
                                            updateInst(inst.id, { upstream: nextUrl })
                                          }
                                        }}
                                        placeholder="http://127.0.0.1:8096"
                                      />
                                      <KButton
                                        variant="outline"
                                        className="h-9 rounded-[10px]"
                                        disabled={testingInstanceId === inst.id || !inst.upstream.trim()}
                                        onClick={async () => {
                                          setTestingInstanceId(inst.id)
                                          try {
                                            const target = mediaServers.find(ms =>
                                              (inst.mediaServerId && ms.id === inst.mediaServerId) ||
                                              normalizeBaseUrl(inst.upstream) === normalizeBaseUrl(ms.host),
                                            )
                                            if (backendOnline && target) {
                                              const res = await api.testMediaServer(target.id)
                                              if (res.ok) toast.success(`上游「${target.name}」连通正常，延时 ${res.latency}`)
                                              else toast.warning(`上游连接失败：${res.error}`)
                                            } else {
                                              toast.info('将上游加入「媒体服务器」列表后可完整校验密钥连通性')
                                            }
                                          } catch (e: any) { toast.error(e.message) }
                                          finally { setTestingInstanceId(null) }
                                        }}
                                      >
                                        {testingInstanceId === inst.id ? '测试中' : '测试'}
                                      </KButton>
                                    </div>
                                  </div>
                                </div>
                              </div>
                            )
                          })}
                        </div>
                      )}
                    </div>

                    <div className={cn('soft-card space-y-1 p-5', !anyProxyEnabled && 'opacity-70')}>
                      <div className="mb-1 text-[14.5px] font-semibold text-foreground">直连播放策略（全部实例共享）</div>
                      <SwitchRow disabled={!anyProxyEnabled} title="禁止服务器端转码" desc="改写播放信息，避免消耗 NAS CPU" checked={mwDraft.disableTranscode} onCheckedChange={v => setMwDraft(p => ({ ...p, disableTranscode: v }))} />
                      <SwitchRow disabled={!anyProxyEnabled} title="优先直连播放" checked={mwDraft.forceDirectPlay} onCheckedChange={v => setMwDraft(p => ({ ...p, forceDirectPlay: v }))} />
                      <SwitchRow disabled={!anyProxyEnabled} title="详情页预热直链" desc="打开详情页时提前解析网盘直链，不误标已播放" checked={mwDraft.prewarm} onCheckedChange={v => setMwDraft(p => ({ ...p, prewarm: v }))} />
                      <SwitchRow disabled={!anyProxyEnabled} title="Infuse 原盘 ISO 兼容" checked={mwDraft.infuseIsoFix} onCheckedChange={v => setMwDraft(p => ({ ...p, infuseIsoFix: v }))} />
                    </div>

                    <div className={cn('soft-card space-y-3 p-5', !anyProxyEnabled && 'opacity-70')}>
                      <div className="flex items-center justify-between">
                        <span className="text-[14.5px] font-semibold text-foreground">路径映射（服务器前缀 → 存储）</span>
                        <KButton variant="outline" size="sm" disabled={!anyProxyEnabled} onClick={() => setMwDraft(p => ({ ...p, pathMappings: [...(p.pathMappings || []), { serverPrefix: '/media', storageId: storages[0]?.id || '', storagePrefix: '/' }] }))}>
                          添加映射
                        </KButton>
                      </div>
                      {(mwDraft.pathMappings || []).map((pm, idx) => (
                        <div key={idx} className="grid grid-cols-1 gap-2 sm:grid-cols-[1fr_140px_1fr_auto]">
                          <KPathInput
                            disabled={!anyProxyEnabled}
                            className="rounded-[10px] font-mono text-[12px]"
                            placeholder="服务器路径前缀"
                            value={pm.serverPrefix}
                            onChange={v => setMwDraft(p => ({ ...p, pathMappings: p.pathMappings.map((x, i) => (i === idx ? { ...x, serverPrefix: v } : x)) }))}
                            scene="mapping_server"
                            allowCreateDir={false}
                          />
                          <KSelect disabled={!anyProxyEnabled} value={pm.storageId} onValueChange={v => setMwDraft(p => ({ ...p, pathMappings: p.pathMappings.map((x, i) => (i === idx ? { ...x, storageId: v } : x)) }))} options={storages.map(s => ({ value: s.id, label: s.name }))} />
                          <KPathInput
                            disabled={!anyProxyEnabled}
                            className="rounded-[10px] font-mono text-[12px]"
                            placeholder="存储内前缀"
                            value={pm.storagePrefix}
                            onChange={v => setMwDraft(p => ({ ...p, pathMappings: p.pathMappings.map((x, i) => (i === idx ? { ...x, storagePrefix: v } : x)) }))}
                            storageId={pm.storageId}
                            scene="mapping_storage"
                            allowCreateDir={false}
                          />
                          <KButton variant="ghost" className="h-9 rounded-[10px]" disabled={!anyProxyEnabled} onClick={() => setMwDraft(p => ({ ...p, pathMappings: p.pathMappings.filter((_, i) => i !== idx) }))}>删除</KButton>
                        </div>
                      ))}
                    </div>

                    <div className={cn('soft-card space-y-2.5 p-5', !anyProxyEnabled && 'opacity-70')}>
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <span className="text-[14.5px] font-semibold text-foreground">播放器过滤</span>
                        <div className="w-32">
                          <KSelect
                            disabled={!anyProxyEnabled}
                            value={mwDraft.clientFilterMode}
                            onValueChange={v => setMwDraft(p => ({ ...p, clientFilterMode: v as 'off' | 'whitelist' | 'blacklist' }))}
                            options={[
                              { value: 'off', label: '关闭过滤' },
                              { value: 'whitelist', label: '仅白名单' },
                              { value: 'blacklist', label: '拦截黑名单' },
                            ]}
                          />
                        </div>
                      </div>
                      {mwDraft.clientFilterMode !== 'off' && (
                        <KInput
                          disabled={!anyProxyEnabled}
                          placeholder="用逗号分隔，例如：Infuse, VidHub, Apple TV"
                          value={clientFilterText}
                          onChange={e => setClientFilterText(e.target.value)}
                        />
                      )}
                    </div>

                    <div className="soft-card flex flex-wrap items-center justify-between gap-3 px-5 py-3.5">
                      <div className="flex flex-wrap items-center gap-2.5 text-[12px] text-muted-foreground num">
                        <span>已拦截 {mediaWarpStats.blockedClients} 次 · 直链解析 {mediaWarpStats.redirected302} 次</span>
                        {proxyDirty && (
                          <span className="rounded bg-[hsl(var(--warning-soft))] px-1.5 py-0.5 text-[11px] font-medium warning-text">
                            有未保存更改，保存后增量热重载
                          </span>
                        )}
                      </div>
                      <KButton variant="primary" size="sm" disabled={savingMw} onClick={() => void persistMediaWarpSegment('proxy')}>
                        {savingMw ? '应用中...' : '保存并应用反代'}
                      </KButton>
                    </div>
                  </div>
                )
              })()}

              {playbackSub === 'cache' && (
                <div className="space-y-4">
                  <div className="soft-card space-y-1 p-5">
                    <label className="text-[12.5px] font-medium text-muted-foreground">共享缓存存储目录</label>
                    <KPathInput
                      className="font-mono text-[12px]"
                      placeholder="留空则默认使用数据目录下的 mediawarp-cache"
                      value={mwDraft.cacheDir || ''}
                      onChange={v => setMwDraft(p => ({ ...p, cacheDir: v }))}
                      scene="cache_dir"
                    />
                  </div>

                  <div className="soft-card space-y-3 p-5">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <div>
                        <div className="text-[14.5px] font-semibold text-foreground">海报与图片缓存（内存 + 硬盘二级）</div>
                        <div className="text-[12px] text-muted-foreground num">命中率 {mediaWarpStats.imageHitRate} · 内存 {mediaWarpStats.imageMemHits} · 硬盘 {mediaWarpStats.imageDiskHits} · 未命中 {mediaWarpStats.imageMisses}</div>
                      </div>
                      <KButton
                        variant="outline" size="sm" disabled={clearingScope === 'image'}
                        onClick={() => setConfirmState({
                          title: '清空海报与图片缓存',
                          desc: '将同时清空内存与硬盘中的全部海报缓存，下次浏览海报墙时重新拉取，确定继续吗？',
                          confirmText: '确认清空',
                          action: async () => {
                            if (!backendOnline) { toast.info('当前为离线演示模式'); return }
                            setClearingScope('image')
                            try { const res = await api.clearMediaWarpCache('image'); setMediaWarpStats(res.stats); toast.success('已清空图片缓存') }
                            catch (e: any) { toast.error(e.message); return false } finally { setClearingScope(null) }
                          },
                        })}
                      >
                        {clearingScope === 'image' ? '清空中...' : '清空缓存'}
                      </KButton>
                    </div>
                    <div className="grid grid-cols-1 gap-2 sm:grid-cols-2 text-[11.5px] text-muted-foreground num">
                      <div className="space-y-1">
                        <div className="flex justify-between"><span>内存占用</span><span>{((mediaWarpStats.imageMemBytes || 0) / 1048576).toFixed(1)} / {mwDraft.imageMemMaxMb} MB</span></div>
                        <KProgress value={Math.min(100, mwDraft.imageMemMaxMb > 0 ? ((mediaWarpStats.imageMemBytes || 0) / 1048576 / mwDraft.imageMemMaxMb) * 100 : 0)} tone="primary" />
                      </div>
                      <div className="space-y-1">
                        <div className="flex justify-between"><span>硬盘占用</span><span>{((mediaWarpStats.imageDiskBytes || 0) / 1048576).toFixed(1)} / {mwDraft.imageDiskMaxMb} MB</span></div>
                        <KProgress value={Math.min(100, mwDraft.imageDiskMaxMb > 0 ? ((mediaWarpStats.imageDiskBytes || 0) / 1048576 / mwDraft.imageDiskMaxMb) * 100 : 0)} tone="success" />
                      </div>
                    </div>
                    <SwitchRow title="启用海报与图片缓存" desc="加速 Emby / Jellyfin / 飞牛影视海报墙加载，重启服务器仍可复用" checked={mwDraft.imageCacheEnabled} onCheckedChange={v => setMwDraft(p => ({ ...p, imageCacheEnabled: v }))} />
                    <div className={cn('space-y-3', !mwDraft.imageCacheEnabled && 'opacity-55')}>
                      <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                        <div className="space-y-1">
                          <label className="text-[12px] font-medium text-muted-foreground">有效期</label>
                          <KSelect disabled={!mwDraft.imageCacheEnabled} value={mwDraft.imageCacheTtl || '72h'} onValueChange={v => setMwDraft(p => ({ ...p, imageCacheTtl: v }))} options={[{ value: '10m', label: '10 分钟' }, { value: '24h', label: '24 小时' }, { value: '72h', label: '72 小时（推荐）' }, { value: '7d', label: '7 天' }]} />
                        </div>
                        <div className="space-y-1">
                          <label className="text-[12px] font-medium text-muted-foreground">内存上限 (MB)</label>
                          <KInput type="number" min={0} max={1024} disabled={!mwDraft.imageCacheEnabled} className="num" value={imgMemDraft} onChange={e => setImgMemDraft(e.target.value)} />
                        </div>
                        <div className="space-y-1">
                          <label className="text-[12px] font-medium text-muted-foreground">硬盘上限 (MB)</label>
                          <KInput type="number" min={0} max={20480} disabled={!mwDraft.imageCacheEnabled || !mwDraft.imageDiskEnabled} className="num" value={imgDiskDraft} onChange={e => setImgDiskDraft(e.target.value)} />
                        </div>
                      </div>
                      <SwitchRow disabled={!mwDraft.imageCacheEnabled} title="将图片缓存保存到硬盘" checked={mwDraft.imageDiskEnabled} onCheckedChange={v => setMwDraft(p => ({ ...p, imageDiskEnabled: v }))} />
                      <SwitchRow disabled={!mwDraft.imageCacheEnabled} title="图片原图直出（共享高清缓存）" desc="忽略客户端缩图尺寸参数，只缓存一份原图" checked={Boolean(mwDraft.imageOriginal)} onCheckedChange={v => setMwDraft(p => ({ ...p, imageOriginal: v }))} />
                    </div>
                  </div>

                  <div className="soft-card space-y-3 p-5">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <div>
                        <div className="text-[14.5px] font-semibold text-foreground">字幕缓存与动态转 ASS</div>
                        <div className="text-[12px] text-muted-foreground num">命中率 {mediaWarpStats.subtitleHitRate} · 内存 {mediaWarpStats.subtitleMemHits} · 硬盘 {mediaWarpStats.subtitleDiskHits} · 已转码 {mediaWarpStats.subtitleTranscoded} 次</div>
                      </div>
                      <KButton
                        variant="outline" size="sm" disabled={clearingScope === 'subtitle'}
                        onClick={() => setConfirmState({
                          title: '清空字幕缓存',
                          desc: '将清空内存与硬盘中的全部字幕缓存，确定继续吗？',
                          confirmText: '确认清空',
                          action: async () => {
                            if (!backendOnline) { toast.info('当前为离线演示模式'); return }
                            setClearingScope('subtitle')
                            try { const res = await api.clearMediaWarpCache('subtitle'); setMediaWarpStats(res.stats); toast.success('已清空字幕缓存') }
                            catch (e: any) { toast.error(e.message); return false } finally { setClearingScope(null) }
                          },
                        })}
                      >
                        {clearingScope === 'subtitle' ? '清空中...' : '清空缓存'}
                      </KButton>
                    </div>
                    <div className="grid grid-cols-1 gap-2 sm:grid-cols-2 text-[11.5px] text-muted-foreground num">
                      <div className="space-y-1">
                        <div className="flex justify-between"><span>内存占用</span><span>{((mediaWarpStats.subtitleMemBytes || 0) / 1048576).toFixed(1)} / {mwDraft.subtitleMemMaxMb} MB</span></div>
                        <KProgress value={Math.min(100, mwDraft.subtitleMemMaxMb > 0 ? ((mediaWarpStats.subtitleMemBytes || 0) / 1048576 / mwDraft.subtitleMemMaxMb) * 100 : 0)} tone="primary" />
                      </div>
                      <div className="space-y-1">
                        <div className="flex justify-between"><span>硬盘占用</span><span>{((mediaWarpStats.subtitleDiskBytes || 0) / 1048576).toFixed(1)} / {mwDraft.subtitleDiskMaxMb} MB</span></div>
                        <KProgress value={Math.min(100, mwDraft.subtitleDiskMaxMb > 0 ? ((mediaWarpStats.subtitleDiskBytes || 0) / 1048576 / mwDraft.subtitleDiskMaxMb) * 100 : 0)} tone="success" />
                      </div>
                    </div>
                    <SwitchRow title="启用字幕缓存" desc="修改下方样式后自动失效旧缓存" checked={mwDraft.subtitleCacheEnabled} onCheckedChange={v => setMwDraft(p => ({ ...p, subtitleCacheEnabled: v }))} />
                    <div className={cn('space-y-3', !mwDraft.subtitleCacheEnabled && 'opacity-55')}>
                      <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                        <div className="space-y-1">
                          <label className="text-[12px] font-medium text-muted-foreground">有效期</label>
                          <KSelect disabled={!mwDraft.subtitleCacheEnabled} value={mwDraft.subtitleCacheTtl || '2h'} onValueChange={v => setMwDraft(p => ({ ...p, subtitleCacheTtl: v }))} options={[{ value: '30m', label: '30 分钟' }, { value: '2h', label: '2 小时（推荐）' }, { value: '24h', label: '24 小时' }, { value: '7d', label: '7 天' }]} />
                        </div>
                        <div className="space-y-1">
                          <label className="text-[12px] font-medium text-muted-foreground">内存上限 (MB)</label>
                          <KInput type="number" min={0} max={1024} disabled={!mwDraft.subtitleCacheEnabled} className="num" value={subMemDraft} onChange={e => setSubMemDraft(e.target.value)} />
                        </div>
                        <div className="space-y-1">
                          <label className="text-[12px] font-medium text-muted-foreground">硬盘上限 (MB)</label>
                          <KInput type="number" min={0} max={20480} disabled={!mwDraft.subtitleCacheEnabled || !mwDraft.subtitleDiskEnabled} className="num" value={subDiskDraft} onChange={e => setSubDiskDraft(e.target.value)} />
                        </div>
                      </div>
                      <SwitchRow disabled={!mwDraft.subtitleCacheEnabled} title="将字幕缓存保存到硬盘" checked={mwDraft.subtitleDiskEnabled} onCheckedChange={v => setMwDraft(p => ({ ...p, subtitleDiskEnabled: v }))} />
                    </div>
                    <div className="space-y-1 border-t border-border/70 pt-2.5">
                      <SwitchRow title="自动将字幕转为 ASS 格式" desc="自动识别常见字幕编码，保留加粗、斜体、下划线与颜色" checked={mwDraft.subtitleTranscodeEnabled} onCheckedChange={v => setMwDraft(p => ({ ...p, subtitleTranscodeEnabled: v }))} />
                      <div className={cn('space-y-1', !mwDraft.subtitleTranscodeEnabled && 'opacity-55')}>
                        <SwitchRow disabled={!mwDraft.subtitleTranscodeEnabled} title="SRT 自动转 ASS" checked={mwDraft.subtitleSrt2Ass} onCheckedChange={v => setMwDraft(p => ({ ...p, subtitleSrt2Ass: v }))} />
                        <SwitchRow disabled={!mwDraft.subtitleTranscodeEnabled} title="VTT 自动转 ASS" checked={mwDraft.subtitleVtt2Ass} onCheckedChange={v => setMwDraft(p => ({ ...p, subtitleVtt2Ass: v }))} />
                        <SwitchRow disabled={!mwDraft.subtitleTranscodeEnabled} title="让播放器按 ASS 格式加载外挂字幕" desc="避免触发媒体服务器服务端转码" checked={mwDraft.subtitleRewritePlaybackInfo} onCheckedChange={v => setMwDraft(p => ({ ...p, subtitleRewritePlaybackInfo: v }))} />
                        <div className="space-y-2 border-t border-border/70 pt-2.5">
                          <div className="flex items-center justify-between gap-2">
                            <label className="text-[12px] font-medium text-muted-foreground">ASS 字幕样式定义（每行一条）</label>
                            <KButton
                              variant="ghost" size="sm" disabled={!mwDraft.subtitleTranscodeEnabled}
                              onClick={() => {
                                setAssStyleText(DEFAULT_ASS_STYLE_LINES.join('\n'))
                                toast.info('已恢复默认样式，请点击下方保存使其生效')
                              }}
                            >
                              恢复默认样式
                            </KButton>
                          </div>
                          <textarea
                            disabled={!mwDraft.subtitleTranscodeEnabled}
                            value={assStyleText}
                            onChange={e => setAssStyleText(e.target.value)}
                            className="min-h-[86px] w-full rounded-lg border border-input bg-subtle p-2.5 font-mono text-[11.5px] focus:border-primary focus:outline-none focus-visible:ring-2 focus-visible:ring-ring/25 disabled:cursor-not-allowed disabled:bg-muted disabled:opacity-60"
                          />
                          {(() => {
                            const pv = parseAssPreviewStyle(assStyleText)
                            const deco = [pv.underline && 'underline', pv.strikeOut && 'line-through'].filter(Boolean).join(' ') || 'none'
                            const vAlign = pv.alignment >= 7 ? 'items-start' : pv.alignment >= 4 ? 'items-center' : 'items-end'
                            const hAlign = [1, 4, 7].includes(pv.alignment) ? 'justify-start text-left' : [3, 6, 9].includes(pv.alignment) ? 'justify-end text-right' : 'justify-center text-center'
                            const textShadow = pv.borderStyle === 3
                              ? (pv.shadow > 0 ? `${pv.shadow}px ${pv.shadow}px 0 ${pv.outlineColor}` : 'none')
                              : [
                                  pv.outline > 0 ? `${pv.outline}px 0 0 ${pv.outlineColor}, -${pv.outline}px 0 0 ${pv.outlineColor}, 0 ${pv.outline}px 0 ${pv.outlineColor}, 0 -${pv.outline}px 0 ${pv.outlineColor}` : '',
                                  pv.shadow > 0 ? `${pv.outline + pv.shadow}px ${pv.outline + pv.shadow}px ${Math.max(1, pv.shadow)}px ${pv.backColor}` : '',
                                ].filter(Boolean).join(', ') || 'none'
                            return (
                              <div className="space-y-1">
                                <div className="text-[11px] text-muted-foreground">实时效果预览（Default 样式 · 含透明度/描边/阴影/背景盒/对齐/边距）</div>
                                <div
                                  className={cn('relative flex min-h-[116px] w-full overflow-hidden rounded-lg border border-border bg-gradient-to-b from-slate-800 via-slate-900 to-black', vAlign, hAlign)}
                                  style={{ padding: `${pv.marginV}px ${pv.marginR}px ${pv.marginV}px ${pv.marginL}px` }}
                                >
                                  <span
                                    style={{
                                      fontFamily: pv.fontFamily,
                                      fontSize: `${pv.fontSize}px`,
                                      color: pv.color,
                                      fontWeight: pv.bold ? 700 : 400,
                                      fontStyle: pv.italic ? 'italic' : 'normal',
                                      textDecoration: deco,
                                      letterSpacing: `${pv.letterSpacing}px`,
                                      textShadow,
                                      ...(pv.borderStyle === 3 ? { background: pv.backColor, padding: `${Math.max(2, pv.outline)}px ${Math.max(6, pv.outline * 3)}px`, borderRadius: 4 } : {}),
                                    }}
                                  >
                                    愿你的旅途充满微风与星辰 · Subtitle Preview
                                  </span>
                                </div>
                              </div>
                            )
                          })()}
                        </div>
                      </div>
                    </div>
                    <div className="flex justify-end border-t border-border/70 pt-3">
                      <KButton variant="primary" size="sm" disabled={savingMw} onClick={() => void persistMediaWarpSegment('cache')}>
                        {savingMw ? '保存中...' : '保存缓存与字幕设置'}
                      </KButton>
                    </div>
                  </div>
                </div>
              )}
            </div>
          )}

          {settingsTab === 'servers' && (
            <div className="space-y-4">
              <div className="soft-card divide-y divide-border/75 overflow-hidden">
                <div className="flex items-center justify-between px-5 py-3.5">
                  <span className="text-[15px] font-semibold text-foreground">媒体服务器</span>
                  <KButton variant="outline" size="sm" onClick={() => { setMsEditingId(null); setMsEditingHasKey(false); setMsEditingOrigHost(''); setMsDraft({ name: '', type: 'emby', host: 'http://127.0.0.1:8096', apiKey: '', autoRefresh: true }); setMsAddOpen(true) }}>
                    <IconPlus className="h-3.5 w-3.5" /> 添加服务器
                  </KButton>
                </div>
                {mediaServers.length === 0 ? (
                  <div className="px-5 py-8 text-center text-[13px] text-muted-foreground">暂未配置媒体服务器，点击右上角添加 Emby / Jellyfin / 飞牛影视 / Plex。</div>
                ) : mediaServers.map(ms => (
                  <div key={ms.id} className="flex flex-wrap items-center justify-between gap-3 px-5 py-3.5">
                    <div className="min-w-0">
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="text-[14px] font-medium text-foreground">{ms.name}</span>
                        <span className="rounded bg-muted px-1.5 py-0.5 text-[10.5px] font-medium text-muted-foreground">{MS_TYPE_LABEL[ms.type] || ms.type}</span>
                        {ms.status === 'online' ? <StatusText tone="success">已连接</StatusText> : ms.status === 'error' ? <StatusText tone="danger">连接异常</StatusText> : <StatusText tone="muted">待配置</StatusText>}
                        {ms.hasApiKey && <span className="text-[11px] text-muted-foreground">已配密钥</span>}
                      </div>
                      <div className="truncate font-mono text-[12px] text-muted-foreground">{ms.host}</div>
                    </div>
                    <div className="flex flex-wrap items-center gap-1.5">
                      <KButton
                        variant="outline"
                        size="sm"
                        onClick={() => {
                          setMsEditingId(ms.id)
                          setMsEditingHasKey(Boolean(ms.hasApiKey))
                          setMsEditingOrigHost(ms.host || '')
                          setMsDraft({ name: ms.name, type: ms.type, host: ms.host, apiKey: '', autoRefresh: ms.autoRefresh })
                          setMsAddOpen(true)
                        }}
                      >
                        编辑
                      </KButton>
                      <KButton
                        variant="outline"
                        size="sm"
                        disabled={testingMsId === ms.id}
                        onClick={async () => {
                          if (!backendOnline) { toast.success(`「${ms.name}」连接正常（离线演示模式）`); return }
                          setTestingMsId(ms.id)
                          try {
                            const res = await api.testMediaServer(ms.id)
                            if (res.ok) {
                              setMediaServers(p => p.map(x => (x.id === ms.id ? { ...x, status: 'online' } : x)))
                              toast.success(`「${ms.name}」连通正常，延时 ${res.latency}`)
                            } else {
                              setMediaServers(p => p.map(x => (x.id === ms.id ? { ...x, status: 'error' } : x)))
                              toast.warning(`「${ms.name}」连接失败：${res.error}`)
                            }
                          } catch (e: any) { toast.error(e.message) }
                          finally { setTestingMsId(null) }
                        }}
                      >
                        {testingMsId === ms.id ? '测试中...' : '测试'}
                      </KButton>
                      <KButton
                        variant="outline"
                        size="sm"
                        disabled={refreshingMsId === ms.id}
                        onClick={async () => {
                          if (!backendOnline) { toast.success(`已向「${ms.name}」发送刷新请求`); return }
                          setRefreshingMsId(ms.id)
                          try { await api.refreshMediaServer(ms.id, ''); toast.success(`已向「${ms.name}」发送刷新请求`) }
                          catch (e: any) { toast.error(e.message) }
                          finally { setRefreshingMsId(null) }
                        }}
                      >
                        {refreshingMsId === ms.id ? '刷新中...' : '刷新'}
                      </KButton>
                      <KButton variant="ghost" size="sm" className="destructive-text" disabled={savingSection === 'ms'} onClick={() => setConfirmState({
                        title: `移除媒体服务器「${ms.name}」`,
                        desc: '移除后关联任务将不再自动刷新该媒体服务器，确定继续吗？',
                        confirmText: '确认移除',
                        action: async () => {
                          if (!backendOnline) {
                            const next = mediaServersRef.current.filter(x => x.id !== ms.id)
                            mediaServersRef.current = next
                            setMediaServers(next)
                            toast.success(`已移除「${ms.name}」`)
                            return
                          }
                          const ok = await enqueueMediaServersOp(() => api.deleteMediaServer(ms.id), { syncMediaWarp: true })
                          if (!ok) return false
                          toast.success(`已移除「${ms.name}」`)
                        },
                      })}>移除</KButton>
                      <div className="flex items-center gap-1.5 pl-1 text-[12px] text-muted-foreground">
                        <span>自动刷新</span>
                        <KSwitch
                          checked={ms.autoRefresh}
                          disabled={togglingMsIds.includes(ms.id) || savingSection === 'ms'}
                          aria-label={`任务完成后自动刷新 ${ms.name}`}
                          onCheckedChange={async v => {
                          if (togglingMsIds.includes(ms.id) || savingSection === 'ms') return
                          if (!backendOnline) {
                            const next = mediaServersRef.current.map(x => (x.id === ms.id ? { ...x, autoRefresh: v } : x))
                            mediaServersRef.current = next
                            setMediaServers(next)
                            return
                          }
                          setTogglingMsIds(ids => [...ids, ms.id])
                          await enqueueMediaServersOp(() => api.upsertMediaServer({ ...ms, autoRefresh: v }))
                          setTogglingMsIds(ids => ids.filter(id => id !== ms.id))
                        }} />
                      </div>
                    </div>
                  </div>
                ))}
              </div>

              <div className="flex items-center justify-between gap-3 rounded-xl border border-border bg-subtle px-4 py-3 text-[12.5px] text-muted-foreground">
                <span>本地媒体库健康巡检（缺集 / 重片 / 失效 STRM / 未识别）位于「插件 → 健康巡检」。</span>
                <KButton
                  variant="outline"
                  size="sm"
                  onClick={() => { setRoute('plugins'); setPluginsTab('audit') }}
                >
                  前往巡检
                </KButton>
              </div>
            </div>
          )}

          {settingsTab === 'mcp' && (
            <div className="space-y-4">
              <div className="soft-card p-5">
                <div className="flex items-start justify-between gap-4">
                  <div>
                    <h2 className="text-[15.5px] font-semibold text-foreground">MCP 能力开放</h2>
                    <p className="mt-0.5 text-[12.5px] text-muted-foreground">
                      全部 {capabilitiesCount} 项系统能力向 Claude Desktop、Cursor 等外部 AI 客户端开放；通过客户端权限控制访问边界，所有关键变更记入操作记录并支持一键撤销。
                    </p>
                  </div>
                  <KSwitch
                    checked={mcpEnabled}
                    disabled={togglingMcp}
                    aria-label="启用或关闭 MCP 能力开放"
                    onCheckedChange={async v => {
                      if (togglingMcp) return
                      const prev = mcpEnabled
                      setTogglingMcp(true)
                      setMcpEnabled(v)
                      if (backendOnline) {
                        try {
                          const updated = await api.saveSettings({ mcpEnabled: v })
                          setSystemSettings(updated)
                        } catch (e: any) {
                          setMcpEnabled(prev)
                          toast.error(e.message)
                        }
                      }
                      setTogglingMcp(false)
                    }}
                  />
                </div>
                <div className="mt-4">
                  <KButton
                    variant="outline"
                    size="sm"
                    onClick={() => {
                      const next = !showCaps
                      setShowCaps(next)
                      if (next && backendOnline && mcpCaps.length === 0 && !capsLoading) {
                        loadMcpCaps()
                      }
                    }}
                  >
                    {showCaps ? '收起' : '查看'}已开放能力清单（{mcpCaps.length || capabilitiesCount} 项）
                  </KButton>
                  {showCaps && (
                    <div className="mt-3 grid max-h-64 grid-cols-1 gap-2 overflow-y-auto sm:grid-cols-2">
                      {capsLoading ? (
                        <div className="col-span-full rounded-lg border border-border bg-subtle px-3 py-4 text-center text-[12.5px] text-muted-foreground">
                          正在读取真实能力清单...
                        </div>
                      ) : capsError ? (
                        <div className="col-span-full flex flex-wrap items-center justify-center gap-3 rounded-lg border border-[hsl(var(--destructive)/0.35)] bg-[hsl(var(--destructive-soft))] px-3 py-3 text-[12.5px] destructive-text">
                          <span>读取能力清单失败：{capsError}</span>
                          <KButton variant="outline" size="sm" onClick={loadMcpCaps}>重新加载</KButton>
                        </div>
                      ) : mcpCaps.length > 0 ? mcpCaps.map(c => (
                        <div key={c.id} className="rounded-lg border border-border bg-subtle px-3 py-2">
                          <div className="flex items-center justify-between gap-2 text-[12px]">
                            <code className="font-mono font-medium text-foreground">{c.id}</code>
                            <span className="rounded bg-card px-1.5 py-0.5 text-[10.5px] text-muted-foreground">{PERM_LABEL[c.perm] || c.perm}</span>
                          </div>
                          <div className="mt-0.5 text-[11.5px] text-muted-foreground">{c.summary}</div>
                        </div>
                      )) : (
                        <div className="col-span-full rounded-lg border border-border bg-subtle px-3 py-4 text-center text-[12.5px] text-muted-foreground">
                          {backendOnline ? '暂无已加载的能力清单' : '离线预览态（连接后端后动态加载全部 MCP 工具）'}
                        </div>
                      )}
                    </div>
                  )}
                </div>
              </div>

              <div className="soft-card p-5">
                <div className="mb-3 flex flex-wrap items-center justify-between gap-3">
                  <div>
                    <h3 className="text-[15px] font-semibold text-foreground">快速接入外部客户端</h3>
                    <p className="text-[12.5px] text-muted-foreground">复制下方配置粘贴至客户端设置即可使用</p>
                  </div>
                  <KTabs
                    value={mcpMode}
                    onValueChange={setMcpMode}
                    items={[
                      { value: 'stdio', label: '本地命令' },
                      { value: 'http', label: '远程连接' },
                    ]}
                  />
                </div>
                <pre className="overflow-x-auto rounded-xl border border-border bg-subtle p-4 font-mono text-[12px] leading-relaxed text-foreground/85">
                  {mcpSnippet}
                </pre>
                <div className="mt-3 flex justify-end">
                  <KButton
                    variant="primary"
                    size="sm"
                    onClick={() => void copyText(mcpSnippet, '已复制 MCP 接入配置')}
                  >
                    <IconCopy className="h-3.5 w-3.5" /> 复制接入配置
                  </KButton>
                </div>
              </div>

              <div className="soft-card divide-y divide-border/75 overflow-hidden">
                <div className="flex items-center justify-between px-5 py-3.5">
                  <h3 className="text-[15px] font-semibold text-foreground">客户端访问密钥</h3>
                  <KButton variant="outline" size="sm" onClick={() => setMcpAddOpen(true)}>
                    <IconPlus className="h-3.5 w-3.5" /> 新增密钥
                  </KButton>
                </div>
                {mcpClients.length === 0 ? (
                  <div className="px-5 py-8 text-center text-[13px] text-muted-foreground">暂无外部客户端密钥，点击右上角创建后即可接入 Claude Desktop / Cursor。</div>
                ) : mcpClients.map(c => (
                  <div key={c.id} className="flex flex-wrap items-center justify-between gap-3 px-5 py-3.5">
                    <div className="min-w-0">
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="text-[14px] font-medium text-foreground">{c.name}</span>
                        <code className="font-mono text-[12px] text-muted-foreground">{c.mask}</code>
                      </div>
                      <div className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-1 text-[12px] text-muted-foreground num">
                        <span className="primary-text">{c.perms.map(p => PERM_LABEL[p]).join(' / ')}</span>
                        <span>最近 {c.lastUsed} · {c.calls} 次调用</span>
                      </div>
                    </div>
                    <div className="flex items-center gap-1.5">
                      <KButton variant="ghost" size="sm" onClick={() => { setRoute('logs'); setLogTab('audit') }}>
                        审计
                      </KButton>
                      <KButton
                        variant="ghost"
                        size="sm"
                        className="destructive-text"
                        onClick={() =>
                          setConfirmState({
                            title: `吊销密钥「${c.name}」`,
                            desc: '吊销后该客户端立即失去全部访问权限。',
                            confirmText: '确认吊销',
                            action: async () => {
                              if (backendOnline) {
                                try { await api.revokeMcpClient(c.id) } catch (e: any) { toast.error(e.message); return false }
                              }
                              setMcpClients(p => p.filter(x => x.id !== c.id))
                              toast.success('已吊销客户端密钥')
                            },
                          })
                        }
                      >
                        吊销
                      </KButton>
                    </div>
                  </div>
                ))}
              </div>
            </div>
          )}

          {settingsTab === 'general' && (
            <div className="space-y-4">
              <div className="soft-card space-y-4 p-5">
                <div className="flex flex-wrap items-start justify-between gap-3">
                  <div className="min-w-0">
                    <div className="flex flex-wrap items-center gap-2.5">
                      <h2 className="text-[15.5px] font-semibold text-foreground">全局网络代理</h2>
                      {(() => {
                        const savedProxy = String(systemSettings.proxyUrl ?? '').trim()
                        if (!savedProxy) return <StatusText tone="muted">直连模式</StatusText>
                        let hostLabel = ''
                        try {
                          hostLabel = new URL(savedProxy).host || ''
                        } catch {
                          hostLabel = ''
                        }
                        return (
                          <div className="flex min-w-0 items-center gap-2">
                            <StatusText tone="success">已启用</StatusText>
                            {hostLabel && (
                              <span className="max-w-[180px] truncate rounded-md bg-subtle px-1.5 py-0.5 font-mono text-[11.5px] text-muted-foreground" title={hostLabel}>
                                {hostLabel}
                              </span>
                            )}
                          </div>
                        )
                      })()}
                    </div>
                    <p className="mt-0.5 text-[12.5px] text-muted-foreground">
                      统一用于 TMDB / Bangumi 刮削、海报代理、资源搜索插件与通知推送；局域网与本机地址自动直连。
                    </p>
                  </div>
                  <KSwitch
                    aria-label="启用或停用全局网络代理"
                    checked={proxyEnabled}
                    onCheckedChange={v => {
                      setProxyEnabled(v)
                      setProxyTestRes(null)
                      if (v && !proxyUrlDraft.trim()) {
                        setProxyUrlDraft(DEFAULT_GLOBAL_PROXY_URL)
                      }
                    }}
                  />
                </div>

                <div className="space-y-1.5">
                  <label className="text-[12.5px] font-medium text-foreground/80">代理服务器地址</label>
                  <KInput
                    disabled={!proxyEnabled}
                    className="font-mono text-[13px]"
                    value={proxyUrlDraft}
                    onChange={e => {
                      setProxyUrlDraft(e.target.value)
                      if (proxyTestRes) setProxyTestRes(null)
                    }}
                    placeholder={DEFAULT_GLOBAL_PROXY_URL}
                  />
                  <p className="text-[11.5px] text-muted-foreground">
                    支持 http://、https://、socks5://、socks5h:// 协议，支持 user:pass@host:port 认证格式；关闭开关并保存后切换为直连模式。
                  </p>
                </div>

                {proxyTestRes && (
                  <div
                    className={cn(
                      'rounded-xl border px-3.5 py-2 text-[12px]',
                      proxyTestRes.ok
                        ? 'border-[hsl(var(--success)/0.3)] bg-[hsl(var(--success-soft))] success-text'
                        : proxyTestRes.tcpOk
                          ? 'border-[hsl(var(--warning)/0.3)] bg-[hsl(var(--warning-soft))] warning-text'
                          : 'border-[hsl(var(--destructive)/0.3)] bg-[hsl(var(--destructive-soft))] destructive-text',
                    )}
                  >
                    {proxyTestRes.text}
                  </div>
                )}

                <div className="flex flex-wrap items-center justify-between gap-2 border-t border-border/70 pt-3">
                  <div className="flex flex-wrap items-center gap-2">
                    <KButton
                      variant="outline"
                      size="sm"
                      onClick={() => {
                        setProxyEnabled(true)
                        setProxyUrlDraft(DEFAULT_GLOBAL_PROXY_URL)
                        setProxyTestRes(null)
                      }}
                    >
                      恢复默认
                    </KButton>
                    <KButton
                      variant="outline"
                      size="sm"
                      disabled={testingProxy || !proxyEnabled || !proxyUrlDraft.trim()}
                      onClick={async () => {
                        const target = proxyUrlDraft.trim()
                        if (!target) return
                        if (!/^(https?|socks5h?):\/\/\S+/i.test(target)) {
                          setProxyTestRes({ ok: false, tcpOk: false, text: '代理地址格式无效，请以 http://、https:// 或 socks5:// 开头' })
                          return
                        }
                        if (!backendOnline) {
                          setProxyTestRes({ ok: true, tcpOk: true, text: '离线预览态：格式校验通过' })
                          return
                        }
                        setTestingProxy(true)
                        setProxyTestRes(null)
                        try {
                          const res = await api.testGlobalProxy(target)
                          if (res.ok) {
                            setProxyTestRes({
                              ok: true,
                              tcpOk: true,
                              text: `${res.detail || '代理连接正常'}${res.latency ? `（耗时 ${res.latency}）` : ''}`,
                            })
                          } else {
                            setProxyTestRes({
                              ok: false,
                              tcpOk: Boolean(res.tcpOk),
                              text: res.error || '代理连通性测试失败',
                            })
                          }
                        } catch (e: any) {
                          setProxyTestRes({ ok: false, tcpOk: false, text: e?.message || '代理连通性测试失败' })
                        } finally {
                          setTestingProxy(false)
                        }
                      }}
                    >
                      {testingProxy ? '测试中...' : '测试连通'}
                    </KButton>
                  </div>
                  <KButton
                    variant="primary"
                    size="sm"
                    disabled={savingSection === 'proxy'}
                    onClick={async () => {
                      const nextProxy = proxyEnabled ? proxyUrlDraft.trim() : ''
                      if (proxyEnabled && !nextProxy) {
                        toast.error('启用代理时请填写代理服务器地址')
                        return
                      }
                      if (nextProxy && !/^(https?|socks5h?):\/\/\S+/i.test(nextProxy)) {
                        toast.error('代理地址格式无效，仅支持 http://、https://、socks5://、socks5h://')
                        return
                      }
                      const sentProxySnap = JSON.stringify(proxyDraftRef.current)
                      setSavingSection('proxy')
                      try {
                        let savedProxy = nextProxy
                        if (backendOnline) {
                          const saved = await api.saveSettings({ proxyUrl: nextProxy })
                          savedProxy = String(saved?.proxyUrl ?? nextProxy)
                          if (JSON.stringify(proxyDraftRef.current) === sentProxySnap) {
                            forceSyncSysSegRef.current.add('proxy')
                          }
                          setSystemSettings(saved)
                        } else {
                          forceSyncSysSegRef.current.add('proxy')
                          setSystemSettings({ ...systemSettings, proxyUrl: nextProxy })
                        }
                        setExtensions(prev =>
                          prev.map(ext =>
                            ext.id === 'ext_scrape'
                              ? { ...ext, fields: ext.fields.map(f => (f.k === 'proxyUrl' ? { ...f, val: savedProxy } : f)) }
                              : ext,
                          ),
                        )
                        toast.success(nextProxy ? '全局代理设置已保存' : '已切换为直连模式')
                      } catch (e: any) {
                        toast.error(e?.message || '保存代理设置失败')
                      } finally {
                        setSavingSection(null)
                      }
                    }}
                  >
                    {savingSection === 'proxy' ? '保存中...' : '保存代理设置'}
                  </KButton>
                </div>
              </div>

              <div className="soft-card space-y-4 p-5">
                <div>
                  <h2 className="text-[15.5px] font-semibold text-foreground">常规运行设置</h2>
                  <p className="mt-0.5 text-[12.5px] text-muted-foreground">管理全局调度开关、失败重试与并发限制。</p>
                </div>
                <div>
                  <SwitchRow
                    title="后台计划调度总开关"
                    desc="关闭后立即暂停全部定时任务，仍可手动触发"
                    checked={schedulerRunning}
                    disabled={togglingSched}
                    onCheckedChange={async v => {
                      if (togglingSched) return
                      const prev = schedulerRunning
                      setTogglingSched(true)
                      setSchedulerRunning(v)
                      if (backendOnline) {
                        try {
                          setSystemSettings(await api.saveSettings({ schedulerRunning: v }))
                          toast.success(v ? '已恢复后台计划调度' : '已暂停后台计划调度')
                        } catch (e: any) {
                          setSchedulerRunning(prev)
                          toast.error(e.message)
                        }
                      } else {
                        toast.success(v ? '已恢复后台计划调度' : '已暂停后台计划调度')
                      }
                      setTogglingSched(false)
                    }}
                  />
                  <SwitchRow
                    title="可复核自动清源总开关"
                    desc="控制延迟清理队列是否自动执行到期删除"
                    checked={globalCleanup}
                    disabled={togglingCleanup}
                    onCheckedChange={async v => {
                      if (togglingCleanup) return
                      const prev = globalCleanup
                      setTogglingCleanup(true)
                      setGlobalCleanup(v)
                      if (backendOnline) {
                        try {
                          const saved = await api.saveSettings({ globalCleanup: v })
                          forceSyncSysSegRef.current.add('cleanup')
                          setSystemSettings(saved)
                          toast.success(v ? '已启用可复核自动清源' : '已暂停自动清源')
                        } catch (e: any) {
                          setGlobalCleanup(prev)
                          toast.error(e.message)
                        }
                      } else {
                        forceSyncSysSegRef.current.add('cleanup')
                        setSystemSettings({ ...systemSettings, globalCleanup: v })
                        toast.success(v ? '已启用可复核自动清源' : '已暂停自动清源')
                      }
                      setTogglingCleanup(false)
                    }}
                  />
                </div>
                <div className="h-px bg-border" />
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                  <div className="space-y-1">
                    <label className="text-[12.5px] font-medium text-muted-foreground">失败自动重试 (0–10)</label>
                    <KInput type="number" min={0} max={10} value={maxRetries} onChange={e => setMaxRetries(e.target.value)} className="num" />
                  </div>
                  <div className="space-y-1">
                    <label className="text-[12.5px] font-medium text-muted-foreground">最大并发存储 (1–4)</label>
                    <KInput type="number" min={1} max={4} value={maxStorages} onChange={e => setMaxStorages(e.target.value)} className="num" />
                  </div>
                  <div className="space-y-1">
                    <label className="text-[12.5px] font-medium text-muted-foreground">最大并发任务</label>
                    <KInput type="number" min={1} max={12} value={maxTasks} onChange={e => setMaxTasks(e.target.value)} className="num" />
                  </div>
                </div>
                <div className="flex flex-wrap items-center justify-between gap-2 border-t border-border/70 pt-3">
                  <button
                    type="button"
                    onClick={() => { setRoute('plugins'); setPluginsTab('ext'); setOpenPluginId('ext_scrape') }}
                    className="rounded text-[12px] text-muted-foreground hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/45"
                  >
                    TMDB / Bangumi 密钥与刮削规则请在 <span className="primary-text underline-offset-2 hover:underline">插件 → 媒体刮削</span> 中配置
                  </button>
                  <KButton
                    variant="primary"
                    size="sm"
                    disabled={savingSection === 'general'}
                    onClick={async () => {
                      const patch = {
                        maxRetries: Math.max(0, Math.min(10, Number(maxRetries) || 0)),
                        maxStorages: Math.max(1, Math.min(4, Number(maxStorages) || 1)),
                        maxTasks: Math.max(1, Math.min(12, Number(maxTasks) || 1)),
                      }
                      const sentGeneralSnap = JSON.stringify(generalDraftRef.current)
                      setSavingSection('general')
                      try {
                        if (backendOnline) {
                          const saved = await api.saveSettings(patch)
                          if (JSON.stringify(generalDraftRef.current) === sentGeneralSnap) {
                            forceSyncSysSegRef.current.add('general')
                          }
                          setSystemSettings(saved)
                        } else {
                          const merged = { ...systemSettings, ...patch }
                          forceSyncSysSegRef.current.add('general')
                          setSystemSettings(merged)
                        }
                        toast.success('常规设置已保存')
                      } catch (e: any) {
                        toast.error(e.message)
                      } finally {
                        setSavingSection(null)
                      }
                    }}
                  >
                    {savingSection === 'general' ? '保存中...' : '保存常规设置'}
                  </KButton>
                </div>
              </div>

              <div className="soft-card space-y-5 p-6">
                <div>
                  <h2 className="text-[15.5px] font-semibold text-foreground">消息通知</h2>
                  <p className="mt-0.5 text-[12.5px] text-muted-foreground">
                    在到账、缺集、待确认或凭据异常时发送静默通知
                  </p>
                </div>
                <div className="grid grid-cols-1 gap-x-4 gap-y-5 sm:grid-cols-2">
                  <div className="space-y-1.5 sm:col-span-2">
                    <label className="text-[12.5px] font-medium text-foreground/80">Webhook 地址</label>
                    <KInput className="h-10 rounded-xl font-mono text-[13px]" value={notifyWebhookUrl} onChange={e => setNotifyWebhookUrl(e.target.value)} placeholder="https://api.day.app/... 或其他 JSON POST 地址" />
                  </div>
                  <div className="space-y-1.5">
                    <label className="text-[12.5px] font-medium text-foreground/80">Muse 推送地址</label>
                    <KInput className="h-10 rounded-xl font-mono text-[13px]" value={notifyMuseUrl} onChange={e => setNotifyMuseUrl(e.target.value)} placeholder="http://100.64.0.10:8788/api/push" />
                  </div>
                  <div className="space-y-1.5">
                    <label className="text-[12.5px] font-medium text-foreground/80">Muse 会话 ID</label>
                    <KInput className="h-10 rounded-xl font-mono text-[13px]" value={notifyMuseChatId} onChange={e => setNotifyMuseChatId(e.target.value)} placeholder="chat_id" />
                  </div>
                  <div className="space-y-1.5">
                    <label className="text-[12.5px] font-medium text-foreground/80">Telegram Bot 令牌</label>
                    <KInput
                      type="password"
                      className="h-10 rounded-xl"
                      value={notifyTgBotTokenDraft}
                      onChange={e => setNotifyTgBotTokenDraft(e.target.value)}
                      placeholder={hasNotifyTgToken ? '已配置，留空保持不变' : '可选，留空不启用'}
                    />
                  </div>
                  <div className="space-y-1.5">
                    <label className="text-[12.5px] font-medium text-foreground/80">Telegram 会话 ID</label>
                    <KInput className="h-10 rounded-xl font-mono text-[13px]" value={notifyTgChatId} onChange={e => setNotifyTgChatId(e.target.value)} placeholder="-100xxxxxxxxxx" />
                  </div>
                </div>
                <div className="flex justify-end border-t border-border/70 pt-4">
                  <KButton
                    variant="primary"
                    size="sm"
                    className="h-9 rounded-xl px-4"
                    disabled={savingSection === 'sub_notify'}
                    onClick={async () => {
                      const checkUrls: Array<[string, string]> = [
                        ['Webhook 地址', notifyWebhookUrl.trim()],
                        ['Muse 推送地址', notifyMuseUrl.trim()],
                      ]
                      for (const [label, val] of checkUrls) {
                        if (val && !/^https?:\/\/\S+/i.test(val)) {
                          toast.error(`${label} 格式无效，请填写以 http:// 或 https:// 开头的完整地址`)
                          return
                        }
                      }
                      const patch: Record<string, any> = {
                        notifyWebhookUrl: notifyWebhookUrl.trim(),
                        notifyMuseUrl: notifyMuseUrl.trim(),
                        notifyMuseChatId: notifyMuseChatId.trim(),
                        notifyTgChatId: notifyTgChatId.trim(),
                      }
                      if (notifyTgBotTokenDraft.trim()) patch.notifyTgBotToken = notifyTgBotTokenDraft.trim()
                      const sentNotifySnap = JSON.stringify(subNotifyDraftRef.current)
                      setSavingSection('sub_notify')
                      try {
                        if (backendOnline) {
                          const saved = await api.saveSettings(patch)
                          if (JSON.stringify(subNotifyDraftRef.current) === sentNotifySnap) {
                            forceSyncSysSegRef.current.add('sub_notify')
                          }
                          setSystemSettings(saved)
                        } else {
                          const merged = { ...systemSettings, ...patch }
                          forceSyncSysSegRef.current.add('sub_notify')
                          setSystemSettings(merged)
                        }
                        if (notifyTgBotTokenDraft.trim()) setHasNotifyTgToken(true)
                        setNotifyTgBotTokenDraft('')
                        toast.success('通知设置已保存')
                      } catch (e: any) {
                        toast.error(e.message)
                      } finally {
                        setSavingSection(null)
                      }
                    }}
                  >
                    {savingSection === 'sub_notify' ? '保存中...' : '保存通知设置'}
                  </KButton>
                </div>
              </div>
            </div>
          )}

          {settingsTab === 'subscription' && <SubSettingsPanel />}

          {settingsTab === 'webhook' && <WebhookSettingsPanel />}

          {settingsTab === 'backup' && (
            <div className="space-y-4">
              <div className="soft-card p-5">
                <div className="flex flex-wrap items-center justify-between gap-3">
                  <div>
                    <h2 className="text-[15.5px] font-semibold text-foreground">在线热备份与恢复</h2>
                    <p className="text-[12.5px] text-muted-foreground">随时创建带备注的配置与数据库快照，支持旧版配置无损迁移。</p>
                  </div>
                  <div className="flex gap-2">
                    <KButton
                      variant="outline"
                      size="sm"
                      onClick={async () => {
                        const reqId = ++migrateReqRef.current
                        setMigrateErr('')
                        setMigratePreview(null)
                        setMigrateOpen(true)
                        if (backendOnline) {
                          try {
                            const preview = await api.previewMigrate()
                            if (migrateReqRef.current !== reqId) return
                            setMigratePreview(preview)
                          } catch (e: any) {
                            if (migrateReqRef.current !== reqId) return
                            setMigrateErr(e.message || '未检测到可用的旧版配置目录')
                          }
                        }
                      }}
                    >
                      迁移旧版配置
                    </KButton>
                    <KButton
                      variant="primary"
                      size="sm"
                      disabled={savingSection === 'backup'}
                      onClick={async () => {
                        setSavingSection('backup')
                        try {
                          if (backendOnline) {
                            const snap = await api.createBackup('手动热快照')
                            setBackups(p => [snap, ...p])
                            toast.success('已创建并校验最新配置快照')
                          } else {
                            setBackups(p => [{ id: 'bk_' + Date.now(), time: '刚刚', ver: appVersion, size: '4.3 MB', note: '手动热快照', verified: true }, ...p])
                            toast.success('已创建并校验最新配置快照')
                          }
                        } catch (e: any) { toast.error(e.message) }
                        finally { setSavingSection(null) }
                      }}
                    >
                      <IconPlus className="h-3.5 w-3.5" /> {savingSection === 'backup' ? '备份中...' : '立即备份'}
                    </KButton>
                  </div>
                </div>
              </div>
              <div className="soft-card divide-y divide-border/75 overflow-hidden">
                {backups.length === 0 ? (
                  <div className="px-5 py-8 text-center text-[13px] text-muted-foreground">暂无快照记录，点击上方「立即备份」生成首个热快照。</div>
                ) : backups.map(b => (
                  <div key={b.id} className="flex flex-wrap items-center justify-between gap-4 px-5 py-3.5">
                    <div>
                      <div className="flex items-center gap-2.5">
                        <span className="text-[14px] font-medium text-foreground">{b.note}</span>
                        <StatusText tone={b.verified ? 'success' : 'warning'}>{b.verified ? '校验通过' : '待校验'}</StatusText>
                      </div>
                      <div className="mt-0.5 text-[12px] text-muted-foreground num">{b.time} · {b.ver} · {b.size}</div>
                    </div>
                    <div className="flex items-center gap-2">
                      <KButton
                        variant="outline"
                        size="sm"
                        disabled={verifyingBackupId === b.id}
                        onClick={async () => {
                          if (!backendOnline) { toast.success('备份完整性校验通过（预览态）'); return }
                          setVerifyingBackupId(b.id)
                          try {
                            const res = await api.verifyBackup(b.id)
                            setBackups(prev => prev.map(x => (x.id === b.id ? { ...x, verified: res.ok } : x)))
                            if (res.ok) toast.success(`校验通过（SHA-256: ${res.sha256.slice(0, 12)}...）`)
                            else toast.error('快照校验失败，文件可能已损坏')
                          } catch (e: any) { toast.error(`校验失败：${e.message}`) }
                          finally { setVerifyingBackupId(null) }
                        }}
                      >
                        {verifyingBackupId === b.id ? '校验中...' : '校验'}
                      </KButton>
                      <KButton
                        variant="dangerSoft"
                        size="sm"
                        onClick={() =>
                          setConfirmState({
                            title: '确认安全恢复快照',
                            desc: '将回滚配置与任务记录到该快照时刻（当前状态会自动另存恢复前安全快照）。',
                            confirmText: '确认恢复',
                            action: async () => {
                              if (!backendOnline) { toast.success('快照恢复完成（预览态）'); return }
                              try {
                                await api.restoreBackup(b.id)
                                try {
                                  sessionStorage.setItem('cirro_restore_return', JSON.stringify({ route: 'settings', settingsTab: 'backup' }))
                                } catch { /* ignore */ }
                                toast.success('快照恢复完成，正在重新加载...')
                                setTimeout(() => window.location.reload(), 600)
                              } catch (e: any) { toast.error(`恢复失败：${e.message}`); return false }
                            },
                          })
                        }
                      >
                        安全恢复
                      </KButton>
                      <KButton
                        variant="ghost"
                        size="sm"
                        className="destructive-text"
                        disabled={deletingBackupId === b.id}
                        onClick={() =>
                          setConfirmState({
                            title: '删除配置快照',
                            desc: `确定永久删除快照「${b.note}」（${b.time}）吗？此操作不可撤销。`,
                            confirmText: '确认删除',
                            action: async () => {
                              if (!backendOnline) {
                                setBackups(prev => prev.filter(x => x.id !== b.id))
                                toast.success('已删除快照（预览态）')
                                return
                              }
                              setDeletingBackupId(b.id)
                              try {
                                await api.deleteBackup(b.id)
                                setBackups(prev => prev.filter(x => x.id !== b.id))
                                toast.success('已删除快照')
                              } catch (e: any) {
                                toast.error(`删除失败：${e.message}`)
                                return false
                              } finally {
                                setDeletingBackupId(null)
                              }
                            },
                          })
                        }
                      >
                        {deletingBackupId === b.id ? '删除中...' : '删除'}
                      </KButton>
                    </div>
                  </div>
                ))}
              </div>
              <div className="soft-card space-y-3 p-5">
                <div>
                  <h3 className="text-[15px] font-semibold text-foreground">访问与安全</h3>
                  <p className="mt-0.5 text-[12.5px] text-muted-foreground">修改密码后其他已登录设备将自动下线，首次开启不会踢出当前会话。</p>
                </div>
                <SwitchRow title="管理端登录密码保护" desc="开启后访问控制台与接口均需先输入密码登录" checked={authEnabled} onCheckedChange={setAuthEnabled} />
                {authEnabled && (
                  <div className="flex flex-wrap items-center gap-2 rounded-lg border border-border bg-subtle p-3">
                    <KInput
                      type="password"
                      className="min-w-[180px] flex-1"
                      placeholder={hasAdminPass ? '已设置管理密码，留空保持不变' : '首次启用请设置管理密码'}
                      value={adminPassDraft}
                      onChange={e => setAdminPassDraft(e.target.value)}
                    />
                    <KButton
                      variant="primary"
                      size="sm"
                      disabled={savingSection === 'auth'}
                      onClick={async () => {
                        const pw = adminPassDraft.trim()
                        if (authEnabled && !hasAdminPass && !pw) {
                          toast.error('首次开启密码保护必须填写管理密码')
                          return
                        }
                        const patch = { authEnabled, ...(pw ? { adminPassword: pw } : {}) }
                        setSavingSection('auth')
                        try {
                          if (backendOnline) {
                            const saved = await api.saveSettings(patch)
                            forceSyncSysSegRef.current.add('auth')
                            setSystemSettings(saved)
                          } else {
                            forceSyncSysSegRef.current.add('auth')
                            setSystemSettings({ ...systemSettings, ...patch })
                          }
                          if (pw) setHasAdminPass(true)
                          setAdminPassDraft('')
                          toast.success('安全认证设置已保存')
                        } catch (e: any) {
                          toast.error(e.message)
                        } finally {
                          setSavingSection(null)
                        }
                      }}
                    >
                      {savingSection === 'auth' ? '保存中...' : '保存安全设置'}
                    </KButton>
                  </div>
                )}
                {!authEnabled && systemSettings.authEnabled && (
                  <div className="flex justify-end">
                    <KButton
                      variant="outline"
                      size="sm"
                      disabled={savingSection === 'auth'}
                      onClick={async () => {
                        setSavingSection('auth')
                        try {
                          if (backendOnline) {
                            const saved = await api.saveSettings({ authEnabled: false })
                            forceSyncSysSegRef.current.add('auth')
                            setSystemSettings(saved)
                          } else {
                            forceSyncSysSegRef.current.add('auth')
                            setSystemSettings({ ...systemSettings, authEnabled: false })
                          }
                          toast.success('已关闭管理端登录保护')
                        } catch (e: any) {
                          toast.error(e.message)
                        } finally {
                          setSavingSection(null)
                        }
                      }}
                    >
                      应用关闭密码保护
                    </KButton>
                  </div>
                )}
              </div>

              <div className="soft-card space-y-4 p-5">
                <div>
                  <h3 className="text-[15px] font-semibold text-foreground">外观与显示</h3>
                  <p className="mt-0.5 text-[12.5px] text-muted-foreground">偏好自动保存在当前浏览器中。</p>
                </div>
                <div>
                  <SwitchRow title="紧凑列表密度" checked={compact} onCheckedChange={setCompact} />
                </div>
                <div className="space-y-2 border-t border-border/70 pt-3">
                  <div className="text-[13px] font-medium text-muted-foreground">配色方案</div>
                  <div className="grid grid-cols-2 gap-2.5 sm:grid-cols-4">
                    {PALETTES.map(p => (
                      <button
                        key={p.id}
                        type="button"
                        onClick={() => setPalette(p.id)}
                        className={cn(
                          'flex items-center gap-2.5 rounded-xl border p-2.5 text-left transition-colors',
                          palette === p.id ? 'border-primary bg-primary-soft' : 'border-border bg-card hover:bg-subtle',
                        )}
                      >
                        <span
                          className="h-5 w-5 shrink-0 rounded-full border border-foreground/20 dark:border-white/35"
                          style={{ background: p.id === 'dark' ? 'linear-gradient(135deg, #334155 0%, #0F172A 100%)' : p.swatch }}
                        />
                        <div className="min-w-0">
                          <div className="text-[13px] font-medium text-foreground">{p.label}</div>
                          <div className="truncate text-[11.5px] text-muted-foreground">{p.desc}</div>
                        </div>
                      </button>
                    ))}
                  </div>
                </div>
              </div>

              <div className="soft-card space-y-3 p-5">
                <h3 className="text-[15px] font-semibold text-foreground">系统信息与诊断</h3>
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                  <div className="rounded-lg border border-border bg-subtle px-3 py-2 text-[12.5px]">
                    <div className="text-muted-foreground">当前版本</div>
                    <div className="font-mono text-foreground">{appVersion}</div>
                  </div>
                  <div className="rounded-lg border border-border bg-subtle px-3 py-2 text-[12.5px]">
                    <div className="text-muted-foreground">运行模式</div>
                    <div className="text-foreground">{backendOnline ? '后端服务运行正常' : '离线演示模式（未连接后端）'}</div>
                  </div>
                </div>
                <div className="flex items-center justify-between gap-3 rounded-lg border border-border bg-subtle px-3 py-2">
                  <code className="truncate font-mono text-[12px] text-foreground/85">{configPath}</code>
                  <KButton variant="outline" size="sm" onClick={() => void copyText(configPath, '已复制数据目录路径')}>
                    复制
                  </KButton>
                </div>
                <div className="flex justify-end">
                  <KButton
                    variant="outline"
                    disabled={exportingDiag}
                    onClick={() => {
                      if (exportingDiag) return
                      if (backendOnline) {
                        setExportingDiag(true)
                        void (async () => {
                          try {
                            const blob = await api.fetchBlob('/api/v2/diagnostics')
                            const url = URL.createObjectURL(blob)
                            const a = document.createElement('a')
                            a.href = url
                            a.download = `cirro-diagnostics-${new Date().toISOString().slice(0, 10)}.json`
                            document.body.appendChild(a)
                            a.click()
                            a.remove()
                            window.setTimeout(() => URL.revokeObjectURL(url), 1000)
                            toast.success('已导出脱敏诊断包')
                          } catch (e: any) {
                            toast.error(`导出失败：${e?.message || '请稍后重试'}`)
                          } finally {
                            setExportingDiag(false)
                          }
                        })()
                      } else {
                        toast.success('已导出脱敏诊断包（不含任何密钥与密码）')
                      }
                    }}
                  >
                    <IconDownload className="h-4 w-4" /> {exportingDiag ? '导出中...' : '导出脱敏诊断包'}
                  </KButton>
                </div>
              </div>
            </div>
          )}
        </div>
      </div>

      {/* Add MCP Client Modal */}
      <KDialog
        open={mcpAddOpen}
        onOpenChange={v => {
          setMcpAddOpen(v)
          if (!v) {
            setNewMcpName('')
            setNewMcpPerms(new Set(['read', 'run']))
          }
        }}
        title="新增外部 AI 访问密钥"
        className="!w-[min(450px,calc(100vw-24px))]"
        footer={
          <>
            <span />
            <div className="flex gap-2">
              <KButton variant="outline" onClick={() => { setMcpAddOpen(false); setNewMcpName(''); setNewMcpPerms(new Set(['read', 'run'])) }}>取消</KButton>
              <KButton
                variant="primary"
                disabled={savingSection === 'mcpAdd' || newMcpPerms.size === 0}
                onClick={async () => {
                  const nm = newMcpName.trim() || '新 AI 客户端'
                  const perms = [...newMcpPerms]
                  if (perms.length === 0) {
                    toast.error('请至少勾选 1 项权限')
                    return
                  }
                  setSavingSection('mcpAdd')
                  try {
                    if (backendOnline) {
                      const res = await api.createMcpClient(nm, perms)
                      setMcpClients(p => [res.client, ...p])
                      setNewMcpName('')
                      setMcpAddOpen(false)
                      setOneTimeKey({ name: nm, key: res.rawKey })
                      return
                    }
                    const raw = 'mcp_ck_' + Math.random().toString(16).slice(2, 10) + Math.random().toString(16).slice(2, 10)
                    setMcpClients(p => [
                      { id: 'mc_' + Date.now(), name: nm, mask: `${raw.slice(0, 10)}••••••${raw.slice(-4)}`, perms, lastUsed: '未使用', calls: 0 },
                      ...p,
                    ])
                    setNewMcpName('')
                    setMcpAddOpen(false)
                    setOneTimeKey({ name: nm, key: raw })
                  } catch (e: any) {
                    toast.error(e.message)
                  } finally {
                    setSavingSection(null)
                  }
                }}
              >
                {savingSection === 'mcpAdd' ? '生成中...' : '生成密钥'}
              </KButton>
            </div>
          </>
        }
      >
        <div className="space-y-4 p-5">
          <div className="space-y-1">
            <label className="text-[12.5px] font-medium text-muted-foreground">客户端名称</label>
            <KInput value={newMcpName} onChange={e => setNewMcpName(e.target.value)} placeholder="例如：ChatGPT 桌面端" />
          </div>
          <div className="space-y-1.5">
            <label className="text-[12.5px] font-medium text-muted-foreground">允许的操作范围</label>
            <div className="grid grid-cols-2 gap-2">
              {(['read', 'run', 'config', 'clean'] as const).map(k => (
                <label key={k} className="flex h-9 cursor-pointer items-center gap-2 rounded-lg border border-border bg-subtle px-3 text-[12.5px]">
                  <KCheckbox
                    checked={newMcpPerms.has(k)}
                    onCheckedChange={() =>
                      setNewMcpPerms(prev => {
                        const n = new Set(prev)
                        if (n.has(k)) n.delete(k)
                        else n.add(k)
                        return n
                      })
                    }
                  />
                  <span>{PERM_LABEL[k]}</span>
                </label>
              ))}
            </div>
          </div>
        </div>
      </KDialog>

      <KDialog
        open={Boolean(oneTimeKey)}
        onOpenChange={v => !v && setOneTimeKey(null)}
        title={`已为「${oneTimeKey?.name || ''}」生成密钥`}
        className="!w-[min(460px,calc(100vw-24px))]"
        footer={
          <>
            <span />
            <div className="flex gap-2">
              <KButton variant="outline" onClick={() => setOneTimeKey(null)}>关闭</KButton>
              <KButton
                variant="primary"
                onClick={() => void copyText(oneTimeKey?.key || '', '已复制完整密钥')}
              >
                复制密钥
              </KButton>
            </div>
          </>
        }
      >
        <div className="space-y-3 p-5">
          <p className="text-[12.5px] text-muted-foreground">完整密钥仅在创建时显示一次，请妥善保存。</p>
          <div className="rounded-lg border border-border bg-subtle p-3 font-mono text-[12.5px] break-all">{oneTimeKey?.key}</div>
        </div>
      </KDialog>

      <KDialog
        open={msAddOpen}
        onOpenChange={v => {
          if (!v && savingSection === 'ms') return
          setMsAddOpen(v)
        }}
        title={msEditingId ? '编辑媒体服务器' : '添加媒体服务器'}
        className="!w-[min(460px,calc(100vw-24px))]"
        footer={
          <>
            <span />
            <div className="flex gap-2">
              <KButton variant="outline" disabled={savingSection === 'ms'} onClick={() => setMsAddOpen(false)}>取消</KButton>
              <KButton
                variant="primary"
                disabled={savingSection === 'ms'}
                onClick={async () => {
                  const host = msDraft.host.trim()
                  if (!host) { toast.error('请填写服务器地址'); return }
                  if (!/^https?:\/\/\S+/i.test(host)) { toast.error('服务器地址须以 http:// 或 https:// 开头'); return }
                  const hostChanged = Boolean(msEditingId && msEditingHasKey && normalizeBaseUrl(host) !== normalizeBaseUrl(msEditingOrigHost))
                  if (hostChanged && !msDraft.apiKey.trim()) {
                    toast.error('修改服务器地址后需重新填写 API 密钥（安全策略禁止跨地址复用）')
                    return
                  }
                  const prevItem = msEditingId ? mediaServers.find(x => x.id === msEditingId) : null
                  const item = {
                    id: msEditingId || 'ms_' + Date.now(),
                    name: msDraft.name.trim() || (MS_TYPE_LABEL[msDraft.type] || msDraft.type.toUpperCase()),
                    type: msDraft.type,
                    host,
                    apiKey: msDraft.apiKey.trim(),
                    autoRefresh: msDraft.autoRefresh,
                    status: prevItem ? prevItem.status : ('idle' as const),
                  }
                  if (!backendOnline) {
                    const next = msEditingId
                      ? mediaServersRef.current.map(x => (x.id === msEditingId ? item : x))
                      : [...mediaServersRef.current, item]
                    mediaServersRef.current = next
                    setMediaServers(next)
                    setMsAddOpen(false)
                    toast.success(msEditingId ? `已保存媒体服务器「${item.name}」` : `已添加媒体服务器「${item.name}」`)
                    return
                  }
                  setSavingSection('ms')
                  try {
                    const ok = await enqueueMediaServersOp(
                      () => api.upsertMediaServer(item),
                      { syncMediaWarp: true },
                    )
                    if (!ok) return
                    setMsAddOpen(false)
                    toast.success(msEditingId ? `已保存媒体服务器「${item.name}」` : `已添加媒体服务器「${item.name}」`)
                  } finally {
                    setSavingSection(null)
                  }
                }}
              >
                {savingSection === 'ms' ? '保存中...' : '保存服务器'}
              </KButton>
            </div>
          </>
        }
      >
        <div className="min-h-0 flex-1 space-y-3 overflow-y-auto p-5">
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <div className="space-y-1">
              <label className="text-[12.5px] font-medium text-muted-foreground">名称</label>
              <KInput value={msDraft.name} onChange={e => setMsDraft(d => ({ ...d, name: e.target.value }))} placeholder="例如：客厅 Emby" />
            </div>
            <div className="space-y-1">
              <label className="text-[12.5px] font-medium text-muted-foreground">类型</label>
              <KSelect
                value={msDraft.type}
                onValueChange={v => {
                  setMsDraft(d => {
                    const isDefaultOrEmpty = !d.host.trim() || Object.values(DEFAULT_MS_HOST).includes(d.host.trim())
                    return { ...d, type: v, host: isDefaultOrEmpty ? (DEFAULT_MS_HOST[v] || d.host) : d.host }
                  })
                }}
                options={[
                  { value: 'emby', label: 'Emby' },
                  { value: 'jellyfin', label: 'Jellyfin' },
                  { value: 'fnos', label: '飞牛影视' },
                  { value: 'plex', label: 'Plex' },
                ]}
              />
            </div>
          </div>
          <div className="rounded-lg border border-border bg-subtle px-3 py-2 text-[12px] text-muted-foreground">
            {MS_TYPE_HINT[msDraft.type] || '填写服务地址与访问密钥用于测试连通与定向刷新。'}
          </div>
          <div className="space-y-1">
            <label className="text-[12.5px] font-medium text-muted-foreground">服务地址</label>
            <KInput className="font-mono text-[12px]" value={msDraft.host} onChange={e => setMsDraft(d => ({ ...d, host: e.target.value }))} placeholder="http://192.168.1.20:8096" />
          </div>
          <div className="space-y-1">
            <label className="text-[12.5px] font-medium text-muted-foreground">API 密钥 / 令牌（可选）</label>
            <KInput
              type="password"
              className="font-mono text-[12px]"
              value={msDraft.apiKey}
              onChange={e => setMsDraft(d => ({ ...d, apiKey: e.target.value }))}
              placeholder={
                msEditingId && msEditingHasKey && normalizeBaseUrl(msDraft.host) !== normalizeBaseUrl(msEditingOrigHost)
                  ? '修改地址后需重新填写密钥（安全策略禁止跨地址复用）'
                  : msEditingId && msEditingHasKey
                    ? '已配置，留空保持不变'
                    : '用于鉴权测试与触发定向刷新'
              }
            />
            {msEditingId && msEditingHasKey && normalizeBaseUrl(msDraft.host) !== normalizeBaseUrl(msEditingOrigHost) && !msDraft.apiKey.trim() && (
              <div className="rounded-lg border border-[hsl(var(--warning)/0.45)] bg-[hsl(var(--warning-soft))] px-2.5 py-1.5 text-[11.5px] warning-text">
                检测到服务器地址已变更，为防止凭据泄露，请重新填写 API 密钥后再保存。
              </div>
            )}
          </div>
          <SwitchRow title="任务完成后自动刷新" checked={msDraft.autoRefresh} onCheckedChange={v => setMsDraft(d => ({ ...d, autoRefresh: v }))} />
        </div>
      </KDialog>

      <KDialog
        open={migrateOpen}
        onOpenChange={v => {
          if (!v && migratingLegacy) return
          if (!v) migrateReqRef.current += 1
          setMigrateOpen(v)
        }}
        title="旧版配置无损迁移预览"
        className="!w-[min(460px,calc(100vw-24px))]"
        footer={
          <>
            <span />
            <div className="flex gap-2">
              <KButton variant="outline" disabled={migratingLegacy} onClick={() => setMigrateOpen(false)}>取消</KButton>
              <KButton
                variant="primary"
                disabled={migratingLegacy || (backendOnline && (Boolean(migrateErr) || !migratePreview))}
                onClick={async () => {
                  if (migratingLegacy) return
                  if (backendOnline) {
                    setMigratingLegacy(true)
                    try {
                      const rep = await api.applyMigrate()
                      toast.success(`已无损导入 ${rep.importedTasks ?? 0} 条任务、${rep.importedStorages ?? 0} 个存储，正在刷新...`)
                      setMigrateOpen(false)
                      setTimeout(() => window.location.reload(), 500)
                    } catch (e: any) { toast.error(e.message) }
                    finally { setMigratingLegacy(false) }
                    return
                  }
                  toast.success('旧版配置已无损导入（预览态）')
                  setMigrateOpen(false)
                }}
              >
                {migratingLegacy ? '导入中...' : '开始无损导入'}
              </KButton>
            </div>
          </>
        }
      >
        <div className="min-h-0 flex-1 space-y-2.5 overflow-y-auto p-5 text-[13px]">
          {migrateErr ? (
            <div className="rounded-xl border border-[hsl(var(--warning)/0.45)] bg-[hsl(var(--warning-soft))] px-3.5 py-3 text-[12.5px] warning-text">
              {migrateErr}
            </div>
          ) : backendOnline && !migratePreview ? (
            <div className="py-4 text-center text-muted-foreground">正在扫描旧版配置目录...</div>
          ) : (
            <>
              <p className="text-muted-foreground">不会修改任何旧版原始文件：</p>
              <div className="divide-y divide-border/70 rounded-xl border border-border bg-subtle">
                <div className="px-3.5 py-2.5">存储连接：将导入 {migratePreview?.importedStorages ?? 0} 个</div>
                <div className="px-3.5 py-2.5">任务配置：将导入 {migratePreview?.importedTasks ?? 0} 条</div>
                <div className="px-3.5 py-2.5 warning-text">待清理项：{migratePreview?.frozenCleanups ?? 0} 条旧版待删项将自动标为冻结复核</div>
                {(migratePreview?.skippedExisting ?? 0) > 0 && (
                  <div className="px-3.5 py-2.5 text-muted-foreground">跳过已存在项：{migratePreview?.skippedExisting} 项（幂等保护）</div>
                )}
              </div>
              {Array.isArray(migratePreview?.warnings) && migratePreview.warnings.length > 0 && (
                <div className="space-y-1 rounded-xl border border-[hsl(var(--warning)/0.45)] bg-[hsl(var(--warning-soft))] px-3.5 py-2.5 text-[12px] warning-text">
                  <div className="font-medium">迁移告警（{migratePreview.warnings.length}）</div>
                  {migratePreview.warnings.map((w, i) => (
                    <div key={i} className="leading-relaxed">• {w}</div>
                  ))}
                </div>
              )}
            </>
          )}
        </div>
      </KDialog>

      <ConfirmModal
        open={Boolean(confirmState)}
        title={confirmState?.title || ''}
        desc={confirmState?.desc || ''}
        confirmText={confirmState?.confirmText}
        danger
        onCancel={() => setConfirmState(null)}
        onConfirm={async () => {
          const res = await confirmState?.action()
          if (res !== false) setConfirmState(null)
        }}
      />
    </div>
  )
}
