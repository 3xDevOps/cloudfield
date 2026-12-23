import { Tooltip as TooltipPrimitive } from 'radix-ui'
import * as React from 'react'
import { flushSync } from 'react-dom'

// Radix opens a tooltip on any focus; only a focus that a navigation key just caused shows one, so a
// dialog that opens on its own and focuses a control does not.
const navigationKeys = new Set(['Tab', 'ArrowUp', 'ArrowDown', 'ArrowLeft', 'ArrowRight', 'Home', 'End'])
let navigating = false
document.addEventListener(
  'keydown',
  (event) => {
    navigating = navigationKeys.has(event.key)
    // Two turns: Radix's roving focus, as in a tab list, moves focus in a timeout of its own.
    if (navigating) setTimeout(() => setTimeout(() => (navigating = false)))
  },
  true,
)
document.addEventListener('pointerdown', () => (navigating = false), true)

// Only the top Radix layer hears Escape. Closing the tooltip synchronously first lets one Escape also
// close the dialog under it; a closing tooltip must not animate, or Radix keeps it mounted on top.
// Marking the key handled afterwards keeps a shell Escape binding from firing too.
const openTooltips = new Set<() => void>()
window.addEventListener(
  'keydown',
  (event) => {
    if (event.key !== 'Escape' || openTooltips.size === 0) return
    flushSync(() => {
      for (const close of openTooltips) close()
    })
    document.addEventListener('keydown', (later) => later === event && event.preventDefault(), {
      capture: true,
      once: true,
    })
  },
  true,
)

// A hover opens after `openDelay`, unless another tooltip closed within
// `warmWindow`: running the pointer along a toolbar then shows each at once.
const openDelay = 250
const warmWindow = 300
let warmUntil = 0

export function Tooltip({
  content,
  side = 'top',
  disabled = false,
  shows,
  children,
}: {
  content: React.ReactNode
  side?: React.ComponentProps<typeof TooltipPrimitive.Content>['side']
  disabled?: boolean
  /** Asked as the tooltip would open: it opens only if this says so. */
  shows?: () => boolean
  children: React.ReactElement
}) {
  const [open, setOpen] = React.useState(false)
  // Empty content shows nothing, which hides a tooltip without the remount that disabling causes.
  const shown = open && Boolean(content)
  const pending = React.useRef<ReturnType<typeof setTimeout>>(undefined)
  const cancel = () => clearTimeout(pending.current)
  React.useEffect(() => cancel, [])
  React.useEffect(() => {
    if (!shown) return
    const close = () => setOpen(false)
    openTooltips.add(close)
    return () => {
      openTooltips.delete(close)
      warmUntil = performance.now() + warmWindow
    }
  }, [shown])

  // Refuses Radix's open on a focus no navigation key brought. Marking the event instead stops every Radix handler above
  // the trigger too, such as a radio group's move to its chosen item on Tab.
  const quiet = React.useRef(false)
  const request = (next: boolean) => {
    cancel()
    if (next && (quiet.current || (shows && !shows()))) return
    // A focus Radix lets through came from a navigation key; it shows at once.
    if (!next || navigating || performance.now() < warmUntil) setOpen(next)
    else pending.current = setTimeout(() => setOpen(true), openDelay)
  }

  if (disabled) return children
  return (
    <TooltipPrimitive.Provider delayDuration={0}>
      <TooltipPrimitive.Root open={shown} onOpenChange={request}>
        <TooltipPrimitive.Trigger
          asChild
          onFocus={() => {
            quiet.current = !navigating
            queueMicrotask(() => (quiet.current = false))
          }}
          onBlur={cancel}
          onPointerLeave={cancel}
          onPointerDown={cancel}
        >
          {children}
        </TooltipPrimitive.Trigger>
        <TooltipPrimitive.Portal>
          <TooltipPrimitive.Content
            data-slot="tooltip"
            side={side}
            sideOffset={6}
            collisionPadding={8}
            className="z-50 max-w-xs origin-(--radix-tooltip-content-transform-origin) animate-overlay-in rounded-thumb border border-transparent bg-raised px-2 py-1 text-ui-sm font-medium whitespace-pre-line text-text shadow-overlay data-[state=closed]:animate-none motion-reduce:animate-none"
          >
            {content}
          </TooltipPrimitive.Content>
        </TooltipPrimitive.Portal>
      </TooltipPrimitive.Root>
    </TooltipPrimitive.Provider>
  )
}
