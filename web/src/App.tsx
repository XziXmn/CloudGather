import React from 'react'
import {
  CloudFog,
  FolderSimple,
  GearSix,
  ListChecks,
  Pulse,
  PuzzlePiece,
  type Icon as PhosphorIcon,
} from '@phosphor-icons/react'
import { motion } from 'framer-motion'
import { Toaster, toast } from 'sonner'
import { PALETTES, useApp, type RouteId } from '@/data/store'
import { TasksView } from '@/views/TasksView'
import { FilesView } from '@/views/FilesView'
import { PluginsView } from '@/views/PluginsView'
import { LogsView } from '@/views/LogsView'
import { SettingsView } from '@/views/SettingsView'
import { TaskModal } from '@/views/TaskModal'
import { StorageModal } from '@/views/StorageModal'
import { cn } from '@/lib/utils'

const NAV_ITEMS: Array<{
  id: RouteId
  label: string
  Icon: PhosphorIcon
}> = [
  { id: 'tasks', label: '任务', Icon: ListChecks },
  { id: 'files', label: '文件', Icon: FolderSimple },
  { id: 'plugins', label: '插件', Icon: PuzzlePiece },
  { id: 'logs', label: '日志', Icon: Pulse },
  { id: 'settings', label: '设置', Icon: GearSix },
]

export function App() {
  const {
    palette,
    setPalette,
    route,
    setRoute,
    schedulerRunning,
    setSchedulerRunning,
    cleanupQueue,
  } = useApp()

  const hasCleanupDot = cleanupQueue.some(c => c.status === 'ready')

  return (
    <div className="min-h-dvh bg-background text-foreground">
      {/* Clean Flat Topbar */}
      <header className="sticky top-0 z-40 border-b border-border bg-card">
        <div className="mx-auto flex h-14 max-w-[1100px] items-center justify-between gap-4 px-4 sm:px-6">
          {/* Left: Clean Brand Wordmark (Phosphor duotone icon, no heavy badge box) */}
          <div className="flex items-center gap-2">
            <button
              type="button"
              onClick={() => setRoute('tasks')}
              className="pressable flex items-center gap-2 rounded-lg py-1 pr-2 text-[15.5px] font-semibold tracking-tight text-foreground"
            >
              <CloudFog className="h-6 w-6 primary-text" weight="duotone" />
              <span>Cirro</span>
            </button>
            <button
              type="button"
              title={schedulerRunning ? '后台调度运行中（点击暂停）' : '后台调度已暂停（点击恢复）'}
              onClick={() => {
                setSchedulerRunning(!schedulerRunning)
                toast(schedulerRunning ? '已暂停全部计划调度' : '已恢复后台计划调度')
              }}
              className="pressable grid h-6 w-6 place-items-center rounded-full hover:bg-muted"
            >
              <span
                className={cn(
                  'h-2 w-2 rounded-full transition-colors duration-200',
                  schedulerRunning ? 'bg-[hsl(var(--success))]' : 'bg-[hsl(var(--warning))]',
                )}
              />
            </button>
          </div>

          {/* Center: 5 Minimalist Nav Tabs with Spring Sliding Indicator */}
          <nav aria-label="主导航" className="hidden h-full items-center gap-1 md:flex">
            {NAV_ITEMS.map(({ id, label }) => {
              const active = route === id
              return (
                <button
                  key={id}
                  type="button"
                  data-nav={id}
                  onClick={() => setRoute(id)}
                  className={cn(
                    'relative flex h-full w-16 items-center justify-center text-[14px] font-medium transition-colors duration-150',
                    active ? 'primary-text' : 'text-muted-foreground hover:text-foreground',
                  )}
                >
                  <span>{label}</span>
                  {id === 'logs' && hasCleanupDot && (
                    <span className="absolute right-2.5 top-[18px] h-1.5 w-1.5 rounded-full bg-[hsl(var(--warning))]" />
                  )}
                  {active && (
                    <motion.span
                      layoutId="main-nav-line"
                      transition={{ type: 'spring', duration: 0.34, bounce: 0.14 }}
                      className="absolute bottom-0 left-1/2 h-[2px] w-7 -translate-x-1/2 rounded-full bg-primary"
                    />
                  )}
                </button>
              )
            })}
          </nav>

          {/* Right: 4 Palette Swatches */}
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
                  title={`${p.label} · ${p.desc}`}
                  onClick={() => setPalette(p.id)}
                  className={cn(
                    'pressable grid h-5 w-5 place-items-center rounded-full',
                    active && 'ring-2 ring-primary/55 ring-offset-1 ring-offset-card',
                  )}
                >
                  <span
                    className="h-3.5 w-3.5 rounded-full border border-black/10"
                    style={{ background: p.swatch }}
                  />
                </button>
              )
            })}
          </div>
        </div>
      </header>

      {/* Main Content — instant mount with crisp 160ms fade+lift (never blocks on exit) */}
      <main className="mx-auto max-w-[1100px] px-4 pb-24 pt-5 sm:px-6 md:pb-16">
        <motion.div
          key={route}
          initial={{ opacity: 0, y: 5 }}
          animate={{ opacity: 1, y: 0 }}
          transition={{ duration: 0.16, ease: [0.23, 1, 0.32, 1] }}
        >
          {route === 'tasks' && <TasksView />}
          {route === 'files' && <FilesView />}
          {route === 'plugins' && <PluginsView />}
          {route === 'logs' && <LogsView />}
          {route === 'settings' && <SettingsView />}
        </motion.div>
      </main>

      {/* Mobile Bottom Navigation */}
      <nav
        aria-label="移动端导航"
        className="fixed bottom-0 left-0 right-0 z-40 grid h-14 grid-cols-5 border-t border-border bg-card md:hidden"
      >
        {NAV_ITEMS.map(({ id, label, Icon }) => {
          const active = route === id
          return (
            <button
              key={id}
              type="button"
              data-mnav={id}
              onClick={() => setRoute(id)}
              className={cn(
                'pressable relative flex flex-col items-center justify-center gap-0.5 text-[11px] font-medium',
                active ? 'primary-text' : 'text-muted-foreground',
              )}
            >
              <Icon className="h-[19px] w-[19px]" weight={active ? 'duotone' : 'regular'} />
              <span>{label}</span>
              {id === 'logs' && hasCleanupDot && (
                <span className="absolute right-5 top-2 h-1.5 w-1.5 rounded-full bg-[hsl(var(--warning))]" />
              )}
            </button>
          )
        })}
      </nav>

      {/* Fixed-Size Global Modals */}
      <TaskModal />
      <StorageModal />

      <Toaster
        position="bottom-center"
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
