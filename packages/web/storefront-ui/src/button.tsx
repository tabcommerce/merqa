import { Slot } from '@radix-ui/react-slot'
import { Children, useContext, type ComponentProps, type ReactNode } from 'react'

import { cn } from './cn'
import { Tooltip, TooltipTriggerContext } from './tooltip'
import { word } from './words'

export type ButtonProps = ComponentProps<'button'> & {
  variant?: 'primary' | 'secondary' | 'tertiary' | 'plain'
  size?: 'micro' | 'medium' | 'large'
  critical?: boolean
  fullWidth?: boolean
  /** Draws the one child (a link) as the button. */
  asChild?: boolean
  icon?: ReactNode
  loading?: boolean
}

const variants = { primary: 'loom-Button--variantPrimary', secondary: 'loom-Button--variantSecondary', tertiary: 'loom-Button--variantTertiary', plain: 'loom-Button--variantPlain' }
const sizes = { micro: 'loom-Button--sizeMicro', medium: 'loom-Button--sizeMedium', large: 'loom-Button--sizeLarge' }

const spinner = (
  <svg viewBox="0 0 20 20" focusable="false" aria-hidden="true">
    <path d="M10 3.5a6.5 6.5 0 1 0 6.5 6.5" />
  </svg>
)

/** An icon-only button with an aria-label shows that label in a tooltip. */
export function Button({ asChild = false, children, className, critical, disabled, fullWidth, icon, loading, size = 'medium', type = 'button', variant = 'secondary', ...props }: ButtonProps) {
  const insideTooltip = useContext(TooltipTriggerContext)
  const isDisabled = disabled || loading
  const iconOnly = Children.count(children) === 0 && Boolean(icon)
  const label = !asChild && typeof children === 'string' ? children : undefined
  // Loading keeps a text label readable: it dims and shimmers in place, and only
  // a button with nothing to shimmer swaps its contents for a centred spinner.
  const inPlace = Boolean(loading && label)
  const classes = cn(
    'loom-Button loom-Button--pressable',
    variants[variant],
    critical && 'loom-Button--toneCritical',
    sizes[size],
    'loom-Button--textAlignCenter',
    fullWidth && 'loom-Button--fullWidth',
    iconOnly && 'loom-Button--iconOnly',
    isDisabled && 'loom-Button--disabled',
    loading && 'loom-Button--loading',
    loading && (inPlace ? 'loom-Button--loadingInPlace' : 'loom-Button--loadingCentered'),
    className,
  )
  const state = { 'data-disabled': isDisabled ? '' : undefined, 'aria-busy': loading || undefined, className: classes }

  if (asChild) return <Slot aria-disabled={isDisabled ? true : undefined} {...state} {...(props as ComponentProps<typeof Slot>)}>{children}</Slot>

  const button = (
    <button type={type} disabled={isDisabled} {...state} {...props}>
      {loading ? (
        <span className={cn('loom-Button__Spinner', inPlace && 'loom-Button__Spinner--announceOnly')} role="status" aria-live="polite">
          <span className="loom-Button__SpinnerLabel">{word('spinner.loading')}</span>
          {inPlace ? null : spinner}
        </span>
      ) : null}
      {icon ? (
        <span className={cn('loom-Button__Icon', inPlace && 'loom-Button__Icon--spinner')} aria-hidden="true">
          {inPlace ? spinner : icon}
        </span>
      ) : null}
      {label !== undefined ? <span className="loom-Button__Text" data-text={inPlace ? label : undefined}>{label}</span> : children}
    </button>
  )
  return iconOnly && props['aria-label'] && !insideTooltip ? <Tooltip content={props['aria-label']}>{button}</Tooltip> : button
}
