import React, { useEffect, useState } from 'react'
import { toast } from 'sonner'
import { IconArrowDown, IconArrowUp, IconPlus, IconTrash } from '@/components/icons/AppIcons'
import { ConfirmModal, KButton, KDialog, KInput, KSelect, KSwitch } from '@/components/kit/KitPrimitives'
import { api, type BuiltinRuleSpecItem, type DefaultSubscribeConfig, type FilterRuleGroupItem } from '@/lib/api'
import { cn } from '@/lib/utils'
import { FALLBACK_BUILTINS, getMediaTypeOptions } from './constants'

function consumeRegexToken(expr: string, start: number): number {
  let i = start + 3 // skip "re:"
  let inClass = false
  let parenDepth = 0
  let escaped = false
  while (i < expr.length) {
    const ch = expr[i]
    if (escaped) {
      escaped = false
      i++
      continue
    }
    if (ch === '\\') {
      escaped = true
      i++
      continue
    }
    if (ch === '[') {
      inClass = true
      i++
      continue
    }
    if (ch === ']' && inClass) {
      inClass = false
      i++
      continue
    }
    if (!inClass) {
      if (ch === '(') {
        parenDepth++
        i++
        continue
      }
      if (ch === ')') {
        if (parenDepth > 0) {
          parenDepth--
          i++
          continue
        }
        break
      }
      if (parenDepth === 0 && (ch === ' ' || ch === '\t' || ch === '\n' || ch === '\r' || ch === '&' || ch === '|' || ch === '>')) {
        break
      }
    }
    i++
  }
  return i
}

function splitTopLevel(expr: string, sep: '>' | '&' | '|'): string[] {
  const out: string[] = []
  let depth = 0
  let inClass = false
  let escaped = false
  let start = 0
  let i = 0
  while (i < expr.length) {
    const ch = expr[i]
    if (escaped) {
      escaped = false
      i++
      continue
    }
    if (ch === '\\') {
      escaped = true
      i++
      continue
    }
    if (ch === '[') {
      inClass = true
      i++
      continue
    }
    if (ch === ']' && inClass) {
      inClass = false
      i++
      continue
    }
    if (!inClass) {
      if (expr.slice(i, i + 3).toLowerCase() === 're:') {
        const prev = i > 0 ? expr[i - 1] : ''
        if (i === 0 || prev === ' ' || prev === '\t' || prev === '(' || prev === '!' || prev === '&' || prev === '|' || prev === '>') {
          i = consumeRegexToken(expr, i)
          continue
        }
      }
      if (ch === '(') {
        depth++
        i++
        continue
      }
      if (ch === ')' && depth > 0) {
        depth--
        i++
        continue
      }
      if (depth === 0 && ch === sep) {
        const seg = expr.slice(start, i).trim()
        if (seg) out.push(seg)
        start = i + 1
      }
    }
    i++
  }
  const tail = expr.slice(start).trim()
  if (tail) out.push(tail)
  return out
}

function splitLayers(ruleStr: string): string[] {
  const parts = splitTopLevel(ruleStr, '>')
  return parts.length > 0 ? parts : ['']
}

function toggleTokenInLayer(layer: string, token: string): string {
  const trimmed = layer.trim()
  const upperTok = token.toUpperCase()
  const hasTopOr = splitTopLevel(trimmed, '|').length > 1
  if (hasTopOr) {
    return `(${trimmed}) & ${upperTok}`
  }
  const parts = splitTopLevel(trimmed, '&')
  const idx = parts.findIndex(p => !p.includes('(') && p.replace(/^!/, '').toUpperCase() === upperTok)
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
  const trimmed = layer.trim()
  if (splitTopLevel(trimmed, '|').length > 1) return 'off'
  const parts = splitTopLevel(trimmed, '&')
  const upperTok = token.toUpperCase()
  const hit = parts.find(p => !p.includes('(') && p.replace(/^!/, '').toUpperCase() === upperTok)
  if (!hit) return 'off'
  return hit.startsWith('!') ? 'not' : 'req'
}

