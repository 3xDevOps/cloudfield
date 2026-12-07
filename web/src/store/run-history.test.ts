import { act, renderHook } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { api } from '@/lib/api'
import type { RunHistory, RunListParams, RunListResult } from '@/lib/types'
import { createRootStore, useStore } from '@/store'
import { readFinishedSince, readOlderRuns, readRunsByID, readSubsessions, useHeldRuns } from '@/store/run-history'
import { hydrate } from '@/store/sync'
import { leftFor } from '@/store/runs'
import { alice, bob, fakeApi, ownerCounts, run, runHistory, runsLeft, serverInfo, workspace } from '@/test/fixtures'

const done = (id: string, over = {}) => run({ id, status: 'merged', state: undefined, finished_at: '2026-08-14T11:00:00Z', ...over })

/** A server holding 10 finished sessions, 4 of them Alice's, and 3 archived ones, 1 Alice's; the rest are Bob's. */
function history(next?: string): RunHistory {
  return runHistory({
    next_before: next, finished: 10, archived: 3,
    owners: [ownerCounts(alice, { finished: 4, archived: 1 }), ownerCounts(bob, { finished: 6, archived: 2 })],
  })
}

function server(answer: (params: RunListParams) => RunListResult) {
  return vi.fn(async (params: RunListParams = {}) => answer(params))
}

