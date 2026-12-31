import type { ProxyInstance } from '@/lib/api'

export type AutoSaveSegment =
  | 'policy'
  | 'proxy'
  | 'general'
  | 'sub_notify'
  | 'webhook'
  | 'auth'
  | 'mw_gateway'
  | 'mw_proxy'
  | 'mw_cache'
  | 'ext_delay'
  | 'ext_scan'
  | 'ext_fnos'

export type AutoSaveStatus = 'idle' | 'saving' | 'saved' | 'pending' | 'error'

export interface AutoSaveState {
  status: AutoSaveStatus
  label: string
  time?: string
}

export const SEGMENT_LABEL: Record<AutoSaveSegment, string> = {
  policy: '默认策略',
  proxy: '全局网络代理',
  general: '常规运行设置',
  sub_notify: '消息通知',
  webhook: 'Webhook',
  auth: '访问与安全',
  mw_gateway: 'STRM 代理',
  mw_proxy: '播放反代',
  mw_cache: '图片与字幕缓存',
  ext_delay: '请求延时',
  ext_scan: '扫描过滤',
  ext_fnos: '飞牛影视刷新',
}

export const SEGMENT_TAB: Record<AutoSaveSegment, string> = {
  policy: 'strm',
  proxy: 'general',
  general: 'general',
  sub_notify: 'notify',
  webhook: 'webhook',
  auth: 'backup',
  mw_gateway: 'playback',
  mw_proxy: 'playback',
  mw_cache: 'playback',
  ext_delay: 'strm',
  ext_scan: 'strm',
  ext_fnos: 'servers',
}

export function formatNowTime(): string {
  const d = new Date()
  const p = (n: number) => String(n).padStart(2, '0')
  return `${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`
}

export { hasRedactedValue as containsRedacted } from '@/lib/utils'

interface MediaWarpProxyConfigLike {
  proxyInstances?: ProxyInstance[]
  proxyEnabled?: boolean
  proxyUpstream?: string
  proxyBind?: string
  proxyPort?: number
}

export function normalizeProxyInstances(cfg: MediaWarpProxyConfigLike): ProxyInstance[] {
  if (Array.isArray(cfg.proxyInstances) && cfg.proxyInstances.length > 0) {
    return cfg.proxyInstances.map((pi, idx) => ({
      ...pi,
      id: pi.id || `pi_${idx + 1}`,
      bind: pi.bind || '0.0.0.0',
      port: Number(pi.port) || (8097 + idx),
    }))
  }
  if (cfg.proxyEnabled && cfg.proxyUpstream) {
    return [{
      id: 'pi_default',
      name: '默认反代实例',
      enabled: true,
      bind: cfg.proxyBind || '0.0.0.0',
      port: Number(cfg.proxyPort) || 8097,
      mediaServerId: '',
      upstream: cfg.proxyUpstream,
      serverType: 'custom',
    }]
  }
  return []
}

export interface SettingsAutoSaveCoordinator {
  bootstrapped: boolean
  mountedRef: React.MutableRefObject<boolean>
  inFlightCountRef: React.MutableRefObject<number>
  saveQueueRef: React.MutableRefObject<Promise<unknown>>
  segmentErrorsRef: React.MutableRefObject<Partial<Record<AutoSaveSegment, string>>>
  pendingSegmentsRef: React.MutableRefObject<Set<AutoSaveSegment>>
  setAutoSaveState: React.Dispatch<React.SetStateAction<AutoSaveState>>
  clearSegmentError: (segment: AutoSaveSegment) => void
  setSegmentError: (segment: AutoSaveSegment, msg: string) => void
  setSegmentPending: (segment: AutoSaveSegment, msg: string) => void
  finishNoop: (segment: AutoSaveSegment) => void
}
