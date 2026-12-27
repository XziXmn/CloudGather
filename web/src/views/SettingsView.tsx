import React, { useState } from 'react'
import {
  Archive,
  ArrowsClockwise,
  CaretDown,
  Copy,
  DownloadSimple,
  FilmStrip,
  HardDrives,
  Info,
  PlugsConnected,
  Plus,
  ShieldCheck,
  SlidersHorizontal,
  Sparkle,
  TelevisionSimple,
} from '@phosphor-icons/react'
import { toast } from 'sonner'
import { PALETTES, useApp } from '@/data/store'
import { api } from '@/lib/api'
import { copyText, cn } from '@/lib/utils'
import {
  ConfirmModal,
  KButton,
  KCheckbox,
  KDialog,
  KInput,
  KProgress,
  KSelect,
  KSwitch,
  KTabs,
  StatusText,
  SwitchRow,
} from '@/components/kit/KitPrimitives'

const SUB_TABS = [
  { id: 'storage', label: '存储管理', Icon: HardDrives },
  { id: 'strm', label: 'STRM 设置', Icon: FilmStrip },
  { id: 'playback', label: '302 代理', Icon: TelevisionSimple },
  { id: 'metadata', label: '影视识别', Icon: Sparkle },
  { id: 'mcp', label: 'MCP', Icon: PlugsConnected },
  { id: 'general', label: '常规', Icon: SlidersHorizontal },
  { id: 'backup', label: '备份与系统', Icon: Archive },
]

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
    tasks,
    openNewStorage,
    openEditStorage,
    addAudit,
    mediaWarp,
    setMediaWarp,
    mediaWarpStats,
    setMediaWarpStats,
    mediaAssets,
    setMediaAssets,
    auditStats,
    setAuditStats,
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
    setLogTab,
  } = useApp()

  const [proxyOpen, setProxyOpen] = useState(false)
  const [showCaps, setShowCaps] = useState(false)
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
    action: () => void
  }>(null)

  const [heartbeatGuard, setHeartbeatGuard] = useState(true)
  const [globalCleanup, setGlobalCleanup] = useState(true)
  const [authEnabled, setAuthEnabled] = useState(true)
  const [pingingId, setPingingId] = useState<string | null>(null)
  const [auditingLib, setAuditingLib] = useState(false)
  const [savingMw, setSavingMw] = useState(false)
  const [assetFilter, setAssetFilter] = useState('ALL')
  const [migratePreview, setMigratePreview] = useState<null | { importedStorages: number; importedTasks: number; frozenCleanups: number }>(null)
  const [migrateErr, setMigrateErr] = useState('')
  const [mcpCaps, setMcpCaps] = useState<Array<{ id: string; domain: string; summary: string; perm: string }>>([])
  const [msAddOpen, setMsAddOpen] = useState(false)
  const [msDraft, setMsDraft] = useState({ name: '', type: 'emby', host: 'http://127.0.0.1:8096', apiKey: '', autoRefresh: true })
  const [adminPassDraft, setAdminPassDraft] = useState('')
  const [maxRetries, setMaxRetries] = useState(String(systemSettings.maxRetries ?? 3))
  const [maxStorages, setMaxStorages] = useState(String(systemSettings.maxStorages ?? 2))
  const [maxTasks, setMaxTasks] = useState(String(systemSettings.maxTasks ?? 4))
  const [proxyUrl, setProxyUrl] = useState(String(systemSettings.proxyUrl ?? ''))
  const [strmRootDir, setStrmRootDir] = useState(String(systemSettings.strmRootDir ?? '/strm'))
  const [mediaExtsText, setMediaExtsText] = useState((systemSettings.mediaExts || ['mkv', 'mp4', 'mov', 'avi', 'ts', 'm2ts', 'iso']).join(', '))
  const [mediaMinSizeMb, setMediaMinSizeMb] = useState(String(systemSettings.mediaMinSizeMb ?? 0))
  const [copyExtsText, setCopyExtsText] = useState((systemSettings.copyExts || ['srt', 'ass', 'ssa', 'vtt', 'jpg', 'jpeg', 'png', 'webp', 'nfo']).join(', '))
  const [urlEncodeGlobal, setUrlEncodeGlobal] = useState(Boolean(systemSettings.urlEncode ?? true))
  const [tmdbApiKey, setTmdbApiKey] = useState(String(systemSettings.tmdbApiKey ?? ''))
  const [tmdbLang, setTmdbLang] = useState(String(systemSettings.tmdbLang ?? 'zh-CN'))
  const [bangumiToken, setBangumiToken] = useState(String(systemSettings.bangumiToken ?? ''))

  React.useEffect(() => {
    setMaxRetries(String(systemSettings.maxRetries ?? 3))
    setMaxStorages(String(systemSettings.maxStorages ?? 2))
    setMaxTasks(String(systemSettings.maxTasks ?? 4))
    setProxyUrl(String(systemSettings.proxyUrl ?? ''))
    setStrmRootDir(String(systemSettings.strmRootDir ?? '/strm'))
    if (Array.isArray(systemSettings.mediaExts)) setMediaExtsText(systemSettings.mediaExts.join(', '))
    setMediaMinSizeMb(String(systemSettings.mediaMinSizeMb ?? 0))
    if (Array.isArray(systemSettings.copyExts)) setCopyExtsText(systemSettings.copyExts.join(', '))
    setUrlEncodeGlobal(Boolean(systemSettings.urlEncode ?? true))
    if (systemSettings.tmdbApiKey !== undefined) setTmdbApiKey(String(systemSettings.tmdbApiKey))
    if (systemSettings.tmdbLang) setTmdbLang(String(systemSettings.tmdbLang))
    if (systemSettings.bangumiToken !== undefined) setBangumiToken(String(systemSettings.bangumiToken))
    setHeartbeatGuard(Boolean(systemSettings.heartbeatGuard ?? true))
    setGlobalCleanup(Boolean(systemSettings.globalCleanup ?? true))
    setAuthEnabled(Boolean(systemSettings.authEnabled ?? false))
  }, [systemSettings])

  const sampleUrl = (() => {
    if (backendOnline && serverSampleUrl && !savingMw) return serverSampleUrl
    const base = (mediaWarp.baseUrl || 'http://127.0.0.1:8086').replace(/\/$/, '')
    const path = mediaWarp.linkMode === 'fileid' ? '/play/id/123_89421740' : '/play/path/openlist/movies/Dune.Part.Two.mkv'
    if (!mediaWarp.signEnabled) return base + path
    const expMap: Record<string, string> = { '1h': '3600', '6h': '21600', '24h': '86400', '7d': '604800' }
    return `${base}${path}?ttl=${expMap[mediaWarp.ttl] || '21600'}&sig=•••`
  })()

  const persistMediaWarp = async (next: typeof mediaWarp) => {
    if (!backendOnline) {
      toast.success('播放设置已更新（预览态）')
      return
    }
    setSavingMw(true)
    try {
      const res = await api.saveMediaWarp(next)
      setMediaWarp(res.settings)
      setMediaWarpStats(res.stats)
      setServerSampleUrl(res.sampleUrl)
      if (res.warning) toast.warning(res.warning)
      else toast.success('播放与 302 代理设置已保存并生效')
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
      <div className="pt-2">
        <h1 className="text-[22px] font-semibold tracking-tight text-foreground">设置</h1>
      </div>

      <div className="grid grid-cols-1 gap-6 md:grid-cols-[164px_minmax(0,1fr)]">
        <nav className="flex gap-1 overflow-x-auto pb-1 md:sticky md:top-20 md:flex-col md:self-start md:pb-0">
          {SUB_TABS.map(({ id, label, Icon }) => {
            const active = settingsTab === id
            return (
              <button
                key={id}
                type="button"
                onClick={() => setSettingsTab(id)}
                className={cn(
                  'flex h-9 shrink-0 items-center gap-2.5 rounded-lg px-3 text-[13.5px] font-medium transition-colors',
                  active
                    ? 'bg-primary-soft primary-text'
                    : 'text-muted-foreground hover:bg-muted hover:text-foreground',
                )}
              >
                <Icon className="h-4 w-4 shrink-0" />
                <span>{label}</span>
              </button>
            )
          })}
        </nav>

        <div className="min-w-0">
          {settingsTab === 'storage' && (
            <div className="space-y-4">
              <div className="flex flex-wrap items-center justify-between gap-3">
                <div>
                  <h2 className="text-[16px] font-semibold text-foreground">存储管理</h2>
                  <p className="text-[12.5px] text-muted-foreground">当前保留 本地存储 / OpenList / WebDAV 及 123 云盘 / 光鸭云盘。</p>
                </div>
                <KButton variant="primary" size="sm" onClick={openNewStorage}>
                  <Plus className="h-3.5 w-3.5" /> 添加存储
                </KButton>
              </div>
              <div className="grid grid-cols-1 gap-3.5 sm:grid-cols-2">
                {storages.map(s => (
                  <div
                    key={s.id}
                    onClick={() => openEditStorage(s)}
                    className={cn(
                      'task-card flex cursor-pointer flex-col gap-3 p-4',
                      s.status === 'offline' && 'border-[hsl(var(--warning)/0.45)]',
                    )}
                  >
                    <div className="flex items-start justify-between gap-2">
                      <div className="min-w-0">
                        <div className="flex items-center gap-1.5">
                          <span className="truncate text-[14.5px] font-semibold text-foreground">{s.name}</span>
                          {s.mountGuard && (
                            <span title="防脱盘保护" className="text-muted-foreground/75">
                              <ShieldCheck className="h-3.5 w-3.5" />
                            </span>
                          )}
                        </div>
                        <div className="text-[12.5px] text-muted-foreground">{s.typeLabel} · {s.host}</div>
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
                        <span>{s.usedLabel}</span>
                        <span>延时 {s.latency}</span>
                      </div>
                      <KProgress value={s.usedPct} tone={s.status === 'offline' || s.usedPct > 70 ? 'warning' : 'primary'} />
                    </div>
                    <div className="flex items-center justify-end gap-1.5 pt-0.5" onClick={e => e.stopPropagation()}>
                      <KButton
                        variant="outline"
                        size="sm"
                        disabled={pingingId === s.id}
                        onClick={async () => {
                          setPingingId(s.id)
                          try {
                            if (backendOnline) {
                              const res = await api.testStorage(s.id)
                              setStorages(prev => prev.map(x => (x.id === s.id ? { ...x, status: res.status === 'online' ? 'online' : 'offline', latency: res.latency || '超时' } : x)))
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
                        <ArrowsClockwise className={cn('h-3.5 w-3.5', pingingId === s.id && 'animate-spin')} />
                        {pingingId === s.id ? '测速中' : '测速'}
                      </KButton>
                      <KButton
                        variant="ghost"
                        size="sm"
                        className="destructive-text"
                        onClick={() => {
                          const refs = tasks.filter(t => t.srcStorage === s.id || t.dstStorage === s.id || t.midStorage === s.id).length
                          setConfirmState({
                            title: `移除存储「${s.name}」`,
                            desc: refs > 0 ? `当前有 ${refs} 条任务正在引用该存储，移除后相关任务将自动暂停。` : '移除后可在操作账本中撤销恢复配置。',
                            confirmText: '确认移除',
                            action: async () => {
                              if (backendOnline) {
                                try { await api.deleteStorage(s.id) } catch (e: any) { toast.error(e.message); return }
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
                ))}
              </div>
            </div>
          )}

          {settingsTab === 'strm' && (
            <div className="soft-card space-y-4 p-5">
              <div>
                <h2 className="text-[15.5px] font-semibold text-foreground">STRM 全局设置</h2>
                <p className="mt-0.5 text-[12.5px] text-muted-foreground">定义新建任务的默认扫描后缀、大小阈值、复制资产与 URL 生成方式。</p>
              </div>
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">媒体文件后缀（逗号分隔）</label>
                  <KInput className="font-mono text-[12px]" value={mediaExtsText} onChange={e => setMediaExtsText(e.target.value)} />
                </div>
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">媒体文件大小阈值（MB，0 不限制）</label>
                  <KInput type="number" min={0} className="num" value={mediaMinSizeMb} onChange={e => setMediaMinSizeMb(e.target.value)} />
                </div>
              </div>
              <div className="space-y-1">
                <label className="text-[12.5px] font-medium text-muted-foreground">复制到本地的文件后缀（字幕 / 海报 / NFO）</label>
                <KInput className="font-mono text-[12px]" value={copyExtsText} onChange={e => setCopyExtsText(e.target.value)} />
              </div>
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">STRM 生成根目录</label>
                  <KInput className="font-mono text-[12px]" value={strmRootDir} onChange={e => setStrmRootDir(e.target.value)} />
                </div>
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">基础地址（写入 .strm 的服务地址前缀）</label>
                  <KInput className="font-mono text-[12px]" value={mediaWarp.baseUrl} onChange={e => setMediaWarp(p => ({ ...p, baseUrl: e.target.value }))} />
                </div>
              </div>
              <SwitchRow title="URL 编码" desc="对中文、#、% 等特殊字符进行编码，提升播放器兼容性" checked={urlEncodeGlobal} onCheckedChange={setUrlEncodeGlobal} />
              <div className="flex justify-end">
                <KButton
                  variant="primary"
                  size="sm"
                  onClick={async () => {
                    const parseCSV = (s: string) => s.split(/[,，]/).map(x => x.trim().replace(/^\./, '')).filter(Boolean)
                    const next = {
                      ...systemSettings,
                      strmRootDir: strmRootDir.trim() || '/strm',
                      mediaExts: parseCSV(mediaExtsText),
                      mediaMinSizeMb: Number(mediaMinSizeMb) || 0,
                      copyExts: parseCSV(copyExtsText),
                      urlEncode: urlEncodeGlobal,
                    }
                    if (backendOnline) {
                      try {
                        setSystemSettings(await api.saveSettings(next))
                        await api.saveMediaWarp(mediaWarp)
                      } catch (e: any) { toast.error(e.message); return }
                    } else {
                      setSystemSettings(next)
                    }
                    toast.success('STRM 全局设置已保存')
                  }}
                >
                  保存 STRM 设置
                </KButton>
              </div>
            </div>
          )}

          {settingsTab === 'metadata' && (
            <div className="soft-card space-y-4 p-5">
              <div>
                <h2 className="text-[15.5px] font-semibold text-foreground">影视识别（TMDB / Bangumi）</h2>
                <p className="mt-0.5 text-[12.5px] text-muted-foreground">供「文件 → 批量命名 → 影视识别」与任务刮削模块调用。</p>
              </div>
              <div className="space-y-1">
                <label className="text-[12.5px] font-medium text-muted-foreground">TMDB API 密钥</label>
                <KInput type="password" className="font-mono text-[12px]" value={tmdbApiKey} onChange={e => setTmdbApiKey(e.target.value)} placeholder="在 themoviedb.org 设置页申请" />
              </div>
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">默认匹配语言</label>
                  <KSelect
                    value={tmdbLang}
                    onValueChange={setTmdbLang}
                    options={[
                      { value: 'zh-CN', label: '简体中文 (zh-CN)' },
                      { value: 'zh-TW', label: '繁体中文 (zh-TW)' },
                      { value: 'ja-JP', label: '日文 (ja-JP)' },
                      { value: 'en-US', label: '英文 (en-US)' },
                    ]}
                  />
                </div>
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">Bangumi 访问令牌（可选）</label>
                  <KInput type="password" className="font-mono text-[12px]" value={bangumiToken} onChange={e => setBangumiToken(e.target.value)} placeholder="留空也可搜索公开条目" />
                </div>
              </div>
              <div className="space-y-1">
                <label className="text-[12.5px] font-medium text-muted-foreground">网络代理地址（国内访问 TMDB 建议配置）</label>
                <KInput className="font-mono text-[12px]" value={proxyUrl} onChange={e => setProxyUrl(e.target.value)} placeholder="http://127.0.0.1:7890" />
              </div>
              <div className="flex justify-end">
                <KButton
                  variant="primary"
                  size="sm"
                  onClick={async () => {
                    const next = { ...systemSettings, tmdbApiKey: tmdbApiKey.trim(), tmdbLang, bangumiToken: bangumiToken.trim(), proxyUrl: proxyUrl.trim() }
                    if (backendOnline) {
                      try { setSystemSettings(await api.saveSettings(next)) } catch (e: any) { toast.error(e.message); return }
                    } else {
                      setSystemSettings(next)
                    }
                    toast.success('影视识别设置已保存')
                  }}
                >
                  保存识别设置
                </KButton>
              </div>
            </div>
          )}

          {settingsTab === 'playback' && (
            <div className="space-y-4">
              <div className="soft-card p-5">
                <div className="mb-3 flex items-start justify-between gap-4">
                  <div>
                    <h2 className="text-[15.5px] font-semibold text-foreground">直链播放转发</h2>
                    <p className="text-[12.5px] text-muted-foreground num">
                      {mediaWarp.enabled ? `缓存命中率 ${mediaWarpStats.cacheHitRate} · 并发防风控保护运行中` : '302 直链转发已停用'}
                    </p>
                  </div>
                  <KSwitch checked={mediaWarp.enabled} onCheckedChange={v => setMediaWarp(p => ({ ...p, enabled: v }))} />
                </div>
                <SwitchRow title="安全签名" desc="为播放地址附加 HMAC 签名，防止外部盗刷与猜解路径" checked={mediaWarp.signEnabled} onCheckedChange={v => setMediaWarp(p => ({ ...p, signEnabled: v }))} />
                <SwitchRow title="内网 302 免签放行" desc="使用局域网 IP 访问自带 302 代理时自动免签直通" checked={mediaWarp.lanBypass} onCheckedChange={v => setMediaWarp(p => ({ ...p, lanBypass: v }))} />
                <div className="mt-4 grid grid-cols-1 gap-3 sm:grid-cols-2">
                  <div className="space-y-1">
                    <label className="text-[12.5px] font-medium text-muted-foreground">默认云盘 STRM 生成模式</label>
                    <KSelect
                      value={mediaWarp.linkMode}
                      onValueChange={v => setMediaWarp(p => ({ ...p, linkMode: v }))}
                      options={[
                        { value: 'fileid', label: '文件编号模式（推荐，请求少起播快）' },
                        { value: 'path', label: '路径兼容模式（直观通用）' },
                      ]}
                    />
                  </div>
                  <div className="space-y-1">
                    <label className="text-[12.5px] font-medium text-muted-foreground">链接有效期</label>
                    <KSelect
                      value={mediaWarp.ttl}
                      onValueChange={v => setMediaWarp(p => ({ ...p, ttl: v }))}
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
                  <code className="truncate font-mono text-[12px] text-foreground/85">{sampleUrl}</code>
                  <KButton
                    variant="outline"
                    size="sm"
                    onClick={() => void copyText(sampleUrl, '已复制播放链接样例')}
                  >
                    复制
                  </KButton>
                </div>
                <div className="mt-3 flex justify-end">
                  <KButton variant="primary" size="sm" disabled={savingMw} onClick={() => void persistMediaWarp(mediaWarp)}>
                    保存播放设置
                  </KButton>
                </div>
              </div>

              <div className="soft-card divide-y divide-border/75 overflow-hidden">
                <div className="flex items-center justify-between px-5 py-3.5">
                  <span className="text-[15px] font-semibold text-foreground">媒体服务器</span>
                  <KButton variant="outline" size="sm" onClick={() => { setMsDraft({ name: '', type: 'emby', host: 'http://127.0.0.1:8096', apiKey: '', autoRefresh: true }); setMsAddOpen(true) }}>
                    <Plus className="h-3.5 w-3.5" /> 添加服务器
                  </KButton>
                </div>
                {mediaServers.length === 0 ? (
                  <div className="px-5 py-8 text-center text-[13px] text-muted-foreground">暂未配置媒体服务器，点击右上角添加 Emby / Jellyfin / 飞牛影视 / Plex。</div>
                ) : mediaServers.map(ms => (
                  <div key={ms.id} className="flex flex-wrap items-center justify-between gap-3 px-5 py-3.5">
                    <div className="min-w-0">
                      <div className="flex items-center gap-2.5">
                        <span className="text-[14px] font-medium text-foreground">{ms.name}</span>
                        {ms.status === 'online' ? <StatusText tone="success">已连接</StatusText> : <StatusText tone="muted">待配置</StatusText>}
                      </div>
                      <div className="truncate font-mono text-[12px] text-muted-foreground">{ms.host}</div>
                    </div>
                    <div className="flex items-center gap-2">
                      <KButton
                        variant="outline"
                        size="sm"
                        onClick={async () => {
                          if (!backendOnline) { toast.success(`「${ms.name}」连接正常（预览态）`); return }
                          try {
                            const res = await api.testMediaServer(ms.id)
                            if (res.ok) {
                              setMediaServers(p => p.map(x => (x.id === ms.id ? { ...x, status: 'online' } : x)))
                              toast.success(`「${ms.name}」连通正常，延时 ${res.latency}`)
                            } else {
                              toast.warning(`「${ms.name}」连接失败：${res.error}`)
                            }
                          } catch (e: any) { toast.error(e.message) }
                        }}
                      >
                        测试
                      </KButton>
                      <KButton variant="outline" size="sm" onClick={async () => {
                        if (backendOnline) {
                          try { await api.refreshMediaServer(ms.id, ''); toast.success(`已向「${ms.name}」发送刷新请求`) } catch (e: any) { toast.error(e.message) }
                        } else {
                          toast.success(`已向「${ms.name}」发送刷新请求`)
                        }
                      }}>刷新</KButton>
                      <KButton
                        variant="ghost"
                        size="sm"
                        className="destructive-text"
                        onClick={async () => {
                          const next = mediaServers.filter(x => x.id !== ms.id)
                          if (backendOnline) {
                            try { await api.saveMediaServers(next) } catch (e: any) { toast.error(e.message); return }
                          }
                          setMediaServers(next)
                          toast.success(`已移除「${ms.name}」`)
                        }}
                      >
                        移除
                      </KButton>
                      <div className="flex items-center gap-1.5 pl-1 text-[12px] text-muted-foreground">
                        <span>自动刷新</span>
                        <KSwitch
                          checked={ms.autoRefresh}
                          onCheckedChange={async v => {
                            const next = mediaServers.map(x => (x.id === ms.id ? { ...x, autoRefresh: v } : x))
                            setMediaServers(next)
                            if (backendOnline) {
                              try { await api.saveMediaServers(next) } catch (e: any) { toast.error(e.message) }
                            }
                          }}
                        />
                      </div>
                    </div>
                  </div>
                ))}
              </div>

              <div className="soft-card overflow-hidden">
                <button
                  type="button"
                  onClick={() => setProxyOpen(v => !v)}
                  className="flex w-full items-center justify-between gap-4 px-5 py-4 text-left hover:bg-subtle"
                >
                  <div className="flex flex-wrap items-center gap-3">
                    <span className="text-[14px] font-medium text-foreground">播放代理与媒体缓存（MediaWarp）</span>
                    <StatusText tone={mediaWarpStats.proxyRunning ? 'success' : mediaWarp.proxyEnabled ? 'warning' : 'muted'}>
                      {mediaWarpStats.proxyRunning ? `运行中 ${mediaWarpStats.proxyListenAddr || ':' + mediaWarp.proxyPort}` : mediaWarp.proxyEnabled ? '待启动' : '未启用'}
                    </StatusText>
                  </div>
                  <CaretDown className={cn('h-4 w-4 text-muted-foreground transition-transform duration-150', proxyOpen && 'rotate-180')} />
                </button>
                {proxyOpen && (
                  <div className="anim-acc space-y-4 border-t border-border/60 bg-subtle/40 px-5 py-4">
                    <SwitchRow
                      title="启用 MediaWarp 前置反向代理"
                      desc="修改端口或上游地址前请先停止代理"
                      checked={mediaWarp.proxyEnabled}
                      onCheckedChange={v => setMediaWarp(p => ({ ...p, proxyEnabled: v }))}
                    />
                    <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                      <div className="space-y-1">
                        <label className="text-[12.5px] font-medium text-muted-foreground">监听地址</label>
                        <KSelect
                          value={mediaWarp.proxyBind || '0.0.0.0'}
                          onValueChange={v => setMediaWarp(p => ({ ...p, proxyBind: v }))}
                          options={[
                            { value: '0.0.0.0', label: '局域网可达 (0.0.0.0)' },
                            { value: '127.0.0.1', label: '仅本机 (127.0.0.1)' },
                          ]}
                        />
                      </div>
                      <div className="space-y-1">
                        <label className="text-[12.5px] font-medium text-muted-foreground">监听端口</label>
                        <KInput
                          className="num"
                          value={mediaWarp.proxyPort}
                          onChange={e => setMediaWarp(p => ({ ...p, proxyPort: Number(e.target.value) || 8097 }))}
                        />
                      </div>
                      <div className="space-y-1">
                        <label className="text-[12.5px] font-medium text-muted-foreground">上游媒体服务器地址</label>
                        <KInput
                          className="font-mono text-[12px]"
                          value={mediaWarp.proxyUpstream}
                          onChange={e => setMediaWarp(p => ({ ...p, proxyUpstream: e.target.value }))}
                        />
                      </div>
                    </div>

                    <div className="space-y-2 rounded-xl border border-border bg-card p-3.5">
                      <div className="flex items-center justify-between">
                        <span className="text-[12.5px] font-semibold text-foreground">路径映射（服务器前缀 → 存储连接）</span>
                        <KButton variant="outline" size="sm" onClick={() => setMediaWarp(p => ({ ...p, pathMappings: [...(p.pathMappings || []), { serverPrefix: '/media', storageId: storages[0]?.id || '', storagePrefix: '/' }] }))}>
                          添加映射
                        </KButton>
                      </div>
                      {(mediaWarp.pathMappings || []).map((pm, idx) => (
                        <div key={idx} className="grid grid-cols-1 gap-2 sm:grid-cols-[1fr_130px_1fr_auto]">
                          <KInput className="font-mono text-[12px]" placeholder="服务器路径前缀" value={pm.serverPrefix} onChange={e => setMediaWarp(p => ({ ...p, pathMappings: p.pathMappings.map((x, i) => (i === idx ? { ...x, serverPrefix: e.target.value } : x)) }))} />
                          <KSelect value={pm.storageId} onValueChange={v => setMediaWarp(p => ({ ...p, pathMappings: p.pathMappings.map((x, i) => (i === idx ? { ...x, storageId: v } : x)) }))} options={storages.map(s => ({ value: s.id, label: s.name }))} />
                          <KInput className="font-mono text-[12px]" placeholder="存储内前缀" value={pm.storagePrefix} onChange={e => setMediaWarp(p => ({ ...p, pathMappings: p.pathMappings.map((x, i) => (i === idx ? { ...x, storagePrefix: e.target.value } : x)) }))} />
                          <KButton variant="ghost" size="sm" onClick={() => setMediaWarp(p => ({ ...p, pathMappings: p.pathMappings.filter((_, i) => i !== idx) }))}>删除</KButton>
                        </div>
                      ))}
                    </div>

                    <div className="space-y-1 rounded-xl border border-border bg-card p-3.5">
                      <div className="mb-1 text-[12.5px] font-semibold text-foreground">直连播放策略</div>
                      <SwitchRow title="强制关闭服务器端转码" desc="改写播放信息，避免消耗 NAS CPU" checked={mediaWarp.disableTranscode} onCheckedChange={v => setMediaWarp(p => ({ ...p, disableTranscode: v }))} />
                      <SwitchRow title="优先直连播放" checked={mediaWarp.forceDirectPlay} onCheckedChange={v => setMediaWarp(p => ({ ...p, forceDirectPlay: v }))} />
                      <SwitchRow title="优化 STRM 首播速度" desc="异步预热直链缓存，不提前上报进度（防误标已播放）" checked={mediaWarp.prewarm} onCheckedChange={v => setMediaWarp(p => ({ ...p, prewarm: v }))} />
                      <SwitchRow title="Infuse 原盘 ISO 兼容修复" checked={mediaWarp.infuseIsoFix} onCheckedChange={v => setMediaWarp(p => ({ ...p, infuseIsoFix: v }))} />
                    </div>

                    <div className="space-y-2.5 rounded-xl border border-border bg-card p-3.5">
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <div className="text-[12.5px] font-semibold text-foreground">播放器过滤</div>
                        <div className="w-32">
                          <KSelect
                            value={mediaWarp.clientFilterMode}
                            onValueChange={v => setMediaWarp(p => ({ ...p, clientFilterMode: v as 'off' | 'whitelist' | 'blacklist' }))}
                            options={[
                              { value: 'off', label: '关闭过滤' },
                              { value: 'whitelist', label: '仅白名单' },
                              { value: 'blacklist', label: '拦截黑名单' },
                            ]}
                          />
                        </div>
                      </div>
                      {mediaWarp.clientFilterMode !== 'off' && (
                        <KInput
                          placeholder="用逗号分隔，例如：Infuse, VidHub, SenPlayer"
                          value={mediaWarp.clientFilterList.join(', ')}
                          onChange={e =>
                            setMediaWarp(p => ({
                              ...p,
                              clientFilterList: e.target.value.split(/[,，]/).map(s => s.trim()).filter(Boolean),
                            }))
                          }
                        />
                      )}
                    </div>

                    <div className="space-y-3 rounded-xl border border-border bg-card p-3.5">
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <div>
                          <div className="text-[12.5px] font-semibold text-foreground">海报与图片缓存（内存 + 磁盘二级）</div>
                          <div className="text-[11.5px] text-muted-foreground num">
                            命中率 {mediaWarpStats.imageHitRate} · 内存命中 {mediaWarpStats.imageMemHits} · 磁盘命中 {mediaWarpStats.imageDiskHits} · 未命中 {mediaWarpStats.imageMisses} · 占用 {((mediaWarpStats.imageMemBytes || 0) / 1048576).toFixed(1)} MB 内存 / {((mediaWarpStats.imageDiskBytes || 0) / 1048576).toFixed(1)} MB 磁盘
                          </div>
                        </div>
                        <KButton
                          variant="outline"
                          size="sm"
                          onClick={async () => {
                            if (!backendOnline) { toast.info('当前为离线预览模式'); return }
                            try {
                              const res = await api.clearMediaWarpCache('image')
                              setMediaWarpStats(res.stats)
                              toast.success('已清空海报与图片缓存')
                            } catch (e: any) { toast.error(e.message) }
                          }}
                        >
                          清空图片缓存
                        </KButton>
                      </div>
                      <SwitchRow
                        title="启用海报与图片缓存"
                        desc="覆盖 Emby / Jellyfin / 飞牛图片路由，自动忽略 api_key 与 tag 参数防重启失效"
                        checked={mediaWarp.imageCacheEnabled}
                        onCheckedChange={v => setMediaWarp(p => ({ ...p, imageCacheEnabled: v }))}
                      />
                      <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                        <div className="space-y-1">
                          <label className="text-[12px] font-medium text-muted-foreground">缓存有效期</label>
                          <KSelect
                            value={mediaWarp.imageCacheTtl || '72h'}
                            onValueChange={v => setMediaWarp(p => ({ ...p, imageCacheTtl: v }))}
                            options={[
                              { value: '10m', label: '10 分钟' },
                              { value: '24h', label: '24 小时' },
                              { value: '72h', label: '72 小时（推荐）' },
                              { value: '7d', label: '7 天' },
                            ]}
                          />
                        </div>
                        <div className="space-y-1">
                          <label className="text-[12px] font-medium text-muted-foreground">内存上限（MB）</label>
                          <KInput
                            className="num"
                            value={mediaWarp.imageMemMaxMb}
                            onChange={e => setMediaWarp(p => ({ ...p, imageMemMaxMb: Math.max(0, Number(e.target.value) || 0) }))}
                          />
                        </div>
                        <div className="space-y-1">
                          <label className="text-[12px] font-medium text-muted-foreground">磁盘上限（MB）</label>
                          <KInput
                            className="num"
                            value={mediaWarp.imageDiskMaxMb}
                            onChange={e => setMediaWarp(p => ({ ...p, imageDiskMaxMb: Math.max(0, Number(e.target.value) || 0) }))}
                          />
                        </div>
                      </div>
                      <SwitchRow
                        title="启用磁盘持久化缓存"
                        desc="重启服务后直接复用既有磁盘缓存，避免重复回源媒体服务器"
                        checked={mediaWarp.imageDiskEnabled}
                        onCheckedChange={v => setMediaWarp(p => ({ ...p, imageDiskEnabled: v }))}
                      />
                      <div className="space-y-1">
                        <label className="text-[12px] font-medium text-muted-foreground">自定义缓存根目录（留空则使用数据目录/mediawarp-cache）</label>
                        <KInput
                          className="font-mono text-[12px]"
                          placeholder="可选，例如：/vol1/cirro/mediawarp-cache"
                          value={mediaWarp.cacheDir || ''}
                          onChange={e => setMediaWarp(p => ({ ...p, cacheDir: e.target.value }))}
                        />
                      </div>
                    </div>

                    <div className="space-y-3 rounded-xl border border-border bg-card p-3.5">
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <div>
                          <div className="text-[12.5px] font-semibold text-foreground">字幕缓存与动态转码（SRT / VTT → ASS）</div>
                          <div className="text-[11.5px] text-muted-foreground num">
                            命中率 {mediaWarpStats.subtitleHitRate} · 内存 {mediaWarpStats.subtitleMemHits} · 磁盘 {mediaWarpStats.subtitleDiskHits} · 动态转码 {mediaWarpStats.subtitleTranscoded} 次 · 占用 {((mediaWarpStats.subtitleMemBytes || 0) / 1048576).toFixed(1)} MB 内存 / {((mediaWarpStats.subtitleDiskBytes || 0) / 1048576).toFixed(1)} MB 磁盘
                          </div>
                        </div>
                        <KButton
                          variant="outline"
                          size="sm"
                          onClick={async () => {
                            if (!backendOnline) { toast.info('当前为离线预览模式'); return }
                            try {
                              const res = await api.clearMediaWarpCache('subtitle')
                              setMediaWarpStats(res.stats)
                              toast.success('已清空字幕缓存')
                            } catch (e: any) { toast.error(e.message) }
                          }}
                        >
                          清空字幕缓存
                        </KButton>
                      </div>
                      <SwitchRow
                        title="启用字幕缓存"
                        desc="覆盖 Emby / Jellyfin / 飞牛字幕接口，修改下方 ASS 样式自动失效旧缓存"
                        checked={mediaWarp.subtitleCacheEnabled}
                        onCheckedChange={v => setMediaWarp(p => ({ ...p, subtitleCacheEnabled: v }))}
                      />
                      <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                        <div className="space-y-1">
                          <label className="text-[12px] font-medium text-muted-foreground">缓存有效期</label>
                          <KSelect
                            value={mediaWarp.subtitleCacheTtl || '2h'}
                            onValueChange={v => setMediaWarp(p => ({ ...p, subtitleCacheTtl: v }))}
                            options={[
                              { value: '30m', label: '30 分钟' },
                              { value: '2h', label: '2 小时（推荐）' },
                              { value: '24h', label: '24 小时' },
                              { value: '7d', label: '7 天' },
                            ]}
                          />
                        </div>
                        <div className="space-y-1">
                          <label className="text-[12px] font-medium text-muted-foreground">内存上限（MB）</label>
                          <KInput
                            className="num"
                            value={mediaWarp.subtitleMemMaxMb}
                            onChange={e => setMediaWarp(p => ({ ...p, subtitleMemMaxMb: Math.max(0, Number(e.target.value) || 0) }))}
                          />
                        </div>
                        <div className="space-y-1">
                          <label className="text-[12px] font-medium text-muted-foreground">磁盘上限（MB）</label>
                          <KInput
                            className="num"
                            value={mediaWarp.subtitleDiskMaxMb}
                            onChange={e => setMediaWarp(p => ({ ...p, subtitleDiskMaxMb: Math.max(0, Number(e.target.value) || 0) }))}
                          />
                        </div>
                      </div>
                      <SwitchRow
                        title="启用字幕磁盘持久化"
                        checked={mediaWarp.subtitleDiskEnabled}
                        onCheckedChange={v => setMediaWarp(p => ({ ...p, subtitleDiskEnabled: v }))}
                      />
                      <div className="space-y-1 border-t border-border/70 pt-2.5">
                        <SwitchRow
                          title="启用动态字幕转码为 ASS"
                          desc="自动识别 UTF-8 / UTF-16 / GB18030 编码并保留粗斜下划线与颜色标签"
                          checked={mediaWarp.subtitleTranscodeEnabled}
                          onCheckedChange={v => setMediaWarp(p => ({ ...p, subtitleTranscodeEnabled: v }))}
                        />
                        <SwitchRow title="SRT 自动转 ASS" checked={mediaWarp.subtitleSrt2Ass} onCheckedChange={v => setMediaWarp(p => ({ ...p, subtitleSrt2Ass: v }))} />
                        <SwitchRow title="VTT 自动转 ASS" checked={mediaWarp.subtitleVtt2Ass} onCheckedChange={v => setMediaWarp(p => ({ ...p, subtitleVtt2Ass: v }))} />
                        <SwitchRow
                          title="改写 PlaybackInfo 外挂字幕流为 ASS"
                          desc="让播放器以原生 ASS 渲染，上游仍拉取原始 SRT/VTT 避免服务端转码"
                          checked={mediaWarp.subtitleRewritePlaybackInfo}
                          onCheckedChange={v => setMediaWarp(p => ({ ...p, subtitleRewritePlaybackInfo: v }))}
                        />
                      </div>
                      <div className="space-y-1.5 border-t border-border/70 pt-2.5">
                        <div className="flex items-center justify-between gap-2">
                          <label className="text-[12px] font-medium text-muted-foreground">ASS 字幕样式定义（每行一条）</label>
                          <KButton
                            variant="ghost"
                            size="sm"
                            onClick={() =>
                              setMediaWarp(p => ({
                                ...p,
                                subtitleAssStyle: [
                                  'Format: Name, Fontname, Fontsize, PrimaryColour, SecondaryColour, OutlineColour, BackColour, Bold, Italic, Underline, StrikeOut, ScaleX, ScaleY, Spacing, Angle, BorderStyle, Outline, Shadow, Alignment, MarginL, MarginR, MarginV, Encoding',
                                  'Style: Default,楷体,20,&H03FFFFFF,&H00FFFFFF,&H00000000,&H02000000,-1,0,0,0,100,100,0,0,1,1.5,0.5,2,10,10,12,1',
                                ],
                              }))
                            }
                          >
                            恢复默认样式
                          </KButton>
                        </div>
                        <textarea
                          value={(mediaWarp.subtitleAssStyle || []).join('\n')}
                          onChange={e =>
                            setMediaWarp(p => ({
                              ...p,
                              subtitleAssStyle: e.target.value.split(/\r?\n/).map(s => s.trim()).filter(Boolean),
                            }))
                          }
                          className="min-h-[82px] w-full rounded-lg border border-input bg-subtle p-2.5 font-mono text-[11.5px] focus:border-primary focus:outline-none"
                        />
                      </div>
                    </div>

                    <div className="flex items-center justify-between gap-2">
                      <span className="text-[12px] text-muted-foreground num">
                        已拦截 {mediaWarpStats.blockedClients} 次 · 302 跳转 {mediaWarpStats.redirected302} 次
                      </span>
                      <KButton variant="primary" size="sm" disabled={savingMw} onClick={() => void persistMediaWarp(mediaWarp)}>
                        {savingMw ? '应用中...' : '应用 MediaWarp 配置'}
                      </KButton>
                    </div>
                  </div>
                )}
              </div>

              {/* Local Media Library Health Audit (MediaAssetGraph) */}
              <div className="soft-card p-5">
                <div className="flex flex-wrap items-center justify-between gap-3">
                  <div>
                    <h3 className="text-[15px] font-semibold text-foreground">本地媒体库健康巡检</h3>
                    <p className="text-[12.5px] text-muted-foreground">一键排查缺集、1080p/4K 重片、死链 STRM 与未识别文件</p>
                  </div>
                  <KButton
                    variant="outline"
                    size="sm"
                    disabled={auditingLib}
                    onClick={async () => {
                      setAuditingLib(true)
                      try {
                        if (backendOnline) {
                          const res = await api.runLibraryAudit()
                          setAuditStats(res.stats)
                          setMediaAssets(res.assets)
                          toast.success(`巡检完成：共 ${res.stats.total} 项`)
                        } else {
                          setAuditStats({ total: 128, ok: 123, duplicate: 2, deadLink: 1, unmatched: 1, missing: 1 })
                          setMediaAssets([
                            { id: 'd1', mediaType: 'movie', title: 'Dune 2024', localPath: '/movies/Dune.2024.1080p.mkv', state: 'DUPLICATE', detail: '存在 1080p 与 4K 双版本' },
                            { id: 'd2', mediaType: 'strm', title: 'Broken Link', localPath: '/strm/Broken.strm', state: 'DEAD_LINK', detail: '目标地址为空或无效' },
                            { id: 'd3', mediaType: 'episode', title: 'Frieren', localPath: '/strm/Frieren', state: 'MISSING', detail: '疑似缺失 S01E02' },
                          ])
                          toast.success('模拟巡检完成：发现 5 项待留意')
                        }
                      } catch (e: any) {
                        toast.error(`巡检失败：${e.message}`)
                      } finally {
                        setAuditingLib(false)
                      }
                    }}
                  >
                    <ArrowsClockwise className={cn('h-3.5 w-3.5', auditingLib && 'animate-spin')} />
                    {auditingLib ? '巡检中' : '立即巡检'}
                  </KButton>
                </div>
                <div className="mt-4 grid grid-cols-2 gap-2.5 sm:grid-cols-5">
                  {[
                    ['正常', auditStats.ok, 'success-text', 'OK'],
                    ['重片', auditStats.duplicate, 'warning-text', 'DUPLICATE'],
                    ['失效链接', auditStats.deadLink, 'destructive-text', 'DEAD_LINK'],
                    ['缺集', auditStats.missing, 'warning-text', 'MISSING'],
                    ['未识别', auditStats.unmatched, 'text-muted-foreground', 'UNMATCHED'],
                  ].map(([lbl, val, cls, key]) => (
                    <button
                      type="button"
                      key={lbl as string}
                      onClick={() => setAssetFilter(prev => (prev === key ? 'ALL' : (key as string)))}
                      className={cn(
                        'pressable rounded-xl border bg-subtle px-3 py-2.5 text-center',
                        assetFilter === key ? 'border-primary bg-primary-soft/60' : 'border-border',
                      )}
                    >
                      <div className="text-[11.5px] text-muted-foreground">{lbl as string}</div>
                      <div className={cn('mt-0.5 text-[18px] font-semibold num', cls as string)}>{val as number}</div>
                    </button>
                  ))}
                </div>
                {mediaAssets.filter(a => assetFilter === 'ALL' || a.state === assetFilter).length > 0 && (
                  <div className="mt-3 max-h-48 divide-y divide-border/70 overflow-y-auto rounded-xl border border-border bg-subtle text-[12px]">
                    {mediaAssets.filter(a => assetFilter === 'ALL' || a.state === assetFilter).slice(0, 12).map(a => (
                      <div key={a.id} className="flex items-center justify-between gap-2 px-3 py-2">
                        <span className="truncate font-mono text-foreground">{a.title}</span>
                        <span className="shrink-0 text-muted-foreground">{a.detail || a.state}</span>
                      </div>
                    ))}
                  </div>
                )}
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
                      全部 {capabilitiesCount} 项系统能力向 Claude Desktop、Cursor 等外部 AI 客户端开放；通过客户端权限控制访问边界，所有关键变更记入操作账本并支持一键撤销。
                    </p>
                  </div>
                  <KSwitch
                    checked={mcpEnabled}
                    onCheckedChange={async v => {
                      setMcpEnabled(v)
                      if (backendOnline) {
                        try {
                          const updated = await api.saveSettings({ ...systemSettings, mcpEnabled: v })
                          setSystemSettings(updated)
                        } catch (e: any) { toast.error(e.message) }
                      }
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
                      if (next && backendOnline && mcpCaps.length === 0) {
                        api.listMcpCapabilities().then(list => Array.isArray(list) && setMcpCaps(list)).catch(() => {})
                      }
                    }}
                  >
                    {showCaps ? '收起' : '查看'}已开放能力清单（{mcpCaps.length || capabilitiesCount} 项）
                  </KButton>
                  {showCaps && (
                    <div className="mt-3 grid max-h-64 grid-cols-1 gap-2 overflow-y-auto sm:grid-cols-2">
                      {mcpCaps.length > 0 ? mcpCaps.map(c => (
                        <div key={c.id} className="rounded-lg border border-border bg-subtle px-3 py-2">
                          <div className="flex items-center justify-between gap-2 text-[12px]">
                            <code className="font-mono font-medium text-foreground">{c.id}</code>
                            <span className="rounded bg-card px-1.5 py-0.5 text-[10.5px] text-muted-foreground">{PERM_LABEL[c.perm] || c.perm}</span>
                          </div>
                          <div className="mt-0.5 text-[11.5px] text-muted-foreground">{c.summary}</div>
                        </div>
                      )) : (
                        <div className="col-span-full rounded-lg border border-border bg-subtle px-3 py-4 text-center text-[12.5px] text-muted-foreground">
                          {backendOnline ? '正在读取真实能力清单...' : '离线预览态（连接后端后动态加载全部 MCP 工具）'}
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
                    <Copy className="h-3.5 w-3.5" /> 复制接入配置
                  </KButton>
                </div>
              </div>

              <div className="soft-card divide-y divide-border/75 overflow-hidden">
                <div className="flex items-center justify-between px-5 py-3.5">
                  <h3 className="text-[15px] font-semibold text-foreground">客户端访问密钥</h3>
                  <KButton variant="outline" size="sm" onClick={() => setMcpAddOpen(true)}>
                    <Plus className="h-3.5 w-3.5" /> 新增密钥
                  </KButton>
                </div>
                {mcpClients.map(c => (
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
                                try { await api.revokeMcpClient(c.id) } catch (e: any) { toast.error(e.message); return }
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
            <div className="soft-card space-y-4 p-5">
              <div>
                <SwitchRow title="后台计划调度总开关" desc="关闭后暂停全部定时任务，仍可手动触发" checked={schedulerRunning} onCheckedChange={setSchedulerRunning} />
                <SwitchRow title="子进程隔离与心跳保护" checked={heartbeatGuard} onCheckedChange={setHeartbeatGuard} />
                <SwitchRow title="可复核自动清源总开关" checked={globalCleanup} onCheckedChange={setGlobalCleanup} />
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
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">全局网络代理（供影视识别使用）</label>
                  <KInput className="font-mono text-[12.5px]" value={proxyUrl} onChange={e => setProxyUrl(e.target.value)} placeholder="http://127.0.0.1:7890" />
                </div>
                <div className="flex justify-end">
                  <KButton
                    variant="primary"
                    size="sm"
                    onClick={async () => {
                      const next = {
                        ...systemSettings,
                        schedulerRunning,
                        heartbeatGuard,
                        globalCleanup,
                        maxRetries: Number(maxRetries) || 0,
                        maxStorages: Number(maxStorages) || 1,
                        maxTasks: Number(maxTasks) || 1,
                        proxyUrl: proxyUrl.trim(),
                      }
                      if (backendOnline) {
                        try {
                          const saved = await api.saveSettings(next)
                          setSystemSettings(saved)
                        } catch (e: any) { toast.error(e.message); return }
                      } else {
                        setSystemSettings(next)
                      }
                      toast.success('常规设置已保存')
                    }}
                  >
                    保存常规设置
                  </KButton>
                </div>
              <div className="space-y-1">
                <label className="text-[12.5px] font-medium text-muted-foreground">当前附属文件扩展名（在「STRM 设置」中修改）</label>
                <div className="rounded-lg border border-border bg-subtle px-3 py-2 font-mono text-[12px] text-muted-foreground">
                  {(Array.isArray(systemSettings.copyExts) && systemSettings.copyExts.length > 0
                    ? systemSettings.copyExts
                    : ['srt', 'ass', 'ssa', 'vtt', 'jpg', 'jpeg', 'png', 'webp', 'nfo']
                  ).map((e: string) => (e.startsWith('.') ? e : '.' + e)).join(' / ')}
                </div>
              </div>
            </div>
          )}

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
                        setMigrateErr('')
                        setMigratePreview(null)
                        setMigrateOpen(true)
                        if (backendOnline) {
                          try {
                            setMigratePreview(await api.previewMigrate())
                          } catch (e: any) {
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
                      onClick={async () => {
                        if (backendOnline) {
                          try {
                            const snap = await api.createBackup('手动热快照')
                            setBackups(p => [snap, ...p])
                            toast.success('已创建并校验最新配置快照')
                          } catch (e: any) { toast.error(e.message) }
                        } else {
                          setBackups(p => [{ id: 'bk_' + Date.now(), time: '刚刚', ver: appVersion, size: '4.3 MB', note: '手动热快照', verified: true }, ...p])
                          toast.success('已创建并校验最新配置快照')
                        }
                      }}
                    >
                      <Plus className="h-3.5 w-3.5" /> 立即备份
                    </KButton>
                  </div>
                </div>
              </div>
              <div className="soft-card divide-y divide-border/75 overflow-hidden">
                {backups.map(b => (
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
                        onClick={async () => {
                          if (!backendOnline) { toast.success('备份完整性校验通过（预览态）'); return }
                          try {
                            const res = await api.verifyBackup(b.id)
                            setBackups(prev => prev.map(x => (x.id === b.id ? { ...x, verified: res.ok } : x)))
                            if (res.ok) toast.success(`校验通过（SHA-256: ${res.sha256.slice(0, 12)}...）`)
                            else toast.error('快照校验失败，文件可能已损坏')
                          } catch (e: any) { toast.error(`校验失败：${e.message}`) }
                        }}
                      >
                        校验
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
                                toast.success('快照恢复完成，正在重新加载...')
                                setTimeout(() => window.location.reload(), 600)
                              } catch (e: any) { toast.error(`恢复失败：${e.message}`) }
                            },
                          })
                        }
                      >
                        安全恢复
                      </KButton>
                    </div>
                  </div>
                ))}
              </div>
              <div className="soft-card space-y-4 p-5">
                <div className="space-y-2">
                  <SwitchRow title="管理端登录密码保护" desc="开启后访问控制台与接口均需先输入密码登录" checked={authEnabled} onCheckedChange={setAuthEnabled} />
                  {authEnabled && (
                    <div className="flex flex-wrap items-center gap-2 rounded-lg border border-border bg-subtle p-3">
                      <KInput
                        type="password"
                        className="flex-1 min-w-[180px]"
                        placeholder="设置或修改管理密码（留空保持原有密码）"
                        value={adminPassDraft}
                        onChange={e => setAdminPassDraft(e.target.value)}
                      />
                      <KButton
                        variant="primary"
                        size="sm"
                        onClick={async () => {
                          const next = { ...systemSettings, authEnabled, ...(adminPassDraft ? { adminPassword: adminPassDraft } : {}) }
                          if (backendOnline) {
                            try {
                              setSystemSettings(await api.saveSettings(next))
                              setAdminPassDraft('')
                            } catch (e: any) { toast.error(e.message); return }
                          } else {
                            setSystemSettings(next)
                          }
                          toast.success('安全认证设置已保存')
                        }}
                      >
                        保存安全设置
                      </KButton>
                    </div>
                  )}
                  {!authEnabled && systemSettings.authEnabled && (
                    <div className="flex justify-end">
                      <KButton
                        variant="outline"
                        size="sm"
                        onClick={async () => {
                          const next = { ...systemSettings, authEnabled: false }
                          if (backendOnline) {
                            try { setSystemSettings(await api.saveSettings(next)) } catch (e: any) { toast.error(e.message); return }
                          } else {
                            setSystemSettings(next)
                          }
                          toast.success('已关闭管理端登录保护')
                        }}
                      >
                        应用关闭密码保护
                      </KButton>
                    </div>
                  )}
                  <SwitchRow title="紧凑列表密度" checked={compact} onCheckedChange={setCompact} />
                </div>
                <div className="space-y-2 border-t border-border pt-4">
                  <div className="text-[13.5px] font-medium text-foreground">配色方案</div>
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
                        <span className="h-5 w-5 shrink-0 rounded-full border border-black/10" style={{ background: p.swatch }} />
                        <div className="min-w-0">
                          <div className="text-[13px] font-medium text-foreground">{p.label}</div>
                          <div className="truncate text-[11.5px] text-muted-foreground">{p.desc}</div>
                        </div>
                      </button>
                    ))}
                  </div>
                </div>
                <div className="grid grid-cols-1 gap-3 border-t border-border pt-4 sm:grid-cols-2">
                  <div className="rounded-lg border border-border bg-subtle px-3 py-2 text-[12.5px]">
                    <div className="text-muted-foreground">当前版本</div>
                    <div className="font-mono text-foreground">{appVersion}</div>
                  </div>
                  <div className="rounded-lg border border-border bg-subtle px-3 py-2 text-[12.5px]">
                    <div className="text-muted-foreground">运行模式</div>
                    <div className="text-foreground">{backendOnline ? '单二进制服务已连接' : '本地界面预览态'}</div>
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
                    onClick={() => {
                      if (backendOnline) {
                        window.open('/api/v2/diagnostics', '_blank')
                        toast.success('已开始下载脱敏诊断包')
                      } else {
                        toast.success('已导出脱敏诊断包（不含任何密钥与密码）')
                      }
                    }}
                  >
                    <DownloadSimple className="h-4 w-4" /> 导出脱敏诊断包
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
        onOpenChange={setMcpAddOpen}
        title="新增外部 AI 访问密钥"
        className="!w-[min(450px,calc(100vw-24px))]"
        footer={
          <>
            <span />
            <div className="flex gap-2">
              <KButton variant="outline" onClick={() => setMcpAddOpen(false)}>取消</KButton>
              <KButton
                variant="primary"
                onClick={async () => {
                  const nm = newMcpName.trim() || '新 AI 客户端'
                  const perms = [...newMcpPerms]
                  if (backendOnline) {
                    try {
                      const res = await api.createMcpClient(nm, perms)
                      setMcpClients(p => [res.client, ...p])
                      setNewMcpName('')
                      setMcpAddOpen(false)
                      setOneTimeKey({ name: nm, key: res.rawKey })
                    } catch (e: any) { toast.error(e.message) }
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
                }}
              >
                生成密钥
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
        onOpenChange={setMsAddOpen}
        title="添加媒体服务器"
        className="!w-[min(460px,calc(100vw-24px))]"
        footer={
          <>
            <span />
            <div className="flex gap-2">
              <KButton variant="outline" onClick={() => setMsAddOpen(false)}>取消</KButton>
              <KButton
                variant="primary"
                onClick={async () => {
                  const host = msDraft.host.trim()
                  if (!host) { toast.error('请填写服务器地址'); return }
                  const item = {
                    id: 'ms_' + Date.now(),
                    name: msDraft.name.trim() || msDraft.type.toUpperCase(),
                    type: msDraft.type,
                    host,
                    apiKey: msDraft.apiKey.trim(),
                    autoRefresh: msDraft.autoRefresh,
                    status: 'idle' as const,
                  }
                  const next = [...mediaServers, item]
                  if (backendOnline) {
                    try { await api.saveMediaServers(next) } catch (e: any) { toast.error(e.message); return }
                  }
                  setMediaServers(next)
                  setMsAddOpen(false)
                  toast.success(`已添加媒体服务器「${item.name}」`)
                }}
              >
                保存服务器
              </KButton>
            </div>
          </>
        }
      >
        <div className="space-y-3 p-5">
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <div className="space-y-1">
              <label className="text-[12.5px] font-medium text-muted-foreground">名称</label>
              <KInput value={msDraft.name} onChange={e => setMsDraft(d => ({ ...d, name: e.target.value }))} placeholder="例如：客厅 Emby" />
            </div>
            <div className="space-y-1">
              <label className="text-[12.5px] font-medium text-muted-foreground">类型</label>
              <KSelect
                value={msDraft.type}
                onValueChange={v => setMsDraft(d => ({ ...d, type: v }))}
                options={[
                  { value: 'emby', label: 'Emby' },
                  { value: 'jellyfin', label: 'Jellyfin' },
                  { value: 'fnos', label: '飞牛影视' },
                  { value: 'plex', label: 'Plex' },
                ]}
              />
            </div>
          </div>
          <div className="space-y-1">
            <label className="text-[12.5px] font-medium text-muted-foreground">服务地址</label>
            <KInput className="font-mono text-[12px]" value={msDraft.host} onChange={e => setMsDraft(d => ({ ...d, host: e.target.value }))} placeholder="http://192.168.1.20:8096" />
          </div>
          <div className="space-y-1">
            <label className="text-[12.5px] font-medium text-muted-foreground">API 密钥 / 令牌（可选）</label>
            <KInput type="password" className="font-mono text-[12px]" value={msDraft.apiKey} onChange={e => setMsDraft(d => ({ ...d, apiKey: e.target.value }))} placeholder="用于触发定向刷新" />
          </div>
          <SwitchRow title="任务完成后自动刷新" checked={msDraft.autoRefresh} onCheckedChange={v => setMsDraft(d => ({ ...d, autoRefresh: v }))} />
        </div>
      </KDialog>

      <KDialog
        open={migrateOpen}
        onOpenChange={setMigrateOpen}
        title="旧版配置无损迁移预览"
        className="!w-[min(460px,calc(100vw-24px))]"
        footer={
          <>
            <span />
            <div className="flex gap-2">
              <KButton variant="outline" onClick={() => setMigrateOpen(false)}>取消</KButton>
              <KButton
                variant="primary"
                disabled={backendOnline && (Boolean(migrateErr) || !migratePreview)}
                onClick={async () => {
                  if (backendOnline) {
                    try {
                      const rep = await api.applyMigrate()
                      toast.success(`已无损导入 ${rep.importedTasks ?? 0} 条任务、${rep.importedStorages ?? 0} 个存储，正在刷新...`)
                      setMigrateOpen(false)
                      setTimeout(() => window.location.reload(), 500)
                    } catch (e: any) { toast.error(e.message) }
                    return
                  }
                  toast.success('旧版配置已无损导入（预览态）')
                  setMigrateOpen(false)
                }}
              >
                开始无损导入
              </KButton>
            </div>
          </>
        }
      >
        <div className="space-y-2.5 p-5 text-[13px]">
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
              </div>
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
        onConfirm={() => { confirmState?.action(); setConfirmState(null) }}
      />
    </div>
  )
}
