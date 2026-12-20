import { Slot } from 'radix-ui'
import * as React from 'react'
import { Label } from '@/components/ui/label'
import { cn } from '@/lib/utils'

export function FormField({
  label,
  optional = false,
  help,
  error,
  children,
  className,
}: {
  label: React.ReactNode
  optional?: boolean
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
      {optional ? (
        <div className="flex items-baseline gap-1.5">
          <Label htmlFor={id}>{label}</Label>
          <span className="text-ui-sm text-muted">Optional</span>
        </div>
      ) : <Label htmlFor={id}>{label}</Label>}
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
