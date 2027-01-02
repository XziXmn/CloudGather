import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { toast } from 'sonner'
import { IconCloudDownload, IconRefresh, IconTrash } from '@/components/icons/AppIcons'
import { api, type StorageOfflineTask } from '@/lib/api'
import { cn, isVideoFilename } from '@/lib/utils'
import {
  KButton,
  KCheckbox,
  KDialog,
  KInput,
  KProgress,
  KTabs,
  StatusText,
  SwitchRow,
} from '@/components/kit/KitPrimitives'
import type { ActiveCloudPostJob } from '@/components/CloudPostProgressDialog'

export function OfflineDownloadDialog({
  open,
  onOpenChange,
  storageId,
  storageName,
  pathSegs,
  canOffline,
  onPostJobStarted,
}: {
  open: boolean
  onOpenChange: (v: boolean) => void
  storageId: string
  storageName: string
  pathSegs: string[]
  canOffline: boolean
  onPostJobStarted?: (job: ActiveCloudPostJob) => void
}) {
  const effectiveDstDir = pathSegs.length === 0 ? '/分享' : '/' + pathSegs.join('/')
  const [offlineTab, setOfflineTab] = useState<'new' | 'list'>('new')
  const [offlineUrl, setOfflineUrl] = useState('')
  const [offlineResolvedUrl, setOfflineResolvedUrl] = useState('')
  const [offlineName, setOfflineName] = useState('')
  const [offlineResolved, setOfflineResolved] = useState<Array<{ index: number; name: string; sizeBytes: number }>>([])
  const [offlineSelectedIdx, setOfflineSelectedIdx] = useState<Set<number>>(new Set())
  const [offlineTasks, setOfflineTasks] = useState<StorageOfflineTask[]>([])
  const [offlinePage, setOfflinePage] = useState(1)
  const [offlineHasMore, setOfflineHasMore] = useState(false)
  const [offlineDeleteTarget, setOfflineDeleteTarget] = useState<StorageOfflineTask | null>(null)
  const [offlineDeleteFiles, setOfflineDeleteFiles] = useState(false)
  const [offlineBusy, setOfflineBusy] = useState(false)
  const [offlineListLoading, setOfflineListLoading] = useState(false)
  const [offlineWriting, setOfflineWriting] = useState(false)

  const storageIdRef = useRef(storageId)
  storageIdRef.current = storageId
  const lenRef = useRef(0)
  lenRef.current = offlineTasks.length
  const pageRef = useRef(1)
  pageRef.current = offlinePage
  const openGenRef = useRef(0)
  const listReqRef = useRef(0)
  const actionReqRef = useRef(0)
  const actionBusyRef = useRef(false)
  const writeCountRef = useRef(0)
  const mountedRef = useRef(true)

  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
      openGenRef.current += 1
      listReqRef.current += 1
      actionReqRef.current += 1
    }
  }, [])

  const beginWrite = useCallback(() => {
    const token = { sid: storageIdRef.current, openGen: openGenRef.current }
    writeCountRef.current += 1
    setOfflineWriting(true)
    setOfflineBusy(true)
    return token
  }, [])

  const endWrite = useCallback((token: { sid: string; openGen: number }) => {
    if (!mountedRef.current || storageIdRef.current !== token.sid || openGenRef.current !== token.openGen) return
    writeCountRef.current = Math.max(0, writeCountRef.current - 1)
    if (writeCountRef.current === 0) {
      setOfflineWriting(false)
      setOfflineBusy(false)
    }
  }, [])

  const refreshTasks = useCallback(async (page = 1, append = false, silent = false) => {
    if (!canOffline || !storageId) return
    const PAGE_SIZE = 50
    const sid = storageId
    const openGen = openGenRef.current
    const reqId = ++listReqRef.current
    if (!silent) setOfflineListLoading(true)
    try {
      const res = await api.listStorageOfflineTasks(sid, page, PAGE_SIZE)
      if (!mountedRef.current || storageIdRef.current !== sid || openGenRef.current !== openGen || listReqRef.current !== reqId) return
      const incoming = res.tasks || []
      const keepPagination = silent && !append && (pageRef.current > 1 || lenRef.current > PAGE_SIZE)
      setOfflineTasks(prev => {
        if (!append && !keepPagination) return incoming
        if (!append) {
          const map = new Map(incoming.map(x => [x.taskId, x]))
          const merged = prev.map(x => map.get(x.taskId) || x)
          const seen = new Set(merged.map(x => x.taskId))
          return [...incoming.filter(x => !seen.has(x.taskId)), ...merged]
        }
        const seen = new Set(prev.map(x => x.taskId))
        return [...prev, ...incoming.filter(x => !seen.has(x.taskId))]
      })
      if (!keepPagination) {
        setOfflinePage(res.page || page)
        setOfflineHasMore(Boolean(res.hasMore))
      }
    } catch (e: any) {
      if (mountedRef.current && storageIdRef.current === sid && openGenRef.current === openGen && listReqRef.current === reqId && !silent) {
        toast.error(`读取离线任务失败：${e.message}`)
      }
    } finally {
      if (mountedRef.current && storageIdRef.current === sid && openGenRef.current === openGen && listReqRef.current === reqId) {
        setOfflineListLoading(false)
      }
    }
  }, [canOffline, storageId])

  const prevOpenRef = useRef(open)
  useEffect(() => {
    const justOpened = open && !prevOpenRef.current
    prevOpenRef.current = open
    openGenRef.current += 1
    actionReqRef.current += 1
    actionBusyRef.current = false
    writeCountRef.current = 0
    setOfflineBusy(false)
    setOfflineListLoading(false)
    setOfflineWriting(false)
    setOfflineDeleteTarget(null)
    setOfflineUrl('')
    setOfflineResolvedUrl('')
    setOfflineName('')
    setOfflineResolved([])
    setOfflineSelectedIdx(new Set())
    setOfflineTasks([])
    setOfflinePage(1)
    setOfflineHasMore(false)
    setOfflineTab('new')
    if (justOpened || open) {
      setOfflineDeleteFiles(false)
      void refreshTasks(1, false, true)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [storageId, open])

  const hasActive = useMemo(
    () => offlineTasks.some(tk => tk.status === 'pending' || tk.status === 'running'),
    [offlineTasks],
  )
  const refreshRef = useRef(refreshTasks)
  refreshRef.current = refreshTasks

  useEffect(() => {
    if (!open || offlineTab !== 'list' || !canOffline || !hasActive) return
    const timer = window.setInterval(() => {
      void refreshRef.current(1, false, true)
    }, 5000)
    return () => window.clearInterval(timer)
  }, [open, offlineTab, canOffline, hasActive])

  const closeModal = (force = false) => {
    if (!force && offlineWriting) return
    openGenRef.current += 1
    actionReqRef.current += 1
    writeCountRef.current = 0
    setOfflineBusy(false)
    setOfflineListLoading(false)
    setOfflineWriting(false)
    setOfflineDeleteTarget(null)
    onOpenChange(false)
  }

  return (
    <>
      <KDialog
        open={open}
        onOpenChange={v => { if (!v) closeModal() }}
        title={`离线下载 · ${storageName}`}
        className="!w-[min(640px,calc(100vw-24px))] sm:h-[min(580px,calc(100vh-48px))]"
        footer={
          <>
            <span className="min-w-0 max-w-full truncate text-[12px] text-muted-foreground">目标目录：{effectiveDstDir}</span>
            <KButton variant="primary" disabled={offlineWriting} onClick={() => closeModal()}>关闭</KButton>
          </>
        }
      >
        <div className="min-h-0 flex-1 space-y-4 overflow-y-auto px-5 py-4 [scrollbar-gutter:stable]">
          <KTabs
            value={offlineTab}
            onValueChange={v => {
              const nv = v as 'new' | 'list'
              setOfflineTab(nv)
              if (nv === 'list') void refreshTasks(1, false, false)
            }}
            items={[
              { value: 'new', label: '新建离线' },
              { value: 'list', label: '任务列表', count: offlineTasks.length },
            ]}
          />
          {offlineTab === 'new' ? (
            <div className="space-y-3">
              <div className="space-y-1">
                <label className="text-[12.5px] font-medium text-muted-foreground">磁力 / HTTP / HTTPS 链接</label>
                <KInput
                  className="font-mono text-[12px]"
                  disabled={offlineWriting}
                  value={offlineUrl}
                  onChange={e => {
                    actionReqRef.current += 1
                    actionBusyRef.current = false
                    setOfflineBusy(false)
                    setOfflineUrl(e.target.value)
                    setOfflineResolvedUrl('')
                    setOfflineResolved([])
                    setOfflineSelectedIdx(new Set())
                  }}
                  placeholder="magnet:?xt=urn:btih:... 或 https://..."
                />
              </div>
              <div className="space-y-1">
                <label className="text-[12.5px] font-medium text-muted-foreground">自定义名称（可选）</label>
                <KInput disabled={offlineWriting} value={offlineName} onChange={e => { if (!offlineWriting) setOfflineName(e.target.value) }} placeholder="留空自动识别" />
              </div>
              <div className="flex flex-wrap items-center gap-2">
                <KButton
                  variant="outline"
                  size="sm"
                  disabled={offlineBusy || offlineWriting || !offlineUrl.trim()}
                  onClick={async () => {
                    if (actionBusyRef.current) return
                    const sid = storageId
                    const openGen = openGenRef.current
                    const reqId = ++actionReqRef.current
                    actionBusyRef.current = true
                    setOfflineBusy(true)
                    try {
                      const res = await api.resolveStorageOffline(sid, offlineUrl.trim())
                      if (!mountedRef.current || storageIdRef.current !== sid || openGenRef.current !== openGen || actionReqRef.current !== reqId) return
                      const files = res.files || []
                      setOfflineResolved(files)
                      setOfflineResolvedUrl(res.resolvedUrl || '')
                      const defaults = res.recommendIndexes && res.recommendIndexes.length > 0
                        ? res.recommendIndexes
                        : files.map(f => f.index)
                      setOfflineSelectedIdx(new Set(defaults))
                      if (res.title) setOfflineName(cur => (cur.trim() ? cur : res.title!))
                      toast.success(`解析完成：${files.length} 个文件`)
                    } catch (e: any) {
                      if (mountedRef.current && storageIdRef.current === sid && openGenRef.current === openGen && actionReqRef.current === reqId) toast.error(`解析失败：${e.message}`)
                    } finally {
                      if (actionReqRef.current === reqId) {
                        actionBusyRef.current = false
                        if (mountedRef.current && storageIdRef.current === sid && openGenRef.current === openGen) setOfflineBusy(false)
                      }
                    }
                  }}
                >
                  解析文件
                </KButton>
                <KButton
                  variant="primary"
                  size="sm"
                  disabled={offlineBusy || offlineWriting || !offlineUrl.trim()}
                  onClick={async () => {
                    if (actionBusyRef.current) return
                    const targetUrl = (offlineResolvedUrl || offlineUrl.trim()).trim()
                    if (!/^(magnet:|https?:\/\/|ed2k:\/\/)/i.test(targetUrl)) {
                      toast.error('请输入有效的磁力链接、HTTP/HTTPS 直链或 ed2k 链接')
                      return
                    }
                    const trimmedName = offlineName.trim()
                    if (trimmedName && (trimmedName === '.' || trimmedName === '..' || /[<>:"/\\|?*\x00-\x1f]/.test(trimmedName))) {
                      toast.error('自定义名称不能包含非法路径字符或 ..')
                      return
                    }
                    if (offlineResolved.length > 0 && offlineSelectedIdx.size === 0) {
                      toast.warning('请至少勾选 1 个要离线下载的文件')
                      return
                    }
                    const sid = storageId
                    const openGen = openGenRef.current
                    const reqId = ++actionReqRef.current
                    actionBusyRef.current = true
                    const wTok = beginWrite()
                    try {
                      const res = await api.addStorageOffline(sid, {
                        url: targetUrl,
                        dstDirRel: effectiveDstDir,
                        newName: trimmedName || undefined,
                        fileIndexes: offlineResolved.length > 0 ? [...offlineSelectedIdx] : undefined,
                        title: trimmedName || undefined,
                      })
                      if (!mountedRef.current || storageIdRef.current !== sid || openGenRef.current !== openGen || actionReqRef.current !== reqId) return
                      const landedDir = res?.dstDir || effectiveDstDir
                      setOfflineUrl('')
                      setOfflineResolvedUrl('')
                      setOfflineName('')
                      setOfflineResolved([])
                      setOfflineSelectedIdx(new Set())
                      if (res?.postJobId && onPostJobStarted) {
                        closeModal(true)
                        onPostJobStarted({
                          storageId: sid,
                          storageName,
                          jobId: res.postJobId,
                          kind: 'offline',
                          title: trimmedName || res.name || '离线下载任务',
                          targetDir: landedDir,
                        })
                      } else {
                        toast.success(`离线任务已提交至 ${landedDir}`)
                        setOfflineTab('list')
                        await refreshTasks(1, false, false)
                      }
                    } catch (e: any) {
                      if (mountedRef.current && storageIdRef.current === sid && openGenRef.current === openGen && actionReqRef.current === reqId) toast.error(`投递失败：${e.message}`)
                    } finally {
                      if (actionReqRef.current === reqId) actionBusyRef.current = false
                      endWrite(wTok)
                    }
                  }}
                >
                  <IconCloudDownload className="h-3.5 w-3.5" /> {pathSegs.length === 0 ? '投递至 /分享' : '投递至当前目录'}
                </KButton>
              </div>
              {offlineResolved.length > 0 && (
                <div className="space-y-2">
                  <div className="flex flex-wrap items-center justify-between gap-2 text-[12px]">
                    <span className="text-muted-foreground num">已选 {offlineSelectedIdx.size} / {offlineResolved.length} 个文件</span>
                    <div className="flex items-center gap-1.5">
                      <KButton variant="ghost" size="sm" disabled={offlineWriting} onClick={() => setOfflineSelectedIdx(new Set(offlineResolved.map(f => f.index)))}>全选</KButton>
                      <KButton variant="ghost" size="sm" disabled={offlineWriting} onClick={() => setOfflineSelectedIdx(new Set(offlineResolved.filter(f => isVideoFilename(f.name)).map(f => f.index)))}>仅选视频</KButton>
                      <KButton variant="ghost" size="sm" disabled={offlineWriting} onClick={() => setOfflineSelectedIdx(new Set())}>清空</KButton>
                    </div>
                  </div>
                  <div className="max-h-48 divide-y divide-border/70 overflow-y-auto rounded-lg border border-border bg-subtle/40 text-[12px]">
                    {offlineResolved.map(f => {
                      const isChecked = offlineSelectedIdx.has(f.index)
                      return (
                        <div key={f.index} className="flex items-center gap-2.5 px-3 py-2">
                          <KCheckbox
                            checked={isChecked}
                            disabled={offlineWriting}
                            aria-label={`选择 ${f.name}`}
                            onCheckedChange={() =>
                              setOfflineSelectedIdx(prev => {
                                const next = new Set(prev)
                                if (next.has(f.index)) next.delete(f.index)
                                else next.add(f.index)
                                return next
                              })
                            }
                          />
                          <span className="min-w-0 flex-1 truncate text-foreground">{f.name}</span>
                          <span className="shrink-0 text-muted-foreground num">{(f.sizeBytes / 1024 / 1024).toFixed(1)} MB</span>
                        </div>
                      )
                    })}
                  </div>
                </div>
              )}
            </div>
          ) : (
            <div className="space-y-3">
              <div className="flex items-center justify-between gap-2">
                <span className="text-[12px] text-muted-foreground">
                  {hasActive ? '存在进行中任务，每 5 秒自动刷新' : '已显示最新进度'}
                </span>
                <KButton variant="outline" size="sm" disabled={offlineListLoading} onClick={() => void refreshTasks(1, false, false)}>
                  <IconRefresh className={cn('h-3.5 w-3.5', offlineListLoading && 'animate-spin')} /> 刷新进度
                </KButton>
              </div>
              {offlineTasks.length === 0 ? (
                <div className="rounded-xl border border-border bg-subtle/40 py-8 text-center text-[13px] text-muted-foreground">
                  暂无云端离线任务或当前模式不支持列任务。
                </div>
              ) : (
                <div className="space-y-2.5">
                  {offlineTasks.map(tk => (
                    <div key={tk.taskId} className="space-y-1.5 rounded-xl border border-border bg-card p-3">
                      <div className="flex items-center justify-between gap-2 text-[13px]">
                        <span className="min-w-0 flex-1 truncate font-medium text-foreground">{tk.name || tk.taskId}</span>
                        <div className="flex shrink-0 items-center gap-1.5">
                          <StatusText tone={tk.status === 'completed' ? 'success' : tk.status === 'failed' ? 'danger' : 'primary'}>
                            {tk.status === 'completed' ? '已完成' : tk.status === 'failed' ? '失败' : `${tk.progress}%`}
                          </StatusText>
                          {tk.status === 'failed' && tk.url && (
                            <KButton
                              variant="outline"
                              size="sm"
                              disabled={offlineBusy || offlineWriting}
                              onClick={async () => {
                                if (actionBusyRef.current) return
                                const sid = storageId
                                const openGen = openGenRef.current
                                const reqId = ++actionReqRef.current
                                actionBusyRef.current = true
                                const rawRetryName = (tk.name || '').trim()
                                const safeRetryName =
                                  rawRetryName && rawRetryName !== '.' && rawRetryName !== '..' && rawRetryName.length <= 200 && !/[<>:"/\\|?*\x00-\x1f]/.test(rawRetryName)
                                    ? rawRetryName
                                    : undefined
                                const wTok = beginWrite()
                                try {
                                  await api.addStorageOffline(sid, {
                                    url: tk.url!,
                                    dstDirRel: effectiveDstDir,
                                    newName: safeRetryName,
                                  })
                                  if (!mountedRef.current || storageIdRef.current !== sid || openGenRef.current !== openGen || actionReqRef.current !== reqId) return
                                  toast.success('已重新提交离线任务')
                                  await refreshTasks(1, false, false)
                                } catch (e: any) {
                                  if (mountedRef.current && storageIdRef.current === sid && openGenRef.current === openGen && actionReqRef.current === reqId) toast.error(`重试失败：${e.message}`)
                                } finally {
                                  if (actionReqRef.current === reqId) actionBusyRef.current = false
                                  endWrite(wTok)
                                }
                              }}
                            >
                              重试
                            </KButton>
                          )}
                          <KButton
                            variant="ghost"
                            size="icon"
                            className="destructive-text"
                            aria-label="删除离线任务"
                            disabled={offlineBusy || offlineWriting}
                            onClick={() => {
                              setOfflineDeleteFiles(false)
                              setOfflineDeleteTarget(tk)
                            }}
                          >
                            <IconTrash className="h-3.5 w-3.5" />
                          </KButton>
                        </div>
                      </div>
                      <KProgress value={tk.progress} tone={tk.status === 'failed' ? 'danger' : tk.status === 'completed' ? 'success' : 'primary'} />
                      {tk.errorMsg && (
                        <div className="break-all text-[11.5px] destructive-text">{tk.errorMsg}</div>
                      )}
                    </div>
                  ))}
                  {offlineHasMore && (
                    <div className="flex justify-center pt-1">
                      <KButton
                        variant="outline"
                        size="sm"
                        disabled={offlineListLoading}
                        onClick={() => void refreshTasks(offlinePage + 1, true, false)}
                      >
                        加载更多
                      </KButton>
                    </div>
                  )}
                </div>
              )}
            </div>
          )}
        </div>
      </KDialog>

      <KDialog
        open={Boolean(offlineDeleteTarget)}
        onOpenChange={v => { if (!v && !offlineBusy && !offlineWriting) setOfflineDeleteTarget(null) }}
        title="删除离线任务"
        className="!w-[min(420px,calc(100vw-24px))]"
        footer={
          <>
            <span />
            <div className="flex gap-2">
              <KButton variant="outline" disabled={offlineBusy || offlineWriting} onClick={() => setOfflineDeleteTarget(null)}>取消</KButton>
              <KButton
                variant="dangerSoft"
                disabled={offlineBusy || offlineWriting}
                onClick={async () => {
                  if (!offlineDeleteTarget || actionBusyRef.current) return
                  const targetId = offlineDeleteTarget.taskId
                  const sid = storageId
                  const openGen = openGenRef.current
                  const reqId = ++actionReqRef.current
                  actionBusyRef.current = true
                  const wTok = beginWrite()
                  try {
                    await api.deleteStorageOfflineTasks(sid, [targetId], offlineDeleteFiles)
                    if (!mountedRef.current || storageIdRef.current !== sid || openGenRef.current !== openGen || actionReqRef.current !== reqId) return
                    toast.success('已删除离线任务')
                    setOfflineTasks(prev => prev.filter(x => x.taskId !== targetId))
                    setOfflineDeleteTarget(null)
                    await refreshTasks(1, false, false)
                  } catch (e: any) {
                    if (mountedRef.current && storageIdRef.current === sid && openGenRef.current === openGen && actionReqRef.current === reqId) toast.error(e.message)
                  } finally {
                    if (actionReqRef.current === reqId) actionBusyRef.current = false
                    endWrite(wTok)
                  }
                }}
              >
                确认删除
              </KButton>
            </div>
          </>
        }
      >
        <div className="space-y-3 p-5">
          <div className="break-all text-[13px] text-foreground">
            确定删除离线任务「{offlineDeleteTarget?.name || offlineDeleteTarget?.taskId}」？
          </div>
          <SwitchRow
            title="同时删除云盘已下载文件"
            desc="开启后将同步清理该任务关联的远端文件"
            disabled={offlineBusy || offlineWriting}
            checked={offlineDeleteFiles}
            onCheckedChange={setOfflineDeleteFiles}
          />
        </div>
      </KDialog>
    </>
  )
}
