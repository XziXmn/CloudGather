import { useEffect, useRef, useState } from 'react'
import { toast } from 'sonner'
import { IconPlus, IconTrash } from '@/components/icons/AppIcons'
import { useApp } from '@/data/store'
import { api, type MediaWarpConfig, type ProxyInstance } from '@/lib/api'
import { cn, copyText, normalizeBaseUrl } from '@/lib/utils'
import {
  KButton,
  KInput,
  KPathInput,
  KProgress,
  KSelect,
  KSwitch,
  KTabs,
  KTextarea,
  StatusText,
  SwitchRow,
} from '@/components/kit/KitPrimitives'
import { MS_TYPE_LABEL } from './MediaServersPanel'
import { SettingsCard, SettingsPageHeader } from './SettingsPrimitives'

export const DEFAULT_ASS_STYLE_LINES = [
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

export function MediaWarpSettingsPanel({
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
  triggerAutoSave,
  onConfirm,
}: {
  mwDraft: MediaWarpConfig & { proxyInstances: ProxyInstance[] }
  detectedOrigin: string
  sampleUrl: string
  clientFilterText: string
  imgMemDraft: string
  imgDiskDraft: string
  subMemDraft: string
  subDiskDraft: string
  assStyleText: string
  patchMwLive: (updater: (prev: MediaWarpConfig & { proxyInstances: ProxyInstance[] }) => MediaWarpConfig & { proxyInstances: ProxyInstance[] }) => void
  setClientFilterLive: (val: string) => void
  setCacheTextLive: (patch: Partial<{ imgMemDraft: string; imgDiskDraft: string; subMemDraft: string; subDiskDraft: string; assStyleText: string }>) => void
  triggerAutoSave: (seg: 'mw_gateway' | 'mw_proxy' | 'mw_cache') => void
  onConfirm: (cfg: {
    title: string
    desc: string
    confirmText: string
    action: () => void | boolean | Promise<void | boolean>
  }) => void
}) {
  const {
    storages,
    mediaServers,
    mediaWarp,
    mediaWarpStats,
    setMediaWarpStats,
    playbackSub,
    setPlaybackSub,
    setRoute,
    setLogTab,
  } = useApp()

  const [testingInstanceIds, setTestingInstanceIds] = useState<Set<string>>(new Set())
  const testingIdsRef = useRef<Set<string>>(new Set())
  const mountedRef = useRef(true)
  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
    }
  }, [])
  const [clearingScope, setClearingScope] = useState<'image' | 'subtitle' | null>(null)
  const pmRowKeySeqRef = useRef(0)
  const pmRowKeyMapRef = useRef<WeakMap<object, number>>(new WeakMap())
  const redactedUpstreamsRef = useRef<Record<string, string>>({})
  const redactedBaseUrlRef = useRef('')
  const [hasRedactedBaseUrl, setHasRedactedBaseUrl] = useState(false)
  const redactedUrlRe = /(<redacted>|%3credacted%3e|\[redacted|%5bredacted)/i
  useEffect(() => {
    if (redactedUrlRe.test(mediaWarp.baseUrl || '')) {
      redactedBaseUrlRef.current = mediaWarp.baseUrl
      setHasRedactedBaseUrl(true)
    } else {
      redactedBaseUrlRef.current = ''
      setHasRedactedBaseUrl(false)
    }
    const nextMap: Record<string, string> = {}
    for (const inst of mediaWarp.proxyInstances || []) {
      if (redactedUrlRe.test(inst.upstream || '')) {
        nextMap[inst.id] = inst.upstream
      }
    }
    redactedUpstreamsRef.current = nextMap
  }, [mediaWarp.baseUrl, mediaWarp.proxyInstances])
  const getPmRowKey = (obj: object) => {
    let k = pmRowKeyMapRef.current.get(obj)
    if (k === undefined) {
      k = ++pmRowKeySeqRef.current
      pmRowKeyMapRef.current.set(obj, k)
    }
    return k
  }
  const updatePmRow = (idx: number, updater: (cur: MediaWarpConfig['pathMappings'][number]) => MediaWarpConfig['pathMappings'][number]) => {
    patchMwLive(p => ({
      ...p,
      pathMappings: p.pathMappings.map((x, i) => {
        if (i !== idx) return x
        const next = updater(x)
        pmRowKeyMapRef.current.set(next, getPmRowKey(x))
        return next
      }),
    }))
  }

  return (
    <div className="space-y-4">
      <SettingsPageHeader
        title="STRM 与反代"
        desc="管理 .strm 302 跳转解析、多端口播放反代与海报字幕缓存。"
        action={
          <KButton variant="outline" size="sm" onClick={() => { setRoute('logs'); setLogTab('proxy') }}>
            查看日志
          </KButton>
        }
      />
      <div className="overflow-x-auto pb-0.5">
        <KTabs
          layoutId="playback-sub-tabs"
          value={playbackSub}
          onValueChange={v => setPlaybackSub(v as 'gateway' | 'proxy' | 'cache')}
          items={[
            { value: 'gateway', label: 'STRM 代理' },
            { value: 'proxy', label: '播放反代' },
            { value: 'cache', label: '图片与字幕缓存' },
          ]}
        />
      </div>

      {playbackSub === 'gateway' && (
        <SettingsCard
          title="STRM 代理（302 解析服务）"
          desc="为 .strm 播放链接提供直链解析、加密防盗链与预跟随跳转"
          action={
            <KSwitch
              aria-label="启用或停用 STRM 代理（302 解析服务）"
              checked={mwDraft.enabled}
              onCheckedChange={v => { patchMwLive(p => ({ ...p, enabled: v })); triggerAutoSave('mw_gateway') }}
            />
          }
        >
          <div className="space-y-1">
            <SwitchRow
              disabled={!mwDraft.enabled}
              title="安全签名"
              desc="为播放链接附加加密签名，防止外链盗刷与路径猜解"
              checked={mwDraft.signEnabled}
              onCheckedChange={v => { patchMwLive(p => ({ ...p, signEnabled: v })); triggerAutoSave('mw_gateway') }}
            />
            <SwitchRow
              disabled={!mwDraft.enabled}
              title="局域网免签放行"
              desc="内网 IP 访问时跳过签名校验（Docker bridge / 公网端口映射 / Nginx 反代请关闭）"
              checked={mwDraft.lanBypass}
              onCheckedChange={v => { patchMwLive(p => ({ ...p, lanBypass: v })); triggerAutoSave('mw_gateway') }}
            />
            <SwitchRow
              disabled={!mwDraft.enabled}
              title="预跟随最终直链"
              desc="自动追踪网盘中间跳转，直接返回最终 CDN 地址减少起播延迟"
              checked={Boolean(mwDraft.strmFinalUrl)}
              onCheckedChange={v => { patchMwLive(p => ({ ...p, strmFinalUrl: v })); triggerAutoSave('mw_gateway') }}
            />
          </div>
          <div className="mt-4 grid grid-cols-1 gap-3 sm:grid-cols-3">
            <div className="space-y-1 sm:col-span-3">
              <div className="flex items-center justify-between gap-2">
                <label htmlFor="mw-base-url" className="text-[12.5px] font-medium text-muted-foreground">对外服务地址（写入 .strm 的地址前缀）</label>
                <div className="flex items-center gap-3">
                  {hasRedactedBaseUrl && (
                    <button
                      type="button"
                      disabled={!mwDraft.enabled}
                      onClick={() => {
                        redactedBaseUrlRef.current = ''
                        setHasRedactedBaseUrl(false)
                        patchMwLive(p => ({ ...p, baseUrl: '', baseUrlAuto: true }))
                        triggerAutoSave('mw_gateway')
                      }}
                      className="text-[11.5px] text-muted-foreground hover:text-foreground disabled:opacity-40"
                    >
                      清空
                    </button>
                  )}
                  {(mwDraft.baseUrlAuto === false || (!/^https?:\/\/(127\.0\.0\.1|localhost|\[::1\])(?::\d+)?$/i.test(detectedOrigin) && mwDraft.baseUrl.trim().replace(/\/$/, '') !== detectedOrigin)) && (
                    <button
                      type="button"
                      disabled={!mwDraft.enabled}
                      onClick={() => {
                        redactedBaseUrlRef.current = ''
                        setHasRedactedBaseUrl(false)
                        const loopback = /^https?:\/\/(127\.0\.0\.1|localhost|\[::1\])(?::\d+)?$/i.test(detectedOrigin)
                        patchMwLive(p => ({ ...p, baseUrl: loopback ? '' : detectedOrigin, baseUrlAuto: true }))
                        triggerAutoSave('mw_gateway')
                      }}
                      className="text-[11.5px] font-medium primary-text transition-opacity hover:opacity-80 disabled:opacity-40"
                    >
                      恢复自动读取
                    </button>
                  )}
                </div>
              </div>
              <KInput
                id="mw-base-url"
                disabled={!mwDraft.enabled}
                className="font-mono text-[12px]"
                value={redactedUrlRe.test(mwDraft.baseUrl || '') ? '' : mwDraft.baseUrl}
                placeholder={hasRedactedBaseUrl ? '已配置（含凭据），留空保持不变' : `留空自动读取：${detectedOrigin}`}
                onChange={e => {
                  const val = e.target.value
                  const norm = val.trim().replace(/\/$/, '')
                  if (!norm && redactedBaseUrlRef.current) {
                    patchMwLive(p => ({ ...p, baseUrl: redactedBaseUrlRef.current }))
                    return
                  }
                  patchMwLive(p => ({
                    ...p,
                    baseUrl: val,
                    baseUrlAuto: norm === '' ? true : norm === detectedOrigin ? p.baseUrlAuto !== false : false,
                  }))
                }}
                onBlur={() => triggerAutoSave('mw_gateway')}
              />
            </div>
            <div className="space-y-1 sm:col-span-2">
              <label className="text-[12.5px] font-medium text-muted-foreground">默认云盘 STRM 模式</label>
              <KSelect
                aria-label="默认云盘 STRM 模式"
                disabled={!mwDraft.enabled}
                value={mwDraft.linkMode}
                onValueChange={v => { patchMwLive(p => ({ ...p, linkMode: v })); triggerAutoSave('mw_gateway') }}
                options={[
                  { value: 'fileid', label: '文件编号模式（推荐，请求少起播快）' },
                  { value: 'path', label: '路径兼容模式（直观通用）' },
                ]}
              />
            </div>
            <div className="space-y-1">
              <label className="text-[12.5px] font-medium text-muted-foreground">签名有效期</label>
              <KSelect
                aria-label="签名有效期"
                disabled={!mwDraft.enabled || !mwDraft.signEnabled}
                value={mwDraft.ttl}
                onValueChange={v => { patchMwLive(p => ({ ...p, ttl: v })); triggerAutoSave('mw_gateway') }}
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
            <code className="min-w-0 flex-1 truncate font-mono text-[12px] text-foreground/85">{sampleUrl}</code>
            <KButton variant="outline" size="sm" onClick={() => void copyText(sampleUrl, '已复制播放链接样例')}>复制</KButton>
          </div>
        </SettingsCard>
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
          patchMwLive(p => ({ ...p, proxyInstances: [...(p.proxyInstances || []), nextInst] }))
          triggerAutoSave('mw_proxy')
        }
        const updateInst = (id: string, patch: Partial<ProxyInstance>, commit = false) => {
          patchMwLive(p => ({
            ...p,
            proxyInstances: (p.proxyInstances || []).map(x => (x.id === id ? { ...x, ...patch } : x)),
          }))
          if (commit) triggerAutoSave('mw_proxy')
        }
        const removeInst = (id: string) => {
          patchMwLive(p => ({
            ...p,
            proxyInstances: (p.proxyInstances || []).filter(x => x.id !== id),
          }))
          triggerAutoSave('mw_proxy')
        }
        return (
          <div className="space-y-4">
            <SettingsCard
              title="多端口播放反代"
              desc="同时为多台 Emby / Jellyfin / 飞牛影视分配独立反代端口；共享海报缓存与字幕转换，修改后自动热重启。"
              action={
                <KButton variant="primary" size="sm" onClick={addInstance}>
                  <IconPlus className="h-3.5 w-3.5" /> 添加反代实例
                </KButton>
              }
            >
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
                              onBlur={() => triggerAutoSave('mw_proxy')}
                              placeholder="实例名称，如：客厅 Emby 反代"
                              className="h-9 max-w-[200px] bg-card text-[13px] font-medium"
                            />
                            {live?.running ? (
                              <StatusText tone="success">运行中</StatusText>
                            ) : live?.error ? (
                              <span className="max-w-[260px] truncate rounded-md bg-[hsl(var(--destructive-soft))] px-2 py-0.5 text-[12px] font-medium destructive-text" title={live.error}>
                                {live.error}
                              </span>
                            ) : inst.enabled ? (
                              <StatusText tone="warning">{inst.port > 0 ? '启动中' : '待填端口'}</StatusText>
                            ) : null}
                          </div>
                          <div className="flex items-center gap-2">
                            <KSwitch
                              checked={inst.enabled}
                              onCheckedChange={v => updateInst(inst.id, { enabled: v }, true)}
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
                            <label className="text-[12px] font-medium text-muted-foreground">关联媒体服务器</label>
                            <KSelect
                              aria-label="关联媒体服务器"
                              value={selectedUpstreamKey}
                              onValueChange={v => {
                                if (v === '__custom__') {
                                  updateInst(inst.id, { mediaServerId: '', serverType: 'custom' }, true)
                                } else {
                                  const ms = mediaServers.find(x => x.id === v)
                                  if (ms) {
                                    if (redactedUrlRe.test(ms.host || '')) {
                                      redactedUpstreamsRef.current[inst.id] = ms.host
                                    } else {
                                      delete redactedUpstreamsRef.current[inst.id]
                                    }
                                    updateInst(inst.id, {
                                      mediaServerId: ms.id,
                                      name: inst.name && !inst.name.startsWith('反代实例') ? inst.name : `${ms.name} 反代`,
                                      upstream: ms.host,
                                      serverType: ms.type,
                                    }, true)
                                  }
                                }
                              }}
                              options={[
                                ...mediaServers.map(ms => ({
                                  value: ms.id,
                                  label: `${ms.name}（${MS_TYPE_LABEL[ms.type] || ms.type}）`,
                                })),
                                { value: '__custom__', label: '自定义服务器地址' },
                              ]}
                            />
                          </div>
                          <div className="space-y-1 sm:col-span-3">
                            <label className="text-[12px] font-medium text-muted-foreground">监听范围</label>
                            <KSelect
                              aria-label="监听范围"
                              value={inst.bind || '0.0.0.0'}
                              onValueChange={v => updateInst(inst.id, { bind: v }, true)}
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
                              className="bg-card num"
                              value={String(inst.port || '')}
                              onChange={e => updateInst(inst.id, { port: Number(e.target.value) || 0 })}
                              onBlur={() => triggerAutoSave('mw_proxy')}
                            />
                          </div>
                          <div className="space-y-1 sm:col-span-12">
                            <div className="flex items-center justify-between gap-2">
                              <label htmlFor={`mw-inst-up-${inst.id}`} className="text-[12px] font-medium text-muted-foreground">目标服务器地址</label>
                              {redactedUrlRe.test(inst.upstream) && (
                                <button
                                  type="button"
                                  onClick={() => {
                                    delete redactedUpstreamsRef.current[inst.id]
                                    updateInst(inst.id, { upstream: '', mediaServerId: '', serverType: 'custom' }, true)
                                  }}
                                  className="text-[11.5px] text-muted-foreground hover:text-foreground"
                                >
                                  清空
                                </button>
                              )}
                            </div>
                            <div className="flex gap-2">
                              <KInput
                                id={`mw-inst-up-${inst.id}`}
                                className="min-w-0 flex-1 bg-card font-mono text-[12px]"
                                value={redactedUrlRe.test(inst.upstream) ? '' : inst.upstream}
                                onChange={e => {
                                  const nextUrl = e.target.value
                                  if (!nextUrl.trim() && redactedUpstreamsRef.current[inst.id]) {
                                    updateInst(inst.id, { upstream: redactedUpstreamsRef.current[inst.id] })
                                    return
                                  }
                                  const boundMs = inst.mediaServerId ? mediaServers.find(ms => ms.id === inst.mediaServerId) : undefined
                                  if (boundMs && normalizeBaseUrl(nextUrl) !== normalizeBaseUrl(boundMs.host)) {
                                    updateInst(inst.id, { upstream: nextUrl, mediaServerId: '', serverType: 'custom' })
                                  } else {
                                    updateInst(inst.id, { upstream: nextUrl })
                                  }
                                }}
                                onBlur={() => triggerAutoSave('mw_proxy')}
                                placeholder={redactedUrlRe.test(inst.upstream) ? '已配置（含凭据），留空保持不变' : 'http://127.0.0.1:8096'}
                              />
                              <KButton
                                variant="outline"
                                className="h-9 rounded-[10px]"
                                disabled={testingInstanceIds.has(inst.id) || !inst.upstream.trim()}
                                onClick={async () => {
                                  if (testingIdsRef.current.has(inst.id)) return
                                  testingIdsRef.current.add(inst.id)
                                  setTestingInstanceIds(prev => new Set(prev).add(inst.id))
                                  try {
                                    const target = mediaServers.find(ms =>
                                      (inst.mediaServerId && ms.id === inst.mediaServerId) ||
                                      normalizeBaseUrl(inst.upstream) === normalizeBaseUrl(ms.host),
                                    )
                                    if (target) {
                                      const res = await api.testMediaServer(target.id)
                                      if (!mountedRef.current) return
                                      if (res.ok) toast.success(`媒体服务器「${target.name}」连通正常，延时 ${res.latency}`)
                                      else toast.warning(`媒体服务器连接失败：${res.error}`)
                                    } else {
                                      toast.info('将该地址加入「媒体服务器」列表后可完整校验密钥连通性')
                                    }
                                  } catch (e: any) { if (mountedRef.current) toast.error(e.message) }
                                  finally {
                                    testingIdsRef.current.delete(inst.id)
                                    if (mountedRef.current) {
                                      setTestingInstanceIds(prev => {
                                        const next = new Set(prev)
                                        next.delete(inst.id)
                                        return next
                                      })
                                    }
                                  }
                                }}
                              >
                                {testingInstanceIds.has(inst.id) ? '测试中' : '测试'}
                              </KButton>
                            </div>
                          </div>
                        </div>
                      </div>
                    )
                  })}
                </div>
              )}
            </SettingsCard>

            <SettingsCard title="直连播放策略（全部实例共享）" className={cn(!anyProxyEnabled && 'opacity-70')}>
              <div>
                <SwitchRow
                  disabled={!anyProxyEnabled}
                  title="禁止服务器端转码"
                  desc="改写播放信息，避免消耗 NAS CPU"
                  checked={mwDraft.disableTranscode}
                  onCheckedChange={v => { patchMwLive(p => ({ ...p, disableTranscode: v })); triggerAutoSave('mw_proxy') }}
                />
                <SwitchRow
                  disabled={!anyProxyEnabled}
                  title="优先直连播放"
                  checked={mwDraft.forceDirectPlay}
                  onCheckedChange={v => { patchMwLive(p => ({ ...p, forceDirectPlay: v })); triggerAutoSave('mw_proxy') }}
                />
                <SwitchRow
                  disabled={!anyProxyEnabled}
                  title="详情页预热直链"
                  desc="打开详情页时提前解析网盘直链，不误标已播放"
                  checked={mwDraft.prewarm}
                  onCheckedChange={v => { patchMwLive(p => ({ ...p, prewarm: v })); triggerAutoSave('mw_proxy') }}
                />
                <SwitchRow
                  disabled={!anyProxyEnabled}
                  title="Infuse 原盘 ISO 兼容"
                  checked={mwDraft.infuseIsoFix}
                  onCheckedChange={v => { patchMwLive(p => ({ ...p, infuseIsoFix: v })); triggerAutoSave('mw_proxy') }}
                />
              </div>
            </SettingsCard>

            <div className={cn('soft-card space-y-3 p-5', !anyProxyEnabled && 'opacity-70')}>
              <div className="flex items-center justify-between">
                <span className="text-[14.5px] font-semibold text-foreground">路径映射（服务器前缀 → 存储）</span>
                <KButton
                  variant="outline"
                  size="sm"
                  disabled={!anyProxyEnabled}
                  onClick={() => {
                    const firstStorageId = storages[0]?.id || ''
                    patchMwLive(p => ({ ...p, pathMappings: [...(p.pathMappings || []), { serverPrefix: '/media', storageId: firstStorageId, storagePrefix: '/' }] }))
                    triggerAutoSave('mw_proxy')
                  }}
                >
                  添加映射
                </KButton>
              </div>
              {(mwDraft.pathMappings || []).map((pm, idx) => (
                <div key={getPmRowKey(pm)} className="grid grid-cols-1 gap-2 sm:grid-cols-[1fr_140px_1fr_auto]">
                  <KPathInput
                    disabled={!anyProxyEnabled}
                    className="rounded-[10px] font-mono text-[12px]"
                    placeholder="服务器路径前缀"
                    value={pm.serverPrefix}
                    onChange={v => updatePmRow(idx, x => ({ ...x, serverPrefix: v }))}
                    onBlur={() => triggerAutoSave('mw_proxy')}
                    onCommit={v => {
                      updatePmRow(idx, x => ({ ...x, serverPrefix: v }))
                      triggerAutoSave('mw_proxy')
                    }}
                    scene="mapping_server"
                    allowCreateDir={false}
                  />
                  <KSelect
                    aria-label="路径映射目标存储"
                    disabled={!anyProxyEnabled}
                    value={pm.storageId}
                    onValueChange={v => {
                      updatePmRow(idx, x => ({ ...x, storageId: v }))
                      triggerAutoSave('mw_proxy')
                    }}
                    options={storages.map(s => ({ value: s.id, label: s.name }))}
                  />
                  <KPathInput
                    disabled={!anyProxyEnabled}
                    className="rounded-[10px] font-mono text-[12px]"
                    placeholder="存储内前缀"
                    value={pm.storagePrefix}
                    onChange={v => updatePmRow(idx, x => ({ ...x, storagePrefix: v }))}
                    onBlur={() => triggerAutoSave('mw_proxy')}
                    onCommit={v => {
                      updatePmRow(idx, x => ({ ...x, storagePrefix: v }))
                      triggerAutoSave('mw_proxy')
                    }}
                    storageId={pm.storageId}
                    scene="mapping_storage"
                    allowCreateDir={false}
                  />
                  <KButton
                    variant="ghost"
                    className="h-9 rounded-[10px]"
                    disabled={!anyProxyEnabled}
                    onClick={() => {
                      patchMwLive(p => ({ ...p, pathMappings: p.pathMappings.filter((_, i) => i !== idx) }))
                      triggerAutoSave('mw_proxy')
                    }}
                  >
                    删除
                  </KButton>
                </div>
              ))}
            </div>

            <div className={cn('soft-card space-y-2.5 p-5', !anyProxyEnabled && 'opacity-70')}>
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="text-[14.5px] font-semibold text-foreground">播放器过滤</span>
                <div className="w-32">
                  <KSelect
                    aria-label="播放器过滤模式"
                    disabled={!anyProxyEnabled}
                    value={mwDraft.clientFilterMode}
                    onValueChange={v => {
                      patchMwLive(p => ({ ...p, clientFilterMode: v as 'off' | 'whitelist' | 'blacklist' }))
                      triggerAutoSave('mw_proxy')
                    }}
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
                  onChange={e => setClientFilterLive(e.target.value)}
                  onBlur={() => triggerAutoSave('mw_proxy')}
                />
              )}
            </div>
          </div>
        )
      })()}

      {playbackSub === 'cache' && (
        <div className="space-y-4">
          <SettingsCard title="共享缓存目录">
            <KPathInput
              className="font-mono text-[12px]"
              placeholder="留空则默认使用数据目录下的缓存目录"
              value={mwDraft.cacheDir || ''}
              onChange={v => patchMwLive(p => ({ ...p, cacheDir: v }))}
              onBlur={() => triggerAutoSave('mw_cache')}
              onCommit={v => { patchMwLive(p => ({ ...p, cacheDir: v })); triggerAutoSave('mw_cache') }}
              scene="cache_dir"
            />
          </SettingsCard>

          <div className="soft-card space-y-3 p-5">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="text-[14.5px] font-semibold text-foreground">海报与图片缓存</div>
              <KButton
                variant="outline"
                size="sm"
                disabled={clearingScope === 'image'}
                onClick={() => onConfirm({
                  title: '清空海报与图片缓存',
                  desc: '将同时清空内存与硬盘中的全部海报缓存，下次浏览海报墙时重新拉取，确定继续吗？',
                  confirmText: '确认清空',
                  action: async () => {
                    setClearingScope('image')
                    try { const res = await api.clearMediaWarpCache('image'); setMediaWarpStats(res.stats); toast.success('已清空图片缓存') }
                    catch (e: any) { toast.error(e.message); return false } finally { setClearingScope(null) }
                  },
                })}
              >
                {clearingScope === 'image' ? '清空中...' : '清空缓存'}
              </KButton>
            </div>
            <div className="grid grid-cols-1 gap-2 text-[11.5px] text-muted-foreground num sm:grid-cols-2">
              <div className={cn('space-y-1', !mwDraft.imageCacheEnabled && 'opacity-55')}>
                <div className="flex justify-between"><span>内存占用</span><span>{((mediaWarpStats.imageMemBytes || 0) / 1048576).toFixed(1)} / {mwDraft.imageMemMaxMb} MB</span></div>
                <KProgress value={Math.min(100, mwDraft.imageMemMaxMb > 0 ? ((mediaWarpStats.imageMemBytes || 0) / 1048576 / mwDraft.imageMemMaxMb) * 100 : 0)} tone="primary" />
              </div>
              <div className={cn('space-y-1', (!mwDraft.imageCacheEnabled || !mwDraft.imageDiskEnabled) && 'opacity-55')}>
                <div className="flex justify-between"><span>硬盘占用</span><span>{((mediaWarpStats.imageDiskBytes || 0) / 1048576).toFixed(1)} / {mwDraft.imageDiskMaxMb} MB</span></div>
                <KProgress value={Math.min(100, mwDraft.imageDiskMaxMb > 0 ? ((mediaWarpStats.imageDiskBytes || 0) / 1048576 / mwDraft.imageDiskMaxMb) * 100 : 0)} tone="success" />
              </div>
            </div>
            <SwitchRow
              title="启用海报与图片缓存"
              desc="加速 Emby / Jellyfin / 飞牛影视海报墙加载，重启服务器仍可复用"
              checked={mwDraft.imageCacheEnabled}
              onCheckedChange={v => { patchMwLive(p => ({ ...p, imageCacheEnabled: v })); triggerAutoSave('mw_cache') }}
            />
            <div className={cn('space-y-3', !mwDraft.imageCacheEnabled && 'opacity-55')}>
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                <div className="space-y-1">
                  <label className="text-[12px] font-medium text-muted-foreground">有效期</label>
                  <KSelect
                    aria-label="图片缓存有效期"
                    disabled={!mwDraft.imageCacheEnabled}
                    value={mwDraft.imageCacheTtl || '72h'}
                    onValueChange={v => { patchMwLive(p => ({ ...p, imageCacheTtl: v })); triggerAutoSave('mw_cache') }}
                    options={[{ value: '10m', label: '10 分钟' }, { value: '24h', label: '24 小时' }, { value: '72h', label: '72 小时（推荐）' }, { value: '7d', label: '7 天' }]}
                  />
                </div>
                <div className="space-y-1">
                  <label className="text-[12px] font-medium text-muted-foreground">内存上限 (MB)</label>
                  <KInput
                    type="number"
                    min={0}
                    max={1024}
                    disabled={!mwDraft.imageCacheEnabled}
                    className="num"
                    value={imgMemDraft}
                    onChange={e => setCacheTextLive({ imgMemDraft: e.target.value })}
                    onBlur={() => triggerAutoSave('mw_cache')}
                  />
                </div>
                <div className="space-y-1">
                  <label className="text-[12px] font-medium text-muted-foreground">硬盘上限 (MB)</label>
                  <KInput
                    type="number"
                    min={0}
                    max={20480}
                    disabled={!mwDraft.imageCacheEnabled || !mwDraft.imageDiskEnabled}
                    className="num"
                    value={imgDiskDraft}
                    onChange={e => setCacheTextLive({ imgDiskDraft: e.target.value })}
                    onBlur={() => triggerAutoSave('mw_cache')}
                  />
                </div>
              </div>
              <SwitchRow
                disabled={!mwDraft.imageCacheEnabled}
                title="将图片缓存保存到硬盘"
                checked={mwDraft.imageDiskEnabled}
                onCheckedChange={v => { patchMwLive(p => ({ ...p, imageDiskEnabled: v })); triggerAutoSave('mw_cache') }}
              />
              <SwitchRow
                disabled={!mwDraft.imageCacheEnabled}
                title="图片原图直出（共享高清缓存）"
                desc="忽略客户端缩图尺寸参数，只缓存一份原图"
                checked={Boolean(mwDraft.imageOriginal)}
                onCheckedChange={v => { patchMwLive(p => ({ ...p, imageOriginal: v })); triggerAutoSave('mw_cache') }}
              />
            </div>
          </div>

          <div className="soft-card space-y-3 p-5">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="text-[14.5px] font-semibold text-foreground">字幕缓存与动态转 ASS</div>
              <KButton
                variant="outline"
                size="sm"
                disabled={clearingScope === 'subtitle'}
                onClick={() => onConfirm({
                  title: '清空字幕缓存',
                  desc: '将清空内存与硬盘中的全部字幕缓存，确定继续吗？',
                  confirmText: '确认清空',
                  action: async () => {
                    setClearingScope('subtitle')
                    try { const res = await api.clearMediaWarpCache('subtitle'); setMediaWarpStats(res.stats); toast.success('已清空字幕缓存') }
                    catch (e: any) { toast.error(e.message); return false } finally { setClearingScope(null) }
                  },
                })}
              >
                {clearingScope === 'subtitle' ? '清空中...' : '清空缓存'}
              </KButton>
            </div>
            <div className="grid grid-cols-1 gap-2 text-[11.5px] text-muted-foreground num sm:grid-cols-2">
              <div className={cn('space-y-1', !mwDraft.subtitleCacheEnabled && 'opacity-55')}>
                <div className="flex justify-between"><span>内存占用</span><span>{((mediaWarpStats.subtitleMemBytes || 0) / 1048576).toFixed(1)} / {mwDraft.subtitleMemMaxMb} MB</span></div>
                <KProgress value={Math.min(100, mwDraft.subtitleMemMaxMb > 0 ? ((mediaWarpStats.subtitleMemBytes || 0) / 1048576 / mwDraft.subtitleMemMaxMb) * 100 : 0)} tone="primary" />
              </div>
              <div className={cn('space-y-1', (!mwDraft.subtitleCacheEnabled || !mwDraft.subtitleDiskEnabled) && 'opacity-55')}>
                <div className="flex justify-between"><span>硬盘占用</span><span>{((mediaWarpStats.subtitleDiskBytes || 0) / 1048576).toFixed(1)} / {mwDraft.subtitleDiskMaxMb} MB</span></div>
                <KProgress value={Math.min(100, mwDraft.subtitleDiskMaxMb > 0 ? ((mediaWarpStats.subtitleDiskBytes || 0) / 1048576 / mwDraft.subtitleDiskMaxMb) * 100 : 0)} tone="success" />
              </div>
            </div>
            <SwitchRow
              title="启用字幕缓存"
              desc="修改下方样式后自动失效旧缓存"
              checked={mwDraft.subtitleCacheEnabled}
              onCheckedChange={v => { patchMwLive(p => ({ ...p, subtitleCacheEnabled: v })); triggerAutoSave('mw_cache') }}
            />
            <div className={cn('space-y-3', !mwDraft.subtitleCacheEnabled && 'opacity-55')}>
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                <div className="space-y-1">
                  <label className="text-[12px] font-medium text-muted-foreground">有效期</label>
                  <KSelect
                    aria-label="字幕缓存有效期"
                    disabled={!mwDraft.subtitleCacheEnabled}
                    value={mwDraft.subtitleCacheTtl || '2h'}
                    onValueChange={v => { patchMwLive(p => ({ ...p, subtitleCacheTtl: v })); triggerAutoSave('mw_cache') }}
                    options={[{ value: '30m', label: '30 分钟' }, { value: '2h', label: '2 小时（推荐）' }, { value: '24h', label: '24 小时' }, { value: '7d', label: '7 天' }]}
                  />
                </div>
                <div className="space-y-1">
                  <label className="text-[12px] font-medium text-muted-foreground">内存上限 (MB)</label>
                  <KInput
                    type="number"
                    min={0}
                    max={1024}
                    disabled={!mwDraft.subtitleCacheEnabled}
                    className="num"
                    value={subMemDraft}
                    onChange={e => setCacheTextLive({ subMemDraft: e.target.value })}
                    onBlur={() => triggerAutoSave('mw_cache')}
                  />
                </div>
                <div className="space-y-1">
                  <label className="text-[12px] font-medium text-muted-foreground">硬盘上限 (MB)</label>
                  <KInput
                    type="number"
                    min={0}
                    max={20480}
                    disabled={!mwDraft.subtitleCacheEnabled || !mwDraft.subtitleDiskEnabled}
                    className="num"
                    value={subDiskDraft}
                    onChange={e => setCacheTextLive({ subDiskDraft: e.target.value })}
                    onBlur={() => triggerAutoSave('mw_cache')}
                  />
                </div>
              </div>
              <SwitchRow
                disabled={!mwDraft.subtitleCacheEnabled}
                title="将字幕缓存保存到硬盘"
                checked={mwDraft.subtitleDiskEnabled}
                onCheckedChange={v => { patchMwLive(p => ({ ...p, subtitleDiskEnabled: v })); triggerAutoSave('mw_cache') }}
              />
            </div>
            <div className="space-y-1 border-t border-border/70 pt-2.5">
              <SwitchRow
                title="自动将字幕转为 ASS 格式"
                desc="自动识别常见字幕编码，保留加粗、斜体、下划线与颜色"
                checked={mwDraft.subtitleTranscodeEnabled}
                onCheckedChange={v => { patchMwLive(p => ({ ...p, subtitleTranscodeEnabled: v })); triggerAutoSave('mw_cache') }}
              />
              <div className={cn('space-y-1', !mwDraft.subtitleTranscodeEnabled && 'opacity-55')}>
                <SwitchRow
                  disabled={!mwDraft.subtitleTranscodeEnabled}
                  title="SRT 自动转 ASS"
                  checked={mwDraft.subtitleSrt2Ass}
                  onCheckedChange={v => { patchMwLive(p => ({ ...p, subtitleSrt2Ass: v })); triggerAutoSave('mw_cache') }}
                />
                <SwitchRow
                  disabled={!mwDraft.subtitleTranscodeEnabled}
                  title="VTT 自动转 ASS"
                  checked={mwDraft.subtitleVtt2Ass}
                  onCheckedChange={v => { patchMwLive(p => ({ ...p, subtitleVtt2Ass: v })); triggerAutoSave('mw_cache') }}
                />
                <SwitchRow
                  borderless
                  disabled={!mwDraft.subtitleTranscodeEnabled}
                  title="让播放器按 ASS 格式加载外挂字幕"
                  desc="避免触发媒体服务器服务端转码"
                  checked={mwDraft.subtitleRewritePlaybackInfo}
                  onCheckedChange={v => { patchMwLive(p => ({ ...p, subtitleRewritePlaybackInfo: v })); triggerAutoSave('mw_cache') }}
                />
                <div className="space-y-2 border-t border-border/70 pt-2.5">
                  <div className="flex items-center justify-between gap-2">
                    <label className="text-[12px] font-medium text-muted-foreground">ASS 字幕样式定义（每行一条）</label>
                    <KButton
                      variant="ghost"
                      size="sm"
                      disabled={!mwDraft.subtitleTranscodeEnabled}
                      onClick={() => {
                        setCacheTextLive({ assStyleText: DEFAULT_ASS_STYLE_LINES.join('\n') })
                        triggerAutoSave('mw_cache')
                      }}
                    >
                      恢复默认样式
                    </KButton>
                  </div>
                  <KTextarea
                    disabled={!mwDraft.subtitleTranscodeEnabled}
                    value={assStyleText}
                    onChange={e => setCacheTextLive({ assStyleText: e.target.value })}
                    onBlur={() => triggerAutoSave('mw_cache')}
                    className="min-h-[86px] bg-subtle font-mono text-[11.5px]"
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
                        <div className="text-[11px] text-muted-foreground">效果预览</div>
                        <div
                          className={cn('relative flex min-h-[116px] w-full overflow-hidden rounded-lg border border-border', vAlign, hAlign)}
                          style={{ background: 'var(--media-preview-bg)', padding: `${pv.marginV}px ${pv.marginR}px ${pv.marginV}px ${pv.marginL}px` }}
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
          </div>
        </div>
      )}
    </div>
  )
}
