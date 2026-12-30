import { act, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { LaunchDefaultsResult } from '@/lib/types'
import { LaunchDefaultsSection } from '@/routes/settings/launch'
import { useStore } from '@/store'
import { useAllowForNow } from '@/store/allow-for-now'
import { useLaunchDefaults } from '@/store/launch-defaults'
import { fakeApi, serverInfo } from '@/test/fixtures'

const saved: LaunchDefaultsResult = {
  revision: 4,
  source: 'assistant',
  updated_at: '2026-10-20T09:00:00Z',
  defaults: { agent: 'claude', agents: { claude: { mode: 'acp', model: 'opus' }, codex: { mode: 'tui' } } },
  invalid: [{ field: 'agents.claude.model', value: 'opus', reason: 'model not available' }],
}

function show(methods = ['*'], result: LaunchDefaultsResult = saved, info = serverInfo) {
  useStore.setState({ ...useStore.getInitialState(), info, capabilities: { gateway: 'remote', methods, ws: [] } }, true)
  useLaunchDefaults.setState({ result: null, error: null })
  const client = fakeApi()
  vi.mocked(client.launchDefaultsGet).mockResolvedValue(result)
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
    expect(await screen.findByText(/Saved by the Assistant/)).toBeDefined()
    const list = screen.getByRole('list', { name: 'Saved agent choices' })
    expect(within(list).getAllByRole('listitem').map((item) => item.textContent)).toEqual(['claude / Enhanced / opusForget', 'codex / Standard / Default modelForget'])
    expect(screen.getByText('Not usable now')).toBeDefined()
    expect(screen.getByText(/model not available/)).toBeDefined()
  })

  it('forgets one agent and clears everything after confirming', async () => {
    const user = userEvent.setup()
    const client = show()
    await screen.findByRole('list', { name: 'Saved agent choices' })

    await user.click(screen.getByRole('button', { name: 'Forget claude' }))
    await waitFor(() => expect(client.launchDefaultsSet).toHaveBeenCalledWith({
      defaults: { agent: '', agents: { codex: { mode: 'tui' } } },
      revision: 4,
    }))

    await user.click(screen.getByRole('button', { name: 'Clear' }))
    await user.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Clear defaults' }))
    await waitFor(() => expect(client.launchDefaultsSet).toHaveBeenLastCalledWith({ clear: true, revision: 5 }))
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

  it('shows the launch choice separately from the live member setting', async () => {
    const info = { ...serverInfo, features: ['auto-allow', 'permission-prompt-defaults', 'remember-permission-prompts'] }
    show(['*'], { ...saved, permission_prompts: { state: 'ask', sessions: 0 }, launch_permission_prompts: 'allow' }, info)
    expect((await screen.findByRole('switch', { name: 'Always allow tool requests' })).getAttribute('aria-checked')).toBe('false')
    expect(screen.getByText(/New sessions use your saved choice/).textContent).toBe('New sessions use your saved choice, Always allow. Changing this setting replaces it.')
    expect(screen.getByText(/^Off.*sessions that follow this setting.*waits in Needs you.*Details → Permission prompts/)).toBeDefined()
    expect(screen.queryByText(/every tool request sent to Cloudfield waits/)).toBeNull()
  })

  it('separates a saved launch choice from a timer while the member setting is off', async () => {
    const info = { ...serverInfo, features: ['auto-allow', 'permission-prompt-defaults', 'remember-permission-prompts', 'allow-for-now'] }
    show(['*'], { ...saved, permission_prompts: { state: 'ask', sessions: 0 }, launch_permission_prompts: 'allow' }, info)
    await screen.findByText(/New sessions use your saved choice/)
    const now = new Date().toISOString()
    act(() => useAllowForNow.setState({ result: {
      active: true, denied: false, now, set_at: now, set_by: info.member.id, revision: 'current', client: 'dashboard',
      expires_at: new Date(Date.now() + 3_600_000).toISOString(), sessions: 0, pending: 0,
    } }))
    expect(screen.getByText(/^Off\. Check Details/)).toBeDefined()
    expect(screen.getByText(/New sessions use your saved choice/).textContent).toContain('Always allow')
    expect(screen.getByText(/Always allow for now overrides Ask me/)).toBeDefined()
    act(() => useAllowForNow.setState(useAllowForNow.getInitialState(), true))
    expect(screen.getByText(/^Off.*waits in Needs you/)).toBeDefined()
  })

  it('points to session exceptions after turning off a saved Always allow', async () => {
    const info = { ...serverInfo, features: ['auto-allow', 'permission-prompt-defaults', 'remember-permission-prompts'] }
    const client = show(['*'], { ...saved, permission_prompts: { state: 'allow', sessions: 1 }, launch_permission_prompts: 'allow' }, info)
    const toggle = await screen.findByRole('switch', { name: 'Always allow tool requests' })
    expect(screen.getByText(/^On by default.*sessions that follow this setting/)).toBeDefined()
    expect(screen.getByText(/New sessions use your saved choice/).textContent).toContain('Always allow')
    vi.mocked(client.permissionPromptsSet).mockResolvedValue({ state: 'ask', sessions: 1 })
    vi.mocked(client.launchDefaultsGet).mockResolvedValue({ ...saved, permission_prompts: { state: 'ask', sessions: 1 } })
    await userEvent.click(toggle)
    await waitFor(() => expect(screen.queryByText(/New sessions use your saved choice/)).toBeNull())
    expect(screen.getByText(/^Off.*sessions that follow this setting.*Details → Permission prompts/)).toBeDefined()
  })

  it('defaults to allow and offers to include existing sessions and custom commands', async () => {
    const info = { ...serverInfo, features: ['auto-allow', 'permission-prompt-defaults'] }
    const client = show(['*'], { ...saved, permission_prompts: { state: 'allow', sessions: 1 } }, info)
    const toggle = await screen.findByRole('switch', { name: 'Always allow tool requests' })
    expect(toggle.getAttribute('aria-checked')).toBe('true')
    expect(screen.getByText(/^On by default.*new Enhanced sessions/)).toBeDefined()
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
    expect(screen.getByText(/Off.*waits in Needs you/)).toBeDefined()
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
    expect(await screen.findByText(/Saved by the Assistant/)).toBeDefined()
    expect(screen.queryByRole('switch', { name: 'Always allow in all my sessions' })).toBeNull()
  })
})
