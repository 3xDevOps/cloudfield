import type * as React from 'react'
import { Users } from '@/components/icons'
import { Avatar } from '@/components/ui/avatar'
import { Button } from '@/components/ui/button'
import { Select, SelectContent, SelectItem, SelectSeparator, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Tooltip } from '@/components/ui/tooltip'
import { memberName } from '@/lib/member-name'
import { cn } from '@/lib/utils'
import { useStore } from '@/store'
import { useOwnerFilter } from '@/store/hooks'

// Radix Select cannot hold '' as a value.
const everyone = 'everyone'

function Choice({ icon, label }: { icon: React.ReactNode; label: string }) {
  return (
    <span className="flex min-w-0 items-center gap-1.5">
      <span aria-hidden className="flex shrink-0">{icon}</span>
      <span data-slot="owner-name" className="truncate">{label}</span>
    </span>
  )
}

export function OwnerFilter({ className }: { className?: string }) {
  const owner = useOwnerFilter()
  const setOwnerFilter = useStore((s) => s.setOwnerFilter)
  const members = useStore((s) => s.members)
  const self = useStore((s) => s.info?.member.id)
  const viewer = self ? members[self] : undefined
  const others = Object.values(members)
    .filter((member) => member.id !== self && !member.pending)
    .sort((a, b) => a.display_name.localeCompare(b.display_name))
  const chosen = members[owner]

  return (
    <Select value={owner || everyone} onValueChange={(value) => setOwnerFilter(value === everyone ? '' : value)}>
      <Tooltip content="Show one person's sessions">
        <SelectTrigger
          aria-label="Session owner"
          className={cn(
            'h-6 w-auto min-w-0 gap-1.25 rounded-control-sm bg-transparent px-1.5 text-ui-sm text-muted shadow-none coarse:h-11',
            // On a narrow phone the name gives its room to the workspace beside it; the avatar or icon and the accessible name stay.
            'max-[399px]:[&_[data-slot=owner-name]]:sr-only',
            'hover:bg-hover-chrome hover:text-text hover:shadow-none data-[state=open]:bg-hover-chrome data-[state=open]:text-text data-[state=open]:shadow-none [&>svg]:size-3 [&>svg]:text-icon-faint',
            className,
          )}
        >
          <SelectValue>
            {chosen ? (
              <Choice icon={<Avatar name={chosen.display_name} color={chosen.color} />} label={chosen.display_name} />
            ) : (
              <Choice icon={<Users className="size-3.5 text-muted" />} label={owner ? '' : 'Everyone'} />
            )}
          </SelectValue>
        </SelectTrigger>
      </Tooltip>
      <SelectContent align="end">
        <SelectItem value={everyone} textValue="Everyone">
          <Choice icon={<Users className="size-4 text-muted" />} label="Everyone" />
        </SelectItem>
        {[viewer, ...others].filter((member) => member !== undefined).map((member) => {
          const label = member === viewer ? `${member.display_name} (you)` : member.display_name
          return (
            <SelectItem key={member.id} value={member.id} textValue={label}>
              <Choice icon={<Avatar name={member.display_name} color={member.color} />} label={label} />
            </SelectItem>
          )
        })}
        <SelectSeparator />
        <p className="px-2.25 pt-1 pb-1.5 text-ui-sm text-muted">Needs you ignores this filter.</p>
      </SelectContent>
    </Select>
  )
}

/** In place of a list the owner filter emptied while Needs you still shows. */
export function OwnerHiddenLine({ className }: { className?: string }) {
  const owner = useOwnerFilter()
  const name = useStore((s) => (owner === s.info?.member.id ? 'yours' : memberName(s, owner)))
  const setOwnerFilter = useStore((s) => s.setOwnerFilter)
  return (
    <p className={cn('text-ui-sm text-muted', className)}>
      No sessions of {name} here.{' '}
      <Button variant="link" size="sm" onClick={() => setOwnerFilter('')}>
        Show everyone
      </Button>
    </p>
  )
}
