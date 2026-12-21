import { useRef, useState, type CSSProperties, type KeyboardEvent } from 'react'
import { RadioPills, RadioPillsItem } from '@/components/ui/radio-pills'
import { memberColor } from '@/lib/member-name'
import type { InsightsResult, Member as TeamMember } from '@/lib/types'
import { cn, focusRingInset, surface } from '@/lib/utils'
import { useStore } from '@/store'
import { chartDays, dayLabel, dayWords, memberTags, outcomeKeys, plural, stackTop, type Day, type OutcomeKey, type Slice } from '@/routes/insights/model'

const stripes = 'repeating-linear-gradient(45deg, color-mix(in srgb, var(--canvas) 55%, transparent) 0 2px, transparent 2px 5px)'

/** Failed also carries a stripe, so the outcome never rests on colour alone. */
const outcomes: Record<OutcomeKey, { label: string; fill: string; texture?: CSSProperties }> = {
  done: { label: 'Done', fill: 'bg-state-done' },
  failed: { label: 'Failed', fill: 'bg-state-failed', texture: { backgroundImage: stripes } },
  abandoned: { label: 'Abandoned', fill: 'bg-state-paused' },
}

/** A member's swatch: their colour for the theme on screen while they are a member, else the colour the result carries. */
const swatch = (member: Pick<TeamMember, 'color' | 'color_dark'>): CSSProperties => ({ backgroundColor: memberColor(member) ?? 'var(--icon-faint)' })

/** The plot is 10rem tall; a part's count is printed inside it when the part is at least 0.875rem. */
const countFits = 0.0875

export function Swatch({ fill, style }: { fill: string; style?: CSSProperties }) {
  return <span aria-hidden className={cn('size-2 shrink-0 rounded-xs', fill)} style={style} />
}

type Stack = 'outcome' | 'member'

function Member({ id, name, tag, color }: { id: string; name: string; tag: string; color: string }) {
  const member = useStore((s) => s.members[id])
  return (
    <>
      <Swatch fill="" style={swatch(member ?? { color })} />
      <span className="font-medium tabular-nums text-text">{tag}</span>
      <span className="min-w-0 truncate">{name}</span>
    </>
  )
}

function Bar({ day, stack, top }: { day: Day; stack: Stack; top: number }) {
  const members = useStore((s) => s.members)
  const parts = stack === 'outcome'
    ? outcomeKeys.map((key) => ({ key, count: day.counts[key], fill: outcomes[key].fill, texture: outcomes[key].texture }))
    : day.byMember.map((m: Slice) => ({ key: m.id, count: m.count, fill: '', texture: swatch(members[m.id] ?? m) }))
  const height = (day.total / top) * 100
  return (
    <>
      <div className="flex w-full max-w-8 flex-col-reverse overflow-hidden rounded-t-xs" style={{ height: `${height}%` }}>
        {parts.filter((part) => part.count > 0).map((part) => (
          <div key={part.key} data-part={part.key} className={cn('flex items-center justify-center border-t border-canvas first:border-t-0', part.fill)} style={{ ...part.texture, height: `${(part.count / day.total) * 100}%` }}>
            {stack === 'outcome' && part.count / top >= countFits && (
              <span aria-hidden className={cn('rounded-xs px-0.5 text-ui-xs leading-none font-medium tabular-nums text-on-done', part.fill)}>{part.count}</span>
            )}
          </div>
        ))}
      </div>
      {day.total > 0 && (
        <span aria-hidden className="absolute inset-x-0 mb-0.5 text-center text-ui-xs tabular-nums text-muted" style={{ bottom: `${height}%` }}>
          {day.total}
        </span>
      )}
    </>
  )
}

