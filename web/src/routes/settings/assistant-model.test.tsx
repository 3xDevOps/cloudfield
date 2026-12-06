import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { api } from '@/lib/api'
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
    expect(trigger().textContent).toBe('Agent default')
    vi.mocked(client.assistantSettings).mockResolvedValue({ ...settings, model: 'sonnet', model_agent: 'claude' })
    await user.click(trigger())
    await user.click(await screen.findByRole('option', { name: /^Sonnet 5.5/ }))
    expect(client.assistantSettings).toHaveBeenLastCalledWith({ model: 'sonnet', model_agent: 'claude' })
    await waitFor(() => expect(trigger().textContent).toBe('Sonnet 5.5'))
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
})
