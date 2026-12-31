import React, { useState } from 'react'
import { toast } from 'sonner'
import { api, type MediaWarpConfig, type MediaWarpStats, type ProxyInstance } from '@/lib/api'
import type { StorageConn } from '@/data/store'
import { DEFAULT_ASS_STYLE_LINES } from './MediaWarpSettingsPanel'
import {
  SEGMENT_LABEL,
  formatNowTime,
  normalizeProxyInstances,
  type AutoSaveSegment,
  type AutoSaveStatus,
  type SettingsAutoSaveCoordinator,
} from './settingsAutoSaveTypes'

type MwSeg = 'gateway' | 'proxy' | 'cache'

type MwDraftConfig = MediaWarpConfig & { proxyInstances: ProxyInstance[] }

interface MwLiveDraft {
  mwDraft: MwDraftConfig
  clientFilterText: string
  imgMemDraft: string
  imgDiskDraft: string
  subMemDraft: string
  subDiskDraft: string
  assStyleText: string
}

function getMwNormalizedSnap(segment: MwSeg, live: MwLiveDraft): string {
  const d = live.mwDraft
  if (segment === 'gateway') {
    return JSON.stringify({
      enabled: d.enabled,
      signEnabled: d.signEnabled,
      lanBypass: d.lanBypass,
      strmFinalUrl: Boolean(d.strmFinalUrl),
      baseUrl: d.baseUrl,
      baseUrlAuto: d.baseUrlAuto !== false,
      linkMode: d.linkMode,
      ttl: d.ttl,
    })
  }
  if (segment === 'proxy') {
    return JSON.stringify({
      proxyInstances: d.proxyInstances || [],
      disableTranscode: d.disableTranscode,
      forceDirectPlay: d.forceDirectPlay,
      prewarm: d.prewarm,
      infuseIsoFix: d.infuseIsoFix,
      pathMappings: d.pathMappings || [],
      clientFilterMode: d.clientFilterMode,
      clientFilterList: live.clientFilterText.split(/[,，]/).map(s => s.trim()).filter(Boolean),
    })
  }
  return JSON.stringify({
    cacheDir: d.cacheDir || '',
    imageCacheEnabled: d.imageCacheEnabled,
    imageCacheTtl: d.imageCacheTtl || '72h',
    imgMemDraft: live.imgMemDraft,
    imgDiskDraft: live.imgDiskDraft,
    imageDiskEnabled: d.imageDiskEnabled,
    imageOriginal: Boolean(d.imageOriginal),
    subtitleCacheEnabled: d.subtitleCacheEnabled,
    subtitleCacheTtl: d.subtitleCacheTtl || '2h',
    subMemDraft: live.subMemDraft,
    subDiskDraft: live.subDiskDraft,
    subtitleDiskEnabled: d.subtitleDiskEnabled,
    subtitleTranscodeEnabled: d.subtitleTranscodeEnabled,
    subtitleSrt2Ass: d.subtitleSrt2Ass,
    subtitleVtt2Ass: d.subtitleVtt2Ass,
    subtitleRewritePlaybackInfo: d.subtitleRewritePlaybackInfo,
    assStyleText: live.assStyleText,
  })
}

function savedToMwLive(saved: MediaWarpConfig): MwLiveDraft {
  return {
    mwDraft: { ...saved, proxyInstances: normalizeProxyInstances(saved) },
    clientFilterText: (saved.clientFilterList || []).map(s => s.trim()).filter(Boolean).join(', '),
    imgMemDraft: String(saved.imageMemMaxMb ?? 64),
    imgDiskDraft: String(saved.imageDiskMaxMb ?? 512),
    subMemDraft: String(saved.subtitleMemMaxMb ?? 16),
    subDiskDraft: String(saved.subtitleDiskMaxMb ?? 128),
    assStyleText: (saved.subtitleAssStyle?.length ? saved.subtitleAssStyle : DEFAULT_ASS_STYLE_LINES).join('\n'),
  }
}

