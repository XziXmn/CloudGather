import React from 'react'
import {
  ShButton,
  ShInput,
  ShSwitch,
  ShCheckbox,
  ShSelect,
  ShTabs,
  ShDialog,
  type SelectOption,
} from '@/components/shadcn/ui'
import { cn } from '@/lib/utils'

/* Pure shadcn/ui + Radix primitives with Emil Kowalski motion semantics */

export function KButton({
  variant = 'outline',
  size = 'default',
  className,
  children,
  onClick,
  disabled,
  title,
  type = 'button',
  'aria-label': ariaLabel,
}: {
  variant?: 'primary' | 'outline' | 'ghost' | 'danger' | 'dangerSoft'
  size?: 'default' | 'sm' | 'icon'
  className?: string
  children: React.ReactNode
  onClick?: (e: React.MouseEvent<HTMLButtonElement>) => void
  disabled?: boolean
  title?: string
  type?: 'button' | 'submit'
  'aria-label'?: string
}) {
  return (
    <ShButton
      type={type}
      variant={variant}
      size={size}
      disabled={disabled}
      title={title}
      aria-label={ariaLabel}
      onClick={onClick}
      className={className}
    >
      {children}
    </ShButton>
  )
}

export function KInput(props: React.InputHTMLAttributes<HTMLInputElement>) {
  return <ShInput {...(props.autoFocus ? { 'data-autofocus': 'true' } : {})} {...props} />
}

export function KSwitch(props: {
  checked: boolean
  onCheckedChange: (v: boolean) => void
  disabled?: boolean
  'aria-label'?: string
}) {
  return <ShSwitch {...props} />
}

export function KCheckbox(props: {
  checked: boolean
  onCheckedChange: (v: boolean) => void
  disabled?: boolean
  'aria-label'?: string
}) {
  return <ShCheckbox {...props} />
}

export function KSelect(props: {
  value: string
  onValueChange: (v: string) => void
  options: SelectOption[]
  placeholder?: string
  className?: string
  disabled?: boolean
  footerAction?: { label: string; onClick: () => void }
  'aria-label'?: string
}) {
  return <ShSelect {...props} />
}

export function KTabs(props: {
  value: string
  onValueChange: (v: string) => void
  items: Array<{ value: string; label: string; count?: number }>
  fullWidth?: boolean
  variant?: 'pill' | 'underline'
  className?: string
  layoutId?: string
}) {
  return <ShTabs {...props} />
}

export function KProgress({
  value,
  tone = 'primary',
  indeterminate,
  className,
}: {
  value: number
  tone?: 'primary' | 'success' | 'warning' | 'danger'
  indeterminate?: boolean
  className?: string
}) {
  const barColor =
    tone === 'success'
      ? 'bg-[hsl(var(--success))]'
      : tone === 'warning'
        ? 'bg-[hsl(var(--warning))]'
        : tone === 'danger'
          ? 'bg-destructive'
          : 'bg-primary'
  const clamped = Math.round(Math.max(0, Math.min(100, value)))
  return (
    <div
      role="progressbar"
      aria-valuemin={0}
      aria-valuemax={100}
      aria-valuenow={indeterminate ? undefined : clamped}
      className={cn('relative h-[5px] w-full overflow-hidden rounded-full bg-border/80', className)}
    >
      {indeterminate ? (
        <div
          className={cn('progress-indeterminate-bar opacity-90', barColor)}
        />
      ) : (
        <div
          className={cn('h-full rounded-full transition-[width] duration-300 ease-[cubic-bezier(0.23,1,0.32,1)]', barColor)}
          style={{ width: `${Math.max(0, Math.min(100, value))}%` }}
        />
      )}
    </div>
  )
}

export function KDialog(props: {
  open: boolean
  onOpenChange: (v: boolean) => void
  title: string
  subtitle?: string
  children: React.ReactNode
  footer?: React.ReactNode
  className?: string
}) {
  return <ShDialog {...props} />
}

export function StatusText({
  tone,
  children,
  pulse,
}: {
  tone: 'primary' | 'success' | 'warning' | 'danger' | 'muted'
  children: React.ReactNode
  pulse?: boolean
}) {
  const color =
    tone === 'primary'
      ? 'primary-text'
      : tone === 'success'
        ? 'success-text'
        : tone === 'warning'
          ? 'warning-text'
          : tone === 'danger'
            ? 'destructive-text'
            : 'text-muted-foreground'
  const dot =
    tone === 'primary'
      ? 'bg-primary'
      : tone === 'success'
        ? 'bg-[hsl(var(--success))]'
        : tone === 'warning'
          ? 'bg-[hsl(var(--warning))]'
          : tone === 'danger'
            ? 'bg-destructive'
            : 'bg-muted-foreground/50'
  return (
    <span className={cn('inline-flex items-center gap-1.5 text-[12.5px] font-medium whitespace-nowrap', color)}>
      <span className={cn('h-1.5 w-1.5 shrink-0 rounded-full', dot, pulse && 'animate-pulse')} />
      {children}
    </span>
  )
}

export { KPathInput, type KPathInputProps } from './PathInput'

export function SwitchRow({
  title,
  desc,
  checked,
  onCheckedChange,
  danger,
  disabled,
}: {
  title: string
  desc?: string
  checked: boolean
  onCheckedChange: (v: boolean) => void
  danger?: boolean
  disabled?: boolean
}) {
  return (
    <div className={cn('flex items-center justify-between gap-4 border-b border-border/70 py-3 last:border-b-0 last:pb-0', disabled && 'opacity-55')}>
      <div className="min-w-0">
        <div className={cn('text-[13.5px] font-medium', danger ? 'destructive-text' : 'text-foreground')}>
          {title}
        </div>
        {desc && <div className="mt-0.5 text-[12.5px] text-muted-foreground">{desc}</div>}
      </div>
      <KSwitch checked={checked} disabled={disabled} onCheckedChange={onCheckedChange} aria-label={title} />
    </div>
  )
}

export function ConfirmModal({
  open,
  title,
  desc,
  confirmText = '确认执行',
  danger = false,
  onCancel,
  onConfirm,
}: {
  open: boolean
  title: string
  desc: string
  confirmText?: string
  danger?: boolean
  onCancel: () => void
  onConfirm: () => void | boolean | Promise<void | boolean>
}) {
  const [busy, setBusy] = React.useState(false)
  const busyRef = React.useRef(false)
  React.useEffect(() => {
    if (!open) {
      busyRef.current = false
      setBusy(false)
    }
  }, [open])
  const handleConfirm = async () => {
    if (busyRef.current) return
    busyRef.current = true
    setBusy(true)
    try {
      await onConfirm()
    } finally {
      busyRef.current = false
      setBusy(false)
    }
  }
  return (
    <KDialog
      open={open}
      onOpenChange={v => !v && !busy && onCancel()}
      title={title}
      className="!w-[min(420px,calc(100vw-24px))]"
      footer={
        <>
          <span />
          <div className="flex items-center gap-2">
            <KButton variant="outline" disabled={busy} onClick={onCancel}>取消</KButton>
            <KButton variant={danger ? 'danger' : 'primary'} disabled={busy} onClick={() => void handleConfirm()}>
              {busy ? '处理中...' : confirmText}
            </KButton>
          </div>
        </>
      }
    >
      <div className="max-h-[50dvh] overflow-y-auto break-words px-5 py-5 text-[13.5px] leading-relaxed text-muted-foreground">{desc}</div>
    </KDialog>
  )
}
