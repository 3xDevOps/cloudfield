import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { api } from '@/lib/api'
import type { Run } from '@/lib/types'
import '@/routes/review'
import { lookupRoute } from '@/routes/registry'
import { RunAgentContext } from '@/routes/run/agent-context'
import { useStore } from '@/store'
import { CoveredRoute } from '@/store/hooks'
import { toRecord } from '@/store/runs'
import { alice, bob, run, serverInfo, workspace } from '@/test/fixtures'
import { atViewport } from '@/test/viewport'

vi.mock('@/lib/api', async () => {
  const { fakeApi } = await import('@/test/fixtures')
  const actual = await vi.importActual<typeof import('@/lib/api')>('@/lib/api')
  return { ...actual, api: fakeApi() }
})
vi.mock('sonner', () => ({ toast: { success: vi.fn(), error: vi.fn(), info: vi.fn(), dismiss: vi.fn() } }))
// The diff and the agent's attach have their own tests; here they only need to be there.
vi.mock('@/routes/diff', () => ({ ChangesView: ({ runID }: { runID: string }) => <p>Changes of {runID}</p> }))
vi.mock('@/routes/run/session-host', () => ({
  RunSession: ({ children }: { children: React.ReactNode }) => <RunAgentContext value={{ agentName: 'Claude Code' } as never}>{children}</RunAgentContext>,
}))

const finished = (id: string, task: string, minutesAgo: number, over: Partial<Run> = {}): Run => run({
  id,
  task,
  status: 'needs-attention',
  state: 'finished',
  reason: 'agent reported success',
  review: 'ready',
  status_seq: 4,
  branch: `cloudfield/${id}`,
  base_branch: 'main',
  status_changed_at: new Date(Date.now() - minutesAgo * 60_000).toISOString(),
  ...over,
})

function seed(runs: Run[], over: Partial<ReturnType<typeof useStore.getState>> = {}) {
  useStore.setState({
    info: { ...serverInfo, member: alice, features: [...(serverInfo.features ?? []), 'sandbox'] },
    capabilities: { gateway: 'remote', methods: ['*'], ws: [] },
    members: { [alice.id]: alice, [bob.id]: bob },
    workspaces: { [workspace.id]: workspace },
    runs: Object.fromEntries(runs.map((r) => [r.id, toRecord(r)])),
    hydrated: true,
    hydrationError: null,
    predicting: {},
    closeConfirmation: null,
    singleKeyShortcuts: true,
    ownerFilter: '',
    route: { name: 'review', params: {} },
    ...over,
  })
}

function Page() {
  const route = useStore((s) => s.route)
  const View = lookupRoute(route.name)
  return View ? <View params={route.params} /> : <p>On {route.name}</p>
}

const row = (name: RegExp) => within(screen.getByRole('navigation', { name: 'Sessions to review' })).getByRole('button', { name })

beforeEach(() => {
  vi.mocked(api.runReview).mockClear()
  vi.mocked(api.runCloseCheck).mockImplementation(async (ids: string[]) => ids.map((run_id) => ({ run_id, warnings: [], merged_pull_request: false })))
})

