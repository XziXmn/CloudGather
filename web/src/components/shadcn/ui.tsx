import React, { useEffect, useId, useMemo, useRef, useState } from 'react'
import { cva, type VariantProps } from 'class-variance-authority'
import * as DialogPrimitive from '@radix-ui/react-dialog'
import * as PopoverPrimitive from '@radix-ui/react-popover'
import * as SwitchPrimitive from '@radix-ui/react-switch'
import * as CheckboxPrimitive from '@radix-ui/react-checkbox'
import { IconCheck, IconChevronDown, IconClose, IconSearch } from '@/components/icons/AppIcons'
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

/* ---------------- Textarea ---------------- */
export const ShTextarea = React.forwardRef<HTMLTextAreaElement, React.TextareaHTMLAttributes<HTMLTextAreaElement>>(
  ({ className, ...props }, ref) => (
    <textarea
      ref={ref}
      className={cn(
        'flex w-full rounded-[10px] border border-input bg-card px-3 py-2 text-[13px] text-foreground placeholder:text-muted-foreground/80 transition-[border-color,box-shadow] duration-150 hover:border-foreground/20 focus-visible:border-primary focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/25 disabled:cursor-not-allowed disabled:bg-muted disabled:opacity-60',
        className,
      )}
      {...props}
    />
  ),
)
ShTextarea.displayName = 'ShTextarea'

/* ---------------- Switch ---------------- */
export const ShSwitch = React.forwardRef<
  React.ElementRef<typeof SwitchPrimitive.Root>,
  {
    id?: string
    checked: boolean
    onCheckedChange: (v: boolean) => void
    disabled?: boolean
    'aria-label'?: string
  }
>(({ id, checked, onCheckedChange, disabled, 'aria-label': ariaLabel }, ref) => (
  <SwitchPrimitive.Root
    ref={ref}
    id={id}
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
))
ShSwitch.displayName = 'ShSwitch'

/* ---------------- Checkbox ---------------- */
export const ShCheckbox = React.forwardRef<
  React.ElementRef<typeof CheckboxPrimitive.Root>,
  {
    id?: string
    checked: boolean
    onCheckedChange: (v: boolean) => void
    disabled?: boolean
    'aria-label'?: string
  }
>(({ id, checked, onCheckedChange, disabled, 'aria-label': ariaLabel }, ref) => (
  <CheckboxPrimitive.Root
    ref={ref}
    id={id}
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
))
ShCheckbox.displayName = 'ShCheckbox'

/* ---------------- Select & Searchable Select ---------------- */
export interface SelectOption {
  value: string
  label: string
  keywords?: string
  desc?: string
}

export interface ShSelectProps {
  id?: string
  value: string
  onValueChange: (v: string) => void
  options: SelectOption[]
  placeholder?: string
  searchPlaceholder?: string
  emptyText?: string
  className?: string
  disabled?: boolean
  searchable?: boolean
  footerAction?: { label: string; onClick: () => void }
  'aria-label'?: string
}

