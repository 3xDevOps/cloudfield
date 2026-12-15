import { act, cleanup, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { AppShell } from '@/components/shell/app-shell'
import type * as apiModule from '@/lib/api'
import { api } from '@/lib/api'
import type * as setupModule from '@/lib/assistant-setup'
import { setupApi, type SetupAnswers, type SetupForm, type SetupOutcome, type SetupRecord } from '@/lib/assistant-setup'
import type { AssistantStatus } from '@/lib/assistant-types'
import { useStore } from '@/store'
import { useSetupStore } from '@/store/assistant-setup'
import { alice, serverInfo, workspace } from '@/test/fixtures'
import { StubSocket } from '@/test/stub-socket'
import { exampleLines, primaryLabel } from './examples'

vi.mock('@/lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof apiModule>()
  const { fakeApi } = await import('@/test/fixtures')
  return { ...actual, api: fakeApi() }
})

vi.mock('@/lib/assistant-setup', async (importOriginal) => {
  const actual = await importOriginal<typeof setupModule>()
  return { ...actual, setupApi: { get: vi.fn(), save: vi.fn() } }
})

Element.prototype.scrollIntoView = vi.fn()

class SizedObserver {
  constructor(private readonly callback: ResizeObserverCallback) {}
  observe(target: Element) {
    const box = [{ blockSize: 24, inlineSize: 400 }]
    this.callback([{ target, contentRect: { height: 24, width: 400 }, borderBoxSize: box, contentBoxSize: box } as unknown as ResizeObserverEntry], this as unknown as ResizeObserver)
  }
  unobserve() {}
  disconnect() {}
}

const ready = [{ name: 'claude', display_name: 'Claude Code', ready: true }]

function status(over: Partial<AssistantStatus> = {}): AssistantStatus {
  return { state: 'idle', agent: 'claude', agents: ready, confirmations: [], auto_approve: false, suggest_auto_approve: false, share_view: true, approval_chosen: false, ...over }
}

const levelOptions = [
  { id: 'carry', label: 'Carry it end to end', tag: 'Default', line: 'Answer routine questions now.' },
  { id: 'keep_moving', label: 'Keep work moving', line: 'Answer routine questions now. Message, relaunch and open pull requests once that is switched on here.' },
  { id: 'answer_routine', label: 'Answer the routine', line: 'Answer your sessions’ questions when a listed option fits.' },
  { id: 'ask_everything', label: 'Ask me everything', line: 'Answer nothing myself.' },
]

function form(over: Partial<SetupForm> = {}): SetupForm {
  return {
    form_version: 1,
    digest: 'd1',
    offer: 'form',
    opening: ['I answer your sessions’ routine questions and allow or deny a tool’s one-time permission, then tell you what I did.'],
    questions: [
      { id: 'q2', kind: 'level', text: 'How much should I do without asking?', options: levelOptions },
      { id: 'q3', kind: 'ask_first', text: 'Anything I should always ask you about first?', tag: 'Optional', typed: true, optional: true,
        placeholder: 'Something else, in your words',
        options: [{ id: 'migrations', label: 'Database migrations' }, { id: 'ci', label: 'CI changes' }] },
    ],
    summary: [{ id: 'answers_budget', text: 'Up to 40 answers a day for each session’s work; past that, questions come to you.' }],
    prefill: { level: 'carry', chips: [] },
    steps: [1],
    level_version: 0,
    assistant_off: false,
    ordinary: [],
    locked: {},
    rules_digest: 'r1',
    ...over,
  }
}

const record = { version: 1, form_version: 1, path: 'new' as const, outcome: 'shown' as const, level: 'carry', chips: [], offers: 1, via: 'dashboard', shown_at: '2026-12-15T10:00:00Z', changed_at: '2026-12-15T10:00:00Z' }

/**
 * A server that keeps the record and the level as assistant.setup.save does: the offer follows the record, and a save on
 * an older record or level version is a conflict. `elsewhere` answers from another device.
 */
