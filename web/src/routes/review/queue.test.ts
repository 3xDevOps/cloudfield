import type { StateContext } from '@/lib/needs-you'
import type { Run } from '@/lib/types'
import { reviewQueue, stillWorking } from '@/routes/review/queue'
import { toRecord } from '@/store/runs'
import { alice, bob, run, workspace } from '@/test/fixtures'

const finished = (id: string, minutesAgo: number, over: Partial<Run> = {}): Run => run({
  id,
  status: 'needs-attention',
  state: 'finished',
  reason: 'agent reported success',
  review: 'ready',
  status_changed_at: new Date(Date.parse('2026-08-14T12:00:00Z') - minutesAgo * 60_000).toISOString(),
  ...over,
})

function context(...runs: Run[]): StateContext {
  return {
    viewerID: alice.id,
    viewerRole: alice.role,
    members: { [alice.id]: alice, [bob.id]: bob },
    mergedInto: {},
    runs: Object.fromEntries(runs.map((r) => [r.id, toRecord(r)])),
    workspaces: { [workspace.id]: workspace },
    roomMessages: {},
    roomStatus: {},
    pausedRuns: {},
    startingRuns: {},
    endedItems: {},
    askItems: {},
    keptItems: {},
    serverOffset: 0,
    now: Date.parse('2026-08-14T12:00:00Z'),
  }
}

const ids = (rows: { run: { id: string } }[]) => rows.map((row) => row.run.id)

describe('reviewQueue', () => {
  it('lists reported successes newest first, live or ended, and keeps what was put off apart', () => {
    const ctx = context(
      finished('old', 90),
      finished('new', 5),
      finished('ended', 30, { status: 'completed', state: '', finished_at: '2026-08-14T11:30:00Z' }),
      finished('later', 2, { review: 'later' }),
    )
    const queue = reviewQueue(ctx, '')
    expect(ids(queue.ready)).toEqual(['new', 'ended', 'old'])
    expect(ids(queue.later)).toEqual(['later'])
  })

  it('leaves out work no person decides on here', () => {
    const ctx = context(
      finished('mine', 5),
      run({ id: 'working', status: 'running', state: 'working' }),
      finished('subsession', 4, { parent_run_id: 'mine' }),
      finished('accepted', 3, { status: 'completed', state: '', review: 'accepted', finished_at: '2026-08-14T11:57:00Z' }),
      finished('not-yet', 3, { review: undefined, review_changed_at: '2026-08-14T11:58:00Z' }),
      finished('archived', 3, { status: 'completed', state: '', finished_at: '2026-08-14T11:57:00Z', archived_at: '2026-08-14T11:59:00Z' }),
    )
    expect(ids(reviewQueue(ctx, '').ready)).toEqual(['mine'])
  })

  it('lists a teammate’s session for everyone, and only the chosen owner’s otherwise', () => {
    const ctx = context(finished('mine', 5), finished('theirs', 2, { member_id: bob.id }))
    expect(ids(reviewQueue(ctx, '').ready)).toEqual(['theirs', 'mine'])
    expect(ids(reviewQueue(ctx, alice.id).ready)).toEqual(['mine'])
  })

  it('names the sessions still working, not their subsessions', () => {
    const ctx = context(
      run({ id: 'working', status: 'running', state: 'working' }),
      run({ id: 'child', status: 'running', state: 'working', parent_run_id: 'working' }),
      finished('done', 5),
    )
    expect(ids(stillWorking(ctx, ''))).toEqual(['working'])
  })
})
