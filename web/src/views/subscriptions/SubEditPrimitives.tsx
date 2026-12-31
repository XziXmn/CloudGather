import React from 'react'
import { KSwitch } from '@/components/kit/KitPrimitives'
import { cn } from '@/lib/utils'

export function FormField({
  label,
  hint,
  action,
  className,
  children,
}: {
  label: string
  hint?: string
  action?: React.ReactNode
  className?: string
  children: React.ReactNode
}) {
  return (
    <div className={cn('min-w-0 space-y-1.5', className)}>
      <div className="flex items-center justify-between gap-2">
        <label className="text-[12.5px] font-medium text-foreground/80">{label}</label>
        {action}
      </div>
      {children}
      {hint && <p className="text-[11.5px] leading-relaxed text-muted-foreground/75">{hint}</p>}
    </div>
  )
}

export function FormToggle({
  title,
  desc,
  checked,
  onCheckedChange,
}: {
  title: string
  desc?: string
  checked: boolean
  onCheckedChange: (v: boolean) => void
}) {
  return (
    <div className="flex items-start gap-3 py-0.5">
      <div className="shrink-0 pt-0.5">
        <KSwitch checked={checked} onCheckedChange={onCheckedChange} aria-label={title} />
      </div>
      <div className="min-w-0">
        <div className="text-[13.5px] font-medium leading-snug text-foreground">{title}</div>
        {desc && <p className="mt-0.5 text-[11.5px] leading-relaxed text-muted-foreground/75">{desc}</p>}
      </div>
    </div>
  )
}

export function ChipOption({
  active,
  label,
  badge,
  badgeTone,
  onClick,
}: {
  active: boolean
  label: string
  badge?: string
  badgeTone?: 'primary' | 'success'
  onClick: () => void
}) {
  return (
    <button
      type="button"
      aria-pressed={active}
      onClick={onClick}
      className={cn(
        'pressable inline-flex items-center gap-1.5 rounded-lg border px-3 py-1.5 text-[12.5px] font-medium focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/45',
        active
          ? 'border-primary/65 bg-primary-soft primary-text'
          : 'border-border bg-card text-foreground/80 hover:border-foreground/20 hover:bg-subtle',
      )}
    >
      <span>{label}</span>
      {badge && (
        <span className={cn('text-[10.5px]', badgeTone === 'success' ? 'success-text' : 'primary-text opacity-85')}>
          {badge}
        </span>
      )}
    </button>
  )
}
