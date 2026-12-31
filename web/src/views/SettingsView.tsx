import React, { useState } from 'react'
import {
  IconArchive,
  IconBell,
  IconLink,
  IconMonitorPlay,
  IconPlug,
  IconProxy,
  IconRadar,
  IconScrape,
  IconSliders,
  IconSparkles,
  IconStorage,
  IconStrm,
} from '@/components/icons/AppIcons'
import { toast } from 'sonner'
import { useApp } from '@/data/store'
import { cn } from '@/lib/utils'
import { ConfirmModal, StatusText } from '@/components/kit/KitPrimitives'
import { SubSettingsPanel } from './subscriptions/SubSettingsPanel'
import { WebhookSettingsPanel } from './settings/WebhookSettingsPanel'
import { MetadataSettingsPanel } from './settings/MetadataSettingsPanel'
import { AISettingsPanel } from './settings/AISettingsPanel'
import { StorageSettingsPanel } from './settings/StorageSettingsPanel'
import { DefaultPolicyPanel } from './settings/DefaultPolicyPanel'
import { MediaWarpSettingsPanel } from './settings/MediaWarpSettingsPanel'
import { MediaServersPanel } from './settings/MediaServersPanel'
import { McpSettingsPanel } from './settings/McpSettingsPanel'
import { GeneralSettingsPanel, NotifySettingsPanel } from './settings/GeneralNotifyPanels'
import { BackupSettingsPanel } from './settings/BackupSettingsPanel'
import {
  SEGMENT_LABEL,
  SEGMENT_TAB,
  type AutoSaveSegment,
  type AutoSaveState,
  type SettingsAutoSaveCoordinator,
} from './settings/settingsAutoSaveTypes'
import { useAbsorbedPlugins } from './settings/useAbsorbedPlugins'
import { useMediaWarpDraft } from './settings/useMediaWarpDraft'
import { useSystemSettingsDraft } from './settings/useSystemSettingsDraft'

const SUB_TAB_GROUPS = [
  {
    label: '媒体与存储',
    items: [
      { id: 'storage', label: '存储管理', Icon: IconStorage },
      { id: 'strm', label: '默认策略', Icon: IconStrm },
      { id: 'metadata', label: '元数据', Icon: IconScrape },
      { id: 'playback', label: 'STRM 与反代', Icon: IconProxy },
      { id: 'servers', label: '媒体服务器', Icon: IconMonitorPlay },
    ],
  },
  {
    label: '自动化',
    items: [
      { id: 'ai', label: 'AI 设置', Icon: IconSparkles },
      { id: 'subscription', label: '订阅与搜索', Icon: IconRadar },
      { id: 'webhook', label: 'Webhook', Icon: IconLink },
      { id: 'mcp', label: 'MCP', Icon: IconPlug },
    ],
  },
  {
    label: '系统',
    items: [
      { id: 'general', label: '常规', Icon: IconSliders },
      { id: 'notify', label: '消息通知', Icon: IconBell },
      { id: 'backup', label: '安全与备份', Icon: IconArchive },
    ],
  },
]

const SUB_TABS = SUB_TAB_GROUPS.flatMap(g => g.items)

