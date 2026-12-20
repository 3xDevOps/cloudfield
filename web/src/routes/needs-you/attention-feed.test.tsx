import { renderHook, waitFor } from '@testing-library/react'
import { api } from '@/lib/api'
import { useAttention, useAttentionFeed, useEndedRuns } from '@/routes/needs-you/attention'
import { useStore } from '@/store'
import { run, runRecords } from '@/test/fixtures'

vi.mock('@/lib/api', async (original) => ({
  ...(await original<typeof import('@/lib/api')>()),
  api: { attentionList: vi.fn(async () => ({ items: [] })), runList: vi.fn(async () => ({ runs: [] })) },
}))

describe('useAttentionFeed', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    useStore.setState({ capabilities: { gateway: 'remote', methods: ['*'], ws: [] } })
  })
  afterEach(() => vi.useRealTimers())

  it('reads the list once however many feeds are mounted', async () => {
    renderHook(() => {
      useAttentionFeed()
      useAttentionFeed()
    })
    await vi.advanceTimersByTimeAsync(300)
    expect(api.attentionList).toHaveBeenCalledTimes(1)
  })

  it.each(['openedSeq', 'prSeq'] as const)('reads the list again on %s for a listed session the store does not hold', async (signal) => {
    useStore.setState({ runs: {} })
    useAttention.setState({ items: [{ kind: 'ended', run_id: 'run_gone', workspace_id: 'wsp_1', title: 'gone', harness: 'claude', reason: 'Ended by a server restart before it finished · open it to see where it stopped' }] })
    renderHook(() => useAttentionFeed())
    await vi.advanceTimersByTimeAsync(300)
    vi.mocked(api.attentionList).mockClear()
    useStore.getState().bumpWorkflowSignal(signal, 'run_gone')
    await vi.advanceTimersByTimeAsync(300)
    expect(api.attentionList).toHaveBeenCalledTimes(1)
  })

  it('reads the list again when a held session shows its start request, with no reload', async () => {
    const held = run({ status: 'needs-attention', state: 'needs-you', outcome_unseen: false, finish_unopened: false })
    useStore.setState({ runs: {} })
    useStore.getState().upsertRun(held)
    renderHook(() => useAttentionFeed())
    await vi.advanceTimersByTimeAsync(300)
    vi.mocked(api.attentionList).mockClear()
    useStore.getState().upsertRun({ ...held, pending_inputs: [{ id: 'carry-start-1', session_id: 'cloudfield-carry', kind: 'permission', title: 'Start this session' }] })
    await vi.advanceTimersByTimeAsync(300)
    expect(api.attentionList).toHaveBeenCalledTimes(1)
  })

  it('reads the list again when a member opens a session the server ended', async () => {
    useStore.setState({ runs: runRecords(run({ status: 'interrupted', state: '', finish_unopened: true })) })
    renderHook(() => useAttentionFeed())
    await vi.advanceTimersByTimeAsync(300)
    vi.mocked(api.attentionList).mockClear()
    useStore.getState().applyFinishOpened('run_1')
    await vi.advanceTimersByTimeAsync(300)
    expect(api.attentionList).toHaveBeenCalledTimes(1)
  })

  it('reads the list again when a finished session starts to end, which writes no status', async () => {
    const finished = run({ status: 'needs-attention', state: 'finished', review: 'ready', outcome_unseen: false, finish_unopened: false })
    useStore.setState({ runs: runRecords(finished) })
    renderHook(() => useAttentionFeed())
    await vi.advanceTimersByTimeAsync(300)
    vi.mocked(api.attentionList).mockClear()
    useStore.getState().patchRun(finished.id, { sandbox: { state: 'ending', step: 'Saving work' } })
    await vi.advanceTimersByTimeAsync(300)
    expect(api.attentionList).toHaveBeenCalledTimes(1)
  })

  it('reads the list again when another refusal stops a session diff since the same time', async () => {
    const since = '2026-08-14T10:00:00Z'
    const refused = (error: string) => run({ checkout_refused: { since, error }, outcome_unseen: false, finish_unopened: false })
    useStore.setState({ runs: runRecords(refused('the object file a is cut short')) })
    useAttention.setState({ items: [] })
    renderHook(() => useAttentionFeed())
    await vi.advanceTimersByTimeAsync(300)
    vi.mocked(api.attentionList).mockClear()
    useStore.getState().upsertRun(refused('the object file b is cut short'))
    await vi.advanceTimersByTimeAsync(300)
    expect(api.attentionList).toHaveBeenCalledTimes(1)
  })
})

describe('useEndedRuns', () => {
  it('reads the list once when nothing has, then the ended sessions the store does not hold, with their parents', async () => {
    useStore.setState({ capabilities: { gateway: 'remote', methods: ['*'], ws: [] }, hydrated: true, runsPaged: true, runs: {} })
    useAttention.setState({ items: null })
    vi.mocked(api.attentionList).mockClear()
    vi.mocked(api.attentionList).mockResolvedValueOnce({
      items: [{ kind: 'ended', run_id: 'run_gone', workspace_id: 'wsp_1', title: 'gone', harness: 'claude', reason: 'Ended by a server restart before it finished · open it to see where it stopped' }],
    })
    renderHook(() => useEndedRuns())
    await waitFor(() => expect(api.runList).toHaveBeenCalledWith({ ids: ['run_gone'], ancestors: true }))
    expect(api.attentionList).toHaveBeenCalledTimes(1)
  })
})

it('gives the Needs you rule the ended items the list holds, in the server words', () => {
  const reason = 'Ended: failed before it finished · open it to see where it stopped'
  useAttention.setState({ items: [
    { kind: 'ended', run_id: 'run_gone', workspace_id: 'wsp_1', title: 'gone', harness: 'claude', reason },
    { kind: 'ready', run_id: 'run_done', workspace_id: 'wsp_1', title: 'done', harness: 'claude', reason: 'Finished: review the result' },
  ] })
  expect(useStore.getState().endedItems).toEqual({ run_gone: reason })
  useAttention.setState({ items: null })
  expect(useStore.getState().endedItems).toBeNull()
})
