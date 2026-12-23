import { useEffect, useRef, useState, type CSSProperties, type Ref } from 'react'
import { Box, Check, GitBranch, Wrench } from '@/components/icons'
import { inks } from '@/components/stream-field'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { useSecondClock } from '@/lib/clock'
import { formatDuration } from '@/lib/format'
import { prefersReducedMotion, useDelayed } from '@/lib/hooks'
import type { Run } from '@/lib/types'
import { cn } from '@/lib/utils'
import { useStore } from '@/store'
import { isTerminal, type RunRecord } from '@/store/runs'

interface TrackAgent {
  glyph: string
  name: string
}

/** The last checkpoint, the agent's own start. */
const agentCheckpoint = 3
/** How long a started agent may take to show its task before the session's page stops waiting for it, in ms. */
const firstMessageWait = 2000

// protocol.SandboxStep* of a first launch, by checkpoint.
const steps = ['Checking out the branch', 'Starting sandbox', 'Running setup', 'Starting the agent']

/**
 * The checkpoint a session's first start is at, null for one that has started. `starting`: its sandbox is up and its
 * agent is not. A server that names no step leaves it at the sandbox.
 */
export function checkpointOf(run: Pick<RunRecord, 'status' | 'sandbox'>, starting: boolean): number | null {
  if (run.status === 'queued') return 0
  if (run.status === 'provisioning') {
    const at = steps.indexOf(run.sandbox?.step ?? '')
    return at < 0 ? 1 : at
  }
  return run.status === 'running' && starting ? agentCheckpoint : null
}

type Times = (number | undefined)[]

/** When each step began and ended, in ms, each only where this window saw it. */
interface Clock {
  at: number
  starts: Times
  ends: Times
}

/** Kept past the page that started a session, so left early, its track goes on in the session with the same times. */
const clocks = new Map<string, Clock>()

const put = (times: Times, index: number, time: number): Times => Object.assign([...times], { [index]: time })

/** What this window saw of a session's steps, from `began`, the press of Launch, when the track shows right after it. */
function useSteps(id: string | undefined, at: number, began?: number): Clock {
  const [clock, setClock] = useState<Clock>(() => {
    const kept = id === undefined ? undefined : clocks.get(id)
    // Steps went by unwatched, so when they began and ended is not known.
    if (kept) return kept.at < at ? { ...kept, at } : kept
    const pressed = began !== undefined && (at === 0 || Date.now() - began < 1000)
    return pressed ? { at: 0, starts: [began], ends: [] } : { at, starts: [], ends: [] }
  })
  if (clock.at < at) {
    const now = Date.now()
    setClock({ at, starts: put(clock.starts, at, now), ends: put(clock.ends, clock.at, now) })
  }
  useEffect(() => {
    if (id !== undefined) clocks.set(id, clock)
  }, [id, clock])
  return clock
}

/**
 * The checkpoint an Enhanced session's own page shows, null when it shows none. A start seen here is at its agent until
 * the stream says the agent is live, and then stays, all passed, until the task's first message lands.
 */
export function useCheckpoint(run: RunRecord): number | null {
  const starting = useStore((s) => s.startingRuns[run.id] === true)
  const live = useStore((s) => s.acpSessions[run.id]?.live === true)
  const at = checkpointOf(run, starting)
  const [seen, setSeen] = useState(false)
  const [over, setOver] = useState(false)
  if (at !== null && !seen) setSeen(true)
  const waits = seen && !over && at === null
  const lapsed = useDelayed(waits && (live || run.status !== 'running'), firstMessageWait)
  if (waits && (lapsed || isTerminal(run.status) || (live && !run.task))) setOver(true)
  if (at !== null) return at
  return waits ? agentCheckpoint + Number(live) : null
}

/** The seconds since `since`, from the first one. */
function Elapsed({ since }: { since: number }) {
  const seconds = Math.floor((useSecondClock(true) - since) / 1000)
  return seconds > 0 && `${seconds}s`
}

const short = (ms: number) => (ms < 10_000 ? `${Math.max(0.1, ms / 1000).toFixed(1)}s` : formatDuration(ms))

/**
 * A session's start as four checkpoints on one line in the stream field's colours: its branch, its sandbox, the setup
 * and its agent. The way behind is drawn, the current runs along the way under way, and the way ahead is dashed. Each
 * checkpoint passed shows its time. Every part has its place from the start, so nothing moves as it goes on.
 */
