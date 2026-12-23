import { act, fireEvent, render, renderHook, screen, waitFor, within } from '@testing-library/react'
import { Square } from '@/components/icons'
import { RunCommandConfirmation } from '@/components/run-command-confirmation'
import { api } from '@/lib/api'
import type { Child, Run } from '@/lib/types'
import { ChildRuns, costText, useChildRunsItems } from '@/routes/run/child-runs'
import { ResumeChoice } from '@/routes/run/resume-action'
import { useStore } from '@/store'
import { touchChildren } from '@/store/child-touches'
import { useChildSettings } from '@/store/children'
import { toRecord } from '@/store/runs'
import { alice, bob, fakeApi, run, serverInfo, workspace } from '@/test/fixtures'

vi.mock('@/lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/lib/api')>()
  const { fakeApi } = await import('@/test/fixtures')
  return { ...actual, api: fakeApi() }
})

function setUp(runs: Run[], methods = ['*']) {
  useStore.setState({
    ...useStore.getInitialState(),
    info: serverInfo,
    members: { [alice.id]: alice, [bob.id]: bob },
    workspaces: { [workspace.id]: workspace },
    runs: Object.fromEntries(runs.map((item) => [item.id, toRecord(item)])),
    capabilities: { gateway: 'remote', methods, ws: [] },
  }, true)
  useChildSettings.setState({ settings: null, error: null })
}

function child(over: Partial<Child>): Child {
  return {
    run_id: 'run_c1', parent_run_id: 'run_1', root_run_id: 'run_1', purpose: 'adversarial review of auth',
    harness: 'codex', mode: 'acp', model: 'gpt-5.5', owner_member_id: alice.id, account_member_id: bob.id,
    state: 'working', created_at: '2026-08-14T10:03:00Z', ...over,
  }
}

