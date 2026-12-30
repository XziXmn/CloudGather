import React, { useId } from 'react'
import { cva, type VariantProps } from 'class-variance-authority'
import * as DialogPrimitive from '@radix-ui/react-dialog'
import * as SelectPrimitive from '@radix-ui/react-select'
import * as SwitchPrimitive from '@radix-ui/react-switch'
import * as CheckboxPrimitive from '@radix-ui/react-checkbox'
import { IconCheck, IconChevronDown, IconClose } from '@/components/icons/AppIcons'
import { motion } from 'framer-motion'
import { cn } from '@/lib/utils'

/* ---------------- Button ---------------- */
const buttonVariants = cva(
  'pressable inline-flex items-center justify-center gap-1.5 whitespace-nowrap rounded-[10px] text-[13.5px] font-medium focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/45 disabled:pointer-events-none disabled:opacity-45 shrink-0',
  {
    variants: {
      variant: {
        primary: 'bg-primary text-primary-foreground hover:bg-[hsl(var(--primary-hover))] shadow-[0_1px_2px_rgba(15,23,42,0.06)]',
        outline: 'border border-border/90 bg-card text-foreground shadow-[0_1px_1.5px_rgba(15,23,42,0.03)] hover:bg-muted/70 hover:border-foreground/15',
        ghost: 'text-muted-foreground hover:bg-muted hover:text-foreground',
        danger: 'bg-destructive text-destructive-foreground hover:opacity-90',
        dangerSoft: 'bg-[hsl(var(--destructive-soft))] text-[var(--destructive-text)] border border-[hsl(var(--destructive)/0.25)] hover:opacity-90',
      },
      size: {
        default: 'h-9 px-3.5',
        sm: 'h-8 px-3 text-[12.5px] rounded-lg',
        icon: 'h-8 w-8 p-0',
      },
    },
    defaultVariants: { variant: 'outline', size: 'default' },
  },
)

export interface ShButtonProps
  extends React.ButtonHTMLAttributes<HTMLButtonElement>,
    VariantProps<typeof buttonVariants> {}

export const ShButton = React.forwardRef<HTMLButtonElement, ShButtonProps>(
  ({ className, variant, size, ...props }, ref) => (
    <button ref={ref} className={cn(buttonVariants({ variant, size }), className)} {...props} />
  ),
)
ShButton.displayName = 'ShButton'

/* ---------------- Input ---------------- */
export const ShInput = React.forwardRef<HTMLInputElement, React.InputHTMLAttributes<HTMLInputElement>>(
  ({ className, ...props }, ref) => (
    <input
      ref={ref}
      className={cn(
        'flex h-9 w-full rounded-[10px] border border-input bg-card px-3 text-[13.5px] text-foreground placeholder:text-muted-foreground/80 transition-[border-color,box-shadow] duration-150 hover:border-foreground/20 focus-visible:border-primary focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/25 disabled:cursor-not-allowed disabled:bg-muted disabled:opacity-60',
        className,
      )}
      {...props}
    />
  ),
)
ShInput.displayName = 'ShInput'

/* ---------------- Switch ---------------- */
export function ShSwitch({
  checked,
  onCheckedChange,
  disabled,
  'aria-label': ariaLabel,
}: {
  checked: boolean
  onCheckedChange: (v: boolean) => void
  disabled?: boolean
  'aria-label'?: string
}) {
  return (
    <SwitchPrimitive.Root
      checked={checked}
      onCheckedChange={onCheckedChange}
      disabled={disabled}
      aria-label={ariaLabel}
      className={cn(
        'peer inline-flex h-5 w-9 shrink-0 cursor-pointer items-center rounded-full border-2 border-transparent transition-colors duration-150 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/40 disabled:cursor-not-allowed disabled:opacity-45',
        checked ? 'bg-primary' : 'bg-muted-foreground/30 ring-1 ring-inset ring-foreground/10 dark:bg-input',
      )}
    >
      <SwitchPrimitive.Thumb
        className={cn(
          'pointer-events-none block h-4 w-4 rounded-full bg-white shadow-[0_1px_2px_rgba(15,23,42,0.28)] ring-1 ring-black/10 transition-transform duration-150 ease-[cubic-bezier(0.23,1,0.32,1)]',
          checked ? 'translate-x-4' : 'translate-x-0',
        )}
      />
    </SwitchPrimitive.Root>
  )
}

