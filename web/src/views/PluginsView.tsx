import React, { useState } from 'react'
import {
  ArrowsLeftRight,
  CaretDown,
  CaretRight,
  Copy,
  Disc,
  DownloadSimple,
  FileCode,
  Funnel,
  Image as ImageIcon,
  PlugsConnected,
  SlidersHorizontal,
  TelevisionSimple,
  TextAa,
  Timer,
} from '@phosphor-icons/react'

function PluginIcon({ id }: { id: string }) {
  switch (id) {
    case 'ext_rewrite': return <ArrowsLeftRight className="h-[18px] w-[18px]" weight="duotone" />
    case 'ext_clean': return <TextAa className="h-[18px] w-[18px]" weight="duotone" />
    case 'ext_fnos': return <TelevisionSimple className="h-[18px] w-[18px]" weight="duotone" />
    case 'ext_iso': return <Disc className="h-[18px] w-[18px]" weight="duotone" />
    case 'ext_skip': return <Funnel className="h-[18px] w-[18px]" weight="duotone" />
    case 'ext_name': return <FileCode className="h-[18px] w-[18px]" weight="duotone" />
    case 'ext_delay': return <Timer className="h-[18px] w-[18px]" weight="duotone" />
    case 'ext_scan': return <SlidersHorizontal className="h-[18px] w-[18px]" weight="duotone" />
    case 'ext_thumb': return <ImageIcon className="h-[18px] w-[18px]" weight="duotone" />
    default: return <PlugsConnected className="h-[18px] w-[18px]" weight="duotone" />
  }
}
import { toast } from 'sonner'
import { useApp } from '@/data/store'
import { api } from '@/lib/api'
import { copyText, cn } from '@/lib/utils'
import {
  ConfirmModal,
  KButton,
  KDialog,
  KInput,
  KSelect,
  KSwitch,
  KTabs,
  StatusText,
  SwitchRow,
} from '@/components/kit/KitPrimitives'


