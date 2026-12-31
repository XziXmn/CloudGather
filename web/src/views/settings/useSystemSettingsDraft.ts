import React, { useState } from 'react'
import { toast } from 'sonner'
import { api } from '@/lib/api'
import type { WebhookDraft } from './WebhookSettingsPanel'
import {
  SEGMENT_LABEL,
  containsRedacted,
  formatNowTime,
  type AutoSaveSegment,
  type SettingsAutoSaveCoordinator,
} from './settingsAutoSaveTypes'

type SysSeg = 'policy' | 'proxy' | 'general' | 'sub_notify' | 'webhook' | 'auth'

export function useSystemSettingsDraft({
  systemSettings,
  setSystemSettings,
  schedulerRunning,
  setSchedulerRunning,
  hasAdminPass,
  setHasAdminPass,
  setHasNotifyTgToken,
  coordinator,
}: {
  systemSettings: Record<string, any>
  setSystemSettings: React.Dispatch<React.SetStateAction<Record<string, any>>>
  schedulerRunning: boolean
  setSchedulerRunning: (v: boolean) => void
  hasAdminPass: boolean
  setHasAdminPass: (v: boolean) => void
  setHasNotifyTgToken: (v: boolean) => void
  coordinator: SettingsAutoSaveCoordinator
}) {
  const {
    bootstrapped,
    mountedRef,
    inFlightCountRef,
    segmentErrorsRef,
    pendingSegmentsRef,
    setAutoSaveState,
    clearSegmentError,
    setSegmentError,
    setSegmentPending,
    finishNoop,
  } = coordinator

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
  const [globalCleanup, setGlobalCleanup] = useState(Boolean(systemSettings.globalCleanup ?? true))
  const [schedulerRunningDraft, setSchedulerRunningDraft] = useState(Boolean(schedulerRunning))
  const [webhookDraft, setWebhookDraft] = useState<WebhookDraft>(() => ({
    cd2On: Boolean(systemSettings.cd2Enabled ?? false),
    cd2Mappings: Array.isArray(systemSettings.cd2Mappings) ? systemSettings.cd2Mappings : [],
    mpOn: Boolean(systemSettings.mpEnabled ?? false),
    mpMappings: Array.isArray(systemSettings.mpMappings) ? systemSettings.mpMappings : [],
    embyDelOn: Boolean(systemSettings.embyDeleteSync ?? false),
    embyPrefix: String(systemSettings.embyStrmPrefix || '/strm'),
    whDebounce: String(systemSettings.webhookDebounceSec ?? 2),
    whDelay: String(systemSettings.webhookDelaySec ?? 0),
  }))
  const [authEnabled, setAuthEnabled] = useState(Boolean(systemSettings.authEnabled))
  const [adminPassDraft, setAdminPassDraft] = useState('')
  const [maxRetries, setMaxRetries] = useState(String(systemSettings.maxRetries ?? 3))
  const [maxStorages, setMaxStorages] = useState(String(systemSettings.maxStorages ?? 2))
  const [maxTasks, setMaxTasks] = useState(String(systemSettings.maxTasks ?? 4))
  const [proxyEnabled, setProxyEnabled] = useState(Boolean(String(systemSettings.proxyUrl ?? '').trim()))
  const [proxyUrlDraft, setProxyUrlDraft] = useState(() => {
    const raw = String(systemSettings.proxyUrl ?? '')
    return containsRedacted(raw) ? '' : raw
  })
  const [hasRedactedProxy, setHasRedactedProxy] = useState(() => containsRedacted(String(systemSettings.proxyUrl ?? '')))
  const [hasRedactedWebhook, setHasRedactedWebhook] = useState(() => containsRedacted(String(systemSettings.notifyWebhookUrl ?? '')))
  const [hasRedactedMuse, setHasRedactedMuse] = useState(() => containsRedacted(String(systemSettings.notifyMuseUrl ?? '')))
  const hasRedactedWebhookRef = React.useRef(hasRedactedWebhook)
  hasRedactedWebhookRef.current = hasRedactedWebhook
  const hasRedactedMuseRef = React.useRef(hasRedactedMuse)
  hasRedactedMuseRef.current = hasRedactedMuse
  const [strmRootDir, setStrmRootDir] = useState(String(systemSettings.strmRootDir ?? '/strm'))
  const [mediaExtsText, setMediaExtsText] = useState((systemSettings.mediaExts || ['mkv', 'mp4', 'mov', 'avi', 'ts', 'm2ts', 'iso']).join(', '))
  const [mediaMinSizeMb, setMediaMinSizeMb] = useState(String(systemSettings.mediaMinSizeMb ?? 0))
  const [copyExtsText, setCopyExtsText] = useState((systemSettings.copyExts || ['srt', 'ass', 'ssa', 'vtt', 'jpg', 'jpeg', 'png', 'webp', 'nfo']).join(', '))
  const [urlEncodeGlobal, setUrlEncodeGlobal] = useState(Boolean(systemSettings.urlEncode ?? true))
  const [notifyWebhookUrl, setNotifyWebhookUrl] = useState(() => {
    const raw = String(systemSettings.notifyWebhookUrl ?? '')
    return containsRedacted(raw) ? '' : raw
  })
  const [notifyMuseUrl, setNotifyMuseUrl] = useState(() => {
    const raw = String(systemSettings.notifyMuseUrl ?? '')
    return containsRedacted(raw) ? '' : raw
  })
  const [notifyMuseChatId, setNotifyMuseChatId] = useState(String(systemSettings.notifyMuseChatId ?? ''))
  const [notifyTgBotTokenDraft, setNotifyTgBotTokenDraft] = useState('')
  const [notifyTgChatId, setNotifyTgChatId] = useState(String(systemSettings.notifyTgChatId ?? ''))

  const lastSyncedSysRef = React.useRef<Record<string, any> | null>(null)
  const forceSyncSysSegRef = React.useRef<Set<SysSeg | 'cleanup'>>(new Set())
  const systemSettingsRef = React.useRef(systemSettings)
  systemSettingsRef.current = systemSettings
  const hasAdminPassRef = React.useRef(hasAdminPass)
  hasAdminPassRef.current = hasAdminPass
  const schedulerRunningRef = React.useRef(schedulerRunning)
  schedulerRunningRef.current = schedulerRunning

  const authDraftRef = React.useRef({ authEnabled, adminPassDraft })
  const webhookDraftRef = React.useRef(webhookDraft)
  const generalDraftRef = React.useRef({ maxRetries, maxStorages, maxTasks, schedulerRunningDraft, globalCleanup })
  const proxyDraftRef = React.useRef({ proxyEnabled, proxyUrlDraft })
  const policyDraftRef = React.useRef({
    strmRootDir, mediaExtsText, mediaMinSizeMb, copyExtsText, urlEncodeGlobal,
    defScanConc, defSubConc, defDelayMs, defJitter, defIgnoreRegex,
    defBlockOnError, defBlockFlatConflict, defMaxDeletePct, defMinFileCount, defGraceRuns,
  })
  const subNotifyDraftRef = React.useRef({ notifyWebhookUrl, notifyMuseUrl, notifyMuseChatId, notifyTgChatId, notifyTgBotTokenDraft })

  const generalDraftView = React.useMemo(
    () => ({ maxRetries, maxStorages, maxTasks, schedulerRunningDraft, globalCleanup }),
    [maxRetries, maxStorages, maxTasks, schedulerRunningDraft, globalCleanup],
  )
  const proxyDraftView = React.useMemo(
    () => ({ proxyEnabled, proxyUrlDraft }),
    [proxyEnabled, proxyUrlDraft],
  )
  const policyDraftView = React.useMemo(() => ({
    strmRootDir, mediaExtsText, mediaMinSizeMb, copyExtsText, urlEncodeGlobal,
    defScanConc, defSubConc, defDelayMs, defJitter, defIgnoreRegex,
    defBlockOnError, defBlockFlatConflict, defMaxDeletePct, defMinFileCount, defGraceRuns,
  }), [
    strmRootDir, mediaExtsText, mediaMinSizeMb, copyExtsText, urlEncodeGlobal,
    defScanConc, defSubConc, defDelayMs, defJitter, defIgnoreRegex,
    defBlockOnError, defBlockFlatConflict, defMaxDeletePct, defMinFileCount, defGraceRuns,
  ])
  const subNotifyDraftView = React.useMemo(
    () => ({ notifyWebhookUrl, notifyMuseUrl, notifyMuseChatId, notifyTgChatId, notifyTgBotTokenDraft }),
    [notifyWebhookUrl, notifyMuseUrl, notifyMuseChatId, notifyTgChatId, notifyTgBotTokenDraft],
  )

  React.useEffect(() => { authDraftRef.current = { authEnabled, adminPassDraft } }, [authEnabled, adminPassDraft])
  React.useEffect(() => { webhookDraftRef.current = webhookDraft }, [webhookDraft])
  React.useEffect(() => { generalDraftRef.current = generalDraftView }, [generalDraftView])
  React.useEffect(() => { proxyDraftRef.current = proxyDraftView }, [proxyDraftView])
  React.useEffect(() => { policyDraftRef.current = policyDraftView }, [policyDraftView])
  React.useEffect(() => { subNotifyDraftRef.current = subNotifyDraftView }, [subNotifyDraftView])

  React.useEffect(() => {
    if (!bootstrapped) return
    const prev = lastSyncedSysRef.current
    const forceSegs = new Set(forceSyncSysSegRef.current)
    forceSyncSysSegRef.current.clear()
    const generalClean = forceSegs.has('general') || !prev || (
      generalDraftRef.current.maxRetries === String(prev.maxRetries ?? 3) &&
      generalDraftRef.current.maxStorages === String(prev.maxStorages ?? 2) &&
      generalDraftRef.current.maxTasks === String(prev.maxTasks ?? 4) &&
      generalDraftRef.current.schedulerRunningDraft === Boolean(prev.schedulerRunning ?? true)
    )
    const prevProxyRaw = String(prev?.proxyUrl ?? '')
    const prevProxyVisible = containsRedacted(prevProxyRaw) ? '' : prevProxyRaw
    const proxyClean = forceSegs.has('proxy') || !prev || (
      proxyDraftRef.current.proxyEnabled === Boolean(prevProxyRaw.trim()) &&
      proxyDraftRef.current.proxyUrlDraft === prevProxyVisible
    )
    const cleanupClean = forceSegs.has('cleanup') || !prev || (
      generalDraftRef.current.globalCleanup === Boolean(prev.globalCleanup ?? true)
    )
    const webhookClean = forceSegs.has('webhook') || !prev || (
      webhookDraftRef.current.cd2On === Boolean(prev.cd2Enabled ?? false) &&
      JSON.stringify(webhookDraftRef.current.cd2Mappings) === JSON.stringify(Array.isArray(prev.cd2Mappings) ? prev.cd2Mappings : []) &&
      webhookDraftRef.current.mpOn === Boolean(prev.mpEnabled ?? false) &&
      JSON.stringify(webhookDraftRef.current.mpMappings) === JSON.stringify(Array.isArray(prev.mpMappings) ? prev.mpMappings : []) &&
      webhookDraftRef.current.embyDelOn === Boolean(prev.embyDeleteSync ?? false) &&
      webhookDraftRef.current.embyPrefix === String(prev.embyStrmPrefix || '/strm') &&
      webhookDraftRef.current.whDebounce === String(prev.webhookDebounceSec ?? 2) &&
      webhookDraftRef.current.whDelay === String(prev.webhookDelaySec ?? 0)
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
    const prevWhRaw = String(prev?.notifyWebhookUrl ?? '')
    const prevMuseRaw = String(prev?.notifyMuseUrl ?? '')
    const subNotifyClean = forceSegs.has('sub_notify') || !prev || (
      subNotifyDraftRef.current.notifyWebhookUrl === (containsRedacted(prevWhRaw) ? '' : prevWhRaw) &&
      subNotifyDraftRef.current.notifyMuseUrl === (containsRedacted(prevMuseRaw) ? '' : prevMuseRaw) &&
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
      if (systemSettings.schedulerRunning !== undefined) {
        setSchedulerRunningDraft(Boolean(systemSettings.schedulerRunning))
      }
    }
    if (proxyClean) {
      const nextProxy = String(systemSettings.proxyUrl ?? '')
      const redacted = containsRedacted(nextProxy)
      setHasRedactedProxy(redacted)
      setProxyEnabled(Boolean(nextProxy.trim()))
      setProxyUrlDraft(redacted ? '' : nextProxy)
    }
    if (cleanupClean) {
      setGlobalCleanup(Boolean(systemSettings.globalCleanup ?? true))
    }
    if (webhookClean) {
      setWebhookDraft({
        cd2On: Boolean(systemSettings.cd2Enabled ?? false),
        cd2Mappings: Array.isArray(systemSettings.cd2Mappings) ? systemSettings.cd2Mappings : [],
        mpOn: Boolean(systemSettings.mpEnabled ?? false),
        mpMappings: Array.isArray(systemSettings.mpMappings) ? systemSettings.mpMappings : [],
        embyDelOn: Boolean(systemSettings.embyDeleteSync ?? false),
        embyPrefix: String(systemSettings.embyStrmPrefix || '/strm'),
        whDebounce: String(systemSettings.webhookDebounceSec ?? 2),
        whDelay: String(systemSettings.webhookDelaySec ?? 0),
      })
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
      const nextWh = String(systemSettings.notifyWebhookUrl ?? '')
      const whRed = containsRedacted(nextWh)
      hasRedactedWebhookRef.current = whRed
      setHasRedactedWebhook(whRed)
      setNotifyWebhookUrl(whRed ? '' : nextWh)
      const nextMuse = String(systemSettings.notifyMuseUrl ?? '')
      const museRed = containsRedacted(nextMuse)
      hasRedactedMuseRef.current = museRed
      setHasRedactedMuse(museRed)
      setNotifyMuseUrl(museRed ? '' : nextMuse)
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
      if (systemSettings.schedulerRunning !== undefined) {
        mergedPrev.schedulerRunning = systemSettings.schedulerRunning
      }
    }
    if (proxyClean) mergedPrev.proxyUrl = systemSettings.proxyUrl
    if (cleanupClean) mergedPrev.globalCleanup = systemSettings.globalCleanup
    if (webhookClean) {
      mergedPrev.cd2Enabled = systemSettings.cd2Enabled
      mergedPrev.cd2Mappings = systemSettings.cd2Mappings
      mergedPrev.mpEnabled = systemSettings.mpEnabled
      mergedPrev.mpMappings = systemSettings.mpMappings
      mergedPrev.embyDeleteSync = systemSettings.embyDeleteSync
      mergedPrev.embyStrmPrefix = systemSettings.embyStrmPrefix
      mergedPrev.webhookDebounceSec = systemSettings.webhookDebounceSec
      mergedPrev.webhookDelaySec = systemSettings.webhookDelaySec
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
    if (authClean) mergedPrev.authEnabled = systemSettings.authEnabled
    lastSyncedSysRef.current = mergedPrev
  }, [bootstrapped, systemSettings])

  const patchPolicyDraft = (patch: Partial<typeof policyDraftRef.current>) => {
    policyDraftRef.current = { ...policyDraftRef.current, ...patch }
    if (patch.strmRootDir !== undefined) setStrmRootDir(patch.strmRootDir)
    if (patch.mediaExtsText !== undefined) setMediaExtsText(patch.mediaExtsText)
    if (patch.mediaMinSizeMb !== undefined) setMediaMinSizeMb(patch.mediaMinSizeMb)
    if (patch.copyExtsText !== undefined) setCopyExtsText(patch.copyExtsText)
    if (patch.urlEncodeGlobal !== undefined) setUrlEncodeGlobal(patch.urlEncodeGlobal)
    if (patch.defScanConc !== undefined) setDefScanConc(patch.defScanConc)
    if (patch.defSubConc !== undefined) setDefSubConc(patch.defSubConc)
    if (patch.defDelayMs !== undefined) setDefDelayMs(patch.defDelayMs)
    if (patch.defJitter !== undefined) setDefJitter(patch.defJitter)
    if (patch.defIgnoreRegex !== undefined) setDefIgnoreRegex(patch.defIgnoreRegex)
    if (patch.defBlockOnError !== undefined) setDefBlockOnError(patch.defBlockOnError)
    if (patch.defBlockFlatConflict !== undefined) setDefBlockFlatConflict(patch.defBlockFlatConflict)
    if (patch.defMaxDeletePct !== undefined) setDefMaxDeletePct(patch.defMaxDeletePct)
    if (patch.defMinFileCount !== undefined) setDefMinFileCount(patch.defMinFileCount)
    if (patch.defGraceRuns !== undefined) setDefGraceRuns(patch.defGraceRuns)
  }

  const patchProxyDraft = (patch: Partial<typeof proxyDraftRef.current>) => {
    proxyDraftRef.current = { ...proxyDraftRef.current, ...patch }
    if (patch.proxyEnabled !== undefined) setProxyEnabled(patch.proxyEnabled)
    if (patch.proxyUrlDraft !== undefined) setProxyUrlDraft(patch.proxyUrlDraft)
  }

  const patchGeneralDraft = (patch: Partial<typeof generalDraftRef.current>) => {
    generalDraftRef.current = { ...generalDraftRef.current, ...patch }
    if (patch.maxRetries !== undefined) setMaxRetries(patch.maxRetries)
    if (patch.maxStorages !== undefined) setMaxStorages(patch.maxStorages)
    if (patch.maxTasks !== undefined) setMaxTasks(patch.maxTasks)
    if (patch.schedulerRunningDraft !== undefined) setSchedulerRunningDraft(patch.schedulerRunningDraft)
    if (patch.globalCleanup !== undefined) setGlobalCleanup(patch.globalCleanup)
  }

  const patchNotifyDraft = (patch: Partial<typeof subNotifyDraftRef.current>) => {
    subNotifyDraftRef.current = { ...subNotifyDraftRef.current, ...patch }
    if (patch.notifyWebhookUrl !== undefined) setNotifyWebhookUrl(patch.notifyWebhookUrl)
    if (patch.notifyMuseUrl !== undefined) setNotifyMuseUrl(patch.notifyMuseUrl)
    if (patch.notifyMuseChatId !== undefined) setNotifyMuseChatId(patch.notifyMuseChatId)
    if (patch.notifyTgChatId !== undefined) setNotifyTgChatId(patch.notifyTgChatId)
    if (patch.notifyTgBotTokenDraft !== undefined) setNotifyTgBotTokenDraft(patch.notifyTgBotTokenDraft)
  }

  const patchWebhookDraft = (patch: Partial<WebhookDraft>) => {
    const next = { ...webhookDraftRef.current, ...patch }
    webhookDraftRef.current = next
    setWebhookDraft(next)
  }

  const patchAuthDraft = (patch: Partial<{ authEnabled: boolean; adminPassDraft: string }>) => {
    authDraftRef.current = { ...authDraftRef.current, ...patch }
    if (patch.authEnabled !== undefined) setAuthEnabled(patch.authEnabled)
    if (patch.adminPassDraft !== undefined) setAdminPassDraft(patch.adminPassDraft)
  }

  const commitSysPatch = async (
    segment: SysSeg,
    sysPatch: Record<string, any>,
    afterCommit: (saved: Record<string, any>) => void,
  ) => {
    const segLabel = SEGMENT_LABEL[segment]
    inFlightCountRef.current += 1
    if (mountedRef.current) {
      setAutoSaveState({ status: 'saving', label: `正在自动保存 · ${segLabel}...` })
    }
    try {
      const saved = await api.saveSettings(sysPatch)
      systemSettingsRef.current = saved
      afterCommit(saved)
      setSystemSettings(saved)
      clearSegmentError(segment)
      pendingSegmentsRef.current.delete(segment)
      toast.success(`已自动保存${segLabel}`, { id: 'settings-autosave', duration: 2200 })
      if (mountedRef.current && inFlightCountRef.current <= 1) {
        const remaining = Object.keys(segmentErrorsRef.current)
        setAutoSaveState(
          remaining.length > 0
            ? { status: 'error', label: `${SEGMENT_LABEL[remaining[0] as AutoSaveSegment]}：${segmentErrorsRef.current[remaining[0] as AutoSaveSegment]}` }
            : { status: 'saved', label: `已自动保存 · ${segLabel}`, time: formatNowTime() },
        )
      }
    } catch (e: unknown) {
      setSegmentError(segment, (e instanceof Error ? e.message : '') || '自动保存失败')
    } finally {
      inFlightCountRef.current = Math.max(0, inFlightCountRef.current - 1)
    }
  }

  const commitSysSegment = async (segment: SysSeg) => {
    const sys = systemSettingsRef.current

    if (segment === 'policy') {
      const p = policyDraftRef.current
      const isDirty =
        p.strmRootDir !== String(sys.strmRootDir ?? '/strm') ||
        p.mediaExtsText !== (sys.mediaExts || ['mkv', 'mp4', 'mov', 'avi', 'ts', 'm2ts', 'iso']).join(', ') ||
        p.mediaMinSizeMb !== String(sys.mediaMinSizeMb ?? 0) ||
        p.copyExtsText !== (sys.copyExts || ['srt', 'ass', 'ssa', 'vtt', 'jpg', 'jpeg', 'png', 'webp', 'nfo']).join(', ') ||
        p.urlEncodeGlobal !== Boolean(sys.urlEncode ?? true) ||
        p.defScanConc !== String(sys.defaultScanConc ?? 3) ||
        p.defSubConc !== String(sys.defaultSubConc ?? 2) ||
        p.defDelayMs !== String(sys.defaultDelayMs ?? 300) ||
        p.defJitter !== Boolean(sys.defaultJitter ?? true) ||
        p.defIgnoreRegex !== String(sys.defaultIgnoreRegex ?? '(^|/)@eaDir($|/)') ||
        p.defBlockOnError !== Boolean(sys.defaultBlockOnError ?? true) ||
        p.defBlockFlatConflict !== Boolean(sys.defaultBlockFlatConflict ?? true) ||
        p.defMaxDeletePct !== String(sys.defaultMaxDeletePct ?? 30) ||
        p.defMinFileCount !== String(sys.defaultMinFileCount ?? 100) ||
        p.defGraceRuns !== String(sys.defaultGraceRuns ?? 3)
      if (!isDirty) { finishNoop(segment); return }
      const rx = p.defIgnoreRegex.trim()
      if (rx) {
        try { new RegExp(rx) } catch {
          setSegmentError('policy', '默认排除路径正则表达式语法有误')
          return
        }
      }
      const parseCSV = (s: string) => s.split(/[,，]/).map(x => x.trim().replace(/^\./, '')).filter(Boolean)
      const sentSnap = JSON.stringify(p)
      const clampInt = (raw: string, fallback: number, min: number, max: number) => {
        const n = Number(raw)
        if (!Number.isFinite(n)) return fallback
        return Math.max(min, Math.min(max, Math.round(n)))
      }
      await commitSysPatch(
        segment,
        {
          strmRootDir: p.strmRootDir.trim() || '/strm',
          mediaExts: parseCSV(p.mediaExtsText),
          mediaMinSizeMb: Math.max(0, Math.round(Number(p.mediaMinSizeMb) || 0)),
          copyExts: parseCSV(p.copyExtsText),
          urlEncode: p.urlEncodeGlobal,
          defaultScanConc: clampInt(p.defScanConc, 3, 1, 16),
          defaultSubConc: clampInt(p.defSubConc, 2, 1, 16),
          defaultDelayMs: clampInt(p.defDelayMs, 0, 0, 10000),
          defaultJitter: p.defJitter,
          defaultIgnoreRegex: rx,
          defaultBlockOnError: p.defBlockOnError,
          defaultBlockFlatConflict: p.defBlockFlatConflict,
          defaultMaxDeletePct: clampInt(p.defMaxDeletePct, 30, 1, 100),
          defaultMinFileCount: (() => {
            const n = Number(p.defMinFileCount)
            return Number.isFinite(n) && n >= 0 ? Math.floor(n) : 100
          })(),
          defaultGraceRuns: clampInt(p.defGraceRuns, 3, 1, 20),
        },
        () => {
          if (JSON.stringify(policyDraftRef.current) === sentSnap) forceSyncSysSegRef.current.add('policy')
        },
      )
      return
    }

    if (segment === 'proxy') {
      const p = proxyDraftRef.current
      const savedProxyStr = String(sys.proxyUrl ?? '')
      const savedRedacted = containsRedacted(savedProxyStr)
      const draftTrim = p.proxyUrlDraft.trim()
      if (containsRedacted(draftTrim)) {
        setSegmentError('proxy', '代理地址不能包含脱敏占位符，请输入完整地址')
        return
      }
      if (p.proxyEnabled && savedRedacted && !draftTrim) {
        finishNoop(segment)
        return
      }
      const isDirty =
        p.proxyEnabled !== Boolean(savedProxyStr.trim()) ||
        (!savedRedacted && draftTrim !== savedProxyStr) ||
        (savedRedacted && draftTrim !== '')
      if (!isDirty) { finishNoop(segment); return }
      const nextProxy = p.proxyEnabled ? draftTrim : ''
      if (p.proxyEnabled && !nextProxy) {
        setSegmentError('proxy', '启用代理时请填写代理服务器地址')
        return
      }
      if (nextProxy && !/^(https?|socks5h?):\/\/\S+/i.test(nextProxy)) {
        setSegmentError('proxy', '代理地址格式无效，仅支持 http://、https://、socks5://、socks5h://')
        return
      }
      const sentSnap = JSON.stringify(p)
      await commitSysPatch(segment, { proxyUrl: nextProxy }, saved => {
        if (mountedRef.current && JSON.stringify(proxyDraftRef.current) === sentSnap) forceSyncSysSegRef.current.add('proxy')
        const effProxy = String(saved?.proxyUrl ?? nextProxy)
        if (mountedRef.current) setHasRedactedProxy(containsRedacted(effProxy))
      })
      return
    }

    if (segment === 'general') {
      const g = generalDraftRef.current
      const savedScheduler = sys.schedulerRunning !== undefined ? Boolean(sys.schedulerRunning) : Boolean(schedulerRunningRef.current)
      const isDirty =
        g.schedulerRunningDraft !== savedScheduler ||
        g.globalCleanup !== Boolean(sys.globalCleanup ?? true) ||
        g.maxRetries !== String(sys.maxRetries ?? 3) ||
        g.maxStorages !== String(sys.maxStorages ?? 2) ||
        g.maxTasks !== String(sys.maxTasks ?? 4)
      if (!isDirty) { finishNoop(segment); return }
      const sysPatch: Record<string, any> = {
        maxRetries: Math.max(0, Math.min(10, Math.round(Number(g.maxRetries) || 0))),
        maxStorages: Math.max(1, Math.min(4, Math.round(Number(g.maxStorages) || 1))),
        maxTasks: Math.max(1, Math.min(12, Math.round(Number(g.maxTasks) || 1))),
      }
      let nextSchedulerVal: boolean | null = null
      let touchedCleanup = false
      if (g.schedulerRunningDraft !== savedScheduler) {
        sysPatch.schedulerRunning = g.schedulerRunningDraft
        nextSchedulerVal = g.schedulerRunningDraft
      }
      if (g.globalCleanup !== Boolean(sys.globalCleanup ?? true)) {
        sysPatch.globalCleanup = g.globalCleanup
        touchedCleanup = true
      }
      const sentSnap = JSON.stringify(g)
      await commitSysPatch(segment, sysPatch, () => {
        if (JSON.stringify(generalDraftRef.current) === sentSnap) forceSyncSysSegRef.current.add('general')
        if (touchedCleanup && generalDraftRef.current.globalCleanup === sysPatch.globalCleanup) {
          forceSyncSysSegRef.current.add('cleanup')
        }
        if (nextSchedulerVal !== null) {
          schedulerRunningRef.current = nextSchedulerVal
          setSchedulerRunning(nextSchedulerVal)
        }
      })
      return
    }

    if (segment === 'sub_notify') {
      const n = subNotifyDraftRef.current
      const whTrim = n.notifyWebhookUrl.trim()
      const museTrim = n.notifyMuseUrl.trim()
      if (containsRedacted(whTrim) || containsRedacted(museTrim)) {
        setSegmentError('sub_notify', '通知地址不能包含脱敏占位符，请留空保持不变或输入完整新地址')
        return
      }
      const savedWh = String(sys.notifyWebhookUrl ?? '')
      const savedMuse = String(sys.notifyMuseUrl ?? '')
      const whDirty = hasRedactedWebhookRef.current ? whTrim !== '' : whTrim !== savedWh
      const museDirty = hasRedactedMuseRef.current ? museTrim !== '' : museTrim !== savedMuse
      const isDirty =
        whDirty ||
        museDirty ||
        n.notifyMuseChatId !== String(sys.notifyMuseChatId ?? '') ||
        n.notifyTgChatId !== String(sys.notifyTgChatId ?? '') ||
        n.notifyTgBotTokenDraft.trim() !== ''
      if (!isDirty) { finishNoop(segment); return }
      const checkUrls: Array<[string, string]> = [
        ['Webhook 地址', whTrim],
        ['Muse 推送地址', museTrim],
      ]
      for (const [label, val] of checkUrls) {
        if (val && !/^https?:\/\/\S+/i.test(val)) {
          setSegmentError('sub_notify', `${label} 格式无效，请填写以 http:// 或 https:// 开头的完整地址`)
          return
        }
      }
      const sysPatch: Record<string, any> = {
        notifyMuseChatId: n.notifyMuseChatId.trim(),
        notifyTgChatId: n.notifyTgChatId.trim(),
      }
      if (!hasRedactedWebhookRef.current || whTrim !== '') {
        sysPatch.notifyWebhookUrl = whTrim
      }
      if (!hasRedactedMuseRef.current || museTrim !== '') {
        sysPatch.notifyMuseUrl = museTrim
      }
      const sentToken = n.notifyTgBotTokenDraft.trim()
      if (sentToken && containsRedacted(sentToken)) {
        setSegmentError('sub_notify', 'Bot Token 不能包含脱敏占位符，请留空保留原令牌或重新输入')
        return
      }
      if (sentToken) sysPatch.notifyTgBotToken = sentToken
      const sentSnap = JSON.stringify({
        notifyWebhookUrl: n.notifyWebhookUrl,
        notifyMuseUrl: n.notifyMuseUrl,
        notifyMuseChatId: n.notifyMuseChatId,
        notifyTgChatId: n.notifyTgChatId,
      })
      await commitSysPatch(segment, sysPatch, saved => {
        const cur = subNotifyDraftRef.current
        if (JSON.stringify({
          notifyWebhookUrl: cur.notifyWebhookUrl,
          notifyMuseUrl: cur.notifyMuseUrl,
          notifyMuseChatId: cur.notifyMuseChatId,
          notifyTgChatId: cur.notifyTgChatId,
        }) === sentSnap) {
          forceSyncSysSegRef.current.add('sub_notify')
        }
        if (mountedRef.current) {
          if (Object.prototype.hasOwnProperty.call(sysPatch, 'notifyWebhookUrl')) {
            const effWh = String(saved?.notifyWebhookUrl ?? whTrim)
            const rWh = containsRedacted(effWh)
            hasRedactedWebhookRef.current = rWh
            setHasRedactedWebhook(rWh)
            if (rWh && subNotifyDraftRef.current.notifyWebhookUrl.trim() === whTrim) patchNotifyDraft({ notifyWebhookUrl: '' })
          }
          if (Object.prototype.hasOwnProperty.call(sysPatch, 'notifyMuseUrl')) {
            const effMuse = String(saved?.notifyMuseUrl ?? museTrim)
            const rMuse = containsRedacted(effMuse)
            hasRedactedMuseRef.current = rMuse
            setHasRedactedMuse(rMuse)
            if (rMuse && subNotifyDraftRef.current.notifyMuseUrl.trim() === museTrim) patchNotifyDraft({ notifyMuseUrl: '' })
          }
        }
        if (sentToken) setHasNotifyTgToken(true)
        if (mountedRef.current && subNotifyDraftRef.current.notifyTgBotTokenDraft.trim() === sentToken) {
          patchNotifyDraft({ notifyTgBotTokenDraft: '' })
        }
      })
      return
    }

    if (segment === 'webhook') {
      const w = webhookDraftRef.current
      const isDirty =
        w.cd2On !== Boolean(sys.cd2Enabled ?? false) ||
        JSON.stringify(w.cd2Mappings) !== JSON.stringify(Array.isArray(sys.cd2Mappings) ? sys.cd2Mappings : []) ||
        w.mpOn !== Boolean(sys.mpEnabled ?? false) ||
        JSON.stringify(w.mpMappings) !== JSON.stringify(Array.isArray(sys.mpMappings) ? sys.mpMappings : []) ||
        w.embyDelOn !== Boolean(sys.embyDeleteSync ?? false) ||
        w.embyPrefix !== String(sys.embyStrmPrefix || '/strm') ||
        w.whDebounce !== String(sys.webhookDebounceSec ?? 2) ||
        w.whDelay !== String(sys.webhookDelaySec ?? 0)
      if (!isDirty) { finishNoop(segment); return }
      const embyPrefixTrim = w.embyPrefix.trim()
      if (w.embyDelOn && (!embyPrefixTrim || embyPrefixTrim === '/' || !embyPrefixTrim.startsWith('/') || embyPrefixTrim.includes('..'))) {
        patchWebhookDraft({ embyDelOn: Boolean(sys.embyDeleteSync ?? false) })
        setSegmentError('webhook', 'Emby STRM 根路径必须以 / 开头，且不能为根目录 / 或包含 ..')
        return
      }
      const cleanMappings = (rows: typeof w.cd2Mappings, label: string): { ok: true; list: typeof w.cd2Mappings } | { ok: false; err: string } => {
        const out: typeof w.cd2Mappings = []
        for (const r of rows) {
          const sp = String(r.serverPrefix || '').trim()
          const stp = String(r.storagePrefix || '').trim()
          const sid = String(r.storageId || '').trim()
          const hasTarget = (stp !== '' && stp !== '/') || sid !== ''
          if (!sp && !hasTarget) continue
          if (!sp && hasTarget) {
            return { ok: false, err: `${label}路径映射中存在未填写前缀地址的规则` }
          }
          out.push({ serverPrefix: sp, storageId: sid, storagePrefix: stp || '/' })
        }
        return { ok: true, list: out }
      }
      const cd2Res = cleanMappings(w.cd2Mappings, 'CloudDrive2 ')
      if (!cd2Res.ok) {
        setSegmentError('webhook', cd2Res.err)
        return
      }
      const mpRes = cleanMappings(w.mpMappings, 'MoviePilot ')
      if (!mpRes.ok) {
        setSegmentError('webhook', mpRes.err)
        return
      }
      const sentSnap = JSON.stringify(w)
      const hadDroppedRows = cd2Res.list.length !== w.cd2Mappings.length || mpRes.list.length !== w.mpMappings.length
      await commitSysPatch(
        segment,
        {
          cd2Enabled: w.cd2On,
          cd2Mappings: cd2Res.list,
          mpEnabled: w.mpOn,
          mpMappings: mpRes.list,
          embyDeleteSync: w.embyDelOn,
          embyStrmPrefix: embyPrefixTrim || '/strm',
          webhookDebounceSec: Math.max(0, Math.min(3600, Math.round(Number(w.whDebounce) || 0))),
          webhookDelaySec: Math.max(0, Math.min(3600, Math.round(Number(w.whDelay) || 0))),
        },
        () => {
          if (!hadDroppedRows && JSON.stringify(webhookDraftRef.current) === sentSnap) forceSyncSysSegRef.current.add('webhook')
        },
      )
      return
    }

    const a = authDraftRef.current
    const pw = a.adminPassDraft.trim()
    const isDirty = a.authEnabled !== Boolean(sys.authEnabled ?? false) || (a.authEnabled && pw !== '')
    if (!isDirty) { finishNoop(segment); return }
    if (a.authEnabled && !hasAdminPassRef.current && !pw) {
      setSegmentPending('auth', '请填写管理密码，离开输入框后自动开启')
      return
    }
    const sysPatch: Record<string, any> = { authEnabled: a.authEnabled }
    if (pw) sysPatch.adminPassword = pw
    const sentEnabled = a.authEnabled
    await commitSysPatch(segment, sysPatch, () => {
      if (authDraftRef.current.authEnabled === sentEnabled) forceSyncSysSegRef.current.add('auth')
      if (pw) {
        hasAdminPassRef.current = true
        setHasAdminPass(true)
      }
      if (mountedRef.current && authDraftRef.current.adminPassDraft.trim() === pw) {
        patchAuthDraft({ adminPassDraft: '' })
      }
    })
  }

  return {
    policyDraftView,
    generalDraftView,
    proxyDraftView,
    subNotifyDraftView,
    webhookDraft,
    authEnabled,
    adminPassDraft,
    hasRedactedProxy,
    hasRedactedWebhook,
    hasRedactedMuse,
    clearRedactedNotifyField: async (field: 'webhook' | 'muse') => {
      const run = async () => {
        if (!bootstrapped) return
        const patchKey = field === 'webhook' ? 'notifyWebhookUrl' : 'notifyMuseUrl'
        const label = field === 'webhook' ? 'Webhook 地址' : 'Muse 推送地址'
        try {
          const saved = await api.saveSettings({ [patchKey]: '' })
          systemSettingsRef.current = saved
          if (field === 'webhook') {
            hasRedactedWebhookRef.current = false
            if (mountedRef.current) {
              setHasRedactedWebhook(false)
              patchNotifyDraft({ notifyWebhookUrl: '' })
            }
          } else {
            hasRedactedMuseRef.current = false
            if (mountedRef.current) {
              setHasRedactedMuse(false)
              patchNotifyDraft({ notifyMuseUrl: '' })
            }
          }
          setSystemSettings(saved)
          clearSegmentError('sub_notify')
          toast.success(`已清空${label}`, { id: 'settings-autosave', duration: 2500 })
        } catch (e: unknown) {
          setSegmentError('sub_notify', (e instanceof Error ? e.message : '') || `清空${label}失败`)
        }
      }
      coordinator.saveQueueRef.current = coordinator.saveQueueRef.current.then(run, run)
      await coordinator.saveQueueRef.current
    },
    patchPolicyDraft,
    patchProxyDraft,
    patchGeneralDraft,
    patchNotifyDraft,
    patchWebhookDraft,
    patchAuthDraft,
    commitSysSegment,
  }
}
