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

  it('does not count or announce a session ended by a server restart', () => {
    const listed = groups([restarted])
    expect(statusCounts(listed, 0)).toEqual({ needs: 0, failed: 0, working: 0 })
    expect(arrivalBetween(standingsOf(groups([working])), standingsOf(groups([{ ...restarted, id: 'run_work' }])))).toBeUndefined()
  })

  it('keeps an interrupted parent open without counting an ignored child approval as work', () => {
    const ctx = stateContextOf(useStore.getState(), Date.now())
    ctx.viewerID = working.member_id
    const lead = toRecord({ ...working, status: 'needs-attention', state: 'waiting', reason: 'turn interrupted', cause: 'turn-end' })
    const request = { id: 'request', session_id: 'session', kind: 'permission' } as const
    const child = toRecord({ ...question, parent_run_id: lead.id, reason: 'turn ended without a report', pending_inputs: [request] })
    ctx.runs = { [lead.id]: lead, [child.id]: child }
    ctx.ignoredItems = { [child.id]: [{ kind: 'permission', request, run_id: child.id, workspace_id: child.workspace_id, title: child.task, harness: child.harness, reason: '' }] }
    const groups = sidebarGroups({ workspace: '', owner: '', ctx })
    expect(groups).toMatchObject([{ label: 'Open sessions', runs: [{ childRuns: { counts: { waiting: 1, done: 0 } } }] }])
    expect(statusCounts(groups, 0)).toEqual({ working: 0, needs: 0, failed: 0 })
  })

  it('keeps a hidden approval waiting without counting it as work', () => {
    const ctx = stateContextOf(useStore.getState(), Date.now())
    ctx.viewerID = question.member_id
    ctx.runs = { [question.id]: toRecord(question) }
    ctx.ignoredItems = { [question.id]: [{ kind: 'needs-input', run_id: question.id, workspace_id: question.workspace_id, title: question.task, harness: question.harness, reason: question.reason!, status_seq: question.status_seq }] }
    const rows = sidebarGroups({ workspace: '', owner: '', ctx })
    expect(rows[0]?.runs[0]?.reason).toContain('ignored on this device')
    expect(statusCounts(rows, 0)).toEqual({ needs: 0, failed: 0, working: 0 })
    ctx.runs[working.id] = toRecord({ ...working, parent_run_id: question.id })
    const family = sidebarGroups({ workspace: '', owner: '', ctx })
    expect(statusCounts(family, 0)).toEqual({ needs: 0, failed: 0, working: 1 })
    ctx.runs[working.id] = toRecord({ ...question, id: working.id, parent_run_id: question.id })
    ctx.ignoredItems[working.id] = [{ ...ctx.ignoredItems[question.id]![0]!, run_id: working.id }]
    expect(statusCounts(sidebarGroups({ workspace: '', owner: '', ctx }), 0).working).toBe(0)
  })

  it.each([
    ['disconnected', { state: 'disconnected', reason: 'enhanced session ended: eof' }],
    ['conversation', { state: 'waiting', mode: 'tui', conversation_error: 'the agent exited with code 1', reason: 'agent not running: the agent exited with code 1' }],
    ['needs-input', { state: 'needs-you', sandbox: { state: 'none', error: 'no space' }, reason: 'sandbox did not start: no space' }],
  ] as const)('does not count ignored %s as working', (kind, fields) => {
    const stopped = toRecord({ ...question, ...fields })
    const ctx = stateContextOf(useStore.getState(), Date.now())
    ctx.viewerID = stopped.member_id
    ctx.runs = { [stopped.id]: stopped }
    ctx.ignoredItems = { [stopped.id]: [{ kind, run_id: stopped.id, workspace_id: stopped.workspace_id, title: stopped.task, harness: stopped.harness, reason: fields.reason, status_seq: stopped.status_seq }] }
    const rows = sidebarGroups({ workspace: '', owner: '', ctx })
    expect(statusCounts(rows, 0)).toEqual({ needs: 0, failed: 0, working: 0 })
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

  it('announces the failure but not the completed session', () => {
    const before = standingsOf(groups([working, { ...failed, state: 'working', status: 'running', outcome_unseen: false }]))
    const after = standingsOf(groups([finished, failed]))
    expect(arrivalBetween(before, after)).toMatchObject({ kind: 'failed', runId: 'run_failed', words: 'Failed' })
    expect(arrivalBetween(standingsOf(groups([working])), standingsOf(groups([finished])))).toBeUndefined()
  })

  it('names nothing when nothing moved, or a finished session that was never seen working', () => {
    const same = standingsOf(groups([question, failed, working]))
    expect(arrivalBetween(same, standingsOf(groups([question, failed, working])))).toBeUndefined()
    expect(arrivalBetween(standingsOf(groups([])), standingsOf(groups([finished])))).toBeUndefined()
  })
})
