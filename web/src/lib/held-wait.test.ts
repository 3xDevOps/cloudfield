import { clockTime } from '@/lib/format'
import { presentRun, stateTitle, stateWords, toneOf } from '@/lib/status'
import type { Run, WaitCondition } from '@/lib/types'
import { toRecord } from '@/store/runs'
import { run, runRecords, stateContext } from '@/test/fixtures'

const now = Date.parse('2026-08-14T11:00:00Z')
const at = (minutes: number) => new Date(now + minutes * 60_000).toISOString()
const clock = (minutes: number) => clockTime(at(minutes), now)

const wait = (over: Partial<WaitCondition>): WaitCondition => ({
  id: 'wat-1', revision: 1, spec: 'checks:acme/app@release', kind: 'commit_checks', repo: 'acme/app', state: 'pending', observed: {}, summary: '',
  created_at: at(-20), last_checked_at: at(-1), source_checked_at: at(-1), next_check_at: at(1), consecutive_failures: 0, delivery_attempts: 0, expires_at: at(600), ...over,
})
const terminal = wait({ id: 'wat-t', spec: 'terminal:build:exited', kind: 'terminal_exited', repo: undefined, expires_at: at(900), observed: { command: 'make', started_at: at(-45) } })
const time = wait({ id: 'wat-c', spec: 'time:2h', kind: 'time', repo: undefined, summary: 'due at 13:00:00Z on 2026-08-14', last_checked_at: at(-20), expires_at: at(120) })

const verified = { kind: 'condition', detail: 'the condition', verified_at: at(-1) } as const
const show = (conditions: WaitCondition[], over: Partial<Run> = {}, others: Run[] = []) => {
  const ctx = stateContext({ now, runs: runRecords(...others) })
  return presentRun(toRecord(run({ status: 'needs-attention', state: 'waiting-ci', reason: 'CI', cause: 'report', wait: verified, wait_conditions: conditions, ...over })), ctx)
}
const plain = (text?: string) => text?.replaceAll('\u00a0', ' ')
const words = (...args: Parameters<typeof show>) => {
  const { label, detail, still } = stateWords(show(...args), undefined, now)
  return { label, detail: plain(detail), ...(still && { still: plain(still) }) }
}

describe('the line of a held wait', () => {
  const facts = `since ${clock(-20)} / checked 1m ago / deadline ${clock(600)}`

  it.each([
    [wait({}), `Waiting on checks for acme/app@release ${facts}`],
    [wait({ spec: 'checks:acme/app@0123456789abcdef0123456789abcdef01234567' }), `Waiting on checks for acme/app@01234567 ${facts}`],
    [wait({ spec: 'pr:acme/app#7:checks@3f9c2ab', kind: 'pr_checks', number: 7 }), `Waiting on checks for acme/app#7 ${facts}`],
    [wait({ spec: 'pr:acme/app#7:merged', kind: 'pr_merged', number: 7 }), `Waiting on acme/app#7 to merge ${facts}`],
    [wait({ spec: 'run:run_x:finished', kind: 'run_finished', repo: undefined, run_id: 'run_x' }), `Waiting on "Migrate the store" to finish ${facts}`],
    [wait({ spec: 'run:run_y:reported', kind: 'run_reported', repo: undefined, run_id: 'run_y' }), `Waiting on session run_y to report ${facts}`],
    [time, `Waiting until ${clock(120)} / since ${clock(-20)}`],
    [{ ...time, summary: 'check-back Cloudfield set while you wait on subsessions, due at 13:00:00Z on 2026-08-14' }, `Cloudfield wakes the agent to check at ${clock(120)} / waiting since ${clock(-20)}`],
    [terminal, `Awake because a command is running: make, since ${clock(-45)} / checked 1m ago / deadline ${clock(900)}`],
  ])('says what %o waits on, since when, when it was checked and its deadline', (condition, line) => {
    expect(words([condition], {}, [run({ id: 'run_x', title: 'Migrate the store' })]).detail).toBe(line)
  })

  it('shows the condition due first with how many more, and puts the command that keeps it awake before it', () => {
    const later = wait({ id: 'wat-2', spec: 'pr:acme/app#7:merged', kind: 'pr_merged', number: 7, expires_at: at(700) })
    const ended = wait({ id: 'wat-3', state: 'cancelled', expires_at: at(1) })
    expect(words([later, wait({}), ended]).detail).toBe(`Waiting on checks for acme/app@release (+1 more) ${facts}`)
    expect(words([wait({}), terminal]).detail).toBe(`Awake because a command is running: make, since ${clock(-45)} / +1 more wait / checked 1m ago / deadline ${clock(900)}`)
  })

  it.each([{ asleep_since: at(-5) }, { paused: true }, { sandbox: { state: 'none' as const } }])('never calls a session awake that is %o', (over) => {
    const shown = words([terminal], { state: 'answered', wait: undefined, ...over })
    expect(shown.still).toBe(`Still waiting on make in terminal build to exit since ${clock(-20)} / checked 1m ago / deadline ${clock(900)}`)
  })

  it('names no command to a member who may not read it', () => {
    expect(words([{ ...terminal, observed: {} }]).detail).toBe(`Awake because a command is running in terminal build / waiting since ${clock(-20)} / checked 1m ago / deadline ${clock(900)}`)
  })

  it('says only the kind of a wait whose target the server hides', () => {
    const line = "Only Ada and this session's own sessions' agents can read what a carried session writes."
    const hidden = { spec: line, repo: undefined, number: undefined, run_id: undefined, observed: {} }
    expect(words([wait(hidden)]).detail).toBe(`Waiting on a commit's checks ${facts}`)
    expect(words([wait({ ...hidden, kind: 'pr_merged' })]).detail).toBe(`Waiting on a pull request's merge ${facts}`)
    expect(words([wait({ ...hidden, kind: 'run_reported' })]).detail).toBe(`Waiting on another session's report ${facts}`)
    expect(words([{ ...terminal, ...hidden }]).detail).toBe(`Awake because a command is running in its terminal / waiting since ${clock(-20)} / checked 1m ago / deadline ${clock(900)}`)
  })

  it('shows the check of the condition itself, never the time of the server\'s oldest read', () => {
    expect(words([wait({ last_checked_at: at(-30) })]).detail).toContain('checked 30m ago')
    expect(words([wait({ last_checked_at: undefined })]).detail).toContain('not checked yet')
  })

  it('says since when the status is unknown instead of a check that found nothing', () => {
    const unknown = { kind: 'source_unknown', detail: 'the condition: status unknown', verified_at: at(-50) } as const
    const failing = wait({ consecutive_failures: 2, source_checked_at: at(-50), expires_at: at(800) })
    const shown = show([time, failing], { wait: unknown })
    expect(plain(stateWords(shown, undefined, now).detail)).toBe(
      `Waiting on checks for acme/app@release (+1 more) since ${clock(-20)} / status unknown since ${clock(-50)} / deadline ${clock(800)}`)
    expect(toneOf(shown)).toBe('wait-unknown')
    expect(words([wait({ consecutive_failures: 1, source_checked_at: undefined })], { wait: unknown }).detail).toContain(' / status never read / ')
    // Late, not failing: the server's words say what is not known.
    expect(words([wait({})], { wait: unknown }).detail).toBe(`Waiting on the condition: status unknown since ${clock(-50)}`)
  })

  it('keeps the server\'s words while a wake is on its way or the wait broke', () => {
    const resolved = wait({ id: 'wat-2', state: 'resolved', outcome: 'passed' })
    expect(words([wait({}), resolved]).detail).toBe('Waiting on the condition / checked 1m ago')
    expect(words([wait({})], { wait: { kind: 'system_fault', detail: 'the condition errored' } }).detail).toBe('Wait fault: the condition errored')
  })
})