describe('Review', () => {
  it('opens the newest session with what was asked and reported, and Mark complete closes it', async () => {
    seed([finished('run_old', 'Rename the billing webhooks', 50), finished('run_new', 'Add retry to the nightly export job', 5)])
    vi.mocked(api.workspaceTimeline).mockResolvedValue({
      events: [{ id: 'ev_1', seq: 1, time: '2026-08-14T10:00:00Z', workspace_id: workspace.id, run_id: 'run_new', actor_id: '', type: 'workspace.timeline', payload: { kind: 'report', outcome: 'success', summary: 'Retries three times with backoff.' } }],
      next_seq: 2,
      more: false,
    })
    render(<Page />)
    await waitFor(() => expect(useStore.getState().route).toEqual({ name: 'review', params: { runId: 'run_new' } }))
    expect(row(/Add retry to the nightly export job/).getAttribute('aria-current')).toBe('true')
    const result = screen.getByRole('article', { name: 'Add retry to the nightly export job' })
    expect(within(result).getByRole('region', { name: 'Task' }).textContent).toContain('Add retry to the nightly export job')
    await waitFor(() => expect(within(result).getByRole('region', { name: 'What it did' }).textContent).toContain('Retries three times with backoff.'))
    expect(within(result).getByText('Changes of run_new')).toBeTruthy()
    const finish = within(result).getByRole('region', { name: 'Finish' })
    expect(within(finish).getByRole('button', { name: 'Close…' })).toBeTruthy()
    expect(within(finish).getByRole('button', { name: 'Open pull request' })).toBeTruthy()
    fireEvent.click(await within(finish).findByRole('button', { name: 'Mark complete' }))
    await waitFor(() => expect(api.runReview).toHaveBeenCalledWith('run_new', 'complete'))
  })

  it('says why the report could not be read', async () => {
    seed([finished('run_new', 'Add retry to the nightly export job', 5)])
    vi.mocked(api.workspaceTimeline).mockRejectedValue(new Error('not permitted to read this workspace'))
    render(<Page />)
    expect((await screen.findByRole('alert')).textContent).toBe('Could not read the agent’s report: not permitted to read this workspace')
  })

  it('moves focus with the arrows, opens with Enter, and keeps what was put off below', async () => {
    seed([finished('run_a', 'First task', 5), finished('run_b', 'Second task', 10), finished('run_c', 'Put off task', 1, { review: 'later' })], { route: { name: 'review', params: { runId: 'run_a' } } })
    render(<Page />)
    const groups = screen.getAllByRole('region').filter((region) => ['To review', 'Kept for later'].includes(region.getAttribute('aria-label') ?? ''))
    expect(groups.map((group) => group.getAttribute('aria-label'))).toEqual(['To review', 'Kept for later'])
    row(/First task/).focus()
    fireEvent.keyDown(row(/First task/), { key: 'ArrowDown' })
    fireEvent.keyDown(row(/Second task/), { key: 'ArrowDown' })
    expect(document.activeElement).toBe(row(/Put off task/))
    expect(useStore.getState().route.params.runId).toBe('run_a')
    fireEvent.click(row(/Put off task/))
    expect(useStore.getState().route.params.runId).toBe('run_c')
  })

  it('opens the next and previous with J and K only while single-key shortcuts are on', () => {
    seed([finished('run_a', 'First task', 5), finished('run_b', 'Second task', 10)], { route: { name: 'review', params: { runId: 'run_a' } } })
    render(<Page />)
    const focus = vi.spyOn(HTMLElement.prototype, 'focus')
    fireEvent.keyDown(document.body, { key: 'j' })
    expect(useStore.getState().route.params.runId).toBe('run_b')
    expect(document.activeElement).toBe(row(/Second task/))
    // The list scrolls the opened row into view.
    expect(focus.mock.calls[focus.mock.contexts.indexOf(row(/Second task/))]).toEqual([])
    focus.mockRestore()
    fireEvent.keyDown(document.body, { key: 'k' })
    expect(useStore.getState().route.params.runId).toBe('run_a')
    act(() => useStore.setState({ singleKeyShortcuts: false }))
    fireEvent.keyDown(document.body, { key: 'j' })
    expect(useStore.getState().route.params.runId).toBe('run_a')
  })

  it('keeps a decided session open after it leaves the list', () => {
    seed([finished('run_a', 'First task', 5)], { route: { name: 'review', params: { runId: 'run_a' } } })
    render(<Page />)
    act(() => useStore.getState().patchRun('run_a', { status: 'completed', state: '', review: 'accepted', finished_at: new Date().toISOString() }))
    expect(screen.getByRole('article', { name: 'First task' })).toBeTruthy()
    expect(screen.getByText('Nothing else to review')).toBeTruthy()
    expect(useStore.getState().route.params.runId).toBe('run_a')
  })

  it('offers the session the list opens next once one is decided, not the viewer’s oldest', async () => {
    seed([
      finished('run_a', 'First task', 5),
      finished('run_bob', 'Bob’s task', 10, { member_id: bob.id }),
      finished('run_old', 'Oldest own task', 60, { review: 'later' }),
    ], { route: { name: 'review', params: { runId: 'run_a' } } })
    render(<Page />)
    act(() => useStore.getState().patchRun('run_a', { status: 'completed', state: '', review: 'accepted', finished_at: new Date().toISOString() }))
    const finish = within(screen.getByRole('article', { name: 'First task' })).getByRole('region', { name: 'Finish' })
    fireEvent.click(await within(finish).findByRole('button', { name: 'Next to review: Bob’s task' }))
    expect(useStore.getState().route).toEqual({ name: 'review', params: { runId: 'run_bob' } })
  })

  it('opens the chosen owner’s newest, or says there is nothing, when the owner filter hides the open one', () => {
    seed([finished('run_a', 'First task', 5), finished('run_bob', 'Bob’s task', 1, { member_id: bob.id })], { route: { name: 'review', params: { runId: 'run_bob' } } })
    render(<Page />)
    act(() => useStore.getState().setOwnerFilter(alice.id))
    expect(useStore.getState().route).toEqual({ name: 'review', params: { runId: 'run_a' } })
    expect(screen.getByRole('article', { name: 'First task' })).toBeTruthy()
    act(() => useStore.getState().patchRun('run_a', { status: 'completed', state: '', review: 'accepted', finished_at: new Date().toISOString() }))
    expect(screen.getByRole('article', { name: 'First task' })).toBeTruthy()
    act(() => useStore.getState().setOwnerFilter(bob.id))
    expect(useStore.getState().route).toEqual({ name: 'review', params: { runId: 'run_bob' } })
    act(() => useStore.getState().patchRun('run_bob', { status: 'completed', state: '', review: 'accepted', finished_at: new Date().toISOString() }))
    act(() => useStore.getState().setOwnerFilter(alice.id))
    expect(screen.queryByRole('article')).toBeNull()
    expect(screen.getByRole('heading', { name: 'Nothing to review' })).toBeTruthy()
  })

  it('leaves New session over an empty Review where it is when a session arrives to review', () => {
    seed([], { route: { name: 'launch', params: {} } })
    const View = lookupRoute('review')!
    render(<CoveredRoute.Provider value={{ name: 'review', params: {} }}><View params={{}} /></CoveredRoute.Provider>)
    act(() => useStore.getState().upsertRun(finished('run_new', 'Add retry to the nightly export job', 1)))
    expect(useStore.getState().route).toEqual({ name: 'launch', params: {} })
  })

  it('says there is nothing to review and names what is still working', () => {
    seed([run({ id: 'run_w', task: 'Fix the flaky login test', status: 'running', state: 'working' })])
    render(<Page />)
    expect(screen.getByRole('heading', { name: 'Nothing to review' })).toBeTruthy()
    const working = screen.getByRole('region', { name: /Still working/ })
    // Isolated, so a right-to-left title cannot turn the row and put the workspace first.
    expect(within(working).getByText('Fix the flaky login test').tagName).toBe('BDI')
    fireEvent.click(within(working).getByRole('button', { name: /Fix the flaky login test/ }))
    expect(useStore.getState().route).toEqual({ name: 'run', params: { runId: 'run_w' } })
  })

  it('shows the real error when the server cannot be reached', () => {
    seed([], { hydrated: false, hydrationError: 'dial tcp 127.0.0.1:2222: connection refused', streamDead: true })
    render(<Page />)
    expect(screen.getByRole('alert').textContent).toContain('dial tcp 127.0.0.1:2222: connection refused')
  })

  it('shows the list first on a phone, then the open session as its own screen', () => {
    const restore = atViewport(412, { pointer: 'coarse' })
    try {
      seed([finished('run_a', 'First task', 5)])
      render(<Page />)
      expect(screen.queryByRole('article')).toBeNull()
      fireEvent.click(screen.getByRole('button', { name: /First task/ }))
      expect(screen.getByRole('article', { name: 'First task' })).toBeTruthy()
      fireEvent.click(screen.getByRole('button', { name: 'Review' }))
      expect(useStore.getState().route).toEqual({ name: 'review', params: {} })
    } finally {
      restore(1280)
    }
  })
})
