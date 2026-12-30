import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { toast } from 'sonner'
import {
  IconChevronRight,
  IconFilter,
  IconRefresh,
  IconSliders,
} from '@/components/icons/AppIcons'
import { useApp } from '@/data/store'
import {
  api,
  type DefaultSubscribeConfig,
  type DiscoveryProviderStatus,
  type FilterRuleGroupItem,
  type TGSourceChannelItem,
} from '@/lib/api'
import { cn } from '@/lib/utils'
import { KButton } from '@/components/kit/KitPrimitives'
import {
  MEDIA_TYPE_LABEL,
  applyDefaultConfigToForm,
  getCloudStorages,
  makeEmptySubForm,
  pickDefaultCloudStorageId,
  type SubFormState,
} from './constants'
import { SubEditDialog } from './SubEditDialog'
import { RuleGroupDialog } from './RuleGroupDialog'

export function SubSettingsPanel() {
  const {
    storages,
    tasks,
    backendOnline,
    setRoute,
    setSettingsTab,
    setOpenPluginId,
    setPluginsTab,
  } = useApp()

  const cloudStorages = useMemo(() => getCloudStorages(storages), [storages])
  const defaultStorageId = useMemo(
    () => pickDefaultCloudStorageId(storages),
    [storages],
  )

  const [ruleGroups, setRuleGroups] = useState<FilterRuleGroupItem[]>([])
  const [defaultConfigs, setDefaultConfigs] = useState<Record<string, DefaultSubscribeConfig>>({})
  const [providers, setProviders] = useState<DiscoveryProviderStatus[]>([])
  const [tgChannels, setTgChannels] = useState<TGSourceChannelItem[]>([])
  const [refreshing, setRefreshing] = useState(false)
  const [rulesOpen, setRulesOpen] = useState(false)
  const [defaultsOpen, setDefaultsOpen] = useState(false)
  const [defaultsForm, setDefaultsForm] = useState<SubFormState>(() => makeEmptySubForm(defaultStorageId))
  const defaultsLoadingRef = useRef(false)

  const loadMeta = useCallback(async (showSpin = false) => {
    if (!backendOnline) return
    if (showSpin) setRefreshing(true)
    try {
      const [rg, dc, pv, ch] = await Promise.all([
        api.listFilterRuleGroups().catch(() => ({ groups: [], builtins: [] })),
        api.getDefaultSubscribeConfigs().catch(() => ({})),
        api.listDiscoveryProviders().catch(() => [] as DiscoveryProviderStatus[]),
        api.listTGChannels(false).catch(() => [] as TGSourceChannelItem[]),
      ])
      setRuleGroups(rg.groups || [])
      setDefaultConfigs(dc || {})
      setProviders(pv || [])
      setTgChannels(ch || [])
    } finally {
      if (showSpin) setRefreshing(false)
    }
  }, [backendOnline])

  useEffect(() => {
    void loadMeta()
  }, [loadMeta])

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
      setDefaultConfigs(prev => ({ ...prev, ...(saved || {}), [mt]: (saved && saved[mt]) || cfg }))
      toast.success(`已保存${MEDIA_TYPE_LABEL[mt] || mt}默认规则`)
    } catch (e: any) {
      toast.error(e.message)
      throw e
    }
  }

  const jumpToPlugin = (pluginId?: string) => {
    setPluginsTab('ext')
    if (pluginId) setOpenPluginId(pluginId)
    setRoute('plugins')
  }

  const enabledCount = providers.filter(p => p.enabled !== false).length
  const healthyCount = providers.filter(p => p.healthy).length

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

      {/* Card 2: Source plugins overview */}
      <div className="soft-card space-y-4 p-6">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div>
            <h2 className="text-[15.5px] font-semibold text-foreground">资源搜索插件</h2>
            <p className="mt-0.5 text-[12.5px] text-muted-foreground num">
              {providers.length > 0
                ? `已启用 ${enabledCount} / ${providers.length} 个搜索源，其中 ${healthyCount} 个就绪。频道池与站点参数请在「插件」页统一配置。`
                : 'Telegram频道、观影及独立站点均已作为内置插件迁移至「插件」页。'}
            </p>
          </div>
          <div className="flex items-center gap-2">
            <KButton variant="ghost" size="sm" disabled={refreshing} onClick={() => void loadMeta(true)}>
              <IconRefresh className={cn('h-3.5 w-3.5', refreshing && 'animate-spin')} /> 刷新状态
            </KButton>
            <KButton variant="outline" size="sm" onClick={() => jumpToPlugin()}>
              管理搜索插件 <IconChevronRight className="h-3.5 w-3.5" />
            </KButton>
          </div>
        </div>

        {providers.length > 0 && (
          <div className="flex flex-wrap gap-2">
            {providers.map(p => {
              const disabled = p.enabled === false
              const dotCls = p.healthy
                ? 'bg-[hsl(var(--success))]'
                : disabled
                  ? 'bg-muted-foreground/40'
                  : 'bg-[hsl(var(--warning))]'
              return (
                <button
                  key={p.descriptor.id}
                  type="button"
                  onClick={() => jumpToPlugin(p.descriptor.pluginId || `ext_src_${p.descriptor.id}`)}
                  title={p.detail || p.descriptor.name}
                  className={cn(
                    'pressable inline-flex items-center gap-2 rounded-xl border px-3 py-2 text-[12.5px] transition-colors',
                    disabled
                      ? 'border-border/70 bg-subtle/55 text-muted-foreground opacity-80 hover:opacity-100 hover:text-foreground'
                      : 'border-border bg-card text-foreground shadow-[0_1px_1.5px_rgba(15,23,42,0.025)] hover:border-primary/50 hover:bg-primary-soft/35',
                  )}
                >
                  <span className={cn('h-2 w-2 shrink-0 rounded-full', dotCls)} />
                  <span className="font-medium">{p.descriptor.name}</span>
                  <span className="text-[11px] text-muted-foreground">
                    {p.healthy ? '就绪' : disabled ? '已停用' : '待配置'}
                  </span>
                </button>
              )
            })}
          </div>
        )}
      </div>

      <RuleGroupDialog
        open={rulesOpen}
        onOpenChange={setRulesOpen}
        onChanged={groups => {
          setRuleGroups(groups)
          const validIds = new Set(groups.map(g => g.id))
          setDefaultsForm(f => {
            const nextIds = f.filterGroupIds.filter(id => validIds.has(id))
            return nextIds.length === f.filterGroupIds.length ? f : { ...f, filterGroupIds: nextIds }
          })
        }}
        backendOnline={backendOnline}
      />

      <SubEditDialog
        open={defaultsOpen}
        onOpenChange={setDefaultsOpen}
        mode="default"
        form={defaultsForm}
        setForm={setDefaultsForm}
        storages={cloudStorages}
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
        onGoAddStorage={() => {
          setDefaultsOpen(false)
          setRoute('settings')
          setSettingsTab('storage')
        }}
      />
    </div>
  )
}
