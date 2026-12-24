import { act, renderHook } from '@testing-library/react'
import type { Api } from '@/lib/api'
import type { Run, WaitCondition } from '@/lib/types'
import { useStore } from '@/store'
import { useFreshWaits } from '@/store/fresh-waits'
import { toRecord } from '@/store/runs'
import { fakeApi, run } from '@/test/fixtures'

const minute = 60_000
const ago = (minutes: number) => new Date(Date.now() - minutes * minute).toISOString()
const wait = (over: Partial<WaitCondition> = {}): WaitCondition => ({
  id: 'wat-1', revision: 1, spec: 'pr:acme/app#7:merged', kind: 'pr_merged', repo: 'acme/app', number: 7, state: 'pending', observed: {}, summary: '',
  created_at: ago(60), last_checked_at: ago(10), next_check_at: ago(5), consecutive_failures: 0, delivery_attempts: 0, expires_at: ago(-600), ...over,
})
const held = (id: string, over: Partial<Run> = {}) => run({ id, state: 'answered', wait_conditions: [wait()], ...over })

let hidden: { mockReturnValue: (hidden: boolean) => unknown; mockRestore: () => void }
beforeEach(() => {
  vi.useFakeTimers()
  hidden = vi.spyOn(document, 'hidden', 'get').mockReturnValue(true)
})
afterEach(() => {
  hidden.mockRestore()
  vi.useRealTimers()
})

/** Mounts the hook out of sight, so that the first pass is the first tick in sight. */
function watch(runs: Run[], over: Partial<Api>, paged = true) {
  useStore.setState({ ...useStore.getInitialState(), runsPaged: paged, runs: Object.fromEntries(runs.map((r) => [r.id, toRecord(r)])) }, true)
  const client = fakeApi(over)
  renderHook(() => useFreshWaits(client))
  hidden.mockReturnValue(false)
}
const pass = async (times = 1) => {
  for (let i = 0; i < times; i++) await act(() => vi.advanceTimersByTimeAsync(minute / 2))
}
const checkedAt = (id: string) => useStore.getState().runs[id]?.wait_conditions?.[0]?.last_checked_at

describe('useFreshWaits', () => {
  it('reads in one request the sessions whose copy misses a check, whatever the server says of their oldest read', async () => {
    const fresh = [wait({ last_checked_at: ago(0), next_check_at: ago(-5) })]
    const runList = vi.fn<Api['runList']>(async (params) => ({ runs: (params?.ids ?? []).map((id) => held(id, { wait_conditions: fresh })), history: [] }))
    watch([
      held('old'),
      held('reported', { state: 'waiting-ci', wait: { kind: 'condition', detail: 'x', verified_at: ago(1) } }),
      held('current', { wait_conditions: [wait({ next_check_at: ago(-60) })] }),
      held('timer', { wait_conditions: [wait({ kind: 'time' })] }),
      held('fired', { wait_conditions: [wait({ state: 'resolved' })] }),
      held('ended', { status: 'completed' }),
    ], { runList })
    await pass()
    expect(runList.mock.calls).toEqual([[{ ids: ['old', 'reported'], ancestors: true }]])
    expect(checkedAt('old')).toBe(fresh[0]!.last_checked_at)
    await pass(6)
    expect(runList).toHaveBeenCalledTimes(1)
  })

  it('asks again after a read that failed and one that came before the check, two minutes apart', async () => {
    const checked = '2026-01-01T00:00:00Z'
    const answers = [
      () => Promise.reject(new Error('server unreachable')),
      () => Promise.resolve({ runs: [held('late')], history: [] }),
      () => Promise.resolve({ runs: [held('late', { wait_conditions: [wait({ last_checked_at: checked, next_check_at: ago(-60) })] })], history: [] }),
    ]
    let asked = 0
    const runList = vi.fn<Api['runList']>(() => answers[asked++]!())
    watch([held('late')], { runList })
    await pass(4)
    expect(runList).toHaveBeenCalledTimes(1)
    await pass(4)
    expect(runList).toHaveBeenCalledTimes(2)
    await pass()
    expect(runList).toHaveBeenCalledTimes(3)
    expect(checkedAt('late')).toBe(checked)
  })

  it('asks for no more sessions than one request takes, and for the rest in the next pass', async () => {
    const runList = vi.fn<Api['runList']>(async () => ({ runs: [], history: [] }))
    watch(Array.from({ length: 101 }, (_, i) => held(`run_${i}`)), { runList })
    await pass(2)
    expect(runList.mock.calls.map(([params]) => params?.ids?.length)).toEqual([100, 1])
  })

  it('reaches every session when the first is due again before the last was asked', async () => {
    const runGet = vi.fn<Api['runGet']>(async (id) => held(id, { wait_conditions: [wait({ last_checked_at: ago(0.25), next_check_at: ago(-0.75) })] }))
    watch(['one', 'two', 'three', 'four', 'five'].map((id) => held(id)), { runGet }, false)
    await pass(6)
    expect(runGet.mock.calls.flat()).toEqual(['one', 'two', 'three', 'four', 'five', 'one'])
  })

  it('sends nothing once the page is hidden, to a server without pages too', async () => {
    let answer = () => {}
    const runGet = vi.fn<Api['runGet']>((id) => new Promise((resolve) => { answer = () => resolve(held(id)) }))
    watch([held('one'), held('two')], { runGet }, false)
    await pass()
    expect(runGet.mock.calls).toEqual([['one']])
    hidden.mockReturnValue(true)
    answer()
    await pass(6)
    expect(runGet).toHaveBeenCalledTimes(1)
    hidden.mockReturnValue(false)
    await pass(2)
    expect(runGet.mock.calls.slice(1)).toEqual([['two'], ['one']])
  })
})
