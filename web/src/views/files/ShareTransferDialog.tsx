import React, { useEffect, useRef, useState } from 'react'
import { toast } from 'sonner'
import { api, type StorageShareEntry } from '@/lib/api'
import { cn, isVideoFilename } from '@/lib/utils'
import { KButton, KCheckbox, KDialog, KInput } from '@/components/kit/KitPrimitives'
import type { ActiveCloudPostJob } from '@/components/CloudPostProgressDialog'

export function ShareTransferDialog({
  open,
  onOpenChange,
  storageId,
  storageName,
  pathSegs,
  onTransferred,
  onPostJobStarted,
}: {
  open: boolean
  onOpenChange: (v: boolean) => void
  storageId: string
  storageName: string
  pathSegs: string[]
  onTransferred: () => void
  onPostJobStarted?: (job: ActiveCloudPostJob) => void
}) {
  const effectiveDstDir = pathSegs.length === 0 ? '/分享' : '/' + pathSegs.join('/')
  const [shareUrl, setShareUrl] = useState('')
  const [sharePassCode, setSharePassCode] = useState('')
  const [shareParsedUrl, setShareParsedUrl] = useState('')
  const [shareParsedPassCode, setShareParsedPassCode] = useState('')
  const [shareEntries, setShareEntries] = useState<StorageShareEntry[]>([])
  const [sharePathStack, setSharePathStack] = useState<Array<{ id: string; name: string }>>([])
  const [shareSelected, setShareSelected] = useState<Set<string>>(new Set())
  const [shareTruncated, setShareTruncated] = useState(false)
  const [shareBusy, setShareBusy] = useState(false)
  const [shareWriting, setShareWriting] = useState(false)

  const reqRef = useRef(0)
  const loadingRef = useRef(false)
  const writeCountRef = useRef(0)
  const activeWriteTokRef = useRef(0)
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

  const resetParsed = () => {
    reqRef.current += 1
    loadingRef.current = false
    setShareBusy(false)
    setShareEntries([])
    setSharePathStack([])
    setShareSelected(new Set())
    setShareTruncated(false)
    setShareParsedUrl('')
    setShareParsedPassCode('')
  }

  useEffect(() => {
    reqRef.current += 1
    writeCountRef.current = 0
    setShareBusy(false)
    setShareWriting(false)
    setShareUrl('')
    setSharePassCode('')
    resetParsed()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [storageId])

  useEffect(() => {
    reqRef.current += 1
    loadingRef.current = false
    if (!open) return
    setShareUrl('')
    setSharePassCode('')
    resetParsed()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open])

  const closeModal = (force = false) => {
    if (!force && shareWriting) return
    reqRef.current += 1
    loadingRef.current = false
    setShareBusy(false)
    setShareWriting(false)
    onOpenChange(false)
  }

  const loadShareDir = async (parentId = '', nextStack?: Array<{ id: string; name: string }>) => {
    if (loadingRef.current) return
    const trimmedUrl = shareUrl.trim()
    const trimmedPass = sharePassCode.trim()
    if (!trimmedUrl) {
      toast.warning('请先填写分享链接')
      return
    }
    const sid = storageId
    const reqId = ++reqRef.current
    loadingRef.current = true
    setShareBusy(true)
    try {
      const res = await api.listStorageShare(sid, {
        url: trimmedUrl,
        passCode: trimmedPass || undefined,
        parentId: parentId || undefined,
        maxDepth: 1,
        maxItems: 200,
      })
      if (!mountedRef.current || storageIdRef.current !== sid || reqRef.current !== reqId) return
      setShareParsedUrl(trimmedUrl)
      setShareParsedPassCode(trimmedPass)
      setShareEntries(res.entries || [])
      setShareTruncated(Boolean(res.truncated))
      setShareSelected(new Set())
      if (nextStack !== undefined) setSharePathStack(nextStack)
    } catch (e: any) {
      if (mountedRef.current && storageIdRef.current === sid && reqRef.current === reqId) toast.error(`解析分享失败：${e.message}`)
    } finally {
      if (reqRef.current === reqId) {
        loadingRef.current = false
        if (mountedRef.current && storageIdRef.current === sid) setShareBusy(false)
      }
    }
  }

  return (
    <KDialog
      open={open}
      onOpenChange={v => { if (!v) closeModal() }}
      title={`分享转存 · ${storageName}`}
      className="!w-[min(680px,calc(100vw-24px))] sm:h-[min(580px,calc(100vh-48px))]"
      footer={
        <>
          <span className="min-w-0 max-w-full truncate text-[12px] text-muted-foreground">转存至：{effectiveDstDir}</span>
          <div className="flex items-center gap-2">
            <KButton variant="outline" disabled={shareWriting} onClick={() => closeModal()}>关闭</KButton>
            <KButton
              variant="primary"
              disabled={
                shareBusy ||
                shareSelected.size === 0 ||
                !shareParsedUrl ||
                shareParsedUrl !== shareUrl.trim() ||
                shareParsedPassCode !== sharePassCode.trim()
              }
              onClick={async () => {
                if (writeCountRef.current > 0) return
                const sid = storageId
                const reqId = ++reqRef.current
                const tok = ++activeWriteTokRef.current
                const firstPicked = shareEntries.find(e => shareSelected.has(e.fileId))
                const titleHint = sharePathStack.length > 0
                  ? sharePathStack[sharePathStack.length - 1].name
                  : (firstPicked?.name || '分享转存资源')
                writeCountRef.current += 1
                setShareBusy(true)
                setShareWriting(true)
                try {
                  const res = await api.saveStorageShare(sid, {
                    url: shareParsedUrl,
                    passCode: shareParsedPassCode || undefined,
                    fileIds: [...shareSelected],
                    dstDirRel: effectiveDstDir,
                    title: titleHint,
                  })
                  if (!mountedRef.current || storageIdRef.current !== sid || reqRef.current !== reqId) return
                  const landedDir = res.dstDir || effectiveDstDir
                  setShareSelected(new Set())
                  closeModal(true)
                  onTransferred()
                  if (res.postJobId && onPostJobStarted) {
                    onPostJobStarted({
                      storageId: sid,
                      storageName,
                      jobId: res.postJobId,
                      kind: 'share_save',
                      title: titleHint,
                      targetDir: landedDir,
                    })
                  } else {
                    toast.success(`已转存 ${res.savedCount ?? shareSelected.size} 项至 ${landedDir}`)
                  }
                } catch (e: any) {
                  if (mountedRef.current && storageIdRef.current === sid && reqRef.current === reqId) toast.error(`转存失败：${e.message}`)
                } finally {
                  if (activeWriteTokRef.current === tok) {
                    writeCountRef.current = 0
                    if (mountedRef.current) setShareWriting(false)
                  }
                  if (mountedRef.current && storageIdRef.current === sid && reqRef.current === reqId) {
                    setShareBusy(false)
                  }
                }
              }}
            >
              {shareWriting ? '转存中...' : `转存已选 (${shareSelected.size})`}
            </KButton>
          </div>
        </>
      }
    >
      <div className="min-h-0 flex-1 space-y-3 overflow-y-auto px-5 py-4 [scrollbar-gutter:stable]">
        <div className="grid grid-cols-1 gap-2 sm:grid-cols-[minmax(0,1fr)_120px_auto]">
          <KInput
            className="font-mono text-[12px]"
            disabled={shareWriting}
            value={shareUrl}
            onChange={e => {
              setShareUrl(e.target.value)
              resetParsed()
            }}
            placeholder="粘贴网盘分享链接..."
          />
          <KInput
            disabled={shareWriting}
            value={sharePassCode}
            onChange={e => {
              setSharePassCode(e.target.value)
              resetParsed()
            }}
            placeholder="提取码（可选）"
          />
          <KButton
            variant="primary"
            disabled={shareBusy || !shareUrl.trim()}
            onClick={() => void loadShareDir('', [])}
          >
            {shareBusy && !shareWriting ? '解析中...' : '解析分享'}
          </KButton>
        </div>
        {sharePathStack.length > 0 && (
          <div className="flex flex-wrap items-center gap-1 text-[12px] text-muted-foreground">
            <button
              type="button"
              disabled={shareBusy}
              className="hover:text-foreground disabled:opacity-50"
              onClick={() => void loadShareDir('', [])}
            >
              分享根目录
            </button>
            {sharePathStack.map((seg, i) => (
              <React.Fragment key={seg.id + i}>
                <span className="opacity-50">/</span>
                <button
                  type="button"
                  disabled={shareBusy}
                  className={cn(i === sharePathStack.length - 1 ? 'font-medium text-foreground' : 'hover:text-foreground', 'disabled:opacity-50')}
                  onClick={() => void loadShareDir(seg.id, sharePathStack.slice(0, i + 1))}
                >
                  {seg.name}
                </button>
              </React.Fragment>
            ))}
          </div>
        )}
        {shareEntries.length > 0 ? (
          <div className="space-y-2">
            <div className="flex flex-wrap items-center justify-between gap-2 text-[12px]">
              <span className="text-muted-foreground num">
                共 {shareEntries.length} 项 · 已选 {shareSelected.size} 项
                {shareTruncated ? '（已达单页上限）' : ''}
              </span>
              <div className="flex items-center gap-1.5">
                <KButton variant="ghost" size="sm" disabled={shareBusy} onClick={() => setShareSelected(new Set(shareEntries.map(e => e.fileId)))}>全选</KButton>
                <KButton variant="ghost" size="sm" disabled={shareBusy} onClick={() => setShareSelected(new Set(shareEntries.filter(e => !e.isDir && isVideoFilename(e.name)).map(e => e.fileId)))}>仅选视频</KButton>
                <KButton variant="ghost" size="sm" disabled={shareBusy} onClick={() => setShareSelected(new Set())}>清空</KButton>
              </div>
            </div>
            <div className="max-h-72 divide-y divide-border/70 overflow-y-auto rounded-lg border border-border bg-subtle/35 text-[12.5px]">
              {shareEntries.map(e => {
                const isChecked = shareSelected.has(e.fileId)
                return (
                  <div key={e.fileId} className="flex items-center gap-2.5 px-3 py-2 hover:bg-subtle">
                    <KCheckbox
                      checked={isChecked}
                      disabled={shareBusy}
                      aria-label={`选择 ${e.name}`}
                      onCheckedChange={() =>
                        setShareSelected(prev => {
                          const next = new Set(prev)
                          if (next.has(e.fileId)) next.delete(e.fileId)
                          else next.add(e.fileId)
                          return next
                        })
                      }
                    />
                    <button
                      type="button"
                      disabled={shareBusy}
                      className={cn('min-w-0 flex-1 truncate text-left disabled:opacity-60', e.isDir ? 'font-medium text-foreground hover:underline' : 'text-foreground')}
                      onClick={() => {
                        if (e.isDir) {
                          void loadShareDir(e.fileId, [...sharePathStack, { id: e.fileId, name: e.name }])
                        } else {
                          setShareSelected(prev => {
                            const next = new Set(prev)
                            if (next.has(e.fileId)) next.delete(e.fileId)
                            else next.add(e.fileId)
                            return next
                          })
                        }
                      }}
                    >
                      {e.name}
                    </button>
                    <span className="shrink-0 text-[11.5px] text-muted-foreground num">
                      {e.isDir ? '目录' : `${(e.sizeBytes / 1024 / 1024).toFixed(1)} MB`}
                    </span>
                  </div>
                )
              })}
            </div>
          </div>
        ) : (
          <div className="rounded-xl border border-border bg-subtle/35 py-10 text-center text-[13px] text-muted-foreground">
            输入分享链接后点击「解析分享」，选择要转存的文件或目录。
          </div>
        )}
      </div>
    </KDialog>
  )
}
