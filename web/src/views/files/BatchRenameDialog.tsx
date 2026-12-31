import React, { useEffect, useRef, useState } from 'react'
import { toast } from 'sonner'
import {
  IconArrowLeft,
  IconChevronRight,
  IconCornerDownRight,
  IconVideoFile,
} from '@/components/icons/AppIcons'
import type { FileEntry } from '@/data/store'
import { api, type MediaIdentifyResult } from '@/lib/api'
import { cn } from '@/lib/utils'
import {
  KButton,
  KCheckbox,
  KInput,
  KSelect,
  KTabs,
  KTextarea,
} from '@/components/kit/KitPrimitives'
import { posterProxyUrl } from '../subscriptions/constants'

export function BatchRenameDialog({
  storageId,
  storageName,
  pathSegs,
  videos,
  onClose,
  onApplied,
  onUndoReload,
  getCurrentLocation,
  onGoMetaPlugin,
}: {
  storageId: string
  storageName: string
  pathSegs: string[]
  videos: FileEntry[]
  onClose: () => void
  onApplied: () => Promise<void>
  onUndoReload: () => Promise<void>
  getCurrentLocation: () => string
  onGoMetaPlugin: (pluginId: 'ext_meta_tmdb' | 'ext_meta_bangumi') => void
}) {
  const [rnMode, setRnMode] = useState('meta')
  const [rnSource, setRnSource] = useState('tmdb')
  const [rnLang, setRnLang] = useState('zh-CN')
  const [rnTemplate, setRnTemplate] = useState('{title}{ (,year,)} - S{season:2}E{episode:2}')
  const [rnRegexFind, setRnRegexFind] = useState('\\[.*?\\]\\s*')
  const [rnRegexRep, setRnRegexRep] = useState('')
  const [rnPrefix, setRnPrefix] = useState('')
  const [rnSeqSuffix, setRnSeqSuffix] = useState('')
  const [rnStart, setRnStart] = useState<number | ''>(1)
  const [rnStep, setRnStep] = useState<number | ''>(1)
  const [rnPad, setRnPad] = useState<number | ''>(2)
  const [rnSkipped, setRnSkipped] = useState<Set<string>>(new Set())
  const [idQuery, setIdQuery] = useState('')
  const [idYear, setIdYear] = useState('')
  const [idLoading, setIdLoading] = useState(false)
  const [idSearched, setIdSearched] = useState(false)
  const [idMissingKey, setIdMissingKey] = useState(false)
  const [idResults, setIdResults] = useState<MediaIdentifyResult[]>([])
  const [pickedMeta, setPickedMeta] = useState<MediaIdentifyResult | null>(null)
  const [brokenThumbs, setBrokenThumbs] = useState<Set<string>>(new Set())
  const [serverPreview, setServerPreview] = useState<Array<{ id: string; path: string; oldName: string; newName: string; conflict: boolean }> | null>(null)
  const [previewPending, setPreviewPending] = useState(false)
  const [previewError, setPreviewError] = useState('')
  const [applyingRename, setApplyingRename] = useState(false)

  const previewReqRef = useRef(0)
  const identifyReqRef = useRef(0)
  const renameSessionRef = useRef(1)
  const applyingRef = useRef(false)
  const undoingRef = useRef(false)
  const mountedRef = useRef(true)
  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
      renameSessionRef.current += 1
      identifyReqRef.current += 1
      previewReqRef.current += 1
    }
  }, [])
  const getCurrentLocationRef = useRef(getCurrentLocation)
  getCurrentLocationRef.current = getCurrentLocation
  const onUndoReloadRef = useRef(onUndoReload)
  onUndoReloadRef.current = onUndoReload

  let regexError = ''
  if (rnMode === 'regex' && rnRegexFind) {
    try { new RegExp(rnRegexFind, 'g') } catch { regexError = '查找规则格式有误，请检查括号或转义符' }
  }
  const hasBadSeqPart = (v: string) => /[/\\]|\.\./.test(v)
  const seqError = rnMode === 'seq' && (hasBadSeqPart(rnPrefix) || hasBadSeqPart(rnSeqSuffix))
    ? '前缀或后缀不能包含 /、\\ 或 ..'
    : ''

  const runIdentifySearch = async () => {
    const q = idQuery.trim() || pathSegs[pathSegs.length - 1] || ''
    if (!q) {
      toast.warning('请先输入要搜索的片名关键词')
      return
    }
    const reqId = ++identifyReqRef.current
    setIdLoading(true)
    setIdMissingKey(false)
    setIdSearched(false)
    try {
      const res = await api.identifyMedia({ source: rnSource, query: q, year: idYear.trim(), lang: rnLang })
      if (!mountedRef.current || identifyReqRef.current !== reqId) return
      setIdSearched(true)
      if (res.missingKey) {
        setIdMissingKey(true)
        setIdResults([])
        setPickedMeta(null)
      } else {
        const list = res.results || []
        setIdResults(list)
        setPickedMeta(list.length ? list[0] : null)
      }
    } catch (e: any) {
      if (!mountedRef.current || identifyReqRef.current !== reqId) return
      const msg = String(e?.message || '')
      if (msg.includes('已停用')) {
        setIdMissingKey(true)
      }
      toast.error(`识别失败：${msg}`)
    } finally {
      if (mountedRef.current && identifyReqRef.current === reqId) setIdLoading(false)
    }
  }

  const clampNum = (v: number | '', fallback: number, min: number, max: number) =>
    v === '' || !Number.isFinite(Number(v)) ? fallback : Math.max(min, Math.min(max, Math.round(Number(v))))

  const buildPayload = () => ({
    storageId,
    dirPath: '/' + pathSegs.join('/'),
    mode: rnMode,
    template: rnTemplate,
    regexFind: rnRegexFind,
    regexRep: rnRegexRep,
    seqPrefix: rnPrefix,
    seqSuffix: rnSeqSuffix,
    seqStart: clampNum(rnStart, 1, 0, 99999),
    seqStep: clampNum(rnStep, 1, 1, 100),
    seqPad: clampNum(rnPad, 2, 1, 6),
    pickedTitle: pickedMeta?.title || '',
    pickedOriginalTitle: pickedMeta?.originalTitle || '',
    pickedYear: pickedMeta?.year || '',
    pickedTmdbId: pickedMeta?.tmdbId || 0,
    lang: rnLang,
    skipIds: [...rnSkipped],
    files: videos.map(v => ({ id: v.id, name: v.name, path: v.path || '/' + [...pathSegs, v.name].join('/') })),
  })

  const skipKey = [...rnSkipped].sort().join('|')
  const videosSig = videos.map(f => `${f.id}:${f.name}:${f.path || ''}`).join('|')
  const pathKey = pathSegs.join('/')

  useEffect(() => {
    if (regexError || seqError) {
      setServerPreview(null)
      setPreviewPending(false)
      setPreviewError('')
      return
    }
    const reqId = ++previewReqRef.current
    setPreviewPending(true)
    setPreviewError('')
    const timer = setTimeout(() => {
      api.renamePreview(buildPayload())
        .then(rows => {
          if (previewReqRef.current !== reqId) return
          setServerPreview(Array.isArray(rows) ? rows : [])
          setPreviewError('')
          setPreviewPending(false)
        })
        .catch((e: any) => {
          if (previewReqRef.current !== reqId) return
          setServerPreview(null)
          setPreviewError(e?.message || '预览计算失败，请检查规则')
          setPreviewPending(false)
        })
    }, 180)
    return () => clearTimeout(timer)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [storageId, pathKey, skipKey, videosSig, rnMode, rnTemplate, rnRegexFind, rnRegexRep, rnPrefix, rnSeqSuffix, rnStart, rnStep, rnPad, rnLang, pickedMeta, regexError, seqError])

  const preview = previewError || regexError || seqError ? [] : (serverPreview ?? [])
  const conflicts = preview.filter(p => p.conflict).length
  const applyList = preview.filter(p => !p.conflict && !rnSkipped.has(p.id) && p.oldName !== p.newName)

  const handleClose = () => {
    renameSessionRef.current += 1
    identifyReqRef.current += 1
    previewReqRef.current += 1
    onClose()
  }

  const applyRename = async () => {
    if (applyingRef.current || applyingRename || previewPending || previewError || regexError || seqError) return
    const appliedLoc = `${storageId}:${pathKey}`
    const mySession = renameSessionRef.current
    applyingRef.current = true
    setApplyingRename(true)
    try {
      const res = await api.renameApply(buildPayload())
      if (!mountedRef.current || renameSessionRef.current !== mySession) return
      await onApplied()
      if (!mountedRef.current || renameSessionRef.current !== mySession) return
      onClose()
      const undo = async () => {
        if (!res?.auditId || undoingRef.current) return
        undoingRef.current = true
        try {
          await api.undoAudit(res.auditId)
          if (getCurrentLocationRef.current() === appliedLoc) {
            await onUndoReloadRef.current()
          }
          toast.success('已撤销批量重命名')
        } catch (e: any) { toast.error(`撤销失败：${e.message}`) }
        finally { undoingRef.current = false }
      }
      toast.success(`已重命名 ${res?.applied ?? applyList.length} 个文件`, {
        action: res?.auditId ? { label: '一键撤销', onClick: () => void undo() } : undefined,
      })
      if (res?.auditWarning) {
        toast.warning(res.auditWarning)
      }
    } catch (e: any) {
      if (mountedRef.current) toast.error(`重命名失败：${e.message}`)
    } finally {
      applyingRef.current = false
      if (mountedRef.current) setApplyingRename(false)
    }
  }

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3 pt-2">
        <div className="flex min-w-0 flex-1 items-center gap-3">
          <KButton variant="outline" size="sm" disabled={applyingRename} onClick={handleClose}>
            <IconArrowLeft className="h-3.5 w-3.5" /> 返回文件
          </KButton>
          <h1 className="min-w-0 flex-1 truncate text-[17px] font-semibold text-foreground" title={`批量重命名 · ${storageName} / ${pathSegs.join(' / ') || '根目录'}`}>
            批量重命名 · {storageName} / {pathSegs.join(' / ') || '根目录'}
          </h1>
        </div>
        <div className="max-w-full overflow-x-auto pb-0.5">
          <KTabs
            value={rnMode}
            onValueChange={v => { if (!applyingRename) setRnMode(v) }}
            items={[
              { value: 'meta', label: '影片匹配' },
              { value: 'template', label: '模板命名' },
              { value: 'regex', label: '正则替换' },
              { value: 'seq', label: '顺序命名' },
            ]}
          />
        </div>
      </div>

      <div className="soft-card grid overflow-hidden md:grid-cols-[310px_minmax(0,1fr)]">
        <div className="min-w-0 space-y-4 border-b border-border bg-subtle p-5 md:border-b-0 md:border-r">
          {rnMode === 'meta' && (
            <>
              <div className="space-y-1">
                <label className="text-[12.5px] font-medium text-muted-foreground">识别来源</label>
                <KSelect
                  aria-label="识别来源"
                  value={rnSource}
                  onValueChange={v => {
                    identifyReqRef.current += 1
                    setIdLoading(false)
                    setRnSource(v)
                    setIdResults([])
                    setPickedMeta(null)
                    setIdMissingKey(false)
                    setIdSearched(false)
                  }}
                  options={[
                    { value: 'tmdb', label: 'TMDB 影视库' },
                    { value: 'bangumi', label: 'Bangumi 番剧库' },
                  ]}
                />
              </div>
              <div className="grid grid-cols-[1fr_76px] gap-2">
                <KInput
                  aria-label="片名关键词"
                  value={idQuery}
                  onChange={e => setIdQuery(e.target.value)}
                  onKeyDown={e => {
                    if (e.key === 'Enter' && !idLoading) {
                      e.preventDefault()
                      void runIdentifySearch()
                    }
                  }}
                  placeholder="输入片名关键词搜索..."
                />
                <KInput
                  aria-label="年份"
                  value={idYear}
                  onChange={e => setIdYear(e.target.value)}
                  onKeyDown={e => {
                    if (e.key === 'Enter' && !idLoading) {
                      e.preventDefault()
                      void runIdentifySearch()
                    }
                  }}
                  placeholder="年份"
                  className="num"
                />
              </div>
              <KButton
                variant="primary"
                size="sm"
                className="w-full"
                disabled={idLoading}
                onClick={() => void runIdentifySearch()}
              >
                {idLoading ? '识别中...' : '搜索识别'}
              </KButton>
              {idMissingKey && (
                <div className="rounded-lg border border-[hsl(var(--warning)/0.4)] bg-[hsl(var(--warning-soft))] p-2.5 text-[12px] warning-text">
                  <div>
                    {rnSource === 'bangumi'
                      ? '「元数据管理」或「Bangumi」数据源未启用或未配置令牌，无法在线识别。'
                      : '「元数据管理」或「TMDB」数据源未启用或未配置密钥，无法在线识别。'}
                  </div>
                  <button
                    type="button"
                    onClick={() => onGoMetaPlugin(rnSource === 'bangumi' ? 'ext_meta_bangumi' : 'ext_meta_tmdb')}
                    className="mt-1 inline-flex items-center gap-0.5 font-medium underline"
                  >
                    {rnSource === 'bangumi'
                      ? '前往「插件 → Bangumi」启用或填写令牌'
                      : '前往「插件 → TMDB」启用或填写密钥'}
                    <IconChevronRight className="h-3.5 w-3.5" />
                  </button>
                </div>
              )}
              {!idMissingKey && idSearched && idResults.length === 0 && (
                <div className="rounded-lg border border-border bg-card px-3 py-3 text-center text-[12px] text-muted-foreground">
                  未找到匹配的影视条目，请尝试简化关键词或清空年份后重试。
                </div>
              )}
              {idResults.length > 0 && (
                <div className="max-h-40 space-y-1.5 overflow-y-auto">
                  {idResults.map(r => {
                    const itemKey = `${r.provider}_${r.tmdbId || r.bangumiId || r.title}`
                    const isPicked = pickedMeta !== null && `${pickedMeta.provider}_${pickedMeta.tmdbId || pickedMeta.bangumiId || pickedMeta.title}` === itemKey
                    const thumbSrc = posterProxyUrl(r.posterUrl)
                    return (
                      <button
                        key={itemKey}
                        type="button"
                        onClick={() => setPickedMeta(r)}
                        className={cn(
                          'flex w-full items-start gap-2.5 rounded-lg border p-2 text-left text-[12px]',
                          isPicked ? 'border-primary bg-primary-soft/60' : 'border-border bg-card hover:bg-subtle',
                        )}
                      >
                        {thumbSrc && !brokenThumbs.has(thumbSrc) ? (
                          <img
                            src={thumbSrc}
                            alt=""
                            onError={() => setBrokenThumbs(prev => new Set(prev).add(thumbSrc))}
                            className="h-12 w-8 shrink-0 rounded object-cover"
                          />
                        ) : (
                          <div className="grid h-12 w-8 shrink-0 place-items-center rounded bg-muted text-muted-foreground">
                            <IconVideoFile className="h-4 w-4" />
                          </div>
                        )}
                        <div className="min-w-0 flex-1">
                          <div className="truncate font-medium text-foreground">{r.title} {r.year ? `(${r.year})` : ''}</div>
                          <div className="text-[11px] text-muted-foreground num">评分 {r.rating || '-'}</div>
                        </div>
                      </button>
                    )
                  })}
                </div>
              )}
              <div className="space-y-1">
                <label htmlFor="brn-lang" className="text-[12.5px] font-medium text-muted-foreground">匹配语言</label>
                <KSelect
                  id="brn-lang"
                  aria-label="匹配语言"
                  value={rnLang}
                  onValueChange={setRnLang}
                  options={[
                    { value: 'zh-CN', label: '简体中文' },
                    { value: 'zh-TW', label: '繁体中文' },
                    { value: 'ja-JP', label: '日文原名' },
                  ]}
                />
              </div>
            </>
          )}
          {rnMode === 'template' && (
            <>
              {pickedMeta ? (
                <div className="flex items-center justify-between gap-2 rounded-lg border border-border bg-subtle/60 px-2.5 py-1.5 text-[12px]">
                  <span className="truncate text-foreground">
                    已匹配：<span className="font-medium">{pickedMeta.title}</span>
                    {pickedMeta.year ? ` (${pickedMeta.year})` : ''}
                    {pickedMeta.tmdbId ? ` · TMDB ${pickedMeta.tmdbId}` : ''}
                  </span>
                  <button
                    type="button"
                    onClick={() => setPickedMeta(null)}
                    className="shrink-0 text-[11.5px] text-muted-foreground hover:text-foreground"
                  >
                    清除
                  </button>
                </div>
              ) : (
                <p className="text-[11.5px] text-muted-foreground">
                  提示：如需自动填入单集标题 <code className="rounded bg-subtle px-1 font-mono text-[11px]">{'{episode_name}'}</code>，请先在「影片匹配」选定 TMDB 条目。
                </p>
              )}
              <div className="space-y-1">
                <label htmlFor="brn-tpl" className="text-[12.5px] font-medium text-muted-foreground">命名模板</label>
                <KTextarea
                  id="brn-tpl"
                  aria-label="命名模板"
                  value={rnTemplate}
                  onChange={e => setRnTemplate(e.target.value)}
                  className="min-h-[84px] font-mono text-[12px]"
                />
              </div>
              <div className="flex flex-wrap gap-1.5">
                {[
                  ['片名', '{title}'],
                  ['原名', '{title_original}'],
                  ['年份', '{year}'],
                  ['季集', '{se}'],
                  ['季号', '{season:2}'],
                  ['集号', '{episode:2}'],
                  ['单集名', '{ - ,episode_name}'],
                  ['画质', '{quality}'],
                  ['TMDB ID', '{tmdbid}'],
                ].map(([lbl, tok]) => (
                  <button
                    key={lbl}
                    type="button"
                    onClick={() => setRnTemplate(t => t + tok)}
                    className="rounded-md border border-border bg-card px-2 py-1 text-[12px] text-muted-foreground hover:border-primary hover:text-foreground"
                  >
                    {lbl}
                  </button>
                ))}
              </div>
              <div className="break-all rounded-lg border border-border bg-card p-2.5 font-mono text-[12px] text-muted-foreground">
                {preview[0]?.newName || '无视频文件'}
              </div>
            </>
          )}
          {rnMode === 'regex' && (
            <>
              <div className="space-y-1">
                <label htmlFor="brn-rx-find" className="text-[12.5px] font-medium text-muted-foreground">查找表达式</label>
                <KInput id="brn-rx-find" aria-label="查找表达式" className="font-mono text-[12px]" value={rnRegexFind} onChange={e => setRnRegexFind(e.target.value)} />
                {regexError && <p className="text-[12px] destructive-text">{regexError}</p>}
              </div>
              <div className="space-y-1">
                <label htmlFor="brn-rx-rep" className="text-[12.5px] font-medium text-muted-foreground">替换为</label>
                <KInput id="brn-rx-rep" aria-label="替换为" className="font-mono text-[12px]" placeholder="留空表示删除" value={rnRegexRep} onChange={e => setRnRegexRep(e.target.value)} />
              </div>
            </>
          )}
          {rnMode === 'seq' && (
            <>
              <div className="space-y-1">
                <label htmlFor="brn-seq-pre" className="text-[12.5px] font-medium text-muted-foreground">前缀</label>
                <KInput id="brn-seq-pre" aria-label="前缀" value={rnPrefix} onChange={e => setRnPrefix(e.target.value)} placeholder="例如：S01E" />
              </div>
              <div className="space-y-1">
                <label htmlFor="brn-seq-suf" className="text-[12.5px] font-medium text-muted-foreground">后缀（可选，不含扩展名）</label>
                <KInput id="brn-seq-suf" aria-label="后缀" value={rnSeqSuffix} onChange={e => setRnSeqSuffix(e.target.value)} placeholder="例如：.1080p" />
                {seqError && <p className="text-[12px] destructive-text">{seqError}</p>}
              </div>
              <div className="grid grid-cols-3 gap-2">
                <div className="space-y-1">
                  <label htmlFor="brn-seq-start" className="text-[12px] text-muted-foreground">起始</label>
                  <KInput
                    id="brn-seq-start"
                    aria-label="起始序号"
                    type="number"
                    min={0}
                    max={99999}
                    className="num"
                    value={rnStart}
                    onChange={e => setRnStart(e.target.value === '' ? '' : Number(e.target.value))}
                    onBlur={() => setRnStart(rnStart === '' || !Number.isFinite(Number(rnStart)) ? 1 : Math.max(0, Math.min(99999, Math.round(Number(rnStart)))))}
                  />
                </div>
                <div className="space-y-1">
                  <label htmlFor="brn-seq-step" className="text-[12px] text-muted-foreground">步长</label>
                  <KInput
                    id="brn-seq-step"
                    aria-label="序号步长"
                    type="number"
                    min={1}
                    max={100}
                    className="num"
                    value={rnStep}
                    onChange={e => setRnStep(e.target.value === '' ? '' : Number(e.target.value))}
                    onBlur={() => setRnStep(rnStep === '' || !Number.isFinite(Number(rnStep)) ? 1 : Math.max(1, Math.min(100, Math.round(Number(rnStep)))))}
                  />
                </div>
                <div className="space-y-1">
                  <label htmlFor="brn-seq-pad" className="text-[12px] text-muted-foreground">补零</label>
                  <KInput
                    id="brn-seq-pad"
                    aria-label="补零位数"
                    type="number"
                    min={1}
                    max={6}
                    className="num"
                    value={rnPad}
                    onChange={e => setRnPad(e.target.value === '' ? '' : Number(e.target.value))}
                    onBlur={() => setRnPad(rnPad === '' || !Number.isFinite(Number(rnPad)) ? 2 : Math.max(1, Math.min(6, Math.round(Number(rnPad)))))}
                  />
                </div>
              </div>
            </>
          )}
        </div>

        <div className="flex min-w-0 flex-col">
          <div className="flex items-center justify-between border-b border-border px-5 py-3 text-[13px]">
            <span className="font-medium text-foreground">
              {previewPending ? '预览计算中...' : `前后对比预览（${preview.length} 项）`}
            </span>
            <span className={cn('text-[12.5px] font-medium', previewError ? 'destructive-text' : previewPending ? 'text-muted-foreground' : conflicts ? 'warning-text' : 'success-text')}>
              {previewError ? '规则有误' : previewPending ? '正在请求后端' : conflicts ? `${conflicts} 处重名冲突` : '无冲突'}
            </span>
          </div>
          <div className={cn('max-h-[520px] flex-1 divide-y divide-border/70 overflow-y-auto transition-opacity', previewPending && preview.length > 0 && 'pointer-events-none opacity-65')}>
            {previewError ? (
              <div className="m-5 break-words rounded-xl border border-[hsl(var(--destructive)/0.35)] bg-[hsl(var(--destructive-soft))] px-4 py-4 text-[13px] destructive-text">
                预览计算失败：{previewError}
              </div>
            ) : previewPending && preview.length === 0 ? (
              <div className="px-5 py-14 text-center text-[13px] text-muted-foreground">
                正在根据当前规则计算重命名预览...
              </div>
            ) : preview.length === 0 ? (
              <div className="px-5 py-14 text-center text-[13px] text-muted-foreground">
                当前范围暂无可重命名的视频文件
              </div>
            ) : preview.map(p => {
              const checked = !rnSkipped.has(p.id)
              return (
                <div
                  key={p.id}
                  className={cn('flex items-start gap-3 px-5 py-3', p.conflict && 'bg-[hsl(var(--warning-soft))]')}
                >
                  <div className="pt-1">
                    <KCheckbox
                      checked={checked}
                      aria-label={`包含 ${p.oldName}`}
                      onCheckedChange={() =>
                        setRnSkipped(prev => {
                          const n = new Set(prev)
                          if (n.has(p.id)) n.delete(p.id)
                          else n.add(p.id)
                          return n
                        })
                      }
                    />
                  </div>
                  <div className="min-w-0 flex-1">
                    <div className="truncate font-mono text-[12px] text-muted-foreground">{p.oldName}</div>
                    <div className={cn('mt-0.5 flex items-center gap-1 truncate font-mono text-[12.5px]', p.conflict ? 'warning-text' : 'text-foreground')}>
                      <IconCornerDownRight className="h-3.5 w-3.5 shrink-0 opacity-65" />
                      <span className="truncate">{p.newName}{p.conflict ? '（重名）' : ''}</span>
                    </div>
                  </div>
                </div>
              )
            })}
          </div>
          <div className="flex flex-wrap items-center justify-between gap-3 border-t border-border px-5 py-3">
            <span className="text-[12px] text-muted-foreground">失败自动回滚 · 执行后支持一键撤销</span>
            <div className="flex items-center gap-2">
              <KButton variant="outline" disabled={applyingRename} onClick={handleClose}>取消</KButton>
              <KButton variant="primary" disabled={applyList.length === 0 || Boolean(regexError) || Boolean(seqError) || previewPending || Boolean(previewError) || applyingRename} onClick={applyRename}>
                {applyingRename ? '应用中...' : `应用重命名 (${applyList.length})`}
              </KButton>
            </div>
          </div>
        </div>
      </div>
    </div>
  )
}
