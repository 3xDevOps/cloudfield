import type { ReactNode } from 'react'
import { Avatar, type Presence } from '@/components/ui/avatar'
import { CountBadge } from '@/components/ui/count-badge'
import { Eye, Shield, ShieldCheck, User, type LucideIcon } from '@/components/icons'
import type { Member } from '@/lib/types'
import { cn, focusRingInset } from '@/lib/utils'

/**
 * Member, role, workspaces, devices, agent-login sharing and the row's action; in a table narrower than 50rem a row wraps
 * as an inset list row. The role and workspaces columns grow with the text size, so "Super admin" stays whole at Larger.
 */
export const tableColumns = '@min-[50rem]:grid @min-[50rem]:grid-cols-[minmax(150px,1fr)_calc(var(--text-ui-sm)*11.7)_var(--workspaces-column)_96px_144px_30px] @min-[50rem]:items-center @min-[50rem]:gap-x-2.5'

export const tableRow = cn(
  tableColumns,
  focusRingInset,
  'group/row relative flex min-w-0 flex-wrap items-center gap-x-3 gap-y-2 py-2.5 pr-2.5 pl-3.5 transition-colors hover:bg-hover motion-reduce:transition-none @min-[50rem]:min-h-13.5 @min-[50rem]:py-1.5',
)

/** A cell after the first: on a phone it joins the controls line under the name. */
export const cell = 'flex min-w-0 items-center text-ui-sm text-muted'

export const roleIcon: Record<Member['role'], LucideIcon> = {
  viewer: Eye,
  collaborator: User,
  admin: Shield,
  super_admin: ShieldCheck,
}

/** Without `workspaces` the Workspaces column closes, as for a viewer who can neither see nor change anyone's. */
export function MembersTable({ sharing, workspaces, children }: { sharing?: ReactNode; workspaces: boolean; children: ReactNode }) {
  return (
    <div className={cn('flex min-w-0 flex-col overflow-hidden rounded-card bg-canvas shadow-card @max-[50rem]:[&>section:first-of-type]:border-t-0', workspaces ? '[--workspaces-column:calc(var(--text-ui-sm)*9.7)]' : '[--workspaces-column:0px]')}>
      <div aria-hidden={!sharing} className={cn(tableColumns, 'hidden h-9 px-3.5 pr-2.5 text-ui-sm text-icon-faint')}>
        <span>Member</span>
        <span className="px-2">Role</span>
        <span className="px-2">{workspaces && 'Workspaces'}</span>
        <span className="px-2">Devices</span>
        <span className="flex min-w-0 items-center gap-1">{sharing}</span>
        <span />
      </div>
      {children}
    </div>
  )
}

export function Group({ label, headingID, count, mark, note, children, ...props }: {
  label: string
  /** Lets focus return to the group, as after the invite dialog closes. */
  headingID?: string
  count: number
  mark?: ReactNode
  note?: ReactNode
  children: ReactNode
  'aria-label': string
}) {
  return (
    <section className="flex min-w-0 flex-col border-t border-seam pb-1" {...props}>
      <div className="flex min-h-9 min-w-0 items-center gap-2 px-3.5 pt-2 pb-1">
        <h2 id={headingID} tabIndex={headingID ? -1 : undefined} className="flex shrink-0 items-center gap-1.5 text-eyebrow text-muted outline-none">
          {mark}
          {label}{' '}
          <CountBadge>{count}</CountBadge>
        </h2>
        {note && <p className="min-w-0 truncate text-ui-sm text-icon-faint">{note}</p>}
      </div>
      {children}
    </section>
  )
}

/** The first cell: avatar or tile, the name with "(you)", and one quiet line. */
export function Who({ face, name, you, line }: { face: ReactNode; name: string; you?: boolean; line: ReactNode }) {
  return (
    <span className="flex min-w-0 flex-[1_1_12rem] items-center gap-3 @max-[50rem]:pr-9">
      {face}
      <span className="flex min-w-0 flex-col">
        <span className="flex min-w-0 items-baseline gap-1">
          <span className="min-w-0 truncate text-ui font-medium text-text">{name}</span>
          {you && <span className="shrink-0 text-ui-sm text-muted">(you)</span>}
        </span>
        <span className="flex min-w-0 items-center gap-1.5 text-ui-sm text-icon-faint">{line}</span>
      </span>
    </span>
  )
}

export function Face({ member, presence }: { member: Member; presence?: Presence }) {
  return <Avatar name={member.display_name} color={member.color} presence={presence} size="header" className="size-7.5" />
}

interface Stat {
  label: string
  value: number
  line: string
  /** Peach when above zero: something waits on the viewer. */
  needsYou?: boolean
}

/** A row of counts over the table; on a phone, two to a row. */
export function Stats({ cells }: { cells: (Stat | false | null | undefined)[] }) {
  const shown = cells.filter((c): c is Stat => !!c)
  return (
    <div className="grid min-w-0 grid-cols-2 gap-px overflow-hidden rounded-card bg-seam shadow-card md:auto-cols-fr md:grid-flow-col md:grid-cols-none">
      {shown.map((stat) => (
        <div key={stat.label} role="group" aria-label={stat.label} className="flex min-w-0 flex-col gap-0.5 bg-canvas px-4 py-3 max-md:odd:last:col-span-2">
          <span className="truncate text-ui-sm text-muted">{stat.label}</span>
          <span className={cn('text-stat tabular-nums', stat.needsYou && stat.value > 0 ? 'text-state-needs-you' : 'text-text')}>{stat.value}</span>
          <span className="truncate text-ui-sm text-icon-faint">{stat.line}</span>
        </div>
      ))}
    </div>
  )
}
