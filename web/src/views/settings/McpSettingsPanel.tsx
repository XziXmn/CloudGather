import React, { useEffect, useRef, useState } from 'react'
import { toast } from 'sonner'
import { IconCopy, IconDownload, IconPlus } from '@/components/icons/AppIcons'
import { useApp } from '@/data/store'
import { api } from '@/lib/api'
import { copyText } from '@/lib/utils'
import {
  KButton,
  KCheckbox,
  KDialog,
  KInput,
  KSwitch,
  KTabs,
} from '@/components/kit/KitPrimitives'
import { SettingsCard, SettingsPageHeader } from './SettingsPrimitives'

const PERM_LABEL: Record<string, string> = {
  read: '仅查询',
  run: '允许运行',
  config: '允许修改',
  clean: '整理清理',
}

export function McpSettingsPanel({
  onConfirm,
}: {
  onConfirm: (cfg: {
    title: string
    desc: string
    confirmText: string
    action: () => void | boolean | Promise<void | boolean>
  }) => void
}) {
  const {
    capabilitiesCount,
    mediaWarp,
    mcpEnabled,
    setMcpEnabled,
    mcpClients,
    setMcpClients,
    setSystemSettings,
    setRoute,
    setLogTab,
  } = useApp()

  const [togglingMcp, setTogglingMcp] = useState(false)
  const [showCaps, setShowCaps] = useState(false)
  const [mcpMode, setMcpMode] = useState('stdio')
  const [mcpAddOpen, setMcpAddOpen] = useState(false)
  const [newMcpName, setNewMcpName] = useState('')
  const [newMcpPerms, setNewMcpPerms] = useState<Set<'read' | 'run' | 'config' | 'clean'>>(new Set(['read', 'run']))
  const [creating, setCreating] = useState(false)
  const [oneTimeKey, setOneTimeKey] = useState<{ name: string; key: string } | null>(null)
  const [mcpCaps, setMcpCaps] = useState<Array<{ id: string; domain: string; summary: string; perm: string }>>([])
  const [capsLoading, setCapsLoading] = useState(false)
  const [capsError, setCapsError] = useState('')
  const mountedRef = useRef(true)
  const capsReqRef = useRef(0)
  const togglingMcpRef = useRef(false)
  const creatingRef = useRef(false)

  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
      capsReqRef.current += 1
    }
  }, [])

  const loadMcpCaps = React.useCallback(() => {
    const seq = ++capsReqRef.current
    setCapsLoading(true)
    setCapsError('')
    api.listMcpCapabilities()
      .then(list => {
        if (!mountedRef.current || capsReqRef.current !== seq) return
        if (Array.isArray(list)) setMcpCaps(list)
        setCapsError('')
      })
      .catch((e: any) => {
        if (!mountedRef.current || capsReqRef.current !== seq) return
        setCapsError(e?.message || '读取能力清单失败')
      })
      .finally(() => {
        if (mountedRef.current && capsReqRef.current === seq) setCapsLoading(false)
      })
  }, [])

  const mcpHttpUrl = (() => {
    const base = (mediaWarp.baseUrl || (typeof window !== 'undefined' ? window.location.origin : 'http://127.0.0.1:8086')).replace(/\/$/, '')
    return `${base}/mcp`
  })()

  const mcpSkillBase = mcpHttpUrl.replace(/\/mcp$/, '')
  const mcpSkillUrl = `${mcpSkillBase}/api/v2/mcp/skill`
  const mcpSkillBundleUrl = `${mcpSkillBase}/api/v2/mcp/skill/bundle.zip`

  const mcpSnippet =
    mcpMode === 'stdio'
      ? JSON.stringify({ mcpServers: { cirro: { command: '/usr/local/bin/cirro', args: ['mcp'] } } }, null, 2)
      : JSON.stringify({ mcpServers: { cirro: { url: mcpHttpUrl, headers: { Authorization: 'Bearer <你的访问密钥>' } } } }, null, 2)

  return (
    <div className="space-y-4">
      <SettingsPageHeader
        title="MCP"
        desc={`向 Claude Desktop、Cursor 等外部 AI 客户端开放 ${capabilitiesCount} 项受控系统能力，关键写操作支持一键撤销。`}
        action={
          <div className="flex items-center gap-2 text-[12.5px] text-muted-foreground">
            <KSwitch
              checked={mcpEnabled}
              disabled={togglingMcp}
              aria-label="启用或关闭 MCP 能力开放"
              onCheckedChange={async v => {
                if (togglingMcpRef.current || togglingMcp) return
                const prev = mcpEnabled
                togglingMcpRef.current = true
                setTogglingMcp(true)
                setMcpEnabled(v)
                try {
                  const updated = await api.saveSettings({ mcpEnabled: v })
                  setSystemSettings(updated)
                } catch (e: any) {
                  setMcpEnabled(prev)
                  toast.error(e.message)
                } finally {
                  togglingMcpRef.current = false
                  if (mountedRef.current) setTogglingMcp(false)
                }
              }}
            />
            <span>{mcpEnabled ? '已启用' : '已停用'}</span>
          </div>
        }
      />

      <SettingsCard
        title="能力清单"
        desc="按权限范围控制外部 AI 客户端可读取、执行或修改的能力。"
        action={
          <KButton
            variant="outline"
            size="sm"
            onClick={() => {
              const next = !showCaps
              setShowCaps(next)
              if (next && mcpCaps.length === 0 && !capsLoading) {
                loadMcpCaps()
              }
            }}
          >
            {showCaps ? '收起' : '查看'}已开放能力（{mcpCaps.length || capabilitiesCount} 项）
          </KButton>
        }
      >
        {showCaps && (
          <div className="grid max-h-64 grid-cols-1 gap-2 overflow-y-auto sm:grid-cols-2">
            {capsLoading ? (
              <div className="col-span-full rounded-lg border border-border bg-subtle px-3 py-4 text-center text-[12.5px] text-muted-foreground">
                正在读取真实能力清单...
              </div>
            ) : capsError ? (
              <div className="col-span-full flex flex-wrap items-center justify-center gap-3 rounded-lg border border-[hsl(var(--destructive)/0.35)] bg-[hsl(var(--destructive-soft))] px-3 py-3 text-[12.5px] destructive-text">
                <span>读取能力清单失败：{capsError}</span>
                <KButton variant="outline" size="sm" onClick={loadMcpCaps}>重新加载</KButton>
              </div>
            ) : mcpCaps.length > 0 ? mcpCaps.map(c => (
              <div key={c.id} className="rounded-lg border border-border bg-subtle px-3 py-2">
                <div className="flex items-center justify-between gap-2 text-[12px]">
                  <code className="font-mono font-medium text-foreground">{c.id}</code>
                  <span className="rounded bg-card px-1.5 py-0.5 text-[10.5px] text-muted-foreground">{PERM_LABEL[c.perm] || c.perm}</span>
                </div>
                <div className="mt-0.5 text-[11.5px] text-muted-foreground">{c.summary}</div>
              </div>
            )) : (
              <div className="col-span-full rounded-lg border border-border bg-subtle px-3 py-4 text-center text-[12.5px] text-muted-foreground">
                暂无已加载的能力清单
              </div>
            )}
          </div>
        )}
      </SettingsCard>

      <SettingsCard
        title="快速接入外部客户端"
        desc="复制下方配置粘贴至客户端设置即可使用"
        action={
          <KTabs
            value={mcpMode}
            onValueChange={setMcpMode}
            items={[
              { value: 'stdio', label: '本地命令' },
              { value: 'http', label: '远程连接' },
            ]}
          />
        }
      >
        <pre className="overflow-x-auto rounded-xl border border-border bg-subtle p-4 font-mono text-[12px] leading-relaxed text-foreground/85">
          {mcpSnippet}
        </pre>
        <div className="flex flex-wrap justify-end gap-2">
          <KButton
            variant="outline"
            size="sm"
            onClick={() => void copyText(mcpSkillUrl, '已复制 Skill 下载地址')}
          >
            <IconCopy className="h-3.5 w-3.5" /> 复制 Skill 地址
          </KButton>
          <KButton
            variant="outline"
            size="sm"
            onClick={() => {
              const a = document.createElement('a')
              a.href = mcpSkillBundleUrl
              a.download = 'cirro-mcp-skill.zip'
              document.body.appendChild(a)
              a.click()
              document.body.removeChild(a)
            }}
          >
            <IconDownload className="h-3.5 w-3.5" /> 下载 Skill 包
          </KButton>
          <KButton
            variant="primary"
            size="sm"
            onClick={() => void copyText(mcpSnippet, '已复制 MCP 接入配置')}
          >
            <IconCopy className="h-3.5 w-3.5" /> 复制接入配置
          </KButton>
        </div>
      </SettingsCard>

      <SettingsCard
        title="客户端访问密钥"
        action={
          <KButton variant="outline" size="sm" onClick={() => setMcpAddOpen(true)}>
            <IconPlus className="h-3.5 w-3.5" /> 新增密钥
          </KButton>
        }
      >
        <div className="divide-y divide-border/70">
          {mcpClients.length === 0 ? (
            <div className="py-8 text-center text-[13px] text-muted-foreground">暂无外部客户端密钥，点击右上角创建后即可接入 Claude Desktop / Cursor。</div>
          ) : mcpClients.map(c => (
            <div key={c.id} className="flex flex-wrap items-center justify-between gap-3 py-3.5">
              <div className="min-w-0">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="text-[14px] font-medium text-foreground">{c.name}</span>
                  <code className="font-mono text-[12px] text-muted-foreground">{c.mask}</code>
                </div>
                <div className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-1 text-[12px] text-muted-foreground num">
                  <span className="primary-text">{c.perms.map(p => PERM_LABEL[p] || p).join(' / ')}</span>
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
                    onConfirm({
                      title: `吊销密钥「${c.name}」`,
                      desc: '吊销后该客户端立即失去全部访问权限。',
                      confirmText: '确认吊销',
                      action: async () => {
                        try { await api.revokeMcpClient(c.id) } catch (e: any) { toast.error(e.message); return false }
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
      </SettingsCard>

      <KDialog
        open={mcpAddOpen}
        onOpenChange={v => {
          if (!v && creating) return
          setMcpAddOpen(v)
          if (!v) {
            setNewMcpName('')
            setNewMcpPerms(new Set(['read', 'run']))
          }
        }}
        title="新增外部 AI 访问密钥"
        className="!w-[min(450px,calc(100vw-24px))]"
        footer={
          <>
            <span />
            <div className="flex gap-2">
              <KButton variant="outline" disabled={creating} onClick={() => { setMcpAddOpen(false); setNewMcpName(''); setNewMcpPerms(new Set(['read', 'run'])) }}>取消</KButton>
              <KButton
                variant="primary"
                disabled={creating || newMcpPerms.size === 0}
                onClick={async () => {
                  if (creatingRef.current || creating) return
                  const nm = newMcpName.trim() || '新 AI 客户端'
                  const perms = [...newMcpPerms]
                  if (perms.length === 0) {
                    toast.error('请至少勾选 1 项权限')
                    return
                  }
                  creatingRef.current = true
                  setCreating(true)
                  try {
                    const res = await api.createMcpClient(nm, perms)
                    setMcpClients(p => [res.client, ...p])
                    if (mountedRef.current) {
                      setNewMcpName('')
                      setMcpAddOpen(false)
                      setOneTimeKey({ name: nm, key: res.rawKey })
                    }
                  } catch (e: any) {
                    toast.error(e.message)
                  } finally {
                    creatingRef.current = false
                    if (mountedRef.current) setCreating(false)
                  }
                }}
              >
                {creating ? '生成中...' : '生成密钥'}
              </KButton>
            </div>
          </>
        }
      >
        <div className="space-y-4 p-5">
          <div className="space-y-1">
            <label htmlFor="mcp-client-name" className="text-[12.5px] font-medium text-muted-foreground">客户端名称</label>
            <KInput id="mcp-client-name" disabled={creating} value={newMcpName} onChange={e => setNewMcpName(e.target.value)} placeholder="例如：ChatGPT 桌面端" />
          </div>
          <div className="space-y-1.5">
            <label className="text-[12.5px] font-medium text-muted-foreground">允许的操作范围</label>
            <div className="grid grid-cols-2 gap-2">
              {(['read', 'run', 'config', 'clean'] as const).map(k => (
                <label key={k} className="flex h-9 cursor-pointer items-center gap-2 rounded-lg border border-border bg-subtle px-3 text-[12.5px]">
                  <KCheckbox
                    disabled={creating}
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
          <div className="break-all rounded-lg border border-border bg-subtle p-3 font-mono text-[12.5px]">{oneTimeKey?.key}</div>
        </div>
      </KDialog>
    </div>
  )
}
