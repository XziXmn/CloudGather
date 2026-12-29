import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { toast } from 'sonner'
import {
  IconEdit,
  IconFilter,
  IconPlus,
  IconRefresh,
  IconSearch,
  IconSliders,
  IconTelegram,
  IconTrash,
} from '@/components/icons/AppIcons'
import { useApp } from '@/data/store'
import {
  api,
  type DefaultSubscribeConfig,
  type DiscoveryHealthResponse,
  type DiscoveryProviderStatus,
  type FilterRuleGroupItem,
  type SubscriptionCandidateItem,
  type TGSourceChannelItem,
} from '@/lib/api'
import { cn, copyText } from '@/lib/utils'
import {
  ConfirmModal,
  KButton,
  KCheckbox,
  KInput,
  StatusText,
} from '@/components/kit/KitPrimitives'
import {
  KIND_LABEL,
  MEDIA_TYPE_LABEL,
  QUALITY_RANK_LABEL,
  applyDefaultConfigToForm,
  makeEmptySubForm,
  type SubFormState,
} from './constants'
import { SubEditDialog } from './SubEditDialog'
import { RuleGroupDialog } from './RuleGroupDialog'

const FIELD_CLS = 'h-10 rounded-xl'

export function SubSettingsPanel() {
  const {
    storages,
    tasks,
    backendOnline,
    systemSettings,
    setSystemSettings,
    hasTgBridgeToken,
    setHasTgBridgeToken,
    hasTgIngestSecret,
    setHasTgIngestSecret,
  } = useApp()

  const defaultStorageId = useMemo(
    () => storages.find(x => x.type === 'pan123' || x.type === 'guangya')?.id || storages[0]?.id || 'local-default',
    [storages],
  )

  // Shared meta for RuleGroupDialog & Default SubEditDialog
  const [ruleGroups, setRuleGroups] = useState<FilterRuleGroupItem[]>([])
  const [defaultConfigs, setDefaultConfigs] = useState<Record<string, DefaultSubscribeConfig>>({})
  const [providers, setProviders] = useState<DiscoveryProviderStatus[]>([])
  const [rulesOpen, setRulesOpen] = useState(false)
  const [defaultsOpen, setDefaultsOpen] = useState(false)
  const [defaultsForm, setDefaultsForm] = useState<SubFormState>(() => makeEmptySubForm(defaultStorageId))
  const defaultsLoadingRef = useRef(false)

  // Discovery health & bridge settings
  const [health, setHealth] = useState<DiscoveryHealthResponse | null>(null)
  const [checkingHealth, setCheckingHealth] = useState(false)
  const [tgBridgeUrl, setTgBridgeUrl] = useState(String(systemSettings.tgBridgeUrl ?? ''))
  const [tgBridgeTokenDraft, setTgBridgeTokenDraft] = useState('')
  const [tgIngestSecretDraft, setTgIngestSecretDraft] = useState('')
  const [hgemeScriptPath, setHgemeScriptPath] = useState(String(systemSettings.hgemeScriptPath ?? ''))
  const [savingBridge, setSavingBridge] = useState(false)

  const lastBridgeRef = useRef<{ tgBridgeUrl: string; hgemeScriptPath: string } | null>(null)
  const bridgeDraftRef = useRef({ tgBridgeUrl, hgemeScriptPath })
  bridgeDraftRef.current = { tgBridgeUrl, hgemeScriptPath }

  useEffect(() => {
    const prev = lastBridgeRef.current
    const clean =
      !prev ||
      (bridgeDraftRef.current.tgBridgeUrl === prev.tgBridgeUrl &&
        bridgeDraftRef.current.hgemeScriptPath === prev.hgemeScriptPath)
    const nextUrl = String(systemSettings.tgBridgeUrl ?? '')
    const nextHgeme = String(systemSettings.hgemeScriptPath ?? '')
    if (clean) {
      setTgBridgeUrl(nextUrl)
      setHgemeScriptPath(nextHgeme)
      lastBridgeRef.current = { tgBridgeUrl: nextUrl, hgemeScriptPath: nextHgeme }
    }
  }, [systemSettings.tgBridgeUrl, systemSettings.hgemeScriptPath])

  // TG channels pool & instant search test
  const [tgChannels, setTgChannels] = useState<TGSourceChannelItem[]>([])
  const [tgChatRef, setTgChatRef] = useState('')
  const [tgEditingId, setTgEditingId] = useState<string | null>(null)
  const [tgTitle, setTgTitle] = useState('')
  const [tgPriority, setTgPriority] = useState('100')
  const [tgTags, setTgTags] = useState<Set<string>>(new Set(['guangya', '123', 'magnet']))
  const [tgEnabled, setTgEnabled] = useState(true)
  const [savingTg, setSavingTg] = useState(false)
  const [togglingTgId, setTogglingTgId] = useState<string | null>(null)
  const [tgSearchKw, setTgSearchKw] = useState('')
  const [tgSearchBusy, setTgSearchBusy] = useState(false)
  const [tgSearchResults, setTgSearchResults] = useState<SubscriptionCandidateItem[]>([])

  const [confirmState, setConfirmState] = useState<null | {
    title: string
    desc: string
    confirmText: string
    action: () => void | boolean | Promise<void | boolean>
  }>(null)

  const checkHealth = useCallback(async () => {
    if (!backendOnline) {
      setHealth({
        tg: { name: 'tg', healthy: false, detail: '离线演示' },
        hgeme: { name: 'hgeme', healthy: false, detail: '离线演示' },
        providers: [],
      })
      return
    }
    setCheckingHealth(true)
    try {
      setHealth(await api.getTGHealth())
    } catch (e: any) {
      toast.error(`探测通道状态失败：${e.message}`)
    } finally {
      setCheckingHealth(false)
    }
  }, [backendOnline])

  const loadTGChannels = useCallback(async () => {
    if (!backendOnline) return
    try {
      setTgChannels(await api.listTGChannels(false))
    } catch (e: any) {
      toast.error(`读取 TG 频道池失败：${e.message}`)
    }
  }, [backendOnline])

  const loadMeta = useCallback(async () => {
    if (!backendOnline) return
    void api.listFilterRuleGroups().then(r => setRuleGroups(r.groups || [])).catch(() => {})
    void api.getDefaultSubscribeConfigs().then(c => setDefaultConfigs(c || {})).catch(() => {})
    void api.listDiscoveryProviders().then(p => setProviders(p || [])).catch(() => {})
  }, [backendOnline])

  useEffect(() => {
    void checkHealth()
    void loadTGChannels()
    void loadMeta()
  }, [checkHealth, loadTGChannels, loadMeta])

  const openDefaults = async () => {
    if (!backendOnline) {
      setDefaultsForm(applyDefaultConfigToForm(makeEmptySubForm(defaultStorageId), defaultConfigs['tv'], 'tv'))
      setDefaultsOpen(true)
      return
    }
    if (defaultsLoadingRef.current) return
    defaultsLoadingRef.current = true
    try {
      const latest = await api.getDefaultSubscribeConfigs()
      const merged = latest || {}
      setDefaultConfigs(merged)
      setDefaultsForm(applyDefaultConfigToForm(makeEmptySubForm(defaultStorageId), merged['tv'], 'tv'))
      setDefaultsOpen(true)
    } catch (e: any) {
      toast.error(`加载默认规则失败：${e.message}`)
    } finally {
      defaultsLoadingRef.current = false
    }
  }

  const handleSaveDefaults = async (mt: string, cfg: DefaultSubscribeConfig) => {
    if (!backendOnline) {
      setDefaultConfigs(prev => ({ ...prev, [mt]: cfg }))
      toast.success('已更新默认规则（离线演示）')
      return
    }
    try {
      const saved = await api.saveDefaultSubscribeConfigs({ [mt]: cfg })
      setDefaultConfigs(saved)
      toast.success(`已保存${MEDIA_TYPE_LABEL[mt] || mt}默认规则`)
    } catch (e: any) {
      toast.error(e.message)
      throw e
    }
  }

  const handleSaveBridge = async () => {
    const trimmedUrl = tgBridgeUrl.trim()
    if (trimmedUrl && !/^https?:\/\/\S+$/i.test(trimmedUrl)) {
      toast.error('TG 检索地址须以 http:// 或 https:// 开头')
      return
    }
    const patch: Record<string, any> = {
      tgBridgeUrl: trimmedUrl,
      hgemeScriptPath: hgemeScriptPath.trim(),
    }
    if (tgBridgeTokenDraft.trim()) patch.tgBridgeToken = tgBridgeTokenDraft.trim()
    if (tgIngestSecretDraft.trim()) patch.tgIngestSecret = tgIngestSecretDraft.trim()
    setSavingBridge(true)
    try {
      if (backendOnline) {
        const saved = await api.saveSettings(patch)
        lastBridgeRef.current = {
          tgBridgeUrl: String(saved?.tgBridgeUrl ?? trimmedUrl),
          hgemeScriptPath: String(saved?.hgemeScriptPath ?? hgemeScriptPath.trim()),
        }
        setSystemSettings(saved)
      } else {
        lastBridgeRef.current = {
          tgBridgeUrl: trimmedUrl,
          hgemeScriptPath: hgemeScriptPath.trim(),
        }
        setSystemSettings({ ...systemSettings, ...patch })
      }
      if (tgBridgeTokenDraft.trim()) setHasTgBridgeToken(true)
      if (tgIngestSecretDraft.trim()) setHasTgIngestSecret(true)
      setTgBridgeTokenDraft('')
      setTgIngestSecretDraft('')
      toast.success('寻源设置已保存')
      if (backendOnline) void checkHealth()
    } catch (e: any) {
      toast.error(e.message)
    } finally {
      setSavingBridge(false)
    }
  }

  const resetTgForm = () => {
    setTgEditingId(null)
    setTgChatRef('')
    setTgTitle('')
    setTgPriority('100')
    setTgTags(new Set(['guangya', '123', 'magnet']))
    setTgEnabled(true)
  }

  return (
    <div className="space-y-5">
      {/* Card 1: Rule Groups & Defaults */}
      <div className="soft-card p-6">
        <div className="grid grid-cols-1 gap-5 sm:grid-cols-2">
          <div className="flex items-center justify-between gap-4">
            <div className="min-w-0">
              <div className="text-[14.5px] font-semibold text-foreground">优先级规则组</div>
              <p className="mt-0.5 text-[12.5px] text-muted-foreground num">
                {ruleGroups.length > 0 ? `已配置 ${ruleGroups.length} 组画质筛选与洗版规则` : '管理画质筛选与洗版优先级'}
              </p>
            </div>
            <KButton variant="outline" size="sm" onClick={() => setRulesOpen(true)}>
              <IconFilter className="h-3.5 w-3.5" /> 规则组
            </KButton>
          </div>
          <div className="flex items-center justify-between gap-4 border-t border-border/60 pt-5 sm:border-l sm:border-t-0 sm:pl-6 sm:pt-0">
            <div className="min-w-0">
              <div className="text-[14.5px] font-semibold text-foreground">默认订阅规则</div>
              <p className="mt-0.5 text-[12.5px] text-muted-foreground">新建订阅时按类型自动套用</p>
            </div>
            <KButton variant="outline" size="sm" onClick={() => void openDefaults()}>
              <IconSliders className="h-3.5 w-3.5" /> 默认规则
            </KButton>
          </div>
        </div>
      </div>

      {/* Card 2: Discovery Bridge Settings */}
      <div className="soft-card space-y-5 p-6">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div>
            <h2 className="text-[15.5px] font-semibold text-foreground">寻源通道与桥接</h2>
            <div className="mt-1.5 flex flex-wrap items-center gap-x-5 gap-y-1 text-[12.5px]">
              <div className="flex items-center gap-1.5">
                <span className="text-muted-foreground">TG 搜索</span>
                {health?.tg?.healthy ? <StatusText tone="success">正常</StatusText> : <StatusText tone="muted">{health?.tg?.detail || '未配置'}</StatusText>}
              </div>
              <div className="flex items-center gap-1.5">
                <span className="text-muted-foreground">hgeme 磁力站</span>
                {health?.hgeme?.healthy ? <StatusText tone="success">正常</StatusText> : <StatusText tone="warning">{health?.hgeme?.detail || '未配置'}</StatusText>}
              </div>
              {providers.length > 2 && (
                <span className="text-muted-foreground num">已接入 {providers.length} 个源</span>
              )}
            </div>
          </div>
          <KButton variant="ghost" size="sm" disabled={checkingHealth} onClick={() => void checkHealth()}>
            <IconRefresh className={cn('h-3.5 w-3.5', checkingHealth && 'animate-spin')} /> 刷新状态
          </KButton>
        </div>

        <div className="grid grid-cols-1 gap-x-4 gap-y-5 sm:grid-cols-2">
          <div className="space-y-1.5">
            <label className="text-[12.5px] font-medium text-foreground/80">TG 检索地址</label>
            <KInput
              className={cn(FIELD_CLS, 'font-mono text-[13px]')}
              value={tgBridgeUrl}
              onChange={e => setTgBridgeUrl(e.target.value)}
              placeholder="http://100.64.0.10:19090"
            />
          </div>
          <div className="space-y-1.5">
            <label className="text-[12.5px] font-medium text-foreground/80">TG 桥接密钥</label>
            <KInput
              type="password"
              className={FIELD_CLS}
              value={tgBridgeTokenDraft}
              onChange={e => setTgBridgeTokenDraft(e.target.value)}
              placeholder={hasTgBridgeToken ? '已配置，留空保持不变' : '首次填写或留空'}
            />
          </div>
          <div className="space-y-1.5">
            <label className="text-[12.5px] font-medium text-foreground/80">TG 推送密钥</label>
            <KInput
              type="password"
              className={FIELD_CLS}
              value={tgIngestSecretDraft}
              onChange={e => setTgIngestSecretDraft(e.target.value)}
              placeholder={hasTgIngestSecret ? '已配置，留空保持不变' : '用于 /api/v2/subscriptions/ingest/tg'}
            />
          </div>
          <div className="space-y-1.5">
            <label className="text-[12.5px] font-medium text-foreground/80">hgeme 脚本路径</label>
            <KInput
              className={cn(FIELD_CLS, 'font-mono text-[13px]')}
              value={hgemeScriptPath}
              onChange={e => setHgemeScriptPath(e.target.value)}
              placeholder="/opt/scripts/hgeme_search.py"
            />
          </div>
        </div>

        <div className="flex justify-end border-t border-border/70 pt-4">
          <KButton variant="primary" size="sm" className="h-9 rounded-xl px-4" disabled={savingBridge} onClick={() => void handleSaveBridge()}>
            {savingBridge ? '保存中...' : '保存寻源设置'}
          </KButton>
        </div>
      </div>

      {/* Card 3: TG Channels Pool & Test */}
      <div className="soft-card space-y-5 p-6">
        <div className="flex items-center gap-2">
          <IconTelegram className="h-[18px] w-[18px] primary-text" />
          <h2 className="text-[15.5px] font-semibold text-foreground">TG 频道池</h2>
          <span className="text-[12.5px] text-muted-foreground num">{tgChannels.length}</span>
        </div>

        <div className="grid grid-cols-1 gap-x-4 gap-y-4 sm:grid-cols-3">
          <div className="space-y-1.5">
            <label className="text-[12.5px] font-medium text-foreground/80">频道 ID</label>
            <KInput className={cn(FIELD_CLS, 'font-mono text-[13px]')} value={tgChatRef} onChange={e => setTgChatRef(e.target.value)} placeholder="@duck_pan" />
          </div>
          <div className="space-y-1.5">
            <label className="text-[12.5px] font-medium text-foreground/80">备注名称</label>
            <KInput className={FIELD_CLS} value={tgTitle} onChange={e => setTgTitle(e.target.value)} placeholder="鸭鸭资源频道" />
          </div>
          <div className="space-y-1.5">
            <label className="text-[12.5px] font-medium text-foreground/80">优先级</label>
            <KInput type="number" className={cn(FIELD_CLS, 'num')} value={tgPriority} onChange={e => setTgPriority(e.target.value)} />
          </div>
        </div>

        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex flex-wrap items-center gap-4 text-[12.5px]">
            {(['guangya', '123', 'magnet'] as const).map(tag => (
              <label key={tag} className="inline-flex cursor-pointer items-center gap-1.5 text-muted-foreground hover:text-foreground">
                <KCheckbox
                  checked={tgTags.has(tag)}
                  onCheckedChange={checked => {
                    setTgTags(prev => {
                      const next = new Set(prev)
                      if (checked) next.add(tag)
                      else next.delete(tag)
                      return next
                    })
                  }}
                />
                <span>{tag === 'guangya' ? '光鸭' : tag === '123' ? '123盘' : '磁力'}</span>
              </label>
            ))}
            <label className="inline-flex cursor-pointer items-center gap-1.5 text-muted-foreground hover:text-foreground">
              <KCheckbox checked={tgEnabled} onCheckedChange={setTgEnabled} />
              <span>启用</span>
            </label>
          </div>
          <div className="flex items-center gap-2">
            {tgEditingId && (
              <KButton variant="outline" size="sm" onClick={resetTgForm}>
                取消编辑
              </KButton>
            )}
            <KButton
              variant="primary"
              size="sm"
              className="rounded-xl"
              disabled={savingTg}
              onClick={async () => {
                if (!tgChatRef.trim()) {
                  toast.error('请填写频道用户名或 ID')
                  return
                }
                if (!backendOnline) { toast.info('离线演示模式下跳过保存'); return }
                const prioVal = tgPriority.trim() === '' ? 100 : Math.max(0, Number(tgPriority))
                if (!Number.isFinite(prioVal)) { toast.error('优先级需为非负数字'); return }
                setSavingTg(true)
                try {
                  await api.upsertTGChannel({
                    ...(tgEditingId ? { id: tgEditingId } : {}),
                    chatRef: tgChatRef.trim(),
                    title: tgTitle.trim(),
                    driveTags: Array.from(tgTags),
                    priority: prioVal,
                    enabled: tgEnabled,
                  })
                  resetTgForm()
                  await loadTGChannels()
                  toast.success('TG 频道已保存')
                } catch (e: any) {
                  toast.error(e.message)
                } finally {
                  setSavingTg(false)
                }
              }}
            >
              <IconPlus className="h-3.5 w-3.5" /> {savingTg ? '保存中...' : tgEditingId ? '保存修改' : '加入频道池'}
            </KButton>
          </div>
        </div>

        <div className="divide-y divide-border/65 overflow-hidden rounded-xl border border-border/75">
          {tgChannels.length === 0 ? (
            <div className="px-4 py-8 text-center text-[13px] text-muted-foreground">暂未配置 TG 资源频道</div>
          ) : (
            tgChannels.map(ch => (
              <div key={ch.id} className="flex flex-wrap items-center justify-between gap-3 px-4 py-3">
                <div className="min-w-0">
                  <div className="flex items-center gap-2">
                    <span className="text-[13.5px] font-medium text-foreground">{ch.title || ch.chatRef}</span>
                    <code className="font-mono text-[12px] text-muted-foreground">{ch.chatRef}</code>
                    <span className="rounded bg-subtle px-1.5 py-0.5 text-[11px] text-muted-foreground num">P{ch.priority}</span>
                  </div>
                  <div className="mt-0.5 flex flex-wrap items-center gap-2 text-[11.5px] text-muted-foreground">
                    <span>{(ch.driveTags || []).join(' / ')}</span>
                    {ch.lastError && <span className="destructive-text">{ch.lastError}</span>}
                  </div>
                </div>
                <div className="flex items-center gap-2">
                  <KButton
                    variant="ghost"
                    size="icon"
                    title="编辑频道"
                    aria-label={`编辑频道 ${ch.chatRef}`}
                    onClick={() => {
                      setTgEditingId(ch.id)
                      setTgChatRef(ch.chatRef)
                      setTgTitle(ch.title || '')
                      setTgPriority(String(ch.priority ?? 100))
                      setTgTags(new Set(ch.driveTags && ch.driveTags.length > 0 ? ch.driveTags : ['guangya', '123', 'magnet']))
                      setTgEnabled(Boolean(ch.enabled))
                      toast.info(`已载入「${ch.title || ch.chatRef}」到上方表单`)
                    }}
                  >
                    <IconEdit className="h-3.5 w-3.5" />
                  </KButton>
                  <KButton
                    variant="outline"
                    size="sm"
                    disabled={togglingTgId === ch.id}
                    onClick={async () => {
                      if (!backendOnline) { toast.info('离线演示模式下跳过修改'); return }
                      setTogglingTgId(ch.id)
                      try {
                        await api.upsertTGChannel({ ...ch, enabled: !ch.enabled })
                        await loadTGChannels()
                      } catch (e: any) {
                        toast.error(e.message)
                      } finally {
                        setTogglingTgId(null)
                      }
                    }}
                  >
                    {ch.enabled ? '已启用' : '已停用'}
                  </KButton>
                  <KButton
                    variant="ghost"
                    size="icon"
                    className="destructive-text"
                    aria-label="删除频道"
                    onClick={() =>
                      setConfirmState({
                        title: `移除频道「${ch.chatRef}」`,
                        desc: '仅从检索池移除，不影响 Telegram 账号自身关注关系。',
                        confirmText: '确认移除',
                        action: async () => {
                          await api.deleteTGChannel(ch.id)
                          if (tgEditingId === ch.id) resetTgForm()
                          await loadTGChannels()
                          toast.success('已移除 TG 频道')
                        },
                      })
                    }
                  >
                    <IconTrash className="h-3.5 w-3.5" />
                  </KButton>
                </div>
              </div>
            ))
          )}
        </div>

        <div className="space-y-3 border-t border-border/65 pt-4">
          <div className="text-[13px] font-medium text-foreground/85">检索测试</div>
          <div className="flex flex-wrap gap-2.5">
            <KInput
              className={cn(FIELD_CLS, 'min-w-[200px] flex-1')}
              placeholder="输入片名测试解析..."
              value={tgSearchKw}
              onChange={e => setTgSearchKw(e.target.value)}
            />
            <KButton
              variant="outline"
              className="h-10 rounded-xl px-4"
              disabled={tgSearchBusy}
              onClick={async () => {
                if (!tgSearchKw.trim()) { toast.error('请输入搜索关键词'); return }
                if (!backendOnline) { toast.info('离线演示模式下无法调用 TG 搜索桥'); return }
                setTgSearchBusy(true)
                try {
                  const res = await api.searchTG(tgSearchKw.trim(), '', 15)
                  setTgSearchResults(res.candidates || [])
                  toast.success(`共解析到 ${res.count} 条候选资源`)
                } catch (e: any) {
                  toast.error(e.message)
                } finally {
                  setTgSearchBusy(false)
                }
              }}
            >
              <IconSearch className="h-3.5 w-3.5" /> {tgSearchBusy ? '检索中...' : '检索'}
            </KButton>
          </div>
          {tgSearchResults.length > 0 && (
            <div className="max-h-72 divide-y divide-border/75 overflow-y-auto rounded-xl border border-border bg-subtle/40 text-[12.5px]">
              {tgSearchResults.map((c, idx) => (
                <div key={idx} className="flex flex-wrap items-center justify-between gap-2 px-3.5 py-2.5">
                  <div className="min-w-0 flex-1">
                    <div className="truncate font-medium text-foreground">{c.title}</div>
                    <div className="mt-0.5 flex flex-wrap gap-2 text-[11px] text-muted-foreground">
                      <span>{KIND_LABEL[c.kind] || c.kind}</span>
                      <span>{QUALITY_RANK_LABEL[c.qualityRank] || '其他'}</span>
                      {(c.hasChineseSub || c.hasZhSub) && <span className="success-text">中字</span>}
                      {c.passCode && <span>码: {c.passCode}</span>}
                    </div>
                  </div>
                  <KButton variant="outline" size="sm" onClick={() => void copyText(c.url, '已复制链接')}>复制链接</KButton>
                </div>
              ))}
            </div>
          )}
        </div>
      </div>

      <RuleGroupDialog
        open={rulesOpen}
        onOpenChange={setRulesOpen}
        backendOnline={backendOnline}
        onChanged={groups => setRuleGroups(groups)}
      />

      <SubEditDialog
        open={defaultsOpen}
        onOpenChange={setDefaultsOpen}
        mode="default"
        form={defaultsForm}
        setForm={setDefaultsForm}
        storages={storages}
        tasks={tasks}
        ruleGroups={ruleGroups}
        providers={providers}
        tgChannels={tgChannels}
        backendOnline={backendOnline}
        saving={false}
        onSave={async () => {}}
        onOpenRuleGroups={() => setRulesOpen(true)}
        defaultStorageId={defaultStorageId}
        defaultConfigs={defaultConfigs}
        onSaveDefaults={handleSaveDefaults}
      />

      <ConfirmModal
        open={Boolean(confirmState)}
        title={confirmState?.title || ''}
        desc={confirmState?.desc || ''}
        confirmText={confirmState?.confirmText || '确认'}
        danger
        onCancel={() => setConfirmState(null)}
        onConfirm={async () => {
          const fn = confirmState?.action
          if (fn) {
            try {
              const res = await fn()
              if (res === false) return
            } catch (e: any) {
              toast.error(e.message)
              return
            }
          }
          setConfirmState(null)
        }}
      />
    </div>
  )
}
