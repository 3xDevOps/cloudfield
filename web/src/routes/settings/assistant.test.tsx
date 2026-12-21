import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { ApiError, api } from '@/lib/api'
import { toast } from 'sonner'
import type { AssistantAccount, AssistantResume } from '@/lib/assistant-types'
import { AssistantSection, autoApproveLabel, autoApproveWarning } from '@/routes/settings/assistant'
import { useStore } from '@/store'
import { assistantSwitchOn } from '@/store/assistant'
import { alice, assistantOn, fakeApi, serverInfo } from '@/test/fixtures'

vi.mock('sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }))

/** The account check's whole line, which mixes plain text and code. */
const line = (text: string) => (_: string, element: Element | null) => element?.getAttribute('role') === 'status' && element.textContent === text

function show(methods = ['*'], over: Parameters<typeof fakeApi>[0] = {}) {
  useStore.setState({
    ...useStore.getInitialState(),
    info: serverInfo,
    members: { [alice.id]: alice },
    capabilities: { gateway: 'remote', methods, ws: [] },
  }, true)
  const client = fakeApi(over)
  render(<AssistantSection client={client} />)
  return client
}

const toggle = () => screen.getByRole('switch', { name: autoApproveLabel })

describe('assistant settings', () => {
  it('is hidden where the server has no assistant', () => {
    const client = show(['run.list'])
    expect(screen.queryByRole('switch', { name: autoApproveLabel })).toBeNull()
    expect(client.assistantSettings).not.toHaveBeenCalled()
  })

  it('warns before turning auto-approval on and turns it off without asking', async () => {
    const user = userEvent.setup()
    const client = show()
    await waitFor(() => expect(toggle()).toHaveProperty('disabled', false))
    expect(client.assistantSettings).toHaveBeenCalledWith()
    expect(toggle().getAttribute('aria-checked')).toBe('false')

    await user.click(toggle())
    let dialog = await screen.findByRole('alertdialog', { name: 'Let the assistant act without asking?' })
    expect(within(dialog).getByText(autoApproveWarning)).toBeDefined()
    await user.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    expect(client.assistantSettings).toHaveBeenCalledTimes(1)
    expect(toggle().getAttribute('aria-checked')).toBe('false')

    vi.mocked(client.assistantSettings).mockResolvedValue({ auto_approve: true, suggest_auto_approve: false, suggestion_off: false, share_view: true })
    await user.click(toggle())
    dialog = await screen.findByRole('alertdialog')
    await user.click(within(dialog).getByRole('button', { name: 'Turn on' }))
    expect(client.assistantSettings).toHaveBeenLastCalledWith({ auto_approve: true })
    await waitFor(() => expect(toggle().getAttribute('aria-checked')).toBe('true'))
    expect(screen.queryByRole('alertdialog')).toBeNull()

    vi.mocked(client.assistantSettings).mockResolvedValue({ auto_approve: false, suggest_auto_approve: false, suggestion_off: false, share_view: true })
    await user.click(toggle())
    expect(screen.queryByRole('alertdialog')).toBeNull()
    expect(client.assistantSettings).toHaveBeenLastCalledWith({ auto_approve: false })
    await waitFor(() => expect(toggle().getAttribute('aria-checked')).toBe('false'))
  })

  it('follows auto-approval turned on from the assistant', async () => {
    const user = userEvent.setup()
    const client = show()
    act(() => useStore.getState().setAssistantStatus({ state: 'idle', agent: 'claude', agents: [], confirmations: [], auto_approve: false, suggest_auto_approve: true, share_view: true }))
    await waitFor(() => expect(toggle()).toHaveProperty('disabled', false))
    act(() => useStore.getState().setAssistantStatus({ ...useStore.getState().assistantStatus!, auto_approve: true, suggest_auto_approve: false }))
    expect(toggle().getAttribute('aria-checked')).toBe('true')

    vi.mocked(client.assistantSettings).mockResolvedValue({ auto_approve: false, suggest_auto_approve: false, suggestion_off: false, share_view: true })
    await user.click(toggle())
    expect(screen.queryByRole('alertdialog')).toBeNull()
    expect(client.assistantSettings).toHaveBeenLastCalledWith({ auto_approve: false })
    await waitFor(() => expect(toggle().getAttribute('aria-checked')).toBe('false'))
  })

  it('shows the server error and stays as it was', async () => {
    const user = userEvent.setup()
    const client = show()
    await waitFor(() => expect(toggle()).toHaveProperty('disabled', false))
    vi.mocked(client.assistantSettings).mockRejectedValue(new ApiError(503, 'assistant.settings: the assistant is not configured on this server'))
    await user.click(toggle())
    const dialog = await screen.findByRole('alertdialog')
    await user.click(within(dialog).getByRole('button', { name: 'Turn on' }))
    expect(await within(dialog).findByText('the assistant is not configured on this server', { exact: false })).toBeDefined()
    await user.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    expect(toggle().getAttribute('aria-checked')).toBe('false')
  })

  it('signs an agent in again for the assistant, as when its sign-in expired', async () => {
    const user = userEvent.setup()
    const client = show()
    act(() => useStore.getState().setAssistantStatus({ state: 'idle', agent: 'claude', agents: [{ name: 'claude', display_name: 'Claude Code', ready: true }], confirmations: [], auto_approve: false, suggest_auto_approve: false, share_view: true }))
    await user.click(await screen.findByRole('button', { name: 'Sign in again' }))
    expect(screen.getByRole('region', { name: 'Sign in to Claude Code' })).toBeDefined()
    await waitFor(() => expect(client.assistantLoginSocket).toHaveBeenCalledWith('claude'))
    await user.click(screen.getByRole('button', { name: 'Close' }))
    expect(screen.queryByRole('region', { name: 'Sign in to Claude Code' })).toBeNull()
  })

  it('says whether each signed-in agent uses the same account as your sessions', async () => {
    const accounts: Record<string, AssistantAccount[]> = {
      claude: [{ agent: 'claude', state: 'same', email: 'alice@example.test' }, { agent: 'claude', state: 'expired' }],
      codex: [{ agent: 'codex', state: 'other', environment: 'ChatGPT account acct-other' }, { agent: 'codex', state: 'error', error: 'your environment has no ~/.codex/auth.json' }],
    }
    const signedIn = { state: 'idle' as const, agent: 'claude', agents: [{ name: 'claude', display_name: 'Claude Code', ready: true }, { name: 'codex', display_name: 'Codex', ready: true }], confirmations: [], auto_approve: false, suggest_auto_approve: false, share_view: true }
    const client = show(['*'], { assistantAccount: vi.fn(async (agent: string) => accounts[agent].shift()!) })
    act(() => useStore.getState().setAssistantStatus(signedIn))
    expect(await screen.findByText(line('Same Claude account as your sessions (alice@example.test).'))).toBeDefined()
    expect(await screen.findByText(line('Different Codex account: the assistant does not use the account your sessions use. Your sessions: ChatGPT account acct-other.'))).toBeDefined()

    cleanup()
    show(['*'], { assistantAccount: client.assistantAccount })
    act(() => useStore.getState().setAssistantStatus(signedIn))
    expect(await screen.findByText(line("Can't compare: your environment's Claude token has expired. Start a session to refresh it."))).toBeDefined()
    expect(await screen.findByText(line("Can't compare with your sessions' Codex account: your environment has no ~/.codex/auth.json"))).toBeDefined()
  })

  it('reads the account again once the first start records it', async () => {
    const accounts: AssistantAccount[] = [{ agent: 'claude', state: 'unrecorded' }, { agent: 'claude', state: 'same' }]
    const signedIn = { state: 'idle' as const, agent: 'claude', agents: [{ name: 'claude', display_name: 'Claude Code', ready: true }], confirmations: [], auto_approve: false, suggest_auto_approve: false, share_view: true }
    const client = show(['*'], { assistantAccount: vi.fn(async () => accounts.shift()!) })
    act(() => useStore.getState().setAssistantStatus(signedIn))
    await waitFor(() => expect(client.assistantAccount).toHaveBeenCalledTimes(1))
    act(() => useStore.getState().setAssistantStatus({ ...signedIn, state: 'running' }))
    expect(await screen.findByText(line('Same Claude account as your sessions.'))).toBeDefined()
    act(() => useStore.getState().setAssistantStatus({ ...signedIn, state: 'idle' }))
    act(() => useStore.getState().setAssistantStatus({ ...signedIn, state: 'running' }))
    expect(client.assistantAccount).toHaveBeenCalledTimes(2)
  })

  it('does not ask a server without the account check', async () => {
    const client = show(['assistant.status', 'assistant.settings', 'run.launch'])
    act(() => useStore.getState().setAssistantStatus({ state: 'idle', agent: 'claude', agents: [{ name: 'claude', display_name: 'Claude Code', ready: true }], confirmations: [], auto_approve: false, suggest_auto_approve: false, share_view: true }))
    expect(await screen.findByText('Signed in for the Assistant.')).toBeDefined()
    expect(client.assistantAccount).not.toHaveBeenCalled()
  })

  it('shows nothing when a gateway that lists every method reaches a server without the check', async () => {
    const client = show(['*'], { assistantAccount: vi.fn(async () => { throw new ApiError(404, 'assistant.account: method not found: assistant.account', -32601) }) })
    act(() => useStore.getState().setAssistantStatus({ state: 'idle', agent: 'claude', agents: [{ name: 'claude', display_name: 'Claude Code', ready: true }], confirmations: [], auto_approve: false, suggest_auto_approve: false, share_view: true }))
    await waitFor(() => expect(client.assistantAccount).toHaveBeenCalled())
    expect(screen.queryByText(/Can't compare/)).toBeNull()
  })

  it('lists what auto-approval covers', () => {
    show()
    fireEvent.click(within(screen.getByRole('region', { name: 'Approvals' })).getByRole('button', { name: 'How it works' }))
    const scope = screen.getByLabelText('What auto-approval covers')
    for (const text of ['Without a card', 'Always asks', 'Not affected', 'Messaging or stopping another member’s session.', /shell and file tools/]) {
      expect(within(scope).getByText(text)).toBeDefined()
    }
  })

  it('shows a failed read verbatim and reads again on Try again', async () => {
    const user = userEvent.setup()
    show(['*'], {
      assistantSettings: vi.fn().mockRejectedValueOnce(new Error('database is locked')).mockResolvedValue({ auto_approve: true, suggest_auto_approve: false, suggestion_off: false, share_view: true }),
    })
    expect((await screen.findByRole('alert')).textContent).toContain('database is locked')
    expect(toggle()).toHaveProperty('disabled', true)
    await user.click(screen.getByRole('button', { name: 'Try again' }))
    await waitFor(() => expect(toggle().getAttribute('aria-checked')).toBe('true'))
    expect(screen.queryByRole('alert')).toBeNull()
  })
})

describe('approval rules', () => {
  const rule = { id: 'rule-1', method: 'run.launch', wording: 'Always approve launches of Claude Code (Enhanced) in api on your account, permission default, for any task', summary: 'Launch claude (acp) in api: "Fix it"', created_at: '2026-11-01T10:00:00Z', last_used_at: '2026-11-03T10:00:00Z', uses: 3 }

  it('lists each rule with the card it came from and its use, and revokes one at once', async () => {
    const user = userEvent.setup()
    let held = [rule, { ...rule, id: 'rule-2', wording: 'Always approve stopping your own sessions in web', summary: 'Stop session run-1', last_used_at: undefined, uses: 0, inactive: 'workspace ws-web no longer exists or you lost access to it' }]
    const client = show(['*'], {
      assistantRules: vi.fn(async () => held),
      assistantRuleRevoke: vi.fn(async (id: string) => {
        held = held.filter((r) => r.id !== id)
        return {}
      }),
    })
    const section = await screen.findByRole('region', { name: 'Approval rules' })
    expect(await within(section).findByText(rule.wording)).toBeDefined()
    expect(within(section).getByText(`From: ${rule.summary}`)).toBeDefined()
    expect(within(section).getByText(/3 times/)).toBeDefined()
    expect(within(section).getByText('never used', { exact: false })).toBeDefined()
    expect(within(section).getByText('Inactive: workspace ws-web no longer exists or you lost access to it')).toBeDefined()

    const reads = vi.mocked(client.assistantStatus).mock.calls.length
    await user.click(within(section).getByRole('button', { name: `Revoke ${rule.wording}` }))
    expect(client.assistantRuleRevoke).toHaveBeenCalledWith('rule-1')
    await waitFor(() => expect(within(section).queryByText(rule.wording)).toBeNull())
    expect(client.assistantStatus).toHaveBeenCalledTimes(reads + 1)
    await waitFor(() => expect(client.assistantRules).toHaveBeenCalledTimes(2))
    expect(within(section).getByText('Always approve stopping your own sessions in web')).toBeDefined()
  })

  it('reads the rules again when a card saves one or another member signs in', async () => {
    const client = show(['*'], { assistantRules: vi.fn().mockResolvedValueOnce([]).mockResolvedValueOnce([rule]).mockResolvedValue([]) })
    const section = await screen.findByRole('region', { name: 'Approval rules' })
    expect(await within(section).findByText('No rules yet')).toBeDefined()
    act(() => useStore.getState().noteRuleSaved())
    expect(await within(section).findByText(rule.wording)).toBeDefined()
    act(() => useStore.setState({ identityKey: 'someone-else' }))
    await waitFor(() => expect(within(section).queryByText(rule.wording)).toBeNull())
    expect(client.assistantRules).toHaveBeenCalledTimes(3)
  })

  it('is absent from a server without assistant.rules', async () => {
    const client = show(['assistant.status', 'assistant.settings', 'run.launch'])
    await waitFor(() => expect(toggle()).toHaveProperty('disabled', false))
    expect(screen.queryByRole('region', { name: 'Approval rules' })).toBeNull()
    expect(client.assistantRules).not.toHaveBeenCalled()
  })

  it('clears a failed read once a later read succeeds', async () => {
    show(['*'], { assistantRules: vi.fn().mockRejectedValueOnce(new ApiError(503, 'assistant.rules: ssh: connection lost')).mockResolvedValue([rule]) })
    const section = await screen.findByRole('region', { name: 'Approval rules' })
    expect(await within(section).findByText(/connection lost/)).toBeDefined()
    act(() => useStore.getState().noteRuleSaved())
    expect(await within(section).findByText(rule.wording)).toBeDefined()
    expect(within(section).queryByText(/connection lost/)).toBeNull()
  })

  it('shows the real error of a failed read and tries again', async () => {
    const user = userEvent.setup()
    const client = show(['*'], { assistantRules: vi.fn().mockRejectedValueOnce(new ApiError(200, 'assistant.rules: the assistant is not configured on this server', -32004)).mockResolvedValue([]) })
    const section = await screen.findByRole('region', { name: 'Approval rules' })
    expect(await within(section).findByText(/the assistant is not configured on this server/)).toBeDefined()
    await user.click(within(section).getByRole('button', { name: 'Try again' }))
    expect(await within(section).findByText('No rules yet')).toBeDefined()
    expect(client.assistantRules).toHaveBeenCalledTimes(2)
  })

  it('turns the assistant off and on with Use the Assistant, hiding Sign-in while off', async () => {
    const user = userEvent.setup()
    const settings = { auto_approve: false, suggest_auto_approve: false, suggestion_off: false, share_view: true }
    const client = show(['*'], { assistantSettings: vi.fn(async (p: { use_assistant?: boolean } = {}) => ({ ...settings, use_assistant: p.use_assistant ?? true })) })
    act(() => useStore.getState().setAssistantStatus({ state: 'setup', agents: [{ name: 'claude', display_name: 'Claude Code', ready: true }], confirmations: [], auto_approve: false, suggest_auto_approve: false, share_view: true, use_assistant: true }))
    const use = await screen.findByRole('switch', { name: 'Use the Assistant' })
    await waitFor(() => expect(use).toHaveProperty('disabled', false))
    expect(use.getAttribute('aria-checked')).toBe('true')
    expect(screen.getByRole('region', { name: 'Sign-in' })).toBeDefined()

    await user.click(use)
    expect(client.assistantSettings).toHaveBeenLastCalledWith({ use_assistant: false })
    await waitFor(() => expect(use.getAttribute('aria-checked')).toBe('false'))
    expect(useStore.getState().assistantStatus?.use_assistant).toBe(false)
    expect(screen.getByText('Hidden everywhere but this page, and nothing runs for it. Your conversation is kept.')).toBeDefined()
    expect(await screen.findByText('Turn on Use the Assistant above to choose its agent and sign in.')).toBeDefined()
    expect(screen.queryByRole('region', { name: 'Sign-in' })).toBeNull()

    await user.click(use)
    expect(client.assistantSettings).toHaveBeenLastCalledWith({ use_assistant: true })
    await waitFor(() => expect(useStore.getState().assistantStatus?.use_assistant).toBe(true))
    expect(await screen.findByRole('region', { name: 'Sign-in' })).toBeDefined()
  })

  it('shows the stored model while off without listing the models, and lists them once on', async () => {
    const user = userEvent.setup()
    const listing = vi.spyOn(api, 'agentModels').mockResolvedValue({ models: [], source: 'none' })
    const settings = { auto_approve: false, suggest_auto_approve: false, suggestion_off: false, share_view: true, model: 'claude-opus-4-1', model_agent: 'claude' }
    let use_assistant = false
    const client = show(['*'], { assistantSettings: vi.fn(async (p: { use_assistant?: boolean } = {}) => {
      use_assistant = p.use_assistant ?? use_assistant
      return { ...settings, use_assistant }
    }) })
    act(() => useStore.getState().setAssistantStatus({ state: 'idle', agent: 'claude', agents: [{ name: 'claude', display_name: 'Claude Code', ready: true }], confirmations: [], auto_approve: false, suggest_auto_approve: false, share_view: true, use_assistant: false }))
    expect(await screen.findByText('Turn on Use the Assistant above to change the model.')).toBeDefined()
    expect(screen.getByText('Model: claude-opus-4-1')).toBeDefined()
    expect(listing).not.toHaveBeenCalled()

    await user.click(screen.getByRole('switch', { name: 'Use the Assistant' }))
    expect(client.assistantSettings).toHaveBeenLastCalledWith({ use_assistant: true })
    await waitFor(() => expect(listing).toHaveBeenCalledWith('claude', undefined, false))
    listing.mockRestore()
  })

  it('keeps the other surfaces hidden on a failed status read and shows its error here', async () => {
    const user = userEvent.setup()
    const client = show(['*'], { assistantStatus: vi.fn(async () => assistantOn) })
    act(() => useStore.getState().setAssistantStatusError('assistant.status: store: database is locked'))
    expect(await screen.findByText('Could not read the Assistant’s status, so its other surfaces stay hidden: assistant.status: store: database is locked')).toBeDefined()
    expect(assistantSwitchOn(useStore.getState())).toBe(false)

    await user.click(screen.getByRole('button', { name: 'Try again' }))
    await waitFor(() => expect(assistantSwitchOn(useStore.getState())).toBe(true))
    expect(client.assistantStatus).toHaveBeenCalled()
    expect(screen.queryByText(/Could not read the assistant’s status/)).toBeNull()
  })

  it('reads the switch again when the window comes back, as when it was turned off on another device', async () => {
    const settings = { auto_approve: false, suggest_auto_approve: false, suggestion_off: false, share_view: true }
    let use_assistant = true
    const client = show(['*'], { assistantSettings: vi.fn(async () => ({ ...settings, use_assistant })) })
    const use = await screen.findByRole('switch', { name: 'Use the Assistant' })
    await waitFor(() => expect(use.getAttribute('aria-checked')).toBe('true'))

    use_assistant = false
    act(() => { window.dispatchEvent(new Event('focus')) })
    await waitFor(() => expect(use.getAttribute('aria-checked')).toBe('false'))
    expect(client.assistantSettings).toHaveBeenCalledTimes(2)
  })
})

const held: AssistantResume = {
  held_since: '2026-12-15T09:30:00Z',
  digest: 'digest-1',
  items: [
    { kind: 'rule', id: 'rule-1', version: 2, wording: 'Always approve launches of claude in api' },
    { kind: 'grant', id: 'grant-1', workspace_id: 'ws-1', wording: 'Act without asking: answer questions in api', paused: true, inactive: 'paused until cfd grant resume' },
  ],
}

describe('the hold in settings', () => {
  it('shows what the hold keeps, names the dashboard’s own command for a Pause, and resumes it', async () => {
    const user = userEvent.setup()
    const client = show(['*'], {
      assistantResume: vi.fn(async () => ({ resumed: true })),
      assistantStatus: vi.fn(async () => assistantOn),
    })
    act(() => useStore.getState().setAssistantStatus({ ...assistantOn, resume: held }))
    const block = await screen.findByText((_, element) => element?.tagName === 'P' && /^Held since .*: your approval rules, grants and auto-approval ask on a card until you resume them\.$/.test(element.textContent ?? ''))
    expect(block.querySelector('time')?.getAttribute('dateTime')).toBe(held.held_since)
    expect(screen.getByText('Always approve launches of claude in api')).toBeDefined()
    expect(screen.getByText((_, element) => element?.tagName === 'P' && element.textContent === 'Still stopped: paused until you run cloudfield grant resume')).toBeDefined()
    expect(screen.queryByText(/cfd/)).toBeNull()

    await user.click(screen.getByRole('button', { name: 'Resume these' }))
    expect(client.assistantResume).toHaveBeenCalledWith('digest-1')
    await waitFor(() => expect(screen.queryByRole('button', { name: 'Resume these' })).toBeNull())
    expect(toast.success).toHaveBeenCalledWith('Resumed: a Pause or a revoked grant still stops what it covers.')
    expect(client.assistantStatus).toHaveBeenCalled()
  })

  it('hides the hold when Use the Assistant is turned off and shows it again once it is on, with the auto-approval help saying so', async () => {
    const user = userEvent.setup()
    const settings = { auto_approve: true, suggest_auto_approve: false, suggestion_off: false, share_view: true }
    const on = { ...assistantOn, auto_approve: true, use_assistant: true }
    const client = show(['*'], {
      assistantSettings: vi.fn(async (p: { use_assistant?: boolean } = {}) => ({ ...settings, use_assistant: p.use_assistant ?? true })),
      assistantStatus: vi.fn(async () => on),
    })
    act(() => useStore.getState().setAssistantStatus(on))
    const use = await screen.findByRole('switch', { name: 'Use the Assistant' })
    await waitFor(() => expect(use).toHaveProperty('disabled', false))
    expect(screen.queryByRole('button', { name: 'Resume these' })).toBeNull()

    vi.mocked(client.assistantStatus).mockResolvedValue({ ...on, use_assistant: false })
    await user.click(use)
    await waitFor(() => expect(use.getAttribute('aria-checked')).toBe('false'))

    vi.mocked(client.assistantStatus).mockResolvedValue({ ...on, resume: held })
    await user.click(use)
    expect(await screen.findByRole('button', { name: 'Resume these' })).toBeDefined()
    expect(screen.getByText('Held. The Assistant asks on a card until you resume.')).toBeDefined()

    vi.mocked(client.assistantStatus).mockReturnValue(new Promise(() => {}))
    await user.click(use)
    await waitFor(() => expect(screen.queryByRole('button', { name: 'Resume these' })).toBeNull())
  })

  it('shows nothing while no hold stands', async () => {
    show()
    act(() => useStore.getState().setAssistantStatus(assistantOn))
    await screen.findByRole('switch', { name: 'Use the Assistant' })
    expect(screen.queryByText(/^Held since/)).toBeNull()
    expect(screen.queryByRole('button', { name: 'Resume these' })).toBeNull()
  })
})

