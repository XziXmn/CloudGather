import { useEffect, useRef, useState } from 'react'
import { toast } from 'sonner'
import { IconPlus, IconRefresh, IconShield, IconStorage } from '@/components/icons/AppIcons'
import { sortStoragesLocalFirst, useApp } from '@/data/store'
import { api } from '@/lib/api'
import { cn, storageTileClass } from '@/lib/utils'
import { KButton, KProgress, StatusText } from '@/components/kit/KitPrimitives'
import { SettingsPageHeader } from './SettingsPrimitives'

export function StorageSettingsPanel({
  onConfirm,
}: {
  onConfirm: (cfg: {
    title: string
    desc: string
    confirmText: string
    action: () => void | boolean | Promise<void | boolean>
  }) => void
}) {
  const {
    storages,
    setStorages,
    storageCapabilities,
    setStorageCapabilities,
    tasks,
    openNewStorage,
    openEditStorage,
  } = useApp()

  const [pingingIds, setPingingIds] = useState<Set<string>>(() => new Set())
  const pingingIdsRef = useRef<Set<string>>(new Set())
  const mountedRef = useRef(true)

  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
    }
  }, [])

  return (
    <div className="space-y-4">
      <SettingsPageHeader
        title="存储管理"
        desc="管理已连接的本地目录、OpenList、WebDAV、123 云盘与光鸭云盘；其他网盘推荐通过 OpenList 挂载。"
        action={
          <KButton variant="primary" size="sm" onClick={openNewStorage}>
            <IconPlus className="h-3.5 w-3.5" /> 添加存储
          </KButton>
        }
      />
      <div className="grid grid-cols-1 gap-3.5 sm:grid-cols-2">
        {sortStoragesLocalFirst(storages).map(s => (
          <div
            key={s.id}
            className={cn(
              'task-card relative flex flex-col gap-3 p-4',
              s.status === 'offline' && 'border-[hsl(var(--warning)/0.45)]',
            )}
          >
            <button
              type="button"
              aria-label={`编辑存储连接 ${s.name}`}
              onClick={() => openEditStorage(s)}
              className="absolute inset-0 z-0 rounded-[inherit] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/45"
            />
            <div className="pointer-events-none relative z-10 flex items-start justify-between gap-3">
              <div className="flex min-w-0 items-center gap-3">
                <div className={cn('grid h-9 w-9 shrink-0 place-items-center rounded-[10px] shadow-[0_1px_2px_rgba(15,23,42,0.12)]', storageTileClass(s.type))}>
                  <IconStorage className="h-[18px] w-[18px]" />
                </div>
                <div className="min-w-0">
                  <div className="flex items-center gap-1.5">
                    <span className="truncate text-[14.5px] font-semibold text-foreground">{s.name}</span>
                    {s.mountGuard && (
                      <span title="防掉盘保护" className="text-muted-foreground/75">
                        <IconShield className="h-3.5 w-3.5" />
                      </span>
                    )}
                  </div>
                  <div className="truncate text-[12px] text-muted-foreground">{s.typeLabel} · {s.host}</div>
                </div>
              </div>
              {s.status === 'online' ? (
                <StatusText tone="success">正常</StatusText>
              ) : s.status === 'limited' ? (
                <StatusText tone="warning">限流保护</StatusText>
              ) : (
                <StatusText tone="danger">离线</StatusText>
              )}
            </div>
            <div className="space-y-1.5">
              <div className="flex justify-between text-[12px] text-muted-foreground num">
                <span>{s.usedLabel || '空间待刷新'}</span>
                <span>延时 {s.latency}</span>
              </div>
              <KProgress value={s.usedPct} tone={s.status === 'offline' || s.usedPct > 70 ? 'warning' : 'primary'} />
            </div>
            {s.status === 'offline' && s.lastError && (
              <div className="line-clamp-2 rounded-md border border-[hsl(var(--destructive)/0.25)] bg-[hsl(var(--destructive-soft))] px-2 py-1 text-[11.5px] destructive-text" title={s.lastError}>
                {s.lastError}
              </div>
            )}
            <div className="pointer-events-none relative z-10 mt-auto flex items-center justify-between gap-2 border-t border-border/60 pt-3">
              <div className="flex min-w-0 flex-wrap items-center gap-1">
                {(() => {
                  const caps = storageCapabilities[s.id]
                  if (!caps) return null
                  const badges: Array<{ label: string; highlight?: boolean }> = []
                  if (caps.canWrite) badges.push({ label: '读写' })
                  if (caps.canShare) badges.push({ label: '分享转存', highlight: true })
                  if (caps.canOffline) badges.push({ label: '磁力离线', highlight: true })
                  if (caps.canRapidUpload) badges.push({ label: '秒传' })
                  if (badges.length === 0) badges.push({ label: '只读' })
                  return badges.map(b => (
                    <span
                      key={b.label}
                      className={cn(
                        'rounded-md px-1.5 py-0.5 text-[11px] font-medium',
                        b.highlight
                          ? 'bg-primary-soft primary-text'
                          : 'bg-subtle text-muted-foreground',
                      )}
                    >
                      {b.label}
                    </span>
                  ))
                })()}
              </div>
              <div className="flex shrink-0 items-center gap-1.5">
                <KButton
                  variant="outline"
                  size="sm"
                  className="pointer-events-auto"
                  disabled={pingingIds.has(s.id)}
                  onClick={async () => {
                    if (pingingIdsRef.current.has(s.id)) return
                    pingingIdsRef.current.add(s.id)
                    setPingingIds(prev => new Set(prev).add(s.id))
                    try {
                      const res = await api.testStorage(s.id)
                      if (!mountedRef.current) return
                      setStorages(prev => prev.map(x => (x.id === s.id ? {
                        ...x,
                        status: res.status === 'online' ? 'online' : 'offline',
                        latency: res.latency || '超时',
                        lastError: res.status === 'online' ? '' : (res.error || '连接失败'),
                        ...(typeof res.usedPct === 'number' ? { usedPct: res.usedPct } : {}),
                        ...(res.usedLabel ? { usedLabel: res.usedLabel } : {}),
                      } : x)))
                      void api.getStorageCapabilities(s.id)
                        .then(caps => { if (mountedRef.current) setStorageCapabilities(prev => ({ ...prev, [s.id]: caps })) })
                        .catch(() => { /* ignore */ })
                      if (res.status === 'online') toast.success(`「${s.name}」连通正常，延时 ${res.latency}`)
                      else toast.warning(`「${s.name}」连接失败：${res.error || '请检查配置'}`)
                    } catch (e: any) { if (mountedRef.current) toast.error(e.message) }
                    finally {
                      pingingIdsRef.current.delete(s.id)
                      if (mountedRef.current) {
                        setPingingIds(prev => {
                          const next = new Set(prev)
                          next.delete(s.id)
                          return next
                        })
                      }
                    }
                  }}
                >
                  <IconRefresh className={cn('h-3.5 w-3.5', pingingIds.has(s.id) && 'animate-spin')} />
                  {pingingIds.has(s.id) ? '测速中' : '测速'}
                </KButton>
                <KButton
                  variant="ghost"
                  size="sm"
                  className="pointer-events-auto destructive-text"
                  onClick={() => {
                    const refs = tasks.filter(t =>
                      t.srcStorage === s.id ||
                      t.dstStorage === s.id ||
                      t.midStorage === s.id ||
                      (t.workflow?.nodes || []).some(n => n.input?.storageId === s.id || n.output?.storageId === s.id),
                    ).length
                    onConfirm({
                      title: `移除存储「${s.name}」`,
                      desc: refs > 0 ? `当前有 ${refs} 条任务正在引用该存储，移除后相关任务将自动暂停。` : '移除后可在操作账本中撤销恢复配置。',
                      confirmText: '确认移除',
                      action: async () => {
                        let res: any
                        try { res = await api.deleteStorage(s.id) } catch (e: any) { toast.error(e.message); return false }
                        const snap = { ...s }
                        setStorages(p => p.filter(x => x.id !== s.id))
                        const undo = async () => {
                          if (res?.auditId) {
                            try {
                              await api.undoAudit(res.auditId)
                              const boot = await api.bootstrap()
                              if (Array.isArray(boot?.storages)) setStorages(sortStoragesLocalFirst(boot.storages))
                              toast.success(`已从后端恢复「${snap.name}」`)
                            } catch (err: any) {
                              toast.error(`撤销恢复失败：${err.message}`)
                            }
                          } else {
                            setStorages(p => [...p, snap])
                            toast.success(`已恢复「${snap.name}」`)
                          }
                        }
                        toast.success(`已移除「${s.name}」`, { action: { label: '一键撤销', onClick: () => void undo() } })
                      },
                    })
                  }}
                >
                  移除
                </KButton>
              </div>
            </div>
          </div>
        ))}
      </div>
    </div>
  )
}
