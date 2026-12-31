import React, { useRef, useState } from 'react'
import { toast } from 'sonner'
import { api } from '@/lib/api'
import { maskUrlCredentials } from '@/lib/utils'
import type { ExtensionItem } from '@/data/store'
import {
  SEGMENT_LABEL,
  containsRedacted,
  formatNowTime,
  type AutoSaveSegment,
  type SettingsAutoSaveCoordinator,
} from './settingsAutoSaveTypes'

export function useAbsorbedPlugins({
  extensions,
  setExtensions,
  coordinator,
}: {
  extensions: ExtensionItem[]
  setExtensions: React.Dispatch<React.SetStateAction<ExtensionItem[]>>
  coordinator: SettingsAutoSaveCoordinator
}) {
  const {
    bootstrapped,
    mountedRef,
    inFlightCountRef,
    saveQueueRef,
    segmentErrorsRef,
    setAutoSaveState,
    clearSegmentError,
    setSegmentError,
    finishNoop,
  } = coordinator

  const delayExt = extensions.find(e => e.id === 'ext_delay')
  const scanExt = extensions.find(e => e.id === 'ext_scan')
  const fnosExt = extensions.find(e => e.id === 'ext_fnos')
  const extField = (ext: typeof delayExt, k: string, fallback: string) => {
    const f = ext?.fields.find(x => x.k === k)
    return f ? f.val : fallback
  }

  const [extDelayEnabled, setExtDelayEnabled] = useState(true)
  const [extDelayMinMs, setExtDelayMinMs] = useState('180')
  const [extDelayMaxMs, setExtDelayMaxMs] = useState('420')
  const [extScanEnabled, setExtScanEnabled] = useState(false)
  const [extScanMediaExts, setExtScanMediaExts] = useState('')
  const [extScanCopyExts, setExtScanCopyExts] = useState('')
  const [extScanMinMB, setExtScanMinMB] = useState('0')
  const [extScanMaxMB, setExtScanMaxMB] = useState('0')
  const [extScanIgnoreRegex, setExtScanIgnoreRegex] = useState('(^|/)@eaDir($|/)')
  const [extFnosEnabled, setExtFnosEnabled] = useState(true)
  const [extFnosDebounce, setExtFnosDebounce] = useState('8')
  const [extFnosHost, setExtFnosHost] = useState('')
  const [extFnosToken, setExtFnosToken] = useState('')
  const [hasRedactedFnosHost, setHasRedactedFnosHost] = useState(false)
  const extInitSetRef = useRef<Set<string>>(new Set())
  const absorbedSnapRef = useRef<Record<string, string>>({})
  const redactedFnosHostRef = useRef('')

  React.useEffect(() => {
    if (!bootstrapped) return
    if (delayExt && !extInitSetRef.current.has('ext_delay')) {
      extInitSetRef.current.add('ext_delay')
      const minMs = String(extField(delayExt, 'minMs', '180'))
      const maxMs = String(extField(delayExt, 'maxMs', '420'))
      setExtDelayEnabled(delayExt.enabled)
      setExtDelayMinMs(minMs)
      setExtDelayMaxMs(maxMs)
      absorbedSnapRef.current.ext_delay = JSON.stringify({ enabled: delayExt.enabled, minMs, maxMs })
    }
    if (scanExt && !extInitSetRef.current.has('ext_scan')) {
      extInitSetRef.current.add('ext_scan')
      const mediaExts = String(extField(scanExt, 'mediaExts', ''))
      const copyExts = String(extField(scanExt, 'copyExts', ''))
      const minSizeMB = String(extField(scanExt, 'minSizeMB', '0'))
      const maxSizeMB = String(extField(scanExt, 'maxSizeMB', '0'))
      const ignoreRegex = String(extField(scanExt, 'ignoreRegex', '(^|/)@eaDir($|/)'))
      setExtScanEnabled(scanExt.enabled)
      setExtScanMediaExts(mediaExts)
      setExtScanCopyExts(copyExts)
      setExtScanMinMB(minSizeMB)
      setExtScanMaxMB(maxSizeMB)
      setExtScanIgnoreRegex(ignoreRegex)
      absorbedSnapRef.current.ext_scan = JSON.stringify({ enabled: scanExt.enabled, mediaExts, copyExts, minSizeMB, maxSizeMB, ignoreRegex })
    }
    if (fnosExt && !extInitSetRef.current.has('ext_fnos')) {
      extInitSetRef.current.add('ext_fnos')
      const debounce = String(extField(fnosExt, 'debounce', '8'))
      const rawHost = String(extField(fnosExt, 'host', ''))
      const isRedacted = containsRedacted(rawHost)
      redactedFnosHostRef.current = isRedacted ? rawHost : ''
      setHasRedactedFnosHost(isRedacted)
      const host = isRedacted ? '' : rawHost
      setExtFnosEnabled(fnosExt.enabled)
      setExtFnosDebounce(debounce)
      setExtFnosHost(host)
      absorbedSnapRef.current.ext_fnos = JSON.stringify({ enabled: fnosExt.enabled, debounce, host, redactedHost: redactedFnosHostRef.current, token: '' })
    }
  }, [bootstrapped, delayExt, scanExt, fnosExt])

  const saveAbsorbedPlugin = (
    id: 'ext_delay' | 'ext_scan' | 'ext_fnos',
    enabled: boolean,
    cfg: Record<string, string | boolean>,
    label: string,
    onFailure?: () => void,
  ) => {
    const seg: AutoSaveSegment = id
    const revertToggle = (prevEnabled: boolean) => {
      if (id === 'ext_delay') setExtDelayEnabled(prevEnabled)
      else if (id === 'ext_scan') setExtScanEnabled(prevEnabled)
      else setExtFnosEnabled(prevEnabled)
    }
    const run = async () => {
      if (!extInitSetRef.current.has(id) || !bootstrapped) return
      const prevEnabled = (() => {
        try { return Boolean(JSON.parse(absorbedSnapRef.current[id] || '{}').enabled) } catch { return !enabled }
      })()
      const payload: Record<string, string | boolean> = { ...cfg }
      const sentToken = id === 'ext_fnos' ? String(payload.token ?? '').trim() : ''
      if (id === 'ext_fnos') {
        const rawHost = String(payload.host ?? '').trim()
        if (rawHost && (containsRedacted(rawHost) || !/^https?:\/\/\S+$/i.test(rawHost))) {
          onFailure?.()
          revertToggle(prevEnabled)
          setSegmentError(seg, '飞牛影视地址必须以 http:// 或 https:// 开头且不含脱敏占位符')
          return
        }
        if (!rawHost && redactedFnosHostRef.current) {
          payload.host = redactedFnosHostRef.current
        } else {
          payload.host = rawHost
        }
        const dbNum = Number(payload.debounce ?? 8)
        if (!Number.isFinite(dbNum) || dbNum < 0 || dbNum > 3600) {
          onFailure?.()
          revertToggle(prevEnabled)
          setSegmentError(seg, '飞牛刷新合并等待时间须在 0–3600 秒之间')
          return
        }
        payload.debounce = String(Math.round(dbNum))
        if (sentToken && containsRedacted(sentToken)) {
          onFailure?.()
          revertToggle(prevEnabled)
          setSegmentError(seg, '访问令牌不能包含脱敏占位符，请留空保留原令牌或重新输入')
          return
        }
        if (!sentToken) delete payload.token
        else payload.token = sentToken
      }
      const snap = JSON.stringify({
        enabled,
        ...(id === 'ext_fnos' ? { debounce: String(payload.debounce ?? ''), host: String(cfg.host ?? '').trim(), redactedHost: redactedFnosHostRef.current, token: String(cfg.token ?? '').trim() } : cfg),
      })
      if (snap === absorbedSnapRef.current[id]) { finishNoop(seg); return }
      if (id === 'ext_delay') {
        const mn = Number(cfg.minMs ?? 0)
        const mx = Number(cfg.maxMs ?? 0)
        if (!Number.isFinite(mn) || !Number.isFinite(mx) || mn < 0 || mx < mn) {
          revertToggle(prevEnabled)
          setSegmentError(seg, '请求延时须满足 0 ≤ 最小延时 ≤ 最大延时')
          return
        }
        payload.minMs = String(Math.round(mn))
        payload.maxMs = String(Math.round(mx))
      }
      if (id === 'ext_scan') {
        const mn = Number(cfg.minSizeMB ?? 0)
        const mx = Number(cfg.maxSizeMB ?? 0)
        if (!Number.isFinite(mn) || !Number.isFinite(mx) || mn < 0 || mx < 0 || (mx > 0 && mx < mn)) {
          revertToggle(prevEnabled)
          setSegmentError(seg, '文件大小上下限须为非负数，且上限不小于下限')
          return
        }
        if (String(cfg.ignoreRegex || '').trim()) {
          try { new RegExp(String(cfg.ignoreRegex).trim()) } catch {
            revertToggle(prevEnabled)
            setSegmentError(seg, '覆盖排除正则语法有误')
            return
          }
        }
      }
      if (id === 'ext_fnos') {
        const db = Number(cfg.debounce ?? 8)
        if (!Number.isFinite(db) || db < 0 || db > 3600) {
          onFailure?.()
          revertToggle(prevEnabled)
          setSegmentError(seg, '飞牛刷新合并等待时间须在 0–3600 秒之间')
          return
        }
      }
      inFlightCountRef.current += 1
      if (mountedRef.current) {
        setAutoSaveState({ status: 'saving', label: `正在自动保存 · ${label}...` })
      }
      try {
        await api.savePlugin(id, enabled, payload)
        let savedHostMasked = ''
        let clearedFnosHost = false
        if (id === 'ext_fnos') {
          const rawTypedHost = String(cfg.host ?? '').trim()
          if (rawTypedHost) {
            savedHostMasked = maskUrlCredentials(rawTypedHost)
            if (containsRedacted(savedHostMasked)) {
              redactedFnosHostRef.current = savedHostMasked
              clearedFnosHost = true
              if (mountedRef.current) {
                setHasRedactedFnosHost(true)
                setExtFnosHost(cur => (cur.trim() === rawTypedHost ? '' : cur))
              }
            } else {
              redactedFnosHostRef.current = ''
              if (mountedRef.current) setHasRedactedFnosHost(false)
            }
          } else if (redactedFnosHostRef.current) {
            savedHostMasked = redactedFnosHostRef.current
          }
        }
        absorbedSnapRef.current[id] = JSON.stringify({
          enabled,
          ...(id === 'ext_fnos' ? { debounce: String(payload.debounce ?? ''), host: clearedFnosHost ? '' : String(cfg.host ?? '').trim(), redactedHost: redactedFnosHostRef.current, token: '' } : cfg),
        })
        setExtensions(prev =>
          prev.map(x =>
            x.id === id
              ? {
                  ...x,
                  enabled,
                  fields: x.fields.map(f => {
                    if (f.k === 'token') return { ...f, val: '' }
                    if (id === 'ext_fnos' && f.k === 'host') return { ...f, val: savedHostMasked }
                    return Object.prototype.hasOwnProperty.call(payload, f.k) ? { ...f, val: payload[f.k] } : f
                  }),
                }
              : x,
          ),
        )
        if (id === 'ext_fnos' && sentToken) {
          setExtFnosToken(cur => (cur.trim() === sentToken ? '' : cur))
        }
        clearSegmentError(seg)
        if (mountedRef.current && inFlightCountRef.current <= 1) {
          const remaining = Object.keys(segmentErrorsRef.current)
          setAutoSaveState(
            remaining.length > 0
              ? { status: 'error', label: `${SEGMENT_LABEL[remaining[0] as AutoSaveSegment]}：${segmentErrorsRef.current[remaining[0] as AutoSaveSegment]}` }
              : { status: 'saved', label: `已自动保存 · ${label}`, time: formatNowTime() },
          )
        }
        toast.success(`已自动保存 · ${label} · ${formatNowTime()}`, { id: 'settings-autosave', duration: 2500 })
      } catch (e: unknown) {
        onFailure?.()
        revertToggle(prevEnabled)
        setSegmentError(seg, (e instanceof Error ? e.message : '') || `保存${label}失败`)
      } finally {
        inFlightCountRef.current = Math.max(0, inFlightCountRef.current - 1)
      }
    }
    saveQueueRef.current = saveQueueRef.current.then(run, run)
  }

  return {
    extDelayEnabled, setExtDelayEnabled,
    extDelayMinMs, setExtDelayMinMs,
    extDelayMaxMs, setExtDelayMaxMs,
    extScanEnabled, setExtScanEnabled,
    extScanMediaExts, setExtScanMediaExts,
    extScanCopyExts, setExtScanCopyExts,
    extScanMinMB, setExtScanMinMB,
    extScanMaxMB, setExtScanMaxMB,
    extScanIgnoreRegex, setExtScanIgnoreRegex,
    extFnosEnabled, setExtFnosEnabled,
    extFnosDebounce, setExtFnosDebounce,
    extFnosHost, setExtFnosHost,
    extFnosToken, setExtFnosToken,
    hasRedactedFnosHost,
    clearRedactedFnosHost: () => {
      const prevRedacted = redactedFnosHostRef.current
      if (!prevRedacted) return
      redactedFnosHostRef.current = ''
      setHasRedactedFnosHost(false)
      setExtFnosHost('')
      saveAbsorbedPlugin('ext_fnos', extFnosEnabled, { debounce: extFnosDebounce, host: '', token: extFnosToken }, '飞牛影视刷新', () => {
        redactedFnosHostRef.current = prevRedacted
        setHasRedactedFnosHost(true)
      })
    },
    saveAbsorbedPlugin,
  }
}