function fakeServer(existing = false) {
  const s: { record?: SetupRecord; level: string; levelVersion: number } = { level: '', levelVersion: 0 }
  const offer = (): SetupForm['offer'] => !s.record ? (existing ? 'card' : 'form')
    : (s.record.outcome === 'shown' || s.record.outcome === 'defaults') && s.record.offers < 2 ? 'form' : 'none'
  const current = () => form({ offer: offer(), record: s.record, level_version: s.levelVersion,
    prefill: { level: s.level || (existing ? 'keep_moving' : 'carry'), chips: s.record?.chips ?? [] } })
  const write = (outcome: SetupOutcome, answers?: SetupAnswers, level?: string) => {
    if (level !== undefined) {
      s.level = level
      s.levelVersion++
    }
    const prev = s.record
    s.record = { ...record, path: existing ? 'existing' : 'new', version: (prev?.version ?? 0) + 1, outcome, level: s.level,
      chips: answers?.chips ?? prev?.chips ?? [], offers: (prev?.offers ?? 0) + (outcome === 'shown' ? 1 : 0), changed_at: '2026-12-15T11:00:00Z' }
    return s.record
  }
  vi.mocked(setupApi.get).mockImplementation(async () => current())
  vi.mocked(setupApi.save).mockImplementation(async (f, outcome, answers) => {
    if ((f.record?.version ?? 0) !== (s.record?.version ?? 0) || f.level_version !== s.levelVersion) {
      return { state: 'conflict', record: s.record ?? record, form: current() }
    }
    const level = outcome === 'answered' ? answers?.level : outcome === 'shown' && !s.record && !s.level ? 'carry' : undefined
    return { state: 'saved', record: write(outcome, answers, level) }
  })
  return { server: s, elsewhere: (level: string, chips: string[]) => write('answered', { level, chips }, level) }
}

const sentBases = () => vi.mocked(setupApi.save).mock.calls.map((c) => [c[1], c[0].record?.version ?? 0, c[0].level_version])

beforeEach(() => {
  vi.stubGlobal('ResizeObserver', SizedObserver)
  StubSocket.install()
  localStorage.clear()
  useSetupStore.setState(useSetupStore.getInitialState(), true)
  useStore.setState({
    ...useStore.getInitialState(),
    assistantStatus: status(),
    info: { ...serverInfo, features: [...(serverInfo.features ?? []), 'assistant-carry-answers'] },
    members: { [alice.id]: alice },
    workspaces: { [workspace.id]: workspace },
    hydrated: true,
    route: { name: 'board', params: {} },
    capabilities: { gateway: 'remote', methods: ['*'], ws: ['events', 'attach'] },
    onboarded: true,
  }, true)
  vi.mocked(api.assistantStatus).mockResolvedValue(status())
  vi.mocked(setupApi.get).mockResolvedValue(form())
  vi.mocked(setupApi.save).mockResolvedValue({ state: 'saved', record })
})

afterEach(async () => {
  cleanup()
  await Promise.resolve()
  vi.clearAllMocks()
  vi.unstubAllGlobals()
})

async function openPanel() {
  render(<AppShell />)
  await userEvent.click(await screen.findByRole('button', { name: 'Assistant' }))
  return screen.findByRole('complementary', { name: 'Assistant' })
}

const outcomes = () => vi.mocked(setupApi.save).mock.calls.map((c) => c[1])

