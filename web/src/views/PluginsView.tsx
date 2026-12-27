import React, { useState } from 'react'
import { CaretDown, CaretRight, Copy, DownloadSimple, PlugsConnected } from '@phosphor-icons/react'
import { toast } from 'sonner'
import { useApp } from '@/data/store'
import { api } from '@/lib/api'
import { copyText, cn } from '@/lib/utils'
import {
  ConfirmModal,
  KButton,
  KDialog,
  KInput,
  KSwitch,
  KTabs,
  StatusText,
  SwitchRow,
} from '@/components/kit/KitPrimitives'


export function PluginsView() {
  const { extensions, setExtensions, webhookToken, setWebhookToken, mediaWarp, addAudit, backendOnline, systemSettings, setSystemSettings } = useApp()
  const [tab, setTab] = useState('ext')
  const [activeExtId, setActiveExtId] = useState<string | null>(null)
  const [openAcc, setOpenAcc] = useState<Record<string, boolean>>({ cd2: true })
  const [cd2On, setCd2On] = useState(Boolean(systemSettings.cd2Enabled ?? true))
  const [cd2Local, setCd2Local] = useState('/CloudNAS/123pan')
  const [cd2Remote, setCd2Remote] = useState('/影视库')
  const [mpOn, setMpOn] = useState(Boolean(systemSettings.mpEnabled ?? true))
  const [mpLocal, setMpLocal] = useState('/media/movie')
  const [mpRemote, setMpRemote] = useState('/movie')
  const [embyDelOn, setEmbyDelOn] = useState(Boolean(systemSettings.embyDeleteSync ?? false))
  const [embyPrefix, setEmbyPrefix] = useState(String(systemSettings.embyStrmPrefix || '/strm'))
  const [whDebounce, setWhDebounce] = useState(String(systemSettings.webhookDebounceSec ?? 2))
  const [whDelay, setWhDelay] = useState(String(systemSettings.webhookDelaySec ?? 0))
  const [testPayload, setTestPayload] = useState('{"event":"a_task","task":{"name":"movie_task","storage_path":"/movie/Dune (2024)"}}')
  const [testResult, setTestResult] = useState('')
  const [resetConfirm, setResetConfirm] = useState(false)
  const [codeModal, setCodeModal] = useState<string | null>(null)

  const activeExt = extensions.find(e => e.id === activeExtId) || null
  const webhookUrl = `${mediaWarp.baseUrl.replace(/\/$/, '')}/webhook/${webhookToken}`

  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-end justify-between gap-4 pt-2">
        <div>
          <h1 className="text-[22px] font-semibold tracking-tight text-foreground">插件</h1>
          <p className="mt-0.5 text-[13px] text-muted-foreground">
            {tab === 'ext' ? '按需启用的小工具，扩展同步与播放体验（可被单任务覆盖）' : '外部工具事件回调与目录映射'}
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
              onClick={() => setActiveExtId(ext.id)}
              className="flex cursor-pointer items-center justify-between gap-4 px-5 py-3.5 transition-colors hover:bg-subtle"
            >
              <div className="flex min-w-0 flex-1 items-center gap-3.5">
                <div className="grid h-8 w-8 shrink-0 place-items-center primary-text">
                  <PlugsConnected className="h-[19px] w-[19px]" weight="duotone" />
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
                  onClick={() => setActiveExtId(ext.id)}
                  title="打开扩展设置"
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
                <p className="mt-0.5 text-[12.5px] text-muted-foreground">配合 QAS、CloudSaver、CloudDrive2、MoviePilot 与 Emby 实现转存即触发与删除同步。重置 Token 后旧地址立即失效。</p>
              </div>
              <KButton variant="dangerSoft" size="sm" onClick={() => setResetConfirm(true)}>
                重置 Token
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
                <label className="text-[12px] font-medium text-muted-foreground">同路径防抖时间（秒）</label>
                <KInput type="number" min={0} className="num" value={whDebounce} onChange={e => setWhDebounce(e.target.value)} />
              </div>
              <div className="space-y-1">
                <label className="text-[12px] font-medium text-muted-foreground">延迟执行（秒）</label>
                <KInput type="number" min={0} className="num" value={whDelay} onChange={e => setWhDelay(e.target.value)} />
              </div>
              <KButton
                variant="primary"
                size="sm"
                onClick={async () => {
                  const next = {
                    ...systemSettings,
                    webhookDebounceSec: Number(whDebounce) || 0,
                    webhookDelaySec: Number(whDelay) || 0,
                    embyDeleteSync: embyDelOn,
                    embyStrmPrefix: embyPrefix.trim() || '/strm',
                    cd2Enabled: cd2On,
                    cd2Mappings: [{ serverPrefix: cd2Local, storagePrefix: cd2Remote }],
                    mpEnabled: mpOn,
                    mpMappings: [{ serverPrefix: mpLocal, storagePrefix: mpRemote }],
                  }
                  if (backendOnline) {
                    try { setSystemSettings(await api.saveSettings(next)) } catch (e: any) { toast.error(e.message); return }
                  } else {
                    setSystemSettings(next)
                  }
                  toast.success('Webhook 设置已保存')
                }}
              >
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
                    <SwitchRow title="启用事件接收" desc="收到上传或移动通知后自动增量入库" checked={cd2On} onCheckedChange={setCd2On} />
                    <div className="flex items-center justify-between">
                      <span className="text-[12.5px] font-medium text-muted-foreground">路径映射</span>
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
                    <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                      <KInput className="font-mono text-[12px]" value={cd2Local} onChange={e => setCd2Local(e.target.value)} />
                      <KInput className="font-mono text-[12px]" value={cd2Remote} onChange={e => setCd2Remote(e.target.value)} />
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
                    <SwitchRow title="接收整理完成回调" checked={mpOn} onCheckedChange={setMpOn} />
                    <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                      <KInput className="font-mono text-[12px]" value={mpLocal} onChange={e => setMpLocal(e.target.value)} />
                      <KInput className="font-mono text-[12px]" value={mpRemote} onChange={e => setMpRemote(e.target.value)} />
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
                    <p className="text-[12.5px] text-muted-foreground">安装油猴脚本后，夸克 / 115 / 天翼网页端转存完成即可自动触发任务（已预填当前 Webhook 地址）。</p>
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
                    <SwitchRow title="启用 Emby 删除同步" desc="在 Emby 中删除影片后，同步删除网盘对应源文件与空目录" checked={embyDelOn} onCheckedChange={setEmbyDelOn} />
                    <div className="space-y-1">
                      <label className="text-[12.5px] font-medium text-muted-foreground">Emby 中的 STRM 路径（strm_in_emby）</label>
                      <KInput className="font-mono text-[12.5px]" value={embyPrefix} onChange={e => setEmbyPrefix(e.target.value)} placeholder="/strm" />
                    </div>
                  </div>
                ),
              },
              {
                key: 'playground',
                title: 'Webhook 在线测试（Playground）',
                status: <span className="text-[12px] text-muted-foreground">干跑验证任务匹配</span>,
                body: (
                  <div className="space-y-3">
                    <div className="flex flex-wrap gap-1.5 text-[11.5px]">
                      <button type="button" onClick={() => setTestPayload('{"event":"a_task","task":{"name":"movie_task","storage_path":"/movie/Dune (2024)"}}')} className="rounded border border-border bg-card px-2 py-1 hover:bg-muted">a_task 示例</button>
                      <button type="button" onClick={() => setTestPayload('{"event":"qas_strm","strmtask":"movie_task","savepath":"/quark/movie/Avatar","xlist_path_fix":"/quark:/"}')} className="rounded border border-border bg-card px-2 py-1 hover:bg-muted">QAS 示例</button>
                      <button type="button" onClick={() => setTestPayload('{"data":{"transferinfo":{"target_path":"/media/movie/Oppenheimer"}}}')} className="rounded border border-border bg-card px-2 py-1 hover:bg-muted">MoviePilot 示例</button>
                    </div>
                    <textarea
                      value={testPayload}
                      onChange={e => setTestPayload(e.target.value)}
                      className="min-h-[86px] w-full rounded-lg border border-input bg-card p-2.5 font-mono text-[12px] focus:border-primary focus:outline-none"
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
                            toast.success('已完成 Webhook 干跑测试')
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
        open={Boolean(activeExt)}
        onOpenChange={v => !v && setActiveExtId(null)}
        title={activeExt?.name || ''}
        className="!w-[min(480px,calc(100vw-24px))]"
        footer={
          activeExt ? (
            <>
              <div className="flex items-center gap-2.5 text-[13px]">
                <KSwitch
                  checked={activeExt.enabled}
                  onCheckedChange={v =>
                    setExtensions(prev => prev.map(x => (x.id === activeExt.id ? { ...x, enabled: v } : x)))
                  }
                />
                <span>{activeExt.enabled ? '已启用' : '已停用'}</span>
              </div>
              <KButton
                variant="primary"
                onClick={async () => {
                  const cfg = Object.fromEntries(activeExt.fields.map(f => [f.k, f.val]))
                  if (backendOnline) {
                    try { await api.savePlugin(activeExt.id, activeExt.enabled, cfg) } catch (e: any) { toast.error(e.message); return }
                  }
                  setActiveExtId(null)
                  toast.success('扩展配置已保存')
                }}
              >
                保存配置
              </KButton>
            </>
          ) : undefined
        }
      >
        {activeExt && (
          <div className="space-y-4 p-5">
            <p className="text-[12.5px] text-muted-foreground">{activeExt.desc}</p>
            <div className="space-y-3">
              {activeExt.fields.map((f, idx) =>
                f.type === 'bool' ? (
                  <SwitchRow
                    key={f.k}
                    title={f.label}
                    checked={Boolean(f.val)}
                    onCheckedChange={v =>
                      setExtensions(prev =>
                        prev.map(x =>
                          x.id === activeExt.id
                            ? { ...x, fields: x.fields.map((fd, i) => (i === idx ? { ...fd, val: v } : fd)) }
                            : x,
                        ),
                      )
                    }
                  />
                ) : (
                  <div key={f.k} className="space-y-1">
                    <label className="text-[12.5px] font-medium text-muted-foreground">{f.label}</label>
                    <KInput
                      value={String(f.val)}
                      onChange={e =>
                        setExtensions(prev =>
                          prev.map(x =>
                            x.id === activeExt.id
                              ? { ...x, fields: x.fields.map((fd, i) => (i === idx ? { ...fd, val: e.target.value } : fd)) }
                              : x,
                          ),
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
        title="重置回调安全密钥"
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
            addAudit('重置了回调安全密钥', '外部回调')
          }
          setResetConfirm(false)
          toast.success('已生成新的回调安全密钥')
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
        <div className="p-5">
          <pre className="overflow-x-auto rounded-xl border border-border bg-subtle p-4 font-mono text-[12px] leading-relaxed text-foreground/85">
            {codeModal}
          </pre>
        </div>
      </KDialog>
    </div>
  )
}
