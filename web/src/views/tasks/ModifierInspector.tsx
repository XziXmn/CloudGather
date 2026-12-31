import { IconArrowLeft, IconTrash } from '@/components/icons/AppIcons'
import {
  STRM_RENAME_PRESETS,
  previewStrmRename,
  type ModuleDef,
  type StorageConn,
  type TaskModuleType,
  type WorkflowModifier,
  type WorkflowNode,
} from '@/data/store'
import {
  KButton,
  KCombobox,
  KInput,
  KSelect,
  KSwitch,
  KTabs,
  SwitchRow,
} from '@/components/kit/KitPrimitives'
import { NodeIcon, resolveNodeSourceStorageId } from './workflowUtils'

const SAMPLE_TV = '[高清组] 龙门镖局.Longmen.Express.2013.S01E01.2160p.WEB-DL.H265.mkv'
const SAMPLE_MV = '沙丘2.Dune.Part.Two.2024.2160p.REMUX.mkv'
const SAMPLE_EN_TV = 'Breaking.Bad.S01E01.2160p.NF.WEB-DL.DDP5.1.H265.mkv'
const SAMPLE_EN_MV = 'The.Lord.of.the.Rings.The.Fellowship.of.the.Ring.2001.2160p.UHD.BluRay.mkv'

export function StrmRenamePreviewBox({
  pvCfg,
  autoCloud,
  customSample,
  onCustomSampleChange,
  borderless = false,
}: {
  pvCfg: { pattern: string; cloudLabel: string; maxTitleLen: string | number; stripEnglishAlias: boolean }
  autoCloud: string
  customSample: string
  onCustomSampleChange: (v: string) => void
  borderless?: boolean
}) {
  return (
    <div className={borderless ? 'space-y-1.5 text-[12px]' : 'space-y-1.5 rounded-lg border border-border bg-subtle px-3 py-2.5 text-[12px]'}>
      <div className="flex items-start justify-between gap-2">
        <span className="shrink-0 text-muted-foreground">中文剧集</span>
        <code className="break-all text-right font-mono text-foreground">{previewStrmRename(SAMPLE_TV, pvCfg, autoCloud)}</code>
      </div>
      <div className="flex items-start justify-between gap-2">
        <span className="shrink-0 text-muted-foreground">中文电影</span>
        <code className="break-all text-right font-mono text-foreground">{previewStrmRename(SAMPLE_MV, pvCfg, autoCloud)}</code>
      </div>
      <div className="flex items-start justify-between gap-2">
        <span className="shrink-0 text-muted-foreground">英文剧集</span>
        <code className="break-all text-right font-mono text-foreground">{previewStrmRename(SAMPLE_EN_TV, pvCfg, autoCloud)}</code>
      </div>
      <div className="flex items-start justify-between gap-2">
        <span className="shrink-0 text-muted-foreground">英文电影</span>
        <code className="break-all text-right font-mono text-foreground">{previewStrmRename(SAMPLE_EN_MV, pvCfg, autoCloud)}</code>
      </div>
      <div className="space-y-1.5 border-t border-border/60 pt-2">
        <KInput
          className="h-8 font-mono text-[11.5px]"
          value={customSample}
          onChange={e => onCustomSampleChange(e.target.value)}
          placeholder="输入任意文件名试算，如 Friends.1x01.1080p.mkv 或 Breaking.Bad.S00E01.mkv"
        />
        {customSample.trim() && (
          <div className="flex items-start justify-between gap-2">
            <span className="shrink-0 text-muted-foreground">试算结果</span>
            <code className="break-all text-right font-mono primary-text">{previewStrmRename(customSample.trim(), pvCfg, autoCloud)}</code>
          </div>
        )}
      </div>
    </div>
  )
}

export interface ModifierInspectorProps {
  node: WorkflowNode
  mod: WorkflowModifier
  wfNodes: WorkflowNode[]
  storages: StorageConn[]
  customRenameSample: string
  setCustomRenameSample: (v: string) => void
  defOf: (type: TaskModuleType) => ModuleDef
  onBackToNode: () => void
  onToggleEnabled: (enabled: boolean) => void
  onRemove: () => void
  onUpdateConfig: (patch: Record<string, any>) => void
}

