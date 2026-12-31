import { ACTION_NODE_TYPES, MODULE_CATALOG } from './moduleCatalog'
import type {
  RunRecord,
  TaskItem,
  TaskModule,
  TaskModuleType,
  TaskStep,
  WorkflowEndpoint,
  WorkflowModifier,
  WorkflowNode,
  WorkflowSpec,
} from './types'

export function sortStoragesLocalFirst<T extends { type: string }>(list: T[]): T[] {
  return [...list].sort((a, b) => (a.type === 'local' ? 0 : 1) - (b.type === 'local' ? 0 : 1))
}

function synthesizeModulesFromLegacy(steps: TaskStep[], backup: any, strm: any, metadata: any, refresh: any): TaskModule[] {
  const mods: TaskModule[] = []
  const push = (type: TaskModuleType, config: Record<string, any>) => {
    mods.push({ id: `mod_${type}_${mods.length + 1}`, type, enabled: true, order: mods.length, config })
  }
  if (steps.includes('backup')) push('file_sync', { ...backup })
  if (steps.includes('strm')) {
    push('strm_gen', {
      format: strm.format || 'fileid',
      customBase: strm.customBase || '',
      overrideServer: strm.overrideServer || '',
      structure: strm.structure || 'tree',
      updateMode: strm.updateMode || (strm.syncDeleteCloud ? 'sync' : 'incremental'),
      dirTimeCheck: strm.dirTimeCheck !== false,
      urlEncode: strm.urlEncode !== false,
      bdmvMerge: strm.bdmvMerge !== false,
      overwrite: Boolean(strm.overwrite),
      keepLocalAsset: Boolean(strm.keepLocalAsset ?? strm.keepLocal ?? true),
      compareContent: Boolean(strm.compareContent),
      preserveMtime: Boolean(strm.preserveMtime),
    })
    if (strm.sub || strm.img || strm.nfo || strm.other) {
      push('sidecar_sync', { sub: Boolean(strm.sub), img: Boolean(strm.img), nfo: Boolean(strm.nfo), other: Boolean(strm.other), overwrite: Boolean(strm.overwrite) })
    }
  }
  if (steps.includes('metadata')) push('metadata_scrape', { ...metadata })
  if (steps.includes('refresh')) push('media_refresh', { ...refresh })
  if (steps.includes('backup') && backup?.cleanEnabled) {
    push('source_cleanup', {
      cleanDays: backup.cleanDays ?? 7,
      cleanBase: backup.cleanBase || 'synced',
      removeEmptyParent: backup.removeEmptyParent !== false,
      maxParentDepth: backup.maxParentDepth ?? 2,
      forceRemoveNonEmpty: Boolean(backup.forceRemoveNonEmpty),
    })
  }
  return mods
}

