import { DropdownMenu as MenuPrimitive } from 'radix-ui'
import * as React from 'react'
import { Check, ChevronRight } from '@/components/icons'
import { Kbd } from '@/components/ui/kbd'
import { useIsMobile } from '@/lib/breakpoints'
import { cn, surface } from '@/lib/utils'

export function Menu(props: React.ComponentProps<typeof MenuPrimitive.Root>) {
  return <MenuPrimitive.Root data-slot="menu" {...props} />
}

export function MenuTrigger(props: React.ComponentProps<typeof MenuPrimitive.Trigger>) {
  return <MenuPrimitive.Trigger data-slot="menu-trigger" {...props} />
}

const sheetAbove = 6

// Radix puts `outline: none` inline on a menu, so the surface's forced-colours edge needs `!` to show.
const forcedEdge = 'forced-colors:outline-1! forced-colors:outline-solid!'

export function MenuContent({
  className,
  sideOffset = 6,
  children,
  ...props
}: React.ComponentProps<typeof MenuPrimitive.Content>) {
  const [items, setItems] = React.useState(0)
  const countItems = React.useCallback((node: HTMLDivElement | null) => {
    if (node) setItems(node.querySelectorAll('[role^="menuitem"]').length)
  }, [])
  const sheet = useIsMobile() && items > sheetAbove
  return (
    <>
      {/* Radix's portal takes exactly one child. */}
      {sheet && (
        <MenuPrimitive.Portal>
          <div aria-hidden className="fixed inset-0 z-50 animate-scrim-in bg-scrim motion-reduce:animate-none" />
        </MenuPrimitive.Portal>
      )}
      <MenuPrimitive.Portal>
        <MenuPrimitive.Content
          ref={countItems}
          data-slot="menu-content"
          data-sheet={sheet || undefined}
          sideOffset={sideOffset}
          collisionPadding={8}
          className={cn(
            surface,
            forcedEdge,
            'z-50 min-w-45 overflow-x-hidden overflow-y-auto p-1 outline-none motion-reduce:animate-none',
            sheet
              // The scrim's portal mounts once the items are counted, after this one, so the sheet sits a layer above it.
              ? 'z-[51] max-h-[calc(100dvh-52px)] w-screen rounded-t-dialog rounded-b-none pb-[calc(0.25rem+env(safe-area-inset-bottom))] shadow-dialog animate-sheet-up'
              : 'max-h-[min(480px,var(--radix-dropdown-menu-content-available-height))] max-w-(--radix-dropdown-menu-content-available-width) origin-(--radix-dropdown-menu-content-transform-origin) animate-overlay-in',
            className,
          )}
          {...props}
        >
          {children}
        </MenuPrimitive.Content>
      </MenuPrimitive.Portal>
    </>
  )
}

// The highlight follows the pointer and the keys at once: a menu never fades or glides it.
const itemClass = cn(
  'relative flex h-(--menu-item-height) cursor-default items-center gap-2.25 rounded-control px-2.25 text-ui text-muted outline-none select-none coarse:h-11',
  'data-[highlighted]:bg-hover data-[highlighted]:text-text data-[highlighted]:[&_svg:not([class*="text-"])]:text-text',
  // Forced colours repaint the fill, so an outline marks the item Enter picks.
  'forced-colors:data-[highlighted]:outline-2 forced-colors:data-[highlighted]:-outline-offset-2 forced-colors:data-[highlighted]:outline-solid',
  'data-[disabled]:pointer-events-none data-[disabled]:text-icon-faint data-[disabled]:[&_svg]:opacity-50',
  '[&_svg]:pointer-events-none [&_svg]:shrink-0 [&_svg:not([class*="size-"])]:size-3.75 [&_svg:not([class*="text-"])]:text-icon-faint',
)

const dangerClass = cn(
  'text-state-failed [&_svg:not([class*="text-"])]:text-state-failed',
  'data-[highlighted]:bg-state-failed-soft data-[highlighted]:text-state-failed data-[highlighted]:[&_svg:not([class*="text-"])]:text-state-failed',
)

const describedClass = 'h-auto min-h-11.5 py-1.5 coarse:h-auto coarse:min-h-11.5'

/** A check item's mark sits at the right end; the room for it stays when it is off, so labels keep one edge. */
const checkedClass = 'pr-8 data-[state=checked]:text-text'

