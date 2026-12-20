import { arrivalBetween, countWords, standingsOf, statusCounts } from '@/components/shell/status-counts'
import type { Run } from '@/lib/types'
import { useStore } from '@/store'
import { toRecord } from '@/store/runs'
import { sidebarGroups, stateContextOf } from '@/store/selectors'
import { run, serverInfo } from '@/test/fixtures'

const question = run({ id: 'run_ask', task: 'answer the schema question', status: 'needs-attention', state: 'needs-you', reason: 'needs input: Which schema?' })
const failed = run({ id: 'run_failed', task: 'ship the invoice export', status: 'needs-attention', state: 'failed', outcome_unseen: true })
const working = run({ id: 'run_work', task: 'rewrite the checkout flow' })
const finished = run({ id: 'run_work', task: 'rewrite the checkout flow', status: 'completed', state: 'finished', finish_unopened: true })
const restarted = run({ id: 'run_cut', task: 'migrate the settings pages', status: 'interrupted', state: '', finish_unopened: true, status_changed_at: new Date().toISOString() })

function groups(runs: Run[], merges = 0) {
  useStore.setState({ info: serverInfo, runs: Object.fromEntries(runs.map((r) => [r.id, toRecord(r)])) })
  return sidebarGroups({ workspace: '', owner: '', ctx: stateContextOf(useStore.getState(), Date.now()) }, merges)
}

describe('status counts', () => {
  it('counts what the Needs you tab counts, and the failures among it', () => {
    const listed = groups([question, failed, working], 1)
    expect(listed.find((group) => group.key === 'needs-you')?.count).toBe(3)
    expect(statusCounts(listed, 2)).toEqual({ needs: 5, failed: 1, working: 1 })
  })

  it('counts a session a server restart ended as needing you, not as failed', () => {
    const listed = groups([restarted])
    expect(statusCounts(listed, 0)).toEqual({ needs: 1, failed: 0, working: 0 })
    expect(arrivalBetween(standingsOf(groups([working])), standingsOf(groups([{ ...restarted, id: 'run_work' }])))).toMatchObject({ kind: 'needs', words: 'Needs you' })
  })

  it('counts nothing when nothing works or waits', () => {
    expect(statusCounts(groups([]), 0)).toEqual({ needs: 0, failed: 0, working: 0 })
    expect(countWords({ needs: 0, failed: 0, working: 0 })).toEqual([])
  })

  it('words each count by its number, most urgent first', () => {
    expect(countWords({ needs: 1, failed: 2, working: 3 }).map(({ count, noun }) => `${count} ${noun}`)).toEqual(['1 needs you', '2 failed', '3 working'])
    expect(countWords({ needs: 4, failed: 0, working: 1 }).map(({ noun }) => noun)).toEqual(['need you', 'working'])
  })
})

describe('arrivals', () => {
  it('names a session that starts needing you', () => {
    const before = standingsOf(groups([working]))
    const after = standingsOf(groups([{ ...working, status: 'needs-attention', state: 'needs-you', reason: 'needs input: Which schema?' }]))
    expect(arrivalBetween(before, after)).toMatchObject({ kind: 'needs', runId: 'run_work', title: 'rewrite the checkout flow', words: 'Needs you' })
  })

  it('names a session that finished, and one that failed before it', () => {
    const before = standingsOf(groups([working, { ...failed, state: 'working', status: 'running', outcome_unseen: false }]))
    const after = standingsOf(groups([finished, failed]))
    expect(arrivalBetween(before, after)).toMatchObject({ kind: 'failed', runId: 'run_failed', words: 'Failed' })
    expect(arrivalBetween(standingsOf(groups([working])), standingsOf(groups([finished])))).toMatchObject({ kind: 'finished', words: 'Finished' })
  })

  it('names nothing when nothing moved, or a finished session that was never seen working', () => {
    const same = standingsOf(groups([question, failed, working]))
    expect(arrivalBetween(same, standingsOf(groups([question, failed, working])))).toBeUndefined()
    expect(arrivalBetween(standingsOf(groups([])), standingsOf(groups([finished])))).toBeUndefined()
  })
})
