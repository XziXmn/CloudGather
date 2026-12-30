import React, { useState } from 'react'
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
  KSelect,
  StatusText,
  SwitchRow,
} from '@/components/kit/KitPrimitives'

function escapeTomlString(s: string): string {
  return s.replace(/\\/g, '\\\\').replace(/"/g, '\\"')
}

export function WebhookSettingsPanel() {
  const {
    webhookToken,
    setWebhookToken,
    mediaWarp,
    addAudit,
    backendOnline,
    systemSettings,
    setSystemSettings,
    storages,
  } = useApp()

  const [openAcc, setOpenAcc] = useState<Record<string, boolean>>({ cd2: true })
  const [cd2On, setCd2On] = useState(Boolean(systemSettings.cd2Enabled ?? false))
  const [cd2Mappings, setCd2Mappings] = useState<Array<{ serverPrefix: string; storageId: string; storagePrefix: string }>>(
    Array.isArray(systemSettings.cd2Mappings) ? systemSettings.cd2Mappings : [],
  )
  const [mpOn, setMpOn] = useState(Boolean(systemSettings.mpEnabled ?? false))
  const [mpMappings, setMpMappings] = useState<Array<{ serverPrefix: string; storageId: string; storagePrefix: string }>>(
    Array.isArray(systemSettings.mpMappings) ? systemSettings.mpMappings : [],
  )
  const [embyDelOn, setEmbyDelOn] = useState(Boolean(systemSettings.embyDeleteSync ?? false))
  const [embyDelConfirmOpen, setEmbyDelConfirmOpen] = useState(false)
  const [embyPrefix, setEmbyPrefix] = useState(String(systemSettings.embyStrmPrefix || '/strm'))
  const [whDebounce, setWhDebounce] = useState(String(systemSettings.webhookDebounceSec ?? 2))
  const [whDelay, setWhDelay] = useState(String(systemSettings.webhookDelaySec ?? 0))
  const [savingWh, setSavingWh] = useState(false)
  const [testingWh, setTestingWh] = useState(false)
  const [userscriptBusy, setUserscriptBusy] = useState(false)
  const [testPayload, setTestPayload] = useState('{"event":"a_task","task":{"name":"movie_task","storage_path":"/movie/Dune (2024)"}}')
  const [testResult, setTestResult] = useState('')
  const [resetConfirm, setResetConfirm] = useState(false)
  const [codeModal, setCodeModal] = useState<{ title: string; code: string } | null>(null)

  const lastSyncedWhRef = React.useRef<Record<string, any> | null>(null)
  const forceSyncWhKeysRef = React.useRef<Set<string>>(new Set())
  const whDraftsRef = React.useRef({ whDebounce, whDelay, cd2Mappings, mpMappings, embyPrefix })
  whDraftsRef.current = { whDebounce, whDelay, cd2Mappings, mpMappings, embyPrefix }

  React.useEffect(() => {
    const prev = lastSyncedWhRef.current
    const forced = forceSyncWhKeysRef.current
    forceSyncWhKeysRef.current = new Set()
    const debounceClean = forced.has('webhookDebounceSec') || !prev || (
      whDraftsRef.current.whDebounce === String(prev.webhookDebounceSec ?? 2)
    )
    const delayClean = forced.has('webhookDelaySec') || !prev || (
      whDraftsRef.current.whDelay === String(prev.webhookDelaySec ?? 0)
    )
    const cd2Clean = forced.has('cd2Mappings') || !prev || (
      JSON.stringify(whDraftsRef.current.cd2Mappings) === JSON.stringify(Array.isArray(prev.cd2Mappings) ? prev.cd2Mappings : [])
    )
    const mpClean = forced.has('mpMappings') || !prev || (
      JSON.stringify(whDraftsRef.current.mpMappings) === JSON.stringify(Array.isArray(prev.mpMappings) ? prev.mpMappings : [])
    )
    const embyPrefixClean = forced.has('embyStrmPrefix') || !prev || (
      whDraftsRef.current.embyPrefix === String(prev.embyStrmPrefix || '/strm')
    )
    setCd2On(Boolean(systemSettings.cd2Enabled ?? false))
    setMpOn(Boolean(systemSettings.mpEnabled ?? false))
    setEmbyDelOn(Boolean(systemSettings.embyDeleteSync ?? false))
    if (cd2Clean && systemSettings.cd2Mappings !== undefined) setCd2Mappings(Array.isArray(systemSettings.cd2Mappings) ? systemSettings.cd2Mappings : [])
    if (mpClean && systemSettings.mpMappings !== undefined) setMpMappings(Array.isArray(systemSettings.mpMappings) ? systemSettings.mpMappings : [])
    if (embyPrefixClean && systemSettings.embyStrmPrefix !== undefined) setEmbyPrefix(String(systemSettings.embyStrmPrefix || '/strm'))
    if (debounceClean) setWhDebounce(String(systemSettings.webhookDebounceSec ?? 2))
    if (delayClean) setWhDelay(String(systemSettings.webhookDelaySec ?? 0))
    const mergedPrev: Record<string, any> = prev ? { ...prev } : { ...systemSettings }
    mergedPrev.cd2Enabled = systemSettings.cd2Enabled
    mergedPrev.mpEnabled = systemSettings.mpEnabled
    mergedPrev.embyDeleteSync = systemSettings.embyDeleteSync
    if (cd2Clean) mergedPrev.cd2Mappings = systemSettings.cd2Mappings
    if (mpClean) mergedPrev.mpMappings = systemSettings.mpMappings
    if (embyPrefixClean) mergedPrev.embyStrmPrefix = systemSettings.embyStrmPrefix
    if (debounceClean) mergedPrev.webhookDebounceSec = systemSettings.webhookDebounceSec
    if (delayClean) mergedPrev.webhookDelaySec = systemSettings.webhookDelaySec
    lastSyncedWhRef.current = mergedPrev
  }, [systemSettings])

  const saveWebhookPatch = async (patch: Record<string, any>) => {
    const nextPatch: Record<string, any> = { ...patch }
    const shouldValidatePrefix = patch.embyDeleteSync === true || ('embyStrmPrefix' in patch && embyDelOn)
    if (shouldValidatePrefix) {
      const targetPrefix = String(patch.embyStrmPrefix ?? embyPrefix).trim()
      if (!targetPrefix || targetPrefix === '/' || !targetPrefix.startsWith('/') || targetPrefix.includes('..')) {
        toast.error('Emby STRM 根路径必须以 / 开头，且不能为根目录 / 或包含 ..')
        return false
      }
      if (patch.embyDeleteSync === true) {
        nextPatch.embyStrmPrefix = targetPrefix
      }
    }
    const sentWhSnap = {
      webhookDebounceSec: whDraftsRef.current.whDebounce,
      webhookDelaySec: whDraftsRef.current.whDelay,
      cd2Mappings: JSON.stringify(whDraftsRef.current.cd2Mappings),
      mpMappings: JSON.stringify(whDraftsRef.current.mpMappings),
      embyStrmPrefix: whDraftsRef.current.embyPrefix,
    }
    setSavingWh(true)
    try {
      const saved = backendOnline
        ? await api.saveSettings(nextPatch)
        : { ...systemSettings, ...nextPatch }
      const live = whDraftsRef.current
      for (const k of Object.keys(nextPatch)) {
        if (k === 'webhookDebounceSec' && live.whDebounce !== sentWhSnap.webhookDebounceSec) continue
        if (k === 'webhookDelaySec' && live.whDelay !== sentWhSnap.webhookDelaySec) continue
        if (k === 'cd2Mappings' && JSON.stringify(live.cd2Mappings) !== sentWhSnap.cd2Mappings) continue
        if (k === 'mpMappings' && JSON.stringify(live.mpMappings) !== sentWhSnap.mpMappings) continue
        if (k === 'embyStrmPrefix' && live.embyPrefix !== sentWhSnap.embyStrmPrefix) continue
        forceSyncWhKeysRef.current.add(k)
      }
      setSystemSettings(saved)
      toast.success('Webhook 设置已保存')
      return true
    } catch (e: any) {
      toast.error(`保存失败：${e.message}`)
      return false
    } finally {
      setSavingWh(false)
    }
  }

  const resolvedBase = (mediaWarp.baseUrl || (typeof window !== 'undefined' ? window.location.origin : 'http://127.0.0.1:8086')).replace(/\/$/, '')
  const webhookUrl = `${resolvedBase}/webhook/${webhookToken}`

  return (
    <div className="space-y-4">
      <div className="soft-card p-6">
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div>
            <h2 className="text-[15.5px] font-semibold text-foreground">Webhook 地址</h2>
            <p className="mt-0.5 text-[12.5px] text-muted-foreground">配合 CloudDrive2、MoviePilot、QAS 与 Emby 实现回调触发</p>
          </div>
          <KButton variant="dangerSoft" size="sm" onClick={() => setResetConfirm(true)}>
            重置密钥
          </KButton>
        </div>
        <div className="mt-4 flex items-center justify-between gap-3 rounded-xl border border-border bg-subtle px-3.5 py-2.5">
          <code className="truncate font-mono text-[12.5px] text-foreground/85">{webhookUrl}</code>
          <KButton variant="outline" size="sm" onClick={() => void copyText(webhookUrl, '已复制 Webhook 地址')}>
            <IconCopy className="h-3.5 w-3.5" /> 复制
          </KButton>
        </div>
        <div className="mt-4 grid grid-cols-1 gap-3 sm:grid-cols-[1fr_1fr_auto] sm:items-end">
          <div className="space-y-1.5">
            <label className="text-[12.5px] font-medium text-foreground/80">合并等待（秒）</label>
            <KInput type="number" min={0} max={3600} className="h-10 rounded-xl num" value={whDebounce} onChange={e => setWhDebounce(e.target.value)} />
          </div>
          <div className="space-y-1.5">
            <label className="text-[12.5px] font-medium text-foreground/80">延迟执行（秒）</label>
            <KInput type="number" min={0} max={3600} className="h-10 rounded-xl num" value={whDelay} onChange={e => setWhDelay(e.target.value)} />
          </div>
          <KButton
            variant="primary"
            className="h-10 rounded-xl px-5"
            disabled={savingWh}
            onClick={() => void saveWebhookPatch({
              webhookDebounceSec: Math.max(0, Math.min(3600, Number(whDebounce) || 0)),
              webhookDelaySec: Math.max(0, Math.min(3600, Number(whDelay) || 0)),
            })}
          >
            {savingWh ? '保存中...' : '保存 Webhook 设置'}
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
                <SwitchRow
                  title="启用事件接收"
                  desc="收到上传或移动通知后自动增量入库"
                  disabled={savingWh}
                  checked={cd2On}
                  onCheckedChange={async v => {
                    const prev = cd2On
                    setCd2On(v)
                    const ok = await saveWebhookPatch({ cd2Enabled: v })
                    if (!ok) setCd2On(prev)
                  }}
                />
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <span className="text-[12.5px] font-medium text-muted-foreground">路径映射</span>
                  <div className="flex gap-2">
                    <KButton variant="outline" size="sm" onClick={() => setCd2Mappings(p => [...p, { serverPrefix: '', storageId: '', storagePrefix: '/' }])}>
                      添加映射
                    </KButton>
                    <KButton
                      variant="outline"
                      size="sm"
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
                {cd2Mappings.length === 0 ? (
                  <div className="rounded-xl bg-subtle/60 px-4 py-4 text-center text-[12.5px] text-muted-foreground">
                    留空时将直接按原路径匹配任务
                  </div>
                ) : (
                  <div className="space-y-2">
                    {cd2Mappings.map((m, idx) => (
                      <div key={idx} className="grid grid-cols-1 gap-2 sm:grid-cols-[1fr_136px_1fr_auto]">
                        <KPathInput
                          className="rounded-[10px] font-mono text-[12px]"
                          placeholder="CD2 路径前缀，如 /CloudNAS/123"
                          value={m.serverPrefix}
                          onChange={v => setCd2Mappings(p => p.map((x, i) => (i === idx ? { ...x, serverPrefix: v } : x)))}
                          scene="mapping_server"
                          allowCreateDir={false}
                        />
                        <KSelect
                          value={m.storageId || '__any__'}
                          onValueChange={v => setCd2Mappings(p => p.map((x, i) => (i === idx ? { ...x, storageId: v === '__any__' ? '' : v } : x)))}
                          options={[{ value: '__any__', label: '不限存储' }, ...storages.map(s => ({ value: s.id, label: s.name }))]}
                        />
                        <KPathInput
                          className="rounded-[10px] font-mono text-[12px]"
                          placeholder="映射目标路径，如 /影视库"
                          value={m.storagePrefix}
                          onChange={v => setCd2Mappings(p => p.map((x, i) => (i === idx ? { ...x, storagePrefix: v } : x)))}
                          storageId={m.storageId && m.storageId !== '__any__' ? m.storageId : undefined}
                          scene="mapping_storage"
                          allowCreateDir={false}
                        />
                        <KButton variant="ghost" className="h-9 rounded-[10px]" onClick={() => setCd2Mappings(p => p.filter((_, i) => i !== idx))}>删除</KButton>
                      </div>
                    ))}
                  </div>
                )}
                <div className="flex justify-end">
                  <KButton variant="primary" size="sm" disabled={savingWh} onClick={() => void saveWebhookPatch({ cd2Mappings })}>
                    保存 CloudDrive2 映射
                  </KButton>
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
                <SwitchRow
                  title="接收整理完成回调"
                  disabled={savingWh}
                  checked={mpOn}
                  onCheckedChange={async v => {
                    const prev = mpOn
                    setMpOn(v)
                    const ok = await saveWebhookPatch({ mpEnabled: v })
                    if (!ok) setMpOn(prev)
                  }}
                />
                <div className="flex items-center justify-between gap-2">
                  <span className="text-[12.5px] font-medium text-muted-foreground">路径映射</span>
                  <KButton variant="outline" size="sm" onClick={() => setMpMappings(p => [...p, { serverPrefix: '', storageId: '', storagePrefix: '/' }])}>
                    添加映射
                  </KButton>
                </div>
                {mpMappings.length === 0 ? (
                  <div className="rounded-xl bg-subtle/60 px-4 py-4 text-center text-[12.5px] text-muted-foreground">
                    留空时将直接按原路径匹配任务
                  </div>
                ) : (
                  <div className="space-y-2">
                    {mpMappings.map((m, idx) => (
                      <div key={idx} className="grid grid-cols-1 gap-2 sm:grid-cols-[1fr_136px_1fr_auto]">
                        <KPathInput
                          className="rounded-[10px] font-mono text-[12px]"
                          placeholder="MP 路径前缀，如 /media/movie"
                          value={m.serverPrefix}
                          onChange={v => setMpMappings(p => p.map((x, i) => (i === idx ? { ...x, serverPrefix: v } : x)))}
                          scene="mapping_server"
                          allowCreateDir={false}
                        />
                        <KSelect
                          value={m.storageId || '__any__'}
                          onValueChange={v => setMpMappings(p => p.map((x, i) => (i === idx ? { ...x, storageId: v === '__any__' ? '' : v } : x)))}
                          options={[{ value: '__any__', label: '不限存储' }, ...storages.map(s => ({ value: s.id, label: s.name }))]}
                        />
                        <KPathInput
                          className="rounded-[10px] font-mono text-[12px]"
                          placeholder="映射目标路径，如 /movie"
                          value={m.storagePrefix}
                          onChange={v => setMpMappings(p => p.map((x, i) => (i === idx ? { ...x, storagePrefix: v } : x)))}
                          storageId={m.storageId && m.storageId !== '__any__' ? m.storageId : undefined}
                          scene="mapping_storage"
                          allowCreateDir={false}
                        />
                        <KButton variant="ghost" className="h-9 rounded-[10px]" onClick={() => setMpMappings(p => p.filter((_, i) => i !== idx))}>删除</KButton>
                      </div>
                    ))}
                  </div>
                )}
                <div className="flex justify-end">
                  <KButton variant="primary" size="sm" disabled={savingWh} onClick={() => void saveWebhookPatch({ mpMappings })}>
                    保存 MoviePilot 映射
                  </KButton>
                </div>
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
                    disabled={userscriptBusy}
                    onClick={async () => {
                      if (!backendOnline) {
                        toast.info('请先连接后端服务以生成含真实密钥的油猴脚本')
                        return
                      }
                      if (userscriptBusy) return
                      setUserscriptBusy(true)
                      try {
                        const blob = await api.fetchBlob('/api/v2/webhook/userscript.user.js', { credentials: 'include' })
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
                        toast.error(`下载失败：${e.message}`)
                      } finally {
                        setUserscriptBusy(false)
                      }
                    }}
                  >
                    <IconDownload className="h-3.5 w-3.5" /> {userscriptBusy ? '处理中...' : '下载油猴脚本'}
                  </KButton>
                  <KButton
                    variant="outline"
                    size="sm"
                    disabled={userscriptBusy}
                    onClick={async () => {
                      if (!backendOnline) {
                        toast.info('离线演示模式无法读取实时脚本')
                        return
                      }
                      if (userscriptBusy) return
                      setUserscriptBusy(true)
                      try {
                        const text = await api.fetchText('/api/v2/webhook/userscript.user.js', { credentials: 'include' })
                        setCodeModal({ title: '油猴脚本预览', code: text })
                      } catch (e: any) {
                        toast.error(e.message)
                      } finally {
                        setUserscriptBusy(false)
                      }
                    }}
                  >
                    预览脚本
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
                  disabled={savingWh}
                  checked={embyDelOn}
                  onCheckedChange={async v => {
                    if (v) setEmbyDelConfirmOpen(true)
                    else {
                      setEmbyDelOn(false)
                      const ok = await saveWebhookPatch({ embyDeleteSync: false })
                      if (!ok) setEmbyDelOn(true)
                    }
                  }}
                />
                <div className="space-y-1.5">
                  <label className="text-[12.5px] font-medium text-muted-foreground">Emby 容器内的 STRM 根路径</label>
                  <div className="flex gap-2">
                    <div className="min-w-0 flex-1">
                      <KPathInput
                        className="font-mono text-[12.5px]"
                        value={embyPrefix}
                        onChange={setEmbyPrefix}
                        scene="strm_root"
                        placeholder="/strm"
                      />
                    </div>
                    <KButton className="shrink-0" variant="outline" disabled={savingWh} onClick={() => void saveWebhookPatch({ embyStrmPrefix: embyPrefix.trim() })}>
                      保存路径
                    </KButton>
                  </div>
                </div>
              </div>
            ),
          },
          {
            key: 'playground',
            title: '在线测试',
            status: <span className="text-[12px] text-muted-foreground">模拟匹配不写日志</span>,
            body: (
              <div className="space-y-3">
                <div className="flex flex-wrap gap-1.5 text-[11.5px]">
                  <button type="button" onClick={() => setTestPayload('{"event":"a_task","task":{"name":"movie_task","storage_path":"/movie/Dune (2024)"}}')} className="rounded border border-border bg-card px-2 py-1 hover:bg-muted">自定义任务 (a_task)</button>
                  <button type="button" onClick={() => setTestPayload('{"event":"qas_strm","strmtask":"movie_task","savepath":"/quark/movie/Avatar","xlist_path_fix":"/quark:/"}')} className="rounded border border-border bg-card px-2 py-1 hover:bg-muted">Quark-Auto-Save (QAS)</button>
                  <button type="button" onClick={() => setTestPayload('{"event_category":"file","data":[{"action":"create","is_dir":"false","destination_file":"/CloudNAS/123pan/movie/Dune.mkv"}]}')} className="rounded border border-border bg-card px-2 py-1 hover:bg-muted">CloudDrive2</button>
                  <button type="button" onClick={() => setTestPayload('{"data":{"transferinfo":{"target_path":"/media/movie/Oppenheimer"}}}')} className="rounded border border-border bg-card px-2 py-1 hover:bg-muted">MoviePilot</button>
                  <button type="button" onClick={() => setTestPayload('{"Event":"library.deleted","Item":{"Type":"Movie","Path":"/strm/movie/Dune.strm"}}')} className="rounded border border-border bg-card px-2 py-1 hover:bg-muted">Emby 删除</button>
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
                    disabled={testingWh}
                    onClick={async () => {
                      let parsed: any
                      try { parsed = JSON.parse(testPayload) }
                      catch (e: any) { toast.error(`JSON 格式有误：${e.message}`); return }
                      setTestingWh(true)
                      try {
                        if (backendOnline) {
                          const res = await api.testWebhook(parsed)
                          setTestResult(JSON.stringify(res, null, 2))
                          if (res?.accepted) toast.success('模拟匹配成功')
                          else toast.warning(res?.reason || res?.error || '未匹配到启用任务')
                        } else {
                          setTestResult(JSON.stringify({ accepted: true, dryRun: true, preview: parsed }, null, 2))
                          toast.success('已完成模拟匹配测试（离线预览）')
                        }
                      } catch (e: any) {
                        toast.error(`测试失败：${e.message}`)
                      } finally {
                        setTestingWh(false)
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
        onConfirm={async () => {
          const ok = await saveWebhookPatch({ embyDeleteSync: true })
          if (ok) {
            setEmbyDelOn(true)
            setEmbyDelConfirmOpen(false)
          }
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
          if (backendOnline) {
            try {
              const res = await api.resetWebhook()
              setWebhookToken(res.webhookToken)
            } catch (e: any) { toast.error(e.message); return }
          } else {
            const bytes = new Uint8Array(12)
            crypto.getRandomValues(bytes)
            setWebhookToken('wh_' + Array.from(bytes, b => b.toString(16).padStart(2, '0')).join(''))
            addAudit('重置了 Webhook 密钥', 'Webhook')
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
