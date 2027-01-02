import React from 'react'
import {
  BrandMark,
  IconCalendar,
  IconFiles,
  IconLogs,
  IconPlugins,
  IconSettings,
  IconTasks,
  type AppIconComponent,
} from '@/components/icons/AppIcons'
import { motion } from 'framer-motion'
import { Toaster, toast } from 'sonner'
import { PALETTES, useApp, type RouteId } from '@/data/store'
import { api } from '@/lib/api'
import { KButton, KInput } from '@/components/kit/KitPrimitives'
import { cn } from '@/lib/utils'

const TasksView = React.lazy(() => import('@/views/TasksView').then(m => ({ default: m.TasksView })))
const SubscriptionsView = React.lazy(() => import('@/views/SubscriptionsView').then(m => ({ default: m.SubscriptionsView })))
const FilesView = React.lazy(() => import('@/views/FilesView').then(m => ({ default: m.FilesView })))
const PluginsView = React.lazy(() => import('@/views/PluginsView').then(m => ({ default: m.PluginsView })))
const LogsView = React.lazy(() => import('@/views/LogsView').then(m => ({ default: m.LogsView })))
const SettingsView = React.lazy(() => import('@/views/SettingsView').then(m => ({ default: m.SettingsView })))
const TaskModal = React.lazy(() => import('@/views/TaskModal').then(m => ({ default: m.TaskModal })))
const StorageModal = React.lazy(() => import('@/views/StorageModal').then(m => ({ default: m.StorageModal })))

const NAV_ITEMS: Array<{
  id: RouteId
  label: string
  Icon: AppIconComponent
}> = [
  { id: 'tasks', label: '任务', Icon: IconTasks },
  { id: 'subscriptions', label: '订阅', Icon: IconCalendar },
  { id: 'files', label: '文件', Icon: IconFiles },
  { id: 'plugins', label: '插件', Icon: IconPlugins },
  { id: 'logs', label: '日志', Icon: IconLogs },
  { id: 'settings', label: '设置', Icon: IconSettings },
]

