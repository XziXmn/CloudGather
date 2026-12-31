import React, { useEffect, useRef, useState } from 'react'
import { toast } from 'sonner'
import { IconSearch } from '@/components/icons/AppIcons'
import { api, type MediaIdentifyResult } from '@/lib/api'
import { useApp, type ExtensionItem } from '@/data/store'
import { maskUrlCredentials, hasRedactedValue, cn } from '@/lib/utils'
import { KButton, KDialog, KInput, KSwitch, SwitchRow } from '@/components/kit/KitPrimitives'

const FIELD_CLS = 'h-9 rounded-xl'

export interface MetaSourceSpec {
  id: string
  searchSource?: 'tmdb' | 'bangumi' | 'douban'
  searchPlaceholder?: string
  secretKey?: 'tmdbApiKey' | 'bangumiToken' | 'fanartApiKey'
  secretLabel?: string
  secretPlaceholder?: string
  secretHint?: string
  hasAltEndpoints?: boolean
  hasFallbackToggle?: boolean
  note?: string
}

const META_SOURCE_SPECS: Record<string, MetaSourceSpec> = {
  ext_meta_tmdb: {
    id: 'ext_meta_tmdb',
    searchSource: 'tmdb',
    searchPlaceholder: '输入片名搜索 TMDB，例如：庆余年',
    secretKey: 'tmdbApiKey',
    secretLabel: 'TMDB API 密钥',
    secretPlaceholder: '在 themoviedb.org 设置页申请',
    hasAltEndpoints: true,
  },
  ext_meta_bangumi: {
    id: 'ext_meta_bangumi',
    searchSource: 'bangumi',
    searchPlaceholder: '输入番剧名搜索 Bangumi，例如：葬送的芙莉莲',
    secretKey: 'bangumiToken',
    secretLabel: 'Bangumi 访问令牌（可选）',
    secretPlaceholder: '留空也可搜索公开条目',
  },
  ext_meta_douban: {
    id: 'ext_meta_douban',
    searchSource: 'douban',
    searchPlaceholder: '输入片名搜索豆瓣，例如：庆余年',
    hasFallbackToggle: true,
  },
  ext_meta_fanart: {
    id: 'ext_meta_fanart',
    secretKey: 'fanartApiKey',
    secretLabel: 'Fanart.tv API 密钥',
    secretPlaceholder: '在 fanart.tv 免费申请个人密钥',
  },
}

function fieldsToMap(ext?: ExtensionItem): Record<string, any> {
  if (!ext) return {}
  return Object.fromEntries(ext.fields.map(f => [f.k, f.val]))
}

function FormField({
  label,
  hint,
  action,
  className,
  children,
}: {
  label: string
  hint?: string
  action?: React.ReactNode
  className?: string
  children: React.ReactNode
}) {
  return (
    <div className={cn('min-w-0 space-y-1.5', className)}>
      <div className="flex items-center justify-between gap-2">
        <label className="text-[12.5px] font-medium text-foreground/80">{label}</label>
        {action}
      </div>
      {children}
      {hint && <p className="text-[11.5px] leading-relaxed text-muted-foreground/75">{hint}</p>}
    </div>
  )
}

