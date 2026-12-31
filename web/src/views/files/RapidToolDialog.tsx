import React, { useEffect, useRef, useState } from 'react'
import { toast } from 'sonner'
import type { StorageConn } from '@/data/store'
import { api, type RapidUploadLocalResult } from '@/lib/api'
import { cn, copyText, triggerTextFileDownload } from '@/lib/utils'
import {
  KButton,
  KDialog,
  KPathInput,
  KSelect,
  KTabs,
  KTextarea,
  SwitchRow,
} from '@/components/kit/KitPrimitives'

export function RapidToolDialog({
  open,
  onOpenChange,
  storageId,
  storageName,
  pathSegs,
  canRapidUpload,
  localStorages,
  selectedPaths,
  onChanged,
}: {
  open: boolean
  onOpenChange: (v: boolean) => void
  storageId: string
  storageName: string
  pathSegs: string[]
  canRapidUpload: boolean
  localStorages: StorageConn[]
  selectedPaths: string[]
  onChanged: () => void
}) {
  const [rapidTab, setRapidTab] = useState<'import' | 'export' | 'upload'>('import')
  const [rapidManifest, setRapidManifest] = useState('')
  const [rapidResults, setRapidResults] = useState<Array<{ name: string; dstDir: string; matched: boolean; skipped?: boolean; fileId?: string; error?: string }>>([])
  const [rapidExportCas, setRapidExportCas] = useState('')
  const [rapidExportLines, setRapidExportLines] = useState('')
  const [rapidExportTruncated, setRapidExportTruncated] = useState(false)
  const [rapidSrcStorageId, setRapidSrcStorageId] = useState('')
  const [rapidSrcPath, setRapidSrcPath] = useState('')
  const [rapidAllowRealUpload, setRapidAllowRealUpload] = useState(false)
  const [rapidUploadResult, setRapidUploadResult] = useState<RapidUploadLocalResult | null>(null)
  const [rapidBusy, setRapidBusy] = useState(false)
  const [rapidWriting, setRapidWriting] = useState(false)

  const reqRef = useRef(0)
  const writingRef = useRef(false)
  const exportingRef = useRef(false)
  const mountedRef = useRef(true)
  const storageIdRef = useRef(storageId)
  storageIdRef.current = storageId

  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
      reqRef.current += 1
    }
  }, [])

  useEffect(() => {
    if (localStorages.length > 0 && !localStorages.some(s => s.id === rapidSrcStorageId)) {
      setRapidSrcStorageId(localStorages[0].id)
    }
  }, [localStorages, rapidSrcStorageId])

  useEffect(() => {
    reqRef.current += 1
    writingRef.current = false
    exportingRef.current = false
    setRapidBusy(false)
    setRapidWriting(false)
    setRapidManifest('')
    setRapidResults([])
    setRapidExportCas('')
    setRapidExportLines('')
    setRapidExportTruncated(false)
    setRapidUploadResult(null)
  }, [storageId])

  const pathKey = pathSegs.join('/')
  useEffect(() => {
    setRapidExportCas('')
    setRapidExportLines('')
    setRapidExportTruncated(false)
  }, [pathKey])

  useEffect(() => {
    reqRef.current += 1
    writingRef.current = false
    exportingRef.current = false
    setRapidBusy(false)
    setRapidWriting(false)
    if (!open) return
    setRapidManifest('')
    setRapidResults([])
    setRapidExportCas('')
    setRapidExportLines('')
    setRapidExportTruncated(false)
    setRapidSrcPath('')
    setRapidAllowRealUpload(false)
    setRapidUploadResult(null)
    setRapidTab(canRapidUpload ? 'import' : 'export')
  }, [open, canRapidUpload])

  const closeModal = (force = false) => {
    if (!force && rapidWriting) return
    reqRef.current += 1
    writingRef.current = false
    exportingRef.current = false
    setRapidBusy(false)
    setRapidWriting(false)
    onOpenChange(false)
  }

  return (
    <KDialog
      open={open}
      onOpenChange={v => { if (!v) closeModal() }}
      title={`秒传文件工具 · ${storageName}`}
      className="!w-[min(660px,calc(100vw-24px))] sm:h-[min(580px,calc(100vh-48px))]"
      footer={
        <>
          <span className="text-[12px] text-muted-foreground">零流量哈希秒传，支持 .cas JSON、哈希清单与本地秒传上传</span>
          <KButton variant="primary" disabled={rapidWriting} onClick={() => closeModal()}>关闭</KButton>
        </>
      }
    >
      <div className="min-h-0 flex-1 space-y-4 overflow-y-auto px-5 py-4 [scrollbar-gutter:stable]">
        <KTabs
          value={rapidTab}
          onValueChange={v => {
            if (rapidWriting) return
            setRapidTab(v as 'import' | 'export' | 'upload')
          }}
          items={[
            { value: 'import', label: '导入秒传 / .cas' },
            { value: 'export', label: '导出秒传清单' },
            { value: 'upload', label: '本地秒传上传' },
          ]}
        />
        {rapidTab === 'import' ? (
          <div className="space-y-3">
            {!canRapidUpload && (
              <div className="rounded-lg border border-[hsl(var(--warning)/0.45)] bg-[hsl(var(--warning-soft))] px-3 py-2 text-[12px] warning-text">
                当前存储不支持秒传导入；请切换到已登录的 123 云盘或光鸭全能模式存储。
              </div>
            )}
            <KTextarea
              aria-label="秒传清单内容"
              className="min-h-[140px] font-mono text-[12px]"
              placeholder={'粘贴 .cas JSON、123FastLink 或哈希行，例如：\n5d41402abc4b2a76b9719d911017c592#4096#Demo.mkv'}
              value={rapidManifest}
              onChange={e => setRapidManifest(e.target.value)}
            />
            <div className="flex flex-wrap items-center justify-between gap-2">
              <label className="cursor-pointer rounded-lg border border-border bg-card px-3 py-1.5 text-[12.5px] font-medium text-foreground hover:bg-subtle focus-within:ring-2 focus-within:ring-ring/45">
                选择本地 .cas 文件
                <input
                  type="file"
                  accept=".cas,.json,.txt"
                  className="sr-only"
                  onChange={async e => {
                    const input = e.target
                    const file = input.files?.[0]
                    if (!file) return
                    try {
                      const text = await file.text()
                      if (mountedRef.current) setRapidManifest(text)
                    } catch (err: any) {
                      if (mountedRef.current) toast.error(`读取文件失败：${err?.message || '请检查文件权限'}`)
                    } finally {
                      input.value = ''
                    }
                  }}
                />
              </label>
              <KButton
                variant="primary"
                size="sm"
                disabled={rapidBusy || !rapidManifest.trim() || !canRapidUpload}
                onClick={async () => {
                  if (writingRef.current) return
                  const sid = storageId
                  const reqId = ++reqRef.current
                  writingRef.current = true
                  setRapidBusy(true)
                  setRapidWriting(true)
                  try {
                    const res = await api.importRapidFiles(sid, {
                      dstDirRel: '/' + pathSegs.join('/'),
                      manifest: rapidManifest.trim(),
                    })
                    if (!mountedRef.current || storageIdRef.current !== sid || reqRef.current !== reqId) return
                    setRapidResults(res.results || [])
                    toast.success(`秒传完成：命中 ${res.matched} · 跳过 ${res.skipped ?? 0} · 未命中 ${res.missed}`)
                    if (res.matched > 0) onChanged()
                  } catch (e: any) {
                    if (mountedRef.current && storageIdRef.current === sid && reqRef.current === reqId) toast.error(`导入失败：${e.message}`)
                  } finally {
                    if (reqRef.current === reqId) {
                      writingRef.current = false
                      if (mountedRef.current && storageIdRef.current === sid) {
                        setRapidBusy(false)
                        setRapidWriting(false)
                      }
                    }
                  }
                }}
              >
                {rapidBusy ? '秒传中...' : '开始秒传导入'}
              </KButton>
            </div>
            {rapidResults.length > 0 && (
              <div className="max-h-48 divide-y divide-border/70 overflow-y-auto rounded-lg border border-border bg-subtle/40 text-[12px]">
                {rapidResults.map((r, i) => (
                  <div key={r.name + i} className="flex items-center justify-between gap-2 px-3 py-2">
                    <span className="truncate text-foreground">{r.name}</span>
                    <span className={cn('shrink-0 font-medium', r.skipped ? 'text-muted-foreground' : r.matched ? 'success-text' : 'warning-text')}>
                      {r.skipped ? '已存在（跳过）' : r.matched ? '秒传成功' : r.error || '未命中'}
                    </span>
                  </div>
                ))}
              </div>
            )}
          </div>
        ) : rapidTab === 'export' ? (
          <div className="space-y-3">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="text-[12.5px] text-muted-foreground">
                {selectedPaths.length > 0 ? `将导出已选中的 ${selectedPaths.length} 项` : `将扫描当前目录（/${pathSegs.join('/')}）`}
              </span>
              <KButton
                variant="primary"
                size="sm"
                disabled={rapidBusy}
                onClick={async () => {
                  if (exportingRef.current) return
                  const sid = storageId
                  const reqId = ++reqRef.current
                  exportingRef.current = true
                  setRapidBusy(true)
                  try {
                    const res = await api.exportRapidFiles(sid, {
                      dirPath: '/' + pathSegs.join('/'),
                      paths: selectedPaths.length > 0 ? selectedPaths : undefined,
                      recursive: true,
                    })
                    if (!mountedRef.current || storageIdRef.current !== sid || reqRef.current !== reqId) return
                    setRapidExportCas(res.casJson || '')
                    setRapidExportLines(res.lines || '')
                    setRapidExportTruncated(Boolean(res.truncated))
                    if (res.count === 0) {
                      toast.info('当前范围未找到可导出的文件')
                    } else if (res.truncated) {
                      toast.warning(`已导出 ${res.count} 条秒传哈希（已达单次 500 项上限，结果已截断）`)
                    } else if (res.hashBudgetExceeded) {
                      toast.warning(`已导出 ${res.count} 条秒传哈希，部分文件超过 8 GB 已跳过校验`)
                    } else {
                      toast.success(`已导出 ${res.count} 条秒传哈希`)
                    }
                  } catch (e: any) {
                    if (mountedRef.current && storageIdRef.current === sid && reqRef.current === reqId) toast.error(`导出失败：${e.message}`)
                  } finally {
                    if (reqRef.current === reqId) {
                      exportingRef.current = false
                      if (mountedRef.current && storageIdRef.current === sid) setRapidBusy(false)
                    }
                  }
                }}
              >
                {rapidBusy ? '计算哈希中...' : '生成秒传清单'}
              </KButton>
            </div>
            {rapidExportCas && (
              <div className="space-y-2.5">
                {rapidExportTruncated && (
                  <div className="rounded-lg border border-[hsl(var(--warning)/0.45)] bg-[hsl(var(--warning-soft))] px-3 py-2 text-[12px] warning-text">
                    已达到单次 500 项导出上限，其余文件未包含。建议缩小至子目录或分批勾选导出。
                  </div>
                )}
                <KTextarea
                  readOnly
                  className="min-h-[120px] bg-subtle/50 font-mono text-[11.5px]"
                  value={rapidExportCas}
                />
                <div className="flex flex-wrap items-center justify-end gap-2">
                  <KButton variant="outline" size="sm" disabled={!rapidExportLines.trim()} onClick={() => void copyText(rapidExportLines, '已复制哈希文本清单')}>
                    复制文本行
                  </KButton>
                  <KButton variant="outline" size="sm" disabled={!rapidExportCas.trim()} onClick={() => void copyText(rapidExportCas, '已复制 .cas JSON')}>
                    复制 .cas
                  </KButton>
                  <KButton
                    variant="primary"
                    size="sm"
                    onClick={() => {
                      triggerTextFileDownload(`${pathSegs[pathSegs.length - 1] || 'cirro'}.cas`, rapidExportCas)
                    }}
                  >
                    下载 .cas 文件
                  </KButton>
                </div>
              </div>
            )}
          </div>
        ) : (
          <div className="space-y-3">
            {!canRapidUpload && (
              <div className="rounded-lg border border-[hsl(var(--warning)/0.45)] bg-[hsl(var(--warning-soft))] px-3 py-2 text-[12px] warning-text">
                当前目标存储不支持秒传上传；请切换到已登录的 123 云盘或光鸭全能模式存储。
              </div>
            )}
            {localStorages.length === 0 ? (
              <div className="rounded-lg border border-border bg-subtle/40 px-3 py-4 text-center text-[12.5px] text-muted-foreground">
                暂无本地存储，请先在「设置 → 存储管理」中添加本地存储。
              </div>
            ) : (
              <>
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">本地来源存储</label>
                  <KSelect
                    aria-label="选择本地来源存储"
                    value={rapidSrcStorageId || localStorages[0].id}
                    onValueChange={setRapidSrcStorageId}
                    options={localStorages.map(s => ({ value: s.id, label: s.name }))}
                  />
                </div>
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">本地文件相对路径</label>
                  <KPathInput
                    className="font-mono text-[12px]"
                    value={rapidSrcPath}
                    onChange={setRapidSrcPath}
                    storageId={rapidSrcStorageId || localStorages[0]?.id}
                    mode="file"
                    scene="rapid_file"
                    allowCreateDir={false}
                    placeholder="/电影/Demo.mkv"
                  />
                </div>
                <SwitchRow
                  title="未命中时允许实际上传"
                  desc="关闭时仅生成秒传校验码尝试零流量秒传，未命中不消耗上行带宽"
                  checked={rapidAllowRealUpload}
                  onCheckedChange={setRapidAllowRealUpload}
                />
                <div className="flex items-center justify-between gap-2">
                  <span className="truncate text-[12px] text-muted-foreground">目标目录：/{pathSegs.join('/')}</span>
                  <KButton
                    variant="primary"
                    size="sm"
                    disabled={rapidBusy || !rapidSrcPath.trim() || !canRapidUpload}
                    onClick={async () => {
                      if (writingRef.current) return
                      if (/(^|[/\\])\.\.([/\\]|$)/.test(rapidSrcPath)) {
                        toast.error('本地文件路径不能包含非法穿越片段（..）')
                        return
                      }
                      const sid = storageId
                      const reqId = ++reqRef.current
                      writingRef.current = true
                      setRapidBusy(true)
                      setRapidWriting(true)
                      setRapidUploadResult(null)
                      try {
                        const res = await api.rapidUploadLocal(sid, {
                          srcStorageId: rapidSrcStorageId || localStorages[0].id,
                          srcPath: rapidSrcPath.trim(),
                          dstDirRel: '/' + pathSegs.join('/'),
                          allowRealUpload: rapidAllowRealUpload,
                        })
                        if (!mountedRef.current || storageIdRef.current !== sid || reqRef.current !== reqId) return
                        setRapidUploadResult(res)
                        if (res.rapidHit) {
                          toast.success('秒传命中，已完成零流量入盘')
                          onChanged()
                        } else if (res.uploaded) {
                          toast.success('已完成实传上传')
                          onChanged()
                        } else {
                          toast.info(res.message || '秒传未命中（未开启允许实传）')
                        }
                      } catch (e: any) {
                        if (mountedRef.current && storageIdRef.current === sid && reqRef.current === reqId) toast.error(`上传失败：${e.message}`)
                      } finally {
                        if (reqRef.current === reqId) {
                          writingRef.current = false
                          if (mountedRef.current && storageIdRef.current === sid) {
                            setRapidBusy(false)
                            setRapidWriting(false)
                          }
                        }
                      }
                    }}
                  >
                    {rapidBusy ? '处理中...' : rapidAllowRealUpload ? '秒传或实传上传' : '仅尝试秒传'}
                  </KButton>
                </div>
                {rapidUploadResult && (
                  <div className="space-y-1.5 rounded-lg border border-border bg-subtle/50 p-3 text-[12px]">
                    <div className={cn('font-medium', rapidUploadResult.rapidHit || rapidUploadResult.uploaded ? 'success-text' : 'warning-text')}>
                      {rapidUploadResult.rapidHit
                        ? '秒传命中（零流量）'
                        : rapidUploadResult.uploaded
                          ? '实传上传完成'
                          : rapidUploadResult.message || '秒传未命中，已保护流量'}
                    </div>
                    {rapidUploadResult.md5 && (
                      <div className="break-all font-mono text-[11px] text-muted-foreground">MD5: {rapidUploadResult.md5}</div>
                    )}
                    {rapidUploadResult.gcid && (
                      <div className="break-all font-mono text-[11px] text-muted-foreground">GCID: {rapidUploadResult.gcid}</div>
                    )}
                  </div>
                )}
              </>
            )}
          </div>
        )}
      </div>
    </KDialog>
  )
}
