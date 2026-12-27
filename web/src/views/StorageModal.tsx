import React, { useEffect, useMemo, useState } from 'react'
import { ArrowLeft, ArrowsClockwise } from '@phosphor-icons/react'
import { toast } from 'sonner'
import { STORAGE_DRIVERS, useApp } from '@/data/store'
import { api } from '@/lib/api'
import { KButton, KDialog, KInput, KTabs, SwitchRow } from '@/components/kit/KitPrimitives'
import { cn } from '@/lib/utils'

function QrSvg({ seed }: { seed: number }) {
  const cells = useMemo(() => {
    const N = 21
    const out: Array<[number, number]> = []
    const inFinder = (r: number, c: number) =>
      (r < 7 && c < 7) || (r < 7 && c >= N - 7) || (r >= N - 7 && c < 7)
    let s = (seed * 2654435761) >>> 0
    for (let r = 0; r < N; r++) {
      for (let c = 0; c < N; c++) {
        if (inFinder(r, c)) continue
        if ((r === 6 && c % 2 === 0) || (c === 6 && r % 2 === 0)) {
          out.push([c, r])
          continue
        }
        s = (s * 1664525 + 1013904223) >>> 0
        if ((s & 7) < 4) out.push([c, r])
      }
    }
    return out
  }, [seed])

  const finder = (x: number, y: number) => (
    <g>
      <rect x={x} y={y} width={7} height={7} rx={1.3} fill="none" stroke="#111827" strokeWidth={1} />
      <rect x={x + 2} y={y + 2} width={3} height={3} rx={0.6} fill="#111827" />
    </g>
  )

  return (
    <svg width={148} height={148} viewBox="-0.5 -0.5 22 22">
      {finder(0.5, 0.5)}
      {finder(13.5, 0.5)}
      {finder(0.5, 13.5)}
      {cells.map(([x, y], i) => (
        <rect key={i} x={x} y={y} width={1} height={1} rx={0.22} fill="#111827" />
      ))}
    </svg>
  )
}

