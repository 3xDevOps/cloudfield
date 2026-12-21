import { act, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type * as apiModule from '@/lib/api'
import { api } from '@/lib/api'
import type { Run } from '@/lib/types'
import { AutoAllowBadge, AutoAllowStatus, readAfterAlways } from '@/routes/run/auto-allow-status'
import { useStore } from '@/store'
import { refreshLaunchDefaults, useLaunchDefaults } from '@/store/launch-defaults'
import { alice, bob, run, serverInfo, vera, workspace } from '@/test/fixtures'

vi.mock('@/lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof apiModule>()
  const { fakeApi } = await import('@/test/fixtures')
  return { ...actual, api: fakeApi() }
})

const on = (over: Partial<Pick<NonNullable<Run['auto_allow']>, 'from' | 'set_by'>> = {}): Run => run({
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
  act(() => useStore.setState(useStore.getInitialState(), true))
})

describe('a session Always allow covers', () => {
  it('shows an implicit default without attributing a choice and turns it off as inherited', async () => {
    useStore.setState({ info: { ...serverInfo, features: ['auto-allow', 'permission-prompt-defaults'] } })
    const covered = run({ mode: 'acp', acp: true, launched_by: alice.id, auto_allow: { from: 'member', source: 'default' } })
    vi.mocked(api.runAutoAllowSet).mockResolvedValue({ ...covered, auto_allow: undefined, auto_allow_off: 'session' })
    render(<><AutoAllowStatus run={covered} /><AutoAllowBadge run={covered} /></>)
    expect(screen.getByText(/Cloudfield default/)).toBeDefined()
    expect(screen.getAllByText('Auto-allow')).toHaveLength(2)
    expect(screen.getByTitle(/On by default/).getAttribute('data-tone')).toBe('neutral')
    expect(screen.queryByText(/turned on by|your setting/i)).toBeNull()
    expect(screen.getByTitle(/On by default/).title).not.toMatch(/turned on by|invalid date/i)
    await userEvent.click(screen.getByRole('button', { name: 'Turn off in this session' }))
    expect(api.runAutoAllowSet).toHaveBeenCalledWith('run_1', 'off', 'inherit')
  })

  it.each(['off', 'inherit'] as const)('can turn on future Enhanced requests from %s without assuming the implicit setting covers this session', async (was) => {
    useStore.setState({ info: { ...serverInfo, features: ['auto-allow', 'permission-prompt-defaults'] } })
    vi.mocked(api.launchDefaultsGet).mockResolvedValue({ revision: 0, defaults: {}, permission_prompts: { state: 'allow', sessions: 0 } })
    vi.mocked(api.runAutoAllowSet).mockResolvedValue(on())
    const asking = run({ mode: 'acp', acp: true, launched_by: alice.id, auto_allow_off: was === 'off' ? 'session' : undefined })
    render(<><AutoAllowStatus run={asking} /><AutoAllowBadge run={asking} /></>)
    await waitFor(() => expect(useLaunchDefaults.getState().result).not.toBeNull())
    expect(screen.getByText('Asks you')).toBeDefined()
    expect(screen.queryByText('Always allow on')).toBeNull()
    expect(screen.queryByRole('button', { name: 'Follow my setting' })).toBeNull()
    await userEvent.click(screen.getByRole('button', { name: 'How it works' }))
    expect(screen.getByText(/only future Enhanced tool requests/)).toBeDefined()
    // Under the label and value rather than in the narrow value column, so its label stays on one line.
    expect(screen.getByRole('button', { name: 'Allow in this session' }).closest('dd')!.className).toContain('col-span-full')
    await userEvent.click(screen.getByRole('button', { name: 'Allow in this session' }))
    expect(api.runAutoAllowSet).toHaveBeenCalledWith('run_1', 'on', was)
  })

  it('says who turned it on, when and from where, and turns it off', async () => {
    const off = run({ mode: 'acp', acp: true, launched_by: alice.id })
    vi.mocked(api.runAutoAllowSet).mockResolvedValue(off)
    render(<AutoAllowStatus run={on()} />)
    expect(screen.getByText('Always allow on')).toBeDefined()
    expect(screen.getByText(/set on this session \/ turned on by Bob/)).toBeDefined()
    await userEvent.click(screen.getByRole('button', { name: 'Turn off in this session' }))
    expect(api.runAutoAllowSet).toHaveBeenCalledWith('run_1', 'off', 'on')
    await waitFor(() => expect(useStore.getState().runs.run_1?.auto_allow).toBeUndefined())
  })

  it('names the owner\'s setting and its parent session', () => {
    const { rerender } = render(<AutoAllowStatus run={on({ from: 'member', set_by: alice.id })} />)
    expect(screen.getByText(/from your setting \/ turned on by you/)).toBeDefined()
    expect(screen.getByText(/Your setting stays on for your other sessions/)).toBeDefined()
    rerender(<AutoAllowStatus run={on({ from: 'parent' })} />)
    expect(screen.getByText(/inherited from its parent session/)).toBeDefined()
    expect(screen.getByText(/Its parent session stays on/)).toBeDefined()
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

  it("says a subsession follows its parent session's choice, not the owner's setting", async () => {
    vi.mocked(api.launchDefaultsGet).mockResolvedValue({ revision: 0, defaults: {}, permission_prompts: { state: 'allow', set_at: '2026-11-28T10:00:00Z', sessions: 2 } })
    const parent = on({ from: 'session', set_by: bob.id })
    useStore.getState().upsertRun(parent)
    const child = run({ id: 'run_2', mode: 'acp', acp: true, launched_by: alice.id, auto_allow_off: 'session', parent_run_id: 'run_1' })
    vi.mocked(api.runAutoAllowSet).mockResolvedValue({ ...child, auto_allow_off: undefined, auto_allow: on({ from: 'parent' }).auto_allow })
    render(<AutoAllowStatus run={child} />)
    expect(await screen.findByText(/its parent session has Always allow on, turned on by Bob .*; this session does not follow it/)).toBeDefined()
    expect(screen.queryByRole('button', { name: 'Follow my setting' })).toBeNull()
    // The parent's chooser may not steer this session, so following promises the parent's choice, not an end to asking.
    expect(screen.getByText("Following it, this session takes its parent session's choice instead of its own.")).toBeDefined()
    expect(screen.queryByText(/stops asking/)).toBeNull()
    await userEvent.click(screen.getByRole('button', { name: 'Follow its parent session' }))
    expect(api.runAutoAllowSet).toHaveBeenCalledWith('run_2', 'inherit', 'off')
  })

  it('offers no follow on a subsession whose parent asks too', async () => {
    vi.mocked(api.launchDefaultsGet).mockResolvedValue({ revision: 0, defaults: {}, permission_prompts: { state: 'allow', set_at: '2026-11-28T10:00:00Z', sessions: 2 } })
    useStore.getState().upsertRun(run({ mode: 'acp', acp: true, launched_by: alice.id, auto_allow_off: 'session' }))
    render(<AutoAllowStatus run={run({ id: 'run_2', mode: 'acp', acp: true, launched_by: alice.id, auto_allow_off: 'session', parent_run_id: 'run_1' })} />)
    await waitFor(() => expect(useLaunchDefaults.getState().result).not.toBeNull())
    expect(screen.getByText('Asks you')).toBeDefined()
    expect(screen.queryByRole('button', { name: /Follow/ })).toBeNull()
  })

  it('says the server turned Always allow off when its member could no longer steer, and turns it on again', async () => {
    vi.mocked(api.launchDefaultsGet).mockResolvedValue({ revision: 0, defaults: {}, permission_prompts: { state: 'allow', set_at: '2026-11-28T10:00:00Z', sessions: 2 } })
    vi.mocked(api.runAutoAllowSet).mockResolvedValue(on())
    const lost = run({ mode: 'acp', acp: true, launched_by: alice.id, auto_allow_off: 'session', auto_allow_lost_by: bob.id })
    render(<AutoAllowStatus run={lost} />)
    await waitFor(() => expect(useLaunchDefaults.getState().result?.permission_prompts?.state).toBe('allow'))
    expect(screen.getByText(/replaces Ask choices in attached subsessions/)).toBeDefined()
    expect(screen.getByText('Always allow was turned off: Bob could no longer steer this session.')).toBeDefined()
    expect(screen.queryByText('Asks you')).toBeNull()
    expect(screen.queryByText(/resume/i)).toBeNull()
    // The owner's setting is on, yet the server refuses to let an ended choice follow it.
    expect(screen.queryByRole('button', { name: /Follow/ })).toBeNull()
    await userEvent.click(screen.getByRole('button', { name: 'Allow in this session' }))
    expect(api.runAutoAllowSet).toHaveBeenCalledWith('run_1', 'on', 'off')
    await waitFor(() => expect(useStore.getState().runs.run_1?.auto_allow?.from).toBe('session'))
  })

  it("follows the workspace's steer-others rule for Turn on, as other steer controls do", () => {
    useStore.setState({
      info: { ...serverInfo, member: bob, features: ['auto-allow'] },
      workspaces: { [workspace.id]: { ...workspace, role: 'collaborator', steer_others: 'admins_only' } },
    })
    const lost = run({ mode: 'acp', acp: true, launched_by: alice.id, auto_allow_off: 'session', auto_allow_lost_by: vera.id })
    const { rerender } = render(<AutoAllowStatus run={lost} />)
    expect(screen.queryByRole('button', { name: 'Allow in this session' })).toBeNull()
    act(() => useStore.setState({ workspaces: { [workspace.id]: { ...workspace, role: 'collaborator' } } }))
    rerender(<AutoAllowStatus run={lost} />)
    expect(screen.getByRole('button', { name: 'Allow in this session' })).toBeDefined()
  })

  it('says who controls the session instead of offering Turn on or Follow, and keeps Turn off', async () => {
    vi.mocked(api.launchDefaultsGet).mockResolvedValue({ revision: 0, defaults: {}, permission_prompts: { state: 'allow', set_at: '2026-11-28T10:00:00Z', sessions: 2 } })
    const { rerender } = render(<AutoAllowStatus run={run({ mode: 'acp', acp: true, launched_by: alice.id, auto_allow_off: 'session', auto_allow_lost_by: vera.id, controller_member_id: bob.id })} />)
    expect(screen.getByText('Bob controls this session, so Always allow can be turned on only once they release it.')).toBeDefined()
    expect(screen.queryByRole('button', { name: 'Allow in this session' })).toBeNull()
    rerender(<AutoAllowStatus run={run({ mode: 'acp', acp: true, launched_by: alice.id, auto_allow_off: 'session', controller_member_id: bob.id })} />)
    await waitFor(() => expect(useLaunchDefaults.getState().result?.permission_prompts?.state).toBe('allow'))
    expect(screen.queryByRole('button', { name: 'Follow my setting' })).toBeNull()
    expect(screen.getByText(/Bob controls this session/)).toBeDefined()
    rerender(<AutoAllowStatus run={{ ...on(), controller_member_id: bob.id }} />)
    expect(screen.getByRole('button', { name: 'Turn off in this session' })).toBeDefined()
  })

  it('offers Follow my setting only to a viewer who may steer the session', async () => {
    vi.mocked(api.launchDefaultsGet).mockResolvedValue({ revision: 0, defaults: {}, permission_prompts: { state: 'allow', set_at: '2026-11-28T10:00:00Z', sessions: 2 } })
    useStore.setState({ info: { ...serverInfo, member: { ...alice, role: 'viewer' }, features: ['auto-allow'] } })
    render(<AutoAllowStatus run={run({ mode: 'acp', acp: true, launched_by: alice.id, auto_allow_off: 'session' })} />)
    await waitFor(() => expect(useLaunchDefaults.getState().result?.permission_prompts?.state).toBe('allow'))
    expect(screen.queryByRole('button', { name: 'Follow my setting' })).toBeNull()
  })

  it('does not report an implicit default as a confirmed all-sessions choice', async () => {
    useStore.setState({ info: { ...serverInfo, features: ['auto-allow', 'permission-prompt-defaults'] } })
    vi.mocked(api.runGet).mockResolvedValue(on())
    vi.mocked(api.launchDefaultsGet).mockResolvedValue({ revision: 0, defaults: {}, permission_prompts: { state: 'allow', sessions: 1 } })
    expect((await readAfterAlways('run_1', 'member')).setting).toBeUndefined()
  })

  it("reports the member setting only from the read the answer started, not a newer one's", async () => {
    vi.mocked(api.runGet).mockResolvedValue(on())
    let reply: (value: Awaited<ReturnType<typeof api.launchDefaultsGet>>) => void = () => {}
    vi.mocked(api.launchDefaultsGet)
      .mockImplementationOnce(() => new Promise((resolve) => { reply = resolve }))
      .mockResolvedValueOnce({ revision: 0, defaults: {}, permission_prompts: { state: 'allow', set_at: '2026-11-29T10:00:00Z', sessions: 1 } })
    const read = readAfterAlways('run_1', 'member')
    await waitFor(() => expect(api.launchDefaultsGet).toHaveBeenCalledOnce())
    await refreshLaunchDefaults()
    reply({ revision: 0, defaults: {}, permission_prompts: { state: 'ask', set_at: '2026-11-29T10:00:00Z', sessions: 1 } })
    expect((await read).setting).toBeUndefined()
  })

  it('reports no member setting when the signed-in member changed during its read', async () => {
    vi.mocked(api.runGet).mockResolvedValue(on())
    let reply: (value: Awaited<ReturnType<typeof api.launchDefaultsGet>>) => void = () => {}
    vi.mocked(api.launchDefaultsGet).mockImplementationOnce(() => new Promise((resolve) => { reply = resolve }))
    useStore.setState({ identityKey: 'alice' })
    const read = readAfterAlways('run_1', 'member')
    await waitFor(() => expect(api.launchDefaultsGet).toHaveBeenCalledOnce())
    useStore.setState({ identityKey: 'bob' })
    reply({ revision: 0, defaults: {}, permission_prompts: { state: 'allow', set_at: '2026-11-29T10:00:00Z', sessions: 1 } })
    expect((await read).setting).toBeUndefined()
  })

  it('drops the read after an answer when the signed-in member changed meanwhile', async () => {
    let reply: (value: Run) => void = () => {}
    vi.mocked(api.runGet).mockImplementation(() => new Promise((resolve) => { reply = resolve }))
    useStore.setState({ identityKey: 'alice' })
    const read = readAfterAlways('run_1', 'session')
    useStore.setState({ identityKey: 'bob', runs: {} })
    reply(on())
    await read
    expect(useStore.getState().runs.run_1).toBeUndefined()
  })

  it('offers no Turn on once the session stops running, and puts no badge in the header', () => {
    const lost = run({ mode: 'acp', acp: true, status: 'completed', launched_by: alice.id, auto_allow_off: 'session', auto_allow_lost_by: alice.id })
    render(<><AutoAllowStatus run={lost} /><AutoAllowBadge run={lost} /></>)
    expect(screen.getByText('Always allow was turned off: you could no longer steer this session.')).toBeDefined()
    expect(screen.queryByRole('button', { name: 'Allow in this session' })).toBeNull()
    expect(screen.queryByText(/Always allow on/)).toBeNull()
  })

  it('puts a badge in the header only while it is on and the server has the feature', () => {
    const { rerender } = render(<AutoAllowBadge run={on()} />)
    expect(screen.getByText('Always allow on')).toBeDefined()
    rerender(<AutoAllowBadge run={run({ mode: 'acp', acp: true })} />)
    expect(screen.queryByText('Always allow on')).toBeNull()
    act(() => useStore.setState({ info: serverInfo }))
    rerender(<AutoAllowBadge run={on()} />)
    expect(screen.queryByText('Always allow on')).toBeNull()
  })
})
