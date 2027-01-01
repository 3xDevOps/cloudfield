import { useRef, useState, type KeyboardEvent } from 'react'
import { useIsMobile } from '@/lib/breakpoints'
import { cn, surface } from '@/lib/utils'
import { Swatch } from '@/routes/insights/activity-chart'
import { calendarDay, dayLabel, plural } from '@/routes/insights/model'

const levels = [
  { cell: 'fill-text/(--tone-wash)', swatch: 'bg-text/(--tone-wash)' },
  { cell: 'fill-accent/24', swatch: 'bg-accent/24' },
  { cell: 'fill-accent/46', swatch: 'bg-accent/46' },
  { cell: 'fill-accent/70', swatch: 'bg-accent/70' },
  { cell: 'fill-accent', swatch: 'bg-accent' },
]
const gap = 2
// Room for the day and month labels at the largest text size.
const gutter = 36
const top = 18
/** Room for a long short month name, such as Russian "февр.". */
const nameWidth = 32
const rows = ['Mon', '', 'Wed', '', 'Fri', '', '']
/** Half the tooltip's widest, so it never runs past the card. */
const tipHalf = 128

function level(runs: number, max: number): number {
  return runs === 0 ? 0 : Math.max(1, Math.ceil((runs / max) * 4))
}

export function Heatmap({ days }: { days: { date: string; runs: number }[] }) {
  const [focus, setFocus] = useState(() => days.length - 1)
  const [tip, setTip] = useState<{ index: number; x: number; y: number } | null>(null)
  const refs = useRef<(SVGRectElement | null)[]>([])
  const box = useRef<HTMLDivElement>(null)
  const cell = useIsMobile() ? 10 : 14
  if (days.length === 0) return null
  // Weeks run Monday to Sunday, so the first column is padded to the first day's weekday.
  const offset = (calendarDay(days[0].date).getUTCDay() + 6) % 7
  const weeks = Math.ceil((offset + days.length) / 7)
  const max = Math.max(1, ...days.map((d) => d.runs))
  const active = days.filter((d) => d.runs > 0).length
  const width = weeks * (cell + gap)
  const label = (d: { date: string; runs: number }) =>
    `${dayLabel(d.date, { weekday: 'long', month: 'long', day: 'numeric', year: 'numeric' })}: ${plural(d.runs, 'session')}`
  const months = days.flatMap((d, i) => (d.date.endsWith('-01') ? [{ col: Math.floor((offset + i) / 7), name: dayLabel(d.date, { month: 'short' }) }] : []))

  const show = (index: number) => {
    const target = refs.current[index]?.getBoundingClientRect()
    const outer = box.current?.getBoundingClientRect()
    if (!target || !outer) return
    const x = target.left - outer.left + target.width / 2
    setTip({ index, x: Math.min(Math.max(x, tipHalf), Math.max(tipHalf, outer.width - tipHalf)), y: target.top - outer.top })
  }
  const move = (index: number) => {
    if (index < 0 || index >= days.length) return
    setFocus(index)
    refs.current[index]?.focus()
  }
  const onKeyDown = (event: KeyboardEvent<SVGRectElement>, index: number) => {
    const keys: Record<string, number> = {
      ArrowUp: index - 1,
      ArrowDown: index + 1,
      ArrowLeft: index - 7,
      ArrowRight: index + 7,
      Home: 0,
      End: days.length - 1,
    }
    if (!(event.key in keys)) return
    event.preventDefault()
    move(keys[event.key])
  }

  return (
    <div ref={box} className="relative flex min-w-0 flex-col gap-3">
      <div className="min-w-0 overflow-x-auto" onScroll={() => setTip(null)}>
        <svg
          role="group"
          aria-label={`Sessions per day for 26 weeks: ${plural(active, 'active day')}, at most ${plural(max, 'session')} on one day. Use the arrow keys to read each day.`}
          width={width + gutter}
          height={7 * (cell + gap) + top}
          viewBox={`-${gutter} -${top} ${width + gutter} ${7 * (cell + gap) + top}`}
          className="block"
          onMouseLeave={() => setTip(null)}
        >
          {months.map((m) => (
            // A name too near the chart's edge to fit ends there.
            <text key={`${m.col}-${m.name}`} {...((weeks - m.col) * (cell + gap) < nameWidth ? { x: width, textAnchor: 'end' } : { x: m.col * (cell + gap) })} y={-4} aria-hidden className="fill-current text-ui-xs text-muted">
              {m.name}
            </text>
          ))}
          {rows.map((name, row) => name && (
            <text key={name} x={-6} y={row * (cell + gap) + cell / 2 + 4} textAnchor="end" aria-hidden className="fill-current text-ui-xs text-muted">
              {name}
            </text>
          ))}
          {days.map((d, i) => {
            const at = offset + i
            return (
              <rect
                key={d.date}
                ref={(node) => {
                  refs.current[i] = node
                }}
                role="img"
                aria-label={label(d)}
                tabIndex={i === focus ? 0 : -1}
                onFocus={() => {
                  setFocus(i)
                  show(i)
                }}
                onBlur={() => setTip(null)}
                onMouseEnter={() => show(i)}
                onKeyDown={(event) => onKeyDown(event, i)}
                x={Math.floor(at / 7) * (cell + gap)}
                y={(at % 7) * (cell + gap)}
                width={cell}
                height={cell}
                rx={2}
                className={cn(levels[level(d.runs, max)].cell, 'outline-none hover:stroke-text/40 focus-visible:stroke-focus focus-visible:stroke-2')}
              />
            )
          })}
        </svg>
      </div>
      {tip && (
        <p
          role="tooltip"
          className={cn(surface, 'pointer-events-none absolute z-10 w-max max-w-64 -translate-x-1/2 -translate-y-full px-2.5 py-1.5 text-ui-sm font-medium')}
          style={{ left: tip.x, top: tip.y - 6 }}
        >
          {label(days[tip.index])}
        </p>
      )}
      <div className="flex flex-wrap items-center justify-between gap-2 text-ui-sm text-muted">
        <p>A day counts every session that was active at some point that day.</p>
        <p className="flex items-center gap-1">
          <span className="sr-only">Scale from fewer sessions to more sessions</span>
          <span aria-hidden className="mr-0.5">Fewer</span>
          {levels.map((l) => <Swatch key={l.swatch} fill={cn('size-2.5', l.swatch)} />)}
          <span aria-hidden className="ml-0.5">More</span>
        </p>
      </div>
    </div>
  )
}
