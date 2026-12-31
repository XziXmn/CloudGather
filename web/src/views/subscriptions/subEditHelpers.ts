import type { DefaultSubscribeConfig } from '@/lib/api'
import type { StorageConn } from '@/data/store'
import {
  applyDefaultConfigToForm,
  isBuiltinMediaType,
  makeEmptySubForm,
  type SubFormState,
} from './constants'

export const FIELD_CLS = 'h-10 rounded-xl'
export const MAX_CUSTOM_MEDIA_TYPES = 20
const CUSTOM_KEY_RE = /^custom_[a-z0-9][a-z0-9_-]{0,39}$/
export const DOT_DOT_SEG_RE = /(^|[\\/])\.\.([\\/]|$)/

const DEFAULT_TEMPLATE_KEYS: Array<keyof SubFormState> = [
  'primaryStorageId',
  'primaryDstPath',
  'secondaryStorageId',
  'secondaryDstPath',
  'routingPolicy',
  'linkedPipelineId',
  'autoMode',
  'zhOnly',
  'minQuality',
  'minSeeds',
  'quality',
  'resolution',
  'effect',
  'includeRegex',
  'excludeRegex',
  'filterGroupIds',
  'customWords',
  'sourceSites',
  'searchIntervalHours',
  'allowUpgrade',
  'bestVersionFull',
]

export interface CustomMediaTypeEntry {
  key: string
  label: string
}

export function extractCustomTypes(cfgs: Record<string, DefaultSubscribeConfig>): CustomMediaTypeEntry[] {
  return Object.keys(cfgs || {})
    .filter(k => !isBuiltinMediaType(k) && CUSTOM_KEY_RE.test(k))
    .sort()
    .map(k => ({ key: k, label: cfgs[k]?.label?.trim() || k }))
}

export function withFallbackOption(
  options: Array<{ value: string; label: string }>,
  current: string,
  customPrefix = '自定义',
): Array<{ value: string; label: string }> {
  const mapped = options.map(o => ({ value: o.value || '__all__', label: o.label }))
  if (current && !options.some(o => o.value === current)) {
    mapped.push({ value: current, label: `${customPrefix}：${current}` })
  }
  return mapped
}

export function formToDefaultConfig(
  mt: string,
  f: SubFormState,
  cloudStorages: StorageConn[],
  customTypes: CustomMediaTypeEntry[],
): DefaultSubscribeConfig {
  const customEntry = customTypes.find(x => x.key === mt)
  return {
    ...(!isBuiltinMediaType(mt) ? { label: (customEntry?.label || '').trim() } : {}),
    primaryStorageId: cloudStorages.some(st => st.id === f.primaryStorageId) ? f.primaryStorageId : '',
    primaryDstPath: f.primaryDstPath.trim(),
    secondaryStorageId: cloudStorages.some(st => st.id === f.secondaryStorageId) ? f.secondaryStorageId : '',
    secondaryDstPath: f.secondaryDstPath.trim(),
    routingPolicy: f.routingPolicy,
    linkedPipelineId: f.linkedPipelineId,
    autoMode: f.autoMode,
    zhOnly: f.zhOnly,
    minQuality: f.minQuality,
    minSeeds: Math.max(0, Number(f.minSeeds) || 0),
    quality: f.quality,
    resolution: f.resolution,
    effect: f.effect,
    includeRegex: f.includeRegex.trim(),
    excludeRegex: f.excludeRegex.trim(),
    filterGroupIds: f.filterGroupIds,
    customWords: f.customWords,
    sourceSites: f.sourceSites,
    searchIntervalHours: Math.max(0, Math.min(8760, Number(f.searchIntervalHours) || 0)),
    allowUpgrade: f.allowUpgrade,
    bestVersionFull: f.bestVersionFull,
  }
}

export function mergeTemplateForType(
  f: SubFormState,
  nextType: string,
  prevTpl: SubFormState | null,
  defaultConfigs: Record<string, DefaultSubscribeConfig>,
  defaultStorageId: string,
): SubFormState {
  const effectivePrev = prevTpl || applyDefaultConfigToForm(makeEmptySubForm(defaultStorageId), defaultConfigs[f.mediaType], f.mediaType)
  const nextTpl = applyDefaultConfigToForm(makeEmptySubForm(defaultStorageId), defaultConfigs[nextType], nextType)
  const copyField = <K extends keyof SubFormState>(target: SubFormState, source: SubFormState, key: K) => {
    target[key] = source[key]
  }
  const sameVal = (k: keyof SubFormState, a: unknown, b: unknown) => {
    if (k === 'filterGroupIds' || k === 'sourceSites') {
      const sa = Array.isArray(a) ? [...a].map(String).sort() : []
      const sb = Array.isArray(b) ? [...b].map(String).sort() : []
      return sa.length === sb.length && sa.every((x, i) => x === sb[i])
    }
    return JSON.stringify(a) === JSON.stringify(b)
  }
  const patched: SubFormState = { ...f, mediaType: nextType }
  for (const k of DEFAULT_TEMPLATE_KEYS) {
    if (sameVal(k, f[k], effectivePrev[k])) {
      copyField(patched, nextTpl, k)
    }
  }
  return patched
}
