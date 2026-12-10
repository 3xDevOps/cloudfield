import type * as React from 'react'
import { Users } from '@/components/icons'
import { Avatar } from '@/components/ui/avatar'
import { Button } from '@/components/ui/button'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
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

/** Everyone or one member, the viewer first; `value` '' is everyone. */
export function MemberSelect({
  value,
  onValueChange,
  label,
  tip,
  className,
}: {
  value: string
  onValueChange: (member: string) => void
  label: string
  tip: string
  className?: string
}) {
  const members = useStore((s) => s.members)
  const self = useStore((s) => s.info?.member.id)
  const viewer = self ? members[self] : undefined
  const others = Object.values(members)
    .filter((member) => member.id !== self && !member.pending)
    .sort((a, b) => a.display_name.localeCompare(b.display_name))
  const chosen = members[value]

  return (
    <Select value={value || everyone} onValueChange={(next) => onValueChange(next === everyone ? '' : next)}>
      <Tooltip content={tip}>
        <SelectTrigger aria-label={label} className={cn('w-auto min-w-0', value && 'border-accent bg-accent-soft', className)}>
          <SelectValue>
            {chosen ? (
              <Choice icon={<Avatar name={chosen.display_name} color={chosen.color} />} label={chosen.display_name} />
            ) : (
              <Choice icon={<Users className="size-4 text-muted" />} label={value ? '' : 'Everyone'} />
            )}
          </SelectValue>
        </SelectTrigger>
      </Tooltip>
      <SelectContent align="end">
        <SelectItem value={everyone} textValue="Everyone">
          <Choice icon={<Users className="size-4 text-muted" />} label="Everyone" />
        </SelectItem>
        {[viewer, ...others].filter((member) => member !== undefined).map((member) => {
          const name = member === viewer ? `${member.display_name} (you)` : member.display_name
          return (
            <SelectItem key={member.id} value={member.id} textValue={name}>
              <Choice icon={<Avatar name={member.display_name} color={member.color} />} label={name} />
            </SelectItem>
          )
        })}
      </SelectContent>
    </Select>
  )
}

export function OwnerFilter({ className }: { className?: string }) {
  const owner = useOwnerFilter()
  const setOwnerFilter = useStore((s) => s.setOwnerFilter)
  return (
    <MemberSelect
      value={owner}
      onValueChange={setOwnerFilter}
      label="Session owner"
      tip="Show one person's sessions. Needs you always lists what needs you."
      className={className}
    />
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
