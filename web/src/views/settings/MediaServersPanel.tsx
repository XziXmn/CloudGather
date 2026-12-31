import { useEffect, useRef, useState } from 'react'
import { toast } from 'sonner'
import { IconPlus } from '@/components/icons/AppIcons'
import { useApp } from '@/data/store'
import { api } from '@/lib/api'
import { cn, hasRedactedValue, normalizeBaseUrl } from '@/lib/utils'
import {
  KButton,
  KDialog,
  KInput,
  KSelect,
  KSwitch,
  StatusText,
  SwitchRow,
} from '@/components/kit/KitPrimitives'
import { SettingsCard, SettingsField, SettingsPageHeader } from './SettingsPrimitives'

const DEFAULT_MS_HOST: Record<string, string> = {
  emby: 'http://127.0.0.1:8096',
  jellyfin: 'http://127.0.0.1:8096',
  fnos: 'http://127.0.0.1:5666',
  plex: 'http://127.0.0.1:32400',
}

export const MS_TYPE_LABEL: Record<string, string> = {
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

export function MediaServersPanel({
  extFnosEnabled,
  setExtFnosEnabled,
  extFnosDebounce,
  setExtFnosDebounce,
  extFnosHost,
  setExtFnosHost,
  extFnosToken,
  setExtFnosToken,
  hasRedactedFnosHost,
  onClearRedactedFnosHost,
  saveAbsorbedPlugin,
  onConfirm,
}: {
  extFnosEnabled: boolean
  setExtFnosEnabled: (v: boolean) => void
  extFnosDebounce: string
  setExtFnosDebounce: (v: string) => void
  extFnosHost: string
  setExtFnosHost: (v: string) => void
  extFnosToken: string
  setExtFnosToken: (v: string) => void
  hasRedactedFnosHost?: boolean
  onClearRedactedFnosHost?: () => void
  saveAbsorbedPlugin: (id: 'ext_delay' | 'ext_scan' | 'ext_fnos', enabled: boolean, cfg: Record<string, any>, label: string) => void
  onConfirm: (cfg: {
    title: string
    desc: string
    confirmText: string
    action: () => void | boolean | Promise<void | boolean>
  }) => void
}) {
  const { mediaServers, setMediaServers, setMediaWarp, setMediaWarpStats } = useApp()

  const [msAddOpen, setMsAddOpen] = useState(false)
  const [msEditingId, setMsEditingId] = useState<string | null>(null)
  const [msEditingHasKey, setMsEditingHasKey] = useState(false)
  const [msEditingOrigHost, setMsEditingOrigHost] = useState('')
  const [msEditingRedactedHost, setMsEditingRedactedHost] = useState(false)
  const [msDraft, setMsDraft] = useState({ name: '', type: 'emby', host: 'http://127.0.0.1:8096', apiKey: '', autoRefresh: true })
  const [savingMs, setSavingMs] = useState(false)
  const [testingMsIds, setTestingMsIds] = useState<Set<string>>(new Set())
  const [refreshingMsIds, setRefreshingMsIds] = useState<Set<string>>(new Set())
  const [togglingMsIds, setTogglingMsIds] = useState<string[]>([])
  const msQueueRef = useRef<Promise<unknown>>(Promise.resolve())
  const mwSyncSeqRef = useRef(0)
  const testingIdsRef = useRef<Set<string>>(new Set())
  const refreshingIdsRef = useRef<Set<string>>(new Set())
  const togglingIdsRef = useRef<Set<string>>(new Set())
  const mediaServersRef = useRef(mediaServers)
  mediaServersRef.current = mediaServers
  const savingMsRef = useRef(false)
  const mountedRef = useRef(true)

  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
      mwSyncSeqRef.current += 1
    }
  }, [])

  const enqueueOp = (
    op: () => Promise<typeof mediaServers>,
    opts?: { syncMediaWarp?: boolean },
  ): Promise<boolean> => {
    const run = async (): Promise<boolean> => {
      try {
        const saved = await op()
        setMediaServers(saved)
        if (opts?.syncMediaWarp) {
          const seq = ++mwSyncSeqRef.current
          api.getMediaWarp()
            .then(r => {
              if (!mountedRef.current || mwSyncSeqRef.current !== seq) return
              if (r?.settings) setMediaWarp(r.settings)
              if (r?.stats) setMediaWarpStats(r.stats)
            })
            .catch(() => {})
        }
        return true
      } catch (e: any) {
        try {
          const fresh = await api.listMediaServers()
          if (Array.isArray(fresh)) setMediaServers(fresh)
        } catch { /* keep existing */ }
        toast.error(e?.message || '保存媒体服务器失败')
        return false
      }
    }
    const chained = msQueueRef.current.then(run, run)
    msQueueRef.current = chained.then(() => undefined, () => undefined)
    return chained
  }

  return (
    <div className="space-y-4">
      <SettingsPageHeader
        title="媒体服务器"
        desc="连接 Emby、Jellyfin、飞牛影视或 Plex，用于入库后定向刷新与播放反代。"
        action={
          <KButton variant="primary" size="sm" onClick={() => { setMsEditingId(null); setMsEditingHasKey(false); setMsEditingOrigHost(''); setMsEditingRedactedHost(false); setMsDraft({ name: '', type: 'emby', host: 'http://127.0.0.1:8096', apiKey: '', autoRefresh: true }); setMsAddOpen(true) }}>
            <IconPlus className="h-3.5 w-3.5" /> 添加服务器
          </KButton>
        }
      />

      <div className="soft-card divide-y divide-border/75 overflow-hidden">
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
                  const rawH = ms.host || ''
                  const isRed = hasRedactedValue(rawH)
                  setMsEditingId(ms.id)
                  setMsEditingHasKey(Boolean(ms.hasApiKey))
                  setMsEditingOrigHost(rawH)
                  setMsEditingRedactedHost(isRed)
                  setMsDraft({ name: ms.name, type: ms.type, host: isRed ? '' : rawH, apiKey: '', autoRefresh: ms.autoRefresh })
                  setMsAddOpen(true)
                }}
              >
                编辑
              </KButton>
              <KButton
                variant="outline"
                size="sm"
                disabled={testingMsIds.has(ms.id)}
                onClick={async () => {
                  if (testingIdsRef.current.has(ms.id)) return
                  testingIdsRef.current.add(ms.id)
                  setTestingMsIds(prev => new Set(prev).add(ms.id))
                  try {
                    const res = await api.testMediaServer(ms.id)
                    if (!mountedRef.current) return
                    if (res.ok) {
                      setMediaServers(p => p.map(x => (x.id === ms.id ? { ...x, status: 'online' } : x)))
                      toast.success(`「${ms.name}」连通正常，延时 ${res.latency}`)
                    } else {
                      setMediaServers(p => p.map(x => (x.id === ms.id ? { ...x, status: 'error' } : x)))
                      toast.warning(`「${ms.name}」连接失败：${res.error}`)
                    }
                  } catch (e: any) { if (mountedRef.current) toast.error(e.message) }
                  finally {
                    testingIdsRef.current.delete(ms.id)
                    if (mountedRef.current) {
                      setTestingMsIds(prev => {
                        const next = new Set(prev)
                        next.delete(ms.id)
                        return next
                      })
                    }
                  }
                }}
              >
                {testingMsIds.has(ms.id) ? '测试中...' : '测试'}
              </KButton>
              <KButton
                variant="outline"
                size="sm"
                disabled={refreshingMsIds.has(ms.id)}
                onClick={async () => {
                  if (refreshingIdsRef.current.has(ms.id)) return
                  refreshingIdsRef.current.add(ms.id)
                  setRefreshingMsIds(prev => new Set(prev).add(ms.id))
                  try { await api.refreshMediaServer(ms.id, ''); if (mountedRef.current) toast.success(`已向「${ms.name}」发送刷新请求`) }
                  catch (e: any) { if (mountedRef.current) toast.error(e.message) }
                  finally {
                    refreshingIdsRef.current.delete(ms.id)
                    if (mountedRef.current) {
                      setRefreshingMsIds(prev => {
                        const next = new Set(prev)
                        next.delete(ms.id)
                        return next
                      })
                    }
                  }
                }}
              >
                {refreshingMsIds.has(ms.id) ? '刷新中...' : '刷新'}
              </KButton>
              <KButton variant="ghost" size="sm" className="destructive-text" disabled={savingMs} onClick={() => onConfirm({
                title: `移除媒体服务器「${ms.name}」`,
                desc: '移除后关联任务将不再自动刷新该媒体服务器，确定继续吗？',
                confirmText: '确认移除',
                action: async () => {
                  const ok = await enqueueOp(() => api.deleteMediaServer(ms.id), { syncMediaWarp: true })
                  if (!ok) return false
                  toast.success(`已移除「${ms.name}」`)
                },
              })}>移除</KButton>
              <div className="flex items-center gap-1.5 pl-1 text-[12px] text-muted-foreground">
                <span>自动刷新</span>
                <KSwitch
                  checked={ms.autoRefresh}
                  disabled={togglingMsIds.includes(ms.id) || savingMs}
                  aria-label={`任务完成后自动刷新 ${ms.name}`}
                  onCheckedChange={async v => {
                    if (togglingIdsRef.current.has(ms.id) || savingMsRef.current) return
                    togglingIdsRef.current.add(ms.id)
                    setTogglingMsIds(ids => [...ids, ms.id])
                    const latest = mediaServersRef.current.find(x => x.id === ms.id) || ms
                    await enqueueOp(() => api.upsertMediaServer({ ...latest, autoRefresh: v }))
                    togglingIdsRef.current.delete(ms.id)
                    if (mountedRef.current) setTogglingMsIds(ids => ids.filter(id => id !== ms.id))
                  }}
                />
              </div>
            </div>
          </div>
        ))}
      </div>

      <SettingsCard
        title="飞牛影视增量刷新"
        desc="任务完成后通知飞牛影视增量扫描对应媒体库目录。"
        action={
          <KSwitch
            checked={extFnosEnabled}
            aria-label="启用飞牛影视增量刷新"
            onCheckedChange={v => {
              setExtFnosEnabled(v)
              void saveAbsorbedPlugin('ext_fnos', v, { debounce: extFnosDebounce, host: extFnosHost, token: extFnosToken }, '飞牛影视刷新')
            }}
          />
        }
      >
        <div className={cn('grid grid-cols-1 gap-4 sm:grid-cols-3', !extFnosEnabled && 'opacity-55')}>
          <SettingsField label="合并等待（秒）" htmlFor="fnos-debounce-input">
            <KInput
              id="fnos-debounce-input"
              type="number"
              min={0}
              max={3600}
              disabled={!extFnosEnabled}
              className="num"
              value={extFnosDebounce}
              onChange={e => setExtFnosDebounce(e.target.value)}
              onBlur={() => void saveAbsorbedPlugin('ext_fnos', extFnosEnabled, { debounce: extFnosDebounce, host: extFnosHost, token: extFnosToken }, '飞牛影视刷新')}
            />
          </SettingsField>
          <SettingsField
            label="飞牛影视地址（可选）"
            htmlFor="fnos-host-input"
            action={hasRedactedFnosHost && onClearRedactedFnosHost ? (
              <button type="button" onClick={onClearRedactedFnosHost} className="text-[11.5px] text-muted-foreground hover:text-foreground">清空</button>
            ) : undefined}
          >
            <KInput
              id="fnos-host-input"
              disabled={!extFnosEnabled}
              className="font-mono text-[12px]"
              placeholder={hasRedactedFnosHost ? '已配置（含凭据），留空保持不变' : '留空复用上方媒体服务器'}
              value={extFnosHost}
              onChange={e => setExtFnosHost(e.target.value)}
              onBlur={() => void saveAbsorbedPlugin('ext_fnos', extFnosEnabled, { debounce: extFnosDebounce, host: extFnosHost, token: extFnosToken }, '飞牛影视刷新')}
            />
          </SettingsField>
          <SettingsField label="访问令牌（可选）" htmlFor="fnos-token-input">
            <KInput
              id="fnos-token-input"
              type="password"
              disabled={!extFnosEnabled}
              className="font-mono text-[12px]"
              placeholder="留空不修改"
              value={extFnosToken}
              onChange={e => setExtFnosToken(e.target.value)}
              onBlur={() => void saveAbsorbedPlugin('ext_fnos', extFnosEnabled, { debounce: extFnosDebounce, host: extFnosHost, token: extFnosToken }, '飞牛影视刷新')}
            />
          </SettingsField>
        </div>
      </SettingsCard>

      <KDialog
        open={msAddOpen}
        onOpenChange={v => {
          if (!v && savingMs) return
          setMsAddOpen(v)
        }}
        title={msEditingId ? '编辑媒体服务器' : '添加媒体服务器'}
        className="!w-[min(460px,calc(100vw-24px))]"
        footer={
          <>
            <span />
            <div className="flex gap-2">
              <KButton variant="outline" disabled={savingMs} onClick={() => setMsAddOpen(false)}>取消</KButton>
              <KButton
                variant="primary"
                disabled={savingMs}
                onClick={async () => {
                  if (savingMsRef.current || savingMs) return
                  const typedHost = msDraft.host.trim()
                  if (typedHost && hasRedactedValue(typedHost)) {
                    toast.error('服务器地址不能包含脱敏占位符，请留空保持不变或输入完整新地址')
                    return
                  }
                  const host = typedHost || (msEditingRedactedHost ? msEditingOrigHost : '')
                  if (!host) { toast.error('请填写服务器地址'); return }
                  if (!/^https?:\/\/\S+/i.test(host)) { toast.error('服务器地址须以 http:// 或 https:// 开头'); return }
                  const hostChanged = Boolean(msEditingId && msEditingHasKey && typedHost && normalizeBaseUrl(typedHost) !== normalizeBaseUrl(msEditingOrigHost))
                  if (hostChanged && !msDraft.apiKey.trim()) {
                    toast.error('修改服务器地址后需重新填写 API 密钥（安全策略禁止跨地址复用）')
                    return
                  }
                  const prevItem = msEditingId ? mediaServers.find(x => x.id === msEditingId) : null
                  const trimmedKey = msDraft.apiKey.trim()
                  const item = {
                    id: msEditingId || 'ms_' + Date.now(),
                    name: msDraft.name.trim() || (MS_TYPE_LABEL[msDraft.type] || msDraft.type.toUpperCase()),
                    type: msDraft.type,
                    host,
                    ...(trimmedKey ? { apiKey: trimmedKey } : {}),
                    autoRefresh: msDraft.autoRefresh,
                    status: prevItem ? prevItem.status : ('idle' as const),
                  }
                  savingMsRef.current = true
                  setSavingMs(true)
                  try {
                    const ok = await enqueueOp(() => api.upsertMediaServer(item), { syncMediaWarp: true })
                    if (!ok) return
                    if (mountedRef.current) setMsAddOpen(false)
                    toast.success(msEditingId ? `已保存媒体服务器「${item.name}」` : `已添加媒体服务器「${item.name}」`)
                  } finally {
                    savingMsRef.current = false
                    if (mountedRef.current) setSavingMs(false)
                  }
                }}
              >
                {savingMs ? '保存中...' : '保存服务器'}
              </KButton>
            </div>
          </>
        }
      >
        <div className="min-h-0 flex-1 space-y-3 overflow-y-auto p-5">
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <div className="space-y-1">
              <label htmlFor="ms-name-input" className="text-[12.5px] font-medium text-muted-foreground">名称</label>
              <KInput id="ms-name-input" value={msDraft.name} onChange={e => setMsDraft(d => ({ ...d, name: e.target.value }))} placeholder="例如：客厅 Emby" />
            </div>
            <div className="space-y-1">
              <label className="text-[12.5px] font-medium text-muted-foreground">类型</label>
              <KSelect
                aria-label="媒体服务器类型"
                value={msDraft.type}
                onValueChange={v => {
                  setMsDraft(d => {
                    if (msEditingRedactedHost && !d.host.trim()) return { ...d, type: v }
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
            <label htmlFor="ms-host-input" className="text-[12.5px] font-medium text-muted-foreground">服务地址</label>
            <KInput
              id="ms-host-input"
              className="font-mono text-[12px]"
              value={msDraft.host}
              onChange={e => setMsDraft(d => ({ ...d, host: e.target.value }))}
              placeholder={msEditingRedactedHost ? '已配置（含凭据），留空保持不变' : 'http://192.168.1.20:8096'}
            />
          </div>
          <div className="space-y-1">
            <label htmlFor="ms-apikey-input" className="text-[12.5px] font-medium text-muted-foreground">API 密钥 / 令牌（可选）</label>
            <KInput
              id="ms-apikey-input"
              type="password"
              className="font-mono text-[12px]"
              value={msDraft.apiKey}
              onChange={e => setMsDraft(d => ({ ...d, apiKey: e.target.value }))}
              placeholder={
                msEditingId && msEditingHasKey && Boolean(msDraft.host.trim()) && normalizeBaseUrl(msDraft.host) !== normalizeBaseUrl(msEditingOrigHost)
                  ? '修改地址后需重新填写密钥（安全策略禁止跨地址复用）'
                  : msEditingId && msEditingHasKey
                    ? '已配置，留空保持不变'
                    : '用于鉴权测试与触发定向刷新'
              }
            />
            {msEditingId && msEditingHasKey && Boolean(msDraft.host.trim()) && normalizeBaseUrl(msDraft.host) !== normalizeBaseUrl(msEditingOrigHost) && !msDraft.apiKey.trim() && (
              <div className="rounded-lg border border-[hsl(var(--warning)/0.45)] bg-[hsl(var(--warning-soft))] px-2.5 py-1.5 text-[11.5px] warning-text">
                检测到服务器地址已变更，为防止凭据泄露，请重新填写 API 密钥后再保存。
              </div>
            )}
          </div>
          <SwitchRow title="任务完成后自动刷新" checked={msDraft.autoRefresh} onCheckedChange={v => setMsDraft(d => ({ ...d, autoRefresh: v }))} />
        </div>
      </KDialog>
    </div>
  )
}
