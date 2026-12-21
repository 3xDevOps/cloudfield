import type * as React from 'react'
import { memo, useLayoutEffect, useRef } from 'react'
import { useReducedMotion } from '@/lib/hooks'
import { cn } from '@/lib/utils'

export type Tone =
  | 'working'
  | 'waiting'
  | 'wait-unknown'
  | 'wait-fault'
  | 'ended'
  | 'needs-you'
  | 'review'
  | 'failed'
  | 'interrupted'
  | 'disconnected'
  | 'done'
  | 'held'
  | 'closed'
  | 'paused'
  | 'neutral'

/** The twelve status marks, drawn in engineering/design-system/status-marks.md. */
export type Mark = 'slide' | 'start' | 'ask' | 'stall' | 'wait' | 'pause' | 'sleep' | 'reply' | 'finish' | 'check' | 'merge' | 'cross'

/** A notice can also warn, a tone no session state takes. */
export type NoticeTone = Tone | 'warning'

const classes: Record<NoticeTone, { text: string; soft: string }> = {
  working: { text: 'text-state-working', soft: 'bg-state-working-soft' },
  waiting: { text: 'text-muted', soft: 'bg-chrome' },
  'wait-unknown': { text: 'text-muted', soft: 'bg-chrome' },
  'wait-fault': { text: 'text-state-failed', soft: 'bg-state-failed-soft' },
  ended: { text: 'text-muted', soft: 'bg-chrome' },
  disconnected: { text: 'text-muted', soft: 'bg-chrome' },
  'needs-you': { text: 'text-state-needs-you', soft: 'bg-state-needs-you-soft' },
  review: { text: 'text-accent', soft: 'bg-accent-soft' },
  failed: { text: 'text-state-failed', soft: 'bg-state-failed-soft' },
  interrupted: { text: 'text-state-failed', soft: 'bg-state-failed-soft' },
  done: { text: 'text-state-done', soft: 'bg-state-done-soft' },
  held: { text: 'text-icon-faint', soft: 'bg-chrome' },
  closed: { text: 'text-muted', soft: 'bg-chrome' },
  paused: { text: 'text-state-paused', soft: 'bg-state-paused-soft' },
  neutral: { text: 'text-muted', soft: 'bg-chrome' },
  warning: { text: 'text-state-warning', soft: 'bg-state-warning-soft' },
}

export function toneClasses(tone: NoticeTone): { text: string; soft: string } {
  return classes[tone]
}

/** A tone's mark when the caller names none. A neutral tone names no state: its box stays, empty. */
const toneMarks: Record<Tone, Mark | undefined> = {
  working: 'slide',
  waiting: 'wait',
  'wait-unknown': 'wait',
  'wait-fault': 'wait',
  ended: 'reply',
  'needs-you': 'ask',
  review: 'finish',
  failed: 'cross',
  interrupted: 'cross',
  disconnected: 'sleep',
  done: 'check',
  held: 'check',
  closed: 'finish',
  paused: 'pause',
  neutral: undefined,
}

type Stroke = string | { d: string; opacity: number }

/**
 * Each moving part is its own <svg> layer, so only that box's `transform` animates and the compositor runs it.
 * Paths are in a 14px box with its centre at (7, 7). Working's mark is the tray of tiles below.
 */
const drawings: Record<Exclude<Mark, 'slide'>, { strokes: Stroke[]; motion?: string }[]> = {
  start: [{ strokes: ['M2.25 3.5V10.5'] }, { strokes: ['M4.75 7H12', 'M9.25 4.25L12 7L9.25 9.75'], motion: 'motion-safe:animate-mark-nudge' }],
  ask: [
    {
      strokes: ['M4.1 4.75C4.1 2.95 5.4 1.9 7 1.9C8.65 1.9 9.9 2.95 9.9 4.5C9.9 5.9 8.95 6.5 8 7.05C7.3 7.5 7 7.95 7 8.85', 'M7 11.4V11.9'],
      motion: 'origin-[50%_85%] motion-safe:animate-mark-nod',
    },
  ],
  stall: [{ strokes: ['M1.75 7H3L4.25 4L5.5 10L6.75 7H7.5', { d: 'M9.25 7H10', opacity: 0.55 }, { d: 'M11.75 7H12.25', opacity: 0.25 }] }],
  wait: [{ strokes: ['M3.5 2.5H10.5', 'M3.5 11.5H10.5', 'M4.5 2.5C4.5 5.5 7 5.75 7 7C7 8.25 4.5 8.5 4.5 11.5', 'M9.5 2.5C9.5 5.5 7 5.75 7 7C7 8.25 9.5 8.5 9.5 11.5'] }],
  pause: [{ strokes: ['M4.5 3.5V10.5', 'M9.5 3.5V10.5'] }],
  sleep: [{ strokes: ['M2.25 6.25H7.25L2.25 11.75H7.25', 'M8.25 2.5H11.75L8.25 6H11.75'] }],
  reply: [{ strokes: ['M11.5 11V8.75C11.5 7 10.25 6 8.5 6H3', 'M5.75 3.25L3 6L5.75 8.75'] }],
  finish: [{ strokes: ['M2 7H9.25', 'M6.5 4.25L9.25 7L6.5 9.75', 'M11.75 3.5V10.5'] }],
  check: [{ strokes: ['M1.5 7A5.5 5.5 0 1 1 12.5 7A5.5 5.5 0 1 1 1.5 7', 'M4.6 7.2L6.3 8.9L9.4 5.4'] }],
  merge: [{ strokes: ['M2.5 3.5C5.25 3.5 5.75 7 8.25 7H11.5', 'M2.5 10.5C5.25 10.5 5.75 7 8.25 7'] }],
  cross: [{ strokes: ['M3.5 3.5L10.5 10.5', 'M10.5 3.5L3.5 10.5'] }],
}

