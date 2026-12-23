import { Select as SelectPrimitive } from 'radix-ui'
import type * as React from 'react'
import { Check, ChevronDown, ChevronUp } from '@/components/icons'
import { cn, field, focusRing, pill, surface } from '@/lib/utils'

export function Select({
  onValueChange,
  ...props
}: React.ComponentProps<typeof SelectPrimitive.Root>) {
  return (
    <SelectPrimitive.Root
      data-slot="select"
      // Radix's hidden native select reports '' when a value and its option
      // arrive in the same render. No item has an empty value, so drop it.
      onValueChange={(value) => {
        if (value) onValueChange?.(value)
      }}
      {...props}
    />
  )
}

export function SelectValue({
  ...props
}: React.ComponentProps<typeof SelectPrimitive.Value>) {
  return <SelectPrimitive.Value data-slot="select-value" {...props} />
}

/**
 * `look="pill"` draws the trigger as a ghost pill in a composer's tools row, sized to its value. `look="quiet"` is for a
 * value in a table cell: no field fill or edge until the pointer is on it or its list is open. `fold` is a container
 * query, such as `@max-[20em]/line:sr-only`, that hides the chevron; give a span around the value the same, and the
 * pill keeps its mark.
 */
export function SelectTrigger({
  className,
  children,
  look = 'field',
  fold,
  ...props
}: React.ComponentProps<typeof SelectPrimitive.Trigger> & { look?: 'field' | 'pill' | 'quiet'; fold?: string }) {
  return (
    <SelectPrimitive.Trigger
      data-slot="select-trigger"
      className={cn(
        look === 'pill' ? pill : cn(field, 'flex justify-between gap-2 data-[state=open]:shadow-field-focus'),
        focusRing,
        'items-center text-left',
        '[&>span]:min-w-0 [&>span]:flex-1 [&>span]:truncate data-[placeholder]:text-icon-faint',
        look === 'quiet' && 'h-7 bg-transparent px-2 shadow-none hover:bg-hover hover:shadow-none data-[state=open]:bg-hover data-[state=open]:shadow-none',
        className,
      )}
      {...props}
    >
      {children}
      <SelectPrimitive.Icon asChild>
        <ChevronDown className={cn('shrink-0 text-icon-faint', look === 'pill' ? 'size-3' : 'size-3.5', fold)} />
      </SelectPrimitive.Icon>
    </SelectPrimitive.Trigger>
  )
}

/** Radix hides the viewport's scrollbar, so these chevrons are the only sign of more items. */
function SelectScrollButton({
  direction,
  ...props
}: { direction: 'up' | 'down' } & React.ComponentProps<
  typeof SelectPrimitive.ScrollUpButton
>) {
  const Button =
    direction === 'up'
      ? SelectPrimitive.ScrollUpButton
      : SelectPrimitive.ScrollDownButton
  const Icon = direction === 'up' ? ChevronUp : ChevronDown
  return (
    <Button className="flex h-6 cursor-default items-center justify-center text-icon-faint coarse:h-11" {...props}>
      <Icon className="size-3.5" />
    </Button>
  )
}

export function SelectContent({
  className,
  children,
  sideOffset = 6,
  ...props
}: React.ComponentProps<typeof SelectPrimitive.Content>) {
  return (
    <SelectPrimitive.Portal>
      <SelectPrimitive.Content
        data-slot="select-content"
        position="popper"
        sideOffset={sideOffset}
        collisionPadding={8}
        className={cn(
          surface,
          'relative z-50 max-h-[min(320px,var(--radix-select-content-available-height,100dvh),calc(100dvh-16px))] min-w-(--radix-select-trigger-width) origin-(--radix-select-content-transform-origin) animate-overlay-in overflow-hidden outline-none motion-reduce:animate-none',
          className,
        )}
        {...props}
      >
        <SelectScrollButton direction="up" />
        <SelectPrimitive.Viewport className="w-full p-1">
          {children}
        </SelectPrimitive.Viewport>
        <SelectScrollButton direction="down" />
      </SelectPrimitive.Content>
    </SelectPrimitive.Portal>
  )
}

export function SelectSeparator({ className, ...props }: React.ComponentProps<typeof SelectPrimitive.Separator>) {
  return <SelectPrimitive.Separator data-slot="select-separator" className={cn('-mx-1 my-1 h-px bg-seam', className)} {...props} />
}

export function SelectItem({
  className,
  children,
  detail,
  description,
  ...props
}: React.ComponentProps<typeof SelectPrimitive.Item> & { detail?: React.ReactNode; description?: React.ReactNode }) {
  return (
    <SelectPrimitive.Item
      data-slot="select-item"
      className={cn(
        'relative flex h-(--menu-item-height) cursor-default items-center gap-2.25 rounded-control pr-8 pl-2.25 text-ui text-muted outline-none select-none coarse:h-11',
        'data-[highlighted]:bg-hover data-[highlighted]:text-text data-[state=checked]:text-text data-[disabled]:pointer-events-none data-[disabled]:text-icon-faint',
        description !== undefined && 'h-auto min-h-11.5 py-1.5 coarse:h-auto coarse:min-h-11.5',
        className,
      )}
      {...props}
    >
      {description === undefined ? (
        <SelectPrimitive.ItemText>{children}</SelectPrimitive.ItemText>
      ) : (
        <span className="flex min-w-0 flex-col">
          <SelectPrimitive.ItemText>{children}</SelectPrimitive.ItemText>
          <span className="text-ui-sm text-muted">{description}</span>
        </span>
      )}
      {detail !== undefined && <span className="ml-auto text-ui-sm text-muted">{detail}</span>}
      <SelectPrimitive.ItemIndicator className="absolute right-2.25 flex items-center">
        <Check className="size-3.5 text-text" />
      </SelectPrimitive.ItemIndicator>
    </SelectPrimitive.Item>
  )
}