export function SettingsView() {
  const {
    settingsTab,
    setSettingsTab,
    storages,
    mediaWarp,
    setMediaWarp,
    setMediaWarpStats,
    hasAdminPass,
    setHasAdminPass,
    hasNotifyTgToken,
    setHasNotifyTgToken,
    bootstrapped,
    sampleUrl: serverSampleUrl,
    setSampleUrl: setServerSampleUrl,
    systemSettings,
    setSystemSettings,
    schedulerRunning,
    setSchedulerRunning,
    extensions,
    setExtensions,
  } = useApp()

  const [confirmState, setConfirmState] = useState<null | {
    title: string
    desc: string
    confirmText: string
    action: () => void | boolean | Promise<void | boolean>
  }>(null)
  const [autoSaveState, setAutoSaveState] = useState<AutoSaveState>({ status: 'idle', label: '' })
  const [segmentErrors, setSegmentErrors] = useState<Partial<Record<AutoSaveSegment, string>>>({})

  const storagesRef = React.useRef(storages)
  storagesRef.current = storages
  const bootstrappedRef = React.useRef(bootstrapped)
  bootstrappedRef.current = bootstrapped
  const mountedRef = React.useRef(true)
  React.useEffect(() => {
    mountedRef.current = true
    return () => { mountedRef.current = false }
  }, [])
  const inFlightCountRef = React.useRef(0)
  const saveQueueRef = React.useRef<Promise<unknown>>(Promise.resolve())
  const segmentErrorsRef = React.useRef<Partial<Record<AutoSaveSegment, string>>>({})
  const pendingSegmentsRef = React.useRef<Set<AutoSaveSegment>>(new Set())

  const clearSegmentError = (segment: AutoSaveSegment) => {
    if (!segmentErrorsRef.current[segment]) return
    const next = { ...segmentErrorsRef.current }
    delete next[segment]
    segmentErrorsRef.current = next
    if (mountedRef.current) setSegmentErrors(next)
  }

  const setSegmentError = (segment: AutoSaveSegment, msg: string) => {
    const next = { ...segmentErrorsRef.current, [segment]: msg }
    segmentErrorsRef.current = next
    if (mountedRef.current) {
      setSegmentErrors(next)
      setAutoSaveState({ status: 'error', label: `${SEGMENT_LABEL[segment]}：${msg}` })
    }
    toast.error(msg, { id: 'settings-autosave-err', duration: 4000 })
  }

  const setSegmentPending = (segment: AutoSaveSegment, msg: string) => {
    clearSegmentError(segment)
    pendingSegmentsRef.current.delete(segment)
    pendingSegmentsRef.current.add(segment)
    if (mountedRef.current) setAutoSaveState({ status: 'pending', label: msg })
    toast.info(msg, { id: 'settings-autosave', duration: 3500 })
  }

  const finishNoop = (segment: AutoSaveSegment) => {
    const hadPending = pendingSegmentsRef.current.delete(segment)
    const hadErr = Boolean(segmentErrorsRef.current[segment])
    if (!hadErr && !hadPending) return
    if (hadErr) clearSegmentError(segment)
    const remaining = Object.keys(segmentErrorsRef.current)
    if (mountedRef.current && inFlightCountRef.current === 0) {
      setAutoSaveState(
        remaining.length > 0
          ? { status: 'error', label: `${SEGMENT_LABEL[remaining[0] as AutoSaveSegment]}：${segmentErrorsRef.current[remaining[0] as AutoSaveSegment]}` }
          : pendingSegmentsRef.current.size > 0
            ? { status: 'pending', label: `${SEGMENT_LABEL[[...pendingSegmentsRef.current][0]]}：待补全配置` }
            : { status: 'idle', label: '' },
      )
    }
  }

  const coordinator: SettingsAutoSaveCoordinator = {
    bootstrapped,
    mountedRef,
    inFlightCountRef,
    saveQueueRef,
    segmentErrorsRef,
    pendingSegmentsRef,
    setAutoSaveState,
    clearSegmentError,
    setSegmentError,
    setSegmentPending,
    finishNoop,
  }

  const absorbed = useAbsorbedPlugins({ extensions, setExtensions, coordinator })
  const mw = useMediaWarpDraft({
    mediaWarp,
    setMediaWarp,
    setMediaWarpStats,
    serverSampleUrl,
    setServerSampleUrl,
    storagesRef,
    autoSaveStatus: autoSaveState.status,
    coordinator,
  })
  const sys = useSystemSettingsDraft({
    systemSettings,
    setSystemSettings,
    schedulerRunning,
    setSchedulerRunning,
    hasAdminPass,
    setHasAdminPass,
    setHasNotifyTgToken,
    coordinator,
  })

  const errorTabs: Record<string, boolean> = {}
  for (const seg of Object.keys(segmentErrors) as AutoSaveSegment[]) {
    if (segmentErrors[seg]) errorTabs[SEGMENT_TAB[seg]] = true
  }

  const triggerAutoSave = (segment: AutoSaveSegment) => {
    const run = async () => {
      if (!bootstrappedRef.current) return
      if (segment === 'mw_gateway' || segment === 'mw_proxy' || segment === 'mw_cache') {
        await mw.commitMwSegment(segment)
        return
      }
      if (
        segment === 'policy' ||
        segment === 'proxy' ||
        segment === 'general' ||
        segment === 'sub_notify' ||
        segment === 'webhook' ||
        segment === 'auth'
      ) {
        await sys.commitSysSegment(segment)
      }
    }
    saveQueueRef.current = saveQueueRef.current.then(run, run)
  }

  return (
    <div className="space-y-5">
      <div
        data-settings-autosave-status={autoSaveState.status}
        className="flex flex-wrap items-center justify-between gap-2"
      >
        <h1 className="text-[20px] font-semibold tracking-[-0.015em] text-foreground">设置</h1>
        {(autoSaveState.status === 'saving' || autoSaveState.status === 'pending' || autoSaveState.status === 'error') && (
          <div className="max-w-[calc(100vw-88px)] truncate text-[12.5px] sm:max-w-[460px]">
            {autoSaveState.status === 'saving' ? (
              <StatusText tone="primary" pulse>{autoSaveState.label}</StatusText>
            ) : autoSaveState.status === 'pending' ? (
              <StatusText tone="warning">{autoSaveState.label}</StatusText>
            ) : (
              <StatusText tone="danger">{autoSaveState.label}</StatusText>
            )}
          </div>
        )}
      </div>

      <div className="grid grid-cols-1 gap-6 md:grid-cols-[180px_minmax(0,1fr)]">
        <div className="relative md:static">
          <nav aria-label="设置导航" className="flex gap-1 overflow-x-auto pb-1 pr-6 md:hidden">
            {SUB_TABS.map(({ id, label, Icon }) => {
              const active = settingsTab === id
              const hasErr = Boolean(errorTabs[id])
              return (
                <button
                  key={id}
                  type="button"
                  aria-current={active ? 'page' : undefined}
                  onClick={() => setSettingsTab(id)}
                  className={cn(
                    'flex h-9 shrink-0 items-center gap-2 rounded-[10px] px-3 text-[13px] font-medium transition-colors',
                    active
                      ? 'bg-card text-foreground shadow-[0_1px_2px_rgba(15,23,42,0.06)] ring-1 ring-border/75'
                      : 'text-muted-foreground hover:bg-card/60 hover:text-foreground',
                  )}
                >
                  <Icon className={cn('h-4 w-4 shrink-0', active && 'primary-text')} />
                  <span>{label}</span>
                  {hasErr && <span className="h-1.5 w-1.5 shrink-0 rounded-full bg-[hsl(var(--destructive))]" aria-label="存在配置错误" />}
                </button>
              )
            })}
          </nav>
          <nav aria-label="设置导航" className="hidden space-y-5 md:sticky md:top-[84px] md:block md:self-start">
            {SUB_TAB_GROUPS.map(group => (
              <div key={group.label} className="space-y-1">
                <div className="px-2.5 pb-1 text-[12px] font-medium text-muted-foreground/75">{group.label}</div>
                <div className="space-y-0.5">
                  {group.items.map(({ id, label, Icon }) => {
                    const active = settingsTab === id
                    const hasErr = Boolean(errorTabs[id])
                    return (
                      <button
                        key={id}
                        type="button"
                        aria-current={active ? 'page' : undefined}
                        onClick={() => setSettingsTab(id)}
                        className={cn(
                          'flex h-9 w-full items-center gap-2.5 rounded-[10px] px-2.5 text-[13.5px] font-medium transition-all',
                          active
                            ? 'bg-card text-foreground shadow-[0_1px_2px_rgba(15,23,42,0.06)] ring-1 ring-border/75'
                            : 'text-muted-foreground hover:bg-card/60 hover:text-foreground',
                        )}
                      >
                        <Icon className={cn('h-4 w-4 shrink-0', active && 'primary-text')} />
                        <span className="min-w-0 flex-1 truncate text-left">{label}</span>
                        {hasErr && <span className="h-1.5 w-1.5 shrink-0 rounded-full bg-[hsl(var(--destructive))]" aria-label="存在配置错误" />}
                      </button>
                    )
                  })}
                </div>
              </div>
            ))}
          </nav>
          <div className="pointer-events-none absolute inset-y-0 right-0 w-8 bg-gradient-to-l from-[hsl(var(--background))] to-transparent md:hidden" />
        </div>

        <div className="min-w-0">
          {settingsTab === 'storage' && <StorageSettingsPanel onConfirm={setConfirmState} />}

          {settingsTab === 'strm' && (
            <DefaultPolicyPanel
              draft={sys.policyDraftView}
              onPatch={sys.patchPolicyDraft}
              onSave={() => triggerAutoSave('policy')}
              extDelayEnabled={absorbed.extDelayEnabled}
              setExtDelayEnabled={absorbed.setExtDelayEnabled}
              extDelayMinMs={absorbed.extDelayMinMs}
              setExtDelayMinMs={absorbed.setExtDelayMinMs}
              extDelayMaxMs={absorbed.extDelayMaxMs}
              setExtDelayMaxMs={absorbed.setExtDelayMaxMs}
              extScanEnabled={absorbed.extScanEnabled}
              setExtScanEnabled={absorbed.setExtScanEnabled}
              extScanMediaExts={absorbed.extScanMediaExts}
              setExtScanMediaExts={absorbed.setExtScanMediaExts}
              extScanCopyExts={absorbed.extScanCopyExts}
              setExtScanCopyExts={absorbed.setExtScanCopyExts}
              extScanMinMB={absorbed.extScanMinMB}
              setExtScanMinMB={absorbed.setExtScanMinMB}
              extScanMaxMB={absorbed.extScanMaxMB}
              setExtScanMaxMB={absorbed.setExtScanMaxMB}
              extScanIgnoreRegex={absorbed.extScanIgnoreRegex}
              setExtScanIgnoreRegex={absorbed.setExtScanIgnoreRegex}
              saveAbsorbedPlugin={absorbed.saveAbsorbedPlugin}
            />
          )}

          {settingsTab === 'metadata' && <MetadataSettingsPanel />}

          {settingsTab === 'ai' && <AISettingsPanel />}

          {settingsTab === 'playback' && (
            <MediaWarpSettingsPanel
              mwDraft={mw.mwDraft}
              detectedOrigin={mw.detectedOrigin}
              sampleUrl={mw.sampleUrl}
              clientFilterText={mw.clientFilterText}
              imgMemDraft={mw.imgMemDraft}
              imgDiskDraft={mw.imgDiskDraft}
              subMemDraft={mw.subMemDraft}
              subDiskDraft={mw.subDiskDraft}
              assStyleText={mw.assStyleText}
              patchMwLive={mw.patchMwLive}
              setClientFilterLive={mw.setClientFilterLive}
              setCacheTextLive={mw.setCacheTextLive}
              triggerAutoSave={triggerAutoSave}
              onConfirm={setConfirmState}
            />
          )}

          {settingsTab === 'servers' && (
            <MediaServersPanel
              extFnosEnabled={absorbed.extFnosEnabled}
              setExtFnosEnabled={absorbed.setExtFnosEnabled}
              extFnosDebounce={absorbed.extFnosDebounce}
              setExtFnosDebounce={absorbed.setExtFnosDebounce}
              extFnosHost={absorbed.extFnosHost}
              setExtFnosHost={absorbed.setExtFnosHost}
              extFnosToken={absorbed.extFnosToken}
              setExtFnosToken={absorbed.setExtFnosToken}
              hasRedactedFnosHost={absorbed.hasRedactedFnosHost}
              onClearRedactedFnosHost={absorbed.clearRedactedFnosHost}
              saveAbsorbedPlugin={absorbed.saveAbsorbedPlugin}
              onConfirm={setConfirmState}
            />
          )}

          {settingsTab === 'mcp' && <McpSettingsPanel onConfirm={setConfirmState} />}

          {settingsTab === 'general' && (
            <GeneralSettingsPanel
              generalDraft={sys.generalDraftView}
              proxyDraft={sys.proxyDraftView}
              hasRedactedProxy={sys.hasRedactedProxy}
              onPatchGeneral={sys.patchGeneralDraft}
              onSaveGeneral={() => triggerAutoSave('general')}
              onPatchProxy={sys.patchProxyDraft}
              onSaveProxy={() => triggerAutoSave('proxy')}
            />
          )}

          {settingsTab === 'notify' && (
            <NotifySettingsPanel
              draft={sys.subNotifyDraftView}
              hasNotifyTgToken={hasNotifyTgToken}
              hasRedactedWebhook={sys.hasRedactedWebhook}
              hasRedactedMuse={sys.hasRedactedMuse}
              onClearRedactedField={field => { void sys.clearRedactedNotifyField(field) }}
              onPatch={sys.patchNotifyDraft}
              onSave={() => triggerAutoSave('sub_notify')}
            />
          )}

          {settingsTab === 'subscription' && <SubSettingsPanel />}

          {settingsTab === 'webhook' && (
            <WebhookSettingsPanel
              draft={sys.webhookDraft}
              onChange={(patch, opts) => {
                sys.patchWebhookDraft(patch)
                if (opts?.commit) triggerAutoSave('webhook')
              }}
              onBlurSave={() => triggerAutoSave('webhook')}
            />
          )}

          {settingsTab === 'backup' && (
            <BackupSettingsPanel
              authEnabled={sys.authEnabled}
              adminPassDraft={sys.adminPassDraft}
              onAuthChange={(patch, commit) => {
                sys.patchAuthDraft(patch)
                if (commit) triggerAutoSave('auth')
              }}
              onAuthBlurSave={() => triggerAutoSave('auth')}
              onConfirm={setConfirmState}
            />
          )}
        </div>
      </div>

      <ConfirmModal
        open={Boolean(confirmState)}
        title={confirmState?.title || ''}
        desc={confirmState?.desc || ''}
        confirmText={confirmState?.confirmText}
        danger
        onCancel={() => setConfirmState(null)}
        onConfirm={async () => {
          const res = await confirmState?.action()
          if (!mountedRef.current) return
          if (res !== false) setConfirmState(null)
        }}
      />
    </div>
  )
}
