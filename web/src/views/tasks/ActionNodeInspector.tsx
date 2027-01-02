import { IconTrash } from '@/components/icons/AppIcons'
import {
  STRM_MODE_INFO,
  type ModuleDef,
  type TaskItem,
  type TaskModuleType,
  type WorkflowEndpoint,
  type WorkflowNode,
} from '@/data/store'
import {
  KButton,
  KCheckbox,
  KInput,
  KPathInput,
  KSelect,
  KSwitch,
  KTabs,
  SwitchRow,
} from '@/components/kit/KitPrimitives'
import { cn } from '@/lib/utils'
import { NodeIcon, hasUpstreamOutput } from './workflowUtils'

export interface ActionNodeInspectorProps {
  node: WorkflowNode
  nodeIdx: number
  wfNodes: WorkflowNode[]
  storageOpts: Array<{ value: string; label: string }>
  tasks: TaskItem[]
  serverNames: string[]
  defStorageId: string
  defOf: (type: TaskModuleType) => ModuleDef
  buildStrmPreview: (cfg: Record<string, any>) => string
  onUpdateNode: (nodeId: string, updater: (n: WorkflowNode) => WorkflowNode) => void
  onRemoveNode: (nodeId: string) => void
  onGoSettings: (tab?: string) => void
}