export function normalizeWorkflowFromTask(raw: Partial<TaskItem>): WorkflowSpec {
  if (raw.workflow && Array.isArray(raw.workflow.nodes) && raw.workflow.nodes.length > 0) {
    const nodeIdPool = new Set<string>()
    for (const n of raw.workflow.nodes) {
      if (typeof n.id === 'string' && n.id.trim()) nodeIdPool.add(n.id.trim())
    }
    const allocUniqueId = (base: string, pool: Set<string>) => {
      let cand = base
      let suffix = 2
      while (pool.has(cand)) cand = `${base}_${suffix++}`
      pool.add(cand)
      return cand
    }
    const usedNodeIds = new Set<string>()
    return {
      version: 2,
      nodes: raw.workflow.nodes.map((n, i) => {
        const def = MODULE_CATALOG.find(c => c.type === n.type)
        const rawNid = typeof n.id === 'string' ? n.id.trim() : ''
        const nid = rawNid && !usedNodeIds.has(rawNid)
          ? (usedNodeIds.add(rawNid), rawNid)
          : allocUniqueId(`node_${n.type}_${i + 1}`, nodeIdPool)
        usedNodeIds.add(nid)
        const modIdPool = new Set<string>()
        if (Array.isArray(n.modifiers)) {
          for (const m of n.modifiers) {
            if (typeof m.id === 'string' && m.id.trim()) modIdPool.add(m.id.trim())
          }
        }
        const usedModIds = new Set<string>()
        return {
          id: nid,
          type: n.type,
          enabled: n.enabled !== false,
          input: n.input ? { ...n.input } : undefined,
          output: n.output ? { ...n.output } : undefined,
          config: { ...(def?.defaultConfig || {}), ...(n.config || {}) },
          modifiers: Array.isArray(n.modifiers)
            ? n.modifiers.map((m, j) => {
                const mdef = MODULE_CATALOG.find(c => c.type === m.type)
                const rawMid = typeof m.id === 'string' ? m.id.trim() : ''
                const mid = rawMid && !usedModIds.has(rawMid)
                  ? (usedModIds.add(rawMid), rawMid)
                  : allocUniqueId(`mod_${m.type}_${i + 1}_${j + 1}`, modIdPool)
                usedModIds.add(mid)
                return {
                  id: mid,
                  type: m.type,
                  enabled: m.enabled !== false,
                  config: { ...(mdef?.defaultConfig || {}), ...(m.config || {}) },
                }
              })
            : [],
        }
      }),
    }
  }
  const mods = Array.isArray(raw.modules) ? raw.modules : []
  const actions = mods.filter(m => ACTION_NODE_TYPES.includes(m.type))
  const extras = mods.filter(m => !ACTION_NODE_TYPES.includes(m.type))
  const hasBackup = actions.some(a => a.enabled && a.type === 'file_sync')
  const hasStrm = actions.some(a => a.enabled && a.type === 'strm_gen')
  const nodes: WorkflowNode[] = []
  let firstSync = -1
  let firstStrm = -1
  actions.forEach((a, i) => {
    const def = MODULE_CATALOG.find(c => c.type === a.type)
    const node: WorkflowNode = {
      id: a.id || `node_${a.type}_${i + 1}`,
      type: a.type,
      enabled: a.enabled !== false,
      config: { ...(def?.defaultConfig || {}), ...(a.config || {}) },
      modifiers: [],
    }
    if (a.type === 'file_sync') {
      node.input = { mode: 'explicit', storageId: raw.srcStorage || 'local-default', path: raw.srcPath || '/' }
      node.output = hasStrm && raw.midStorage
        ? { mode: 'explicit', storageId: raw.midStorage, path: raw.midPath || '/' }
        : { mode: 'explicit', storageId: raw.dstStorage || 'local-default', path: raw.dstPath || '/' }
      if (firstSync < 0) firstSync = nodes.length
    } else if (a.type === 'strm_gen') {
      node.input = hasBackup && firstSync >= 0
        ? { mode: 'prev' }
        : { mode: 'explicit', storageId: raw.srcStorage || 'local-default', path: raw.srcPath || '/' }
      node.output = { mode: 'explicit', storageId: raw.dstStorage || 'local-default', path: raw.dstPath || '/' }
      if (firstStrm < 0) firstStrm = nodes.length
    } else if (a.type === 'metadata_scrape') {
      node.input = nodes.length > 0 ? { mode: 'prev' } : { mode: 'explicit', storageId: raw.srcStorage || 'local-default', path: raw.srcPath || '/' }
      node.output = { mode: 'explicit', storageId: raw.dstStorage || 'local-default', path: raw.dstPath || '/' }
    } else if (a.type === 'metadata_complete' || a.type === 'metadata_zh') {
      node.input = nodes.length > 0 ? { mode: 'prev' } : { mode: 'explicit', storageId: raw.dstStorage || 'local-default', path: raw.dstPath || '/' }
      node.output = { mode: 'prev' }
    } else if (a.type === 'media_refresh') {
      node.input = { mode: 'prev' }
    }
    nodes.push(node)
  })
  extras.forEach((ex, j) => {
    const mdef = MODULE_CATALOG.find(c => c.type === ex.type)
    const mod: WorkflowModifier = {
      id: ex.id || `mod_${ex.type}_${j + 1}`,
      type: ex.type,
      enabled: ex.enabled !== false,
      config: { ...(mdef?.defaultConfig || {}), ...(ex.config || {}) },
    }
    if (ex.type === 'source_cleanup' && firstSync >= 0) nodes[firstSync].modifiers!.push(mod)
    else if (['sidecar_sync', 'cover_extract', 'strm_rename', 'strm_rewrite', 'iso_compat'].includes(ex.type) && firstStrm >= 0) nodes[firstStrm].modifiers!.push(mod)
    else if (firstStrm >= 0) nodes[firstStrm].modifiers!.push(mod)
    else if (firstSync >= 0) nodes[firstSync].modifiers!.push(mod)
  })
  return { version: 2, nodes }
}