/* ---------------- Checkbox ---------------- */
export function ShCheckbox({
  checked,
  onCheckedChange,
  disabled,
  'aria-label': ariaLabel,
}: {
  checked: boolean
  onCheckedChange: (v: boolean) => void
  disabled?: boolean
  'aria-label'?: string
}) {
  return (
    <CheckboxPrimitive.Root
      checked={checked}
      onCheckedChange={v => onCheckedChange(Boolean(v))}
      disabled={disabled}
      aria-label={ariaLabel}
      className={cn(
        'pressable grid h-4 w-4 shrink-0 place-items-center rounded-[5px] border border-input bg-card focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/35 disabled:cursor-not-allowed disabled:opacity-45',
        checked && 'border-primary bg-primary text-primary-foreground',
      )}
    >
      <CheckboxPrimitive.Indicator>
        <IconCheck className="h-3 w-3" />
      </CheckboxPrimitive.Indicator>
    </CheckboxPrimitive.Root>
  )
}

/* ---------------- Select (Radix Popover, Origin-Aware Animation) ---------------- */
export interface SelectOption {
  value: string
  label: string
}

export function ShSelect({
  value,
  onValueChange,
  options,
  placeholder = '请选择',
  className,
  disabled,
  footerAction,
  'aria-label': ariaLabel,
}: {
  value: string
  onValueChange: (v: string) => void
  options: SelectOption[]
  placeholder?: string
  className?: string
  disabled?: boolean
  footerAction?: { label: string; onClick: () => void }
  'aria-label'?: string
}) {
  const [open, setOpen] = React.useState(false)
  return (
    <SelectPrimitive.Root value={value} onValueChange={onValueChange} open={open} onOpenChange={setOpen} disabled={disabled}>
      <SelectPrimitive.Trigger
        disabled={disabled}
        aria-label={ariaLabel}
        className={cn(
          'flex h-9 w-full items-center justify-between gap-2 rounded-[10px] border border-input bg-card px-3 text-[13.5px] text-foreground transition-[border-color,box-shadow] duration-150 hover:border-foreground/20 focus:border-primary focus:outline-none focus:ring-2 focus:ring-ring/25 disabled:cursor-not-allowed disabled:opacity-55',
          className,
        )}
      >
        <span className="truncate">
          <SelectPrimitive.Value placeholder={placeholder} />
        </span>
        <SelectPrimitive.Icon>
          <IconChevronDown className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
        </SelectPrimitive.Icon>
      </SelectPrimitive.Trigger>
      <SelectPrimitive.Portal>
        <SelectPrimitive.Content
          position="popper"
          sideOffset={5}
          className="anim-popover z-[200] max-h-72 max-w-[calc(100vw-24px)] min-w-[var(--radix-select-trigger-width)] overflow-hidden rounded-xl border border-border bg-popover p-1 text-popover-foreground shadow-lg"
        >
          <SelectPrimitive.Viewport className="flex max-h-56 flex-col gap-0.5 overflow-y-auto">
            {options.length === 0 ? (
              <div className="px-2.5 py-2 text-[12.5px] text-muted-foreground">暂无可选项</div>
            ) : (
              options.map(opt => (
                <SelectPrimitive.Item
                  key={opt.value}
                  value={opt.value}
                  className="relative flex h-8 cursor-pointer select-none items-center justify-between gap-2 rounded-md px-2.5 text-[13px] font-medium text-foreground/85 outline-none data-[highlighted]:bg-muted data-[state=checked]:bg-primary-soft data-[state=checked]:text-[var(--primary-text)]"
                >
                  <span className="min-w-0 truncate">
                    <SelectPrimitive.ItemText>{opt.label}</SelectPrimitive.ItemText>
                  </span>
                  <SelectPrimitive.ItemIndicator className="shrink-0">
                    <IconCheck className="h-3.5 w-3.5" />
                  </SelectPrimitive.ItemIndicator>
                </SelectPrimitive.Item>
              ))
            )}
          </SelectPrimitive.Viewport>
          {footerAction && (
            <div className="mt-1 border-t border-border pt-1">
              <button
                type="button"
                onClick={() => {
                  setOpen(false)
                  footerAction.onClick()
                }}
                className="flex h-8 w-full items-center rounded-md px-2.5 text-[12.5px] font-medium primary-text hover:bg-muted"
              >
                {footerAction.label}
              </button>
            </div>
          )}
        </SelectPrimitive.Content>
      </SelectPrimitive.Portal>
    </SelectPrimitive.Root>
  )
}

