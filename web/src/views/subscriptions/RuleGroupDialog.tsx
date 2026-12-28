import React, { useEffect, useState } from 'react'
import { toast } from 'sonner'
import { IconArrowDown, IconArrowUp, IconPlus, IconTrash } from '@/components/icons/AppIcons'
import { KButton, KDialog, KInput, KSelect, SwitchRow } from '@/components/kit/KitPrimitives'
import { api, type BuiltinRuleSpecItem, type FilterRuleGroupItem } from '@/lib/api'
import { cn } from '@/lib/utils'
import { FALLBACK_BUILTINS } from './constants'

function splitLayers(ruleStr: string): string[] {
  const parts = ruleStr.split('>').map(x => x.trim()).filter(Boolean)
  return parts.length > 0 ? parts : ['']
}

function toggleTokenInLayer(layer: string, token: string): string {
  const parts = layer.split('&').map(x => x.trim()).filter(Boolean)
  const upperTok = token.toUpperCase()
  const idx = parts.findIndex(p => p.replace(/^!/, '').toUpperCase() === upperTok)
  if (idx < 0) {
    return [...parts, upperTok].join(' & ')
  }
  if (!parts[idx].startsWith('!')) {
    parts[idx] = '!' + upperTok
    return parts.join(' & ')
  }
  parts.splice(idx, 1)
  return parts.join(' & ')
}

function tokenState(layer: string, token: string): 'off' | 'req' | 'not' {
  const parts = layer.split('&').map(x => x.trim()).filter(Boolean)
  const upperTok = token.toUpperCase()
  const hit = parts.find(p => p.replace(/^!/, '').toUpperCase() === upperTok)
  if (!hit) return 'off'
  return hit.startsWith('!') ? 'not' : 'req'
}