describe('finished sessions arrive a page at a time', () => {
  it('counts what the server holds past the first page, in all and by owner', async () => {
    const store = createRootStore()
    const runList = server(() => ({
      runs: [run(), done('run_a'), done('run_b', { member_id: bob.id })],
      history: [history('1786705200000000000.run_b')],
    }))
    await hydrate(store, fakeApi({ runList }))

    expect(Object.keys(store.getState().runs)).toEqual(['run_1', 'run_a', 'run_b'])
    expect(store.getState().runsLeft[workspace.id]).toEqual({
      finished: 8, archived: 3, failed: 0, archivedFailed: 0,
      owners: { [alice.id]: { finished: 3, archived: 1, failed: 0, archivedFailed: 0 }, [bob.id]: { finished: 5, archived: 2, failed: 0, archivedFailed: 0 } },
      before: '1786705200000000000.run_b', read: false, archivedRead: false,
    })
    expect(runList).toHaveBeenCalledExactlyOnceWith({ top_level: true, ancestors: true })
  })

  it('reads the next page from where the last one ended, and the archived ones on their own', async () => {
    const store = createRootStore()
    const runList = server((params) => {
      if (params.archived) return { runs: [done('run_z', { archived_at: '2026-08-14T12:00:00Z' })], history: [history()] }
      if (params.before) return { runs: [done('run_c')], history: [history()] }
      return { runs: [run(), done('run_a')], history: [history('1.run_a')] }
    })
    const client = fakeApi({ runList })
    await hydrate(store, client)

    await readOlderRuns(store, workspace.id, false, client)
    expect(runList).toHaveBeenLastCalledWith({ workspace_id: workspace.id, archived: false, top_level: true, ancestors: true, before: '1.run_a' })
    expect(store.getState().runs.run_c?.status).toBe('merged')
    expect(store.getState().runsLeft[workspace.id]).toMatchObject({ finished: 8, owners: { [alice.id]: { finished: 2 } }, before: undefined, archivedRead: false })
    // Nothing older is left to ask for.
    await readOlderRuns(store, workspace.id, false, client)
    expect(runList).toHaveBeenCalledTimes(2)

    await readOlderRuns(store, workspace.id, true, client)
    expect(runList).toHaveBeenLastCalledWith({ workspace_id: workspace.id, archived: true, top_level: true, ancestors: true })
    expect(store.getState().runsLeft[workspace.id]).toMatchObject({ archived: 2, owners: { [alice.id]: { archived: 0 } }, archivedRead: true })

    // A re-read keeps the archived list a view had open.
    await hydrate(store, client)
    expect(store.getState().runs.run_z?.archived_at).toBe('2026-08-14T12:00:00Z')
    expect(store.getState().runsLeft[workspace.id]).toMatchObject({ archived: 2, archivedRead: true, before: '1.run_a' })
  })

  it('reads on past pages of other members\' rows until one brings a row of the chosen owner', async () => {
    const store = createRootStore()
    const left = (next: string) => runHistory({ next_before: next, finished: 10, owners: [ownerCounts(alice, { finished: 9 }), ownerCounts(bob, { finished: 1 })] })
    const runList = server((params) => {
      if (params.before === '1.run_a') return { runs: [done('run_b')], history: [left('2.run_b')] }
      if (params.before === '2.run_b') return { runs: [done('run_c')], history: [left('3.run_c')] }
      if (params.before === '3.run_c') return { runs: [done('run_d', { member_id: bob.id })], history: [left('4.run_d')] }
      return { runs: [run(), done('run_a')], history: [left('1.run_a')] }
    })
    const client = fakeApi({ runList })
    await hydrate(store, client)
    store.setState({ ownerFilter: bob.id })

    await readOlderRuns(store, workspace.id, false, client)
    expect(store.getState().runs.run_d?.status).toBe('merged')
    expect(store.getState().runsLeft[workspace.id]).toMatchObject({ owners: { [bob.id]: { finished: 0 } }, before: '4.run_d' })
    expect(runList).toHaveBeenCalledTimes(4)

    // None of Bob's is left, so one more click reads one page.
    await readOlderRuns(store, workspace.id, false, client)
    expect(runList).toHaveBeenCalledTimes(5)
  })

  it('drops a page that lands after the list was read again', async () => {
    const store = createRootStore()
    const page = Promise.withResolvers<RunListResult>()
    const runList = vi.fn((params: RunListParams = {}) =>
      params.before ? page.promise : Promise.resolve({ runs: [run(), done('run_a')], history: [history('1.run_a')] }))
    const client = fakeApi({ runList })
    await hydrate(store, client)
    const reading = readOlderRuns(store, workspace.id, false, client)
    await hydrate(store, client)
    page.resolve({ runs: [done('run_c')], history: [history()] })
    await reading

    expect(store.getState().runs.run_c).toBeUndefined()
    expect(store.getState().runsLeft[workspace.id].before).toBe('1.run_a')
  })

  it('reads a session a tab shows that the list left out', async () => {
    const store = createRootStore()
    store.getState().navigate('run', { runId: 'run_old' })
    const runList = server((params) => (params.ids ? { runs: [done('run_old')] } : { runs: [run()], history: [history('1.run_1')] }))
    await hydrate(store, fakeApi({ runList }))

    expect(runList).toHaveBeenLastCalledWith({ ids: ['run_old'], ancestors: true })
    expect(store.getState().runs.run_old?.status).toBe('merged')
    expect(store.getState().route.params.runId).toBe('run_old')
  })

  // A server from before pages answers every session whatever is asked, so asking it for some by ID would read them all again.
  it('asks a server that does not page for nothing more', async () => {
    const store = createRootStore()
    store.getState().navigate('run', { runId: 'run_gone' })
    const runList = server(() => ({ runs: [run(), done('run_a')] }))
    await hydrate(store, fakeApi({ runList }))

    expect(runList).toHaveBeenCalledTimes(1)
    expect(store.getState()).toMatchObject({ runsPaged: false, runsLeft: {} })
  })

  // A re-read lands while the active workspace's own page is on its way: the page is dropped, so it has to be asked for again.
  it('starts a page over once the list was read again, whatever read was under way', async () => {
    const store = createRootStore()
    const stale = Promise.withResolvers<RunListResult>()
    let pages = 0
    const runList = vi.fn((params: RunListParams = {}) => {
      if (!params.before) return Promise.resolve({ runs: [run(), done('run_a')], history: [history('1.run_a')] })
      return pages++ === 0 ? stale.promise : Promise.resolve({ runs: [done('run_c')], history: [history()] })
    })
    const client = fakeApi({ runList })
    await hydrate(store, client)
    const first = readOlderRuns(store, workspace.id, false, client)
    await hydrate(store, client)
    await readOlderRuns(store, workspace.id, false, client)
    expect(store.getState().runs.run_c?.status).toBe('merged')
    expect(store.getState().runsLeft[workspace.id]).toMatchObject({ before: undefined, read: true })

    stale.resolve({ runs: [done('run_stale')], history: [history('0.run_stale')] })
    await first
    expect(store.getState().runs.run_stale).toBeUndefined()
  })

  it('reads every finished session of every depth back to a time, for a view or an action that takes them all', async () => {
    const store = createRootStore()
    const at = (iso: string) => `${Date.parse(iso) * 1e6}`
    const runList = server((params) => {
      if (params.top_level) return { runs: [run(), done('run_a')], history: [history('9.run_a')] }
      if (!params.before) return { runs: [done('run_a'), done('run_b', { parent_run_id: 'run_1' })], history: [history(`${at('2026-08-14T10:00:00Z')}.run_b`)] }
      if (params.before.endsWith('.run_b')) return { runs: [done('run_c')], history: [history(`${at('2026-08-13T10:00:00Z')}.run_c`)] }
      return { runs: [done('run_d')], history: [history()] }
    })
    const client = fakeApi({ runList })
    await hydrate(store, client)

    // Lanes asks back to its window: the page that reaches past it is the last one read.
    await readFinishedSince(store, workspace.id, Date.parse('2026-08-14T00:00:00Z'), client)
    expect(runList).toHaveBeenLastCalledWith({ workspace_id: workspace.id, ancestors: true, before: `${at('2026-08-14T10:00:00Z')}.run_b` })
    expect(Object.keys(store.getState().runs)).toEqual(['run_1', 'run_a', 'run_b', 'run_c'])
    await readFinishedSince(store, workspace.id, Date.parse('2026-08-14T00:00:00Z'), client)
    expect(runList).toHaveBeenCalledTimes(3)

    // Archive finished sessions asks for all of them, and a second ask reads nothing more.
    await Promise.all([readFinishedSince(store, workspace.id, -Infinity, client), readFinishedSince(store, workspace.id, -Infinity, client)])
    expect(runList).toHaveBeenCalledTimes(4)
    expect(store.getState().runs.run_d?.status).toBe('merged')
    // Of the 10 rows the server counts, run_a, run_c and run_d are held; run_b is a subsession, which is no row.
    expect(store.getState().runsLeft[workspace.id]).toMatchObject({ finished: 7 })
  })

  it('keeps the whole task once read, and counts a finished session read on its own', async () => {
    const store = createRootStore()
    const row = done('run_a', { task: 'port the ledger', task_bytes: 4096 })
    await hydrate(store, fakeApi({ runList: server(() => ({ runs: [row], history: [history('1.run_a')] })) }))
    expect(store.getState().runs.run_a.task_bytes).toBe(4096)

    store.getState().upsertRun({ ...row, task: 'port the ledger and its reports', task_bytes: undefined })
    store.getState().addRunPage([row], [history('1.run_a')], false)
    expect(store.getState().runs.run_a).toMatchObject({ task: 'port the ledger and its reports' })
    expect(store.getState().runs.run_a.task_bytes).toBeUndefined()

    store.getState().upsertRun(done('run_old', { archived_at: '2026-08-01T00:00:00Z' }))
    expect(store.getState().runsLeft[workspace.id]).toMatchObject({ finished: 9, archived: 2, owners: { [alice.id]: { archived: 0 } } })
  })
})

