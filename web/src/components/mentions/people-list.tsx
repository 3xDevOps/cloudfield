import { Avatar } from '@/components/ui/avatar'
import { SuggestionRow } from '@/components/ui/suggestion-row'
import type { Member } from '@/lib/types'
import { cn } from '@/lib/utils'
import { roleLabel } from '@/routes/members/roster'

interface PeopleProps {
  /** The listbox's id; row n is `${id}-${n}`. */
  id: string
  people: Member[]
  active: number
  onPick: (person: Member) => void
}

/** The people's options alone, to lead a listbox that goes on with other rows. */
export function PeopleRows({ id, people, active, onPick }: PeopleProps) {
  return people.map((person, index) => {
    const detail = people.some((other) => other !== person && other.display_name === person.display_name) && (person.git_email || roleLabel[person.role])
    return (
      <SuggestionRow key={person.id} id={`${id}-${index}`} active={index === active} onPick={() => onPick(person)}>
        <span aria-hidden className="flex shrink-0"><Avatar name={person.display_name} member={person} size="header" /></span>
        <span className={cn('min-w-0 truncate text-text', detail && 'max-w-[60%] shrink-0')}>{person.display_name}</span>
        {detail && <span className="min-w-0 flex-1 truncate">{detail}</span>}
      </SuggestionRow>
    )
  })
}

/** A listbox of people for a surface that caps its height. */
export function PeopleList(props: PeopleProps) {
  if (props.people.length === 0) return null
  return (
    <ul id={props.id} role="listbox" aria-label="People" className="min-h-0 overflow-y-auto">
      <PeopleRows {...props} />
    </ul>
  )
}
