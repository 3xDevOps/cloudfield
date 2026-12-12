import { act, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { LaunchDefaultsResult } from '@/lib/types'
import { LaunchDefaultsSection } from '@/routes/settings/launch'
import { useStore } from '@/store'
import { useLaunchDefaults } from '@/store/launch-defaults'
import { alice, bob, fakeApi, serverInfo } from '@/test/fixtures'
import { pickOption } from '@/test/select'

const saved: LaunchDefaultsResult = {
  revision: 4,
  source: 'assistant',
  updated_at: '2026-10-20T09:00:00Z',
  defaults: { agent: 'claude', agents: { claude: { mode: 'acp', model: 'opus' }, codex: { mode: 'tui' } }, account_member_id: bob.id, fallback: { policy: 'off' } },
  invalid: [{ field: 'account_member_id', value: bob.id, reason: `permission denied: member ${bob.id} has not shared their account with you` }],
}

function show(methods = ['*'], result: LaunchDefaultsResult = saved, info = serverInfo) {
  useStore.setState({ ...useStore.getInitialState(), info, capabilities: { gateway: 'remote', methods, ws: [] } }, true)
  useLaunchDefaults.setState({ result: null, error: null })
  const client = fakeApi()
  vi.mocked(client.launchDefaultsGet).mockResolvedValue(result)
  vi.mocked(client.accountList).mockResolvedValue({ accounts: [alice, bob], shared_with: [] })
  render(<LaunchDefaultsSection client={client} />)
  return client
}

describe('saved launch defaults settings', () => {
  it('is hidden where the server keeps none', () => {
    const client = show(['run.list'])
    expect(screen.queryByText('Saved defaults')).toBeNull()
    expect(client.launchDefaultsGet).not.toHaveBeenCalled()
  })

  it('shows each saved choice, who saved it, and an unusable one with its reason', async () => {
    show()
    expect(await screen.findByText(/Saved by the assistant/)).toBeDefined()
    const list = screen.getByRole('list', { name: 'Saved agent choices' })
    expect(within(list).getAllByRole('listitem').map((item) => item.textContent)).toEqual(['claude · Enhanced · opusForget', 'codex · Standard · Default modelForget'])
    expect(screen.getByText('Not usable now')).toBeDefined()
    expect(screen.getByText(new RegExp(`has not shared their account with you`))).toBeDefined()
  })

  it('forgets one agent, changes the account, and clears everything after confirming', async () => {
    const user = userEvent.setup()
    const client = show()
    await screen.findByRole('list', { name: 'Saved agent choices' })

    await user.click(screen.getByRole('button', { name: 'Forget claude' }))
    await waitFor(() => expect(client.launchDefaultsSet).toHaveBeenCalledWith({
      defaults: { agent: '', agents: { codex: { mode: 'tui' } }, account_member_id: bob.id, fallback: { policy: 'off' } },
      revision: 4,
    }))

    await pickOption(screen.getByRole('combobox', { name: 'Account' }), 'Your own account')
    await waitFor(() => expect(vi.mocked(client.launchDefaultsSet).mock.calls[1][0].defaults?.account_member_id).toBe(''))

    await user.click(screen.getByRole('button', { name: 'Clear' }))
    await user.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Clear' }))
    await waitFor(() => expect(client.launchDefaultsSet).toHaveBeenLastCalledWith({ clear: true, revision: 6 }))
  })

  it('removes a revoked account from both the account and the fallback order in one save', async () => {
    const user = userEvent.setup()
    const reason = `permission denied: member ${bob.id} has not shared their account with you`
    const client = show(['*'], {
      revision: 5,
      defaults: { agent: 'claude', account_member_id: bob.id, fallback: { policy: 'ordered', order: [bob.id] } },
      invalid: [{ field: 'account_member_id', value: bob.id, reason }, { field: 'fallback.order', value: bob.id, reason }],
    })
    await user.click(await screen.findByRole('button', { name: 'Remove unusable accounts' }))
    await waitFor(() => expect(client.launchDefaultsSet).toHaveBeenCalledWith({
      defaults: { agent: 'claude', account_member_id: '', fallback: { policy: 'off' } },
      revision: 5,
    }))
  })

  it('names a saved fallback of your own account alone your logins only, not a move to your own account', async () => {
    show(['*'], { revision: 2, defaults: { agent: 'claude', fallback: { policy: 'ordered', order: [alice.id] } } })
    const fallback = await screen.findByRole('combobox', { name: 'Fallback' })
    await waitFor(() => expect(fallback.textContent).toBe('Your logins only'))
    expect(screen.getByText(/^A Claude Code launch moves only/).textContent).toBe("A Claude Code launch moves only between your own logins, never to another account; any other agent's launch does not move. Change it in the launch dialog, then Save as default.")
    expect(screen.queryByText(/moves to Your own account/)).toBeNull()
  })

  it('starts over when a different member signs in', async () => {
    const user = userEvent.setup()
    const client = show()
    await user.click(await screen.findByRole('button', { name: 'Clear' }))
    expect(await screen.findByRole('alertdialog')).toBeDefined()
    act(() => useStore.setState({ identityKey: 'identity-b' }))
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
    expect(client.launchDefaultsSet).not.toHaveBeenCalled()
  })

  it('says nothing is saved yet', async () => {
    show(['*'], { revision: 0, defaults: {} })
    expect(await screen.findByText(/Nothing saved yet/)).toBeDefined()
    expect(screen.queryByRole('button', { name: 'Clear' })).toBeNull()
  })

  it('turns Always allow in all my sessions on and off in one click, with when and how many sessions', async () => {
    const auto = { ...serverInfo, features: ['auto-allow'] }
    const client = show(['*'], { ...saved, permission_prompts: { state: 'allow', set_at: '2026-11-28T10:00:00Z', sessions: 3 } }, auto)
    const toggle = await screen.findByRole('switch', { name: 'Always allow in all my sessions' })
    expect(toggle.getAttribute('aria-checked')).toBe('true')
    expect(screen.getByText(/^On since .+ in your 3 running sessions and in every Enhanced session you launch/)).toBeDefined()
    vi.mocked(client.permissionPromptsSet).mockResolvedValue({ state: 'ask', sessions: 3 })
    vi.mocked(client.launchDefaultsGet).mockResolvedValue({ ...saved, permission_prompts: { state: 'ask', sessions: 3 } })
    await userEvent.click(toggle)
    expect(client.permissionPromptsSet).toHaveBeenCalledWith('ask', 'allow')
    await waitFor(() => expect(toggle.getAttribute('aria-checked')).toBe('false'))
    vi.mocked(client.permissionPromptsSet).mockRejectedValue(new Error('member.permission_prompts.set: your setting is "allow" now, not "ask"; read it again'))
    vi.mocked(client.launchDefaultsGet).mockResolvedValue({ ...saved, permission_prompts: { state: 'allow', set_at: '2026-11-28T10:00:00Z', sessions: 3 } })
    await userEvent.click(toggle)
    expect((await screen.findByRole('alert')).textContent).toBe('your setting is "allow" now, not "ask"; read it again')
    // A refusal reads the setting again, so the switch shows what another tab chose.
    await waitFor(() => expect(toggle.getAttribute('aria-checked')).toBe('true'))
  })

  it('defaults to allow on shared accounts and offers to include existing sessions and custom commands', async () => {
    const info = { ...serverInfo, features: ['auto-allow', 'permission-prompt-defaults'] }
    const client = show(['*'], { ...saved, permission_prompts: { state: 'allow', sessions: 1 } }, info)
    const toggle = await screen.findByRole('switch', { name: 'Answer tool requests automatically' })
    expect(toggle.getAttribute('aria-checked')).toBe('true')
    expect(screen.getByText(/^On by default.*new Enhanced sessions on your own and shared accounts/)).toBeDefined()
    expect(screen.getByText(/also covers custom commands and 1 running session.*clears your Ask choices/)).toBeDefined()
    const explicit = { state: 'allow' as const, set_at: '2026-11-28T10:00:00Z', sessions: 1 }
    vi.mocked(client.permissionPromptsSet).mockResolvedValue(explicit)
    vi.mocked(client.launchDefaultsGet).mockResolvedValue({ ...saved, permission_prompts: explicit })
    await userEvent.click(screen.getByRole('button', { name: /Allow in all my sessions/ }))
    expect(client.permissionPromptsSet).toHaveBeenCalledWith('allow', 'allow')
    expect(await screen.findByText(/^On since/)).toBeDefined()
    vi.mocked(client.permissionPromptsSet).mockResolvedValue({ state: 'ask', sessions: 1 })
    vi.mocked(client.launchDefaultsGet).mockResolvedValue({ ...saved, permission_prompts: { state: 'ask', sessions: 1 } })
    await userEvent.click(toggle)
    expect(client.permissionPromptsSet).toHaveBeenCalledWith('ask', 'allow')
    await waitFor(() => expect(toggle.getAttribute('aria-checked')).toBe('false'))
    expect(screen.getByText(/Off.*wait in Needs you/)).toBeDefined()
    expect(screen.getByText(/Turning this back on also covers custom commands and 1 running session.*clears your Ask choices/)).toBeDefined()
  })

  it('explains the wider scope without showing a zero session count', async () => {
    const info = { ...serverInfo, features: ['auto-allow', 'permission-prompt-defaults'] }
    show(['*'], { ...saved, permission_prompts: { state: 'allow', sessions: 0 } }, info)
    expect(await screen.findByText(/Allow in all my sessions also covers custom commands/)).toBeDefined()
    expect(screen.queryByText(/0 running sessions/)).toBeNull()
    expect(screen.getByText(/clears your Ask choices on running top-level sessions/)).toBeDefined()
  })

  it('shows no Always allow setting on a server without auto-allow', async () => {
    show(['*'], { ...saved, permission_prompts: { state: 'ask', sessions: 0 } })
    expect(await screen.findByText(/Saved by the assistant/)).toBeDefined()
    expect(screen.queryByRole('switch', { name: 'Always allow in all my sessions' })).toBeNull()
  })
})