export const ShSearchSelect = React.forwardRef<HTMLButtonElement, Omit<ShSelectProps, 'searchable'>>(
  (
    {
      id,
      value,
      onValueChange,
      options,
      placeholder = '请选择',
      searchPlaceholder = '搜索选项...',
      emptyText = '未找到匹配项',
      className,
      disabled,
      footerAction,
      'aria-label': ariaLabel,
    },
    ref,
  ) => {
    const [open, setOpen] = useState(false)
    const [query, setQuery] = useState('')
    const [activeIdx, setActiveIdx] = useState(0)
    const searchRef = useRef<HTMLInputElement>(null)
    const prevOpenRef = useRef(false)
    const optionsRef = useRef(options)
    optionsRef.current = options
    const valueRef = useRef(value)
    valueRef.current = value
    const listId = useId()

    const selectedOpt = useMemo(() => options.find(o => o.value === value), [options, value])

    const filtered = useMemo(() => {
      const q = query.trim().toLowerCase()
      if (!q) return options
      return options.filter(
        o =>
          o.label.toLowerCase().includes(q) ||
          o.value.toLowerCase().includes(q) ||
          (o.keywords && o.keywords.toLowerCase().includes(q)),
      )
    }, [options, query])

    useEffect(() => {
      const opening = open && !prevOpenRef.current
      prevOpenRef.current = open
      if (!opening) return
      setQuery('')
      const selIdx = optionsRef.current.findIndex(o => o.value === valueRef.current)
      setActiveIdx(selIdx >= 0 ? selIdx : 0)
      const timer = window.setTimeout(() => searchRef.current?.focus(), 0)
      return () => window.clearTimeout(timer)
    }, [open])

    useEffect(() => {
      setActiveIdx(prev => (filtered.length === 0 ? -1 : Math.min(Math.max(0, prev), filtered.length - 1)))
    }, [filtered.length])

    const pickOption = (optValue: string) => {
      onValueChange(optValue)
      setOpen(false)
      setQuery('')
    }

    const handleSearchKeyDown = (e: React.KeyboardEvent<HTMLInputElement>) => {
      if (e.key === 'ArrowDown') {
        e.preventDefault()
        if (filtered.length > 0) setActiveIdx(i => (i + 1) % filtered.length)
      } else if (e.key === 'ArrowUp') {
        e.preventDefault()
        if (filtered.length > 0) setActiveIdx(i => (i - 1 + filtered.length) % filtered.length)
      } else if (e.key === 'Enter') {
        e.preventDefault()
        if (activeIdx >= 0 && activeIdx < filtered.length) {
          pickOption(filtered[activeIdx].value)
        }
      } else if (e.key === 'Escape') {
        e.preventDefault()
        e.stopPropagation()
        setOpen(false)
      }
    }

    return (
      <PopoverPrimitive.Root open={open} onOpenChange={v => !disabled && setOpen(v)}>
        <PopoverPrimitive.Trigger asChild>
          <button
            ref={ref}
            id={id}
            type="button"
            role="combobox"
            disabled={disabled}
            aria-label={ariaLabel}
            aria-expanded={open}
            aria-haspopup="listbox"
            aria-controls={open ? listId : undefined}
            className={cn(
              'flex h-9 w-full items-center justify-between gap-2 rounded-[10px] border border-input bg-card px-3 text-[13.5px] text-foreground transition-[border-color,box-shadow] duration-150 hover:border-foreground/20 focus:border-primary focus:outline-none focus:ring-2 focus:ring-ring/25 disabled:cursor-not-allowed disabled:opacity-55',
              className,
            )}
          >
            <span className={cn('truncate', !selectedOpt && 'text-muted-foreground')}>
              {selectedOpt ? selectedOpt.label : placeholder}
            </span>
            <IconChevronDown className={cn('h-3.5 w-3.5 shrink-0 text-muted-foreground transition-transform duration-150', open && 'rotate-180')} />
          </button>
        </PopoverPrimitive.Trigger>
        <PopoverPrimitive.Portal>
          <PopoverPrimitive.Content
            data-path-popover="true"
            align="start"
            sideOffset={5}
            collisionPadding={12}
            onOpenAutoFocus={e => e.preventDefault()}
            onEscapeKeyDown={e => e.stopPropagation()}
            onWheel={e => e.stopPropagation()}
            className="anim-popover z-[200] flex max-h-[min(20rem,var(--radix-popover-content-available-height,20rem))] w-[var(--radix-popover-trigger-width)] min-w-[200px] max-w-[calc(100vw-24px)] flex-col overflow-hidden rounded-xl border border-border bg-popover p-1.5 text-popover-foreground shadow-lg"
          >
            <div className="relative mb-1.5 shrink-0">
              <IconSearch className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" />
              <input
                ref={searchRef}
                type="text"
                value={query}
                onChange={e => setQuery(e.target.value)}
                onKeyDown={handleSearchKeyDown}
                placeholder={searchPlaceholder}
                aria-label={searchPlaceholder}
                className="h-8 w-full rounded-lg border border-input bg-card pl-8 pr-2.5 text-[12.5px] text-foreground placeholder:text-muted-foreground focus:border-primary focus:outline-none focus:ring-2 focus:ring-ring/20"
              />
            </div>
            <div
              id={listId}
              role="listbox"
              aria-label={ariaLabel}
              className="flex min-h-0 flex-1 flex-col gap-0.5 overflow-y-auto overscroll-contain"
            >
              {filtered.length === 0 ? (
                <div className="px-2.5 py-2 text-[12.5px] text-muted-foreground">{emptyText}</div>
              ) : (
                filtered.map((opt, idx) => {
                  const selected = value === opt.value
                  const active = idx === activeIdx
                  return (
                    <button
                      key={opt.value}
                      type="button"
                      role="option"
                      aria-selected={selected}
                      onMouseEnter={() => setActiveIdx(idx)}
                      onClick={() => pickOption(opt.value)}
                      className={cn(
                        'flex min-h-[32px] w-full shrink-0 items-center justify-between gap-2 rounded-md px-2.5 py-1 text-left text-[13px] font-medium transition-colors',
                        selected
                          ? 'bg-primary-soft text-[var(--primary-text)]'
                          : active
                            ? 'bg-muted text-foreground'
                            : 'text-foreground/85 hover:bg-muted',
                      )}
                    >
                      <span className="min-w-0 flex-1">
                        <span className="block truncate">{opt.label}</span>
                        {opt.desc && <span className="block truncate text-[11px] font-normal text-muted-foreground">{opt.desc}</span>}
                      </span>
                      {selected && <IconCheck className="h-3.5 w-3.5 shrink-0" />}
                    </button>
                  )
                })
              )}
            </div>
            {footerAction && (
              <div className="mt-1 shrink-0 border-t border-border pt-1">
                <button
                  type="button"
                  onClick={() => {
                    setOpen(false)
                    footerAction.onClick()
                  }}
                  className="flex h-8 w-full items-center rounded-md px-2.5 text-[12.5px] font-medium text-[var(--primary-text)] hover:bg-muted"
                >
                  {footerAction.label}
                </button>
              </div>
            )}
          </PopoverPrimitive.Content>
        </PopoverPrimitive.Portal>
      </PopoverPrimitive.Root>
    )
  },
)
ShSearchSelect.displayName = 'ShSearchSelect'

