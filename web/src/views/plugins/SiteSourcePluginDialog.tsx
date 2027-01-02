import React, { useEffect, useRef, useState } from 'react'
import { toast } from 'sonner'
import { IconEye, IconEyeOff, IconSearch } from '@/components/icons/AppIcons'
import { api, type SubscriptionCandidateItem } from '@/lib/api'
import { cn, copyText, hasRedactedValue, maskUrlCredentials } from '@/lib/utils'
import {
  KButton,
  KDialog,
  KInput,
  KSwitch,
  SwitchRow,
} from '@/components/kit/KitPrimitives'
import { KIND_LABEL, getCandidateSharer, parseLockedPointsMeta } from '@/views/subscriptions/constants'

import type { ExtensionItem } from '@/data/store'

type PluginEntry = ExtensionItem

const FIELD_CLS = 'h-10 rounded-xl'

const MASK_PASS = '••••••••••••'

function isSecretField(key: string): boolean {
  const k = key.toLowerCase()
  return k === 'password' || k === 'cookie' || k.includes('token') || k.includes('secret')
}

function buildLocalCookiePreview(raw: string): string {
  const s = raw.trim()
  if (!s) return ''
  let count = 0
  let firstKey = ''
  for (const part of s.split(';')) {
    const idx = part.indexOf('=')
    if (idx <= 0) continue
    const k = part.slice(0, idx).trim()
    if (!k) continue
    count++
    if (!firstKey) firstKey = k.slice(0, 24)
  }
  if (count === 0) return '••••••'
  return firstKey ? `${firstKey}=••••••（共 ${count} 项）` : `••••••（共 ${count} 项）`
}

export interface SecretHints {
  hasPassword?: boolean
  hasCookie?: boolean
  cookiePreview?: string
  lastCheckinDate?: string
  lastCheckinMsg?: string
  lastCheckinBalance?: number
}

