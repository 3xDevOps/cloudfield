import { clockTime, compactAge } from '@/lib/format'
import type { Run, WaitCondition } from '@/lib/types'

/** The pending condition a session's one line shows. */
export interface HeldWait {
  /** What the line says after "Waiting"; empty for a time. */
  on: string
  /** How many other conditions the session holds. */
  more: number
  since: string
  checkedAt?: string
  /** Its reads fail: since the last good one, or null when there was none. */
  unreadSince?: string | null
  deadline: string
  time?: 'set' | 'check-back'
  /** The running command that keeps the session awake; `command` and `startedAt` reach only the session's owner and admins. */
  awake?: { terminal?: string; command?: string; startedAt?: string }
}

// Mirrors readWaitTime in internal/watch/wait.go.
const checkBackPrefix = 'check-back Cloudfield set'

/** A time the server added so that a session waiting on its subsessions looks again. */
export const isCheckBack = (w: WaitCondition) => w.kind === 'time' && w.summary.startsWith(checkBackPrefix)

// Mirrors waitName in internal/scheduler/wait.go.
const kindName: Record<WaitCondition['kind'], string> = {
  pr_merged: "a pull request's merge",
  pr_checks: "a pull request's checks",
  commit_checks: "a commit's checks",
  run_finished: "another session's end",
  run_reported: "another session's report",
  terminal_exited: "a terminal command's exit",
  time: 'a set time',
}

/** What a condition is, in place of a target the server keeps from this reader (readWaitText in internal/sshd/run_wait.go). */
export function hiddenTarget(w: WaitCondition): string | undefined {
  const given = w.kind === 'run_finished' || w.kind === 'run_reported' ? w.run_id
    : w.kind === 'terminal_exited' ? w.spec.startsWith('terminal:')
      : w.kind === 'time' || w.repo
  return given ? undefined : kindName[w.kind]
}

export const terminalOf = (w: WaitCondition) => w.spec.split(':')[1] ?? w.spec

/** `release`, or a commit cut to 8 digits, with `repo` before it. */
export const commitOf = (w: WaitCondition, repo = w.repo) =>
  `${repo}@${w.spec.slice(w.spec.indexOf('@') + 1).replace(/^([0-9a-f]{8})[0-9a-f]{32}$/, '$1')}`

function target(w: WaitCondition, session: string): string {
  const hidden = hiddenTarget(w)
  if (hidden) return `on ${hidden}`
  switch (w.kind) {
    case 'pr_merged':
      return `on ${w.repo}#${w.number} to merge`
    case 'pr_checks':
      return `on checks for ${w.repo}#${w.number}`
    case 'commit_checks':
      return `on checks for ${commitOf(w)}`
    case 'run_finished':
      return `on ${session} to finish`
    case 'run_reported':
      return `on ${session} to report`
    case 'terminal_exited':
      return `on ${w.observed.command ? `${w.observed.command} in ` : ''}terminal ${terminalOf(w)} to exit`
    case 'time':
      return ''
    default:
      return `on ${w.spec}`
  }
}

const latest = (...times: (string | undefined)[]) =>
  times.filter((at) => at !== undefined).sort((a, b) => Date.parse(b) - Date.parse(a))[0]

const failing = (w: WaitCondition) => w.consecutive_failures > 0
// Mirrors unreadBound in internal/scheduler/wait.go: past it a terminal no longer keeps its session awake.
const unreadBound = 60 * 60 * 1000

const holdsAwake = (w: WaitCondition, now: number) =>
  w.kind === 'terminal_exited' && !(failing(w) && now - Date.parse(w.source_checked_at ?? w.created_at) > unreadBound)

export const pendingWaits = (run: Pick<Run, 'wait_conditions'>) => (run.wait_conditions ?? []).filter((w) => w.state === 'pending')

/**
 * The condition `run`'s line shows: a command that keeps it awake, else one that cannot be read when that is what the
 * server's wait says, else the one due first. `session` names a session it waits on.
 */
