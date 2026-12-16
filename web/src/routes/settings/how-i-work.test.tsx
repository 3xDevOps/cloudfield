import { act, cleanup, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type * as levelModule from '@/lib/assistant-level'
import { levelApi, type LevelGetResult } from '@/lib/assistant-level'
import type * as setupModule from '@/lib/assistant-setup'
import { setupApi, type SetupForm } from '@/lib/assistant-setup'
import { HowIWorkSection } from '@/routes/settings/how-i-work'
import { useStore } from '@/store'
import { alice, serverInfo } from '@/test/fixtures'
import { atViewport } from '@/test/viewport'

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
  ordinary: [],
  locked: {},
  rules_digest: 'r1',
  record: { version: 2, form_version: 1, path: 'new', outcome: 'defaults', level: 'carry', chips: [], offers: 1, via: 'dashboard',
    shown_at: '2026-12-15T10:00:00Z', changed_at: '2026-12-15T10:00:00Z', set_up_at: '2026-12-15T10:00:00Z' },
}

function show(features: string[], gateway: 'remote' | 'server' = 'remote') {
  useStore.setState({ ...useStore.getInitialState(), identityKey: 'alice', info: { ...serverInfo, features }, members: { [alice.id]: alice },
    capabilities: { gateway, methods: ['*'], ws: [] } }, true)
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
    expect(screen.getByText(/ · Level set to Carry it end to end · from the dashboard$/)).toBeDefined()
    expect(screen.getByText('“How much should I do without asking? Carry it end to end”')).toBeDefined()
  })

  it('shows the saved level and the level that applies where the team caps it everywhere, with why', async () => {
    const cap = { disabled: true, reason: 'Your team allows up to Answer the routine in web and docs (set by Mara, Dec 1, 10:00).', workspaces: ['web', 'docs'], admins: ['Mara'] }
    vi.mocked(setupApi.get).mockResolvedValue({ ...form, questions: [{ ...form.questions[0], options: [{ ...form.questions[0].options[0], cap }, form.questions[0].options[1]] }] })
    vi.mocked(levelApi.get).mockResolvedValue({ ...level, workspaces: [level.workspaces[0], { ...level.workspaces[2], effective: 'answer_routine', max: 'answer_routine' }] })
    show(['assistant-carry-answers'])
    expect(await screen.findByText('Saved: Carry it end to end · Applies: Answer the routine, the most your team allows')).toBeDefined()
    expect(screen.getAllByText(cap.reason)).toHaveLength(1)
    expect(screen.getByRole('button', { name: 'Ask an admin' })).toBeDefined()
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
    await userEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(screen.queryByRole('button', { name: 'Carry my work' })).toBeNull()
    await userEvent.click(screen.getByRole('button', { name: 'Review all answers' }))
    await userEvent.click(screen.getByRole('radio', { name: /Ask me everything/ }))
    await userEvent.click(screen.getByRole('button', { name: 'Ask me about everything' }))
    await waitFor(() => expect(setupApi.save).toHaveBeenCalledWith(expect.objectContaining({ digest: 'd1' }), 'answered', { level: 'ask_everything', chips: [] }))
    expect(await screen.findByText('Saved: Ask me everything.')).toBeDefined()
  })

  it('saves against the newer form after the team’s cap changed, keeping the answers', async () => {
    vi.mocked(setupApi.get).mockResolvedValue(form)
    vi.mocked(setupApi.save).mockResolvedValueOnce({ state: 'form_changed', record: form.record!, form: { ...form, digest: 'd2' } })
    vi.mocked(setupApi.save).mockResolvedValueOnce({ state: 'saved', record: { ...form.record!, version: 3, outcome: 'answered', level: 'ask_everything' } })
    show(['assistant-carry-answers'])
    await userEvent.click(await screen.findByRole('button', { name: 'Review all answers' }))
    await userEvent.click(screen.getByRole('radio', { name: /Ask me everything/ }))
    await userEvent.click(screen.getByRole('button', { name: 'Ask me about everything' }))
    expect(await screen.findByText(/What your team allows here changed/)).toBeDefined()
    await userEvent.click(screen.getByRole('button', { name: 'Ask me about everything' }))
    await waitFor(() => expect(setupApi.save).toHaveBeenLastCalledWith(expect.objectContaining({ digest: 'd2' }), 'answered', { level: 'ask_everything', chips: [] }))
  })

  it('keeps an open answer form on the versions it opened with when a newer read arrives', async () => {
    vi.mocked(setupApi.get).mockResolvedValue(form)
    vi.mocked(setupApi.save).mockResolvedValue({ state: 'saved', record: { ...form.record!, version: 3, outcome: 'answered', level: 'ask_everything' } })
    show(['assistant-carry-answers'])
    await userEvent.click(await screen.findByRole('button', { name: 'Review all answers' }))
    await userEvent.click(screen.getByRole('radio', { name: /Ask me everything/ }))
    vi.mocked(setupApi.get).mockResolvedValue({ ...form, level_version: 2, record: { ...form.record!, version: 3 } })
    act(() => window.dispatchEvent(new Event('focus')))
    await waitFor(() => expect(setupApi.get).toHaveBeenCalledTimes(2))
    await userEvent.click(screen.getByRole('button', { name: 'Ask me about everything' }))
    await waitFor(() => expect(setupApi.save).toHaveBeenCalled())
    const sent = vi.mocked(setupApi.save).mock.calls[0][0]
    expect([sent.level_version, sent.record?.version]).toEqual([1, 2])
  })

  it('changes the level on the version the editor opened on', async () => {
    vi.mocked(setupApi.get).mockResolvedValue(form)
    vi.mocked(levelApi.set).mockResolvedValue({ level: { ...level.level!, level: 'ask_everything', version: 4 } })
    show(['assistant-carry-answers'])
    await userEvent.click(await screen.findByRole('button', { name: 'Change' }))
    vi.mocked(levelApi.get).mockResolvedValue({ ...level, level: { ...level.level!, version: 4 } })
    act(() => window.dispatchEvent(new Event('focus')))
    await waitFor(() => expect(levelApi.get).toHaveBeenCalledTimes(2))
    await userEvent.click(screen.getByRole('radio', { name: 'Ask me everything' }))
    await userEvent.click(screen.getByRole('button', { name: 'Save' }))
    expect(levelApi.set).toHaveBeenCalledWith('ask_everything', 3)
  })

  it('never preselects a level the team caps in every workspace, and keeps it a choice tagged with the limit', async () => {
    vi.mocked(setupApi.get).mockResolvedValue(form)
    const capped = (max: string) => level.workspaces.map((w) => ({ ...w, max }))
    vi.mocked(levelApi.get).mockResolvedValue({ ...level, level: null, workspaces: capped('answer_routine') })
    show(['assistant-carry-answers'])
    await userEvent.click(await screen.findByRole('button', { name: 'Change' }))
    expect(screen.getByRole('radio', { name: 'Answer the routine' }).getAttribute('aria-checked')).toBe('true')
    cleanup()
    vi.mocked(levelApi.get).mockResolvedValue({ ...level, level: { ...level.level!, level: 'ask_everything' } })
    show(['assistant-carry-answers'])
    await userEvent.click(await screen.findByRole('button', { name: 'Change' }))
    await userEvent.click(screen.getByRole('radio', { name: /^Carry it end to end/ }))
    vi.mocked(levelApi.get).mockResolvedValue({ ...level, level: { ...level.level!, level: 'ask_everything' }, workspaces: capped('answer_routine') })
    act(() => window.dispatchEvent(new Event('focus')))
    await waitFor(() => expect(screen.getAllByText('Team limit: Answer the routine')).toHaveLength(2))
    expect((screen.getByRole('radio', { name: /^Carry it end to end/ }) as HTMLButtonElement).disabled).toBe(false)
    await userEvent.click(screen.getByRole('button', { name: 'Save' }))
    expect(levelApi.set).toHaveBeenCalledWith('carry', 3)
  })

  it('offers no level change before the setup is saved', async () => {
    vi.mocked(setupApi.get).mockResolvedValue({ ...form, record: { ...form.record!, outcome: 'shown', set_up_at: undefined } })
    vi.mocked(levelApi.get).mockResolvedValue({ ...level, level: null, changes: [] })
    show(['assistant-carry-answers'])
    expect(await screen.findByRole('button', { name: 'Answer them now' })).toBeDefined()
    await waitFor(() => expect(screen.getByText('No changes yet.')).toBeDefined())
    expect(screen.queryByRole('button', { name: 'Change' })).toBeNull()
  })

  it('offers only lower levels where no device is signed in, and says why', async () => {
    vi.mocked(setupApi.get).mockResolvedValue(form)
    vi.mocked(levelApi.get).mockResolvedValue({ ...level, level: { ...level.level!, level: 'answer_routine' } })
    vi.mocked(levelApi.set).mockResolvedValue({ level: { ...level.level!, level: 'ask_everything', version: 4 } })
    show(['assistant-carry-answers'], 'server')
    await userEvent.click(await screen.findByRole('button', { name: 'Change' }))
    const disabled = (name: RegExp) => (screen.getByRole('radio', { name }) as HTMLButtonElement).disabled
    expect([/^Carry it end to end/, /^Keep work moving/, /^Answer the routine/, /^Ask me everything/].map(disabled)).toEqual([true, true, false, false])
    const group = screen.getByRole('radiogroup', { name: 'Level' })
    const why = document.getElementById(group.getAttribute('aria-describedby') ?? '')
    expect(why?.textContent).toBe('Raising your level needs the Cloudfield app or CLI on a signed-in device.')
    await userEvent.click(screen.getByRole('radio', { name: /^Ask me everything/ }))
    await userEvent.click(screen.getByRole('button', { name: 'Save' }))
    expect(levelApi.set).toHaveBeenCalledWith('ask_everything', 3)
    cleanup()
    vi.mocked(levelApi.get).mockResolvedValue({ ...level, level: null })
    show(['assistant-carry-answers'], 'server')
    await userEvent.click(await screen.findByRole('button', { name: 'Change' }))
    expect(screen.getByRole('radio', { name: /^Ask me everything/ }).getAttribute('aria-checked')).toBe('true')
    expect([/^Carry it end to end/, /^Keep work moving/, /^Answer the routine/, /^Ask me everything/].map(disabled)).toEqual([true, true, true, false])
  })

  it('opens the editor on the saved level when the team caps it everywhere, and saves nothing unchanged', async () => {
    vi.mocked(setupApi.get).mockResolvedValue(form)
    vi.mocked(levelApi.get).mockResolvedValue({ ...level, workspaces: level.workspaces.map((w) => ({ ...w, max: 'answer_routine' })) })
    show(['assistant-carry-answers'])
    await userEvent.click(await screen.findByRole('button', { name: 'Change' }))
    expect(screen.getByRole('radio', { name: /^Carry it end to end/ }).getAttribute('aria-checked')).toBe('true')
    expect((screen.getByRole('button', { name: 'Save' }) as HTMLButtonElement).disabled).toBe(true)
  })

  it('says why the team lowers the level only when the saved level is above a limit', async () => {
    const cap = { disabled: false, reason: 'Your team allows up to Answer the routine in web; I work at that there.', workspaces: ['web'], admins: ['Mara'] }
    vi.mocked(setupApi.get).mockResolvedValue({ ...form, questions: [{ ...form.questions[0], options: [{ ...form.questions[0].options[0], cap }, form.questions[0].options[1]] }] })
    vi.mocked(levelApi.get).mockResolvedValue({ ...level, level: { ...level.level!, level: 'ask_everything' } })
    show(['assistant-carry-answers'])
    expect(await screen.findByText('Ask me everything')).toBeDefined()
    expect(screen.queryByText(cap.reason)).toBeNull()
    expect(screen.queryByRole('button', { name: 'Ask an admin' })).toBeNull()
  })

  it('reads the level again after the answers are saved, and the answers after the level is', async () => {
    vi.mocked(setupApi.get).mockResolvedValue(form)
    vi.mocked(setupApi.save).mockResolvedValue({ state: 'saved', record: { ...form.record!, version: 3, outcome: 'answered', level: 'ask_everything' } })
    vi.mocked(levelApi.set).mockResolvedValue({ level: { ...level.level!, level: 'ask_everything', version: 4 } })
    show(['assistant-carry-answers'])
    await userEvent.click(await screen.findByRole('button', { name: 'Review all answers' }))
    vi.mocked(levelApi.get).mockResolvedValue({ ...level, level: { ...level.level!, level: 'ask_everything', version: 4 } })
    await userEvent.click(screen.getByRole('radio', { name: /Ask me everything/ }))
    await userEvent.click(screen.getByRole('button', { name: 'Ask me about everything' }))
    const row = await screen.findByText('Saved: Ask me everything.')
    expect(row).toBeDefined()
    await waitFor(() => expect(levelApi.get).toHaveBeenCalledTimes(2))
    expect(await screen.findAllByText('Ask me everything')).not.toHaveLength(0)
    await userEvent.click(screen.getByRole('button', { name: 'Change' }))
    await userEvent.click(screen.getByRole('radio', { name: 'Answer the routine' }))
    await userEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(setupApi.get).toHaveBeenCalledTimes(3))
  })

  it('drops another member’s open answers when the signed-in member changes', async () => {
    vi.mocked(setupApi.get).mockResolvedValue(form)
    show(['assistant-carry-answers'])
    await userEvent.click(await screen.findByRole('button', { name: 'Review all answers' }))
    await userEvent.click(screen.getByRole('radio', { name: /Ask me everything/ }))
    act(() => useStore.setState({ identityKey: 'bob' }))
    expect(await screen.findByRole('button', { name: 'Review all answers' })).toBeDefined()
    expect(screen.queryByRole('button', { name: 'Ask me about everything' })).toBeNull()
    expect(setupApi.save).not.toHaveBeenCalled()
  })

  it('says when the Assistant is off and lists what it asks first about', async () => {
    vi.mocked(setupApi.get).mockResolvedValue({ ...form, assistant_off: true,
      questions: [...form.questions, { id: 'q3', kind: 'ask_first', text: 'Anything I should always ask you about first?', typed: true,
        options: [{ id: 'ci', label: 'CI changes' }] }],
      prefill: { level: 'carry', chips: ['ci'], typed: 'billing' } })
    show(['assistant-carry-answers'])
    expect(await screen.findByText('The Assistant is off. What you save here applies once you turn it on.')).toBeDefined()
    expect(screen.getByText('CI changes, “billing”')).toBeDefined()
    expect(screen.getByRole('button', { name: 'Change what I ask first' })).toBeDefined()
  })

  it('says in its own row which agents start ordinary sessions', async () => {
    const line = 'Could not check whether sessions with Codex start as carried sessions: read login: file too large'
    vi.mocked(setupApi.get).mockResolvedValue({ ...form, ordinary: [{ agent: 'codex', line }] })
    show(['assistant-carry-answers'])
    expect((await screen.findByRole('list', { name: 'Ordinary sessions' })).textContent).toBe(line)
    expect(screen.getByText('Ordinary sessions', { selector: 'p' })).toBeDefined()
    await userEvent.click(screen.getByRole('button', { name: 'Review all answers' }))
    expect(screen.getAllByRole('list', { name: 'Ordinary sessions' })).toHaveLength(1)
  })

  it('changes the level in a bottom sheet with Save pinned and the page dimmed on a phone', async () => {
    atViewport(390)
    vi.mocked(setupApi.get).mockResolvedValue(form)
    show(['assistant-carry-answers'])
    await userEvent.click(await screen.findByRole('button', { name: 'Change' }))
    const sheet = await screen.findByRole('dialog', { name: 'Level' })
    expect(within(sheet).getByRole('button', { name: 'Save' }).parentElement?.className).toContain('sticky')
    expect(document.querySelector('[data-slot=dialog-overlay]')).not.toBeNull()
  })

  it('keeps Settings’ form without first-use buttons after a conflict, says when the level alone moved, and reads the level again', async () => {
    vi.mocked(setupApi.get).mockResolvedValue(form)
    vi.mocked(setupApi.save).mockResolvedValue({ state: 'conflict', record: form.record!,
      form: { ...form, offer: 'form', level_version: 2, prefill: { level: 'ask_everything', chips: [] } } })
    show(['assistant-carry-answers'])
    await userEvent.click(await screen.findByRole('button', { name: 'Review all answers' }))
    await userEvent.click(screen.getByRole('button', { name: 'Carry my work' }))
    expect(await screen.findByText('Your level changed to Ask me everything since this opened. Check the answers and save again.')).toBeDefined()
    expect(screen.queryByRole('button', { name: 'Use defaults for now' })).toBeNull()
    expect(screen.queryByText(/Until you choose/)).toBeNull()
    await waitFor(() => expect(levelApi.get).toHaveBeenCalledTimes(2))
  })

  it('links every rule from what it asks first about, only where the Rules page exists', async () => {
    const asked = { ...form, questions: [...form.questions, { id: 'q3', kind: 'ask_first', text: 'Anything I should always ask you about first?',
      options: [{ id: 'ci', label: 'CI changes' }] }] }
    vi.mocked(setupApi.get).mockResolvedValue(asked)
    show(['assistant-carry-answers'])
    await screen.findByRole('button', { name: 'Change what I ask first' })
    expect(screen.queryByRole('button', { name: 'All rules' })).toBeNull()
    cleanup()
    for (const feature of ['assistant-memory', 'assistant-rules']) {
      show(['assistant-carry-answers', feature])
      await userEvent.click(await screen.findByRole('button', { name: 'All rules' }))
      expect(useStore.getState().route).toMatchObject({ name: 'settings', params: { section: 'rules' } })
      cleanup()
    }
  })

  it('shows no Ask me first row where the form asks nothing to check first', async () => {
    vi.mocked(setupApi.get).mockResolvedValue(form)
    show(['assistant-carry-answers', 'assistant-memory'])
    expect(await screen.findByText('Using the defaults')).toBeDefined()
    expect(screen.queryByText('Ask me first about')).toBeNull()
    expect(screen.queryByRole('button', { name: 'All rules' })).toBeNull()
  })

  it('shows the server’s refusal as it is', async () => {
    vi.mocked(setupApi.get).mockRejectedValue(new Error('assistant.setup.get: the setup questions are off on this server (assistant-carry-answers)'))
    show(['assistant-carry-answers'])
    expect(await screen.findByText(/the setup questions are off on this server/)).toBeDefined()
  })
})