export function projectTaskFromWorkflow(base: TaskItem, wf: WorkflowSpec): TaskItem {
  const flatMods: TaskModule[] = []
  const stepsSet = new Set<TaskStep>()
  let firstIn: WorkflowEndpoint | undefined
  let lastOut: WorkflowEndpoint | undefined
  let midOut: WorkflowEndpoint | undefined
  const hasBackup = wf.nodes.some(n => n.enabled && n.type === 'file_sync')
  const hasStrm = wf.nodes.some(n => n.enabled && n.type === 'strm_gen')
  let nextBackup = { ...base.backup }
  let nextStrm = { ...base.strm }
  let nextMetadata = { ...base.metadata }
  let nextRefresh = { ...base.refresh }
  for (const n of wf.nodes) {
    if (n.enabled) {
      if (!firstIn && n.input?.mode === 'explicit' && n.input.storageId) firstIn = n.input
      if (n.output?.mode === 'explicit' && n.output.storageId) {
        lastOut = n.output
        if (hasBackup && hasStrm && n.type === 'file_sync' && !midOut) midOut = n.output
      }
      if (n.type === 'file_sync') {
        stepsSet.add('backup')
        nextBackup = { ...nextBackup, ...(n.config || {}) }
      } else if (n.type === 'strm_gen') {
        stepsSet.add('strm')
        nextStrm = { ...nextStrm, ...(n.config || {}) }
      } else if (n.type === 'metadata_scrape' || n.type === 'metadata_complete' || n.type === 'metadata_zh') {
        stepsSet.add('metadata')
        if (n.type === 'metadata_scrape') {
          nextMetadata = { ...nextMetadata, ...(n.config || {}) }
        }
      } else if (n.type === 'media_refresh') {
        stepsSet.add('refresh')
        nextRefresh = { ...nextRefresh, mode: n.config.mode || 'targeted', servers: Array.isArray(n.config.servers) ? n.config.servers : [] }
      }
    }
    flatMods.push({ id: n.id, type: n.type, enabled: n.enabled, order: flatMods.length, config: { ...n.config } })
    for (const m of n.modifiers || []) {
      flatMods.push({ id: m.id, type: m.type, enabled: m.enabled, order: flatMods.length, config: { ...m.config } })
    }
  }
  const steps: TaskStep[] = (['backup', 'strm', 'metadata', 'refresh'] as TaskStep[]).filter(s => stepsSet.has(s))
  return {
    ...base,
    workflow: { version: 2, nodes: wf.nodes },
    modules: flatMods,
    steps: steps.length ? steps : ['strm'],
    srcStorage: firstIn?.storageId || base.srcStorage,
    srcPath: firstIn?.path ?? base.srcPath,
    midStorage: midOut?.storageId || '',
    midPath: midOut?.path || '',
    dstStorage: lastOut?.storageId || firstIn?.storageId || base.dstStorage,
    dstPath: lastOut?.path ?? firstIn?.path ?? base.dstPath,
    backup: nextBackup,
    strm: nextStrm,
    metadata: nextMetadata,
    refresh: nextRefresh,
    mediaServer: stepsSet.has('refresh') ? (nextRefresh.servers[0] || '') : '',
  }
}

export function hydrateTasksFromRuns(tasks: TaskItem[], runs: RunRecord[]): TaskItem[] {
  if (!runs.length) return tasks
  const latestByTask = new Map<string, RunRecord>()
  for (const r of runs) {
    if (!r?.taskId || r.status === 'running' || r.status === 'queued') continue
    if (!latestByTask.has(r.taskId)) {
      latestByTask.set(r.taskId, r)
    }
  }
  return tasks.map(t => {
    if (t.status === 'running' || t.status === 'queued') return t
    if (t.done !== 0 || t.total !== 0) return t
    const latest = latestByTask.get(t.id)
    if (!latest) return t
    const ok = latest.ok ?? 0
    const skip = latest.skip ?? 0
    const fail = latest.fail ?? 0
    const sum = ok + skip + fail
    return {
      ...t,
      ok,
      skip,
      fail,
      done: sum,
      total: sum,
      progress: sum > 0 ? 100 : (t.status === 'idle' ? 100 : t.progress),
    }
  })
}

