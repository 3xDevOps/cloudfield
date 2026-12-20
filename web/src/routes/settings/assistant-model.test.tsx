import { act, cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { api } from '@/lib/api'
import type { AssistantSettings } from '@/lib/assistant-types'
import { AssistantSection } from '@/routes/settings/assistant'
import { useStore } from '@/store'
import { alice, fakeApi, serverInfo } from '@/test/fixtures'

vi.mock('@/lib/api', async (importOriginal) => {
  const { fakeApi } = await import('@/test/fixtures')
  return { ...await importOriginal<typeof import('@/lib/api')>(), api: fakeApi() }
})

const settings = { auto_approve: false, suggest_auto_approve: false, suggestion_off: false, share_view: true }

function show(agent?: string, stored: Partial<typeof settings> & { model?: string; model_agent?: string } = {}) {
  useStore.setState({
    ...useStore.getInitialState(),
    info: serverInfo,
    members: { [alice.id]: alice },
    capabilities: { gateway: 'remote', methods: ['*'], ws: [] },
  }, true)
  if (agent) {
    useStore.getState().setAssistantStatus({
      state: 'idle', agent, agents: [{ name: agent, display_name: 'Claude Code', ready: true }], confirmations: [], auto_approve: false, suggest_auto_approve: false, share_view: true,
    })
  }
  const client = fakeApi({ assistantSettings: vi.fn(async () => ({ ...settings, ...stored })) })
  render(<AssistantSection client={client} />)
  return client
}

beforeEach(() => {
  vi.mocked(api.agentModels).mockResolvedValue({ source: 'agent', default_label: 'Opus 5.5', models: [{ id: 'opus', name: 'Opus 5.5' }, { id: 'sonnet', name: 'Sonnet 5.5' }] })
})

afterEach(cleanup)

const trigger = () => screen.getByRole('combobox', { name: 'Model the assistant uses' })

describe('assistant model setting', () => {
  it('waits for the assistant to have an agent', async () => {
    show()
    expect(await screen.findByText('Choose the assistant’s agent first: open the assistant and sign in.')).toBeDefined()
    expect(screen.queryByRole('combobox', { name: 'Model the assistant uses' })).toBeNull()
  })

  it('stores the model picked from the agent’s list for that agent', async () => {
    const user = userEvent.setup()
    const client = show('claude')
    await waitFor(() => expect(trigger()).toHaveProperty('disabled', false))
    // A conversation keeps the default it started with, so the field names
    // no model for it, and it is a choice, not a placeholder.
    await waitFor(() => expect(useStore.getState().agentModels['/claude']?.result).toBeDefined())
    expect(trigger().textContent).toBe('Agent default')
    expect(trigger().querySelector('span.text-muted')).toBeNull()
    let answer = (_: AssistantSettings) => {}
    vi.mocked(client.assistantSettings).mockReturnValue(new Promise((resolve) => { answer = resolve }))
    await user.click(trigger())
    await user.click(await screen.findByRole('option', { name: /^Sonnet 5.5/ }))
    expect(client.assistantSettings).toHaveBeenLastCalledWith({ model: 'sonnet', model_agent: 'claude' })
    // The pick shows while it saves.
    expect(trigger().textContent).toBe('Sonnet 5.5')
    expect(trigger()).toHaveProperty('disabled', true)
    act(() => answer({ ...settings, model: 'sonnet', model_agent: 'claude' }))
    await waitFor(() => expect(trigger()).toHaveProperty('disabled', false))
    expect(trigger().textContent).toBe('Sonnet 5.5')
    expect(api.agentModels).toHaveBeenCalledWith('claude', undefined, false)
  })

  it('ignores a model stored for another agent', async () => {
    show('claude', { model: 'gpt-5', model_agent: 'codex' })
    await waitFor(() => expect(trigger()).toHaveProperty('disabled', false))
    expect(trigger().textContent).toBe('Agent default')
  })

  it('shows the server’s refusal', async () => {
    const user = userEvent.setup()
    const client = show('claude')
    await waitFor(() => expect(trigger()).toHaveProperty('disabled', false))
    const refusal = 'assistant: unknown model: claude does not offer "opus-9"; it offers opus, sonnet'
    vi.mocked(client.assistantSettings).mockRejectedValue(new Error(refusal))
    await user.click(trigger())
    await user.type(await screen.findByLabelText('Search models'), 'opus-9')
    await user.click(await screen.findByRole('option', { name: 'Use “opus-9”' }))
    expect((await screen.findByRole('alert')).textContent).toBe(refusal.replace('assistant: ', ''))
    expect(trigger().textContent).toBe('Agent default')
  })

  it('keeps a stored model the agent no longer lists, with a note', async () => {
    show('claude', { model: 'claude-retired-4', model_agent: 'claude' })
    await waitFor(() => expect(trigger()).toHaveProperty('disabled', false))
    expect(trigger().textContent).toBe('claude-retired-4')
    expect(await screen.findByText('Not in Claude Code’s list now. The assistant still asks for it; pick another model or Agent default to change it.')).toBeDefined()
  })

  it('goes back to Agent default while the model list fails', async () => {
    const user = userEvent.setup()
    vi.mocked(api.agentModels).mockRejectedValue(new Error('agent.models: probe failed'))
    const client = show('claude', { model: 'sonnet', model_agent: 'claude' })
    await waitFor(() => expect(trigger()).toHaveProperty('disabled', false))
    expect(trigger().textContent).toBe('sonnet')
    vi.mocked(client.assistantSettings).mockResolvedValue(settings)
    await user.click(trigger())
    expect(await screen.findByText('agent.models: probe failed')).toBeDefined()
    await user.click(screen.getByRole('option', { name: /^Agent default/ }))
    expect(client.assistantSettings).toHaveBeenLastCalledWith({ model: '', model_agent: 'claude' })
    await waitFor(() => expect(trigger().textContent).toBe('Agent default'))
    expect(screen.queryByText(/Not in Claude Code’s list now/)).toBeNull()
  })

  it('saves the model shown again, which another tab may have changed since', async () => {
    const user = userEvent.setup()
    const client = show('claude', { model: 'sonnet', model_agent: 'claude' })
    await waitFor(() => expect(trigger()).toHaveProperty('disabled', false))
    vi.mocked(client.assistantSettings).mockResolvedValue({ ...settings, model: 'sonnet', model_agent: 'claude' })
    await user.click(trigger())
    await user.click(await screen.findByRole('option', { name: /^Sonnet 5.5/ }))
    expect(client.assistantSettings).toHaveBeenLastCalledWith({ model: 'sonnet', model_agent: 'claude' })
  })
})