function isMwSegmentDirty(segment: MwSeg, live: MwLiveDraft, saved: MediaWarpConfig): boolean {
  return getMwNormalizedSnap(segment, live) !== getMwNormalizedSnap(segment, savedToMwLive(saved))
}

export function useMediaWarpDraft({
  mediaWarp,
  setMediaWarp,
  setMediaWarpStats,
  serverSampleUrl,
  setServerSampleUrl,
  storagesRef,
  autoSaveStatus,
  coordinator,
}: {
  mediaWarp: MediaWarpConfig
  setMediaWarp: React.Dispatch<React.SetStateAction<MediaWarpConfig>>
  setMediaWarpStats: React.Dispatch<React.SetStateAction<MediaWarpStats>>
  serverSampleUrl: string
  setServerSampleUrl: React.Dispatch<React.SetStateAction<string>>
  storagesRef: React.MutableRefObject<StorageConn[]>
  autoSaveStatus: AutoSaveStatus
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

  const [mwDraft, setMwDraft] = useState<MwDraftConfig>(() => ({ ...mediaWarp, proxyInstances: normalizeProxyInstances(mediaWarp) }))
  const [clientFilterText, setClientFilterText] = useState((mediaWarp.clientFilterList || []).join(', '))
  const [imgMemDraft, setImgMemDraft] = useState(String(mediaWarp.imageMemMaxMb ?? 64))
  const [imgDiskDraft, setImgDiskDraft] = useState(String(mediaWarp.imageDiskMaxMb ?? 512))
  const [subMemDraft, setSubMemDraft] = useState(String(mediaWarp.subtitleMemMaxMb ?? 16))
  const [subDiskDraft, setSubDiskDraft] = useState(String(mediaWarp.subtitleDiskMaxMb ?? 128))
  const [assStyleText, setAssStyleText] = useState((mediaWarp.subtitleAssStyle?.length ? mediaWarp.subtitleAssStyle : DEFAULT_ASS_STYLE_LINES).join('\n'))

  const mediaWarpRef = React.useRef(mediaWarp)
  mediaWarpRef.current = mediaWarp
  const mwLiveDraftRef = React.useRef<MwLiveDraft>({ mwDraft, clientFilterText, imgMemDraft, imgDiskDraft, subMemDraft, subDiskDraft, assStyleText })
  mwLiveDraftRef.current = { mwDraft, clientFilterText, imgMemDraft, imgDiskDraft, subMemDraft, subDiskDraft, assStyleText }

  const lastSyncedMwRef = React.useRef<MediaWarpConfig | null>(bootstrapped ? mediaWarp : null)
  const forceSyncSegRef = React.useRef<Set<MwSeg>>(new Set())

  const prevMediaWarpRef = React.useRef<MediaWarpConfig | null>(bootstrapped ? mediaWarp : null)
  React.useEffect(() => {
    if (!bootstrapped) return
    if (prevMediaWarpRef.current === mediaWarp && lastSyncedMwRef.current !== null) return
    prevMediaWarpRef.current = mediaWarp
    const prevBase = lastSyncedMwRef.current
    const forceSegs = new Set(forceSyncSegRef.current)
    forceSyncSegRef.current.clear()
    const syncGateway = prevBase === null || forceSegs.has('gateway') || !isMwSegmentDirty('gateway', mwLiveDraftRef.current, prevBase)
    const syncProxy = prevBase === null || forceSegs.has('proxy') || !isMwSegmentDirty('proxy', mwLiveDraftRef.current, prevBase)
    const syncCache = prevBase === null || forceSegs.has('cache') || !isMwSegmentDirty('cache', mwLiveDraftRef.current, prevBase)
    if (!syncGateway && !syncProxy && !syncCache) return
    const nextBase: MediaWarpConfig = { ...(prevBase || mediaWarp) }
    if (syncGateway) {
      nextBase.enabled = mediaWarp.enabled
      nextBase.signEnabled = mediaWarp.signEnabled
      nextBase.lanBypass = mediaWarp.lanBypass
      nextBase.strmFinalUrl = mediaWarp.strmFinalUrl
      nextBase.baseUrl = mediaWarp.baseUrl
      nextBase.baseUrlAuto = mediaWarp.baseUrlAuto
      nextBase.linkMode = mediaWarp.linkMode
      nextBase.ttl = mediaWarp.ttl
    }
    if (syncProxy) {
      nextBase.proxyEnabled = mediaWarp.proxyEnabled
      nextBase.proxyBind = mediaWarp.proxyBind
      nextBase.proxyPort = mediaWarp.proxyPort
      nextBase.proxyUpstream = mediaWarp.proxyUpstream
      nextBase.proxyInstances = mediaWarp.proxyInstances
      nextBase.disableTranscode = mediaWarp.disableTranscode
      nextBase.forceDirectPlay = mediaWarp.forceDirectPlay
      nextBase.prewarm = mediaWarp.prewarm
      nextBase.infuseIsoFix = mediaWarp.infuseIsoFix
      nextBase.pathMappings = mediaWarp.pathMappings
      nextBase.clientFilterMode = mediaWarp.clientFilterMode
      nextBase.clientFilterList = mediaWarp.clientFilterList
    }
    if (syncCache) {
      nextBase.cacheDir = mediaWarp.cacheDir
      nextBase.imageCacheEnabled = mediaWarp.imageCacheEnabled
      nextBase.imageCacheTtl = mediaWarp.imageCacheTtl
      nextBase.imageMemMaxMb = mediaWarp.imageMemMaxMb
      nextBase.imageDiskEnabled = mediaWarp.imageDiskEnabled
      nextBase.imageDiskMaxMb = mediaWarp.imageDiskMaxMb
      nextBase.imageOriginal = mediaWarp.imageOriginal
      nextBase.subtitleCacheEnabled = mediaWarp.subtitleCacheEnabled
      nextBase.subtitleCacheTtl = mediaWarp.subtitleCacheTtl
      nextBase.subtitleMemMaxMb = mediaWarp.subtitleMemMaxMb
      nextBase.subtitleDiskEnabled = mediaWarp.subtitleDiskEnabled
      nextBase.subtitleDiskMaxMb = mediaWarp.subtitleDiskMaxMb
      nextBase.subtitleTranscodeEnabled = mediaWarp.subtitleTranscodeEnabled
      nextBase.subtitleSrt2Ass = mediaWarp.subtitleSrt2Ass
      nextBase.subtitleVtt2Ass = mediaWarp.subtitleVtt2Ass
      nextBase.subtitleRewritePlaybackInfo = mediaWarp.subtitleRewritePlaybackInfo
      nextBase.subtitleAssStyle = mediaWarp.subtitleAssStyle
    }
    lastSyncedMwRef.current = nextBase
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
  }, [bootstrapped, mediaWarp])

  const detectedOrigin =
    typeof window !== 'undefined' && /^https?:\/\//i.test(window.location.origin)
      ? window.location.origin.replace(/\/$/, '')
      : 'http://127.0.0.1:8086'

  const gatewayDirty =
    mwDraft.enabled !== mediaWarp.enabled ||
    mwDraft.signEnabled !== mediaWarp.signEnabled ||
    mwDraft.lanBypass !== mediaWarp.lanBypass ||
    Boolean(mwDraft.strmFinalUrl) !== Boolean(mediaWarp.strmFinalUrl) ||
    mwDraft.baseUrl !== (mediaWarp.baseUrl || '') ||
    (mwDraft.baseUrlAuto !== false) !== (mediaWarp.baseUrlAuto !== false) ||
    mwDraft.linkMode !== mediaWarp.linkMode ||
    mwDraft.ttl !== mediaWarp.ttl
  const sampleUrl = (() => {
    if (serverSampleUrl && !gatewayDirty && autoSaveStatus !== 'saving') return serverSampleUrl
    const base = (mwDraft.baseUrl.trim() || detectedOrigin).replace(/\/$/, '')
    const path = mwDraft.linkMode === 'fileid' ? '/play/id/pan123/89421740' : '/play/path/openlist/movies/Dune.Part.Two.mkv'
    if (!mwDraft.signEnabled) return base + path
    return `${base}${path}?exp=自动计算&sig=保存后生成`
  })()

  const patchMwLive = (updater: (prev: MwDraftConfig) => MwDraftConfig) => {
    const next = updater(mwLiveDraftRef.current.mwDraft)
    mwLiveDraftRef.current = { ...mwLiveDraftRef.current, mwDraft: next }
    setMwDraft(next)
  }

  const setClientFilterLive = (val: string) => {
    mwLiveDraftRef.current = { ...mwLiveDraftRef.current, clientFilterText: val }
    setClientFilterText(val)
  }

  const setCacheTextLive = (patch: Partial<Pick<MwLiveDraft, 'imgMemDraft' | 'imgDiskDraft' | 'subMemDraft' | 'subDiskDraft' | 'assStyleText'>>) => {
    mwLiveDraftRef.current = { ...mwLiveDraftRef.current, ...patch }
    if (patch.imgMemDraft !== undefined) setImgMemDraft(patch.imgMemDraft)
    if (patch.imgDiskDraft !== undefined) setImgDiskDraft(patch.imgDiskDraft)
    if (patch.subMemDraft !== undefined) setSubMemDraft(patch.subMemDraft)
    if (patch.subDiskDraft !== undefined) setSubDiskDraft(patch.subDiskDraft)
    if (patch.assStyleText !== undefined) setAssStyleText(patch.assStyleText)
  }

  const commitMwPatch = async (segment: 'mw_gateway' | 'mw_proxy' | 'mw_cache', mwSeg: MwSeg, mwPatch: Partial<MediaWarpConfig>, sentSnap: string) => {
    const segLabel = SEGMENT_LABEL[segment]
    inFlightCountRef.current += 1
    if (mountedRef.current) {
      setAutoSaveState({ status: 'saving', label: `正在自动保存 · ${segLabel}...` })
    }
    try {
      const res = await api.saveMediaWarp(mwPatch)
      mediaWarpRef.current = res.settings
      if (mountedRef.current && getMwNormalizedSnap(mwSeg, mwLiveDraftRef.current) === sentSnap) {
        forceSyncSegRef.current.add(mwSeg)
        if (mwSeg === 'proxy' && Array.isArray(res.settings?.clientFilterList)) {
          setClientFilterLive(res.settings.clientFilterList.join(', '))
        }
        if (mwSeg === 'cache') {
          setCacheTextLive({
            imgMemDraft: String(res.settings?.imageMemMaxMb ?? 64),
            imgDiskDraft: String(res.settings?.imageDiskMaxMb ?? 512),
            subMemDraft: String(res.settings?.subtitleMemMaxMb ?? 16),
            subDiskDraft: String(res.settings?.subtitleDiskMaxMb ?? 128),
            assStyleText: (res.settings?.subtitleAssStyle?.length ? res.settings.subtitleAssStyle : DEFAULT_ASS_STYLE_LINES).join('\n'),
          })
        }
      }
      setMediaWarp(res.settings)
      setMediaWarpStats(res.stats)
      setServerSampleUrl(res.sampleUrl)
      clearSegmentError(segment)
      pendingSegmentsRef.current.delete(segment)
      if (res.warning) {
        toast.warning(`已自动保存，但部分反代启动告警：${res.warning}`, { id: 'settings-autosave', duration: 5000 })
      } else {
        toast.success(`已自动保存${segLabel}`, { id: 'settings-autosave', duration: 2200 })
      }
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

  const commitMwSegment = async (segment: 'mw_gateway' | 'mw_proxy' | 'mw_cache') => {
    const mw = mediaWarpRef.current
    const live = mwLiveDraftRef.current
    const d = live.mwDraft

    if (segment === 'mw_gateway') {
      if (!isMwSegmentDirty('gateway', live, mw)) { finishNoop(segment); return }
      const rawBase = d.baseUrl.trim()
      if (rawBase !== '' && !/^https?:\/\/\S+$/i.test(rawBase)) {
        setSegmentError('mw_gateway', '对外服务地址必须以 http:// 或 https:// 开头')
        return
      }
      const normRaw = rawBase.replace(/\/$/, '')
      const savedNorm = (mw.baseUrl || '').trim().replace(/\/$/, '')
      const nextAuto =
        rawBase === ''
          ? true
          : d.baseUrlAuto !== false && (normRaw === detectedOrigin || (savedNorm !== '' && normRaw === savedNorm))
      await commitMwPatch(segment, 'gateway', {
        enabled: d.enabled,
        signEnabled: d.signEnabled,
        lanBypass: d.lanBypass,
        strmFinalUrl: Boolean(d.strmFinalUrl),
        baseUrl: rawBase === '' ? '' : normRaw,
        baseUrlAuto: nextAuto,
        linkMode: d.linkMode,
        ttl: d.ttl,
      }, getMwNormalizedSnap('gateway', live))
      return
    }

    if (segment === 'mw_proxy') {
      if (!isMwSegmentDirty('proxy', live, mw)) { finishNoop(segment); return }
      const cleanedFilterList = live.clientFilterText.split(/[,，]/).map(s => s.trim()).filter(Boolean)
      const instances = (d.proxyInstances || []).map(pi => ({
        ...pi,
        name: (pi.name || '').trim() || '播放反代',
        bind: pi.bind || '0.0.0.0',
        port: Number(pi.port),
        upstream: (pi.upstream || '').trim(),
      }))
      const usedPorts = new Set<number>()
      for (const pi of instances) {
        if (!pi.enabled && (!Number.isFinite(pi.port) || pi.port === 0)) continue
        if (!Number.isInteger(pi.port) || pi.port < 1 || pi.port > 65535) {
          setSegmentError('mw_proxy', `反代实例「${pi.name}」的监听端口必须在 1–65535 之间`)
          return
        }
        if (pi.enabled) {
          if (usedPorts.has(pi.port)) {
            setSegmentError('mw_proxy', `端口 ${pi.port} 存在冲突，请为不同播放器反代分配独立端口`)
            return
          }
          usedPorts.add(pi.port)
          if (!pi.upstream || !/^https?:\/\/\S+$/i.test(pi.upstream)) {
            setSegmentError('mw_proxy', `请为启用的反代实例「${pi.name}」填写合法的 http:// 或 https:// 目标服务器地址`)
            return
          }
        }
      }
      const anyEnabled = instances.some(pi => pi.enabled)
      if (anyEnabled) {
        const validStorageIds = new Set(storagesRef.current.map(s => s.id))
        for (const pm of d.pathMappings || []) {
          if (!String(pm.serverPrefix || '').trim()) {
            setSegmentError('mw_proxy', '路径映射的「服务器路径前缀」不能为空')
            return
          }
          if (!pm.storageId || !validStorageIds.has(pm.storageId)) {
            setSegmentPending('mw_proxy', '请为路径映射选择有效目标存储后自动保存')
            return
          }
        }
        if (d.clientFilterMode === 'whitelist' && cleanedFilterList.length === 0) {
          setSegmentPending('mw_proxy', '仅白名单模式请填写允许的播放器标识，离开输入框后自动保存')
          return
        }
      }
      const firstActive = instances.find(pi => pi.enabled) || instances[0]
      await commitMwPatch(segment, 'proxy', {
        proxyInstances: instances,
        proxyEnabled: anyEnabled,
        proxyBind: firstActive?.bind || '0.0.0.0',
        proxyPort: firstActive?.port || 8097,
        proxyUpstream: firstActive?.upstream || '',
        disableTranscode: d.disableTranscode,
        forceDirectPlay: d.forceDirectPlay,
        prewarm: d.prewarm,
        infuseIsoFix: d.infuseIsoFix,
        pathMappings: d.pathMappings || [],
        clientFilterMode: d.clientFilterMode,
        clientFilterList: cleanedFilterList,
      }, getMwNormalizedSnap('proxy', live))
      return
    }

    if (!isMwSegmentDirty('cache', live, mw)) { finishNoop(segment); return }
    const parseCacheLimit = (raw: string, label: string, max: number): number | null => {
      const trimmed = raw.trim()
      const n = trimmed === '' ? 0 : Number(trimmed)
      if (!Number.isFinite(n) || !Number.isInteger(n) || n < 0 || n > max) {
        setSegmentError('mw_cache', `${label}须为 0–${max} 之间的整数（MB）`)
        return null
      }
      return n
    }
    const imgMem = parseCacheLimit(live.imgMemDraft, '图片内存缓存上限', 1024)
    if (imgMem === null) return
    const imgDisk = parseCacheLimit(live.imgDiskDraft, '图片硬盘缓存上限', 20480)
    if (imgDisk === null) return
    const subMem = parseCacheLimit(live.subMemDraft, '字幕内存缓存上限', 1024)
    if (subMem === null) return
    const subDisk = parseCacheLimit(live.subDiskDraft, '字幕硬盘缓存上限', 20480)
    if (subDisk === null) return
    const styleLines = live.assStyleText.split(/\r?\n/).map(s => s.trim()).filter(Boolean)
    if (d.subtitleTranscodeEnabled) {
      const hasFormat = styleLines.some(l => /^Format:/i.test(l))
      const hasDefault = styleLines.some(l => /^Style:\s*Default\s*,/i.test(l))
      if (!hasFormat || !hasDefault) {
        setSegmentError('mw_cache', 'ASS 样式至少需要包含 Format: 行和 Style: Default, 行（可点「恢复默认样式」）')
        return
      }
    }
    await commitMwPatch(segment, 'cache', {
      cacheDir: (d.cacheDir || '').trim(),
      imageCacheEnabled: d.imageCacheEnabled,
      imageCacheTtl: d.imageCacheTtl || '72h',
      imageMemMaxMb: imgMem,
      imageDiskMaxMb: imgDisk,
      imageDiskEnabled: d.imageDiskEnabled,
      imageOriginal: Boolean(d.imageOriginal),
      subtitleCacheEnabled: d.subtitleCacheEnabled,
      subtitleCacheTtl: d.subtitleCacheTtl || '2h',
      subtitleMemMaxMb: subMem,
      subtitleDiskMaxMb: subDisk,
      subtitleDiskEnabled: d.subtitleDiskEnabled,
      subtitleTranscodeEnabled: d.subtitleTranscodeEnabled,
      subtitleSrt2Ass: d.subtitleSrt2Ass,
      subtitleVtt2Ass: d.subtitleVtt2Ass,
      subtitleRewritePlaybackInfo: d.subtitleRewritePlaybackInfo,
      subtitleAssStyle: styleLines.length > 0 ? styleLines : DEFAULT_ASS_STYLE_LINES,
    }, getMwNormalizedSnap('cache', live))
  }

  return {
    mwDraft,
    detectedOrigin,
    sampleUrl,
    clientFilterText,
    imgMemDraft,
    imgDiskDraft,
    subMemDraft,
    subDiskDraft,
    assStyleText,
    patchMwLive,
    setClientFilterLive,
    setCacheTextLive,
    commitMwSegment,
  }
}
