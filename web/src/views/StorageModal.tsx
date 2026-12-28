import React, { useEffect, useRef, useState } from 'react'
import { IconArrowLeft, IconCheck, IconChevronDown, IconChevronRight, IconRefresh } from '@/components/icons/AppIcons'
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

  // Pan123 login modes: password | qr | openapi
  const [p123Tab, setP123Tab] = useState<'password' | 'qr' | 'openapi'>('password')
  const [p123ShareMode, setP123ShareMode] = useState<'web_token' | 'external_adapter' | 'disabled'>('web_token')
  const [p123WebToken, setP123WebToken] = useState('')
  const [p123WebApiBase, setP123WebApiBase] = useState('')
  const [p123ExternalUrl, setP123ExternalUrl] = useState('')
  const [p123ShareExpanded, setP123ShareExpanded] = useState(false)
  const [p123AllowUpload, setP123AllowUpload] = useState(true)
  const [p123LoginBusy, setP123LoginBusy] = useState(false)
  const [p123LoggedIn, setP123LoggedIn] = useState(false)

  // Guangya login modes: qr | sms | manual
  const [gyTab, setGyTab] = useState<'qr' | 'sms' | 'manual'>('qr')
  const [gyAuthMode, setGyAuthMode] = useState<'openapi_readonly' | 'api_full'>('api_full')
  const [gyApiBase, setGyApiBase] = useState('https://api.guangyapan.com')
  const [gyAccountBase, setGyAccountBase] = useState('https://account.guangyapan.com')
  const [gyRefreshToken, setGyRefreshToken] = useState('')
  const [gyClientId, setGyClientId] = useState('')
  const [gyDeviceId, setGyDeviceId] = useState('')
  const [gyAllowUpload, setGyAllowUpload] = useState(false)
  const [gyPhone, setGyPhone] = useState('')
  const [gySmsCode, setGySmsCode] = useState('')
  const [gyCaptchaToken, setGyCaptchaToken] = useState('')
  const [gyCaptchaURL, setGyCaptchaURL] = useState('')
  const [gyVerificationID, setGyVerificationID] = useState('')
  const [gySmsBusy, setGySmsBusy] = useState(false)
  const [gySmsSent, setGySmsSent] = useState(false)
  const [gyLoggedIn, setGyLoggedIn] = useState(false)

  // Shared QR session state
  const [qrSessionId, setQrSessionId] = useState('')
  const [qrImage, setQrImage] = useState('')
  const [qrStatus, setQrStatus] = useState('')
  const [qrMessage, setQrMessage] = useState('')
  const [qrBusy, setQrBusy] = useState(false)
  const pollTimerRef = useRef<number | null>(null)
  const pollGenRef = useRef(0)

  const [saving, setSaving] = useState(false)

  const stopQRPoll = () => {
    pollGenRef.current += 1
    if (pollTimerRef.current !== null) {
      window.clearTimeout(pollTimerRef.current)
      pollTimerRef.current = null
    }
  }

  const resetAuthUI = () => {
    stopQRPoll()
    setQrSessionId('')
    setQrImage('')
    setQrStatus('')
    setQrMessage('')
    setQrBusy(false)
    setP123LoggedIn(false)
    setGyLoggedIn(false)
    setGySmsSent(false)
    setGyCaptchaURL('')
    setGyVerificationID('')
    setGySmsCode('')
  }

  useEffect(() => () => stopQRPoll(), [])

  useEffect(() => {
    if (!storageModal.open) {
      stopQRPoll()
      return
    }
    resetAuthUI()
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

    // Pan123 defaults
    const hasOpenAPI = Boolean(extra.client_id || extra.auth_mode === 'openapi')
    setP123Tab(hasOpenAPI ? 'openapi' : 'password')
    const sm = extra.share_mode === 'disabled' || extra.share_mode === 'external_adapter' ? extra.share_mode : 'web_token'
    setP123ShareMode(sm)
    setP123WebToken('')
    setP123WebApiBase(extra.web_api_base || '')
    setP123ExternalUrl(extra.external_share_url || '')
    setP123ShareExpanded(Boolean(extra.web_api_base || extra.external_share_url))
    setP123AllowUpload(extra.allow_upload !== false)

    // Guangya defaults
    setGyAuthMode(extra.auth_mode === 'openapi_readonly' ? 'openapi_readonly' : 'api_full')
    setGyTab(ed?.type === 'guangya' ? 'manual' : 'qr')
    setGyApiBase(extra.api_base || 'https://api.guangyapan.com')
    setGyAccountBase(extra.account_base || 'https://account.guangyapan.com')
    setGyRefreshToken('')
    setGyClientId(extra.client_id || '')
    setGyDeviceId(extra.device_id || '')
    setGyAllowUpload(Boolean(extra.allow_upload))
    setGyPhone('')
    setGyCaptchaToken('')
  }, [storageModal.open, storageModal.editing])

  const drv = STORAGE_DRIVERS.find(d => d.id === driver) || STORAGE_DRIVERS[0]
  const isPan123 = driver === 'pan123' || driver === 'pan123_oauth'

  const startQR = async (targetDriver: string) => {
    if (!backendOnline) {
      toast.info('离线演示模式下无法发起真实扫码登录')
      return
    }
    stopQRPoll()
    setQrBusy(true)
    setQrStatus('pending')
    setQrMessage('正在生成二维码...')
    try {
      const extra: Record<string, string> = {}
      if (targetDriver === 'guangya') {
        if (gyAccountBase.trim()) extra.account_base = gyAccountBase.trim()
        if (gyClientId.trim()) extra.client_id = gyClientId.trim()
        if (gyDeviceId.trim()) extra.device_id = gyDeviceId.trim()
      }
      const sess = await api.startStorageQR(targetDriver, name.trim() || drv.name, extra)
      setQrSessionId(sess.id)
      setQrImage(sess.qrImage || '')
      setQrStatus(sess.status)
      setQrMessage(sess.message || '请使用手机 App 扫码')

      const gen = pollGenRef.current
      let netRetries = 0
      const scheduleNext = (delayMs: number) => {
        if (pollGenRef.current !== gen) return
        pollTimerRef.current = window.setTimeout(async () => {
          if (pollGenRef.current !== gen) return
          try {
            const p = await api.pollStorageQR(sess.id)
            if (pollGenRef.current !== gen) return
            netRetries = 0
            setQrStatus(p.status)
            setQrMessage(p.message || '')
            if (p.status === 'authorized') {
              stopQRPoll()
              if (targetDriver === 'guangya') {
                if (p.token) setToken(p.token)
                if (p.refreshToken) setGyRefreshToken(p.refreshToken)
                if (p.extra?.device_id) setGyDeviceId(String(p.extra.device_id))
                if (p.extra?.client_id) setGyClientId(String(p.extra.client_id))
                setGyAuthMode('api_full')
                setGyLoggedIn(true)
                toast.success('光鸭云盘扫码登录成功，点击「保存连接」生效')
              } else {
                if (p.token) {
                  setToken(p.token)
                  setP123WebToken(p.token)
                }
                setP123LoggedIn(true)
                toast.success('123 云盘扫码登录成功，点击「保存连接」生效')
              }
              return
            }
            if (p.status === 'expired' || p.status === 'cancelled' || p.status === 'failed') {
              stopQRPoll()
              return
            }
            scheduleNext(1500)
          } catch {
            if (pollGenRef.current !== gen) return
            netRetries += 1
            if (netRetries <= 5) {
              setQrMessage(`网络波动，重试中 (${netRetries}/5)...`)
              scheduleNext(2000)
              return
            }
            stopQRPoll()
            setQrStatus('failed')
            setQrMessage('网络持续异常，请点击「重新生成二维码」重试')
          }
        }, delayMs)
      }
      scheduleNext(1500)
    } catch (e: any) {
      setQrStatus('failed')
      setQrMessage(e.message || '生成二维码失败')
      toast.error(e.message || '生成二维码失败')
    } finally {
      setQrBusy(false)
    }
  }

  const handlePan123PasswordLogin = async () => {
    if (!user.trim() || !password) {
      toast.error('请填写 123 云盘账号（手机号或邮箱）与密码')
      return
    }
    if (!backendOnline) {
      toast.info('离线演示模式下跳过真实登录验证')
      return
    }
    setP123LoginBusy(true)
    try {
      const res = await api.loginPan123Password(user.trim(), password, storageModal.editing?.id || '')
      setToken(res.token)
      setP123WebToken(res.token)
      setP123LoggedIn(true)
      toast.success(res.message || '123 云盘登录成功，点击「保存连接」生效')
    } catch (e: any) {
      toast.error(e.message || '账号密码登录失败')
    } finally {
      setP123LoginBusy(false)
    }
  }

  const handleGuangyaSendSMS = async () => {
    if (!gyPhone.trim()) {
      toast.error('请先填写光鸭绑定手机号')
      return
    }
    if (!backendOnline) {
      toast.info('离线演示模式下跳过发送验证码')
      return
    }
    setGySmsBusy(true)
    setGyCaptchaURL('')
    try {
      const extra: Record<string, string> = {}
      if (gyAccountBase.trim()) extra.account_base = gyAccountBase.trim()
      if (gyClientId.trim()) extra.client_id = gyClientId.trim()
      if (gyDeviceId.trim()) extra.device_id = gyDeviceId.trim()
      if (gyCaptchaToken.trim()) extra.captcha_token = gyCaptchaToken.trim()
      const res = await api.sendGuangyaSMS(gyPhone.trim(), extra)
      if (res.deviceId) setGyDeviceId(res.deviceId)
      if (res.captchaToken) setGyCaptchaToken(res.captchaToken)
      if (res.captchaUrl) {
        setGyCaptchaURL(res.captchaUrl)
        toast.warning('上游要求先完成人机验证，请打开提示链接并填入 captcha_token')
      } else if (res.verificationId) {
        setGyVerificationID(res.verificationId)
        setGySmsSent(true)
        toast.success(res.message || '短信验证码已发送')
      }
    } catch (e: any) {
      toast.error(e.message || '发送验证码失败')
    } finally {
      setGySmsBusy(false)
    }
  }

  const handleGuangyaVerifySMS = async () => {
    if (!gyPhone.trim() || !gySmsCode.trim() || !gyVerificationID) {
      toast.error('请先发送并填写短信验证码')
      return
    }
    setGySmsBusy(true)
    try {
      const res = await api.verifyGuangyaSMS({
        phone: gyPhone.trim(),
        code: gySmsCode.trim(),
        verificationId: gyVerificationID,
        captchaToken: gyCaptchaToken.trim(),
        deviceId: gyDeviceId.trim(),
        storageId: storageModal.editing?.id || '',
        extra: {
          account_base: gyAccountBase.trim() || 'https://account.guangyapan.com',
          ...(gyClientId.trim() ? { client_id: gyClientId.trim() } : {}),
        },
      })
      setToken(res.token)
      if (res.refreshToken) setGyRefreshToken(res.refreshToken)
      if (res.extra?.device_id) setGyDeviceId(String(res.extra.device_id))
      setGyAuthMode('api_full')
      setGyLoggedIn(true)
      toast.success(res.message || '光鸭验证码登录成功，点击「保存连接」生效')
    } catch (e: any) {
      toast.error(e.message || '验证码登录失败')
    } finally {
      setGySmsBusy(false)
    }
  }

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
    } else if (isPan123) {
      if (!sameDriver && !token.trim() && !p123WebToken.trim()) {
        if (p123Tab === 'password' && (!user.trim() || !password)) {
          toast.error('请填写账号密码并验证登录，或切换扫码登录')
          return
        }
        if (p123Tab === 'qr') {
          toast.error('请先完成扫码授权登录')
          return
        }
        if (p123Tab === 'openapi' && (!clientId.trim() || !clientSecret.trim())) {
          toast.error('请填写「Client ID + Client Secret」或直接填写 AccessToken')
          return
        }
      }
    } else if (driver === 'guangya') {
      if (!sameDriver && !token.trim()) {
        if (gyTab === 'qr') {
          toast.error('请先完成光鸭扫码授权登录')
          return
        }
        if (gyTab === 'sms') {
          toast.error('请先完成短信验证码登录')
          return
        }
        toast.error('请填写光鸭 AccessToken')
        return
      }
    } else {
      const h = host.trim()
      if (!h || !/^https?:\/\/.+/i.test(h)) {
        toast.error('请填写以 http:// 或 https:// 开头的有效服务地址')
        return
      }
      if (!sameDriver) {
        if (driver === 'openlist' && !(user.trim() && password) && !token.trim()) {
          toast.error('OpenList 请填写「用户名 + 密码」或「静态访问令牌」')
          return
        }
        if (driver === 'webdav' && user.trim() && !password) {
          toast.error('填写 WebDAV 账号时请同时填写密码')
          return
        }
      }
    }

    const effectiveHost =
      driver === 'local'
        ? '本地目录'
        : isPan123
          ? (p123Tab === 'openapi' ? (host.trim() || 'https://open-api.123pan.com') : (host.trim() || 'https://yun.123pan.com'))
          : driver === 'guangya'
            ? (gyAuthMode === 'api_full' ? (gyApiBase.trim() || 'https://api.guangyapan.com') : (host.trim() || 'https://openapi.guangyapan.com'))
            : host.trim()

    if (backendOnline) {
      setSaving(true)
      try {
        const nextExtra: Record<string, any> = {}
        if (driver === 'webdav') nextExtra.strm_mode = extraMode
        if (isPan123) {
          const isWeb = p123Tab !== 'openapi'
          nextExtra.auth_mode = isWeb ? 'web' : 'openapi'
          nextExtra.allow_upload = p123AllowUpload
          if (!isWeb) {
            if (clientId.trim()) nextExtra.client_id = clientId.trim()
            if (clientSecret.trim()) nextExtra.client_secret = clientSecret.trim()
          }
          nextExtra.share_mode = isWeb ? 'web_token' : p123ShareMode
          if (p123WebToken.trim()) nextExtra.web_auth_token = p123WebToken.trim()
          if (p123WebApiBase.trim()) nextExtra.web_api_base = p123WebApiBase.trim()
          if (p123ExternalUrl.trim()) nextExtra.external_share_url = p123ExternalUrl.trim()
        }
        if (driver === 'guangya') {
          nextExtra.auth_mode = gyAuthMode
          nextExtra.allow_upload = gyAllowUpload
          if (gyAuthMode === 'api_full') {
            nextExtra.api_base = gyApiBase.trim() || 'https://api.guangyapan.com'
            nextExtra.account_base = gyAccountBase.trim() || 'https://account.guangyapan.com'
            if (gyRefreshToken.trim()) nextExtra.refresh_token = gyRefreshToken.trim()
            if (gyClientId.trim()) nextExtra.client_id = gyClientId.trim()
            if (gyDeviceId.trim()) nextExtra.device_id = gyDeviceId.trim()
          }
        }
        const safeRoot = rootPath.trim() || '/'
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
          host: effectiveHost,
          config: {
            root_path: safeRoot,
            host: effectiveHost,
            public_url: driver === 'openlist' ? publicUrl.trim() : '',
            username: driver === 'openlist' || driver === 'webdav' || isPan123 ? user.trim() : '',
            password: driver === 'openlist' || driver === 'webdav' || isPan123 ? password : '',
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
        } catch { /* ignore */ }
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
        prev.map(s => (s.id === eid ? { ...s, name: finalName, type: driver, typeLabel: drv.name, rootPath: safeRoot, host: effectiveHost, mountGuard: driver === 'local' ? mountGuard : false } : s)),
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
          host: effectiveHost,
          config: { root_path: safeRoot, host: effectiveHost, username: user.trim(), mount_file: mountGuard ? mountFile.trim() : '' },
        },
      ])
    }
    toast.success('存储连接已保存')
    closeStorageModal()
  }

  return (
    <KDialog
      open={storageModal.open}
      onOpenChange={v => {
        if (!v) {
          stopQRPoll()
          closeStorageModal()
        }
      }}
      title={storageModal.editing ? '编辑存储连接' : '添加存储连接'}
      className="modal-storage-frame"
      footer={
        <>
          <span className="text-[12.5px] text-muted-foreground">
            {step === 'pick' ? '支持 本地 / OpenList / WebDAV / 123 云盘 / 光鸭云盘' : '保存后立即可用 302 播放、离线下载与秒传'}
          </span>
          <div className="flex items-center gap-2">
            <KButton variant="outline" onClick={() => { stopQRPoll(); closeStorageModal() }}>取消</KButton>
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
                      resetAuthUI()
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
                      setP123Tab('password')
                      setGyTab('qr')
                      setGyAuthMode('api_full')
                      setGyAllowUpload(false)
                      setP123AllowUpload(true)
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
              <KButton variant="outline" size="sm" onClick={() => { stopQRPoll(); setStep('pick') }}>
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

            {(driver === 'openlist' || driver === 'webdav') && (
              <div className="space-y-1">
                <label className="text-[12.5px] font-medium text-muted-foreground">服务 / 接口地址</label>
                <KInput
                  className="font-mono text-[12px]"
                  value={host}
                  onChange={e => setHost(e.target.value)}
                  placeholder={driver === 'openlist' ? 'http://192.168.31.160:5244' : 'https://dav.example.com'}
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

            {isPan123 && (
              <div className="space-y-3">
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">123 云盘登录方式</label>
                  <KTabs
                    fullWidth
                    value={p123Tab}
                    onValueChange={v => {
                      stopQRPoll()
                      setP123Tab(v as 'password' | 'qr' | 'openapi')
                    }}
                    items={[
                      { value: 'password', label: '账号密码登录（推荐）' },
                      { value: 'qr', label: '扫码登录' },
                      { value: 'openapi', label: '开放平台密钥' },
                    ]}
                  />
                </div>

                {p123Tab === 'password' && (
                  <div className="space-y-3 rounded-xl border border-border bg-subtle/50 p-3.5">
                    <div className="text-[12px] text-muted-foreground">
                      使用 OpenList 同源 Web 协议：登录成功后自动解锁完整目录、302 直链播放、分享转存、离线下载、秒传与分片上传，且 401 自动续期。
                    </div>
                    <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                      <div className="space-y-1">
                        <label className="text-[12px] font-medium text-muted-foreground">手机号 / 邮箱</label>
                        <KInput value={user} onChange={e => setUser(e.target.value)} placeholder="13800138000 或邮箱" />
                      </div>
                      <div className="space-y-1">
                        <label className="text-[12px] font-medium text-muted-foreground">密码</label>
                        <KInput type="password" value={password} onChange={e => setPassword(e.target.value)} placeholder={storageModal.editing ? '留空保持原有密码' : '请填写登录密码'} />
                      </div>
                    </div>
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      {p123LoggedIn ? (
                        <span className="inline-flex items-center gap-1 text-[12.5px] font-medium success-text">
                          <IconCheck className="h-4 w-4" /> 已验证登录，保存即可生效
                        </span>
                      ) : (
                        <span className="text-[11.5px] text-muted-foreground">点击右侧验证并获取 Web 登录令牌</span>
                      )}
                      <KButton variant="outline" size="sm" disabled={p123LoginBusy} onClick={() => void handlePan123PasswordLogin()}>
                        {p123LoginBusy ? '登录中...' : '验证登录'}
                      </KButton>
                    </div>
                  </div>
                )}

                {p123Tab === 'qr' && (
                  <div className="flex flex-col items-center gap-3 rounded-xl border border-border bg-subtle/50 p-4 text-center">
                    {qrImage ? (
                      <img src={qrImage} alt="123 云盘登录二维码" className="h-44 w-44 rounded-lg border border-border bg-white p-1.5" />
                    ) : (
                      <div className="grid h-44 w-44 place-items-center rounded-lg border border-dashed border-border bg-card text-[12px] text-muted-foreground">
                        点击下方按钮生成二维码
                      </div>
                    )}
                    <div
                      className={cn(
                        'inline-flex items-center gap-1.5 text-[12.5px]',
                        qrStatus === 'authorized'
                          ? 'font-medium success-text'
                          : qrStatus === 'scanned'
                            ? 'font-medium primary-text'
                            : qrStatus === 'failed' || qrStatus === 'expired' || qrStatus === 'cancelled'
                              ? 'destructive-text'
                              : 'text-muted-foreground',
                      )}
                    >
                      {qrStatus === 'authorized' && <IconCheck className="h-4 w-4" />}
                      <span>{qrMessage || '支持使用 123 云盘 App 或微信扫一扫登录（自动开启全能 Web 模式）'}</span>
                    </div>
                    <KButton variant="outline" size="sm" disabled={qrBusy} onClick={() => void startQR('pan123')}>
                      <IconRefresh className={cn('h-3.5 w-3.5', qrBusy && 'animate-spin')} />
                      {qrSessionId ? '重新生成二维码' : '生成 123 扫码二维码'}
                    </KButton>
                  </div>
                )}

                {p123Tab === 'openapi' && (
                  <div className="space-y-3">
                    <div className="space-y-1">
                      <label className="text-[12.5px] font-medium text-muted-foreground">开放平台地址</label>
                      <KInput className="font-mono text-[12px]" value={host} onChange={e => setHost(e.target.value)} placeholder="https://open-api.123pan.com" />
                    </div>
                    <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                      <div className="space-y-1">
                        <label className="text-[12.5px] font-medium text-muted-foreground">Client ID</label>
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
                    <div className="rounded-xl border border-border bg-subtle/60">
                      <button
                        type="button"
                        onClick={() => setP123ShareExpanded(v => !v)}
                        className="flex w-full items-center justify-between px-3.5 py-2.5 text-left text-[13px] font-medium text-foreground"
                      >
                        <span>分享转存通道（可选）</span>
                        {p123ShareExpanded ? <IconChevronDown className="h-4 w-4 text-muted-foreground" /> : <IconChevronRight className="h-4 w-4 text-muted-foreground" />}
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
                          {p123ShareMode === 'web_token' && (
                            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                              <div className="space-y-1">
                                <label className="text-[12px] font-medium text-muted-foreground">Web 分享授权令牌</label>
                                <KInput type="password" value={p123WebToken} onChange={e => setP123WebToken(e.target.value)} placeholder={storageModal.editing ? '留空保持原有令牌' : 'web_auth_token'} />
                              </div>
                              <div className="space-y-1">
                                <label className="text-[12px] font-medium text-muted-foreground">Web API 地址（可选）</label>
                                <KInput className="font-mono text-[12px]" value={p123WebApiBase} onChange={e => setP123WebApiBase(e.target.value)} placeholder="留空使用默认接口" />
                              </div>
                            </div>
                          )}
                          {p123ShareMode === 'external_adapter' && (
                            <div className="space-y-1">
                              <label className="text-[12px] font-medium text-muted-foreground">外部转存适配器地址</label>
                              <KInput className="font-mono text-[12px]" value={p123ExternalUrl} onChange={e => setP123ExternalUrl(e.target.value)} placeholder="http://127.0.0.1:9099" />
                            </div>
                          )}
                        </div>
                      )}
                    </div>
                  </div>
                )}

                <div className="rounded-xl border border-border bg-subtle/40 px-3.5">
                  <SwitchRow
                    title="未命中秒传时允许实际上传"
                    desc="关闭时仅做零流量秒传探测，命中直接入盘"
                    checked={p123AllowUpload}
                    onCheckedChange={setP123AllowUpload}
                  />
                </div>
              </div>
            )}

            {driver === 'guangya' && (
              <div className="space-y-3">
                <div className="space-y-1">
                  <label className="text-[12.5px] font-medium text-muted-foreground">光鸭云盘登录方式</label>
                  <KTabs
                    fullWidth
                    value={gyTab}
                    onValueChange={v => {
                      stopQRPoll()
                      setGyTab(v as 'qr' | 'sms' | 'manual')
                    }}
                    items={[
                      { value: 'qr', label: '扫码登录（推荐）' },
                      { value: 'sms', label: '验证码登录' },
                      { value: 'manual', label: '手动令牌' },
                    ]}
                  />
                </div>

                {gyTab === 'qr' && (
                  <div className="flex flex-col items-center gap-3 rounded-xl border border-border bg-subtle/50 p-4 text-center">
                    {qrImage ? (
                      <img src={qrImage} alt="光鸭云盘登录二维码" className="h-44 w-44 rounded-lg border border-border bg-white p-1.5" />
                    ) : (
                      <div className="grid h-44 w-44 place-items-center rounded-lg border border-dashed border-border bg-card text-[12px] text-muted-foreground">
                        点击下方按钮生成二维码
                      </div>
                    )}
                    <div className={cn('text-[12.5px]', qrStatus === 'authorized' ? 'font-medium success-text' : qrStatus === 'failed' || qrStatus === 'expired' ? 'destructive-text' : 'text-muted-foreground')}>
                      {qrMessage || '使用光鸭 App 扫码授权，自动解锁全能 api_full 模式与自动续期'}
                    </div>
                    <KButton variant="outline" size="sm" disabled={qrBusy} onClick={() => void startQR('guangya')}>
                      <IconRefresh className={cn('h-3.5 w-3.5', qrBusy && 'animate-spin')} />
                      {qrSessionId ? '重新生成二维码' : '生成光鸭扫码二维码'}
                    </KButton>
                  </div>
                )}

                {gyTab === 'sms' && (
                  <div className="space-y-3 rounded-xl border border-border bg-subtle/50 p-3.5">
                    <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-[minmax(0,1fr)_auto]">
                      <div className="space-y-1">
                        <label className="text-[12px] font-medium text-muted-foreground">手机号（自动补 +86）</label>
                        <KInput value={gyPhone} onChange={e => setGyPhone(e.target.value)} placeholder="13800138000" />
                      </div>
                      <div className="flex items-end">
                        <KButton variant="outline" size="sm" disabled={gySmsBusy} onClick={() => void handleGuangyaSendSMS()}>
                          {gySmsBusy ? '发送中...' : gySmsSent ? '重新发送' : '发送验证码'}
                        </KButton>
                      </div>
                    </div>
                    {gyCaptchaURL && (
                      <div className="space-y-2 rounded-lg border border-[hsl(var(--warning)/0.45)] bg-[hsl(var(--warning-soft))] p-2.5 text-[12px] warning-text">
                        <div>光鸭风控要求先完成人机校验，请访问下方链接后填入 captcha_token：</div>
                        <div className="break-all font-mono text-[11px]">{gyCaptchaURL}</div>
                        <KInput value={gyCaptchaToken} onChange={e => setGyCaptchaToken(e.target.value)} placeholder="填入 captcha_token 后重发验证码" />
                      </div>
                    )}
                    <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-[minmax(0,1fr)_auto]">
                      <div className="space-y-1">
                        <label className="text-[12px] font-medium text-muted-foreground">短信验证码</label>
                        <KInput value={gySmsCode} onChange={e => setGySmsCode(e.target.value)} placeholder="输入收到的短信验证码" />
                      </div>
                      <div className="flex items-end">
                        <KButton variant="primary" size="sm" disabled={gySmsBusy || !gyVerificationID} onClick={() => void handleGuangyaVerifySMS()}>
                          验证并登录
                        </KButton>
                      </div>
                    </div>
                    {gyLoggedIn && (
                      <div className="inline-flex items-center gap-1 text-[12.5px] font-medium success-text">
                        <IconCheck className="h-4 w-4" /> 光鸭验证码登录成功，点击「保存连接」生效
                      </div>
                    )}
                  </div>
                )}

                {gyTab === 'manual' && (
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
                      <div className="space-y-1">
                        <label className="text-[12.5px] font-medium text-muted-foreground">OpenAPI 地址</label>
                        <KInput className="font-mono text-[12px]" value={host} onChange={e => setHost(e.target.value)} placeholder="https://openapi.guangyapan.com" />
                      </div>
                    ) : (
                      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                        <div className="space-y-1">
                          <label className="text-[12px] font-medium text-muted-foreground">API 地址</label>
                          <KInput className="font-mono text-[12px]" value={gyApiBase} onChange={e => setGyApiBase(e.target.value)} placeholder="https://api.guangyapan.com" />
                        </div>
                        <div className="space-y-1">
                          <label className="text-[12px] font-medium text-muted-foreground">账号服务地址</label>
                          <KInput className="font-mono text-[12px]" value={gyAccountBase} onChange={e => setGyAccountBase(e.target.value)} placeholder="https://account.guangyapan.com" />
                        </div>
                        <div className="space-y-1">
                          <label className="text-[12px] font-medium text-muted-foreground">Client ID（可选）</label>
                          <KInput value={gyClientId} onChange={e => setGyClientId(e.target.value)} placeholder="留空使用默认" />
                        </div>
                        <div className="space-y-1">
                          <label className="text-[12px] font-medium text-muted-foreground">设备 ID（可选）</label>
                          <KInput value={gyDeviceId} onChange={e => setGyDeviceId(e.target.value)} placeholder="留空自动生成" />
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

                {gyAuthMode === 'api_full' && (
                  <div className="rounded-xl border border-border bg-subtle/40 px-3.5">
                    <SwitchRow
                      title="未命中秒传时允许实传（消耗月度额度）"
                      desc="默认关闭以保护光鸭 1TB/月高速上传额度；开启后支持 OSS 分片上传"
                      checked={gyAllowUpload}
                      onCheckedChange={setGyAllowUpload}
                    />
                  </div>
                )}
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