describe('leftFor', () => {
  const names = { members: { [alice.id]: alice, [bob.id]: bob }, mergedInto: { mem_bob_old: bob.id } }
  const left = runsLeft({
    finished: 9, failed: 2,
    owners: { [alice.id]: { finished: 4, archived: 0, failed: 1, archivedFailed: 0 }, [bob.id]: { finished: 3, archived: 0, failed: 0, archivedFailed: 0 }, mem_bob_old: { finished: 2, archived: 0, failed: 1, archivedFailed: 0 } },
  })

  it('counts a member\'s sessions with those of every id merged into them', () => {
    expect(leftFor(left, bob.id, names)).toEqual({ finished: 5, archived: 0, failed: 1, archivedFailed: 0 })
    expect(leftFor(left, 'mem_gone', names)).toEqual({ finished: 0, archived: 0, failed: 0, archivedFailed: 0 })
    expect(leftFor(left, '', names)).toMatchObject({ finished: 9, failed: 2 })
  })

  it('counts the viewer\'s own from an older server, which counts no other owner, and everyone\'s for a teammate', () => {
    const store = createRootStore()
    store.setState({ info: { ...serverInfo, member: alice }, members: names.members })
    store.getState().setRuns([], [runHistory({ finished: 10, finished_mine: 4, failed: 3, failed_mine: 1 })])
    const left = () => store.getState().runsLeft[workspace.id]
    expect(leftFor(left(), alice.id, names)).toEqual({ finished: 4, archived: 0, failed: 1, archivedFailed: 0 })
    expect(leftFor(left(), bob.id, names)).toMatchObject({ finished: 10, failed: 3 })
    expect(leftFor(left(), '', names)).toMatchObject({ finished: 10, failed: 3 })

    store.getState().upsertRun(done('run_a', { status: 'failed' }))
    expect(leftFor(left(), alice.id, names)).toEqual({ finished: 3, archived: 0, failed: 0, archivedFailed: 0 })
    expect(leftFor(left(), bob.id, names)).toMatchObject({ finished: 9, failed: 2 })
  })
})