export function ModifierInspector({
  node,
  mod,
  wfNodes,
  storages,
  customRenameSample,
  setCustomRenameSample,
  defOf,
  onBackToNode,
  onToggleEnabled,
  onRemove,
  onUpdateConfig,
}: ModifierInspectorProps) {
  const mDef = defOf(mod.type)

  return (
    <div className="space-y-4">
      <div className="flex items-start justify-between gap-2 border-b border-border/70 pb-3">
        <div className="min-w-0">
          <button
            type="button"
            onClick={onBackToNode}
            className="mb-1 inline-flex items-center gap-1 text-[11.5px] text-muted-foreground hover:text-foreground"
          >
            <IconArrowLeft className="h-3 w-3" /> 所属：{defOf(node.type).name}
          </button>
          <div className="flex items-center gap-2">
            <NodeIcon type={mod.type} className="h-[18px] w-[18px] primary-text" />
            <span className="text-[14.5px] font-semibold text-foreground">{mDef.name}</span>
          </div>
          <p className="mt-0.5 text-[12px] text-muted-foreground">{mDef.desc}</p>
        </div>
        <div className="flex items-center gap-1.5">
          <KSwitch
            aria-label={`启用或停用挂件 ${mDef.name}`}
            checked={mod.enabled}
            onCheckedChange={onToggleEnabled}
          />
          <KButton variant="ghost" size="icon" aria-label={`移除挂件 ${mDef.name}`} className="destructive-text" onClick={onRemove}>
            <IconTrash className="h-4 w-4" />
          </KButton>
        </div>
      </div>

      {mod.type === 'sidecar_sync' && (
        <div className="rounded-xl border border-border bg-card px-3.5 py-1">
          <SwitchRow title="下载字幕文件" desc="srt / ass / ssa / vtt" checked={mod.config.sub !== false} onCheckedChange={v => onUpdateConfig({ sub: v })} />
          <SwitchRow title="下载海报与背景图" desc="jpg / png / webp" checked={mod.config.img !== false} onCheckedChange={v => onUpdateConfig({ img: v })} />
          <SwitchRow title="下载 NFO 信息文件" checked={mod.config.nfo !== false} onCheckedChange={v => onUpdateConfig({ nfo: v })} />
          <SwitchRow title="下载其他伴随文件" checked={Boolean(mod.config.other)} onCheckedChange={v => onUpdateConfig({ other: v })} />
          <SwitchRow title="覆盖本地已有文件" checked={Boolean(mod.config.overwrite)} onCheckedChange={v => onUpdateConfig({ overwrite: v })} />
        </div>
      )}

      {mod.type === 'cover_extract' && (
        <div className="space-y-3">
          <div className="rounded-xl border border-border bg-card px-3.5 py-1">
            <SwitchRow title="优先使用网盘缩略图" checked={mod.config.preferCloudThumb !== false} onCheckedChange={v => onUpdateConfig({ preferCloudThumb: v })} />
            <SwitchRow title="无缩略图时调用 ffmpeg 截帧" checked={mod.config.ffmpegFallback !== false} onCheckedChange={v => onUpdateConfig({ ffmpegFallback: v })} />
          </div>
          {mod.config.ffmpegFallback !== false && (
            <div className="grid grid-cols-2 gap-2.5">
              <div className="space-y-1">
                <label className="text-[12px] text-muted-foreground">截取秒数</label>
                <KInput type="number" className="num" value={mod.config.sec ?? '12'} onChange={e => onUpdateConfig({ sec: e.target.value })} />
              </div>
              <div className="space-y-1">
                <label className="text-[12px] text-muted-foreground">输出宽度 (px)</label>
                <KInput type="number" className="num" value={mod.config.width ?? '640'} onChange={e => onUpdateConfig({ width: e.target.value })} />
              </div>
            </div>
          )}
          <div className="space-y-1">
            <label className="text-[12px] text-muted-foreground">文件名模板</label>
            <KInput className="font-mono text-[12px]" value={mod.config.template ?? '{name}.jpg'} onChange={e => onUpdateConfig({ template: e.target.value })} />
          </div>
          <div className="space-y-1">
            <label className="text-[12px] text-muted-foreground">自定义 User-Agent（可选，留空继承全局）</label>
            <KInput className="font-mono text-[12px]" value={mod.config.userAgent ?? ''} placeholder="留空继承全局封面插件设置" onChange={e => onUpdateConfig({ userAgent: e.target.value })} />
          </div>
        </div>
      )}

      {mod.type === 'strm_rename' && (() => {
        const ownerStId = resolveNodeSourceStorageId(wfNodes, node.id)
        const ownerSt = storages.find(s => s.id === ownerStId)
        const ownerType = (ownerSt?.type || '').toLowerCase()
        const autoCloud = ownerType.includes('123') ? '123pan' : ownerType.includes('guangya') ? '光鸭' : (ownerSt?.name || '123pan')
        const pvCfg = {
          pattern: String(mod.config.pattern ?? '{short}{(,cloud,)}.strm'),
          cloudLabel: String(mod.config.cloudLabel ?? ''),
          maxTitleLen: mod.config.maxTitleLen ?? '24',
          stripEnglishAlias: mod.config.stripEnglishAlias !== false,
        }
        return (
          <div className="space-y-3">
            <div className="space-y-1">
              <label className="text-[12px] text-muted-foreground">文件名模板</label>
              <KCombobox
                aria-label="文件名模板"
                className="font-mono text-[12px]"
                value={pvCfg.pattern}
                options={STRM_RENAME_PRESETS.map(p => ({ value: p.pattern, label: p.label, desc: p.pattern }))}
                placeholder="{short}{(,cloud,)}.strm"
                onChange={v => onUpdateConfig({ pattern: v })}
              />
            </div>
            <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
              <div className="space-y-1">
                <label className="text-[12px] text-muted-foreground">网盘标签</label>
                <KInput value={pvCfg.cloudLabel} placeholder={autoCloud} onChange={e => onUpdateConfig({ cloudLabel: e.target.value })} />
              </div>
              <div className="space-y-1">
                <label className="text-[12px] text-muted-foreground">片名最大字数（0 不截断）</label>
                <KInput type="number" min={0} max={80} className="num" value={String(pvCfg.maxTitleLen)} onChange={e => onUpdateConfig({ maxTitleLen: e.target.value })} />
              </div>
            </div>
            <div className="rounded-xl border border-border bg-card px-3.5 py-1">
              <SwitchRow title="中文片名去除附带英文译名（纯英文自动保留）" checked={pvCfg.stripEnglishAlias} onCheckedChange={v => onUpdateConfig({ stripEnglishAlias: v })} />
            </div>
            <StrmRenamePreviewBox
              pvCfg={pvCfg}
              autoCloud={autoCloud}
              customSample={customRenameSample}
              onCustomSampleChange={setCustomRenameSample}
            />
          </div>
        )
      })()}

      {mod.type === 'strm_rewrite' && (
        <div className="space-y-3">
          <div className="space-y-1">
            <label className="text-[12px] text-muted-foreground">查找内容</label>
            <KInput className="font-mono text-[12px]" value={mod.config.from || ''} placeholder="http://127.0.0.1:8086" onChange={e => onUpdateConfig({ from: e.target.value })} />
          </div>
          <div className="space-y-1">
            <label className="text-[12px] text-muted-foreground">替换为</label>
            <KInput className="font-mono text-[12px]" value={mod.config.to || ''} placeholder="https://play.example.com" onChange={e => onUpdateConfig({ to: e.target.value })} />
          </div>
          <SwitchRow title="启用正则表达式" checked={Boolean(mod.config.regex)} onCheckedChange={v => onUpdateConfig({ regex: v })} />
        </div>
      )}

      {mod.type === 'iso_compat' && (
        <div className="space-y-3">
          <div className="space-y-1">
            <label className="text-[12px] text-muted-foreground">ISO 输出后缀</label>
            <KInput className="font-mono text-[12px]" value={mod.config.suffix ?? '.iso.strm'} onChange={e => onUpdateConfig({ suffix: e.target.value })} />
          </div>
          <SwitchRow title="路径内嵌签名（兼容 Infuse）" checked={mod.config.stripSignQuery !== false} onCheckedChange={v => onUpdateConfig({ stripSignQuery: v })} />
        </div>
      )}

      {mod.type === 'filename_fix' && (
        <div className="space-y-3">
          <div className="space-y-1">
            <label className="text-[12px] text-muted-foreground">非法字符替换为（留空则直接移除）</label>
            <KInput placeholder="留空删除，例如：_" value={mod.config.replace ?? '_'} onChange={e => onUpdateConfig({ replace: e.target.value })} />
          </div>
          <div className="rounded-xl border border-border bg-card px-3.5 py-1">
            <SwitchRow title="自动去除首尾空格" checked={mod.config.trim !== false} onCheckedChange={v => onUpdateConfig({ trim: v })} />
            <SwitchRow title="超长文件名截断（230 字节内）" checked={mod.config.compatTruncate !== false} onCheckedChange={v => onUpdateConfig({ compatTruncate: v })} />
          </div>
        </div>
      )}

      {mod.type === 'keyword_filter' && (
        <div className="space-y-3">
          <KTabs
            fullWidth
            layoutId={`kw-${mod.id}`}
            value={mod.config.mode || 'exclude'}
            onValueChange={v => onUpdateConfig({ mode: v })}
            items={[
              { value: 'exclude', label: '排除匹配项' },
              { value: 'include', label: '仅保留匹配项' },
            ]}
          />
          <KInput value={mod.config.words || ''} placeholder="预告片, 花絮, Sample" onChange={e => onUpdateConfig({ words: e.target.value })} />
          <SwitchRow title="启用正则匹配" checked={Boolean(mod.config.useRegex)} onCheckedChange={v => onUpdateConfig({ useRegex: v })} />
        </div>
      )}

      {mod.type === 'rate_limit' && (
        <div className="grid grid-cols-2 gap-2.5">
          <div className="space-y-1">
            <label className="text-[12px] text-muted-foreground">最小延时 ms</label>
            <KInput type="number" className="num" value={mod.config.minMs ?? '180'} onChange={e => onUpdateConfig({ minMs: e.target.value })} />
          </div>
          <div className="space-y-1">
            <label className="text-[12px] text-muted-foreground">最大延时 ms</label>
            <KInput type="number" className="num" value={mod.config.maxMs ?? '420'} onChange={e => onUpdateConfig({ maxMs: e.target.value })} />
          </div>
        </div>
      )}

      {mod.type === 'source_cleanup' && (
        <div className="space-y-3">
          <div className="grid grid-cols-2 gap-2.5">
            <div className="space-y-1">
              <label className="text-[12px] text-muted-foreground">等待天数</label>
              <KInput
                type="number"
                min={0}
                className="num"
                value={mod.config.cleanDays ?? 7}
                onChange={e => onUpdateConfig({ cleanDays: e.target.value === '' ? '' : Number(e.target.value) })}
                onBlur={e => {
                  const n = Number(e.target.value)
                  onUpdateConfig({ cleanDays: e.target.value.trim() === '' || !Number.isFinite(n) || n < 0 ? 7 : Math.round(n) })
                }}
              />
            </div>
            {mod.config.removeEmptyParent !== false && (
              <div className="space-y-1">
                <label className="text-[12px] text-muted-foreground">空目录深度</label>
                <KInput
                  type="number"
                  min={0}
                  max={6}
                  className="num"
                  value={mod.config.maxParentDepth ?? 2}
                  onChange={e => onUpdateConfig({ maxParentDepth: e.target.value === '' ? '' : Number(e.target.value) })}
                  onBlur={e => {
                    const n = Number(e.target.value)
                    onUpdateConfig({ maxParentDepth: e.target.value.trim() === '' || !Number.isFinite(n) ? 2 : Math.max(0, Math.min(6, Math.round(n))) })
                  }}
                />
              </div>
            )}
          </div>
          <KSelect
            aria-label="清理时间基准"
            value={mod.config.cleanBase || 'synced'}
            onValueChange={v => onUpdateConfig({ cleanBase: v })}
            options={[
              { value: 'synced', label: '同步完成时间' },
              { value: 'created', label: '文件创建时间' },
            ]}
          />
          <SwitchRow borderless title="顺便删除已空的上级文件夹" checked={mod.config.removeEmptyParent !== false} onCheckedChange={v => onUpdateConfig({ removeEmptyParent: v })} />
          {mod.config.removeEmptyParent !== false && (
            <SwitchRow borderless title="清理仅含附属文件的父目录" desc="绝不删除含视频文件的目录" checked={Boolean(mod.config.forceRemoveNonEmpty)} onCheckedChange={v => onUpdateConfig({ forceRemoveNonEmpty: v })} />
          )}
        </div>
      )}
    </div>
  )
}
