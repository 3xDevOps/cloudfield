import { cva } from 'class-variance-authority'
import * as React from 'react'
import { Kbd } from '@/components/ui/kbd'
import { Spinner } from '@/components/ui/spinner'
import { Tooltip } from '@/components/ui/tooltip'
import { cn, focusRing } from '@/lib/utils'

// The press scale runs on its own curve, and settles back quicker than it went in.
const controlMotion =
  '[--press-duration:var(--duration-release)] active:[--press-duration:var(--duration-press)] [transition:color_var(--duration-hover)_var(--ease-hover),background-color_var(--duration-hover)_var(--ease-hover),border-color_var(--duration-hover)_var(--ease-hover),box-shadow_var(--duration-hover)_var(--ease-hover),opacity_var(--duration-hover)_var(--ease-hover),scale_var(--press-duration)_var(--ease-press)] motion-reduce:transition-none'

// The pseudo-element grows the click target 2px past the painted square, so neighbours 2px apart (gap-0.5) never overlap.
const hitbox = 'relative after:absolute after:-inset-0.5'

export const coarseTarget = 'coarse:after:absolute coarse:after:inset-x-0 coarse:after:top-1/2 coarse:after:h-11 coarse:after:-translate-y-1/2'

const buttonVariants = cva(
  // An `aria-disabled` control stays focusable and keeps its pointer, so each
  // variant suppresses hover and pressed-state paints without removing it.
  `inline-flex shrink-0 items-center justify-center whitespace-nowrap rounded-control text-ui font-medium [-webkit-app-region:no-drag] ${controlMotion} ${focusRing} disabled:pointer-events-none disabled:cursor-not-allowed disabled:opacity-muted aria-disabled:not-aria-busy:cursor-not-allowed aria-disabled:not-aria-busy:opacity-muted aria-busy:cursor-progress [&_svg]:pointer-events-none [&_svg]:shrink-0 [&_svg:not([class*='size-'])]:size-3.5`,
  {
    variants: {
      variant: {
        // One main action per view: in a session tile that is not the focused one it is drawn as `secondary`.
        // A keycap on it takes the button's text colour, so the cap's edge still shows.
        primary: `bg-action text-on-accent forced-colors:outline-1 forced-colors:outline-solid hover:not-aria-disabled:bg-action-hover active:not-aria-disabled:bg-action-pressed [&_[data-slot=kbd]]:bg-transparent [&_[data-slot=kbd]]:text-current in-data-tile-rest:border in-data-tile-rest:border-transparent in-data-tile-rest:bg-soft in-data-tile-rest:text-text in-data-tile-rest:shadow-button in-data-tile-rest:hover:not-aria-disabled:bg-hover`,
        secondary: 'border border-transparent bg-soft text-text shadow-button hover:not-aria-disabled:bg-hover',
        ghost: 'text-muted hover:not-aria-disabled:bg-hover hover:not-aria-disabled:text-text',
        danger: 'bg-state-failed-soft text-state-failed forced-colors:outline-1 forced-colors:outline-solid hover:not-aria-disabled:bg-state-failed/(--tone-ring)',
        link: `relative rounded-chip text-accent underline-offset-3 hover:not-aria-disabled:underline ${coarseTarget}`,
        quiet: `relative rounded-chip text-muted underline-offset-3 hover:not-aria-disabled:text-text hover:not-aria-disabled:underline ${coarseTarget}`,
      },
      size: {
        lg: "h-9.25 gap-2 px-3.5 coarse:h-11 [&_svg:not([class*='size-'])]:size-4",
        md: 'h-8 gap-2 px-3 coarse:h-11',
        sm: 'h-7 gap-1.5 px-2.25 coarse:h-11 coarse:px-3',
        card: 'h-6.5 gap-1.5 px-2.25 coarse:h-11 coarse:px-3',
        header: 'h-6 gap-1.5 rounded-control-sm px-2 coarse:h-11 coarse:px-3',
        icon: `${hitbox} size-7 coarse:size-11 [&_svg:not([class*='size-'])]:size-3.75`,
        'icon-sm': `${hitbox} size-6 rounded-control-sm coarse:size-11`,
      },
    },
    compoundVariants: [
      { variant: ['link', 'quiet'], className: 'h-auto gap-1 px-0 coarse:h-auto coarse:px-0' },
      { variant: ['link', 'quiet'], size: 'sm', className: 'text-ui-sm' },
      // Only a fine pointer presses in: a finger covers the control it taps, so touch darkens it instead.
      { variant: ['primary', 'secondary', 'ghost', 'danger'], className: 'pointer-fine:active:not-aria-disabled:scale-press coarse:active:not-aria-disabled:brightness-[0.96]' },
      { variant: 'ghost', size: ['lg', 'md', 'sm', 'card', 'header'], className: "[&>svg:not([class*='text-'])]:text-icon-faint hover:not-aria-disabled:[&>svg:not([class*='text-'])]:text-current aria-pressed:[&>svg:not([class*='text-'])]:text-current" },
      { variant: ['secondary', 'ghost'], size: ['icon', 'icon-sm'], className: 'text-muted hover:not-aria-disabled:text-text aria-[current=page]:bg-chosen aria-[current=page]:hover:not-aria-disabled:bg-chosen aria-[current=page]:text-text aria-[current=page]:shadow-chosen' },
      { variant: ['secondary', 'ghost'], className: 'aria-pressed:bg-chosen aria-pressed:hover:not-aria-disabled:bg-chosen aria-pressed:text-text aria-pressed:shadow-chosen' },
    ],
    defaultVariants: { variant: 'primary', size: 'md' },
  },
)