export function App() {
  const {
    palette,
    setPalette,
    route,
    setRoute,
    schedulerRunning,
    cleanupQueue,
    systemSettings,
    backendOnline,
    refreshBootstrap,
  } = useApp()

  const hasCleanupDot = cleanupQueue.some(c => {
    if (c.status !== 'ready') return false
    if (!c.dueAtIso) return true
    const t = Date.parse(c.dueAtIso)
    return Number.isNaN(t) || t <= Date.now()
  })
  const [authChecked, setAuthChecked] = React.useState(false)
  const [authEnabled, setAuthEnabled] = React.useState(false)
  const [authNeeded, setAuthNeeded] = React.useState(false)
  const [authError, setAuthError] = React.useState('')
  const [loginPw, setLoginPw] = React.useState('')
  const [loginBusy, setLoginBusy] = React.useState(false)
  const [reconnecting, setReconnecting] = React.useState(false)
  const [loggingOut, setLoggingOut] = React.useState(false)
  const loginBusyRef = React.useRef(false)
  const reconnectingRef = React.useRef(false)
  const loggingOutRef = React.useRef(false)
  const authReqSeqRef = React.useRef(0)

  const checkAuth = React.useCallback(() => {
    const seq = ++authReqSeqRef.current
    setAuthError('')
    setAuthChecked(false)
    api.authMe()
      .then(res => {
        if (authReqSeqRef.current !== seq) return
        setAuthError('')
        setAuthEnabled(!!res.authEnabled)
        const need = Boolean(res.authEnabled && !res.authenticated)
        setAuthNeeded(need)
        if (!need && !backendOnline) {
          void refreshBootstrap()
        }
      })
      .catch((err: any) => {
        if (authReqSeqRef.current !== seq) return
        setAuthError(err?.message || '无法连接到 Cirro 服务')
      })
      .finally(() => {
        if (authReqSeqRef.current === seq) setAuthChecked(true)
      })
  }, [backendOnline, refreshBootstrap])

  React.useEffect(() => {
    checkAuth()
    const onUnauthorized = () => {
      authReqSeqRef.current += 1
      setAuthError('')
      setAuthEnabled(true)
      setAuthNeeded(true)
      setAuthChecked(true)
    }
    window.addEventListener('cirro:unauthorized', onUnauthorized)
    return () => window.removeEventListener('cirro:unauthorized', onUnauthorized)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  if (!authChecked) {
    return (
      <div className="grid min-h-dvh place-items-center bg-background text-muted-foreground">
        <div className="flex items-center gap-2 text-[13.5px]">
          <BrandMark className="h-5 w-5 animate-pulse primary-text" />
          <span>正在连接 Cirro 服务...</span>
        </div>
      </div>
    )
  }

  if (authError) {
    return (
      <div className="grid min-h-dvh place-items-center bg-background px-4 text-foreground">
        <div className="soft-card w-full max-w-sm space-y-4 p-6 text-center">
          <div className="flex items-center justify-center gap-2">
            <BrandMark className="h-6 w-6 primary-text" />
            <span className="text-[16px] font-semibold">无法连接 Cirro 服务</span>
          </div>
          <p className="break-words text-[12.5px] text-muted-foreground">{authError}</p>
          <KButton type="button" variant="primary" className="w-full" onClick={checkAuth}>
            重新连接
          </KButton>
        </div>
      </div>
    )
  }

  if (authNeeded) {
    return (
      <div className="grid min-h-dvh place-items-center bg-background px-4 text-foreground">
        <form
          onSubmit={async e => {
            e.preventDefault()
            if (loginBusyRef.current) return
            if (loginPw.length === 0) {
              toast.error('请输入管理密码')
              return
            }
            loginBusyRef.current = true
            setLoginBusy(true)
            try {
              await api.login(loginPw)
              window.location.reload()
            } catch (err: any) {
              toast.error(err.message || '登录失败')
            } finally {
              loginBusyRef.current = false
              setLoginBusy(false)
            }
          }}
          className="soft-card w-full max-w-sm space-y-4 p-6"
        >
          <div className="flex items-center gap-2">
            <BrandMark className="h-6 w-6 primary-text" />
            <span className="text-[17px] font-semibold">Cirro 登录验证</span>
          </div>
          <p className="text-[12.5px] text-muted-foreground">当前已启用管理端密码保护，请输入密码继续。</p>
          <KInput type="password" aria-label="管理密码" autoComplete="current-password" placeholder="输入管理密码" value={loginPw} onChange={e => setLoginPw(e.target.value)} autoFocus />
          <KButton type="submit" variant="primary" className="w-full" disabled={loginBusy}>
            {loginBusy ? '验证中...' : '登录'}
          </KButton>
        </form>
        <Toaster
          position="bottom-center"
          theme={palette === 'dark' ? 'dark' : 'light'}
          richColors
          closeButton
          toastOptions={{
            style: {
              background: 'hsl(var(--card))',
              color: 'hsl(var(--foreground))',
              border: '1px solid hsl(var(--border))',
            },
          }}
        />
      </div>
    )
  }

  return (
    <div className="min-h-dvh bg-background text-foreground">
      {/* Clean Flat Topbar */}
      <header className="sticky top-0 z-40 border-b border-border/75 bg-card/90 backdrop-blur-md">
        <div className="mx-auto flex h-14 max-w-[1100px] items-center justify-between gap-4 px-4 sm:px-6">
          {/* Left: Clean Single-Stroke Brand Mark */}
          <div className="flex items-center gap-0.5">
            <button
              type="button"
              onClick={() => setRoute('tasks')}
              className="pressable flex items-center gap-2 rounded-lg py-1 pr-1.5 text-[15.5px] font-semibold tracking-tight text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/45"
            >
              <BrandMark className="h-[22px] w-[22px] primary-text" />
              <span>Cirro</span>
            </button>
            <button
              type="button"
              aria-label={schedulerRunning ? '后台调度运行中' : '后台调度已暂停'}
              title={schedulerRunning ? '后台调度运行中' : '后台调度已暂停（可在设置 → 常规切换）'}
              onClick={() => toast.info(schedulerRunning ? '后台调度运行中' : '后台调度已暂停，可在「设置 → 常规」切换')}
              className="grid h-5 w-5 place-items-center rounded-full focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/45"
            >
              <span
                className={cn(
                  'h-2 w-2 rounded-full transition-colors duration-200',
                  schedulerRunning ? 'bg-[hsl(var(--success))]' : 'bg-[hsl(var(--warning))]',
                )}
              />
            </button>
            {!backendOnline && (
              <button
                type="button"
                disabled={reconnecting}
                title="未连接到后端服务，点击尝试重连"
                onClick={() => {
                  if (reconnectingRef.current) return
                  reconnectingRef.current = true
                  setReconnecting(true)
                  let sawUnauth = false
                  const onUnauth = () => { sawUnauth = true }
                  window.addEventListener('cirro:unauthorized', onUnauth, { once: true })
                  void refreshBootstrap()
                    .then(ok => {
                      if (ok) toast.success('已重新连接后端服务')
                      else if (!sawUnauth) toast.error('暂无法连接后端服务')
                    })
                    .finally(() => {
                      window.removeEventListener('cirro:unauthorized', onUnauth)
                      reconnectingRef.current = false
                      setReconnecting(false)
                    })
                }}
                className="inline-flex shrink-0 whitespace-nowrap rounded-md border border-[hsl(var(--warning)/0.35)] bg-[hsl(var(--warning-soft))] px-1.5 py-0.5 text-[10.5px] font-medium warning-text hover:opacity-85 disabled:opacity-55 sm:text-[11px]"
              >
                {reconnecting ? '连接中...' : '未连接'}
              </button>
            )}
          </div>

          {/* Center: 6 Minimalist Nav Tabs with Soft Spring Pill */}
          <nav aria-label="主导航" className="hidden items-center gap-1 md:flex">
            {NAV_ITEMS.map(({ id, label }) => {
              const active = route === id
              return (
                <button
                  key={id}
                  type="button"
                  data-nav={id}
                  aria-current={active ? 'page' : undefined}
                  onClick={() => setRoute(id)}
                  className={cn(
                    'relative flex h-8 w-16 items-center justify-center rounded-[9px] text-[13.5px] font-medium transition-colors duration-150 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/45',
                    active ? 'primary-text' : 'text-muted-foreground hover:bg-subtle hover:text-foreground',
                  )}
                >
                  {active && (
                    <motion.span
                      layoutId="main-nav-pill"
                      transition={{ type: 'spring', duration: 0.32, bounce: 0.14 }}
                      className="absolute inset-0 rounded-[9px] bg-primary-soft/85"
                    />
                  )}
                  <span className="relative z-10">{label}</span>
                  {id === 'logs' && hasCleanupDot && (
                    <span className="absolute right-2 top-1.5 z-10 h-1.5 w-1.5 rounded-full bg-[hsl(var(--warning))]" />
                  )}
                </button>
              )
            })}
          </nav>

          {/* Right: 4 Palette Swatches + optional Logout */}
          <div className="flex items-center gap-2">
            {(backendOnline ? Boolean(systemSettings.authEnabled) : authEnabled) && (
              <button
                type="button"
                disabled={loggingOut}
                title="退出登录"
                onClick={async () => {
                  if (loggingOutRef.current) return
                  loggingOutRef.current = true
                  setLoggingOut(true)
                  try {
                    await api.logout()
                    window.location.reload()
                  } catch (e: any) {
                    toast.error(`退出失败：${e?.message || '请稍后重试'}`)
                  } finally {
                    loggingOutRef.current = false
                    setLoggingOut(false)
                  }
                }}
                className="pressable rounded-lg border border-border bg-card px-2.5 py-1 text-[12px] font-medium text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-55"
              >
                {loggingOut ? '退出中...' : '退出'}
              </button>
            )}
            <div
              className="flex items-center gap-1.5 rounded-full border border-border bg-card px-2 py-1"
              role="group"
              aria-label="切换配色方案"
            >
            {PALETTES.map(p => {
              const active = palette === p.id
              return (
                <button
                  key={p.id}
                  type="button"
                  data-palette-btn={p.id}
                  aria-label={`切换配色：${p.label}`}
                  aria-pressed={active}
                  title={`${p.label} · ${p.desc}`}
                  onClick={() => setPalette(p.id)}
                  className={cn(
                    'pressable grid h-5 w-5 place-items-center rounded-full',
                    active && 'ring-2 ring-primary/55 ring-offset-1 ring-offset-card',
                  )}
                >
                  <span
                    className="h-3.5 w-3.5 rounded-full border border-foreground/20 dark:border-white/35"
                    style={{ background: p.swatch }}
                  />
                </button>
              )
            })}
            </div>
          </div>
        </div>
      </header>

      {/* Main Content — instant mount with crisp 160ms fade+lift (never blocks on exit) */}
      <main className="mx-auto max-w-[1100px] px-4 pb-24 pt-6 sm:px-6 md:pb-16">
        <motion.div
          key={route}
          initial={{ opacity: 0, y: 5 }}
          animate={{ opacity: 1, y: 0 }}
          transition={{ duration: 0.16, ease: [0.23, 1, 0.32, 1] }}
        >
          <React.Suspense
            fallback={
              <div className="py-12 text-center text-[13px] text-muted-foreground">正在加载页面...</div>
            }
          >
            {route === 'tasks' && <TasksView />}
            {route === 'subscriptions' && <SubscriptionsView />}
            {route === 'files' && <FilesView />}
            {route === 'plugins' && <PluginsView />}
            {route === 'logs' && <LogsView />}
            {route === 'settings' && <SettingsView />}
          </React.Suspense>
        </motion.div>
      </main>

      {/* Mobile Bottom Navigation with safe-area padding */}
      <nav
        aria-label="移动端导航"
        className="fixed bottom-0 left-0 right-0 z-40 grid grid-cols-6 border-t border-border bg-card pb-[env(safe-area-inset-bottom)] md:hidden"
      >
        {NAV_ITEMS.map(({ id, label, Icon }) => {
          const active = route === id
          return (
            <button
              key={id}
              type="button"
              data-mnav={id}
              aria-current={active ? 'page' : undefined}
              onClick={() => setRoute(id)}
              className={cn(
                'pressable flex h-14 flex-col items-center justify-center gap-0.5 text-[11px] font-medium',
                active ? 'primary-text' : 'text-muted-foreground',
              )}
            >
              <span className="relative inline-flex">
                <Icon className="h-[19px] w-[19px]" />
                {id === 'logs' && hasCleanupDot && (
                  <span className="absolute -right-1 -top-0.5 h-1.5 w-1.5 rounded-full bg-[hsl(var(--warning))]" />
                )}
              </span>
              <span>{label}</span>
            </button>
          )
        })}
      </nav>

      {/* Fixed-Size Global Modals */}
      <React.Suspense fallback={null}>
        <TaskModal />
        <StorageModal />
      </React.Suspense>

      <Toaster
        position="bottom-center"
        theme={palette === 'dark' ? 'dark' : 'light'}
        mobileOffset={{ bottom: 72 }}
        richColors
        closeButton
        toastOptions={{
          style: {
            background: 'hsl(var(--card))',
            color: 'hsl(var(--foreground))',
            border: '1px solid hsl(var(--border))',
            boxShadow: '0 8px 24px -8px rgba(15, 23, 42, 0.14)',
          },
        }}
      />
    </div>
  )
}