export function ActionNodeInspector({
  node,
  nodeIdx,
  wfNodes,
  storageOpts,
  tasks,
  serverNames,
  defStorageId,
  defOf,
  buildStrmPreview,
  onUpdateNode,
  onRemoveNode,
  onGoSettings,
}: ActionNodeInspectorProps) {
  const nDef = defOf(node.type)
  const updateCfg = (patch: Record<string, any>) =>
    onUpdateNode(node.id, n => ({ ...n, config: { ...n.config, ...patch } }))

  const renderEndpointEditor = (which: 'input' | 'output', allowPrev: boolean, label: string) => {
    const ep: WorkflowEndpoint = (which === 'input' ? node.input : node.output) || {
      mode: allowPrev && nodeIdx > 0 ? 'prev' : 'explicit',
      storageId: defStorageId,
      path: '/',
    }
    const setEp = (next: WorkflowEndpoint) => onUpdateNode(node.id, n => ({ ...n, [which]: next }))

    return (
      <div className="space-y-2 rounded-xl border border-border bg-subtle/45 p-3">
        <div className="flex items-center justify-between gap-2">
          <span className="text-[12px] font-semibold text-foreground">{label}</span>
          {allowPrev && (nodeIdx > 0 || (ep.mode === 'prev' && !hasUpstreamOutput(wfNodes, nodeIdx))) && (
            <div className="flex rounded-lg border border-border bg-card p-0.5 text-[11.5px]">
              {nodeIdx > 0 && (
                <button
                  type="button"
                  onClick={() => setEp({ mode: 'prev' })}
                  className={cn('rounded-md px-2 py-0.5 font-medium transition-colors', ep.mode === 'prev' ? 'bg-primary-soft primary-text' : 'text-muted-foreground')}
                >
                  承接上步
                </button>
              )}
              <button
                type="button"
                onClick={() => setEp({ mode: 'explicit', storageId: ep.storageId || defStorageId, path: ep.path || '/' })}
                className={cn('rounded-md px-2 py-0.5 font-medium transition-colors', ep.mode !== 'prev' ? 'bg-primary-soft primary-text' : 'text-muted-foreground')}
              >
                指定目录
              </button>
            </div>
          )}
        </div>
        {ep.mode === 'prev' && allowPrev && hasUpstreamOutput(wfNodes, nodeIdx) ? (
          <div className="text-[12px] text-muted-foreground">
            {(() => {
              const prevActive = wfNodes.slice(0, nodeIdx).reverse().find(n => n.enabled && n.type !== 'media_refresh')
              return prevActive
                ? `自动使用上一步「${defOf(prevActive.type).name}」的输出目录`
                : '前面暂无已启用且含输出的步骤，请切换为「指定目录」'
            })()}
          </div>
        ) : ep.mode === 'prev' && allowPrev ? (
          <div className="rounded-lg border border-[hsl(var(--warning)/0.4)] bg-[hsl(var(--warning-soft))] px-2.5 py-2 text-[12px] warning-text">
            前面暂无已启用且含输出的步骤，请切换为「指定目录」
          </div>
        ) : (
          <div className="space-y-2">
            <KSelect
              aria-label={which === 'input' ? '选择输入存储' : '选择输出存储'}
              value={ep.storageId || defStorageId}
              onValueChange={v => setEp({ mode: 'explicit', storageId: v, path: ep.path || '/' })}
              options={storageOpts}
              footerAction={{
                label: '+ 管理存储...',
                onClick: () => onGoSettings('storage'),
              }}
            />
            <KPathInput
              className="font-mono text-[12px]"
              value={ep.path || ''}
              onChange={v => setEp({ mode: 'explicit', storageId: ep.storageId || defStorageId, path: v })}
              storageId={ep.storageId || defStorageId}
              scene={which === 'input' ? 'task_src' : 'task_dst'}
              extraHints={tasks
                .filter(t => (which === 'input' ? t.srcStorage === (ep.storageId || defStorageId) : t.dstStorage === (ep.storageId || defStorageId)))
                .flatMap(t => (which === 'input' ? [t.srcPath] : [t.dstPath]))
                .filter(Boolean)}
              placeholder="/目录路径"
            />
          </div>
        )}
      </div>
    )
  }

  return (
    <div className="space-y-4">
      <div className="flex items-start justify-between gap-2 border-b border-border/70 pb-3">
        <div className="flex min-w-0 items-start gap-2.5">
          <span className="grid h-9 w-9 shrink-0 place-items-center rounded-lg border border-border bg-subtle text-foreground/80">
            <NodeIcon type={node.type} className="h-5 w-5" />
          </span>
          <div className="min-w-0">
            <div className="flex items-center gap-2">
              <span className="rounded bg-muted px-1.5 py-0.5 text-[11px] font-medium text-muted-foreground num">步骤 {nodeIdx + 1}</span>
              <span className="truncate text-[14.5px] font-semibold text-foreground">{nDef.name}</span>
            </div>
            <p className="mt-0.5 text-[12px] text-muted-foreground">{nDef.desc}</p>
          </div>
        </div>
        <div className="flex items-center gap-1">
          <KSwitch aria-label={`启用或停用步骤 ${nDef.name}`} checked={node.enabled} onCheckedChange={v => onUpdateNode(node.id, n => ({ ...n, enabled: v }))} />
          <KButton variant="ghost" size="icon" aria-label={`删除步骤 ${nDef.name}`} className="destructive-text" title="删除步骤" onClick={() => onRemoveNode(node.id)}>
            <IconTrash className="h-4 w-4" />
          </KButton>
        </div>
      </div>

      {node.type === 'file_sync' && (
        <>
          {renderEndpointEditor('input', true, '输入来源')}
          {renderEndpointEditor('output', false, '输出目标')}
        </>
      )}
      {node.type === 'strm_gen' && (
        <>
          {renderEndpointEditor('input', true, '扫描源目录')}
          {renderEndpointEditor('output', false, 'STRM 输出目录')}
        </>
      )}
      {node.type === 'metadata_scrape' && (
        <>
          {renderEndpointEditor('input', true, '识别目标目录')}
          {renderEndpointEditor('output', true, 'NFO 与海报保存位置')}
        </>
      )}
      {(node.type === 'metadata_complete' || node.type === 'metadata_zh') && (
        renderEndpointEditor('input', true, '处理目录（原地补全/汉化）')
      )}

      {node.type === 'file_sync' && (
        <div className="space-y-3">
          <div className="grid grid-cols-2 gap-2.5">
            <div className="space-y-1">
              <label className="text-[12px] text-muted-foreground">同步方式</label>
              <KSelect
                aria-label="同步方式"
                value={node.config.writeMode || 'copy'}
                onValueChange={v => updateCfg({ writeMode: v })}
                options={[
                  { value: 'copy', label: '复制文件' },
                  { value: 'hardlink', label: '硬链接' },
                  { value: 'symlink', label: '软链接' },
                ]}
              />
            </div>
            <div className="space-y-1">
              <label className="text-[12px] text-muted-foreground">并发线程（1–8）</label>
              <KInput
                type="number"
                min={1}
                max={8}
                className="num"
                value={node.config.threads ?? 2}
                onChange={e => {
                  const raw = e.target.value
                  if (raw === '') {
                    updateCfg({ threads: '' })
                    return
                  }
                  const parsed = Number(raw)
                  updateCfg({ threads: Number.isFinite(parsed) ? parsed : '' })
                }}
                onBlur={() => {
                  const raw = node.config.threads
                  const clamped = raw === '' || raw === undefined ? 2 : Math.max(1, Math.min(8, Math.round(Number(raw) || 2)))
                  updateCfg({ threads: clamped })
                }}
              />
            </div>
          </div>
          <div className="rounded-xl border border-border bg-card px-3.5 py-1">
            <SwitchRow title="目标缺失时同步" checked={node.config.ifMissing !== false} onCheckedChange={v => updateCfg({ ifMissing: v })} />
            <SwitchRow title="大小不同时覆盖" checked={node.config.ifSizeDiff !== false} onCheckedChange={v => updateCfg({ ifSizeDiff: v })} />
            <SwitchRow title="源文件更新时覆盖" checked={node.config.ifNewer !== false} onCheckedChange={v => updateCfg({ ifNewer: v })} />
            <SwitchRow title="强制覆盖全部" checked={Boolean(node.config.forceOverwrite)} onCheckedChange={v => updateCfg({ forceOverwrite: v })} />
            <SwitchRow title="慢速单线程模式" desc="强制并发为 1，降低网盘风控" checked={Boolean(node.config.slowMode)} onCheckedChange={v => updateCfg({ slowMode: v })} />
          </div>
        </div>
      )}

      {node.type === 'strm_gen' && (
        <div className="space-y-3">
          <div className="grid grid-cols-2 gap-2">
            {(['fileid', 'path', 'direct', 'custom'] as const).map(fk => {
              const info = STRM_MODE_INFO[fk]
              const selected = (node.config.format || 'fileid') === fk
              return (
                <button
                  key={fk}
                  type="button"
                  onClick={() => updateCfg({ format: fk })}
                  className={cn(
                    'rounded-xl border p-2.5 text-left transition-colors',
                    selected ? 'border-primary bg-primary-soft/60' : 'border-border bg-card hover:bg-subtle',
                  )}
                >
                  <div className={cn('text-[12.5px] font-semibold', selected ? 'primary-text' : 'text-foreground')}>{info.short}</div>
                  <p className="mt-0.5 line-clamp-2 text-[11px] text-muted-foreground">{info.desc}</p>
                </button>
              )
            })}
          </div>
          {(node.config.format || 'fileid') === 'custom' && (
            <KInput className="font-mono text-[12px]" placeholder="https://media.example.com" value={node.config.customBase || ''} onChange={e => updateCfg({ customBase: e.target.value })} />
          )}
          {((node.config.format || 'fileid') === 'fileid' || (node.config.format || 'fileid') === 'path') && (
            <KInput className="font-mono text-[12px]" placeholder="可选：覆盖 STRM 代理地址" value={node.config.overrideServer || ''} onChange={e => updateCfg({ overrideServer: e.target.value })} />
          )}
          <div className="break-all rounded-lg border border-border bg-subtle px-3 py-2 font-mono text-[11px] text-foreground/80">
            {buildStrmPreview(node.config)}
          </div>
          <div className="grid grid-cols-2 gap-2">
            <KTabs
              fullWidth
              layoutId={`wfs-um-${node.id}`}
              value={node.config.updateMode || 'incremental'}
              onValueChange={v => updateCfg({ updateMode: v })}
              items={[
                { value: 'incremental', label: '增量' },
                { value: 'sync', label: '同步' },
              ]}
            />
            <KTabs
              fullWidth
              layoutId={`wfs-st-${node.id}`}
              value={node.config.structure || 'tree'}
              onValueChange={v => updateCfg({ structure: v })}
              items={[
                { value: 'tree', label: '原目录' },
                { value: 'flat', label: '平铺' },
              ]}
            />
          </div>
          <div className="rounded-xl border border-border bg-card px-3.5 py-1">
            <SwitchRow title="目录时间检查" checked={node.config.dirTimeCheck !== false} onCheckedChange={v => updateCfg({ dirTimeCheck: v })} />
            <SwitchRow title="URL 编码" checked={node.config.urlEncode !== false} onCheckedChange={v => updateCfg({ urlEncode: v })} />
            <SwitchRow title="BDMV 原盘合并" checked={node.config.bdmvMerge !== false} onCheckedChange={v => updateCfg({ bdmvMerge: v })} />
            <SwitchRow title="保留本地刮削资产" checked={node.config.keepLocalAsset !== false} onCheckedChange={v => updateCfg({ keepLocalAsset: v })} />
            <SwitchRow title="内容对比自愈" desc="域名或路径变动时自动更新已有 STRM" checked={Boolean(node.config.compareContent)} onCheckedChange={v => updateCfg({ compareContent: v })} />
            <SwitchRow title="保留源视频修改时间" desc="保持媒体库「最近添加」排序准确" checked={Boolean(node.config.preserveMtime)} onCheckedChange={v => updateCfg({ preserveMtime: v })} />
            <SwitchRow title="覆盖已有 STRM" checked={Boolean(node.config.overwrite)} onCheckedChange={v => updateCfg({ overwrite: v })} />
          </div>
        </div>
      )}

      {node.type === 'metadata_scrape' && (
        <div className="space-y-3">
          <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
            <KSelect
              aria-label="刮削元数据来源"
              value={node.config.source || 'tmdb'}
              onValueChange={v => updateCfg({ source: v })}
              options={[
                { value: 'tmdb', label: 'TMDB' },
                { value: 'bangumi', label: 'Bangumi' },
                { value: 'hybrid', label: 'TMDB + Bangumi 联合' },
              ]}
            />
            <KSelect
              aria-label="刮削语言"
              value={node.config.lang || 'zh-CN'}
              onValueChange={v => updateCfg({ lang: v })}
              options={[
                { value: 'zh-CN', label: '简体中文' },
                { value: 'zh-TW', label: '繁体中文' },
                { value: 'ja-JP', label: '日文' },
                { value: 'en-US', label: '英文' },
              ]}
            />
          </div>
          <KSelect
            aria-label="图片画质"
            value={node.config.imageQuality || 'original'}
            onValueChange={v => updateCfg({ imageQuality: v })}
            options={[
              { value: 'original', label: '图片画质：原图' },
              { value: 'balanced', label: '图片画质：均衡省空间' },
            ]}
          />
          <div className="rounded-xl border border-border bg-card px-3.5 py-1">
            <SwitchRow title="写入 NFO 文件" checked={node.config.writeNfo !== false} onCheckedChange={v => updateCfg({ writeNfo: v })} />
            <SwitchRow title="下载海报" checked={node.config.downloadPoster !== false} onCheckedChange={v => updateCfg({ downloadPoster: v })} />
            <SwitchRow title="下载背景图" checked={node.config.downloadFanart !== false} onCheckedChange={v => updateCfg({ downloadFanart: v })} />
            <SwitchRow title="下载透明 Logo" checked={node.config.downloadClearlogo !== false} onCheckedChange={v => updateCfg({ downloadClearlogo: v })} />
            <SwitchRow title="下载季海报" checked={node.config.downloadSeasonPoster !== false} onCheckedChange={v => updateCfg({ downloadSeasonPoster: v })} />
            <SwitchRow title="下载单集剧照" checked={node.config.downloadEpisodeThumb !== false} onCheckedChange={v => updateCfg({ downloadEpisodeThumb: v })} />
            <SwitchRow title="保留已有刮削不覆盖" checked={node.config.keepExisting !== false} onCheckedChange={v => updateCfg({ keepExisting: v })} />
            <SwitchRow title="启用 AI 智能刮削" desc="需在「设置 → AI 设置」配置接口与密钥" checked={Boolean(node.config.aiScrape)} onCheckedChange={v => updateCfg({ aiScrape: v })} />
          </div>
          <div className="rounded-lg border border-border bg-subtle px-3 py-2 text-[12px] text-muted-foreground">
            TMDB / Bangumi / Fanart.tv 密钥与代理请在「插件 → 元数据站点」配置，刮削策略请在「设置 → 元数据」管理，AI 接口请在「设置 → AI 设置」配置。
          </div>
        </div>
      )}

      {node.type === 'metadata_complete' && (
        <div className="space-y-3">
          <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
            <KSelect
              aria-label="补全元数据来源"
              value={node.config.source || 'tmdb'}
              onValueChange={v => updateCfg({ source: v })}
              options={[
                { value: 'tmdb', label: 'TMDB' },
                { value: 'bangumi', label: 'Bangumi' },
                { value: 'hybrid', label: 'TMDB + Bangumi 联合' },
              ]}
            />
            <KSelect
              aria-label="补全语言"
              value={node.config.lang || 'zh-CN'}
              onValueChange={v => updateCfg({ lang: v })}
              options={[
                { value: 'zh-CN', label: '简体中文' },
                { value: 'zh-TW', label: '繁体中文' },
                { value: 'ja-JP', label: '日文' },
                { value: 'en-US', label: '英文' },
              ]}
            />
          </div>
          <div className="rounded-xl border border-border bg-card px-3.5 py-1">
            <SwitchRow title="仅补缺 NFO 文件" checked={node.config.fillNfo !== false} onCheckedChange={v => updateCfg({ fillNfo: v })} />
            <SwitchRow title="仅补缺海报" checked={node.config.fillPoster !== false} onCheckedChange={v => updateCfg({ fillPoster: v })} />
            <SwitchRow title="仅补缺背景图" checked={Boolean(node.config.fillFanart)} onCheckedChange={v => updateCfg({ fillFanart: v })} />
            <SwitchRow title="仅补缺透明 Logo" checked={node.config.fillClearlogo !== false} onCheckedChange={v => updateCfg({ fillClearlogo: v })} />
            <SwitchRow title="仅补缺季海报" checked={node.config.fillSeasonPoster !== false} onCheckedChange={v => updateCfg({ fillSeasonPoster: v })} />
            <SwitchRow title="仅补缺单集剧照" checked={node.config.fillEpisodeThumb !== false} onCheckedChange={v => updateCfg({ fillEpisodeThumb: v })} />
            <SwitchRow title="补齐占位标题与空简介" checked={node.config.fillMissingFields !== false} onCheckedChange={v => updateCfg({ fillMissingFields: v })} />
          </div>
        </div>
      )}

      {node.type === 'metadata_zh' && (
        <div className="space-y-3">
          <KSelect aria-label="汉化目标语言" value={node.config.lang || 'zh-CN'} onValueChange={v => updateCfg({ lang: v })} options={[{ value: 'zh-CN', label: '简体中文' }, { value: 'zh-TW', label: '繁体中文' }]} />
          <div className="rounded-xl border border-border bg-card px-3.5 py-1">
            <SwitchRow title="汉化影片与单集标题" checked={node.config.translateTitle !== false} onCheckedChange={v => updateCfg({ translateTitle: v })} />
            <SwitchRow title="汉化剧情简介" checked={node.config.translatePlot !== false} onCheckedChange={v => updateCfg({ translatePlot: v })} />
            <SwitchRow title="汉化英文类型标签" checked={node.config.translateGenre !== false} onCheckedChange={v => updateCfg({ translateGenre: v })} />
            <SwitchRow title="汉化宣传标语" checked={node.config.translateTagline !== false} onCheckedChange={v => updateCfg({ translateTagline: v })} />
            <SwitchRow title="仅处理外文条目" checked={node.config.onlyNonChinese !== false} onCheckedChange={v => updateCfg({ onlyNonChinese: v })} />
            <SwitchRow title="番剧缺中文时自动使用 Bangumi 补充" checked={node.config.fallbackBangumi !== false} onCheckedChange={v => updateCfg({ fallbackBangumi: v })} />
            <SwitchRow title="启用 AI 辅助翻译" desc="需在「设置 → AI 设置」配置接口与密钥" checked={Boolean(node.config.aiFallback)} onCheckedChange={v => updateCfg({ aiFallback: v })} />
          </div>
        </div>
      )}

      {node.type === 'media_refresh' && (
        <div className="space-y-3">
          {(() => {
            const allServers = Array.from(new Set([...serverNames, ...(Array.isArray(node.config.servers) ? node.config.servers : [])]))
            if (allServers.length === 0) {
              return (
                <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-border bg-subtle px-3.5 py-3 text-[12.5px] text-muted-foreground">
                  <span>暂未配置媒体服务器</span>
                  <KButton variant="outline" size="sm" onClick={() => onGoSettings('servers')}>
                    前往配置媒体服务器
                  </KButton>
                </div>
              )
            }
            return (
              <div className="grid grid-cols-2 gap-2">
                {allServers.map(srv => {
                  const list: string[] = Array.isArray(node.config.servers) ? node.config.servers : []
                  const checked = list.includes(srv)
                  return (
                    <label key={srv} className="flex h-9 cursor-pointer items-center gap-2 rounded-lg border border-border bg-card px-3 text-[12.5px]">
                      <KCheckbox
                        checked={checked}
                        onCheckedChange={() => updateCfg({ servers: checked ? list.filter(x => x !== srv) : [...list, srv] })}
                      />
                      <span className="truncate">{srv}</span>
                    </label>
                  )
                })}
              </div>
            )
          })()}
          <KTabs
            fullWidth
            layoutId={`wfr-m-${node.id}`}
            value={node.config.mode || 'targeted'}
            onValueChange={v => updateCfg({ mode: v })}
            items={[
              { value: 'targeted', label: '定向目录' },
              { value: 'library', label: '刷新全库' },
            ]}
          />
          <div className="rounded-xl border border-border bg-card px-3.5 py-1">
            <SwitchRow
              title="仅在有变更时刷新"
              desc="本轮无新增、修改或删除时跳过空刷媒体库"
              checked={node.config.onlyOnChange !== false}
              onCheckedChange={v => updateCfg({ onlyOnChange: v })}
            />
          </div>
        </div>
      )}
    </div>
  )
}
