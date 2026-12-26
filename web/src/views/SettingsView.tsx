import React, { useState } from 'react'
import {
  Archive,
  ArrowsClockwise,
  CaretDown,
  Copy,
  DownloadSimple,
  HardDrives,
  Info,
  PlugsConnected,
  Plus,
  ShieldCheck,
  SlidersHorizontal,
  TelevisionSimple,
} from '@phosphor-icons/react'
import { toast } from 'sonner'
import { PALETTES, useApp } from '@/data/store'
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
import { cn } from '@/lib/utils'

const SUB_TABS = [
  { id: 'storage', label: '存储', Icon: HardDrives },
  { id: 'playback', label: '播放', Icon: TelevisionSimple },
  { id: 'mcp', label: 'MCP', Icon: PlugsConnected },
  { id: 'general', label: '常规', Icon: SlidersHorizontal },
  { id: 'backup', label: '备份', Icon: Archive },
  { id: 'system', label: '系统', Icon: Info },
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
    playback,
    setPlayback,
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

  const sampleUrl = (() => {
    const base = playback.baseUrl.replace(/\/$/, '')
    const path = playback.linkMode === 'fileid' ? '/play/id/123_89421740' : '/play/123云盘/影视库/4K电影/Dune.Part.Two.mkv'
    if (!playback.signEnabled) return base + path
    const expMap: Record<string, string> = { '1h': '3600', '6h': '21600', '24h': '86400', '7d': '604800' }
    return `${base}${path}?sig=9a7e4c2b&ttl=${expMap[playback.ttl] || '21600'}`
  })()

  const mcpSnippet =
    mcpMode === 'stdio'
      ? JSON.stringify({ mcpServers: { cirro: { command: '/usr/local/bin/cirro', args: ['mcp'] } } }, null, 2)
      : JSON.stringify({ mcpServers: { cirro: { url: 'http://192.168.1.20:8086/mcp', headers: { Authorization: 'Bearer <你的访问密钥>' } } } }, null, 2)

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
                  <h2 className="text-[16px] font-semibold text-foreground">存储连接</h2>
                  <p className="text-[12.5px] text-muted-foreground">支持 11+ 类存储与扩展插槽，掉盘自动保护关联任务。</p>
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
                        onClick={() => {
                          setPingingId(s.id)
                          setTimeout(() => {
                            setPingingId(null)
                            if (s.status === 'offline') toast.warning(`「${s.name}」连接超时，请检查挂载状态`)
                            else toast.success(`「${s.name}」连通正常，延时 ${s.latency}`)
                          }, 420)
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
                            action: () => {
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

          {settingsTab === 'playback' && (
            <div className="space-y-4">
              <div className="soft-card p-5">
                <div className="mb-3 flex items-start justify-between gap-4">
                  <div>
                    <h2 className="text-[15.5px] font-semibold text-foreground">直链播放加速</h2>
                    <p className="text-[12.5px] text-muted-foreground num">缓存命中率 {playback.cacheHit} · 并发防风控保护运行中</p>
                  </div>
                  <KSwitch checked={playback.enabled} onCheckedChange={v => setPlayback(p => ({ ...p, enabled: v }))} />
                </div>
                <SwitchRow title="防盗链校验" desc="为播放地址附加动态校验，防止外部盗刷" checked={playback.signEnabled} onCheckedChange={v => setPlayback(p => ({ ...p, signEnabled: v }))} />
                <SwitchRow title="局域网免校验直通" checked={playback.lanBypass} onCheckedChange={v => setPlayback(p => ({ ...p, lanBypass: v }))} />
                <div className="mt-4 grid grid-cols-1 gap-3 sm:grid-cols-2">
                  <div className="space-y-1">
                    <label className="text-[12.5px] font-medium text-muted-foreground">链接模式</label>
                    <KSelect
                      value={playback.linkMode}
                      onValueChange={v => setPlayback(p => ({ ...p, linkMode: v }))}
                      options={[
                        { value: 'fileid', label: '文件唯一编号（移动仍有效）' },
                        { value: 'path', label: '目录路径模式' },
                      ]}
                    />
                  </div>
                  <div className="space-y-1">
                    <label className="text-[12.5px] font-medium text-muted-foreground">链接有效期</label>
                    <KSelect
                      value={playback.ttl}
                      onValueChange={v => setPlayback(p => ({ ...p, ttl: v }))}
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
                    onClick={() => { navigator.clipboard?.writeText(sampleUrl).catch(() => {}); toast.success('已复制播放链接样例') }}
                  >
                    复制
                  </KButton>
                </div>
              </div>

              <div className="soft-card divide-y divide-border/75 overflow-hidden">
                <div className="px-5 py-3.5 text-[15px] font-semibold text-foreground">影院服务器联动</div>
                {mediaServers.map(ms => (
                  <div key={ms.id} className="flex flex-wrap items-center justify-between gap-3 px-5 py-3.5">
                    <div className="min-w-0">
                      <div className="flex items-center gap-2.5">
                        <span className="text-[14px] font-medium text-foreground">{ms.name}</span>
                        {ms.status === 'online' ? <StatusText tone="success">已连接</StatusText> : <StatusText tone="muted">待配置</StatusText>}
                      </div>
                      <div className="truncate font-mono text-[12px] text-muted-foreground">{ms.host}</div>
                    </div>
                    <div className="flex items-center gap-2.5">
                      <KButton variant="outline" size="sm" onClick={() => toast.success(`「${ms.name}」连接正常`)}>测试</KButton>
                      <KButton variant="outline" size="sm" onClick={() => toast.success(`已向「${ms.name}」发送定向刷新`)}>刷新</KButton>
                      <div className="flex items-center gap-1.5 pl-1 text-[12px] text-muted-foreground">
                        <span>自动刷新</span>
                        <KSwitch
                          checked={ms.autoRefresh}
                          onCheckedChange={v => setMediaServers(prev => prev.map(x => (x.id === ms.id ? { ...x, autoRefresh: v } : x)))}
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
                  <div className="flex items-center gap-3">
                    <span className="text-[14px] font-medium text-foreground">媒体库前置加速代理（进阶）</span>
                    <StatusText tone={playback.proxyEnabled ? 'primary' : 'muted'}>
                      {playback.proxyEnabled ? `运行中 :${playback.proxyPort}` : '已停止'}
                    </StatusText>
                  </div>
                  <CaretDown className={cn('h-4 w-4 text-muted-foreground transition-transform duration-150', proxyOpen && 'rotate-180')} />
                </button>
                {proxyOpen && (
                  <div className="anim-acc space-y-3 border-t border-border/60 bg-subtle/40 px-5 py-4">
                    <SwitchRow title="启用前置加速代理" desc="修改端口或上游地址前请先停止代理" checked={playback.proxyEnabled} onCheckedChange={v => setPlayback(p => ({ ...p, proxyEnabled: v }))} />
                    <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                      <div className="space-y-1">
                        <label className="text-[12.5px] font-medium text-muted-foreground">监听端口</label>
                        <KInput disabled={playback.proxyEnabled} className="num" value={playback.proxyPort} onChange={e => setPlayback(p => ({ ...p, proxyPort: e.target.value }))} />
                      </div>
                      <div className="space-y-1">
                        <label className="text-[12.5px] font-medium text-muted-foreground">上游影院地址</label>
                        <KInput disabled={playback.proxyEnabled} className="font-mono text-[12px]" value={playback.proxyUpstream} onChange={e => setPlayback(p => ({ ...p, proxyUpstream: e.target.value }))} />
                      </div>
                    </div>
                    <SwitchRow title="首播音视频信息异步预热" checked={playback.prewarm} onCheckedChange={v => setPlayback(p => ({ ...p, prewarm: v }))} />
                    <SwitchRow title="注入外置本地播放器一键拉起" checked={playback.extPlayer} onCheckedChange={v => setPlayback(p => ({ ...p, extPlayer: v }))} />
                    <SwitchRow title="隐藏影院冗余提示样式" checked={playback.hideTips} onCheckedChange={v => setPlayback(p => ({ ...p, hideTips: v }))} />
                    <SwitchRow title="Infuse 原盘 ISO 兼容修复" checked={playback.infuseIso} onCheckedChange={v => setPlayback(p => ({ ...p, infuseIso: v }))} />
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
                      全部 54 项系统能力向 Claude Desktop、Cursor 等外部 AI 客户端开放；通过客户端权限控制访问边界，所有关键变更记入操作账本并支持一键撤销。
                    </p>
                  </div>
                  <KSwitch checked={mcpEnabled} onCheckedChange={setMcpEnabled} />
                </div>
                <div className="mt-4">
                  <KButton variant="outline" size="sm" onClick={() => setShowCaps(v => !v)}>
                    {showCaps ? '收起' : '查看'}已开放能力清单（54 项）
                  </KButton>
                  {showCaps && (
                    <div className="mt-3 grid grid-cols-1 gap-2 sm:grid-cols-2">
                      {[
                        ['任务调度', '12 项 · 启停、创建、局部运行、替换链接'],
                        ['存储与挂载', '8 项 · 测速、浏览、防脱盘检查'],
                        ['文件与重命名', '11 项 · 移动、安全删除、4 模式批量整理'],
                        ['播放与影院', '7 项 · 直链生成、定向刷新、代理控制'],
                        ['扩展与回调', '6 项 · 插件配置、回调映射管理'],
                        ['日志与审计', '10 项 · 批次诊断、待清理复核、一键撤销'],
                      ].map(([k, v]) => (
                        <div key={k} className="rounded-lg border border-border bg-subtle px-3 py-2.5">
                          <div className="text-[12.5px] font-medium text-foreground">{k}</div>
                          <div className="text-[12px] text-muted-foreground">{v}</div>
                        </div>
                      ))}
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
                    onClick={() => { navigator.clipboard?.writeText(mcpSnippet).catch(() => {}); toast.success('已复制 MCP 接入配置') }}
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
                            action: () => {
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
                  <KInput type="number" min={0} max={10} defaultValue={3} className="num" />
                </div>
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">最大并发存储 (1–4)</label>
                  <KInput type="number" min={1} max={4} defaultValue={2} className="num" />
                </div>
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">最大并发任务</label>
                  <KInput type="number" min={1} max={12} defaultValue={4} className="num" />
                </div>
              </div>
              <div className="space-y-1">
                <label className="text-[12.5px] font-medium text-muted-foreground">全局网络代理（供影视识别使用）</label>
                <KInput className="font-mono text-[12.5px]" defaultValue="http://127.0.0.1:7890" />
              </div>
              <div className="space-y-1">
                <label className="text-[12.5px] font-medium text-muted-foreground">附属文件默认扩展名</label>
                <div className="rounded-lg border border-border bg-subtle px-3 py-2 text-[12.5px] text-muted-foreground">
                  字幕：.srt / .ass / .ssa / .vtt · 图片：.jpg / .jpeg / .png / .webp · 信息：.nfo · 其他：.xml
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
                    <KButton variant="outline" size="sm" onClick={() => setMigrateOpen(true)}>迁移旧版配置</KButton>
                    <KButton
                      variant="primary"
                      size="sm"
                      onClick={() => {
                        setBackups(p => [{ id: 'bk_' + Date.now(), time: '刚刚', ver: 'v2.0.0-beta.4', size: '4.3 MB', note: '手动热快照', verified: true }, ...p])
                        toast.success('已创建并校验最新配置快照')
                      }}
                    >
                      <Plus className="h-3.5 w-3.5" /> 立即备份
                    </KButton>
                  </div>
                </div>
              </div>
              <div className="soft-card divide-y divide-border/75 overflow-hidden">
                {backups.map(b => (
                  <div key={b.id} className="flex items-center justify-between gap-4 px-5 py-3.5">
                    <div>
                      <div className="flex items-center gap-2.5">
                        <span className="text-[14px] font-medium text-foreground">{b.note}</span>
                        <StatusText tone="success">校验通过</StatusText>
                      </div>
                      <div className="mt-0.5 text-[12px] text-muted-foreground num">{b.time} · {b.ver} · {b.size}</div>
                    </div>
                    <KButton
                      variant="dangerSoft"
                      size="sm"
                      onClick={() =>
                        setConfirmState({
                          title: '确认安全恢复快照',
                          desc: '将回滚全部配置与任务记录到该快照时刻（当前状态会自动另存备份）。',
                          confirmText: '确认恢复',
                          action: () => toast.success('快照恢复完成'),
                        })
                      }
                    >
                      安全恢复
                    </KButton>
                  </div>
                ))}
              </div>
            </div>
          )}

          {settingsTab === 'system' && (
            <div className="soft-card space-y-4 p-5">
              <div>
                <SwitchRow title="管理端登录密码保护" checked={authEnabled} onCheckedChange={setAuthEnabled} />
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
                  <div className="font-mono text-foreground">v2.0.0-beta.4</div>
                </div>
                <div className="rounded-lg border border-border bg-subtle px-3 py-2 text-[12.5px]">
                  <div className="text-muted-foreground">运行环境</div>
                  <div className="text-foreground">Linux 容器（arm64）</div>
                </div>
              </div>
              <div className="flex items-center justify-between gap-3 rounded-lg border border-border bg-subtle px-3 py-2">
                <code className="truncate font-mono text-[12px] text-foreground/85">/vol1/@appdata/cirro/config</code>
                <KButton
                  variant="outline"
                  size="sm"
                  onClick={() => { navigator.clipboard?.writeText('/vol1/@appdata/cirro/config').catch(() => {}); toast.success('已复制配置路径') }}
                >
                  复制
                </KButton>
              </div>
              <div className="flex justify-end">
                <KButton variant="outline" onClick={() => toast.success('已导出脱敏诊断包（不含任何密钥与密码）')}>
                  <DownloadSimple className="h-4 w-4" /> 导出脱敏诊断包
                </KButton>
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
                onClick={() => {
                  const nm = newMcpName.trim() || '新 AI 客户端'
                  const raw = 'mcp_ck_' + Math.random().toString(16).slice(2, 10) + Math.random().toString(16).slice(2, 10)
                  setMcpClients(p => [
                    { id: 'mc_' + Date.now(), name: nm, mask: `${raw.slice(0, 10)}••••••${raw.slice(-4)}`, perms: [...newMcpPerms], lastUsed: '未使用', calls: 0 },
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
                onClick={() => { navigator.clipboard?.writeText(oneTimeKey?.key || '').catch(() => {}); toast.success('已复制完整密钥') }}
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
        open={migrateOpen}
        onOpenChange={setMigrateOpen}
        title="旧版配置无损迁移预览"
        className="!w-[min(460px,calc(100vw-24px))]"
        footer={
          <>
            <span />
            <div className="flex gap-2">
              <KButton variant="outline" onClick={() => setMigrateOpen(false)}>取消</KButton>
              <KButton variant="primary" onClick={() => { setMigrateOpen(false); toast.success('旧版配置已无损导入') }}>
                开始无损导入
              </KButton>
            </div>
          </>
        }
      >
        <div className="space-y-2.5 p-5 text-[13px]">
          <p className="text-muted-foreground">自动识别到 V1 配置目录，不会修改任何原始文件：</p>
          <div className="divide-y divide-border/70 rounded-xl border border-border bg-subtle">
            <div className="px-3.5 py-2.5">存储连接：将导入 4 个（OpenList / WebDAV / 123）</div>
            <div className="px-3.5 py-2.5">任务配置：将导入 5 条备份任务与 3 条入库任务</div>
            <div className="px-3.5 py-2.5 warning-text">待清理项：2 条旧版待删项将自动标为冻结复核</div>
          </div>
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
