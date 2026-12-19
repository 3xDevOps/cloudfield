import { Collapsible as CollapsiblePrimitive } from 'radix-ui'
import type * as React from 'react'
import { ChevronRight } from '@/components/icons'
import { chevronTurn, cn, focusRing } from '@/lib/utils'

export function Collapsible({
  ...props
}: React.ComponentProps<typeof CollapsiblePrimitive.Root>) {
  return <CollapsiblePrimitive.Root data-slot="collapsible" {...props} />
}

/** Draws its own disclosure marker: without one the caption reads as a heading, not a control. */
export function CollapsibleTrigger({
  className,
  children,
  ...props
}: React.ComponentProps<typeof CollapsiblePrimitive.Trigger>) {
  return (
    <CollapsiblePrimitive.Trigger
      data-slot="collapsible-trigger"
      className={cn(
        focusRing,
        'flex min-h-7 w-full cursor-pointer items-center gap-1 rounded-control px-1 text-left text-ui hover:bg-hover coarse:min-h-11 [&[data-state=open]>svg]:rotate-90',
        className,
      )}
      {...props}
    >
      <ChevronRight className={cn('size-3 shrink-0 text-muted', chevronTurn)} />
      {children}
    </CollapsiblePrimitive.Trigger>
  )
}

/** Glides open and shut; Radix still unmounts the body once the closing glide ends. */
export function CollapsibleContent({
  className,
  ...props
}: React.ComponentProps<typeof CollapsiblePrimitive.Content>) {
  return (
    <CollapsiblePrimitive.Content
      data-slot="collapsible-content"
      className={cn(
        // motion-safe: a state selector outranks motion-reduce:animate-none.
        'motion-safe:data-[state=closed]:animate-collapsible-up motion-safe:data-[state=open]:animate-collapsible-down',
        className,
      )}
      {...props}
    />
  )
}

/** The closed "How it works" fold under a help line: how a setting behaves, what it covers, its edge cases. */
export function HowItWorks({ children }: { children: React.ReactNode }) {
  return (
    <Collapsible className="flex min-w-0 flex-col">
      <CollapsibleTrigger className="-ml-1 min-h-6 w-auto self-start pr-1.5 text-ui-sm text-muted hover:text-text">How it works</CollapsibleTrigger>
      <CollapsibleContent className="overflow-hidden">
        <div className="flex min-w-0 flex-col gap-1 pt-1.5 text-ui-sm text-muted">{children}</div>
      </CollapsibleContent>
    </Collapsible>
  )
}
