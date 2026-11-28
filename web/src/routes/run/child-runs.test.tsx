import { act, fireEvent, render, screen, within } from '@testing-library/react'
import { RunCommandConfirmation } from '@/components/run-command-confirmation'
import type { Child, Run } from '@/lib/types'
import { ChildRuns, costText } from '@/routes/run/child-runs'
import { useStore } from '@/store'
import { useChildSettings } from '@/store/children'
import { toRecord } from '@/store/runs'
import { alice, bob, fakeApi, run, serverInfo, workspace } from '@/test/fixtures'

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
    render(<RunCommandConfirmation run={toRecord(parent)} confirmation={confirmation} onConfirm={vi.fn()} onClose={() => {}} />)
    const dialog = screen.getByRole('alertdialog')
    expect(within(dialog).getByText('Its unfinished subsession stops too, with any sessions it started.')).toBeDefined()
  })
})