/**
 * A layer's box, colour and stroke are inline: a parent's `[&_svg]` size or colour rule, such as a row's or a
 * button's, must not reach them. The stroke is 0.9 + 0.05 x size px, in the 14px drawing's units.
 */
const layerStyles = {
  12: { width: '100%', height: '100%', color: 'inherit', strokeWidth: 1.75 },
  14: { width: '100%', height: '100%', color: 'inherit', strokeWidth: 1.6 },
  16: { width: '100%', height: '100%', color: 'inherit', strokeWidth: 1.4875 },
  20: { width: '100%', height: '100%', color: 'inherit', strokeWidth: 1.33 },
} satisfies Record<MarkSize, React.CSSProperties>

export type MarkSize = 12 | 14 | 16 | 20

export const markBoxes: Record<MarkSize, string> = { 12: 'size-3', 14: 'size-3.5', 16: 'size-4', 20: 'size-5' }

/** The tray's slots as quarters of the box, clockwise from the top left; the last starts empty. */
const slots = [[0, 0], [1, 0], [1, 1], [0, 1]] as const
/** At rest the tile on each of the first three slots: dimmest first, the newest brightest. */
const shades = ['var(--mark-tile-dim)', 'var(--mark-tile-mid)', '1']
const tileRadius: Record<MarkSize, number> = { 12: 0.5, 14: 0.5, 16: 1, 20: 1 }

/**
 * Working's mark: a 2 by 2 tray with one slot empty, a tile sliding into the gap each step. A tile is a quarter of the
 * box with its square 1px inside, so it moves a whole quarter by `transform` and rests on whole pixels. The three
 * tiles run one loop at different points in it. A mark that starts to move pins its tiles' start to the document
 * timeline's origin, so every live mark on a page steps in the same frame however late it mounted.
 */
function Tiles({ size, live }: { size: MarkSize; live: boolean }) {
  const ref = useRef<HTMLSpanElement>(null)
  const reduced = useReducedMotion()
  useLayoutEffect(() => {
    if (live) for (const animation of ref.current!.getAnimations({ subtree: true })) animation.startTime = 0
  }, [live, reduced])
  const quarter = size / 2
  const square = (x: number, y: number) => <rect key={`${x} ${y}`} x={x + 1} y={y + 1} width={quarter - 2} height={quarter - 2} rx={tileRadius[size]} />
  return (
    <span ref={ref} className="absolute inset-0">
      <svg viewBox={`0 0 ${size} ${size}`} fill="currentColor" style={{ width: '100%', height: '100%', color: 'inherit' }} className="absolute inset-0 opacity-track">
        {slots.map(([x, y]) => square(x * quarter, y * quarter))}
      </svg>
      {slots.slice(0, -1).map(([x, y], slot) => (
        <svg
          key={slot}
          viewBox={`0 0 ${quarter} ${quarter}`}
          fill="currentColor"
          style={{
            width: '50%',
            height: '50%',
            color: 'inherit',
            transform: `translate(${x * 100}%, ${y * 100}%)`,
            opacity: shades[slot],
            // A tile goes round all four slots in twelve steps; the one resting on slot s is 12 - 4s steps in.
            animationDelay: `calc(var(--duration-mark-slide) * -${(12 - 4 * slot) % 12})`,
          }}
          className={cn('absolute top-0 left-0', live && 'motion-safe:animate-mark-slide')}
        >
          {square(0, 0)}
        </svg>
      ))}
    </span>
  )
}

/**
 * A state's mark in the tone's colour: a few short strokes, or Working's tiles. Working, Starting and Needs you move
 * unless `still`, a state shown in the working colour that is not live work. With `label` it is the one copy of the
 * state and an image.
 */
