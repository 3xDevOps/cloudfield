import type * as React from 'react'
import { X } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { cn } from '@/lib/utils'

/** A chosen value that can be taken back, such as a filter in a page's controls row. */
export function InputChip({ removeLabel, onRemove, className, children }: { removeLabel: string; onRemove: () => void; className?: string; children: React.ReactNode }) {
  return (
    <span data-slot="input-chip" className={cn('inline-flex h-6 max-w-full min-w-0 items-center gap-1.5 rounded-chip bg-soft pr-1 pl-2 text-ui-sm text-text', className)}>
      <span className="min-w-0 truncate">{children}</span>
      <Button variant="ghost" size="icon-sm" label={removeLabel} onClick={onRemove} className="size-4 rounded-xs text-icon-faint hover:not-aria-disabled:bg-hover coarse:size-4 coarse:after:-inset-3.5 [&_svg]:size-3">
        <X />
      </Button>
    </span>
  )
}
