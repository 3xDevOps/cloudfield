import type { ReactNode } from 'react'
import { Kbd } from '@/components/ui/kbd'
import { shortcutLabel } from '@/lib/keybindings'
import { cn, focusRingInset } from '@/lib/utils'

/** One option of a list a text box opens. The box keeps focus, so a press must not take it. */
export function SuggestionRow({ id, active, onPick, children }: { id: string; active: boolean; onPick: () => void; children: ReactNode }) {
  return (
    <li
      id={id}
      role="option"
      aria-selected={active}
      onMouseDown={(event) => {
        event.preventDefault()
        onPick()
      }}
      className={cn(
        focusRingInset,
        'flex h-8 min-w-0 cursor-pointer items-center gap-2.5 rounded-control px-2 text-ui text-muted coarse:h-auto coarse:min-h-11 coarse:py-1.5',
        active && 'bg-hover',
      )}
    >
      {children}
      {active && <Kbd aria-hidden className="ml-auto coarse:hidden">{shortcutLabel('composer-send')}</Kbd>}
    </li>
  )
}
