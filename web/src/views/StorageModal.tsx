import React, { useEffect, useState } from 'react'
import { ArrowLeft } from '@phosphor-icons/react'
import { toast } from 'sonner'
import { STORAGE_DRIVERS, useApp } from '@/data/store'
import { api } from '@/lib/api'
import { KButton, KDialog, KInput, KTabs, SwitchRow } from '@/components/kit/KitPrimitives'
import { cn } from '@/lib/utils'

export function StorageModal() {
  const { storageModal, closeStorageModal, setStorages, backendOnline } = useApp()
  const [step, setStep] = useState<'pick' | 'config'>('pick')
  const [driver, setDriver] = useState('openlist')
  const [name, setName] = useState('')
  const [rootPath, setRootPath] = useState('/')
  const [host, setHost] = useState('')
  const [publicUrl, setPublicUrl] = useState('')
  const [user, setUser] = useState('')
  const [password, setPassword] = useState('')
  const [token, setToken] = useState('')
  const [clientId, setClientId] = useState('')
  const [clientSecret, setClientSecret] = useState('')
  const [extraMode, setExtraMode] = useState('proxy')
  const [mountFile, setMountFile] = useState('.mount_ok')
  const [mountGuard, setMountGuard] = useState(false)
  const [saving, setSaving] = useState(false)

  useEffect(() => {
    if (storageModal.open) {
      const ed = storageModal.editing
      const cfg = ed?.config || {}
      const extra = cfg.extra || {}
      setStep(ed ? 'config' : 'pick')
      setDriver(ed?.type || 'openlist')
      setName(ed?.name || '')
      setRootPath(cfg.root_path || ed?.rootPath || '/')
      setHost(cfg.host || (ed?.host && ed.host.startsWith('http') ? ed.host : ''))
      setPublicUrl(cfg.public_url || '')
      setUser(cfg.username || '')
      setPassword('')
      setToken('')
      setClientId(extra.client_id || '')
      setClientSecret('')
      setExtraMode(extra.strm_mode || 'proxy')
      setMountFile(cfg.mount_file || '.mount_ok')
      setMountGuard(Boolean(ed?.mountGuard))
    }
  }, [storageModal.open, storageModal.editing])

  const drv = STORAGE_DRIVERS.find(d => d.id === driver) || STORAGE_DRIVERS[0]

  const save = async () => {
    const finalName = name.trim() || drv.name
    if (backendOnline) {
      setSaving(true)
      try {
        const prevExtra = storageModal.editing?.config?.extra || {}
        const nextExtra: Record<string, any> = { ...prevExtra }
        if (driver === 'webdav') nextExtra.strm_mode = extraMode
        if (driver === 'pan123') {
          if (clientId.trim()) nextExtra.client_id = clientId.trim()
          if (clientSecret.trim()) nextExtra.client_secret = clientSecret.trim()
        }
        const payload = {
          id: storageModal.editing?.id || '',
          name: finalName,
          type: driver,
          enabled: true,
          status: storageModal.editing?.status || 'online',
          mountGuard,
          rootPath: rootPath || '/',
          host: driver === 'local' ? '本地目录' : host.trim(),
          config: {
            root_path: rootPath || '/',
            host: driver === 'local' ? '本地目录' : host.trim(),
            public_url: publicUrl.trim(),
            username: user.trim(),
            password,
            token,
            mount_file: mountGuard ? mountFile.trim() : '',
            extra: nextExtra,
          },
        }
        const saved = await api.saveStorage(payload)
        setStorages(prev => (storageModal.editing ? prev.map(s => (s.id === saved.id ? saved : s)) : [...prev, saved]))
        toast.success('存储连接已保存')
        closeStorageModal()
      } catch (e: any) {
        toast.error(`保存失败：${e.message}`)
      } finally {
        setSaving(false)
      }
      return
    }
    if (storageModal.editing) {
      const eid = storageModal.editing.id
      setStorages(prev =>
        prev.map(s => (s.id === eid ? { ...s, name: finalName, rootPath, host: host || s.host, mountGuard } : s)),
      )
    } else {
      setStorages(prev => [
        ...prev,
        {
          id: 'st_' + Date.now(),
          name: finalName,
          type: driver,
          typeLabel: drv.name,
          status: 'online',
          latency: '44 ms',
          usedPct: 14,
          usedLabel: '0.7 TB / 5 TB',
          mountGuard,
          rootPath: rootPath || '/',
          host: host || '已配置',
        },
      ])
    }
    toast.success('存储连接已保存')
    closeStorageModal()
  }

  return (
    <KDialog
      open={storageModal.open}
      onOpenChange={v => !v && closeStorageModal()}
      title={storageModal.editing ? '编辑存储连接' : '添加存储连接'}
      className="modal-storage-frame"
      footer={
        <>
          <span className="text-[12.5px] text-muted-foreground">
            {step === 'pick' ? '支持 本地 / OpenList / WebDAV / 123 云盘 / 光鸭云盘' : '保存后支持一键测速与防掉盘保护'}
          </span>
          <div className="flex items-center gap-2">
            <KButton variant="outline" onClick={closeStorageModal}>取消</KButton>
            {step === 'pick' ? (
              <KButton variant="primary" onClick={() => setStep('config')}>下一步</KButton>
            ) : (
              <KButton variant="primary" disabled={saving} onClick={save}>{saving ? '保存中...' : '保存连接'}</KButton>
            )}
          </div>
        </>
      }
    >
      <div className="min-h-0 flex-1 overflow-y-auto px-5 py-4 [scrollbar-gutter:stable]">
        {step === 'pick' ? (
          <div className="space-y-3">
            <p className="text-[12.5px] text-muted-foreground">
              当前已精简保留本地、OpenList、WebDAV 以及 123 云盘 / 光鸭云盘。
            </p>
            <div className="grid grid-cols-2 gap-2.5 sm:grid-cols-3">
              {STORAGE_DRIVERS.map(d => (
                <button
                  key={d.id}
                  type="button"
                  onClick={() => setDriver(d.id)}
                  className={cn(
                    'flex flex-col gap-0.5 rounded-xl border p-3 text-left transition-colors',
                    driver === d.id
                      ? 'border-primary bg-primary-soft'
                      : 'border-border bg-card hover:bg-subtle',
                  )}
                >
                  <span className="text-[13px] font-medium text-foreground">{d.name}</span>
                  <span className="text-[11.5px] text-muted-foreground">{d.sub}</span>
                </button>
              ))}
            </div>
          </div>
        ) : (
          <div className="space-y-4">
            <div className="flex items-center justify-between gap-2">
              <KButton variant="outline" size="sm" onClick={() => setStep('pick')}>
                <ArrowLeft className="h-3.5 w-3.5" /> 重选类型
              </KButton>
              <span className="rounded-full bg-primary-soft px-2.5 py-0.5 text-[12px] font-medium primary-text">
                {drv.name}
              </span>
            </div>

            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <div className="space-y-1">
                <label className="text-[12.5px] font-medium text-muted-foreground">连接名称</label>
                <KInput value={name} onChange={e => setName(e.target.value)} placeholder={`例如：主力 ${drv.name}`} />
              </div>
              <div className="space-y-1">
                <label className="text-[12.5px] font-medium text-muted-foreground">根目录路径</label>
                <KInput className="font-mono text-[12px]" value={rootPath} onChange={e => setRootPath(e.target.value)} placeholder="/" />
              </div>
            </div>

            {driver !== 'local' && (
              <div className="space-y-1">
                <label className="text-[12.5px] font-medium text-muted-foreground">服务 / 接口地址</label>
                <KInput
                  className="font-mono text-[12px]"
                  value={host}
                  onChange={e => setHost(e.target.value)}
                  placeholder={
                    driver === 'openlist'
                      ? 'http://192.168.31.160:5244'
                      : driver === 'guangya'
                        ? 'https://openapi.guangyapan.com'
                        : driver.startsWith('pan123')
                          ? 'https://open-api.123pan.com'
                          : 'https://dav.example.com'
                  }
                />
              </div>
            )}

            {driver === 'openlist' && (
              <>
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                  <div className="space-y-1">
                    <label className="text-[12.5px] font-medium text-muted-foreground">用户名（推荐，自动登录换 Token）</label>
                    <KInput value={user} onChange={e => setUser(e.target.value)} placeholder="admin" />
                  </div>
                  <div className="space-y-1">
                    <label className="text-[12.5px] font-medium text-muted-foreground">密码</label>
                    <KInput type="password" value={password} onChange={e => setPassword(e.target.value)} placeholder={storageModal.editing ? '留空保持原有密码' : '请填写'} />
                  </div>
                </div>
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                  <div className="space-y-1">
                    <label className="text-[12.5px] font-medium text-muted-foreground">静态访问令牌（可选）</label>
                    <KInput type="password" value={token} onChange={e => setToken(e.target.value)} placeholder={storageModal.editing ? '留空保持原有令牌' : '与账密二选一'} />
                  </div>
                  <div className="space-y-1">
                    <label className="text-[12.5px] font-medium text-muted-foreground">外网直链地址（可选）</label>
                    <KInput className="font-mono text-[12px]" value={publicUrl} onChange={e => setPublicUrl(e.target.value)} placeholder="留空同服务地址" />
                  </div>
                </div>
              </>
            )}

            {driver === 'webdav' && (
              <>
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">WebDAV 生成模式</label>
                  <KTabs
                    fullWidth
                    value={extraMode}
                    onValueChange={setExtraMode}
                    items={[
                      { value: 'proxy', label: '代理解析（推荐，尝试 302 CDN）' },
                      { value: 'direct', label: '直链模式' },
                    ]}
                  />
                </div>
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                  <div className="space-y-1">
                    <label className="text-[12.5px] font-medium text-muted-foreground">账号</label>
                    <KInput value={user} onChange={e => setUser(e.target.value)} placeholder="可选" />
                  </div>
                  <div className="space-y-1">
                    <label className="text-[12.5px] font-medium text-muted-foreground">密码</label>
                    <KInput type="password" value={password} onChange={e => setPassword(e.target.value)} placeholder={storageModal.editing ? '留空保持原有密码' : '请填写'} />
                  </div>
                </div>
              </>
            )}

            {driver === 'pan123' && (
              <>
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                  <div className="space-y-1">
                    <label className="text-[12.5px] font-medium text-muted-foreground">Client ID（自动换 Token）</label>
                    <KInput value={clientId} onChange={e => setClientId(e.target.value)} placeholder="开放平台应用 ID" />
                  </div>
                  <div className="space-y-1">
                    <label className="text-[12.5px] font-medium text-muted-foreground">Client Secret</label>
                    <KInput type="password" value={clientSecret} onChange={e => setClientSecret(e.target.value)} placeholder={storageModal.editing ? '留空保持原有密钥' : '请填写'} />
                  </div>
                </div>
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">或直接填写 AccessToken</label>
                  <KInput type="password" value={token} onChange={e => setToken(e.target.value)} placeholder={storageModal.editing ? '留空保持原有令牌' : '可选'} />
                </div>
              </>
            )}

            {(driver === 'pan123_oauth' || driver === 'guangya') && (
              <div className="space-y-2">
                {driver === 'guangya' && (
                  <div className="rounded-lg border border-border bg-subtle px-3 py-2 text-[12px] text-muted-foreground">
                    光鸭云盘当前接口为只读访问（支持目录浏览、下载与点播 302 直链），请求自动附带 W3C `traceparent` 追踪头。
                  </div>
                )}
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">OAuth AccessToken</label>
                  <KInput type="password" value={token} onChange={e => setToken(e.target.value)} placeholder={storageModal.editing ? '留空保持原有令牌' : '请填写开放平台 AccessToken'} />
                </div>
              </div>
            )}

            {driver === 'local' && (
              <>
                <SwitchRow
                  title="防掉盘保护"
                  desc="检测到标识文件丢失时立即暂停关联任务"
                  checked={mountGuard}
                  onCheckedChange={setMountGuard}
                />
                {mountGuard && (
                  <div className="space-y-1">
                    <label className="text-[12.5px] font-medium text-muted-foreground">挂载标识文件</label>
                    <KInput className="font-mono text-[12px]" value={mountFile} onChange={e => setMountFile(e.target.value)} placeholder=".mount_ok" />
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