type Variant = 'primary' | 'secondary' | 'ghost' | 'danger' | 'link' | 'quiet'

export type ButtonProps = React.ComponentProps<'button'> & {
  variant?: Variant
  hint?: React.ReactNode
  /** Keeps the label, the look and the width; a spinner takes the leading icon's place, and the button reads as unavailable and ignores clicks. */
  busy?: boolean
  /**
   * A container query that hides the words, such as `@max-[34rem]/finish:sr-only`: the button keeps its icon, and its
   * words stay its name and become its tooltip while they are hidden.
   */
  fold?: string
} & ({ size?: 'lg' | 'md' | 'sm' | 'card' | 'header'; label?: undefined } | { size: 'icon' | 'icon-sm'; label: string })

export function Button({ className, variant, size, label, hint, busy, fold, onClick, children, 'aria-disabled': ariaDisabled, ...props }: ButtonProps) {
  const words = React.useRef<HTMLSpanElement>(null)
  const said = fold ? (props['aria-label'] ?? React.Children.toArray(children).filter((child) => typeof child === 'string').join(' ')) : ''
  const shown = fold ? React.Children.map(children, (child) => (typeof child === 'string' ? <span ref={words} className={fold}>{child}</span> : child)) : children
  const button = (
    <button
      data-slot="button"
      aria-label={label}
      aria-busy={busy || undefined}
      aria-disabled={busy || ariaDisabled}
      className={cn(buttonVariants({ variant, size }), className)}
      onClick={(event) => (busy ? event.preventDefault() : onClick?.(event))}
      {...props}
    >
      {busy ? <Busy>{shown}</Busy> : shown}
    </button>
  )
  const tip = hint ?? label ?? said
  // An sr-only span is 1px wide: the words are folded away, so the tooltip says them.
  const folded = fold && !hint && !label ? () => (words.current?.getBoundingClientRect().width ?? 0) <= 1 : undefined
  return tip ? <Tooltip content={tip} shows={folded}>{button}</Tooltip> : button
}

// A leading element with no children of its own (an icon, a logo, a mark) gives its place to the spinner; without one,
// a trailing keycap does, and keeps its width under it.
function Busy({ children }: { children: React.ReactNode }) {
  const parts = React.Children.toArray(children)
  const [first] = parts
  const last = parts.at(-1)
  const spinner = <Spinner className="text-current" />
  if (React.isValidElement<{ children?: unknown }>(first) && first.props.children === undefined) return <>{spinner}{parts.slice(1)}</>
  if (parts.length > 1 && React.isValidElement(last) && last.type === Kbd) {
    return <>{parts.slice(0, -1)}<span className="grid place-items-center *:[grid-area:1/1]"><span className="invisible">{last}</span>{spinner}</span></>
  }
  return <>{spinner}{parts}</>
}

export { buttonVariants }
