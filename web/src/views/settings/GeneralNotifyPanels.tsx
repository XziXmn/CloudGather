import { useEffect, useRef, useState } from 'react'
import { DEFAULT_GLOBAL_PROXY_URL, PALETTES, useApp } from '@/data/store'
import { api } from '@/lib/api'
import { cn } from '@/lib/utils'
import { KButton, KInput, KSwitch, SwitchRow } from '@/components/kit/KitPrimitives'
import { SettingsCard, SettingsField, SettingsPageHeader } from './SettingsPrimitives'

interface GeneralDraft {
  maxRetries: string
  maxStorages: string
  maxTasks: string
  schedulerRunningDraft: boolean
  globalCleanup: boolean
}

interface ProxyDraft {
  proxyEnabled: boolean
  proxyUrlDraft: string
}

interface NotifyDraft {
  notifyWebhookUrl: string
  notifyMuseUrl: string
  notifyMuseChatId: string
  notifyTgChatId: string
  notifyTgBotTokenDraft: string
}

export function GeneralSettingsPanel({
  generalDraft,
  proxyDraft,
  hasRedactedProxy,
  onPatchGeneral,
  onSaveGeneral,
  onPatchProxy,
  onSaveProxy,
}: {
  generalDraft: GeneralDraft
  proxyDraft: ProxyDraft
  hasRedactedProxy?: boolean
  onPatchGeneral: (patch: Partial<GeneralDraft>) => void
  onSaveGeneral: () => void
  onPatchProxy: (patch: Partial<ProxyDraft>) => void
  onSaveProxy: () => void
}) {
  const { compact, setCompact, palette, setPalette } = useApp()
  const [testingProxy, setTestingProxy] = useState(false)
  const [proxyTestRes, setProxyTestRes] = useState<null | { ok: boolean; tcpOk?: boolean; text: string }>(null)
  const mountedRef = useRef(true)
  const proxyTestSeqRef = useRef(0)

  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
      proxyTestSeqRef.current += 1
    }
  }, [])

  return (
    <div className="space-y-4">
      <SettingsPageHeader
        title="常规"
        desc="管理全局调度、网络代理与界面外观偏好。"
      />

      <SettingsCard title="运行与并发" desc="管理全局调度开关、失败重试与并发限制。">
        <div>
          <SwitchRow
            title="后台计划调度总开关"
            desc="关闭后立即暂停全部定时任务，仍可手动触发"
            checked={generalDraft.schedulerRunningDraft}
            onCheckedChange={v => { onPatchGeneral({ schedulerRunningDraft: v }); onSaveGeneral() }}
          />
          <SwitchRow
            title="自动清理开关"
            desc="控制待确认清理项是否到期自动删除"
            checked={generalDraft.globalCleanup}
            onCheckedChange={v => { onPatchGeneral({ globalCleanup: v }); onSaveGeneral() }}
          />
        </div>
        <div className="h-px bg-border" />
        <div className="grid grid-cols-1 gap-4 sm:grid-cols-3">
          <SettingsField label="失败自动重试 (0–10)" htmlFor="gen-max-retries">
            <KInput
              id="gen-max-retries"
              type="number"
              min={0}
              max={10}
              value={generalDraft.maxRetries}
              onChange={e => onPatchGeneral({ maxRetries: e.target.value })}
              onBlur={onSaveGeneral}
              className="num"
            />
          </SettingsField>
          <SettingsField label="最大并发存储 (1–4)" htmlFor="gen-max-storages">
            <KInput
              id="gen-max-storages"
              type="number"
              min={1}
              max={4}
              value={generalDraft.maxStorages}
              onChange={e => onPatchGeneral({ maxStorages: e.target.value })}
              onBlur={onSaveGeneral}
              className="num"
            />
          </SettingsField>
          <SettingsField label="最大并发任务 (1–12)" htmlFor="gen-max-tasks">
            <KInput
              id="gen-max-tasks"
              type="number"
              min={1}
              max={12}
              value={generalDraft.maxTasks}
              onChange={e => onPatchGeneral({ maxTasks: e.target.value })}
              onBlur={onSaveGeneral}
              className="num"
            />
          </SettingsField>
        </div>
      </SettingsCard>

      <SettingsCard
        title="全局网络代理"
        desc="统一用于 TMDB / Bangumi 刮削、海报代理、资源站点与通知推送；局域网与本机地址自动直连。"
        action={
          <KSwitch
            aria-label="启用或停用全局网络代理"
            checked={proxyDraft.proxyEnabled}
            onCheckedChange={v => {
              const nextUrl = v && !proxyDraft.proxyUrlDraft.trim()
                ? DEFAULT_GLOBAL_PROXY_URL
                : proxyDraft.proxyUrlDraft
              onPatchProxy({ proxyEnabled: v, proxyUrlDraft: nextUrl })
              proxyTestSeqRef.current += 1
              setTestingProxy(false)
              setProxyTestRes(null)
              onSaveProxy()
            }}
          />
        }
      >
        <SettingsField label="代理服务器地址" htmlFor="gen-proxy-url">
          <KInput
            id="gen-proxy-url"
            disabled={!proxyDraft.proxyEnabled}
            className="font-mono text-[12.5px]"
            value={proxyDraft.proxyUrlDraft}
            onChange={e => {
              onPatchProxy({ proxyUrlDraft: e.target.value })
              proxyTestSeqRef.current += 1
              setTestingProxy(false)
              if (proxyTestRes) setProxyTestRes(null)
            }}
            onBlur={onSaveProxy}
            placeholder={hasRedactedProxy ? '已配置含凭据的代理，留空保持不变' : DEFAULT_GLOBAL_PROXY_URL}
          />
        </SettingsField>

        {proxyTestRes && (
          <div
            className={cn(
              'rounded-xl border px-3.5 py-2 text-[12px]',
              proxyTestRes.ok
                ? 'border-[hsl(var(--success)/0.3)] bg-[hsl(var(--success-soft))] success-text'
                : proxyTestRes.tcpOk
                  ? 'border-[hsl(var(--warning)/0.3)] bg-[hsl(var(--warning-soft))] warning-text'
                  : 'border-[hsl(var(--destructive)/0.3)] bg-[hsl(var(--destructive-soft))] destructive-text',
            )}
          >
            {proxyTestRes.text}
          </div>
        )}

        <div className="flex flex-wrap items-center justify-end gap-2 border-t border-border/70 pt-3">
          <KButton
            variant="outline"
            size="sm"
            onClick={() => {
              onPatchProxy({ proxyEnabled: true, proxyUrlDraft: DEFAULT_GLOBAL_PROXY_URL })
              proxyTestSeqRef.current += 1
              setTestingProxy(false)
              setProxyTestRes(null)
              onSaveProxy()
            }}
          >
            恢复默认
          </KButton>
          <KButton
            variant="outline"
            size="sm"
            disabled={testingProxy || !proxyDraft.proxyEnabled || !proxyDraft.proxyUrlDraft.trim()}
            title={hasRedactedProxy && !proxyDraft.proxyUrlDraft.trim() ? '已保存含凭据代理，如需测试请重新输入地址' : undefined}
            onClick={async () => {
              const target = proxyDraft.proxyUrlDraft.trim()
              if (!target) return
              if (!/^(https?|socks5h?):\/\/\S+/i.test(target)) {
                setProxyTestRes({ ok: false, tcpOk: false, text: '代理地址格式无效，请以 http://、https:// 或 socks5:// 开头' })
                return
              }
              const seq = ++proxyTestSeqRef.current
              setTestingProxy(true)
              setProxyTestRes(null)
              try {
                const res = await api.testGlobalProxy(target)
                if (!mountedRef.current || proxyTestSeqRef.current !== seq) return
                if (res.ok) {
                  setProxyTestRes({
                    ok: true,
                    tcpOk: true,
                    text: `${res.detail || '代理连接正常'}${res.latency ? `（耗时 ${res.latency}）` : ''}`,
                  })
                } else {
                  setProxyTestRes({
                    ok: false,
                    tcpOk: Boolean(res.tcpOk),
                    text: res.error || '代理连通性测试失败',
                  })
                }
              } catch (e: any) {
                if (mountedRef.current && proxyTestSeqRef.current === seq) {
                  setProxyTestRes({ ok: false, tcpOk: false, text: e?.message || '代理连通性测试失败' })
                }
              } finally {
                if (mountedRef.current && proxyTestSeqRef.current === seq) setTestingProxy(false)
              }
            }}
          >
            {testingProxy ? '测试中...' : '测试连通'}
          </KButton>
        </div>
      </SettingsCard>

      <SettingsCard title="外观与显示" desc="自定义控制台主题配色与列表信息密度。">
        <SwitchRow borderless title="紧凑列表密度" checked={compact} onCheckedChange={setCompact} />
        <div className="space-y-2 border-t border-border/70 pt-3">
          <div className="text-[12.5px] font-medium text-foreground/80">配色方案</div>
          <div className="grid grid-cols-2 gap-2.5 sm:grid-cols-4">
            {PALETTES.map(p => (
              <button
                key={p.id}
                type="button"
                aria-pressed={palette === p.id}
                onClick={() => setPalette(p.id)}
                className={cn(
                  'flex items-center gap-2.5 rounded-xl border p-2.5 text-left transition-colors',
                  palette === p.id ? 'border-primary bg-primary-soft' : 'border-border bg-card hover:bg-subtle',
                )}
              >
                <span
                  className="h-5 w-5 shrink-0 rounded-full border border-foreground/20 dark:border-white/35"
                  style={{ background: p.swatch }}
                />
                <div className="min-w-0">
                  <div className="text-[13px] font-medium text-foreground">{p.label}</div>
                  <div className="truncate text-[11.5px] text-muted-foreground">{p.desc}</div>
                </div>
              </button>
            ))}
          </div>
        </div>
      </SettingsCard>
    </div>
  )
}