export function LaunchTrack({ ref, id, at, began, agent, className }: {
  ref?: Ref<HTMLDivElement>
  /** The session, once it has one. */
  id?: string
  /** The checkpoint under way; past the last, all are passed. */
  at: number
  began?: number
  agent: TrackAgent
  className?: string
}) {
  const { starts, ends } = useSteps(id, at, began)
  // Passed before it showed here, a checkpoint has its check at once.
  const [first] = useState(at)
  const stops = [
    { name: 'Branch', doing: 'Checking out the branch', icon: <GitBranch /> },
    { name: 'Sandbox', doing: 'Starting the sandbox', icon: <Box /> },
    { name: 'Setup', doing: 'Running setup', icon: <Wrench /> },
    { name: agent.name, doing: `Starting ${agent.name}`, icon: <AgentGlyph agent={agent.glyph} colored={at >= agentCheckpoint} className={cn('size-4', at < agentCheckpoint && 'text-icon-faint')} /> },
  ]
  const time = (index: number) => {
    const from = starts[index]
    const to = ends[index]
    if (from === undefined) return null
    if (index === at) return <Elapsed since={from} />
    return index < at && to !== undefined ? short(to - from) : null
  }
  return (
    <div ref={ref} data-slot="launch-track" className={cn('launch-track', className)}>
      <ol aria-label="Starting the session">
        {stops.map(({ name, icon }, index) => (
          <li
            key={index}
            data-state={index < at ? 'done' : index === at ? 'active' : 'next'}
            aria-current={index === at ? 'step' : undefined}
            style={{ '--track-from': `var(${inks[index]})`, '--track-ink': `var(${inks[index + 1]})`, '--track-index': index } as CSSProperties}
          >
            <span aria-hidden className="launch-track-way">
              <i className="launch-track-fill" />
              {index === at && <i className="launch-track-flow animate-progress-sweep motion-reduce:hidden" />}
            </span>
            <span aria-hidden className="launch-track-stop">{index < at && index !== agentCheckpoint ? <Check className={cn(index >= first && 'animate-pop-in motion-reduce:animate-none')} /> : icon}</span>
            <span className={cn('mt-2 max-w-[calc(100%+--spacing(6))] truncate text-ui-sm transition-colors', index === at ? 'text-text' : 'text-muted')}>{name}</span>
            <span aria-hidden data-slot="launch-track-time" className="h-4 text-ui-xs text-muted tabular-nums">{time(index)}</span>
          </li>
        ))}
      </ol>
      <p role="status" className="sr-only">{stops[at]?.doing ?? `${agent.name} is ready`}</p>
    </div>
  )
}

/** A press of Launch: when, and the sessions there were. */
export interface Press {
  began: number
  known: Record<string, unknown>
}

/**
 * Where the launch under way is. The server answers a launch only once its sandbox is up, so its session is found
 * among yours by what was asked for, as it arrives. Its own component, so a step renders only it.
 */
export function PageTrack({ press, task, workspaceID, harness, mode, agent }: Pick<Run, 'task' | 'harness' | 'mode'> & { press: Press; workspaceID: string; agent: TrackAgent }) {
  const run = useStore((s) => Object.values(s.runs).find((run) => !press.known[run.id] && run.member_id === s.info?.member.id && !run.parent_run_id
    && run.workspace_id === workspaceID && run.harness === harness && run.mode === mode
    // A listed session holds only the start of a long task.
    && (run.task === task || (run.task_bytes !== undefined && task.startsWith(run.task)))))
  const live = useStore((s) => run !== undefined && s.acpSessions[run.id]?.live === true)
  const place = useRef<HTMLDivElement>(null)
  // A launch that is refused or ready at once keeps the heading.
  const shown = useDelayed(true)
  // The box sticks while the page scrolls, so Launch can be pressed with the heading's place out of sight.
  useEffect(() => {
    if (shown) place.current?.scrollIntoView({ block: 'nearest', behavior: prefersReducedMotion() ? 'auto' : 'smooth' })
  }, [shown])
  return shown && (
    <LaunchTrack ref={place} id={run?.id} at={run ? checkpointOf(run, !live) ?? agentCheckpoint + Number(live) : 0} began={press.began} agent={agent} className="animate-fade-in motion-reduce:animate-none" />
  )
}