function Tooltip({ day, index, count, tags, team }: { day: Day; index: number; count: number; tags: Record<string, string>; team: boolean }) {
  // Beside the bar: right of the first half's bars, left of the rest; slid back inside the plot (100cqw) where it would cross its edge.
  const beside = index < count / 2 ? `${(index + 1) / count} * 100cqw + 0.25rem` : `${index / count} * 100cqw - 0.25rem - 100%`
  return (
    <div role="tooltip" className={cn(surface, 'pointer-events-none absolute top-0 left-0 z-10 w-max max-w-60 px-3 py-2 text-ui-sm')} style={{ translate: `clamp(0px, ${beside}, 100cqw - 100%)` }}>
      <p className="mb-1.5 border-b border-seam pb-1.5 font-medium">{dayLabel(day.start, { weekday: 'short', month: 'short', day: 'numeric' })}</p>
      <ul className="flex flex-col gap-1">
        {outcomeKeys.map((key) => (
          <li key={key} className="flex flex-col gap-0.5">
            <span className="flex items-center gap-1.5">
              <Swatch fill={outcomes[key].fill} style={outcomes[key].texture} />
              {outcomes[key].label}
              <span className="ml-auto pl-4 tabular-nums">{day.counts[key]}</span>
            </span>
            {team && day.members[key].map((slice) => (
              <span key={slice.id} className="flex min-w-0 items-center gap-1.5 pl-3.5 text-muted">
                <Member id={slice.id} name={slice.name} tag={tags[slice.id]} color={slice.color} />
                <span className="ml-auto pl-4 tabular-nums">{slice.count}</span>
              </span>
            ))}
          </li>
        ))}
      </ul>
      <p className="mt-1.5 flex border-t border-seam pt-1.5 text-muted">
        Total
        <span className="ml-auto pl-4 font-medium tabular-nums text-text">{day.total}</span>
      </p>
    </div>
  )
}

