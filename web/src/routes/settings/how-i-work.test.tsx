import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type * as levelModule from '@/lib/assistant-level'
import { levelApi, type LevelGetResult } from '@/lib/assistant-level'
import type * as setupModule from '@/lib/assistant-setup'
import { setupApi, type SetupForm } from '@/lib/assistant-setup'
import { HowIWorkSection } from '@/routes/settings/how-i-work'
import { useStore } from '@/store'
import { alice, serverInfo } from '@/test/fixtures'

vi.mock('@/lib/assistant-setup', async (importOriginal) => {
  const actual = await importOriginal<typeof setupModule>()
  return { ...actual, setupApi: { get: vi.fn(), save: vi.fn() } }
})

vi.mock('@/lib/assistant-level', async (importOriginal) => {
  const actual = await importOriginal<typeof levelModule>()
  return { ...actual, levelApi: { get: vi.fn(), set: vi.fn() } }
})

const level: LevelGetResult = {
  level: { level: 'carry', accept: [1], version: 3, updated_at: '2026-12-15T10:00:00Z' },
  steps_on: [1],
  workspaces: [
    { workspace_id: 'ws-web', name: 'web', effective: 'answer_routine', max: 'answer_routine' },
    { workspace_id: 'ws-api', name: 'api', effective: 'paused', max: 'carry', pause: { workspace_id: 'ws-api', paused_at: '2026-12-15T09:00:00Z', paused_by: 'Mara', via: 'dashboard' } },
    { workspace_id: 'ws-docs', name: 'docs', effective: 'carry', max: 'carry' },
  ],
  changes: [{ version: 3, from: 'answer_routine', to: 'carry', words: 'How much should I do without asking? Carry it end to end', source_ref: 'setup:v1:q2', via: 'dashboard', at: '2026-12-15T10:00:00Z' }],
}

const form: SetupForm = {
  form_version: 1,
  digest: 'd1',
  offer: 'none',
  opening: [],
  questions: [{ id: 'q2', kind: 'level', text: 'How much should I do without asking?', options: [
    { id: 'carry', label: 'Carry it end to end' }, { id: 'ask_everything', label: 'Ask me everything' }] }],
  summary: [],
  prefill: { level: 'carry', chips: [] },
  steps: [1],
  level_version: 1,
  assistant_off: false,
  record: { version: 2, form_version: 1, path: 'new', outcome: 'defaults', level: 'carry', chips: [], offers: 1, via: 'dashboard',
    shown_at: '2026-12-15T10:00:00Z', changed_at: '2026-12-15T10:00:00Z' },
}

function show(features: string[]) {
  useStore.setState({ ...useStore.getInitialState(), info: { ...serverInfo, features }, members: { [alice.id]: alice } }, true)
  render(<HowIWorkSection />)
}

beforeEach(() => {
  vi.mocked(levelApi.get).mockResolvedValue(level)
})

afterEach(() => {
  cleanup()
  vi.clearAllMocks()
})

describe('How I work', () => {
  it('is absent and reads nothing with carried answers off', () => {
    show([])
    expect(screen.queryByRole('region', { name: 'How I work' })).toBeNull()
    expect(setupApi.get).not.toHaveBeenCalled()
    expect(levelApi.get).not.toHaveBeenCalled()
  })

  it('shows the level, the workspaces that change it and each change with its words', async () => {
    vi.mocked(setupApi.get).mockResolvedValue(form)
    show(['assistant-carry-answers'])
    expect(await screen.findByText('web: Answer the routine, the most your team allows there')).toBeDefined()
    expect(screen.getByText('api: paused')).toBeDefined()
    expect(screen.queryByText(/^docs:/)).toBeNull()
    expect(screen.getByText(/· Carry it end to end · “How much should I do without asking\? Carry it end to end” · dashboard/)).toBeDefined()
  })

  it('changes the level against the version it read and shows a refusal as it is', async () => {
    vi.mocked(setupApi.get).mockResolvedValue(form)
    vi.mocked(levelApi.set).mockRejectedValueOnce(new Error('assistant.level.set: the level was changed since you read it'))
    show(['assistant-carry-answers'])
    await userEvent.click(await screen.findByRole('button', { name: 'Change' }))
    await userEvent.click(screen.getByRole('radio', { name: 'Ask me everything' }))
    await userEvent.click(screen.getByRole('button', { name: 'Save' }))
    expect(levelApi.set).toHaveBeenCalledWith('ask_everything', 3)
    expect((await screen.findByRole('alert')).textContent).toBe('the level was changed since you read it')
  })

  it('shows the setup state and reopens the form, without Use defaults', async () => {
    vi.mocked(setupApi.get).mockResolvedValue(form)
    vi.mocked(setupApi.save).mockResolvedValue({ state: 'saved', record: { ...form.record!, version: 3, outcome: 'answered', level: 'ask_everything' } })
    show(['assistant-carry-answers'])
    expect(await screen.findByText('Using the defaults')).toBeDefined()
    await userEvent.click(screen.getByRole('button', { name: 'Review all answers' }))
    expect(screen.queryByRole('button', { name: 'Use defaults for now' })).toBeNull()
    await userEvent.click(screen.getByRole('radio', { name: /Ask me everything/ }))
    await userEvent.click(screen.getByRole('button', { name: 'Ask me about everything' }))
    await waitFor(() => expect(setupApi.save).toHaveBeenCalledWith(expect.objectContaining({ digest: 'd1' }), 'answered', { level: 'ask_everything', chips: [] }))
    expect(await screen.findByText('Saved: Ask me everything.')).toBeDefined()
  })

  it('shows the server’s refusal as it is', async () => {
    vi.mocked(setupApi.get).mockRejectedValue(new Error('assistant.setup.get: the setup questions are off on this server (assistant-carry-answers)'))
    show(['assistant-carry-answers'])
    expect(await screen.findByText(/the setup questions are off on this server/)).toBeDefined()
  })
})
