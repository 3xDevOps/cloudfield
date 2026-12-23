import { act, renderHook, waitFor } from '@testing-library/react'
import type { Api } from '@/lib/api'
import type { WaitCondition } from '@/lib/types'
import { useStore } from '@/store'
import { useFreshWaits } from '@/store/fresh-waits'
import { toRecord } from '@/store/runs'
import { fakeApi, run } from '@/test/fixtures'

const ago = (minutes: number) => new Date(Date.now() - minutes * 60_000).toISOString()
const wait = (over: Partial<WaitCondition> = {}): WaitCondition => ({
  id: 'wat-1', revision: 1, spec: 'pr:acme/app#7:merged', kind: 'pr_merged', repo: 'acme/app', number: 7, state: 'pending', observed: {}, summary: '',
  created_at: ago(60), last_checked_at: ago(10), next_check_at: ago(5), consecutive_failures: 0, delivery_attempts: 0, expires_at: ago(-600), ...over,
})

it('asks once for a check it misses, and never while the page is hidden', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const hidden = vi.spyOn(document, 'hidden', 'get').mockReturnValue(true)
  try {
    const late = run({ id: 'late', state: 'answered', wait_conditions: [wait()] })
    useStore.setState({ ...useStore.getInitialState(), runs: { late: toRecord(late) } }, true)
    // The server has not made the check yet either.
    const runGet = vi.fn<Api['runGet']>(async () => late)
    const client = fakeApi({ runGet })
    renderHook(() => useFreshWaits(undefined, client))
    await act(() => vi.advanceTimersByTimeAsync(60_000))
    expect(runGet).not.toHaveBeenCalled()
    hidden.mockReturnValue(false)
    await act(() => vi.advanceTimersByTimeAsync(5 * 60_000))
    expect(runGet).toHaveBeenCalledTimes(1)
  } finally {
    hidden.mockRestore()
    vi.useRealTimers()
  }
})

it('reads again only the sessions whose check time the server says nothing newer about', async () => {
  const runs = [
    run({ id: 'old', state: 'answered', wait_conditions: [wait()] }),
    run({ id: 'reported', state: 'waiting-ci', wait: { kind: 'condition', detail: 'x', verified_at: ago(4) }, wait_conditions: [wait()] }),
    run({ id: 'pinned', state: 'waiting-ci', wait: { kind: 'condition', detail: 'x', verified_at: ago(60) }, wait_conditions: [wait(), wait({ id: 'wat-2', kind: 'time' })] }),
    run({ id: 'current', state: 'answered', wait_conditions: [wait({ next_check_at: ago(-1) })] }),
    run({ id: 'timer', state: 'answered', wait_conditions: [wait({ kind: 'time' })] }),
    run({ id: 'fired', state: 'answered', wait_conditions: [wait({ state: 'resolved' })] }),
    run({ id: 'ended', status: 'completed', wait_conditions: [wait()] }),
  ]
  useStore.setState({ ...useStore.getInitialState(), runs: Object.fromEntries(runs.map((r) => [r.id, toRecord(r)])) }, true)
  const fresh = ago(0)
  const runGet = vi.fn<Api['runGet']>(async (id) => run({ id, state: 'answered', wait_conditions: [wait({ last_checked_at: fresh, next_check_at: ago(-5) })] }))
  const client = fakeApi({ runGet })
  const { unmount } = renderHook(() => useFreshWaits(undefined, client))
  await waitFor(() => expect(useStore.getState().runs.old?.wait_conditions?.[0]?.last_checked_at).toBe(fresh))
  expect(new Set(runGet.mock.calls.flat())).toEqual(new Set(['old', 'pinned']))
  unmount()

  renderHook(() => useFreshWaits('reported', client))
  await waitFor(() => expect(new Set(runGet.mock.calls.flat())).toEqual(new Set(['old', 'pinned', 'reported'])))
})