/* ---------------- Combobox (Single Input + Portal Preset Picker) ---------------- */
export interface ShComboboxProps {
  id?: string
  value: string
  options: SelectOption[]
  onChange: (val: string) => void
  onSelect?: (val: string) => void
  onBlur?: () => void
  placeholder?: string
  emptyText?: string
  className?: string
  disabled?: boolean
  'aria-label'?: string
}

export const ShCombobox = React.forwardRef<HTMLInputElement, ShComboboxProps>(
  (
    {
      id,
      value,
      options,
      onChange,
      onSelect,
      onBlur,
      placeholder,
      emptyText = '无匹配预设，可直接使用自定义值',
      className,
      disabled,
      'aria-label': ariaLabel,
    },
    forwardedRef,
  ) => {
    const innerRef = useRef<HTMLInputElement | null>(null)
    const [open, setOpen] = useState(false)
    const [filterMode, setFilterMode] = useState(false)
    const [activeIdx, setActiveIdx] = useState(-1)
    const listId = useId()
    const hasOptions = options.length > 0

    const setRefs = (el: HTMLInputElement | null) => {
      innerRef.current = el
      if (typeof forwardedRef === 'function') forwardedRef(el)
      else if (forwardedRef) (forwardedRef as React.MutableRefObject<HTMLInputElement | null>).current = el
    }

    const filtered = useMemo(() => {
      if (!hasOptions) return []
      const q = value.trim().toLowerCase()
      const exactMatch = options.some(o => o.value.toLowerCase() === q)
      if (!filterMode || !q || exactMatch) return options
      return options.filter(
        o =>
          o.value.toLowerCase().includes(q) ||
          o.label.toLowerCase().includes(q) ||
          (o.keywords && o.keywords.toLowerCase().includes(q)),
      )
    }, [hasOptions, options, value, filterMode])

    useEffect(() => {
      setActiveIdx(prev => {
        if (!open || filtered.length === 0) return -1
        return prev >= 0 && prev < filtered.length ? prev : -1
      })
    }, [open, filtered.length])

    const pick = (val: string) => {
      if (onSelect) onSelect(val)
      else onChange(val)
      setOpen(false)
      setFilterMode(false)
      setActiveIdx(-1)
    }

    const handleKeyDown = (e: React.KeyboardEvent<HTMLInputElement>) => {
      if (!hasOptions) return
      if (e.key === 'ArrowDown') {
        e.preventDefault()
        if (!open) {
          setFilterMode(false)
          setOpen(true)
          setActiveIdx(0)
        } else if (filtered.length > 0) {
          setActiveIdx(i => (i + 1) % filtered.length)
        }
      } else if (e.key === 'ArrowUp') {
        if (open && filtered.length > 0) {
          e.preventDefault()
          setActiveIdx(i => (i - 1 + filtered.length) % filtered.length)
        }
      } else if (e.key === 'Enter' && open && activeIdx >= 0 && activeIdx < filtered.length) {
        e.preventDefault()
        pick(filtered[activeIdx].value)
      } else if (e.key === 'Escape' && open) {
        e.preventDefault()
        e.stopPropagation()
        setOpen(false)
        setFilterMode(false)
      }
    }

    return (
      <PopoverPrimitive.Root
        open={open && hasOptions && !disabled}
        onOpenChange={v => {
          setOpen(v)
          if (!v) setFilterMode(false)
        }}
      >
        <PopoverPrimitive.Anchor asChild>
          <div className="relative w-full">
            <ShInput
              ref={setRefs}
              id={id}
              aria-label={ariaLabel}
              role="combobox"
              aria-expanded={open && hasOptions}
              aria-haspopup={hasOptions ? 'listbox' : undefined}
              aria-controls={open && hasOptions ? listId : undefined}
              disabled={disabled}
              placeholder={placeholder}
              value={value}
              className={cn(hasOptions && 'pr-8', className)}
              onFocus={() => {
                if (hasOptions && !disabled) {
                  setFilterMode(false)
                  setOpen(true)
                }
              }}
              onChange={e => {
                onChange(e.target.value)
                if (hasOptions && !disabled) {
                  setFilterMode(true)
                  setOpen(true)
                }
              }}
              onKeyDown={handleKeyDown}
              onBlur={() => {
                setOpen(false)
                setFilterMode(false)
                onBlur?.()
              }}
            />
            {hasOptions && (
              <button
                type="button"
                tabIndex={-1}
                disabled={disabled}
                aria-label="展开预设列表"
                onMouseDown={e => e.preventDefault()}
                onClick={() => {
                  if (disabled) return
                  if (open) {
                    setOpen(false)
                    setFilterMode(false)
                  } else {
                    setFilterMode(false)
                    setOpen(true)
                    innerRef.current?.focus()
                  }
                }}
                className="absolute right-1.5 top-1/2 grid h-6 w-6 -translate-y-1/2 place-items-center rounded-md text-muted-foreground transition-colors hover:bg-muted hover:text-foreground disabled:pointer-events-none disabled:opacity-40"
              >
                <IconChevronDown className={cn('h-3.5 w-3.5 transition-transform duration-150', open && 'rotate-180')} />
              </button>
            )}
          </div>
        </PopoverPrimitive.Anchor>
        <PopoverPrimitive.Portal>
          <PopoverPrimitive.Content
            data-path-popover="true"
            align="start"
            sideOffset={5}
            collisionPadding={12}
            onOpenAutoFocus={e => e.preventDefault()}
            onMouseDown={e => e.preventDefault()}
            onInteractOutside={e => {
              const target = e.target as Node | null
              if (target && innerRef.current?.parentElement?.contains(target)) {
                e.preventDefault()
              }
            }}
            onWheel={e => e.stopPropagation()}
            className="anim-popover z-[200] flex max-h-[min(16rem,var(--radix-popover-content-available-height,16rem))] w-[var(--radix-popover-trigger-width)] min-w-[220px] max-w-[calc(100vw-24px)] flex-col overflow-hidden rounded-xl border border-border bg-popover p-1 text-popover-foreground shadow-lg"
          >
            <div
              id={listId}
              role="listbox"
              aria-label={ariaLabel}
              className="flex min-h-0 flex-1 flex-col gap-0.5 overflow-y-auto overscroll-contain"
            >
              {filtered.length === 0 ? (
                <div className="px-2.5 py-2 text-[12.5px] text-muted-foreground">{emptyText}</div>
              ) : (
                filtered.map((opt, idx) => {
                  const selected = value.trim() === opt.value
                  const active = idx === activeIdx
                  return (
                    <button
                      key={opt.value}
                      type="button"
                      role="option"
                      aria-selected={selected}
                      onMouseDown={e => e.preventDefault()}
                      onMouseEnter={() => setActiveIdx(idx)}
                      onClick={() => pick(opt.value)}
                      className={cn(
                        'flex min-h-[32px] w-full shrink-0 items-center justify-between gap-2 rounded-md px-2.5 py-1 text-left text-[12.5px] font-medium transition-colors',
                        selected
                          ? 'bg-primary-soft text-[var(--primary-text)]'
                          : active
                            ? 'bg-muted text-foreground'
                            : 'text-foreground/85 hover:bg-muted',
                      )}
                    >
                      <span className="min-w-0 flex-1">
                        <span className="block truncate">{opt.label}</span>
                        {opt.desc && <span className="block truncate text-[11px] font-normal text-muted-foreground">{opt.desc}</span>}
                      </span>
                      {selected && <IconCheck className="h-3.5 w-3.5 shrink-0" />}
                    </button>
                  )
                })
              )}
            </div>
          </PopoverPrimitive.Content>
        </PopoverPrimitive.Portal>
      </PopoverPrimitive.Root>
    )
  },
)
ShCombobox.displayName = 'ShCombobox'

