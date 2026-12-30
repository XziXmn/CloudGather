import React, { useEffect, useRef, useState } from 'react'
import { toast } from 'sonner'
import { IconSearch } from '@/components/icons/AppIcons'
import { api, type SubscriptionCandidateItem } from '@/lib/api'
import { copyText, maskUrlCredentials } from '@/lib/utils'
import {
  KButton,
  KDialog,
  KInput,
  KSwitch,
  SwitchRow,
} from '@/components/kit/KitPrimitives'
import { KIND_LABEL } from '@/views/subscriptions/constants'

import type { ExtensionItem } from '@/data/store'

type PluginEntry = ExtensionItem

const FIELD_CLS = 'h-10 rounded-xl'

function isSecretField(key: string): boolean {
  const k = key.toLowerCase()
  return k === 'password' || k === 'cookie' || k.includes('token') || k.includes('secret')
}

export interface SecretHints {
  hasPassword?: boolean
  hasCookie?: boolean
}

export function SiteSourcePluginDialog({
  open,
  onOpenChange,
  plugin,
  backendOnline,
  onSaved,
}: {
  open: boolean
  onOpenChange: (v: boolean) => void
  plugin: PluginEntry | null
  backendOnline: boolean
  onSaved: (nextEnabled: boolean, cleanedFields: PluginEntry['fields'], secretHints?: SecretHints) => void
}) {
  const [draft, setDraft] = useState<PluginEntry | null>(null)
  const baselineRef = useRef<string>('')
  const initialBaseUrlRef = useRef<string>('')
  const testReqRef = useRef(0)
  const [savedSecretHints, setSavedSecretHints] = useState<SecretHints>({})
  const [saving, setSaving] = useState(false)
  const [testKw, setTestKw] = useState('')
  const [testing, setTesting] = useState(false)
  const [testErr, setTestErr] = useState('')
  const [testMeta, setTestMeta] = useState<{ count: number; durationMs: number } | null>(null)
  const [testResults, setTestResults] = useState<SubscriptionCandidateItem[]>([])

  useEffect(() => {
    testReqRef.current += 1
    setTesting(false)
    if (!open || !plugin) {
      setDraft(null)
      return
    }
    const cloned: PluginEntry = JSON.parse(JSON.stringify(plugin))
    setDraft(cloned)
    initialBaseUrlRef.current = String(cloned.fields.find(f => f.k === 'baseUrl')?.val ?? '').trim()
    baselineRef.current = JSON.stringify({ enabled: cloned.enabled, fields: cloned.fields.map(f => [f.k, f.val]) })
    setSavedSecretHints({
      hasPassword: Boolean(plugin.config?.hasPassword),
      hasCookie: Boolean(plugin.config?.hasCookie),
    })
    setTestResults([])
    setTestMeta(null)
    setTestErr('')
    setTestKw('')
  }, [open, plugin])

  if (!draft) return null

  const providerId = draft.id.replace(/^ext_src_/, '')
  const boolFields = draft.fields.filter(f => f.type === 'bool')
  const valueFields = draft.fields.filter(f => f.type !== 'bool')

  const isFieldSaved = (key: string): boolean => {
    if (key === 'password') return Boolean(savedSecretHints.hasPassword)
    if (key === 'cookie') return Boolean(savedSecretHints.hasCookie)
    return false
  }

  const getFieldPlaceholder = (key: string): string | undefined => {
    if (isSecretField(key) && isFieldSaved(key)) return '已保存，留空保持不变'
    switch (key) {
      case 'password':
        return '输入账号密码'
      case 'cookie':
        if (draft.id === 'ext_src_seedhub') {
          return '如遇 Cloudflare 验证，粘贴浏览器访问 sidhub.cc 的 Cookie（含 cf_clearance）'
        }
        return '可选：粘贴浏览器 Cookie，或填上方账密自动登录'
      case 'userAgent':
        return '可选：留空使用默认 UA；配置 Cookie 时建议与对应浏览器一致'
      case 'username':
        return draft.id === 'ext_src_gying' ? '填写观影站账号用户名' : undefined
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

  const persistDraft = async (closeOnDone: boolean): Promise<boolean> => {
    const baseField = draft.fields.find(f => f.k === 'baseUrl')
    const cleanBase = baseField ? String(baseField.val || '').trim() : ''
    if (cleanBase && !/^https?:\/\/\S+$/i.test(cleanBase)) {
      toast.error('站点地址须以 http:// 或 https:// 开头')
      return false
    }
    const proxyField = draft.fields.find(f => f.k === 'proxyUrl')
    const cleanProxy = proxyField ? String(proxyField.val || '').trim() : ''
    if (cleanProxy && !/^(https?|socks5h?):\/\/\S+$/i.test(cleanProxy)) {
      toast.error('代理地址须以 http://、https://、socks5:// 或 socks5h:// 开头')
      return false
    }
    const cfg = Object.fromEntries(draft.fields.map(f => [f.k, f.val]))
    const hasTypedCookie = Boolean(String(cfg.cookie ?? '').trim())
    let originChanged = false
    if (cleanBase && initialBaseUrlRef.current && cleanBase !== initialBaseUrlRef.current) {
      try {
        originChanged = new URL(cleanBase).origin !== new URL(initialBaseUrlRef.current).origin
      } catch {
        originChanged = true
      }
    }
    const nextHints: SecretHints = {
      hasPassword: Boolean(savedSecretHints.hasPassword) || Boolean(String(cfg.password ?? '').trim()),
      hasCookie: Boolean(savedSecretHints.hasCookie) || hasTypedCookie,
    }
    const shouldWarnCookieReset = originChanged && !hasTypedCookie && Boolean(savedSecretHints.hasCookie)
    if (shouldWarnCookieReset) {
      nextHints.hasCookie = false
    }
    setSaving(true)
    try {
      if (backendOnline) {
        await api.savePlugin(draft.id, draft.enabled, cfg)
      }
      const cleanedFields = draft.fields.map(f => {
        if (isSecretField(f.k)) return { ...f, val: '' }
        if (f.k === 'baseUrl' || f.k === 'proxyUrl') {
          return { ...f, val: maskUrlCredentials(String(f.val ?? '')) }
        }
        return f
      })
      initialBaseUrlRef.current = cleanBase
      setSavedSecretHints(nextHints)
      setDraft(d => (d ? { ...d, fields: cleanedFields } : null))
      baselineRef.current = JSON.stringify({ enabled: draft.enabled, fields: cleanedFields.map(f => [f.k, f.val]) })
      onSaved(draft.enabled, cleanedFields, nextHints)
      if (shouldWarnCookieReset) {
        toast.info('站点域名已变更，请重新配置登录 Cookie')
      }
      if (closeOnDone) {
        toast.success(`${draft.name} 配置已保存`)
        onOpenChange(false)
      }
      return true
    } catch (e: any) {
      toast.error(e.message)
      return false
    } finally {
      setSaving(false)
    }
  }

  const runTest = async () => {
    const kw = testKw.trim()
    if (!kw) { toast.error('请输入测试片名'); return }
    if (!backendOnline) { toast.info('离线演示模式暂不支持实时检索'); return }

    const currentSnap = JSON.stringify({ enabled: draft.enabled, fields: draft.fields.map(f => [f.k, f.val]) })
    const hasUnsavedChanges = currentSnap !== baselineRef.current
    if (hasUnsavedChanges) {
      const ok = await persistDraft(false)
      if (!ok) return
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
      const msg = e?.message || '检索测试失败'
      setTestErr(msg)
      toast.error(msg)
    } finally {
      if (testReqRef.current === reqId) setTesting(false)
    }
  }

  return (
    <KDialog
      open={open}
      onOpenChange={v => {
        if (!v && (saving || testing)) return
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
            <KButton variant="outline" className="h-9 rounded-xl px-4" disabled={saving || testing} onClick={() => onOpenChange(false)}>
              取消
            </KButton>
            <KButton variant="primary" className="h-9 rounded-xl px-5" disabled={saving} onClick={() => void persistDraft(true)}>
              {saving ? '保存中...' : '保存配置'}
            </KButton>
          </div>
        </>
      }
    >
      <div className="min-h-0 flex-1 space-y-5 overflow-y-auto px-6 py-5 [scrollbar-gutter:stable]">
        <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
          {valueFields.map(f => {
            const saved = isSecretField(f.k) && isFieldSaved(f.k)
            return (
              <div key={f.k} className={f.k === 'baseUrl' || f.k === 'cookie' || f.k === 'userAgent' ? 'space-y-1.5 sm:col-span-2' : 'space-y-1.5'}>
                <div className="flex items-center justify-between gap-2">
                  <label className="text-[12.5px] font-medium text-foreground/80">{f.label}</label>
                  {saved && (
                    <span className="shrink-0 text-[11px] font-medium success-text">已配置</span>
                  )}
                </div>
                <KInput
                  type={f.k === 'password' ? 'password' : 'text'}
                  className={f.k === 'baseUrl' || f.k === 'proxyUrl' || f.k === 'cookie' || f.k === 'userAgent' ? `${FIELD_CLS} font-mono text-[13px]` : FIELD_CLS}
                  value={String(f.val ?? '')}
                  onChange={e =>
                    setDraft(d =>
                      d ? { ...d, fields: d.fields.map(x => (x.k === f.k ? { ...x, val: e.target.value } : x)) } : null,
                    )
                  }
                  placeholder={getFieldPlaceholder(f.k)}
                />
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

        <div className="space-y-3 border-t border-border/70 pt-4">
          {isGyingMissingCreds && (
            <div className="rounded-xl border border-[hsl(var(--warning)/0.3)] bg-[hsl(var(--warning-soft))] px-3.5 py-2 text-[12px] warning-text">
              观影站点需登录后才可搜索，请先填写账号密码（支持自动登录）或粘贴登录 Cookie
            </div>
          )}
          <div className="flex items-center justify-between gap-2">
            <span className="text-[13px] font-semibold text-foreground">测试搜索</span>
            {testMeta && (
              <span className="text-[12px] text-muted-foreground num">
                {testMeta.count} 条结果 · {testMeta.durationMs} ms
              </span>
            )}
          </div>
          <div className="flex items-center gap-2">
            <KInput
              className={FIELD_CLS}
              value={testKw}
              onChange={e => {
                setTestKw(e.target.value)
                if (testErr) setTestErr('')
              }}
              onKeyDown={e => { if (e.key === 'Enter' && !testing && !saving) void runTest() }}
              placeholder={`输入片名测试「${draft.name}」连通性...`}
            />
            <KButton variant="outline" className="h-10 shrink-0 rounded-xl px-4" disabled={testing || saving} onClick={() => void runTest()}>
              <IconSearch className="h-3.5 w-3.5" /> {testing ? '测试中...' : '测试'}
            </KButton>
          </div>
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
              {testResults.map((r, idx) => (
                <div key={r.fingerprint || `${r.origin}:${r.kind}:${r.url}:${idx}`} className="flex items-start justify-between gap-3 px-3.5 py-2.5 text-[12px]">
                  <div className="min-w-0 flex-1 space-y-0.5">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <span className="rounded bg-primary-soft px-1.5 py-0.5 text-[10.5px] font-medium primary-text">
                        {KIND_LABEL[r.kind] || r.kind}
                      </span>
                      <span className="font-medium text-foreground">{r.title}</span>
                      {r.passCode && <span className="rounded bg-muted px-1.5 py-0.5 font-mono text-[10.5px] text-muted-foreground">码 {r.passCode}</span>}
                    </div>
                    <div className="break-all font-mono text-[11px] text-muted-foreground">{r.url}</div>
                  </div>
                  <KButton variant="ghost" size="sm" onClick={() => void copyText(r.url, '已复制链接')}>
                    复制
                  </KButton>
                </div>
              ))}
            </div>
          )}
        </div>
      </div>
    </KDialog>
  )
}
