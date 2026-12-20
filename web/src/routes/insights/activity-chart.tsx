import { useRef, useState, type CSSProperties, type KeyboardEvent } from 'react'
import { RadioPills, RadioPillsItem } from '@/components/ui/radio-pills'
import type { InsightsResult } from '@/lib/types'
import { cn, surface } from '@/lib/utils'
import { chartDays, dayLabel, dayWords, memberTags, outcomeKeys, plural, stackTop, type Day, type OutcomeKey, type Slice } from '@/routes/insights/model'

const stripes = 'repeating-linear-gradient(45deg, color-mix(in srgb, var(--canvas) 55%, transparent) 0 2px, transparent 2px 5px)'

/** Failed also carries a stripe, so the outcome never rests on colour alone. */
const outcomes: Record<OutcomeKey, { label: string; fill: string; texture?: CSSProperties }> = {
  done: { label: 'Done', fill: 'bg-state-done' },
  failed: { label: 'Failed', fill: 'bg-state-failed', texture: { backgroundImage: stripes } },
  abandoned: { label: 'Abandoned', fill: 'bg-state-paused' },
}

/** Member colours are series hues that no state or warning uses. */
const memberFills = ['bg-series-1', 'bg-series-3', 'bg-series-5']

export function Swatch({ fill, style }: { fill: string; style?: CSSProperties }) {
  return <span aria-hidden className={cn('size-2 shrink-0 rounded-xs', fill)} style={style} />
}

type Stack = 'outcome' | 'member'

function Member({ name, tag, fill }: { name: string; tag: string; fill: string }) {
  return (
    <>
      <Swatch fill={fill} />
      <span className="font-medium tabular-nums text-text">{tag}</span>
      <span className="min-w-0 truncate">{name}</span>
    </>
  )
}

function Bar({ day, stack, top, fillOf }: { day: Day; stack: Stack; top: number; fillOf: (id: string) => string }) {
  const parts = stack === 'outcome'
    ? outcomeKeys.map((key) => ({ key, count: day.counts[key], fill: outcomes[key].fill, texture: outcomes[key].texture }))
    : day.byMember.map((m: Slice) => ({ key: m.id, count: m.count, fill: fillOf(m.id), texture: undefined }))
  const height = (day.total / top) * 100
  return (
    <>
      <div className="flex w-full max-w-8 flex-col-reverse overflow-hidden rounded-t-xs" style={{ height: `${height}%` }}>
        {parts.filter((part) => part.count > 0).map((part) => (
          <div key={part.key} data-part={part.key} className={cn('border-t border-canvas first:border-t-0', part.fill)} style={{ ...part.texture, height: `${(part.count / day.total) * 100}%` }} />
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

function Tooltip({ day, index, count, tags, team, fillOf }: { day: Day; index: number; count: number; tags: Record<string, string>; team: boolean; fillOf: (id: string) => string }) {
  // Beside the bar, never over it: right of the first half's bars, left of the rest.
  const side: CSSProperties = index < count / 2 ? { left: `${((index + 1) / count) * 100}%` } : { right: `${((count - index) / count) * 100}%` }
  return (
    <div role="tooltip" className={cn(surface, 'pointer-events-none absolute top-0 z-10 mx-1 w-max max-w-60 px-3 py-2 text-ui-sm')} style={side}>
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
                <Member name={slice.name} tag={tags[slice.id]} fill={fillOf(slice.id)} />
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
  const fillOf = (id: string) => memberFills[Math.max(0, members.findIndex((m) => m.member_id === id)) % memberFills.length]
  const onKeyDown = (event: KeyboardEvent, index: number) => {
    const keys: Record<string, number> = { ArrowLeft: index - 1, ArrowRight: index + 1, Home: 0, End: days.length - 1 }
    if (!(event.key in keys)) return
    event.preventDefault()
    const next = keys[event.key]
    if (next < 0 || next >= days.length) return
    setStop(next)
    refs.current[next]?.focus()
  }

  return (
    <div className="flex min-w-0 flex-col gap-4 rounded-card border border-transparent bg-canvas p-4 shadow-card">
      <div className="flex flex-wrap items-start justify-between gap-x-4 gap-y-2">
        <div className="flex min-w-0 flex-col">
          <h3 className="text-ui font-medium text-text">Sessions ended per day</h3>
          <p className="text-ui-sm text-muted">{plural(total, 'session')} ended in the last 7 days</p>
        </div>
        <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
          {team && (
            <RadioPills value={stack} onValueChange={(value) => setStack(value as Stack)} aria-label="Stack bars">
              <RadioPillsItem value="outcome">By outcome</RadioPillsItem>
              <RadioPillsItem value="member">By member</RadioPillsItem>
            </RadioPills>
          )}
          <ul aria-label="Legend" className="flex flex-wrap gap-x-3 gap-y-1 text-ui-sm text-muted">
            {outcomeKeys.map((key) => (
              <li key={key} className="flex items-center gap-1.5">
                <Swatch fill={outcomes[key].fill} style={outcomes[key].texture} />
                {outcomes[key].label}
                <span className="font-medium tabular-nums text-text">{result.outcomes.runs[key]}</span>
              </li>
            ))}
          </ul>
        </div>
      </div>
      <div className="flex min-w-0 gap-2">
        <div aria-hidden className="relative h-45 w-6 shrink-0 text-right text-ui-xs tabular-nums text-muted">
          {[top, top / 2, 0].map((value, i) => (
            <span key={i} className="absolute right-0 -translate-y-1/2" style={{ top: `calc(1.25rem + (100% - 1.25rem) * ${i / 2})` }}>{value}</span>
          ))}
        </div>
        <div className="relative min-w-0 flex-1" onMouseLeave={() => setHovered(null)}>
          {active !== null && <Tooltip day={days[active]} index={active} count={days.length} tags={tags} team={team} fillOf={fillOf} />}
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
                  className="relative flex min-w-0 flex-1 flex-col items-center justify-end rounded-t-control outline-none transition-opacity focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-focus data-active:bg-hover data-dimmed:opacity-40 motion-reduce:transition-none"
                >
                  <Bar day={day} stack={stack} top={top} fillOf={fillOf} />
                </div>
              ))}
            </div>
            {total === 0 && (
              <p className="absolute inset-x-0 top-1/3 text-center text-ui text-muted">No sessions ended in the last 7 days.</p>
            )}
          </div>
          <div aria-hidden className="mt-1.5 flex h-7.5 gap-1 sm:gap-2">
            {days.map((day, i) => (
              <div key={day.start} className={cn('flex min-w-0 flex-1 flex-col items-center text-ui-xs tabular-nums text-muted transition-opacity motion-reduce:transition-none', active !== null && active !== i && 'opacity-40')}>
                <span className="text-text">{dayLabel(day.start, { weekday: 'short' })}</span>
                <span className="max-w-full truncate">{dayLabel(day.start)}</span>
              </div>
            ))}
          </div>
        </div>
      </div>
      {team && (
        <ul aria-label="Members" className="flex flex-wrap gap-x-4 gap-y-1 pl-8 text-ui-sm text-muted">
          {members.map((m) => (
            <li key={m.member_id} className="flex min-w-0 items-center gap-1.5">
              <Member name={m.display_name} tag={tags[m.member_id]} fill={fillOf(m.member_id)} />
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}