export function mergeRuntimeTaskStats(fresh: TaskItem, prev?: TaskItem): TaskItem {
  if (!prev) return fresh
  if (
    fresh.status === 'running' &&
    prev.status === 'running' &&
    fresh.done === 0 &&
    fresh.total === 0 &&
    fresh.ok === 0 &&
    fresh.skip === 0 &&
    fresh.fail === 0 &&
    (!fresh.lastRun || fresh.lastRun === prev.lastRun)
  ) {
    return {
      ...fresh,
      progress: prev.progress,
      done: prev.done,
      total: prev.total,
      ok: prev.ok,
      skip: prev.skip,
      fail: prev.fail,
      speed: prev.speed,
      currentFile: prev.currentFile,
      activeStep: prev.activeStep,
    }
  }
  if (
    fresh.status !== 'running' &&
    fresh.ok === 0 &&
    fresh.skip === 0 &&
    fresh.fail === 0 &&
    (prev.ok > 0 || prev.skip > 0 || prev.fail > 0) &&
    Boolean(fresh.lastRun) &&
    fresh.lastRun === prev.lastRun
  ) {
    const sum = prev.ok + prev.skip + prev.fail
    return {
      ...fresh,
      ok: prev.ok,
      skip: prev.skip,
      fail: prev.fail,
      done: sum,
      total: sum,
      progress: sum > 0 ? 100 : fresh.progress,
      lastRun: fresh.lastRun || prev.lastRun,
      ...(fresh.enabled === false ? { activeStep: undefined, speed: '' } : {}),
    }
  }
  return fresh.enabled === false ? { ...fresh, activeStep: undefined, speed: '' } : fresh
}

export function normalizePipeline(raw: any): TaskItem {
  const def = makeDefaultTask()
  const mergedStrm = { ...def.strm, ...(raw?.strm || {}) }
  if (!mergedStrm.updateMode) {
    mergedStrm.updateMode = mergedStrm.syncDeleteCloud ? 'sync' : 'incremental'
  }
  const mergedBackup = { ...def.backup, ...(raw?.backup || {}) }
  const mergedMeta = { ...def.metadata, ...(raw?.metadata || {}) }
  const mergedRefresh = { ...def.refresh, ...(raw?.refresh || {}), servers: Array.isArray(raw?.refresh?.servers) ? raw.refresh.servers : [] }
  const steps: TaskStep[] = Array.isArray(raw?.steps) && raw.steps.length ? raw.steps : def.steps
  const modules: TaskModule[] = Array.isArray(raw?.modules) && raw.modules.length
    ? [...raw.modules]
        .sort((a: any, b: any) => (a.order ?? 0) - (b.order ?? 0))
        .map((m: any, i: number) => {
          const defMod = MODULE_CATALOG.find(c => c.type === m.type)
          return {
            id: m.id || `mod_${m.type}_${i + 1}`,
            type: m.type,
            enabled: m.enabled !== false,
            order: i,
            config: { ...(defMod?.defaultConfig || {}), ...(m.config || {}) },
          }
        })
    : synthesizeModulesFromLegacy(steps, mergedBackup, mergedStrm, mergedMeta, mergedRefresh)

  const wf = normalizeWorkflowFromTask({ ...raw, modules, steps, srcStorage: raw?.srcStorage || def.srcStorage, srcPath: raw?.srcPath ?? def.srcPath, midStorage: raw?.midStorage || '', midPath: raw?.midPath || '', dstStorage: raw?.dstStorage || def.dstStorage, dstPath: raw?.dstPath ?? def.dstPath })

  return {
    ...def,
    ...raw,
    steps,
    modules,
    workflow: wf,
    pluginOverrides: raw?.pluginOverrides || {},
    progress: typeof raw?.progress === 'number' ? raw.progress : raw?.status === 'idle' ? 100 : 0,
    done: typeof raw?.done === 'number' ? raw.done : 0,
    total: typeof raw?.total === 'number' ? raw.total : 0,
    ok: typeof raw?.ok === 'number' ? raw.ok : 0,
    skip: typeof raw?.skip === 'number' ? raw.skip : 0,
    fail: typeof raw?.fail === 'number' ? raw.fail : 0,
    speed: raw?.speed || '',
    currentFile: raw?.currentFile || '',
    backup: mergedBackup,
    strm: mergedStrm,
    metadata: mergedMeta,
    refresh: mergedRefresh,
    filter: {
      ...def.filter,
      ...(raw?.filter || {}),
      exts: Array.isArray(raw?.filter?.exts) ? raw.filter.exts : [],
      skipKeywords: Array.isArray(raw?.filter?.skipKeywords) ? raw.filter.skipKeywords : [],
    },
    safety: { ...def.safety, ...(raw?.safety || {}) },
  }
}

