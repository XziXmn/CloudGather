import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { toast } from 'sonner'
import {
  IconChevronRight,
  IconFilter,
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
import { KButton } from '@/components/kit/KitPrimitives'
import {
  applyDefaultConfigToForm,
  getCloudStorages,
  makeEmptySubForm,
  pickDefaultCloudStorageId,
  type SubFormState,
} from './constants'
import { SubEditDialog } from './SubEditDialog'
import { RuleGroupDialog } from './RuleGroupDialog'
import { SettingsCard, SettingsPageHeader } from '../settings/SettingsPrimitives'

export function SubSettingsPanel() {
  const {
    storages,
    tasks,
    setRoute,
    setSettingsTab,
    setPluginCategory,
    setOpenPluginId,
  } = useApp()

  const cloudStorages = useMemo(() => getCloudStorages(storages), [storages])
  const defaultStorageId = useMemo(
    () => pickDefaultCloudStorageId(storages),
    [storages],
  )

  const [ruleGroups, setRuleGroups] = useState<FilterRuleGroupItem[]>([])
  const [defaultConfigs, setDefaultConfigs] = useState<Record<string, DefaultSubscribeConfig>>({})
  const [defaultConfigsLoaded, setDefaultConfigsLoaded] = useState(false)
  const [providers, setProviders] = useState<DiscoveryProviderStatus[]>([])
  const [tgChannels, setTgChannels] = useState<TGSourceChannelItem[]>([])
  const [rulesOpen, setRulesOpen] = useState(false)
  const [defaultsOpen, setDefaultsOpen] = useState(false)
  const [defaultsForm, setDefaultsForm] = useState<SubFormState>(() => makeEmptySubForm(defaultStorageId))
  const [openingDefaults, setOpeningDefaults] = useState(false)
  const defaultsLoadingRef = useRef(false)
  const mountedRef = useRef(true)

  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
    }
  }, [])

  const loadMeta = useCallback(async () => {
    const [rg, dc, pv, ch] = await Promise.all([
      api.listFilterRuleGroups().catch(() => null),
      api.getDefaultSubscribeConfigs().catch(() => null),
      api.listDiscoveryProviders().catch(() => null),
      api.listTGChannels(false).catch(() => null),
    ])
    if (!mountedRef.current) return
    if (rg) setRuleGroups(rg.groups || [])
    if (dc) {
      setDefaultConfigs(dc)
      setDefaultConfigsLoaded(true)
    }
    if (pv) setProviders(pv || [])
    if (ch) setTgChannels(ch || [])
    if (!rg || !dc) {
      toast.warning('部分订阅配置读取失败，请稍后重试')
    }
  }, [])

  useEffect(() => {
    void loadMeta()
  }, [loadMeta])

  const openDefaults = async () => {
    if (defaultsLoadingRef.current) return
    defaultsLoadingRef.current = true
    setOpeningDefaults(true)
    try {
      const latest = await api.getDefaultSubscribeConfigs()
      if (!mountedRef.current) return
      const merged = latest || {}
      setDefaultConfigs(merged)
      setDefaultConfigsLoaded(true)
      setDefaultsForm(applyDefaultConfigToForm(makeEmptySubForm(defaultStorageId), merged['tv'], 'tv'))
      setDefaultsOpen(true)
    } catch (e: any) {
      if (mountedRef.current) toast.error(`加载默认规则失败：${e.message}`)
    } finally {
      defaultsLoadingRef.current = false
      if (mountedRef.current) setOpeningDefaults(false)
    }
  }

  const handleSaveDefaults = async (cfgs: Record<string, DefaultSubscribeConfig>) => {
    try {
      const saved = await api.saveDefaultSubscribeConfigs(cfgs, true)
      if (!mountedRef.current) return
      setDefaultConfigs(saved || cfgs)
      toast.success('已保存全部默认规则')
    } catch (e: any) {
      if (mountedRef.current) toast.error(e.message)
      throw e
    }
  }

  const jumpToPlugin = () => {
    setPluginCategory('source')
    setRoute('plugins')
  }

  return (
    <div className="space-y-4">
      <SettingsPageHeader
        title="订阅与搜索"
        desc="管理画质优先级规则组与默认订阅模板。"
        action={
          <KButton variant="ghost" size="sm" onClick={() => jumpToPlugin()}>
            搜索站点插件 <IconChevronRight className="h-3.5 w-3.5" />
          </KButton>
        }
      />

      {/* Rule Groups & Defaults */}
      <SettingsCard>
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
            <KButton variant="outline" size="sm" disabled={openingDefaults} onClick={() => void openDefaults()}>
              <IconSliders className="h-3.5 w-3.5" /> {openingDefaults ? '加载中...' : '默认规则'}
            </KButton>
          </div>
        </div>
      </SettingsCard>

      <RuleGroupDialog
        open={rulesOpen}
        onOpenChange={setRulesOpen}
        defaultConfigs={defaultConfigs}
        onChanged={groups => {
          setRuleGroups(groups)
          const validIds = new Set(groups.map(g => g.id))
          setDefaultsForm(f => {
            const nextIds = f.filterGroupIds.filter(id => validIds.has(id))
            return nextIds.length === f.filterGroupIds.length ? f : { ...f, filterGroupIds: nextIds }
          })
        }}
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
        saving={false}
        onSave={async () => {}}
        onOpenRuleGroups={() => setRulesOpen(true)}
        defaultStorageId={defaultStorageId}
        defaultConfigs={defaultConfigs}
        defaultConfigsLoaded={defaultConfigsLoaded}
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