export function MetadataSourceDialog({
  open,
  onOpenChange,
  plugin,
  defaultProxyUrl,
  hasTmdbKey,
  hasBangumiToken,
  hasFanartKey,
  onSaved,
}: {
  open: boolean
  onOpenChange: (v: boolean) => void
  plugin: ExtensionItem | null
  defaultProxyUrl: string
  hasTmdbKey: boolean
  hasBangumiToken: boolean
  hasFanartKey: boolean
  onSaved: (
    pluginId: string,
    nextEnabled: boolean,
    nextCfg: Record<string, any>,
    secretUpdate: { tmdb?: boolean; bangumi?: boolean; fanart?: boolean },
  ) => void
}) {
  const { systemSettings, setSettingsTab, setRoute } = useApp()
  const [enabled, setEnabled] = useState(true)
  const [cfg, setCfg] = useState<Record<string, any>>({})
  const [saving, setSaving] = useState(false)
  const [searchKw, setSearchKw] = useState('')
  const [searching, setSearching] = useState(false)
  const [searchErr, setSearchErr] = useState('')
  const [searchMeta, setSearchMeta] = useState<{ count: number; elapsedMs: number } | null>(null)
  const [searchResults, setSearchResults] = useState<MediaIdentifyResult[]>([])

  const initKeyRef = useRef<string>('')
  const baselineRef = useRef<string>('')
  const redactedUrlsRef = useRef<Record<string, string>>({})
  const [redactedFlags, setRedactedFlags] = useState<Record<string, boolean>>({})
  const searchReqRef = useRef(0)
  const savingRef = useRef(false)
  const mountedRef = useRef(true)

  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
      searchReqRef.current += 1
    }
  }, [])

  const spec = plugin ? META_SOURCE_SPECS[plugin.id] : undefined

  useEffect(() => {
    searchReqRef.current += 1
    setSearching(false)
    if (!open || !plugin) {
      initKeyRef.current = ''
      return
    }
    const key = `${plugin.id}`
    if (initKeyRef.current === key) return
    initKeyRef.current = key

    const fm = fieldsToMap(plugin)
    const initialCfg: Record<string, any> = {
      useProxy: plugin.id !== 'ext_meta_douban',
      proxyUrl: '',
      ...(plugin.id === 'ext_meta_tmdb' ? { tmdbApiBaseUrl: '', tmdbImgBaseUrl: '' } : {}),
      ...(plugin.id === 'ext_meta_douban' ? { fallbackOnMissingZh: true } : {}),
      ...fm,
      tmdbApiKey: '',
      bangumiToken: '',
      fanartApiKey: '',
    }
    const redMap: Record<string, string> = {}
    const redFlags: Record<string, boolean> = {}
    for (const uk of ['proxyUrl', 'tmdbApiBaseUrl', 'tmdbImgBaseUrl']) {
      const uv = String(initialCfg[uk] || '')
      if (uv && hasRedactedValue(uv)) {
        redMap[uk] = uv
        redFlags[uk] = true
        initialCfg[uk] = ''
      }
    }
    redactedUrlsRef.current = redMap
    setRedactedFlags(redFlags)
    setEnabled(plugin.enabled !== false)
    setCfg(initialCfg)
    baselineRef.current = JSON.stringify({ enabled: plugin.enabled !== false, cfg: initialCfg, redacted: Object.keys(redactedUrlsRef.current).sort() })
    setSearchKw('')
    setSearchErr('')
    setSearchMeta(null)
    setSearchResults([])
  }, [open, plugin])

  if (!plugin || !spec) return null

  const setF = (k: string, v: any) => setCfg(prev => ({ ...prev, [k]: v }))

  const isSecretConfigured =
    spec.secretKey === 'tmdbApiKey'
      ? hasTmdbKey
      : spec.secretKey === 'bangumiToken'
        ? hasBangumiToken
        : spec.secretKey === 'fanartApiKey'
          ? hasFanartKey
          : false

  const persist = async (closeOnDone: boolean): Promise<boolean> => {
    if (savingRef.current) return false
    const cleanProxy = String(cfg.proxyUrl || '').trim()
    if (cleanProxy && hasRedactedValue(cleanProxy)) {
      toast.error('代理地址不能包含脱敏占位符，请留空保持不变或输入完整新地址')
      return false
    }
    if (cleanProxy && !/^(https?|socks5h?):\/\/\S+$/i.test(cleanProxy)) {
      toast.error('代理地址需以 http://、https://、socks5:// 或 socks5h:// 开头')
      return false
    }
    const rawApiBase = String(cfg.tmdbApiBaseUrl || '').trim()
    const rawImgBase = String(cfg.tmdbImgBaseUrl || '').trim()
    if (spec.hasAltEndpoints) {
      if (rawApiBase && (hasRedactedValue(rawApiBase) || !/^https?:\/\/\S+$/i.test(rawApiBase))) {
        toast.error('替代 TMDB API 地址需以 http:// 或 https:// 开头且不含脱敏占位符')
        return false
      }
      if (rawImgBase && (hasRedactedValue(rawImgBase) || !/^https?:\/\/\S+$/i.test(rawImgBase))) {
        toast.error('替代 TMDB 图片地址需以 http:// 或 https:// 开头且不含脱敏占位符')
        return false
      }
    }

    const payloadCfg: Record<string, any> = {
      useProxy: Boolean(cfg.useProxy),
      proxyUrl: cleanProxy || redactedUrlsRef.current.proxyUrl || '',
    }
    if (spec.secretKey) {
      const secretVal = String(cfg[spec.secretKey] || '').trim()
      if (secretVal && hasRedactedValue(secretVal)) {
        toast.error('密钥不能包含脱敏占位符，请留空保留或重新输入')
        return false
      }
      if (secretVal) payloadCfg[spec.secretKey] = secretVal
    }
    if (spec.hasAltEndpoints) {
      payloadCfg.tmdbApiBaseUrl = rawApiBase || redactedUrlsRef.current.tmdbApiBaseUrl || ''
      payloadCfg.tmdbImgBaseUrl = rawImgBase || redactedUrlsRef.current.tmdbImgBaseUrl || ''
    }
    if (spec.hasFallbackToggle) {
      payloadCfg.fallbackOnMissingZh = Boolean(cfg.fallbackOnMissingZh)
    }

    savingRef.current = true
    setSaving(true)
    try {
      await api.savePlugin(plugin.id, enabled, payloadCfg)
      if (!mountedRef.current) return true
      const secretUpdate = {
        tmdb: spec.secretKey === 'tmdbApiKey' && Boolean(payloadCfg.tmdbApiKey),
        bangumi: spec.secretKey === 'bangumiToken' && Boolean(payloadCfg.bangumiToken),
        fanart: spec.secretKey === 'fanartApiKey' && Boolean(payloadCfg.fanartApiKey),
      }
      const nextRedMap: Record<string, string> = { ...redactedUrlsRef.current }
      const nextRedFlags: Record<string, boolean> = { ...redactedFlags }
      const handleUrl = (k: string, rawTyped: string) => {
        if (!rawTyped && nextRedMap[k]) return nextRedMap[k]
        const masked = maskUrlCredentials(rawTyped)
        if (hasRedactedValue(masked)) {
          nextRedMap[k] = masked
          nextRedFlags[k] = true
        } else {
          delete nextRedMap[k]
          delete nextRedFlags[k]
        }
        return masked
      }
      const parentProxy = handleUrl('proxyUrl', cleanProxy)
      const parentApi = spec.hasAltEndpoints ? handleUrl('tmdbApiBaseUrl', rawApiBase) : ''
      const parentImg = spec.hasAltEndpoints ? handleUrl('tmdbImgBaseUrl', rawImgBase) : ''
      redactedUrlsRef.current = nextRedMap
      setRedactedFlags(nextRedFlags)
      const sanitizedParentCfg: Record<string, any> = {
        ...payloadCfg,
        ...(spec.secretKey ? { [spec.secretKey]: '' } : {}),
        proxyUrl: parentProxy,
        ...(spec.hasAltEndpoints ? { tmdbApiBaseUrl: parentApi, tmdbImgBaseUrl: parentImg } : {}),
      }
      const sanitizedDraftCfg: Record<string, any> = {
        ...sanitizedParentCfg,
        proxyUrl: nextRedFlags.proxyUrl ? '' : parentProxy,
        ...(spec.hasAltEndpoints
          ? {
              tmdbApiBaseUrl: nextRedFlags.tmdbApiBaseUrl ? '' : parentApi,
              tmdbImgBaseUrl: nextRedFlags.tmdbImgBaseUrl ? '' : parentImg,
            }
          : {}),
      }
      setCfg(sanitizedDraftCfg)
      baselineRef.current = JSON.stringify({ enabled, cfg: sanitizedDraftCfg, redacted: Object.keys(nextRedMap).sort() })
      onSaved(plugin.id, enabled, sanitizedParentCfg, secretUpdate)
      if (closeOnDone) {
        toast.success(`${plugin.name} 配置已保存`)
        onOpenChange(false)
      }
      return true
    } catch (e: any) {
      if (mountedRef.current) toast.error(e.message)
      return false
    } finally {
      savingRef.current = false
      if (mountedRef.current) setSaving(false)
    }
  }

  const runSearch = async () => {
    const kw = searchKw.trim()
    if (!kw) {
      toast.error('请输入要搜索的片名')
      return
    }
    if (!spec.searchSource) return

    const curSnap = JSON.stringify({ enabled, cfg, redacted: Object.keys(redactedUrlsRef.current).sort() })
    if (curSnap !== baselineRef.current) {
      const ok = await persist(false)
      if (!ok || !mountedRef.current) return
    }
    if (!enabled) {
      toast.warning(`请先启用「${plugin.name}」数据源后再搜索`)
      return
    }

    const reqId = ++searchReqRef.current
    setSearching(true)
    setSearchErr('')
    setSearchMeta(null)
    setSearchResults([])
    try {
      const res = await api.identifyMedia({
        source: spec.searchSource,
        mediaType: 'all',
        query: kw,
      })
      if (!mountedRef.current || searchReqRef.current !== reqId) return
      if (res.missingKey) {
        setSearchErr(`尚未配置 ${plugin.name} API 密钥，请先在上方填写并保存`)
        return
      }
      const list = res.results || []
      setSearchResults(list)
      setSearchMeta({ count: list.length, elapsedMs: res.elapsedMs ?? 0 })
      if (list.length === 0) {
        toast.info(`${plugin.name} 暂无匹配结果`)
      } else {
        toast.success(`${plugin.name} 命中 ${list.length} 条（${res.elapsedMs ?? 0} ms）`)
      }
    } catch (e: any) {
      if (!mountedRef.current || searchReqRef.current !== reqId) return
      setSearchErr(e?.message || '搜索失败')
    } finally {
      if (mountedRef.current && searchReqRef.current === reqId) setSearching(false)
    }
  }

  return (
    <KDialog
      open={open}
      onOpenChange={v => {
        if (!v && saving) return
        onOpenChange(v)
      }}
      title={plugin.name}
      subtitle={plugin.desc}
      className="!w-[min(560px,calc(100vw-24px))]"
      footer={
        <>
          <div className="flex items-center gap-2.5 text-[13px]">
            <KSwitch checked={enabled} onCheckedChange={setEnabled} aria-label={`启用或停用 ${plugin.name}`} />
            <span className="text-[12.5px] text-muted-foreground">{enabled ? '已启用' : '已停用'}</span>
          </div>
          <div className="flex items-center gap-2">
            <KButton variant="outline" className="h-9 rounded-xl px-4" disabled={saving} onClick={() => onOpenChange(false)}>
              取消
            </KButton>
            <KButton variant="primary" className="h-9 rounded-xl px-5" disabled={saving} onClick={() => void persist(true)}>
              {saving ? '保存中...' : '保存配置'}
            </KButton>
          </div>
        </>
      }
    >
      <div className="min-h-0 flex-1 space-y-4 overflow-y-auto px-6 py-5 [scrollbar-gutter:stable]">
        {spec.secretKey && (
          <FormField label={spec.secretLabel || 'API 密钥'}>
            <KInput
              type="password"
              aria-label={spec.secretLabel || 'API 密钥'}
              className={cn(FIELD_CLS, 'font-mono text-[12px]')}
              placeholder={isSecretConfigured ? '已配置，留空保持不变' : spec.secretPlaceholder}
              value={String(cfg[spec.secretKey] || '')}
              onChange={e => setF(spec.secretKey!, e.target.value)}
            />
          </FormField>
        )}

        {spec.hasAltEndpoints && (
          <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
            <FormField
              label="替代 TMDB API 地址"
              action={redactedFlags.tmdbApiBaseUrl ? (
                <button type="button" onClick={() => { delete redactedUrlsRef.current.tmdbApiBaseUrl; setRedactedFlags(p => { const n = { ...p }; delete n.tmdbApiBaseUrl; return n }) }} className="text-[11.5px] text-muted-foreground hover:text-foreground">清空</button>
              ) : undefined}
            >
              <KInput
                aria-label="替代 TMDB API 地址"
                className={cn(FIELD_CLS, 'font-mono text-[12px]')}
                placeholder={redactedFlags.tmdbApiBaseUrl ? '已配置（含凭据），留空保持不变' : '留空用官方地址'}
                value={String(cfg.tmdbApiBaseUrl || '')}
                onChange={e => setF('tmdbApiBaseUrl', e.target.value)}
              />
            </FormField>
            <FormField
              label="替代 TMDB 图片地址"
              action={redactedFlags.tmdbImgBaseUrl ? (
                <button type="button" onClick={() => { delete redactedUrlsRef.current.tmdbImgBaseUrl; setRedactedFlags(p => { const n = { ...p }; delete n.tmdbImgBaseUrl; return n }) }} className="text-[11.5px] text-muted-foreground hover:text-foreground">清空</button>
              ) : undefined}
            >
              <KInput
                aria-label="替代 TMDB 图片地址"
                className={cn(FIELD_CLS, 'font-mono text-[12px]')}
                placeholder={redactedFlags.tmdbImgBaseUrl ? '已配置（含凭据），留空保持不变' : '留空用官方地址'}
                value={String(cfg.tmdbImgBaseUrl || '')}
                onChange={e => setF('tmdbImgBaseUrl', e.target.value)}
              />
            </FormField>
          </div>
        )}

        {spec.hasFallbackToggle && (
          <SwitchRow
            borderless
            title="缺中文时自动使用豆瓣补充"
            desc="TMDB 未提供中文标题或简介时，自动尝试豆瓣补充"
            checked={Boolean(cfg.fallbackOnMissingZh)}
            onCheckedChange={v => setF('fallbackOnMissingZh', v)}
          />
        )}

        <div className="space-y-3 border-t border-border/70 pt-3.5">
          <SwitchRow
            borderless
            title="复用全局网络代理"
            desc={defaultProxyUrl ? `开启后跟随「设置 → 常规」中的全局代理（${defaultProxyUrl}）` : '开启后跟随「设置 → 常规」中的全局代理（当前未配置）'}
            checked={Boolean(cfg.useProxy)}
            onCheckedChange={v => setF('useProxy', v)}
          />
          {!cfg.useProxy && (
            <FormField
              label="独立代理地址（留空直连）"
              action={redactedFlags.proxyUrl ? (
                <button type="button" onClick={() => { delete redactedUrlsRef.current.proxyUrl; setRedactedFlags(p => { const n = { ...p }; delete n.proxyUrl; return n }) }} className="text-[11.5px] text-muted-foreground hover:text-foreground">清空</button>
              ) : undefined}
            >
              <KInput
                aria-label="独立代理地址"
                className={cn(FIELD_CLS, 'font-mono text-[12px]')}
                placeholder={redactedFlags.proxyUrl ? '已配置（含凭据），留空保持不变' : 'http://127.0.0.1:7890'}
                value={String(cfg.proxyUrl || '')}
                onChange={e => setF('proxyUrl', e.target.value)}
              />
            </FormField>
          )}
        </div>

        {spec.searchSource && (
          <div className="space-y-2.5 border-t border-border/70 pt-3.5">
            <div className="flex items-center justify-between">
              <span className="text-[12.5px] font-medium text-foreground/85">搜索</span>
              {searchMeta && (
                <span className="text-[11.5px] text-muted-foreground num">
                  {searchMeta.count} 条 · {searchMeta.elapsedMs} ms
                </span>
              )}
            </div>
            <div className="flex items-center gap-2">
              <KInput
                className={cn(FIELD_CLS, 'flex-1')}
                placeholder={spec.searchPlaceholder}
                value={searchKw}
                onChange={e => setSearchKw(e.target.value)}
                onKeyDown={e => {
                  if (e.key === 'Enter') {
                    e.preventDefault()
                    void runSearch()
                  }
                }}
              />
              <KButton variant="outline" className="h-9 shrink-0 rounded-xl px-3.5" disabled={searching || saving} onClick={() => void runSearch()}>
                <IconSearch className="h-3.5 w-3.5" />
                {searching ? '搜索中...' : '搜索'}
              </KButton>
            </div>
            {searchErr && (
              <div className="rounded-xl border border-[hsl(var(--destructive)/0.3)] bg-[hsl(var(--destructive-soft))] px-3 py-2 text-[12px] destructive-text">
                {searchErr}
              </div>
            )}
            {searchMeta && searchMeta.count === 0 && !searchErr && !systemSettings.metaAiScrapeEnabled && (
              <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-border/80 bg-subtle/40 px-3 py-2 text-[11.5px] text-muted-foreground">
                <span>未找到匹配结果，可开启内置 AI 智能刮削自动提纯片名与年份后再检索。</span>
                <KButton
                  variant="ghost"
                  size="sm"
                  onClick={() => {
                    onOpenChange(false)
                    setSettingsTab('ai')
                    setRoute('settings')
                  }}
                >
                  前往 AI 设置
                </KButton>
              </div>
            )}
            {searchResults.length > 0 && (
              <div className="max-h-[190px] divide-y divide-border/70 overflow-y-auto rounded-xl border border-border bg-subtle/35">
                {searchResults.slice(0, 10).map((it, idx) => (
                  <div key={`${it.provider}-${it.tmdbId || it.bangumiId || it.doubanId || idx}`} className="flex items-center justify-between gap-3 px-3 py-2 text-[12px]">
                    <div className="min-w-0 flex-1">
                      <div className="truncate font-medium text-foreground">
                        {it.title}
                        {it.year && <span className="ml-1.5 text-muted-foreground num">({it.year})</span>}
                      </div>
                      {it.originalTitle && it.originalTitle !== it.title && (
                        <div className="truncate text-[11px] text-muted-foreground">{it.originalTitle}</div>
                      )}
                    </div>
                    <div className="shrink-0 text-right text-[11px] text-muted-foreground num">
                      {it.mediaType === 'movie' ? '电影' : it.mediaType === 'tv' ? '剧集' : '条目'}
                      {it.tmdbId ? ` · #${it.tmdbId}` : it.bangumiId ? ` · #${it.bangumiId}` : it.doubanId ? ` · #${it.doubanId}` : ''}
                    </div>
                  </div>
                ))}
              </div>
            )}
          </div>
        )}
      </div>
    </KDialog>
  )
}