function ItemCheck() {
  return (
    <MenuPrimitive.ItemIndicator className="absolute right-2.25 flex items-center">
      <Check className="size-3.5 text-text" />
    </MenuPrimitive.ItemIndicator>
  )
}

function Described({ children, description }: { children: React.ReactNode; description: React.ReactNode }) {
  return (
    <span className="flex min-w-0 flex-col whitespace-normal [overflow-wrap:anywhere]">
      <span>{children}</span>
      {description != null && <span className="text-ui-sm text-muted">{description}</span>}
    </span>
  )
}

export function MenuItem({
  className,
  tone,
  description,
  icon,
  children,
  ...props
}: React.ComponentProps<typeof MenuPrimitive.Item> & { tone?: 'danger'; description?: React.ReactNode; icon?: React.ReactNode }) {
  return (
    <MenuPrimitive.Item
      data-slot="menu-item"
      className={cn(itemClass, tone === 'danger' && dangerClass, description !== undefined && describedClass, className)}
      {...props}
    >
      {icon}
      {description === undefined ? children : <Described description={description}>{children}</Described>}
    </MenuPrimitive.Item>
  )
}

/** An item's key at its end. Touch has no keyboard to press it on. */
export function MenuShortcut({ children }: { children: string }) {
  return <Kbd className="ml-auto coarse:hidden">{children}</Kbd>
}

export function MenuCheckboxItem({
  className,
  children,
  ...props
}: React.ComponentProps<typeof MenuPrimitive.CheckboxItem>) {
  return (
    <MenuPrimitive.CheckboxItem data-slot="menu-checkbox-item" className={cn(itemClass, checkedClass, className)} {...props}>
      {children}
      <ItemCheck />
    </MenuPrimitive.CheckboxItem>
  )
}

export function MenuLabel({ className, ...props }: React.ComponentProps<typeof MenuPrimitive.Label>) {
  return (
    <MenuPrimitive.Label
      data-slot="menu-label"
      className={cn('px-2.25 pt-2 pb-1 text-eyebrow text-muted', className)}
      {...props}
    />
  )
}

export function MenuSeparator({ className, ...props }: React.ComponentProps<typeof MenuPrimitive.Separator>) {
  return (
    <MenuPrimitive.Separator data-slot="menu-separator" className={cn('my-1 h-px bg-seam', className)} {...props} />
  )
}

export function MenuRadioGroup(props: React.ComponentProps<typeof MenuPrimitive.RadioGroup>) {
  return <MenuPrimitive.RadioGroup data-slot="menu-radio-group" {...props} />
}

export function MenuRadioItem({
  className,
  children,
  description,
  icon,
  ...props
}: React.ComponentProps<typeof MenuPrimitive.RadioItem> & { description?: React.ReactNode; icon?: React.ReactNode }) {
  return (
    <MenuPrimitive.RadioItem
      data-slot="menu-radio-item"
      className={cn(itemClass, checkedClass, description !== undefined && describedClass, className)}
      {...props}
    >
      {icon}
      {description === undefined ? children : <Described description={description}>{children}</Described>}
      <ItemCheck />
    </MenuPrimitive.RadioItem>
  )
}

export function MenuSub(props: React.ComponentProps<typeof MenuPrimitive.Sub>) {
  return <MenuPrimitive.Sub data-slot="menu-sub" {...props} />
}

export function MenuSubTrigger({
  className,
  children,
  ...props
}: React.ComponentProps<typeof MenuPrimitive.SubTrigger>) {
  return (
    <MenuPrimitive.SubTrigger
      data-slot="menu-sub-trigger"
      className={cn(itemClass, 'data-[state=open]:bg-hover data-[state=open]:text-text', className)}
      {...props}
    >
      {children}
      <ChevronRight className="ml-auto size-3.25" />
    </MenuPrimitive.SubTrigger>
  )
}

export function MenuSubContent({ className, ...props }: React.ComponentProps<typeof MenuPrimitive.SubContent>) {
  return (
    <MenuPrimitive.Portal>
      <MenuPrimitive.SubContent
        data-slot="menu-sub-content"
        // From the trigger's edge, which sits inside the menu's 4px padding.
        sideOffset={9}
        collisionPadding={8}
        className={cn(surface, forcedEdge, 'z-50 min-w-45 origin-(--radix-dropdown-menu-content-transform-origin) p-1 outline-none animate-overlay-in motion-reduce:animate-none', className)}
        {...props}
      />
    </MenuPrimitive.Portal>
  )
}
