import { Slot } from 'radix-ui'
import * as React from 'react'
import { Label } from '@/components/ui/label'
import { cn } from '@/lib/utils'

/** On a raised surface the faint hint falls under 4.5:1, so it takes the muted colour there. */
const hintClass =
  'text-ui-sm text-icon-faint in-data-[slot=dialog-content]:text-muted in-data-[slot=alert-dialog-content]:text-muted in-data-[slot=popover-content]:text-muted'

export function FormField({
  label,
  help,
  error,
  children,
  className,
}: {
  label: React.ReactNode
  help?: React.ReactNode
  error?: React.ReactNode
  children: React.ReactElement
  className?: string
}) {
  const id = React.useId()
  const lineID = `${id}-${error ? 'error' : 'help'}`
  const line = error || help
  return (
    <div data-slot="form-field" className={cn('flex flex-col gap-1.5', className)}>
      <Label htmlFor={id}>{label}</Label>
      <Slot.Root id={id} aria-describedby={line ? lineID : undefined} aria-invalid={error ? true : undefined}>
        {children}
      </Slot.Root>
      {line && (
        <p id={lineID} className={error ? 'text-ui-sm text-state-failed' : hintClass}>
          {line}
        </p>
      )}
    </div>
  )
}
