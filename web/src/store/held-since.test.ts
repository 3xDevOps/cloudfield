import { createRootStore } from '@/store'
import { toRecord } from '@/store/runs'
import { run } from '@/test/fixtures'

const heldAt = '2026-12-15T09:00:00Z'

describe('a session held for its owner', () => {
  it('shows its wait from the start of the hold through a status event with a new reason, and from the event once it runs', () => {
    const store = createRootStore()
    const held = run({ status: 'needs-attention', reason: 'sandbox did not start: a repository uses Git LFS', status_changed_at: heldAt, finished_at: null })
    store.setState({ runs: { [held.id]: toRecord(held) } })
    expect(store.getState().runs[held.id].stateChangedAt).toBe(heldAt)

    store.getState().applyRunStatus(held.id, {
      to: 'needs-attention', reason: 'sandbox did not start: git checkout failed', status_seq: 2, held_since: heldAt,
    }, '2026-12-15T10:30:00Z')
    expect(store.getState().runs[held.id].stateChangedAt).toBe(heldAt)

    store.getState().applyRunStatus(held.id, { to: 'running', state: 'working', status_seq: 3 }, '2026-12-15T10:40:00Z')
    expect(store.getState().runs[held.id].stateChangedAt).toBe('2026-12-15T10:40:00Z')
  })

  it('shows the stop\'s own time once a held session is stopped, failed or interrupted', () => {
    for (const to of ['abandoned', 'failed', 'interrupted'] as const) {
      const store = createRootStore()
      const held = run({ status: 'needs-attention', reason: 'sandbox did not start: a repository uses Git LFS', status_changed_at: heldAt, finished_at: null })
      store.setState({ runs: { [held.id]: toRecord(held) } })
      store.getState().applyRunStatus(held.id, { to, reason: 'killed', status_seq: 2 }, '2026-12-15T13:00:00Z')
      expect(store.getState().runs[held.id].stateChangedAt, to).toBe('2026-12-15T13:00:00Z')
    }
  })
})
