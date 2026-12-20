import { Slot } from 'radix-ui'
import * as React from 'react'
import { Label } from '@/components/ui/label'
import { cn } from '@/lib/utils'

export function FormField({
  label,
  optional = false,
  action,
  help,
  error,
  children,
  className,
}: {
  label: React.ReactNode
  optional?: boolean
  /** Sits at the right end of the label row, as a switch between kinds of value. */
  action?: React.ReactNode
  help?: React.ReactNode
  error?: React.ReactNode
  children: React.ReactElement
  className?: string
}) {
  const id = React.useId()
  const lineID = `${id}-${error ? 'error' : 'help'}`
  const line = error || help
  const name = optional ? (
    <div className="flex items-baseline gap-1.5">
      <Label htmlFor={id}>{label}</Label>
      <span className="text-ui-sm text-muted">Optional</span>
    </div>
  ) : <Label htmlFor={id}>{label}</Label>
  return (
    <div data-slot="form-field" className={cn('flex flex-col gap-1.5', className)}>
      {action
        ? (
          <div className="flex min-w-0 flex-wrap items-center justify-between gap-x-3 gap-y-1.5">
            {name}
            {action}
          </div>
        )
        : name}
      <Slot.Root id={id} aria-describedby={line ? lineID : undefined} aria-invalid={error ? true : undefined}>
        {children}
      </Slot.Root>
      {line && (
        <p id={lineID} className={cn('text-ui-sm', error ? 'text-state-failed' : 'text-muted')}>
          {line}
        </p>
      )}
    </div>
  )
}