describe('a session with more finished subsessions than the store holds', () => {
  const child = (id: string, over = {}) => done(id, { parent_run_id: 'run_1', ...over })
  const lead = (finished: number, failed: number, next?: string) => run({ subsessions: { finished, failed, next_before: next } })

  it('counts the ones the server holds beyond those it sent', async () => {
    const store = createRootStore()
    // The lead keeps one finished subsession's sandbox, so that one is sent with it.
    const runList = server(() => ({ runs: [lead(300, 12), child('run_kept', { status: 'failed' })], history: [history()] }))
    await hydrate(store, fakeApi({ runList }))

    expect(store.getState().runs.run_1.subsessionsLeft).toEqual({ finished: 299, failed: 11, before: undefined, read: false })
    // A subsession is no row of Finished: the workspace's count is of rows.
    expect(store.getState().runsLeft[workspace.id]).toMatchObject({ finished: 10 })
  })

  it('reads them a page at a time from where the last page ended', async () => {
    const store = createRootStore()
    const runList = server((params) => {
      if (!params.parents) return { runs: [lead(3, 1)], history: [history()] }
      return params.before
        ? { runs: [lead(3, 1), child('run_c')] }
        : { runs: [lead(3, 1, '7.run_b'), child('run_a', { status: 'interrupted' }), child('run_b')] }
    })
    const client = fakeApi({ runList })
    await hydrate(store, client)

    await readSubsessions(store, ['run_1'], client)
    expect(runList).toHaveBeenLastCalledWith({ parents: ['run_1'], ancestors: true })
    expect(store.getState().runs.run_1.subsessionsLeft).toEqual({ finished: 1, failed: 0, before: '7.run_b', read: true })
    await readSubsessions(store, ['run_1'], client)
    expect(runList).toHaveBeenLastCalledWith({ parents: ['run_1'], ancestors: true, before: '7.run_b' })
    expect(store.getState().runs.run_1.subsessionsLeft).toBeUndefined()
    expect(store.getState().runsLeft[workspace.id]).toMatchObject({ finished: 10 })
  })

  it('keeps the count through a subsession that finishes while held, and through any other read of the lead', async () => {
    const store = createRootStore()
    const working = run({ id: 'run_w', parent_run_id: 'run_1' })
    await hydrate(store, fakeApi({ runList: server(() => ({ runs: [lead(5, 0), working], history: [history()] })) }))

    store.getState().applyRunStatus('run_w', { to: 'merged', status_seq: 9 }, '2026-08-14T12:00:00Z')
    store.getState().upsertRun(run({ title: 'renamed' }))
    expect(store.getState().runs.run_1).toMatchObject({ title: 'renamed', subsessionsLeft: { finished: 5, failed: 0 } })

    // A later answer counts the one that finished, which the store holds.
    store.getState().addRuns([lead(6, 0)])
    expect(store.getState().runs.run_1.subsessionsLeft).toMatchObject({ finished: 5 })
  })

  // A view that draws subsessions as cards counts failures of every depth: the server's count less each one read, by any read.
  it('counts the failed sessions of every depth it has not read', async () => {
    const store = createRootStore()
    const counted = {
      ...history('1.run_f'), failed: 5, archived_failed: 2,
      owners: [ownerCounts(alice, { finished: 4, archived: 1, failed: 2, archived_failed: 1 }), ownerCounts(bob, { finished: 6, archived: 2, failed: 3, archived_failed: 1 })],
    }
    const runList = server((params) => {
      if (params.parents) return { runs: [lead(3, 2, '7.run_b'), child('run_a', { status: 'failed', member_id: bob.id }), child('run_b')] }
      if (params.ids) return { runs: [done('run_old', { status: 'interrupted', archived_at: '2026-08-01T00:00:00Z' })] }
      return { runs: [lead(3, 2), done('run_f', { status: 'failed' })], history: [counted] }
    })
    const client = fakeApi({ runList })
    await hydrate(store, client)
    expect(store.getState().runsLeft[workspace.id]).toMatchObject({ failed: 4, archivedFailed: 2, owners: { [alice.id]: { failed: 1, archivedFailed: 1 } } })

    // A failed subsession is no row, and one failure fewer to read.
    await readSubsessions(store, ['run_1'], client)
    expect(store.getState().runsLeft[workspace.id]).toMatchObject({ finished: 9, failed: 3, owners: { [alice.id]: { failed: 1 }, [bob.id]: { failed: 2 } } })
    await readRunsByID(store, ['run_old'], client)
    expect(store.getState().runsLeft[workspace.id]).toMatchObject({ failed: 3, archived: 2, archivedFailed: 1, owners: { [alice.id]: { archivedFailed: 0 } } })
  })

  it('lists an archived subsession on its own, as the server does', async () => {
    const store = createRootStore()
    const shelved = child('run_z', { archived_at: '2026-08-14T12:00:00Z' })
    const runList = server((params) => (params.archived ? { runs: [shelved], history: [history()] } : { runs: [lead(2, 0)], history: [history()] }))
    const client = fakeApi({ runList })
    await hydrate(store, client)
    await readOlderRuns(store, workspace.id, true, client)

    expect(store.getState().runs.run_1.subsessionsLeft).toMatchObject({ finished: 2 })
    expect(store.getState().runsLeft[workspace.id]).toMatchObject({ archived: 2 })
  })
})