export const StatusMark = memo(function StatusMark({
  tone,
  mark = toneMarks[tone],
  still = false,
  size = 14,
  label,
  className,
}: {
  tone: Tone
  mark?: Mark
  still?: boolean
  size?: MarkSize
  label?: string
  className?: string
}) {
  const live = !still && (tone === 'working' || tone === 'needs-you')
  const layers = mark && mark !== 'slide' ? drawings[mark] : []
  const moves = live && (mark === 'slide' || layers.some((layer) => layer.motion))
  // At rest the strokes share one svg in the flow, which paints with its row: a positioned layer per mark in a long
  // list multiplies the work of every repaint.
  const parts = moves ? layers : [{ strokes: layers.flatMap((layer) => layer.strokes), motion: undefined }]
  return (
    <span
      data-slot="status-mark"
      data-tone={tone}
      data-mark={mark}
      {...(label ? { role: 'img', 'aria-label': label } : { 'aria-hidden': true })}
      className={cn(
        'inline-block shrink-0',
        // A moving layer is composited. Clipped to the mark's box, it stops counting as overlapping all that paints
        // after it, which would otherwise each need a compositor layer and slow every repaint of the page. The clip
        // margin takes no calc() in Chromium, and an engine without it would cut the strokes, so it stays unclipped.
        moves && 'relative supports-[overflow-clip-margin:2px]:motion-safe:overflow-clip motion-safe:[overflow-clip-margin:2px]',
        mark === 'slide' && 'relative',
        markBoxes[size],
        tone === 'neutral' ? 'text-icon-faint' : classes[tone].text,
        className,
      )}
    >
      {mark === 'slide' ? <Tiles size={size} live={live} /> : mark && parts.map((layer, index) => (
        <svg
          key={index}
          viewBox="0 0 14 14"
          fill="none"
          stroke="currentColor"
          strokeLinecap="round"
          strokeLinejoin="round"
          style={layerStyles[size]}
          className={moves ? cn('absolute inset-0 overflow-visible', layer.motion) : 'block overflow-visible'}
        >
          {layer.strokes.map((stroke) => typeof stroke === 'string'
            ? <path key={stroke} d={stroke} />
            : <path key={stroke.d} d={stroke.d} opacity={stroke.opacity} />)}
        </svg>
      ))}
    </span>
  )
})

/**
 * A pill holding a state's mark and word. It is never a button: put the action beside it. `label` names the mark.
 * `folded`, where the row has no room for the word, closes it to a circle round the mark; the word stays for screen readers.
 */
export function StateBadge({
  tone,
  mark,
  still,
  label,
  title,
  folded = false,
  className,
  children,
}: {
  tone: Tone
  mark?: Mark
  still?: boolean
  label?: string
  title?: string
  folded?: boolean
  className?: string
  children: React.ReactNode
}) {
  return (
    <span
      data-slot="state-badge"
      data-tone={tone}
      title={title}
      className={cn(
        'inline-flex h-4.5 max-w-full min-w-0 shrink-0 items-center rounded-full text-ui-xs font-medium whitespace-nowrap',
        folded ? 'w-4.5 justify-center' : 'gap-1.25 pr-2 pl-1.5',
        classes[tone].text,
        classes[tone].soft,
        className,
      )}
    >
      <StatusMark tone={tone} mark={mark} still={still} size={12} label={label} />
      <span className={folded ? 'sr-only' : 'min-w-0 truncate'}>{children}</span>
    </span>
  )
}

/** Unread where no status mark leads: a short stroke, never a dot. With `label` it is the one copy of the words. */
export function UnreadMark({ label, className }: { label?: string; className?: string }) {
  return <span {...(label ? { role: 'img', 'aria-label': label } : { 'aria-hidden': true })} className={cn('h-0.5 w-2 shrink-0 rounded-full bg-accent', className)} />
}

export function StateLine({
  tone,
  mark,
  still,
  label,
  children,
  trailing,
  strong = tone === 'needs-you',
  title,
  className,
}: {
  tone: Tone
  mark?: Mark
  still?: boolean
  label?: string
  children: React.ReactNode
  trailing?: React.ReactNode
  /** Full-contrast text, for a row that asks the viewer to act. */
  strong?: boolean
  title?: string
  className?: string
}) {
  return (
    <span data-slot="state-line" title={title} className={cn('flex min-w-0 items-center gap-1.5 text-ui-sm', className)}>
      <StatusMark tone={tone} mark={mark} still={still} label={label} />
      <span className={cn('min-w-0 truncate', strong ? 'text-text' : 'text-muted')}>{children}</span>
      {trailing !== undefined && <span className="ml-auto shrink-0 text-muted tabular-nums">{trailing}</span>}
    </span>
  )
}