export const ShSelect = React.forwardRef<HTMLButtonElement, ShSelectProps>(
  (
    {
      id,
      value,
      onValueChange,
      options,
      placeholder = '请选择',
      searchPlaceholder,
      emptyText,
      className,
      disabled,
      searchable,
      footerAction,
      'aria-label': ariaLabel,
    },
    ref,
  ) => {
    const useSearch = searchable === true || (searchable !== false && options.length > 15)
    const [open, setOpen] = useState(false)
    const [activeIdx, setActiveIdx] = useState(0)
    const listId = useId()
    const itemRefs = useRef<Array<HTMLButtonElement | null>>([])
    if (useSearch) {
      return (
        <ShSearchSelect
          ref={ref}
          id={id}
          value={value}
          onValueChange={onValueChange}
          options={options}
          placeholder={placeholder}
          searchPlaceholder={searchPlaceholder}
          emptyText={emptyText}
          className={className}
          disabled={disabled}
          footerAction={footerAction}
          aria-label={ariaLabel}
        />
      )
    }
    const selectedOpt = options.find(o => o.value === value)
    const pick = (v: string) => {
      onValueChange(v)
      setOpen(false)
    }
    const handleTriggerKeyDown = (e: React.KeyboardEvent<HTMLButtonElement>) => {
      if (disabled) return
      if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
        e.preventDefault()
        if (!open) {
          const selIdx = options.findIndex(o => o.value === value)
          setActiveIdx(selIdx >= 0 ? selIdx : 0)
          setOpen(true)
          return
        }
        if (options.length === 0) return
        setActiveIdx(i => {
          const next = e.key === 'ArrowDown' ? (i + 1) % options.length : (i - 1 + options.length) % options.length
          itemRefs.current[next]?.scrollIntoView({ block: 'nearest' })
          return next
        })
      } else if (e.key === 'Home' && open && options.length > 0) {
        e.preventDefault()
        setActiveIdx(0)
        itemRefs.current[0]?.scrollIntoView({ block: 'nearest' })
      } else if (e.key === 'End' && open && options.length > 0) {
        e.preventDefault()
        const last = options.length - 1
        setActiveIdx(last)
        itemRefs.current[last]?.scrollIntoView({ block: 'nearest' })
      } else if ((e.key === 'Enter' || e.key === ' ') && open) {
        e.preventDefault()
        if (activeIdx >= 0 && activeIdx < options.length) {
          pick(options[activeIdx].value)
        }
      } else if (e.key === 'Escape' && open) {
        e.preventDefault()
        e.stopPropagation()
        setOpen(false)
      }
    }
    return (
      <PopoverPrimitive.Root
        modal={false}
        open={open}
        onOpenChange={v => {
          if (disabled) return
          if (v) {
            const selIdx = options.findIndex(o => o.value === value)
            setActiveIdx(selIdx >= 0 ? selIdx : 0)
          }
          setOpen(v)
        }}
      >
        <PopoverPrimitive.Trigger asChild>
          <button
            ref={ref}
            id={id}
            type="button"
            role="combobox"
            disabled={disabled}
            aria-label={ariaLabel}
            aria-expanded={open}
            aria-haspopup="listbox"
            aria-controls={open ? listId : undefined}
            onKeyDown={handleTriggerKeyDown}
            className={cn(
              'flex h-9 w-full items-center justify-between gap-2 rounded-[10px] border border-input bg-card px-3 text-[13.5px] text-foreground transition-[border-color,box-shadow] duration-150 hover:border-foreground/20 focus:border-primary focus:outline-none focus:ring-2 focus:ring-ring/25 disabled:cursor-not-allowed disabled:opacity-55',
              className,
            )}
          >
            <span className={cn('truncate', !selectedOpt && 'text-muted-foreground')}>
              {selectedOpt ? selectedOpt.label : placeholder}
            </span>
            <IconChevronDown className={cn('h-3.5 w-3.5 shrink-0 text-muted-foreground transition-transform duration-150', open && 'rotate-180')} />
          </button>
        </PopoverPrimitive.Trigger>
        <PopoverPrimitive.Portal>
          <PopoverPrimitive.Content
            align="start"
            sideOffset={5}
            collisionPadding={12}
            onOpenAutoFocus={e => e.preventDefault()}
            onEscapeKeyDown={e => e.stopPropagation()}
            onWheel={e => e.stopPropagation()}
            className="anim-popover z-[200] flex max-h-[min(18rem,var(--radix-popover-content-available-height,18rem))] min-w-[var(--radix-popover-trigger-width)] max-w-[calc(100vw-24px)] flex-col overflow-hidden rounded-xl border border-border bg-popover p-1 text-popover-foreground shadow-lg"
          >
            <div
              id={listId}
              role="listbox"
              aria-label={ariaLabel}
              className="flex max-h-56 flex-col gap-0.5 overflow-y-auto overscroll-contain"
            >
              {options.length === 0 ? (
                <div className="px-2.5 py-2 text-[12.5px] text-muted-foreground">暂无可选项</div>
              ) : (
                options.map((opt, idx) => {
                  const selected = value === opt.value
                  const active = idx === activeIdx
                  return (
                    <button
                      key={opt.value}
                      ref={el => {
                        itemRefs.current[idx] = el
                      }}
                      type="button"
                      role="option"
                      aria-selected={selected}
                      onMouseEnter={() => setActiveIdx(idx)}
                      onClick={() => pick(opt.value)}
                      className={cn(
                        'relative flex h-8 w-full shrink-0 cursor-pointer select-none items-center justify-between gap-2 rounded-md px-2.5 text-left text-[13px] font-medium outline-none transition-colors',
                        selected
                          ? 'bg-primary-soft text-[var(--primary-text)]'
                          : active
                            ? 'bg-muted text-foreground'
                            : 'text-foreground/85 hover:bg-muted',
                      )}
                    >
                      <span className="min-w-0 truncate">{opt.label}</span>
                      {selected && <IconCheck className="h-3.5 w-3.5 shrink-0" />}
                    </button>
                  )
                })
              )}
            </div>
            {footerAction && (
              <div className="mt-1 shrink-0 border-t border-border pt-1">
                <button
                  type="button"
                  onClick={() => {
                    setOpen(false)
                    footerAction.onClick()
                  }}
                  className="flex h-8 w-full items-center rounded-md px-2.5 text-[12.5px] font-medium text-[var(--primary-text)] hover:bg-muted"
                >
                  {footerAction.label}
                </button>
              </div>
            )}
          </PopoverPrimitive.Content>
        </PopoverPrimitive.Portal>
      </PopoverPrimitive.Root>
    )
  },
)
ShSelect.displayName = 'ShSelect'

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
        <DialogPrimitive.Overlay className="anim-overlay fixed inset-0 z-[100] bg-foreground/20 backdrop-blur-[2px] dark:bg-black/55" />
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
