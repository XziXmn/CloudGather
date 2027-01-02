import React, { useEffect, useRef, useState } from 'react'
import {
  IconCheck,
  IconFolderFilled,
  IconRefresh,
  IconWarning,
} from '@/components/icons/AppIcons'
import { KButton, KDialog, KProgress } from '@/components/kit/KitPrimitives'
import { api, type CloudPostProgress } from '@/lib/api'
import { cn } from '@/lib/utils'

export interface ActiveCloudPostJob {
  storageId: string
  storageName?: string
  jobId: string
  kind: 'share_save' | 'offline'
  title: string
  targetDir: string
}

export function CloudPostProgressDialog({
  open,
  onOpenChange,
  job,
  onFinished,
}: {
  open: boolean
  onOpenChange: (v: boolean) => void
  job: ActiveCloudPostJob | null
  onFinished?: (prog: CloudPostProgress) => void
}) {
  const [data, setData] = useState<CloudPostProgress | null>(null)
  const [fetchErr, setFetchErr] = useState('')
  const seqRef = useRef(0)
  const finishedJobRef = useRef<string>('')
  const onFinishedRef = useRef(onFinished)
  onFinishedRef.current = onFinished

  useEffect(() => {
    seqRef.current += 1
    setFetchErr('')
    if (!open || !job) {
      return
    }
    const isSame = data?.id === job.jobId
    if (!isSame) {
      const firstKey = job.kind === 'offline' ? 'download' : 'transfer'
      const firstLabel = job.kind === 'offline' ? '云盘离线下载' : '转存至网盘'
      setData({
        id: job.jobId,
        kind: job.kind,
        storageId: job.storageId,
        storageName: job.storageName,
        title: job.title,
        targetDir: job.targetDir,
        scopeDir: job.targetDir,
        status: job.kind === 'offline' ? 'downloading' : 'identifying',
        stage: job.kind === 'offline' ? '已投递离线，等待下载进度' : '已转存，正在识别片名与分类',
        progress: job.kind === 'offline' ? 5 : 25,
        steps: [
          {
            key: firstKey,
            label: firstLabel,
            status: job.kind === 'offline' ? 'active' : 'done',
            detail: job.kind === 'offline' ? '排队中' : '已转存',
          },
          {
            key: 'identify',
            label: '识别片名与分类',
            status: job.kind === 'offline' ? 'pending' : 'active',
          },
          {
            key: 'organize',
            label: '归档并重命名',
            status: 'pending',
          },
          {
            key: 'scrape',
            label: '元数据刮削',
            status: 'pending',
          },
          {
            key: 'refresh',
            label: '刷新媒体库',
            status: 'pending',
          },
        ],
      })
    }

    const reqSeq = seqRef.current
    const pollMs = job.kind === 'offline' ? 2500 : 1000
    let timer: number | undefined
    let stopped = false

    const tick = async () => {
      try {
        const res = await api.getStoragePostJob(job.storageId, job.jobId, job.kind === 'offline')
        if (stopped || seqRef.current !== reqSeq) return
        setData(res)
        setFetchErr('')
        if (res.status === 'completed' || res.status === 'failed') {
          if (finishedJobRef.current !== res.id) {
            finishedJobRef.current = res.id
            onFinishedRef.current?.(res)
          }
          return
        }
      } catch (e: any) {
        if (stopped || seqRef.current !== reqSeq) return
        setFetchErr(e?.message || '读取进度失败')
      }
      if (!stopped && seqRef.current === reqSeq) {
        timer = window.setTimeout(() => { void tick() }, pollMs)
      }
    }

    void tick()
    return () => {
      stopped = true
      if (timer != null) window.clearTimeout(timer)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, job?.storageId, job?.jobId, job?.kind])

  if (!job) return null

  const status = data?.status || (job.kind === 'offline' ? 'downloading' : 'organizing')
  const isDone = status === 'completed'
  const isFailed = status === 'failed'
  const isTerminal = isDone || isFailed
  const pct = Math.max(0, Math.min(100, Math.round(data?.progress ?? (isDone ? 100 : 5))))
  const tone = isFailed ? 'danger' : isDone ? 'success' : 'primary'
  const dirShown = data?.finalDir || data?.scopeDir || data?.targetDir || job.targetDir
  const dirLabel = data?.finalDir && data.finalDir !== job.targetDir ? '最终位置' : '目标目录'
  const logs = data?.logs || []
  const steps = data?.steps || []

  return (
    <KDialog
      open={open}
      onOpenChange={onOpenChange}
      title={job.kind === 'offline' ? '离线下载与整理进度' : '转存与整理进度'}
      subtitle={job.title || job.storageName || ''}
      className="!w-[min(520px,calc(100vw-24px))]"
      footer={
        <>
          <span className="min-w-0 truncate text-[12px] text-muted-foreground">
            {isTerminal ? (data?.summary || (isDone ? '处理完成' : '请查看失败原因')) : '关闭后仍会在后台继续执行'}
          </span>
          <KButton variant={isTerminal ? 'primary' : 'outline'} onClick={() => onOpenChange(false)}>
            {isTerminal ? '完成' : '后台运行'}
          </KButton>
        </>
      }
    >
      <div className="space-y-4 px-6 py-5">
        <div className="space-y-2.5">
          <div className="flex items-center justify-between gap-3">
            <div className="flex min-w-0 items-center gap-2.5">
              <div
                className={cn(
                  'flex h-8 w-8 shrink-0 items-center justify-center rounded-full',
                  isDone
                    ? 'bg-[hsl(var(--success-soft))] success-text'
                    : isFailed
                      ? 'bg-[hsl(var(--destructive-soft))] destructive-text'
                      : 'bg-primary-soft primary-text',
                )}
              >
                {isDone ? (
                  <IconCheck className="h-4 w-4" />
                ) : isFailed ? (
                  <IconWarning className="h-4 w-4" />
                ) : (
                  <IconRefresh className="h-4 w-4 animate-spin" />
                )}
              </div>
              <div className="min-w-0 truncate text-[13.5px] font-medium text-foreground">
                {data?.stage || '正在处理'}
              </div>
            </div>
            <span
              className={cn(
                'w-12 shrink-0 text-right text-[15px] font-semibold num',
                isDone ? 'success-text' : isFailed ? 'destructive-text' : 'primary-text',
              )}
            >
              {pct}%
            </span>
          </div>
          <KProgress value={pct} tone={tone} />
        </div>

        <div className="divide-y divide-border/70 rounded-xl border border-border/85 bg-subtle/35">
          {steps.map(st => {
            const stDone = st.status === 'done'
            const stErr = st.status === 'error'
            const stAct = st.status === 'active'
            return (
              <div key={st.key} className="flex items-center justify-between gap-3 px-3.5 py-2.5 text-[13px]">
                <div className="flex min-w-0 items-center gap-2.5">
                  <span
                    className={cn(
                      'flex h-5 w-5 shrink-0 items-center justify-center rounded-full',
                      stDone
                        ? 'bg-[hsl(var(--success-soft))] success-text'
                        : stErr
                          ? 'bg-[hsl(var(--destructive-soft))] destructive-text'
                          : stAct
                            ? 'bg-primary-soft primary-text'
                            : 'bg-border/60 text-muted-foreground',
                    )}
                  >
                    {stDone ? (
                      <IconCheck className="h-3 w-3" />
                    ) : stErr ? (
                      <IconWarning className="h-3 w-3" />
                    ) : stAct ? (
                      <IconRefresh className="h-3 w-3 animate-spin" />
                    ) : (
                      <span className="h-1.5 w-1.5 rounded-full bg-current opacity-60" />
                    )}
                  </span>
                  <span className={cn('truncate', st.status === 'pending' || st.status === 'skipped' ? 'text-muted-foreground' : 'font-medium text-foreground')}>
                    {st.label}
                  </span>
                </div>
                <span className={cn('shrink-0 text-[12px] num', stErr ? 'destructive-text' : stDone ? 'success-text' : 'text-muted-foreground')}>
                  {st.detail || (stDone ? '已完成' : stAct ? '进行中' : st.status === 'skipped' ? '已跳过' : '等待中')}
                </span>
              </div>
            )
          })}
        </div>

        <div className="flex items-center gap-2 rounded-lg border border-border/70 bg-card px-3 py-2 text-[12px] text-muted-foreground">
          <IconFolderFilled className="h-3.5 w-3.5 shrink-0" />
          <span className="shrink-0">{dirLabel}</span>
          <span className="min-w-0 flex-1 truncate font-mono text-foreground/85" title={dirShown}>{dirShown}</span>
        </div>

        {(data?.error || fetchErr) && (
          <div className="rounded-xl border border-[hsl(var(--destructive)/0.3)] bg-[hsl(var(--destructive-soft))] px-3.5 py-2.5 text-[12px] destructive-text">
            {data?.error || fetchErr}
          </div>
        )}

        {logs.length > 0 && (
          <div className="max-h-24 space-y-1 overflow-y-auto rounded-lg border border-border/65 bg-subtle/25 px-3 py-2 text-[11.5px] text-muted-foreground">
            {logs.map((ln, idx) => (
              <div key={idx} className="break-words">{ln}</div>
            ))}
          </div>
        )}
      </div>
    </KDialog>
  )
}