export function RuleGroupDialog({
  open,
  onOpenChange,
  backendOnline,
  onChanged,
}: {
  open: boolean
  onOpenChange: (v: boolean) => void
  backendOnline: boolean
  onChanged: (groups: FilterRuleGroupItem[]) => void
}) {
  const [groups, setGroups] = useState<FilterRuleGroupItem[]>([])
  const [builtins, setBuiltins] = useState<BuiltinRuleSpecItem[]>(FALLBACK_BUILTINS)
  const [activeId, setActiveId] = useState<string>('')
  const [name, setName] = useState('')
  const [mediaType, setMediaType] = useState('')
  const [category, setCategory] = useState('')
  const [layers, setLayers] = useState<string[]>(['4K & CNSUB'])
  const [isDefaultSub, setIsDefaultSub] = useState(false)
  const [isDefaultUpgrade, setIsDefaultUpgrade] = useState(false)
  const [saving, setSaving] = useState(false)
  const [deleting, setDeleting] = useState(false)

  // Live tester state
  const [sampleTitle, setSampleTitle] = useState('Dune.2024.2160p.WEB-DL.HDR.DDP5.1.中字.mkv')
  const [testResult, setTestResult] = useState<null | { matched: boolean; tierIndex: number; totalTiers: number; priority: number; matchedExpr: string }>(null)
  const [testing, setTesting] = useState(false)

  const selectGroup = (g: FilterRuleGroupItem) => {
    setActiveId(g.id)
    setName(g.name)
    setMediaType(g.mediaType || '')
    setCategory(g.category || '')
    setLayers(splitLayers(g.ruleString || ''))
    setIsDefaultSub(Boolean(g.isDefaultSub))
    setIsDefaultUpgrade(Boolean(g.isDefaultUpgrade))
    setTestResult(null)
  }

  const startNew = () => {
    setActiveId('')
    setName('')
    setMediaType('')
    setCategory('')
    setLayers(['1080P & CNSUB'])
    setIsDefaultSub(false)
    setIsDefaultUpgrade(false)
    setTestResult(null)
  }

  useEffect(() => {
    if (!open || !backendOnline) return
    api.listFilterRuleGroups()
      .then(res => {
        const list = res.groups || []
        setGroups(list)
        if (res.builtins && res.builtins.length > 0) setBuiltins(res.builtins)
        onChanged(list)
        if (list.length > 0) selectGroup(list[0])
        else startNew()
      })
      .catch((e: any) => toast.error(`读取规则组失败：${e.message}`))
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, backendOnline])

  const ruleString = layers.map(x => x.trim()).filter(Boolean).join(' > ')

  const handleSave = async () => {
    if (!name.trim()) {
      toast.error('请填写规则组名称')
      return
    }
    if (!ruleString) {
      toast.error('请至少配置一个优先级层级')
      return
    }
    if (!backendOnline) {
      toast.info('离线演示模式下跳过保存')
      return
    }
    setSaving(true)
    try {
      const saved = await api.saveFilterRuleGroup({
        ...(activeId ? { id: activeId } : {}),
        name: name.trim(),
        mediaType,
        category: category.trim(),
        ruleString,
        isDefaultSub,
        isDefaultUpgrade,
        sortOrder: 50,
      })
      const refreshed = await api.listFilterRuleGroups()
      setGroups(refreshed.groups || [])
      onChanged(refreshed.groups || [])
      selectGroup(saved)
      toast.success(`已保存规则组「${saved.name}」`)
    } catch (e: any) {
      toast.error(e.message)
    } finally {
      setSaving(false)
    }
  }

  const handleDelete = async () => {
    if (!activeId || !backendOnline) return
    setDeleting(true)
    try {
      await api.deleteFilterRuleGroup(activeId)
      const refreshed = await api.listFilterRuleGroups()
      const list = refreshed.groups || []
      setGroups(list)
      onChanged(list)
      if (list.length > 0) selectGroup(list[0])
      else startNew()
      toast.success('已删除规则组')
    } catch (e: any) {
      toast.error(e.message)
    } finally {
      setDeleting(false)
    }
  }

  const handleTest = async () => {
    if (!sampleTitle.trim() || !ruleString) {
      toast.error('请输入样本标题和规则表达式')
      return
    }
    if (!backendOnline) {
      toast.info('离线演示模式下无法调用服务端规则引擎')
      return
    }
    setTesting(true)
    try {
      const res = await api.testFilterRuleGroup({ title: sampleTitle.trim(), ruleString })
      setTestResult(res)
    } catch (e: any) {
      toast.error(`试算失败：${e.message}`)
    } finally {
      setTesting(false)
    }
  }

  return (
    <KDialog
      open={open}
      onOpenChange={onOpenChange}
      title="优先级规则组管理"
      className="!w-[min(920px,calc(100vw-24px))] sm:h-[min(680px,calc(100vh-48px))]"
      footer={
        <>
          <div>
            {activeId && (
              <KButton variant="dangerSoft" size="sm" disabled={deleting} onClick={() => void handleDelete()}>
                <IconTrash className="h-3.5 w-3.5" /> {deleting ? '删除中...' : '删除规则组'}
              </KButton>
            )}
          </div>
          <div className="flex items-center gap-2">
            <KButton variant="outline" onClick={() => onOpenChange(false)}>关闭</KButton>
            <KButton variant="primary" disabled={saving} onClick={() => void handleSave()}>
              {saving ? '保存中...' : '保存规则组'}
            </KButton>
          </div>
        </>
      }
    >
      <div className="grid min-h-0 flex-1 grid-cols-1 overflow-y-auto sm:grid-cols-[220px_minmax(0,1fr)] sm:overflow-hidden">
        {/* Left List */}
        <div className="border-b border-border bg-subtle/35 p-3 sm:overflow-y-auto sm:border-b-0 sm:border-r">
          <KButton variant="outline" size="sm" className="mb-2.5 w-full" onClick={startNew}>
            <IconPlus className="h-3.5 w-3.5" /> 新建规则组
          </KButton>
          <div className="space-y-1.5">
            {groups.map(g => (
              <button
                key={g.id}
                type="button"
                onClick={() => selectGroup(g)}
                className={cn(
                  'w-full rounded-lg border px-2.5 py-2 text-left transition-colors',
                  activeId === g.id ? 'border-primary bg-primary-soft/60' : 'border-border bg-card hover:bg-subtle',
                )}
              >
                <div className="truncate text-[13px] font-medium text-foreground">{g.name}</div>
                <div className="mt-1 flex flex-wrap gap-1">
                  {g.isDefaultSub && <span className="rounded bg-card px-1 text-[10px] primary-text">默认普通</span>}
                  {g.isDefaultUpgrade && <span className="rounded bg-[hsl(var(--success-soft))] px-1 text-[10px] success-text">默认洗版</span>}
                  {!g.isDefaultSub && !g.isDefaultUpgrade && <span className="text-[10px] text-muted-foreground">{g.category || '自定义'}</span>}
                </div>
              </button>
            ))}
          </div>
        </div>

        {/* Right Builder */}
        <div className="min-h-0 space-y-4 p-4 sm:overflow-y-auto [scrollbar-gutter:stable]">
          <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-3">
            <div className="space-y-1 sm:col-span-1">
              <label className="text-[12px] font-medium text-muted-foreground">规则组名称</label>
              <KInput value={name} onChange={e => setName(e.target.value)} placeholder="例如：4K 中字优先" />
            </div>
            <div className="space-y-1">
              <label className="text-[12px] font-medium text-muted-foreground">适用类型</label>
              <KSelect
                value={mediaType || '__all__'}
                onValueChange={v => setMediaType(v === '__all__' ? '' : v)}
                options={[
                  { value: '__all__', label: '全部类型' },
                  { value: 'tv', label: '剧集' },
                  { value: 'anime', label: '番剧' },
                  { value: 'variety', label: '综艺' },
                  { value: 'movie', label: '电影' },
                ]}
              />
            </div>
            <div className="space-y-1">
              <label className="text-[12px] font-medium text-muted-foreground">分类标签</label>
              <KInput value={category} onChange={e => setCategory(e.target.value)} placeholder="通用 / 国漫 / 发烧" />
            </div>
          </div>

          <div className="rounded-xl border border-border bg-card px-3.5 py-1">
            <SwitchRow title="设为全局默认「普通订阅」规则组" checked={isDefaultSub} onCheckedChange={setIsDefaultSub} />
            <SwitchRow title="设为全局默认「洗版升级」规则组" checked={isDefaultUpgrade} onCheckedChange={setIsDefaultUpgrade} />
          </div>

          {/* Priority Tiers */}
          <div className="space-y-2.5">
            <div className="flex items-center justify-between">
              <div className="text-[12.5px] font-medium text-foreground">优先级层级（从高到低，依次匹配；点击标签切换 要求 / !排除 / 取消）</div>
              <KButton variant="outline" size="sm" onClick={() => setLayers(prev => [...prev, ''])}>
                <IconPlus className="h-3.5 w-3.5" /> 新增层级
              </KButton>
            </div>
            {layers.map((layer, idx) => (
              <div key={idx} className="space-y-2 rounded-xl border border-border bg-subtle/30 p-3">
                <div className="flex items-center gap-2">
                  <span className="shrink-0 rounded bg-primary-soft px-1.5 py-0.5 text-[11px] font-semibold primary-text num">P{idx + 1}</span>
                  <KInput
                    className="min-w-0 flex-1 font-mono text-[12px]"
                    value={layer}
                    onChange={e => setLayers(prev => prev.map((x, i) => (i === idx ? e.target.value : x)))}
                    placeholder="例如：4K & CNSUB & !BLU"
                  />
                  <KButton
                    variant="ghost"
                    size="icon"
                    className="h-8 w-8"
                    disabled={idx === 0}
                    aria-label="上移层级"
                    onClick={() => setLayers(prev => {
                      const next = prev.slice()
                      ;[next[idx - 1], next[idx]] = [next[idx], next[idx - 1]]
                      return next
                    })}
                  >
                    <IconArrowUp className="h-3.5 w-3.5" />
                  </KButton>
                  <KButton
                    variant="ghost"
                    size="icon"
                    className="h-8 w-8"
                    disabled={idx === layers.length - 1}
                    aria-label="下移层级"
                    onClick={() => setLayers(prev => {
                      const next = prev.slice()
                      ;[next[idx], next[idx + 1]] = [next[idx + 1], next[idx]]
                      return next
                    })}
                  >
                    <IconArrowDown className="h-3.5 w-3.5" />
                  </KButton>
                  <KButton
                    variant="ghost"
                    size="icon"
                    className="h-8 w-8 destructive-text"
                    disabled={layers.length <= 1}
                    aria-label="删除层级"
                    onClick={() => setLayers(prev => prev.filter((_, i) => i !== idx))}
                  >
                    <IconTrash className="h-3.5 w-3.5" />
                  </KButton>
                </div>
                <div className="flex flex-wrap gap-1.5">
                  {builtins.map(b => {
                    const st = tokenState(layer, b.name)
                    return (
                      <button
                        key={b.name}
                        type="button"
                        title={b.description}
                        onClick={() => setLayers(prev => prev.map((x, i) => (i === idx ? toggleTokenInLayer(x, b.name) : x)))}
                        className={cn(
                          'rounded-md border px-2 py-0.5 text-[11px] font-medium transition-colors',
                          st === 'req'
                            ? 'border-primary bg-primary-soft primary-text'
                            : st === 'not'
                              ? 'border-[hsl(var(--destructive)/0.5)] bg-[hsl(var(--destructive-soft))] destructive-text'
                              : 'border-border bg-card text-muted-foreground hover:text-foreground',
                        )}
                      >
                        {st === 'not' ? `!${b.label}` : b.label}
                      </button>
                    )
                  })}
                </div>
              </div>
            ))}
          </div>

          {/* Raw Expression & Live Tester */}
          <div className="space-y-2 rounded-xl border border-border bg-card p-3.5">
            <div className="text-[12px] font-medium text-muted-foreground">合并规则串（支持 &amp; / | / ! / () / re:正则）</div>
            <div className="break-all rounded-lg bg-subtle px-3 py-2 font-mono text-[11.5px] text-foreground">{ruleString || '（空）'}</div>
            <div className="flex flex-wrap gap-2 pt-1">
              <KInput
                className="min-w-[200px] flex-1 font-mono text-[12px]"
                value={sampleTitle}
                onChange={e => setSampleTitle(e.target.value)}
                placeholder="粘贴资源文件名或 TG 标题进行试算..."
              />
              <KButton variant="outline" size="sm" disabled={testing} onClick={() => void handleTest()}>
                {testing ? '试算中...' : '试算命中'}
              </KButton>
            </div>
            {testResult && (
              <div
                className={cn(
                  'rounded-lg border px-3 py-2 text-[12.5px] num',
                  testResult.matched
                    ? 'border-[hsl(var(--success)/0.4)] bg-[hsl(var(--success-soft))] success-text'
                    : 'border-[hsl(var(--warning)/0.4)] bg-[hsl(var(--warning-soft))] warning-text',
                )}
              >
                {testResult.matched
                  ? `命中第 ${testResult.tierIndex}/${testResult.totalTiers} 层（${testResult.matchedExpr}）· 优先级分 ${testResult.priority}`
                  : `未命中任何层级（共 ${testResult.totalTiers} 层），该资源将被过滤`}
              </div>
            )}
          </div>
        </div>
      </div>
    </KDialog>
  )
}
