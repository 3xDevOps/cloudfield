import { createContext, useCallback, useContext, useState, type ComponentProps, type PointerEvent, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { cn, focusRingInset } from '@/lib/utils'

/** Where a tool's toolbar goes when its frame's head holds it, and how a press on its empty space drags the frame. */
type Slot = { node: HTMLElement; grab?: (event: PointerEvent<HTMLElement>) => void }
const HeadSlot = createContext<Slot | null>(null)
export const HeadSlotProvider = HeadSlot.Provider

/**
 * The element a frame's head shows its tool's toolbar in. It exists from the first render and the head attaches it when
 * it mounts, so the toolbar renders once, in place, and a folded head only detaches it.
 */
export function useHeadSlot(): HTMLElement | null {
  const [node] = useState(() => {
    if (typeof document === 'undefined') return null
    const slot = document.createElement('div')
    slot.className = 'flex min-w-0 flex-1 items-center self-stretch'
    return slot
  })
  return node
}

/** A stable ref that puts `node` into the element it is given: moving a node in the page drops the focus inside it. */
export function useAttach(node: HTMLElement | null) {
  return useCallback((host: HTMLElement | null) => {
    if (host && node) host.append(node)
    else node?.remove()
  }, [node])
}

/**
 * A tool's one toolbar. In a frame that holds it in its head (a workbench panel, the Environment dock) it fills the head
 * beside the frame's own buttons; elsewhere it is a 34px strip of its own. `away` keeps a hidden tool from showing one.
 */
export function HeadTools({ label, away, className, children, ...props }: { label: string; away?: boolean; className?: string; children: ReactNode } & Omit<ComponentProps<'div'>, 'children'>) {
  const slot = useContext(HeadSlot)
  if (away) return null
  if (slot) {
    return createPortal(
      <div role="toolbar" aria-label={label} onPointerDown={slot.grab} className={cn('@container/head flex min-w-0 flex-1 items-center gap-1 self-stretch', className)} {...props}>
        {children}
      </div>,
      slot.node,
    )
  }
  return (
    <div role="toolbar" aria-label={label} className={cn('@container/head relative flex h-(--panel-head-height) shrink-0 items-center gap-1 border-b border-seam px-1.5 coarse:h-13', className)} {...props}>
      {children}
    </div>
  )
}

/** A tab or tab-like chip in a head: a terminal, a shell, a page. `aria-selected` takes the current item's fill. */
export const headChip = cn(
  focusRingInset,
  'inline-flex h-6.5 min-w-0 shrink-0 items-center gap-1.5 rounded-control px-2 text-ui whitespace-nowrap text-muted transition-colors motion-reduce:transition-none coarse:h-11',
  'hover:bg-hover hover:text-text aria-selected:bg-chosen aria-selected:font-medium aria-selected:text-text aria-selected:shadow-chosen [&_svg]:size-3.5 [&_svg]:shrink-0',
)