describe('sessions a view names by ID', () => {
  it('are read from a server that pages, and again once a re-read has dropped them', async () => {
    const runList = vi.spyOn(api, 'runList').mockResolvedValue({ runs: [done('run_old')] })
    const ids = ['run_1', 'run_old']
    act(() => {
      useStore.setState({ hydrated: true })
      useStore.getState().setRuns([run()])
    })
    renderHook(() => useHeldRuns(ids))
    expect(runList).not.toHaveBeenCalled()

    act(() => useStore.getState().setRuns([run()], []))
    await vi.waitFor(() => expect(useStore.getState().runs.run_old?.status).toBe('merged'))
    expect(runList).toHaveBeenCalledExactlyOnceWith({ ids: ['run_old'], ancestors: true })

    // A reconnect re-reads the list, which holds only the first page again.
    act(() => useStore.getState().setRuns([run()], []))
    await vi.waitFor(() => expect(useStore.getState().runs.run_old?.status).toBe('merged'))
    expect(runList).toHaveBeenCalledTimes(2)
  })

  it('drop an answer from before an access change, and keep an open acknowledged while it was out', async () => {
    const ended = done('run_ended', { status: 'interrupted', finish_unopened: true })
    const answers: ((value: RunListResult) => void)[] = []
    vi.spyOn(api, 'runList').mockImplementation(() => new Promise((resolve) => answers.push(resolve)))
    act(() => {
      useStore.setState({ hydrated: true })
      useStore.getState().setRuns([run()], [history()])
    })
    renderHook(() => useHeldRuns(['run_ended']))
    await vi.waitFor(() => expect(answers).toHaveLength(1))
    act(() => useStore.getState().setRuns([run()], [history()]))
    await act(async () => answers[0]({ runs: [ended] }))
    expect(useStore.getState().runs.run_ended).toBeUndefined()

    await vi.waitFor(() => expect(answers).toHaveLength(2))
    act(() => useStore.getState().bumpWorkflowSignal('openedSeq', 'run_ended'))
    await act(async () => answers[1]({ runs: [ended] }))
    expect(useStore.getState().runs.run_ended?.finish_unopened).toBe(false)
  })

  it('keep the login a run.account event set when the row was read before the move', async () => {
    const store = createRootStore()
    const client = fakeApi({ runList: server((params) => (params.ids ? { runs: [run()] } : { runs: [run()], history: [history()] })) })
    await hydrate(store, client)
    store.getState().applyRunAccount('run_1', { account_member_id: alice.id, previous_account_member_id: alice.id, login: 'lgn-work0000001', login_name: 'work' })

    await readRunsByID(store, ['run_1'], client)
    expect(store.getState().runs.run_1).toMatchObject({ account_login: 'lgn-work0000001', account_login_name: 'work' })
  })
})
