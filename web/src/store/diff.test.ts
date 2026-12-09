import { describe, expect, it, vi } from 'vitest'
import { fakeApi, run } from '@/test/fixtures'
import { createRootStore } from '@/store'
import { anchorOf, anchorTree, readAnchors, readPersistedDiff, type Anchor } from '@/store/diff'

const at = (seq: number) => `2026-08-14T10:${String(seq).padStart(2, '0')}:00Z`
const steer = (seq: number, message: string, via?: string) => ({ seq, time: at(seq), type: 'workspace.timeline', actor_id: 'mem_a', payload: { kind: 'steer', message, via } })
const branch = (seq: number, commit: string, over: object = {}) => ({ seq, time: at(seq), type: 'git.branch', actor_id: '', payload: { branch: 'b', commit, previous: 'p', forced: false, ...over } })
const diff = (seq: number, payload: object) => ({ seq, time: at(seq), type: 'run.diff', payload: { files: [], ...payload } })
const message: Anchor = { kind: 'message', seq: 9, time: at(9), text: 'fix it', actorID: 'mem_a' }

describe('anchors', () => {
  it('are the messages people sent and the commits the session made', () => {
    expect(anchorOf(steer(3, ' make the header sticky\n', 'the Assistant'))).toEqual({ kind: 'message', seq: 3, time: at(3), text: 'make the header sticky', actorID: 'mem_a', via: 'the Assistant' })
    expect(anchorOf(branch(4, 'c0ffee'))).toEqual({ kind: 'commit', seq: 4, time: at(4), commit: 'c0ffee' })
  })

  it('leave out other timeline entries, an empty message, a new branch and an extra repo’s branch', () => {
    expect([
      steer(4, '  '),
      { ...steer(5, 'paused'), payload: { kind: 'pause' } },
      branch(6, 'c0ffee', { previous: '' }),
      branch(7, 'c0ffee', { repo: 'wsp_api' }),
    ].map(anchorOf)).toEqual(Array(4).fill(undefined))
  })

  it('merge history with live ones newest first, one entry per event, and page older while there is more', async () => {
    const store = createRootStore()
    const client = fakeApi()
    vi.mocked(client.workspaceTimeline)
      .mockResolvedValueOnce({ events: [steer(5, 'second'), branch(6, 'c0ffee')] as never, next_seq: 9, more: true, older_seq: 5 })
      .mockResolvedValueOnce({ events: [steer(2, 'first')] as never, next_seq: 9, more: false })
    store.getState().applyAnchors('run-1', [anchorOf(branch(6, 'c0ffee'))!, anchorOf(steer(8, 'third'))!])

    await readAnchors(store, client, run({ id: 'run-1' }))
    expect(client.workspaceTimeline).toHaveBeenCalledWith({ workspace_id: run().workspace_id, run_id: 'run-1', types: ['workspace.timeline', 'git.branch'], newest: true, limit: 200 })
    expect(store.getState().diffs['run-1'].anchors.map((anchor) => anchor.seq)).toEqual([8, 6, 5])

    await readAnchors(store, client, run({ id: 'run-1' }), true)
    expect(client.workspaceTimeline).toHaveBeenLastCalledWith(expect.objectContaining({ before_seq: 5 }))
    expect(store.getState().diffs['run-1'].anchors.map((anchor) => anchor.seq)).toEqual([8, 6, 5, 2])

    await readAnchors(store, client, run({ id: 'run-1' }), true)
    expect(client.workspaceTimeline).toHaveBeenCalledTimes(2)
  })

  it('read past a history page that holds none', async () => {
    const store = createRootStore()
    const client = fakeApi()
    vi.mocked(client.workspaceTimeline)
      .mockResolvedValueOnce({ events: [{ ...steer(7, 'noted'), payload: { kind: 'note', message: 'noted' } }] as never, next_seq: 9, more: true, older_seq: 7 })
      .mockResolvedValueOnce({ events: [steer(2, 'first')] as never, next_seq: 9, more: false })

    await readAnchors(store, client, run({ id: 'run-1' }))
    expect(client.workspaceTimeline).toHaveBeenLastCalledWith(expect.objectContaining({ before_seq: 7 }))
    expect(store.getState().diffs['run-1']).toMatchObject({ anchors: [{ seq: 2 }], history: { more: false } })
  })

  it('start at the last snapshot recorded before them, skipping an extra repo’s, a failed one and one that is not current', async () => {
    const client = fakeApi()
    vi.mocked(client.workspaceTimeline).mockResolvedValue({
      events: [
        diff(1, { tree: 'tree1' }),
        diff(2, { tree: 'tree2' }),
        diff(3, { tree: 'api', repo: 'wsp_api' }),
        diff(4, { history_gap: true, snapshot_error: 'too large' }),
        diff(5, { not_current: { since: at(5), error: 'git diff: exit status 128' } }),
      ] as never,
      next_seq: 9,
      more: false,
    })

    expect(await anchorTree(client, run({ id: 'run-1' }), message)).toBe('tree2')
    expect(client.workspaceTimeline).toHaveBeenCalledWith({ workspace_id: run().workspace_id, run_id: 'run-1', types: ['run.diff'], newest: true, limit: 50, before_seq: 9 })
  })

  it('read further back when a page holds no recorded snapshot, and start nowhere when the session had none by then', async () => {
    const client = fakeApi()
    vi.mocked(client.workspaceTimeline)
      .mockResolvedValueOnce({ events: [diff(7, { tree: 'api', repo: 'wsp_api' })] as never, next_seq: 9, more: true, older_seq: 7 })
      .mockResolvedValueOnce({ events: [diff(2, { tree: 'tree1' })] as never, next_seq: 9, more: false })
    expect(await anchorTree(client, run({ id: 'run-1' }), message)).toBe('tree1')
    expect(client.workspaceTimeline).toHaveBeenLastCalledWith(expect.objectContaining({ before_seq: 7 }))

    vi.mocked(client.workspaceTimeline).mockResolvedValueOnce({ events: [diff(7, { tree: 'api', repo: 'wsp_api' })] as never, next_seq: 9, more: false })
    expect(await anchorTree(client, run({ id: 'run-1' }), message)).toBe('')
  })

  it('say why when every snapshot before them failed', async () => {
    const client = fakeApi()
    vi.mocked(client.workspaceTimeline)
      .mockResolvedValueOnce({ events: [diff(6, { history_gap: true, snapshot_error: 'older' }), diff(7, { history_gap: true, snapshot_error: 'Snapshot input exceeded its retained capture limit' })] as never, next_seq: 9, more: true, older_seq: 6 })
      .mockResolvedValueOnce({ events: [], next_seq: 9, more: false })
    await expect(anchorTree(client, run({ id: 'run-1' }), message)).rejects.toThrow('Snapshot input exceeded its retained capture limit')

    vi.mocked(client.workspaceTimeline).mockResolvedValueOnce({ events: [diff(7, {})] as never, next_seq: 9, more: false })
    await expect(anchorTree(client, run({ id: 'run-1' }), message)).rejects.toThrow('the server recorded no tree for the snapshots before it')
  })
})

describe('the persisted diff', () => {
  it('dates the last snapshot that was current, unless a live one already has', async () => {
    const client = fakeApi()
    vi.mocked(client.workspaceTimeline).mockResolvedValue({
      events: [diff(1, { tree: 'tree1' }), diff(2, { not_current: { since: at(2), error: 'git diff: exit status 128' } })] as never,
      next_seq: 3,
      more: false,
    })
    const store = createRootStore()
    await readPersistedDiff(store, client, run({ id: 'run-1' }))
    expect(store.getState().diffs['run-1']).toMatchObject({ verifiedAt: at(1), persisted: { notCurrent: { since: at(2) } } })

    const live = createRootStore()
    live.getState().noteDiffSnapshot('run-1', { time: at(8), files: [], tree: 'tree8' })
    live.getState().noteDiffSnapshot('run-1', { time: at(9), files: [], notCurrent: { since: at(9), error: 'x' } })
    await readPersistedDiff(live, client, run({ id: 'run-1' }))
    expect(live.getState().diffs['run-1'].verifiedAt).toBe(at(8))
  })
})
