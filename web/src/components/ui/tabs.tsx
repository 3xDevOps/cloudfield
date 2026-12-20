import { Tabs as TabsPrimitive } from 'radix-ui'
import * as React from 'react'
import { segmented } from '@/components/ui/radio-pills'
import { SlidingIndicator } from '@/components/ui/sliding-indicator'
import { cn, focusRingInset } from '@/lib/utils'

// Radix keeps the active value to itself; the list's indicator needs it.
const ActiveTab = React.createContext<string | undefined>(undefined)
const Look = React.createContext<'underline' | 'segmented'>('underline')

const underlineTab = cn(
  focusRingInset,
  'relative inline-flex h-full shrink-0 items-center gap-1.5 border-b-2 border-transparent px-0.5 text-ui font-medium whitespace-nowrap text-muted transition-[color,scale] motion-reduce:transition-none',
  'hover:text-text aria-selected:text-text disabled:pointer-events-none disabled:opacity-muted pointer-fine:active:scale-press [&_svg]:size-3.5 [&_svg]:shrink-0',
)

export function Tabs({
  activationMode = 'manual',
  value,
  defaultValue,
  onValueChange,
  ...props
}: React.ComponentProps<typeof TabsPrimitive.Root>) {
  const [chosen, setChosen] = React.useState(defaultValue)
  return (
    <ActiveTab.Provider value={value ?? chosen}>
      <TabsPrimitive.Root
        data-slot="tabs"
        activationMode={activationMode}
        value={value}
        defaultValue={defaultValue}
        onValueChange={(next) => {
          setChosen(next)
          onValueChange?.(next)
        }}
        {...props}
      />
    </ActiveTab.Provider>
  )
}

/** `underline` switches the views of a panel's body; its container draws the `--seam` line under it. `segmented` is a view switch in a card or column head. */
export function TabsList({
  look = 'underline',
  className,
  children,
  ...props
}: React.ComponentProps<typeof TabsPrimitive.List> & { look?: 'underline' | 'segmented' }) {
  const active = React.useContext(ActiveTab)
  return (
    <TabsPrimitive.List
      data-slot="tabs-list"
      data-look={look}
      className={cn('group/tabs', look === 'underline' ? 'relative flex h-8.5 min-w-0 items-center gap-5 coarse:h-11' : segmented.track, className)}
      {...props}
    >
      <SlidingIndicator
        activeKey={active}
        className={look === 'underline' ? 'after:absolute after:inset-x-0 after:bottom-0 after:h-0.5 after:rounded-xs after:bg-text' : segmented.thumb}
      />
      <Look.Provider value={look}>{children}</Look.Provider>
    </TabsPrimitive.List>
  )
}

export function TabsTrigger({ className, value, ...props }: React.ComponentProps<typeof TabsPrimitive.Trigger>) {
  const look = React.useContext(Look)
  return (
    <TabsPrimitive.Trigger
      data-slot="tabs-trigger"
      data-indicator-key={value}
      value={value}
      className={cn(look === 'segmented' ? segmented.item : underlineTab, className)}
      {...props}
    />
  )
}

export function TabsContent({ className, ...props }: React.ComponentProps<typeof TabsPrimitive.Content>) {
  return <TabsPrimitive.Content data-slot="tabs-content" className={cn('min-h-0 outline-none', className)} {...props} />
}