export function SiteSourcePluginDialog({
  open,
  onOpenChange,
  plugin,
  onSaved,
}: {
  open: boolean
  onOpenChange: (v: boolean) => void
  plugin: PluginEntry | null
  onSaved: (nextEnabled: boolean, cleanedFields: PluginEntry['fields'], secretHints?: SecretHints) => void
}) {
  const [draft, setDraft] = useState<PluginEntry | null>(null)
  const baselineRef = useRef<string>('')
  const initialBaseUrlRef = useRef<string>('')
  const redactedUrlsRef = useRef<Record<string, string>>({})
  const testReqRef = useRef(0)
  const busyRef = useRef(false)
  const mountedRef = useRef(true)
  const [redactedFlags, setRedactedFlags] = useState<Record<string, boolean>>({})

  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
      testReqRef.current += 1
    }
  }, [])
  const [savedSecretHints, setSavedSecretHints] = useState<SecretHints>({})
  const [secretDirty, setSecretDirty] = useState<Record<string, boolean>>({})
  const [secretRevealed, setSecretRevealed] = useState<Record<string, boolean>>({})
  const [secretLoading, setSecretLoading] = useState<Record<string, boolean>>({})
  const [secretCleared, setSecretCleared] = useState<Record<string, boolean>>({})
  const [secretEditingMask, setSecretEditingMask] = useState<Record<string, boolean>>({})
  const [saving, setSaving] = useState(false)
  const [loggingIn, setLoggingIn] = useState(false)
  const [checkingIn, setCheckingIn] = useState(false)
  const [solvingCF, setSolvingCF] = useState(false)
  const [checkinMeta, setCheckinMeta] = useState<{ date?: string; msg?: string; balance?: number }>({})
  const [testKw, setTestKw] = useState('')
  const [testing, setTesting] = useState(false)
  const [testErr, setTestErr] = useState('')
  const [testMeta, setTestMeta] = useState<{ count: number; durationMs: number } | null>(null)
  const [testResults, setTestResults] = useState<SubscriptionCandidateItem[]>([])
  const [unlockingPanId, setUnlockingPanId] = useState('')

  useEffect(() => {
    testReqRef.current += 1
    setTesting(false)
    if (!open || !plugin) {
      setDraft(null)
      return
    }
    const cloned: PluginEntry = JSON.parse(JSON.stringify(plugin))
    const redMap: Record<string, string> = {}
    const redFlags: Record<string, boolean> = {}
    let initBase = ''
    cloned.fields = cloned.fields.map(f => {
      if (isSecretField(f.k)) return { ...f, val: '' }
      if ((f.k === 'baseUrl' || f.k === 'proxyUrl' || f.k === 'cfSolverUrl') && typeof f.val === 'string' && hasRedactedValue(f.val)) {
        redMap[f.k] = f.val
        redFlags[f.k] = true
        if (f.k === 'baseUrl') initBase = f.val.trim()
        return { ...f, val: '' }
      }
      if (f.k === 'baseUrl') initBase = String(f.val ?? '').trim()
      return f
    })
    redactedUrlsRef.current = redMap
    setRedactedFlags(redFlags)
    setDraft(cloned)
    initialBaseUrlRef.current = initBase
    baselineRef.current = JSON.stringify({ enabled: cloned.enabled, fields: cloned.fields.map(f => [f.k, f.val]), redacted: Object.keys(redactedUrlsRef.current).sort() })
    setSavedSecretHints({
      hasPassword: Boolean(plugin.config?.hasPassword),
      hasCookie: Boolean(plugin.config?.hasCookie),
      cookiePreview: typeof plugin.config?.cookiePreview === 'string' ? plugin.config.cookiePreview : '',
    })
    setSecretDirty({})
    setSecretRevealed({})
    setSecretLoading({})
    setSecretCleared({})
    setSecretEditingMask({})
    setCheckinMeta({
      date: typeof plugin.config?.lastCheckinDate === 'string' ? plugin.config.lastCheckinDate : undefined,
      msg: typeof plugin.config?.lastCheckinMsg === 'string' ? plugin.config.lastCheckinMsg : undefined,
      balance: typeof plugin.config?.lastCheckinBalance === 'number' ? plugin.config.lastCheckinBalance : undefined,
    })
    setTestResults([])
    setTestMeta(null)
    setTestErr('')
    setTestKw('')
    setLoggingIn(false)
    setCheckingIn(false)
    setSolvingCF(false)
  }, [open, plugin])

  if (!draft) return null

  const providerId = draft.id.replace(/^ext_src_/, '')
  const isZy4k = draft.id === 'ext_src_zy4k'
  const autoCheckinOn = Boolean(draft.fields.find(f => f.k === 'autoCheckin')?.val)
  const autoUnlockOn = Boolean(draft.fields.find(f => f.k === 'autoUnlock')?.val)
  const boolFields = draft.fields.filter(f => f.type === 'bool')
  const valueFields = draft.fields.filter(f => {
    if (f.type === 'bool') return false
    if (isZy4k && f.k === 'checkinTime' && !autoCheckinOn) return false
    if (isZy4k && f.k === 'maxUnlockPoints' && !autoUnlockOn) return false
    return true
  })

  const isFieldSaved = (key: string): boolean => {
    if (key === 'password') return Boolean(savedSecretHints.hasPassword)
    if (key === 'cookie') return Boolean(savedSecretHints.hasCookie)
    return false
  }

  const getFieldPlaceholder = (key: string): string | undefined => {
    if (isSecretField(key) && isFieldSaved(key)) return '已保存，留空保持不变'
    if (redactedFlags[key]) return '已配置（含凭据），留空保持不变'
    switch (key) {
      case 'password':
        return '输入账号密码'
      case 'cookie':
        if (draft.id === 'ext_src_seedhub' || draft.id === 'ext_src_aipan') {
          return '自动验证后写入，也可手动粘贴浏览器 Cookie'
        }
        return '可选：粘贴浏览器 Cookie，或填写上方账密自动登录'
      case 'cfSolverUrl':
        return '留空使用默认验证服务'
      case 'userAgent':
        return '可选：留空使用默认 UA；配置 Cookie 时建议与对应浏览器一致'
      case 'username':
        if (draft.id === 'ext_src_gying') return '填写观影站账号用户名'
        if (draft.id === 'ext_src_zy4k') return '填写臻影4K账号用户名'
        return undefined
      case 'checkinTime':
        return '08:30'
      case 'maxUnlockPoints':
        return '5'
      case 'proxyUrl':
        return '留空自动跟随全局代理'
      default:
        return undefined
    }
  }

  const isGyingMissingCreds = (() => {
    if (draft.id !== 'ext_src_gying') return false
    const getVal = (k: string) => String(draft.fields.find(f => f.k === k)?.val ?? '').trim()
    const hasSavedCookie = Boolean(savedSecretHints.hasCookie)
    const hasSavedUserPass = Boolean(getVal('username')) && Boolean(savedSecretHints.hasPassword)
    const hasTypedCookie = Boolean(getVal('cookie'))
    const hasTypedUserPass = Boolean(getVal('username')) && Boolean(getVal('password'))
    return !(hasSavedCookie || hasSavedUserPass || hasTypedCookie || hasTypedUserPass)
  })()

  const persistDraft = async (closeOnDone: boolean): Promise<{
    ok: boolean
    enabled: boolean
    cleanedFields: typeof draft.fields
    nextHints: SecretHints
  }> => {
    const fail = () => ({ ok: false as const, enabled: draft.enabled, cleanedFields: draft.fields, nextHints: savedSecretHints })
    if (busyRef.current) return fail()
    const baseField = draft.fields.find(f => f.k === 'baseUrl')
    const cleanBase = baseField ? String(baseField.val || '').trim() : ''
    if (cleanBase && (hasRedactedValue(cleanBase) || !/^https?:\/\/\S+$/i.test(cleanBase))) {
      toast.error('站点地址须以 http:// 或 https:// 开头且不含脱敏占位符')
      return fail()
    }
    const solverField = draft.fields.find(f => f.k === 'cfSolverUrl')
    const cleanSolver = solverField ? String(solverField.val || '').trim() : ''
    if (cleanSolver && (hasRedactedValue(cleanSolver) || !/^https?:\/\/\S+$/i.test(cleanSolver))) {
      toast.error('验证服务地址须以 http:// 或 https:// 开头且不含脱敏占位符')
      return fail()
    }
    const proxyField = draft.fields.find(f => f.k === 'proxyUrl')
    const cleanProxy = proxyField ? String(proxyField.val || '').trim() : ''
    if (cleanProxy && (hasRedactedValue(cleanProxy) || !/^(https?|socks5h?):\/\/\S+$/i.test(cleanProxy))) {
      toast.error('代理地址须以 http://、https://、socks5:// 或 socks5h:// 开头且不含脱敏占位符')
      return fail()
    }
    const cfg: Record<string, any> = {}
    for (const f of draft.fields) {
      if (isSecretField(f.k)) {
        if (f.k === 'cookie' && secretCleared.cookie && !String(f.val ?? '').trim()) {
          cfg.clearCookie = true
          continue
        }
        if (!secretDirty[f.k]) continue
        const sv = String(f.val ?? '').trim()
        if (!sv) continue
        if (hasRedactedValue(sv)) {
          toast.error(`${f.label || f.k} 不能包含脱敏占位符，请留空保留或重新输入`)
          return fail()
        }
        cfg[f.k] = sv
        continue
      }
      if (f.k === 'baseUrl' || f.k === 'proxyUrl' || f.k === 'cfSolverUrl') {
        const tv = String(f.val ?? '').trim()
        if (!tv && redactedUrlsRef.current[f.k]) {
          cfg[f.k] = redactedUrlsRef.current[f.k]
          continue
        }
        cfg[f.k] = tv
        continue
      }
      if (typeof f.val === 'string' && hasRedactedValue(f.val)) continue
      cfg[f.k] = f.val
    }
    const hasTypedPassword = Boolean(String(cfg.password ?? '').trim())
    const hasTypedCookie = Boolean(String(cfg.cookie ?? '').trim())
    const clearedCookie = Boolean(cfg.clearCookie)
    const effectiveBase = cleanBase || redactedUrlsRef.current.baseUrl || ''
    let originChanged = false
    if (effectiveBase && initialBaseUrlRef.current && effectiveBase !== initialBaseUrlRef.current) {
      try {
        originChanged = new URL(effectiveBase).origin !== new URL(initialBaseUrlRef.current).origin
      } catch {
        originChanged = true
      }
    }
    const nextHints: SecretHints = {
      hasPassword: Boolean(savedSecretHints.hasPassword) || hasTypedPassword,
      hasCookie: clearedCookie ? false : Boolean(savedSecretHints.hasCookie) || hasTypedCookie,
      cookiePreview: clearedCookie
        ? ''
        : hasTypedCookie
          ? buildLocalCookiePreview(String(cfg.cookie))
          : (savedSecretHints.cookiePreview || ''),
    }
    if (originChanged && !hasTypedPassword) {
      nextHints.hasPassword = false
    }
    const shouldWarnCookieReset = originChanged && !hasTypedCookie && !clearedCookie && Boolean(savedSecretHints.hasCookie)
    if (shouldWarnCookieReset) {
      nextHints.hasCookie = false
      nextHints.cookiePreview = ''
    }
    busyRef.current = true
    setSaving(true)
    try {
      await api.savePlugin(draft.id, draft.enabled, cfg)
      if (!mountedRef.current) return { ok: true as const, enabled: draft.enabled, cleanedFields: draft.fields, nextHints }
      const nextRedMap: Record<string, string> = { ...redactedUrlsRef.current }
      const nextRedFlags: Record<string, boolean> = { ...redactedFlags }
      const parentFields = draft.fields.map(f => {
        if (isSecretField(f.k)) return { ...f, val: '' }
        if (f.k === 'baseUrl' || f.k === 'proxyUrl' || f.k === 'cfSolverUrl') {
          const tv = String(f.val ?? '').trim()
          if (!tv && nextRedMap[f.k]) {
            return { ...f, val: nextRedMap[f.k] }
          }
          const masked = maskUrlCredentials(tv)
          if (hasRedactedValue(masked)) {
            nextRedMap[f.k] = masked
            nextRedFlags[f.k] = true
          } else {
            delete nextRedMap[f.k]
            delete nextRedFlags[f.k]
          }
          return { ...f, val: masked }
        }
        return f
      })
      const cleanedFields = parentFields.map(f => {
        if ((f.k === 'baseUrl' || f.k === 'proxyUrl' || f.k === 'cfSolverUrl') && nextRedFlags[f.k]) {
          return { ...f, val: '' }
        }
        return f
      })
      redactedUrlsRef.current = nextRedMap
      setRedactedFlags(nextRedFlags)
      initialBaseUrlRef.current = effectiveBase
      setSavedSecretHints(nextHints)
      setSecretDirty({})
      setSecretRevealed({})
      setSecretCleared({})
      setSecretEditingMask({})
      setDraft(d => (d ? { ...d, fields: cleanedFields } : null))
      baselineRef.current = JSON.stringify({ enabled: draft.enabled, fields: cleanedFields.map(f => [f.k, f.val]), redacted: Object.keys(nextRedMap).sort() })
      onSaved(draft.enabled, parentFields, nextHints)
      if (shouldWarnCookieReset) {
        toast.info('站点域名已变更，请重新配置登录 Cookie')
      }
      if (closeOnDone) {
        toast.success(`${draft.name} 配置已保存`)
        onOpenChange(false)
      }
      return { ok: true as const, enabled: draft.enabled, cleanedFields: parentFields, nextHints }
    } catch (e: any) {
      if (mountedRef.current) toast.error(e.message)
      return { ok: false as const, enabled: draft.enabled, cleanedFields: draft.fields, nextHints: savedSecretHints }
    } finally {
      busyRef.current = false
      if (mountedRef.current) setSaving(false)
    }
  }

  const toggleRevealSecret = async (key: 'password' | 'cookie') => {
    if (secretLoading[key]) return
    if (secretRevealed[key]) {
      setSecretRevealed(prev => ({ ...prev, [key]: false }))
      return
    }
    const curVal = String(draft.fields.find(f => f.k === key)?.val ?? '')
    if (secretDirty[key] || curVal !== '' || !isFieldSaved(key) || secretCleared[key]) {
      setSecretRevealed(prev => ({ ...prev, [key]: true }))
      return
    }
    setSecretLoading(prev => ({ ...prev, [key]: true }))
    try {
      const res = await api.getPluginSecret(draft.id, key)
      if (!mountedRef.current) return
      setDraft(d =>
        d ? { ...d, fields: d.fields.map(x => (x.k === key ? { ...x, val: res.value || '' } : x)) } : null,
      )
      setSecretRevealed(prev => ({ ...prev, [key]: true }))
      if (key === 'cookie' && res.value) {
        const preview = buildLocalCookiePreview(res.value)
        setSavedSecretHints(prev => ({ ...prev, cookiePreview: preview }))
      }
    } catch (e: any) {
      if (mountedRef.current) toast.error(e?.message || '读取已保存凭证失败')
    } finally {
      if (mountedRef.current) setSecretLoading(prev => ({ ...prev, [key]: false }))
    }
  }

  const runLogin = async () => {
    if (busyRef.current) return
    const saved = await persistDraft(false)
    if (!saved.ok || !mountedRef.current) return
    busyRef.current = true
    setLoggingIn(true)
    try {
      const res = isZy4k ? await api.loginZy4kProvider() : await api.loginGyingProvider()
      if (!mountedRef.current) return
      let nextPreview = saved.nextHints.cookiePreview || ''
      try {
        const ckRes = await api.getPluginSecret(draft.id, 'cookie')
        if (ckRes.value) nextPreview = buildLocalCookiePreview(ckRes.value)
      } catch {
        // Fallback to count-based preview when secret fetch is unavailable.
        if (res.cookieCount > 0) nextPreview = `••••••（共 ${res.cookieCount} 项）`
      }
      if (!mountedRef.current) return
      const nextHints: SecretHints = { ...saved.nextHints, hasCookie: true, cookiePreview: nextPreview }
      setSavedSecretHints(nextHints)
      setSecretDirty(prev => ({ ...prev, cookie: false }))
      setSecretRevealed(prev => ({ ...prev, cookie: false }))
      setSecretCleared(prev => ({ ...prev, cookie: false }))
      setDraft(d => (d ? { ...d, fields: d.fields.map(x => (x.k === 'cookie' ? { ...x, val: '' } : x)) } : null))
      onSaved(saved.enabled, saved.cleanedFields, nextHints)
      toast.success(res.message || `${draft.name}登录成功（${res.durationMs} ms）`)
    } catch (e: any) {
      if (mountedRef.current) toast.error(e?.message || `${draft.name}登录失败`)
    } finally {
      busyRef.current = false
      if (mountedRef.current) setLoggingIn(false)
    }
  }

  const runCheckin = async () => {
    if (busyRef.current) return
    const saved = await persistDraft(false)
    if (!saved.ok || !mountedRef.current) return
    busyRef.current = true
    setCheckingIn(true)
    try {
      const res = await api.checkinDiscoveryProvider(providerId)
      if (!mountedRef.current) return
      const today = new Date()
      const dateStr = `${today.getFullYear()}-${String(today.getMonth() + 1).padStart(2, '0')}-${String(today.getDate()).padStart(2, '0')}`
      const nextBalance = res.totalPoints && res.totalPoints > 0 ? res.totalPoints : checkinMeta.balance
      setCheckinMeta({
        date: dateStr,
        msg: res.message,
        balance: nextBalance,
      })
      onSaved(saved.enabled, saved.cleanedFields, {
        ...saved.nextHints,
        lastCheckinDate: dateStr,
        lastCheckinMsg: res.message,
        ...(nextBalance !== undefined ? { lastCheckinBalance: nextBalance } : {}),
      })
      toast.success(res.message || `${draft.name}签到成功`)
    } catch (e: any) {
      if (mountedRef.current) toast.error(e?.message || `${draft.name}签到失败`)
    } finally {
      busyRef.current = false
      if (mountedRef.current) setCheckingIn(false)
    }
  }

  const runSolveCF = async () => {
    if (busyRef.current) return
    const saved = await persistDraft(false)
    if (!saved.ok || !mountedRef.current) return
    busyRef.current = true
    setSolvingCF(true)
    try {
      const targetProvider: 'seedhub' | 'aipan' = draft.id === 'ext_src_aipan' ? 'aipan' : 'seedhub'
      const res = await api.solveProviderCF(targetProvider)
      if (!mountedRef.current) return
      const nextHints: SecretHints = { ...saved.nextHints, hasCookie: true }
      setSavedSecretHints(nextHints)
      onSaved(saved.enabled, saved.cleanedFields, nextHints)
      toast.success(res.message || '验证成功')
    } catch (e: any) {
      if (mountedRef.current) toast.error(e?.message || '自动验证失败')
    } finally {
      busyRef.current = false
      if (mountedRef.current) setSolvingCF(false)
    }
  }

  const runTest = async () => {
    const kw = testKw.trim()
    if (!kw) { toast.error('请输入搜索片名'); return }

    const currentSnap = JSON.stringify({ enabled: draft.enabled, fields: draft.fields.map(f => [f.k, f.val]), redacted: Object.keys(redactedUrlsRef.current).sort() })
    const hasUnsavedChanges = currentSnap !== baselineRef.current
    if (hasUnsavedChanges) {
      const saved = await persistDraft(false)
      if (!saved.ok || !mountedRef.current) return
    }

    const reqId = ++testReqRef.current
    setTesting(true)
    setTestErr('')
    setTestMeta(null)
    setTestResults([])
    try {
      const res = await api.testDiscoveryProvider(providerId, kw, 15)
      if (testReqRef.current !== reqId) return
      const list = res.candidates || []
      setTestResults(list)
      setTestMeta({ count: res.count, durationMs: res.durationMs })
      if (res.count === 0) {
        toast.info(`${draft.name} 暂无匹配结果（${res.durationMs} ms）`)
      } else {
        toast.success(`${draft.name} 命中 ${res.count} 条（${res.durationMs} ms）`)
      }
    } catch (e: any) {
      if (testReqRef.current !== reqId) return
      const msg = e?.message || '搜索失败'
      setTestErr(msg)
      toast.error(msg)
    } finally {
      if (testReqRef.current === reqId) setTesting(false)
    }
  }

  const runUnlockResult = async (idx: number, panId: string) => {
    if (!panId || unlockingPanId) return
    setUnlockingPanId(panId)
    try {
      const res = await api.unlockZy4kResource(panId)
      if (!mountedRef.current) return
      setTestResults(prev =>
        prev.map((item, i) =>
          i === idx
            ? {
                ...item,
                url: res.url,
                passCode: res.passCode || item.passCode,
                rawMeta: { ...(item.rawMeta || {}), locked: false, unlockedPoints: res.points, balance: res.balance },
              }
            : item,
        ),
      )
      if (res.balance && res.balance > 0) {
        setCheckinMeta(prev => ({ ...prev, balance: res.balance }))
      }
      toast.success(res.message || '解锁成功')
    } catch (e: any) {
      if (mountedRef.current) toast.error(e?.message || '解锁失败')
    } finally {
      if (mountedRef.current) setUnlockingPanId('')
    }
  }

  return (
    <KDialog
      open={open}
      onOpenChange={v => {
        if (!v && (saving || loggingIn || checkingIn || solvingCF)) return
        onOpenChange(v)
      }}
      title={draft.name}
      subtitle={draft.desc}
      className="!w-[min(640px,calc(100vw-24px))]"
      footer={
        <>
          <div className="flex items-center gap-2.5 text-[13px]">
            <KSwitch
              checked={draft.enabled}
              aria-label={`启用或停用 ${draft.name}`}
              onCheckedChange={v => setDraft(d => (d ? { ...d, enabled: v } : null))}
            />
            <span>{draft.enabled ? '已启用' : '已停用'}</span>
          </div>
          <div className="flex items-center gap-2">
            <KButton variant="outline" className="h-9 rounded-xl px-4" disabled={saving || testing || loggingIn || checkingIn || solvingCF} onClick={() => onOpenChange(false)}>
              取消
            </KButton>
            <KButton variant="primary" className="h-9 rounded-xl px-5" disabled={saving || loggingIn || checkingIn || solvingCF} onClick={() => void persistDraft(true)}>
              {saving ? '保存中...' : '保存配置'}
            </KButton>
          </div>
        </>
      }
    >
      <div className="min-h-0 flex-1 space-y-5 overflow-y-auto px-6 py-5 [scrollbar-gutter:stable]">
        <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
          {valueFields.map(f => {
            const wide = f.k === 'baseUrl' || f.k === 'cookie' || f.k === 'userAgent' || f.k === 'cfSolverUrl'
            const isPassOrCookie = f.k === 'password' || f.k === 'cookie'
            const savedNow = isPassOrCookie && isFieldSaved(f.k) && !secretCleared[f.k]
            const showMaskedSaved =
              isPassOrCookie &&
              savedNow &&
              !secretDirty[f.k] &&
              !secretRevealed[f.k] &&
              !secretEditingMask[f.k] &&
              String(f.val ?? '') === ''
            const displayVal = showMaskedSaved
              ? (f.k === 'password' ? MASK_PASS : (savedSecretHints.cookiePreview || '••••••••••••••••'))
              : String(f.val ?? '')
            const inputType =
              f.k === 'password'
                ? (secretRevealed[f.k] ? 'text' : 'password')
                : 'text'
            return (
              <div key={f.k} className={wide ? 'space-y-1.5 sm:col-span-2' : 'space-y-1.5'}>
                <div className="flex items-center justify-between gap-2">
                  <label htmlFor={`site-src-${f.k}`} className="text-[12.5px] font-medium text-foreground/80">{f.label}</label>
                  <div className="flex items-center gap-2">
                    {isPassOrCookie && savedNow && (
                      <span className="text-[11px] font-medium success-text">已保存</span>
                    )}
                    {f.k === 'cookie' && savedNow && (
                      <button
                        type="button"
                        onClick={() => {
                          setSecretCleared(prev => ({ ...prev, cookie: true }))
                          setSecretDirty(prev => ({ ...prev, cookie: true }))
                          setSecretRevealed(prev => ({ ...prev, cookie: false }))
                          setSecretEditingMask(prev => ({ ...prev, cookie: false }))
                          setDraft(d => (d ? { ...d, fields: d.fields.map(x => (x.k === 'cookie' ? { ...x, val: '' } : x)) } : null))
                        }}
                        className="text-[11.5px] text-muted-foreground hover:text-foreground"
                      >
                        清空
                      </button>
                    )}
                    {redactedFlags[f.k] && (
                      <button
                        type="button"
                        onClick={() => {
                          delete redactedUrlsRef.current[f.k]
                          setRedactedFlags(prev => { const n = { ...prev }; delete n[f.k]; return n })
                        }}
                        className="text-[11.5px] text-muted-foreground hover:text-foreground"
                      >
                        清空
                      </button>
                    )}
                  </div>
                </div>
                <div className="relative">
                  <KInput
                    id={`site-src-${f.k}`}
                    type={inputType}
                    className={cn(
                      FIELD_CLS,
                      (wide || f.k === 'proxyUrl') && 'font-mono text-[13px]',
                      isPassOrCookie && 'pr-10',
                      showMaskedSaved && f.k === 'cookie' && 'text-muted-foreground',
                    )}
                    value={displayVal}
                    onFocus={() => {
                      if (showMaskedSaved) {
                        setSecretEditingMask(prev => ({ ...prev, [f.k]: true }))
                      }
                    }}
                    onBlur={() => {
                      if (isPassOrCookie && secretEditingMask[f.k] && !secretDirty[f.k] && String(f.val ?? '') === '') {
                        setSecretEditingMask(prev => ({ ...prev, [f.k]: false }))
                      }
                    }}
                    onChange={e => {
                      const next = e.target.value
                      if (isPassOrCookie) {
                        setSecretDirty(prev => ({ ...prev, [f.k]: true }))
                        if (f.k === 'cookie' && next.trim() !== '') {
                          setSecretCleared(prev => ({ ...prev, cookie: false }))
                        }
                      }
                      setDraft(d =>
                        d ? { ...d, fields: d.fields.map(x => (x.k === f.k ? { ...x, val: next } : x)) } : null,
                      )
                    }}
                    placeholder={getFieldPlaceholder(f.k)}
                  />
                  {isPassOrCookie && (savedNow || String(f.val ?? '') !== '') && (
                    <button
                      type="button"
                      aria-label={secretRevealed[f.k] ? `隐藏${f.label}` : `显示${f.label}`}
                      disabled={Boolean(secretLoading[f.k])}
                      onClick={() => void toggleRevealSecret(f.k as 'password' | 'cookie')}
                      className="absolute right-2.5 top-1/2 -translate-y-1/2 rounded-md p-1 text-muted-foreground transition-colors hover:bg-muted hover:text-foreground disabled:opacity-50"
                    >
                      {secretRevealed[f.k] ? <IconEyeOff className="h-4 w-4" /> : <IconEye className="h-4 w-4" />}
                    </button>
                  )}
                </div>
              </div>
            )
          })}
        </div>

        {boolFields.length > 0 && (
          <div className="space-y-2 border-t border-border/60 pt-4">
            {boolFields.map(f => (
              <SwitchRow
                key={f.k}
                title={f.label}
                checked={Boolean(f.val)}
                onCheckedChange={v =>
                  setDraft(d => (d ? { ...d, fields: d.fields.map(x => (x.k === f.k ? { ...x, val: v } : x)) } : null))
                }
              />
            ))}
          </div>
        )}

        {draft.id === 'ext_src_gying' && (
          <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-border/75 bg-subtle/45 px-3.5 py-2.5">
            <div className="flex min-w-0 items-center gap-2">
              <span
                className={cn(
                  'shrink-0 rounded-md px-1.5 py-0.5 text-[10.5px] font-medium',
                  savedSecretHints.hasCookie && !secretCleared.cookie
                    ? 'bg-[hsl(var(--success-soft))] success-text'
                    : 'bg-[hsl(var(--warning-soft))] warning-text',
                )}
              >
                {savedSecretHints.hasCookie && !secretCleared.cookie ? '已登录' : '未登录'}
              </span>
              <span className="truncate text-[12px] text-muted-foreground">
                {savedSecretHints.hasCookie && !secretCleared.cookie ? '登录凭证已保存，失效时可重新登录' : '填写账密后点击登录自动保存凭证'}
              </span>
            </div>
            <KButton
              variant={savedSecretHints.hasCookie && !secretCleared.cookie ? 'outline' : 'primary'}
              size="sm"
              className="h-8 shrink-0 rounded-lg px-3.5"
              disabled={loggingIn || saving || testing}
              onClick={() => void runLogin()}
            >
              {loggingIn ? '登录中...' : savedSecretHints.hasCookie && !secretCleared.cookie ? '重新登录' : '登录'}
            </KButton>
          </div>
        )}

        {isZy4k && (() => {
          const d = new Date()
          const today = `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
          const checkedToday = checkinMeta.date === today
          const loggedIn = Boolean(savedSecretHints.hasCookie) && !secretCleared.cookie
          const statusText = checkedToday
            ? `今日已签到${checkinMeta.balance ? ` · 余额 ${checkinMeta.balance} 积分` : ''}`
            : loggedIn
              ? (checkinMeta.msg || '可手动或定时自动签到')
              : '填写账密登录或粘贴 Cookie 后即可签到'
          return (
            <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-border/75 bg-subtle/45 px-3.5 py-2.5">
              <div className="flex min-w-0 items-center gap-2">
                <span
                  className={cn(
                    'shrink-0 rounded-md px-1.5 py-0.5 text-[10.5px] font-medium',
                    loggedIn
                      ? 'bg-[hsl(var(--success-soft))] success-text'
                      : 'bg-[hsl(var(--warning-soft))] warning-text',
                  )}
                >
                  {loggedIn ? '已登录' : '未登录'}
                </span>
                <span className="truncate text-[12px] text-muted-foreground tabular-nums">{statusText}</span>
              </div>
              <div className="flex items-center gap-2">
                <KButton
                  variant={loggedIn ? 'outline' : 'primary'}
                  size="sm"
                  className="h-8 shrink-0 rounded-lg px-3.5"
                  disabled={loggingIn || checkingIn || saving || testing}
                  onClick={() => void runLogin()}
                >
                  {loggingIn ? '登录中...' : loggedIn ? '重新登录' : '登录'}
                </KButton>
                <KButton
                  variant="outline"
                  size="sm"
                  className="h-8 shrink-0 rounded-lg px-3.5"
                  disabled={checkingIn || loggingIn || saving || testing}
                  onClick={() => void runCheckin()}
                >
                  {checkingIn ? '签到中...' : '立即签到'}
                </KButton>
              </div>
            </div>
          )
        })()}

        {(draft.id === 'ext_src_seedhub' || draft.id === 'ext_src_aipan') && (
          <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-border/75 bg-subtle/45 px-3.5 py-2.5">
            <span className="text-[12px] text-muted-foreground">
              {savedSecretHints.hasCookie ? '站点访问凭证已就绪，失效时自动刷新' : '点击刷新站点访问凭证'}
            </span>
            <KButton
              variant={savedSecretHints.hasCookie ? 'outline' : 'primary'}
              size="sm"
              className="h-8 shrink-0 rounded-lg px-3.5"
              disabled={solvingCF || saving || testing}
              onClick={() => void runSolveCF()}
            >
              {solvingCF ? '验证中...' : savedSecretHints.hasCookie ? '刷新凭证' : '获取凭证'}
            </KButton>
          </div>
        )}

        <div className="space-y-3 border-t border-border/70 pt-4">
          {isGyingMissingCreds && (
            <div className="rounded-xl border border-[hsl(var(--warning)/0.3)] bg-[hsl(var(--warning-soft))] px-3.5 py-2 text-[12px] warning-text">
              观影站点需登录后才可搜索，请先填写账号密码并点击「登录」，或直接粘贴登录 Cookie
            </div>
          )}
          <div className="flex items-center gap-2">
            <KInput
              aria-label={`搜索「${draft.name}」资源`}
              className={FIELD_CLS}
              value={testKw}
              onChange={e => {
                setTestKw(e.target.value)
                if (testErr) setTestErr('')
              }}
              onKeyDown={e => { if (e.key === 'Enter' && !testing && !saving && !loggingIn && !checkingIn && !solvingCF) void runTest() }}
              placeholder={`输入片名搜索「${draft.name}」资源...`}
            />
            <KButton variant="outline" className="h-10 shrink-0 rounded-xl px-4" disabled={testing || saving || loggingIn || checkingIn || solvingCF} onClick={() => void runTest()}>
              <IconSearch className="h-3.5 w-3.5" /> {testing ? '搜索中...' : '搜索'}
            </KButton>
          </div>
          {testMeta && (
            <div className="text-[12px] text-muted-foreground num">
              {testMeta.count} 条结果 · {testMeta.durationMs} ms
            </div>
          )}
          {testErr && (
            <div className="rounded-xl border border-[hsl(var(--destructive)/0.3)] bg-[hsl(var(--destructive-soft))] px-3.5 py-2 text-[12px] destructive-text">
              {testErr}
            </div>
          )}
          {!testErr && testMeta && testMeta.count === 0 && (
            <div className="rounded-xl border border-border bg-subtle/60 px-3.5 py-2.5 text-[12px] text-muted-foreground">
              未命中匹配的 123盘 / 光鸭 / 磁力 资源，可尝试换个关键词或确认站点是否需要登录
            </div>
          )}
          {testResults.length > 0 && (
            <div className="max-h-[220px] divide-y divide-border/70 overflow-y-auto rounded-xl border border-border">
              {testResults.map((r, idx) => {
                const lockMeta = parseLockedPointsMeta(r)
                const sharer = getCandidateSharer(r)
                return (
                  <div key={r.fingerprint || `${r.origin}:${r.kind}:${r.url}:${idx}`} className="flex items-start justify-between gap-3 px-3.5 py-2.5 text-[12px]">
                    <div className="min-w-0 flex-1 space-y-0.5">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <span className="rounded bg-primary-soft px-1.5 py-0.5 text-[10.5px] font-medium primary-text">
                          {KIND_LABEL[r.kind] || r.kind}
                        </span>
                        {sharer && (
                          <span className="max-w-[140px] truncate rounded bg-subtle px-1.5 py-0.5 text-[10.5px] text-muted-foreground" title={`分享人：${sharer}`}>
                            分享人 {sharer}
                          </span>
                        )}
                        {lockMeta.locked && (
                          <span className="rounded bg-[hsl(var(--warning-soft))] px-1.5 py-0.5 text-[10.5px] font-medium warning-text num">
                            {lockMeta.points > 0 ? `需 ${lockMeta.points} 积分` : '需积分解锁'}
                          </span>
                        )}
                        <span className="font-medium text-foreground">{r.title}</span>
                        {r.passCode && <span className="rounded bg-muted px-1.5 py-0.5 font-mono text-[10.5px] text-muted-foreground">码 {r.passCode}</span>}
                      </div>
                      <div className="break-all font-mono text-[11px] text-muted-foreground">
                        {lockMeta.locked
                          ? `解锁后查看网盘链接${lockMeta.points > 0 ? `（消耗 ${lockMeta.points} 积分）` : ''}`
                          : r.url}
                      </div>
                    </div>
                    {lockMeta.locked ? (
                      <KButton
                        variant="outline"
                        size="sm"
                        disabled={Boolean(unlockingPanId)}
                        onClick={() => void runUnlockResult(idx, lockMeta.panId)}
                      >
                        {unlockingPanId === lockMeta.panId ? '解锁中...' : '解锁'}
                      </KButton>
                    ) : (
                      <KButton variant="ghost" size="sm" onClick={() => void copyText(r.url, '已复制链接')}>
                        复制
                      </KButton>
                    )}
                  </div>
                )
              })}
            </div>
          )}
        </div>
      </div>
    </KDialog>
  )
}