/* ---------------- Segmented Tabs (Spring Sliding Thumb via layoutId) ---------------- */
export function ShTabs({
  value,
  onValueChange,
  items,
  fullWidth,
  variant = 'pill',
  className,
  layoutId,
}: {
  value: string
  onValueChange: (v: string) => void
  items: Array<{ value: string; label: string; count?: number }>
  fullWidth?: boolean
  variant?: 'pill' | 'underline'
  className?: string
  layoutId?: string
}) {
  const autoId = useId()
  const pillId = layoutId || `seg-thumb-${autoId}`

  if (variant === 'underline') {
    return (
      <div
        role="tablist"
        className={cn(
          'flex items-center gap-6 border-b border-border/75',
          fullWidth && 'grid w-full gap-0',
          className,
        )}
        style={fullWidth ? { gridTemplateColumns: `repeat(${items.length}, minmax(0, 1fr))` } : undefined}
      >
        {items.map((it, idx) => {
          const active = value === it.value
          const handleKeyDown = (e: React.KeyboardEvent<HTMLButtonElement>) => {
            let nextIdx = -1
            if (e.key === 'ArrowRight') nextIdx = (idx + 1) % items.length
            else if (e.key === 'ArrowLeft') nextIdx = (idx - 1 + items.length) % items.length
            else if (e.key === 'Home') nextIdx = 0
            else if (e.key === 'End') nextIdx = items.length - 1
            if (nextIdx >= 0) {
              e.preventDefault()
              onValueChange(items[nextIdx].value)
              const list = e.currentTarget.closest('[role="tablist"]')
              const tabs = list?.querySelectorAll<HTMLButtonElement>('[role="tab"]')
              tabs?.[nextIdx]?.focus()
            }
          }
          return (
            <button
              key={it.value}
              type="button"
              role="tab"
              tabIndex={active ? 0 : -1}
              aria-selected={active}
              onKeyDown={handleKeyDown}
              onClick={() => onValueChange(it.value)}
              className={cn(
                'relative inline-flex shrink-0 items-center justify-center gap-1.5 whitespace-nowrap pb-2.5 text-[13.5px] font-medium transition-colors duration-150 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/45',
                active ? 'primary-text' : 'text-muted-foreground hover:text-foreground',
              )}
            >
              <span>{it.label}</span>
              {it.count !== undefined && (
                <span
                  className={cn(
                    'text-[12px] font-normal num transition-colors duration-150',
                    active ? 'primary-text opacity-85' : 'text-muted-foreground/70',
                  )}
                >
                  {it.count}
                </span>
              )}
              {active && (
                <motion.span
                  layoutId={pillId}
                  transition={{ type: 'spring', duration: 0.3, bounce: 0.12 }}
                  className="absolute inset-x-0 -bottom-px h-[2px] rounded-full bg-primary"
                />
              )}
            </button>
          )
        })}
      </div>
    )
  }

  return (
    <div
      role="tablist"
      className={cn(
        'inline-flex h-9 items-center gap-0.5 rounded-[10px] border border-border/70 bg-subtle p-[3px]',
        fullWidth && 'grid w-full',
        className,
      )}
      style={fullWidth ? { gridTemplateColumns: `repeat(${items.length}, minmax(0, 1fr))` } : undefined}
    >
      {items.map((it, idx) => {
        const active = value === it.value
        const handleKeyDown = (e: React.KeyboardEvent<HTMLButtonElement>) => {
          let nextIdx = -1
          if (e.key === 'ArrowRight') nextIdx = (idx + 1) % items.length
          else if (e.key === 'ArrowLeft') nextIdx = (idx - 1 + items.length) % items.length
          else if (e.key === 'Home') nextIdx = 0
          else if (e.key === 'End') nextIdx = items.length - 1
          if (nextIdx >= 0) {
            e.preventDefault()
            onValueChange(items[nextIdx].value)
            const list = e.currentTarget.closest('[role="tablist"]')
            const tabs = list?.querySelectorAll<HTMLButtonElement>('[role="tab"]')
            tabs?.[nextIdx]?.focus()
          }
        }
        return (
          <button
            key={it.value}
            type="button"
            role="tab"
            tabIndex={active ? 0 : -1}
            aria-selected={active}
            onKeyDown={handleKeyDown}
            onClick={() => onValueChange(it.value)}
            className={cn(
              'relative inline-flex h-7 min-w-0 items-center justify-center gap-1 overflow-hidden whitespace-nowrap rounded-[7px] px-2 text-[12px] font-medium transition-colors duration-150 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/45 sm:px-3 sm:text-[13px]',
              active ? 'text-foreground' : 'text-muted-foreground hover:text-foreground',
            )}
          >
            {active && (
              <motion.span
                layoutId={pillId}
                transition={{ type: 'spring', duration: 0.32, bounce: 0.12 }}
                className="absolute inset-0 rounded-[7px] bg-card shadow-[0_1px_2px_rgba(15,23,42,0.06)]"
              />
            )}
            <span className="relative z-10">{it.label}</span>
            {it.count !== undefined && (
              <span
                className={cn(
                  'relative z-10 text-[11.5px] num transition-colors duration-150',
                  active ? 'primary-text' : 'text-muted-foreground',
                )}
              >
                {it.count}
              </span>
            )}
          </button>
        )
      })}
    </div>
  )
}