describe('child run usage', () => {
  it('never shows $0 for unmetered runs', () => {
    expect(costText({ cost_usd: 0, metered_runs: 0, unmetered_runs: 3 })).toBe('Cost not reported')
    expect(costText({ cost_usd: 1.5, metered_runs: 2, unmetered_runs: 0 })).toBe('$1.50')
    expect(costText({ cost_usd: 1.5, metered_runs: 2, unmetered_runs: 1 })).toBe('At least $1.50: 1 session reports no cost')
  })

  it('lists descendants with their account and cost', async () => {
    const parent = run()
    setUp([parent, run({ id: 'run_c1', parent_run_id: 'run_1', account_member_id: bob.id, requested_account_member_id: alice.id })])
    const client = fakeApi({
      runChildren: vi.fn(async () => ({
        root_run_id: 'run_1',
        children: [
          child({ cost_usd: 0.42 }),
          child({ run_id: 'run_c2', parent_run_id: 'run_c1', purpose: 'second opinion', state: 'queued', account_member_id: alice.id, detached: true }),
        ],
        limits: { max_live: 8 },
        usage: {
          runs: 3, metered_runs: 2, unmetered_runs: 1, input_tokens: 12000, output_tokens: 3400, cost_usd: 1.42,
          by_account: [{ account_member_id: alice.id, runs: 1, cost_usd: 1 }, { account_member_id: bob.id, runs: 1, cost_usd: 0.42 }],
        },
      })),
    })
    render(<ChildRuns run={toRecord(parent)} inset={false} client={client} />)
    const list = await screen.findByRole('list', { name: /Subsessions of/ })
    const [first, second] = within(list).getAllByRole('listitem')
    expect(first.textContent).toContain("On Bob's account (fallback from Alice)")
    expect(first.textContent).toContain('$0.42')
    expect(second.textContent).toContain('Cost not reported')
    expect(within(second).getByText('Detached')).toBeDefined()
    expect(screen.getByText(/At least \$1\.42/)).toBeDefined()
    expect(screen.getByText('Alice $1.00, Bob $0.42')).toBeDefined()
    expect(screen.getByText('1 of 8 busy, 1 queued, 2 started')).toBeDefined()
  })

  it("names a subsession's login where it names its account", async () => {
    const parent = run()
    setUp([parent, run({ id: 'run_c1', parent_run_id: 'run_1', account_member_id: bob.id, account_login: 'lgn-console0001', account_login_name: 'console' })])
    const client = fakeApi({
      runChildren: vi.fn(async () => ({
        root_run_id: 'run_1',
        children: [child({})],
        limits: { max_live: 8 },
        usage: { runs: 1, metered_runs: 0, unmetered_runs: 1, input_tokens: 0, output_tokens: 0, cost_usd: 0, by_account: [] },
      })),
    })
    render(<ChildRuns run={toRecord(parent)} inset={false} client={client} />)
    const list = await screen.findByRole('list', { name: /Subsessions of/ })
    expect(within(list).getByRole('listitem').textContent).toContain("On Bob's account, login console")
  })

  it('rereads why a subsession stays open when only its parent hears of it, and shows what a kept checkout takes', async () => {
    const parent = run()
    setUp([parent, run({ id: 'run_c1', parent_run_id: 'run_1', status_seq: 7 })])
    let over: Partial<Child> = { state: 'finished', kept_open: 'it is protected' }
    const client = fakeApi({
      runChildren: vi.fn(async () => ({ root_run_id: 'run_1', children: [child(over)], limits: { max_live: 8 },
        usage: { runs: 1, metered_runs: 0, unmetered_runs: 1, input_tokens: 0, output_tokens: 0, cost_usd: 0, by_account: [] } })),
    })
    render(<ChildRuns run={toRecord(parent)} inset={false} client={client} />)
    await screen.findByText('Stays open: it is protected')
    over = { state: 'finished', kept_open: 'it has files that are not committed' }
    act(() => touchChildren('run_1'))
    await screen.findByText('Stays open: it has files that are not committed')
    over = { state: 'finished', kept_checkouts: [{ branch: 'cloudfield/a', reason: 'it holds files git ignores', bytes: 800157696 }, { branch: 'cloudfield/b', reason: 'a stash' }] }
    act(() => touchChildren('run_1'))
    await screen.findByText('Checkout kept (763.1 MiB on the server): it holds files git ignores')
    expect(screen.getByText('Checkout kept (size not measured): a stash')).toBeDefined()
  })

  it('keeps a failed read and its Retry in sight while folded, then counts what the read found', async () => {
    const parent = run()
    setUp([parent])
    useStore.setState({ detailsFolded: { 'details-subsessions': true } })
    const runChildren = vi.fn().mockRejectedValueOnce(new Error('run.children: store is closed')).mockResolvedValue({
      root_run_id: 'run_1',
      children: [child({})],
      limits: { max_live: 8 },
      usage: { runs: 2, metered_runs: 0, unmetered_runs: 2, input_tokens: 0, output_tokens: 0, cost_usd: 0, by_account: [] },
    })
    render(<ChildRuns run={toRecord(parent)} inset={false} client={fakeApi({ runChildren })} />)
    fireEvent.click(within(await screen.findByRole('alert')).getByRole('button', { name: 'Retry' }))
    expect(await screen.findByRole('button', { name: 'Subsessions 1' })).toBeDefined()
    expect(screen.queryByRole('alert')).toBeNull()
    expect(screen.queryByRole('list')).toBeNull()
  })

  it.each([
    [['needs-you', 'failed', 'working'], 'Subsessions 3 1 needs you'],
    [['needs-you', 'needs-you', 'failed'], 'Subsessions 3 2 need you'],
    [['failed', 'working', 'finished'], 'Subsessions 3 1 failed'],
    [['working', 'finished'], 'Subsessions 2'],
  ] as const)('says beside the count what a folded list of %s hides, and only while folded', async (states, name) => {
    const parent = run()
    setUp([parent])
    useStore.setState({ detailsFolded: { 'details-subsessions': true } })
    const client = fakeApi({
      runChildren: vi.fn(async () => ({
        root_run_id: 'run_1',
        children: states.map((state, i) => child({ run_id: `run_c${i}`, state })),
        limits: { max_live: 8 },
        usage: { runs: 4, metered_runs: 0, unmetered_runs: 4, input_tokens: 0, output_tokens: 0, cost_usd: 0, by_account: [] },
      })),
    })
    render(<ChildRuns run={toRecord(parent)} inset={false} client={client} />)
    fireEvent.click(await screen.findByRole('button', { name }))
    expect(screen.getByRole('button', { name: `Subsessions ${states.length}` })).toBeDefined()
  })

  it('shows a failed read with the server message and reads again on Retry', async () => {
    const parent = run()
    setUp([parent, run({ id: 'run_c1', parent_run_id: 'run_1' })])
    let answer!: (result: unknown) => void
    const runChildren = vi.fn()
      .mockRejectedValueOnce(new Error('run.children: server did not answer run.children within 1m0s'))
      .mockImplementationOnce(() => new Promise((resolve) => { answer = resolve }))
    render(<ChildRuns run={toRecord(parent)} inset={false} client={fakeApi({ runChildren })} />)
    const alert = await screen.findByRole('alert')
    expect(within(alert).getByText('server did not answer run.children within 1m0s')).toBeDefined()
    fireEvent.click(within(alert).getByRole('button', { name: 'Retry' }))
    // The read takes up to a minute to fail again: the button must say it is running.
    expect((await within(alert).findByRole('button', { name: 'Retrying…' }) as HTMLButtonElement).disabled).toBe(true)
    await act(async () => answer({
      root_run_id: 'run_1',
      children: [child({})],
      limits: { max_live: 8 },
      usage: { runs: 2, metered_runs: 0, unmetered_runs: 2, input_tokens: 0, output_tokens: 0, cost_usd: 0, by_account: [] },
    }))
    expect(await screen.findByRole('list', { name: /Subsessions of/ })).toBeDefined()
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('shows a disconnected subsession with why it stopped', async () => {
    const parent = run()
    setUp([parent, run({ id: 'run_c1', parent_run_id: 'run_1' })])
    const stopped = "enhanced session ended: the agent's ACP server exited with code 137"
    const client = fakeApi({
      runChildren: vi.fn(async () => ({
        root_run_id: 'run_1',
        children: [child({ state: 'disconnected', error: stopped })],
        limits: { max_live: 8 },
        usage: { runs: 2, metered_runs: 0, unmetered_runs: 2, input_tokens: 0, output_tokens: 0, cost_usd: 0, by_account: [] },
      })),
    })
    render(<ChildRuns run={toRecord(parent)} inset={false} client={client} />)
    const item = within(await screen.findByRole('list', { name: /Subsessions of/ })).getByRole('listitem')
    expect(item.textContent).toContain('Disconnected')
    expect(item.textContent).toContain(stopped)
  })

  it('shows a queued subsession the server had no room for as waiting, not failed', async () => {
    const parent = run()
    setUp([parent])
    const refused = 'scheduler: insufficient host memory headroom: 1288490188 available bytes; reserve 1717986918 bytes plus 536870912 bytes for this start and 0 bytes for starts in flight'
    const client = fakeApi({
      runChildren: vi.fn(async () => ({
        root_run_id: 'run_1',
        children: [child({ state: 'queued', error: refused }), child({ run_id: 'run_c2', state: 'failed', error: 'agent exited with code 1' })],
        limits: { max_live: 8 },
        usage: { runs: 3, metered_runs: 0, unmetered_runs: 3, input_tokens: 0, output_tokens: 0, cost_usd: 0, by_account: [] },
      })),
    })
    render(<ChildRuns run={toRecord(parent)} inset={false} client={client} />)
    const [waiting, failed] = within(await screen.findByRole('list', { name: /Subsessions of/ })).getAllByRole('listitem')
    expect(within(waiting).getByLabelText('Waiting to start')).toBeDefined()
    expect(waiting.textContent).not.toContain('Queued')
    const text = within(waiting).getByText(refused)
    expect(text.className).not.toContain('text-state-failed')
    fireEvent.click(within(waiting).getByRole('button', { name: 'Open Machines' }))
    expect(useStore.getState().route).toEqual({ name: 'settings', params: { section: 'machines' } })
    expect(within(failed).getByText('agent exited with code 1').className).toContain('text-state-failed')
  })

  it('offers no Open for a subsession that waits while the server tries it again', async () => {
    const parent = run()
    setUp([parent])
    const client = fakeApi({
      runChildren: vi.fn(async () => ({
        root_run_id: 'run_1',
        children: [child({ state: 'starting', error: 'scheduler: insufficient disk headroom' })],
        limits: { max_live: 8 },
        usage: { runs: 2, metered_runs: 0, unmetered_runs: 2, input_tokens: 0, output_tokens: 0, cost_usd: 0, by_account: [] },
      })),
    })
    render(<ChildRuns run={toRecord(parent)} inset={false} client={client} />)
    const [waiting] = within(await screen.findByRole('list', { name: /Subsessions of/ })).getAllByRole('listitem')
    expect(within(waiting).getByLabelText('Waiting to start')).toBeDefined()
    expect(within(waiting).getByText('The server tries it again until it has room, for up to 24 hours from the request.')).toBeDefined()
    expect(within(waiting).queryByRole('button', { name: 'Open' })).toBeNull()
  })
})

describe('Resume on a subsession row', () => {
  const listing = (children: Child[]) => fakeApi({
    runChildren: vi.fn(async () => ({
      root_run_id: 'run_1',
      children,
      limits: { max_live: 8 },
      usage: { runs: 1, metered_runs: 0, unmetered_runs: 1, input_tokens: 0, output_tokens: 0, cost_usd: 0, by_account: [] },
    })),
  })
  const sandboxServer = { ...serverInfo, features: ['sandbox'] }
  beforeEach(() => vi.clearAllMocks())

  it('shows without hover only where the subsession can resume, on a record read for the row', async () => {
    const parent = run()
    const ended = run({ id: 'run_c1', parent_run_id: 'run_1', status: 'completed', state: 'finished', sandbox: { state: 'none' } })
    setUp([parent, run({ id: 'run_c2', parent_run_id: 'run_1', sandbox: { state: 'awake' } })])
    useStore.setState({ info: sandboxServer, hydrated: true, runsPaged: true })
    vi.mocked(api.runList).mockResolvedValueOnce({ runs: [ended] })
    render(<ChildRuns run={toRecord(parent)} inset={false} client={listing([child({ state: 'ended' }), child({ run_id: 'run_c2' }), child({ run_id: 'run_c3', state: 'queued' })])} />)
    const [first, second, third] = within(await screen.findByRole('list', { name: /Subsessions of/ })).getAllByRole('listitem')
    fireEvent.click(await within(first).findByRole('button', { name: 'Resume' }))
    await waitFor(() => expect(api.runResume).toHaveBeenCalledWith('run_c1'))
    expect(api.runList).toHaveBeenCalledWith({ ids: ['run_c1', 'run_c3'], ancestors: true })
    expect(within(second).queryByRole('button', { name: 'Resume' })).toBeNull()
    expect(within(third).queryByRole('button', { name: 'Resume' })).toBeNull()
    expect(screen.queryByText(/Resume reopens this session only/)).toBeNull()
  })

  it('asks first under an ended parent, which says its ended subsessions stay ended', async () => {
    const parent = run({ status: 'merged', state: 'finished', sandbox: { state: 'none' } })
    setUp([
      parent,
      run({ id: 'run_c1', parent_run_id: 'run_1', status: 'abandoned', state: 'finished', sandbox: { state: 'none' } }),
      run({ id: 'run_c2', parent_run_id: 'run_1', status: 'completed', state: 'finished', detached: true, sandbox: { state: 'none' } }),
    ])
    useStore.setState({ info: sandboxServer })
    render(
      <>
        <ChildRuns run={toRecord(parent)} inset={false} client={listing([child({ state: 'ended' }), child({ run_id: 'run_c2', state: 'ended', detached: true })])} />
        <ResumeChoice />
      </>,
    )
    expect(await screen.findByText('Resume reopens this session only: its ended subsession stays ended until you resume it.')).toBeDefined()
    const [first] = within(screen.getByRole('list', { name: /Subsessions of/ })).getAllByRole('listitem')
    fireEvent.click(within(first).getByRole('button', { name: 'Resume' }))
    const dialog = await screen.findByRole('alertdialog', { name: 'Resume this subsession?' })
    expect(api.runResume).not.toHaveBeenCalled()
    fireEvent.click(within(dialog).getByRole('button', { name: 'Resume with its parent' }))
    await waitFor(() => expect(vi.mocked(api.runResume).mock.calls).toEqual([['run_1'], ['run_c1']]))
  })
})

describe('kill confirmation', () => {
  const confirmation = { title: 'Kill this session?', body: 'The agent stops immediately.', action: 'Kill session', stopsChildren: true }

  it('says unfinished child runs stop too', () => {
    const parent = run()
    setUp([
      parent,
      run({ id: 'run_c1', parent_run_id: 'run_1' }),
      run({ id: 'run_c2', parent_run_id: 'run_1', status: 'completed' }),
      run({ id: 'run_c3', parent_run_id: 'run_1', detached: true }),
    ])
    render(<RunCommandConfirmation run={toRecord(parent)} command={{ id: 'kill', label: 'Kill session', Icon: Square, confirm: confirmation, perform: () => {} }} onConfirm={vi.fn()} onClose={() => {}} />)
    const dialog = screen.getByRole('alertdialog')
    expect(within(dialog).getByText('Its unfinished subsession stops too, with any sessions it started.')).toBeDefined()
  })
})

describe('the subsessions items of the More menu', () => {
  const items = (over: Partial<Run>) => {
    const parent = run({ status: 'running', ...over })
    setUp([parent])
    return renderHook(() => useChildRunsItems(toRecord(parent))).result.current
  }

  it('offers only the change from the session\'s own setting', () => {
    expect(items({ children: 'on' }).map((item) => [item.label, item.description])).toEqual([['Turn off subsessions', 'New subsessions are refused; running ones continue.']])
    expect(items({ children: 'off' }).map((item) => item.label)).toEqual(['Allow subsessions'])
  })

  it('says once, above both items, that a session with no setting of its own follows Settings', () => {
    expect(items({}).map((item) => [item.heading, item.label, item.description])).toEqual([
      ['This session follows Settings > Subsessions', 'Allow subsessions', 'The agent may start other agents as subsessions.'],
      [undefined, 'Turn off subsessions', 'New subsessions are refused; running ones continue.'],
    ])
  })
})
