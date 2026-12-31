import React, { useEffect, useRef, useState } from 'react'
import { toast } from 'sonner'
import { IconChevronDown, IconCopy, IconDownload } from '@/components/icons/AppIcons'
import { useApp } from '@/data/store'
import { api } from '@/lib/api'
import { cn, copyText } from '@/lib/utils'
import {
  ConfirmModal,
  KButton,
  KDialog,
  KInput,
  KPathInput,
  KTextarea,
  StatusText,
  SwitchRow,
} from '@/components/kit/KitPrimitives'
import { PathMappingsEditor } from './PathMappingsEditor'
import { SettingsCard, SettingsField, SettingsPageHeader } from './SettingsPrimitives'

interface WebhookMappingItem {
  serverPrefix: string
  storageId: string
  storagePrefix: string
}

export interface WebhookDraft {
  cd2On: boolean
  cd2Mappings: WebhookMappingItem[]
  mpOn: boolean
  mpMappings: WebhookMappingItem[]
  embyDelOn: boolean
  embyPrefix: string
  whDebounce: string
  whDelay: string
}

interface WebhookSettingsPanelProps {
  draft: WebhookDraft
  onChange: (patch: Partial<WebhookDraft>, opts?: { commit?: boolean }) => void
  onBlurSave: () => void
}

