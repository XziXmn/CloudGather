import { KInput, KPathInput, SwitchRow } from '@/components/kit/KitPrimitives'
import { SettingsCard, SettingsField, SettingsPageHeader } from './SettingsPrimitives'

export interface PolicyDraft {
  strmRootDir: string
  mediaExtsText: string
  mediaMinSizeMb: string
  copyExtsText: string
  urlEncodeGlobal: boolean
  defScanConc: string
  defSubConc: string
  defDelayMs: string
  defJitter: boolean
  defIgnoreRegex: string
  defBlockOnError: boolean
  defBlockFlatConflict: boolean
  defMaxDeletePct: string
  defMinFileCount: string
  defGraceRuns: string
}

export function DefaultPolicyPanel({
  draft,
  onPatch,
  onSave,
  extDelayEnabled,
  setExtDelayEnabled,
  extDelayMinMs,
  setExtDelayMinMs,
  extDelayMaxMs,
  setExtDelayMaxMs,
  extScanEnabled,
  setExtScanEnabled,
  extScanMediaExts,
  setExtScanMediaExts,
  extScanCopyExts,
  setExtScanCopyExts,
  extScanMinMB,
  setExtScanMinMB,
  extScanMaxMB,
  setExtScanMaxMB,
  extScanIgnoreRegex,
  setExtScanIgnoreRegex,
  saveAbsorbedPlugin,
}: {
  draft: PolicyDraft
  onPatch: (patch: Partial<PolicyDraft>) => void
  onSave: () => void
  extDelayEnabled: boolean
  setExtDelayEnabled: (v: boolean) => void
  extDelayMinMs: string
  setExtDelayMinMs: (v: string) => void
  extDelayMaxMs: string
  setExtDelayMaxMs: (v: string) => void
  extScanEnabled: boolean
  setExtScanEnabled: (v: boolean) => void
  extScanMediaExts: string
  setExtScanMediaExts: (v: string) => void
  extScanCopyExts: string
  setExtScanCopyExts: (v: string) => void
  extScanMinMB: string
  setExtScanMinMB: (v: string) => void
  extScanMaxMB: string
  setExtScanMaxMB: (v: string) => void
  extScanIgnoreRegex: string
  setExtScanIgnoreRegex: (v: string) => void
  saveAbsorbedPlugin: (id: 'ext_delay' | 'ext_scan' | 'ext_fnos', enabled: boolean, cfg: Record<string, any>, label: string) => void
}) {
  return (
    <div className="space-y-4">
      <SettingsPageHeader
        title="默认策略"
        desc="新建任务默认继承以下后缀、过滤、限速与防误删策略，单个任务内可按需覆盖。"
      />

      <SettingsCard title="STRM 与文件后缀">
        {!extScanEnabled && (
          <>
            <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
              <SettingsField label="视频文件后缀（逗号分隔）" htmlFor="dp-media-exts">
                <KInput
                  id="dp-media-exts"
                  className="font-mono text-[12px]"
                  value={draft.mediaExtsText}
                  onChange={e => onPatch({ mediaExtsText: e.target.value })}
                  onBlur={onSave}
                />
              </SettingsField>
              <SettingsField label="最小视频体积（MB，0 不限制）" htmlFor="dp-min-size">
                <KInput
                  id="dp-min-size"
                  type="number"
                  min={0}
                  className="num"
                  value={draft.mediaMinSizeMb}
                  onChange={e => onPatch({ mediaMinSizeMb: e.target.value })}
                  onBlur={onSave}
                />
              </SettingsField>
            </div>
            <SettingsField label="伴随文件后缀（字幕 / 海报 / NFO）" htmlFor="dp-copy-exts">
              <KInput
                id="dp-copy-exts"
                className="font-mono text-[12px]"
                value={draft.copyExtsText}
                onChange={e => onPatch({ copyExtsText: e.target.value })}
                onBlur={onSave}
              />
            </SettingsField>
          </>
        )}
        <SettingsField label="STRM 生成根目录" htmlFor="dp-strm-root">
          <KPathInput
            id="dp-strm-root"
            className="font-mono text-[12px]"
            value={draft.strmRootDir}
            onChange={v => onPatch({ strmRootDir: v })}
            onBlur={onSave}
            onCommit={v => { onPatch({ strmRootDir: v }); onSave() }}
            scene="strm_root"
            placeholder="./v2-data/strm"
          />
        </SettingsField>
        <SwitchRow
          title="URL 编码"
          desc="对中文、#、% 等特殊字符编码，提升播放器兼容性"
          checked={draft.urlEncodeGlobal}
          onCheckedChange={v => { onPatch({ urlEncodeGlobal: v }); onSave() }}
        />
      </SettingsCard>

      <SettingsCard title="扫描过滤与防风控限速" desc="统一管理新建任务的并发数、默认忽略路径与列举目录随机延时。">
        <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
          <SettingsField label="默认扫描并发" htmlFor="dp-scan-conc">
            <KInput
              id="dp-scan-conc"
              type="number"
              min={1}
              max={16}
              className="num"
              value={draft.defScanConc}
              onChange={e => onPatch({ defScanConc: e.target.value })}
              onBlur={onSave}
            />
          </SettingsField>
          <SettingsField label="默认伴随并发" htmlFor="dp-sub-conc">
            <KInput
              id="dp-sub-conc"
              type="number"
              min={1}
              max={16}
              className="num"
              value={draft.defSubConc}
              onChange={e => onPatch({ defSubConc: e.target.value })}
              onBlur={onSave}
            />
          </SettingsField>
        </div>
        {!extScanEnabled && (
          <SettingsField label="默认排除路径正则" htmlFor="dp-ignore-regex">
            <KInput
              id="dp-ignore-regex"
              className="font-mono text-[12px]"
              value={draft.defIgnoreRegex}
              onChange={e => onPatch({ defIgnoreRegex: e.target.value })}
              onBlur={onSave}
              placeholder="(^|/)@eaDir($|/)"
            />
          </SettingsField>
        )}

        <div className="space-y-3 border-t border-border/70 pt-4">
          <SwitchRow
            title="防风控随机延时区间"
            desc="在目录读取与文件操作间随机等待，降低网盘限流"
            checked={extDelayEnabled}
            onCheckedChange={v => {
              setExtDelayEnabled(v)
              void saveAbsorbedPlugin('ext_delay', v, { minMs: extDelayMinMs, maxMs: extDelayMaxMs }, '随机延时设置')
            }}
          />
          {extDelayEnabled ? (
            <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
              <SettingsField label="最小延时（毫秒）" htmlFor="dp-delay-min">
                <KInput
                  id="dp-delay-min"
                  type="number"
                  min={0}
                  className="num"
                  value={extDelayMinMs}
                  onChange={e => setExtDelayMinMs(e.target.value)}
                  onBlur={() => void saveAbsorbedPlugin('ext_delay', extDelayEnabled, { minMs: extDelayMinMs, maxMs: extDelayMaxMs }, '随机延时设置')}
                />
              </SettingsField>
              <SettingsField label="最大延时（毫秒）" htmlFor="dp-delay-max">
                <KInput
                  id="dp-delay-max"
                  type="number"
                  min={0}
                  className="num"
                  value={extDelayMaxMs}
                  onChange={e => setExtDelayMaxMs(e.target.value)}
                  onBlur={() => void saveAbsorbedPlugin('ext_delay', extDelayEnabled, { minMs: extDelayMinMs, maxMs: extDelayMaxMs }, '随机延时设置')}
                />
              </SettingsField>
            </div>
          ) : (
            <div className="space-y-3 rounded-xl bg-subtle/60 p-3.5">
              <SettingsField label="默认固定延时（毫秒，0 为关闭延时）" htmlFor="dp-def-delay">
                <KInput
                  id="dp-def-delay"
                  type="number"
                  min={0}
                  max={10000}
                  className="num"
                  value={draft.defDelayMs}
                  onChange={e => onPatch({ defDelayMs: e.target.value })}
                  onBlur={onSave}
                />
              </SettingsField>
              <SwitchRow
                borderless
                title="默认延时启用随机抖动"
                desc="仅在关闭上方区间延时时生效"
                checked={draft.defJitter}
                onCheckedChange={v => { onPatch({ defJitter: v }); onSave() }}
              />
            </div>
          )}
        </div>

        <div className="space-y-3 border-t border-border/70 pt-4">
          <SwitchRow
            title="高级扫描过滤覆写"
            desc="开启后在此统一管理全局后缀、体积上下限与排除正则"
            checked={extScanEnabled}
            onCheckedChange={v => {
              setExtScanEnabled(v)
              void saveAbsorbedPlugin('ext_scan', v, { mediaExts: extScanMediaExts, copyExts: extScanCopyExts, minSizeMB: extScanMinMB, maxSizeMB: extScanMaxMB, ignoreRegex: extScanIgnoreRegex }, '高级扫描过滤')
            }}
          />
          {extScanEnabled && (
            <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
              <SettingsField label="视频文件后缀（留空使用系统默认）" htmlFor="dp-ext-media">
                <KInput
                  id="dp-ext-media"
                  className="font-mono text-[12px]"
                  value={extScanMediaExts}
                  onChange={e => setExtScanMediaExts(e.target.value)}
                  onBlur={() => void saveAbsorbedPlugin('ext_scan', extScanEnabled, { mediaExts: extScanMediaExts, copyExts: extScanCopyExts, minSizeMB: extScanMinMB, maxSizeMB: extScanMaxMB, ignoreRegex: extScanIgnoreRegex }, '高级扫描过滤')}
                />
              </SettingsField>
              <SettingsField label="伴随文件后缀（留空使用系统默认）" htmlFor="dp-ext-copy">
                <KInput
                  id="dp-ext-copy"
                  className="font-mono text-[12px]"
                  value={extScanCopyExts}
                  onChange={e => setExtScanCopyExts(e.target.value)}
                  onBlur={() => void saveAbsorbedPlugin('ext_scan', extScanEnabled, { mediaExts: extScanMediaExts, copyExts: extScanCopyExts, minSizeMB: extScanMinMB, maxSizeMB: extScanMaxMB, ignoreRegex: extScanIgnoreRegex }, '高级扫描过滤')}
                />
              </SettingsField>
              <SettingsField label="最小体积（MB，0 不限）" htmlFor="dp-ext-min">
                <KInput
                  id="dp-ext-min"
                  type="number"
                  min={0}
                  className="num"
                  value={extScanMinMB}
                  onChange={e => setExtScanMinMB(e.target.value)}
                  onBlur={() => void saveAbsorbedPlugin('ext_scan', extScanEnabled, { mediaExts: extScanMediaExts, copyExts: extScanCopyExts, minSizeMB: extScanMinMB, maxSizeMB: extScanMaxMB, ignoreRegex: extScanIgnoreRegex }, '高级扫描过滤')}
                />
              </SettingsField>
              <SettingsField label="最大体积（MB，0 不限）" htmlFor="dp-ext-max">
                <KInput
                  id="dp-ext-max"
                  type="number"
                  min={0}
                  className="num"
                  value={extScanMaxMB}
                  onChange={e => setExtScanMaxMB(e.target.value)}
                  onBlur={() => void saveAbsorbedPlugin('ext_scan', extScanEnabled, { mediaExts: extScanMediaExts, copyExts: extScanCopyExts, minSizeMB: extScanMinMB, maxSizeMB: extScanMaxMB, ignoreRegex: extScanIgnoreRegex }, '高级扫描过滤')}
                />
              </SettingsField>
              <SettingsField label="排除路径正则" htmlFor="dp-ext-regex" className="sm:col-span-2">
                <KInput
                  id="dp-ext-regex"
                  className="font-mono text-[12px]"
                  value={extScanIgnoreRegex}
                  onChange={e => setExtScanIgnoreRegex(e.target.value)}
                  onBlur={() => void saveAbsorbedPlugin('ext_scan', extScanEnabled, { mediaExts: extScanMediaExts, copyExts: extScanCopyExts, minSizeMB: extScanMinMB, maxSizeMB: extScanMaxMB, ignoreRegex: extScanIgnoreRegex }, '高级扫描过滤')}
                />
              </SettingsField>
            </div>
          )}
        </div>
      </SettingsCard>

      <SettingsCard title="五重防误删保护" desc="在网盘接口异常或大量文件变动时自动拦截误删，任务内可单独调整。">
        <div>
          <SwitchRow
            title="扫描异常或部分失败时禁止删除"
            checked={draft.defBlockOnError}
            onCheckedChange={v => { onPatch({ defBlockOnError: v }); onSave() }}
          />
          <SwitchRow
            title="平铺目录重名冲突时禁止删除"
            checked={draft.defBlockFlatConflict}
            onCheckedChange={v => { onPatch({ defBlockFlatConflict: v }); onSave() }}
          />
        </div>
        <div className="grid grid-cols-1 gap-4 sm:grid-cols-3">
          <SettingsField label="单次最大删除比例 (%)" htmlFor="dp-max-del">
            <KInput
              id="dp-max-del"
              type="number"
              min={1}
              max={100}
              className="num"
              value={draft.defMaxDeletePct}
              onChange={e => onPatch({ defMaxDeletePct: e.target.value })}
              onBlur={onSave}
            />
          </SettingsField>
          <SettingsField label="保护起算文件数" htmlFor="dp-min-count">
            <KInput
              id="dp-min-count"
              type="number"
              min={0}
              className="num"
              value={draft.defMinFileCount}
              onChange={e => onPatch({ defMinFileCount: e.target.value })}
              onBlur={onSave}
            />
          </SettingsField>
          <SettingsField label="连续缺失确认次数" htmlFor="dp-grace-runs">
            <KInput
              id="dp-grace-runs"
              type="number"
              min={1}
              max={20}
              className="num"
              value={draft.defGraceRuns}
              onChange={e => onPatch({ defGraceRuns: e.target.value })}
              onBlur={onSave}
            />
          </SettingsField>
        </div>
      </SettingsCard>
    </div>
  )
}
