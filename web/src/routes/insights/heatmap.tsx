import { useLayoutEffect, useRef, useState, type KeyboardEvent } from 'react'
import { useIsMobile } from '@/lib/breakpoints'
import { cn } from '@/lib/utils'
import { calendarDay, dayLabel, plural } from '@/routes/insights/model'
import { Swatch } from '@/routes/insights/activity-chart'

const levels = ['fill-chrome', 'fill-accent/25', 'fill-accent/50', 'fill-accent/75', 'fill-accent']
const gap = 2
const gutter = 30
const rows = ['Mon', '', 'Wed', '', 'Fri', '', '']

function level(runs: number, max: number): number {
  return runs === 0 ? 0 : Math.max(1, Math.ceil((runs / max) * 4))
}

function tipText(d: { date: string; runs: number }): string {
  const day = dayLabel(d.date, { weekday: 'long', month: 'long', day: 'numeric' })
  return `${d.runs === 0 ? 'No sessions' : plural(d.runs, 'session')} on ${day}`
}

export function Heatmap({ days }: { days: { date: string; runs: number }[] }) {
  const [focus, setFocus] = useState(() => days.length - 1)
  const [tip, setTip] = useState<{ index: number; x: number; y: number; left: number } | null>(null)
  const refs = useRef<(SVGRectElement | null)[]>([])
  const frame = useRef<HTMLDivElement>(null)
  const tipRef = useRef<HTMLDivElement>(null)
  // The tip is centred on its day, kept over the cells so the first and last weeks neither clip it nor cover the day names.
  useLayoutEffect(() => {
    if (!tip || !tipRef.current || !frame.current) return
    const half = tipRef.current.offsetWidth / 2
    const left = Math.min(Math.max(tip.x, gutter + half), frame.current.offsetWidth - half)
    if (left !== tip.left) setTip({ ...tip, left })
  }, [tip])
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
    const cellBox = refs.current[index]?.getBoundingClientRect()
    const box = frame.current?.getBoundingClientRect()
    if (!cellBox || !box) return
    const x = cellBox.left - box.left + cellBox.width / 2
    setTip({ index, x, y: cellBox.top - box.top, left: x })
  }
  const move = (index: number) => {
    if (index < 0 || index >= days.length) return
    setFocus(index)
    refs.current[index]?.focus()
    show(index)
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
    <div className="flex min-w-0 flex-col gap-2">
      <div ref={frame} className="relative min-w-0">
        <div className="min-w-0 overflow-x-auto" onScroll={() => setTip(null)}>
          <svg
            role="group"
            aria-label={`Sessions per day for 26 weeks: ${plural(active, 'active day')}, at most ${plural(max, 'session')} on one day. Use the arrow keys to read each day.`}
            width={width + gutter}
            height={7 * (cell + gap) + 14}
            viewBox={`-${gutter} -14 ${width + gutter} ${7 * (cell + gap) + 14}`}
            className="block"
            // A touch fires pointerleave as the finger lifts; a tapped day keeps its tip until the next tap, blur or scroll.
            onPointerLeave={(event) => event.pointerType !== 'touch' && setTip(null)}
          >
            {months.map((m) => (
              <text key={`${m.col}-${m.name}`} x={m.col * (cell + gap)} y={-4} aria-hidden className="fill-current text-ui-xs text-muted">
                {m.name}
              </text>
            ))}
            {rows.map((name, row) => name && (
              <text key={name} x={-4} y={row * (cell + gap) + cell / 2 + 4} textAnchor="end" aria-hidden className="fill-current text-ui-xs text-muted">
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
                  onFocus={() => setFocus(i)}
                  onBlur={() => setTip(null)}
                  onPointerEnter={() => show(i)}
                  onKeyDown={(event) => onKeyDown(event, i)}
                  x={Math.floor(at / 7) * (cell + gap)}
                  y={(at % 7) * (cell + gap)}
                  width={cell}
                  height={cell}
                  rx={2}
                  className={cn(levels[level(d.runs, max)], tip?.index === i ? 'stroke-text' : 'stroke-seam', 'outline-none focus-visible:stroke-accent focus-visible:stroke-2')}
                />
              )
            })}
          </svg>
        </div>
        {tip && (
          <div
            ref={tipRef}
            aria-hidden
            style={{ left: tip.left, top: tip.y - 6 }}
            className="pointer-events-none absolute z-10 -translate-x-1/2 -translate-y-full rounded-control border border-seam bg-raised px-2 py-1 text-ui-sm whitespace-nowrap text-text shadow-overlay"
          >
            {tipText(days[tip.index])}
          </div>
        )}
      </div>
      <div className="flex flex-wrap items-center justify-between gap-2 text-ui-sm text-muted">
        <p>A day counts every session that was active at some point that day.</p>
        <p className="flex items-center gap-1">
          <span className="sr-only">Scale from fewer sessions to more sessions</span>
          <span aria-hidden>Fewer</span>
          {levels.map((fill) => <Swatch key={fill} fill={fill} />)}
          <span aria-hidden>More</span>
        </p>
      </div>
    </div>
  )
}