export function RuleGroupDialog({
  open,
  onOpenChange,
  defaultConfigs,
  onChanged,
}: {
  open: boolean
  onOpenChange: (v: boolean) => void
  defaultConfigs?: Record<string, DefaultSubscribeConfig>
  onChanged: (groups: FilterRuleGroupItem[]) => void
}) {
  const [groups, setGroups] = useState<FilterRuleGroupItem[]>([])
  const [builtins, setBuiltins] = useState<BuiltinRuleSpecItem[]>(FALLBACK_BUILTINS)
  const [activeId, setActiveId] = useState<string>('')
  const [name, setName] = useState('')
  const [mediaType, setMediaType] = useState('')
  const [category, setCategory] = useState('')
  const [layers, setLayers] = useState<string[]>(['4K & CNSUB'])
  const [activeLayerIdx, setActiveLayerIdx] = useState(0)
  const [isDefaultSub, setIsDefaultSub] = useState(false)
  const [isDefaultUpgrade, setIsDefaultUpgrade] = useState(false)
  const [sortOrder, setSortOrder] = useState(50)
  const [saving, setSaving] = useState(false)
  const [deleting, setDeleting] = useState(false)
  const [deleteConfirmOpen, setDeleteConfirmOpen] = useState(false)
  const busyRef = React.useRef(false)

  // Live tester state
  const [sampleTitle, setSampleTitle] = useState('Dune.2024.2160p.WEB-DL.HDR.DDP5.1.中字.mkv')
  const [testResult, setTestResult] = useState<null | { matched: boolean; tierIndex: number; totalTiers: number; priority: number; matchedExpr: string }>(null)
  const [testing, setTesting] = useState(false)

  const busy = saving || deleting
  const userInteractedRef = React.useRef(false)
  const listReqGenRef = React.useRef(0)
  const testReqRef = React.useRef(0)
  const mountedRef = React.useRef(true)
  const openRef = React.useRef(open)
  const groupsRef = React.useRef(groups)
  const activeIdRef = React.useRef(activeId)
  openRef.current = open
  groupsRef.current = groups
  activeIdRef.current = activeId

  React.useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
      testReqRef.current += 1
    }
  }, [])

  const markInteracted = () => { userInteractedRef.current = true }

  const selectGroup = (g: FilterRuleGroupItem) => {
    userInteractedRef.current = true
    testReqRef.current += 1
    setTesting(false)
    setActiveId(g.id)
    setName(g.name)
    setMediaType(g.mediaType || '')
    setCategory(g.category || '')
    setLayers(splitLayers(g.ruleString || ''))
    setActiveLayerIdx(0)
    setIsDefaultSub(Boolean(g.isDefaultSub))
    setIsDefaultUpgrade(Boolean(g.isDefaultUpgrade))
    setSortOrder(g.sortOrder ?? 50)
    setTestResult(null)
  }

  const startNew = () => {
    userInteractedRef.current = true
    testReqRef.current += 1
    setTesting(false)
    setActiveId('')
    setName('')
    setMediaType('')
    setCategory('')
    setLayers(['1080P & CNSUB'])
    setActiveLayerIdx(0)
    setIsDefaultSub(false)
    setIsDefaultUpgrade(false)
    setSortOrder(50)
    setTestResult(null)
  }

  useEffect(() => {
    if (!open) {
      listReqGenRef.current += 1
      testReqRef.current += 1
      setTesting(false)
      setDeleteConfirmOpen(false)
      return
    }
    userInteractedRef.current = false
    const gen = ++listReqGenRef.current
    api.listFilterRuleGroups()
      .then(res => {
        if (!openRef.current || listReqGenRef.current !== gen) return
        const list = res.groups || []
        setGroups(list)
        if (res.builtins && res.builtins.length > 0) setBuiltins(res.builtins)
        onChanged(list)
        if (!userInteractedRef.current) {
          if (list.length > 0) selectGroup(list[0])
          else startNew()
        }
      })
      .catch((e: any) => {
        if (!openRef.current || listReqGenRef.current !== gen) return
        toast.error(`读取规则组失败：${e.message}`)
        if (!userInteractedRef.current && !groupsRef.current.some(g => g.id === activeIdRef.current)) {
          startNew()
        }
      })
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open])

  const ruleString = layers.map(x => x.trim()).filter(Boolean).join(' > ')

  const handleSave = async () => {
    if (busyRef.current) return
    if (!name.trim()) {
      toast.error('请填写规则组名称')
      return
    }
    if (!ruleString) {
      toast.error('请至少配置一个优先级层级')
      return
    }
    busyRef.current = true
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
        sortOrder,
      })
      if (!openRef.current) return
      const optimistic = groups.some(x => x.id === saved.id)
        ? groups.map(x => (x.id === saved.id ? saved : x))
        : [...groups, saved]
      setGroups(optimistic)
      onChanged(optimistic)
      selectGroup(saved)
      toast.success(`已保存规则组「${saved.name}」`)
      const refreshGen = ++listReqGenRef.current
      void api.listFilterRuleGroups()
        .then(refreshed => {
          if (!openRef.current || listReqGenRef.current !== refreshGen) return
          const list = refreshed.groups || []
          setGroups(list)
          onChanged(list)
        })
        .catch(() => {})
    } catch (e: any) {
      if (openRef.current) toast.error(e.message)
    } finally {
      busyRef.current = false
      if (mountedRef.current) setSaving(false)
    }
  }

  const handleDelete = async () => {
    if (!activeId || busyRef.current) return
    const deletedId = activeId
    busyRef.current = true
    setDeleting(true)
    try {
      await api.deleteFilterRuleGroup(deletedId)
      if (!openRef.current) return
      const remaining = groups.filter(x => x.id !== deletedId)
      setGroups(remaining)
      onChanged(remaining)
      if (remaining.length > 0) selectGroup(remaining[0])
      else startNew()
      setDeleteConfirmOpen(false)
      toast.success('已删除规则组')
      const refreshGen = ++listReqGenRef.current
      void api.listFilterRuleGroups()
        .then(refreshed => {
          if (!openRef.current || listReqGenRef.current !== refreshGen) return
          const list = refreshed.groups || []
          setGroups(list)
          onChanged(list)
        })
        .catch(() => {})
    } catch (e: any) {
      if (openRef.current) toast.error(e.message)
    } finally {
      busyRef.current = false
      if (mountedRef.current) setDeleting(false)
    }
  }

  const handleTest = async () => {
    if (!sampleTitle.trim() || !ruleString) {
      toast.error('请输入样本标题和规则表达式')
      return
    }
    const reqId = ++testReqRef.current
    setTesting(true)
    try {
      const res = await api.testFilterRuleGroup({ title: sampleTitle.trim(), ruleString })
      if (!mountedRef.current || !openRef.current || testReqRef.current !== reqId) return
      setTestResult(res)
    } catch (e: any) {
      if (!mountedRef.current || !openRef.current || testReqRef.current !== reqId) return
      setTestResult(null)
      toast.error(`试算失败：${e.message}`)
    } finally {
      if (mountedRef.current && testReqRef.current === reqId) setTesting(false)
    }
  }

  const missingDefaultSub = groups.length > 0 && !groups.some(g => g.isDefaultSub)
  const missingDefaultUpgrade = groups.length > 0 && !groups.some(g => g.isDefaultUpgrade)

  return (
    <>
      <KDialog
        open={open}
        onOpenChange={v => { if (!v && !busy) onOpenChange(false) }}
        title="优先级规则组管理"
        subtitle="按优先级从高到低匹配资源，命中高层即优先采用"
        className="!w-[min(920px,calc(100vw-24px))] sm:h-[min(680px,calc(100vh-48px))]"
        footer={
          <>
            <div>
              {activeId && (
                <KButton variant="dangerSoft" size="sm" disabled={busy} onClick={() => setDeleteConfirmOpen(true)}>
                  <IconTrash className="h-3.5 w-3.5" /> {deleting ? '删除中...' : '删除规则组'}
                </KButton>
              )}
            </div>
            <div className="flex items-center gap-2">
              <KButton variant="outline" disabled={busy} onClick={() => onOpenChange(false)}>关闭</KButton>
              <KButton variant="primary" disabled={busy} onClick={() => void handleSave()}>
                {saving ? '保存中...' : '保存规则组'}
              </KButton>
            </div>
          </>
        }
      >
        <div className="grid min-h-0 flex-1 grid-cols-1 overflow-y-auto sm:grid-cols-[220px_minmax(0,1fr)] sm:overflow-hidden">
          {/* Left List */}
          <div className="border-b border-border bg-subtle/35 p-3 sm:overflow-y-auto sm:border-b-0 sm:border-r">
            <KButton variant="outline" size="sm" className="mb-2.5 w-full" disabled={busy} onClick={startNew}>
              <IconPlus className="h-3.5 w-3.5" /> 新建规则组
            </KButton>
            <div className="space-y-1.5">
              {groups.map(g => (
                <button
                  key={g.id}
                  type="button"
                  disabled={busy}
                  onClick={() => selectGroup(g)}
                  className={cn(
                    'w-full rounded-lg border px-2.5 py-2 text-left transition-colors disabled:opacity-55',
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
          <fieldset disabled={busy} className="min-w-0 space-y-6 p-6 sm:overflow-y-auto [scrollbar-gutter:stable] disabled:opacity-75">
            {(missingDefaultSub || missingDefaultUpgrade) && (
              <div className="rounded-xl border border-[hsl(var(--warning)/0.4)] bg-[hsl(var(--warning-soft))] px-4 py-2.5 text-[12px] leading-relaxed warning-text">
                提示：当前未设置默认
                {[missingDefaultSub ? '普通订阅' : '', missingDefaultUpgrade ? '洗版升级' : ''].filter(Boolean).join('与')}
                规则组，未绑定的订阅将使用默认策略。
              </div>
            )}
            <div className="grid grid-cols-1 gap-x-4 gap-y-5 sm:grid-cols-3">
              <div className="space-y-1.5">
                <label htmlFor="rg-name" className="text-[12.5px] font-medium text-foreground/80">规则组名称</label>
                <KInput id="rg-name" className="h-10 rounded-xl" value={name} onChange={e => { markInteracted(); setName(e.target.value) }} placeholder="例如：4K 中字优先" />
              </div>
              <div className="space-y-1.5">
                <label className="text-[12.5px] font-medium text-foreground/80">适用类型</label>
                <KSelect
                  aria-label="适用类型"
                  className="h-10 rounded-xl"
                  value={mediaType || '__all__'}
                  onValueChange={v => { markInteracted(); setMediaType(v === '__all__' ? '' : v) }}
                  options={(() => {
                    const opts = getMediaTypeOptions(defaultConfigs, { value: '__all__', label: '全部类型' })
                    if (mediaType && !opts.some(o => o.value === mediaType)) {
                      opts.push({ value: mediaType, label: `自定义：${mediaType}` })
                    }
                    return opts
                  })()}
                />
              </div>
              <div className="space-y-1.5">
                <label htmlFor="rg-category" className="text-[12.5px] font-medium text-foreground/80">分类标签</label>
                <KInput id="rg-category" className="h-10 rounded-xl" value={category} onChange={e => { markInteracted(); setCategory(e.target.value) }} placeholder="通用 / 国漫 / 发烧" />
              </div>
            </div>

            <div className="grid grid-cols-1 gap-x-8 gap-y-4 sm:grid-cols-2">
              <div className="flex items-start gap-3 py-0.5">
                <div className="shrink-0 pt-0.5">
                  <KSwitch
                    checked={isDefaultSub}
                    disabled={busy}
                    aria-label="设为全局默认普通订阅规则组"
                    onCheckedChange={v => { markInteracted(); setIsDefaultSub(v) }}
                  />
                </div>
                <div className="min-w-0">
                  <div className="text-[13.5px] font-medium leading-snug text-foreground">默认普通订阅</div>
                  <p className="mt-0.5 text-[11.5px] leading-relaxed text-muted-foreground/75">新建订阅未指定规则组时默认启用</p>
                </div>
              </div>
              <div className="flex items-start gap-3 py-0.5">
                <div className="shrink-0 pt-0.5">
                  <KSwitch
                    checked={isDefaultUpgrade}
                    disabled={busy}
                    aria-label="设为全局默认洗版升级规则组"
                    onCheckedChange={v => { markInteracted(); setIsDefaultUpgrade(v) }}
                  />
                </div>
                <div className="min-w-0">
                  <div className="text-[13.5px] font-medium leading-snug text-foreground">默认洗版升级</div>
                  <p className="mt-0.5 text-[11.5px] leading-relaxed text-muted-foreground/75">开启洗版时作为默认画质升级标准</p>
                </div>
              </div>
            </div>

            {/* Priority Tiers */}
            <div className="space-y-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div>
                  <div className="text-[12.5px] font-medium text-foreground/80">优先级层级</div>
                  <p className="mt-0.5 text-[11.5px] text-muted-foreground/75">从高到低依次匹配；点击标签切换 要求 / 排除 / 取消</p>
                </div>
                <KButton variant="outline" size="sm" className="rounded-xl" onClick={() => { markInteracted(); testReqRef.current += 1; setTesting(false); const nextIdx = layers.length; setLayers(prev => [...prev, '']); setActiveLayerIdx(nextIdx); setTestResult(null) }}>
                  <IconPlus className="h-3.5 w-3.5" /> 新增层级
                </KButton>
              </div>
              {layers.map((layer, idx) => {
                const isActive = idx === activeLayerIdx || (activeLayerIdx >= layers.length && idx === layers.length - 1)
                return (
                <div
                  key={idx}
                  onClick={() => setActiveLayerIdx(idx)}
                  className={cn(
                    'space-y-2 rounded-xl border p-3 transition-colors',
                    isActive ? 'border-primary/45 bg-subtle/45' : 'border-border bg-subtle/20 hover:border-foreground/20',
                  )}
                >
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="shrink-0 rounded bg-primary-soft px-1.5 py-0.5 text-[11px] font-semibold primary-text num">P{idx + 1}</span>
                    <KInput
                      aria-label={`第 ${idx + 1} 层规则表达式`}
                      className="min-w-[160px] flex-1 font-mono text-[12px]"
                      value={layer}
                      onFocus={() => setActiveLayerIdx(idx)}
                      onChange={e => { markInteracted(); testReqRef.current += 1; setTesting(false); setLayers(prev => prev.map((x, i) => (i === idx ? e.target.value : x))); setTestResult(null) }}
                      placeholder="例如：4K & CNSUB & !BLU"
                    />
                    <div className="flex shrink-0 items-center gap-0.5">
                      <KButton
                        variant="ghost"
                        size="icon"
                        className="h-8 w-8"
                        disabled={idx === 0}
                        aria-label="上移层级"
                        onClick={e => {
                          e.stopPropagation()
                          markInteracted()
                          testReqRef.current += 1
                          setTesting(false)
                          setLayers(prev => {
                            const next = prev.slice()
                            ;[next[idx - 1], next[idx]] = [next[idx], next[idx - 1]]
                            return next
                          })
                          setActiveLayerIdx(idx - 1)
                          setTestResult(null)
                        }}
                      >
                        <IconArrowUp className="h-3.5 w-3.5" />
                      </KButton>
                      <KButton
                        variant="ghost"
                        size="icon"
                        className="h-8 w-8"
                        disabled={idx === layers.length - 1}
                        aria-label="下移层级"
                        onClick={e => {
                          e.stopPropagation()
                          markInteracted()
                          testReqRef.current += 1
                          setTesting(false)
                          setLayers(prev => {
                            const next = prev.slice()
                            ;[next[idx], next[idx + 1]] = [next[idx + 1], next[idx]]
                            return next
                          })
                          setActiveLayerIdx(idx + 1)
                          setTestResult(null)
                        }}
                      >
                        <IconArrowDown className="h-3.5 w-3.5" />
                      </KButton>
                      <KButton
                        variant="ghost"
                        size="icon"
                        className="h-8 w-8 destructive-text"
                        disabled={layers.length <= 1}
                        aria-label="删除层级"
                        onClick={e => {
                          e.stopPropagation()
                          markInteracted()
                          testReqRef.current += 1
                          setTesting(false)
                          setLayers(prev => prev.filter((_, i) => i !== idx))
                          setActiveLayerIdx(prev => Math.max(0, prev >= idx && prev > 0 ? prev - 1 : prev))
                          setTestResult(null)
                        }}
                      >
                        <IconTrash className="h-3.5 w-3.5" />
                      </KButton>
                    </div>
                  </div>
                  {isActive && (
                    <div className="flex flex-wrap gap-1.5 pt-0.5">
                      {builtins.map(b => {
                        const st = tokenState(layer, b.name)
                        return (
                          <button
                            key={b.name}
                            type="button"
                            aria-pressed={st === 'off' ? false : st === 'req' ? true : 'mixed'}
                            title={b.description}
                            onClick={() => {
                              markInteracted()
                              testReqRef.current += 1
                              setTesting(false)
                              setLayers(prev => prev.map((x, i) => (i === idx ? toggleTokenInLayer(x, b.name) : x)))
                              setTestResult(null)
                            }}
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
                  )}
                </div>
                )
              })}
            </div>

            {/* Raw Expression & Live Tester */}
            <div className="space-y-2.5 rounded-xl border border-border/80 bg-subtle/25 p-4">
              <div>
                <div className="text-[12.5px] font-medium text-foreground/80">合并规则串</div>
                <p className="mt-0.5 text-[11.5px] text-muted-foreground/75">支持 &amp;、|、!、() 与 re: 正则表达式</p>
              </div>
              <div className="break-all rounded-lg bg-subtle px-3 py-2 font-mono text-[11.5px] text-foreground">{ruleString || '（空）'}</div>
              <div className="flex flex-wrap gap-2 pt-1">
                <KInput
                  aria-label="试算样本标题"
                  className="min-w-[200px] flex-1 font-mono text-[12px]"
                  value={sampleTitle}
                  onChange={e => { testReqRef.current += 1; setTesting(false); setSampleTitle(e.target.value); setTestResult(null) }}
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
          </fieldset>
        </div>
      </KDialog>

      <ConfirmModal
        open={deleteConfirmOpen}
        title={`删除规则组「${name || activeId}」`}
        desc="删除后引用此规则组的订阅将自动解除关联并使用默认规则。"
        confirmText="确认删除规则组"
        danger
        onCancel={() => { if (!deleting) setDeleteConfirmOpen(false) }}
        onConfirm={handleDelete}
      />
    </>
  )
}
