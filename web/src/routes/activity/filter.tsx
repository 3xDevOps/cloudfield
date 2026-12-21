import { useId, type ReactNode } from 'react'
import { ListFilter } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { CountBadge } from '@/components/ui/count-badge'
import { InputChip } from '@/components/ui/input-chip'
import { Label } from '@/components/ui/label'
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { eventLabel, type EventType } from '@/lib/events'

const filterTypes: EventType[] = [
  'run.status',
  'run.input',
  'run.title',
  'run.agent',
  'run.diff',
  'workspace.timeline',
  'workspace.room_message',
  'run.controller',
  'workspace.presence',
  'workspace.budget',
  'run.cost',
  'run.usage_limit',
  'run.account',
  'run.overlap',
  'coord.message',
  'git.branch',
  'git.branch.renamed',
  'run.protected',
  'sync.conflict',
  'server.update',
  'member.changed',
]

/**
 * The filter types whose events the server publishes with a run id, so their
 * rows carry a session link. Mixed types are a guess: every event ('') and
 * workspace.timeline are taken as session events, workspace.presence as the
 * workspace heartbeat's, which has no run.
 */
export const runTypes = new Set<string>([
  '',
  'run.status',
  'run.input',
  'run.title',
  'run.agent',
  'run.diff',
  'workspace.timeline',
  'workspace.room_message',
  'run.controller',
  'run.cost',
  'run.usage_limit',
  'run.account',
  'run.overlap',
  'coord.message',
  'git.branch',
  'git.branch.renamed',
  'run.protected',
  'sync.conflict',
])

export const agentMessages = '@messages'

export type Option = [value: string, label: string]

const kinds: Option[] = [
  ['', 'Every event'],
  [agentMessages, 'Agent messages'],
  ...filterTypes.map((type): Option => [type, eventLabel[type]]),
]

const none = '@none'

function FilterSelect({ label, value, onChange, options }: { label: string; value: string; onChange: (value: string) => void; options: Option[] }) {
  const id = useId()
  return (
    <div className="flex flex-col gap-1.5">
      <Label htmlFor={id}>{label}</Label>
      <Select value={value || none} onValueChange={(next) => onChange(next === none ? '' : next)}>
        <SelectTrigger id={id} className="w-full">
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          {options.map(([option, name]) => (
            <SelectItem key={option || none} value={option || none}>
              {name}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
    </div>
  )
}

export interface FilterField {
  label: string
  value: string
  onChange: (value: string) => void
  options: Option[]
}

export function ActivityHead({ children }: { children: ReactNode }) {
  return (
    // The same gutters as the feed under it, so the title lines up with every other page's.
    <div className="shrink-0 md:overflow-hidden md:[scrollbar-gutter:stable_both-edges]">
      <div className="mx-auto flex w-full max-w-260 min-w-0 flex-col gap-4 px-4 pt-3 pb-3 sm:px-6 md:pt-12">
        <p aria-hidden className="text-page-title text-text max-md:hidden">Activity</p>
        <div className="flex min-h-7 min-w-0 flex-wrap items-center gap-2">{children}</div>
      </div>
    </div>
  )
}

function optionName(field: { value: string; options: Option[] }): string {
  return field.options.find(([value]) => value === field.value)?.[1] ?? field.value
}

export function FilterChips({ kind, onKind, fields }: { kind: string; onKind: (kind: string) => void; fields: FilterField[] }) {
  const name = kind && optionName({ value: kind, options: kinds })
  return (
    <>
      {name && <InputChip removeLabel={`Remove ${name}`} onRemove={() => onKind('')}>{name}</InputChip>}
      {fields.filter((field) => field.value).map((field) => {
        const value = optionName(field)
        return (
          <InputChip key={field.label} removeLabel={`Remove ${field.label.toLowerCase()} ${value}`} onRemove={() => field.onChange('')}>
            <span className="text-muted">{field.label}:</span> {value}
          </InputChip>
        )
      })}
    </>
  )
}

export function ActivityFilter({
  workspace,
  kind,
  onKind,
  fields,
  onClear,
}: {
  workspace?: FilterField
  kind: string
  onKind: (kind: string) => void
  fields: FilterField[]
  onClear: () => void
}) {
  const narrowed = (kind ? 1 : 0) + fields.filter((field) => field.value).length
  return (
    <Popover>
      <PopoverTrigger asChild>
        <Button variant="secondary" size="sm" aria-label={narrowed > 0 ? `Filter, ${narrowed} active` : undefined}>
          <ListFilter />
          Filter
          {narrowed > 0 && <CountBadge>{narrowed}</CountBadge>}
        </Button>
      </PopoverTrigger>
      <PopoverContent align="start" aria-label="Filter activity" className="flex w-[min(320px,calc(100vw-16px))] flex-col gap-3">
        {workspace && <FilterSelect {...workspace} />}
        <FilterSelect label="Show" value={kind} onChange={onKind} options={kinds} />
        {fields.map((field) => <FilterSelect key={field.label} {...field} />)}
        {narrowed > 0 && (
          <div className="flex justify-end">
            <Button variant="ghost" size="sm" onClick={onClear}>Clear filters</Button>
          </div>
        )}
      </PopoverContent>
    </Popover>
  )
}