export function StorageModal() {
  const { storageModal, closeStorageModal, setStorages, backendOnline } = useApp()
  const [step, setStep] = useState<'pick' | 'config'>('pick')
  const [driver, setDriver] = useState('openlist')
  const [authMode, setAuthMode] = useState<'form' | 'oauth' | 'qr'>('form')
  const [name, setName] = useState('')
  const [rootPath, setRootPath] = useState('/')
  const [host, setHost] = useState('')
  const [publicUrl, setPublicUrl] = useState('')
  const [user, setUser] = useState('')
  const [password, setPassword] = useState('')
  const [mountFile, setMountFile] = useState('.mount_ok')
  const [mountGuard, setMountGuard] = useState(false)
  const [saving, setSaving] = useState(false)
  const [qrSec, setQrSec] = useState(120)
  const [qrSeed, setQrSeed] = useState(42)
  const [qrSid, setQrSid] = useState('')
  const [qrMsg, setQrMsg] = useState('请使用对应 App 扫码授权')
  const [extraMode, setExtraMode] = useState('proxy')
  const [casFamily, setCasFamily] = useState('')
  const [mobileUrl, setMobileUrl] = useState('')
  const [qps, setQps] = useState('2')
  const [rmkey, setRmkey] = useState('')
  const [cmccSid, setCmccSid] = useState('')

  useEffect(() => {
    if (storageModal.open) {
      const ed = storageModal.editing
      const cfg = ed?.config || {}
      const extra = cfg.extra || {}
      setStep(ed ? 'config' : 'pick')
      const dt = ed?.type || 'openlist'
      setDriver(dt)
      const defDrv = STORAGE_DRIVERS.find(d => d.id === dt)
      setAuthMode(ed ? 'form' : (defDrv?.auth || 'form'))
      setName(ed?.name || '')
      setRootPath(cfg.root_path || ed?.rootPath || '/')
      setHost(cfg.host || (ed?.host && ed.host.startsWith('http') ? ed.host : ''))
      setPublicUrl(cfg.public_url || '')
      setUser(cfg.username || '')
      setPassword('')
      setMountFile(cfg.mount_file || '.mount_ok')
      setMountGuard(Boolean(ed?.mountGuard))
      setQrSec(120)
      setQrSid('')
      setExtraMode(extra.strm_mode || (dt === 'xunlei' ? 'original' : 'proxy'))
      setCasFamily(extra.cas_family || '')
      setMobileUrl('')
      setQps(String(extra.qps || '2'))
      setRmkey('')
      setCmccSid('')
    }
  }, [storageModal.open, storageModal.editing])

  useEffect(() => {
    if (!storageModal.open || step !== 'config' || authMode !== 'qr') return
    if (backendOnline && !qrSid) {
      api.startAuthQR(driver, name.trim() || drv.name)
        .then(s => { setQrSid(s.id); setQrMsg(s.message) })
        .catch(() => {})
    }
    const id = setInterval(() => {
      setQrSec(s => (s > 0 ? s - 1 : 0))
      if (backendOnline && qrSid) {
        api.pollAuthQR(qrSid).then(s => {
          if (s.message) setQrMsg(s.message)
          if (s.status === 'authorized') toast.success('扫码授权成功')
        }).catch(() => {})
      }
    }, 2000)
    return () => clearInterval(id)
  }, [storageModal.open, step, authMode, backendOnline, qrSid, driver])

  const drv = STORAGE_DRIVERS.find(d => d.id === driver) || STORAGE_DRIVERS[0]
  const usesPasswordField = driver === 'webdav' || driver === 'cloud189'
  const showHostField = driver !== 'local' && driver !== 'cmcc'
  const showUserField = driver === 'webdav' || driver === 'cloud189'

  const save = async () => {
    const finalName = name.trim() || drv.name
    if (backendOnline) {
      setSaving(true)
      try {
        const prevExtra = storageModal.editing?.config?.extra || {}
        const nextExtra: Record<string, any> = { ...prevExtra }
        if (driver === 'webdav' || driver === 'xunlei') nextExtra.strm_mode = extraMode
        if (driver === 'cloud189') nextExtra.cas_family = casFamily.trim()
        if (driver === 'quark' && mobileUrl.trim()) nextExtra.mobile_url = mobileUrl.trim()
        if (driver === 'pan115' && qps.trim()) nextExtra.qps = qps.trim()
        if (driver === 'cmcc') {
          if (rmkey.trim()) nextExtra.rmkey = rmkey.trim()
          if (cmccSid.trim()) nextExtra.sid = cmccSid.trim()
        }
        const payload = {
          id: storageModal.editing?.id || '',
          name: finalName,
          type: driver,
          enabled: true,
          status: storageModal.editing?.status || 'online',
          mountGuard,
          rootPath: rootPath || '/',
          host: showHostField ? host.trim() : '本地目录',
          config: {
            root_path: rootPath || '/',
            host: showHostField ? host.trim() : '本地目录',
            public_url: publicUrl.trim(),
            username: user.trim(),
            password: usesPasswordField ? password : '',
            token: !usesPasswordField ? password : '',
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
        prev.map(s =>
          s.id === eid ? { ...s, name: finalName, rootPath, host: host || s.host, mountGuard } : s,
        ),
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
          host: host || (authMode === 'qr' ? '扫码已授权' : '已配置'),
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
            {step === 'pick' ? '支持 13 类本地与主流网盘存储（兼容 SmartStrm 生态）' : '保存后支持一键测速与防掉盘保护'}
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
              选择要接入的本地或网盘存储类型，保存后支持测速与防掉盘保护。
            </p>
            <div className="grid grid-cols-2 gap-2.5 sm:grid-cols-3">
              {STORAGE_DRIVERS.map(d => (
                <button
                  key={d.id}
                  type="button"
                  onClick={() => { setDriver(d.id); setAuthMode(d.auth) }}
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

            {/* Always visible connection name & root path */}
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

            {drv.auth !== 'form' && (
              <KTabs
                fullWidth
                value={authMode}
                onValueChange={v => setAuthMode(v as 'form' | 'oauth' | 'qr')}
                items={[
                  { value: 'form', label: '账号 / 令牌凭据' },
                  { value: 'qr', label: 'App 扫码会话' },
                ]}
              />
            )}

            {authMode === 'qr' ? (
              <div className="flex flex-col items-center gap-3 py-3">
                <div className="rounded-2xl border border-border bg-white p-3.5 shadow-sm">
                  <QrSvg seed={qrSeed} />
                </div>
                <div className="text-center">
                  <div className="text-[13px] font-medium text-foreground">{qrMsg}</div>
                  <div className="mt-0.5 text-[12px] text-muted-foreground num">
                    {qrSec > 0 ? `有效倒计时 ${qrSec} 秒 · 自动轮询确认` : '会话已过期，请刷新二维码或切换至「账号 / 令牌凭据」接入'}
                  </div>
                </div>
                <KButton
                  variant="outline"
                  size="sm"
                  onClick={() => {
                    setQrSec(120)
                    setQrSeed(s => s + 1)
                    setQrSid('')
                    toast.success('已重新生成扫码会话')
                  }}
                >
                  <ArrowsClockwise className="h-3.5 w-3.5" /> 刷新二维码
                </KButton>
              </div>
            ) : (
              <div className="space-y-3">
                {showHostField && (
                  <div className="space-y-1">
                    <label className="text-[12.5px] font-medium text-muted-foreground">服务地址</label>
                    <KInput className="font-mono text-[12px]" value={host} onChange={e => setHost(e.target.value)} placeholder={driver === 'openlist' ? 'http://192.168.1.20:5244' : 'https://...'} />
                  </div>
                )}
                {driver === 'openlist' && (
                  <div className="space-y-1">
                    <label className="text-[12.5px] font-medium text-muted-foreground">外网直链地址（可选，留空同服务地址）</label>
                    <KInput className="font-mono text-[12px]" value={publicUrl} onChange={e => setPublicUrl(e.target.value)} placeholder="https://openlist.yourdomain.com" />
                  </div>
                )}
                {driver === 'webdav' && (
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
                )}
                {driver === 'xunlei' && (
                  <div className="space-y-1">
                    <label className="text-[12.5px] font-medium text-muted-foreground">迅雷 STRM 模式</label>
                    <KTabs
                      fullWidth
                      value={extraMode}
                      onValueChange={setExtraMode}
                      items={[
                        { value: 'original', label: '原画优先' },
                        { value: 'speed', label: '速度优先' },
                      ]}
                    />
                  </div>
                )}
                {driver === 'cmcc' && (
                  <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                    <div className="space-y-1">
                      <label className="text-[12.5px] font-medium text-muted-foreground">RMKEY</label>
                      <KInput type="password" value={rmkey} onChange={e => setRmkey(e.target.value)} placeholder={storageModal.editing ? '留空保持原有密钥' : '139 邮箱 Cookie'} />
                    </div>
                    <div className="space-y-1">
                      <label className="text-[12.5px] font-medium text-muted-foreground">Os_SSo_Sid</label>
                      <KInput type="password" value={cmccSid} onChange={e => setCmccSid(e.target.value)} placeholder={storageModal.editing ? '留空保持原有密钥' : '139 邮箱 sid'} />
                    </div>
                  </div>
                )}
                {driver === 'quark' && (
                  <div className="space-y-1">
                    <label className="text-[12.5px] font-medium text-muted-foreground">移动端抓包 URL（可选，用于转码 302 直链）</label>
                    <KInput type="password" className="font-mono text-[12px]" value={mobileUrl} onChange={e => setMobileUrl(e.target.value)} placeholder={storageModal.editing ? '留空保持原有参数' : 'drive-m.../file...'} />
                  </div>
                )}
                {driver === 'pan115' && (
                  <div className="space-y-1">
                    <label className="text-[12.5px] font-medium text-muted-foreground">API 访问限频（次/秒，建议 2）</label>
                    <KInput type="number" min={1} max={10} className="w-32 num" value={qps} onChange={e => setQps(e.target.value)} />
                  </div>
                )}
                {driver === 'cloud189' && (
                  <div className="space-y-1">
                    <label className="text-[12.5px] font-medium text-muted-foreground">.cas 秒传中转家庭共享（可选）</label>
                    <KInput value={casFamily} onChange={e => setCasFamily(e.target.value)} placeholder="留空使用默认家庭共享" />
                  </div>
                )}
                {driver !== 'local' && driver !== 'ani' && driver !== 'cmcc' && (
                  <div className={cn('grid grid-cols-1 gap-3', showUserField && 'sm:grid-cols-2')}>
                    {showUserField && (
                      <div className="space-y-1">
                        <label className="text-[12.5px] font-medium text-muted-foreground">账号 / 用户名</label>
                        <KInput value={user} onChange={e => setUser(e.target.value)} placeholder="可选" />
                      </div>
                    )}
                    <div className="space-y-1">
                      <label className="text-[12.5px] font-medium text-muted-foreground">
                        {usesPasswordField ? '密码' : driver === 'quark' ? 'Cookie' : '访问令牌'}
                      </label>
                      <KInput type="password" value={password} onChange={e => setPassword(e.target.value)} placeholder={storageModal.editing ? '留空保持原有凭据' : '请填写'} />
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
        )}
      </div>
    </KDialog>
  )
}
