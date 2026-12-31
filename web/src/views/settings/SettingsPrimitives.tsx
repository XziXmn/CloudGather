import React from 'react'
import { cn } from '@/lib/utils'

export function SettingsPageHeader({
  title,
  desc,
  action,
  className,
}: {
  title: string
  desc?: string
  action?: React.ReactNode
  className?: string
}) {
  return (
    <div className={cn('flex flex-wrap items-start justify-between gap-3', className)}>
      <div className="min-w-0">
        <h2 className="text-[16px] font-semibold tracking-[-0.01em] text-foreground">{title}</h2>
        {desc && <p className="mt-0.5 text-[12.5px] leading-relaxed text-muted-foreground">{desc}</p>}
      </div>
      {action && <div className="flex shrink-0 flex-wrap items-center gap-2">{action}</div>}
    </div>
  )
}

export function SettingsCard({
  title,
  desc,
  action,
  className,
  children,
}: {
  title?: string
  desc?: string
  action?: React.ReactNode
  className?: string
  children: React.ReactNode
}) {
  return (
    <div className={cn('soft-card space-y-4 p-5', className)}>
      {(title || desc || action) && (
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div className="min-w-0">
            {title && <h3 className="text-[14.5px] font-semibold text-foreground">{title}</h3>}
            {desc && <p className="mt-0.5 text-[12.5px] leading-relaxed text-muted-foreground">{desc}</p>}
          </div>
          {action && <div className="flex shrink-0 flex-wrap items-center gap-2">{action}</div>}
        </div>
      )}
      {children}
    </div>
  )
}

export function SettingsField({
  label,
  hint,
  action,
  htmlFor,
  className,
  children,
}: {
  label: string
  hint?: string
  action?: React.ReactNode
  htmlFor?: string
  className?: string
  children: React.ReactNode
}) {
  return (
    <div className={cn('min-w-0 space-y-1.5', className)}>
      <div className="flex items-center justify-between gap-2">
        <label htmlFor={htmlFor} className="text-[12.5px] font-medium text-foreground/80">
          {label}
        </label>
        {action}
      </div>
      {children}
      {hint && <p className="text-[11.5px] leading-relaxed text-muted-foreground">{hint}</p>}
    </div>
  )
}
