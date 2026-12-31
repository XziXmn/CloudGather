import React, { useCallback, useEffect, useState } from 'react'
import { toast } from 'sonner'
import {
  IconChevronDown,
  IconDownload,
  IconEdit,
  IconPlus,
  IconRefresh,
  IconSearch,
  IconTrash,
} from '@/components/icons/AppIcons'
import {
  api,
  type SubscriptionCandidateItem,
  type TGChannelPresetItem,
  type TGSourceChannelItem,
} from '@/lib/api'
import { cn, copyText, hasRedactedValue, maskUrlCredentials } from '@/lib/utils'
import {
  ConfirmModal,
  KButton,
  KCheckbox,
  KDialog,
  KInput,
  KSwitch,
  KTabs,
  StatusText,
  SwitchRow,
} from '@/components/kit/KitPrimitives'
import { KIND_LABEL } from '@/views/subscriptions/constants'

import type { ExtensionItem } from '@/data/store'

type PluginEntry = ExtensionItem

const FIELD_CLS = 'h-10 rounded-xl'

function getFieldVal(ext: PluginEntry | null, key: string, fallback: any = '') {
  if (!ext) return fallback
  const found = ext.fields.find(f => f.k === key)
  return found !== undefined ? found.val : fallback
}

export function TgChannelPluginDialog({
  open,
  onOpenChange,
  plugin,
  hasTgBridgeToken,
  hasTgIngestSecret,
  onSaved,
  onChannelsChange,
}: {
  open: boolean
  onOpenChange: (v: boolean) => void
  plugin: PluginEntry | null
  hasTgBridgeToken: boolean
  hasTgIngestSecret: boolean
  onSaved: (nextEnabled: boolean, cleanedFields: PluginEntry['fields'], bridgeChanged: { tok: boolean; sec: boolean; tokCleared?: boolean }) => void
  onChannelsChange?: (count: number) => void
}) {
  const [tab, setTab] = useState<'channels' | 'conn' | 'test'>('channels')
  const [enabled, setEnabled] = useState(true)
  const [saving, setSaving] = useState(false)

  // Connection & monitor draft
  const [mode, setMode] = useState<'public_web' | 'bridge'>('public_web')
  const [baseUrl, setBaseUrl] = useState('https://t.me/s')
  const [useProxy, setUseProxy] = useState(true)
  const [proxyUrl, setProxyUrl] = useState('')
  const [monitorEnabled, setMonitorEnabled] = useState(true)
  const [monitorIntervalMin, setMonitorIntervalMin] = useState('15')
  const [requestTimeoutSec, setRequestTimeoutSec] = useState('10')
  const [maxPages, setMaxPages] = useState('1')
  const [tgBridgeUrl, setTgBridgeUrl] = useState('')
  const [tgBridgeToken, setTgBridgeToken] = useState('')
  const [tgIngestSecret, setTgIngestSecret] = useState('')
  const [showAdvanced, setShowAdvanced] = useState(false)

  // Channels state
  const [channels, setChannels] = useState<TGSourceChannelItem[]>([])
  const [channelQuery, setChannelQuery] = useState('')
  const [presets, setPresets] = useState<TGChannelPresetItem[]>([])
  const [importingPresets, setImportingPresets] = useState(false)
  const [pollingNow, setPollingNow] = useState(false)

  const [tgEditingId, setTgEditingId] = useState<string | null>(null)
  const [tgChatRef, setTgChatRef] = useState('')
  const [tgTitle, setTgTitle] = useState('')
  const [tgPriority, setTgPriority] = useState('100')
  const [tgTags, setTgTags] = useState<Set<string>>(new Set(['guangya', '123', 'magnet']))
  const [tgEnabled, setTgEnabled] = useState(true)
  const [savingCh, setSavingCh] = useState(false)
  const [togglingIds, setTogglingIds] = useState<Set<string>>(() => new Set())
  const togglingIdsRef = React.useRef<Set<string>>(new Set())
  const loadSeqRef = React.useRef(0)
  const mountedRef = React.useRef(true)
  const busyOpRef = React.useRef(false)
  const savingChRef = React.useRef(false)
  const redactedUrlsRef = React.useRef<Record<string, string>>({})
  const [redactedFlags, setRedactedFlags] = useState<Record<string, boolean>>({})

  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
      loadSeqRef.current += 1
      testReqRef.current += 1
    }
  }, [])
  const [deletingCh, setDeletingCh] = useState(false)
  const [confirmState, setConfirmState] = useState<null | {
    title: string
    desc: string
    confirmText: string
    action: () => Promise<void> | void
  }>(null)

  // Test search state
  const [kw, setKw] = useState('')
  const [searching, setSearching] = useState(false)
  const [results, setResults] = useState<SubscriptionCandidateItem[]>([])
  const testReqRef = React.useRef(0)

  const loadChannels = useCallback(async () => {
    const seq = ++loadSeqRef.current
    try {
      const [list, presetList] = await Promise.all([
        api.listTGChannels(false),
        api.listTGChannelPresets().catch(() => [] as TGChannelPresetItem[]),
      ])
      if (!mountedRef.current || loadSeqRef.current !== seq) return
      setChannels(list)
      setPresets(presetList)
      onChannelsChange?.(list.filter(c => c.enabled).length)
    } catch (e: any) {
      if (mountedRef.current && loadSeqRef.current === seq) toast.error(`读取频道池失败：${e.message}`)
    }
  }, [onChannelsChange])

  useEffect(() => {
    testReqRef.current += 1
    setSearching(false)
    if (!open || !plugin) {
      setConfirmState(null)
      return
    }
    setTab('channels')
    setEnabled(plugin.enabled)
    const m = String(getFieldVal(plugin, 'mode', 'public_web')).toLowerCase() === 'bridge' ? 'bridge' : 'public_web'
    setMode(m)
    const rawBase = String(getFieldVal(plugin, 'baseUrl', 'https://t.me/s'))
    const rawProxy = String(getFieldVal(plugin, 'proxyUrl', ''))
    const rawBridge = String(getFieldVal(plugin, 'tgBridgeUrl', ''))
    const redMap: Record<string, string> = {}
    const redFlags: Record<string, boolean> = {}
    const takeUrl = (k: string, val: string) => {
      if (val && hasRedactedValue(val)) {
        redMap[k] = val
        redFlags[k] = true
        return ''
      }
      return val
    }
    setBaseUrl(takeUrl('baseUrl', rawBase))
    setUseProxy(Boolean(getFieldVal(plugin, 'useProxy', true)))
    setProxyUrl(takeUrl('proxyUrl', rawProxy))
    setMonitorEnabled(Boolean(getFieldVal(plugin, 'monitorEnabled', true)))
    setMonitorIntervalMin(String(getFieldVal(plugin, 'monitorIntervalMin', '15')))
    setRequestTimeoutSec(String(getFieldVal(plugin, 'requestTimeoutSec', '10')))
    setMaxPages(String(getFieldVal(plugin, 'maxPages', '1')))
    setTgBridgeUrl(takeUrl('tgBridgeUrl', rawBridge))
    redactedUrlsRef.current = redMap
    setRedactedFlags(redFlags)
    setTgBridgeToken('')
    setTgIngestSecret('')
    setShowAdvanced(m === 'bridge')
    setKw('')
    setChannelQuery('')
    setResults([])
    resetChForm()
    void loadChannels()
  }, [open, plugin, loadChannels])

  const runTgTest = async () => {
    const query = kw.trim()
    if (!query) { toast.error('请输入关键词'); return }
    const reqId = ++testReqRef.current
    setSearching(true)
    try {
      const res = await api.testDiscoveryProvider('tg', query, 20)
      if (!mountedRef.current || testReqRef.current !== reqId) return
      setResults(res.candidates || [])
      toast.success(`命中 ${res.count} 条候选（${res.durationMs} ms）`)
    } catch (err: any) {
      if (!mountedRef.current || testReqRef.current !== reqId) return
      toast.error(err.message)
    } finally {
      if (mountedRef.current && testReqRef.current === reqId) setSearching(false)
    }
  }

  const resetChForm = () => {
    setTgEditingId(null)
    setTgChatRef('')
    setTgTitle('')
    setTgPriority('100')
    setTgTags(new Set(['guangya', '123', 'magnet']))
    setTgEnabled(true)
  }

  const missingPresetCount = presets.filter(p => !p.added).length

  const handleImportPresets = async () => {
    if (busyOpRef.current) return
    busyOpRef.current = true
    setImportingPresets(true)
    try {
      const res = await api.importTGChannelPresets()
      if (!mountedRef.current) return
      toast.success(
        res.imported > 0
          ? `已导入 ${res.imported} 个推荐公开频道${res.skipped ? `（跳过 ${res.skipped} 个已存在）` : ''}`
          : '推荐频道已全部在频道池中',
      )
      await loadChannels()
    } catch (e: any) {
      if (mountedRef.current) toast.error(`导入失败：${e.message}`)
    } finally {
      busyOpRef.current = false
      if (mountedRef.current) setImportingPresets(false)
    }
  }

  const handlePollNow = async () => {
    if (busyOpRef.current) return
    busyOpRef.current = true
    setPollingNow(true)
    try {
      const res = await api.pollTGChannelsNow()
      if (!mountedRef.current) return
      toast.success(`已更新 ${res.polled} 个频道，发现 ${res.newPosts} 条新帖子`)
      await loadChannels()
    } catch (e: any) {
      if (mountedRef.current) toast.error(`更新失败：${e.message}`)
    } finally {
      busyOpRef.current = false
      if (mountedRef.current) setPollingNow(false)
    }
  }

  const handleSavePlugin = async () => {
    if (!plugin || busyOpRef.current) return
    const cleanBase = baseUrl.trim()
    if (cleanBase && (hasRedactedValue(cleanBase) || !/^https?:\/\/\S+$/i.test(cleanBase))) {
      toast.error('公开预览地址须以 http:// 或 https:// 开头且不含脱敏占位符')
      return
    }
    const cleanBridge = tgBridgeUrl.trim()
    if (cleanBridge && (hasRedactedValue(cleanBridge) || !/^https?:\/\/\S+$/i.test(cleanBridge))) {
      toast.error('外部接口地址须以 http:// 或 https:// 开头且不含脱敏占位符')
      return
    }
    const cleanProxy = proxyUrl.trim()
    if (cleanProxy && (hasRedactedValue(cleanProxy) || !/^(https?|socks5h?):\/\/\S+$/i.test(cleanProxy))) {
      toast.error('代理地址须以 http://、https://、socks5:// 或 socks5h:// 开头且不含脱敏占位符')
      return
    }
    const parseClamped = (raw: string, fallback: number, min: number, max: number) => {
      const t = raw.trim()
      if (t === '') return fallback
      const n = Number(t)
      if (!Number.isFinite(n)) return fallback
      return Math.max(min, Math.min(max, Math.round(n)))
    }
    const cfg: Record<string, any> = {
      mode,
      useProxy,
      monitorEnabled,
      monitorIntervalMin: String(parseClamped(monitorIntervalMin, 15, 5, 180)),
      requestTimeoutSec: String(parseClamped(requestTimeoutSec, 10, 2, 60)),
      maxPages: String(parseClamped(maxPages, 1, 1, 3)),
      baseUrl: cleanBase || redactedUrlsRef.current.baseUrl || 'https://t.me/s',
      proxyUrl: cleanProxy || redactedUrlsRef.current.proxyUrl || '',
      tgBridgeUrl: cleanBridge || redactedUrlsRef.current.tgBridgeUrl || '',
    }
    if (tgBridgeToken.trim()) cfg.tgBridgeToken = tgBridgeToken.trim()
    if (tgIngestSecret.trim()) cfg.tgIngestSecret = tgIngestSecret.trim()
    busyOpRef.current = true
    setSaving(true)
    try {
      await api.savePlugin(plugin.id, enabled, cfg)
      if (!mountedRef.current) return
      const nextRedMap: Record<string, string> = { ...redactedUrlsRef.current }
      const nextRedFlags: Record<string, boolean> = { ...redactedFlags }
      const handleUrl = (k: string, rawTyped: string, fallbackVal: string) => {
        if (!rawTyped && nextRedMap[k]) return nextRedMap[k]
        const masked = maskUrlCredentials(rawTyped || fallbackVal)
        if (hasRedactedValue(masked)) {
          nextRedMap[k] = masked
          nextRedFlags[k] = true
        } else {
          delete nextRedMap[k]
          delete nextRedFlags[k]
        }
        return masked
      }
      const pBase = handleUrl('baseUrl', cleanBase, 'https://t.me/s')
      const pProxy = handleUrl('proxyUrl', cleanProxy, '')
      const pBridge = handleUrl('tgBridgeUrl', cleanBridge, '')
      redactedUrlsRef.current = nextRedMap
      setRedactedFlags(nextRedFlags)
      const cleanedFields = plugin.fields.map(f => {
        if (f.k === 'tgBridgeToken' || f.k === 'tgIngestSecret') return { ...f, val: '' }
        if (f.k === 'baseUrl') return { ...f, val: pBase }
        if (f.k === 'proxyUrl') return { ...f, val: pProxy }
        if (f.k === 'tgBridgeUrl') return { ...f, val: pBridge }
        if (f.k in cfg) return { ...f, val: cfg[f.k] }
        return f
      })
      const prevBridgeRaw = String(getFieldVal(plugin, 'tgBridgeUrl', '') || '').trim()
      const normOrigin = (raw: string) => {
        try {
          const u = new URL(raw)
          return `${u.protocol}//${u.host}`.toLowerCase()
        } catch {
          return raw.replace(/\/+$/, '').toLowerCase()
        }
      }
      const nextBridgeFinal = String(cfg.tgBridgeUrl || '').trim()
      const bridgeOriginChanged = Boolean(prevBridgeRaw) && (!nextBridgeFinal || normOrigin(prevBridgeRaw) !== normOrigin(nextBridgeFinal))
      onSaved(enabled, cleanedFields, {
        tok: Boolean(tgBridgeToken.trim()),
        sec: Boolean(tgIngestSecret.trim()),
        tokCleared: bridgeOriginChanged && !tgBridgeToken.trim(),
      })
      setTgBridgeToken('')
      setTgIngestSecret('')
      toast.success('Telegram频道 配置已保存')
      onOpenChange(false)
    } catch (e: any) {
      if (mountedRef.current) toast.error(e.message)
    } finally {
      busyOpRef.current = false
      if (mountedRef.current) setSaving(false)
    }
  }

  const isDialogBusy = saving || savingCh || deletingCh || importingPresets || pollingNow || togglingIds.size > 0
  const isTopActionBusy = saving || importingPresets || pollingNow

  return (
    <>
      <KDialog
        open={open}
        onOpenChange={v => {
          if (!v && isDialogBusy) return
          onOpenChange(v)
        }}
        title="Telegram频道"
        subtitle="直连公开 Telegram 频道检索与增量监控，覆盖网盘、磁力与秒传"
        className="!w-[min(760px,calc(100vw-24px))] sm:h-[min(720px,calc(100vh-48px))]"
        footer={
          <>
            <div className="flex items-center gap-2.5 text-[13px]">
              <KSwitch checked={enabled} onCheckedChange={setEnabled} aria-label="启用或停用 Telegram频道" />
              <span>{enabled ? '已启用' : '已停用'}</span>
            </div>
            <div className="flex items-center gap-2">
              <KButton variant="outline" className="h-9 rounded-xl px-4" disabled={isDialogBusy} onClick={() => onOpenChange(false)}>
                关闭
              </KButton>
              <KButton variant="primary" className="h-9 rounded-xl px-5" disabled={isTopActionBusy} onClick={() => void handleSavePlugin()}>
                {saving ? '保存中...' : '保存配置'}
              </KButton>
            </div>
          </>
        }
      >
        <div className="min-h-0 flex-1 overflow-y-auto px-6 py-4 [scrollbar-gutter:stable]">
          <KTabs
            variant="underline"
            value={tab}
            onValueChange={v => setTab(v as 'channels' | 'conn' | 'test')}
            layoutId="tg-plugin-tabs"
            items={[
              { value: 'channels', label: '频道池', count: channels.length },
              { value: 'conn', label: '连接与监控' },
              { value: 'test', label: '搜索' },
            ]}
          />

          {tab === 'channels' && (
            <div className="mt-5 space-y-5">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <p className="text-[12.5px] text-muted-foreground">
                  精选 123盘、光鸭与磁力公开频道，可一键导入或手动添加
                </p>
                <div className="flex flex-wrap items-center gap-2">
                  <KButton variant="outline" size="sm" disabled={isTopActionBusy || channels.length === 0} onClick={() => void handlePollNow()}>
                    <IconRefresh className={cn('h-3.5 w-3.5', pollingNow && 'animate-spin')} /> 立即更新
                  </KButton>
                  <KButton variant="primary" size="sm" disabled={isTopActionBusy} onClick={() => void handleImportPresets()}>
                    <IconDownload className="h-3.5 w-3.5" />
                    {importingPresets
                      ? '导入中...'
                      : missingPresetCount > 0
                        ? `一键导入推荐频道 (${missingPresetCount})`
                        : '推荐频道已全部导入'}
                  </KButton>
                </div>
              </div>

              <div className="space-y-3.5 rounded-2xl border border-border/75 bg-subtle/60 p-4">
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                  <div className="space-y-1">
                    <label htmlFor="tg-ch-ref" className="text-[12px] font-medium text-foreground/80">频道 ID</label>
                    <KInput id="tg-ch-ref" className={cn(FIELD_CLS, 'font-mono text-[13px]')} value={tgChatRef} onChange={e => setTgChatRef(e.target.value)} placeholder="@duck_pan" />
                  </div>
                  <div className="space-y-1">
                    <label htmlFor="tg-ch-title" className="text-[12px] font-medium text-foreground/80">备注名称</label>
                    <KInput id="tg-ch-title" className={FIELD_CLS} value={tgTitle} onChange={e => setTgTitle(e.target.value)} placeholder="光鸭资源频道" />
                  </div>
                  <div className="space-y-1">
                    <label htmlFor="tg-ch-prio" className="text-[12px] font-medium text-foreground/80">优先级</label>
                    <KInput id="tg-ch-prio" type="number" className={cn(FIELD_CLS, 'num')} value={tgPriority} onChange={e => setTgPriority(e.target.value)} />
                  </div>
                </div>
                <div className="flex flex-wrap items-center justify-between gap-3">
                  <div className="flex flex-wrap items-center gap-4 text-[12.5px]">
                    {(['guangya', '123', 'magnet'] as const).map(tag => (
                      <label key={tag} className="inline-flex cursor-pointer items-center gap-1.5 text-muted-foreground hover:text-foreground">
                        <KCheckbox
                          checked={tgTags.has(tag)}
                          onCheckedChange={checked => {
                            setTgTags(prev => {
                              const next = new Set(prev)
                              if (checked) next.add(tag)
                              else next.delete(tag)
                              return next
                            })
                          }}
                        />
                        <span>{tag === 'guangya' ? '光鸭' : tag === '123' ? '123盘' : '磁力'}</span>
                      </label>
                    ))}
                    <label className="inline-flex cursor-pointer items-center gap-1.5 text-muted-foreground hover:text-foreground">
                      <KCheckbox checked={tgEnabled} onCheckedChange={setTgEnabled} />
                      <span>启用</span>
                    </label>
                  </div>
                  <div className="flex items-center gap-2">
                    {tgEditingId && (
                      <KButton variant="outline" size="sm" onClick={resetChForm}>
                        取消编辑
                      </KButton>
                    )}
                    <KButton
                      variant="outline"
                      size="sm"
                      disabled={savingCh}
                      onClick={async () => {
                        if (savingChRef.current) return
                        const ref = tgChatRef.trim()
                        if (!ref) { toast.error('请输入频道 ID'); return }
                        const rawP = tgPriority.trim()
                        const prio = rawP === '' ? 100 : Number(rawP)
                        if (!Number.isInteger(prio) || prio < 0 || prio > 9999) {
                          toast.error('优先级须为 0–9999 之间的整数')
                          return
                        }
                        savingChRef.current = true
                        setSavingCh(true)
                        try {
                          await api.upsertTGChannel({
                            ...(tgEditingId ? { id: tgEditingId } : {}),
                            chatRef: ref,
                            title: tgTitle.trim() || ref,
                            priority: prio,
                            driveTags: Array.from(tgTags),
                            enabled: tgEnabled,
                          })
                          if (!mountedRef.current) return
                          toast.success(tgEditingId ? '已更新频道' : '已加入频道池')
                          resetChForm()
                          await loadChannels()
                        } catch (e: any) {
                          if (mountedRef.current) toast.error(e.message)
                        } finally {
                          savingChRef.current = false
                          if (mountedRef.current) setSavingCh(false)
                        }
                      }}
                    >
                      <IconPlus className="h-3.5 w-3.5" /> {savingCh ? '保存中...' : tgEditingId ? '保存修改' : '加入频道池'}
                    </KButton>
                  </div>
                </div>
              </div>

              {channels.length === 0 ? (
                <div className="rounded-xl border border-dashed border-border py-10 text-center text-[13px] text-muted-foreground">
                  暂未添加公开频道，点击右上角「一键导入推荐频道」即可开箱使用
                </div>
              ) : (
                <div className="space-y-2.5">
                  <KInput
                    aria-label="筛选频道 ID 或备注名称"
                    className="h-9 rounded-xl text-[12.5px]"
                    value={channelQuery}
                    onChange={e => setChannelQuery(e.target.value)}
                    placeholder="筛选频道 ID 或备注名称..."
                  />
                  {(() => {
                    const q = channelQuery.trim().toLowerCase()
                    const visibleChannels = q
                      ? channels.filter(ch => `${ch.chatRef} ${ch.title || ''}`.toLowerCase().includes(q))
                      : channels
                    if (visibleChannels.length === 0) {
                      return (
                        <div className="rounded-xl border border-dashed border-border py-8 text-center text-[12.5px] text-muted-foreground">
                          没有匹配的频道
                        </div>
                      )
                    }
                    return (
                      <div className="max-h-[280px] divide-y divide-border/70 overflow-y-auto rounded-xl border border-border">
                        {visibleChannels.map(ch => (
                    <div key={ch.id} className="flex flex-wrap items-center justify-between gap-3 px-4 py-2.5 text-[13px]">
                      <div className="min-w-0 flex-1 space-y-0.5">
                        <div className="flex flex-wrap items-center gap-2">
                          <span className="font-mono font-medium text-foreground">{ch.chatRef}</span>
                          {ch.title && ch.title !== ch.chatRef && <span className="text-[12px] text-muted-foreground">{ch.title}</span>}
                          <span className="text-[11px] text-muted-foreground num">优先级 {ch.priority}</span>
                        </div>
                        <div className="flex flex-wrap items-center gap-1.5 text-[11px] text-muted-foreground">
                          {(ch.driveTags || []).map(t => (
                            <span key={t} className="rounded bg-muted px-1.5 py-0.5 font-medium">
                              {t === 'guangya' ? '光鸭' : t === '123' ? '123盘' : t === 'magnet' ? '磁力' : t}
                            </span>
                          ))}
                          {ch.lastCheckedAt && <span>· 上次更新 {ch.lastCheckedAt.slice(5, 16).replace('T', ' ')}</span>}
                          {ch.lastError && <StatusText tone="warning">{ch.lastError}</StatusText>}
                        </div>
                      </div>
                      <div className="flex shrink-0 items-center gap-2">
                        <KSwitch
                          checked={ch.enabled}
                          disabled={togglingIds.has(ch.id)}
                          aria-label={`启用或停用频道 ${ch.chatRef}`}
                          onCheckedChange={async checked => {
                            if (togglingIdsRef.current.has(ch.id)) return
                            togglingIdsRef.current.add(ch.id)
                            setTogglingIds(prev => new Set(prev).add(ch.id))
                            try {
                              await api.upsertTGChannel({
                                id: ch.id,
                                chatRef: ch.chatRef,
                                title: ch.title,
                                driveTags: ch.driveTags,
                                priority: ch.priority,
                                enabled: checked,
                              })
                              if (mountedRef.current) await loadChannels()
                            } catch (e: any) {
                              if (mountedRef.current) toast.error(e.message)
                            } finally {
                              togglingIdsRef.current.delete(ch.id)
                              if (mountedRef.current) {
                                setTogglingIds(prev => {
                                  const next = new Set(prev)
                                  next.delete(ch.id)
                                  return next
                                })
                              }
                            }
                          }}
                        />
                        <button
                          type="button"
                          title="编辑"
                          aria-label={`编辑频道 ${ch.chatRef}`}
                          onClick={() => {
                            setTgEditingId(ch.id)
                            setTgChatRef(ch.chatRef)
                            setTgTitle(ch.title || '')
                            setTgPriority(String(ch.priority))
                            setTgTags(new Set(ch.driveTags || []))
                            setTgEnabled(ch.enabled)
                          }}
                          className="rounded-lg p-1.5 text-muted-foreground hover:bg-muted hover:text-foreground"
                        >
                          <IconEdit className="h-3.5 w-3.5" />
                        </button>
                        <button
                          type="button"
                          title="移除"
                          aria-label={`移除频道 ${ch.chatRef}`}
                          onClick={() => {
                            setConfirmState({
                              title: '移除 Telegram 频道',
                              desc: `确定从频道池移除「${ch.chatRef}」吗？`,
                              confirmText: '确认移除',
                              action: async () => {
                                if (deletingCh) return
                                setDeletingCh(true)
                                try {
                                  await api.deleteTGChannel(ch.id)
                                  if (!mountedRef.current) return
                                  if (tgEditingId === ch.id) resetChForm()
                                  await loadChannels()
                                  if (!mountedRef.current) return
                                  setConfirmState(null)
                                  toast.success('已移除频道')
                                } catch (e: any) {
                                  if (mountedRef.current) toast.error(e.message)
                                } finally {
                                  if (mountedRef.current) setDeletingCh(false)
                                }
                              },
                            })
                          }}
                          className="rounded-lg p-1.5 text-muted-foreground hover:bg-[hsl(var(--destructive-soft))] hover:destructive-text"
                        >
                          <IconTrash className="h-3.5 w-3.5" />
                        </button>
                      </div>
                    </div>
                        ))}
                      </div>
                    )
                  })()}
                </div>
              )}
            </div>
          )}

          {tab === 'conn' && (
            <div className="mt-5 space-y-5">
              <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
                <div className="space-y-1.5">
                  <div className="flex items-center justify-between gap-2">
                    <label htmlFor="tg-base-url" className="text-[12.5px] font-medium text-foreground/80">公开频道预览地址</label>
                    {redactedFlags.baseUrl && (
                      <button type="button" onClick={() => { delete redactedUrlsRef.current.baseUrl; setRedactedFlags(p => { const n = { ...p }; delete n.baseUrl; return n }) }} className="text-[11.5px] text-muted-foreground hover:text-foreground">清空</button>
                    )}
                  </div>
                  <KInput id="tg-base-url" className={cn(FIELD_CLS, 'font-mono text-[13px]')} value={baseUrl} onChange={e => setBaseUrl(e.target.value)} placeholder={redactedFlags.baseUrl ? '已配置（含凭据），留空保持不变' : 'https://t.me/s'} />
                </div>
                <div className="space-y-1.5">
                  <div className="flex items-center justify-between gap-2">
                    <label htmlFor="tg-proxy-url" className="text-[12.5px] font-medium text-foreground/80">独立代理地址（可选）</label>
                    {redactedFlags.proxyUrl && (
                      <button type="button" onClick={() => { delete redactedUrlsRef.current.proxyUrl; setRedactedFlags(p => { const n = { ...p }; delete n.proxyUrl; return n }) }} className="text-[11.5px] text-muted-foreground hover:text-foreground">清空</button>
                    )}
                  </div>
                  <KInput id="tg-proxy-url" className={cn(FIELD_CLS, 'font-mono text-[13px]')} value={proxyUrl} onChange={e => setProxyUrl(e.target.value)} placeholder={redactedFlags.proxyUrl ? '已配置（含凭据），留空保持不变' : (useProxy ? '留空则跟随全局代理' : '留空则直连')} />
                </div>
                {monitorEnabled && (
                  <div className="space-y-1.5">
                    <label htmlFor="tg-interval" className="text-[12.5px] font-medium text-foreground/80">自动检查间隔（5–180 分钟）</label>
                    <KInput id="tg-interval" type="number" min={5} max={180} className={cn(FIELD_CLS, 'num')} value={monitorIntervalMin} onChange={e => setMonitorIntervalMin(e.target.value)} />
                  </div>
                )}
                <div className="space-y-1.5">
                  <label htmlFor="tg-timeout" className="text-[12.5px] font-medium text-foreground/80">单频道超时（2–60 秒）</label>
                  <KInput id="tg-timeout" type="number" min={2} max={60} className={cn(FIELD_CLS, 'num')} value={requestTimeoutSec} onChange={e => setRequestTimeoutSec(e.target.value)} placeholder="10" />
                </div>
                <div className="space-y-1.5">
                  <label htmlFor="tg-max-pages" className="text-[12.5px] font-medium text-foreground/80">翻页深度（1–3 页）</label>
                  <KInput id="tg-max-pages" type="number" min={1} max={3} className={cn(FIELD_CLS, 'num')} value={maxPages} onChange={e => setMaxPages(e.target.value)} placeholder="1" />
                </div>
              </div>

              <div className="border-t border-border/60 pt-2">
                <SwitchRow title="复用全局网络代理" desc="开启后跟随「设置 → 常规」中的全局代理" checked={useProxy} onCheckedChange={setUseProxy} />
                <SwitchRow title="开启公开频道定时增量监控" desc="按间隔拉取频道最新帖子并自动唤醒匹配的追更订阅" checked={monitorEnabled} onCheckedChange={setMonitorEnabled} />
              </div>

              <div className="rounded-xl border border-border/80 bg-subtle/30">
                <button
                  type="button"
                  aria-expanded={showAdvanced}
                  onClick={() => setShowAdvanced(v => !v)}
                  className="flex w-full items-center justify-between px-4 py-3 text-left text-[13px] font-medium text-foreground/85 hover:text-foreground"
                >
                  <span>高级：外部接口模式（私密频道专用）</span>
                  <IconChevronDown className={cn('h-4 w-4 text-muted-foreground transition-transform', showAdvanced && 'rotate-180')} />
                </button>
                {showAdvanced && (
                  <div className="space-y-4 border-t border-border/70 px-4 py-4">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="text-[12.5px] text-muted-foreground">检索模式：</span>
                      <KButton variant={mode === 'public_web' ? 'primary' : 'outline'} size="sm" onClick={() => setMode('public_web')}>
                        公开直连（推荐）
                      </KButton>
                      <KButton variant={mode === 'bridge' ? 'primary' : 'outline'} size="sm" onClick={() => setMode('bridge')}>
                        外部接口
                      </KButton>
                    </div>
                    {mode === 'bridge' && (
                      <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
                        <div className="space-y-1.5 sm:col-span-2">
                          <div className="flex items-center justify-between gap-2">
                            <label htmlFor="tg-bridge-url" className="text-[12px] font-medium text-foreground/80">外部接口地址</label>
                            {redactedFlags.tgBridgeUrl && (
                              <button type="button" onClick={() => { delete redactedUrlsRef.current.tgBridgeUrl; setRedactedFlags(p => { const n = { ...p }; delete n.tgBridgeUrl; return n }) }} className="text-[11.5px] text-muted-foreground hover:text-foreground">清空</button>
                            )}
                          </div>
                          <KInput id="tg-bridge-url" className={cn(FIELD_CLS, 'font-mono text-[13px]')} value={tgBridgeUrl} onChange={e => setTgBridgeUrl(e.target.value)} placeholder={redactedFlags.tgBridgeUrl ? '已配置（含凭据），留空保持不变' : 'http://127.0.0.1:19090'} />
                        </div>
                        <div className="space-y-1.5">
                          <label htmlFor="tg-bridge-token" className="text-[12px] font-medium text-foreground/80">接口鉴权密钥</label>
                          <KInput id="tg-bridge-token" type="password" className={FIELD_CLS} value={tgBridgeToken} onChange={e => setTgBridgeToken(e.target.value)} placeholder={hasTgBridgeToken ? '已配置，留空保持不变' : '留空'} />
                        </div>
                        <div className="space-y-1.5">
                          <label htmlFor="tg-ingest-secret" className="text-[12px] font-medium text-foreground/80">外部推送入站密钥</label>
                          <KInput id="tg-ingest-secret" type="password" className={FIELD_CLS} value={tgIngestSecret} onChange={e => setTgIngestSecret(e.target.value)} placeholder={hasTgIngestSecret ? '已配置，留空保持不变' : '留空'} />
                        </div>
                      </div>
                    )}
                  </div>
                )}
              </div>
            </div>
          )}

          {tab === 'test' && (
            <div className="mt-5 space-y-4">
              <div className="flex items-center gap-2">
                <KInput
                  aria-label="搜索公开频道资源"
                  className={FIELD_CLS}
                  value={kw}
                  onChange={e => setKw(e.target.value)}
                  onKeyDown={e => {
                    if (e.key === 'Enter' && !searching) {
                      void runTgTest()
                    }
                  }}
                  placeholder="输入片名搜索公开频道资源..."
                />
                <KButton
                  variant="primary"
                  className="h-10 shrink-0 rounded-xl px-4"
                  disabled={searching}
                  onClick={() => void runTgTest()}
                >
                  <IconSearch className="h-3.5 w-3.5" /> {searching ? '搜索中...' : '搜索'}
                </KButton>
              </div>
              {results.length === 0 ? (
                <div className="rounded-xl border border-dashed border-border py-10 text-center text-[13px] text-muted-foreground">
                  输入片名并点击搜索，查看公开频道解析结果
                </div>
              ) : (
                <div className="max-h-[280px] divide-y divide-border/70 overflow-y-auto rounded-xl border border-border">
                  {results.map((r, idx) => (
                    <div key={r.fingerprint || `${r.origin}:${r.kind}:${r.url}:${idx}`} className="flex items-start justify-between gap-3 px-4 py-3 text-[12.5px]">
                      <div className="min-w-0 flex-1 space-y-1">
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
          )}
        </div>
      </KDialog>

      <ConfirmModal
        open={Boolean(confirmState)}
        danger
        onCancel={() => setConfirmState(null)}
        title={confirmState?.title || ''}
        desc={confirmState?.desc || ''}
        confirmText={confirmState?.confirmText || '确认'}
        onConfirm={async () => {
          const fn = confirmState?.action
          try {
            if (fn) await fn()
          } finally {
            setConfirmState(null)
          }
        }}
      />
    </>
  )
}
