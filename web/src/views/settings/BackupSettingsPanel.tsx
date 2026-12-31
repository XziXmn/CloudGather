import { useEffect, useRef, useState } from 'react'
import { toast } from 'sonner'
import { IconDownload, IconPlus } from '@/components/icons/AppIcons'
import { useApp } from '@/data/store'
import { api } from '@/lib/api'
import { copyText } from '@/lib/utils'
import {
  KButton,
  KDialog,
  KInput,
  StatusText,
  SwitchRow,
} from '@/components/kit/KitPrimitives'
import { SettingsCard, SettingsField, SettingsPageHeader } from './SettingsPrimitives'

export function BackupSettingsPanel({
  authEnabled,
  adminPassDraft,
  onAuthChange,
  onAuthBlurSave,
  onConfirm,
}: {
  authEnabled: boolean
  adminPassDraft: string
  onAuthChange: (patch: Partial<{ authEnabled: boolean; adminPassDraft: string }>, commit?: boolean) => void
  onAuthBlurSave: () => void
  onConfirm: (cfg: {
    title: string
    desc: string
    confirmText: string
    action: () => void | boolean | Promise<void | boolean>
  }) => void
}) {
  const {
    hasAdminPass,
    backendOnline,
    appVersion,
    configPath,
    backups,
    setBackups,
  } = useApp()

  const [creatingBackup, setCreatingBackup] = useState(false)
  const [verifyingBackupIds, setVerifyingBackupIds] = useState<Set<string>>(new Set())
  const [deletingBackupIds, setDeletingBackupIds] = useState<Set<string>>(new Set())
  const [exportingDiag, setExportingDiag] = useState(false)
  const [migrateOpen, setMigrateOpen] = useState(false)
  const [migratingLegacy, setMigratingLegacy] = useState(false)
  const [migratePreview, setMigratePreview] = useState<null | {
    importedStorages: number
    importedTasks: number
    frozenCleanups: number
    skippedExisting?: number
    warnings?: string[]
  }>(null)
  const [migrateErr, setMigrateErr] = useState('')
  const migrateReqRef = useRef(0)
  const creatingRef = useRef(false)
  const exportingRef = useRef(false)
  const migratingRef = useRef(false)
  const verifyingIdsRef = useRef<Set<string>>(new Set())
  const deletingIdsRef = useRef<Set<string>>(new Set())
  const [restoring, setRestoring] = useState(false)
  const restoringRef = useRef(false)
  const mountedRef = useRef(true)
  const anyWriteBusy = creatingBackup || migratingLegacy || restoring

  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
      migrateReqRef.current += 1
    }
  }, [])

  return (
    <div className="space-y-4">
      <SettingsPageHeader
        title="安全与备份"
        desc="管理控制台访问密码保护、配置热快照与系统诊断包。"
        action={
          <>
            <KButton
              variant="outline"
              size="sm"
              disabled={anyWriteBusy}
              onClick={async () => {
                const reqId = ++migrateReqRef.current
                setMigrateErr('')
                setMigratePreview(null)
                setMigrateOpen(true)
                try {
                  const preview = await api.previewMigrate()
                  if (!mountedRef.current || migrateReqRef.current !== reqId) return
                  setMigratePreview(preview)
                } catch (e: any) {
                  if (!mountedRef.current || migrateReqRef.current !== reqId) return
                  setMigrateErr(e.message || '未检测到可用的旧版配置目录')
                }
              }}
            >
              迁移旧版配置
            </KButton>
            <KButton
              variant="primary"
              size="sm"
              disabled={anyWriteBusy}
              onClick={async () => {
                if (creatingRef.current) return
                creatingRef.current = true
                setCreatingBackup(true)
                try {
                  const snap = await api.createBackup('手动热快照')
                  setBackups(p => [snap, ...p])
                  toast.success('已创建并校验最新配置快照')
                } catch (e: any) { toast.error(e.message) }
                finally {
                  creatingRef.current = false
                  if (mountedRef.current) setCreatingBackup(false)
                }
              }}
            >
              <IconPlus className="h-3.5 w-3.5" /> {creatingBackup ? '备份中...' : '立即备份'}
            </KButton>
          </>
        }
      />

      <SettingsCard title="访问与安全" desc="修改密码后其他已登录设备将自动下线，首次开启不会踢出当前会话。">
        <SwitchRow
          title="管理端登录密码保护"
          desc="开启后访问控制台与接口均需先输入密码登录"
          checked={authEnabled}
          onCheckedChange={v => onAuthChange({ authEnabled: v }, true)}
        />
        {authEnabled && (
          <SettingsField
            label="管理密码"
            htmlFor="backup-admin-password"
            action={(!hasAdminPass || adminPassDraft.trim() !== '') ? (
              <button
                type="button"
                onClick={onAuthBlurSave}
                className="text-[11.5px] font-medium primary-text hover:underline"
              >
                应用密码
              </button>
            ) : undefined}
          >
            <KInput
              id="backup-admin-password"
              type="password"
              placeholder={hasAdminPass ? '已设置管理密码，留空保持不变' : '首次启用请设置管理密码（按回车应用）'}
              value={adminPassDraft}
              onChange={e => onAuthChange({ adminPassDraft: e.target.value })}
              onKeyDown={e => {
                if (e.key === 'Enter') {
                  e.preventDefault()
                  onAuthBlurSave()
                }
              }}
              onBlur={onAuthBlurSave}
            />
          </SettingsField>
        )}
      </SettingsCard>

      <SettingsCard title="配置热快照">
        <div className="divide-y divide-border/70">
          {backups.length === 0 ? (
            <div className="py-6 text-center text-[13px] text-muted-foreground">暂无快照记录，点击上方「立即备份」生成首个热快照。</div>
          ) : backups.map(b => (
            <div key={b.id} className="flex flex-wrap items-center justify-between gap-4 py-3.5">
              <div>
                <div className="flex items-center gap-2.5">
                  <span className="text-[14px] font-medium text-foreground">{b.note}</span>
                  <StatusText tone={b.verified ? 'success' : 'warning'}>{b.verified ? '校验通过' : '待校验'}</StatusText>
                </div>
                <div className="mt-0.5 text-[12px] text-muted-foreground num">{b.time} · {b.ver} · {b.size}</div>
              </div>
              <div className="flex items-center gap-2">
                <KButton
                  variant="outline"
                  size="sm"
                  disabled={verifyingBackupIds.has(b.id)}
                  onClick={async () => {
                    if (verifyingIdsRef.current.has(b.id)) return
                    verifyingIdsRef.current.add(b.id)
                    setVerifyingBackupIds(prev => new Set(prev).add(b.id))
                    try {
                      const res = await api.verifyBackup(b.id)
                      setBackups(prev => prev.map(x => (x.id === b.id ? { ...x, verified: res.ok } : x)))
                      if (res.ok) toast.success(`校验通过（SHA-256: ${res.sha256.slice(0, 12)}...）`)
                      else toast.error('快照校验失败，文件可能已损坏')
                    } catch (e: any) { toast.error(`校验失败：${e.message}`) }
                    finally {
                      verifyingIdsRef.current.delete(b.id)
                      if (mountedRef.current) {
                        setVerifyingBackupIds(prev => {
                          const next = new Set(prev)
                          next.delete(b.id)
                          return next
                        })
                      }
                    }
                  }}
                >
                  {verifyingBackupIds.has(b.id) ? '校验中...' : '校验'}
                </KButton>
                <KButton
                  variant="dangerSoft"
                  size="sm"
                  disabled={anyWriteBusy}
                  onClick={() =>
                    onConfirm({
                      title: '确认安全恢复快照',
                      desc: '将回滚配置与任务记录到该快照时刻（当前状态会自动另存恢复前安全快照）。',
                      confirmText: '确认恢复',
                      action: async () => {
                        if (restoringRef.current) return false
                        restoringRef.current = true
                        setRestoring(true)
                        try {
                          await api.restoreBackup(b.id)
                          try {
                            sessionStorage.setItem('cirro_restore_return', JSON.stringify({ route: 'settings', settingsTab: 'backup' }))
                          } catch { /* ignore */ }
                          toast.success('快照恢复完成，正在重新加载...')
                          window.setTimeout(() => window.location.reload(), 600)
                        } catch (e: any) {
                          restoringRef.current = false
                          if (mountedRef.current) setRestoring(false)
                          toast.error(`恢复失败：${e.message}`)
                          return false
                        }
                      },
                    })
                  }
                >
                  {restoring ? '恢复中...' : '安全恢复'}
                </KButton>
                <KButton
                  variant="ghost"
                  size="sm"
                  className="destructive-text"
                  disabled={deletingBackupIds.has(b.id) || anyWriteBusy}
                  onClick={() =>
                    onConfirm({
                      title: '删除配置快照',
                      desc: `确定永久删除快照「${b.note}」（${b.time}）吗？此操作不可撤销。`,
                      confirmText: '确认删除',
                      action: async () => {
                        if (deletingIdsRef.current.has(b.id)) return false
                        deletingIdsRef.current.add(b.id)
                        setDeletingBackupIds(prev => new Set(prev).add(b.id))
                        try {
                          await api.deleteBackup(b.id)
                          setBackups(prev => prev.filter(x => x.id !== b.id))
                          toast.success('已删除快照')
                        } catch (e: any) {
                          toast.error(`删除失败：${e.message}`)
                          return false
                        } finally {
                          deletingIdsRef.current.delete(b.id)
                          if (mountedRef.current) {
                            setDeletingBackupIds(prev => {
                              const next = new Set(prev)
                              next.delete(b.id)
                              return next
                            })
                          }
                        }
                      },
                    })
                  }
                >
                  {deletingBackupIds.has(b.id) ? '删除中...' : '删除'}
                </KButton>
              </div>
            </div>
          ))}
        </div>
      </SettingsCard>

      <SettingsCard title="系统信息与诊断">
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <div className="rounded-lg border border-border bg-subtle px-3 py-2 text-[12.5px]">
            <div className="text-muted-foreground">当前版本</div>
            <div className="font-mono text-foreground">{appVersion}</div>
          </div>
          <div className="rounded-lg border border-border bg-subtle px-3 py-2 text-[12.5px]">
            <div className="text-muted-foreground">运行模式</div>
            <div className="text-foreground">{backendOnline ? '后端服务运行正常' : '未连接后端服务'}</div>
          </div>
        </div>
        <SettingsField label="数据目录">
          <div className="flex items-center justify-between gap-3 rounded-lg border border-border bg-subtle px-3 py-2">
            <code className="truncate font-mono text-[12px] text-foreground/85">{configPath}</code>
            <KButton variant="outline" size="sm" onClick={() => void copyText(configPath, '已复制数据目录路径')}>
              复制
            </KButton>
          </div>
        </SettingsField>
        <div className="flex justify-end">
          <KButton
            variant="outline"
            disabled={exportingDiag}
            onClick={() => {
              if (exportingRef.current || exportingDiag) return
              exportingRef.current = true
              setExportingDiag(true)
              void (async () => {
                try {
                  const blob = await api.fetchBlob('/api/v2/diagnostics')
                  const url = URL.createObjectURL(blob)
                  const a = document.createElement('a')
                  a.href = url
                  a.download = `cirro-diagnostics-${new Date().toISOString().slice(0, 10)}.json`
                  document.body.appendChild(a)
                  a.click()
                  a.remove()
                  window.setTimeout(() => URL.revokeObjectURL(url), 1000)
                  toast.success('已导出脱敏诊断包')
                } catch (e: any) {
                  toast.error(`导出失败：${e?.message || '请稍后重试'}`)
                } finally {
                  exportingRef.current = false
                  if (mountedRef.current) setExportingDiag(false)
                }
              })()
            }}
          >
            <IconDownload className="h-4 w-4" /> {exportingDiag ? '导出中...' : '导出脱敏诊断包'}
          </KButton>
        </div>
      </SettingsCard>

      <KDialog
        open={migrateOpen}
        onOpenChange={v => {
          if (!v && migratingLegacy) return
          if (!v) migrateReqRef.current += 1
          setMigrateOpen(v)
        }}
        title="旧版配置无损迁移预览"
        className="!w-[min(460px,calc(100vw-24px))]"
        footer={
          <>
            <span />
            <div className="flex gap-2">
              <KButton variant="outline" disabled={migratingLegacy} onClick={() => setMigrateOpen(false)}>取消</KButton>
              <KButton
                variant="primary"
                disabled={migratingLegacy || Boolean(migrateErr) || !migratePreview}
                onClick={async () => {
                  if (migratingRef.current || migratingLegacy) return
                  migratingRef.current = true
                  setMigratingLegacy(true)
                  try {
                    const rep = await api.applyMigrate()
                    toast.success(`已无损导入 ${rep.importedTasks ?? 0} 条任务、${rep.importedStorages ?? 0} 个存储，正在刷新...`)
                    if (mountedRef.current) setMigrateOpen(false)
                    window.setTimeout(() => window.location.reload(), 500)
                  } catch (e: any) { toast.error(e.message) }
                  finally {
                    migratingRef.current = false
                    if (mountedRef.current) setMigratingLegacy(false)
                  }
                }}
              >
                {migratingLegacy ? '导入中...' : '开始无损导入'}
              </KButton>
            </div>
          </>
        }
      >
        <div className="min-h-0 flex-1 space-y-2.5 overflow-y-auto p-5 text-[13px]">
          {migrateErr ? (
            <div className="rounded-xl border border-[hsl(var(--warning)/0.45)] bg-[hsl(var(--warning-soft))] px-3.5 py-3 text-[12.5px] warning-text">
              {migrateErr}
            </div>
          ) : !migratePreview ? (
            <div className="py-4 text-center text-muted-foreground">正在扫描旧版配置目录...</div>
          ) : (
            <>
              <p className="text-muted-foreground">不会修改任何旧版原始文件：</p>
              <div className="divide-y divide-border/70 rounded-xl border border-border bg-subtle">
                <div className="px-3.5 py-2.5">存储连接：将导入 {migratePreview?.importedStorages ?? 0} 个</div>
                <div className="px-3.5 py-2.5">任务配置：将导入 {migratePreview?.importedTasks ?? 0} 条</div>
                <div className="px-3.5 py-2.5 warning-text">待清理项：{migratePreview?.frozenCleanups ?? 0} 条旧版待删项将自动标为冻结复核</div>
                {(migratePreview?.skippedExisting ?? 0) > 0 && (
                  <div className="px-3.5 py-2.5 text-muted-foreground">跳过已存在项：{migratePreview?.skippedExisting} 项</div>
                )}
              </div>
              {Array.isArray(migratePreview?.warnings) && migratePreview.warnings.length > 0 && (
                <div className="space-y-1 rounded-xl border border-[hsl(var(--warning)/0.45)] bg-[hsl(var(--warning-soft))] px-3.5 py-2.5 text-[12px] warning-text">
                  <div className="font-medium">迁移告警（{migratePreview.warnings.length}）</div>
                  {migratePreview.warnings.map((w, i) => (
                    <div key={i} className="leading-relaxed">• {w}</div>
                  ))}
                </div>
              )}
            </>
          )}
        </div>
      </KDialog>
    </div>
  )
}