describe('the setup questions', () => {
  it('show on a deliberate open in place of the approval card and record the first show once', async () => {
    const aside = await openPanel()
    expect(await within(aside).findByRole('region', { name: 'How I work' })).toBeDefined()
    expect(within(aside).queryByRole('group', { name: 'How should your assistant act?' })).toBeNull()
    await waitFor(() => expect(outcomes()).toEqual(['shown']))
    vi.mocked(setupApi.get).mockResolvedValue(form({ record }))
    window.dispatchEvent(new Event('focus'))
    await waitFor(() => expect(setupApi.get).toHaveBeenCalledTimes(3))
    expect(outcomes()).toEqual(['shown'])
  })

  it('are never read for a member who does not open the panel', () => {
    render(<AppShell />)
    expect(setupApi.get).not.toHaveBeenCalled()
  })

  it('are not read before sign-in', async () => {
    useStore.setState({ assistantStatus: status({ state: 'setup' }) })
    vi.mocked(api.assistantStatus).mockResolvedValue(status({ state: 'setup' }))
    await openPanel()
    expect(setupApi.get).not.toHaveBeenCalled()
  })

  it('wait while a card waits in the panel', async () => {
    const card = { id: 'c1', method: 'run.kill', summary: 'Stop session run-8x2', params: { run_id: 'run-8x2' },
      created_at: '2026-10-14T10:00:00Z', expires_at: '2099-10-14T10:10:00Z' }
    useStore.setState({ assistantStatus: status({ confirmations: [card] }) })
    vi.mocked(api.assistantStatus).mockResolvedValue(status({ confirmations: [card] }))
    const aside = await openPanel()
    expect(await within(aside).findByText('Stop session run-8x2')).toBeDefined()
    await new Promise((resolve) => setTimeout(resolve, 50))
    expect(within(aside).queryByRole('region', { name: 'How I work' })).toBeNull()
    expect(outcomes()).toEqual([])
  })

  it('leave the approval card in place with the feature off', async () => {
    useStore.setState({ info: serverInfo })
    const aside = await openPanel()
    expect(await within(aside).findByRole('group', { name: 'How should your assistant act?' })).toBeDefined()
    expect(within(aside).queryByRole('region', { name: 'How I work' })).toBeNull()
    expect(setupApi.get).not.toHaveBeenCalled()
  })

  it('keep the default on Use defaults for now and close for this visit', async () => {
    const aside = await openPanel()
    await waitFor(() => expect(outcomes()).toEqual(['shown']))
    await userEvent.click(within(aside).getByRole('button', { name: 'Use defaults for now' }))
    await waitFor(() => expect(outcomes()).toEqual(['shown', 'defaults']))
    expect(vi.mocked(setupApi.save).mock.calls[1][2]).toBeUndefined()
    expect(await within(aside).findByText(/Using the defaults: Carry it end to end/)).toBeDefined()
    expect(within(aside).queryByRole('region', { name: 'How I work' })).toBeNull()
  })

  it('step aside for a prompt the person sends, which goes to the conversation', async () => {
    const aside = await openPanel()
    await within(aside).findByRole('region', { name: 'How I work' })
    await userEvent.type(within(aside).getByRole('textbox', { name: 'Message the assistant' }), 'What is running?{Enter}')
    await waitFor(() => expect(within(aside).queryByRole('region', { name: 'How I work' })).toBeNull())
    expect(outcomes()).toEqual(['shown'])
  })

  it('stay closed after Use defaults for now when a card comes and goes in the same visit', async () => {
    const aside = await openPanel()
    await waitFor(() => expect(outcomes()).toEqual(['shown']))
    vi.mocked(setupApi.get).mockResolvedValue(form({ record: { ...record, outcome: 'defaults' } }))
    await userEvent.click(within(aside).getByRole('button', { name: 'Use defaults for now' }))
    await waitFor(() => expect(within(aside).queryByRole('region', { name: 'How I work' })).toBeNull())
    const card = { id: 'c1', method: 'run.kill', summary: 'Stop session run-8x2', params: { run_id: 'run-8x2' },
      created_at: '2026-10-14T10:00:00Z', expires_at: '2099-10-14T10:10:00Z' }
    act(() => useStore.getState().setAssistantStatus(status({ confirmations: [card] })))
    expect(await within(aside).findByText('Stop session run-8x2')).toBeDefined()
    act(() => useStore.getState().setAssistantStatus(status()))
    await waitFor(() => expect(within(aside).queryByText('Stop session run-8x2')).toBeNull())
    await new Promise((resolve) => setTimeout(resolve, 50))
    expect(within(aside).queryByRole('region', { name: 'How I work' })).toBeNull()
  })

  it('leave the empty conversation and its suggestions once closed, though the approval question was never answered', async () => {
    vi.mocked(setupApi.get).mockResolvedValue(form({ offer: 'none', record: { ...record, outcome: 'answered', offers: 2 } }))
    const aside = await openPanel()
    expect(await within(aside).findByRole('region', { name: 'Suggestions' })).toBeDefined()
  })

  it('name the effect on the button and in the example lines as the answers change', async () => {
    const aside = await openPanel()
    const region = await within(aside).findByRole('region', { name: 'How I work' })
    expect(within(region).getByRole('button', { name: 'Carry my work' })).toBeDefined()
    expect(within(region).getByText('A session asks which flag name to use → I answer it.')).toBeDefined()
    await userEvent.click(within(region).getByRole('radio', { name: /Ask me everything/ }))
    expect(within(region).getByRole('button', { name: 'Ask me about everything' })).toBeDefined()
    expect(within(region).getByText('A session asks which flag name to use → comes to you, with my pick.')).toBeDefined()
    await userEvent.click(within(region).getByRole('checkbox', { name: 'CI changes' }))
    expect(within(region).getByText('A session changes a CI file → comes to you.')).toBeDefined()
    await userEvent.click(within(region).getByRole('button', { name: 'Ask me about everything' }))
    await waitFor(() => expect(outcomes()).toContain('answered'))
    const saved = vi.mocked(setupApi.save).mock.calls.find((c) => c[1] === 'answered')
    expect(saved?.[2]).toEqual({ level: 'ask_everything', chips: ['ci'] })
    expect(await within(aside).findByText('Saved: Ask me everything. Ask me first about CI changes.')).toBeDefined()
  })

  it('lock a kept restriction ticked and an edited rule unticked, each with its reason and the way to Rules', async () => {
    vi.mocked(setupApi.get).mockResolvedValue(form({ prefill: { level: 'carry', chips: ['ci'] },
      locked: { ci: { rule: 'rul-ci0000001', why: 'kept' }, migrations: { rule: 'rul-mig000001', why: 'edited' }, typed: { rule: 'rul-typ000001', why: 'edited' } } }))
    const aside = await openPanel()
    const region = await within(aside).findByRole('region', { name: 'How I work' })
    const ci = within(region).getByRole('checkbox', { name: 'CI changes' })
    expect(ci.getAttribute('aria-checked')).toBe('true')
    expect(ci.hasAttribute('disabled')).toBe(true)
    expect(document.getElementById(ci.getAttribute('aria-describedby')!)?.textContent).toMatch(/^Restriction kept · Review or lift in Rules/)
    const mig = within(region).getByRole('checkbox', { name: 'Database migrations' })
    expect(mig.getAttribute('aria-checked')).toBe('false')
    expect(mig.hasAttribute('disabled')).toBe(true)
    expect(document.getElementById(mig.getAttribute('aria-describedby')!)?.textContent).toMatch(/^Edited in Rules · Open Rules/)
    const typed = within(region).getByRole('textbox', { name: 'Something else, in your words' }) as HTMLInputElement
    expect(typed.disabled).toBe(true)
    expect(within(region).getByRole('button', { name: 'Open Rules: Database migrations' })).toBeDefined()
    expect(within(region).getByRole('button', { name: 'Open Rules: Something else, in your words' })).toBeDefined()
    await userEvent.click(within(region).getByRole('button', { name: 'Review or lift in Rules: CI changes' }))
    expect(useStore.getState().route).toEqual({ name: 'settings', params: { section: 'rules' } })
  })

  it('show the answers read-only, with the server’s reason, where it takes no new rules', async () => {
    const [level, askFirst] = form().questions
    vi.mocked(setupApi.get).mockResolvedValue(form({ prefill: { level: 'carry', chips: ['ci'] },
      questions: [level, { ...askFirst, read_only: true, note: 'The Assistant’s memory is off on this server, so these answers stay as they are.' }] }))
    const aside = await openPanel()
    const region = await within(aside).findByRole('region', { name: 'How I work' })
    for (const name of ['CI changes', 'Database migrations']) expect(within(region).getByRole('checkbox', { name }).hasAttribute('disabled')).toBe(true)
    expect((within(region).getByRole('textbox', { name: 'Something else, in your words' }) as HTMLInputElement).disabled).toBe(true)
    expect(within(region).getByText('The Assistant’s memory is off on this server, so these answers stay as they are.')).toBeDefined()
    expect(within(region).getByRole('radio', { name: /Ask me everything/ }).hasAttribute('disabled')).toBe(false)
  })

  it('say the rules changed when a rule moved in Settings > Rules while the form was open', async () => {
    vi.mocked(setupApi.get).mockResolvedValue(form({ record, prefill: { level: 'carry', chips: ['ci'] } }))
    const aside = await openPanel()
    vi.mocked(setupApi.save).mockResolvedValue({ state: 'conflict', record, form: form({ record, rules_digest: 'r2', prefill: { level: 'carry', chips: [] } }) })
    await userEvent.click(within(aside).getByRole('button', { name: 'Carry my work' }))
    expect(await within(aside).findByText('Your rules changed in Settings > Rules since this opened. Check the answers and save again.')).toBeDefined()
    expect(within(aside).getByRole('checkbox', { name: 'CI changes' }).getAttribute('aria-checked')).toBe('false')
  })

  it('keep a capped option a choice, tagged with the limit, and say why once it is chosen, with who can change it', async () => {
    const cap = { disabled: true, reason: 'Your team allows up to Answer the routine in web (set by Mara, 1 Dec 2026).', workspaces: ['web'],
      admins: ['Mara'], request: 'Please let Assistants work at Carry it end to end in web (workspace settings → Assistants).' }
    vi.mocked(setupApi.get).mockResolvedValue(form({
      prefill: { level: 'answer_routine', chips: [] },
      questions: [{ ...form().questions[0], options: levelOptions.map((o) => (o.id === 'carry' || o.id === 'keep_moving' ? { ...o, cap, tag: 'Team limit: Answer the routine' } : o)) }, form().questions[1]],
    }))
    const aside = await openPanel()
    const region = await within(aside).findByRole('region', { name: 'How I work' })
    const carry = within(region).getByRole('radio', { name: /Carry it end to end/ }) as HTMLButtonElement
    expect(carry.disabled).toBe(false)
    expect(carry.closest('div')?.textContent).toContain('Team limit: Answer the routine')
    expect(carry.closest('div')?.textContent).not.toContain('Default')
    expect(within(region).queryByText(cap.reason)).toBeNull()
    await userEvent.click(carry)
    expect(within(region).getAllByText(cap.reason).length).toBe(1)
    expect(within(region).getAllByRole('button', { name: 'Ask an admin' }).length).toBe(1)
    await userEvent.click(within(region).getByRole('button', { name: 'Carry my work' }))
    await waitFor(() => expect(vi.mocked(setupApi.save).mock.calls.find((c) => c[1] === 'answered')?.[2]).toEqual({ level: 'carry', chips: [] }))
  })

  it('name who can change a cap and the request to send them', async () => {
    const cap = { disabled: false, reason: 'Your team allows up to Answer the routine in web; I work at that there.', workspaces: ['web'],
      admins: ['Mara'], request: 'Please let Assistants work at Carry it end to end in web (workspace settings → Assistants).' }
    vi.mocked(setupApi.get).mockResolvedValue(form({
      questions: [{ ...form().questions[0], options: levelOptions.map((o) => (o.id === 'carry' ? { ...o, cap } : o)) }, form().questions[1]],
    }))
    const aside = await openPanel()
    const region = await within(aside).findByRole('region', { name: 'How I work' })
    await userEvent.click(within(region).getByRole('button', { name: 'Ask an admin' }))
    const sheet = await screen.findByRole('dialog', { name: 'Ask an admin' })
    expect(within(sheet).getByText(/Who can change this: Mara\./)).toBeDefined()
    expect(within(sheet).getByText(cap.request)).toBeDefined()
    expect(within(sheet).getByRole('button', { name: 'Copy request' })).toBeDefined()
  })

  it('show the answers saved on another device on a conflict, as their rules now stand', async () => {
    const aside = await openPanel()
    await waitFor(() => expect(outcomes()).toEqual(['shown']))
    const saved = { ...record, version: 2, outcome: 'answered' as const, level: 'answer_routine', chips: ['migrations', 'ci'] }
    vi.mocked(setupApi.save).mockResolvedValue({ state: 'conflict', record: saved,
      form: form({ offer: 'none', record: saved, prefill: { level: 'answer_routine', chips: ['migrations'] } }) })
    await userEvent.click(within(aside).getByRole('button', { name: 'Carry my work' }))
    const notice = await within(aside).findByText(/Saved on your other device at .*: Answer the routine\. Ask me first about Database migrations\./)
    const region = within(aside).getByRole('region', { name: 'How I work' })
    expect(notice.closest('[data-slot=callout]')?.getAttribute('role')).toBe('status')
    expect(notice.compareDocumentPosition(within(region).getByRole('radio', { name: /Carry it end to end/ })) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect((within(aside).getByRole('checkbox', { name: 'Database migrations' }) as HTMLButtonElement).getAttribute('aria-checked')).toBe('true')
  })

  it('say under the level choices which agents start ordinary sessions, and why', async () => {
    const line = 'Sessions with Codex start as ordinary sessions, with your GitHub login: a credential path in its home is a link.'
    vi.mocked(setupApi.get).mockResolvedValue(form({ ordinary: [{ agent: 'codex', reason: 'home_links', line, detail: 'File: ~/.codex/auth.json' }] }))
    const aside = await openPanel()
    const region = await within(aside).findByRole('region', { name: 'How I work' })
    const list = within(region).getByRole('list', { name: 'Ordinary sessions' })
    expect(list.textContent).toBe(`${line} File: ~/.codex/auth.json`)
    expect(within(list).getByText('~/.codex/auth.json').tagName).toBe('CODE')
    const level = within(region).getByRole('radio', { name: /Ask me everything/ })
    expect(level.compareDocumentPosition(list) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(list.compareDocumentPosition(within(region).getByRole('checkbox', { name: 'CI changes' })) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })

  it('show the server’s error when a save fails, with nothing changed', async () => {
    const aside = await openPanel()
    await waitFor(() => expect(outcomes()).toEqual(['shown']))
    vi.mocked(setupApi.save).mockRejectedValue(new Error('assistant.setup.save: form version 2 is not offered; reload the setup questions'))
    await userEvent.click(within(aside).getByRole('button', { name: 'Carry my work' }))
    expect((await within(aside).findByRole('alert')).textContent).toBe('Not saved · form version 2 is not offered; reload the setup questions. Nothing changed.')
  })

  it('give a member who used the Assistant before the card, and keep their settings', async () => {
    vi.mocked(setupApi.get).mockResolvedValue(form({ offer: 'card', prefill: { level: 'keep_moving', chips: [] } }))
    const aside = await openPanel()
    const card = await within(aside).findByRole('group', { name: 'How I work' })
    await waitFor(() => expect(outcomes()).toEqual(['card_shown']))
    await userEvent.click(within(card).getByRole('button', { name: 'Keep current settings' }))
    await waitFor(() => expect(outcomes()).toEqual(['card_shown', 'kept']))
    expect(await within(aside).findByText(/Kept your current settings/)).toBeDefined()
  })
})

describe('the setup questions against a server that keeps state', () => {
  it('keep the second visit’s form after its show is recorded, and save on the versions it committed', async () => {
    const { server } = fakeServer()
    server.record = { ...record, version: 2, outcome: 'defaults', offers: 1 }
    server.level = 'carry'
    server.levelVersion = 1
    const aside = await openPanel()
    const region = await within(aside).findByRole('region', { name: 'How I work' })
    await waitFor(() => expect(outcomes()).toEqual(['shown']))
    expect(await setupApi.get()).toHaveProperty('offer', 'none')
    expect(within(region).getByText('You took the defaults last time. Want to choose?')).toBeDefined()
    await userEvent.click(within(region).getByRole('radio', { name: /Ask me everything/ }))
    await userEvent.click(within(region).getByRole('button', { name: 'Ask me about everything' }))
    expect(await within(aside).findByText('Saved: Ask me everything.')).toBeDefined()
    expect(sentBases()).toEqual([['shown', 2, 1], ['answered', 3, 1]])
  })

  it('keep the card after recording it, and keep the settings on the version it committed', async () => {
    fakeServer(true)
    const aside = await openPanel()
    const card = await within(aside).findByRole('group', { name: 'How I work' })
    await waitFor(() => expect(outcomes()).toEqual(['card_shown']))
    await userEvent.click(within(card).getByRole('button', { name: 'Keep current settings' }))
    expect(await within(aside).findByText(/Kept your current settings/)).toBeDefined()
    expect(sentBases()).toEqual([['card_shown', 0, 0], ['kept', 1, 0]])
  })

  it('stay open with the other device’s answers on a conflict, and save them again on the newer versions', async () => {
    const { elsewhere } = fakeServer()
    const aside = await openPanel()
    const region = await within(aside).findByRole('region', { name: 'How I work' })
    await waitFor(() => expect(outcomes()).toEqual(['shown']))
    elsewhere('answer_routine', ['migrations'])
    await userEvent.click(within(region).getByRole('button', { name: 'Carry my work' }))
    expect(await within(aside).findByText(/Saved on your other device at .*: Answer the routine\. Ask me first about Database migrations\./)).toBeDefined()
    expect(within(aside).getByRole('checkbox', { name: 'Database migrations' }).getAttribute('aria-checked')).toBe('true')
    expect(within(aside).queryByRole('button', { name: 'Use defaults for now' })).toBeNull()
    expect(within(aside).queryByText(/Until you choose/)).toBeNull()
    await userEvent.click(within(aside).getByRole('button', { name: 'Answer the routine for me' }))
    expect(await within(aside).findByText('Saved: Answer the routine. Ask me first about Database migrations.')).toBeDefined()
    expect(sentBases().at(-1)).toEqual(['answered', 2, 2])
  })

  it('say only that the level changed when the level alone moved since the form opened', async () => {
    const { server } = fakeServer()
    const aside = await openPanel()
    const region = await within(aside).findByRole('region', { name: 'How I work' })
    await waitFor(() => expect(outcomes()).toEqual(['shown']))
    server.level = 'ask_everything'
    server.levelVersion++
    await userEvent.click(within(region).getByRole('button', { name: 'Carry my work' }))
    expect(await within(aside).findByText('Your level changed to Ask me everything since this opened. Check the answers and save again.')).toBeDefined()
    expect(within(aside).queryByText(/Saved on your other device/)).toBeNull()
  })

  it('read again, without recording the show twice, when the read after it fails', async () => {
    fakeServer()
    const get = vi.mocked(setupApi.get).getMockImplementation()!
    vi.mocked(setupApi.get).mockImplementationOnce(get).mockRejectedValueOnce(new Error('assistant.setup.get: read caps: database is locked'))
    const aside = await openPanel()
    const alert = await within(aside).findByRole('alert')
    expect(alert.textContent).toContain('The setup questions did not load · read caps: database is locked')
    await userEvent.click(within(alert).getByRole('button', { name: 'Try again' }))
    expect(await within(aside).findByRole('region', { name: 'How I work' })).toBeDefined()
    expect(outcomes()).toEqual(['shown'])
  })

  it('end the visit with the answers saved on another device when the window comes back', async () => {
    const { elsewhere } = fakeServer()
    const aside = await openPanel()
    await within(aside).findByRole('region', { name: 'How I work' })
    await waitFor(() => expect(outcomes()).toEqual(['shown']))
    await waitFor(() => expect(setupApi.get).toHaveBeenCalledTimes(2))
    elsewhere('ask_everything', [])
    act(() => window.dispatchEvent(new Event('focus')))
    expect(await within(aside).findByText(/Saved on your other device at .*: Ask me everything\./)).toBeDefined()
    expect(within(aside).queryByRole('region', { name: 'How I work' })).toBeNull()
    expect(outcomes()).toEqual(['shown'])
  })

  it('give a way back when the first show is refused, and claim no default', async () => {
    fakeServer()
    vi.mocked(setupApi.save).mockRejectedValue(new Error('assistant.setup.save: changing what the Assistant may do without asking needs the Cloudfield app or CLI on a signed-in device'))
    const aside = await openPanel()
    expect((await within(aside).findByRole('alert')).textContent).toContain('needs the Cloudfield app or CLI on a signed-in device')
    expect(within(aside).queryByRole('region', { name: 'How I work' })).toBeNull()
    expect(within(aside).queryByText(/Until you choose, I work as/)).toBeNull()
    await userEvent.click(within(aside).getByRole('button', { name: 'Back to the conversation' }))
    expect(await within(aside).findByRole('region', { name: 'Suggestions' })).toBeDefined()
    expect(outcomes()).toEqual(['shown'])
  })

  it('wait for the next opening when the option comes on while the panel is open', async () => {
    fakeServer()
    useStore.setState({ info: serverInfo })
    const aside = await openPanel()
    expect(await within(aside).findByRole('group', { name: 'How should your assistant act?' })).toBeDefined()
    act(() => useStore.setState({ info: { ...serverInfo, features: [...(serverInfo.features ?? []), 'assistant-carry-answers'] } }))
    await new Promise((resolve) => setTimeout(resolve, 50))
    expect(within(aside).queryByRole('region', { name: 'How I work' })).toBeNull()
    expect(setupApi.get).not.toHaveBeenCalled()
    expect(outcomes()).toEqual([])
  })

  it('wait for the next opening when a card that was waiting is decided', async () => {
    fakeServer()
    const card = { id: 'c1', method: 'run.kill', summary: 'Stop session run-8x2', params: { run_id: 'run-8x2' },
      created_at: '2026-10-14T10:00:00Z', expires_at: '2099-10-14T10:10:00Z' }
    useStore.setState({ assistantStatus: status({ confirmations: [card] }) })
    vi.mocked(api.assistantStatus).mockResolvedValue(status({ confirmations: [card] }))
    const aside = await openPanel()
    expect(await within(aside).findByText('Stop session run-8x2')).toBeDefined()
    vi.mocked(api.assistantStatus).mockResolvedValue(status())
    act(() => useStore.getState().setAssistantStatus(status()))
    await waitFor(() => expect(within(aside).queryByText('Stop session run-8x2')).toBeNull())
    await new Promise((resolve) => setTimeout(resolve, 50))
    expect(within(aside).queryByRole('region', { name: 'How I work' })).toBeNull()
    expect(outcomes()).toEqual([])
  })

  it('show a failed read with Try again, and the form once it loads', async () => {
    fakeServer()
    vi.mocked(setupApi.get).mockRejectedValueOnce(new Error('assistant.setup.get: read caps: database is locked'))
    const aside = await openPanel()
    const alert = await within(aside).findByRole('alert')
    expect(alert.textContent).toContain('The setup questions did not load · read caps: database is locked')
    await userEvent.click(within(alert).getByRole('button', { name: 'Try again' }))
    expect(await within(aside).findByRole('region', { name: 'How I work' })).toBeDefined()
  })
})

describe('exampleLines', () => {
  it('describe only step 1 and follow the first chip', () => {
    expect(exampleLines({ level: 'carry', chips: [] }, [1])[2]).toBe('New checkout wording → comes to you.')
    expect(exampleLines({ level: 'carry', chips: ['public_api', 'ci'] }, [1])[2]).toBe('A session changes a public API → comes to you.')
    expect(exampleLines({ level: 'carry', chips: [] }, [])[0]).toBe('A session asks which flag name to use → comes to you, with my pick.')
    expect(primaryLabel('answer_routine')).toBe('Answer the routine for me')
  })
})