export function ActivityChart({ result, team }: { result: InsightsResult; team: boolean }) {
  const days = chartDays(result)
  const [hovered, setHovered] = useState<number | null>(null)
  const [focused, setFocused] = useState<number | null>(null)
  const [stop, setStop] = useState(days.length - 1)
  const [stack, setStack] = useState<Stack>('outcome')
  const refs = useRef<(HTMLDivElement | null)[]>([])
  const active = hovered ?? focused
  const top = stackTop(days)
  const total = days.reduce((sum, d) => sum + d.total, 0)
  const members = result.outcomes.members
  const tags = memberTags(members)
  const onKeyDown = (event: KeyboardEvent, index: number) => {
    const keys: Record<string, number> = { ArrowLeft: index - 1, ArrowRight: index + 1, Home: 0, End: days.length - 1 }
    if (!(event.key in keys)) return
    event.preventDefault()
    const next = keys[event.key]
    if (next < 0 || next >= days.length) return
    setStop(next)
    setHovered(null)
    refs.current[next]?.focus()
  }

  return (
    // A container: short of room its legend takes the line under the summary, and the switch the line above the legend.
    <div className="@container/chart flex min-w-0 flex-col gap-4 rounded-card border border-transparent bg-canvas p-4 shadow-card">
      <div className="flex items-start justify-between gap-x-4 gap-y-2 @max-[44rem]/chart:flex-col">
        <div className="flex min-w-0 flex-col">
          <h3 className="text-ui font-medium text-text">Sessions ended per day</h3>
          <p className="text-ui-sm text-muted">{plural(total, 'session')} ended in the last 7 days</p>
        </div>
        <div className="flex min-w-0 items-center gap-x-4 gap-y-2 @max-[28rem]/chart:flex-col @max-[28rem]/chart:items-start">
          {team && (
            <RadioPills value={stack} onValueChange={(value) => setStack(value as Stack)} aria-label="Stack bars">
              <RadioPillsItem value="outcome">By outcome</RadioPillsItem>
              <RadioPillsItem value="member">By member</RadioPillsItem>
            </RadioPills>
          )}
          {stack === 'outcome' ? (
            <ul aria-label="Legend" data-flow className="flex flex-wrap gap-x-3 gap-y-1 text-ui-sm text-muted">
              {outcomeKeys.map((key) => (
                <li key={key} className="flex items-center gap-1.5">
                  <Swatch fill={outcomes[key].fill} style={outcomes[key].texture} />
                  {outcomes[key].label}
                  <span className="font-medium tabular-nums text-text">{result.outcomes.runs[key]}</span>
                </li>
              ))}
            </ul>
          ) : (
            <ul aria-label="Members" data-flow className="flex min-w-0 flex-wrap gap-x-3 gap-y-1 text-ui-sm text-muted">
              {members.map((m) => (
                <li key={m.member_id} className="flex min-w-0 items-center gap-1.5">
                  <Member id={m.member_id} name={m.display_name} tag={tags[m.member_id]} color={m.color} />
                  <span className="font-medium tabular-nums text-text">{m.runs.done + m.runs.failed + m.runs.abandoned}</span>
                </li>
              ))}
            </ul>
          )}
        </div>
      </div>
      <div className="flex min-w-0 gap-2">
        <div aria-hidden className="relative h-45 w-6 shrink-0 text-right text-ui-xs tabular-nums text-muted">
          {[top, top / 2, 0].map((value, i) => (
            <span key={i} className="absolute right-0 -translate-y-1/2" style={{ top: `calc(1.25rem + (100% - 1.25rem) * ${i / 2})` }}>{value}</span>
          ))}
        </div>
        <div className="@container relative min-w-0 flex-1" onMouseLeave={() => setHovered(null)}>
          {active !== null && <Tooltip day={days[active]} index={active} count={days.length} tags={tags} team={team} />}
          <div className="relative h-45 pt-5">
            <div aria-hidden className="pointer-events-none absolute inset-x-0 top-5 bottom-0 flex flex-col justify-between">
              <span className="border-t border-dashed border-seam" />
              <span className="border-t border-dashed border-seam" />
              <span className="border-t border-seam" />
            </div>
            <div
              role="group"
              aria-label={`Sessions per day, ${team ? 'everyone' : 'yours'}, by how they ended. Use the arrow keys to read each day.`}
              className="relative flex h-full items-stretch gap-1 sm:gap-2"
            >
              {days.map((day, i) => (
                <div
                  key={day.start}
                  ref={(node) => {
                    refs.current[i] = node
                  }}
                  role="img"
                  tabIndex={i === stop ? 0 : -1}
                  aria-label={dayWords(day)}
                  onMouseEnter={() => setHovered(i)}
                  onFocus={() => {
                    setFocused(i)
                    setStop(i)
                  }}
                  onBlur={() => setFocused(null)}
                  onKeyDown={(event) => onKeyDown(event, i)}
                  data-active={active === i || undefined}
                  data-dimmed={(active !== null && active !== i) || undefined}
                  className={cn(focusRingInset, 'relative flex min-w-0 flex-1 flex-col items-center justify-end rounded-t-control transition-opacity data-active:bg-hover data-dimmed:opacity-40 motion-reduce:transition-none')}
                >
                  <Bar day={day} stack={stack} top={top} />
                </div>
              ))}
            </div>
            {total === 0 && (
              <p className="absolute inset-x-0 top-1/3 text-center text-ui text-muted">No sessions ended in the last 7 days.</p>
            )}
          </div>
          <div aria-hidden className="mt-1.5 flex min-h-7.5 gap-1 sm:gap-2">
            {days.map((day, i) => (
              <div key={day.start} className={cn('flex min-w-0 flex-1 flex-col items-center text-ui-xs tabular-nums text-muted transition-opacity motion-reduce:transition-none', active !== null && active !== i && 'opacity-40')}>
                <span className="text-text">{dayLabel(day.start, { weekday: 'short' })}</span>
                <span className="max-w-full truncate">{dayLabel(day.start)}</span>
              </div>
            ))}
          </div>
        </div>
      </div>
    </div>
  )
}