export function PluginsView() {
  const { extensions, setExtensions, webhookToken, setWebhookToken, mediaWarp, addAudit, backendOnline, systemSettings, setSystemSettings, storages } = useApp()
  const [tab, setTab] = useState('ext')
  const [activeExtDraft, setActiveExtDraft] = useState<typeof extensions[0] | null>(null)
  const [openAcc, setOpenAcc] = useState<Record<string, boolean>>({ cd2: true })
  const [cd2On, setCd2On] = useState(Boolean(systemSettings.cd2Enabled ?? false))
  const [cd2Mappings, setCd2Mappings] = useState<Array<{ serverPrefix: string; storageId: string; storagePrefix: string }>>(
    Array.isArray(systemSettings.cd2Mappings) && systemSettings.cd2Mappings.length
      ? systemSettings.cd2Mappings
      : [{ serverPrefix: '/CloudNAS/123pan', storageId: '', storagePrefix: '/影视库' }],
  )
  const [mpOn, setMpOn] = useState(Boolean(systemSettings.mpEnabled ?? false))
  const [mpMappings, setMpMappings] = useState<Array<{ serverPrefix: string; storageId: string; storagePrefix: string }>>(
    Array.isArray(systemSettings.mpMappings) && systemSettings.mpMappings.length
      ? systemSettings.mpMappings
      : [{ serverPrefix: '/media/movie', storageId: '', storagePrefix: '/movie' }],
  )
  const [embyDelOn, setEmbyDelOn] = useState(Boolean(systemSettings.embyDeleteSync ?? false))
  const [embyPrefix, setEmbyPrefix] = useState(String(systemSettings.embyStrmPrefix || '/strm'))
  const [whDebounce, setWhDebounce] = useState(String(systemSettings.webhookDebounceSec ?? 2))
  const [whDelay, setWhDelay] = useState(String(systemSettings.webhookDelaySec ?? 0))
  const [testPayload, setTestPayload] = useState('{"event":"a_task","task":{"name":"movie_task","storage_path":"/movie/Dune (2024)"}}')
  const [testResult, setTestResult] = useState('')
  const [resetConfirm, setResetConfirm] = useState(false)
  const [codeModal, setCodeModal] = useState<string | null>(null)

  React.useEffect(() => {
    setCd2On(Boolean(systemSettings.cd2Enabled ?? false))
    if (Array.isArray(systemSettings.cd2Mappings) && systemSettings.cd2Mappings.length > 0) {
      setCd2Mappings(systemSettings.cd2Mappings)
    }
    setMpOn(Boolean(systemSettings.mpEnabled ?? false))
    if (Array.isArray(systemSettings.mpMappings) && systemSettings.mpMappings.length > 0) {
      setMpMappings(systemSettings.mpMappings)
    }
    setEmbyDelOn(Boolean(systemSettings.embyDeleteSync ?? false))
    if (systemSettings.embyStrmPrefix) setEmbyPrefix(String(systemSettings.embyStrmPrefix))
    setWhDebounce(String(systemSettings.webhookDebounceSec ?? 2))
    setWhDelay(String(systemSettings.webhookDelaySec ?? 0))
  }, [systemSettings])

  const saveWebhookPatch = async (patch: Record<string, any>) => {
    const next = {
      ...systemSettings,
      webhookDebounceSec: Number(whDebounce) || 0,
      webhookDelaySec: Number(whDelay) || 0,
      embyDeleteSync: embyDelOn,
      embyStrmPrefix: embyPrefix.trim() || '/strm',
      cd2Enabled: cd2On,
      cd2Mappings,
      mpEnabled: mpOn,
      mpMappings,
      ...patch,
    }
    if (backendOnline) {
      try {
        setSystemSettings(await api.saveSettings(next))
      } catch (e: any) {
        toast.error(`保存失败：${e.message}`)
        return false
      }
    } else {
      setSystemSettings(next)
    }
    toast.success('Webhook 设置已保存')
    return true
  }

  const webhookUrl = `${mediaWarp.baseUrl.replace(/\/$/, '')}/webhook/${webhookToken}`

  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-end justify-between gap-4 pt-2">
        <div>
          <h1 className="text-[22px] font-semibold tracking-tight text-foreground">插件</h1>
          <p className="mt-0.5 text-[13px] text-muted-foreground">
            {tab === 'ext' ? '配置全局默认规则；在「新建任务」工作流中也可直接添加对应模块单独覆盖' : '外部工具事件回调与目录映射'}
          </p>
        </div>
        <KTabs
          value={tab}
          onValueChange={setTab}
          items={[
            { value: 'ext', label: '内置插件', count: extensions.length },
            { value: 'webhook', label: 'Webhook' },
          ]}
        />
      </div>

      {tab === 'ext' ? (
        <div className="soft-card divide-y divide-border/75 overflow-hidden">
          {extensions.map(ext => (
            <div
              key={ext.id}
              onClick={() => setActiveExtDraft(JSON.parse(JSON.stringify(ext)))}
              className="flex cursor-pointer items-center justify-between gap-4 px-5 py-3.5 transition-colors hover:bg-subtle"
            >
              <div className="flex min-w-0 flex-1 items-center gap-3.5">
                <div className="grid h-8 w-8 shrink-0 place-items-center rounded-lg bg-primary-soft/65 primary-text">
                  <PluginIcon id={ext.id} />
                </div>
                <div className="min-w-0">
                  <div className="truncate text-[14px] font-medium text-foreground">{ext.name}</div>
                  <div className="truncate text-[12.5px] text-muted-foreground">{ext.desc}</div>
                </div>
              </div>
              <div className="flex shrink-0 items-center gap-3" onClick={e => e.stopPropagation()}>
                <KSwitch
                  checked={ext.enabled}
                  onCheckedChange={async v => {
                    const cfg = Object.fromEntries(ext.fields.map(f => [f.k, f.val]))
                    if (backendOnline) {
                      try { await api.savePlugin(ext.id, v, cfg) } catch (e: any) { toast.error(e.message); return }
                    }
                    setExtensions(prev => prev.map(x => (x.id === ext.id ? { ...x, enabled: v } : x)))
                    toast.success(`${v ? '已启用' : '已停用'}「${ext.name}」`)
                  }}
                />
                <button
                  type="button"
                  onClick={() => setActiveExtDraft(JSON.parse(JSON.stringify(ext)))}
                  title="打开插件设置"
                  className="grid h-7 w-7 place-items-center rounded-md text-muted-foreground/70 hover:text-foreground"
                >
                  <CaretRight className="h-4 w-4" />
                </button>
              </div>
            </div>
          ))}
        </div>
      ) : (
        <div className="space-y-4">
          <div className="soft-card p-5">
            <div className="flex flex-wrap items-start justify-between gap-3">
              <div>
                <h3 className="text-[15px] font-semibold text-foreground">Webhook 地址</h3>
                <p className="mt-0.5 text-[12.5px] text-muted-foreground">配合 Quark-Auto-Save (QAS)、CloudSaver、CloudDrive2、MoviePilot 与 Emby 实现转存即触发与删除同步。重置密钥后旧地址立即失效。</p>
              </div>
              <KButton variant="dangerSoft" size="sm" onClick={() => setResetConfirm(true)}>
                重置 Webhook 密钥
              </KButton>
            </div>
            <div className="mt-3 flex items-center justify-between gap-3 rounded-xl border border-border bg-subtle px-3.5 py-2">
              <code className="truncate font-mono text-[12.5px] text-foreground/85">{webhookUrl}</code>
              <KButton variant="outline" size="sm" onClick={() => void copyText(webhookUrl, '已复制 Webhook 地址')}>
                <Copy className="h-3.5 w-3.5" /> 复制
              </KButton>
            </div>
            <div className="mt-3 grid grid-cols-1 gap-3 sm:grid-cols-[1fr_1fr_auto] sm:items-end">
              <div className="space-y-1">
                <label className="text-[12px] font-medium text-muted-foreground">重复通知合并等待（秒）</label>
                <KInput type="number" min={0} className="num" value={whDebounce} onChange={e => setWhDebounce(e.target.value)} />
              </div>
              <div className="space-y-1">
                <label className="text-[12px] font-medium text-muted-foreground">延迟执行（秒）</label>
                <KInput type="number" min={0} className="num" value={whDelay} onChange={e => setWhDelay(e.target.value)} />
              </div>
              <KButton variant="primary" size="sm" onClick={() => void saveWebhookPatch({})}>
                保存 Webhook 设置
              </KButton>
            </div>
          </div>

          <div className="soft-card divide-y divide-border/75 overflow-hidden">
            {[
              {
                key: 'cd2',
                title: 'CloudDrive2 对接',
                status: cd2On ? <StatusText tone="success">已启用</StatusText> : <StatusText tone="muted">未启用</StatusText>,
                body: (
                  <div className="space-y-3">
                    <SwitchRow title="启用事件接收" desc="收到上传或移动通知后自动增量入库" checked={cd2On} onCheckedChange={v => { setCd2On(v); void saveWebhookPatch({ cd2Enabled: v }) }} />
                    <div className="flex items-center justify-between">
                      <span className="text-[12.5px] font-medium text-muted-foreground">路径映射（支持多行）</span>
                      <div className="flex gap-2">
                        <KButton variant="outline" size="sm" onClick={() => setCd2Mappings(p => [...p, { serverPrefix: '', storageId: storages[0]?.id || '', storagePrefix: '/' }])}>
                          添加映射
                        </KButton>
                        <KButton
                          variant="outline"
                          size="sm"
                          onClick={() =>
                            setCodeModal(
`[global_params]
base_url = "${webhookUrl}"
enabled = true

[global_params.default_headers]
content-type = "application/json"
user-agent = "clouddrive2/{version}"

[file_system_watcher]
url = "{base_url}/file_notify?device_name={device_name}&user_name={user_name}"
method = "POST"
enabled = true
body = '''
{
    "event_category": "{event_category}",
    "event_name": "{event_name}",
    "data": [{"action": "{action}", "is_dir": "{is_dir}", "source_file": "{source_file}", "destination_file": "{destination_file}"}]
}
'''`
                            )
                          }
                        >
                          生成配置代码
                        </KButton>
                      </div>
                    </div>
                    <div className="space-y-2">
                      {cd2Mappings.map((m, idx) => (
                        <div key={idx} className="grid grid-cols-1 gap-2 sm:grid-cols-[1fr_136px_1fr_auto]">
                          <KInput className="font-mono text-[12px]" placeholder="CD2 路径前缀" value={m.serverPrefix} onChange={e => setCd2Mappings(p => p.map((x, i) => (i === idx ? { ...x, serverPrefix: e.target.value } : x)))} />
                          <KSelect
                            value={m.storageId || '__any__'}
                            onValueChange={v => setCd2Mappings(p => p.map((x, i) => (i === idx ? { ...x, storageId: v === '__any__' ? '' : v } : x)))}
                            options={[{ value: '__any__', label: '不限存储' }, ...storages.map(s => ({ value: s.id, label: s.name }))]}
                          />
                          <KInput className="font-mono text-[12px]" placeholder="映射目标路径" value={m.storagePrefix} onChange={e => setCd2Mappings(p => p.map((x, i) => (i === idx ? { ...x, storagePrefix: e.target.value } : x)))} />
                          <KButton variant="ghost" size="sm" onClick={() => setCd2Mappings(p => p.filter((_, i) => i !== idx))}>删除</KButton>
                        </div>
                      ))}
                    </div>
                  </div>
                ),
              },
              {
                key: 'mp',
                title: 'MoviePilot 对接',
                status: mpOn ? <StatusText tone="success">已启用</StatusText> : <StatusText tone="muted">未启用</StatusText>,
                body: (
                  <div className="space-y-3">
                    <SwitchRow title="接收整理完成回调" checked={mpOn} onCheckedChange={v => { setMpOn(v); void saveWebhookPatch({ mpEnabled: v }) }} />
                    <div className="flex justify-end">
                      <KButton variant="outline" size="sm" onClick={() => setMpMappings(p => [...p, { serverPrefix: '', storageId: storages[0]?.id || '', storagePrefix: '/' }])}>
                        添加映射
                      </KButton>
                    </div>
                    <div className="space-y-2">
                      {mpMappings.map((m, idx) => (
                        <div key={idx} className="grid grid-cols-1 gap-2 sm:grid-cols-[1fr_136px_1fr_auto]">
                          <KInput className="font-mono text-[12px]" placeholder="MoviePilot 路径前缀" value={m.serverPrefix} onChange={e => setMpMappings(p => p.map((x, i) => (i === idx ? { ...x, serverPrefix: e.target.value } : x)))} />
                          <KSelect
                            value={m.storageId || '__any__'}
                            onValueChange={v => setMpMappings(p => p.map((x, i) => (i === idx ? { ...x, storageId: v === '__any__' ? '' : v } : x)))}
                            options={[{ value: '__any__', label: '不限存储' }, ...storages.map(s => ({ value: s.id, label: s.name }))]}
                          />
                          <KInput className="font-mono text-[12px]" placeholder="映射目标路径" value={m.storagePrefix} onChange={e => setMpMappings(p => p.map((x, i) => (i === idx ? { ...x, storagePrefix: e.target.value } : x)))} />
                          <KButton variant="ghost" size="sm" onClick={() => setMpMappings(p => p.filter((_, i) => i !== idx))}>删除</KButton>
                        </div>
                      ))}
                    </div>
                  </div>
                ),
              },
              {
                key: 'userscript',
                title: '转存工具联动（油猴脚本）',
                status: <span className="text-[12px] text-muted-foreground">Quark-Auto-Save / CloudSaver</span>,
                body: (
                  <div className="space-y-3">
                    <p className="text-[12.5px] text-muted-foreground">安装浏览器油猴脚本后，在网盘网页端（如通过 OpenList 挂载的夸克 / 115 / 天翼网盘）转存完成即可自动触发对应任务（已预填当前 Webhook 地址）。</p>
                    <KButton
                      variant="primary"
                      size="sm"
                      onClick={() => {
                        if (backendOnline) window.open('/api/v2/webhook/userscript.user.js', '_blank')
                        toast.success('已开始下载油猴脚本')
                      }}
                    >
                      <DownloadSimple className="h-3.5 w-3.5" /> 下载油猴脚本
                    </KButton>
                  </div>
                ),
              },
              {
                key: 'embyDel',
                title: 'Emby 删除同步',
                status: embyDelOn ? <StatusText tone="warning">已启用</StatusText> : <StatusText tone="muted">已关闭</StatusText>,
                body: (
                  <div className="space-y-3">
                    <SwitchRow title="启用 Emby 删除同步" desc="在 Emby 中删除影片后，同步删除网盘对应源文件与确认已空的目录" checked={embyDelOn} onCheckedChange={v => { setEmbyDelOn(v); void saveWebhookPatch({ embyDeleteSync: v }) }} />
                    <div className="space-y-1">
                      <label className="text-[12.5px] font-medium text-muted-foreground">Emby 容器内的 STRM 根路径</label>
                      <KInput className="font-mono text-[12.5px]" value={embyPrefix} onChange={e => setEmbyPrefix(e.target.value)} placeholder="/strm" />
                    </div>
                  </div>
                ),
              },
              {
                key: 'playground',
                title: 'Webhook 在线测试（模拟验证）',
                status: <span className="text-[12px] text-muted-foreground">模拟验证匹配（不实际运行）</span>,
                body: (
                  <div className="space-y-3">
                    <div className="flex flex-wrap gap-1.5 text-[11.5px]">
                      <button type="button" onClick={() => setTestPayload('{"event":"a_task","task":{"name":"movie_task","storage_path":"/movie/Dune (2024)"}}')} className="rounded border border-border bg-card px-2 py-1 hover:bg-muted">自定义任务 (a_task)</button>
                      <button type="button" onClick={() => setTestPayload('{"event":"qas_strm","strmtask":"movie_task","savepath":"/quark/movie/Avatar","xlist_path_fix":"/quark:/"}')} className="rounded border border-border bg-card px-2 py-1 hover:bg-muted">Quark-Auto-Save (QAS)</button>
                      <button type="button" onClick={() => setTestPayload('{"data":{"transferinfo":{"target_path":"/media/movie/Oppenheimer"}}}')} className="rounded border border-border bg-card px-2 py-1 hover:bg-muted">MoviePilot 示例</button>
                    </div>
                    <textarea
                      value={testPayload}
                      onChange={e => setTestPayload(e.target.value)}
                      className="min-h-[86px] w-full rounded-lg border border-input bg-card p-2.5 font-mono text-[12px] focus:border-primary focus:outline-none focus-visible:ring-2 focus-visible:ring-ring/25"
                    />
                    <div className="flex justify-end">
                      <KButton
                        variant="primary"
                        size="sm"
                        onClick={async () => {
                          try {
                            const parsed = JSON.parse(testPayload)
                            if (backendOnline) {
                              const res = await api.testWebhook(parsed)
                              setTestResult(JSON.stringify(res, null, 2))
                            } else {
                              setTestResult(JSON.stringify({ accepted: true, dryRun: true, preview: parsed }, null, 2))
                            }
                            toast.success('已完成 Webhook 模拟匹配测试')
                          } catch (e: any) {
                            toast.error(`测试失败：${e.message}`)
                          }
                        }}
                      >
                        运行在线测试
                      </KButton>
                    </div>
                    {testResult && (
                      <pre className="overflow-x-auto rounded-lg border border-border bg-card p-3 font-mono text-[11.5px] text-foreground/85">{testResult}</pre>
                    )}
                  </div>
                ),
              },
            ].map(item => {
              const isOpen = Boolean(openAcc[item.key])
              return (
                <div key={item.key}>
                  <button
                    type="button"
                    onClick={() => setOpenAcc(p => ({ ...p, [item.key]: !p[item.key] }))}
                    className="flex w-full items-center justify-between gap-4 px-5 py-4 text-left transition-colors hover:bg-subtle"
                  >
                    <div className="flex flex-wrap items-center gap-3">
                      <span className="text-[14px] font-medium text-foreground">{item.title}</span>
                      {item.status}
                    </div>
                    <CaretDown className={cn('h-4 w-4 text-muted-foreground transition-transform duration-150', isOpen && 'rotate-180')} />
                  </button>
                  {isOpen && <div className="anim-acc border-t border-border/60 bg-subtle/45 px-5 py-4">{item.body}</div>}
                </div>
              )
            })}
          </div>
        </div>
      )}

      <KDialog
        open={Boolean(activeExtDraft)}
        onOpenChange={v => !v && setActiveExtDraft(null)}
        title={activeExtDraft?.name || ''}
        className="!w-[min(480px,calc(100vw-24px))]"
        footer={
          activeExtDraft ? (
            <>
              <div className="flex items-center gap-2.5 text-[13px]">
                <KSwitch
                  checked={activeExtDraft.enabled}
                  onCheckedChange={v => setActiveExtDraft(d => (d ? { ...d, enabled: v } : null))}
                />
                <span>{activeExtDraft.enabled ? '已启用' : '已停用'}</span>
              </div>
              <KButton
                variant="primary"
                onClick={async () => {
                  const cfg = Object.fromEntries(activeExtDraft.fields.map(f => [f.k, f.val]))
                  if (backendOnline) {
                    try { await api.savePlugin(activeExtDraft.id, activeExtDraft.enabled, cfg) } catch (e: any) { toast.error(e.message); return }
                  }
                  setExtensions(prev => prev.map(x => (x.id === activeExtDraft.id ? activeExtDraft : x)))
                  setActiveExtDraft(null)
                  toast.success('插件配置已保存')
                }}
              >
                保存配置
              </KButton>
            </>
          ) : undefined
        }
      >
        {activeExtDraft && (
          <div className="min-h-0 flex-1 space-y-4 overflow-y-auto p-5">
            <p className="text-[12.5px] text-muted-foreground">{activeExtDraft.desc}</p>
            <div className="space-y-3">
              {activeExtDraft.fields.map((f, idx) =>
                f.type === 'bool' ? (
                  <SwitchRow
                    key={f.k}
                    title={f.label}
                    checked={Boolean(f.val)}
                    onCheckedChange={v =>
                      setActiveExtDraft(d =>
                        d ? { ...d, fields: d.fields.map((fd, i) => (i === idx ? { ...fd, val: v } : fd)) } : null,
                      )
                    }
                  />
                ) : (
                  <div key={f.k} className="space-y-1">
                    <label className="text-[12.5px] font-medium text-muted-foreground">{f.label}</label>
                    <KInput
                      value={String(f.val)}
                      onChange={e =>
                        setActiveExtDraft(d =>
                          d ? { ...d, fields: d.fields.map((fd, i) => (i === idx ? { ...fd, val: e.target.value } : fd)) } : null,
                        )
                      }
                    />
                  </div>
                ),
              )}
            </div>
          </div>
        )}
      </KDialog>

      <ConfirmModal
        open={resetConfirm}
        title="重置 Webhook 密钥"
        desc="重置后旧地址立即失效，CloudDrive2、MoviePilot 与油猴脚本需同步更新。"
        confirmText="确认重置"
        danger
        onCancel={() => setResetConfirm(false)}
        onConfirm={async () => {
          if (backendOnline) {
            try {
              const res = await api.resetWebhook()
              setWebhookToken(res.webhookToken)
            } catch (e: any) { toast.error(e.message); return }
          } else {
            setWebhookToken('wh_' + Math.random().toString(16).slice(2, 18))
            addAudit('重置了 Webhook 密钥', 'Webhook')
          }
          setResetConfirm(false)
          toast.success('已生成新的 Webhook 密钥')
        }}
      />

      <KDialog
        open={Boolean(codeModal)}
        onOpenChange={v => !v && setCodeModal(null)}
        title="CloudDrive2 回调配置代码"
        className="!w-[min(560px,calc(100vw-24px))]"
        footer={
          <>
            <span />
            <KButton
              variant="primary"
              onClick={() => void copyText(codeModal || '', '已复制配置代码')}
            >
              <Copy className="h-3.5 w-3.5" /> 复制代码
            </KButton>
          </>
        }
      >
        <div className="min-h-0 flex-1 overflow-y-auto p-5">
          <pre className="overflow-x-auto rounded-xl border border-border bg-subtle p-4 font-mono text-[12px] leading-relaxed text-foreground/85">
            {codeModal}
          </pre>
        </div>
      </KDialog>
    </div>
  )
}