export function NotifySettingsPanel({
  draft,
  hasNotifyTgToken,
  hasRedactedWebhook,
  hasRedactedMuse,
  onClearRedactedField,
  onPatch,
  onSave,
}: {
  draft: NotifyDraft
  hasNotifyTgToken: boolean
  hasRedactedWebhook?: boolean
  hasRedactedMuse?: boolean
  onClearRedactedField?: (field: 'webhook' | 'muse') => void
  onPatch: (patch: Partial<NotifyDraft>) => void
  onSave: () => void
}) {
  return (
    <div className="space-y-4">
      <SettingsPageHeader
        title="消息通知"
        desc="在资源入库、缺集告警、待确认清理或凭据异常时发送静默通知。"
      />
      <SettingsCard title="推送通道" desc="留空表示不启用对应通道。">
        <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
          <SettingsField
            label="Webhook 地址"
            htmlFor="notify-webhook-url"
            className="sm:col-span-2"
            action={hasRedactedWebhook && onClearRedactedField ? (
              <button
                type="button"
                onClick={() => onClearRedactedField('webhook')}
                className="text-[11.5px] text-muted-foreground hover:text-foreground"
              >
                清空
              </button>
            ) : undefined}
          >
            <KInput
              id="notify-webhook-url"
              className="font-mono text-[12px]"
              value={draft.notifyWebhookUrl}
              onChange={e => onPatch({ notifyWebhookUrl: e.target.value })}
              onBlur={onSave}
              placeholder={hasRedactedWebhook ? '已配置（路径已隐藏），留空保持不变' : 'https://api.day.app/... 或其他 JSON POST 地址'}
            />
          </SettingsField>
          <SettingsField
            label="Muse 推送地址"
            htmlFor="notify-muse-url"
            action={hasRedactedMuse && onClearRedactedField ? (
              <button
                type="button"
                onClick={() => onClearRedactedField('muse')}
                className="text-[11.5px] text-muted-foreground hover:text-foreground"
              >
                清空
              </button>
            ) : undefined}
          >
            <KInput
              id="notify-muse-url"
              className="font-mono text-[12px]"
              value={draft.notifyMuseUrl}
              onChange={e => onPatch({ notifyMuseUrl: e.target.value })}
              onBlur={onSave}
              placeholder={hasRedactedMuse ? '已配置（路径已隐藏），留空保持不变' : 'http://127.0.0.1:8788/api/push'}
            />
          </SettingsField>
          <SettingsField label="Muse 会话 ID" htmlFor="notify-muse-chat">
            <KInput
              id="notify-muse-chat"
              className="font-mono text-[12px]"
              value={draft.notifyMuseChatId}
              onChange={e => onPatch({ notifyMuseChatId: e.target.value })}
              onBlur={onSave}
              placeholder="chat_id"
            />
          </SettingsField>
          <SettingsField label="Telegram Bot 令牌" htmlFor="notify-tg-token">
            <KInput
              id="notify-tg-token"
              type="password"
              className="font-mono text-[12px]"
              value={draft.notifyTgBotTokenDraft}
              onChange={e => onPatch({ notifyTgBotTokenDraft: e.target.value })}
              onBlur={onSave}
              placeholder={hasNotifyTgToken ? '已配置，留空保持不变' : '可选，留空不启用'}
            />
          </SettingsField>
          <SettingsField label="Telegram 会话 ID" htmlFor="notify-tg-chat">
            <KInput
              id="notify-tg-chat"
              className="font-mono text-[12px]"
              value={draft.notifyTgChatId}
              onChange={e => onPatch({ notifyTgChatId: e.target.value })}
              onBlur={onSave}
              placeholder="-100xxxxxxxxxx"
            />
          </SettingsField>
        </div>
      </SettingsCard>
    </div>
  )
}