export function heldWait(run: Run, session: (id: string) => string, paused: boolean, now: number): HeldWait | undefined {
  const pending = pendingWaits(run).sort((a, b) => Date.parse(a.expires_at) - Date.parse(b.expires_at))
  const up = !paused && !run.asleep_since && (run.sandbox?.state ?? 'awake') === 'awake'
  const awake = up ? pending.find((w) => holdsAwake(w, now)) : undefined
  const w = awake ?? (run.wait?.kind === 'source_unknown' ? pending.find(failing) : undefined) ?? pending[0]
  if (!w) return undefined
  return {
    on: target(w, w.run_id ? session(w.run_id) : ''),
    more: pending.length - 1,
    since: w.created_at,
    // The server publishes no event for a check that changed nothing. Its wait's time is that of the oldest read among the conditions.
    checkedAt: latest(w.last_checked_at, run.wait?.verified_at),
    ...(failing(w) && { unreadSince: w.source_checked_at ?? null }),
    deadline: w.expires_at,
    ...(w.kind === 'time' && { time: isCheckBack(w) ? 'check-back' : 'set' }),
    ...(awake && { awake: { terminal: hiddenTarget(w) ? undefined : terminalOf(w), command: w.observed.command, startedAt: w.observed.started_at } }),
  }
}

/** Never breaks across lines, and a slash stays with the fact before it. */
const whole = (fact: string) => fact.replaceAll(' ', '\u00a0')
const facts = (...parts: (string | false)[]) => parts.filter(Boolean).join('\u00a0/ ')
const clock = (at: string, now: number) => whole(clockTime(at, now))

function checkedText(held: HeldWait, now: number): string {
  if (held.unreadSince === null) return 'status never read'
  if (held.unreadSince) return `status unknown since ${clock(held.unreadSince, now)}`
  const age = held.checkedAt && compactAge(held.checkedAt, now)
  if (!age) return 'not checked yet'
  return age === 'now' ? 'checked just now' : `checked ${age} ago`
}

/** `still`: the session reported another state and holds the wait beside it. */
export function heldLine(held: HeldWait, now: number, still = false): string {
  const waiting = still ? 'Still waiting' : 'Waiting'
  const more = held.more > 0 ? ` (+${held.more} more)` : ''
  const since = `since ${clock(held.since, now)}`
  const due = clock(held.deadline, now)
  if (held.time === 'check-back') {
    return still
      ? facts(`Still waiting on subsessions${more} ${since}`, `Cloudfield wakes the agent to check at ${due}`)
      : facts(`Cloudfield wakes the agent to check at ${due}${more}`, `waiting ${since}`)
  }
  if (held.time) return facts(`${waiting} until ${due}${more}`, since)
  const read = [checkedText(held, now), `deadline ${due}`].map(whole)
  if (!held.awake) return facts(`${waiting} ${held.on}${more} ${since}`, ...read)
  const { terminal, command, startedAt } = held.awake
  const why = `${still ? 'Still waiting, awake' : 'Awake'} because a command is running`
  return facts(
    command && startedAt ? `${why}: ${command}, since ${clock(startedAt, now)}` : `${why} in ${terminal ? `terminal ${terminal}` : 'its terminal'}`,
    !(command && startedAt) && `waiting ${since}`,
    held.more > 0 && `+${held.more} more ${held.more === 1 ? 'wait' : 'waits'}`,
    ...read,
  )
}

/** The exact times behind the line, for its tooltip. */
export function heldTimes(held: HeldWait): string {
  const exact = (at: string) => new Date(at).toLocaleString()
  return [
    held.awake?.startedAt && `Running since ${exact(held.awake.startedAt)}.`,
    `Waiting since ${exact(held.since)}.`,
    !held.time && held.checkedAt && `Last checked ${exact(held.checkedAt)}.`,
    `${held.time ? 'Due' : 'Deadline'} ${exact(held.deadline)}.`,
  ].filter(Boolean).join(' ')
}
