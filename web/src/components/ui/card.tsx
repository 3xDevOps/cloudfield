import type * as React from 'react'
import { cn } from '@/lib/utils'

/** `selected` while the card's own popover or preview is open. The transparent border is its edge in forced colours. */
export function Card({
  selected = false,
  className,
  ...props
}: React.ComponentProps<'article'> & { selected?: boolean }) {
  return (
    <article
      data-slot="card"
      data-selected={selected || undefined}
      className={cn(
        'group/card relative flex min-w-0 flex-col gap-1 rounded-card border border-transparent px-3.5 py-3 shadow-card transition-[background-color,box-shadow] motion-reduce:transition-none hover:shadow-card-hover',
        selected ? 'bg-selection' : 'bg-canvas',
        className,
      )}
      {...props}
    />
  )
}

// The button's overlay spans the card, so a click anywhere opens it; controls
// inside the card sit above the overlay with `CardControls`.
export function CardTitle({
  children,
  onOpen,
  label,
  className,
}: {
  children: React.ReactNode
  onOpen: () => void
  label?: string
  className?: string
}) {
  return (
    <h3 className={cn('min-w-0 text-ui font-medium text-text', className)}>
      <button
        type="button"
        data-card-open
        aria-label={label}
        onClick={onOpen}
        className={cn('line-clamp-2 cursor-pointer text-left wrap-anywhere outline-none [unicode-bidi:plaintext] after:absolute after:inset-0 after:rounded-card focus-visible:after:outline-2 focus-visible:after:-outline-offset-1 focus-visible:after:outline-focus', className)}
      >
        {children}
      </button>
    </h3>
  )
}

export function CardControls({ className, ...props }: React.ComponentProps<'span'>) {
  return <span data-slot="card-controls" className={cn('relative z-10 flex min-w-0 items-center gap-1.5', className)} {...props} />
}

/**
 * On a fact that gives way first, such as a card's state badge: it counts as its 40px least when the line is laid out
 * and grows back to its full words only into room left over, so its words truncate before another fact moves.
 * On a card that names its machine, the machine's name gives way instead and the state keeps its words.
 */
export const givesWay = 'min-w-10 max-w-max shrink grow basis-10'

/**
 * A card's footer. `controls`, the avatar and the action, keep their size at the trailing end of its first line;
 * `facts` take the room left and give way before them, flowing as peers onto a second line only where a narrow
 * column leaves no other room. It is a container (`card-foot`), so a fact can drop its words by the footer's width.
 */
export function CardFooter({ facts, controls, title, className }: { facts: React.ReactNode; controls?: React.ReactNode; title?: string; className?: string }) {
  return (
    <div data-slot="card-footer" className={cn('@container/card-foot flex min-w-0 items-start gap-2 text-ui-sm text-icon-faint', className)}>
      {/* The 4px above and below centre a single line of facts on the 26px action. */}
      <div data-flow title={title} className="flex min-w-0 flex-1 flex-wrap items-center gap-x-2 gap-y-1 py-1 tabular-nums">{facts}</div>
      <div className="flex shrink-0 items-center gap-2 empty:hidden">{controls}</div>
    </div>
  )
}
