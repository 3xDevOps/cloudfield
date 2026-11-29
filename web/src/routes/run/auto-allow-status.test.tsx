import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type * as apiModule from '@/lib/api'
import { api } from '@/lib/api'
import type { Run } from '@/lib/types'
import { AutoAllowBadge, AutoAllowStatus } from '@/routes/run/auto-allow-status'
import { useStore } from '@/store'
import { useLaunchDefaults } from '@/store/launch-defaults'
import { alice, bob, run, serverInfo } from '@/test/fixtures'

vi.mock('@/lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof apiModule>()
  const { fakeApi } = await import('@/test/fixtures')
  return { ...actual, api: fakeApi() }
})

const on = (over: Partial<NonNullable<Run['auto_allow']>> = {}): Run => run({
  mode: 'acp', acp: true, launched_by: alice.id,
  auto_allow: { from: 'session', set_by: bob.id, set_at: '2026-11-29T10:00:00Z', source: 'card', client: 'dashboard', ...over },
})

beforeEach(() => {
  useStore.setState({
    info: { ...serverInfo, features: ['auto-allow'] },
    members: { [alice.id]: alice, [bob.id]: bob },
    capabilities: { gateway: 'remote', methods: ['*'], ws: ['events'] },
  })
  useLaunchDefaults.setState({ result: null, error: null })
})

afterEach(() => {
  useStore.setState(useStore.getInitialState(), true)
})

describe('a session Always allow covers', () => {
  it('says who turned it on, when and from where, and turns it off', async () => {
    const off = run({ mode: 'acp', acp: true, launched_by: alice.id })
    vi.mocked(api.runAutoAllowSet).mockResolvedValue(off)
    render(<AutoAllowStatus run={on()} />)
    expect(screen.getByText('Always allow on')).toBeDefined()
    expect(screen.getByText(/set on this session · turned on by Bob/)).toBeDefined()
    await userEvent.click(screen.getByRole('button', { name: 'Turn off in this session' }))
    expect(api.runAutoAllowSet).toHaveBeenCalledWith('run_1', 'off', 'on')
    await waitFor(() => expect(useStore.getState().runs.run_1?.auto_allow).toBeUndefined())
  })

  it('names the owner\'s setting and its parent session', () => {
    const { rerender } = render(<AutoAllowStatus run={on({ from: 'member', set_by: alice.id })} />)
    expect(screen.getByText(/from your setting · turned on by you/)).toBeDefined()
    expect(screen.getByText(/Your setting stays on for your other sessions/)).toBeDefined()
    rerender(<AutoAllowStatus run={on({ from: 'parent' })} />)
    expect(screen.getByText(/inherited from its parent session/)).toBeDefined()
    expect(screen.getByText(/Its parent session stays on/)).toBeDefined()
  })

  it('shows a choice whose member may not steer now as on and waiting, with the control to turn it off', () => {
    render(<><AutoAllowStatus run={on({ suspended: true })} /><AutoAllowBadge run={on({ suspended: true })} /></>)
    expect(screen.getByText('Always allow on, waiting')).toBeDefined()
    expect(screen.getByText(/Bob may not steer this session now, so its requests wait for a person/)).toBeDefined()
    expect(screen.getByRole('button', { name: 'Turn off in this session' })).toBeDefined()
    expect(screen.getByText('Always allow waiting')).toBeDefined()
    expect(screen.queryByText('Asks you')).toBeNull()
  })

  it('shows the refusal as the server words it', async () => {
    vi.mocked(api.runAutoAllowSet).mockRejectedValue(new Error('run.auto_allow.set: member bob may not steer session run_1'))
    const behind = on()
    vi.mocked(api.runGet).mockResolvedValue(run({ mode: 'acp', acp: true, launched_by: alice.id, auto_allow_off: 'session' }))
    render(<AutoAllowStatus run={behind} />)
    await userEvent.click(screen.getByRole('button', { name: 'Turn off in this session' }))
    expect((await screen.findByRole('alert')).textContent).toBe('run.auto_allow.set: member bob may not steer session run_1')
    // A refusal reads the session again, so a page that was behind catches up.
    await waitFor(() => expect(useStore.getState().runs.run_1?.auto_allow_off).toBe('session'))
  })

  it('offers its owner Follow my setting while the session asks and their setting is on', async () => {
    vi.mocked(api.launchDefaultsGet).mockResolvedValue({ revision: 0, defaults: {}, permission_prompts: { state: 'allow', set_at: '2026-11-28T10:00:00Z', sessions: 2 } })
    vi.mocked(api.runAutoAllowSet).mockResolvedValue(on({ from: 'member', set_by: alice.id }))
    render(<AutoAllowStatus run={run({ mode: 'acp', acp: true, launched_by: alice.id, auto_allow_off: 'session' })} />)
    await userEvent.click(await screen.findByRole('button', { name: 'Follow my setting' }))
    expect(api.runAutoAllowSet).toHaveBeenCalledWith('run_1', 'inherit', 'off')
  })

  it('puts a badge in the header only while it is on and the server has the feature', () => {
    const { rerender } = render(<AutoAllowBadge run={on()} />)
    expect(screen.getByText('Always allow on')).toBeDefined()
    rerender(<AutoAllowBadge run={run({ mode: 'acp', acp: true })} />)
    expect(screen.queryByText('Always allow on')).toBeNull()
    useStore.setState({ info: serverInfo })
    rerender(<AutoAllowBadge run={on()} />)
    expect(screen.queryByText('Always allow on')).toBeNull()
  })
})