export function makeDefaultTask(preset?: { name: string; srcStorage: string; srcPath: string }, defaultStorageId?: string): TaskItem {
  const baseSt = preset?.srcStorage || defaultStorageId || 'local-default'
  const dstSt = defaultStorageId || 'local-default'
  return {
    id: 't_' + Date.now(),
    name: preset?.name || '',
    steps: ['strm', 'refresh'],
    modules: [
      { id: 'mod_strm_gen_1', type: 'strm_gen', enabled: true, order: 0, config: { format: 'fileid', structure: 'tree', updateMode: 'incremental', dirTimeCheck: true, urlEncode: true, bdmvMerge: true, overwrite: false, keepLocalAsset: true, compareContent: false, preserveMtime: false } },
      { id: 'mod_sidecar_sync_2', type: 'sidecar_sync', enabled: true, order: 1, config: { sub: true, img: true, nfo: true, other: false, overwrite: false } },
      { id: 'mod_media_refresh_3', type: 'media_refresh', enabled: true, order: 2, config: { mode: 'targeted', servers: [], onlyOnChange: true } },
    ],
    pluginOverrides: {},
    enabled: true,
    status: 'idle',
    scheduleMode: 'cron',
    scheduleText: '每天 03:17',
    cronExpr: '17 3 * * *',
    srcStorage: baseSt,
    srcPath: preset?.srcPath || '/媒体下载/新片',
    midStorage: dstSt,
    midPath: '/影视库/新片',
    dstStorage: dstSt,
    dstPath: '/strm/新片',
    mediaServer: '',
    progress: 0,
    done: 0,
    total: 0,
    ok: 0,
    skip: 0,
    fail: 0,
    speed: '',
    currentFile: '',
    lastRun: '从未运行',
    nextRun: '明天 03:17',
    mountCheck: true,
    mountFile: '.mount_ok',
    backup: { writeMode: 'copy', ifMissing: true, ifSizeDiff: true, ifNewer: true, forceOverwrite: false, slowMode: false, threads: 2, cleanEnabled: false, cleanDays: 7, cleanBase: 'synced', removeEmptyParent: true, maxParentDepth: 2, forceRemoveNonEmpty: false },
    strm: { overrideServer: '', format: 'fileid', customBase: '', structure: 'tree', updateMode: 'incremental', dirTimeCheck: true, urlEncode: true, bdmvMerge: true, overwrite: false, compareContent: false, preserveMtime: false, sub: true, img: true, nfo: true, other: false, keepLocal: true, keepLocalAsset: true, syncDeleteCloud: false, syncDeleteLocal: false },
    metadata: { source: 'tmdb', lang: 'zh-CN', writeNfo: true, downloadPoster: true, keepExisting: true },
    refresh: { servers: [], mode: 'targeted' },
    filter: { override: false, minSize: '', minUnit: 'MB', maxSize: '', maxUnit: 'GB', extMode: 'all', exts: [], ignoreRegex: '', skipKeywords: [], scanConc: 0, subConc: 0, delayMs: 0, jitter: true },
    safety: { override: false, blockOnError: true, blockFlatConflict: true, maxDeletePct: 0, minFileCount: 0, graceRuns: 0 },
  }
}
