import React, { useEffect, useState } from 'react'
import { IconArrowLeft, IconChevronDown, IconChevronRight } from '@/components/icons/AppIcons'
import { toast } from 'sonner'
import { STORAGE_DRIVERS, useApp } from '@/data/store'
import { api } from '@/lib/api'
import { KButton, KDialog, KInput, KTabs, SwitchRow } from '@/components/kit/KitPrimitives'
import { cn } from '@/lib/utils'

export function StorageModal() {
  const { storageModal, closeStorageModal, setStorages, setStorageCapabilities, backendOnline } = useApp()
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
  // Guangya api_full options
  const [gyAuthMode, setGyAuthMode] = useState<'openapi_readonly' | 'api_full'>('openapi_readonly')
  const [gyApiBase, setGyApiBase] = useState('https://api.guangyapan.com')
  const [gyAccountBase, setGyAccountBase] = useState('https://account.guangyapan.com')
  const [gyRefreshToken, setGyRefreshToken] = useState('')
  const [gyClientId, setGyClientId] = useState('')
  const [gyDeviceId, setGyDeviceId] = useState('')
  // Pan123 optional share channel options
  const [p123ShareMode, setP123ShareMode] = useState<'web_token' | 'external_adapter' | 'disabled'>('web_token')
  const [p123WebToken, setP123WebToken] = useState('')
  const [p123WebApiBase, setP123WebApiBase] = useState('')
  const [p123ExternalUrl, setP123ExternalUrl] = useState('')
  const [p123ShareExpanded, setP123ShareExpanded] = useState(false)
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
      setGyAuthMode(extra.auth_mode === 'api_full' ? 'api_full' : 'openapi_readonly')
      setGyApiBase(extra.api_base || 'https://api.guangyapan.com')
      setGyAccountBase(extra.account_base || 'https://account.guangyapan.com')
      setGyRefreshToken('')
      setGyClientId(extra.client_id || '')
      setGyDeviceId(extra.device_id || '')
      const sm = extra.share_mode === 'disabled' || extra.share_mode === 'external_adapter' ? extra.share_mode : 'web_token'
      setP123ShareMode(sm)
      setP123WebToken('')
      setP123WebApiBase(extra.web_api_base || '')
      setP123ExternalUrl(extra.external_share_url || '')
      setP123ShareExpanded(Boolean(extra.web_api_base || extra.external_share_url || extra.share_mode))
    }
  }, [storageModal.open, storageModal.editing])

  const drv = STORAGE_DRIVERS.find(d => d.id === driver) || STORAGE_DRIVERS[0]

  const save = async () => {
    const finalName = name.trim() || drv.name
    const isEditing = Boolean(storageModal.editing)
    const sameDriver = isEditing && storageModal.editing?.type === driver

    if (driver === 'local') {
      if (!rootPath.trim()) {
        toast.error('请填写本地存储根目录路径')
        return
      }
      if (mountGuard && !mountFile.trim()) {
        toast.error('开启防掉盘保护时请填写挂载标识文件名')
        return
      }
    } else {
      const effectiveHost =
        driver === 'guangya' && gyAuthMode === 'api_full' && !host.trim()
          ? (gyApiBase.trim() || 'https://api.guangyapan.com')
          : host.trim()
      if (!effectiveHost || !/^https?:\/\/.+/i.test(effectiveHost)) {
        toast.error('请填写以 http:// 或 https:// 开头的有效服务地址')
        return
      }
      if (!sameDriver) {
        if (driver === 'openlist') {
          const hasCred = Boolean(user.trim() && password)
          if (!hasCred && !token.trim()) {
            toast.error('OpenList 请填写「用户名 + 密码」或「静态访问令牌」')
            return
          }
        } else if (driver === 'webdav') {
          if (user.trim() && !password) {
            toast.error('填写 WebDAV 账号时请同时填写密码')
            return
          }
        } else if (driver === 'pan123') {
          const hasClient = Boolean(clientId.trim() && clientSecret.trim())
          if (!hasClient && !token.trim()) {
            toast.error('123 云盘请填写「Client ID + Client Secret」或「AccessToken」')
            return
          }
        } else if ((driver === 'pan123_oauth' || driver === 'guangya') && !token.trim()) {
          toast.error(`请填写 ${drv.name} 的 OAuth AccessToken`)
          return
        }
      }
    }

    if (backendOnline) {
      setSaving(true)
      try {
        const nextExtra: Record<string, any> = {}
        if (driver === 'webdav') nextExtra.strm_mode = extraMode
        if (driver === 'pan123' || driver === 'pan123_oauth') {
          if (driver === 'pan123') {
            if (clientId.trim()) nextExtra.client_id = clientId.trim()
            if (clientSecret.trim()) nextExtra.client_secret = clientSecret.trim()
          }
          nextExtra.share_mode = p123ShareMode
          if (p123WebToken.trim()) nextExtra.web_auth_token = p123WebToken.trim()
          if (p123WebApiBase.trim()) nextExtra.web_api_base = p123WebApiBase.trim()
          if (p123ExternalUrl.trim()) nextExtra.external_share_url = p123ExternalUrl.trim()
        }
        if (driver === 'guangya') {
          nextExtra.auth_mode = gyAuthMode
          if (gyAuthMode === 'api_full') {
            nextExtra.api_base = gyApiBase.trim() || 'https://api.guangyapan.com'
            nextExtra.account_base = gyAccountBase.trim() || 'https://account.guangyapan.com'
            if (gyRefreshToken.trim()) nextExtra.refresh_token = gyRefreshToken.trim()
            if (gyClientId.trim()) nextExtra.client_id = gyClientId.trim()
            if (gyDeviceId.trim()) nextExtra.device_id = gyDeviceId.trim()
          }
        }
        const safeRoot = rootPath.trim() || '/'
        const savedHost =
          driver === 'local'
            ? '本地目录'
            : driver === 'guangya' && gyAuthMode === 'api_full' && !host.trim()
              ? (gyApiBase.trim() || 'https://api.guangyapan.com')
              : host.trim()
        const editing = storageModal.editing
        const payload = {
          id: editing?.id || '',
          name: finalName,
          type: driver,
          enabled: editing?.enabled ?? true,
          status: editing?.status || 'online',
          usedPct: editing?.usedPct ?? 0,
          usedLabel: editing?.usedLabel ?? '',
          lastError: editing?.lastError ?? '',
          mountGuard: driver === 'local' ? mountGuard : false,
          rootPath: safeRoot,
          host: savedHost,
          config: {
            root_path: safeRoot,
            host: savedHost,
            public_url: driver === 'openlist' ? publicUrl.trim() : '',
            username: driver === 'openlist' || driver === 'webdav' ? user.trim() : '',
            password: driver === 'openlist' || driver === 'webdav' ? password : '',
            token: driver !== 'local' && driver !== 'webdav' ? token : '',
            mount_file: driver === 'local' && mountGuard ? mountFile.trim() : '',
            extra: nextExtra,
          },
        }
        const saved = await api.saveStorage(payload)
        setStorages(prev => (prev.some(s => s.id === saved.id) ? prev.map(s => (s.id === saved.id ? saved : s)) : [...prev, saved]))
        try {
          const caps = await api.getStorageCapabilities(saved.id)
          setStorageCapabilities(prev => ({ ...prev, [saved.id]: caps }))
        } catch { /* ignore non-blocking caps refresh */ }
        toast.success('存储连接已保存')
        closeStorageModal()
      } catch (e: any) {
        toast.error(`保存失败：${e.message}`)
      } finally {
        setSaving(false)
      }
      return
    }
    const safeRoot = rootPath.trim() || '/'
    if (storageModal.editing) {
      const eid = storageModal.editing.id
      setStorages(prev =>
        prev.map(s => (s.id === eid ? { ...s, name: finalName, type: driver, typeLabel: drv.name, rootPath: safeRoot, host: driver === 'local' ? '本地目录' : (host.trim() || s.host), mountGuard: driver === 'local' ? mountGuard : false } : s)),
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
          mountGuard: driver === 'local' ? mountGuard : false,
          rootPath: safeRoot,
          host: driver === 'local' ? '本地目录' : (host.trim() || '已配置'),
          config: { root_path: safeRoot, host: driver === 'local' ? '本地目录' : host.trim(), username: user.trim(), mount_file: mountGuard ? mountFile.trim() : '' },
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
            {step === 'pick' ? '支持 本地 / OpenList / WebDAV / 123 云盘 / 光鸭云盘' : '保存后可随时测试连通性与访问延时'}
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
              选择要添加的存储类型；如需接入夸克、115 等其他网盘，推荐通过 OpenList 统一挂载。
            </p>
            <div className="grid grid-cols-2 gap-2.5 sm:grid-cols-3">
              {STORAGE_DRIVERS.map(d => (
                <button
                  key={d.id}
                  type="button"
                  onClick={() => {
                    if (d.id !== driver) {
                      setDriver(d.id)
                      setHost('')
                      setPublicUrl('')
                      setUser('')
                      setPassword('')
                      setToken('')
                      setClientId('')
                      setClientSecret('')
                      setExtraMode('proxy')
                      setMountGuard(false)
                      setMountFile('.mount_ok')
                      setGyAuthMode('openapi_readonly')
                      setGyApiBase('https://api.guangyapan.com')
                      setGyAccountBase('https://account.guangyapan.com')
                      setGyRefreshToken('')
                      setGyClientId('')
                      setGyDeviceId('')
                      setP123ShareMode('web_token')
                      setP123WebToken('')
                      setP123WebApiBase('')
                      setP123ExternalUrl('')
                      setP123ShareExpanded(false)
                    }
                  }}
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
                <IconArrowLeft className="h-3.5 w-3.5" /> 重选类型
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

            {driver !== 'local' && !(driver === 'guangya' && gyAuthMode === 'api_full') && (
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
                    <label className="text-[12.5px] font-medium text-muted-foreground">用户名（推荐，自动登录并刷新令牌）</label>
                    <KInput value={user} onChange={e => setUser(e.target.value)} placeholder="admin" />
                  </div>
                  <div className="space-y-1">
                    <label className="text-[12.5px] font-medium text-muted-foreground">密码</label>
                    <KInput type="password" value={password} onChange={e => setPassword(e.target.value)} placeholder={storageModal.editing ? '留空保持原有密码' : '请填写'} />
                  </div>
                </div>
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                  <div className="space-y-1">
                    <label className="text-[12.5px] font-medium text-muted-foreground">静态访问令牌（优先于账密）</label>
                    <KInput type="password" value={token} onChange={e => setToken(e.target.value)} placeholder={storageModal.editing?.type === 'openlist' ? '留空保持原有令牌' : '可选，与账密二选一'} />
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
                      { value: 'proxy', label: '代理解析（推荐）' },
                      { value: 'direct', label: '直链模式' },
                    ]}
                  />
                  <p className="text-[11.5px] text-muted-foreground">代理解析自动跟随跳转获取最终直链加速起播。</p>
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
                    <label className="text-[12.5px] font-medium text-muted-foreground">Client ID（应用 ID，自动刷新令牌）</label>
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

            {driver === 'pan123_oauth' && (
              <div className="space-y-1">
                <label className="text-[12.5px] font-medium text-muted-foreground">OAuth AccessToken</label>
                <KInput type="password" value={token} onChange={e => setToken(e.target.value)} placeholder={storageModal.editing ? '留空保持原有令牌' : '请填写开放平台 AccessToken'} />
              </div>
            )}

            {(driver === 'pan123' || driver === 'pan123_oauth') && (
              <div className="rounded-xl border border-border bg-subtle/60">
                <button
                  type="button"
                  onClick={() => setP123ShareExpanded(v => !v)}
                  className="flex w-full items-center justify-between px-3.5 py-2.5 text-left text-[13px] font-medium text-foreground"
                >
                  <span>分享转存通道（可选）</span>
                  {p123ShareExpanded ? (
                    <IconChevronDown className="h-4 w-4 text-muted-foreground" />
                  ) : (
                    <IconChevronRight className="h-4 w-4 text-muted-foreground" />
                  )}
                </button>
                {p123ShareExpanded && (
                  <div className="space-y-3 border-t border-border/75 px-3.5 py-3">
                    <KTabs
                      fullWidth
                      value={p123ShareMode}
                      onValueChange={v => setP123ShareMode(v as 'web_token' | 'external_adapter' | 'disabled')}
                      items={[
                        { value: 'web_token', label: 'Web 令牌（默认）' },
                        { value: 'external_adapter', label: '外部适配器' },
                        { value: 'disabled', label: '仅 OpenAPI' },
                      ]}
                    />
                    <p className="text-[11.5px] text-muted-foreground">
                      未配置 Web 分享令牌时，123 云盘仍支持 OpenAPI 读写、磁力离线与秒传探测；分享转存会自动降级为待确认。
                    </p>
                    {p123ShareMode === 'web_token' && (
                      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                        <div className="space-y-1">
                          <label className="text-[12px] font-medium text-muted-foreground">Web 分享授权令牌</label>
                          <KInput
                            type="password"
                            value={p123WebToken}
                            onChange={e => setP123WebToken(e.target.value)}
                            placeholder={storageModal.editing ? '留空保持原有令牌' : '填入 web_auth_token 启用自动转存'}
                          />
                        </div>
                        <div className="space-y-1">
                          <label className="text-[12px] font-medium text-muted-foreground">Web API 地址（可选）</label>
                          <KInput
                            className="font-mono text-[12px]"
                            value={p123WebApiBase}
                            onChange={e => setP123WebApiBase(e.target.value)}
                            placeholder="留空使用默认接口"
                          />
                        </div>
                      </div>
                    )}
                    {p123ShareMode === 'external_adapter' && (
                      <div className="space-y-1">
                        <label className="text-[12px] font-medium text-muted-foreground">外部转存适配器地址</label>
                        <KInput
                          className="font-mono text-[12px]"
                          value={p123ExternalUrl}
                          onChange={e => setP123ExternalUrl(e.target.value)}
                          placeholder="http://127.0.0.1:9099"
                        />
                      </div>
                    )}
                  </div>
                )}
              </div>
            )}

            {driver === 'guangya' && (
              <div className="space-y-3">
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">认证与能力模式</label>
                  <KTabs
                    fullWidth
                    value={gyAuthMode}
                    onValueChange={v => setGyAuthMode(v as 'openapi_readonly' | 'api_full')}
                    items={[
                      { value: 'openapi_readonly', label: '只读模式（OpenAPI）' },
                      { value: 'api_full', label: '全能模式（api_full）' },
                    ]}
                  />
                </div>
                {gyAuthMode === 'openapi_readonly' ? (
                  <div className="rounded-lg border border-border bg-subtle px-3 py-2 text-[12px] text-muted-foreground">
                    只读模式支持浏览目录、生成 STRM 与 302 直链播放，不支持写入、分享转存或磁力离线。
                  </div>
                ) : (
                  <div className="space-y-3 rounded-xl border border-border bg-subtle/60 p-3.5">
                    <div className="text-[12px] text-muted-foreground">
                      全能模式解锁目录读写、分享转存、磁力离线与秒传探测；未命中秒传绝不自动实传耗流量。
                    </div>
                    <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                      <div className="space-y-1">
                        <label className="text-[12px] font-medium text-muted-foreground">API 地址</label>
                        <KInput className="font-mono text-[12px]" value={gyApiBase} onChange={e => setGyApiBase(e.target.value)} placeholder="https://api.guangyapan.com" />
                      </div>
                      <div className="space-y-1">
                        <label className="text-[12px] font-medium text-muted-foreground">账号服务地址</label>
                        <KInput className="font-mono text-[12px]" value={gyAccountBase} onChange={e => setGyAccountBase(e.target.value)} placeholder="https://account.guangyapan.com" />
                      </div>
                    </div>
                    <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                      <div className="space-y-1">
                        <label className="text-[12px] font-medium text-muted-foreground">Client ID（可选）</label>
                        <KInput value={gyClientId} onChange={e => setGyClientId(e.target.value)} placeholder="留空使用默认" />
                      </div>
                      <div className="space-y-1">
                        <label className="text-[12px] font-medium text-muted-foreground">设备 ID（可选）</label>
                        <KInput value={gyDeviceId} onChange={e => setGyDeviceId(e.target.value)} placeholder="留空自动生成" />
                      </div>
                    </div>
                  </div>
                )}
                <div className={cn('grid grid-cols-1 gap-3', gyAuthMode === 'api_full' && 'sm:grid-cols-2')}>
                  <div className="space-y-1">
                    <label className="text-[12.5px] font-medium text-muted-foreground">AccessToken</label>
                    <KInput type="password" value={token} onChange={e => setToken(e.target.value)} placeholder={storageModal.editing ? '留空保持原有令牌' : '请填写 AccessToken'} />
                  </div>
                  {gyAuthMode === 'api_full' && (
                    <div className="space-y-1">
                      <label className="text-[12.5px] font-medium text-muted-foreground">RefreshToken（可选，自动续期）</label>
                      <KInput type="password" value={gyRefreshToken} onChange={e => setGyRefreshToken(e.target.value)} placeholder={storageModal.editing ? '留空保持原有令牌' : '可选'} />
                    </div>
                  )}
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
                    <label className="text-[12.5px] font-medium text-muted-foreground">挂载标识文件（相对于上述根目录）</label>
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
