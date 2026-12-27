import React, { useState } from 'react'
import { AnimatePresence, motion } from 'framer-motion'
import {
  ArrowLeft,
  ClosedCaptioning,
  FilmStrip,
  FolderSimple,
  LinkSimple,
  MagicWand,
  MagnifyingGlass,
  Plus,
  X,
} from '@phosphor-icons/react'
import { toast } from 'sonner'
import { useApp, type FileEntry } from '@/data/store'
import { api, type MediaIdentifyResult } from '@/lib/api'
import { copyText } from '@/lib/utils'
import {
  ConfirmModal,
  KButton,
  KCheckbox,
  KDialog,
  KInput,
  KSelect,
  KSwitch,
  KTabs,
  SwitchRow,
} from '@/components/kit/KitPrimitives'
import { cn } from '@/lib/utils'

export function FilesView() {
  const {
    storages,
    tasks,
    filesTree,
    setFilesTree,
    addAudit,
    openNewTask,
    mediaWarp,
    backendOnline,
    setRoute,
    setSettingsTab,
  } = useApp()

  const savedBrowse = (() => {
    try { return JSON.parse(localStorage.getItem('cirro_browser_state') || '{}') } catch { return {} }
  })()

  const [storageId, setStorageId] = useState<string>(savedBrowse.storageId || 'st_123')
  const [pathSegs, setPathSegs] = useState<string[]>(Array.isArray(savedBrowse.pathSegs) ? savedBrowse.pathSegs : ['追番', '2026冬季'])
  const [liveEntries, setLiveEntries] = useState<FileEntry[] | null>(null)
  const [dirLoading, setDirLoading] = useState(false)
  const [dirError, setDirError] = useState('')
  const [search, setSearch] = useState('')
  const [sortBy, setSortBy] = useState<string>(savedBrowse.sortBy || 'name')
  const [typeFilter, setTypeFilter] = useState('all')
  const [viewMode, setViewMode] = useState('list')
  const [selected, setSelected] = useState<Set<string>>(new Set())
  const [mkdirOpen, setMkdirOpen] = useState(false)
  const [mkdirName, setMkdirName] = useState('')
  const [moveOpen, setMoveOpen] = useState(false)
  const [moveTargetStorage, setMoveTargetStorage] = useState(savedBrowse.storageId || 'st_123')
  const [moveTargetPath, setMoveTargetPath] = useState('/影视库/新归档')
  const [delConfirm, setDelConfirm] = useState(false)

  // Persist browser state across refreshes (SmartStrm v0.5.2)
  React.useEffect(() => {
    try {
      localStorage.setItem('cirro_browser_state', JSON.stringify({ storageId, pathSegs, sortBy }))
    } catch { /* ignore */ }
  }, [storageId, pathSegs, sortBy])

  // Keep storageId valid when connected to real backend
  React.useEffect(() => {
    if (storages.length > 0 && !storages.some(s => s.id === storageId)) {
      setStorageId(storages[0].id)
      setPathSegs([])
      setMoveTargetStorage(storages[0].id)
    }
  }, [storages, storageId])

  React.useEffect(() => {
    setMoveTargetStorage(storageId)
  }, [storageId])

  const reloadLiveDir = React.useCallback(() => {
    if (!backendOnline || !storageId || !storages.some(s => s.id === storageId)) return
    const p = '/' + pathSegs.join('/')
    setDirLoading(true)
    setDirError('')
    api.listFiles(storageId, p)
      .then(list => setLiveEntries(list || []))
      .catch((e: any) => {
        setLiveEntries([])
        setDirError(e?.message || '读取目录失败')
      })
      .finally(() => setDirLoading(false))
  }, [backendOnline, storageId, storages, pathSegs])

  React.useEffect(() => {
    reloadLiveDir()
  }, [reloadLiveDir])

  // Batch Rename Workbench
  const [renameOpen, setRenameOpen] = useState(false)
  const [rnMode, setRnMode] = useState('meta')
  const [rnSource, setRnSource] = useState('tmdb')
  const [rnLang, setRnLang] = useState('zh-CN')
  const [rnTemplate, setRnTemplate] = useState('{title} ({year}) - S{season:2}E{episode:2}{ - ,ep_title}')
  const [rnRegexFind, setRnRegexFind] = useState('\\[.*?\\]\\s*')
  const [rnRegexRep, setRnRegexRep] = useState('')
  const [rnPrefix, setRnPrefix] = useState('')
  const [rnSeqSuffix, setRnSeqSuffix] = useState('')
  const [rnStart, setRnStart] = useState(1)
  const [rnStep, setRnStep] = useState(1)
  const [rnPad, setRnPad] = useState(2)
  const [rnSkipped, setRnSkipped] = useState<Set<string>>(new Set())
  const [idQuery, setIdQuery] = useState('')
  const [idYear, setIdYear] = useState('')
  const [idLoading, setIdLoading] = useState(false)
  const [idMissingKey, setIdMissingKey] = useState(false)
  const [idResults, setIdResults] = useState<MediaIdentifyResult[]>([])
  const [pickedMeta, setPickedMeta] = useState<MediaIdentifyResult | null>(null)
  const [serverPreview, setServerPreview] = useState<Array<{ id: string; path: string; oldName: string; newName: string; conflict: boolean }> | null>(null)

  const dirKey = `${storageId}:/${pathSegs.join('/')}`
  const rawItems: FileEntry[] = backendOnline
    ? (liveEntries || [])
    : filesTree[dirKey] || [
        { id: 'fx1', name: '示例影片.2025.2160p.mkv', isDir: false, size: '18.4 GB', mtime: '今天 10:12', kind: 'video' },
        { id: 'fx2', name: '示例影片.zh-Hans.srt', isDir: false, size: '94 KB', mtime: '今天 10:14', kind: 'sub' },
      ]

  const curStorageName = storages.find(s => s.id === storageId)?.name || '存储'

  let regexError = ''
  if (rnMode === 'regex' && rnRegexFind) {
    try { new RegExp(rnRegexFind, 'g') } catch { regexError = '查找规则格式有误，请检查括号或转义符' }
  }

  const getRenameTargets = () => {
    const allVideos = rawItems.filter(f => !f.isDir && f.kind === 'video')
    if (selected.size > 0) {
      const picked = allVideos.filter(f => selected.has(f.id))
      if (picked.length > 0) return picked
    }
    return allVideos
  }

  const curRenamePayload = () => {
    const videos = getRenameTargets()
    return {
      storageId,
      dirPath: '/' + pathSegs.join('/'),
      mode: rnMode,
      template: rnTemplate,
      regexFind: rnRegexFind,
      regexRep: rnRegexRep,
      seqPrefix: rnPrefix,
      seqSuffix: rnSeqSuffix,
      seqStart: Number(rnStart) || 1,
      seqStep: Math.max(1, Number(rnStep) || 1),
      seqPad: Math.max(1, Number(rnPad) || 2),
      pickedTitle: pickedMeta?.title || '',
      pickedOriginalTitle: pickedMeta?.originalTitle || '',
      pickedYear: pickedMeta?.year || '',
      pickedTmdbId: pickedMeta?.tmdbId || 0,
      skipIds: [...rnSkipped],
      files: videos.map(v => ({ id: v.id, name: v.name, path: v.path || '/' + [...pathSegs, v.name].join('/') })),
    }
  }

  React.useEffect(() => {
    if (!renameOpen || !backendOnline || regexError) {
      setServerPreview(null)
      return
    }
    const timer = setTimeout(() => {
      api.renamePreview(curRenamePayload())
        .then(rows => setServerPreview(Array.isArray(rows) ? rows : []))
        .catch(() => {})
    }, 180)
    return () => clearTimeout(timer)
  }, [renameOpen, backendOnline, rnMode, rnTemplate, rnRegexFind, rnRegexRep, rnPrefix, rnSeqSuffix, rnStart, rnStep, rnPad, pickedMeta, rawItems.length, regexError])

  const computeRename = () => {
    if (backendOnline && serverPreview) return serverPreview
    const videos = getRenameTargets()
    const seen = new Map<string, number>()
    let seq = Number(rnStart) || 1
    const rows = videos.map(f => {
      const idx = f.name.lastIndexOf('.')
      const ext = idx > -1 ? f.name.slice(idx) : ''
      const stem = idx > -1 ? f.name.slice(0, idx) : f.name
      const title = pickedMeta?.title || f.title || stem
      const origTitle = pickedMeta?.originalTitle || title
      const year = pickedMeta?.year || f.year || ''
      const tmdbid = pickedMeta?.tmdbId ? String(pickedMeta.tmdbId) : ''
      const ep = f.ep || seq
      const epTitle = f.epTitle || ''
      const quality = f.quality || ''
      let next = f.name
      if (rnMode === 'meta') {
        next = `${title}${year ? ` (${year})` : ''} - S01E${String(ep).padStart(2, '0')}${epTitle ? ' - ' + epTitle : ''}${quality ? ` [${quality}]` : ''}${ext}`
      } else if (rnMode === 'template') {
        next =
          rnTemplate
            .replace(/\{title\}/g, title)
            .replace(/\{title_original\}/g, origTitle)
            .replace(/\{orig\}/g, stem)
            .replace(/\{year\}/g, year)
            .replace(/\{tmdbid\}/g, tmdbid)
            .replace(/\{season:(\d+)\}/g, (_, n) => '1'.padStart(Number(n), '0'))
            .replace(/\{episode:(\d+)\}/g, (_, n) => String(ep).padStart(Number(n), '0'))
            .replace(/\{quality\}/g, quality)
            .replace(/\{([^},]*),\s*(?:ep_title|episode_name)\}/g, (_, pre) => (epTitle ? pre + epTitle : ''))
            .trim() + ext
      } else if (rnMode === 'regex') {
        if (!regexError && rnRegexFind) {
          next = stem.replace(new RegExp(rnRegexFind, 'g'), rnRegexRep).trim() + ext
        }
      } else {
        const cur = seq
        seq += Math.max(1, Number(rnStep) || 1)
        next = `${rnPrefix}${String(cur).padStart(Math.max(1, Number(rnPad) || 2), '0')}${rnSeqSuffix}${ext}`
      }
      seen.set(next, (seen.get(next) || 0) + 1)
      return { id: f.id, path: f.path || '/' + [...pathSegs, f.name].join('/'), oldName: f.name, newName: next }
    })
    return rows.map(r => ({ ...r, conflict: (seen.get(r.newName) || 0) > 1 }))
  }

  if (renameOpen) {
    const preview = computeRename()
    const conflicts = preview.filter(p => p.conflict).length
    const applyList = preview.filter(p => !p.conflict && !rnSkipped.has(p.id) && p.oldName !== p.newName)

    const applyRename = async () => {
      if (backendOnline) {
        try {
          const res = await api.renameApply(curRenamePayload())
          reloadLiveDir()
          setRenameOpen(false)
          const undo = async () => {
            if (!res?.auditId) return
            try {
              await api.undoAudit(res.auditId)
              reloadLiveDir()
              toast.success('已撤销批量重命名')
            } catch (e: any) { toast.error(`撤销失败：${e.message}`) }
          }
          toast.success(`已重命名 ${res?.applied ?? applyList.length} 个文件`, {
            action: res?.auditId ? { label: '一键撤销', onClick: () => void undo() } : undefined,
          })
        } catch (e: any) {
          toast.error(`重命名失败：${e.message}`)
        }
        return
      }
      const snap = rawItems.map(x => ({ ...x }))
      const map = new Map(applyList.map(p => [p.id, p.newName]))
      setFilesTree(prev => ({
        ...prev,
        [dirKey]: (prev[dirKey] || rawItems).map(f => (map.has(f.id) ? { ...f, name: map.get(f.id)! } : f)),
      }))
      const undo = () => {
        setFilesTree(prev => ({ ...prev, [dirKey]: snap }))
        toast.success('已撤销批量重命名')
      }
      addAudit(`批量重命名「${pathSegs[pathSegs.length - 1] || '当前目录'}」（${applyList.length} 项）`, curStorageName, true, undo)
      setRenameOpen(false)
      toast.success(`已重命名 ${applyList.length} 个文件`, {
        action: { label: '一键撤销', onClick: undo },
      })
    }

    return (
      <div className="space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-3 pt-2">
          <div className="flex items-center gap-3 min-w-0">
            <KButton variant="outline" size="sm" onClick={() => setRenameOpen(false)}>
              <ArrowLeft className="h-3.5 w-3.5" /> 返回文件
            </KButton>
            <h1 className="truncate text-[17px] font-semibold text-foreground">
              批量重命名 · {curStorageName} / {pathSegs.join(' / ') || '根目录'}
            </h1>
          </div>
          <KTabs
            value={rnMode}
            onValueChange={setRnMode}
            items={[
              { value: 'meta', label: '影视识别' },
              { value: 'template', label: '模板命名' },
              { value: 'regex', label: '正则替换' },
              { value: 'seq', label: '顺序命名' },
            ]}
          />
        </div>

        <div className="soft-card grid overflow-hidden md:grid-cols-[310px_minmax(0,1fr)]">
          <div className="space-y-4 border-b border-border bg-subtle p-5 md:border-b-0 md:border-r">
            {rnMode === 'meta' && (
              <>
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">识别来源</label>
                  <KSelect
                    value={rnSource}
                    onValueChange={setRnSource}
                    options={[
                      { value: 'tmdb', label: 'TMDB 影视库' },
                      { value: 'bangumi', label: 'Bangumi 番剧库' },
                    ]}
                  />
                </div>
                <div className="grid grid-cols-[1fr_76px] gap-2">
                  <KInput value={idQuery} onChange={e => setIdQuery(e.target.value)} placeholder="手动输入片名搜索..." />
                  <KInput value={idYear} onChange={e => setIdYear(e.target.value)} placeholder="年份" className="num" />
                </div>
                <KButton
                  variant="primary"
                  size="sm"
                  className="w-full"
                  disabled={idLoading}
                  onClick={async () => {
                    const q = idQuery.trim() || pathSegs[pathSegs.length - 1] || 'Frieren'
                    setIdLoading(true)
                    setIdMissingKey(false)
                    try {
                      if (backendOnline) {
                        const res = await api.identifyMedia({ source: rnSource, query: q, year: idYear.trim(), lang: rnLang })
                        if (res.missingKey) {
                          setIdMissingKey(true)
                          setIdResults([])
                        } else {
                          setIdResults(res.results || [])
                          if (res.results?.length) setPickedMeta(res.results[0])
                        }
                      } else {
                        const demo: MediaIdentifyResult[] = [{ provider: rnSource, tmdbId: 209867, mediaType: 'tv', title: q, originalTitle: 'Sousou no Frieren', year: idYear || '2023', rating: '8.9', overview: '预览模式示例识别结果', posterUrl: '' }]
                        setIdResults(demo)
                        setPickedMeta(demo[0])
                      }
                    } catch (e: any) {
                      toast.error(`识别失败：${e.message}`)
                    } finally {
                      setIdLoading(false)
                    }
                  }}
                >
                  {idLoading ? '识别中...' : '搜索识别'}
                </KButton>
                {idMissingKey && (
                  <div className="rounded-lg border border-[hsl(var(--warning)/0.4)] bg-[hsl(var(--warning-soft))] p-2.5 text-[12px] warning-text">
                    <div>未配置 TMDB API 密钥，无法在线识别。</div>
                    <button
                      type="button"
                      onClick={() => { setRenameOpen(false); setRoute('settings'); setSettingsTab('metadata') }}
                      className="mt-1 font-medium underline"
                    >
                      前往「设置 → 影视识别」填写密钥 →
                    </button>
                  </div>
                )}
                {idResults.length > 0 && (
                  <div className="max-h-40 space-y-1.5 overflow-y-auto">
                    {idResults.map(r => (
                      <button
                        key={`${r.provider}_${r.tmdbId}_${r.title}`}
                        type="button"
                        onClick={() => setPickedMeta(r)}
                        className={cn(
                          'flex w-full items-start gap-2.5 rounded-lg border p-2 text-left text-[12px]',
                          pickedMeta?.tmdbId === r.tmdbId ? 'border-primary bg-primary-soft/60' : 'border-border bg-card hover:bg-subtle',
                        )}
                      >
                        {r.posterUrl ? <img src={r.posterUrl} alt="" className="h-12 w-8 shrink-0 rounded object-cover" /> : null}
                        <div className="min-w-0 flex-1">
                          <div className="truncate font-medium text-foreground">{r.title} {r.year ? `(${r.year})` : ''}</div>
                          <div className="text-[11px] text-muted-foreground num">评分 {r.rating || '-'}</div>
                        </div>
                      </button>
                    ))}
                  </div>
                )}
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">匹配语言</label>
                  <KSelect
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
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">命名模板</label>
                  <textarea
                    value={rnTemplate}
                    onChange={e => setRnTemplate(e.target.value)}
                    className="min-h-[84px] w-full rounded-lg border border-input bg-card p-2.5 font-mono text-[12px] focus:border-primary focus:outline-none"
                  />
                </div>
                <div className="flex flex-wrap gap-1.5">
                  {[
                    ['片名', '{title}'],
                    ['原名', '{title_original}'],
                    ['年份', '{year}'],
                    ['季号', '{season:2}'],
                    ['集号', '{episode:2}'],
                    ['集标题', '{.,episode_name}'],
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
                <div className="rounded-lg border border-border bg-card p-2.5 font-mono text-[12px] text-muted-foreground break-all">
                  {preview[0]?.newName || '无视频文件'}
                </div>
              </>
            )}
            {rnMode === 'regex' && (
              <>
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">查找表达式</label>
                  <KInput className="font-mono text-[12px]" value={rnRegexFind} onChange={e => setRnRegexFind(e.target.value)} />
                  {regexError && <p className="text-[12px] destructive-text">{regexError}</p>}
                </div>
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">替换为</label>
                  <KInput className="font-mono text-[12px]" placeholder="留空表示删除" value={rnRegexRep} onChange={e => setRnRegexRep(e.target.value)} />
                </div>
              </>
            )}
            {rnMode === 'seq' && (
              <>
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">前缀</label>
                  <KInput value={rnPrefix} onChange={e => setRnPrefix(e.target.value)} placeholder="例如：S01E" />
                </div>
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">后缀（可选，不含扩展名）</label>
                  <KInput value={rnSeqSuffix} onChange={e => setRnSeqSuffix(e.target.value)} placeholder="例如：.1080p" />
                </div>
                <div className="grid grid-cols-3 gap-2">
                  <div className="space-y-1">
                    <label className="text-[12px] text-muted-foreground">起始</label>
                    <KInput type="number" className="num" value={rnStart} onChange={e => setRnStart(Number(e.target.value))} />
                  </div>
                  <div className="space-y-1">
                    <label className="text-[12px] text-muted-foreground">步长</label>
                    <KInput type="number" className="num" value={rnStep} onChange={e => setRnStep(Number(e.target.value))} />
                  </div>
                  <div className="space-y-1">
                    <label className="text-[12px] text-muted-foreground">补零</label>
                    <KInput type="number" className="num" value={rnPad} onChange={e => setRnPad(Number(e.target.value))} />
                  </div>
                </div>
              </>
            )}
          </div>

          <div className="flex min-w-0 flex-col">
            <div className="flex items-center justify-between border-b border-border px-5 py-3 text-[13px]">
              <span className="font-medium text-foreground">前后对比预览（{preview.length} 项）</span>
              <span className={cn('text-[12.5px] font-medium', conflicts ? 'warning-text' : 'success-text')}>
                {conflicts ? `${conflicts} 处重名冲突` : '无冲突'}
              </span>
            </div>
            <div className="flex-1 divide-y divide-border/70">
              {preview.map(p => {
                const checked = !rnSkipped.has(p.id) && !p.conflict
                return (
                  <div
                    key={p.id}
                    className={cn('flex items-start gap-3 px-5 py-3', p.conflict && 'bg-[hsl(var(--warning-soft))]')}
                  >
                    <div className="pt-1">
                      <KCheckbox
                        checked={checked}
                        disabled={p.conflict}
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
                      <div className={cn('mt-0.5 truncate font-mono text-[12.5px]', p.conflict ? 'warning-text' : 'text-foreground')}>
                        ↳ {p.newName}
                        {p.conflict ? '（重名）' : ''}
                      </div>
                    </div>
                  </div>
                )
              })}
            </div>
            <div className="flex flex-wrap items-center justify-between gap-3 border-t border-border px-5 py-3">
              <span className="text-[12px] text-muted-foreground">失败自动回滚 · 执行后支持一键撤销</span>
              <div className="flex items-center gap-2">
                <KButton variant="outline" onClick={() => setRenameOpen(false)}>取消</KButton>
                <KButton variant="primary" disabled={applyList.length === 0 || Boolean(regexError)} onClick={applyRename}>
                  应用重命名 ({applyList.length})
                </KButton>
              </div>
            </div>
          </div>
        </div>
      </div>
    )
  }

  let items = [...rawItems]
  if (typeFilter !== 'all') items = items.filter(i => (typeFilter === 'folder' ? i.isDir : i.kind === typeFilter))
  if (search.trim()) items = items.filter(i => i.name.toLowerCase().includes(search.trim().toLowerCase()))
  items.sort((a, b) => {
    if (a.isDir !== b.isDir) return a.isDir ? -1 : 1
    if (sortBy === 'size') return (b.sizeBytes ?? 0) - (a.sizeBytes ?? 0)
    if (sortBy === 'mtime') return (b.mtimeNs ?? 0) - (a.mtimeNs ?? 0) || b.mtime.localeCompare(a.mtime)
    return a.name.localeCompare(b.name)
  })

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-end justify-between gap-3 pt-2">
        <div>
          <h1 className="text-[22px] font-semibold tracking-tight text-foreground">文件</h1>
          <div className="mt-1 flex flex-wrap items-center gap-1 text-[13px] text-muted-foreground">
            <button
              type="button"
              onClick={() => { setPathSegs([]); setSelected(new Set()) }}
              className="hover:text-foreground"
            >
              根目录
            </button>
            {pathSegs.map((seg, i) => (
              <React.Fragment key={seg + i}>
                <span className="opacity-50">/</span>
                <button
                  type="button"
                  onClick={() => { setPathSegs(pathSegs.slice(0, i + 1)); setSelected(new Set()) }}
                  className={cn(i === pathSegs.length - 1 ? 'font-medium text-foreground' : 'hover:text-foreground')}
                >
                  {seg}
                </button>
              </React.Fragment>
            ))}
          </div>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          {(() => {
            const curPath = '/' + pathSegs.join('/')
            const matchedTask = tasks.find(t => {
              if (t.srcStorage !== storageId) return false
              const base = (t.srcPath || '/').replace(/\/+$/, '') || '/'
              return base === '/' || curPath === base || curPath.startsWith(base + '/')
            })
            return matchedTask ? (
              <KButton
                variant="outline"
                size="sm"
                onClick={async () => {
                  const sub = curPath.replace(matchedTask.srcPath.replace(/\/$/, ''), '').replace(/^\//, '')
                  if (backendOnline) {
                    try { await api.runPipeline(matchedTask.id, { subpath: sub }) } catch (e: any) { toast.error(e.message); return }
                  }
                  toast.success(`已运行「${matchedTask.name}」当前目录`)
                }}
              >
                运行当前目录
              </KButton>
            ) : null
          })()}
          <KButton variant="outline" size="sm" onClick={() => void copyText('/' + pathSegs.join('/'), '已复制当前路径')}>
            复制路径
          </KButton>
          <KButton variant="outline" size="sm" onClick={() => setMkdirOpen(true)}>
            <Plus className="h-3.5 w-3.5" /> 新建目录
          </KButton>
          <KButton
            variant="outline"
            size="sm"
            onClick={() => {
              setRnSkipped(new Set())
              setPickedMeta(null)
              setIdResults([])
              setServerPreview(null)
              setRenameOpen(true)
            }}
          >
            <MagicWand className="h-3.5 w-3.5" /> 批量重命名
          </KButton>
          <KButton
            variant="primary"
            size="sm"
            onClick={() =>
              openNewTask({
                name: `${pathSegs[pathSegs.length - 1] || '目录'} 入库`,
                srcStorage: storageId,
                srcPath: '/' + pathSegs.join('/'),
              })
            }
          >
            以此新建任务
          </KButton>
        </div>
      </div>

      {/* Controls */}
      <div className="flex flex-wrap items-center gap-2">
        <div className="w-40">
          <KSelect
            value={storageId}
            onValueChange={v => { setStorageId(v); setPathSegs([]); setSelected(new Set()) }}
            options={storages.map(s => ({ value: s.id, label: s.name }))}
            footerAction={{ label: '管理存储连接...', onClick: () => { setRoute('settings'); setSettingsTab('storage') } }}
          />
        </div>
        <div className="relative min-w-[180px] flex-1">
          <MagnifyingGlass className="pointer-events-none absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-muted-foreground/70" />
          <KInput value={search} onChange={e => setSearch(e.target.value)} placeholder="筛选文件..." className="pl-9" />
        </div>
        <div className="w-24">
          <KSelect
            value={sortBy}
            onValueChange={setSortBy}
            options={[
              { value: 'name', label: '名称' },
              { value: 'size', label: '大小' },
              { value: 'mtime', label: '时间' },
            ]}
          />
        </div>
        <div className="w-24">
          <KSelect
            value={typeFilter}
            onValueChange={setTypeFilter}
            options={[
              { value: 'all', label: '全部' },
              { value: 'folder', label: '文件夹' },
              { value: 'video', label: '视频' },
              { value: 'sub', label: '字幕' },
            ]}
          />
        </div>
        <span className="text-[12px] text-muted-foreground num">
          共 {rawItems.length} 项{items.length !== rawItems.length ? ` · 筛选 ${items.length} 项` : ''}
        </span>
        <KTabs
          value={viewMode}
          onValueChange={setViewMode}
          items={[
            { value: 'list', label: '列表' },
            { value: 'grid', label: '封面' },
          ]}
          className="ml-auto"
        />
      </div>

      {/* File List / Grid */}
      <div className="soft-card overflow-hidden">
        {dirLoading ? (
          <div className="py-14 text-center text-[13px] text-muted-foreground">正在读取目录...</div>
        ) : dirError ? (
          <div className="flex flex-col items-center gap-3 py-14 text-center">
            <div className="text-[13.5px] font-medium destructive-text">读取目录失败：{dirError}</div>
            <div className="flex gap-2">
              <KButton variant="outline" size="sm" onClick={reloadLiveDir}>重新加载</KButton>
              <KButton variant="ghost" size="sm" onClick={() => { setRoute('settings'); setSettingsTab('storage') }}>检查存储连接</KButton>
            </div>
          </div>
        ) : items.length === 0 ? (
          <div className="flex flex-col items-center gap-2 py-14 text-center text-[13px] text-muted-foreground">
            <FolderSimple className="h-8 w-8 text-muted-foreground/50" weight="duotone" />
            <span>{search.trim() || typeFilter !== 'all' ? '未找到匹配的文件或目录' : '该目录下暂无文件'}</span>
            {search.trim() || typeFilter !== 'all' ? (
              <KButton variant="outline" size="sm" onClick={() => { setSearch(''); setTypeFilter('all') }}>清空筛选</KButton>
            ) : (
              <KButton variant="outline" size="sm" onClick={() => setMkdirOpen(true)}>新建文件夹</KButton>
            )}
          </div>
        ) : viewMode === 'list' ? (
          <div className="divide-y divide-border/75">
            {items.map(f => {
              const checked = selected.has(f.id)
              return (
                <div
                  key={f.id}
                  className="grid grid-cols-[24px_32px_minmax(0,1fr)_36px] items-center gap-3 px-4 py-2.5 transition-colors hover:bg-subtle sm:grid-cols-[24px_32px_minmax(0,1fr)_84px_110px_36px]"
                >
                  <KCheckbox
                    checked={checked}
                    onCheckedChange={() =>
                      setSelected(prev => {
                        const n = new Set(prev)
                        if (n.has(f.id)) n.delete(f.id)
                        else n.add(f.id)
                        return n
                      })
                    }
                  />
                  <div className="grid h-8 w-8 place-items-center text-muted-foreground">
                    {f.isDir ? <FolderSimple className="h-[19px] w-[19px] primary-text" weight="duotone" /> : f.kind === 'video' ? <FilmStrip className="h-[18px] w-[18px]" weight="duotone" /> : <ClosedCaptioning className="h-[18px] w-[18px]" />}
                  </div>
                  <button
                    type="button"
                    onClick={() => {
                      if (f.isDir) {
                        setPathSegs(p => [...p, f.name])
                        setSelected(new Set())
                      } else {
                        setSelected(prev => {
                          const n = new Set(prev)
                          if (n.has(f.id)) n.delete(f.id)
                          else n.add(f.id)
                          return n
                        })
                      }
                    }}
                    className={cn('truncate text-left text-[13.5px] text-foreground', f.isDir ? 'font-medium hover:underline' : 'hover:text-[var(--primary-text)]')}
                  >
                    {f.name}
                  </button>
                  <span className="hidden text-right text-[12.5px] text-muted-foreground num sm:block">{f.size}</span>
                  <span className="hidden text-right text-[12.5px] text-muted-foreground num sm:block">{f.mtime}</span>
                  <div className="flex justify-end">
                    {!f.isDir && (
                      <KButton
                        variant="ghost"
                        size="icon"
                        title="复制 STRM 地址"
                        onClick={async () => {
                          const fullPath = f.path || '/' + [...pathSegs, f.name].join('/')
                          if (backendOnline) {
                            try {
                              const res = await api.getStrmUrl(storageId, fullPath, f.fileId, mediaWarp.linkMode || 'fileid')
                              void copyText(res.url, '已复制 STRM 地址')
                              return
                            } catch { /* fallback */ }
                          }
                          void copyText(`${mediaWarp.baseUrl.replace(/\/$/, '')}/play/path/${storageId}/${encodeURIComponent(f.name)}`, '已复制 STRM 地址')
                        }}
                      >
                        <LinkSimple className="h-3.5 w-3.5" />
                      </KButton>
                    )}
                  </div>
                </div>
              )
            })}
          </div>
        ) : (
          <div className="grid grid-cols-2 gap-3 p-4 sm:grid-cols-4">
            {items.map(f => {
              const checked = selected.has(f.id)
              return (
                <div
                  key={f.id}
                  onClick={() => f.isDir ? setPathSegs(p => [...p, f.name]) : setSelected(prev => { const n = new Set(prev); if (n.has(f.id)) n.delete(f.id); else n.add(f.id); return n })}
                  className={cn(
                    'relative flex cursor-pointer flex-col gap-2 rounded-xl border bg-subtle p-3 text-left transition-colors hover:border-primary/40',
                    checked ? 'border-primary bg-primary-soft/40' : 'border-border',
                  )}
                >
                  <div className="absolute left-2.5 top-2.5 z-10" onClick={e => e.stopPropagation()}>
                    <KCheckbox checked={checked} onCheckedChange={() => setSelected(prev => { const n = new Set(prev); if (n.has(f.id)) n.delete(f.id); else n.add(f.id); return n })} />
                  </div>
                  <div className="grid h-20 place-items-center overflow-hidden rounded-lg bg-card text-muted-foreground">
                    {f.thumbUrl ? (
                      <img src={f.thumbUrl} alt={f.name} className="h-full w-full object-cover" loading="lazy" />
                    ) : f.isDir ? (
                      <FolderSimple className="h-6 w-6 primary-text" weight="duotone" />
                    ) : f.kind === 'video' ? (
                      <FilmStrip className="h-6 w-6" weight="duotone" />
                    ) : (
                      <ClosedCaptioning className="h-6 w-6" />
                    )}
                  </div>
                  <span className="truncate text-[13px] font-medium text-foreground">{f.name}</span>
                  <span className="text-[11.5px] text-muted-foreground num">{f.size} · {f.mtime}</span>
                </div>
              )
            })}
          </div>
        )}
      </div>

      {/* Bulk Action Bar with smooth entrance/exit */}
      <AnimatePresence>
        {selected.size > 0 && (
          <motion.div
            initial={{ opacity: 0, y: 12 }}
            animate={{ opacity: 1, y: 0 }}
            exit={{ opacity: 0, y: 12 }}
            transition={{ duration: 0.18, ease: [0.23, 1, 0.32, 1] }}
            className="fixed bottom-20 left-1/2 z-40 flex max-w-[calc(100vw-24px)] -translate-x-1/2 items-center gap-1.5 overflow-x-auto whitespace-nowrap rounded-full border border-border bg-card px-3.5 py-1.5 shadow-xl sm:bottom-6 sm:gap-2 sm:px-4"
          >
            <span className="text-[13px] font-medium primary-text num">已选 {selected.size} 项</span>
            <KButton variant="ghost" size="sm" onClick={() => setRenameOpen(true)}>批量重命名</KButton>
            <KButton variant="ghost" size="sm" onClick={() => setMoveOpen(true)}>移动到</KButton>
            <KButton variant="dangerSoft" size="sm" onClick={() => setDelConfirm(true)}>删除</KButton>
            <KButton variant="ghost" size="icon" onClick={() => setSelected(new Set())}>
              <X className="h-3.5 w-3.5" />
            </KButton>
          </motion.div>
        )}
      </AnimatePresence>

      {/* Move to Folder Dialog */}
      <KDialog
        open={moveOpen}
        onOpenChange={setMoveOpen}
        title={`移动 ${selected.size} 个项目`}
        className="!w-[min(440px,calc(100vw-24px))]"
        footer={
          <>
            <span />
            <div className="flex gap-2">
              <KButton variant="outline" onClick={() => setMoveOpen(false)}>取消</KButton>
              <KButton
                variant="primary"
                onClick={async () => {
                  const chosen = rawItems.filter(f => selected.has(f.id))
                  if (backendOnline) {
                    if (moveTargetStorage !== storageId) {
                      toast.warning('当前仅支持在同一存储内移动文件，请保持目标存储与当前存储一致')
                      return
                    }
                    try {
                      const paths = chosen.map(f => f.path || '/' + [...pathSegs, f.name].join('/'))
                      await api.moveFiles(storageId, paths, moveTargetPath || '/')
                      reloadLiveDir()
                      setSelected(new Set())
                      setMoveOpen(false)
                      toast.success(`已移动 ${paths.length} 项至 ${moveTargetPath}`)
                    } catch (e: any) { toast.error(`移动失败：${e.message}`) }
                    return
                  }
                  const snap = [...rawItems]
                  const movingCount = selected.size
                  const destName = storages.find(s => s.id === moveTargetStorage)?.name || '目标存储'
                  setFilesTree(prev => ({
                    ...prev,
                    [dirKey]: (prev[dirKey] || rawItems).filter(f => !selected.has(f.id)),
                  }))
                  const undo = () => {
                    setFilesTree(prev => ({ ...prev, [dirKey]: snap }))
                    toast.success('已撤销文件移动')
                  }
                  addAudit(`移动了 ${movingCount} 项至 ${destName} ${moveTargetPath}`, curStorageName, true, undo)
                  setSelected(new Set())
                  setMoveOpen(false)
                  toast.success(`已移动 ${movingCount} 项至 ${destName}`, {
                    action: { label: '一键撤销', onClick: undo },
                  })
                }}
              >
                确认移动
              </KButton>
            </div>
          </>
        }
      >
        <div className="space-y-3 p-5">
          <div className="space-y-1">
            <label className="text-[12.5px] font-medium text-muted-foreground">目标存储（当前仅支持在同一存储内移动）</label>
            <KSelect
              disabled={backendOnline}
              value={moveTargetStorage}
              onValueChange={setMoveTargetStorage}
              options={storages.map(s => ({ value: s.id, label: s.name }))}
            />
          </div>
          <div className="space-y-1">
            <label className="text-[12.5px] font-medium text-muted-foreground">目标目录路径</label>
            <KInput
              className="font-mono text-[12.5px]"
              value={moveTargetPath}
              onChange={e => setMoveTargetPath(e.target.value)}
            />
          </div>
        </div>
      </KDialog>

      <KDialog
        open={mkdirOpen}
        onOpenChange={setMkdirOpen}
        title="新建文件夹"
        className="!w-[min(400px,calc(100vw-24px))]"
        footer={
          <>
            <span />
            <div className="flex gap-2">
              <KButton variant="outline" onClick={() => setMkdirOpen(false)}>取消</KButton>
              <KButton
                variant="primary"
                onClick={async () => {
                  const v = mkdirName.trim()
                  if (!v) { toast.error('请输入文件夹名称'); return }
                  if (backendOnline) {
                    try {
                      await api.mkdir(storageId, '/' + [...pathSegs, v].join('/'))
                      reloadLiveDir()
                      toast.success(`已创建「${v}」`)
                    } catch (e: any) { toast.error(e.message); return }
                  } else {
                    setFilesTree(prev => ({
                      ...prev,
                      [dirKey]: [{ id: 'f_' + Date.now(), name: v, isDir: true, size: '0 项', mtime: '刚刚', kind: 'folder' }, ...(prev[dirKey] || rawItems)],
                    }))
                    toast.success(`已创建「${v}」`)
                  }
                  setMkdirName('')
                  setMkdirOpen(false)
                }}
              >
                创建
              </KButton>
            </div>
          </>
        }
      >
        <div className="px-5 py-5">
          <KInput value={mkdirName} onChange={e => setMkdirName(e.target.value)} placeholder="输入文件夹名称" />
        </div>
      </KDialog>

      <ConfirmModal
        open={delConfirm}
        title="确认安全删除"
        desc={`将删除选中的 ${selected.size} 个文件/文件夹。请确认影响范围后再执行。`}
        confirmText={`删除 ${selected.size} 项`}
        danger
        onCancel={() => setDelConfirm(false)}
        onConfirm={async () => {
          const chosen = rawItems.filter(f => selected.has(f.id))
          if (backendOnline) {
            try {
              const paths = chosen.map(f => f.path || '/' + [...pathSegs, f.name].join('/'))
              await api.removeFiles(storageId, paths)
              reloadLiveDir()
              setSelected(new Set())
              setDelConfirm(false)
              toast.success(`已删除 ${paths.length} 项`)
            } catch (e: any) { toast.error(`删除失败：${e.message}`) }
            return
          }
          const n = selected.size
          setFilesTree(prev => ({
            ...prev,
            [dirKey]: (prev[dirKey] || rawItems).filter(f => !selected.has(f.id)),
          }))
          setSelected(new Set())
          setDelConfirm(false)
          addAudit(`删除了 ${n} 个文件项`, curStorageName)
          toast.success(`已删除 ${n} 项`)
        }}
      />
    </div>
  )
}