describe('waits held beside another state', () => {
  const still = `Still waiting on checks for acme/app@release since ${clock(-20)} / checked 1m ago / deadline ${clock(600)}`

  it('keeps the reported state and reason, and says what it still waits on', () => {
    const answered = { state: 'answered', reason: 'Explained the retry', wait: undefined } as const
    const shown = show([wait({})], answered)
    expect(words([wait({})], answered)).toEqual({ label: 'Answered', detail: 'Explained the retry', still })
    expect(toneOf(shown)).toBe('ended')
    expect(plain(stateTitle(shown, at(-3), now))).toContain(`Answered since 3 minutes ago: Explained the retry. ${still}. Waiting since ${new Date(at(-20)).toLocaleString()}. Last checked ${new Date(at(-1)).toLocaleString()}. Deadline ${new Date(at(600)).toLocaleString()}.`)
    expect(words([terminal], answered).still).toBe(`Still waiting, awake because a command is running: make, since ${clock(-45)} / checked 1m ago / deadline ${clock(900)}`)
    expect(words([wait({})], { state: 'needs-you', reason: 'needs input: Which port?', wait: undefined })).toEqual({ label: 'Needs you', detail: 'Agent asks: Which port?', still })
    expect(words([wait({})], { state: 'finished', review: 'ready', reason: 'agent reported success', wait: undefined })).toEqual({ label: 'Finished: review', detail: undefined, still })
  })

  it('leaves out "Still" where the state is itself a wait', () => {
    const back = { ...time, summary: 'check-back Cloudfield set while you wait on subsessions, due at 13:00:00Z on 2026-08-14' }
    expect(words([back], { state: 'waiting-agents', cause: 'workers', reason: 'waiting for 1 subsession', wait: undefined })).toEqual({
      label: 'Waiting for 1 subsession', still: `Cloudfield wakes the agent to check at ${clock(120)} / waiting since ${clock(-20)}` })
  })

  it('names the check-back, not subsessions that may have ended', () => {
    const back = { ...time, summary: 'check-back Cloudfield set while you wait on subsessions, due at 13:00:00Z on 2026-08-14' }
    expect(words([back], { state: 'answered', reason: 'Compared them', wait: undefined }).still).toBe(`Still waiting on Cloudfield's check-back at ${clock(120)} / since ${clock(-20)}`)
  })

  it('reads a check-back whose summary the server hides as a time', () => {
    expect(words([{ ...time, summary: '' }]).detail).toBe(`Waiting until ${clock(120)} / since ${clock(-20)}`)
  })

  it('says nothing while the agent works or once the session ended', () => {
    expect(words([wait({})], { status: 'running', state: 'working', reason: undefined, wait: undefined }).still).toBeUndefined()
    expect(words([wait({})], { status: 'completed', state: undefined, wait: undefined }).still).toBeUndefined()
  })
})

it('says a session that waited on nothing left that its conditions ended', () => {
  const shown = show([], { wait: { kind: 'unverified', detail: 'every condition this session waited on has ended' } })
  expect(stateTitle(shown, at(-3), now)).toContain('Every condition it waited on has ended.')
  expect(stateTitle(shown, at(-3), now)).not.toContain('names no condition')
})
