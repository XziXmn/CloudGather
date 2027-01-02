import React, { useEffect, useMemo, useRef, useState } from 'react'
import { toast } from 'sonner'
import { IconArrowLeft, IconRefresh } from '@/components/icons/AppIcons'
import { useApp } from '@/data/store'
import { api } from '@/lib/api'
import { cn } from '@/lib/utils'
import { KButton, KPathInput, KSelect } from '@/components/kit/KitPrimitives'

const ASSET_STATE_LABEL: Record<string, string> = {
  OK: '正常',
  DUPLICATE: '重复版本',
  DEAD_LINK: '失效链接',
  UNMATCHED: '未识别',
  MISSING: '疑似缺集',
}

export function LibraryAuditPanel({ onBack }: { onBack: () => void }) {
  const {
    extensions,
    setExtensions,
    storages,
    mediaAssets,
    setMediaAssets,
    auditStats,
    setAuditStats,
  } = useApp()

  const auditStorages = useMemo(() => storages.filter(s => s.enabled !== false), [storages])
  const defaultAuditStorageId = useMemo(() => {
    if (auditStorages.some(s => s.id === 'local-default')) return 'local-default'
    return auditStorages[0]?.id || 'local-default'
  }, [auditStorages])

  const [auditStorageId, setAuditStorageId] = useState(defaultAuditStorageId)
  useEffect(() => {
    if (auditStorages.length > 0 && !auditStorages.some(s => s.id === auditStorageId)) {
      setAuditStorageId(defaultAuditStorageId)
    }
  }, [auditStorages, auditStorageId, defaultAuditStorageId])

  const auditPlugin = extensions.find(e => e.id === 'ext_audit')
  const auditDefaultDir = String(auditPlugin?.fields.find(f => f.k === 'auditDir')?.val || '')
  const [auditSubDir, setAuditSubDir] = useState(auditDefaultDir)
  const [auditingLib, setAuditingLib] = useState(false)
  const [savingOp, setSavingOp] = useState<'' | 'enable' | 'default'>('')
  const [auditTruncated, setAuditTruncated] = useState(false)
  const [scanIncomplete, setScanIncomplete] = useState(false)
  const [incompleteReason, setIncompleteReason] = useState('')
  const [failedDirs, setFailedDirs] = useState<string[]>([])
  const [scannedRoot, setScannedRoot] = useState('')
  const [assetFilter, setAssetFilter] = useState('ALL')
  const userEditedSubDirRef = useRef(false)
  const savingRef = useRef(false)
  const auditingRef = useRef(false)
  const reqSeqRef = useRef(0)
  const mountedRef = useRef(true)

  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
      reqSeqRef.current += 1
    }
  }, [])

  useEffect(() => {
    if (!userEditedSubDirRef.current) {
      setAuditSubDir(auditDefaultDir)
    }
  }, [auditDefaultDir])

  useEffect(() => {
    const seq = ++reqSeqRef.current
    auditingRef.current = false
    setAuditingLib(false)
    setScanIncomplete(false)
    setIncompleteReason('')
    setFailedDirs([])
    setScannedRoot('')
    setAuditTruncated(false)
    if (!auditStorageId) return
    let alive = true
    api.listLibraryAssets(auditStorageId)
      .then(res => {
        if (!alive || reqSeqRef.current !== seq) return
        setMediaAssets(res.assets || [])
        if (res.stats) setAuditStats(res.stats)
        setAuditTruncated(Boolean(res.truncated))
      })
      .catch(() => { /* keep existing snapshot on transient error */ })
    return () => { alive = false }
  }, [auditStorageId, setAuditStats, setMediaAssets])

  const runHealthAudit = async () => {
    if (auditingRef.current) return
    const normDir = auditSubDir.trim().replace(/^\/+/, '')
    if (/(^|[/\\])\.\.([/\\]|$)/.test(normDir)) {
      toast.error('检查目录不能包含非法路径片段（..）')
      return
    }
    const seq = ++reqSeqRef.current
    auditingRef.current = true
    setAuditingLib(true)
    try {
      const res = await api.runLibraryAudit(normDir || '/', auditStorageId)
      if (!mountedRef.current || reqSeqRef.current !== seq) return
      setScanIncomplete(Boolean(res.scanIncomplete))
      setIncompleteReason(res.incompleteReason || '')
      setFailedDirs(res.failedDirs || [])
      setScannedRoot(res.scannedRoot || '')
      if (res.scanIncomplete) {
        const why = res.incompleteReason || (res.failedDirs && res.failedDirs.length > 0 ? `${res.failedDirs.length} 个目录读取失败` : '部分目录未完成遍历')
        toast.warning(`扫描未完整结束（${why}），已保留原检查记录`)
      } else {
        setAuditStats(res.stats)
        setMediaAssets(res.assets)
        setAuditTruncated(Boolean(res.truncated))
        toast.success(`检查完成：共扫描 ${res.stats.total} 项`)
      }
    } catch (e: any) {
      if (!mountedRef.current || reqSeqRef.current !== seq) return
      toast.error(`检查失败：${e.message}`)
    } finally {
      if (reqSeqRef.current === seq) {
        auditingRef.current = false
        if (mountedRef.current) setAuditingLib(false)
      }
    }
  }

  const filteredAssets = mediaAssets.filter(a => assetFilter === 'ALL' || a.state === assetFilter)

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex items-center gap-2.5">
          <KButton variant="ghost" size="sm" onClick={onBack}>
            <IconArrowLeft className="h-4 w-4" /> 返回文件
          </KButton>
          <h1 className="text-[20px] font-semibold tracking-[-0.015em] text-foreground">媒体库检查</h1>
        </div>
      </div>

      {auditPlugin && !auditPlugin.enabled && (
        <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-[hsl(var(--warning)/0.35)] bg-[hsl(var(--warning-soft))] px-4 py-3 text-[12.5px] warning-text">
          <span>媒体库检查当前已停用，启用后可执行媒体库检查与自动记录。</span>
          <KButton
            variant="outline"
            size="sm"
            disabled={Boolean(savingOp)}
            onClick={async () => {
              if (savingRef.current) return
              const cfg = Object.fromEntries(auditPlugin.fields.map(f => [f.k, f.val]))
              savingRef.current = true
              setSavingOp('enable')
              try {
                await api.savePlugin('ext_audit', true, cfg)
                if (!mountedRef.current) return
                setExtensions(prev => prev.map(x => (x.id === 'ext_audit' ? { ...x, enabled: true } : x)))
                toast.success('已启用媒体库检查')
              } catch (e: any) {
                if (mountedRef.current) toast.error(e.message)
              } finally {
                savingRef.current = false
                if (mountedRef.current) setSavingOp('')
              }
            }}
          >
            {savingOp === 'enable' ? '启用中...' : '一键启用'}
          </KButton>
        </div>
      )}

      <div className="soft-card p-5">
        <div className="flex flex-wrap items-end justify-between gap-3">
          {auditStorages.length > 0 && (
            <div className="w-full space-y-1.5 sm:w-[190px]">
              <label htmlFor="audit-storage-id" className="text-[12.5px] font-medium text-foreground/80">检查存储</label>
              <KSelect
                id="audit-storage-id"
                aria-label="目标检查存储"
                value={auditStorageId}
                onValueChange={v => {
                  setAuditStorageId(v)
                  if (v !== auditStorageId) {
                    userEditedSubDirRef.current = true
                    setAuditSubDir('')
                  }
                }}
                options={auditStorages.map(s => ({ value: s.id, label: s.name || s.id }))}
              />
            </div>
          )}
          <div className="min-w-[220px] flex-1 space-y-1.5">
            <label htmlFor="audit-sub-dir" className="text-[12.5px] font-medium text-foreground/80">检查目录（留空则扫描根目录）</label>
            <KPathInput
              id="audit-sub-dir"
              aria-label="检查目录"
              className="font-mono text-[12.5px]"
              value={auditSubDir}
              onChange={v => {
                userEditedSubDirRef.current = true
                setAuditSubDir(v)
              }}
              storageId={auditStorageId}
              relativeTo="/"
              scene="audit"
              allowCreateDir={false}
              placeholder="例如：电影 或 番剧"
            />
          </div>
          <div className="flex flex-wrap gap-2">
            <KButton
              variant="outline"
              disabled={Boolean(savingOp)}
              onClick={async () => {
                if (savingRef.current) return
                const nextDir = auditSubDir.trim().replace(/^\/+/, '')
                if (/(^|[/\\])\.\.([/\\]|$)/.test(nextDir)) {
                  toast.error('默认目录不能包含非法路径片段（..）')
                  return
                }
                const baseCfg = auditPlugin
                  ? Object.fromEntries(auditPlugin.fields.map(f => [f.k, f.val]))
                  : {}
                const curEnabled = auditPlugin ? Boolean(auditPlugin.enabled) : true
                const nextCfg = { ...baseCfg, auditDir: nextDir }
                savingRef.current = true
                setSavingOp('default')
                try {
                  await api.savePlugin('ext_audit', curEnabled, nextCfg)
                  if (!mountedRef.current) return
                  setExtensions(prev =>
                    prev.map(x =>
                      x.id === 'ext_audit'
                        ? {
                            ...x,
                            config: { ...(x.config || {}), ...nextCfg },
                            fields: x.fields.map(f => (f.k === 'auditDir' ? { ...f, val: nextDir } : f)),
                          }
                        : x,
                    ),
                  )
                  toast.success(nextDir ? `已设为默认检查目录：${nextDir}` : '已恢复默认扫描根目录')
                } catch (e: any) {
                  if (mountedRef.current) toast.error(e.message)
                } finally {
                  savingRef.current = false
                  if (mountedRef.current) setSavingOp('')
                }
              }}
            >
              {savingOp === 'default' ? '保存中...' : '设为默认'}
            </KButton>
            <KButton variant="primary" disabled={auditingLib || auditStorages.length === 0 || Boolean(auditPlugin && !auditPlugin.enabled)} onClick={() => void runHealthAudit()}>
              <IconRefresh className={cn('h-4 w-4', auditingLib && 'animate-spin')} />
              {auditingLib ? '正在检查...' : '开始检查'}
            </KButton>
          </div>
        </div>
        {scanIncomplete && (
          <div className="mt-3 rounded-lg border border-[hsl(var(--warning)/0.35)] bg-[hsl(var(--warning-soft))] px-3 py-2 text-[12px] warning-text">
            本次扫描未完整结束{incompleteReason ? `（${incompleteReason}）` : failedDirs.length > 0 ? `（${failedDirs.length} 个目录读取失败：${failedDirs.slice(0, 3).join('、')}）` : ''}，已保留上一轮完整检查快照未覆盖。
          </div>
        )}
        {scannedRoot && !scanIncomplete && (
          <div className="mt-2 truncate font-mono text-[11px] text-muted-foreground">
            已检查根目录：{scannedRoot}
          </div>
        )}

        <div className="surface-tray mt-4 grid grid-cols-2 gap-1.5 sm:grid-cols-5">
          {[
            ['正常', auditStats.ok, 'success-text', 'OK'],
            ['重复版本', auditStats.duplicate, 'warning-text', 'DUPLICATE'],
            ['失效链接', auditStats.deadLink, 'destructive-text', 'DEAD_LINK'],
            ['疑似缺集', auditStats.missing, 'warning-text', 'MISSING'],
            ['未识别', auditStats.unmatched, 'text-muted-foreground', 'UNMATCHED'],
          ].map(([lbl, val, cls, key], idx) => (
            <button
              type="button"
              key={lbl as string}
              aria-pressed={assetFilter === key}
              onClick={() => setAssetFilter(prev => (prev === key ? 'ALL' : (key as string)))}
              className={cn(
                'pressable rounded-[12px] border bg-card px-3 py-3 text-center shadow-[0_1px_2px_rgba(15,23,42,0.025)] transition-colors',
                idx === 4 && 'col-span-2 sm:col-span-1',
                assetFilter === key ? 'border-primary ring-1 ring-primary/30' : 'border-border/75 hover:border-primary/40',
              )}
            >
              <div className="text-[12px] text-muted-foreground">{lbl as string}</div>
              <div className={cn('mt-1 text-[22px] font-semibold leading-none num', cls as string)}>{val as number}</div>
            </button>
          ))}
        </div>
      </div>

      <div className="soft-card overflow-hidden">
        <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border/75 px-5 py-3">
          <span className="text-[14px] font-semibold text-foreground">
            检查结果（{filteredAssets.length} 项{assetFilter !== 'ALL' ? ` · 筛选：${ASSET_STATE_LABEL[assetFilter] || assetFilter}` : ''}）
          </span>
          {assetFilter !== 'ALL' && (
            <KButton variant="ghost" size="sm" onClick={() => setAssetFilter('ALL')}>查看全部</KButton>
          )}
        </div>
        {(auditTruncated || (auditStats.total > mediaAssets.length && mediaAssets.length > 0)) && (
          <div className="border-b border-border/75 bg-[hsl(var(--warning-soft))] px-5 py-2 text-[12px] warning-text">
            仅展示前 {mediaAssets.length} 条明细（全库共 {auditStats.total} 项），可指定子目录缩小检查范围
          </div>
        )}
        {filteredAssets.length === 0 ? (
          <div className="px-5 py-12 text-center text-[13px] text-muted-foreground">
            {mediaAssets.length === 0 ? '点击上方「开始检查」扫描媒体库状态。' : '当前筛选下没有匹配项。'}
          </div>
        ) : (
          <div className="max-h-[420px] divide-y divide-border/70 overflow-y-auto">
            {filteredAssets.map(a => (
              <div key={a.id} className="flex flex-wrap items-center justify-between gap-2 px-5 py-3 text-[12.5px]">
                <div className="min-w-0 flex-1">
                  <div className="flex items-center gap-2">
                    <span className="truncate font-medium text-foreground">{a.title}</span>
                    <span className={cn(
                      'shrink-0 rounded px-1.5 py-0.5 text-[10.5px] font-medium',
                      a.state === 'OK' ? 'bg-[hsl(var(--success-soft))] success-text'
                        : a.state === 'DEAD_LINK' ? 'bg-[hsl(var(--destructive-soft))] destructive-text'
                          : a.state === 'DUPLICATE' || a.state === 'MISSING' ? 'bg-[hsl(var(--warning-soft))] warning-text'
                            : 'bg-muted text-muted-foreground',
                    )}>
                      {ASSET_STATE_LABEL[a.state] || a.state}
                    </span>
                  </div>
                  <div className="mt-0.5 break-all font-mono text-[11.5px] text-muted-foreground">{a.localPath}</div>
                </div>
                {a.detail && <span className="max-w-full break-words text-[12px] text-muted-foreground sm:shrink-0">{a.detail}</span>}
              </div>
            ))}
          </div>
        )}
      </div>
    </div>
  )
}