/* ---------------- Dialog (Centered scale(0.96)->1) ---------------- */
export function ShDialog({
  open,
  onOpenChange,
  title,
  subtitle,
  children,
  footer,
  className,
}: {
  open: boolean
  onOpenChange: (v: boolean) => void
  title: string
  subtitle?: string
  children: React.ReactNode
  footer?: React.ReactNode
  className?: string
}) {
  return (
    <DialogPrimitive.Root open={open} onOpenChange={onOpenChange}>
      <DialogPrimitive.Portal>
        <DialogPrimitive.Overlay className="anim-overlay fixed inset-0 z-[100] bg-slate-950/25 backdrop-blur-[2px] dark:bg-black/55" />
        <DialogPrimitive.Content
          aria-describedby={undefined}
          tabIndex={-1}
          onPointerDownOutside={e => {
            const target = (e.detail?.originalEvent?.target ?? e.target) as Element | null
            if (target?.closest?.('[data-path-popover]')) e.preventDefault()
          }}
          onInteractOutside={e => {
            const target = (e.detail?.originalEvent?.target ?? e.target) as Element | null
            if (target?.closest?.('[data-path-popover]')) e.preventDefault()
          }}
          onFocusOutside={e => {
            const target = (e.detail?.originalEvent?.target ?? e.target) as Element | null
            if (target?.closest?.('[data-path-popover]')) e.preventDefault()
          }}
          onOpenAutoFocus={e => {
            const el = e.currentTarget as HTMLElement | null
            const target = el?.querySelector<HTMLElement>(
              '[autofocus]:not([disabled]):not([aria-disabled="true"]), [data-autofocus]:not([disabled]):not([aria-disabled="true"])',
            )
            e.preventDefault()
            ;(target || el)?.focus()
          }}
          className={cn(
            'anim-dialog fixed left-1/2 top-1/2 z-[101] flex max-h-[calc(100dvh-28px)] w-[min(460px,calc(100vw-24px))] -translate-x-1/2 -translate-y-1/2 flex-col overflow-hidden rounded-[20px] border border-border/90 bg-card text-card-foreground shadow-[0_20px_50px_-16px_rgba(15,23,42,0.18)] focus:outline-none',
            className,
          )}
        >
          <div className={cn('flex shrink-0 items-center justify-between gap-3 border-b border-border/65 px-6', subtitle ? 'py-4' : 'h-[56px]')}>
            <div className="min-w-0 flex-1">
              <DialogPrimitive.Title className="min-w-0 truncate text-[16px] font-semibold leading-snug text-foreground">
                {title}
              </DialogPrimitive.Title>
              {subtitle && (
                <p className="mt-0.5 truncate text-[12.5px] text-muted-foreground">{subtitle}</p>
              )}
            </div>
            <DialogPrimitive.Close
              aria-label="关闭弹窗"
              className="pressable grid h-8 w-8 shrink-0 place-items-center rounded-lg text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/45"
            >
              <IconClose className="h-4 w-4" />
            </DialogPrimitive.Close>
          </div>
          <div className="flex min-h-0 flex-1 flex-col overflow-hidden">{children}</div>
          {footer && (
            <div className="flex min-h-[60px] shrink-0 flex-wrap items-center justify-between gap-3 border-t border-border/65 bg-subtle/45 px-6 py-3.5">
              {footer}
            </div>
          )}
        </DialogPrimitive.Content>
      </DialogPrimitive.Portal>
    </DialogPrimitive.Root>
  )
}