function escapeTomlString(s: string): string {
  return s.replace(/\\/g, '\\\\').replace(/"/g, '\\"')
}

export function WebhookSettingsPanel({ draft, onChange, onBlurSave }: WebhookSettingsPanelProps) {
  const {
    webhookToken,
    setWebhookToken,
    mediaWarp,
    storages,
  } = useApp()

  const { cd2On, cd2Mappings, mpOn, mpMappings, embyDelOn, embyPrefix, whDebounce, whDelay } = draft

  const [openAcc, setOpenAcc] = useState<Record<string, boolean>>({ cd2: true })
  const [embyDelConfirmOpen, setEmbyDelConfirmOpen] = useState(false)
  const [testingWh, setTestingWh] = useState(false)
  const [userscriptOp, setUserscriptOp] = useState<'' | 'download' | 'preview'>('')
  const [testPayload, setTestPayload] = useState('{"event":"a_task","task":{"name":"movie_task","storage_path":"/movie/Dune (2024)"}}')
  const [testResult, setTestResult] = useState('')
  const [resetConfirm, setResetConfirm] = useState(false)
  const [codeModal, setCodeModal] = useState<{ title: string; code: string } | null>(null)
  const mountedRef = useRef(true)
  const userscriptBusyRef = useRef(false)
  const testingWhRef = useRef(false)

  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
    }
  }, [])

  const resolvedBase = (mediaWarp.baseUrl || (typeof window !== 'undefined' ? window.location.origin : 'http://127.0.0.1:8086')).replace(/\/$/, '')
  const webhookUrl = `${resolvedBase}/webhook/${webhookToken}`

  return (
    <div className="space-y-4">
      <SettingsPageHeader
        title="Webhook"
        desc="配合 CloudDrive2、MoviePilot、QAS 与 Emby 实现外部回调自动入库。"
        action={
          <KButton variant="dangerSoft" size="sm" onClick={() => setResetConfirm(true)}>
            重置密钥
          </KButton>
        }
      />

      <SettingsCard title="回调地址与节流">
        <div className="flex items-center justify-between gap-3 rounded-xl border border-border bg-subtle px-3.5 py-2">
          <code className="truncate font-mono text-[12px] text-foreground/85">{webhookUrl}</code>
          <KButton variant="outline" size="sm" disabled={!webhookToken} onClick={() => void copyText(webhookUrl, '已复制 Webhook 地址')}>
            <IconCopy className="h-3.5 w-3.5" /> 复制
          </KButton>
        </div>
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <SettingsField label="合并等待（秒）" htmlFor="wh-debounce-sec">
            <KInput
              id="wh-debounce-sec"
              type="number"
              min={0}
              max={3600}
              className="num"
              value={whDebounce}
              onChange={e => onChange({ whDebounce: e.target.value })}
              onBlur={onBlurSave}
            />
          </SettingsField>
          <SettingsField label="延迟执行（秒）" htmlFor="wh-delay-sec">
            <KInput
              id="wh-delay-sec"
              type="number"
              min={0}
              max={3600}
              className="num"
              value={whDelay}
              onChange={e => onChange({ whDelay: e.target.value })}
              onBlur={onBlurSave}
            />
          </SettingsField>
        </div>
      </SettingsCard>

      <div className="soft-card divide-y divide-border/75 overflow-hidden">
        {[
          {
            key: 'cd2',
            title: 'CloudDrive2 对接',
            status: cd2On ? <StatusText tone="success">已启用</StatusText> : <StatusText tone="muted">未启用</StatusText>,
            body: (
              <div className="space-y-3">
                <SwitchRow
                  title="启用事件接收"
                  desc="收到上传或移动通知后自动增量入库"
                  checked={cd2On}
                  onCheckedChange={v => onChange({ cd2On: v }, { commit: true })}
                />
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <span className="text-[12.5px] font-medium text-muted-foreground">路径映射</span>
                  <div className="flex gap-2">
                    <KButton
                      variant="outline"
                      size="sm"
                      onClick={() => onChange({ cd2Mappings: [...cd2Mappings, { serverPrefix: '', storageId: '', storagePrefix: '/' }] })}
                    >
                      添加映射
                    </KButton>
                    <KButton
                      variant="outline"
                      size="sm"
                      disabled={!webhookToken}
                      onClick={() =>
                        setCodeModal({
                          title: 'CloudDrive2 回调配置代码',
                          code: `[global_params]
base_url = "${escapeTomlString(webhookUrl)}"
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
'''`,
                        })
                      }
                    >
                      生成配置代码
                    </KButton>
                  </div>
                </div>
                <PathMappingsEditor
                  mappings={cd2Mappings}
                  storages={storages}
                  serverPlaceholder="CD2 路径前缀，如 /CloudNAS/123"
                  storagePlaceholder="映射目标路径，如 /影视库"
                  onChange={next => onChange({ cd2Mappings: next })}
                  onBlur={() => onBlurSave()}
                  onCommit={next => onChange({ cd2Mappings: next }, { commit: true })}
                />
              </div>
            ),
          },
          {
            key: 'mp',
            title: 'MoviePilot 对接',
            status: mpOn ? <StatusText tone="success">已启用</StatusText> : <StatusText tone="muted">未启用</StatusText>,
            body: (
              <div className="space-y-3">
                <SwitchRow
                  title="接收整理完成回调"
                  checked={mpOn}
                  onCheckedChange={v => onChange({ mpOn: v }, { commit: true })}
                />
                <div className="flex items-center justify-between gap-2">
                  <span className="text-[12.5px] font-medium text-muted-foreground">路径映射</span>
                  <KButton
                    variant="outline"
                    size="sm"
                    onClick={() => onChange({ mpMappings: [...mpMappings, { serverPrefix: '', storageId: '', storagePrefix: '/' }] })}
                  >
                    添加映射
                  </KButton>
                </div>
                <PathMappingsEditor
                  mappings={mpMappings}
                  storages={storages}
                  serverPlaceholder="MP 路径前缀，如 /media/movie"
                  storagePlaceholder="映射目标路径，如 /movie"
                  onChange={next => onChange({ mpMappings: next })}
                  onBlur={() => onBlurSave()}
                  onCommit={next => onChange({ mpMappings: next }, { commit: true })}
                />
              </div>
            ),
          },
          {
            key: 'userscript',
            title: '转存工具联动（油猴脚本）',
            status: <span className="text-[12px] text-muted-foreground">QAS / CloudSaver</span>,
            body: (
              <div className="space-y-3">
                <p className="text-[12.5px] text-muted-foreground">安装后在网盘网页端转存完成即可自动触发对应任务</p>
                <div className="flex flex-wrap gap-2">
                  <KButton
                    variant="primary"
                    size="sm"
                    disabled={Boolean(userscriptOp)}
                    onClick={async () => {
                      if (userscriptBusyRef.current || userscriptOp) return
                      userscriptBusyRef.current = true
                      setUserscriptOp('download')
                      try {
                        const blob = await api.fetchBlob('/api/v2/webhook/userscript.user.js', { credentials: 'include' })
                        if (!mountedRef.current) return
                        const url = URL.createObjectURL(blob)
                        const a = document.createElement('a')
                        a.href = url
                        a.download = 'cirro-autosave-helper.user.js'
                        document.body.appendChild(a)
                        a.click()
                        a.remove()
                        window.setTimeout(() => URL.revokeObjectURL(url), 1000)
                        toast.success('已下载油猴脚本')
                      } catch (e: any) {
                        if (mountedRef.current) toast.error(`下载失败：${e.message}`)
                      } finally {
                        userscriptBusyRef.current = false
                        if (mountedRef.current) setUserscriptOp('')
                      }
                    }}
                  >
                    <IconDownload className="h-3.5 w-3.5" /> {userscriptOp === 'download' ? '下载中...' : '下载油猴脚本'}
                  </KButton>
                  <KButton
                    variant="outline"
                    size="sm"
                    disabled={Boolean(userscriptOp)}
                    onClick={async () => {
                      if (userscriptBusyRef.current || userscriptOp) return
                      userscriptBusyRef.current = true
                      setUserscriptOp('preview')
                      try {
                        const text = await api.fetchText('/api/v2/webhook/userscript.user.js', { credentials: 'include' })
                        if (!mountedRef.current) return
                        setCodeModal({ title: '油猴脚本预览', code: text })
                      } catch (e: any) {
                        if (mountedRef.current) toast.error(e.message)
                      } finally {
                        userscriptBusyRef.current = false
                        if (mountedRef.current) setUserscriptOp('')
                      }
                    }}
                  >
                    {userscriptOp === 'preview' ? '加载中...' : '预览脚本'}
                  </KButton>
                </div>
              </div>
            ),
          },
          {
            key: 'embyDel',
            title: 'Emby 删除同步',
            status: embyDelOn ? <StatusText tone="warning">已启用</StatusText> : <StatusText tone="muted">已关闭</StatusText>,
            body: (
              <div className="space-y-3">
                <SwitchRow
                  title="启用 Emby 删除同步（高风险）"
                  desc="在 Emby 删除影片后同步删除网盘对应源文件"
                  danger
                  checked={embyDelOn}
                  onCheckedChange={v => {
                    if (v) setEmbyDelConfirmOpen(true)
                    else onChange({ embyDelOn: false }, { commit: true })
                  }}
                />
                <div className="space-y-1.5">
                  <label htmlFor="wh-emby-prefix" className="text-[12.5px] font-medium text-muted-foreground">Emby 容器内的 STRM 根路径</label>
                  <KPathInput
                    id="wh-emby-prefix"
                    className="font-mono text-[12.5px]"
                    value={embyPrefix}
                    onChange={v => onChange({ embyPrefix: v })}
                    onBlur={() => onBlurSave()}
                    onCommit={v => onChange({ embyPrefix: v }, { commit: true })}
                    scene="strm_root"
                    placeholder="/strm"
                  />
                </div>
              </div>
            ),
          },
          {
            key: 'playground',
            title: '在线测试',
            status: <span className="text-[12px] text-muted-foreground">仅预览匹配结果</span>,
            body: (
              <div className="space-y-3">
                <div className="flex flex-wrap gap-1.5">
                  <KButton variant="outline" size="sm" onClick={() => setTestPayload('{"event":"a_task","task":{"name":"movie_task","storage_path":"/movie/Dune (2024)"}}')}>自定义任务</KButton>
                  <KButton variant="outline" size="sm" onClick={() => setTestPayload('{"event":"qas_strm","strmtask":"movie_task","savepath":"/quark/movie/Avatar","xlist_path_fix":"/quark:/"}')}>QAS</KButton>
                  <KButton variant="outline" size="sm" onClick={() => setTestPayload('{"event_category":"file","data":[{"action":"create","is_dir":"false","destination_file":"/CloudNAS/123pan/movie/Dune.mkv"}]}')}>CloudDrive2</KButton>
                  <KButton variant="outline" size="sm" onClick={() => setTestPayload('{"data":{"transferinfo":{"target_path":"/media/movie/Oppenheimer"}}}')}>MoviePilot</KButton>
                  <KButton variant="outline" size="sm" onClick={() => setTestPayload('{"Event":"library.deleted","Item":{"Type":"Movie","Path":"/strm/movie/Dune.strm"}}')}>Emby 删除</KButton>
                </div>
                <KTextarea
                  aria-label="Webhook 测试请求 JSON"
                  value={testPayload}
                  onChange={e => setTestPayload(e.target.value)}
                  className="min-h-[86px] font-mono text-[12px]"
                />
                <div className="flex justify-end">
                  <KButton
                    variant="primary"
                    size="sm"
                    disabled={testingWh}
                    onClick={async () => {
                      if (testingWhRef.current || testingWh) return
                      let parsed: any
                      try { parsed = JSON.parse(testPayload) }
                      catch (e: any) { toast.error(`JSON 格式有误：${e.message}`); return }
                      testingWhRef.current = true
                      setTestingWh(true)
                      try {
                        const res = await api.testWebhook(parsed)
                        if (!mountedRef.current) return
                        setTestResult(JSON.stringify(res, null, 2))
                        if (res?.accepted) toast.success('匹配成功')
                        else toast.warning(res?.reason || res?.error || '未匹配到启用任务')
                      } catch (e: any) {
                        if (mountedRef.current) toast.error(`测试失败：${e.message}`)
                      } finally {
                        testingWhRef.current = false
                        if (mountedRef.current) setTestingWh(false)
                      }
                    }}
                  >
                    {testingWh ? '测试中...' : '运行在线测试'}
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
                aria-expanded={isOpen}
                onClick={() => setOpenAcc(p => ({ ...p, [item.key]: !p[item.key] }))}
                className="flex w-full items-center justify-between gap-4 px-5 py-4 text-left transition-colors hover:bg-subtle"
              >
                <div className="flex flex-wrap items-center gap-3">
                  <span className="text-[14px] font-medium text-foreground">{item.title}</span>
                  {item.status}
                </div>
                <IconChevronDown className={cn('h-4 w-4 text-muted-foreground transition-transform duration-150', isOpen && 'rotate-180')} />
              </button>
              {isOpen && <div className="anim-acc border-t border-border/60 bg-subtle/45 px-5 py-4">{item.body}</div>}
            </div>
          )
        })}
      </div>

      <ConfirmModal
        open={embyDelConfirmOpen}
        title="开启高风险「Emby 删除同步」？"
        desc="开启后，在 Emby 删除 STRM 影片将同步物理删除网盘上的对应源文件。请确保「Emby STRM 根路径」配置准确。"
        confirmText="确认开启"
        danger
        onCancel={() => setEmbyDelConfirmOpen(false)}
        onConfirm={() => {
          onChange({ embyDelOn: true }, { commit: true })
          setEmbyDelConfirmOpen(false)
        }}
      />

      <ConfirmModal
        open={resetConfirm}
        title="重置 Webhook 密钥"
        desc="重置后旧地址立即失效，CloudDrive2、MoviePilot 与油猴脚本需同步更新。"
        confirmText="确认重置"
        danger
        onCancel={() => setResetConfirm(false)}
        onConfirm={async () => {
          try {
            const res = await api.resetWebhook()
            if (!mountedRef.current) return
            setWebhookToken(res.webhookToken)
          } catch (e: any) {
            if (mountedRef.current) toast.error(e.message)
            return
          }
          setResetConfirm(false)
          toast.success('已生成新的 Webhook 密钥')
        }}
      />

      <KDialog
        open={Boolean(codeModal)}
        onOpenChange={v => !v && setCodeModal(null)}
        title={codeModal?.title || '配置代码'}
        className="!w-[min(560px,calc(100vw-24px))]"
        footer={
          <>
            <span />
            <KButton
              variant="primary"
              onClick={() => void copyText(codeModal?.code || '', '已复制代码')}
            >
              <IconCopy className="h-3.5 w-3.5" /> 复制代码
            </KButton>
          </>
        }
      >
        <div className="min-h-0 flex-1 overflow-y-auto p-5">
          <pre className="overflow-x-auto rounded-xl border border-border bg-subtle p-4 font-mono text-[12px] leading-relaxed text-foreground/85">
            {codeModal?.code}
          </pre>
        </div>
      </KDialog>
    </div>
  )
}
